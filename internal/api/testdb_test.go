package api

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/nathanperkins/splitledger/internal/db"
)

type sqliteSerializer interface {
	Serialize() ([]byte, error)
	Deserialize(buf []byte) error
}

var (
	testDBTemplateOnce  sync.Once
	testDBTemplateBytes []byte
	testDBTemplateErr   error
)

func loadTestDBTemplate() ([]byte, error) {
	testDBTemplateOnce.Do(func() {
		ctx := context.Background()
		srcDB, err := db.Open(ctx, ":memory:")
		if err != nil {
			testDBTemplateErr = fmt.Errorf("open template db: %w", err)
			return
		}
		defer func() { _ = srcDB.Close() }()

		conn, err := srcDB.Conn(ctx)
		if err != nil {
			testDBTemplateErr = fmt.Errorf("acquire template conn: %w", err)
			return
		}
		defer func() { _ = conn.Close() }()

		var snapshot []byte
		err = conn.Raw(func(driverConn any) error {
			s, ok := driverConn.(sqliteSerializer)
			if !ok {
				return fmt.Errorf("driver conn %T does not implement sqliteSerializer", driverConn)
			}
			var serErr error
			snapshot, serErr = s.Serialize()
			return serErr
		})
		if err != nil {
			testDBTemplateErr = fmt.Errorf("serialize template db: %w", err)
			return
		}
		testDBTemplateBytes = snapshot
	})
	return testDBTemplateBytes, testDBTemplateErr
}

// OpenTestDB returns a fresh, isolated in-memory SQLite database pre-populated
// with all migrations and configured with the same connection settings and
// PRAGMAs as db.Open(ctx, ":memory:"). It is safe for concurrent use and
// closes the database automatically via t.Cleanup.
func OpenTestDB(t testing.TB) *sql.DB {
	t.Helper()
	return openTestDB(t)
}

func openTestDB(t testing.TB) *sql.DB {
	t.Helper()
	snapshot, err := loadTestDBTemplate()
	if err != nil {
		t.Fatalf("load test db template: %v", err)
	}

	sqlDB, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	ctx := context.Background()
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire test db conn: %v", err)
	}
	err = conn.Raw(func(driverConn any) error {
		s, ok := driverConn.(sqliteSerializer)
		if !ok {
			return fmt.Errorf("driver conn %T does not implement sqliteSerializer", driverConn)
		}
		return s.Deserialize(snapshot)
	})
	_ = conn.Close()
	if err != nil {
		t.Fatalf("deserialize test db template: %v", err)
	}

	return sqlDB
}

func TestOpenTestDBIsolationAndPragmas(t *testing.T) {
	ctx := context.Background()

	fresh, err := db.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open fresh db: %v", err)
	}
	t.Cleanup(func() { _ = fresh.Close() })

	dbA := openTestDB(t)
	dbB := openTestDB(t)

	var fk, busy int
	var journalMode string
	if err := dbA.QueryRowContext(ctx, `PRAGMA foreign_keys;`).Scan(&fk); err != nil {
		t.Fatalf("query foreign_keys: %v", err)
	}
	if fk != 1 {
		t.Fatalf("foreign_keys = %d, want 1", fk)
	}
	if err := dbA.QueryRowContext(ctx, `PRAGMA busy_timeout;`).Scan(&busy); err != nil {
		t.Fatalf("query busy_timeout: %v", err)
	}
	if busy != 5000 {
		t.Fatalf("busy_timeout = %d, want 5000", busy)
	}
	if err := dbA.QueryRowContext(ctx, `PRAGMA journal_mode;`).Scan(&journalMode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if journalMode != "memory" {
		t.Fatalf("journal_mode = %q, want %q", journalMode, "memory")
	}

	listMigrations := func(d *sql.DB) []string {
		t.Helper()
		rows, err := d.QueryContext(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
		if err != nil {
			t.Fatalf("query schema_migrations: %v", err)
		}
		defer func() { _ = rows.Close() }()
		var versions []string
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				t.Fatalf("scan migration version: %v", err)
			}
			versions = append(versions, v)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate migration versions: %v", err)
		}
		return versions
	}
	if got, want := listMigrations(dbA), listMigrations(fresh); !slices.Equal(got, want) {
		t.Fatalf("schema_migrations mismatch:\ngot:  %v\nwant: %v", got, want)
	}

	// Verify FK enforcement is active.
	if _, err := dbA.ExecContext(ctx, `INSERT INTO group_members (group_id, user_id, role, joined_at) VALUES ('missing-group', 'missing-user', 'member', ?)`, db.NowRFC3339()); err == nil {
		t.Fatal("expected foreign key constraint failure on group_members insert")
	}

	// Verify DB isolation.
	if _, err := dbA.ExecContext(ctx, `INSERT INTO users (id, email, name, created_at) VALUES ('u_iso', 'iso@example.com', 'Iso', ?)`, db.NowRFC3339()); err != nil {
		t.Fatalf("insert user into dbA: %v", err)
	}
	var count int
	if err := dbB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE id = 'u_iso'`).Scan(&count); err != nil {
		t.Fatalf("query dbB: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected dbB to be isolated from dbA writes, got count=%d", count)
	}

	// Verify concurrent cloning is race-free and isolated.
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := range 8 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			d := openTestDB(t)
			id := fmt.Sprintf("u_par_%d", i)
			email := fmt.Sprintf("par%d@example.com", i)
			if _, err := d.ExecContext(ctx, `INSERT INTO users (id, email, name, created_at) VALUES (?, ?, 'Par', ?)`, id, email, db.NowRFC3339()); err != nil {
				errs <- fmt.Errorf("insert %s: %w", id, err)
				return
			}
			var n int
			if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
				errs <- fmt.Errorf("count %s: %w", id, err)
				return
			}
			if n != 1 {
				errs <- fmt.Errorf("db %d expected 1 user, got %d", i, n)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
