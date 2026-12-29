-- name: ListReconciliationFindingStates :many
SELECT fingerprint, check_name, severity, first_seen_at, last_seen_at,
       CAST(COALESCE(alerted_severity, '') AS TEXT) AS alerted_severity
FROM reconciliation_findings;

-- name: UpsertReconciliationState :exec
INSERT INTO reconciliation_state (id, last_run_at, duration_ms, status, checks_json, total_findings)
VALUES (1, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
    last_run_at = excluded.last_run_at,
    duration_ms = excluded.duration_ms,
    status = excluded.status,
    checks_json = excluded.checks_json,
    total_findings = excluded.total_findings;

-- name: UpsertReconciliationFinding :exec
INSERT INTO reconciliation_findings (
    fingerprint, check_name, severity, group_id, entity_id,
    summary, expected_minor, actual_minor, first_seen_at, last_seen_at, alerted_severity
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(fingerprint) DO UPDATE SET
    check_name = excluded.check_name,
    severity = excluded.severity,
    group_id = excluded.group_id,
    entity_id = excluded.entity_id,
    summary = excluded.summary,
    expected_minor = excluded.expected_minor,
    actual_minor = excluded.actual_minor,
    last_seen_at = excluded.last_seen_at,
    alerted_severity = COALESCE(reconciliation_findings.alerted_severity, excluded.alerted_severity);

-- name: DeleteReconciliationFinding :exec
DELETE FROM reconciliation_findings
WHERE fingerprint = ?;

-- name: MarkReconciliationFindingAlerted :exec
UPDATE reconciliation_findings
SET alerted_severity = CASE
    WHEN alerted_severity = 'error' OR CAST(sqlc.arg(severity) AS TEXT) = 'error' THEN 'error'
    ELSE CAST(sqlc.arg(severity) AS TEXT)
END
WHERE fingerprint = sqlc.arg(fingerprint);

-- name: UpdateReconciliationLastAlertAt :exec
UPDATE reconciliation_state
SET last_alert_at = ?
WHERE id = 1;

-- name: GetReconciliationState :one
SELECT last_run_at, duration_ms, status, checks_json, total_findings, last_alert_at
FROM reconciliation_state
WHERE id = 1;

-- name: ListReconciliationFindings :many
SELECT fingerprint, check_name, severity, group_id, entity_id,
       summary, expected_minor, actual_minor, first_seen_at, last_seen_at
FROM reconciliation_findings
ORDER BY check_name ASC, fingerprint ASC;

-- name: ListActiveExpensesWithSplitsForReconciliation :many
SELECT e.id, e.group_id, e.amount_minor, sp.id AS split_id, sp.owed_minor
FROM expenses e
LEFT JOIN expense_splits sp ON sp.expense_id = e.id
WHERE e.deleted_at IS NULL
ORDER BY e.id ASC, sp.id ASC;

-- name: ListActiveExpensesWithItemsForReconciliation :many
SELECT e.id, e.group_id, e.split_mode, e.amount_minor, e.tax_minor, e.tip_minor,
       i.id AS item_id, i.amount_minor AS item_amount_minor, i.quantity, i.allocation_mode,
       i.assigned_user_ids_json, i.category
FROM expenses e
INNER JOIN expense_items i ON i.expense_id = e.id
WHERE e.deleted_at IS NULL
ORDER BY e.id ASC, i.id ASC;

-- name: ListExpenseParentsForReconciliation :many
SELECT id, group_id, amount_minor
FROM expenses;

-- name: ListExpenseItemMetaForReconciliation :many
SELECT id, expense_id, allocation_mode
FROM expense_items;

-- name: ListActiveRefundsForReconciliation :many
SELECT id, group_id, expense_id, amount_minor, mode, refunded_items_json, splits_json
FROM refunds
WHERE deleted_at IS NULL
ORDER BY id ASC;

-- name: ListGroupCategoriesForReconciliation :many
SELECT id, categories_json, category_icons_json
FROM groups
ORDER BY id ASC;

-- name: ListOrphanAdjustmentsForReconciliation :many
SELECT a.id, a.group_id, a.expense_id, a.delta_minor,
       CAST(CASE WHEN e.id IS NULL OR e.group_id <> a.group_id THEN 1 ELSE 0 END AS INTEGER) AS bad_exp,
       CAST(CASE WHEN bc.id IS NULL OR bc.group_id <> a.group_id OR bc.user_id <> a.affected_user_id THEN 1 ELSE 0 END AS INTEGER) AS bad_base,
       CAST(CASE WHEN a.settled_checkpoint_id IS NOT NULL AND (sc.id IS NULL OR sc.group_id <> a.group_id OR sc.user_id <> a.affected_user_id) THEN 1 ELSE 0 END AS INTEGER) AS bad_settled
FROM adjustments a
LEFT JOIN expenses e ON e.id = a.expense_id
LEFT JOIN user_checkpoints bc ON bc.id = a.baseline_checkpoint_id
LEFT JOIN user_checkpoints sc ON sc.id = a.settled_checkpoint_id
WHERE e.id IS NULL
   OR e.group_id <> a.group_id
   OR bc.id IS NULL
   OR bc.group_id <> a.group_id
   OR bc.user_id <> a.affected_user_id
   OR (a.settled_checkpoint_id IS NOT NULL AND (sc.id IS NULL OR sc.group_id <> a.group_id OR sc.user_id <> a.affected_user_id))
   OR a.delta_minor = 0
ORDER BY a.id ASC;

-- name: ListOrphanExpenseSnapshotsForReconciliation :many
SELECT s.id, CAST(COALESCE(uc.group_id, e.group_id, '') AS TEXT) AS group_id, s.expense_id, s.user_checkpoint_id
FROM expense_user_snapshots s
LEFT JOIN expenses e ON e.id = s.expense_id
LEFT JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
WHERE e.id IS NULL
   OR uc.id IS NULL
   OR e.group_id <> uc.group_id
   OR s.user_id <> uc.user_id
ORDER BY s.id ASC;

-- name: ListOrphanRefundSnapshotsForReconciliation :many
SELECT rs.id, CAST(COALESCE(uc.group_id, r.group_id, '') AS TEXT) AS group_id, rs.refund_id, rs.user_checkpoint_id
FROM refund_user_snapshots rs
LEFT JOIN refunds r ON r.id = rs.refund_id
LEFT JOIN user_checkpoints uc ON uc.id = rs.user_checkpoint_id
WHERE r.id IS NULL
   OR rs.expense_id <> r.expense_id
   OR uc.id IS NULL
   OR r.group_id <> uc.group_id
   OR rs.user_id <> uc.user_id
ORDER BY rs.id ASC;

-- name: ListOrphanSettlementCheckpointsForReconciliation :many
SELECT suc.settlement_id, suc.user_id, suc.user_checkpoint_id,
       CAST(COALESCE(uc.group_id, st.group_id, '') AS TEXT) AS group_id
FROM settlement_user_checkpoints suc
LEFT JOIN settlements st ON st.id = suc.settlement_id
LEFT JOIN user_checkpoints uc ON uc.id = suc.user_checkpoint_id
WHERE st.id IS NULL
   OR uc.id IS NULL
   OR st.group_id <> uc.group_id
   OR suc.user_id <> uc.user_id
ORDER BY suc.settlement_id ASC, suc.user_id ASC;

-- name: ListGroupIDsForReconciliation :many
SELECT id
FROM groups
ORDER BY id ASC;

-- name: ListExpenseSnapshotKeysForReconciliation :many
SELECT user_id, expense_id
FROM expense_user_snapshots;

-- name: ListRefundSnapshotKeysForReconciliation :many
SELECT user_id, refund_id
FROM refund_user_snapshots;

-- name: ListSettlementCheckpointKeysForReconciliation :many
SELECT user_id, settlement_id
FROM settlement_user_checkpoints;

-- name: ListGroupMemberKeysForReconciliation :many
SELECT group_id, user_id
FROM group_members;

-- name: ListActiveExpenseBalanceRowsForReconciliation :many
SELECT e.id, e.group_id, e.paid_by_user_id, e.amount_minor, sp.user_id AS split_user_id, sp.owed_minor
FROM expenses e
LEFT JOIN expense_splits sp ON sp.expense_id = e.id
WHERE e.deleted_at IS NULL
ORDER BY e.id ASC, sp.id ASC;

-- name: ListConfirmedActiveRefundsForReconciliation :many
SELECT id, group_id, received_by_user_id, amount_minor, splits_json
FROM refunds
WHERE deleted_at IS NULL AND status = 'confirmed';

-- name: ListSettlementsForReconciliation :many
SELECT id, group_id, from_user_id, to_user_id, amount_minor
FROM settlements;

-- name: ListOpenAdjustmentsForReconciliation :many
SELECT group_id, affected_user_id, delta_minor
FROM adjustments
WHERE settled_checkpoint_id IS NULL;
