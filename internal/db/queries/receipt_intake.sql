-- name: GetActiveReceiptIntakeTokenByUser :one
SELECT id, user_id, token_hash, token_prefix, created_at, last_used_at, revoked_at
FROM receipt_intake_tokens
WHERE user_id = ? AND revoked_at IS NULL
ORDER BY created_at DESC
LIMIT 1;

-- name: GetActiveReceiptIntakeTokenByHash :one
SELECT id, user_id, token_hash, token_prefix, created_at, last_used_at, revoked_at
FROM receipt_intake_tokens
WHERE token_hash = ? AND revoked_at IS NULL
LIMIT 1;

-- name: CreateReceiptIntakeToken :one
INSERT INTO receipt_intake_tokens (
    id, user_id, token_hash, token_prefix, created_at
) VALUES (
    ?, ?, ?, ?, ?
)
RETURNING id, user_id, token_hash, token_prefix, created_at, last_used_at, revoked_at;

-- name: RevokeActiveReceiptIntakeTokensByUser :exec
UPDATE receipt_intake_tokens
SET revoked_at = ?
WHERE user_id = ? AND revoked_at IS NULL;

-- name: TouchReceiptIntakeTokenLastUsed :exec
UPDATE receipt_intake_tokens
SET last_used_at = ?
WHERE id = ?;

-- name: CreateStagedReceiptIntake :one
INSERT INTO staged_receipt_intakes (
    id, user_id, expires_at, created_at
) VALUES (
    ?, ?, ?, ?
)
RETURNING id, user_id, expires_at, consumed_at, created_at;

-- name: CreateStagedReceiptIntakeFile :exec
INSERT INTO staged_receipt_intake_files (
    id, intake_id, sort_order, filename, content_type, size_bytes, storage_uri
) VALUES (
    ?, ?, ?, ?, ?, ?, ?
);

-- name: GetStagedReceiptIntakeByID :one
SELECT id, user_id, expires_at, consumed_at, created_at
FROM staged_receipt_intakes
WHERE id = ?;

-- name: ListStagedReceiptIntakeFiles :many
SELECT id, intake_id, sort_order, filename, content_type, size_bytes, storage_uri
FROM staged_receipt_intake_files
WHERE intake_id = ?
ORDER BY sort_order ASC;

-- name: MarkStagedReceiptIntakeConsumed :exec
UPDATE staged_receipt_intakes
SET consumed_at = ?
WHERE id = ? AND consumed_at IS NULL;

-- name: DeleteStagedReceiptIntakeFile :exec
DELETE FROM staged_receipt_intake_files
WHERE intake_id = ? AND id = ?;

-- name: DeleteExpiredStagedReceiptIntakesByUser :many
DELETE FROM staged_receipt_intakes
WHERE user_id = ? AND (expires_at <= ? OR consumed_at IS NOT NULL)
RETURNING id;
