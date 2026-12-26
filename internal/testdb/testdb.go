// Package testdb provides fast, isolated in-memory SQLite databases for tests.
// It runs db.Open(ctx, ":memory:") once per process, serializes the migrated
// database snapshot via modernc.org/sqlite's Serialize/Deserialize methods, and
// deserializes a fresh copy per caller with matching connection settings and
// PRAGMAs. Do not import this package from production code.
package testdb

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"

	"github.com/nathanperkins/splitledger/internal/db"
)

const testMemoryDSN = "file::memory:?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"

type sqliteSerializer interface {
	Serialize() ([]byte, error)
	Deserialize(buf []byte) error
}

var (
	templateOnce  sync.Once
	templateBytes []byte
	templateErr   error
)

func loadTemplate() ([]byte, error) {
	templateOnce.Do(func() {
		ctx := context.Background()
		srcDB, err := db.Open(ctx, ":memory:")
		if err != nil {
			templateErr = fmt.Errorf("open template db: %w", err)
			return
		}
		defer func() { _ = srcDB.Close() }()

		conn, err := srcDB.Conn(ctx)
		if err != nil {
			templateErr = fmt.Errorf("acquire template conn: %w", err)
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
			templateErr = fmt.Errorf("serialize template db: %w", err)
			return
		}
		templateBytes = snapshot
	})
	return templateBytes, templateErr
}

// Open returns a fresh, isolated in-memory SQLite database pre-populated with
// all migrations and configured with the same connection settings and PRAGMAs
// as db.Open(ctx, ":memory:"). It is safe for concurrent use and closes the
// database automatically via t.Cleanup.
func Open(t testing.TB) *sql.DB {
	t.Helper()
	sqlDB, err := OpenDB(context.Background())
	if err != nil {
		t.Fatalf("%v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return sqlDB
}

// OpenDB returns a fresh, isolated in-memory SQLite database pre-populated with
// all migrations and configured with the same connection settings and PRAGMAs
// as db.Open(ctx, ":memory:"). It is safe for concurrent use; the caller is
// responsible for closing the returned *sql.DB.
func OpenDB(ctx context.Context) (*sql.DB, error) {
	snapshot, err := loadTemplate()
	if err != nil {
		return nil, fmt.Errorf("load test db template: %w", err)
	}

	sqlDB, err := sql.Open("sqlite", testMemoryDSN)
	if err != nil {
		return nil, fmt.Errorf("open test db: %w", err)
	}
	sqlDB.SetMaxOpenConns(1)

	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("acquire test db conn: %w", err)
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
		_ = sqlDB.Close()
		return nil, fmt.Errorf("deserialize test db template: %w", err)
	}

	return sqlDB, nil
}
