package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
)

func (s *server) handleConfirmRecurring(ctx context.Context, in *confirmRecurringInput) (*confirmRecurringOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	expectedRunDate, err := validateISODate(in.Body.ExpectedRunDate)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("expected_run_date is required: " + err.Error())
	}
	if in.Body.AmountMinor != nil {
		if *in.Body.AmountMinor <= 0 || *in.Body.AmountMinor > ledger.MaxLedgerAmountMinor {
			return nil, huma.Error422UnprocessableEntity("amount_minor must be positive and within ledger bounds")
		}
	}
	overrideDate := ""
	if in.Body.ExpenseDate != nil {
		parsed, err := validateISODate(*in.Body.ExpenseDate)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		overrideDate = parsed
	}
	overridePaidBy := ""
	if in.Body.PaidByUserID != nil {
		trimmed := strings.TrimSpace(*in.Body.PaidByUserID)
		if trimmed == "" {
			return nil, huma.Error422UnprocessableEntity("paid_by_user_id must not be empty")
		}
		overridePaidBy = trimmed
	}
	note := strings.TrimSpace(in.Body.Note)
	asOf := time.Now().UTC().Format("2006-01-02")

	var (
		expenseDetail ExpenseDetailDTO
		updatedRule   RecurringRuleDTO
		actorID       string
		groupName     string
		pushBody      string
	)
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		groupName = group.Name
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
		if rule.Active != 1 {
			return huma.Error409Conflict("recurring bill is no longer active")
		}
		if expectedRunDate != rule.NextRunDate {
			return huma.Error409Conflict(fmt.Sprintf("recurring bill for %s was already confirmed or skipped (next due %s)", expectedRunDate, rule.NextRunDate))
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}

		effectiveAmount := rule.AmountMinor
		if in.Body.AmountMinor != nil {
			effectiveAmount = *in.Body.AmountMinor
		}
		effectiveDate := rule.NextRunDate
		if overrideDate != "" {
			effectiveDate = overrideDate
		}
		effectivePaidBy := rule.PaidByUserID
		if overridePaidBy != "" {
			effectivePaidBy = overridePaidBy
		}
		if _, ok := members.Set[effectivePaidBy]; !ok {
			return huma.Error422UnprocessableEntity("paid_by_user_id must be a group member")
		}

		nextRunDate, err := ledger.AdvanceRecurringCadenceDate(rule.NextRunDate, int(rule.DayOfMonth), recurringRuleCadence(rule))
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		mode, splitRes, err := computeSplitsForRecurringConfirm(group, members, rule, effectiveAmount, effectivePaidBy)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		now := db.NowRFC3339()
		advanced, err := q.AdvanceRecurringRuleNextRun(ctx, sqlc.AdvanceRecurringRuleNextRunParams{
			NewNextRunDate:      nextRunDate,
			UpdatedAt:           now,
			ID:                  rule.ID,
			GroupID:             group.ID,
			ExpectedNextRunDate: rule.NextRunDate,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("recurring bill was already confirmed or skipped")
			}
			return err
		}

		expID := db.NewID()
		tags := parseTagsJSON(rule.TagsJson)
		ruleCategory := strings.TrimSpace(rule.Category)
		if ruleCategory == "" {
			ruleCategory = ledger.DefaultFallbackCategory
		}
		if _, err := q.CreateExpense(ctx, sqlc.CreateExpenseParams{
			ID:                expID,
			GroupID:           group.ID,
			Payee:             rule.Payee,
			Description:       rule.Description,
			Icon:              rule.Icon,
			Category:          ruleCategory,
			TagsJson:          rule.TagsJson,
			MetadataJson:      "{}",
			ExpenseDate:       effectiveDate,
			AmountMinor:       splitRes.TotalMinor,
			Currency:          rule.Currency,
			PaidByUserID:      effectivePaidBy,
			SplitMode:         mode,
			TaxMinor:          0,
			TipMinor:          0,
			ReceiptUri:        sql.NullString{},
			ImportFingerprint: nullableFingerprint(effectiveDate, splitRes.TotalMinor, expenseMatchKey(rule.Payee, rule.Description)),
			RecurringRuleID:   sql.NullString{String: rule.ID, Valid: true},
			DeletedAt:         sql.NullString{},
			CreatedBy:         caller.ID,
			CreatedAt:         now,
			UpdatedAt:         now,
		}); err != nil {
			return err
		}

		for _, sh := range splitRes.Shares {
			if err := q.InsertExpenseSplit(ctx, sqlc.InsertExpenseSplitParams{
				ID:         db.NewID(),
				ExpenseID:  expID,
				UserID:     sh.UserID,
				OwedMinor:  sh.OwedMinor,
				ShareValue: sh.ShareValue,
			}); err != nil {
				return err
			}
		}

		auditAfter := expenseAuditState{
			Payee:        rule.Payee,
			Description:  rule.Description,
			Icon:         rule.Icon,
			ExpenseDate:  effectiveDate,
			AmountMinor:  splitRes.TotalMinor,
			PaidByUserID: effectivePaidBy,
			SplitMode:    mode,
			Splits:       splitRes.OwedByUser,
			Category:     ruleCategory,
			Tags:         tags,
		}
		summary := fmt.Sprintf("%s confirmed recurring %s (%s)", caller.Name, expenseDisplayTitle(rule.Payee, rule.Description), ledger.FormatMinorCurrency(splitRes.TotalMinor, rule.Currency))
		pushBody = summary
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    expID,
			Action:      "created",
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{String: marshalJSONString(auditAfter, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		if note != "" {
			cNow := db.NowRFC3339()
			if _, err := q.CreateExpenseComment(ctx, sqlc.CreateExpenseCommentParams{
				ID:        db.NewID(),
				ExpenseID: expID,
				UserID:    caller.ID,
				Body:      note,
				CreatedAt: cNow,
			}); err != nil {
				return err
			}
			if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
				ID:          db.NewID(),
				GroupID:     group.ID,
				EntityType:  "expense",
				EntityID:    expID,
				Action:      "comment",
				ActorUserID: caller.ID,
				Summary:     note,
				BeforeJson:  sql.NullString{},
				AfterJson:   sql.NullString{},
				CreatedAt:   cNow,
			}); err != nil {
				return err
			}
		}

		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		expenseDetail, err = s.loadExpenseDetailTx(ctx, q, group.ID, expID, caller.ID)
		if err != nil {
			return err
		}
		updatedRule = recurringRuleToDTO(advanced, members.Names, asOf)
		updatedRule.InstanceCount = counts[advanced.ID]
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "confirm recurring rule failed", "failed to confirm recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
		Title: groupName,
		Body:  pushBody,
		URL:   expenseURL(in.GroupID, expenseDetail.ID),
		Tag:   "recurring-" + updatedRule.ID,
	})
	s.checkAndNotifyBudgetThresholds(ctx, in.GroupID, expenseDetail.ExpenseDate)

	out := &confirmRecurringOutput{}
	out.Body.Expense = expenseDetail
	out.Body.Rule = updatedRule
	return out, nil
}

func (s *server) handleSkipRecurring(ctx context.Context, in *skipRecurringInput) (*recurringRuleWrappedOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	expectedRunDate, err := validateISODate(in.Body.ExpectedRunDate)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("expected_run_date is required: " + err.Error())
	}
	asOf := time.Now().UTC().Format("2006-01-02")

	var updatedRule RecurringRuleDTO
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
		if rule.Active != 1 {
			return huma.Error409Conflict("recurring bill is no longer active")
		}
		if expectedRunDate != rule.NextRunDate {
			return huma.Error409Conflict(fmt.Sprintf("recurring bill for %s was already confirmed or skipped (next due %s)", expectedRunDate, rule.NextRunDate))
		}

		nextRunDate, err := ledger.AdvanceRecurringCadenceDate(rule.NextRunDate, int(rule.DayOfMonth), recurringRuleCadence(rule))
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}
		now := db.NowRFC3339()
		advanced, err := q.AdvanceRecurringRuleNextRun(ctx, sqlc.AdvanceRecurringRuleNextRunParams{
			NewNextRunDate:      nextRunDate,
			UpdatedAt:           now,
			ID:                  rule.ID,
			GroupID:             group.ID,
			ExpectedNextRunDate: rule.NextRunDate,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("recurring bill was already confirmed or skipped")
			}
			return err
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		beforeRule := recurringRuleToDTO(rule, members.Names, asOf)
		beforeRule.InstanceCount = counts[rule.ID]
		updatedRule = recurringRuleToDTO(advanced, members.Names, asOf)
		updatedRule.InstanceCount = counts[advanced.ID]
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "recurring",
			EntityID:    advanced.ID,
			Action:      "recurring_skipped",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s skipped recurring %s for %s", caller.Name, expenseDisplayTitle(advanced.Payee, advanced.Description), rule.NextRunDate),
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeRule, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(updatedRule, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "skip recurring rule failed", "failed to skip recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	out := &recurringRuleWrappedOutput{}
	out.Body.Rule = updatedRule
	return out, nil
}

func (s *server) handleStopRecurring(ctx context.Context, in *recurringPathInput) (*recurringRuleWrappedOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	asOf := time.Now().UTC().Format("2006-01-02")

	var updatedRule RecurringRuleDTO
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
		if rule.Active != 1 {
			return huma.Error409Conflict("recurring bill is already stopped")
		}
		now := db.NowRFC3339()
		stopped, err := q.DeactivateRecurringRule(ctx, sqlc.DeactivateRecurringRuleParams{
			UpdatedAt: now,
			ID:        rule.ID,
			GroupID:   group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("recurring bill is already stopped")
			}
			return err
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		beforeRule := recurringRuleToDTO(rule, members.Names, asOf)
		beforeRule.InstanceCount = counts[rule.ID]
		updatedRule = recurringRuleToDTO(stopped, members.Names, asOf)
		updatedRule.InstanceCount = counts[stopped.ID]
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "recurring",
			EntityID:    stopped.ID,
			Action:      "recurring_stopped",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s stopped %s repeat for %s", caller.Name, recurringRuleCadence(stopped).ActivityPhrase(), expenseDisplayTitle(stopped.Payee, stopped.Description)),
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeRule, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(updatedRule, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "stop recurring rule failed", "failed to stop recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	out := &recurringRuleWrappedOutput{}
	out.Body.Rule = updatedRule
	return out, nil
}

func (s *server) handleResumeRecurring(ctx context.Context, in *resumeRecurringInput) (*recurringRuleWrappedOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	explicitNextRunDate := ""
	if trimmed := strings.TrimSpace(in.Body.NextRunDate); trimmed != "" {
		parsed, err := validateISODate(trimmed)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity("next_run_date is invalid: " + err.Error())
		}
		explicitNextRunDate = parsed
	}
	if in.Body.DayOfMonth < 0 || in.Body.DayOfMonth > 31 {
		return nil, huma.Error422UnprocessableEntity("day_of_month must be between 1 and 31")
	}
	if in.Body.AmountMinor != nil {
		if *in.Body.AmountMinor <= 0 || *in.Body.AmountMinor > ledger.MaxLedgerAmountMinor {
			return nil, huma.Error422UnprocessableEntity("amount_minor must be positive and within ledger bounds")
		}
	}
	asOf := time.Now().UTC().Format("2006-01-02")

	var updatedRule RecurringRuleDTO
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
		if rule.Active == 1 {
			return huma.Error409Conflict("recurring bill is already active")
		}

		cadence := recurringRuleCadence(rule)

		nextRunDate := explicitNextRunDate
		if nextRunDate == "" {
			nextRunDate, err = ledger.NextUpcomingRecurringCadenceDate(rule.NextRunDate, int(rule.DayOfMonth), cadence, asOf)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}

		dayOfMonth := int(rule.DayOfMonth)
		if in.Body.DayOfMonth > 0 {
			dayOfMonth = in.Body.DayOfMonth
		} else if explicitNextRunDate != "" && cadence.IsDayOfMonthAnchored() {
			dayOfMonth, err = dayOfMonthFromISODate(explicitNextRunDate)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		} else if dayOfMonth < 1 || dayOfMonth > 31 {
			dayOfMonth, err = dayOfMonthFromISODate(nextRunDate)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}

		amountMinor := rule.AmountMinor
		if in.Body.AmountMinor != nil {
			if rule.SplitMode == string(ledger.SplitExact) && *in.Body.AmountMinor != rule.AmountMinor {
				return huma.Error422UnprocessableEntity("cannot change amount_minor when resuming an exact-split recurring bill; resume first and update exact split shares via Edit Rule")
			}
			amountMinor = *in.Body.AmountMinor
		}

		now := db.NowRFC3339()
		resumed, err := q.ReactivateRecurringRule(ctx, sqlc.ReactivateRecurringRuleParams{
			NextRunDate: nextRunDate,
			DayOfMonth:  int64(dayOfMonth),
			AmountMinor: amountMinor,
			UpdatedAt:   now,
			ID:          rule.ID,
			GroupID:     group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("recurring bill is already active")
			}
			return err
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		beforeRule := recurringRuleToDTO(rule, members.Names, asOf)
		beforeRule.InstanceCount = counts[rule.ID]
		updatedRule = recurringRuleToDTO(resumed, members.Names, asOf)
		updatedRule.InstanceCount = counts[resumed.ID]
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "recurring",
			EntityID:    resumed.ID,
			Action:      "recurring_resumed",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s resumed %s repeat for %s", caller.Name, recurringRuleCadence(resumed).ActivityPhrase(), expenseDisplayTitle(resumed.Payee, resumed.Description)),
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeRule, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(updatedRule, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "resume recurring rule failed", "failed to resume recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	out := &recurringRuleWrappedOutput{}
	out.Body.Rule = updatedRule
	return out, nil
}
