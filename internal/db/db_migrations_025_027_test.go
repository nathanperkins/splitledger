package db_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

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
