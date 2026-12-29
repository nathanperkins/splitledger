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
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
)

// RefundItemInputDTO identifies an expense line item and returned quantity for an items-mode refund.
type RefundItemInputDTO struct {
	ExpenseItemID string `json:"expense_item_id" minLength:"1" maxLength:"128"`
	Quantity      int    `json:"quantity" minimum:"1"`
}

// RefundItemDTO describes a refunded line item along with its allocated refund amount.
type RefundItemDTO struct {
	ExpenseItemID string `json:"expense_item_id"`
	Name          string `json:"name,omitempty"`
	Quantity      int    `json:"quantity"`
	AmountMinor   int64  `json:"amount_minor"`
}

// RefundDTO describes a linked merchant refund record returned by the API.
type RefundDTO struct {
	ID                 string           `json:"id"`
	GroupID            string           `json:"group_id"`
	ExpenseID          string           `json:"expense_id"`
	ExpenseDescription string           `json:"expense_description"`
	Description        string           `json:"description"`
	RefundDate         string           `json:"refund_date"`
	AmountMinor        int64            `json:"amount_minor"`
	Currency           string           `json:"currency"`
	ReceivedByUserID   string           `json:"received_by_user_id"`
	ReceivedByName     string           `json:"received_by_name"`
	Mode               string           `json:"mode" enum:"full,items,proportional,custom"`
	RefundedItems      []RefundItemDTO  `json:"refunded_items"`
	CreditedByUser     map[string]int64 `json:"credited_by_user"`
	Status             string           `json:"status" enum:"pending,confirmed"`
	Note               string           `json:"note"`
	CallerInvolved     bool             `json:"caller_involved"`
	UserNetMinor       int64            `json:"user_net_minor"`
	IsBackdated        bool             `json:"is_backdated"`
	IsSettled          bool             `json:"is_settled"`
	DeletedAt          string           `json:"deleted_at,omitempty"`
	CreatedBy          string           `json:"created_by"`
	CreatedAt          string           `json:"created_at"`
	UpdatedAt          string           `json:"updated_at"`
}

// RefundableItemDTO reports remaining refundable quantities for an itemized expense line.
type RefundableItemDTO struct {
	ExpenseItemID     string   `json:"expense_item_id"`
	Name              string   `json:"name"`
	AmountMinor       int64    `json:"amount_minor"`
	Quantity          int      `json:"quantity"`
	RefundedQuantity  int      `json:"refunded_quantity"`
	RemainingQuantity int      `json:"remaining_quantity"`
	AssignedUserIDs   []string `json:"assigned_user_ids"`
}

// SettledRefundDTO describes an immutable confirmed refund snapshot beneath a user checkpoint.
type SettledRefundDTO struct {
	SnapshotID       string           `json:"snapshot_id"`
	RefundID         string           `json:"refund_id"`
	ExpenseID        string           `json:"expense_id"`
	CheckpointID     string           `json:"checkpoint_id"`
	CheckpointSeq    int              `json:"checkpoint_seq"`
	CheckpointLabel  string           `json:"checkpoint_label"`
	SettledDate      string           `json:"settled_date"`
	Description      string           `json:"description"`
	RefundDate       string           `json:"refund_date"`
	AmountMinor      int64            `json:"amount_minor"`
	ReceivedByUserID string           `json:"received_by_user_id"`
	ReceivedByName   string           `json:"received_by_name"`
	CreditedMinor    int64            `json:"credited_minor"`
	CallerInvolved   bool             `json:"caller_involved"`
	UserNetMinor     int64            `json:"user_net_minor"`
	CreditedByUser   map[string]int64 `json:"credited_by_user"`
	CreatedAt        string           `json:"created_at"`
}

// CategorySpendingDTO aggregates spend and linked refund rollups for a single exclusive category.
type CategorySpendingDTO struct {
	Category              string `json:"category"`
	GrossSpendMinor       int64  `json:"gross_spend_minor"`
	ConfirmedRefundsMinor int64  `json:"confirmed_refunds_minor"`
	NetSpendMinor         int64  `json:"net_spend_minor"`
	PendingRefundsMinor   int64  `json:"pending_refunds_minor"`
	PriorNetMinor         *int64 `json:"prior_net_minor,omitempty" doc:"Net spend for this category in the immediately preceding bounded period"`
	DeltaMinor            *int64 `json:"delta_minor,omitempty" doc:"Net spend change relative to the immediately preceding bounded period"`
}

// SpendingCategoryMoverDTO reports a category whose net spend shifted relative to the immediately preceding bounded period.
type SpendingCategoryMoverDTO struct {
	Category        string   `json:"category"`
	CurrentNetMinor int64    `json:"current_net_minor"`
	PriorNetMinor   int64    `json:"prior_net_minor"`
	DeltaMinor      int64    `json:"delta_minor"`
	DeltaPct        *float64 `json:"delta_pct,omitempty" doc:"Percentage change vs prior period rounded to 1 decimal place (omitted when prior_net_minor <= 0)"`
}

// SpendingPaceDTO projects current-month end-of-month net spend from elapsed UTC days against a rolling monthly average.
// When current-month net spend <= 0, daily_avg_minor and projected_net_minor are clamped to 0 rather than extrapolating negative credits.
// rolling_avg_months counts consecutive immediately preceding closed months (up to 6) back to the earliest active month
// in the active scope/involvement, or 0 when no prior closed months have recorded activity.
type SpendingPaceDTO struct {
	DaysElapsed       int   `json:"days_elapsed"`
	DaysInMonth       int   `json:"days_in_month"`
	DailyAvgMinor     int64 `json:"daily_avg_minor"`
	ProjectedNetMinor int64 `json:"projected_net_minor"`
	RollingAvgMinor   int64 `json:"rolling_avg_minor"`
	RollingAvgMonths  int   `json:"rolling_avg_months"`
	DeltaVsAvgMinor   int64 `json:"delta_vs_avg_minor"`
}

// SpendingInsightsDTO provides zero-LLM period insights including biggest category movers and current-month pace.
type SpendingInsightsDTO struct {
	PriorPeriodLabel string                     `json:"prior_period_label,omitempty"`
	CategoryMovers   []SpendingCategoryMoverDTO `json:"category_movers,omitempty"`
	Pace             *SpendingPaceDTO           `json:"pace,omitempty"`
}

// TagSpendingDTO aggregates monthly spend and linked refund rollups for a single tag.
type TagSpendingDTO struct {
	Tag                   string `json:"tag"`
	Untagged              bool   `json:"untagged,omitempty" doc:"True for the aggregate bucket of expenses and refunds with no tags"`
	GrossSpendMinor       int64  `json:"gross_spend_minor"`
	ConfirmedRefundsMinor int64  `json:"confirmed_refunds_minor"`
	NetSpendMinor         int64  `json:"net_spend_minor"`
	PendingRefundsMinor   int64  `json:"pending_refunds_minor"`
}

// SpendingItemDTO describes an expense or linked refund contributing to a monthly spending summary.
type SpendingItemDTO struct {
	Kind                  string                    `json:"kind" enum:"expense,refund"`
	ID                    string                    `json:"id"`
	ExpenseID             string                    `json:"expense_id"`
	Date                  string                    `json:"date"`
	Payee                 string                    `json:"payee,omitempty"`
	MerchantKey           string                    `json:"merchant_key,omitempty" doc:"Normalized merchant grouping key matching top_merchants"`
	Description           string                    `json:"description"`
	ParentDescription     string                    `json:"parent_description,omitempty"`
	ParentDate            string                    `json:"parent_date,omitempty"`
	ParentDeleted         bool                      `json:"parent_deleted,omitempty"`
	Icon                  string                    `json:"icon,omitempty"`
	Category              string                    `json:"category"`
	CategoryBreakdown     []ExpenseCategorySliceDTO `json:"category_breakdown,omitempty" doc:"Exact per-category allocation when an expense or refund spans multiple categories"`
	FilteredCategoryMinor int64                     `json:"filtered_category_minor,omitempty" doc:"Exact minor-unit slice matching active_category when this item spans multiple categories"`
	Tags                  []string                  `json:"tags"`
	AmountMinor           int64                     `json:"amount_minor"`
	TotalAmountMinor      *int64                    `json:"total_amount_minor,omitempty" doc:"Full group expense or refund amount when scope=my_share and it differs from amount_minor"`
	Currency              string                    `json:"currency"`
	OriginalAmountMinor   *int64                    `json:"original_amount_minor,omitempty"`
	OriginalCurrency      string                    `json:"original_currency,omitempty"`
	FXRate                string                    `json:"fx_rate,omitempty"`
	PaidByUserID          string                    `json:"paid_by_user_id"`
	PaidByName            string                    `json:"paid_by_name"`
	RefundStatus          string                    `json:"refund_status,omitempty" enum:"pending,confirmed"`
	ConfirmedRefundsMinor int64                     `json:"confirmed_refunds_minor,omitempty"`
	PendingRefundsMinor   int64                     `json:"pending_refunds_minor,omitempty"`
	CreatedAt             string                    `json:"created_at"`
}

// SpendingTrendBucketDTO summarizes a single chronological bar (month or year) inside a spending period view.
type SpendingTrendBucketDTO struct {
	Key                   string           `json:"key" doc:"Bucket key: YYYY-MM for monthly buckets or YYYY for yearly buckets"`
	Label                 string           `json:"label" doc:"Short display label (e.g. Oct, Nov, Dec, Jan, or 2026)"`
	FullLabel             string           `json:"full_label" doc:"Accessible full label (e.g. December 2026 or 2026)"`
	Granularity           string           `json:"granularity" enum:"month,year"`
	GrossSpendMinor       int64            `json:"gross_spend_minor"`
	ConfirmedRefundsMinor int64            `json:"confirmed_refunds_minor"`
	NetSpendMinor         int64            `json:"net_spend_minor"`
	PendingRefundsMinor   int64            `json:"pending_refunds_minor"`
	ByCategoryNet         map[string]int64 `json:"by_category_net,omitempty" doc:"Exact per-category net spend (after confirmed refunds) in this bucket; zero entries omitted so values sum to net_spend_minor"`
	IsActive              bool             `json:"is_active,omitempty" doc:"True when this bucket corresponds to the currently selected period"`
}

// SpendingDailyPointDTO summarizes net spending and active item count for a single calendar date.
type SpendingDailyPointDTO struct {
	Date          string `json:"date" doc:"Calendar date formatted as YYYY-MM-DD"`
	NetSpendMinor int64  `json:"net_spend_minor" doc:"Net spend on this date (expenses minus confirmed refunds)"`
	ItemCount     int    `json:"item_count" doc:"Count of non-deleted expenses and confirmed refunds on this date in scope and filters"`
}

// SpendingWrappedExpenseDTO highlights the largest single expense in a period or tag summary.
type SpendingWrappedExpenseDTO struct {
	ExpenseID   string `json:"expense_id"`
	Date        string `json:"date"`
	Payee       string `json:"payee,omitempty"`
	Description string `json:"description"`
	Category    string `json:"category"`
	AmountMinor int64  `json:"amount_minor" doc:"Scoped expense amount (owed_minor in my_share, full amount in group, or matched category slice when filtered by category)"`
}

// SpendingWrappedMerchantDTO highlights the most visited merchant in a period or tag summary.
type SpendingWrappedMerchantDTO struct {
	MerchantKey   string `json:"merchant_key"`
	DisplayName   string `json:"display_name"`
	VisitCount    int    `json:"visit_count"`
	NetSpendMinor int64  `json:"net_spend_minor"`
}

// SpendingWrappedMonthDTO highlights the highest net-spend calendar month inside a multi-month period or tag.
type SpendingWrappedMonthDTO struct {
	Month         string `json:"month" doc:"Calendar month formatted as YYYY-MM"`
	Label         string `json:"label" doc:"Human-readable month label (e.g. December 2026)"`
	NetSpendMinor int64  `json:"net_spend_minor"`
}

// SpendingWrappedDTO summarizes notable highlights for quarter, year, all_time, or selected tag summaries.
// ByMember is populated on period summaries (quarter, year, all_time) using the shared member-share helpers,
// and omitted on SpendingTagsResponseDTO because tags responses already return top-level by_member.
type SpendingWrappedDTO struct {
	BiggestExpense             *SpendingWrappedExpenseDTO  `json:"biggest_expense,omitempty"`
	MostVisitedMerchant        *SpendingWrappedMerchantDTO `json:"most_visited_merchant,omitempty"`
	HighestSpendMonth          *SpendingWrappedMonthDTO    `json:"highest_spend_month,omitempty"`
	TotalRefundsRecoveredMinor int64                       `json:"total_refunds_recovered_minor"`
	ExpenseCount               int                         `json:"expense_count"`
	RefundCount                int                         `json:"refund_count" doc:"Count of confirmed refunds in scope and filters"`
	ByMember                   []SpendingMemberShareDTO    `json:"by_member,omitempty"`
}

// SpendingSummaryDTO summarizes gross spend, confirmed/pending refunds, net spend, category/tag rollups, data slices, insights, visuals, and adaptive trends.
type SpendingSummaryDTO struct {
	GroupID               string                     `json:"group_id"`
	Month                 string                     `json:"month"`
	Period                string                     `json:"period,omitempty" doc:"Active period granularity: month, quarter, year, or all_time"`
	PeriodLabel           string                     `json:"period_label,omitempty" doc:"Human-readable label for the active period (e.g. December 2026, Q4 2026, 2026, All Time)"`
	FromDate              string                     `json:"from_date,omitempty" doc:"Inclusive ISO start date (YYYY-MM-DD), if bounded"`
	ToDate                string                     `json:"to_date,omitempty" doc:"Inclusive ISO end date (YYYY-MM-DD), if bounded"`
	Scope                 string                     `json:"scope,omitempty" doc:"Active scope: group or my_share"`
	ActiveCategory        string                     `json:"active_category,omitempty"`
	ActiveTag             string                     `json:"active_tag,omitempty"`
	ActiveUntagged        bool                       `json:"active_untagged,omitempty"`
	InvolvedOnly          bool                       `json:"involved_only,omitempty"`
	AvailableCategories   []string                   `json:"available_categories"`
	AvailableTags         []string                   `json:"available_tags"`
	HasUntagged           bool                       `json:"has_untagged,omitempty" doc:"True when any expense or refund in the period and scope has no tags"`
	GrossSpendMinor       int64                      `json:"gross_spend_minor"`
	ConfirmedRefundsMinor int64                      `json:"confirmed_refunds_minor"`
	NetSpendMinor         int64                      `json:"net_spend_minor"`
	PendingRefundsMinor   int64                      `json:"pending_refunds_minor"`
	SharedVsPersonal      *SpendingSharedPersonalDTO `json:"shared_vs_personal,omitempty" doc:"Exact split between shared and personal (split_mode=personal) spend"`
	FixedVsVariable       *SpendingFixedVariableDTO  `json:"fixed_vs_variable,omitempty" doc:"Exact split between recurring-rule-linked (fixed) and variable spend"`
	TopMerchants          []SpendingMerchantDTO      `json:"top_merchants,omitempty" doc:"Top merchants ranked by net spend descending (capped at 8)"`
	Insights              *SpendingInsightsDTO       `json:"insights,omitempty" doc:"Zero-LLM insights including biggest category movers and current-month pace"`
	DailyNet              []SpendingDailyPointDTO    `json:"daily_net,omitempty" doc:"Active daily net spend points sorted ascending by date when period=month (omitted outside month and multi-month sets). Dates where expenses and confirmed refunds net to 0 stay present with item_count > 0."`
	Wrapped               *SpendingWrappedDTO        `json:"wrapped,omitempty" doc:"Notable highlights for quarter, year, or all_time periods (omitted for month, multi-month sets, or when empty)"`
	ByCategory            []CategorySpendingDTO      `json:"by_category"`
	ByTag                 []TagSpendingDTO           `json:"by_tag"`
	Trends                []SpendingTrendBucketDTO   `json:"trends,omitempty" doc:"Chronological trend buckets matching the active period, scope, and filters"`
	Items                 []SpendingItemDTO          `json:"items,omitempty"`
}

// SpendingTrendPointDTO summarizes a single calendar month inside a multi-month spending trend window.
type SpendingTrendPointDTO struct {
	Month                 string `json:"month"`
	GrossSpendMinor       int64  `json:"gross_spend_minor"`
	ConfirmedRefundsMinor int64  `json:"confirmed_refunds_minor"`
	NetSpendMinor         int64  `json:"net_spend_minor"`
	PendingRefundsMinor   int64  `json:"pending_refunds_minor"`
}

// SpendingTrendsDTO summarizes a chronological multi-month net spending trend window ending at Month.
type SpendingTrendsDTO struct {
	GroupID              string                  `json:"group_id"`
	Month                string                  `json:"month"`
	Months               int                     `json:"months"`
	ActiveCategory       string                  `json:"active_category,omitempty"`
	ActiveTag            string                  `json:"active_tag,omitempty"`
	ActiveUntagged       bool                    `json:"active_untagged,omitempty"`
	InvolvedOnly         bool                    `json:"involved_only,omitempty"`
	Points               []SpendingTrendPointDTO `json:"points"`
	AverageNetSpendMinor int64                   `json:"average_net_spend_minor"`
	DeltaVsPriorMinor    *int64                  `json:"delta_vs_prior_minor,omitempty"`
	DeltaVsPriorPct      *float64                `json:"delta_vs_prior_pct,omitempty"`
}

const maxSpendingTrendMonths = 12

type refundAuditState struct {
	RefundID         string           `json:"refund_id"`
	ExpenseID        string           `json:"expense_id"`
	Description      string           `json:"description"`
	RefundDate       string           `json:"refund_date"`
	AmountMinor      int64            `json:"amount_minor"`
	ReceivedByUserID string           `json:"received_by_user_id"`
	Mode             string           `json:"mode"`
	Status           string           `json:"status"`
	CreditedByUser   map[string]int64 `json:"credited_by_user"`
	Deleted          bool             `json:"deleted,omitempty"`
}

type createRefundInput struct {
	GroupID   string `path:"groupId" doc:"Group identifier"`
	ExpenseID string `path:"expenseId" doc:"Parent expense identifier"`
	Body      struct {
		Description      string               `json:"description,omitempty" maxLength:"200" doc:"Optional refund description"`
		RefundDate       string               `json:"refund_date" maxLength:"10" doc:"ISO refund date (YYYY-MM-DD)"`
		Mode             string               `json:"mode" enum:"full,items,proportional,custom" doc:"Refund split mode"`
		Status           string               `json:"status,omitempty" enum:"pending,confirmed" doc:"Refund status (defaults to confirmed)"`
		ReceivedByUserID string               `json:"received_by_user_id,omitempty" maxLength:"128" doc:"Member receiving the refund (defaults to parent payer)"`
		AmountMinor      *int64               `json:"amount_minor,omitempty" minimum:"0" doc:"Refund amount in cents (optional for full and items modes)"`
		Currency         *string              `json:"currency,omitempty" maxLength:"8" doc:"ISO currency code (defaults to USD; only USD supported)"`
		Items            []RefundItemInputDTO `json:"items,omitempty" maxItems:"200" doc:"Selected expense line items for items mode"`
		CustomCredits    map[string]int64     `json:"custom_credits,omitempty" doc:"Explicit per-member credit cents for custom mode"`
		Note             string               `json:"note,omitempty" maxLength:"500" doc:"Optional note"`
	}
}

type refundPathInput struct {
	GroupID  string `path:"groupId" doc:"Group identifier"`
	RefundID string `path:"refundId" doc:"Refund identifier"`
}

type patchRefundInput struct {
	GroupID  string `path:"groupId" doc:"Group identifier"`
	RefundID string `path:"refundId" doc:"Refund identifier"`
	Body     struct {
		Status      *string `json:"status,omitempty" enum:"pending,confirmed" doc:"Updated refund status"`
		Description *string `json:"description,omitempty" maxLength:"200" doc:"Updated refund description"`
		RefundDate  *string `json:"refund_date,omitempty" maxLength:"10" doc:"Updated ISO refund date (YYYY-MM-DD)"`
		Note        *string `json:"note,omitempty" maxLength:"500" doc:"Updated note"`
	}
}

type refundOutput struct {
	Body RefundDTO
}

type spendingInput struct {
	GroupID      string `path:"groupId" doc:"Group identifier"`
	Period       string `query:"period" maxLength:"16" doc:"Period granularity: month (default), quarter, year, or all_time"`
	Month        string `query:"month" maxLength:"7" doc:"Month formatted as YYYY-MM (used when period=month; defaults to current UTC month)"`
	Quarter      string `query:"quarter" maxLength:"7" doc:"Quarter formatted as YYYY-Q1 through YYYY-Q4 (used when period=quarter; defaults to current UTC quarter)"`
	Year         string `query:"year" maxLength:"4" doc:"Year formatted as YYYY (used when period=year; defaults to current UTC year)"`
	Scope        string `query:"scope" maxLength:"16" doc:"Spending scope: group (default, all group expenses) or my_share (caller owed share minus caller refund credits)"`
	TrendMonths  int    `query:"trend_months" default:"3" doc:"Trailing months to include in trends when period=month (1-12, default 3)"`
	Category     string `query:"category" maxLength:"40" doc:"Optional exact category filter (case-insensitive)"`
	Tag          string `query:"tag" maxLength:"64" doc:"Optional exact tag filter (mutually exclusive with untagged=true)"`
	Untagged     bool   `query:"untagged" doc:"When true, include only expenses (and their linked refunds) with no tags; mutually exclusive with tag"`
	InvolvedOnly bool   `query:"involved_only" doc:"When true (in group scope), include only expenses (and their linked refunds) where the caller is the payer or a split participant"`
	IncludeItems bool   `query:"include_items" doc:"When true, include matching expenses and linked refunds contributing to the summary"`
}

type spendingOutput struct {
	Body SpendingSummaryDTO
}

type spendingTrendsInput struct {
	GroupID      string `path:"groupId" doc:"Group identifier"`
	Month        string `query:"month" maxLength:"7" doc:"Ending month formatted as YYYY-MM"`
	Months       int    `query:"months" default:"3" minimum:"1" maximum:"12" doc:"Number of consecutive calendar months ending at month (1-12, default 3)"`
	Category     string `query:"category" maxLength:"40" doc:"Optional exact category filter (case-insensitive)"`
	Tag          string `query:"tag" maxLength:"64" doc:"Optional exact tag filter (mutually exclusive with untagged=true)"`
	Untagged     bool   `query:"untagged" doc:"When true, include only expenses (and their linked refunds) with no tags; mutually exclusive with tag"`
	InvolvedOnly bool   `query:"involved_only" doc:"When true, include only expenses (and their linked refunds) where the caller is the payer or a split participant"`
}

type spendingTrendsOutput struct {
	Body SpendingTrendsDTO
}

type spendingTagsInput struct {
	GroupID      string `path:"groupId" doc:"Group identifier"`
	Tag          string `query:"tag" maxLength:"64" doc:"Optional exact tag to summarize across all time (mutually exclusive with untagged=true)"`
	Untagged     bool   `query:"untagged" doc:"When true, summarize all-time untagged expenses and linked refunds; mutually exclusive with tag"`
	Scope        string `query:"scope" maxLength:"16" doc:"Spending scope: group (default, all group expenses) or my_share (caller owed share minus caller refund credits)"`
	IncludeItems bool   `query:"include_items" default:"true" doc:"When true (default), include matching expenses and linked refunds when a tag or untagged is selected"`
}

type spendingTagsOutput struct {
	Body SpendingTagsResponseDTO
}

func (s *server) registerRefundRoutes(humaAPI huma.API) {
	huma.Register(humaAPI, huma.Operation{
		OperationID:   "create-refund",
		Method:        http.MethodPost,
		Path:          "/api/groups/{groupId}/expenses/{expenseId}/refunds",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create linked refund",
		Description:   "Creates a linked refund (full, items, proportional, or custom) against an existing expense in the group.",
		Tags:          []string{"Refunds"},
	}, s.handleCreateRefund)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "update-refund",
		Method:      http.MethodPatch,
		Path:        "/api/groups/{groupId}/refunds/{refundId}",
		Summary:     "Update or confirm refund",
		Description: "Updates metadata or transitions an unsnapshotted refund between pending and confirmed.",
		Tags:        []string{"Refunds"},
	}, s.handleUpdateRefund)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "delete-refund",
		Method:      http.MethodDelete,
		Path:        "/api/groups/{groupId}/refunds/{refundId}",
		Summary:     "Soft-delete refund",
		Description: "Soft-deletes an unsnapshotted refund so it no longer counts toward balances or remaining refundable quantities.",
		Tags:        []string{"Refunds"},
	}, s.handleDeleteRefund)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "restore-refund",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/refunds/{refundId}/restore",
		Summary:     "Restore refund",
		Description: "Restores a soft-deleted unsnapshotted refund if remaining refundable item quantities and cumulative refundable dollar balance allow it.",
		Tags:        []string{"Refunds"},
	}, s.handleRestoreRefund)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-group-spending",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/spending",
		Summary:     "Get net spending summary",
		Description: "Returns gross spend, confirmed refunds, net spend, pending returns, category/tag rollups (with prior-period category deltas for bounded periods), zero-LLM insights (biggest category movers and current-month pace), daily net activity for month periods, wrapped highlights for quarter/year/all_time periods, and adaptive trend buckets with per-category net breakdowns for period=month (default, YYYY-MM), quarter (YYYY-Q1..YYYY-Q4), year (YYYY), or all_time. Supports scope=group (default) or scope=my_share (caller owed share minus caller refund credits), category, tag/untagged, involved_only, trend_months (1-12 for month period), and include_items=true.",
		Tags:        []string{"Refunds"},
	}, s.handleGetSpending)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-group-spending-trends",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/spending/trends",
		Summary:     "Get multi-month net spending trends",
		Description: "Returns chronological monthly spending totals (oldest to newest) across a 1 to 12 month window ending at month (default 3), along with the window average and delta versus the prior month. Respects category, tag, untagged, and involved_only filters.",
		Tags:        []string{"Refunds"},
	}, s.handleGetSpendingTrends)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-group-spending-tags",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/spending/tags",
		Summary:     "Get all-time tag spending directory and breakdown",
		Description: "Returns all-time spending totals, counts, and date spans for every tag (and untagged bucket) in the group. When tag or untagged=true is supplied, also returns headline totals, shared vs. personal split, per-member share, category breakdown, and matching expenses/refunds.",
		Tags:        []string{"Refunds"},
	}, s.handleGetSpendingTags)

	s.registerConvertRefundRoutes(humaAPI)
}

func validateMonth(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != 7 {
		return "", fmt.Errorf("invalid month %q: expected YYYY-MM", raw)
	}
	t, err := time.Parse("2006-01", trimmed)
	if err != nil || trimmed != t.Format("2006-01") {
		return "", fmt.Errorf("invalid month %q: expected YYYY-MM", raw)
	}
	return trimmed, nil
}

func parseRefundItemsJSON(raw string) []ledger.RefundItemSelection {
	if strings.TrimSpace(raw) == "" {
		return []ledger.RefundItemSelection{}
	}
	var out []ledger.RefundItemSelection
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []ledger.RefundItemSelection{}
	}
	if strings.Contains(raw, "amount_cents") {
		// Legacy read fallback for refunded_items_json blobs written before migration 014.
		var legacy []struct {
			AmountCents int64 `json:"amount_cents"`
		}
		if err := json.Unmarshal([]byte(raw), &legacy); err == nil && len(legacy) == len(out) {
			for i := range out {
				if out[i].AmountMinor == 0 && legacy[i].AmountCents != 0 {
					out[i].AmountMinor = legacy[i].AmountCents
				}
			}
		}
	}
	return out
}

func refundModelToDomain(r sqlc.Refund) ledger.Refund {
	return ledger.Refund{
		ID:               r.ID,
		ExpenseID:        r.ExpenseID,
		Description:      r.Description,
		RefundDate:       r.RefundDate,
		AmountMinor:      r.AmountMinor,
		Currency:         r.Currency,
		ReceivedByUserID: r.ReceivedByUserID,
		Mode:             ledger.RefundMode(r.Mode),
		Status:           ledger.RefundStatus(r.Status),
		RefundedItems:    parseRefundItemsJSON(r.RefundedItemsJson),
		CreditedByUser:   parseSplitsJSON(r.SplitsJson),
		Deleted:          r.DeletedAt.Valid,
	}
}

func refundToDTO(
	r sqlc.Refund,
	expenseDesc string,
	itemNames map[string]string,
	memberNames map[string]string,
	callerID string,
	latestCP *UserCheckpointDTO,
	isSettled bool,
) RefundDTO {
	dom := refundModelToDomain(r)
	refundedDTOs := make([]RefundItemDTO, 0, len(dom.RefundedItems))
	for _, it := range dom.RefundedItems {
		refundedDTOs = append(refundedDTOs, RefundItemDTO{
			ExpenseItemID: it.ExpenseItemID,
			Name:          itemNames[it.ExpenseItemID],
			Quantity:      it.Quantity,
			AmountMinor:   it.AmountMinor,
		})
	}
	var deletedAt string
	if r.DeletedAt.Valid {
		deletedAt = r.DeletedAt.String
	}
	callerInvolved := dom.ReceivedByUserID == callerID || dom.CreditedByUser[callerID] != 0
	var userNet int64
	if callerInvolved {
		userNet = ledger.RefundUserNet(dom, callerID)
	}
	isBackdated := latestCP != nil &&
		r.RefundDate != "" &&
		latestCP.SettledDate != "" &&
		r.RefundDate < latestCP.SettledDate
	return RefundDTO{
		ID:                 r.ID,
		GroupID:            r.GroupID,
		ExpenseID:          r.ExpenseID,
		ExpenseDescription: expenseDesc,
		Description:        r.Description,
		RefundDate:         r.RefundDate,
		AmountMinor:        r.AmountMinor,
		Currency:           r.Currency,
		ReceivedByUserID:   r.ReceivedByUserID,
		ReceivedByName:     memberNames[r.ReceivedByUserID],
		Mode:               r.Mode,
		RefundedItems:      refundedDTOs,
		CreditedByUser:     dom.CreditedByUser,
		Status:             r.Status,
		Note:               r.Note,
		CallerInvolved:     callerInvolved,
		UserNetMinor:       userNet,
		IsBackdated:        isBackdated,
		IsSettled:          isSettled,
		DeletedAt:          deletedAt,
		CreatedBy:          r.CreatedBy,
		CreatedAt:          r.CreatedAt,
		UpdatedAt:          r.UpdatedAt,
	}
}

func computePriorRefundedQuantities(refunds []sqlc.Refund, excludeRefundID string, parentItems []sqlc.ExpenseItem) map[string]int {
	qty := make(map[string]int)
	hasFull := false
	for _, r := range refunds {
		if r.DeletedAt.Valid || (excludeRefundID != "" && r.ID == excludeRefundID) {
			continue
		}
		if r.Mode == string(ledger.RefundFull) {
			hasFull = true
			continue
		}
		for _, sel := range parseRefundItemsJSON(r.RefundedItemsJson) {
			qty[sel.ExpenseItemID] += sel.Quantity
		}
	}
	if hasFull {
		for _, it := range parentItems {
			qty[it.ID] = int(it.Quantity)
		}
	}
	return qty
}

func computeActiveRefundedBig(refunds []sqlc.Refund, excludeRefundID string) *big.Int {
	total := new(big.Int)
	for _, r := range refunds {
		if r.DeletedAt.Valid || (excludeRefundID != "" && r.ID == excludeRefundID) {
			continue
		}
		total.Add(total, big.NewInt(r.AmountMinor))
	}
	return total
}

func computeRemainingRefundableMinor(parentAmountMinor int64, refunds []sqlc.Refund, excludeRefundID string) int64 {
	parentBig := big.NewInt(parentAmountMinor)
	refundedBig := computeActiveRefundedBig(refunds, excludeRefundID)
	if refundedBig.Cmp(parentBig) >= 0 {
		return 0
	}
	return new(big.Int).Sub(parentBig, refundedBig).Int64()
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var count int
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

func buildRefundAuditState(r sqlc.Refund, credited map[string]int64) refundAuditState {
	return refundAuditState{
		RefundID:         r.ID,
		ExpenseID:        r.ExpenseID,
		Description:      r.Description,
		RefundDate:       r.RefundDate,
		AmountMinor:      r.AmountMinor,
		ReceivedByUserID: r.ReceivedByUserID,
		Mode:             r.Mode,
		Status:           r.Status,
		CreditedByUser:   credited,
		Deleted:          r.DeletedAt.Valid,
	}
}

func (s *server) loadLatestCheckpointDTO(ctx context.Context, q *sqlc.Queries, groupID, userID string) (*UserCheckpointDTO, error) {
	cp, err := q.GetLatestUserCheckpoint(ctx, sqlc.GetLatestUserCheckpointParams{
		GroupID: groupID,
		UserID:  userID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	dto := checkpointToDTO(cp)
	return &dto, nil
}

func (s *server) handleCreateRefund(ctx context.Context, in *createRefundInput) (*refundOutput, error) {
	return s.createRefundWithGuard(ctx, in, nil)
}

func (s *server) createRefundWithGuard(ctx context.Context, in *createRefundInput, guard expenseWindowGuard) (*refundOutput, error) {
	_, preGroup, err := s.requireGroupMember(ctx, in.GroupID)
	if err != nil {
		return nil, err
	}

	refundDate, err := validateISODate(in.Body.RefundDate)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	groupCurrency := strings.TrimSpace(preGroup.Currency)
	if groupCurrency == "" {
		groupCurrency = ledger.DefaultCurrency
	}
	currency, err := validateCurrencyPtr(in.Body.Currency, groupCurrency)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	if currency != groupCurrency {
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("refund currency must match group primary currency (%s)", groupCurrency))
	}
	mode := ledger.RefundMode(strings.TrimSpace(in.Body.Mode))
	if !mode.Valid() {
		return nil, huma.Error422UnprocessableEntity("invalid refund mode")
	}
	statusRaw := strings.TrimSpace(in.Body.Status)
	if statusRaw == "" {
		statusRaw = string(ledger.RefundConfirmed)
	}
	status := ledger.RefundStatus(statusRaw)
	if !status.Valid() {
		return nil, huma.Error422UnprocessableEntity("invalid refund status")
	}
	note := strings.TrimSpace(in.Body.Note)

	var requestedAmount int64
	if in.Body.AmountMinor != nil {
		requestedAmount = *in.Body.AmountMinor
	}

	var (
		dto       RefundDTO
		actorID   string
		groupName string
		pushBody  string
	)
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		groupName = group.Name
		parent, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      in.ExpenseID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		var splitRows []sqlc.ExpenseSplit
		if guard != nil {
			splitRows, err = q.ListExpenseSplits(ctx, parent.ID)
			if err != nil {
				return err
			}
			if err := guard(ctx, q, caller, group, parent, splitRows); err != nil {
				return err
			}
		}
		if parent.DeletedAt.Valid {
			return huma.Error409Conflict("cannot refund a deleted expense")
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		receivedBy := strings.TrimSpace(in.Body.ReceivedByUserID)
		if receivedBy == "" {
			receivedBy = parent.PaidByUserID
		}
		if _, ok := members.Set[receivedBy]; !ok {
			return huma.Error422UnprocessableEntity("received_by_user_id must be a group member")
		}

		if splitRows == nil {
			splitRows, err = q.ListExpenseSplits(ctx, parent.ID)
			if err != nil {
				return err
			}
		}
		parentOwed := make(map[string]int64, len(splitRows))
		for _, sp := range splitRows {
			parentOwed[sp.UserID] = sp.OwedMinor
		}

		itemRows, err := q.ListExpenseItems(ctx, parent.ID)
		if err != nil {
			return err
		}
		parentItems := make([]ledger.ExpenseItem, 0, len(itemRows))
		itemNames := make(map[string]string, len(itemRows))
		for _, it := range itemRows {
			parentItems = append(parentItems, ledger.ExpenseItem{
				ID:              it.ID,
				Name:            it.Name,
				AmountMinor:     it.AmountMinor,
				Quantity:        int(it.Quantity),
				AssignedUserIDs: parseStringSliceJSON(it.AssignedUserIdsJson),
				Category:        it.Category,
				AllocationMode:  ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode))),
			})
			itemNames[it.ID] = it.Name
		}

		existingRefunds, err := q.ListExpenseRefunds(ctx, sqlc.ListExpenseRefundsParams{
			GroupID:   group.ID,
			ExpenseID: parent.ID,
		})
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
		priorQty := computePriorRefundedQuantities(existingRefunds, "", itemRows)

		selected := make([]ledger.RefundItemSelection, 0, len(in.Body.Items))
		selectedNames := make([]string, 0, len(in.Body.Items))
		for _, it := range in.Body.Items {
			id := strings.TrimSpace(it.ExpenseItemID)
			selected = append(selected, ledger.RefundItemSelection{
				ExpenseItemID: id,
				Quantity:      it.Quantity,
			})
			if name := itemNames[id]; name != "" {
				selectedNames = append(selectedNames, name)
			}
		}

		remainingMinor := computeRemainingRefundableMinor(parent.AmountMinor, existingRefunds, "")
		splitRes, err := ledger.ComputeRefundSplits(ledger.RefundSplitInput{
			Mode:               mode,
			ParentSplitMode:    ledger.SplitMode(parent.SplitMode),
			ParentAmountMinor:  parent.AmountMinor,
			ParentOwedByUser:   parentOwed,
			ParentItems:        parentItems,
			ParentTaxMinor:     parent.TaxMinor,
			ParentTipMinor:     parent.TipMinor,
			PriorRefundedQty:   priorQty,
			SelectedItems:      selected,
			AmountMinor:        requestedAmount,
			MaxRefundableMinor: &remainingMinor,
			CustomCredits:      in.Body.CustomCredits,
			AllowedMembers:     members.Set,
		})
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		parentTitle := expenseDisplayTitle(parent.Payee, parent.Description)
		desc := strings.TrimSpace(in.Body.Description)
		if desc == "" {
			if mode == ledger.RefundItems && len(selectedNames) > 0 {
				desc = "Refund: " + strings.Join(selectedNames, ", ")
			} else if parentTitle != "" {
				desc = "Refund: " + parentTitle
			} else {
				desc = "Refund"
			}
			desc = truncateRunes(desc, 200)
		}

		now := db.NowRFC3339()
		created, err := q.CreateRefund(ctx, sqlc.CreateRefundParams{
			ID:                db.NewID(),
			GroupID:           group.ID,
			ExpenseID:         parent.ID,
			Description:       desc,
			RefundDate:        refundDate,
			AmountMinor:       splitRes.AmountMinor,
			Currency:          currency,
			ReceivedByUserID:  receivedBy,
			Mode:              string(mode),
			RefundedItemsJson: marshalJSONString(splitRes.Items, "[]"),
			SplitsJson:        marshalJSONString(splitRes.CreditedByUser, "{}"),
			Status:            string(status),
			Note:              note,
			DeletedAt:         sql.NullString{},
			CreatedBy:         caller.ID,
			CreatedAt:         now,
			UpdatedAt:         now,
		})
		if err != nil {
			return err
		}

		statusLabel := ""
		if status == ledger.RefundPending {
			statusLabel = "pending "
		}
		summary := fmt.Sprintf("%s logged a %s%s refund",
			caller.Name, statusLabel, ledger.FormatMinorCurrency(created.AmountMinor, created.Currency))
		if parentTitle != "" {
			summary += " on " + parentTitle
		}
		pushBody = summary
		auditAfter := buildRefundAuditState(created, splitRes.CreditedByUser)
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    parent.ID,
			Action:      "refund_created",
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{String: marshalJSONString(auditAfter, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		latestCP, err := s.loadLatestCheckpointDTO(ctx, q, group.ID, caller.ID)
		if err != nil {
			return err
		}
		dto = refundToDTO(created, parentTitle, itemNames, members.Names, caller.ID, latestCP, false)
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
		log.Printf("create refund failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to create refund")
	}

	s.notifyGroupChanged(in.GroupID)
	s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
		Title: groupName,
		Body:  pushBody,
		URL:   expenseURL(in.GroupID, dto.ExpenseID),
		Tag:   "refund-" + dto.ID,
	})
	if dto.Status == string(ledger.RefundConfirmed) {
		s.checkAndNotifyBudgetThresholds(ctx, in.GroupID, dto.RefundDate)
	}

	return &refundOutput{Body: dto}, nil
}

type refundWindowGuard func(ctx context.Context, q *sqlc.Queries, caller *sqlc.User, group sqlc.Group, existing sqlc.Refund, parent sqlc.Expense, spRows []sqlc.ExpenseSplit) error

func (s *server) handleUpdateRefund(ctx context.Context, in *patchRefundInput) (*refundOutput, error) {
	return s.updateRefundWithGuard(ctx, in, nil)
}

func (s *server) updateRefundWithGuard(ctx context.Context, in *patchRefundInput, guard refundWindowGuard) (*refundOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	var (
		dto                  RefundDTO
		actorID              string
		groupName            string
		pushBody             string
		previousRefundStatus string
		previousRefundDate   string
	)
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		groupName = group.Name
		existing, err := q.GetRefundInGroup(ctx, sqlc.GetRefundInGroupParams{
			ID:      in.RefundID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("refund not found")
			}
			return err
		}
		previousRefundStatus = existing.Status
		previousRefundDate = existing.RefundDate

		parent, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      existing.ExpenseID,
			GroupID: group.ID,
		})
		if err != nil {
			return err
		}
		if guard != nil {
			splitRows, err := q.ListExpenseSplits(ctx, parent.ID)
			if err != nil {
				return err
			}
			if err := guard(ctx, q, caller, group, existing, parent, splitRows); err != nil {
				return err
			}
		}
		if existing.DeletedAt.Valid {
			return huma.Error409Conflict("cannot edit a deleted refund")
		}

		snapCount, err := q.CountRefundSnapshots(ctx, existing.ID)
		if err != nil {
			return err
		}

		status := existing.Status
		if in.Body.Status != nil {
			trimmed := strings.TrimSpace(*in.Body.Status)
			if !ledger.RefundStatus(trimmed).Valid() {
				return huma.Error422UnprocessableEntity("invalid refund status")
			}
			if snapCount > 0 && trimmed != existing.Status {
				return huma.Error409Conflict("cannot change status of a settled refund")
			}
			if existing.Status == string(ledger.RefundPending) && trimmed == string(ledger.RefundConfirmed) && parent.DeletedAt.Valid {
				return huma.Error409Conflict("cannot confirm a refund on a deleted expense")
			}
			status = trimmed
		}

		desc := existing.Description
		if in.Body.Description != nil {
			trimmed := strings.TrimSpace(*in.Body.Description)
			if trimmed == "" {
				return huma.Error422UnprocessableEntity("description must not be empty")
			}
			desc = trimmed
		}

		refundDate := existing.RefundDate
		if in.Body.RefundDate != nil {
			parsed, err := validateISODate(*in.Body.RefundDate)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			refundDate = parsed
		}

		note := existing.Note
		if in.Body.Note != nil {
			note = strings.TrimSpace(*in.Body.Note)
		}

		now := db.NowRFC3339()
		updated, err := q.UpdateRefundStatusAndMeta(ctx, sqlc.UpdateRefundStatusAndMetaParams{
			Status:      status,
			Description: desc,
			RefundDate:  refundDate,
			Note:        note,
			UpdatedAt:   now,
			ID:          existing.ID,
			GroupID:     group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("cannot edit a deleted refund")
			}
			return err
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		itemRows, err := q.ListExpenseItems(ctx, parent.ID)
		if err != nil {
			return err
		}
		itemNames := make(map[string]string, len(itemRows))
		for _, it := range itemRows {
			itemNames[it.ID] = it.Name
		}

		parentTitle := expenseDisplayTitle(parent.Payee, parent.Description)
		action := "refund_updated"
		summary := fmt.Sprintf("%s updated refund %s (%s)", caller.Name, updated.Description, ledger.FormatMinorCurrency(updated.AmountMinor, updated.Currency))
		if existing.Status == string(ledger.RefundPending) && updated.Status == string(ledger.RefundConfirmed) {
			action = "refund_confirmed"
			summary = fmt.Sprintf("%s confirmed %s refund", caller.Name, ledger.FormatMinorCurrency(updated.AmountMinor, updated.Currency))
			if parentTitle != "" {
				summary += " on " + parentTitle
			}
			pushBody = summary
		}
		beforeState := buildRefundAuditState(existing, parseSplitsJSON(existing.SplitsJson))
		afterState := buildRefundAuditState(updated, parseSplitsJSON(updated.SplitsJson))
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    parent.ID,
			Action:      action,
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeState, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(afterState, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		latestCP, err := s.loadLatestCheckpointDTO(ctx, q, group.ID, caller.ID)
		if err != nil {
			return err
		}
		dto = refundToDTO(updated, parentTitle, itemNames, members.Names, caller.ID, latestCP, snapCount > 0)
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
		log.Printf("update refund failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to update refund")
	}

	s.notifyGroupChanged(in.GroupID)
	if pushBody != "" {
		s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
			Title: groupName,
			Body:  pushBody,
			URL:   expenseURL(in.GroupID, dto.ExpenseID),
			Tag:   "refund-" + dto.ID,
		})
	}
	if previousRefundStatus == string(ledger.RefundConfirmed) || dto.Status == string(ledger.RefundConfirmed) {
		s.checkAndNotifyBudgetThresholds(ctx, in.GroupID, dto.RefundDate, previousRefundDate)
	}

	return &refundOutput{Body: dto}, nil
}

func (s *server) handleDeleteRefund(ctx context.Context, in *refundPathInput) (*refundOutput, error) {
	return s.deleteRefundWithGuard(ctx, in, nil)
}

func (s *server) deleteRefundWithGuard(ctx context.Context, in *refundPathInput, guard refundWindowGuard) (*refundOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	var (
		dto             RefundDTO
		actorID         string
		groupName       string
		parentExpenseID string
		pushBody        string
	)
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		groupName = group.Name
		existing, err := q.GetRefundInGroup(ctx, sqlc.GetRefundInGroupParams{
			ID:      in.RefundID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("refund not found")
			}
			return err
		}
		parent, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      existing.ExpenseID,
			GroupID: group.ID,
		})
		if err != nil {
			return err
		}
		if guard != nil {
			splitRows, err := q.ListExpenseSplits(ctx, parent.ID)
			if err != nil {
				return err
			}
			if err := guard(ctx, q, caller, group, existing, parent, splitRows); err != nil {
				return err
			}
		}
		if existing.DeletedAt.Valid {
			return huma.Error409Conflict("refund is already deleted")
		}
		snapCount, err := q.CountRefundSnapshots(ctx, existing.ID)
		if err != nil {
			return err
		}
		if snapCount > 0 {
			return huma.Error409Conflict("cannot delete a settled refund")
		}

		now := db.NowRFC3339()
		deleted, err := q.SoftDeleteRefund(ctx, sqlc.SoftDeleteRefundParams{
			DeletedAt: sql.NullString{String: now, Valid: true},
			UpdatedAt: now,
			ID:        existing.ID,
			GroupID:   group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("refund is already deleted")
			}
			return err
		}

		parentExpenseID = parent.ID
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		itemRows, err := q.ListExpenseItems(ctx, parent.ID)
		if err != nil {
			return err
		}
		itemNames := make(map[string]string, len(itemRows))
		for _, it := range itemRows {
			itemNames[it.ID] = it.Name
		}

		parentTitle := expenseDisplayTitle(parent.Payee, parent.Description)
		pushBody = fmt.Sprintf("%s deleted a %s refund", caller.Name, ledger.FormatMinorCurrency(deleted.AmountMinor, deleted.Currency))
		if parentTitle != "" {
			pushBody += " on " + parentTitle
		}

		beforeState := buildRefundAuditState(existing, parseSplitsJSON(existing.SplitsJson))
		afterState := buildRefundAuditState(deleted, parseSplitsJSON(deleted.SplitsJson))
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    parent.ID,
			Action:      "refund_deleted",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s deleted refund %s (%s)", caller.Name, deleted.Description, ledger.FormatMinorCurrency(deleted.AmountMinor, deleted.Currency)),
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeState, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(afterState, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		latestCP, err := s.loadLatestCheckpointDTO(ctx, q, group.ID, caller.ID)
		if err != nil {
			return err
		}
		dto = refundToDTO(deleted, parentTitle, itemNames, members.Names, caller.ID, latestCP, false)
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
		log.Printf("delete refund failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to delete refund")
	}

	s.notifyGroupChanged(in.GroupID)
	if pushBody != "" {
		s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
			Title: groupName,
			Body:  truncateRunes(pushBody, maxPushBodyRunes),
			URL:   expenseURL(in.GroupID, parentExpenseID),
			Tag:   "refund-" + dto.ID,
		})
		if dto.Status == string(ledger.RefundConfirmed) {
			s.checkAndNotifyBudgetThresholds(ctx, in.GroupID, dto.RefundDate)
		}
	}

	return &refundOutput{Body: dto}, nil
}

func (s *server) handleRestoreRefund(ctx context.Context, in *refundPathInput) (*refundOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	var dto RefundDTO
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		existing, err := q.GetRefundInGroup(ctx, sqlc.GetRefundInGroupParams{
			ID:      in.RefundID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("refund not found")
			}
			return err
		}
		if !existing.DeletedAt.Valid {
			return huma.Error409Conflict("refund is not deleted")
		}
		snapCount, err := q.CountRefundSnapshots(ctx, existing.ID)
		if err != nil {
			return err
		}
		if snapCount > 0 {
			return huma.Error409Conflict("cannot restore a settled refund")
		}

		parent, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      existing.ExpenseID,
			GroupID: group.ID,
		})
		if err != nil {
			return err
		}
		if parent.DeletedAt.Valid {
			return huma.Error409Conflict("cannot restore a refund on a deleted expense")
		}
		itemRows, err := q.ListExpenseItems(ctx, parent.ID)
		if err != nil {
			return err
		}
		itemByID := make(map[string]sqlc.ExpenseItem, len(itemRows))
		itemNames := make(map[string]string, len(itemRows))
		for _, it := range itemRows {
			itemByID[it.ID] = it
			itemNames[it.ID] = it.Name
		}

		// Guard against full + cross-mode conflicts, exceeding remaining refundable quantity,
		// and exceeding the parent expense's cumulative refundable dollar cap.
		expRefunds, err := q.ListExpenseRefunds(ctx, sqlc.ListExpenseRefundsParams{
			GroupID:   group.ID,
			ExpenseID: parent.ID,
		})
		if err != nil {
			return err
		}
		if existing.Mode == string(ledger.RefundFull) {
			for _, r := range expRefunds {
				if !r.DeletedAt.Valid && r.ID != existing.ID {
					return huma.Error409Conflict("cannot restore a full refund when active refunds already exist on this expense")
				}
			}
		} else if existing.Mode == string(ledger.RefundItems) {
			priorQty := computePriorRefundedQuantities(expRefunds, existing.ID, itemRows)
			for _, sel := range parseRefundItemsJSON(existing.RefundedItemsJson) {
				it, ok := itemByID[sel.ExpenseItemID]
				if !ok {
					return huma.Error409Conflict("cannot restore refund because a referenced expense item no longer exists")
				}
				if ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode))) == ledger.ItemAllocationProportional {
					return huma.Error409Conflict(fmt.Sprintf("cannot restore refund for proportional item %q", it.Name))
				}
				remaining := int(it.Quantity) - priorQty[sel.ExpenseItemID]
				if remaining < 0 {
					remaining = 0
				}
				if sel.Quantity > remaining {
					return huma.Error409Conflict(fmt.Sprintf("cannot restore refund for %q: only %d remains refundable", it.Name, remaining))
				}
			}
		}
		remainingMinor := computeRemainingRefundableMinor(parent.AmountMinor, expRefunds, existing.ID)
		if existing.AmountMinor > remainingMinor {
			return huma.Error409Conflict(fmt.Sprintf("cannot restore refund (%s): exceeds remaining refundable balance (%s)",
				ledger.FormatMinorCurrency(existing.AmountMinor, existing.Currency), ledger.FormatMinorCurrency(remainingMinor, existing.Currency)))
		}

		now := db.NowRFC3339()
		restored, err := q.RestoreRefund(ctx, sqlc.RestoreRefundParams{
			UpdatedAt: now,
			ID:        existing.ID,
			GroupID:   group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("refund is not deleted")
			}
			return err
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}

		afterState := buildRefundAuditState(restored, parseSplitsJSON(restored.SplitsJson))
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    parent.ID,
			Action:      "refund_restored",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s restored refund %s (%s)", caller.Name, restored.Description, ledger.FormatMinorCurrency(restored.AmountMinor, restored.Currency)),
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{String: marshalJSONString(afterState, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		latestCP, err := s.loadLatestCheckpointDTO(ctx, q, group.ID, caller.ID)
		if err != nil {
			return err
		}
		dto = refundToDTO(restored, expenseDisplayTitle(parent.Payee, parent.Description), itemNames, members.Names, caller.ID, latestCP, false)
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("restore refund failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to restore refund")
	}

	s.notifyGroupChanged(in.GroupID)
	return &refundOutput{Body: dto}, nil
}

type spendingInvolvementFilter struct {
	CallerID  string
	OwedByExp map[string]map[string]int64
}

func buildOwedByExpense(splitRows []sqlc.ExpenseSplit) map[string]map[string]int64 {
	out := make(map[string]map[string]int64)
	for _, sp := range splitRows {
		if sp.OwedMinor == 0 {
			continue
		}
		byUser := out[sp.ExpenseID]
		if byUser == nil {
			byUser = make(map[string]int64)
			out[sp.ExpenseID] = byUser
		}
		byUser[sp.UserID] = sp.OwedMinor
	}
	return out
}

func (f *spendingInvolvementFilter) involvesExpense(exp sqlc.Expense) bool {
	if f == nil {
		return true
	}
	if exp.PaidByUserID == f.CallerID {
		return true
	}
	return f.OwedByExp[exp.ID][f.CallerID] != 0
}

func matchesSpendingTagFilter(tags []string, filterTag string, filterUntagged bool) bool {
	if filterUntagged {
		return len(tags) == 0
	}
	return matchesTagFilter(tags, filterTag)
}

func computeSpendingSummaryFromRows(
	group sqlc.Group,
	exps []sqlc.Expense,
	itemsByExp map[string][]sqlc.ExpenseItem,
	refunds []sqlc.Refund,
	monthSet map[string]struct{},
	monthLabel string,
	filterCategory string,
	filterTag string,
	filterUntagged bool,
	involvement *spendingInvolvementFilter,
) SpendingSummaryDTO {
	return computeSpendingSummaryWithItemsFromRows(
		group,
		exps,
		itemsByExp,
		refunds,
		monthSet,
		monthLabel,
		filterCategory,
		filterTag,
		filterUntagged,
		involvement,
		false,
		nil,
	)
}

func computeSpendingSummaryWithItemsFromRows(
	group sqlc.Group,
	exps []sqlc.Expense,
	itemsByExp map[string][]sqlc.ExpenseItem,
	refunds []sqlc.Refund,
	monthSet map[string]struct{},
	monthLabel string,
	filterCategory string,
	filterTag string,
	filterUntagged bool,
	involvement *spendingInvolvementFilter,
	includeItems bool,
	memberNames map[string]string,
) SpendingSummaryDTO {
	period := ResolvedSpendingPeriod{
		Period: SpendingPeriodMonth,
		Key:    monthLabel,
		Label:  monthLabel,
	}
	if len(monthSet) == 1 {
		for ym := range monthSet {
			if p, err := parseSpendingPeriod(string(SpendingPeriodMonth), ym, "", "", time.Now().UTC()); err == nil {
				p.Key = monthLabel
				period = p
			}
		}
	}
	return aggregateSpendingFromRows(group, exps, itemsByExp, refunds, SpendingAggregationOptions{
		Period:         period,
		MonthSet:       monthSet,
		Scope:          SpendingScopeGroup,
		Involvement:    involvement,
		FilterCategory: filterCategory,
		FilterTag:      filterTag,
		FilterUntagged: filterUntagged,
		IncludeItems:   includeItems,
		IncludeTrends:  false,
		MemberNames:    memberNames,
	})
}

func normalizeSpendingFilters(category, tag string) (string, string) {
	filterCategory := strings.Join(strings.Fields(category), " ")
	filterTag := ""
	if strings.TrimSpace(tag) != "" {
		nt := ledger.NormalizeTags([]string{tag})
		if len(nt) > 0 {
			filterTag = nt[0]
		}
	}
	return filterCategory, filterTag
}

func expandTrailingMonths(endMonth string, count int) []string {
	endTime, err := time.Parse("2006-01", endMonth)
	if err != nil || count < 1 {
		return nil
	}
	months := make([]string, 0, count)
	for i := count - 1; i >= 0; i-- {
		months = append(months, endTime.AddDate(0, -i, 0).Format("2006-01"))
	}
	return months
}

func (s *server) loadSpendingRowsForScopeTx(
	ctx context.Context,
	q *sqlc.Queries,
	groupID string,
	needSplits bool,
	involvedOnly bool,
) (string, sqlc.Group, []sqlc.Expense, map[string][]sqlc.ExpenseItem, []sqlc.Refund, map[string]map[string]int64, *spendingInvolvementFilter, error) {
	caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
	if err != nil {
		return "", sqlc.Group{}, nil, nil, nil, nil, nil, err
	}
	exps, err := q.ListGroupExpenses(ctx, group.ID)
	if err != nil {
		return "", sqlc.Group{}, nil, nil, nil, nil, nil, err
	}
	itemRows, err := q.ListGroupExpenseItems(ctx, group.ID)
	if err != nil {
		return "", sqlc.Group{}, nil, nil, nil, nil, nil, err
	}
	itemsByExp := groupItemsByExpense(itemRows)
	refunds, err := q.ListGroupRefunds(ctx, group.ID)
	if err != nil {
		return "", sqlc.Group{}, nil, nil, nil, nil, nil, err
	}
	var owedByExp map[string]map[string]int64
	var involvement *spendingInvolvementFilter
	if needSplits || involvedOnly {
		splitRows, err := q.ListGroupExpenseSplits(ctx, group.ID)
		if err != nil {
			return "", sqlc.Group{}, nil, nil, nil, nil, nil, err
		}
		owedByExp = buildOwedByExpense(splitRows)
		if involvedOnly {
			involvement = &spendingInvolvementFilter{
				CallerID:  caller.ID,
				OwedByExp: owedByExp,
			}
		}
	}
	return caller.ID, group, exps, itemsByExp, refunds, owedByExp, involvement, nil
}

func (s *server) loadSpendingRowsTx(
	ctx context.Context,
	q *sqlc.Queries,
	groupID string,
	involvedOnly bool,
) (sqlc.Group, []sqlc.Expense, map[string][]sqlc.ExpenseItem, []sqlc.Refund, *spendingInvolvementFilter, error) {
	_, group, exps, itemsByExp, refunds, _, involvement, err := s.loadSpendingRowsForScopeTx(ctx, q, groupID, involvedOnly, involvedOnly)
	return group, exps, itemsByExp, refunds, involvement, err
}

func extractYearMonth(isoDate string) (string, bool) {
	if len(isoDate) < 7 || (len(isoDate) != 7 && isoDate[7] != '-') {
		return "", false
	}
	return isoDate[:7], true
}

func computeSpendingTrendsFromRows(
	group sqlc.Group,
	exps []sqlc.Expense,
	itemsByExp map[string][]sqlc.ExpenseItem,
	refunds []sqlc.Refund,
	endMonth string,
	months int,
	filterCategory string,
	filterTag string,
	filterUntagged bool,
	involvement *spendingInvolvementFilter,
) SpendingTrendsDTO {
	monthList := expandTrailingMonths(endMonth, months)
	points := make([]SpendingTrendPointDTO, len(monthList))
	pointByMonth := make(map[string]*SpendingTrendPointDTO, len(monthList))
	for i, ym := range monthList {
		points[i] = SpendingTrendPointDTO{Month: ym}
		pointByMonth[ym] = &points[i]
	}

	groupCatCanonical := make(map[string]string)
	for _, c := range parseGroupCategoriesJSON(group.CategoriesJson) {
		groupCatCanonical[strings.ToLower(c)] = c
	}
	canonicalCat := func(raw string) string {
		c := strings.TrimSpace(raw)
		if c == "" {
			c = ledger.DefaultFallbackCategory
		}
		if canon, ok := groupCatCanonical[strings.ToLower(c)]; ok {
			return canon
		}
		return c
	}

	activeCategory := filterCategory
	lowFilterCat := strings.ToLower(filterCategory)
	matchedCanonical := false
	if filterCategory != "" {
		if canon, ok := groupCatCanonical[lowFilterCat]; ok {
			activeCategory = canon
			matchedCanonical = true
		}
	}

	expByID := make(map[string]sqlc.Expense, len(exps))
	for _, exp := range exps {
		expByID[exp.ID] = exp
		if exp.DeletedAt.Valid {
			continue
		}
		ym, ok := extractYearMonth(exp.ExpenseDate)
		if !ok {
			continue
		}
		pt := pointByMonth[ym]
		if pt == nil {
			continue
		}
		if involvement != nil && !involvement.involvesExpense(exp) {
			continue
		}
		alloc := allocateExpenseCategoriesWithLog(exp, itemsByExp[exp.ID], canonicalCat)
		if filterCategory != "" && !matchedCanonical {
			for sliceCat := range alloc {
				if strings.ToLower(sliceCat) == lowFilterCat {
					activeCategory = sliceCat
					matchedCanonical = true
					break
				}
			}
		}
		tags := parseTagsJSON(exp.TagsJson)
		if !matchesAnyCategorySlice(alloc, filterCategory) || !matchesSpendingTagFilter(tags, filterTag, filterUntagged) {
			continue
		}
		if filterCategory != "" {
			pt.GrossSpendMinor += matchedCategorySliceAmount(alloc, filterCategory)
		} else {
			pt.GrossSpendMinor += exp.AmountMinor
		}
	}

	for _, r := range refunds {
		if r.DeletedAt.Valid {
			continue
		}
		ym, ok := extractYearMonth(r.RefundDate)
		if !ok {
			continue
		}
		pt := pointByMonth[ym]
		if pt == nil {
			continue
		}
		parent, hasParent := expByID[r.ExpenseID]
		if involvement != nil && (!hasParent || !involvement.involvesExpense(parent)) {
			continue
		}
		parentCat := ledger.DefaultFallbackCategory
		var tags []string
		var parentItems []ledger.ExpenseItem
		var parentAmount, parentTax, parentTip int64
		if hasParent {
			parentCat = canonicalCat(parent.Category)
			tags = parseTagsJSON(parent.TagsJson)
			parentItems = expenseItemsSQLToDomain(itemsByExp[r.ExpenseID])
			parentAmount = parent.AmountMinor
			parentTax = parent.TaxMinor
			parentTip = parent.TipMinor
		}
		rAlloc := ledger.AllocateRefundCategories(
			parentCat,
			parentAmount,
			parentItems,
			parentTax,
			parentTip,
			refundModelToDomain(r),
			canonicalCat,
		)
		if filterCategory != "" && !matchedCanonical {
			for sliceCat := range rAlloc {
				if strings.ToLower(sliceCat) == lowFilterCat {
					activeCategory = sliceCat
					matchedCanonical = true
					break
				}
			}
		}
		if !matchesAnyCategorySlice(rAlloc, filterCategory) || !matchesSpendingTagFilter(tags, filterTag, filterUntagged) {
			continue
		}
		matchedMinor := r.AmountMinor
		if filterCategory != "" {
			matchedMinor = matchedCategorySliceAmount(rAlloc, filterCategory)
		}
		if r.Status == string(ledger.RefundConfirmed) {
			pt.ConfirmedRefundsMinor += matchedMinor
		} else if r.Status == string(ledger.RefundPending) {
			pt.PendingRefundsMinor += matchedMinor
		}
	}

	sumNet := new(big.Int)
	for i := range points {
		points[i].NetSpendMinor = points[i].GrossSpendMinor - points[i].ConfirmedRefundsMinor
		sumNet.Add(sumNet, big.NewInt(points[i].NetSpendMinor))
	}

	var avgNet int64
	if len(points) > 0 {
		n := big.NewInt(int64(len(points)))
		absSum := new(big.Int).Abs(sumNet)
		quot, rem := new(big.Int).QuoRem(absSum, n, new(big.Int))
		if new(big.Int).Lsh(rem, 1).Cmp(n) >= 0 {
			quot.Add(quot, big.NewInt(1))
		}
		if sumNet.Sign() < 0 {
			quot.Neg(quot)
		}
		avgNet = quot.Int64()
	}

	var deltaMinor *int64
	var deltaPct *float64
	if len(points) >= 2 {
		curr := points[len(points)-1].NetSpendMinor
		prior := points[len(points)-2].NetSpendMinor
		delta := curr - prior
		deltaMinor = &delta
		if prior > 0 {
			pct := math.Round((float64(delta)/float64(prior))*1000) / 10
			if pct == 0 {
				pct = 0
			}
			deltaPct = &pct
		}
	}

	return SpendingTrendsDTO{
		GroupID:              group.ID,
		Month:                endMonth,
		Months:               len(points),
		ActiveCategory:       activeCategory,
		ActiveTag:            filterTag,
		ActiveUntagged:       filterUntagged,
		InvolvedOnly:         involvement != nil,
		Points:               points,
		AverageNetSpendMinor: avgNet,
		DeltaVsPriorMinor:    deltaMinor,
		DeltaVsPriorPct:      deltaPct,
	}
}

func (s *server) handleGetSpending(ctx context.Context, in *spendingInput) (*spendingOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	period, err := parseSpendingPeriod(in.Period, in.Month, in.Quarter, in.Year, now)
	if err != nil {
		return nil, err
	}
	scope, err := parseSpendingScope(in.Scope)
	if err != nil {
		return nil, err
	}
	trendMonths, err := validateTrendMonths(in.TrendMonths)
	if err != nil {
		return nil, err
	}
	if in.Untagged && strings.TrimSpace(in.Tag) != "" {
		return nil, huma.Error422UnprocessableEntity("tag and untagged=true cannot be combined")
	}

	filterCategory, filterTag := normalizeSpendingFilters(in.Category, in.Tag)
	isWrappedPeriod := period.Period == SpendingPeriodQuarter || period.Period == SpendingPeriodYear || period.Period == SpendingPeriodAllTime
	needSplits := scope == SpendingScopeMyShare || in.InvolvedOnly || isWrappedPeriod

	var summary SpendingSummaryDTO
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		callerID, group, exps, itemsByExp, refunds, owedByExp, involvement, err := s.loadSpendingRowsForScopeTx(ctx, q, in.GroupID, needSplits, in.InvolvedOnly)
		if err != nil {
			return err
		}
		var memberNames map[string]string
		if in.IncludeItems || isWrappedPeriod {
			members, err := loadGroupMembersData(ctx, q, group.ID)
			if err != nil {
				return err
			}
			memberNames = members.Names
		}
		summary = aggregateSpendingFromRows(group, exps, itemsByExp, refunds, SpendingAggregationOptions{
			Period:         period,
			Scope:          scope,
			CallerID:       callerID,
			OwedByExp:      owedByExp,
			Involvement:    involvement,
			FilterCategory: filterCategory,
			FilterTag:      filterTag,
			FilterUntagged: in.Untagged,
			IncludeItems:   in.IncludeItems,
			IncludeTrends:  true,
			TrendMonths:    trendMonths,
			Now:            now,
			MemberNames:    memberNames,
		})
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("get spending summary failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load spending summary")
	}

	return &spendingOutput{Body: summary}, nil
}

func (s *server) handleGetSpendingTrends(ctx context.Context, in *spendingTrendsInput) (*spendingTrendsOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	month, err := validateMonth(in.Month)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	months := in.Months
	if months < 1 || months > maxSpendingTrendMonths {
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("months must be between 1 and %d", maxSpendingTrendMonths))
	}
	if in.Untagged && strings.TrimSpace(in.Tag) != "" {
		return nil, huma.Error422UnprocessableEntity("tag and untagged=true cannot be combined")
	}

	filterCategory, filterTag := normalizeSpendingFilters(in.Category, in.Tag)

	var trends SpendingTrendsDTO
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		group, exps, itemsByExp, refunds, involvement, err := s.loadSpendingRowsTx(ctx, q, in.GroupID, in.InvolvedOnly)
		if err != nil {
			return err
		}
		trends = computeSpendingTrendsFromRows(
			group,
			exps,
			itemsByExp,
			refunds,
			month,
			months,
			filterCategory,
			filterTag,
			in.Untagged,
			involvement,
		)
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("get spending trends failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load spending trends")
	}

	return &spendingTrendsOutput{Body: trends}, nil
}

func (s *server) handleGetSpendingTags(ctx context.Context, in *spendingTagsInput) (*spendingTagsOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	scope, err := parseSpendingScope(in.Scope)
	if err != nil {
		return nil, err
	}
	if in.Untagged && strings.TrimSpace(in.Tag) != "" {
		return nil, huma.Error422UnprocessableEntity("tag and untagged=true cannot be combined")
	}

	_, selectedTag := normalizeSpendingFilters("", in.Tag)

	var resp SpendingTagsResponseDTO
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		callerID, group, exps, itemsByExp, refunds, owedByExp, _, err := s.loadSpendingRowsForScopeTx(ctx, q, in.GroupID, true, false)
		if err != nil {
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		resp = aggregateSpendingTagsFromRows(group, exps, itemsByExp, refunds, SpendingTagsAggregationOptions{
			Scope:          scope,
			CallerID:       callerID,
			OwedByExp:      owedByExp,
			MemberNames:    members.Names,
			SelectedTag:    selectedTag,
			SelectUntagged: in.Untagged,
			IncludeItems:   in.IncludeItems,
		})
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("get spending tags failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load spending tags")
	}

	return &spendingTagsOutput{Body: resp}, nil
}
