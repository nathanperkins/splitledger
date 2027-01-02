package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

// ---------------------------------------------------------------------------
// preview_mutations (read-only dry-run validation)
// ---------------------------------------------------------------------------

type mcpPreviewMutationsInput struct {
	GroupID        string                      `json:"group_id"`
	AddExpenses    []mcpAddExpenseItemInput    `json:"add_expenses,omitempty"`
	UpdateExpenses []mcpUpdateExpenseItemInput `json:"update_expenses,omitempty"`
	AddRefunds     []mcpAddRefundItemInput     `json:"add_refunds,omitempty"`
	UpdateRefunds  []mcpUpdateRefundItemInput  `json:"update_refunds,omitempty"`
}

type mcpPreviewSummary struct {
	Total            int `json:"total"`
	Valid            int `json:"valid"`
	NoOp             int `json:"no_op"`
	PossibleDup      int `json:"possible_duplicate"`
	OutsideMCPWindow int `json:"outside_mcp_window"`
	Invalid          int `json:"invalid"`
}

func (sum *mcpPreviewSummary) record(status string) {
	sum.Total++
	switch status {
	case "valid":
		sum.Valid++
	case "no_op":
		sum.NoOp++
	case "possible_duplicate":
		sum.PossibleDup++
	case "outside_mcp_window":
		sum.OutsideMCPWindow++
	default:
		sum.Invalid++
	}
}

func (s *server) mcpPreviewMutations(ctx context.Context, _ *mcp.CallToolRequest, in mcpPreviewMutationsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	totalOps := len(in.AddExpenses) + len(in.UpdateExpenses) + len(in.AddRefunds) + len(in.UpdateRefunds)
	if totalOps == 0 {
		return mcpErrorResult("validation_error", "at least one item in add_expenses, update_expenses, add_refunds, or update_refunds is required", nil)
	}
	if totalOps > maxMCPBatchSize {
		return mcpErrorResult("validation_error", fmt.Sprintf("total operations across add_expenses, update_expenses, add_refunds, and update_refunds cannot exceed %d", maxMCPBatchSize), nil)
	}

	seenUpdateIDs := make(map[string]struct{}, len(in.UpdateExpenses))
	for i, u := range in.UpdateExpenses {
		if containsControlChar(u.ExpenseID) {
			return mcpErrorResult("validation_error", fmt.Sprintf("update_expenses[%d].expense_id must not contain control characters", i), nil)
		}
		id := strings.TrimSpace(u.ExpenseID)
		if id == "" {
			return mcpErrorResult("validation_error", fmt.Sprintf("update_expenses[%d].expense_id is required", i), nil)
		}
		if _, dup := seenUpdateIDs[id]; dup {
			return mcpErrorResult("validation_error", fmt.Sprintf("duplicate expense_id %q in update_expenses", id), nil)
		}
		seenUpdateIDs[id] = struct{}{}
	}
	if err := validatePreviewUpdateRefundIDs(in.UpdateRefunds); err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	now := time.Now().UTC()
	var winMeta mcpWindowMeta
	if err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, gctx.group.ID, gctx.callerID, now)
		if err != nil {
			return err
		}
		winMeta = win.Meta()
		return nil
	}); err != nil {
		return mcpFromHumaError(err)
	}

	var summary mcpPreviewSummary
	resp := map[string]any{
		"group_id":   gctx.group.ID,
		"dry_run":    true,
		"mcp_window": winMeta,
		"url":        mcpGroupLedgerURL(s.publicURL, gctx.group.ID),
	}
	runSection := func(key string, count int, fn func(i int) map[string]any) {
		if count == 0 {
			return
		}
		out := make([]map[string]any, 0, count)
		for i := range count {
			entry := fn(i)
			status, _ := entry["status"].(string)
			summary.record(status)
			out = append(out, entry)
		}
		resp[key] = out
	}

	fxMemo := make(fxRateMemo)
	runSection("add_expenses", len(in.AddExpenses), func(i int) map[string]any {
		return s.previewMCPAddExpenseItem(ctx, gctx, i, in.AddExpenses[i], now, fxMemo)
	})
	runSection("update_expenses", len(in.UpdateExpenses), func(i int) map[string]any {
		return s.previewMCPUpdateExpenseItem(ctx, gctx.group.ID, i, in.UpdateExpenses[i], now, fxMemo)
	})
	runSection("add_refunds", len(in.AddRefunds), func(i int) map[string]any {
		return s.previewMCPAddRefundItem(ctx, gctx.group.ID, i, in.AddRefunds[i], now)
	})
	runSection("update_refunds", len(in.UpdateRefunds), func(i int) map[string]any {
		return s.previewMCPUpdateRefundItem(ctx, gctx, i, in.UpdateRefunds[i], now)
	})

	resp["summary"] = summary
	return mcpJSONResult(resp)
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func previewSplitsList(shares []ledger.SplitShare, currency string, names map[string]string) []map[string]any {
	out := make([]map[string]any, 0, len(shares))
	for _, sh := range shares {
		out = append(out, map[string]any{
			"user_id": sh.UserID, "user_name": names[sh.UserID],
			"owed_minor": sh.OwedMinor, "owed_formatted": formatMCPMoney(sh.OwedMinor, currency),
			"share_value": sh.ShareValue,
		})
	}
	return out
}

func previewItemsList(items []ExpenseItemDTO, currency string, names map[string]string) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		entry := map[string]any{
			"name": it.Name, "amount_minor": it.AmountMinor,
			"amount_formatted": formatMCPMoney(it.AmountMinor, currency), "quantity": it.Quantity,
			"assigned_to": it.AssignedUserIDs, "assigned_to_names": mcpAssignedUserNames(it.AssignedUserIDs, names),
			"allocation_mode": string(ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode)))),
		}
		if it.ID != "" {
			entry["id"] = it.ID
		}
		if it.Category != "" {
			entry["category"] = it.Category
		}
		out = append(out, entry)
	}
	return out
}

func expenseItemsSQLToDTO(rows []sqlc.ExpenseItem) []ExpenseItemDTO {
	out := make([]ExpenseItemDTO, len(rows))
	for i, it := range rows {
		out[i] = ExpenseItemDTO{
			ID: it.ID, Name: it.Name, AmountMinor: it.AmountMinor, Quantity: int(it.Quantity),
			AssignedUserIDs: parseStringSliceJSON(it.AssignedUserIdsJson), Category: it.Category,
			AllocationMode: it.AllocationMode,
		}
	}
	return out
}

func expenseItemsDTOToDomain(items []ExpenseItemDTO) []ledger.ExpenseItem {
	if len(items) == 0 {
		return nil
	}
	out := make([]ledger.ExpenseItem, len(items))
	for i, it := range items {
		out[i] = ledger.ExpenseItem{
			ID: it.ID, Name: it.Name, AmountMinor: it.AmountMinor, Quantity: it.Quantity,
			AssignedUserIDs: it.AssignedUserIDs, Category: it.Category,
			AllocationMode: ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode))),
		}
	}
	return out
}

func previewCategoryBreakdown(category string, totalMinor int64, items []ExpenseItemDTO, taxMinor, tipMinor int64, groupCats []string, currency string) []mcpCategoryBreakdownEntry {
	if len(items) == 0 {
		return nil
	}
	alloc := ledger.AllocateExpenseCategories(category, totalMinor, expenseItemsDTOToDomain(items), taxMinor, tipMinor, makeCanonicalCategoryFn(groupCats))
	return formatMCPCategoryBreakdown(categorySlicesToDTO(alloc, category), currency)
}

func attachPreviewFXFields(payload map[string]any, origAmt *int64, origCurr, fxRate, fxDate, fxSource string) {
	if origAmt == nil || origCurr == "" {
		return
	}
	payload["original_amount_minor"] = *origAmt
	payload["original_currency"] = origCurr
	payload["original_amount_formatted"] = formatMCPMoney(*origAmt, origCurr)
	payload["fx_rate"] = fxRate
	payload["fx_rate_date"] = fxDate
	payload["fx_source"] = fxSource
}

type previewExpenseState struct {
	expenseID string
	payee     string
	desc      string
	expDate   string
	category  string
	tags      []string
	metadata  map[string]string
	currency  string
	paidBy    string
	mode      string
	splitRes  ledger.SplitResult
	items     []ExpenseItemDTO
	taxMinor  int64
	tipMinor  int64
	names     map[string]string
	groupCats []string
	callerID  string
}

func buildPreviewExpenseComputed(st previewExpenseState) map[string]any {
	userNet := ledger.ExpenseUserNet(ledger.Expense{
		ID: st.expenseID, AmountMinor: st.splitRes.TotalMinor,
		PaidByUserID: st.paidBy, OwedByUser: st.splitRes.OwedByUser,
	}, st.callerID)
	payload := map[string]any{
		"payee": st.payee, "description": st.desc, "expense_date": st.expDate,
		"category": st.category, "tags": nonNilStrings(st.tags), "metadata": nonNilMetadata(st.metadata),
		"amount_minor": st.splitRes.TotalMinor, "currency": st.currency,
		"amount_formatted": formatMCPMoney(st.splitRes.TotalMinor, st.currency),
		"tax_minor":        st.taxMinor, "tax_formatted": formatMCPMoney(st.taxMinor, st.currency),
		"tip_minor": st.tipMinor, "tip_formatted": formatMCPMoney(st.tipMinor, st.currency),
		"paid_by_user_id": st.paidBy, "paid_by_name": st.names[st.paidBy], "split_mode": st.mode,
		"user_net_minor": userNet, "user_net_formatted": formatMCPSignedMoney(userNet, st.currency),
		"splits": previewSplitsList(st.splitRes.Shares, st.currency, st.names),
		"items":  previewItemsList(st.items, st.currency, st.names),
	}
	if st.expenseID != "" {
		payload["expense_id"] = st.expenseID
	}
	if breakdown := previewCategoryBreakdown(st.category, st.splitRes.TotalMinor, st.items, st.taxMinor, st.tipMinor, st.groupCats, st.currency); len(breakdown) > 0 {
		payload["category_breakdown"] = breakdown
	}
	return payload
}

func previewInvalidEntry(index int, extra map[string]any, code, msg string) map[string]any {
	entry := map[string]any{"index": index, "status": "invalid", "error": code, "message": msg}
	maps.Copy(entry, extra)
	return entry
}

func (s *server) previewOutsideWindowEntry(index int, groupID, expenseID string, win mcpWindowMeta) map[string]any {
	return map[string]any{
		"index": index, "expense_id": expenseID, "status": "outside_mcp_window",
		"error": "outside_mcp_window", "message": mcpOutsideWindowMessage(win),
		"web_url": mcpExpenseURL(s.publicURL, groupID, expenseID), "mcp_window": win,
	}
}

func nullableInt64Any(v sql.NullInt64) any {
	if !v.Valid {
		return nil
	}
	return v.Int64
}

func nullableStringAny(v sql.NullString) any {
	if !v.Valid {
		return nil
	}
	return v.String
}

func (s *server) previewMCPAddExpenseItem(ctx context.Context, gctx mcpGroupCtx, index int, in mcpAddExpenseItemInput, now time.Time, fxMemo fxRateMemo) map[string]any {
	parsed, payeeLabel, err := parseMCPAddExpenseFields(gctx, in, now)
	if err != nil {
		extra := map[string]any{}
		if payeeLabel != "" {
			extra["payee"] = payeeLabel
		}
		return previewInvalidEntry(index, extra, "validation_error", err.Error())
	}
	normTags, err := validateTags(in.Tags)
	if err != nil {
		return previewInvalidEntry(index, map[string]any{"payee": parsed.payee}, "validation_error", err.Error())
	}

	// Read-only FX lookup strictly outside any SQLite transaction (never persists to fx_rates).
	fxRes, err := s.resolveFXInputReadOnly(ctx, parsed.inputCurr, gctx.groupCurrency, parsed.expDate, parsed.amountMinor, parsed.fxRatePtr, parsed.fxRateDatePtr, fxMemo)
	if err != nil {
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return previewInvalidEntry(index, map[string]any{"payee": parsed.payee}, code, msg)
	}
	exactMinor, err := resolveExactSplitsForFX(parsed.parsedSplits.exactMinor, fxRes)
	if err != nil {
		return previewInvalidEntry(index, map[string]any{"payee": parsed.payee}, "validation_error", err.Error())
	}

	p := createExpenseParams{
		payee: parsed.payee, desc: parsed.desc, expDate: parsed.expDate,
		groupCurrency: gctx.groupCurrency, inputCurrency: parsed.inputCurr,
		normTags: normTags, metadata: parsed.metadata, paidBy: parsed.paidByMember.ID,
	}

	var (
		computed   map[string]any
		dupMatches []map[string]any
	)
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, gctx.group.ID)
		if err != nil {
			return err
		}
		if firstNonEmpty(strings.TrimSpace(group.Currency), ledger.DefaultCurrency) != fxRes.canonicalCurrency {
			return huma.Error409Conflict("group currency changed while previewing expense; please retry")
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		mode, splitRes, dtoItems, err := computeSplitsForCreate(
			group, members, fxRes.canonicalAmountMinor, parsed.paidByMember.ID, parsed.splitMode,
			parsed.parsedSplits.participants, exactMinor, parsed.parsedSplits.percents, parsed.parsedSplits.shares,
			parsed.items, parsed.taxMinor, parsed.tipMinor,
		)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}
		category, dtoItems, err := resolveCreateExpenseCategoryTx(ctx, q, group, strings.TrimSpace(in.Category), p, dtoItems)
		if err != nil {
			return err
		}
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}
		dupMatches, _, err = s.findDuplicateMatchesMCPTx(ctx, q, group.ID, members, win, parsed.payee, parsed.desc, parsed.expDate, splitRes.TotalMinor, "", fxRes.canonicalCurrency)
		if err != nil {
			return err
		}
		computed = buildPreviewExpenseComputed(previewExpenseState{
			payee: parsed.payee, desc: parsed.desc, expDate: parsed.expDate, category: category,
			tags: normTags, metadata: parsed.metadata, currency: fxRes.canonicalCurrency,
			paidBy: parsed.paidByMember.ID, mode: mode, splitRes: splitRes, items: dtoItems,
			taxMinor: parsed.taxMinor, tipMinor: parsed.tipMinor, names: members.Names,
			groupCats: parseGroupCategoriesJSON(group.CategoriesJson), callerID: caller.ID,
		})
		computed["default_split_applied"] = parsed.splitMode == "" && len(in.Splits) == 0
		if fxRes.isForeign {
			origAmt := fxRes.originalAmountMinor
			attachPreviewFXFields(computed, &origAmt, fxRes.originalCurrency, fxRes.fxRate, fxRes.fxRateDate, fxRes.fxSource)
		}
		return nil
	})
	if err != nil {
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return previewInvalidEntry(index, map[string]any{"payee": parsed.payee}, code, msg)
	}
	if len(dupMatches) > 0 {
		return map[string]any{
			"index": index, "status": "possible_duplicate", "payee": parsed.payee,
			"computed": computed, "matches": dupMatches,
			"message": "Possible duplicate expense(s) found. Review the matches with the user and pass force: true on add_expenses only if they confirm creating it.",
		}
	}
	return map[string]any{"index": index, "status": "valid", "payee": parsed.payee, "computed": computed}
}

func buildExpensePreviewDiff(existing sqlc.Expense, v validatedExpenseUpdate, fxUpdate *resolvedFX) map[string]any {
	diff := make(map[string]any)
	setField := func(name string, before, after any) {
		diff[name] = map[string]any{"before": before, "after": after}
	}
	if v.payee != existing.Payee {
		setField("payee", existing.Payee, v.payee)
	}
	if v.desc != existing.Description {
		setField("description", existing.Description, v.desc)
	}
	if v.expDate != existing.ExpenseDate {
		setField("expense_date", existing.ExpenseDate, v.expDate)
	}
	if v.category != v.existingCategory {
		setField("category", v.existingCategory, v.category)
	}
	if !stringSetsEqual(v.existingTags, v.tags) {
		setField("tags", nonNilStrings(v.existingTags), nonNilStrings(v.tags))
	}
	if !maps.Equal(v.existingMeta, v.metadata) {
		setField("metadata", nonNilMetadata(v.existingMeta), nonNilMetadata(v.metadata))
	}
	if v.splitRes.TotalMinor != existing.AmountMinor {
		setField("amount_minor", existing.AmountMinor, v.splitRes.TotalMinor)
		setField("amount_formatted", formatMCPMoney(existing.AmountMinor, existing.Currency), formatMCPMoney(v.splitRes.TotalMinor, v.currency))
	}
	if v.currency != existing.Currency {
		setField("currency", existing.Currency, v.currency)
	}
	if v.paidBy != existing.PaidByUserID {
		setField("paid_by_user_id", existing.PaidByUserID, v.paidBy)
		setField("paid_by_name", v.members.Names[existing.PaidByUserID], v.members.Names[v.paidBy])
	}
	if v.mode != existing.SplitMode {
		setField("split_mode", existing.SplitMode, v.mode)
	}
	if v.taxMinor != existing.TaxMinor {
		setField("tax_minor", existing.TaxMinor, v.taxMinor)
	}
	if v.tipMinor != existing.TipMinor {
		setField("tip_minor", existing.TipMinor, v.tipMinor)
	}
	if !expenseSplitsEqual(v.existingSplits, v.splitRes.Shares) {
		beforeShares := make([]ledger.SplitShare, len(v.existingSplits))
		for i, sp := range v.existingSplits {
			beforeShares[i] = ledger.SplitShare{UserID: sp.UserID, OwedMinor: sp.OwedMinor, ShareValue: sp.ShareValue}
		}
		setField("splits", previewSplitsList(beforeShares, existing.Currency, v.members.Names), previewSplitsList(v.splitRes.Shares, v.currency, v.members.Names))
	}
	if v.itemsReplaced && !expenseItemsEqual(v.existingItems, v.dtoItems) {
		setField("items", previewItemsList(expenseItemsSQLToDTO(v.existingItems), existing.Currency, v.members.Names), previewItemsList(v.dtoItems, v.currency, v.members.Names))
	}
	if fxUpdate != nil {
		origAmt, origCurr, fxRate, fxDate, fxSource := fxUpdate.dbColumns()
		if !nullInt64Equal(existing.OriginalAmountMinor, origAmt) {
			setField("original_amount_minor", nullableInt64Any(existing.OriginalAmountMinor), nullableInt64Any(origAmt))
		}
		if !nullStringEqual(existing.OriginalCurrency, origCurr) {
			setField("original_currency", nullableStringAny(existing.OriginalCurrency), nullableStringAny(origCurr))
		}
		if !nullStringEqual(existing.FxRate, fxRate) {
			setField("fx_rate", nullableStringAny(existing.FxRate), nullableStringAny(fxRate))
		}
		if !nullStringEqual(existing.FxRateDate, fxDate) {
			setField("fx_rate_date", nullableStringAny(existing.FxRateDate), nullableStringAny(fxDate))
		}
		if existing.FxSource != fxSource {
			setField("fx_source", existing.FxSource, fxSource)
		}
	}
	return diff
}

func (s *server) checkPreviewExpenseTarget(ctx context.Context, groupID, rawExpenseID string, index int, now time.Time) (mcpGroupCtx, sqlc.Expense, string, map[string]any) {
	expenseID := strings.TrimSpace(rawExpenseID)
	if containsControlChar(rawExpenseID) {
		return mcpGroupCtx{}, sqlc.Expense{}, expenseID, previewInvalidEntry(index, map[string]any{"expense_id": expenseID}, "validation_error", "expense_id must not contain control characters")
	}
	if expenseID == "" {
		return mcpGroupCtx{}, sqlc.Expense{}, expenseID, previewInvalidEntry(index, nil, "validation_error", "expense_id is required")
	}
	// Enforce Section 7.6 visibility window BEFORE any field validation, FX lookup, or diffing.
	gctx, row, outsideWin, err := s.checkMCPExpenseWindow(ctx, groupID, expenseID, now)
	if err != nil {
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return mcpGroupCtx{}, sqlc.Expense{}, expenseID, previewInvalidEntry(index, map[string]any{"expense_id": expenseID}, code, msg)
	}
	if outsideWin != nil {
		return mcpGroupCtx{}, sqlc.Expense{}, expenseID, s.previewOutsideWindowEntry(index, groupID, expenseID, *outsideWin)
	}
	return gctx, row, expenseID, nil
}

func (s *server) previewMCPUpdateExpenseItem(ctx context.Context, groupID string, index int, in mcpUpdateExpenseItemInput, now time.Time, fxMemo fxRateMemo) map[string]any {
	gctx, existing, expenseID, earlyEntry := s.checkPreviewExpenseTarget(ctx, groupID, in.ExpenseID, index, now)
	if earlyEntry != nil {
		return earlyEntry
	}
	var txOutsideWin *mcpWindowMeta
	winGuard := s.mcpWindowGuard(now, &txOutsideWin)
	patchIn, metaPatch, tagsPatch, errCode, err := s.prepareMCPUpdateExpensePatch(ctx, gctx, existing, in, winGuard)
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
			return s.previewOutsideWindowEntry(index, groupID, expenseID, *txOutsideWin)
		}
		return previewInvalidEntry(index, map[string]any{"expense_id": expenseID}, errCode, err.Error())
	}
	// Read-only FX lookup strictly outside any DB transaction (never persists to fx_rates).
	fxPrep, err := s.prepareExpensePatchFXReadOnly(ctx, gctx.group.ID, existing.ID, patchIn.Body, winGuard, fxMemo)
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
			return s.previewOutsideWindowEntry(index, groupID, expenseID, *txOutsideWin)
		}
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return previewInvalidEntry(index, map[string]any{"expense_id": expenseID}, code, msg)
	}

	var (
		isNoOp               bool
		willCreateAdjustment bool
		computed, diff       map[string]any
	)
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, gctx.group.ID)
		if err != nil {
			return err
		}
		if fxPrep.fxUpdate != nil && firstNonEmpty(strings.TrimSpace(group.Currency), ledger.DefaultCurrency) != fxPrep.expectedGroupCurr {
			return huma.Error409Conflict("group currency changed while previewing expense update; please retry")
		}
		row, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: existing.ID, GroupID: group.ID})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		spRows, err := q.ListExpenseSplits(ctx, row.ID)
		if err != nil {
			return err
		}
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}
		if !win.IsExpenseVisible(row, spRows) {
			meta := win.Meta()
			txOutsideWin = &meta
			return errMCPOutsideWindow
		}
		if fxPrep.usedExistingOrigAmt &&
			(row.OriginalAmountMinor.Int64 != fxPrep.existingOrigAmt || row.OriginalCurrency.String != fxPrep.existingOrigCurr) {
			return huma.Error409Conflict("expense original amount changed while previewing update; please retry")
		}
		if fxPrep.usedExistingExpDate && row.ExpenseDate != fxPrep.existingExpDate {
			return huma.Error409Conflict("expense date changed while previewing update; please retry")
		}

		v, err := s.validateExpenseUpdateTx(ctx, q, group, row, patchIn.Body, fxPrep.fxUpdate, metaPatch, tagsPatch)
		if err != nil {
			return err
		}
		isNoOp = v.isNoOp
		diff = buildExpensePreviewDiff(row, v, fxPrep.fxUpdate)

		if !v.isNoOp {
			snaps, err := q.ListLatestSnapshotsForExpense(ctx, sqlc.ListLatestSnapshotsForExpenseParams{GroupID: group.ID, ExpenseID: row.ID})
			if err != nil {
				return err
			}
			previewExp := ledger.Expense{ID: row.ID, AmountMinor: v.splitRes.TotalMinor, PaidByUserID: v.paidBy, OwedByUser: v.splitRes.OwedByUser}
			for _, snap := range snaps {
				if ledger.ExpenseUserNet(previewExp, snap.UserID) != snap.UserNetMinor {
					willCreateAdjustment = true
					break
				}
			}
		}

		finalItems := v.dtoItems
		if !v.itemsReplaced {
			finalItems = expenseItemsSQLToDTO(v.existingItems)
		}
		computed = buildPreviewExpenseComputed(previewExpenseState{
			expenseID: row.ID, payee: v.payee, desc: v.desc, expDate: v.expDate, category: v.category,
			tags: slices.Clone(v.tags), metadata: v.metadata, currency: v.currency, paidBy: v.paidBy,
			mode: v.mode, splitRes: v.splitRes, items: finalItems, taxMinor: v.taxMinor, tipMinor: v.tipMinor,
			names: v.members.Names, groupCats: parseGroupCategoriesJSON(group.CategoriesJson), callerID: caller.ID,
		})
		if fxPrep.fxUpdate != nil {
			origAmt, origCurr, fxRate, fxDate, fxSource := fxFieldsFromSQL(fxPrep.fxUpdate.dbColumns())
			attachPreviewFXFields(computed, origAmt, origCurr, fxRate, fxDate, fxSource)
		} else {
			origAmt, origCurr, fxRate, fxDate, fxSource := fxFieldsFromSQL(row.OriginalAmountMinor, row.OriginalCurrency, row.FxRate, row.FxRateDate, row.FxSource)
			attachPreviewFXFields(computed, origAmt, origCurr, fxRate, fxDate, fxSource)
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
			return s.previewOutsideWindowEntry(index, groupID, expenseID, *txOutsideWin)
		}
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return previewInvalidEntry(index, map[string]any{"expense_id": expenseID}, code, msg)
	}

	status := "valid"
	if isNoOp {
		status = "no_op"
	}
	return map[string]any{
		"index": index, "expense_id": expenseID, "status": status,
		"will_create_adjustment": willCreateAdjustment, "diff": diff,
		"computed": computed, "web_url": mcpExpenseURL(s.publicURL, gctx.group.ID, expenseID),
	}
}

func (s *server) previewMCPAddRefundItem(ctx context.Context, groupID string, index int, in mcpAddRefundItemInput, now time.Time) map[string]any {
	gctx, parent, expenseID, earlyEntry := s.checkPreviewExpenseTarget(ctx, groupID, in.ExpenseID, index, now)
	if earlyEntry != nil {
		return earlyEntry
	}
	createIn, curr, err := prepareMCPAddRefundInput(gctx, parent.ID, in, now)
	if err != nil {
		return previewInvalidEntry(index, map[string]any{"expense_id": expenseID}, "validation_error", err.Error())
	}
	if curr != gctx.groupCurrency {
		return previewInvalidEntry(index, map[string]any{"expense_id": expenseID}, "validation_error", fmt.Sprintf("refund currency must match group primary currency (%s)", gctx.groupCurrency))
	}
	mode := ledger.RefundMode(strings.TrimSpace(createIn.Body.Mode))
	if !mode.Valid() {
		return previewInvalidEntry(index, map[string]any{"expense_id": expenseID}, "validation_error", "invalid refund mode")
	}
	statusRaw := firstNonEmpty(strings.TrimSpace(createIn.Body.Status), string(ledger.RefundConfirmed))
	refundStatus := ledger.RefundStatus(statusRaw)
	if !refundStatus.Valid() {
		return previewInvalidEntry(index, map[string]any{"expense_id": expenseID}, "validation_error", "invalid refund status")
	}
	var requestedAmount int64
	if createIn.Body.AmountMinor != nil {
		requestedAmount = *createIn.Body.AmountMinor
	}

	var (
		txOutsideWin *mcpWindowMeta
		computed     map[string]any
	)
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, gctx.group.ID)
		if err != nil {
			return err
		}
		parentRow, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: parent.ID, GroupID: group.ID})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		splitRows, err := q.ListExpenseSplits(ctx, parentRow.ID)
		if err != nil {
			return err
		}
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}
		if !win.IsExpenseVisible(parentRow, splitRows) {
			meta := win.Meta()
			txOutsideWin = &meta
			return errMCPOutsideWindow
		}
		if parentRow.DeletedAt.Valid {
			return huma.Error409Conflict("cannot refund a deleted expense")
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		receivedBy := firstNonEmpty(strings.TrimSpace(createIn.Body.ReceivedByUserID), parentRow.PaidByUserID)
		if _, ok := members.Set[receivedBy]; !ok {
			return huma.Error422UnprocessableEntity("received_by_user_id must be a group member")
		}
		parentOwed := make(map[string]int64, len(splitRows))
		for _, sp := range splitRows {
			parentOwed[sp.UserID] = sp.OwedMinor
		}
		itemRows, err := q.ListExpenseItems(ctx, parentRow.ID)
		if err != nil {
			return err
		}
		itemNames := make(map[string]string, len(itemRows))
		for _, it := range itemRows {
			itemNames[it.ID] = it.Name
		}
		existingRefunds, err := q.ListExpenseRefunds(ctx, sqlc.ListExpenseRefundsParams{GroupID: group.ID, ExpenseID: parentRow.ID})
		if err != nil {
			return err
		}
		if mode == ledger.RefundFull {
			for _, r := range existingRefunds {
				if !r.DeletedAt.Valid {
					return huma.Error409Conflict("cannot create a full refund when active refunds already exist on this expense")
				}
			}
		}

		selected := make([]ledger.RefundItemSelection, 0, len(createIn.Body.Items))
		selectedNames := make([]string, 0, len(createIn.Body.Items))
		for _, it := range createIn.Body.Items {
			id := strings.TrimSpace(it.ExpenseItemID)
			selected = append(selected, ledger.RefundItemSelection{ExpenseItemID: id, Quantity: it.Quantity})
			if name := itemNames[id]; name != "" {
				selectedNames = append(selectedNames, name)
			}
		}

		remainingBefore := computeRemainingRefundableMinor(parentRow.AmountMinor, existingRefunds, "")
		splitRes, err := ledger.ComputeRefundSplits(ledger.RefundSplitInput{
			Mode: mode, ParentSplitMode: ledger.SplitMode(parentRow.SplitMode),
			ParentAmountMinor: parentRow.AmountMinor, ParentOwedByUser: parentOwed,
			ParentItems: expenseItemsSQLToDomain(itemRows), ParentTaxMinor: parentRow.TaxMinor,
			ParentTipMinor: parentRow.TipMinor, PriorRefundedQty: computePriorRefundedQuantities(existingRefunds, "", itemRows),
			SelectedItems: selected, AmountMinor: requestedAmount, MaxRefundableMinor: &remainingBefore,
			CustomCredits: createIn.Body.CustomCredits, AllowedMembers: members.Set,
		})
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		desc := strings.TrimSpace(createIn.Body.Description)
		if desc == "" {
			parentTitle := expenseDisplayTitle(parentRow.Payee, parentRow.Description)
			switch {
			case mode == ledger.RefundItems && len(selectedNames) > 0:
				desc = "Refund: " + strings.Join(selectedNames, ", ")
			case parentTitle != "":
				desc = "Refund: " + parentTitle
			default:
				desc = "Refund"
			}
			desc = truncateRunes(desc, 200)
		}

		remainingAfter := max(int64(0), remainingBefore-splitRes.AmountMinor)
		refundedItems := make([]map[string]any, 0, len(splitRes.Items))
		for _, it := range splitRes.Items {
			refundedItems = append(refundedItems, map[string]any{
				"expense_item_id": it.ExpenseItemID, "name": itemNames[it.ExpenseItemID],
				"quantity": it.Quantity, "amount_minor": it.AmountMinor,
				"amount_formatted": formatMCPMoney(it.AmountMinor, curr),
			})
		}
		userNet := ledger.RefundUserNet(ledger.Refund{
			ExpenseID: parentRow.ID, AmountMinor: splitRes.AmountMinor, Currency: curr,
			ReceivedByUserID: receivedBy, Mode: mode, Status: refundStatus, CreditedByUser: splitRes.CreditedByUser,
		}, caller.ID)
		computed = map[string]any{
			"expense_id": parentRow.ID, "description": desc, "refund_date": createIn.Body.RefundDate,
			"amount_minor": splitRes.AmountMinor, "currency": curr,
			"amount_formatted": formatMCPMoney(splitRes.AmountMinor, curr),
			"mode":             string(mode), "refund_status": string(refundStatus), "note": strings.TrimSpace(createIn.Body.Note),
			"received_by_user_id": receivedBy, "received_by_name": members.Names[receivedBy],
			"user_net_minor": userNet, "user_net_formatted": formatMCPSignedMoney(userNet, curr),
			"credits":                           mcpRefundCreditsList(splitRes.CreditedByUser, curr, members),
			"refunded_items":                    refundedItems,
			"remaining_refundable_before_minor": remainingBefore, "remaining_refundable_before_formatted": formatMCPMoney(remainingBefore, curr),
			"remaining_refundable_after_minor": remainingAfter, "remaining_refundable_after_formatted": formatMCPMoney(remainingAfter, curr),
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
			return s.previewOutsideWindowEntry(index, groupID, expenseID, *txOutsideWin)
		}
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return previewInvalidEntry(index, map[string]any{"expense_id": expenseID}, code, msg)
	}

	return map[string]any{
		"index": index, "expense_id": expenseID, "status": "valid",
		"computed": computed, "web_url": mcpExpenseURL(s.publicURL, gctx.group.ID, expenseID),
	}
}
