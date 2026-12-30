package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/storage"
	"github.com/nathanperkins/splitledger/internal/testdb"
)

const internalTestSessionSecret = "0123456789abcdef0123456789abcdef" //gitleaks:allow

// internalAPITestBase holds shared SQLite, sqlc, session, router, and Alex/Sam
// fixtures for internal package-api test harnesses (MCP, OAuth, etc.).
type internalAPITestBase struct {
	router   *chi.Mux
	srvDB    *sql.DB
	queries  *sqlc.Queries
	sessions *auth.SessionManager
	alex     sqlc.User
	sam      sqlc.User
}

func newInternalAPITestBase(
	t *testing.T,
	env string,
	alexVenmo string,
	samVenmo string,
	configure func(sqlDB *sql.DB, queries *sqlc.Queries, deps *Deps),
) internalAPITestBase {
	t.Helper()
	ctx := context.Background()
	sqlDB := testdb.Open(t)
	queries := sqlc.New(sqlDB)
	alex := seedInternalTestUser(t, ctx, queries, "u_alex", "alex@example.com", "Alex", alexVenmo)
	sam := seedInternalTestUser(t, ctx, queries, "u_sam", "sam@example.com", "Sam", samVenmo)
	sessions := newInternalTestSessions(t, env == "production")

	deps := Deps{
		DB:       sqlDB,
		Queries:  queries,
		Sessions: sessions,
		Env:      env,
	}
	if configure != nil {
		configure(sqlDB, queries, &deps)
	}
	r, _ := NewRouter(deps)
	return internalAPITestBase{
		router:   r,
		srvDB:    sqlDB,
		queries:  queries,
		sessions: sessions,
		alex:     alex,
		sam:      sam,
	}
}

func (b *internalAPITestBase) sessionCookie(t *testing.T, userID string) *http.Cookie {
	t.Helper()
	return signInternalSessionCookie(t, b.sessions, userID)
}

func newInternalTestStorage(t *testing.T) (*storage.LocalStorage, string) {
	t.Helper()
	rootDir := t.TempDir()
	store, err := storage.NewLocalStorage(rootDir)
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, rootDir
}

func newInternalTestSessions(t *testing.T, secure bool) *auth.SessionManager {
	t.Helper()
	sessions, err := auth.NewSessionManager([]byte(internalTestSessionSecret), secure)
	if err != nil {
		t.Fatalf("new session manager: %v", err)
	}
	return sessions
}

func seedInternalTestUser(t *testing.T, ctx context.Context, queries *sqlc.Queries, id, email, name, venmoHandle string) sqlc.User {
	t.Helper()
	u, err := queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID:          id,
		Email:       email,
		Name:        name,
		VenmoHandle: venmoHandle,
		CreatedAt:   db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create user %s: %v", name, err)
	}
	return u
}

func signInternalSessionCookie(t *testing.T, sessions *auth.SessionManager, userID string) *http.Cookie {
	t.Helper()
	tok, err := sessions.Sign(userID)
	if err != nil {
		t.Fatalf("sign session: %v", err)
	}
	return sessions.BuildCookie(tok)
}

func doInternalJSON(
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
			t.Fatalf("marshal %s %s body: %v", method, path, err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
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

func newInternalTestServer(t *testing.T) (*httptest.Server, *sql.DB, *sqlc.Queries, *auth.SessionManager) {
	t.Helper()
	sqlDB := testdb.Open(t)
	q := sqlc.New(sqlDB)
	sessions := newInternalTestSessions(t, false)
	router, _ := NewRouter(Deps{
		DB:       sqlDB,
		Queries:  q,
		Sessions: sessions,
		Env:      "test",
		DevAuth:  true,
	})
	ts := httptest.NewServer(router)
	t.Cleanup(ts.Close)
	return ts, sqlDB, q, sessions
}

func doInternalServerJSON(
	t *testing.T,
	baseURL string,
	sessions *auth.SessionManager,
	userID, method, path string,
	body any,
) (*http.Response, []byte) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("marshal: %v", err)
		}
	}
	req, err := http.NewRequest(method, baseURL+path, &buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if userID != "" {
		req.AddCookie(signInternalSessionCookie(t, sessions, userID))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do %s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out bytes.Buffer
	if _, err := out.ReadFrom(resp.Body); err != nil {
		t.Fatalf("read response %s %s: %v", method, path, err)
	}
	return resp, out.Bytes()
}
