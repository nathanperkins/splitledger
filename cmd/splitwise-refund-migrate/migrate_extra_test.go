package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func sidecarSnapshot(t *testing.T, dbPath string) map[string]string {
	t.Helper()
	snap := make(map[string]string)
	for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		data, err := os.ReadFile(p)
		if err != nil {
			if os.IsNotExist(err) {
				snap[p] = "<absent>"
				continue
			}
			t.Fatalf("read %s: %v", p, err)
		}
		sum := sha256.Sum256(data)
		snap[p] = hex.EncodeToString(sum[:])
	}
	return snap
}

func assertSidecarsUnchanged(t *testing.T, before, after map[string]string, label string) {
	t.Helper()
	for k, bv := range before {
		if av := after[k]; av != bv {
			t.Fatalf("%s modified %s: before=%s after=%s", label, k, bv, av)
		}
	}
}

func TestReadOnlyCommandsLeaveDBAndSidecarsUnchanged(t *testing.T) {
	f := newTestFixture(t, "USD")
	f.addExpense("p-ro", "Store", "2026-01-01", 5000, f.aliceID, map[string]int64{f.aliceID: 2500, f.bobID: 2500}, withSplitwiseID("701"))
	f.addExpense("r-ro", "Store Refund", "2026-01-05", 2500, f.bobID, map[string]int64{f.aliceID: 2500}, withSplitwiseID("702"))
	f.checkpoint()

	before := sidecarSnapshot(t, f.dbPath)
	planPath := filepath.Join(f.dir, "ro-plan.json")

	if err := runScan([]string{"--db", f.dbPath, "--group", f.groupID, "--out", planPath}); err != nil {
		t.Fatalf("scan: %v", err)
	}
	assertSidecarsUnchanged(t, before, sidecarSnapshot(t, f.dbPath), "scan")

	addPlanPath := filepath.Join(f.dir, "ro-add.json")
	if err := runAdd([]string{"--db", f.dbPath, "--group", f.groupID, "--plan", addPlanPath, "--reverse", "r-ro", "--parent", "p-ro", "--approve"}); err != nil {
		t.Fatalf("add: %v", err)
	}
	assertSidecarsUnchanged(t, before, sidecarSnapshot(t, f.dbPath), "add")

	if err := runApply([]string{"--db", f.dbPath, "--plan", addPlanPath, "--dry-run"}); err != nil {
		t.Fatalf("apply --dry-run: %v", err)
	}
	assertSidecarsUnchanged(t, before, sidecarSnapshot(t, f.dbPath), "apply --dry-run")
}

func TestApplyRollsBackOnPostWriteFailure(t *testing.T) {
	f := newTestFixture(t, "USD")
	f.addExpense("p-rb", "Costco", "2026-01-01", 10000, f.aliceID, map[string]int64{f.aliceID: 5000, f.bobID: 5000})
	f.addExpense("r-rb1", "Costco Refund 1", "2026-01-03", 4000, f.bobID, map[string]int64{f.aliceID: 4000})
	f.addExpense("r-rb2", "Costco Refund 2", "2026-01-04", 3000, f.bobID, map[string]int64{f.aliceID: 3000})
	f.addSettlementAndCheckpoints("st-rb", f.bobID, f.aliceID, 500, "2026-01-10", []string{"p-rb", "r-rb1", "r-rb2"})

	// 1. Pre-flight failure leaves NO backup file.
	badBackupDir := filepath.Join(f.dir, "bad-backups")
	badPlan := filepath.Join(f.dir, "bad.json")
	if err := savePlanJSON(badPlan, MigrationPlan{
		GroupID: f.groupID,
		Entries: []PlanEntry{{Approve: true, ReverseExpenseID: "r-rb1", ParentExpenseID: "r-rb1"}},
	}); err != nil {
		t.Fatalf("savePlanJSON: %v", err)
	}
	if err := runApply([]string{"--db", f.dbPath, "--plan", badPlan, "--backup-dir", badBackupDir}); err == nil {
		t.Fatal("expected pre-flight failure")
	}
	if _, err := os.Stat(badBackupDir); !os.IsNotExist(err) {
		t.Fatalf("pre-flight failure should not create backup dir %s", badBackupDir)
	}

	// 2. Temporary trigger aborts the 2nd refund insert inside the transaction -> full rollback.
	if _, err := f.sqlDB.ExecContext(context.Background(), `
		CREATE TRIGGER fail_second_refund BEFORE INSERT ON refunds
		WHEN (SELECT COUNT(*) FROM refunds) >= 1
		BEGIN
			SELECT RAISE(ABORT, 'simulated insert failure');
		END;
	`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	planPath := filepath.Join(f.dir, "rb.json")
	if err := savePlanJSON(planPath, MigrationPlan{
		GroupID: f.groupID,
		Entries: []PlanEntry{
			{Approve: true, ReverseExpenseID: "r-rb1", ParentExpenseID: "p-rb"},
			{Approve: true, ReverseExpenseID: "r-rb2", ParentExpenseID: "p-rb"},
		},
	}); err != nil {
		t.Fatalf("savePlanJSON: %v", err)
	}
	err := runApply([]string{"--db", f.dbPath, "--plan", planPath})
	if err == nil || !strings.Contains(err.Error(), "simulated insert failure") {
		t.Fatalf("expected simulated insert failure, got %v", err)
	}

	var refCount, expSnapCount, refSnapCount, deletedCount int
	if err := f.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM refunds`).Scan(&refCount); err != nil {
		t.Fatal(err)
	}
	if err := f.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM expense_user_snapshots WHERE expense_id IN ('r-rb1','r-rb2')`).Scan(&expSnapCount); err != nil {
		t.Fatal(err)
	}
	if err := f.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM refund_user_snapshots`).Scan(&refSnapCount); err != nil {
		t.Fatal(err)
	}
	if err := f.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM expenses WHERE id IN ('r-rb1','r-rb2') AND deleted_at IS NOT NULL`).Scan(&deletedCount); err != nil {
		t.Fatal(err)
	}
	if refCount != 0 || expSnapCount != 4 || refSnapCount != 0 || deletedCount != 0 {
		t.Fatalf("expected clean rollback (ref=0, expSnap=4, refSnap=0, del=0), got ref=%d expSnap=%d refSnap=%d del=%d",
			refCount, expSnapCount, refSnapCount, deletedCount)
	}
}

func TestPartialAsymmetricCheckpointAndAppQueries(t *testing.T) {
	f := newTestFixture(t, "USD")
	f.addExpense("p-asym", "Apple Store", "2026-01-01", 10000, f.aliceID, map[string]int64{f.aliceID: 5000, f.bobID: 5000}, withSplitwiseID("801"))
	f.addExpense("r-asym", "Apple Store Refund", "2026-01-04", 5000, f.bobID, map[string]int64{f.aliceID: 5000}, withSplitwiseID("802"))

	// Create a checkpoint ONLY for Bob (Alice has NOT settled r-asym yet).
	now := "2026-01-10T12:00:00.000000000Z"
	exec := func(q string, args ...any) {
		if _, err := f.sqlDB.ExecContext(context.Background(), q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	exec(`INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_minor, currency, method, settled_date, created_by, created_at)
	      VALUES ('st-bob', ?, ?, ?, 1000, 'USD', 'venmo', '2026-01-10', ?, ?)`, f.groupID, f.bobID, f.carolID, f.bobID, now)
	exec(`INSERT INTO user_checkpoints (id, group_id, user_id, settlement_id, seq, settled_date, created_at)
	      VALUES ('cp-bob', ?, ?, 'st-bob', 1, '2026-01-10', ?)`, f.groupID, f.bobID, now)
	exec(`INSERT INTO expense_user_snapshots (id, expense_id, user_checkpoint_id, user_id, description, icon, category, payee, expense_date, total_minor, paid_by_user_id, owed_minor, user_net_minor, splits_json, created_at)
	      VALUES ('sn-bob', 'r-asym', 'cp-bob', ?, 'Apple Store Refund', '', 'Other', '', '2026-01-04', 5000, ?, 0, 5000, ?, ?)`,
		f.bobID, f.bobID, `{"user-alice":5000}`, now)

	planPath := filepath.Join(f.dir, "asym.json")
	if err := runScan([]string{"--db", f.dbPath, "--group", f.groupID, "--out", planPath}); err != nil {
		t.Fatalf("scan: %v", err)
	}
	plan, err := loadPlan(planPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Entries) != 1 || !plan.Entries[0].IsSettled || plan.Entries[0].SnapshotCount != 1 {
		t.Fatalf("expected 1 settled entry with snapshot_count=1, got %+v", plan.Entries)
	}
	plan.Entries[0].Approve = true
	if err := savePlanJSON(planPath, plan); err != nil {
		t.Fatal(err)
	}

	beforeBals := f.balances()
	beforeCP := f.checkpointSums()
	if err := runApply([]string{"--db", f.dbPath, "--plan", planPath}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if err := assertBalancesEqual(beforeBals, f.balances(), "USD"); err != nil {
		t.Fatal(err)
	}
	if err := assertCheckpointSumsEqual(beforeCP, f.checkpointSums(), "USD"); err != nil {
		t.Fatal(err)
	}

	// Verify real internal/db/sqlc queries match stampCheckpointTx semantics.
	q := sqlc.New(f.sqlDB)
	ctx := context.Background()
	bobLatest, err := q.ListLatestRefundSnapshotsForUser(ctx, sqlc.ListLatestRefundSnapshotsForUserParams{
		GroupID: f.groupID,
		UserID:  f.bobID,
	})
	if err != nil {
		t.Fatalf("ListLatestRefundSnapshotsForUser(bob): %v", err)
	}
	if len(bobLatest) != 1 || bobLatest[0].UserNetMinor != 5000 || bobLatest[0].CreditedMinor != 5000 || bobLatest[0].ExpenseID != "p-asym" {
		t.Fatalf("unexpected bob refund snapshot: %+v", bobLatest)
	}
	aliceLatest, err := q.ListLatestRefundSnapshotsForUser(ctx, sqlc.ListLatestRefundSnapshotsForUserParams{
		GroupID: f.groupID,
		UserID:  f.aliceID,
	})
	if err != nil {
		t.Fatalf("ListLatestRefundSnapshotsForUser(alice): %v", err)
	}
	if len(aliceLatest) != 0 {
		t.Fatalf("expected 0 refund snapshots for unsettled alice, got %+v", aliceLatest)
	}
	byCP, err := q.ListRefundSnapshotsForCheckpoint(ctx, "cp-bob")
	if err != nil {
		t.Fatalf("ListRefundSnapshotsForCheckpoint: %v", err)
	}
	if len(byCP) != 1 || byCP[0].ReceivedByUserID != f.aliceID || byCP[0].AmountMinor != 5000 {
		t.Fatalf("unexpected checkpoint refund snapshot: %+v", byCP)
	}
	byExp, err := q.ListRefundSnapshotsForExpense(ctx, sqlc.ListRefundSnapshotsForExpenseParams{
		GroupID:   f.groupID,
		ExpenseID: "p-asym",
	})
	if err != nil {
		t.Fatalf("ListRefundSnapshotsForExpense: %v", err)
	}
	if len(byExp) != 1 || byExp[0].RefundID != byCP[0].RefundID {
		t.Fatalf("unexpected expense refund snapshots: %+v", byExp)
	}
}

func TestSettledRefundSnapshotInclusionRules(t *testing.T) {
	f := newTestFixture(t, "USD")
	// 1. Standard form where qCredit == 0 (received_by_user_id Alice NOT in credited_by_user),
	//    plus a 3rd member Carol who has a zero-owed expense_user_snapshot (must be deleted, not copied to refund_user_snapshots).
	f.addExpense("p-inc", "Chair", "2026-01-01", 10000, f.aliceID, map[string]int64{f.aliceID: 5000, f.bobID: 5000})
	f.addExpense("r-inc", "Chair Return", "2026-01-04", 5000, f.bobID, map[string]int64{f.aliceID: 5000, f.carolID: 0})
	cpByUser := f.addSettlementAndCheckpoints("st-inc", f.bobID, f.aliceID, 1000, "2026-01-10", []string{"p-inc", "r-inc"})
	// Add a synthetic 0-net snapshot for Carol on r-inc.
	now := "2026-01-10T18:00:00.000000000Z"
	exec := func(q string, args ...any) {
		if _, err := f.sqlDB.ExecContext(context.Background(), q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	exec(`INSERT INTO user_checkpoints (id, group_id, user_id, settlement_id, seq, settled_date, created_at)
	      VALUES ('cp-carol', ?, ?, 'st-inc', 1, '2026-01-10', ?)`, f.groupID, f.carolID, now)
	exec(`INSERT INTO expense_user_snapshots (id, expense_id, user_checkpoint_id, user_id, description, icon, category, payee, expense_date, total_minor, paid_by_user_id, owed_minor, user_net_minor, splits_json, created_at)
	      VALUES ('sn-carol', 'r-inc', 'cp-carol', ?, 'Chair Return', '', 'Other', '', '2026-01-04', 5000, ?, 0, 0, ?, ?)`,
		f.carolID, f.bobID, `{"user-alice":5000,"user-carol":0}`, now)

	// 2. Settled minimal-form conversion (rev=6000, debt=3000).
	f.addExpense("p-mset", "Desk", "2026-01-02", 10000, f.aliceID, map[string]int64{f.aliceID: 5000, f.bobID: 5000})
	f.addExpense("r-mset", "Desk Return", "2026-01-05", 6000, f.bobID, map[string]int64{f.aliceID: 3000, f.bobID: 3000})
	f.addSettlementAndCheckpoints("st-mset", f.bobID, f.aliceID, 500, "2026-01-12", []string{"p-mset", "r-mset"})

	planPath := filepath.Join(f.dir, "inc.json")
	if err := savePlanJSON(planPath, MigrationPlan{
		GroupID: f.groupID,
		Entries: []PlanEntry{
			{Approve: true, ReverseExpenseID: "r-inc", ParentExpenseID: "p-inc"},
			{Approve: true, ReverseExpenseID: "r-mset", ParentExpenseID: "p-mset", UseMinimalForm: true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := runApply([]string{"--db", f.dbPath, "--plan", planPath}); err != nil {
		t.Fatalf("apply: %v", err)
	}

	// Carol's old snapshot on r-inc must be deleted and NOT mirrored into refund_user_snapshots.
	var carolExpSnaps, carolRefSnaps int
	if err := f.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM expense_user_snapshots WHERE expense_id = 'r-inc'`).Scan(&carolExpSnaps); err != nil {
		t.Fatal(err)
	}
	if err := f.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM refund_user_snapshots WHERE user_id = ?`, f.carolID).Scan(&carolRefSnaps); err != nil {
		t.Fatal(err)
	}
	if carolExpSnaps != 0 || carolRefSnaps != 0 {
		t.Fatalf("expected carolExpSnaps=0 carolRefSnaps=0, got %d / %d", carolExpSnaps, carolRefSnaps)
	}
	// Alice received r-inc with credited=0 -> still gets a refund_user_snapshots row on cpByUser[Alice] with net=-5000.
	var aliceCred, aliceNet int64
	if err := f.sqlDB.QueryRowContext(context.Background(),
		`SELECT credited_minor, user_net_minor FROM refund_user_snapshots WHERE expense_id = 'p-inc' AND user_checkpoint_id = ?`, cpByUser[f.aliceID],
	).Scan(&aliceCred, &aliceNet); err != nil {
		t.Fatalf("query alice inc snapshot: %v", err)
	}
	if aliceCred != 0 || aliceNet != -5000 {
		t.Fatalf("expected alice credited=0 net=-5000, got %d / %d", aliceCred, aliceNet)
	}
	// Minimal settled conversion r-mset: Alice credited=0 net=-3000, Bob credited=3000 net=+3000.
	var minAmt int64
	if err := f.sqlDB.QueryRowContext(context.Background(), `SELECT amount_minor FROM refunds WHERE expense_id = 'p-mset'`).Scan(&minAmt); err != nil {
		t.Fatal(err)
	}
	if minAmt != 3000 {
		t.Fatalf("expected minimal refund amount 3000, got %d", minAmt)
	}
}

func TestApplyIdempotencyAndPostApplyScan(t *testing.T) {
	f := newTestFixture(t, "USD")
	f.addExpense("p-id", "Steam Game", "2026-01-01", 6000, f.aliceID, map[string]int64{f.aliceID: 3000, f.bobID: 3000}, withSplitwiseID("901"))
	f.addExpense("r-id", "Steam Game Refund", "2026-01-03", 2000, f.bobID, map[string]int64{f.aliceID: 2000}, withSplitwiseID("902"))

	planPath := filepath.Join(f.dir, "id.json")
	if err := runScan([]string{"--db", f.dbPath, "--group", f.groupID, "--out", planPath}); err != nil {
		t.Fatalf("scan: %v", err)
	}
	plan, err := loadPlan(planPath)
	if err != nil {
		t.Fatal(err)
	}
	plan.Entries[0].Approve = true
	if err := savePlanJSON(planPath, plan); err != nil {
		t.Fatal(err)
	}
	backupDir := filepath.Join(f.dir, "backups")
	if err := runApply([]string{"--db", f.dbPath, "--plan", planPath, "--backup-dir", backupDir}); err != nil {
		t.Fatalf("first apply: %v", err)
	}

	// Re-running apply must fail cleanly with "already soft-deleted" and no second backup or refund.
	err = runApply([]string{"--db", f.dbPath, "--plan", planPath, "--backup-dir", backupDir})
	if err == nil || !strings.Contains(err.Error(), "already soft-deleted") {
		t.Fatalf("expected already soft-deleted error on re-apply, got %v", err)
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected still only 1 backup after rejected re-apply, got %v err=%v", entries, err)
	}

	// Post-apply scan must omit r-id, and adding another refund sees reduced remaining cap (4000).
	plan2Path := filepath.Join(f.dir, "id2.json")
	if err := runScan([]string{"--db", f.dbPath, "--group", f.groupID, "--out", plan2Path}); err != nil {
		t.Fatalf("post-apply scan: %v", err)
	}
	plan2, err := loadPlan(plan2Path)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan2.Entries) != 0 {
		t.Fatalf("expected 0 candidates after apply, got %+v", plan2.Entries)
	}
	f.addExpense("r-id2", "Steam Second Refund", "2026-01-05", 1000, f.bobID, map[string]int64{f.aliceID: 1000}, withSplitwiseID("903"))
	if err := runScan([]string{"--db", f.dbPath, "--group", f.groupID, "--out", plan2Path}); err != nil {
		t.Fatalf("second scan: %v", err)
	}
	plan2, err = loadPlan(plan2Path)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan2.Entries) != 1 || plan2.Entries[0].ParentRemainingMinor != 4000 {
		t.Fatalf("expected remaining cap 4000, got %+v", plan2.Entries)
	}
}

func TestApplyManualOverridesAndInvalidModes(t *testing.T) {
	f := newTestFixture(t, "USD")
	f.addExpense("p-ov", "Sony Store", "2026-01-01", 10000, f.aliceID, map[string]int64{f.aliceID: 6000, f.bobID: 4000})
	f.addExpense("r-ov", "Sony Refund", "2026-01-03", 5000, f.bobID, map[string]int64{f.aliceID: 2000, f.bobID: 3000})
	f.addExpense("r-zero", "Personal Spend", "2026-01-04", 1000, f.aliceID, map[string]int64{f.aliceID: 1000})
	f.addExpense("r-jpy", "Yen Refund", "2026-01-04", 1000, f.bobID, map[string]int64{f.aliceID: 1000}, func(o *expenseOpts) { o.currency = "JPY" })

	planPath := filepath.Join(f.dir, "ov.json")
	checkErr := func(name string, plan MigrationPlan, wantSubstr string) {
		t.Helper()
		if err := savePlanJSON(planPath, plan); err != nil {
			t.Fatal(err)
		}
		err := runApply([]string{"--db", f.dbPath, "--plan", planPath, "--dry-run"})
		if err == nil || !strings.Contains(err.Error(), wantSubstr) {
			t.Fatalf("%s: expected error containing %q, got %v", name, wantSubstr, err)
		}
	}

	// 0 approved entries exits cleanly.
	if err := savePlanJSON(planPath, MigrationPlan{GroupID: f.groupID, Entries: []PlanEntry{{Approve: false, ReverseExpenseID: "r-ov", ParentExpenseID: "p-ov"}}}); err != nil {
		t.Fatal(err)
	}
	if err := runApply([]string{"--db", f.dbPath, "--plan", planPath}); err != nil {
		t.Fatalf("0 approved entries should exit cleanly, got %v", err)
	}

	checkErr("missing group_id", MigrationPlan{Entries: []PlanEntry{{Approve: true, ReverseExpenseID: "r-ov", ParentExpenseID: "p-ov"}}}, "group_id")
	checkErr("negative amount", MigrationPlan{GroupID: f.groupID, Entries: []PlanEntry{{Approve: true, ReverseExpenseID: "r-ov", ParentExpenseID: "p-ov", ProposedAmountMinor: -100}}}, "must be positive")
	checkErr("oversized amount", MigrationPlan{GroupID: f.groupID, Entries: []PlanEntry{{Approve: true, ReverseExpenseID: "r-ov", ParentExpenseID: "p-ov", ProposedAmountMinor: ledger.MaxLedgerAmountMinor + 1}}}, "exceeds max")
	checkErr("non-member recipient", MigrationPlan{GroupID: f.groupID, Entries: []PlanEntry{{Approve: true, ReverseExpenseID: "r-ov", ParentExpenseID: "p-ov", ProposedReceivedByUserID: "ghost"}}}, "not a member")
	checkErr("negative credit", MigrationPlan{GroupID: f.groupID, Entries: []PlanEntry{{Approve: true, ReverseExpenseID: "r-ov", ParentExpenseID: "p-ov", ProposedAmountMinor: 5000, ProposedCreditedByUser: map[string]int64{f.aliceID: 6000, f.bobID: -1000}}}}, "non-negative")
	checkErr("sum mismatch", MigrationPlan{GroupID: f.groupID, Entries: []PlanEntry{{Approve: true, ReverseExpenseID: "r-ov", ParentExpenseID: "p-ov", ProposedAmountMinor: 5000, ProposedCreditedByUser: map[string]int64{f.aliceID: 2000, f.bobID: 2000}}}}, "sum of proposed_credited_by_user")
	checkErr("invalid mode", MigrationPlan{GroupID: f.groupID, Entries: []PlanEntry{{Approve: true, ReverseExpenseID: "r-ov", ParentExpenseID: "p-ov", ProposedMode: "items"}}}, "invalid proposed_mode")
	checkErr("mode split mismatch", MigrationPlan{GroupID: f.groupID, Entries: []PlanEntry{{Approve: true, ReverseExpenseID: "r-ov", ParentExpenseID: "p-ov", ProposedAmountMinor: 5000, ProposedMode: "proportional", ProposedCreditedByUser: map[string]int64{f.aliceID: 4000, f.bobID: 1000}}}}, "does not match \"proportional\" split result")
	checkErr("zero_net", MigrationPlan{GroupID: f.groupID, Entries: []PlanEntry{{Approve: true, ReverseExpenseID: "r-zero", ParentExpenseID: "p-ov"}}}, "zero_net")
	checkErr("currency_mismatch", MigrationPlan{GroupID: f.groupID, Entries: []PlanEntry{{Approve: true, ReverseExpenseID: "r-jpy", ParentExpenseID: "p-ov"}}}, "currency")

	// Valid explicit overrides with blank mode (auto-classified as proportional).
	if err := savePlanJSON(planPath, MigrationPlan{
		GroupID: f.groupID,
		Entries: []PlanEntry{{
			Approve:                  true,
			ReverseExpenseID:         "r-ov",
			ParentExpenseID:          "p-ov",
			ProposedAmountMinor:      5000,
			ProposedReceivedByUserID: f.aliceID,
			ProposedCreditedByUser:   map[string]int64{f.aliceID: 3000, f.bobID: 2000},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := runApply([]string{"--db", f.dbPath, "--plan", planPath}); err != nil {
		t.Fatalf("valid explicit override with blank mode failed: %v", err)
	}
	var mode string
	if err := f.sqlDB.QueryRowContext(context.Background(), `SELECT mode FROM refunds WHERE expense_id = 'p-ov'`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "proportional" {
		t.Fatalf("expected auto-classified proportional mode, got %q", mode)
	}

	// Reject full mode with existing active refund (caught by remaining refundable cap),
	// reject full mode with multiple approved conversions, and reject has_linked_refunds on reverse expense.
	f.addExpense("r-full2", "Sony Full", "2026-01-05", 10000, f.bobID, map[string]int64{f.aliceID: 4000, f.bobID: 6000})
	checkErr("full with existing refund", MigrationPlan{GroupID: f.groupID, Entries: []PlanEntry{{
		Approve:                  true,
		ReverseExpenseID:         "r-full2",
		ParentExpenseID:          "p-ov",
		ProposedMode:             "full",
		ProposedAmountMinor:      10000,
		ProposedReceivedByUserID: f.aliceID,
		ProposedCreditedByUser:   map[string]int64{f.aliceID: 6000, f.bobID: 4000},
	}}}, "exceeds remaining refundable balance")
	f.addExpense("p-mf", "Multi Full Parent", "2026-01-01", 10000, f.aliceID, map[string]int64{f.aliceID: 5000, f.bobID: 5000})
	f.addExpense("r-mf1", "Multi Full 1", "2026-01-02", 10000, f.bobID, map[string]int64{f.aliceID: 5000, f.bobID: 5000})
	f.addExpense("r-mf2", "Multi Full 2", "2026-01-03", 1000, f.bobID, map[string]int64{f.aliceID: 1000})
	checkErr("full with multiple approved conversions", MigrationPlan{GroupID: f.groupID, Entries: []PlanEntry{
		{Approve: true, ReverseExpenseID: "r-mf1", ParentExpenseID: "p-mf", ProposedMode: "full"},
		{Approve: true, ReverseExpenseID: "r-mf2", ParentExpenseID: "p-mf", ProposedMode: "custom"},
	}}, "only 1 approved conversion")
	f.addExpense("p-other", "Other", "2026-01-01", 10000, f.bobID, map[string]int64{f.aliceID: 5000, f.bobID: 5000})
	checkErr("has_linked_refunds", MigrationPlan{GroupID: f.groupID, Entries: []PlanEntry{{Approve: true, ReverseExpenseID: "p-ov", ParentExpenseID: "p-other"}}}, "active linked refund")

	// Corrupted existing refund splits_json must fail loadGroupState instead of silently masking data.
	if _, err := f.sqlDB.ExecContext(context.Background(), `UPDATE refunds SET splits_json = '{bad json' WHERE expense_id = 'p-ov'`); err != nil {
		t.Fatal(err)
	}
	if err := runApply([]string{"--db", f.dbPath, "--plan", planPath, "--dry-run"}); err == nil || !strings.Contains(err.Error(), "splits_json") {
		t.Fatalf("expected corrupted splits_json error, got %v", err)
	}
}

func TestAddSubcommandErrorPaths(t *testing.T) {
	f := newTestFixture(t, "USD")
	f.addExpense("p-add", "Store", "2026-01-01", 5000, f.aliceID, map[string]int64{f.aliceID: 2500, f.bobID: 2500})
	f.addExpense("r-add", "Store Ref", "2026-01-02", 2500, f.bobID, map[string]int64{f.aliceID: 2500})
	if _, err := f.sqlDB.ExecContext(context.Background(), `INSERT INTO groups (id, name, currency, created_at) VALUES ('grp-other', 'Other', 'USD', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}

	planPath := filepath.Join(f.dir, "add-err.json")
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing --db", []string{"--plan", planPath, "--reverse", "r-add", "--parent", "p-add"}, "--db is required"},
		{"missing --plan", []string{"--db", f.dbPath, "--reverse", "r-add", "--parent", "p-add"}, "--plan is required"},
		{"missing --reverse", []string{"--db", f.dbPath, "--plan", planPath, "--parent", "p-add"}, "--reverse is required"},
		{"missing --parent", []string{"--db", f.dbPath, "--plan", planPath, "--reverse", "r-add"}, "--parent is required"},
		{"missing --group on new plan", []string{"--db", f.dbPath, "--plan", planPath, "--reverse", "r-add", "--parent", "p-add"}, "--group is required"},
		{"nonexistent reverse", []string{"--db", f.dbPath, "--group", f.groupID, "--plan", planPath, "--reverse", "missing", "--parent", "p-add"}, "not found"},
		{"nonexistent parent", []string{"--db", f.dbPath, "--group", f.groupID, "--plan", planPath, "--reverse", "r-add", "--parent", "missing"}, "not found"},
		{"same id", []string{"--db", f.dbPath, "--group", f.groupID, "--plan", planPath, "--reverse", "p-add", "--parent", "p-add"}, "cannot be the same"},
	}
	for _, tc := range cases {
		err := runAdd(tc.args)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: expected error containing %q, got %v", tc.name, tc.want, err)
		}
	}

	// Infer group from group_name in existing plan, and reject mismatched --group.
	if err := savePlanJSON(planPath, MigrationPlan{GroupName: "Household", Entries: []PlanEntry{}}); err != nil {
		t.Fatal(err)
	}
	if err := runAdd([]string{"--db", f.dbPath, "--plan", planPath, "--reverse", "r-add", "--parent", "p-add"}); err != nil {
		t.Fatalf("expected add with group_name inference to succeed, got %v", err)
	}
	if err := runAdd([]string{"--db", f.dbPath, "--group", "grp-other", "--plan", planPath, "--reverse", "r-add", "--parent", "p-add"}); err == nil || !strings.Contains(err.Error(), "does not match plan group_id") {
		t.Fatalf("expected mismatched group error, got %v", err)
	}
}

func TestScanEdgeCasesAndBoundaries(t *testing.T) {
	f := newTestFixture(t, "USD")
	// 1. Deleted parent must be excluded.
	f.addExpense("p-del", "Deleted Store", "2026-01-01", 5000, f.aliceID, map[string]int64{f.aliceID: 2500, f.bobID: 2500}, withSplitwiseID("1001"))
	if _, err := f.sqlDB.ExecContext(context.Background(), `UPDATE expenses SET deleted_at = '2026-01-02T00:00:00Z' WHERE id = 'p-del'`); err != nil {
		t.Fatal(err)
	}
	f.addExpense("r-del", "Deleted Store Refund", "2026-01-03", 2500, f.bobID, map[string]int64{f.aliceID: 2500}, withSplitwiseID("1002"))

	// 2. Non-Splitwise expense ignored by default, included with --all-expenses.
	f.addExpense("p-non-sw", "Whole Foods", "2026-01-01", 8000, f.aliceID, map[string]int64{f.aliceID: 4000, f.bobID: 4000})
	f.addExpense("r-non-sw", "Whole Foods Cash Back", "2026-01-04", 2000, f.bobID, map[string]int64{f.aliceID: 2000})

	// 3. Currency mismatch (JPY rev vs USD parent) must NOT auto-match.
	f.addExpense("p-curr", "Tokyo Hotel", "2026-01-01", 10000, f.aliceID, map[string]int64{f.aliceID: 5000, f.bobID: 5000}, withSplitwiseID("1003"))
	f.addExpense("r-curr", "Tokyo Hotel Refund", "2026-01-03", 5000, f.bobID, map[string]int64{f.aliceID: 5000}, withSplitwiseID("1004"), func(o *expenseOpts) { o.currency = "JPY" })

	// 4. Invalid date on rev must NOT bypass date window checks.
	f.addExpense("r-baddate", "Tokyo Hotel Return", "bad-date", 2000, f.bobID, map[string]int64{f.aliceID: 2000}, withSplitwiseID("1005"))

	// 5. Boundary checks for --max-days (10 vs 11) and RefundParentMinDays (-3 vs -4).
	f.addExpense("p-win", "Zara Jacket", "2026-05-10", 10000, f.aliceID, map[string]int64{f.aliceID: 5000, f.bobID: 5000}, withSplitwiseID("1006"))
	f.addExpense("r-win10", "Zara Jacket Refund", "2026-05-20", 3000, f.bobID, map[string]int64{f.aliceID: 3000}, withSplitwiseID("1007"))
	f.addExpense("r-win-neg3", "Zara Jacket Credit", "2026-05-07", 2000, f.bobID, map[string]int64{f.aliceID: 2000}, withSplitwiseID("1008"))
	f.addExpense("r-win-neg4", "Zara Jacket Rebate", "2026-05-06", 1000, f.bobID, map[string]int64{f.aliceID: 1000}, withSplitwiseID("1009"))

	// 6. Long note (>500 chars) emits note_exceeds_500_chars warning without truncating.
	f.addComment("r-win10", f.bobID, strings.Repeat("x", 520), "2026-05-20T13:00:00Z")

	// Reject negative --max-days.
	planPath := filepath.Join(f.dir, "edge.json")
	if err := runScan([]string{"--db", f.dbPath, "--group", f.groupID, "--out", planPath, "--max-days", "-1"}); err == nil {
		t.Fatal("expected scan to reject negative --max-days")
	}

	if err := runScan([]string{"--db", f.dbPath, "--group", f.groupID, "--out", planPath, "--max-days", "10"}); err != nil {
		t.Fatalf("scan: %v", err)
	}
	plan, err := loadPlan(planPath)
	if err != nil {
		t.Fatal(err)
	}
	byRev := make(map[string]PlanEntry, len(plan.Entries))
	for _, e := range plan.Entries {
		byRev[e.ReverseExpenseID] = e
	}
	if _, found := byRev["r-non-sw"]; found {
		t.Fatal("non-Splitwise expense should be excluded without --all-expenses")
	}
	if e := byRev["r-del"]; e.ParentExpenseID != "" {
		t.Fatalf("deleted parent should not match, got %+v", e)
	}
	if e := byRev["r-curr"]; e.ParentExpenseID != "" || !strings.Contains(strings.Join(e.Warnings, " "), "currency_mismatch") {
		t.Fatalf("expected JPY rev to stay unmatched with currency_mismatch, got %+v", e)
	}
	if e := byRev["r-baddate"]; e.ParentExpenseID != "" || !strings.Contains(strings.Join(e.Warnings, " "), "missing_or_invalid_date") {
		t.Fatalf("expected invalid date rev to stay unmatched with warning, got %+v", e)
	}
	if e := byRev["r-win10"]; e.ParentExpenseID != "p-win" {
		t.Fatalf("expected day_diff=10 to match with --max-days=10, got %+v", e)
	}
	if !strings.Contains(strings.Join(byRev["r-win10"].Warnings, " "), "note_exceeds_500_chars") {
		t.Fatalf("expected note_exceeds_500_chars warning, got %v", byRev["r-win10"].Warnings)
	}
	if e := byRev["r-win-neg3"]; e.ParentExpenseID != "p-win" {
		t.Fatalf("expected day_diff=-3 to match p-win, got %+v", e)
	}
	if e := byRev["r-win-neg4"]; e.ParentExpenseID != "" {
		t.Fatalf("expected day_diff=-4 NOT to match p-win, got %+v", e)
	}

	// With --max-days=9, r-win10 should no longer match p-win; with --all-expenses, r-non-sw ("cash back") matches p-non-sw.
	if err := runScan([]string{"--db", f.dbPath, "--group", f.groupID, "--out", planPath, "--max-days", "9", "--all-expenses"}); err != nil {
		t.Fatalf("scan --max-days=9 --all-expenses: %v", err)
	}
	plan, err = loadPlan(planPath)
	if err != nil {
		t.Fatal(err)
	}
	byRev = make(map[string]PlanEntry, len(plan.Entries))
	for _, e := range plan.Entries {
		byRev[e.ReverseExpenseID] = e
	}
	if e := byRev["r-win10"]; e.ParentExpenseID != "" {
		t.Fatalf("expected day_diff=10 NOT to match with --max-days=9, got %+v", e)
	}
	if e := byRev["r-non-sw"]; e.ParentExpenseID != "p-non-sw" {
		t.Fatalf("expected --all-expenses to match 'cash back' reverse expense, got %+v", e)
	}
}

func TestBackupPermissionsSpacesQuotesAndCollisionSafety(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my dir's data")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "split's ledger.db")
	sqlDB, err := db.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	now := "2026-01-01T00:00:00.000000000Z"
	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES ('u1', 'a@e.com', 'Alice', '` + now + `')`,
		`INSERT INTO users (id, email, name, created_at) VALUES ('u2', 'b@e.com', 'Bob', '` + now + `')`,
		`INSERT INTO groups (id, name, currency, created_at) VALUES ('g1', 'Trip', 'USD', '` + now + `')`,
		`INSERT INTO group_members (group_id, user_id, role, joined_at) VALUES ('g1', 'u1', 'owner', '` + now + `')`,
		`INSERT INTO group_members (group_id, user_id, role, joined_at) VALUES ('g1', 'u2', 'member', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, currency, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('p1', 'g1', 'Hotel', '2026-01-01', 10000, 'USD', 'u1', 'exact', 'u1', '` + now + `', '` + now + `')`,
		`INSERT INTO expense_splits (id, expense_id, user_id, owed_minor, share_value) VALUES ('s1', 'p1', 'u1', 5000, 0), ('s2', 'p1', 'u2', 5000, 0)`,
		`INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, currency, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('r1', 'g1', 'Hotel Refund', '2026-01-02', 5000, 'USD', 'u2', 'exact', 'u2', '` + now + `', '` + now + `')`,
		`INSERT INTO expense_splits (id, expense_id, user_id, owed_minor, share_value) VALUES ('s3', 'r1', 'u1', 5000, 0)`,
	} {
		if _, err := sqlDB.ExecContext(context.Background(), stmt); err != nil {
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}
	// Do NOT checkpoint WAL before apply — verify VACUUM INTO captures uncheckpointed rows!
	backupDir := filepath.Join(dir, "backup's out")
	planPath := filepath.Join(dir, "plan.json")
	if err := savePlanJSON(planPath, MigrationPlan{
		GroupID: "g1",
		Entries: []PlanEntry{{Approve: true, ReverseExpenseID: "r1", ParentExpenseID: "p1"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := runApply([]string{"--db", dbPath, "--plan", planPath, "--backup-dir", backupDir}); err != nil {
		t.Fatalf("apply with spaces/quotes: %v", err)
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 backup file, got %v err=%v", entries, err)
	}
	backupFile := filepath.Join(backupDir, entries[0].Name())
	info, err := os.Stat(backupFile)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected backup mode 0600, got %o", perm)
	}
	backupDB, err := openReadOnlyDB(context.Background(), backupFile)
	if err != nil {
		t.Fatalf("open backup: %v", err)
	}
	defer func() { _ = backupDB.Close() }()
	var expCount int
	if err := backupDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM expenses WHERE deleted_at IS NULL`).Scan(&expCount); err != nil {
		t.Fatal(err)
	}
	if expCount != 2 {
		t.Fatalf("expected 2 uncheckpointed active expenses inside backup, got %d", expCount)
	}

	// Verify vacuumIntoPath never deletes a pre-existing file on collision.
	existing := filepath.Join(backupDir, "existing.db")
	sentinel := []byte("keep-me")
	if err := os.WriteFile(existing, sentinel, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := vacuumIntoPath(context.Background(), sqlDB, existing); err == nil {
		t.Fatal("expected collision error from VACUUM INTO")
	}
	got, err := os.ReadFile(existing)
	if err != nil || string(got) != string(sentinel) {
		t.Fatalf("collision deleted or corrupted pre-existing file: got=%q err=%v", got, err)
	}
}
