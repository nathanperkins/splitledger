package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// HealthResponse describes the JSON payload returned by GET /api/health.
type HealthResponse struct {
	Status  string `json:"status" doc:"Service health status"`
	Service string `json:"service" doc:"Service identifier"`
	Message string `json:"message" doc:"Human-readable status greeting"`
}

// HealthOutput wraps the Huma response body for GET /api/health.
type HealthOutput struct {
	Body HealthResponse
}

// NewRouter constructs the Chi router and Huma v2 API with all routes registered.
func NewRouter() (*chi.Mux, huma.API) {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)

	cfg := huma.DefaultConfig("SplitLedger API", "0.1.0")
	api := humachi.New(r, cfg)

	huma.Register(api, huma.Operation{
		OperationID: "get-health",
		Method:      http.MethodGet,
		Path:        "/api/health",
		Summary:     "Health check",
		Description: "Returns service health and greeting metadata.",
		Tags:        []string{"System"},
	}, func(_ context.Context, _ *struct{}) (*HealthOutput, error) {
		return &HealthOutput{
			Body: HealthResponse{
				Status:  "ok",
				Service: "splitledger",
				Message: "Hello from SplitLedger",
			},
		}, nil
	})

	return r, api
}
