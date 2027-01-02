-- no-foreign-keys
-- Add canonical weekly/monthly/yearly presets plus custom interval_count/interval_unit
-- cadences to recurring_rules. Backfills legacy 'biweekly' -> ('custom', 2, 'weeks')
-- and 'quarterly' -> ('custom', 3, 'months').

CREATE TABLE recurring_rules_new (
    id TEXT PRIMARY KEY,
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE RESTRICT,
    description TEXT NOT NULL,
    icon TEXT NOT NULL DEFAULT '',
    tags_json TEXT NOT NULL DEFAULT '[]',
    amount_minor INTEGER NOT NULL CHECK (amount_minor > 0),
    currency TEXT NOT NULL DEFAULT 'USD',
    paid_by_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    split_mode TEXT NOT NULL DEFAULT 'default' CHECK (split_mode IN ('default','equal','exact','percent','shares','personal')),
    split_config_json TEXT NOT NULL DEFAULT '{}',
    day_of_month INTEGER NOT NULL CHECK (day_of_month >= 1 AND day_of_month <= 31),
    next_run_date TEXT NOT NULL,
    active INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0,1)),
    created_by TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    category TEXT NOT NULL DEFAULT 'Other',
    payee TEXT NOT NULL DEFAULT '',
    frequency TEXT NOT NULL DEFAULT 'monthly' CHECK (frequency IN ('weekly','monthly','yearly','custom')),
    interval_count INTEGER NOT NULL DEFAULT 1 CHECK (interval_count >= 1 AND interval_count <= 365),
    interval_unit TEXT NOT NULL DEFAULT 'months' CHECK (interval_unit IN ('days','weeks','months','years')),
    CHECK (
        (interval_unit = 'days' AND interval_count BETWEEN 1 AND 365) OR
        (interval_unit = 'weeks' AND interval_count BETWEEN 1 AND 52) OR
        (interval_unit = 'months' AND interval_count BETWEEN 1 AND 60) OR
        (interval_unit = 'years' AND interval_count BETWEEN 1 AND 10)
    ),
    CHECK (
        (frequency = 'weekly' AND interval_count = 1 AND interval_unit = 'weeks') OR
        (frequency = 'monthly' AND interval_count = 1 AND interval_unit = 'months') OR
        (frequency = 'yearly' AND interval_count = 1 AND interval_unit = 'years') OR
        (frequency = 'custom' AND NOT (interval_count = 1 AND interval_unit IN ('weeks','months','years')))
    )
);

INSERT INTO recurring_rules_new (
    id, group_id, description, icon, tags_json, amount_minor, currency,
    paid_by_user_id, split_mode, split_config_json, day_of_month, next_run_date,
    active, created_by, created_at, updated_at, category, payee,
    frequency, interval_count, interval_unit
)
SELECT
    id, group_id, description, icon, tags_json, amount_minor, currency,
    paid_by_user_id, split_mode, split_config_json, day_of_month, next_run_date,
    active, created_by, created_at, updated_at, category, payee,
    CASE frequency
        WHEN 'biweekly' THEN 'custom'
        WHEN 'quarterly' THEN 'custom'
        ELSE frequency
    END,
    CASE frequency
        WHEN 'biweekly' THEN 2
        WHEN 'quarterly' THEN 3
        ELSE 1
    END,
    CASE frequency
        WHEN 'weekly' THEN 'weeks'
        WHEN 'biweekly' THEN 'weeks'
        WHEN 'quarterly' THEN 'months'
        WHEN 'yearly' THEN 'years'
        ELSE 'months'
    END
FROM recurring_rules;

DROP TABLE recurring_rules;
ALTER TABLE recurring_rules_new RENAME TO recurring_rules;

CREATE INDEX idx_recurring_rules_group_due
    ON recurring_rules(group_id, active, next_run_date ASC);
