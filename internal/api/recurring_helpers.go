package api

import (
	"context"
	"encoding/json"
	"math"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func resolveAsOfDate(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Now().UTC().Format("2006-01-02"), nil
	}
	return validateISODate(trimmed)
}

// advanceOneMonth advances an ISO YYYY-MM-DD date by one calendar month while
// clamping the stored dayOfMonth (1..31) to the last day of the target month.
func advanceOneMonth(isoDate string, dayOfMonth int) (string, error) {
	return ledger.AdvanceRecurringDate(isoDate, dayOfMonth, ledger.RecurringFrequencyMonthly)
}

func dayOfMonthFromISODate(isoDate string) (int, error) {
	t, err := time.Parse("2006-01-02", isoDate)
	if err != nil {
		return 0, err
	}
	return t.Day(), nil
}

func parseRecurringSplitConfigJSON(raw string) RecurringSplitConfigDTO {
	if strings.TrimSpace(raw) == "" {
		return RecurringSplitConfigDTO{}
	}
	var cfg RecurringSplitConfigDTO
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return RecurringSplitConfigDTO{}
	}
	if len(cfg.ExactMinor) == 0 && strings.Contains(raw, "exact_cents") {
		// Legacy read fallback for split_config_json blobs written before migration 014.
		var legacy struct {
			ExactCents map[string]int64 `json:"exact_cents"`
		}
		if err := json.Unmarshal([]byte(raw), &legacy); err == nil && len(legacy.ExactCents) > 0 {
			cfg.ExactMinor = legacy.ExactCents
		}
	}
	return cfg
}

func recurringRuleCadence(r sqlc.RecurringRule) ledger.RecurringCadence {
	return ledger.NormalizeRecurringCadenceOrDefault(r.Frequency, int(r.IntervalCount), r.IntervalUnit)
}

func recurringRuleToDTO(r sqlc.RecurringRule, memberNames map[string]string, asOf string) RecurringRuleDTO {
	active := r.Active == 1
	isDue := active && asOf != "" && r.NextRunDate <= asOf
	cat := strings.TrimSpace(r.Category)
	if cat == "" {
		cat = ledger.DefaultFallbackCategory
	}
	cad := recurringRuleCadence(r)
	return RecurringRuleDTO{
		ID: r.ID, GroupID: r.GroupID, Payee: r.Payee, Description: r.Description,
		Icon: r.Icon, Category: cat, Tags: parseTagsJSON(r.TagsJson),
		AmountMinor: r.AmountMinor, Currency: r.Currency,
		PaidByUserID: r.PaidByUserID, PaidByName: memberNames[r.PaidByUserID],
		SplitMode: r.SplitMode, SplitConfig: parseRecurringSplitConfigJSON(r.SplitConfigJson),
		Frequency: cad.Frequency, IntervalCount: cad.IntervalCount, IntervalUnit: cad.IntervalUnit,
		DayOfMonth: int(r.DayOfMonth), NextRunDate: r.NextRunDate,
		Active: active, IsDue: isDue,
		CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func mcpRecurringSplitModeSchema(desc string) map[string]any {
	return map[string]any{"type": "string", "enum": []string{"default", "equal", "exact", "percent", "shares", "personal"}, "description": desc}
}

func mcpRecurringFrequencySchema(desc string) map[string]any {
	return map[string]any{"type": "string", "enum": []string{"weekly", "monthly", "yearly", "custom"}, "description": desc}
}

func mcpRecurringIntervalCountSchema(desc string) map[string]any {
	return map[string]any{"type": "integer", "minimum": 1, "maximum": ledger.MaxRecurringIntervalDays, "description": desc}
}

func mcpRecurringIntervalUnitSchema(desc string) map[string]any {
	return map[string]any{"type": "string", "enum": []string{"days", "weeks", "months", "years"}, "description": desc}
}

func (s *server) formatMCPRecurringRule(rule RecurringRuleDTO, categoryIcons map[string]string) map[string]any {
	status := "upcoming"
	if !rule.Active {
		status = "stopped"
	} else if rule.IsDue {
		status = "due"
	}
	tags := rule.Tags
	if tags == nil {
		tags = []string{}
	}
	return map[string]any{
		"id":               rule.ID,
		"group_id":         rule.GroupID,
		"payee":            rule.Payee,
		"description":      rule.Description,
		"icon":             rule.Icon,
		"resolved_icon":    ledger.ResolveCategoryIcon(rule.Icon, rule.Category, categoryIcons),
		"category":         rule.Category,
		"tags":             tags,
		"amount_minor":     rule.AmountMinor,
		"currency":         rule.Currency,
		"amount_formatted": formatMCPMoney(rule.AmountMinor, rule.Currency),
		"paid_by_user_id":  rule.PaidByUserID,
		"paid_by_name":     rule.PaidByName,
		"split_mode":       rule.SplitMode,
		"split_config":     rule.SplitConfig,
		"frequency":        rule.Frequency,
		"interval_count":   rule.IntervalCount,
		"interval_unit":    rule.IntervalUnit,
		"day_of_month":     rule.DayOfMonth,
		"next_run_date":    rule.NextRunDate,
		"active":           rule.Active,
		"is_due":           rule.IsDue,
		"status":           status,
		"instance_count":   rule.InstanceCount,
		"created_by":       rule.CreatedBy,
		"created_at":       rule.CreatedAt,
		"updated_at":       rule.UpdatedAt,
		"url":              mcpRecurringRuleURL(s.publicURL, rule.GroupID, rule.ID),
	}
}

func buildRecurringSplitConfig(
	requestedSplitMode string,
	resolvedMode string,
	splitRes ledger.SplitResult,
	participants []string,
	exactMinor map[string]int64,
	percents map[string]float64,
	shares map[string]float64,
) (string, RecurringSplitConfigDTO) {
	reqMode := strings.TrimSpace(requestedSplitMode)
	if reqMode == "" || reqMode == "default" {
		return "default", RecurringSplitConfigDTO{}
	}
	cfg := RecurringSplitConfigDTO{}
	switch resolvedMode {
	case string(ledger.SplitEqual):
		if len(participants) > 0 {
			cfg.Participants = slices.Clone(participants)
		} else {
			cfg.Participants = make([]string, 0, len(splitRes.Shares))
			for _, sh := range splitRes.Shares {
				cfg.Participants = append(cfg.Participants, sh.UserID)
			}
		}
	case string(ledger.SplitExact):
		if len(exactMinor) > 0 {
			cfg.ExactMinor = exactMinor
		} else {
			cfg.ExactMinor = splitRes.OwedByUser
		}
	case string(ledger.SplitPercent):
		cfg.Percents = percents
	case string(ledger.SplitShares):
		cfg.Shares = shares
	}
	return resolvedMode, cfg
}

func computeSplitsForRecurringConfirm(
	group sqlc.Group,
	members groupMembersData,
	rule sqlc.RecurringRule,
	effectiveAmount int64,
	effectivePaidBy string,
) (string, ledger.SplitResult, error) {
	if rule.SplitMode == "default" {
		mode, res, _, err := computeSplitsForCreate(
			group, members, effectiveAmount, effectivePaidBy, "",
			nil, nil, nil, nil, nil, 0, 0,
		)
		return mode, res, err
	}

	cfg := parseRecurringSplitConfigJSON(rule.SplitConfigJson)
	// When an exact-split recurring bill's amount is adjusted on confirmation,
	// scale the exact shares proportionally via exact BigInt weights so large
	// amounts never lose precision and zero-cent entries are preserved.
	if rule.SplitMode == string(ledger.SplitExact) && effectiveAmount != rule.AmountMinor {
		scaled, err := ledger.AllocateExactWeights(effectiveAmount, cfg.ExactMinor)
		if err != nil {
			return "", ledger.SplitResult{}, err
		}
		mode, exactRes, _, err := computeSplitsForCreate(
			group, members, effectiveAmount, effectivePaidBy, string(ledger.SplitExact),
			nil, scaled, nil, nil, nil, 0, 0,
		)
		return mode, exactRes, err
	}

	mode, res, _, err := computeSplitsForCreate(
		group, members, effectiveAmount, effectivePaidBy, rule.SplitMode,
		cfg.Participants, cfg.ExactMinor, cfg.Percents, cfg.Shares,
		nil, 0, 0,
	)
	return mode, res, err
}

func loadRecurringInstanceCountsTx(ctx context.Context, q *sqlc.Queries, groupID string) (map[string]int, error) {
	rows, err := q.CountGroupRecurringRuleInstances(ctx, groupID)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int, len(rows))
	for _, row := range rows {
		if row.RecurringRuleID.Valid {
			counts[row.RecurringRuleID.String] = int(row.InstanceCount)
		}
	}
	return counts, nil
}

func computeRecurringStats(instances []RecurringInstanceDTO) RecurringStatsDTO {
	if len(instances) == 0 {
		return RecurringStatsDTO{}
	}
	total := new(big.Int)
	minAmt := instances[0].AmountMinor
	maxAmt := instances[0].AmountMinor
	for _, inst := range instances {
		total.Add(total, big.NewInt(inst.AmountMinor))
		if inst.AmountMinor < minAmt {
			minAmt = inst.AmountMinor
		}
		if inst.AmountMinor > maxAmt {
			maxAmt = inst.AmountMinor
		}
	}
	avg := new(big.Int).Quo(total, big.NewInt(int64(len(instances))))
	totalMinor := int64(math.MaxInt64)
	if total.IsInt64() {
		totalMinor = total.Int64()
	}
	avgMinor := int64(math.MaxInt64)
	if avg.IsInt64() {
		avgMinor = avg.Int64()
	}
	stats := RecurringStatsDTO{
		InstanceCount: len(instances),
		TotalMinor:    totalMinor,
		AverageMinor:  avgMinor,
		MinMinor:      minAmt,
		MaxMinor:      maxAmt,
		LatestMinor:   instances[0].AmountMinor,
		LatestDate:    instances[0].ExpenseDate,
	}
	if len(instances) >= 2 {
		stats.HasPrevious = true
		stats.PreviousMinor = instances[1].AmountMinor
		stats.DeltaFromPrevMinor = instances[0].AmountMinor - instances[1].AmountMinor
	}
	return stats
}

type recurringLinkAuditState struct {
	ExpenseID             string `json:"expense_id"`
	RecurringRuleID       string `json:"recurring_rule_id,omitempty"`
	RecurringRuleTitle    string `json:"recurring_rule_title,omitempty"`
	PreviousRecurringRule string `json:"previous_recurring_rule_id,omitempty"`
}

type recurringBulkLinkItem struct {
	ExpenseID                  string `json:"expense_id"`
	Title                      string `json:"title"`
	ExpenseDate                string `json:"expense_date,omitempty"`
	AmountMinor                int64  `json:"amount_minor,omitempty"`
	Currency                   string `json:"currency,omitempty"`
	PreviousRecurringRuleID    string `json:"previous_recurring_rule_id,omitempty"`
	PreviousRecurringRuleTitle string `json:"previous_recurring_rule_title,omitempty"`
}

type recurringBulkLinkAuditState struct {
	RecurringRuleID    string                  `json:"recurring_rule_id"`
	RecurringRuleTitle string                  `json:"recurring_rule_title"`
	Count              int                     `json:"count"`
	ReassignedCount    int                     `json:"reassigned_count,omitempty"`
	Expenses           []recurringBulkLinkItem `json:"expenses"`
}
