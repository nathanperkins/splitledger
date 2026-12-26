-- name: CreateOAuthClient :one
INSERT INTO oauth_clients (
    id, client_name, client_secret_hash, redirect_uris_json, grant_types_json, scope, token_endpoint_auth_method, created_at
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetOAuthClient :one
SELECT * FROM oauth_clients WHERE id = ?;

-- name: TouchOAuthClientLastUsed :exec
UPDATE oauth_clients SET last_used_at = ? WHERE id = ?;

-- name: CreateOAuthPendingAuth :one
INSERT INTO oauth_pending_auths (
    id, client_id, redirect_uri, state, scope, code_challenge, resource, expires_at, created_at
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetOAuthPendingAuth :one
SELECT * FROM oauth_pending_auths WHERE id = ?;

-- name: ConsumeOAuthPendingAuth :one
DELETE FROM oauth_pending_auths WHERE id = ? RETURNING *;

-- name: CreateOAuthAuthCode :one
INSERT INTO oauth_auth_codes (
    code_hash, client_id, user_id, redirect_uri, scope, code_challenge, resource, expires_at, created_at
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetOAuthAuthCode :one
SELECT * FROM oauth_auth_codes WHERE code_hash = ?;

-- name: MarkOAuthAuthCodeUsed :execrows
UPDATE oauth_auth_codes
SET used_at = ?
WHERE code_hash = ? AND used_at IS NULL;

-- name: CreateOAuthToken :one
INSERT INTO oauth_tokens (
    id, client_id, user_id, source_code_hash, scope,
    access_token_hash, refresh_token_hash,
    access_expires_at, refresh_expires_at,
    created_at, last_used_at
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetOAuthTokenByAccessHash :one
SELECT * FROM oauth_tokens WHERE access_token_hash = ?;

-- name: GetOAuthTokenByRefreshHash :one
SELECT * FROM oauth_tokens WHERE refresh_token_hash = ?;

-- name: GetOAuthTokenByID :one
SELECT * FROM oauth_tokens WHERE id = ?;

-- name: RevokeOAuthTokensBySourceCodeHash :execrows
UPDATE oauth_tokens
SET revoked_at = ?
WHERE source_code_hash = ? AND revoked_at IS NULL;

-- name: RevokeOAuthTokenByID :execrows
UPDATE oauth_tokens
SET revoked_at = ?
WHERE id = ? AND client_id = ? AND revoked_at IS NULL;

-- name: RevokeOAuthTokenByIDAndUser :execrows
UPDATE oauth_tokens
SET revoked_at = ?
WHERE id = ? AND user_id = ? AND revoked_at IS NULL;

-- name: RefreshOAuthToken :execrows
UPDATE oauth_tokens
SET access_token_hash = ?,
    refresh_token_hash = ?,
    access_expires_at = ?,
    refresh_expires_at = ?,
    scope = ?,
    last_used_at = ?
WHERE id = ? AND revoked_at IS NULL AND refresh_expires_at > ? AND scope = ?;

-- name: TouchOAuthTokenLastUsed :exec
UPDATE oauth_tokens
SET last_used_at = ?
WHERE id = ? AND revoked_at IS NULL;

-- name: ListActiveOAuthTokensByUser :many
SELECT
    t.id,
    t.client_id,
    c.client_name,
    t.scope,
    t.created_at,
    t.last_used_at,
    t.refresh_expires_at
FROM oauth_tokens t
INNER JOIN oauth_clients c ON c.id = t.client_id
WHERE t.user_id = ?
  AND t.revoked_at IS NULL
  AND t.refresh_expires_at > ?
ORDER BY t.created_at DESC, t.id DESC;

-- name: DeleteExpiredOAuthPendingAuths :execrows
DELETE FROM oauth_pending_auths WHERE expires_at <= ?;

-- name: DeleteExpiredOrUsedOAuthAuthCodes :execrows
DELETE FROM oauth_auth_codes
WHERE (used_at IS NULL AND expires_at <= ?)
   OR (used_at IS NOT NULL AND used_at <= ?);

-- name: DeleteOldRevokedOrExpiredOAuthTokens :execrows
DELETE FROM oauth_tokens
WHERE (revoked_at IS NOT NULL AND revoked_at <= ?)
   OR refresh_expires_at <= ?;

-- name: DeleteUnusedOAuthClients :execrows
DELETE FROM oauth_clients
WHERE last_used_at IS NULL
  AND oauth_clients.created_at <= ?
  AND NOT EXISTS (
      SELECT 1 FROM oauth_pending_auths p
      WHERE p.client_id = oauth_clients.id AND p.expires_at > ?
  )
  AND NOT EXISTS (SELECT 1 FROM oauth_auth_codes c WHERE c.client_id = oauth_clients.id)
  AND NOT EXISTS (SELECT 1 FROM oauth_tokens t WHERE t.client_id = oauth_clients.id);

-- name: GetOAuthClientNameByGrantID :one
SELECT c.client_name
FROM oauth_tokens t
INNER JOIN oauth_clients c ON c.id = t.client_id
WHERE t.id = ?;
