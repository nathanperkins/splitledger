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
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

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
