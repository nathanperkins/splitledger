package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

// ---------------------------------------------------------------------------
// 5. get_monthly_spending (NO history limit — aggregates only)
// ---------------------------------------------------------------------------

const maxMCPMonthlySpendingRange = 12

type mcpGetMonthlySpendingInput struct {
	GroupID      string `json:"group_id" jsonschema:"Group identifier."`
	Month        string `json:"month,omitempty" jsonschema:"Single calendar month in YYYY-MM format (no history limit; mutually exclusive with from_month/to_month)."`
	FromMonth    string `json:"from_month,omitempty" jsonschema:"Inclusive start month in YYYY-MM format for a multi-month range (1 to 12 months; requires to_month; mutually exclusive with month)."`
	ToMonth      string `json:"to_month,omitempty" jsonschema:"Inclusive end month in YYYY-MM format for a multi-month range (1 to 12 months; requires from_month; mutually exclusive with month)."`
	Category     string `json:"category,omitempty" jsonschema:"Optional category filter."`
	Tag          string `json:"tag,omitempty" jsonschema:"Optional tag filter (mutually exclusive with untagged=true)."`
	Untagged     bool   `json:"untagged,omitempty" jsonschema:"Optional filter: when true, includes only expenses (and their linked refunds) with no tags (mutually exclusive with tag)."`
	InvolvedOnly bool   `json:"involved_only,omitempty" jsonschema:"Optional filter: when true, includes only expenses (and their linked refunds) where the signed-in caller is the payer or a split participant (default false, all group spending)."`
}

func formatMCPCategorySpending(rows []CategorySpendingDTO, curr string) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, c := range rows {
		out = append(out, map[string]any{
			"category":                    c.Category,
			"gross_spend_minor":           c.GrossSpendMinor,
			"gross_spend_formatted":       formatMCPMoney(c.GrossSpendMinor, curr),
			"confirmed_refunds_minor":     c.ConfirmedRefundsMinor,
			"confirmed_refunds_formatted": formatMCPMoney(c.ConfirmedRefundsMinor, curr),
			"net_spend_minor":             c.NetSpendMinor,
			"net_spend_formatted":         formatMCPMoney(c.NetSpendMinor, curr),
			"pending_refunds_minor":       c.PendingRefundsMinor,
			"pending_refunds_formatted":   formatMCPMoney(c.PendingRefundsMinor, curr),
		})
	}
	return out
}

func formatMCPTagSpending(rows []TagSpendingDTO, curr string) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, tg := range rows {
		entry := map[string]any{
			"tag":                         tg.Tag,
			"gross_spend_minor":           tg.GrossSpendMinor,
			"gross_spend_formatted":       formatMCPMoney(tg.GrossSpendMinor, curr),
			"confirmed_refunds_minor":     tg.ConfirmedRefundsMinor,
			"confirmed_refunds_formatted": formatMCPMoney(tg.ConfirmedRefundsMinor, curr),
			"net_spend_minor":             tg.NetSpendMinor,
			"net_spend_formatted":         formatMCPMoney(tg.NetSpendMinor, curr),
			"pending_refunds_minor":       tg.PendingRefundsMinor,
			"pending_refunds_formatted":   formatMCPMoney(tg.PendingRefundsMinor, curr),
		}
		if tg.Untagged {
			entry["untagged"] = true
		}
		out = append(out, entry)
	}
	return out
}

func expandMCPMonthRange(fromMonth, toMonth string) ([]string, error) {
	fromValid, err := validateMonth(fromMonth)
	if err != nil {
		return nil, fmt.Errorf("from_month: %w", err)
	}
	toValid, err := validateMonth(toMonth)
	if err != nil {
		return nil, fmt.Errorf("to_month: %w", err)
	}
	if fromValid > toValid {
		return nil, errors.New("from_month must not be after to_month")
	}
	startTime, _ := time.Parse("2006-01", fromValid)
	endTime, _ := time.Parse("2006-01", toValid)
	months := make([]string, 0, maxMCPMonthlySpendingRange)
	for cur := startTime; !cur.After(endTime); cur = cur.AddDate(0, 1, 0) {
		months = append(months, cur.Format("2006-01"))
		if len(months) > maxMCPMonthlySpendingRange {
			return nil, fmt.Errorf("month range cannot exceed %d months", maxMCPMonthlySpendingRange)
		}
	}
	return months, nil
}

func (s *server) mcpGetMonthlySpending(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetMonthlySpendingInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	if in.Untagged && strings.TrimSpace(in.Tag) != "" {
		return mcpErrorResult("validation_error", "tag and untagged=true cannot be combined", nil)
	}

	hasMonth := strings.TrimSpace(in.Month) != ""
	hasFrom := strings.TrimSpace(in.FromMonth) != ""
	hasTo := strings.TrimSpace(in.ToMonth) != ""
	if hasMonth && (hasFrom || hasTo) {
		return mcpErrorResult("validation_error", "provide either month or from_month/to_month, not both", nil)
	}
	if !hasMonth && !hasFrom && !hasTo {
		return mcpErrorResult("validation_error", "provide either month (YYYY-MM) or both from_month and to_month (YYYY-MM)", nil)
	}
	if hasFrom != hasTo {
		return mcpErrorResult("validation_error", "both from_month and to_month are required for a multi-month range", nil)
	}

	// Single-month mode: preserve 100% backwards-compatible response shape for monthly-spending.html.
	if hasMonth {
		_, group, err := s.requireGroupMember(ctx, groupID)
		if err != nil {
			return mcpFromHumaError(err)
		}
		curr := strings.TrimSpace(group.Currency)
		if curr == "" {
			curr = ledger.DefaultCurrency
		}

		res, err := s.handleGetSpending(ctx, &spendingInput{
			GroupID:      group.ID,
			Month:        in.Month,
			TrendMonths:  3,
			Category:     in.Category,
			Tag:          in.Tag,
			Untagged:     in.Untagged,
			InvolvedOnly: in.InvolvedOnly,
		})
		if err != nil {
			return mcpFromHumaError(err)
		}

		sum := res.Body
		return mcpJSONResult(map[string]any{
			"group_id":                    sum.GroupID,
			"group_name":                  group.Name,
			"month":                       sum.Month,
			"currency":                    curr,
			"active_category":             sum.ActiveCategory,
			"active_tag":                  sum.ActiveTag,
			"active_untagged":             sum.ActiveUntagged,
			"involved_only":               sum.InvolvedOnly,
			"available_categories":        sum.AvailableCategories,
			"available_tags":              sum.AvailableTags,
			"has_untagged":                sum.HasUntagged,
			"gross_spend_minor":           sum.GrossSpendMinor,
			"gross_spend_formatted":       formatMCPMoney(sum.GrossSpendMinor, curr),
			"confirmed_refunds_minor":     sum.ConfirmedRefundsMinor,
			"confirmed_refunds_formatted": formatMCPMoney(sum.ConfirmedRefundsMinor, curr),
			"net_spend_minor":             sum.NetSpendMinor,
			"net_spend_formatted":         formatMCPMoney(sum.NetSpendMinor, curr),
			"pending_refunds_minor":       sum.PendingRefundsMinor,
			"pending_refunds_formatted":   formatMCPMoney(sum.PendingRefundsMinor, curr),
			"by_category":                 formatMCPCategorySpending(sum.ByCategory, curr),
			"by_tag":                      formatMCPTagSpending(sum.ByTag, curr),
			"history_limit_applied":       false,
			"url":                         mcpSpendingURL(s.publicURL, group.ID, sum.Month, sum.InvolvedOnly, sum.ActiveUntagged),
		})
	}

	// Multi-month range mode (1..12 inclusive months, strictly aggregated totals only).
	monthList, err := expandMCPMonthRange(in.FromMonth, in.ToMonth)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	fromMonth := monthList[0]
	toMonth := monthList[len(monthList)-1]

	filterCategory := strings.Join(strings.Fields(in.Category), " ")
	filterTag := ""
	if strings.TrimSpace(in.Tag) != "" {
		if nt := ledger.NormalizeTags([]string{in.Tag}); len(nt) > 0 {
			filterTag = nt[0]
		}
	}

	var payload map[string]any
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		curr := strings.TrimSpace(group.Currency)
		if curr == "" {
			curr = ledger.DefaultCurrency
		}
		exps, err := q.ListGroupExpenses(ctx, group.ID)
		if err != nil {
			return err
		}
		itemRows, err := q.ListGroupExpenseItems(ctx, group.ID)
		if err != nil {
			return err
		}
		itemsByExp := groupItemsByExpense(itemRows)
		refunds, err := q.ListGroupRefunds(ctx, group.ID)
		if err != nil {
			return err
		}
		var involvement *spendingInvolvementFilter
		if in.InvolvedOnly {
			splitRows, err := q.ListGroupExpenseSplits(ctx, group.ID)
			if err != nil {
				return err
			}
			involvement = &spendingInvolvementFilter{
				CallerID:  caller.ID,
				OwedByExp: buildOwedByExpense(splitRows),
			}
		}

		allMonthSet := make(map[string]struct{}, len(monthList))
		monthEntries := make([]map[string]any, 0, len(monthList))
		for _, ym := range monthList {
			allMonthSet[ym] = struct{}{}
			ms := computeSpendingSummaryFromRows(group, exps, itemsByExp, refunds, map[string]struct{}{ym: {}}, ym, filterCategory, filterTag, in.Untagged, involvement)
			monthEntries = append(monthEntries, map[string]any{
				"month":                       ym,
				"gross_spend_minor":           ms.GrossSpendMinor,
				"gross_spend_formatted":       formatMCPMoney(ms.GrossSpendMinor, curr),
				"gross_total":                 formatMCPMoney(ms.GrossSpendMinor, curr),
				"confirmed_refunds_minor":     ms.ConfirmedRefundsMinor,
				"confirmed_refunds_formatted": formatMCPMoney(ms.ConfirmedRefundsMinor, curr),
				"confirmed_refunds_total":     formatMCPMoney(ms.ConfirmedRefundsMinor, curr),
				"net_spend_minor":             ms.NetSpendMinor,
				"net_spend_formatted":         formatMCPMoney(ms.NetSpendMinor, curr),
				"net_total":                   formatMCPMoney(ms.NetSpendMinor, curr),
				"pending_refunds_minor":       ms.PendingRefundsMinor,
				"pending_refunds_formatted":   formatMCPMoney(ms.PendingRefundsMinor, curr),
				"pending_refunds_total":       formatMCPMoney(ms.PendingRefundsMinor, curr),
				"by_category":                 formatMCPCategorySpending(ms.ByCategory, curr),
				"by_tag":                      formatMCPTagSpending(ms.ByTag, curr),
			})
		}

		totalSum := computeSpendingSummaryFromRows(group, exps, itemsByExp, refunds, allMonthSet, fromMonth+".."+toMonth, filterCategory, filterTag, in.Untagged, involvement)
		payload = map[string]any{
			"group_id":             group.ID,
			"group_name":           group.Name,
			"currency":             curr,
			"from_month":           fromMonth,
			"to_month":             toMonth,
			"month_count":          len(monthList),
			"active_category":      totalSum.ActiveCategory,
			"active_tag":           totalSum.ActiveTag,
			"active_untagged":      totalSum.ActiveUntagged,
			"involved_only":        totalSum.InvolvedOnly,
			"available_categories": totalSum.AvailableCategories,
			"available_tags":       totalSum.AvailableTags,
			"has_untagged":         totalSum.HasUntagged,
			"months":               monthEntries,
			"totals": map[string]any{
				"gross_spend_minor":           totalSum.GrossSpendMinor,
				"gross_spend_formatted":       formatMCPMoney(totalSum.GrossSpendMinor, curr),
				"gross_total":                 formatMCPMoney(totalSum.GrossSpendMinor, curr),
				"confirmed_refunds_minor":     totalSum.ConfirmedRefundsMinor,
				"confirmed_refunds_formatted": formatMCPMoney(totalSum.ConfirmedRefundsMinor, curr),
				"confirmed_refunds_total":     formatMCPMoney(totalSum.ConfirmedRefundsMinor, curr),
				"net_spend_minor":             totalSum.NetSpendMinor,
				"net_spend_formatted":         formatMCPMoney(totalSum.NetSpendMinor, curr),
				"net_total":                   formatMCPMoney(totalSum.NetSpendMinor, curr),
				"pending_refunds_minor":       totalSum.PendingRefundsMinor,
				"pending_refunds_formatted":   formatMCPMoney(totalSum.PendingRefundsMinor, curr),
				"pending_refunds_total":       formatMCPMoney(totalSum.PendingRefundsMinor, curr),
				"by_category":                 formatMCPCategorySpending(totalSum.ByCategory, curr),
				"by_tag":                      formatMCPTagSpending(totalSum.ByTag, curr),
			},
			"history_limit_applied": false,
			"url":                   mcpSpendingURL(s.publicURL, group.ID, toMonth, totalSum.InvolvedOnly, totalSum.ActiveUntagged),
		}
		return nil
	})
	if err != nil {
		var statusErr interface{ GetStatus() int }
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp get_monthly_spending range failed: %v", err)
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to load spending summary")
	}

	return mcpJSONResult(payload)
}
