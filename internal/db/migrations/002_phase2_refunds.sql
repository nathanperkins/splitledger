-- Phase 2 linked refunds schema for SplitLedger (SQLite).

CREATE TABLE refunds (
    id TEXT PRIMARY KEY,
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE RESTRICT,
    expense_id TEXT NOT NULL REFERENCES expenses(id) ON DELETE RESTRICT,
    description TEXT NOT NULL,
    refund_date TEXT NOT NULL,
    amount_cents INTEGER NOT NULL CHECK (amount_cents > 0),
    currency TEXT NOT NULL DEFAULT 'USD',
    received_by_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    mode TEXT NOT NULL CHECK (mode IN ('full','items','proportional','custom')),
    refunded_items_json TEXT NOT NULL DEFAULT '[]',
    splits_json TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'confirmed' CHECK (status IN ('pending','confirmed')),
    note TEXT NOT NULL DEFAULT '',
    deleted_at TEXT,
    created_by TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX idx_refunds_group_date ON refunds(group_id, refund_date DESC, created_at DESC);
CREATE INDEX idx_refunds_expense ON refunds(expense_id);

CREATE TABLE refund_user_snapshots (
    id TEXT PRIMARY KEY,
    refund_id TEXT NOT NULL REFERENCES refunds(id) ON DELETE RESTRICT,
    expense_id TEXT NOT NULL REFERENCES expenses(id) ON DELETE RESTRICT,
    user_checkpoint_id TEXT NOT NULL REFERENCES user_checkpoints(id) ON DELETE RESTRICT,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    description TEXT NOT NULL,
    refund_date TEXT NOT NULL,
    amount_cents INTEGER NOT NULL CHECK (amount_cents > 0),
    received_by_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    credited_cents INTEGER NOT NULL CHECK (credited_cents >= 0),
    user_net_cents INTEGER NOT NULL,
    splits_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE (refund_id, user_checkpoint_id, user_id)
);

CREATE INDEX idx_refund_user_snapshots_user_refund ON refund_user_snapshots(user_id, refund_id, created_at DESC);
CREATE INDEX idx_refund_user_snapshots_checkpoint ON refund_user_snapshots(user_checkpoint_id, refund_id);
CREATE INDEX idx_refund_user_snapshots_expense ON refund_user_snapshots(expense_id);
