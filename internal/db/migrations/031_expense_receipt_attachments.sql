-- Multi-page / multi-attachment receipts per expense (#347).

CREATE TABLE IF NOT EXISTS expense_attachments (
    expense_id TEXT NOT NULL REFERENCES expenses(id) ON DELETE CASCADE,
    attachment_uri TEXT NOT NULL UNIQUE,
    position INTEGER NOT NULL CHECK (position >= 0),
    created_at TEXT NOT NULL,
    PRIMARY KEY (expense_id, position)
);

INSERT OR IGNORE INTO expense_attachments (expense_id, attachment_uri, position, created_at)
SELECT id, receipt_uri, 0, created_at
FROM expenses
WHERE receipt_uri IS NOT NULL AND TRIM(receipt_uri) != '';
