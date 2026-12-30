package bdd_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func registerAuthSecuritySteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	// --- 07: Auth, Groups, Security ---
	ctx.Step(`^Google OAuth credentials are configured$`, sc.givenGoogleOAuthConfigured)
	ctx.Step(`^Google OAuth credentials are configured with ALLOWED_EMAILS "([^"]*)"$`, sc.givenGoogleOAuthConfiguredWithAllowlist)
	ctx.Step(`^a user completes the OAuth login callback with a valid state cookie and authorization code$`, sc.whenUserCompletesOAuthCallback)
	ctx.Step(`^an unlisted user "([^"]*)" completes the OAuth login callback$`, sc.whenSpecificUserCompletesOAuthCallback)
	ctx.Step(`^the response sets a session cookie with "HttpOnly" and "SameSite=Lax"$`, sc.thenResponseSetsSessionCookieAttrs)
	ctx.Step(`^no session cookie is set and no user exists for "([^"]*)"$`, sc.thenNoSessionCookieAndNoUser)
	ctx.Step(`^redirects the user to "([^"]*)"$`, sc.thenRedirectsTo)

	ctx.Step(`^the server runs with "ENV=production"$`, sc.givenServerProduction)
	ctx.Step(`^a client calls "POST /api/auth/dev-switch"$`, sc.whenClientCallsDevSwitch)
	ctx.Step(`^the server responds with HTTP 403 Forbidden$`, sc.thenStatus403)

	ctx.Step(`^"([^"]*)" requests "([^"]*)"'s ledger, activity log, recurring bills, or CSV/JSON exports$`, sc.whenNonMemberRequestsGroupEndpoints)
	ctx.Step(`^every request is rejected with HTTP 403 Forbidden$`, sc.thenEveryRequest403)

	ctx.Step(`^a receipt image attached to an expense in "([^"]*)" with URI "([^"]*)"$`, sc.givenReceiptAttachment)
	ctx.Step(`^a client requests "([^"]*)"$`, sc.whenClientRequestsGET)
	ctx.Step(`^the server responds with HTTP 400 or HTTP 404 and never reads outside the storage adapter root$`, sc.thenStatus400Or404)
	ctx.Step(`^non-member "([^"]*)" requests "([^"]*)"$`, sc.whenNonMemberRequestsGET)
}

// --- 07: Auth, Groups, Security ---

func (sc *scenarioContext) givenGoogleOAuthConfigured() error {
	sc.allowedEmails = nil
	oauthCfg := auth.OAuthConfig{
		ClientID:     "test-client-id",
		ClientSecret: "test-client-secret",
		RedirectURL:  "http://localhost/api/auth/google/callback",
		ExchangeAndVerify: func(_ context.Context, _ string) (auth.GoogleIdentity, error) {
			return auth.GoogleIdentity{
				Sub:           "google-sub-bdd",
				Email:         "oauth.user@example.com",
				Name:          "OAuth User",
				EmailVerified: true,
			}, nil
		},
	}
	return sc.startServer("development", true, oauthCfg)
}

func (sc *scenarioContext) givenGoogleOAuthConfiguredWithAllowlist(raw string) error {
	var allowed []string
	for _, part := range strings.Split(raw, ",") {
		if e := strings.TrimSpace(part); e != "" {
			allowed = append(allowed, e)
		}
	}
	sc.allowedEmails = allowed
	oauthCfg := auth.OAuthConfig{
		ClientID:     "test-client-id",
		ClientSecret: "test-client-secret",
		RedirectURL:  "http://localhost/api/auth/google/callback",
		ExchangeAndVerify: func(_ context.Context, code string) (auth.GoogleIdentity, error) {
			return auth.GoogleIdentity{
				Sub:           "google-sub-" + code,
				Email:         code,
				Name:          "OAuth User",
				EmailVerified: true,
			}, nil
		},
	}
	return sc.startServer("development", true, oauthCfg)
}

func (sc *scenarioContext) whenUserCompletesOAuthCallback() error {
	return sc.whenSpecificUserCompletesOAuthCallback("ok-code")
}

func (sc *scenarioContext) whenSpecificUserCompletesOAuthCallback(codeParam string) error {
	code, _, resp, err := sc.do(http.MethodGet, "/api/auth/google/login", nil, "")
	if err != nil {
		return err
	}
	if code != http.StatusFound {
		return fmt.Errorf("login status = %d, want 302", code)
	}
	var stateCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == auth.OAuthStateCookieName {
			stateCookie = c
		}
	}
	if stateCookie == nil {
		return fmt.Errorf("missing oauth state cookie")
	}
	sc.oauthState = stateCookie
	_, _, _, err = sc.do(http.MethodGet, "/api/auth/google/callback?state="+stateCookie.Value+"&code="+url.QueryEscape(codeParam), nil, "", stateCookie)
	return err
}

func (sc *scenarioContext) thenNoSessionCookieAndNoUser(email string) error {
	var clearedState *http.Cookie
	for _, c := range sc.lastResp.Cookies() {
		if c.Name == auth.SessionCookieName {
			return fmt.Errorf("expected no session cookie, got %+v", c)
		}
		if c.Name == auth.OAuthStateCookieName {
			clearedState = c
		}
	}
	if clearedState == nil || (clearedState.MaxAge >= 0 && clearedState.Value != "") {
		return fmt.Errorf("expected OAuth state cookie to be cleared, got %+v", clearedState)
	}
	_, err := sc.queries.GetUserByEmail(context.Background(), strings.ToLower(strings.TrimSpace(email)))
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("expected no user row for %q, got err=%v", email, err)
	}
	return nil
}

func (sc *scenarioContext) thenResponseSetsSessionCookieAttrs() error {
	var sessionCookie, clearedState *http.Cookie
	for _, c := range sc.lastResp.Cookies() {
		switch c.Name {
		case auth.SessionCookieName:
			sessionCookie = c
		case auth.OAuthStateCookieName:
			clearedState = c
		}
	}
	if sessionCookie == nil {
		return fmt.Errorf("session cookie not set on response")
	}
	if !sessionCookie.HttpOnly {
		return fmt.Errorf("session cookie missing HttpOnly")
	}
	if sessionCookie.SameSite != http.SameSiteLaxMode {
		return fmt.Errorf("session cookie SameSite = %v, want Lax", sessionCookie.SameSite)
	}
	if clearedState == nil || (clearedState.MaxAge >= 0 && clearedState.Value != "") {
		return fmt.Errorf("expected OAuth state cookie to be cleared, got %+v", clearedState)
	}

	origResp := sc.lastResp
	origStatus := sc.lastStatus
	var me api.UserDTO
	code, meBody, _, err := sc.do(http.MethodGet, "/api/auth/me", nil, "", sessionCookie)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("GET /api/auth/me with OAuth session cookie = %d, want 200", code)
	}
	if err := json.Unmarshal(meBody, &me); err != nil {
		return err
	}
	if me.Email != "oauth.user@example.com" {
		return fmt.Errorf("unexpected authenticated user email %q", me.Email)
	}
	// Restore callback response for subsequent redirect assertion.
	sc.lastResp = origResp
	sc.lastStatus = origStatus
	return nil
}

func (sc *scenarioContext) thenRedirectsTo(location string) error {
	if sc.lastStatus != http.StatusFound {
		return fmt.Errorf("status = %d, want 302", sc.lastStatus)
	}
	if got := sc.lastResp.Header.Get("Location"); got != location {
		return fmt.Errorf("Location = %q, want %q", got, location)
	}
	return nil
}

func (sc *scenarioContext) givenServerProduction() error {
	return sc.startServer("production", true, auth.OAuthConfig{})
}

func (sc *scenarioContext) whenClientCallsDevSwitch() error {
	_, _, _, err := sc.do(http.MethodPost, "/api/auth/dev-switch", map[string]string{"email": "alex@example.com"}, "")
	return err
}

func (sc *scenarioContext) thenStatus403() error {
	if sc.lastStatus != http.StatusForbidden {
		return fmt.Errorf("status = %d, want 403 (body=%s)", sc.lastStatus, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) whenNonMemberRequestsGroupEndpoints(userName, groupName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	gid := sc.groupsByName[groupName]
	// Create a real recurring rule as an authorized member so non-member mutating probes target an existing resource.
	var seededRule api.RecurringRuleDTO
	rc, rb, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring", gid), map[string]any{
		"description":     "Member Rent",
		"amount_minor":    100000,
		"paid_by_user_id": sc.activeUserID,
		"next_run_date":   "2026-12-01",
	}, sc.activeUserID, &seededRule)
	if err != nil || rc != http.StatusCreated {
		return fmt.Errorf("seed recurring rule for 403 probe failed (%d, %v): %s", rc, err, string(rb))
	}

	// Assert 403 across all read and mutating group endpoints, including CSV/JSON exports and recurring rules.
	type probe struct {
		method string
		path   string
		body   any
	}
	probes := []probe{
		{http.MethodGet, fmt.Sprintf("/api/groups/%s", gid), nil},
		{http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger", gid), nil},
		{http.MethodGet, fmt.Sprintf("/api/groups/%s/activity", gid), nil},
		{http.MethodGet, fmt.Sprintf("/api/groups/%s/tags/suggest?description=coffee", gid), nil},
		{http.MethodGet, fmt.Sprintf("/api/groups/%s/venmo-link?to_user_id=%s", gid, sc.activeUserID), nil},
		{http.MethodGet, fmt.Sprintf("/api/groups/%s/export?format=csv", gid), nil},
		{http.MethodGet, fmt.Sprintf("/api/groups/%s/export?format=json", gid), nil},
		{http.MethodGet, fmt.Sprintf("/api/groups/%s/recurring", gid), nil},
		{http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring", gid), map[string]any{
			"description": "Sneak Bill", "amount_minor": 1000, "paid_by_user_id": sc.activeUserID, "next_run_date": "2026-12-01",
		}},
		{http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring/%s/confirm", gid, seededRule.ID), map[string]any{
			"expected_run_date": "2026-12-01",
		}},
		{http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring/%s/skip", gid, seededRule.ID), map[string]any{
			"expected_run_date": "2026-12-01",
		}},
		{http.MethodDelete, fmt.Sprintf("/api/groups/%s/recurring/%s", gid, seededRule.ID), nil},
		{http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", gid), map[string]any{
			"description": "Sneak", "expense_date": "2026-12-18", "amount_minor": 1000, "paid_by_user_id": u.ID,
		}},
		{http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", gid), map[string]any{
			"from_user_id": u.ID, "to_user_id": sc.activeUserID, "amount_minor": 1000, "method": "venmo", "settled_date": "2026-12-18",
		}},
		{http.MethodPatch, fmt.Sprintf("/api/groups/%s/default-split", gid), map[string]any{
			"default_split_mode": "equal", "default_split_config": map[string]any{},
		}},
	}
	sc.lastStatuses = nil
	for _, p := range probes {
		code, _, _, err := sc.do(p.method, p.path, p.body, u.ID)
		if err != nil {
			return err
		}
		sc.lastStatuses = append(sc.lastStatuses, code)
	}
	return nil
}

func (sc *scenarioContext) thenEveryRequest403() error {
	if len(sc.lastStatuses) == 0 {
		return fmt.Errorf("no requests recorded")
	}
	for i, code := range sc.lastStatuses {
		if code != http.StatusForbidden {
			return fmt.Errorf("request[%d] status = %d, want 403", i, code)
		}
	}
	return nil
}

func (sc *scenarioContext) givenReceiptAttachment(groupName, uri string) error {
	ctx := context.Background()
	alex, err := sc.ensureUser("", "Alex", "", "")
	if err != nil {
		return err
	}
	sam, err := sc.ensureUser("", "Sam", "", "")
	if err != nil {
		return err
	}
	if _, err := sc.ensureUser("", "Jordan", "", ""); err != nil {
		return err
	}
	gid, ok := sc.groupsByName[groupName]
	if !ok {
		gid, err = sc.createGroupAPI(groupName, []string{alex.ID, sam.ID}, true)
		if err != nil {
			return err
		}
	}
	fileID := strings.TrimPrefix(uri, "local://")
	if _, err := sc.store.Put(ctx, fileID, []byte("fake-jpeg")); err != nil {
		return err
	}
	if _, err := sc.queries.CreateAttachment(ctx, sqlc.CreateAttachmentParams{
		ID:          fileID,
		GroupID:     gid,
		Uri:         uri,
		ContentType: "image/jpeg",
		SizeBytes:   int64(len("fake-jpeg")),
		UploadedBy:  alex.ID,
		CreatedAt:   db.NowRFC3339(),
	}); err != nil {
		return err
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", gid), map[string]any{
		"description":     "Receipt Expense",
		"expense_date":    "2026-12-18",
		"amount_minor":    2500,
		"paid_by_user_id": alex.ID,
		"receipt_uri":     uri,
	}, alex.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create receipt expense via API failed (%d): %s", code, string(body))
	}
	// Verify authorized member can fetch the attachment cleanly.
	getCode, getBody, _, err := sc.do(http.MethodGet, "/api/attachments/"+fileID, nil, alex.ID)
	if err != nil {
		return err
	}
	if getCode != http.StatusOK || string(getBody) != "fake-jpeg" {
		return fmt.Errorf("member GET attachment = %d %q, want 200 fake-jpeg", getCode, string(getBody))
	}
	return nil
}

func (sc *scenarioContext) whenClientRequestsGET(path string) error {
	// Test both unauthenticated and authenticated traversal so neither path leaks.
	_, _, _, err := sc.do(http.MethodGet, path, nil, "")
	if err != nil {
		return err
	}
	if strings.Contains(string(sc.lastBody), "root:") {
		return fmt.Errorf("unauthenticated traversal leaked file content")
	}
	if sc.activeUserID != "" {
		if sc.lastStatus != http.StatusBadRequest && sc.lastStatus != http.StatusNotFound {
			return fmt.Errorf("unauthenticated traversal status = %d, want 400 or 404", sc.lastStatus)
		}
		_, _, _, err = sc.do(http.MethodGet, path, nil, sc.activeUserID)
		if err != nil {
			return err
		}
	}
	return nil
}

func (sc *scenarioContext) thenStatus400Or404() error {
	if sc.lastStatus != http.StatusBadRequest && sc.lastStatus != http.StatusNotFound {
		return fmt.Errorf("status = %d, want 400 or 404 (body=%s)", sc.lastStatus, string(sc.lastBody))
	}
	if strings.Contains(string(sc.lastBody), "root:") {
		return fmt.Errorf("traversal response leaked file content")
	}
	return nil
}

func (sc *scenarioContext) whenNonMemberRequestsGET(userName, path string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	_, _, _, err = sc.do(http.MethodGet, path, nil, u.ID)
	return err
}
