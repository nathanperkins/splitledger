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

	for _, bad := range []string{"daily", "biweekly", "quarterly", "", "annual"} {
		if _, err := upgraded.ExecContext(ctx, `UPDATE recurring_rules SET frequency = ? WHERE id = 'rr_existing'`, bad); err == nil {
			t.Fatalf("expected CHECK constraint failure for frequency = %q", bad)
		}
	}
	for _, valid := range []struct {
		freq  string
		count int
		unit  string
	}{
		{"weekly", 1, "weeks"},
		{"custom", 2, "weeks"},
		{"monthly", 1, "months"},
		{"custom", 3, "months"},
		{"custom", 6, "months"},
		{"yearly", 1, "years"},
	} {
		if _, err := upgraded.ExecContext(ctx, `UPDATE recurring_rules SET frequency = ?, interval_count = ?, interval_unit = ? WHERE id = 'rr_existing'`, valid.freq, valid.count, valid.unit); err != nil {
			t.Fatalf("expected valid cadence %+v update to succeed: %v", valid, err)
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
