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

type createExpenseParams struct {
	payee         string
	desc          string
	expDate       string
	groupCurrency string
	inputCurrency string
	normTags      []string
	metadata      map[string]string
	paidBy        string
	receiptURIs   []string
	receiptURI    sql.NullString
	commentText   string
	icon          string
}

func validateCreateExpenseInput(in *createExpenseInput, rawGroupCurrency string) (createExpenseParams, error) {
	payee, desc, err := validatePayeeAndDescription(in.Body.Payee, in.Body.Description)
	if err != nil {
		return createExpenseParams{}, huma.Error422UnprocessableEntity(err.Error())
	}
	expDate, err := validateISODate(in.Body.ExpenseDate)
	if err != nil {
		return createExpenseParams{}, huma.Error422UnprocessableEntity(err.Error())
	}
	groupCurrency := firstNonEmpty(strings.TrimSpace(rawGroupCurrency), ledger.DefaultCurrency)
	inputCurrency, err := validateCurrencyPtr(in.Body.Currency, groupCurrency)
	if err != nil {
		return createExpenseParams{}, huma.Error422UnprocessableEntity(err.Error())
	}
	normTags, err := validateTags(in.Body.Tags)
	if err != nil {
		return createExpenseParams{}, huma.Error422UnprocessableEntity(err.Error())
	}
	metadata, err := validateMetadata(in.Body.Metadata)
	if err != nil {
		return createExpenseParams{}, huma.Error422UnprocessableEntity(err.Error())
	}
	receiptURIs, err := resolveExpenseReceiptURIs(in.Body.ReceiptURI, in.Body.ReceiptURIs, in.Body.ReceiptURIs != nil)
	if err != nil {
		return createExpenseParams{}, err
	}
	for _, u := range receiptURIs {
		if _, err := storage.ParseLocalURI(u); err != nil {
			return createExpenseParams{}, huma.Error422UnprocessableEntity(err.Error())
		}
	}
	var receiptURI sql.NullString
	if len(receiptURIs) > 0 {
		receiptURI = sql.NullString{String: receiptURIs[0], Valid: true}
	}
	return createExpenseParams{
		payee: payee, desc: desc, expDate: expDate,
		groupCurrency: groupCurrency, inputCurrency: inputCurrency,
		normTags: normTags, metadata: metadata,
		paidBy:      strings.TrimSpace(in.Body.PaidByUserID),
		receiptURIs: receiptURIs, receiptURI: receiptURI,
		commentText: strings.TrimSpace(in.Body.Comment), icon: strings.TrimSpace(in.Body.Icon),
	}, nil
}

func resolveCreateExpenseCategoryTx(ctx context.Context, q *sqlc.Queries, group sqlc.Group, rawCategory string, p createExpenseParams, dtoItems []ExpenseItemDTO) (string, []ExpenseItemDTO, error) {
	groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
	var category string
	if strings.TrimSpace(rawCategory) != "" {
		resolved, catErr := ledger.ResolveCategory(rawCategory, groupCats)
		if catErr != nil {
			return "", nil, huma.Error422UnprocessableEntity(catErr.Error())
		}
		category = resolved
	} else {
		exps, listErr := q.ListGroupActiveExpenses(ctx, group.ID)
		if listErr != nil {
			return "", nil, listErr
		}
		category, _ = ledger.SuggestCategoryFromFields(p.payee, p.desc, p.normTags, buildCategoryHistory(exps), groupCats)
	}
	normItems, err := normalizeExpenseItemCategories(dtoItems, nil, category, groupCats)
	if err != nil {
		return "", nil, huma.Error422UnprocessableEntity(err.Error())
	}
	return category, normItems, nil
}

func createRecurringRuleForExpenseTx(
	ctx context.Context,
	q *sqlc.Queries,
	caller *sqlc.User,
	group sqlc.Group,
	in *createExpenseInput,
	p createExpenseParams,
	category, mode, canonicalCurrency, now string,
	splitRes ledger.SplitResult,
	exactMinor map[string]int64,
) (*sqlc.RecurringRule, error) {
	cadence, err := ledger.ResolveRecurringCadence(in.Body.RecurringFrequency, in.Body.RecurringIntervalCount, in.Body.RecurringIntervalUnit)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	dayOfMonth, err := dayOfMonthFromISODate(p.expDate)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	nextRunDate, err := ledger.AdvanceRecurringCadenceDate(p.expDate, dayOfMonth, cadence)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	ruleSplitMode, ruleSplitCfg := buildRecurringSplitConfig(
		in.Body.SplitMode, mode, splitRes,
		in.Body.Participants, exactMinor, in.Body.Percents, in.Body.Shares,
	)
	ruleRow, err := q.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID: db.NewID(), GroupID: group.ID, Payee: p.payee, Description: p.desc, Icon: p.icon,
		Category: category, TagsJson: marshalJSONString(p.normTags, "[]"),
		AmountMinor: splitRes.TotalMinor, Currency: canonicalCurrency, PaidByUserID: p.paidBy,
		SplitMode: ruleSplitMode, SplitConfigJson: marshalJSONString(ruleSplitCfg, "{}"),
		Frequency: cadence.Frequency, IntervalCount: int64(cadence.IntervalCount), IntervalUnit: cadence.IntervalUnit,
		DayOfMonth: int64(dayOfMonth), NextRunDate: nextRunDate,
		Active: 1, CreatedBy: caller.ID, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		return nil, err
	}
	return &ruleRow, nil
}

func insertExpenseRecordsTx(
	ctx context.Context,
	q *sqlc.Queries,
	callerID, groupID, expID string,
	p createExpenseParams,
	category, mode string,
	taxMinor, tipMinor int64,
	fxRes resolvedFX,
	splitRes ledger.SplitResult,
	dtoItems []ExpenseItemDTO,
	recurringRuleID sql.NullString,
	now string,
) error {
	if _, err := q.CreateExpense(ctx, sqlc.CreateExpenseParams{
		ID: expID, GroupID: groupID, Payee: p.payee, Description: p.desc, Icon: p.icon,
		Category: category, TagsJson: marshalJSONString(p.normTags, "[]"),
		MetadataJson: marshalJSONString(p.metadata, "{}"), ExpenseDate: p.expDate,
		AmountMinor: splitRes.TotalMinor, Currency: fxRes.canonicalCurrency,
		PaidByUserID: p.paidBy, SplitMode: mode, TaxMinor: taxMinor, TipMinor: tipMinor,
		ReceiptUri:        p.receiptURI,
		ImportFingerprint: nullableFingerprint(p.expDate, splitRes.TotalMinor, expenseMatchKey(p.payee, p.desc)),
		RecurringRuleID:   recurringRuleID, DeletedAt: sql.NullString{},
		CreatedBy: callerID, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		if isSQLiteUniqueConstraintError(err) {
			return huma.Error409Conflict("receipt_uri is already attached to another expense")
		}
		return err
	}
	if len(p.receiptURIs) > 0 {
		if err := syncExpenseAttachmentsTx(ctx, q, expID, p.receiptURIs, now); err != nil {
			return err
		}
	}
	if fxRes.isForeign {
		origAmt, origCurr, fxRate, fxRateDate, fxSource := fxRes.dbColumns()
		if _, err := q.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
			Currency: fxRes.canonicalCurrency, OriginalAmountMinor: origAmt, OriginalCurrency: origCurr,
			FxRate: fxRate, FxRateDate: fxRateDate, FxSource: fxSource,
			UpdatedAt: now, ID: expID, GroupID: groupID,
		}); err != nil {
			return err
		}
	}
	for _, sh := range splitRes.Shares {
		if err := q.InsertExpenseSplit(ctx, sqlc.InsertExpenseSplitParams{
			ID: db.NewID(), ExpenseID: expID, UserID: sh.UserID, OwedMinor: sh.OwedMinor, ShareValue: sh.ShareValue,
		}); err != nil {
			return err
		}
	}
	for _, it := range dtoItems {
		if err := q.InsertExpenseItem(ctx, sqlc.InsertExpenseItemParams{
			ID: it.ID, ExpenseID: expID, Name: it.Name, AmountMinor: it.AmountMinor,
			Quantity:            int64(it.Quantity),
			AssignedUserIdsJson: marshalJSONString(it.AssignedUserIDs, "[]"),
			Category:            it.Category,
			AllocationMode:      string(ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode)))),
		}); err != nil {
			return err
		}
	}
	return nil
}

func recordCreateExpenseAuditsTx(
	ctx context.Context,
	q *sqlc.Queries,
	caller *sqlc.User,
	groupID, expID string,
	members groupMembersData,
	p createExpenseParams,
	category, mode string,
	fxRes resolvedFX,
	splitRes ledger.SplitResult,
	createdRule *sqlc.RecurringRule,
	now string,
) (string, error) {
	title := expenseDisplayTitle(p.payee, p.desc)
	var auditOrigAmt *int64
	var auditOrigCurr, auditFXRate, auditFXDate, auditFXSrc string
	if fxRes.isForeign {
		v := fxRes.originalAmountMinor
		auditOrigAmt, auditOrigCurr, auditFXRate, auditFXDate, auditFXSrc = &v, fxRes.originalCurrency, fxRes.fxRate, fxRes.fxRateDate, fxRes.fxSource
	}
	auditAfter := expenseAuditState{
		Payee: p.payee, Description: p.desc, Icon: p.icon, ExpenseDate: p.expDate,
		AmountMinor: splitRes.TotalMinor, Currency: fxRes.canonicalCurrency,
		OriginalAmountMinor: auditOrigAmt, OriginalCurrency: auditOrigCurr,
		FXRate: auditFXRate, FXRateDate: auditFXDate, FXSource: auditFXSrc,
		PaidByUserID: p.paidBy, SplitMode: mode, Splits: splitRes.OwedByUser,
		Category: category, Tags: p.normTags, Metadata: p.metadata, ReceiptURI: p.receiptURI.String, ReceiptCount: len(p.receiptURIs),
	}
	formattedAmt := ledger.FormatMinorCurrency(splitRes.TotalMinor, fxRes.canonicalCurrency)
	summary := fmt.Sprintf("%s added %s (%s)", caller.Name, title, formattedAmt)
	if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
		ID: db.NewID(), GroupID: groupID, EntityType: "expense", EntityID: expID,
		Action: "created", ActorUserID: caller.ID, Summary: summary,
		BeforeJson: sql.NullString{}, AfterJson: sql.NullString{String: marshalJSONString(auditAfter, "{}"), Valid: true},
		CreatedAt: now,
	}); err != nil {
		return "", err
	}
	if createdRule != nil {
		ruleDTO := recurringRuleToDTO(*createdRule, members.Names, "")
		ruleDTO.InstanceCount = 1
		recurringAudit := struct {
			RecurringRuleDTO
			SourceExpenseID string `json:"source_expense_id"`
		}{RecurringRuleDTO: ruleDTO, SourceExpenseID: expID}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID: db.NewID(), GroupID: groupID, EntityType: "recurring", EntityID: createdRule.ID,
			Action: "recurring_created", ActorUserID: caller.ID,
			Summary:    fmt.Sprintf("%s set %s (%s) to repeat %s", caller.Name, title, formattedAmt, recurringRuleCadence(*createdRule).ActivityPhrase()),
			BeforeJson: sql.NullString{}, AfterJson: sql.NullString{String: marshalJSONString(recurringAudit, "{}"), Valid: true},
			CreatedAt: now,
		}); err != nil {
			return "", err
		}
	}
	if p.commentText != "" {
		cNow := db.NowRFC3339()
		if _, err := q.CreateExpenseComment(ctx, sqlc.CreateExpenseCommentParams{
			ID: db.NewID(), ExpenseID: expID, UserID: caller.ID, Body: p.commentText, CreatedAt: cNow,
		}); err != nil {
			return "", err
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID: db.NewID(), GroupID: groupID, EntityType: "expense", EntityID: expID,
			Action: "comment", ActorUserID: caller.ID, Summary: p.commentText,
			BeforeJson: sql.NullString{}, AfterJson: sql.NullString{}, CreatedAt: cNow,
		}); err != nil {
			return "", err
		}
	}
	return summary, nil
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
		var replayedDetail ExpenseDetailDTO
		var found bool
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

	p, err := validateCreateExpenseInput(in, preGroup.Currency)
	if err != nil {
		return nil, false, err
	}
	// Fetch/validate FX rate strictly BEFORE acquiring the SQLite write lock.
	var fxRes resolvedFX
	if preResolvedFX != nil {
		fxRes = *preResolvedFX
	} else {
		fxRes, err = s.resolveFXInput(ctx, p.inputCurrency, p.groupCurrency, p.expDate, in.Body.AmountMinor, in.Body.FXRate, in.Body.FXRateDate)
		if err != nil {
			return nil, false, err
		}
	}
	if fxRes.isForeign && strings.TrimSpace(in.Body.SplitMode) == string(ledger.SplitItemized) {
		return nil, false, huma.Error422UnprocessableEntity("foreign-currency itemized expenses are not supported; enter line items in " + p.groupCurrency)
	}
	exactMinor, err := resolveExactSplitsForFX(in.Body.ExactMinor, fxRes)
	if err != nil {
		return nil, false, huma.Error422UnprocessableEntity(err.Error())
	}

	var (
		detail                       ExpenseDetailDTO
		actorID, groupName, pushBody string
		replayed                     bool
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
				detail, replayed = existingDetail, true
				return nil
			}
		}
		if firstNonEmpty(strings.TrimSpace(group.Currency), ledger.DefaultCurrency) != fxRes.canonicalCurrency {
			return huma.Error409Conflict("group currency changed while saving expense; please retry")
		}
		actorID, groupName = caller.ID, group.Name
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		if _, ok := members.Set[p.paidBy]; !ok {
			return huma.Error422UnprocessableEntity("paid_by_user_id must be a group member")
		}
		for _, u := range p.receiptURIs {
			if err := verifyReceiptURIForGroupTx(ctx, q, group.ID, u, ""); err != nil {
				return err
			}
		}
		mode, splitRes, dtoItems, err := computeSplitsForCreate(
			group, members, fxRes.canonicalAmountMinor, in.Body.PaidByUserID, in.Body.SplitMode,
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
		category, dtoItems, err := resolveCreateExpenseCategoryTx(ctx, q, group, in.Body.Category, p, dtoItems)
		if err != nil {
			return err
		}
		now, expID := db.NowRFC3339(), db.NewID()
		var createdRule *sqlc.RecurringRule
		var recurringRuleID sql.NullString
		if in.Body.RepeatMonthly {
			createdRule, err = createRecurringRuleForExpenseTx(ctx, q, caller, group, in, p, category, mode, fxRes.canonicalCurrency, now, splitRes, exactMinor)
			if err != nil {
				return err
			}
			recurringRuleID = sql.NullString{String: createdRule.ID, Valid: true}
		}
		if err := insertExpenseRecordsTx(ctx, q, caller.ID, group.ID, expID, p, category, mode, in.Body.TaxMinor, in.Body.TipMinor, fxRes, splitRes, dtoItems, recurringRuleID, now); err != nil {
			return err
		}
		pushBody, err = recordCreateExpenseAuditsTx(ctx, q, caller, group.ID, expID, members, p, category, mode, fxRes, splitRes, createdRule, now)
		if err != nil {
			return err
		}
		if idempotencyKey != "" {
			if err := q.InsertIdempotencyKey(ctx, sqlc.InsertIdempotencyKeyParams{
				UserID: caller.ID, GroupID: group.ID, Scope: idempotencyScopeCreateExpense,
				Key: idempotencyKey, ResourceID: expID, CreatedAt: now,
			}); err != nil {
				return err
			}
		}
		detail, err = s.loadExpenseDetailTx(ctx, q, group.ID, expID, caller.ID)
		return err
	})
	if err != nil {
		if errors.Is(err, errMCPPossibleDuplicate) {
			return nil, false, err
		}
		return nil, false, mapTxError(err, "create expense failed", "failed to create expense")
	}
	if replayed {
		return &expenseDetailOutput{Body: detail}, true, nil
	}

	s.notifyGroupChanged(in.GroupID)
	s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
		Title: groupName, Body: pushBody, URL: expenseURL(in.GroupID, detail.ID), Tag: "expense-" + detail.ID,
	})
	s.checkAndNotifyBudgetThresholds(ctx, in.GroupID, detail.ExpenseDate)
	if idempotencyKey != "" {
		s.maybeCleanupIdempotencyKeys(time.Now().UTC())
	}
	return &expenseDetailOutput{Body: detail}, false, nil
}
