package bdd_test

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func registerRefundSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	ctx.Step(`^a group "([^"]*)" with members "([^"]*)" and "([^"]*)"$`, sc.givenTwoPersonGroup)

	ctx.Step(`^"([^"]*)" adds "([^"]*)" for "([^"]*)" split equally with "([^"]*)"$`, sc.givenAddExpenseEqualSimple)
	ctx.Step(`^"([^"]*)" adds "([^"]*)" for "([^"]*)" split equally \(\$\d+ each\)$`, sc.givenAddExpenseEqualAllMembers)
	ctx.Step(`^"([^"]*)" adds "([^"]*)" for "([^"]*)" on "([^"]*)" split equally$`, sc.givenAddExpenseOnDateAllEqual)
	ctx.Step(`^"([^"]*)" adds "([^"]*)" for "([^"]*)" split 60/40 \(([A-Za-z]+) "([^"]*)", ([A-Za-z]+) "([^"]*)"\)$`, sc.givenAddExpense6040)
	ctx.Step(`^"([^"]*)" adds an itemized expense "([^"]*)" paid by "([^"]*)":$`, sc.whenDraftItemizedUnitPriceExpense)

	ctx.Step(`^"([^"]*)" adds a "([^"]*)" confirmed refund of "([^"]*)" linked to "([^"]*)" received by "([^"]*)"$`, sc.whenAddRefundLinked)
	ctx.Step(`^"([^"]*)" adds a "([^"]*)" confirmed refund of "([^"]*)" received by "([^"]*)"$`, sc.whenAddRefundLastExpense)
	ctx.Step(`^"([^"]*)" adds (?:a|an) "([^"]*)" confirmed refund linked to "([^"]*)" received by "([^"]*)" selecting:$`, sc.whenAddItemsRefundSelecting)
	ctx.Step(`^"([^"]*)" adds a "([^"]*)" confirmed refund of "([^"]*)" received by "([^"]*)" credited strictly to "([^"]*)"$`, sc.whenAddCustomRefundSingleCredit)
	ctx.Step(`^"([^"]*)" receives a "([^"]*)" "([^"]*)" confirmed voucher refund linked to "([^"]*)"$`, sc.whenNonPayerReceivesVoucherRefund)
	ctx.Step(`^"([^"]*)" logs a confirmed "([^"]*)" proportional refund linked to "([^"]*)" on "([^"]*)"$`, sc.whenLogProportionalRefundOnDate)
	ctx.Step(`^"([^"]*)" adds a "pending" proportional refund of "([^"]*)" linked to "([^"]*)"$`, sc.whenAddPendingProportionalRefund)
	ctx.Step(`^"([^"]*)" attempts to refund quantity "(\d+)" of "([^"]*)"$`, sc.whenAttemptItemRefundQty)
	ctx.Step(`^"([^"]*)" clicks "Confirm credit" on the pending refund$`, sc.whenConfirmPendingRefund)

	ctx.Step(`^the refund is linked directly to "([^"]*)"$`, sc.thenRefundLinkedTo)
	ctx.Step(`^opening "([^"]*)" item history includes the "([^"]*)" linked refund event$`, sc.thenExpenseHistoryIncludesRefund)
	ctx.Step(`^group balances are all "([^"]*)"$`, sc.thenAllBalancesEqualValue)
	ctx.Step(`^monthly net spend is "([^"]*)" \(gross "([^"]*)" minus confirmed refunds "([^"]*)"\)$`, sc.thenMonthlyNetSpendEquals)
	ctx.Step(`^monthly confirmed refunds remain "([^"]*)" while pending returns show "([^"]*)"$`, sc.thenMonthlyConfirmedAndPending)
	ctx.Step(`^monthly confirmed refunds update to "([^"]*)"$`, sc.thenMonthlyConfirmedEquals)
	ctx.Step(`^the default refund amount is "([^"]*)" \(.*\)$`, sc.thenLastRefundAmountEquals)
	ctx.Step(`^credited refund shares are ([A-Za-z]+) "([^"]*)" and ([A-Za-z]+) "([^"]*)"$`, sc.thenCreditedRefundShares)
	ctx.Step(`^the refund delta is ([A-Za-z]+) "([^"]*)" and ([A-Za-z]+) "([^"]*)"$`, sc.thenRefundDeltaEquals)
	ctx.Step(`^"([^"]*)" now owes "([^"]*)" "([^"]*)"(?: \(.*\))?$`, sc.thenUserOwesUserStrict)
	ctx.Step(`^the remaining refundable quantity for "([^"]*)" is "(\d+)"$`, sc.thenRemainingRefundableQty)
	ctx.Step(`^the request is rejected with a validation error explaining only "(\d+)" remains refundable$`, sc.thenRejectedOnlyRemainingQty)
	ctx.Step(`^"([^"]*)" adds "([^"]*)" for "([^"]*)" split equally with "([^"]*)" and tax "([^"]*)" with items:$`, sc.givenAddEqualExpenseWithItemsAndTax)
	ctx.Step(`^"([^"]*)" attempts a "([^"]*)" refund of "([^"]*)" linked to "([^"]*)"$`, sc.whenAttemptRefundLinked)
	ctx.Step(`^the refund request is rejected with status "(\d+)" mentioning "([^"]*)"$`, sc.thenRefundRejectedWithStatusAndSubstring)
	ctx.Step(`^the refund appears above checkpoint "([^"]*)"$`, sc.thenRefundAppearsAboveCheckpoint)
	ctx.Step(`^the pending "([^"]*)" refund remains open above checkpoint "([^"]*)"$`, sc.thenPendingRefundOpenAboveCheckpoint)
	ctx.Step(`^"([^"]*)" below checkpoint "([^"]*)" keeps its locked settled snapshot of "([^"]*)"$`, sc.thenSnapshotKeptAtAmount)
	ctx.Step(`^"([^"]*)" adds an itemized expense "([^"]*)" paid by "([^"]*)" with tax "([^"]*)" and proportional items:$`, sc.givenAddItemizedProportionalRefundExpense)
	ctx.Step(`^refundable_items for "([^"]*)" excludes "([^"]*)"$`, sc.thenRefundableItemsExcludes)
	ctx.Step(`^"([^"]*)" attempts to directly refund proportional item "([^"]*)" on "([^"]*)"$`, sc.whenAttemptDirectProportionalItemRefund)
	ctx.Step(`^"([^"]*)" attempts an "items" confirmed refund linked to "([^"]*)" without an explicit amount selecting:$`, sc.whenAttemptItemsRefundNoExplicitAmount)
	ctx.Step(`^"([^"]*)" adds an "items" confirmed refund of "([^"]*)" linked to "([^"]*)" received by "([^"]*)" selecting:$`, sc.whenAddItemsRefundExplicitAmount)
	ctx.Step(`^"([^"]*)" attempts to switch refunded item "([^"]*)" on "([^"]*)" to "([^"]*)"$`, sc.whenAttemptSwitchRefundedItemMode)
	ctx.Step(`^the request fails with HTTP (\d+) Conflict$`, sc.thenRequestFailsHTTPConflict)
	ctx.Step(`^"([^"]*)" soft-deletes that refund, switches "([^"]*)" on "([^"]*)" to "([^"]*)", and attempts to restore the refund$`, sc.whenDeleteRefundSwitchModeAndRestore)
	ctx.Step(`^the refund restore fails with HTTP (\d+) Conflict mentioning "([^"]*)"$`, sc.thenRefundRestoreConflictMentioning)
	ctx.Step(`^"([^"]*)" adds an equal expense "([^"]*)" in category "([^"]*)" dated "([^"]*)" for "([^"]*)" with tax "([^"]*)" and categorized refund items:$`, sc.givenAddCategorizedRefundExpense)
	ctx.Step(`^"([^"]*)" adds an "items" confirmed refund on "([^"]*)" linked to "([^"]*)" received by "([^"]*)" selecting:$`, sc.whenAddItemsRefundOnDateSelecting)
	ctx.Step(`^monthly spending for "([^"]*)" reports net "([^"]*)" for "([^"]*)" and "([^"]*)" for "([^"]*)"$`, sc.thenMonthlySpendingTwoCategories)
}

func (sc *scenarioContext) allActiveGroupUserIDs() []string {
	ids := make([]string, 0, len(sc.usersByName))
	for _, u := range sc.usersByName {
		ids = append(ids, u.ID)
	}
	return ids
}

func (sc *scenarioContext) createSimpleEqualExpense(actorName, desc, amtStr, date string, partnerNames []string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	participants := make([]string, 0, len(partnerNames))
	seen := make(map[string]bool)
	for _, pn := range partnerNames {
		pu, err := sc.userByName(pn)
		if err != nil {
			return err
		}
		if !seen[pu.ID] {
			seen[pu.ID] = true
			participants = append(participants, pu.ID)
		}
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    date,
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
		"split_mode":      "equal",
		"participants":    participants,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create expense %q failed (%d): %s", desc, code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[detail.Description] = detail.ID
	return nil
}

func (sc *scenarioContext) givenAddExpenseEqualSimple(actorName, desc, amtStr, partnerName string) error {
	return sc.createSimpleEqualExpense(actorName, desc, amtStr, "2026-12-18", []string{actorName, partnerName})
}

func (sc *scenarioContext) givenAddExpenseEqualAllMembers(actorName, desc, amtStr string) error {
	names := make([]string, 0, len(sc.usersByName))
	for n := range sc.usersByName {
		names = append(names, n)
	}
	return sc.createSimpleEqualExpense(actorName, desc, amtStr, "2026-12-18", names)
}

func (sc *scenarioContext) givenAddExpenseOnDateAllEqual(actorName, desc, amtStr, date string) error {
	names := make([]string, 0, len(sc.usersByName))
	for n := range sc.usersByName {
		names = append(names, n)
	}
	return sc.createSimpleEqualExpense(actorName, desc, amtStr, date, names)
}

func (sc *scenarioContext) givenAddExpense6040(actorName, desc, amtStr, n1, a1, n2, a2 string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	u1, err := sc.userByName(n1)
	if err != nil {
		return err
	}
	u2, err := sc.userByName(n2)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	c1, err := parseDollarMinor(a1)
	if err != nil {
		return err
	}
	c2, err := parseDollarMinor(a2)
	if err != nil {
		return err
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    "2026-12-18",
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
		"split_mode":      "exact",
		"exact_minor": map[string]int64{
			u1.ID: c1,
			u2.ID: c2,
		},
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create 60/40 expense %q failed (%d): %s", desc, code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[detail.Description] = detail.ID
	return nil
}

func (sc *scenarioContext) whenDraftItemizedUnitPriceExpense(_, desc, paidByName string, tbl *godog.Table) error {
	sc.allowSeedOwed = false
	paidBy, err := sc.userByName(paidByName)
	if err != nil {
		return err
	}
	var items []api.ExpenseItemDTO
	for _, row := range tableToMaps(tbl) {
		qty, err := strconv.Atoi(row["qty"])
		if err != nil {
			return err
		}
		unitMinor, err := parseDollarMinor(row["unit_price"])
		if err != nil {
			return err
		}
		var assigned []string
		for _, n := range parseCSVNames(row["assigned_to"]) {
			u, err := sc.userByName(n)
			if err != nil {
				return err
			}
			assigned = append(assigned, u.ID)
		}
		items = append(items, api.ExpenseItemDTO{
			Name:            row["item"],
			Quantity:        qty,
			AmountMinor:     unitMinor * int64(qty),
			AssignedUserIDs: assigned,
		})
	}
	sc.itemizedDraft = &pendingItemized{
		description: desc,
		date:        "2026-12-18",
		paidByID:    paidBy.ID,
		items:       items,
	}
	return nil
}

func (sc *scenarioContext) postRefund(actorID, expID string, payload map[string]any, expectCreated bool) error {
	var dto api.RefundDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", sc.activeGroup, expID), payload, actorID, &dto)
	if err != nil {
		return err
	}
	if expectCreated {
		if code != http.StatusCreated {
			return fmt.Errorf("create refund failed (%d): %s", code, string(body))
		}
		sc.lastRefund = &dto
	}
	return nil
}

func (sc *scenarioContext) whenAddRefundLinked(actorName, mode, amtStr, expDesc, receivedByName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	recv, err := sc.userByName(receivedByName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[expDesc]
	if expID == "" {
		return fmt.Errorf("unknown expense %q", expDesc)
	}
	return sc.postRefund(actor.ID, expID, map[string]any{
		"refund_date":         "2026-12-19",
		"mode":                mode,
		"status":              "confirmed",
		"received_by_user_id": recv.ID,
		"amount_minor":        amt,
	}, true)
}

func (sc *scenarioContext) whenAddRefundLastExpense(actorName, mode, amtStr, receivedByName string) error {
	if sc.lastExpense == nil {
		return fmt.Errorf("no previous expense in scenario")
	}
	return sc.whenAddRefundLinked(actorName, mode, amtStr, sc.lastExpense.Description, receivedByName)
}

func (sc *scenarioContext) whenAddItemsRefundSelecting(actorName, mode, expDesc, receivedByName string, tbl *godog.Table) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	recv, err := sc.userByName(receivedByName)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[expDesc]
	if expID == "" {
		return fmt.Errorf("unknown expense %q", expDesc)
	}
	detail, err := sc.getExpense(sc.activeGroup, expID, actor.ID)
	if err != nil {
		return err
	}
	itemIDByName := make(map[string]string, len(detail.Items))
	for _, it := range detail.Items {
		itemIDByName[it.Name] = it.ID
	}
	selected := make([]map[string]any, 0)
	for _, row := range tableToMaps(tbl) {
		qty, err := strconv.Atoi(row["qty"])
		if err != nil {
			return err
		}
		itemID := itemIDByName[row["item"]]
		if itemID == "" {
			return fmt.Errorf("expense item %q not found on %q", row["item"], expDesc)
		}
		selected = append(selected, map[string]any{
			"expense_item_id": itemID,
			"quantity":        qty,
		})
	}
	return sc.postRefund(actor.ID, expID, map[string]any{
		"refund_date":         "2026-12-19",
		"mode":                mode,
		"status":              "confirmed",
		"received_by_user_id": recv.ID,
		"items":               selected,
	}, true)
}

func (sc *scenarioContext) whenAddCustomRefundSingleCredit(actorName, mode, amtStr, receivedByName, creditName string) error {
	if sc.lastExpense == nil {
		return fmt.Errorf("no previous expense in scenario")
	}
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	recv, err := sc.userByName(receivedByName)
	if err != nil {
		return err
	}
	credUser, err := sc.userByName(creditName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	return sc.postRefund(actor.ID, sc.lastExpense.ID, map[string]any{
		"refund_date":         "2026-12-19",
		"mode":                mode,
		"status":              "confirmed",
		"received_by_user_id": recv.ID,
		"amount_minor":        amt,
		"custom_credits": map[string]int64{
			credUser.ID: amt,
		},
	}, true)
}

func (sc *scenarioContext) whenNonPayerReceivesVoucherRefund(recvName, amtStr, mode, expDesc string) error {
	return sc.whenAddRefundLinked(recvName, mode, amtStr, expDesc, recvName)
}

func (sc *scenarioContext) whenLogProportionalRefundOnDate(actorName, amtStr, expDesc, date string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[expDesc]
	if expID == "" {
		return fmt.Errorf("unknown expense %q", expDesc)
	}
	return sc.postRefund(actor.ID, expID, map[string]any{
		"refund_date":  date,
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": amt,
	}, true)
}

func (sc *scenarioContext) whenAddPendingProportionalRefund(actorName, amtStr, expDesc string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[expDesc]
	if expID == "" {
		return fmt.Errorf("unknown expense %q", expDesc)
	}
	return sc.postRefund(actor.ID, expID, map[string]any{
		"refund_date":  "2026-12-19",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": amt,
	}, true)
}

func (sc *scenarioContext) whenAttemptItemRefundQty(actorName string, qty int, itemName string) error {
	if sc.lastExpense == nil {
		return fmt.Errorf("no previous expense in scenario")
	}
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	detail, err := sc.getExpense(sc.activeGroup, sc.lastExpense.ID, actor.ID)
	if err != nil {
		return err
	}
	var itemID string
	for _, it := range detail.Items {
		if it.Name == itemName {
			itemID = it.ID
			break
		}
	}
	if itemID == "" {
		return fmt.Errorf("item %q not found on %q", itemName, sc.lastExpense.Description)
	}
	return sc.postRefund(actor.ID, sc.lastExpense.ID, map[string]any{
		"refund_date": "2026-12-20",
		"mode":        "items",
		"status":      "confirmed",
		"items": []map[string]any{
			{
				"expense_item_id": itemID,
				"quantity":        qty,
			},
		},
	}, false)
}

func (sc *scenarioContext) whenConfirmPendingRefund(actorName string) error {
	if sc.lastRefund == nil {
		return fmt.Errorf("no pending refund recorded")
	}
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	var dto api.RefundDTO
	code, body, err := sc.doJSON(http.MethodPatch, fmt.Sprintf("/api/groups/%s/refunds/%s", sc.activeGroup, sc.lastRefund.ID), map[string]any{
		"status": "confirmed",
	}, actor.ID, &dto)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("confirm refund failed (%d): %s", code, string(body))
	}
	sc.lastRefund = &dto
	return nil
}

func (sc *scenarioContext) thenRefundLinkedTo(expDesc string) error {
	if sc.lastRefund == nil {
		return fmt.Errorf("no refund created")
	}
	wantExpID := sc.expensesByDesc[expDesc]
	if sc.lastRefund.ExpenseID != wantExpID {
		return fmt.Errorf("refund linked to %q, want %q (%s)", sc.lastRefund.ExpenseID, wantExpID, expDesc)
	}
	return nil
}

func (sc *scenarioContext) thenExpenseHistoryIncludesRefund(expDesc, amtStr string) error {
	expID := sc.expensesByDesc[expDesc]
	detail, err := sc.getExpense(sc.activeGroup, expID, sc.activeUserID)
	if err != nil {
		return err
	}
	if len(detail.Refunds) == 0 {
		return fmt.Errorf("expected linked refund on %q, got none", expDesc)
	}
	for _, h := range detail.History {
		if strings.HasPrefix(h.Event, "refund_") && (strings.Contains(h.Summary, amtStr) || strings.Contains(h.Detail, amtStr)) {
			return nil
		}
	}
	return fmt.Errorf("expected refund history event mentioning %s on %q, got %+v", amtStr, expDesc, detail.History)
}

func (sc *scenarioContext) getSpending(month string) (*api.SpendingSummaryDTO, error) {
	var res api.SpendingSummaryDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/spending?month=%s", sc.activeGroup, month), nil, sc.activeUserID, &res)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("GET spending failed (%d): %s", code, string(body))
	}
	return &res, nil
}

func (sc *scenarioContext) thenMonthlyNetSpendEquals(netStr, grossStr, confirmedStr string) error {
	wantNet, err := parseDollarMinor(netStr)
	if err != nil {
		return err
	}
	wantGross, err := parseDollarMinor(grossStr)
	if err != nil {
		return err
	}
	wantConfirmed, err := parseDollarMinor(confirmedStr)
	if err != nil {
		return err
	}
	s, err := sc.getSpending("2026-12")
	if err != nil {
		return err
	}
	if s.GrossSpendMinor != wantGross || s.ConfirmedRefundsMinor != wantConfirmed || s.NetSpendMinor != wantNet {
		return fmt.Errorf("spending = (gross=%d, confirmed=%d, net=%d), want (%d, %d, %d)",
			s.GrossSpendMinor, s.ConfirmedRefundsMinor, s.NetSpendMinor, wantGross, wantConfirmed, wantNet)
	}
	return nil
}

func (sc *scenarioContext) thenMonthlyConfirmedAndPending(confirmedStr, pendingStr string) error {
	wantConfirmed, err := parseDollarMinor(confirmedStr)
	if err != nil {
		return err
	}
	wantPending, err := parseDollarMinor(pendingStr)
	if err != nil {
		return err
	}
	s, err := sc.getSpending("2026-12")
	if err != nil {
		return err
	}
	if s.ConfirmedRefundsMinor != wantConfirmed || s.PendingRefundsMinor != wantPending {
		return fmt.Errorf("spending confirmed=%d pending=%d, want (%d, %d)",
			s.ConfirmedRefundsMinor, s.PendingRefundsMinor, wantConfirmed, wantPending)
	}
	return nil
}

func (sc *scenarioContext) thenMonthlyConfirmedEquals(confirmedStr string) error {
	wantConfirmed, err := parseDollarMinor(confirmedStr)
	if err != nil {
		return err
	}
	s, err := sc.getSpending("2026-12")
	if err != nil {
		return err
	}
	if s.ConfirmedRefundsMinor != wantConfirmed {
		return fmt.Errorf("spending confirmed=%d, want %d", s.ConfirmedRefundsMinor, wantConfirmed)
	}
	return nil
}

func (sc *scenarioContext) thenLastRefundAmountEquals(amtStr string) error {
	if sc.lastRefund == nil {
		return fmt.Errorf("no refund created")
	}
	want, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	if sc.lastRefund.AmountMinor != want {
		return fmt.Errorf("refund amount_minor = %d, want %d", sc.lastRefund.AmountMinor, want)
	}
	return nil
}

func (sc *scenarioContext) thenCreditedRefundShares(n1, a1, n2, a2 string) error {
	if sc.lastRefund == nil {
		return fmt.Errorf("no refund created")
	}
	for _, pair := range []struct{ name, amt string }{{n1, a1}, {n2, a2}} {
		u, err := sc.userByName(pair.name)
		if err != nil {
			return err
		}
		want, err := parseDollarMinor(pair.amt)
		if err != nil {
			return err
		}
		got := sc.lastRefund.CreditedByUser[u.ID]
		if got != want {
			return fmt.Errorf("%s credited = %s, want %s (all=%v)", pair.name, ledger.FormatMinor(got), ledger.FormatMinor(want), sc.lastRefund.CreditedByUser)
		}
	}
	return nil
}

func (sc *scenarioContext) thenRefundDeltaEquals(n1, a1, n2, a2 string) error {
	if sc.lastRefund == nil {
		return fmt.Errorf("no refund created")
	}
	for _, pair := range []struct{ name, amt string }{{n1, a1}, {n2, a2}} {
		u, err := sc.userByName(pair.name)
		if err != nil {
			return err
		}
		want, err := parseDollarMinor(pair.amt)
		if err != nil {
			return err
		}
		l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
		if err != nil {
			return err
		}
		if err := assertOpenCycleNetInvariant(l, u.ID, pair.name); err != nil {
			return err
		}
		found := false
		for _, r := range l.OpenRefunds {
			if r.ID == sc.lastRefund.ID {
				found = true
				if r.UserNetMinor != want {
					return fmt.Errorf("%s refund delta = %s, want %s", pair.name, ledger.FormatSignedMinor(r.UserNetMinor), ledger.FormatSignedMinor(want))
				}
				break
			}
		}
		if !found {
			return fmt.Errorf("%s missing refund %s in open_refunds (%+v)", pair.name, sc.lastRefund.ID, l.OpenRefunds)
		}
	}
	return nil
}

func (sc *scenarioContext) thenRemainingRefundableQty(itemName string, want int) error {
	if sc.lastExpense == nil {
		return fmt.Errorf("no expense in context")
	}
	detail, err := sc.getExpense(sc.activeGroup, sc.lastExpense.ID, sc.activeUserID)
	if err != nil {
		return err
	}
	for _, ri := range detail.RefundableItems {
		if ri.Name == itemName {
			if ri.RemainingQuantity != want {
				return fmt.Errorf("%s remaining_quantity = %d, want %d", itemName, ri.RemainingQuantity, want)
			}
			return nil
		}
	}
	return fmt.Errorf("refundable item %q not found in %+v", itemName, detail.RefundableItems)
}

func (sc *scenarioContext) thenRejectedOnlyRemainingQty(remaining int) error {
	if sc.lastStatus != http.StatusUnprocessableEntity {
		return fmt.Errorf("status = %d, want 422 (body=%s)", sc.lastStatus, string(sc.lastBody))
	}
	wantSub := fmt.Sprintf("only %d remains refundable", remaining)
	if !strings.Contains(string(sc.lastBody), wantSub) {
		return fmt.Errorf("expected error containing %q, got %s", wantSub, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) thenRefundAppearsAboveCheckpoint(cpLabel string) error {
	if sc.lastRefund == nil {
		return fmt.Errorf("no refund created")
	}
	for name, u := range sc.usersByName {
		l, err := sc.getLedger(sc.activeGroup, u.ID, true, "", "")
		if err != nil {
			return err
		}
		if err := assertOpenCycleNetInvariant(l, u.ID, name); err != nil {
			return err
		}
		if l.LatestCheckpoint == nil || l.LatestCheckpoint.Label != cpLabel {
			return fmt.Errorf("%s latest checkpoint = %+v, want %s", name, l.LatestCheckpoint, cpLabel)
		}
		found := false
		for _, r := range l.OpenRefunds {
			if r.ID == sc.lastRefund.ID {
				found = true
			}
		}
		if !found {
			return fmt.Errorf("%s missing refund %s above checkpoint %s (open_refunds=%+v)", name, sc.lastRefund.ID, cpLabel, l.OpenRefunds)
		}
	}
	return nil
}

func (sc *scenarioContext) thenPendingRefundOpenAboveCheckpoint(amtStr, cpLabel string) error {
	wantAmt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	for name, u := range sc.usersByName {
		l, err := sc.getLedger(sc.activeGroup, u.ID, true, "", "")
		if err != nil {
			return err
		}
		if err := assertOpenCycleNetInvariant(l, u.ID, name); err != nil {
			return err
		}
		if l.LatestCheckpoint == nil || l.LatestCheckpoint.Label != cpLabel {
			return fmt.Errorf("%s latest checkpoint = %+v, want %s", name, l.LatestCheckpoint, cpLabel)
		}
		found := false
		for _, r := range l.OpenRefunds {
			if r.Status == "pending" && r.AmountMinor == wantAmt && r.UserNetMinor == 0 {
				found = true
			}
		}
		if !found {
			return fmt.Errorf("%s missing pending %s refund above checkpoint %s (open_refunds=%+v)", name, amtStr, cpLabel, l.OpenRefunds)
		}
	}
	return nil
}

func (sc *scenarioContext) thenSnapshotKeptAtAmount(expDesc, cpLabel, amtStr string) error {
	wantAmt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[expDesc]
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, true, "", "")
	if err != nil {
		return err
	}
	for _, si := range l.SettledItems {
		if si.ExpenseID == expID && si.CheckpointLabel == cpLabel {
			if si.TotalMinor != wantAmt {
				return fmt.Errorf("%s settled snapshot total = %d, want %d", expDesc, si.TotalMinor, wantAmt)
			}
			return nil
		}
	}
	return fmt.Errorf("settled snapshot for %q under %s not found in %+v", expDesc, cpLabel, l.SettledItems)
}

func (sc *scenarioContext) givenAddEqualExpenseWithItemsAndTax(actorName, desc, amtStr, partnerName, taxStr string, tbl *godog.Table) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	partner, err := sc.userByName(partnerName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	taxMinor, err := parseDollarMinor(taxStr)
	if err != nil {
		return err
	}
	items := make([]api.ExpenseItemDTO, 0)
	for _, row := range tableToMaps(tbl) {
		qty, err := strconv.Atoi(row["qty"])
		if err != nil {
			return err
		}
		unitMinor, err := parseDollarMinor(row["unit_price"])
		if err != nil {
			return err
		}
		items = append(items, api.ExpenseItemDTO{
			Name:            row["item"],
			Quantity:        qty,
			AmountMinor:     unitMinor * int64(qty),
			AssignedUserIDs: []string{},
		})
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    "2026-12-18",
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
		"split_mode":      "equal",
		"participants":    []string{actor.ID, partner.ID},
		"tax_minor":       taxMinor,
		"items":           items,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create equal expense with items %q failed (%d): %s", desc, code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[detail.Description] = detail.ID
	return nil
}

func (sc *scenarioContext) whenAttemptRefundLinked(actorName, mode, amtStr, expDesc string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[expDesc]
	if expID == "" {
		return fmt.Errorf("unknown expense %q", expDesc)
	}
	return sc.postRefund(actor.ID, expID, map[string]any{
		"refund_date":  "2026-12-20",
		"mode":         mode,
		"status":       "confirmed",
		"amount_minor": amt,
	}, false)
}

func (sc *scenarioContext) thenRefundRejectedWithStatusAndSubstring(wantStatus int, wantSub string) error {
	if sc.lastStatus != wantStatus {
		return fmt.Errorf("status = %d, want %d (body=%s)", sc.lastStatus, wantStatus, string(sc.lastBody))
	}
	if !strings.Contains(string(sc.lastBody), wantSub) {
		return fmt.Errorf("expected error containing %q, got %s", wantSub, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) givenAddItemizedProportionalRefundExpense(actorName, desc, payerName, taxStr string, tbl *godog.Table) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	payer, err := sc.userByName(payerName)
	if err != nil {
		return err
	}
	tax, err := parseDollarMinor(taxStr)
	if err != nil {
		return err
	}
	items := make([]map[string]any, 0, len(tbl.Rows)-1)
	total := tax
	for _, row := range tbl.Rows[1:] {
		name := strings.TrimSpace(row.Cells[0].Value)
		amt, err := sc.parseOptionalSignedMinor(row.Cells[1].Value)
		if err != nil {
			return err
		}
		mode := strings.TrimSpace(row.Cells[2].Value)
		assignedRaw := strings.TrimSpace(row.Cells[3].Value)
		assignedIDs := []string{}
		if assignedRaw != "" {
			for _, part := range strings.Split(assignedRaw, ",") {
				u, err := sc.userByName(strings.TrimSpace(part))
				if err != nil {
					return err
				}
				assignedIDs = append(assignedIDs, u.ID)
			}
		}
		items = append(items, map[string]any{
			"name":              name,
			"amount_minor":      amt,
			"quantity":          1,
			"allocation_mode":   mode,
			"assigned_user_ids": assignedIDs,
		})
		total += amt
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    "2026-12-20",
		"amount_minor":    total,
		"paid_by_user_id": payer.ID,
		"split_mode":      "itemized",
		"tax_minor":       tax,
		"items":           items,
	}, actor.ID, &detail)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("create proportional itemized expense %q failed (%d): %s %v", desc, code, string(body), err)
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[desc] = detail.ID
	sc.lastRefundableItems = detail.RefundableItems
	return nil
}

func (sc *scenarioContext) thenRefundableItemsExcludes(expDesc, itemName string) error {
	expID := sc.expensesByDesc[expDesc]
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), nil, sc.activeUserID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get expense %q failed (%d): %s %v", expDesc, code, string(body), err)
	}
	for _, ri := range detail.RefundableItems {
		if ri.Name == itemName {
			return fmt.Errorf("expected refundable_items to exclude %q, got %+v", itemName, detail.RefundableItems)
		}
	}
	return nil
}

func (sc *scenarioContext) whenAttemptDirectProportionalItemRefund(actorName, itemName, expDesc string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[expDesc]
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), nil, actor.ID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get expense %q failed (%d): %s %v", expDesc, code, string(body), err)
	}
	var itemID string
	for _, it := range detail.Items {
		if it.Name == itemName {
			itemID = it.ID
			break
		}
	}
	if itemID == "" {
		return fmt.Errorf("item %q not found on %q", itemName, expDesc)
	}
	return sc.postRefund(actor.ID, expID, map[string]any{
		"refund_date": "2026-12-21",
		"mode":        "items",
		"status":      "confirmed",
		"items": []map[string]any{
			{"expense_item_id": itemID, "quantity": 1},
		},
	}, false)
}

func (sc *scenarioContext) whenAttemptItemsRefundNoExplicitAmount(actorName, expDesc string, tbl *godog.Table) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[expDesc]
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), nil, actor.ID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get expense %q failed (%d): %s %v", expDesc, code, string(body), err)
	}
	selections := make([]map[string]any, 0, len(tbl.Rows)-1)
	for _, row := range tbl.Rows[1:] {
		wantName := strings.TrimSpace(row.Cells[0].Value)
		qty, err := strconv.Atoi(strings.TrimSpace(row.Cells[1].Value))
		if err != nil {
			return err
		}
		var itemID string
		for _, it := range detail.Items {
			if it.Name == wantName {
				itemID = it.ID
				break
			}
		}
		if itemID == "" {
			return fmt.Errorf("item %q not found on %q", wantName, expDesc)
		}
		selections = append(selections, map[string]any{"expense_item_id": itemID, "quantity": qty})
	}
	return sc.postRefund(actor.ID, expID, map[string]any{
		"refund_date": "2026-12-21",
		"mode":        "items",
		"status":      "confirmed",
		"items":       selections,
	}, false)
}

func (sc *scenarioContext) whenAddItemsRefundExplicitAmount(actorName, amtStr, expDesc, receiverName string, tbl *godog.Table) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	receiver, err := sc.userByName(receiverName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[expDesc]
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), nil, actor.ID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get expense %q failed (%d): %s %v", expDesc, code, string(body), err)
	}
	selections := make([]map[string]any, 0, len(tbl.Rows)-1)
	for _, row := range tbl.Rows[1:] {
		wantName := strings.TrimSpace(row.Cells[0].Value)
		qty, err := strconv.Atoi(strings.TrimSpace(row.Cells[1].Value))
		if err != nil {
			return err
		}
		var itemID string
		for _, it := range detail.Items {
			if it.Name == wantName {
				itemID = it.ID
				break
			}
		}
		selections = append(selections, map[string]any{"expense_item_id": itemID, "quantity": qty})
	}
	return sc.postRefund(actor.ID, expID, map[string]any{
		"refund_date":         "2026-12-21",
		"mode":                "items",
		"status":              "confirmed",
		"amount_minor":        amt,
		"received_by_user_id": receiver.ID,
		"items":               selections,
	}, true)
}

func (sc *scenarioContext) patchItemAllocationMode(actorID, expID, itemName, newMode string) (int, []byte, error) {
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), nil, actorID, &detail)
	if err != nil || code != http.StatusOK {
		return code, body, fmt.Errorf("get expense failed (%d): %s %v", code, string(body), err)
	}
	items := make([]map[string]any, 0, len(detail.Items))
	for _, it := range detail.Items {
		mode := it.AllocationMode
		assigned := it.AssignedUserIDs
		if it.Name == itemName {
			mode = newMode
			if newMode == "proportional" {
				assigned = []string{}
			}
		}
		items = append(items, map[string]any{
			"id":                it.ID,
			"name":              it.Name,
			"amount_minor":      it.AmountMinor,
			"quantity":          it.Quantity,
			"allocation_mode":   mode,
			"assigned_user_ids": assigned,
		})
	}
	code, body, _, err = sc.do(http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), map[string]any{
		"amount_minor": detail.AmountMinor,
		"tax_minor":    detail.TaxMinor,
		"tip_minor":    detail.TipMinor,
		"items":        items,
	}, actorID)
	return code, body, err
}

func (sc *scenarioContext) whenAttemptSwitchRefundedItemMode(actorName, itemName, expDesc, newMode string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	code, body, err := sc.patchItemAllocationMode(actor.ID, sc.expensesByDesc[expDesc], itemName, newMode)
	if err != nil {
		return err
	}
	sc.lastStatus, sc.lastBody = code, body
	return nil
}

func (sc *scenarioContext) thenRequestFailsHTTPConflict(want int) error {
	if sc.lastStatus != want {
		return fmt.Errorf("expected HTTP %d, got %d: %s", want, sc.lastStatus, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) whenDeleteRefundSwitchModeAndRestore(actorName, itemName, expDesc, newMode string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	if sc.lastRefund == nil {
		return fmt.Errorf("no last refund recorded")
	}
	code, body, _, err := sc.do(http.MethodDelete, fmt.Sprintf("/api/groups/%s/refunds/%s", sc.activeGroup, sc.lastRefund.ID), nil, actor.ID)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("delete refund failed (%d): %s %v", code, string(body), err)
	}
	code, body, err = sc.patchItemAllocationMode(actor.ID, sc.expensesByDesc[expDesc], itemName, newMode)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("switch item mode after refund delete failed (%d): %s %v", code, string(body), err)
	}
	code, body, _, err = sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/refunds/%s/restore", sc.activeGroup, sc.lastRefund.ID), nil, actor.ID)
	if err != nil {
		return err
	}
	sc.lastStatus, sc.lastBody = code, body
	return nil
}

func (sc *scenarioContext) thenRefundRestoreConflictMentioning(wantStatus int, wantSub string) error {
	return sc.thenRefundRejectedWithStatusAndSubstring(wantStatus, wantSub)
}

func (sc *scenarioContext) givenAddCategorizedRefundExpense(actorName, desc, category, date, amtStr, taxStr string, tbl *godog.Table) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	tax, err := parseDollarMinor(taxStr)
	if err != nil {
		return err
	}
	items := make([]map[string]any, 0, len(tbl.Rows)-1)
	for _, row := range tbl.Rows[1:] {
		price, err := sc.parseOptionalSignedMinor(row.Cells[1].Value)
		if err != nil {
			return err
		}
		item := map[string]any{
			"name":              strings.TrimSpace(row.Cells[0].Value),
			"amount_minor":      price,
			"quantity":          1,
			"assigned_user_ids": []string{},
		}
		if cat := strings.TrimSpace(row.Cells[2].Value); cat != "" {
			item["category"] = cat
		}
		items = append(items, item)
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    date,
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
		"category":        category,
		"split_mode":      "equal",
		"participants":    sc.allActiveGroupUserIDs(),
		"tax_minor":       tax,
		"items":           items,
	}, actor.ID, &detail)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("create categorized refund expense %q failed (%d): %s %v", desc, code, string(body), err)
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[desc] = detail.ID
	return nil
}

func (sc *scenarioContext) whenAddItemsRefundOnDateSelecting(actorName, date, expDesc, receiverName string, tbl *godog.Table) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	receiver, err := sc.userByName(receiverName)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[expDesc]
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), nil, actor.ID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get expense %q failed (%d): %s %v", expDesc, code, string(body), err)
	}
	selections := make([]map[string]any, 0, len(tbl.Rows)-1)
	for _, row := range tbl.Rows[1:] {
		wantName := strings.TrimSpace(row.Cells[0].Value)
		qty, err := strconv.Atoi(strings.TrimSpace(row.Cells[1].Value))
		if err != nil {
			return err
		}
		var itemID string
		for _, it := range detail.Items {
			if it.Name == wantName {
				itemID = it.ID
				break
			}
		}
		selections = append(selections, map[string]any{"expense_item_id": itemID, "quantity": qty})
	}
	return sc.postRefund(actor.ID, expID, map[string]any{
		"refund_date":         date,
		"mode":                "items",
		"status":              "confirmed",
		"received_by_user_id": receiver.ID,
		"items":               selections,
	}, true)
}

func (sc *scenarioContext) thenMonthlySpendingTwoCategories(month, net1Str, cat1, net2Str, cat2 string) error {
	want1, err := parseDollarMinor(net1Str)
	if err != nil {
		return err
	}
	want2, err := parseDollarMinor(net2Str)
	if err != nil {
		return err
	}
	var summary api.SpendingSummaryDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/spending?month=%s", sc.activeGroup, month), nil, sc.activeUserID, &summary)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get spending %s failed (%d): %s %v", month, code, string(body), err)
	}
	got := make(map[string]int64, len(summary.ByCategory))
	for _, c := range summary.ByCategory {
		got[c.Category] = c.NetSpendMinor
	}
	if got[cat1] != want1 || got[cat2] != want2 {
		return fmt.Errorf("by_category got %v, want %s=%d %s=%d", got, cat1, want1, cat2, want2)
	}
	return nil
}
