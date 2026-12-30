package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func (s *server) commitImportSettlementRowTx(
	ctx context.Context,
	q *sqlc.Queries,
	draft sqlc.ImportDraft,
	row sqlc.ImportDraftRow,
	caller *sqlc.User,
	group sqlc.Group,
	members groupMembersData,
	now string,
	skipActivityLog bool,
) (SettlementDTO, error) {
	rowTitle := expenseDisplayTitle(row.Payee, row.Description)
	fromID := strings.TrimSpace(row.PaidByUserID)
	toID := strings.TrimSpace(row.SettlementToUserID.String)
	if !row.SettlementToUserID.Valid || toID == "" {
		return SettlementDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("settlement row %q requires settlement_to_user_id", rowTitle))
	}
	if fromID == toID {
		return SettlementDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("settlement row %q sender and recipient must differ", rowTitle))
	}
	if _, ok := members.Set[fromID]; !ok {
		return SettlementDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("settlement row %q sender must be a group member", rowTitle))
	}
	if _, ok := members.Set[toID]; !ok {
		return SettlementDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("settlement row %q recipient must be a group member", rowTitle))
	}
	method := strings.TrimSpace(row.SettlementMethod)
	if method == "" {
		method = "bank"
	}
	switch method {
	case "venmo", "zelle", "cash", "bank":
	default:
		return SettlementDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("settlement row %q has invalid method %q", rowTitle, method))
	}

	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}
	rowFX, err := resolvedFXFromDraftRow(row, groupCurr)
	if err != nil {
		return SettlementDTO{}, err
	}
	if method == "venmo" && (rowFX.canonicalCurrency != ledger.DefaultCurrency || (rowFX.isForeign && rowFX.originalCurrency != ledger.DefaultCurrency)) {
		return SettlementDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("settlement row %q: Venmo settlements are only supported in USD for USD groups", rowTitle))
	}
	createdAt, _, _ := importRowTimestamps(row, now)
	res, err := s.createSettlementTx(ctx, q, caller, group, members, fromID, toID, row.AmountMinor, method, strings.TrimSpace(row.Note), row.RowDate, createdAt, now, &rowFX, skipActivityLog)
	if err != nil {
		return SettlementDTO{}, err
	}

	if _, err := q.MarkImportDraftRowCommitted(ctx, sqlc.MarkImportDraftRowCommittedParams{
		CommittedAt:           sql.NullString{String: now, Valid: true},
		CommittedExpenseID:    sql.NullString{},
		CommittedRefundID:     sql.NullString{},
		CommittedSettlementID: sql.NullString{String: res.Settlement.ID, Valid: true},
		ID:                    row.ID,
		DraftID:               draft.ID,
	}); err != nil {
		return SettlementDTO{}, err
	}
	return res.Settlement, nil
}

func (s *server) commitImportExpenseRowTx(
	ctx context.Context,
	q *sqlc.Queries,
	draft sqlc.ImportDraft,
	row sqlc.ImportDraftRow,
	caller *sqlc.User,
	group sqlc.Group,
	members groupMembersData,
	merchantHistory map[string][]string,
	now string,
	skipActivityLog bool,
) (ExpenseDetailDTO, bool, error) {
	rowTitle := expenseDisplayTitle(row.Payee, row.Description)
	if _, ok := members.Set[row.PaidByUserID]; !ok {
		return ExpenseDetailDTO{}, false, huma.Error422UnprocessableEntity(fmt.Sprintf("expense row %q paid_by_user_id must be a group member", rowTitle))
	}
	if row.ReplaceExisting == 1 {
		expDTO, err := s.replaceImportExpenseRowTx(ctx, q, draft, row, caller, group, rowTitle, now)
		return expDTO, true, err
	}
	splitModeArg := row.SplitMode
	if splitModeArg == "default" {
		splitModeArg = ""
	}
	cfg := parseImportSplitConfig(row.SplitConfigJson)
	mode, splitRes, _, err := computeSplitsForCreate(
		group, members,
		row.AmountMinor, row.PaidByUserID, splitModeArg,
		cfg.Participants, cfg.ExactMinor, cfg.Percents, cfg.Shares,
		nil, 0, 0,
	)
	if err != nil {
		return ExpenseDetailDTO{}, false, huma.Error422UnprocessableEntity(fmt.Sprintf("expense row %q: %s", rowTitle, err.Error()))
	}

	normTags := parseStringSliceJSON(row.TagsJson)
	if normTags == nil {
		normTags = []string{}
	}
	rowMeta := parseMetadataJSON(row.MetadataJson)
	createdAt, updatedAt, hasSourceTS := importRowTimestamps(row, now)
	if hasSourceTS {
		if rowMeta == nil {
			rowMeta = map[string]string{}
		}
		if _, exists := rowMeta["imported_at"]; !exists && len(rowMeta) >= maxMetadataEntries {
			return ExpenseDetailDTO{}, false, huma.Error422UnprocessableEntity(fmt.Sprintf("expense row %q: at most %d metadata entries are allowed per expense (remove one key to leave room for imported_at)", rowTitle, maxMetadataEntries))
		}
		rowMeta["imported_at"] = now
	}
	groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
	rowCategory := strings.TrimSpace(row.Category)
	if rowCategory == "" {
		rowCategory = ledger.DefaultFallbackCategory
	} else if resolved, err := ledger.ResolveCategory(rowCategory, groupCats); err == nil {
		rowCategory = resolved
	}
	matchKey := expenseMatchKey(row.Payee, row.Description)
	icon := ""

	// Preserve row.Fingerprint when non-empty; store NULL when normalized merchant is empty.
	fp := strings.TrimSpace(row.Fingerprint)
	if fp == "" {
		fp = ledger.ExpenseFingerprint(row.RowDate, splitRes.TotalMinor, matchKey)
	}
	var fpNull sql.NullString
	if fp != "" {
		fpNull = sql.NullString{String: fp, Valid: true}
	}

	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}
	rowFX, err := resolvedFXFromDraftRow(row, groupCurr)
	if err != nil {
		return ExpenseDetailDTO{}, false, err
	}

	expID := db.NewID()
	if _, err := q.CreateExpense(ctx, sqlc.CreateExpenseParams{
		ID:                expID,
		GroupID:           group.ID,
		Payee:             row.Payee,
		Description:       row.Description,
		Icon:              icon,
		Category:          rowCategory,
		TagsJson:          marshalJSONString(normTags, "[]"),
		MetadataJson:      marshalJSONString(rowMeta, "{}"),
		ExpenseDate:       row.RowDate,
		AmountMinor:       splitRes.TotalMinor,
		Currency:          rowFX.canonicalCurrency,
		PaidByUserID:      row.PaidByUserID,
		SplitMode:         mode,
		TaxMinor:          0,
		TipMinor:          0,
		ReceiptUri:        sql.NullString{},
		ImportFingerprint: fpNull,
		RecurringRuleID:   sql.NullString{},
		DeletedAt:         sql.NullString{},
		CreatedBy:         caller.ID,
		CreatedAt:         createdAt,
		UpdatedAt:         updatedAt,
	}); err != nil {
		return ExpenseDetailDTO{}, false, err
	}
	if rowFX.isForeign {
		origAmt, origCurr, fxRate, fxRateDate, fxSource := rowFX.dbColumns()
		if _, err := q.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
			Currency:            rowFX.canonicalCurrency,
			OriginalAmountMinor: origAmt,
			OriginalCurrency:    origCurr,
			FxRate:              fxRate,
			FxRateDate:          fxRateDate,
			FxSource:            fxSource,
			UpdatedAt:           updatedAt,
			ID:                  expID,
			GroupID:             group.ID,
		}); err != nil {
			return ExpenseDetailDTO{}, false, err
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
			return ExpenseDetailDTO{}, false, err
		}
	}

	if noteBody := strings.TrimSpace(row.Note); noteBody != "" {
		if _, err := q.CreateExpenseComment(ctx, sqlc.CreateExpenseCommentParams{
			ID:        db.NewID(),
			ExpenseID: expID,
			UserID:    caller.ID,
			Body:      noteBody,
			CreatedAt: now,
		}); err != nil {
			return ExpenseDetailDTO{}, false, err
		}
	}

	var auditOrigAmt *int64
	var auditOrigCurr, auditFXRate, auditFXDate, auditFXSrc string
	if rowFX.isForeign {
		v := rowFX.originalAmountMinor
		auditOrigAmt = &v
		auditOrigCurr = rowFX.originalCurrency
		auditFXRate = rowFX.fxRate
		auditFXDate = rowFX.fxRateDate
		auditFXSrc = rowFX.fxSource
	}
	auditAfter := expenseAuditState{
		Payee:               row.Payee,
		Description:         row.Description,
		Icon:                icon,
		ExpenseDate:         row.RowDate,
		AmountMinor:         splitRes.TotalMinor,
		Currency:            rowFX.canonicalCurrency,
		OriginalAmountMinor: auditOrigAmt,
		OriginalCurrency:    auditOrigCurr,
		FXRate:              auditFXRate,
		FXRateDate:          auditFXDate,
		FXSource:            auditFXSrc,
		PaidByUserID:        row.PaidByUserID,
		SplitMode:           mode,
		Splits:              splitRes.OwedByUser,
		Category:            rowCategory,
		Tags:                normTags,
		Metadata:            rowMeta,
	}
	if !skipActivityLog {
		summary := fmt.Sprintf("%s imported %s (%s)", caller.Name, expenseDisplayTitle(row.Payee, row.Description), ledger.FormatMinorCurrencyGrouped(splitRes.TotalMinor, rowFX.canonicalCurrency))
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
			return ExpenseDetailDTO{}, false, err
		}
	}

	if _, err := q.MarkImportDraftRowCommitted(ctx, sqlc.MarkImportDraftRowCommittedParams{
		CommittedAt:           sql.NullString{String: now, Valid: true},
		CommittedExpenseID:    sql.NullString{String: expID, Valid: true},
		CommittedRefundID:     sql.NullString{},
		CommittedSettlementID: sql.NullString{},
		ID:                    row.ID,
		DraftID:               draft.ID,
	}); err != nil {
		return ExpenseDetailDTO{}, false, err
	}

	detail, err := s.loadExpenseDetailTx(ctx, q, group.ID, expID, caller.ID)
	return detail, false, err
}

func (s *server) replaceImportExpenseRowTx(
	ctx context.Context,
	q *sqlc.Queries,
	draft sqlc.ImportDraft,
	row sqlc.ImportDraftRow,
	caller *sqlc.User,
	group sqlc.Group,
	rowTitle string,
	now string,
) (ExpenseDetailDTO, error) {
	if !row.ReplaceExpenseID.Valid || strings.TrimSpace(row.ReplaceExpenseID.String) == "" {
		return ExpenseDetailDTO{}, huma.Error409Conflict(fmt.Sprintf("expense row %q: replacement target expense is missing", rowTitle))
	}
	targetID := strings.TrimSpace(row.ReplaceExpenseID.String)
	existing, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
		ID:      targetID,
		GroupID: group.ID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ExpenseDetailDTO{}, huma.Error409Conflict(fmt.Sprintf("expense row %q: target expense was not found in group", rowTitle))
		}
		return ExpenseDetailDTO{}, err
	}
	if existing.DeletedAt.Valid {
		return ExpenseDetailDTO{}, huma.Error409Conflict(fmt.Sprintf("expense row %q: cannot replace deleted expense %q", rowTitle, expenseDisplayTitle(existing.Payee, existing.Description)))
	}

	expDate := row.RowDate
	amountMinor := row.AmountMinor
	paidBy := row.PaidByUserID

	fields := expenseEditFieldsBody{
		ExpenseDate:  &expDate,
		AmountMinor:  &amountMinor,
		PaidByUserID: &paidBy,
		// Preserve receipt_uri and icon unconditionally on import replace; existing metadata
		// is preserved unless the draft row adds or updates specific metadata keys below.
	}

	// Preserve existing payee/description when the imported row omits that field.
	if m := strings.TrimSpace(row.Payee); m != "" {
		fields.Payee = &m
	} else if strings.TrimSpace(existing.Payee) == "" {
		empty := ""
		fields.Payee = &empty
	}
	if d := strings.TrimSpace(row.Description); d != "" {
		fields.Description = &d
	} else if strings.TrimSpace(existing.Description) == "" {
		empty := ""
		fields.Description = &empty
	}

	// Preserve a curated existing category when the imported row only has fallback "Other".
	rowCat := strings.TrimSpace(row.Category)
	existingCat := strings.TrimSpace(existing.Category)
	if rowCat != "" && (rowCat != ledger.DefaultFallbackCategory || existingCat == "" || existingCat == ledger.DefaultFallbackCategory) {
		fields.Category = &rowCat
	}

	// Merge non-empty imported tags with existing tags so manual tags are never wiped.
	rowTags := parseStringSliceJSON(row.TagsJson)
	if len(rowTags) > 0 {
		merged := append(parseTagsJSON(existing.TagsJson), rowTags...)
		normMerged := ledger.NormalizeTags(merged)
		if len(normMerged) > 20 {
			normMerged = normMerged[:20]
		}
		fields.Tags = normMerged
	}

	// Merge non-empty imported metadata with existing metadata so untouched keys are never wiped.
	rowMeta := parseMetadataJSON(row.MetadataJson)
	if len(rowMeta) > 0 {
		mergedMeta := parseMetadataJSON(existing.MetadataJson)
		for k, v := range rowMeta {
			mergedMeta[k] = v
		}
		validatedMeta, vErr := validateMetadata(mergedMeta)
		if vErr != nil {
			return ExpenseDetailDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("expense row %q: %s", rowTitle, vErr.Error()))
		}
		fields.Metadata = validatedMeta
	}

	if row.SplitMode != "default" {
		mode := row.SplitMode
		cfg := parseImportSplitConfig(row.SplitConfigJson)
		fields.SplitMode = &mode
		switch mode {
		case "equal":
			fields.Participants = cfg.Participants
		case "exact":
			fields.ExactMinor = cfg.ExactMinor
		case "percent":
			fields.Percents = cfg.Percents
		case "shares":
			fields.Shares = cfg.Shares
		}
	} else if existing.SplitMode == string(ledger.SplitItemized) && existing.AmountMinor != row.AmountMinor {
		// Itemized items can only be kept when the total is unchanged; otherwise apply group default
		// (active item refunds remain strictly protected by applyExpenseUpdateTx with 409 Conflict).
		defMode := group.DefaultSplitMode
		var defCfg DefaultSplitConfigDTO
		_ = json.Unmarshal([]byte(group.DefaultSplitConfigJson), &defCfg)
		fields.SplitMode = &defMode
		switch defMode {
		case "equal":
			fields.Participants = defCfg.Participants
		case "percent":
			fields.Percents = defCfg.Percents
		case "shares":
			fields.Shares = defCfg.Shares
		}
	}

	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}
	rowFX, err := resolvedFXFromDraftRow(row, groupCurr)
	if err != nil {
		return ExpenseDetailDTO{}, err
	}
	res, err := s.applyExpenseUpdateTx(ctx, q, caller, group, existing, fields, " (via statement import)", &rowFX, false, nil, nil)
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			if statusErr.GetStatus() == http.StatusUnprocessableEntity {
				return ExpenseDetailDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("expense row %q: %s", rowTitle, statusErr.Error()))
			}
			if statusErr.GetStatus() == http.StatusConflict {
				return ExpenseDetailDTO{}, huma.Error409Conflict(fmt.Sprintf("expense row %q: %s", rowTitle, statusErr.Error()))
			}
		}
		return ExpenseDetailDTO{}, err
	}

	if _, err := q.MarkImportDraftRowCommitted(ctx, sqlc.MarkImportDraftRowCommittedParams{
		CommittedAt:           sql.NullString{String: now, Valid: true},
		CommittedExpenseID:    sql.NullString{String: res.Updated.ID, Valid: true},
		CommittedRefundID:     sql.NullString{},
		CommittedSettlementID: sql.NullString{},
		ID:                    row.ID,
		DraftID:               draft.ID,
	}); err != nil {
		return ExpenseDetailDTO{}, err
	}

	return res.Detail, nil
}

func (s *server) commitImportRefundRowTx(
	ctx context.Context,
	q *sqlc.Queries,
	draft sqlc.ImportDraft,
	row sqlc.ImportDraftRow,
	caller *sqlc.User,
	group sqlc.Group,
	members groupMembersData,
	latestCP *UserCheckpointDTO,
	now string,
	skipActivityLog bool,
) (RefundDTO, error) {
	rowTitle := expenseDisplayTitle(row.Payee, row.Description)
	if _, ok := members.Set[row.PaidByUserID]; !ok {
		return RefundDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("refund row %q paid_by_user_id must be a group member", rowTitle))
	}
	if !row.SuggestedParentExpenseID.Valid || strings.TrimSpace(row.SuggestedParentExpenseID.String) == "" {
		return RefundDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("refund row %q must be linked to a parent expense before committing", rowTitle))
	}
	parentID := strings.TrimSpace(row.SuggestedParentExpenseID.String)
	parent, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
		ID:      parentID,
		GroupID: group.ID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return RefundDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("parent expense for refund row %q was not found in group", rowTitle))
		}
		return RefundDTO{}, err
	}
	parentTitle := expenseDisplayTitle(parent.Payee, parent.Description)
	if parent.DeletedAt.Valid {
		return RefundDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("cannot commit refund row %q against deleted expense %q", rowTitle, parentTitle))
	}

	existingRefunds, err := q.ListExpenseRefunds(ctx, sqlc.ListExpenseRefundsParams{
		GroupID:   group.ID,
		ExpenseID: parent.ID,
	})
	if err != nil {
		return RefundDTO{}, err
	}
	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}
	if rowCurr := strings.TrimSpace(row.Currency); rowCurr != "" && rowCurr != groupCurr {
		return RefundDTO{}, huma.Error409Conflict(fmt.Sprintf("import draft row currency (%s) does not match group primary currency (%s)", rowCurr, groupCurr))
	}
	remaining := computeRemainingRefundableMinor(parent.AmountMinor, existingRefunds, "")
	if row.AmountMinor > remaining {
		return RefundDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf(
			"refund row %q (%s) exceeds remaining refundable balance (%s) on %q",
			rowTitle,
			ledger.FormatMinorCurrency(row.AmountMinor, groupCurr),
			ledger.FormatMinorCurrency(remaining, groupCurr),
			parentTitle,
		))
	}

	splitRows, err := q.ListExpenseSplits(ctx, parent.ID)
	if err != nil {
		return RefundDTO{}, err
	}
	parentOwed := make(map[string]int64, len(splitRows))
	for _, sp := range splitRows {
		parentOwed[sp.UserID] = sp.OwedMinor
	}

	splitRes, err := ledger.ComputeRefundSplits(ledger.RefundSplitInput{
		Mode:               ledger.RefundProportional,
		ParentAmountMinor:  parent.AmountMinor,
		ParentOwedByUser:   parentOwed,
		AmountMinor:        row.AmountMinor,
		MaxRefundableMinor: &remaining,
		AllowedMembers:     members.Set,
	})
	if err != nil {
		return RefundDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("refund row %q: %s", rowTitle, err.Error()))
	}

	createdAt, updatedAt, _ := importRowTimestamps(row, now)
	created, err := q.CreateRefund(ctx, sqlc.CreateRefundParams{
		ID:                db.NewID(),
		GroupID:           group.ID,
		ExpenseID:         parent.ID,
		Description:       rowTitle,
		RefundDate:        row.RowDate,
		AmountMinor:       splitRes.AmountMinor,
		Currency:          groupCurr,
		ReceivedByUserID:  row.PaidByUserID,
		Mode:              string(ledger.RefundProportional),
		RefundedItemsJson: "[]",
		SplitsJson:        marshalJSONString(splitRes.CreditedByUser, "{}"),
		Status:            string(ledger.RefundConfirmed),
		Note:              "",
		DeletedAt:         sql.NullString{},
		CreatedBy:         caller.ID,
		CreatedAt:         createdAt,
		UpdatedAt:         updatedAt,
	})
	if err != nil {
		return RefundDTO{}, err
	}

	if !skipActivityLog {
		summary := fmt.Sprintf("%s imported a %s refund on %s", caller.Name, ledger.FormatMinorCurrencyGrouped(created.AmountMinor, created.Currency), parentTitle)
		auditAfter := buildRefundAuditState(created, splitRes.CreditedByUser)
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    parent.ID,
			Action:      "refund_created",
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{String: marshalJSONString(auditAfter, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return RefundDTO{}, err
		}
	}

	if _, err := q.MarkImportDraftRowCommitted(ctx, sqlc.MarkImportDraftRowCommittedParams{
		CommittedAt:           sql.NullString{String: now, Valid: true},
		CommittedExpenseID:    sql.NullString{},
		CommittedRefundID:     sql.NullString{String: created.ID, Valid: true},
		CommittedSettlementID: sql.NullString{},
		ID:                    row.ID,
		DraftID:               draft.ID,
	}); err != nil {
		return RefundDTO{}, err
	}

	return refundToDTO(created, parentTitle, map[string]string{}, members.Names, caller.ID, latestCP, false), nil
}
