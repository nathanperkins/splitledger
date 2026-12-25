package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"math"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

const (
	defaultDemoAdminEmail         = "alex@example.com"
	maxMaintenanceDurationMinutes = 10080 // 7 days
	maxMaintenanceMessageRunes    = 500
	minRetryAfterSeconds          = 60
	defaultRetryAfterSeconds      = 300
)

// MaintenanceStatusDTO describes the public maintenance mode state returned by GET /api/maintenance
// and PUT /api/admin/maintenance.
type MaintenanceStatusDTO struct {
	Enabled                 bool    `json:"enabled" doc:"Whether maintenance mode is currently active"`
	Message                 string  `json:"message" doc:"Optional maintenance notice displayed to users"`
	StartedAt               *string `json:"started_at" doc:"UTC RFC3339 timestamp when maintenance started, or null when inactive"`
	ExpectedDurationMinutes *int    `json:"expected_duration_minutes" doc:"Expected maintenance duration in minutes, or null when inactive"`
	ETA                     *string `json:"eta" doc:"Computed UTC RFC3339 estimated completion time (started_at + expected_duration_minutes), or null"`
	UpdatedAt               string  `json:"updated_at" doc:"UTC RFC3339 timestamp when maintenance state was last updated"`
}

// MaintenanceBlockDTO describes the maintenance payload included inside HTTP 503 responses.
type MaintenanceBlockDTO struct {
	Enabled                 bool    `json:"enabled"`
	Message                 string  `json:"message"`
	StartedAt               *string `json:"started_at"`
	ExpectedDurationMinutes *int    `json:"expected_duration_minutes"`
	ETA                     *string `json:"eta"`
}

type maintenanceErrorResponse struct {
	Error       string              `json:"error"`
	Maintenance MaintenanceBlockDTO `json:"maintenance"`
}

type maintenanceStatusOutput struct {
	Body MaintenanceStatusDTO
}

type updateMaintenanceInput struct {
	Body struct {
		Enabled                 *bool   `json:"enabled,omitempty" doc:"Turn maintenance mode on (true) or off (false). Omit while active to update message or duration without resetting started_at."`
		Message                 *string `json:"message,omitempty" maxLength:"500" doc:"Optional note displayed to users during maintenance (max 500 characters)"`
		ExpectedDurationMinutes *int    `json:"expected_duration_minutes,omitempty" minimum:"1" maximum:"10080" doc:"Expected duration in minutes (1–10080). Required when turning maintenance mode on."`
	}
}

func (s *server) isAdminUser(user *sqlc.User) bool {
	if user == nil || user.IsStub == 1 {
		return false
	}
	email := strings.ToLower(strings.TrimSpace(user.Email))
	if email == "" {
		return false
	}
	if len(s.adminEmails) > 0 {
		_, ok := s.adminEmails[email]
		return ok
	}
	if s.devAuthEnabled {
		return email == defaultDemoAdminEmail
	}
	return false
}

func (s *server) registerMaintenanceRoutes(humaAPI huma.API) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-maintenance-status",
		Method:      http.MethodGet,
		Path:        "/api/maintenance",
		Summary:     "Get maintenance mode status",
		Description: "Returns public maintenance mode state, notice message, start time, expected duration, and computed ETA.",
		Tags:        []string{"System"},
	}, s.handleGetMaintenance)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "update-maintenance-status",
		Method:      http.MethodPut,
		Path:        "/api/admin/maintenance",
		Summary:     "Update maintenance mode",
		Description: "Enables, updates live (preserving started_at), or disables maintenance mode. Global admins only.",
		Tags:        []string{"Admin"},
	}, s.handleUpdateMaintenance)
}

func (s *server) handleGetMaintenance(ctx context.Context, _ *struct{}) (*maintenanceStatusOutput, error) {
	if s.deps.Queries == nil {
		return &maintenanceStatusOutput{Body: MaintenanceStatusDTO{}}, nil
	}
	status, err := s.loadMaintenanceStatus(ctx)
	if err != nil {
		log.Printf("get maintenance status failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load maintenance status")
	}
	return &maintenanceStatusOutput{Body: status}, nil
}

func (s *server) handleUpdateMaintenance(ctx context.Context, in *updateMaintenanceInput) (*maintenanceStatusOutput, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if !s.isAdminUser(user) {
		return nil, huma.Error403Forbidden("admin privileges required")
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	var (
		validatedMsg      *string
		validatedDuration *int
	)
	if in.Body.Message != nil {
		trimmed := strings.TrimSpace(*in.Body.Message)
		if utf8.RuneCountInString(trimmed) > maxMaintenanceMessageRunes {
			return nil, huma.Error422UnprocessableEntity("message must be 500 characters or fewer")
		}
		validatedMsg = &trimmed
	}
	if in.Body.ExpectedDurationMinutes != nil {
		mins := *in.Body.ExpectedDurationMinutes
		if mins < 1 || mins > maxMaintenanceDurationMinutes {
			return nil, huma.Error422UnprocessableEntity("expected_duration_minutes must be between 1 and 10080")
		}
		validatedDuration = &mins
	}

	var (
		updated       sqlc.AppMaintenance
		validationErr error
	)
	err := s.runWriteTx(ctx, func(txCtx context.Context, q *sqlc.Queries) error {
		existing, getErr := q.GetMaintenanceMode(txCtx)
		hasExisting := true
		if getErr != nil {
			if !errors.Is(getErr, sql.ErrNoRows) {
				return getErr
			}
			hasExisting = false
		}
		currentEnabled := hasExisting && existing.Enabled == 1

		nextEnabled := currentEnabled
		if in.Body.Enabled != nil {
			nextEnabled = *in.Body.Enabled
		} else if !currentEnabled {
			validationErr = errors.New("maintenance mode is not active; pass enabled: true to turn it on")
			return validationErr
		}

		now := db.NowRFC3339()
		params := sqlc.UpsertMaintenanceModeParams{
			UpdatedAt:       now,
			UpdatedByUserID: sql.NullString{String: user.ID, Valid: true},
		}

		if !nextEnabled {
			params.Enabled = 0
			params.Message = ""
			params.StartedAt = sql.NullString{}
			params.ExpectedDurationMinutes = sql.NullInt64{}
		} else {
			params.Enabled = 1
			if currentEnabled {
				if existing.StartedAt.Valid && strings.TrimSpace(existing.StartedAt.String) != "" {
					params.StartedAt = existing.StartedAt
				} else {
					params.StartedAt = sql.NullString{String: now, Valid: true}
				}
				if validatedMsg != nil {
					params.Message = *validatedMsg
				} else {
					params.Message = existing.Message
				}
				if validatedDuration != nil {
					params.ExpectedDurationMinutes = sql.NullInt64{Int64: int64(*validatedDuration), Valid: true}
				} else if existing.ExpectedDurationMinutes.Valid && existing.ExpectedDurationMinutes.Int64 > 0 {
					params.ExpectedDurationMinutes = existing.ExpectedDurationMinutes
				} else {
					validationErr = errors.New("expected_duration_minutes is required when enabling maintenance mode")
					return validationErr
				}
			} else {
				if validatedDuration == nil {
					validationErr = errors.New("expected_duration_minutes is required when enabling maintenance mode")
					return validationErr
				}
				params.StartedAt = sql.NullString{String: now, Valid: true}
				params.ExpectedDurationMinutes = sql.NullInt64{Int64: int64(*validatedDuration), Valid: true}
				if validatedMsg != nil {
					params.Message = *validatedMsg
				}
			}
		}

		row, updErr := q.UpsertMaintenanceMode(txCtx, params)
		if updErr != nil {
			return updErr
		}
		updated = row
		return nil
	})
	if err != nil {
		if validationErr != nil {
			return nil, huma.Error422UnprocessableEntity(validationErr.Error())
		}
		log.Printf("update maintenance mode failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to update maintenance mode")
	}

	dto := maintenanceRowToDTO(updated)
	if dto.Enabled && dto.ExpectedDurationMinutes != nil {
		log.Printf("maintenance mode updated: enabled=true duration_minutes=%d has_message=%t", *dto.ExpectedDurationMinutes, dto.Message != "")
	} else {
		log.Printf("maintenance mode updated: enabled=%t", dto.Enabled)
	}
	return &maintenanceStatusOutput{Body: dto}, nil
}

func (s *server) loadMaintenanceStatus(ctx context.Context) (MaintenanceStatusDTO, error) {
	row, err := s.deps.Queries.GetMaintenanceMode(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return MaintenanceStatusDTO{}, nil
		}
		return MaintenanceStatusDTO{}, err
	}
	return maintenanceRowToDTO(row), nil
}

func maintenanceRowToDTO(row sqlc.AppMaintenance) MaintenanceStatusDTO {
	if row.Enabled != 1 {
		return MaintenanceStatusDTO{
			Enabled:   false,
			Message:   "",
			UpdatedAt: row.UpdatedAt,
		}
	}

	dto := MaintenanceStatusDTO{
		Enabled:   true,
		Message:   row.Message,
		UpdatedAt: row.UpdatedAt,
	}

	var startedTime time.Time
	var hasStart bool
	if row.StartedAt.Valid && strings.TrimSpace(row.StartedAt.String) != "" {
		raw := strings.TrimSpace(row.StartedAt.String)
		dto.StartedAt = &raw
		if parsed, err := parseRFC3339Flexible(raw); err == nil {
			startedTime = parsed
			hasStart = true
		}
	}
	if row.ExpectedDurationMinutes.Valid && row.ExpectedDurationMinutes.Int64 > 0 {
		mins := int(row.ExpectedDurationMinutes.Int64)
		dto.ExpectedDurationMinutes = &mins
		if hasStart {
			eta := startedTime.UTC().Add(time.Duration(mins) * time.Minute).Format(db.FixedWidthRFC3339Layout)
			dto.ETA = &eta
		}
	}
	return dto
}

func parseRFC3339Flexible(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, raw)
}

func computeRetryAfterSeconds(eta *string, now time.Time) int {
	if eta == nil || strings.TrimSpace(*eta) == "" {
		return defaultRetryAfterSeconds
	}
	etaTime, err := parseRFC3339Flexible(strings.TrimSpace(*eta))
	if err != nil {
		return defaultRetryAfterSeconds
	}
	secs := int(math.Ceil(etaTime.Sub(now).Seconds()))
	if secs < minRetryAfterSeconds {
		return minRetryAfterSeconds
	}
	return secs
}

func isMaintenanceBypassRequest(method, rawPath string) bool {
	cleaned := strings.ToLower(path.Clean("/" + strings.TrimPrefix(rawPath, "/")))
	if cleaned != "/api" && !strings.HasPrefix(cleaned, "/api/") {
		return true
	}
	switch method {
	case http.MethodGet, http.MethodHead:
		switch cleaned {
		case "/api/health",
			"/api/maintenance",
			"/api/auth/session",
			"/api/auth/me",
			"/api/auth/google/login",
			"/api/auth/google/callback",
			"/api/auth/dev-users":
			return true
		}
	case http.MethodPost:
		switch cleaned {
		case "/api/auth/logout", "/api/auth/dev-switch":
			return true
		}
	case http.MethodPut:
		if cleaned == "/api/admin/maintenance" {
			return true
		}
	}
	return false
}

func (s *server) maintenanceModeMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.deps.Queries == nil || r.Method == http.MethodOptions || isMaintenanceBypassRequest(r.Method, r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if user, ok := auth.UserFromContext(r.Context()); ok && s.isAdminUser(user) {
			next.ServeHTTP(w, r)
			return
		}

		status, err := s.loadMaintenanceStatus(r.Context())
		if err != nil {
			log.Printf("maintenance middleware lookup failed: %v", err)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Retry-After", strconv.Itoa(minRetryAfterSeconds))
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error": "Service temporarily unavailable.",
			})
			return
		}
		if !status.Enabled {
			next.ServeHTTP(w, r)
			return
		}

		retryAfter := computeRetryAfterSeconds(status.ETA, time.Now().UTC())
		msg := "Service is currently unavailable due to scheduled maintenance."
		if status.Message != "" {
			msg = status.Message
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(maintenanceErrorResponse{
			Error: msg,
			Maintenance: MaintenanceBlockDTO{
				Enabled:                 true,
				Message:                 status.Message,
				StartedAt:               status.StartedAt,
				ExpectedDurationMinutes: status.ExpectedDurationMinutes,
				ETA:                     status.ETA,
			},
		})
	})
}
