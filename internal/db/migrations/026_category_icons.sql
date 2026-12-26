-- Default emoji mapping per group category with per-item override support (#271).

ALTER TABLE groups
    ADD COLUMN category_icons_json TEXT NOT NULL DEFAULT '{}';

-- Backfill of groups.category_icons_json runs atomically inside db.Migrate so
-- arbitrary custom categories in categories_json receive ledger.DefaultCategoryIcon.

-- Clear stored icon on existing expenses ONLY where (category, icon) matches
-- the exact starter default from ledger.DefaultCategoryIcon (preserving custom overrides).
UPDATE expenses
SET icon = ''
WHERE (LOWER(TRIM(category)) = 'groceries' AND TRIM(icon) = '🛒')
   OR (LOWER(TRIM(category)) = 'dining' AND TRIM(icon) = '🍽️')
   OR (LOWER(TRIM(category)) = 'household' AND TRIM(icon) = '🛋️')
   OR (LOWER(TRIM(category)) = 'utilities' AND TRIM(icon) = '⚡')
   OR (LOWER(TRIM(category)) = 'housing' AND TRIM(icon) = '🏠')
   OR (LOWER(TRIM(category)) = 'transport' AND TRIM(icon) = '🚗')
   OR (LOWER(TRIM(category)) = 'travel' AND TRIM(icon) = '✈️')
   OR (LOWER(TRIM(category)) = 'shopping' AND TRIM(icon) = '🛍️')
   OR (LOWER(TRIM(category)) = 'health' AND TRIM(icon) = '🏥')
   OR (LOWER(TRIM(category)) = 'entertainment' AND TRIM(icon) = '🎟️')
   OR (LOWER(TRIM(category)) = 'other' AND TRIM(icon) = '🧾');

-- Clear stored icon on existing recurring_rules ONLY where (category, icon) matches
-- the exact starter default from ledger.DefaultCategoryIcon (preserving custom overrides).
UPDATE recurring_rules
SET icon = ''
WHERE (LOWER(TRIM(category)) = 'groceries' AND TRIM(icon) = '🛒')
   OR (LOWER(TRIM(category)) = 'dining' AND TRIM(icon) = '🍽️')
   OR (LOWER(TRIM(category)) = 'household' AND TRIM(icon) = '🛋️')
   OR (LOWER(TRIM(category)) = 'utilities' AND TRIM(icon) = '⚡')
   OR (LOWER(TRIM(category)) = 'housing' AND TRIM(icon) = '🏠')
   OR (LOWER(TRIM(category)) = 'transport' AND TRIM(icon) = '🚗')
   OR (LOWER(TRIM(category)) = 'travel' AND TRIM(icon) = '✈️')
   OR (LOWER(TRIM(category)) = 'shopping' AND TRIM(icon) = '🛍️')
   OR (LOWER(TRIM(category)) = 'health' AND TRIM(icon) = '🏥')
   OR (LOWER(TRIM(category)) = 'entertainment' AND TRIM(icon) = '🎟️')
   OR (LOWER(TRIM(category)) = 'other' AND TRIM(icon) = '🧾');
