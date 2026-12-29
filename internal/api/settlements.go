package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"math/big"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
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
	GroupID            string `path:"groupId" doc:"Group identifier"`
	Q                  string `query:"q" maxLength:"200" doc:"Case-insensitive search query"`
	Category           string `query:"category" maxLength:"40" doc:"Exact category filter (case-insensitive)"`
	Tag                string `query:"tag" maxLength:"64" doc:"Exact tag filter"`
	View               string `query:"view" maxLength:"32" doc:"Ledger ordering mode: grouped (default, split into open cycle and settled checkpoints) or chronological (flat transaction-date DESC across open and settled items)"`
	Limit              int    `query:"limit" doc:"Max entries per page when view=chronological (default 100, max 300)"`
	Cursor             string `query:"cursor" maxLength:"256" doc:"Optional opaque flat date-based pagination cursor returned as chronological_next_cursor when view=chronological"`
	IncludeSettled     bool   `query:"include_settled" doc:"Include settled items beneath checkpoints (always included when view=chronological)"`
	SettledCyclesLimit int    `query:"settled_cycles_limit" doc:"Max settled cycles per page when include_settled=true (default 5, max 20)"`
	SettledItemsLimit  int    `query:"settled_items_limit" doc:"Max settled rows per page when include_settled=true (default 100, max 300)"`
	SettledBeforeSeq   int    `query:"settled_before_seq" doc:"Optional exclusive checkpoint seq cursor to fetch older cycles"`
	SettledCursor      string `query:"settled_cursor" maxLength:"256" doc:"Optional opaque pagination cursor returned as settled_next_cursor"`
	AsOf               string `query:"as_of" maxLength:"10" doc:"Optional ISO date (YYYY-MM-DD) for evaluating due recurring bills; defaults to today UTC"`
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

func settlementToDTO(st sqlc.Settlement, names map[string]string, callerID string) SettlementDTO {
	origAmt, origCurr, fxRate, fxRateDate, fxSource := fxFieldsFromSQL(
		st.OriginalAmountMinor, st.OriginalCurrency, st.FxRate, st.FxRateDate, st.FxSource,
	)
	currency := strings.TrimSpace(st.Currency)
	if currency == "" {
		currency = ledger.DefaultCurrency
	}
	var deltaMinor int64
	callerInvolved := false
	if callerID != "" {
		if st.FromUserID == callerID {
			callerInvolved = true
			deltaMinor = st.AmountMinor
		} else if st.ToUserID == callerID {
			callerInvolved = true
			deltaMinor = -st.AmountMinor
		}
	}
	return SettlementDTO{
		ID:                  st.ID,
		GroupID:             st.GroupID,
		FromUserID:          st.FromUserID,
		FromName:            names[st.FromUserID],
		ToUserID:            st.ToUserID,
		ToName:              names[st.ToUserID],
		AmountMinor:         st.AmountMinor,
		Currency:            currency,
		OriginalAmountMinor: origAmt,
		OriginalCurrency:    origCurr,
		FXRate:              fxRate,
		FXRateDate:          fxRateDate,
		FXSource:            fxSource,
		Method:              st.Method,
		Note:                st.Note,
		SettledDate:         st.SettledDate,
		CallerInvolved:      callerInvolved,
		DeltaMinor:          deltaMinor,
		CreatedBy:           st.CreatedBy,
		CreatedAt:           st.CreatedAt,
	}
}

func expenseActualParticipants(dom ledger.Expense) []string {
	seen := make(map[string]struct{}, len(dom.OwedByUser)+1)
	out := make([]string, 0, len(dom.OwedByUser)+1)
	if dom.PaidByUserID != "" {
		seen[dom.PaidByUserID] = struct{}{}
		out = append(out, dom.PaidByUserID)
	}
	for uid, owed := range dom.OwedByUser {
		if owed == 0 {
			continue
		}
		if _, ok := seen[uid]; !ok {
			seen[uid] = struct{}{}
			out = append(out, uid)
		}
	}
	return out
}

func refundActualParticipants(dom ledger.Refund) []string {
	seen := make(map[string]struct{}, len(dom.CreditedByUser)+1)
	out := make([]string, 0, len(dom.CreditedByUser)+1)
	if dom.ReceivedByUserID != "" {
		seen[dom.ReceivedByUserID] = struct{}{}
		out = append(out, dom.ReceivedByUserID)
	}
	for uid, cred := range dom.CreditedByUser {
		if cred == 0 {
			continue
		}
		if _, ok := seen[uid]; !ok {
			seen[uid] = struct{}{}
			out = append(out, uid)
		}
	}
	return out
}

func isLaterSnapshotCP(cp, bestCP sqlc.UserCheckpoint, createdAt, bestCreatedAt, id, bestID string) bool {
	if cp.SettledDate != bestCP.SettledDate {
		return cp.SettledDate > bestCP.SettledDate
	}
	if cp.Seq != bestCP.Seq {
		return cp.Seq > bestCP.Seq
	}
	if createdAt != bestCreatedAt {
		return createdAt > bestCreatedAt
	}
	return id > bestID
}

func latestSettledExpSnapshot(
	participants []string,
	snapsByUser map[string]sqlc.ExpenseUserSnapshot,
	cpByID map[string]sqlc.UserCheckpoint,
) (sqlc.ExpenseUserSnapshot, sqlc.UserCheckpoint, bool) {
	if len(participants) == 0 || len(snapsByUser) == 0 {
		return sqlc.ExpenseUserSnapshot{}, sqlc.UserCheckpoint{}, false
	}
	var best sqlc.ExpenseUserSnapshot
	var bestCP sqlc.UserCheckpoint
	have := false
	for _, uid := range participants {
		sn, ok := snapsByUser[uid]
		if !ok {
			return sqlc.ExpenseUserSnapshot{}, sqlc.UserCheckpoint{}, false
		}
		cp := cpByID[sn.UserCheckpointID]
		if !have || isLaterSnapshotCP(cp, bestCP, sn.CreatedAt, best.CreatedAt, sn.ID, best.ID) {
			best = sn
			bestCP = cp
			have = true
		}
	}
	return best, bestCP, have
}

func latestSettledRefundSnapshot(
	participants []string,
	snapsByUser map[string]sqlc.RefundUserSnapshot,
	cpByID map[string]sqlc.UserCheckpoint,
) (sqlc.RefundUserSnapshot, sqlc.UserCheckpoint, bool) {
	if len(participants) == 0 || len(snapsByUser) == 0 {
		return sqlc.RefundUserSnapshot{}, sqlc.UserCheckpoint{}, false
	}
	var best sqlc.RefundUserSnapshot
	var bestCP sqlc.UserCheckpoint
	have := false
	for _, uid := range participants {
		rs, ok := snapsByUser[uid]
		if !ok {
			return sqlc.RefundUserSnapshot{}, sqlc.UserCheckpoint{}, false
		}
		cp := cpByID[rs.UserCheckpointID]
		if !have || isLaterSnapshotCP(cp, bestCP, rs.CreatedAt, best.CreatedAt, rs.ID, best.ID) {
			best = rs
			bestCP = cp
			have = true
		}
	}
	return best, bestCP, have
}

func buildBalanceAndTransferDTOs(members groupMembersData, balances map[string]int64) ([]MemberBalanceDTO, []TransferSuggestionDTO) {
	balDTOs := make([]MemberBalanceDTO, 0, len(members.IDs))
	for _, id := range members.IDs {
		m := members.ByID[id]
		balDTOs = append(balDTOs, MemberBalanceDTO{
			UserID:       m.ID,
			Name:         m.Name,
			Email:        m.Email,
			VenmoHandle:  m.VenmoHandle,
			BalanceMinor: balances[m.ID],
		})
	}
	rawTransfers := ledger.SimplifyDebts(balances)
	transferDTOs := make([]TransferSuggestionDTO, 0, len(rawTransfers))
	for _, tr := range rawTransfers {
		transferDTOs = append(transferDTOs, TransferSuggestionDTO{
			FromUserID:    tr.FromUserID,
			FromName:      members.Names[tr.FromUserID],
			ToUserID:      tr.ToUserID,
			ToName:        members.Names[tr.ToUserID],
			ToVenmoHandle: members.ByID[tr.ToUserID].VenmoHandle,
			AmountMinor:   tr.AmountMinor,
		})
	}
	return balDTOs, transferDTOs
}

func matchesTagFilter(tags []string, normTag string) bool {
	if normTag == "" {
		return true
	}
	return slices.Contains(tags, normTag)
}

func matchesCategoryFilter(itemCategory, filterCategory string) bool {
	if filterCategory == "" {
		return true
	}
	cat := strings.TrimSpace(itemCategory)
	if cat == "" {
		cat = ledger.DefaultFallbackCategory
	}
	return strings.EqualFold(cat, filterCategory)
}

func matchesQueryFilter(qLower string, fields ...string) bool {
	if qLower == "" {
		return true
	}
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), qLower) {
			return true
		}
	}
	return false
}

// appendAmountSearchCandidates appends formatted magnitude strings for amountMinor
// in currency so Ledger search matches natural queries with or without currency symbols,
// commas, or decimals (e.g. "$4,250.00", "4250.00", "4,250.00", "$4250.00", "¥5,000", "5000", "¥5000").
func appendAmountSearchCandidates(dst []string, amountMinor int64, currency string) []string {
	if amountMinor < 0 {
		if amountMinor == math.MinInt64 {
			return dst
		}
		amountMinor = -amountMinor
	}
	grouped := ledger.FormatMinorCurrencyGrouped(amountMinor, currency)
	plain := formatDecimalMinor(amountMinor, currency)
	dst = append(dst, grouped, plain)
	if groupedNoSym := strings.TrimLeft(grouped, "$¥"); groupedNoSym != plain {
		dst = append(dst, groupedNoSym)
	}
	if strings.Contains(grouped, ",") {
		dst = append(dst, strings.ReplaceAll(grouped, ",", ""))
	}
	return dst
}

func appendOptionalFXAmountCandidates(dst []string, origAmt sql.NullInt64, origCurr sql.NullString) []string {
	if !origAmt.Valid || origAmt.Int64 == 0 {
		return dst
	}
	curr := strings.TrimSpace(origCurr.String)
	if !origCurr.Valid || curr == "" {
		curr = ledger.DefaultCurrency
	}
	return appendAmountSearchCandidates(dst, origAmt.Int64, curr)
}

func matchesSettlementQuery(
	qLower, fromName, toName, method, note string,
	amountMinor int64,
	currency string,
	origAmt sql.NullInt64,
	origCurr sql.NullString,
) bool {
	if qLower == "" {
		return true
	}
	stCurrency := strings.TrimSpace(currency)
	if stCurrency == "" {
		stCurrency = ledger.DefaultCurrency
	}
	fields := make([]string, 0, 12)
	fields = append(fields, fromName, toName, method, note)
	fields = appendAmountSearchCandidates(fields, amountMinor, stCurrency)
	fields = appendOptionalFXAmountCandidates(fields, origAmt, origCurr)
	return matchesQueryFilter(qLower, fields...)
}

func (s *server) handleGetLedger(ctx context.Context, in *getLedgerInput) (*getLedgerOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	var out *getLedgerOutput
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		res, err := s.loadLedgerTx(ctx, q, caller, group, in)
		if err != nil {
			return err
		}
		out = res
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("get ledger failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load ledger")
	}
	return out, nil
}

func (s *server) loadLedgerTx(ctx context.Context, q *sqlc.Queries, caller *sqlc.User, group sqlc.Group, in *getLedgerInput) (*getLedgerOutput, error) {
	members, err := loadGroupMembersData(ctx, q, group.ID)
	if err != nil {
		log.Printf("ledger load members failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load group members")
	}

	dd, err := loadGroupDomainData(ctx, q, group.ID)
	if err != nil {
		log.Printf("ledger load domain data failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load ledger data")
	}
	expRows := dd.expRows
	splitsByExp := dd.splitsByExp

	balances := ledger.ComputeLifetimeBalancesWithRefunds(members.IDs, dd.domainExps, dd.domainRefunds, dd.domainSts)
	balDTOs, transferDTOs := buildBalanceAndTransferDTOs(members, balances)

	cpRows, err := q.ListUserCheckpoints(ctx, sqlc.ListUserCheckpointsParams{
		GroupID: group.ID,
		UserID:  caller.ID,
	})
	if err != nil {
		log.Printf("ledger load checkpoints failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load checkpoints")
	}
	allGroupCPs, err := q.ListGroupCheckpoints(ctx, group.ID)
	if err != nil {
		log.Printf("ledger load group checkpoints failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load group checkpoints")
	}
	cpByID := make(map[string]sqlc.UserCheckpoint, len(allGroupCPs))
	for _, cp := range allGroupCPs {
		cpByID[cp.ID] = cp
	}

	stByID := make(map[string]SettlementDTO, len(dd.stRows))
	for _, st := range dd.stRows {
		stByID[st.ID] = settlementToDTO(st, members.Names, caller.ID)
	}

	checkpoints := make([]UserCheckpointDTO, 0, len(cpRows))
	var latestCP *UserCheckpointDTO
	for i, cp := range cpRows {
		dto := checkpointToDTO(cp)
		if stDTO, ok := stByID[cp.SettlementID]; ok && (stDTO.FromUserID == caller.ID || stDTO.ToUserID == caller.ID) {
			stCopy := stDTO
			dto.Settlement = &stCopy
		}
		checkpoints = append(checkpoints, dto)
		if i == 0 {
			cpCopy := dto
			latestCP = &cpCopy
		}
	}

	allGroupExpSnaps, err := q.ListGroupExpenseSnapshots(ctx, group.ID)
	if err != nil {
		log.Printf("ledger load group expense snapshots failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load expense snapshots")
	}
	latestExpSnapByExpUser := make(map[string]map[string]sqlc.ExpenseUserSnapshot)
	callerLatestExpSnap := make(map[string]sqlc.ExpenseUserSnapshot)
	for _, sn := range allGroupExpSnaps {
		byUser := latestExpSnapByExpUser[sn.ExpenseID]
		if byUser == nil {
			byUser = make(map[string]sqlc.ExpenseUserSnapshot)
			latestExpSnapByExpUser[sn.ExpenseID] = byUser
		}
		// Rows are ordered by uc.seq ASC, created_at ASC, rowid ASC so later rows overwrite earlier ones.
		byUser[sn.UserID] = sn
		if sn.UserID == caller.ID {
			callerLatestExpSnap[sn.ExpenseID] = sn
		}
	}
	latestSnaps := make([]sqlc.ExpenseUserSnapshot, 0, len(callerLatestExpSnap))
	hasSnapshot := make(map[string]struct{}, len(callerLatestExpSnap))
	for expID, sn := range callerLatestExpSnap {
		hasSnapshot[expID] = struct{}{}
		latestSnaps = append(latestSnaps, sn)
	}
	slices.SortFunc(latestSnaps, func(a, b sqlc.ExpenseUserSnapshot) int {
		if a.ExpenseDate != b.ExpenseDate {
			return strings.Compare(b.ExpenseDate, a.ExpenseDate)
		}
		if a.CreatedAt != b.CreatedAt {
			return strings.Compare(b.CreatedAt, a.CreatedAt)
		}
		return strings.Compare(b.ID, a.ID)
	})

	allGroupRefundSnaps, err := q.ListGroupRefundSnapshots(ctx, group.ID)
	if err != nil {
		log.Printf("ledger load group refund snapshots failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load refund snapshots")
	}
	latestRefundSnapByRefundUser := make(map[string]map[string]sqlc.RefundUserSnapshot)
	callerLatestRefundSnap := make(map[string]sqlc.RefundUserSnapshot)
	settledRefundIDs := make(map[string]bool)
	for _, rs := range allGroupRefundSnaps {
		settledRefundIDs[rs.RefundID] = true
		byUser := latestRefundSnapByRefundUser[rs.RefundID]
		if byUser == nil {
			byUser = make(map[string]sqlc.RefundUserSnapshot)
			latestRefundSnapByRefundUser[rs.RefundID] = byUser
		}
		byUser[rs.UserID] = rs
		if rs.UserID == caller.ID {
			callerLatestRefundSnap[rs.RefundID] = rs
		}
	}
	latestRefundSnaps := make([]sqlc.RefundUserSnapshot, 0, len(callerLatestRefundSnap))
	hasRefundSnapshot := make(map[string]struct{}, len(callerLatestRefundSnap))
	for refundID, rs := range callerLatestRefundSnap {
		hasRefundSnapshot[refundID] = struct{}{}
		latestRefundSnaps = append(latestRefundSnaps, rs)
	}
	slices.SortFunc(latestRefundSnaps, func(a, b sqlc.RefundUserSnapshot) int {
		if a.RefundDate != b.RefundDate {
			return strings.Compare(b.RefundDate, a.RefundDate)
		}
		if a.CreatedAt != b.CreatedAt {
			return strings.Compare(b.CreatedAt, a.CreatedAt)
		}
		return strings.Compare(b.ID, a.ID)
	})

	openAdjRows, err := q.ListOpenAdjustmentsForUser(ctx, sqlc.ListOpenAdjustmentsForUserParams{
		GroupID:        group.ID,
		AffectedUserID: caller.ID,
	})
	if err != nil {
		log.Printf("ledger load open adjustments failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load open adjustments")
	}
	allGroupAdjs, err := q.ListGroupAdjustments(ctx, group.ID)
	if err != nil {
		log.Printf("ledger load group adjustments failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load group adjustments")
	}
	openAdjExpSet := make(map[string]bool)
	for _, adj := range allGroupAdjs {
		if !adj.SettledCheckpointID.Valid {
			openAdjExpSet[adj.ExpenseID] = true
		}
	}

	allGroupSUCs, err := q.ListGroupSettlementUserCheckpoints(ctx, group.ID)
	if err != nil {
		log.Printf("ledger load settlement checkpoints failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load settlement checkpoints")
	}
	settledCPByStUser := make(map[string]map[string]sqlc.UserCheckpoint)
	for _, suc := range allGroupSUCs {
		byUser := settledCPByStUser[suc.SettlementID]
		if byUser == nil {
			byUser = make(map[string]sqlc.UserCheckpoint)
			settledCPByStUser[suc.SettlementID] = byUser
		}
		byUser[suc.UserID] = cpByID[suc.UserCheckpointID]
	}

	commentCountsRows, err := q.ListGroupCommentCounts(ctx, group.ID)
	if err != nil {
		log.Printf("ledger load comment counts failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load comment counts")
	}
	commentCounts := make(map[string]int64, len(commentCountsRows))
	for _, row := range commentCountsRows {
		commentCounts[row.ExpenseID] = row.CommentCount
	}

	qLower := strings.ToLower(strings.TrimSpace(in.Q))
	filterCategory := strings.Join(strings.Fields(in.Category), " ")
	normTag := ""
	if strings.TrimSpace(in.Tag) != "" {
		nt := ledger.NormalizeTags([]string{in.Tag})
		if len(nt) > 0 {
			normTag = nt[0]
		}
	}

	var commentsByExp map[string][]string
	if qLower != "" {
		allComments, err := q.ListGroupComments(ctx, group.ID)
		if err != nil {
			log.Printf("ledger load comments for search failed: %v", err)
			return nil, huma.Error500InternalServerError("failed to search comments")
		}
		commentsByExp = make(map[string][]string)
		for _, c := range allComments {
			commentsByExp[c.ExpenseID] = append(commentsByExp[c.ExpenseID], c.Body)
		}
	}

	reactionRows, err := q.ListGroupReactions(ctx, group.ID)
	if err != nil {
		log.Printf("ledger load reactions failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load reactions")
	}
	expReactions := make(map[string][]sqlc.Reaction)
	for _, r := range reactionRows {
		if r.EntityType == "expense" {
			expReactions[r.EntityID] = append(expReactions[r.EntityID], r)
		}
	}

	expByID := make(map[string]sqlc.Expense, len(expRows))
	for _, exp := range expRows {
		expByID[exp.ID] = exp
	}
	allItemRows, err := q.ListGroupExpenseItems(ctx, group.ID)
	if err != nil {
		log.Printf("ledger load expense items failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load expense items")
	}
	itemsByExp := groupItemsByExpense(allItemRows)
	itemNamesByExp := make(map[string]map[string]string)
	for _, it := range allItemRows {
		m := itemNamesByExp[it.ExpenseID]
		if m == nil {
			m = make(map[string]string)
			itemNamesByExp[it.ExpenseID] = m
		}
		m[it.ID] = it.Name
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
	refundByID := make(map[string]sqlc.Refund, len(dd.refundRows))
	for _, r := range dd.refundRows {
		refundByID[r.ID] = r
	}

	type settledNonCallerExp struct {
		exp sqlc.Expense
		sn  sqlc.ExpenseUserSnapshot
		cp  sqlc.UserCheckpoint
	}
	type settledNonCallerRefund struct {
		r  sqlc.Refund
		rs sqlc.RefundUserSnapshot
		cp sqlc.UserCheckpoint
	}
	type settledNonCallerSt struct {
		st          sqlc.Settlement
		settledDate string
	}

	cycleNet := new(big.Int)
	openExpenses := []OpenExpenseSummaryDTO{}
	var settledNonCallerExps []settledNonCallerExp
	for _, exp := range expRows {
		if _, settled := hasSnapshot[exp.ID]; settled {
			continue
		}
		spRows := splitsByExp[exp.ID]
		dom := expenseModelToDomain(exp, spRows)
		callerInvolved := dom.PaidByUserID == caller.ID || dom.OwedByUser[caller.ID] != 0
		if exp.DeletedAt.Valid {
			if !callerInvolved && openAdjExpSet[exp.ID] {
				if sn, cp, allSettled := latestSettledExpSnapshot(expenseActualParticipants(dom), latestExpSnapByExpUser[exp.ID], cpByID); allSettled {
					settledNonCallerExps = append(settledNonCallerExps, settledNonCallerExp{
						exp: exp,
						sn:  sn,
						cp:  cp,
					})
				}
			}
			continue
		}
		if !callerInvolved && !openAdjExpSet[exp.ID] {
			if sn, cp, allSettled := latestSettledExpSnapshot(expenseActualParticipants(dom), latestExpSnapByExpUser[exp.ID], cpByID); allSettled {
				settledNonCallerExps = append(settledNonCallerExps, settledNonCallerExp{
					exp: exp,
					sn:  sn,
					cp:  cp,
				})
				continue
			}
		}
		var userNet int64
		if callerInvolved {
			userNet = ledger.ExpenseUserNet(dom, caller.ID)
			// Always accumulate unfiltered open cycle net so OpenCycleNet == YourBalance.
			cycleNet.Add(cycleNet, big.NewInt(userNet))
		}

		expCategory := canonicalCat(exp.Category)
		expAlloc := allocateExpenseCategoriesWithLog(exp, itemsByExp[exp.ID], canonicalCat)
		if !matchesAnyCategorySlice(expAlloc, filterCategory) {
			continue
		}
		tags := parseTagsJSON(exp.TagsJson)
		if !matchesTagFilter(tags, normTag) {
			continue
		}
		if qLower != "" {
			fields := append([]string{exp.Payee, exp.Description, expCategory}, commentsByExp[exp.ID]...)
			for sliceCat := range expAlloc {
				if !strings.EqualFold(sliceCat, expCategory) {
					fields = append(fields, sliceCat)
				}
			}
			fields = appendAmountSearchCandidates(fields, exp.AmountMinor, exp.Currency)
			fields = appendOptionalFXAmountCandidates(fields, exp.OriginalAmountMinor, exp.OriginalCurrency)
			if !matchesQueryFilter(qLower, fields...) {
				continue
			}
		}

		isBackdated := latestCP != nil &&
			exp.ExpenseDate != "" &&
			latestCP.SettledDate != "" &&
			exp.ExpenseDate < latestCP.SettledDate

		splitsDTO := make([]ExpenseSplitDTO, 0, len(spRows))
		for _, sp := range spRows {
			splitsDTO = append(splitsDTO, ExpenseSplitDTO{
				UserID:     sp.UserID,
				UserName:   members.Names[sp.UserID],
				OwedMinor:  sp.OwedMinor,
				ShareValue: sp.ShareValue,
			})
		}

		origAmt, origCurr, fxRate, fxRateDate, fxSource := fxFieldsFromSQL(
			exp.OriginalAmountMinor, exp.OriginalCurrency, exp.FxRate, exp.FxRateDate, exp.FxSource,
		)
		openExpenses = append(openExpenses, OpenExpenseSummaryDTO{
			ID:                  exp.ID,
			Payee:               exp.Payee,
			Description:         exp.Description,
			Icon:                exp.Icon,
			Category:            expCategory,
			CategoryBreakdown:   categorySlicesToDTO(expAlloc, expCategory),
			Tags:                tags,
			Metadata:            parseMetadataJSON(exp.MetadataJson),
			ExpenseDate:         exp.ExpenseDate,
			AmountMinor:         exp.AmountMinor,
			Currency:            exp.Currency,
			OriginalAmountMinor: origAmt,
			OriginalCurrency:    origCurr,
			FXRate:              fxRate,
			FXRateDate:          fxRateDate,
			FXSource:            fxSource,
			PaidByUserID:        exp.PaidByUserID,
			PaidByName:          members.Names[exp.PaidByUserID],
			SplitMode:           exp.SplitMode,
			CallerInvolved:      callerInvolved,
			UserNetMinor:        userNet,
			IsBackdated:         isBackdated,
			CommentCount:        commentCounts[exp.ID],
			Reactions:           groupReactions(expReactions[exp.ID], members.Names, caller.ID),
			Splits:              splitsDTO,
			CreatedAt:           exp.CreatedAt,
			UpdatedAt:           exp.UpdatedAt,
		})
	}

	openRefunds := []RefundDTO{}
	var settledNonCallerRefunds []settledNonCallerRefund
	for _, r := range dd.refundRows {
		if r.DeletedAt.Valid {
			continue
		}
		if _, settled := hasRefundSnapshot[r.ID]; settled {
			continue
		}
		domR := refundModelToDomain(r)
		callerInvolved := domR.ReceivedByUserID == caller.ID || domR.CreditedByUser[caller.ID] != 0
		if !callerInvolved && r.Status == string(ledger.RefundConfirmed) {
			if rs, cp, allSettled := latestSettledRefundSnapshot(refundActualParticipants(domR), latestRefundSnapByRefundUser[r.ID], cpByID); allSettled {
				settledNonCallerRefunds = append(settledNonCallerRefunds, settledNonCallerRefund{
					r:  r,
					rs: rs,
					cp: cp,
				})
				continue
			}
		}
		if callerInvolved {
			// Always accumulate unfiltered open cycle net so OpenCycleNet == YourBalance.
			cycleNet.Add(cycleNet, big.NewInt(ledger.RefundUserNet(domR, caller.ID)))
		}

		parent := expByID[r.ExpenseID]
		rAlloc := ledger.AllocateRefundCategories(
			parent.Category,
			parent.AmountMinor,
			expenseItemsSQLToDomain(itemsByExp[r.ExpenseID]),
			parent.TaxMinor,
			parent.TipMinor,
			domR,
			canonicalCat,
		)
		if !matchesAnyCategorySlice(rAlloc, filterCategory) {
			continue
		}
		tags := parseTagsJSON(parent.TagsJson)
		if !matchesTagFilter(tags, normTag) {
			continue
		}
		if qLower != "" {
			refCurr := strings.TrimSpace(r.Currency)
			if refCurr == "" {
				refCurr = parent.Currency
			}
			fields := []string{r.Description, parent.Payee, parent.Description, r.Note}
			fields = appendAmountSearchCandidates(fields, r.AmountMinor, refCurr)
			if !matchesQueryFilter(qLower, fields...) {
				continue
			}
		}

		openRefunds = append(openRefunds, refundToDTO(
			r, expenseDisplayTitle(parent.Payee, parent.Description), itemNamesByExp[r.ExpenseID], members.Names, caller.ID, latestCP, settledRefundIDs[r.ID],
		))
	}

	openAdjByExp := make(map[string]string, len(openAdjRows))
	openAdjustments := []AdjustmentDTO{}
	for _, adj := range openAdjRows {
		openAdjByExp[adj.ExpenseID] = adj.ID
		// Always accumulate unfiltered open cycle net.
		cycleNet.Add(cycleNet, big.NewInt(adj.DeltaMinor))

		exp := expByID[adj.ExpenseID]
		expAlloc := allocateExpenseCategoriesWithLog(exp, itemsByExp[exp.ID], canonicalCat)
		if !matchesAnyCategorySlice(expAlloc, filterCategory) {
			continue
		}
		tags := parseTagsJSON(exp.TagsJson)
		if !matchesTagFilter(tags, normTag) {
			continue
		}
		if qLower != "" {
			fields := append([]string{exp.Payee, exp.Description, adj.Summary}, commentsByExp[exp.ID]...)
			fields = appendAmountSearchCandidates(fields, adj.UpdatedTotalMinor, exp.Currency)
			fields = appendAmountSearchCandidates(fields, adj.BaselineTotalMinor, exp.Currency)
			fields = appendAmountSearchCandidates(fields, adj.DeltaMinor, exp.Currency)
			fields = appendOptionalFXAmountCandidates(fields, exp.OriginalAmountMinor, exp.OriginalCurrency)
			if !matchesQueryFilter(qLower, fields...) {
				continue
			}
		}
		openAdjustments = append(openAdjustments, adjustmentToDTO(adj, exp, cpByID, members.Names))
	}

	openSettlements := []SettlementDTO{}
	var settledNonCallerSts []settledNonCallerSt
	// dd.stRows is ordered settled_date ASC, created_at ASC, rowid ASC; iterate in reverse to match DESC feed order.
	for i := len(dd.stRows) - 1; i >= 0; i-- {
		st := dd.stRows[i]
		settledCPs := settledCPByStUser[st.ID]
		callerInvolved := st.FromUserID == caller.ID || st.ToUserID == caller.ID
		if callerInvolved {
			if _, ok := settledCPs[caller.ID]; ok {
				continue
			}
		} else {
			fromCP, fromSettled := settledCPs[st.FromUserID]
			toCP, toSettled := settledCPs[st.ToUserID]
			if fromSettled && toSettled {
				settledDate := fromCP.SettledDate
				if toCP.SettledDate > settledDate {
					settledDate = toCP.SettledDate
				}
				settledNonCallerSts = append(settledNonCallerSts, settledNonCallerSt{
					st:          st,
					settledDate: settledDate,
				})
				continue
			}
		}
		if st.FromUserID == caller.ID {
			cycleNet.Add(cycleNet, big.NewInt(st.AmountMinor))
		} else if st.ToUserID == caller.ID {
			cycleNet.Sub(cycleNet, big.NewInt(st.AmountMinor))
		}
		if qLower != "" {
			fromName := members.Names[st.FromUserID]
			toName := members.Names[st.ToUserID]
			if !matchesSettlementQuery(qLower, fromName, toName, st.Method, st.Note, st.AmountMinor, st.Currency, st.OriginalAmountMinor, st.OriginalCurrency) {
				continue
			}
		}
		openSettlements = append(openSettlements, settlementToDTO(st, members.Names, caller.ID))
	}

	settledNonCallerStCount := 0
	if normTag == "" && filterCategory == "" {
		for _, sc := range settledNonCallerSts {
			fromName := members.Names[sc.st.FromUserID]
			toName := members.Names[sc.st.ToUserID]
			if !matchesSettlementQuery(qLower, fromName, toName, sc.st.Method, sc.st.Note, sc.st.AmountMinor, sc.st.Currency, sc.st.OriginalAmountMinor, sc.st.OriginalCurrency) {
				continue
			}
			settledNonCallerStCount++
		}
	}

	ledgerView, chronoLimit, chronoCursor, err := parseLedgerViewAndChronologicalParams(in)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	isChronological := ledgerView == "chronological"

	settledCyclesLimit, settledItemsLimit, settledCursor, err := parseSettledPaginationParams(in)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}

	settledItems := []SettledItemDTO{}
	settledRefunds := []SettledRefundDTO{}
	settledSettlements := []SettledSettlementDTO{}
	settledAdjustments := []AdjustmentDTO{}
	var settledHasMore bool
	var settledNextCursor string
	var settledCycles []SettledCyclePageInfoDTO
	var chronoTotalCount int
	var chronoHasMore bool
	var chronoNextCursor string
	if in.IncludeSettled || isChronological {
		if normTag == "" && filterCategory == "" {
			settledStRows, err := q.ListSettledSettlementsForUser(ctx, sqlc.ListSettledSettlementsForUserParams{
				GroupID: group.ID,
				UserID:  caller.ID,
			})
			if err != nil {
				log.Printf("ledger load settled settlements failed: %v", err)
				return nil, huma.Error500InternalServerError("failed to load settled settlements")
			}
			for _, st := range settledStRows {
				fromName := members.Names[st.FromUserID]
				toName := members.Names[st.ToUserID]
				if !matchesSettlementQuery(qLower, fromName, toName, st.Method, st.Note, st.AmountMinor, st.Currency, st.OriginalAmountMinor, st.OriginalCurrency) {
					continue
				}
				origAmt, origCurr, fxRate, fxRateDate, fxSource := fxFieldsFromSQL(
					st.OriginalAmountMinor, st.OriginalCurrency, st.FxRate, st.FxRateDate, st.FxSource,
				)
				stCurrency := strings.TrimSpace(st.Currency)
				if stCurrency == "" {
					stCurrency = ledger.DefaultCurrency
				}
				settledSettlements = append(settledSettlements, SettledSettlementDTO{
					ID:                    st.ID,
					GroupID:               st.GroupID,
					FromUserID:            st.FromUserID,
					FromName:              fromName,
					ToUserID:              st.ToUserID,
					ToName:                toName,
					AmountMinor:           st.AmountMinor,
					Currency:              stCurrency,
					OriginalAmountMinor:   origAmt,
					OriginalCurrency:      origCurr,
					FXRate:                fxRate,
					FXRateDate:            fxRateDate,
					FXSource:              fxSource,
					Method:                st.Method,
					Note:                  st.Note,
					SettledDate:           st.SettledDate,
					CallerInvolved:        true,
					CreatedBy:             st.CreatedBy,
					CreatedAt:             st.CreatedAt,
					CheckpointID:          st.UserCheckpointID,
					CheckpointSeq:         int(st.CheckpointSeq),
					CheckpointLabel:       checkpointLabel(int(st.CheckpointSeq)),
					CheckpointSettledDate: st.CheckpointSettledDate,
				})
			}

			for _, sc := range settledNonCallerSts {
				st := sc.st
				fromName := members.Names[st.FromUserID]
				toName := members.Names[st.ToUserID]
				if !matchesSettlementQuery(qLower, fromName, toName, st.Method, st.Note, st.AmountMinor, st.Currency, st.OriginalAmountMinor, st.OriginalCurrency) {
					continue
				}
				origAmt, origCurr, fxRate, fxRateDate, fxSource := fxFieldsFromSQL(
					st.OriginalAmountMinor, st.OriginalCurrency, st.FxRate, st.FxRateDate, st.FxSource,
				)
				stCurrency := strings.TrimSpace(st.Currency)
				if stCurrency == "" {
					stCurrency = ledger.DefaultCurrency
				}
				settledSettlements = append(settledSettlements, SettledSettlementDTO{
					ID:                    st.ID,
					GroupID:               st.GroupID,
					FromUserID:            st.FromUserID,
					FromName:              fromName,
					ToUserID:              st.ToUserID,
					ToName:                toName,
					AmountMinor:           st.AmountMinor,
					Currency:              stCurrency,
					OriginalAmountMinor:   origAmt,
					OriginalCurrency:      origCurr,
					FXRate:                fxRate,
					FXRateDate:            fxRateDate,
					FXSource:              fxSource,
					Method:                st.Method,
					Note:                  st.Note,
					SettledDate:           st.SettledDate,
					CallerInvolved:        false,
					CreatedBy:             st.CreatedBy,
					CreatedAt:             st.CreatedAt,
					CheckpointID:          "",
					CheckpointSeq:         0,
					CheckpointLabel:       "",
					CheckpointSettledDate: sc.settledDate,
				})
			}
		}

		settledAdjRows, err := q.ListSettledAdjustmentsForUser(ctx, sqlc.ListSettledAdjustmentsForUserParams{
			GroupID:        group.ID,
			AffectedUserID: caller.ID,
		})
		if err != nil {
			log.Printf("ledger load settled adjustments failed: %v", err)
			return nil, huma.Error500InternalServerError("failed to load settled adjustments")
		}
		for _, adj := range settledAdjRows {
			exp := expByID[adj.ExpenseID]
			expAlloc := allocateExpenseCategoriesWithLog(exp, itemsByExp[exp.ID], canonicalCat)
			if !matchesAnyCategorySlice(expAlloc, filterCategory) {
				continue
			}
			tags := parseTagsJSON(exp.TagsJson)
			if !matchesTagFilter(tags, normTag) {
				continue
			}
			if qLower != "" {
				fields := append([]string{exp.Payee, exp.Description, adj.Summary}, commentsByExp[exp.ID]...)
				fields = appendAmountSearchCandidates(fields, adj.UpdatedTotalMinor, exp.Currency)
				fields = appendAmountSearchCandidates(fields, adj.BaselineTotalMinor, exp.Currency)
				fields = appendAmountSearchCandidates(fields, adj.DeltaMinor, exp.Currency)
				fields = appendOptionalFXAmountCandidates(fields, exp.OriginalAmountMinor, exp.OriginalCurrency)
				if !matchesQueryFilter(qLower, fields...) {
					continue
				}
			}
			settledAdjustments = append(settledAdjustments, adjustmentToDTO(adj, exp, cpByID, members.Names))
		}

		for _, sn := range latestSnaps {
			exp, hasLive := expByID[sn.ExpenseID]
			payee, description, icon, expenseDate := resolveSettledExpenseMeta(sn, exp, hasLive)
			snapCat := strings.TrimSpace(exp.Category)
			if snapCat == "" {
				snapCat = strings.TrimSpace(sn.Category)
			}
			snapCat = canonicalCat(snapCat)
			expAlloc := map[string]int64{snapCat: sn.TotalMinor}
			if hasLive && len(itemsByExp[sn.ExpenseID]) > 0 {
				if exp.AmountMinor == sn.TotalMinor {
					expAlloc = allocateExpenseCategoriesWithLog(exp, itemsByExp[sn.ExpenseID], canonicalCat)
				} else if sn.TotalMinor > 0 {
					liveAlloc := allocateExpenseCategoriesWithLog(exp, itemsByExp[sn.ExpenseID], canonicalCat)
					if len(liveAlloc) > 1 {
						if scaled, allocErr := ledger.AllocateExactWeights(sn.TotalMinor, liveAlloc); allocErr == nil {
							expAlloc = scaled
						}
					}
				}
			}
			if !matchesAnyCategorySlice(expAlloc, filterCategory) {
				continue
			}
			tags := parseTagsJSON(exp.TagsJson)
			if !matchesTagFilter(tags, normTag) {
				continue
			}
			if qLower != "" {
				fields := append([]string{payee, description, snapCat}, commentsByExp[sn.ExpenseID]...)
				for sliceCat := range expAlloc {
					if !strings.EqualFold(sliceCat, snapCat) {
						fields = append(fields, sliceCat)
					}
				}
				fields = appendAmountSearchCandidates(fields, sn.TotalMinor, exp.Currency)
				fields = appendOptionalFXAmountCandidates(fields, exp.OriginalAmountMinor, exp.OriginalCurrency)
				if !matchesQueryFilter(qLower, fields...) {
					continue
				}
			}

			var adjDelta, adjTotal int64
			var removed bool
			if exp.DeletedAt.Valid {
				adjTotal = 0
				adjDelta = -sn.TotalMinor
				removed = sn.TotalMinor > 0
			} else {
				adjTotal = exp.AmountMinor
				adjDelta = exp.AmountMinor - sn.TotalMinor
			}

			cp := cpByID[sn.UserCheckpointID]
			settledItems = append(settledItems, SettledItemDTO{
				SnapshotID:         sn.ID,
				ExpenseID:          sn.ExpenseID,
				CheckpointID:       sn.UserCheckpointID,
				CheckpointSeq:      int(cp.Seq),
				CheckpointLabel:    checkpointLabel(int(cp.Seq)),
				SettledDate:        cp.SettledDate,
				Payee:              payee,
				Description:        description,
				Icon:               icon,
				Category:           snapCat,
				CategoryBreakdown:  categorySlicesToDTO(expAlloc, snapCat),
				Tags:               tags,
				ExpenseDate:        expenseDate,
				TotalMinor:         sn.TotalMinor,
				PaidByUserID:       sn.PaidByUserID,
				PaidByName:         members.Names[sn.PaidByUserID],
				SplitMode:          exp.SplitMode,
				OwedMinor:          sn.OwedMinor,
				CallerInvolved:     true,
				UserNetMinor:       sn.UserNetMinor,
				AdjustedDeltaMinor: adjDelta,
				AdjustedTotalMinor: adjTotal,
				RemovedAboveLine:   removed,
				OpenAdjustmentID:   openAdjByExp[sn.ExpenseID],
				CommentCount:       commentCounts[sn.ExpenseID],
				Reactions:          groupReactions(expReactions[sn.ExpenseID], members.Names, caller.ID),
				Splits:             parseSplitsJSON(sn.SplitsJson),
				CreatedAt:          firstNonEmpty(exp.CreatedAt, sn.CreatedAt),
			})
		}

		for _, sc := range settledNonCallerExps {
			exp := sc.exp
			sn := sc.sn
			payee, description, icon, expenseDate := resolveSettledExpenseMeta(sn, exp, true)
			snapCat := strings.TrimSpace(exp.Category)
			if snapCat == "" {
				snapCat = strings.TrimSpace(sn.Category)
			}
			snapCat = canonicalCat(snapCat)
			expAlloc := map[string]int64{snapCat: sn.TotalMinor}
			if len(itemsByExp[sn.ExpenseID]) > 0 {
				if exp.AmountMinor == sn.TotalMinor {
					expAlloc = allocateExpenseCategoriesWithLog(exp, itemsByExp[sn.ExpenseID], canonicalCat)
				} else if sn.TotalMinor > 0 {
					liveAlloc := allocateExpenseCategoriesWithLog(exp, itemsByExp[sn.ExpenseID], canonicalCat)
					if len(liveAlloc) > 1 {
						if scaled, allocErr := ledger.AllocateExactWeights(sn.TotalMinor, liveAlloc); allocErr == nil {
							expAlloc = scaled
						}
					}
				}
			}
			if !matchesAnyCategorySlice(expAlloc, filterCategory) {
				continue
			}
			tags := parseTagsJSON(exp.TagsJson)
			if !matchesTagFilter(tags, normTag) {
				continue
			}
			if qLower != "" {
				fields := append([]string{payee, description, snapCat}, commentsByExp[sn.ExpenseID]...)
				for sliceCat := range expAlloc {
					if !strings.EqualFold(sliceCat, snapCat) {
						fields = append(fields, sliceCat)
					}
				}
				fields = appendAmountSearchCandidates(fields, sn.TotalMinor, exp.Currency)
				fields = appendOptionalFXAmountCandidates(fields, exp.OriginalAmountMinor, exp.OriginalCurrency)
				if !matchesQueryFilter(qLower, fields...) {
					continue
				}
			}

			var adjDelta, adjTotal int64
			var removed bool
			if exp.DeletedAt.Valid {
				adjTotal = 0
				adjDelta = -sn.TotalMinor
				removed = sn.TotalMinor > 0
			} else {
				adjTotal = exp.AmountMinor
				adjDelta = exp.AmountMinor - sn.TotalMinor
			}

			settledItems = append(settledItems, SettledItemDTO{
				SnapshotID:         sn.ID,
				ExpenseID:          sn.ExpenseID,
				CheckpointID:       "",
				CheckpointSeq:      0,
				CheckpointLabel:    "",
				SettledDate:        sc.cp.SettledDate,
				Payee:              payee,
				Description:        description,
				Icon:               icon,
				Category:           snapCat,
				CategoryBreakdown:  categorySlicesToDTO(expAlloc, snapCat),
				Tags:               tags,
				ExpenseDate:        expenseDate,
				TotalMinor:         sn.TotalMinor,
				PaidByUserID:       sn.PaidByUserID,
				PaidByName:         members.Names[sn.PaidByUserID],
				SplitMode:          exp.SplitMode,
				OwedMinor:          0,
				CallerInvolved:     false,
				UserNetMinor:       0,
				AdjustedDeltaMinor: adjDelta,
				AdjustedTotalMinor: adjTotal,
				RemovedAboveLine:   removed,
				CommentCount:       commentCounts[sn.ExpenseID],
				Reactions:          groupReactions(expReactions[sn.ExpenseID], members.Names, caller.ID),
				Splits:             parseSplitsJSON(sn.SplitsJson),
				CreatedAt:          firstNonEmpty(exp.CreatedAt, sn.CreatedAt),
			})
		}

		for _, rs := range latestRefundSnaps {
			parent := expByID[rs.ExpenseID]
			ref, hasLive := refundByID[rs.RefundID]
			var domR ledger.Refund
			if hasLive {
				domR = refundModelToDomain(ref)
				domR.AmountMinor = rs.AmountMinor
			} else {
				domR = ledger.Refund{ID: rs.RefundID, ExpenseID: rs.ExpenseID, AmountMinor: rs.AmountMinor}
			}
			rAlloc := ledger.AllocateRefundCategories(
				parent.Category,
				parent.AmountMinor,
				expenseItemsSQLToDomain(itemsByExp[rs.ExpenseID]),
				parent.TaxMinor,
				parent.TipMinor,
				domR,
				canonicalCat,
			)
			if !matchesAnyCategorySlice(rAlloc, filterCategory) {
				continue
			}
			tags := parseTagsJSON(parent.TagsJson)
			if !matchesTagFilter(tags, normTag) {
				continue
			}
			description, refundDate := resolveSettledRefundMeta(rs, ref, hasLive)
			if qLower != "" {
				refCurr := strings.TrimSpace(ref.Currency)
				if refCurr == "" {
					refCurr = parent.Currency
				}
				fields := []string{description, ref.Note, parent.Payee, parent.Description}
				fields = appendAmountSearchCandidates(fields, rs.AmountMinor, refCurr)
				if !matchesQueryFilter(qLower, fields...) {
					continue
				}
			}
			cp := cpByID[rs.UserCheckpointID]
			settledRefunds = append(settledRefunds, SettledRefundDTO{
				SnapshotID:       rs.ID,
				RefundID:         rs.RefundID,
				ExpenseID:        rs.ExpenseID,
				CheckpointID:     rs.UserCheckpointID,
				CheckpointSeq:    int(cp.Seq),
				CheckpointLabel:  checkpointLabel(int(cp.Seq)),
				SettledDate:      cp.SettledDate,
				Description:      description,
				RefundDate:       refundDate,
				AmountMinor:      rs.AmountMinor,
				ReceivedByUserID: rs.ReceivedByUserID,
				ReceivedByName:   members.Names[rs.ReceivedByUserID],
				CreditedMinor:    rs.CreditedMinor,
				CallerInvolved:   true,
				UserNetMinor:     rs.UserNetMinor,
				CreditedByUser:   parseSplitsJSON(rs.SplitsJson),
				CreatedAt:        firstNonEmpty(ref.CreatedAt, rs.CreatedAt),
			})
		}

		for _, sc := range settledNonCallerRefunds {
			rs := sc.rs
			parent := expByID[rs.ExpenseID]
			domR := refundModelToDomain(sc.r)
			domR.AmountMinor = rs.AmountMinor
			rAlloc := ledger.AllocateRefundCategories(
				parent.Category,
				parent.AmountMinor,
				expenseItemsSQLToDomain(itemsByExp[rs.ExpenseID]),
				parent.TaxMinor,
				parent.TipMinor,
				domR,
				canonicalCat,
			)
			if !matchesAnyCategorySlice(rAlloc, filterCategory) {
				continue
			}
			tags := parseTagsJSON(parent.TagsJson)
			if !matchesTagFilter(tags, normTag) {
				continue
			}
			description, refundDate := resolveSettledRefundMeta(rs, sc.r, true)
			if qLower != "" {
				refCurr := strings.TrimSpace(sc.r.Currency)
				if refCurr == "" {
					refCurr = parent.Currency
				}
				fields := []string{description, sc.r.Note, parent.Payee, parent.Description}
				fields = appendAmountSearchCandidates(fields, rs.AmountMinor, refCurr)
				if !matchesQueryFilter(qLower, fields...) {
					continue
				}
			}
			settledRefunds = append(settledRefunds, SettledRefundDTO{
				SnapshotID:       rs.ID,
				RefundID:         rs.RefundID,
				ExpenseID:        rs.ExpenseID,
				CheckpointID:     "",
				CheckpointSeq:    0,
				CheckpointLabel:  "",
				SettledDate:      sc.cp.SettledDate,
				Description:      description,
				RefundDate:       refundDate,
				AmountMinor:      rs.AmountMinor,
				ReceivedByUserID: rs.ReceivedByUserID,
				ReceivedByName:   members.Names[rs.ReceivedByUserID],
				CreditedMinor:    0,
				CallerInvolved:   false,
				UserNetMinor:     0,
				CreditedByUser:   parseSplitsJSON(rs.SplitsJson),
				CreatedAt:        firstNonEmpty(sc.r.CreatedAt, rs.CreatedAt),
			})
		}

		if isChronological {
			cPage := paginateChronologicalLedger(
				openExpenses,
				openRefunds,
				openAdjustments,
				openSettlements,
				settledItems,
				settledRefunds,
				settledSettlements,
				settledAdjustments,
				chronoLimit,
				chronoCursor,
			)
			openExpenses = cPage.openExpenses
			openRefunds = cPage.openRefunds
			openAdjustments = cPage.openAdjustments
			openSettlements = cPage.openSettlements
			settledItems = cPage.settledItems
			settledRefunds = cPage.settledRefunds
			settledSettlements = cPage.settledSettlements
			settledAdjustments = cPage.settledAdjustments
			chronoTotalCount = cPage.totalCount
			chronoHasMore = cPage.hasMore
			chronoNextCursor = cPage.nextCursor
		} else {
			page := paginateSettledLedger(
				checkpoints,
				settledItems,
				settledRefunds,
				settledSettlements,
				settledAdjustments,
				settledCyclesLimit,
				settledItemsLimit,
				settledCursor,
			)
			settledItems = page.items
			settledRefunds = page.refunds
			settledSettlements = page.settlements
			settledAdjustments = page.adjustments
			settledHasMore = page.hasMore
			settledNextCursor = page.nextCursor
			settledCycles = page.cycles
		}
	}

	asOf, err := resolveAsOfDate(in.AsOf)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	dueRecurringRows, err := q.ListDueRecurringRules(ctx, sqlc.ListDueRecurringRulesParams{
		GroupID:     group.ID,
		NextRunDate: asOf,
	})
	if err != nil {
		log.Printf("ledger load due recurring rules failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load due recurring bills")
	}
	dueCounts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
	if err != nil {
		log.Printf("ledger load recurring instance counts failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load recurring bill counts")
	}
	dueRecurring := make([]RecurringRuleDTO, 0, len(dueRecurringRows))
	for _, rr := range dueRecurringRows {
		if !matchesCategoryFilter(rr.Category, filterCategory) {
			continue
		}
		tags := parseTagsJSON(rr.TagsJson)
		if !matchesTagFilter(tags, normTag) {
			continue
		}
		if qLower != "" && !matchesQueryFilter(qLower, rr.Payee, rr.Description) {
			continue
		}
		dto := recurringRuleToDTO(rr, members.Names, asOf)
		dto.InstanceCount = dueCounts[rr.ID]
		dueRecurring = append(dueRecurring, dto)
	}

	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}
	return &getLedgerOutput{
		Body: LedgerResponse{
			GroupID:                 group.ID,
			Currency:                groupCurr,
			View:                    ledgerView,
			YourBalanceMinor:        balances[caller.ID],
			OpenCycleNetMinor:       cycleNet.Int64(),
			SimplifyDebts:           group.SimplifyDebts == 1,
			Balances:                balDTOs,
			SimplifiedTransfers:     transferDTOs,
			LatestCheckpoint:        latestCP,
			DueRecurring:            dueRecurring,
			OpenExpenses:            openExpenses,
			OpenRefunds:             openRefunds,
			OpenAdjustments:         openAdjustments,
			OpenSettlements:         openSettlements,
			Checkpoints:             checkpoints,
			SettledCount:            len(latestSnaps) + len(latestRefundSnaps) + len(settledNonCallerExps) + len(settledNonCallerRefunds) + settledNonCallerStCount,
			SettledHasMore:          settledHasMore,
			SettledNextCursor:       settledNextCursor,
			SettledCycles:           settledCycles,
			ChronologicalTotalCount: chronoTotalCount,
			ChronologicalHasMore:    chronoHasMore,
			ChronologicalNextCursor: chronoNextCursor,
			SettledItems:            settledItems,
			SettledRefunds:          settledRefunds,
			SettledSettlements:      settledSettlements,
			SettledAdjustments:      settledAdjustments,
		},
	}, nil
}

type createSettlementTxResult struct {
	Settlement          SettlementDTO
	NewCheckpoints      []UserCheckpointDTO
	Balances            []MemberBalanceDTO
	SimplifiedTransfers []TransferSuggestionDTO
	PushBody            string
}

func firstNonEmpty(primary, fallback string) string {
	if s := strings.TrimSpace(primary); s != "" {
		return s
	}
	return fallback
}

func resolveSettledExpenseMeta(sn sqlc.ExpenseUserSnapshot, exp sqlc.Expense, hasLive bool) (payee, description, icon, expenseDate string) {
	if hasLive {
		return exp.Payee, exp.Description, exp.Icon, firstNonEmpty(exp.ExpenseDate, sn.ExpenseDate)
	}
	return sn.Payee, sn.Description, sn.Icon, sn.ExpenseDate
}

func resolveSettledRefundMeta(rs sqlc.RefundUserSnapshot, ref sqlc.Refund, hasLive bool) (description, refundDate string) {
	if hasLive {
		return firstNonEmpty(ref.Description, rs.Description), firstNonEmpty(ref.RefundDate, rs.RefundDate)
	}
	return rs.Description, rs.RefundDate
}

func (s *server) createSettlementTx(
	ctx context.Context,
	q *sqlc.Queries,
	caller *sqlc.User,
	group sqlc.Group,
	members groupMembersData,
	fromID, toID string,
	amountMinor int64,
	method, note, settledDate, createdAt, now string,
	fxRes *resolvedFX,
	skipActivityLog bool,
) (createSettlementTxResult, error) {
	st, err := q.CreateSettlement(ctx, sqlc.CreateSettlementParams{
		ID:          db.NewID(),
		GroupID:     group.ID,
		FromUserID:  fromID,
		ToUserID:    toID,
		AmountMinor: amountMinor,
		Method:      method,
		Note:        note,
		SettledDate: settledDate,
		CreatedBy:   caller.ID,
		CreatedAt:   firstNonEmpty(createdAt, now),
	})
	if err != nil {
		return createSettlementTxResult{}, err
	}
	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}
	if fxRes != nil {
		origAmt, origCurr, fxRate, fxRateDate, fxSource := fxRes.dbColumns()
		st, err = q.SetSettlementFX(ctx, sqlc.SetSettlementFXParams{
			Currency:            fxRes.canonicalCurrency,
			OriginalAmountMinor: origAmt,
			OriginalCurrency:    origCurr,
			FxRate:              fxRate,
			FxRateDate:          fxRateDate,
			FxSource:            fxSource,
			ID:                  st.ID,
			GroupID:             group.ID,
		})
		if err != nil {
			return createSettlementTxResult{}, err
		}
	} else if groupCurr != st.Currency {
		st, err = q.SetSettlementFX(ctx, sqlc.SetSettlementFXParams{
			Currency: groupCurr,
			FxSource: "",
			ID:       st.ID,
			GroupID:  group.ID,
		})
		if err != nil {
			return createSettlementTxResult{}, err
		}
	}

	dd, err := loadGroupDomainData(ctx, q, group.ID)
	if err != nil {
		return createSettlementTxResult{}, err
	}
	balances := ledger.ComputeLifetimeBalancesWithRefunds(members.IDs, dd.domainExps, dd.domainRefunds, dd.domainSts)
	balDTOs, transferDTOs := buildBalanceAndTransferDTOs(members, balances)

	createdSt := settlementToDTO(st, members.Names, caller.ID)

	involved := []string{fromID, toID}
	slices.Sort(involved)

	newCheckpoints := []UserCheckpointDTO{}
	for _, uid := range involved {
		if balances[uid] != 0 {
			continue
		}
		cp, err := s.stampCheckpointTx(ctx, q, group.ID, uid, st.ID, settledDate, now)
		if err != nil {
			return createSettlementTxResult{}, err
		}
		stCopy := createdSt
		cpDTO := checkpointToDTO(cp)
		cpDTO.Settlement = &stCopy
		newCheckpoints = append(newCheckpoints, cpDTO)
	}

	summary := fmt.Sprintf("%s paid %s %s via %s",
		members.Names[fromID], members.Names[toID], ledger.FormatMinorCurrency(st.AmountMinor, st.Currency), st.Method)
	pushBody := summary
	if len(newCheckpoints) > 0 {
		pushBody = fmt.Sprintf("%s — Settlement Line checkpoint stamped", summary)
	}
	sortedCheckpoints := slices.Clone(newCheckpoints)
	slices.SortFunc(sortedCheckpoints, func(a, b UserCheckpointDTO) int {
		na := strings.ToLower(memberDisplayName(members.Names, a.UserID))
		nb := strings.ToLower(memberDisplayName(members.Names, b.UserID))
		if na != nb {
			return strings.Compare(na, nb)
		}
		return strings.Compare(a.UserID, b.UserID)
	})
	var cpLabels []string
	for _, cp := range sortedCheckpoints {
		cpLabels = append(cpLabels, fmt.Sprintf("%s: %s", memberDisplayName(members.Names, cp.UserID), cp.Label))
	}
	auditAfter := struct {
		SettlementID string   `json:"settlement_id"`
		FromUserID   string   `json:"from_user_id"`
		FromName     string   `json:"from_name"`
		ToUserID     string   `json:"to_user_id"`
		ToName       string   `json:"to_name"`
		AmountMinor  int64    `json:"amount_minor"`
		Method       string   `json:"method"`
		SettledDate  string   `json:"settled_date"`
		Note         string   `json:"note,omitempty"`
		Checkpoints  []string `json:"checkpoints,omitempty"`
	}{
		SettlementID: st.ID,
		FromUserID:   st.FromUserID,
		FromName:     members.Names[st.FromUserID],
		ToUserID:     st.ToUserID,
		ToName:       members.Names[st.ToUserID],
		AmountMinor:  st.AmountMinor,
		Method:       st.Method,
		SettledDate:  st.SettledDate,
		Note:         st.Note,
		Checkpoints:  cpLabels,
	}
	if !skipActivityLog {
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "settlement",
			EntityID:    st.ID,
			Action:      "settled",
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{String: marshalJSONString(auditAfter, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return createSettlementTxResult{}, err
		}
	}
	return createSettlementTxResult{
		Settlement:          createdSt,
		NewCheckpoints:      newCheckpoints,
		Balances:            balDTOs,
		SimplifiedTransfers: transferDTOs,
		PushBody:            pushBody,
	}, nil
}

func (s *server) handleCreateSettlement(ctx context.Context, in *createSettlementInput) (*createSettlementOutput, error) {
	_, preGroup, err := s.requireGroupMember(ctx, in.GroupID)
	if err != nil {
		return nil, err
	}

	fromID := strings.TrimSpace(in.Body.FromUserID)
	toID := strings.TrimSpace(in.Body.ToUserID)
	if fromID == toID {
		return nil, huma.Error422UnprocessableEntity("from_user_id and to_user_id must differ")
	}
	if in.Body.AmountMinor <= 0 || in.Body.AmountMinor > ledger.MaxLedgerAmountMinor {
		return nil, huma.Error422UnprocessableEntity("amount_minor must be positive and within ledger bounds")
	}
	settledDate, err := validateISODate(in.Body.SettledDate)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	groupCurrency := strings.TrimSpace(preGroup.Currency)
	if groupCurrency == "" {
		groupCurrency = ledger.DefaultCurrency
	}
	inputCurrency, err := validateCurrencyPtr(in.Body.Currency, groupCurrency)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	method := strings.TrimSpace(in.Body.Method)
	if method == "venmo" && (groupCurrency != ledger.DefaultCurrency || inputCurrency != ledger.DefaultCurrency) {
		return nil, huma.Error422UnprocessableEntity("Venmo settlements are only supported in USD for USD groups")
	}
	note := strings.TrimSpace(in.Body.Note)

	// Resolve FX rate strictly BEFORE opening SQLite write lock.
	fxRes, err := s.resolveFXInput(ctx, inputCurrency, groupCurrency, settledDate, in.Body.AmountMinor, in.Body.FXRate, in.Body.FXRateDate)
	if err != nil {
		return nil, err
	}

	var (
		res       createSettlementTxResult
		actorID   string
		groupName string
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
		if txGroupCurr != fxRes.canonicalCurrency {
			return huma.Error409Conflict("group currency changed while recording settlement; please retry")
		}
		if method == "venmo" && (txGroupCurr != ledger.DefaultCurrency || inputCurrency != ledger.DefaultCurrency) {
			return huma.Error422UnprocessableEntity("Venmo settlements are only supported in USD for USD groups")
		}
		actorID = caller.ID
		groupName = group.Name
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		if _, ok := members.Set[fromID]; !ok {
			return huma.Error422UnprocessableEntity("from_user_id must be a group member")
		}
		if _, ok := members.Set[toID]; !ok {
			return huma.Error422UnprocessableEntity("to_user_id must be a group member")
		}

		now := db.NowRFC3339()
		res, err = s.createSettlementTx(ctx, q, caller, group, members, fromID, toID, fxRes.canonicalAmountMinor, method, note, settledDate, now, now, &fxRes, false)
		return err
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("create settlement failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to record settlement")
	}

	s.notifyGroupChanged(in.GroupID)
	settlementMsg := push.Message{
		Title: groupName,
		Body:  res.PushBody,
		URL:   groupLedgerURL(in.GroupID),
		Tag:   "settlement-" + res.Settlement.ID,
	}
	if len(res.NewCheckpoints) > 0 {
		// Checkpoint detail endpoints are strictly owner-only (403 for other members),
		// so resolve each recipient's URL to their own newly closed checkpoint or the ledger.
		cpByUser := make(map[string]string, len(res.NewCheckpoints))
		for _, cp := range res.NewCheckpoints {
			cpByUser[cp.UserID] = cp.ID
		}
		s.notifyGroupWithURLImmediate(ctx, in.GroupID, actorID, settlementMsg, func(userID string) string {
			if cpID, ok := cpByUser[userID]; ok {
				return settlementURL(in.GroupID, cpID)
			}
			return groupLedgerURL(in.GroupID)
		})
	} else {
		s.notifyGroupImmediate(ctx, in.GroupID, actorID, settlementMsg)
	}

	out := &createSettlementOutput{}
	out.Body.Settlement = res.Settlement
	out.Body.NewCheckpoints = res.NewCheckpoints
	out.Body.Balances = res.Balances
	out.Body.SimplifiedTransfers = res.SimplifiedTransfers
	return out, nil
}

func computePairwiseOwed(callerID, toUserID string, exps []ledger.Expense, refunds []ledger.Refund, sts []ledger.Settlement) int64 {
	var net int64 // positive means caller owes toUser
	for _, exp := range exps {
		if exp.Deleted {
			continue
		}
		if exp.PaidByUserID == toUserID {
			net += exp.OwedByUser[callerID]
		} else if exp.PaidByUserID == callerID {
			net -= exp.OwedByUser[toUserID]
		}
	}
	for _, r := range refunds {
		if r.Deleted || r.Status == ledger.RefundPending {
			continue
		}
		if r.ReceivedByUserID == toUserID {
			net -= r.CreditedByUser[callerID]
		} else if r.ReceivedByUserID == callerID {
			net += r.CreditedByUser[toUserID]
		}
	}
	for _, st := range sts {
		if st.FromUserID == callerID && st.ToUserID == toUserID {
			net -= st.AmountMinor
		} else if st.FromUserID == toUserID && st.ToUserID == callerID {
			net += st.AmountMinor
		}
	}
	return net
}

func (s *server) handleGetVenmoLink(ctx context.Context, in *venmoLinkInput) (*venmoLinkOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	toUserID := strings.TrimSpace(in.ToUserID)
	if toUserID == "" {
		return nil, huma.Error422UnprocessableEntity("to_user_id is required")
	}
	if in.AmountMinor < 0 || in.AmountMinor > ledger.MaxLedgerAmountMinor {
		return nil, huma.Error422UnprocessableEntity("amount_minor must be non-negative and within ledger bounds")
	}

	out := &venmoLinkOutput{}
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		groupCurr := strings.TrimSpace(group.Currency)
		if groupCurr == "" {
			groupCurr = ledger.DefaultCurrency
		}
		if groupCurr != ledger.DefaultCurrency {
			return huma.Error422UnprocessableEntity("Venmo deep links are only supported for USD groups")
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		toUser, ok := members.ByID[toUserID]
		if !ok {
			return huma.Error422UnprocessableEntity("to_user_id must be a group member")
		}
		if strings.TrimSpace(toUser.VenmoHandle) == "" {
			return huma.Error422UnprocessableEntity("recipient has no Venmo handle configured")
		}

		amountMinor := in.AmountMinor
		if amountMinor == 0 {
			dd, err := loadGroupDomainData(ctx, q, group.ID)
			if err != nil {
				return err
			}
			if group.SimplifyDebts == 1 {
				balances := ledger.ComputeLifetimeBalancesWithRefunds(members.IDs, dd.domainExps, dd.domainRefunds, dd.domainSts)
				for _, tr := range ledger.SimplifyDebts(balances) {
					if tr.FromUserID == caller.ID && tr.ToUserID == toUserID {
						amountMinor = tr.AmountMinor
						break
					}
				}
			} else {
				amountMinor = computePairwiseOwed(caller.ID, toUserID, dd.domainExps, dd.domainRefunds, dd.domainSts)
			}
			if amountMinor <= 0 {
				return huma.Error422UnprocessableEntity("no balance owed to this member")
			}
		}

		links, err := ledger.BuildVenmoLinks(toUser.VenmoHandle, amountMinor, in.Note)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		out.Body.Handle = links.Handle
		out.Body.RecipientName = toUser.Name
		out.Body.AmountMinor = amountMinor
		out.Body.AmountFormatted = links.AmountFormatted
		out.Body.Note = links.Note
		out.Body.MobileDeepLink = links.MobileDeepLink
		out.Body.DesktopURL = links.DesktopURL
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("get venmo link failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to generate Venmo link")
	}
	return out, nil
}

const (
	defaultSettledCyclesLimit = 5
	maxSettledCyclesLimit     = 20
	defaultSettledItemsLimit  = 100
	maxSettledItemsLimit      = 300

	defaultActivityLimit = 50
	maxActivityLimit     = 200
)

type settledLedgerCursor struct {
	BeforeSeq    *int `json:"before_seq,omitempty"`
	WithinSeq    *int `json:"within_seq,omitempty"`
	WithinOffset int  `json:"within_offset,omitempty"`
	OrphanOffset *int `json:"orphan_offset,omitempty"`
}

func encodeSettledCursor(c settledLedgerCursor) string {
	raw, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeSettledCursor(raw string) (settledLedgerCursor, error) {
	var c settledLedgerCursor
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return c, errors.New("invalid settled_cursor")
	}
	dec := json.NewDecoder(bytes.NewReader(decoded))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, errors.New("invalid settled_cursor")
	}
	if c.BeforeSeq != nil && *c.BeforeSeq < 0 {
		return c, errors.New("invalid settled_cursor before_seq")
	}
	if c.WithinSeq != nil && *c.WithinSeq < 0 {
		return c, errors.New("invalid settled_cursor within_seq")
	}
	if c.WithinOffset < 0 {
		return c, errors.New("invalid settled_cursor within_offset")
	}
	if c.OrphanOffset != nil && *c.OrphanOffset < 0 {
		return c, errors.New("invalid settled_cursor orphan_offset")
	}
	if c.WithinSeq == nil && c.WithinOffset > 0 {
		return c, errors.New("invalid settled_cursor within_offset without within_seq")
	}
	return c, nil
}

func parseSettledPaginationParams(in *getLedgerInput) (cyclesLimit, itemsLimit int, cursor settledLedgerCursor, err error) {
	cyclesLimit = in.SettledCyclesLimit
	if cyclesLimit == 0 {
		cyclesLimit = defaultSettledCyclesLimit
	} else if cyclesLimit < 0 || cyclesLimit > maxSettledCyclesLimit {
		return 0, 0, cursor, fmt.Errorf("settled_cycles_limit must be between 1 and %d", maxSettledCyclesLimit)
	}

	itemsLimit = in.SettledItemsLimit
	if itemsLimit == 0 {
		itemsLimit = defaultSettledItemsLimit
	} else if itemsLimit < 0 || itemsLimit > maxSettledItemsLimit {
		return 0, 0, cursor, fmt.Errorf("settled_items_limit must be between 1 and %d", maxSettledItemsLimit)
	}

	if in.SettledBeforeSeq < 0 {
		return 0, 0, cursor, errors.New("settled_before_seq must be non-negative")
	}

	trimmedCursor := strings.TrimSpace(in.SettledCursor)
	if trimmedCursor != "" && in.SettledBeforeSeq > 0 {
		return 0, 0, cursor, errors.New("cannot specify both settled_cursor and settled_before_seq")
	}
	if trimmedCursor != "" {
		cursor, err = decodeSettledCursor(trimmedCursor)
		if err != nil {
			return 0, 0, cursor, err
		}
	} else if in.SettledBeforeSeq > 0 {
		seq := in.SettledBeforeSeq
		cursor.BeforeSeq = &seq
	}
	return cyclesLimit, itemsLimit, cursor, nil
}

type settledEntryKind uint8

const (
	settledEntryClosingSettlement settledEntryKind = iota
	settledEntryAdjustment
	settledEntryItem
	settledEntryRefund
	settledEntryEarlierSettlement
)

type settledTimelineEntry struct {
	kind      settledEntryKind
	date      string
	createdAt string
	id        string
	itemIdx   int
}

type settledPageResult struct {
	items       []SettledItemDTO
	refunds     []SettledRefundDTO
	settlements []SettledSettlementDTO
	adjustments []AdjustmentDTO
	hasMore     bool
	nextCursor  string
	cycles      []SettledCyclePageInfoDTO
}

func sortSettledTimelineEntries(entries []settledTimelineEntry) {
	slices.SortFunc(entries, func(a, b settledTimelineEntry) int {
		if a.date != b.date {
			return strings.Compare(b.date, a.date)
		}
		if a.createdAt != b.createdAt {
			return strings.Compare(b.createdAt, a.createdAt)
		}
		return strings.Compare(b.id, a.id)
	})
}

func paginateSettledLedger(
	checkpoints []UserCheckpointDTO,
	allItems []SettledItemDTO,
	allRefunds []SettledRefundDTO,
	allSettlements []SettledSettlementDTO,
	allAdjustments []AdjustmentDTO,
	cyclesLimit int,
	itemsLimit int,
	cursor settledLedgerCursor,
) settledPageResult {
	knownCPIDs := make(map[string]UserCheckpointDTO, len(checkpoints))
	for _, cp := range checkpoints {
		knownCPIDs[cp.ID] = cp
	}

	closingStByCP := make(map[string][]settledTimelineEntry)
	earlierStByCP := make(map[string][]settledTimelineEntry)
	var orphanTimeline []settledTimelineEntry
	for idx, st := range allSettlements {
		cp, ok := knownCPIDs[st.CheckpointID]
		if !ok {
			orphanTimeline = append(orphanTimeline, settledTimelineEntry{
				kind:      settledEntryEarlierSettlement,
				date:      st.SettledDate,
				createdAt: st.CreatedAt,
				id:        st.ID,
				itemIdx:   idx,
			})
			continue
		}
		if st.ID == cp.SettlementID {
			closingStByCP[cp.ID] = append(closingStByCP[cp.ID], settledTimelineEntry{
				kind:      settledEntryClosingSettlement,
				date:      st.SettledDate,
				createdAt: st.CreatedAt,
				id:        st.ID,
				itemIdx:   idx,
			})
		} else {
			earlierStByCP[cp.ID] = append(earlierStByCP[cp.ID], settledTimelineEntry{
				kind:      settledEntryEarlierSettlement,
				date:      st.SettledDate,
				createdAt: st.CreatedAt,
				id:        st.ID,
				itemIdx:   idx,
			})
		}
	}

	adjByCP := make(map[string][]settledTimelineEntry)
	var orphanAdjs []settledTimelineEntry
	for idx, adj := range allAdjustments {
		entry := settledTimelineEntry{
			kind:      settledEntryAdjustment,
			date:      adj.SettledDate,
			createdAt: adj.CreatedAt,
			id:        adj.ID,
			itemIdx:   idx,
		}
		if _, ok := knownCPIDs[adj.SettledCheckpointID]; !ok {
			orphanAdjs = append(orphanAdjs, entry)
			continue
		}
		adjByCP[adj.SettledCheckpointID] = append(adjByCP[adj.SettledCheckpointID], entry)
	}

	itemsByCP := make(map[string][]settledTimelineEntry)
	for idx, item := range allItems {
		entry := settledTimelineEntry{
			kind:      settledEntryItem,
			date:      item.ExpenseDate,
			createdAt: item.CreatedAt,
			id:        item.SnapshotID,
			itemIdx:   idx,
		}
		if _, ok := knownCPIDs[item.CheckpointID]; !ok {
			orphanTimeline = append(orphanTimeline, entry)
			continue
		}
		itemsByCP[item.CheckpointID] = append(itemsByCP[item.CheckpointID], entry)
	}

	refundsByCP := make(map[string][]settledTimelineEntry)
	for idx, rf := range allRefunds {
		entry := settledTimelineEntry{
			kind:      settledEntryRefund,
			date:      rf.RefundDate,
			createdAt: rf.CreatedAt,
			id:        rf.SnapshotID,
			itemIdx:   idx,
		}
		if _, ok := knownCPIDs[rf.CheckpointID]; !ok {
			orphanTimeline = append(orphanTimeline, entry)
			continue
		}
		refundsByCP[rf.CheckpointID] = append(refundsByCP[rf.CheckpointID], entry)
	}

	res := settledPageResult{
		items:       []SettledItemDTO{},
		refunds:     []SettledRefundDTO{},
		settlements: []SettledSettlementDTO{},
		adjustments: []AdjustmentDTO{},
	}

	emit := func(e settledTimelineEntry) {
		switch e.kind {
		case settledEntryClosingSettlement, settledEntryEarlierSettlement:
			res.settlements = append(res.settlements, allSettlements[e.itemIdx])
		case settledEntryAdjustment:
			res.adjustments = append(res.adjustments, allAdjustments[e.itemIdx])
		case settledEntryItem:
			res.items = append(res.items, allItems[e.itemIdx])
		case settledEntryRefund:
			res.refunds = append(res.refunds, allRefunds[e.itemIdx])
		}
	}

	itemsEmitted := 0
	cyclesEmitted := 0
	var lastCompletedSeq int
	haveCompletedSeq := false

	// Checkpoints are ordered seq DESC (newest first).
	if cursor.OrphanOffset == nil {
		for _, cp := range checkpoints {
			startOffset := 0
			resumingCycle := false
			if cursor.WithinSeq != nil {
				if cp.Seq > *cursor.WithinSeq {
					continue
				}
				if cp.Seq == *cursor.WithinSeq {
					startOffset = cursor.WithinOffset
					resumingCycle = true
				}
			} else if cursor.BeforeSeq != nil && cp.Seq >= *cursor.BeforeSeq {
				continue
			}

			// Build ordered entries for this cycle:
			// 1. Closing payment pinned first (only on offset 0 so resuming never duplicates it).
			// 2. Settled adjustments (preserving query order).
			// 3. Settled items, refunds, and earlier settlements interleaved chronologically DESC.
			timeline := make([]settledTimelineEntry, 0, len(itemsByCP[cp.ID])+len(refundsByCP[cp.ID])+len(earlierStByCP[cp.ID]))
			timeline = append(timeline, itemsByCP[cp.ID]...)
			timeline = append(timeline, refundsByCP[cp.ID]...)
			timeline = append(timeline, earlierStByCP[cp.ID]...)
			sortSettledTimelineEntries(timeline)

			ordered := make([]settledTimelineEntry, 0, len(closingStByCP[cp.ID])+len(adjByCP[cp.ID])+len(timeline))
			ordered = append(ordered, closingStByCP[cp.ID]...)
			ordered = append(ordered, adjByCP[cp.ID]...)
			ordered = append(ordered, timeline...)

			totalInCycle := len(ordered)
			if totalInCycle == 0 || startOffset >= totalInCycle {
				continue
			}

			remaining := itemsLimit - itemsEmitted
			needCount := totalInCycle - startOffset

			if cyclesEmitted >= cyclesLimit || itemsEmitted >= itemsLimit {
				res.hasMore = true
				if haveCompletedSeq {
					seq := lastCompletedSeq
					res.nextCursor = encodeSettledCursor(settledLedgerCursor{BeforeSeq: &seq})
				} else if cursor.BeforeSeq != nil {
					seq := *cursor.BeforeSeq
					res.nextCursor = encodeSettledCursor(settledLedgerCursor{BeforeSeq: &seq})
				}
				return res
			}

			// Preserve complete cycles when we already emitted at least one cycle on this page.
			if itemsEmitted > 0 && needCount > remaining {
				res.hasMore = true
				seq := lastCompletedSeq
				res.nextCursor = encodeSettledCursor(settledLedgerCursor{BeforeSeq: &seq})
				return res
			}

			take := needCount
			splitCycle := false
			if take > remaining {
				take = remaining
				splitCycle = true
			}
			for _, e := range ordered[startOffset : startOffset+take] {
				emit(e)
			}
			itemsEmitted += take
			cyclesEmitted++
			loadedSoFar := startOffset + take
			res.cycles = append(res.cycles, SettledCyclePageInfoDTO{
				CheckpointID:  cp.ID,
				CheckpointSeq: cp.Seq,
				Label:         cp.Label,
				TotalItems:    totalInCycle,
				LoadedItems:   loadedSoFar,
				HasMore:       splitCycle,
			})

			if splitCycle || (resumingCycle && loadedSoFar < totalInCycle) {
				seq := cp.Seq
				res.hasMore = true
				res.nextCursor = encodeSettledCursor(settledLedgerCursor{
					WithinSeq:    &seq,
					WithinOffset: loadedSoFar,
				})
				return res
			}
			lastCompletedSeq = cp.Seq
			haveCompletedSeq = true
		}
	}

	// Non-caller / orphan settled entries appear after all caller checkpoints.
	sortSettledTimelineEntries(orphanTimeline)
	orphanOrdered := make([]settledTimelineEntry, 0, len(orphanAdjs)+len(orphanTimeline))
	orphanOrdered = append(orphanOrdered, orphanAdjs...)
	orphanOrdered = append(orphanOrdered, orphanTimeline...)

	orphanStart := 0
	if cursor.OrphanOffset != nil {
		orphanStart = *cursor.OrphanOffset
	}
	if orphanStart < len(orphanOrdered) {
		remaining := itemsLimit - itemsEmitted
		needCount := len(orphanOrdered) - orphanStart
		if cyclesEmitted >= cyclesLimit || itemsEmitted >= itemsLimit || (itemsEmitted > 0 && needCount > remaining) {
			off := orphanStart
			res.hasMore = true
			res.nextCursor = encodeSettledCursor(settledLedgerCursor{OrphanOffset: &off})
			return res
		}
		take := needCount
		if take > remaining {
			take = remaining
		}
		for _, e := range orphanOrdered[orphanStart : orphanStart+take] {
			emit(e)
		}
		nextOff := orphanStart + take
		if nextOff < len(orphanOrdered) {
			res.hasMore = true
			res.nextCursor = encodeSettledCursor(settledLedgerCursor{OrphanOffset: &nextOff})
			return res
		}
	}

	return res
}

type chronologicalEntryKind uint8

const (
	chronologicalEntryOpenAdjustment chronologicalEntryKind = iota
	chronologicalEntrySettledAdjustment
	chronologicalEntryOpenExpense
	chronologicalEntrySettledExpense
	chronologicalEntryOpenRefund
	chronologicalEntrySettledRefund
	chronologicalEntryOpenSettlement
	chronologicalEntrySettledSettlement
)

type chronologicalLedgerCursor struct {
	Date      string                 `json:"date"`
	CreatedAt string                 `json:"created_at"`
	Kind      chronologicalEntryKind `json:"kind"`
	ID        string                 `json:"id"`
}

type chronologicalEntry struct {
	kind      chronologicalEntryKind
	date      string
	createdAt string
	id        string
	itemIdx   int
}

type chronologicalPageResult struct {
	openExpenses       []OpenExpenseSummaryDTO
	openRefunds        []RefundDTO
	openAdjustments    []AdjustmentDTO
	openSettlements    []SettlementDTO
	settledItems       []SettledItemDTO
	settledRefunds     []SettledRefundDTO
	settledSettlements []SettledSettlementDTO
	settledAdjustments []AdjustmentDTO
	totalCount         int
	hasMore            bool
	nextCursor         string
}

func dateOnlyPrefix(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 10 && s[4] == '-' && s[7] == '-' {
		return s[:10]
	}
	return ""
}

func adjustmentTransactionDate(adj AdjustmentDTO) string {
	return firstNonEmpty(adj.ExpenseDate, firstNonEmpty(adj.SettledDate, dateOnlyPrefix(adj.CreatedAt)))
}

func encodeChronologicalCursor(c chronologicalLedgerCursor) string {
	raw, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeChronologicalCursor(raw string) (chronologicalLedgerCursor, error) {
	var c chronologicalLedgerCursor
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return c, errors.New("invalid cursor")
	}
	var payload struct {
		Date      string                  `json:"date"`
		CreatedAt string                  `json:"created_at"`
		Kind      *chronologicalEntryKind `json:"kind"`
		ID        string                  `json:"id"`
	}
	dec := json.NewDecoder(bytes.NewReader(decoded))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		return c, errors.New("invalid cursor")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return c, errors.New("invalid cursor")
	}
	if strings.TrimSpace(payload.ID) == "" {
		return c, errors.New("invalid cursor id")
	}
	if payload.Kind == nil || *payload.Kind > chronologicalEntrySettledSettlement {
		return c, errors.New("invalid cursor kind")
	}
	if payload.Date != "" {
		if _, err := validateISODate(payload.Date); err != nil {
			return c, errors.New("invalid cursor date")
		}
	}
	return chronologicalLedgerCursor{
		Date:      payload.Date,
		CreatedAt: payload.CreatedAt,
		Kind:      *payload.Kind,
		ID:        payload.ID,
	}, nil
}

func parseLedgerViewAndChronologicalParams(in *getLedgerInput) (view string, limit int, cursor *chronologicalLedgerCursor, err error) {
	rawView := strings.ToLower(strings.TrimSpace(in.View))
	switch rawView {
	case "", "grouped":
		view = "grouped"
	case "chronological":
		view = "chronological"
	default:
		return "", 0, nil, errors.New("view must be either 'grouped' or 'chronological'")
	}

	if in.Limit < 0 || in.Limit > maxSettledItemsLimit {
		return "", 0, nil, fmt.Errorf("limit must be between 1 and %d", maxSettledItemsLimit)
	}
	limit = in.Limit
	if limit == 0 {
		limit = defaultSettledItemsLimit
	}

	trimmedCursor := strings.TrimSpace(in.Cursor)
	if trimmedCursor != "" {
		if view != "chronological" {
			return "", 0, nil, errors.New("cursor is only supported when view=chronological")
		}
		if strings.TrimSpace(in.SettledCursor) != "" || in.SettledBeforeSeq > 0 {
			return "", 0, nil, errors.New("cannot combine cursor with settled_cursor or settled_before_seq")
		}
		decoded, err := decodeChronologicalCursor(trimmedCursor)
		if err != nil {
			return "", 0, nil, err
		}
		cursor = &decoded
	}
	if view == "chronological" && (strings.TrimSpace(in.SettledCursor) != "" || in.SettledBeforeSeq > 0) {
		return "", 0, nil, errors.New("settled_cursor and settled_before_seq are not supported when view=chronological")
	}
	return view, limit, cursor, nil
}

func compareChronologicalEntry(a, b chronologicalEntry) int {
	if a.date != b.date {
		return strings.Compare(b.date, a.date)
	}
	if a.createdAt != b.createdAt {
		return strings.Compare(b.createdAt, a.createdAt)
	}
	if a.kind != b.kind {
		if a.kind < b.kind {
			return -1
		}
		return 1
	}
	return strings.Compare(b.id, a.id)
}

func paginateChronologicalLedger(
	openExpenses []OpenExpenseSummaryDTO,
	openRefunds []RefundDTO,
	openAdjustments []AdjustmentDTO,
	openSettlements []SettlementDTO,
	settledItems []SettledItemDTO,
	settledRefunds []SettledRefundDTO,
	settledSettlements []SettledSettlementDTO,
	settledAdjustments []AdjustmentDTO,
	limit int,
	cursor *chronologicalLedgerCursor,
) chronologicalPageResult {
	total := len(openExpenses) + len(openRefunds) + len(openAdjustments) + len(openSettlements) +
		len(settledItems) + len(settledRefunds) + len(settledSettlements) + len(settledAdjustments)
	entries := make([]chronologicalEntry, 0, total)

	for i, adj := range openAdjustments {
		entries = append(entries, chronologicalEntry{
			kind:      chronologicalEntryOpenAdjustment,
			date:      adjustmentTransactionDate(adj),
			createdAt: adj.CreatedAt,
			id:        adj.ID,
			itemIdx:   i,
		})
	}
	for i, adj := range settledAdjustments {
		entries = append(entries, chronologicalEntry{
			kind:      chronologicalEntrySettledAdjustment,
			date:      adjustmentTransactionDate(adj),
			createdAt: adj.CreatedAt,
			id:        adj.ID,
			itemIdx:   i,
		})
	}
	for i, exp := range openExpenses {
		entries = append(entries, chronologicalEntry{
			kind:      chronologicalEntryOpenExpense,
			date:      exp.ExpenseDate,
			createdAt: exp.CreatedAt,
			id:        exp.ID,
			itemIdx:   i,
		})
	}
	for i, item := range settledItems {
		entries = append(entries, chronologicalEntry{
			kind:      chronologicalEntrySettledExpense,
			date:      item.ExpenseDate,
			createdAt: item.CreatedAt,
			id:        item.SnapshotID,
			itemIdx:   i,
		})
	}
	for i, rf := range openRefunds {
		entries = append(entries, chronologicalEntry{
			kind:      chronologicalEntryOpenRefund,
			date:      rf.RefundDate,
			createdAt: rf.CreatedAt,
			id:        rf.ID,
			itemIdx:   i,
		})
	}
	for i, rf := range settledRefunds {
		entries = append(entries, chronologicalEntry{
			kind:      chronologicalEntrySettledRefund,
			date:      rf.RefundDate,
			createdAt: rf.CreatedAt,
			id:        rf.SnapshotID,
			itemIdx:   i,
		})
	}
	for i, st := range openSettlements {
		entries = append(entries, chronologicalEntry{
			kind:      chronologicalEntryOpenSettlement,
			date:      st.SettledDate,
			createdAt: st.CreatedAt,
			id:        st.ID,
			itemIdx:   i,
		})
	}
	for i, st := range settledSettlements {
		entries = append(entries, chronologicalEntry{
			kind:      chronologicalEntrySettledSettlement,
			date:      st.SettledDate,
			createdAt: st.CreatedAt,
			id:        st.ID + ":" + st.CheckpointID,
			itemIdx:   i,
		})
	}

	slices.SortFunc(entries, compareChronologicalEntry)

	startIdx := 0
	if cursor != nil {
		anchor := chronologicalEntry{
			kind:      cursor.Kind,
			date:      cursor.Date,
			createdAt: cursor.CreatedAt,
			id:        cursor.ID,
		}
		for startIdx < len(entries) && compareChronologicalEntry(entries[startIdx], anchor) <= 0 {
			startIdx++
		}
	}

	remaining := entries[startIdx:]
	hasMore := len(remaining) > limit
	pageSlice := remaining
	if hasMore {
		pageSlice = remaining[:limit]
	}

	res := chronologicalPageResult{
		openExpenses:       []OpenExpenseSummaryDTO{},
		openRefunds:        []RefundDTO{},
		openAdjustments:    []AdjustmentDTO{},
		openSettlements:    []SettlementDTO{},
		settledItems:       []SettledItemDTO{},
		settledRefunds:     []SettledRefundDTO{},
		settledSettlements: []SettledSettlementDTO{},
		settledAdjustments: []AdjustmentDTO{},
		totalCount:         total,
		hasMore:            hasMore,
	}

	for _, e := range pageSlice {
		switch e.kind {
		case chronologicalEntryOpenAdjustment:
			res.openAdjustments = append(res.openAdjustments, openAdjustments[e.itemIdx])
		case chronologicalEntrySettledAdjustment:
			res.settledAdjustments = append(res.settledAdjustments, settledAdjustments[e.itemIdx])
		case chronologicalEntryOpenExpense:
			res.openExpenses = append(res.openExpenses, openExpenses[e.itemIdx])
		case chronologicalEntrySettledExpense:
			res.settledItems = append(res.settledItems, settledItems[e.itemIdx])
		case chronologicalEntryOpenRefund:
			res.openRefunds = append(res.openRefunds, openRefunds[e.itemIdx])
		case chronologicalEntrySettledRefund:
			res.settledRefunds = append(res.settledRefunds, settledRefunds[e.itemIdx])
		case chronologicalEntryOpenSettlement:
			res.openSettlements = append(res.openSettlements, openSettlements[e.itemIdx])
		case chronologicalEntrySettledSettlement:
			res.settledSettlements = append(res.settledSettlements, settledSettlements[e.itemIdx])
		}
	}

	if hasMore && len(pageSlice) > 0 {
		last := pageSlice[len(pageSlice)-1]
		res.nextCursor = encodeChronologicalCursor(chronologicalLedgerCursor{
			Date:      last.date,
			CreatedAt: last.createdAt,
			Kind:      last.kind,
			ID:        last.id,
		})
	}
	return res
}

var (
	activityMonthPattern = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`)

	validActivityCategories = map[string]struct{}{
		"expenses":    {},
		"refunds":     {},
		"settlements": {},
		"recurring":   {},
		"imports":     {},
		"group":       {},
		"comments":    {},
		"other":       {},
	}

	activityGroupActions = map[string]struct{}{
		"group_updated":         {},
		"default_split_updated": {},
		"invite_created":        {},
		"member_joined":         {},
		"member_merged":         {},
	}

	activityExpenseActions = map[string]struct{}{
		"created":     {},
		"edited":      {},
		"bulk_edited": {},
		"deleted":     {},
		"restored":    {},
		"replaced":    {},
	}

	activitySafeSearchKeys = []string{
		"payee",
		"description",
		"note",
		"category",
		"filename_hint",
		"source",
		"method",
		"from_name",
		"to_name",
		"paid_by_name",
		"received_by_name",
		"stub_name",
		"target_name",
		"name",
		"adjustment_detail",
		"recurring_rule_title",
		"changes_summary",
	}

	activitySafeSearchArrayKeys = []string{"tags", "tags_add", "tags_remove", "tags_replace", "metadata_remove", "categories"}
)

func classifyActivityCategory(entityType, action string) string {
	act := strings.ToLower(strings.TrimSpace(action))
	et := strings.ToLower(strings.TrimSpace(entityType))
	if act == "comment" {
		return "comments"
	}
	if et == "refund" || strings.HasPrefix(act, "refund_") {
		return "refunds"
	}
	if et == "recurring" || strings.HasPrefix(act, "recurring_") {
		return "recurring"
	}
	if et == "settlement" || act == "settled" {
		return "settlements"
	}
	if et == "import_batch" || act == "imported" {
		return "imports"
	}
	if et == "group" {
		return "group"
	}
	if _, ok := activityGroupActions[act]; ok {
		return "group"
	}
	if et == "expense" {
		return "expenses"
	}
	if _, ok := activityExpenseActions[act]; ok {
		return "expenses"
	}
	return "other"
}

func appendSafeActivityJSONSearchParts(rawJSON string, parts *[]string) {
	trimmed := strings.TrimSpace(rawJSON)
	if trimmed == "" {
		return
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil || parsed == nil {
		return
	}
	for _, key := range activitySafeSearchKeys {
		if val, ok := parsed[key].(string); ok {
			if s := strings.TrimSpace(val); s != "" {
				*parts = append(*parts, strings.ToLower(s))
			}
		}
	}
	for _, key := range activitySafeSearchArrayKeys {
		arr, ok := parsed[key].([]any)
		if !ok {
			continue
		}
		for _, item := range arr {
			if s, ok := item.(string); ok {
				if trimmedItem := strings.TrimSpace(s); trimmedItem != "" {
					*parts = append(*parts, strings.ToLower(trimmedItem))
				}
			}
		}
	}
}

func activityMatchesQuery(l sqlc.ActivityLog, actorName, qLower string) bool {
	if qLower == "" {
		return true
	}
	parts := make([]string, 0, 8)
	if l.Summary != "" {
		parts = append(parts, strings.ToLower(l.Summary))
	}
	if actorName != "" {
		parts = append(parts, strings.ToLower(actorName))
	}
	if l.Action != "" {
		parts = append(parts, strings.ToLower(strings.ReplaceAll(l.Action, "_", " ")))
	}
	if l.OauthClientName.Valid && strings.TrimSpace(l.OauthClientName.String) != "" {
		parts = append(parts, strings.ToLower(strings.TrimSpace(l.OauthClientName.String)))
	}
	if l.AfterJson.Valid {
		appendSafeActivityJSONSearchParts(l.AfterJson.String, &parts)
	}
	if l.BeforeJson.Valid {
		appendSafeActivityJSONSearchParts(l.BeforeJson.String, &parts)
	}
	for _, p := range parts {
		if strings.Contains(p, qLower) {
			return true
		}
	}
	return false
}

func activityYearMonth(createdAt string, loc *time.Location) string {
	trimmed := strings.TrimSpace(createdAt)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) == 10 && trimmed[4] == '-' && trimmed[7] == '-' {
		return trimmed[:7]
	}
	if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return t.In(loc).Format("2006-01")
	}
	if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return t.In(loc).Format("2006-01")
	}
	if len(trimmed) >= 7 && activityMonthPattern.MatchString(trimmed[:7]) {
		return trimmed[:7]
	}
	return ""
}

func parseActivityParams(in *getActivityInput) (
	limit int,
	beforeCreatedAt string,
	beforeID string,
	qLower string,
	category string,
	actorUserID string,
	month string,
	source string,
	loc *time.Location,
	err error,
) {
	limit = in.Limit
	if limit == 0 {
		limit = defaultActivityLimit
	} else if limit < 0 || limit > maxActivityLimit {
		return 0, "", "", "", "", "", "", "", nil, fmt.Errorf("limit must be between 1 and %d", maxActivityLimit)
	}

	beforeCreatedAt = strings.TrimSpace(in.BeforeCreatedAt)
	beforeID = strings.TrimSpace(in.BeforeID)
	if (beforeCreatedAt == "") != (beforeID == "") {
		return 0, "", "", "", "", "", "", "", nil, errors.New("before_created_at and before_id must be provided together")
	}
	if beforeCreatedAt != "" {
		parsed, err := time.Parse(time.RFC3339Nano, beforeCreatedAt)
		if err != nil {
			parsed, err = time.Parse(time.RFC3339, beforeCreatedAt)
			if err != nil {
				return 0, "", "", "", "", "", "", "", nil, errors.New("before_created_at must be a valid RFC3339 timestamp")
			}
		}
		beforeCreatedAt = parsed.UTC().Format(db.FixedWidthRFC3339Layout)
	}

	qLower = strings.ToLower(strings.TrimSpace(in.Q))

	category = strings.ToLower(strings.TrimSpace(in.Category))
	if category == "all" {
		category = ""
	}
	if category != "" {
		if _, ok := validActivityCategories[category]; !ok {
			return 0, "", "", "", "", "", "", "", nil, fmt.Errorf("invalid category %q", category)
		}
	}

	actorUserID = strings.TrimSpace(in.ActorUserID)
	if actorUserID == "all" {
		actorUserID = ""
	}

	month = strings.TrimSpace(in.Month)
	if month == "all" {
		month = ""
	}
	if month != "" && !activityMonthPattern.MatchString(month) {
		return 0, "", "", "", "", "", "", "", nil, errors.New("month must be in YYYY-MM format")
	}

	source = strings.ToLower(strings.TrimSpace(in.Source))
	if source == "all" {
		source = ""
	}
	if source != "" {
		if _, ok := validActivitySources[source]; !ok {
			return 0, "", "", "", "", "", "", "", nil, fmt.Errorf("invalid source %q", source)
		}
	}

	tz := strings.TrimSpace(in.TZ)
	if tz == "" {
		loc = time.UTC
	} else if strings.EqualFold(tz, "local") {
		return 0, "", "", "", "", "", "", "", nil, fmt.Errorf("invalid timezone %q", tz)
	} else {
		loc, err = time.LoadLocation(tz)
		if err != nil {
			return 0, "", "", "", "", "", "", "", nil, fmt.Errorf("invalid timezone %q", tz)
		}
	}

	return limit, beforeCreatedAt, beforeID, qLower, category, actorUserID, month, source, loc, nil
}

func buildActivityActorOptions(members groupMembersData, historicalActorIDs map[string]struct{}) []ActivityActorOptionDTO {
	byID := make(map[string]ActivityActorOptionDTO, len(members.IDs)+len(historicalActorIDs))
	for _, id := range members.IDs {
		m := members.ByID[id]
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = id
		}
		byID[id] = ActivityActorOptionDTO{
			ID:           id,
			Name:         name,
			IsHistorical: false,
		}
	}
	for id := range historicalActorIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		if _, exists := byID[trimmed]; exists {
			continue
		}
		name := strings.TrimSpace(members.Names[trimmed])
		if name == "" {
			name = trimmed
		}
		byID[trimmed] = ActivityActorOptionDTO{
			ID:           trimmed,
			Name:         name,
			IsHistorical: true,
		}
	}
	out := make([]ActivityActorOptionDTO, 0, len(byID))
	for _, opt := range byID {
		out = append(out, opt)
	}
	slices.SortFunc(out, func(a, b ActivityActorOptionDTO) int {
		na := strings.ToLower(a.Name)
		nb := strings.ToLower(b.Name)
		if na != nb {
			return strings.Compare(na, nb)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (s *server) handleGetActivity(ctx context.Context, in *getActivityInput) (*activityOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	limit, beforeCreatedAt, beforeID, qLower, category, actorUserID, month, source, loc, err := parseActivityParams(in)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}

	hasFilter := qLower != "" || category != "" || actorUserID != "" || month != "" || source != ""

	var (
		activities          []ActivityLogDTO
		hasMore             bool
		nextBeforeCreatedAt string
		nextBeforeID        string
		totalCount          int
		actorOptions        []ActivityActorOptionDTO
		monthOptions        []string
		hasOtherCategory    bool
	)
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		_, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		// Batch-resolve names for all activity actors (including former members) before filtering.
		actorNameRows, err := q.ListGroupActivityActorNames(ctx, group.ID)
		if err != nil {
			return err
		}
		for _, row := range actorNameRows {
			if strings.TrimSpace(members.Names[row.ID]) == "" && strings.TrimSpace(row.Name) != "" {
				members.Names[row.ID] = strings.TrimSpace(row.Name)
			}
		}

		historicalActorIDs := make(map[string]struct{})
		monthSet := make(map[string]struct{})
		var pageLogs []sqlc.ActivityLog

		if !hasFilter {
			metaRows, err := q.ListGroupActivityMeta(ctx, group.ID)
			if err != nil {
				return err
			}
			totalCount = len(metaRows)
			for _, m := range metaRows {
				if m.ActorUserID != "" {
					historicalActorIDs[m.ActorUserID] = struct{}{}
				}
				if ym := activityYearMonth(m.CreatedAt, loc); ym != "" {
					monthSet[ym] = struct{}{}
				}
				if !hasOtherCategory && classifyActivityCategory(m.EntityType, m.Action) == "other" {
					hasOtherCategory = true
				}
			}

			rows, err := q.ListGroupActivityLogsPage(ctx, sqlc.ListGroupActivityLogsPageParams{
				GroupID:         group.ID,
				BeforeCreatedAt: beforeCreatedAt,
				BeforeID:        beforeID,
				LimitRows:       int64(limit + 1),
			})
			if err != nil {
				return err
			}
			if len(rows) > limit {
				hasMore = true
				pageLogs = rows[:limit]
			} else {
				pageLogs = rows
			}
		} else {
			allLogs, err := q.ListGroupActivityLogsByCreatedDescIDDesc(ctx, group.ID)
			if err != nil {
				return err
			}
			for _, l := range allLogs {
				if l.ActorUserID != "" {
					historicalActorIDs[l.ActorUserID] = struct{}{}
				}
				ym := activityYearMonth(l.CreatedAt, loc)
				if ym != "" {
					monthSet[ym] = struct{}{}
				}
				cat := classifyActivityCategory(l.EntityType, l.Action)
				if cat == "other" {
					hasOtherCategory = true
				}

				if category != "" && cat != category {
					continue
				}
				if actorUserID != "" && l.ActorUserID != actorUserID {
					continue
				}
				if month != "" && ym != month {
					continue
				}
				if source != "" && !activityLogMatchesSource(l.Source, source) {
					continue
				}
				if qLower != "" && !activityMatchesQuery(l, members.Names[l.ActorUserID], qLower) {
					continue
				}
				totalCount++

				if beforeCreatedAt != "" {
					if l.CreatedAt > beforeCreatedAt || (l.CreatedAt == beforeCreatedAt && l.ID >= beforeID) {
						continue
					}
				}
				if len(pageLogs) < limit {
					pageLogs = append(pageLogs, l)
				} else {
					hasMore = true
				}
			}
		}

		// Populate dropdown options across all historical activity logs.
		actorOptions = buildActivityActorOptions(members, historicalActorIDs)
		monthOptions = make([]string, 0, len(monthSet))
		for ym := range monthSet {
			monthOptions = append(monthOptions, ym)
		}
		slices.SortFunc(monthOptions, func(a, b string) int {
			return strings.Compare(b, a)
		})

		// Query deleted_at only for restorable expense/refund IDs actually present on this page.
		expIDSet := make(map[string]struct{})
		refundIDSet := make(map[string]struct{})
		parsedRefundIDs := make(map[string]string)
		for _, l := range pageLogs {
			if l.EntityType == "expense" && l.Action == "deleted" && l.EntityID != "" {
				expIDSet[l.EntityID] = struct{}{}
			} else if l.Action == "refund_deleted" && l.AfterJson.Valid && l.AfterJson.String != "" {
				var rs refundAuditState
				if json.Unmarshal([]byte(l.AfterJson.String), &rs) == nil && rs.RefundID != "" {
					refundIDSet[rs.RefundID] = struct{}{}
					parsedRefundIDs[l.ID] = rs.RefundID
				}
			}
		}
		isDeletedExp := make(map[string]bool, len(expIDSet))
		if len(expIDSet) > 0 {
			expIDs := make([]string, 0, len(expIDSet))
			for id := range expIDSet {
				expIDs = append(expIDs, id)
			}
			expFlags, err := q.ListDeletedFlagsForExpenses(ctx, sqlc.ListDeletedFlagsForExpensesParams{
				GroupID: group.ID,
				Ids:     expIDs,
			})
			if err != nil {
				return err
			}
			for _, f := range expFlags {
				isDeletedExp[f.ID] = f.DeletedAt.Valid
			}
		}
		isDeletedRefund := make(map[string]bool, len(refundIDSet))
		if len(refundIDSet) > 0 {
			refundIDs := make([]string, 0, len(refundIDSet))
			for id := range refundIDSet {
				refundIDs = append(refundIDs, id)
			}
			refFlags, err := q.ListDeletedFlagsForRefunds(ctx, sqlc.ListDeletedFlagsForRefundsParams{
				GroupID: group.ID,
				Ids:     refundIDs,
			})
			if err != nil {
				return err
			}
			for _, f := range refFlags {
				isDeletedRefund[f.ID] = f.DeletedAt.Valid
			}
		}

		activities = make([]ActivityLogDTO, 0, len(pageLogs))
		for _, l := range pageLogs {
			var beforeStr, afterStr string
			if l.BeforeJson.Valid {
				beforeStr = l.BeforeJson.String
			}
			if l.AfterJson.Valid {
				afterStr = l.AfterJson.String
			}
			canRestore := l.EntityType == "expense" && l.Action == "deleted" && isDeletedExp[l.EntityID]
			if !canRestore && l.Action == "refund_deleted" {
				if refID, ok := parsedRefundIDs[l.ID]; ok && isDeletedRefund[refID] {
					canRestore = true
				}
			}
			activities = append(activities, ActivityLogDTO{
				ID:              l.ID,
				GroupID:         l.GroupID,
				EntityType:      l.EntityType,
				EntityID:        l.EntityID,
				Action:          l.Action,
				ActorUserID:     l.ActorUserID,
				ActorName:       members.Names[l.ActorUserID],
				Source:          nullStringValue(l.Source),
				OAuthClientName: nullStringValue(l.OauthClientName),
				Summary:         l.Summary,
				BeforeJSON:      beforeStr,
				AfterJSON:       afterStr,
				CanRestore:      canRestore,
				CreatedAt:       l.CreatedAt,
			})
		}
		if hasMore && len(activities) > 0 {
			last := activities[len(activities)-1]
			nextBeforeCreatedAt = last.CreatedAt
			nextBeforeID = last.ID
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("get activity failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load activity log")
	}

	out := &activityOutput{}
	out.Body.Activities = activities
	out.Body.HasMore = hasMore
	out.Body.NextBeforeCreatedAt = nextBeforeCreatedAt
	out.Body.NextBeforeID = nextBeforeID
	out.Body.TotalCount = totalCount
	out.Body.ActorOptions = actorOptions
	out.Body.MonthOptions = monthOptions
	out.Body.HasOtherCategory = hasOtherCategory
	return out, nil
}
