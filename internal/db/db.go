package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// FixedWidthRFC3339Layout ensures lexicographical SQLite TEXT ordering matches chronological order.
const FixedWidthRFC3339Layout = "2006-01-02T15:04:05.000000000Z"

// Open opens a pure-Go SQLite database, applies per-connection pragmas, and runs pending migrations.
func Open(ctx context.Context, dsn string) (*sql.DB, error) {
	isMem := isMemoryDSN(dsn)
	if !isMem && !strings.HasPrefix(dsn, "file:") {
		dir := filepath.Dir(dsn)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o750); err != nil {
				return nil, fmt.Errorf("create database directory: %w", err)
			}
		}
	}

	dsnWithPragmas := appendConnectionPragmas(dsn)
	sqlDB, err := sql.Open("sqlite", dsnWithPragmas)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	sqlDB.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA foreign_keys = ON;",
		"PRAGMA busy_timeout = 5000;",
	}
	if !isMem {
		pragmas = append(pragmas, "PRAGMA journal_mode = WAL;")
	}
	for _, stmt := range pragmas {
		if _, err := sqlDB.ExecContext(ctx, stmt); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("apply %q: %w", stmt, err)
		}
	}

	if err := Migrate(ctx, sqlDB); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}

	return sqlDB, nil
}

// Migrate applies all embedded SQL migrations inside a single BEGIN IMMEDIATE write transaction.
func Migrate(ctx context.Context, sqlDB *sql.DB) error {
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return fmt.Errorf("read embedded migrations: %w", err)
	}

	var versions []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".sql") {
			versions = append(versions, entry.Name())
		}
	}
	slices.Sort(versions)

	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire migration connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		return fmt.Errorf("ensure schema_migrations table: %w", err)
	}

	var pending []string
	for _, version := range versions {
		var exists int
		err := conn.QueryRowContext(ctx, `SELECT 1 FROM schema_migrations WHERE version = ?`, version).Scan(&exists)
		if err == nil {
			continue
		}
		if err != sql.ErrNoRows {
			return fmt.Errorf("check migration %s: %w", version, err)
		}
		pending = append(pending, version)
	}
	if len(pending) == 0 {
		return nil
	}

	applyBatch := func(batch []string, disableFKs bool) error {
		if len(batch) == 0 {
			return nil
		}
		if disableFKs {
			if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF;"); err != nil {
				return fmt.Errorf("disable foreign_keys: %w", err)
			}
			defer func() {
				_, _ = conn.ExecContext(context.Background(), "PRAGMA foreign_keys = ON;")
			}()
		}

		if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
			return fmt.Errorf("begin immediate migration tx: %w", err)
		}
		committed := false
		defer func() {
			if !committed {
				_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
			}
		}()

		for _, version := range batch {
			sqlBytes, err := fs.ReadFile(migrationsFS, "migrations/"+version)
			if err != nil {
				return fmt.Errorf("read migration %s: %w", version, err)
			}
			if _, err := conn.ExecContext(ctx, string(sqlBytes)); err != nil {
				return fmt.Errorf("execute migration %s: %w", version, err)
			}
			if version == "026_category_icons.sql" {
				if err := backfillGroupCategoryIcons(ctx, conn); err != nil {
					return fmt.Errorf("backfill migration %s: %w", version, err)
				}
			}
			if _, err := conn.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, version, NowRFC3339()); err != nil {
				return fmt.Errorf("record migration %s: %w", version, err)
			}
		}

		if disableFKs {
			rows, err := conn.QueryContext(ctx, "PRAGMA foreign_key_check;")
			if err != nil {
				return fmt.Errorf("foreign_key_check: %w", err)
			}
			hasViolation := rows.Next()
			var tbl, parent string
			var rowID int64
			var fkIdx int
			if hasViolation {
				_ = rows.Scan(&tbl, &rowID, &parent, &fkIdx)
			}
			_ = rows.Close()
			if hasViolation {
				return fmt.Errorf("foreign_key_check failed on %s row %d -> %s (fk %d)", tbl, rowID, parent, fkIdx)
			}
		}

		if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
			return fmt.Errorf("commit migration tx: %w", err)
		}
		committed = true
		return nil
	}

	var regularBatch []string
	for _, version := range pending {
		sqlBytes, err := fs.ReadFile(migrationsFS, "migrations/"+version)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", version, err)
		}
		if strings.HasPrefix(strings.TrimSpace(string(sqlBytes)), "-- no-foreign-keys") {
			if err := applyBatch(regularBatch, false); err != nil {
				return err
			}
			regularBatch = nil
			if err := applyBatch([]string{version}, true); err != nil {
				return err
			}
			continue
		}
		regularBatch = append(regularBatch, version)
	}
	return applyBatch(regularBatch, false)
}

// RunWriteConnTx acquires a connection from sqlDB, executes fn inside a SQLite
// BEGIN IMMEDIATE write transaction, rolls back using context.Background() if
// fn or COMMIT fails, and propagates any connection, begin, callback, or commit error.
func RunWriteConnTx(ctx context.Context, sqlDB *sql.DB, fn func(ctx context.Context, conn *sql.Conn) error) error {
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire write connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("begin immediate tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()

	if err := fn(ctx, conn); err != nil {
		return err
	}

	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	committed = true
	return nil
}

// NewID returns a cryptographically random UUIDv4 string.
func NewID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("db.NewID: crypto/rand failed: %v", err))
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4],
		b[4:6],
		b[6:8],
		b[8:10],
		b[10:16],
	)
}

// NowRFC3339 returns the current UTC timestamp formatted with fixed-width fractional seconds.
func NowRFC3339() string {
	return time.Now().UTC().Format(FixedWidthRFC3339Layout)
}

func isMemoryDSN(dsn string) bool {
	lower := strings.ToLower(strings.TrimSpace(dsn))
	return lower == ":memory:" ||
		strings.HasPrefix(lower, "file::memory:") ||
		strings.Contains(lower, "mode=memory")
}

func appendConnectionPragmas(dsn string) string {
	base := dsn
	if strings.EqualFold(strings.TrimSpace(dsn), ":memory:") {
		base = "file::memory:"
	}
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	return base + sep + "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
}

func backfillGroupCategoryIcons(ctx context.Context, conn *sql.Conn) error {
	type groupRow struct {
		id        string
		catsJSON  string
		iconsJSON string
	}
	rows, err := conn.QueryContext(ctx, `SELECT id, categories_json, category_icons_json FROM groups`)
	if err != nil {
		return fmt.Errorf("query groups for category_icons_json backfill: %w", err)
	}
	var groups []groupRow
	for rows.Next() {
		var g groupRow
		if err := rows.Scan(&g.id, &g.catsJSON, &g.iconsJSON); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan group row for category_icons_json backfill: %w", err)
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate groups for category_icons_json backfill: %w", err)
	}
	_ = rows.Close()

	for _, g := range groups {
		var cats []string
		if strings.TrimSpace(g.catsJSON) != "" {
			if err := json.Unmarshal([]byte(g.catsJSON), &cats); err != nil || len(cats) == 0 {
				cats = ledger.DefaultCategories()
			}
		} else {
			cats = ledger.DefaultCategories()
		}

		existing := map[string]string{}
		if strings.TrimSpace(g.iconsJSON) != "" {
			_ = json.Unmarshal([]byte(g.iconsJSON), &existing)
		}

		icons := make(map[string]string, len(cats))
		lowerExisting := make(map[string]string, len(existing))
		existingKeys := make([]string, 0, len(existing))
		for k := range existing {
			existingKeys = append(existingKeys, k)
		}
		slices.Sort(existingKeys)
		for _, k := range existingKeys {
			if trimmed := strings.TrimSpace(existing[k]); trimmed != "" {
				lower := strings.ToLower(strings.TrimSpace(k))
				if _, exists := lowerExisting[lower]; !exists {
					lowerExisting[lower] = trimmed
				}
			}
		}
		for _, cat := range cats {
			if trimmed := strings.TrimSpace(existing[cat]); trimmed != "" {
				icons[cat] = trimmed
			} else if v, ok := lowerExisting[strings.ToLower(strings.TrimSpace(cat))]; ok {
				icons[cat] = v
			} else {
				icons[cat] = ledger.DefaultCategoryIcon(cat)
			}
		}

		encoded, err := json.Marshal(icons)
		if err != nil {
			return fmt.Errorf("marshal category_icons_json for group %s: %w", g.id, err)
		}
		if _, err := conn.ExecContext(ctx, `UPDATE groups SET category_icons_json = ? WHERE id = ?`, string(encoded), g.id); err != nil {
			return fmt.Errorf("update category_icons_json for group %s: %w", g.id, err)
		}
	}
	return nil
}
