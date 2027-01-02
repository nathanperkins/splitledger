package api

import (
	"context"
	"errors"
	"fmt"
	"net/url"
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
	GroupID           string   `json:"group_id" jsonschema:"Group identifier."`
	Month             string   `json:"month,omitempty" jsonschema:"Single calendar month in YYYY-MM format (no history limit; mutually exclusive with from_month/to_month)."`
	FromMonth         string   `json:"from_month,omitempty" jsonschema:"Inclusive start month in YYYY-MM format for a multi-month range (1 to 12 months; requires to_month; mutually exclusive with month)."`
	ToMonth           string   `json:"to_month,omitempty" jsonschema:"Inclusive end month in YYYY-MM format for a multi-month range (1 to 12 months; requires from_month; mutually exclusive with month)."`
	Category          string   `json:"category,omitempty" jsonschema:"Optional legacy single category filter (case-insensitive)."`
	Categories        []string `json:"categories,omitempty" jsonschema:"Optional list of category filters (case-insensitive; takes precedence over category when non-empty)."`
	Tag               string   `json:"tag,omitempty" jsonschema:"Optional legacy single tag filter (combinable with untagged=true)."`
	Tags              []string `json:"tags,omitempty" jsonschema:"Optional list of tag filters (OR union; takes precedence over tag when non-empty; combinable with untagged=true)."`
	Untagged          bool     `json:"untagged,omitempty" jsonschema:"Optional filter: when true, includes expenses (and their linked refunds) with no tags (combinable with tag/tags via OR union)."`
	ExcludeCategories []string `json:"exclude_categories,omitempty" jsonschema:"Optional list of categories to exclude (case-insensitive; slice-aware on mixed-category receipts)."`
	ExcludeTags       []string `json:"exclude_tags,omitempty" jsonschema:"Optional list of tags to exclude."`
	ExcludeUntagged   bool     `json:"exclude_untagged,omitempty" jsonschema:"Optional filter: when true, excludes expenses (and their linked refunds) with no tags."`
	InvolvedOnly      bool     `json:"involved_only,omitempty" jsonschema:"Optional filter: when true, includes only expenses (and their linked refunds) where the signed-in caller is the payer or a split participant (default false, all group spending)."`
	SharedOnly        bool     `json:"shared_only,omitempty" jsonschema:"Optional filter: when true, excludes all personal expenses (split_mode=personal or exactly one member with non-zero owed_minor, regardless of payer) and their linked refunds so totals reflect shared expenses only (default false)."`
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

func mcpMonthSetSummary(
	group sqlc.Group,
	exps []sqlc.Expense,
	itemsByExp map[string][]sqlc.ExpenseItem,
	refunds []sqlc.Refund,
	owedByExp map[string]map[string]int64,
	monthSet map[string]struct{},
	monthLabel string,
	filterCategories []string,
	filterTags []string,
	filterUntagged bool,
	excludeCategories []string,
	excludeTags []string,
	excludeUntagged bool,
	involvement *spendingInvolvementFilter,
	sharedOnly bool,
) SpendingSummaryDTO {
	period := ResolvedSpendingPeriod{Period: SpendingPeriodMonth, Key: monthLabel, Label: monthLabel}
	if len(monthSet) == 1 {
		for ym := range monthSet {
			if p, err := parseSpendingPeriod(string(SpendingPeriodMonth), ym, "", "", "", "", time.Now().UTC()); err == nil {
				p.Key = monthLabel
				period = p
			}
		}
	}
	return aggregateSpendingFromRows(group, exps, itemsByExp, refunds, SpendingAggregationOptions{
		Period:            period,
		MonthSet:          monthSet,
		Scope:             SpendingScopeGroup,
		OwedByExp:         owedByExp,
		Involvement:       involvement,
		FilterCategories:  filterCategories,
		FilterTags:        filterTags,
		FilterUntagged:    filterUntagged,
		ExcludeCategories: excludeCategories,
		ExcludeTags:       excludeTags,
		ExcludeUntagged:   excludeUntagged,
		ExcludePersonal:   sharedOnly,
	})
}

func (s *server) mcpGetMonthlySpending(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetMonthlySpendingInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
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

	filterCategories, err := validateSpendingCategoryFilters(in.Categories, in.Category)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	filterTags, err := validateSpendingTagFilters(in.Tags, in.Tag)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	excludeCategories, err := validateSpendingCategoryFilters(in.ExcludeCategories, "")
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	excludeTags, err := validateSpendingTagFilters(in.ExcludeTags, "")
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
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
			GroupID:         group.ID,
			Month:           in.Month,
			TrendMonths:     3,
			Category:        filterCategories,
			Tag:             filterTags,
			Untagged:        in.Untagged,
			ExcludeCategory: excludeCategories,
			ExcludeTag:      excludeTags,
			ExcludeUntagged: in.ExcludeUntagged,
			InvolvedOnly:    in.InvolvedOnly,
			SharedOnly:      in.SharedOnly,
		})
		if err != nil {
			return mcpFromHumaError(err)
		}

		sum := res.Body
		out := map[string]any{
			"group_id":                    sum.GroupID,
			"group_name":                  group.Name,
			"month":                       sum.Month,
			"currency":                    curr,
			"active_category":             sum.ActiveCategory,
			"active_tag":                  sum.ActiveTag,
			"active_untagged":             sum.ActiveUntagged,
			"involved_only":               sum.InvolvedOnly,
			"shared_only":                 sum.SharedOnly,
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
			"url":                         mcpSpendingURL(s.publicURL, group.ID, sum.Month, sum.ActiveCategories, sum.ActiveTags, sum.ExcludedCategories, sum.ExcludedTags, sum.InvolvedOnly, sum.ActiveUntagged, sum.ExcludedUntagged, sum.SharedOnly),
		}
		if len(sum.ActiveCategories) > 0 {
			out["active_categories"] = sum.ActiveCategories
		}
		if len(sum.ActiveTags) > 0 {
			out["active_tags"] = sum.ActiveTags
		}
		if len(sum.ExcludedCategories) > 0 {
			out["excluded_categories"] = sum.ExcludedCategories
		}
		if len(sum.ExcludedTags) > 0 {
			out["excluded_tags"] = sum.ExcludedTags
		}
		if sum.ExcludedUntagged {
			out["excluded_untagged"] = true
		}
		return mcpJSONResult(out)
	}

	// Multi-month range mode (1..12 inclusive months, strictly aggregated totals only).
	monthList, err := expandMCPMonthRange(in.FromMonth, in.ToMonth)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	fromMonth := monthList[0]
	toMonth := monthList[len(monthList)-1]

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
		var owedByExp map[string]map[string]int64
		var involvement *spendingInvolvementFilter
		if in.InvolvedOnly || in.SharedOnly {
			splitRows, err := q.ListGroupExpenseSplits(ctx, group.ID)
			if err != nil {
				return err
			}
			owedByExp = buildOwedByExpense(splitRows)
			if in.InvolvedOnly {
				involvement = &spendingInvolvementFilter{
					CallerID:  caller.ID,
					OwedByExp: owedByExp,
				}
			}
		}

		allMonthSet := make(map[string]struct{}, len(monthList))
		monthEntries := make([]map[string]any, 0, len(monthList))
		for _, ym := range monthList {
			allMonthSet[ym] = struct{}{}
			ms := mcpMonthSetSummary(group, exps, itemsByExp, refunds, owedByExp, map[string]struct{}{ym: {}}, ym, filterCategories, filterTags, in.Untagged, excludeCategories, excludeTags, in.ExcludeUntagged, involvement, in.SharedOnly)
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

		totalSum := mcpMonthSetSummary(group, exps, itemsByExp, refunds, owedByExp, allMonthSet, fromMonth+".."+toMonth, filterCategories, filterTags, in.Untagged, excludeCategories, excludeTags, in.ExcludeUntagged, involvement, in.SharedOnly)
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
			"shared_only":          totalSum.SharedOnly,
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
			"url":                   mcpSpendingURL(s.publicURL, group.ID, toMonth, totalSum.ActiveCategories, totalSum.ActiveTags, totalSum.ExcludedCategories, totalSum.ExcludedTags, totalSum.InvolvedOnly, totalSum.ActiveUntagged, totalSum.ExcludedUntagged, totalSum.SharedOnly),
		}
		if len(totalSum.ActiveCategories) > 0 {
			payload["active_categories"] = totalSum.ActiveCategories
		}
		if len(totalSum.ActiveTags) > 0 {
			payload["active_tags"] = totalSum.ActiveTags
		}
		if len(totalSum.ExcludedCategories) > 0 {
			payload["excluded_categories"] = totalSum.ExcludedCategories
		}
		if len(totalSum.ExcludedTags) > 0 {
			payload["excluded_tags"] = totalSum.ExcludedTags
		}
		if totalSum.ExcludedUntagged {
			payload["excluded_untagged"] = true
		}
		return nil
	})
	if err != nil {
		return mapMCPTxError(err, "mcp get_monthly_spending range failed", "failed to load spending summary")
	}

	return mcpJSONResult(payload)
}

func resolveMCPSpendingPeriod(in mcpGetSpendingSummaryInput, now time.Time) (ResolvedSpendingPeriod, error) {
	periodNorm := strings.ToLower(strings.TrimSpace(in.Period))
	if periodNorm == "" {
		periodNorm = string(SpendingPeriodMonth)
	}
	rawMonth := strings.TrimSpace(in.Month)
	rawToDate := strings.TrimSpace(in.ToDate)
	p := SpendingPeriod(periodNorm)
	if p != SpendingPeriodRolling && p != SpendingPeriodMonth && p != SpendingPeriodQuarter && p != SpendingPeriodYear && p != SpendingPeriodAllTime {
		return ResolvedSpendingPeriod{}, fmt.Errorf("invalid period %q: expected rolling, month, quarter, year, or all_time", in.Period)
	}
	if p != SpendingPeriodMonth && rawMonth != "" {
		return ResolvedSpendingPeriod{}, errors.New("month is only valid when period is \"month\"")
	}
	if p != SpendingPeriodQuarter && in.Quarter != nil {
		return ResolvedSpendingPeriod{}, errors.New("quarter is only valid when period is \"quarter\"")
	}
	if p != SpendingPeriodQuarter && p != SpendingPeriodYear && in.Year != nil {
		return ResolvedSpendingPeriod{}, errors.New("year is only valid when period is \"quarter\" or \"year\"")
	}
	if p != SpendingPeriodRolling && in.Days != nil {
		return ResolvedSpendingPeriod{}, errors.New("days is only valid when period is \"rolling\"")
	}
	if p != SpendingPeriodRolling && rawToDate != "" {
		return ResolvedSpendingPeriod{}, errors.New("to_date is only valid when period is \"rolling\"")
	}
	if in.Quarter != nil && (*in.Quarter < 1 || *in.Quarter > 4) {
		return ResolvedSpendingPeriod{}, errors.New("quarter must be between 1 and 4")
	}
	if in.Year != nil && (*in.Year < 1 || *in.Year > 9999) {
		return ResolvedSpendingPeriod{}, errors.New("year must be between 1 and 9999")
	}
	var rawQuarter, rawYear, rawDays string
	if p == SpendingPeriodRolling && in.Days != nil {
		if !ledger.IsValidRollingDays(*in.Days) {
			return ResolvedSpendingPeriod{}, errors.New("days must be 30, 90, or 365")
		}
		rawDays = fmt.Sprintf("%d", *in.Days)
	} else if p == SpendingPeriodQuarter && (in.Year != nil || in.Quarter != nil) {
		y, q := now.UTC().Year(), (int(now.UTC().Month())-1)/3+1
		if in.Year != nil {
			y = *in.Year
		}
		if in.Quarter != nil {
			q = *in.Quarter
		}
		rawQuarter = fmt.Sprintf("%04d-Q%d", y, q)
	} else if p == SpendingPeriodYear && in.Year != nil {
		rawYear = fmt.Sprintf("%04d", *in.Year)
	}
	return parseSpendingPeriod(periodNorm, rawMonth, rawQuarter, rawYear, rawDays, rawToDate, now)
}

func mcpSpendingURL(publicURL, groupID, month string, categories, tags, excludeCategories, excludeTags []string, involvedOnly, untagged, excludeUntagged, sharedOnly bool) string {
	return mcpSpendingSummaryURL(publicURL, groupID, ResolvedSpendingPeriod{Period: SpendingPeriodMonth, Key: month}, SpendingScopeGroup, categories, tags, excludeCategories, excludeTags, untagged, excludeUntagged, involvedOnly, sharedOnly)
}

func mcpSpendingSummaryURL(
	publicURL, groupID string,
	p ResolvedSpendingPeriod,
	scope SpendingScope,
	categories, tags, excludeCategories, excludeTags []string,
	untagged, excludeUntagged, involvedOnly, sharedOnly bool,
) string {
	if publicURL == "" {
		return ""
	}
	base := publicURL + "/groups/" + url.PathEscape(groupID) + "/spending"
	qs := url.Values{}
	switch p.Period {
	case SpendingPeriodRolling:
		qs.Set("period", string(SpendingPeriodRolling))
		if p.RollingDays > 0 {
			qs.Set("days", fmt.Sprintf("%d", p.RollingDays))
		}
		if p.ToDate != "" {
			qs.Set("to", p.ToDate)
		}
	case SpendingPeriodQuarter:
		qs.Set("period", string(SpendingPeriodQuarter))
		if p.Key != "" {
			qs.Set("quarter", p.Key)
		}
	case SpendingPeriodYear:
		qs.Set("period", string(SpendingPeriodYear))
		if p.Key != "" {
			qs.Set("year", p.Key)
		}
	case SpendingPeriodAllTime:
		qs.Set("period", string(SpendingPeriodAllTime))
	default:
		if p.Key != "" {
			qs.Set("month", p.Key)
		}
	}
	if scope == SpendingScopeMyShare {
		qs.Set("scope", string(SpendingScopeMyShare))
	}
	for _, cat := range categories {
		if cat != "" {
			qs.Add("category", cat)
		}
	}
	for _, tag := range tags {
		if tag != "" {
			qs.Add("tag", tag)
		}
	}
	for _, cat := range excludeCategories {
		if cat != "" {
			qs.Add("exclude_category", cat)
		}
	}
	for _, tag := range excludeTags {
		if tag != "" {
			qs.Add("exclude_tag", tag)
		}
	}
	if untagged {
		qs.Set("untagged", "true")
	}
	if excludeUntagged {
		qs.Set("exclude_untagged", "true")
	}
	if scope != SpendingScopeMyShare && involvedOnly {
		qs.Set("involved_only", "true")
	}
	if sharedOnly {
		qs.Set("shared_only", "true")
	}
	if encoded := qs.Encode(); encoded != "" {
		return base + "?" + encoded
	}
	return base
}
