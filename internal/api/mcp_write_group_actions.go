package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
)

// ---------------------------------------------------------------------------
// 6. record_settlement
// ---------------------------------------------------------------------------

type mcpRecordSettlementInput struct {
	GroupID    string          `json:"group_id"`
	FromMember string          `json:"from_member"`
	ToMember   string          `json:"to_member"`
	Amount     json.RawMessage `json:"amount"`
	Currency   string          `json:"currency,omitempty"`
	Method     string          `json:"method,omitempty"`
	Date       string          `json:"date,omitempty"`
	Note       string          `json:"note,omitempty"`
	FXRate     string          `json:"fx_rate,omitempty"`
	FXRateDate string          `json:"fx_rate_date,omitempty"`
}

func (s *server) mcpRecordSettlement(ctx context.Context, _ *mcp.CallToolRequest, in mcpRecordSettlementInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	note, err := validateMCPTextField("note", in.Note, maxMCPNoteRunes, true)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}

	fromMember, err := resolveMCPGroupMember(gctx.members, in.FromMember, gctx.callerID)
	if err != nil {
		return mcpErrorResult("validation_error", "from_member: "+err.Error(), nil)
	}
	toMember, err := resolveMCPGroupMember(gctx.members, in.ToMember, gctx.callerID)
	if err != nil {
		return mcpErrorResult("validation_error", "to_member: "+err.Error(), nil)
	}

	inputCurr := gctx.groupCurrency
	if strings.TrimSpace(in.Currency) != "" {
		inputCurr, err = ledger.ValidateSupportedCurrency(in.Currency)
		if err != nil {
			return mcpErrorResult("validation_error", err.Error(), nil)
		}
	}

	amountMinor, _, err := parseMCPAmountRaw(in.Amount, inputCurr, false)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}

	settledDate := strings.TrimSpace(in.Date)
	if settledDate == "" {
		settledDate = time.Now().UTC().Format("2006-01-02")
	} else {
		settledDate, err = validateISODate(settledDate)
		if err != nil {
			return mcpErrorResult("validation_error", err.Error(), nil)
		}
	}

	method := strings.ToLower(strings.TrimSpace(in.Method))
	if method == "" {
		if gctx.groupCurrency == ledger.DefaultCurrency && inputCurr == ledger.DefaultCurrency {
			method = "venmo"
		} else {
			method = "bank"
		}
	}
	switch method {
	case "venmo", "zelle", "cash", "bank":
	default:
		return mcpErrorResult("validation_error", fmt.Sprintf("invalid method %q: must be one of venmo, zelle, cash, bank", method), nil)
	}

	var fxRatePtr, fxRateDatePtr *string
	if r := strings.TrimSpace(in.FXRate); r != "" {
		fxRatePtr = &r
	}
	if d := strings.TrimSpace(in.FXRateDate); d != "" {
		fxRateDatePtr = &d
	}

	var stIn createSettlementInput
	stIn.GroupID = gctx.group.ID
	stIn.Body.FromUserID = fromMember.ID
	stIn.Body.ToUserID = toMember.ID
	stIn.Body.AmountMinor = amountMinor
	stIn.Body.Currency = &inputCurr
	stIn.Body.FXRate = fxRatePtr
	stIn.Body.FXRateDate = fxRateDatePtr
	stIn.Body.Method = method
	stIn.Body.Note = note
	stIn.Body.SettledDate = settledDate

	out, err := s.handleCreateSettlement(ctx, &stIn)
	if err != nil {
		return mcpFromHumaError(err)
	}

	st := out.Body.Settlement
	balances := make([]map[string]any, 0, len(out.Body.Balances))
	for _, b := range out.Body.Balances {
		balances = append(balances, map[string]any{
			"user_id":           b.UserID,
			"name":              b.Name,
			"balance_minor":     b.BalanceMinor,
			"currency":          gctx.groupCurrency,
			"balance_formatted": formatMCPSignedMoney(b.BalanceMinor, gctx.groupCurrency),
		})
	}
	transfers := make([]map[string]any, 0, len(out.Body.SimplifiedTransfers))
	for _, tr := range out.Body.SimplifiedTransfers {
		transfers = append(transfers, map[string]any{
			"from_user_id":     tr.FromUserID,
			"from_name":        tr.FromName,
			"to_user_id":       tr.ToUserID,
			"to_name":          tr.ToName,
			"amount_minor":     tr.AmountMinor,
			"currency":         gctx.groupCurrency,
			"amount_formatted": formatMCPMoney(tr.AmountMinor, gctx.groupCurrency),
		})
	}
	checkpoints := make([]map[string]any, 0, len(out.Body.NewCheckpoints))
	for _, cp := range out.Body.NewCheckpoints {
		checkpoints = append(checkpoints, map[string]any{
			"id":           cp.ID,
			"user_id":      cp.UserID,
			"user_name":    gctx.members.Names[cp.UserID],
			"seq":          cp.Seq,
			"label":        cp.Label,
			"settled_date": cp.SettledDate,
		})
	}

	payload := map[string]any{
		"status":               "recorded",
		"id":                   st.ID,
		"group_id":             st.GroupID,
		"from_user_id":         st.FromUserID,
		"from_name":            st.FromName,
		"to_user_id":           st.ToUserID,
		"to_name":              st.ToName,
		"amount_minor":         st.AmountMinor,
		"currency":             st.Currency,
		"amount_formatted":     formatMCPMoney(st.AmountMinor, st.Currency),
		"method":               st.Method,
		"note":                 st.Note,
		"settled_date":         st.SettledDate,
		"new_checkpoints":      checkpoints,
		"balances":             balances,
		"simplified_transfers": transfers,
		"url":                  mcpGroupLedgerURL(s.publicURL, gctx.group.ID),
	}
	if st.OriginalAmountMinor != nil && st.OriginalCurrency != "" {
		payload["original_amount_minor"] = *st.OriginalAmountMinor
		payload["original_currency"] = st.OriginalCurrency
		payload["original_amount_formatted"] = formatMCPMoney(*st.OriginalAmountMinor, st.OriginalCurrency)
		payload["fx_rate"] = st.FXRate
		payload["fx_rate_date"] = st.FXRateDate
		payload["fx_source"] = st.FXSource
	}
	return mcpJSONResult(payload)
}

// ---------------------------------------------------------------------------
// 7. confirm_recurring_bill
// ---------------------------------------------------------------------------

type mcpConfirmRecurringBillInput struct {
	GroupID         string          `json:"group_id"`
	RuleID          string          `json:"rule_id"`
	ExpectedRunDate string          `json:"expected_run_date"`
	Amount          json.RawMessage `json:"amount,omitempty"`
	Date            string          `json:"date,omitempty"`
	PaidBy          string          `json:"paid_by,omitempty"`
	Note            string          `json:"note,omitempty"`
}

func (s *server) mcpConfirmRecurringBill(ctx context.Context, _ *mcp.CallToolRequest, in mcpConfirmRecurringBillInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	ruleID := strings.TrimSpace(in.RuleID)
	if groupID == "" || ruleID == "" {
		return mcpErrorResult("validation_error", "group_id and rule_id are required", nil)
	}
	expectedRunDate, err := validateISODate(in.ExpectedRunDate)
	if err != nil {
		return mcpErrorResult("validation_error", "expected_run_date is required (YYYY-MM-DD): "+err.Error(), nil)
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	note, err := validateMCPTextField("note", in.Note, maxMCPNoteRunes, true)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}

	var confirmIn confirmRecurringInput
	confirmIn.GroupID = gctx.group.ID
	confirmIn.RuleID = ruleID
	confirmIn.Body.ExpectedRunDate = expectedRunDate
	confirmIn.Body.Note = note

	if isRawJSONSet(in.Amount) {
		minor, _, err := parseMCPAmountRaw(in.Amount, gctx.groupCurrency, false)
		if err != nil {
			return mcpErrorResult("validation_error", err.Error(), nil)
		}
		confirmIn.Body.AmountMinor = &minor
	}
	if strings.TrimSpace(in.Date) != "" {
		d, err := validateISODate(in.Date)
		if err != nil {
			return mcpErrorResult("validation_error", err.Error(), nil)
		}
		confirmIn.Body.ExpenseDate = &d
	}
	if strings.TrimSpace(in.PaidBy) != "" {
		m, err := resolveMCPGroupMember(gctx.members, in.PaidBy, gctx.callerID)
		if err != nil {
			return mcpErrorResult("validation_error", "paid_by: "+err.Error(), nil)
		}
		confirmIn.Body.PaidByUserID = &m.ID
	}

	out, err := s.handleConfirmRecurring(ctx, &confirmIn)
	if err != nil {
		return mcpFromHumaError(err)
	}

	rule := out.Body.Rule
	return mcpJSONResult(map[string]any{
		"status":  "confirmed",
		"expense": s.buildMCPExpenseWriteResponse(out.Body.Expense, gctx.group.ID, "created", gctx.members.Names),
		"rule": map[string]any{
			"id":               rule.ID,
			"payee":            rule.Payee,
			"amount_minor":     rule.AmountMinor,
			"currency":         rule.Currency,
			"amount_formatted": formatMCPMoney(rule.AmountMinor, rule.Currency),
			"frequency":        rule.Frequency,
			"next_run_date":    rule.NextRunDate,
			"is_due":           rule.IsDue,
			"url":              mcpRecurringRuleURL(s.publicURL, gctx.group.ID, rule.ID),
		},
		"url": mcpExpenseURL(s.publicURL, gctx.group.ID, out.Body.Expense.ID),
	})
}

// ---------------------------------------------------------------------------
// 8. update_group_categories
// ---------------------------------------------------------------------------

type mcpUpdateGroupCategoriesInput struct {
	GroupID       string             `json:"group_id"`
	Categories    *[]string          `json:"categories,omitempty"`
	CategoryIcons *map[string]string `json:"category_icons,omitempty"`
	Add           *[]string          `json:"add,omitempty"`
	Remove        *[]string          `json:"remove,omitempty"`
}

func computeIncrementalCategories(current, add, remove []string) ([]string, error) {
	removeSet := make(map[string]struct{}, len(remove))
	for _, raw := range remove {
		if containsControlChar(raw) {
			return nil, errors.New("category name must not contain control characters")
		}
		cleaned := strings.Join(strings.Fields(raw), " ")
		if cleaned == "" {
			return nil, errors.New("category name must not be empty")
		}
		lower := strings.ToLower(cleaned)
		if lower == strings.ToLower(ledger.DefaultFallbackCategory) {
			continue
		}
		removeSet[lower] = struct{}{}
	}
	next := make([]string, 0, len(current)+len(add))
	for _, c := range current {
		if _, drop := removeSet[strings.ToLower(c)]; drop {
			continue
		}
		next = append(next, c)
	}
	for _, raw := range add {
		if containsControlChar(raw) {
			return nil, errors.New("category name must not contain control characters")
		}
		next = append(next, raw)
	}
	return ledger.NormalizeGroupCategories(next)
}

func (s *server) mcpUpdateGroupCategories(ctx context.Context, _ *mcp.CallToolRequest, in mcpUpdateGroupCategoriesInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	hasCategories := in.Categories != nil
	hasIncremental := in.Add != nil || in.Remove != nil
	hasIcons := in.CategoryIcons != nil
	if hasCategories && hasIncremental {
		return mcpErrorResult("validation_error", "provide either categories (full replacement list) or add/remove, not both", nil)
	}
	if !hasCategories && !hasIncremental && !hasIcons {
		return mcpErrorResult("validation_error", "provide categories, add/remove, or category_icons", nil)
	}

	var validatedIconInput map[string]string
	if hasIcons {
		normIcons, err := ledger.NormalizeCategoryIconMap(*in.CategoryIcons)
		if err != nil {
			return mcpErrorResult("validation_error", err.Error(), nil)
		}
		if !hasCategories && !hasIncremental && len(normIcons) == 0 {
			return mcpErrorResult("validation_error", "provide at least one entry in category_icons", nil)
		}
		validatedIconInput = normIcons
	}

	var (
		validatedFull      []string
		validatedFullIcons map[string]string
	)
	if hasCategories {
		if len(*in.Categories) == 0 {
			return mcpErrorResult("validation_error", "categories must not be empty; provide at least one category or use add/remove", nil)
		}
		if len(*in.Categories) > ledger.MaxGroupCategories {
			return mcpErrorResult("validation_error", fmt.Sprintf("at most %d categories are allowed per group", ledger.MaxGroupCategories), nil)
		}
		if hasIcons {
			normCats, normIcons, err := ledger.NormalizeGroupCategoriesWithIcons(*in.Categories, validatedIconInput)
			if err != nil {
				return mcpErrorResult("validation_error", err.Error(), nil)
			}
			validatedFull = normCats
			validatedFullIcons = normIcons
		} else {
			normCats, err := ledger.NormalizeGroupCategories(*in.Categories)
			if err != nil {
				return mcpErrorResult("validation_error", err.Error(), nil)
			}
			validatedFull = normCats
		}
	}

	var addList, removeList []string
	if hasIncremental {
		if in.Add != nil {
			if len(*in.Add) > ledger.MaxGroupCategories {
				return mcpErrorResult("validation_error", fmt.Sprintf("at most %d categories may be added per call", ledger.MaxGroupCategories), nil)
			}
			addList = *in.Add
		}
		if in.Remove != nil {
			if len(*in.Remove) > ledger.MaxGroupCategories {
				return mcpErrorResult("validation_error", fmt.Sprintf("at most %d categories may be removed per call", ledger.MaxGroupCategories), nil)
			}
			removeList = *in.Remove
		}
		if len(addList) == 0 && len(removeList) == 0 && !hasIcons {
			return mcpErrorResult("validation_error", "provide at least one category in add or remove", nil)
		}
	}

	var (
		prevCats  []string
		prevIcons map[string]string
		newCats   []string
		newIcons  map[string]string
		changed   bool
		actorID   string
		groupName string
		pushBody  string
	)
	err := s.runWriteConnTx(ctx, func(ctx context.Context, conn *sql.Conn, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		prevCats = parseGroupCategoriesJSON(group.CategoriesJson)
		prevIcons = parseGroupCategoryIconsJSON(group.CategoryIconsJson, prevCats)

		switch {
		case hasCategories && hasIcons:
			newCats = validatedFull
			newIcons = validatedFullIcons
		case hasCategories:
			retainedIcons := make(map[string]string, len(validatedFull))
			for _, c := range validatedFull {
				if v, ok := prevIcons[c]; ok {
					retainedIcons[c] = v
				}
			}
			normCats, normIcons, err := ledger.NormalizeGroupCategoriesWithIcons(validatedFull, retainedIcons)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			newCats = normCats
			newIcons = normIcons
		case hasIncremental:
			computed, err := computeIncrementalCategories(prevCats, addList, removeList)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			merged := make(map[string]string, len(computed))
			for _, c := range computed {
				if v, ok := prevIcons[c]; ok {
					merged[c] = v
				}
			}
			for k, v := range validatedIconInput {
				resolved, err := ledger.ResolveCategory(k, computed)
				if err != nil {
					return huma.Error422UnprocessableEntity(err.Error())
				}
				merged[resolved] = v
			}
			normCats, normIcons, err := ledger.NormalizeGroupCategoriesWithIcons(computed, merged)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			newCats = normCats
			newIcons = normIcons
		default:
			merged := ledger.CloneCategoryIcons(prevIcons)
			for k, v := range validatedIconInput {
				resolved, err := ledger.ResolveCategory(k, prevCats)
				if err != nil {
					return huma.Error422UnprocessableEntity(err.Error())
				}
				merged[resolved] = v
			}
			normCats, normIcons, err := ledger.NormalizeGroupCategoriesWithIcons(prevCats, merged)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			newCats = normCats
			newIcons = normIcons
		}

		oldSimplify := group.SimplifyDebts == 1
		oldCurrency := strings.TrimSpace(group.Currency)
		if oldCurrency == "" {
			oldCurrency = ledger.DefaultCurrency
		}

		updated, didChange, body, err := s.applyGroupDetailsUpdateTx(
			ctx, conn, q, caller, group,
			group.Name, group.Icon, oldSimplify, oldCurrency, newCats, newIcons,
		)
		if err != nil {
			return err
		}
		changed = didChange
		actorID = caller.ID
		groupName = updated.Name
		pushBody = body
		newCats = parseGroupCategoriesJSON(updated.CategoriesJson)
		newIcons = parseGroupCategoryIconsJSON(updated.CategoryIconsJson, newCats)
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp update_group_categories failed: %v", err)
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to update group categories")
	}

	if changed {
		s.notifyGroupChanged(groupID)
	}
	if pushBody != "" {
		s.notifyGroup(ctx, groupID, actorID, push.Message{
			Title: groupName,
			Body:  truncateRunes(pushBody, maxPushBodyRunes),
			URL:   groupSettingsURL(groupID),
			Tag:   "group-" + groupID,
		})
	}

	return mcpJSONResult(map[string]any{
		"group_id":                groupID,
		"categories":              newCats,
		"category_icons":          newIcons,
		"previous_categories":     prevCats,
		"previous_category_icons": prevIcons,
		"changed":                 changed,
		"url":                     mcpGroupSettingsURL(s.publicURL, groupID),
	})
}
