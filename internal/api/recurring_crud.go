package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func (s *server) handleListRecurring(ctx context.Context, in *listRecurringInput) (*listRecurringOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	asOf, err := resolveAsOfDate(in.AsOf)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}

	var rulesDTO, dueDTO []RecurringRuleDTO
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		_, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		rows, err := q.ListGroupRecurringRules(ctx, group.ID)
		if err != nil {
			return err
		}
		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		rulesDTO = make([]RecurringRuleDTO, 0, len(rows))
		dueDTO = []RecurringRuleDTO{}
		for _, r := range rows {
			dto := recurringRuleToDTO(r, members.Names, asOf)
			dto.InstanceCount = counts[r.ID]
			rulesDTO = append(rulesDTO, dto)
			if dto.IsDue {
				dueDTO = append(dueDTO, dto)
			}
		}
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "list recurring rules failed", "failed to list recurring bills")
	}

	out := &listRecurringOutput{}
	out.Body.Rules = rulesDTO
	out.Body.DueSuggestions = dueDTO
	return out, nil
}

func (s *server) handleGetRecurringRule(ctx context.Context, in *getRecurringInput) (*recurringRuleDetailOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	asOf, err := resolveAsOfDate(in.AsOf)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}

	var detail RecurringRuleDetailDTO
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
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
		expRows, err := q.ListRecurringRuleExpenses(ctx, sqlc.ListRecurringRuleExpensesParams{
			GroupID:         group.ID,
			RecurringRuleID: sql.NullString{String: rule.ID, Valid: true},
		})
		if err != nil {
			return err
		}
		splitRows, err := q.ListGroupExpenseSplits(ctx, group.ID)
		if err != nil {
			return err
		}
		splitsByExp := make(map[string][]sqlc.ExpenseSplit, len(expRows))
		for _, sp := range splitRows {
			splitsByExp[sp.ExpenseID] = append(splitsByExp[sp.ExpenseID], sp)
		}
		latestSnaps, err := q.ListLatestSnapshotsForUser(ctx, sqlc.ListLatestSnapshotsForUserParams{
			GroupID: group.ID,
			UserID:  caller.ID,
		})
		if err != nil {
			return err
		}
		settledExpIDs := make(map[string]struct{}, len(latestSnaps))
		for _, sn := range latestSnaps {
			settledExpIDs[sn.ExpenseID] = struct{}{}
		}

		instances := make([]RecurringInstanceDTO, 0, len(expRows))
		for _, exp := range expRows {
			domExp := expenseModelToDomain(exp, splitsByExp[exp.ID])
			cat := strings.TrimSpace(exp.Category)
			if cat == "" {
				cat = ledger.DefaultFallbackCategory
			}
			_, isSettled := settledExpIDs[exp.ID]
			instances = append(instances, RecurringInstanceDTO{
				ID:           exp.ID,
				Payee:        exp.Payee,
				Description:  exp.Description,
				Icon:         exp.Icon,
				Category:     cat,
				ExpenseDate:  exp.ExpenseDate,
				AmountMinor:  exp.AmountMinor,
				Currency:     exp.Currency,
				PaidByUserID: exp.PaidByUserID,
				PaidByName:   members.Names[exp.PaidByUserID],
				SplitMode:    exp.SplitMode,
				UserNetMinor: ledger.ExpenseUserNet(domExp, caller.ID),
				IsSettled:    isSettled,
			})
		}

		ruleDTO := recurringRuleToDTO(rule, members.Names, asOf)
		ruleDTO.InstanceCount = len(instances)
		detail = RecurringRuleDetailDTO{
			Rule:      ruleDTO,
			Instances: instances,
			Stats:     computeRecurringStats(instances),
		}
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "get recurring rule failed", "failed to load recurring bill")
	}
	return &recurringRuleDetailOutput{Body: detail}, nil
}

func (s *server) handleUpdateRecurringRule(ctx context.Context, in *updateRecurringInput) (*recurringRuleWrappedOutput, error) {
	return s.updateRecurringRuleWithTagPatch(ctx, in, nil)
}

func (s *server) updateRecurringRuleWithTagPatch(ctx context.Context, in *updateRecurringInput, tagsPatch *tagPatch) (*recurringRuleWrappedOutput, error) {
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
			return huma.Error409Conflict("stopped recurring bills cannot be edited")
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}

		mergedPayee := rule.Payee
		if in.Body.Payee != nil {
			mergedPayee = *in.Body.Payee
		}
		mergedDesc := rule.Description
		if in.Body.Description != nil {
			mergedDesc = *in.Body.Description
		}
		payee, desc, err := validatePayeeAndDescription(mergedPayee, mergedDesc)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		amountMinor := rule.AmountMinor
		if in.Body.AmountMinor != nil {
			if *in.Body.AmountMinor <= 0 || *in.Body.AmountMinor > ledger.MaxLedgerAmountMinor {
				return huma.Error422UnprocessableEntity("amount_minor must be positive and within ledger bounds")
			}
			amountMinor = *in.Body.AmountMinor
		}

		groupCurrency := strings.TrimSpace(group.Currency)
		if groupCurrency == "" {
			groupCurrency = ledger.DefaultCurrency
		}
		currency := rule.Currency
		if in.Body.Currency != nil {
			currency, err = validateCurrencyPtr(in.Body.Currency, groupCurrency)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			if currency != groupCurrency {
				return huma.Error422UnprocessableEntity(fmt.Sprintf("recurring rule currency must match group primary currency (%s)", groupCurrency))
			}
		}

		groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
		category, err := resolvePatchedCategory(in.Body.Category, rule.Category, groupCats)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		tags := parseTagsJSON(rule.TagsJson)
		if in.Body.Tags != nil {
			tags, err = validateTags(in.Body.Tags)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		} else if tagsPatch != nil && (len(tagsPatch.add) > 0 || len(tagsPatch.remove) > 0) {
			tags, err = applyTagPatch(tags, tagsPatch, "recurring rule")
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}

		icon := rule.Icon
		if in.Body.Icon != nil {
			icon = strings.TrimSpace(*in.Body.Icon)
		}

		paidBy := rule.PaidByUserID
		if in.Body.PaidByUserID != nil {
			paidBy = strings.TrimSpace(*in.Body.PaidByUserID)
		}
		if _, ok := members.Set[paidBy]; !ok {
			return huma.Error422UnprocessableEntity("paid_by_user_id must be a group member")
		}

		existingFreq, err := ledger.ValidateRecurringFrequency(rule.Frequency)
		if err != nil {
			existingFreq = ledger.RecurringFrequencyMonthly
		}
		frequency := existingFreq
		if in.Body.Frequency != nil {
			frequency, err = ledger.ValidateRecurringFrequency(*in.Body.Frequency)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}

		nextRunDate := rule.NextRunDate
		if in.Body.NextRunDate != nil {
			nextRunDate, err = validateISODate(*in.Body.NextRunDate)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}

		var dayOfMonth int
		if in.Body.DayOfMonth != nil {
			dayOfMonth = *in.Body.DayOfMonth
			if dayOfMonth < 1 || dayOfMonth > 31 {
				return huma.Error422UnprocessableEntity("day_of_month must be between 1 and 31")
			}
		} else if isAnchoredRecurringFrequency(frequency) && !isAnchoredRecurringFrequency(existingFreq) {
			dayOfMonth, err = dayOfMonthFromISODate(nextRunDate)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		} else {
			dayOfMonth = int(rule.DayOfMonth)
			if dayOfMonth < 1 || dayOfMonth > 31 {
				dayOfMonth, err = dayOfMonthFromISODate(nextRunDate)
				if err != nil {
					return huma.Error422UnprocessableEntity(err.Error())
				}
			}
		}

		reqSplitMode := rule.SplitMode
		if in.Body.SplitMode != nil {
			reqSplitMode = strings.TrimSpace(*in.Body.SplitMode)
		}
		switch reqSplitMode {
		case "default", "equal", "exact", "percent", "shares", "personal":
		default:
			return huma.Error422UnprocessableEntity(fmt.Sprintf("invalid split_mode %q", reqSplitMode))
		}

		var ruleSplitMode string
		var ruleSplitCfg RecurringSplitConfigDTO
		if reqSplitMode == "default" {
			ruleSplitMode = "default"
			ruleSplitCfg = RecurringSplitConfigDTO{}
		} else {
			participants := in.Body.Participants
			exactMinor := in.Body.ExactMinor
			percents := in.Body.Percents
			shares := in.Body.Shares
			if reqSplitMode == rule.SplitMode {
				existingCfg := parseRecurringSplitConfigJSON(rule.SplitConfigJson)
				if participants == nil {
					participants = existingCfg.Participants
				}
				if exactMinor == nil {
					exactMinor = existingCfg.ExactMinor
				}
				if percents == nil {
					percents = existingCfg.Percents
				}
				if shares == nil {
					shares = existingCfg.Shares
				}
			}
			resolvedMode, splitRes, _, err := computeSplitsForCreate(
				group, members, amountMinor, paidBy, reqSplitMode,
				participants, exactMinor, percents, shares,
				nil, 0, 0,
			)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			ruleSplitMode, ruleSplitCfg = buildRecurringSplitConfig(
				reqSplitMode, resolvedMode, splitRes,
				participants, exactMinor, percents, shares,
			)
		}

		now := db.NowRFC3339()
		updated, err := q.UpdateRecurringRule(ctx, sqlc.UpdateRecurringRuleParams{
			Payee:           payee,
			Description:     desc,
			Icon:            icon,
			Category:        category,
			TagsJson:        marshalJSONString(tags, "[]"),
			AmountMinor:     amountMinor,
			Currency:        currency,
			PaidByUserID:    paidBy,
			SplitMode:       ruleSplitMode,
			SplitConfigJson: marshalJSONString(ruleSplitCfg, "{}"),
			Frequency:       frequency,
			DayOfMonth:      int64(dayOfMonth),
			NextRunDate:     nextRunDate,
			UpdatedAt:       now,
			ID:              rule.ID,
			GroupID:         group.ID,
		})
		if err != nil {
			return err
		}

		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		beforeDTO := recurringRuleToDTO(rule, members.Names, asOf)
		beforeDTO.InstanceCount = counts[rule.ID]
		updatedRule = recurringRuleToDTO(updated, members.Names, asOf)
		updatedRule.InstanceCount = counts[updated.ID]

		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "recurring",
			EntityID:    updated.ID,
			Action:      "recurring_updated",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s updated recurring %s", caller.Name, expenseDisplayTitle(updated.Payee, updated.Description)),
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeDTO, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(updatedRule, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "update recurring rule failed", "failed to update recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	out := &recurringRuleWrappedOutput{}
	out.Body.Rule = updatedRule
	return out, nil
}

func (s *server) handleCreateRecurring(ctx context.Context, in *createRecurringInput) (*recurringRuleOutput, error) {
	out, _, _, err := s.createRecurringWithLinks(ctx, in, nil, nil)
	return out, err
}

func (s *server) createRecurringWithLinks(ctx context.Context, in *createRecurringInput, linkExpenseIDs []string, guard expenseWindowGuard) (*recurringRuleOutput, []string, int, error) {
	_, preGroup, err := s.requireGroupMember(ctx, in.GroupID)
	if err != nil {
		return nil, nil, 0, err
	}
	var normLinkIDs []string
	if len(linkExpenseIDs) > 0 {
		normLinkIDs, err = normalizeBulkExpenseIDs(linkExpenseIDs)
		if err != nil {
			return nil, nil, 0, huma.Error422UnprocessableEntity(err.Error())
		}
	}

	payee, desc, err := validatePayeeAndDescription(in.Body.Payee, in.Body.Description)
	if err != nil {
		return nil, nil, 0, huma.Error422UnprocessableEntity(err.Error())
	}
	if in.Body.AmountMinor <= 0 || in.Body.AmountMinor > ledger.MaxLedgerAmountMinor {
		return nil, nil, 0, huma.Error422UnprocessableEntity("amount_minor must be positive and within ledger bounds")
	}
	groupCurrency := strings.TrimSpace(preGroup.Currency)
	if groupCurrency == "" {
		groupCurrency = ledger.DefaultCurrency
	}
	currency, err := validateCurrencyPtr(in.Body.Currency, groupCurrency)
	if err != nil {
		return nil, nil, 0, huma.Error422UnprocessableEntity(err.Error())
	}
	if currency != groupCurrency {
		return nil, nil, 0, huma.Error422UnprocessableEntity(fmt.Sprintf("recurring rule currency must match group primary currency (%s)", groupCurrency))
	}
	normTags, err := validateTags(in.Body.Tags)
	if err != nil {
		return nil, nil, 0, huma.Error422UnprocessableEntity(err.Error())
	}
	nextRunDate, err := validateISODate(in.Body.NextRunDate)
	if err != nil {
		return nil, nil, 0, huma.Error422UnprocessableEntity(err.Error())
	}
	frequency, err := ledger.ValidateRecurringFrequency(in.Body.Frequency)
	if err != nil {
		return nil, nil, 0, huma.Error422UnprocessableEntity(err.Error())
	}
	dayOfMonth := in.Body.DayOfMonth
	if dayOfMonth == 0 {
		dayOfMonth, err = dayOfMonthFromISODate(nextRunDate)
		if err != nil {
			return nil, nil, 0, huma.Error422UnprocessableEntity(err.Error())
		}
	}
	if dayOfMonth < 1 || dayOfMonth > 31 {
		return nil, nil, 0, huma.Error422UnprocessableEntity("day_of_month must be between 1 and 31")
	}

	reqSplitMode := strings.TrimSpace(in.Body.SplitMode)
	if reqSplitMode == "" {
		reqSplitMode = "default"
	}
	switch reqSplitMode {
	case "default", "equal", "exact", "percent", "shares", "personal":
	default:
		return nil, nil, 0, huma.Error422UnprocessableEntity(fmt.Sprintf("invalid split_mode %q", reqSplitMode))
	}

	paidBy := strings.TrimSpace(in.Body.PaidByUserID)
	icon := strings.TrimSpace(in.Body.Icon)
	asOf := time.Now().UTC().Format("2006-01-02")

	var (
		dto             RecurringRuleDTO
		linkedIDs       []string
		reassignedCount int
	)
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		txGroupCurr := strings.TrimSpace(group.Currency)
		if txGroupCurr == "" {
			txGroupCurr = ledger.DefaultCurrency
		}
		if txGroupCurr != currency {
			return huma.Error409Conflict("group currency changed while creating recurring rule; please retry")
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		if _, ok := members.Set[paidBy]; !ok {
			return huma.Error422UnprocessableEntity("paid_by_user_id must be a group member")
		}

		// Validate split parameters against current group members.
		var ruleSplitMode string
		var ruleSplitCfg RecurringSplitConfigDTO
		if reqSplitMode == "default" {
			ruleSplitMode = "default"
			ruleSplitCfg = RecurringSplitConfigDTO{}
		} else {
			resolvedMode, splitRes, _, err := computeSplitsForCreate(
				group, members, in.Body.AmountMinor, paidBy, reqSplitMode,
				in.Body.Participants, in.Body.ExactMinor, in.Body.Percents, in.Body.Shares,
				nil, 0, 0,
			)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			ruleSplitMode, ruleSplitCfg = buildRecurringSplitConfig(
				reqSplitMode, resolvedMode, splitRes,
				in.Body.Participants, in.Body.ExactMinor, in.Body.Percents, in.Body.Shares,
			)
		}

		groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
		var activeExps []sqlc.Expense
		loadActiveExps := func() ([]sqlc.Expense, error) {
			if activeExps != nil {
				return activeExps, nil
			}
			rows, listErr := q.ListGroupActiveExpenses(ctx, group.ID)
			if listErr != nil {
				return nil, listErr
			}
			activeExps = rows
			return activeExps, nil
		}

		var category string
		if strings.TrimSpace(in.Body.Category) != "" {
			resolved, catErr := ledger.ResolveCategory(in.Body.Category, groupCats)
			if catErr != nil {
				return huma.Error422UnprocessableEntity(catErr.Error())
			}
			category = resolved
		} else {
			exps, listErr := loadActiveExps()
			if listErr != nil {
				return listErr
			}
			suggestedCat, _ := ledger.SuggestCategoryFromFields(payee, desc, normTags, buildCategoryHistory(exps), groupCats)
			category = suggestedCat
		}

		now := db.NowRFC3339()
		created, err := q.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
			ID:              db.NewID(),
			GroupID:         group.ID,
			Payee:           payee,
			Description:     desc,
			Icon:            icon,
			Category:        category,
			TagsJson:        marshalJSONString(normTags, "[]"),
			AmountMinor:     in.Body.AmountMinor,
			Currency:        currency,
			PaidByUserID:    paidBy,
			SplitMode:       ruleSplitMode,
			SplitConfigJson: marshalJSONString(ruleSplitCfg, "{}"),
			Frequency:       frequency,
			DayOfMonth:      int64(dayOfMonth),
			NextRunDate:     nextRunDate,
			Active:          1,
			CreatedBy:       caller.ID,
			CreatedAt:       now,
			UpdatedAt:       now,
		})
		if err != nil {
			return err
		}

		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "recurring",
			EntityID:    created.ID,
			Action:      "recurring_created",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s set %s (%s) to repeat %s", caller.Name, expenseDisplayTitle(created.Payee, created.Description), ledger.FormatMinorCurrency(created.AmountMinor, created.Currency), frequency),
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{String: marshalJSONString(recurringRuleToDTO(created, members.Names, asOf), "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		dto = recurringRuleToDTO(created, members.Names, asOf)
		if len(normLinkIDs) > 0 {
			linkedIDs, reassignedCount, err = attachExpensesToRuleTx(ctx, q, caller, group, created, normLinkIDs, guard, now)
			if err != nil {
				return err
			}
			counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
			if err != nil {
				return err
			}
			dto.InstanceCount = counts[created.ID]
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) {
			return nil, nil, 0, err
		}
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, nil, 0, err
		}
		log.Printf("create recurring rule failed: %v", err)
		return nil, nil, 0, huma.Error500InternalServerError("failed to create recurring bill")
	}

	s.notifyGroupChanged(in.GroupID)
	return &recurringRuleOutput{Body: dto}, linkedIDs, reassignedCount, nil
}
