package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"slices"
	"strings"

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
	ID                  string             `json:"id"`
	Payee               string             `json:"payee"`
	Description         string             `json:"description"`
	Icon                string             `json:"icon"`
	Category            string             `json:"category"`
	Tags                []string           `json:"tags"`
	Metadata            map[string]string  `json:"metadata"`
	ExpenseDate         string             `json:"expense_date"`
	AmountMinor         int64              `json:"amount_minor"`
	Currency            string             `json:"currency"`
	OriginalAmountMinor *int64             `json:"original_amount_minor,omitempty"`
	OriginalCurrency    string             `json:"original_currency,omitempty"`
	FXRate              string             `json:"fx_rate,omitempty"`
	FXRateDate          string             `json:"fx_rate_date,omitempty"`
	FXSource            string             `json:"fx_source,omitempty"`
	PaidByUserID        string             `json:"paid_by_user_id"`
	PaidByName          string             `json:"paid_by_name"`
	SplitMode           string             `json:"split_mode"`
	CallerInvolved      bool               `json:"caller_involved"`
	UserNetMinor        int64              `json:"user_net_minor"`
	IsBackdated         bool               `json:"is_backdated"`
	CommentCount        int64              `json:"comment_count"`
	Reactions           []ReactionGroupDTO `json:"reactions"`
	Splits              []ExpenseSplitDTO  `json:"splits"`
	CreatedAt           string             `json:"created_at"`
	UpdatedAt           string             `json:"updated_at"`
}

// SettledItemDTO describes a locked expense snapshot beneath the caller's settlement line.
type SettledItemDTO struct {
	SnapshotID         string             `json:"snapshot_id"`
	ExpenseID          string             `json:"expense_id"`
	CheckpointID       string             `json:"checkpoint_id"`
	CheckpointSeq      int                `json:"checkpoint_seq"`
	CheckpointLabel    string             `json:"checkpoint_label"`
	SettledDate        string             `json:"settled_date"`
	Payee              string             `json:"payee"`
	Description        string             `json:"description"`
	Icon               string             `json:"icon"`
	Category           string             `json:"category"`
	Tags               []string           `json:"tags"`
	ExpenseDate        string             `json:"expense_date"`
	TotalMinor         int64              `json:"total_minor"`
	PaidByUserID       string             `json:"paid_by_user_id"`
	PaidByName         string             `json:"paid_by_name"`
	OwedMinor          int64              `json:"owed_minor"`
	CallerInvolved     bool               `json:"caller_involved"`
	UserNetMinor       int64              `json:"user_net_minor"`
	AdjustedDeltaMinor int64              `json:"adjusted_delta_minor"`
	AdjustedTotalMinor int64              `json:"adjusted_total_minor"`
	RemovedAboveLine   bool               `json:"removed_above_line"`
	OpenAdjustmentID   string             `json:"open_adjustment_id,omitempty"`
	CommentCount       int64              `json:"comment_count"`
	Reactions          []ReactionGroupDTO `json:"reactions"`
	Splits             map[string]int64   `json:"splits"`
	CreatedAt          string             `json:"created_at"`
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

// LedgerResponse represents the caller's personalized ledger feed with per-user settlement lines.
type LedgerResponse struct {
	GroupID             string                  `json:"group_id"`
	Currency            string                  `json:"currency"`
	YourBalanceMinor    int64                   `json:"your_balance_minor"`
	OpenCycleNetMinor   int64                   `json:"open_cycle_net_minor"`
	SimplifyDebts       bool                    `json:"simplify_debts"`
	Balances            []MemberBalanceDTO      `json:"balances"`
	SimplifiedTransfers []TransferSuggestionDTO `json:"simplified_transfers"`
	LatestCheckpoint    *UserCheckpointDTO      `json:"latest_checkpoint,omitempty"`
	DueRecurring        []RecurringRuleDTO      `json:"due_recurring"`
	OpenExpenses        []OpenExpenseSummaryDTO `json:"open_expenses"`
	OpenRefunds         []RefundDTO             `json:"open_refunds"`
	OpenAdjustments     []AdjustmentDTO         `json:"open_adjustments"`
	OpenSettlements     []SettlementDTO         `json:"open_settlements"`
	Checkpoints         []UserCheckpointDTO     `json:"checkpoints"`
	SettledCount        int                     `json:"settled_count"`
	SettledItems        []SettledItemDTO        `json:"settled_items"`
	SettledRefunds      []SettledRefundDTO      `json:"settled_refunds"`
	SettledSettlements  []SettledSettlementDTO  `json:"settled_settlements"`
	SettledAdjustments  []AdjustmentDTO         `json:"settled_adjustments"`
}

// ActivityLogDTO describes an entry in a group's chronological activity log.
type ActivityLogDTO struct {
	ID          string `json:"id"`
	GroupID     string `json:"group_id"`
	EntityType  string `json:"entity_type"`
	EntityID    string `json:"entity_id"`
	Action      string `json:"action"`
	ActorUserID string `json:"actor_user_id"`
	ActorName   string `json:"actor_name"`
	Summary     string `json:"summary"`
	BeforeJSON  string `json:"before_json,omitempty"`
	AfterJSON   string `json:"after_json,omitempty"`
	CanRestore  bool   `json:"can_restore"`
	CreatedAt   string `json:"created_at"`
}

type getLedgerInput struct {
	GroupID        string `path:"groupId" doc:"Group identifier"`
	Q              string `query:"q" maxLength:"200" doc:"Case-insensitive search query"`
	Category       string `query:"category" maxLength:"40" doc:"Exact category filter (case-insensitive)"`
	Tag            string `query:"tag" maxLength:"64" doc:"Exact tag filter"`
	IncludeSettled bool   `query:"include_settled" doc:"Include settled items beneath checkpoints"`
	AsOf           string `query:"as_of" maxLength:"10" doc:"Optional ISO date (YYYY-MM-DD) for evaluating due recurring bills; defaults to today UTC"`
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

type activityOutput struct {
	Body struct {
		Activities []ActivityLogDTO `json:"activities"`
	}
}

func (s *server) registerSettlementRoutes(humaAPI huma.API) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-group-ledger",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/ledger",
		Summary:     "Get group ledger feed",
		Description: "Returns lifetime balances, simplified transfers, the caller's open cycle, per-user checkpoints, and optional settled items. Search and tag filters never alter balance totals.",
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

		expCategory := strings.TrimSpace(exp.Category)
		if expCategory == "" {
			expCategory = ledger.DefaultFallbackCategory
		}
		if !matchesCategoryFilter(expCategory, filterCategory) {
			continue
		}
		tags := parseTagsJSON(exp.TagsJson)
		if !matchesTagFilter(tags, normTag) {
			continue
		}
		if qLower != "" {
			fields := append([]string{exp.Payee, exp.Description, expCategory}, commentsByExp[exp.ID]...)
			if !matchesQueryFilter(qLower, fields...) {
				continue
			}
		}

		isBackdated := callerInvolved &&
			latestCP != nil &&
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
	itemNamesByExp := make(map[string]map[string]string)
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
		if !matchesCategoryFilter(parent.Category, filterCategory) {
			continue
		}
		tags := parseTagsJSON(parent.TagsJson)
		if !matchesTagFilter(tags, normTag) {
			continue
		}
		if qLower != "" {
			fields := []string{r.Description, parent.Payee, parent.Description, r.Note}
			if !matchesQueryFilter(qLower, fields...) {
				continue
			}
		}

		itemNames := itemNamesByExp[r.ExpenseID]
		if itemNames == nil && r.Mode == string(ledger.RefundItems) {
			itRows, err := q.ListExpenseItems(ctx, r.ExpenseID)
			if err != nil {
				log.Printf("ledger load expense items for refund failed: %v", err)
				return nil, huma.Error500InternalServerError("failed to load refund items")
			}
			itemNames = make(map[string]string, len(itRows))
			for _, it := range itRows {
				itemNames[it.ID] = it.Name
			}
			itemNamesByExp[r.ExpenseID] = itemNames
		}
		openRefunds = append(openRefunds, refundToDTO(
			r, expenseDisplayTitle(parent.Payee, parent.Description), itemNames, members.Names, caller.ID, latestCP, settledRefundIDs[r.ID],
		))
	}

	openAdjByExp := make(map[string]string, len(openAdjRows))
	openAdjustments := []AdjustmentDTO{}
	for _, adj := range openAdjRows {
		openAdjByExp[adj.ExpenseID] = adj.ID
		// Always accumulate unfiltered open cycle net.
		cycleNet.Add(cycleNet, big.NewInt(adj.DeltaMinor))

		exp := expByID[adj.ExpenseID]
		if !matchesCategoryFilter(exp.Category, filterCategory) {
			continue
		}
		tags := parseTagsJSON(exp.TagsJson)
		if !matchesTagFilter(tags, normTag) {
			continue
		}
		if qLower != "" {
			fields := append([]string{exp.Payee, exp.Description, adj.Summary}, commentsByExp[exp.ID]...)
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
		openSettlements = append(openSettlements, settlementToDTO(st, members.Names, caller.ID))
	}

	settledNonCallerStCount := 0
	if normTag == "" && filterCategory == "" {
		for _, sc := range settledNonCallerSts {
			fromName := members.Names[sc.st.FromUserID]
			toName := members.Names[sc.st.ToUserID]
			if qLower != "" && !matchesQueryFilter(qLower, fromName, toName, sc.st.Method, sc.st.Note) {
				continue
			}
			settledNonCallerStCount++
		}
	}

	settledItems := []SettledItemDTO{}
	settledRefunds := []SettledRefundDTO{}
	settledSettlements := []SettledSettlementDTO{}
	settledAdjustments := []AdjustmentDTO{}
	if in.IncludeSettled {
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
				if qLower != "" {
					if !matchesQueryFilter(qLower, fromName, toName, st.Method, st.Note) {
						continue
					}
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
				if qLower != "" && !matchesQueryFilter(qLower, fromName, toName, st.Method, st.Note) {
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
			if !matchesCategoryFilter(exp.Category, filterCategory) {
				continue
			}
			tags := parseTagsJSON(exp.TagsJson)
			if !matchesTagFilter(tags, normTag) {
				continue
			}
			if qLower != "" {
				fields := append([]string{exp.Payee, exp.Description, adj.Summary}, commentsByExp[exp.ID]...)
				if !matchesQueryFilter(qLower, fields...) {
					continue
				}
			}
			settledAdjustments = append(settledAdjustments, adjustmentToDTO(adj, exp, cpByID, members.Names))
		}

		for _, sn := range latestSnaps {
			exp := expByID[sn.ExpenseID]
			snapCat := strings.TrimSpace(sn.Category)
			if snapCat == "" {
				snapCat = strings.TrimSpace(exp.Category)
			}
			if snapCat == "" {
				snapCat = ledger.DefaultFallbackCategory
			}
			if !matchesCategoryFilter(snapCat, filterCategory) {
				continue
			}
			tags := parseTagsJSON(exp.TagsJson)
			if !matchesTagFilter(tags, normTag) {
				continue
			}
			if qLower != "" {
				fields := append([]string{sn.Payee, exp.Payee, sn.Description, exp.Description, snapCat}, commentsByExp[sn.ExpenseID]...)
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
				Payee:              sn.Payee,
				Description:        sn.Description,
				Icon:               sn.Icon,
				Category:           snapCat,
				Tags:               tags,
				ExpenseDate:        sn.ExpenseDate,
				TotalMinor:         sn.TotalMinor,
				PaidByUserID:       sn.PaidByUserID,
				PaidByName:         members.Names[sn.PaidByUserID],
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
			snapCat := strings.TrimSpace(sn.Category)
			if snapCat == "" {
				snapCat = strings.TrimSpace(exp.Category)
			}
			if snapCat == "" {
				snapCat = ledger.DefaultFallbackCategory
			}
			if !matchesCategoryFilter(snapCat, filterCategory) {
				continue
			}
			tags := parseTagsJSON(exp.TagsJson)
			if !matchesTagFilter(tags, normTag) {
				continue
			}
			if qLower != "" {
				fields := append([]string{sn.Payee, exp.Payee, sn.Description, exp.Description, snapCat}, commentsByExp[sn.ExpenseID]...)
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
				Payee:              sn.Payee,
				Description:        sn.Description,
				Icon:               sn.Icon,
				Category:           snapCat,
				Tags:               tags,
				ExpenseDate:        sn.ExpenseDate,
				TotalMinor:         sn.TotalMinor,
				PaidByUserID:       sn.PaidByUserID,
				PaidByName:         members.Names[sn.PaidByUserID],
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
			if !matchesCategoryFilter(parent.Category, filterCategory) {
				continue
			}
			tags := parseTagsJSON(parent.TagsJson)
			if !matchesTagFilter(tags, normTag) {
				continue
			}
			if qLower != "" {
				fields := []string{rs.Description, parent.Payee, parent.Description}
				if !matchesQueryFilter(qLower, fields...) {
					continue
				}
			}
			cp := cpByID[rs.UserCheckpointID]
			ref := refundByID[rs.RefundID]
			settledRefunds = append(settledRefunds, SettledRefundDTO{
				SnapshotID:       rs.ID,
				RefundID:         rs.RefundID,
				ExpenseID:        rs.ExpenseID,
				CheckpointID:     rs.UserCheckpointID,
				CheckpointSeq:    int(cp.Seq),
				CheckpointLabel:  checkpointLabel(int(cp.Seq)),
				SettledDate:      cp.SettledDate,
				Description:      rs.Description,
				RefundDate:       rs.RefundDate,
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
			if !matchesCategoryFilter(parent.Category, filterCategory) {
				continue
			}
			tags := parseTagsJSON(parent.TagsJson)
			if !matchesTagFilter(tags, normTag) {
				continue
			}
			if qLower != "" {
				fields := []string{rs.Description, parent.Payee, parent.Description}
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
				Description:      rs.Description,
				RefundDate:       rs.RefundDate,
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
			GroupID:             group.ID,
			Currency:            groupCurr,
			YourBalanceMinor:    balances[caller.ID],
			OpenCycleNetMinor:   cycleNet.Int64(),
			SimplifyDebts:       group.SimplifyDebts == 1,
			Balances:            balDTOs,
			SimplifiedTransfers: transferDTOs,
			LatestCheckpoint:    latestCP,
			DueRecurring:        dueRecurring,
			OpenExpenses:        openExpenses,
			OpenRefunds:         openRefunds,
			OpenAdjustments:     openAdjustments,
			OpenSettlements:     openSettlements,
			Checkpoints:         checkpoints,
			SettledCount:        len(latestSnaps) + len(latestRefundSnaps) + len(settledNonCallerExps) + len(settledNonCallerRefunds) + settledNonCallerStCount,
			SettledItems:        settledItems,
			SettledRefunds:      settledRefunds,
			SettledSettlements:  settledSettlements,
			SettledAdjustments:  settledAdjustments,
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
		if _, err := q.CreateActivityLog(ctx, sqlc.CreateActivityLogParams{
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

	s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
		Title: groupName,
		Body:  res.PushBody,
		URL:   "/",
		Tag:   "settlement-" + res.Settlement.ID,
	})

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

func (s *server) handleGetActivity(ctx context.Context, in *groupPathInput) (*activityOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	var activities []ActivityLogDTO
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		_, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		logs, err := q.ListGroupActivityLogs(ctx, group.ID)
		if err != nil {
			return err
		}
		exps, err := q.ListGroupExpenses(ctx, group.ID)
		if err != nil {
			return err
		}
		isDeletedExp := make(map[string]bool, len(exps))
		for _, exp := range exps {
			isDeletedExp[exp.ID] = exp.DeletedAt.Valid
		}
		refunds, err := q.ListGroupRefunds(ctx, group.ID)
		if err != nil {
			return err
		}
		isDeletedRefund := make(map[string]bool, len(refunds))
		for _, r := range refunds {
			isDeletedRefund[r.ID] = r.DeletedAt.Valid
		}

		activities = make([]ActivityLogDTO, 0, len(logs))
		for _, l := range logs {
			var beforeStr, afterStr string
			if l.BeforeJson.Valid {
				beforeStr = l.BeforeJson.String
			}
			if l.AfterJson.Valid {
				afterStr = l.AfterJson.String
			}
			canRestore := l.EntityType == "expense" && l.Action == "deleted" && isDeletedExp[l.EntityID]
			if !canRestore && l.Action == "refund_deleted" && afterStr != "" {
				var rs refundAuditState
				if json.Unmarshal([]byte(afterStr), &rs) == nil && isDeletedRefund[rs.RefundID] {
					canRestore = true
				}
			}
			activities = append(activities, ActivityLogDTO{
				ID:          l.ID,
				GroupID:     l.GroupID,
				EntityType:  l.EntityType,
				EntityID:    l.EntityID,
				Action:      l.Action,
				ActorUserID: l.ActorUserID,
				ActorName:   members.Names[l.ActorUserID],
				Summary:     l.Summary,
				BeforeJSON:  beforeStr,
				AfterJSON:   afterStr,
				CanRestore:  canRestore,
				CreatedAt:   l.CreatedAt,
			})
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
	return out, nil
}
