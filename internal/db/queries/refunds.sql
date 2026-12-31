-- name: CreateRefund :one
INSERT INTO refunds (
    id, group_id, expense_id, description, refund_date, amount_minor, currency,
    received_by_user_id, mode, refunded_items_json, splits_json, status, note,
    deleted_at, created_by, created_at, updated_at
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetRefundInGroup :one
SELECT * FROM refunds
WHERE id = ? AND group_id = ?;

-- name: ListGroupRefunds :many
SELECT * FROM refunds
WHERE group_id = ?
ORDER BY refund_date DESC, created_at DESC, rowid DESC;

-- name: ListExpenseRefunds :many
SELECT * FROM refunds
WHERE group_id = ? AND expense_id = ?
ORDER BY refund_date ASC, created_at ASC, rowid ASC;

-- name: UpdateRefundStatusAndMeta :one
UPDATE refunds
SET status = ?,
    description = ?,
    refund_date = ?,
    note = ?,
    updated_at = ?
WHERE id = ? AND group_id = ? AND deleted_at IS NULL
RETURNING *;

-- name: UpdateRefundAmountAndMeta :one
UPDATE refunds
SET status = ?,
    description = ?,
    refund_date = ?,
    note = ?,
    amount_minor = ?,
    splits_json = ?,
    updated_at = ?
WHERE id = ? AND group_id = ? AND deleted_at IS NULL
RETURNING *;

-- name: UpdateRefundReceiptURI :one
UPDATE refunds
SET receipt_uri = ?,
    updated_at = ?
WHERE id = ? AND group_id = ? AND deleted_at IS NULL
RETURNING *;

-- name: SoftDeleteRefund :one
UPDATE refunds
SET deleted_at = ?,
    updated_at = ?
WHERE id = ? AND group_id = ? AND deleted_at IS NULL
RETURNING *;

-- name: RestoreRefund :one
UPDATE refunds
SET deleted_at = NULL,
    updated_at = ?
WHERE id = ? AND group_id = ? AND deleted_at IS NOT NULL
RETURNING *;

-- name: CreateRefundUserSnapshot :one
INSERT INTO refund_user_snapshots (
    id, refund_id, expense_id, user_checkpoint_id, user_id,
    description, refund_date, amount_minor, received_by_user_id,
    credited_minor, user_net_minor, splits_json, created_at
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: ListRefundSnapshotsForCheckpoint :many
SELECT * FROM refund_user_snapshots
WHERE user_checkpoint_id = ?
ORDER BY refund_date DESC, created_at DESC, rowid DESC;

-- name: ListLatestRefundSnapshotsForUser :many
SELECT rs.*, uc.seq AS checkpoint_seq, uc.settled_date AS checkpoint_settled_date
FROM refund_user_snapshots rs
INNER JOIN user_checkpoints uc ON uc.id = rs.user_checkpoint_id
WHERE uc.group_id = ? AND rs.user_id = ?
  AND uc.seq = (
      SELECT MAX(uc2.seq)
      FROM refund_user_snapshots rs2
      INNER JOIN user_checkpoints uc2 ON uc2.id = rs2.user_checkpoint_id
      WHERE uc2.group_id = uc.group_id
        AND rs2.user_id = rs.user_id
        AND rs2.refund_id = rs.refund_id
  )
ORDER BY rs.refund_date DESC, rs.created_at DESC, rs.rowid DESC;

-- name: ListRefundSnapshotsForExpense :many
SELECT rs.*, uc.seq AS checkpoint_seq, uc.settled_date AS checkpoint_settled_date
FROM refund_user_snapshots rs
INNER JOIN user_checkpoints uc ON uc.id = rs.user_checkpoint_id
WHERE uc.group_id = ? AND rs.expense_id = ?
ORDER BY uc.seq ASC, rs.created_at ASC, rs.rowid ASC;

-- name: ListRefundSnapshotCountsForGroup :many
SELECT rs.refund_id, CAST(COUNT(*) AS INTEGER) AS snapshot_count
FROM refund_user_snapshots rs
INNER JOIN user_checkpoints uc ON uc.id = rs.user_checkpoint_id
WHERE uc.group_id = ?
GROUP BY rs.refund_id;

-- name: CountRefundSnapshots :one
SELECT CAST(COUNT(*) AS INTEGER) AS snapshot_count
FROM refund_user_snapshots
WHERE refund_id = ?;

-- name: ListGroupRefundSnapshots :many
SELECT rs.*
FROM refund_user_snapshots rs
INNER JOIN user_checkpoints uc ON uc.id = rs.user_checkpoint_id
WHERE uc.group_id = ?
ORDER BY uc.seq ASC, rs.created_at ASC, rs.rowid ASC;

-- name: DeleteRefundSnapshotsByCheckpoint :exec
DELETE FROM refund_user_snapshots
WHERE user_checkpoint_id = ?;
