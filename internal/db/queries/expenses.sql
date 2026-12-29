-- name: CreateExpense :one
INSERT INTO expenses (
    id, group_id, payee, description, icon, category, tags_json, metadata_json,
    expense_date, amount_minor, currency, paid_by_user_id, split_mode,
    tax_minor, tip_minor, receipt_uri, import_fingerprint, recurring_rule_id, deleted_at,
    created_by, created_at, updated_at
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetExpenseByID :one
SELECT * FROM expenses WHERE id = ?;

-- name: GetExpenseInGroup :one
SELECT * FROM expenses WHERE id = ? AND group_id = ?;

-- name: UpdateExpense :one
UPDATE expenses
SET payee = ?,
    description = ?,
    icon = ?,
    category = ?,
    tags_json = ?,
    metadata_json = ?,
    expense_date = ?,
    amount_minor = ?,
    currency = ?,
    paid_by_user_id = ?,
    split_mode = ?,
    tax_minor = ?,
    tip_minor = ?,
    receipt_uri = ?,
    import_fingerprint = ?,
    updated_at = ?
WHERE id = ? AND group_id = ?
RETURNING *;

-- name: SetExpenseRecurringRule :one
UPDATE expenses
SET recurring_rule_id = ?,
    updated_at = ?
WHERE id = ? AND group_id = ? AND deleted_at IS NULL
RETURNING *;

-- name: BulkUpdateExpenseMetadata :one
UPDATE expenses
SET category = ?,
    tags_json = ?,
    metadata_json = ?,
    recurring_rule_id = ?,
    updated_at = ?
WHERE id = ? AND group_id = ? AND deleted_at IS NULL
RETURNING *;

-- name: SetExpenseFX :one
UPDATE expenses
SET currency = ?,
    original_amount_minor = ?,
    original_currency = ?,
    fx_rate = ?,
    fx_rate_date = ?,
    fx_source = ?,
    updated_at = ?
WHERE id = ? AND group_id = ? AND deleted_at IS NULL
RETURNING *;

-- name: SoftDeleteExpense :one
UPDATE expenses
SET deleted_at = ?,
    updated_at = ?
WHERE id = ? AND group_id = ? AND deleted_at IS NULL
RETURNING *;

-- name: SoftDeleteExpenseWithMetadata :execrows
UPDATE expenses
SET metadata_json = ?,
    deleted_at = ?,
    updated_at = ?
WHERE id = ? AND group_id = ? AND deleted_at IS NULL;

-- name: RestoreExpense :one
UPDATE expenses
SET deleted_at = NULL,
    updated_at = ?
WHERE id = ? AND group_id = ? AND deleted_at IS NOT NULL
RETURNING *;

-- name: ListGroupExpenses :many
SELECT * FROM expenses
WHERE group_id = ?
ORDER BY expense_date DESC, created_at DESC, rowid DESC;

-- name: ListGroupActiveExpenses :many
SELECT * FROM expenses
WHERE group_id = ? AND deleted_at IS NULL
ORDER BY expense_date DESC, created_at DESC, rowid DESC;

-- name: ListDuplicateCandidateExpenses :many
SELECT id, payee, description, expense_date, amount_minor, paid_by_user_id, import_fingerprint
FROM expenses
WHERE group_id = ?
  AND deleted_at IS NULL
  AND (
    (CAST(sqlc.arg(fingerprint) AS TEXT) <> '' AND import_fingerprint = CAST(sqlc.arg(fingerprint) AS TEXT))
    OR expense_date BETWEEN CAST(sqlc.arg(min_date) AS TEXT) AND CAST(sqlc.arg(max_date) AS TEXT)
  )
ORDER BY expense_date DESC, created_at DESC, rowid DESC;

-- name: InsertExpenseSplit :exec
INSERT INTO expense_splits (id, expense_id, user_id, owed_minor, share_value)
VALUES (?, ?, ?, ?, ?);

-- name: DeleteExpenseSplits :exec
DELETE FROM expense_splits WHERE expense_id = ?;

-- name: ListExpenseSplits :many
SELECT * FROM expense_splits
WHERE expense_id = ?
ORDER BY user_id ASC;

-- name: ListGroupExpenseSplits :many
SELECT es.*
FROM expense_splits es
INNER JOIN expenses e ON e.id = es.expense_id
WHERE e.group_id = ?
ORDER BY es.expense_id ASC, es.user_id ASC;

-- name: InsertExpenseItem :exec
INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, category, allocation_mode)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: DeleteExpenseItems :exec
DELETE FROM expense_items WHERE expense_id = ?;

-- name: ListExpenseItems :many
SELECT * FROM expense_items
WHERE expense_id = ?
ORDER BY rowid ASC;

-- name: ListGroupExpenseItems :many
SELECT ei.*
FROM expense_items ei
INNER JOIN expenses e ON e.id = ei.expense_id
WHERE e.group_id = ?
ORDER BY ei.expense_id ASC, ei.rowid ASC;

-- name: CreateExpenseComment :one
INSERT INTO expense_comments (id, expense_id, user_id, body, created_at)
VALUES (?, ?, ?, ?, ?)
RETURNING *;

-- name: GetExpenseCommentInGroup :one
SELECT c.*
FROM expense_comments c
INNER JOIN expenses e ON e.id = c.expense_id
WHERE c.id = ? AND e.group_id = ?;

-- name: ListExpenseComments :many
SELECT * FROM expense_comments
WHERE expense_id = ?
ORDER BY created_at ASC, rowid ASC;

-- name: ListGroupCommentCounts :many
SELECT c.expense_id, COUNT(*) AS comment_count
FROM expense_comments c
INNER JOIN expenses e ON e.id = c.expense_id
WHERE e.group_id = ?
GROUP BY c.expense_id;

-- name: ListGroupComments :many
SELECT c.*
FROM expense_comments c
INNER JOIN expenses e ON e.id = c.expense_id
WHERE e.group_id = ?
ORDER BY c.created_at ASC, c.rowid ASC;

-- name: AddReaction :execrows
INSERT OR IGNORE INTO reactions (id, group_id, entity_type, entity_id, user_id, emoji, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: DeleteReaction :execrows
DELETE FROM reactions
WHERE group_id = ? AND entity_type = ? AND entity_id = ? AND user_id = ? AND emoji = ?;

-- name: ListReactionsForEntity :many
SELECT * FROM reactions
WHERE group_id = ? AND entity_type = ? AND entity_id = ?
ORDER BY created_at ASC, rowid ASC;

-- name: ListGroupReactions :many
SELECT * FROM reactions
WHERE group_id = ?
ORDER BY created_at ASC, rowid ASC;
