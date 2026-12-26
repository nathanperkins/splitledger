package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMCPSmokeDisabledReturns404(t *testing.T) {
	r, _ := NewRouter(Deps{Env: "production", MCPSmokeTest: false})

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		req := httptest.NewRequest(method, "/mcp", strings.NewReader(`{}`))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s /mcp with MCPSmokeTest=false: got %d, want 404", method, rec.Code)
		}
	}
}

func TestMCPSmokeLifecycle(t *testing.T) {
	r, _ := NewRouter(Deps{Env: "production", MCPSmokeTest: true})

	postRPC := func(body string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// 1. initialize (2025-11-25) succeeds even with cross-origin headers (stateless, no cookie auth).
	rec := postRPC(
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		map[string]string{"Origin": "https://gemini.google.com", "Sec-Fetch-Site": "cross-site"},
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("initialize: got %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var initResp struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
			ServerInfo      struct {
				Name string `json:"name"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &initResp); err != nil {
		t.Fatalf("decode initialize: %v", err)
	}
	if initResp.Result.ProtocolVersion != "2025-11-25" || initResp.Result.ServerInfo.Name != "splitledger-mcp-smoke" {
		t.Fatalf("unexpected initialize result: %+v", initResp.Result)
	}

	// 2. notifications/initialized -> 202 Accepted.
	rec = postRPC(`{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("notifications/initialized: got %d, want 202", rec.Code)
	}

	// 3. server/discover (2026-07-28) -> 200 OK.
	rec = postRPC(`{"jsonrpc":"2.0","id":2,"method":"server/discover","params":{}}`, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "2026-07-28") {
		t.Fatalf("server/discover: got %d body=%s", rec.Code, rec.Body.String())
	}

	// 4. tools/list returns single read-only ping tool.
	rec = postRPC(`{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{}}`, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"ping"`) || !strings.Contains(rec.Body.String(), `"readOnlyHint":true`) {
		t.Fatalf("tools/list: got %d body=%s", rec.Code, rec.Body.String())
	}

	// 5. tools/call ping echoes message.
	rec = postRPC(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"ping","arguments":{"message":"hello"}}}`, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "pong: hello (") {
		t.Fatalf("tools/call ping: got %d body=%s", rec.Code, rec.Body.String())
	}

	// 6. GET /mcp returns 405 Method Not Allowed.
	getReq := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	getRec := httptest.NewRecorder()
	r.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /mcp: got %d, want 405", getRec.Code)
	}

	// 7. OPTIONS /mcp returns 204.
	optReq := httptest.NewRequest(http.MethodOptions, "/mcp", nil)
	optRec := httptest.NewRecorder()
	r.ServeHTTP(optRec, optReq)
	if optRec.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS /mcp: got %d, want 204", optRec.Code)
	}

	// 8. Malformed JSON returns 400 parse error.
	rec = postRPC(`{bad`, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "-32700") {
		t.Fatalf("malformed json: got %d body=%s", rec.Code, rec.Body.String())
	}

	// 9. Unknown tool returns isError:true.
	rec = postRPC(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"delete_everything","arguments":{}}}`, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("unknown tool: got %d body=%s", rec.Code, rec.Body.String())
	}

	// 10. Trailing-slash /mcp/ route works identically.
	slashReq := httptest.NewRequest(http.MethodPost, "/mcp/", bytes.NewBufferString(`{"jsonrpc":"2.0","id":6,"method":"ping"}`))
	slashReq.Header.Set("Content-Type", "application/json")
	slashRec := httptest.NewRecorder()
	r.ServeHTTP(slashRec, slashReq)
	if slashRec.Code != http.StatusOK || !strings.Contains(slashRec.Body.String(), `"result":{}`) {
		t.Fatalf("POST /mcp/ ping: got %d body=%s", slashRec.Code, slashRec.Body.String())
	}

	// 11. Unknown method returns -32601.
	rec = postRPC(`{"jsonrpc":"2.0","id":7,"method":"resources/list"}`, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "-32601") {
		t.Fatalf("unknown method: got %d body=%s", rec.Code, rec.Body.String())
	}

	// 12. tools/call with malformed params returns -32602.
	rec = postRPC(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":"not-an-object"}`, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "-32602") {
		t.Fatalf("malformed params: got %d body=%s", rec.Code, rec.Body.String())
	}

	// 13. Body > 1 MiB returns 413 Request Entity Too Large.
	bigBody := `{"jsonrpc":"2.0","id":9,"method":"ping","pad":"` + strings.Repeat("a", maxMCPSmokeBodyBytes+1) + `"}`
	rec = postRPC(bigBody, nil)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body: got %d, want 413", rec.Code)
	}

	// 14. /api/* CSRF protection remains enforced when MCPSmokeTest=true.
	apiReq := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	apiReq.Header.Set("Origin", "https://evil.example.com")
	apiRec := httptest.NewRecorder()
	r.ServeHTTP(apiRec, apiReq)
	if apiRec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin /api/* with MCPSmokeTest=true: got %d, want 403", apiRec.Code)
	}
}
