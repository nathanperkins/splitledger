-- Add opt-in duplicate replacement columns on private import draft rows.

ALTER TABLE import_draft_rows
    ADD COLUMN replace_existing INTEGER NOT NULL DEFAULT 0 CHECK (replace_existing IN (0,1));

ALTER TABLE import_draft_rows
    ADD COLUMN replace_expense_id TEXT REFERENCES expenses(id) ON DELETE SET NULL;
