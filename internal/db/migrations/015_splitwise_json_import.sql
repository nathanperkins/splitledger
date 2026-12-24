-- Splitwise JSON import support: stub users, splitwise_json parser_mode, and settlement draft rows.

ALTER TABLE users
    ADD COLUMN is_stub INTEGER NOT NULL DEFAULT 0 CHECK (is_stub IN (0,1));

CREATE TABLE import_drafts_new (
    id TEXT PRIMARY KEY,
    owner_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    target_group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE RESTRICT,
    source TEXT NOT NULL CHECK (source IN ('usaa','citi','usbank','bilt','splitwise','generic','pdf')),
    parser_mode TEXT NOT NULL CHECK (parser_mode IN ('local_csv','local_pdf','gemini_pdf','mock_pdf','splitwise_json')),
    filename_hint TEXT NOT NULL DEFAULT '',
    warnings_json TEXT NOT NULL DEFAULT '[]',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

INSERT INTO import_drafts_new (
    id, owner_user_id, target_group_id, source, parser_mode,
    filename_hint, warnings_json, created_at, updated_at
)
SELECT
    id, owner_user_id, target_group_id, source, parser_mode,
    filename_hint, warnings_json, created_at, updated_at
FROM import_drafts;

CREATE TABLE import_draft_rows_new (
    id TEXT PRIMARY KEY,
    draft_id TEXT NOT NULL REFERENCES import_drafts_new(id) ON DELETE CASCADE,
    row_index INTEGER NOT NULL CHECK (row_index >= 0),
    row_date TEXT NOT NULL,
    payee TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL,
    amount_minor INTEGER NOT NULL CHECK (amount_minor > 0),
    is_refund INTEGER NOT NULL DEFAULT 0 CHECK (is_refund IN (0,1)),
    is_settlement INTEGER NOT NULL DEFAULT 0 CHECK (is_settlement IN (0,1)),
    settlement_to_user_id TEXT REFERENCES users(id) ON DELETE RESTRICT,
    settlement_method TEXT NOT NULL DEFAULT '' CHECK (settlement_method IN ('','venmo','zelle','cash','bank')),
    note TEXT NOT NULL DEFAULT '',
    category TEXT NOT NULL DEFAULT 'Other',
    tags_json TEXT NOT NULL DEFAULT '[]',
    metadata_json TEXT NOT NULL DEFAULT '{}',
    paid_by_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    split_mode TEXT NOT NULL DEFAULT 'default' CHECK (split_mode IN ('default','equal','exact','percent','shares')),
    split_config_json TEXT NOT NULL DEFAULT '{}',
    fingerprint TEXT NOT NULL,
    duplicate_of_expense_id TEXT REFERENCES expenses(id) ON DELETE SET NULL,
    duplicate_reason TEXT NOT NULL DEFAULT '',
    replace_existing INTEGER NOT NULL DEFAULT 0 CHECK (replace_existing IN (0,1)),
    replace_expense_id TEXT REFERENCES expenses(id) ON DELETE SET NULL,
    suggested_parent_expense_id TEXT REFERENCES expenses(id) ON DELETE SET NULL,
    selected INTEGER NOT NULL DEFAULT 1 CHECK (selected IN (0,1)),
    committed_at TEXT,
    committed_expense_id TEXT REFERENCES expenses(id) ON DELETE SET NULL,
    committed_refund_id TEXT REFERENCES refunds(id) ON DELETE SET NULL,
    committed_settlement_id TEXT REFERENCES settlements(id) ON DELETE SET NULL,
    UNIQUE (draft_id, row_index),
    CHECK (NOT (is_refund = 1 AND is_settlement = 1)),
    CHECK ((committed_expense_id IS NOT NULL) + (committed_refund_id IS NOT NULL) + (committed_settlement_id IS NOT NULL) <= 1)
);

INSERT INTO import_draft_rows_new (
    id, draft_id, row_index, row_date, payee, description, amount_minor,
    is_refund, is_settlement, settlement_to_user_id, settlement_method, note,
    category, tags_json, metadata_json, paid_by_user_id, split_mode, split_config_json,
    fingerprint, duplicate_of_expense_id, duplicate_reason,
    replace_existing, replace_expense_id, suggested_parent_expense_id,
    selected, committed_at, committed_expense_id, committed_refund_id, committed_settlement_id
)
SELECT
    id, draft_id, row_index, row_date, payee, description, amount_minor,
    is_refund, 0, NULL, '', '',
    category, tags_json, metadata_json, paid_by_user_id, split_mode, split_config_json,
    fingerprint, duplicate_of_expense_id, duplicate_reason,
    replace_existing, replace_expense_id, suggested_parent_expense_id,
    selected, committed_at, committed_expense_id, committed_refund_id, NULL
FROM import_draft_rows;

DROP TABLE import_draft_rows;
DROP TABLE import_drafts;

ALTER TABLE import_drafts_new RENAME TO import_drafts;
ALTER TABLE import_draft_rows_new RENAME TO import_draft_rows;

CREATE INDEX IF NOT EXISTS idx_import_drafts_owner ON import_drafts(owner_user_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_import_draft_rows_draft ON import_draft_rows(draft_id, row_index ASC);
