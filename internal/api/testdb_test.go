package api

import (
	"database/sql"
	"testing"

	"github.com/nathanperkins/splitledger/internal/testdb"
)

// OpenTestDB returns a fresh, isolated in-memory SQLite database pre-populated
// with all migrations and configured with the same connection settings and
// PRAGMAs as db.Open(ctx, ":memory:"). It is safe for concurrent use and
// closes the database automatically via t.Cleanup.
func OpenTestDB(t testing.TB) *sql.DB {
	t.Helper()
	return testdb.Open(t)
}

func openTestDB(t testing.TB) *sql.DB {
	t.Helper()
	return testdb.Open(t)
}
