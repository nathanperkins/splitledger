package api

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// MemberBalanceDTO represents one member's lifetime net balance in a group.
type MemberBalanceDTO struct {
	UserID       string `json:"user_id"`
	Name         string `json:"name"`
	Email        string `json:"email"`
	VenmoHandle  string `json:"venmo_handle"`
	BalanceMinor int64  `json:"balance_minor"`
}

// TransferSuggestionDTO represents a debt-simplifying transfer between two members.
type TransferSuggestionDTO struct {
	FromUserID    string `json:"from_user_id"`
	FromName      string `json:"from_name"`
	ToUserID      string `json:"to_user_id"`
	ToName        string `json:"to_name"`
	ToVenmoHandle string `json:"to_venmo_handle"`
	AmountMinor   int64  `json:"amount_minor"`
}

// OpenExpenseSummaryDTO describes an unsettled expense above the caller's settlement line.
type OpenExpenseSummaryDTO struct {
	ID                  string                    `json:"id"`
	Payee               string                    `json:"payee"`
	Description         string                    `json:"description"`
	Icon                string                    `json:"icon"`
	Category            string                    `json:"category"`
	CategoryBreakdown   []ExpenseCategorySliceDTO `json:"category_breakdown,omitempty"`
	Tags                []string                  `json:"tags"`
	Metadata            map[string]string         `json:"metadata"`
	ExpenseDate         string                    `json:"expense_date"`
	AmountMinor         int64                     `json:"amount_minor"`
	Currency            string                    `json:"currency"`
	OriginalAmountMinor *int64                    `json:"original_amount_minor,omitempty"`
	OriginalCurrency    string                    `json:"original_currency,omitempty"`
	FXRate              string                    `json:"fx_rate,omitempty"`
	FXRateDate          string                    `json:"fx_rate_date,omitempty"`
	FXSource            string                    `json:"fx_source,omitempty"`
	PaidByUserID        string                    `json:"paid_by_user_id"`
	PaidByName          string                    `json:"paid_by_name"`
	SplitMode           string                    `json:"split_mode"`
	CallerInvolved      bool                      `json:"caller_involved"`
	UserNetMinor        int64                     `json:"user_net_minor"`
	IsBackdated         bool                      `json:"is_backdated"`
	CommentCount        int64                     `json:"comment_count"`
	Reactions           []ReactionGroupDTO        `json:"reactions"`
	Splits              []ExpenseSplitDTO         `json:"splits"`
	CreatedAt           string                    `json:"created_at"`
	UpdatedAt           string                    `json:"updated_at"`
}

// SettledItemDTO describes a locked expense snapshot beneath the caller's settlement line.
type SettledItemDTO struct {
	SnapshotID         string                    `json:"snapshot_id"`
	ExpenseID          string                    `json:"expense_id"`
	CheckpointID       string                    `json:"checkpoint_id"`
	CheckpointSeq      int                       `json:"checkpoint_seq"`
	CheckpointLabel    string                    `json:"checkpoint_label"`
	SettledDate        string                    `json:"settled_date"`
	Payee              string                    `json:"payee"`
	Description        string                    `json:"description"`
	Icon               string                    `json:"icon"`
	Category           string                    `json:"category"`
	CategoryBreakdown  []ExpenseCategorySliceDTO `json:"category_breakdown,omitempty"`
	Tags               []string                  `json:"tags"`
	ExpenseDate        string                    `json:"expense_date"`
	TotalMinor         int64                     `json:"total_minor"`
	PaidByUserID       string                    `json:"paid_by_user_id"`
	PaidByName         string                    `json:"paid_by_name"`
	SplitMode          string                    `json:"split_mode,omitempty"`
	OwedMinor          int64                     `json:"owed_minor"`
	CallerInvolved     bool                      `json:"caller_involved"`
	UserNetMinor       int64                     `json:"user_net_minor"`
	AdjustedDeltaMinor int64                     `json:"adjusted_delta_minor"`
	AdjustedTotalMinor int64                     `json:"adjusted_total_minor"`
	RemovedAboveLine   bool                      `json:"removed_above_line"`
	OpenAdjustmentID   string                    `json:"open_adjustment_id,omitempty"`
	CommentCount       int64                     `json:"comment_count"`
	Reactions          []ReactionGroupDTO        `json:"reactions"`
	Splits             map[string]int64          `json:"splits"`
	CreatedAt          string                    `json:"created_at"`
}

// SettlementDTO describes a recorded payment between two group members.
type SettlementDTO struct {
	ID                  string `json:"id"`
	GroupID             string `json:"group_id"`
	FromUserID          string `json:"from_user_id"`
	FromName            string `json:"from_name"`
	ToUserID            string `json:"to_user_id"`
	ToName              string `json:"to_name"`
	AmountMinor         int64  `json:"amount_minor"`
	Currency            string `json:"currency"`
	OriginalAmountMinor *int64 `json:"original_amount_minor,omitempty"`
	OriginalCurrency    string `json:"original_currency,omitempty"`
	FXRate              string `json:"fx_rate,omitempty"`
	FXRateDate          string `json:"fx_rate_date,omitempty"`
	FXSource            string `json:"fx_source,omitempty"`
	Method              string `json:"method" enum:"venmo,zelle,cash,bank"`
	Note                string `json:"note"`
	SettledDate         string `json:"settled_date"`
	CallerInvolved      bool   `json:"caller_involved"`
	DeltaMinor          int64  `json:"delta_minor"`
	CreatedBy           string `json:"created_by"`
	CreatedAt           string `json:"created_at"`
}

// SettledSettlementDTO describes a recorded payment closed beneath a caller's checkpoint.
type SettledSettlementDTO struct {
	ID                    string `json:"id"`
	GroupID               string `json:"group_id"`
	FromUserID            string `json:"from_user_id"`
	FromName              string `json:"from_name"`
	ToUserID              string `json:"to_user_id"`
	ToName                string `json:"to_name"`
	AmountMinor           int64  `json:"amount_minor"`
	Currency              string `json:"currency"`
	OriginalAmountMinor   *int64 `json:"original_amount_minor,omitempty"`
	OriginalCurrency      string `json:"original_currency,omitempty"`
	FXRate                string `json:"fx_rate,omitempty"`
	FXRateDate            string `json:"fx_rate_date,omitempty"`
	FXSource              string `json:"fx_source,omitempty"`
	Method                string `json:"method" enum:"venmo,zelle,cash,bank"`
	Note                  string `json:"note"`
	SettledDate           string `json:"settled_date"`
	CallerInvolved        bool   `json:"caller_involved"`
	CreatedBy             string `json:"created_by"`
	CreatedAt             string `json:"created_at"`
	CheckpointID          string `json:"checkpoint_id"`
	CheckpointSeq         int    `json:"checkpoint_seq"`
	CheckpointLabel       string `json:"checkpoint_label"`
	CheckpointSettledDate string `json:"checkpoint_settled_date"`
}

// SettledCyclePageInfoDTO reports pagination progress for a single settled checkpoint cycle.
type SettledCyclePageInfoDTO struct {
	CheckpointID  string `json:"checkpoint_id"`
	CheckpointSeq int    `json:"checkpoint_seq"`
	Label         string `json:"label"`
	TotalItems    int    `json:"total_items"`
	LoadedItems   int    `json:"loaded_items"`
	HasMore       bool   `json:"has_more"`
}

// LedgerResponse represents the caller's personalized ledger feed with per-user settlement lines.
type LedgerResponse struct {
	GroupID                 string                    `json:"group_id"`
	Currency                string                    `json:"currency"`
	View                    string                    `json:"view,omitempty"`
	YourBalanceMinor        int64                     `json:"your_balance_minor"`
	OpenCycleNetMinor       int64                     `json:"open_cycle_net_minor"`
	SimplifyDebts           bool                      `json:"simplify_debts"`
	Balances                []MemberBalanceDTO        `json:"balances"`
	SimplifiedTransfers     []TransferSuggestionDTO   `json:"simplified_transfers"`
	LatestCheckpoint        *UserCheckpointDTO        `json:"latest_checkpoint,omitempty"`
	DueRecurring            []RecurringRuleDTO        `json:"due_recurring"`
	OpenExpenses            []OpenExpenseSummaryDTO   `json:"open_expenses"`
	OpenRefunds             []RefundDTO               `json:"open_refunds"`
	OpenAdjustments         []AdjustmentDTO           `json:"open_adjustments"`
	OpenSettlements         []SettlementDTO           `json:"open_settlements"`
	Checkpoints             []UserCheckpointDTO       `json:"checkpoints"`
	SettledCount            int                       `json:"settled_count"`
	SettledHasMore          bool                      `json:"settled_has_more"`
	SettledNextCursor       string                    `json:"settled_next_cursor,omitempty"`
	SettledCycles           []SettledCyclePageInfoDTO `json:"settled_cycles,omitempty"`
	ChronologicalTotalCount int                       `json:"chronological_total_count,omitempty"`
	ChronologicalHasMore    bool                      `json:"chronological_has_more,omitempty"`
	ChronologicalNextCursor string                    `json:"chronological_next_cursor,omitempty"`
	SettledItems            []SettledItemDTO          `json:"settled_items"`
	SettledRefunds          []SettledRefundDTO        `json:"settled_refunds"`
	SettledSettlements      []SettledSettlementDTO    `json:"settled_settlements"`
	SettledAdjustments      []AdjustmentDTO           `json:"settled_adjustments"`
	AvailableTags           []string                  `json:"available_tags"`
	HasUntagged             bool                      `json:"has_untagged,omitempty" doc:"True when any unfiltered ledger item in the group has no tags"`
}

// ActivityActorOptionDTO represents a selectable member/former actor in activity filters.
type ActivityActorOptionDTO struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	IsHistorical bool   `json:"is_historical"`
}

// ActivityLogDTO describes an entry in a group's chronological activity log.
type ActivityLogDTO struct {
	ID              string `json:"id"`
	GroupID         string `json:"group_id"`
	EntityType      string `json:"entity_type"`
	EntityID        string `json:"entity_id"`
	Action          string `json:"action"`
	ActorUserID     string `json:"actor_user_id"`
	ActorName       string `json:"actor_name"`
	Source          string `json:"source,omitempty"`
	OAuthClientName string `json:"oauth_client_name,omitempty"`
	Summary         string `json:"summary"`
	BeforeJSON      string `json:"before_json,omitempty"`
	AfterJSON       string `json:"after_json,omitempty"`
	CanRestore      bool   `json:"can_restore"`
	CreatedAt       string `json:"created_at"`
}

type getLedgerInput struct {
	GroupID            string   `path:"groupId" doc:"Group identifier"`
	Q                  string   `query:"q" maxLength:"200" doc:"Case-insensitive search query"`
	Category           []string `query:"category,explode" maxItems:"50" doc:"Optional exact category filter (case-insensitive; repeat for multiple, OR union)"`
	Tag                []string `query:"tag,explode" maxItems:"50" doc:"Optional exact tag filter (repeat for multiple, OR union; combinable with untagged=true)"`
	Untagged           bool     `query:"untagged" doc:"When true, include items with no tags; combinable with tag via OR union"`
	ExcludeCategory    []string `query:"exclude_category,explode" maxItems:"50" doc:"Optional exact category exclusion filter (case-insensitive; repeat for multiple)"`
	ExcludeTag         []string `query:"exclude_tag,explode" maxItems:"50" doc:"Optional exact tag exclusion filter (repeat for multiple)"`
	ExcludeUntagged    bool     `query:"exclude_untagged" doc:"When true, exclude items with no tags"`
	DateFrom           string   `query:"date_from" maxLength:"10" doc:"Optional inclusive start date filter (YYYY-MM-DD)"`
	DateTo             string   `query:"date_to" maxLength:"10" doc:"Optional inclusive end date filter (YYYY-MM-DD)"`
	View               string   `query:"view" maxLength:"32" doc:"Ledger ordering mode: grouped (default, split into open cycle and settled checkpoints) or chronological (flat transaction-date DESC across open and settled items)"`
	Limit              int      `query:"limit" doc:"Max entries per page when view=chronological (default 100, max 300)"`
	Cursor             string   `query:"cursor" maxLength:"256" doc:"Optional opaque flat date-based pagination cursor returned as chronological_next_cursor when view=chronological"`
	IncludeSettled     bool     `query:"include_settled" doc:"Include settled items beneath checkpoints (always included when view=chronological)"`
	SettledCyclesLimit int      `query:"settled_cycles_limit" doc:"Max settled cycles per page when include_settled=true (default 5, max 20)"`
	SettledItemsLimit  int      `query:"settled_items_limit" doc:"Max settled rows per page when include_settled=true (default 100, max 300)"`
	SettledBeforeSeq   int      `query:"settled_before_seq" doc:"Optional exclusive checkpoint seq cursor to fetch older cycles"`
	SettledCursor      string   `query:"settled_cursor" maxLength:"256" doc:"Optional opaque pagination cursor returned as settled_next_cursor"`
	AsOf               string   `query:"as_of" maxLength:"10" doc:"Optional ISO date (YYYY-MM-DD) for evaluating due recurring bills; defaults to today UTC"`
}

type getLedgerOutput struct {
	Body LedgerResponse
}

type createSettlementInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	Body    struct {
		FromUserID  string  `json:"from_user_id" minLength:"1" maxLength:"128" doc:"Sender user ID"`
		ToUserID    string  `json:"to_user_id" minLength:"1" maxLength:"128" doc:"Recipient user ID"`
		AmountMinor int64   `json:"amount_minor" minimum:"1" doc:"Settlement amount in minor units of currency"`
		Currency    *string `json:"currency,omitempty" maxLength:"8" doc:"ISO currency code (USD or JPY; defaults to group primary currency)"`
		FXRate      *string `json:"fx_rate,omitempty" maxLength:"64" doc:"Optional manual exchange rate override (1 input currency = rate group currency)"`
		FXRateDate  *string `json:"fx_rate_date,omitempty" maxLength:"10" doc:"Optional ISO date (YYYY-MM-DD) for manual FX rate"`
		Method      string  `json:"method" enum:"venmo,zelle,cash,bank" doc:"Payment method"`
		Note        string  `json:"note,omitempty" maxLength:"500" doc:"Optional note"`
		SettledDate string  `json:"settled_date" maxLength:"10" doc:"ISO date (YYYY-MM-DD)"`
	}
}

type createSettlementOutput struct {
	Body struct {
		Settlement          SettlementDTO           `json:"settlement"`
		NewCheckpoints      []UserCheckpointDTO     `json:"new_checkpoints"`
		Balances            []MemberBalanceDTO      `json:"balances"`
		SimplifiedTransfers []TransferSuggestionDTO `json:"simplified_transfers"`
	}
}

type venmoLinkInput struct {
	GroupID     string `path:"groupId" doc:"Group identifier"`
	ToUserID    string `query:"to_user_id" maxLength:"128" doc:"Recipient group member user ID"`
	AmountMinor int64  `query:"amount_minor" minimum:"0" doc:"Optional explicit payment amount in cents"`
	Note        string `query:"note" maxLength:"200" doc:"Optional Venmo payment note"`
}

type venmoLinkOutput struct {
	Body struct {
		Handle          string `json:"handle"`
		RecipientName   string `json:"recipient_name"`
		AmountMinor     int64  `json:"amount_minor"`
		AmountFormatted string `json:"amount_formatted"`
		Note            string `json:"note"`
		MobileDeepLink  string `json:"mobile_deep_link"`
		DesktopURL      string `json:"desktop_url"`
	}
}

type getActivityInput struct {
	GroupID         string `path:"groupId" doc:"Group identifier"`
	Limit           int    `query:"limit" doc:"Max activity rows per page (default 50, min 1, max 200)"`
	BeforeCreatedAt string `query:"before_created_at" maxLength:"64" doc:"Keyset pagination cursor timestamp (RFC3339)"`
	BeforeID        string `query:"before_id" maxLength:"128" doc:"Keyset pagination cursor tie-breaker row ID"`
	Q               string `query:"q" maxLength:"200" doc:"Case-insensitive search over summary, actor, action, and safe detail fields"`
	Category        string `query:"category" maxLength:"32" doc:"Activity category filter (expenses, refunds, settlements, recurring, imports, group, comments, other)"`
	ActorUserID     string `query:"actor_user_id" maxLength:"128" doc:"Exact actor user ID filter"`
	Month           string `query:"month" maxLength:"7" doc:"Year-month filter (YYYY-MM)"`
	Source          string `query:"source" maxLength:"16" doc:"Activity source filter (all, web, mcp)"`
	TZ              string `query:"tz" maxLength:"64" doc:"Optional IANA timezone for month bucketing (defaults to UTC)"`
}

type activityOutput struct {
	Body struct {
		Activities          []ActivityLogDTO         `json:"activities"`
		HasMore             bool                     `json:"has_more"`
		NextBeforeCreatedAt string                   `json:"next_before_created_at,omitempty"`
		NextBeforeID        string                   `json:"next_before_id,omitempty"`
		TotalCount          int                      `json:"total_count"`
		ActorOptions        []ActivityActorOptionDTO `json:"actor_options,omitempty"`
		MonthOptions        []string                 `json:"month_options,omitempty"`
		HasOtherCategory    bool                     `json:"has_other_category,omitempty"`
	}
}

func (s *server) registerSettlementRoutes(humaAPI huma.API) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-group-ledger",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/ledger",
		Summary:     "Get group ledger feed",
		Description: "Returns lifetime balances, simplified transfers, the caller's open cycle, per-user checkpoints, and optional settled items. Pass view=chronological for flat transaction-date DESC ordering and cursor pagination across open and settled items. Search, category, and tag filters never alter balance totals.",
		Tags:        []string{"Ledger"},
	}, s.handleGetLedger)

	huma.Register(humaAPI, huma.Operation{
		OperationID:   "create-settlement",
		Method:        http.MethodPost,
		Path:          "/api/groups/{groupId}/settlements",
		DefaultStatus: http.StatusCreated,
		Summary:       "Record settlement",
		Description:   "Records a payment between two group members and stamps personal Settlement Line checkpoints only for involved members whose balance hits $0.00.",
		Tags:          []string{"Ledger"},
	}, s.handleCreateSettlement)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-settlement-checkpoint-detail",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/settlements/checkpoints/{checkpointId}",
		Summary:     "Get settlement cycle details",
		Description: "Returns cycle metadata, previous/next links, linked payments (with total_payment_minor as unsigned gross transfer volume), settled expenses, settled refunds, settled adjustments, and category/tag spending graphs for a caller-owned checkpoint. Optional ?category= and ?tag= parameters filter spending aggregates only; the full expenses, refunds, and adjustments arrays are always returned.",
		Tags:        []string{"Ledger"},
	}, s.handleGetSettlementCheckpointDetail)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-venmo-link",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/venmo-link",
		Summary:     "Generate Venmo settle-up links",
		Description: "Builds a prefilled Venmo mobile deep link and desktop web fallback URL for settling up with a group member.",
		Tags:        []string{"Ledger"},
	}, s.handleGetVenmoLink)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-group-activity",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/activity",
		Summary:     "Get group activity log",
		Description: "Returns the group's newest-first activity log with undo/restore availability metadata.",
		Tags:        []string{"Ledger"},
	}, s.handleGetActivity)
}
