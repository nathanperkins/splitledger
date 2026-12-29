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

-- name: GetPendingPushNotification :one
SELECT first_at, event_count
FROM pending_push_notifications
WHERE group_id = ? AND actor_user_id = ?;

-- name: CreatePendingPushNotification :exec
INSERT INTO pending_push_notifications (
    group_id, actor_user_id, first_at, send_after, event_count,
    actor_name, group_name, title, body, url, tag, user_urls_json
) VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?);

-- name: BumpPendingPushNotification :exec
UPDATE pending_push_notifications
SET send_after = ?, event_count = event_count + 1, actor_name = ?, group_name = ?, user_urls_json = NULL
WHERE group_id = ? AND actor_user_id = ?;

-- name: ListAllPendingPushNotifications :many
SELECT group_id, actor_user_id, first_at, send_after, event_count,
       actor_name, group_name, title, body, url, tag, user_urls_json
FROM pending_push_notifications
ORDER BY send_after ASC, group_id ASC, actor_user_id ASC;

-- name: ListDuePendingPushNotifications :many
SELECT group_id, actor_user_id, first_at, send_after, event_count,
       actor_name, group_name, title, body, url, tag, user_urls_json
FROM pending_push_notifications
WHERE send_after <= ?
ORDER BY send_after ASC, group_id ASC, actor_user_id ASC;

-- name: DeleteAllPendingPushNotifications :exec
DELETE FROM pending_push_notifications;

-- name: DeleteDuePendingPushNotifications :exec
DELETE FROM pending_push_notifications
WHERE send_after <= ?;

-- name: RequeuePendingPushNotification :exec
INSERT OR IGNORE INTO pending_push_notifications (
    group_id, actor_user_id, first_at, send_after, event_count,
    actor_name, group_name, title, body, url, tag, user_urls_json
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);
