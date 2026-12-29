package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/push"
)

// MergeStubSummaryDTO summarizes the records reassigned during a placeholder user merge.
type MergeStubSummaryDTO struct {
	StubUserID          string `json:"stub_user_id"`
	TargetUserID        string `json:"target_user_id"`
	ExpensesUpdated     int64  `json:"expenses_updated"`
	SplitsUpdated       int64  `json:"splits_updated"`
	SplitsMerged        int64  `json:"splits_merged"`
	CommentsUpdated     int64  `json:"comments_updated"`
	ReactionsUpdated    int64  `json:"reactions_updated"`
	SettlementsUpdated  int64  `json:"settlements_updated"`
	SettlementsRemoved  int64  `json:"settlements_removed"`
	RefundsUpdated      int64  `json:"refunds_updated"`
	RecurringUpdated    int64  `json:"recurring_updated"`
	DraftRowsUpdated    int64  `json:"draft_rows_updated"`
	AttachmentsUpdated  int64  `json:"attachments_updated"`
	CheckpointsUpdated  int64  `json:"checkpoints_updated"`
	AdjustmentsUpdated  int64  `json:"adjustments_updated"`
	ActivityLogsUpdated int64  `json:"activity_logs_updated"`
	StubUserDeleted     bool   `json:"stub_user_deleted"`
}

type mergeStubPreviewInput struct {
	GroupID    string `path:"groupId" doc:"Group ID"`
	StubUserID string `path:"stubUserId" doc:"Placeholder (is_stub) user ID"`
}

type mergeStubPreviewOutput struct {
	Body MergeStubSummaryDTO
}

type mergeStubInput struct {
	GroupID string `path:"groupId" doc:"Group ID"`
	Body    struct {
		StubUserID   string `json:"stub_user_id" minLength:"1" maxLength:"128" doc:"Placeholder (is_stub) user ID in this group"`
		TargetUserID string `json:"target_user_id" minLength:"1" maxLength:"128" doc:"Real (non-stub) target user ID in this group"`
	}
}

type mergeStubOutput struct {
	Body struct {
		Group   GroupDetailDTO      `json:"group"`
		Summary MergeStubSummaryDTO `json:"summary"`
	}
}

func (s *server) registerMergeStubRoutes(humaAPI huma.API) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "preview-merge-stub-member",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/members/{stubUserId}/merge-preview",
		Summary:     "Preview placeholder member merge",
		Description: "Returns counts of records in the group referencing the placeholder member before an owner merges them into a real user.",
		Tags:        []string{"Groups"},
	}, s.handlePreviewMergeStubMember)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "merge-stub-member",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/members/merge",
		Summary:     "Merge placeholder member into real user",
		Description: "Owner-only atomic operation that reassigns all references to a placeholder (is_stub) member inside the group to a real member and deletes the placeholder user if no references remain anywhere.",
		Tags:        []string{"Groups"},
	}, s.handleMergeStubMember)
}

func (s *server) handlePreviewMergeStubMember(ctx context.Context, in *mergeStubPreviewInput) (*mergeStubPreviewOutput, error) {
	stubID := strings.TrimSpace(in.StubUserID)
	if stubID == "" {
		return nil, huma.Error422UnprocessableEntity("stub_user_id is required")
	}

	var summary MergeStubSummaryDTO
	err := s.runReadConnTx(ctx, func(ctx context.Context, conn *sql.Conn, q *sqlc.Queries) error {
		_, group, err := s.requireGroupOwnerTx(ctx, conn, q, in.GroupID)
		if err != nil {
			return err
		}
		stubUser, err := q.GetUserByID(ctx, stubID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("placeholder user not found")
			}
			return err
		}
		if stubUser.IsStub != 1 {
			return huma.Error422UnprocessableEntity("source user is not a placeholder member")
		}
		inGroup, err := q.IsGroupMember(ctx, sqlc.IsGroupMemberParams{GroupID: group.ID, UserID: stubID})
		if err != nil {
			return err
		}
		if !inGroup {
			return huma.Error404NotFound("placeholder user is not a member of this group")
		}

		summary.StubUserID = stubID
		if summary.ExpensesUpdated, err = q.CountStubExpensesInGroup(ctx, sqlc.CountStubExpensesInGroupParams{GroupID: group.ID, UserID: stubID}); err != nil {
			return err
		}
		if summary.SplitsUpdated, err = q.CountStubExpenseSplitsInGroup(ctx, sqlc.CountStubExpenseSplitsInGroupParams{GroupID: group.ID, UserID: stubID}); err != nil {
			return err
		}
		if summary.CommentsUpdated, err = q.CountStubExpenseCommentsInGroup(ctx, sqlc.CountStubExpenseCommentsInGroupParams{GroupID: group.ID, UserID: stubID}); err != nil {
			return err
		}
		if summary.ReactionsUpdated, err = q.CountStubReactionsInGroup(ctx, sqlc.CountStubReactionsInGroupParams{GroupID: group.ID, UserID: stubID}); err != nil {
			return err
		}
		if summary.SettlementsUpdated, err = q.CountStubSettlementsInGroup(ctx, sqlc.CountStubSettlementsInGroupParams{GroupID: group.ID, UserID: stubID}); err != nil {
			return err
		}
		if summary.RefundsUpdated, err = q.CountStubRefundsInGroup(ctx, sqlc.CountStubRefundsInGroupParams{GroupID: group.ID, UserID: stubID}); err != nil {
			return err
		}
		if summary.RecurringUpdated, err = q.CountStubRecurringRulesInGroup(ctx, sqlc.CountStubRecurringRulesInGroupParams{GroupID: group.ID, UserID: stubID}); err != nil {
			return err
		}
		if summary.DraftRowsUpdated, err = q.CountStubImportDraftRowsInGroup(ctx, sqlc.CountStubImportDraftRowsInGroupParams{GroupID: group.ID, UserID: stubID}); err != nil {
			return err
		}
		if summary.AttachmentsUpdated, err = q.CountStubAttachmentsInGroup(ctx, sqlc.CountStubAttachmentsInGroupParams{GroupID: group.ID, UserID: stubID}); err != nil {
			return err
		}
		if summary.CheckpointsUpdated, err = q.CountStubUserCheckpointsInGroup(ctx, sqlc.CountStubUserCheckpointsInGroupParams{GroupID: group.ID, UserID: stubID}); err != nil {
			return err
		}
		if summary.AdjustmentsUpdated, err = q.CountStubAdjustmentsInGroup(ctx, sqlc.CountStubAdjustmentsInGroupParams{GroupID: group.ID, UserID: stubID}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "preview merge stub member failed", "failed to preview placeholder member merge")
	}
	return &mergeStubPreviewOutput{Body: summary}, nil
}

func (s *server) handleMergeStubMember(ctx context.Context, in *mergeStubInput) (*mergeStubOutput, error) {
	stubID := strings.TrimSpace(in.Body.StubUserID)
	targetID := strings.TrimSpace(in.Body.TargetUserID)
	if stubID == "" || targetID == "" {
		return nil, huma.Error422UnprocessableEntity("stub_user_id and target_user_id are required")
	}
	if stubID == targetID {
		return nil, huma.Error422UnprocessableEntity("cannot merge a user into themselves")
	}

	var (
		outDetail GroupDetailDTO
		summary   MergeStubSummaryDTO
		actorID   string
		groupName string
		pushBody  string
	)
	err := s.runWriteConnTx(ctx, func(ctx context.Context, conn *sql.Conn, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupOwnerTx(ctx, conn, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		groupName = group.Name
		stubUser, err := q.GetUserByID(ctx, stubID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("placeholder user not found")
			}
			return err
		}
		if stubUser.IsStub != 1 {
			return huma.Error422UnprocessableEntity("source user is not a placeholder member")
		}
		targetUser, err := q.GetUserByID(ctx, targetID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("target user not found")
			}
			return err
		}
		if targetUser.IsStub == 1 {
			return huma.Error422UnprocessableEntity("target user must be a real (non-placeholder) account")
		}

		stubMember, err := q.IsGroupMember(ctx, sqlc.IsGroupMemberParams{GroupID: group.ID, UserID: stubID})
		if err != nil {
			return err
		}
		if !stubMember {
			return huma.Error404NotFound("placeholder user is not a member of this group")
		}
		targetMember, err := q.IsGroupMember(ctx, sqlc.IsGroupMemberParams{GroupID: group.ID, UserID: targetID})
		if err != nil {
			return err
		}
		if !targetMember {
			return huma.Error422UnprocessableEntity("target user must already be a member of this group")
		}

		summary = MergeStubSummaryDTO{
			StubUserID:   stubID,
			TargetUserID: targetID,
		}

		// Count distinct rows matching preview before rewriting multiple columns.
		if summary.ExpensesUpdated, err = q.CountStubExpensesInGroup(ctx, sqlc.CountStubExpensesInGroupParams{GroupID: group.ID, UserID: stubID}); err != nil {
			return err
		}
		if summary.SettlementsUpdated, err = q.CountStubSettlementsInGroup(ctx, sqlc.CountStubSettlementsInGroupParams{GroupID: group.ID, UserID: stubID}); err != nil {
			return err
		}
		if summary.RefundsUpdated, err = q.CountStubRefundsInGroup(ctx, sqlc.CountStubRefundsInGroupParams{GroupID: group.ID, UserID: stubID}); err != nil {
			return err
		}
		if summary.RecurringUpdated, err = q.CountStubRecurringRulesInGroup(ctx, sqlc.CountStubRecurringRulesInGroupParams{GroupID: group.ID, UserID: stubID}); err != nil {
			return err
		}
		if summary.DraftRowsUpdated, err = q.CountStubImportDraftRowsInGroup(ctx, sqlc.CountStubImportDraftRowsInGroupParams{GroupID: group.ID, UserID: stubID}); err != nil {
			return err
		}

		// Snapshot pre-merge participation and latest checkpoint snapshots BEFORE mutating any table.
		preMerge, err := capturePreMergeSnapshotStateTx(ctx, q, group.ID, stubID, targetID)
		if err != nil {
			return err
		}

		// 1. group_members: preserve target's role/joined_at; remove stub membership.
		if err := q.DeleteGroupMember(ctx, sqlc.DeleteGroupMemberParams{GroupID: group.ID, UserID: stubID}); err != nil {
			return fmt.Errorf("delete stub group_members: %w", err)
		}

		// 2. groups.default_split_config_json
		if updatedJSON, changed := rewriteSplitConfigJSON(group.DefaultSplitConfigJson, stubID, targetID); changed {
			group, err = q.UpdateGroupDefaultSplit(ctx, sqlc.UpdateGroupDefaultSplitParams{
				DefaultSplitMode:       group.DefaultSplitMode,
				DefaultSplitConfigJson: updatedJSON,
				ID:                     group.ID,
			})
			if err != nil {
				return fmt.Errorf("update group default_split_config_json: %w", err)
			}
		}

		// 3. expenses (paid_by_user_id, created_by)
		if err := q.ReassignExpensesPaidByInGroup(ctx, sqlc.ReassignExpensesPaidByInGroupParams{TargetID: targetID, GroupID: group.ID, StubID: stubID}); err != nil {
			return fmt.Errorf("update expenses paid_by_user_id: %w", err)
		}
		if err := q.ReassignExpensesCreatedByInGroup(ctx, sqlc.ReassignExpensesCreatedByInGroupParams{TargetID: targetID, GroupID: group.ID, StubID: stubID}); err != nil {
			return fmt.Errorf("update expenses created_by: %w", err)
		}

		// 4. expense_splits (handle UNIQUE(expense_id, user_id) collisions by summing owed_minor and share_value).
		if err := mergeExpenseSplitsTx(ctx, q, group.ID, stubID, targetID, &summary); err != nil {
			return err
		}

		// 5. expense_items.assigned_user_ids_json
		if err := mergeExpenseItemsTx(ctx, q, group.ID, stubID, targetID); err != nil {
			return err
		}

		// 6. expense_comments
		summary.CommentsUpdated, err = q.ReassignExpenseCommentsInGroup(ctx, sqlc.ReassignExpenseCommentsInGroupParams{TargetID: targetID, StubID: stubID, GroupID: group.ID})
		if err != nil {
			return fmt.Errorf("update expense_comments: %w", err)
		}

		// 7. reactions (deduplicate UNIQUE(entity_type, entity_id, user_id, emoji)).
		if err := q.DeduplicateReactionsInGroup(ctx, sqlc.DeduplicateReactionsInGroupParams{GroupID: group.ID, StubID: stubID, TargetID: targetID}); err != nil {
			return fmt.Errorf("deduplicate reactions: %w", err)
		}
		summary.ReactionsUpdated, err = q.ReassignReactionsInGroup(ctx, sqlc.ReassignReactionsInGroupParams{TargetID: targetID, GroupID: group.ID, StubID: stubID})
		if err != nil {
			return fmt.Errorf("update reactions: %w", err)
		}

		// 8. Checkpoints, snapshots, and adjustments JSON/payer rewrites BEFORE deleting self-settlements.
		if err := rewriteSnapshotAndAdjustmentRefsTx(ctx, q, group.ID, stubID, targetID); err != nil {
			return err
		}

		// 9. Collapse self-settlements (stub <-> target), since CHECK (from_user_id <> to_user_id) forbids rewriting them.
		touchedExpenses, err := removeSelfSettlementsTx(ctx, q, group.ID, stubID, targetID, &summary)
		if err != nil {
			return err
		}

		// 10. Rewrite remaining third-party settlements.
		if err := q.ReassignSettlementsFromUserInGroup(ctx, sqlc.ReassignSettlementsFromUserInGroupParams{TargetID: targetID, GroupID: group.ID, StubID: stubID}); err != nil {
			return fmt.Errorf("update settlements.from_user_id: %w", err)
		}
		if err := q.ReassignSettlementsToUserInGroup(ctx, sqlc.ReassignSettlementsToUserInGroupParams{TargetID: targetID, GroupID: group.ID, StubID: stubID}); err != nil {
			return fmt.Errorf("update settlements.to_user_id: %w", err)
		}
		if err := q.ReassignSettlementsCreatedByInGroup(ctx, sqlc.ReassignSettlementsCreatedByInGroupParams{TargetID: targetID, GroupID: group.ID, StubID: stubID}); err != nil {
			return fmt.Errorf("update settlements.created_by: %w", err)
		}

		// 11. Merge user_checkpoints, settlement_user_checkpoints, snapshots, and adjustments owned by stub -> target.
		if err := mergeUserCheckpointsAndAdjustmentsTx(ctx, q, group.ID, stubID, targetID, &summary); err != nil {
			return err
		}

		// 11b. Reconcile merged snapshots so partially settled expenses stay open and jointly settled snapshots sum cleanly.
		if err := reconcileMergedTargetSnapshotsTx(ctx, q, group.ID, targetID, caller.ID, preMerge, touchedExpenses); err != nil {
			return err
		}

		// 12. refunds (received_by_user_id, created_by, splits_json)
		if err := mergeRefundsTx(ctx, q, group.ID, stubID, targetID, &summary); err != nil {
			return err
		}

		// 13. recurring_rules (paid_by_user_id, created_by, split_config_json)
		if err := mergeRecurringRulesTx(ctx, q, group.ID, stubID, targetID, &summary); err != nil {
			return err
		}

		// 14. attachments
		summary.AttachmentsUpdated, err = q.ReassignAttachmentsUploadedByInGroup(ctx, sqlc.ReassignAttachmentsUploadedByInGroupParams{TargetID: targetID, GroupID: group.ID, StubID: stubID})
		if err != nil {
			return fmt.Errorf("update attachments: %w", err)
		}

		// 15. group_invites
		if err := q.ReassignGroupInvitesCreatedByInGroup(ctx, sqlc.ReassignGroupInvitesCreatedByInGroupParams{TargetID: targetID, GroupID: group.ID, StubID: stubID}); err != nil {
			return fmt.Errorf("update group_invites.created_by: %w", err)
		}
		if err := q.ReassignGroupInvitesAcceptedByInGroup(ctx, sqlc.ReassignGroupInvitesAcceptedByInGroupParams{TargetID: targetID, GroupID: group.ID, StubID: stubID}); err != nil {
			return fmt.Errorf("update group_invites.accepted_by: %w", err)
		}

		// 16. import_draft_rows for drafts targeting this group
		if err := mergeImportDraftRowsTx(ctx, q, group.ID, stubID, targetID, &summary); err != nil {
			return err
		}

		// 17. activity_logs (actor_user_id + JSON blobs) + audit entry for merge itself.
		if err := mergeActivityLogsTx(ctx, q, group.ID, stubID, targetID, &summary); err != nil {
			return err
		}
		beforeState := map[string]any{
			"stub_user_id": stubID,
			"stub_name":    stubUser.Name,
		}
		afterState := map[string]any{
			"target_user_id": targetID,
			"target_name":    targetUser.Name,
			"summary":        summary,
		}
		mergeSummary := fmt.Sprintf("%s merged placeholder %s into %s", caller.Name, stubUser.Name, targetUser.Name)
		pushBody = mergeSummary
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "group",
			EntityID:    group.ID,
			Action:      "member_merged",
			ActorUserID: caller.ID,
			Summary:     mergeSummary,
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeState, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(afterState, "{}"), Valid: true},
			CreatedAt:   db.NowRFC3339(),
		}); err != nil {
			return fmt.Errorf("create merge activity log: %w", err)
		}

		// 18. Delete orphan placeholder user row if no references remain anywhere.
		if err := q.DeleteOrphanStubUsers(ctx, []string{stubID}); err != nil {
			return fmt.Errorf("delete orphan stub user: %w", err)
		}
		if _, err := q.GetUserByID(ctx, stubID); err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			summary.StubUserDeleted = true
		}

		// Reload group detail inside tx.
		memberRows, err := q.ListGroupMembers(ctx, group.ID)
		if err != nil {
			return err
		}
		members := make([]GroupMemberDTO, 0, len(memberRows))
		for _, m := range memberRows {
			members = append(members, groupMemberFromRow(m))
		}
		outDetail = GroupDetailDTO{
			GroupSummaryDTO: groupSummaryFromModel(group),
			Members:         members,
		}
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "merge stub member failed", "failed to merge placeholder member")
	}

	s.notifyGroupChanged(in.GroupID)
	if pushBody != "" {
		s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
			Title: groupName,
			Body:  truncateRunes(pushBody, maxPushBodyRunes),
			URL:   groupSettingsURL(in.GroupID),
			Tag:   "group-" + in.GroupID,
		})
	}

	out := &mergeStubOutput{}
	out.Body.Group = outDetail
	out.Body.Summary = summary
	return out, nil
}

func mergeExpenseSplitsTx(ctx context.Context, q *sqlc.Queries, groupID, stubID, targetID string, summary *MergeStubSummaryDTO) error {
	stubSplits, err := q.ListUserExpenseSplitsInGroup(ctx, sqlc.ListUserExpenseSplitsInGroupParams{GroupID: groupID, UserID: stubID})
	if err != nil {
		return fmt.Errorf("list stub expense_splits: %w", err)
	}
	for _, sr := range stubSplits {
		tSplit, err := q.GetExpenseSplitForUser(ctx, sqlc.GetExpenseSplitForUserParams{ExpenseID: sr.ExpenseID, UserID: targetID})
		if errors.Is(err, sql.ErrNoRows) {
			if err := q.ReassignExpenseSplitUser(ctx, sqlc.ReassignExpenseSplitUserParams{UserID: targetID, ID: sr.ID}); err != nil {
				return fmt.Errorf("reassign expense_split: %w", err)
			}
			summary.SplitsUpdated++
			continue
		}
		if err != nil {
			return err
		}
		newOwed := tSplit.OwedMinor + sr.OwedMinor
		newShare := tSplit.ShareValue + sr.ShareValue
		if sr.SplitMode == "exact" {
			newShare = float64(newOwed)
		}
		if err := q.UpdateExpenseSplitAmounts(ctx, sqlc.UpdateExpenseSplitAmountsParams{OwedMinor: newOwed, ShareValue: newShare, ID: tSplit.ID}); err != nil {
			return fmt.Errorf("combine expense_split: %w", err)
		}
		if err := q.DeleteExpenseSplitByID(ctx, sr.ID); err != nil {
			return fmt.Errorf("delete merged stub expense_split: %w", err)
		}
		if sr.SplitMode == "equal" {
			if err := q.SetExpenseSplitModeExact(ctx, sr.ExpenseID); err != nil {
				return fmt.Errorf("convert merged equal expense to exact: %w", err)
			}
			if err := q.SyncExpenseSplitShareValuesToOwed(ctx, sr.ExpenseID); err != nil {
				return fmt.Errorf("sync exact share_value after merge: %w", err)
			}
		}
		summary.SplitsMerged++
	}
	return nil
}

func mergeExpenseItemsTx(ctx context.Context, q *sqlc.Queries, groupID, stubID, targetID string) error {
	items, err := q.ListGroupExpenseItems(ctx, groupID)
	if err != nil {
		return err
	}
	for _, it := range items {
		updated, changed := rewriteUserIDArrayJSON(it.AssignedUserIdsJson, stubID, targetID)
		if !changed {
			continue
		}
		if err := q.UpdateExpenseItemAssignedUserIDs(ctx, sqlc.UpdateExpenseItemAssignedUserIDsParams{AssignedUserIdsJson: updated, ID: it.ID}); err != nil {
			return fmt.Errorf("update expense_item assigned_user_ids_json: %w", err)
		}
	}
	return nil
}

func rewriteSnapshotAndAdjustmentRefsTx(ctx context.Context, q *sqlc.Queries, groupID, stubID, targetID string) error {
	if err := q.ReassignExpenseSnapshotPaidByInGroup(ctx, sqlc.ReassignExpenseSnapshotPaidByInGroupParams{TargetID: targetID, StubID: stubID, GroupID: groupID}); err != nil {
		return fmt.Errorf("update expense_user_snapshots.paid_by_user_id: %w", err)
	}
	if err := q.ReassignRefundSnapshotReceivedByInGroup(ctx, sqlc.ReassignRefundSnapshotReceivedByInGroupParams{TargetID: targetID, StubID: stubID, GroupID: groupID}); err != nil {
		return fmt.Errorf("update refund_user_snapshots.received_by_user_id: %w", err)
	}
	if err := q.ReassignAdjustmentsCreatedByInGroup(ctx, sqlc.ReassignAdjustmentsCreatedByInGroupParams{TargetID: targetID, GroupID: groupID, StubID: stubID}); err != nil {
		return fmt.Errorf("update adjustments.created_by: %w", err)
	}

	expSnaps, err := q.ListGroupExpenseSnapshotSplitsJSON(ctx, groupID)
	if err != nil {
		return err
	}
	for _, r := range expSnaps {
		if updated, changed := rewriteInt64MapJSON(r.SplitsJson, stubID, targetID); changed {
			if err := q.UpdateExpenseSnapshotSplitsJSON(ctx, sqlc.UpdateExpenseSnapshotSplitsJSONParams{SplitsJson: updated, ID: r.ID}); err != nil {
				return err
			}
		}
	}
	refSnaps, err := q.ListGroupRefundSnapshotSplitsJSON(ctx, groupID)
	if err != nil {
		return err
	}
	for _, r := range refSnaps {
		if updated, changed := rewriteInt64MapJSON(r.SplitsJson, stubID, targetID); changed {
			if err := q.UpdateRefundSnapshotSplitsJSON(ctx, sqlc.UpdateRefundSnapshotSplitsJSONParams{SplitsJson: updated, ID: r.ID}); err != nil {
				return err
			}
		}
	}
	baseAdjs, err := q.ListGroupAdjustmentBaselineSplitsJSON(ctx, groupID)
	if err != nil {
		return err
	}
	for _, r := range baseAdjs {
		if updated, changed := rewriteInt64MapJSON(r.BaselineSplitsJson, stubID, targetID); changed {
			if err := q.UpdateAdjustmentBaselineSplitsJSON(ctx, sqlc.UpdateAdjustmentBaselineSplitsJSONParams{BaselineSplitsJson: updated, ID: r.ID}); err != nil {
				return err
			}
		}
	}
	updAdjs, err := q.ListGroupAdjustmentUpdatedSplitsJSON(ctx, groupID)
	if err != nil {
		return err
	}
	for _, r := range updAdjs {
		if updated, changed := rewriteInt64MapJSON(r.UpdatedSplitsJson, stubID, targetID); changed {
			if err := q.UpdateAdjustmentUpdatedSplitsJSON(ctx, sqlc.UpdateAdjustmentUpdatedSplitsJSONParams{UpdatedSplitsJson: updated, ID: r.ID}); err != nil {
				return err
			}
		}
	}
	return nil
}

type preMergeSnapValues struct {
	amountMinor  int64 // owed_minor for expenses, credited_minor for refunds
	userNetMinor int64
}

type preMergeSnapshotState struct {
	stubExpPart   map[string]bool
	targetExpPart map[string]bool
	stubExpSnap   map[string]preMergeSnapValues
	targetExpSnap map[string]preMergeSnapValues
	stubRefPart   map[string]bool
	targetRefPart map[string]bool
	stubRefSnap   map[string]preMergeSnapValues
	targetRefSnap map[string]preMergeSnapValues
}

func capturePreMergeSnapshotStateTx(ctx context.Context, q *sqlc.Queries, groupID, stubID, targetID string) (preMergeSnapshotState, error) {
	st := preMergeSnapshotState{
		stubExpPart:   make(map[string]bool),
		targetExpPart: make(map[string]bool),
		stubExpSnap:   make(map[string]preMergeSnapValues),
		targetExpSnap: make(map[string]preMergeSnapValues),
		stubRefPart:   make(map[string]bool),
		targetRefPart: make(map[string]bool),
		stubRefSnap:   make(map[string]preMergeSnapValues),
		targetRefSnap: make(map[string]preMergeSnapValues),
	}

	stubExpIDs, err := q.ListUserExpenseIDsInGroup(ctx, sqlc.ListUserExpenseIDsInGroupParams{GroupID: groupID, UserID: stubID})
	if err != nil {
		return st, err
	}
	for _, id := range stubExpIDs {
		st.stubExpPart[id] = true
	}
	targetExpIDs, err := q.ListUserExpenseIDsInGroup(ctx, sqlc.ListUserExpenseIDsInGroupParams{GroupID: groupID, UserID: targetID})
	if err != nil {
		return st, err
	}
	for _, id := range targetExpIDs {
		st.targetExpPart[id] = true
	}
	stubRefIDs, err := q.ListUserRefundIDsInGroup(ctx, sqlc.ListUserRefundIDsInGroupParams{GroupID: groupID, UserID: stubID, SplitsLike: "%\"" + stubID + "\"%"})
	if err != nil {
		return st, err
	}
	for _, id := range stubRefIDs {
		st.stubRefPart[id] = true
	}
	targetRefIDs, err := q.ListUserRefundIDsInGroup(ctx, sqlc.ListUserRefundIDsInGroupParams{GroupID: groupID, UserID: targetID, SplitsLike: "%\"" + targetID + "\"%"})
	if err != nil {
		return st, err
	}
	for _, id := range targetRefIDs {
		st.targetRefPart[id] = true
	}

	// Ordered ASC by seq so the last row written wins (highest seq).
	stubExpSnaps, err := q.ListExpenseSnapshotsByUserAscSeq(ctx, sqlc.ListExpenseSnapshotsByUserAscSeqParams{GroupID: groupID, UserID: stubID})
	if err != nil {
		return st, err
	}
	for _, r := range stubExpSnaps {
		st.stubExpSnap[r.ExpenseID] = preMergeSnapValues{amountMinor: r.OwedMinor, userNetMinor: r.UserNetMinor}
	}
	targetExpSnaps, err := q.ListExpenseSnapshotsByUserAscSeq(ctx, sqlc.ListExpenseSnapshotsByUserAscSeqParams{GroupID: groupID, UserID: targetID})
	if err != nil {
		return st, err
	}
	for _, r := range targetExpSnaps {
		st.targetExpSnap[r.ExpenseID] = preMergeSnapValues{amountMinor: r.OwedMinor, userNetMinor: r.UserNetMinor}
	}
	stubRefSnaps, err := q.ListRefundSnapshotsByUserAscSeq(ctx, sqlc.ListRefundSnapshotsByUserAscSeqParams{GroupID: groupID, UserID: stubID})
	if err != nil {
		return st, err
	}
	for _, r := range stubRefSnaps {
		st.stubRefSnap[r.RefundID] = preMergeSnapValues{amountMinor: r.CreditedMinor, userNetMinor: r.UserNetMinor}
	}
	targetRefSnaps, err := q.ListRefundSnapshotsByUserAscSeq(ctx, sqlc.ListRefundSnapshotsByUserAscSeqParams{GroupID: groupID, UserID: targetID})
	if err != nil {
		return st, err
	}
	for _, r := range targetRefSnaps {
		st.targetRefSnap[r.RefundID] = preMergeSnapValues{amountMinor: r.CreditedMinor, userNetMinor: r.UserNetMinor}
	}

	return st, nil
}

func reconcileMergedTargetSnapshotsTx(ctx context.Context, q *sqlc.Queries, groupID, targetID, actorID string, pre preMergeSnapshotState, touchedExpenses map[string]bool) error {
	// 1. Reconcile expense_user_snapshots for every expense where stub or target had a snapshot.
	expIDs := make(map[string]bool, len(pre.stubExpSnap)+len(pre.targetExpSnap))
	for eid := range pre.stubExpSnap {
		expIDs[eid] = true
	}
	for eid := range pre.targetExpSnap {
		expIDs[eid] = true
	}
	for eid := range expIDs {
		sSnap, hasSS := pre.stubExpSnap[eid]
		tSnap, hasTS := pre.targetExpSnap[eid]
		partial := (pre.stubExpPart[eid] && !hasSS) || (pre.targetExpPart[eid] && !hasTS)
		if partial {
			// One side was settled and the other was still open -> reopen for merged target.
			if err := q.DeleteExpenseSnapshotsForUserInGroup(ctx, sqlc.DeleteExpenseSnapshotsForUserInGroupParams{ExpenseID: eid, UserID: targetID, GroupID: groupID}); err != nil {
				return err
			}
			if err := q.DeleteAdjustmentsForExpenseUserInGroup(ctx, sqlc.DeleteAdjustmentsForExpenseUserInGroupParams{GroupID: groupID, ExpenseID: eid, AffectedUserID: targetID}); err != nil {
				return err
			}
			continue
		}
		latestSnapID, err := q.GetLatestExpenseSnapshotIDForUser(ctx, sqlc.GetLatestExpenseSnapshotIDForUserParams{GroupID: groupID, ExpenseID: eid, UserID: targetID})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if err := q.UpdateExpenseSnapshotAmounts(ctx, sqlc.UpdateExpenseSnapshotAmountsParams{
			OwedMinor:    sSnap.amountMinor + tSnap.amountMinor,
			UserNetMinor: sSnap.userNetMinor + tSnap.userNetMinor,
			ID:           latestSnapID,
		}); err != nil {
			return err
		}
	}

	// 2. Reconcile refund_user_snapshots for every refund where stub or target had a snapshot.
	refIDs := make(map[string]bool, len(pre.stubRefSnap)+len(pre.targetRefSnap))
	for rid := range pre.stubRefSnap {
		refIDs[rid] = true
	}
	for rid := range pre.targetRefSnap {
		refIDs[rid] = true
	}
	for rid := range refIDs {
		sSnap, hasSS := pre.stubRefSnap[rid]
		tSnap, hasTS := pre.targetRefSnap[rid]
		partial := (pre.stubRefPart[rid] && !hasSS) || (pre.targetRefPart[rid] && !hasTS)
		if partial {
			if err := q.DeleteRefundSnapshotsForUserInGroup(ctx, sqlc.DeleteRefundSnapshotsForUserInGroupParams{RefundID: rid, UserID: targetID, GroupID: groupID}); err != nil {
				return err
			}
			continue
		}
		latestSnapID, err := q.GetLatestRefundSnapshotIDForUser(ctx, sqlc.GetLatestRefundSnapshotIDForUserParams{GroupID: groupID, RefundID: rid, UserID: targetID})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if err := q.UpdateRefundSnapshotAmounts(ctx, sqlc.UpdateRefundSnapshotAmountsParams{
			CreditedMinor: sSnap.amountMinor + tSnap.amountMinor,
			UserNetMinor:  sSnap.userNetMinor + tSnap.userNetMinor,
			ID:            latestSnapID,
		}); err != nil {
			return err
		}
	}

	// 3. Recompute open adjustments for any expense whose adjustment was removed with a self-settlement checkpoint
	// if an earlier baseline snapshot still exists for targetID.
	now := db.NowRFC3339()
	for eid := range touchedExpenses {
		base, err := q.GetLatestExpenseSnapshotBaselineForUser(ctx, sqlc.GetLatestExpenseSnapshotBaselineForUserParams{GroupID: groupID, ExpenseID: eid, UserID: targetID})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		exp, err := q.GetExpenseByID(ctx, eid)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return err
		}
		var targetOwed int64
		if sp, err := q.GetExpenseSplitForUser(ctx, sqlc.GetExpenseSplitForUserParams{ExpenseID: eid, UserID: targetID}); err == nil {
			targetOwed = sp.OwedMinor
		}
		curNet := -targetOwed
		if exp.PaidByUserID == targetID {
			curNet += exp.AmountMinor
		}
		delta := curNet - base.UserNetMinor
		if delta == 0 {
			continue
		}
		existingOpen, err := q.GetOpenAdjustmentForExpenseUser(ctx, sqlc.GetOpenAdjustmentForExpenseUserParams{ExpenseID: eid, AffectedUserID: targetID})
		if err == nil {
			if err := q.UpdateMergedOpenAdjustment(ctx, sqlc.UpdateMergedOpenAdjustmentParams{
				BaselineCheckpointID: base.UserCheckpointID,
				BaselineUserNetMinor: base.UserNetMinor,
				UpdatedTotalMinor:    exp.AmountMinor,
				UpdatedUserNetMinor:  curNet,
				DeltaMinor:           delta,
				UpdatedAt:            now,
				ID:                   existingOpen.ID,
			}); err != nil {
				return err
			}
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := q.CreateAdjustment(ctx, sqlc.CreateAdjustmentParams{
			ID:                   db.NewID(),
			GroupID:              groupID,
			ExpenseID:            eid,
			AffectedUserID:       targetID,
			Kind:                 "edit",
			BaselineCheckpointID: base.UserCheckpointID,
			BaselineTotalMinor:   base.TotalMinor,
			BaselineUserNetMinor: base.UserNetMinor,
			BaselineSplitsJson:   base.SplitsJson,
			UpdatedTotalMinor:    exp.AmountMinor,
			UpdatedUserNetMinor:  curNet,
			UpdatedSplitsJson:    base.SplitsJson,
			DeltaMinor:           delta,
			Summary:              "Recomputed after placeholder member merge",
			CreatedBy:            actorID,
			CreatedAt:            now,
			UpdatedAt:            now,
		}); err != nil {
			return err
		}
	}
	return nil
}

func removeSelfSettlementsTx(ctx context.Context, q *sqlc.Queries, groupID, stubID, targetID string, summary *MergeStubSummaryDTO) (map[string]bool, error) {
	touchedExpenses := make(map[string]bool)
	stIDs, err := q.ListSettlementIDsBetweenUsers(ctx, sqlc.ListSettlementIDsBetweenUsersParams{GroupID: groupID, UserA: stubID, UserB: targetID})
	if err != nil {
		return nil, err
	}
	for _, stID := range stIDs {
		if err := q.ClearDraftRowCommittedSettlementID(ctx, sql.NullString{String: stID, Valid: true}); err != nil {
			return nil, fmt.Errorf("clear draft committed_settlement_id: %w", err)
		}
		cpIDs, err := q.ListUserCheckpointIDsBySettlement(ctx, stID)
		if err != nil {
			return nil, err
		}
		for _, cid := range cpIDs {
			adjExpIDs, err := q.ListAdjustmentExpenseIDsByCheckpoint(ctx, cid)
			if err != nil {
				return nil, err
			}
			for _, eid := range adjExpIDs {
				touchedExpenses[eid] = true
			}
			if err := q.DeleteExpenseSnapshotsByCheckpoint(ctx, cid); err != nil {
				return nil, err
			}
			if err := q.DeleteRefundSnapshotsByCheckpoint(ctx, cid); err != nil {
				return nil, err
			}
			if err := q.DeleteAdjustmentsByCheckpoint(ctx, cid); err != nil {
				return nil, err
			}
			if err := q.DeleteSettlementUserCheckpointsByCheckpoint(ctx, cid); err != nil {
				return nil, err
			}
			if err := q.DeleteUserCheckpoint(ctx, cid); err != nil {
				return nil, err
			}
		}
		if err := q.DeleteSettlementUserCheckpointsBySettlement(ctx, stID); err != nil {
			return nil, err
		}
		if err := q.DeleteSettlementInGroup(ctx, sqlc.DeleteSettlementInGroupParams{ID: stID, GroupID: groupID}); err != nil {
			return nil, fmt.Errorf("delete self-settlement %s: %w", stID, err)
		}
		summary.SettlementsRemoved++
	}
	return touchedExpenses, nil
}

func mergeUserCheckpointsAndAdjustmentsTx(ctx context.Context, q *sqlc.Queries, groupID, stubID, targetID string, summary *MergeStubSummaryDTO) error {
	stubCPs, err := q.ListUserCheckpoints(ctx, sqlc.ListUserCheckpointsParams{GroupID: groupID, UserID: stubID})
	if err != nil {
		return err
	}

	// Pre-shift stub checkpoint seqs so moving them to targetID won't collide with UNIQUE(group_id, user_id, seq).
	if len(stubCPs) > 0 {
		if err := q.OffsetUserCheckpointSeqs(ctx, sqlc.OffsetUserCheckpointSeqsParams{GroupID: groupID, UserID: stubID}); err != nil {
			return err
		}
	}

	for _, scp := range stubCPs {
		targetCPID, err := q.GetUserCheckpointIDBySettlementUser(ctx, sqlc.GetUserCheckpointIDBySettlementUserParams{SettlementID: scp.SettlementID, UserID: targetID})
		if errors.Is(err, sql.ErrNoRows) {
			if err := q.ReassignUserCheckpointUser(ctx, sqlc.ReassignUserCheckpointUserParams{UserID: targetID, ID: scp.ID}); err != nil {
				return fmt.Errorf("reassign user_checkpoint: %w", err)
			}
			if err := q.ReassignSettlementUserCheckpointUser(ctx, sqlc.ReassignSettlementUserCheckpointUserParams{UserID: targetID, UserCheckpointID: scp.ID}); err != nil {
				return fmt.Errorf("reassign settlement_user_checkpoint: %w", err)
			}
			if err := q.ReassignExpenseSnapshotsUserForCheckpoint(ctx, sqlc.ReassignExpenseSnapshotsUserForCheckpointParams{TargetID: targetID, CheckpointID: scp.ID, StubID: stubID}); err != nil {
				return err
			}
			if err := q.ReassignRefundSnapshotsUserForCheckpoint(ctx, sqlc.ReassignRefundSnapshotsUserForCheckpointParams{TargetID: targetID, CheckpointID: scp.ID, StubID: stubID}); err != nil {
				return err
			}
			summary.CheckpointsUpdated++
			continue
		}
		if err != nil {
			return err
		}

		// Both stub and target have a checkpoint on the same settlement: fold stub's snapshots into targetCPID.
		if err := foldExpenseSnapshotsIntoCheckpointTx(ctx, q, scp.ID, targetCPID, targetID); err != nil {
			return err
		}
		if err := foldRefundSnapshotsIntoCheckpointTx(ctx, q, scp.ID, targetCPID, targetID); err != nil {
			return err
		}
		if err := q.ReassignAdjustmentBaselineCheckpoint(ctx, sqlc.ReassignAdjustmentBaselineCheckpointParams{TargetCheckpointID: targetCPID, SrcCheckpointID: scp.ID}); err != nil {
			return err
		}
		if err := q.ReassignAdjustmentSettledCheckpoint(ctx, sqlc.ReassignAdjustmentSettledCheckpointParams{TargetCheckpointID: targetCPID, SrcCheckpointID: scp.ID}); err != nil {
			return err
		}
		if err := q.DeleteSettlementUserCheckpointsByCheckpoint(ctx, scp.ID); err != nil {
			return err
		}
		if err := q.DeleteUserCheckpoint(ctx, scp.ID); err != nil {
			return err
		}
		summary.CheckpointsUpdated++
	}

	// Renumber all target checkpoints in this group chronologically so seq is contiguous 1..N.
	allTargetCPIDs, err := q.ListUserCheckpointIDsChronological(ctx, sqlc.ListUserCheckpointIDsChronologicalParams{GroupID: groupID, UserID: targetID})
	if err != nil {
		return err
	}
	if len(allTargetCPIDs) > 0 {
		for i, id := range allTargetCPIDs {
			if err := q.SetUserCheckpointSeq(ctx, sqlc.SetUserCheckpointSeqParams{Seq: int64(10000000 + i + 1), ID: id}); err != nil {
				return err
			}
		}
		for i, id := range allTargetCPIDs {
			if err := q.SetUserCheckpointSeq(ctx, sqlc.SetUserCheckpointSeqParams{Seq: int64(i + 1), ID: id}); err != nil {
				return err
			}
		}
	}

	// Merge adjustments.affected_user_id (handling unique index on open adjustments per (expense_id, affected_user_id)).
	return mergeAdjustmentsAffectedUserTx(ctx, q, groupID, stubID, targetID, summary)
}

func foldExpenseSnapshotsIntoCheckpointTx(ctx context.Context, q *sqlc.Queries, srcCPID, dstCPID, targetID string) error {
	list, err := q.ListSnapshotsForCheckpoint(ctx, srcCPID)
	if err != nil {
		return err
	}
	for _, s := range list {
		dst, err := q.GetExpenseSnapshotForCheckpointUser(ctx, sqlc.GetExpenseSnapshotForCheckpointUserParams{ExpenseID: s.ExpenseID, UserCheckpointID: dstCPID, UserID: targetID})
		if errors.Is(err, sql.ErrNoRows) {
			if err := q.MoveExpenseSnapshotToCheckpointUser(ctx, sqlc.MoveExpenseSnapshotToCheckpointUserParams{UserCheckpointID: dstCPID, UserID: targetID, ID: s.ID}); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if err := q.UpdateExpenseSnapshotAmounts(ctx, sqlc.UpdateExpenseSnapshotAmountsParams{OwedMinor: dst.OwedMinor + s.OwedMinor, UserNetMinor: dst.UserNetMinor + s.UserNetMinor, ID: dst.ID}); err != nil {
			return err
		}
		if err := q.DeleteExpenseSnapshotByID(ctx, s.ID); err != nil {
			return err
		}
	}
	return nil
}

func foldRefundSnapshotsIntoCheckpointTx(ctx context.Context, q *sqlc.Queries, srcCPID, dstCPID, targetID string) error {
	list, err := q.ListRefundSnapshotsForCheckpoint(ctx, srcCPID)
	if err != nil {
		return err
	}
	for _, s := range list {
		dst, err := q.GetRefundSnapshotForCheckpointUser(ctx, sqlc.GetRefundSnapshotForCheckpointUserParams{RefundID: s.RefundID, UserCheckpointID: dstCPID, UserID: targetID})
		if errors.Is(err, sql.ErrNoRows) {
			if err := q.MoveRefundSnapshotToCheckpointUser(ctx, sqlc.MoveRefundSnapshotToCheckpointUserParams{UserCheckpointID: dstCPID, UserID: targetID, ID: s.ID}); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if err := q.UpdateRefundSnapshotAmounts(ctx, sqlc.UpdateRefundSnapshotAmountsParams{CreditedMinor: dst.CreditedMinor + s.CreditedMinor, UserNetMinor: dst.UserNetMinor + s.UserNetMinor, ID: dst.ID}); err != nil {
			return err
		}
		if err := q.DeleteRefundSnapshotByID(ctx, s.ID); err != nil {
			return err
		}
	}
	return nil
}

func mergeAdjustmentsAffectedUserTx(ctx context.Context, q *sqlc.Queries, groupID, stubID, targetID string, summary *MergeStubSummaryDTO) error {
	list, err := q.ListUserAdjustmentsInGroup(ctx, sqlc.ListUserAdjustmentsInGroupParams{GroupID: groupID, AffectedUserID: stubID})
	if err != nil {
		return err
	}
	for _, a := range list {
		if a.SettledCheckpointID.Valid {
			if err := q.ReassignAdjustmentAffectedUser(ctx, sqlc.ReassignAdjustmentAffectedUserParams{AffectedUserID: targetID, ID: a.ID}); err != nil {
				return err
			}
			summary.AdjustmentsUpdated++
			continue
		}
		tAdj, err := q.GetOpenAdjustmentForExpenseUser(ctx, sqlc.GetOpenAdjustmentForExpenseUserParams{ExpenseID: a.ExpenseID, AffectedUserID: targetID})
		if errors.Is(err, sql.ErrNoRows) {
			if err := q.ReassignAdjustmentAffectedUser(ctx, sqlc.ReassignAdjustmentAffectedUserParams{AffectedUserID: targetID, ID: a.ID}); err != nil {
				return err
			}
			summary.AdjustmentsUpdated++
			continue
		}
		if err != nil {
			return err
		}
		combinedDelta := tAdj.DeltaMinor + a.DeltaMinor
		if combinedDelta == 0 {
			if err := q.DeleteAdjustmentByID(ctx, tAdj.ID); err != nil {
				return err
			}
		} else {
			if err := q.UpdateAdjustmentAmounts(ctx, sqlc.UpdateAdjustmentAmountsParams{
				BaselineUserNetMinor: tAdj.BaselineUserNetMinor + a.BaselineUserNetMinor,
				UpdatedUserNetMinor:  tAdj.UpdatedUserNetMinor + a.UpdatedUserNetMinor,
				DeltaMinor:           combinedDelta,
				ID:                   tAdj.ID,
			}); err != nil {
				return err
			}
		}
		if err := q.DeleteAdjustmentByID(ctx, a.ID); err != nil {
			return err
		}
		summary.AdjustmentsUpdated++
	}
	return nil
}

func mergeRefundsTx(ctx context.Context, q *sqlc.Queries, groupID, stubID, targetID string, _ *MergeStubSummaryDTO) error {
	if err := q.ReassignRefundsReceivedByInGroup(ctx, sqlc.ReassignRefundsReceivedByInGroupParams{TargetID: targetID, GroupID: groupID, StubID: stubID}); err != nil {
		return err
	}
	if err := q.ReassignRefundsCreatedByInGroup(ctx, sqlc.ReassignRefundsCreatedByInGroupParams{TargetID: targetID, GroupID: groupID, StubID: stubID}); err != nil {
		return err
	}
	list, err := q.ListGroupRefunds(ctx, groupID)
	if err != nil {
		return err
	}
	for _, r := range list {
		if updated, changed := rewriteInt64MapJSON(r.SplitsJson, stubID, targetID); changed {
			if err := q.UpdateRefundSplitsJSON(ctx, sqlc.UpdateRefundSplitsJSONParams{SplitsJson: updated, ID: r.ID}); err != nil {
				return err
			}
		}
	}
	return nil
}

func mergeRecurringRulesTx(ctx context.Context, q *sqlc.Queries, groupID, stubID, targetID string, _ *MergeStubSummaryDTO) error {
	if err := q.ReassignRecurringRulesPaidByInGroup(ctx, sqlc.ReassignRecurringRulesPaidByInGroupParams{TargetID: targetID, GroupID: groupID, StubID: stubID}); err != nil {
		return err
	}
	if err := q.ReassignRecurringRulesCreatedByInGroup(ctx, sqlc.ReassignRecurringRulesCreatedByInGroupParams{TargetID: targetID, GroupID: groupID, StubID: stubID}); err != nil {
		return err
	}
	list, err := q.ListGroupRecurringRules(ctx, groupID)
	if err != nil {
		return err
	}
	for _, r := range list {
		if updated, changed := rewriteSplitConfigJSON(r.SplitConfigJson, stubID, targetID); changed {
			if err := q.UpdateRecurringRuleSplitConfigJSON(ctx, sqlc.UpdateRecurringRuleSplitConfigJSONParams{SplitConfigJson: updated, ID: r.ID}); err != nil {
				return err
			}
		}
	}
	return nil
}

func mergeImportDraftRowsTx(ctx context.Context, q *sqlc.Queries, groupID, stubID, targetID string, _ *MergeStubSummaryDTO) error {
	if err := q.ReassignImportDraftRowsPaidByInGroup(ctx, sqlc.ReassignImportDraftRowsPaidByInGroupParams{TargetID: targetID, StubID: stubID, GroupID: groupID}); err != nil {
		return err
	}
	if err := q.ReassignImportDraftRowsSettlementToInGroup(ctx, sqlc.ReassignImportDraftRowsSettlementToInGroupParams{TargetID: targetID, StubID: stubID, GroupID: groupID}); err != nil {
		return err
	}
	// Deselect any uncommitted settlement draft rows that became self-transfers after merge.
	if err := q.DeselectSelfSettlementImportDraftRowsInGroup(ctx, groupID); err != nil {
		return err
	}
	list, err := q.ListGroupImportDraftRowSplitConfigs(ctx, groupID)
	if err != nil {
		return err
	}
	for _, r := range list {
		if updated, changed := rewriteSplitConfigJSON(r.SplitConfigJson, stubID, targetID); changed {
			if err := q.UpdateImportDraftRowSplitConfigJSON(ctx, sqlc.UpdateImportDraftRowSplitConfigJSONParams{SplitConfigJson: updated, ID: r.ID}); err != nil {
				return err
			}
		}
	}
	return nil
}

func mergeActivityLogsTx(ctx context.Context, q *sqlc.Queries, groupID, stubID, targetID string, summary *MergeStubSummaryDTO) error {
	var err error
	summary.ActivityLogsUpdated, err = q.ReassignActivityLogsActorInGroup(ctx, sqlc.ReassignActivityLogsActorInGroupParams{TargetID: targetID, GroupID: groupID, StubID: stubID})
	if err != nil {
		return err
	}
	list, err := q.ListGroupActivityLogs(ctx, groupID)
	if err != nil {
		return err
	}
	for _, r := range list {
		newBefore, chB := rewriteGenericUserRefsJSON(r.BeforeJson.String, stubID, targetID)
		newAfter, chA := rewriteGenericUserRefsJSON(r.AfterJson.String, stubID, targetID)
		if !chB && !chA {
			continue
		}
		if err := q.UpdateActivityLogBeforeAfterJSON(ctx, sqlc.UpdateActivityLogBeforeAfterJSONParams{
			BeforeJson: sql.NullString{String: newBefore, Valid: r.BeforeJson.Valid},
			AfterJson:  sql.NullString{String: newAfter, Valid: r.AfterJson.Valid},
			ID:         r.ID,
		}); err != nil {
			return err
		}
		summary.ActivityLogsUpdated++
	}
	return nil
}

func rewriteInt64MapJSON(raw, stubID, targetID string) (string, bool) {
	if !strings.Contains(raw, stubID) {
		return raw, false
	}
	var m map[string]int64
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return raw, false
	}
	val, ok := m[stubID]
	if !ok {
		return raw, false
	}
	m[targetID] += val
	delete(m, stubID)
	b, err := json.Marshal(m)
	if err != nil {
		return raw, false
	}
	return string(b), true
}

func rewriteUserIDArrayJSON(raw, stubID, targetID string) (string, bool) {
	if !strings.Contains(raw, stubID) {
		return raw, false
	}
	var arr []string
	if err := json.Unmarshal([]byte(raw), &arr); err != nil {
		return raw, false
	}
	changed := false
	seen := make(map[string]bool, len(arr))
	out := make([]string, 0, len(arr))
	for _, id := range arr {
		if id == stubID {
			id = targetID
			changed = true
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if !changed {
		return raw, false
	}
	b, err := json.Marshal(out)
	if err != nil {
		return raw, false
	}
	return string(b), true
}

func rewriteSplitConfigJSON(raw, stubID, targetID string) (string, bool) {
	if !strings.Contains(raw, stubID) {
		return raw, false
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return raw, false
	}
	if !rewriteSplitConfigMap(m, stubID, targetID) {
		return raw, false
	}
	b, err := json.Marshal(m)
	if err != nil {
		return raw, false
	}
	return string(b), true
}

func rewriteSplitConfigMap(m map[string]any, stubID, targetID string) bool {
	changed := false
	if rawParts, ok := m["participants"].([]any); ok {
		seen := make(map[string]bool, len(rawParts))
		out := make([]any, 0, len(rawParts))
		for _, p := range rawParts {
			s, ok := p.(string)
			if !ok {
				out = append(out, p)
				continue
			}
			if s == stubID {
				s = targetID
				changed = true
			}
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
		m["participants"] = out
	}
	for _, key := range []string{"exact_minor", "percents", "shares"} {
		if sub, ok := m[key].(map[string]any); ok {
			if val, exists := sub[stubID]; exists {
				if fStub, ok1 := val.(float64); ok1 {
					if fTarget, ok2 := sub[targetID].(float64); ok2 {
						sub[targetID] = fTarget + fStub
					} else {
						sub[targetID] = fStub
					}
					delete(sub, stubID)
					changed = true
				}
			}
		}
	}
	return changed
}

func rewriteGenericUserRefsJSON(raw, stubID, targetID string) (string, bool) {
	if raw == "" || !strings.Contains(raw, stubID) {
		return raw, false
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return raw, false
	}
	changed := rewriteGenericNode(v, stubID, targetID)
	if !changed {
		return raw, false
	}
	b, err := json.Marshal(v)
	if err != nil {
		return raw, false
	}
	return string(b), true
}

func rewriteGenericNode(node any, stubID, targetID string) bool {
	changed := false
	switch t := node.(type) {
	case map[string]any:
		for _, field := range []string{"paid_by_user_id", "received_by_user_id", "from_user_id", "to_user_id", "affected_user_id", "user_id"} {
			if s, ok := t[field].(string); ok && s == stubID {
				t[field] = targetID
				changed = true
			}
		}
		for _, mapField := range []string{"splits", "credited_by_user"} {
			if sub, ok := t[mapField].(map[string]any); ok {
				if val, exists := sub[stubID]; exists {
					if fStub, ok1 := val.(float64); ok1 {
						if fTarget, ok2 := sub[targetID].(float64); ok2 {
							sub[targetID] = fTarget + fStub
						} else {
							sub[targetID] = fStub
						}
						delete(sub, stubID)
						changed = true
					}
				}
			}
		}
		for _, cfgField := range []string{"default_split_config", "split_config"} {
			if sub, ok := t[cfgField].(map[string]any); ok {
				if rewriteSplitConfigMap(sub, stubID, targetID) {
					changed = true
				}
			}
		}
		for _, arrField := range []string{"assigned_user_ids"} {
			if rawIDs, ok := t[arrField].([]any); ok {
				seen := make(map[string]bool, len(rawIDs))
				out := make([]any, 0, len(rawIDs))
				fieldChanged := false
				nonStrings := false
				for _, elem := range rawIDs {
					s, ok := elem.(string)
					if !ok {
						nonStrings = true
						out = append(out, elem)
						continue
					}
					if s == stubID {
						s = targetID
						fieldChanged = true
					}
					if !seen[s] {
						seen[s] = true
						out = append(out, s)
					}
				}
				if fieldChanged {
					if !nonStrings {
						strs := make([]string, len(out))
						for i, elem := range out {
							strs[i] = elem.(string)
						}
						slices.Sort(strs)
						for i, s := range strs {
							out[i] = s
						}
					}
					t[arrField] = out
					changed = true
				}
			}
		}
		for k, v := range t {
			if k == "splits" || k == "credited_by_user" || k == "default_split_config" || k == "split_config" || k == "assigned_user_ids" {
				continue
			}
			if rewriteGenericNode(v, stubID, targetID) {
				changed = true
			}
		}
	case []any:
		for _, elem := range t {
			if rewriteGenericNode(elem, stubID, targetID) {
				changed = true
			}
		}
	}
	return changed
}
