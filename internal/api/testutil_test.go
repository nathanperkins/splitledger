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
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/storage"
	"github.com/nathanperkins/splitledger/internal/testdb"
)

const testSessionSecret = "0123456789abcdef0123456789abcdef" //gitleaks:allow

// testRouterBase holds the shared SQLite, sqlc, session, storage, and router
// state for in-memory httptest.ResponseRecorder API test harnesses.
type testRouterBase struct {
	router   *chi.Mux
	db       *sql.DB
	queries  *sqlc.Queries
	sessions *auth.SessionManager
	store    *storage.LocalStorage
}

func newTestRouterBase(
	t *testing.T,
	env string,
	devAuth bool,
	configure func(sqlDB *sql.DB, queries *sqlc.Queries, deps *api.Deps),
) testRouterBase {
	t.Helper()

	sqlDB := testdb.Open(t)
	store := newTestLocalStorage(t)
	sessions := newTestSessionManager(t, env == "production")
	queries := sqlc.New(sqlDB)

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
	return testRouterBase{
		router:   r,
		db:       sqlDB,
		queries:  queries,
		sessions: sessions,
		store:    store,
	}
}

func (b *testRouterBase) sessionCookie(t *testing.T, userID string) *http.Cookie {
	t.Helper()
	return signTestSessionCookie(t, b.sessions, userID)
}

// testServerBase holds the shared SQLite, sqlc, session, and httptest.Server
// state for real-HTTP API test environments. Callers that register additional
// t.Cleanup hooks after newTestServerBase run before server.Close (LIFO).
type testServerBase struct {
	sqlDB    *sql.DB
	q        *sqlc.Queries
	sessions *auth.SessionManager
	server   *httptest.Server
}

func newTestServerBase(
	t *testing.T,
	configure func(sqlDB *sql.DB, queries *sqlc.Queries, deps *api.Deps),
) testServerBase {
	t.Helper()

	sqlDB := testdb.Open(t)
	q := sqlc.New(sqlDB)
	sessions := newTestSessionManager(t, false)

	deps := api.Deps{
		DB:       sqlDB,
		Queries:  q,
		Sessions: sessions,
		Env:      "test",
	}
	if configure != nil {
		configure(sqlDB, q, &deps)
	}

	router, _ := api.NewRouter(deps)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	return testServerBase{
		sqlDB:    sqlDB,
		q:        q,
		sessions: sessions,
		server:   srv,
	}
}

func (b *testServerBase) cookie(t *testing.T, userID string) *http.Cookie {
	t.Helper()
	return signTestSessionCookie(t, b.sessions, userID)
}

type testHarness struct {
	testRouterBase
	alex   sqlc.User
	sam    sqlc.User
	jordan sqlc.User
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

	var alex, sam, jordan sqlc.User
	base := newTestRouterBase(t, env, devAuth, func(sqlDB *sql.DB, queries *sqlc.Queries, deps *api.Deps) {
		now := db.NowRFC3339()
		alex = seedTestUser(t, queries, "u_alex", "alex@example.com", "Alex", now)
		sam = seedTestUser(t, queries, "u_sam", "sam@example.com", "Sam", now)
		jordan = seedTestUser(t, queries, "u_jordan", "jordan@example.com", "Jordan", now)
		if configure != nil {
			configure(sqlDB, queries, deps)
		}
	})

	return &testHarness{
		testRouterBase: base,
		alex:           alex,
		sam:            sam,
		jordan:         jordan,
	}
}

func newTestLocalStorageWithDir(t *testing.T) (*storage.LocalStorage, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := storage.NewLocalStorage(dir)
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, dir
}

func newTestLocalStorage(t *testing.T) *storage.LocalStorage {
	t.Helper()
	store, _ := newTestLocalStorageWithDir(t)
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
	return seedTestUserWithVenmo(t, queries, id, email, name, "", createdAt)
}

func seedTestUserWithVenmo(t *testing.T, queries *sqlc.Queries, id, email, name, venmoHandle, createdAt string) sqlc.User {
	t.Helper()
	u, err := queries.CreateUser(context.Background(), sqlc.CreateUserParams{
		ID: id, Email: email, Name: name, VenmoHandle: venmoHandle, CreatedAt: createdAt,
	})
	if err != nil {
		t.Fatalf("seed %s: %v", name, err)
	}
	return u
}

func seedTestStubUser(t *testing.T, queries *sqlc.Queries, id, email, name, createdAt string) sqlc.User {
	t.Helper()
	u, err := queries.CreateStubUser(context.Background(), sqlc.CreateStubUserParams{
		ID: id, Email: email, Name: name, CreatedAt: createdAt,
	})
	if err != nil {
		t.Fatalf("seed stub %s: %v", name, err)
	}
	return u
}

type testGroupMember struct {
	userID string
	role   string
}

func seedTestGroup(t *testing.T, queries *sqlc.Queries, id, name, icon, categoryIconsJSON, createdAt string, members ...testGroupMember) sqlc.Group {
	t.Helper()
	ctx := context.Background()
	group, err := queries.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID:                     id,
		Name:                   name,
		Icon:                   icon,
		DefaultSplitMode:       "equal",
		DefaultSplitConfigJson: "{}",
		SimplifyDebts:          1,
		CategoryIconsJson:      categoryIconsJSON,
		CreatedAt:              createdAt,
	})
	if err != nil {
		t.Fatalf("seed group %s: %v", name, err)
	}
	for _, m := range members {
		if err := queries.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
			GroupID:  group.ID,
			UserID:   m.userID,
			Role:     m.role,
			JoinedAt: createdAt,
		}); err != nil {
			t.Fatalf("add group member %s: %v", m.userID, err)
		}
	}
	return group
}

func seedTestPushSubscription(t *testing.T, queries *sqlc.Queries, id, userID, endpoint, p256dh, pushAuth, createdAt string) {
	t.Helper()
	if _, err := queries.UpsertPushSubscription(context.Background(), sqlc.UpsertPushSubscriptionParams{
		ID:        id,
		UserID:    userID,
		Endpoint:  endpoint,
		P256dh:    p256dh,
		Auth:      pushAuth,
		UserAgent: "test",
		CreatedAt: createdAt,
		UpdatedAt: createdAt,
	}); err != nil {
		t.Fatalf("seed push sub %s: %v", id, err)
	}
}

func assertPrivateNoStoreHeaders(t *testing.T, hdr http.Header, label string) {
	t.Helper()
	if got := hdr.Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("%s: Cache-Control = %q, want private, no-store", label, got)
	}
	hasVaryCookie := false
	for _, v := range hdr.Values("Vary") {
		for _, tok := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "Cookie") {
				hasVaryCookie = true
			}
		}
	}
	if !hasVaryCookie {
		t.Errorf("%s: Vary = %v, want Cookie", label, hdr.Values("Vary"))
	}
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
