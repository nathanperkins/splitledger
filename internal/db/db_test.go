package db_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/testdb"
)

func openTestDB(t *testing.T) (*sql.DB, *sqlc.Queries) {
	t.Helper()
	sqlDB := testdb.Open(t)
	return sqlDB, sqlc.New(sqlDB)
}

func countMigrationFiles(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("migrations")
	if err != nil {
		t.Fatalf("read migrations dir: %v", err)
	}
	count := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			count++
		}
	}
	return count
}

func assertMigrationApplied(t *testing.T, ctx context.Context, conn *sql.DB, version string) {
	t.Helper()
	var exists int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations WHERE version = ?", version).Scan(&exists); err != nil {
		t.Fatalf("check schema_migrations for %s: %v", version, err)
	}
	if exists != 1 {
		t.Fatalf("expected migration %s to be applied in schema_migrations", version)
	}
}

func TestMigrationsIdempotentAndWALOnFile(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "nested", "splitledger.db")

	conn1, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	var journalMode string
	if err := conn1.QueryRowContext(ctx, "PRAGMA journal_mode;").Scan(&journalMode); err != nil {
		t.Fatalf("check journal_mode: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}
	if err := db.Migrate(ctx, conn1); err != nil {
		t.Fatalf("re-run migrate on open conn: %v", err)
	}
	if err := conn1.Close(); err != nil {
		t.Fatalf("close conn1: %v", err)
	}

	conn2, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("re-open db: %v", err)
	}
	defer func() { _ = conn2.Close() }()

	wantCount := countMigrationFiles(t)
	var count int
	if err := conn2.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	if count != wantCount {
		t.Fatalf("schema_migrations count = %d, want %d", count, wantCount)
	}
	assertMigrationApplied(t, ctx, conn2, "012_recurring_frequency.sql")
}

func TestMigration006To007UpgradePreservesRowsAndFKs(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-007 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "007_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)
	if len(preVersions) != 6 {
		_ = preDB.Close()
		t.Fatalf("expected 6 pre-007 migrations, got %v", preVersions)
	}

	now := db.NowRFC3339()
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	// Seed pre-007 data including settlement_user_checkpoints rows.
	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_alex', 'alex@example.com', 'Alex', '` + now + `')`,
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_sam', 'sam@example.com', 'Sam', '` + now + `')`,
		`INSERT INTO groups (id, name, created_at) VALUES ('g_1', 'Household', '` + now + `')`,
		`INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_cents, method, settled_date, created_by, created_at) VALUES ('s_1', 'g_1', 'u_sam', 'u_alex', 5000, 'venmo', '2026-12-10', 'u_sam', '` + now + `')`,
		`INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_cents, method, settled_date, created_by, created_at) VALUES ('s_2', 'g_1', 'u_sam', 'u_alex', 2000, 'zelle', '2026-12-18', 'u_sam', '` + now + `')`,
		`INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_cents, method, settled_date, created_by, created_at) VALUES ('s_3', 'g_1', 'u_sam', 'u_alex', 3000, 'bank', '2026-12-20', 'u_sam', '` + now + `')`,
		`INSERT INTO user_checkpoints (id, group_id, user_id, settlement_id, seq, settled_date, created_at) VALUES ('c_1', 'g_1', 'u_sam', 's_1', 1, '2026-12-10', '` + now + `')`,
		`INSERT INTO user_checkpoints (id, group_id, user_id, settlement_id, seq, settled_date, created_at) VALUES ('c_2', 'g_1', 'u_sam', 's_3', 2, '2026-12-20', '` + now + `')`,
		`INSERT INTO settlement_user_checkpoints (settlement_id, user_id, user_checkpoint_id) VALUES ('s_1', 'u_sam', 'c_1')`,
		`INSERT INTO settlement_user_checkpoints (settlement_id, user_id, user_checkpoint_id) VALUES ('s_2', 'u_sam', 'c_2')`,
	} {
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed pre-007 stmt %q: %v", stmt, err)
		}
	}
	// Confirm the old UNIQUE(user_checkpoint_id) constraint actually blocked multi-settlement closes pre-007.
	if _, err := preDB.ExecContext(ctx, `
		INSERT INTO settlement_user_checkpoints (settlement_id, user_id, user_checkpoint_id)
		VALUES ('s_3', 'u_sam', 'c_2')
	`); err == nil {
		_ = preDB.Close()
		t.Fatal("expected pre-007 schema to reject second settlement for c_2")
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-007 db: %v", err)
	}

	// Run full db.Open to apply migrations 007+ on top of existing data.
	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db via db.Open: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	var migCount int
	if err := upgraded.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&migCount); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	wantMigCount := countMigrationFiles(t)
	if migCount != wantMigCount {
		t.Fatalf("schema_migrations count = %d, want %d", migCount, wantMigCount)
	}

	// Confirm both pre-007 rows survived intact.
	rows, err := upgraded.QueryContext(ctx, `SELECT settlement_id, user_id, user_checkpoint_id FROM settlement_user_checkpoints ORDER BY settlement_id`)
	if err != nil {
		t.Fatalf("query preserved rows: %v", err)
	}
	var gotRows []string
	for rows.Next() {
		var sid, uid, cid string
		if err := rows.Scan(&sid, &uid, &cid); err != nil {
			_ = rows.Close()
			t.Fatalf("scan preserved row: %v", err)
		}
		gotRows = append(gotRows, sid+":"+uid+":"+cid)
	}
	_ = rows.Close()
	wantRows := []string{"s_1:u_sam:c_1", "s_2:u_sam:c_2"}
	if !slices.Equal(gotRows, wantRows) {
		t.Fatalf("preserved rows = %v, want %v", gotRows, wantRows)
	}

	// Confirm inserting a second settlement closed by c_2 now succeeds.
	if _, err := upgraded.ExecContext(ctx, `
		INSERT INTO settlement_user_checkpoints (settlement_id, user_id, user_checkpoint_id)
		VALUES ('s_3', 'u_sam', 'c_2')
	`); err != nil {
		t.Fatalf("expected post-007 insert for s_3 -> c_2 to succeed, got: %v", err)
	}

	// Confirm PRAGMA foreign_key_check returns 0 rows.
	fkRows, err := upgraded.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	if fkRows.Next() {
		_ = fkRows.Close()
		t.Fatal("expected 0 foreign_key_check violations after migration 007")
	}
	_ = fkRows.Close()

	// Confirm all three FK constraints (settlement_id, user_id, user_checkpoint_id) reject missing parents.
	for _, tc := range []struct {
		name string
		sid  string
		uid  string
		cid  string
	}{
		{"missing settlement_id", "s_missing", "u_alex", "c_1"},
		{"missing user_id", "s_1", "u_missing", "c_1"},
		{"missing user_checkpoint_id", "s_1", "u_alex", "c_missing"},
	} {
		if _, err := upgraded.ExecContext(ctx, `
			INSERT INTO settlement_user_checkpoints (settlement_id, user_id, user_checkpoint_id)
			VALUES (?, ?, ?)
		`, tc.sid, tc.uid, tc.cid); err == nil {
			t.Fatalf("expected FK failure for %s after migration 007", tc.name)
		}
	}
}

func TestMigration007To008UpgradeBackfillsCategoriesAndPreservesFKs(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_008.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-008 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "008_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)
	if len(preVersions) != 7 {
		_ = preDB.Close()
		t.Fatalf("expected 7 pre-008 migrations, got %v", preVersions)
	}

	now := db.NowRFC3339()
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	// Seed pre-008 data across expenses, recurring_rules, import_draft_rows, and expense_user_snapshots.
	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_alex', 'alex@example.com', 'Alex', '` + now + `')`,
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_sam', 'sam@example.com', 'Sam', '` + now + `')`,
		`INSERT INTO groups (id, name, created_at) VALUES ('g_1', 'Household', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, description, tags_json, expense_date, amount_cents, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_groc', 'g_1', 'Trader Joes', '["groceries","weekly"]', '2026-12-01', 10000, 'u_alex', 'equal', 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, description, tags_json, expense_date, amount_cents, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_coffee', 'g_1', 'Blue Bottle', '["coffee"]', '2026-12-02', 1200, 'u_alex', 'equal', 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, description, tags_json, expense_date, amount_cents, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_rent', 'g_1', 'Monthly Rent', '["rent"]', '2026-12-03', 200000, 'u_alex', 'equal', 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, description, tags_json, expense_date, amount_cents, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_misc', 'g_1', 'Random Item', '["untagged-custom"]', '2026-12-04', 1500, 'u_sam', 'equal', 'u_sam', '` + now + `', '` + now + `')`,
		`INSERT INTO recurring_rules (id, group_id, description, tags_json, amount_cents, paid_by_user_id, split_mode, day_of_month, next_run_date, active, created_by, created_at, updated_at) VALUES ('rr_net', 'g_1', 'Sonic Fiber', '["internet"]', 5000, 'u_alex', 'default', 1, '2026-12-01', 1, 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO recurring_rules (id, group_id, description, tags_json, amount_cents, paid_by_user_id, split_mode, day_of_month, next_run_date, active, created_by, created_at, updated_at) VALUES ('rr_other', 'g_1', 'Misc Sub', '[]', 1000, 'u_alex', 'default', 5, '2026-12-05', 1, 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_cents, method, settled_date, created_by, created_at) VALUES ('s_1', 'g_1', 'u_sam', 'u_alex', 5000, 'venmo', '2026-12-10', 'u_sam', '` + now + `')`,
		`INSERT INTO user_checkpoints (id, group_id, user_id, settlement_id, seq, settled_date, created_at) VALUES ('c_1', 'g_1', 'u_sam', 's_1', 1, '2026-12-10', '` + now + `')`,
		`INSERT INTO expense_user_snapshots (id, expense_id, user_checkpoint_id, user_id, description, icon, expense_date, total_cents, paid_by_user_id, owed_cents, user_net_cents, splits_json, created_at) VALUES ('snap_1', 'e_groc', 'c_1', 'u_sam', 'Trader Joes', '🛒', '2026-12-01', 10000, 'u_alex', 5000, -5000, '{"u_alex":5000,"u_sam":5000}', '` + now + `')`,
		`INSERT INTO import_drafts (id, owner_user_id, target_group_id, source, parser_mode, created_at, updated_at) VALUES ('d_1', 'u_alex', 'g_1', 'generic', 'local_csv', '` + now + `', '` + now + `')`,
		`INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, description, amount_cents, tags_json, paid_by_user_id, fingerprint) VALUES ('dr_1', 'd_1', 0, '2026-12-06', 'Uber Ride', 2400, '["transport"]', 'u_alex', 'fp_1')`,
	} {
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed pre-008 stmt %q: %v", stmt, err)
		}
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-008 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db to 008 via db.Open: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	var migCount int
	if err := upgraded.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&migCount); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	wantMigCount := countMigrationFiles(t)
	if migCount != wantMigCount {
		t.Fatalf("schema_migrations count = %d, want %d", migCount, wantMigCount)
	}

	var groupCats string
	if err := upgraded.QueryRowContext(ctx, `SELECT categories_json FROM groups WHERE id = 'g_1'`).Scan(&groupCats); err != nil {
		t.Fatalf("query group categories_json: %v", err)
	}
	wantGroupCats := `["Groceries","Dining","Household","Utilities","Housing","Transport","Travel","Shopping","Health","Entertainment","Other"]`
	if groupCats != wantGroupCats {
		t.Fatalf("group categories_json = %q, want %q", groupCats, wantGroupCats)
	}

	for id, wantCat := range map[string]string{
		"e_groc":   "Groceries",
		"e_coffee": "Dining",
		"e_rent":   "Housing",
		"e_misc":   "Other",
	} {
		var got string
		if err := upgraded.QueryRowContext(ctx, `SELECT category FROM expenses WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatalf("query expense %s category: %v", id, err)
		}
		if got != wantCat {
			t.Fatalf("expense %s category = %q, want %q", id, got, wantCat)
		}
	}

	for id, wantCat := range map[string]string{
		"rr_net":   "Utilities",
		"rr_other": "Other",
	} {
		var got string
		if err := upgraded.QueryRowContext(ctx, `SELECT category FROM recurring_rules WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatalf("query recurring_rule %s category: %v", id, err)
		}
		if got != wantCat {
			t.Fatalf("recurring_rule %s category = %q, want %q", id, got, wantCat)
		}
	}

	var snapCat string
	if err := upgraded.QueryRowContext(ctx, `SELECT category FROM expense_user_snapshots WHERE id = 'snap_1'`).Scan(&snapCat); err != nil {
		t.Fatalf("query snapshot category: %v", err)
	}
	if snapCat != "Groceries" {
		t.Fatalf("snapshot category = %q, want Groceries", snapCat)
	}

	var draftRowCat string
	if err := upgraded.QueryRowContext(ctx, `SELECT category FROM import_draft_rows WHERE id = 'dr_1'`).Scan(&draftRowCat); err != nil {
		t.Fatalf("query import_draft_row category: %v", err)
	}
	if draftRowCat != "Transport" {
		t.Fatalf("import_draft_row category = %q, want Transport", draftRowCat)
	}

	fkRows, err := upgraded.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	if fkRows.Next() {
		_ = fkRows.Close()
		t.Fatal("expected 0 foreign_key_check violations after migration 008")
	}
	_ = fkRows.Close()
}

func TestMigration008To009UpgradeAddsPayeeAndPreservesFKs(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_009.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-009 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "009_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)
	if len(preVersions) != 8 {
		_ = preDB.Close()
		t.Fatalf("expected 8 pre-009 migrations, got %v", preVersions)
	}

	now := db.NowRFC3339()
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_alex', 'alex@example.com', 'Alex', '` + now + `')`,
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_sam', 'sam@example.com', 'Sam', '` + now + `')`,
		`INSERT INTO groups (id, name, created_at) VALUES ('g_1', 'Household', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, description, category, tags_json, expense_date, amount_cents, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_1', 'g_1', 'Weekly groceries', 'Groceries', '["groceries"]', '2026-12-01', 10000, 'u_alex', 'equal', 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO recurring_rules (id, group_id, description, category, tags_json, amount_cents, paid_by_user_id, split_mode, day_of_month, next_run_date, active, created_by, created_at, updated_at) VALUES ('rr_1', 'g_1', 'Fiber internet', 'Utilities', '["internet"]', 5000, 'u_alex', 'default', 1, '2026-12-01', 1, 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_cents, method, settled_date, created_by, created_at) VALUES ('s_1', 'g_1', 'u_sam', 'u_alex', 5000, 'venmo', '2026-12-10', 'u_sam', '` + now + `')`,
		`INSERT INTO user_checkpoints (id, group_id, user_id, settlement_id, seq, settled_date, created_at) VALUES ('c_1', 'g_1', 'u_sam', 's_1', 1, '2026-12-10', '` + now + `')`,
		`INSERT INTO expense_user_snapshots (id, expense_id, user_checkpoint_id, user_id, description, icon, category, expense_date, total_cents, paid_by_user_id, owed_cents, user_net_cents, splits_json, created_at) VALUES ('snap_1', 'e_1', 'c_1', 'u_sam', 'Weekly groceries', '🛒', 'Groceries', '2026-12-01', 10000, 'u_alex', 5000, -5000, '{"u_alex":5000,"u_sam":5000}', '` + now + `')`,
		`INSERT INTO import_drafts (id, owner_user_id, target_group_id, source, parser_mode, created_at, updated_at) VALUES ('d_1', 'u_alex', 'g_1', 'generic', 'local_csv', '` + now + `', '` + now + `')`,
		`INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, description, amount_cents, category, tags_json, paid_by_user_id, fingerprint) VALUES ('dr_1', 'd_1', 0, '2026-12-06', 'Uber Ride', 2400, 'Transport', '["transport"]', 'u_alex', 'fp_1')`,
	} {
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed pre-009 stmt %q: %v", stmt, err)
		}
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-009 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db to 009 via db.Open: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	var migCount int
	if err := upgraded.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&migCount); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	wantMigCount := countMigrationFiles(t)
	if migCount != wantMigCount {
		t.Fatalf("schema_migrations count = %d, want %d", migCount, wantMigCount)
	}

	for _, tc := range []struct {
		query string
		want  string
	}{
		{`SELECT payee || '|' || description FROM expenses WHERE id = 'e_1'`, `|Weekly groceries`},
		{`SELECT payee || '|' || description FROM recurring_rules WHERE id = 'rr_1'`, `|Fiber internet`},
		{`SELECT payee || '|' || description FROM expense_user_snapshots WHERE id = 'snap_1'`, `|Weekly groceries`},
		{`SELECT payee || '|' || description FROM import_draft_rows WHERE id = 'dr_1'`, `|Uber Ride`},
	} {
		var got string
		if err := upgraded.QueryRowContext(ctx, tc.query).Scan(&got); err != nil {
			t.Fatalf("query %q: %v", tc.query, err)
		}
		if got != tc.want {
			t.Fatalf("query %q = %q, want %q", tc.query, got, tc.want)
		}
	}

	fkRows, err := upgraded.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	if fkRows.Next() {
		_ = fkRows.Close()
		t.Fatal("expected 0 foreign_key_check violations after migration 009")
	}
	_ = fkRows.Close()
}

func TestMigration009To010UpgradeAddsReplaceColumnsAndPreservesFKs(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_010.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-010 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "010_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)
	if len(preVersions) != 9 {
		_ = preDB.Close()
		t.Fatalf("expected 9 pre-010 migrations, got %v", preVersions)
	}

	now := db.NowRFC3339()
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_alex', 'alex@example.com', 'Alex', '` + now + `')`,
		`INSERT INTO groups (id, name, created_at) VALUES ('g_1', 'Household', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, payee, description, category, tags_json, expense_date, amount_cents, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_1', 'g_1', 'Trader Joes', 'Weekly groceries', 'Groceries', '["groceries"]', '2026-12-01', 10000, 'u_alex', 'equal', 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO import_drafts (id, owner_user_id, target_group_id, source, parser_mode, created_at, updated_at) VALUES ('d_1', 'u_alex', 'g_1', 'generic', 'local_csv', '` + now + `', '` + now + `')`,
		`INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, payee, description, amount_cents, category, tags_json, paid_by_user_id, fingerprint, duplicate_of_expense_id, duplicate_reason) VALUES ('dr_1', 'd_1', 0, '2026-12-01', 'Trader Joes', 'Groceries', 10000, 'Groceries', '["groceries"]', 'u_alex', 'fp_1', 'e_1', 'exact_fingerprint')`,
	} {
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed pre-010 stmt %q: %v", stmt, err)
		}
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-010 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db to 010 via db.Open: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	var migCount int
	if err := upgraded.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&migCount); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	wantMigCount := countMigrationFiles(t)
	if migCount != wantMigCount {
		t.Fatalf("schema_migrations count = %d, want %d", migCount, wantMigCount)
	}

	var replaceExisting int
	var replaceExpID sql.NullString
	if err := upgraded.QueryRowContext(ctx, `SELECT replace_existing, replace_expense_id FROM import_draft_rows WHERE id = 'dr_1'`).Scan(&replaceExisting, &replaceExpID); err != nil {
		t.Fatalf("query upgraded row: %v", err)
	}
	if replaceExisting != 0 || replaceExpID.Valid {
		t.Fatalf("expected replace_existing=0 and replace_expense_id=NULL, got %d / %v", replaceExisting, replaceExpID)
	}

	// CHECK constraint rejects values other than 0/1.
	if _, err := upgraded.ExecContext(ctx, `UPDATE import_draft_rows SET replace_existing = 2 WHERE id = 'dr_1'`); err == nil {
		t.Fatal("expected CHECK constraint failure for replace_existing = 2")
	}
	// FK rejects missing replace_expense_id.
	if _, err := upgraded.ExecContext(ctx, `UPDATE import_draft_rows SET replace_expense_id = 'e_missing' WHERE id = 'dr_1'`); err == nil {
		t.Fatal("expected FK failure for missing replace_expense_id")
	}
	// Valid FK succeeds.
	if _, err := upgraded.ExecContext(ctx, `UPDATE import_draft_rows SET replace_existing = 1, replace_expense_id = 'e_1' WHERE id = 'dr_1'`); err != nil {
		t.Fatalf("expected valid replace_expense_id update to succeed: %v", err)
	}

	fkRows, err := upgraded.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	if fkRows.Next() {
		_ = fkRows.Close()
		t.Fatal("expected 0 foreign_key_check violations after migration 010")
	}
	_ = fkRows.Close()
}

func TestMigration010To011UpgradePreservesUsersAndValidatesColor(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_011.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-011 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "011_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)
	if len(preVersions) != 10 {
		_ = preDB.Close()
		t.Fatalf("expected 10 pre-011 migrations, got %v", preVersions)
	}

	now := db.NowRFC3339()
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, avatar_url, venmo_handle, created_at) VALUES ('u_alex', 'alex@example.com', 'Alex', 'https://lh3.googleusercontent.com/alex.png', 'alex-demo', '` + now + `')`,
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_sam', 'sam@example.com', 'Sam', '` + now + `')`,
	} {
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed pre-011 stmt %q: %v", stmt, err)
		}
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-011 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db to 011 via db.Open: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	var migCount int
	if err := upgraded.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&migCount); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	wantMigCount := countMigrationFiles(t)
	if migCount != wantMigCount {
		t.Fatalf("schema_migrations count = %d, want %d", migCount, wantMigCount)
	}
	assertMigrationApplied(t, ctx, upgraded, "011_user_avatars.sql")

	var name, avatarURL, avatarEmoji, avatarColor string
	var avatarURI sql.NullString
	if err := upgraded.QueryRowContext(ctx, `SELECT name, avatar_url, avatar_emoji, avatar_color, avatar_uri FROM users WHERE id = 'u_alex'`).
		Scan(&name, &avatarURL, &avatarEmoji, &avatarColor, &avatarURI); err != nil {
		t.Fatalf("query upgraded user: %v", err)
	}
	if name != "Alex" || avatarURL != "https://lh3.googleusercontent.com/alex.png" || avatarEmoji != "" || avatarColor != "" || avatarURI.Valid {
		t.Fatalf("unexpected upgraded user row: name=%q url=%q emoji=%q color=%q uri=%v", name, avatarURL, avatarEmoji, avatarColor, avatarURI)
	}

	// Allowlisted color succeeds; arbitrary CSS/hex is rejected by CHECK constraint.
	if _, err := upgraded.ExecContext(ctx, `UPDATE users SET avatar_emoji = '🦊', avatar_color = '#0f766e' WHERE id = 'u_alex'`); err != nil {
		t.Fatalf("expected valid avatar update to succeed: %v", err)
	}
	if _, err := upgraded.ExecContext(ctx, `UPDATE users SET avatar_color = 'red;background:url(x)' WHERE id = 'u_alex'`); err == nil {
		t.Fatal("expected CHECK constraint failure for invalid avatar_color")
	}

	// Unique non-null avatar_uri index prevents two users sharing the same photo URI.
	if _, err := upgraded.ExecContext(ctx, `UPDATE users SET avatar_uri = 'local://avatar_1.png' WHERE id = 'u_alex'`); err != nil {
		t.Fatalf("expected valid avatar_uri update to succeed: %v", err)
	}
	if _, err := upgraded.ExecContext(ctx, `UPDATE users SET avatar_uri = 'local://avatar_1.png' WHERE id = 'u_sam'`); err == nil {
		t.Fatal("expected UNIQUE constraint failure for duplicate avatar_uri")
	}

	fkRows, err := upgraded.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	if fkRows.Next() {
		_ = fkRows.Close()
		t.Fatal("expected 0 foreign_key_check violations after migration 011")
	}
	_ = fkRows.Close()
}

func TestMigration010To012UpgradeAddsFrequencyAndPreservesFKs(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_012.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-012 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "012_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)
	if len(preVersions) == 0 || !slices.Contains(preVersions, "010_import_replace_expense.sql") {
		_ = preDB.Close()
		t.Fatalf("expected non-empty pre-012 migrations including 010_import_replace_expense.sql, got %v", preVersions)
	}

	now := db.NowRFC3339()
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_alex', 'alex@example.com', 'Alex', '` + now + `')`,
		`INSERT INTO groups (id, name, created_at) VALUES ('g_1', 'Household', '` + now + `')`,
		`INSERT INTO recurring_rules (id, group_id, payee, description, category, tags_json, amount_cents, paid_by_user_id, split_mode, day_of_month, next_run_date, active, created_by, created_at, updated_at) VALUES ('rr_existing', 'g_1', 'Sonic', 'Fiber internet', 'Utilities', '["internet"]', 5000, 'u_alex', 'default', 1, '2026-12-01', 1, 'u_alex', '` + now + `', '` + now + `')`,
	} {
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed pre-012 stmt %q: %v", stmt, err)
		}
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-012 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db to 012 via db.Open: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	var migCount int
	if err := upgraded.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&migCount); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	wantMigCount := countMigrationFiles(t)
	if migCount != wantMigCount {
		t.Fatalf("schema_migrations count = %d, want %d", migCount, wantMigCount)
	}
	assertMigrationApplied(t, ctx, upgraded, "012_recurring_frequency.sql")

	var freq string
	if err := upgraded.QueryRowContext(ctx, `SELECT frequency FROM recurring_rules WHERE id = 'rr_existing'`).Scan(&freq); err != nil {
		t.Fatalf("query upgraded frequency: %v", err)
	}
	if freq != "monthly" {
		t.Fatalf("existing recurring_rule frequency = %q, want monthly", freq)
	}

	for _, bad := range []string{"daily", "custom", "", "annual"} {
		if _, err := upgraded.ExecContext(ctx, `UPDATE recurring_rules SET frequency = ? WHERE id = 'rr_existing'`, bad); err == nil {
			t.Fatalf("expected CHECK constraint failure for frequency = %q", bad)
		}
	}
	for _, valid := range []string{"weekly", "biweekly", "monthly", "quarterly", "yearly"} {
		if _, err := upgraded.ExecContext(ctx, `UPDATE recurring_rules SET frequency = ? WHERE id = 'rr_existing'`, valid); err != nil {
			t.Fatalf("expected valid frequency %q update to succeed: %v", valid, err)
		}
	}

	fkRows, err := upgraded.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	if fkRows.Next() {
		_ = fkRows.Close()
		t.Fatal("expected 0 foreign_key_check violations after migration 012")
	}
	_ = fkRows.Close()
}

func TestMigrationPre013ToLatestUpgradeAddsMetadataAndPreservesFKs(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_013.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-013 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "013_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)
	if !slices.Contains(preVersions, "010_import_replace_expense.sql") {
		_ = preDB.Close()
		t.Fatalf("expected pre-013 migrations to include 010_import_replace_expense.sql, got %v", preVersions)
	}

	now := db.NowRFC3339()
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_alex', 'alex@example.com', 'Alex', '` + now + `')`,
		`INSERT INTO groups (id, name, created_at) VALUES ('g_1', 'Household', '` + now + `')`,
		`INSERT INTO import_drafts (id, owner_user_id, target_group_id, source, parser_mode, created_at, updated_at) VALUES ('d_1', 'u_alex', 'g_1', 'generic', 'local_csv', '` + now + `', '` + now + `')`,
		`INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, payee, description, amount_cents, category, tags_json, paid_by_user_id, fingerprint) VALUES ('dr_1', 'd_1', 0, '2026-12-01', 'Trader Joes', 'Groceries', 10000, 'Groceries', '["groceries"]', 'u_alex', 'fp_1')`,
	} {
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed pre-013 stmt %q: %v", stmt, err)
		}
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-013 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db to 013 via db.Open: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	var migCount int
	if err := upgraded.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&migCount); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	wantMigCount := countMigrationFiles(t)
	if migCount != wantMigCount {
		t.Fatalf("schema_migrations count = %d, want %d", migCount, wantMigCount)
	}
	assertMigrationApplied(t, ctx, upgraded, "013_import_draft_metadata.sql")

	var metaJSON string
	if err := upgraded.QueryRowContext(ctx, `SELECT metadata_json FROM import_draft_rows WHERE id = 'dr_1'`).Scan(&metaJSON); err != nil {
		t.Fatalf("query upgraded row metadata_json: %v", err)
	}
	if metaJSON != "{}" {
		t.Fatalf("expected existing row metadata_json='{}', got %q", metaJSON)
	}

	if _, err := upgraded.ExecContext(ctx, `UPDATE import_draft_rows SET metadata_json = '{"order_id":"ORD-99"}' WHERE id = 'dr_1'`); err != nil {
		t.Fatalf("expected metadata_json update to succeed: %v", err)
	}

	fkRows, err := upgraded.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	if fkRows.Next() {
		_ = fkRows.Close()
		t.Fatal("expected 0 foreign_key_check violations after migration 013")
	}
	if err := fkRows.Err(); err != nil {
		_ = fkRows.Close()
		t.Fatalf("PRAGMA foreign_key_check rows error: %v", err)
	}
	_ = fkRows.Close()
}

func TestMigrationPre014ToLatestUpgradeRenamesCentsToMinorAndPreservesData(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_014.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-014 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "014_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)
	if !slices.Contains(preVersions, "013_import_draft_metadata.sql") {
		_ = preDB.Close()
		t.Fatalf("expected pre-014 migrations to include 013_import_draft_metadata.sql, got %v", preVersions)
	}

	now := db.NowRFC3339()
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_alex', 'alex@example.com', 'Alex', '` + now + `')`,
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_sam', 'sam@example.com', 'Sam', '` + now + `')`,
		`INSERT INTO groups (id, name, created_at) VALUES ('g_1', 'Household', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, payee, description, category, tags_json, expense_date, amount_cents, currency, paid_by_user_id, split_mode, tax_cents, tip_cents, created_by, created_at, updated_at) VALUES ('e_1', 'g_1', 'Trader Joes', 'Weekly groceries', 'Groceries', '["groceries"]', '2026-12-01', 10050, 'USD', 'u_alex', 'equal', 450, 100, 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO expense_splits (id, expense_id, user_id, owed_cents, share_value) VALUES ('es_1', 'e_1', 'u_sam', 5025, 1)`,
		`INSERT INTO expense_items (id, expense_id, name, amount_cents, quantity, assigned_user_ids_json) VALUES ('ei_1', 'e_1', 'Apples', 550, 2, '["u_alex","u_sam"]')`,
		`INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_cents, method, settled_date, created_by, created_at) VALUES ('s_1', 'g_1', 'u_sam', 'u_alex', 5025, 'venmo', '2026-12-10', 'u_sam', '` + now + `')`,
		`INSERT INTO user_checkpoints (id, group_id, user_id, settlement_id, seq, settled_date, created_at) VALUES ('c_1', 'g_1', 'u_sam', 's_1', 1, '2026-12-10', '` + now + `')`,
		`INSERT INTO expense_user_snapshots (id, expense_id, user_checkpoint_id, user_id, payee, description, icon, category, expense_date, total_cents, paid_by_user_id, owed_cents, user_net_cents, splits_json, created_at) VALUES ('snap_1', 'e_1', 'c_1', 'u_sam', 'Trader Joes', 'Weekly groceries', '🛒', 'Groceries', '2026-12-01', 10050, 'u_alex', 5025, -5025, '{"u_alex":5025,"u_sam":5025}', '` + now + `')`,
		`INSERT INTO adjustments (id, group_id, expense_id, affected_user_id, kind, baseline_checkpoint_id, baseline_total_cents, baseline_user_net_cents, baseline_splits_json, updated_total_cents, updated_user_net_cents, updated_splits_json, delta_cents, summary, created_by, created_at, updated_at) VALUES ('adj_1', 'g_1', 'e_1', 'u_sam', 'edit', 'c_1', 10050, -5025, '{}', 11050, -5525, '{}', -500, 'Edited total', 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO refunds (id, group_id, expense_id, description, refund_date, amount_cents, currency, received_by_user_id, mode, refunded_items_json, splits_json, status, note, created_by, created_at, updated_at) VALUES ('r_1', 'g_1', 'e_1', 'Returned apples', '2026-12-12', 550, 'USD', 'u_alex', 'proportional', '[]', '{}', 'confirmed', '', 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO refund_user_snapshots (id, refund_id, expense_id, user_checkpoint_id, user_id, description, refund_date, amount_cents, received_by_user_id, credited_cents, user_net_cents, splits_json, created_at) VALUES ('rsnap_1', 'r_1', 'e_1', 'c_1', 'u_sam', 'Returned apples', '2026-12-12', 550, 'u_alex', 275, 275, '{}', '` + now + `')`,
		`INSERT INTO recurring_rules (id, group_id, payee, description, category, tags_json, amount_cents, currency, paid_by_user_id, split_mode, day_of_month, frequency, next_run_date, active, created_by, created_at, updated_at) VALUES ('rr_1', 'g_1', 'Sonic', 'Fiber internet', 'Utilities', '["internet"]', 5000, 'USD', 'u_alex', 'default', 1, 'monthly', '2027-01-01', 1, 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO import_drafts (id, owner_user_id, target_group_id, source, parser_mode, created_at, updated_at) VALUES ('d_1', 'u_alex', 'g_1', 'generic', 'local_csv', '` + now + `', '` + now + `')`,
		`INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, payee, description, amount_cents, category, tags_json, paid_by_user_id, fingerprint) VALUES ('dr_1', 'd_1', 0, '2026-12-01', 'Trader Joes', 'Groceries', 10050, 'Groceries', '["groceries"]', 'u_alex', 'fp_1')`,
	} {
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed pre-014 stmt %q: %v", stmt, err)
		}
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-014 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db to 014 via db.Open: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	var migCount int
	if err := upgraded.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&migCount); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	wantMigCount := countMigrationFiles(t)
	if migCount != wantMigCount {
		t.Fatalf("schema_migrations count = %d, want %d", migCount, wantMigCount)
	}
	assertMigrationApplied(t, ctx, upgraded, "014_rename_cents_to_minor.sql")

	// Verify all 20 renamed columns across 10 tables preserved their values.
	var a, b, c, d, e int64
	if err := upgraded.QueryRowContext(ctx, `SELECT amount_minor, tax_minor, tip_minor FROM expenses WHERE id = 'e_1'`).Scan(&a, &b, &c); err != nil || a != 10050 || b != 450 || c != 100 {
		t.Fatalf("expenses minor mismatch: %d,%d,%d err=%v", a, b, c, err)
	}
	if err := upgraded.QueryRowContext(ctx, `SELECT owed_minor FROM expense_splits WHERE id = 'es_1'`).Scan(&a); err != nil || a != 5025 {
		t.Fatalf("expense_splits.owed_minor mismatch: %d err=%v", a, err)
	}
	if err := upgraded.QueryRowContext(ctx, `SELECT amount_minor FROM expense_items WHERE id = 'ei_1'`).Scan(&a); err != nil || a != 550 {
		t.Fatalf("expense_items.amount_minor mismatch: %d err=%v", a, err)
	}
	if err := upgraded.QueryRowContext(ctx, `SELECT amount_minor FROM settlements WHERE id = 's_1'`).Scan(&a); err != nil || a != 5025 {
		t.Fatalf("settlements.amount_minor mismatch: %d err=%v", a, err)
	}
	if err := upgraded.QueryRowContext(ctx, `SELECT total_minor, owed_minor, user_net_minor FROM expense_user_snapshots WHERE id = 'snap_1'`).Scan(&a, &b, &c); err != nil || a != 10050 || b != 5025 || c != -5025 {
		t.Fatalf("expense_user_snapshots minor mismatch: %d,%d,%d err=%v", a, b, c, err)
	}
	if err := upgraded.QueryRowContext(ctx, `SELECT baseline_total_minor, baseline_user_net_minor, updated_total_minor, updated_user_net_minor, delta_minor FROM adjustments WHERE id = 'adj_1'`).Scan(&a, &b, &c, &d, &e); err != nil || a != 10050 || b != -5025 || c != 11050 || d != -5525 || e != -500 {
		t.Fatalf("adjustments minor mismatch: %d,%d,%d,%d,%d err=%v", a, b, c, d, e, err)
	}
	if err := upgraded.QueryRowContext(ctx, `SELECT amount_minor FROM refunds WHERE id = 'r_1'`).Scan(&a); err != nil || a != 550 {
		t.Fatalf("refunds.amount_minor mismatch: %d err=%v", a, err)
	}
	if err := upgraded.QueryRowContext(ctx, `SELECT amount_minor, credited_minor, user_net_minor FROM refund_user_snapshots WHERE id = 'rsnap_1'`).Scan(&a, &b, &c); err != nil || a != 550 || b != 275 || c != 275 {
		t.Fatalf("refund_user_snapshots minor mismatch: %d,%d,%d err=%v", a, b, c, err)
	}
	if err := upgraded.QueryRowContext(ctx, `SELECT amount_minor FROM recurring_rules WHERE id = 'rr_1'`).Scan(&a); err != nil || a != 5000 {
		t.Fatalf("recurring_rules.amount_minor mismatch: %d err=%v", a, err)
	}
	if err := upgraded.QueryRowContext(ctx, `SELECT amount_minor FROM import_draft_rows WHERE id = 'dr_1'`).Scan(&a); err != nil || a != 10050 {
		t.Fatalf("import_draft_rows.amount_minor mismatch: %d err=%v", a, err)
	}

	// Verify CHECK constraints carried over to the renamed columns.
	for _, tc := range []struct {
		name string
		sql  string
	}{
		{"expenses.amount_minor=0", `UPDATE expenses SET amount_minor = 0 WHERE id = 'e_1'`},
		{"expenses.tax_minor<0", `UPDATE expenses SET tax_minor = -1 WHERE id = 'e_1'`},
		{"expenses.tip_minor<0", `UPDATE expenses SET tip_minor = -1 WHERE id = 'e_1'`},
		{"expense_splits.owed_minor<0", `UPDATE expense_splits SET owed_minor = -1 WHERE id = 'es_1'`},
		{"expense_items.amount_minor<0", `UPDATE expense_items SET amount_minor = -1 WHERE id = 'ei_1'`},
		{"settlements.amount_minor=0", `UPDATE settlements SET amount_minor = 0 WHERE id = 's_1'`},
		{"expense_user_snapshots.total_minor<0", `UPDATE expense_user_snapshots SET total_minor = -1 WHERE id = 'snap_1'`},
		{"expense_user_snapshots.owed_minor<0", `UPDATE expense_user_snapshots SET owed_minor = -1 WHERE id = 'snap_1'`},
		{"adjustments.baseline_total_minor<0", `UPDATE adjustments SET baseline_total_minor = -1 WHERE id = 'adj_1'`},
		{"adjustments.updated_total_minor<0", `UPDATE adjustments SET updated_total_minor = -1 WHERE id = 'adj_1'`},
		{"adjustments.delta_minor=0", `UPDATE adjustments SET delta_minor = 0 WHERE id = 'adj_1'`},
		{"refunds.amount_minor=0", `UPDATE refunds SET amount_minor = 0 WHERE id = 'r_1'`},
		{"refund_user_snapshots.amount_minor=0", `UPDATE refund_user_snapshots SET amount_minor = 0 WHERE id = 'rsnap_1'`},
		{"refund_user_snapshots.credited_minor<0", `UPDATE refund_user_snapshots SET credited_minor = -1 WHERE id = 'rsnap_1'`},
		{"recurring_rules.amount_minor=0", `UPDATE recurring_rules SET amount_minor = 0 WHERE id = 'rr_1'`},
		{"import_draft_rows.amount_minor=0", `UPDATE import_draft_rows SET amount_minor = 0 WHERE id = 'dr_1'`},
	} {
		if _, err := upgraded.ExecContext(ctx, tc.sql); err == nil {
			t.Fatalf("expected CHECK constraint failure for %s", tc.name)
		}
	}

	fkRows, err := upgraded.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	if fkRows.Next() {
		_ = fkRows.Close()
		t.Fatal("expected 0 foreign_key_check violations after migration 014")
	}
	if err := fkRows.Err(); err != nil {
		_ = fkRows.Close()
		t.Fatalf("PRAGMA foreign_key_check rows error: %v", err)
	}
	_ = fkRows.Close()
}

func TestMigrationPre015ToLatestUpgradeSupportsSplitwiseJSONAndPreservesFKs(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_015.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-015 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "015_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)
	if !slices.Contains(preVersions, "014_rename_cents_to_minor.sql") {
		_ = preDB.Close()
		t.Fatalf("expected pre-015 migrations to include 014_rename_cents_to_minor.sql, got %v", preVersions)
	}

	now := db.NowRFC3339()
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_alex', 'alex@example.com', 'Alex', '` + now + `')`,
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_sam', 'sam@example.com', 'Sam', '` + now + `')`,
		`INSERT INTO groups (id, name, created_at) VALUES ('g_1', 'Household', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, payee, description, category, tags_json, expense_date, amount_minor, currency, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_1', 'g_1', 'Trader Joes', 'Groceries', 'Groceries', '["groceries"]', '2026-12-01', 10050, 'USD', 'u_alex', 'equal', 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_minor, method, settled_date, created_by, created_at) VALUES ('s_1', 'g_1', 'u_sam', 'u_alex', 5025, 'venmo', '2026-12-10', 'u_sam', '` + now + `')`,
		`INSERT INTO refunds (id, group_id, expense_id, description, refund_date, amount_minor, currency, received_by_user_id, mode, refunded_items_json, splits_json, status, note, created_by, created_at, updated_at) VALUES ('r_1', 'g_1', 'e_1', 'Partial return', '2026-12-12', 500, 'USD', 'u_alex', 'proportional', '[]', '{}', 'confirmed', '', 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO import_drafts (id, owner_user_id, target_group_id, source, parser_mode, filename_hint, warnings_json, created_at, updated_at) VALUES ('d_1', 'u_alex', 'g_1', 'generic', 'local_csv', 'test.csv', '[]', '` + now + `', '` + now + `')`,
		`INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, payee, description, amount_minor, is_refund, category, tags_json, metadata_json, paid_by_user_id, split_mode, split_config_json, fingerprint, duplicate_of_expense_id, duplicate_reason, replace_existing, replace_expense_id, selected) VALUES ('dr_1', 'd_1', 0, '2026-12-01', 'Trader Joes', 'Groceries', 10050, 0, 'Groceries', '["groceries"]', '{"k":"v"}', 'u_alex', 'default', '{}', 'fp_1', 'e_1', 'exact_fingerprint', 0, NULL, 1)`,
	} {
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed pre-015 stmt %q: %v", stmt, err)
		}
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-015 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db to 015 via db.Open: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	assertMigrationApplied(t, ctx, upgraded, "015_splitwise_json_import.sql")

	var isStub int
	if err := upgraded.QueryRowContext(ctx, `SELECT is_stub FROM users WHERE id = 'u_alex'`).Scan(&isStub); err != nil || isStub != 0 {
		t.Fatalf("expected users.is_stub default 0, got %d err=%v", isStub, err)
	}

	// Verify sqlite_master rewrote FK to import_drafts (not import_drafts_new).
	var rowTableDDL string
	if err := upgraded.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'import_draft_rows'`).Scan(&rowTableDDL); err != nil {
		t.Fatalf("query import_draft_rows DDL: %v", err)
	}
	if strings.Contains(rowTableDDL, "import_drafts_new") {
		t.Fatalf("import_draft_rows DDL still references import_drafts_new: %s", rowTableDDL)
	}
	if !strings.Contains(rowTableDDL, "import_drafts") {
		t.Fatalf("import_draft_rows DDL missing import_drafts FK: %s", rowTableDDL)
	}

	// Verify existing row preserved with expected defaults.
	var (
		payee, desc, cat, meta, method, note string
		amt, isRefund, isSettlement          int64
		stTo, committedSt                    sql.NullString
	)
	if err := upgraded.QueryRowContext(ctx, `
		SELECT payee, description, amount_minor, is_refund, is_settlement, settlement_to_user_id, settlement_method, note, category, metadata_json, committed_settlement_id
		FROM import_draft_rows WHERE id = 'dr_1'
	`).Scan(&payee, &desc, &amt, &isRefund, &isSettlement, &stTo, &method, &note, &cat, &meta, &committedSt); err != nil {
		t.Fatalf("query preserved dr_1: %v", err)
	}
	if payee != "Trader Joes" || desc != "Groceries" || amt != 10050 || isRefund != 0 || isSettlement != 0 || stTo.Valid || method != "" || note != "" || cat != "Groceries" || meta != `{"k":"v"}` || committedSt.Valid {
		t.Fatalf("unexpected preserved dr_1 values: payee=%q desc=%q amt=%d isRef=%d isSt=%d stTo=%v method=%q note=%q cat=%q meta=%q cst=%v",
			payee, desc, amt, isRefund, isSettlement, stTo, method, note, cat, meta, committedSt)
	}

	// splitwise_json parser_mode is now accepted.
	if _, err := upgraded.ExecContext(ctx, `
		INSERT INTO import_drafts (id, owner_user_id, target_group_id, source, parser_mode, created_at, updated_at)
		VALUES ('d_sw', 'u_alex', 'g_1', 'splitwise', 'splitwise_json', ?, ?)
	`, now, now); err != nil {
		t.Fatalf("expected splitwise_json parser_mode to succeed: %v", err)
	}

	// CHECK constraints enforce mutual exclusivity and valid settlement_method.
	if _, err := upgraded.ExecContext(ctx, `
		INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, description, amount_minor, is_refund, is_settlement, paid_by_user_id, fingerprint)
		VALUES ('dr_bad_both_flags', 'd_sw', 0, '2026-12-01', 'Bad', 100, 1, 1, 'u_alex', 'fp')
	`); err == nil {
		t.Fatal("expected CHECK constraint failure for is_refund=1 and is_settlement=1")
	}
	if _, err := upgraded.ExecContext(ctx, `
		INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, description, amount_minor, is_settlement, settlement_method, paid_by_user_id, fingerprint)
		VALUES ('dr_bad_method', 'd_sw', 1, '2026-12-01', 'Bad', 100, 1, 'crypto', 'u_alex', 'fp')
	`); err == nil {
		t.Fatal("expected CHECK constraint failure for invalid settlement_method")
	}
	if _, err := upgraded.ExecContext(ctx, `
		INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, description, amount_minor, paid_by_user_id, fingerprint, committed_expense_id, committed_settlement_id)
		VALUES ('dr_bad_two_committed', 'd_sw', 2, '2026-12-01', 'Bad', 100, 'u_alex', 'fp', 'e_1', 's_1')
	`); err == nil {
		t.Fatal("expected CHECK constraint failure for multiple committed_*_id columns set")
	}
	if _, err := upgraded.ExecContext(ctx, `
		INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, description, amount_minor, paid_by_user_id, fingerprint, committed_expense_id, committed_refund_id, committed_settlement_id)
		VALUES ('dr_bad_all_committed', 'd_sw', 3, '2026-12-01', 'Bad', 100, 'u_alex', 'fp', 'e_1', 'r_1', 's_1')
	`); err == nil {
		t.Fatal("expected CHECK constraint failure for all three committed_*_id columns set")
	}
	if _, err := upgraded.ExecContext(ctx, `
		INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, description, amount_minor, is_settlement, settlement_to_user_id, settlement_method, note, paid_by_user_id, fingerprint, committed_settlement_id)
		VALUES ('dr_valid_st', 'd_sw', 0, '2026-12-10', 'Payment', 5025, 1, 'u_alex', 'venmo', 'memo', 'u_sam', 'fp_st', 's_1')
	`); err != nil {
		t.Fatalf("expected valid settlement draft row to succeed: %v", err)
	}

	// PRAGMA foreign_key_check must return 0 rows and no error.
	fkRows, err := upgraded.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	if fkRows.Next() {
		_ = fkRows.Close()
		t.Fatal("expected 0 foreign_key_check violations after migration 015")
	}
	if err := fkRows.Err(); err != nil {
		_ = fkRows.Close()
		t.Fatalf("PRAGMA foreign_key_check rows error: %v", err)
	}
	_ = fkRows.Close()
}

func TestFileMemoryDSNAndFixedWidthTimestamp(t *testing.T) {
	ctx := context.Background()
	conn, err := db.Open(ctx, "file::memory:?cache=private")
	if err != nil {
		t.Fatalf("open file::memory: dsn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	var fk int
	if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys;").Scan(&fk); err != nil {
		t.Fatalf("check foreign_keys: %v", err)
	}
	if fk != 1 {
		t.Fatalf("foreign_keys = %d, want 1", fk)
	}

	ts1 := db.NowRFC3339()
	if len(ts1) != len(db.FixedWidthRFC3339Layout) {
		t.Fatalf("NowRFC3339() len = %d (%q), want fixed width %d", len(ts1), ts1, len(db.FixedWidthRFC3339Layout))
	}
}

func TestForeignKeyAndCheckConstraints(t *testing.T) {
	ctx := context.Background()
	sqlDB, q := openTestDB(t)
	now := db.NowRFC3339()

	alex, err := q.CreateUser(ctx, sqlc.CreateUserParams{
		ID:        "u_alex",
		Email:     "alex@example.com",
		Name:      "Alex",
		CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("create alex: %v", err)
	}
	sam, err := q.CreateUser(ctx, sqlc.CreateUserParams{
		ID:        "u_sam",
		Email:     "sam@example.com",
		Name:      "Sam",
		CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("create sam: %v", err)
	}

	// Multiple NULL google_sub values are allowed under UNIQUE.
	if alex.GoogleSub.Valid || sam.GoogleSub.Valid {
		t.Fatalf("expected NULL google_sub for both users")
	}

	// Case-insensitive email uniqueness enforced by COLLATE NOCASE.
	if _, err := q.CreateUser(ctx, sqlc.CreateUserParams{
		ID:        "u_alex_dup",
		Email:     "ALEX@Example.COM",
		Name:      "Alex Dup",
		CreatedAt: now,
	}); err == nil {
		t.Fatal("expected COLLATE NOCASE UNIQUE error for duplicate email")
	}

	// Empty string google_sub rejected by CHECK constraint.
	if _, err := q.CreateUser(ctx, sqlc.CreateUserParams{
		ID:        "u_empty_sub",
		Email:     "empty@example.com",
		Name:      "Empty Sub",
		GoogleSub: sql.NullString{String: "", Valid: true},
		CreatedAt: now,
	}); err == nil {
		t.Fatal("expected CHECK constraint error for empty google_sub")
	}

	// Foreign key enforced on group_members.
	if err := q.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
		GroupID:  "nonexistent",
		UserID:   alex.ID,
		Role:     "owner",
		JoinedAt: now,
	}); err == nil {
		t.Fatal("expected foreign key error for nonexistent group_id")
	}

	// Invalid default_split_mode rejected by CHECK constraint.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO groups (id, name, default_split_mode, created_at)
		VALUES ('g_bad', 'Bad', 'itemized', ?)
	`, now); err == nil {
		t.Fatal("expected CHECK constraint error for default_split_mode='itemized'")
	}

	group, err := q.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID:                     "g_home",
		Name:                   "Household",
		DefaultSplitMode:       "equal",
		DefaultSplitConfigJson: "{}",
		SimplifyDebts:          1,
		CreatedAt:              now,
	})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}

	// expenses.amount_minor > 0 CHECK constraint.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, paid_by_user_id, split_mode, created_by, created_at, updated_at)
		VALUES ('e_zero', ?, 'Zero', '2026-12-01', 0, ?, 'equal', ?, ?, ?)
	`, group.ID, alex.ID, alex.ID, now, now); err == nil {
		t.Fatal("expected CHECK constraint error for expenses.amount_minor = 0")
	}

	// settlements.from_user_id <> to_user_id CHECK constraint.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_minor, method, settled_date, created_by, created_at)
		VALUES ('s_self', ?, ?, ?, 100, 'venmo', '2026-12-01', ?, ?)
	`, group.ID, alex.ID, alex.ID, alex.ID, now); err == nil {
		t.Fatal("expected CHECK constraint error for self-settlement")
	}

	// Insert valid expense with unique receipt_uri.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, paid_by_user_id, split_mode, receipt_uri, created_by, created_at, updated_at)
		VALUES ('e_1', ?, 'Groceries', '2026-12-01', 10000, ?, 'equal', 'local://rcpt1.jpg', ?, ?, ?)
	`, group.ID, alex.ID, alex.ID, now, now); err != nil {
		t.Fatalf("insert valid expense: %v", err)
	}
	// Duplicate receipt_uri must fail UNIQUE partial index.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, paid_by_user_id, split_mode, receipt_uri, created_by, created_at, updated_at)
		VALUES ('e_dup_rcpt', ?, 'Groceries Dup', '2026-12-01', 10000, ?, 'equal', 'local://rcpt1.jpg', ?, ?, ?)
	`, group.ID, alex.ID, alex.ID, now, now); err == nil {
		t.Fatal("expected UNIQUE partial index error for duplicate receipt_uri")
	}

	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_minor, method, settled_date, created_by, created_at)
		VALUES ('s_1', ?, ?, ?, 5000, 'venmo', '2026-12-02', ?, ?)
	`, group.ID, sam.ID, alex.ID, sam.ID, now); err != nil {
		t.Fatalf("insert settlement s_1: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_minor, method, settled_date, created_by, created_at)
		VALUES ('s_2', ?, ?, ?, 1000, 'venmo', '2026-12-09', ?, ?)
	`, group.ID, sam.ID, alex.ID, sam.ID, now); err != nil {
		t.Fatalf("insert settlement s_2: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO user_checkpoints (id, group_id, user_id, settlement_id, seq, settled_date, created_at)
		VALUES ('c_1', ?, ?, 's_1', 1, '2026-12-02', ?)
	`, group.ID, sam.ID, now); err != nil {
		t.Fatalf("insert checkpoint c_1: %v", err)
	}
	// Duplicate (settlement_id, user_id) in user_checkpoints must fail UNIQUE constraint.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO user_checkpoints (id, group_id, user_id, settlement_id, seq, settled_date, created_at)
		VALUES ('c_dup_s1', ?, ?, 's_1', 2, '2026-12-09', ?)
	`, group.ID, sam.ID, now); err == nil {
		t.Fatal("expected UNIQUE (settlement_id, user_id) error on user_checkpoints")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO user_checkpoints (id, group_id, user_id, settlement_id, seq, settled_date, created_at)
		VALUES ('c_2', ?, ?, 's_2', 2, '2026-12-09', ?)
	`, group.ID, sam.ID, now); err != nil {
		t.Fatalf("insert checkpoint c_2: %v", err)
	}

	// Multiple settlements closed by the same user_checkpoint_id are allowed (migration 007),
	// while PRIMARY KEY (settlement_id, user_id) and FKs remain enforced.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO settlement_user_checkpoints (settlement_id, user_id, user_checkpoint_id)
		VALUES ('s_1', ?, 'c_1')
	`, sam.ID); err != nil {
		t.Fatalf("insert settlement_user_checkpoints 1: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO settlement_user_checkpoints (settlement_id, user_id, user_checkpoint_id)
		VALUES ('s_2', ?, 'c_1')
	`, sam.ID); err != nil {
		t.Fatalf("expected second settlement closed by same checkpoint c_1 to succeed, got: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO settlement_user_checkpoints (settlement_id, user_id, user_checkpoint_id)
		VALUES ('s_1', ?, 'c_2')
	`, sam.ID); err == nil {
		t.Fatal("expected PRIMARY KEY (settlement_id, user_id) error on settlement_user_checkpoints")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO settlement_user_checkpoints (settlement_id, user_id, user_checkpoint_id)
		VALUES ('s_1', ?, 'c_missing')
	`, alex.ID); err == nil {
		t.Fatal("expected FK error for missing user_checkpoint_id on settlement_user_checkpoints")
	}
	var sucIdxCount int
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM sqlite_master
		WHERE type = 'index'
		  AND tbl_name = 'settlement_user_checkpoints'
		  AND name = 'idx_settlement_user_checkpoints_checkpoint'
	`).Scan(&sucIdxCount); err != nil || sucIdxCount != 1 {
		t.Fatalf("expected idx_settlement_user_checkpoints_checkpoint index, count=%d err=%v", sucIdxCount, err)
	}

	// delta_minor <> 0 CHECK constraint.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO adjustments (
			id, group_id, expense_id, affected_user_id, kind, baseline_checkpoint_id,
			baseline_total_minor, baseline_user_net_minor, baseline_splits_json,
			updated_total_minor, updated_user_net_minor, updated_splits_json,
			delta_minor, summary, settled_checkpoint_id, created_by, created_at, updated_at
		) VALUES (
			'a_zero', ?, 'e_1', ?, 'edit', 'c_1',
			10000, -5000, '{}',
			10000, -5000, '{}',
			0, 'no-op', NULL, ?, ?, ?
		)
	`, group.ID, sam.ID, alex.ID, now, now); err == nil {
		t.Fatal("expected CHECK constraint error for delta_minor = 0")
	}

	insertAdj := func(id string, settledCP any) error {
		_, err := sqlDB.ExecContext(ctx, `
			INSERT INTO adjustments (
				id, group_id, expense_id, affected_user_id, kind, baseline_checkpoint_id,
				baseline_total_minor, baseline_user_net_minor, baseline_splits_json,
				updated_total_minor, updated_user_net_minor, updated_splits_json,
				delta_minor, summary, settled_checkpoint_id, created_by, created_at, updated_at
			) VALUES (
				?, ?, 'e_1', ?, 'edit', 'c_1',
				10000, -5000, '{}',
				12000, -6000, '{}',
				-1000, 'edited', ?, ?, ?, ?
			)
		`, id, group.ID, sam.ID, settledCP, alex.ID, now, now)
		return err
	}

	if err := insertAdj("a_open_1", nil); err != nil {
		t.Fatalf("insert first open adjustment: %v", err)
	}
	if err := insertAdj("a_open_2", nil); err == nil {
		t.Fatal("expected partial unique index to reject second open adjustment")
	}
	if err := insertAdj("a_settled_1", "c_1"); err != nil {
		t.Fatalf("insert first settled adjustment: %v", err)
	}
	if err := insertAdj("a_settled_2", "c_2"); err != nil {
		t.Fatalf("insert second settled adjustment: %v", err)
	}

	// Refunds table CHECK and FK constraints.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO refunds (
			id, group_id, expense_id, description, refund_date, amount_minor, currency,
			received_by_user_id, mode, refunded_items_json, splits_json, status, note,
			created_by, created_at, updated_at
		) VALUES (
			'r_zero', ?, 'e_1', 'Zero refund', '2026-12-03', 0, 'USD',
			?, 'full', '[]', '{}', 'confirmed', '',
			?, ?, ?
		)
	`, group.ID, alex.ID, alex.ID, now, now); err == nil {
		t.Fatal("expected CHECK constraint error for refunds.amount_minor = 0")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO refunds (
			id, group_id, expense_id, description, refund_date, amount_minor, currency,
			received_by_user_id, mode, refunded_items_json, splits_json, status, note,
			created_by, created_at, updated_at
		) VALUES (
			'r_bad_mode', ?, 'e_1', 'Bad mode', '2026-12-03', 1000, 'USD',
			?, 'invalid', '[]', '{}', 'confirmed', '',
			?, ?, ?
		)
	`, group.ID, alex.ID, alex.ID, now, now); err == nil {
		t.Fatal("expected CHECK constraint error for refunds.mode='invalid'")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO refunds (
			id, group_id, expense_id, description, refund_date, amount_minor, currency,
			received_by_user_id, mode, refunded_items_json, splits_json, status, note,
			created_by, created_at, updated_at
		) VALUES (
			'r_bad_status', ?, 'e_1', 'Bad status', '2026-12-03', 1000, 'USD',
			?, 'full', '[]', '{}', 'settled', '',
			?, ?, ?
		)
	`, group.ID, alex.ID, alex.ID, now, now); err == nil {
		t.Fatal("expected CHECK constraint error for refunds.status='settled'")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO refunds (
			id, group_id, expense_id, description, refund_date, amount_minor, currency,
			received_by_user_id, mode, refunded_items_json, splits_json, status, note,
			created_by, created_at, updated_at
		) VALUES (
			'r_bad_fk', ?, 'e_missing', 'Bad FK', '2026-12-03', 1000, 'USD',
			?, 'full', '[]', '{}', 'confirmed', '',
			?, ?, ?
		)
	`, group.ID, alex.ID, alex.ID, now, now); err == nil {
		t.Fatal("expected FK constraint error for missing expense_id on refunds")
	}

	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO refunds (
			id, group_id, expense_id, description, refund_date, amount_minor, currency,
			received_by_user_id, mode, refunded_items_json, splits_json, status, note,
			created_by, created_at, updated_at
		) VALUES (
			'r_ok', ?, 'e_1', 'Valid refund', '2026-12-03', 1000, 'USD',
			?, 'proportional', '[]', '{}', 'confirmed', '',
			?, ?, ?
		)
	`, group.ID, alex.ID, alex.ID, now, now); err != nil {
		t.Fatalf("insert valid refund: %v", err)
	}

	// refund_user_snapshots CHECK and UNIQUE constraints.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO refund_user_snapshots (
			id, refund_id, expense_id, user_checkpoint_id, user_id,
			description, refund_date, amount_minor, received_by_user_id,
			credited_minor, user_net_minor, splits_json, created_at
		) VALUES (
			'rs_bad_credit', 'r_ok', 'e_1', 'c_1', ?,
			'Valid refund', '2026-12-03', 1000, ?,
			-1, -1, '{}', ?
		)
	`, sam.ID, alex.ID, now); err == nil {
		t.Fatal("expected CHECK constraint error for negative credited_minor")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO refund_user_snapshots (
			id, refund_id, expense_id, user_checkpoint_id, user_id,
			description, refund_date, amount_minor, received_by_user_id,
			credited_minor, user_net_minor, splits_json, created_at
		) VALUES (
			'rs_ok', 'r_ok', 'e_1', 'c_1', ?,
			'Valid refund', '2026-12-03', 1000, ?,
			500, 500, '{}', ?
		)
	`, sam.ID, alex.ID, now); err != nil {
		t.Fatalf("insert valid refund snapshot: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO refund_user_snapshots (
			id, refund_id, expense_id, user_checkpoint_id, user_id,
			description, refund_date, amount_minor, received_by_user_id,
			credited_minor, user_net_minor, splits_json, created_at
		) VALUES (
			'rs_dup', 'r_ok', 'e_1', 'c_1', ?,
			'Valid refund', '2026-12-03', 1000, ?,
			500, 500, '{}', ?
		)
	`, sam.ID, alex.ID, now); err == nil {
		t.Fatal("expected UNIQUE (refund_id, user_checkpoint_id, user_id) error")
	}

	// recurring_rules CHECK and FK constraints.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO recurring_rules (
			id, group_id, description, amount_minor, paid_by_user_id, split_mode,
			day_of_month, next_run_date, active, created_by, created_at, updated_at
		) VALUES (
			'rr_zero', ?, 'Internet', 0, ?, 'default', 1, '2026-12-01', 1, ?, ?, ?
		)
	`, group.ID, alex.ID, alex.ID, now, now); err == nil {
		t.Fatal("expected CHECK constraint error for recurring_rules.amount_minor = 0")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO recurring_rules (
			id, group_id, description, amount_minor, paid_by_user_id, split_mode,
			day_of_month, next_run_date, active, created_by, created_at, updated_at
		) VALUES (
			'rr_bad_mode', ?, 'Internet', 5000, ?, 'itemized', 1, '2026-12-01', 1, ?, ?, ?
		)
	`, group.ID, alex.ID, alex.ID, now, now); err == nil {
		t.Fatal("expected CHECK constraint error for recurring_rules.split_mode='itemized'")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO recurring_rules (
			id, group_id, description, amount_minor, paid_by_user_id, split_mode,
			day_of_month, next_run_date, active, created_by, created_at, updated_at
		) VALUES (
			'rr_bad_day0', ?, 'Internet', 5000, ?, 'default', 0, '2026-12-01', 1, ?, ?, ?
		)
	`, group.ID, alex.ID, alex.ID, now, now); err == nil {
		t.Fatal("expected CHECK constraint error for recurring_rules.day_of_month = 0")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO recurring_rules (
			id, group_id, description, amount_minor, paid_by_user_id, split_mode,
			day_of_month, next_run_date, active, created_by, created_at, updated_at
		) VALUES (
			'rr_bad_day32', ?, 'Internet', 5000, ?, 'default', 32, '2026-12-01', 1, ?, ?, ?
		)
	`, group.ID, alex.ID, alex.ID, now, now); err == nil {
		t.Fatal("expected CHECK constraint error for recurring_rules.day_of_month = 32")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO recurring_rules (
			id, group_id, description, amount_minor, paid_by_user_id, split_mode,
			day_of_month, next_run_date, active, created_by, created_at, updated_at
		) VALUES (
			'rr_bad_active', ?, 'Internet', 5000, ?, 'default', 15, '2026-12-15', 2, ?, ?, ?
		)
	`, group.ID, alex.ID, alex.ID, now, now); err == nil {
		t.Fatal("expected CHECK constraint error for recurring_rules.active = 2")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO recurring_rules (
			id, group_id, description, amount_minor, paid_by_user_id, split_mode,
			day_of_month, next_run_date, active, created_by, created_at, updated_at
		) VALUES (
			'rr_neg', ?, 'Internet', -500, ?, 'default', 1, '2026-12-01', 1, ?, ?, ?
		)
	`, group.ID, alex.ID, alex.ID, now, now); err == nil {
		t.Fatal("expected CHECK constraint error for negative recurring_rules.amount_minor")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO recurring_rules (
			id, group_id, description, amount_minor, paid_by_user_id, split_mode,
			day_of_month, next_run_date, active, created_by, created_at, updated_at
		) VALUES (
			'rr_bad_fk', 'g_missing', 'Internet', 5000, ?, 'default', 15, '2026-12-15', 1, ?, ?, ?
		)
	`, alex.ID, alex.ID, now, now); err == nil {
		t.Fatal("expected FK constraint error for missing group_id on recurring_rules")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO recurring_rules (
			id, group_id, description, amount_minor, paid_by_user_id, split_mode,
			day_of_month, next_run_date, active, created_by, created_at, updated_at
		) VALUES (
			'rr_bad_payer_fk', ?, 'Internet', 5000, 'u_missing', 'default', 15, '2026-12-15', 1, ?, ?, ?
		)
	`, group.ID, alex.ID, now, now); err == nil {
		t.Fatal("expected FK constraint error for missing paid_by_user_id on recurring_rules")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO recurring_rules (
			id, group_id, description, amount_minor, paid_by_user_id, split_mode,
			day_of_month, next_run_date, active, created_by, created_at, updated_at
		) VALUES (
			'rr_bad_creator_fk', ?, 'Internet', 5000, ?, 'default', 15, '2026-12-15', 1, 'u_missing', ?, ?
		)
	`, group.ID, alex.ID, now, now); err == nil {
		t.Fatal("expected FK constraint error for missing created_by on recurring_rules")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO recurring_rules (
			id, group_id, description, amount_minor, paid_by_user_id, split_mode,
			frequency, day_of_month, next_run_date, active, created_by, created_at, updated_at
		) VALUES (
			'rr_bad_freq', ?, 'Internet', 5000, ?, 'default', 'daily', 15, '2026-12-15', 1, ?, ?, ?
		)
	`, group.ID, alex.ID, alex.ID, now, now); err == nil {
		t.Fatal("expected CHECK constraint error for recurring_rules.frequency='daily'")
	}
	if _, err := q.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rr_ok",
		GroupID:         group.ID,
		Description:     "Sonic Fiber Internet",
		Icon:            "🌐",
		Category:        "Utilities",
		TagsJson:        `["utilities","internet"]`,
		AmountMinor:     5000,
		Currency:        "USD",
		PaidByUserID:    alex.ID,
		SplitMode:       "default",
		SplitConfigJson: "{}",
		Frequency:       "monthly",
		DayOfMonth:      31,
		NextRunDate:     "2026-12-31",
		Active:          1,
		CreatedBy:       alex.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}); err != nil {
		t.Fatalf("insert valid recurring rule: %v", err)
	}
	// ON DELETE RESTRICT prevents deleting a group or user referenced by recurring_rules.
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM groups WHERE id = ?`, group.ID); err == nil {
		t.Fatal("expected ON DELETE RESTRICT error deleting group referenced by recurring_rules")
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, alex.ID); err == nil {
		t.Fatal("expected ON DELETE RESTRICT error deleting user referenced by recurring_rules")
	}

	// attachments table CHECK, UNIQUE, and FK constraints.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO attachments (id, group_id, uri, content_type, size_bytes, uploaded_by, created_at)
		VALUES ('att_zero.jpg', ?, 'local://att_zero.jpg', 'image/jpeg', 0, ?, ?)
	`, group.ID, alex.ID, now); err == nil {
		t.Fatal("expected CHECK constraint error for attachments.size_bytes = 0")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO attachments (id, group_id, uri, content_type, size_bytes, uploaded_by, created_at)
		VALUES ('att_neg.jpg', ?, 'local://att_neg.jpg', 'image/jpeg', -5, ?, ?)
	`, group.ID, alex.ID, now); err == nil {
		t.Fatal("expected CHECK constraint error for negative attachments.size_bytes")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO attachments (id, group_id, uri, content_type, size_bytes, uploaded_by, created_at)
		VALUES ('att_bad_group.jpg', 'g_missing', 'local://att_bad_group.jpg', 'image/jpeg', 12, ?, ?)
	`, alex.ID, now); err == nil {
		t.Fatal("expected FK constraint error for missing group_id on attachments")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO attachments (id, group_id, uri, content_type, size_bytes, uploaded_by, created_at)
		VALUES ('att_bad_user.jpg', ?, 'local://att_bad_user.jpg', 'image/jpeg', 12, 'u_missing', ?)
	`, group.ID, now); err == nil {
		t.Fatal("expected FK constraint error for missing uploaded_by on attachments")
	}
	if _, err := q.CreateAttachment(ctx, sqlc.CreateAttachmentParams{
		ID:          "att_ok.jpg",
		GroupID:     group.ID,
		Uri:         "local://att_ok.jpg",
		ContentType: "image/jpeg",
		SizeBytes:   256,
		UploadedBy:  alex.ID,
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("insert valid attachment: %v", err)
	}
	if _, err := q.CreateAttachment(ctx, sqlc.CreateAttachmentParams{
		ID:          "att_dup_uri.jpg",
		GroupID:     group.ID,
		Uri:         "local://att_ok.jpg",
		ContentType: "image/jpeg",
		SizeBytes:   256,
		UploadedBy:  alex.ID,
		CreatedAt:   now,
	}); err == nil {
		t.Fatal("expected UNIQUE constraint error for duplicate attachments.uri")
	}
	// Clean delete helper works; verify group/user delete restriction via a second group/user.
	if err := q.DeleteAttachmentByURI(ctx, "local://att_ok.jpg"); err != nil {
		t.Fatalf("delete attachment by uri: %v", err)
	}
	if _, err := q.GetAttachmentByURI(ctx, "local://att_ok.jpg"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows after DeleteAttachmentByURI, got %v", err)
	}
	gOnlyAtt, err := q.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID:                     "g_only_att",
		Name:                   "Attachment Group",
		DefaultSplitMode:       "equal",
		DefaultSplitConfigJson: "{}",
		SimplifyDebts:          1,
		CreatedAt:              now,
	})
	if err != nil {
		t.Fatalf("create g_only_att: %v", err)
	}
	uOnlyAtt, err := q.CreateUser(ctx, sqlc.CreateUserParams{
		ID:        "u_only_att",
		Email:     "onlyatt@example.com",
		Name:      "OnlyAtt",
		CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("create u_only_att: %v", err)
	}
	if _, err := q.CreateAttachment(ctx, sqlc.CreateAttachmentParams{
		ID:          "att_restrict.jpg",
		GroupID:     gOnlyAtt.ID,
		Uri:         "local://att_restrict.jpg",
		ContentType: "image/jpeg",
		SizeBytes:   128,
		UploadedBy:  uOnlyAtt.ID,
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("insert att_restrict: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM groups WHERE id = ?`, gOnlyAtt.ID); err == nil {
		t.Fatal("expected ON DELETE RESTRICT error deleting group referenced by attachments")
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, uOnlyAtt.ID); err == nil {
		t.Fatal("expected ON DELETE RESTRICT error deleting user referenced by attachments")
	}

	// push_subscriptions CHECK, UNIQUE, and FK constraints.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO push_subscriptions (id, user_id, endpoint, p256dh, auth, user_agent, created_at, updated_at)
		VALUES ('ps_empty_ep', ?, '', 'k', 'a', '', ?, ?)
	`, alex.ID, now, now); err == nil {
		t.Fatal("expected CHECK constraint error for empty push endpoint")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO push_subscriptions (id, user_id, endpoint, p256dh, auth, user_agent, created_at, updated_at)
		VALUES ('ps_bad_user', 'u_missing', 'https://push.example.com/1', 'k', 'a', '', ?, ?)
	`, now, now); err == nil {
		t.Fatal("expected FK constraint error for missing user_id on push_subscriptions")
	}
	if _, err := q.UpsertPushSubscription(ctx, sqlc.UpsertPushSubscriptionParams{
		ID:        "ps_1",
		UserID:    alex.ID,
		Endpoint:  "https://push.example.com/alex",
		P256dh:    "k1",
		Auth:      "a1",
		UserAgent: "test",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("insert valid push subscription: %v", err)
	}
	// Cross-user upsert with same endpoint must not overwrite (returns sql.ErrNoRows).
	if _, err := q.UpsertPushSubscription(ctx, sqlc.UpsertPushSubscriptionParams{
		ID:        "ps_hijack",
		UserID:    sam.ID,
		Endpoint:  "https://push.example.com/alex",
		P256dh:    "k2",
		Auth:      "a2",
		UserAgent: "evil",
		CreatedAt: now,
		UpdatedAt: now,
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows on cross-user endpoint collision, got %v", err)
	}

	// group_invites CHECK, UNIQUE, and FK constraints.
	validHash := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO group_invites (id, group_id, token_hash, created_by, expires_at, created_at)
		VALUES ('inv_short', ?, 'too-short', ?, '2027-01-01T00:00:00.000000000Z', ?)
	`, group.ID, alex.ID, now); err == nil {
		t.Fatal("expected CHECK constraint error for short token_hash")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO group_invites (id, group_id, token_hash, created_by, expires_at, accepted_by, accepted_at, created_at)
		VALUES ('inv_half_acc', ?, ?, ?, '2027-01-01T00:00:00.000000000Z', ?, NULL, ?)
	`, group.ID, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", alex.ID, sam.ID, now); err == nil {
		t.Fatal("expected CHECK constraint error when accepted_by set without accepted_at")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO group_invites (id, group_id, token_hash, created_by, expires_at, created_at)
		VALUES ('inv_upper_hash', ?, ?, ?, '2027-01-01T00:00:00.000000000Z', ?)
	`, group.ID, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", alex.ID, now); err == nil {
		t.Fatal("expected CHECK constraint error for uppercase hex token_hash")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO group_invites (id, group_id, token_hash, created_by, expires_at, accepted_by, accepted_at, revoked_at, created_at)
		VALUES ('inv_acc_and_rev', ?, ?, ?, '2027-01-01T00:00:00.000000000Z', ?, ?, ?, ?)
	`, group.ID, "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", alex.ID, sam.ID, now, now, now); err == nil {
		t.Fatal("expected CHECK constraint error when both accepted_at and revoked_at are set")
	}
	if _, err := q.CreateGroupInvite(ctx, sqlc.CreateGroupInviteParams{
		ID:        "inv_ok",
		GroupID:   group.ID,
		TokenHash: validHash,
		CreatedBy: alex.ID,
		ExpiresAt: "2027-01-01T00:00:00.000000000Z",
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("insert valid group invite: %v", err)
	}
	if _, err := q.CreateGroupInvite(ctx, sqlc.CreateGroupInviteParams{
		ID:        "inv_dup",
		GroupID:   group.ID,
		TokenHash: validHash,
		CreatedBy: alex.ID,
		ExpiresAt: "2027-01-01T00:00:00.000000000Z",
		CreatedAt: now,
	}); err == nil {
		t.Fatal("expected UNIQUE constraint error for duplicate token_hash")
	}
	gOnlyInv, err := q.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID:                     "g_only_inv",
		Name:                   "Invite Group",
		DefaultSplitMode:       "equal",
		DefaultSplitConfigJson: "{}",
		SimplifyDebts:          1,
		CreatedAt:              now,
	})
	if err != nil {
		t.Fatalf("create g_only_inv: %v", err)
	}
	if _, err := q.CreateGroupInvite(ctx, sqlc.CreateGroupInviteParams{
		ID:        "inv_restrict",
		GroupID:   gOnlyInv.ID,
		TokenHash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		CreatedBy: alex.ID,
		ExpiresAt: "2027-01-01T00:00:00.000000000Z",
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("insert inv_restrict: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM groups WHERE id = ?`, gOnlyInv.ID); err == nil {
		t.Fatal("expected ON DELETE RESTRICT error deleting group referenced by group_invites")
	}

	// import_drafts CHECK and FK constraints.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO import_drafts (id, owner_user_id, target_group_id, source, parser_mode, created_at, updated_at)
		VALUES ('d_bad_src', ?, ?, 'chase', 'local_csv', ?, ?)
	`, alex.ID, group.ID, now, now); err == nil {
		t.Fatal("expected CHECK constraint error for invalid import_drafts.source")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO import_drafts (id, owner_user_id, target_group_id, source, parser_mode, created_at, updated_at)
		VALUES ('d_bad_mode', ?, ?, 'citi', 'ocr', ?, ?)
	`, alex.ID, group.ID, now, now); err == nil {
		t.Fatal("expected CHECK constraint error for invalid import_drafts.parser_mode")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO import_drafts (id, owner_user_id, target_group_id, source, parser_mode, created_at, updated_at)
		VALUES ('d_bad_owner', 'u_missing', ?, 'citi', 'local_csv', ?, ?)
	`, group.ID, now, now); err == nil {
		t.Fatal("expected FK constraint error for missing owner_user_id on import_drafts")
	}

	gOnlyImp, err := q.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID:                     "g_only_imp",
		Name:                   "Import Group",
		DefaultSplitMode:       "equal",
		DefaultSplitConfigJson: "{}",
		SimplifyDebts:          1,
		CreatedAt:              now,
	})
	if err != nil {
		t.Fatalf("create g_only_imp: %v", err)
	}
	uOnlyImp, err := q.CreateUser(ctx, sqlc.CreateUserParams{
		ID:        "u_only_imp",
		Email:     "onlyimp@example.com",
		Name:      "OnlyImp",
		CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("create u_only_imp: %v", err)
	}
	draft, err := q.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
		ID:            "d_ok",
		OwnerUserID:   uOnlyImp.ID,
		TargetGroupID: gOnlyImp.ID,
		Source:        "citi",
		ParserMode:    "local_csv",
		FilenameHint:  "citi.csv",
		WarningsJson:  "[]",
		CreatedAt:     now,
		UpdatedAt:     now,
	})
	if err != nil {
		t.Fatalf("insert valid import_draft: %v", err)
	}
	// ON DELETE RESTRICT on owner_user_id and target_group_id.
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM groups WHERE id = ?`, gOnlyImp.ID); err == nil {
		t.Fatal("expected ON DELETE RESTRICT deleting group referenced by import_drafts")
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, uOnlyImp.ID); err == nil {
		t.Fatal("expected ON DELETE RESTRICT deleting user referenced by import_drafts")
	}

	// import_draft_rows CHECK constraints.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, description, amount_minor, paid_by_user_id, fingerprint)
		VALUES ('dr_neg_idx', ?, -1, '2026-12-20', 'Coffee', 500, ?, 'fp')
	`, draft.ID, uOnlyImp.ID); err == nil {
		t.Fatal("expected CHECK constraint error for negative row_index")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, description, amount_minor, paid_by_user_id, fingerprint)
		VALUES ('dr_zero_amt', ?, 0, '2026-12-20', 'Coffee', 0, ?, 'fp')
	`, draft.ID, uOnlyImp.ID); err == nil {
		t.Fatal("expected CHECK constraint error for zero amount_minor")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, description, amount_minor, is_refund, paid_by_user_id, fingerprint)
		VALUES ('dr_bad_ref', ?, 0, '2026-12-20', 'Coffee', 500, 2, ?, 'fp')
	`, draft.ID, uOnlyImp.ID); err == nil {
		t.Fatal("expected CHECK constraint error for is_refund=2")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, description, amount_minor, paid_by_user_id, split_mode, fingerprint)
		VALUES ('dr_bad_split', ?, 0, '2026-12-20', 'Coffee', 500, ?, 'itemized', 'fp')
	`, draft.ID, uOnlyImp.ID); err == nil {
		t.Fatal("expected CHECK constraint error for split_mode='itemized'")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, description, amount_minor, paid_by_user_id, selected, fingerprint)
		VALUES ('dr_bad_sel', ?, 0, '2026-12-20', 'Coffee', 500, ?, 2, 'fp')
	`, draft.ID, uOnlyImp.ID); err == nil {
		t.Fatal("expected CHECK constraint error for selected=2")
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, description, amount_minor, paid_by_user_id, fingerprint, duplicate_of_expense_id)
		VALUES ('dr_bad_dup_fk', ?, 0, '2026-12-20', 'Coffee', 500, ?, 'fp', 'e_missing')
	`, draft.ID, uOnlyImp.ID); err == nil {
		t.Fatal("expected FK constraint error for missing duplicate_of_expense_id")
	}

	// Create a valid draft row referencing a disposable expense and refund to verify ON DELETE SET NULL,
	// UNIQUE (draft_id, row_index), mutual-exclusion CHECK, and ON DELETE CASCADE.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, paid_by_user_id, split_mode, created_by, created_at, updated_at)
		VALUES ('e_imp_tmp', ?, 'Temp Exp', '2026-12-20', 500, ?, 'equal', ?, ?, ?)
	`, gOnlyImp.ID, uOnlyImp.ID, uOnlyImp.ID, now, now); err != nil {
		t.Fatalf("insert e_imp_tmp: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO refunds (id, group_id, expense_id, description, refund_date, amount_minor, currency, received_by_user_id, mode, refunded_items_json, splits_json, status, note, created_by, created_at, updated_at)
		VALUES ('r_imp_tmp', ?, 'e_imp_tmp', 'Temp Ref', '2026-12-21', 200, 'USD', ?, 'proportional', '[]', '{}', 'confirmed', '', ?, ?, ?)
	`, gOnlyImp.ID, uOnlyImp.ID, uOnlyImp.ID, now, now); err != nil {
		t.Fatalf("insert r_imp_tmp: %v", err)
	}
	// Mutually exclusive committed_expense_id and committed_refund_id CHECK constraint.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, description, amount_minor, paid_by_user_id, fingerprint, committed_expense_id, committed_refund_id)
		VALUES ('dr_both_commit', ?, 99, '2026-12-20', 'Both', 500, ?, 'fp', 'e_imp_tmp', 'r_imp_tmp')
	`, draft.ID, uOnlyImp.ID); err == nil {
		t.Fatal("expected CHECK constraint error when both committed_expense_id and committed_refund_id are set")
	}

	row, err := q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:                       "dr_ok",
		DraftID:                  draft.ID,
		RowIndex:                 0,
		RowDate:                  "2026-12-20",
		Description:              "Coffee",
		AmountMinor:              500,
		IsRefund:                 0,
		Category:                 "Dining",
		TagsJson:                 `["coffee"]`,
		PaidByUserID:             uOnlyImp.ID,
		SplitMode:                "default",
		SplitConfigJson:          "{}",
		Fingerprint:              "fp_ok",
		DuplicateOfExpenseID:     sql.NullString{String: "e_imp_tmp", Valid: true},
		DuplicateReason:          "similar_expense",
		SuggestedParentExpenseID: sql.NullString{String: "e_imp_tmp", Valid: true},
		Selected:                 0,
		CommittedAt:              sql.NullString{String: now, Valid: true},
		CommittedExpenseID:       sql.NullString{String: "e_imp_tmp", Valid: true},
	})
	if err != nil {
		t.Fatalf("insert valid import_draft_row: %v", err)
	}
	// UNIQUE (draft_id, row_index) constraint.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, description, amount_minor, paid_by_user_id, fingerprint)
		VALUES ('dr_dup_idx', ?, 0, '2026-12-20', 'Dup Idx', 500, ?, 'fp2')
	`, draft.ID, uOnlyImp.ID); err == nil {
		t.Fatal("expected UNIQUE (draft_id, row_index) constraint error")
	}
	rowRef, err := q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:                "dr_ok_ref",
		DraftID:           draft.ID,
		RowIndex:          1,
		RowDate:           "2026-12-21",
		Description:       "Coffee Refund",
		AmountMinor:       200,
		IsRefund:          1,
		Category:          "Dining",
		TagsJson:          `["coffee"]`,
		PaidByUserID:      uOnlyImp.ID,
		SplitMode:         "default",
		SplitConfigJson:   "{}",
		Fingerprint:       "fp_ref",
		Selected:          0,
		CommittedAt:       sql.NullString{String: now, Valid: true},
		CommittedRefundID: sql.NullString{String: "r_imp_tmp", Valid: true},
	})
	if err != nil {
		t.Fatalf("insert valid refund import_draft_row: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM refunds WHERE id = 'r_imp_tmp'`); err != nil {
		t.Fatalf("delete r_imp_tmp: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM expenses WHERE id = 'e_imp_tmp'`); err != nil {
		t.Fatalf("delete e_imp_tmp: %v", err)
	}
	gotRow, err := q.GetImportDraftRow(ctx, sqlc.GetImportDraftRowParams{ID: row.ID, DraftID: draft.ID})
	if err != nil {
		t.Fatalf("reload import_draft_row after expense delete: %v", err)
	}
	if gotRow.DuplicateOfExpenseID.Valid || gotRow.SuggestedParentExpenseID.Valid || gotRow.CommittedExpenseID.Valid {
		t.Fatalf("expected ON DELETE SET NULL on expense FKs, got dup=%v parent=%v committed=%v",
			gotRow.DuplicateOfExpenseID, gotRow.SuggestedParentExpenseID, gotRow.CommittedExpenseID)
	}
	gotRowRef, err := q.GetImportDraftRow(ctx, sqlc.GetImportDraftRowParams{ID: rowRef.ID, DraftID: draft.ID})
	if err != nil {
		t.Fatalf("reload refund import_draft_row after refund delete: %v", err)
	}
	if gotRowRef.CommittedRefundID.Valid {
		t.Fatalf("expected ON DELETE SET NULL on committed_refund_id, got %v", gotRowRef.CommittedRefundID)
	}
	if err := q.DeleteImportDraft(ctx, draft.ID); err != nil {
		t.Fatalf("delete import_draft: %v", err)
	}
	if _, err := q.GetImportDraftRow(ctx, sqlc.GetImportDraftRowParams{ID: row.ID, DraftID: draft.ID}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected ON DELETE CASCADE to delete import_draft_row, got %v", err)
	}
}

func TestUserAndGroupSQLCCRUD(t *testing.T) {
	ctx := context.Background()
	_, q := openTestDB(t)
	now := db.NowRFC3339()

	u1, err := q.CreateUser(ctx, sqlc.CreateUserParams{
		ID:        db.NewID(),
		Email:     "alex@example.com",
		Name:      "Alex",
		CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	linked, err := q.UpdateUserGoogleLink(ctx, sqlc.UpdateUserGoogleLinkParams{
		GoogleSub: sql.NullString{String: "sub-123", Valid: true},
		Name:      "",
		AvatarUrl: "https://example.com/a.png",
		ID:        u1.ID,
	})
	if err != nil {
		t.Fatalf("link google sub: %v", err)
	}
	if linked.Name != "Alex" || linked.AvatarUrl != "https://example.com/a.png" {
		t.Fatalf("unexpected linked user: %+v", linked)
	}

	// Guarded UpdateUserGoogleLink refuses to overwrite an already-linked different google_sub.
	if _, err := q.UpdateUserGoogleLink(ctx, sqlc.UpdateUserGoogleLinkParams{
		GoogleSub: sql.NullString{String: "sub-different", Valid: true},
		Name:      "Attacker",
		AvatarUrl: "",
		ID:        u1.ID,
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows when overwriting different google_sub, got %v", err)
	}

	gotBySub, err := q.GetUserByGoogleSub(ctx, sql.NullString{String: "sub-123", Valid: true})
	if err != nil {
		t.Fatalf("get by google sub: %v", err)
	}
	if gotBySub.ID != u1.ID {
		t.Fatalf("got ID %s, want %s", gotBySub.ID, u1.ID)
	}

	group, err := q.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID:                     db.NewID(),
		Name:                   "Household",
		Icon:                   "🏠",
		DefaultSplitMode:       "equal",
		DefaultSplitConfigJson: "{}",
		SimplifyDebts:          1,
		CreatedAt:              now,
	})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	if err := q.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
		GroupID:  group.ID,
		UserID:   u1.ID,
		Role:     "owner",
		JoinedAt: now,
	}); err != nil {
		t.Fatalf("add member: %v", err)
	}

	groups, err := q.ListGroupsForUser(ctx, u1.ID)
	if err != nil {
		t.Fatalf("list groups: %v", err)
	}
	if len(groups) != 1 || groups[0].ID != group.ID {
		t.Fatalf("unexpected groups: %+v", groups)
	}
}

func TestMigrationPre017ToLatestUpgradeDefaults(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_017.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-017 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "017_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)
	if !slices.Contains(preVersions, "016_expense_recurring_link.sql") {
		_ = preDB.Close()
		t.Fatalf("expected pre-017 migrations to include 016_expense_recurring_link.sql, got %v", preVersions)
	}

	now := db.NowRFC3339()
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_1', 'u1@example.com', 'Member One', '` + now + `')`,
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_2', 'u2@example.com', 'Member Two', '` + now + `')`,
		`INSERT INTO groups (id, name, created_at) VALUES ('g_1', 'Household', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_1', 'g_1', 'Groceries', '2026-12-01', 10050, 'u_1', 'equal', 'u_1', '` + now + `', '` + now + `')`,
		`INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_minor, method, settled_date, created_by, created_at) VALUES ('s_1', 'g_1', 'u_2', 'u_1', 5025, 'venmo', '2026-12-10', 'u_2', '` + now + `')`,
		`INSERT INTO import_drafts (id, owner_user_id, target_group_id, source, parser_mode, created_at, updated_at) VALUES ('d_1', 'u_1', 'g_1', 'generic', 'local_csv', '` + now + `', '` + now + `')`,
		`INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, description, amount_minor, paid_by_user_id, fingerprint) VALUES ('dr_1', 'd_1', 0, '2026-12-05', 'Transit', 400, 'u_1', 'fp_pre_017')`,
	} {
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed pre-017 data (%s): %v", stmt, err)
		}
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-017 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade to latest: %v", err)
	}
	defer func() { _ = upgraded.Close() }()
	assertMigrationApplied(t, ctx, upgraded, "017_multi_currency_fx.sql")

	q := sqlc.New(upgraded)
	g, err := q.GetGroupByID(ctx, "g_1")
	if err != nil || g.Currency != "USD" {
		t.Fatalf("upgraded group = (%+v, %v), want currency USD", g, err)
	}
	exp, err := q.GetExpenseByID(ctx, "e_1")
	if err != nil || exp.Currency != "USD" || exp.OriginalAmountMinor.Valid || exp.OriginalCurrency.Valid || exp.FxRate.Valid || exp.FxRateDate.Valid || exp.FxSource != "" {
		t.Fatalf("unexpected upgraded expense: (%+v, %v)", exp, err)
	}
	settlements, err := q.ListGroupSettlements(ctx, "g_1")
	if err != nil || len(settlements) != 1 || settlements[0].Currency != "USD" || settlements[0].OriginalAmountMinor.Valid || settlements[0].FxSource != "" {
		t.Fatalf("unexpected upgraded settlements: (%+v, %v)", settlements, err)
	}
	row, err := q.GetImportDraftRow(ctx, sqlc.GetImportDraftRowParams{ID: "dr_1", DraftID: "d_1"})
	if err != nil || row.Currency != "USD" || row.OriginalAmountMinor.Valid || row.FxSource != "" {
		t.Fatalf("unexpected upgraded import draft row: (%+v, %v)", row, err)
	}
}

func TestMultiCurrencyFXMigrationAndQueries(t *testing.T) {
	ctx := context.Background()
	sqlDB, q := openTestDB(t)
	assertMigrationApplied(t, ctx, sqlDB, "017_multi_currency_fx.sql")

	now := db.NowRFC3339()
	u1, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: db.NewID(), Email: "u1@example.com", Name: "Member One", CreatedAt: now})
	if err != nil {
		t.Fatalf("create u1: %v", err)
	}
	u2, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: db.NewID(), Email: "u2@example.com", Name: "Member Two", CreatedAt: now})
	if err != nil {
		t.Fatalf("create u2: %v", err)
	}
	g, err := q.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID:                     db.NewID(),
		Name:                   "FX Trip",
		DefaultSplitMode:       "equal",
		DefaultSplitConfigJson: "{}",
		SimplifyDebts:          1,
		CreatedAt:              now,
	})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	if g.Currency != "USD" {
		t.Fatalf("expected default group currency USD, got %q", g.Currency)
	}

	gJPY, err := q.UpdateGroupCurrency(ctx, sqlc.UpdateGroupCurrencyParams{Currency: "JPY", ID: g.ID})
	if err != nil {
		t.Fatalf("update group currency to JPY: %v", err)
	}
	if gJPY.Currency != "JPY" {
		t.Fatalf("expected updated group currency JPY, got %q", gJPY.Currency)
	}
	if _, err := q.UpdateGroupCurrency(ctx, sqlc.UpdateGroupCurrencyParams{Currency: "EUR", ID: g.ID}); err == nil {
		t.Fatal("expected CHECK constraint error for unsupported group currency EUR")
	}

	exp, err := q.CreateExpense(ctx, sqlc.CreateExpenseParams{
		ID:           db.NewID(),
		GroupID:      g.ID,
		Description:  "Rail Pass",
		TagsJson:     "[]",
		MetadataJson: "{}",
		ExpenseDate:  "2026-12-20",
		AmountMinor:  3250,
		Currency:     "USD",
		PaidByUserID: u1.ID,
		SplitMode:    "equal",
		CreatedBy:    u1.ID,
		CreatedAt:    now,
		UpdatedAt:    now,
	})
	if err != nil {
		t.Fatalf("create expense: %v", err)
	}
	if exp.OriginalAmountMinor.Valid || exp.OriginalCurrency.Valid || exp.FxRate.Valid || exp.FxRateDate.Valid || exp.FxSource != "" {
		t.Fatalf("expected empty default FX metadata on expense, got %+v", exp)
	}

	expFX, err := q.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
		Currency:            "USD",
		OriginalAmountMinor: sql.NullInt64{Int64: 5000, Valid: true},
		OriginalCurrency:    sql.NullString{String: "JPY", Valid: true},
		FxRate:              sql.NullString{String: "0.0065", Valid: true},
		FxRateDate:          sql.NullString{String: "2026-12-18", Valid: true},
		FxSource:            "frankfurter_v2",
		UpdatedAt:           now,
		ID:                  exp.ID,
		GroupID:             g.ID,
	})
	if err != nil {
		t.Fatalf("set expense FX: %v", err)
	}
	if expFX.OriginalAmountMinor.Int64 != 5000 || expFX.OriginalCurrency.String != "JPY" || expFX.FxSource != "frankfurter_v2" {
		t.Fatalf("unexpected expense FX: %+v", expFX)
	}
	if _, err := q.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
		Currency:  "USD",
		FxSource:  "manual",
		UpdatedAt: now,
		ID:        exp.ID,
		GroupID:   "g_wrong",
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for SetExpenseFX with wrong group_id, got %v", err)
	}
	if _, err := q.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
		Currency:            "USD",
		OriginalAmountMinor: sql.NullInt64{Int64: 0, Valid: true},
		OriginalCurrency:    sql.NullString{String: "JPY", Valid: true},
		FxSource:            "manual",
		UpdatedAt:           now,
		ID:                  exp.ID,
		GroupID:             g.ID,
	}); err == nil {
		t.Fatal("expected CHECK constraint error for original_amount_minor = 0")
	}
	if _, err := q.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
		Currency:  "USD",
		FxSource:  "invalid_source",
		UpdatedAt: now,
		ID:        exp.ID,
		GroupID:   g.ID,
	}); err == nil {
		t.Fatal("expected CHECK constraint error for invalid fx_source")
	}
	if _, err := q.SoftDeleteExpense(ctx, sqlc.SoftDeleteExpenseParams{DeletedAt: sql.NullString{String: now, Valid: true}, UpdatedAt: now, ID: exp.ID, GroupID: g.ID}); err != nil {
		t.Fatalf("soft delete expense: %v", err)
	}
	if _, err := q.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
		Currency:  "USD",
		FxSource:  "manual",
		UpdatedAt: now,
		ID:        exp.ID,
		GroupID:   g.ID,
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for SetExpenseFX on soft-deleted expense, got %v", err)
	}

	st, err := q.CreateSettlement(ctx, sqlc.CreateSettlementParams{
		ID:          db.NewID(),
		GroupID:     g.ID,
		FromUserID:  u2.ID,
		ToUserID:    u1.ID,
		AmountMinor: 3250,
		Method:      "bank",
		SettledDate: "2026-12-21",
		CreatedBy:   u2.ID,
		CreatedAt:   now,
	})
	if err != nil {
		t.Fatalf("create settlement: %v", err)
	}
	if st.Currency != "USD" || st.FxSource != "" {
		t.Fatalf("unexpected default settlement FX: %+v", st)
	}
	stFX, err := q.SetSettlementFX(ctx, sqlc.SetSettlementFXParams{
		Currency:            "USD",
		OriginalAmountMinor: sql.NullInt64{Int64: 5000, Valid: true},
		OriginalCurrency:    sql.NullString{String: "JPY", Valid: true},
		FxRate:              sql.NullString{String: "0.0065", Valid: true},
		FxRateDate:          sql.NullString{String: "2026-12-21", Valid: true},
		FxSource:            "manual",
		ID:                  st.ID,
		GroupID:             g.ID,
	})
	if err != nil {
		t.Fatalf("set settlement FX: %v", err)
	}
	if stFX.OriginalAmountMinor.Int64 != 5000 || stFX.FxSource != "manual" {
		t.Fatalf("unexpected settlement FX: %+v", stFX)
	}
	if _, err := q.SetSettlementFX(ctx, sqlc.SetSettlementFXParams{
		Currency: "USD",
		FxSource: "manual",
		ID:       st.ID,
		GroupID:  "g_wrong",
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for SetSettlementFX with wrong group_id, got %v", err)
	}

	draft, err := q.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
		ID:            db.NewID(),
		OwnerUserID:   u1.ID,
		TargetGroupID: g.ID,
		Source:        "generic",
		ParserMode:    "local_csv",
		WarningsJson:  "[]",
		CreatedAt:     now,
		UpdatedAt:     now,
	})
	if err != nil {
		t.Fatalf("create import draft: %v", err)
	}
	row, err := q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:              db.NewID(),
		DraftID:         draft.ID,
		RowIndex:        0,
		RowDate:         "2026-12-20",
		Description:     "Cafe",
		AmountMinor:     650,
		Category:        "Dining",
		TagsJson:        "[]",
		MetadataJson:    "{}",
		PaidByUserID:    u1.ID,
		SplitMode:       "default",
		SplitConfigJson: "{}",
		Fingerprint:     "fp_fx_1",
		Selected:        1,
	})
	if err != nil {
		t.Fatalf("create import draft row: %v", err)
	}
	if row.Currency != "USD" || row.FxSource != "" {
		t.Fatalf("unexpected default import row FX: %+v", row)
	}
	rowFX, err := q.SetImportDraftRowFX(ctx, sqlc.SetImportDraftRowFXParams{
		Currency:            "USD",
		OriginalAmountMinor: sql.NullInt64{Int64: 1000, Valid: true},
		OriginalCurrency:    sql.NullString{String: "JPY", Valid: true},
		FxRate:              sql.NullString{String: "0.0065", Valid: true},
		FxRateDate:          sql.NullString{String: "2026-12-18", Valid: true},
		FxSource:            "frankfurter_v2",
		ID:                  row.ID,
		DraftID:             draft.ID,
	})
	if err != nil {
		t.Fatalf("set import draft row FX: %v", err)
	}
	if rowFX.OriginalAmountMinor.Int64 != 1000 || rowFX.OriginalCurrency.String != "JPY" {
		t.Fatalf("unexpected import row FX: %+v", rowFX)
	}
	if _, err := q.SetImportDraftRowFX(ctx, sqlc.SetImportDraftRowFXParams{
		Currency: "USD",
		FxSource: "manual",
		ID:       row.ID,
		DraftID:  "d_wrong",
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for SetImportDraftRowFX with wrong draft_id, got %v", err)
	}
	if _, err := q.MarkImportDraftRowCommitted(ctx, sqlc.MarkImportDraftRowCommittedParams{
		CommittedAt: sql.NullString{String: now, Valid: true},
		ID:          row.ID,
		DraftID:     draft.ID,
	}); err != nil {
		t.Fatalf("mark import row committed: %v", err)
	}
	if _, err := q.SetImportDraftRowFX(ctx, sqlc.SetImportDraftRowFXParams{
		Currency: "USD",
		FxSource: "manual",
		ID:       row.ID,
		DraftID:  draft.ID,
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for SetImportDraftRowFX after commit, got %v", err)
	}

	// fx_rates miss, provider overwrite, manual protection, and CHECK constraints.
	if _, err := q.GetFXRate(ctx, sqlc.GetFXRateParams{
		BaseCurrency:  "JPY",
		QuoteCurrency: "USD",
		RateDate:      "2026-12-20",
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for missing fx rate, got %v", err)
	}
	if err := q.UpsertFXRate(ctx, sqlc.UpsertFXRateParams{
		BaseCurrency:  "JPY",
		QuoteCurrency: "USD",
		RateDate:      "2026-12-20",
		EffectiveDate: "2026-12-18",
		RateText:      "0.0065",
		Source:        "frankfurter_v2",
		FetchedAt:     now,
	}); err != nil {
		t.Fatalf("upsert fx rate: %v", err)
	}
	// Provider row can be overwritten by a newer provider row.
	if err := q.UpsertFXRate(ctx, sqlc.UpsertFXRateParams{
		BaseCurrency:  "JPY",
		QuoteCurrency: "USD",
		RateDate:      "2026-12-20",
		EffectiveDate: "2026-12-18",
		RateText:      "0.0066",
		Source:        "frankfurter_v2",
		FetchedAt:     now,
	}); err != nil {
		t.Fatalf("overwrite provider fx rate: %v", err)
	}
	cached, err := q.GetFXRate(ctx, sqlc.GetFXRateParams{
		BaseCurrency:  "JPY",
		QuoteCurrency: "USD",
		RateDate:      "2026-12-20",
	})
	if err != nil || cached.RateText != "0.0066" || cached.Source != "frankfurter_v2" {
		t.Fatalf("expected overwritten provider rate 0.0066, got (%+v, %v)", cached, err)
	}
	// Manual override takes precedence and cannot be overwritten by subsequent upsert.
	if err := q.UpsertFXRate(ctx, sqlc.UpsertFXRateParams{
		BaseCurrency:  "JPY",
		QuoteCurrency: "USD",
		RateDate:      "2026-12-20",
		EffectiveDate: "2026-12-20",
		RateText:      "0.0070",
		Source:        "manual",
		FetchedAt:     now,
	}); err != nil {
		t.Fatalf("upsert manual fx rate: %v", err)
	}
	if err := q.UpsertFXRate(ctx, sqlc.UpsertFXRateParams{
		BaseCurrency:  "JPY",
		QuoteCurrency: "USD",
		RateDate:      "2026-12-20",
		EffectiveDate: "2026-12-18",
		RateText:      "0.0061",
		Source:        "frankfurter_v2",
		FetchedAt:     now,
	}); err != nil {
		t.Fatalf("provider upsert against manual row should no-op without error: %v", err)
	}
	cached, err = q.GetFXRate(ctx, sqlc.GetFXRateParams{
		BaseCurrency:  "JPY",
		QuoteCurrency: "USD",
		RateDate:      "2026-12-20",
	})
	if err != nil || cached.RateText != "0.0070" || cached.Source != "manual" {
		t.Fatalf("expected manual override 0.0070 to be preserved, got (%+v, %v)", cached, err)
	}

	constraintCases := []struct {
		name string
		arg  sqlc.UpsertFXRateParams
	}{
		{"unsupported base_currency", sqlc.UpsertFXRateParams{BaseCurrency: "EUR", QuoteCurrency: "USD", RateDate: "2026-12-20", EffectiveDate: "2026-12-18", RateText: "1.1", Source: "frankfurter_v2", FetchedAt: now}},
		{"same base and quote currency", sqlc.UpsertFXRateParams{BaseCurrency: "USD", QuoteCurrency: "USD", RateDate: "2026-12-20", EffectiveDate: "2026-12-20", RateText: "1", Source: "frankfurter_v2", FetchedAt: now}},
		{"invalid source", sqlc.UpsertFXRateParams{BaseCurrency: "JPY", QuoteCurrency: "USD", RateDate: "2026-12-21", EffectiveDate: "2026-12-21", RateText: "0.0065", Source: "identity", FetchedAt: now}},
		{"empty rate_text", sqlc.UpsertFXRateParams{BaseCurrency: "JPY", QuoteCurrency: "USD", RateDate: "2026-12-22", EffectiveDate: "2026-12-22", RateText: "", Source: "frankfurter_v2", FetchedAt: now}},
	}
	for _, tc := range constraintCases {
		if err := q.UpsertFXRate(ctx, tc.arg); err == nil {
			t.Errorf("expected CHECK constraint error for %s", tc.name)
		}
	}
}

func TestMigration017To018MaintenanceMode(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_018.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-018 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "018_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)
	if !slices.Contains(preVersions, "017_multi_currency_fx.sql") {
		_ = preDB.Close()
		t.Fatalf("expected pre-018 migrations to include 017_multi_currency_fx.sql, got %v", preVersions)
	}

	now := db.NowRFC3339()
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}
	if _, err := preDB.ExecContext(ctx, `
		INSERT INTO users (id, email, name, created_at) VALUES ('u_admin', 'admin@example.com', 'Admin', ?)
	`, now); err != nil {
		_ = preDB.Close()
		t.Fatalf("insert pre-upgrade user: %v", err)
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-018 db: %v", err)
	}

	// Open with db.Open to apply 018_maintenance_mode.sql.
	sqlDB, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db to 018: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	q := sqlc.New(sqlDB)
	if _, err := q.GetMaintenanceMode(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows before first upsert, got %v", err)
	}

	// Constraints: singleton id = 1, enabled IN (0, 1), expected_duration_minutes > 0.
	checkCases := []struct {
		name  string
		query string
	}{
		{"id = 0", `INSERT INTO app_maintenance (id, enabled, message, updated_at) VALUES (0, 0, '', ?)`},
		{"id = 2", `INSERT INTO app_maintenance (id, enabled, message, updated_at) VALUES (2, 0, '', ?)`},
		{"enabled = -1", `INSERT INTO app_maintenance (id, enabled, message, updated_at) VALUES (1, -1, '', ?)`},
		{"enabled = 2", `INSERT INTO app_maintenance (id, enabled, message, updated_at) VALUES (1, 2, '', ?)`},
		{"expected_duration_minutes = 0", `INSERT INTO app_maintenance (id, enabled, message, expected_duration_minutes, updated_at) VALUES (1, 1, '', 0, ?)`},
		{"expected_duration_minutes = -5", `INSERT INTO app_maintenance (id, enabled, message, expected_duration_minutes, updated_at) VALUES (1, 1, '', -5, ?)`},
	}
	for _, tc := range checkCases {
		if _, err := sqlDB.ExecContext(ctx, tc.query, now); err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
			t.Errorf("%s: expected CHECK constraint failed error, got %v", tc.name, err)
		}
	}

	// Foreign key constraint rejects unknown updated_by_user_id.
	if _, err := q.UpsertMaintenanceMode(ctx, sqlc.UpsertMaintenanceModeParams{
		Enabled:         0,
		Message:         "",
		UpdatedAt:       now,
		UpdatedByUserID: sql.NullString{String: "u_nonexistent", Valid: true},
	}); err == nil || !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
		t.Fatalf("expected FOREIGN KEY constraint failed for unknown updated_by_user_id, got %v", err)
	}

	// NULL duration with enabled = 0 is allowed.
	offRow, err := q.UpsertMaintenanceMode(ctx, sqlc.UpsertMaintenanceModeParams{
		Enabled:                 0,
		Message:                 "",
		StartedAt:               sql.NullString{},
		ExpectedDurationMinutes: sql.NullInt64{},
		UpdatedAt:               now,
		UpdatedByUserID:         sql.NullString{String: "u_admin", Valid: true},
	})
	if err != nil {
		t.Fatalf("upsert disabled maintenance row with NULL duration: %v", err)
	}
	if offRow.Enabled != 0 || offRow.ExpectedDurationMinutes.Valid {
		t.Fatalf("unexpected disabled row: %+v", offRow)
	}

	// Enable via conflict path.
	origStart := "2026-12-25T08:00:00.000000000Z"
	upserted, err := q.UpsertMaintenanceMode(ctx, sqlc.UpsertMaintenanceModeParams{
		Enabled:                 1,
		Message:                 "Schema upgrade",
		StartedAt:               sql.NullString{String: origStart, Valid: true},
		ExpectedDurationMinutes: sql.NullInt64{Int64: 30, Valid: true},
		UpdatedAt:               now,
		UpdatedByUserID:         sql.NullString{String: "u_admin", Valid: true},
	})
	if err != nil {
		t.Fatalf("upsert maintenance mode: %v", err)
	}
	if upserted.ID != 1 || upserted.Enabled != 1 || upserted.Message != "Schema upgrade" || upserted.ExpectedDurationMinutes.Int64 != 30 || upserted.StartedAt.String != origStart {
		t.Fatalf("unexpected upserted row: %+v", upserted)
	}

	// Conflict update while enabled preserves existing started_at even if caller passes a newer one.
	later := "2026-12-25T08:20:00.000000000Z"
	updated, err := q.UpsertMaintenanceMode(ctx, sqlc.UpsertMaintenanceModeParams{
		Enabled:                 1,
		Message:                 "Extended upgrade",
		StartedAt:               sql.NullString{String: later, Valid: true},
		ExpectedDurationMinutes: sql.NullInt64{Int64: 60, Valid: true},
		UpdatedAt:               later,
		UpdatedByUserID:         sql.NullString{String: "u_admin", Valid: true},
	})
	if err != nil {
		t.Fatalf("upsert live update: %v", err)
	}
	if updated.StartedAt.String != origStart || updated.Message != "Extended upgrade" || updated.ExpectedDurationMinutes.Int64 != 60 {
		t.Fatalf("expected started_at preserved (%q) on live upsert, got %+v", origStart, updated)
	}

	// Deleting the referenced user should set updated_by_user_id to NULL rather than failing.
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM users WHERE id = 'u_admin'`); err != nil {
		t.Fatalf("delete referenced user: %v", err)
	}
	afterDel, err := q.GetMaintenanceMode(ctx)
	if err != nil {
		t.Fatalf("get maintenance mode after user delete: %v", err)
	}
	if afterDel.UpdatedByUserID.Valid {
		t.Fatalf("expected updated_by_user_id NULL after user delete, got %+v", afterDel.UpdatedByUserID)
	}
}

func TestMigration019ActivityLogsActionIndex(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "idx_019.db")

	sqlDB, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	var idxSQL string
	err = sqlDB.QueryRowContext(ctx, `
		SELECT sql FROM sqlite_master
		WHERE type = 'index' AND name = 'idx_activity_logs_group_entity_action_created' AND tbl_name = 'activity_logs'
	`).Scan(&idxSQL)
	if err != nil {
		t.Fatalf("expected idx_activity_logs_group_entity_action_created index to exist: %v", err)
	}
	for _, col := range []string{"group_id", "entity_type", "action", "created_at ASC"} {
		if !strings.Contains(idxSQL, col) {
			t.Errorf("expected index SQL %q to contain %q", idxSQL, col)
		}
	}
}

func TestMigration019To020ImportSourceTimestamps(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_020.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-020 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "020_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)
	if !slices.Contains(preVersions, "019_activity_logs_action_idx.sql") {
		_ = preDB.Close()
		t.Fatalf("expected pre-020 migrations to include 019_activity_logs_action_idx.sql, got %v", preVersions)
	}

	now := db.NowRFC3339()
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	// Seed a pre-020 import draft + row before upgrading.
	if _, err := preDB.ExecContext(ctx, `INSERT INTO users (id, email, name, created_at) VALUES ('u_mig20', 'mig20@example.com', 'Mig20', ?)`, now); err != nil {
		_ = preDB.Close()
		t.Fatalf("seed user: %v", err)
	}
	if _, err := preDB.ExecContext(ctx, `INSERT INTO groups (id, name, created_at) VALUES ('g_mig20', 'Mig20 Group', ?)`, now); err != nil {
		_ = preDB.Close()
		t.Fatalf("seed group: %v", err)
	}
	if _, err := preDB.ExecContext(ctx, `INSERT INTO import_drafts (id, owner_user_id, target_group_id, source, parser_mode, filename_hint, warnings_json, created_at, updated_at) VALUES ('d_mig20', 'u_mig20', 'g_mig20', 'generic', 'local_csv', 'old.csv', '[]', ?, ?)`, now, now); err != nil {
		_ = preDB.Close()
		t.Fatalf("seed import_draft: %v", err)
	}
	if _, err := preDB.ExecContext(ctx, `INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, description, amount_minor, paid_by_user_id, fingerprint) VALUES ('r_mig20', 'd_mig20', 0, '2026-12-01', 'Legacy Row', 1500, 'u_mig20', 'fp_mig20')`); err != nil {
		_ = preDB.Close()
		t.Fatalf("seed import_draft_row: %v", err)
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-020 db: %v", err)
	}

	// Upgrade to latest (includes 020_import_source_timestamps.sql).
	sqlDB, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen and migrate db: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	q := sqlc.New(sqlDB)
	legacyRow, err := q.GetImportDraftRow(ctx, sqlc.GetImportDraftRowParams{ID: "r_mig20", DraftID: "d_mig20"})
	if err != nil {
		t.Fatalf("get legacy draft row: %v", err)
	}
	if legacyRow.SourceCreatedAt.Valid || legacyRow.SourceUpdatedAt.Valid {
		t.Fatalf("expected legacy row source timestamps to be NULL, got created=%+v updated=%+v", legacyRow.SourceCreatedAt, legacyRow.SourceUpdatedAt)
	}

	newRow, err := q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:              "r_mig20_new",
		DraftID:         "d_mig20",
		RowIndex:        1,
		RowDate:         "2026-12-23",
		Description:     "Splitwise Row",
		AmountMinor:     2500,
		TagsJson:        "[]",
		MetadataJson:    "{}",
		PaidByUserID:    "u_mig20",
		SplitMode:       "default",
		SplitConfigJson: "{}",
		Fingerprint:     "fp_mig20_new",
		Selected:        1,
		SourceCreatedAt: sql.NullString{String: "2026-12-23T20:00:00.000000000Z", Valid: true},
		SourceUpdatedAt: sql.NullString{String: "2026-12-23T20:05:00.000000000Z", Valid: true},
	})
	if err != nil {
		t.Fatalf("create draft row with source timestamps: %v", err)
	}
	if !newRow.SourceCreatedAt.Valid || newRow.SourceCreatedAt.String != "2026-12-23T20:00:00.000000000Z" {
		t.Fatalf("unexpected source_created_at: %+v", newRow.SourceCreatedAt)
	}
	if !newRow.SourceUpdatedAt.Valid || newRow.SourceUpdatedAt.String != "2026-12-23T20:05:00.000000000Z" {
		t.Fatalf("unexpected source_updated_at: %+v", newRow.SourceUpdatedAt)
	}
}

func TestMigration021To023PersonalSplitModePreservesRowsAndFKs(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_023.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-023 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "022_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)
	if len(preVersions) == 0 || !slices.Contains(preVersions, "021_activity_logs_created_id_idx.sql") {
		_ = preDB.Close()
		t.Fatalf("expected pre-022 migrations including 021, got %v", preVersions)
	}

	now := db.NowRFC3339()
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_a', 'a@example.com', 'Alex', '` + now + `')`,
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_s', 's@example.com', 'Sam', '` + now + `')`,
		`INSERT INTO groups (id, name, created_at) VALUES ('g_1', 'Home', '` + now + `')`,
		`INSERT INTO group_members (group_id, user_id, joined_at) VALUES ('g_1', 'u_a', '` + now + `')`,
		`INSERT INTO group_members (group_id, user_id, joined_at) VALUES ('g_1', 'u_s', '` + now + `')`,
		`INSERT INTO recurring_rules (id, group_id, payee, description, category, amount_minor, paid_by_user_id, split_mode, split_config_json, day_of_month, next_run_date, created_by, created_at, updated_at) VALUES ('rr_1', 'g_1', 'ISP', 'Internet', 'Utilities', 8000, 'u_a', 'equal', '{}', 1, '2027-01-01', 'u_a', '` + now + `', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, payee, description, category, expense_date, amount_minor, paid_by_user_id, split_mode, recurring_rule_id, created_by, created_at, updated_at) VALUES ('e_1', 'g_1', 'Market', 'Dinner', 'Dining', '2026-12-20', 5000, 'u_a', 'itemized', 'rr_1', 'u_a', '` + now + `', '` + now + `')`,
		`INSERT INTO expense_splits (id, expense_id, user_id, owed_minor, share_value) VALUES ('sp_1', 'e_1', 'u_a', 2500, 1)`,
		`INSERT INTO expense_splits (id, expense_id, user_id, owed_minor, share_value) VALUES ('sp_2', 'e_1', 'u_s', 2500, 1)`,
		`INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json) VALUES ('it_1', 'e_1', 'Soup', 5000, 1, '["u_a","u_s"]')`,
		`INSERT INTO refunds (id, group_id, expense_id, description, refund_date, amount_minor, received_by_user_id, mode, splits_json, created_by, created_at, updated_at) VALUES ('rf_1', 'g_1', 'e_1', 'Partial refund', '2026-12-21', 1000, 'u_a', 'proportional', '{"u_a":500,"u_s":500}', 'u_a', '` + now + `', '` + now + `')`,
		`INSERT INTO import_drafts (id, owner_user_id, target_group_id, source, parser_mode, created_at, updated_at) VALUES ('d_1', 'u_a', 'g_1', 'generic', 'local_csv', '` + now + `', '` + now + `')`,
		`INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, payee, description, amount_minor, paid_by_user_id, split_mode, fingerprint) VALUES ('dr_1', 'd_1', 0, '2026-12-22', 'Cafe', 'Coffee', 600, 'u_a', 'default', 'fp_23')`,
	} {
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed pre-023 stmt %q: %v", stmt, err)
		}
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-023 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db to 023 via db.Open: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	assertMigrationApplied(t, ctx, upgraded, "023_personal_split_mode.sql")

	// Confirm table rebuild did NOT cascade-delete child rows.
	for _, tc := range []struct {
		table string
		want  int
	}{
		{"recurring_rules", 1},
		{"expenses", 1},
		{"expense_splits", 2},
		{"expense_items", 1},
		{"refunds", 1},
		{"import_draft_rows", 1},
	} {
		var got int
		if err := upgraded.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+tc.table).Scan(&got); err != nil {
			t.Fatalf("count %s: %v", tc.table, err)
		}
		if got != tc.want {
			t.Fatalf("%s count = %d, want %d", tc.table, got, tc.want)
		}
	}

	// 'personal' is accepted on expenses, recurring_rules, and import_draft_rows.
	for _, stmt := range []string{
		`UPDATE recurring_rules SET split_mode = 'personal' WHERE id = 'rr_1'`,
		`UPDATE expenses SET split_mode = 'personal' WHERE id = 'e_1'`,
		`UPDATE import_draft_rows SET split_mode = 'personal' WHERE id = 'dr_1'`,
	} {
		if _, err := upgraded.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("expected personal split_mode allowed for %q: %v", stmt, err)
		}
	}

	// groups.default_split_mode intentionally rejects 'personal'.
	if _, err := upgraded.ExecContext(ctx, `UPDATE groups SET default_split_mode = 'personal' WHERE id = 'g_1'`); err == nil {
		t.Fatal("expected CHECK failure for groups.default_split_mode = 'personal'")
	}

	fkRows, err := upgraded.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	if fkRows.Next() {
		_ = fkRows.Close()
		t.Fatal("expected 0 foreign_key_check violations after migration 023")
	}
	_ = fkRows.Close()
}

func TestMigration025ActivityLogsAgentSourceUpgrade(t *testing.T) {
	ctx := context.Background()

	// Fresh DB path picks up migration 025 cleanly.
	freshConn, freshQueries := openTestDB(t)
	assertMigrationApplied(t, ctx, freshConn, "025_activity_logs_agent_source.sql")
	now := db.NowRFC3339()
	if _, err := freshQueries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_fresh25", Email: "fresh25@example.com", Name: "Fresh", CreatedAt: now,
	}); err != nil {
		t.Fatalf("create fresh user: %v", err)
	}
	if _, err := freshQueries.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID:                     "g_fresh25",
		Name:                   "Fresh Group",
		DefaultSplitMode:       "equal",
		DefaultSplitConfigJson: "{}",
		CreatedAt:              now,
	}); err != nil {
		t.Fatalf("create fresh group: %v", err)
	}
	if _, err := freshQueries.CreateActivityLog(ctx, sqlc.CreateActivityLogParams{
		ID:              "act_fresh_mcp",
		GroupID:         "g_fresh25",
		EntityType:      "expense",
		EntityID:        "exp_1",
		Action:          "created",
		ActorUserID:     "u_fresh25",
		Summary:         "Fresh added Coffee",
		CreatedAt:       now,
		Source:          sql.NullString{String: "mcp", Valid: true},
		OauthClientName: sql.NullString{String: "Gemini", Valid: true},
	}); err != nil {
		t.Fatalf("insert mcp activity log on fresh db: %v", err)
	}

	// Pre-025 upgrade path preserves legacy rows with NULL source and oauth_client_name.
	dbPath := filepath.Join(t.TempDir(), "upgrade_025.db")
	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-025 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "025_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)
	if !slices.Contains(preVersions, "024_pending_push_notifications.sql") {
		_ = preDB.Close()
		t.Fatalf("expected pre-025 migrations including 024, got %v", preVersions)
	}

	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_leg', 'leg@example.com', 'Legacy', '` + now + `')`,
		`INSERT INTO groups (id, name, created_at) VALUES ('g_leg', 'Home', '` + now + `')`,
		`INSERT INTO activity_logs (id, group_id, entity_type, entity_id, action, actor_user_id, summary, created_at) VALUES ('act_legacy', 'g_leg', 'expense', 'exp_leg', 'created', 'u_leg', 'Legacy added Tea', '` + now + `')`,
	} {
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed pre-025 stmt %q: %v", stmt, err)
		}
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-025 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db to 025 via db.Open: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	assertMigrationApplied(t, ctx, upgraded, "025_activity_logs_agent_source.sql")
	upQ := sqlc.New(upgraded)
	logs, err := upQ.ListGroupActivityLogsByCreatedDescIDDesc(ctx, "g_leg")
	if err != nil {
		t.Fatalf("list upgraded activity logs: %v", err)
	}
	if len(logs) != 1 {
		t.Fatalf("expected 1 legacy row, got %d", len(logs))
	}
	if logs[0].ID != "act_legacy" || logs[0].Source.Valid || logs[0].OauthClientName.Valid {
		t.Fatalf("legacy row should keep NULL source/oauth_client_name, got %+v", logs[0])
	}

	// CHECK constraint accepts web, mcp, NULL and rejects invalid source values.
	for _, validSource := range []sql.NullString{
		{String: "web", Valid: true},
		{String: "mcp", Valid: true},
		{Valid: false},
	} {
		id := "act_ok_" + validSource.String
		if !validSource.Valid {
			id = "act_ok_null"
		}
		if _, err := upQ.CreateActivityLog(ctx, sqlc.CreateActivityLogParams{
			ID:          id,
			GroupID:     "g_leg",
			EntityType:  "expense",
			EntityID:    "exp_ok",
			Action:      "edited",
			ActorUserID: "u_leg",
			Summary:     "Ok row",
			CreatedAt:   now,
			Source:      validSource,
		}); err != nil {
			t.Fatalf("expected source %+v to succeed: %v", validSource, err)
		}
	}
	if _, err := upQ.CreateActivityLog(ctx, sqlc.CreateActivityLogParams{
		ID:          "act_bad",
		GroupID:     "g_leg",
		EntityType:  "expense",
		EntityID:    "exp_bad",
		Action:      "edited",
		ActorUserID: "u_leg",
		Summary:     "Bad source",
		CreatedAt:   now,
		Source:      sql.NullString{String: "api", Valid: true},
	}); err == nil {
		t.Fatal("expected CHECK constraint failure for invalid source 'api'")
	}

	fkRows, err := upgraded.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	if fkRows.Next() {
		_ = fkRows.Close()
		t.Fatal("expected 0 foreign_key_check violations after migration 025")
	}
	_ = fkRows.Close()
}

func TestMigration026CategoryIconsUpgrade(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_026.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-026 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "026_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)

	now := db.NowRFC3339()
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_alex', 'alex@example.com', 'Alex', '` + now + `')`,
		`INSERT INTO groups (id, name, categories_json, created_at) VALUES ('g_1', 'Household', '["Groceries","Dining","Pets","Other"]', '` + now + `')`,
		// Exact starter defaults -> cleared to ''
		`INSERT INTO expenses (id, group_id, description, icon, category, tags_json, expense_date, amount_minor, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_groc_def', 'g_1', 'Trader Joes', '🛒', 'Groceries', '[]', '2026-12-01', 5000, 'u_alex', 'equal', 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, description, icon, category, tags_json, expense_date, amount_minor, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_din_case', 'g_1', 'Bistro', ' 🍽️ ', ' dining ', '[]', '2026-12-02', 4000, 'u_alex', 'equal', 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, description, icon, category, tags_json, expense_date, amount_minor, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_other_def', 'g_1', 'Misc', '🧾', 'Other', '[]', '2026-12-03', 1000, 'u_alex', 'equal', 'u_alex', '` + now + `', '` + now + `')`,
		// Custom overrides -> MUST be preserved
		`INSERT INTO expenses (id, group_id, description, icon, category, tags_json, expense_date, amount_minor, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_din_pizza', 'g_1', 'Pizza Night', '🍕', 'Dining', '[]', '2026-12-04', 2500, 'u_alex', 'equal', 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, description, icon, category, tags_json, expense_date, amount_minor, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_din_coffee', 'g_1', 'Blue Bottle', '☕', 'Dining', '[]', '2026-12-05', 700, 'u_alex', 'equal', 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, description, icon, category, tags_json, expense_date, amount_minor, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_din_novs16', 'g_1', 'Cafe', '🍽', 'Dining', '[]', '2026-12-07', 1200, 'u_alex', 'equal', 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, description, icon, category, tags_json, expense_date, amount_minor, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_pets_receipt', 'g_1', 'Vet Bill', '🧾', 'Pets', '[]', '2026-12-06', 9000, 'u_alex', 'equal', 'u_alex', '` + now + `', '` + now + `')`,
		// Recurring rules: exact default cleared, custom preserved
		`INSERT INTO recurring_rules (id, group_id, description, icon, category, tags_json, amount_minor, paid_by_user_id, split_mode, day_of_month, next_run_date, active, created_by, created_at, updated_at) VALUES ('rr_util_def', 'g_1', 'PG&E', '⚡', 'Utilities', '[]', 12000, 'u_alex', 'default', 1, '2026-12-01', 1, 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO recurring_rules (id, group_id, description, icon, category, tags_json, amount_minor, paid_by_user_id, split_mode, day_of_month, next_run_date, active, created_by, created_at, updated_at) VALUES ('rr_util_custom', 'g_1', 'Fiber', '🌐', 'Utilities', '[]', 6000, 'u_alex', 'default', 1, '2026-12-01', 1, 'u_alex', '` + now + `', '` + now + `')`,
	} {
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed pre-026 stmt %q: %v", stmt, err)
		}
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-026 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db to 026 via db.Open: %v", err)
	}
	assertMigrationApplied(t, ctx, upgraded, "026_category_icons.sql")

	var rawIcons string
	if err := upgraded.QueryRowContext(ctx, `SELECT category_icons_json FROM groups WHERE id = 'g_1'`).Scan(&rawIcons); err != nil {
		_ = upgraded.Close()
		t.Fatalf("query category_icons_json: %v", err)
	}
	var icons map[string]string
	if err := json.Unmarshal([]byte(rawIcons), &icons); err != nil {
		_ = upgraded.Close()
		t.Fatalf("unmarshal category_icons_json %q: %v", rawIcons, err)
	}
	wantIcons := map[string]string{
		"Groceries": "🛒",
		"Dining":    "🍽️",
		"Pets":      "🧾",
		"Other":     "🧾",
	}
	if len(icons) != len(wantIcons) {
		_ = upgraded.Close()
		t.Fatalf("backfilled icons = %+v, want %+v", icons, wantIcons)
	}
	for k, want := range wantIcons {
		if icons[k] != want {
			_ = upgraded.Close()
			t.Fatalf("backfilled icons[%q] = %q, want %q", k, icons[k], want)
		}
	}

	wantExpIcons := map[string]string{
		"e_groc_def":     "",
		"e_din_case":     "",
		"e_other_def":    "",
		"e_din_pizza":    "🍕",
		"e_din_coffee":   "☕",
		"e_din_novs16":   "🍽",
		"e_pets_receipt": "🧾",
	}
	for id, want := range wantExpIcons {
		var got string
		if err := upgraded.QueryRowContext(ctx, `SELECT icon FROM expenses WHERE id = ?`, id).Scan(&got); err != nil {
			_ = upgraded.Close()
			t.Fatalf("query expense %s icon: %v", id, err)
		}
		if got != want {
			_ = upgraded.Close()
			t.Fatalf("expense %s icon = %q, want %q", id, got, want)
		}
	}

	wantRRIcons := map[string]string{
		"rr_util_def":    "",
		"rr_util_custom": "🌐",
	}
	for id, want := range wantRRIcons {
		var got string
		if err := upgraded.QueryRowContext(ctx, `SELECT icon FROM recurring_rules WHERE id = ?`, id).Scan(&got); err != nil {
			_ = upgraded.Close()
			t.Fatalf("query recurring_rule %s icon: %v", id, err)
		}
		if got != want {
			_ = upgraded.Close()
			t.Fatalf("recurring_rule %s icon = %q, want %q", id, got, want)
		}
	}

	if err := upgraded.Close(); err != nil {
		t.Fatalf("close upgraded db: %v", err)
	}

	// Re-open / re-migrate idempotency.
	reopened, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen upgraded db: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	var gotPizza, gotRRDef, gotIconsReopen string
	if err := reopened.QueryRowContext(ctx, `SELECT icon FROM expenses WHERE id = 'e_din_pizza'`).Scan(&gotPizza); err != nil {
		t.Fatalf("re-query pizza icon: %v", err)
	}
	if gotPizza != "🍕" {
		t.Fatalf("reopened pizza icon = %q, want 🍕", gotPizza)
	}
	if err := reopened.QueryRowContext(ctx, `SELECT icon FROM recurring_rules WHERE id = 'rr_util_def'`).Scan(&gotRRDef); err != nil {
		t.Fatalf("re-query rr_util_def icon: %v", err)
	}
	if gotRRDef != "" {
		t.Fatalf("reopened rr_util_def icon = %q, want empty", gotRRDef)
	}
	if err := reopened.QueryRowContext(ctx, `SELECT category_icons_json FROM groups WHERE id = 'g_1'`).Scan(&gotIconsReopen); err != nil {
		t.Fatalf("re-query category_icons_json: %v", err)
	}
	if gotIconsReopen != rawIcons {
		t.Fatalf("reopened category_icons_json = %q, want %q", gotIconsReopen, rawIcons)
	}
}

func TestMigration027ExpenseItemCategories(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "m027.db")

	conn, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	assertMigrationApplied(t, ctx, conn, "027_expense_item_categories.sql")

	// Seed a minimal user/group/expense and two expense_items (one defaulting to '', one overridden).
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO users (id, email, name, created_at) VALUES ('u1', 'u1@example.com', 'Alex', '2026-12-01T00:00:00Z');
		INSERT INTO groups (id, name, created_at) VALUES ('g1', 'Home', '2026-12-01T00:00:00Z');
		INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, paid_by_user_id, split_mode, category, created_by, created_at, updated_at)
		VALUES ('e1', 'g1', 'Costco', '2026-12-01', 10500, 'u1', 'itemized', 'Groceries', 'u1', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z');
		INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json)
		VALUES ('i_def', 'e1', 'Apples', 8000, 1, '["u1"]');
		INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, category)
		VALUES ('i_ovr', 'e1', 'Game Pass', 2500, 1, '["u1"]', 'Gaming');
	`); err != nil {
		_ = conn.Close()
		t.Fatalf("seed m027 rows: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	reopened, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer func() { _ = reopened.Close() }()

	var defCat, ovrCat string
	if err := reopened.QueryRowContext(ctx, `SELECT category FROM expense_items WHERE id = 'i_def'`).Scan(&defCat); err != nil {
		t.Fatalf("query default item category: %v", err)
	}
	if err := reopened.QueryRowContext(ctx, `SELECT category FROM expense_items WHERE id = 'i_ovr'`).Scan(&ovrCat); err != nil {
		t.Fatalf("query override item category: %v", err)
	}
	if defCat != "" {
		t.Fatalf("default item category = %q, want empty string", defCat)
	}
	if ovrCat != "Gaming" {
		t.Fatalf("override item category = %q, want %q", ovrCat, "Gaming")
	}
}

func TestMigration027ExpenseItemCategoriesUpgrade(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_027.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-027 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "027_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)

	now := db.NowRFC3339()
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_alex', 'alex@example.com', 'Alex', '` + now + `')`,
		`INSERT INTO groups (id, name, created_at) VALUES ('g_1', 'Household', '` + now + `')`,
		`INSERT INTO group_members (group_id, user_id, joined_at) VALUES ('g_1', 'u_alex', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, currency, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_1', 'g_1', 'Costco', '2026-12-20', 8000, 'USD', 'u_alex', 'itemized', 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json) VALUES ('i_legacy', 'e_1', 'Kirkland Milk', 8000, 1, '["u_alex"]')`,
	} {
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed pre-027 db (%s): %v", stmt, err)
		}
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-027 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db through 027: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	var name, cat string
	var amt int64
	if err := upgraded.QueryRowContext(ctx, `SELECT name, amount_minor, category FROM expense_items WHERE id = 'i_legacy'`).Scan(&name, &amt, &cat); err != nil {
		t.Fatalf("query upgraded legacy item: %v", err)
	}
	if name != "Kirkland Milk" || amt != 8000 || cat != "" {
		t.Fatalf("upgraded legacy item = (%q, %d, %q), want (Kirkland Milk, 8000, empty)", name, amt, cat)
	}
}

func TestMigration029ExpenseItemAllocationMode(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "m029.db")

	conn, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	assertMigrationApplied(t, ctx, conn, "029_expense_item_allocation_mode.sql")

	// Default allocation_mode is 'assigned' and explicit 'proportional' succeeds.
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO users (id, email, name, created_at) VALUES ('u1', 'u1@example.com', 'Alex', '2026-12-01T00:00:00Z');
		INSERT INTO groups (id, name, created_at) VALUES ('g1', 'Home', '2026-12-01T00:00:00Z');
		INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, paid_by_user_id, split_mode, category, created_by, created_at, updated_at)
		VALUES ('e1', 'g1', 'Order', '2026-12-01', 11000, 'u1', 'itemized', 'Shopping', 'u1', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z');
		INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json)
		VALUES ('i_def', 'e1', 'Lamp', 10000, 1, '["u1"]');
		INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, allocation_mode)
		VALUES ('i_prop', 'e1', 'Shipping', 1000, 1, '[]', 'proportional');
	`); err != nil {
		_ = conn.Close()
		t.Fatalf("seed m029 rows: %v", err)
	}

	// CHECK constraint rejects invalid allocation_mode values.
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, allocation_mode)
		VALUES ('i_bad', 'e1', 'Bad', 100, 1, '[]', 'even');
	`); err == nil {
		_ = conn.Close()
		t.Fatal("expected CHECK constraint to reject invalid allocation_mode 'even'")
	}

	if err := conn.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	reopened, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer func() { _ = reopened.Close() }()

	var defMode, propMode string
	if err := reopened.QueryRowContext(ctx, `SELECT allocation_mode FROM expense_items WHERE id = 'i_def'`).Scan(&defMode); err != nil {
		t.Fatalf("query default allocation_mode: %v", err)
	}
	if err := reopened.QueryRowContext(ctx, `SELECT allocation_mode FROM expense_items WHERE id = 'i_prop'`).Scan(&propMode); err != nil {
		t.Fatalf("query proportional allocation_mode: %v", err)
	}
	if defMode != "assigned" || propMode != "proportional" {
		t.Fatalf("got allocation_modes (%q, %q), want (assigned, proportional)", defMode, propMode)
	}

	// sqlc InsertExpenseItem + ListExpenseItems round-trip allocation_mode.
	q := sqlc.New(reopened)
	if err := q.InsertExpenseItem(ctx, sqlc.InsertExpenseItemParams{
		ID:                  "i_sqlc",
		ExpenseID:           "e1",
		Name:                "CRV",
		AmountMinor:         50,
		Quantity:            1,
		AssignedUserIdsJson: "[]",
		Category:            "",
		AllocationMode:      "proportional",
	}); err != nil {
		t.Fatalf("sqlc InsertExpenseItem: %v", err)
	}
	items, err := q.ListExpenseItems(ctx, "e1")
	if err != nil {
		t.Fatalf("sqlc ListExpenseItems: %v", err)
	}
	if len(items) != 3 || items[2].AllocationMode != "proportional" {
		t.Fatalf("sqlc ListExpenseItems = %+v, want 3 items with last proportional", items)
	}
}

func TestMigration029ExpenseItemAllocationModeUpgrade(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_029.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-029 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "029_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)

	now := db.NowRFC3339()
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_alex', 'alex@example.com', 'Alex', '` + now + `')`,
		`INSERT INTO groups (id, name, created_at) VALUES ('g_1', 'Household', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, currency, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_1', 'g_1', 'Costco', '2026-12-20', 8000, 'USD', 'u_alex', 'itemized', 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json) VALUES ('i_legacy', 'e_1', 'Kirkland Milk', 8000, 1, '["u_alex"]')`,
	} {
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed pre-029 db (%s): %v", stmt, err)
		}
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-029 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db through 029: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	var mode string
	if err := upgraded.QueryRowContext(ctx, `SELECT allocation_mode FROM expense_items WHERE id = 'i_legacy'`).Scan(&mode); err != nil {
		t.Fatalf("query upgraded legacy item: %v", err)
	}
	if mode != "assigned" {
		t.Fatalf("upgraded legacy item allocation_mode = %q, want assigned", mode)
	}
}

func TestMigration030ProportionalNegativeItems(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "m030.db")

	conn, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = conn.Close() }()
	assertMigrationApplied(t, ctx, conn, "030_proportional_negative_items.sql")

	// Negative proportional item succeeds alongside positive assigned item.
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO users (id, email, name, created_at) VALUES ('u1', 'u1@example.com', 'Alex', '2026-12-01T00:00:00Z');
		INSERT INTO groups (id, name, created_at) VALUES ('g1', 'Home', '2026-12-01T00:00:00Z');
		INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, paid_by_user_id, split_mode, category, created_by, created_at, updated_at)
		VALUES ('e1', 'g1', 'Order', '2026-12-01', 9000, 'u1', 'itemized', 'Shopping', 'u1', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z');
		INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json)
		VALUES ('i_pos', 'e1', 'Lamp', 10000, 1, '["u1"]');
		INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, allocation_mode)
		VALUES ('i_neg_prop', 'e1', 'Coupon', -1000, 1, '[]', 'proportional');
	`); err != nil {
		t.Fatalf("expected negative proportional item insert to succeed: %v", err)
	}

	// Negative assigned item fails CHECK constraint.
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, allocation_mode)
		VALUES ('i_neg_assigned', 'e1', 'Bad Discount', -500, 1, '["u1"]', 'assigned');
	`); err == nil {
		t.Fatal("expected CHECK constraint to reject negative assigned item")
	}

	// Default allocation_mode is 'assigned', so negative item without explicit mode fails CHECK.
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json)
		VALUES ('i_neg_default', 'e1', 'Bad Default', -500, 1, '["u1"]');
	`); err == nil {
		t.Fatal("expected CHECK constraint to reject negative default-mode item")
	}

	// Invalid allocation_mode is still rejected.
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, allocation_mode)
		VALUES ('i_bad_mode', 'e1', 'Bad Mode', 100, 1, '[]', 'even');
	`); err == nil {
		t.Fatal("expected CHECK constraint to reject invalid allocation_mode 'even'")
	}

	// Index idx_expense_items_expense_id is preserved.
	var idxName string
	if err := conn.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'index' AND tbl_name = 'expense_items' AND name = 'idx_expense_items_expense_id'`).Scan(&idxName); err != nil {
		t.Fatalf("expected idx_expense_items_expense_id index to exist: %v", err)
	}

	// FK cascade on expense delete is preserved.
	fkRows, err := conn.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	if fkRows.Next() {
		_ = fkRows.Close()
		t.Fatal("expected 0 foreign_key_check violations after migration 030")
	}
	_ = fkRows.Close()

	if _, err := conn.ExecContext(ctx, `
		INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, paid_by_user_id, split_mode, category, created_by, created_at, updated_at)
		VALUES ('e_cascade', 'g1', 'Temp', '2026-12-01', 900, 'u1', 'itemized', 'Shopping', 'u1', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z');
		INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json)
		VALUES ('i_cascade_pos', 'e_cascade', 'Item', 1000, 1, '["u1"]');
		INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, allocation_mode)
		VALUES ('i_cascade_neg', 'e_cascade', 'Coupon', -100, 1, '[]', 'proportional');
		DELETE FROM expenses WHERE id = 'e_cascade';
	`); err != nil {
		t.Fatalf("cascade delete check failed: %v", err)
	}
	var cascadeRem int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM expense_items WHERE expense_id = 'e_cascade'`).Scan(&cascadeRem); err != nil {
		t.Fatalf("count cascaded items: %v", err)
	}
	if cascadeRem != 0 {
		t.Fatalf("expected 0 remaining items after expense delete, got %d", cascadeRem)
	}

	var negAmt int64
	if err := conn.QueryRowContext(ctx, `SELECT amount_minor FROM expense_items WHERE id = 'i_neg_prop'`).Scan(&negAmt); err != nil {
		t.Fatalf("query negative proportional item: %v", err)
	}
	if negAmt != -1000 {
		t.Fatalf("got amount_minor=%d, want -1000", negAmt)
	}
}

func TestMigration030ProportionalNegativeItemsUpgrade(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_030.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-030 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "030_" {
			preVersions = append(preVersions, e.Name())
		}
	}
	slices.Sort(preVersions)

	now := db.NowRFC3339()
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_alex', 'alex@example.com', 'Alex', '` + now + `')`,
		`INSERT INTO groups (id, name, created_at) VALUES ('g_1', 'Household', '` + now + `')`,
		`INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, currency, paid_by_user_id, split_mode, created_by, created_at, updated_at) VALUES ('e_1', 'g_1', 'Costco', '2026-12-20', 8500, 'USD', 'u_alex', 'itemized', 'u_alex', '` + now + `', '` + now + `')`,
		`INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, category, allocation_mode) VALUES ('i_assigned', 'e_1', 'Kirkland Milk', 8000, 2, '["u_alex"]', 'Groceries', 'assigned')`,
		`INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, category, allocation_mode) VALUES ('i_prop', 'e_1', 'Delivery', 500, 1, '[]', 'Household', 'proportional')`,
	} {
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed pre-030 db (%s): %v", stmt, err)
		}
	}
	// Confirm pre-030 schema rejected negative proportional items.
	if _, err := preDB.ExecContext(ctx, `
		INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, category, allocation_mode)
		VALUES ('i_neg', 'e_1', 'Coupon', -500, 1, '[]', '', 'proportional')
	`); err == nil {
		_ = preDB.Close()
		t.Fatal("expected pre-030 schema to reject negative proportional item")
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-030 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db through 030: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	// Existing rows preserved verbatim across rebuild.
	rows, err := upgraded.QueryContext(ctx, `SELECT id, name, amount_minor, quantity, assigned_user_ids_json, category, allocation_mode FROM expense_items ORDER BY id`)
	if err != nil {
		t.Fatalf("query preserved items: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var id, name, assigned, cat, mode string
		var amt, qty int64
		if err := rows.Scan(&id, &name, &amt, &qty, &assigned, &cat, &mode); err != nil {
			t.Fatalf("scan item: %v", err)
		}
		got = append(got, id+"|"+name+"|"+assigned+"|"+cat+"|"+mode)
		if (id == "i_assigned" && (amt != 8000 || qty != 2)) || (id == "i_prop" && (amt != 500 || qty != 1)) {
			t.Fatalf("unexpected numeric fields for %s: amt=%d qty=%d", id, amt, qty)
		}
	}
	want := []string{
		`i_assigned|Kirkland Milk|["u_alex"]|Groceries|assigned`,
		`i_prop|Delivery|[]|Household|proportional`,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("preserved items = %v, want %v", got, want)
	}

	// Negative proportional insert succeeds post-upgrade; negative assigned fails.
	if _, err := upgraded.ExecContext(ctx, `
		INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, category, allocation_mode)
		VALUES ('i_neg', 'e_1', 'Coupon', -500, 1, '[]', '', 'proportional')
	`); err != nil {
		t.Fatalf("expected post-030 negative proportional insert to succeed: %v", err)
	}
	if _, err := upgraded.ExecContext(ctx, `
		INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, category, allocation_mode)
		VALUES ('i_neg_bad', 'e_1', 'Bad', -100, 1, '["u_alex"]', '', 'assigned')
	`); err == nil {
		t.Fatal("expected post-030 negative assigned insert to fail CHECK")
	}

	// Index and FK integrity preserved.
	var idxName string
	if err := upgraded.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'index' AND tbl_name = 'expense_items' AND name = 'idx_expense_items_expense_id'`).Scan(&idxName); err != nil {
		t.Fatalf("expected idx_expense_items_expense_id index to exist post-upgrade: %v", err)
	}
	fkRows, err := upgraded.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	if fkRows.Next() {
		_ = fkRows.Close()
		t.Fatal("expected 0 foreign_key_check violations after upgrading to 030")
	}
	_ = fkRows.Close()
}

func TestMigration034DropsReceiptIntakeTables(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade034.db")
	preDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open pre-034 db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		_ = preDB.Close()
		t.Fatalf("create schema_migrations: %v", err)
	}

	entries, err := os.ReadDir("migrations")
	if err != nil {
		_ = preDB.Close()
		t.Fatalf("read migrations dir: %v", err)
	}
	var preVersions []string
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() && strings.HasSuffix(name, ".sql") && name < "034_" {
			preVersions = append(preVersions, name)
		}
	}
	slices.Sort(preVersions)
	if len(preVersions) == 0 || !slices.Contains(preVersions, "032_receipt_intake.sql") {
		_ = preDB.Close()
		t.Fatalf("expected pre-034 migrations to include 032_receipt_intake.sql, got %v", preVersions)
	}
	now := "2026-12-28T00:00:00Z"
	for _, v := range preVersions {
		sqlBytes, err := os.ReadFile(filepath.Join("migrations", v))
		if err != nil {
			_ = preDB.Close()
			t.Fatalf("read migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	// Seed rows into all three intake tables to verify FK-ordered drops succeed cleanly.
	for _, stmt := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES ('u_alex', 'alex@example.com', 'Alex', '` + now + `')`,
		`INSERT INTO receipt_intake_tokens (id, user_id, token_hash, token_prefix, created_at) VALUES ('tok_1', 'u_alex', 'hash_1', 'sl_intake_ab', '` + now + `')`,
		`INSERT INTO staged_receipt_intakes (id, user_id, expires_at, created_at) VALUES ('in_1', 'u_alex', '2026-12-29T00:00:00Z', '` + now + `')`,
		`INSERT INTO staged_receipt_intake_files (id, intake_id, sort_order, filename, content_type, size_bytes, storage_uri) VALUES ('f_1', 'in_1', 0, 'r.jpg', 'image/jpeg', 123, 'local://r.jpg')`,
	} {
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed pre-034 db (%s): %v", stmt, err)
		}
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-034 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db through 034: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	assertMigrationApplied(t, ctx, upgraded, "034_drop_receipt_intake.sql")

	for _, tbl := range []string{"receipt_intake_tokens", "staged_receipt_intakes", "staged_receipt_intake_files"} {
		var count int
		if err := upgraded.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, tbl).Scan(&count); err != nil {
			t.Fatalf("check table %s: %v", tbl, err)
		}
		if count != 0 {
			t.Fatalf("expected table %s to be dropped by 034, still exists", tbl)
		}
	}

	fkRows, err := upgraded.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	if fkRows.Next() {
		_ = fkRows.Close()
		t.Fatal("expected 0 foreign_key_check violations after upgrading to 034")
	}
	_ = fkRows.Close()
}
