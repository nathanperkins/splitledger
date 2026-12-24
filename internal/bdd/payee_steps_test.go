package bdd_test

import (
	"fmt"
	"net/http"
	"net/url"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
)

func registerPayeeSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	ctx.Step(`^"([^"]*)" adds an expense with payee "([^"]*)" and blank description for "([^"]*)" split equally$`, sc.whenUserAddsPayeeOnlyExpense)
	ctx.Step(`^the latest expense in "([^"]*)" has payee "([^"]*)" and description "([^"]*)" and category "([^"]*)"$`, sc.thenLatestExpenseHasPayeeDescCategory)
	ctx.Step(`^"([^"]*)" tries to add an expense with blank payee and blank description for "([^"]*)"$`, sc.whenUserTriesBlankPayeeAndDesc)
	ctx.Step(`^the request is rejected with status (\d+)$`, sc.thenLastRequestRejectedWithStatus)
	ctx.Step(`^"([^"]*)" adds an expense with payee "([^"]*)" and description "([^"]*)" for "([^"]*)" split equally$`, sc.whenUserAddsPayeeAndDescExpense)
	ctx.Step(`^the expense for "([^"]*)" has payee "([^"]*)" and category "([^"]*)"$`, sc.thenExpenseHasPayeeAndCategory)
	ctx.Step(`^"([^"]*)" edits the payee of "([^"]*)" to "([^"]*)" and description to "([^"]*)"$`, sc.whenUserEditsPayeeAndDesc)
	ctx.Step(`^"([^"]*)" searches the ledger for "([^"]*)"$`, sc.whenUserSearchesLedger)
}

func (sc *scenarioContext) whenUserAddsPayeeOnlyExpense(actorName, payee, amountStr string) error {
	return sc.whenUserAddsPayeeAndDescExpense(actorName, payee, "", amountStr)
}

func (sc *scenarioContext) whenUserAddsPayeeAndDescExpense(actorName, payee, desc, amountStr string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	cents, err := parseDollarCents(amountStr)
	if err != nil {
		return err
	}
	var out api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"payee":           payee,
		"description":     desc,
		"expense_date":    "2026-12-20",
		"amount_cents":    cents,
		"paid_by_user_id": actor.ID,
	}, actor.ID, &out)
	sc.lastStatus = code
	sc.lastBody = body
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("create payee/desc expense failed (%d, %v): %s", code, err, string(body))
	}
	key := out.Description
	if key == "" {
		key = out.Payee
	}
	sc.expensesByDesc[key] = out.ID
	sc.lastExpense = &out
	return nil
}

func (sc *scenarioContext) whenUserTriesBlankPayeeAndDesc(actorName, amountStr string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	cents, err := parseDollarCents(amountStr)
	if err != nil {
		return err
	}
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"payee":           "   ",
		"description":     "",
		"expense_date":    "2026-12-20",
		"amount_cents":    cents,
		"paid_by_user_id": actor.ID,
		"split_mode":      "equal",
	}, actor.ID, nil)
	if err != nil {
		return err
	}
	sc.lastStatus = code
	sc.lastBody = body
	return nil
}

func (sc *scenarioContext) thenLastRequestRejectedWithStatus(want int) error {
	if sc.lastStatus != want {
		return fmt.Errorf("last HTTP status = %d, want %d (body: %s)", sc.lastStatus, want, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) thenLatestExpenseHasPayeeDescCategory(groupName, wantPayee, wantDesc, wantCat string) error {
	gid := sc.resolveGroupID(groupName)
	actor, err := sc.userByName("Alex")
	if err != nil {
		return err
	}
	var got api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", gid, sc.lastExpense.ID), nil, actor.ID, &got)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("GET expense failed (%d, %v): %s", code, err, string(body))
	}
	if got.Payee != wantPayee || got.Description != wantDesc || got.Category != wantCat {
		return fmt.Errorf("got payee=%q desc=%q cat=%q, want payee=%q desc=%q cat=%q",
			got.Payee, got.Description, got.Category, wantPayee, wantDesc, wantCat)
	}
	return nil
}

func (sc *scenarioContext) thenExpenseHasPayeeAndCategory(desc, wantPayee, wantCat string) error {
	id, ok := sc.expensesByDesc[desc]
	if !ok {
		return fmt.Errorf("expense %q not found in scenario map", desc)
	}
	actor, err := sc.userByName("Alex")
	if err != nil {
		return err
	}
	var got api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, id), nil, actor.ID, &got)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("GET expense failed (%d, %v): %s", code, err, string(body))
	}
	if got.Payee != wantPayee || got.Category != wantCat {
		return fmt.Errorf("expense %q got payee=%q cat=%q, want payee=%q cat=%q",
			desc, got.Payee, got.Category, wantPayee, wantCat)
	}
	return nil
}

func (sc *scenarioContext) whenUserEditsPayeeAndDesc(actorName, oldDesc, newPayee, newDesc string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	id, ok := sc.expensesByDesc[oldDesc]
	if !ok {
		return fmt.Errorf("expense %q not found in scenario map", oldDesc)
	}
	var updated api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, id), map[string]any{
		"payee":       newPayee,
		"description": newDesc,
	}, actor.ID, &updated)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("PATCH payee/desc failed (%d, %v): %s", code, err, string(body))
	}
	sc.expensesByDesc[newDesc] = updated.ID
	sc.lastExpense = &updated
	return nil
}

func (sc *scenarioContext) whenUserSearchesLedger(actorName, query string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	var ledgerResp api.LedgerResponse
	u := fmt.Sprintf("/api/groups/%s/ledger?q=%s", sc.activeGroup, url.QueryEscape(query))
	code, body, err := sc.doJSON(http.MethodGet, u, nil, actor.ID, &ledgerResp)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("GET ledger search failed (%d, %v): %s", code, err, string(body))
	}
	sc.lastLedger = &ledgerResp
	return nil
}
