package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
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
		count := func(query string, args ...any) (int64, error) {
			var n int64
			if err := conn.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
				return 0, err
			}
			return n, nil
		}
		if summary.ExpensesUpdated, err = count(`SELECT COUNT(*) FROM expenses WHERE group_id = ? AND (paid_by_user_id = ? OR created_by = ?)`, group.ID, stubID, stubID); err != nil {
			return err
		}
		if summary.SplitsUpdated, err = count(`SELECT COUNT(*) FROM expense_splits es JOIN expenses e ON e.id = es.expense_id WHERE e.group_id = ? AND es.user_id = ?`, group.ID, stubID); err != nil {
			return err
		}
		if summary.CommentsUpdated, err = count(`SELECT COUNT(*) FROM expense_comments ec JOIN expenses e ON e.id = ec.expense_id WHERE e.group_id = ? AND ec.user_id = ?`, group.ID, stubID); err != nil {
			return err
		}
		if summary.ReactionsUpdated, err = count(`SELECT COUNT(*) FROM reactions WHERE group_id = ? AND user_id = ?`, group.ID, stubID); err != nil {
			return err
		}
		if summary.SettlementsUpdated, err = count(`SELECT COUNT(*) FROM settlements WHERE group_id = ? AND (from_user_id = ? OR to_user_id = ? OR created_by = ?)`, group.ID, stubID, stubID, stubID); err != nil {
			return err
		}
		if summary.RefundsUpdated, err = count(`SELECT COUNT(*) FROM refunds WHERE group_id = ? AND (received_by_user_id = ? OR created_by = ?)`, group.ID, stubID, stubID); err != nil {
			return err
		}
		if summary.RecurringUpdated, err = count(`SELECT COUNT(*) FROM recurring_rules WHERE group_id = ? AND (paid_by_user_id = ? OR created_by = ?)`, group.ID, stubID, stubID); err != nil {
			return err
		}
		if summary.DraftRowsUpdated, err = count(`SELECT COUNT(*) FROM import_draft_rows r JOIN import_drafts d ON d.id = r.draft_id WHERE d.target_group_id = ? AND (r.paid_by_user_id = ? OR r.settlement_to_user_id = ?)`, group.ID, stubID, stubID); err != nil {
			return err
		}
		if summary.AttachmentsUpdated, err = count(`SELECT COUNT(*) FROM attachments WHERE group_id = ? AND uploaded_by = ?`, group.ID, stubID); err != nil {
			return err
		}
		if summary.CheckpointsUpdated, err = count(`SELECT COUNT(*) FROM user_checkpoints WHERE group_id = ? AND user_id = ?`, group.ID, stubID); err != nil {
			return err
		}
		if summary.AdjustmentsUpdated, err = count(`SELECT COUNT(*) FROM adjustments WHERE group_id = ? AND (affected_user_id = ? OR created_by = ?)`, group.ID, stubID, stubID); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("preview merge stub member failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to preview placeholder member merge")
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

		count := func(query string, args ...any) (int64, error) {
			var n int64
			if err := conn.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
				return 0, err
			}
			return n, nil
		}
		// Count distinct rows matching preview before rewriting multiple columns.
		if summary.ExpensesUpdated, err = count(`SELECT COUNT(*) FROM expenses WHERE group_id = ? AND (paid_by_user_id = ? OR created_by = ?)`, group.ID, stubID, stubID); err != nil {
			return err
		}
		if summary.SettlementsUpdated, err = count(`SELECT COUNT(*) FROM settlements WHERE group_id = ? AND (from_user_id = ? OR to_user_id = ? OR created_by = ?)`, group.ID, stubID, stubID, stubID); err != nil {
			return err
		}
		if summary.RefundsUpdated, err = count(`SELECT COUNT(*) FROM refunds WHERE group_id = ? AND (received_by_user_id = ? OR created_by = ?)`, group.ID, stubID, stubID); err != nil {
			return err
		}
		if summary.RecurringUpdated, err = count(`SELECT COUNT(*) FROM recurring_rules WHERE group_id = ? AND (paid_by_user_id = ? OR created_by = ?)`, group.ID, stubID, stubID); err != nil {
			return err
		}
		if summary.DraftRowsUpdated, err = count(`SELECT COUNT(*) FROM import_draft_rows r JOIN import_drafts d ON d.id = r.draft_id WHERE d.target_group_id = ? AND (r.paid_by_user_id = ? OR r.settlement_to_user_id = ?)`, group.ID, stubID, stubID); err != nil {
			return err
		}

		// Snapshot pre-merge participation and latest checkpoint snapshots BEFORE mutating any table.
		preMerge, err := capturePreMergeSnapshotStateTx(ctx, conn, group.ID, stubID, targetID)
		if err != nil {
			return err
		}

		// 1. group_members: preserve target's role/joined_at; remove stub membership.
		if _, err := conn.ExecContext(ctx, `DELETE FROM group_members WHERE group_id = ? AND user_id = ?`, group.ID, stubID); err != nil {
			return fmt.Errorf("delete stub group_members: %w", err)
		}

		// 2. groups.default_split_config_json
		if updatedJSON, changed := rewriteSplitConfigJSON(group.DefaultSplitConfigJson, stubID, targetID); changed {
			if _, err := conn.ExecContext(ctx, `UPDATE groups SET default_split_config_json = ? WHERE id = ?`, updatedJSON, group.ID); err != nil {
				return fmt.Errorf("update group default_split_config_json: %w", err)
			}
			group.DefaultSplitConfigJson = updatedJSON
		}

		// 3. expenses (paid_by_user_id, created_by)
		if _, err := conn.ExecContext(ctx, `UPDATE expenses SET paid_by_user_id = ? WHERE group_id = ? AND paid_by_user_id = ?`, targetID, group.ID, stubID); err != nil {
			return fmt.Errorf("update expenses paid_by_user_id: %w", err)
		}
		if _, err := conn.ExecContext(ctx, `UPDATE expenses SET created_by = ? WHERE group_id = ? AND created_by = ?`, targetID, group.ID, stubID); err != nil {
			return fmt.Errorf("update expenses created_by: %w", err)
		}

		// 4. expense_splits (handle UNIQUE(expense_id, user_id) collisions by summing owed_minor and share_value).
		if err := mergeExpenseSplitsTx(ctx, conn, group.ID, stubID, targetID, &summary); err != nil {
			return err
		}

		// 5. expense_items.assigned_user_ids_json
		if err := mergeExpenseItemsTx(ctx, conn, group.ID, stubID, targetID); err != nil {
			return err
		}

		// 6. expense_comments
		res, err := conn.ExecContext(ctx, `
			UPDATE expense_comments SET user_id = ?
			WHERE user_id = ? AND expense_id IN (SELECT id FROM expenses WHERE group_id = ?)`,
			targetID, stubID, group.ID,
		)
		if err != nil {
			return fmt.Errorf("update expense_comments: %w", err)
		}
		summary.CommentsUpdated, _ = res.RowsAffected()

		// 7. reactions (deduplicate UNIQUE(entity_type, entity_id, user_id, emoji)).
		if _, err := conn.ExecContext(ctx, `
			DELETE FROM reactions
			WHERE group_id = ? AND user_id = ?
			  AND EXISTS (
				SELECT 1 FROM reactions r2
				WHERE r2.group_id = reactions.group_id
				  AND r2.entity_type = reactions.entity_type
				  AND r2.entity_id = reactions.entity_id
				  AND r2.emoji = reactions.emoji
				  AND r2.user_id = ?
			  )`, group.ID, stubID, targetID); err != nil {
			return fmt.Errorf("deduplicate reactions: %w", err)
		}
		res, err = conn.ExecContext(ctx, `UPDATE reactions SET user_id = ? WHERE group_id = ? AND user_id = ?`, targetID, group.ID, stubID)
		if err != nil {
			return fmt.Errorf("update reactions: %w", err)
		}
		summary.ReactionsUpdated, _ = res.RowsAffected()

		// 8. Checkpoints, snapshots, and adjustments JSON/payer rewrites BEFORE deleting self-settlements.
		if err := rewriteSnapshotAndAdjustmentRefsTx(ctx, conn, group.ID, stubID, targetID); err != nil {
			return err
		}

		// 9. Collapse self-settlements (stub <-> target), since CHECK (from_user_id <> to_user_id) forbids rewriting them.
		touchedExpenses, err := removeSelfSettlementsTx(ctx, conn, group.ID, stubID, targetID, &summary)
		if err != nil {
			return err
		}

		// 10. Rewrite remaining third-party settlements.
		for _, col := range []string{"from_user_id", "to_user_id", "created_by"} {
			if _, err := conn.ExecContext(ctx,
				fmt.Sprintf(`UPDATE settlements SET %s = ? WHERE group_id = ? AND %s = ?`, col, col),
				targetID, group.ID, stubID,
			); err != nil {
				return fmt.Errorf("update settlements.%s: %w", col, err)
			}
		}

		// 11. Merge user_checkpoints, settlement_user_checkpoints, snapshots, and adjustments owned by stub -> target.
		if err := mergeUserCheckpointsAndAdjustmentsTx(ctx, conn, group.ID, stubID, targetID, &summary); err != nil {
			return err
		}

		// 11b. Reconcile merged snapshots so partially settled expenses stay open and jointly settled snapshots sum cleanly.
		if err := reconcileMergedTargetSnapshotsTx(ctx, conn, group.ID, targetID, caller.ID, preMerge, touchedExpenses); err != nil {
			return err
		}

		// 12. refunds (received_by_user_id, created_by, splits_json)
		if err := mergeRefundsTx(ctx, conn, group.ID, stubID, targetID, &summary); err != nil {
			return err
		}

		// 13. recurring_rules (paid_by_user_id, created_by, split_config_json)
		if err := mergeRecurringRulesTx(ctx, conn, group.ID, stubID, targetID, &summary); err != nil {
			return err
		}

		// 14. attachments
		res, err = conn.ExecContext(ctx, `UPDATE attachments SET uploaded_by = ? WHERE group_id = ? AND uploaded_by = ?`, targetID, group.ID, stubID)
		if err != nil {
			return fmt.Errorf("update attachments: %w", err)
		}
		summary.AttachmentsUpdated, _ = res.RowsAffected()

		// 15. group_invites
		for _, col := range []string{"created_by", "accepted_by"} {
			if _, err := conn.ExecContext(ctx, fmt.Sprintf(`UPDATE group_invites SET %s = ? WHERE group_id = ? AND %s = ?`, col, col), targetID, group.ID, stubID); err != nil {
				return fmt.Errorf("update group_invites.%s: %w", col, err)
			}
		}

		// 16. import_draft_rows for drafts targeting this group
		if err := mergeImportDraftRowsTx(ctx, conn, group.ID, stubID, targetID, &summary); err != nil {
			return err
		}

		// 17. activity_logs (actor_user_id + JSON blobs) + audit entry for merge itself.
		if err := mergeActivityLogsTx(ctx, conn, group.ID, stubID, targetID, &summary); err != nil {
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
		var stillExists int64
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE id = ?`, stubID).Scan(&stillExists); err != nil {
			return err
		}
		summary.StubUserDeleted = stillExists == 0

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
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("merge stub member failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to merge placeholder member")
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

func mergeExpenseSplitsTx(ctx context.Context, conn *sql.Conn, groupID, stubID, targetID string, summary *MergeStubSummaryDTO) error {
	type splitRow struct {
		id         string
		expenseID  string
		owedMinor  int64
		shareValue float64
		splitMode  string
	}
	rows, err := conn.QueryContext(ctx, `
		SELECT es.id, es.expense_id, es.owed_minor, es.share_value, e.split_mode
		FROM expense_splits es
		JOIN expenses e ON e.id = es.expense_id
		WHERE e.group_id = ? AND es.user_id = ?`, groupID, stubID)
	if err != nil {
		return fmt.Errorf("list stub expense_splits: %w", err)
	}
	var stubSplits []splitRow
	for rows.Next() {
		var r splitRow
		if err := rows.Scan(&r.id, &r.expenseID, &r.owedMinor, &r.shareValue, &r.splitMode); err != nil {
			_ = rows.Close()
			return err
		}
		stubSplits = append(stubSplits, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for _, sr := range stubSplits {
		var tID string
		var tOwed int64
		var tShare float64
		err := conn.QueryRowContext(ctx, `SELECT id, owed_minor, share_value FROM expense_splits WHERE expense_id = ? AND user_id = ?`, sr.expenseID, targetID).Scan(&tID, &tOwed, &tShare)
		if errors.Is(err, sql.ErrNoRows) {
			if _, err := conn.ExecContext(ctx, `UPDATE expense_splits SET user_id = ? WHERE id = ?`, targetID, sr.id); err != nil {
				return fmt.Errorf("reassign expense_split: %w", err)
			}
			summary.SplitsUpdated++
			continue
		}
		if err != nil {
			return err
		}
		newOwed := tOwed + sr.owedMinor
		newShare := tShare + sr.shareValue
		if sr.splitMode == "exact" {
			newShare = float64(newOwed)
		}
		if _, err := conn.ExecContext(ctx, `UPDATE expense_splits SET owed_minor = ?, share_value = ? WHERE id = ?`, newOwed, newShare, tID); err != nil {
			return fmt.Errorf("combine expense_split: %w", err)
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM expense_splits WHERE id = ?`, sr.id); err != nil {
			return fmt.Errorf("delete merged stub expense_split: %w", err)
		}
		if sr.splitMode == "equal" {
			if _, err := conn.ExecContext(ctx, `UPDATE expenses SET split_mode = 'exact' WHERE id = ?`, sr.expenseID); err != nil {
				return fmt.Errorf("convert merged equal expense to exact: %w", err)
			}
			if _, err := conn.ExecContext(ctx, `UPDATE expense_splits SET share_value = owed_minor WHERE expense_id = ?`, sr.expenseID); err != nil {
				return fmt.Errorf("sync exact share_value after merge: %w", err)
			}
		}
		summary.SplitsMerged++
	}
	return nil
}

func mergeExpenseItemsTx(ctx context.Context, conn *sql.Conn, groupID, stubID, targetID string) error {
	type itemRow struct {
		id       string
		assigned string
	}
	rows, err := conn.QueryContext(ctx, `
		SELECT ei.id, ei.assigned_user_ids_json
		FROM expense_items ei
		JOIN expenses e ON e.id = ei.expense_id
		WHERE e.group_id = ?`, groupID)
	if err != nil {
		return err
	}
	var items []itemRow
	for rows.Next() {
		var r itemRow
		if err := rows.Scan(&r.id, &r.assigned); err != nil {
			_ = rows.Close()
			return err
		}
		items = append(items, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for _, it := range items {
		updated, changed := rewriteUserIDArrayJSON(it.assigned, stubID, targetID)
		if !changed {
			continue
		}
		if _, err := conn.ExecContext(ctx, `UPDATE expense_items SET assigned_user_ids_json = ? WHERE id = ?`, updated, it.id); err != nil {
			return fmt.Errorf("update expense_item assigned_user_ids_json: %w", err)
		}
	}
	return nil
}

func rewriteSnapshotAndAdjustmentRefsTx(ctx context.Context, conn *sql.Conn, groupID, stubID, targetID string) error {
	if _, err := conn.ExecContext(ctx, `
		UPDATE expense_user_snapshots SET paid_by_user_id = ?
		WHERE paid_by_user_id = ? AND user_checkpoint_id IN (SELECT id FROM user_checkpoints WHERE group_id = ?)`,
		targetID, stubID, groupID); err != nil {
		return fmt.Errorf("update expense_user_snapshots.paid_by_user_id: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `
		UPDATE refund_user_snapshots SET received_by_user_id = ?
		WHERE received_by_user_id = ? AND user_checkpoint_id IN (SELECT id FROM user_checkpoints WHERE group_id = ?)`,
		targetID, stubID, groupID); err != nil {
		return fmt.Errorf("update refund_user_snapshots.received_by_user_id: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE adjustments SET created_by = ? WHERE group_id = ? AND created_by = ?`, targetID, groupID, stubID); err != nil {
		return fmt.Errorf("update adjustments.created_by: %w", err)
	}

	if err := rewriteTableSplitsMapJSON(ctx, conn,
		`SELECT id, splits_json FROM expense_user_snapshots WHERE user_checkpoint_id IN (SELECT id FROM user_checkpoints WHERE group_id = ?)`,
		`UPDATE expense_user_snapshots SET splits_json = ? WHERE id = ?`,
		groupID, stubID, targetID); err != nil {
		return err
	}
	if err := rewriteTableSplitsMapJSON(ctx, conn,
		`SELECT id, splits_json FROM refund_user_snapshots WHERE user_checkpoint_id IN (SELECT id FROM user_checkpoints WHERE group_id = ?)`,
		`UPDATE refund_user_snapshots SET splits_json = ? WHERE id = ?`,
		groupID, stubID, targetID); err != nil {
		return err
	}
	if err := rewriteTableSplitsMapJSON(ctx, conn,
		`SELECT id, baseline_splits_json FROM adjustments WHERE group_id = ?`,
		`UPDATE adjustments SET baseline_splits_json = ? WHERE id = ?`,
		groupID, stubID, targetID); err != nil {
		return err
	}
	if err := rewriteTableSplitsMapJSON(ctx, conn,
		`SELECT id, updated_splits_json FROM adjustments WHERE group_id = ?`,
		`UPDATE adjustments SET updated_splits_json = ? WHERE id = ?`,
		groupID, stubID, targetID); err != nil {
		return err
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

func capturePreMergeSnapshotStateTx(ctx context.Context, conn *sql.Conn, groupID, stubID, targetID string) (preMergeSnapshotState, error) {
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

	readSet := func(dst map[string]bool, query string, args ...any) error {
		rows, err := conn.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			dst[id] = true
		}
		return rows.Err()
	}

	if err := readSet(st.stubExpPart, `
		SELECT e.id FROM expenses e
		WHERE e.group_id = ? AND (e.paid_by_user_id = ? OR EXISTS (SELECT 1 FROM expense_splits es WHERE es.expense_id = e.id AND es.user_id = ?))`,
		groupID, stubID, stubID); err != nil {
		return st, err
	}
	if err := readSet(st.targetExpPart, `
		SELECT e.id FROM expenses e
		WHERE e.group_id = ? AND (e.paid_by_user_id = ? OR EXISTS (SELECT 1 FROM expense_splits es WHERE es.expense_id = e.id AND es.user_id = ?))`,
		groupID, targetID, targetID); err != nil {
		return st, err
	}
	if err := readSet(st.stubRefPart, `
		SELECT r.id FROM refunds r
		WHERE r.group_id = ? AND (r.received_by_user_id = ? OR r.splits_json LIKE ?)`,
		groupID, stubID, "%\""+stubID+"\"%"); err != nil {
		return st, err
	}
	if err := readSet(st.targetRefPart, `
		SELECT r.id FROM refunds r
		WHERE r.group_id = ? AND (r.received_by_user_id = ? OR r.splits_json LIKE ?)`,
		groupID, targetID, "%\""+targetID+"\"%"); err != nil {
		return st, err
	}

	readLatestSnaps := func(dst map[string]preMergeSnapValues, query string, args ...any) error {
		rows, err := conn.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			var v preMergeSnapValues
			if err := rows.Scan(&id, &v.amountMinor, &v.userNetMinor); err != nil {
				return err
			}
			// Ordered ASC by seq so the last row written wins (highest seq).
			dst[id] = v
		}
		return rows.Err()
	}

	if err := readLatestSnaps(st.stubExpSnap, `
		SELECT s.expense_id, s.owed_minor, s.user_net_minor
		FROM expense_user_snapshots s
		JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
		WHERE uc.group_id = ? AND s.user_id = ?
		ORDER BY uc.seq ASC`, groupID, stubID); err != nil {
		return st, err
	}
	if err := readLatestSnaps(st.targetExpSnap, `
		SELECT s.expense_id, s.owed_minor, s.user_net_minor
		FROM expense_user_snapshots s
		JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
		WHERE uc.group_id = ? AND s.user_id = ?
		ORDER BY uc.seq ASC`, groupID, targetID); err != nil {
		return st, err
	}
	if err := readLatestSnaps(st.stubRefSnap, `
		SELECT s.refund_id, s.credited_minor, s.user_net_minor
		FROM refund_user_snapshots s
		JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
		WHERE uc.group_id = ? AND s.user_id = ?
		ORDER BY uc.seq ASC`, groupID, stubID); err != nil {
		return st, err
	}
	if err := readLatestSnaps(st.targetRefSnap, `
		SELECT s.refund_id, s.credited_minor, s.user_net_minor
		FROM refund_user_snapshots s
		JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
		WHERE uc.group_id = ? AND s.user_id = ?
		ORDER BY uc.seq ASC`, groupID, targetID); err != nil {
		return st, err
	}

	return st, nil
}

func reconcileMergedTargetSnapshotsTx(ctx context.Context, conn *sql.Conn, groupID, targetID, actorID string, pre preMergeSnapshotState, touchedExpenses map[string]bool) error {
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
			if _, err := conn.ExecContext(ctx, `
				DELETE FROM expense_user_snapshots
				WHERE expense_id = ? AND user_id = ? AND user_checkpoint_id IN (SELECT id FROM user_checkpoints WHERE group_id = ?)`,
				eid, targetID, groupID); err != nil {
				return err
			}
			if _, err := conn.ExecContext(ctx, `DELETE FROM adjustments WHERE group_id = ? AND expense_id = ? AND affected_user_id = ?`, groupID, eid, targetID); err != nil {
				return err
			}
			continue
		}
		var latestSnapID string
		err := conn.QueryRowContext(ctx, `
			SELECT s.id FROM expense_user_snapshots s
			JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
			WHERE uc.group_id = ? AND s.expense_id = ? AND s.user_id = ?
			ORDER BY uc.seq DESC LIMIT 1`, groupID, eid, targetID).Scan(&latestSnapID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		combinedOwed := sSnap.amountMinor + tSnap.amountMinor
		combinedNet := sSnap.userNetMinor + tSnap.userNetMinor
		if _, err := conn.ExecContext(ctx, `UPDATE expense_user_snapshots SET owed_minor = ?, user_net_minor = ? WHERE id = ?`, combinedOwed, combinedNet, latestSnapID); err != nil {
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
			if _, err := conn.ExecContext(ctx, `
				DELETE FROM refund_user_snapshots
				WHERE refund_id = ? AND user_id = ? AND user_checkpoint_id IN (SELECT id FROM user_checkpoints WHERE group_id = ?)`,
				rid, targetID, groupID); err != nil {
				return err
			}
			continue
		}
		var latestSnapID string
		err := conn.QueryRowContext(ctx, `
			SELECT s.id FROM refund_user_snapshots s
			JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
			WHERE uc.group_id = ? AND s.refund_id = ? AND s.user_id = ?
			ORDER BY uc.seq DESC LIMIT 1`, groupID, rid, targetID).Scan(&latestSnapID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		combinedCred := sSnap.amountMinor + tSnap.amountMinor
		combinedNet := sSnap.userNetMinor + tSnap.userNetMinor
		if _, err := conn.ExecContext(ctx, `UPDATE refund_user_snapshots SET credited_minor = ?, user_net_minor = ? WHERE id = ?`, combinedCred, combinedNet, latestSnapID); err != nil {
			return err
		}
	}

	// 3. Recompute open adjustments for any expense whose adjustment was removed with a self-settlement checkpoint
	// if an earlier baseline snapshot still exists for targetID.
	now := db.NowRFC3339()
	for eid := range touchedExpenses {
		var (
			baseCPID   string
			baseTotal  int64
			baseNet    int64
			baseSplits string
			curTotal   int64
			paidBy     string
			targetOwed int64
		)
		err := conn.QueryRowContext(ctx, `
			SELECT s.user_checkpoint_id, s.total_minor, s.user_net_minor, s.splits_json
			FROM expense_user_snapshots s
			JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
			WHERE uc.group_id = ? AND s.expense_id = ? AND s.user_id = ?
			ORDER BY uc.seq DESC LIMIT 1`, groupID, eid, targetID).Scan(&baseCPID, &baseTotal, &baseNet, &baseSplits)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if err := conn.QueryRowContext(ctx, `SELECT amount_minor, paid_by_user_id FROM expenses WHERE id = ?`, eid).Scan(&curTotal, &paidBy); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return err
		}
		_ = conn.QueryRowContext(ctx, `SELECT owed_minor FROM expense_splits WHERE expense_id = ? AND user_id = ?`, eid, targetID).Scan(&targetOwed)
		curNet := -targetOwed
		if paidBy == targetID {
			curNet += curTotal
		}
		delta := curNet - baseNet
		if delta == 0 {
			continue
		}
		var existingOpenID string
		err = conn.QueryRowContext(ctx, `SELECT id FROM adjustments WHERE expense_id = ? AND affected_user_id = ? AND settled_checkpoint_id IS NULL`, eid, targetID).Scan(&existingOpenID)
		if err == nil {
			if _, err := conn.ExecContext(ctx, `UPDATE adjustments SET baseline_checkpoint_id = ?, baseline_user_net_minor = ?, updated_total_minor = ?, updated_user_net_minor = ?, delta_minor = ?, updated_at = ? WHERE id = ?`,
				baseCPID, baseNet, curTotal, curNet, delta, now, existingOpenID); err != nil {
				return err
			}
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO adjustments (
				id, group_id, expense_id, affected_user_id, kind,
				baseline_checkpoint_id, baseline_total_minor, baseline_user_net_minor, baseline_splits_json,
				updated_total_minor, updated_user_net_minor, updated_splits_json,
				delta_minor, summary, settled_checkpoint_id, created_by, created_at, updated_at
			) VALUES (?, ?, ?, ?, 'edit', ?, ?, ?, ?, ?, ?, ?, ?, 'Recomputed after placeholder member merge', NULL, ?, ?, ?)`,
			db.NewID(), groupID, eid, targetID,
			baseCPID, baseTotal, baseNet, baseSplits,
			curTotal, curNet, baseSplits,
			delta, actorID, now, now); err != nil {
			return err
		}
	}
	return nil
}

func removeSelfSettlementsTx(ctx context.Context, conn *sql.Conn, groupID, stubID, targetID string, summary *MergeStubSummaryDTO) (map[string]bool, error) {
	touchedExpenses := make(map[string]bool)
	rows, err := conn.QueryContext(ctx, `
		SELECT id FROM settlements
		WHERE group_id = ?
		  AND ((from_user_id = ? AND to_user_id = ?) OR (from_user_id = ? AND to_user_id = ?))`,
		groupID, stubID, targetID, targetID, stubID)
	if err != nil {
		return nil, err
	}
	var stIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		stIDs = append(stIDs, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	for _, stID := range stIDs {
		if _, err := conn.ExecContext(ctx, `UPDATE import_draft_rows SET committed_settlement_id = NULL WHERE committed_settlement_id = ?`, stID); err != nil {
			return nil, fmt.Errorf("clear draft committed_settlement_id: %w", err)
		}
		cpRows, err := conn.QueryContext(ctx, `SELECT id FROM user_checkpoints WHERE settlement_id = ?`, stID)
		if err != nil {
			return nil, err
		}
		var cpIDs []string
		for cpRows.Next() {
			var cid string
			if err := cpRows.Scan(&cid); err != nil {
				_ = cpRows.Close()
				return nil, err
			}
			cpIDs = append(cpIDs, cid)
		}
		if err := cpRows.Err(); err != nil {
			_ = cpRows.Close()
			return nil, err
		}
		_ = cpRows.Close()

		for _, cid := range cpIDs {
			adjExpRows, err := conn.QueryContext(ctx, `SELECT DISTINCT expense_id FROM adjustments WHERE baseline_checkpoint_id = ? OR settled_checkpoint_id = ?`, cid, cid)
			if err != nil {
				return nil, err
			}
			for adjExpRows.Next() {
				var eid string
				if err := adjExpRows.Scan(&eid); err != nil {
					_ = adjExpRows.Close()
					return nil, err
				}
				touchedExpenses[eid] = true
			}
			if err := adjExpRows.Err(); err != nil {
				_ = adjExpRows.Close()
				return nil, err
			}
			_ = adjExpRows.Close()

			if _, err := conn.ExecContext(ctx, `DELETE FROM expense_user_snapshots WHERE user_checkpoint_id = ?`, cid); err != nil {
				return nil, err
			}
			if _, err := conn.ExecContext(ctx, `DELETE FROM refund_user_snapshots WHERE user_checkpoint_id = ?`, cid); err != nil {
				return nil, err
			}
			if _, err := conn.ExecContext(ctx, `DELETE FROM adjustments WHERE baseline_checkpoint_id = ? OR settled_checkpoint_id = ?`, cid, cid); err != nil {
				return nil, err
			}
			if _, err := conn.ExecContext(ctx, `DELETE FROM settlement_user_checkpoints WHERE user_checkpoint_id = ?`, cid); err != nil {
				return nil, err
			}
			if _, err := conn.ExecContext(ctx, `DELETE FROM user_checkpoints WHERE id = ?`, cid); err != nil {
				return nil, err
			}
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM settlement_user_checkpoints WHERE settlement_id = ?`, stID); err != nil {
			return nil, err
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM settlements WHERE id = ?`, stID); err != nil {
			return nil, fmt.Errorf("delete self-settlement %s: %w", stID, err)
		}
		summary.SettlementsRemoved++
	}
	return touchedExpenses, nil
}

func mergeUserCheckpointsAndAdjustmentsTx(ctx context.Context, conn *sql.Conn, groupID, stubID, targetID string, summary *MergeStubSummaryDTO) error {
	type cpRow struct {
		id           string
		settlementID string
	}
	rows, err := conn.QueryContext(ctx, `SELECT id, settlement_id FROM user_checkpoints WHERE group_id = ? AND user_id = ?`, groupID, stubID)
	if err != nil {
		return err
	}
	var stubCPs []cpRow
	for rows.Next() {
		var r cpRow
		if err := rows.Scan(&r.id, &r.settlementID); err != nil {
			_ = rows.Close()
			return err
		}
		stubCPs = append(stubCPs, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	// Pre-shift stub checkpoint seqs negative so moving them to targetID won't collide with UNIQUE(group_id, user_id, seq).
	if len(stubCPs) > 0 {
		if _, err := conn.ExecContext(ctx, `UPDATE user_checkpoints SET seq = seq + 1000000 WHERE group_id = ? AND user_id = ?`, groupID, stubID); err != nil {
			return err
		}
	}

	for _, scp := range stubCPs {
		var targetCPID string
		err := conn.QueryRowContext(ctx, `SELECT id FROM user_checkpoints WHERE settlement_id = ? AND user_id = ?`, scp.settlementID, targetID).Scan(&targetCPID)
		if errors.Is(err, sql.ErrNoRows) {
			if _, err := conn.ExecContext(ctx, `UPDATE user_checkpoints SET user_id = ? WHERE id = ?`, targetID, scp.id); err != nil {
				return fmt.Errorf("reassign user_checkpoint: %w", err)
			}
			if _, err := conn.ExecContext(ctx, `UPDATE settlement_user_checkpoints SET user_id = ? WHERE user_checkpoint_id = ?`, targetID, scp.id); err != nil {
				return fmt.Errorf("reassign settlement_user_checkpoint: %w", err)
			}
			if _, err := conn.ExecContext(ctx, `UPDATE expense_user_snapshots SET user_id = ? WHERE user_checkpoint_id = ? AND user_id = ?`, targetID, scp.id, stubID); err != nil {
				return err
			}
			if _, err := conn.ExecContext(ctx, `UPDATE refund_user_snapshots SET user_id = ? WHERE user_checkpoint_id = ? AND user_id = ?`, targetID, scp.id, stubID); err != nil {
				return err
			}
			summary.CheckpointsUpdated++
			continue
		}
		if err != nil {
			return err
		}

		// Both stub and target have a checkpoint on the same settlement: fold stub's snapshots into targetCPID.
		if err := foldExpenseSnapshotsIntoCheckpointTx(ctx, conn, scp.id, targetCPID, stubID, targetID); err != nil {
			return err
		}
		if err := foldRefundSnapshotsIntoCheckpointTx(ctx, conn, scp.id, targetCPID, stubID, targetID); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, `UPDATE adjustments SET baseline_checkpoint_id = ? WHERE baseline_checkpoint_id = ?`, targetCPID, scp.id); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, `UPDATE adjustments SET settled_checkpoint_id = ? WHERE settled_checkpoint_id = ?`, targetCPID, scp.id); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM settlement_user_checkpoints WHERE user_checkpoint_id = ?`, scp.id); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM user_checkpoints WHERE id = ?`, scp.id); err != nil {
			return err
		}
		summary.CheckpointsUpdated++
	}

	// Renumber all target checkpoints in this group chronologically so seq is contiguous 1..N.
	seqRows, err := conn.QueryContext(ctx, `SELECT id FROM user_checkpoints WHERE group_id = ? AND user_id = ? ORDER BY settled_date ASC, created_at ASC, id ASC`, groupID, targetID)
	if err != nil {
		return err
	}
	var allTargetCPIDs []string
	for seqRows.Next() {
		var id string
		if err := seqRows.Scan(&id); err != nil {
			_ = seqRows.Close()
			return err
		}
		allTargetCPIDs = append(allTargetCPIDs, id)
	}
	if err := seqRows.Err(); err != nil {
		_ = seqRows.Close()
		return err
	}
	_ = seqRows.Close()

	if len(allTargetCPIDs) > 0 {
		for i, id := range allTargetCPIDs {
			if _, err := conn.ExecContext(ctx, `UPDATE user_checkpoints SET seq = ? WHERE id = ?`, 10000000+i+1, id); err != nil {
				return err
			}
		}
		for i, id := range allTargetCPIDs {
			if _, err := conn.ExecContext(ctx, `UPDATE user_checkpoints SET seq = ? WHERE id = ?`, i+1, id); err != nil {
				return err
			}
		}
	}

	// Merge adjustments.affected_user_id (handling unique index on open adjustments per (expense_id, affected_user_id)).
	return mergeAdjustmentsAffectedUserTx(ctx, conn, groupID, stubID, targetID, summary)
}

func foldExpenseSnapshotsIntoCheckpointTx(ctx context.Context, conn *sql.Conn, srcCPID, dstCPID, stubID, targetID string) error {
	type snapRow struct {
		id           string
		expenseID    string
		owedMinor    int64
		userNetMinor int64
	}
	rows, err := conn.QueryContext(ctx, `SELECT id, expense_id, owed_minor, user_net_minor FROM expense_user_snapshots WHERE user_checkpoint_id = ?`, srcCPID)
	if err != nil {
		return err
	}
	var list []snapRow
	for rows.Next() {
		var r snapRow
		if err := rows.Scan(&r.id, &r.expenseID, &r.owedMinor, &r.userNetMinor); err != nil {
			_ = rows.Close()
			return err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for _, s := range list {
		var dID string
		var dOwed, dNet int64
		err := conn.QueryRowContext(ctx, `SELECT id, owed_minor, user_net_minor FROM expense_user_snapshots WHERE expense_id = ? AND user_checkpoint_id = ? AND user_id = ?`, s.expenseID, dstCPID, targetID).Scan(&dID, &dOwed, &dNet)
		if errors.Is(err, sql.ErrNoRows) {
			if _, err := conn.ExecContext(ctx, `UPDATE expense_user_snapshots SET user_checkpoint_id = ?, user_id = ? WHERE id = ?`, dstCPID, targetID, s.id); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, `UPDATE expense_user_snapshots SET owed_minor = ?, user_net_minor = ? WHERE id = ?`, dOwed+s.owedMinor, dNet+s.userNetMinor, dID); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM expense_user_snapshots WHERE id = ?`, s.id); err != nil {
			return err
		}
	}
	return nil
}

func foldRefundSnapshotsIntoCheckpointTx(ctx context.Context, conn *sql.Conn, srcCPID, dstCPID, stubID, targetID string) error {
	type snapRow struct {
		id            string
		refundID      string
		creditedMinor int64
		userNetMinor  int64
	}
	rows, err := conn.QueryContext(ctx, `SELECT id, refund_id, credited_minor, user_net_minor FROM refund_user_snapshots WHERE user_checkpoint_id = ?`, srcCPID)
	if err != nil {
		return err
	}
	var list []snapRow
	for rows.Next() {
		var r snapRow
		if err := rows.Scan(&r.id, &r.refundID, &r.creditedMinor, &r.userNetMinor); err != nil {
			_ = rows.Close()
			return err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for _, s := range list {
		var dID string
		var dCred, dNet int64
		err := conn.QueryRowContext(ctx, `SELECT id, credited_minor, user_net_minor FROM refund_user_snapshots WHERE refund_id = ? AND user_checkpoint_id = ? AND user_id = ?`, s.refundID, dstCPID, targetID).Scan(&dID, &dCred, &dNet)
		if errors.Is(err, sql.ErrNoRows) {
			if _, err := conn.ExecContext(ctx, `UPDATE refund_user_snapshots SET user_checkpoint_id = ?, user_id = ? WHERE id = ?`, dstCPID, targetID, s.id); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, `UPDATE refund_user_snapshots SET credited_minor = ?, user_net_minor = ? WHERE id = ?`, dCred+s.creditedMinor, dNet+s.userNetMinor, dID); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM refund_user_snapshots WHERE id = ?`, s.id); err != nil {
			return err
		}
	}
	return nil
}

func mergeAdjustmentsAffectedUserTx(ctx context.Context, conn *sql.Conn, groupID, stubID, targetID string, summary *MergeStubSummaryDTO) error {
	type adjRow struct {
		id              string
		expenseID       string
		baselineNet     int64
		updatedNet      int64
		delta           int64
		settledCPIDNull bool
	}
	rows, err := conn.QueryContext(ctx, `
		SELECT id, expense_id, baseline_user_net_minor, updated_user_net_minor, delta_minor, settled_checkpoint_id IS NULL
		FROM adjustments
		WHERE group_id = ? AND affected_user_id = ?`, groupID, stubID)
	if err != nil {
		return err
	}
	var list []adjRow
	for rows.Next() {
		var r adjRow
		if err := rows.Scan(&r.id, &r.expenseID, &r.baselineNet, &r.updatedNet, &r.delta, &r.settledCPIDNull); err != nil {
			_ = rows.Close()
			return err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for _, a := range list {
		if !a.settledCPIDNull {
			if _, err := conn.ExecContext(ctx, `UPDATE adjustments SET affected_user_id = ? WHERE id = ?`, targetID, a.id); err != nil {
				return err
			}
			summary.AdjustmentsUpdated++
			continue
		}
		var tID string
		var tBase, tUpd, tDelta int64
		err := conn.QueryRowContext(ctx, `
			SELECT id, baseline_user_net_minor, updated_user_net_minor, delta_minor
			FROM adjustments
			WHERE expense_id = ? AND affected_user_id = ? AND settled_checkpoint_id IS NULL`, a.expenseID, targetID).Scan(&tID, &tBase, &tUpd, &tDelta)
		if errors.Is(err, sql.ErrNoRows) {
			if _, err := conn.ExecContext(ctx, `UPDATE adjustments SET affected_user_id = ? WHERE id = ?`, targetID, a.id); err != nil {
				return err
			}
			summary.AdjustmentsUpdated++
			continue
		}
		if err != nil {
			return err
		}
		combinedDelta := tDelta + a.delta
		if combinedDelta == 0 {
			if _, err := conn.ExecContext(ctx, `DELETE FROM adjustments WHERE id = ?`, tID); err != nil {
				return err
			}
		} else {
			if _, err := conn.ExecContext(ctx, `UPDATE adjustments SET baseline_user_net_minor = ?, updated_user_net_minor = ?, delta_minor = ? WHERE id = ?`, tBase+a.baselineNet, tUpd+a.updatedNet, combinedDelta, tID); err != nil {
				return err
			}
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM adjustments WHERE id = ?`, a.id); err != nil {
			return err
		}
		summary.AdjustmentsUpdated++
	}
	return nil
}

func mergeRefundsTx(ctx context.Context, conn *sql.Conn, groupID, stubID, targetID string, _ *MergeStubSummaryDTO) error {
	if _, err := conn.ExecContext(ctx, `UPDATE refunds SET received_by_user_id = ? WHERE group_id = ? AND received_by_user_id = ?`, targetID, groupID, stubID); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `UPDATE refunds SET created_by = ? WHERE group_id = ? AND created_by = ?`, targetID, groupID, stubID); err != nil {
		return err
	}

	return rewriteTableSplitsMapJSON(ctx, conn,
		`SELECT id, splits_json FROM refunds WHERE group_id = ?`,
		`UPDATE refunds SET splits_json = ? WHERE id = ?`,
		groupID, stubID, targetID)
}

func mergeRecurringRulesTx(ctx context.Context, conn *sql.Conn, groupID, stubID, targetID string, _ *MergeStubSummaryDTO) error {
	if _, err := conn.ExecContext(ctx, `UPDATE recurring_rules SET paid_by_user_id = ? WHERE group_id = ? AND paid_by_user_id = ?`, targetID, groupID, stubID); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `UPDATE recurring_rules SET created_by = ? WHERE group_id = ? AND created_by = ?`, targetID, groupID, stubID); err != nil {
		return err
	}

	type ruleRow struct {
		id     string
		config string
	}
	rows, err := conn.QueryContext(ctx, `SELECT id, split_config_json FROM recurring_rules WHERE group_id = ?`, groupID)
	if err != nil {
		return err
	}
	var list []ruleRow
	for rows.Next() {
		var r ruleRow
		if err := rows.Scan(&r.id, &r.config); err != nil {
			_ = rows.Close()
			return err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for _, r := range list {
		updated, changed := rewriteSplitConfigJSON(r.config, stubID, targetID)
		if !changed {
			continue
		}
		if _, err := conn.ExecContext(ctx, `UPDATE recurring_rules SET split_config_json = ? WHERE id = ?`, updated, r.id); err != nil {
			return err
		}
	}
	return nil
}

func mergeImportDraftRowsTx(ctx context.Context, conn *sql.Conn, groupID, stubID, targetID string, _ *MergeStubSummaryDTO) error {
	if _, err := conn.ExecContext(ctx, `
		UPDATE import_draft_rows SET paid_by_user_id = ?
		WHERE paid_by_user_id = ? AND draft_id IN (SELECT id FROM import_drafts WHERE target_group_id = ?)`,
		targetID, stubID, groupID); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `
		UPDATE import_draft_rows SET settlement_to_user_id = ?
		WHERE settlement_to_user_id = ? AND draft_id IN (SELECT id FROM import_drafts WHERE target_group_id = ?)`,
		targetID, stubID, groupID); err != nil {
		return err
	}

	// Deselect any uncommitted settlement draft rows that became self-transfers after merge.
	if _, err := conn.ExecContext(ctx, `
		UPDATE import_draft_rows SET selected = 0
		WHERE is_settlement = 1 AND committed_settlement_id IS NULL
		  AND paid_by_user_id = settlement_to_user_id
		  AND draft_id IN (SELECT id FROM import_drafts WHERE target_group_id = ?)`, groupID); err != nil {
		return err
	}

	type draftRow struct {
		id     string
		config string
	}
	rows, err := conn.QueryContext(ctx, `
		SELECT r.id, r.split_config_json
		FROM import_draft_rows r
		JOIN import_drafts d ON d.id = r.draft_id
		WHERE d.target_group_id = ?`, groupID)
	if err != nil {
		return err
	}
	var list []draftRow
	for rows.Next() {
		var r draftRow
		if err := rows.Scan(&r.id, &r.config); err != nil {
			_ = rows.Close()
			return err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for _, r := range list {
		updated, changed := rewriteSplitConfigJSON(r.config, stubID, targetID)
		if !changed {
			continue
		}
		if _, err := conn.ExecContext(ctx, `UPDATE import_draft_rows SET split_config_json = ? WHERE id = ?`, updated, r.id); err != nil {
			return err
		}
	}
	return nil
}

func mergeActivityLogsTx(ctx context.Context, conn *sql.Conn, groupID, stubID, targetID string, summary *MergeStubSummaryDTO) error {
	res, err := conn.ExecContext(ctx, `UPDATE activity_logs SET actor_user_id = ? WHERE group_id = ? AND actor_user_id = ?`, targetID, groupID, stubID)
	if err != nil {
		return err
	}
	summary.ActivityLogsUpdated, _ = res.RowsAffected()

	type logRow struct {
		id     string
		before sql.NullString
		after  sql.NullString
	}
	rows, err := conn.QueryContext(ctx, `SELECT id, before_json, after_json FROM activity_logs WHERE group_id = ?`, groupID)
	if err != nil {
		return err
	}
	var list []logRow
	for rows.Next() {
		var r logRow
		if err := rows.Scan(&r.id, &r.before, &r.after); err != nil {
			_ = rows.Close()
			return err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for _, r := range list {
		newBefore, chB := rewriteGenericUserRefsJSON(r.before.String, stubID, targetID)
		newAfter, chA := rewriteGenericUserRefsJSON(r.after.String, stubID, targetID)
		if !chB && !chA {
			continue
		}
		var bArg, aArg any
		if r.before.Valid {
			bArg = newBefore
		}
		if r.after.Valid {
			aArg = newAfter
		}
		if _, err := conn.ExecContext(ctx, `UPDATE activity_logs SET before_json = ?, after_json = ? WHERE id = ?`, bArg, aArg, r.id); err != nil {
			return err
		}
		summary.ActivityLogsUpdated++
	}
	return nil
}

func rewriteTableSplitsMapJSON(ctx context.Context, conn *sql.Conn, selectSQL, updateSQL, groupID, stubID, targetID string) error {
	type pair struct {
		id  string
		raw string
	}
	rows, err := conn.QueryContext(ctx, selectSQL, groupID)
	if err != nil {
		return err
	}
	var list []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.id, &p.raw); err != nil {
			_ = rows.Close()
			return err
		}
		list = append(list, p)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for _, p := range list {
		updated, changed := rewriteInt64MapJSON(p.raw, stubID, targetID)
		if !changed {
			continue
		}
		if _, err := conn.ExecContext(ctx, updateSQL, updated, p.id); err != nil {
			return err
		}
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
