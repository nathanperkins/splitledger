package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/api"
)

func openAPIOperationForMethod(item *huma.PathItem, method string) *huma.Operation {
	if item == nil {
		return nil
	}
	switch strings.ToUpper(method) {
	case http.MethodGet:
		return item.Get
	case http.MethodPost:
		return item.Post
	case http.MethodPut:
		return item.Put
	case http.MethodPatch:
		return item.Patch
	case http.MethodDelete:
		return item.Delete
	case http.MethodHead:
		return item.Head
	case http.MethodOptions:
		return item.Options
	default:
		return nil
	}
}

func normalizeChiAPIPath(route string) string {
	// Chi registers the attachment download endpoint as a wildcard; OpenAPI uses a path param.
	if route == "/api/attachments/*" {
		return "/api/attachments/{attachmentId}"
	}
	return route
}

func collectChiAPIRoutes(t *testing.T, r *chi.Mux) map[string][]string {
	t.Helper()
	found := make(map[string][]string)
	err := chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, "/api/") {
			return nil
		}
		if method == http.MethodHead || method == http.MethodOptions {
			return nil
		}
		found[route] = append(found[route], method)
		return nil
	})
	if err != nil {
		t.Fatalf("chi.Walk failed: %v", err)
	}
	for k := range found {
		sort.Strings(found[k])
	}
	return found
}

func TestAllChiAPIRoutesDocumentedInOpenAPI(t *testing.T) {
	cases := []struct {
		name string
		deps api.Deps
	}{
		{name: "default", deps: api.Deps{}},
		{name: "mcp_enabled", deps: api.Deps{MCPEnabled: true}},
	}

	var defaultPaths map[string][]string
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, humaAPI := api.NewRouter(tc.deps)
			spec := humaAPI.OpenAPI()
			routes := collectChiAPIRoutes(t, r)
			if len(routes) == 0 {
				t.Fatal("expected at least one /api/ route registered on chi")
			}

			for route, methods := range routes {
				openAPIPath := normalizeChiAPIPath(route)
				item := spec.Paths[openAPIPath]
				if item == nil {
					t.Errorf("chi route %s (%v) missing from OpenAPI paths (looked up %s)", route, methods, openAPIPath)
					continue
				}
				for _, m := range methods {
					if openAPIOperationForMethod(item, m) == nil {
						t.Errorf("chi route %s %s missing from OpenAPI path item %s", m, route, openAPIPath)
					}
				}
			}

			// Verify OpenAPI /api/ path+method set matches between default and mcp_enabled exports.
			current := make(map[string][]string)
			for p, item := range spec.Paths {
				if !strings.HasPrefix(p, "/api/") {
					continue
				}
				for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
					if openAPIOperationForMethod(item, m) != nil {
						current[p] = append(current[p], m)
					}
				}
			}
			if defaultPaths == nil {
				defaultPaths = current
			} else {
				for p, ms := range current {
					defMs := strings.Join(defaultPaths[p], ",")
					curMs := strings.Join(ms, ",")
					if defMs != curMs {
						t.Errorf("OpenAPI methods differ for %s: default=[%s] mcp_enabled=[%s]", p, defMs, curMs)
					}
				}
				for p, ms := range defaultPaths {
					if _, ok := current[p]; !ok {
						t.Errorf("OpenAPI path %s (%v) present in default but missing in mcp_enabled", p, ms)
					}
				}
			}
		})
	}
}

func TestOAuthAppsNotRoutedWhenMCPDisabled(t *testing.T) {
	r, humaAPI := api.NewRouter(api.Deps{MCPEnabled: false})

	if humaAPI.OpenAPI().Paths["/api/auth/oauth-apps"] == nil ||
		humaAPI.OpenAPI().Paths["/api/auth/oauth-apps"].Get == nil {
		t.Fatal("expected GET /api/auth/oauth-apps to be documented in OpenAPI even when MCP is disabled")
	}

	req := httptest.NewRequest(http.MethodGet, "/api/auth/oauth-apps", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected GET /api/auth/oauth-apps to remain unrouted (404) when MCPEnabled=false, got %d", rec.Code)
	}
}

func TestExportedOpenAPIMediaTypesAndSchemas(t *testing.T) {
	_, humaAPI := api.NewRouter(api.Deps{})
	spec := humaAPI.OpenAPI()

	// Ensure committed api/openapi.json (relative to internal/api) matches the live exported spec byte-for-byte.
	raw, err := os.ReadFile(filepath.Join("..", "..", "api", "openapi.json"))
	if err != nil {
		t.Fatalf("read api/openapi.json: %v", err)
	}
	want, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		t.Fatalf("marshal live openapi spec: %v", err)
	}
	want = append(want, '\n')
	if !bytes.Equal(raw, want) {
		gotLines := strings.Split(string(raw), "\n")
		wantLines := strings.Split(string(want), "\n")
		maxLen := max(len(gotLines), len(wantLines))
		firstDiff := -1
		for i := range maxLen {
			var g, w string
			if i < len(gotLines) {
				g = gotLines[i]
			}
			if i < len(wantLines) {
				w = wantLines[i]
			}
			if g != w {
				firstDiff = i
				t.Errorf("api/openapi.json differs from live OpenAPI spec at line %d:\n  disk: %q\n  live: %q\nRun: go run ./cmd/server --export-openapi api/openapi.json", i+1, g, w)
				break
			}
		}
		if firstDiff == -1 {
			t.Errorf("api/openapi.json bytes differ from live OpenAPI spec (disk=%d bytes, live=%d bytes); run: go run ./cmd/server --export-openapi api/openapi.json", len(raw), len(want))
		}
	}

	// Spot-check key media types.
	assertMedia := func(path, method, status, mediaType string) {
		t.Helper()
		op := openAPIOperationForMethod(spec.Paths[path], method)
		if op == nil {
			t.Fatalf("missing operation %s %s", method, path)
		}
		resp := op.Responses[status]
		if resp == nil || resp.Content[mediaType] == nil {
			t.Fatalf("%s %s status %s missing media type %s", method, path, status, mediaType)
		}
	}
	assertMedia("/api/groups/{groupId}/events", http.MethodGet, "200", "text/event-stream")
	assertMedia("/api/groups/{groupId}/export", http.MethodGet, "200", "text/csv")
	assertMedia("/api/groups/{groupId}/export", http.MethodGet, "200", "application/json")
	assertMedia("/api/groups/{groupId}/spending/export", http.MethodGet, "200", "text/csv")
	assertMedia("/api/groups/{groupId}/spending/export", http.MethodGet, "200", "application/json")
	assertMedia("/api/attachments/{attachmentId}", http.MethodGet, "200", "image/jpeg")
	assertMedia("/api/attachments/{attachmentId}", http.MethodGet, "200", "application/pdf")
	assertMedia("/api/users/{userId}/avatar", http.MethodGet, "200", "image/webp")
	assertMedia("/api/groups/{groupId}/receipts/scan", http.MethodPost, "201", "application/json")
	assertMedia("/api/groups/{groupId}/imports/parse", http.MethodPost, "201", "application/json")
	assertMedia("/api/groups/{groupId}/imports/splitwise/inspect", http.MethodPost, "200", "application/json")
	assertMedia("/api/groups/{groupId}/imports/splitwise/parse", http.MethodPost, "201", "application/json")
	assertMedia("/api/auth/me/avatar", http.MethodPost, "200", "application/json")

	// Verify multipart request bodies.
	for _, p := range []string{
		"/api/auth/me/avatar",
		"/api/groups/{groupId}/receipts/scan",
		"/api/groups/{groupId}/imports/parse",
		"/api/groups/{groupId}/imports/splitwise/inspect",
		"/api/groups/{groupId}/imports/splitwise/parse",
	} {
		op := spec.Paths[p].Post
		if op == nil || op.RequestBody == nil || op.RequestBody.Content["multipart/form-data"] == nil {
			t.Errorf("POST %s missing multipart/form-data requestBody", p)
		}
	}
}
