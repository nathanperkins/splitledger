-- Add multi-cadence frequency support to recurring_rules.

ALTER TABLE recurring_rules
    ADD COLUMN frequency TEXT NOT NULL DEFAULT 'monthly' CHECK (frequency IN ('weekly','biweekly','monthly','quarterly','yearly'));
