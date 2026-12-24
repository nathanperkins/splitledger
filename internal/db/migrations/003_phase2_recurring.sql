-- Phase 2 recurring monthly bills schema for SplitLedger (SQLite).

CREATE TABLE recurring_rules (
    id TEXT PRIMARY KEY,
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE RESTRICT,
    description TEXT NOT NULL,
    icon TEXT NOT NULL DEFAULT '',
    tags_json TEXT NOT NULL DEFAULT '[]',
    amount_cents INTEGER NOT NULL CHECK (amount_cents > 0),
    currency TEXT NOT NULL DEFAULT 'USD',
    paid_by_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    split_mode TEXT NOT NULL DEFAULT 'default' CHECK (split_mode IN ('default','equal','exact','percent','shares')),
    split_config_json TEXT NOT NULL DEFAULT '{}',
    day_of_month INTEGER NOT NULL CHECK (day_of_month >= 1 AND day_of_month <= 31),
    next_run_date TEXT NOT NULL,
    active INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0,1)),
    created_by TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX idx_recurring_rules_group_due
    ON recurring_rules(group_id, active, next_run_date ASC);

CREATE INDEX IF NOT EXISTS idx_expense_user_snapshots_checkpoint
    ON expense_user_snapshots(user_checkpoint_id, expense_id);

CREATE INDEX IF NOT EXISTS idx_adjustments_group
    ON adjustments(group_id, created_at ASC);
