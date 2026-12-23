-- Phase 1 core schema for SplitLedger (SQLite).

CREATE TABLE users (
    id TEXT PRIMARY KEY,
    email TEXT NOT NULL UNIQUE COLLATE NOCASE,
    name TEXT NOT NULL,
    avatar_url TEXT NOT NULL DEFAULT '',
    venmo_handle TEXT NOT NULL DEFAULT '',
    google_sub TEXT UNIQUE CHECK (google_sub IS NULL OR google_sub <> ''),
    created_at TEXT NOT NULL
);

CREATE TABLE groups (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    icon TEXT NOT NULL DEFAULT '',
    default_split_mode TEXT NOT NULL DEFAULT 'equal' CHECK (default_split_mode IN ('equal','percent','shares')),
    default_split_config_json TEXT NOT NULL DEFAULT '{}',
    simplify_debts INTEGER NOT NULL DEFAULT 1 CHECK (simplify_debts IN (0,1)),
    created_at TEXT NOT NULL
);

CREATE TABLE group_members (
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    role TEXT NOT NULL DEFAULT 'member' CHECK (role IN ('owner','member')),
    joined_at TEXT NOT NULL,
    PRIMARY KEY (group_id, user_id)
);

CREATE INDEX idx_group_members_user_id ON group_members(user_id);

CREATE TABLE expenses (
    id TEXT PRIMARY KEY,
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE RESTRICT,
    description TEXT NOT NULL,
    icon TEXT NOT NULL DEFAULT '',
    tags_json TEXT NOT NULL DEFAULT '[]',
    metadata_json TEXT NOT NULL DEFAULT '{}',
    expense_date TEXT NOT NULL,
    amount_cents INTEGER NOT NULL CHECK (amount_cents > 0),
    currency TEXT NOT NULL DEFAULT 'USD',
    paid_by_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    split_mode TEXT NOT NULL CHECK (split_mode IN ('equal','exact','percent','shares','itemized')),
    tax_cents INTEGER NOT NULL DEFAULT 0 CHECK (tax_cents >= 0),
    tip_cents INTEGER NOT NULL DEFAULT 0 CHECK (tip_cents >= 0),
    receipt_uri TEXT,
    import_fingerprint TEXT,
    deleted_at TEXT,
    created_by TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX idx_expenses_group_date ON expenses(group_id, expense_date DESC, created_at DESC);
CREATE UNIQUE INDEX idx_expenses_receipt_uri ON expenses(receipt_uri) WHERE receipt_uri IS NOT NULL;

CREATE TABLE expense_splits (
    id TEXT PRIMARY KEY,
    expense_id TEXT NOT NULL REFERENCES expenses(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    owed_cents INTEGER NOT NULL CHECK (owed_cents >= 0),
    share_value REAL NOT NULL DEFAULT 0,
    UNIQUE (expense_id, user_id)
);

CREATE TABLE expense_items (
    id TEXT PRIMARY KEY,
    expense_id TEXT NOT NULL REFERENCES expenses(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    amount_cents INTEGER NOT NULL CHECK (amount_cents >= 0),
    quantity INTEGER NOT NULL DEFAULT 1 CHECK (quantity >= 1),
    assigned_user_ids_json TEXT NOT NULL DEFAULT '[]'
);

CREATE INDEX idx_expense_items_expense_id ON expense_items(expense_id);

CREATE TABLE expense_comments (
    id TEXT PRIMARY KEY,
    expense_id TEXT NOT NULL REFERENCES expenses(id) ON DELETE RESTRICT,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    body TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE INDEX idx_expense_comments_expense_created ON expense_comments(expense_id, created_at ASC);

CREATE TABLE reactions (
    id TEXT PRIMARY KEY,
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE RESTRICT,
    entity_type TEXT NOT NULL CHECK (entity_type IN ('expense','comment')),
    entity_id TEXT NOT NULL,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    emoji TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE (entity_type, entity_id, user_id, emoji)
);

CREATE INDEX idx_reactions_entity ON reactions(group_id, entity_type, entity_id);

CREATE TABLE settlements (
    id TEXT PRIMARY KEY,
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE RESTRICT,
    from_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    to_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    amount_cents INTEGER NOT NULL CHECK (amount_cents > 0),
    method TEXT NOT NULL CHECK (method IN ('venmo','zelle','cash','bank')),
    note TEXT NOT NULL DEFAULT '',
    settled_date TEXT NOT NULL,
    created_by TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TEXT NOT NULL,
    CHECK (from_user_id <> to_user_id)
);

CREATE INDEX idx_settlements_group_date ON settlements(group_id, settled_date DESC, created_at DESC);

CREATE TABLE user_checkpoints (
    id TEXT PRIMARY KEY,
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE RESTRICT,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    settlement_id TEXT NOT NULL REFERENCES settlements(id) ON DELETE RESTRICT,
    seq INTEGER NOT NULL CHECK (seq >= 1),
    settled_date TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE (group_id, user_id, seq),
    UNIQUE (settlement_id, user_id)
);

CREATE INDEX idx_user_checkpoints_group_user_seq ON user_checkpoints(group_id, user_id, seq DESC);

CREATE TABLE settlement_user_checkpoints (
    settlement_id TEXT NOT NULL REFERENCES settlements(id) ON DELETE RESTRICT,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    user_checkpoint_id TEXT NOT NULL UNIQUE REFERENCES user_checkpoints(id) ON DELETE RESTRICT,
    PRIMARY KEY (settlement_id, user_id)
);

CREATE TABLE expense_user_snapshots (
    id TEXT PRIMARY KEY,
    expense_id TEXT NOT NULL REFERENCES expenses(id) ON DELETE RESTRICT,
    user_checkpoint_id TEXT NOT NULL REFERENCES user_checkpoints(id) ON DELETE RESTRICT,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    description TEXT NOT NULL,
    icon TEXT NOT NULL DEFAULT '',
    expense_date TEXT NOT NULL,
    total_cents INTEGER NOT NULL CHECK (total_cents >= 0),
    paid_by_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    owed_cents INTEGER NOT NULL CHECK (owed_cents >= 0),
    user_net_cents INTEGER NOT NULL,
    splits_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE (expense_id, user_checkpoint_id, user_id)
);

CREATE INDEX idx_expense_user_snapshots_user_expense ON expense_user_snapshots(user_id, expense_id, created_at DESC);

CREATE TABLE adjustments (
    id TEXT PRIMARY KEY,
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE RESTRICT,
    expense_id TEXT NOT NULL REFERENCES expenses(id) ON DELETE RESTRICT,
    affected_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    kind TEXT NOT NULL CHECK (kind IN ('edit','reversal')),
    baseline_checkpoint_id TEXT NOT NULL REFERENCES user_checkpoints(id) ON DELETE RESTRICT,
    baseline_total_cents INTEGER NOT NULL CHECK (baseline_total_cents >= 0),
    baseline_user_net_cents INTEGER NOT NULL,
    baseline_splits_json TEXT NOT NULL,
    updated_total_cents INTEGER NOT NULL CHECK (updated_total_cents >= 0),
    updated_user_net_cents INTEGER NOT NULL,
    updated_splits_json TEXT NOT NULL,
    delta_cents INTEGER NOT NULL CHECK (delta_cents <> 0),
    summary TEXT NOT NULL,
    settled_checkpoint_id TEXT REFERENCES user_checkpoints(id) ON DELETE RESTRICT,
    created_by TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE UNIQUE INDEX idx_adjustments_one_open_per_expense_user
    ON adjustments(expense_id, affected_user_id)
    WHERE settled_checkpoint_id IS NULL;

CREATE INDEX idx_adjustments_group_open
    ON adjustments(group_id, affected_user_id)
    WHERE settled_checkpoint_id IS NULL;

CREATE TABLE activity_logs (
    id TEXT PRIMARY KEY,
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE RESTRICT,
    entity_type TEXT NOT NULL,
    entity_id TEXT NOT NULL,
    action TEXT NOT NULL,
    actor_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    summary TEXT NOT NULL,
    before_json TEXT,
    after_json TEXT,
    created_at TEXT NOT NULL
);

CREATE INDEX idx_activity_logs_group_created ON activity_logs(group_id, created_at DESC);
CREATE INDEX idx_activity_logs_entity ON activity_logs(group_id, entity_type, entity_id, created_at ASC);
