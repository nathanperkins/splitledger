-- Optional proportional allocation mode on expense line items (#280).
-- 'assigned' (default): item is split across assigned_user_ids (or group rule).
-- 'proportional': item (e.g. shipping, fees, CRV) is allocated proportionally across assigned items.

ALTER TABLE expense_items
    ADD COLUMN allocation_mode TEXT NOT NULL DEFAULT 'assigned' CHECK (allocation_mode IN ('assigned', 'proportional'));
