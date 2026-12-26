package api_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/storage"
)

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

func newTestHarness(t *testing.T, env string, devAuth bool, oauth auth.OAuthConfig) *testHarness {
	t.Helper()
	ctx := context.Background()

	sqlDB := api.OpenTestDB(t)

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
	jordan, err := queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_jordan", Email: "jordan@example.com", Name: "Jordan", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed jordan: %v", err)
	}

	r, _ := api.NewRouter(api.Deps{
		DB:       sqlDB,
		Queries:  queries,
		Sessions: sessions,
		OAuth:    oauth,
		Storage:  store,
		Env:      env,
		DevAuth:  devAuth,
	})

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

func (h *testHarness) sessionCookie(t *testing.T, userID string) *http.Cookie {
	t.Helper()
	token, err := h.sessions.Sign(userID)
	if err != nil {
		t.Fatalf("sign session: %v", err)
	}
	return h.sessions.BuildCookie(token)
}

func (h *testHarness) doJSON(t *testing.T, method, path string, body any, cookie *http.Cookie) *httptest.ResponseRecorder {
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
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func TestGoogleOAuthCallbackSetsSecureCookieAndLinksVerifiedUser(t *testing.T) {
	oauthCfg := auth.OAuthConfig{
		ClientID:     "client-id",
		ClientSecret: "client-secret",
		RedirectURL:  "http://localhost:8080/api/auth/google/callback",
		ExchangeAndVerify: func(_ context.Context, code string) (auth.GoogleIdentity, error) {
			switch code {
			case "valid-code":
				return auth.GoogleIdentity{
					Sub:           "google-sub-alex",
					Email:         "Alex@Example.com",
					Name:          "Alex M",
					AvatarURL:     "https://example.com/alex.png",
					EmailVerified: true,
				}, nil
			case "unverified-code":
				return auth.GoogleIdentity{
					Sub:           "google-sub-evil",
					Email:         "alex@example.com",
					EmailVerified: false,
				}, nil
			default:
				return auth.GoogleIdentity{}, auth.ErrOAuthUpstream
			}
		},
	}

	h := newTestHarness(t, "development", true, oauthCfg)

	// Login redirects to Google and sets state cookie.
	loginRec := h.doJSON(t, http.MethodGet, "/api/auth/google/login", nil, nil)
	if loginRec.Code != http.StatusFound {
		t.Fatalf("login status = %d, want 302", loginRec.Code)
	}
	var stateCookie *http.Cookie
	for _, c := range loginRec.Result().Cookies() {
		if c.Name == auth.OAuthStateCookieName {
			stateCookie = c
		}
	}
	if stateCookie == nil {
		t.Fatal("expected OAuth state cookie from login")
	}

	// Invalid state -> 400.
	badStateReq := httptest.NewRequest(http.MethodGet, "/api/auth/google/callback?state=wrong&code=valid-code", nil)
	badStateReq.AddCookie(stateCookie)
	badStateRec := httptest.NewRecorder()
	h.router.ServeHTTP(badStateRec, badStateReq)
	if badStateRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid state status = %d, want 400", badStateRec.Code)
	}

	// Unverified email -> 401 and must NOT link account.
	unverifiedReq := httptest.NewRequest(http.MethodGet, "/api/auth/google/callback?state="+stateCookie.Value+"&code=unverified-code", nil)
	unverifiedReq.AddCookie(stateCookie)
	unverifiedRec := httptest.NewRecorder()
	h.router.ServeHTTP(unverifiedRec, unverifiedReq)
	if unverifiedRec.Code != http.StatusUnauthorized {
		t.Fatalf("unverified email status = %d, want 401", unverifiedRec.Code)
	}

	// Valid state + code -> 302 / + HttpOnly SameSite=Lax session cookie + links existing user.
	cbReq := httptest.NewRequest(http.MethodGet, "/api/auth/google/callback?state="+stateCookie.Value+"&code=valid-code", nil)
	cbReq.AddCookie(stateCookie)
	cbRec := httptest.NewRecorder()
	h.router.ServeHTTP(cbRec, cbReq)
	if cbRec.Code != http.StatusFound {
		t.Fatalf("callback status = %d, want 302 (body=%s)", cbRec.Code, cbRec.Body.String())
	}
	if loc := cbRec.Header().Get("Location"); loc != "/" {
		t.Fatalf("redirect Location = %q, want /", loc)
	}

	var sessionCookie *http.Cookie
	for _, c := range cbRec.Result().Cookies() {
		if c.Name == auth.SessionCookieName {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatal("expected session cookie on OAuth callback")
	}
	if !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("expected HttpOnly + SameSite=Lax cookie, got %+v", sessionCookie)
	}

	meRec := h.doJSON(t, http.MethodGet, "/api/auth/me", nil, sessionCookie)
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/me status = %d, want 200", meRec.Code)
	}
	var me api.UserDTO
	if err := json.NewDecoder(meRec.Body).Decode(&me); err != nil {
		t.Fatalf("decode me: %v", err)
	}
	if me.ID != h.alex.ID {
		t.Fatalf("expected existing Alex account to be linked, got %+v", me)
	}
}

func TestGoogleOAuthAllowedEmails(t *testing.T) {
	newOAuthHarness := func(t *testing.T, allowed []string) *testHarness {
		t.Helper()
		sqlDB := api.OpenTestDB(t)

		store, err := storage.NewLocalStorage(t.TempDir())
		if err != nil {
			t.Fatalf("open storage: %v", err)
		}
		t.Cleanup(func() { _ = store.Close() })

		sessions, err := auth.NewSessionManager([]byte("0123456789abcdef0123456789abcdef"), false)
		if err != nil {
			t.Fatalf("new session manager: %v", err)
		}
		queries := sqlc.New(sqlDB)
		oauthCfg := auth.OAuthConfig{
			ClientID:     "client-id",
			ClientSecret: "client-secret",
			RedirectURL:  "http://localhost:8080/api/auth/google/callback",
			ExchangeAndVerify: func(_ context.Context, code string) (auth.GoogleIdentity, error) {
				switch code {
				case "stranger":
					return auth.GoogleIdentity{
						Sub:           "sub-stranger",
						Email:         "stranger@example.com",
						Name:          "Stranger",
						EmailVerified: true,
					}, nil
				case "allowed-mixed":
					return auth.GoogleIdentity{
						Sub:           "sub-alex",
						Email:         "Alex@Example.com",
						Name:          "Alex",
						EmailVerified: true,
					}, nil
				default:
					return auth.GoogleIdentity{}, auth.ErrOAuthUpstream
				}
			},
		}
		r, _ := api.NewRouter(api.Deps{
			DB:            sqlDB,
			Queries:       queries,
			Sessions:      sessions,
			OAuth:         oauthCfg,
			AllowedEmails: allowed,
			Storage:       store,
			Env:           "development",
		})
		return &testHarness{router: r, db: sqlDB, queries: queries, sessions: sessions, store: store}
	}

	t.Run("rejects unlisted email without creating user or cookie", func(t *testing.T) {
		h := newOAuthHarness(t, []string{"  ALEX@example.com ", "sam@example.com"})
		loginRec := h.doJSON(t, http.MethodGet, "/api/auth/google/login", nil, nil)
		var stateCookie *http.Cookie
		for _, c := range loginRec.Result().Cookies() {
			if c.Name == auth.OAuthStateCookieName {
				stateCookie = c
			}
		}
		if stateCookie == nil {
			t.Fatal("missing state cookie")
		}

		cbReq := httptest.NewRequest(http.MethodGet, "/api/auth/google/callback?state="+stateCookie.Value+"&code=stranger", nil)
		cbReq.AddCookie(stateCookie)
		cbRec := httptest.NewRecorder()
		h.router.ServeHTTP(cbRec, cbReq)
		if cbRec.Code != http.StatusForbidden {
			t.Fatalf("callback status = %d, want 403 (body=%s)", cbRec.Code, cbRec.Body.String())
		}
		for _, c := range cbRec.Result().Cookies() {
			if c.Name == auth.SessionCookieName {
				t.Fatalf("unexpected session cookie set: %+v", c)
			}
		}
		if _, err := h.queries.GetUserByEmail(context.Background(), "stranger@example.com"); err != sql.ErrNoRows {
			t.Fatalf("expected no user row for stranger@example.com, got err=%v", err)
		}
	})

	t.Run("allows listed email case-insensitively", func(t *testing.T) {
		h := newOAuthHarness(t, []string{"  ALEX@example.com ", "sam@example.com"})
		loginRec := h.doJSON(t, http.MethodGet, "/api/auth/google/login", nil, nil)
		var stateCookie *http.Cookie
		for _, c := range loginRec.Result().Cookies() {
			if c.Name == auth.OAuthStateCookieName {
				stateCookie = c
			}
		}
		if stateCookie == nil {
			t.Fatal("missing state cookie")
		}
		cbReq := httptest.NewRequest(http.MethodGet, "/api/auth/google/callback?state="+stateCookie.Value+"&code=allowed-mixed", nil)
		cbReq.AddCookie(stateCookie)
		cbRec := httptest.NewRecorder()
		h.router.ServeHTTP(cbRec, cbReq)
		if cbRec.Code != http.StatusFound {
			t.Fatalf("callback status = %d, want 302 (body=%s)", cbRec.Code, cbRec.Body.String())
		}
		var gotSession bool
		for _, c := range cbRec.Result().Cookies() {
			if c.Name == auth.SessionCookieName && c.Value != "" {
				gotSession = true
			}
		}
		if !gotSession {
			t.Fatal("expected session cookie for allowed email")
		}
	})

	t.Run("rejects unlisted existing user without linking google_sub", func(t *testing.T) {
		h := newOAuthHarness(t, []string{"alex@example.com"})
		_, err := h.queries.CreateUser(context.Background(), sqlc.CreateUserParams{
			ID: "u_existing_stranger", Email: "stranger@example.com", Name: "Stranger", CreatedAt: db.NowRFC3339(),
		})
		if err != nil {
			t.Fatalf("seed stranger: %v", err)
		}
		loginRec := h.doJSON(t, http.MethodGet, "/api/auth/google/login", nil, nil)
		var stateCookie *http.Cookie
		for _, c := range loginRec.Result().Cookies() {
			if c.Name == auth.OAuthStateCookieName {
				stateCookie = c
			}
		}
		if stateCookie == nil {
			t.Fatal("missing state cookie")
		}
		cbReq := httptest.NewRequest(http.MethodGet, "/api/auth/google/callback?state="+stateCookie.Value+"&code=stranger", nil)
		cbReq.AddCookie(stateCookie)
		cbRec := httptest.NewRecorder()
		h.router.ServeHTTP(cbRec, cbReq)
		if cbRec.Code != http.StatusForbidden {
			t.Fatalf("callback status = %d, want 403", cbRec.Code)
		}
		u, err := h.queries.GetUserByEmail(context.Background(), "stranger@example.com")
		if err != nil {
			t.Fatalf("get stranger: %v", err)
		}
		if u.GoogleSub.Valid {
			t.Fatalf("expected google_sub to remain unlinked, got %+v", u.GoogleSub)
		}
	})

	t.Run("empty allowlist permits verified Google users", func(t *testing.T) {
		h := newOAuthHarness(t, nil)
		loginRec := h.doJSON(t, http.MethodGet, "/api/auth/google/login", nil, nil)
		var stateCookie *http.Cookie
		for _, c := range loginRec.Result().Cookies() {
			if c.Name == auth.OAuthStateCookieName {
				stateCookie = c
			}
		}
		if stateCookie == nil {
			t.Fatal("missing state cookie")
		}
		cbReq := httptest.NewRequest(http.MethodGet, "/api/auth/google/callback?state="+stateCookie.Value+"&code=stranger", nil)
		cbReq.AddCookie(stateCookie)
		cbRec := httptest.NewRecorder()
		h.router.ServeHTTP(cbRec, cbReq)
		if cbRec.Code != http.StatusFound {
			t.Fatalf("callback status = %d, want 302", cbRec.Code)
		}
	})
}

func TestDevSwitchHardDisabledInProduction(t *testing.T) {
	h := newTestHarness(t, "production", true, auth.OAuthConfig{})

	rec := h.doJSON(t, http.MethodPost, "/api/auth/dev-switch", map[string]string{
		"email": "alex@example.com",
	}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST /api/auth/dev-switch in prod = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
	}

	listRec := h.doJSON(t, http.MethodGet, "/api/auth/dev-users", nil, nil)
	if listRec.Code != http.StatusForbidden {
		t.Fatalf("GET /api/auth/dev-users in prod = %d, want 403", listRec.Code)
	}
}

func TestGroupAuthorizationAndDefaultSplitValidation(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})

	// Unauthenticated requests return 401.
	if rec := h.doJSON(t, http.MethodGet, "/api/groups", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /api/groups = %d, want 401", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/auth/me", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /api/auth/me = %d, want 401", rec.Code)
	}

	alexCookie := h.sessionCookie(t, h.alex.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	// Invalid default split config rejected.
	badGroupRec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
		"name":               "Household",
		"member_ids":         []string{h.sam.ID},
		"default_split_mode": "percent",
		"default_split_config": map[string]any{
			"percents": map[string]float64{
				h.alex.ID: 70,
				h.sam.ID:  20,
			},
		},
	}, alexCookie)
	if badGroupRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid default split create = %d, want 422 (body=%s)", badGroupRec.Code, badGroupRec.Body.String())
	}

	// Create valid Household group with Alex + Sam.
	createRec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
		"name":               "Household",
		"icon":               "🏠",
		"member_emails":      []string{"SAM@example.com"},
		"default_split_mode": "equal",
	}, alexCookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/groups = %d, want 201 (body=%s)", createRec.Code, createRec.Body.String())
	}
	var created api.GroupDetailDTO
	if err := json.NewDecoder(createRec.Body).Decode(&created); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	if len(created.Members) != 2 {
		t.Fatalf("members count = %d, want 2", len(created.Members))
	}

	// Non-member Jordan gets 403 on all group endpoints.
	if rec := h.doJSON(t, http.MethodGet, "/api/groups/"+created.ID, nil, jordanCookie); rec.Code != http.StatusForbidden {
		t.Fatalf("Jordan GET group = %d, want 403", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPatch, "/api/groups/"+created.ID+"/default-split", map[string]any{
		"default_split_mode":   "equal",
		"default_split_config": map[string]any{},
	}, jordanCookie); rec.Code != http.StatusForbidden {
		t.Fatalf("Jordan PATCH default-split = %d, want 403", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/groups/"+created.ID+"/members", map[string]any{
		"email": "jordan@example.com",
	}, jordanCookie); rec.Code != http.StatusForbidden {
		t.Fatalf("Jordan POST members = %d, want 403", rec.Code)
	}

	// Member Alex can update default split to 60/40 percent.
	patchRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+created.ID+"/default-split", map[string]any{
		"default_split_mode": "percent",
		"default_split_config": map[string]any{
			"percents": map[string]float64{
				h.alex.ID: 60,
				h.sam.ID:  40,
			},
		},
	}, alexCookie)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH default-split = %d, want 200 (body=%s)", patchRec.Code, patchRec.Body.String())
	}
	var updated api.GroupDetailDTO
	if err := json.NewDecoder(patchRec.Body).Decode(&updated); err != nil {
		t.Fatalf("decode updated group: %v", err)
	}
	if updated.DefaultSplitMode != "percent" || updated.DefaultSplitConfig.Percents[h.alex.ID] != 60 {
		t.Fatalf("unexpected updated default split: %+v", updated)
	}

	// Member Alex can add Jordan; duplicate returns 409.
	addRec := h.doJSON(t, http.MethodPost, "/api/groups/"+created.ID+"/members", map[string]any{
		"email": "jordan@example.com",
	}, alexCookie)
	if addRec.Code != http.StatusOK {
		t.Fatalf("POST members = %d, want 200 (body=%s)", addRec.Code, addRec.Body.String())
	}
	dupRec := h.doJSON(t, http.MethodPost, "/api/groups/"+created.ID+"/members", map[string]any{
		"user_id": h.jordan.ID,
	}, alexCookie)
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("duplicate POST members = %d, want 409", dupRec.Code)
	}
}

func TestAttachmentSecurityAndDelivery(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	now := db.NowRFC3339()

	// Seed Household with Alex & Sam and attach local://abc123.jpg.
	group, err := h.queries.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID: "g_house", Name: "Household", DefaultSplitMode: "equal", DefaultSplitConfigJson: "{}", SimplifyDebts: 1, CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	for _, uid := range []string{h.alex.ID, h.sam.ID} {
		if err := h.queries.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
			GroupID: group.ID, UserID: uid, Role: "member", JoinedAt: now,
		}); err != nil {
			t.Fatalf("add member: %v", err)
		}
	}

	imgBytes := []byte("\xff\xd8\xff\xe0fake-jpeg")
	uri, err := h.store.Put(ctx, "abc123.jpg", imgBytes)
	if err != nil {
		t.Fatalf("put attachment: %v", err)
	}
	if _, err := h.db.ExecContext(ctx, `
		INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, paid_by_user_id, split_mode, receipt_uri, created_by, created_at, updated_at)
		VALUES ('e_rcpt', ?, 'Receipt', '2026-12-01', 2500, ?, 'equal', ?, ?, ?, ?)
	`, group.ID, h.alex.ID, uri, h.alex.ID, now, now); err != nil {
		t.Fatalf("insert expense with receipt: %v", err)
	}

	alexCookie := h.sessionCookie(t, h.alex.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	// Path traversal blocked (400 or 404).
	traversalRec := h.doJSON(t, http.MethodGet, "/api/attachments/..%2F..%2Fetc%2Fpasswd", nil, nil)
	if traversalRec.Code != http.StatusBadRequest && traversalRec.Code != http.StatusNotFound {
		t.Fatalf("traversal status = %d, want 400 or 404", traversalRec.Code)
	}
	traversalAuthRec := h.doJSON(t, http.MethodGet, "/api/attachments/..%2F..%2Fetc%2Fpasswd", nil, alexCookie)
	if traversalAuthRec.Code != http.StatusBadRequest && traversalAuthRec.Code != http.StatusNotFound {
		t.Fatalf("authenticated traversal status = %d, want 400 or 404", traversalAuthRec.Code)
	}

	// Unauthenticated valid ID -> 401.
	if rec := h.doJSON(t, http.MethodGet, "/api/attachments/abc123.jpg", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth valid attachment = %d, want 401", rec.Code)
	}

	// Non-member Jordan -> 403.
	if rec := h.doJSON(t, http.MethodGet, "/api/attachments/abc123.jpg", nil, jordanCookie); rec.Code != http.StatusForbidden {
		t.Fatalf("Jordan attachment = %d, want 403", rec.Code)
	}

	// Member Alex -> 200 with nosniff + image/jpeg.
	okRec := h.doJSON(t, http.MethodGet, "/api/attachments/abc123.jpg", nil, alexCookie)
	if okRec.Code != http.StatusOK {
		t.Fatalf("Alex attachment = %d, want 200 (body=%s)", okRec.Code, okRec.Body.String())
	}
	if ct := okRec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("Content-Type = %q, want image/jpeg", ct)
	}
	if nosniff := okRec.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", nosniff)
	}
	if !bytes.Equal(okRec.Body.Bytes(), imgBytes) {
		t.Fatalf("unexpected attachment body bytes")
	}
}

func TestProfileUpdateVenmoValidationAndLogout(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})

	// Dev switch succeeds in dev.
	swRec := h.doJSON(t, http.MethodPost, "/api/auth/dev-switch", map[string]string{
		"email": "alex@example.com",
	}, nil)
	if swRec.Code != http.StatusOK {
		t.Fatalf("dev-switch status = %d, want 200", swRec.Code)
	}
	var sessionCookie *http.Cookie
	for _, c := range swRec.Result().Cookies() {
		if c.Name == auth.SessionCookieName {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatal("expected session cookie from dev-switch")
	}

	// Invalid Venmo handle rejected.
	badVenmo := h.doJSON(t, http.MethodPatch, "/api/auth/me", map[string]string{
		"venmo_handle": "bad handle!",
	}, sessionCookie)
	if badVenmo.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad venmo handle status = %d, want 422", badVenmo.Code)
	}

	// Valid profile update strips @ and saves name.
	okPatch := h.doJSON(t, http.MethodPatch, "/api/auth/me", map[string]string{
		"name":         "Alex Mercer",
		"venmo_handle": "@alex-mercer",
	}, sessionCookie)
	if okPatch.Code != http.StatusOK {
		t.Fatalf("PATCH /api/auth/me = %d, want 200 (body=%s)", okPatch.Code, okPatch.Body.String())
	}
	var me api.UserDTO
	if err := json.NewDecoder(okPatch.Body).Decode(&me); err != nil {
		t.Fatalf("decode me: %v", err)
	}
	if me.Name != "Alex Mercer" || me.VenmoHandle != "alex-mercer" {
		t.Fatalf("unexpected updated user: %+v", me)
	}

	// Empty venmo_handle clears it.
	clearPatch := h.doJSON(t, http.MethodPatch, "/api/auth/me", map[string]string{
		"venmo_handle": "",
	}, sessionCookie)
	if clearPatch.Code != http.StatusOK {
		t.Fatalf("clear venmo PATCH = %d, want 200", clearPatch.Code)
	}
	if err := json.NewDecoder(clearPatch.Body).Decode(&me); err != nil {
		t.Fatalf("decode cleared me: %v", err)
	}
	if me.VenmoHandle != "" {
		t.Fatalf("expected cleared venmo_handle, got %q", me.VenmoHandle)
	}

	// Logout clears session cookie.
	logoutRec := h.doJSON(t, http.MethodPost, "/api/auth/logout", nil, sessionCookie)
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("logout status = %d, want 200", logoutRec.Code)
	}
	setCookie := logoutRec.Header().Get("Set-Cookie")
	if !strings.Contains(setCookie, "Max-Age=0") {
		t.Fatalf("expected clearing Set-Cookie header, got %q", setCookie)
	}
}

func TestDevAuthEnvNormalizationAndFailClosed(t *testing.T) {
	envs := []struct {
		name    string
		env     string
		devAuth bool
	}{
		{"uppercase PRODUCTION", "PRODUCTION", true},
		{"padded production", " production ", true},
		{"staging with devAuth true", "staging", true},
		{"development with devAuth false", "development", false},
	}
	for _, tc := range envs {
		t.Run(tc.name, func(t *testing.T) {
			h := newTestHarness(t, tc.env, tc.devAuth, auth.OAuthConfig{})
			sw := h.doJSON(t, http.MethodPost, "/api/auth/dev-switch", map[string]string{"email": "alex@example.com"}, nil)
			if sw.Code != http.StatusForbidden {
				t.Fatalf("dev-switch status = %d, want 403", sw.Code)
			}
			list := h.doJSON(t, http.MethodGet, "/api/auth/dev-users", nil, nil)
			if list.Code != http.StatusForbidden {
				t.Fatalf("dev-users status = %d, want 403", list.Code)
			}
		})
	}
}

func TestGoogleOAuthLinkConflictReturns409(t *testing.T) {
	oauthCfg := auth.OAuthConfig{
		ClientID:     "client-id",
		ClientSecret: "client-secret",
		RedirectURL:  "http://localhost:8080/api/auth/google/callback",
		ExchangeAndVerify: func(_ context.Context, _ string) (auth.GoogleIdentity, error) {
			return auth.GoogleIdentity{
				Sub:           "google-sub-other",
				Email:         "alex@example.com",
				Name:          "Other Alex",
				EmailVerified: true,
			}, nil
		},
	}
	h := newTestHarness(t, "development", true, oauthCfg)
	if _, err := h.queries.UpdateUserGoogleLink(context.Background(), sqlc.UpdateUserGoogleLinkParams{
		GoogleSub: sql.NullString{String: "google-sub-original", Valid: true},
		ID:        h.alex.ID,
	}); err != nil {
		t.Fatalf("pre-link alex: %v", err)
	}

	loginRec := h.doJSON(t, http.MethodGet, "/api/auth/google/login", nil, nil)
	var stateCookie *http.Cookie
	for _, c := range loginRec.Result().Cookies() {
		if c.Name == auth.OAuthStateCookieName {
			stateCookie = c
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/api/auth/google/callback?state="+stateCookie.Value+"&code=any", nil)
	req.AddCookie(stateCookie)
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("conflict callback status = %d, want 409 (body=%s)", rec.Code, rec.Body.String())
	}
}

func TestDefaultSplitConfigStripsStaleFields(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)

	createRec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
		"name":               "Sanitized",
		"member_ids":         []string{h.sam.ID},
		"default_split_mode": "percent",
		"default_split_config": map[string]any{
			"participants": []string{h.alex.ID},
			"percents": map[string]float64{
				h.alex.ID: 60,
				h.sam.ID:  40,
			},
			"shares": map[string]float64{
				h.alex.ID: 3,
				h.sam.ID:  1,
			},
		},
	}, alexCookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create group status = %d, want 201 (body=%s)", createRec.Code, createRec.Body.String())
	}
	var created api.GroupDetailDTO
	if err := json.NewDecoder(createRec.Body).Decode(&created); err != nil {
		t.Fatalf("decode created group: %v", err)
	}
	if len(created.DefaultSplitConfig.Participants) != 0 || len(created.DefaultSplitConfig.Shares) != 0 {
		t.Fatalf("expected stale fields to be stripped, got %+v", created.DefaultSplitConfig)
	}
	if created.DefaultSplitConfig.Percents[h.alex.ID] != 60 || created.DefaultSplitConfig.Percents[h.sam.ID] != 40 {
		t.Fatalf("expected percents preserved, got %+v", created.DefaultSplitConfig)
	}
}

func TestAttachmentPDFHeadersAndSoftDeletedReturns404(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	now := db.NowRFC3339()

	group, err := h.queries.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID: "g_docs", Name: "Docs", DefaultSplitMode: "equal", DefaultSplitConfigJson: "{}", SimplifyDebts: 1, CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	if err := h.queries.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
		GroupID: group.ID, UserID: h.alex.ID, Role: "owner", JoinedAt: now,
	}); err != nil {
		t.Fatalf("add member: %v", err)
	}

	pdfURI, err := h.store.Put(ctx, "receipt1.pdf", []byte("%PDF-1.4"))
	if err != nil {
		t.Fatalf("put pdf: %v", err)
	}
	if _, err := h.db.ExecContext(ctx, `
		INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, paid_by_user_id, split_mode, receipt_uri, created_by, created_at, updated_at)
		VALUES ('e_pdf', ?, 'PDF Receipt', '2026-12-01', 1500, ?, 'equal', ?, ?, ?, ?)
	`, group.ID, h.alex.ID, pdfURI, h.alex.ID, now, now); err != nil {
		t.Fatalf("insert pdf expense: %v", err)
	}

	delURI, err := h.store.Put(ctx, "deleted1.jpg", []byte("deleted"))
	if err != nil {
		t.Fatalf("put deleted attachment: %v", err)
	}
	if _, err := h.db.ExecContext(ctx, `
		INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, paid_by_user_id, split_mode, receipt_uri, deleted_at, created_by, created_at, updated_at)
		VALUES ('e_del', ?, 'Deleted', '2026-12-01', 1500, ?, 'equal', ?, ?, ?, ?, ?)
	`, group.ID, h.alex.ID, delURI, now, h.alex.ID, now, now); err != nil {
		t.Fatalf("insert deleted expense: %v", err)
	}

	alexCookie := h.sessionCookie(t, h.alex.ID)

	pdfRec := h.doJSON(t, http.MethodGet, "/api/attachments/receipt1.pdf", nil, alexCookie)
	if pdfRec.Code != http.StatusOK {
		t.Fatalf("PDF attachment status = %d, want 200", pdfRec.Code)
	}
	if got := pdfRec.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
		t.Fatalf("CSP = %q, want default-src 'none'; sandbox", got)
	}
	if got := pdfRec.Header().Get("Content-Disposition"); got != `attachment; filename="receipt1.pdf"` {
		t.Fatalf("Content-Disposition = %q, want attachment; filename=\"receipt1.pdf\"", got)
	}

	delRec := h.doJSON(t, http.MethodGet, "/api/attachments/deleted1.jpg", nil, alexCookie)
	if delRec.Code != http.StatusNotFound {
		t.Fatalf("soft-deleted attachment status = %d, want 404", delRec.Code)
	}
}

func TestCSRFOriginAndSecurityHeadersMiddleware(t *testing.T) {
	h := newTestHarness(t, "production", false, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)

	// Baseline + HSTS headers set in production.
	getReq := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	getRec := httptest.NewRecorder()
	h.router.ServeHTTP(getRec, getReq)
	if getRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("missing X-Content-Type-Options header")
	}
	if getRec.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("missing X-Frame-Options header")
	}
	if getRec.Header().Get("Referrer-Policy") != "strict-origin-when-cross-origin" {
		t.Errorf("missing Referrer-Policy header")
	}
	if !strings.Contains(getRec.Header().Get("Strict-Transport-Security"), "max-age=") {
		t.Errorf("missing HSTS header in production")
	}

	// Cross-origin Origin rejected with 403 on POST/PATCH.
	postReq := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	postReq.Host = "splitledger.app"
	postReq.Header.Set("Origin", "https://evil.example")
	postReq.AddCookie(alexCookie)
	postRec := httptest.NewRecorder()
	h.router.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST status = %d, want 403", postRec.Code)
	}

	patchReq := httptest.NewRequest(http.MethodPatch, "/api/auth/me", strings.NewReader(`{"name":"Evil"}`))
	patchReq.Host = "splitledger.app"
	patchReq.Header.Set("Content-Type", "application/json")
	patchReq.Header.Set("Sec-Fetch-Site", "cross-site")
	patchReq.AddCookie(alexCookie)
	patchRec := httptest.NewRecorder()
	h.router.ServeHTTP(patchRec, patchReq)
	if patchRec.Code != http.StatusForbidden {
		t.Fatalf("cross-site PATCH status = %d, want 403", patchRec.Code)
	}
}

func TestGetAuthSession(t *testing.T) {
	t.Run("dev unauthenticated and authenticated", func(t *testing.T) {
		h := newTestHarness(t, "development", true, auth.OAuthConfig{})

		rec := h.doJSON(t, http.MethodGet, "/api/auth/session", nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("unauth session status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
			t.Errorf("Cache-Control = %q, want private, no-store", got)
		}
		if !strings.Contains(strings.Join(rec.Header().Values("Vary"), ","), "Cookie") {
			t.Errorf("Vary = %v, want Cookie", rec.Header().Values("Vary"))
		}
		var body struct {
			Authenticated  bool         `json:"authenticated"`
			User           *api.UserDTO `json:"user"`
			DevAuthEnabled bool         `json:"dev_auth_enabled"`
			OAuthEnabled   bool         `json:"oauth_enabled"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode session: %v", err)
		}
		if body.Authenticated || body.User != nil {
			t.Errorf("unauth body = %+v, want authenticated=false user=nil", body)
		}
		if !body.DevAuthEnabled || body.OAuthEnabled {
			t.Errorf("unexpected flags: %+v", body)
		}

		alexCookie := h.sessionCookie(t, h.alex.ID)
		authRec := h.doJSON(t, http.MethodGet, "/api/auth/session", nil, alexCookie)
		if authRec.Code != http.StatusOK {
			t.Fatalf("auth session status = %d, want 200", authRec.Code)
		}
		var authBody struct {
			Authenticated bool         `json:"authenticated"`
			User          *api.UserDTO `json:"user"`
		}
		if err := json.Unmarshal(authRec.Body.Bytes(), &authBody); err != nil {
			t.Fatalf("decode auth session: %v", err)
		}
		if !authBody.Authenticated || authBody.User == nil || authBody.User.ID != h.alex.ID {
			t.Errorf("auth body = %+v, want Alex authenticated", authBody)
		}
	})

	t.Run("production with oauth configured", func(t *testing.T) {
		h := newTestHarness(t, "production", true, auth.OAuthConfig{
			ClientID:     "client-id",
			ClientSecret: "client-secret",
			RedirectURL:  "https://splitledger.app/api/auth/google/callback",
		})
		rec := h.doJSON(t, http.MethodGet, "/api/auth/session", nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("prod session status = %d, want 200", rec.Code)
		}
		var body struct {
			Authenticated  bool `json:"authenticated"`
			DevAuthEnabled bool `json:"dev_auth_enabled"`
			OAuthEnabled   bool `json:"oauth_enabled"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode prod session: %v", err)
		}
		if body.DevAuthEnabled {
			t.Errorf("expected dev_auth_enabled=false in production")
		}
		if !body.OAuthEnabled {
			t.Errorf("expected oauth_enabled=true when OAuth configured")
		}

		// Also verify cache headers on /api/auth/me (401) and /api/auth/dev-users (403).
		for _, path := range []string{"/api/auth/me", "/api/auth/dev-users"} {
			r := h.doJSON(t, http.MethodGet, path, nil, nil)
			if got := r.Header().Get("Cache-Control"); got != "private, no-store" {
				t.Errorf("%s Cache-Control = %q, want private, no-store", path, got)
			}
			if !strings.Contains(strings.Join(r.Header().Values("Vary"), ","), "Cookie") {
				t.Errorf("%s Vary = %v, want Cookie", path, r.Header().Values("Vary"))
			}
		}
	})
}

func TestUpdateGroupDetailsAndActivityLog(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	createRec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
		"name":               "Household",
		"icon":               "🏠",
		"simplify_debts":     true,
		"member_ids":         []string{h.sam.ID},
		"default_split_mode": "equal",
	}, alexCookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/groups = %d, want 201 (body=%s)", createRec.Code, createRec.Body.String())
	}
	var created api.GroupDetailDTO
	if err := json.NewDecoder(createRec.Body).Decode(&created); err != nil {
		t.Fatalf("decode created group: %v", err)
	}

	// Unauthenticated -> 401, non-member -> 403, missing -> 404.
	if rec := h.doJSON(t, http.MethodPatch, "/api/groups/"+created.ID, map[string]any{"name": "X"}, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth PATCH group = %d, want 401", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPatch, "/api/groups/"+created.ID, map[string]any{"name": "Hijacked"}, jordanCookie); rec.Code != http.StatusForbidden {
		t.Fatalf("non-member PATCH group = %d, want 403", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPatch, "/api/groups/g_missing", map[string]any{"name": "Nope"}, alexCookie); rec.Code != http.StatusNotFound {
		t.Fatalf("missing PATCH group = %d, want 404", rec.Code)
	}

	// Validation: empty, whitespace-only, and control char names return 422.
	for _, tc := range []struct {
		label string
		body  map[string]any
	}{
		{"empty name", map[string]any{"name": ""}},
		{"whitespace name", map[string]any{"name": "   \t  "}},
		{"control char name", map[string]any{"name": "Bad\nName"}},
		{"control char icon", map[string]any{"icon": "🏠\x00"}},
		{"overlong icon", map[string]any{"icon": strings.Repeat("🏠", 33)}},
	} {
		rec := h.doJSON(t, http.MethodPatch, "/api/groups/"+created.ID, tc.body, alexCookie)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s PATCH group = %d, want 422 (body=%s)", tc.label, rec.Code, rec.Body.String())
		}
	}

	// Create group shares control-char and icon validation parity with update.
	if rec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
		"name": "Bad\nGroup",
	}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("control char POST group = %d, want 422 (body=%s)", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
		"name": "Bad Icon",
		"icon": "🏠\x00",
	}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("control char icon POST group = %d, want 422 (body=%s)", rec.Code, rec.Body.String())
	}

	// Full update persists and writes group_updated activity log with before/after JSON.
	patchRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+created.ID, map[string]any{
		"name":           "  Our Home  ",
		"icon":           "🏡",
		"simplify_debts": false,
	}, alexCookie)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH group = %d, want 200 (body=%s)", patchRec.Code, patchRec.Body.String())
	}
	var updated api.GroupDetailDTO
	if err := json.NewDecoder(patchRec.Body).Decode(&updated); err != nil {
		t.Fatalf("decode updated group: %v", err)
	}
	if updated.Name != "Our Home" || updated.Icon != "🏡" || updated.SimplifyDebts {
		t.Fatalf("unexpected updated group: %+v", updated)
	}

	// Verify persisted via GET.
	getRec := h.doJSON(t, http.MethodGet, "/api/groups/"+created.ID, nil, alexCookie)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET group = %d, want 200", getRec.Code)
	}
	var fetched api.GroupDetailDTO
	if err := json.NewDecoder(getRec.Body).Decode(&fetched); err != nil {
		t.Fatalf("decode fetched group: %v", err)
	}
	if fetched.Name != "Our Home" || fetched.Icon != "🏡" || fetched.SimplifyDebts {
		t.Fatalf("expected persisted group changes, got %+v", fetched)
	}

	// Check activity log entry.
	actRec := h.doJSON(t, http.MethodGet, "/api/groups/"+created.ID+"/activity", nil, alexCookie)
	if actRec.Code != http.StatusOK {
		t.Fatalf("GET activity = %d, want 200", actRec.Code)
	}
	var actBody struct {
		Activities []api.ActivityLogDTO `json:"activities"`
	}
	if err := json.NewDecoder(actRec.Body).Decode(&actBody); err != nil {
		t.Fatalf("decode activities: %v", err)
	}
	if len(actBody.Activities) != 1 {
		t.Fatalf("activity count = %d, want 1 (%+v)", len(actBody.Activities), actBody.Activities)
	}
	entry := actBody.Activities[0]
	if entry.Action != "group_updated" || entry.EntityType != "group" || entry.EntityID != created.ID {
		t.Fatalf("unexpected activity metadata: %+v", entry)
	}
	if !strings.Contains(entry.Summary, "Alex") || !strings.Contains(entry.Summary, "name") || !strings.Contains(entry.Summary, "icon") || !strings.Contains(entry.Summary, "simplify debts") {
		t.Fatalf("unexpected activity summary: %q", entry.Summary)
	}
	var before, after map[string]any
	if err := json.Unmarshal([]byte(entry.BeforeJSON), &before); err != nil {
		t.Fatalf("unmarshal before_json: %v", err)
	}
	if err := json.Unmarshal([]byte(entry.AfterJSON), &after); err != nil {
		t.Fatalf("unmarshal after_json: %v", err)
	}
	if before["name"] != "Household" || before["icon"] != "🏠" || before["simplify_debts"] != true {
		t.Fatalf("unexpected before_json: %+v", before)
	}
	if after["name"] != "Our Home" || after["icon"] != "🏡" || after["simplify_debts"] != false {
		t.Fatalf("unexpected after_json: %+v", after)
	}

	// No-op PATCH does not create a duplicate activity log entry.
	noopRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+created.ID, map[string]any{
		"name":           "Our Home",
		"icon":           "🏡",
		"simplify_debts": false,
	}, alexCookie)
	if noopRec.Code != http.StatusOK {
		t.Fatalf("noop PATCH group = %d, want 200", noopRec.Code)
	}
	actRec2 := h.doJSON(t, http.MethodGet, "/api/groups/"+created.ID+"/activity", nil, alexCookie)
	if err := json.NewDecoder(actRec2.Body).Decode(&actBody); err != nil {
		t.Fatalf("decode activities after noop: %v", err)
	}
	if len(actBody.Activities) != 1 {
		t.Fatalf("expected no-op PATCH not to add activity log, got %d", len(actBody.Activities))
	}

	// Compound ZWJ emoji with skin tones (>32 UTF-8 bytes, <=32 runes) succeeds.
	const familyEmoji = "👨🏻‍👩🏼‍👧🏽‍👦🏾"
	if len(familyEmoji) <= 32 {
		t.Fatalf("expected test fixture familyEmoji to exceed 32 UTF-8 bytes, got %d", len(familyEmoji))
	}
	emojiRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+created.ID, map[string]any{
		"icon": familyEmoji,
	}, alexCookie)
	if emojiRec.Code != http.StatusOK {
		t.Fatalf("compound emoji PATCH = %d, want 200 (body=%s)", emojiRec.Code, emojiRec.Body.String())
	}
	var emojiGroup api.GroupDetailDTO
	if err := json.NewDecoder(emojiRec.Body).Decode(&emojiGroup); err != nil {
		t.Fatalf("decode emoji group: %v", err)
	}
	if emojiGroup.Icon != familyEmoji {
		t.Fatalf("expected icon %q, got %q", familyEmoji, emojiGroup.Icon)
	}

	// Omitted fields are preserved, and empty icon clears cleanly and logs group_updated.
	clearIconRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+created.ID, map[string]any{
		"icon": "   ",
	}, alexCookie)
	if clearIconRec.Code != http.StatusOK {
		t.Fatalf("clear icon PATCH = %d, want 200 (body=%s)", clearIconRec.Code, clearIconRec.Body.String())
	}
	var cleared api.GroupDetailDTO
	if err := json.NewDecoder(clearIconRec.Body).Decode(&cleared); err != nil {
		t.Fatalf("decode cleared group: %v", err)
	}
	if cleared.Name != "Our Home" || cleared.Icon != "" || cleared.SimplifyDebts {
		t.Fatalf("expected icon cleared and other fields preserved, got %+v", cleared)
	}
	actRec3 := h.doJSON(t, http.MethodGet, "/api/groups/"+created.ID+"/activity", nil, alexCookie)
	if actRec3.Code != http.StatusOK {
		t.Fatalf("GET activity after icon clear = %d, want 200", actRec3.Code)
	}
	if err := json.NewDecoder(actRec3.Body).Decode(&actBody); err != nil {
		t.Fatalf("decode activities after icon clear: %v", err)
	}
	if len(actBody.Activities) != 3 {
		t.Fatalf("activity count after emoji + clear = %d, want 3", len(actBody.Activities))
	}
	clearEntry := actBody.Activities[0]
	if clearEntry.Action != "group_updated" || !strings.Contains(clearEntry.Summary, "(icon)") {
		t.Fatalf("unexpected icon-clear activity entry: %+v", clearEntry)
	}
	if err := json.Unmarshal([]byte(clearEntry.BeforeJSON), &before); err != nil {
		t.Fatalf("unmarshal clear before_json: %v", err)
	}
	if err := json.Unmarshal([]byte(clearEntry.AfterJSON), &after); err != nil {
		t.Fatalf("unmarshal clear after_json: %v", err)
	}
	if before["icon"] != familyEmoji || after["icon"] != "" {
		t.Fatalf("unexpected icon-clear diff: before=%+v after=%+v", before, after)
	}
}

func TestAPICacheHeadersDefaultPrivateNoStore(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)

	groupsRec := h.doJSON(t, http.MethodGet, "/api/groups", nil, alexCookie)
	if groupsRec.Code != http.StatusOK {
		t.Fatalf("GET /api/groups status = %d, want 200 (body=%s)", groupsRec.Code, groupsRec.Body.String())
	}
	if cc := groupsRec.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("GET /api/groups Cache-Control = %q, want %q", cc, "private, no-store")
	}
	if vary := groupsRec.Header().Values("Vary"); !slices.Equal(vary, []string{"Cookie"}) {
		t.Fatalf("GET /api/groups Vary = %q, want [Cookie]", vary)
	}

	unauthRec := h.doJSON(t, http.MethodGet, "/api/groups", nil, nil)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /api/groups status = %d, want 401", unauthRec.Code)
	}
	if cc := unauthRec.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("unauth GET /api/groups Cache-Control = %q, want %q", cc, "private, no-store")
	}
	if vary := unauthRec.Header().Values("Vary"); !slices.Equal(vary, []string{"Cookie"}) {
		t.Fatalf("unauth GET /api/groups Vary = %q, want [Cookie]", vary)
	}

	attachRec := h.doJSON(t, http.MethodGet, "/api/attachments/missing", nil, nil)
	if attachRec.Code != http.StatusBadRequest {
		t.Fatalf("GET /api/attachments/missing status = %d, want 400", attachRec.Code)
	}
	if cc := attachRec.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("GET /api/attachments/missing Cache-Control = %q, want %q", cc, "private, no-store")
	}
	if vary := attachRec.Header().Values("Vary"); !slices.Equal(vary, []string{"Cookie"}) {
		t.Fatalf("GET /api/attachments/missing Vary = %q, want [Cookie]", vary)
	}

	healthRec := h.doJSON(t, http.MethodGet, "/api/health", nil, nil)
	if healthRec.Code != http.StatusOK {
		t.Fatalf("GET /api/health status = %d, want 200 (body=%s)", healthRec.Code, healthRec.Body.String())
	}
	if cc := healthRec.Header().Get("Cache-Control"); cc != "" {
		t.Fatalf("GET /api/health Cache-Control = %q, want empty", cc)
	}
	if vary := healthRec.Header().Values("Vary"); len(vary) != 0 {
		t.Fatalf("GET /api/health Vary = %q, want empty", vary)
	}
}

func TestCreateGroupAndAddMemberMissingEmailErrors(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)

	decodeDetail := func(t *testing.T, rec *httptest.ResponseRecorder) string {
		t.Helper()
		var body struct {
			Detail string `json:"detail"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
		}
		return body.Detail
	}

	assertGroupCount := func(t *testing.T, want int) {
		t.Helper()
		var got int
		if err := h.db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM groups").Scan(&got); err != nil {
			t.Fatalf("count groups: %v", err)
		}
		if got != want {
			t.Fatalf("groups count = %d, want %d", got, want)
		}
	}

	t.Run("single missing email returns actionable 404 without creating group", func(t *testing.T) {
		rec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
			"name":          "Weekend Trip",
			"member_emails": []string{"  Partner@Example.com "},
		}, alexCookie)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (body=%s)", rec.Code, rec.Body.String())
		}
		want := "No SplitLedger account found for partner@example.com. Leave this field blank to create the group, then invite them from Settings → Members → Invite."
		if got := decodeDetail(t, rec); got != want {
			t.Fatalf("detail = %q, want %q", got, want)
		}
		assertGroupCount(t, 0)
	})

	t.Run("multiple missing emails are deduplicated in order alongside existing members", func(t *testing.T) {
		rec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
			"name": "Road Trip",
			"member_emails": []string{
				"a@example.com",
				"SAM@example.com",
				"  A@EXAMPLE.COM ",
				"b@example.com",
				"b@example.com",
			},
		}, alexCookie)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (body=%s)", rec.Code, rec.Body.String())
		}
		want := "No SplitLedger account found for a@example.com, b@example.com. Leave this field blank to create the group, then invite them from Settings → Members → Invite."
		if got := decodeDetail(t, rec); got != want {
			t.Fatalf("detail = %q, want %q", got, want)
		}
		assertGroupCount(t, 0)
	})

	t.Run("more than five missing emails are capped cleanly", func(t *testing.T) {
		rec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
			"name": "Big Trip",
			"member_emails": []string{
				"m1@example.com",
				"m2@example.com",
				"m3@example.com",
				"m4@example.com",
				"m5@example.com",
				"m6@example.com",
				"m7@example.com",
			},
		}, alexCookie)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (body=%s)", rec.Code, rec.Body.String())
		}
		want := "No SplitLedger account found for m1@example.com, m2@example.com, m3@example.com, m4@example.com, m5@example.com, and 2 more. Leave this field blank to create the group, then invite them from Settings → Members → Invite."
		if got := decodeDetail(t, rec); got != want {
			t.Fatalf("detail = %q, want %q", got, want)
		}
		assertGroupCount(t, 0)
	})

	t.Run("missing member_ids returns clear 404 without creating group", func(t *testing.T) {
		rec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
			"name":       "Bad IDs",
			"member_ids": []string{"u_does_not_exist"},
		}, alexCookie)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (body=%s)", rec.Code, rec.Body.String())
		}
		want := "One or more selected members were not found."
		if got := decodeDetail(t, rec); got != want {
			t.Fatalf("detail = %q, want %q", got, want)
		}
		assertGroupCount(t, 0)
	})

	t.Run("add group member returns consistent 404 for missing email and user_id", func(t *testing.T) {
		createRec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
			"name": "Existing Group",
		}, alexCookie)
		if createRec.Code != http.StatusCreated {
			t.Fatalf("create group status = %d, want 201 (body=%s)", createRec.Code, createRec.Body.String())
		}
		var created api.GroupDetailDTO
		if err := json.NewDecoder(createRec.Body).Decode(&created); err != nil {
			t.Fatalf("decode created group: %v", err)
		}

		emailRec := h.doJSON(t, http.MethodPost, "/api/groups/"+created.ID+"/members", map[string]any{
			"email": "Stranger@Example.com",
		}, alexCookie)
		if emailRec.Code != http.StatusNotFound {
			t.Fatalf("add by missing email status = %d, want 404 (body=%s)", emailRec.Code, emailRec.Body.String())
		}
		wantEmail := "No SplitLedger account found for stranger@example.com. To add someone new, invite them from Settings → Members → Invite."
		if got := decodeDetail(t, emailRec); got != wantEmail {
			t.Fatalf("email detail = %q, want %q", got, wantEmail)
		}

		idRec := h.doJSON(t, http.MethodPost, "/api/groups/"+created.ID+"/members", map[string]any{
			"user_id": "u_missing",
		}, alexCookie)
		if idRec.Code != http.StatusNotFound {
			t.Fatalf("add by missing user_id status = %d, want 404 (body=%s)", idRec.Code, idRec.Body.String())
		}
		if got := decodeDetail(t, idRec); got != "member user not found" {
			t.Fatalf("user_id detail = %q, want %q", got, "member user not found")
		}
	})
}

func TestGroupCategoryIconsValidationAndInheritance(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alex := h.alex
	alexCookie := h.sessionCookie(t, alex.ID)

	createRec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
		"name": "Icons House",
	}, alexCookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create group = %d, want 201 (body=%s)", createRec.Code, createRec.Body.String())
	}
	var created api.GroupDetailDTO
	if err := json.NewDecoder(createRec.Body).Decode(&created); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	if created.CategoryIcons["Groceries"] != "🛒" || created.CategoryIcons["Other"] != "🧾" {
		t.Fatalf("expected starter category_icons on new group, got %+v", created.CategoryIcons)
	}

	// Reject adding a category without category_icons or with blank/invalid emoji.
	badPatches := []struct {
		name string
		body map[string]any
	}{
		{
			name: "new category without category_icons",
			body: map[string]any{"categories": append(created.Categories, "Pets")},
		},
		{
			name: "new category with blank emoji",
			body: map[string]any{
				"categories":     []string{"Groceries", "Pets", "Other"},
				"category_icons": map[string]string{"Groceries": "🛒", "Pets": "   ", "Other": "🧾"},
			},
		},
		{
			name: "missing Other icon in full replacement",
			body: map[string]any{
				"categories":     []string{"Groceries", "Other"},
				"category_icons": map[string]string{"Groceries": "🛒"},
			},
		},
		{
			name: "clearing built-in category icon",
			body: map[string]any{"category_icons": map[string]string{"Dining": ""}},
		},
		{
			name: "control char in emoji",
			body: map[string]any{"category_icons": map[string]string{"Dining": "🍕\x00"}},
		},
		{
			name: "overlong emoji",
			body: map[string]any{"category_icons": map[string]string{"Dining": strings.Repeat("🍕", 33)}},
		},
		{
			name: "unknown category key",
			body: map[string]any{"category_icons": map[string]string{"Nonexistent": "🐾"}},
		},
		{
			name: "unknown category key on full replace",
			body: map[string]any{
				"categories":     []string{"Groceries", "Other"},
				"category_icons": map[string]string{"Groceries": "🛒", "Other": "🧾", "Extra": "🐾"},
			},
		},
		{
			name: "colliding case-insensitive keys",
			body: map[string]any{
				"categories":     []string{"Dining", "Other"},
				"category_icons": map[string]string{"Dining": "🍽️", "dining": "🌮", "Other": "🧾"},
			},
		},
		{
			name: "invisible-only ZWJ",
			body: map[string]any{"category_icons": map[string]string{"Dining": "\u200D"}},
		},
		{
			name: "over 50 category icon keys",
			body: func() map[string]any {
				m := make(map[string]string, ledger.MaxGroupCategories+1)
				for i := 0; i <= ledger.MaxGroupCategories; i++ {
					m[fmt.Sprintf("Cat%d", i)] = "🏷️"
				}
				return map[string]any{"category_icons": m}
			}(),
		},
	}
	for _, tc := range badPatches {
		rec := h.doJSON(t, http.MethodPatch, "/api/groups/"+created.ID, tc.body, alexCookie)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: status = %d, want 422 (body=%s)", tc.name, rec.Code, rec.Body.String())
		}
	}

	// Allow editing built-in, Other, and adding custom category with compound ZWJ emoji.
	const familyEmoji = "👨‍👩‍👧‍👦"
	okRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+created.ID, map[string]any{
		"categories": []string{"Groceries", "Dining", "Family", "Other"},
		"category_icons": map[string]string{
			"Groceries": "🥕",
			"Dining":    "🌮",
			"Family":    familyEmoji,
			"Other":     "📦",
		},
	}, alexCookie)
	if okRec.Code != http.StatusOK {
		t.Fatalf("update category icons = %d, want 200 (body=%s)", okRec.Code, okRec.Body.String())
	}
	var updated api.GroupDetailDTO
	if err := json.NewDecoder(okRec.Body).Decode(&updated); err != nil {
		t.Fatalf("decode updated group: %v", err)
	}
	if updated.CategoryIcons["Groceries"] != "🥕" ||
		updated.CategoryIcons["Dining"] != "🌮" ||
		updated.CategoryIcons["Family"] != familyEmoji ||
		updated.CategoryIcons["Other"] != "📦" {
		t.Fatalf("unexpected category_icons: %+v", updated.CategoryIcons)
	}

	// Creating an expense without an explicit icon leaves raw stored icon empty (not baked default).
	expRec := h.doJSON(t, http.MethodPost, "/api/groups/"+created.ID+"/expenses", map[string]any{
		"description":     "Trader Joe's",
		"expense_date":    "2026-12-20",
		"amount_minor":    2500,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"category":        "Groceries",
		"participants":    []string{alex.ID},
	}, alexCookie)
	if expRec.Code != http.StatusCreated {
		t.Fatalf("create expense = %d, want 201 (body=%s)", expRec.Code, expRec.Body.String())
	}
	var exp api.ExpenseDetailDTO
	if err := json.NewDecoder(expRec.Body).Decode(&exp); err != nil {
		t.Fatalf("decode expense: %v", err)
	}
	if exp.Icon != "" {
		t.Fatalf("expected raw stored expense icon to remain empty, got %q", exp.Icon)
	}

	// Setting an explicit override stores it; clearing it restores empty string (not DefaultCategoryIcon).
	overrideRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+created.ID+"/expenses/"+exp.ID, map[string]any{
		"icon": "🥑",
	}, alexCookie)
	if overrideRec.Code != http.StatusOK {
		t.Fatalf("override icon = %d, want 200 (body=%s)", overrideRec.Code, overrideRec.Body.String())
	}
	if err := json.NewDecoder(overrideRec.Body).Decode(&exp); err != nil {
		t.Fatalf("decode overridden expense: %v", err)
	}
	if exp.Icon != "🥑" {
		t.Fatalf("expected override icon 🥑, got %q", exp.Icon)
	}

	clearRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+created.ID+"/expenses/"+exp.ID, map[string]any{
		"icon": "",
	}, alexCookie)
	if clearRec.Code != http.StatusOK {
		t.Fatalf("clear icon = %d, want 200 (body=%s)", clearRec.Code, clearRec.Body.String())
	}
	if err := json.NewDecoder(clearRec.Body).Decode(&exp); err != nil {
		t.Fatalf("decode cleared expense: %v", err)
	}
	if exp.Icon != "" {
		t.Fatalf("expected cleared icon to remain empty, got %q", exp.Icon)
	}

	// Recurring rule without explicit icon stores empty string, and clearing stays empty.
	rrRec := h.doJSON(t, http.MethodPost, "/api/groups/"+created.ID+"/recurring", map[string]any{
		"description":     "Monthly Veg Box",
		"amount_minor":    4000,
		"paid_by_user_id": alex.ID,
		"category":        "Groceries",
		"frequency":       "monthly",
		"next_run_date":   "2026-12-28",
	}, alexCookie)
	if rrRec.Code != http.StatusCreated {
		t.Fatalf("create recurring = %d, want 201 (body=%s)", rrRec.Code, rrRec.Body.String())
	}
	var rr api.RecurringRuleDTO
	if err := json.NewDecoder(rrRec.Body).Decode(&rr); err != nil {
		t.Fatalf("decode recurring: %v", err)
	}
	if rr.Icon != "" {
		t.Fatalf("expected raw recurring rule icon to remain empty, got %q", rr.Icon)
	}
	rrClearRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+created.ID+"/recurring/"+rr.ID, map[string]any{
		"icon": "",
	}, alexCookie)
	if rrClearRec.Code != http.StatusOK {
		t.Fatalf("clear recurring icon = %d, want 200 (body=%s)", rrClearRec.Code, rrClearRec.Body.String())
	}
	if err := json.NewDecoder(rrClearRec.Body).Decode(&rr); err != nil {
		t.Fatalf("decode cleared recurring: %v", err)
	}
	if rr.Icon != "" {
		t.Fatalf("expected cleared recurring rule icon to remain empty, got %q", rr.Icon)
	}
}
