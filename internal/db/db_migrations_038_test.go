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

func TestMigrationPre038ToLatestBackfillsCustomCadencesAndEnforcesChecks(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_038.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open pre-038 db: %v", err)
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
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && e.Name() < "038_" {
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
		stmt := string(sqlBytes)
		if strings.HasPrefix(stmt, "-- no-foreign-keys") {
			_, _ = preDB.ExecContext(ctx, `PRAGMA foreign_keys = OFF;`)
		}
		if _, err := preDB.ExecContext(ctx, stmt); err != nil {
			_ = preDB.Close()
			t.Fatalf("exec migration %s: %v", v, err)
		}
		if strings.HasPrefix(stmt, "-- no-foreign-keys") {
			_, _ = preDB.ExecContext(ctx, `PRAGMA foreign_keys = ON;`)
		}
		if _, err := preDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("record migration %s: %v", v, err)
		}
	}

	if _, err := preDB.ExecContext(ctx, `INSERT INTO users (id, email, name, created_at) VALUES ('u_alex', 'alex@example.com', 'Alex', ?)`, now); err != nil {
		_ = preDB.Close()
		t.Fatalf("seed user: %v", err)
	}
	if _, err := preDB.ExecContext(ctx, `INSERT INTO groups (id, name, created_at) VALUES ('g_1', 'Household', ?)`, now); err != nil {
		_ = preDB.Close()
		t.Fatalf("seed group: %v", err)
	}
	for _, r := range []struct {
		id   string
		freq string
	}{
		{"rr_weekly", "weekly"},
		{"rr_biweekly", "biweekly"},
		{"rr_monthly", "monthly"},
		{"rr_quarterly", "quarterly"},
		{"rr_yearly", "yearly"},
	} {
		if _, err := preDB.ExecContext(ctx, `
			INSERT INTO recurring_rules (
				id, group_id, payee, description, category, tags_json, amount_minor, currency,
				paid_by_user_id, split_mode, split_config_json, frequency, day_of_month, next_run_date,
				active, created_by, created_at, updated_at
			) VALUES (?, 'g_1', ?, ?, 'Utilities', '[]', 5000, 'USD', 'u_alex', 'default', '{}', ?, 15, '2027-01-15', 1, 'u_alex', ?, ?)
		`, r.id, r.id, r.id, r.freq, now, now); err != nil {
			_ = preDB.Close()
			t.Fatalf("seed rule %s: %v", r.id, err)
		}
	}
	if _, err := preDB.ExecContext(ctx, `
		INSERT INTO expenses (
			id, group_id, payee, description, category, tags_json, metadata_json, expense_date,
			amount_minor, currency, paid_by_user_id, split_mode, recurring_rule_id, created_by, created_at, updated_at
		) VALUES ('exp_link', 'g_1', 'Water', 'Bill', 'Utilities', '[]', '{}', '2026-10-15', 5000, 'USD', 'u_alex', 'equal', 'rr_quarterly', 'u_alex', ?, ?)
	`, now, now); err != nil {
		_ = preDB.Close()
		t.Fatalf("seed linked expense: %v", err)
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-038 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db to 038: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	assertMigrationApplied(t, ctx, upgraded, "038_recurring_custom_cadence.sql")

	want := map[string]struct {
		freq  string
		count int
		unit  string
	}{
		"rr_weekly":    {"weekly", 1, "weeks"},
		"rr_biweekly":  {"custom", 2, "weeks"},
		"rr_monthly":   {"monthly", 1, "months"},
		"rr_quarterly": {"custom", 3, "months"},
		"rr_yearly":    {"yearly", 1, "years"},
	}
	for id, exp := range want {
		var f, u string
		var c int
		if err := upgraded.QueryRowContext(ctx, `SELECT frequency, interval_count, interval_unit FROM recurring_rules WHERE id = ?`, id).Scan(&f, &c, &u); err != nil {
			t.Fatalf("scan %s: %v", id, err)
		}
		if f != exp.freq || c != exp.count || u != exp.unit {
			t.Fatalf("%s = (%q, %d, %q), want (%q, %d, %q)", id, f, c, u, exp.freq, exp.count, exp.unit)
		}
	}

	// Linked expense foreign key preserved across table rebuild.
	var linkedRuleID string
	if err := upgraded.QueryRowContext(ctx, `SELECT recurring_rule_id FROM expenses WHERE id = 'exp_link'`).Scan(&linkedRuleID); err != nil || linkedRuleID != "rr_quarterly" {
		t.Fatalf("exp_link.recurring_rule_id = %q err=%v, want rr_quarterly", linkedRuleID, err)
	}

	// Invalid tuples must be rejected by CHECK constraints.
	badUpdates := []struct {
		name  string
		freq  string
		count int
		unit  string
	}{
		{"legacy biweekly freq", "biweekly", 2, "weeks"},
		{"legacy quarterly freq", "quarterly", 3, "months"},
		{"invalid unit", "custom", 2, "quarters"},
		{"days zero", "custom", 0, "days"},
		{"days 366", "custom", 366, "days"},
		{"weeks 53", "custom", 53, "weeks"},
		{"months 61", "custom", 61, "months"},
		{"years 11", "custom", 11, "years"},
		{"custom canonical 1 week", "custom", 1, "weeks"},
		{"custom canonical 1 month", "custom", 1, "months"},
		{"custom canonical 1 year", "custom", 1, "years"},
		{"monthly mismatched count", "monthly", 2, "months"},
		{"weekly mismatched unit", "weekly", 1, "days"},
	}
	for _, tc := range badUpdates {
		if _, err := upgraded.ExecContext(ctx, `UPDATE recurring_rules SET frequency = ?, interval_count = ?, interval_unit = ? WHERE id = 'rr_monthly'`, tc.freq, tc.count, tc.unit); err == nil {
			t.Fatalf("expected CHECK failure for %s (%q, %d, %q)", tc.name, tc.freq, tc.count, tc.unit)
		}
	}

	// Valid custom 1-day and 6-month tuples succeed.
	for _, good := range []struct {
		freq  string
		count int
		unit  string
	}{
		{"custom", 1, "days"},
		{"custom", 365, "days"},
		{"custom", 52, "weeks"},
		{"custom", 6, "months"},
		{"custom", 60, "months"},
		{"custom", 10, "years"},
	} {
		if _, err := upgraded.ExecContext(ctx, `UPDATE recurring_rules SET frequency = ?, interval_count = ?, interval_unit = ? WHERE id = 'rr_monthly'`, good.freq, good.count, good.unit); err != nil {
			t.Fatalf("expected valid cadence %+v to succeed: %v", good, err)
		}
	}

	fkRows, err := upgraded.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	if fkRows.Next() {
		_ = fkRows.Close()
		t.Fatal("expected 0 foreign_key_check violations after migration 038")
	}
	_ = fkRows.Close()
}
