-- Multi-page / multi-attachment receipts per refund.

ALTER TABLE refunds ADD COLUMN receipt_uri TEXT;

CREATE UNIQUE INDEX IF NOT EXISTS idx_refunds_receipt_uri
    ON refunds(receipt_uri)
    WHERE receipt_uri IS NOT NULL AND receipt_uri <> '';

CREATE TABLE IF NOT EXISTS refund_attachments (
    refund_id TEXT NOT NULL REFERENCES refunds(id) ON DELETE CASCADE,
    attachment_uri TEXT NOT NULL UNIQUE,
    position INTEGER NOT NULL CHECK (position >= 0),
    created_at TEXT NOT NULL,
    PRIMARY KEY (refund_id, position)
);
