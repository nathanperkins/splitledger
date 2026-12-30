package db_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/db"
)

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
