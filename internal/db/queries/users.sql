-- name: CreateUser :one
INSERT INTO users (id, email, name, avatar_url, venmo_handle, google_sub, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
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
    avatar_url = CASE WHEN CAST(sqlc.arg(avatar_url) AS TEXT) = '' THEN avatar_url ELSE CAST(sqlc.arg(avatar_url) AS TEXT) END
WHERE id = sqlc.arg(id)
  AND (google_sub IS NULL OR google_sub = '' OR google_sub = sqlc.arg(google_sub))
RETURNING *;

-- name: UpdateUserProfile :one
UPDATE users
SET name = ?,
    venmo_handle = ?
WHERE id = ?
RETURNING *;

-- name: ListUsers :many
SELECT * FROM users ORDER BY name ASC, email ASC;
