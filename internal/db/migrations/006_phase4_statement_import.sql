-- Phase 4 ephemeral statement import private drafts schema (SQLite).

CREATE TABLE import_drafts (
    id TEXT PRIMARY KEY,
    owner_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    target_group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE RESTRICT,
    source TEXT NOT NULL CHECK (source IN ('usaa','citi','usbank','bilt','splitwise','generic','pdf')),
    parser_mode TEXT NOT NULL CHECK (parser_mode IN ('local_csv','local_pdf','gemini_pdf','mock_pdf')),
    filename_hint TEXT NOT NULL DEFAULT '',
    warnings_json TEXT NOT NULL DEFAULT '[]',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_import_drafts_owner ON import_drafts(owner_user_id, updated_at DESC);

CREATE TABLE import_draft_rows (
    id TEXT PRIMARY KEY,
    draft_id TEXT NOT NULL REFERENCES import_drafts(id) ON DELETE CASCADE,
    row_index INTEGER NOT NULL CHECK (row_index >= 0),
    row_date TEXT NOT NULL,
    description TEXT NOT NULL,
    amount_cents INTEGER NOT NULL CHECK (amount_cents > 0),
    is_refund INTEGER NOT NULL DEFAULT 0 CHECK (is_refund IN (0,1)),
    tags_json TEXT NOT NULL DEFAULT '[]',
    paid_by_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    split_mode TEXT NOT NULL DEFAULT 'default' CHECK (split_mode IN ('default','equal','exact','percent','shares')),
    split_config_json TEXT NOT NULL DEFAULT '{}',
    fingerprint TEXT NOT NULL,
    duplicate_of_expense_id TEXT REFERENCES expenses(id) ON DELETE SET NULL,
    duplicate_reason TEXT NOT NULL DEFAULT '',
    suggested_parent_expense_id TEXT REFERENCES expenses(id) ON DELETE SET NULL,
    selected INTEGER NOT NULL DEFAULT 1 CHECK (selected IN (0,1)),
    committed_at TEXT,
    committed_expense_id TEXT REFERENCES expenses(id) ON DELETE SET NULL,
    committed_refund_id TEXT REFERENCES refunds(id) ON DELETE SET NULL,
    UNIQUE (draft_id, row_index),
    CHECK (NOT (committed_expense_id IS NOT NULL AND committed_refund_id IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS idx_import_draft_rows_draft ON import_draft_rows(draft_id, row_index ASC);
