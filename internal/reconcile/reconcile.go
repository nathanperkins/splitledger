// Package reconcile implements read-only data integrity sweeps across the
// SplitLedger SQLite database, persisted run/finding deduplication state,
// structured PII-free logging, and Web Push alerting for administrators.
package reconcile

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/push"
)

const (
	// DefaultInterval is how often the background reconciliation sweep runs.
	DefaultInterval = 24 * time.Hour
	// DefaultInitialDelay avoids adding DB scanning work to server startup latency.
	DefaultInitialDelay = 5 * time.Minute

	tickTimeout           = 2 * time.Minute
	stateTimeout          = 5 * time.Second
	quickCheckLimit       = 10
	maxFindingsPerCheck   = 50
	maxLoggedFindings     = 20
	maxQuickCheckMsgRunes = 160
	maxPushBodyRunes      = 240

	// SeverityWarning marks non-critical drift or missing metadata.
	SeverityWarning = "warning"
	// SeverityError marks ledger, balance, or database integrity corruption.
	SeverityError = "error"

	// StatusNeverRun indicates no reconciliation sweep has completed yet.
	StatusNeverRun = "never_run"
	// StatusOK indicates the latest sweep reported zero findings.
	StatusOK = "ok"
	// StatusFindings indicates the latest sweep reported one or more findings.
	StatusFindings = "findings"
)

// Guard prevents overlapping execution between scheduled background sweeps and
// on-demand admin triggers without relying on package-level globals.
type Guard struct {
	running atomic.Bool
}

// TryAcquire marks the guard as running if it is currently idle.
func (g *Guard) TryAcquire() bool {
	if g == nil {
		return true
	}
	return g.running.CompareAndSwap(false, true)
}

// Release clears the running state so subsequent sweeps can execute.
func (g *Guard) Release() {
	if g == nil {
		return
	}
	g.running.Store(false)
}

// Config configures the daily in-process data reconciliation worker.
type Config struct {
	Interval     time.Duration
	InitialDelay time.Duration
	NowFn        func() time.Time
	Logger       *slog.Logger
	Guard        *Guard
}

// CheckResult summarizes one check executed during a reconciliation sweep.
type CheckResult struct {
	Name         string `json:"name"`
	OK           bool   `json:"ok"`
	FindingCount int    `json:"finding_count"`
	DurationMS   int64  `json:"duration_ms"`
}

// Finding describes an active persisted reconciliation finding.
// Summaries strictly exclude PII (no emails, names, descriptions, payees, or secrets).
type Finding struct {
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

// Status summarizes the latest persisted reconciliation run and active findings.
type Status struct {
	LastRunAt     *string       `json:"last_run_at"`
	DurationMS    int64         `json:"duration_ms"`
	Status        string        `json:"status"`
	Checks        []CheckResult `json:"checks"`
	Findings      []Finding     `json:"findings"`
	TotalFindings int           `json:"total_findings"`
	LastAlertAt   *string       `json:"last_alert_at"`
}

type rawFinding struct {
	fingerprint   string
	check         string
	severity      string
	groupID       *string
	entityID      *string
	summary       string
	expectedMinor *int64
	actualMinor   *int64
}

type storedFinding struct {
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
	findings []rawFinding
}

func newCheckAccumulator(name string) *checkAccumulator {
	return &checkAccumulator{name: name}
}

func (a *checkAccumulator) add(f rawFinding) {
	a.total++
	if f.check == "" {
		f.check = a.name
	}
	if len(a.findings) < maxFindingsPerCheck {
		a.findings = append(a.findings, f)
	}
}

func (a *checkAccumulator) finalize(elapsed time.Duration) (CheckResult, []rawFinding) {
	if a.total > len(a.findings) {
		omitted := a.total - len(a.findings)
		a.findings = append(a.findings, rawFinding{
			fingerprint: a.name + ":truncated",
			check:       a.name,
			severity:    SeverityWarning,
			summary:     fmt.Sprintf("%d additional finding(s) omitted (limit=%d)", omitted, maxFindingsPerCheck),
		})
	}
	return CheckResult{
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

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var count int
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

func severityRank(sev string) int {
	switch sev {
	case SeverityError:
		return 2
	case SeverityWarning:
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

// StartWorker runs daily read-only data reconciliation sweeps in a background
// goroutine until ctx is canceled. Returns a wait function that blocks until
// the worker goroutine exits cleanly.
func StartWorker(
	ctx context.Context,
	sqlDB *sql.DB,
	pushSvc *push.Service,
	adminEmails []string,
	cfg Config,
) func() {
	if sqlDB == nil {
		return func() {}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	interval := cfg.Interval
	if interval <= 0 {
		interval = DefaultInterval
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
			if !guard.TryAcquire() {
				logger.InfoContext(ctx, "reconciliation sweep skipped: another run is already in progress")
				return
			}
			defer guard.Release()

			tickCtx, cancel := context.WithTimeout(ctx, tickTimeout)
			defer cancel()
			if _, err := Run(tickCtx, sqlDB, pushSvc, adminEmails, nowFn().UTC(), logger); err != nil {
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

// Run executes all read-only data integrity checks, persists the run summary and
// active finding dedup state in SQLite, emits structured warning logs without PII
// when findings exist, and sends Web Push alerts to matching admin email users
// only for new, escalated, or recurring findings.
func Run(
	ctx context.Context,
	sqlDB *sql.DB,
	pushSvc *push.Service,
	adminEmails []string,
	now time.Time,
	logger *slog.Logger,
) (Status, error) {
	if sqlDB == nil {
		return Status{Status: StatusNeverRun, Checks: []CheckResult{}, Findings: []Finding{}}, errors.New("database is nil")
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
		fn   func(context.Context, *sql.DB) (CheckResult, []rawFinding, error)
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

	checks := make([]CheckResult, 0, len(suite))
	findings := make([]rawFinding, 0)
	totalFindings := 0
	for _, c := range suite {
		if err := ctx.Err(); err != nil {
			return Status{}, err
		}
		res, checkFindings, err := c.fn(ctx, sqlDB)
		if err != nil {
			return Status{}, fmt.Errorf("reconciliation check %s: %w", c.name, err)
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
	statusStr := StatusOK
	if totalFindings > 0 {
		statusStr = StatusFindings
	}

	// Persist run summary and compute alert candidates inside a short write transaction;
	// SQLite locks are released before any structured logging or Web Push HTTP calls.
	alertCandidates, err := persistRun(ctx, sqlDB, nowStr, durationMS, statusStr, checks, totalFindings, findings)
	if err != nil {
		return Status{}, err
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
				msg := buildAlertMessage(alertCandidates, totalFindings)
				totalSent := 0
				for _, uid := range userIDs {
					if ctx.Err() != nil {
						break
					}
					res := pushSvc.NotifyUser(ctx, uid, msg)
					totalSent += res.Sent
				}
				if totalSent > 0 {
					if markErr := markFindingsAlerted(ctx, sqlDB, nowStr, alertCandidates); markErr != nil {
						logger.WarnContext(ctx, "reconciliation mark alerted failed", "error", truncateRunes(markErr.Error(), 200))
					}
				}
			}
		}
	}

	return LoadStatus(ctx, sqlDB)
}

func uniqueCheckNames(findings []rawFinding) []string {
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

func buildAlertMessage(candidates []rawFinding, totalFindings int) push.Message {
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
