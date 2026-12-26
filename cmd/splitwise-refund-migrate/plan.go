package main

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

const (
	planSchemaVersion  = 1
	maxRefundNoteRunes = 500
)

// MigrationPlan is the reviewable JSON document emitted by scan/add and consumed by apply.
type MigrationPlan struct {
	SchemaVersion int         `json:"schema_version"`
	GeneratedAt   string      `json:"generated_at"`
	GroupID       string      `json:"group_id"`
	GroupName     string      `json:"group_name,omitempty"`
	Currency      string      `json:"currency,omitempty"`
	Entries       []PlanEntry `json:"entries"`
}

// PlanEntry describes a single candidate or manually added reverse-expense-to-refund conversion.
// For minimal manual entries in apply, only Approve, ReverseExpenseID, and ParentExpenseID are required.
type PlanEntry struct {
	Approve bool `json:"approve"`

	ReverseExpenseID string `json:"reverse_expense_id"`
	ParentExpenseID  string `json:"parent_expense_id"`

	// Optional manual override requesting minimal net-transfer form (amount = debt, credited = positive nets).
	UseMinimalForm bool `json:"use_minimal_form,omitempty"`

	// Proposed refund fields. When omitted on a manual approved entry in apply, they are auto-derived from the DB.
	ProposedAmountMinor      int64            `json:"proposed_amount_minor,omitempty"`
	ProposedReceivedByUserID string           `json:"proposed_received_by_user_id,omitempty"`
	ProposedReceivedByName   string           `json:"proposed_received_by_name,omitempty"`
	ProposedMode             string           `json:"proposed_mode,omitempty"`
	ProposedCreditedByUser   map[string]int64 `json:"proposed_credited_by_user,omitempty"`
	ProposedNote             string           `json:"proposed_note,omitempty"`

	// Review/display metadata populated by scan and add.
	RevDescription         string   `json:"rev_description,omitempty"`
	RevDate                string   `json:"rev_date,omitempty"`
	RevAmountMinor         int64    `json:"rev_amount_minor,omitempty"`
	RevAmountDisplay       string   `json:"rev_amount_display,omitempty"`
	RevPaidByUserID        string   `json:"rev_paid_by_user_id,omitempty"`
	RevPaidByName          string   `json:"rev_paid_by_name,omitempty"`
	SplitwiseID            string   `json:"splitwise_id,omitempty"`
	ParentDescription      string   `json:"parent_description,omitempty"`
	ParentDate             string   `json:"parent_date,omitempty"`
	ParentAmountMinor      int64    `json:"parent_amount_minor,omitempty"`
	ParentAmountDisplay    string   `json:"parent_amount_display,omitempty"`
	ParentPaidByName       string   `json:"parent_paid_by_name,omitempty"`
	ParentRemainingMinor   int64    `json:"parent_remaining_minor,omitempty"`
	ParentRemainingDisplay string   `json:"parent_remaining_display,omitempty"`
	DayDiff                *int     `json:"day_diff,omitempty"`
	TokenOverlap           float64  `json:"token_overlap,omitempty"`
	IsSettled              bool     `json:"is_settled"`
	SnapshotCount          int      `json:"snapshot_count,omitempty"`
	CheckpointIDs          []string `json:"checkpoint_ids,omitempty"`
	Eligible               bool     `json:"eligible"`
	Confidence             string   `json:"confidence,omitempty"`
	Signals                []string `json:"signals,omitempty"`
	Warnings               []string `json:"warnings,omitempty"`
}

type dbGroup struct {
	ID       string
	Name     string
	Currency string
}

type dbExpense struct {
	ID                  string
	GroupID             string
	Description         string
	Payee               string
	ExpenseDate         string
	AmountMinor         int64
	Currency            string
	PaidByUserID        string
	SplitMode           string
	MetadataJSON        string
	OriginalAmountMinor sql.NullInt64
	OriginalCurrency    sql.NullString
	FXRate              sql.NullString
	FXRateDate          sql.NullString
	FXSource            string
	DeletedAt           sql.NullString
	CreatedBy           string
	CreatedAt           string
	UpdatedAt           string
	OwedByUser          map[string]int64
}

func (e dbExpense) toLedger() ledger.Expense {
	return ledger.Expense{
		ID:           e.ID,
		Description:  e.Description,
		ExpenseDate:  e.ExpenseDate,
		AmountMinor:  e.AmountMinor,
		Currency:     e.Currency,
		PaidByUserID: e.PaidByUserID,
		OwedByUser:   e.OwedByUser,
		Deleted:      e.DeletedAt.Valid,
	}
}

func (e dbExpense) displayTitle() string {
	if p := strings.TrimSpace(e.Payee); p != "" && strings.TrimSpace(e.Description) != "" {
		if strings.EqualFold(p, strings.TrimSpace(e.Description)) {
			return p
		}
		return p + " - " + strings.TrimSpace(e.Description)
	}
	if p := strings.TrimSpace(e.Payee); p != "" {
		return p
	}
	return strings.TrimSpace(e.Description)
}

func (e dbExpense) refundDescription() string {
	if d := strings.TrimSpace(e.Description); d != "" {
		return d
	}
	if p := strings.TrimSpace(e.Payee); p != "" {
		return p
	}
	return "Refund"
}

func (e dbExpense) splitwiseID() string {
	if strings.TrimSpace(e.MetadataJSON) == "" {
		return ""
	}
	var meta map[string]any
	dec := json.NewDecoder(strings.NewReader(e.MetadataJSON))
	dec.UseNumber()
	if err := dec.Decode(&meta); err != nil {
		return ""
	}
	raw, ok := meta["splitwise_id"]
	if !ok || raw == nil {
		return ""
	}
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		return strings.TrimSpace(v.String())
	default:
		return strings.TrimSpace(fmt.Sprint(v))
	}
}

type dbRefund struct {
	ID               string
	GroupID          string
	ExpenseID        string
	Description      string
	RefundDate       string
	AmountMinor      int64
	Currency         string
	ReceivedByUserID string
	Mode             string
	SplitsJSON       string
	Status           string
	DeletedAt        sql.NullString
	CreditedByUser   map[string]int64
}

func (r dbRefund) toLedger() ledger.Refund {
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
		CreditedByUser:   r.CreditedByUser,
		Deleted:          r.DeletedAt.Valid,
	}
}

type dbSettlement struct {
	ID          string
	FromUserID  string
	ToUserID    string
	AmountMinor int64
	Method      string
	Note        string
	SettledDate string
}

func (s dbSettlement) toLedger() ledger.Settlement {
	return ledger.Settlement{
		ID:          s.ID,
		FromUserID:  s.FromUserID,
		ToUserID:    s.ToUserID,
		AmountMinor: s.AmountMinor,
		Method:      s.Method,
		Note:        s.Note,
		SettledDate: s.SettledDate,
	}
}

type dbExpenseSnapshot struct {
	ID               string
	ExpenseID        string
	UserCheckpointID string
	UserID           string
	OwedMinor        int64
	UserNetMinor     int64
	CreatedAt        string
}

type dbCheckpoint struct {
	ID      string
	GroupID string
	UserID  string
}

type dbComment struct {
	ID        string
	ExpenseID string
	Body      string
	CreatedAt string
}

type groupState struct {
	Group                 dbGroup
	MemberIDs             []string
	MemberSet             map[string]struct{}
	MemberNames           map[string]string
	Expenses              []dbExpense
	ExpensesByID          map[string]dbExpense
	Refunds               []dbRefund
	ActiveRefundsByParent map[string][]dbRefund
	Settlements           []dbSettlement
	SnapshotsByExpense    map[string][]dbExpenseSnapshot
	CheckpointsByID       map[string]dbCheckpoint
	CommentsByExpense     map[string][]dbComment
	AdjCountByExpense     map[string]int
}

func openReadOnlyDB(ctx context.Context, path string) (*sql.DB, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve db path: %w", err)
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return nil, fmt.Errorf("stat database %q: %w", absPath, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("database path %q is a directory", absPath)
	}
	u := url.URL{
		Scheme:   "file",
		Path:     absPath,
		RawQuery: "mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)",
	}
	sqlDB, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, fmt.Errorf("open read-only sqlite: %w", err)
	}
	sqlDB.SetMaxOpenConns(1)
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("ping read-only sqlite %q: %w", absPath, err)
	}
	return sqlDB, nil
}

func openReadWriteDB(ctx context.Context, path string) (*sql.DB, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve db path: %w", err)
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return nil, fmt.Errorf("stat database %q: %w", absPath, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("database path %q is a directory", absPath)
	}
	u := url.URL{
		Scheme:   "file",
		Path:     absPath,
		RawQuery: "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)",
	}
	sqlDB, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, fmt.Errorf("open read-write sqlite: %w", err)
	}
	sqlDB.SetMaxOpenConns(1)
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("ping read-write sqlite %q: %w", absPath, err)
	}
	var fkEnabled int
	if err := sqlDB.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fkEnabled); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("check PRAGMA foreign_keys: %w", err)
	}
	if fkEnabled != 1 {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("expected PRAGMA foreign_keys = 1, got %d", fkEnabled)
	}
	return sqlDB, nil
}

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func resolveGroup(ctx context.Context, q queryer, idOrName string) (dbGroup, error) {
	target := strings.TrimSpace(idOrName)
	if target == "" {
		return dbGroup{}, errors.New("group id or name must not be empty")
	}

	var g dbGroup
	err := q.QueryRowContext(ctx,
		`SELECT id, name, COALESCE(NULLIF(currency, ''), 'USD') FROM groups WHERE id = ?`,
		target,
	).Scan(&g.ID, &g.Name, &g.Currency)
	if err == nil {
		return g, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return dbGroup{}, fmt.Errorf("query group by id %q: %w", target, err)
	}

	rows, err := q.QueryContext(ctx,
		`SELECT id, name, COALESCE(NULLIF(currency, ''), 'USD') FROM groups WHERE name = ? ORDER BY id ASC`,
		target,
	)
	if err != nil {
		return dbGroup{}, fmt.Errorf("query group by name %q: %w", target, err)
	}
	defer func() { _ = rows.Close() }()

	var matches []dbGroup
	for rows.Next() {
		var m dbGroup
		if err := rows.Scan(&m.ID, &m.Name, &m.Currency); err != nil {
			return dbGroup{}, fmt.Errorf("scan group row: %w", err)
		}
		matches = append(matches, m)
	}
	if err := rows.Err(); err != nil {
		return dbGroup{}, err
	}

	switch len(matches) {
	case 0:
		return dbGroup{}, fmt.Errorf("group %q not found (by id or exact name)", target)
	case 1:
		return matches[0], nil
	default:
		ids := make([]string, 0, len(matches))
		for _, m := range matches {
			ids = append(ids, m.ID)
		}
		return dbGroup{}, fmt.Errorf("group name %q is ambiguous; matching IDs: %s", target, strings.Join(ids, ", "))
	}
}

func loadGroupState(ctx context.Context, q queryer, g dbGroup) (*groupState, error) {
	st := &groupState{
		Group:                 g,
		MemberSet:             make(map[string]struct{}),
		MemberNames:           make(map[string]string),
		ExpensesByID:          make(map[string]dbExpense),
		ActiveRefundsByParent: make(map[string][]dbRefund),
		SnapshotsByExpense:    make(map[string][]dbExpenseSnapshot),
		CheckpointsByID:       make(map[string]dbCheckpoint),
		CommentsByExpense:     make(map[string][]dbComment),
		AdjCountByExpense:     make(map[string]int),
	}

	// Members
	rows, err := q.QueryContext(ctx, `
		SELECT gm.user_id, u.name
		FROM group_members gm
		JOIN users u ON u.id = gm.user_id
		WHERE gm.group_id = ?
		ORDER BY gm.user_id ASC
	`, g.ID)
	if err != nil {
		return nil, fmt.Errorf("load group members: %w", err)
	}
	for rows.Next() {
		var uid, name string
		if err := rows.Scan(&uid, &name); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan group member: %w", err)
		}
		st.MemberIDs = append(st.MemberIDs, uid)
		st.MemberSet[uid] = struct{}{}
		st.MemberNames[uid] = name
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	// Expenses (all, including soft-deleted, so balance assertions match the app cleanly)
	rows, err = q.QueryContext(ctx, `
		SELECT id, group_id, description, payee, expense_date, amount_minor, currency,
		       paid_by_user_id, split_mode, metadata_json,
		       original_amount_minor, original_currency, fx_rate, fx_rate_date, fx_source,
		       deleted_at, created_by, created_at, updated_at
		FROM expenses
		WHERE group_id = ?
		ORDER BY expense_date ASC, created_at ASC, id ASC
	`, g.ID)
	if err != nil {
		return nil, fmt.Errorf("load expenses: %w", err)
	}
	for rows.Next() {
		var e dbExpense
		if err := rows.Scan(
			&e.ID, &e.GroupID, &e.Description, &e.Payee, &e.ExpenseDate, &e.AmountMinor, &e.Currency,
			&e.PaidByUserID, &e.SplitMode, &e.MetadataJSON,
			&e.OriginalAmountMinor, &e.OriginalCurrency, &e.FXRate, &e.FXRateDate, &e.FXSource,
			&e.DeletedAt, &e.CreatedBy, &e.CreatedAt, &e.UpdatedAt,
		); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan expense: %w", err)
		}
		e.OwedByUser = make(map[string]int64)
		st.Expenses = append(st.Expenses, e)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	expIdx := make(map[string]int, len(st.Expenses))
	for i := range st.Expenses {
		expIdx[st.Expenses[i].ID] = i
	}

	// Expense splits
	rows, err = q.QueryContext(ctx, `
		SELECT s.expense_id, s.user_id, s.owed_minor
		FROM expense_splits s
		JOIN expenses e ON e.id = s.expense_id
		WHERE e.group_id = ?
		ORDER BY s.expense_id ASC, s.user_id ASC
	`, g.ID)
	if err != nil {
		return nil, fmt.Errorf("load expense splits: %w", err)
	}
	for rows.Next() {
		var expID, uid string
		var owed int64
		if err := rows.Scan(&expID, &uid, &owed); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan expense split: %w", err)
		}
		if idx, ok := expIdx[expID]; ok {
			st.Expenses[idx].OwedByUser[uid] = owed
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	for _, e := range st.Expenses {
		st.ExpensesByID[e.ID] = e
	}

	// Refunds
	rows, err = q.QueryContext(ctx, `
		SELECT id, group_id, expense_id, description, refund_date, amount_minor, currency,
		       received_by_user_id, mode, splits_json, status, deleted_at
		FROM refunds
		WHERE group_id = ?
		ORDER BY refund_date ASC, created_at ASC, id ASC
	`, g.ID)
	if err != nil {
		return nil, fmt.Errorf("load refunds: %w", err)
	}
	for rows.Next() {
		var r dbRefund
		if err := rows.Scan(
			&r.ID, &r.GroupID, &r.ExpenseID, &r.Description, &r.RefundDate, &r.AmountMinor, &r.Currency,
			&r.ReceivedByUserID, &r.Mode, &r.SplitsJSON, &r.Status, &r.DeletedAt,
		); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan refund: %w", err)
		}
		credited, err := parseSplitsJSON(r.SplitsJSON)
		if err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("parse splits_json for refund %s: %w", r.ID, err)
		}
		r.CreditedByUser = credited
		st.Refunds = append(st.Refunds, r)
		if !r.DeletedAt.Valid {
			st.ActiveRefundsByParent[r.ExpenseID] = append(st.ActiveRefundsByParent[r.ExpenseID], r)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	// Settlements
	rows, err = q.QueryContext(ctx, `
		SELECT id, from_user_id, to_user_id, amount_minor, method, note, settled_date
		FROM settlements
		WHERE group_id = ?
		ORDER BY settled_date ASC, created_at ASC, id ASC
	`, g.ID)
	if err != nil {
		return nil, fmt.Errorf("load settlements: %w", err)
	}
	for rows.Next() {
		var s dbSettlement
		if err := rows.Scan(&s.ID, &s.FromUserID, &s.ToUserID, &s.AmountMinor, &s.Method, &s.Note, &s.SettledDate); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan settlement: %w", err)
		}
		st.Settlements = append(st.Settlements, s)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	// Checkpoints
	rows, err = q.QueryContext(ctx, `
		SELECT id, group_id, user_id
		FROM user_checkpoints
		WHERE group_id = ?
		ORDER BY id ASC
	`, g.ID)
	if err != nil {
		return nil, fmt.Errorf("load user checkpoints: %w", err)
	}
	for rows.Next() {
		var cp dbCheckpoint
		if err := rows.Scan(&cp.ID, &cp.GroupID, &cp.UserID); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan user checkpoint: %w", err)
		}
		st.CheckpointsByID[cp.ID] = cp
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	// Expense snapshots
	rows, err = q.QueryContext(ctx, `
		SELECT sn.id, sn.expense_id, sn.user_checkpoint_id, sn.user_id, sn.owed_minor, sn.user_net_minor, sn.created_at
		FROM expense_user_snapshots sn
		JOIN expenses e ON e.id = sn.expense_id
		WHERE e.group_id = ?
		ORDER BY sn.user_checkpoint_id ASC, sn.user_id ASC, sn.id ASC
	`, g.ID)
	if err != nil {
		return nil, fmt.Errorf("load expense snapshots: %w", err)
	}
	for rows.Next() {
		var sn dbExpenseSnapshot
		if err := rows.Scan(&sn.ID, &sn.ExpenseID, &sn.UserCheckpointID, &sn.UserID, &sn.OwedMinor, &sn.UserNetMinor, &sn.CreatedAt); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan expense snapshot: %w", err)
		}
		st.SnapshotsByExpense[sn.ExpenseID] = append(st.SnapshotsByExpense[sn.ExpenseID], sn)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	// Comments
	rows, err = q.QueryContext(ctx, `
		SELECT c.id, c.expense_id, c.body, c.created_at
		FROM expense_comments c
		JOIN expenses e ON e.id = c.expense_id
		WHERE e.group_id = ?
		ORDER BY c.created_at ASC, c.id ASC
	`, g.ID)
	if err != nil {
		return nil, fmt.Errorf("load expense comments: %w", err)
	}
	for rows.Next() {
		var c dbComment
		if err := rows.Scan(&c.ID, &c.ExpenseID, &c.Body, &c.CreatedAt); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan expense comment: %w", err)
		}
		st.CommentsByExpense[c.ExpenseID] = append(st.CommentsByExpense[c.ExpenseID], c)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	// Adjustments referencing expenses in this group
	rows, err = q.QueryContext(ctx, `
		SELECT expense_id, COUNT(*)
		FROM adjustments
		WHERE group_id = ?
		GROUP BY expense_id
	`, g.ID)
	if err != nil {
		return nil, fmt.Errorf("load adjustment counts: %w", err)
	}
	for rows.Next() {
		var expID string
		var cnt int
		if err := rows.Scan(&expID, &cnt); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan adjustment count: %w", err)
		}
		st.AdjCountByExpense[expID] = cnt
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	return st, nil
}

func parseSplitsJSON(raw string) (map[string]int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]int64{}, nil
	}
	var out map[string]int64
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil, fmt.Errorf("invalid splits_json %q: %w", raw, err)
	}
	if out == nil {
		return nil, fmt.Errorf("splits_json %q decoded to null", raw)
	}
	return out, nil
}

func (st *groupState) remainingRefundableMinor(parent dbExpense) int64 {
	used := new(big.Int)
	for _, r := range st.ActiveRefundsByParent[parent.ID] {
		used.Add(used, big.NewInt(r.AmountMinor))
	}
	rem := new(big.Int).Sub(big.NewInt(parent.AmountMinor), used)
	if rem.Sign() < 0 {
		return 0
	}
	return rem.Int64()
}

type netAnalysis struct {
	NetByUser map[string]int64
	Debtors   []string
	PosByUser map[string]int64
	DebtMinor int64
}

func analyzeExpenseNets(rev dbExpense, memberIDs []string) netAnalysis {
	dom := rev.toLedger()
	userSet := make(map[string]struct{}, len(memberIDs)+len(rev.OwedByUser)+1)
	for _, uid := range memberIDs {
		userSet[uid] = struct{}{}
	}
	if rev.PaidByUserID != "" {
		userSet[rev.PaidByUserID] = struct{}{}
	}
	for uid := range rev.OwedByUser {
		userSet[uid] = struct{}{}
	}

	users := make([]string, 0, len(userSet))
	for uid := range userSet {
		users = append(users, uid)
	}
	slices.Sort(users)

	out := netAnalysis{
		NetByUser: make(map[string]int64, len(users)),
		PosByUser: make(map[string]int64),
	}
	for _, uid := range users {
		net := ledger.ExpenseUserNet(dom, uid)
		out.NetByUser[uid] = net
		if net < 0 {
			out.Debtors = append(out.Debtors, uid)
			out.DebtMinor += -net
		} else if net > 0 {
			out.PosByUser[uid] = net
		}
	}
	return out
}

func buildProposedNote(rev dbExpense, comments []dbComment) string {
	var parts []string
	if swID := rev.splitwiseID(); swID != "" {
		parts = append(parts, "Converted from Splitwise expense "+swID)
	} else {
		parts = append(parts, "Converted from expense "+rev.ID)
	}

	hasFX := (rev.OriginalCurrency.Valid && strings.TrimSpace(rev.OriginalCurrency.String) != "") ||
		rev.OriginalAmountMinor.Valid ||
		(rev.FXRate.Valid && strings.TrimSpace(rev.FXRate.String) != "")
	if hasFX {
		origCurr := strings.TrimSpace(rev.OriginalCurrency.String)
		var fxBits []string
		if rev.OriginalAmountMinor.Valid {
			if origCurr != "" {
				fxBits = append(fxBits, fmt.Sprintf("%s %s", ledger.FormatMinorCurrency(rev.OriginalAmountMinor.Int64, origCurr), origCurr))
			} else {
				fxBits = append(fxBits, strconv.FormatInt(rev.OriginalAmountMinor.Int64, 10)+" minor")
			}
		} else if origCurr != "" {
			fxBits = append(fxBits, origCurr)
		}
		if rev.FXRate.Valid && strings.TrimSpace(rev.FXRate.String) != "" {
			fxBits = append(fxBits, "@ "+strings.TrimSpace(rev.FXRate.String))
		}
		var metaBits []string
		if rev.FXRateDate.Valid && strings.TrimSpace(rev.FXRateDate.String) != "" {
			metaBits = append(metaBits, strings.TrimSpace(rev.FXRateDate.String))
		}
		if src := strings.TrimSpace(rev.FXSource); src != "" {
			metaBits = append(metaBits, src)
		}
		fxStr := "FX: " + strings.Join(fxBits, " ")
		if len(metaBits) > 0 {
			fxStr += " (" + strings.Join(metaBits, ", ") + ")"
		}
		parts = append(parts, fxStr)
	}

	var commentBodies []string
	for _, c := range comments {
		if body := strings.TrimSpace(c.Body); body != "" {
			commentBodies = append(commentBodies, body)
		}
	}
	if len(commentBodies) > 0 {
		if len(commentBodies) == 1 {
			parts = append(parts, "Comment: "+commentBodies[0])
		} else {
			parts = append(parts, "Comments: "+strings.Join(commentBodies, " | "))
		}
	}

	return strings.Join(parts, "; ")
}

func mapsEqualPositive(a, b map[string]int64) bool {
	na := make(map[string]int64, len(a))
	for k, v := range a {
		if v != 0 {
			na[k] = v
		}
	}
	nb := make(map[string]int64, len(b))
	for k, v := range b {
		if v != 0 {
			nb[k] = v
		}
	}
	return maps.Equal(na, nb)
}

func classifyRefundMode(amountMinor int64, credited map[string]int64, parent dbExpense, existingActiveCount int, memberSet map[string]struct{}) ledger.RefundMode {
	if existingActiveCount == 0 && amountMinor == parent.AmountMinor && mapsEqualPositive(credited, parent.OwedByUser) {
		return ledger.RefundFull
	}
	if len(parent.OwedByUser) > 0 {
		propRes, err := ledger.ComputeRefundSplits(ledger.RefundSplitInput{
			Mode:              ledger.RefundProportional,
			ParentAmountMinor: parent.AmountMinor,
			ParentOwedByUser:  parent.OwedByUser,
			AmountMinor:       amountMinor,
			AllowedMembers:    memberSet,
		})
		if err == nil && mapsEqualPositive(credited, propRes.CreditedByUser) {
			return ledger.RefundProportional
		}
	}
	return ledger.RefundCustom
}

func appendUnique(list []string, item string) []string {
	if slices.Contains(list, item) {
		return list
	}
	return append(list, item)
}

// deriveConversionProposal builds a PlanEntry with exact balance-preserving refund math
// for rev (optionally linked to parent). When parent is nil, display/math fields that can
// still be computed from rev alone are populated and eligible is set to false.
func deriveConversionProposal(
	st *groupState,
	rev dbExpense,
	parent *dbExpense,
	useMinimalForm bool,
	noteOverride string,
) PlanEntry {
	snaps := st.SnapshotsByExpense[rev.ID]
	cpSet := make(map[string]struct{}, len(snaps))
	for _, sn := range snaps {
		cpSet[sn.UserCheckpointID] = struct{}{}
	}
	cpIDs := make([]string, 0, len(cpSet))
	for id := range cpSet {
		cpIDs = append(cpIDs, id)
	}
	slices.Sort(cpIDs)

	note := strings.TrimSpace(noteOverride)
	if note == "" {
		note = buildProposedNote(rev, st.CommentsByExpense[rev.ID])
	}

	entry := PlanEntry{
		Approve:          false,
		ReverseExpenseID: rev.ID,
		UseMinimalForm:   useMinimalForm,
		ProposedNote:     note,
		RevDescription:   rev.displayTitle(),
		RevDate:          rev.ExpenseDate,
		RevAmountMinor:   rev.AmountMinor,
		RevAmountDisplay: ledger.FormatMinorCurrency(rev.AmountMinor, st.Group.Currency),
		RevPaidByUserID:  rev.PaidByUserID,
		RevPaidByName:    st.MemberNames[rev.PaidByUserID],
		SplitwiseID:      rev.splitwiseID(),
		IsSettled:        len(snaps) > 0,
		SnapshotCount:    len(snaps),
		CheckpointIDs:    cpIDs,
		Eligible:         true,
	}

	if len(snaps) > 0 {
		entry.Warnings = appendUnique(entry.Warnings, "already_settled: snapshot swap will occur in place without creating an adjustment")
	}
	if noteRunes := utf8.RuneCountInString(note); noteRunes > maxRefundNoteRunes {
		entry.Warnings = appendUnique(entry.Warnings, fmt.Sprintf("note_exceeds_500_chars: note is %d characters (> %d PATCH API limit; shorten before editing via UI/API)", noteRunes, maxRefundNoteRunes))
	}

	if rev.DeletedAt.Valid {
		entry.Eligible = false
		entry.Warnings = appendUnique(entry.Warnings, "reverse_deleted: reverse expense is already soft-deleted")
	}
	if rev.Currency != st.Group.Currency {
		entry.Eligible = false
		entry.Warnings = appendUnique(entry.Warnings, fmt.Sprintf("currency_mismatch: reverse expense currency %s does not match group primary currency %s", rev.Currency, st.Group.Currency))
	}
	if adjCount := st.AdjCountByExpense[rev.ID]; adjCount > 0 {
		entry.Eligible = false
		entry.Warnings = appendUnique(entry.Warnings, fmt.Sprintf("has_adjustments: reverse expense is referenced by %d adjustment row(s)", adjCount))
	}
	if len(st.ActiveRefundsByParent[rev.ID]) > 0 {
		entry.Eligible = false
		entry.Warnings = appendUnique(entry.Warnings, fmt.Sprintf("has_linked_refunds: reverse expense already has %d active linked refund(s)", len(st.ActiveRefundsByParent[rev.ID])))
	}

	// Check for non-member participants in reverse expense.
	if _, ok := st.MemberSet[rev.PaidByUserID]; !ok {
		entry.Eligible = false
		entry.Warnings = appendUnique(entry.Warnings, fmt.Sprintf("non_member_participant: payer %q is not a member of group %s", rev.PaidByUserID, st.Group.ID))
	}
	for uid := range rev.OwedByUser {
		if _, ok := st.MemberSet[uid]; !ok {
			entry.Eligible = false
			entry.Warnings = appendUnique(entry.Warnings, fmt.Sprintf("non_member_participant: split user %q is not a member of group %s", uid, st.Group.ID))
		}
	}

	// Analyze snapshot integrity if settled.
	if len(snaps) > 0 {
		domRev := rev.toLedger()
		seenSnapUsers := make(map[string]int, len(snaps))
		for _, sn := range snaps {
			seenSnapUsers[sn.UserID]++
			if cp, ok := st.CheckpointsByID[sn.UserCheckpointID]; !ok || cp.GroupID != st.Group.ID || cp.UserID != sn.UserID {
				entry.Eligible = false
				entry.Warnings = appendUnique(entry.Warnings, fmt.Sprintf("invalid_snapshot_checkpoint: snapshot %s checkpoint %s mismatch", sn.ID, sn.UserCheckpointID))
			}
			if expNet := ledger.ExpenseUserNet(domRev, sn.UserID); sn.UserNetMinor != expNet {
				entry.Eligible = false
				entry.Warnings = appendUnique(entry.Warnings, fmt.Sprintf("snapshot_net_mismatch: snapshot for user %s has net %d != live expense net %d", sn.UserID, sn.UserNetMinor, expNet))
			}
		}
		for uid, cnt := range seenSnapUsers {
			if cnt > 1 {
				entry.Eligible = false
				entry.Warnings = appendUnique(entry.Warnings, fmt.Sprintf("multiple_snapshots_for_user: user %s has %d snapshots on reverse expense", uid, cnt))
			}
		}
	}

	// Algebraic net balance analysis.
	nets := analyzeExpenseNets(rev, st.MemberIDs)
	var sumPos int64
	for _, v := range nets.PosByUser {
		sumPos += v
	}

	switch len(nets.Debtors) {
	case 0:
		entry.Eligible = false
		entry.Warnings = appendUnique(entry.Warnings, "zero_net: reverse expense has zero net transfer between members")
	case 1:
		qID := nets.Debtors[0]
		debt := nets.DebtMinor
		if sumPos != debt {
			entry.Eligible = false
			entry.Warnings = appendUnique(entry.Warnings, fmt.Sprintf("unbalanced_expense: sum of positive nets (%d) != debtor net (%d)", sumPos, debt))
		} else {
			entry.ProposedReceivedByUserID = qID
			entry.ProposedReceivedByName = st.MemberNames[qID]

			useMinimal := useMinimalForm
			var remaining int64
			hasParent := parent != nil
			if hasParent {
				remaining = st.remainingRefundableMinor(*parent)
				if !useMinimal && rev.AmountMinor > remaining && debt <= remaining {
					useMinimal = true
				}
			}

			if useMinimal {
				entry.UseMinimalForm = true
				entry.ProposedAmountMinor = debt
				credited := make(map[string]int64, len(nets.PosByUser))
				for uid, v := range nets.PosByUser {
					if v > 0 {
						credited[uid] = v
					}
				}
				entry.ProposedCreditedByUser = credited
				entry.ProposedMode = string(ledger.RefundCustom)
				entry.Warnings = appendUnique(entry.Warnings, fmt.Sprintf(
					"used_minimal_form: converted using net transfer amount %s instead of gross expense amount %s",
					ledger.FormatMinorCurrency(debt, st.Group.Currency),
					ledger.FormatMinorCurrency(rev.AmountMinor, st.Group.Currency),
				))
			} else {
				entry.ProposedAmountMinor = rev.AmountMinor
				credited := make(map[string]int64, len(nets.PosByUser)+1)
				for uid, v := range nets.PosByUser {
					if v > 0 {
						credited[uid] = v
					}
				}
				if qCredit := rev.AmountMinor - debt; qCredit > 0 {
					credited[qID] = qCredit
				}
				entry.ProposedCreditedByUser = credited
				if hasParent {
					existingCount := len(st.ActiveRefundsByParent[parent.ID])
					entry.ProposedMode = string(classifyRefundMode(rev.AmountMinor, credited, *parent, existingCount, st.MemberSet))
				} else {
					entry.ProposedMode = string(ledger.RefundCustom)
				}
			}

			if hasParent && entry.ProposedAmountMinor > remaining {
				entry.Eligible = false
				entry.Warnings = appendUnique(entry.Warnings, fmt.Sprintf(
					"exceeds_remaining: refund amount %s exceeds parent remaining refundable %s (net transfer debt is %s)",
					ledger.FormatMinorCurrency(entry.ProposedAmountMinor, st.Group.Currency),
					ledger.FormatMinorCurrency(remaining, st.Group.Currency),
					ledger.FormatMinorCurrency(debt, st.Group.Currency),
				))
			}
		}
	default:
		entry.Eligible = false
		entry.Warnings = appendUnique(entry.Warnings, fmt.Sprintf(
			"multi_debtor: %d members have negative net balance (%s); multi-debtor reverse-expense conversion is not supported yet (see #133)",
			len(nets.Debtors), strings.Join(nets.Debtors, ", "),
		))
	}

	if parent == nil {
		entry.Eligible = false
		entry.Warnings = appendUnique(entry.Warnings, "no_parent_found: fill in parent_expense_id manually or use the add subcommand")
		return entry
	}

	remaining := st.remainingRefundableMinor(*parent)
	entry.ParentExpenseID = parent.ID
	entry.ParentDescription = parent.displayTitle()
	entry.ParentDate = parent.ExpenseDate
	entry.ParentAmountMinor = parent.AmountMinor
	entry.ParentAmountDisplay = ledger.FormatMinorCurrency(parent.AmountMinor, st.Group.Currency)
	entry.ParentPaidByName = st.MemberNames[parent.PaidByUserID]
	entry.ParentRemainingMinor = remaining
	entry.ParentRemainingDisplay = ledger.FormatMinorCurrency(remaining, st.Group.Currency)

	if revDate, ok1 := parseISODate(rev.ExpenseDate); ok1 {
		if parentDate, ok2 := parseISODate(parent.ExpenseDate); ok2 {
			diff := int(revDate.Sub(parentDate).Hours() / 24)
			entry.DayDiff = &diff
			if diff < 0 {
				entry.Warnings = appendUnique(entry.Warnings, fmt.Sprintf("parent_after_reverse: parent expense date %s is %d day(s) after reverse expense date %s", parent.ExpenseDate, -diff, rev.ExpenseDate))
			}
		}
	}

	if parent.ID == rev.ID {
		entry.Eligible = false
		entry.Warnings = appendUnique(entry.Warnings, "self_parent: parent_expense_id cannot equal reverse_expense_id")
	}
	if parent.DeletedAt.Valid {
		entry.Eligible = false
		entry.Warnings = appendUnique(entry.Warnings, "parent_deleted: parent expense is soft-deleted")
	}
	if parent.Currency != st.Group.Currency {
		entry.Eligible = false
		entry.Warnings = appendUnique(entry.Warnings, fmt.Sprintf("parent_currency_mismatch: parent expense currency %s does not match group primary currency %s", parent.Currency, st.Group.Currency))
	}
	if len(st.SnapshotsByExpense[parent.ID]) > 0 {
		entry.Warnings = appendUnique(entry.Warnings, "parent_already_settled: parent expense snapshots remain unchanged when refund is attached")
	}

	return entry
}

func parseISODate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if len(s) != 10 {
		return time.Time{}, false
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil || t.Format("2006-01-02") != s {
		return time.Time{}, false
	}
	return t.UTC(), true
}

func loadPlan(path string) (MigrationPlan, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return MigrationPlan{}, fmt.Errorf("read plan %q: %w", path, err)
	}
	var plan MigrationPlan
	if err := json.Unmarshal(data, &plan); err != nil {
		return MigrationPlan{}, fmt.Errorf("parse plan %q: %w", path, err)
	}
	if plan.Entries == nil {
		plan.Entries = []PlanEntry{}
	}
	return plan, nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("create directory %q: %w", dir, err)
		}
	}
	tmp, err := os.CreateTemp(dir, ".splitwise-refund-migrate-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file in %q: %w", dir, err)
	}
	tmpPath := tmp.Name()
	success := false
	defer func() {
		if !success {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename %q -> %q: %w", tmpPath, path, err)
	}
	success = true
	return nil
}

func savePlanJSON(path string, plan MigrationPlan) error {
	if plan.Entries == nil {
		plan.Entries = []PlanEntry{}
	}
	if plan.SchemaVersion == 0 {
		plan.SchemaVersion = planSchemaVersion
	}
	data, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal plan JSON: %w", err)
	}
	data = append(data, '\n')
	return writeFileAtomic(path, data, 0o600)
}

func writePlanCSV(path string, plan MigrationPlan) error {
	var buf strings.Builder
	w := csv.NewWriter(&buf)
	header := []string{
		"approve",
		"eligible",
		"confidence",
		"reverse_expense_id",
		"splitwise_id",
		"rev_date",
		"rev_description",
		"rev_amount",
		"rev_paid_by",
		"parent_expense_id",
		"parent_date",
		"parent_description",
		"parent_amount",
		"parent_remaining",
		"parent_paid_by",
		"day_diff",
		"token_overlap",
		"proposed_mode",
		"proposed_amount_minor",
		"proposed_received_by",
		"is_settled",
		"snapshot_count",
		"signals",
		"warnings",
		"proposed_note",
	}
	if err := w.Write(header); err != nil {
		return err
	}
	for _, e := range plan.Entries {
		dayDiffStr := ""
		if e.DayDiff != nil {
			dayDiffStr = strconv.Itoa(*e.DayDiff)
		}
		overlapStr := ""
		if e.TokenOverlap > 0 {
			overlapStr = fmt.Sprintf("%.2f", e.TokenOverlap)
		}
		row := []string{
			strconv.FormatBool(e.Approve),
			strconv.FormatBool(e.Eligible),
			e.Confidence,
			e.ReverseExpenseID,
			e.SplitwiseID,
			e.RevDate,
			e.RevDescription,
			e.RevAmountDisplay,
			e.RevPaidByName,
			e.ParentExpenseID,
			e.ParentDate,
			e.ParentDescription,
			e.ParentAmountDisplay,
			e.ParentRemainingDisplay,
			e.ParentPaidByName,
			dayDiffStr,
			overlapStr,
			e.ProposedMode,
			strconv.FormatInt(e.ProposedAmountMinor, 10),
			e.ProposedReceivedByName,
			strconv.FormatBool(e.IsSettled),
			strconv.Itoa(e.SnapshotCount),
			strings.Join(e.Signals, "; "),
			strings.Join(e.Warnings, "; "),
			e.ProposedNote,
		}
		if err := w.Write(row); err != nil {
			return err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return fmt.Errorf("flush csv: %w", err)
	}
	return writeFileAtomic(path, []byte(buf.String()), 0o600)
}
