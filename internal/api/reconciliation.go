package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
)

const (
	// DefaultReconciliationInterval is how often the background reconciliation sweep runs.
	DefaultReconciliationInterval = 24 * time.Hour
	// DefaultReconciliationInitialDelay avoids adding DB scanning work to server startup latency.
	DefaultReconciliationInitialDelay = 5 * time.Minute

	reconciliationTickTimeout      = 2 * time.Minute
	reconciliationManualRunTimeout = 30 * time.Second
	reconciliationStateTimeout     = 5 * time.Second
	reconciliationRunLimit         = 1
	reconciliationRunCooldown      = 15 * time.Second

	reconciliationQuickCheckLimit = 10
	maxFindingsPerCheck           = 50
	maxLoggedFindings             = 20
	maxQuickCheckMsgRunes         = 160

	// ReconciliationSeverityWarning marks non-critical drift or missing metadata.
	ReconciliationSeverityWarning = "warning"
	// ReconciliationSeverityError marks ledger, balance, or database integrity corruption.
	ReconciliationSeverityError = "error"

	// ReconciliationStatusNeverRun indicates no reconciliation sweep has completed yet.
	ReconciliationStatusNeverRun = "never_run"
	// ReconciliationStatusOK indicates the latest sweep reported zero findings.
	ReconciliationStatusOK = "ok"
	// ReconciliationStatusFindings indicates the latest sweep reported one or more findings.
	ReconciliationStatusFindings = "findings"
)

// ReconciliationGuard prevents overlapping execution between scheduled background
// sweeps and on-demand admin triggers without relying on package-level globals.
type ReconciliationGuard struct {
	running atomic.Bool
}

func (g *ReconciliationGuard) tryAcquire() bool {
	if g == nil {
		return true
	}
	return g.running.CompareAndSwap(false, true)
}

func (g *ReconciliationGuard) release() {
	if g == nil {
		return
	}
	g.running.Store(false)
}

// ReconciliationConfig configures the daily in-process data reconciliation worker.
type ReconciliationConfig struct {
	Interval     time.Duration
	InitialDelay time.Duration
	NowFn        func() time.Time
	Logger       *slog.Logger
	Guard        *ReconciliationGuard
}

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

type reconciliationFinding struct {
	fingerprint   string
	check         string
	severity      string
	groupID       *string
	entityID      *string
	summary       string
	expectedMinor *int64
	actualMinor   *int64
}

type storedReconciliationFinding struct {
	fingerprint     string
	check           string
	severity        string
	firstSeenAt     string
	lastSeenAt      string
	alertedSeverity string
}

type checkAccumulator struct {
	name     string
	total    int
	findings []reconciliationFinding
}

func newCheckAccumulator(name string) *checkAccumulator {
	return &checkAccumulator{name: name}
}

func (a *checkAccumulator) add(f reconciliationFinding) {
	a.total++
	if f.check == "" {
		f.check = a.name
	}
	if len(a.findings) < maxFindingsPerCheck {
		a.findings = append(a.findings, f)
	}
}

func (a *checkAccumulator) finalize(elapsed time.Duration) (ReconciliationCheckResultDTO, []reconciliationFinding) {
	if a.total > len(a.findings) {
		omitted := a.total - len(a.findings)
		a.findings = append(a.findings, reconciliationFinding{
			fingerprint: a.name + ":truncated",
			check:       a.name,
			severity:    ReconciliationSeverityWarning,
			summary:     fmt.Sprintf("%d additional finding(s) omitted (limit=%d)", omitted, maxFindingsPerCheck),
		})
	}
	return ReconciliationCheckResultDTO{
		Name:         a.name,
		OK:           a.total == 0,
		FindingCount: a.total,
		DurationMS:   elapsed.Milliseconds(),
	}, a.findings
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	v := s
	return &v
}

func int64Ptr(v int64) *int64 {
	x := v
	return &x
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}

func severityRank(sev string) int {
	switch sev {
	case ReconciliationSeverityError:
		return 2
	case ReconciliationSeverityWarning:
		return 1
	default:
		return 0
	}
}

func normalizeAdminEmailList(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		email := strings.ToLower(strings.TrimSpace(item))
		if email == "" {
			continue
		}
		if _, dup := seen[email]; dup {
			continue
		}
		seen[email] = struct{}{}
		out = append(out, email)
	}
	slices.Sort(out)
	return out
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

	status, err := loadReconciliationStatus(ctx, s.deps.DB)
	if err != nil {
		slog.ErrorContext(ctx, "reconciliation status load failed", "error", err.Error())
		return nil, huma.Error500InternalServerError("failed to load reconciliation status")
	}
	return &reconciliationStatusOutput{Body: status}, nil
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
	if !s.reconciliationGuard.tryAcquire() {
		return nil, huma.Error409Conflict("reconciliation check is already running")
	}
	defer s.reconciliationGuard.release()

	runCtx, cancel := context.WithTimeout(ctx, reconciliationManualRunTimeout)
	defer cancel()

	status, err := RunReconciliation(runCtx, s.deps.DB, s.deps.Push, s.deps.AdminEmails, time.Now().UTC(), slog.Default())
	if err != nil {
		slog.ErrorContext(ctx, "on-demand reconciliation run failed", "error", err.Error())
		return nil, huma.Error500InternalServerError("failed to run reconciliation")
	}
	return &reconciliationStatusOutput{Body: status}, nil
}

// StartReconciliationWorker runs daily read-only data reconciliation sweeps in a
// background goroutine until ctx is canceled. Returns a wait function that blocks
// until the worker goroutine exits cleanly.
func StartReconciliationWorker(
	ctx context.Context,
	sqlDB *sql.DB,
	pushSvc *push.Service,
	adminEmails []string,
	cfg ReconciliationConfig,
) func() {
	if sqlDB == nil {
		return func() {}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	interval := cfg.Interval
	if interval <= 0 {
		interval = DefaultReconciliationInterval
	}
	initialDelay := cfg.InitialDelay
	if initialDelay < 0 {
		initialDelay = 0
	}
	nowFn := cfg.NowFn
	if nowFn == nil {
		nowFn = time.Now
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	guard := cfg.Guard

	done := make(chan struct{})
	go func() {
		defer close(done)

		if initialDelay > 0 {
			timer := time.NewTimer(initialDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}

		runOnce := func() {
			if !guard.tryAcquire() {
				logger.InfoContext(ctx, "reconciliation sweep skipped: another run is already in progress")
				return
			}
			defer guard.release()

			tickCtx, cancel := context.WithTimeout(ctx, reconciliationTickTimeout)
			defer cancel()
			if _, err := RunReconciliation(tickCtx, sqlDB, pushSvc, adminEmails, nowFn().UTC(), logger); err != nil {
				if !errors.Is(err, context.Canceled) {
					logger.WarnContext(ctx, "reconciliation sweep error", "error", truncateRunes(err.Error(), 200))
				}
			}
		}

		runOnce()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runOnce()
			}
		}
	}()

	return func() { <-done }
}

// RunReconciliation executes all read-only data integrity checks, persists the run
// summary and active finding dedup state in SQLite, emits structured warning logs
// without PII when findings exist, and sends Web Push alerts to matching ADMIN_EMAILS
// users only for new, escalated, or recurring findings.
func RunReconciliation(
	ctx context.Context,
	sqlDB *sql.DB,
	pushSvc *push.Service,
	adminEmails []string,
	now time.Time,
	logger *slog.Logger,
) (ReconciliationStatusDTO, error) {
	if sqlDB == nil {
		return ReconciliationStatusDTO{Status: ReconciliationStatusNeverRun, Checks: []ReconciliationCheckResultDTO{}, Findings: []ReconciliationFindingDTO{}}, errors.New("database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if logger == nil {
		logger = slog.Default()
	}
	nowUTC := now.UTC()
	nowStr := nowUTC.Format(db.FixedWidthRFC3339Layout)
	start := time.Now()

	type checkFn struct {
		name string
		fn   func(context.Context, *sql.DB) (ReconciliationCheckResultDTO, []reconciliationFinding, error)
	}
	suite := []checkFn{
		{"expense_splits_sum", checkExpenseSplitsSum},
		{"expense_items_sum", checkExpenseItemsSum},
		{"refunds_integrity", checkRefundsIntegrity},
		{"category_icons_coverage", checkCategoryIconsCoverage},
		{"balances_and_checkpoints", checkBalancesAndCheckpoints},
		{"sqlite_foreign_keys", checkSQLiteForeignKeys},
		{"sqlite_quick_check", checkSQLiteQuickCheck},
	}

	checks := make([]ReconciliationCheckResultDTO, 0, len(suite))
	findings := make([]reconciliationFinding, 0)
	totalFindings := 0
	for _, c := range suite {
		if err := ctx.Err(); err != nil {
			return ReconciliationStatusDTO{}, err
		}
		res, checkFindings, err := c.fn(ctx, sqlDB)
		if err != nil {
			return ReconciliationStatusDTO{}, fmt.Errorf("reconciliation check %s: %w", c.name, err)
		}
		checks = append(checks, res)
		totalFindings += res.FindingCount
		findings = append(findings, checkFindings...)
	}

	// Deterministic ordering for persistence and API output.
	sort.Slice(findings, func(i, j int) bool {
		if findings[i].check != findings[j].check {
			return findings[i].check < findings[j].check
		}
		return findings[i].fingerprint < findings[j].fingerprint
	})

	durationMS := time.Since(start).Milliseconds()
	if durationMS < 0 {
		durationMS = 0
	}
	statusStr := ReconciliationStatusOK
	if totalFindings > 0 {
		statusStr = ReconciliationStatusFindings
	}

	// Persist run summary and compute alert candidates inside a short write transaction;
	// SQLite locks are released before any structured logging or Web Push HTTP calls.
	alertCandidates, err := persistReconciliationRun(ctx, sqlDB, nowStr, durationMS, statusStr, checks, totalFindings, findings)
	if err != nil {
		return ReconciliationStatusDTO{}, err
	}

	if totalFindings > 0 {
		affectedChecks := uniqueCheckNames(findings)
		logger.WarnContext(
			ctx,
			"reconciliation detected data integrity findings",
			"total_findings", totalFindings,
			"new_or_escalated", len(alertCandidates),
			"check_count", len(affectedChecks),
			"checks", affectedChecks,
			"duration_ms", durationMS,
		)
		logged := findings
		if len(logged) > maxLoggedFindings {
			logged = logged[:maxLoggedFindings]
		}
		for _, f := range logged {
			attrs := []any{
				"check", f.check,
				"severity", f.severity,
				"fingerprint", f.fingerprint,
			}
			if f.groupID != nil {
				attrs = append(attrs, "group_id", *f.groupID)
			}
			if f.entityID != nil {
				attrs = append(attrs, "entity_id", *f.entityID)
			}
			if f.expectedMinor != nil {
				attrs = append(attrs, "expected_minor", *f.expectedMinor)
			}
			if f.actualMinor != nil {
				attrs = append(attrs, "actual_minor", *f.actualMinor)
			}
			logger.WarnContext(ctx, "reconciliation finding", attrs...)
		}
	}

	// Dispatch Web Push only for new, escalated, or recurring findings.
	if len(alertCandidates) > 0 && pushSvc != nil && pushSvc.Enabled() {
		admins := normalizeAdminEmailList(adminEmails)
		if len(admins) > 0 {
			userIDs, lookupErr := lookupAdminUserIDsByEmail(ctx, sqlDB, admins)
			if lookupErr != nil {
				logger.WarnContext(ctx, "reconciliation admin push lookup failed", "error", truncateRunes(lookupErr.Error(), 200))
			} else if len(userIDs) > 0 {
				msg := buildReconciliationAlertMessage(alertCandidates, totalFindings)
				totalSent := 0
				for _, uid := range userIDs {
					if ctx.Err() != nil {
						break
					}
					res := pushSvc.NotifyUser(ctx, uid, msg)
					totalSent += res.Sent
				}
				if totalSent > 0 {
					if markErr := markReconciliationFindingsAlerted(ctx, sqlDB, nowStr, alertCandidates); markErr != nil {
						logger.WarnContext(ctx, "reconciliation mark alerted failed", "error", truncateRunes(markErr.Error(), 200))
					}
				}
			}
		}
	}

	return loadReconciliationStatus(ctx, sqlDB)
}

func uniqueCheckNames(findings []reconciliationFinding) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, f := range findings {
		if _, ok := seen[f.check]; ok {
			continue
		}
		seen[f.check] = struct{}{}
		out = append(out, f.check)
	}
	slices.Sort(out)
	return out
}

func buildReconciliationAlertMessage(candidates []reconciliationFinding, totalFindings int) push.Message {
	checks := uniqueCheckNames(candidates)
	checkSummary := strings.Join(checks, ", ")
	if len(checks) > 3 {
		checkSummary = fmt.Sprintf("%s +%d more", strings.Join(checks[:3], ", "), len(checks)-3)
	}
	body := fmt.Sprintf(
		"%d new/escalated issue(s) across %d check(s) (%s). Active total: %d.",
		len(candidates), len(checks), checkSummary, totalFindings,
	)
	return push.Message{
		Title: "SplitLedger Data Check Alert",
		Body:  truncateRunes(body, maxPushBodyRunes),
		URL:   "/",
		Tag:   "reconciliation-alert",
	}
}

func lookupAdminUserIDsByEmail(ctx context.Context, sqlDB *sql.DB, normalizedEmails []string) ([]string, error) {
	if len(normalizedEmails) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(normalizedEmails))
	args := make([]any, len(normalizedEmails))
	for i, e := range normalizedEmails {
		placeholders[i] = "?"
		args[i] = e
	}
	query := fmt.Sprintf(
		`SELECT id FROM users WHERE is_stub = 0 AND LOWER(TRIM(email)) IN (%s) ORDER BY id ASC`,
		strings.Join(placeholders, ", "),
	)
	rows, err := sqlDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

func persistReconciliationRun(
	ctx context.Context,
	sqlDB *sql.DB,
	nowStr string,
	durationMS int64,
	statusStr string,
	checks []ReconciliationCheckResultDTO,
	totalFindings int,
	findings []reconciliationFinding,
) ([]reconciliationFinding, error) {
	stateCtx, cancel := context.WithTimeout(ctx, reconciliationStateTimeout)
	defer cancel()

	checksJSONBytes, err := json.Marshal(checks)
	if err != nil {
		return nil, fmt.Errorf("marshal reconciliation checks: %w", err)
	}

	conn, err := sqlDB.Conn(stateCtx)
	if err != nil {
		return nil, fmt.Errorf("acquire reconciliation write conn: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(stateCtx, "BEGIN IMMEDIATE"); err != nil {
		return nil, fmt.Errorf("begin reconciliation state tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()

	existing := make(map[string]storedReconciliationFinding)
	rows, err := conn.QueryContext(stateCtx, `SELECT fingerprint, check_name, severity, first_seen_at, last_seen_at, COALESCE(alerted_severity, '') FROM reconciliation_findings`)
	if err != nil {
		return nil, fmt.Errorf("query existing reconciliation findings: %w", err)
	}
	for rows.Next() {
		var sf storedReconciliationFinding
		if scanErr := rows.Scan(&sf.fingerprint, &sf.check, &sf.severity, &sf.firstSeenAt, &sf.lastSeenAt, &sf.alertedSeverity); scanErr != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan existing reconciliation finding: %w", scanErr)
		}
		existing[sf.fingerprint] = sf
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate existing reconciliation findings: %w", err)
	}
	_ = rows.Close()

	if _, err := conn.ExecContext(
		stateCtx,
		`INSERT INTO reconciliation_state (id, last_run_at, duration_ms, status, checks_json, total_findings)
		 VALUES (1, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		     last_run_at = excluded.last_run_at,
		     duration_ms = excluded.duration_ms,
		     status = excluded.status,
		     checks_json = excluded.checks_json,
		     total_findings = excluded.total_findings`,
		nowStr, durationMS, statusStr, string(checksJSONBytes), totalFindings,
	); err != nil {
		return nil, fmt.Errorf("upsert reconciliation state: %w", err)
	}

	activeSet := make(map[string]struct{}, len(findings))
	var alertCandidates []reconciliationFinding
	for _, f := range findings {
		activeSet[f.fingerprint] = struct{}{}
		prev, existed := existing[f.fingerprint]
		firstSeen := nowStr
		var alertedSev sql.NullString
		if existed {
			firstSeen = prev.firstSeenAt
			if prev.alertedSeverity != "" {
				alertedSev = sql.NullString{String: prev.alertedSeverity, Valid: true}
			}
			if severityRank(f.severity) > severityRank(prev.alertedSeverity) {
				alertCandidates = append(alertCandidates, f)
			}
		} else {
			alertCandidates = append(alertCandidates, f)
		}

		var groupID, entityID sql.NullString
		if f.groupID != nil {
			groupID = sql.NullString{String: *f.groupID, Valid: true}
		}
		if f.entityID != nil {
			entityID = sql.NullString{String: *f.entityID, Valid: true}
		}
		var expectedMinor, actualMinor sql.NullInt64
		if f.expectedMinor != nil {
			expectedMinor = sql.NullInt64{Int64: *f.expectedMinor, Valid: true}
		}
		if f.actualMinor != nil {
			actualMinor = sql.NullInt64{Int64: *f.actualMinor, Valid: true}
		}

		if _, err := conn.ExecContext(
			stateCtx,
			`INSERT INTO reconciliation_findings (
				fingerprint, check_name, severity, group_id, entity_id,
				summary, expected_minor, actual_minor, first_seen_at, last_seen_at, alerted_severity
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(fingerprint) DO UPDATE SET
				check_name = excluded.check_name,
				severity = excluded.severity,
				group_id = excluded.group_id,
				entity_id = excluded.entity_id,
				summary = excluded.summary,
				expected_minor = excluded.expected_minor,
				actual_minor = excluded.actual_minor,
				last_seen_at = excluded.last_seen_at,
				alerted_severity = COALESCE(reconciliation_findings.alerted_severity, excluded.alerted_severity)`,
			f.fingerprint, f.check, f.severity, groupID, entityID,
			f.summary, expectedMinor, actualMinor, firstSeen, nowStr, alertedSev,
		); err != nil {
			return nil, fmt.Errorf("upsert reconciliation finding: %w", err)
		}
	}

	// Delete resolved findings so any future recurrence is treated as new and re-alerts.
	for fp := range existing {
		if _, stillActive := activeSet[fp]; stillActive {
			continue
		}
		if _, err := conn.ExecContext(stateCtx, `DELETE FROM reconciliation_findings WHERE fingerprint = ?`, fp); err != nil {
			return nil, fmt.Errorf("delete resolved reconciliation finding: %w", err)
		}
	}

	if _, err := conn.ExecContext(stateCtx, "COMMIT"); err != nil {
		return nil, fmt.Errorf("commit reconciliation state tx: %w", err)
	}
	committed = true
	return alertCandidates, nil
}

func markReconciliationFindingsAlerted(ctx context.Context, sqlDB *sql.DB, nowStr string, alerted []reconciliationFinding) error {
	if len(alerted) == 0 {
		return nil
	}
	markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reconciliationStateTimeout)
	defer cancel()

	conn, err := sqlDB.Conn(markCtx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(markCtx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()

	for _, f := range alerted {
		if _, err := conn.ExecContext(
			markCtx,
			`UPDATE reconciliation_findings
			 SET alerted_severity = CASE
			     WHEN alerted_severity = 'error' OR ? = 'error' THEN 'error'
			     ELSE ?
			 END
			 WHERE fingerprint = ?`,
			f.severity, f.severity, f.fingerprint,
		); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(
		markCtx,
		`UPDATE reconciliation_state SET last_alert_at = ? WHERE id = 1`,
		nowStr,
	); err != nil {
		return err
	}
	if _, err := conn.ExecContext(markCtx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

func loadReconciliationStatus(ctx context.Context, sqlDB *sql.DB) (ReconciliationStatusDTO, error) {
	out := ReconciliationStatusDTO{
		Status:   ReconciliationStatusNeverRun,
		Checks:   []ReconciliationCheckResultDTO{},
		Findings: []ReconciliationFindingDTO{},
	}

	var (
		lastRunAt   sql.NullString
		durationMS  int64
		status      string
		checksJSON  string
		total       int
		lastAlertAt sql.NullString
	)
	err := sqlDB.QueryRowContext(
		ctx,
		`SELECT last_run_at, duration_ms, status, checks_json, total_findings, last_alert_at
		 FROM reconciliation_state WHERE id = 1`,
	).Scan(&lastRunAt, &durationMS, &status, &checksJSON, &total, &lastAlertAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return out, nil
		}
		return out, err
	}

	if lastRunAt.Valid && lastRunAt.String != "" {
		v := lastRunAt.String
		out.LastRunAt = &v
	}
	out.DurationMS = durationMS
	out.Status = status
	out.TotalFindings = total
	if lastAlertAt.Valid && lastAlertAt.String != "" {
		v := lastAlertAt.String
		out.LastAlertAt = &v
	}
	if strings.TrimSpace(checksJSON) != "" {
		var checks []ReconciliationCheckResultDTO
		if err := json.Unmarshal([]byte(checksJSON), &checks); err == nil && checks != nil {
			out.Checks = checks
		}
	}

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT fingerprint, check_name, severity, group_id, entity_id,
		        summary, expected_minor, actual_minor, first_seen_at, last_seen_at
		 FROM reconciliation_findings
		 ORDER BY check_name ASC, fingerprint ASC`,
	)
	if err != nil {
		return out, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			f        ReconciliationFindingDTO
			groupID  sql.NullString
			entityID sql.NullString
			expected sql.NullInt64
			actual   sql.NullInt64
		)
		if err := rows.Scan(
			&f.Fingerprint, &f.Check, &f.Severity, &groupID, &entityID,
			&f.Summary, &expected, &actual, &f.FirstSeenAt, &f.LastSeenAt,
		); err != nil {
			return out, err
		}
		if groupID.Valid && groupID.String != "" {
			v := groupID.String
			f.GroupID = &v
		}
		if entityID.Valid && entityID.String != "" {
			v := entityID.String
			f.EntityID = &v
		}
		if expected.Valid {
			v := expected.Int64
			f.ExpectedMinor = &v
		}
		if actual.Valid {
			v := actual.Int64
			f.ActualMinor = &v
		}
		out.Findings = append(out.Findings, f)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	return out, nil
}

// --- Check 1: expense_splits_sum ---

func checkExpenseSplitsSum(ctx context.Context, sqlDB *sql.DB) (ReconciliationCheckResultDTO, []reconciliationFinding, error) {
	start := time.Now()
	acc := newCheckAccumulator("expense_splits_sum")

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT e.id, e.group_id, e.amount_minor, sp.id, sp.owed_minor
		 FROM expenses e
		 LEFT JOIN expense_splits sp ON sp.expense_id = e.id
		 WHERE e.deleted_at IS NULL
		 ORDER BY e.id ASC, sp.id ASC`,
	)
	if err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}
	defer func() { _ = rows.Close() }()

	var (
		curExpID   string
		curGroupID string
		curAmount  int64
		curSum     = new(big.Int)
		curCount   int
		hasCur     bool
	)
	flush := func() {
		if !hasCur {
			return
		}
		if curAmount <= 0 {
			acc.add(reconciliationFinding{
				fingerprint: "expense_splits_sum:invalid_amount:" + curExpID,
				severity:    ReconciliationSeverityError,
				groupID:     strPtr(curGroupID),
				entityID:    strPtr(curExpID),
				summary:     fmt.Sprintf("expense %s has non-positive amount_minor=%d", curExpID, curAmount),
				actualMinor: int64Ptr(curAmount),
			})
			return
		}
		if curCount == 0 {
			acc.add(reconciliationFinding{
				fingerprint:   "expense_splits_sum:missing_splits:" + curExpID,
				severity:      ReconciliationSeverityError,
				groupID:       strPtr(curGroupID),
				entityID:      strPtr(curExpID),
				summary:       fmt.Sprintf("expense %s has no split rows", curExpID),
				expectedMinor: int64Ptr(curAmount),
				actualMinor:   int64Ptr(0),
			})
			return
		}
		expected := big.NewInt(curAmount)
		if curSum.Cmp(expected) != 0 {
			var actualPtr *int64
			if curSum.IsInt64() {
				actualPtr = int64Ptr(curSum.Int64())
			}
			acc.add(reconciliationFinding{
				fingerprint:   "expense_splits_sum:" + curExpID,
				severity:      ReconciliationSeverityError,
				groupID:       strPtr(curGroupID),
				entityID:      strPtr(curExpID),
				summary:       fmt.Sprintf("expense %s split sum (%s) != amount_minor (%d)", curExpID, curSum.String(), curAmount),
				expectedMinor: int64Ptr(curAmount),
				actualMinor:   actualPtr,
			})
		}
	}

	for rows.Next() {
		var (
			expID   string
			groupID string
			amount  int64
			splitID sql.NullString
			owed    sql.NullInt64
		)
		if err := rows.Scan(&expID, &groupID, &amount, &splitID, &owed); err != nil {
			return ReconciliationCheckResultDTO{}, nil, err
		}
		if !hasCur || expID != curExpID {
			flush()
			curExpID = expID
			curGroupID = groupID
			curAmount = amount
			curSum.SetInt64(0)
			curCount = 0
			hasCur = true
		}
		if splitID.Valid && owed.Valid {
			curCount++
			if owed.Int64 < 0 {
				acc.add(reconciliationFinding{
					fingerprint: "expense_splits_sum:negative_split:" + splitID.String,
					severity:    ReconciliationSeverityError,
					groupID:     strPtr(groupID),
					entityID:    strPtr(expID),
					summary:     fmt.Sprintf("expense %s split %s has negative owed_minor=%d", expID, splitID.String, owed.Int64),
					actualMinor: int64Ptr(owed.Int64),
				})
			}
			curSum.Add(curSum, big.NewInt(owed.Int64))
		}
	}
	if err := rows.Err(); err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}
	flush()

	res, findings := acc.finalize(time.Since(start))
	return res, findings, nil
}

// --- Check 2: expense_items_sum ---

func checkExpenseItemsSum(ctx context.Context, sqlDB *sql.DB) (ReconciliationCheckResultDTO, []reconciliationFinding, error) {
	start := time.Now()
	acc := newCheckAccumulator("expense_items_sum")

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT e.id, e.group_id, e.split_mode, e.amount_minor, e.tax_minor, e.tip_minor,
		        i.id, i.amount_minor, i.quantity, i.allocation_mode, i.assigned_user_ids_json, i.category
		 FROM expenses e
		 INNER JOIN expense_items i ON i.expense_id = e.id
		 WHERE e.deleted_at IS NULL
		 ORDER BY e.id ASC, i.id ASC`,
	)
	if err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}
	defer func() { _ = rows.Close() }()

	var (
		curExpID   string
		curGroupID string
		curMode    string
		curAmount  int64
		curTax     int64
		curTip     int64
		curItems   []ledger.ExpenseItem
		hasCur     bool
		hasNeg     bool
		hasProp    bool
		assignedOK bool
	)
	flush := func() {
		if !hasCur {
			return
		}
		if curTax < 0 || curTip < 0 || curAmount < 0 {
			hasNeg = true
			acc.add(reconciliationFinding{
				fingerprint: "expense_items_sum:negative_header:" + curExpID,
				severity:    ReconciliationSeverityError,
				groupID:     strPtr(curGroupID),
				entityID:    strPtr(curExpID),
				summary:     fmt.Sprintf("expense %s has negative amount/tax/tip (tax=%d tip=%d)", curExpID, curTax, curTip),
				actualMinor: int64Ptr(curAmount),
			})
		}
		if hasProp && !assignedOK {
			acc.add(reconciliationFinding{
				fingerprint: "expense_items_sum:prop_zero_assigned:" + curExpID,
				severity:    ReconciliationSeverityError,
				groupID:     strPtr(curGroupID),
				entityID:    strPtr(curExpID),
				summary:     fmt.Sprintf("expense %s has proportional item(s) but assigned items subtotal is not positive", curExpID),
			})
		}
		if !hasNeg && !ledger.ItemsTotalMatches(curItems, curTax, curTip, curAmount) {
			total := ledger.SumItemsTotalBig(curItems, curTax, curTip)
			var actualPtr *int64
			if total.IsInt64() {
				actualPtr = int64Ptr(total.Int64())
			}
			sev := ReconciliationSeverityWarning
			if curMode == string(ledger.SplitItemized) {
				sev = ReconciliationSeverityError
			}
			acc.add(reconciliationFinding{
				fingerprint:   "expense_items_sum:" + curExpID,
				severity:      sev,
				groupID:       strPtr(curGroupID),
				entityID:      strPtr(curExpID),
				summary:       fmt.Sprintf("expense %s (%s) items+tax+tip (%s) != amount_minor (%d)", curExpID, curMode, total.String(), curAmount),
				expectedMinor: int64Ptr(curAmount),
				actualMinor:   actualPtr,
			})
		}
	}

	for rows.Next() {
		var (
			expID, groupID, mode, itemID        string
			allocModeRaw, assignedJSON, itemCat string
			amount, tax, tip, itemAmt           int64
			itemQty                             int64
		)
		if err := rows.Scan(&expID, &groupID, &mode, &amount, &tax, &tip, &itemID, &itemAmt, &itemQty, &allocModeRaw, &assignedJSON, &itemCat); err != nil {
			return ReconciliationCheckResultDTO{}, nil, err
		}
		if !hasCur || expID != curExpID {
			flush()
			curExpID = expID
			curGroupID = groupID
			curMode = mode
			curAmount = amount
			curTax = tax
			curTip = tip
			curItems = curItems[:0]
			hasCur = true
			hasNeg = false
			hasProp = false
			assignedOK = false
		}
		rawAllocMode := ledger.ItemAllocationMode(allocModeRaw)
		allocMode := ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(allocModeRaw)))
		if itemAmt < 0 && rawAllocMode != ledger.ItemAllocationProportional {
			hasNeg = true
			acc.add(reconciliationFinding{
				fingerprint: "expense_items_sum:negative_item:" + itemID,
				severity:    ReconciliationSeverityError,
				groupID:     strPtr(groupID),
				entityID:    strPtr(expID),
				summary:     fmt.Sprintf("expense %s item %s has negative amount_minor=%d", expID, itemID, itemAmt),
				actualMinor: int64Ptr(itemAmt),
			})
		}
		if itemQty < 1 {
			acc.add(reconciliationFinding{
				fingerprint: "expense_items_sum:invalid_qty:" + itemID,
				severity:    ReconciliationSeverityError,
				groupID:     strPtr(groupID),
				entityID:    strPtr(expID),
				summary:     fmt.Sprintf("expense %s item %s has invalid quantity=%d", expID, itemID, itemQty),
				actualMinor: int64Ptr(itemQty),
			})
		}
		if !rawAllocMode.Valid() {
			acc.add(reconciliationFinding{
				fingerprint: "expense_items_sum:invalid_alloc_mode:" + itemID,
				severity:    ReconciliationSeverityError,
				groupID:     strPtr(groupID),
				entityID:    strPtr(expID),
				summary:     fmt.Sprintf("expense %s item %s has invalid allocation_mode=%q", expID, itemID, allocModeRaw),
			})
		} else if rawAllocMode == ledger.ItemAllocationProportional {
			hasProp = true
			if len(parseStringSliceJSON(assignedJSON)) > 0 {
				acc.add(reconciliationFinding{
					fingerprint: "expense_items_sum:prop_assigned:" + itemID,
					severity:    ReconciliationSeverityError,
					groupID:     strPtr(groupID),
					entityID:    strPtr(expID),
					summary:     fmt.Sprintf("expense %s proportional item %s has non-empty assigned_user_ids", expID, itemID),
				})
			}
			if itemAmt < 0 && strings.TrimSpace(itemCat) != "" {
				catHash := shortHash(strings.ToLower(strings.TrimSpace(itemCat)))
				acc.add(reconciliationFinding{
					fingerprint: "expense_items_sum:neg_prop_category:" + itemID,
					severity:    ReconciliationSeverityError,
					groupID:     strPtr(groupID),
					entityID:    strPtr(expID),
					summary:     fmt.Sprintf("expense %s negative proportional item %s has non-empty category (hash=%s)", expID, itemID, catHash),
				})
			}
		} else if itemAmt > 0 {
			assignedOK = true
		}
		curItems = append(curItems, ledger.ExpenseItem{
			ID:             itemID,
			AmountMinor:    itemAmt,
			Quantity:       int(itemQty),
			Category:       itemCat,
			AllocationMode: allocMode,
		})
	}
	if err := rows.Err(); err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}
	flush()

	res, findings := acc.finalize(time.Since(start))
	return res, findings, nil
}

// --- Check 3: refunds_integrity ---

func checkRefundsIntegrity(ctx context.Context, sqlDB *sql.DB) (ReconciliationCheckResultDTO, []reconciliationFinding, error) {
	start := time.Now()
	acc := newCheckAccumulator("refunds_integrity")

	type parentExp struct {
		groupID     string
		amountMinor int64
	}
	parents := make(map[string]parentExp)
	expRows, err := sqlDB.QueryContext(ctx, `SELECT id, group_id, amount_minor FROM expenses`)
	if err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}
	for expRows.Next() {
		var id string
		var p parentExp
		if scanErr := expRows.Scan(&id, &p.groupID, &p.amountMinor); scanErr != nil {
			_ = expRows.Close()
			return ReconciliationCheckResultDTO{}, nil, scanErr
		}
		parents[id] = p
	}
	if err := expRows.Err(); err != nil {
		_ = expRows.Close()
		return ReconciliationCheckResultDTO{}, nil, err
	}
	_ = expRows.Close()

	type itemMeta struct {
		expenseID      string
		allocationMode string
	}
	itemByID := make(map[string]itemMeta)
	itemRows, err := sqlDB.QueryContext(ctx, `SELECT id, expense_id, allocation_mode FROM expense_items`)
	if err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}
	for itemRows.Next() {
		var itemID string
		var meta itemMeta
		if scanErr := itemRows.Scan(&itemID, &meta.expenseID, &meta.allocationMode); scanErr != nil {
			_ = itemRows.Close()
			return ReconciliationCheckResultDTO{}, nil, scanErr
		}
		itemByID[itemID] = meta
	}
	if err := itemRows.Err(); err != nil {
		_ = itemRows.Close()
		return ReconciliationCheckResultDTO{}, nil, err
	}
	_ = itemRows.Close()

	type refundRow struct {
		id                string
		groupID           string
		expenseID         string
		amountMinor       int64
		mode              string
		refundedItemsJSON string
		splitsJSON        string
	}
	var refunds []refundRow
	rRows, err := sqlDB.QueryContext(
		ctx,
		`SELECT id, group_id, expense_id, amount_minor, mode, refunded_items_json, splits_json
		 FROM refunds
		 WHERE deleted_at IS NULL
		 ORDER BY id ASC`,
	)
	if err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}
	for rRows.Next() {
		var r refundRow
		if scanErr := rRows.Scan(&r.id, &r.groupID, &r.expenseID, &r.amountMinor, &r.mode, &r.refundedItemsJSON, &r.splitsJSON); scanErr != nil {
			_ = rRows.Close()
			return ReconciliationCheckResultDTO{}, nil, scanErr
		}
		refunds = append(refunds, r)
	}
	if err := rRows.Err(); err != nil {
		_ = rRows.Close()
		return ReconciliationCheckResultDTO{}, nil, err
	}
	_ = rRows.Close()

	cumulativeByExp := make(map[string]*big.Int)
	for _, r := range refunds {
		if r.amountMinor <= 0 {
			acc.add(reconciliationFinding{
				fingerprint: "refunds_integrity:invalid_amount:" + r.id,
				severity:    ReconciliationSeverityError,
				groupID:     strPtr(r.groupID),
				entityID:    strPtr(r.id),
				summary:     fmt.Sprintf("refund %s has non-positive amount_minor=%d", r.id, r.amountMinor),
				actualMinor: int64Ptr(r.amountMinor),
			})
		}

		parent, parentExists := parents[r.expenseID]
		if !parentExists {
			acc.add(reconciliationFinding{
				fingerprint: "refunds_integrity:missing_parent:" + r.id,
				severity:    ReconciliationSeverityError,
				groupID:     strPtr(r.groupID),
				entityID:    strPtr(r.id),
				summary:     fmt.Sprintf("refund %s references missing expense %s", r.id, r.expenseID),
			})
		} else {
			if parent.groupID != r.groupID {
				acc.add(reconciliationFinding{
					fingerprint: "refunds_integrity:group_mismatch:" + r.id,
					severity:    ReconciliationSeverityError,
					groupID:     strPtr(r.groupID),
					entityID:    strPtr(r.id),
					summary:     fmt.Sprintf("refund %s group_id %s != parent expense %s group_id %s", r.id, r.groupID, r.expenseID, parent.groupID),
				})
			}
			sum := cumulativeByExp[r.expenseID]
			if sum == nil {
				sum = new(big.Int)
				cumulativeByExp[r.expenseID] = sum
			}
			sum.Add(sum, big.NewInt(r.amountMinor))
		}

		// Validate splits_json strictly.
		var splits map[string]int64
		if err := json.Unmarshal([]byte(r.splitsJSON), &splits); err != nil || len(splits) == 0 {
			acc.add(reconciliationFinding{
				fingerprint:   "refunds_integrity:invalid_splits_json:" + r.id,
				severity:      ReconciliationSeverityError,
				groupID:       strPtr(r.groupID),
				entityID:      strPtr(r.id),
				summary:       fmt.Sprintf("refund %s has invalid or empty splits_json", r.id),
				expectedMinor: int64Ptr(r.amountMinor),
			})
		} else {
			splitSum := new(big.Int)
			userIDs := make([]string, 0, len(splits))
			for uid := range splits {
				userIDs = append(userIDs, uid)
			}
			slices.Sort(userIDs)
			for _, uid := range userIDs {
				credited := splits[uid]
				if credited < 0 {
					acc.add(reconciliationFinding{
						fingerprint: fmt.Sprintf("refunds_integrity:negative_credit:%s:%s", r.id, uid),
						severity:    ReconciliationSeverityError,
						groupID:     strPtr(r.groupID),
						entityID:    strPtr(r.id),
						summary:     fmt.Sprintf("refund %s has negative credited_minor=%d for user %s", r.id, credited, uid),
						actualMinor: int64Ptr(credited),
					})
				}
				splitSum.Add(splitSum, big.NewInt(credited))
			}
			if r.amountMinor > 0 && splitSum.Cmp(big.NewInt(r.amountMinor)) != 0 {
				var actualPtr *int64
				if splitSum.IsInt64() {
					actualPtr = int64Ptr(splitSum.Int64())
				}
				acc.add(reconciliationFinding{
					fingerprint:   "refunds_integrity:splits_sum:" + r.id,
					severity:      ReconciliationSeverityError,
					groupID:       strPtr(r.groupID),
					entityID:      strPtr(r.id),
					summary:       fmt.Sprintf("refund %s splits_json sum (%s) != amount_minor (%d)", r.id, splitSum.String(), r.amountMinor),
					expectedMinor: int64Ptr(r.amountMinor),
					actualMinor:   actualPtr,
				})
			}
		}

		// Validate refunded_items_json references.
		trimmedItems := strings.TrimSpace(r.refundedItemsJSON)
		if trimmedItems == "" {
			trimmedItems = "[]"
		}
		var items []ledger.RefundItemSelection
		if err := json.Unmarshal([]byte(trimmedItems), &items); err != nil {
			acc.add(reconciliationFinding{
				fingerprint: "refunds_integrity:invalid_items_json:" + r.id,
				severity:    ReconciliationSeverityError,
				groupID:     strPtr(r.groupID),
				entityID:    strPtr(r.id),
				summary:     fmt.Sprintf("refund %s has invalid refunded_items_json", r.id),
			})
		} else {
			if r.mode == string(ledger.RefundItems) && len(items) == 0 {
				acc.add(reconciliationFinding{
					fingerprint: "refunds_integrity:empty_items:" + r.id,
					severity:    ReconciliationSeverityWarning,
					groupID:     strPtr(r.groupID),
					entityID:    strPtr(r.id),
					summary:     fmt.Sprintf("items-mode refund %s has empty refunded_items_json", r.id),
				})
			}
			for i, sel := range items {
				refKey := sel.ExpenseItemID
				if refKey == "" {
					refKey = fmt.Sprintf("idx_%d", i)
				}
				meta, exists := itemByID[sel.ExpenseItemID]
				if sel.ExpenseItemID == "" || !exists || meta.expenseID != r.expenseID {
					acc.add(reconciliationFinding{
						fingerprint: fmt.Sprintf("refunds_integrity:orphan_item:%s:%s", r.id, refKey),
						severity:    ReconciliationSeverityError,
						groupID:     strPtr(r.groupID),
						entityID:    strPtr(r.id),
						summary:     fmt.Sprintf("refund %s references missing or mismatched expense_item %s", r.id, refKey),
					})
				} else if r.mode == string(ledger.RefundItems) &&
					ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(meta.allocationMode))) == ledger.ItemAllocationProportional {
					acc.add(reconciliationFinding{
						fingerprint: fmt.Sprintf("refunds_integrity:proportional_item:%s:%s", r.id, refKey),
						severity:    ReconciliationSeverityError,
						groupID:     strPtr(r.groupID),
						entityID:    strPtr(r.id),
						summary:     fmt.Sprintf("items-mode refund %s references proportional expense_item %s", r.id, refKey),
					})
				}
				if sel.Quantity < 1 {
					acc.add(reconciliationFinding{
						fingerprint: fmt.Sprintf("refunds_integrity:invalid_item_qty:%s:%s", r.id, refKey),
						severity:    ReconciliationSeverityError,
						groupID:     strPtr(r.groupID),
						entityID:    strPtr(r.id),
						summary:     fmt.Sprintf("refund %s item %s has invalid quantity=%d", r.id, refKey, sel.Quantity),
						actualMinor: int64Ptr(int64(sel.Quantity)),
					})
				}
				if sel.AmountMinor < 0 {
					acc.add(reconciliationFinding{
						fingerprint: fmt.Sprintf("refunds_integrity:negative_item_amount:%s:%s", r.id, refKey),
						severity:    ReconciliationSeverityError,
						groupID:     strPtr(r.groupID),
						entityID:    strPtr(r.id),
						summary:     fmt.Sprintf("refund %s item %s has negative amount_minor=%d", r.id, refKey, sel.AmountMinor),
						actualMinor: int64Ptr(sel.AmountMinor),
					})
				}
			}
		}
	}

	expIDs := make([]string, 0, len(cumulativeByExp))
	for id := range cumulativeByExp {
		expIDs = append(expIDs, id)
	}
	slices.Sort(expIDs)
	for _, expID := range expIDs {
		parent := parents[expID]
		total := cumulativeByExp[expID]
		if total.Cmp(big.NewInt(parent.amountMinor)) > 0 {
			var actualPtr *int64
			if total.IsInt64() {
				actualPtr = int64Ptr(total.Int64())
			}
			acc.add(reconciliationFinding{
				fingerprint:   "refunds_integrity:over_refunded:" + expID,
				severity:      ReconciliationSeverityError,
				groupID:       strPtr(parent.groupID),
				entityID:      strPtr(expID),
				summary:       fmt.Sprintf("expense %s cumulative active refunds (%s) > amount_minor (%d)", expID, total.String(), parent.amountMinor),
				expectedMinor: int64Ptr(parent.amountMinor),
				actualMinor:   actualPtr,
			})
		}
	}

	res, findings := acc.finalize(time.Since(start))
	return res, findings, nil
}

// --- Check 4: category_icons_coverage ---

func checkCategoryIconsCoverage(ctx context.Context, sqlDB *sql.DB) (ReconciliationCheckResultDTO, []reconciliationFinding, error) {
	start := time.Now()
	acc := newCheckAccumulator("category_icons_coverage")

	rows, err := sqlDB.QueryContext(ctx, `SELECT id, categories_json, category_icons_json FROM groups ORDER BY id ASC`)
	if err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var groupID, catsJSON, iconsJSON string
		if err := rows.Scan(&groupID, &catsJSON, &iconsJSON); err != nil {
			return ReconciliationCheckResultDTO{}, nil, err
		}

		var cats []string
		if strings.TrimSpace(catsJSON) == "" {
			cats = ledger.DefaultCategories()
		} else if err := json.Unmarshal([]byte(catsJSON), &cats); err != nil {
			acc.add(reconciliationFinding{
				fingerprint: "category_icons_coverage:invalid_categories_json:" + groupID,
				severity:    ReconciliationSeverityWarning,
				groupID:     strPtr(groupID),
				entityID:    strPtr(groupID),
				summary:     fmt.Sprintf("group %s has invalid categories_json", groupID),
			})
			continue
		} else if len(cats) == 0 {
			cats = ledger.DefaultCategories()
		}

		icons := map[string]string{}
		if strings.TrimSpace(iconsJSON) != "" {
			if err := json.Unmarshal([]byte(iconsJSON), &icons); err != nil {
				acc.add(reconciliationFinding{
					fingerprint: "category_icons_coverage:invalid_icons_json:" + groupID,
					severity:    ReconciliationSeverityWarning,
					groupID:     strPtr(groupID),
					entityID:    strPtr(groupID),
					summary:     fmt.Sprintf("group %s has invalid category_icons_json", groupID),
				})
				continue
			}
		}

		lowerIcons := make(map[string]string, len(icons))
		keys := make([]string, 0, len(icons))
		for k := range icons {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			lower := strings.ToLower(strings.TrimSpace(k))
			if lower == "" {
				continue
			}
			if _, exists := lowerIcons[lower]; !exists {
				lowerIcons[lower] = icons[k]
			}
		}

		for _, cat := range cats {
			normCat := strings.ToLower(strings.TrimSpace(cat))
			if normCat == "" {
				continue
			}
			catHash := shortHash(normCat)
			rawIcon, ok := icons[cat]
			if !ok {
				rawIcon, ok = lowerIcons[normCat]
			}
			if !ok || strings.TrimSpace(rawIcon) == "" {
				acc.add(reconciliationFinding{
					fingerprint: fmt.Sprintf("category_icons_coverage:%s:%s", groupID, catHash),
					severity:    ReconciliationSeverityWarning,
					groupID:     strPtr(groupID),
					entityID:    strPtr(groupID),
					summary:     fmt.Sprintf("group %s category entry (%s) is missing an icon", groupID, catHash),
				})
				continue
			}
			if _, err := ledger.ValidateCategoryIcon(rawIcon); err != nil {
				acc.add(reconciliationFinding{
					fingerprint: fmt.Sprintf("category_icons_coverage:invalid_icon:%s:%s", groupID, catHash),
					severity:    ReconciliationSeverityWarning,
					groupID:     strPtr(groupID),
					entityID:    strPtr(groupID),
					summary:     fmt.Sprintf("group %s category entry (%s) has invalid icon", groupID, catHash),
				})
			}
		}
	}
	if err := rows.Err(); err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}

	res, findings := acc.finalize(time.Since(start))
	return res, findings, nil
}

// --- Check 5: balances_and_checkpoints ---

func checkBalancesAndCheckpoints(ctx context.Context, sqlDB *sql.DB) (ReconciliationCheckResultDTO, []reconciliationFinding, error) {
	start := time.Now()
	acc := newCheckAccumulator("balances_and_checkpoints")

	// 1. Orphaned or cross-group-mismatched adjustments.
	adjOrphanRows, err := sqlDB.QueryContext(
		ctx,
		`SELECT a.id, a.group_id, a.expense_id, a.delta_minor,
		        CASE WHEN e.id IS NULL OR e.group_id <> a.group_id THEN 1 ELSE 0 END AS bad_exp,
		        CASE WHEN bc.id IS NULL OR bc.group_id <> a.group_id OR bc.user_id <> a.affected_user_id THEN 1 ELSE 0 END AS bad_base,
		        CASE WHEN a.settled_checkpoint_id IS NOT NULL AND (sc.id IS NULL OR sc.group_id <> a.group_id OR sc.user_id <> a.affected_user_id) THEN 1 ELSE 0 END AS bad_settled
		 FROM adjustments a
		 LEFT JOIN expenses e ON e.id = a.expense_id
		 LEFT JOIN user_checkpoints bc ON bc.id = a.baseline_checkpoint_id
		 LEFT JOIN user_checkpoints sc ON sc.id = a.settled_checkpoint_id
		 WHERE e.id IS NULL
		    OR e.group_id <> a.group_id
		    OR bc.id IS NULL
		    OR bc.group_id <> a.group_id
		    OR bc.user_id <> a.affected_user_id
		    OR (a.settled_checkpoint_id IS NOT NULL AND (sc.id IS NULL OR sc.group_id <> a.group_id OR sc.user_id <> a.affected_user_id))
		    OR a.delta_minor = 0
		 ORDER BY a.id ASC`,
	)
	if err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}
	for adjOrphanRows.Next() {
		var adjID, groupID, expID string
		var delta int64
		var badExp, badBase, badSettled int
		if scanErr := adjOrphanRows.Scan(&adjID, &groupID, &expID, &delta, &badExp, &badBase, &badSettled); scanErr != nil {
			_ = adjOrphanRows.Close()
			return ReconciliationCheckResultDTO{}, nil, scanErr
		}
		acc.add(reconciliationFinding{
			fingerprint: "balances_and_checkpoints:orphan_adjustment:" + adjID,
			severity:    ReconciliationSeverityError,
			groupID:     strPtr(groupID),
			entityID:    strPtr(adjID),
			summary:     fmt.Sprintf("adjustment %s integrity failure (exp=%d base=%d settled=%d delta=%d)", adjID, badExp, badBase, badSettled, delta),
			actualMinor: int64Ptr(delta),
		})
	}
	if err := adjOrphanRows.Err(); err != nil {
		_ = adjOrphanRows.Close()
		return ReconciliationCheckResultDTO{}, nil, err
	}
	_ = adjOrphanRows.Close()

	// 2. Orphaned or mismatched expense_user_snapshots.
	snapOrphanRows, err := sqlDB.QueryContext(
		ctx,
		`SELECT s.id, COALESCE(uc.group_id, e.group_id, ''), s.expense_id, s.user_checkpoint_id
		 FROM expense_user_snapshots s
		 LEFT JOIN expenses e ON e.id = s.expense_id
		 LEFT JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
		 WHERE e.id IS NULL
		    OR uc.id IS NULL
		    OR e.group_id <> uc.group_id
		    OR s.user_id <> uc.user_id
		 ORDER BY s.id ASC`,
	)
	if err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}
	for snapOrphanRows.Next() {
		var snapID, groupID, expID, cpID string
		if scanErr := snapOrphanRows.Scan(&snapID, &groupID, &expID, &cpID); scanErr != nil {
			_ = snapOrphanRows.Close()
			return ReconciliationCheckResultDTO{}, nil, scanErr
		}
		acc.add(reconciliationFinding{
			fingerprint: "balances_and_checkpoints:orphan_expense_snapshot:" + snapID,
			severity:    ReconciliationSeverityError,
			groupID:     strPtr(groupID),
			entityID:    strPtr(snapID),
			summary:     fmt.Sprintf("expense_user_snapshot %s references invalid expense %s or checkpoint %s", snapID, expID, cpID),
		})
	}
	if err := snapOrphanRows.Err(); err != nil {
		_ = snapOrphanRows.Close()
		return ReconciliationCheckResultDTO{}, nil, err
	}
	_ = snapOrphanRows.Close()

	// 3. Orphaned or mismatched refund_user_snapshots.
	rSnapOrphanRows, err := sqlDB.QueryContext(
		ctx,
		`SELECT rs.id, COALESCE(uc.group_id, r.group_id, ''), rs.refund_id, rs.user_checkpoint_id
		 FROM refund_user_snapshots rs
		 LEFT JOIN refunds r ON r.id = rs.refund_id
		 LEFT JOIN user_checkpoints uc ON uc.id = rs.user_checkpoint_id
		 WHERE r.id IS NULL
		    OR rs.expense_id <> r.expense_id
		    OR uc.id IS NULL
		    OR r.group_id <> uc.group_id
		    OR rs.user_id <> uc.user_id
		 ORDER BY rs.id ASC`,
	)
	if err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}
	for rSnapOrphanRows.Next() {
		var snapID, groupID, refID, cpID string
		if scanErr := rSnapOrphanRows.Scan(&snapID, &groupID, &refID, &cpID); scanErr != nil {
			_ = rSnapOrphanRows.Close()
			return ReconciliationCheckResultDTO{}, nil, scanErr
		}
		acc.add(reconciliationFinding{
			fingerprint: "balances_and_checkpoints:orphan_refund_snapshot:" + snapID,
			severity:    ReconciliationSeverityError,
			groupID:     strPtr(groupID),
			entityID:    strPtr(snapID),
			summary:     fmt.Sprintf("refund_user_snapshot %s references invalid refund %s or checkpoint %s", snapID, refID, cpID),
		})
	}
	if err := rSnapOrphanRows.Err(); err != nil {
		_ = rSnapOrphanRows.Close()
		return ReconciliationCheckResultDTO{}, nil, err
	}
	_ = rSnapOrphanRows.Close()

	// 4. Orphaned or mismatched settlement_user_checkpoints.
	sucOrphanRows, err := sqlDB.QueryContext(
		ctx,
		`SELECT suc.settlement_id, suc.user_id, suc.user_checkpoint_id, COALESCE(uc.group_id, st.group_id, '')
		 FROM settlement_user_checkpoints suc
		 LEFT JOIN settlements st ON st.id = suc.settlement_id
		 LEFT JOIN user_checkpoints uc ON uc.id = suc.user_checkpoint_id
		 WHERE st.id IS NULL
		    OR uc.id IS NULL
		    OR st.group_id <> uc.group_id
		    OR suc.user_id <> uc.user_id
		 ORDER BY suc.settlement_id ASC, suc.user_id ASC`,
	)
	if err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}
	for sucOrphanRows.Next() {
		var stID, userID, cpID, groupID string
		if scanErr := sucOrphanRows.Scan(&stID, &userID, &cpID, &groupID); scanErr != nil {
			_ = sucOrphanRows.Close()
			return ReconciliationCheckResultDTO{}, nil, scanErr
		}
		acc.add(reconciliationFinding{
			fingerprint: fmt.Sprintf("balances_and_checkpoints:orphan_settlement_checkpoint:%s:%s", stID, userID),
			severity:    ReconciliationSeverityError,
			groupID:     strPtr(groupID),
			entityID:    strPtr(stID),
			summary:     fmt.Sprintf("settlement_user_checkpoint (%s, %s) references invalid settlement or checkpoint %s", stID, userID, cpID),
		})
	}
	if err := sucOrphanRows.Err(); err != nil {
		_ = sucOrphanRows.Close()
		return ReconciliationCheckResultDTO{}, nil, err
	}
	_ = sucOrphanRows.Close()

	// 5. OpenCycleNet == LifetimeNet per group member and sum(LifetimeNet) == 0 per group.
	if err := checkGroupBalanceInvariants(ctx, sqlDB, acc); err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}

	res, findings := acc.finalize(time.Since(start))
	return res, findings, nil
}

func checkGroupBalanceInvariants(ctx context.Context, sqlDB *sql.DB, acc *checkAccumulator) error {
	groupIDs := make([]string, 0)
	gRows, err := sqlDB.QueryContext(ctx, `SELECT id FROM groups ORDER BY id ASC`)
	if err != nil {
		return err
	}
	for gRows.Next() {
		var id string
		if scanErr := gRows.Scan(&id); scanErr != nil {
			_ = gRows.Close()
			return scanErr
		}
		groupIDs = append(groupIDs, id)
	}
	if err := gRows.Err(); err != nil {
		_ = gRows.Close()
		return err
	}
	_ = gRows.Close()

	if len(groupIDs) == 0 {
		return nil
	}

	type groupBalState struct {
		lifetime map[string]*big.Int
		open     map[string]*big.Int
	}
	states := make(map[string]*groupBalState, len(groupIDs))
	ensureUser := func(groupID, userID string) (*big.Int, *big.Int) {
		gs := states[groupID]
		if gs == nil {
			gs = &groupBalState{
				lifetime: make(map[string]*big.Int),
				open:     make(map[string]*big.Int),
			}
			states[groupID] = gs
		}
		lf := gs.lifetime[userID]
		if lf == nil {
			lf = new(big.Int)
			gs.lifetime[userID] = lf
		}
		op := gs.open[userID]
		if op == nil {
			op = new(big.Int)
			gs.open[userID] = op
		}
		return lf, op
	}

	// Track which (user, expense/refund/settlement) items are already snapped under a checkpoint.
	expSnaps := make(map[string]map[string]struct{})
	esRows, err := sqlDB.QueryContext(ctx, `SELECT user_id, expense_id FROM expense_user_snapshots`)
	if err != nil {
		return err
	}
	for esRows.Next() {
		var uid, expID string
		if scanErr := esRows.Scan(&uid, &expID); scanErr != nil {
			_ = esRows.Close()
			return scanErr
		}
		m := expSnaps[uid]
		if m == nil {
			m = make(map[string]struct{})
			expSnaps[uid] = m
		}
		m[expID] = struct{}{}
	}
	if err := esRows.Err(); err != nil {
		_ = esRows.Close()
		return err
	}
	_ = esRows.Close()

	refSnaps := make(map[string]map[string]struct{})
	rsRows, err := sqlDB.QueryContext(ctx, `SELECT user_id, refund_id FROM refund_user_snapshots`)
	if err != nil {
		return err
	}
	for rsRows.Next() {
		var uid, refID string
		if scanErr := rsRows.Scan(&uid, &refID); scanErr != nil {
			_ = rsRows.Close()
			return scanErr
		}
		m := refSnaps[uid]
		if m == nil {
			m = make(map[string]struct{})
			refSnaps[uid] = m
		}
		m[refID] = struct{}{}
	}
	if err := rsRows.Err(); err != nil {
		_ = rsRows.Close()
		return err
	}
	_ = rsRows.Close()

	stSnaps := make(map[string]map[string]struct{})
	ssRows, err := sqlDB.QueryContext(ctx, `SELECT user_id, settlement_id FROM settlement_user_checkpoints`)
	if err != nil {
		return err
	}
	for ssRows.Next() {
		var uid, stID string
		if scanErr := ssRows.Scan(&uid, &stID); scanErr != nil {
			_ = ssRows.Close()
			return scanErr
		}
		m := stSnaps[uid]
		if m == nil {
			m = make(map[string]struct{})
			stSnaps[uid] = m
		}
		m[stID] = struct{}{}
	}
	if err := ssRows.Err(); err != nil {
		_ = ssRows.Close()
		return err
	}
	_ = ssRows.Close()

	// Seed group members.
	gmRows, err := sqlDB.QueryContext(ctx, `SELECT group_id, user_id FROM group_members`)
	if err != nil {
		return err
	}
	for gmRows.Next() {
		var gid, uid string
		if scanErr := gmRows.Scan(&gid, &uid); scanErr != nil {
			_ = gmRows.Close()
			return scanErr
		}
		ensureUser(gid, uid)
	}
	if err := gmRows.Err(); err != nil {
		_ = gmRows.Close()
		return err
	}
	_ = gmRows.Close()

	// Active expenses: lifetime adds paid-owed; open adds paid-owed when user has no snapshot.
	expRows, err := sqlDB.QueryContext(
		ctx,
		`SELECT e.id, e.group_id, e.paid_by_user_id, e.amount_minor, sp.user_id, sp.owed_minor
		 FROM expenses e
		 LEFT JOIN expense_splits sp ON sp.expense_id = e.id
		 WHERE e.deleted_at IS NULL
		 ORDER BY e.id ASC, sp.id ASC`,
	)
	if err != nil {
		return err
	}
	var lastExpID string
	for expRows.Next() {
		var (
			expID, gid, payerID string
			amount              int64
			splitUserID         sql.NullString
			owed                sql.NullInt64
		)
		if scanErr := expRows.Scan(&expID, &gid, &payerID, &amount, &splitUserID, &owed); scanErr != nil {
			_ = expRows.Close()
			return scanErr
		}
		if expID != lastExpID {
			lastExpID = expID
			lf, op := ensureUser(gid, payerID)
			lf.Add(lf, big.NewInt(amount))
			if _, snapped := expSnaps[payerID][expID]; !snapped {
				op.Add(op, big.NewInt(amount))
			}
		}
		if splitUserID.Valid && owed.Valid {
			lf, op := ensureUser(gid, splitUserID.String)
			lf.Sub(lf, big.NewInt(owed.Int64))
			if _, snapped := expSnaps[splitUserID.String][expID]; !snapped {
				op.Sub(op, big.NewInt(owed.Int64))
			}
		}
	}
	if err := expRows.Err(); err != nil {
		_ = expRows.Close()
		return err
	}
	_ = expRows.Close()

	// Confirmed active refunds: lifetime and unsnapshotted open add credited-received.
	refRows, err := sqlDB.QueryContext(
		ctx,
		`SELECT id, group_id, received_by_user_id, amount_minor, splits_json
		 FROM refunds
		 WHERE deleted_at IS NULL AND status = 'confirmed'`,
	)
	if err != nil {
		return err
	}
	for refRows.Next() {
		var refID, gid, recvID, splitsJSON string
		var amount int64
		if scanErr := refRows.Scan(&refID, &gid, &recvID, &amount, &splitsJSON); scanErr != nil {
			_ = refRows.Close()
			return scanErr
		}
		lf, op := ensureUser(gid, recvID)
		lf.Sub(lf, big.NewInt(amount))
		if _, snapped := refSnaps[recvID][refID]; !snapped {
			op.Sub(op, big.NewInt(amount))
		}
		var splits map[string]int64
		if json.Unmarshal([]byte(splitsJSON), &splits) == nil {
			for uid, credited := range splits {
				ulf, uop := ensureUser(gid, uid)
				ulf.Add(ulf, big.NewInt(credited))
				if _, snapped := refSnaps[uid][refID]; !snapped {
					uop.Add(uop, big.NewInt(credited))
				}
			}
		}
	}
	if err := refRows.Err(); err != nil {
		_ = refRows.Close()
		return err
	}
	_ = refRows.Close()

	// Settlements: from +amount, to -amount.
	stRows, err := sqlDB.QueryContext(ctx, `SELECT id, group_id, from_user_id, to_user_id, amount_minor FROM settlements`)
	if err != nil {
		return err
	}
	for stRows.Next() {
		var stID, gid, fromID, toID string
		var amount int64
		if scanErr := stRows.Scan(&stID, &gid, &fromID, &toID, &amount); scanErr != nil {
			_ = stRows.Close()
			return scanErr
		}
		flf, fop := ensureUser(gid, fromID)
		flf.Add(flf, big.NewInt(amount))
		if _, snapped := stSnaps[fromID][stID]; !snapped {
			fop.Add(fop, big.NewInt(amount))
		}
		tlf, top := ensureUser(gid, toID)
		tlf.Sub(tlf, big.NewInt(amount))
		if _, snapped := stSnaps[toID][stID]; !snapped {
			top.Sub(top, big.NewInt(amount))
		}
	}
	if err := stRows.Err(); err != nil {
		_ = stRows.Close()
		return err
	}
	_ = stRows.Close()

	// Open adjustments contribute delta_minor to open cycle net.
	adjRows, err := sqlDB.QueryContext(
		ctx,
		`SELECT group_id, affected_user_id, delta_minor
		 FROM adjustments
		 WHERE settled_checkpoint_id IS NULL`,
	)
	if err != nil {
		return err
	}
	for adjRows.Next() {
		var gid, uid string
		var delta int64
		if scanErr := adjRows.Scan(&gid, &uid, &delta); scanErr != nil {
			_ = adjRows.Close()
			return scanErr
		}
		_, op := ensureUser(gid, uid)
		op.Add(op, big.NewInt(delta))
	}
	if err := adjRows.Err(); err != nil {
		_ = adjRows.Close()
		return err
	}
	_ = adjRows.Close()

	for _, gid := range groupIDs {
		gs := states[gid]
		if gs == nil {
			continue
		}
		groupSum := new(big.Int)
		uids := make([]string, 0, len(gs.lifetime))
		for uid := range gs.lifetime {
			uids = append(uids, uid)
		}
		slices.Sort(uids)
		for _, uid := range uids {
			lf := gs.lifetime[uid]
			op := gs.open[uid]
			groupSum.Add(groupSum, lf)
			if lf.Cmp(op) != 0 {
				var expPtr, actPtr *int64
				if lf.IsInt64() {
					expPtr = int64Ptr(lf.Int64())
				}
				if op.IsInt64() {
					actPtr = int64Ptr(op.Int64())
				}
				acc.add(reconciliationFinding{
					fingerprint:   fmt.Sprintf("balances_and_checkpoints:cycle_mismatch:%s:%s", gid, uid),
					severity:      ReconciliationSeverityError,
					groupID:       strPtr(gid),
					entityID:      strPtr(uid),
					summary:       fmt.Sprintf("group %s user %s open_cycle_net (%s) != lifetime_net (%s)", gid, uid, op.String(), lf.String()),
					expectedMinor: expPtr,
					actualMinor:   actPtr,
				})
			}
		}
		if groupSum.Sign() != 0 {
			var actPtr *int64
			if groupSum.IsInt64() {
				actPtr = int64Ptr(groupSum.Int64())
			}
			acc.add(reconciliationFinding{
				fingerprint:   "balances_and_checkpoints:group_sum_nonzero:" + gid,
				severity:      ReconciliationSeverityError,
				groupID:       strPtr(gid),
				entityID:      strPtr(gid),
				summary:       fmt.Sprintf("group %s lifetime net balances sum to %s (expected 0)", gid, groupSum.String()),
				expectedMinor: int64Ptr(0),
				actualMinor:   actPtr,
			})
		}
	}
	return nil
}

// --- Check 6: sqlite_foreign_keys ---

func checkSQLiteForeignKeys(ctx context.Context, sqlDB *sql.DB) (ReconciliationCheckResultDTO, []reconciliationFinding, error) {
	start := time.Now()
	acc := newCheckAccumulator("sqlite_foreign_keys")

	rows, err := sqlDB.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			table  string
			rowID  int64
			parent string
			fkID   int
		)
		if err := rows.Scan(&table, &rowID, &parent, &fkID); err != nil {
			return ReconciliationCheckResultDTO{}, nil, err
		}
		acc.add(reconciliationFinding{
			fingerprint: fmt.Sprintf("sqlite_foreign_keys:%s:%d:%d", table, rowID, fkID),
			severity:    ReconciliationSeverityError,
			entityID:    strPtr(fmt.Sprintf("%s:%d", table, rowID)),
			summary:     fmt.Sprintf("foreign key violation on %s rowid=%d -> %s (fk=%d)", table, rowID, parent, fkID),
		})
	}
	if err := rows.Err(); err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}

	res, findings := acc.finalize(time.Since(start))
	return res, findings, nil
}

// --- Check 7: sqlite_quick_check ---

// checkSQLiteQuickCheck runs PRAGMA quick_check(10) rather than full PRAGMA integrity_check:
// quick_check omits the expensive cross-check of every index entry against table rows and caps
// diagnostic output at 10 messages, keeping daily in-process checks lightweight while full
// integrity_check remains available offline via `task db:check`.
func checkSQLiteQuickCheck(ctx context.Context, sqlDB *sql.DB) (ReconciliationCheckResultDTO, []reconciliationFinding, error) {
	start := time.Now()
	acc := newCheckAccumulator("sqlite_quick_check")

	rows, err := sqlDB.QueryContext(ctx, fmt.Sprintf(`PRAGMA quick_check(%d);`, reconciliationQuickCheckLimit))
	if err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}
	defer func() { _ = rows.Close() }()

	var messages []string
	for rows.Next() {
		var msg string
		if err := rows.Scan(&msg); err != nil {
			return ReconciliationCheckResultDTO{}, nil, err
		}
		messages = append(messages, msg)
	}
	if err := rows.Err(); err != nil {
		return ReconciliationCheckResultDTO{}, nil, err
	}

	if len(messages) == 1 && strings.EqualFold(strings.TrimSpace(messages[0]), "ok") {
		res, findings := acc.finalize(time.Since(start))
		return res, findings, nil
	}

	for _, msg := range messages {
		trimmed := strings.TrimSpace(msg)
		if trimmed == "" || strings.EqualFold(trimmed, "ok") {
			continue
		}
		acc.add(reconciliationFinding{
			fingerprint: "sqlite_quick_check:" + shortHash(trimmed),
			severity:    ReconciliationSeverityError,
			summary:     truncateRunes(trimmed, maxQuickCheckMsgRunes),
		})
	}

	res, findings := acc.finalize(time.Since(start))
	return res, findings, nil
}
