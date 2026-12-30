package bdd_test

import (
	"fmt"
	"net/http"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func registerSettlementSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	// --- 02: Per-user settlement lines & post-settlement edits ---
	ctx.Step(`^"([^"]*)" adds an expense "([^"]*)" on "([^"]*)" for "([^"]*)" paid by "([^"]*)" split equally with "([^"]*)"$`, sc.givenAddExpenseOnDateEqual)
	ctx.Step(`^"([^"]*)" pays "([^"]*)" "([^"]*)" via "([^"]*)" on "([^"]*)"$`, sc.whenRecordSettlement)
	ctx.Step(`^"([^"]*)" still owes "([^"]*)" "([^"]*)"$`, sc.thenUserOwesUserStrict)
	ctx.Step(`^neither "([^"]*)" nor "([^"]*)" has a new settlement line checkpoint$`, sc.thenNeitherHasCheckpoint)
	ctx.Step(`^the "([^"]*)" payment appears inside the open cycle$`, sc.thenPaymentInOpenCycle)
	ctx.Step(`^a Settlement Line checkpoint dated "([^"]*)" is stamped for "([^"]*)" and "([^"]*)"$`, sc.thenCheckpointStampedForBoth)
	ctx.Step(`^the open cycle above the line is empty$`, sc.thenOpenCycleEmpty)
	ctx.Step(`^the net balance for both "([^"]*)" and "([^"]*)" is "([^"]*)"$`, sc.thenBothBalancesEqual)

	ctx.Step(`^"([^"]*)" settles "([^"]*)" via "([^"]*)" on "([^"]*)" creating checkpoint "([^"]*)"$`, sc.givenSettleCreatingCheckpoint)
	ctx.Step(`^"([^"]*)" pays "([^"]*)" "([^"]*)" via "([^"]*)" on "([^"]*)" creating checkpoint "([^"]*)"$`, sc.whenPayCreatingCheckpoint)

	ctx.Step(`^"([^"]*)" adds "([^"]*)" for "([^"]*)" paid by "([^"]*)" split equally \(\$[0-9.]+\s+each\)$`, sc.givenAddExpenseAllMembersEqual)
	ctx.Step(`^"([^"]*)" receives a personal Settlement Line checkpoint dated "([^"]*)" showing "Settled up"$`, sc.thenUserReceivesCheckpoint)
	ctx.Step(`^"([^"]*)" and "([^"]*)" do NOT receive settlement lines because ([^"]+) still owes ([^"]+) "([^"]*)"$`, sc.thenTwoUsersNoCheckpoint)
	ctx.Step(`^"([^"]*)" adds "([^"]*)" for "([^"]*)" paid by "([^"]*)" split equally between "([^"]*)" and "([^"]*)" only$`, sc.whenAddExpenseSubsetEqual)
	ctx.Step(`^"([^"]*)"'s view remains cleanly settled up with no new item above (?:[^"]+)'s line$`, sc.thenUserViewCleanlySettled)
	ctx.Step(`^"([^"]*)" edits "([^"]*)" from "([^"]*)" to "([^"]*)" \(split equally across all three\)$`, sc.whenEditExpenseAmount)
	ctx.Step(`^"([^"]*)" sees an Adjustment card above (?:[^"]+)'s "([^"]*)" line showing (?:[^"]+) owes "([^"]*)" next$`, sc.thenUserSeesAdjustmentOwesNext)
	ctx.Step(`^"OpenCycleNet\(U\) == LifetimeNet\(U\)" holds for "([^"]*)", "([^"]*)", and "([^"]*)"$`, sc.thenOpenCycleMatchesForThree)
	ctx.Step(`^"([^"]*)"'s settled history lists checkpoints "([^"]*)" then "([^"]*)" with triggering payment details:$`, sc.thenSettledHistoryCheckpoints)
	ctx.Step(`^"([^"]*)"'s settled payments under "([^"]*)" include both "([^"]*)" via "([^"]*)" and "([^"]*)" via "([^"]*)"$`, sc.thenSettledPaymentsIncludeBoth)
	ctx.Step(`^"([^"]*)"'s settled adjustments under "([^"]*)" include "([^"]*)" with delta "([^"]*)"$`, sc.thenSettledAdjustmentsInclude)
}

// --- 02: Settlements & Post-Settlement Edits ---

func (sc *scenarioContext) givenAddExpenseOnDateEqual(actorName, desc, date, amount, paidByName, partnerName string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	paidBy, err := sc.userByName(paidByName)
	if err != nil {
		return err
	}
	partner, err := sc.userByName(partnerName)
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
		"expense_date":    date,
		"amount_minor":    amt,
		"paid_by_user_id": paidBy.ID,
		"split_mode":      "equal",
		"participants":    []string{paidBy.ID, partner.ID},
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create expense %q failed (%d): %s", desc, code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[detail.Description] = detail.ID
	sc.expenseRecords[detail.Description] = recordedExpense{ID: detail.ID, AmountMinor: amt, ExpenseDate: date}
	return nil
}

func (sc *scenarioContext) whenRecordSettlement(fromName, toName, amtStr, method, date string) error {
	from, err := sc.userByName(fromName)
	if err != nil {
		return err
	}
	to, err := sc.userByName(toName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	return sc.recordSettlementAPI(from.ID, to.ID, amt, method, date, "")
}

func (sc *scenarioContext) thenNeitherHasCheckpoint(n1, n2 string) error {
	for _, name := range []string{n1, n2} {
		u, err := sc.userByName(name)
		if err != nil {
			return err
		}
		l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
		if err != nil {
			return err
		}
		if len(l.Checkpoints) != 0 {
			return fmt.Errorf("expected no checkpoints for %s, got %d", name, len(l.Checkpoints))
		}
	}
	return nil
}

func (sc *scenarioContext) thenPaymentInOpenCycle(amtStr string) error {
	want, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	for _, st := range l.OpenSettlements {
		if st.AmountMinor == want {
			return nil
		}
	}
	return fmt.Errorf("expected %s payment in open cycle, got %+v", amtStr, l.OpenSettlements)
}

func (sc *scenarioContext) thenCheckpointStampedForBoth(date, n1, n2 string) error {
	for _, name := range []string{n1, n2} {
		u, err := sc.userByName(name)
		if err != nil {
			return err
		}
		l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
		if err != nil {
			return err
		}
		if l.LatestCheckpoint == nil || l.LatestCheckpoint.SettledDate != date {
			return fmt.Errorf("expected checkpoint dated %s for %s, got %+v", date, name, l.LatestCheckpoint)
		}
	}
	return nil
}

func (sc *scenarioContext) thenOpenCycleEmpty() error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenExpenses) != 0 || len(l.OpenAdjustments) != 0 || len(l.OpenSettlements) != 0 {
		return fmt.Errorf("expected empty open cycle, got exp=%d adj=%d st=%d",
			len(l.OpenExpenses), len(l.OpenAdjustments), len(l.OpenSettlements))
	}
	return nil
}

func (sc *scenarioContext) thenBothBalancesEqual(n1, n2, amtStr string) error {
	want, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	for _, name := range []string{n1, n2} {
		found := false
		for _, b := range l.Balances {
			if b.Name == name {
				found = true
				if b.BalanceMinor != want {
					return fmt.Errorf("%s balance = %s, want %s", name, ledger.FormatMinor(b.BalanceMinor), ledger.FormatMinor(want))
				}
			}
		}
		if !found {
			return fmt.Errorf("user %s missing from balances", name)
		}
	}
	return nil
}

func (sc *scenarioContext) givenSettleCreatingCheckpoint(fromName, amtStr, method, date, label string) error {
	from, err := sc.userByName(fromName)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, from.ID, false, "", "")
	if err != nil {
		return err
	}
	var toID string
	for _, b := range l.Balances {
		if b.UserID != from.ID {
			toID = b.UserID
			break
		}
	}
	if toID == "" {
		return fmt.Errorf("could not resolve counterparty for %s", fromName)
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	return sc.recordSettlementAPI(from.ID, toID, amt, method, date, label)
}

func (sc *scenarioContext) whenPayCreatingCheckpoint(fromName, toName, amtStr, method, date, label string) error {
	from, err := sc.userByName(fromName)
	if err != nil {
		return err
	}
	to, err := sc.userByName(toName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	return sc.recordSettlementAPI(from.ID, to.ID, amt, method, date, label)
}

func (sc *scenarioContext) givenAddExpenseAllMembersEqual(actorName, desc, amtStr, paidByName string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	paidBy, err := sc.userByName(paidByName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    "2026-12-10",
		"amount_minor":    amt,
		"paid_by_user_id": paidBy.ID,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create expense %q failed (%d): %s", desc, code, string(body))
	}
	sc.expensesByDesc[detail.Description] = detail.ID
	return nil
}

func (sc *scenarioContext) thenUserReceivesCheckpoint(userName, date string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
	if err != nil {
		return err
	}
	if l.LatestCheckpoint == nil || l.LatestCheckpoint.SettledDate != date {
		return fmt.Errorf("expected checkpoint dated %s for %s, got %+v", date, userName, l.LatestCheckpoint)
	}
	if l.YourBalanceMinor != 0 {
		return fmt.Errorf("expected %s balance = $0.00, got %s", userName, ledger.FormatMinor(l.YourBalanceMinor))
	}
	return nil
}

func (sc *scenarioContext) thenTwoUsersNoCheckpoint(n1, n2, debtorName, creditorName, expectedOwed string) error {
	for _, name := range []string{n1, n2} {
		u, err := sc.userByName(name)
		if err != nil {
			return err
		}
		l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
		if err != nil {
			return err
		}
		if l.LatestCheckpoint != nil {
			return fmt.Errorf("expected NO checkpoint for %s, got %+v", name, l.LatestCheckpoint)
		}
	}
	return sc.thenUserOwesUserStrict(debtorName, creditorName, expectedOwed)
}

func (sc *scenarioContext) whenAddExpenseSubsetEqual(actorName, desc, amtStr, paidByName, p1, p2 string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	paidBy, err := sc.userByName(paidByName)
	if err != nil {
		return err
	}
	u1, err := sc.userByName(p1)
	if err != nil {
		return err
	}
	u2, err := sc.userByName(p2)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    "2026-12-16",
		"amount_minor":    amt,
		"paid_by_user_id": paidBy.ID,
		"split_mode":      "equal",
		"participants":    []string{u1.ID, u2.ID},
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create subset expense failed (%d): %s", code, string(body))
	}
	sc.expensesByDesc[detail.Description] = detail.ID
	return nil
}

func (sc *scenarioContext) thenUserViewCleanlySettled(userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
	if err != nil {
		return err
	}
	var involvedExps, involvedRefs, involvedSts int
	for _, exp := range l.OpenExpenses {
		if exp.CallerInvolved || exp.UserNetMinor != 0 {
			involvedExps++
		}
	}
	for _, ref := range l.OpenRefunds {
		if ref.CallerInvolved || ref.UserNetMinor != 0 {
			involvedRefs++
		}
	}
	for _, st := range l.OpenSettlements {
		if st.CallerInvolved || st.DeltaMinor != 0 {
			involvedSts++
		}
	}
	if involvedExps != 0 || involvedRefs != 0 || len(l.OpenAdjustments) != 0 || involvedSts != 0 || l.YourBalanceMinor != 0 || l.OpenCycleNetMinor != 0 {
		return fmt.Errorf("expected %s cleanly settled, got bal=%d openNet=%d exp=%d ref=%d adj=%d st=%d",
			userName, l.YourBalanceMinor, l.OpenCycleNetMinor, involvedExps, involvedRefs, len(l.OpenAdjustments), involvedSts)
	}
	return nil
}

func (sc *scenarioContext) thenUserSeesAdjustmentOwesNext(userName, date, amtStr string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	wantAbs, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenAdjustments) != 1 {
		return fmt.Errorf("expected 1 adjustment for %s, got %d", userName, len(l.OpenAdjustments))
	}
	a := l.OpenAdjustments[0]
	if a.BaselineSettledDate != date || a.DeltaMinor != -wantAbs {
		return fmt.Errorf("adjustment mismatch for %s: date=%s delta=%d (want %s, %d)",
			userName, a.BaselineSettledDate, a.DeltaMinor, date, -wantAbs)
	}
	return nil
}

func (sc *scenarioContext) thenOpenCycleMatchesForThree(n1, n2, n3 string) error {
	for _, name := range []string{n1, n2, n3} {
		u, err := sc.userByName(name)
		if err != nil {
			return err
		}
		l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
		if err != nil {
			return err
		}
		if err := assertOpenCycleNetInvariant(l, u.ID, name); err != nil {
			return err
		}
	}
	return nil
}

func (sc *scenarioContext) thenSettledHistoryCheckpoints(userName, firstLabel, secondLabel string, tbl *godog.Table) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, true, "", "")
	if err != nil {
		return err
	}
	if len(l.Checkpoints) != 2 {
		return fmt.Errorf("%s checkpoints len = %d, want 2 (%+v)", userName, len(l.Checkpoints), l.Checkpoints)
	}
	if l.Checkpoints[0].Label != firstLabel || l.Checkpoints[1].Label != secondLabel {
		return fmt.Errorf("%s checkpoint order = [%s, %s], want [%s, %s]",
			userName, l.Checkpoints[0].Label, l.Checkpoints[1].Label, firstLabel, secondLabel)
	}
	if l.LatestCheckpoint == nil || l.LatestCheckpoint.ID != l.Checkpoints[0].ID || l.LatestCheckpoint.Settlement == nil {
		return fmt.Errorf("%s latest_checkpoint missing or lacks triggering settlement: %+v", userName, l.LatestCheckpoint)
	}
	rows := tableToMaps(tbl)
	if len(rows) != len(l.Checkpoints) {
		return fmt.Errorf("expected %d table rows, got %d", len(l.Checkpoints), len(rows))
	}
	for i, row := range rows {
		cp := l.Checkpoints[i]
		if cp.Settlement == nil {
			return fmt.Errorf("%s checkpoint %s missing triggering settlement", userName, cp.Label)
		}
		wantAmt, err := parseDollarMinor(row["amount"])
		if err != nil {
			return err
		}
		if cp.Label != row["label"] ||
			cp.SettledDate != row["date"] ||
			cp.Settlement.FromName != row["from"] ||
			cp.Settlement.ToName != row["to"] ||
			cp.Settlement.AmountMinor != wantAmt ||
			cp.Settlement.Method != row["method"] {
			return fmt.Errorf("checkpoint %d mismatch: got label=%s date=%s settlement=%+v; want %+v",
				i, cp.Label, cp.SettledDate, cp.Settlement, row)
		}
	}
	return nil
}

func (sc *scenarioContext) thenSettledPaymentsIncludeBoth(userName, cpLabel, amt1Str, method1, amt2Str, method2 string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	amt1, err := parseDollarMinor(amt1Str)
	if err != nil {
		return err
	}
	amt2, err := parseDollarMinor(amt2Str)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, true, "", "")
	if err != nil {
		return err
	}
	var match1ID, match2ID string
	for _, st := range l.SettledSettlements {
		if st.CheckpointLabel != cpLabel {
			if (st.AmountMinor == amt1 && st.Method == method1) || (st.AmountMinor == amt2 && st.Method == method2) {
				return fmt.Errorf("%s payment (%s %s) unexpectedly appeared under checkpoint %s instead of %s",
					userName, ledger.FormatMinor(st.AmountMinor), st.Method, st.CheckpointLabel, cpLabel)
			}
			continue
		}
		if match1ID == "" && st.ID != match2ID && st.AmountMinor == amt1 && st.Method == method1 {
			match1ID = st.ID
			continue
		}
		if match2ID == "" && st.ID != match1ID && st.AmountMinor == amt2 && st.Method == method2 {
			match2ID = st.ID
			continue
		}
	}
	if match1ID == "" || match2ID == "" || match1ID == match2ID {
		return fmt.Errorf("%s settled_settlements under %s missing two distinct expected payments (%s %s: %q, %s %s: %q): %+v",
			userName, cpLabel, amt1Str, method1, match1ID, amt2Str, method2, match2ID, l.SettledSettlements)
	}
	return nil
}

func (sc *scenarioContext) thenSettledAdjustmentsInclude(userName, cpLabel, desc, deltaStr string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	wantDelta, err := parseDollarMinor(deltaStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, true, "", "")
	if err != nil {
		return err
	}
	for _, adj := range l.SettledAdjustments {
		if adj.SettledCheckpointLabel == cpLabel && adj.Description == desc && adj.DeltaMinor == wantDelta {
			return nil
		}
	}
	return fmt.Errorf("%s settled_adjustments under %s missing %q delta %s: %+v",
		userName, cpLabel, desc, deltaStr, l.SettledAdjustments)
}
