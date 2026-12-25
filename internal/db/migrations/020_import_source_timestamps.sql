-- Preserve upstream source timestamps (e.g., Splitwise created_at/updated_at) on import draft rows
-- so commits replay chronologically and copy native timestamps onto created expenses, refunds, and settlements.

ALTER TABLE import_draft_rows ADD COLUMN source_created_at TEXT;
ALTER TABLE import_draft_rows ADD COLUMN source_updated_at TEXT;
