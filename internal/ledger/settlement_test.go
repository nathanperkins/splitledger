package ledger

import (
	"math"
	"reflect"
	"testing"
)

func newHouseholdState(t *testing.T) *GroupState {
	t.Helper()
	st, err := NewGroupState([]string{"Alex", "Sam"})
	if err != nil {
		t.Fatalf("NewGroupState error: %v", err)
	}
	// Background from specs/02_settlement_lines_and_edits.feature:
	// Sushi Dinner: $100.00 paid by Alex, equal ($50/$50) on 2026-12-10
	// Electric Bill: $40.00 paid by Sam, equal ($20/$20) on 2026-12-08
	// Net: Alex +$30.00, Sam -$30.00
	if err := st.AddExpense(Expense{
		ID:           "sushi",
		Description:  "Sushi Dinner",
		ExpenseDate:  "2026-12-10",
		AmountCents:  10000,
		Currency:     DefaultCurrency,
		PaidByUserID: "Alex",
		OwedByUser:   map[string]int64{"Alex": 5000, "Sam": 5000},
	}); err != nil {
		t.Fatalf("AddExpense sushi: %v", err)
	}
	if err := st.AddExpense(Expense{
		ID:           "electric",
		Description:  "Electric Bill",
		ExpenseDate:  "2026-12-08",
		AmountCents:  4000,
		Currency:     DefaultCurrency,
		PaidByUserID: "Sam",
		OwedByUser:   map[string]int64{"Alex": 2000, "Sam": 2000},
	}); err != nil {
		t.Fatalf("AddExpense electric: %v", err)
	}
	return st
}

func assertOpenMatchesLifetime(t *testing.T, st *GroupState, members ...string) {
	t.Helper()
	bals := st.LifetimeBalances()
	for _, u := range members {
		view, err := st.OpenCycleView(u)
		if err != nil {
			t.Fatalf("OpenCycleView(%s): %v", u, err)
		}
		if view.OpenCycleNetCents != bals[u] {
			t.Fatalf("OpenCycleNet(%s) = %d != LifetimeNet(%s) = %d", u, view.OpenCycleNetCents, u, bals[u])
		}
	}
}

func TestSpec02_PartialPaymentAndFullSettlement(t *testing.T) {
	st := newHouseholdState(t)

	// Partial payment $10.00 stays in open cycle, no checkpoint.
	cps, err := st.RecordSettlement(Settlement{
		ID: "s1", FromUserID: "Sam", ToUserID: "Alex", AmountCents: 1000, Method: "venmo", SettledDate: "2026-12-12",
	})
	if err != nil {
		t.Fatalf("RecordSettlement s1: %v", err)
	}
	if len(cps) != 0 {
		t.Fatalf("expected 0 checkpoints on partial payment, got %+v", cps)
	}
	bals := st.LifetimeBalances()
	if bals["Alex"] != 2000 || bals["Sam"] != -2000 {
		t.Fatalf("balances = %v, want Alex=2000, Sam=-2000", bals)
	}
	alexView, _ := st.OpenCycleView("Alex")
	if len(alexView.OpenSettlements) != 1 || alexView.OpenSettlements[0].AmountCents != 1000 {
		t.Fatalf("expected partial payment in Alex's open cycle, got %+v", alexView.OpenSettlements)
	}
	assertOpenMatchesLifetime(t, st, "Alex", "Sam")

	// Remaining $20.00 settles both users to 0 and stamps checkpoints for both.
	cps, err = st.RecordSettlement(Settlement{
		ID: "s2", FromUserID: "Sam", ToUserID: "Alex", AmountCents: 2000, Method: "venmo", SettledDate: "2026-12-15",
	})
	if err != nil {
		t.Fatalf("RecordSettlement s2: %v", err)
	}
	if len(cps) != 2 {
		t.Fatalf("expected 2 checkpoints, got %+v", cps)
	}
	for _, u := range []string{"Alex", "Sam"} {
		view, _ := st.OpenCycleView(u)
		if view.LatestCheckpoint == nil || view.LatestCheckpoint.SettledDate != "2026-12-15" {
			t.Fatalf("missing checkpoint for %s: %+v", u, view.LatestCheckpoint)
		}
		if len(view.OpenExpenses) != 0 || len(view.OpenAdjustments) != 0 || len(view.OpenSettlements) != 0 || view.OpenCycleNetCents != 0 {
			t.Fatalf("expected empty open cycle for %s, got %+v", u, view)
		}
	}
}

func TestSpec02_EditPreviewDoubleEditRevert(t *testing.T) {
	st := newHouseholdState(t)
	cps, err := st.RecordSettlement(Settlement{
		ID: "s1", FromUserID: "Sam", ToUserID: "Alex", AmountCents: 3000, Method: "venmo", SettledDate: "2026-12-15",
	})
	if err != nil {
		t.Fatalf("RecordSettlement: %v", err)
	}
	alexCP := cps[0]
	if alexCP.UserID != "Alex" {
		alexCP = cps[1]
	}

	// Preview edit Sushi $100 -> $120.
	edit120 := Expense{
		ID:           "sushi",
		Description:  "Sushi Dinner",
		ExpenseDate:  "2026-12-10",
		AmountCents:  12000,
		PaidByUserID: "Alex",
		OwedByUser:   map[string]int64{"Alex": 6000, "Sam": 6000},
	}
	previews, err := st.PreviewEditExpense(edit120)
	if err != nil {
		t.Fatalf("PreviewEditExpense: %v", err)
	}
	if len(previews) != 2 {
		t.Fatalf("expected 2 previews, got %+v", previews)
	}
	if previews[0].AffectedUserID != "Alex" ||
		previews[0].BaselineSettledDate != "2026-12-15" ||
		previews[0].AlreadySettledTotalCents != 10000 ||
		previews[0].AlreadySettledUserNetCents != 5000 ||
		previews[0].UpdatedTotalCents != 12000 ||
		previews[0].UpdatedUserNetCents != 6000 ||
		previews[0].WillSettleNextDeltaCents != 1000 ||
		!previews[0].CreatesOrUpdatesAdjustment ||
		previews[0].RemovesExistingAdjustment {
		t.Fatalf("unexpected Alex preview: %+v", previews[0])
	}
	if previews[1].AffectedUserID != "Sam" || previews[1].WillSettleNextDeltaCents != -1000 {
		t.Fatalf("unexpected Sam preview: %+v", previews[1])
	}
	// Preview must not mutate state.
	if len(st.OpenAdjustmentsForUser("Alex")) != 0 {
		t.Fatal("PreviewEditExpense mutated state")
	}

	// Save edit 1 ($120).
	if err := st.UpdateExpense(edit120); err != nil {
		t.Fatalf("UpdateExpense edit120: %v", err)
	}
	// Locked snapshot below C1 stays $100.
	snaps := st.SnapshotsForCheckpoint(alexCP.ID)
	var sushiSnap ExpenseUserSnapshot
	for _, s := range snaps {
		if s.ExpenseID == "sushi" {
			sushiSnap = s
		}
	}
	if sushiSnap.TotalCents != 10000 || sushiSnap.UserNetCents != 5000 {
		t.Fatalf("snapshot mutated: %+v", sushiSnap)
	}
	// Mutating returned snapshot map must not affect internal snapshot.
	sushiSnap.OwedByUser["Alex"] = 999999
	for _, s := range st.SnapshotsForCheckpoint(alexCP.ID) {
		if s.ExpenseID == "sushi" && s.OwedByUser["Alex"] != 5000 {
			t.Fatal("SnapshotsForCheckpoint returned non-defensive map")
		}
	}

	assertOpenMatchesLifetime(t, st, "Alex", "Sam")

	// Double edit Sushi $120 -> $140: still ONE combined adjustment anchored to $100.
	edit140 := Expense{
		ID:           "sushi",
		Description:  "Sushi Dinner",
		ExpenseDate:  "2026-12-10",
		AmountCents:  14000,
		PaidByUserID: "Alex",
		OwedByUser:   map[string]int64{"Alex": 7000, "Sam": 7000},
	}
	if err := st.UpdateExpense(edit140); err != nil {
		t.Fatalf("UpdateExpense edit140: %v", err)
	}
	alexAdjs := st.OpenAdjustmentsForUser("Alex")
	if len(alexAdjs) != 1 || alexAdjs[0].BaselineTotalCents != 10000 || alexAdjs[0].UpdatedTotalCents != 14000 || alexAdjs[0].DeltaCents != 2000 {
		t.Fatalf("unexpected Alex open adjustments after double edit: %+v", alexAdjs)
	}
	if len(st.AllAdjustmentsForExpense("sushi")) != 2 {
		t.Fatalf("expected 1 open adj per user (2 total), got %+v", st.AllAdjustmentsForExpense("sushi"))
	}
	assertOpenMatchesLifetime(t, st, "Alex", "Sam")

	// Revert back to $100: preview signals removal, save clears adjustment.
	revert100 := Expense{
		ID:           "sushi",
		Description:  "Sushi Dinner",
		ExpenseDate:  "2026-12-10",
		AmountCents:  10000,
		PaidByUserID: "Alex",
		OwedByUser:   map[string]int64{"Alex": 5000, "Sam": 5000},
	}
	revPreviews, err := st.PreviewEditExpense(revert100)
	if err != nil {
		t.Fatalf("PreviewEditExpense revert: %v", err)
	}
	if len(revPreviews) != 2 || !revPreviews[0].RemovesExistingAdjustment || revPreviews[0].CreatesOrUpdatesAdjustment {
		t.Fatalf("expected removal preview, got %+v", revPreviews)
	}
	if err := st.UpdateExpense(revert100); err != nil {
		t.Fatalf("UpdateExpense revert: %v", err)
	}
	if len(st.OpenAdjustmentsForUser("Alex")) != 0 || len(st.OpenAdjustmentsForUser("Sam")) != 0 {
		t.Fatal("expected open adjustments cleared after revert")
	}
	bals := st.LifetimeBalances()
	if bals["Alex"] != 0 || bals["Sam"] != 0 {
		t.Fatalf("expected zero balances after revert, got %v", bals)
	}
	assertOpenMatchesLifetime(t, st, "Alex", "Sam")
}

func TestSpec02_DeleteRestoreBeforeAndAfterC1AndC2(t *testing.T) {
	// Before C1: deleting an unsettled expense omits it cleanly, no snapshot/adjustment.
	stBefore := newHouseholdState(t)
	if err := stBefore.DeleteExpense("sushi"); err != nil {
		t.Fatalf("DeleteExpense before C1: %v", err)
	}
	if len(stBefore.OpenAdjustmentsForUser("Alex")) != 0 {
		t.Fatal("unsettled delete should not create adjustment")
	}
	if bals := stBefore.LifetimeBalances(); bals["Alex"] != -2000 || bals["Sam"] != 2000 {
		t.Fatalf("unexpected balances after unsettled delete: %v", bals)
	}
	// Settling now skips deleted sushi; restoring sushi later puts it in OpenExpenses.
	if _, err := stBefore.RecordSettlement(Settlement{
		ID: "s-pre", FromUserID: "Alex", ToUserID: "Sam", AmountCents: 2000, SettledDate: "2026-12-15",
	}); err != nil {
		t.Fatalf("RecordSettlement s-pre: %v", err)
	}
	if err := stBefore.RestoreExpense("sushi"); err != nil {
		t.Fatalf("RestoreExpense after C1: %v", err)
	}
	view, _ := stBefore.OpenCycleView("Alex")
	if len(view.OpenExpenses) != 1 || view.OpenExpenses[0].Expense.ID != "sushi" || !view.OpenExpenses[0].IsBackdated {
		t.Fatalf("expected restored unsettled sushi in OpenExpenses with IsBackdated=true, got %+v", view.OpenExpenses)
	}
	assertOpenMatchesLifetime(t, stBefore, "Alex", "Sam")

	// After C1: delete creates Reversal adjustment; restore clears it.
	st := newHouseholdState(t)
	if _, err := st.RecordSettlement(Settlement{
		ID: "s1", FromUserID: "Sam", ToUserID: "Alex", AmountCents: 3000, SettledDate: "2026-12-15",
	}); err != nil {
		t.Fatalf("RecordSettlement s1: %v", err)
	}
	if err := st.DeleteExpense("sushi"); err != nil {
		t.Fatalf("DeleteExpense after C1: %v", err)
	}
	alexAdjs := st.OpenAdjustmentsForUser("Alex")
	if len(alexAdjs) != 1 || alexAdjs[0].Kind != AdjustmentReversal || alexAdjs[0].UpdatedTotalCents != 0 || alexAdjs[0].DeltaCents != -5000 {
		t.Fatalf("unexpected reversal adjustment: %+v", alexAdjs)
	}
	if bals := st.LifetimeBalances(); bals["Alex"] != -5000 || bals["Sam"] != 5000 {
		t.Fatalf("unexpected balances after delete: %v", bals)
	}
	assertOpenMatchesLifetime(t, st, "Alex", "Sam")

	if err := st.RestoreExpense("sushi"); err != nil {
		t.Fatalf("RestoreExpense: %v", err)
	}
	if len(st.OpenAdjustmentsForUser("Alex")) != 0 || len(st.OpenAdjustmentsForUser("Sam")) != 0 {
		t.Fatal("expected reversal cleared after restore")
	}
	assertOpenMatchesLifetime(t, st, "Alex", "Sam")

	// Delete after C1, settle reversal at C2 ($0 baseline snapshot), then restore after C2.
	if err := st.DeleteExpense("sushi"); err != nil {
		t.Fatalf("DeleteExpense again: %v", err)
	}
	cps2, err := st.RecordSettlement(Settlement{
		ID: "s2", FromUserID: "Alex", ToUserID: "Sam", AmountCents: 5000, SettledDate: "2026-12-20",
	})
	if err != nil {
		t.Fatalf("RecordSettlement s2: %v", err)
	}
	var alexCP2 UserCheckpoint
	for _, cp := range cps2 {
		if cp.UserID == "Alex" {
			alexCP2 = cp
		}
	}
	// Verify C2 snapshot recorded 0/0/0/{}.
	var zeroSnap ExpenseUserSnapshot
	for _, snap := range st.SnapshotsForCheckpoint(alexCP2.ID) {
		if snap.ExpenseID == "sushi" {
			zeroSnap = snap
		}
	}
	if zeroSnap.TotalCents != 0 || zeroSnap.OwedCents != 0 || zeroSnap.UserNetCents != 0 || len(zeroSnap.OwedByUser) != 0 {
		t.Fatalf("expected zeroed C2 snapshot for deleted expense, got %+v", zeroSnap)
	}
	// Restoring after C2 anchors a fresh AdjustmentEdit to C2 ($0 -> $100, delta +$50 for Alex).
	if err := st.RestoreExpense("sushi"); err != nil {
		t.Fatalf("RestoreExpense after C2: %v", err)
	}
	alexAdjs = st.OpenAdjustmentsForUser("Alex")
	if len(alexAdjs) != 1 ||
		alexAdjs[0].Kind != AdjustmentEdit ||
		alexAdjs[0].BaselineCheckpointID != alexCP2.ID ||
		alexAdjs[0].BaselineTotalCents != 0 ||
		alexAdjs[0].UpdatedTotalCents != 10000 ||
		alexAdjs[0].DeltaCents != 5000 {
		t.Fatalf("unexpected adjustment after restore post-C2: %+v", alexAdjs)
	}
	assertOpenMatchesLifetime(t, st, "Alex", "Sam")
}

func TestSpec02_ReanchorBaselineAtC2(t *testing.T) {
	st := newHouseholdState(t)
	if _, err := st.RecordSettlement(Settlement{
		ID: "s1", FromUserID: "Sam", ToUserID: "Alex", AmountCents: 3000, SettledDate: "2026-12-15",
	}); err != nil {
		t.Fatalf("RecordSettlement s1: %v", err)
	}
	if err := st.UpdateExpense(Expense{
		ID: "sushi", Description: "Sushi Dinner", ExpenseDate: "2026-12-10",
		AmountCents: 11600, PaidByUserID: "Alex", OwedByUser: map[string]int64{"Alex": 5800, "Sam": 5800},
	}); err != nil {
		t.Fatalf("UpdateExpense 116: %v", err)
	}
	cps2, err := st.RecordSettlement(Settlement{
		ID: "s2", FromUserID: "Sam", ToUserID: "Alex", AmountCents: 800, SettledDate: "2026-12-20",
	})
	if err != nil {
		t.Fatalf("RecordSettlement s2: %v", err)
	}
	var alexCP2ID string
	for _, cp := range cps2 {
		if cp.UserID == "Alex" {
			alexCP2ID = cp.ID
		}
	}

	// Edit from $116 to $130 -> anchors to $116 (C2), delta +$7.00 for Alex.
	if err := st.UpdateExpense(Expense{
		ID: "sushi", Description: "Sushi Dinner", ExpenseDate: "2026-12-10",
		AmountCents: 13000, PaidByUserID: "Alex", OwedByUser: map[string]int64{"Alex": 6500, "Sam": 6500},
	}); err != nil {
		t.Fatalf("UpdateExpense 130: %v", err)
	}
	alexAdjs := st.OpenAdjustmentsForUser("Alex")
	if len(alexAdjs) != 1 ||
		alexAdjs[0].BaselineCheckpointID != alexCP2ID ||
		alexAdjs[0].BaselineTotalCents != 11600 ||
		alexAdjs[0].UpdatedTotalCents != 13000 ||
		alexAdjs[0].DeltaCents != 700 {
		t.Fatalf("expected C2-anchored adjustment $116->$130 (+$7), got %+v", alexAdjs)
	}
	all := st.AllAdjustmentsForExpense("sushi")
	if len(all) != 4 {
		t.Fatalf("expected 2 settled (C1->C2) + 2 open (C2->'') adjustments, got %+v", all)
	}
	assertOpenMatchesLifetime(t, st, "Alex", "Sam")
}

func TestSpec02_BackdatedExpense(t *testing.T) {
	st := newHouseholdState(t)
	if _, err := st.RecordSettlement(Settlement{
		ID: "s1", FromUserID: "Sam", ToUserID: "Alex", AmountCents: 3000, SettledDate: "2026-12-15",
	}); err != nil {
		t.Fatalf("RecordSettlement: %v", err)
	}
	if err := st.AddExpense(Expense{
		ID: "parking", Description: "Parking Ticket", ExpenseDate: "2026-12-11",
		AmountCents: 2000, PaidByUserID: "Alex", OwedByUser: map[string]int64{"Alex": 1000, "Sam": 1000},
	}); err != nil {
		t.Fatalf("AddExpense parking: %v", err)
	}
	alexView, _ := st.OpenCycleView("Alex")
	if len(alexView.OpenExpenses) != 1 || !alexView.OpenExpenses[0].IsBackdated {
		t.Fatalf("expected backdated parking ticket, got %+v", alexView.OpenExpenses)
	}
	if alexView.OpenCycleNetCents != 1000 {
		t.Fatalf("Alex open net = %d, want 1000", alexView.OpenCycleNetCents)
	}
	assertOpenMatchesLifetime(t, st, "Alex", "Sam")
}

func TestSpec02_TahoeTrip3PersonSettlementLines(t *testing.T) {
	st, err := NewGroupState([]string{"Alex", "Sam", "Jordan"})
	if err != nil {
		t.Fatalf("NewGroupState: %v", err)
	}
	if err := st.AddExpense(Expense{
		ID: "cabin", Description: "Cabin", ExpenseDate: "2026-12-10",
		AmountCents: 30000, PaidByUserID: "Alex",
		OwedByUser: map[string]int64{"Alex": 10000, "Sam": 10000, "Jordan": 10000},
	}); err != nil {
		t.Fatalf("AddExpense cabin: %v", err)
	}
	if err := st.AddExpense(Expense{
		ID: "snacks", Description: "Snacks", ExpenseDate: "2026-12-11",
		AmountCents: 6000, PaidByUserID: "Sam",
		OwedByUser: map[string]int64{"Alex": 2000, "Sam": 2000, "Jordan": 2000},
	}); err != nil {
		t.Fatalf("AddExpense snacks: %v", err)
	}

	// Net: Alex +$180, Sam -$60, Jordan -$120
	cps, err := st.RecordSettlement(Settlement{
		ID: "s1", FromUserID: "Sam", ToUserID: "Alex", AmountCents: 6000, Method: "venmo", SettledDate: "2026-12-15",
	})
	if err != nil {
		t.Fatalf("RecordSettlement: %v", err)
	}
	if len(cps) != 1 || cps[0].UserID != "Sam" {
		t.Fatalf("expected only Sam checkpoint, got %+v", cps)
	}
	samView, _ := st.OpenCycleView("Sam")
	if len(samView.OpenSettlements) != 0 || samView.OpenCycleNetCents != 0 {
		t.Fatalf("expected Sam cleanly settled, got %+v", samView)
	}
	alexView, _ := st.OpenCycleView("Alex")
	if len(alexView.OpenSettlements) != 1 || alexView.OpenSettlements[0].ID != "s1" {
		t.Fatalf("expected settlement s1 still open for Alex, got %+v", alexView.OpenSettlements)
	}
	assertOpenMatchesLifetime(t, st, "Alex", "Sam", "Jordan")

	// Lift tickets between Alex and Jordan only -> Sam stays empty.
	if err := st.AddExpense(Expense{
		ID: "lift", Description: "Lift Tickets", ExpenseDate: "2026-12-16",
		AmountCents: 10000, PaidByUserID: "Alex",
		OwedByUser: map[string]int64{"Alex": 5000, "Jordan": 5000},
	}); err != nil {
		t.Fatalf("AddExpense lift: %v", err)
	}
	samView, _ = st.OpenCycleView("Sam")
	if len(samView.OpenExpenses) != 0 || len(samView.OpenAdjustments) != 0 || samView.OpenCycleNetCents != 0 {
		t.Fatalf("expected Sam undisturbed, got %+v", samView)
	}

	// Edit Cabin from $300 to $330 (split equally -> $110 each) -> Sam owes +$10 (-1000 net delta).
	if err := st.UpdateExpense(Expense{
		ID: "cabin", Description: "Cabin", ExpenseDate: "2026-12-10",
		AmountCents: 33000, PaidByUserID: "Alex",
		OwedByUser: map[string]int64{"Alex": 11000, "Sam": 11000, "Jordan": 11000},
	}); err != nil {
		t.Fatalf("UpdateExpense cabin: %v", err)
	}
	samAdjs := st.OpenAdjustmentsForUser("Sam")
	if len(samAdjs) != 1 || samAdjs[0].DeltaCents != -1000 {
		t.Fatalf("expected Sam adjustment delta -1000, got %+v", samAdjs)
	}
	assertOpenMatchesLifetime(t, st, "Alex", "Sam", "Jordan")
}

func TestSettledExpensePayerChangeAndNewThirdMember(t *testing.T) {
	st, err := NewGroupState([]string{"Alex", "Sam", "Jordan"})
	if err != nil {
		t.Fatalf("NewGroupState: %v", err)
	}
	if err := st.AddExpense(Expense{
		ID: "dinner", Description: "Dinner", ExpenseDate: "2026-12-10",
		AmountCents: 10000, PaidByUserID: "Alex",
		OwedByUser: map[string]int64{"Alex": 5000, "Sam": 5000},
	}); err != nil {
		t.Fatalf("AddExpense: %v", err)
	}
	// Alex +5000, Sam -5000, Jordan 0. Settle Alex and Sam.
	if _, err := st.RecordSettlement(Settlement{
		ID: "s1", FromUserID: "Sam", ToUserID: "Alex", AmountCents: 5000, SettledDate: "2026-12-15",
	}); err != nil {
		t.Fatalf("RecordSettlement: %v", err)
	}
	// Jordan has no snapshot for dinner. Now change payer from Alex to Sam AND add Jordan ($40/$30/$30).
	if err := st.UpdateExpense(Expense{
		ID: "dinner", Description: "Dinner", ExpenseDate: "2026-12-10",
		AmountCents: 10000, PaidByUserID: "Sam",
		OwedByUser: map[string]int64{"Alex": 4000, "Sam": 3000, "Jordan": 3000},
	}); err != nil {
		t.Fatalf("UpdateExpense: %v", err)
	}
	// Alex: baseline +5000, updated -4000 => delta -9000
	// Sam:  baseline -5000, updated +7000 => delta +12000
	// Jordan: no snapshot => appears in OpenExpenses with -3000 and IsBackdated=false (no CP for Jordan).
	alexAdjs := st.OpenAdjustmentsForUser("Alex")
	samAdjs := st.OpenAdjustmentsForUser("Sam")
	if len(alexAdjs) != 1 || alexAdjs[0].DeltaCents != -9000 {
		t.Fatalf("unexpected Alex adj: %+v", alexAdjs)
	}
	if len(samAdjs) != 1 || samAdjs[0].DeltaCents != 12000 {
		t.Fatalf("unexpected Sam adj: %+v", samAdjs)
	}
	jordanView, _ := st.OpenCycleView("Jordan")
	if len(jordanView.OpenExpenses) != 1 || jordanView.OpenExpenses[0].UserNetCents != -3000 || len(jordanView.OpenAdjustments) != 0 {
		t.Fatalf("unexpected Jordan view: %+v", jordanView)
	}
	assertOpenMatchesLifetime(t, st, "Alex", "Sam", "Jordan")
}

func TestSimplifyDebtsExtremeAndBasic(t *testing.T) {
	t.Run("2-person basic", func(t *testing.T) {
		got := SimplifyDebts(map[string]int64{"Alex": 3000, "Sam": -3000})
		want := []TransferSuggestion{{FromUserID: "Sam", ToUserID: "Alex", AmountCents: 3000}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("3-person tie-break deterministic", func(t *testing.T) {
		got := SimplifyDebts(map[string]int64{"Alex": 18000, "Sam": -6000, "Jordan": -12000})
		want := []TransferSuggestion{
			{FromUserID: "Jordan", ToUserID: "Alex", AmountCents: 12000},
			{FromUserID: "Sam", ToUserID: "Alex", AmountCents: 6000},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("MinInt64 debtor with zero-sum creditors produces only positive transfers", func(t *testing.T) {
		got := SimplifyDebts(map[string]int64{
			"debtor": math.MinInt64,
			"cred1":  math.MaxInt64,
			"cred2":  1,
		})
		want := []TransferSuggestion{
			{FromUserID: "debtor", ToUserID: "cred1", AmountCents: math.MaxInt64},
			{FromUserID: "debtor", ToUserID: "cred2", AmountCents: 1},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
		for _, tr := range got {
			if tr.AmountCents <= 0 {
				t.Fatalf("non-positive transfer emitted: %+v", tr)
			}
		}
	})
}

func TestMaxLedgerAmountCentsEnforced(t *testing.T) {
	st, err := NewGroupState([]string{"Alex", "Sam"})
	if err != nil {
		t.Fatalf("NewGroupState: %v", err)
	}
	over := MaxLedgerAmountCents + 1
	if err := st.AddExpense(Expense{
		ID: "huge", AmountCents: over, PaidByUserID: "Alex", OwedByUser: map[string]int64{"Sam": over},
	}); err == nil {
		t.Fatal("expected error for expense exceeding MaxLedgerAmountCents")
	}
	if _, err := st.RecordSettlement(Settlement{
		ID: "huge-st", FromUserID: "Sam", ToUserID: "Alex", AmountCents: over,
	}); err == nil {
		t.Fatal("expected error for settlement exceeding MaxLedgerAmountCents")
	}
}
