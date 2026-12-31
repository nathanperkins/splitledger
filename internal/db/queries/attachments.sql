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

-- name: GetRefundByReceiptURI :one
SELECT id, group_id, deleted_at
FROM refunds
WHERE receipt_uri = ?
LIMIT 1;

-- name: GetRefundByAttachmentURI :one
SELECT r.id, r.group_id, r.deleted_at
FROM refund_attachments ra
JOIN refunds r ON r.id = ra.refund_id
WHERE ra.attachment_uri = ?
LIMIT 1;

-- name: ListRefundAttachments :many
SELECT
    ra.refund_id,
    ra.attachment_uri,
    ra.position,
    ra.created_at,
    COALESCE(a.id, '') AS attachment_id,
    COALESCE(a.content_type, '') AS content_type,
    COALESCE(a.size_bytes, 0) AS size_bytes
FROM refund_attachments ra
LEFT JOIN attachments a ON a.uri = ra.attachment_uri
WHERE ra.refund_id = ?
ORDER BY ra.position ASC;

-- name: ListExpenseRefundAttachments :many
SELECT
    ra.refund_id,
    ra.attachment_uri,
    ra.position,
    ra.created_at,
    COALESCE(a.id, '') AS attachment_id,
    COALESCE(a.content_type, '') AS content_type,
    COALESCE(a.size_bytes, 0) AS size_bytes
FROM refund_attachments ra
JOIN refunds r ON r.id = ra.refund_id
LEFT JOIN attachments a ON a.uri = ra.attachment_uri
WHERE r.group_id = ? AND r.expense_id = ?
ORDER BY ra.refund_id ASC, ra.position ASC;

-- name: ListGroupRefundAttachments :many
SELECT
    ra.refund_id,
    ra.attachment_uri,
    ra.position,
    ra.created_at,
    COALESCE(a.id, '') AS attachment_id,
    COALESCE(a.content_type, '') AS content_type,
    COALESCE(a.size_bytes, 0) AS size_bytes
FROM refund_attachments ra
JOIN refunds r ON r.id = ra.refund_id
LEFT JOIN attachments a ON a.uri = ra.attachment_uri
WHERE r.group_id = ?
ORDER BY ra.refund_id ASC, ra.position ASC;

-- name: InsertRefundAttachment :exec
INSERT INTO refund_attachments (
    refund_id, attachment_uri, position, created_at
) VALUES (
    ?, ?, ?, ?
);

-- name: DeleteRefundAttachmentsByRefund :exec
DELETE FROM refund_attachments
WHERE refund_id = ?;

-- name: ListAllExpenseReceiptURIs :many
SELECT receipt_uri
FROM expenses
WHERE receipt_uri IS NOT NULL AND receipt_uri <> '';

-- name: ListAllExpenseAttachmentURIs :many
SELECT attachment_uri
FROM expense_attachments
WHERE attachment_uri <> '';

-- name: ListAllRefundReceiptURIs :many
SELECT receipt_uri
FROM refunds
WHERE receipt_uri IS NOT NULL AND receipt_uri <> '';

-- name: ListAllRefundAttachmentURIs :many
SELECT attachment_uri
FROM refund_attachments
WHERE attachment_uri <> '';

-- name: ListAllUserAvatarURIs :many
SELECT avatar_uri
FROM users
WHERE avatar_uri IS NOT NULL AND avatar_uri <> '';

-- name: ListAttachmentCreatedAt :many
SELECT uri, created_at
FROM attachments;

-- name: CountAttachmentReferences :one
SELECT CAST(
    (SELECT COUNT(*) FROM expenses WHERE receipt_uri = CAST(sqlc.arg(uri) AS TEXT)) +
    (SELECT COUNT(*) FROM expense_attachments WHERE attachment_uri = CAST(sqlc.arg(uri) AS TEXT)) +
    (SELECT COUNT(*) FROM refunds WHERE receipt_uri = CAST(sqlc.arg(uri) AS TEXT)) +
    (SELECT COUNT(*) FROM refund_attachments WHERE attachment_uri = CAST(sqlc.arg(uri) AS TEXT)) +
    (SELECT COUNT(*) FROM users WHERE avatar_uri = CAST(sqlc.arg(uri) AS TEXT))
    AS INTEGER
) AS ref_count;

-- name: DeleteUnreferencedAttachmentIfMatch :execrows
DELETE FROM attachments
WHERE attachments.uri = sqlc.arg(uri) AND attachments.created_at = sqlc.arg(created_at)
  AND NOT EXISTS (SELECT 1 FROM expenses WHERE receipt_uri = sqlc.arg(uri))
  AND NOT EXISTS (SELECT 1 FROM expense_attachments WHERE attachment_uri = sqlc.arg(uri))
  AND NOT EXISTS (SELECT 1 FROM refunds WHERE receipt_uri = sqlc.arg(uri))
  AND NOT EXISTS (SELECT 1 FROM refund_attachments WHERE attachment_uri = sqlc.arg(uri))
  AND NOT EXISTS (SELECT 1 FROM users WHERE avatar_uri = sqlc.arg(uri));

-- name: CountAttachmentsByURI :one
SELECT CAST(COUNT(*) AS INTEGER) AS count
FROM attachments
WHERE uri = ?;
