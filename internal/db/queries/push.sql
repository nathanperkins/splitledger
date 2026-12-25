-- name: UpsertPushSubscription :one
INSERT INTO push_subscriptions (id, user_id, endpoint, p256dh, auth, user_agent, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(endpoint) DO UPDATE SET
    p256dh = excluded.p256dh,
    auth = excluded.auth,
    user_agent = excluded.user_agent,
    updated_at = excluded.updated_at
WHERE push_subscriptions.user_id = excluded.user_id
RETURNING *;

-- name: GetPushSubscriptionByEndpoint :one
SELECT * FROM push_subscriptions WHERE endpoint = ?;

-- name: DeletePushSubscriptionForUser :execrows
DELETE FROM push_subscriptions WHERE user_id = ? AND endpoint = ?;

-- name: DeletePushSubscriptionByID :exec
DELETE FROM push_subscriptions WHERE id = ?;

-- name: ListPushSubscriptionsForGroupMembers :many
SELECT ps.*
FROM push_subscriptions ps
INNER JOIN group_members gm ON gm.user_id = ps.user_id
WHERE gm.group_id = ?
ORDER BY ps.created_at ASC, ps.id ASC;

-- name: CountPushSubscriptionsForUser :one
SELECT COUNT(*) AS count
FROM push_subscriptions
WHERE user_id = ?;

-- name: ListPushSubscriptionsForUser :many
SELECT *
FROM push_subscriptions
WHERE user_id = ?
ORDER BY created_at ASC, id ASC;
