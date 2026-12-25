-- name: CreateImportDraft :one
INSERT INTO import_drafts (
    id, owner_user_id, target_group_id, source, parser_mode,
    filename_hint, warnings_json, created_at, updated_at
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetImportDraftByID :one
SELECT * FROM import_drafts
WHERE id = ?;

-- name: CountActiveImportDraftsForOwner :one
SELECT CAST(COUNT(*) AS INTEGER) AS count
FROM import_drafts d
WHERE d.owner_user_id = ?
  AND EXISTS (
      SELECT 1 FROM import_draft_rows r
      WHERE r.draft_id = d.id AND r.committed_at IS NULL
  );

-- name: ListImportDraftsWithCountsForOwner :many
SELECT
    d.*,
    CAST(COUNT(r.id) AS INTEGER) AS total_rows,
    CAST(COALESCE(SUM(CASE WHEN r.committed_at IS NULL THEN 1 ELSE 0 END), 0) AS INTEGER) AS uncommitted_rows,
    CAST(COALESCE(SUM(CASE WHEN r.committed_at IS NOT NULL THEN 1 ELSE 0 END), 0) AS INTEGER) AS committed_rows,
    CAST(COALESCE(SUM(CASE WHEN r.committed_at IS NULL AND r.selected = 1 THEN 1 ELSE 0 END), 0) AS INTEGER) AS selected_rows,
    CAST(COALESCE(SUM(CASE WHEN r.committed_at IS NULL AND r.duplicate_of_expense_id IS NOT NULL THEN 1 ELSE 0 END), 0) AS INTEGER) AS duplicate_rows
FROM import_drafts d
LEFT JOIN import_draft_rows r ON r.draft_id = d.id
WHERE d.owner_user_id = ?
  AND (CAST(sqlc.arg(group_id) AS TEXT) = '' OR d.target_group_id = CAST(sqlc.arg(group_id) AS TEXT))
GROUP BY d.id
HAVING CAST(sqlc.arg(include_cleared) AS INTEGER) = 1
    OR COALESCE(SUM(CASE WHEN r.committed_at IS NULL THEN 1 ELSE 0 END), 0) > 0
ORDER BY d.updated_at DESC, d.rowid DESC
LIMIT 100;

-- name: TouchImportDraftUpdatedAt :exec
UPDATE import_drafts
SET updated_at = ?
WHERE id = ?;

-- name: DeleteImportDraft :exec
DELETE FROM import_drafts
WHERE id = ?;

-- name: CreateImportDraftRow :one
INSERT INTO import_draft_rows (
    id, draft_id, row_index, row_date, payee, description, amount_minor,
    is_refund, is_settlement, settlement_to_user_id, settlement_method, note,
    category, tags_json, metadata_json, paid_by_user_id, split_mode, split_config_json,
    fingerprint, duplicate_of_expense_id, duplicate_reason,
    replace_existing, replace_expense_id,
    suggested_parent_expense_id, selected, committed_at,
    committed_expense_id, committed_refund_id, committed_settlement_id,
    source_created_at, source_updated_at
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetImportDraftRow :one
SELECT * FROM import_draft_rows
WHERE id = ? AND draft_id = ?;

-- name: ListImportDraftRows :many
SELECT * FROM import_draft_rows
WHERE draft_id = ?
ORDER BY row_index ASC, rowid ASC;

-- name: ListDraftReferencedStubUserIDs :many
SELECT DISTINCT u.id
FROM users u
WHERE u.is_stub = 1
  AND EXISTS (
      SELECT 1 FROM import_draft_rows r
      WHERE r.draft_id = sqlc.arg(draft_id)
        AND (r.paid_by_user_id = u.id OR r.settlement_to_user_id = u.id)
  );

-- name: UpdateImportDraftRow :one
UPDATE import_draft_rows
SET row_date = ?,
    payee = ?,
    description = ?,
    amount_minor = ?,
    is_refund = ?,
    is_settlement = ?,
    settlement_to_user_id = ?,
    settlement_method = ?,
    note = ?,
    category = ?,
    tags_json = ?,
    metadata_json = ?,
    paid_by_user_id = ?,
    split_mode = ?,
    split_config_json = ?,
    fingerprint = ?,
    duplicate_of_expense_id = ?,
    duplicate_reason = ?,
    replace_existing = ?,
    replace_expense_id = ?,
    suggested_parent_expense_id = ?,
    selected = ?
WHERE id = ? AND draft_id = ? AND committed_at IS NULL
RETURNING *;

-- name: SetImportDraftRowFX :one
UPDATE import_draft_rows
SET currency = ?,
    original_amount_minor = ?,
    original_currency = ?,
    fx_rate = ?,
    fx_rate_date = ?,
    fx_source = ?
WHERE id = ? AND draft_id = ? AND committed_at IS NULL
RETURNING *;

-- name: MarkImportDraftRowCommitted :one
UPDATE import_draft_rows
SET committed_at = ?,
    committed_expense_id = ?,
    committed_refund_id = ?,
    committed_settlement_id = ?,
    selected = 0
WHERE id = ? AND draft_id = ? AND committed_at IS NULL
RETURNING *;

-- name: DeleteUncommittedImportDraftRow :execrows
DELETE FROM import_draft_rows
WHERE id = ? AND draft_id = ? AND committed_at IS NULL;

-- name: CountUncommittedImportDraftRows :one
SELECT CAST(COUNT(*) AS INTEGER) AS count
FROM import_draft_rows
WHERE draft_id = ? AND committed_at IS NULL;

-- name: CountCommittedImportBatchItems :one
SELECT CAST(COUNT(*) AS INTEGER) AS count
FROM import_draft_rows
WHERE draft_id = ? AND committed_at IS NOT NULL;

-- name: ListCommittedImportBatchItems :many
SELECT
    r.id AS row_id,
    r.row_index,
    r.row_date,
    r.payee,
    r.description,
    r.amount_minor,
    r.currency,
    r.is_refund,
    r.is_settlement,
    r.replace_existing,
    r.settlement_method,
    r.paid_by_user_id,
    r.settlement_to_user_id,
    r.committed_at,
    r.committed_expense_id,
    r.committed_refund_id,
    r.committed_settlement_id,
    e.id AS live_expense_id,
    e.payee AS live_expense_payee,
    e.description AS live_expense_description,
    e.expense_date AS live_expense_date,
    e.amount_minor AS live_expense_amount_minor,
    e.currency AS live_expense_currency,
    e.deleted_at AS live_expense_deleted_at,
    rf.id AS live_refund_id,
    rf.expense_id AS live_refund_expense_id,
    rf.description AS live_refund_description,
    rf.refund_date AS live_refund_date,
    rf.amount_minor AS live_refund_amount_minor,
    rf.currency AS live_refund_currency,
    rf.deleted_at AS live_refund_deleted_at,
    s.id AS live_settlement_id,
    s.from_user_id AS live_settlement_from_user_id,
    s.to_user_id AS live_settlement_to_user_id,
    s.method AS live_settlement_method,
    s.settled_date AS live_settlement_date,
    s.amount_minor AS live_settlement_amount_minor,
    s.currency AS live_settlement_currency
FROM import_draft_rows r
LEFT JOIN expenses e ON e.id = r.committed_expense_id AND e.group_id = sqlc.arg(group_id)
LEFT JOIN refunds rf ON rf.id = r.committed_refund_id AND rf.group_id = sqlc.arg(group_id)
LEFT JOIN settlements s ON s.id = r.committed_settlement_id AND s.group_id = sqlc.arg(group_id)
WHERE r.draft_id = sqlc.arg(draft_id)
  AND r.committed_at IS NOT NULL
ORDER BY r.row_date ASC, r.row_index ASC
LIMIT CAST(sqlc.arg(limit_rows) AS INTEGER) OFFSET CAST(sqlc.arg(offset_rows) AS INTEGER);
