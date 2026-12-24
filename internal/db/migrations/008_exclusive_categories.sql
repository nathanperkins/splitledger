-- Exclusive categories (starter list + group-customizable) alongside freeform tags.

ALTER TABLE groups
    ADD COLUMN categories_json TEXT NOT NULL
    DEFAULT '["Groceries","Dining","Household","Utilities","Housing","Transport","Travel","Shopping","Health","Entertainment","Other"]';

ALTER TABLE expenses
    ADD COLUMN category TEXT NOT NULL DEFAULT 'Other';

ALTER TABLE recurring_rules
    ADD COLUMN category TEXT NOT NULL DEFAULT 'Other';

ALTER TABLE import_draft_rows
    ADD COLUMN category TEXT NOT NULL DEFAULT 'Other';

ALTER TABLE expense_user_snapshots
    ADD COLUMN category TEXT NOT NULL DEFAULT 'Other';

CREATE INDEX IF NOT EXISTS idx_expenses_group_category
    ON expenses(group_id, category);

-- Deterministic backfill for existing expenses based on normalized tags_json keywords.
UPDATE expenses
SET category = CASE
    WHEN LOWER(tags_json) LIKE '%"groceries"%' THEN 'Groceries'
    WHEN LOWER(tags_json) LIKE '%"dining"%' OR LOWER(tags_json) LIKE '%"coffee"%' THEN 'Dining'
    WHEN LOWER(tags_json) LIKE '%"household"%' THEN 'Household'
    WHEN LOWER(tags_json) LIKE '%"utilities"%' OR LOWER(tags_json) LIKE '%"internet"%' THEN 'Utilities'
    WHEN LOWER(tags_json) LIKE '%"housing"%' OR LOWER(tags_json) LIKE '%"rent"%' THEN 'Housing'
    WHEN LOWER(tags_json) LIKE '%"transport"%' THEN 'Transport'
    WHEN LOWER(tags_json) LIKE '%"travel"%' THEN 'Travel'
    WHEN LOWER(tags_json) LIKE '%"shopping"%' THEN 'Shopping'
    WHEN LOWER(tags_json) LIKE '%"health"%' THEN 'Health'
    WHEN LOWER(tags_json) LIKE '%"entertainment"%' THEN 'Entertainment'
    ELSE 'Other'
END
WHERE category = 'Other';

-- Deterministic backfill for existing recurring_rules based on normalized tags_json keywords.
UPDATE recurring_rules
SET category = CASE
    WHEN LOWER(tags_json) LIKE '%"groceries"%' THEN 'Groceries'
    WHEN LOWER(tags_json) LIKE '%"dining"%' OR LOWER(tags_json) LIKE '%"coffee"%' THEN 'Dining'
    WHEN LOWER(tags_json) LIKE '%"household"%' THEN 'Household'
    WHEN LOWER(tags_json) LIKE '%"utilities"%' OR LOWER(tags_json) LIKE '%"internet"%' THEN 'Utilities'
    WHEN LOWER(tags_json) LIKE '%"housing"%' OR LOWER(tags_json) LIKE '%"rent"%' THEN 'Housing'
    WHEN LOWER(tags_json) LIKE '%"transport"%' THEN 'Transport'
    WHEN LOWER(tags_json) LIKE '%"travel"%' THEN 'Travel'
    WHEN LOWER(tags_json) LIKE '%"shopping"%' THEN 'Shopping'
    WHEN LOWER(tags_json) LIKE '%"health"%' THEN 'Health'
    WHEN LOWER(tags_json) LIKE '%"entertainment"%' THEN 'Entertainment'
    ELSE 'Other'
END
WHERE category = 'Other';

-- Deterministic backfill for existing import_draft_rows based on normalized tags_json keywords.
UPDATE import_draft_rows
SET category = CASE
    WHEN LOWER(tags_json) LIKE '%"groceries"%' THEN 'Groceries'
    WHEN LOWER(tags_json) LIKE '%"dining"%' OR LOWER(tags_json) LIKE '%"coffee"%' THEN 'Dining'
    WHEN LOWER(tags_json) LIKE '%"household"%' THEN 'Household'
    WHEN LOWER(tags_json) LIKE '%"utilities"%' OR LOWER(tags_json) LIKE '%"internet"%' THEN 'Utilities'
    WHEN LOWER(tags_json) LIKE '%"housing"%' OR LOWER(tags_json) LIKE '%"rent"%' THEN 'Housing'
    WHEN LOWER(tags_json) LIKE '%"transport"%' THEN 'Transport'
    WHEN LOWER(tags_json) LIKE '%"travel"%' THEN 'Travel'
    WHEN LOWER(tags_json) LIKE '%"shopping"%' THEN 'Shopping'
    WHEN LOWER(tags_json) LIKE '%"health"%' THEN 'Health'
    WHEN LOWER(tags_json) LIKE '%"entertainment"%' THEN 'Entertainment'
    ELSE 'Other'
END
WHERE category = 'Other';

-- Backfill immutable expense_user_snapshots from their parent expense's resolved category.
UPDATE expense_user_snapshots
SET category = COALESCE(
    (SELECT e.category FROM expenses e WHERE e.id = expense_user_snapshots.expense_id),
    'Other'
)
WHERE category = 'Other';
