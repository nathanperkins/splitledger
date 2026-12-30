package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

// ---------------------------------------------------------------------------
// Shared write helpers
// ---------------------------------------------------------------------------

type mcpSplitEntry struct {
	Member  string          `json:"member"`
	Amount  json.RawMessage `json:"amount,omitempty"`
	Percent *float64        `json:"percent,omitempty"`
	Shares  *float64        `json:"shares,omitempty"`
}

type mcpExpenseItemEntry struct {
	ID             string          `json:"id,omitempty"`
	Name           string          `json:"name"`
	Amount         json.RawMessage `json:"amount"`
	Quantity       *int            `json:"quantity,omitempty"`
	AssignedTo     []string        `json:"assigned_to,omitempty"`
	Category       *string         `json:"category,omitempty"`
	AllocationMode *string         `json:"allocation_mode,omitempty"`
}

func isRawJSONSet(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed != "" && trimmed != "null"
}

func validateMCPTextField(label, raw string, maxRunes int, allowNewlines bool) (string, error) {
	if allowNewlines {
		for _, r := range raw {
			if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
				return "", fmt.Errorf("%s must not contain control characters", label)
			}
		}
	} else if containsControlChar(raw) {
		return "", fmt.Errorf("%s must not contain control characters", label)
	}
	trimmed := strings.TrimSpace(raw)
	if utf8.RuneCountInString(trimmed) > maxRunes {
		return "", fmt.Errorf("%s must be at most %d characters", label, maxRunes)
	}
	return trimmed, nil
}

// sumMCPItemizedTotal computes sum(item.AmountMinor) + taxMinor + tipMinor using big.Int.
// AmountMinor is always the line item total (never multiplied by Quantity).
func sumMCPItemizedTotal(items []ExpenseItemDTO, taxMinor, tipMinor int64) (int64, error) {
	total := new(big.Int)
	for _, it := range items {
		total.Add(total, big.NewInt(it.AmountMinor))
	}
	total.Add(total, big.NewInt(taxMinor))
	total.Add(total, big.NewInt(tipMinor))
	if !total.IsInt64() || total.Int64() > ledger.MaxLedgerAmountMinor {
		return 0, fmt.Errorf("itemized total exceeds maximum ledger amount %d", ledger.MaxLedgerAmountMinor)
	}
	return total.Int64(), nil
}

type mcpGroupCtx struct {
	callerID      string
	group         sqlc.Group
	groupCurrency string
	members       groupMembersData
}

func (s *server) loadMCPGroupContext(ctx context.Context, groupID string) (mcpGroupCtx, error) {
	var out mcpGroupCtx
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		curr := strings.TrimSpace(group.Currency)
		if curr == "" {
			curr = ledger.DefaultCurrency
		}
		out = mcpGroupCtx{
			callerID:      caller.ID,
			group:         group,
			groupCurrency: curr,
			members:       members,
		}
		return nil
	})
	return out, err
}

func (s *server) mcpWindowGuard(now time.Time, outsideWin **mcpWindowMeta) expenseWindowGuard {
	return func(ctx context.Context, q *sqlc.Queries, caller *sqlc.User, group sqlc.Group, existing sqlc.Expense, spRows []sqlc.ExpenseSplit) error {
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}
		if !win.IsExpenseVisible(existing, spRows) {
			meta := win.Meta()
			*outsideWin = &meta
			return errMCPOutsideWindow
		}
		return nil
	}
}

func (s *server) checkMCPExpenseWindow(ctx context.Context, groupID, expenseID string, now time.Time) (mcpGroupCtx, sqlc.Expense, *mcpWindowMeta, error) {
	var (
		gctx       mcpGroupCtx
		exp        sqlc.Expense
		outsideWin *mcpWindowMeta
	)
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		row, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      expenseID,
			GroupID: group.ID,
		})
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
			outsideWin = &meta
			return nil
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		curr := strings.TrimSpace(group.Currency)
		if curr == "" {
			curr = ledger.DefaultCurrency
		}
		gctx = mcpGroupCtx{
			callerID:      caller.ID,
			group:         group,
			groupCurrency: curr,
			members:       members,
		}
		exp = row
		return nil
	})
	return gctx, exp, outsideWin, err
}

type parsedMCPSplits struct {
	participants []string
	exactMinor   map[string]int64
	percents     map[string]float64
	shares       map[string]float64
}

func parseMCPSplits(mode string, entries []mcpSplitEntry, members groupMembersData, amountCurrency, callerID string) (parsedMCPSplits, error) {
	var out parsedMCPSplits
	trimmedMode := strings.TrimSpace(mode)
	if len(entries) == 0 {
		if ledger.SplitMode(trimmedMode) == ledger.SplitEqual {
			out.participants = slices.Clone(members.IDs)
		}
		return out, nil
	}
	if len(entries) > maxMCPSplitEntries {
		return out, fmt.Errorf("at most %d split entries are allowed", maxMCPSplitEntries)
	}
	if trimmedMode == "" {
		return out, errors.New("split_mode is required when splits are provided")
	}

	switch ledger.SplitMode(trimmedMode) {
	case ledger.SplitEqual:
		seen := make(map[string]bool, len(entries))
		out.participants = make([]string, 0, len(entries))
		for _, sp := range entries {
			m, err := resolveMCPGroupMember(members, sp.Member, callerID)
			if err != nil {
				return out, err
			}
			if seen[m.ID] {
				return out, fmt.Errorf("duplicate member %q in splits", m.Name)
			}
			seen[m.ID] = true
			out.participants = append(out.participants, m.ID)
		}
	case ledger.SplitExact:
		out.exactMinor = make(map[string]int64, len(entries))
		for _, sp := range entries {
			m, err := resolveMCPGroupMember(members, sp.Member, callerID)
			if err != nil {
				return out, err
			}
			if _, dup := out.exactMinor[m.ID]; dup {
				return out, fmt.Errorf("duplicate member %q in splits", m.Name)
			}
			if !isRawJSONSet(sp.Amount) {
				return out, fmt.Errorf("splits entry for %q requires amount in exact mode", m.Name)
			}
			minor, _, err := parseMCPAmountRaw(sp.Amount, amountCurrency, true)
			if err != nil {
				return out, fmt.Errorf("split amount for %q: %w", m.Name, err)
			}
			out.exactMinor[m.ID] = minor
		}
	case ledger.SplitPercent:
		out.percents = make(map[string]float64, len(entries))
		for _, sp := range entries {
			m, err := resolveMCPGroupMember(members, sp.Member, callerID)
			if err != nil {
				return out, err
			}
			if _, dup := out.percents[m.ID]; dup {
				return out, fmt.Errorf("duplicate member %q in splits", m.Name)
			}
			if sp.Percent == nil {
				return out, fmt.Errorf("splits entry for %q requires percent in percent mode", m.Name)
			}
			out.percents[m.ID] = *sp.Percent
		}
	case ledger.SplitShares:
		out.shares = make(map[string]float64, len(entries))
		for _, sp := range entries {
			m, err := resolveMCPGroupMember(members, sp.Member, callerID)
			if err != nil {
				return out, err
			}
			if _, dup := out.shares[m.ID]; dup {
				return out, fmt.Errorf("duplicate member %q in splits", m.Name)
			}
			if sp.Shares == nil {
				return out, fmt.Errorf("splits entry for %q requires shares in shares mode", m.Name)
			}
			out.shares[m.ID] = *sp.Shares
		}
	case ledger.SplitItemized:
		return out, errors.New("itemized mode uses items[] (with assigned_to[]) rather than splits[]")
	case ledger.SplitPersonal:
		return out, errors.New("personal mode assigns 100% to paid_by and does not accept splits[]")
	default:
		return out, fmt.Errorf("invalid split_mode %q", trimmedMode)
	}
	return out, nil
}

func parseMCPItems(entries []mcpExpenseItemEntry, members groupMembersData, currency string, existingByID map[string]sqlc.ExpenseItem, callerID string) ([]ExpenseItemDTO, error) {
	if len(entries) > maxExpenseItems {
		return nil, fmt.Errorf("at most %d items are allowed per expense", maxExpenseItems)
	}
	out := make([]ExpenseItemDTO, 0, len(entries))
	for i, it := range entries {
		var itemID string
		if it.ID != "" {
			if containsControlChar(it.ID) {
				return nil, fmt.Errorf("items[%d].id must not contain control characters", i)
			}
			itemID = strings.TrimSpace(it.ID)
			if utf8.RuneCountInString(itemID) > maxMCPExpenseItemIDRunes {
				return nil, fmt.Errorf("items[%d].id must be at most %d characters", i, maxMCPExpenseItemIDRunes)
			}
		}
		if containsControlChar(it.Name) {
			return nil, fmt.Errorf("items[%d].name must not contain control characters", i)
		}
		name := strings.TrimSpace(it.Name)
		if name == "" {
			return nil, fmt.Errorf("items[%d].name is required", i)
		}
		if utf8.RuneCountInString(name) > maxExpenseItemName {
			return nil, fmt.Errorf("items[%d].name must be at most %d characters", i, maxExpenseItemName)
		}
		allocMode := ledger.ItemAllocationAssigned
		if it.AllocationMode == nil {
			if itemID != "" && existingByID != nil {
				if prev, ok := existingByID[itemID]; ok {
					allocMode = ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(prev.AllocationMode)))
				}
			}
		} else {
			if containsControlChar(*it.AllocationMode) {
				return nil, fmt.Errorf("items[%d].allocation_mode must not contain control characters", i)
			}
			allocMode = ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(*it.AllocationMode)))
			if !allocMode.Valid() {
				return nil, fmt.Errorf("items[%d].allocation_mode must be \"assigned\" or \"proportional\"", i)
			}
		}
		if !isRawJSONSet(it.Amount) {
			return nil, fmt.Errorf("items[%d].amount is required", i)
		}
		var (
			amtMinor int64
			err      error
		)
		if allocMode == ledger.ItemAllocationProportional {
			amtMinor, _, err = parseMCPSignedAmountRaw(it.Amount, currency, true)
		} else {
			amtMinor, _, err = parseMCPAmountRaw(it.Amount, currency, true)
		}
		if err != nil {
			return nil, fmt.Errorf("items[%d].amount: %w", i, err)
		}
		qty := 1
		if it.Quantity != nil {
			if *it.Quantity < 1 || *it.Quantity > maxExpenseItemQty {
				return nil, fmt.Errorf("items[%d].quantity must be between 1 and %d", i, maxExpenseItemQty)
			}
			qty = *it.Quantity
		}
		if len(it.AssignedTo) > maxMCPSplitEntries {
			return nil, fmt.Errorf("items[%d].assigned_to must contain at most %d members", i, maxMCPSplitEntries)
		}
		assigned := make([]string, 0, len(it.AssignedTo))
		for _, ref := range it.AssignedTo {
			m, err := resolveMCPGroupMember(members, ref, callerID)
			if err != nil {
				return nil, fmt.Errorf("items[%d].assigned_to: %w", i, err)
			}
			assigned = append(assigned, m.ID)
		}
		var itemCat string
		if it.Category == nil {
			if itemID != "" && existingByID != nil {
				if prev, ok := existingByID[itemID]; ok {
					itemCat = prev.Category
				}
			}
		} else if *it.Category != "" {
			if containsControlChar(*it.Category) {
				return nil, fmt.Errorf("items[%d].category must not contain control characters", i)
			}
			itemCat = strings.Join(strings.Fields(*it.Category), " ")
			if utf8.RuneCountInString(itemCat) > ledger.MaxCategoryRunes {
				return nil, fmt.Errorf("items[%d].category must be at most %d characters", i, ledger.MaxCategoryRunes)
			}
		}
		if allocMode == ledger.ItemAllocationProportional && len(assigned) > 0 {
			return nil, fmt.Errorf("items[%d].assigned_to is not allowed for proportional items", i)
		}
		if allocMode == ledger.ItemAllocationProportional && amtMinor < 0 && strings.TrimSpace(itemCat) != "" {
			return nil, fmt.Errorf("items[%d].category is not allowed on negative proportional items", i)
		}
		out = append(out, ExpenseItemDTO{
			ID:              itemID,
			Name:            name,
			AmountMinor:     amtMinor,
			Quantity:        qty,
			AssignedUserIDs: assigned,
			Category:        itemCat,
			AllocationMode:  string(allocMode),
		})
	}
	return out, nil
}

func validateMCPPersonalItems(entries []mcpExpenseItemEntry) error {
	for i, it := range entries {
		if len(it.AssignedTo) > 0 {
			return fmt.Errorf("items[%d].assigned_to is not allowed for personal expenses", i)
		}
	}
	return nil
}

func (s *server) buildMCPExpenseWriteResponse(detail ExpenseDetailDTO, groupID, status string, memberNames map[string]string) map[string]any {
	splits := make([]map[string]any, 0, len(detail.Splits))
	for _, sp := range detail.Splits {
		splits = append(splits, map[string]any{
			"user_id":        sp.UserID,
			"user_name":      sp.UserName,
			"owed_minor":     sp.OwedMinor,
			"owed_formatted": formatMCPMoney(sp.OwedMinor, detail.Currency),
			"share_value":    sp.ShareValue,
		})
	}

	items := make([]map[string]any, 0, len(detail.Items))
	for _, it := range detail.Items {
		entry := map[string]any{
			"id":                it.ID,
			"name":              it.Name,
			"amount_minor":      it.AmountMinor,
			"amount_formatted":  formatMCPMoney(it.AmountMinor, detail.Currency),
			"quantity":          it.Quantity,
			"assigned_to":       it.AssignedUserIDs,
			"assigned_to_names": mcpAssignedUserNames(it.AssignedUserIDs, memberNames),
			"allocation_mode":   it.AllocationMode,
		}
		if it.Category != "" {
			entry["category"] = it.Category
		}
		items = append(items, entry)
	}

	payload := map[string]any{
		"status":             status,
		"id":                 detail.ID,
		"group_id":           detail.GroupID,
		"payee":              detail.Payee,
		"description":        detail.Description,
		"category":           detail.Category,
		"tags":               detail.Tags,
		"metadata":           nonNilMetadata(detail.Metadata),
		"expense_date":       detail.ExpenseDate,
		"amount_minor":       detail.AmountMinor,
		"currency":           detail.Currency,
		"amount_formatted":   formatMCPMoney(detail.AmountMinor, detail.Currency),
		"tax_minor":          detail.TaxMinor,
		"tax_formatted":      formatMCPMoney(detail.TaxMinor, detail.Currency),
		"tip_minor":          detail.TipMinor,
		"tip_formatted":      formatMCPMoney(detail.TipMinor, detail.Currency),
		"paid_by_user_id":    detail.PaidByUserID,
		"paid_by_name":       detail.PaidByName,
		"split_mode":         detail.SplitMode,
		"user_net_minor":     detail.UserNetMinor,
		"user_net_formatted": formatMCPSignedMoney(detail.UserNetMinor, detail.Currency),
		"settlement_status":  detail.SettlementStatus,
		"has_receipt":        detail.ReceiptURI != "",
		"splits":             splits,
		"items":              items,
		"url":                mcpExpenseURL(s.publicURL, groupID, detail.ID),
	}
	if len(detail.CategoryBreakdown) > 0 {
		payload["category_breakdown"] = formatMCPCategoryBreakdown(detail.CategoryBreakdown, detail.Currency)
	}
	if detail.DeletedAt != "" {
		payload["deleted_at"] = detail.DeletedAt
	}
	if detail.OpenAdjustment != nil {
		payload["open_adjustment"] = detail.OpenAdjustment
	}
	if len(detail.Adjustments) > 0 {
		payload["adjustments"] = detail.Adjustments
	}
	if detail.RecurringRuleID != "" {
		payload["recurring_rule_id"] = detail.RecurringRuleID
	}
	if detail.OriginalAmountMinor != nil && detail.OriginalCurrency != "" {
		payload["original_amount_minor"] = *detail.OriginalAmountMinor
		payload["original_currency"] = detail.OriginalCurrency
		payload["original_amount_formatted"] = formatMCPMoney(*detail.OriginalAmountMinor, detail.OriginalCurrency)
		payload["fx_rate"] = detail.FXRate
		payload["fx_rate_date"] = detail.FXRateDate
		payload["fx_source"] = detail.FXSource
	}
	return payload
}
