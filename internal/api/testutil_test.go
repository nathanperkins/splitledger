package api_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/storage"
)

const testSessionSecret = "0123456789abcdef0123456789abcdef" //gitleaks:allow

type testHarness struct {
	router   *chi.Mux
	db       *sql.DB
	queries  *sqlc.Queries
	sessions *auth.SessionManager
	store    *storage.LocalStorage
	alex     sqlc.User
	sam      sqlc.User
	jordan   sqlc.User
}

// newTestHarness builds the standard three-user (Alex, Sam, Jordan) API test
// harness backed by an isolated in-memory SQLite database and temp storage.
func newTestHarness(t *testing.T, env string, devAuth bool, oauth auth.OAuthConfig) *testHarness {
	t.Helper()
	return newTestHarnessWithConfigure(t, env, devAuth, func(_ *sql.DB, _ *sqlc.Queries, deps *api.Deps) {
		deps.OAuth = oauth
	})
}

// newTestHarnessWithConfigure creates a standard testHarness and invokes
// configure (if non-nil) before building the router so callers can override
// Storage, Receipts, FXService, OAuth, or inspect sqlDB/queries.
func newTestHarnessWithConfigure(
	t *testing.T,
	env string,
	devAuth bool,
	configure func(sqlDB *sql.DB, queries *sqlc.Queries, deps *api.Deps),
) *testHarness {
	t.Helper()

	sqlDB := api.OpenTestDB(t)
	store := newTestLocalStorage(t)
	sessions := newTestSessionManager(t, env == "production")

	queries := sqlc.New(sqlDB)
	now := db.NowRFC3339()

	alex := seedTestUser(t, queries, "u_alex", "alex@example.com", "Alex", now)
	sam := seedTestUser(t, queries, "u_sam", "sam@example.com", "Sam", now)
	jordan := seedTestUser(t, queries, "u_jordan", "jordan@example.com", "Jordan", now)

	deps := api.Deps{
		DB:       sqlDB,
		Queries:  queries,
		Sessions: sessions,
		Storage:  store,
		Env:      env,
		DevAuth:  devAuth,
	}
	if configure != nil {
		configure(sqlDB, queries, &deps)
	}

	r, _ := api.NewRouter(deps)
	return &testHarness{
		router:   r,
		db:       sqlDB,
		queries:  queries,
		sessions: sessions,
		store:    store,
		alex:     alex,
		sam:      sam,
		jordan:   jordan,
	}
}

func newTestLocalStorage(t *testing.T) *storage.LocalStorage {
	t.Helper()
	store, err := storage.NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func newTestSessionManager(t *testing.T, secure bool) *auth.SessionManager {
	t.Helper()
	sessions, err := auth.NewSessionManager([]byte(testSessionSecret), secure)
	if err != nil {
		t.Fatalf("new session manager: %v", err)
	}
	return sessions
}

func seedTestUser(t *testing.T, queries *sqlc.Queries, id, email, name, createdAt string) sqlc.User {
	t.Helper()
	u, err := queries.CreateUser(context.Background(), sqlc.CreateUserParams{
		ID: id, Email: email, Name: name, CreatedAt: createdAt,
	})
	if err != nil {
		t.Fatalf("seed %s: %v", name, err)
	}
	return u
}

func signTestSessionCookie(t *testing.T, sessions *auth.SessionManager, userID string) *http.Cookie {
	t.Helper()
	tok, err := sessions.Sign(userID)
	if err != nil {
		t.Fatalf("sign session: %v", err)
	}
	return sessions.BuildCookie(tok)
}

func doTestJSON(
	t *testing.T,
	router http.Handler,
	host, method, path string,
	body any,
	cookie *http.Cookie,
	headers map[string]string,
) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	target := path
	if host != "" {
		target = "http://" + host + path
	}
	req := httptest.NewRequest(method, target, reader)
	if host != "" {
		req.Host = host
	}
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
	router.ServeHTTP(rec, req)
	return rec
}

func doServerJSONRaw(
	baseURL string,
	sessions *auth.SessionManager,
	method, path string,
	body any,
	userID string,
	headers map[string]string,
) (*http.Response, []byte, error) {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, baseURL+path, rdr)
	if err != nil {
		return nil, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if userID != "" {
		tok, err := sessions.Sign(userID)
		if err != nil {
			return nil, nil, err
		}
		req.AddCookie(sessions.BuildCookie(tok))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	return resp, data, err
}

func doServerJSON(
	t *testing.T,
	baseURL string,
	sessions *auth.SessionManager,
	method, path string,
	body any,
	userID string,
	headers map[string]string,
) (*http.Response, []byte) {
	t.Helper()
	resp, data, err := doServerJSONRaw(baseURL, sessions, method, path, body, userID, headers)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, path, err)
	}
	return resp, data
}

func (h *testHarness) sessionCookie(t *testing.T, userID string) *http.Cookie {
	t.Helper()
	return signTestSessionCookie(t, h.sessions, userID)
}

func (h *testHarness) doJSON(t *testing.T, method, path string, body any, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	return doTestJSON(t, h.router, "", method, path, body, cookie, nil)
}

func mustCreateGroup(t *testing.T, h *testHarness, name string, memberEmails []string, simplifyDebts bool, ownerID string) api.GroupDetailDTO {
	t.Helper()
	rec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
		"name":           name,
		"member_emails":  memberEmails,
		"simplify_debts": simplifyDebts,
	}, h.sessionCookie(t, ownerID))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create group %q = %d, want 201 (body=%s)", name, rec.Code, rec.Body.String())
	}
	var g api.GroupDetailDTO
	if err := json.NewDecoder(rec.Body).Decode(&g); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	return g
}

func mustCreateExpense(t *testing.T, h *testHarness, groupID, actorID string, payload map[string]any) api.ExpenseDetailDTO {
	t.Helper()
	rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", groupID), payload, h.sessionCookie(t, actorID))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create expense = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}
	var exp api.ExpenseDetailDTO
	if err := json.NewDecoder(rec.Body).Decode(&exp); err != nil {
		t.Fatalf("decode expense: %v", err)
	}
	return exp
}
