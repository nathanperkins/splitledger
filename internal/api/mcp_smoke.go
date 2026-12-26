package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

const maxMCPSmokeBodyBytes = 1 << 20 // 1 MiB

var mcpSmokeSupportedVersions = []string{
	"2026-07-28",
	"2025-11-25",
	"2025-06-18",
	"2025-03-26",
}

type mcpSmokeRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// registerMCPSmokeRoutes mounts a temporary, zero-DB, zero-auth Streamable HTTP
// MCP endpoint at /mcp solely for verifying Gemini Connected Apps + Cloudflare Tunnel
// connectivity. Replaced by the OAuth 2.1 + MCP implementation in #173.
func (s *server) registerMCPSmokeRoutes(r *chi.Mux) {
	if !s.deps.MCPSmokeTest {
		return
	}
	r.HandleFunc("/mcp", s.handleMCPSmoke)
	r.HandleFunc("/mcp/", s.handleMCPSmoke)
}

func (s *server) handleMCPSmoke(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	switch r.Method {
	case http.MethodOptions:
		w.Header().Set("Allow", "POST, OPTIONS")
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodGet, http.MethodHead:
		// Stateless Streamable HTTP does not expose a standalone GET SSE stream.
		w.Header().Set("Allow", "POST, OPTIONS")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	case http.MethodPost:
		// handled below
	default:
		w.Header().Set("Allow", "POST, OPTIONS")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	rawBody, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMCPSmokeBodyBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeMCPSmokeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
				"jsonrpc": "2.0",
				"id":      nil,
				"error":   map[string]any{"code": -32600, "message": "Request body too large"},
			})
			return
		}
		writeMCPSmokeJSON(w, http.StatusBadRequest, map[string]any{
			"jsonrpc": "2.0",
			"id":      nil,
			"error":   map[string]any{"code": -32700, "message": "Failed to read request body"},
		})
		return
	}

	var req mcpSmokeRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		writeMCPSmokeJSON(w, http.StatusBadRequest, map[string]any{
			"jsonrpc": "2.0",
			"id":      nil,
			"error":   map[string]any{"code": -32700, "message": "Parse error"},
		})
		return
	}

	// Log only non-secret diagnostic metadata (never Authorization or Cookie headers).
	// Use %q and length truncation to prevent log injection or flooding from untrusted input.
	log.Printf(
		"mcp-smoke method=%q ua=%q origin=%q sec_fetch_site=%q mcp_proto=%q mcp_method_hdr=%q",
		truncMCPSmokeLog(req.Method),
		truncMCPSmokeLog(r.UserAgent()),
		truncMCPSmokeLog(r.Header.Get("Origin")),
		truncMCPSmokeLog(r.Header.Get("Sec-Fetch-Site")),
		truncMCPSmokeLog(r.Header.Get("Mcp-Protocol-Version")),
		truncMCPSmokeLog(r.Header.Get("Mcp-Method")),
	)

	// Notifications carry no id and expect 202 Accepted with an empty body.
	if len(req.ID) == 0 && strings.HasPrefix(req.Method, "notifications/") {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	var id any
	if len(req.ID) > 0 {
		if err := json.Unmarshal(req.ID, &id); err != nil {
			writeMCPSmokeJSON(w, http.StatusBadRequest, map[string]any{
				"jsonrpc": "2.0",
				"id":      nil,
				"error":   map[string]any{"code": -32600, "message": "Invalid request id"},
			})
			return
		}
	}

	const instructions = "Temporary smoke-test server for verifying Gemini Connected Apps + Cloudflare Tunnel connectivity. Call the `ping` tool when asked to test the connection."
	serverInfo := map[string]any{
		"name":    "splitledger-mcp-smoke",
		"version": "0.1.0",
	}

	switch req.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &params)
		ver := "2025-11-25"
		for _, supported := range mcpSmokeSupportedVersions {
			if params.ProtocolVersion == supported {
				ver = supported
				break
			}
		}
		writeMCPSmokeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"result": map[string]any{
				"protocolVersion": ver,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      serverInfo,
				"instructions":    instructions,
			},
		})

	case "server/discover":
		writeMCPSmokeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"result": map[string]any{
				"protocolVersions": mcpSmokeSupportedVersions,
				"capabilities":     map[string]any{"tools": map[string]any{}},
				"serverInfo":       serverInfo,
				"instructions":     instructions,
			},
		})

	case "ping":
		writeMCPSmokeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"result":  map[string]any{},
		})

	case "tools/list":
		writeMCPSmokeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"result": map[string]any{
				"tools": []map[string]any{
					{
						"name":        "ping",
						"description": "Smoke-test ping tool. Returns pong and the current UTC timestamp. No SplitLedger data is accessed.",
						"inputSchema": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"message": map[string]any{
									"type":        "string",
									"description": "Optional short message to echo back.",
								},
							},
							"additionalProperties": false,
						},
						"annotations": map[string]any{
							"readOnlyHint":    true,
							"destructiveHint": false,
							"idempotentHint":  true,
							"openWorldHint":   false,
						},
					},
				},
			},
		})

	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			writeMCPSmokeJSON(w, http.StatusOK, map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"error":   map[string]any{"code": -32602, "message": "Invalid params"},
			})
			return
		}
		if params.Name != "ping" {
			writeMCPSmokeJSON(w, http.StatusOK, map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"content": []map[string]any{{"type": "text", "text": fmt.Sprintf("Unknown tool: %s", params.Name)}},
					"isError": true,
				},
			})
			return
		}
		msg := ""
		if raw, ok := params.Arguments["message"]; ok && raw != nil {
			msg = strings.TrimSpace(fmt.Sprint(raw))
			if len(msg) > 200 {
				msg = msg[:200]
			}
		}
		now := time.Now().UTC().Format(time.RFC3339)
		text := fmt.Sprintf("pong (%s)", now)
		if msg != "" {
			text = fmt.Sprintf("pong: %s (%s)", msg, now)
		}
		writeMCPSmokeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"result": map[string]any{
				"content": []map[string]any{{"type": "text", "text": text}},
				"isError": false,
			},
		})

	default:
		writeMCPSmokeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"error":   map[string]any{"code": -32601, "message": fmt.Sprintf("Method not found: %s", req.Method)},
		})
	}
}

func writeMCPSmokeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func truncMCPSmokeLog(s string) string {
	const maxLogLen = 200
	if len(s) > maxLogLen {
		return s[:maxLogLen] + "..."
	}
	return s
}
