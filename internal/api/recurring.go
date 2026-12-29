package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
)

// RecurringSplitConfigDTO stores optional explicit split parameters when split_mode != "default".
type RecurringSplitConfigDTO struct {
	Participants []string           `json:"participants,omitempty" doc:"Participant user IDs for equal splits"`
	ExactMinor   map[string]int64   `json:"exact_minor,omitempty" doc:"Exact cent amounts per user ID"`
	Percents     map[string]float64 `json:"percents,omitempty" doc:"Percentages per user ID (summing to 100)"`
	Shares       map[string]float64 `json:"shares,omitempty" doc:"Positive share weights per user ID"`
}

// RecurringRuleDTO describes a recurring bill schedule and due suggestion.
type RecurringRuleDTO struct {
	ID            string                  `json:"id"`
	GroupID       string                  `json:"group_id"`
	Payee         string                  `json:"payee"`
	Description   string                  `json:"description"`
	Icon          string                  `json:"icon"`
	Category      string                  `json:"category"`
	Tags          []string                `json:"tags"`
	AmountMinor   int64                   `json:"amount_minor"`
	Currency      string                  `json:"currency"`
	PaidByUserID  string                  `json:"paid_by_user_id"`
	PaidByName    string                  `json:"paid_by_name"`
	SplitMode     string                  `json:"split_mode" enum:"default,equal,exact,percent,shares,personal"`
	SplitConfig   RecurringSplitConfigDTO `json:"split_config"`
	Frequency     string                  `json:"frequency" enum:"weekly,biweekly,monthly,quarterly,yearly"`
	DayOfMonth    int                     `json:"day_of_month"`
	NextRunDate   string                  `json:"next_run_date"`
	Active        bool                    `json:"active"`
	IsDue         bool                    `json:"is_due"`
	InstanceCount int                     `json:"instance_count"`
	CreatedBy     string                  `json:"created_by"`
	CreatedAt     string                  `json:"created_at"`
	UpdatedAt     string                  `json:"updated_at"`
}

// RecurringInstanceDTO represents a non-deleted expense linked to a recurring rule.
type RecurringInstanceDTO struct {
	ID           string `json:"id"`
	Payee        string `json:"payee"`
	Description  string `json:"description"`
	Icon         string `json:"icon"`
	Category     string `json:"category"`
	ExpenseDate  string `json:"expense_date"`
	AmountMinor  int64  `json:"amount_minor"`
	Currency     string `json:"currency"`
	PaidByUserID string `json:"paid_by_user_id"`
	PaidByName   string `json:"paid_by_name"`
	SplitMode    string `json:"split_mode"`
	UserNetMinor int64  `json:"user_net_minor"`
	IsSettled    bool   `json:"is_settled"`
}

// RecurringStatsDTO aggregates cost history and latest trend for linked instances.
type RecurringStatsDTO struct {
	InstanceCount      int    `json:"instance_count"`
	TotalMinor         int64  `json:"total_minor"`
	AverageMinor       int64  `json:"average_minor"`
	MinMinor           int64  `json:"min_minor"`
	MaxMinor           int64  `json:"max_minor"`
	LatestMinor        int64  `json:"latest_minor"`
	LatestDate         string `json:"latest_date"`
	PreviousMinor      int64  `json:"previous_minor"`
	DeltaFromPrevMinor int64  `json:"delta_from_prev_minor"`
	HasPrevious        bool   `json:"has_previous"`
}

// RecurringRuleDetailDTO returns a recurring rule together with linked history and stats.
type RecurringRuleDetailDTO struct {
	Rule      RecurringRuleDTO       `json:"rule"`
	Instances []RecurringInstanceDTO `json:"instances"`
	Stats     RecurringStatsDTO      `json:"stats"`
}

// LinkableExpenseDTO represents a non-deleted expense eligible to attach to a recurring rule.
type LinkableExpenseDTO struct {
	ID                        string `json:"id"`
	Payee                     string `json:"payee"`
	Description               string `json:"description"`
	Icon                      string `json:"icon"`
	Category                  string `json:"category"`
	ExpenseDate               string `json:"expense_date"`
	AmountMinor               int64  `json:"amount_minor"`
	Currency                  string `json:"currency"`
	PaidByUserID              string `json:"paid_by_user_id"`
	PaidByName                string `json:"paid_by_name"`
	CurrentRecurringRuleID    string `json:"current_recurring_rule_id,omitempty"`
	CurrentRecurringRuleTitle string `json:"current_recurring_rule_title,omitempty"`
}

type listRecurringInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	AsOf    string `query:"as_of" maxLength:"10" doc:"Optional ISO date (YYYY-MM-DD) used to evaluate due recurring bills; defaults to today UTC"`
}

type listRecurringOutput struct {
	Body struct {
		Rules          []RecurringRuleDTO `json:"rules"`
		DueSuggestions []RecurringRuleDTO `json:"due_suggestions"`
	}
}

type getRecurringInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	RuleID  string `path:"ruleId" doc:"Recurring rule identifier"`
	AsOf    string `query:"as_of" maxLength:"10" doc:"Optional ISO date (YYYY-MM-DD) used to evaluate due state; defaults to today UTC"`
}

type recurringRuleDetailOutput struct {
	Body RecurringRuleDetailDTO
}

type updateRecurringInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	RuleID  string `path:"ruleId" doc:"Recurring rule identifier"`
	Body    struct {
		Payee        *string            `json:"payee,omitempty" maxLength:"120" doc:"Optional updated payee name"`
		Description  *string            `json:"description,omitempty" maxLength:"200" doc:"Optional updated description"`
		Icon         *string            `json:"icon,omitempty" maxLength:"32" doc:"Optional updated emoji icon"`
		Category     *string            `json:"category,omitempty" maxLength:"40" doc:"Optional updated exclusive category"`
		Tags         []string           `json:"tags,omitempty" maxItems:"20" doc:"Optional replacement tags list"`
		AmountMinor  *int64             `json:"amount_minor,omitempty" minimum:"1" doc:"Optional updated expected amount in cents"`
		Currency     *string            `json:"currency,omitempty" maxLength:"8" doc:"Optional updated ISO currency code"`
		PaidByUserID *string            `json:"paid_by_user_id,omitempty" maxLength:"128" doc:"Optional updated usual payer user ID"`
		SplitMode    *string            `json:"split_mode,omitempty" enum:"default,equal,exact,percent,shares,personal" doc:"Optional updated split mode"`
		Participants []string           `json:"participants,omitempty" maxItems:"50" doc:"Participant IDs for equal splits"`
		ExactMinor   map[string]int64   `json:"exact_minor,omitempty" doc:"Exact cent amounts per user ID"`
		Percents     map[string]float64 `json:"percents,omitempty" doc:"Percentages per user ID (summing to 100)"`
		Shares       map[string]float64 `json:"shares,omitempty" doc:"Positive share weights per user ID"`
		Frequency    *string            `json:"frequency,omitempty" enum:"weekly,biweekly,monthly,quarterly,yearly" doc:"Optional updated recurrence cadence"`
		DayOfMonth   *int               `json:"day_of_month,omitempty" minimum:"1" maximum:"31" doc:"Optional updated anchor day of month (1..31)"`
		NextRunDate  *string            `json:"next_run_date,omitempty" maxLength:"10" doc:"Optional updated next due ISO date (YYYY-MM-DD)"`
	}
}

type listLinkableExpensesInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	RuleID  string `path:"ruleId" doc:"Recurring rule identifier"`
	Query   string `query:"q" maxLength:"120" doc:"Optional case-insensitive filter matching payee, description, date, or amount"`
}

type listLinkableExpensesOutput struct {
	Body struct {
		Expenses   []LinkableExpenseDTO `json:"expenses"`
		HasMore    bool                 `json:"has_more"`
		Truncated  bool                 `json:"truncated"`
		TotalCount int                  `json:"total_count"`
	}
}

type attachExpenseToRecurringInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	RuleID  string `path:"ruleId" doc:"Recurring rule identifier"`
	Body    struct {
		ExpenseID string `json:"expense_id" minLength:"1" maxLength:"128" doc:"Existing expense ID to attach to this recurring rule"`
	}
}

type detachExpenseFromRecurringInput struct {
	GroupID   string `path:"groupId" doc:"Group identifier"`
	RuleID    string `path:"ruleId" doc:"Recurring rule identifier"`
	ExpenseID string `path:"expenseId" doc:"Linked expense identifier"`
}

type recurringExpenseLinkOutput struct {
	Body struct {
		Expense ExpenseDetailDTO `json:"expense"`
		Rule    RecurringRuleDTO `json:"rule"`
	}
}

type bulkAttachExpensesToRecurringInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	RuleID  string `path:"ruleId" doc:"Recurring rule identifier"`
	Body    struct {
		ExpenseIDs []string `json:"expense_ids" minItems:"1" maxItems:"200" maxLength:"128" doc:"Existing expense IDs to attach atomically to this recurring rule"`
	}
}

type bulkAttachExpensesToRecurringOutput struct {
	Body struct {
		Rule            RecurringRuleDTO `json:"rule"`
		LinkedCount     int              `json:"linked_count"`
		ReassignedCount int              `json:"reassigned_count"`
		LinkedIDs       []string         `json:"linked_ids"`
	}
}

type bulkDetachExpensesFromRecurringInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	RuleID  string `path:"ruleId" doc:"Recurring rule identifier"`
	Body    struct {
		ExpenseIDs []string `json:"expense_ids" minItems:"1" maxItems:"200" maxLength:"128" doc:"Existing expense IDs to unlink atomically from this recurring rule"`
	}
}

type bulkDetachExpensesFromRecurringOutput struct {
	Body struct {
		Rule          RecurringRuleDTO `json:"rule"`
		UnlinkedCount int              `json:"unlinked_count"`
		UnlinkedIDs   []string         `json:"unlinked_ids"`
	}
}

type createRecurringInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	Body    struct {
		Payee        string             `json:"payee,omitempty" maxLength:"120" doc:"Optional payee name (payee or description is required)"`
		Description  string             `json:"description,omitempty" maxLength:"200" doc:"Optional recurring bill description (payee or description is required)"`
		Icon         string             `json:"icon,omitempty" maxLength:"32" doc:"Optional emoji icon"`
		Category     string             `json:"category,omitempty" maxLength:"40" doc:"Optional exclusive category (auto-suggested if omitted)"`
		Tags         []string           `json:"tags,omitempty" maxItems:"20" doc:"Optional freeform tags"`
		AmountMinor  int64              `json:"amount_minor" minimum:"1" doc:"Expected bill amount in cents"`
		Currency     *string            `json:"currency,omitempty" maxLength:"8" doc:"ISO currency code (defaults to USD)"`
		PaidByUserID string             `json:"paid_by_user_id" minLength:"1" maxLength:"128" doc:"User ID of the usual payer"`
		SplitMode    string             `json:"split_mode,omitempty" enum:"default,equal,exact,percent,shares,personal" doc:"Split mode (defaults to group default)"`
		Participants []string           `json:"participants,omitempty" maxItems:"50" doc:"Participant IDs for equal splits"`
		ExactMinor   map[string]int64   `json:"exact_minor,omitempty" doc:"Exact cent amounts per user ID"`
		Percents     map[string]float64 `json:"percents,omitempty" doc:"Percentages per user ID (summing to 100)"`
		Shares       map[string]float64 `json:"shares,omitempty" doc:"Positive share weights per user ID"`
		Frequency    string             `json:"frequency,omitempty" enum:"weekly,biweekly,monthly,quarterly,yearly" doc:"Recurrence cadence (defaults to monthly)"`
		DayOfMonth   int                `json:"day_of_month,omitempty" minimum:"0" maximum:"31" doc:"Original anchor day of month (1..31) for monthly/quarterly/yearly rules; defaults to day of next_run_date"`
		NextRunDate  string             `json:"next_run_date" maxLength:"10" doc:"Next due ISO date (YYYY-MM-DD)"`
	}
}

type recurringRuleOutput struct {
	Body RecurringRuleDTO
}

type recurringRuleWrappedOutput struct {
	Body struct {
		Rule RecurringRuleDTO `json:"rule"`
	}
}

type confirmRecurringInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	RuleID  string `path:"ruleId" doc:"Recurring rule identifier"`
	Body    struct {
		ExpectedRunDate string  `json:"expected_run_date" minLength:"10" maxLength:"10" doc:"Required idempotency guard matching the rule's current next_run_date (YYYY-MM-DD)"`
		AmountMinor     *int64  `json:"amount_minor,omitempty" minimum:"1" doc:"Optional adjusted amount in cents for this occurrence"`
		ExpenseDate     *string `json:"expense_date,omitempty" maxLength:"10" doc:"Optional expense ISO date (defaults to rule's next_run_date)"`
		PaidByUserID    *string `json:"paid_by_user_id,omitempty" maxLength:"128" doc:"Optional payer override for this occurrence"`
		Note            string  `json:"note,omitempty" maxLength:"500" doc:"Optional note recorded as an initial comment"`
	}
}

type confirmRecurringOutput struct {
	Body struct {
		Expense ExpenseDetailDTO `json:"expense"`
		Rule    RecurringRuleDTO `json:"rule"`
	}
}

type skipRecurringInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	RuleID  string `path:"ruleId" doc:"Recurring rule identifier"`
	Body    struct {
		ExpectedRunDate string `json:"expected_run_date" minLength:"10" maxLength:"10" doc:"Required idempotency guard matching the rule's current next_run_date (YYYY-MM-DD)"`
	}
}

type recurringPathInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	RuleID  string `path:"ruleId" doc:"Recurring rule identifier"`
}

func (s *server) registerRecurringAndExportRoutes(humaAPI huma.API, r *chi.Mux) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "list-recurring-rules",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/recurring",
		Summary:     "List recurring bills and due suggestions",
		Description: "Returns all recurring bill rules for the group and those currently due on or before as_of.",
		Tags:        []string{"Recurring"},
	}, s.handleListRecurring)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-recurring-rule",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/recurring/{ruleId}",
		Summary:     "Get recurring bill detail and instance history",
		Description: "Returns an active or stopped recurring bill rule along with linked expense instances and cost trend statistics.",
		Tags:        []string{"Recurring"},
	}, s.handleGetRecurringRule)

	huma.Register(humaAPI, huma.Operation{
		OperationID:   "create-recurring-rule",
		Method:        http.MethodPost,
		Path:          "/api/groups/{groupId}/recurring",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create recurring bill",
		Description:   "Creates a recurring bill schedule (weekly, biweekly, monthly, quarterly, or yearly) that surfaces as a suggested bill on each due date.",
		Tags:          []string{"Recurring"},
	}, s.handleCreateRecurring)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "update-recurring-rule",
		Method:      http.MethodPatch,
		Path:        "/api/groups/{groupId}/recurring/{ruleId}",
		Summary:     "Update recurring bill rule",
		Description: "Non-retroactively updates an active recurring bill rule without modifying previously posted expenses.",
		Tags:        []string{"Recurring"},
	}, s.handleUpdateRecurringRule)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "list-linkable-recurring-expenses",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/recurring/{ruleId}/linkable-expenses",
		Summary:     "List linkable expenses for a recurring rule",
		Description: "Returns up to 50 non-deleted expenses in the group not currently attached to this recurring rule.",
		Tags:        []string{"Recurring"},
	}, s.handleListLinkableExpenses)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "attach-expense-to-recurring-rule",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/recurring/{ruleId}/expenses",
		Summary:     "Attach an existing expense to a recurring rule",
		Description: "Associates an existing non-deleted group expense with this recurring rule without affecting balances or checkpoints.",
		Tags:        []string{"Recurring"},
	}, s.handleAttachExpenseToRecurring)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "bulk-attach-expenses-to-recurring-rule",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/recurring/{ruleId}/links",
		Summary:     "Bulk-attach existing expenses to a recurring rule",
		Description: "Atomically associates multiple existing non-deleted group expenses with this recurring rule in one transaction without affecting balances or checkpoints.",
		Tags:        []string{"Recurring"},
	}, s.handleBulkAttachExpensesToRecurring)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "detach-expense-from-recurring-rule",
		Method:      http.MethodDelete,
		Path:        "/api/groups/{groupId}/recurring/{ruleId}/expenses/{expenseId}",
		Summary:     "Detach an expense from a recurring rule",
		Description: "Unlinks a linked expense from this recurring rule without deleting the expense or affecting balances.",
		Tags:        []string{"Recurring"},
	}, s.handleDetachExpenseFromRecurring)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "bulk-detach-expenses-from-recurring-rule",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/recurring/{ruleId}/unlinks",
		Summary:     "Bulk-detach expenses from a recurring rule",
		Description: "Atomically unlinks multiple expenses from this recurring rule in one transaction without deleting the expenses or affecting balances. Expenses that are already unlinked or linked to a different rule are skipped as idempotent no-ops; deleted expenses return 409 Conflict.",
		Tags:        []string{"Recurring"},
	}, s.handleBulkDetachExpensesFromRecurring)

	huma.Register(humaAPI, huma.Operation{
		OperationID:   "confirm-recurring-rule",
		Method:        http.MethodPost,
		Path:          "/api/groups/{groupId}/recurring/{ruleId}/confirm",
		DefaultStatus: http.StatusCreated,
		Summary:       "Confirm suggested recurring bill",
		Description:   "Atomically posts the expense above the settlement line (with optional amount/date/payer adjustments) and advances next_run_date by one cadence period.",
		Tags:          []string{"Recurring"},
	}, s.handleConfirmRecurring)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "skip-recurring-rule",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/recurring/{ruleId}/skip",
		Summary:     "Skip suggested recurring bill",
		Description: "Advances next_run_date by one cadence period without creating an expense.",
		Tags:        []string{"Recurring"},
	}, s.handleSkipRecurring)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "stop-recurring-rule",
		Method:      http.MethodDelete,
		Path:        "/api/groups/{groupId}/recurring/{ruleId}",
		Summary:     "Stop recurring bill",
		Description: "Deactivates a recurring rule so it no longer surfaces future suggestions.",
		Tags:        []string{"Recurring"},
	}, s.handleStopRecurring)

	// Authenticated group-scoped export endpoints (CSV & JSON lossless backup).
	r.Get("/api/groups/{groupId}/export", s.handleExportGroup)
	// Scoped spending report export matching the active Spending tab range and filters.
	r.Get("/api/groups/{groupId}/spending/export", s.handleExportSpending)
}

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

func recurringRuleToDTO(r sqlc.RecurringRule, memberNames map[string]string, asOf string) RecurringRuleDTO {
	active := r.Active == 1
	isDue := active && asOf != "" && r.NextRunDate <= asOf
	cat := strings.TrimSpace(r.Category)
	if cat == "" {
		cat = ledger.DefaultFallbackCategory
	}
	freq, err := ledger.ValidateRecurringFrequency(r.Frequency)
	if err != nil {
		freq = ledger.RecurringFrequencyMonthly
	}
	return RecurringRuleDTO{
		ID:           r.ID,
		GroupID:      r.GroupID,
		Payee:        r.Payee,
		Description:  r.Description,
		Icon:         r.Icon,
		Category:     cat,
		Tags:         parseTagsJSON(r.TagsJson),
		AmountMinor:  r.AmountMinor,
		Currency:     r.Currency,
		PaidByUserID: r.PaidByUserID,
		PaidByName:   memberNames[r.PaidByUserID],
		SplitMode:    r.SplitMode,
		SplitConfig:  parseRecurringSplitConfigJSON(r.SplitConfigJson),
		Frequency:    freq,
		DayOfMonth:   int(r.DayOfMonth),
		NextRunDate:  r.NextRunDate,
		Active:       active,
		IsDue:        isDue,
		CreatedBy:    r.CreatedBy,
		CreatedAt:    r.CreatedAt,
		UpdatedAt:    r.UpdatedAt,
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

func isAnchoredRecurringFrequency(freq string) bool {
	return freq == ledger.RecurringFrequencyMonthly ||
		freq == ledger.RecurringFrequencyQuarterly ||
		freq == ledger.RecurringFrequencyYearly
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

func (s *server) handleListRecurring(ctx context.Context, in *listRecurringInput) (*listRecurringOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	asOf, err := resolveAsOfDate(in.AsOf)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}

	var rulesDTO, dueDTO []RecurringRuleDTO
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		_, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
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
		rulesDTO = make([]RecurringRuleDTO, 0, len(rows))
		dueDTO = []RecurringRuleDTO{}
		for _, r := range rows {
			dto := recurringRuleToDTO(r, members.Names, asOf)
			dto.InstanceCount = counts[r.ID]
			rulesDTO = append(rulesDTO, dto)
			if dto.IsDue {
				dueDTO = append(dueDTO, dto)
			}
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("list recurring rules failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to list recurring bills")
	}

	out := &listRecurringOutput{}
	out.Body.Rules = rulesDTO
	out.Body.DueSuggestions = dueDTO
	return out, nil
}

func (s *server) handleGetRecurringRule(ctx context.Context, in *getRecurringInput) (*recurringRuleDetailOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	asOf, err := resolveAsOfDate(in.AsOf)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}

	var detail RecurringRuleDetailDTO
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
			ID:      in.RuleID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("recurring bill not found")
			}
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		expRows, err := q.ListRecurringRuleExpenses(ctx, sqlc.ListRecurringRuleExpensesParams{
			GroupID:         group.ID,
			RecurringRuleID: sql.NullString{String: rule.ID, Valid: true},
		})
		if err != nil {
			return err
		}
		splitRows, err := q.ListGroupExpenseSplits(ctx, group.ID)
		if err != nil {
			return err
		}
		splitsByExp := make(map[string][]sqlc.ExpenseSplit, len(expRows))
		for _, sp := range splitRows {
			splitsByExp[sp.ExpenseID] = append(splitsByExp[sp.ExpenseID], sp)
		}
		latestSnaps, err := q.ListLatestSnapshotsForUser(ctx, sqlc.ListLatestSnapshotsForUserParams{
			GroupID: group.ID,
			UserID:  caller.ID,
		})
		if err != nil {
			return err
		}
		settledExpIDs := make(map[string]struct{}, len(latestSnaps))
		for _, sn := range latestSnaps {
			settledExpIDs[sn.ExpenseID] = struct{}{}
		}

		instances := make([]RecurringInstanceDTO, 0, len(expRows))
		for _, exp := range expRows {
			domExp := expenseModelToDomain(exp, splitsByExp[exp.ID])
			cat := strings.TrimSpace(exp.Category)
			if cat == "" {
				cat = ledger.DefaultFallbackCategory
			}
			_, isSettled := settledExpIDs[exp.ID]
			instances = append(instances, RecurringInstanceDTO{
				ID:           exp.ID,
				Payee:        exp.Payee,
				Description:  exp.Description,
				Icon:         exp.Icon,
				Category:     cat,
				ExpenseDate:  exp.ExpenseDate,
				AmountMinor:  exp.AmountMinor,
				Currency:     exp.Currency,
				PaidByUserID: exp.PaidByUserID,
				PaidByName:   members.Names[exp.PaidByUserID],
				SplitMode:    exp.SplitMode,
				UserNetMinor: ledger.ExpenseUserNet(domExp, caller.ID),
				IsSettled:    isSettled,
			})
		}

		ruleDTO := recurringRuleToDTO(rule, members.Names, asOf)
		ruleDTO.InstanceCount = len(instances)
		detail = RecurringRuleDetailDTO{
			Rule:      ruleDTO,
			Instances: instances,
			Stats:     computeRecurringStats(instances),
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("get recurring rule failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load recurring bill")
	}
	return &recurringRuleDetailOutput{Body: detail}, nil
}

func (s *server) handleUpdateRecurringRule(ctx context.Context, in *updateRecurringInput) (*recurringRuleWrappedOutput, error) {
	return s.updateRecurringRuleWithTagPatch(ctx, in, nil)
}

func (s *server) updateRecurringRuleWithTagPatch(ctx context.Context, in *updateRecurringInput, tagsPatch *tagPatch) (*recurringRuleWrappedOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	asOf := time.Now().UTC().Format("2006-01-02")

	var updatedRule RecurringRuleDTO
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
			ID:      in.RuleID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("recurring bill not found")
			}
			return err
		}
		if rule.Active != 1 {
			return huma.Error409Conflict("stopped recurring bills cannot be edited")
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}

		mergedPayee := rule.Payee
		if in.Body.Payee != nil {
			mergedPayee = *in.Body.Payee
		}
		mergedDesc := rule.Description
		if in.Body.Description != nil {
			mergedDesc = *in.Body.Description
		}
		payee, desc, err := validatePayeeAndDescription(mergedPayee, mergedDesc)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		amountMinor := rule.AmountMinor
		if in.Body.AmountMinor != nil {
			if *in.Body.AmountMinor <= 0 || *in.Body.AmountMinor > ledger.MaxLedgerAmountMinor {
				return huma.Error422UnprocessableEntity("amount_minor must be positive and within ledger bounds")
			}
			amountMinor = *in.Body.AmountMinor
		}

		groupCurrency := strings.TrimSpace(group.Currency)
		if groupCurrency == "" {
			groupCurrency = ledger.DefaultCurrency
		}
		currency := rule.Currency
		if in.Body.Currency != nil {
			currency, err = validateCurrencyPtr(in.Body.Currency, groupCurrency)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			if currency != groupCurrency {
				return huma.Error422UnprocessableEntity(fmt.Sprintf("recurring rule currency must match group primary currency (%s)", groupCurrency))
			}
		}

		groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
		category, err := resolvePatchedCategory(in.Body.Category, rule.Category, groupCats)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		tags := parseTagsJSON(rule.TagsJson)
		if in.Body.Tags != nil {
			tags, err = validateTags(in.Body.Tags)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		} else if tagsPatch != nil && (len(tagsPatch.add) > 0 || len(tagsPatch.remove) > 0) {
			tags, err = applyTagPatch(tags, tagsPatch, "recurring rule")
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}

		icon := rule.Icon
		if in.Body.Icon != nil {
			icon = strings.TrimSpace(*in.Body.Icon)
		}

		paidBy := rule.PaidByUserID
		if in.Body.PaidByUserID != nil {
			paidBy = strings.TrimSpace(*in.Body.PaidByUserID)
		}
		if _, ok := members.Set[paidBy]; !ok {
			return huma.Error422UnprocessableEntity("paid_by_user_id must be a group member")
		}

		existingFreq, err := ledger.ValidateRecurringFrequency(rule.Frequency)
		if err != nil {
			existingFreq = ledger.RecurringFrequencyMonthly
		}
		frequency := existingFreq
		if in.Body.Frequency != nil {
			frequency, err = ledger.ValidateRecurringFrequency(*in.Body.Frequency)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}

		nextRunDate := rule.NextRunDate
		if in.Body.NextRunDate != nil {
			nextRunDate, err = validateISODate(*in.Body.NextRunDate)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}

		var dayOfMonth int
		if in.Body.DayOfMonth != nil {
			dayOfMonth = *in.Body.DayOfMonth
			if dayOfMonth < 1 || dayOfMonth > 31 {
				return huma.Error422UnprocessableEntity("day_of_month must be between 1 and 31")
			}
		} else if isAnchoredRecurringFrequency(frequency) && !isAnchoredRecurringFrequency(existingFreq) {
			dayOfMonth, err = dayOfMonthFromISODate(nextRunDate)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		} else {
			dayOfMonth = int(rule.DayOfMonth)
			if dayOfMonth < 1 || dayOfMonth > 31 {
				dayOfMonth, err = dayOfMonthFromISODate(nextRunDate)
				if err != nil {
					return huma.Error422UnprocessableEntity(err.Error())
				}
			}
		}

		reqSplitMode := rule.SplitMode
		if in.Body.SplitMode != nil {
			reqSplitMode = strings.TrimSpace(*in.Body.SplitMode)
		}
		switch reqSplitMode {
		case "default", "equal", "exact", "percent", "shares", "personal":
		default:
			return huma.Error422UnprocessableEntity(fmt.Sprintf("invalid split_mode %q", reqSplitMode))
		}

		var ruleSplitMode string
		var ruleSplitCfg RecurringSplitConfigDTO
		if reqSplitMode == "default" {
			ruleSplitMode = "default"
			ruleSplitCfg = RecurringSplitConfigDTO{}
		} else {
			participants := in.Body.Participants
			exactMinor := in.Body.ExactMinor
			percents := in.Body.Percents
			shares := in.Body.Shares
			if reqSplitMode == rule.SplitMode {
				existingCfg := parseRecurringSplitConfigJSON(rule.SplitConfigJson)
				if participants == nil {
					participants = existingCfg.Participants
				}
				if exactMinor == nil {
					exactMinor = existingCfg.ExactMinor
				}
				if percents == nil {
					percents = existingCfg.Percents
				}
				if shares == nil {
					shares = existingCfg.Shares
				}
			}
			resolvedMode, splitRes, _, err := computeSplitsForCreate(
				group, members, amountMinor, paidBy, reqSplitMode,
				participants, exactMinor, percents, shares,
				nil, 0, 0,
			)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			ruleSplitMode, ruleSplitCfg = buildRecurringSplitConfig(
				reqSplitMode, resolvedMode, splitRes,
				participants, exactMinor, percents, shares,
			)
		}

		now := db.NowRFC3339()
		updated, err := q.UpdateRecurringRule(ctx, sqlc.UpdateRecurringRuleParams{
			Payee:           payee,
			Description:     desc,
			Icon:            icon,
			Category:        category,
			TagsJson:        marshalJSONString(tags, "[]"),
			AmountMinor:     amountMinor,
			Currency:        currency,
			PaidByUserID:    paidBy,
			SplitMode:       ruleSplitMode,
			SplitConfigJson: marshalJSONString(ruleSplitCfg, "{}"),
			Frequency:       frequency,
			DayOfMonth:      int64(dayOfMonth),
			NextRunDate:     nextRunDate,
			UpdatedAt:       now,
			ID:              rule.ID,
			GroupID:         group.ID,
		})
		if err != nil {
			return err
		}

		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		beforeDTO := recurringRuleToDTO(rule, members.Names, asOf)
		beforeDTO.InstanceCount = counts[rule.ID]
		updatedRule = recurringRuleToDTO(updated, members.Names, asOf)
		updatedRule.InstanceCount = counts[updated.ID]

		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "recurring",
			EntityID:    updated.ID,
			Action:      "recurring_updated",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s updated recurring %s", caller.Name, expenseDisplayTitle(updated.Payee, updated.Description)),
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeDTO, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(updatedRule, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("update recurring rule failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to update recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	out := &recurringRuleWrappedOutput{}
	out.Body.Rule = updatedRule
	return out, nil
}

const (
	maxLinkableExpenses        = 50
	maxBulkLinkExpenses        = 200
	maxBulkLinkExpenseIDLength = 128
)

func tokenizeMatchText(s string) map[string]struct{} {
	fields := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	tokens := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		if len(f) >= 3 {
			tokens[f] = struct{}{}
		}
	}
	return tokens
}

func scoreLinkableExpenseMatch(rulePayee, ruleDesc, expPayee, expDesc string) int {
	rPayee := strings.ToLower(strings.TrimSpace(rulePayee))
	rTitle := strings.ToLower(strings.TrimSpace(expenseDisplayTitle(rulePayee, ruleDesc)))
	ePayee := strings.ToLower(strings.TrimSpace(expPayee))
	eTitle := strings.ToLower(strings.TrimSpace(expenseDisplayTitle(expPayee, expDesc)))

	if (rPayee != "" && rPayee == ePayee) || (rTitle != "" && rTitle == eTitle) {
		return 3
	}
	if (rPayee != "" && ePayee != "" && (strings.Contains(ePayee, rPayee) || strings.Contains(rPayee, ePayee))) ||
		(rTitle != "" && eTitle != "" && (strings.Contains(eTitle, rTitle) || strings.Contains(rTitle, eTitle))) ||
		(rPayee != "" && eTitle != "" && strings.Contains(eTitle, rPayee)) ||
		(ePayee != "" && rTitle != "" && strings.Contains(rTitle, ePayee)) {
		return 2
	}
	rTokens := tokenizeMatchText(rulePayee + " " + ruleDesc)
	eTokens := tokenizeMatchText(expPayee + " " + expDesc)
	for tok := range rTokens {
		if _, ok := eTokens[tok]; ok {
			return 1
		}
	}
	return 0
}

func (s *server) handleListLinkableExpenses(ctx context.Context, in *listLinkableExpensesInput) (*listLinkableExpensesOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	qLower := strings.ToLower(strings.TrimSpace(in.Query))

	var (
		items      []LinkableExpenseDTO
		totalCount int
	)
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		_, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
			ID:      in.RuleID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("recurring bill not found")
			}
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		rules, err := q.ListGroupRecurringRules(ctx, group.ID)
		if err != nil {
			return err
		}
		ruleTitles := make(map[string]string, len(rules))
		for _, r := range rules {
			ruleTitles[r.ID] = expenseDisplayTitle(r.Payee, r.Description)
		}
		exps, err := q.ListGroupActiveExpenses(ctx, group.ID)
		if err != nil {
			return err
		}
		type scoredCandidate struct {
			dto           LinkableExpenseDTO
			score         int
			alreadyLinked bool
			origIndex     int
		}
		candidates := make([]scoredCandidate, 0, len(exps))
		for i, exp := range exps {
			if exp.RecurringRuleID.Valid && exp.RecurringRuleID.String == rule.ID {
				continue
			}
			if qLower != "" {
				amtFormatted := ledger.FormatMinorCurrency(exp.AmountMinor, exp.Currency)
				amtDecimal := formatDecimalMinor(exp.AmountMinor, exp.Currency)
				if !matchesQueryFilter(qLower, exp.Payee, exp.Description, exp.ExpenseDate, amtFormatted, amtDecimal) {
					continue
				}
			}
			cat := strings.TrimSpace(exp.Category)
			if cat == "" {
				cat = ledger.DefaultFallbackCategory
			}
			var curRuleID, curRuleTitle string
			if exp.RecurringRuleID.Valid && exp.RecurringRuleID.String != "" {
				curRuleID = exp.RecurringRuleID.String
				curRuleTitle = ruleTitles[curRuleID]
			}
			candidates = append(candidates, scoredCandidate{
				dto: LinkableExpenseDTO{
					ID:                        exp.ID,
					Payee:                     exp.Payee,
					Description:               exp.Description,
					Icon:                      exp.Icon,
					Category:                  cat,
					ExpenseDate:               exp.ExpenseDate,
					AmountMinor:               exp.AmountMinor,
					Currency:                  exp.Currency,
					PaidByUserID:              exp.PaidByUserID,
					PaidByName:                members.Names[exp.PaidByUserID],
					CurrentRecurringRuleID:    curRuleID,
					CurrentRecurringRuleTitle: curRuleTitle,
				},
				score:         scoreLinkableExpenseMatch(rule.Payee, rule.Description, exp.Payee, exp.Description),
				alreadyLinked: curRuleID != "",
				origIndex:     i,
			})
		}
		slices.SortFunc(candidates, func(a, b scoredCandidate) int {
			if a.score != b.score {
				return b.score - a.score
			}
			if a.alreadyLinked != b.alreadyLinked {
				if a.alreadyLinked {
					return 1
				}
				return -1
			}
			return a.origIndex - b.origIndex
		})
		totalCount = len(candidates)
		limit := min(totalCount, maxLinkableExpenses)
		items = make([]LinkableExpenseDTO, 0, limit)
		for _, c := range candidates[:limit] {
			items = append(items, c.dto)
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("list linkable recurring expenses failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to list linkable expenses")
	}
	hasMore := totalCount > maxLinkableExpenses
	out := &listLinkableExpensesOutput{}
	out.Body.Expenses = items
	out.Body.HasMore = hasMore
	out.Body.Truncated = hasMore
	out.Body.TotalCount = totalCount
	return out, nil
}

func (s *server) handleAttachExpenseToRecurring(ctx context.Context, in *attachExpenseToRecurringInput) (*recurringExpenseLinkOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	expenseID := strings.TrimSpace(in.Body.ExpenseID)
	if expenseID == "" {
		return nil, huma.Error422UnprocessableEntity("expense_id is required")
	}
	asOf := time.Now().UTC().Format("2006-01-02")

	var (
		expenseDetail ExpenseDetailDTO
		ruleDTO       RecurringRuleDTO
	)
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
			ID:      in.RuleID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("recurring bill not found")
			}
			return err
		}
		exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      expenseID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		if exp.DeletedAt.Valid {
			return huma.Error409Conflict("cannot link a deleted expense to a recurring bill")
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}

		// Idempotent re-attach: return 200 OK without duplicating activity logs.
		if exp.RecurringRuleID.Valid && exp.RecurringRuleID.String == rule.ID {
			counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
			if err != nil {
				return err
			}
			expenseDetail, err = s.loadExpenseDetailTx(ctx, q, group.ID, exp.ID, caller.ID)
			if err != nil {
				return err
			}
			ruleDTO = recurringRuleToDTO(rule, members.Names, asOf)
			ruleDTO.InstanceCount = counts[rule.ID]
			return nil
		}

		prevRuleID := ""
		prevRuleTitle := ""
		if exp.RecurringRuleID.Valid && exp.RecurringRuleID.String != "" {
			prevRuleID = exp.RecurringRuleID.String
			if prevRule, getErr := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
				ID:      prevRuleID,
				GroupID: group.ID,
			}); getErr == nil {
				prevRuleTitle = expenseDisplayTitle(prevRule.Payee, prevRule.Description)
			}
		}

		now := db.NowRFC3339()
		if _, err := q.SetExpenseRecurringRule(ctx, sqlc.SetExpenseRecurringRuleParams{
			RecurringRuleID: sql.NullString{String: rule.ID, Valid: true},
			UpdatedAt:       now,
			ID:              exp.ID,
			GroupID:         group.ID,
		}); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("cannot link a deleted expense to a recurring bill")
			}
			return err
		}

		ruleTitle := expenseDisplayTitle(rule.Payee, rule.Description)
		beforeAudit := recurringLinkAuditState{
			ExpenseID:          exp.ID,
			RecurringRuleID:    prevRuleID,
			RecurringRuleTitle: prevRuleTitle,
		}
		afterAudit := recurringLinkAuditState{
			ExpenseID:             exp.ID,
			RecurringRuleID:       rule.ID,
			RecurringRuleTitle:    ruleTitle,
			PreviousRecurringRule: prevRuleID,
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    exp.ID,
			Action:      "recurring_linked",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s linked %s to recurring %s", caller.Name, expenseDisplayTitle(exp.Payee, exp.Description), ruleTitle),
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeAudit, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(afterAudit, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		expenseDetail, err = s.loadExpenseDetailTx(ctx, q, group.ID, exp.ID, caller.ID)
		if err != nil {
			return err
		}
		ruleDTO = recurringRuleToDTO(rule, members.Names, asOf)
		ruleDTO.InstanceCount = counts[rule.ID]
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("attach expense to recurring rule failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to link expense to recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	out := &recurringExpenseLinkOutput{}
	out.Body.Expense = expenseDetail
	out.Body.Rule = ruleDTO
	return out, nil
}

func normalizeBulkExpenseIDs(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, errors.New("expense_ids must contain at least one expense ID")
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, id := range raw {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			return nil, errors.New("expense_ids must not contain empty values")
		}
		if len(trimmed) > maxBulkLinkExpenseIDLength {
			return nil, fmt.Errorf("expense_ids entries cannot exceed %d characters", maxBulkLinkExpenseIDLength)
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		return nil, errors.New("expense_ids must contain at least one expense ID")
	}
	if len(out) > maxBulkLinkExpenses {
		return nil, fmt.Errorf("expense_ids cannot exceed %d items per request", maxBulkLinkExpenses)
	}
	return out, nil
}

func attachExpensesToRuleTx(
	ctx context.Context,
	q *sqlc.Queries,
	caller *sqlc.User,
	group sqlc.Group,
	rule sqlc.RecurringRule,
	expenseIDs []string,
	guard expenseWindowGuard,
	now string,
) (linkedIDs []string, reassignedCount int, err error) {
	rules, err := q.ListGroupRecurringRules(ctx, group.ID)
	if err != nil {
		return nil, 0, err
	}
	ruleTitles := make(map[string]string, len(rules))
	for _, r := range rules {
		ruleTitles[r.ID] = expenseDisplayTitle(r.Payee, r.Description)
	}

	// Validate every requested expense exists in this group, passes any window guard,
	// and is non-deleted before mutating.
	type pendingLink struct {
		exp           sqlc.Expense
		prevRuleID    string
		prevRuleTitle string
	}
	pending := make([]pendingLink, 0, len(expenseIDs))
	for _, expID := range expenseIDs {
		exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      expID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, 0, huma.Error404NotFound("one or more expenses were not found")
			}
			return nil, 0, err
		}
		if guard != nil {
			spRows, spErr := q.ListExpenseSplits(ctx, exp.ID)
			if spErr != nil {
				return nil, 0, spErr
			}
			if err := guard(ctx, q, caller, group, exp, spRows); err != nil {
				return nil, 0, err
			}
		}
		if exp.DeletedAt.Valid {
			return nil, 0, huma.Error409Conflict("cannot link a deleted expense to a recurring bill")
		}
		if exp.RecurringRuleID.Valid && exp.RecurringRuleID.String == rule.ID {
			continue
		}
		var prevRuleID, prevRuleTitle string
		if exp.RecurringRuleID.Valid && exp.RecurringRuleID.String != "" {
			prevRuleID = exp.RecurringRuleID.String
			prevRuleTitle = ruleTitles[prevRuleID]
		}
		pending = append(pending, pendingLink{
			exp:           exp,
			prevRuleID:    prevRuleID,
			prevRuleTitle: prevRuleTitle,
		})
	}

	linkedIDs = make([]string, 0, len(pending))
	bulkItems := make([]recurringBulkLinkItem, 0, len(pending))
	reassignedCount = 0
	for _, p := range pending {
		if _, err := q.SetExpenseRecurringRule(ctx, sqlc.SetExpenseRecurringRuleParams{
			RecurringRuleID: sql.NullString{String: rule.ID, Valid: true},
			UpdatedAt:       now,
			ID:              p.exp.ID,
			GroupID:         group.ID,
		}); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, 0, huma.Error409Conflict("cannot link a deleted expense to a recurring bill")
			}
			return nil, 0, err
		}
		linkedIDs = append(linkedIDs, p.exp.ID)
		if p.prevRuleID != "" {
			reassignedCount++
		}
		bulkItems = append(bulkItems, recurringBulkLinkItem{
			ExpenseID:                  p.exp.ID,
			Title:                      expenseDisplayTitle(p.exp.Payee, p.exp.Description),
			ExpenseDate:                p.exp.ExpenseDate,
			AmountMinor:                p.exp.AmountMinor,
			Currency:                   p.exp.Currency,
			PreviousRecurringRuleID:    p.prevRuleID,
			PreviousRecurringRuleTitle: p.prevRuleTitle,
		})
	}

	ruleTitle := expenseDisplayTitle(rule.Payee, rule.Description)
	switch len(pending) {
	case 0:
		// Idempotent no-op: do not emit duplicate activity log rows.
	case 1:
		p := pending[0]
		beforeAudit := recurringLinkAuditState{
			ExpenseID:          p.exp.ID,
			RecurringRuleID:    p.prevRuleID,
			RecurringRuleTitle: p.prevRuleTitle,
		}
		afterAudit := recurringLinkAuditState{
			ExpenseID:             p.exp.ID,
			RecurringRuleID:       rule.ID,
			RecurringRuleTitle:    ruleTitle,
			PreviousRecurringRule: p.prevRuleID,
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    p.exp.ID,
			Action:      "recurring_linked",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s linked %s to recurring %s", caller.Name, expenseDisplayTitle(p.exp.Payee, p.exp.Description), ruleTitle),
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeAudit, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(afterAudit, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return nil, 0, err
		}
	default:
		batchAudit := recurringBulkLinkAuditState{
			RecurringRuleID:    rule.ID,
			RecurringRuleTitle: ruleTitle,
			Count:              len(pending),
			ReassignedCount:    reassignedCount,
			Expenses:           bulkItems,
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "recurring",
			EntityID:    rule.ID,
			Action:      "recurring_linked",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s linked %d expenses to %s", caller.Name, len(pending), ruleTitle),
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{String: marshalJSONString(batchAudit, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return nil, 0, err
		}
	}

	return linkedIDs, reassignedCount, nil
}

func (s *server) handleBulkAttachExpensesToRecurring(ctx context.Context, in *bulkAttachExpensesToRecurringInput) (*bulkAttachExpensesToRecurringOutput, error) {
	return s.bulkAttachExpensesToRecurringWithGuard(ctx, in, nil)
}

func (s *server) bulkAttachExpensesToRecurringWithGuard(ctx context.Context, in *bulkAttachExpensesToRecurringInput, guard expenseWindowGuard) (*bulkAttachExpensesToRecurringOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	expenseIDs, err := normalizeBulkExpenseIDs(in.Body.ExpenseIDs)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	asOf := time.Now().UTC().Format("2006-01-02")

	var (
		ruleDTO         RecurringRuleDTO
		linkedIDs       []string
		reassignedCount int
	)
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
			ID:      in.RuleID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("recurring bill not found")
			}
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}

		now := db.NowRFC3339()
		linkedIDs, reassignedCount, err = attachExpensesToRuleTx(ctx, q, caller, group, rule, expenseIDs, guard, now)
		if err != nil {
			return err
		}

		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		ruleDTO = recurringRuleToDTO(rule, members.Names, asOf)
		ruleDTO.InstanceCount = counts[rule.ID]
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) {
			return nil, err
		}
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("bulk attach expenses to recurring rule failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to link expenses to recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	out := &bulkAttachExpensesToRecurringOutput{}
	out.Body.Rule = ruleDTO
	out.Body.LinkedCount = len(linkedIDs)
	out.Body.ReassignedCount = reassignedCount
	out.Body.LinkedIDs = linkedIDs
	return out, nil
}

func (s *server) handleDetachExpenseFromRecurring(ctx context.Context, in *detachExpenseFromRecurringInput) (*recurringExpenseLinkOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	asOf := time.Now().UTC().Format("2006-01-02")

	var (
		expenseDetail ExpenseDetailDTO
		ruleDTO       RecurringRuleDTO
	)
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
			ID:      in.RuleID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("recurring bill not found")
			}
			return err
		}
		exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      in.ExpenseID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		if exp.DeletedAt.Valid {
			return huma.Error409Conflict("cannot unlink a deleted expense")
		}
		if !exp.RecurringRuleID.Valid || exp.RecurringRuleID.String != rule.ID {
			return huma.Error409Conflict("expense is not linked to this recurring bill")
		}

		now := db.NowRFC3339()
		if _, err := q.SetExpenseRecurringRule(ctx, sqlc.SetExpenseRecurringRuleParams{
			RecurringRuleID: sql.NullString{},
			UpdatedAt:       now,
			ID:              exp.ID,
			GroupID:         group.ID,
		}); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("cannot unlink a deleted expense")
			}
			return err
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		ruleTitle := expenseDisplayTitle(rule.Payee, rule.Description)
		beforeAudit := recurringLinkAuditState{
			ExpenseID:          exp.ID,
			RecurringRuleID:    rule.ID,
			RecurringRuleTitle: ruleTitle,
		}
		afterAudit := recurringLinkAuditState{
			ExpenseID:             exp.ID,
			PreviousRecurringRule: rule.ID,
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    exp.ID,
			Action:      "recurring_unlinked",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s unlinked %s from recurring %s", caller.Name, expenseDisplayTitle(exp.Payee, exp.Description), ruleTitle),
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeAudit, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(afterAudit, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		expenseDetail, err = s.loadExpenseDetailTx(ctx, q, group.ID, exp.ID, caller.ID)
		if err != nil {
			return err
		}
		ruleDTO = recurringRuleToDTO(rule, members.Names, asOf)
		ruleDTO.InstanceCount = counts[rule.ID]
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("detach expense from recurring rule failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to unlink expense from recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	out := &recurringExpenseLinkOutput{}
	out.Body.Expense = expenseDetail
	out.Body.Rule = ruleDTO
	return out, nil
}

func (s *server) handleBulkDetachExpensesFromRecurring(ctx context.Context, in *bulkDetachExpensesFromRecurringInput) (*bulkDetachExpensesFromRecurringOutput, error) {
	return s.bulkDetachExpensesFromRecurringWithGuard(ctx, in, nil)
}

func (s *server) bulkDetachExpensesFromRecurringWithGuard(ctx context.Context, in *bulkDetachExpensesFromRecurringInput, guard expenseWindowGuard) (*bulkDetachExpensesFromRecurringOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	expenseIDs, err := normalizeBulkExpenseIDs(in.Body.ExpenseIDs)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	asOf := time.Now().UTC().Format("2006-01-02")

	var (
		ruleDTO     RecurringRuleDTO
		unlinkedIDs []string
	)
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
			ID:      in.RuleID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("recurring bill not found")
			}
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}

		// Validate every requested expense exists in this group, passes any window guard,
		// and is non-deleted before mutating.
		// Expenses already unlinked or linked to a different rule are ignored as idempotent no-ops.
		pending := make([]sqlc.Expense, 0, len(expenseIDs))
		for _, expID := range expenseIDs {
			exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
				ID:      expID,
				GroupID: group.ID,
			})
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return huma.Error404NotFound("one or more expenses were not found")
				}
				return err
			}
			if guard != nil {
				spRows, spErr := q.ListExpenseSplits(ctx, exp.ID)
				if spErr != nil {
					return spErr
				}
				if err := guard(ctx, q, caller, group, exp, spRows); err != nil {
					return err
				}
			}
			if exp.DeletedAt.Valid {
				return huma.Error409Conflict("cannot unlink a deleted expense")
			}
			if !exp.RecurringRuleID.Valid || exp.RecurringRuleID.String != rule.ID {
				continue
			}
			pending = append(pending, exp)
		}

		now := db.NowRFC3339()
		unlinkedIDs = make([]string, 0, len(pending))
		bulkItems := make([]recurringBulkLinkItem, 0, len(pending))
		for _, exp := range pending {
			if _, err := q.SetExpenseRecurringRule(ctx, sqlc.SetExpenseRecurringRuleParams{
				RecurringRuleID: sql.NullString{},
				UpdatedAt:       now,
				ID:              exp.ID,
				GroupID:         group.ID,
			}); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return huma.Error409Conflict("cannot unlink a deleted expense")
				}
				return err
			}
			unlinkedIDs = append(unlinkedIDs, exp.ID)
			bulkItems = append(bulkItems, recurringBulkLinkItem{
				ExpenseID:   exp.ID,
				Title:       expenseDisplayTitle(exp.Payee, exp.Description),
				ExpenseDate: exp.ExpenseDate,
				AmountMinor: exp.AmountMinor,
				Currency:    exp.Currency,
			})
		}

		ruleTitle := expenseDisplayTitle(rule.Payee, rule.Description)
		switch len(pending) {
		case 0:
			// Idempotent no-op: do not emit duplicate activity log rows.
		case 1:
			exp := pending[0]
			beforeAudit := recurringLinkAuditState{
				ExpenseID:          exp.ID,
				RecurringRuleID:    rule.ID,
				RecurringRuleTitle: ruleTitle,
			}
			afterAudit := recurringLinkAuditState{
				ExpenseID:             exp.ID,
				PreviousRecurringRule: rule.ID,
			}
			if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
				ID:          db.NewID(),
				GroupID:     group.ID,
				EntityType:  "expense",
				EntityID:    exp.ID,
				Action:      "recurring_unlinked",
				ActorUserID: caller.ID,
				Summary:     fmt.Sprintf("%s unlinked %s from recurring %s", caller.Name, expenseDisplayTitle(exp.Payee, exp.Description), ruleTitle),
				BeforeJson:  sql.NullString{String: marshalJSONString(beforeAudit, "{}"), Valid: true},
				AfterJson:   sql.NullString{String: marshalJSONString(afterAudit, "{}"), Valid: true},
				CreatedAt:   now,
			}); err != nil {
				return err
			}
		default:
			batchAudit := recurringBulkLinkAuditState{
				RecurringRuleID:    rule.ID,
				RecurringRuleTitle: ruleTitle,
				Count:              len(pending),
				Expenses:           bulkItems,
			}
			if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
				ID:          db.NewID(),
				GroupID:     group.ID,
				EntityType:  "recurring",
				EntityID:    rule.ID,
				Action:      "recurring_unlinked",
				ActorUserID: caller.ID,
				Summary:     fmt.Sprintf("%s unlinked %d expenses from %s", caller.Name, len(pending), ruleTitle),
				BeforeJson:  sql.NullString{},
				AfterJson:   sql.NullString{String: marshalJSONString(batchAudit, "{}"), Valid: true},
				CreatedAt:   now,
			}); err != nil {
				return err
			}
		}

		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		ruleDTO = recurringRuleToDTO(rule, members.Names, asOf)
		ruleDTO.InstanceCount = counts[rule.ID]
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) {
			return nil, err
		}
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("bulk detach expenses from recurring rule failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to unlink expenses from recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	out := &bulkDetachExpensesFromRecurringOutput{}
	out.Body.Rule = ruleDTO
	out.Body.UnlinkedCount = len(unlinkedIDs)
	out.Body.UnlinkedIDs = unlinkedIDs
	return out, nil
}

func (s *server) handleCreateRecurring(ctx context.Context, in *createRecurringInput) (*recurringRuleOutput, error) {
	out, _, _, err := s.createRecurringWithLinks(ctx, in, nil, nil)
	return out, err
}

func (s *server) createRecurringWithLinks(ctx context.Context, in *createRecurringInput, linkExpenseIDs []string, guard expenseWindowGuard) (*recurringRuleOutput, []string, int, error) {
	_, preGroup, err := s.requireGroupMember(ctx, in.GroupID)
	if err != nil {
		return nil, nil, 0, err
	}
	var normLinkIDs []string
	if len(linkExpenseIDs) > 0 {
		normLinkIDs, err = normalizeBulkExpenseIDs(linkExpenseIDs)
		if err != nil {
			return nil, nil, 0, huma.Error422UnprocessableEntity(err.Error())
		}
	}

	payee, desc, err := validatePayeeAndDescription(in.Body.Payee, in.Body.Description)
	if err != nil {
		return nil, nil, 0, huma.Error422UnprocessableEntity(err.Error())
	}
	if in.Body.AmountMinor <= 0 || in.Body.AmountMinor > ledger.MaxLedgerAmountMinor {
		return nil, nil, 0, huma.Error422UnprocessableEntity("amount_minor must be positive and within ledger bounds")
	}
	groupCurrency := strings.TrimSpace(preGroup.Currency)
	if groupCurrency == "" {
		groupCurrency = ledger.DefaultCurrency
	}
	currency, err := validateCurrencyPtr(in.Body.Currency, groupCurrency)
	if err != nil {
		return nil, nil, 0, huma.Error422UnprocessableEntity(err.Error())
	}
	if currency != groupCurrency {
		return nil, nil, 0, huma.Error422UnprocessableEntity(fmt.Sprintf("recurring rule currency must match group primary currency (%s)", groupCurrency))
	}
	normTags, err := validateTags(in.Body.Tags)
	if err != nil {
		return nil, nil, 0, huma.Error422UnprocessableEntity(err.Error())
	}
	nextRunDate, err := validateISODate(in.Body.NextRunDate)
	if err != nil {
		return nil, nil, 0, huma.Error422UnprocessableEntity(err.Error())
	}
	frequency, err := ledger.ValidateRecurringFrequency(in.Body.Frequency)
	if err != nil {
		return nil, nil, 0, huma.Error422UnprocessableEntity(err.Error())
	}
	dayOfMonth := in.Body.DayOfMonth
	if dayOfMonth == 0 {
		dayOfMonth, err = dayOfMonthFromISODate(nextRunDate)
		if err != nil {
			return nil, nil, 0, huma.Error422UnprocessableEntity(err.Error())
		}
	}
	if dayOfMonth < 1 || dayOfMonth > 31 {
		return nil, nil, 0, huma.Error422UnprocessableEntity("day_of_month must be between 1 and 31")
	}

	reqSplitMode := strings.TrimSpace(in.Body.SplitMode)
	if reqSplitMode == "" {
		reqSplitMode = "default"
	}
	switch reqSplitMode {
	case "default", "equal", "exact", "percent", "shares", "personal":
	default:
		return nil, nil, 0, huma.Error422UnprocessableEntity(fmt.Sprintf("invalid split_mode %q", reqSplitMode))
	}

	paidBy := strings.TrimSpace(in.Body.PaidByUserID)
	icon := strings.TrimSpace(in.Body.Icon)
	asOf := time.Now().UTC().Format("2006-01-02")

	var (
		dto             RecurringRuleDTO
		linkedIDs       []string
		reassignedCount int
	)
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		txGroupCurr := strings.TrimSpace(group.Currency)
		if txGroupCurr == "" {
			txGroupCurr = ledger.DefaultCurrency
		}
		if txGroupCurr != currency {
			return huma.Error409Conflict("group currency changed while creating recurring rule; please retry")
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		if _, ok := members.Set[paidBy]; !ok {
			return huma.Error422UnprocessableEntity("paid_by_user_id must be a group member")
		}

		// Validate split parameters against current group members.
		var ruleSplitMode string
		var ruleSplitCfg RecurringSplitConfigDTO
		if reqSplitMode == "default" {
			ruleSplitMode = "default"
			ruleSplitCfg = RecurringSplitConfigDTO{}
		} else {
			resolvedMode, splitRes, _, err := computeSplitsForCreate(
				group, members, in.Body.AmountMinor, paidBy, reqSplitMode,
				in.Body.Participants, in.Body.ExactMinor, in.Body.Percents, in.Body.Shares,
				nil, 0, 0,
			)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			ruleSplitMode, ruleSplitCfg = buildRecurringSplitConfig(
				reqSplitMode, resolvedMode, splitRes,
				in.Body.Participants, in.Body.ExactMinor, in.Body.Percents, in.Body.Shares,
			)
		}

		groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
		var activeExps []sqlc.Expense
		loadActiveExps := func() ([]sqlc.Expense, error) {
			if activeExps != nil {
				return activeExps, nil
			}
			rows, listErr := q.ListGroupActiveExpenses(ctx, group.ID)
			if listErr != nil {
				return nil, listErr
			}
			activeExps = rows
			return activeExps, nil
		}

		var category string
		if strings.TrimSpace(in.Body.Category) != "" {
			resolved, catErr := ledger.ResolveCategory(in.Body.Category, groupCats)
			if catErr != nil {
				return huma.Error422UnprocessableEntity(catErr.Error())
			}
			category = resolved
		} else {
			exps, listErr := loadActiveExps()
			if listErr != nil {
				return listErr
			}
			suggestedCat, _ := ledger.SuggestCategoryFromFields(payee, desc, normTags, buildCategoryHistory(exps), groupCats)
			category = suggestedCat
		}

		now := db.NowRFC3339()
		created, err := q.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
			ID:              db.NewID(),
			GroupID:         group.ID,
			Payee:           payee,
			Description:     desc,
			Icon:            icon,
			Category:        category,
			TagsJson:        marshalJSONString(normTags, "[]"),
			AmountMinor:     in.Body.AmountMinor,
			Currency:        currency,
			PaidByUserID:    paidBy,
			SplitMode:       ruleSplitMode,
			SplitConfigJson: marshalJSONString(ruleSplitCfg, "{}"),
			Frequency:       frequency,
			DayOfMonth:      int64(dayOfMonth),
			NextRunDate:     nextRunDate,
			Active:          1,
			CreatedBy:       caller.ID,
			CreatedAt:       now,
			UpdatedAt:       now,
		})
		if err != nil {
			return err
		}

		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "recurring",
			EntityID:    created.ID,
			Action:      "recurring_created",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s set %s (%s) to repeat %s", caller.Name, expenseDisplayTitle(created.Payee, created.Description), ledger.FormatMinorCurrency(created.AmountMinor, created.Currency), frequency),
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{String: marshalJSONString(recurringRuleToDTO(created, members.Names, asOf), "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		dto = recurringRuleToDTO(created, members.Names, asOf)
		if len(normLinkIDs) > 0 {
			linkedIDs, reassignedCount, err = attachExpensesToRuleTx(ctx, q, caller, group, created, normLinkIDs, guard, now)
			if err != nil {
				return err
			}
			counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
			if err != nil {
				return err
			}
			dto.InstanceCount = counts[created.ID]
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) {
			return nil, nil, 0, err
		}
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, nil, 0, err
		}
		log.Printf("create recurring rule failed: %v", err)
		return nil, nil, 0, huma.Error500InternalServerError("failed to create recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	return &recurringRuleOutput{Body: dto}, linkedIDs, reassignedCount, nil
}

func (s *server) handleConfirmRecurring(ctx context.Context, in *confirmRecurringInput) (*confirmRecurringOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	expectedRunDate, err := validateISODate(in.Body.ExpectedRunDate)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("expected_run_date is required: " + err.Error())
	}
	if in.Body.AmountMinor != nil {
		if *in.Body.AmountMinor <= 0 || *in.Body.AmountMinor > ledger.MaxLedgerAmountMinor {
			return nil, huma.Error422UnprocessableEntity("amount_minor must be positive and within ledger bounds")
		}
	}
	overrideDate := ""
	if in.Body.ExpenseDate != nil {
		parsed, err := validateISODate(*in.Body.ExpenseDate)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		overrideDate = parsed
	}
	overridePaidBy := ""
	if in.Body.PaidByUserID != nil {
		trimmed := strings.TrimSpace(*in.Body.PaidByUserID)
		if trimmed == "" {
			return nil, huma.Error422UnprocessableEntity("paid_by_user_id must not be empty")
		}
		overridePaidBy = trimmed
	}
	note := strings.TrimSpace(in.Body.Note)
	asOf := time.Now().UTC().Format("2006-01-02")

	var (
		expenseDetail ExpenseDetailDTO
		updatedRule   RecurringRuleDTO
		actorID       string
		groupName     string
		pushBody      string
	)
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		groupName = group.Name
		rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
			ID:      in.RuleID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("recurring bill not found")
			}
			return err
		}
		if rule.Active != 1 {
			return huma.Error409Conflict("recurring bill is no longer active")
		}
		if expectedRunDate != rule.NextRunDate {
			return huma.Error409Conflict(fmt.Sprintf("recurring bill for %s was already confirmed or skipped (next due %s)", expectedRunDate, rule.NextRunDate))
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}

		effectiveAmount := rule.AmountMinor
		if in.Body.AmountMinor != nil {
			effectiveAmount = *in.Body.AmountMinor
		}
		effectiveDate := rule.NextRunDate
		if overrideDate != "" {
			effectiveDate = overrideDate
		}
		effectivePaidBy := rule.PaidByUserID
		if overridePaidBy != "" {
			effectivePaidBy = overridePaidBy
		}
		if _, ok := members.Set[effectivePaidBy]; !ok {
			return huma.Error422UnprocessableEntity("paid_by_user_id must be a group member")
		}

		nextRunDate, err := ledger.AdvanceRecurringDate(rule.NextRunDate, int(rule.DayOfMonth), rule.Frequency)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		mode, splitRes, err := computeSplitsForRecurringConfirm(group, members, rule, effectiveAmount, effectivePaidBy)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		now := db.NowRFC3339()
		advanced, err := q.AdvanceRecurringRuleNextRun(ctx, sqlc.AdvanceRecurringRuleNextRunParams{
			NewNextRunDate:      nextRunDate,
			UpdatedAt:           now,
			ID:                  rule.ID,
			GroupID:             group.ID,
			ExpectedNextRunDate: rule.NextRunDate,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("recurring bill was already confirmed or skipped")
			}
			return err
		}

		expID := db.NewID()
		tags := parseTagsJSON(rule.TagsJson)
		ruleCategory := strings.TrimSpace(rule.Category)
		if ruleCategory == "" {
			ruleCategory = ledger.DefaultFallbackCategory
		}
		if _, err := q.CreateExpense(ctx, sqlc.CreateExpenseParams{
			ID:                expID,
			GroupID:           group.ID,
			Payee:             rule.Payee,
			Description:       rule.Description,
			Icon:              rule.Icon,
			Category:          ruleCategory,
			TagsJson:          rule.TagsJson,
			MetadataJson:      "{}",
			ExpenseDate:       effectiveDate,
			AmountMinor:       splitRes.TotalMinor,
			Currency:          rule.Currency,
			PaidByUserID:      effectivePaidBy,
			SplitMode:         mode,
			TaxMinor:          0,
			TipMinor:          0,
			ReceiptUri:        sql.NullString{},
			ImportFingerprint: nullableFingerprint(effectiveDate, splitRes.TotalMinor, expenseMatchKey(rule.Payee, rule.Description)),
			RecurringRuleID:   sql.NullString{String: rule.ID, Valid: true},
			DeletedAt:         sql.NullString{},
			CreatedBy:         caller.ID,
			CreatedAt:         now,
			UpdatedAt:         now,
		}); err != nil {
			return err
		}

		for _, sh := range splitRes.Shares {
			if err := q.InsertExpenseSplit(ctx, sqlc.InsertExpenseSplitParams{
				ID:         db.NewID(),
				ExpenseID:  expID,
				UserID:     sh.UserID,
				OwedMinor:  sh.OwedMinor,
				ShareValue: sh.ShareValue,
			}); err != nil {
				return err
			}
		}

		auditAfter := expenseAuditState{
			Payee:        rule.Payee,
			Description:  rule.Description,
			Icon:         rule.Icon,
			ExpenseDate:  effectiveDate,
			AmountMinor:  splitRes.TotalMinor,
			PaidByUserID: effectivePaidBy,
			SplitMode:    mode,
			Splits:       splitRes.OwedByUser,
			Category:     ruleCategory,
			Tags:         tags,
		}
		summary := fmt.Sprintf("%s confirmed recurring %s (%s)", caller.Name, expenseDisplayTitle(rule.Payee, rule.Description), ledger.FormatMinorCurrency(splitRes.TotalMinor, rule.Currency))
		pushBody = summary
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
			return err
		}

		if note != "" {
			cNow := db.NowRFC3339()
			if _, err := q.CreateExpenseComment(ctx, sqlc.CreateExpenseCommentParams{
				ID:        db.NewID(),
				ExpenseID: expID,
				UserID:    caller.ID,
				Body:      note,
				CreatedAt: cNow,
			}); err != nil {
				return err
			}
			if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
				ID:          db.NewID(),
				GroupID:     group.ID,
				EntityType:  "expense",
				EntityID:    expID,
				Action:      "comment",
				ActorUserID: caller.ID,
				Summary:     note,
				BeforeJson:  sql.NullString{},
				AfterJson:   sql.NullString{},
				CreatedAt:   cNow,
			}); err != nil {
				return err
			}
		}

		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		expenseDetail, err = s.loadExpenseDetailTx(ctx, q, group.ID, expID, caller.ID)
		if err != nil {
			return err
		}
		updatedRule = recurringRuleToDTO(advanced, members.Names, asOf)
		updatedRule.InstanceCount = counts[advanced.ID]
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("confirm recurring rule failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to confirm recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
		Title: groupName,
		Body:  pushBody,
		URL:   expenseURL(in.GroupID, expenseDetail.ID),
		Tag:   "recurring-" + updatedRule.ID,
	})
	s.checkAndNotifyBudgetThresholds(ctx, in.GroupID, expenseDetail.ExpenseDate)

	out := &confirmRecurringOutput{}
	out.Body.Expense = expenseDetail
	out.Body.Rule = updatedRule
	return out, nil
}

func (s *server) handleSkipRecurring(ctx context.Context, in *skipRecurringInput) (*recurringRuleWrappedOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	expectedRunDate, err := validateISODate(in.Body.ExpectedRunDate)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("expected_run_date is required: " + err.Error())
	}
	asOf := time.Now().UTC().Format("2006-01-02")

	var updatedRule RecurringRuleDTO
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
			ID:      in.RuleID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("recurring bill not found")
			}
			return err
		}
		if rule.Active != 1 {
			return huma.Error409Conflict("recurring bill is no longer active")
		}
		if expectedRunDate != rule.NextRunDate {
			return huma.Error409Conflict(fmt.Sprintf("recurring bill for %s was already confirmed or skipped (next due %s)", expectedRunDate, rule.NextRunDate))
		}

		nextRunDate, err := ledger.AdvanceRecurringDate(rule.NextRunDate, int(rule.DayOfMonth), rule.Frequency)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}
		now := db.NowRFC3339()
		advanced, err := q.AdvanceRecurringRuleNextRun(ctx, sqlc.AdvanceRecurringRuleNextRunParams{
			NewNextRunDate:      nextRunDate,
			UpdatedAt:           now,
			ID:                  rule.ID,
			GroupID:             group.ID,
			ExpectedNextRunDate: rule.NextRunDate,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("recurring bill was already confirmed or skipped")
			}
			return err
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		beforeRule := recurringRuleToDTO(rule, members.Names, asOf)
		beforeRule.InstanceCount = counts[rule.ID]
		updatedRule = recurringRuleToDTO(advanced, members.Names, asOf)
		updatedRule.InstanceCount = counts[advanced.ID]
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "recurring",
			EntityID:    advanced.ID,
			Action:      "recurring_skipped",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s skipped recurring %s for %s", caller.Name, expenseDisplayTitle(advanced.Payee, advanced.Description), rule.NextRunDate),
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeRule, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(updatedRule, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("skip recurring rule failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to skip recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	out := &recurringRuleWrappedOutput{}
	out.Body.Rule = updatedRule
	return out, nil
}

func (s *server) handleStopRecurring(ctx context.Context, in *recurringPathInput) (*recurringRuleWrappedOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	asOf := time.Now().UTC().Format("2006-01-02")

	var updatedRule RecurringRuleDTO
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
			ID:      in.RuleID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("recurring bill not found")
			}
			return err
		}
		if rule.Active != 1 {
			return huma.Error409Conflict("recurring bill is already stopped")
		}
		now := db.NowRFC3339()
		stopped, err := q.DeactivateRecurringRule(ctx, sqlc.DeactivateRecurringRuleParams{
			UpdatedAt: now,
			ID:        rule.ID,
			GroupID:   group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("recurring bill is already stopped")
			}
			return err
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		beforeRule := recurringRuleToDTO(rule, members.Names, asOf)
		beforeRule.InstanceCount = counts[rule.ID]
		updatedRule = recurringRuleToDTO(stopped, members.Names, asOf)
		updatedRule.InstanceCount = counts[stopped.ID]
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "recurring",
			EntityID:    stopped.ID,
			Action:      "recurring_stopped",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s stopped %s repeat for %s", caller.Name, updatedRule.Frequency, expenseDisplayTitle(stopped.Payee, stopped.Description)),
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeRule, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(updatedRule, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("stop recurring rule failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to stop recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	out := &recurringRuleWrappedOutput{}
	out.Body.Rule = updatedRule
	return out, nil
}
