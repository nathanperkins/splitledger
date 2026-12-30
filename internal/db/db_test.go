package db_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/testdb"
)

func openTestDB(t *testing.T) (*sql.DB, *sqlc.Queries) {
	t.Helper()
	sqlDB := testdb.Open(t)
	return sqlDB, sqlc.New(sqlDB)
}
func countMigrationFiles(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("migrations")
	if err != nil {
		t.Fatalf("read migrations dir: %v", err)
	}
	count := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			count++
		}
	}
	return count
}
func assertMigrationApplied(t *testing.T, ctx context.Context, conn *sql.DB, version string) {
	t.Helper()
	var exists int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations WHERE version = ?", version).Scan(&exists); err != nil {
		t.Fatalf("check schema_migrations for %s: %v", version, err)
	}
	if exists != 1 {
		t.Fatalf("expected migration %s to be applied in schema_migrations", version)
	}
}
func TestMigrationsIdempotentAndWALOnFile(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "nested", "splitledger.db")

	conn1, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	var journalMode string
	if err := conn1.QueryRowContext(ctx, "PRAGMA journal_mode;").Scan(&journalMode); err != nil {
		t.Fatalf("check journal_mode: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}
	if err := db.Migrate(ctx, conn1); err != nil {
		t.Fatalf("re-run migrate on open conn: %v", err)
	}
	if err := conn1.Close(); err != nil {
		t.Fatalf("close conn1: %v", err)
	}

	conn2, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("re-open db: %v", err)
	}
	defer func() { _ = conn2.Close() }()

	wantCount := countMigrationFiles(t)
	var count int
	if err := conn2.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	if count != wantCount {
		t.Fatalf("schema_migrations count = %d, want %d", count, wantCount)
	}
	assertMigrationApplied(t, ctx, conn2, "012_recurring_frequency.sql")
}
func TestFileMemoryDSNAndFixedWidthTimestamp(t *testing.T) {
	ctx := context.Background()
	conn, err := db.Open(ctx, "file::memory:?cache=private")
	if err != nil {
		t.Fatalf("open file::memory: dsn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	var fk int
	if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys;").Scan(&fk); err != nil {
		t.Fatalf("check foreign_keys: %v", err)
	}
	if fk != 1 {
		t.Fatalf("foreign_keys = %d, want 1", fk)
	}

	ts1 := db.NowRFC3339()
	if len(ts1) != len(db.FixedWidthRFC3339Layout) {
		t.Fatalf("NowRFC3339() len = %d (%q), want fixed width %d", len(ts1), ts1, len(db.FixedWidthRFC3339Layout))
	}
}
func TestUserAndGroupSQLCCRUD(t *testing.T) {
	ctx := context.Background()
	_, q := openTestDB(t)
	now := db.NowRFC3339()

	u1, err := q.CreateUser(ctx, sqlc.CreateUserParams{
		ID:        db.NewID(),
		Email:     "alex@example.com",
		Name:      "Alex",
		CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	linked, err := q.UpdateUserGoogleLink(ctx, sqlc.UpdateUserGoogleLinkParams{
		GoogleSub: sql.NullString{String: "sub-123", Valid: true},
		Name:      "",
		AvatarUrl: "https://example.com/a.png",
		ID:        u1.ID,
	})
	if err != nil {
		t.Fatalf("link google sub: %v", err)
	}
	if linked.Name != "Alex" || linked.AvatarUrl != "https://example.com/a.png" {
		t.Fatalf("unexpected linked user: %+v", linked)
	}

	// Guarded UpdateUserGoogleLink refuses to overwrite an already-linked different google_sub.
	if _, err := q.UpdateUserGoogleLink(ctx, sqlc.UpdateUserGoogleLinkParams{
		GoogleSub: sql.NullString{String: "sub-different", Valid: true},
		Name:      "Attacker",
		AvatarUrl: "",
		ID:        u1.ID,
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows when overwriting different google_sub, got %v", err)
	}

	gotBySub, err := q.GetUserByGoogleSub(ctx, sql.NullString{String: "sub-123", Valid: true})
	if err != nil {
		t.Fatalf("get by google sub: %v", err)
	}
	if gotBySub.ID != u1.ID {
		t.Fatalf("got ID %s, want %s", gotBySub.ID, u1.ID)
	}

	group, err := q.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID:                     db.NewID(),
		Name:                   "Household",
		Icon:                   "🏠",
		DefaultSplitMode:       "equal",
		DefaultSplitConfigJson: "{}",
		SimplifyDebts:          1,
		CreatedAt:              now,
	})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	if err := q.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
		GroupID:  group.ID,
		UserID:   u1.ID,
		Role:     "owner",
		JoinedAt: now,
	}); err != nil {
		t.Fatalf("add member: %v", err)
	}

	groups, err := q.ListGroupsForUser(ctx, u1.ID)
	if err != nil {
		t.Fatalf("list groups: %v", err)
	}
	if len(groups) != 1 || groups[0].ID != group.ID {
		t.Fatalf("unexpected groups: %+v", groups)
	}
}
func TestMultiCurrencyFXMigrationAndQueries(t *testing.T) {
	ctx := context.Background()
	sqlDB, q := openTestDB(t)
	assertMigrationApplied(t, ctx, sqlDB, "017_multi_currency_fx.sql")

	now := db.NowRFC3339()
	u1, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: db.NewID(), Email: "u1@example.com", Name: "Member One", CreatedAt: now})
	if err != nil {
		t.Fatalf("create u1: %v", err)
	}
	u2, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: db.NewID(), Email: "u2@example.com", Name: "Member Two", CreatedAt: now})
	if err != nil {
		t.Fatalf("create u2: %v", err)
	}
	g, err := q.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID:                     db.NewID(),
		Name:                   "FX Trip",
		DefaultSplitMode:       "equal",
		DefaultSplitConfigJson: "{}",
		SimplifyDebts:          1,
		CreatedAt:              now,
	})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	if g.Currency != "USD" {
		t.Fatalf("expected default group currency USD, got %q", g.Currency)
	}

	gJPY, err := q.UpdateGroupCurrency(ctx, sqlc.UpdateGroupCurrencyParams{Currency: "JPY", ID: g.ID})
	if err != nil {
		t.Fatalf("update group currency to JPY: %v", err)
	}
	if gJPY.Currency != "JPY" {
		t.Fatalf("expected updated group currency JPY, got %q", gJPY.Currency)
	}
	if _, err := q.UpdateGroupCurrency(ctx, sqlc.UpdateGroupCurrencyParams{Currency: "EUR", ID: g.ID}); err == nil {
		t.Fatal("expected CHECK constraint error for unsupported group currency EUR")
	}

	exp, err := q.CreateExpense(ctx, sqlc.CreateExpenseParams{
		ID:           db.NewID(),
		GroupID:      g.ID,
		Description:  "Rail Pass",
		TagsJson:     "[]",
		MetadataJson: "{}",
		ExpenseDate:  "2026-12-20",
		AmountMinor:  3250,
		Currency:     "USD",
		PaidByUserID: u1.ID,
		SplitMode:    "equal",
		CreatedBy:    u1.ID,
		CreatedAt:    now,
		UpdatedAt:    now,
	})
	if err != nil {
		t.Fatalf("create expense: %v", err)
	}
	if exp.OriginalAmountMinor.Valid || exp.OriginalCurrency.Valid || exp.FxRate.Valid || exp.FxRateDate.Valid || exp.FxSource != "" {
		t.Fatalf("expected empty default FX metadata on expense, got %+v", exp)
	}

	expFX, err := q.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
		Currency:            "USD",
		OriginalAmountMinor: sql.NullInt64{Int64: 5000, Valid: true},
		OriginalCurrency:    sql.NullString{String: "JPY", Valid: true},
		FxRate:              sql.NullString{String: "0.0065", Valid: true},
		FxRateDate:          sql.NullString{String: "2026-12-18", Valid: true},
		FxSource:            "frankfurter_v2",
		UpdatedAt:           now,
		ID:                  exp.ID,
		GroupID:             g.ID,
	})
	if err != nil {
		t.Fatalf("set expense FX: %v", err)
	}
	if expFX.OriginalAmountMinor.Int64 != 5000 || expFX.OriginalCurrency.String != "JPY" || expFX.FxSource != "frankfurter_v2" {
		t.Fatalf("unexpected expense FX: %+v", expFX)
	}
	if _, err := q.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
		Currency:  "USD",
		FxSource:  "manual",
		UpdatedAt: now,
		ID:        exp.ID,
		GroupID:   "g_wrong",
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for SetExpenseFX with wrong group_id, got %v", err)
	}
	if _, err := q.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
		Currency:            "USD",
		OriginalAmountMinor: sql.NullInt64{Int64: 0, Valid: true},
		OriginalCurrency:    sql.NullString{String: "JPY", Valid: true},
		FxSource:            "manual",
		UpdatedAt:           now,
		ID:                  exp.ID,
		GroupID:             g.ID,
	}); err == nil {
		t.Fatal("expected CHECK constraint error for original_amount_minor = 0")
	}
	if _, err := q.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
		Currency:  "USD",
		FxSource:  "invalid_source",
		UpdatedAt: now,
		ID:        exp.ID,
		GroupID:   g.ID,
	}); err == nil {
		t.Fatal("expected CHECK constraint error for invalid fx_source")
	}
	if _, err := q.SoftDeleteExpense(ctx, sqlc.SoftDeleteExpenseParams{DeletedAt: sql.NullString{String: now, Valid: true}, UpdatedAt: now, ID: exp.ID, GroupID: g.ID}); err != nil {
		t.Fatalf("soft delete expense: %v", err)
	}
	if _, err := q.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
		Currency:  "USD",
		FxSource:  "manual",
		UpdatedAt: now,
		ID:        exp.ID,
		GroupID:   g.ID,
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for SetExpenseFX on soft-deleted expense, got %v", err)
	}

	st, err := q.CreateSettlement(ctx, sqlc.CreateSettlementParams{
		ID:          db.NewID(),
		GroupID:     g.ID,
		FromUserID:  u2.ID,
		ToUserID:    u1.ID,
		AmountMinor: 3250,
		Method:      "bank",
		SettledDate: "2026-12-21",
		CreatedBy:   u2.ID,
		CreatedAt:   now,
	})
	if err != nil {
		t.Fatalf("create settlement: %v", err)
	}
	if st.Currency != "USD" || st.FxSource != "" {
		t.Fatalf("unexpected default settlement FX: %+v", st)
	}
	stFX, err := q.SetSettlementFX(ctx, sqlc.SetSettlementFXParams{
		Currency:            "USD",
		OriginalAmountMinor: sql.NullInt64{Int64: 5000, Valid: true},
		OriginalCurrency:    sql.NullString{String: "JPY", Valid: true},
		FxRate:              sql.NullString{String: "0.0065", Valid: true},
		FxRateDate:          sql.NullString{String: "2026-12-21", Valid: true},
		FxSource:            "manual",
		ID:                  st.ID,
		GroupID:             g.ID,
	})
	if err != nil {
		t.Fatalf("set settlement FX: %v", err)
	}
	if stFX.OriginalAmountMinor.Int64 != 5000 || stFX.FxSource != "manual" {
		t.Fatalf("unexpected settlement FX: %+v", stFX)
	}
	if _, err := q.SetSettlementFX(ctx, sqlc.SetSettlementFXParams{
		Currency: "USD",
		FxSource: "manual",
		ID:       st.ID,
		GroupID:  "g_wrong",
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for SetSettlementFX with wrong group_id, got %v", err)
	}

	draft, err := q.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
		ID:            db.NewID(),
		OwnerUserID:   u1.ID,
		TargetGroupID: g.ID,
		Source:        "generic",
		ParserMode:    "local_csv",
		WarningsJson:  "[]",
		CreatedAt:     now,
		UpdatedAt:     now,
	})
	if err != nil {
		t.Fatalf("create import draft: %v", err)
	}
	row, err := q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:              db.NewID(),
		DraftID:         draft.ID,
		RowIndex:        0,
		RowDate:         "2026-12-20",
		Description:     "Cafe",
		AmountMinor:     650,
		Category:        "Dining",
		TagsJson:        "[]",
		MetadataJson:    "{}",
		PaidByUserID:    u1.ID,
		SplitMode:       "default",
		SplitConfigJson: "{}",
		Fingerprint:     "fp_fx_1",
		Selected:        1,
	})
	if err != nil {
		t.Fatalf("create import draft row: %v", err)
	}
	if row.Currency != "USD" || row.FxSource != "" {
		t.Fatalf("unexpected default import row FX: %+v", row)
	}
	rowFX, err := q.SetImportDraftRowFX(ctx, sqlc.SetImportDraftRowFXParams{
		Currency:            "USD",
		OriginalAmountMinor: sql.NullInt64{Int64: 1000, Valid: true},
		OriginalCurrency:    sql.NullString{String: "JPY", Valid: true},
		FxRate:              sql.NullString{String: "0.0065", Valid: true},
		FxRateDate:          sql.NullString{String: "2026-12-18", Valid: true},
		FxSource:            "frankfurter_v2",
		ID:                  row.ID,
		DraftID:             draft.ID,
	})
	if err != nil {
		t.Fatalf("set import draft row FX: %v", err)
	}
	if rowFX.OriginalAmountMinor.Int64 != 1000 || rowFX.OriginalCurrency.String != "JPY" {
		t.Fatalf("unexpected import row FX: %+v", rowFX)
	}
	if _, err := q.SetImportDraftRowFX(ctx, sqlc.SetImportDraftRowFXParams{
		Currency: "USD",
		FxSource: "manual",
		ID:       row.ID,
		DraftID:  "d_wrong",
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for SetImportDraftRowFX with wrong draft_id, got %v", err)
	}
	if _, err := q.MarkImportDraftRowCommitted(ctx, sqlc.MarkImportDraftRowCommittedParams{
		CommittedAt: sql.NullString{String: now, Valid: true},
		ID:          row.ID,
		DraftID:     draft.ID,
	}); err != nil {
		t.Fatalf("mark import row committed: %v", err)
	}
	if _, err := q.SetImportDraftRowFX(ctx, sqlc.SetImportDraftRowFXParams{
		Currency: "USD",
		FxSource: "manual",
		ID:       row.ID,
		DraftID:  draft.ID,
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for SetImportDraftRowFX after commit, got %v", err)
	}

	// fx_rates miss, provider overwrite, manual protection, and CHECK constraints.
	if _, err := q.GetFXRate(ctx, sqlc.GetFXRateParams{
		BaseCurrency:  "JPY",
		QuoteCurrency: "USD",
		RateDate:      "2026-12-20",
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for missing fx rate, got %v", err)
	}
	if err := q.UpsertFXRate(ctx, sqlc.UpsertFXRateParams{
		BaseCurrency:  "JPY",
		QuoteCurrency: "USD",
		RateDate:      "2026-12-20",
		EffectiveDate: "2026-12-18",
		RateText:      "0.0065",
		Source:        "frankfurter_v2",
		FetchedAt:     now,
	}); err != nil {
		t.Fatalf("upsert fx rate: %v", err)
	}
	// Provider row can be overwritten by a newer provider row.
	if err := q.UpsertFXRate(ctx, sqlc.UpsertFXRateParams{
		BaseCurrency:  "JPY",
		QuoteCurrency: "USD",
		RateDate:      "2026-12-20",
		EffectiveDate: "2026-12-18",
		RateText:      "0.0066",
		Source:        "frankfurter_v2",
		FetchedAt:     now,
	}); err != nil {
		t.Fatalf("overwrite provider fx rate: %v", err)
	}
	cached, err := q.GetFXRate(ctx, sqlc.GetFXRateParams{
		BaseCurrency:  "JPY",
		QuoteCurrency: "USD",
		RateDate:      "2026-12-20",
	})
	if err != nil || cached.RateText != "0.0066" || cached.Source != "frankfurter_v2" {
		t.Fatalf("expected overwritten provider rate 0.0066, got (%+v, %v)", cached, err)
	}
	// Manual override takes precedence and cannot be overwritten by subsequent upsert.
	if err := q.UpsertFXRate(ctx, sqlc.UpsertFXRateParams{
		BaseCurrency:  "JPY",
		QuoteCurrency: "USD",
		RateDate:      "2026-12-20",
		EffectiveDate: "2026-12-20",
		RateText:      "0.0070",
		Source:        "manual",
		FetchedAt:     now,
	}); err != nil {
		t.Fatalf("upsert manual fx rate: %v", err)
	}
	if err := q.UpsertFXRate(ctx, sqlc.UpsertFXRateParams{
		BaseCurrency:  "JPY",
		QuoteCurrency: "USD",
		RateDate:      "2026-12-20",
		EffectiveDate: "2026-12-18",
		RateText:      "0.0061",
		Source:        "frankfurter_v2",
		FetchedAt:     now,
	}); err != nil {
		t.Fatalf("provider upsert against manual row should no-op without error: %v", err)
	}
	cached, err = q.GetFXRate(ctx, sqlc.GetFXRateParams{
		BaseCurrency:  "JPY",
		QuoteCurrency: "USD",
		RateDate:      "2026-12-20",
	})
	if err != nil || cached.RateText != "0.0070" || cached.Source != "manual" {
		t.Fatalf("expected manual override 0.0070 to be preserved, got (%+v, %v)", cached, err)
	}

	constraintCases := []struct {
		name string
		arg  sqlc.UpsertFXRateParams
	}{
		{"unsupported base_currency", sqlc.UpsertFXRateParams{BaseCurrency: "EUR", QuoteCurrency: "USD", RateDate: "2026-12-20", EffectiveDate: "2026-12-18", RateText: "1.1", Source: "frankfurter_v2", FetchedAt: now}},
		{"same base and quote currency", sqlc.UpsertFXRateParams{BaseCurrency: "USD", QuoteCurrency: "USD", RateDate: "2026-12-20", EffectiveDate: "2026-12-20", RateText: "1", Source: "frankfurter_v2", FetchedAt: now}},
		{"invalid source", sqlc.UpsertFXRateParams{BaseCurrency: "JPY", QuoteCurrency: "USD", RateDate: "2026-12-21", EffectiveDate: "2026-12-21", RateText: "0.0065", Source: "identity", FetchedAt: now}},
		{"empty rate_text", sqlc.UpsertFXRateParams{BaseCurrency: "JPY", QuoteCurrency: "USD", RateDate: "2026-12-22", EffectiveDate: "2026-12-22", RateText: "", Source: "frankfurter_v2", FetchedAt: now}},
	}
	for _, tc := range constraintCases {
		if err := q.UpsertFXRate(ctx, tc.arg); err == nil {
			t.Errorf("expected CHECK constraint error for %s", tc.name)
		}
	}
}

func TestRunWriteConnTx(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), "tx.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	q := sqlc.New(sqlDB)
	now := db.NowRFC3339()

	// Commit persists writes.
	if err := db.RunWriteConnTx(ctx, sqlDB, func(ctx context.Context, conn *sql.Conn) error {
		return sqlc.New(conn).UpsertFXRate(ctx, sqlc.UpsertFXRateParams{
			BaseCurrency:  "JPY",
			QuoteCurrency: "USD",
			RateDate:      "2026-12-20",
			EffectiveDate: "2026-12-18",
			RateText:      "0.0065",
			Source:        "frankfurter_v2",
			FetchedAt:     now,
		})
	}); err != nil {
		t.Fatalf("commit tx: %v", err)
	}
	if _, err := q.GetFXRate(ctx, sqlc.GetFXRateParams{BaseCurrency: "JPY", QuoteCurrency: "USD", RateDate: "2026-12-20"}); err != nil {
		t.Fatalf("expected committed row, got %v", err)
	}

	// Callback error rolls back writes and propagates the original error.
	sentinel := errors.New("abort tx")
	err = db.RunWriteConnTx(ctx, sqlDB, func(ctx context.Context, conn *sql.Conn) error {
		if err := sqlc.New(conn).UpsertFXRate(ctx, sqlc.UpsertFXRateParams{
			BaseCurrency:  "JPY",
			QuoteCurrency: "USD",
			RateDate:      "2026-12-21",
			EffectiveDate: "2026-12-21",
			RateText:      "0.0066",
			Source:        "frankfurter_v2",
			FetchedAt:     now,
		}); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}
	if _, err := q.GetFXRate(ctx, sqlc.GetFXRateParams{BaseCurrency: "JPY", QuoteCurrency: "USD", RateDate: "2026-12-21"}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected rolled back row to be absent, got %v", err)
	}

	// Canceled context still rolls back via context.Background(), leaving the pool usable.
	canceledCtx, cancel := context.WithCancel(ctx)
	err = db.RunWriteConnTx(canceledCtx, sqlDB, func(txCtx context.Context, conn *sql.Conn) error {
		if err := sqlc.New(conn).UpsertFXRate(txCtx, sqlc.UpsertFXRateParams{
			BaseCurrency:  "JPY",
			QuoteCurrency: "USD",
			RateDate:      "2026-12-22",
			EffectiveDate: "2026-12-22",
			RateText:      "0.0067",
			Source:        "frankfurter_v2",
			FetchedAt:     now,
		}); err != nil {
			return err
		}
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on commit, got %v", err)
	}
	if _, err := q.GetFXRate(ctx, sqlc.GetFXRateParams{BaseCurrency: "JPY", QuoteCurrency: "USD", RateDate: "2026-12-22"}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected canceled tx row to be rolled back, got %v", err)
	}
}
