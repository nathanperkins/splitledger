package bdd_test

import (
	"fmt"
	"net/http"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
)

func registerDuplicateReplaceSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	ctx.Step(`^"([^"]*)" adds a comment "([^"]*)" on "([^"]*)"$`, sc.givenUserAddsCommentOnExpense)
	ctx.Step(`^"([^"]*)" records a confirmed "([^"]*)" proportional refund "([^"]*)" on "([^"]*)"$`, sc.givenUserRecordsConfirmedProportionalRefund)
	ctx.Step(`^"([^"]*)" replaces duplicate expense "([^"]*)" with amount "([^"]*)" and description "([^"]*)"$`, sc.whenUserReplacesDuplicateExpense)
	ctx.Step(`^"([^"]*)" keeps the original expense ID of "([^"]*)"$`, sc.thenExpenseKeepsOriginalID)
	ctx.Step(`^"([^"]*)" still has comment "([^"]*)", (\d+) linked refund, and an "([^"]*)" history entry$`, sc.thenExpensePreservesCommentRefundAndHistory)
	ctx.Step(`^"([^"]*)" enables replace_existing on "([^"]*)" targeting "([^"]*)" and selects it$`, sc.whenUserEnablesReplaceExistingOnImportRow)
	ctx.Step(`^the import commit creates (\d+) new expenses and (\d+) replacement$`, sc.thenImportCommitCounts)
	ctx.Step(`^"([^"]*)" keeps its original expense ID with updated amount "([^"]*)" and comment "([^"]*)"$`, sc.thenReplacedExpenseKeepsIDAmountComment)
}

func (sc *scenarioContext) givenUserAddsCommentOnExpense(actorName, bodyText, expDesc string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID, ok := sc.expensesByDesc[expDesc]
	if !ok {
		return fmt.Errorf("expense %q not found in scenario map", expDesc)
	}
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/comments", sc.activeGroup, expID), map[string]any{
		"body": bodyText,
	}, actor.ID, nil)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("add comment failed (%d, %v): %s", code, err, string(body))
	}
	return nil
}

func (sc *scenarioContext) givenUserRecordsConfirmedProportionalRefund(actorName, amtStr, refDesc, expDesc string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID, ok := sc.expensesByDesc[expDesc]
	if !ok {
		return fmt.Errorf("expense %q not found in scenario map", expDesc)
	}
	cents, err := parseDollarCents(amtStr)
	if err != nil {
		return err
	}
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", sc.activeGroup, expID), map[string]any{
		"description":         refDesc,
		"refund_date":         "2026-12-12",
		"amount_cents":        cents,
		"received_by_user_id": actor.ID,
		"mode":                "proportional",
		"status":              "confirmed",
	}, actor.ID, nil)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("create refund failed (%d, %v): %s", code, err, string(body))
	}
	return nil
}

func (sc *scenarioContext) whenUserReplacesDuplicateExpense(actorName, oldDesc, amtStr, newDesc string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID, ok := sc.expensesByDesc[oldDesc]
	if !ok {
		return fmt.Errorf("expense %q not found in scenario map", oldDesc)
	}
	cents, err := parseDollarCents(amtStr)
	if err != nil {
		return err
	}
	var updated api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), map[string]any{
		"description":     newDesc,
		"amount_cents":    cents,
		"paid_by_user_id": actor.ID,
	}, actor.ID, &updated)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("replace expense failed (%d, %v): %s", code, err, string(body))
	}
	sc.expensesByDesc[newDesc] = updated.ID
	sc.lastExpense = &updated
	return nil
}

func (sc *scenarioContext) thenExpenseKeepsOriginalID(newDesc, oldDesc string) error {
	oldID, ok := sc.expensesByDesc[oldDesc]
	if !ok {
		return fmt.Errorf("original expense %q not found", oldDesc)
	}
	newID, ok := sc.expensesByDesc[newDesc]
	if !ok {
		return fmt.Errorf("updated expense %q not found", newDesc)
	}
	if oldID != newID {
		return fmt.Errorf("expense ID changed: %s != %s", newID, oldID)
	}
	return nil
}

func (sc *scenarioContext) thenExpensePreservesCommentRefundAndHistory(desc, wantComment string, wantRefunds int, wantAction string) error {
	expID, ok := sc.expensesByDesc[desc]
	if !ok {
		return fmt.Errorf("expense %q not found", desc)
	}
	var got api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), nil, sc.activeUserID, &got)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("GET expense failed (%d, %v): %s", code, err, string(body))
	}
	var sawComment, sawAction bool
	for _, c := range got.Comments {
		if c.Body == wantComment {
			sawComment = true
		}
	}
	for _, h := range got.History {
		if h.Event == wantAction {
			sawAction = true
		}
	}
	if !sawComment {
		return fmt.Errorf("expected comment %q preserved, got %+v", wantComment, got.Comments)
	}
	if len(got.Refunds) != wantRefunds {
		return fmt.Errorf("expected %d linked refund(s), got %d", wantRefunds, len(got.Refunds))
	}
	if !sawAction {
		return fmt.Errorf("expected %q history entry, got %+v", wantAction, got.History)
	}
	return nil
}

func (sc *scenarioContext) whenUserEnablesReplaceExistingOnImportRow(actorName, rowDesc, targetDesc string) error {
	if sc.lastImportDraft == nil {
		return fmt.Errorf("no active import draft")
	}
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	targetID, ok := sc.expensesByDesc[targetDesc]
	if !ok {
		return fmt.Errorf("target expense %q not found", targetDesc)
	}
	var rowID string
	for _, r := range sc.lastImportDraft.Rows {
		if r.Description == rowDesc || r.Payee == rowDesc {
			rowID = r.ID
			break
		}
	}
	if rowID == "" {
		return fmt.Errorf("import draft row %q not found", rowDesc)
	}
	var updated api.ImportDraftDTO
	code, body, err := sc.doJSON(http.MethodPatch, fmt.Sprintf("/api/import-drafts/%s/rows/%s", sc.lastImportDraft.ID, rowID), map[string]any{
		"replace_existing":   true,
		"replace_expense_id": targetID,
		"selected":           true,
	}, actor.ID, &updated)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("enable replace_existing failed (%d, %v): %s", code, err, string(body))
	}
	sc.lastImportDraft = &updated
	sc.activeUserID = actor.ID
	return nil
}

func (sc *scenarioContext) thenImportCommitCounts(wantNew, wantReplaced int) error {
	if sc.lastCommitResp == nil {
		return fmt.Errorf("no import commit response recorded")
	}
	if len(sc.lastCommitResp.CommittedExpenses) != wantNew || len(sc.lastCommitResp.ReplacedExpenses) != wantReplaced {
		return fmt.Errorf("commit counts = %d new, %d replaced; want %d new, %d replaced",
			len(sc.lastCommitResp.CommittedExpenses), len(sc.lastCommitResp.ReplacedExpenses), wantNew, wantReplaced)
	}
	return nil
}

func (sc *scenarioContext) thenReplacedExpenseKeepsIDAmountComment(desc, amtStr, wantComment string) error {
	origID, ok := sc.expensesByDesc[desc]
	if !ok {
		return fmt.Errorf("original expense %q not found", desc)
	}
	cents, err := parseDollarCents(amtStr)
	if err != nil {
		return err
	}
	if sc.lastCommitResp == nil || len(sc.lastCommitResp.ReplacedExpenses) == 0 {
		return fmt.Errorf("expected replaced expense in commit response")
	}
	replacedID := sc.lastCommitResp.ReplacedExpenses[0].ID
	if replacedID != origID {
		return fmt.Errorf("replaced expense ID = %s, want %s", replacedID, origID)
	}
	var got api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, replacedID), nil, sc.activeUserID, &got)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("GET replaced expense failed (%d, %v): %s", code, err, string(body))
	}
	if got.ID != origID {
		return fmt.Errorf("persisted expense ID = %s, want %s", got.ID, origID)
	}
	if got.AmountCents != cents {
		return fmt.Errorf("persisted amount_cents = %d, want %d", got.AmountCents, cents)
	}
	for _, c := range got.Comments {
		if c.Body == wantComment {
			return nil
		}
	}
	return fmt.Errorf("expected comment %q preserved, got %+v", wantComment, got.Comments)
}
