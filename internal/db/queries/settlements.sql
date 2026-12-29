-- name: CreateSettlement :one
INSERT INTO settlements (
    id, group_id, from_user_id, to_user_id, amount_minor, method, note, settled_date, created_by, created_at
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: SetSettlementFX :one
UPDATE settlements
SET currency = ?,
    original_amount_minor = ?,
    original_currency = ?,
    fx_rate = ?,
    fx_rate_date = ?,
    fx_source = ?
WHERE id = ? AND group_id = ?
RETURNING *;

-- name: ListGroupSettlements :many
SELECT * FROM settlements
WHERE group_id = ?
ORDER BY settled_date ASC, created_at ASC, rowid ASC;

-- name: ListOpenSettlementsForUser :many
SELECT s.*
FROM settlements s
WHERE s.group_id = sqlc.arg(group_id)
  AND (s.from_user_id = sqlc.arg(user_id) OR s.to_user_id = sqlc.arg(user_id))
  AND NOT EXISTS (
      SELECT 1 FROM settlement_user_checkpoints suc
      WHERE suc.settlement_id = s.id AND suc.user_id = sqlc.arg(user_id)
  )
ORDER BY s.settled_date DESC, s.created_at DESC, s.rowid DESC;

-- name: InsertSettlementUserCheckpoint :exec
INSERT INTO settlement_user_checkpoints (settlement_id, user_id, user_checkpoint_id)
VALUES (?, ?, ?);

-- name: ListSettlementUserCheckpointsBySettlement :many
SELECT * FROM settlement_user_checkpoints
WHERE settlement_id = ?;

-- name: ListGroupSettlementUserCheckpoints :many
SELECT suc.*
FROM settlement_user_checkpoints suc
INNER JOIN settlements s ON s.id = suc.settlement_id
WHERE s.group_id = ?
ORDER BY s.settled_date ASC, s.created_at ASC, suc.user_id ASC;

-- name: ListSettledSettlementsForUser :many
SELECT
    s.*,
    suc.user_checkpoint_id AS user_checkpoint_id,
    uc.seq AS checkpoint_seq,
    uc.settled_date AS checkpoint_settled_date
FROM settlement_user_checkpoints suc
INNER JOIN settlements s ON s.id = suc.settlement_id
INNER JOIN user_checkpoints uc ON uc.id = suc.user_checkpoint_id
WHERE uc.group_id = sqlc.arg(group_id)
  AND suc.user_id = sqlc.arg(user_id)
  AND s.group_id = uc.group_id
  AND uc.user_id = suc.user_id
ORDER BY uc.seq DESC, s.settled_date DESC, s.created_at DESC, s.rowid DESC;

-- name: CreateUserCheckpoint :one
INSERT INTO user_checkpoints (id, group_id, user_id, settlement_id, seq, settled_date, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetMaxUserCheckpointSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) AS INTEGER) AS max_seq
FROM user_checkpoints
WHERE group_id = ? AND user_id = ?;

-- name: GetLatestUserCheckpoint :one
SELECT * FROM user_checkpoints
WHERE group_id = ? AND user_id = ?
ORDER BY seq DESC
LIMIT 1;

-- name: ListUserCheckpoints :many
SELECT * FROM user_checkpoints
WHERE group_id = ? AND user_id = ?
ORDER BY seq DESC;

-- name: ListGroupCheckpoints :many
SELECT * FROM user_checkpoints
WHERE group_id = ?
ORDER BY user_id ASC, seq DESC;

-- name: GetUserCheckpointInGroup :one
SELECT * FROM user_checkpoints
WHERE id = ? AND group_id = ?;

-- name: ListSettledSettlementsForCheckpoint :many
SELECT s.*
FROM settlement_user_checkpoints suc
INNER JOIN settlements s ON s.id = suc.settlement_id
WHERE suc.user_checkpoint_id = ? AND s.group_id = ?
ORDER BY s.settled_date DESC, s.created_at DESC, s.rowid DESC;

-- name: ListSettledAdjustmentsForCheckpoint :many
SELECT * FROM adjustments
WHERE group_id = ? AND settled_checkpoint_id = ? AND affected_user_id = ?
ORDER BY updated_at DESC, rowid DESC;

-- name: CreateExpenseUserSnapshot :one
INSERT INTO expense_user_snapshots (
    id, expense_id, user_checkpoint_id, user_id, payee, description, icon, category, expense_date,
    total_minor, paid_by_user_id, owed_minor, user_net_minor, splits_json, created_at
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: ListSnapshotsForCheckpoint :many
SELECT * FROM expense_user_snapshots
WHERE user_checkpoint_id = ?
ORDER BY expense_date DESC, created_at DESC, rowid DESC;

-- name: ListLatestSnapshotsForUser :many
SELECT s.*, uc.seq AS checkpoint_seq, uc.settled_date AS checkpoint_settled_date
FROM expense_user_snapshots s
INNER JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
WHERE uc.group_id = ? AND s.user_id = ?
  AND uc.seq = (
      SELECT MAX(uc2.seq)
      FROM expense_user_snapshots s2
      INNER JOIN user_checkpoints uc2 ON uc2.id = s2.user_checkpoint_id
      WHERE uc2.group_id = uc.group_id
        AND s2.user_id = s.user_id
        AND s2.expense_id = s.expense_id
  )
ORDER BY s.expense_date DESC, s.created_at DESC, s.rowid DESC;

-- name: ListLatestSnapshotsForExpense :many
SELECT s.*, uc.seq AS checkpoint_seq, uc.settled_date AS checkpoint_settled_date
FROM expense_user_snapshots s
INNER JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
WHERE uc.group_id = ? AND s.expense_id = ?
  AND uc.seq = (
      SELECT MAX(uc2.seq)
      FROM expense_user_snapshots s2
      INNER JOIN user_checkpoints uc2 ON uc2.id = s2.user_checkpoint_id
      WHERE uc2.group_id = uc.group_id
        AND s2.user_id = s.user_id
        AND s2.expense_id = s.expense_id
  )
ORDER BY s.user_id ASC;

-- name: ListSnapshotsForExpense :many
SELECT s.*, uc.seq AS checkpoint_seq, uc.settled_date AS checkpoint_settled_date
FROM expense_user_snapshots s
INNER JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
WHERE uc.group_id = ? AND s.expense_id = ?
ORDER BY uc.seq ASC, s.created_at ASC, s.rowid ASC;

-- name: ListGroupExpenseSnapshots :many
SELECT s.*
FROM expense_user_snapshots s
INNER JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
WHERE uc.group_id = ?
ORDER BY uc.seq ASC, s.created_at ASC, s.rowid ASC;

-- name: CreateAdjustment :one
INSERT INTO adjustments (
    id, group_id, expense_id, affected_user_id, kind,
    baseline_checkpoint_id, baseline_total_minor, baseline_user_net_minor, baseline_splits_json,
    updated_total_minor, updated_user_net_minor, updated_splits_json,
    delta_minor, summary, settled_checkpoint_id, created_by, created_at, updated_at
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdateOpenAdjustment :one
UPDATE adjustments
SET kind = ?,
    updated_total_minor = ?,
    updated_user_net_minor = ?,
    updated_splits_json = ?,
    delta_minor = ?,
    summary = ?,
    updated_at = ?
WHERE id = ? AND settled_checkpoint_id IS NULL
RETURNING *;

-- name: DeleteOpenAdjustment :exec
DELETE FROM adjustments
WHERE expense_id = ? AND affected_user_id = ? AND settled_checkpoint_id IS NULL;

-- name: SettleOpenAdjustment :exec
UPDATE adjustments
SET settled_checkpoint_id = ?,
    updated_at = ?
WHERE id = ? AND settled_checkpoint_id IS NULL;

-- name: ListOpenAdjustmentsForUser :many
SELECT * FROM adjustments
WHERE group_id = ? AND affected_user_id = ? AND settled_checkpoint_id IS NULL
ORDER BY updated_at DESC, rowid DESC;

-- name: ListSettledAdjustmentsForUser :many
SELECT a.*
FROM adjustments a
INNER JOIN user_checkpoints uc
    ON uc.id = a.settled_checkpoint_id
   AND uc.group_id = a.group_id
   AND uc.user_id = a.affected_user_id
WHERE a.group_id = sqlc.arg(group_id)
  AND a.affected_user_id = sqlc.arg(affected_user_id)
  AND a.settled_checkpoint_id IS NOT NULL
ORDER BY uc.seq DESC, a.updated_at DESC, a.rowid DESC;

-- name: ListOpenAdjustmentsForExpense :many
SELECT * FROM adjustments
WHERE group_id = ? AND expense_id = ? AND settled_checkpoint_id IS NULL
ORDER BY affected_user_id ASC;

-- name: ListAdjustmentsForExpense :many
SELECT * FROM adjustments
WHERE group_id = ? AND expense_id = ?
ORDER BY created_at ASC, rowid ASC;

-- name: ListGroupAdjustments :many
SELECT * FROM adjustments
WHERE group_id = ?
ORDER BY created_at ASC, rowid ASC;

-- name: GetOpenAdjustmentForExpenseUser :one
SELECT * FROM adjustments
WHERE expense_id = ? AND affected_user_id = ? AND settled_checkpoint_id IS NULL;

-- name: CreateActivityLog :one
INSERT INTO activity_logs (
    id, group_id, entity_type, entity_id, action, actor_user_id, summary, before_json, after_json, created_at, source, oauth_client_name
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: ListGroupActivityLogs :many
SELECT * FROM activity_logs
WHERE group_id = ?
ORDER BY created_at DESC, rowid DESC;

-- name: ListGroupActivityLogsByCreatedDescIDDesc :many
SELECT * FROM activity_logs
WHERE group_id = ?
ORDER BY created_at DESC, id DESC;

-- name: ListGroupActivityLogsPage :many
SELECT * FROM activity_logs
WHERE group_id = sqlc.arg(group_id)
  AND (
      CAST(sqlc.arg(before_created_at) AS TEXT) = ''
      OR created_at < CAST(sqlc.arg(before_created_at) AS TEXT)
      OR (
          created_at = CAST(sqlc.arg(before_created_at) AS TEXT)
          AND id < CAST(sqlc.arg(before_id) AS TEXT)
      )
  )
ORDER BY created_at DESC, id DESC
LIMIT CAST(sqlc.arg(limit_rows) AS INTEGER);

-- name: ListGroupActivityMeta :many
SELECT actor_user_id, entity_type, action, created_at
FROM activity_logs
WHERE group_id = ?
ORDER BY created_at DESC, id DESC;

-- name: ListGroupActivityActorNames :many
SELECT DISTINCT u.id, u.name
FROM activity_logs a
INNER JOIN users u ON u.id = a.actor_user_id
WHERE a.group_id = ?;

-- name: ListDeletedFlagsForExpenses :many
SELECT id, deleted_at
FROM expenses
WHERE group_id = sqlc.arg(group_id)
  AND id IN (sqlc.slice(ids));

-- name: ListDeletedFlagsForRefunds :many
SELECT id, deleted_at
FROM refunds
WHERE group_id = sqlc.arg(group_id)
  AND id IN (sqlc.slice(ids));

-- name: ListEntityActivityLogs :many
SELECT * FROM activity_logs
WHERE group_id = ? AND entity_type = ? AND entity_id = ?
ORDER BY created_at ASC, rowid ASC;

-- name: ListGroupRecurringBulkActivityLogs :many
SELECT id, actor_user_id, action, after_json, created_at FROM activity_logs
WHERE group_id = ?
  AND entity_type = 'recurring'
  AND action IN ('recurring_linked', 'recurring_unlinked')
ORDER BY created_at ASC, rowid ASC;

-- name: ListGroupBulkEditActivityLogs :many
SELECT id, actor_user_id, action, after_json, created_at FROM activity_logs
WHERE group_id = ?
  AND entity_type = 'expense'
  AND action = 'bulk_edited'
ORDER BY created_at ASC, rowid ASC;

-- name: ListAdjustmentExpenseIDsByBaselineCheckpoint :many
SELECT expense_id
FROM adjustments
WHERE baseline_checkpoint_id = ?;

-- name: DeleteOpenAdjustmentsByBaselineCheckpoint :exec
DELETE FROM adjustments
WHERE baseline_checkpoint_id = ? AND settled_checkpoint_id IS NULL;

-- name: ClearSettledCheckpointOnAdjustments :exec
UPDATE adjustments
SET settled_checkpoint_id = NULL,
    updated_at = ?
WHERE settled_checkpoint_id = ?;

-- name: DeleteExpenseSnapshotsByCheckpoint :exec
DELETE FROM expense_user_snapshots
WHERE user_checkpoint_id = ?;

-- name: DeleteSettlementUserCheckpointsByCheckpoint :exec
DELETE FROM settlement_user_checkpoints
WHERE user_checkpoint_id = ?;

-- name: DeleteUserCheckpoint :exec
DELETE FROM user_checkpoints
WHERE id = ?;

-- name: DeleteSettlementUserCheckpointsBySettlement :exec
DELETE FROM settlement_user_checkpoints
WHERE settlement_id = ?;

-- name: DeleteSettlementInGroup :exec
DELETE FROM settlements
WHERE id = ? AND group_id = ?;

-- name: DeleteExpenseSnapshotsByExpense :exec
DELETE FROM expense_user_snapshots
WHERE expense_id = ?;

-- name: ListGroupCheckpointNetSums :many
SELECT user_checkpoint_id, user_id, CAST(SUM(net_minor) AS INTEGER) AS net_minor
FROM (
    SELECT es.user_checkpoint_id, es.user_id, es.user_net_minor AS net_minor
    FROM expense_user_snapshots es
    INNER JOIN user_checkpoints uc ON uc.id = es.user_checkpoint_id
    WHERE uc.group_id = sqlc.arg(group_id)
    UNION ALL
    SELECT rs.user_checkpoint_id, rs.user_id, rs.user_net_minor AS net_minor
    FROM refund_user_snapshots rs
    INNER JOIN user_checkpoints uc ON uc.id = rs.user_checkpoint_id
    WHERE uc.group_id = sqlc.arg(group_id)
)
GROUP BY user_checkpoint_id, user_id;

-- name: CountGroupAdjustments :one
SELECT CAST(COUNT(*) AS INTEGER) AS adjustment_count
FROM adjustments
WHERE group_id = ?;
