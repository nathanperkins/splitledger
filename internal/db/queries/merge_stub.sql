-- name: CountStubExpensesInGroup :one
SELECT CAST(COUNT(*) AS INTEGER) AS count
FROM expenses
WHERE group_id = sqlc.arg(group_id)
  AND (paid_by_user_id = sqlc.arg(user_id) OR created_by = sqlc.arg(user_id));

-- name: CountStubExpenseSplitsInGroup :one
SELECT CAST(COUNT(*) AS INTEGER) AS count
FROM expense_splits es
JOIN expenses e ON e.id = es.expense_id
WHERE e.group_id = sqlc.arg(group_id)
  AND es.user_id = sqlc.arg(user_id);

-- name: CountStubExpenseCommentsInGroup :one
SELECT CAST(COUNT(*) AS INTEGER) AS count
FROM expense_comments ec
JOIN expenses e ON e.id = ec.expense_id
WHERE e.group_id = sqlc.arg(group_id)
  AND ec.user_id = sqlc.arg(user_id);

-- name: CountStubReactionsInGroup :one
SELECT CAST(COUNT(*) AS INTEGER) AS count
FROM reactions
WHERE group_id = sqlc.arg(group_id)
  AND user_id = sqlc.arg(user_id);

-- name: CountStubSettlementsInGroup :one
SELECT CAST(COUNT(*) AS INTEGER) AS count
FROM settlements
WHERE group_id = sqlc.arg(group_id)
  AND (from_user_id = sqlc.arg(user_id) OR to_user_id = sqlc.arg(user_id) OR created_by = sqlc.arg(user_id));

-- name: CountStubRefundsInGroup :one
SELECT CAST(COUNT(*) AS INTEGER) AS count
FROM refunds
WHERE group_id = sqlc.arg(group_id)
  AND (received_by_user_id = sqlc.arg(user_id) OR created_by = sqlc.arg(user_id));

-- name: CountStubRecurringRulesInGroup :one
SELECT CAST(COUNT(*) AS INTEGER) AS count
FROM recurring_rules
WHERE group_id = sqlc.arg(group_id)
  AND (paid_by_user_id = sqlc.arg(user_id) OR created_by = sqlc.arg(user_id));

-- name: CountStubImportDraftRowsInGroup :one
SELECT CAST(COUNT(*) AS INTEGER) AS count
FROM import_draft_rows r
JOIN import_drafts d ON d.id = r.draft_id
WHERE d.target_group_id = sqlc.arg(group_id)
  AND (r.paid_by_user_id = sqlc.arg(user_id) OR r.settlement_to_user_id = CAST(sqlc.arg(user_id) AS TEXT));

-- name: CountStubAttachmentsInGroup :one
SELECT CAST(COUNT(*) AS INTEGER) AS count
FROM attachments
WHERE group_id = sqlc.arg(group_id)
  AND uploaded_by = sqlc.arg(user_id);

-- name: CountStubUserCheckpointsInGroup :one
SELECT CAST(COUNT(*) AS INTEGER) AS count
FROM user_checkpoints
WHERE group_id = sqlc.arg(group_id)
  AND user_id = sqlc.arg(user_id);

-- name: CountStubAdjustmentsInGroup :one
SELECT CAST(COUNT(*) AS INTEGER) AS count
FROM adjustments
WHERE group_id = sqlc.arg(group_id)
  AND (affected_user_id = sqlc.arg(user_id) OR created_by = sqlc.arg(user_id));

-- name: DeleteGroupMember :exec
DELETE FROM group_members
WHERE group_id = ? AND user_id = ?;

-- name: ReassignExpensesPaidByInGroup :exec
UPDATE expenses
SET paid_by_user_id = sqlc.arg(target_id)
WHERE group_id = sqlc.arg(group_id)
  AND paid_by_user_id = sqlc.arg(stub_id);

-- name: ReassignExpensesCreatedByInGroup :exec
UPDATE expenses
SET created_by = sqlc.arg(target_id)
WHERE group_id = sqlc.arg(group_id)
  AND created_by = sqlc.arg(stub_id);

-- name: ReassignExpenseCommentsInGroup :execrows
UPDATE expense_comments
SET user_id = sqlc.arg(target_id)
WHERE user_id = sqlc.arg(stub_id)
  AND expense_id IN (SELECT id FROM expenses WHERE group_id = sqlc.arg(group_id));

-- name: DeduplicateReactionsInGroup :exec
DELETE FROM reactions
WHERE reactions.group_id = sqlc.arg(group_id)
  AND reactions.user_id = sqlc.arg(stub_id)
  AND EXISTS (
    SELECT 1 FROM reactions r2
    WHERE r2.group_id = reactions.group_id
      AND r2.entity_type = reactions.entity_type
      AND r2.entity_id = reactions.entity_id
      AND r2.emoji = reactions.emoji
      AND r2.user_id = sqlc.arg(target_id)
  );

-- name: ReassignReactionsInGroup :execrows
UPDATE reactions
SET user_id = sqlc.arg(target_id)
WHERE group_id = sqlc.arg(group_id)
  AND user_id = sqlc.arg(stub_id);

-- name: ReassignSettlementsFromUserInGroup :exec
UPDATE settlements
SET from_user_id = sqlc.arg(target_id)
WHERE group_id = sqlc.arg(group_id)
  AND from_user_id = sqlc.arg(stub_id);

-- name: ReassignSettlementsToUserInGroup :exec
UPDATE settlements
SET to_user_id = sqlc.arg(target_id)
WHERE group_id = sqlc.arg(group_id)
  AND to_user_id = sqlc.arg(stub_id);

-- name: ReassignSettlementsCreatedByInGroup :exec
UPDATE settlements
SET created_by = sqlc.arg(target_id)
WHERE group_id = sqlc.arg(group_id)
  AND created_by = sqlc.arg(stub_id);

-- name: ReassignAttachmentsUploadedByInGroup :execrows
UPDATE attachments
SET uploaded_by = sqlc.arg(target_id)
WHERE group_id = sqlc.arg(group_id)
  AND uploaded_by = sqlc.arg(stub_id);

-- name: ReassignGroupInvitesCreatedByInGroup :exec
UPDATE group_invites
SET created_by = sqlc.arg(target_id)
WHERE group_id = sqlc.arg(group_id)
  AND created_by = sqlc.arg(stub_id);

-- name: ReassignGroupInvitesAcceptedByInGroup :exec
UPDATE group_invites
SET accepted_by = CAST(sqlc.arg(target_id) AS TEXT)
WHERE group_id = sqlc.arg(group_id)
  AND accepted_by = CAST(sqlc.arg(stub_id) AS TEXT);

-- name: ListUserExpenseSplitsInGroup :many
SELECT es.id, es.expense_id, es.owed_minor, es.share_value, e.split_mode
FROM expense_splits es
JOIN expenses e ON e.id = es.expense_id
WHERE e.group_id = ? AND es.user_id = ?;

-- name: GetExpenseSplitForUser :one
SELECT id, owed_minor, share_value
FROM expense_splits
WHERE expense_id = ? AND user_id = ?;

-- name: ReassignExpenseSplitUser :exec
UPDATE expense_splits
SET user_id = ?
WHERE id = ?;

-- name: UpdateExpenseSplitAmounts :exec
UPDATE expense_splits
SET owed_minor = ?, share_value = ?
WHERE id = ?;

-- name: DeleteExpenseSplitByID :exec
DELETE FROM expense_splits
WHERE id = ?;

-- name: SetExpenseSplitModeExact :exec
UPDATE expenses
SET split_mode = 'exact'
WHERE id = ?;

-- name: SyncExpenseSplitShareValuesToOwed :exec
UPDATE expense_splits
SET share_value = owed_minor
WHERE expense_id = ?;

-- name: UpdateExpenseItemAssignedUserIDs :exec
UPDATE expense_items
SET assigned_user_ids_json = ?
WHERE id = ?;

-- name: ReassignExpenseSnapshotPaidByInGroup :exec
UPDATE expense_user_snapshots
SET paid_by_user_id = sqlc.arg(target_id)
WHERE paid_by_user_id = sqlc.arg(stub_id)
  AND user_checkpoint_id IN (SELECT id FROM user_checkpoints WHERE group_id = sqlc.arg(group_id));

-- name: ReassignRefundSnapshotReceivedByInGroup :exec
UPDATE refund_user_snapshots
SET received_by_user_id = sqlc.arg(target_id)
WHERE received_by_user_id = sqlc.arg(stub_id)
  AND user_checkpoint_id IN (SELECT id FROM user_checkpoints WHERE group_id = sqlc.arg(group_id));

-- name: ReassignAdjustmentsCreatedByInGroup :exec
UPDATE adjustments
SET created_by = sqlc.arg(target_id)
WHERE group_id = sqlc.arg(group_id)
  AND created_by = sqlc.arg(stub_id);

-- name: ListGroupExpenseSnapshotSplitsJSON :many
SELECT id, splits_json
FROM expense_user_snapshots
WHERE user_checkpoint_id IN (SELECT id FROM user_checkpoints WHERE group_id = ?);

-- name: UpdateExpenseSnapshotSplitsJSON :exec
UPDATE expense_user_snapshots
SET splits_json = ?
WHERE id = ?;

-- name: ListGroupRefundSnapshotSplitsJSON :many
SELECT id, splits_json
FROM refund_user_snapshots
WHERE user_checkpoint_id IN (SELECT id FROM user_checkpoints WHERE group_id = ?);

-- name: UpdateRefundSnapshotSplitsJSON :exec
UPDATE refund_user_snapshots
SET splits_json = ?
WHERE id = ?;

-- name: ListGroupAdjustmentBaselineSplitsJSON :many
SELECT id, baseline_splits_json
FROM adjustments
WHERE group_id = ?;

-- name: UpdateAdjustmentBaselineSplitsJSON :exec
UPDATE adjustments
SET baseline_splits_json = ?
WHERE id = ?;

-- name: ListGroupAdjustmentUpdatedSplitsJSON :many
SELECT id, updated_splits_json
FROM adjustments
WHERE group_id = ?;

-- name: UpdateAdjustmentUpdatedSplitsJSON :exec
UPDATE adjustments
SET updated_splits_json = ?
WHERE id = ?;

-- name: ListUserExpenseIDsInGroup :many
SELECT e.id
FROM expenses e
WHERE e.group_id = sqlc.arg(group_id)
  AND (e.paid_by_user_id = sqlc.arg(user_id)
    OR EXISTS (SELECT 1 FROM expense_splits es WHERE es.expense_id = e.id AND es.user_id = sqlc.arg(user_id)));

-- name: ListUserRefundIDsInGroup :many
SELECT r.id
FROM refunds r
WHERE r.group_id = sqlc.arg(group_id)
  AND (r.received_by_user_id = sqlc.arg(user_id) OR r.splits_json LIKE CAST(sqlc.arg(splits_like) AS TEXT));

-- name: ListExpenseSnapshotsByUserAscSeq :many
SELECT s.expense_id, s.owed_minor, s.user_net_minor
FROM expense_user_snapshots s
JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
WHERE uc.group_id = ? AND s.user_id = ?
ORDER BY uc.seq ASC;

-- name: ListRefundSnapshotsByUserAscSeq :many
SELECT s.refund_id, s.credited_minor, s.user_net_minor
FROM refund_user_snapshots s
JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
WHERE uc.group_id = ? AND s.user_id = ?
ORDER BY uc.seq ASC;

-- name: DeleteExpenseSnapshotsForUserInGroup :exec
DELETE FROM expense_user_snapshots
WHERE expense_user_snapshots.expense_id = sqlc.arg(expense_id)
  AND expense_user_snapshots.user_id = sqlc.arg(user_id)
  AND expense_user_snapshots.user_checkpoint_id IN (SELECT uc.id FROM user_checkpoints uc WHERE uc.group_id = sqlc.arg(group_id));

-- name: DeleteAdjustmentsForExpenseUserInGroup :exec
DELETE FROM adjustments
WHERE group_id = ? AND expense_id = ? AND affected_user_id = ?;

-- name: GetLatestExpenseSnapshotIDForUser :one
SELECT s.id
FROM expense_user_snapshots s
JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
WHERE uc.group_id = ? AND s.expense_id = ? AND s.user_id = ?
ORDER BY uc.seq DESC
LIMIT 1;

-- name: UpdateExpenseSnapshotAmounts :exec
UPDATE expense_user_snapshots
SET owed_minor = ?, user_net_minor = ?
WHERE id = ?;

-- name: DeleteRefundSnapshotsForUserInGroup :exec
DELETE FROM refund_user_snapshots
WHERE refund_user_snapshots.refund_id = sqlc.arg(refund_id)
  AND refund_user_snapshots.user_id = sqlc.arg(user_id)
  AND refund_user_snapshots.user_checkpoint_id IN (SELECT uc.id FROM user_checkpoints uc WHERE uc.group_id = sqlc.arg(group_id));

-- name: GetLatestRefundSnapshotIDForUser :one
SELECT s.id
FROM refund_user_snapshots s
JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
WHERE uc.group_id = ? AND s.refund_id = ? AND s.user_id = ?
ORDER BY uc.seq DESC
LIMIT 1;

-- name: UpdateRefundSnapshotAmounts :exec
UPDATE refund_user_snapshots
SET credited_minor = ?, user_net_minor = ?
WHERE id = ?;

-- name: GetLatestExpenseSnapshotBaselineForUser :one
SELECT s.user_checkpoint_id, s.total_minor, s.user_net_minor, s.splits_json
FROM expense_user_snapshots s
JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
WHERE uc.group_id = ? AND s.expense_id = ? AND s.user_id = ?
ORDER BY uc.seq DESC
LIMIT 1;

-- name: UpdateMergedOpenAdjustment :exec
UPDATE adjustments
SET baseline_checkpoint_id = ?,
    baseline_user_net_minor = ?,
    updated_total_minor = ?,
    updated_user_net_minor = ?,
    delta_minor = ?,
    updated_at = ?
WHERE id = ?;

-- name: ListSettlementIDsBetweenUsers :many
SELECT id
FROM settlements
WHERE group_id = sqlc.arg(group_id)
  AND ((from_user_id = sqlc.arg(user_a) AND to_user_id = sqlc.arg(user_b))
    OR (from_user_id = sqlc.arg(user_b) AND to_user_id = sqlc.arg(user_a)));

-- name: ClearDraftRowCommittedSettlementID :exec
UPDATE import_draft_rows
SET committed_settlement_id = NULL
WHERE committed_settlement_id = ?;

-- name: ListUserCheckpointIDsBySettlement :many
SELECT id
FROM user_checkpoints
WHERE settlement_id = ?;

-- name: ListAdjustmentExpenseIDsByCheckpoint :many
SELECT DISTINCT expense_id
FROM adjustments
WHERE baseline_checkpoint_id = sqlc.arg(checkpoint_id)
   OR settled_checkpoint_id = CAST(sqlc.arg(checkpoint_id) AS TEXT);

-- name: DeleteAdjustmentsByCheckpoint :exec
DELETE FROM adjustments
WHERE baseline_checkpoint_id = sqlc.arg(checkpoint_id)
   OR settled_checkpoint_id = CAST(sqlc.arg(checkpoint_id) AS TEXT);

-- name: OffsetUserCheckpointSeqs :exec
UPDATE user_checkpoints
SET seq = seq + 1000000
WHERE group_id = ? AND user_id = ?;

-- name: GetUserCheckpointIDBySettlementUser :one
SELECT id
FROM user_checkpoints
WHERE settlement_id = ? AND user_id = ?;

-- name: ReassignUserCheckpointUser :exec
UPDATE user_checkpoints
SET user_id = ?
WHERE id = ?;

-- name: ReassignSettlementUserCheckpointUser :exec
UPDATE settlement_user_checkpoints
SET user_id = ?
WHERE user_checkpoint_id = ?;

-- name: ReassignExpenseSnapshotsUserForCheckpoint :exec
UPDATE expense_user_snapshots
SET user_id = sqlc.arg(target_id)
WHERE user_checkpoint_id = sqlc.arg(checkpoint_id)
  AND user_id = sqlc.arg(stub_id);

-- name: ReassignRefundSnapshotsUserForCheckpoint :exec
UPDATE refund_user_snapshots
SET user_id = sqlc.arg(target_id)
WHERE user_checkpoint_id = sqlc.arg(checkpoint_id)
  AND user_id = sqlc.arg(stub_id);

-- name: ReassignAdjustmentBaselineCheckpoint :exec
UPDATE adjustments
SET baseline_checkpoint_id = sqlc.arg(target_checkpoint_id)
WHERE baseline_checkpoint_id = sqlc.arg(src_checkpoint_id);

-- name: ReassignAdjustmentSettledCheckpoint :exec
UPDATE adjustments
SET settled_checkpoint_id = CAST(sqlc.arg(target_checkpoint_id) AS TEXT)
WHERE settled_checkpoint_id = CAST(sqlc.arg(src_checkpoint_id) AS TEXT);

-- name: ListUserCheckpointIDsChronological :many
SELECT id
FROM user_checkpoints
WHERE group_id = ? AND user_id = ?
ORDER BY settled_date ASC, created_at ASC, id ASC;

-- name: SetUserCheckpointSeq :exec
UPDATE user_checkpoints
SET seq = ?
WHERE id = ?;

-- name: GetExpenseSnapshotForCheckpointUser :one
SELECT id, owed_minor, user_net_minor
FROM expense_user_snapshots
WHERE expense_id = ? AND user_checkpoint_id = ? AND user_id = ?;

-- name: MoveExpenseSnapshotToCheckpointUser :exec
UPDATE expense_user_snapshots
SET user_checkpoint_id = ?, user_id = ?
WHERE id = ?;

-- name: DeleteExpenseSnapshotByID :exec
DELETE FROM expense_user_snapshots
WHERE id = ?;

-- name: GetRefundSnapshotForCheckpointUser :one
SELECT id, credited_minor, user_net_minor
FROM refund_user_snapshots
WHERE refund_id = ? AND user_checkpoint_id = ? AND user_id = ?;

-- name: MoveRefundSnapshotToCheckpointUser :exec
UPDATE refund_user_snapshots
SET user_checkpoint_id = ?, user_id = ?
WHERE id = ?;

-- name: DeleteRefundSnapshotByID :exec
DELETE FROM refund_user_snapshots
WHERE id = ?;

-- name: ListUserAdjustmentsInGroup :many
SELECT id, expense_id, baseline_user_net_minor, updated_user_net_minor, delta_minor, settled_checkpoint_id
FROM adjustments
WHERE group_id = ? AND affected_user_id = ?;

-- name: ReassignAdjustmentAffectedUser :exec
UPDATE adjustments
SET affected_user_id = ?
WHERE id = ?;

-- name: DeleteAdjustmentByID :exec
DELETE FROM adjustments
WHERE id = ?;

-- name: UpdateAdjustmentAmounts :exec
UPDATE adjustments
SET baseline_user_net_minor = ?, updated_user_net_minor = ?, delta_minor = ?
WHERE id = ?;

-- name: ReassignRefundsReceivedByInGroup :exec
UPDATE refunds
SET received_by_user_id = sqlc.arg(target_id)
WHERE group_id = sqlc.arg(group_id)
  AND received_by_user_id = sqlc.arg(stub_id);

-- name: ReassignRefundsCreatedByInGroup :exec
UPDATE refunds
SET created_by = sqlc.arg(target_id)
WHERE group_id = sqlc.arg(group_id)
  AND created_by = sqlc.arg(stub_id);

-- name: UpdateRefundSplitsJSON :exec
UPDATE refunds
SET splits_json = ?
WHERE id = ?;

-- name: ReassignRecurringRulesPaidByInGroup :exec
UPDATE recurring_rules
SET paid_by_user_id = sqlc.arg(target_id)
WHERE group_id = sqlc.arg(group_id)
  AND paid_by_user_id = sqlc.arg(stub_id);

-- name: ReassignRecurringRulesCreatedByInGroup :exec
UPDATE recurring_rules
SET created_by = sqlc.arg(target_id)
WHERE group_id = sqlc.arg(group_id)
  AND created_by = sqlc.arg(stub_id);

-- name: UpdateRecurringRuleSplitConfigJSON :exec
UPDATE recurring_rules
SET split_config_json = ?
WHERE id = ?;

-- name: ReassignImportDraftRowsPaidByInGroup :exec
UPDATE import_draft_rows
SET paid_by_user_id = sqlc.arg(target_id)
WHERE paid_by_user_id = sqlc.arg(stub_id)
  AND draft_id IN (SELECT id FROM import_drafts WHERE target_group_id = sqlc.arg(group_id));

-- name: ReassignImportDraftRowsSettlementToInGroup :exec
UPDATE import_draft_rows
SET settlement_to_user_id = CAST(sqlc.arg(target_id) AS TEXT)
WHERE settlement_to_user_id = CAST(sqlc.arg(stub_id) AS TEXT)
  AND draft_id IN (SELECT id FROM import_drafts WHERE target_group_id = sqlc.arg(group_id));

-- name: DeselectSelfSettlementImportDraftRowsInGroup :exec
UPDATE import_draft_rows
SET selected = 0
WHERE is_settlement = 1
  AND committed_settlement_id IS NULL
  AND paid_by_user_id = settlement_to_user_id
  AND draft_id IN (SELECT id FROM import_drafts WHERE target_group_id = ?);

-- name: ListGroupImportDraftRowSplitConfigs :many
SELECT r.id, r.split_config_json
FROM import_draft_rows r
JOIN import_drafts d ON d.id = r.draft_id
WHERE d.target_group_id = ?;

-- name: UpdateImportDraftRowSplitConfigJSON :exec
UPDATE import_draft_rows
SET split_config_json = ?
WHERE id = ?;

-- name: ReassignActivityLogsActorInGroup :execrows
UPDATE activity_logs
SET actor_user_id = sqlc.arg(target_id)
WHERE group_id = sqlc.arg(group_id)
  AND actor_user_id = sqlc.arg(stub_id);

-- name: UpdateActivityLogBeforeAfterJSON :exec
UPDATE activity_logs
SET before_json = ?, after_json = ?
WHERE id = ?;
