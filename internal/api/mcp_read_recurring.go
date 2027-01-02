package api

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

// ---------------------------------------------------------------------------
// 6. list_recurring_bills
// ---------------------------------------------------------------------------

type mcpListRecurringBillsInput struct {
	GroupID string `json:"group_id" jsonschema:"Group identifier."`
	AsOf    string `json:"as_of,omitempty" jsonschema:"Optional YYYY-MM-DD date to evaluate due status (defaults to server UTC today)."`
}

func (s *server) mcpListRecurringBills(ctx context.Context, _ *mcp.CallToolRequest, in mcpListRecurringBillsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	asOf, err := resolveAsOfDate(in.AsOf)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	now := time.Now().UTC()

	var payload map[string]any
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		rows, err := q.ListGroupRecurringRules(ctx, group.ID)
		if err != nil {
			return err
		}
		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		splitRows, err := q.ListGroupExpenseSplits(ctx, group.ID)
		if err != nil {
			return err
		}
		splitsByExp := make(map[string][]sqlc.ExpenseSplit)
		for _, sp := range splitRows {
			splitsByExp[sp.ExpenseID] = append(splitsByExp[sp.ExpenseID], sp)
		}
		allExps, err := q.ListGroupExpenses(ctx, group.ID)
		if err != nil {
			return err
		}
		expsByRule := make(map[string][]sqlc.Expense)
		for _, exp := range allExps {
			if exp.DeletedAt.Valid || !exp.RecurringRuleID.Valid || exp.RecurringRuleID.String == "" {
				continue
			}
			expsByRule[exp.RecurringRuleID.String] = append(expsByRule[exp.RecurringRuleID.String], exp)
		}
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}

		groupCurr := strings.TrimSpace(group.Currency)
		if groupCurr == "" {
			groupCurr = ledger.DefaultCurrency
		}

		activeDTOs := make([]RecurringRuleDTO, 0, len(rows))
		rules := make([]map[string]any, 0, len(rows))
		for _, r := range rows {
			if r.Active != 1 {
				continue
			}
			dto := recurringRuleToDTO(r, members.Names, asOf)
			dto.InstanceCount = counts[r.ID]
			activeDTOs = append(activeDTOs, dto)

			visibleLinked := make([]map[string]any, 0)
			hiddenCount := 0
			for _, exp := range expsByRule[r.ID] {
				spRows := splitsByExp[exp.ID]
				settled := win.IsExpenseSettledForCaller(exp, spRows)
				visible := (exp.ExpenseDate != "" && exp.ExpenseDate >= win.rollingCutoffDate) || !settled
				if !visible {
					hiddenCount++
					continue
				}
				visibleLinked = append(visibleLinked, map[string]any{
					"id":               exp.ID,
					"expense_date":     exp.ExpenseDate,
					"payee":            exp.Payee,
					"amount_minor":     exp.AmountMinor,
					"currency":         exp.Currency,
					"amount_formatted": formatMCPMoney(exp.AmountMinor, exp.Currency),
					"settled":          settled,
					"url":              mcpExpenseURL(s.publicURL, group.ID, exp.ID),
				})
			}

			status := "upcoming"
			if dto.IsDue {
				status = "due"
			}
			rules = append(rules, map[string]any{
				"id":                       dto.ID,
				"group_id":                 dto.GroupID,
				"payee":                    dto.Payee,
				"description":              dto.Description,
				"category":                 dto.Category,
				"tags":                     dto.Tags,
				"amount_minor":             dto.AmountMinor,
				"currency":                 dto.Currency,
				"amount_formatted":         formatMCPMoney(dto.AmountMinor, dto.Currency),
				"paid_by_user_id":          dto.PaidByUserID,
				"paid_by_name":             dto.PaidByName,
				"split_mode":               dto.SplitMode,
				"frequency":                dto.Frequency,
				"interval_count":           dto.IntervalCount,
				"interval_unit":            dto.IntervalUnit,
				"day_of_month":             dto.DayOfMonth,
				"next_run_date":            dto.NextRunDate,
				"is_due":                   dto.IsDue,
				"status":                   status,
				"instance_count":           dto.InstanceCount,
				"linked_expenses":          visibleLinked,
				"older_hidden_match_count": hiddenCount,
				"url":                      mcpRecurringRuleURL(s.publicURL, group.ID, dto.ID),
			})
		}

		payload = map[string]any{
			"group_id":          group.ID,
			"group_name":        group.Name,
			"as_of":             asOf,
			"rules":             rules,
			"upcoming_schedule": buildMCPRecurringUpcomingSchedule(activeDTOs, asOf, groupCurr),
			"mcp_window":        win.Meta(),
			"url":               mcpRecurringURL(s.publicURL, group.ID),
		}
		return nil
	})
	if err != nil {
		return mapMCPTxError(err, "mcp list_recurring_bills failed", "failed to list recurring bills")
	}

	return mcpJSONResult(payload)
}

const maxRecurringScheduleIterations = 128

func buildMCPRecurringUpcomingSchedule(activeRules []RecurringRuleDTO, asOf, groupCurr string) map[string]any {
	asOfTime, err := time.Parse("2006-01-02", asOf)
	if err != nil {
		asOfTime = time.Now().UTC()
		asOf = asOfTime.Format("2006-01-02")
	}
	clampScheduleEnd := func(t time.Time, days int) string {
		d := t.AddDate(0, 0, days)
		if d.Year() > 9999 {
			return "9999-12-31"
		}
		return d.Format("2006-01-02")
	}
	end30 := clampScheduleEnd(asOfTime, 30)
	end60 := clampScheduleEnd(asOfTime, 60)
	end90 := clampScheduleEnd(asOfTime, 90)

	type occ struct {
		date            string
		ruleID          string
		payee           string
		description     string
		category        string
		paidByUserID    string
		paidByName      string
		amountMinor     int64
		currency        string
		amountFormatted string
		isDue           bool
	}

	occurrences := make([]occ, 0)
	var truncatedRuleIDs []string
	for _, dto := range activeRules {
		cur := strings.TrimSpace(dto.NextRunDate)
		parsed, err := time.Parse("2006-01-02", cur)
		if err != nil || parsed.Format("2006-01-02") != cur {
			continue
		}
		curr := strings.TrimSpace(dto.Currency)
		if curr == "" {
			curr = groupCurr
		}
		cat := strings.TrimSpace(dto.Category)
		if cat == "" {
			cat = ledger.DefaultFallbackCategory
		}
		iter := 0
		for ; iter < maxRecurringScheduleIterations && cur <= end90; iter++ {
			occurrences = append(occurrences, occ{
				date:            cur,
				ruleID:          dto.ID,
				payee:           dto.Payee,
				description:     dto.Description,
				category:        cat,
				paidByUserID:    dto.PaidByUserID,
				paidByName:      dto.PaidByName,
				amountMinor:     dto.AmountMinor,
				currency:        curr,
				amountFormatted: formatMCPMoney(dto.AmountMinor, curr),
				isDue:           cur <= asOf,
			})
			next, err := ledger.AdvanceRecurringCadenceDate(cur, dto.DayOfMonth, ledger.NormalizeRecurringCadenceOrDefault(dto.Frequency, dto.IntervalCount, dto.IntervalUnit))
			if err != nil || next <= cur {
				break
			}
			cur = next
		}
		if iter == maxRecurringScheduleIterations && cur <= end90 {
			truncatedRuleIDs = append(truncatedRuleIDs, dto.ID)
		}
	}
	slices.Sort(truncatedRuleIDs)

	slices.SortFunc(occurrences, func(a, b occ) int {
		if a.date != b.date {
			return strings.Compare(a.date, b.date)
		}
		if a.payee != b.payee {
			return strings.Compare(a.payee, b.payee)
		}
		return strings.Compare(a.ruleID, b.ruleID)
	})

	buildBucket := func(endDate string) map[string]any {
		type payerAgg struct {
			userID string
			name   string
			total  int64
			count  int
		}
		type catAgg struct {
			category string
			total    int64
			count    int
		}
		payers := make(map[string]*payerAgg)
		cats := make(map[string]*catAgg)
		var totalMinor int64
		var occCount int

		for _, o := range occurrences {
			if o.date > endDate {
				continue
			}
			occCount++
			totalMinor += o.amountMinor

			pa, ok := payers[o.paidByUserID]
			if !ok {
				pa = &payerAgg{userID: o.paidByUserID, name: o.paidByName}
				payers[o.paidByUserID] = pa
			}
			pa.total += o.amountMinor
			pa.count++

			ca, ok := cats[o.category]
			if !ok {
				ca = &catAgg{category: o.category}
				cats[o.category] = ca
			}
			ca.total += o.amountMinor
			ca.count++
		}

		payerList := make([]*payerAgg, 0, len(payers))
		for _, pa := range payers {
			payerList = append(payerList, pa)
		}
		slices.SortFunc(payerList, func(a, b *payerAgg) int {
			if a.total != b.total {
				if a.total > b.total {
					return -1
				}
				return 1
			}
			return strings.Compare(a.userID, b.userID)
		})
		byPayer := make([]map[string]any, 0, len(payerList))
		for _, pa := range payerList {
			byPayer = append(byPayer, map[string]any{
				"user_id":          pa.userID,
				"name":             pa.name,
				"total_minor":      pa.total,
				"total_formatted":  formatMCPMoney(pa.total, groupCurr),
				"occurrence_count": pa.count,
			})
		}

		catList := make([]*catAgg, 0, len(cats))
		for _, ca := range cats {
			catList = append(catList, ca)
		}
		slices.SortFunc(catList, func(a, b *catAgg) int {
			if a.total != b.total {
				if a.total > b.total {
					return -1
				}
				return 1
			}
			return strings.Compare(a.category, b.category)
		})
		byCategory := make([]map[string]any, 0, len(catList))
		for _, ca := range catList {
			byCategory = append(byCategory, map[string]any{
				"category":         ca.category,
				"total_minor":      ca.total,
				"total_formatted":  formatMCPMoney(ca.total, groupCurr),
				"occurrence_count": ca.count,
			})
		}

		return map[string]any{
			"end_date":         endDate,
			"occurrence_count": occCount,
			"total_minor":      totalMinor,
			"total_formatted":  formatMCPMoney(totalMinor, groupCurr),
			"by_payer":         byPayer,
			"by_category":      byCategory,
		}
	}

	occOut := make([]map[string]any, 0, len(occurrences))
	for _, o := range occurrences {
		occOut = append(occOut, map[string]any{
			"date":             o.date,
			"rule_id":          o.ruleID,
			"payee":            o.payee,
			"description":      o.description,
			"category":         o.category,
			"paid_by_user_id":  o.paidByUserID,
			"paid_by_name":     o.paidByName,
			"amount_minor":     o.amountMinor,
			"currency":         o.currency,
			"amount_formatted": o.amountFormatted,
			"is_due":           o.isDue,
		})
	}

	sched := map[string]any{
		"as_of":           asOf,
		"next_30_days":    buildBucket(end30),
		"next_60_days":    buildBucket(end60),
		"next_90_days":    buildBucket(end90),
		"occurrences_90d": occOut,
	}
	if len(truncatedRuleIDs) > 0 {
		sched["has_truncated_rules"] = true
		sched["truncated_rule_ids"] = truncatedRuleIDs
	}
	return sched
}
