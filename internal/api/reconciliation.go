package api

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/reconcile"
)

const (
	reconciliationManualRunTimeout = 30 * time.Second
	reconciliationRunLimit         = 1
	reconciliationRunCooldown      = 15 * time.Second
)

// ReconciliationCheckResultDTO summarizes one check executed during a reconciliation sweep.
type ReconciliationCheckResultDTO struct {
	Name         string `json:"name"`
	OK           bool   `json:"ok"`
	FindingCount int    `json:"finding_count"`
	DurationMS   int64  `json:"duration_ms"`
}

// ReconciliationFindingDTO describes an active persisted reconciliation finding.
// Summaries strictly exclude PII (no emails, names, descriptions, payees, or secrets).
type ReconciliationFindingDTO struct {
	Fingerprint   string  `json:"fingerprint"`
	Check         string  `json:"check"`
	Severity      string  `json:"severity"`
	GroupID       *string `json:"group_id,omitempty"`
	EntityID      *string `json:"entity_id,omitempty"`
	Summary       string  `json:"summary"`
	ExpectedMinor *int64  `json:"expected_minor,omitempty"`
	ActualMinor   *int64  `json:"actual_minor,omitempty"`
	FirstSeenAt   string  `json:"first_seen_at"`
	LastSeenAt    string  `json:"last_seen_at"`
}

// ReconciliationStatusDTO is returned by GET /api/admin/reconciliation and
// POST /api/admin/reconciliation/run.
type ReconciliationStatusDTO struct {
	LastRunAt     *string                        `json:"last_run_at"`
	DurationMS    int64                          `json:"duration_ms"`
	Status        string                         `json:"status"`
	Checks        []ReconciliationCheckResultDTO `json:"checks"`
	Findings      []ReconciliationFindingDTO     `json:"findings"`
	TotalFindings int                            `json:"total_findings"`
	LastAlertAt   *string                        `json:"last_alert_at"`
}

type reconciliationStatusOutput struct {
	Body ReconciliationStatusDTO
}

func toReconciliationStatusDTO(st reconcile.Status) ReconciliationStatusDTO {
	checks := make([]ReconciliationCheckResultDTO, len(st.Checks))
	for i, c := range st.Checks {
		checks[i] = ReconciliationCheckResultDTO(c)
	}
	findings := make([]ReconciliationFindingDTO, len(st.Findings))
	for i, f := range st.Findings {
		findings[i] = ReconciliationFindingDTO(f)
	}
	return ReconciliationStatusDTO{
		LastRunAt:     st.LastRunAt,
		DurationMS:    st.DurationMS,
		Status:        st.Status,
		Checks:        checks,
		Findings:      findings,
		TotalFindings: st.TotalFindings,
		LastAlertAt:   st.LastAlertAt,
	}
}

func (s *server) registerReconciliationRoutes(humaAPI huma.API) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-reconciliation-status",
		Method:      http.MethodGet,
		Path:        "/api/admin/reconciliation",
		Summary:     "Get data reconciliation status",
		Description: "Returns the latest persisted data reconciliation run summary, per-check results, and active findings. Global admins only.",
		Tags:        []string{"Admin"},
	}, s.handleGetReconciliation)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "run-reconciliation",
		Method:      http.MethodPost,
		Path:        "/api/admin/reconciliation/run",
		Summary:     "Run data reconciliation sweep",
		Description: "Triggers a rate-limited on-demand data reconciliation sweep and returns the updated status. Global admins only.",
		Tags:        []string{"Admin"},
	}, s.handleRunReconciliation)
}

func (s *server) handleGetReconciliation(ctx context.Context, _ *struct{}) (*reconciliationStatusOutput, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if !s.isAdminUser(user) {
		return nil, huma.Error403Forbidden("admin privileges required")
	}
	if s.deps.DB == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	status, err := reconcile.LoadStatus(ctx, s.deps.DB)
	if err != nil {
		slog.ErrorContext(ctx, "reconciliation status load failed", "error", err.Error())
		return nil, huma.Error500InternalServerError("failed to load reconciliation status")
	}
	return &reconciliationStatusOutput{Body: toReconciliationStatusDTO(status)}, nil
}

func (s *server) handleRunReconciliation(ctx context.Context, _ *struct{}) (*reconciliationStatusOutput, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if !s.isAdminUser(user) {
		return nil, huma.Error403Forbidden("admin privileges required")
	}
	if s.deps.DB == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}
	if err := checkRateLimit(s.reconciliationRunLimiter, user.ID, "too many reconciliation run requests"); err != nil {
		return nil, err
	}
	if !s.reconciliationGuard.TryAcquire() {
		return nil, huma.Error409Conflict("reconciliation check is already running")
	}
	defer s.reconciliationGuard.Release()

	runCtx, cancel := context.WithTimeout(ctx, reconciliationManualRunTimeout)
	defer cancel()

	status, err := reconcile.Run(runCtx, s.deps.DB, s.deps.Push, s.deps.AdminEmails, time.Now().UTC(), slog.Default())
	if err != nil {
		slog.ErrorContext(ctx, "on-demand reconciliation run failed", "error", err.Error())
		return nil, huma.Error500InternalServerError("failed to run reconciliation")
	}
	return &reconciliationStatusOutput{Body: toReconciliationStatusDTO(status)}, nil
}
