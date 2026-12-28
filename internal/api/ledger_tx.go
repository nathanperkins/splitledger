package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/storage"
)

// ExpenseSplitDTO represents one member's share of an expense.
type ExpenseSplitDTO struct {
	UserID     string  `json:"user_id"`
	UserName   string  `json:"user_name"`
	OwedMinor  int64   `json:"owed_minor"`
	ShareValue float64 `json:"share_value"`
}

// ExpenseCategorySliceDTO represents one category's exact allocated minor-unit share
// of an expense or refund (including proportionally allocated tax/tip).
type ExpenseCategorySliceDTO struct {
	Category    string `json:"category"`
	AmountMinor int64  `json:"amount_minor"`
}

// ExpenseItemDTO represents a line item attached to an expense.
type ExpenseItemDTO struct {
	ID              string   `json:"id,omitempty" maxLength:"128"`
	Name            string   `json:"name" minLength:"1" maxLength:"200"`
	AmountMinor     int64    `json:"amount_minor" doc:"Line total in minor units. Must be non-negative for 'assigned' items; may be negative for 'proportional' discounts/coupons"`
	Quantity        int      `json:"quantity" minimum:"1"`
	AssignedUserIDs []string `json:"assigned_user_ids" maxItems:"50" required:"false"`
	Category        string   `json:"category,omitempty" maxLength:"40" doc:"Optional category override matching the group's categories (empty inherits parent expense category; must be empty on negative proportional items)"`
	AllocationMode  string   `json:"allocation_mode,omitempty" enum:"assigned,proportional" doc:"How the item is allocated: 'assigned' (default, split across assigned_user_ids or group rule) or 'proportional' (fees, shipping, CRV, or negative coupons/discounts allocated proportionally across assigned items; assigned_user_ids must be empty)"`
}

// ReactionGroupDTO aggregates reactions of a single emoji on an expense or comment.
type ReactionGroupDTO struct {
	Emoji       string   `json:"emoji"`
	Count       int      `json:"count"`
	UserIDs     []string `json:"user_ids"`
	UserNames   []string `json:"user_names"`
	ReactedByMe bool     `json:"reacted_by_me"`
}

// ExpenseCommentDTO describes a comment attached to an expense.
type ExpenseCommentDTO struct {
	ID        string             `json:"id"`
	ExpenseID string             `json:"expense_id"`
	UserID    string             `json:"user_id"`
	UserName  string             `json:"user_name"`
	Body      string             `json:"body"`
	CreatedAt string             `json:"created_at"`
	Reactions []ReactionGroupDTO `json:"reactions"`
}

// UserCheckpointDTO represents a personal settlement line checkpoint for a member.
type UserCheckpointDTO struct {
	ID           string         `json:"id"`
	UserID       string         `json:"user_id"`
	SettlementID string         `json:"settlement_id"`
	Seq          int            `json:"seq"`
	Label        string         `json:"label"`
	SettledDate  string         `json:"settled_date"`
	CreatedAt    string         `json:"created_at"`
	Settlement   *SettlementDTO `json:"settlement,omitempty"`
}

// ExpenseSnapshotDTO represents an immutable expense snapshot locked under a checkpoint.
type ExpenseSnapshotDTO struct {
	ID                    string           `json:"id"`
	ExpenseID             string           `json:"expense_id"`
	UserCheckpointID      string           `json:"user_checkpoint_id"`
	CheckpointSeq         int              `json:"checkpoint_seq"`
	CheckpointLabel       string           `json:"checkpoint_label"`
	CheckpointSettledDate string           `json:"checkpoint_settled_date"`
	UserID                string           `json:"user_id"`
	Payee                 string           `json:"payee"`
	Description           string           `json:"description"`
	Icon                  string           `json:"icon"`
	Category              string           `json:"category"`
	ExpenseDate           string           `json:"expense_date"`
	TotalMinor            int64            `json:"total_minor"`
	PaidByUserID          string           `json:"paid_by_user_id"`
	PaidByName            string           `json:"paid_by_name"`
	OwedMinor             int64            `json:"owed_minor"`
	UserNetMinor          int64            `json:"user_net_minor"`
	Splits                map[string]int64 `json:"splits"`
	CreatedAt             string           `json:"created_at"`
}

// AdjustmentDTO represents a post-settlement edit or reversal delta above a settlement line.
type AdjustmentDTO struct {
	ID                      string           `json:"id"`
	GroupID                 string           `json:"group_id"`
	ExpenseID               string           `json:"expense_id"`
	ExpenseDate             string           `json:"expense_date,omitempty"`
	Description             string           `json:"description"`
	Icon                    string           `json:"icon"`
	Category                string           `json:"category,omitempty"`
	AffectedUserID          string           `json:"affected_user_id"`
	AffectedUserName        string           `json:"affected_user_name"`
	PaidByUserID            string           `json:"paid_by_user_id"`
	PaidByName              string           `json:"paid_by_name"`
	Kind                    string           `json:"kind" enum:"edit,reversal"`
	BaselineCheckpointID    string           `json:"baseline_checkpoint_id"`
	BaselineCheckpointSeq   int              `json:"baseline_checkpoint_seq"`
	BaselineCheckpointLabel string           `json:"baseline_checkpoint_label"`
	BaselineSettledDate     string           `json:"baseline_settled_date"`
	BaselineTotalMinor      int64            `json:"baseline_total_minor"`
	BaselineUserNetMinor    int64            `json:"baseline_user_net_minor"`
	BaselineSplits          map[string]int64 `json:"baseline_splits"`
	UpdatedTotalMinor       int64            `json:"updated_total_minor"`
	UpdatedUserNetMinor     int64            `json:"updated_user_net_minor"`
	UpdatedSplits           map[string]int64 `json:"updated_splits"`
	DeltaMinor              int64            `json:"delta_minor"`
	Summary                 string           `json:"summary"`
	SettledCheckpointID     string           `json:"settled_checkpoint_id,omitempty"`
	SettledCheckpointSeq    int              `json:"settled_checkpoint_seq,omitempty"`
	SettledCheckpointLabel  string           `json:"settled_checkpoint_label,omitempty"`
	SettledDate             string           `json:"settled_date,omitempty"`
	CreatedBy               string           `json:"created_by"`
	CreatedAt               string           `json:"created_at"`
	UpdatedAt               string           `json:"updated_at"`
}

// HistoryEntryDTO is a unified chronological event in an expense's Item Detail & History view.
type HistoryEntryDTO struct {
	ID              string `json:"id"`
	Event           string `json:"event"`
	Summary         string `json:"summary"`
	Detail          string `json:"detail"`
	ActorUserID     string `json:"actor_user_id"`
	ActorName       string `json:"actor_name"`
	CheckpointLabel string `json:"checkpoint_label,omitempty"`
	BeforeJSON      string `json:"before_json,omitempty"`
	AfterJSON       string `json:"after_json,omitempty"`
	CreatedAt       string `json:"created_at"`
}

// ExpenseDetailDTO is the full unified view of an expense returned by CRUD and detail endpoints.
type ExpenseDetailDTO struct {
	ID                      string                    `json:"id"`
	GroupID                 string                    `json:"group_id"`
	Payee                   string                    `json:"payee"`
	Description             string                    `json:"description"`
	Icon                    string                    `json:"icon"`
	Category                string                    `json:"category"`
	CategoryBreakdown       []ExpenseCategorySliceDTO `json:"category_breakdown,omitempty" doc:"Exact per-category allocation when an expense spans multiple categories"`
	Tags                    []string                  `json:"tags"`
	Metadata                map[string]string         `json:"metadata"`
	ExpenseDate             string                    `json:"expense_date"`
	AmountMinor             int64                     `json:"amount_minor"`
	Currency                string                    `json:"currency"`
	OriginalAmountMinor     *int64                    `json:"original_amount_minor,omitempty"`
	OriginalCurrency        string                    `json:"original_currency,omitempty"`
	FXRate                  string                    `json:"fx_rate,omitempty"`
	FXRateDate              string                    `json:"fx_rate_date,omitempty"`
	FXSource                string                    `json:"fx_source,omitempty"`
	PaidByUserID            string                    `json:"paid_by_user_id"`
	PaidByName              string                    `json:"paid_by_name"`
	SplitMode               string                    `json:"split_mode" enum:"equal,exact,percent,shares,itemized,personal"`
	TaxMinor                int64                     `json:"tax_minor"`
	TipMinor                int64                     `json:"tip_minor"`
	ReceiptURI              string                    `json:"receipt_uri,omitempty"`
	ReceiptAttachments      []ReceiptAttachmentDTO    `json:"receipt_attachments"`
	DeletedAt               string                    `json:"deleted_at,omitempty"`
	CreatedBy               string                    `json:"created_by"`
	CreatedAt               string                    `json:"created_at"`
	UpdatedAt               string                    `json:"updated_at"`
	UserNetMinor            int64                     `json:"user_net_minor"`
	Splits                  []ExpenseSplitDTO         `json:"splits"`
	Items                   []ExpenseItemDTO          `json:"items"`
	Comments                []ExpenseCommentDTO       `json:"comments"`
	Reactions               []ReactionGroupDTO        `json:"reactions"`
	LatestSnapshot          *ExpenseSnapshotDTO       `json:"latest_snapshot,omitempty"`
	CallerIsParticipant     bool                      `json:"caller_is_participant"`
	SettlementStatus        string                    `json:"settlement_status" enum:"settled,partially_settled,open"`
	SettledParticipantNames []string                  `json:"settled_participant_names,omitempty"`
	OpenParticipantNames    []string                  `json:"open_participant_names,omitempty"`
	OpenAdjustment          *AdjustmentDTO            `json:"open_adjustment,omitempty"`
	Adjustments             []AdjustmentDTO           `json:"adjustments"`
	Refunds                 []RefundDTO               `json:"refunds"`
	RefundableItems         []RefundableItemDTO       `json:"refundable_items"`
	History                 []HistoryEntryDTO         `json:"history"`
	RecurringRuleID         string                    `json:"recurring_rule_id,omitempty"`
}

// EditPreviewDTO describes the post-settlement impact of an edit for one affected member.
type EditPreviewDTO struct {
	AffectedUserID             string `json:"affected_user_id"`
	AffectedUserName           string `json:"affected_user_name"`
	BaselineCheckpointID       string `json:"baseline_checkpoint_id"`
	BaselineCheckpointLabel    string `json:"baseline_checkpoint_label"`
	BaselineSettledDate        string `json:"baseline_settled_date"`
	AlreadySettledTotalMinor   int64  `json:"already_settled_total_minor"`
	AlreadySettledUserNetMinor int64  `json:"already_settled_user_net_minor"`
	UpdatedTotalMinor          int64  `json:"updated_total_minor"`
	UpdatedUserNetMinor        int64  `json:"updated_user_net_minor"`
	WillSettleNextDeltaMinor   int64  `json:"will_settle_next_delta_minor"`
	CreatesOrUpdatesAdjustment bool   `json:"creates_or_updates_adjustment"`
	RemovesExistingAdjustment  bool   `json:"removes_existing_adjustment"`
}

// EditPreviewResponse returns non-mutating split recalculation and per-user adjustment previews.
type EditPreviewResponse struct {
	UpdatedAmountMinor int64             `json:"updated_amount_minor"`
	UpdatedSplits      []ExpenseSplitDTO `json:"updated_splits"`
	Previews           []EditPreviewDTO  `json:"previews"`
	CallerPreview      *EditPreviewDTO   `json:"caller_preview,omitempty"`
}

type expenseAuditItem struct {
	ID              string   `json:"id,omitempty"`
	Name            string   `json:"name"`
	AmountMinor     int64    `json:"amount_minor"`
	Quantity        int      `json:"quantity,omitempty"`
	AssignedUserIDs []string `json:"assigned_user_ids,omitempty"`
	Category        string   `json:"category,omitempty"`
	AllocationMode  string   `json:"allocation_mode,omitempty"`
}

type expenseAuditState struct {
	Payee               string             `json:"payee,omitempty"`
	Description         string             `json:"description"`
	Icon                string             `json:"icon,omitempty"`
	ExpenseDate         string             `json:"expense_date"`
	AmountMinor         int64              `json:"amount_minor"`
	Currency            string             `json:"currency,omitempty"`
	OriginalAmountMinor *int64             `json:"original_amount_minor,omitempty"`
	OriginalCurrency    string             `json:"original_currency,omitempty"`
	FXRate              string             `json:"fx_rate,omitempty"`
	FXRateDate          string             `json:"fx_rate_date,omitempty"`
	FXSource            string             `json:"fx_source,omitempty"`
	PaidByUserID        string             `json:"paid_by_user_id"`
	SplitMode           string             `json:"split_mode"`
	Splits              map[string]int64   `json:"splits"`
	TaxMinor            int64              `json:"tax_minor,omitempty"`
	TipMinor            int64              `json:"tip_minor,omitempty"`
	Items               []expenseAuditItem `json:"items,omitempty"`
	Category            string             `json:"category,omitempty"`
	Tags                []string           `json:"tags,omitempty"`
	Metadata            map[string]string  `json:"metadata,omitempty"`
	ReceiptURI          string             `json:"receipt_uri,omitempty"`
	Deleted             bool               `json:"deleted,omitempty"`
	AdjDeltaMinor       int64              `json:"adjustment_delta_minor,omitempty"`
	AdjDetail           string             `json:"adjustment_detail,omitempty"`
}

func normalizeAuditUserIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func auditAllocationMode(raw string) string {
	norm := ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(raw)))
	if norm == ledger.ItemAllocationAssigned {
		return ""
	}
	return string(norm)
}

func expenseItemsSQLToAudit(rows []sqlc.ExpenseItem) []expenseAuditItem {
	if len(rows) == 0 {
		return nil
	}
	out := make([]expenseAuditItem, 0, len(rows))
	for _, it := range rows {
		out = append(out, expenseAuditItem{
			ID:              it.ID,
			Name:            it.Name,
			AmountMinor:     it.AmountMinor,
			Quantity:        int(it.Quantity),
			AssignedUserIDs: normalizeAuditUserIDs(parseStringSliceJSON(it.AssignedUserIdsJson)),
			Category:        strings.TrimSpace(it.Category),
			AllocationMode:  auditAllocationMode(it.AllocationMode),
		})
	}
	return out
}

func expenseItemsDTOToAudit(items []ExpenseItemDTO) []expenseAuditItem {
	if len(items) == 0 {
		return nil
	}
	out := make([]expenseAuditItem, 0, len(items))
	for _, it := range items {
		out = append(out, expenseAuditItem{
			ID:              it.ID,
			Name:            it.Name,
			AmountMinor:     it.AmountMinor,
			Quantity:        it.Quantity,
			AssignedUserIDs: normalizeAuditUserIDs(it.AssignedUserIDs),
			Category:        strings.TrimSpace(it.Category),
			AllocationMode:  auditAllocationMode(it.AllocationMode),
		})
	}
	return out
}

type groupMembersData struct {
	IDs   []string
	ByID  map[string]sqlc.ListGroupMembersRow
	Set   map[string]struct{}
	Names map[string]string
}

func (s *server) runWriteTx(ctx context.Context, fn func(ctx context.Context, q *sqlc.Queries) error) error {
	return s.runWriteConnTx(ctx, func(ctx context.Context, _ *sql.Conn, q *sqlc.Queries) error {
		return fn(ctx, q)
	})
}

func (s *server) runWriteConnTx(ctx context.Context, fn func(ctx context.Context, conn *sql.Conn, q *sqlc.Queries) error) error {
	if s.deps.DB == nil {
		return huma.Error503ServiceUnavailable("database unavailable")
	}
	conn, err := s.deps.DB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire write connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("begin immediate tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()

	qtx := sqlc.New(conn)
	if err := fn(ctx, conn, qtx); err != nil {
		return err
	}

	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	committed = true
	return nil
}

const (
	maxTagsPerExpense      = 20
	maxTagLength           = 64
	maxMetadataEntries     = 30
	maxMetadataKeyLength   = 64
	maxMetadataValueLength = 500
)

func (s *server) runReadTx(ctx context.Context, fn func(ctx context.Context, q *sqlc.Queries) error) error {
	return s.runReadConnTx(ctx, func(ctx context.Context, _ *sql.Conn, q *sqlc.Queries) error {
		return fn(ctx, q)
	})
}

func (s *server) runReadConnTx(ctx context.Context, fn func(ctx context.Context, conn *sql.Conn, q *sqlc.Queries) error) error {
	if s.deps.DB == nil {
		return huma.Error503ServiceUnavailable("database unavailable")
	}
	conn, err := s.deps.DB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire read connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
		return fmt.Errorf("begin read tx: %w", err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
	}()

	return fn(ctx, conn, sqlc.New(conn))
}

func (s *server) requireGroupMemberTx(ctx context.Context, q *sqlc.Queries, groupID string) (*sqlc.User, sqlc.Group, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, sqlc.Group{}, huma.Error401Unauthorized("authentication required")
	}
	group, err := q.GetGroupByID(ctx, groupID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sqlc.Group{}, huma.Error404NotFound("group not found")
		}
		return nil, sqlc.Group{}, err
	}
	isMember, err := q.IsGroupMember(ctx, sqlc.IsGroupMemberParams{
		GroupID: groupID,
		UserID:  user.ID,
	})
	if err != nil {
		return nil, sqlc.Group{}, err
	}
	if !isMember {
		return nil, sqlc.Group{}, huma.Error403Forbidden("not a member of this group")
	}
	return user, group, nil
}

func (s *server) requireGroupOwnerTx(ctx context.Context, conn *sql.Conn, q *sqlc.Queries, groupID string) (*sqlc.User, sqlc.Group, error) {
	user, group, err := s.requireGroupMemberTx(ctx, q, groupID)
	if err != nil {
		return nil, sqlc.Group{}, err
	}
	var role string
	if err := conn.QueryRowContext(ctx, `SELECT role FROM group_members WHERE group_id = ? AND user_id = ?`, groupID, user.ID).Scan(&role); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sqlc.Group{}, huma.Error403Forbidden("not a member of this group")
		}
		return nil, sqlc.Group{}, err
	}
	if role != "owner" {
		return nil, sqlc.Group{}, huma.Error403Forbidden("group owner role required")
	}
	return user, group, nil
}

func validateISODate(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("date must be formatted as YYYY-MM-DD")
	}
	t, err := time.Parse("2006-01-02", trimmed)
	if err != nil || trimmed != t.Format("2006-01-02") {
		return "", fmt.Errorf("invalid date %q: expected YYYY-MM-DD", raw)
	}
	return trimmed, nil
}

func validateCurrencyPtr(raw *string, fallback string) (string, error) {
	if raw == nil {
		if strings.TrimSpace(fallback) == "" {
			return ledger.DefaultCurrency, nil
		}
		return ledger.ValidateSupportedCurrency(fallback)
	}
	return ledger.ValidateSupportedCurrency(*raw)
}

func validateTags(raw []string) ([]string, error) {
	if len(raw) > maxTagsPerExpense {
		return nil, fmt.Errorf("at most %d tags are allowed per expense", maxTagsPerExpense)
	}
	for _, t := range raw {
		if containsControlChar(t) {
			return nil, errors.New("tags must not contain control characters")
		}
	}
	norm := ledger.NormalizeTags(raw)
	if norm == nil {
		norm = []string{}
	}
	if len(norm) > maxTagsPerExpense {
		return nil, fmt.Errorf("at most %d tags are allowed per expense", maxTagsPerExpense)
	}
	for _, t := range norm {
		if len(t) > maxTagLength {
			return nil, fmt.Errorf("tag %q exceeds maximum length of %d bytes", t, maxTagLength)
		}
	}
	return norm, nil
}

func validateMetadata(meta map[string]string) (map[string]string, error) {
	if meta == nil {
		return map[string]string{}, nil
	}
	if len(meta) > maxMetadataEntries {
		return nil, fmt.Errorf("at most %d metadata entries are allowed per expense", maxMetadataEntries)
	}
	out := make(map[string]string, len(meta))
	for k, v := range meta {
		if containsControlChar(k) {
			return nil, errors.New("metadata keys must not contain control characters")
		}
		if containsControlChar(v) {
			return nil, fmt.Errorf("metadata value for key %q must not contain control characters", strings.TrimSpace(k))
		}
		trimmedKey := strings.TrimSpace(k)
		if trimmedKey == "" {
			return nil, errors.New("metadata keys must not be empty")
		}
		if trimmedKey == convertedToRefundMetadataKey || trimmedKey == convertedToParentExpenseMetadataKey {
			return nil, fmt.Errorf("metadata key %q is reserved and cannot be set manually", trimmedKey)
		}
		if len(trimmedKey) > maxMetadataKeyLength {
			return nil, fmt.Errorf("metadata key %q exceeds maximum length of %d bytes", trimmedKey, maxMetadataKeyLength)
		}
		if len(v) > maxMetadataValueLength {
			return nil, fmt.Errorf("metadata value for key %q exceeds maximum length of %d bytes", trimmedKey, maxMetadataValueLength)
		}
		if _, exists := out[trimmedKey]; exists {
			return nil, fmt.Errorf("duplicate metadata key %q", trimmedKey)
		}
		out[trimmedKey] = v
	}
	return out, nil
}

func loadGroupMembersData(ctx context.Context, q *sqlc.Queries, groupID string) (groupMembersData, error) {
	rows, err := q.ListGroupMembers(ctx, groupID)
	if err != nil {
		return groupMembersData{}, err
	}
	data := groupMembersData{
		IDs:   make([]string, 0, len(rows)),
		ByID:  make(map[string]sqlc.ListGroupMembersRow, len(rows)),
		Set:   make(map[string]struct{}, len(rows)),
		Names: make(map[string]string, len(rows)),
	}
	for _, m := range rows {
		data.IDs = append(data.IDs, m.ID)
		data.ByID[m.ID] = m
		data.Set[m.ID] = struct{}{}
		data.Names[m.ID] = m.Name
	}
	return data, nil
}

func checkpointLabel(seq int) string {
	return fmt.Sprintf("C%d", seq)
}

func parseTagsJSON(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func parseMetadataJSON(raw string) map[string]string {
	if strings.TrimSpace(raw) == "" {
		return map[string]string{}
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return map[string]string{}
	}
	return out
}

func parseSplitsJSON(raw string) map[string]int64 {
	if strings.TrimSpace(raw) == "" {
		return map[string]int64{}
	}
	var out map[string]int64
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return map[string]int64{}
	}
	return out
}

func parseStringSliceJSON(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func marshalJSONString(v any, fallback string) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fallback
	}
	return string(b)
}

func expenseModelToDomain(exp sqlc.Expense, splits []sqlc.ExpenseSplit) ledger.Expense {
	owed := make(map[string]int64, len(splits))
	for _, sp := range splits {
		owed[sp.UserID] = sp.OwedMinor
	}
	return ledger.Expense{
		ID:           exp.ID,
		Description:  exp.Description,
		ExpenseDate:  exp.ExpenseDate,
		AmountMinor:  exp.AmountMinor,
		Currency:     exp.Currency,
		PaidByUserID: exp.PaidByUserID,
		OwedByUser:   owed,
		Deleted:      exp.DeletedAt.Valid,
	}
}

func settlementModelToDomain(st sqlc.Settlement) ledger.Settlement {
	return ledger.Settlement{
		ID:          st.ID,
		FromUserID:  st.FromUserID,
		ToUserID:    st.ToUserID,
		AmountMinor: st.AmountMinor,
		Method:      st.Method,
		Note:        st.Note,
		SettledDate: st.SettledDate,
	}
}

type groupDomainData struct {
	expRows       []sqlc.Expense
	splitsByExp   map[string][]sqlc.ExpenseSplit
	domainExps    []ledger.Expense
	refundRows    []sqlc.Refund
	domainRefunds []ledger.Refund
	stRows        []sqlc.Settlement
	domainSts     []ledger.Settlement
}

func loadGroupDomainData(ctx context.Context, q *sqlc.Queries, groupID string) (groupDomainData, error) {
	expRows, err := q.ListGroupExpenses(ctx, groupID)
	if err != nil {
		return groupDomainData{}, err
	}
	splitRows, err := q.ListGroupExpenseSplits(ctx, groupID)
	if err != nil {
		return groupDomainData{}, err
	}
	splitsByExp := make(map[string][]sqlc.ExpenseSplit, len(expRows))
	for _, sp := range splitRows {
		splitsByExp[sp.ExpenseID] = append(splitsByExp[sp.ExpenseID], sp)
	}
	domainExps := make([]ledger.Expense, 0, len(expRows))
	for _, exp := range expRows {
		domainExps = append(domainExps, expenseModelToDomain(exp, splitsByExp[exp.ID]))
	}

	refundRows, err := q.ListGroupRefunds(ctx, groupID)
	if err != nil {
		return groupDomainData{}, err
	}
	domainRefunds := make([]ledger.Refund, 0, len(refundRows))
	for _, r := range refundRows {
		domainRefunds = append(domainRefunds, refundModelToDomain(r))
	}

	stRows, err := q.ListGroupSettlements(ctx, groupID)
	if err != nil {
		return groupDomainData{}, err
	}
	domainSts := make([]ledger.Settlement, 0, len(stRows))
	for _, st := range stRows {
		domainSts = append(domainSts, settlementModelToDomain(st))
	}

	return groupDomainData{
		expRows:       expRows,
		splitsByExp:   splitsByExp,
		domainExps:    domainExps,
		refundRows:    refundRows,
		domainRefunds: domainRefunds,
		stRows:        stRows,
		domainSts:     domainSts,
	}, nil
}

const (
	maxPayeeRunes       = 120
	maxDescriptionRunes = 200
)

func validatePayeeAndDescription(payee, description string) (string, string, error) {
	if containsControlChar(payee) {
		return "", "", errors.New("payee must not contain control characters")
	}
	if containsControlChar(description) {
		return "", "", errors.New("description must not contain control characters")
	}
	p := strings.TrimSpace(payee)
	d := strings.TrimSpace(description)
	if utf8.RuneCountInString(p) > maxPayeeRunes {
		return "", "", fmt.Errorf("payee must be at most %d characters", maxPayeeRunes)
	}
	if utf8.RuneCountInString(d) > maxDescriptionRunes {
		return "", "", fmt.Errorf("description must be at most %d characters", maxDescriptionRunes)
	}
	if p == "" && d == "" {
		return "", "", errors.New("enter a payee, a description, or both")
	}
	return p, d, nil
}

func expenseDisplayTitle(payee, description string) string {
	p := strings.TrimSpace(payee)
	d := strings.TrimSpace(description)
	if p != "" && d != "" {
		if strings.EqualFold(p, d) {
			return d
		}
		return p + " — " + d
	}
	if p != "" {
		return p
	}
	return d
}

func expenseMatchKey(payee, description string) string {
	if p := strings.TrimSpace(payee); p != "" {
		return p
	}
	return strings.TrimSpace(description)
}

func buildMerchantHistory(exps []sqlc.Expense) map[string][]string {
	history := make(map[string][]string)
	seenKeys := make(map[string]struct{})
	for _, exp := range exps {
		if exp.DeletedAt.Valid {
			continue
		}
		tags := parseTagsJSON(exp.TagsJson)
		if len(tags) == 0 {
			continue
		}
		label := expenseMatchKey(exp.Payee, exp.Description)
		key := ledger.NormalizeMerchantKey(label)
		if key == "" {
			continue
		}
		if _, exists := seenKeys[key]; !exists {
			seenKeys[key] = struct{}{}
			history[label] = tags
		}
	}
	return history
}

func buildCategoryHistory(exps []sqlc.Expense) map[string]string {
	history := make(map[string]string)
	seenKeys := make(map[string]struct{})
	for _, exp := range exps {
		if exp.DeletedAt.Valid {
			continue
		}
		cat := strings.TrimSpace(exp.Category)
		if cat == "" {
			continue
		}
		label := expenseMatchKey(exp.Payee, exp.Description)
		key := ledger.NormalizeMerchantKey(label)
		if key == "" {
			continue
		}
		if _, exists := seenKeys[key]; !exists {
			seenKeys[key] = struct{}{}
			history[label] = cat
		}
	}
	return history
}

func toDomainItems(items []ExpenseItemDTO) ([]ledger.ExpenseItem, []ExpenseItemDTO) {
	return toDomainItemsPreservingIDs(items, nil)
}

func expenseItemsSQLToDomain(rows []sqlc.ExpenseItem) []ledger.ExpenseItem {
	if len(rows) == 0 {
		return nil
	}
	out := make([]ledger.ExpenseItem, len(rows))
	for i, it := range rows {
		out[i] = ledger.ExpenseItem{
			ID:              it.ID,
			Name:            it.Name,
			AmountMinor:     it.AmountMinor,
			Quantity:        int(it.Quantity),
			AssignedUserIDs: parseStringSliceJSON(it.AssignedUserIdsJson),
			Category:        it.Category,
			AllocationMode:  ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode))),
		}
	}
	return out
}

func groupItemsByExpense(rows []sqlc.ExpenseItem) map[string][]sqlc.ExpenseItem {
	if len(rows) == 0 {
		return nil
	}
	out := make(map[string][]sqlc.ExpenseItem)
	for _, it := range rows {
		out[it.ExpenseID] = append(out[it.ExpenseID], it)
	}
	return out
}

// allocateExpenseCategoriesWithLog wraps ledger.AllocateExpenseCategories and logs a
// non-PII warning whenever a legacy DB row has stored expense_items whose sum plus tax
// and tip does not equal amount_minor (falling back strictly to the parent category).
func allocateExpenseCategoriesWithLog(exp sqlc.Expense, itemRows []sqlc.ExpenseItem, canonicalCat func(string) string) map[string]int64 {
	domItems := expenseItemsSQLToDomain(itemRows)
	if len(domItems) > 0 && !ledger.ItemsTotalMatches(domItems, exp.TaxMinor, exp.TipMinor, exp.AmountMinor) {
		log.Printf(
			"WARN legacy expense items total mismatch (falling back to parent category): group_id=%s expense_id=%s items_plus_tax_tip=%s amount_minor=%d",
			exp.GroupID,
			exp.ID,
			ledger.SumItemsTotalBig(domItems, exp.TaxMinor, exp.TipMinor).String(),
			exp.AmountMinor,
		)
	}
	return ledger.AllocateExpenseCategories(exp.Category, exp.AmountMinor, domItems, exp.TaxMinor, exp.TipMinor, canonicalCat)
}

func categorySlicesToDTO(alloc map[string]int64, parentCategory string) []ExpenseCategorySliceDTO {
	slices := ledger.SortedCategorySlices(alloc)
	if len(slices) == 0 {
		return nil
	}
	parent := strings.TrimSpace(parentCategory)
	if parent == "" {
		parent = ledger.DefaultFallbackCategory
	}
	if len(slices) == 1 && strings.EqualFold(slices[0].Category, parent) {
		return nil
	}
	out := make([]ExpenseCategorySliceDTO, len(slices))
	for i, sl := range slices {
		out[i] = ExpenseCategorySliceDTO{
			Category:    sl.Category,
			AmountMinor: sl.AmountMinor,
		}
	}
	return out
}

func makeCanonicalCategoryFn(groupCats []string) func(string) string {
	canonByLower := make(map[string]string, len(groupCats))
	for _, c := range groupCats {
		trimmed := strings.TrimSpace(c)
		if trimmed != "" {
			canonByLower[strings.ToLower(trimmed)] = trimmed
		}
	}
	return func(raw string) string {
		c := strings.TrimSpace(raw)
		if c == "" {
			c = ledger.DefaultFallbackCategory
		}
		if canon, ok := canonByLower[strings.ToLower(c)]; ok {
			return canon
		}
		return c
	}
}

func matchesAnyCategorySlice(alloc map[string]int64, filterCategory string) bool {
	if strings.TrimSpace(filterCategory) == "" {
		return true
	}
	for cat, amt := range alloc {
		if amt != 0 && matchesCategoryFilter(cat, filterCategory) {
			return true
		}
	}
	return false
}

func matchedCategorySliceAmount(alloc map[string]int64, filterCategory string) int64 {
	if strings.TrimSpace(filterCategory) == "" {
		return 0
	}
	var total int64
	for cat, amt := range alloc {
		if matchesCategoryFilter(cat, filterCategory) {
			total += amt
		}
	}
	return total
}

func resolvePatchedItemCategory(requested, existingItemCat, parentCategory string, groupCats []string, allocMode ledger.ItemAllocationMode) (string, error) {
	if containsControlChar(requested) {
		return "", errors.New("item category must not contain control characters")
	}
	cleaned := strings.Join(strings.Fields(requested), " ")
	if cleaned == "" {
		return "", nil
	}
	parent := strings.TrimSpace(parentCategory)
	if allocMode != ledger.ItemAllocationProportional && parent != "" && strings.EqualFold(cleaned, parent) {
		return "", nil
	}
	existing := strings.TrimSpace(existingItemCat)
	if existing != "" && strings.EqualFold(cleaned, existing) {
		return existing, nil
	}
	collapseParent := parent
	if allocMode == ledger.ItemAllocationProportional {
		collapseParent = ""
	}
	return ledger.CanonicalizeItemCategory(cleaned, collapseParent, groupCats)
}

func normalizeExpenseItemCategories(items []ExpenseItemDTO, existingByID map[string]sqlc.ExpenseItem, parentCategory string, groupCats []string) ([]ExpenseItemDTO, error) {
	if len(items) == 0 {
		return items, nil
	}
	out := make([]ExpenseItemDTO, len(items))
	for i, it := range items {
		existingCat := ""
		if existingByID != nil {
			if prev, ok := existingByID[it.ID]; ok {
				existingCat = prev.Category
			}
		}
		allocMode := ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode)))
		resolved, err := resolvePatchedItemCategory(it.Category, existingCat, parentCategory, groupCats, allocMode)
		if err != nil {
			return nil, fmt.Errorf("item %d (%q): %w", i, it.Name, err)
		}
		it.Category = resolved
		out[i] = it
	}
	return out, nil
}

func toDomainItemsPreservingIDs(items []ExpenseItemDTO, allowedExistingIDs map[string]struct{}) ([]ledger.ExpenseItem, []ExpenseItemDTO) {
	outDomain := make([]ledger.ExpenseItem, len(items))
	outDTO := make([]ExpenseItemDTO, len(items))
	used := make(map[string]struct{}, len(items))
	for i, it := range items {
		id := ""
		if candidate := strings.TrimSpace(it.ID); candidate != "" && allowedExistingIDs != nil {
			if _, ok := allowedExistingIDs[candidate]; ok {
				if _, dup := used[candidate]; !dup {
					id = candidate
					used[id] = struct{}{}
				}
			}
		}
		if id == "" {
			id = db.NewID()
		}
		name := strings.TrimSpace(it.Name)
		cat := strings.TrimSpace(it.Category)
		allocMode := ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode)))
		assigned := []string{}
		if len(it.AssignedUserIDs) > 0 {
			assigned = make([]string, 0, len(it.AssignedUserIDs))
			for _, uid := range it.AssignedUserIDs {
				if trimmed := strings.TrimSpace(uid); trimmed != "" {
					assigned = append(assigned, trimmed)
				}
			}
		}
		outDomain[i] = ledger.ExpenseItem{
			ID:              id,
			Name:            name,
			AmountMinor:     it.AmountMinor,
			Quantity:        it.Quantity,
			AssignedUserIDs: assigned,
			Category:        cat,
			AllocationMode:  allocMode,
		}
		outDTO[i] = ExpenseItemDTO{
			ID:              id,
			Name:            name,
			AmountMinor:     it.AmountMinor,
			Quantity:        it.Quantity,
			AssignedUserIDs: assigned,
			Category:        cat,
			AllocationMode:  string(allocMode),
		}
	}
	return outDomain, outDTO
}

const (
	maxExpenseItems    = 200
	maxExpenseItemQty  = 10000
	maxExpenseItemName = 200
)

func validateOptionalTaxTip(taxMinor, tipMinor int64) error {
	if taxMinor < 0 {
		return fmt.Errorf("tax_minor must be non-negative, got %d", taxMinor)
	}
	if taxMinor > ledger.MaxLedgerAmountMinor {
		return fmt.Errorf("tax_minor exceeds maximum %d", ledger.MaxLedgerAmountMinor)
	}
	if tipMinor < 0 {
		return fmt.Errorf("tip_minor must be non-negative, got %d", tipMinor)
	}
	if tipMinor > ledger.MaxLedgerAmountMinor {
		return fmt.Errorf("tip_minor exceeds maximum %d", ledger.MaxLedgerAmountMinor)
	}
	return nil
}

func validateOptionalStoredItems(items []ExpenseItemDTO, allowedMembers map[string]struct{}) error {
	if len(items) > maxExpenseItems {
		return fmt.Errorf("at most %d items are allowed per expense", maxExpenseItems)
	}
	hasProportional := false
	assignedOK := false
	for i, it := range items {
		if containsControlChar(it.Name) {
			return fmt.Errorf("item %d name must not contain control characters", i)
		}
		if containsControlChar(it.Category) {
			return fmt.Errorf("item %d category must not contain control characters", i)
		}
		name := strings.TrimSpace(it.Name)
		if name == "" {
			return fmt.Errorf("item %d name must not be empty", i)
		}
		if utf8.RuneCountInString(name) > maxExpenseItemName {
			return fmt.Errorf("item %d (%q) name must be at most %d characters", i, name, maxExpenseItemName)
		}
		allocMode := ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode)))
		if !allocMode.Valid() {
			return fmt.Errorf("item %d (%q) has invalid allocation_mode %q", i, name, it.AllocationMode)
		}
		if allocMode == ledger.ItemAllocationProportional {
			if it.AmountMinor < -ledger.MaxLedgerAmountMinor || it.AmountMinor > ledger.MaxLedgerAmountMinor {
				return fmt.Errorf("proportional item %d (%q) amount_minor out of allowed range", i, name)
			}
			if len(it.AssignedUserIDs) > 0 {
				return fmt.Errorf("proportional item %d (%q) cannot include assigned_user_ids", i, name)
			}
			if it.AmountMinor < 0 && strings.TrimSpace(it.Category) != "" {
				return fmt.Errorf("negative proportional item %d (%q) cannot have an explicit category", i, name)
			}
			if it.Quantity < 1 || it.Quantity > maxExpenseItemQty {
				return fmt.Errorf("item %d (%q) quantity must be between 1 and %d", i, name, maxExpenseItemQty)
			}
			hasProportional = true
			continue
		}
		if it.AmountMinor < 0 {
			return fmt.Errorf("item %d (%q) amount_minor must be non-negative, got %d", i, name, it.AmountMinor)
		}
		if it.AmountMinor > ledger.MaxLedgerAmountMinor {
			return fmt.Errorf("item %d (%q) amount_minor exceeds maximum %d", i, name, ledger.MaxLedgerAmountMinor)
		}
		if it.Quantity < 1 || it.Quantity > maxExpenseItemQty {
			return fmt.Errorf("item %d (%q) quantity must be between 1 and %d", i, name, maxExpenseItemQty)
		}
		if it.AmountMinor > 0 {
			assignedOK = true
		}
		seen := make(map[string]struct{}, len(it.AssignedUserIDs))
		for _, uid := range it.AssignedUserIDs {
			trimmed := strings.TrimSpace(uid)
			if _, ok := allowedMembers[trimmed]; !ok {
				return fmt.Errorf("item %d (%q) assignee %q is not a group member", i, name, uid)
			}
			if _, dup := seen[trimmed]; dup {
				return fmt.Errorf("item %d (%q) has duplicate assignee %q", i, name, trimmed)
			}
			seen[trimmed] = struct{}{}
		}
	}
	if hasProportional && !assignedOK {
		return errors.New("proportional items require assigned items with a positive subtotal")
	}
	return nil
}

func validatePersonalItemsUnassigned(items []ledger.ExpenseItem) error {
	for i, it := range items {
		if len(it.AssignedUserIDs) > 0 {
			return fmt.Errorf("personal split item %d (%q) cannot include assigned_user_ids", i, it.Name)
		}
	}
	return nil
}

func computeSplitsForCreate(
	group sqlc.Group,
	members groupMembersData,
	amountMinor int64,
	paidByUserID string,
	splitMode string,
	participants []string,
	exactMinor map[string]int64,
	percents map[string]float64,
	shares map[string]float64,
	items []ExpenseItemDTO,
	taxMinor int64,
	tipMinor int64,
) (string, ledger.SplitResult, []ExpenseItemDTO, error) {
	if err := validateOptionalTaxTip(taxMinor, tipMinor); err != nil {
		return "", ledger.SplitResult{}, nil, err
	}

	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}

	mode := strings.TrimSpace(splitMode)
	if mode == "" {
		if amountMinor <= 0 {
			return "", ledger.SplitResult{}, nil, errors.New("amount_minor must be positive")
		}
		if amountMinor > ledger.MaxLedgerAmountMinor {
			return "", ledger.SplitResult{}, nil, fmt.Errorf("amount_minor exceeds maximum %d", ledger.MaxLedgerAmountMinor)
		}
		var dtoItems []ExpenseItemDTO
		if len(items) > 0 {
			if err := validateOptionalStoredItems(items, members.Set); err != nil {
				return "", ledger.SplitResult{}, nil, err
			}
			var domainItems []ledger.ExpenseItem
			domainItems, dtoItems = toDomainItems(items)
			if err := ledger.ValidateItemsTotal(domainItems, taxMinor, tipMinor, amountMinor, groupCurr); err != nil {
				return "", ledger.SplitResult{}, nil, err
			}
		}
		var cfgDTO DefaultSplitConfigDTO
		if strings.TrimSpace(group.DefaultSplitConfigJson) != "" {
			_ = json.Unmarshal([]byte(group.DefaultSplitConfigJson), &cfgDTO)
		}
		cfg := ledger.DefaultSplitConfig{
			Mode:         ledger.SplitMode(group.DefaultSplitMode),
			Participants: cfgDTO.Participants,
			Percents:     cfgDTO.Percents,
			Shares:       cfgDTO.Shares,
		}
		res, err := ledger.ApplyDefaultSplit(cfg, members.IDs, amountMinor)
		if err != nil {
			return "", ledger.SplitResult{}, nil, err
		}
		return group.DefaultSplitMode, res, dtoItems, nil
	}

	lm := ledger.SplitMode(mode)
	if !lm.Valid() {
		return "", ledger.SplitResult{}, nil, fmt.Errorf("invalid split_mode %q", mode)
	}
	if lm != ledger.SplitItemized {
		if amountMinor <= 0 {
			return "", ledger.SplitResult{}, nil, errors.New("amount_minor must be positive")
		}
		if amountMinor > ledger.MaxLedgerAmountMinor {
			return "", ledger.SplitResult{}, nil, fmt.Errorf("amount_minor exceeds maximum %d", ledger.MaxLedgerAmountMinor)
		}
	} else if amountMinor < 0 {
		return "", ledger.SplitResult{}, nil, errors.New("amount_minor must be non-negative")
	} else if amountMinor > ledger.MaxLedgerAmountMinor {
		return "", ledger.SplitResult{}, nil, fmt.Errorf("amount_minor exceeds maximum %d", ledger.MaxLedgerAmountMinor)
	}

	var (
		domainItems []ledger.ExpenseItem
		dtoItems    []ExpenseItemDTO
	)
	if lm == ledger.SplitItemized {
		if err := validateOptionalStoredItems(items, members.Set); err != nil {
			return "", ledger.SplitResult{}, nil, err
		}
		domainItems, dtoItems = toDomainItems(items)
	} else if len(items) > 0 {
		if err := validateOptionalStoredItems(items, members.Set); err != nil {
			return "", ledger.SplitResult{}, nil, err
		}
		domainItems, dtoItems = toDomainItems(items)
		if lm == ledger.SplitPersonal {
			if err := validatePersonalItemsUnassigned(domainItems); err != nil {
				return "", ledger.SplitResult{}, nil, err
			}
		}
		if err := ledger.ValidateItemsTotal(domainItems, taxMinor, tipMinor, amountMinor, groupCurr); err != nil {
			return "", ledger.SplitResult{}, nil, err
		}
	}

	in := ledger.SplitInput{
		Mode:           lm,
		AmountMinor:    amountMinor,
		PaidByUserID:   strings.TrimSpace(paidByUserID),
		Participants:   participants,
		ExactMinor:     exactMinor,
		Percents:       percents,
		Shares:         shares,
		Items:          domainItems,
		TaxMinor:       taxMinor,
		TipMinor:       tipMinor,
		AllowedMembers: members.Set,
	}
	res, err := ledger.ComputeSplits(in)
	if err != nil {
		return "", ledger.SplitResult{}, nil, err
	}
	if res.TotalMinor > ledger.MaxLedgerAmountMinor {
		return "", ledger.SplitResult{}, nil, fmt.Errorf("computed grand total exceeds maximum %d", ledger.MaxLedgerAmountMinor)
	}
	return string(lm), res, dtoItems, nil
}

type splitPatchParams struct {
	AmountMinor  *int64
	PaidByUserID *string
	SplitMode    *string
	Participants []string
	ExactMinor   map[string]int64
	Percents     map[string]float64
	Shares       map[string]float64
	Items        []ExpenseItemDTO
	TaxMinor     *int64
	TipMinor     *int64
}

func (p splitPatchParams) hasExplicitSplitFields() bool {
	return p.SplitMode != nil ||
		p.Participants != nil ||
		p.ExactMinor != nil ||
		p.Percents != nil ||
		p.Shares != nil ||
		p.Items != nil ||
		p.TaxMinor != nil ||
		p.TipMinor != nil
}

func computeSplitsForPatch(
	existing sqlc.Expense,
	existingSplits []sqlc.ExpenseSplit,
	existingItems []sqlc.ExpenseItem,
	members groupMembersData,
	p splitPatchParams,
) (mode string, res ledger.SplitResult, dtoItems []ExpenseItemDTO, taxMinor int64, tipMinor int64, itemsReplaced bool, err error) {
	mode = existing.SplitMode
	if p.SplitMode != nil && strings.TrimSpace(*p.SplitMode) != "" {
		mode = strings.TrimSpace(*p.SplitMode)
	}
	lm := ledger.SplitMode(mode)
	if !lm.Valid() {
		return "", ledger.SplitResult{}, nil, 0, 0, false, fmt.Errorf("invalid split_mode %q", mode)
	}

	amount := existing.AmountMinor
	if p.AmountMinor != nil {
		amount = *p.AmountMinor
	}
	paidBy := existing.PaidByUserID
	if p.PaidByUserID != nil && strings.TrimSpace(*p.PaidByUserID) != "" {
		paidBy = strings.TrimSpace(*p.PaidByUserID)
	}
	taxMinor = existing.TaxMinor
	if p.TaxMinor != nil {
		taxMinor = *p.TaxMinor
	}
	tipMinor = existing.TipMinor
	if p.TipMinor != nil {
		tipMinor = *p.TipMinor
	}

	if err := validateOptionalTaxTip(taxMinor, tipMinor); err != nil {
		return "", ledger.SplitResult{}, nil, 0, 0, false, err
	}

	if lm != ledger.SplitItemized {
		if amount <= 0 {
			return "", ledger.SplitResult{}, nil, 0, 0, false, errors.New("amount_minor must be positive")
		}
		if amount > ledger.MaxLedgerAmountMinor {
			return "", ledger.SplitResult{}, nil, 0, 0, false, fmt.Errorf("amount_minor exceeds maximum %d", ledger.MaxLedgerAmountMinor)
		}
	} else {
		if amount < 0 {
			return "", ledger.SplitResult{}, nil, 0, 0, false, errors.New("amount_minor must be non-negative")
		}
		if amount > ledger.MaxLedgerAmountMinor {
			return "", ledger.SplitResult{}, nil, 0, 0, false, fmt.Errorf("amount_minor exceeds maximum %d", ledger.MaxLedgerAmountMinor)
		}
	}

	allowedExistingIDs := make(map[string]struct{}, len(existingItems))
	for _, it := range existingItems {
		allowedExistingIDs[it.ID] = struct{}{}
	}

	in := ledger.SplitInput{
		Mode:           lm,
		AmountMinor:    amount,
		PaidByUserID:   paidBy,
		TaxMinor:       taxMinor,
		TipMinor:       tipMinor,
		AllowedMembers: members.Set,
	}

	switch lm {
	case ledger.SplitPersonal:
		in.Participants = p.Participants
		in.ExactMinor = p.ExactMinor
		in.Percents = p.Percents
		in.Shares = p.Shares
	case ledger.SplitEqual:
		if p.Participants != nil {
			in.Participants = p.Participants
		} else if existing.SplitMode == string(ledger.SplitEqual) {
			in.Participants = make([]string, 0, len(existingSplits))
			for _, sp := range existingSplits {
				in.Participants = append(in.Participants, sp.UserID)
			}
		}
	case ledger.SplitExact:
		if p.ExactMinor != nil {
			in.ExactMinor = p.ExactMinor
		} else if existing.SplitMode == string(ledger.SplitExact) {
			in.ExactMinor = make(map[string]int64, len(existingSplits))
			for _, sp := range existingSplits {
				in.ExactMinor[sp.UserID] = sp.OwedMinor
			}
		}
	case ledger.SplitPercent:
		if p.Percents != nil {
			in.Percents = p.Percents
		} else if existing.SplitMode == string(ledger.SplitPercent) {
			in.Percents = make(map[string]float64, len(existingSplits))
			for _, sp := range existingSplits {
				in.Percents[sp.UserID] = sp.ShareValue
			}
		}
	case ledger.SplitShares:
		if p.Shares != nil {
			in.Shares = p.Shares
		} else if existing.SplitMode == string(ledger.SplitShares) {
			in.Shares = make(map[string]float64, len(existingSplits))
			for _, sp := range existingSplits {
				in.Shares[sp.UserID] = sp.ShareValue
			}
		}
	case ledger.SplitItemized:
		if p.Items != nil {
			if err := validateOptionalStoredItems(p.Items, members.Set); err != nil {
				return "", ledger.SplitResult{}, nil, 0, 0, false, err
			}
			itemsReplaced = true
			in.Items, dtoItems = toDomainItemsPreservingIDs(p.Items, allowedExistingIDs)
		} else if existing.SplitMode == string(ledger.SplitItemized) || len(existingItems) > 0 {
			existingDTO := make([]ExpenseItemDTO, 0, len(existingItems))
			for _, it := range existingItems {
				existingDTO = append(existingDTO, ExpenseItemDTO{
					ID:              it.ID,
					Name:            it.Name,
					AmountMinor:     it.AmountMinor,
					Quantity:        int(it.Quantity),
					AssignedUserIDs: parseStringSliceJSON(it.AssignedUserIdsJson),
					Category:        it.Category,
					AllocationMode:  string(ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode)))),
				})
			}
			in.Items, dtoItems = toDomainItemsPreservingIDs(existingDTO, allowedExistingIDs)
		}
		// When itemized tax/tip/items change without an explicit amount_minor, let ComputeSplits compute the new grand total.
		if p.AmountMinor == nil && p.hasExplicitSplitFields() {
			in.AmountMinor = 0
		}
	}

	expCurr := strings.TrimSpace(existing.Currency)
	if expCurr == "" {
		expCurr = ledger.DefaultCurrency
	}
	if lm != ledger.SplitItemized {
		if p.Items != nil {
			itemsReplaced = true
			if len(p.Items) > 0 {
				if err := validateOptionalStoredItems(p.Items, members.Set); err != nil {
					return "", ledger.SplitResult{}, nil, 0, 0, false, err
				}
				var domainItems []ledger.ExpenseItem
				domainItems, dtoItems = toDomainItemsPreservingIDs(p.Items, allowedExistingIDs)
				if lm == ledger.SplitPersonal {
					if err := validatePersonalItemsUnassigned(domainItems); err != nil {
						return "", ledger.SplitResult{}, nil, 0, 0, false, err
					}
					in.Items = domainItems
				}
				if err := ledger.ValidateItemsTotal(domainItems, taxMinor, tipMinor, amount, expCurr); err != nil {
					return "", ledger.SplitResult{}, nil, 0, 0, false, err
				}
			} else {
				dtoItems = nil
			}
		} else if len(existingItems) > 0 && (p.AmountMinor != nil || p.TaxMinor != nil || p.TipMinor != nil) {
			if err := ledger.ValidateItemsTotal(expenseItemsSQLToDomain(existingItems), taxMinor, tipMinor, amount, expCurr); err != nil {
				return "", ledger.SplitResult{}, nil, 0, 0, false, err
			}
		}
	}

	res, err = ledger.ComputeSplits(in)
	if err != nil {
		return "", ledger.SplitResult{}, nil, 0, 0, false, err
	}
	if res.TotalMinor > ledger.MaxLedgerAmountMinor {
		return "", ledger.SplitResult{}, nil, 0, 0, false, fmt.Errorf("computed grand total exceeds maximum %d", ledger.MaxLedgerAmountMinor)
	}
	return string(lm), res, dtoItems, taxMinor, tipMinor, itemsReplaced, nil
}

func formatAdjustmentSummary(kind ledger.AdjustmentKind, expDesc string, baselineTotal, updatedTotal, delta int64, affectedUserID, paidByUserID string, names map[string]string, currency string) string {
	if kind == ledger.AdjustmentReversal {
		return fmt.Sprintf("Reversal of %s: settled %s → %s (%s)",
			expDesc, ledger.FormatMinorCurrency(baselineTotal, currency), ledger.FormatMinorCurrency(0, currency), ledger.FormatSignedMinorCurrency(delta, currency))
	}
	if delta < 0 && affectedUserID != paidByUserID {
		return fmt.Sprintf("Edited from %s to %s (adjustment %s owed to %s)",
			ledger.FormatMinorCurrency(baselineTotal, currency), ledger.FormatMinorCurrency(updatedTotal, currency),
			ledger.FormatSignedMinorCurrency(-delta, currency), names[paidByUserID])
	}
	if delta > 0 && affectedUserID == paidByUserID {
		return fmt.Sprintf("Edited from %s to %s (adjustment %s owed to %s)",
			ledger.FormatMinorCurrency(baselineTotal, currency), ledger.FormatMinorCurrency(updatedTotal, currency),
			ledger.FormatSignedMinorCurrency(delta, currency), names[affectedUserID])
	}
	return fmt.Sprintf("Edited from %s to %s (adjustment %s)",
		ledger.FormatMinorCurrency(baselineTotal, currency), ledger.FormatMinorCurrency(updatedTotal, currency),
		ledger.FormatSignedMinorCurrency(delta, currency))
}

func (s *server) reconcileAdjustmentsTx(
	ctx context.Context,
	q *sqlc.Queries,
	groupID string,
	exp sqlc.Expense,
	owedByUser map[string]int64,
	actorUserID string,
	kind ledger.AdjustmentKind,
	names map[string]string,
	now string,
) (int64, string, error) {
	snaps, err := q.ListLatestSnapshotsForExpense(ctx, sqlc.ListLatestSnapshotsForExpenseParams{
		GroupID:   groupID,
		ExpenseID: exp.ID,
	})
	if err != nil {
		return 0, "", err
	}
	if len(snaps) == 0 {
		return 0, "", nil
	}

	deleted := exp.DeletedAt.Valid
	domainExp := ledger.Expense{
		ID:           exp.ID,
		Description:  exp.Description,
		ExpenseDate:  exp.ExpenseDate,
		AmountMinor:  exp.AmountMinor,
		Currency:     exp.Currency,
		PaidByUserID: exp.PaidByUserID,
		OwedByUser:   owedByUser,
		Deleted:      deleted,
	}

	updatedTotal := exp.AmountMinor
	updatedSplitsJSON := marshalJSONString(owedByUser, "{}")
	if deleted {
		updatedTotal = 0
		updatedSplitsJSON = "{}"
	}

	var (
		primaryDelta  int64
		primaryDetail string
	)
	for _, snap := range snaps {
		updatedNet := ledger.ExpenseUserNet(domainExp, snap.UserID)
		delta := updatedNet - snap.UserNetMinor
		if delta == 0 {
			if err := q.DeleteOpenAdjustment(ctx, sqlc.DeleteOpenAdjustmentParams{
				ExpenseID:      exp.ID,
				AffectedUserID: snap.UserID,
			}); err != nil {
				return 0, "", err
			}
			continue
		}

		summary := formatAdjustmentSummary(
			kind, expenseDisplayTitle(exp.Payee, exp.Description), snap.TotalMinor, updatedTotal, delta,
			snap.UserID, exp.PaidByUserID, names, exp.Currency,
		)
		if primaryDetail == "" || snap.UserID == exp.PaidByUserID {
			primaryDelta = delta
			primaryDetail = summary
		}

		existingAdj, lookupErr := q.GetOpenAdjustmentForExpenseUser(ctx, sqlc.GetOpenAdjustmentForExpenseUserParams{
			ExpenseID:      exp.ID,
			AffectedUserID: snap.UserID,
		})
		if lookupErr == nil {
			if _, err := q.UpdateOpenAdjustment(ctx, sqlc.UpdateOpenAdjustmentParams{
				Kind:                string(kind),
				UpdatedTotalMinor:   updatedTotal,
				UpdatedUserNetMinor: updatedNet,
				UpdatedSplitsJson:   updatedSplitsJSON,
				DeltaMinor:          delta,
				Summary:             summary,
				UpdatedAt:           now,
				ID:                  existingAdj.ID,
			}); err != nil {
				return 0, "", err
			}
			continue
		}
		if !errors.Is(lookupErr, sql.ErrNoRows) {
			return 0, "", lookupErr
		}

		if _, err := q.CreateAdjustment(ctx, sqlc.CreateAdjustmentParams{
			ID:                   db.NewID(),
			GroupID:              groupID,
			ExpenseID:            exp.ID,
			AffectedUserID:       snap.UserID,
			Kind:                 string(kind),
			BaselineCheckpointID: snap.UserCheckpointID,
			BaselineTotalMinor:   snap.TotalMinor,
			BaselineUserNetMinor: snap.UserNetMinor,
			BaselineSplitsJson:   snap.SplitsJson,
			UpdatedTotalMinor:    updatedTotal,
			UpdatedUserNetMinor:  updatedNet,
			UpdatedSplitsJson:    updatedSplitsJSON,
			DeltaMinor:           delta,
			Summary:              summary,
			SettledCheckpointID:  sql.NullString{},
			CreatedBy:            actorUserID,
			CreatedAt:            now,
			UpdatedAt:            now,
		}); err != nil {
			return 0, "", err
		}
	}

	return primaryDelta, primaryDetail, nil
}

func (s *server) stampCheckpointTx(
	ctx context.Context,
	q *sqlc.Queries,
	groupID string,
	userID string,
	settlementID string,
	settledDate string,
	now string,
) (sqlc.UserCheckpoint, error) {
	maxSeq, err := q.GetMaxUserCheckpointSeq(ctx, sqlc.GetMaxUserCheckpointSeqParams{
		GroupID: groupID,
		UserID:  userID,
	})
	if err != nil {
		return sqlc.UserCheckpoint{}, err
	}
	cp, err := q.CreateUserCheckpoint(ctx, sqlc.CreateUserCheckpointParams{
		ID:           db.NewID(),
		GroupID:      groupID,
		UserID:       userID,
		SettlementID: settlementID,
		Seq:          maxSeq + 1,
		SettledDate:  settledDate,
		CreatedAt:    now,
	})
	if err != nil {
		return sqlc.UserCheckpoint{}, err
	}

	// Load existing latest snapshots for this user so we don't re-snapshot already settled expenses.
	existingSnaps, err := q.ListLatestSnapshotsForUser(ctx, sqlc.ListLatestSnapshotsForUserParams{
		GroupID: groupID,
		UserID:  userID,
	})
	if err != nil {
		return sqlc.UserCheckpoint{}, err
	}
	hasSnap := make(map[string]struct{}, len(existingSnaps))
	for _, sn := range existingSnaps {
		hasSnap[sn.ExpenseID] = struct{}{}
	}

	expRows, err := q.ListGroupExpenses(ctx, groupID)
	if err != nil {
		return sqlc.UserCheckpoint{}, err
	}
	splitRows, err := q.ListGroupExpenseSplits(ctx, groupID)
	if err != nil {
		return sqlc.UserCheckpoint{}, err
	}
	splitsByExp := make(map[string][]sqlc.ExpenseSplit, len(expRows))
	for _, sp := range splitRows {
		splitsByExp[sp.ExpenseID] = append(splitsByExp[sp.ExpenseID], sp)
	}
	expByID := make(map[string]sqlc.Expense, len(expRows))
	for _, exp := range expRows {
		expByID[exp.ID] = exp
	}

	// 1. Snapshot every non-deleted expense involving userID with no snapshot yet.
	for _, exp := range expRows {
		if exp.DeletedAt.Valid {
			continue
		}
		if _, exists := hasSnap[exp.ID]; exists {
			continue
		}
		dom := expenseModelToDomain(exp, splitsByExp[exp.ID])
		if dom.PaidByUserID != userID && dom.OwedByUser[userID] == 0 {
			continue
		}
		if _, err := q.CreateExpenseUserSnapshot(ctx, sqlc.CreateExpenseUserSnapshotParams{
			ID:               db.NewID(),
			ExpenseID:        exp.ID,
			UserCheckpointID: cp.ID,
			UserID:           userID,
			Payee:            exp.Payee,
			Description:      exp.Description,
			Icon:             exp.Icon,
			Category:         exp.Category,
			ExpenseDate:      exp.ExpenseDate,
			TotalMinor:       exp.AmountMinor,
			PaidByUserID:     exp.PaidByUserID,
			OwedMinor:        dom.OwedByUser[userID],
			UserNetMinor:     ledger.ExpenseUserNet(dom, userID),
			SplitsJson:       marshalJSONString(dom.OwedByUser, "{}"),
			CreatedAt:        now,
		}); err != nil {
			return sqlc.UserCheckpoint{}, err
		}
	}

	// 2. Settle all open adjustments for userID and re-anchor snapshots to cp.
	openAdjs, err := q.ListOpenAdjustmentsForUser(ctx, sqlc.ListOpenAdjustmentsForUserParams{
		GroupID:        groupID,
		AffectedUserID: userID,
	})
	if err != nil {
		return sqlc.UserCheckpoint{}, err
	}
	for _, adj := range openAdjs {
		if err := q.SettleOpenAdjustment(ctx, sqlc.SettleOpenAdjustmentParams{
			SettledCheckpointID: sql.NullString{String: cp.ID, Valid: true},
			UpdatedAt:           now,
			ID:                  adj.ID,
		}); err != nil {
			return sqlc.UserCheckpoint{}, err
		}

		exp := expByID[adj.ExpenseID]
		if exp.DeletedAt.Valid {
			if _, err := q.CreateExpenseUserSnapshot(ctx, sqlc.CreateExpenseUserSnapshotParams{
				ID:               db.NewID(),
				ExpenseID:        exp.ID,
				UserCheckpointID: cp.ID,
				UserID:           userID,
				Payee:            exp.Payee,
				Description:      exp.Description,
				Icon:             exp.Icon,
				Category:         exp.Category,
				ExpenseDate:      exp.ExpenseDate,
				TotalMinor:       0,
				PaidByUserID:     exp.PaidByUserID,
				OwedMinor:        0,
				UserNetMinor:     0,
				SplitsJson:       "{}",
				CreatedAt:        now,
			}); err != nil {
				return sqlc.UserCheckpoint{}, err
			}
		} else {
			dom := expenseModelToDomain(exp, splitsByExp[exp.ID])
			if _, err := q.CreateExpenseUserSnapshot(ctx, sqlc.CreateExpenseUserSnapshotParams{
				ID:               db.NewID(),
				ExpenseID:        exp.ID,
				UserCheckpointID: cp.ID,
				UserID:           userID,
				Payee:            exp.Payee,
				Description:      exp.Description,
				Icon:             exp.Icon,
				Category:         exp.Category,
				ExpenseDate:      exp.ExpenseDate,
				TotalMinor:       exp.AmountMinor,
				PaidByUserID:     exp.PaidByUserID,
				OwedMinor:        dom.OwedByUser[userID],
				UserNetMinor:     ledger.ExpenseUserNet(dom, userID),
				SplitsJson:       marshalJSONString(dom.OwedByUser, "{}"),
				CreatedAt:        now,
			}); err != nil {
				return sqlc.UserCheckpoint{}, err
			}
		}
	}

	// 3. Mark all open settlements involving userID as settled under cp.
	openSts, err := q.ListOpenSettlementsForUser(ctx, sqlc.ListOpenSettlementsForUserParams{
		GroupID: groupID,
		UserID:  userID,
	})
	if err != nil {
		return sqlc.UserCheckpoint{}, err
	}
	for _, st := range openSts {
		if err := q.InsertSettlementUserCheckpoint(ctx, sqlc.InsertSettlementUserCheckpointParams{
			SettlementID:     st.ID,
			UserID:           userID,
			UserCheckpointID: cp.ID,
		}); err != nil {
			return sqlc.UserCheckpoint{}, err
		}
	}

	// 4. Snapshot every confirmed, non-deleted, unsnapshotted refund involving userID.
	// Pending refunds deliberately stay open across checkpoints until confirmed.
	existingRefundSnaps, err := q.ListLatestRefundSnapshotsForUser(ctx, sqlc.ListLatestRefundSnapshotsForUserParams{
		GroupID: groupID,
		UserID:  userID,
	})
	if err != nil {
		return sqlc.UserCheckpoint{}, err
	}
	hasRefundSnap := make(map[string]struct{}, len(existingRefundSnaps))
	for _, rs := range existingRefundSnaps {
		hasRefundSnap[rs.RefundID] = struct{}{}
	}
	groupRefunds, err := q.ListGroupRefunds(ctx, groupID)
	if err != nil {
		return sqlc.UserCheckpoint{}, err
	}
	for _, r := range groupRefunds {
		if r.DeletedAt.Valid || r.Status != string(ledger.RefundConfirmed) {
			continue
		}
		if _, exists := hasRefundSnap[r.ID]; exists {
			continue
		}
		domR := refundModelToDomain(r)
		if domR.ReceivedByUserID != userID && domR.CreditedByUser[userID] == 0 {
			continue
		}
		if _, err := q.CreateRefundUserSnapshot(ctx, sqlc.CreateRefundUserSnapshotParams{
			ID:               db.NewID(),
			RefundID:         r.ID,
			ExpenseID:        r.ExpenseID,
			UserCheckpointID: cp.ID,
			UserID:           userID,
			Description:      r.Description,
			RefundDate:       r.RefundDate,
			AmountMinor:      r.AmountMinor,
			ReceivedByUserID: r.ReceivedByUserID,
			CreditedMinor:    domR.CreditedByUser[userID],
			UserNetMinor:     ledger.RefundUserNet(domR, userID),
			SplitsJson:       r.SplitsJson,
			CreatedAt:        now,
		}); err != nil {
			return sqlc.UserCheckpoint{}, err
		}
	}

	return cp, nil
}

func groupReactions(rows []sqlc.Reaction, names map[string]string, callerID string) []ReactionGroupDTO {
	if len(rows) == 0 {
		return []ReactionGroupDTO{}
	}
	order := make([]string, 0)
	groups := make(map[string]*ReactionGroupDTO)
	for _, r := range rows {
		g, exists := groups[r.Emoji]
		if !exists {
			g = &ReactionGroupDTO{
				Emoji:     r.Emoji,
				UserIDs:   []string{},
				UserNames: []string{},
			}
			groups[r.Emoji] = g
			order = append(order, r.Emoji)
		}
		g.Count++
		g.UserIDs = append(g.UserIDs, r.UserID)
		g.UserNames = append(g.UserNames, names[r.UserID])
		if r.UserID == callerID {
			g.ReactedByMe = true
		}
	}
	out := make([]ReactionGroupDTO, 0, len(order))
	for _, emoji := range order {
		out = append(out, *groups[emoji])
	}
	return out
}

func checkpointToDTO(cp sqlc.UserCheckpoint) UserCheckpointDTO {
	return UserCheckpointDTO{
		ID:           cp.ID,
		UserID:       cp.UserID,
		SettlementID: cp.SettlementID,
		Seq:          int(cp.Seq),
		Label:        checkpointLabel(int(cp.Seq)),
		SettledDate:  cp.SettledDate,
		CreatedAt:    cp.CreatedAt,
	}
}

func adjustmentToDTO(
	adj sqlc.Adjustment,
	exp sqlc.Expense,
	cpByID map[string]sqlc.UserCheckpoint,
	names map[string]string,
) AdjustmentDTO {
	cp := cpByID[adj.BaselineCheckpointID]
	var (
		settledCPID    string
		settledCPSeq   int
		settledCPLabel string
		settledDate    string
	)
	if adj.SettledCheckpointID.Valid {
		settledCPID = adj.SettledCheckpointID.String
		if scp, ok := cpByID[settledCPID]; ok {
			settledCPSeq = int(scp.Seq)
			settledCPLabel = checkpointLabel(int(scp.Seq))
			settledDate = scp.SettledDate
		}
	}
	return AdjustmentDTO{
		ID:                      adj.ID,
		GroupID:                 adj.GroupID,
		ExpenseID:               adj.ExpenseID,
		ExpenseDate:             strings.TrimSpace(exp.ExpenseDate),
		Description:             expenseDisplayTitle(exp.Payee, exp.Description),
		Icon:                    exp.Icon,
		Category:                exp.Category,
		AffectedUserID:          adj.AffectedUserID,
		AffectedUserName:        names[adj.AffectedUserID],
		PaidByUserID:            exp.PaidByUserID,
		PaidByName:              names[exp.PaidByUserID],
		Kind:                    adj.Kind,
		BaselineCheckpointID:    adj.BaselineCheckpointID,
		BaselineCheckpointSeq:   int(cp.Seq),
		BaselineCheckpointLabel: checkpointLabel(int(cp.Seq)),
		BaselineSettledDate:     cp.SettledDate,
		BaselineTotalMinor:      adj.BaselineTotalMinor,
		BaselineUserNetMinor:    adj.BaselineUserNetMinor,
		BaselineSplits:          parseSplitsJSON(adj.BaselineSplitsJson),
		UpdatedTotalMinor:       adj.UpdatedTotalMinor,
		UpdatedUserNetMinor:     adj.UpdatedUserNetMinor,
		UpdatedSplits:           parseSplitsJSON(adj.UpdatedSplitsJson),
		DeltaMinor:              adj.DeltaMinor,
		Summary:                 adj.Summary,
		SettledCheckpointID:     settledCPID,
		SettledCheckpointSeq:    settledCPSeq,
		SettledCheckpointLabel:  settledCPLabel,
		SettledDate:             settledDate,
		CreatedBy:               adj.CreatedBy,
		CreatedAt:               adj.CreatedAt,
		UpdatedAt:               adj.UpdatedAt,
	}
}

func eventSortPriority(event string) int {
	switch event {
	case "created":
		return 0
	case "comment":
		return 1
	case "settled":
		return 2
	case "edited":
		return 3
	case "refund_created", "refund_converted":
		return 4
	case "refund_confirmed":
		return 5
	case "refund_updated":
		return 6
	case "refund_deleted":
		return 7
	case "refund_restored":
		return 8
	case "deleted":
		return 9
	case "restored":
		return 10
	default:
		return 11
	}
}

func (s *server) loadExpenseDetail(ctx context.Context, groupID, expenseID, callerID string) (ExpenseDetailDTO, error) {
	var detail ExpenseDetailDTO
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		d, err := s.loadExpenseDetailTx(ctx, q, groupID, expenseID, callerID)
		if err != nil {
			return err
		}
		detail = d
		return nil
	})
	return detail, err
}

func (s *server) loadExpenseDetailTx(ctx context.Context, q *sqlc.Queries, groupID, expenseID, callerID string) (ExpenseDetailDTO, error) {
	exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
		ID:      expenseID,
		GroupID: groupID,
	})
	if err != nil {
		return ExpenseDetailDTO{}, err
	}
	members, err := loadGroupMembersData(ctx, q, groupID)
	if err != nil {
		return ExpenseDetailDTO{}, err
	}
	splitRows, err := q.ListExpenseSplits(ctx, expenseID)
	if err != nil {
		return ExpenseDetailDTO{}, err
	}
	itemRows, err := q.ListExpenseItems(ctx, expenseID)
	if err != nil {
		return ExpenseDetailDTO{}, err
	}
	commentRows, err := q.ListExpenseComments(ctx, expenseID)
	if err != nil {
		return ExpenseDetailDTO{}, err
	}
	groupReactionRows, err := q.ListGroupReactions(ctx, groupID)
	if err != nil {
		return ExpenseDetailDTO{}, err
	}
	allSnaps, err := q.ListSnapshotsForExpense(ctx, sqlc.ListSnapshotsForExpenseParams{
		GroupID:   groupID,
		ExpenseID: expenseID,
	})
	if err != nil {
		return ExpenseDetailDTO{}, err
	}
	allAdjs, err := q.ListAdjustmentsForExpense(ctx, sqlc.ListAdjustmentsForExpenseParams{
		GroupID:   groupID,
		ExpenseID: expenseID,
	})
	if err != nil {
		return ExpenseDetailDTO{}, err
	}
	expRefundRows, err := q.ListExpenseRefunds(ctx, sqlc.ListExpenseRefundsParams{
		GroupID:   groupID,
		ExpenseID: expenseID,
	})
	if err != nil {
		return ExpenseDetailDTO{}, err
	}
	refundSnaps, err := q.ListRefundSnapshotsForExpense(ctx, sqlc.ListRefundSnapshotsForExpenseParams{
		GroupID:   groupID,
		ExpenseID: expenseID,
	})
	if err != nil {
		return ExpenseDetailDTO{}, err
	}
	cpRows, err := q.ListGroupCheckpoints(ctx, groupID)
	if err != nil {
		return ExpenseDetailDTO{}, err
	}
	actRows, err := q.ListEntityActivityLogs(ctx, sqlc.ListEntityActivityLogsParams{
		GroupID:    groupID,
		EntityType: "expense",
		EntityID:   expenseID,
	})
	if err != nil {
		return ExpenseDetailDTO{}, err
	}

	cpByID := make(map[string]sqlc.UserCheckpoint, len(cpRows))
	for _, cp := range cpRows {
		cpByID[cp.ID] = cp
	}

	var latestCallerCP *UserCheckpointDTO
	for _, cp := range cpRows {
		if cp.UserID != callerID {
			continue
		}
		dto := checkpointToDTO(cp)
		latestCallerCP = &dto
		break
	}

	settledRefundIDs := make(map[string]bool, len(refundSnaps))
	for _, rs := range refundSnaps {
		settledRefundIDs[rs.RefundID] = true
	}

	splits := make([]ExpenseSplitDTO, 0, len(splitRows))
	for _, sp := range splitRows {
		splits = append(splits, ExpenseSplitDTO{
			UserID:     sp.UserID,
			UserName:   members.Names[sp.UserID],
			OwedMinor:  sp.OwedMinor,
			ShareValue: sp.ShareValue,
		})
	}

	items := make([]ExpenseItemDTO, 0, len(itemRows))
	itemNames := make(map[string]string, len(itemRows))
	for _, it := range itemRows {
		items = append(items, ExpenseItemDTO{
			ID:              it.ID,
			Name:            it.Name,
			AmountMinor:     it.AmountMinor,
			Quantity:        int(it.Quantity),
			Category:        it.Category,
			AssignedUserIDs: parseStringSliceJSON(it.AssignedUserIdsJson),
			AllocationMode:  string(ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode)))),
		})
		itemNames[it.ID] = it.Name
	}

	priorQty := computePriorRefundedQuantities(expRefundRows, "", itemRows)
	refundableItems := make([]RefundableItemDTO, 0, len(items))
	for _, it := range items {
		if it.AllocationMode != string(ledger.ItemAllocationAssigned) || it.AmountMinor <= 0 {
			continue
		}
		refundedQty := priorQty[it.ID]
		remaining := it.Quantity - refundedQty
		if remaining < 0 {
			remaining = 0
		}
		refundableItems = append(refundableItems, RefundableItemDTO{
			ExpenseItemID:     it.ID,
			Name:              it.Name,
			AmountMinor:       it.AmountMinor,
			Quantity:          it.Quantity,
			RefundedQuantity:  refundedQty,
			RemainingQuantity: remaining,
			AssignedUserIDs:   it.AssignedUserIDs,
		})
	}

	refunds := make([]RefundDTO, 0, len(expRefundRows))
	for _, r := range expRefundRows {
		if r.DeletedAt.Valid {
			continue
		}
		refunds = append(refunds, refundToDTO(
			r, expenseDisplayTitle(exp.Payee, exp.Description), itemNames, members.Names, callerID, latestCallerCP, settledRefundIDs[r.ID],
		))
	}

	var expReactionsRaw []sqlc.Reaction
	commentReactionsRaw := make(map[string][]sqlc.Reaction)
	for _, r := range groupReactionRows {
		switch r.EntityType {
		case "expense":
			if r.EntityID == expenseID {
				expReactionsRaw = append(expReactionsRaw, r)
			}
		case "comment":
			commentReactionsRaw[r.EntityID] = append(commentReactionsRaw[r.EntityID], r)
		}
	}

	comments := make([]ExpenseCommentDTO, 0, len(commentRows))
	for _, c := range commentRows {
		comments = append(comments, ExpenseCommentDTO{
			ID:        c.ID,
			ExpenseID: c.ExpenseID,
			UserID:    c.UserID,
			UserName:  members.Names[c.UserID],
			Body:      c.Body,
			CreatedAt: c.CreatedAt,
			Reactions: groupReactions(commentReactionsRaw[c.ID], members.Names, callerID),
		})
	}

	owedByUser := make(map[string]int64, len(splitRows))
	for _, sp := range splitRows {
		owedByUser[sp.UserID] = sp.OwedMinor
	}
	participantIDs := make(map[string]struct{}, len(splitRows)+1)
	if exp.PaidByUserID != "" {
		participantIDs[exp.PaidByUserID] = struct{}{}
	}
	for uid, owed := range owedByUser {
		if owed > 0 {
			participantIDs[uid] = struct{}{}
		}
	}
	_, callerIsParticipant := participantIDs[callerID]

	var latestCallerSnap *ExpenseSnapshotDTO
	settledUsers := make(map[string]struct{}, len(participantIDs))
	history := make([]HistoryEntryDTO, 0, len(actRows)+len(allSnaps))
	for _, sn := range allSnaps {
		if _, isParticipant := participantIDs[sn.UserID]; isParticipant {
			settledUsers[sn.UserID] = struct{}{}
		} else if !callerIsParticipant {
			continue
		}
		if sn.UserID != callerID {
			if !callerIsParticipant {
				if _, isParticipant := participantIDs[sn.UserID]; isParticipant {
					actorName := strings.TrimSpace(members.Names[sn.UserID])
					if actorName == "" {
						actorName = "Member"
					}
					cpLbl := checkpointLabel(int(sn.CheckpointSeq))
					settledText := fmt.Sprintf("%s settled in checkpoint %s on %s at %s",
						actorName, cpLbl, sn.CheckpointSettledDate, ledger.FormatMinorCurrency(sn.TotalMinor, exp.Currency))
					history = append(history, HistoryEntryDTO{
						ID:              sn.ID,
						Event:           "settled",
						Summary:         settledText,
						Detail:          settledText,
						ActorUserID:     sn.UserID,
						ActorName:       actorName,
						CheckpointLabel: cpLbl,
						CreatedAt:       sn.CreatedAt,
					})
				}
			}
			continue
		}
		snapCat := strings.TrimSpace(sn.Category)
		if snapCat == "" {
			snapCat = strings.TrimSpace(exp.Category)
		}
		if snapCat == "" {
			snapCat = ledger.DefaultFallbackCategory
		}
		dto := ExpenseSnapshotDTO{
			ID:                    sn.ID,
			ExpenseID:             sn.ExpenseID,
			UserCheckpointID:      sn.UserCheckpointID,
			CheckpointSeq:         int(sn.CheckpointSeq),
			CheckpointLabel:       checkpointLabel(int(sn.CheckpointSeq)),
			CheckpointSettledDate: sn.CheckpointSettledDate,
			UserID:                sn.UserID,
			Payee:                 sn.Payee,
			Description:           sn.Description,
			Icon:                  sn.Icon,
			Category:              snapCat,
			ExpenseDate:           sn.ExpenseDate,
			TotalMinor:            sn.TotalMinor,
			PaidByUserID:          sn.PaidByUserID,
			PaidByName:            members.Names[sn.PaidByUserID],
			OwedMinor:             sn.OwedMinor,
			UserNetMinor:          sn.UserNetMinor,
			Splits:                parseSplitsJSON(sn.SplitsJson),
			CreatedAt:             sn.CreatedAt,
		}
		snapCopy := dto
		latestCallerSnap = &snapCopy

		settledText := fmt.Sprintf("Settled in checkpoint %s on %s at %s",
			dto.CheckpointLabel, dto.CheckpointSettledDate, ledger.FormatMinorCurrency(dto.TotalMinor, exp.Currency))
		history = append(history, HistoryEntryDTO{
			ID:              sn.ID,
			Event:           "settled",
			Summary:         settledText,
			Detail:          settledText,
			ActorUserID:     callerID,
			ActorName:       members.Names[callerID],
			CheckpointLabel: dto.CheckpointLabel,
			CreatedAt:       sn.CreatedAt,
		})
	}

	adjs := make([]AdjustmentDTO, 0, len(allAdjs))
	var openCallerAdj *AdjustmentDTO
	for _, adj := range allAdjs {
		dto := adjustmentToDTO(adj, exp, cpByID, members.Names)
		adjs = append(adjs, dto)
		if !adj.SettledCheckpointID.Valid {
			delete(settledUsers, adj.AffectedUserID)
			if adj.AffectedUserID == callerID {
				adjCopy := dto
				openCallerAdj = &adjCopy
			}
		}
	}

	settledNames := make([]string, 0, len(settledUsers))
	openNames := make([]string, 0, len(participantIDs)-len(settledUsers))
	for uid := range participantIDs {
		name := strings.TrimSpace(members.Names[uid])
		if name == "" {
			name = "Member"
		}
		if _, settled := settledUsers[uid]; settled {
			settledNames = append(settledNames, name)
		} else {
			openNames = append(openNames, name)
		}
	}
	compareNames := func(a, b string) int {
		if c := strings.Compare(strings.ToLower(a), strings.ToLower(b)); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	}
	slices.SortFunc(settledNames, compareNames)
	slices.SortFunc(openNames, compareNames)

	settlementStatus := "open"
	if len(participantIDs) > 0 && len(settledNames) == len(participantIDs) {
		settlementStatus = "settled"
	} else if len(settledNames) > 0 {
		settlementStatus = "partially_settled"
	}
	if len(settledNames) == 0 {
		settledNames = nil
	}
	if len(openNames) == 0 {
		openNames = nil
	}

	hasCreatedLog := false
	seenRefundCreatedIDs := make(map[string]bool)
	var (
		earliestEditCreatedAt  string
		earliestEditID         string
		earliestEditBeforeJSON string
	)
	for _, a := range actRows {
		beforeStr := ""
		if a.BeforeJson.Valid {
			beforeStr = a.BeforeJson.String
		}
		afterStr := ""
		if a.AfterJson.Valid {
			afterStr = a.AfterJson.String
		}
		detail := a.Summary
		switch a.Action {
		case "created":
			hasCreatedLog = true
			if afterStr != "" {
				var st expenseAuditState
				if json.Unmarshal([]byte(afterStr), &st) == nil && st.ExpenseDate != "" && st.AmountMinor > 0 {
					detail = fmt.Sprintf("Created on %s at %s", st.ExpenseDate, ledger.FormatMinorCurrency(st.AmountMinor, exp.Currency))
				}
			}
		case "edited":
			if beforeStr != "" {
				if earliestEditBeforeJSON == "" ||
					a.CreatedAt < earliestEditCreatedAt ||
					(a.CreatedAt == earliestEditCreatedAt && a.ID < earliestEditID) {
					earliestEditCreatedAt = a.CreatedAt
					earliestEditID = a.ID
					earliestEditBeforeJSON = beforeStr
				}
			}
			if beforeStr != "" && afterStr != "" {
				var before, after expenseAuditState
				if json.Unmarshal([]byte(beforeStr), &before) == nil && json.Unmarshal([]byte(afterStr), &after) == nil {
					if after.AdjDetail != "" {
						detail = after.AdjDetail
					} else if before.AmountMinor != after.AmountMinor {
						detail = fmt.Sprintf("Edited from %s to %s", ledger.FormatMinorCurrency(before.AmountMinor, exp.Currency), ledger.FormatMinorCurrency(after.AmountMinor, exp.Currency))
					} else if !maps.Equal(before.Metadata, after.Metadata) {
						detail = "Updated metadata"
					}
				}
			}
		}
		summary := a.Summary
		switch a.Action {
		case "refund_created", "refund_confirmed", "refund_converted":
			parentTitle := expenseDisplayTitle(exp.Payee, exp.Description)
			if strings.HasSuffix(summary, " refund on ") {
				summary = strings.TrimSpace(summary)
				if parentTitle != "" {
					summary += " " + parentTitle
				} else {
					summary = strings.TrimSuffix(summary, " on")
				}
			}
			if afterStr != "" {
				var rs struct {
					refundAuditState
					SourceExpenseID string `json:"source_expense_id,omitempty"`
					IsSettled       bool   `json:"is_settled,omitempty"`
					UsedMinimalForm bool   `json:"used_minimal_form,omitempty"`
				}
				if json.Unmarshal([]byte(afterStr), &rs) == nil {
					if (a.Action == "refund_created" || a.Action == "refund_converted") && rs.RefundID != "" {
						seenRefundCreatedIDs[rs.RefundID] = true
					}
					if rs.AmountMinor > 0 {
						label := "Refund"
						if a.Action == "refund_converted" {
							label = "Converted refund"
						} else if rs.Status == string(ledger.RefundPending) {
							label = "Pending refund"
						} else if a.Action == "refund_confirmed" {
							label = "Confirmed refund"
						}
						refundDesc := strings.TrimSpace(rs.Description)
						if refundDesc == "" || refundDesc == "Refund:" {
							if parentTitle != "" {
								refundDesc = "Refund: " + parentTitle
							} else {
								refundDesc = ""
							}
						}
						if refundDesc != "" {
							detail = fmt.Sprintf("%s of %s on %s (%s)",
								label, ledger.FormatMinorCurrency(rs.AmountMinor, exp.Currency), rs.RefundDate, refundDesc)
						} else {
							detail = fmt.Sprintf("%s of %s on %s",
								label, ledger.FormatMinorCurrency(rs.AmountMinor, exp.Currency), rs.RefundDate)
						}
						if a.Action == "refund_converted" {
							if rs.IsSettled {
								detail += " · historical snapshots swapped in place"
							}
							if rs.UsedMinimalForm {
								detail += " · minimal net-transfer form"
							}
						}
					}
				}
			}
		}
		history = append(history, HistoryEntryDTO{
			ID:          a.ID,
			Event:       a.Action,
			Summary:     summary,
			Detail:      detail,
			ActorUserID: a.ActorUserID,
			ActorName:   members.Names[a.ActorUserID],
			BeforeJSON:  beforeStr,
			AfterJSON:   afterStr,
			CreatedAt:   a.CreatedAt,
		})
	}

	expCategory := strings.TrimSpace(exp.Category)
	if expCategory == "" {
		expCategory = ledger.DefaultFallbackCategory
	}
	origAmt, origCurr, fxRate, fxRateDate, fxSource := fxFieldsFromSQL(
		exp.OriginalAmountMinor, exp.OriginalCurrency, exp.FxRate, exp.FxRateDate, exp.FxSource,
	)
	expTags := parseTagsJSON(exp.TagsJson)
	expMeta := parseMetadataJSON(exp.MetadataJson)
	parentTitle := expenseDisplayTitle(exp.Payee, exp.Description)

	// Synthesize per-item imported history entries when a multi-row import batch skipped
	// individual activity_logs rows to avoid flooding the group activity feed.
	if !hasCreatedLog {
		actorName := strings.TrimSpace(members.Names[exp.CreatedBy])
		if actorName == "" {
			actorName = "Member"
		}
		auditState := expenseAuditState{
			Payee:               exp.Payee,
			Description:         exp.Description,
			Icon:                exp.Icon,
			ExpenseDate:         exp.ExpenseDate,
			AmountMinor:         exp.AmountMinor,
			Currency:            exp.Currency,
			OriginalAmountMinor: origAmt,
			OriginalCurrency:    origCurr,
			FXRate:              fxRate,
			FXRateDate:          fxRateDate,
			FXSource:            fxSource,
			PaidByUserID:        exp.PaidByUserID,
			SplitMode:           exp.SplitMode,
			Splits:              owedByUser,
			Category:            expCategory,
			Tags:                expTags,
			Metadata:            expMeta,
			ReceiptURI:          exp.ReceiptUri.String,
		}
		if earliestEditBeforeJSON != "" {
			var beforeState expenseAuditState
			if json.Unmarshal([]byte(earliestEditBeforeJSON), &beforeState) == nil &&
				(beforeState.AmountMinor > 0 || strings.TrimSpace(beforeState.ExpenseDate) != "") {
				if strings.TrimSpace(beforeState.Currency) == "" {
					beforeState.Currency = exp.Currency
				}
				if strings.TrimSpace(beforeState.ExpenseDate) == "" {
					beforeState.ExpenseDate = exp.ExpenseDate
				}
				beforeState.Deleted = false
				beforeState.AdjDeltaMinor = 0
				beforeState.AdjDetail = ""
				auditState = beforeState
			}
		}
		importedTitle := expenseDisplayTitle(auditState.Payee, auditState.Description)
		if importedTitle == "" {
			importedTitle = "expense"
		}
		amtFormatted := ledger.FormatMinorCurrencyGrouped(auditState.AmountMinor, auditState.Currency)
		history = append(history, HistoryEntryDTO{
			ID:          "imported-" + exp.ID,
			Event:       "created",
			Summary:     fmt.Sprintf("%s imported %s (%s)", actorName, importedTitle, amtFormatted),
			Detail:      fmt.Sprintf("Imported on %s at %s", auditState.ExpenseDate, amtFormatted),
			ActorUserID: exp.CreatedBy,
			ActorName:   actorName,
			AfterJSON:   marshalJSONString(auditState, "{}"),
			CreatedAt:   exp.CreatedAt,
		})
	}

	for _, r := range expRefundRows {
		if seenRefundCreatedIDs[r.ID] {
			continue
		}
		actorName := strings.TrimSpace(members.Names[r.CreatedBy])
		if actorName == "" {
			actorName = "Member"
		}
		amtFormatted := ledger.FormatMinorCurrencyGrouped(r.AmountMinor, r.Currency)
		summary := fmt.Sprintf("%s imported a %s refund on %s", actorName, amtFormatted, parentTitle)
		if parentTitle == "" {
			summary = fmt.Sprintf("%s imported a %s refund", actorName, amtFormatted)
		}
		refundDesc := strings.TrimSpace(r.Description)
		if refundDesc == "" || refundDesc == "Refund:" {
			if parentTitle != "" {
				refundDesc = "Refund: " + parentTitle
			} else {
				refundDesc = ""
			}
		}
		detail := fmt.Sprintf("Refund of %s on %s", amtFormatted, r.RefundDate)
		if refundDesc != "" {
			detail = fmt.Sprintf("Refund of %s on %s (%s)", amtFormatted, r.RefundDate, refundDesc)
		}
		auditAfter := buildRefundAuditState(r, parseSplitsJSON(r.SplitsJson))
		auditAfter.Deleted = false
		history = append(history, HistoryEntryDTO{
			ID:          "imported-refund-" + r.ID,
			Event:       "refund_created",
			Summary:     summary,
			Detail:      detail,
			ActorUserID: r.CreatedBy,
			ActorName:   actorName,
			AfterJSON:   marshalJSONString(auditAfter, "{}"),
			CreatedAt:   r.CreatedAt,
		})
	}

	bulkRecurringRows, err := q.ListGroupRecurringBulkActivityLogs(ctx, groupID)
	if err != nil {
		return ExpenseDetailDTO{}, err
	}
	for _, a := range bulkRecurringRows {
		if !a.AfterJson.Valid || !strings.Contains(a.AfterJson.String, expenseID) {
			continue
		}
		var bs recurringBulkLinkAuditState
		if json.Unmarshal([]byte(a.AfterJson.String), &bs) != nil {
			continue
		}
		var matched *recurringBulkLinkItem
		for i := range bs.Expenses {
			if bs.Expenses[i].ExpenseID == expenseID {
				matched = &bs.Expenses[i]
				break
			}
		}
		if matched == nil {
			continue
		}
		actorName := strings.TrimSpace(members.Names[a.ActorUserID])
		if actorName == "" {
			actorName = "Member"
		}
		ruleTitle := strings.TrimSpace(bs.RecurringRuleTitle)
		if ruleTitle == "" {
			ruleTitle = "recurring bill"
		}
		expTitle := strings.TrimSpace(matched.Title)
		if expTitle == "" {
			expTitle = parentTitle
		}
		if expTitle == "" {
			expTitle = "expense"
		}
		if a.Action == "recurring_unlinked" {
			summary := fmt.Sprintf("%s unlinked %s from recurring %s", actorName, expTitle, ruleTitle)
			detail := fmt.Sprintf("Unlinked from %s (bulk unlink of %d expenses)", ruleTitle, bs.Count)
			beforeAudit := recurringLinkAuditState{
				ExpenseID:          expenseID,
				RecurringRuleID:    bs.RecurringRuleID,
				RecurringRuleTitle: bs.RecurringRuleTitle,
			}
			afterAudit := recurringLinkAuditState{
				ExpenseID:             expenseID,
				PreviousRecurringRule: bs.RecurringRuleID,
			}
			history = append(history, HistoryEntryDTO{
				ID:          "bulk-unlink-" + a.ID + "-" + expenseID,
				Event:       "recurring_unlinked",
				Summary:     summary,
				Detail:      detail,
				ActorUserID: a.ActorUserID,
				ActorName:   actorName,
				BeforeJSON:  marshalJSONString(beforeAudit, "{}"),
				AfterJSON:   marshalJSONString(afterAudit, "{}"),
				CreatedAt:   a.CreatedAt,
			})
			continue
		}
		summary := fmt.Sprintf("%s linked %s to recurring %s", actorName, expTitle, ruleTitle)
		detail := fmt.Sprintf("Linked to %s (bulk link of %d expenses)", ruleTitle, bs.Count)
		if matched.PreviousRecurringRuleID != "" {
			prevLabel := strings.TrimSpace(matched.PreviousRecurringRuleTitle)
			if prevLabel == "" {
				prevLabel = "another rule"
			}
			detail = fmt.Sprintf("Reassigned from %s to %s (bulk link of %d expenses)", prevLabel, ruleTitle, bs.Count)
		}
		beforeAudit := recurringLinkAuditState{
			ExpenseID:          expenseID,
			RecurringRuleID:    matched.PreviousRecurringRuleID,
			RecurringRuleTitle: matched.PreviousRecurringRuleTitle,
		}
		afterAudit := recurringLinkAuditState{
			ExpenseID:             expenseID,
			RecurringRuleID:       bs.RecurringRuleID,
			RecurringRuleTitle:    bs.RecurringRuleTitle,
			PreviousRecurringRule: matched.PreviousRecurringRuleID,
		}
		history = append(history, HistoryEntryDTO{
			ID:          "bulk-link-" + a.ID + "-" + expenseID,
			Event:       "recurring_linked",
			Summary:     summary,
			Detail:      detail,
			ActorUserID: a.ActorUserID,
			ActorName:   actorName,
			BeforeJSON:  marshalJSONString(beforeAudit, "{}"),
			AfterJSON:   marshalJSONString(afterAudit, "{}"),
			CreatedAt:   a.CreatedAt,
		})
	}

	bulkEditRows, err := q.ListGroupBulkEditActivityLogs(ctx, groupID)
	if err != nil {
		return ExpenseDetailDTO{}, err
	}
	for _, a := range bulkEditRows {
		if !a.AfterJson.Valid || !strings.Contains(a.AfterJson.String, expenseID) {
			continue
		}
		var bs bulkEditAuditState
		if json.Unmarshal([]byte(a.AfterJson.String), &bs) != nil {
			continue
		}
		var matched *bulkEditExpenseItem
		for i := range bs.Expenses {
			if bs.Expenses[i].ExpenseID == expenseID {
				matched = &bs.Expenses[i]
				break
			}
		}
		if matched == nil {
			continue
		}
		actorName := strings.TrimSpace(members.Names[a.ActorUserID])
		if actorName == "" {
			actorName = "Member"
		}
		expTitle := strings.TrimSpace(matched.Title)
		if expTitle == "" {
			expTitle = parentTitle
		}
		if expTitle == "" {
			expTitle = "expense"
		}
		changesSummary := strings.TrimSpace(bs.ChangesSummary)
		if changesSummary == "" {
			changesSummary = "Updated metadata"
		}
		history = append(history, HistoryEntryDTO{
			ID:          "bulk-edit-" + a.ID + "-" + expenseID,
			Event:       "edited",
			Summary:     fmt.Sprintf("%s edited %s", actorName, expTitle),
			Detail:      fmt.Sprintf("%s (bulk edit of %d expenses)", changesSummary, bs.Count),
			ActorUserID: a.ActorUserID,
			ActorName:   actorName,
			CreatedAt:   a.CreatedAt,
		})
	}

	slices.SortFunc(history, func(a, b HistoryEntryDTO) int {
		if c := strings.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
			return c
		}
		pa, pb := eventSortPriority(a.Event), eventSortPriority(b.Event)
		if pa < pb {
			return -1
		}
		if pa > pb {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})

	domExp := expenseModelToDomain(exp, splitRows)
	var receiptURI, deletedAt, recurringRuleID string
	if exp.ReceiptUri.Valid {
		receiptURI = exp.ReceiptUri.String
	}
	if exp.DeletedAt.Valid {
		deletedAt = exp.DeletedAt.String
	}
	if exp.RecurringRuleID.Valid {
		recurringRuleID = exp.RecurringRuleID.String
	}

	attRows, err := q.ListExpenseAttachments(ctx, exp.ID)
	if err != nil {
		return ExpenseDetailDTO{}, err
	}
	receiptAttachments := make([]ReceiptAttachmentDTO, 0, len(attRows))
	for _, row := range attRows {
		attID := row.AttachmentID
		if attID == "" {
			if parsedID, parseErr := storage.ParseLocalURI(row.AttachmentUri); parseErr == nil {
				attID = parsedID
			}
		}
		if attID == "" {
			continue
		}
		ct := row.ContentType
		if ct == "" {
			ct = storage.ContentTypeForExt(attID)
		}
		receiptAttachments = append(receiptAttachments, ReceiptAttachmentDTO{
			AttachmentID: attID,
			ReceiptURI:   row.AttachmentUri,
			PreviewURL:   "/api/attachments/" + attID,
			ContentType:  ct,
			SizeBytes:    row.SizeBytes,
		})
	}
	if len(receiptAttachments) == 0 && receiptURI != "" {
		if attID, parseErr := storage.ParseLocalURI(receiptURI); parseErr == nil {
			receiptAttachments = append(receiptAttachments, ReceiptAttachmentDTO{
				AttachmentID: attID,
				ReceiptURI:   receiptURI,
				PreviewURL:   "/api/attachments/" + attID,
				ContentType:  storage.ContentTypeForExt(attID),
			})
		}
	}

	var canonicalCat func(string) string
	if grp, err := q.GetGroupByID(ctx, groupID); err == nil {
		canonicalCat = makeCanonicalCategoryFn(parseGroupCategoriesJSON(grp.CategoriesJson))
	}
	catAlloc := allocateExpenseCategoriesWithLog(exp, itemRows, canonicalCat)
	categoryBreakdown := categorySlicesToDTO(catAlloc, expCategory)

	return ExpenseDetailDTO{
		ID:                      exp.ID,
		GroupID:                 exp.GroupID,
		Payee:                   exp.Payee,
		Description:             exp.Description,
		Icon:                    exp.Icon,
		Category:                expCategory,
		CategoryBreakdown:       categoryBreakdown,
		Tags:                    parseTagsJSON(exp.TagsJson),
		Metadata:                parseMetadataJSON(exp.MetadataJson),
		ExpenseDate:             exp.ExpenseDate,
		AmountMinor:             exp.AmountMinor,
		Currency:                exp.Currency,
		OriginalAmountMinor:     origAmt,
		OriginalCurrency:        origCurr,
		FXRate:                  fxRate,
		FXRateDate:              fxRateDate,
		FXSource:                fxSource,
		PaidByUserID:            exp.PaidByUserID,
		PaidByName:              members.Names[exp.PaidByUserID],
		SplitMode:               exp.SplitMode,
		TaxMinor:                exp.TaxMinor,
		TipMinor:                exp.TipMinor,
		ReceiptURI:              receiptURI,
		ReceiptAttachments:      receiptAttachments,
		DeletedAt:               deletedAt,
		CreatedBy:               exp.CreatedBy,
		CreatedAt:               exp.CreatedAt,
		UpdatedAt:               exp.UpdatedAt,
		UserNetMinor:            ledger.ExpenseUserNet(domExp, callerID),
		Splits:                  splits,
		Items:                   items,
		Comments:                comments,
		Reactions:               groupReactions(expReactionsRaw, members.Names, callerID),
		LatestSnapshot:          latestCallerSnap,
		CallerIsParticipant:     callerIsParticipant,
		SettlementStatus:        settlementStatus,
		SettledParticipantNames: settledNames,
		OpenParticipantNames:    openNames,
		OpenAdjustment:          openCallerAdj,
		Adjustments:             adjs,
		Refunds:                 refunds,
		RefundableItems:         refundableItems,
		History:                 history,
		RecurringRuleID:         recurringRuleID,
	}, nil
}
