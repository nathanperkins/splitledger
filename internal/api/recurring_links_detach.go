package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func (s *server) handleDetachExpenseFromRecurring(ctx context.Context, in *detachExpenseFromRecurringInput) (*recurringExpenseLinkOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	asOf := time.Now().UTC().Format("2006-01-02")

	var (
		expenseDetail ExpenseDetailDTO
		ruleDTO       RecurringRuleDTO
	)
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
			ID:      in.RuleID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("recurring bill not found")
			}
			return err
		}
		exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      in.ExpenseID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		if exp.DeletedAt.Valid {
			return huma.Error409Conflict("cannot unlink a deleted expense")
		}
		if !exp.RecurringRuleID.Valid || exp.RecurringRuleID.String != rule.ID {
			return huma.Error409Conflict("expense is not linked to this recurring bill")
		}

		now := db.NowRFC3339()
		if _, err := q.SetExpenseRecurringRule(ctx, sqlc.SetExpenseRecurringRuleParams{
			RecurringRuleID: sql.NullString{},
			UpdatedAt:       now,
			ID:              exp.ID,
			GroupID:         group.ID,
		}); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("cannot unlink a deleted expense")
			}
			return err
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		ruleTitle := expenseDisplayTitle(rule.Payee, rule.Description)
		beforeAudit := recurringLinkAuditState{
			ExpenseID:          exp.ID,
			RecurringRuleID:    rule.ID,
			RecurringRuleTitle: ruleTitle,
		}
		afterAudit := recurringLinkAuditState{
			ExpenseID:             exp.ID,
			PreviousRecurringRule: rule.ID,
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    exp.ID,
			Action:      "recurring_unlinked",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s unlinked %s from recurring %s", caller.Name, expenseDisplayTitle(exp.Payee, exp.Description), ruleTitle),
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeAudit, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(afterAudit, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		expenseDetail, err = s.loadExpenseDetailTx(ctx, q, group.ID, exp.ID, caller.ID)
		if err != nil {
			return err
		}
		ruleDTO = recurringRuleToDTO(rule, members.Names, asOf)
		ruleDTO.InstanceCount = counts[rule.ID]
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "detach expense from recurring rule failed", "failed to unlink expense from recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	out := &recurringExpenseLinkOutput{}
	out.Body.Expense = expenseDetail
	out.Body.Rule = ruleDTO
	return out, nil
}

func (s *server) handleBulkDetachExpensesFromRecurring(ctx context.Context, in *bulkDetachExpensesFromRecurringInput) (*bulkDetachExpensesFromRecurringOutput, error) {
	return s.bulkDetachExpensesFromRecurringWithGuard(ctx, in, nil)
}

func (s *server) bulkDetachExpensesFromRecurringWithGuard(ctx context.Context, in *bulkDetachExpensesFromRecurringInput, guard expenseWindowGuard) (*bulkDetachExpensesFromRecurringOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	expenseIDs, err := normalizeBulkExpenseIDs(in.Body.ExpenseIDs)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	asOf := time.Now().UTC().Format("2006-01-02")

	var (
		ruleDTO     RecurringRuleDTO
		unlinkedIDs []string
	)
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
			ID:      in.RuleID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("recurring bill not found")
			}
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}

		// Validate every requested expense exists in this group, passes any window guard,
		// and is non-deleted before mutating.
		// Expenses already unlinked or linked to a different rule are ignored as idempotent no-ops.
		pending := make([]sqlc.Expense, 0, len(expenseIDs))
		for _, expID := range expenseIDs {
			exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
				ID:      expID,
				GroupID: group.ID,
			})
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return huma.Error404NotFound("one or more expenses were not found")
				}
				return err
			}
			if guard != nil {
				spRows, spErr := q.ListExpenseSplits(ctx, exp.ID)
				if spErr != nil {
					return spErr
				}
				if err := guard(ctx, q, caller, group, exp, spRows); err != nil {
					return err
				}
			}
			if exp.DeletedAt.Valid {
				return huma.Error409Conflict("cannot unlink a deleted expense")
			}
			if !exp.RecurringRuleID.Valid || exp.RecurringRuleID.String != rule.ID {
				continue
			}
			pending = append(pending, exp)
		}

		now := db.NowRFC3339()
		unlinkedIDs = make([]string, 0, len(pending))
		bulkItems := make([]recurringBulkLinkItem, 0, len(pending))
		for _, exp := range pending {
			if _, err := q.SetExpenseRecurringRule(ctx, sqlc.SetExpenseRecurringRuleParams{
				RecurringRuleID: sql.NullString{},
				UpdatedAt:       now,
				ID:              exp.ID,
				GroupID:         group.ID,
			}); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return huma.Error409Conflict("cannot unlink a deleted expense")
				}
				return err
			}
			unlinkedIDs = append(unlinkedIDs, exp.ID)
			bulkItems = append(bulkItems, recurringBulkLinkItem{
				ExpenseID:   exp.ID,
				Title:       expenseDisplayTitle(exp.Payee, exp.Description),
				ExpenseDate: exp.ExpenseDate,
				AmountMinor: exp.AmountMinor,
				Currency:    exp.Currency,
			})
		}

		ruleTitle := expenseDisplayTitle(rule.Payee, rule.Description)
		switch len(pending) {
		case 0:
			// Idempotent no-op: do not emit duplicate activity log rows.
		case 1:
			exp := pending[0]
			beforeAudit := recurringLinkAuditState{
				ExpenseID:          exp.ID,
				RecurringRuleID:    rule.ID,
				RecurringRuleTitle: ruleTitle,
			}
			afterAudit := recurringLinkAuditState{
				ExpenseID:             exp.ID,
				PreviousRecurringRule: rule.ID,
			}
			if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
				ID:          db.NewID(),
				GroupID:     group.ID,
				EntityType:  "expense",
				EntityID:    exp.ID,
				Action:      "recurring_unlinked",
				ActorUserID: caller.ID,
				Summary:     fmt.Sprintf("%s unlinked %s from recurring %s", caller.Name, expenseDisplayTitle(exp.Payee, exp.Description), ruleTitle),
				BeforeJson:  sql.NullString{String: marshalJSONString(beforeAudit, "{}"), Valid: true},
				AfterJson:   sql.NullString{String: marshalJSONString(afterAudit, "{}"), Valid: true},
				CreatedAt:   now,
			}); err != nil {
				return err
			}
		default:
			batchAudit := recurringBulkLinkAuditState{
				RecurringRuleID:    rule.ID,
				RecurringRuleTitle: ruleTitle,
				Count:              len(pending),
				Expenses:           bulkItems,
			}
			if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
				ID:          db.NewID(),
				GroupID:     group.ID,
				EntityType:  "recurring",
				EntityID:    rule.ID,
				Action:      "recurring_unlinked",
				ActorUserID: caller.ID,
				Summary:     fmt.Sprintf("%s unlinked %d expenses from %s", caller.Name, len(pending), ruleTitle),
				BeforeJson:  sql.NullString{},
				AfterJson:   sql.NullString{String: marshalJSONString(batchAudit, "{}"), Valid: true},
				CreatedAt:   now,
			}); err != nil {
				return err
			}
		}

		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		ruleDTO = recurringRuleToDTO(rule, members.Names, asOf)
		ruleDTO.InstanceCount = counts[rule.ID]
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) {
			return nil, err
		}
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("bulk detach expenses from recurring rule failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to unlink expenses from recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	out := &bulkDetachExpensesFromRecurringOutput{}
	out.Body.Rule = ruleDTO
	out.Body.UnlinkedCount = len(unlinkedIDs)
	out.Body.UnlinkedIDs = unlinkedIDs
	return out, nil
}
