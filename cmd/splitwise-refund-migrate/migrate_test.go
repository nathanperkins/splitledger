package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

type testFixture struct {
	t       *testing.T
	dir     string
	dbPath  string
	sqlDB   *sql.DB
	groupID string
	aliceID string
	bobID   string
	carolID string
}

func newTestFixture(t *testing.T, currency string) *testFixture {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	sqlDB, err := db.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	if currency == "" {
		currency = "USD"
	}
	f := &testFixture{
		t:       t,
		dir:     dir,
		dbPath:  dbPath,
		sqlDB:   sqlDB,
		groupID: "grp-1",
		aliceID: "user-alice",
		bobID:   "user-bob",
		carolID: "user-carol",
	}

	now := "2026-01-01T00:00:00.000000000Z"
	exec := func(q string, args ...any) {
		if _, err := sqlDB.ExecContext(context.Background(), q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	exec(`INSERT INTO users (id, email, name, created_at) VALUES (?, ?, ?, ?)`, f.aliceID, "alice@example.com", "Alice", now)
	exec(`INSERT INTO users (id, email, name, created_at) VALUES (?, ?, ?, ?)`, f.bobID, "bob@example.com", "Bob", now)
	exec(`INSERT INTO users (id, email, name, created_at) VALUES (?, ?, ?, ?)`, f.carolID, "carol@example.com", "Carol", now)
	exec(`INSERT INTO groups (id, name, currency, created_at) VALUES (?, ?, ?, ?)`, f.groupID, "Household", currency, now)
	exec(`INSERT INTO group_members (group_id, user_id, role, joined_at) VALUES (?, ?, 'owner', ?)`, f.groupID, f.aliceID, now)
	exec(`INSERT INTO group_members (group_id, user_id, role, joined_at) VALUES (?, ?, 'member', ?)`, f.groupID, f.bobID, now)
	exec(`INSERT INTO group_members (group_id, user_id, role, joined_at) VALUES (?, ?, 'member', ?)`, f.groupID, f.carolID, now)
	return f
}

func (f *testFixture) addExpense(id, desc, date string, amount int64, paidBy string, splits map[string]int64, opts ...func(*expenseOpts)) {
	f.t.Helper()
	o := expenseOpts{
		groupID:  f.groupID,
		currency: "USD",
		metaJSON: `{}`,
	}
	for _, fn := range opts {
		fn(&o)
	}
	now := date + "T12:00:00.000000000Z"
	splitMode := "exact"
	if o.splitMode != "" {
		splitMode = o.splitMode
	}
	_, err := f.sqlDB.ExecContext(context.Background(), `
		INSERT INTO expenses (
			id, group_id, description, payee, metadata_json, expense_date,
			amount_minor, currency, paid_by_user_id, split_mode,
			original_amount_minor, original_currency, fx_rate, fx_rate_date, fx_source,
			created_by, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		id, o.groupID, desc, o.payee, o.metaJSON, date,
		amount, o.currency, paidBy, splitMode,
		o.origAmount, o.origCurrency, o.fxRate, o.fxRateDate, o.fxSource,
		paidBy, now, now,
	)
	if err != nil {
		f.t.Fatalf("insert expense %s: %v", id, err)
	}
	for uid, owed := range splits {
		_, err := f.sqlDB.ExecContext(context.Background(), `
			INSERT INTO expense_splits (id, expense_id, user_id, owed_minor, share_value)
			VALUES (?, ?, ?, ?, 0)
		`, db.NewID(), id, uid, owed)
		if err != nil {
			f.t.Fatalf("insert split %s/%s: %v", id, uid, err)
		}
	}
}

type expenseOpts struct {
	groupID      string
	payee        string
	currency     string
	splitMode    string
	metaJSON     string
	origAmount   sql.NullInt64
	origCurrency sql.NullString
	fxRate       sql.NullString
	fxRateDate   sql.NullString
	fxSource     string
}

func withSplitwiseID(swID string) func(*expenseOpts) {
	return func(o *expenseOpts) {
		b, _ := json.Marshal(map[string]string{"splitwise_id": swID})
		o.metaJSON = string(b)
	}
}

func withFX(origAmt int64, origCurr, rate, rateDate, source string) func(*expenseOpts) {
	return func(o *expenseOpts) {
		o.origAmount = sql.NullInt64{Int64: origAmt, Valid: true}
		o.origCurrency = sql.NullString{String: origCurr, Valid: true}
		o.fxRate = sql.NullString{String: rate, Valid: true}
		o.fxRateDate = sql.NullString{String: rateDate, Valid: true}
		o.fxSource = source
	}
}

func (f *testFixture) addComment(expenseID, userID, body, createdAt string) {
	f.t.Helper()
	_, err := f.sqlDB.ExecContext(context.Background(), `
		INSERT INTO expense_comments (id, expense_id, user_id, body, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, db.NewID(), expenseID, userID, body, createdAt)
	if err != nil {
		f.t.Fatalf("insert comment: %v", err)
	}
}

func (f *testFixture) addSettlementAndCheckpoints(stID, fromUser, toUser string, amount int64, date string, expenseIDs []string) map[string]string {
	f.t.Helper()
	now := date + "T18:00:00.000000000Z"
	_, err := f.sqlDB.ExecContext(context.Background(), `
		INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_minor, currency, method, settled_date, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, 'USD', 'venmo', ?, ?, ?)
	`, stID, f.groupID, fromUser, toUser, amount, date, fromUser, now)
	if err != nil {
		f.t.Fatalf("insert settlement: %v", err)
	}

	g, err := resolveGroup(context.Background(), f.sqlDB, f.groupID)
	if err != nil {
		f.t.Fatalf("resolveGroup: %v", err)
	}
	st, err := loadGroupState(context.Background(), f.sqlDB, g)
	if err != nil {
		f.t.Fatalf("loadGroupState: %v", err)
	}

	cpByUser := make(map[string]string)
	for _, uid := range []string{fromUser, toUser} {
		var maxSeq int
		_ = f.sqlDB.QueryRowContext(context.Background(),
			`SELECT COALESCE(MAX(seq), 0) FROM user_checkpoints WHERE group_id = ? AND user_id = ?`, f.groupID, uid).Scan(&maxSeq)
		cpID := "cp-" + stID + "-" + uid
		_, err := f.sqlDB.ExecContext(context.Background(), `
			INSERT INTO user_checkpoints (id, group_id, user_id, settlement_id, seq, settled_date, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`, cpID, f.groupID, uid, stID, maxSeq+1, date, now)
		if err != nil {
			f.t.Fatalf("insert checkpoint: %v", err)
		}
		_, err = f.sqlDB.ExecContext(context.Background(), `
			INSERT INTO settlement_user_checkpoints (settlement_id, user_id, user_checkpoint_id)
			VALUES (?, ?, ?)
		`, stID, uid, cpID)
		if err != nil {
			f.t.Fatalf("insert settlement_user_checkpoints: %v", err)
		}
		cpByUser[uid] = cpID

		for _, expID := range expenseIDs {
			exp := st.ExpensesByID[expID]
			dom := exp.toLedger()
			if dom.PaidByUserID != uid && dom.OwedByUser[uid] == 0 {
				continue
			}
			splitsJSON, _ := json.Marshal(dom.OwedByUser)
			_, err := f.sqlDB.ExecContext(context.Background(), `
				INSERT INTO expense_user_snapshots (
					id, expense_id, user_checkpoint_id, user_id, description, icon, category,
					payee, expense_date, total_minor, paid_by_user_id, owed_minor, user_net_minor,
					splits_json, created_at
				) VALUES (?, ?, ?, ?, ?, '', 'Other', ?, ?, ?, ?, ?, ?, ?, ?)
			`,
				db.NewID(), exp.ID, cpID, uid, exp.Description, exp.Payee, exp.ExpenseDate,
				exp.AmountMinor, exp.PaidByUserID, dom.OwedByUser[uid], ledger.ExpenseUserNet(dom, uid),
				string(splitsJSON), now,
			)
			if err != nil {
				f.t.Fatalf("insert expense_user_snapshot: %v", err)
			}
		}
	}
	return cpByUser
}

func (f *testFixture) balances() map[string]int64 {
	f.t.Helper()
	g, err := resolveGroup(context.Background(), f.sqlDB, f.groupID)
	if err != nil {
		f.t.Fatalf("resolveGroup: %v", err)
	}
	st, err := loadGroupState(context.Background(), f.sqlDB, g)
	if err != nil {
		f.t.Fatalf("loadGroupState: %v", err)
	}
	return computeGroupBalances(st)
}

func (f *testFixture) checkpointSums() map[checkpointUserKey]int64 {
	f.t.Helper()
	sums, err := queryCheckpointNetSums(context.Background(), f.sqlDB, f.groupID)
	if err != nil {
		f.t.Fatalf("queryCheckpointNetSums: %v", err)
	}
	return sums
}

func (f *testFixture) spendTotals() (gross, refunds int64) {
	f.t.Helper()
	g, err := resolveGroup(context.Background(), f.sqlDB, f.groupID)
	if err != nil {
		f.t.Fatalf("resolveGroup: %v", err)
	}
	st, err := loadGroupState(context.Background(), f.sqlDB, g)
	if err != nil {
		f.t.Fatalf("loadGroupState: %v", err)
	}
	return computeSpendTotals(st)
}

func (f *testFixture) checkpoint() {
	f.t.Helper()
	_, _ = f.sqlDB.ExecContext(context.Background(), `PRAGMA wal_checkpoint(TRUNCATE)`)
}

func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read file %s: %v", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestUnsettledTwoPersonScanApproveApplyAndCSV(t *testing.T) {
	f := newTestFixture(t, "USD")
	f.addExpense("exp-parent", "Amazon Shoes", "2026-01-10", 10000, f.aliceID, map[string]int64{
		f.aliceID: 5000, f.bobID: 5000,
	}, withSplitwiseID("101"))
	f.addExpense("exp-rev", "Amazon Shoes Refund", "2026-01-15", 5000, f.bobID, map[string]int64{
		f.aliceID: 5000,
	}, withSplitwiseID("102"))
	f.addComment("exp-rev", f.bobID, "Returned size 9", "2026-01-15T14:00:00Z")
	f.checkpoint()

	hashBefore := fileSHA256(t, f.dbPath)
	planPath := filepath.Join(f.dir, "plan.json")
	csvPath := filepath.Join(f.dir, "plan.csv")

	if err := runScan([]string{"--db", f.dbPath, "--group", "Household", "--out", planPath, "--csv", csvPath}); err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	// Verify scan did not modify DB.
	if hashAfter := fileSHA256(t, f.dbPath); hashAfter != hashBefore {
		t.Fatalf("scan modified database file: before=%s after=%s", hashBefore, hashAfter)
	}

	// Verify CSV output.
	csvData, err := os.ReadFile(csvPath)
	if err != nil {
		t.Fatalf("read csv: %v", err)
	}
	records, err := csv.NewReader(strings.NewReader(string(csvData))).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("expected 1 header + 1 row in CSV, got %d rows", len(records))
	}
	if records[1][3] != "exp-rev" || records[1][9] != "exp-parent" {
		t.Fatalf("unexpected CSV row: %+v", records[1])
	}

	plan, err := loadPlan(planPath)
	if err != nil {
		t.Fatalf("loadPlan: %v", err)
	}
	if len(plan.Entries) != 1 {
		t.Fatalf("expected 1 candidate, got %d", len(plan.Entries))
	}
	e := plan.Entries[0]
	if e.Approve {
		t.Fatal("expected approve=false by default")
	}
	if !e.Eligible || e.Confidence != "high" {
		t.Fatalf("expected eligible high-confidence candidate, got eligible=%v conf=%q warnings=%v", e.Eligible, e.Confidence, e.Warnings)
	}
	if e.ReverseExpenseID != "exp-rev" || e.ParentExpenseID != "exp-parent" {
		t.Fatalf("unexpected pair: rev=%s parent=%s", e.ReverseExpenseID, e.ParentExpenseID)
	}
	if e.ProposedReceivedByUserID != f.aliceID || e.ProposedAmountMinor != 5000 || e.ProposedMode != "custom" {
		t.Fatalf("unexpected proposal: recv=%s amt=%d mode=%s credited=%v",
			e.ProposedReceivedByUserID, e.ProposedAmountMinor, e.ProposedMode, e.ProposedCreditedByUser)
	}
	if !strings.Contains(e.ProposedNote, "Splitwise expense 102") || !strings.Contains(e.ProposedNote, "Returned size 9") {
		t.Fatalf("note missing expected metadata/comment: %q", e.ProposedNote)
	}

	beforeBals := f.balances()
	beforeGross, beforeRef := f.spendTotals()

	// Dry run must not write or create backup.
	backupDir := filepath.Join(f.dir, "backups")
	plan.Entries[0].Approve = true
	if err := savePlanJSON(planPath, plan); err != nil {
		t.Fatalf("savePlanJSON: %v", err)
	}
	if err := runApply([]string{"--db", f.dbPath, "--plan", planPath, "--dry-run", "--backup-dir", backupDir}); err != nil {
		t.Fatalf("apply --dry-run failed: %v", err)
	}
	if _, err := os.Stat(backupDir); !os.IsNotExist(err) {
		t.Fatalf("dry-run should not create backup dir %s", backupDir)
	}
	if hashAfterDry := fileSHA256(t, f.dbPath); hashAfterDry != hashBefore {
		t.Fatalf("dry-run modified DB")
	}

	// Live apply.
	if err := runApply([]string{"--db", f.dbPath, "--plan", planPath, "--backup-dir", backupDir}); err != nil {
		t.Fatalf("apply failed: %v", err)
	}

	afterBals := f.balances()
	if beforeBals[f.aliceID] != afterBals[f.aliceID] || beforeBals[f.bobID] != afterBals[f.bobID] {
		t.Fatalf("balances changed: before=%v after=%v", beforeBals, afterBals)
	}
	afterGross, afterRef := f.spendTotals()
	if afterGross != beforeGross-5000 || afterRef != beforeRef+5000 {
		t.Fatalf("unexpected spend totals: before=(%d,%d) after=(%d,%d)", beforeGross, beforeRef, afterGross, afterRef)
	}

	// Verify backup file created and is a valid SQLite DB holding the pre-migration state.
	entries, err := os.ReadDir(backupDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 backup file in %s, got entries=%v err=%v", backupDir, entries, err)
	}
	backupDB, err := openReadOnlyDB(context.Background(), filepath.Join(backupDir, entries[0].Name()))
	if err != nil {
		t.Fatalf("open backup DB: %v", err)
	}
	defer func() { _ = backupDB.Close() }()
	var backupRefunds int
	if err := backupDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM refunds`).Scan(&backupRefunds); err != nil {
		t.Fatalf("query backup refunds: %v", err)
	}
	if backupRefunds != 0 {
		t.Fatalf("expected 0 refunds in pre-migration backup, got %d", backupRefunds)
	}

	// Verify comment preserved in refunds.note, refund fields persisted, and exp-rev soft-deleted.
	var note, status, recv, mode string
	var amt int64
	if err := f.sqlDB.QueryRowContext(context.Background(),
		`SELECT note, status, received_by_user_id, mode, amount_minor FROM refunds WHERE expense_id = 'exp-parent'`,
	).Scan(&note, &status, &recv, &mode, &amt); err != nil {
		t.Fatalf("query refund: %v", err)
	}
	if status != "confirmed" || recv != f.aliceID || mode != "custom" || amt != 5000 {
		t.Fatalf("unexpected persisted refund: status=%s recv=%s mode=%s amt=%d", status, recv, mode, amt)
	}
	if !strings.Contains(note, "Returned size 9") || !strings.Contains(note, "Splitwise expense 102") {
		t.Fatalf("unexpected refund note: %q", note)
	}
	var revDeleted sql.NullString
	if err := f.sqlDB.QueryRowContext(context.Background(), `SELECT deleted_at FROM expenses WHERE id = 'exp-rev'`).Scan(&revDeleted); err != nil {
		t.Fatalf("query exp-rev deleted_at: %v", err)
	}
	if !revDeleted.Valid {
		t.Fatal("expected exp-rev to be soft-deleted")
	}
}

func TestSettledReverseExpenseSwapsSnapshotsInPlace(t *testing.T) {
	f := newTestFixture(t, "USD")
	f.addExpense("exp-parent", "Target Household", "2026-02-01", 8000, f.aliceID, map[string]int64{
		f.aliceID: 4000, f.bobID: 4000,
	}, withSplitwiseID("201"))
	f.addExpense("exp-rev", "Target Refund", "2026-02-05", 8000, f.bobID, map[string]int64{
		f.aliceID: 4000, f.bobID: 4000,
	}, withSplitwiseID("202"))
	// Alice net on parent = +4000, rev = -4000 -> total 0; Bob net on parent = -4000, rev = +4000 -> total 0.
	cpByUser := f.addSettlementAndCheckpoints("st-1", f.bobID, f.aliceID, 1000, "2026-02-10", []string{"exp-parent", "exp-rev"})

	beforeBals := f.balances()
	beforeCPSums := f.checkpointSums()

	planPath := filepath.Join(f.dir, "plan.json")
	if err := runScan([]string{"--db", f.dbPath, "--group", f.groupID, "--out", planPath}); err != nil {
		t.Fatalf("scan: %v", err)
	}
	plan, err := loadPlan(planPath)
	if err != nil {
		t.Fatalf("loadPlan: %v", err)
	}
	if len(plan.Entries) != 1 || !plan.Entries[0].IsSettled || plan.Entries[0].SnapshotCount != 2 {
		t.Fatalf("expected 1 settled entry with 2 snapshots, got %+v", plan.Entries)
	}
	if plan.Entries[0].ProposedMode != "full" {
		t.Fatalf("expected full refund mode, got %q", plan.Entries[0].ProposedMode)
	}
	plan.Entries[0].Approve = true
	if err := savePlanJSON(planPath, plan); err != nil {
		t.Fatalf("savePlanJSON: %v", err)
	}

	if err := runApply([]string{"--db", f.dbPath, "--plan", planPath}); err != nil {
		t.Fatalf("apply: %v", err)
	}

	// Verify balances, checkpoint sums, zero adjustments, snapshots swapped.
	afterBals := f.balances()
	if err := assertBalancesEqual(beforeBals, afterBals, "USD"); err != nil {
		t.Fatalf("lifetime balance mismatch: %v", err)
	}
	afterCPSums := f.checkpointSums()
	if err := assertCheckpointSumsEqual(beforeCPSums, afterCPSums, "USD"); err != nil {
		t.Fatalf("checkpoint sum mismatch: %v", err)
	}

	var adjCount, oldSnapCount, newSnapCount int
	_ = f.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM adjustments`).Scan(&adjCount)
	_ = f.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM expense_user_snapshots WHERE expense_id = 'exp-rev'`).Scan(&oldSnapCount)
	_ = f.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM refund_user_snapshots WHERE expense_id = 'exp-parent'`).Scan(&newSnapCount)
	if adjCount != 0 || oldSnapCount != 0 || newSnapCount != 2 {
		t.Fatalf("expected adj=0 oldSnap=0 newSnap=2, got adj=%d oldSnap=%d newSnap=%d", adjCount, oldSnapCount, newSnapCount)
	}

	// Verify Alice and Bob refund_user_snapshots match stampCheckpointTx exactly.
	var aliceCred, aliceNet, bobCred, bobNet int64
	var aliceCP, bobCP, aliceRecv string
	if err := f.sqlDB.QueryRowContext(context.Background(),
		`SELECT user_checkpoint_id, credited_minor, user_net_minor, received_by_user_id FROM refund_user_snapshots WHERE user_id = ?`, f.aliceID,
	).Scan(&aliceCP, &aliceCred, &aliceNet, &aliceRecv); err != nil {
		t.Fatalf("query alice refund snapshot: %v", err)
	}
	if err := f.sqlDB.QueryRowContext(context.Background(),
		`SELECT user_checkpoint_id, credited_minor, user_net_minor FROM refund_user_snapshots WHERE user_id = ?`, f.bobID,
	).Scan(&bobCP, &bobCred, &bobNet); err != nil {
		t.Fatalf("query bob refund snapshot: %v", err)
	}
	if aliceCP != cpByUser[f.aliceID] || bobCP != cpByUser[f.bobID] {
		t.Fatalf("refund snapshots placed on wrong checkpoints: alice=%s/%s bob=%s/%s", aliceCP, cpByUser[f.aliceID], bobCP, cpByUser[f.bobID])
	}
	if aliceRecv != f.aliceID || aliceCred != 4000 || aliceNet != -4000 {
		t.Fatalf("alice snapshot mismatch: recv=%s cred=%d net=%d", aliceRecv, aliceCred, aliceNet)
	}
	if bobCred != 4000 || bobNet != 4000 {
		t.Fatalf("bob snapshot mismatch: cred=%d net=%d", bobCred, bobNet)
	}
}

func TestModeSelectionFullProportionalCustomAndMinimalForm(t *testing.T) {
	f := newTestFixture(t, "USD")
	g, _ := resolveGroup(context.Background(), f.sqlDB, f.groupID)

	// Parent: 10000 split 6000 Alice / 4000 Bob.
	// When Bob pays a reverse expense of 10000, Alice's net must be -6000 and Bob's +6000,
	// so r-full splits owed as Alice 4000 / Bob 6000 -> credited {Alice: 6000, Bob: 4000} (matches parent).
	f.addExpense("p-full", "Full Parent", "2026-01-01", 10000, f.aliceID, map[string]int64{f.aliceID: 6000, f.bobID: 4000})
	f.addExpense("r-full", "Full Rev", "2026-01-02", 10000, f.bobID, map[string]int64{f.aliceID: 4000, f.bobID: 6000})
	f.addExpense("p-prop", "Prop Parent", "2026-01-01", 10000, f.aliceID, map[string]int64{f.aliceID: 6000, f.bobID: 4000})
	f.addExpense("r-prop", "Prop Rev", "2026-01-02", 5000, f.bobID, map[string]int64{f.aliceID: 2000, f.bobID: 3000})
	f.addExpense("p-cust", "Custom Parent", "2026-01-01", 10000, f.aliceID, map[string]int64{f.aliceID: 6000, f.bobID: 4000})
	f.addExpense("r-cust", "Custom Rev", "2026-01-02", 5000, f.bobID, map[string]int64{f.aliceID: 4000, f.bobID: 1000})
	// Minimal form case: parent has remaining 3000 (after 7000 refund), rev is 5000 paid by Bob (owed: Alice 2500, Bob 2500 -> debt 2500 <= 3000).
	f.addExpense("p-min", "Min Parent", "2026-01-01", 10000, f.aliceID, map[string]int64{f.aliceID: 5000, f.bobID: 5000})
	_, err := f.sqlDB.ExecContext(context.Background(), `
		INSERT INTO refunds (id, group_id, expense_id, description, refund_date, amount_minor, currency, received_by_user_id, mode, refunded_items_json, splits_json, status, note, created_by, created_at, updated_at)
		VALUES ('ref-existing', ?, 'p-min', 'Existing partial', '2026-01-02', 7000, 'USD', ?, 'proportional', '[]', '{"user-alice":3500,"user-bob":3500}', 'confirmed', '', ?, '2026-01-02T00:00:00Z', '2026-01-02T00:00:00Z')
	`, f.groupID, f.aliceID, f.aliceID)
	if err != nil {
		t.Fatalf("insert existing refund: %v", err)
	}
	f.addExpense("r-min", "Min Rev", "2026-01-03", 5000, f.bobID, map[string]int64{f.aliceID: 2500, f.bobID: 2500})

	st, err := loadGroupState(context.Background(), f.sqlDB, g)
	if err != nil {
		t.Fatalf("loadGroupState: %v", err)
	}

	pFull, rFull := st.ExpensesByID["p-full"], st.ExpensesByID["r-full"]
	if e := deriveConversionProposal(st, rFull, &pFull, false, ""); e.ProposedMode != "full" || !e.Eligible {
		t.Fatalf("expected full mode, got %+v", e)
	}
	pProp, rProp := st.ExpensesByID["p-prop"], st.ExpensesByID["r-prop"]
	if e := deriveConversionProposal(st, rProp, &pProp, false, ""); e.ProposedMode != "proportional" || !e.Eligible {
		t.Fatalf("expected proportional mode, got %+v", e)
	}
	pCust, rCust := st.ExpensesByID["p-cust"], st.ExpensesByID["r-cust"]
	if e := deriveConversionProposal(st, rCust, &pCust, false, ""); e.ProposedMode != "custom" || !e.Eligible {
		t.Fatalf("expected custom mode, got %+v", e)
	}
	pMin, rMin := st.ExpensesByID["p-min"], st.ExpensesByID["r-min"]
	eMin := deriveConversionProposal(st, rMin, &pMin, false, "")
	if !eMin.Eligible || !eMin.UseMinimalForm || eMin.ProposedAmountMinor != 2500 || eMin.ProposedMode != "custom" {
		t.Fatalf("expected eligible minimal form with amount 2500, got %+v", eMin)
	}
	if !strings.Contains(strings.Join(eMin.Warnings, " "), "used_minimal_form") {
		t.Fatalf("expected used_minimal_form warning, got %v", eMin.Warnings)
	}
}

func TestFXMetadataPreservedInNote(t *testing.T) {
	f := newTestFixture(t, "USD")
	f.addExpense("p-fx", "Uniqlo Tokyo", "2026-03-01", 6700, f.aliceID, map[string]int64{f.aliceID: 3350, f.bobID: 3350},
		withSplitwiseID("301"), withFX(10000, "JPY", "0.0067", "2026-03-01", "frankfurter_v2"))
	f.addExpense("r-fx", "Uniqlo Tokyo Refund", "2026-03-03", 3350, f.bobID, map[string]int64{f.aliceID: 3350},
		withSplitwiseID("302"), withFX(5000, "JPY", "0.0067", "2026-03-03", "manual"))

	planPath := filepath.Join(f.dir, "plan.json")
	if err := runScan([]string{"--db", f.dbPath, "--group", f.groupID, "--out", planPath}); err != nil {
		t.Fatalf("scan: %v", err)
	}
	plan, _ := loadPlan(planPath)
	if len(plan.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(plan.Entries))
	}
	note := plan.Entries[0].ProposedNote
	for _, want := range []string{"Splitwise expense 302", "JPY", "0.0067", "2026-03-03", "manual"} {
		if !strings.Contains(note, want) {
			t.Fatalf("expected note %q to contain %q", note, want)
		}
	}
}

func TestMultipleReverseExpensesSameParent(t *testing.T) {
	f := newTestFixture(t, "USD")
	f.addExpense("p1", "Nordstrom Jacket", "2026-01-01", 10000, f.aliceID, map[string]int64{f.aliceID: 5000, f.bobID: 5000})
	f.addExpense("r1", "Nordstrom Refund 1", "2026-01-05", 6000, f.bobID, map[string]int64{f.aliceID: 6000})
	f.addExpense("r2", "Nordstrom Refund 2", "2026-01-06", 4000, f.bobID, map[string]int64{f.aliceID: 4000})
	f.addExpense("r3", "Nordstrom Refund 3", "2026-01-07", 1000, f.bobID, map[string]int64{f.aliceID: 1000})

	// Sum 6000 + 4000 + 1000 = 11000 > 10000 must fail atomically with zero writes.
	planOver := MigrationPlan{
		SchemaVersion: 1,
		GroupID:       f.groupID,
		Entries: []PlanEntry{
			{Approve: true, ReverseExpenseID: "r1", ParentExpenseID: "p1"},
			{Approve: true, ReverseExpenseID: "r2", ParentExpenseID: "p1"},
			{Approve: true, ReverseExpenseID: "r3", ParentExpenseID: "p1"},
		},
	}
	planPath := filepath.Join(f.dir, "plan.json")
	_ = savePlanJSON(planPath, planOver)
	if err := runApply([]string{"--db", f.dbPath, "--plan", planPath}); err == nil {
		t.Fatal("expected apply to fail when cumulative refunds exceed parent amount")
	}
	var refCount int
	_ = f.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM refunds`).Scan(&refCount)
	if refCount != 0 {
		t.Fatalf("expected 0 refunds written after failed apply, got %d", refCount)
	}

	// Sum 6000 + 4000 = 10000 <= 10000 passes!
	planOK := MigrationPlan{
		SchemaVersion: 1,
		GroupID:       f.groupID,
		Entries: []PlanEntry{
			{Approve: true, ReverseExpenseID: "r1", ParentExpenseID: "p1"},
			{Approve: true, ReverseExpenseID: "r2", ParentExpenseID: "p1"},
		},
	}
	_ = savePlanJSON(planPath, planOK)
	if err := runApply([]string{"--db", f.dbPath, "--plan", planPath}); err != nil {
		t.Fatalf("expected cumulative == parent to succeed: %v", err)
	}
	_ = f.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM refunds WHERE expense_id = 'p1'`).Scan(&refCount)
	if refCount != 2 {
		t.Fatalf("expected 2 refunds on p1, got %d", refCount)
	}
}

func TestMultiDebtorFlaggedAndRejected(t *testing.T) {
	f := newTestFixture(t, "USD")
	f.addExpense("p-3", "Airbnb Cabin", "2026-01-01", 30000, f.aliceID, map[string]int64{
		f.aliceID: 10000, f.bobID: 10000, f.carolID: 10000,
	}, withSplitwiseID("401"))
	f.addExpense("r-3", "Airbnb Cabin Refund", "2026-01-05", 15000, f.bobID, map[string]int64{
		f.aliceID: 7500, f.carolID: 7500,
	}, withSplitwiseID("402"))

	planPath := filepath.Join(f.dir, "plan.json")
	if err := runScan([]string{"--db", f.dbPath, "--group", f.groupID, "--out", planPath}); err != nil {
		t.Fatalf("scan: %v", err)
	}
	plan, err := loadPlan(planPath)
	if err != nil {
		t.Fatalf("loadPlan: %v", err)
	}
	if len(plan.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(plan.Entries))
	}
	if plan.Entries[0].Eligible {
		t.Fatal("expected multi-debtor entry to be ineligible")
	}
	if !strings.Contains(strings.Join(plan.Entries[0].Warnings, " "), "multi_debtor") {
		t.Fatalf("expected multi_debtor warning, got %v", plan.Entries[0].Warnings)
	}

	plan.Entries[0].Approve = true
	if err := savePlanJSON(planPath, plan); err != nil {
		t.Fatalf("savePlanJSON: %v", err)
	}
	if err := runApply([]string{"--db", f.dbPath, "--plan", planPath}); err == nil || !strings.Contains(err.Error(), "multi_debtor") {
		t.Fatalf("expected apply multi_debtor rejection, got %v", err)
	}
	if err := runAdd([]string{"--db", f.dbPath, "--group", f.groupID, "--plan", filepath.Join(f.dir, "manual.json"), "--reverse", "r-3", "--parent", "p-3"}); err == nil || !strings.Contains(err.Error(), "multi_debtor") {
		t.Fatalf("expected add multi_debtor rejection, got %v", err)
	}
}

func TestValidationRejections(t *testing.T) {
	f := newTestFixture(t, "USD")
	f.addExpense("p1", "Store Purchase", "2026-01-01", 10000, f.aliceID, map[string]int64{f.aliceID: 5000, f.bobID: 5000})
	f.addExpense("r1", "Store Refund", "2026-01-05", 5000, f.bobID, map[string]int64{f.aliceID: 5000})
	f.addExpense("r2", "Nested Refund", "2026-01-06", 2000, f.aliceID, map[string]int64{f.bobID: 2000})

	// Add adjustment referencing r1.
	cpByUser := f.addSettlementAndCheckpoints("st-1", f.bobID, f.aliceID, 1000, "2026-01-10", []string{"p1", "r1"})
	_, err := f.sqlDB.ExecContext(context.Background(), `
		INSERT INTO adjustments (
			id, group_id, expense_id, affected_user_id, kind, baseline_checkpoint_id,
			baseline_total_minor, baseline_user_net_minor, baseline_splits_json,
			updated_total_minor, updated_user_net_minor, updated_splits_json,
			delta_minor, summary, created_by, created_at, updated_at
		) VALUES ('adj-1', ?, 'r1', ?, 'edit', ?, 5000, 5000, '{}', 4000, 4000, '{}', -1000, 'test', ?, '2026-01-11T00:00:00Z', '2026-01-11T00:00:00Z')
	`, f.groupID, f.bobID, cpByUser[f.bobID], f.bobID)
	if err != nil {
		t.Fatalf("insert adjustment: %v", err)
	}

	planPath := filepath.Join(f.dir, "plan.json")
	// 1. Rejects expense with existing adjustment.
	if err := savePlanJSON(planPath, MigrationPlan{
		GroupID: f.groupID,
		Entries: []PlanEntry{{Approve: true, ReverseExpenseID: "r1", ParentExpenseID: "p1"}},
	}); err != nil {
		t.Fatalf("savePlanJSON: %v", err)
	}
	if err := runApply([]string{"--db", f.dbPath, "--plan", planPath}); err == nil || !strings.Contains(err.Error(), "adjustment") {
		t.Fatalf("expected adjustment rejection, got %v", err)
	}

	// 2. Rejects converting a parent that is itself being converted.
	if err := savePlanJSON(planPath, MigrationPlan{
		GroupID: f.groupID,
		Entries: []PlanEntry{
			{Approve: true, ReverseExpenseID: "r2", ParentExpenseID: "r1"},
			{Approve: true, ReverseExpenseID: "r1", ParentExpenseID: "p1"},
		},
	}); err != nil {
		t.Fatalf("savePlanJSON: %v", err)
	}
	if err := runApply([]string{"--db", f.dbPath, "--plan", planPath}); err == nil || !strings.Contains(err.Error(), "also being converted") {
		t.Fatalf("expected nested conversion rejection, got %v", err)
	}

	// 3. Rejects balance-breaking manual edit to proposed_credited_by_user.
	f.addExpense("r-ok", "OK Refund", "2026-01-08", 4000, f.bobID, map[string]int64{f.aliceID: 2000, f.bobID: 2000})
	if err := savePlanJSON(planPath, MigrationPlan{
		GroupID: f.groupID,
		Entries: []PlanEntry{{
			Approve:                  true,
			ReverseExpenseID:         "r-ok",
			ParentExpenseID:          "p1",
			ProposedAmountMinor:      4000,
			ProposedReceivedByUserID: f.aliceID,
			ProposedMode:             "custom",
			ProposedCreditedByUser:   map[string]int64{f.aliceID: 3000, f.bobID: 1000}, // should be 2000/2000
		}},
	}); err != nil {
		t.Fatalf("savePlanJSON: %v", err)
	}
	if err := runApply([]string{"--db", f.dbPath, "--plan", planPath}); err == nil || !strings.Contains(err.Error(), "balance mismatch") {
		t.Fatalf("expected balance mismatch rejection, got %v", err)
	}

	// 4. Rejects same ID and wrong group in add.
	if err := runAdd([]string{"--db", f.dbPath, "--group", f.groupID, "--plan", filepath.Join(f.dir, "m.json"), "--reverse", "p1", "--parent", "p1"}); err == nil || !strings.Contains(err.Error(), "cannot be the same") {
		t.Fatalf("expected add same ID rejection, got %v", err)
	}
	if _, err := f.sqlDB.ExecContext(context.Background(), `INSERT INTO groups (id, name, currency, created_at) VALUES ('grp-2', 'Other', 'USD', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.sqlDB.ExecContext(context.Background(), `INSERT INTO group_members (group_id, user_id, role, joined_at) VALUES ('grp-2', ?, 'owner', '2026-01-01T00:00:00Z')`, f.aliceID); err != nil {
		t.Fatal(err)
	}
	if err := runAdd([]string{"--db", f.dbPath, "--group", "grp-2", "--plan", filepath.Join(f.dir, "m.json"), "--reverse", "r-ok", "--parent", "p1"}); err == nil || !strings.Contains(err.Error(), "not found in group") {
		t.Fatalf("expected add wrong group rejection, got %v", err)
	}
}

func TestManualMinimalEntriesAndAddSubcommand(t *testing.T) {
	f := newTestFixture(t, "USD")
	// Expenses with no refund keywords so scanner misses them intentionally.
	f.addExpense("p-unsettled", "Best Buy", "2026-01-01", 20000, f.aliceID, map[string]int64{f.aliceID: 10000, f.bobID: 10000}, withSplitwiseID("501"))
	f.addExpense("r-unsettled", "BBY Order 99", "2026-01-05", 5000, f.bobID, map[string]int64{f.aliceID: 5000},
		withSplitwiseID("502"), withFX(7500, "JPY", "0.00667", "2026-01-05", "manual"))
	f.addComment("r-unsettled", f.bobID, "Price match adjustment", "2026-01-05T15:00:00Z")

	f.addExpense("p-settled", "Home Depot", "2026-01-02", 12000, f.aliceID, map[string]int64{f.aliceID: 6000, f.bobID: 6000}, withSplitwiseID("503"))
	f.addExpense("r-settled", "HD Store 44", "2026-01-06", 4000, f.bobID, map[string]int64{f.aliceID: 2000, f.bobID: 2000}, withSplitwiseID("504"))
	f.addSettlementAndCheckpoints("st-1", f.bobID, f.aliceID, 1000, "2026-01-10", []string{"p-settled", "r-settled"})

	beforeBals := f.balances()
	beforeCPSums := f.checkpointSums()

	// 1. Minimal manual entry (approve, reverse_expense_id, parent_expense_id only) for both unsettled & settled.
	minimalPlanPath := filepath.Join(f.dir, "minimal.json")
	minimalPlan := MigrationPlan{
		GroupID: f.groupID,
		Entries: []PlanEntry{
			{Approve: true, ReverseExpenseID: "r-unsettled", ParentExpenseID: "p-unsettled"},
			{Approve: true, ReverseExpenseID: "r-settled", ParentExpenseID: "p-settled", ProposedNote: "Explicit manual note"},
		},
	}
	if err := savePlanJSON(minimalPlanPath, minimalPlan); err != nil {
		t.Fatalf("save minimal plan: %v", err)
	}
	if err := runApply([]string{"--db", f.dbPath, "--plan", minimalPlanPath}); err != nil {
		t.Fatalf("apply minimal plan failed: %v", err)
	}

	if err := assertBalancesEqual(beforeBals, f.balances(), "USD"); err != nil {
		t.Fatalf("balances mismatch after minimal apply: %v", err)
	}
	if err := assertCheckpointSumsEqual(beforeCPSums, f.checkpointSums(), "USD"); err != nil {
		t.Fatalf("checkpoint sums mismatch after minimal apply: %v", err)
	}

	var noteUnsettled, noteSettled string
	if err := f.sqlDB.QueryRowContext(context.Background(), `SELECT note FROM refunds WHERE expense_id = 'p-unsettled'`).Scan(&noteUnsettled); err != nil {
		t.Fatalf("query p-unsettled refund note: %v", err)
	}
	if err := f.sqlDB.QueryRowContext(context.Background(), `SELECT note FROM refunds WHERE expense_id = 'p-settled'`).Scan(&noteSettled); err != nil {
		t.Fatalf("query p-settled refund note: %v", err)
	}
	for _, want := range []string{"Splitwise expense 502", "JPY", "0.00667", "Price match adjustment"} {
		if !strings.Contains(noteUnsettled, want) {
			t.Fatalf("auto-built note %q missing %q", noteUnsettled, want)
		}
	}
	if noteSettled != "Explicit manual note" {
		t.Fatalf("expected explicit note override, got %q", noteSettled)
	}
	var softDeletedCnt int
	if err := f.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM expenses WHERE id IN ('r-unsettled','r-settled') AND deleted_at IS NOT NULL`).Scan(&softDeletedCnt); err != nil {
		t.Fatalf("query soft-deleted count: %v", err)
	}
	if softDeletedCnt != 2 {
		t.Fatalf("expected both minimal manual reverse expenses soft-deleted, got %d", softDeletedCnt)
	}

	// 2. add subcommand creating a brand-new plan with --minimal --approve, then appending a second pair, then applying.
	f.addExpense("p-add1", "REI Gear", "2026-02-01", 10000, f.aliceID, map[string]int64{f.aliceID: 5000, f.bobID: 5000})
	f.addExpense("r-add1", "REI Store 12", "2026-02-03", 6000, f.bobID, map[string]int64{f.aliceID: 3000, f.bobID: 3000})
	f.addExpense("p-add2", "IKEA Lamp", "2026-02-02", 5000, f.aliceID, map[string]int64{f.aliceID: 2500, f.bobID: 2500})
	f.addExpense("r-add2", "IKEA Visit", "2026-02-04", 2500, f.bobID, map[string]int64{f.aliceID: 2500})

	addPlanPath := filepath.Join(f.dir, "added.json")
	if err := runAdd([]string{
		"--db", f.dbPath, "--group", "Household", "--plan", addPlanPath,
		"--reverse", "r-add1", "--parent", "p-add1", "--minimal", "--approve", "--note", "REI minimal",
	}); err != nil {
		t.Fatalf("add (new plan): %v", err)
	}
	// Duplicate reverse should be rejected.
	if err := runAdd([]string{
		"--db", f.dbPath, "--plan", addPlanPath, "--reverse", "r-add1", "--parent", "p-add1",
	}); err == nil {
		t.Fatal("expected add to reject duplicate reverse_expense_id")
	}
	// Append second pair without --group (inferred from existing plan).
	if err := runAdd([]string{
		"--db", f.dbPath, "--plan", addPlanPath,
		"--reverse", "r-add2", "--parent", "p-add2", "--approve",
	}); err != nil {
		t.Fatalf("add (append existing plan): %v", err)
	}

	addPlan, err := loadPlan(addPlanPath)
	if err != nil {
		t.Fatalf("loadPlan added: %v", err)
	}
	if len(addPlan.Entries) != 2 {
		t.Fatalf("expected 2 entries in added plan, got %d", len(addPlan.Entries))
	}
	if !addPlan.Entries[0].UseMinimalForm || addPlan.Entries[0].ProposedAmountMinor != 3000 || !addPlan.Entries[0].Approve {
		t.Fatalf("unexpected minimal added entry: %+v", addPlan.Entries[0])
	}

	beforeAddBals := f.balances()
	if err := runApply([]string{"--db", f.dbPath, "--plan", addPlanPath}); err != nil {
		t.Fatalf("apply added plan: %v", err)
	}
	if err := assertBalancesEqual(beforeAddBals, f.balances(), "USD"); err != nil {
		t.Fatalf("balances changed after added plan apply: %v", err)
	}
}

func TestKeywordOnlySurfacedWithoutParent(t *testing.T) {
	f := newTestFixture(t, "USD")
	f.addExpense("r-orphan", "Mystery Chargeback", "2026-04-01", 2500, f.bobID, map[string]int64{f.aliceID: 2500}, withSplitwiseID("601"))

	planPath := filepath.Join(f.dir, "plan.json")
	if err := runScan([]string{"--db", f.dbPath, "--group", f.groupID, "--out", planPath}); err != nil {
		t.Fatalf("scan: %v", err)
	}
	plan, err := loadPlan(planPath)
	if err != nil {
		t.Fatalf("loadPlan: %v", err)
	}
	if len(plan.Entries) != 1 {
		t.Fatalf("expected 1 keyword-only candidate, got %d", len(plan.Entries))
	}
	e := plan.Entries[0]
	if e.ParentExpenseID != "" || e.Eligible || e.Confidence != "low" {
		t.Fatalf("expected low-confidence ineligible orphan candidate, got %+v", e)
	}
	if !strings.Contains(strings.Join(e.Warnings, " "), "no_parent_found") {
		t.Fatalf("expected no_parent_found warning, got %v", e.Warnings)
	}
}
