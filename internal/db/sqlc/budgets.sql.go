// Hand-maintained to match internal/db/queries/budgets.sql (sqlc CLI not installed in this environment).

package sqlc

import (
	"context"
)

const listGroupBudgets = `-- name: ListGroupBudgets :many
SELECT group_id, scope_key, category, target_minor, alerts_enabled, updated_by_user_id, updated_at
FROM group_budgets
WHERE group_id = ?
ORDER BY scope_key ASC
`

func (q *Queries) ListGroupBudgets(ctx context.Context, groupID string) ([]GroupBudget, error) {
	rows, err := q.db.QueryContext(ctx, listGroupBudgets, groupID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	items := []GroupBudget{}
	for rows.Next() {
		var i GroupBudget
		if err := rows.Scan(
			&i.GroupID,
			&i.ScopeKey,
			&i.Category,
			&i.TargetMinor,
			&i.AlertsEnabled,
			&i.UpdatedByUserID,
			&i.UpdatedAt,
		); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

const deleteGroupBudgets = `-- name: DeleteGroupBudgets :exec
DELETE FROM group_budgets
WHERE group_id = ?
`

func (q *Queries) DeleteGroupBudgets(ctx context.Context, groupID string) error {
	_, err := q.db.ExecContext(ctx, deleteGroupBudgets, groupID)
	return err
}

const upsertGroupBudget = `-- name: UpsertGroupBudget :exec
INSERT INTO group_budgets (
    group_id, scope_key, category, target_minor, alerts_enabled, updated_by_user_id, updated_at
) VALUES (
    ?, ?, ?, ?, ?, ?, ?
)
ON CONFLICT(group_id, scope_key) DO UPDATE SET
    category = excluded.category,
    target_minor = excluded.target_minor,
    alerts_enabled = excluded.alerts_enabled,
    updated_by_user_id = excluded.updated_by_user_id,
    updated_at = excluded.updated_at
`

type UpsertGroupBudgetParams struct {
	GroupID         string
	ScopeKey        string
	Category        string
	TargetMinor     int64
	AlertsEnabled   int64
	UpdatedByUserID string
	UpdatedAt       string
}

func (q *Queries) UpsertGroupBudget(ctx context.Context, arg UpsertGroupBudgetParams) error {
	_, err := q.db.ExecContext(ctx, upsertGroupBudget,
		arg.GroupID,
		arg.ScopeKey,
		arg.Category,
		arg.TargetMinor,
		arg.AlertsEnabled,
		arg.UpdatedByUserID,
		arg.UpdatedAt,
	)
	return err
}

const recordBudgetAlertEvent = `-- name: RecordBudgetAlertEvent :execrows
INSERT OR IGNORE INTO budget_alert_events (
    group_id, month, scope_key, threshold_pct, sent_at
) VALUES (
    ?, ?, ?, ?, ?
)
`

type RecordBudgetAlertEventParams struct {
	GroupID      string
	Month        string
	ScopeKey     string
	ThresholdPct int64
	SentAt       string
}

func (q *Queries) RecordBudgetAlertEvent(ctx context.Context, arg RecordBudgetAlertEventParams) (int64, error) {
	res, err := q.db.ExecContext(ctx, recordBudgetAlertEvent,
		arg.GroupID,
		arg.Month,
		arg.ScopeKey,
		arg.ThresholdPct,
		arg.SentAt,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

const deleteGroupBudgetAlertEvents = `-- name: DeleteGroupBudgetAlertEvents :exec
DELETE FROM budget_alert_events
WHERE group_id = ?
`

func (q *Queries) DeleteGroupBudgetAlertEvents(ctx context.Context, groupID string) error {
	_, err := q.db.ExecContext(ctx, deleteGroupBudgetAlertEvents, groupID)
	return err
}

type GroupBudget struct {
	GroupID         string
	ScopeKey        string
	Category        string
	TargetMinor     int64
	AlertsEnabled   int64
	UpdatedByUserID string
	UpdatedAt       string
}
