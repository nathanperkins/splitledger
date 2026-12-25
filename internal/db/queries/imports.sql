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
