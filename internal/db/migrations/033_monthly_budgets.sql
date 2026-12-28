CREATE TABLE group_budgets (
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    scope_key TEXT NOT NULL, -- '' for overall monthly budget, lowercased category name otherwise
    category TEXT NOT NULL,  -- '' for overall monthly budget, display category name otherwise
    target_minor INTEGER NOT NULL CHECK (target_minor > 0),
    alerts_enabled INTEGER NOT NULL DEFAULT 1 CHECK (alerts_enabled IN (0, 1)),
    updated_by_user_id TEXT NOT NULL REFERENCES users(id),
    updated_at TEXT NOT NULL,
    PRIMARY KEY (group_id, scope_key)
);

CREATE TABLE budget_alert_events (
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    month TEXT NOT NULL,
    scope_key TEXT NOT NULL,
    threshold_pct INTEGER NOT NULL CHECK (threshold_pct IN (80, 100)),
    sent_at TEXT NOT NULL,
    PRIMARY KEY (group_id, month, scope_key, threshold_pct)
);
