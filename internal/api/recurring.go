package api

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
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
	Frequency     string                  `json:"frequency" enum:"weekly,monthly,yearly,custom"`
	IntervalCount int                     `json:"interval_count" minimum:"1" maximum:"365"`
	IntervalUnit  string                  `json:"interval_unit" enum:"days,weeks,months,years"`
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
		Payee         *string            `json:"payee,omitempty" maxLength:"120" doc:"Optional updated payee name"`
		Description   *string            `json:"description,omitempty" maxLength:"200" doc:"Optional updated description"`
		Icon          *string            `json:"icon,omitempty" maxLength:"32" doc:"Optional updated emoji icon"`
		Category      *string            `json:"category,omitempty" maxLength:"40" doc:"Optional updated exclusive category"`
		Tags          []string           `json:"tags,omitempty" maxItems:"20" doc:"Optional replacement tags list"`
		AmountMinor   *int64             `json:"amount_minor,omitempty" minimum:"1" doc:"Optional updated expected amount in cents"`
		Currency      *string            `json:"currency,omitempty" maxLength:"8" doc:"Optional updated ISO currency code"`
		PaidByUserID  *string            `json:"paid_by_user_id,omitempty" maxLength:"128" doc:"Optional updated usual payer user ID"`
		SplitMode     *string            `json:"split_mode,omitempty" enum:"default,equal,exact,percent,shares,personal" doc:"Optional updated split mode"`
		Participants  []string           `json:"participants,omitempty" maxItems:"50" doc:"Participant IDs for equal splits"`
		ExactMinor    map[string]int64   `json:"exact_minor,omitempty" doc:"Exact cent amounts per user ID"`
		Percents      map[string]float64 `json:"percents,omitempty" doc:"Percentages per user ID (summing to 100)"`
		Shares        map[string]float64 `json:"shares,omitempty" doc:"Positive share weights per user ID"`
		Frequency     *string            `json:"frequency,omitempty" maxLength:"32" doc:"Optional updated recurrence cadence (weekly, monthly, yearly, or custom)"`
		IntervalCount *int               `json:"interval_count,omitempty" minimum:"1" maximum:"365" doc:"Optional updated repeat interval count (required when switching to custom)"`
		IntervalUnit  *string            `json:"interval_unit,omitempty" enum:"days,weeks,months,years" doc:"Optional updated repeat interval unit (required when switching to custom)"`
		DayOfMonth    *int               `json:"day_of_month,omitempty" minimum:"1" maximum:"31" doc:"Optional updated anchor day of month (1..31)"`
		NextRunDate   *string            `json:"next_run_date,omitempty" maxLength:"10" doc:"Optional updated next due ISO date (YYYY-MM-DD)"`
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
		Payee         string             `json:"payee,omitempty" maxLength:"120" doc:"Optional payee name (payee or description is required)"`
		Description   string             `json:"description,omitempty" maxLength:"200" doc:"Optional recurring bill description (payee or description is required)"`
		Icon          string             `json:"icon,omitempty" maxLength:"32" doc:"Optional emoji icon"`
		Category      string             `json:"category,omitempty" maxLength:"40" doc:"Optional exclusive category (auto-suggested if omitted)"`
		Tags          []string           `json:"tags,omitempty" maxItems:"20" doc:"Optional freeform tags"`
		AmountMinor   int64              `json:"amount_minor" minimum:"1" doc:"Expected bill amount in cents"`
		Currency      *string            `json:"currency,omitempty" maxLength:"8" doc:"ISO currency code (defaults to USD)"`
		PaidByUserID  string             `json:"paid_by_user_id" minLength:"1" maxLength:"128" doc:"User ID of the usual payer"`
		SplitMode     string             `json:"split_mode,omitempty" enum:"default,equal,exact,percent,shares,personal" doc:"Split mode (defaults to group default)"`
		Participants  []string           `json:"participants,omitempty" maxItems:"50" doc:"Participant IDs for equal splits"`
		ExactMinor    map[string]int64   `json:"exact_minor,omitempty" doc:"Exact cent amounts per user ID"`
		Percents      map[string]float64 `json:"percents,omitempty" doc:"Percentages per user ID (summing to 100)"`
		Shares        map[string]float64 `json:"shares,omitempty" doc:"Positive share weights per user ID"`
		Frequency     string             `json:"frequency,omitempty" maxLength:"32" doc:"Recurrence cadence preset (weekly, monthly, yearly; defaults to monthly) or custom with interval_count and interval_unit. Legacy aliases biweekly, quarterly, and semiannual normalize to custom intervals."`
		IntervalCount int                `json:"interval_count,omitempty" minimum:"0" maximum:"365" doc:"Repeat interval count when frequency is custom (days: 1..365, weeks: 1..52, months: 1..60, years: 1..10)"`
		IntervalUnit  string             `json:"interval_unit,omitempty" enum:"days,weeks,months,years" doc:"Repeat interval unit when frequency is custom"`
		DayOfMonth    int                `json:"day_of_month,omitempty" minimum:"0" maximum:"31" doc:"Original anchor day of month (1..31) for months/years-anchored rules; defaults to day of next_run_date"`
		NextRunDate   string             `json:"next_run_date" maxLength:"10" doc:"Next due ISO date (YYYY-MM-DD)"`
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

type resumeRecurringInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	RuleID  string `path:"ruleId" doc:"Recurring rule identifier"`
	Body    struct {
		NextRunDate string `json:"next_run_date,omitempty" maxLength:"10" doc:"Optional next due ISO date (YYYY-MM-DD); defaults to next upcoming occurrence on or after today"`
		DayOfMonth  int    `json:"day_of_month,omitempty" minimum:"0" maximum:"31" doc:"Optional anchor day of month (1..31) for months/years-anchored rules"`
		AmountMinor *int64 `json:"amount_minor,omitempty" minimum:"1" doc:"Optional updated expected amount in minor units"`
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
		Description:   "Creates a recurring bill schedule (weekly, monthly, yearly, or custom interval) that surfaces as a suggested bill on each due date.",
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

	huma.Register(humaAPI, huma.Operation{
		OperationID: "resume-recurring-rule",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/recurring/{ruleId}/resume",
		Summary:     "Resume stopped recurring bill",
		Description: "Reactivates a stopped recurring rule while preserving linked expense history, advancing next_run_date to the next upcoming occurrence unless explicitly overridden.",
		Tags:        []string{"Recurring"},
	}, s.handleResumeRecurring)

	// Authenticated group-scoped export endpoints (CSV & JSON lossless backup).
	r.Get("/api/groups/{groupId}/export", s.handleExportGroup)
	// Scoped spending report export matching the active Spending tab range and filters.
	r.Get("/api/groups/{groupId}/spending/export", s.handleExportSpending)
}
