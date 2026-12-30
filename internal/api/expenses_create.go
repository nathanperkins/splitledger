package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
	"github.com/nathanperkins/splitledger/internal/storage"
)

type createExpenseHook func(ctx context.Context, q *sqlc.Queries, caller *sqlc.User, group sqlc.Group, members groupMembersData, canonicalTotal int64) error

type expenseWindowGuard func(ctx context.Context, q *sqlc.Queries, caller *sqlc.User, group sqlc.Group, existing sqlc.Expense, spRows []sqlc.ExpenseSplit) error

const (
	idempotencyScopeCreateExpense = "create_expense"
	maxIdempotencyKeyLen          = 128
	idempotencyKeyTTL             = 30 * 24 * time.Hour
	idempotencyCleanupInterval    = time.Hour
)

func (s *server) maybeCleanupIdempotencyKeys(now time.Time) {
	if s.deps.Queries == nil {
		return
	}
	s.idempotencyCleanupMu.Lock()
	if s.idempotencyCleanupRunning || (!s.lastIdempotencyCleanup.IsZero() && now.Sub(s.lastIdempotencyCleanup) < idempotencyCleanupInterval) {
		s.idempotencyCleanupMu.Unlock()
		return
	}
	s.idempotencyCleanupRunning = true
	s.idempotencyCleanupMu.Unlock()

	cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cutoff := now.Add(-idempotencyKeyTTL).UTC().Format(db.FixedWidthRFC3339Layout)
	_, err := s.deps.Queries.PruneIdempotencyKeys(cleanupCtx, cutoff)

	s.idempotencyCleanupMu.Lock()
	s.idempotencyCleanupRunning = false
	if err == nil {
		s.lastIdempotencyCleanup = now
	}
	s.idempotencyCleanupMu.Unlock()

	if err != nil {
		log.Printf("idempotency key opportunistic cleanup failed: %v", err)
	}
}

func validateIdempotencyKey(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxIdempotencyKeyLen {
		return "", fmt.Errorf("Idempotency-Key must be 1-%d characters", maxIdempotencyKeyLen)
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if isAlphaNum || c == '.' || c == '_' || c == ':' || c == '-' {
			continue
		}
		return "", fmt.Errorf("Idempotency-Key contains invalid character; use only letters, digits, '.', '_', ':', or '-'")
	}
	return trimmed, nil
}

func (s *server) lookupIdempotentExpenseTx(
	ctx context.Context,
	q *sqlc.Queries,
	userID, groupID, key string,
) (ExpenseDetailDTO, bool, error) {
	row, err := q.GetIdempotencyKey(ctx, sqlc.GetIdempotencyKeyParams{
		UserID:  userID,
		GroupID: groupID,
		Scope:   idempotencyScopeCreateExpense,
		Key:     key,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ExpenseDetailDTO{}, false, nil
		}
		return ExpenseDetailDTO{}, false, err
	}
	detail, err := s.loadExpenseDetailTx(ctx, q, groupID, row.ResourceID, userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ExpenseDetailDTO{}, false, huma.Error409Conflict("idempotency key references a missing expense")
		}
		return ExpenseDetailDTO{}, false, err
	}
	return detail, true, nil
}

func (s *server) handleCreateExpense(ctx context.Context, in *createExpenseInput) (*createExpenseOutput, error) {
	out, replayed, err := s.createExpenseCore(ctx, in, nil, nil)
	if err != nil {
		return nil, err
	}
	status := http.StatusCreated
	if replayed {
		status = http.StatusOK
	}
	return &createExpenseOutput{Status: status, Body: out.Body}, nil
}

func (s *server) createExpenseWithFX(ctx context.Context, in *createExpenseInput, preResolvedFX *resolvedFX, beforeInsert createExpenseHook) (*expenseDetailOutput, error) {
	out, _, err := s.createExpenseCore(ctx, in, preResolvedFX, beforeInsert)
	return out, err
}

func (s *server) createExpenseCore(ctx context.Context, in *createExpenseInput, preResolvedFX *resolvedFX, beforeInsert createExpenseHook) (*expenseDetailOutput, bool, error) {
	preCaller, preGroup, err := s.requireGroupMember(ctx, in.GroupID)
	if err != nil {
		return nil, false, err
	}

	idempotencyKey, err := validateIdempotencyKey(in.IdempotencyKey)
	if err != nil {
		return nil, false, huma.Error422UnprocessableEntity(err.Error())
	}

	// Short-circuit replays before validation/FX lookup so retries succeed even if FX provider is unavailable.
	if idempotencyKey != "" {
		var (
			replayedDetail ExpenseDetailDTO
			found          bool
		)
		readErr := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
			var lookupErr error
			replayedDetail, found, lookupErr = s.lookupIdempotentExpenseTx(ctx, q, preCaller.ID, preGroup.ID, idempotencyKey)
			return lookupErr
		})
		if readErr != nil {
			return nil, false, mapTxError(readErr, "idempotency lookup failed", "failed to check idempotency key")
		}
		if found {
			return &expenseDetailOutput{Body: replayedDetail}, true, nil
		}
	}

	payee, desc, err := validatePayeeAndDescription(in.Body.Payee, in.Body.Description)
	if err != nil {
		return nil, false, huma.Error422UnprocessableEntity(err.Error())
	}
	expDate, err := validateISODate(in.Body.ExpenseDate)
	if err != nil {
		return nil, false, huma.Error422UnprocessableEntity(err.Error())
	}
	groupCurrency := strings.TrimSpace(preGroup.Currency)
	if groupCurrency == "" {
		groupCurrency = ledger.DefaultCurrency
	}
	inputCurrency, err := validateCurrencyPtr(in.Body.Currency, groupCurrency)
	if err != nil {
		return nil, false, huma.Error422UnprocessableEntity(err.Error())
	}
	normTags, err := validateTags(in.Body.Tags)
	if err != nil {
		return nil, false, huma.Error422UnprocessableEntity(err.Error())
	}
	metadata, err := validateMetadata(in.Body.Metadata)
	if err != nil {
		return nil, false, huma.Error422UnprocessableEntity(err.Error())
	}

	paidBy := strings.TrimSpace(in.Body.PaidByUserID)
	receiptURIs, err := resolveExpenseReceiptURIs(in.Body.ReceiptURI, in.Body.ReceiptURIs, in.Body.ReceiptURIs != nil)
	if err != nil {
		return nil, false, err
	}
	for _, u := range receiptURIs {
		if _, err := storage.ParseLocalURI(u); err != nil {
			return nil, false, huma.Error422UnprocessableEntity(err.Error())
		}
	}
	var receiptURI sql.NullString
	if len(receiptURIs) > 0 {
		receiptURI = sql.NullString{String: receiptURIs[0], Valid: true}
	}

	// Fetch/validate FX rate strictly BEFORE acquiring the SQLite write lock.
	var fxRes resolvedFX
	if preResolvedFX != nil {
		fxRes = *preResolvedFX
	} else {
		fxRes, err = s.resolveFXInput(ctx, inputCurrency, groupCurrency, expDate, in.Body.AmountMinor, in.Body.FXRate, in.Body.FXRateDate)
		if err != nil {
			return nil, false, err
		}
	}
	if fxRes.isForeign && strings.TrimSpace(in.Body.SplitMode) == string(ledger.SplitItemized) {
		return nil, false, huma.Error422UnprocessableEntity("foreign-currency itemized expenses are not supported; enter line items in " + groupCurrency)
	}
	exactMinor, err := resolveExactSplitsForFX(in.Body.ExactMinor, fxRes)
	if err != nil {
		return nil, false, huma.Error422UnprocessableEntity(err.Error())
	}
	canonicalAmount := fxRes.canonicalAmountMinor

	commentText := strings.TrimSpace(in.Body.Comment)
	icon := strings.TrimSpace(in.Body.Icon)

	var (
		detail    ExpenseDetailDTO
		actorID   string
		groupName string
		pushBody  string
		replayed  bool
	)
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		if idempotencyKey != "" {
			existingDetail, found, lookupErr := s.lookupIdempotentExpenseTx(ctx, q, caller.ID, group.ID, idempotencyKey)
			if lookupErr != nil {
				return lookupErr
			}
			if found {
				detail = existingDetail
				replayed = true
				return nil
			}
		}
		txGroupCurr := strings.TrimSpace(group.Currency)
		if txGroupCurr == "" {
			txGroupCurr = ledger.DefaultCurrency
		}
		if txGroupCurr != fxRes.canonicalCurrency {
			return huma.Error409Conflict("group currency changed while saving expense; please retry")
		}
		actorID = caller.ID
		groupName = group.Name
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		if _, ok := members.Set[paidBy]; !ok {
			return huma.Error422UnprocessableEntity("paid_by_user_id must be a group member")
		}
		for _, u := range receiptURIs {
			if err := verifyReceiptURIForGroupTx(ctx, q, group.ID, u, ""); err != nil {
				return err
			}
		}

		mode, splitRes, dtoItems, err := computeSplitsForCreate(
			group, members,
			canonicalAmount, in.Body.PaidByUserID, in.Body.SplitMode,
			in.Body.Participants, exactMinor, in.Body.Percents, in.Body.Shares,
			in.Body.Items, in.Body.TaxMinor, in.Body.TipMinor,
		)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		if beforeInsert != nil {
			if err := beforeInsert(ctx, q, caller, group, members, splitRes.TotalMinor); err != nil {
				return err
			}
		}

		if in.Body.RepeatMonthly && mode == string(ledger.SplitItemized) {
			return huma.Error422UnprocessableEntity("repeat_monthly is not supported for itemized expenses")
		}

		groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
		var activeExps []sqlc.Expense
		loadActiveExps := func() ([]sqlc.Expense, error) {
			if activeExps != nil {
				return activeExps, nil
			}
			rows, listErr := q.ListGroupActiveExpenses(ctx, group.ID)
			if listErr != nil {
				return nil, listErr
			}
			activeExps = rows
			return activeExps, nil
		}

		var category string
		if strings.TrimSpace(in.Body.Category) != "" {
			resolved, catErr := ledger.ResolveCategory(in.Body.Category, groupCats)
			if catErr != nil {
				return huma.Error422UnprocessableEntity(catErr.Error())
			}
			category = resolved
		} else {
			exps, listErr := loadActiveExps()
			if listErr != nil {
				return listErr
			}
			suggestedCat, _ := ledger.SuggestCategoryFromFields(payee, desc, normTags, buildCategoryHistory(exps), groupCats)
			category = suggestedCat
		}

		dtoItems, err = normalizeExpenseItemCategories(dtoItems, nil, category, groupCats)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		now := db.NowRFC3339()
		expID := db.NewID()
		taxMinor := in.Body.TaxMinor
		tipMinor := in.Body.TipMinor

		var createdRule *sqlc.RecurringRule
		if in.Body.RepeatMonthly {
			frequency, err := ledger.ValidateRecurringFrequency(in.Body.RecurringFrequency)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			dayOfMonth, err := dayOfMonthFromISODate(expDate)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			nextRunDate, err := ledger.AdvanceRecurringDate(expDate, dayOfMonth, frequency)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			ruleSplitMode, ruleSplitCfg := buildRecurringSplitConfig(
				in.Body.SplitMode, mode, splitRes,
				in.Body.Participants, exactMinor, in.Body.Percents, in.Body.Shares,
			)
			ruleRow, err := q.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
				ID:              db.NewID(),
				GroupID:         group.ID,
				Payee:           payee,
				Description:     desc,
				Icon:            icon,
				Category:        category,
				TagsJson:        marshalJSONString(normTags, "[]"),
				AmountMinor:     splitRes.TotalMinor,
				Currency:        fxRes.canonicalCurrency,
				PaidByUserID:    paidBy,
				SplitMode:       ruleSplitMode,
				SplitConfigJson: marshalJSONString(ruleSplitCfg, "{}"),
				Frequency:       frequency,
				DayOfMonth:      int64(dayOfMonth),
				NextRunDate:     nextRunDate,
				Active:          1,
				CreatedBy:       caller.ID,
				CreatedAt:       now,
				UpdatedAt:       now,
			})
			if err != nil {
				return err
			}
			createdRule = &ruleRow
		}

		var recurringRuleIDNull sql.NullString
		if createdRule != nil {
			recurringRuleIDNull = sql.NullString{String: createdRule.ID, Valid: true}
		}

		if _, err := q.CreateExpense(ctx, sqlc.CreateExpenseParams{
			ID:                expID,
			GroupID:           group.ID,
			Payee:             payee,
			Description:       desc,
			Icon:              icon,
			Category:          category,
			TagsJson:          marshalJSONString(normTags, "[]"),
			MetadataJson:      marshalJSONString(metadata, "{}"),
			ExpenseDate:       expDate,
			AmountMinor:       splitRes.TotalMinor,
			Currency:          fxRes.canonicalCurrency,
			PaidByUserID:      paidBy,
			SplitMode:         mode,
			TaxMinor:          taxMinor,
			TipMinor:          tipMinor,
			ReceiptUri:        receiptURI,
			ImportFingerprint: nullableFingerprint(expDate, splitRes.TotalMinor, expenseMatchKey(payee, desc)),
			RecurringRuleID:   recurringRuleIDNull,
			DeletedAt:         sql.NullString{},
			CreatedBy:         caller.ID,
			CreatedAt:         now,
			UpdatedAt:         now,
		}); err != nil {
			if isSQLiteUniqueConstraintError(err) {
				return huma.Error409Conflict("receipt_uri is already attached to another expense")
			}
			return err
		}
		if len(receiptURIs) > 0 {
			if err := syncExpenseAttachmentsTx(ctx, q, expID, receiptURIs, now); err != nil {
				return err
			}
		}
		if fxRes.isForeign {
			origAmt, origCurr, fxRate, fxRateDate, fxSource := fxRes.dbColumns()
			if _, err := q.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
				Currency:            fxRes.canonicalCurrency,
				OriginalAmountMinor: origAmt,
				OriginalCurrency:    origCurr,
				FxRate:              fxRate,
				FxRateDate:          fxRateDate,
				FxSource:            fxSource,
				UpdatedAt:           now,
				ID:                  expID,
				GroupID:             group.ID,
			}); err != nil {
				return err
			}
		}

		for _, sh := range splitRes.Shares {
			if err := q.InsertExpenseSplit(ctx, sqlc.InsertExpenseSplitParams{
				ID:         db.NewID(),
				ExpenseID:  expID,
				UserID:     sh.UserID,
				OwedMinor:  sh.OwedMinor,
				ShareValue: sh.ShareValue,
			}); err != nil {
				return err
			}
		}

		for _, it := range dtoItems {
			if err := q.InsertExpenseItem(ctx, sqlc.InsertExpenseItemParams{
				ID:                  it.ID,
				ExpenseID:           expID,
				Name:                it.Name,
				AmountMinor:         it.AmountMinor,
				Quantity:            int64(it.Quantity),
				AssignedUserIdsJson: marshalJSONString(it.AssignedUserIDs, "[]"),
				Category:            it.Category,
				AllocationMode:      string(ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode)))),
			}); err != nil {
				return err
			}
		}

		title := expenseDisplayTitle(payee, desc)
		var auditOrigAmt *int64
		var auditOrigCurr, auditFXRate, auditFXDate, auditFXSrc string
		if fxRes.isForeign {
			v := fxRes.originalAmountMinor
			auditOrigAmt = &v
			auditOrigCurr = fxRes.originalCurrency
			auditFXRate = fxRes.fxRate
			auditFXDate = fxRes.fxRateDate
			auditFXSrc = fxRes.fxSource
		}
		auditAfter := expenseAuditState{
			Payee:               payee,
			Description:         desc,
			Icon:                icon,
			ExpenseDate:         expDate,
			AmountMinor:         splitRes.TotalMinor,
			Currency:            fxRes.canonicalCurrency,
			OriginalAmountMinor: auditOrigAmt,
			OriginalCurrency:    auditOrigCurr,
			FXRate:              auditFXRate,
			FXRateDate:          auditFXDate,
			FXSource:            auditFXSrc,
			PaidByUserID:        paidBy,
			SplitMode:           mode,
			Splits:              splitRes.OwedByUser,
			Category:            category,
			Tags:                normTags,
			Metadata:            metadata,
			ReceiptURI:          receiptURI.String,
		}
		summary := fmt.Sprintf("%s added %s (%s)", caller.Name, title, ledger.FormatMinorCurrency(splitRes.TotalMinor, fxRes.canonicalCurrency))
		pushBody = summary
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    expID,
			Action:      "created",
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{String: marshalJSONString(auditAfter, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		if createdRule != nil {
			ruleDTO := recurringRuleToDTO(*createdRule, members.Names, "")
			ruleDTO.InstanceCount = 1
			recurringAudit := struct {
				RecurringRuleDTO
				SourceExpenseID string `json:"source_expense_id"`
			}{
				RecurringRuleDTO: ruleDTO,
				SourceExpenseID:  expID,
			}
			if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
				ID:          db.NewID(),
				GroupID:     group.ID,
				EntityType:  "recurring",
				EntityID:    createdRule.ID,
				Action:      "recurring_created",
				ActorUserID: caller.ID,
				Summary:     fmt.Sprintf("%s set %s (%s) to repeat %s", caller.Name, title, ledger.FormatMinorCurrency(splitRes.TotalMinor, fxRes.canonicalCurrency), createdRule.Frequency),
				BeforeJson:  sql.NullString{},
				AfterJson:   sql.NullString{String: marshalJSONString(recurringAudit, "{}"), Valid: true},
				CreatedAt:   now,
			}); err != nil {
				return err
			}
		}

		if commentText != "" {
			cNow := db.NowRFC3339()
			if _, err := q.CreateExpenseComment(ctx, sqlc.CreateExpenseCommentParams{
				ID:        db.NewID(),
				ExpenseID: expID,
				UserID:    caller.ID,
				Body:      commentText,
				CreatedAt: cNow,
			}); err != nil {
				return err
			}
			if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
				ID:          db.NewID(),
				GroupID:     group.ID,
				EntityType:  "expense",
				EntityID:    expID,
				Action:      "comment",
				ActorUserID: caller.ID,
				Summary:     commentText,
				BeforeJson:  sql.NullString{},
				AfterJson:   sql.NullString{},
				CreatedAt:   cNow,
			}); err != nil {
				return err
			}
		}

		if idempotencyKey != "" {
			if err := q.InsertIdempotencyKey(ctx, sqlc.InsertIdempotencyKeyParams{
				UserID:     caller.ID,
				GroupID:    group.ID,
				Scope:      idempotencyScopeCreateExpense,
				Key:        idempotencyKey,
				ResourceID: expID,
				CreatedAt:  now,
			}); err != nil {
				return err
			}
		}

		detail, err = s.loadExpenseDetailTx(ctx, q, group.ID, expID, caller.ID)
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPPossibleDuplicate) {
			return nil, false, err
		}
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, false, err
		}
		log.Printf("create expense failed: %v", err)
		return nil, false, huma.Error500InternalServerError("failed to create expense")
	}

	if replayed {
		return &expenseDetailOutput{Body: detail}, true, nil
	}

	s.notifyGroupChanged(in.GroupID)
	s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
		Title: groupName,
		Body:  pushBody,
		URL:   expenseURL(in.GroupID, detail.ID),
		Tag:   "expense-" + detail.ID,
	})
	s.checkAndNotifyBudgetThresholds(ctx, in.GroupID, detail.ExpenseDate)
	if idempotencyKey != "" {
		s.maybeCleanupIdempotencyKeys(time.Now().UTC())
	}

	return &expenseDetailOutput{Body: detail}, false, nil
}
