CREATE TABLE user_notification_state (
    user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    last_seen_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

-- Seed existing non-stub users at the latest activity visible in their groups
-- (falling back to account creation time) so upgrades start at 0 unread.
-- Relies on fixed-width UTC RFC3339 timestamps (db.FixedWidthRFC3339Layout).
WITH watermarks AS (
    SELECT
        u.id AS user_id,
        COALESCE(
            (
                SELECT MAX(al.created_at)
                FROM activity_logs al
                INNER JOIN group_members gm ON gm.group_id = al.group_id
                WHERE gm.user_id = u.id
            ),
            u.created_at
        ) AS seen_at
    FROM users u
    WHERE u.is_stub = 0
)
INSERT INTO user_notification_state (user_id, last_seen_at, updated_at)
SELECT user_id, seen_at, seen_at
FROM watermarks
WHERE true
ON CONFLICT(user_id) DO NOTHING;
