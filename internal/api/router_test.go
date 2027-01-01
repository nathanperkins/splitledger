package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
)

func TestHealthEndpoint(t *testing.T) {
	r, _ := api.NewRouter(api.Deps{})

	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var body api.HealthResponse
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode response JSON: %v", err)
	}

	want := api.HealthResponse{
		Status:  "ok",
		Service: "splitledger",
		Message: "Hello from SplitLedger",
	}
	if body != want {
		t.Fatalf("unexpected health body: got %+v, want %+v", body, want)
	}
}

func TestHealthEndpointIncludesBuildMetadata(t *testing.T) {
	r, _ := api.NewRouter(api.Deps{
		BuildVersion: "v1.2.3",
		BuildCommit:  "483eed2",
	})

	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var body api.HealthResponse
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode response JSON: %v", err)
	}

	want := api.HealthResponse{
		Status:  "ok",
		Service: "splitledger",
		Message: "Hello from SplitLedger",
		Version: "v1.2.3",
		Commit:  "483eed2",
	}
	if body != want {
		t.Fatalf("unexpected health body: got %+v, want %+v", body, want)
	}
}

func TestOpenAPISpecIncludesHealth(t *testing.T) {
	r, humaAPI := api.NewRouter(api.Deps{})

	if humaAPI.OpenAPI().Paths == nil || humaAPI.OpenAPI().Paths["/api/health"] == nil {
		t.Fatal("expected OpenAPI spec to contain /api/health path")
	}

	req := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected /openapi.json status 200, got %d", rec.Code)
	}

	var spec struct {
		OpenAPI string                    `json:"openapi"`
		Paths   map[string]map[string]any `json:"paths"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&spec); err != nil {
		t.Fatalf("decode /openapi.json: %v", err)
	}

	if spec.Paths["/api/health"] == nil || spec.Paths["/api/health"]["get"] == nil {
		t.Fatalf("expected /openapi.json paths to include GET /api/health, got %+v", spec.Paths)
	}
}
