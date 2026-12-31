-- name: GetUserNotificationState :one
SELECT user_id, last_seen_at, updated_at
FROM user_notification_state
WHERE user_id = ?;

-- name: UpsertUserNotificationState :one
INSERT INTO user_notification_state (user_id, last_seen_at, updated_at)
VALUES (?, ?, ?)
ON CONFLICT(user_id) DO UPDATE SET
    last_seen_at = CASE
        WHEN excluded.last_seen_at > user_notification_state.last_seen_at THEN excluded.last_seen_at
        ELSE user_notification_state.last_seen_at
    END,
    updated_at = CASE
        WHEN excluded.updated_at > user_notification_state.updated_at THEN excluded.updated_at
        ELSE user_notification_state.updated_at
    END
RETURNING *;

-- name: CountUnreadNotificationsByGroup :many
SELECT
    al.group_id,
    COUNT(*) AS unread_count,
    CAST(MAX(al.created_at) AS TEXT) AS max_created_at
FROM group_members gm
LEFT JOIN user_notification_state uns ON uns.user_id = gm.user_id
CROSS JOIN activity_logs al
  ON al.group_id = gm.group_id
 AND al.created_at >= MAX(gm.joined_at, COALESCE(uns.last_seen_at, ''))
WHERE gm.user_id = ?
  AND al.actor_user_id <> ?
  AND (uns.last_seen_at IS NULL OR al.created_at > uns.last_seen_at)
GROUP BY al.group_id
ORDER BY al.group_id ASC;

-- name: CountTotalUnreadNotificationsForUser :one
SELECT COUNT(*) AS count
FROM group_members gm
LEFT JOIN user_notification_state uns ON uns.user_id = gm.user_id
CROSS JOIN activity_logs al
  ON al.group_id = gm.group_id
 AND al.created_at >= MAX(gm.joined_at, COALESCE(uns.last_seen_at, ''))
WHERE gm.user_id = ?
  AND al.actor_user_id <> ?
  AND (uns.last_seen_at IS NULL OR al.created_at > uns.last_seen_at);

-- name: CountUnreadNotificationsForUsers :many
SELECT
    gm.user_id,
    COUNT(*) AS unread_count
FROM group_members gm
LEFT JOIN user_notification_state uns ON uns.user_id = gm.user_id
CROSS JOIN activity_logs al
  ON al.group_id = gm.group_id
 AND al.created_at >= MAX(gm.joined_at, COALESCE(uns.last_seen_at, ''))
WHERE gm.user_id IN (sqlc.slice('user_ids'))
  AND al.actor_user_id <> gm.user_id
  AND (uns.last_seen_at IS NULL OR al.created_at > uns.last_seen_at)
GROUP BY gm.user_id;

-- name: GetLatestUnreadNotificationTimestampForUser :one
SELECT CAST(COALESCE(MAX(al.created_at), '') AS TEXT) AS max_created_at
FROM group_members gm
LEFT JOIN user_notification_state uns ON uns.user_id = gm.user_id
CROSS JOIN activity_logs al
  ON al.group_id = gm.group_id
 AND al.created_at >= MAX(gm.joined_at, COALESCE(uns.last_seen_at, ''))
WHERE gm.user_id = ?
  AND al.actor_user_id <> ?
  AND (uns.last_seen_at IS NULL OR al.created_at > uns.last_seen_at);
