-- Link expenses to recurring rules for history tracking and attach/detach management.

ALTER TABLE expenses
    ADD COLUMN recurring_rule_id TEXT REFERENCES recurring_rules(id) ON DELETE SET NULL;

CREATE INDEX idx_expenses_group_recurring_rule
    ON expenses(group_id, recurring_rule_id, expense_date DESC)
    WHERE recurring_rule_id IS NOT NULL;
