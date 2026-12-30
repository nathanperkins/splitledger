package bdd_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
)

func registerMCPToolsSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	// Read-only scope & group isolation
	ctx.Step(`^"([^"]*)" unchecked "ledger:write" on the OAuth consent page and approved only "([^"]*)"$`, sc.givenUserHoldsBearerToken)
	ctx.Step(`^Gemini calls MCP "tools/list" with ([^']+)'s token$`, sc.whenGeminiListsToolsForUser)
	ctx.Step(`^read tools like "([^"]*)" and "([^"]*)" are listed$`, sc.thenToolsListed)
	ctx.Step(`^write tools like "([^"]*)" and "([^"]*)" are omitted$`, sc.thenToolsOmitted)
	ctx.Step(`^Gemini calls MCP tool "([^"]*)" with ([^']+)'s read-only token$`, sc.whenGeminiCallsAddExpensesReadOnly)
	ctx.Step(`^the call fails with an "([^"]*)" error and no expense is created$`, sc.thenCallFailsWithErrorNoExpense)
	ctx.Step(`^"([^"]*)" invokes MCP tool "([^"]*)"$`, sc.whenUserInvokesTool)
	ctx.Step(`^a group "([^"]*)" containing only "([^"]*)"$`, sc.givenSoloGroup)
	ctx.Step(`^"([^"]*)" calls MCP tool "([^"]*)" for "([^"]*)"$`, sc.whenUserCallsToolForGroup)
	ctx.Step(`^the tool returns a forbidden error$`, sc.thenToolReturnsForbidden)
	ctx.Step(`^no tool exposes statement import drafts, receipt image binaries, avatars, push subscriptions, group invites, admin maintenance, or hard deletes$`, sc.thenNoExcludedSurfacesExposed)

	ctx.Step(`^Gemini inspects MCP tool annotations$`, sc.whenGeminiInspectsToolAnnotations)
	ctx.Step(`^read tools have readOnlyHint true and write tools (.+) have destructiveHint true$`, sc.thenWriteToolDestructiveAnnotations)
	ctx.Step(`^idempotent write tools (.+) have idempotentHint true$`, sc.thenIdempotentWriteTools)
	ctx.Step(`^"restore_expenses" has destructiveHint false and idempotentHint true$`, sc.thenRestoreAnnotations)

	ctx.Step(`^"([^"]*)" holds an active MCP client named "([^"]*)" with scope "([^"]*)"$`, sc.givenNamedMCPClient)
	ctx.Step(`^"([^"]*)" calls MCP tool "add_expenses" via "([^"]*)" for "([^"]*)"$`, sc.whenMCPAddExpenseViaNamedClient)
	ctx.Step(`^"([^"]*)" revokes the "([^"]*)" OAuth grant$`, sc.whenRevokeNamedGrant)
	ctx.Step(`^the group activity log filtered by source "([^"]*)" still shows "([^"]*)" with oauth_client_name "([^"]*)"$`, sc.thenActivityLogShowsMCPProvenance)
	ctx.Step(`^Gemini calls MCP "resources/list" and reads a card resource$`, sc.whenGeminiListsAndReadsUIResources)
	ctx.Step(`^all 6 ui:// card resources are listed and readable as "([^"]*)"$`, sc.thenAll6UIResourcesReadable)
}

func (sc *scenarioContext) whenGeminiListsToolsForUser(userName string) error {
	tok := sc.mcp().tokensByUser[userName]
	if tok == "" {
		tok = sc.mcp().lastAccessToken
	}
	resp, data, err := sc.postMCPJSONRPC(tok, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	}, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("tools/list status = %d: %s", resp.StatusCode, string(data))
	}
	var rpc struct {
		Result struct {
			Tools []mcpToolListEntry `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &rpc); err != nil {
		return err
	}
	sc.mcp().lastTools = rpc.Result.Tools
	return nil
}

func (sc *scenarioContext) toolNames() []string {
	out := make([]string, 0, len(sc.mcp().lastTools))
	for _, t := range sc.mcp().lastTools {
		out = append(out, t.Name)
	}
	return out
}

func (sc *scenarioContext) thenToolsListed(t1, t2 string) error {
	names := sc.toolNames()
	if !slices.Contains(names, t1) || !slices.Contains(names, t2) {
		return fmt.Errorf("tools %v missing %q or %q", names, t1, t2)
	}
	return nil
}

func (sc *scenarioContext) thenToolsOmitted(t1, t2 string) error {
	names := sc.toolNames()
	if slices.Contains(names, t1) || slices.Contains(names, t2) {
		return fmt.Errorf("tools %v should omit %q and %q", names, t1, t2)
	}
	return nil
}

func (sc *scenarioContext) whenGeminiCallsAddExpensesReadOnly(toolName, userName string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, toolName, map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{"payee": "Blocked", "amount": "10.00", "currency": "USD", "date": time.Now().UTC().Format("2006-01-02"), "paid_by": userName},
		},
	})
	return err
}

func (sc *scenarioContext) thenCallFailsWithErrorNoExpense(wantErr string) error {
	res := sc.mcp().lastTool
	if !res.isError && res.httpStatus == http.StatusOK {
		return fmt.Errorf("expected error %q, got success: %s", wantErr, res.contentText)
	}
	if !strings.Contains(res.contentText, wantErr) && !strings.Contains(res.rawBody, wantErr) {
		return fmt.Errorf("expected error %q, got content=%q raw=%q", wantErr, res.contentText, res.rawBody)
	}
	var count int
	if err := sc.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM expenses WHERE group_id = ?`, sc.activeGroup).Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return fmt.Errorf("expected 0 expenses created, got %d", count)
	}
	return nil
}

func (sc *scenarioContext) whenUserInvokesTool(userName, toolName string) error {
	tok := sc.mcp().tokensByUser[userName]
	res, err := sc.callMCPTool(tok, toolName, map[string]any{})
	if err != nil {
		return err
	}
	sc.lastStatus = res.httpStatus
	return nil
}

func (sc *scenarioContext) givenSoloGroup(groupName, ownerName string) error {
	owner, err := sc.userByName(ownerName)
	if err != nil {
		return err
	}
	var created api.GroupDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, "/api/groups", map[string]any{
		"name":       groupName,
		"currency":   "USD",
		"member_ids": []string{},
	}, owner.ID, &created)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create solo group failed (%d): %s", code, string(body))
	}
	sc.groupsByName[groupName] = created.ID
	return nil
}

func (sc *scenarioContext) whenUserCallsToolForGroup(userName, toolName, target string) error {
	tok := sc.mcp().tokensByUser[userName]
	if toolName == "get_expense_detail" {
		eid, ok := sc.expensesByDesc[target]
		if !ok {
			return fmt.Errorf("unknown expense %q", target)
		}
		_, err := sc.callMCPTool(tok, toolName, map[string]any{"group_id": sc.activeGroup, "expense_id": eid})
		return err
	}
	gid, ok := sc.groupsByName[target]
	if !ok {
		return fmt.Errorf("unknown group %q", target)
	}
	args := map[string]any{"group_id": gid}
	if toolName == "get_venmo_settle_link" {
		u, err := sc.userByName(userName)
		if err != nil {
			return err
		}
		members, err := sc.queries.ListGroupMembers(context.Background(), gid)
		if err != nil {
			return err
		}
		var recipient string
		for _, m := range members {
			if m.ID != u.ID {
				recipient = m.Name
				break
			}
		}
		if recipient == "" {
			return fmt.Errorf("no counterparty member found in group %q", target)
		}
		args["to_member"] = recipient
	}
	_, err := sc.callMCPTool(tok, toolName, args)
	return err
}

func (sc *scenarioContext) thenToolReturnsForbidden() error {
	res := sc.mcp().lastTool
	if !res.isError {
		return fmt.Errorf("expected forbidden tool error, got success: %s", res.contentText)
	}
	if !strings.Contains(strings.ToLower(res.contentText), "forbidden") {
		return fmt.Errorf("expected forbidden error, got %q", res.contentText)
	}
	return nil
}

func (sc *scenarioContext) thenNoExcludedSurfacesExposed() error {
	banned := []string{"import", "draft", "receipt", "avatar", "push", "invite", "maintenance", "hard_delete", "purge"}
	for _, name := range sc.toolNames() {
		lower := strings.ToLower(name)
		for _, bad := range banned {
			if strings.Contains(lower, bad) {
				return fmt.Errorf("excluded surface exposed via MCP tool %q (matched %q)", name, bad)
			}
		}
	}
	return nil
}

func parseQuotedList(raw string) []string {
	re := regexp.MustCompile(`"([^"]+)"`)
	matches := re.FindAllStringSubmatch(raw, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, m[1])
	}
	return out
}

func (sc *scenarioContext) whenGeminiInspectsToolAnnotations() error {
	return sc.whenGeminiListsToolsForUser("Alex")
}

func (sc *scenarioContext) findTool(name string) (*mcpToolListEntry, bool) {
	for i := range sc.mcp().lastTools {
		if sc.mcp().lastTools[i].Name == name {
			return &sc.mcp().lastTools[i], true
		}
	}
	return nil, false
}

func (sc *scenarioContext) thenWriteToolDestructiveAnnotations(rawList string) error {
	destructiveList := parseQuotedList(rawList)
	destructiveSet := map[string]bool{}
	for _, n := range destructiveList {
		destructiveSet[n] = true
		t, ok := sc.findTool(n)
		if !ok {
			return fmt.Errorf("missing tool %q in tools/list", n)
		}
		if d, _ := t.Annotations["destructiveHint"].(bool); !d {
			return fmt.Errorf("tool %q destructiveHint = %v, want true", n, t.Annotations["destructiveHint"])
		}
	}
	for _, t := range sc.mcp().lastTools {
		if t.Name == "restore_expenses" || destructiveSet[t.Name] {
			continue
		}
		ro, _ := t.Annotations["readOnlyHint"].(bool)
		if !ro {
			return fmt.Errorf("unexpected non-readOnly tool %q not in destructive list (annotations=%v)", t.Name, t.Annotations)
		}
	}
	return nil
}

func (sc *scenarioContext) thenIdempotentWriteTools(rawList string) error {
	for _, n := range parseQuotedList(rawList) {
		t, ok := sc.findTool(n)
		if !ok {
			return fmt.Errorf("missing tool %q", n)
		}
		if idemp, _ := t.Annotations["idempotentHint"].(bool); !idemp {
			return fmt.Errorf("tool %q idempotentHint = %v, want true", n, t.Annotations["idempotentHint"])
		}
	}
	return nil
}

func (sc *scenarioContext) thenRestoreAnnotations() error {
	t, ok := sc.findTool("restore_expenses")
	if !ok {
		return fmt.Errorf("missing restore_expenses")
	}
	if d, _ := t.Annotations["destructiveHint"].(bool); d {
		return fmt.Errorf("restore_expenses destructiveHint = true, want false")
	}
	if idemp, _ := t.Annotations["idempotentHint"].(bool); !idemp {
		return fmt.Errorf("restore_expenses idempotentHint = %v, want true", t.Annotations["idempotentHint"])
	}
	return nil
}

func (sc *scenarioContext) givenNamedMCPClient(userName, clientName, scope string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	cli, err := sc.seedOAuthClient(clientName, "https://oauth-redirect.googleusercontent.com/r/splitledger", auth.OAuthAuthMethodNone)
	if err != nil {
		return err
	}
	gid, at, rt, err := sc.seedMCPGrantForUser(cli.id, u.ID, scope)
	if err != nil {
		return err
	}
	cli.grantID = gid
	cli.accessToken = at
	cli.refreshToken = rt
	sc.mcp().agentClientName = clientName
	sc.mcp().agentGrantID = gid
	return nil
}

func (sc *scenarioContext) whenMCPAddExpenseViaNamedClient(userName, clientName, payee string) error {
	cli := sc.mcp().clients[clientName]
	res, err := sc.callMCPTool(cli.accessToken, "add_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{"payee": payee, "amount": "6.50", "currency": "USD", "date": time.Now().UTC().Format("2006-01-02"), "paid_by": userName},
		},
	})
	if err != nil || res.isError {
		return fmt.Errorf("add_expenses via %q failed: %v %s", clientName, err, res.contentText)
	}
	sc.mcp().agentExpenseName = payee
	return nil
}

func (sc *scenarioContext) whenRevokeNamedGrant(userName, clientName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	cli := sc.mcp().clients[clientName]
	code, body, _, err := sc.do(http.MethodDelete, "/api/auth/oauth-apps/"+cli.grantID, nil, u.ID)
	if err != nil {
		return err
	}
	if code != http.StatusOK && code != http.StatusNoContent {
		return fmt.Errorf("revoke grant failed (%d): %s", code, string(body))
	}
	return nil
}

func (sc *scenarioContext) thenActivityLogShowsMCPProvenance(wantSource, payee, wantClientName string) error {
	alex, _ := sc.userByName("Alex")
	var res struct {
		Activities []api.ActivityLogDTO `json:"activities"`
	}
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/activity?source=%s", sc.activeGroup, url.QueryEscape(wantSource)), nil, alex.ID, &res)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("GET activity?source=%s failed (%d): %v %s", wantSource, code, err, string(body))
	}
	found := false
	for _, a := range res.Activities {
		if a.Source != wantSource {
			return fmt.Errorf("activity filter ?source=%s leaked row with source=%q (%+v)", wantSource, a.Source, a)
		}
		if strings.Contains(a.Summary, payee) || strings.Contains(a.AfterJSON, payee) {
			if a.OAuthClientName != wantClientName {
				return fmt.Errorf("activity provenance = (%q, %q), want (%q, %q)", a.Source, a.OAuthClientName, wantSource, wantClientName)
			}
			found = true
		}
	}
	if !found {
		return fmt.Errorf("no activity row for %q with source=%q client=%q in %+v", payee, wantSource, wantClientName, res.Activities)
	}
	return nil
}

func (sc *scenarioContext) whenGeminiListsAndReadsUIResources() error {
	tok := sc.mcp().lastAccessToken
	resp, data, err := sc.postMCPJSONRPC(tok, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "resources/list",
	}, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("resources/list status = %d: %s", resp.StatusCode, string(data))
	}
	var rpc struct {
		Result struct {
			Resources []mcpResourceEntry `json:"resources"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &rpc); err != nil {
		return err
	}
	sc.mcp().lastResources = rpc.Result.Resources
	return nil
}

func (sc *scenarioContext) thenAll6UIResourcesReadable(wantMIME string) error {
	resources := sc.mcp().lastResources
	if len(resources) != 6 {
		return fmt.Errorf("expected 6 ui:// resources, got %d (%+v)", len(resources), resources)
	}
	tok := sc.mcp().lastAccessToken
	for _, r := range resources {
		if !strings.HasPrefix(r.URI, "ui://") || r.MIMEType != wantMIME {
			return fmt.Errorf("unexpected resource %+v (want ui:// and mime %q)", r, wantMIME)
		}
		resp, data, err := sc.postMCPJSONRPC(tok, map[string]any{
			"jsonrpc": "2.0",
			"id":      2,
			"method":  "resources/read",
			"params":  map[string]any{"uri": r.URI},
		}, nil)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("resources/read %s status = %d: %s", r.URI, resp.StatusCode, string(data))
		}
		var rr struct {
			Result struct {
				Contents []struct {
					URI      string `json:"uri"`
					MIMEType string `json:"mimeType"`
					Text     string `json:"text"`
				} `json:"contents"`
			} `json:"result"`
		}
		if err := json.Unmarshal(data, &rr); err != nil {
			return err
		}
		if len(rr.Result.Contents) != 1 || rr.Result.Contents[0].MIMEType != wantMIME || len(rr.Result.Contents[0].Text) == 0 {
			return fmt.Errorf("invalid resources/read payload for %s: %s", r.URI, string(data))
		}
	}
	return nil
}
