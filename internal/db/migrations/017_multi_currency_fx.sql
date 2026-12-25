-- Multi-currency (USD/JPY) and historical FX rate cache foundation.

ALTER TABLE groups
    ADD COLUMN currency TEXT NOT NULL DEFAULT 'USD' CHECK (currency IN ('USD', 'JPY'));

ALTER TABLE expenses
    ADD COLUMN original_amount_minor INTEGER CHECK (original_amount_minor IS NULL OR original_amount_minor > 0);
ALTER TABLE expenses
    ADD COLUMN original_currency TEXT CHECK (original_currency IS NULL OR original_currency IN ('USD', 'JPY'));
ALTER TABLE expenses
    ADD COLUMN fx_rate TEXT;
ALTER TABLE expenses
    ADD COLUMN fx_rate_date TEXT;
ALTER TABLE expenses
    ADD COLUMN fx_source TEXT NOT NULL DEFAULT '' CHECK (fx_source IN ('', 'frankfurter_v2', 'manual'));

ALTER TABLE settlements
    ADD COLUMN currency TEXT NOT NULL DEFAULT 'USD' CHECK (currency IN ('USD', 'JPY'));
ALTER TABLE settlements
    ADD COLUMN original_amount_minor INTEGER CHECK (original_amount_minor IS NULL OR original_amount_minor > 0);
ALTER TABLE settlements
    ADD COLUMN original_currency TEXT CHECK (original_currency IS NULL OR original_currency IN ('USD', 'JPY'));
ALTER TABLE settlements
    ADD COLUMN fx_rate TEXT;
ALTER TABLE settlements
    ADD COLUMN fx_rate_date TEXT;
ALTER TABLE settlements
    ADD COLUMN fx_source TEXT NOT NULL DEFAULT '' CHECK (fx_source IN ('', 'frankfurter_v2', 'manual'));

ALTER TABLE import_draft_rows
    ADD COLUMN currency TEXT NOT NULL DEFAULT 'USD' CHECK (currency IN ('USD', 'JPY'));
ALTER TABLE import_draft_rows
    ADD COLUMN original_amount_minor INTEGER CHECK (original_amount_minor IS NULL OR original_amount_minor > 0);
ALTER TABLE import_draft_rows
    ADD COLUMN original_currency TEXT CHECK (original_currency IS NULL OR original_currency IN ('USD', 'JPY'));
ALTER TABLE import_draft_rows
    ADD COLUMN fx_rate TEXT;
ALTER TABLE import_draft_rows
    ADD COLUMN fx_rate_date TEXT;
ALTER TABLE import_draft_rows
    ADD COLUMN fx_source TEXT NOT NULL DEFAULT '' CHECK (fx_source IN ('', 'frankfurter_v2', 'manual'));

CREATE TABLE IF NOT EXISTS fx_rates (
    base_currency TEXT NOT NULL CHECK (base_currency IN ('USD', 'JPY')),
    quote_currency TEXT NOT NULL CHECK (quote_currency IN ('USD', 'JPY')),
    rate_date TEXT NOT NULL,
    effective_date TEXT NOT NULL,
    rate_text TEXT NOT NULL,
    source TEXT NOT NULL CHECK (source IN ('frankfurter_v2', 'manual')),
    fetched_at TEXT NOT NULL,
    PRIMARY KEY (base_currency, quote_currency, rate_date),
    CHECK (base_currency <> quote_currency),
    CHECK (rate_date <> '' AND effective_date <> '' AND rate_text <> '' AND fetched_at <> '')
);
