-- name: GetMaintenanceMode :one
SELECT * FROM app_maintenance
WHERE id = 1;

-- name: UpsertMaintenanceMode :one
INSERT INTO app_maintenance (
    id, enabled, message, started_at, expected_duration_minutes, updated_at, updated_by_user_id
)
VALUES (1, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET
    enabled = excluded.enabled,
    message = excluded.message,
    started_at = CASE
        WHEN app_maintenance.enabled = 1 AND excluded.enabled = 1
            THEN COALESCE(NULLIF(app_maintenance.started_at, ''), excluded.started_at)
        ELSE excluded.started_at
    END,
    expected_duration_minutes = excluded.expected_duration_minutes,
    updated_at = excluded.updated_at,
    updated_by_user_id = excluded.updated_by_user_id
RETURNING *;
