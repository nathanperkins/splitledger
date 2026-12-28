-- Share-to-SplitLedger receipt intake tokens and short-lived staged uploads (#349).

CREATE TABLE IF NOT EXISTS receipt_intake_tokens (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    token_prefix TEXT NOT NULL,
    created_at TEXT NOT NULL,
    last_used_at TEXT,
    revoked_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_receipt_intake_tokens_user_active
    ON receipt_intake_tokens(user_id, revoked_at);

CREATE TABLE IF NOT EXISTS staged_receipt_intakes (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at TEXT NOT NULL,
    consumed_at TEXT,
    created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_staged_receipt_intakes_user
    ON staged_receipt_intakes(user_id, created_at);

CREATE INDEX IF NOT EXISTS idx_staged_receipt_intakes_expires
    ON staged_receipt_intakes(expires_at);

CREATE TABLE IF NOT EXISTS staged_receipt_intake_files (
    id TEXT PRIMARY KEY,
    intake_id TEXT NOT NULL REFERENCES staged_receipt_intakes(id) ON DELETE CASCADE,
    sort_order INTEGER NOT NULL CHECK (sort_order >= 0),
    filename TEXT NOT NULL,
    content_type TEXT NOT NULL,
    size_bytes INTEGER NOT NULL,
    storage_uri TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_staged_receipt_intake_files_intake
    ON staged_receipt_intake_files(intake_id, sort_order);
