-- name: CreateRecurringRule :one
INSERT INTO recurring_rules (
    id, group_id, payee, description, icon, category, tags_json, amount_minor, currency,
    paid_by_user_id, split_mode, split_config_json, frequency, interval_count, interval_unit,
    day_of_month, next_run_date, active, created_by, created_at, updated_at
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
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

-- name: ReactivateRecurringRule :one
UPDATE recurring_rules
SET active = 1,
    next_run_date = ?,
    day_of_month = ?,
    amount_minor = ?,
    updated_at = ?
WHERE id = ? AND group_id = ? AND active = 0
RETURNING *;

-- name: UpdateRecurringRule :one
UPDATE recurring_rules
SET payee = ?,
    description = ?,
    icon = ?,
    category = ?,
    tags_json = ?,
    amount_minor = ?,
    currency = ?,
    paid_by_user_id = ?,
    split_mode = ?,
    split_config_json = ?,
    frequency = ?,
    interval_count = ?,
    interval_unit = ?,
    day_of_month = ?,
    next_run_date = ?,
    updated_at = ?
WHERE id = ? AND group_id = ?
RETURNING *;

-- name: ListRecurringRuleExpenses :many
SELECT * FROM expenses
WHERE group_id = ? AND recurring_rule_id = ? AND deleted_at IS NULL
ORDER BY expense_date DESC, created_at DESC, rowid DESC;

-- name: CountGroupRecurringRuleInstances :many
SELECT recurring_rule_id, COUNT(*) AS instance_count
FROM expenses
WHERE group_id = ? AND recurring_rule_id IS NOT NULL AND deleted_at IS NULL
GROUP BY recurring_rule_id;
