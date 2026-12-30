package bdd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func registerAdjustmentSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	ctx.Step(`^"([^"]*)" previews editing "([^"]*)" from "([^"]*)" to "([^"]*)"$`, sc.whenPreviewEditExpense)
	ctx.Step(`^the edit preview warns that an Adjustment card will appear above the "([^"]*)" settlement line$`, sc.thenPreviewWarnsAboveLine)
	ctx.Step(`^the preview shows already settled "([^"]*)", updated "([^"]*)", and will settle next "([^"]*)" for "([^"]*)"$`, sc.thenPreviewShowsValues)
	ctx.Step(`^"([^"]*)" saves the edit to "([^"]*)"$`, sc.whenSaveEditToAmount)
	ctx.Step(`^below checkpoint "([^"]*)", "([^"]*)" still displays its locked snapshot total "([^"]*)" with badge "([^"]*)"$`, sc.thenSnapshotLockedWithBadge)
	ctx.Step(`^above checkpoint "([^"]*)", one Adjustment card for "([^"]*)" shows:$`, sc.thenAdjustmentCardShowsTable)
	ctx.Step(`^the open cycle sum equals each user's lifetime net balance$`, sc.thenOpenCycleMatchesLifetimeAll)

	ctx.Step(`^"([^"]*)" clicks "([^"]*)" from below checkpoint "([^"]*)"$`, sc.whenUserOpensExpenseDetailFirst)
	ctx.Step(`^the Item Detail & History view shows:$`, sc.thenItemDetailHistoryShows)
	ctx.Step(`^"([^"]*)" closes it and clicks the "([^"]*)" Adjustment card above checkpoint "([^"]*)"$`, sc.whenUserOpensExpenseDetailSecond)
	ctx.Step(`^the exact same complete Item Detail & History view opens$`, sc.thenBothItemDetailViewsMatch)

	ctx.Step(`^"([^"]*)" edits "([^"]*)" a second time from "([^"]*)" to "([^"]*)"$`, sc.whenEditExpenseAmount)
	ctx.Step(`^exactly one Adjustment card for "([^"]*)" appears above checkpoint "([^"]*)"$`, sc.thenExactlyOneAdjustmentCard)
	ctx.Step(`^that card shows already settled "([^"]*)", updated to "([^"]*)", and will settle next "([^"]*)" for "([^"]*)"$`, sc.thenAdjustmentCardValuesForUser)
	ctx.Step(`^the item's full activity history contains both individual edits \("([^"]*)" and "([^"]*)"\)$`, sc.thenHistoryContainsBothEdits)

	ctx.Step(`^"([^"]*)" edits "([^"]*)" back to "([^"]*)"$`, sc.whenRevertExpenseToAmount)
	ctx.Step(`^the open Adjustment card above checkpoint "([^"]*)" is removed$`, sc.thenOpenAdjustmentRemoved)
	ctx.Step(`^both users' balances return to "([^"]*)"$`, sc.thenAllBalancesEqualValue)

	ctx.Step(`^a "Reversal" adjustment appears above checkpoint "([^"]*)" showing already settled "([^"]*)", updated "([^"]*)", and will settle next "([^"]*)" for "([^"]*)"$`, sc.thenReversalAdjustmentShows)
	ctx.Step(`^"([^"]*)" restores "([^"]*)" from the Activity Log$`, sc.whenRestoreExpense)
	ctx.Step(`^the Reversal adjustment disappears and balances return to "([^"]*)"$`, sc.thenReversalDisappearsAndZero)

	ctx.Step(`^the new Adjustment card above checkpoint "([^"]*)" anchors to already settled "([^"]*)" \(not "([^"]*)"\)$`, sc.thenAdjustmentAnchorsTo)
	ctx.Step(`^shows updated to "([^"]*)" and will settle next "([^"]*)" for "([^"]*)"$`, sc.thenAdjustmentShowsUpdatedAndDelta)

	ctx.Step(`^"([^"]*)" adds an expense "([^"]*)" dated "([^"]*)" for "([^"]*)" split equally$`, sc.whenAddBackdatedExpense)
	ctx.Step(`^"([^"]*)" appears above checkpoint "([^"]*)" as backdated$`, sc.thenExpenseAppearsBackdated)
}

func (sc *scenarioContext) whenPreviewEditExpense(actorName, desc, _, newAmtStr string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[desc]
	amt, err := parseDollarMinor(newAmtStr)
	if err != nil {
		return err
	}
	var preview api.EditPreviewResponse
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/preview-edit", sc.activeGroup, expID), map[string]any{
		"amount_minor": amt,
	}, actor.ID, &preview)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("preview edit failed (%d): %s", code, string(body))
	}
	sc.lastPreview = &preview
	sc.lastExpense = &api.ExpenseDetailDTO{ID: expID, Description: desc}
	return nil
}

func (sc *scenarioContext) thenPreviewWarnsAboveLine(settledDate string) error {
	if sc.lastPreview == nil || sc.lastPreview.CallerPreview == nil {
		return fmt.Errorf("expected caller preview")
	}
	if !sc.lastPreview.CallerPreview.CreatesOrUpdatesAdjustment {
		return fmt.Errorf("expected CreatesOrUpdatesAdjustment = true")
	}
	if sc.lastPreview.CallerPreview.BaselineSettledDate != settledDate {
		return fmt.Errorf("baseline settled date = %q, want %q", sc.lastPreview.CallerPreview.BaselineSettledDate, settledDate)
	}
	return nil
}

func (sc *scenarioContext) thenPreviewShowsValues(settledStr, updatedStr, deltaStr, userName string) error {
	wSettled, err := parseDollarMinor(settledStr)
	if err != nil {
		return err
	}
	wUpdated, err := parseDollarMinor(updatedStr)
	if err != nil {
		return err
	}
	wDelta, err := parseDollarMinor(deltaStr)
	if err != nil {
		return err
	}
	for _, p := range sc.lastPreview.Previews {
		if p.AffectedUserName == userName {
			if p.AlreadySettledTotalMinor != wSettled || p.UpdatedTotalMinor != wUpdated || p.WillSettleNextDeltaMinor != wDelta {
				return fmt.Errorf("preview mismatch for %s: got settled=%d updated=%d delta=%d; want %d %d %d",
					userName, p.AlreadySettledTotalMinor, p.UpdatedTotalMinor, p.WillSettleNextDeltaMinor, wSettled, wUpdated, wDelta)
			}
			return nil
		}
	}
	return fmt.Errorf("no preview entry for %s", userName)
}

func (sc *scenarioContext) whenSaveEditToAmount(actorName, newAmtStr string) error {
	return sc.whenEditExpenseAmount(actorName, sc.lastExpense.Description, "", newAmtStr)
}

func (sc *scenarioContext) thenSnapshotLockedWithBadge(label, desc, settledStr, badge string) error {
	wantTotal, err := parseDollarMinor(settledStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, true, "", "")
	if err != nil {
		return err
	}
	for _, si := range l.SettledItems {
		if si.Description == desc && si.CheckpointLabel == label {
			if si.TotalMinor != wantTotal {
				return fmt.Errorf("snapshot total = %s, want %s", ledger.FormatMinor(si.TotalMinor), ledger.FormatMinor(wantTotal))
			}
			gotBadge := fmt.Sprintf("Adjusted %s above line", ledger.FormatSignedMinor(si.AdjustedDeltaMinor))
			if gotBadge != badge {
				return fmt.Errorf("badge = %q, want %q", gotBadge, badge)
			}
			return nil
		}
	}
	return fmt.Errorf("settled snapshot %q under %s not found in %+v", desc, label, l.SettledItems)
}

func (sc *scenarioContext) thenAdjustmentCardShowsTable(label, desc string, tbl *godog.Table) error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	var matching []api.AdjustmentDTO
	for _, a := range l.OpenAdjustments {
		if a.Description == desc && a.BaselineCheckpointLabel == label {
			matching = append(matching, a)
		}
	}
	if len(matching) != 1 {
		return fmt.Errorf("expected 1 adjustment card for %q above %s, got %d", desc, label, len(matching))
	}
	adj := matching[0]
	if adj.Kind != "edit" {
		return fmt.Errorf("adjustment kind = %q, want \"edit\"", adj.Kind)
	}
	rows := tableToMaps(tbl)
	if len(rows) == 0 {
		return fmt.Errorf("expected adjustment card table rows")
	}
	for _, row := range rows {
		switch row["field"] {
		case "Already settled":
			want := fmt.Sprintf("%s (%s)", ledger.FormatMinor(adj.BaselineTotalMinor), ledger.FormatMinor(adj.BaselineUserNetMinor))
			if want != row["value"] {
				return fmt.Errorf("Already settled = %q, want %q", want, row["value"])
			}
		case "Updated to":
			want := fmt.Sprintf("%s (%s)", ledger.FormatMinor(adj.UpdatedTotalMinor), ledger.FormatMinor(adj.UpdatedUserNetMinor))
			if want != row["value"] {
				return fmt.Errorf("Updated to = %q, want %q", want, row["value"])
			}
		case "Will settle next":
			want := ledger.FormatSignedMinor(adj.DeltaMinor)
			if want != row["value"] {
				return fmt.Errorf("Will settle next = %q, want %q", want, row["value"])
			}
		default:
			return fmt.Errorf("unknown adjustment card field %q", row["field"])
		}
	}
	return nil
}

func (sc *scenarioContext) thenOpenCycleMatchesLifetimeAll() error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.Balances) == 0 {
		return fmt.Errorf("expected non-empty balances")
	}
	for _, b := range l.Balances {
		ul, err := sc.getLedger(sc.activeGroup, b.UserID, false, "", "")
		if err != nil {
			return err
		}
		if err := assertOpenCycleNetInvariant(ul, b.UserID, b.Name); err != nil {
			return err
		}
	}
	return nil
}

func (sc *scenarioContext) whenUserOpensExpenseDetailFirst(userName, desc, cpLabel string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, true, "", "")
	if err != nil {
		return err
	}
	var expID string
	for _, si := range l.SettledItems {
		if si.Description == desc && si.CheckpointLabel == cpLabel {
			expID = si.ExpenseID
			break
		}
	}
	if expID == "" {
		return fmt.Errorf("settled item %q under checkpoint %s not found for %s", desc, cpLabel, userName)
	}
	detail, err := sc.getExpense(sc.activeGroup, expID, u.ID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	sc.firstExpID = expID
	sc.lastExpense = detail
	sc.firstViewJSON = raw
	return nil
}

func (sc *scenarioContext) thenItemDetailHistoryShows(tbl *godog.Table) error {
	rows := tableToMaps(tbl)
	if len(sc.lastExpense.History) != len(rows) {
		return fmt.Errorf("history len = %d, want %d (got %+v)", len(sc.lastExpense.History), len(rows), sc.lastExpense.History)
	}
	for i, row := range rows {
		if sc.lastExpense.History[i].Event != row["event"] {
			return fmt.Errorf("history[%d].event = %q, want %q", i, sc.lastExpense.History[i].Event, row["event"])
		}
		if sc.lastExpense.History[i].Detail != row["detail"] {
			return fmt.Errorf("history[%d].detail = %q, want %q", i, sc.lastExpense.History[i].Detail, row["detail"])
		}
	}
	return nil
}

func (sc *scenarioContext) whenUserOpensExpenseDetailSecond(userName, desc, cpLabel string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
	if err != nil {
		return err
	}
	var expID string
	for _, adj := range l.OpenAdjustments {
		if adj.Description == desc && adj.BaselineCheckpointLabel == cpLabel {
			expID = adj.ExpenseID
			break
		}
	}
	if expID == "" {
		return fmt.Errorf("adjustment card %q above checkpoint %s not found for %s", desc, cpLabel, userName)
	}
	detail, err := sc.getExpense(sc.activeGroup, expID, u.ID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	sc.secondExpID = expID
	sc.secondViewJSON = raw
	return nil
}

func (sc *scenarioContext) thenBothItemDetailViewsMatch() error {
	if sc.firstExpID == "" || sc.secondExpID == "" {
		return fmt.Errorf("missing expense ID(s) from ledger links: first=%q second=%q", sc.firstExpID, sc.secondExpID)
	}
	if sc.firstExpID != sc.secondExpID {
		return fmt.Errorf("settled item expense_id (%q) != adjustment card expense_id (%q)", sc.firstExpID, sc.secondExpID)
	}
	if string(sc.firstViewJSON) != string(sc.secondViewJSON) {
		return fmt.Errorf("item detail views differ:\nfirst:  %s\nsecond: %s", string(sc.firstViewJSON), string(sc.secondViewJSON))
	}
	return nil
}

func (sc *scenarioContext) thenExactlyOneAdjustmentCard(desc, label string) error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	count := 0
	for _, a := range l.OpenAdjustments {
		if a.Description == desc && a.BaselineCheckpointLabel == label {
			count++
		}
	}
	if count != 1 {
		return fmt.Errorf("expected exactly 1 adjustment for %q above %s, got %d", desc, label, count)
	}
	return nil
}

func (sc *scenarioContext) thenAdjustmentCardValuesForUser(settledStr, updatedStr, deltaStr, userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	wSettled, err := parseDollarMinor(settledStr)
	if err != nil {
		return err
	}
	wUpdated, err := parseDollarMinor(updatedStr)
	if err != nil {
		return err
	}
	wDelta, err := parseDollarMinor(deltaStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenAdjustments) != 1 {
		return fmt.Errorf("expected 1 open adjustment for %s, got %d", userName, len(l.OpenAdjustments))
	}
	a := l.OpenAdjustments[0]
	if a.BaselineTotalMinor != wSettled || a.UpdatedTotalMinor != wUpdated || a.DeltaMinor != wDelta {
		return fmt.Errorf("adjustment mismatch: got settled=%d updated=%d delta=%d; want %d %d %d",
			a.BaselineTotalMinor, a.UpdatedTotalMinor, a.DeltaMinor, wSettled, wUpdated, wDelta)
	}
	return nil
}

func (sc *scenarioContext) thenHistoryContainsBothEdits(edit1, edit2 string) error {
	detail, err := sc.getExpense(sc.activeGroup, sc.lastExpense.ID, sc.activeUserID)
	if err != nil {
		return err
	}
	found1, found2 := false, false
	for _, h := range detail.History {
		if strings.Contains(h.Summary, edit1) {
			found1 = true
		}
		if strings.Contains(h.Summary, edit2) {
			found2 = true
		}
	}
	if !found1 || !found2 {
		return fmt.Errorf("expected history to contain %q and %q, got %+v", edit1, edit2, detail.History)
	}
	return nil
}

func (sc *scenarioContext) whenRevertExpenseToAmount(actorName, desc, amtStr string) error {
	return sc.whenEditExpenseAmount(actorName, desc, "", amtStr)
}

func (sc *scenarioContext) thenOpenAdjustmentRemoved(label string) error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	for _, a := range l.OpenAdjustments {
		if a.BaselineCheckpointLabel == label {
			return fmt.Errorf("expected adjustment above %s to be removed, found %+v", label, a)
		}
	}
	return nil
}

func (sc *scenarioContext) thenAllBalancesEqualValue(amtStr string) error {
	want, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.Balances) == 0 {
		return fmt.Errorf("expected non-empty balances")
	}
	for _, b := range l.Balances {
		if b.BalanceMinor != want {
			return fmt.Errorf("%s balance = %s, want %s", b.Name, ledger.FormatMinor(b.BalanceMinor), ledger.FormatMinor(want))
		}
	}
	return nil
}

func (sc *scenarioContext) thenReversalAdjustmentShows(label, settledStr, updatedStr, deltaStr, userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	wSettled, err := parseDollarMinor(settledStr)
	if err != nil {
		return err
	}
	wUpdated, err := parseDollarMinor(updatedStr)
	if err != nil {
		return err
	}
	wDelta, err := parseDollarMinor(deltaStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenAdjustments) != 1 {
		return fmt.Errorf("expected 1 reversal adjustment, got %d", len(l.OpenAdjustments))
	}
	a := l.OpenAdjustments[0]
	if a.Kind != "reversal" || a.BaselineCheckpointLabel != label ||
		a.BaselineTotalMinor != wSettled || a.UpdatedTotalMinor != wUpdated || a.DeltaMinor != wDelta {
		return fmt.Errorf("unexpected reversal adjustment: %+v", a)
	}
	return nil
}

func (sc *scenarioContext) whenRestoreExpense(actorName, desc string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/restore", sc.activeGroup, sc.expensesByDesc[desc]), nil, actor.ID, nil)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("restore failed (%d): %s", code, string(body))
	}
	return nil
}

func (sc *scenarioContext) thenReversalDisappearsAndZero(amtStr string) error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenAdjustments) != 0 {
		return fmt.Errorf("expected 0 open adjustments, got %d", len(l.OpenAdjustments))
	}
	return sc.thenAllBalancesEqualValue(amtStr)
}

func (sc *scenarioContext) thenAdjustmentAnchorsTo(label, anchoredStr, _ string) error {
	want, err := parseDollarMinor(anchoredStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenAdjustments) != 1 {
		return fmt.Errorf("expected 1 open adjustment above %s, got %d", label, len(l.OpenAdjustments))
	}
	a := l.OpenAdjustments[0]
	if a.BaselineCheckpointLabel != label || a.BaselineTotalMinor != want {
		return fmt.Errorf("adjustment anchored to %s @ %s, want %s @ %s",
			a.BaselineCheckpointLabel, ledger.FormatMinor(a.BaselineTotalMinor), label, ledger.FormatMinor(want))
	}
	return nil
}

func (sc *scenarioContext) thenAdjustmentShowsUpdatedAndDelta(updatedStr, deltaStr, userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	wUpdated, err := parseDollarMinor(updatedStr)
	if err != nil {
		return err
	}
	wDelta, err := parseDollarMinor(deltaStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenAdjustments) != 1 {
		return fmt.Errorf("expected 1 open adjustment, got %d", len(l.OpenAdjustments))
	}
	a := l.OpenAdjustments[0]
	if a.UpdatedTotalMinor != wUpdated || a.DeltaMinor != wDelta {
		return fmt.Errorf("got updated=%d delta=%d, want %d %d", a.UpdatedTotalMinor, a.DeltaMinor, wUpdated, wDelta)
	}
	return nil
}

func (sc *scenarioContext) whenAddBackdatedExpense(actorName, desc, date, amtStr string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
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
		"expense_date":    date,
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create backdated expense failed (%d): %s", code, string(body))
	}
	sc.expensesByDesc[detail.Description] = detail.ID
	return nil
}

func (sc *scenarioContext) thenExpenseAppearsBackdated(desc, label string) error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if l.LatestCheckpoint == nil || l.LatestCheckpoint.Label != label {
		return fmt.Errorf("expected latest checkpoint %s, got %+v", label, l.LatestCheckpoint)
	}
	for _, e := range l.OpenExpenses {
		if e.Description == desc {
			if !e.IsBackdated {
				return fmt.Errorf("expected %q to have is_backdated=true", desc)
			}
			return nil
		}
	}
	return fmt.Errorf("expected %q in open expenses", desc)
}
