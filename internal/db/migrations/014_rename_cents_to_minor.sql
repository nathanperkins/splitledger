ALTER TABLE expenses RENAME COLUMN amount_cents TO amount_minor;
ALTER TABLE expenses RENAME COLUMN tax_cents TO tax_minor;
ALTER TABLE expenses RENAME COLUMN tip_cents TO tip_minor;

ALTER TABLE expense_splits RENAME COLUMN owed_cents TO owed_minor;

ALTER TABLE expense_items RENAME COLUMN amount_cents TO amount_minor;

ALTER TABLE settlements RENAME COLUMN amount_cents TO amount_minor;

ALTER TABLE expense_user_snapshots RENAME COLUMN total_cents TO total_minor;
ALTER TABLE expense_user_snapshots RENAME COLUMN owed_cents TO owed_minor;
ALTER TABLE expense_user_snapshots RENAME COLUMN user_net_cents TO user_net_minor;

ALTER TABLE adjustments RENAME COLUMN baseline_total_cents TO baseline_total_minor;
ALTER TABLE adjustments RENAME COLUMN baseline_user_net_cents TO baseline_user_net_minor;
ALTER TABLE adjustments RENAME COLUMN updated_total_cents TO updated_total_minor;
ALTER TABLE adjustments RENAME COLUMN updated_user_net_cents TO updated_user_net_minor;
ALTER TABLE adjustments RENAME COLUMN delta_cents TO delta_minor;

ALTER TABLE refunds RENAME COLUMN amount_cents TO amount_minor;

ALTER TABLE refund_user_snapshots RENAME COLUMN amount_cents TO amount_minor;
ALTER TABLE refund_user_snapshots RENAME COLUMN credited_cents TO credited_minor;
ALTER TABLE refund_user_snapshots RENAME COLUMN user_net_cents TO user_net_minor;

ALTER TABLE recurring_rules RENAME COLUMN amount_cents TO amount_minor;

ALTER TABLE import_draft_rows RENAME COLUMN amount_cents TO amount_minor;
