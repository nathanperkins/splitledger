-- Add multi-pair metadata JSON column to private import draft rows.

ALTER TABLE import_draft_rows
    ADD COLUMN metadata_json TEXT NOT NULL DEFAULT '{}';
