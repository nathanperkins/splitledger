package bdd_test

import (
	"fmt"
	"net/http"
	"time"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func registerExpenseDuplicateSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	ctx.Step(`^"([^"]*)" checks for duplicates on "([^"]*)" dated "([^"]*)" for "([^"]*)"$`, sc.whenCheckDuplicates)
	ctx.Step(`^the duplicate check warns that "([^"]*)" is a possible duplicate$`, sc.thenDuplicateCheckWarns)
	ctx.Step(`^the duplicate check warns that "([^"]*)" matches with reason "([^"]*)" and label "([^"]*)"$`, sc.thenDuplicateCheckWarnsWithReason)
	ctx.Step(`^"([^"]*)" confirms and saves "([^"]*)" on "([^"]*)" for "([^"]*)"$`, sc.whenConfirmAndSaveExpense)
	ctx.Step(`^both "([^"]*)" and "([^"]*)" exist in "([^"]*)"$`, sc.thenBothExpensesExistInGroup)
}

func (sc *scenarioContext) whenCheckDuplicates(actorName, desc, dateStr, amount string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amount)
	if err != nil {
		return err
	}
	var res api.CheckDuplicatesResponse
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/check-duplicates", sc.activeGroup), map[string]any{
		"description":  desc,
		"expense_date": dateStr,
		"amount_minor": amt,
	}, actor.ID, &res)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("check-duplicates failed (%d): %s", code, string(body))
	}
	sc.lastDupCheck = &res
	sc.lastDupCheckAmount = amt
	sc.lastDupCheckDate = dateStr
	return nil
}

func (sc *scenarioContext) thenDuplicateCheckWarns(expectedDesc string) error {
	if sc.lastDupCheck == nil {
		return fmt.Errorf("expected duplicate check result, got nil")
	}
	if len(sc.lastDupCheck.Matches) == 0 {
		return fmt.Errorf("expected at least 1 duplicate match for %q, got 0", expectedDesc)
	}
	for _, m := range sc.lastDupCheck.Matches {
		if m.Description != expectedDesc {
			continue
		}
		if m.Reason != ledger.DuplicateReasonSimilarExpense {
			return fmt.Errorf("match reason = %q, want %q", m.Reason, ledger.DuplicateReasonSimilarExpense)
		}
		if m.DayDiff != 1 {
			return fmt.Errorf("match day_diff = %d, want 1", m.DayDiff)
		}
		if m.AmountMinor != 14200 {
			return fmt.Errorf("match amount_minor = %d, want 14200", m.AmountMinor)
		}
		if m.ReasonLabel != "Same amount, 1 day apart, similar payee" {
			return fmt.Errorf("match reason_label = %q, want %q", m.ReasonLabel, "Same amount, 1 day apart, similar payee")
		}
		return nil
	}
	return fmt.Errorf("expected duplicate warning mentioning %q, got %+v", expectedDesc, sc.lastDupCheck.Matches)
}

func (sc *scenarioContext) thenDuplicateCheckWarnsWithReason(expectedDesc, expectedReason, expectedLabel string) error {
	if sc.lastDupCheck == nil {
		return fmt.Errorf("expected duplicate check result, got nil")
	}
	candDate, err := time.Parse("2006-01-02", sc.lastDupCheckDate)
	if err != nil {
		return fmt.Errorf("invalid recorded check date %q: %w", sc.lastDupCheckDate, err)
	}
	for _, m := range sc.lastDupCheck.Matches {
		if m.Description != expectedDesc {
			continue
		}
		if m.Reason != expectedReason {
			return fmt.Errorf("match reason = %q, want %q", m.Reason, expectedReason)
		}
		if m.ReasonLabel != expectedLabel {
			return fmt.Errorf("match reason_label = %q, want %q", m.ReasonLabel, expectedLabel)
		}
		if m.AmountMinor != sc.lastDupCheckAmount {
			return fmt.Errorf("match amount_minor = %d, want %d", m.AmountMinor, sc.lastDupCheckAmount)
		}
		exDate, err := time.Parse("2006-01-02", m.ExpenseDate)
		if err != nil {
			return fmt.Errorf("invalid matched expense date %q: %w", m.ExpenseDate, err)
		}
		wantDayDiff := int((candDate.UTC().Unix() - exDate.UTC().Unix()) / 86400)
		if m.DayDiff != wantDayDiff {
			return fmt.Errorf("match day_diff = %d, want %d", m.DayDiff, wantDayDiff)
		}
		if rec, ok := sc.expenseRecords[expectedDesc]; ok && m.ExpenseDate != rec.ExpenseDate {
			return fmt.Errorf("match expense_date = %q, want %q", m.ExpenseDate, rec.ExpenseDate)
		}
		return nil
	}
	return fmt.Errorf("expected duplicate warning mentioning %q, got %+v", expectedDesc, sc.lastDupCheck.Matches)
}

func (sc *scenarioContext) whenConfirmAndSaveExpense(actorName, desc, dateStr, amount string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amount)
	if err != nil {
		return err
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    dateStr,
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("confirmed create expense failed (%d): %s", code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[detail.Description] = detail.ID
	sc.expenseRecords[detail.Description] = recordedExpense{ID: detail.ID, AmountMinor: amt, ExpenseDate: dateStr}
	return nil
}

func (sc *scenarioContext) thenBothExpensesExistInGroup(descA, descB, groupName string) error {
	gid, ok := sc.groupsByName[groupName]
	if !ok {
		return fmt.Errorf("unknown group %q", groupName)
	}
	l, err := sc.getLedger(gid, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenExpenses) != 2 {
		return fmt.Errorf("expected exactly 2 open expenses in %q, got %d", groupName, len(l.OpenExpenses))
	}
	byDesc := make(map[string]api.OpenExpenseSummaryDTO, len(l.OpenExpenses))
	for _, e := range l.OpenExpenses {
		byDesc[e.Description] = e
	}
	expA, foundA := byDesc[descA]
	expB, foundB := byDesc[descB]
	if !foundA || !foundB {
		return fmt.Errorf("expected both %q (found=%t) and %q (found=%t) in %q", descA, foundA, descB, foundB, groupName)
	}
	wantA, okA := sc.expenseRecords[descA]
	wantB, okB := sc.expenseRecords[descB]
	if !okA || !okB {
		return fmt.Errorf("missing recorded expense expectations for %q (ok=%t) or %q (ok=%t)", descA, okA, descB, okB)
	}
	if expA.ID != wantA.ID || expA.AmountMinor != wantA.AmountMinor || expA.ExpenseDate != wantA.ExpenseDate {
		return fmt.Errorf("%q = (id=%s, %d, %s), want (id=%s, %d, %s)", descA, expA.ID, expA.AmountMinor, expA.ExpenseDate, wantA.ID, wantA.AmountMinor, wantA.ExpenseDate)
	}
	if expB.ID != wantB.ID || expB.AmountMinor != wantB.AmountMinor || expB.ExpenseDate != wantB.ExpenseDate {
		return fmt.Errorf("%q = (id=%s, %d, %s), want (id=%s, %d, %s)", descB, expB.ID, expB.AmountMinor, expB.ExpenseDate, wantB.ID, wantB.AmountMinor, wantB.ExpenseDate)
	}
	return nil
}
