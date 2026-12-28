-- name: ListGroupBudgets :many
SELECT group_id, scope_key, category, target_minor, alerts_enabled, updated_by_user_id, updated_at
FROM group_budgets
WHERE group_id = ?
ORDER BY scope_key ASC;

-- name: DeleteGroupBudgets :exec
DELETE FROM group_budgets
WHERE group_id = ?;

-- name: UpsertGroupBudget :exec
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
    updated_at = excluded.updated_at;

-- name: RecordBudgetAlertEvent :execrows
INSERT OR IGNORE INTO budget_alert_events (
    group_id, month, scope_key, threshold_pct, sent_at
) VALUES (
    ?, ?, ?, ?, ?
);

-- name: DeleteGroupBudgetAlertEvents :exec
DELETE FROM budget_alert_events
WHERE group_id = ?;
