package reconcile

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func lookupAdminUserIDsByEmail(ctx context.Context, sqlDB *sql.DB, normalizedEmails []string) ([]string, error) {
	if len(normalizedEmails) == 0 {
		return nil, nil
	}
	wanted := make(map[string]struct{}, len(normalizedEmails))
	for _, e := range normalizedEmails {
		wanted[e] = struct{}{}
	}
	rows, err := sqlc.New(sqlDB).ListNonStubUserEmails(ctx)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, row := range rows {
		if _, ok := wanted[strings.ToLower(strings.TrimSpace(row.Email))]; ok {
			ids = append(ids, row.ID)
		}
	}
	return ids, nil
}

func persistRun(
	ctx context.Context,
	sqlDB *sql.DB,
	nowStr string,
	durationMS int64,
	statusStr string,
	checks []CheckResult,
	totalFindings int,
	findings []rawFinding,
) ([]rawFinding, error) {
	stateCtx, cancel := context.WithTimeout(ctx, stateTimeout)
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

	qtx := sqlc.New(conn)

	existingRows, err := qtx.ListReconciliationFindingStates(stateCtx)
	if err != nil {
		return nil, fmt.Errorf("query existing reconciliation findings: %w", err)
	}
	existing := make(map[string]storedFinding, len(existingRows))
	for _, row := range existingRows {
		existing[row.Fingerprint] = storedFinding{
			fingerprint:     row.Fingerprint,
			check:           row.CheckName,
			severity:        row.Severity,
			firstSeenAt:     row.FirstSeenAt,
			lastSeenAt:      row.LastSeenAt,
			alertedSeverity: row.AlertedSeverity,
		}
	}

	if err := qtx.UpsertReconciliationState(stateCtx, sqlc.UpsertReconciliationStateParams{
		LastRunAt:     sql.NullString{String: nowStr, Valid: true},
		DurationMs:    durationMS,
		Status:        statusStr,
		ChecksJson:    string(checksJSONBytes),
		TotalFindings: int64(totalFindings),
	}); err != nil {
		return nil, fmt.Errorf("upsert reconciliation state: %w", err)
	}

	activeSet := make(map[string]struct{}, len(findings))
	var alertCandidates []rawFinding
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

		if err := qtx.UpsertReconciliationFinding(stateCtx, sqlc.UpsertReconciliationFindingParams{
			Fingerprint:     f.fingerprint,
			CheckName:       f.check,
			Severity:        f.severity,
			GroupID:         groupID,
			EntityID:        entityID,
			Summary:         f.summary,
			ExpectedMinor:   expectedMinor,
			ActualMinor:     actualMinor,
			FirstSeenAt:     firstSeen,
			LastSeenAt:      nowStr,
			AlertedSeverity: alertedSev,
		}); err != nil {
			return nil, fmt.Errorf("upsert reconciliation finding: %w", err)
		}
	}

	// Delete resolved findings so any future recurrence is treated as new and re-alerts.
	for fp := range existing {
		if _, stillActive := activeSet[fp]; stillActive {
			continue
		}
		if err := qtx.DeleteReconciliationFinding(stateCtx, fp); err != nil {
			return nil, fmt.Errorf("delete resolved reconciliation finding: %w", err)
		}
	}

	if _, err := conn.ExecContext(stateCtx, "COMMIT"); err != nil {
		return nil, fmt.Errorf("commit reconciliation state tx: %w", err)
	}
	committed = true
	return alertCandidates, nil
}

func markFindingsAlerted(ctx context.Context, sqlDB *sql.DB, nowStr string, alerted []rawFinding) error {
	if len(alerted) == 0 {
		return nil
	}
	markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stateTimeout)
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

	qtx := sqlc.New(conn)
	for _, f := range alerted {
		if err := qtx.MarkReconciliationFindingAlerted(markCtx, sqlc.MarkReconciliationFindingAlertedParams{
			Severity:    f.severity,
			Fingerprint: f.fingerprint,
		}); err != nil {
			return err
		}
	}
	if err := qtx.UpdateReconciliationLastAlertAt(markCtx, sql.NullString{String: nowStr, Valid: true}); err != nil {
		return err
	}
	if _, err := conn.ExecContext(markCtx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

// LoadStatus returns the latest persisted reconciliation run summary and active findings.
func LoadStatus(ctx context.Context, sqlDB *sql.DB) (Status, error) {
	out := Status{
		Status:   StatusNeverRun,
		Checks:   []CheckResult{},
		Findings: []Finding{},
	}

	q := sqlc.New(sqlDB)
	state, err := q.GetReconciliationState(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return out, nil
		}
		return out, err
	}

	if state.LastRunAt.Valid && state.LastRunAt.String != "" {
		v := state.LastRunAt.String
		out.LastRunAt = &v
	}
	out.DurationMS = state.DurationMs
	out.Status = state.Status
	out.TotalFindings = int(state.TotalFindings)
	if state.LastAlertAt.Valid && state.LastAlertAt.String != "" {
		v := state.LastAlertAt.String
		out.LastAlertAt = &v
	}
	if strings.TrimSpace(state.ChecksJson) != "" {
		var checks []CheckResult
		if err := json.Unmarshal([]byte(state.ChecksJson), &checks); err == nil && checks != nil {
			out.Checks = checks
		}
	}

	rows, err := q.ListReconciliationFindings(ctx)
	if err != nil {
		return out, err
	}
	for _, row := range rows {
		f := Finding{
			Fingerprint: row.Fingerprint,
			Check:       row.CheckName,
			Severity:    row.Severity,
			Summary:     row.Summary,
			FirstSeenAt: row.FirstSeenAt,
			LastSeenAt:  row.LastSeenAt,
		}
		if row.GroupID.Valid && row.GroupID.String != "" {
			v := row.GroupID.String
			f.GroupID = &v
		}
		if row.EntityID.Valid && row.EntityID.String != "" {
			v := row.EntityID.String
			f.EntityID = &v
		}
		if row.ExpectedMinor.Valid {
			v := row.ExpectedMinor.Int64
			f.ExpectedMinor = &v
		}
		if row.ActualMinor.Valid {
			v := row.ActualMinor.Int64
			f.ActualMinor = &v
		}
		out.Findings = append(out.Findings, f)
	}
	return out, nil
}
