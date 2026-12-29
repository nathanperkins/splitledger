-- name: GetIdempotencyKey :one
SELECT user_id, group_id, scope, key, resource_id, created_at
FROM idempotency_keys
WHERE user_id = ?
  AND group_id = ?
  AND scope = ?
  AND key = ?;

-- name: InsertIdempotencyKey :exec
INSERT INTO idempotency_keys (
    user_id, group_id, scope, key, resource_id, created_at
) VALUES (
    ?, ?, ?, ?, ?, ?
);

-- name: PruneIdempotencyKeys :execrows
DELETE FROM idempotency_keys
WHERE created_at < ?;
