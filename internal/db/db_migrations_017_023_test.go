package db_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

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
