-- Separate payee from description on expenses, recurring rules, import draft rows, and snapshots.

ALTER TABLE expenses
    ADD COLUMN payee TEXT NOT NULL DEFAULT '';

ALTER TABLE recurring_rules
    ADD COLUMN payee TEXT NOT NULL DEFAULT '';

ALTER TABLE import_draft_rows
    ADD COLUMN payee TEXT NOT NULL DEFAULT '';

ALTER TABLE expense_user_snapshots
    ADD COLUMN payee TEXT NOT NULL DEFAULT '';

-- Backfill existing snapshots from their parent expense's payee (empty string default avoids fabricating or duplicating values).
UPDATE expense_user_snapshots
SET payee = COALESCE(
    (SELECT e.payee FROM expenses e WHERE e.id = expense_user_snapshots.expense_id),
    ''
)
WHERE payee = '';
