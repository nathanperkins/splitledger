-- name: CreateUser :one
INSERT INTO users (id, email, name, avatar_url, avatar_emoji, avatar_color, avatar_uri, venmo_handle, google_sub, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetUserByID :one
SELECT * FROM users WHERE id = ?;

-- name: GetUserByEmail :one
SELECT * FROM users WHERE email = ?;

-- name: GetUserByGoogleSub :one
SELECT * FROM users WHERE google_sub = ?;

-- name: UpdateUserGoogleLink :one
UPDATE users
SET google_sub = sqlc.arg(google_sub),
    name = CASE WHEN CAST(sqlc.arg(name) AS TEXT) = '' THEN name ELSE CAST(sqlc.arg(name) AS TEXT) END,
    avatar_url = CASE
        WHEN CAST(sqlc.arg(avatar_url) AS TEXT) = '' THEN avatar_url
        WHEN (avatar_uri IS NOT NULL AND avatar_uri <> '') OR avatar_emoji <> '' THEN avatar_url
        ELSE CAST(sqlc.arg(avatar_url) AS TEXT)
    END
WHERE id = sqlc.arg(id)
  AND (google_sub IS NULL OR google_sub = '' OR google_sub = sqlc.arg(google_sub))
RETURNING *;

-- name: UpdateUserGoogleAvatarIfUnset :one
UPDATE users
SET avatar_url = sqlc.arg(avatar_url)
WHERE id = sqlc.arg(id)
  AND (avatar_uri IS NULL OR avatar_uri = '')
  AND avatar_emoji = ''
RETURNING *;

-- name: UpdateUserProfile :one
UPDATE users
SET name = ?,
    venmo_handle = ?,
    avatar_emoji = ?,
    avatar_color = ?,
    avatar_uri = ?
WHERE id = ?
RETURNING *;

-- name: UpdateUserAvatarPhoto :one
UPDATE users
SET avatar_uri = ?
WHERE id = ?
RETURNING *;

-- name: UsersShareGroup :one
SELECT EXISTS(
    SELECT 1
    FROM group_members gm1
    INNER JOIN group_members gm2 ON gm2.group_id = gm1.group_id
    WHERE gm1.user_id = ? AND gm2.user_id = ?
) AS shares_group;

-- name: ListUsers :many
SELECT * FROM users ORDER BY name ASC, email ASC;

-- name: ListNonStubUsers :many
SELECT * FROM users WHERE is_stub = 0 ORDER BY name ASC, email ASC;

-- name: ListNonStubUserEmails :many
SELECT id, email
FROM users
WHERE is_stub = 0
ORDER BY id ASC;

-- name: CreateStubUser :one
INSERT INTO users (id, email, name, avatar_url, avatar_emoji, avatar_color, avatar_uri, venmo_handle, google_sub, is_stub, created_at)
VALUES (?, ?, ?, '', '👤', '', NULL, '', NULL, 1, ?)
RETURNING *;

-- name: DeleteOrphanStubUsers :exec
DELETE FROM users
WHERE users.is_stub = 1
  AND users.id IN (sqlc.slice(user_ids))
  AND NOT EXISTS (SELECT 1 FROM group_members gm WHERE gm.user_id = users.id)
  AND NOT EXISTS (SELECT 1 FROM import_drafts d WHERE d.owner_user_id = users.id)
  AND NOT EXISTS (SELECT 1 FROM import_draft_rows r WHERE r.paid_by_user_id = users.id OR r.settlement_to_user_id = users.id OR r.split_config_json LIKE '%' || users.id || '%')
  AND NOT EXISTS (SELECT 1 FROM expenses e WHERE e.paid_by_user_id = users.id OR e.created_by = users.id)
  AND NOT EXISTS (SELECT 1 FROM expense_splits es WHERE es.user_id = users.id)
  AND NOT EXISTS (SELECT 1 FROM expense_comments ec WHERE ec.user_id = users.id)
  AND NOT EXISTS (SELECT 1 FROM reactions re WHERE re.user_id = users.id)
  AND NOT EXISTS (SELECT 1 FROM settlements s WHERE s.from_user_id = users.id OR s.to_user_id = users.id OR s.created_by = users.id)
  AND NOT EXISTS (SELECT 1 FROM user_checkpoints uc WHERE uc.user_id = users.id)
  AND NOT EXISTS (SELECT 1 FROM settlement_user_checkpoints suc WHERE suc.user_id = users.id)
  AND NOT EXISTS (SELECT 1 FROM expense_user_snapshots eus WHERE eus.user_id = users.id OR eus.paid_by_user_id = users.id)
  AND NOT EXISTS (SELECT 1 FROM adjustments a WHERE a.affected_user_id = users.id OR a.created_by = users.id)
  AND NOT EXISTS (SELECT 1 FROM refunds rf WHERE rf.received_by_user_id = users.id OR rf.created_by = users.id)
  AND NOT EXISTS (SELECT 1 FROM refund_user_snapshots rfs WHERE rfs.user_id = users.id OR rfs.received_by_user_id = users.id)
  AND NOT EXISTS (SELECT 1 FROM recurring_rules rr WHERE rr.paid_by_user_id = users.id OR rr.created_by = users.id)
  AND NOT EXISTS (SELECT 1 FROM attachments att WHERE att.uploaded_by = users.id)
  AND NOT EXISTS (SELECT 1 FROM group_invites gi WHERE gi.created_by = users.id OR gi.accepted_by = users.id)
  AND NOT EXISTS (SELECT 1 FROM activity_logs al WHERE al.actor_user_id = users.id);

