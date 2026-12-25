-- Index supporting keyset pagination and metadata scans on group activity logs.

CREATE INDEX IF NOT EXISTS idx_activity_logs_group_created_id
    ON activity_logs(group_id, created_at DESC, id DESC);
