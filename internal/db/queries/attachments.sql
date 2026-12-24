-- name: GetExpenseByReceiptURI :one
SELECT id, group_id, deleted_at
FROM expenses
WHERE receipt_uri = ?
LIMIT 1;

-- name: CreateAttachment :one
INSERT INTO attachments (
    id, group_id, uri, content_type, size_bytes, uploaded_by, created_at
) VALUES (
    ?, ?, ?, ?, ?, ?, ?
)
RETURNING id, group_id, uri, content_type, size_bytes, uploaded_by, created_at;

-- name: GetAttachmentByURI :one
SELECT id, group_id, uri, content_type, size_bytes, uploaded_by, created_at
FROM attachments
WHERE uri = ?;

-- name: DeleteAttachmentByURI :exec
DELETE FROM attachments
WHERE uri = ?;
