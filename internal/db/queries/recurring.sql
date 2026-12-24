-- name: CreateRecurringRule :one
INSERT INTO recurring_rules (
    id, group_id, payee, description, icon, category, tags_json, amount_cents, currency,
    paid_by_user_id, split_mode, split_config_json, frequency, day_of_month, next_run_date,
    active, created_by, created_at, updated_at
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetRecurringRuleInGroup :one
SELECT * FROM recurring_rules
WHERE id = ? AND group_id = ?;

-- name: ListGroupRecurringRules :many
SELECT * FROM recurring_rules
WHERE group_id = ?
ORDER BY active DESC, next_run_date ASC, created_at ASC, rowid ASC;

-- name: ListDueRecurringRules :many
SELECT * FROM recurring_rules
WHERE group_id = ? AND active = 1 AND next_run_date <= ?
ORDER BY next_run_date ASC, created_at ASC, rowid ASC;

-- name: AdvanceRecurringRuleNextRun :one
UPDATE recurring_rules
SET next_run_date = sqlc.arg(new_next_run_date),
    updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
  AND group_id = sqlc.arg(group_id)
  AND active = 1
  AND next_run_date = sqlc.arg(expected_next_run_date)
RETURNING *;

-- name: DeactivateRecurringRule :one
UPDATE recurring_rules
SET active = 0,
    updated_at = ?
WHERE id = ? AND group_id = ? AND active = 1
RETURNING *;
