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
