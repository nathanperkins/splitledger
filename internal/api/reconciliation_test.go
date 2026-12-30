package api_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/reconcile"
)

func TestReconciliationAdminEndpointsAuthCSRFAndRateLimit(t *testing.T) {
	var admin, member sqlc.User
	base := newTestRouterBase(t, "test", false, func(_ *sql.DB, queries *sqlc.Queries, deps *api.Deps) {
		now := db.NowRFC3339()
		admin = seedTestUser(t, queries, "u_admin", "admin@example.com", "SecretAdminName", now)
		member = seedTestUser(t, queries, "u_member", "member@example.com", "SecretMemberName", now)
		deps.AdminEmails = []string{"admin@example.com"}
		deps.ReconciliationGuard = &reconcile.Guard{}
	})

	do := func(method, path string, cookie *http.Cookie, headers map[string]string) int {
		t.Helper()
		return doTestJSON(t, base.router, "example.com", method, path, nil, cookie, headers).Code
	}

	adminCookie := base.sessionCookie(t, admin.ID)
	memberCookie := base.sessionCookie(t, member.ID)

	// Unauthenticated => 401.
	if code := do(http.MethodGet, "/api/admin/reconciliation", nil, nil); code != http.StatusUnauthorized {
		t.Fatalf("GET unauth = %d, want 401", code)
	}
	if code := do(http.MethodPost, "/api/admin/reconciliation/run", nil, nil); code != http.StatusUnauthorized {
		t.Fatalf("POST unauth = %d, want 401", code)
	}

	// Non-admin => 403.
	if code := do(http.MethodGet, "/api/admin/reconciliation", memberCookie, nil); code != http.StatusForbidden {
		t.Fatalf("GET member = %d, want 403", code)
	}
	if code := do(http.MethodPost, "/api/admin/reconciliation/run", memberCookie, nil); code != http.StatusForbidden {
		t.Fatalf("POST member = %d, want 403", code)
	}

	// CSRF rejected on POST => 403.
	if code := do(http.MethodPost, "/api/admin/reconciliation/run", adminCookie, map[string]string{
		"Origin": "https://evil.example",
	}); code != http.StatusForbidden {
		t.Fatalf("POST cross-origin = %d, want 403", code)
	}
	if code := do(http.MethodPost, "/api/admin/reconciliation/run", adminCookie, map[string]string{
		"Sec-Fetch-Site": "cross-site",
	}); code != http.StatusForbidden {
		t.Fatalf("POST cross-site = %d, want 403", code)
	}

	// Initial GET before any run => never_run.
	rr := doTestJSON(t, base.router, "example.com", http.MethodGet, "/api/admin/reconciliation", nil, adminCookie, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET admin = %d, want 200 (%s)", rr.Code, rr.Body.String())
	}
	var initial api.ReconciliationStatusDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &initial); err != nil {
		t.Fatalf("decode initial status: %v", err)
	}
	if initial.Status != reconcile.StatusNeverRun || initial.LastRunAt != nil {
		t.Fatalf("unexpected initial status: %+v", initial)
	}

	// First POST /run => 200 and persists status = ok.
	rr = doTestJSON(t, base.router, "example.com", http.MethodPost, "/api/admin/reconciliation/run", nil, adminCookie, map[string]string{
		"Origin": "http://example.com",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("POST admin run = %d, want 200 (%s)", rr.Code, rr.Body.String())
	}
	var after api.ReconciliationStatusDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &after); err != nil {
		t.Fatalf("decode after status: %v", err)
	}
	if after.Status != reconcile.StatusOK || after.LastRunAt == nil || len(after.Checks) != 7 {
		t.Fatalf("unexpected after status: %+v", after)
	}

	// Subsequent GET reflects persisted state.
	rr = doTestJSON(t, base.router, "example.com", http.MethodGet, "/api/admin/reconciliation", nil, adminCookie, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET admin after run = %d, want 200", rr.Code)
	}
	var fetched api.ReconciliationStatusDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &fetched); err != nil {
		t.Fatalf("decode fetched status: %v", err)
	}
	if fetched.Status != reconcile.StatusOK || *fetched.LastRunAt != *after.LastRunAt {
		t.Fatalf("fetched status mismatch: got %+v want %+v", fetched, after)
	}

	// Rapid repeat POST /run => 429 rate limit.
	if rr := doTestJSON(t, base.router, "example.com", http.MethodPost, "/api/admin/reconciliation/run", nil, adminCookie, nil); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("rapid repeat POST run = %d, want 429 (%s)", rr.Code, rr.Body.String())
	}
}
