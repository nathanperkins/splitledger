-- Optional per-item category override on itemized/item-attached expenses (#263).
-- Empty string '' means inherit the parent expense's category.

ALTER TABLE expense_items
    ADD COLUMN category TEXT NOT NULL DEFAULT '';
