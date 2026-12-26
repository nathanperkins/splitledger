-- no-foreign-keys
-- Allow dedicated 'personal' split_mode on expenses, recurring_rules, and import_draft_rows.
-- Numbered 023 to avoid colliding with PR #200 (022_oauth_mcp.sql).
-- groups.default_split_mode intentionally stays ('equal','percent','shares').

CREATE TABLE recurring_rules_new (
    id TEXT PRIMARY KEY,
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE RESTRICT,
    description TEXT NOT NULL,
    icon TEXT NOT NULL DEFAULT '',
    tags_json TEXT NOT NULL DEFAULT '[]',
    amount_minor INTEGER NOT NULL CHECK (amount_minor > 0),
    currency TEXT NOT NULL DEFAULT 'USD',
    paid_by_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    split_mode TEXT NOT NULL DEFAULT 'default' CHECK (split_mode IN ('default','equal','exact','percent','shares','personal')),
    split_config_json TEXT NOT NULL DEFAULT '{}',
    day_of_month INTEGER NOT NULL CHECK (day_of_month >= 1 AND day_of_month <= 31),
    next_run_date TEXT NOT NULL,
    active INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0,1)),
    created_by TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    category TEXT NOT NULL DEFAULT 'Other',
    payee TEXT NOT NULL DEFAULT '',
    frequency TEXT NOT NULL DEFAULT 'monthly' CHECK (frequency IN ('weekly','biweekly','monthly','quarterly','yearly'))
);

INSERT INTO recurring_rules_new (
    id, group_id, description, icon, tags_json, amount_minor, currency,
    paid_by_user_id, split_mode, split_config_json, day_of_month, next_run_date,
    active, created_by, created_at, updated_at, category, payee, frequency
)
SELECT
    id, group_id, description, icon, tags_json, amount_minor, currency,
    paid_by_user_id, split_mode, split_config_json, day_of_month, next_run_date,
    active, created_by, created_at, updated_at, category, payee, frequency
FROM recurring_rules;

DROP TABLE recurring_rules;
ALTER TABLE recurring_rules_new RENAME TO recurring_rules;

CREATE INDEX idx_recurring_rules_group_due
    ON recurring_rules(group_id, active, next_run_date ASC);

CREATE TABLE expenses_new (
    id TEXT PRIMARY KEY,
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE RESTRICT,
    description TEXT NOT NULL,
    icon TEXT NOT NULL DEFAULT '',
    tags_json TEXT NOT NULL DEFAULT '[]',
    metadata_json TEXT NOT NULL DEFAULT '{}',
    expense_date TEXT NOT NULL,
    amount_minor INTEGER NOT NULL CHECK (amount_minor > 0),
    currency TEXT NOT NULL DEFAULT 'USD',
    paid_by_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    split_mode TEXT NOT NULL CHECK (split_mode IN ('equal','exact','percent','shares','itemized','personal')),
    tax_minor INTEGER NOT NULL DEFAULT 0 CHECK (tax_minor >= 0),
    tip_minor INTEGER NOT NULL DEFAULT 0 CHECK (tip_minor >= 0),
    receipt_uri TEXT,
    import_fingerprint TEXT,
    deleted_at TEXT,
    created_by TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    category TEXT NOT NULL DEFAULT 'Other',
    payee TEXT NOT NULL DEFAULT '',
    recurring_rule_id TEXT REFERENCES recurring_rules(id) ON DELETE SET NULL,
    original_amount_minor INTEGER CHECK (original_amount_minor IS NULL OR original_amount_minor > 0),
    original_currency TEXT CHECK (original_currency IS NULL OR original_currency IN ('USD', 'JPY')),
    fx_rate TEXT,
    fx_rate_date TEXT,
    fx_source TEXT NOT NULL DEFAULT '' CHECK (fx_source IN ('', 'frankfurter_v2', 'manual'))
);

INSERT INTO expenses_new (
    id, group_id, description, icon, tags_json, metadata_json, expense_date,
    amount_minor, currency, paid_by_user_id, split_mode, tax_minor, tip_minor,
    receipt_uri, import_fingerprint, deleted_at, created_by, created_at, updated_at,
    category, payee, recurring_rule_id, original_amount_minor, original_currency,
    fx_rate, fx_rate_date, fx_source
)
SELECT
    id, group_id, description, icon, tags_json, metadata_json, expense_date,
    amount_minor, currency, paid_by_user_id, split_mode, tax_minor, tip_minor,
    receipt_uri, import_fingerprint, deleted_at, created_by, created_at, updated_at,
    category, payee, recurring_rule_id, original_amount_minor, original_currency,
    fx_rate, fx_rate_date, fx_source
FROM expenses;

DROP TABLE expenses;
ALTER TABLE expenses_new RENAME TO expenses;

CREATE INDEX idx_expenses_group_date ON expenses(group_id, expense_date DESC, created_at DESC);
CREATE UNIQUE INDEX idx_expenses_receipt_uri ON expenses(receipt_uri) WHERE receipt_uri IS NOT NULL;
CREATE INDEX idx_expenses_group_category ON expenses(group_id, category);
CREATE INDEX idx_expenses_group_recurring_rule
    ON expenses(group_id, recurring_rule_id, expense_date DESC)
    WHERE recurring_rule_id IS NOT NULL;

CREATE TABLE import_draft_rows_new (
    id TEXT PRIMARY KEY,
    draft_id TEXT NOT NULL REFERENCES import_drafts(id) ON DELETE CASCADE,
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
    split_mode TEXT NOT NULL DEFAULT 'default' CHECK (split_mode IN ('default','equal','exact','percent','shares','personal')),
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
    currency TEXT NOT NULL DEFAULT 'USD' CHECK (currency IN ('USD', 'JPY')),
    original_amount_minor INTEGER CHECK (original_amount_minor IS NULL OR original_amount_minor > 0),
    original_currency TEXT CHECK (original_currency IS NULL OR original_currency IN ('USD', 'JPY')),
    fx_rate TEXT,
    fx_rate_date TEXT,
    fx_source TEXT NOT NULL DEFAULT '' CHECK (fx_source IN ('', 'frankfurter_v2', 'manual')),
    source_created_at TEXT,
    source_updated_at TEXT,
    UNIQUE (draft_id, row_index),
    CHECK (NOT (is_refund = 1 AND is_settlement = 1)),
    CHECK ((committed_expense_id IS NOT NULL) + (committed_refund_id IS NOT NULL) + (committed_settlement_id IS NOT NULL) <= 1)
);

INSERT INTO import_draft_rows_new (
    id, draft_id, row_index, row_date, payee, description, amount_minor,
    is_refund, is_settlement, settlement_to_user_id, settlement_method, note,
    category, tags_json, metadata_json, paid_by_user_id, split_mode, split_config_json,
    fingerprint, duplicate_of_expense_id, duplicate_reason, replace_existing,
    replace_expense_id, suggested_parent_expense_id, selected, committed_at,
    committed_expense_id, committed_refund_id, committed_settlement_id,
    currency, original_amount_minor, original_currency, fx_rate, fx_rate_date,
    fx_source, source_created_at, source_updated_at
)
SELECT
    id, draft_id, row_index, row_date, payee, description, amount_minor,
    is_refund, is_settlement, settlement_to_user_id, settlement_method, note,
    category, tags_json, metadata_json, paid_by_user_id, split_mode, split_config_json,
    fingerprint, duplicate_of_expense_id, duplicate_reason, replace_existing,
    replace_expense_id, suggested_parent_expense_id, selected, committed_at,
    committed_expense_id, committed_refund_id, committed_settlement_id,
    currency, original_amount_minor, original_currency, fx_rate, fx_rate_date,
    fx_source, source_created_at, source_updated_at
FROM import_draft_rows;

DROP TABLE import_draft_rows;
ALTER TABLE import_draft_rows_new RENAME TO import_draft_rows;

CREATE INDEX idx_import_draft_rows_draft ON import_draft_rows(draft_id, row_index ASC);
