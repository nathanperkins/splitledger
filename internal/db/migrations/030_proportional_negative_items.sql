-- Allow negative amount_minor strictly on 'proportional' expense line items (#307).
-- 'assigned' items must remain non-negative; proportional coupons/discounts reduce
-- the netted proportional pool (tax + tip + proportional items).

CREATE TABLE expense_items_new (
    id TEXT PRIMARY KEY,
    expense_id TEXT NOT NULL REFERENCES expenses(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    amount_minor INTEGER NOT NULL,
    quantity INTEGER NOT NULL DEFAULT 1 CHECK (quantity >= 1),
    assigned_user_ids_json TEXT NOT NULL DEFAULT '[]',
    category TEXT NOT NULL DEFAULT '',
    allocation_mode TEXT NOT NULL DEFAULT 'assigned' CHECK (allocation_mode IN ('assigned', 'proportional')),
    CHECK (allocation_mode = 'proportional' OR amount_minor >= 0)
);

INSERT INTO expense_items_new (
    id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, category, allocation_mode
)
SELECT
    id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, category, allocation_mode
FROM expense_items;

DROP TABLE expense_items;

ALTER TABLE expense_items_new RENAME TO expense_items;

CREATE INDEX idx_expense_items_expense_id ON expense_items(expense_id);
