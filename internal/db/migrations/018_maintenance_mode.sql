-- Singleton application maintenance mode state.

CREATE TABLE IF NOT EXISTS app_maintenance (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    enabled INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    message TEXT NOT NULL DEFAULT '',
    started_at TEXT,
    expected_duration_minutes INTEGER CHECK (expected_duration_minutes IS NULL OR expected_duration_minutes > 0),
    updated_at TEXT NOT NULL,
    updated_by_user_id TEXT REFERENCES users(id) ON DELETE SET NULL
);
