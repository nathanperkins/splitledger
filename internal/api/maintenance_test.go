package api_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/storage"
)

type maintenanceHarness struct {
	router   *chi.Mux
	db       *sql.DB
	queries  *sqlc.Queries
	sessions *auth.SessionManager
	alex     sqlc.User
	sam      sqlc.User
	stub     sqlc.User
}

func newMaintenanceHarness(t *testing.T, env string, devAuth bool, adminEmails []string) *maintenanceHarness {
	t.Helper()
	ctx := context.Background()

	sqlDB, err := db.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	store, err := storage.NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	secret := []byte("0123456789abcdef0123456789abcdef")
	sessions, err := auth.NewSessionManager(secret, env == "production")
	if err != nil {
		t.Fatalf("new session manager: %v", err)
	}

	queries := sqlc.New(sqlDB)
	now := db.NowRFC3339()

	alex, err := queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_alex", Email: "alex@example.com", Name: "Alex", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed alex: %v", err)
	}
	sam, err := queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_sam", Email: "sam@example.com", Name: "Sam", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed sam: %v", err)
	}
	stub, err := queries.CreateStubUser(ctx, sqlc.CreateStubUserParams{
		ID: "u_stub_admin", Email: "admin-stub@example.com", Name: "Stub Admin", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed stub: %v", err)
	}

	r, _ := api.NewRouter(api.Deps{
		DB:          sqlDB,
		Queries:     queries,
		Sessions:    sessions,
		AdminEmails: adminEmails,
		Storage:     store,
		Env:         env,
		DevAuth:     devAuth,
	})

	return &maintenanceHarness{
		router:   r,
		db:       sqlDB,
		queries:  queries,
		sessions: sessions,
		alex:     alex,
		sam:      sam,
		stub:     stub,
	}
}

func (h *maintenanceHarness) cookie(t *testing.T, userID string) *http.Cookie {
	t.Helper()
	tok, err := h.sessions.Sign(userID)
	if err != nil {
		t.Fatalf("sign session: %v", err)
	}
	return h.sessions.BuildCookie(tok)
}

func (h *maintenanceHarness) do(t *testing.T, method, path string, body any, cookie *http.Cookie, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		buf = bytes.NewReader(raw)
	} else {
		buf = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, "http://example.com"+path, buf)
	req.Host = "example.com"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func TestIsAdminFlagRules(t *testing.T) {
	t.Run("DEV_AUTH=true with ADMIN_EMAILS unset defaults alex to admin", func(t *testing.T) {
		h := newMaintenanceHarness(t, "development", true, nil)

		recAlex := h.do(t, http.MethodGet, "/api/auth/me", nil, h.cookie(t, h.alex.ID), nil)
		if recAlex.Code != http.StatusOK {
			t.Fatalf("alex /api/auth/me status = %d: %s", recAlex.Code, recAlex.Body.String())
		}
		var meAlex api.UserDTO
		if err := json.Unmarshal(recAlex.Body.Bytes(), &meAlex); err != nil {
			t.Fatalf("decode alex: %v", err)
		}
		if !meAlex.IsAdmin {
			t.Fatal("expected alex to be admin in DEV_AUTH mode when ADMIN_EMAILS is unset")
		}

		recSam := h.do(t, http.MethodGet, "/api/auth/me", nil, h.cookie(t, h.sam.ID), nil)
		var meSam api.UserDTO
		if err := json.Unmarshal(recSam.Body.Bytes(), &meSam); err != nil {
			t.Fatalf("decode sam: %v", err)
		}
		if meSam.IsAdmin {
			t.Fatal("expected sam NOT to be admin")
		}
	})

	t.Run("DEV_AUTH=false with ADMIN_EMAILS unset grants no admin", func(t *testing.T) {
		h := newMaintenanceHarness(t, "production", false, nil)
		recAlex := h.do(t, http.MethodGet, "/api/auth/me", nil, h.cookie(t, h.alex.ID), nil)
		var meAlex api.UserDTO
		if err := json.Unmarshal(recAlex.Body.Bytes(), &meAlex); err != nil {
			t.Fatalf("decode alex: %v", err)
		}
		if meAlex.IsAdmin {
			t.Fatal("expected alex NOT to be admin when DEV_AUTH=false and ADMIN_EMAILS is unset")
		}
	})

	t.Run("explicit ADMIN_EMAILS overrides dev default and matches case-insensitively", func(t *testing.T) {
		h := newMaintenanceHarness(t, "development", true, []string{"SAM@Example.com", "admin-stub@example.com"})

		recAlex := h.do(t, http.MethodGet, "/api/auth/session", nil, h.cookie(t, h.alex.ID), nil)
		var sessAlex struct {
			User api.UserDTO `json:"user"`
		}
		if err := json.Unmarshal(recAlex.Body.Bytes(), &sessAlex); err != nil {
			t.Fatalf("decode alex session: %v", err)
		}
		if sessAlex.User.IsAdmin {
			t.Fatal("expected alex NOT to be admin when ADMIN_EMAILS explicitly lists sam")
		}

		recSam := h.do(t, http.MethodGet, "/api/auth/me", nil, h.cookie(t, h.sam.ID), nil)
		var meSam api.UserDTO
		if err := json.Unmarshal(recSam.Body.Bytes(), &meSam); err != nil {
			t.Fatalf("decode sam: %v", err)
		}
		if !meSam.IsAdmin {
			t.Fatal("expected sam to be admin via ADMIN_EMAILS")
		}

		// Stub user cannot be admin even if email is in ADMIN_EMAILS.
		recStub := h.do(t, http.MethodPut, "/api/admin/maintenance", map[string]any{
			"enabled":                   true,
			"expected_duration_minutes": 15,
		}, h.cookie(t, h.stub.ID), nil)
		if recStub.Code != http.StatusUnauthorized && recStub.Code != http.StatusForbidden {
			t.Fatalf("expected stub user to be rejected with 401/403, got %d", recStub.Code)
		}
	})
}

func TestMaintenanceModeLifecycleAndEnforcement(t *testing.T) {
	h := newMaintenanceHarness(t, "production", false, []string{"alex@example.com"})
	adminCookie := h.cookie(t, h.alex.ID)
	userCookie := h.cookie(t, h.sam.ID)

	// 1. Default disabled state on public GET /api/maintenance.
	rec := h.do(t, http.MethodGet, "/api/maintenance", nil, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/maintenance status = %d: %s", rec.Code, rec.Body.String())
	}
	var initial api.MaintenanceStatusDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &initial); err != nil {
		t.Fatalf("decode initial status: %v", err)
	}
	if initial.Enabled || initial.StartedAt != nil || initial.ExpectedDurationMinutes != nil || initial.ETA != nil {
		t.Fatalf("expected disabled empty initial state, got %+v", initial)
	}

	// 2. Auth + admin + CSRF guards on PUT /api/admin/maintenance.
	if r := h.do(t, http.MethodPut, "/api/admin/maintenance", map[string]any{"enabled": true, "expected_duration_minutes": 30}, nil, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("unauth PUT /api/admin/maintenance = %d, want 401", r.Code)
	}
	if r := h.do(t, http.MethodPut, "/api/admin/maintenance", map[string]any{"enabled": true, "expected_duration_minutes": 30}, userCookie, nil); r.Code != http.StatusForbidden {
		t.Fatalf("non-admin PUT /api/admin/maintenance = %d, want 403", r.Code)
	}
	if r := h.do(t, http.MethodPut, "/api/admin/maintenance", map[string]any{"enabled": true, "expected_duration_minutes": 30}, adminCookie, map[string]string{"Origin": "https://evil.example"}); r.Code != http.StatusForbidden {
		t.Fatalf("cross-origin PUT /api/admin/maintenance = %d, want 403", r.Code)
	}
	if r := h.do(t, http.MethodPut, "/api/admin/maintenance", map[string]any{"enabled": true, "expected_duration_minutes": 30}, adminCookie, map[string]string{"Sec-Fetch-Site": "cross-site"}); r.Code != http.StatusForbidden {
		t.Fatalf("cross-site PUT /api/admin/maintenance = %d, want 403", r.Code)
	}

	// 3. Validation errors.
	badBodies := []struct {
		name string
		body map[string]any
	}{
		{"omit enabled when off", map[string]any{"message": "hi"}},
		{"enable without duration", map[string]any{"enabled": true, "message": "hi"}},
		{"duration zero", map[string]any{"enabled": true, "expected_duration_minutes": 0}},
		{"duration negative", map[string]any{"enabled": true, "expected_duration_minutes": -10}},
		{"duration too large", map[string]any{"enabled": true, "expected_duration_minutes": 10081}},
		{"message too long", map[string]any{"enabled": true, "expected_duration_minutes": 30, "message": strings.Repeat("a", 501)}},
	}
	for _, tc := range badBodies {
		if r := h.do(t, http.MethodPut, "/api/admin/maintenance", tc.body, adminCookie, nil); r.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: got status %d, want 422 (body=%s)", tc.name, r.Code, r.Body.String())
		}
	}

	// 4. Enable maintenance mode as admin.
	enRec := h.do(t, http.MethodPut, "/api/admin/maintenance", map[string]any{
		"enabled":                   true,
		"expected_duration_minutes": 30,
		"message":                   "  Database upgrade in progress  ",
	}, adminCookie, nil)
	if enRec.Code != http.StatusOK {
		t.Fatalf("enable maintenance status = %d: %s", enRec.Code, enRec.Body.String())
	}
	var enabled api.MaintenanceStatusDTO
	if err := json.Unmarshal(enRec.Body.Bytes(), &enabled); err != nil {
		t.Fatalf("decode enabled status: %v", err)
	}
	if !enabled.Enabled || enabled.Message != "Database upgrade in progress" {
		t.Fatalf("unexpected enabled state: %+v", enabled)
	}
	if enabled.StartedAt == nil || enabled.ExpectedDurationMinutes == nil || *enabled.ExpectedDurationMinutes != 30 || enabled.ETA == nil {
		t.Fatalf("expected started_at, expected_duration_minutes=30, and eta, got %+v", enabled)
	}
	startedTime, err := time.Parse(time.RFC3339Nano, *enabled.StartedAt)
	if err != nil {
		t.Fatalf("parse started_at: %v", err)
	}
	etaTime, err := time.Parse(time.RFC3339Nano, *enabled.ETA)
	if err != nil {
		t.Fatalf("parse eta: %v", err)
	}
	if diff := etaTime.Sub(startedTime); diff != 30*time.Minute {
		t.Fatalf("expected eta - started_at = 30m, got %s", diff)
	}

	// 5. Public GET /api/maintenance reflects enabled state without leaking admin identifiers.
	pubRec := h.do(t, http.MethodGet, "/api/maintenance", nil, nil, nil)
	if pubRec.Code != http.StatusOK {
		t.Fatalf("GET /api/maintenance while on = %d: %s", pubRec.Code, pubRec.Body.String())
	}
	pubBody := pubRec.Body.String()
	if strings.Contains(pubBody, "alex@example.com") || strings.Contains(pubBody, "u_alex") || strings.Contains(pubBody, "updated_by_user_id") {
		t.Fatalf("public /api/maintenance leaked admin info: %s", pubBody)
	}

	// 6. Non-admin blocked on BOTH reads & writes (including mutating /api/auth/me* routes,
	// traversal, double-slash, and prefix lookalikes) with 503 + Retry-After + maintenance payload.
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   any
		cookie *http.Cookie
	}{
		{"non-admin GET groups", http.MethodGet, "/api/groups", nil, userCookie},
		{"non-admin HEAD groups", http.MethodHead, "/api/groups", nil, userCookie},
		{"non-admin POST groups", http.MethodPost, "/api/groups", map[string]any{"name": "Blocked"}, userCookie},
		{"non-admin PATCH groups", http.MethodPatch, "/api/groups/g1", map[string]any{"name": "Blocked"}, userCookie},
		{"non-admin DELETE groups", http.MethodDelete, "/api/groups/g1", nil, userCookie},
		{"non-admin PATCH /api/auth/me", http.MethodPatch, "/api/auth/me", map[string]any{"name": "Hacker"}, userCookie},
		{"non-admin POST /api/auth/me/avatar", http.MethodPost, "/api/auth/me/avatar", nil, userCookie},
		{"unauth GET groups", http.MethodGet, "/api/groups", nil, nil},
		{"path traversal bypass", http.MethodGet, "/api/health/../groups", nil, userCookie},
		{"encoded traversal bypass", http.MethodGet, "/api/health/%2e%2e/groups", nil, userCookie},
		{"double-slash api path", http.MethodGet, "//api/groups", nil, userCookie},
		{"prefix lookalike /api/healthz", http.MethodGet, "/api/healthz", nil, userCookie},
		{"prefix lookalike /api/authx", http.MethodGet, "/api/authx", nil, userCookie},
		{"prefix lookalike /api/maintenance2", http.MethodGet, "/api/maintenance2", nil, userCookie},
		{"wrong method on /api/maintenance", http.MethodPost, "/api/maintenance", nil, userCookie},
	} {
		r := h.do(t, tc.method, tc.path, tc.body, tc.cookie, nil)
		if r.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s: got status %d, want 503 (body=%s)", tc.name, r.Code, r.Body.String())
		}
		retryAfterStr := r.Header().Get("Retry-After")
		retryAfter, err := strconv.Atoi(retryAfterStr)
		if err != nil || retryAfter < 60 {
			t.Fatalf("%s: invalid Retry-After header %q", tc.name, retryAfterStr)
		}
		if tc.method == http.MethodHead {
			continue
		}
		var payload struct {
			Error       string                  `json:"error"`
			Maintenance api.MaintenanceBlockDTO `json:"maintenance"`
		}
		if err := json.Unmarshal(r.Body.Bytes(), &payload); err != nil {
			t.Fatalf("%s: decode 503 payload: %v", tc.name, err)
		}
		if payload.Error == "" || !payload.Maintenance.Enabled || payload.Maintenance.Message != "Database upgrade in progress" || payload.Maintenance.ETA == nil {
			t.Fatalf("%s: unexpected 503 payload: %+v", tc.name, payload)
		}
	}

	// Non-API paths and OPTIONS are never blocked with 503 by the maintenance middleware.
	if r := h.do(t, http.MethodGet, "/", nil, nil, nil); r.Code == http.StatusServiceUnavailable {
		t.Fatalf("expected non-API GET / not to be blocked by maintenance mode, got 503")
	}
	if r := h.do(t, http.MethodOptions, "/api/groups", nil, nil, nil); r.Code == http.StatusServiceUnavailable {
		t.Fatalf("expected OPTIONS /api/groups not to be blocked by maintenance mode, got 503")
	}

	// 7. Always-allowed routes stay open for non-admin and unauthenticated callers.
	for _, path := range []string{"/api/health", "/api/maintenance", "/api/auth/session"} {
		if r := h.do(t, http.MethodGet, path, nil, nil, nil); r.Code != http.StatusOK {
			t.Fatalf("expected %s to stay 200 during maintenance, got %d", path, r.Code)
		}
	}
	if r := h.do(t, http.MethodHead, "/api/health", nil, nil, nil); r.Code != http.StatusOK && r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected HEAD /api/health not blocked with 503, got %d", r.Code)
	}
	if r := h.do(t, http.MethodGet, "/api/auth/me", nil, userCookie, nil); r.Code != http.StatusOK {
		t.Fatalf("expected /api/auth/me to stay 200 for non-admin during maintenance, got %d", r.Code)
	}
	if r := h.do(t, http.MethodPost, "/api/auth/logout", nil, userCookie, nil); r.Code != http.StatusOK {
		t.Fatalf("expected /api/auth/logout to stay 200 for non-admin during maintenance, got %d", r.Code)
	}

	// 8. Admin bypasses maintenance mode on BOTH reads and writes.
	if r := h.do(t, http.MethodGet, "/api/groups", nil, adminCookie, nil); r.Code != http.StatusOK {
		t.Fatalf("admin GET /api/groups = %d, want 200 (body=%s)", r.Code, r.Body.String())
	}
	if r := h.do(t, http.MethodPost, "/api/groups", map[string]any{"name": "Admin Group"}, adminCookie, nil); r.Code != http.StatusCreated {
		t.Fatalf("admin POST /api/groups = %d, want 201 (body=%s)", r.Code, r.Body.String())
	}

	// 9. Backdate started_at so live update preservation is strictly separated from a reset.
	backdatedTime := time.Now().UTC().Add(-45 * time.Minute).Truncate(time.Second)
	backdatedStart := backdatedTime.Format(db.FixedWidthRFC3339Layout)
	if _, err := h.db.ExecContext(context.Background(), `UPDATE app_maintenance SET started_at = ? WHERE id = 1`, backdatedStart); err != nil {
		t.Fatalf("backdate started_at for live update: %v", err)
	}
	updRec := h.do(t, http.MethodPut, "/api/admin/maintenance", map[string]any{
		"expected_duration_minutes": 90,
		"message":                   "Extended window for index rebuild",
	}, adminCookie, nil)
	if updRec.Code != http.StatusOK {
		t.Fatalf("live update maintenance status = %d: %s", updRec.Code, updRec.Body.String())
	}
	var updated api.MaintenanceStatusDTO
	if err := json.Unmarshal(updRec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated status: %v", err)
	}
	if !updated.Enabled || updated.StartedAt == nil || *updated.StartedAt != backdatedStart {
		t.Fatalf("expected backdated started_at %q preserved, got %+v", backdatedStart, updated.StartedAt)
	}
	if updated.ExpectedDurationMinutes == nil || *updated.ExpectedDurationMinutes != 90 {
		t.Fatalf("expected duration 90, got %+v", updated.ExpectedDurationMinutes)
	}
	if updated.Message != "Extended window for index rebuild" {
		t.Fatalf("expected updated message, got %q", updated.Message)
	}
	etaUpdated, err := time.Parse(time.RFC3339Nano, *updated.ETA)
	if err != nil {
		t.Fatalf("parse updated eta: %v", err)
	}
	if diff := etaUpdated.Sub(backdatedTime); diff != 90*time.Minute {
		t.Fatalf("expected updated eta - backdated started_at = 90m, got %s", diff)
	}

	// 10. Past-due ETA clamps Retry-After header to 60 seconds.
	pastStart := time.Now().UTC().Add(-2 * time.Hour).Format(db.FixedWidthRFC3339Layout)
	if _, err := h.db.ExecContext(context.Background(), `UPDATE app_maintenance SET started_at = ?, expected_duration_minutes = 30 WHERE id = 1`, pastStart); err != nil {
		t.Fatalf("backdate started_at: %v", err)
	}
	pastRec := h.do(t, http.MethodGet, "/api/groups", nil, userCookie, nil)
	if pastRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 with past-due ETA, got %d", pastRec.Code)
	}
	if got := pastRec.Header().Get("Retry-After"); got != "60" {
		t.Fatalf("expected Retry-After clamped to 60 when ETA passed, got %q", got)
	}

	// 11. Disable clears all active fields both in response and persisted DB row.
	offRec := h.do(t, http.MethodPut, "/api/admin/maintenance", map[string]any{
		"enabled": false,
	}, adminCookie, nil)
	if offRec.Code != http.StatusOK {
		t.Fatalf("disable maintenance = %d: %s", offRec.Code, offRec.Body.String())
	}
	var disabled api.MaintenanceStatusDTO
	if err := json.Unmarshal(offRec.Body.Bytes(), &disabled); err != nil {
		t.Fatalf("decode disabled status: %v", err)
	}
	if disabled.Enabled || disabled.Message != "" || disabled.StartedAt != nil || disabled.ExpectedDurationMinutes != nil || disabled.ETA != nil {
		t.Fatalf("expected cleared disabled state, got %+v", disabled)
	}
	rowAfterOff, err := h.queries.GetMaintenanceMode(context.Background())
	if err != nil {
		t.Fatalf("GetMaintenanceMode after disable: %v", err)
	}
	if rowAfterOff.Enabled != 0 || rowAfterOff.Message != "" || rowAfterOff.StartedAt.Valid || rowAfterOff.ExpectedDurationMinutes.Valid {
		t.Fatalf("expected DB row cleared after disable, got %+v", rowAfterOff)
	}
	if r := h.do(t, http.MethodGet, "/api/groups", nil, userCookie, nil); r.Code != http.StatusOK {
		t.Fatalf("expected non-admin GET /api/groups restored to 200, got %d", r.Code)
	}
}
