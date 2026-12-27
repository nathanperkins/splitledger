package api_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
	"github.com/nathanperkins/splitledger/internal/storage"
)

type reconcileHarness struct {
	router   *chi.Mux
	db       *sql.DB
	queries  *sqlc.Queries
	sessions *auth.SessionManager
	pushSvc  *push.Service
	sender   *spyPushSender
	guard    *api.ReconciliationGuard
	admin    sqlc.User
	member   sqlc.User
	stubAdm  sqlc.User
	groupID  string
}

func newReconcileHarness(t *testing.T, adminEmails []string) *reconcileHarness {
	t.Helper()
	ctx := context.Background()

	sqlDB := api.OpenTestDB(t)
	store, err := storage.NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	secret := []byte("0123456789abcdef0123456789abcdef")
	sessions, err := auth.NewSessionManager(secret, false)
	if err != nil {
		t.Fatalf("new session manager: %v", err)
	}

	queries := sqlc.New(sqlDB)
	sender := &spyPushSender{}
	pushSvc := push.NewService(push.NewSQLCStore(queries), sender, "test-vapid-public-key")
	guard := &api.ReconciliationGuard{}

	now := db.NowRFC3339()
	admin, err := queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_admin", Email: "admin@example.com", Name: "SecretAdminName", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	member, err := queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_member", Email: "member@example.com", Name: "SecretMemberName", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed member: %v", err)
	}
	stubAdm, err := queries.CreateStubUser(ctx, sqlc.CreateStubUserParams{
		ID: "u_stub", Email: "stub-admin@example.com", Name: "SecretStubName", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed stub: %v", err)
	}

	// Subscribe both admin and non-admin member (and stub admin) to Web Push.
	for _, sub := range []struct {
		id, uid, ep string
	}{
		{"sub_admin", admin.ID, "https://push.example.com/admin-device"},
		{"sub_member", member.ID, "https://push.example.com/member-device"},
		{"sub_stub", stubAdm.ID, "https://push.example.com/stub-device"},
	} {
		if _, err := queries.UpsertPushSubscription(ctx, sqlc.UpsertPushSubscriptionParams{
			ID: sub.id, UserID: sub.uid, Endpoint: sub.ep,
			P256dh: "test-p256dh-key",
			Auth:   "test-push-auth", UserAgent: "test", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("seed push sub %s: %v", sub.id, err)
		}
	}

	iconsJSON, _ := json.Marshal(ledger.StarterCategoryIcons())
	grp, err := queries.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID: "g_main", Name: "SecretHouseholdName", DefaultSplitMode: "equal",
		DefaultSplitConfigJson: "{}", CategoryIconsJson: string(iconsJSON),
		SimplifyDebts: 1, CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed group: %v", err)
	}
	for _, uid := range []string{admin.ID, member.ID} {
		if err := queries.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
			GroupID: grp.ID, UserID: uid, Role: "member", JoinedAt: now,
		}); err != nil {
			t.Fatalf("add group member %s: %v", uid, err)
		}
	}

	r, _ := api.NewRouter(api.Deps{
		DB:                  sqlDB,
		Queries:             queries,
		Sessions:            sessions,
		AdminEmails:         adminEmails,
		Storage:             store,
		Push:                pushSvc,
		Env:                 "test",
		DevAuth:             false,
		ReconciliationGuard: guard,
	})

	return &reconcileHarness{
		router:   r,
		db:       sqlDB,
		queries:  queries,
		sessions: sessions,
		pushSvc:  pushSvc,
		sender:   sender,
		guard:    guard,
		admin:    admin,
		member:   member,
		stubAdm:  stubAdm,
		groupID:  grp.ID,
	}
}

func (h *reconcileHarness) cookie(t *testing.T, userID string) *http.Cookie {
	t.Helper()
	tok, err := h.sessions.Sign(userID)
	if err != nil {
		t.Fatalf("sign session: %v", err)
	}
	return h.sessions.BuildCookie(tok)
}

func (h *reconcileHarness) do(t *testing.T, method, path string, cookie *http.Cookie, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://example.com"+path, bytes.NewReader(nil))
	req.Host = "example.com"
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.router.ServeHTTP(rr, req)
	return rr
}

func (h *reconcileHarness) seedValidExpense(t *testing.T, id string, amountMinor int64, splitMode string) {
	t.Helper()
	now := db.NowRFC3339()
	if _, err := h.db.ExecContext(context.Background(),
		`INSERT INTO expenses (
			id, group_id, payee, description, icon, tags_json, metadata_json,
			expense_date, amount_minor, currency, paid_by_user_id, split_mode,
			tax_minor, tip_minor, category, created_by, created_at, updated_at
		) VALUES (?, ?, 'SecretPayeeCorp', 'SecretDinnerDesc', '', '[]', '{}',
		          '2026-12-01', ?, 'USD', ?, ?, 0, 0, 'Dining', ?, ?, ?)`,
		id, h.groupID, amountMinor, h.admin.ID, splitMode, h.admin.ID, now, now,
	); err != nil {
		t.Fatalf("seed expense %s: %v", id, err)
	}
	if splitMode == "personal" {
		if _, err := h.db.ExecContext(context.Background(),
			`INSERT INTO expense_splits (id, expense_id, user_id, owed_minor, share_value)
			 VALUES (?, ?, ?, ?, 1)`,
			"sp_"+id+"_1", id, h.admin.ID, amountMinor,
		); err != nil {
			t.Fatalf("seed personal split: %v", err)
		}
		return
	}
	half1 := amountMinor / 2
	half2 := amountMinor - half1
	if _, err := h.db.ExecContext(context.Background(),
		`INSERT INTO expense_splits (id, expense_id, user_id, owed_minor, share_value)
		 VALUES (?, ?, ?, ?, 1), (?, ?, ?, ?, 1)`,
		"sp_"+id+"_1", id, h.admin.ID, half1,
		"sp_"+id+"_2", id, h.member.ID, half2,
	); err != nil {
		t.Fatalf("seed equal splits: %v", err)
	}
}

func (h *reconcileHarness) seedValidItemizedExpense(t *testing.T, id string) {
	t.Helper()
	now := db.NowRFC3339()
	// Items: 1000 + 500 = 1500; tax 150 + tip 350 = 500; total = 2000.
	if _, err := h.db.ExecContext(context.Background(),
		`INSERT INTO expenses (
			id, group_id, payee, description, icon, tags_json, metadata_json,
			expense_date, amount_minor, currency, paid_by_user_id, split_mode,
			tax_minor, tip_minor, category, created_by, created_at, updated_at
		) VALUES (?, ?, 'SecretMarket', 'SecretGroceries', '', '[]', '{}',
		          '2026-12-02', 2000, 'USD', ?, 'itemized', 150, 350, 'Groceries', ?, ?, ?)`,
		id, h.groupID, h.admin.ID, h.admin.ID, now, now,
	); err != nil {
		t.Fatalf("seed itemized expense %s: %v", id, err)
	}
	if _, err := h.db.ExecContext(context.Background(),
		`INSERT INTO expense_splits (id, expense_id, user_id, owed_minor, share_value)
		 VALUES (?, ?, ?, 1000, 1), (?, ?, ?, 1000, 1)`,
		"sp_"+id+"_1", id, h.admin.ID,
		"sp_"+id+"_2", id, h.member.ID,
	); err != nil {
		t.Fatalf("seed itemized splits: %v", err)
	}
	if _, err := h.db.ExecContext(context.Background(),
		`INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, category)
		 VALUES (?, ?, 'SecretApples', 1000, 2, '["u_admin"]', ''),
		        (?, ?, 'SecretMilk', 500, 1, '["u_member"]', '')`,
		"it_"+id+"_1", id,
		"it_"+id+"_2", id,
	); err != nil {
		t.Fatalf("seed expense items: %v", err)
	}
}

func findCheck(t *testing.T, status api.ReconciliationStatusDTO, name string) api.ReconciliationCheckResultDTO {
	t.Helper()
	for _, c := range status.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("check %q not found in %+v", name, status.Checks)
	return api.ReconciliationCheckResultDTO{}
}

func TestReconciliationCleanDBReportsOK(t *testing.T) {
	h := newReconcileHarness(t, []string{"ADMIN@example.com"})
	h.seedValidExpense(t, "e_equal", 1001, "equal")
	h.seedValidExpense(t, "e_personal", 550, "personal")
	h.seedValidItemizedExpense(t, "e_itemized")

	// Add a valid confirmed partial refund + a pending refund.
	now := db.NowRFC3339()
	if _, err := h.db.ExecContext(context.Background(),
		`INSERT INTO refunds (
			id, group_id, expense_id, description, refund_date, amount_minor, currency,
			received_by_user_id, mode, refunded_items_json, splits_json, status, note,
			created_by, created_at, updated_at
		) VALUES
			('r_conf', ?, 'e_itemized', 'SecretRefundDesc', '2026-12-03', 500, 'USD',
			 'u_admin', 'items', '[{"expense_item_id":"it_e_itemized_2","quantity":1,"amount_minor":500}]',
			 '{"u_member":500}', 'confirmed', 'SecretRefundNote', 'u_admin', ?, ?),
			('r_pend', ?, 'e_equal', 'SecretPendingRefund', '2026-12-04', 200, 'USD',
			 'u_admin', 'proportional', '[]', '{"u_admin":100,"u_member":100}', 'pending', '', 'u_admin', ?, ?)`,
		h.groupID, now, now, h.groupID, now, now,
	); err != nil {
		t.Fatalf("seed valid refunds: %v", err)
	}

	// Add a valid settled expense + settlement + checkpoints + snapshots + reversal adjustment on soft-delete.
	h.seedValidExpense(t, "e_settled", 1000, "equal")
	if _, err := h.db.ExecContext(context.Background(),
		`INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_minor, method, note, settled_date, created_by, created_at, currency)
		 VALUES ('st_1', ?, 'u_member', 'u_admin', 500, 'venmo', 'SecretSettleNote', '2026-12-05', 'u_member', ?, 'USD')`,
		h.groupID, now,
	); err != nil {
		t.Fatalf("seed settlement: %v", err)
	}
	if _, err := h.db.ExecContext(context.Background(),
		`INSERT INTO user_checkpoints (id, group_id, user_id, settlement_id, seq, settled_date, created_at)
		 VALUES ('cp_admin_1', ?, 'u_admin', 'st_1', 1, '2026-12-05', ?),
		        ('cp_member_1', ?, 'u_member', 'st_1', 1, '2026-12-05', ?)`,
		h.groupID, now, h.groupID, now,
	); err != nil {
		t.Fatalf("seed checkpoints: %v", err)
	}
	if _, err := h.db.ExecContext(context.Background(),
		`INSERT INTO settlement_user_checkpoints (settlement_id, user_id, user_checkpoint_id)
		 VALUES ('st_1', 'u_admin', 'cp_admin_1'), ('st_1', 'u_member', 'cp_member_1')`,
	); err != nil {
		t.Fatalf("seed settlement_user_checkpoints: %v", err)
	}
	if _, err := h.db.ExecContext(context.Background(),
		`INSERT INTO expense_user_snapshots (
			id, expense_id, user_checkpoint_id, user_id, description, icon, expense_date,
			total_minor, paid_by_user_id, owed_minor, user_net_minor, splits_json, created_at, category, payee
		) VALUES
			('snap_a1', 'e_settled', 'cp_admin_1', 'u_admin', 'd', '', '2026-12-01', 1000, 'u_admin', 500, 500, '{}', ?, 'Dining', 'p'),
			('snap_m1', 'e_settled', 'cp_member_1', 'u_member', 'd', '', '2026-12-01', 1000, 'u_admin', 500, -500, '{}', ?, 'Dining', 'p')`,
		now, now,
	); err != nil {
		t.Fatalf("seed expense_user_snapshots: %v", err)
	}
	if _, err := h.db.ExecContext(context.Background(), `UPDATE expenses SET deleted_at = ? WHERE id = 'e_settled'`, now); err != nil {
		t.Fatalf("soft delete settled expense: %v", err)
	}
	if _, err := h.db.ExecContext(context.Background(),
		`INSERT INTO adjustments (
			id, group_id, expense_id, affected_user_id, kind, baseline_checkpoint_id,
			baseline_total_minor, baseline_user_net_minor, baseline_splits_json,
			updated_total_minor, updated_user_net_minor, updated_splits_json,
			delta_minor, summary, created_by, created_at, updated_at
		) VALUES
			('adj_rev_a', ?, 'e_settled', 'u_admin', 'reversal', 'cp_admin_1', 1000, 500, '{}', 0, 0, '{}', -500, 'rev', 'u_admin', ?, ?),
			('adj_rev_m', ?, 'e_settled', 'u_member', 'reversal', 'cp_member_1', 1000, -500, '{}', 0, 0, '{}', 500, 'rev', 'u_admin', ?, ?)`,
		h.groupID, now, now, h.groupID, now, now,
	); err != nil {
		t.Fatalf("seed reversal adjustments: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	status, err := api.RunReconciliation(context.Background(), h.db, h.pushSvc, []string{"ADMIN@example.com"}, time.Now().UTC(), logger)
	if err != nil {
		t.Fatalf("RunReconciliation: %v", err)
	}
	if status.Status != api.ReconciliationStatusOK {
		t.Fatalf("status = %q, want ok (findings=%+v)", status.Status, status.Findings)
	}
	if status.TotalFindings != 0 || len(status.Findings) != 0 {
		t.Fatalf("expected 0 findings, got %d (%+v)", status.TotalFindings, status.Findings)
	}
	if len(status.Checks) != 7 {
		t.Fatalf("expected 7 checks, got %d", len(status.Checks))
	}
	for _, c := range status.Checks {
		if !c.OK || c.FindingCount != 0 {
			t.Errorf("check %s failed unexpectedly: %+v", c.Name, c)
		}
	}
	if status.LastRunAt == nil {
		t.Fatal("expected last_run_at to be populated")
	}
	if status.LastAlertAt != nil {
		t.Fatalf("expected last_alert_at to be nil on clean DB, got %v", *status.LastAlertAt)
	}
	if len(h.sender.events()) != 0 {
		t.Fatalf("expected 0 push notifications on clean DB, got %d", len(h.sender.events()))
	}
}

func TestReconciliationDetectsAllInvariantFailuresAndExcludesPII(t *testing.T) {
	ctx := context.Background()
	h := newReconcileHarness(t, []string{"admin@example.com"})
	h.seedValidExpense(t, "e_splits_bad", 1000, "equal")
	h.seedValidItemizedExpense(t, "e_items_bad")
	h.seedValidItemizedExpense(t, "e_refund_parent")

	// 1. Corrupt expense_splits_sum (500 + 400 != 1000).
	if _, err := h.db.ExecContext(ctx, `UPDATE expense_splits SET owed_minor = 400 WHERE id = 'sp_e_splits_bad_2'`); err != nil {
		t.Fatalf("corrupt split: %v", err)
	}

	// 2. Corrupt expense_items_sum (change tax_minor from 150 to 999).
	if _, err := h.db.ExecContext(ctx, `UPDATE expenses SET tax_minor = 999 WHERE id = 'e_items_bad'`); err != nil {
		t.Fatalf("corrupt tax_minor: %v", err)
	}

	// 3. Corrupt refunds_integrity:
	//    - splits mismatch (400 != 1200)
	//    - over-refunded parent (1200 + 1000 = 2200 > 2000)
	//    - orphaned refunded_items_json referencing nonexistent item
	now := db.NowRFC3339()
	if _, err := h.db.ExecContext(ctx,
		`INSERT INTO refunds (
			id, group_id, expense_id, description, refund_date, amount_minor, currency,
			received_by_user_id, mode, refunded_items_json, splits_json, status, note,
			created_by, created_at, updated_at
		) VALUES
			('r_bad_split', ?, 'e_refund_parent', 'SecretRefundPII', '2026-12-03', 1200, 'USD',
			 'u_admin', 'items', '[{"expense_item_id":"it_missing","quantity":1,"amount_minor":500}]',
			 '{"u_member":400}', 'confirmed', 'SecretNotePII', 'u_admin', ?, ?),
			('r_over', ?, 'e_refund_parent', 'SecretOverRefund', '2026-12-04', 1000, 'USD',
			 'u_admin', 'proportional', '[]', '{"u_admin":500,"u_member":500}', 'confirmed', '', 'u_admin', ?, ?)`,
		h.groupID, now, now, h.groupID, now, now,
	); err != nil {
		t.Fatalf("seed corrupt refunds: %v", err)
	}

	// 4. Corrupt category_icons_coverage: drop Groceries icon and set Dining icon to empty.
	icons := ledger.StarterCategoryIcons()
	delete(icons, "Groceries")
	icons["Dining"] = "   "
	iconsJSON, _ := json.Marshal(icons)
	if _, err := h.db.ExecContext(ctx, `UPDATE groups SET category_icons_json = ? WHERE id = ?`, string(iconsJSON), h.groupID); err != nil {
		t.Fatalf("corrupt category icons: %v", err)
	}

	// 5. Corrupt balances_and_checkpoints + sqlite_foreign_keys using PRAGMA foreign_keys = OFF on dedicated conn.
	conn, err := h.db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF;`); err != nil {
		t.Fatalf("disable FKs: %v", err)
	}
	if _, err := conn.ExecContext(ctx,
		`INSERT INTO adjustments (
			id, group_id, expense_id, affected_user_id, kind, baseline_checkpoint_id,
			baseline_total_minor, baseline_user_net_minor, baseline_splits_json,
			updated_total_minor, updated_user_net_minor, updated_splits_json,
			delta_minor, summary, created_by, created_at, updated_at
		) VALUES (
			'adj_orphan', ?, 'e_missing_exp', 'u_admin', 'edit', 'cp_missing',
			1000, 500, '{}', 1200, 600, '{}', 100, 'SecretAdjSummary', 'u_admin', ?, ?
		)`,
		h.groupID, now, now,
	); err != nil {
		t.Fatalf("insert orphan adjustment: %v", err)
	}
	if _, err := conn.ExecContext(ctx,
		`INSERT INTO expense_user_snapshots (
			id, expense_id, user_checkpoint_id, user_id, description, icon, expense_date,
			total_minor, paid_by_user_id, owed_minor, user_net_minor, splits_json, created_at, category, payee
		) VALUES (
			'snap_orphan', 'e_missing_exp', 'cp_missing', 'u_admin', 'SecretSnapDesc', '', '2026-12-01',
			1000, 'u_admin', 500, 500, '{}', ?, 'Dining', 'SecretSnapPayee'
		)`,
		now,
	); err != nil {
		t.Fatalf("insert orphan snapshot: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = ON;`); err != nil {
		_ = conn.Close()
		t.Fatalf("re-enable FKs: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close conn: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	status, err := api.RunReconciliation(ctx, h.db, h.pushSvc, []string{"admin@example.com"}, time.Now().UTC(), logger)
	if err != nil {
		t.Fatalf("RunReconciliation: %v", err)
	}
	if status.Status != api.ReconciliationStatusFindings {
		t.Fatalf("status = %q, want findings", status.Status)
	}

	for _, name := range []string{
		"expense_splits_sum",
		"expense_items_sum",
		"refunds_integrity",
		"category_icons_coverage",
		"balances_and_checkpoints",
		"sqlite_foreign_keys",
	} {
		chk := findCheck(t, status, name)
		if chk.OK || chk.FindingCount == 0 {
			t.Errorf("expected check %s to report findings, got %+v", name, chk)
		}
	}
	if qc := findCheck(t, status, "sqlite_quick_check"); !qc.OK {
		t.Errorf("expected sqlite_quick_check ok, got %+v", qc)
	}

	// Verify exact sub-findings exist.
	hasFP := func(substr string) bool {
		for _, f := range status.Findings {
			if strings.Contains(f.Fingerprint, substr) {
				return true
			}
		}
		return false
	}
	for _, want := range []string{
		"expense_splits_sum:e_splits_bad",
		"expense_items_sum:e_items_bad",
		"refunds_integrity:splits_sum:r_bad_split",
		"refunds_integrity:over_refunded:e_refund_parent",
		"refunds_integrity:orphan_item:r_bad_split:it_missing",
		"balances_and_checkpoints:orphan_adjustment:adj_orphan",
		"balances_and_checkpoints:orphan_expense_snapshot:snap_orphan",
		"balances_and_checkpoints:cycle_mismatch:",
		"balances_and_checkpoints:group_sum_nonzero:",
		"sqlite_foreign_keys:adjustments:",
	} {
		if !hasFP(want) {
			t.Errorf("missing expected finding fingerprint containing %q", want)
		}
	}

	// Verify NO PII leaked into logs, finding summaries, or push notification payloads.
	piiNeedles := []string{
		"admin@example.com",
		"member@example.com",
		"SecretAdminName",
		"SecretMemberName",
		"SecretHouseholdName",
		"SecretPayeeCorp",
		"SecretDinnerDesc",
		"SecretMarket",
		"SecretGroceries",
		"SecretApples",
		"SecretRefundPII",
		"SecretNotePII",
		"SecretOverRefund",
		"SecretAdjSummary",
		"SecretSnapDesc",
		"SecretSnapPayee",
	}
	events := h.sender.events()
	if len(events) != 1 {
		t.Fatalf("expected exactly 1 push to admin, got %d (%+v)", len(events), events)
	}
	if events[0].sub.UserID != h.admin.ID {
		t.Fatalf("push went to user %s, want admin %s", events[0].sub.UserID, h.admin.ID)
	}

	var combined strings.Builder
	combined.WriteString(logBuf.String())
	combined.WriteString("\n")
	combined.WriteString(events[0].msg.Title)
	combined.WriteString("\n")
	combined.WriteString(events[0].msg.Body)
	for _, f := range status.Findings {
		combined.WriteString("\n")
		combined.WriteString(f.Summary)
	}
	haystack := combined.String()
	for _, needle := range piiNeedles {
		if strings.Contains(haystack, needle) {
			t.Errorf("PII leaked into reconciliation output/logs/push: found %q", needle)
		}
	}
}

func TestReconciliationAlertDeduplicationEscalationAndRecurrence(t *testing.T) {
	ctx := context.Background()
	h := newReconcileHarness(t, []string{"ADMIN@EXAMPLE.COM", "stub-admin@example.com"})
	h.seedValidItemizedExpense(t, "e_esc")

	// Make e_esc non-itemized ('equal') with mismatched tax_minor => warning severity.
	if _, err := h.db.ExecContext(ctx, `UPDATE expenses SET split_mode = 'equal', tax_minor = 999 WHERE id = 'e_esc'`); err != nil {
		t.Fatalf("corrupt non-itemized expense: %v", err)
	}

	t0 := time.Date(2026, 12, 27, 4, 0, 0, 0, time.UTC)
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	// Run 1: new warning finding => alerts ONLY non-stub admin (NOT member, NOT stub).
	s1, err := api.RunReconciliation(ctx, h.db, h.pushSvc, []string{"ADMIN@EXAMPLE.COM", "stub-admin@example.com"}, t0, logger)
	if err != nil {
		t.Fatalf("run 1: %v", err)
	}
	if s1.TotalFindings != 1 || s1.Findings[0].Severity != api.ReconciliationSeverityWarning {
		t.Fatalf("run 1 unexpected findings: %+v", s1.Findings)
	}
	if s1.LastAlertAt == nil {
		t.Fatal("expected last_alert_at to be set after run 1 alert")
	}
	if ev := h.sender.events(); len(ev) != 1 || ev[0].sub.UserID != h.admin.ID {
		t.Fatalf("run 1 expected 1 push to admin only, got %+v", ev)
	}

	// Run 2: same unresolved warning => NO re-alert push, but still emits warn log.
	h.sender.reset()
	logBuf.Reset()
	s2, err := api.RunReconciliation(ctx, h.db, h.pushSvc, []string{"ADMIN@EXAMPLE.COM"}, t0.Add(24*time.Hour), logger)
	if err != nil {
		t.Fatalf("run 2: %v", err)
	}
	if s2.TotalFindings != 1 {
		t.Fatalf("run 2 expected 1 finding, got %d", s2.TotalFindings)
	}
	if s2.Findings[0].FirstSeenAt != s1.Findings[0].FirstSeenAt {
		t.Errorf("first_seen_at changed across runs: %s -> %s", s1.Findings[0].FirstSeenAt, s2.Findings[0].FirstSeenAt)
	}
	if len(h.sender.events()) != 0 {
		t.Fatalf("run 2 should NOT re-alert on same unresolved finding, got %d pushes", len(h.sender.events()))
	}
	if !strings.Contains(logBuf.String(), "reconciliation detected data integrity findings") {
		t.Errorf("run 2 should still emit structured warning log, got: %s", logBuf.String())
	}

	// Run 3: escalate same fingerprint warning -> error (switch split_mode back to 'itemized') => re-alerts!
	h.sender.reset()
	if _, err := h.db.ExecContext(ctx, `UPDATE expenses SET split_mode = 'itemized' WHERE id = 'e_esc'`); err != nil {
		t.Fatalf("escalate finding: %v", err)
	}
	s3, err := api.RunReconciliation(ctx, h.db, h.pushSvc, []string{"ADMIN@EXAMPLE.COM"}, t0.Add(48*time.Hour), logger)
	if err != nil {
		t.Fatalf("run 3: %v", err)
	}
	if s3.TotalFindings != 1 || s3.Findings[0].Severity != api.ReconciliationSeverityError {
		t.Fatalf("run 3 expected 1 error finding, got %+v", s3.Findings)
	}
	if len(h.sender.events()) != 1 {
		t.Fatalf("run 3 escalation (warning -> error) must re-alert, got %d pushes", len(h.sender.events()))
	}

	// Run 4: resolve finding => clears active state, 0 pushes.
	h.sender.reset()
	if _, err := h.db.ExecContext(ctx, `UPDATE expenses SET tax_minor = 150 WHERE id = 'e_esc'`); err != nil {
		t.Fatalf("resolve finding: %v", err)
	}
	s4, err := api.RunReconciliation(ctx, h.db, h.pushSvc, []string{"ADMIN@EXAMPLE.COM"}, t0.Add(72*time.Hour), logger)
	if err != nil {
		t.Fatalf("run 4: %v", err)
	}
	if s4.Status != api.ReconciliationStatusOK || s4.TotalFindings != 0 || len(s4.Findings) != 0 {
		t.Fatalf("run 4 expected resolved ok status, got %+v", s4)
	}
	if len(h.sender.events()) != 0 {
		t.Fatalf("run 4 resolved run should send 0 pushes, got %d", len(h.sender.events()))
	}

	// Run 5: re-break same finding after resolution => recurs as new and re-alerts!
	h.sender.reset()
	if _, err := h.db.ExecContext(ctx, `UPDATE expenses SET split_mode = 'equal', tax_minor = 999 WHERE id = 'e_esc'`); err != nil {
		t.Fatalf("re-break finding: %v", err)
	}
	s5, err := api.RunReconciliation(ctx, h.db, h.pushSvc, []string{"ADMIN@EXAMPLE.COM"}, t0.Add(96*time.Hour), logger)
	if err != nil {
		t.Fatalf("run 5: %v", err)
	}
	if s5.TotalFindings != 1 {
		t.Fatalf("run 5 expected 1 recurring finding, got %d", s5.TotalFindings)
	}
	if len(h.sender.events()) != 1 {
		t.Fatalf("run 5 recurring finding must re-alert, got %d pushes", len(h.sender.events()))
	}
}

func TestReconciliationAdminEndpointsAuthCSRFAndRateLimit(t *testing.T) {
	h := newReconcileHarness(t, []string{"admin@example.com"})
	adminCookie := h.cookie(t, h.admin.ID)
	memberCookie := h.cookie(t, h.member.ID)

	// Unauthenticated => 401.
	if rr := h.do(t, http.MethodGet, "/api/admin/reconciliation", nil, nil); rr.Code != http.StatusUnauthorized {
		t.Fatalf("GET unauth = %d, want 401", rr.Code)
	}
	if rr := h.do(t, http.MethodPost, "/api/admin/reconciliation/run", nil, nil); rr.Code != http.StatusUnauthorized {
		t.Fatalf("POST unauth = %d, want 401", rr.Code)
	}

	// Non-admin => 403.
	if rr := h.do(t, http.MethodGet, "/api/admin/reconciliation", memberCookie, nil); rr.Code != http.StatusForbidden {
		t.Fatalf("GET member = %d, want 403", rr.Code)
	}
	if rr := h.do(t, http.MethodPost, "/api/admin/reconciliation/run", memberCookie, nil); rr.Code != http.StatusForbidden {
		t.Fatalf("POST member = %d, want 403", rr.Code)
	}

	// CSRF rejected on POST => 403.
	if rr := h.do(t, http.MethodPost, "/api/admin/reconciliation/run", adminCookie, map[string]string{
		"Origin": "https://evil.example",
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("POST cross-origin = %d, want 403", rr.Code)
	}
	if rr := h.do(t, http.MethodPost, "/api/admin/reconciliation/run", adminCookie, map[string]string{
		"Sec-Fetch-Site": "cross-site",
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("POST cross-site = %d, want 403", rr.Code)
	}

	// Initial GET before any run => never_run.
	rr := h.do(t, http.MethodGet, "/api/admin/reconciliation", adminCookie, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET admin = %d, want 200 (%s)", rr.Code, rr.Body.String())
	}
	var initial api.ReconciliationStatusDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &initial); err != nil {
		t.Fatalf("decode initial status: %v", err)
	}
	if initial.Status != api.ReconciliationStatusNeverRun || initial.LastRunAt != nil {
		t.Fatalf("unexpected initial status: %+v", initial)
	}

	// First POST /run => 200 and persists status = ok.
	rr = h.do(t, http.MethodPost, "/api/admin/reconciliation/run", adminCookie, map[string]string{
		"Origin": "http://example.com",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("POST admin run = %d, want 200 (%s)", rr.Code, rr.Body.String())
	}
	var after api.ReconciliationStatusDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &after); err != nil {
		t.Fatalf("decode after status: %v", err)
	}
	if after.Status != api.ReconciliationStatusOK || after.LastRunAt == nil || len(after.Checks) != 7 {
		t.Fatalf("unexpected after status: %+v", after)
	}

	// Subsequent GET reflects persisted state.
	rr = h.do(t, http.MethodGet, "/api/admin/reconciliation", adminCookie, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET admin after run = %d, want 200", rr.Code)
	}
	var fetched api.ReconciliationStatusDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &fetched); err != nil {
		t.Fatalf("decode fetched status: %v", err)
	}
	if fetched.Status != api.ReconciliationStatusOK || *fetched.LastRunAt != *after.LastRunAt {
		t.Fatalf("fetched status mismatch: got %+v want %+v", fetched, after)
	}

	// Rapid repeat POST /run => 429 rate limit.
	if rr := h.do(t, http.MethodPost, "/api/admin/reconciliation/run", adminCookie, nil); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("rapid repeat POST run = %d, want 429 (%s)", rr.Code, rr.Body.String())
	}
}

func TestReconciliationWorkerLifecycle(t *testing.T) {
	h := newReconcileHarness(t, []string{"admin@example.com"})
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	ctx, cancel := context.WithCancel(context.Background())
	wait := api.StartReconciliationWorker(ctx, h.db, h.pushSvc, []string{"admin@example.com"}, api.ReconciliationConfig{
		Interval:     25 * time.Millisecond,
		InitialDelay: 5 * time.Millisecond,
		Logger:       logger,
		Guard:        h.guard,
	})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var count int
		if err := h.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM reconciliation_state WHERE id = 1`).Scan(&count); err == nil && count == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	var status string
	if err := h.db.QueryRowContext(context.Background(), `SELECT status FROM reconciliation_state WHERE id = 1`).Scan(&status); err != nil {
		cancel()
		wait()
		t.Fatalf("worker did not persist reconciliation_state in time: %v", err)
	}
	if status != api.ReconciliationStatusOK {
		cancel()
		wait()
		t.Fatalf("worker status = %q, want ok", status)
	}

	cancel()
	doneCh := make(chan struct{})
	go func() {
		wait()
		close(doneCh)
	}()
	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not shut down cleanly after context cancel")
	}
	if strings.Contains(logBuf.String(), "reconciliation sweep error") {
		t.Fatalf("unexpected worker error after cancel: %s", logBuf.String())
	}
}
