package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

const (
	maxLinkableExpenses        = 50
	maxBulkLinkExpenses        = 200
	maxBulkLinkExpenseIDLength = 128
)

func tokenizeMatchText(s string) map[string]struct{} {
	fields := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	tokens := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		if len(f) >= 3 {
			tokens[f] = struct{}{}
		}
	}
	return tokens
}

func scoreLinkableExpenseMatch(rulePayee, ruleDesc, expPayee, expDesc string) int {
	rPayee := strings.ToLower(strings.TrimSpace(rulePayee))
	rTitle := strings.ToLower(strings.TrimSpace(expenseDisplayTitle(rulePayee, ruleDesc)))
	ePayee := strings.ToLower(strings.TrimSpace(expPayee))
	eTitle := strings.ToLower(strings.TrimSpace(expenseDisplayTitle(expPayee, expDesc)))

	if (rPayee != "" && rPayee == ePayee) || (rTitle != "" && rTitle == eTitle) {
		return 3
	}
	if (rPayee != "" && ePayee != "" && (strings.Contains(ePayee, rPayee) || strings.Contains(rPayee, ePayee))) ||
		(rTitle != "" && eTitle != "" && (strings.Contains(eTitle, rTitle) || strings.Contains(rTitle, eTitle))) ||
		(rPayee != "" && eTitle != "" && strings.Contains(eTitle, rPayee)) ||
		(ePayee != "" && rTitle != "" && strings.Contains(rTitle, ePayee)) {
		return 2
	}
	rTokens := tokenizeMatchText(rulePayee + " " + ruleDesc)
	eTokens := tokenizeMatchText(expPayee + " " + expDesc)
	for tok := range rTokens {
		if _, ok := eTokens[tok]; ok {
			return 1
		}
	}
	return 0
}

func (s *server) handleListLinkableExpenses(ctx context.Context, in *listLinkableExpensesInput) (*listLinkableExpensesOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	qLower := strings.ToLower(strings.TrimSpace(in.Query))

	var (
		items      []LinkableExpenseDTO
		totalCount int
	)
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		_, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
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
		rules, err := q.ListGroupRecurringRules(ctx, group.ID)
		if err != nil {
			return err
		}
		ruleTitles := make(map[string]string, len(rules))
		for _, r := range rules {
			ruleTitles[r.ID] = expenseDisplayTitle(r.Payee, r.Description)
		}
		exps, err := q.ListGroupActiveExpenses(ctx, group.ID)
		if err != nil {
			return err
		}
		type scoredCandidate struct {
			dto           LinkableExpenseDTO
			score         int
			alreadyLinked bool
			origIndex     int
		}
		candidates := make([]scoredCandidate, 0, len(exps))
		for i, exp := range exps {
			if exp.RecurringRuleID.Valid && exp.RecurringRuleID.String == rule.ID {
				continue
			}
			if qLower != "" {
				amtFormatted := ledger.FormatMinorCurrency(exp.AmountMinor, exp.Currency)
				amtDecimal := formatDecimalMinor(exp.AmountMinor, exp.Currency)
				if !matchesQueryFilter(qLower, exp.Payee, exp.Description, exp.ExpenseDate, amtFormatted, amtDecimal) {
					continue
				}
			}
			cat := strings.TrimSpace(exp.Category)
			if cat == "" {
				cat = ledger.DefaultFallbackCategory
			}
			var curRuleID, curRuleTitle string
			if exp.RecurringRuleID.Valid && exp.RecurringRuleID.String != "" {
				curRuleID = exp.RecurringRuleID.String
				curRuleTitle = ruleTitles[curRuleID]
			}
			candidates = append(candidates, scoredCandidate{
				dto: LinkableExpenseDTO{
					ID:                        exp.ID,
					Payee:                     exp.Payee,
					Description:               exp.Description,
					Icon:                      exp.Icon,
					Category:                  cat,
					ExpenseDate:               exp.ExpenseDate,
					AmountMinor:               exp.AmountMinor,
					Currency:                  exp.Currency,
					PaidByUserID:              exp.PaidByUserID,
					PaidByName:                members.Names[exp.PaidByUserID],
					CurrentRecurringRuleID:    curRuleID,
					CurrentRecurringRuleTitle: curRuleTitle,
				},
				score:         scoreLinkableExpenseMatch(rule.Payee, rule.Description, exp.Payee, exp.Description),
				alreadyLinked: curRuleID != "",
				origIndex:     i,
			})
		}
		slices.SortFunc(candidates, func(a, b scoredCandidate) int {
			if a.score != b.score {
				return b.score - a.score
			}
			if a.alreadyLinked != b.alreadyLinked {
				if a.alreadyLinked {
					return 1
				}
				return -1
			}
			return a.origIndex - b.origIndex
		})
		totalCount = len(candidates)
		limit := min(totalCount, maxLinkableExpenses)
		items = make([]LinkableExpenseDTO, 0, limit)
		for _, c := range candidates[:limit] {
			items = append(items, c.dto)
		}
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "list linkable recurring expenses failed", "failed to list linkable expenses")
	}
	hasMore := totalCount > maxLinkableExpenses
	out := &listLinkableExpensesOutput{}
	out.Body.Expenses = items
	out.Body.HasMore = hasMore
	out.Body.Truncated = hasMore
	out.Body.TotalCount = totalCount
	return out, nil
}

func (s *server) handleAttachExpenseToRecurring(ctx context.Context, in *attachExpenseToRecurringInput) (*recurringExpenseLinkOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	expenseID := strings.TrimSpace(in.Body.ExpenseID)
	if expenseID == "" {
		return nil, huma.Error422UnprocessableEntity("expense_id is required")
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
			ID:      expenseID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		if exp.DeletedAt.Valid {
			return huma.Error409Conflict("cannot link a deleted expense to a recurring bill")
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}

		// Idempotent re-attach: return 200 OK without duplicating activity logs.
		if exp.RecurringRuleID.Valid && exp.RecurringRuleID.String == rule.ID {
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
		}

		prevRuleID := ""
		prevRuleTitle := ""
		if exp.RecurringRuleID.Valid && exp.RecurringRuleID.String != "" {
			prevRuleID = exp.RecurringRuleID.String
			if prevRule, getErr := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
				ID:      prevRuleID,
				GroupID: group.ID,
			}); getErr == nil {
				prevRuleTitle = expenseDisplayTitle(prevRule.Payee, prevRule.Description)
			}
		}

		now := db.NowRFC3339()
		if _, err := q.SetExpenseRecurringRule(ctx, sqlc.SetExpenseRecurringRuleParams{
			RecurringRuleID: sql.NullString{String: rule.ID, Valid: true},
			UpdatedAt:       now,
			ID:              exp.ID,
			GroupID:         group.ID,
		}); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("cannot link a deleted expense to a recurring bill")
			}
			return err
		}

		ruleTitle := expenseDisplayTitle(rule.Payee, rule.Description)
		beforeAudit := recurringLinkAuditState{
			ExpenseID:          exp.ID,
			RecurringRuleID:    prevRuleID,
			RecurringRuleTitle: prevRuleTitle,
		}
		afterAudit := recurringLinkAuditState{
			ExpenseID:             exp.ID,
			RecurringRuleID:       rule.ID,
			RecurringRuleTitle:    ruleTitle,
			PreviousRecurringRule: prevRuleID,
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    exp.ID,
			Action:      "recurring_linked",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s linked %s to recurring %s", caller.Name, expenseDisplayTitle(exp.Payee, exp.Description), ruleTitle),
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
		return nil, mapTxError(err, "attach expense to recurring rule failed", "failed to link expense to recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	out := &recurringExpenseLinkOutput{}
	out.Body.Expense = expenseDetail
	out.Body.Rule = ruleDTO
	return out, nil
}

func normalizeBulkExpenseIDs(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, errors.New("expense_ids must contain at least one expense ID")
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, id := range raw {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			return nil, errors.New("expense_ids must not contain empty values")
		}
		if len(trimmed) > maxBulkLinkExpenseIDLength {
			return nil, fmt.Errorf("expense_ids entries cannot exceed %d characters", maxBulkLinkExpenseIDLength)
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		return nil, errors.New("expense_ids must contain at least one expense ID")
	}
	if len(out) > maxBulkLinkExpenses {
		return nil, fmt.Errorf("expense_ids cannot exceed %d items per request", maxBulkLinkExpenses)
	}
	return out, nil
}

func attachExpensesToRuleTx(
	ctx context.Context,
	q *sqlc.Queries,
	caller *sqlc.User,
	group sqlc.Group,
	rule sqlc.RecurringRule,
	expenseIDs []string,
	guard expenseWindowGuard,
	now string,
) (linkedIDs []string, reassignedCount int, err error) {
	rules, err := q.ListGroupRecurringRules(ctx, group.ID)
	if err != nil {
		return nil, 0, err
	}
	ruleTitles := make(map[string]string, len(rules))
	for _, r := range rules {
		ruleTitles[r.ID] = expenseDisplayTitle(r.Payee, r.Description)
	}

	// Validate every requested expense exists in this group, passes any window guard,
	// and is non-deleted before mutating.
	type pendingLink struct {
		exp           sqlc.Expense
		prevRuleID    string
		prevRuleTitle string
	}
	pending := make([]pendingLink, 0, len(expenseIDs))
	for _, expID := range expenseIDs {
		exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      expID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, 0, huma.Error404NotFound("one or more expenses were not found")
			}
			return nil, 0, err
		}
		if guard != nil {
			spRows, spErr := q.ListExpenseSplits(ctx, exp.ID)
			if spErr != nil {
				return nil, 0, spErr
			}
			if err := guard(ctx, q, caller, group, exp, spRows); err != nil {
				return nil, 0, err
			}
		}
		if exp.DeletedAt.Valid {
			return nil, 0, huma.Error409Conflict("cannot link a deleted expense to a recurring bill")
		}
		if exp.RecurringRuleID.Valid && exp.RecurringRuleID.String == rule.ID {
			continue
		}
		var prevRuleID, prevRuleTitle string
		if exp.RecurringRuleID.Valid && exp.RecurringRuleID.String != "" {
			prevRuleID = exp.RecurringRuleID.String
			prevRuleTitle = ruleTitles[prevRuleID]
		}
		pending = append(pending, pendingLink{
			exp:           exp,
			prevRuleID:    prevRuleID,
			prevRuleTitle: prevRuleTitle,
		})
	}

	linkedIDs = make([]string, 0, len(pending))
	bulkItems := make([]recurringBulkLinkItem, 0, len(pending))
	reassignedCount = 0
	for _, p := range pending {
		if _, err := q.SetExpenseRecurringRule(ctx, sqlc.SetExpenseRecurringRuleParams{
			RecurringRuleID: sql.NullString{String: rule.ID, Valid: true},
			UpdatedAt:       now,
			ID:              p.exp.ID,
			GroupID:         group.ID,
		}); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, 0, huma.Error409Conflict("cannot link a deleted expense to a recurring bill")
			}
			return nil, 0, err
		}
		linkedIDs = append(linkedIDs, p.exp.ID)
		if p.prevRuleID != "" {
			reassignedCount++
		}
		bulkItems = append(bulkItems, recurringBulkLinkItem{
			ExpenseID:                  p.exp.ID,
			Title:                      expenseDisplayTitle(p.exp.Payee, p.exp.Description),
			ExpenseDate:                p.exp.ExpenseDate,
			AmountMinor:                p.exp.AmountMinor,
			Currency:                   p.exp.Currency,
			PreviousRecurringRuleID:    p.prevRuleID,
			PreviousRecurringRuleTitle: p.prevRuleTitle,
		})
	}

	ruleTitle := expenseDisplayTitle(rule.Payee, rule.Description)
	switch len(pending) {
	case 0:
		// Idempotent no-op: do not emit duplicate activity log rows.
	case 1:
		p := pending[0]
		beforeAudit := recurringLinkAuditState{
			ExpenseID:          p.exp.ID,
			RecurringRuleID:    p.prevRuleID,
			RecurringRuleTitle: p.prevRuleTitle,
		}
		afterAudit := recurringLinkAuditState{
			ExpenseID:             p.exp.ID,
			RecurringRuleID:       rule.ID,
			RecurringRuleTitle:    ruleTitle,
			PreviousRecurringRule: p.prevRuleID,
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    p.exp.ID,
			Action:      "recurring_linked",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s linked %s to recurring %s", caller.Name, expenseDisplayTitle(p.exp.Payee, p.exp.Description), ruleTitle),
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeAudit, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(afterAudit, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return nil, 0, err
		}
	default:
		batchAudit := recurringBulkLinkAuditState{
			RecurringRuleID:    rule.ID,
			RecurringRuleTitle: ruleTitle,
			Count:              len(pending),
			ReassignedCount:    reassignedCount,
			Expenses:           bulkItems,
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "recurring",
			EntityID:    rule.ID,
			Action:      "recurring_linked",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s linked %d expenses to %s", caller.Name, len(pending), ruleTitle),
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{String: marshalJSONString(batchAudit, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return nil, 0, err
		}
	}

	return linkedIDs, reassignedCount, nil
}

func (s *server) handleBulkAttachExpensesToRecurring(ctx context.Context, in *bulkAttachExpensesToRecurringInput) (*bulkAttachExpensesToRecurringOutput, error) {
	return s.bulkAttachExpensesToRecurringWithGuard(ctx, in, nil)
}

func (s *server) bulkAttachExpensesToRecurringWithGuard(ctx context.Context, in *bulkAttachExpensesToRecurringInput, guard expenseWindowGuard) (*bulkAttachExpensesToRecurringOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	expenseIDs, err := normalizeBulkExpenseIDs(in.Body.ExpenseIDs)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	asOf := time.Now().UTC().Format("2006-01-02")

	var (
		ruleDTO         RecurringRuleDTO
		linkedIDs       []string
		reassignedCount int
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

		now := db.NowRFC3339()
		linkedIDs, reassignedCount, err = attachExpensesToRuleTx(ctx, q, caller, group, rule, expenseIDs, guard, now)
		if err != nil {
			return err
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
		log.Printf("bulk attach expenses to recurring rule failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to link expenses to recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	out := &bulkAttachExpensesToRecurringOutput{}
	out.Body.Rule = ruleDTO
	out.Body.LinkedCount = len(linkedIDs)
	out.Body.ReassignedCount = reassignedCount
	out.Body.LinkedIDs = linkedIDs
	return out, nil
}
