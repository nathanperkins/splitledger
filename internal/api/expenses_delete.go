package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
)

func (s *server) handleDeleteExpense(ctx context.Context, in *expensePathInput) (*expenseDetailOutput, error) {
	return s.deleteExpenseWithGuard(ctx, in, nil)
}

func (s *server) deleteExpenseWithGuard(ctx context.Context, in *expensePathInput, guard expenseWindowGuard) (*expenseDetailOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	var (
		detail    ExpenseDetailDTO
		actorID   string
		groupName string
		pushBody  string
	)
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		groupName = group.Name
		existing, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      in.ExpenseID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		if guard != nil {
			spRows, err := q.ListExpenseSplits(ctx, existing.ID)
			if err != nil {
				return err
			}
			if err := guard(ctx, q, caller, group, existing, spRows); err != nil {
				return err
			}
		}
		if existing.DeletedAt.Valid {
			return huma.Error409Conflict("expense is already deleted")
		}

		expRefunds, err := q.ListExpenseRefunds(ctx, sqlc.ListExpenseRefundsParams{
			GroupID:   group.ID,
			ExpenseID: existing.ID,
		})
		if err != nil {
			return err
		}
		for _, r := range expRefunds {
			if !r.DeletedAt.Valid {
				return huma.Error409Conflict("cannot delete an expense with active linked refunds; delete its refunds first")
			}
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		splits, err := q.ListExpenseSplits(ctx, existing.ID)
		if err != nil {
			return err
		}
		owed := make(map[string]int64, len(splits))
		for _, sp := range splits {
			owed[sp.UserID] = sp.OwedMinor
		}

		now := db.NowRFC3339()
		deleted, err := q.SoftDeleteExpense(ctx, sqlc.SoftDeleteExpenseParams{
			DeletedAt: sql.NullString{String: now, Valid: true},
			UpdatedAt: now,
			ID:        existing.ID,
			GroupID:   group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("expense is already deleted")
			}
			return err
		}

		adjDelta, adjDetail, err := s.reconcileAdjustmentsTx(
			ctx, q, group.ID, deleted, owed, caller.ID, ledger.AdjustmentReversal, members.Names, now,
		)
		if err != nil {
			return err
		}

		summary := fmt.Sprintf("%s deleted %s (%s)", caller.Name, expenseDisplayTitle(deleted.Payee, deleted.Description), ledger.FormatMinorCurrency(existing.AmountMinor, existing.Currency))
		if adjDelta != 0 || adjDetail != "" {
			pushBody = fmt.Sprintf("%s — post-settlement adjustment reversal above the settlement line", summary)
		}

		delOrigAmt, delOrigCurr, delFXRate, delFXDate, delFXSrc := fxFieldsFromSQL(
			existing.OriginalAmountMinor, existing.OriginalCurrency, existing.FxRate, existing.FxRateDate, existing.FxSource,
		)
		receiptCount, err := loadExpenseReceiptCountTx(ctx, q, existing.ID, existing.ReceiptUri)
		if err != nil {
			return err
		}
		beforeState := expenseAuditState{
			Payee:               existing.Payee,
			Description:         existing.Description,
			Icon:                existing.Icon,
			ExpenseDate:         existing.ExpenseDate,
			AmountMinor:         existing.AmountMinor,
			Currency:            existing.Currency,
			OriginalAmountMinor: delOrigAmt,
			OriginalCurrency:    delOrigCurr,
			FXRate:              delFXRate,
			FXRateDate:          delFXDate,
			FXSource:            delFXSrc,
			PaidByUserID:        existing.PaidByUserID,
			SplitMode:           existing.SplitMode,
			Splits:              owed,
			Category:            existing.Category,
			ReceiptURI:          existing.ReceiptUri.String,
			ReceiptCount:        receiptCount,
		}
		afterState := expenseAuditState{
			Payee:         deleted.Payee,
			Description:   deleted.Description,
			Icon:          deleted.Icon,
			ExpenseDate:   deleted.ExpenseDate,
			AmountMinor:   0,
			Currency:      deleted.Currency,
			PaidByUserID:  deleted.PaidByUserID,
			SplitMode:     deleted.SplitMode,
			Splits:        map[string]int64{},
			Category:      deleted.Category,
			ReceiptURI:    deleted.ReceiptUri.String,
			ReceiptCount:  receiptCount,
			Deleted:       true,
			AdjDeltaMinor: adjDelta,
			AdjDetail:     adjDetail,
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    deleted.ID,
			Action:      "deleted",
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeState, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(afterState, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		detail, err = s.loadExpenseDetailTx(ctx, q, group.ID, deleted.ID, caller.ID)
		return err
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) {
			return nil, err
		}
		return nil, mapTxError(err, "delete expense failed", "failed to delete expense")
	}

	s.notifyGroupChanged(in.GroupID)
	if pushBody != "" {
		s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
			Title: groupName,
			Body:  pushBody,
			URL:   expenseURL(in.GroupID, detail.ID),
			Tag:   "expense-" + detail.ID,
		})
	}

	return &expenseDetailOutput{Body: detail}, nil
}

func (s *server) handleRestoreExpense(ctx context.Context, in *expensePathInput) (*expenseDetailOutput, error) {
	return s.restoreExpenseWithGuard(ctx, in, nil)
}

func (s *server) restoreExpenseWithGuard(ctx context.Context, in *expensePathInput, guard expenseWindowGuard) (*expenseDetailOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	var (
		detail    ExpenseDetailDTO
		actorID   string
		groupName string
		pushBody  string
	)
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		groupName = group.Name
		existing, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      in.ExpenseID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		if guard != nil {
			spRows, err := q.ListExpenseSplits(ctx, existing.ID)
			if err != nil {
				return err
			}
			if err := guard(ctx, q, caller, group, existing, spRows); err != nil {
				return err
			}
		}
		if !existing.DeletedAt.Valid {
			return huma.Error409Conflict("expense is not deleted")
		}
		if convertedToRefundID(existing.MetadataJson) != "" {
			return huma.Error409Conflict("This expense was converted into a linked refund and cannot be restored.")
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		splits, err := q.ListExpenseSplits(ctx, existing.ID)
		if err != nil {
			return err
		}
		owed := make(map[string]int64, len(splits))
		for _, sp := range splits {
			owed[sp.UserID] = sp.OwedMinor
		}

		now := db.NowRFC3339()
		restored, err := q.RestoreExpense(ctx, sqlc.RestoreExpenseParams{
			UpdatedAt: now,
			ID:        existing.ID,
			GroupID:   group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("expense is not deleted")
			}
			return err
		}

		adjDelta, adjDetail, err := s.reconcileAdjustmentsTx(
			ctx, q, group.ID, restored, owed, caller.ID, ledger.AdjustmentEdit, members.Names, now,
		)
		if err != nil {
			return err
		}

		summary := fmt.Sprintf("%s restored %s (%s)", caller.Name, expenseDisplayTitle(restored.Payee, restored.Description), ledger.FormatMinorCurrency(restored.AmountMinor, restored.Currency))
		pushBody = summary
		if adjDelta != 0 || adjDetail != "" {
			pushBody = fmt.Sprintf("%s — post-settlement adjustment above the settlement line", summary)
		}

		resOrigAmt, resOrigCurr, resFXRate, resFXDate, resFXSrc := fxFieldsFromSQL(
			restored.OriginalAmountMinor, restored.OriginalCurrency, restored.FxRate, restored.FxRateDate, restored.FxSource,
		)
		receiptCount, err := loadExpenseReceiptCountTx(ctx, q, restored.ID, restored.ReceiptUri)
		if err != nil {
			return err
		}
		afterState := expenseAuditState{
			Payee:               restored.Payee,
			Description:         restored.Description,
			Icon:                restored.Icon,
			ExpenseDate:         restored.ExpenseDate,
			AmountMinor:         restored.AmountMinor,
			Currency:            restored.Currency,
			OriginalAmountMinor: resOrigAmt,
			OriginalCurrency:    resOrigCurr,
			FXRate:              resFXRate,
			FXRateDate:          resFXDate,
			FXSource:            resFXSrc,
			PaidByUserID:        restored.PaidByUserID,
			SplitMode:           restored.SplitMode,
			Splits:              owed,
			Category:            restored.Category,
			ReceiptURI:          restored.ReceiptUri.String,
			ReceiptCount:        receiptCount,
			AdjDeltaMinor:       adjDelta,
			AdjDetail:           adjDetail,
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    restored.ID,
			Action:      "restored",
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{String: marshalJSONString(afterState, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		detail, err = s.loadExpenseDetailTx(ctx, q, group.ID, restored.ID, caller.ID)
		return err
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) {
			return nil, err
		}
		return nil, mapTxError(err, "restore expense failed", "failed to restore expense")
	}

	s.notifyGroupChanged(in.GroupID)
	if pushBody != "" {
		s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
			Title: groupName,
			Body:  truncateRunes(pushBody, maxPushBodyRunes),
			URL:   expenseURL(in.GroupID, detail.ID),
			Tag:   "expense-" + detail.ID,
		})
		s.checkAndNotifyBudgetThresholds(ctx, in.GroupID, detail.ExpenseDate)
	}

	return &expenseDetailOutput{Body: detail}, nil
}
