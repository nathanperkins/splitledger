-- Debounced group push notification queue (#226).

CREATE TABLE IF NOT EXISTS pending_push_notifications (
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    actor_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    first_at TEXT NOT NULL,
    send_after TEXT NOT NULL,
    event_count INTEGER NOT NULL CHECK (event_count >= 1),
    actor_name TEXT NOT NULL,
    group_name TEXT NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    url TEXT NOT NULL,
    tag TEXT NOT NULL,
    user_urls_json TEXT,
    PRIMARY KEY (group_id, actor_user_id)
);

CREATE INDEX IF NOT EXISTS idx_pending_push_send_after
    ON pending_push_notifications(send_after);
