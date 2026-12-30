package bdd_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/reconcile"
)

func registerSecurityOpsSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	ctx.Step(`^"([^"]*)" sends a mutating request to "([^"]*)" with Sec-Fetch-Site "([^"]*)"$`, sc.whenSendMutatingWithSecFetchSite)
	ctx.Step(`^"([^"]*)" sends a mutating request to "([^"]*)" with mismatched Origin "([^"]*)"$`, sc.whenSendMutatingWithOrigin)
	ctx.Step(`^a client calls "GET ([^"]*)"$`, sc.whenClientGET)
	ctx.Step(`^the response includes security headers "([^"]*)", "([^"]*)", "([^"]*)", and "([^"]*)"$`, sc.thenSecurityHeadersPresent)
	ctx.Step(`^the server runs with "ENV=([^"]*)" and DEV_AUTH enabled$`, sc.givenServerWithEnvAndDevAuth)
	ctx.Step(`^a group "([^"]*)" containing only "([^"]*)" and "([^"]*)" with admin "([^"]*)"$`, sc.givenGroupWithAdmin)
	ctx.Step(`^non-admin "([^"]*)" calls "PUT ([^"]*)"$`, sc.whenNonAdminPUT)
	ctx.Step(`^admin "([^"]*)" enables maintenance mode$`, sc.whenAdminEnablesMaintenance)
	ctx.Step(`^non-admin "([^"]*)" calling "GET ([^"]*)" receives HTTP 503 Service Unavailable with Retry-After$`, sc.thenNonAdminGets503WithRetryAfter)
	ctx.Step(`^admin "([^"]*)" calling "GET ([^"]*)" still receives HTTP 200 OK$`, sc.thenAdminGets200)
	ctx.Step(`^public "GET ([^"]*)" and "GET ([^"]*)" still receive HTTP 200 OK$`, sc.thenPublicEndpointsGet200)
	ctx.Step(`^admin "([^"]*)" triggers "POST ([^"]*)"$`, sc.whenAdminTriggersPOST)
	ctx.Step(`^reconciliation reports status "([^"]*)" with (\d+) open findings$`, sc.thenReconciliationStatusAndCount)
	ctx.Step(`^split drift is injected into SQLite for "([^"]*)"$`, sc.whenInjectSplitDrift)
	ctx.Step(`^reconciliation reports status "([^"]*)" containing "([^"]*)" with no email or payee PII$`, sc.thenReconciliationFindingsNoPII)
	ctx.Step(`^admin "([^"]*)" immediately triggers "POST ([^"]*)" again$`, sc.whenAdminTriggersPOSTAgain)
	ctx.Step(`^the server responds with HTTP 429 Too Many Requests$`, sc.thenServerResponds429)
}

func (sc *scenarioContext) doWithHeaders(method, path string, body any, asUserID string, headers map[string]string) (*http.Response, []byte, error) {
	var rd *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, sc.server.URL+path, rd)
	if err != nil {
		return nil, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if asUserID != "" {
		tok, err := sc.sessions.Sign(asUserID)
		if err != nil {
			return nil, nil, err
		}
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: tok})
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := sc.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	buf := new(bytes.Buffer)
	_, _ = buf.ReadFrom(resp.Body)
	return resp, buf.Bytes(), nil
}

func (sc *scenarioContext) whenSendMutatingWithSecFetchSite(actorName, path, sfs string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	resp, body, err := sc.doWithHeaders(http.MethodPost, path, map[string]any{"name": "Evil Group"}, actor.ID, map[string]string{
		"Sec-Fetch-Site": sfs,
	})
	if err != nil {
		return err
	}
	sc.lastResp, sc.lastStatus, sc.lastBody = resp, resp.StatusCode, body
	return nil
}

func (sc *scenarioContext) whenSendMutatingWithOrigin(actorName, path, origin string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	resp, body, err := sc.doWithHeaders(http.MethodPost, path, map[string]any{"name": "Evil Group"}, actor.ID, map[string]string{
		"Origin": origin,
	})
	if err != nil {
		return err
	}
	sc.lastResp, sc.lastStatus, sc.lastBody = resp, resp.StatusCode, body
	return nil
}

func (sc *scenarioContext) whenClientGET(path string) error {
	resp, body, err := sc.doWithHeaders(http.MethodGet, path, nil, "", nil)
	if err != nil {
		return err
	}
	sc.lastResp, sc.lastStatus, sc.lastBody = resp, resp.StatusCode, body
	return nil
}

func (sc *scenarioContext) thenSecurityHeadersPresent(nosniff, deny, noStore, hstsHeader string) error {
	if sc.lastResp == nil {
		return fmt.Errorf("no response recorded")
	}
	if !strings.Contains(sc.lastResp.Header.Get("X-Content-Type-Options"), nosniff) {
		return fmt.Errorf("missing %q in X-Content-Type-Options: %q", nosniff, sc.lastResp.Header.Get("X-Content-Type-Options"))
	}
	if !strings.Contains(sc.lastResp.Header.Get("X-Frame-Options"), deny) {
		return fmt.Errorf("missing %q in X-Frame-Options: %q", deny, sc.lastResp.Header.Get("X-Frame-Options"))
	}
	if !strings.Contains(sc.lastResp.Header.Get("Cache-Control"), noStore) {
		return fmt.Errorf("missing %q in Cache-Control: %q", noStore, sc.lastResp.Header.Get("Cache-Control"))
	}
	if sc.lastResp.Header.Get(hstsHeader) == "" {
		return fmt.Errorf("missing header %q", hstsHeader)
	}
	return nil
}

func (sc *scenarioContext) givenServerWithEnvAndDevAuth(env string) error {
	return sc.startServer(env, true, auth.OAuthConfig{})
}

func (sc *scenarioContext) givenGroupWithAdmin(groupName, u1, u2, adminEmail string) error {
	sc.adminEmails = []string{adminEmail}
	sc.reconciliationGuard = &reconcile.Guard{}
	if err := sc.startServer("development", true, auth.OAuthConfig{}); err != nil {
		return err
	}
	return sc.givenTwoPersonGroup(groupName, u1, u2)
}

func (sc *scenarioContext) whenNonAdminPUT(userName, path string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	resp, body, err := sc.doWithHeaders(http.MethodPut, path, map[string]any{"enabled": true}, u.ID, nil)
	if err != nil {
		return err
	}
	sc.lastResp, sc.lastStatus, sc.lastBody = resp, resp.StatusCode, body
	return nil
}

func (sc *scenarioContext) whenAdminEnablesMaintenance(adminName string) error {
	admin, err := sc.userByName(adminName)
	if err != nil {
		return err
	}
	resp, body, err := sc.doWithHeaders(http.MethodPut, "/api/admin/maintenance", map[string]any{
		"enabled":                   true,
		"message":                   "Scheduled DB check",
		"expected_duration_minutes": 15,
	}, admin.ID, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("enable maintenance failed (%d): %s", resp.StatusCode, string(body))
	}
	return nil
}

func (sc *scenarioContext) thenNonAdminGets503WithRetryAfter(userName, path string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	resp, body, err := sc.doWithHeaders(http.MethodGet, path, nil, u.ID, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		return fmt.Errorf("expected 503 for non-admin during maintenance, got %d: %s", resp.StatusCode, string(body))
	}
	if resp.Header.Get("Retry-After") == "" {
		return fmt.Errorf("expected Retry-After header on 503 response")
	}
	return nil
}

func (sc *scenarioContext) thenAdminGets200(adminName, path string) error {
	admin, err := sc.userByName(adminName)
	if err != nil {
		return err
	}
	resp, body, err := sc.doWithHeaders(http.MethodGet, path, nil, admin.ID, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("expected 200 for admin during maintenance, got %d: %s", resp.StatusCode, string(body))
	}
	return nil
}

func (sc *scenarioContext) thenPublicEndpointsGet200(p1, p2 string) error {
	for _, p := range []string{p1, p2} {
		resp, body, err := sc.doWithHeaders(http.MethodGet, p, nil, "", nil)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("expected 200 for public %s during maintenance, got %d: %s", p, resp.StatusCode, string(body))
		}
	}
	return nil
}

func (sc *scenarioContext) whenAdminTriggersPOST(adminName, path string) error {
	admin, err := sc.userByName(adminName)
	if err != nil {
		return err
	}
	resp, body, err := sc.doWithHeaders(http.MethodPost, path, nil, admin.ID, nil)
	if err != nil {
		return err
	}
	sc.lastResp, sc.lastStatus, sc.lastBody = resp, resp.StatusCode, body
	if resp.StatusCode == http.StatusOK {
		var status api.ReconciliationStatusDTO
		if err := json.Unmarshal(body, &status); err != nil {
			return fmt.Errorf("decode reconciliation status: %w", err)
		}
		sc.lastReconciliation = &status
	}
	return nil
}

func (sc *scenarioContext) thenReconciliationStatusAndCount(wantStatus string, wantCount int) error {
	if sc.lastReconciliation == nil {
		return fmt.Errorf("no reconciliation response recorded (last status %d: %s)", sc.lastStatus, string(sc.lastBody))
	}
	if sc.lastReconciliation.Status != wantStatus {
		return fmt.Errorf("expected reconciliation status %q, got %q", wantStatus, sc.lastReconciliation.Status)
	}
	if sc.lastReconciliation.TotalFindings != wantCount {
		return fmt.Errorf("expected %d open findings, got %d (%+v)", wantCount, sc.lastReconciliation.TotalFindings, sc.lastReconciliation.Findings)
	}
	return nil
}

func (sc *scenarioContext) whenInjectSplitDrift(desc string) error {
	expID, ok := sc.expensesByDesc[desc]
	if !ok {
		return fmt.Errorf("unknown expense %q", desc)
	}
	res, err := sc.sqlDB.Exec(`UPDATE expense_splits SET owed_minor = owed_minor + 1 WHERE id = (SELECT id FROM expense_splits WHERE expense_id = ? LIMIT 1)`, expID)
	if err != nil {
		return fmt.Errorf("inject split drift: %w", err)
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return fmt.Errorf("expected 1 split row updated, got %d", n)
	}
	return nil
}

func (sc *scenarioContext) thenReconciliationFindingsNoPII(wantStatus, wantCheck string) error {
	if sc.lastReconciliation == nil {
		return fmt.Errorf("no reconciliation response recorded (last status %d: %s)", sc.lastStatus, string(sc.lastBody))
	}
	if sc.lastReconciliation.Status != wantStatus {
		return fmt.Errorf("expected status %q, got %q", wantStatus, sc.lastReconciliation.Status)
	}
	raw := string(sc.lastBody)
	if !strings.Contains(raw, wantCheck) {
		return fmt.Errorf("expected finding check %q in %s", wantCheck, raw)
	}
	for _, pii := range []string{"alex@example.com", "sam@example.com", "Secret Merchant"} {
		if strings.Contains(raw, pii) {
			return fmt.Errorf("reconciliation output leaked PII %q: %s", pii, raw)
		}
	}
	return nil
}

func (sc *scenarioContext) whenAdminTriggersPOSTAgain(adminName, path string) error {
	return sc.whenAdminTriggersPOST(adminName, path)
}

func (sc *scenarioContext) thenServerResponds429() error {
	if sc.lastStatus != http.StatusTooManyRequests {
		return fmt.Errorf("expected HTTP 429, got %d: %s", sc.lastStatus, string(sc.lastBody))
	}
	return nil
}
