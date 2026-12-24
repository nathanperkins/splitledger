-- name: CreateGroupInvite :one
INSERT INTO group_invites (
    id, group_id, token_hash, created_by, expires_at, accepted_by, accepted_at, revoked_at, created_at
) VALUES (?, ?, ?, ?, ?, NULL, NULL, NULL, ?)
RETURNING *;

-- name: GetGroupInviteByTokenHash :one
SELECT
    gi.id,
    gi.group_id,
    gi.token_hash,
    gi.created_by,
    gi.expires_at,
    gi.accepted_by,
    gi.accepted_at,
    gi.revoked_at,
    gi.created_at,
    g.name AS group_name,
    g.icon AS group_icon,
    u.name AS invited_by_name
FROM group_invites gi
INNER JOIN groups g ON g.id = gi.group_id
INNER JOIN users u ON u.id = gi.created_by
WHERE gi.token_hash = ?;

-- name: AcceptGroupInvite :one
UPDATE group_invites
SET accepted_by = ?,
    accepted_at = ?
WHERE id = ?
  AND accepted_at IS NULL
  AND revoked_at IS NULL
  AND expires_at > ?
RETURNING *;

-- name: RevokeGroupInvite :one
UPDATE group_invites
SET revoked_at = ?
WHERE id = ?
  AND group_id = ?
  AND accepted_at IS NULL
  AND revoked_at IS NULL
RETURNING *;
