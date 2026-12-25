-- Index supporting ListGroupRecurringBulkActivityLogs filtering by group, entity_type, action, and created_at order.

CREATE INDEX IF NOT EXISTS idx_activity_logs_group_entity_action_created
    ON activity_logs(group_id, entity_type, action, created_at ASC);
