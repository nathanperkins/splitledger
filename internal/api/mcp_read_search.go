package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

// ---------------------------------------------------------------------------
// 3. search_expenses
// ---------------------------------------------------------------------------

type mcpSearchExpensesInput struct {
	GroupID           string   `json:"group_id" jsonschema:"Group identifier."`
	Query             string   `json:"query,omitempty" jsonschema:"Optional search text matching payee, description, category, metadata, comments, or amount."`
	Tag               string   `json:"tag,omitempty" jsonschema:"Optional tag filter."`
	Category          string   `json:"category,omitempty" jsonschema:"Optional category filter."`
	DateFrom          string   `json:"date_from,omitempty" jsonschema:"Optional inclusive start date (YYYY-MM-DD)."`
	DateTo            string   `json:"date_to,omitempty" jsonschema:"Optional inclusive end date (YYYY-MM-DD)."`
	Payer             string   `json:"payer,omitempty" jsonschema:"Optional payer user_id, email, or unique display name."`
	Settled           *bool    `json:"settled,omitempty" jsonschema:"Optional filter: true for settled items only, false for open-cycle items only."`
	IncludeRefunds    *bool    `json:"include_refunds,omitempty" jsonschema:"Whether to include linked refunds (default true)."`
	Untagged          *bool    `json:"untagged,omitempty" jsonschema:"Optional filter: true for items with no tags, false for items with at least one tag (mutually exclusive with tag when true)."`
	ExcludeCategories []string `json:"exclude_categories,omitempty" jsonschema:"Optional list of categories to exclude (case-insensitive; slice-aware on mixed-category receipts)."`
	ExcludeTags       []string `json:"exclude_tags,omitempty" jsonschema:"Optional list of tags to exclude."`
	ExcludeUntagged   bool     `json:"exclude_untagged,omitempty" jsonschema:"Optional filter: when true, excludes items with no tags."`
	HasReceipt        *bool    `json:"has_receipt,omitempty" jsonschema:"Optional filter: true for expenses with receipts, false without (excludes refunds)."`
	RefundStatus      string   `json:"refund_status,omitempty" jsonschema:"Optional filter: return matching refund items only (pending or confirmed)."`
	Recurring         *bool    `json:"recurring,omitempty" jsonschema:"Optional filter: true for recurring items, false for non-recurring items."`
	SplitMode         string   `json:"split_mode,omitempty" jsonschema:"Optional filter: shared, personal, equal, exact, percent, shares, or itemized."`
	SortBy            string   `json:"sort_by,omitempty" jsonschema:"Optional sort order: \"date\" (default, newest first) or \"amount\" (highest group-currency amount first)."`
	Limit             int      `json:"limit,omitempty" jsonschema:"Max items to return (default 25, max 100)."`
	Cursor            string   `json:"cursor,omitempty" jsonschema:"Opaque pagination cursor from a previous call."`
}

type mcpSearchExpenseFilter struct {
	Query             string
	Tag               string
	Category          string
	ExcludeCategories []string
	ExcludeTags       []string
	ExcludeUntagged   bool
	DateFrom          string
	DateTo            string
	PayerRef          string
	Settled           *bool
	IncludeRefunds    bool
	Untagged          *bool
	HasReceipt        *bool
	RefundStatus      string
	Recurring         *bool
	SplitMode         string
	SortBy            string
	Limit             int
	Cursor            *mcpCursorPayload
}

type mcpCategoryBreakdownEntry struct {
	Category        string `json:"category"`
	AmountMinor     int64  `json:"amount_minor"`
	AmountFormatted string `json:"amount_formatted"`
}

func formatMCPCategoryBreakdown(slices []ExpenseCategorySliceDTO, currency string) []mcpCategoryBreakdownEntry {
	if len(slices) == 0 {
		return nil
	}
	out := make([]mcpCategoryBreakdownEntry, len(slices))
	for i, sl := range slices {
		out[i] = mcpCategoryBreakdownEntry{
			Category:        sl.Category,
			AmountMinor:     sl.AmountMinor,
			AmountFormatted: formatMCPMoney(sl.AmountMinor, currency),
		}
	}
	return out
}

func (item mcpSearchItem) categorySlicesOrDefault() []ExpenseCategorySliceDTO {
	if len(item.CategoryBreakdown) > 0 {
		out := make([]ExpenseCategorySliceDTO, len(item.CategoryBreakdown))
		for i, sl := range item.CategoryBreakdown {
			out[i] = ExpenseCategorySliceDTO{Category: sl.Category, AmountMinor: sl.AmountMinor}
		}
		return out
	}
	cat := strings.TrimSpace(item.Category)
	if cat == "" {
		cat = ledger.DefaultFallbackCategory
	}
	return []ExpenseCategorySliceDTO{{Category: cat, AmountMinor: item.AmountMinor}}
}

type mcpSearchItem struct {
	ItemType                     string                      `json:"item_type"`
	ID                           string                      `json:"id"`
	ParentExpenseID              string                      `json:"parent_expense_id,omitempty"`
	Date                         string                      `json:"date"`
	Payee                        string                      `json:"payee,omitempty"`
	Description                  string                      `json:"description,omitempty"`
	Note                         string                      `json:"note,omitempty"`
	Title                        string                      `json:"title"`
	Category                     string                      `json:"category"`
	CategoryBreakdown            []mcpCategoryBreakdownEntry `json:"category_breakdown,omitempty"`
	Tags                         []string                    `json:"tags"`
	Metadata                     map[string]string           `json:"metadata"`
	AmountMinor                  int64                       `json:"amount_minor"`
	Currency                     string                      `json:"currency"`
	AmountFormatted              string                      `json:"amount_formatted"`
	OriginalAmountMinor          *int64                      `json:"original_amount_minor,omitempty"`
	OriginalCurrency             string                      `json:"original_currency,omitempty"`
	PaidByUserID                 string                      `json:"paid_by_user_id"`
	PaidByName                   string                      `json:"paid_by_name"`
	SplitMode                    string                      `json:"split_mode,omitempty"`
	Status                       string                      `json:"status,omitempty"`
	RefundStatus                 string                      `json:"refund_status,omitempty"`
	AgeDays                      *int                        `json:"age_days,omitempty"`
	HasReceipt                   *bool                       `json:"has_receipt,omitempty"`
	CommentCount                 *int                        `json:"comment_count,omitempty"`
	RefundCount                  *int                        `json:"refund_count,omitempty"`
	RecurringRuleID              string                      `json:"recurring_rule_id,omitempty"`
	UserNetMinor                 int64                       `json:"user_net_minor"`
	UserNetFormatted             string                      `json:"user_net_formatted"`
	Settled                      bool                        `json:"settled"`
	HasOpenAdjustment            bool                        `json:"has_open_adjustment,omitempty"`
	OpenAdjustmentDeltaMinor     int64                       `json:"open_adjustment_delta_minor,omitempty"`
	OpenAdjustmentDeltaFormatted string                      `json:"open_adjustment_delta_formatted,omitempty"`
	CreatedAt                    string                      `json:"created_at"`
	URL                          string                      `json:"url,omitempty"`
}

type mcpSearchCategorySummary struct {
	Category   string `json:"category"`
	Count      int    `json:"count"`
	TotalMinor int64  `json:"total_minor"`
	Total      string `json:"total"`
}

type mcpSearchPayerSummary struct {
	UserID     string `json:"user_id"`
	Name       string `json:"name"`
	Count      int    `json:"count"`
	TotalMinor int64  `json:"total_minor"`
	Total      string `json:"total"`
}

type mcpSearchSummary struct {
	MatchedCount             int                        `json:"matched_count"`
	ExpenseCount             int                        `json:"expense_count"`
	RefundCount              int                        `json:"refund_count"`
	Currency                 string                     `json:"currency"`
	GrossTotalMinor          int64                      `json:"gross_total_minor"`
	GrossTotal               string                     `json:"gross_total"`
	RefundsTotalMinor        int64                      `json:"refunds_total_minor"`
	RefundsTotal             string                     `json:"refunds_total"`
	PendingRefundsTotalMinor int64                      `json:"pending_refunds_total_minor"`
	PendingRefundsTotal      string                     `json:"pending_refunds_total"`
	NetTotalMinor            int64                      `json:"net_total_minor"`
	NetTotal                 string                     `json:"net_total"`
	ByCategory               []mcpSearchCategorySummary `json:"by_category"`
	ByPayer                  []mcpSearchPayerSummary    `json:"by_payer"`
}

func computeMCPSearchSummary(matched []mcpSearchItem, groupCurr, filterCategory string, excludeCategories []string) mcpSearchSummary {
	var (
		expenseCount        int
		refundCount         int
		grossMinor          int64
		confirmedRefunds    int64
		pendingRefundsMinor int64
	)
	includeCats := ledger.NormalizeSpendingCategoryFilters(nil, filterCategory)
	excludeCats := ledger.NormalizeSpendingCategoryFilters(excludeCategories, "")
	hasCatFilter := len(includeCats) > 0 || len(excludeCats) > 0

	type catEntry struct {
		category   string
		count      int
		totalMinor int64
	}
	type payerEntry struct {
		userID     string
		name       string
		count      int
		totalMinor int64
	}
	catMap := make(map[string]*catEntry)
	payerMap := make(map[string]*payerEntry)

	ensureCat := func(cat string) *catEntry {
		key := strings.ToLower(cat)
		e, ok := catMap[key]
		if !ok {
			e = &catEntry{category: cat}
			catMap[key] = e
		}
		return e
	}
	ensurePayer := func(userID, name string) *payerEntry {
		e, ok := payerMap[userID]
		if !ok {
			e = &payerEntry{userID: userID, name: name}
			payerMap[userID] = e
		}
		return e
	}

	for _, item := range matched {
		allSlices := item.categorySlicesOrDefault()
		var itemSlices []ExpenseCategorySliceDTO
		var matchedMinor int64
		if hasCatFilter {
			for _, sl := range allSlices {
				if ledger.MatchesSpendingCategoryFilterWithExcludes(sl.Category, includeCats, excludeCats) {
					itemSlices = append(itemSlices, sl)
					matchedMinor += sl.AmountMinor
				}
			}
		} else {
			itemSlices = allSlices
			matchedMinor = item.AmountMinor
		}

		switch item.ItemType {
		case "expense":
			expenseCount++
			grossMinor += matchedMinor
			for _, sl := range itemSlices {
				ce := ensureCat(sl.Category)
				ce.count++
				ce.totalMinor += sl.AmountMinor
			}
			pe := ensurePayer(item.PaidByUserID, item.PaidByName)
			pe.count++
			pe.totalMinor += matchedMinor
		case "refund":
			refundCount++
			if item.Status == string(ledger.RefundPending) {
				pendingRefundsMinor += matchedMinor
			} else {
				confirmedRefunds += matchedMinor
				for _, sl := range itemSlices {
					ce := ensureCat(sl.Category)
					ce.totalMinor -= sl.AmountMinor
				}
			}
		}
	}

	byCat := make([]mcpSearchCategorySummary, 0, len(catMap))
	for _, ce := range catMap {
		byCat = append(byCat, mcpSearchCategorySummary{
			Category:   ce.category,
			Count:      ce.count,
			TotalMinor: ce.totalMinor,
			Total:      formatMCPMoney(ce.totalMinor, groupCurr),
		})
	}
	slices.SortFunc(byCat, func(a, b mcpSearchCategorySummary) int {
		if a.TotalMinor != b.TotalMinor {
			if a.TotalMinor > b.TotalMinor {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Category), strings.ToLower(b.Category))
	})

	byPayer := make([]mcpSearchPayerSummary, 0, len(payerMap))
	for _, pe := range payerMap {
		byPayer = append(byPayer, mcpSearchPayerSummary{
			UserID:     pe.userID,
			Name:       pe.name,
			Count:      pe.count,
			TotalMinor: pe.totalMinor,
			Total:      formatMCPMoney(pe.totalMinor, groupCurr),
		})
	}
	slices.SortFunc(byPayer, func(a, b mcpSearchPayerSummary) int {
		if a.TotalMinor != b.TotalMinor {
			if a.TotalMinor > b.TotalMinor {
				return -1
			}
			return 1
		}
		if na, nb := strings.ToLower(a.Name), strings.ToLower(b.Name); na != nb {
			return strings.Compare(na, nb)
		}
		return strings.Compare(a.UserID, b.UserID)
	})

	netMinor := grossMinor - confirmedRefunds
	return mcpSearchSummary{
		MatchedCount:             len(matched),
		ExpenseCount:             expenseCount,
		RefundCount:              refundCount,
		Currency:                 groupCurr,
		GrossTotalMinor:          grossMinor,
		GrossTotal:               formatMCPMoney(grossMinor, groupCurr),
		RefundsTotalMinor:        confirmedRefunds,
		RefundsTotal:             formatMCPMoney(confirmedRefunds, groupCurr),
		PendingRefundsTotalMinor: pendingRefundsMinor,
		PendingRefundsTotal:      formatMCPMoney(pendingRefundsMinor, groupCurr),
		NetTotalMinor:            netMinor,
		NetTotal:                 formatMCPMoney(netMinor, groupCurr),
		ByCategory:               byCat,
		ByPayer:                  byPayer,
	}
}

func (s *server) mcpSearchExpenses(ctx context.Context, _ *mcp.CallToolRequest, in mcpSearchExpensesInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	var dateFrom, dateTo string
	if strings.TrimSpace(in.DateFrom) != "" {
		d, err := validateISODate(in.DateFrom)
		if err != nil {
			return mcpErrorResult("validation_error", "date_from: "+err.Error(), nil)
		}
		dateFrom = d
	}
	if strings.TrimSpace(in.DateTo) != "" {
		d, err := validateISODate(in.DateTo)
		if err != nil {
			return mcpErrorResult("validation_error", "date_to: "+err.Error(), nil)
		}
		dateTo = d
	}
	if dateFrom != "" && dateTo != "" && dateFrom > dateTo {
		return mcpErrorResult("validation_error", "date_from must not be after date_to", nil)
	}

	sortBy := strings.ToLower(strings.TrimSpace(in.SortBy))
	if sortBy == "" {
		sortBy = "date"
	}
	if sortBy != "date" && sortBy != "amount" {
		return mcpErrorResult("validation_error", fmt.Sprintf("invalid sort_by %q: must be \"date\" or \"amount\"", in.SortBy), nil)
	}

	cursor, err := decodeMCPCursorForSort(in.Cursor, sortBy)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	includeRefunds := true
	if in.IncludeRefunds != nil {
		includeRefunds = *in.IncludeRefunds
	}

	if in.Untagged != nil && *in.Untagged && strings.TrimSpace(in.Tag) != "" {
		return mcpErrorResult("validation_error", "untagged=true and tag cannot be used together", nil)
	}

	refundStatus := strings.ToLower(strings.TrimSpace(in.RefundStatus))
	if refundStatus != "" {
		if refundStatus != string(ledger.RefundPending) && refundStatus != string(ledger.RefundConfirmed) {
			return mcpErrorResult("validation_error", fmt.Sprintf("invalid refund_status %q: must be \"pending\" or \"confirmed\"", in.RefundStatus), nil)
		}
		if !includeRefunds {
			return mcpErrorResult("validation_error", "refund_status cannot be used when include_refunds is false", nil)
		}
		if in.HasReceipt != nil {
			return mcpErrorResult("validation_error", "refund_status cannot be used with has_receipt", nil)
		}
	}

	splitMode := strings.ToLower(strings.TrimSpace(in.SplitMode))
	if splitMode != "" {
		if _, ok := mcpValidSearchSplitModes[splitMode]; !ok {
			return mcpErrorResult("validation_error", fmt.Sprintf("invalid split_mode %q: must be one of shared, personal, equal, exact, percent, shares, itemized", in.SplitMode), nil)
		}
	}

	excludeCategories, err := validateSpendingCategoryFilters(in.ExcludeCategories, "")
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	excludeTags, err := validateSpendingTagFilters(in.ExcludeTags, "")
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}

	filter := mcpSearchExpenseFilter{
		Query:             strings.ToLower(strings.TrimSpace(in.Query)),
		Category:          strings.Join(strings.Fields(in.Category), " "),
		ExcludeCategories: excludeCategories,
		ExcludeTags:       excludeTags,
		ExcludeUntagged:   in.ExcludeUntagged,
		DateFrom:          dateFrom,
		DateTo:            dateTo,
		PayerRef:          strings.TrimSpace(in.Payer),
		Settled:           in.Settled,
		IncludeRefunds:    includeRefunds,
		Untagged:          in.Untagged,
		HasReceipt:        in.HasReceipt,
		RefundStatus:      refundStatus,
		Recurring:         in.Recurring,
		SplitMode:         splitMode,
		SortBy:            sortBy,
		Limit:             normalizeMCPLimit(in.Limit),
		Cursor:            cursor,
	}
	if strings.TrimSpace(in.Tag) != "" {
		if nt := ledger.NormalizeTags([]string{in.Tag}); len(nt) > 0 {
			filter.Tag = nt[0]
		}
	}

	now := time.Now().UTC()
	var payload map[string]any
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		items, totalCount, summary, nextCursor, hasMore, win, err := s.searchGroupItemsMCPTx(ctx, q, group, caller.ID, filter, now)
		if err != nil {
			return err
		}
		payload = map[string]any{
			"group_id":    group.ID,
			"group_name":  group.Name,
			"sort_by":     filter.SortBy,
			"items":       items,
			"total_count": totalCount,
			"summary":     summary,
			"has_more":    hasMore,
			"next_cursor": nextCursor,
			"mcp_window":  win.Meta(),
			"url":         mcpGroupLedgerURL(s.publicURL, group.ID),
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPValidation) {
			return mcpErrorResult("validation_error", strings.TrimPrefix(err.Error(), errMCPValidation.Error()+": "), nil)
		}
		return mapMCPTxError(err, "mcp search_expenses failed", "failed to search expenses")
	}

	return mcpJSONResult(payload)
}
