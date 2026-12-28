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

-- name: ListExpenseAttachments :many
SELECT
    ea.expense_id,
    ea.attachment_uri,
    ea.position,
    ea.created_at,
    COALESCE(a.id, '') AS attachment_id,
    COALESCE(a.content_type, '') AS content_type,
    COALESCE(a.size_bytes, 0) AS size_bytes
FROM expense_attachments ea
LEFT JOIN attachments a ON a.uri = ea.attachment_uri
WHERE ea.expense_id = ?
ORDER BY ea.position ASC;

-- name: GetExpenseByAttachmentURI :one
SELECT e.id, e.group_id, e.deleted_at
FROM expense_attachments ea
JOIN expenses e ON e.id = ea.expense_id
WHERE ea.attachment_uri = ?
LIMIT 1;

-- name: InsertExpenseAttachment :exec
INSERT INTO expense_attachments (
    expense_id, attachment_uri, position, created_at
) VALUES (
    ?, ?, ?, ?
);

-- name: DeleteExpenseAttachmentsByExpense :exec
DELETE FROM expense_attachments
WHERE expense_id = ?;
