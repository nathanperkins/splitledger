package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestRecurringRuleDetailStatsAndAuth(t *testing.T) {
	ts, sessions, _, alex, sam, eve, gA, gB := setupRefundAPITest(t)

	// Create a rule in Group B (Eve) for cross-group 404 checks.
	resp, body := doRefundReq(t, ts, sessions, eve.ID, http.MethodPost, "/api/groups/"+gB+"/recurring", map[string]any{
		"description":     "Group B Internet",
		"amount_minor":    6000,
		"paid_by_user_id": eve.ID,
		"next_run_date":   "2026-12-01",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create Group B rule: %d %s", resp.StatusCode, string(body))
	}
	var ruleB RecurringRuleDTO
	if err := json.Unmarshal(body, &ruleB); err != nil {
		t.Fatalf("decode ruleB: %v", err)
	}

	// Create a standalone rule in Group A (0 instances).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
		"payee":           "Sonic",
		"description":     "Fiber Internet",
		"icon":            "🌐",
		"category":        "Utilities",
		"tags":            []string{"internet"},
		"amount_minor":    5000,
		"paid_by_user_id": alex.ID,
		"frequency":       "monthly",
		"day_of_month":    1,
		"next_run_date":   "2026-10-01",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create ruleA: %d %s", resp.StatusCode, string(body))
	}
	var ruleA RecurringRuleDTO
	if err := json.Unmarshal(body, &ruleA); err != nil {
		t.Fatalf("decode ruleA: %v", err)
	}
	if ruleA.InstanceCount != 0 {
		t.Fatalf("new standalone rule instance_count=%d, want 0", ruleA.InstanceCount)
	}

	// Auth & cross-group isolation checks.
	if r, _ := doRefundReq(t, ts, sessions, "", http.MethodGet, "/api/groups/"+gA+"/recurring/"+ruleA.ID, nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth GET detail = %d, want 401", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, eve.ID, http.MethodGet, "/api/groups/"+gA+"/recurring/"+ruleA.ID, nil); r.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member GET detail = %d, want 403", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/recurring/"+ruleB.ID, nil); r.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-group GET detail = %d, want 404", r.StatusCode)
	}

	// 0 instances.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/recurring/"+ruleA.ID+"?as_of=2026-10-15", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET detail (0): %d %s", resp.StatusCode, string(body))
	}
	var d0 RecurringRuleDetailDTO
	if err := json.Unmarshal(body, &d0); err != nil {
		t.Fatalf("decode d0: %v", err)
	}
	if !d0.Rule.IsDue || d0.Rule.InstanceCount != 0 || d0.Stats.InstanceCount != 0 || d0.Stats.HasPrevious || len(d0.Instances) != 0 {
		t.Fatalf("unexpected d0: %+v", d0)
	}

	// Confirm 1st occurrence (2026-10-01, $50.00) -> 1 instance.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+ruleA.ID+"/confirm", map[string]any{
		"expected_run_date": "2026-10-01",
		"amount_minor":      5000,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("confirm 1st: %d %s", resp.StatusCode, string(body))
	}
	var c1 struct {
		Expense ExpenseDetailDTO `json:"expense"`
		Rule    RecurringRuleDTO `json:"rule"`
	}
	if err := json.Unmarshal(body, &c1); err != nil {
		t.Fatalf("decode c1: %v", err)
	}
	if c1.Expense.RecurringRuleID != ruleA.ID || c1.Rule.InstanceCount != 1 {
		t.Fatalf("confirm 1st link/count mismatch: exp.rule=%q rule.count=%d", c1.Expense.RecurringRuleID, c1.Rule.InstanceCount)
	}

	resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodGet, "/api/groups/"+gA+"/recurring/"+ruleA.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET detail (1): %d %s", resp.StatusCode, string(body))
	}
	var d1 RecurringRuleDetailDTO
	if err := json.Unmarshal(body, &d1); err != nil {
		t.Fatalf("decode d1: %v", err)
	}
	if d1.Stats.InstanceCount != 1 || d1.Stats.TotalMinor != 5000 || d1.Stats.AverageMinor != 5000 || d1.Stats.MinMinor != 5000 || d1.Stats.MaxMinor != 5000 || d1.Stats.HasPrevious {
		t.Fatalf("unexpected d1 stats: %+v", d1.Stats)
	}
	if d1.Instances[0].UserNetMinor != -2500 || d1.Instances[0].IsSettled {
		t.Fatalf("unexpected d1 instance for Sam: %+v", d1.Instances[0])
	}

	// Confirm 2nd ($65.00) and 3rd ($59.00) occurrences -> 3 instances.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+ruleA.ID+"/confirm", map[string]any{
		"expected_run_date": "2026-11-01",
		"amount_minor":      6500,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("confirm 2nd: %d %s", resp.StatusCode, string(body))
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+ruleA.ID+"/confirm", map[string]any{
		"expected_run_date": "2026-12-01",
		"amount_minor":      5900,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("confirm 3rd: %d %s", resp.StatusCode, string(body))
	}

	// Verify list endpoint also carries InstanceCount == 3.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/recurring", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list recurring: %d %s", resp.StatusCode, string(body))
	}
	var listResp struct {
		Rules []RecurringRuleDTO `json:"rules"`
	}
	if err := json.Unmarshal(body, &listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listResp.Rules) != 1 || listResp.Rules[0].InstanceCount != 3 {
		t.Fatalf("list instance_count mismatch: %+v", listResp.Rules)
	}

	// Stop the rule and verify GET detail still works for stopped rules with exact stats.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+ruleA.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stop rule: %d %s", resp.StatusCode, string(body))
	}

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/recurring/"+ruleA.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET stopped rule detail: %d %s", resp.StatusCode, string(body))
	}
	var d3 RecurringRuleDetailDTO
	if err := json.Unmarshal(body, &d3); err != nil {
		t.Fatalf("decode d3: %v", err)
	}
	if d3.Rule.Active || d3.Rule.InstanceCount != 3 {
		t.Fatalf("expected stopped rule with 3 instances, got %+v", d3.Rule)
	}
	// Total = 5000+6500+5900 = 17400, Avg = 5800, Min = 5000, Max = 6500, Latest = 5900 (2026-12-01), Prev = 6500, Delta = -600.
	wantStats := RecurringStatsDTO{
		InstanceCount:      3,
		TotalMinor:         17400,
		AverageMinor:       5800,
		MinMinor:           5000,
		MaxMinor:           6500,
		LatestMinor:        5900,
		LatestDate:         "2026-12-01",
		PreviousMinor:      6500,
		DeltaFromPrevMinor: -600,
		HasPrevious:        true,
	}
	if d3.Stats != wantStats {
		t.Fatalf("d3.Stats = %+v, want %+v", d3.Stats, wantStats)
	}
}

func TestUpdateRecurringRuleNonRetroactiveAndValidation(t *testing.T) {
	ts, sessions, _, alex, sam, eve, gA, _ := setupRefundAPITest(t)

	// Create an expense with Repeat monthly enabled -> auto-links expense to rule.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"payee":           "Comcast",
		"description":     "Home Internet",
		"icon":            "📡",
		"category":        "Utilities",
		"tags":            []string{"utilities"},
		"expense_date":    "2026-11-15",
		"amount_minor":    6000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor": map[string]int64{
			alex.ID: 2000,
			sam.ID:  4000,
		},
		"repeat_monthly":      true,
		"recurring_frequency": "monthly",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repeating expense: %d %s", resp.StatusCode, string(body))
	}
	var srcExp ExpenseDetailDTO
	if err := json.Unmarshal(body, &srcExp); err != nil {
		t.Fatalf("decode srcExp: %v", err)
	}
	if srcExp.RecurringRuleID == "" {
		t.Fatal("expected source expense to be auto-linked to recurring rule")
	}
	ruleID := srcExp.RecurringRuleID

	// Non-member forbidden.
	if r, _ := doRefundReq(t, ts, sessions, eve.ID, http.MethodPatch, "/api/groups/"+gA+"/recurring/"+ruleID, map[string]any{"amount_minor": 7000}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member PATCH = %d, want 403", r.StatusCode)
	}

	// Changing amount_minor without updating exact_minor must fail with 422.
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/recurring/"+ruleID, map[string]any{
		"amount_minor": 7000,
	}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("PATCH mismatched exact amount = %d (%s), want 422", r.StatusCode, string(b))
	}

	// Switch from monthly -> weekly, keeping exact split matched to new amount 7000.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/recurring/"+ruleID, map[string]any{
		"payee":           "Sonic Fiber",
		"description":     "Gigabit Internet",
		"icon":            "🌐",
		"category":        "Utilities",
		"tags":            []string{"fiber", "utilities"},
		"amount_minor":    7000,
		"paid_by_user_id": sam.ID,
		"frequency":       "weekly",
		"next_run_date":   "2026-12-22",
		"exact_minor": map[string]int64{
			alex.ID: 3000,
			sam.ID:  4000,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH monthly->weekly: %d %s", resp.StatusCode, string(body))
	}
	var patchRes struct {
		Rule RecurringRuleDTO `json:"rule"`
	}
	if err := json.Unmarshal(body, &patchRes); err != nil {
		t.Fatalf("decode patchRes: %v", err)
	}
	if patchRes.Rule.Payee != "Sonic Fiber" || patchRes.Rule.AmountMinor != 7000 || patchRes.Rule.Frequency != "weekly" || patchRes.Rule.PaidByUserID != sam.ID || patchRes.Rule.InstanceCount != 1 {
		t.Fatalf("unexpected patched rule: %+v", patchRes.Rule)
	}

	// Switch back from weekly -> quarterly legacy alias without day_of_month -> custom 3 months, derives anchor day ("2027-01-29" -> 29).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/recurring/"+ruleID, map[string]any{
		"frequency":     "quarterly",
		"next_run_date": "2027-01-29",
		"split_mode":    "default",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH weekly->quarterly: %d %s", resp.StatusCode, string(body))
	}
	if err := json.Unmarshal(body, &patchRes); err != nil {
		t.Fatalf("decode patchRes 2: %v", err)
	}
	if patchRes.Rule.DayOfMonth != 29 || patchRes.Rule.SplitMode != "default" || patchRes.Rule.Frequency != "custom" || patchRes.Rule.IntervalCount != 3 || patchRes.Rule.IntervalUnit != "months" {
		t.Fatalf("expected day_of_month=29 split_mode=default custom/3/months, got %+v", patchRes.Rule)
	}

	// Non-retroactive invariant: source expense remains completely unchanged.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/expenses/"+srcExp.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET source expense: %d %s", resp.StatusCode, string(body))
	}
	var afterExp ExpenseDetailDTO
	if err := json.Unmarshal(body, &afterExp); err != nil {
		t.Fatalf("decode afterExp: %v", err)
	}
	if afterExp.Payee != "Comcast" || afterExp.AmountMinor != 6000 || afterExp.PaidByUserID != alex.ID || afterExp.SplitMode != "exact" || afterExp.RecurringRuleID != ruleID {
		t.Fatalf("source expense mutated unexpectedly: %+v", afterExp)
	}

	// Verify recurring_updated activity log with before/after diff.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/activity", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET activity: %d %s", resp.StatusCode, string(body))
	}
	var actResp struct {
		Activities []ActivityLogDTO `json:"activities"`
	}
	if err := json.Unmarshal(body, &actResp); err != nil {
		t.Fatalf("decode activity: %v", err)
	}
	foundUpdated := false
	for _, a := range actResp.Activities {
		if a.Action == "recurring_updated" && a.EntityID == ruleID {
			if a.BeforeJSON != "" && a.AfterJSON != "" && strings.Contains(a.AfterJSON, "Sonic Fiber") {
				foundUpdated = true
				break
			}
		}
	}
	if !foundUpdated {
		t.Fatalf("expected recurring_updated activity log with diff, got %+v", actResp.Activities)
	}

	// Stop the rule and verify PATCH is rejected with 409 Conflict.
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+ruleID, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("stop rule: %d %s", r.StatusCode, string(b))
	}
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/recurring/"+ruleID, map[string]any{"amount_minor": 8000}); r.StatusCode != http.StatusConflict {
		t.Fatalf("PATCH stopped rule = %d (%s), want 409", r.StatusCode, string(b))
	}
}

func TestRecurringAttachDetachLinkableAndBackupExport(t *testing.T) {
	ts, sessions, _, alex, sam, eve, gA, gB := setupRefundAPITest(t)

	// Create 2 rules in Group A.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
		"payee":           "PG&E",
		"description":     "Electric & Gas",
		"amount_minor":    9000,
		"paid_by_user_id": alex.ID,
		"next_run_date":   "2027-01-15",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create rule1: %d %s", resp.StatusCode, string(body))
	}
	var rule1 RecurringRuleDTO
	_ = json.Unmarshal(body, &rule1)

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
		"payee":           "Water Co",
		"description":     "Water",
		"amount_minor":    4500,
		"paid_by_user_id": sam.ID,
		"next_run_date":   "2027-01-20",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create rule2: %d %s", resp.StatusCode, string(body))
	}
	var rule2 RecurringRuleDTO
	_ = json.Unmarshal(body, &rule2)

	// Create historical expense, settle it, then verify attach/detach leaves balances & adjustments untouched.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"payee":           "PG&E",
		"description":     "October Electric",
		"expense_date":    "2026-10-18",
		"amount_minor":    9600,
		"paid_by_user_id": alex.ID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create exp1: %d %s", resp.StatusCode, string(body))
	}
	var exp1 ExpenseDetailDTO
	_ = json.Unmarshal(body, &exp1)

	// Settle group ($48.00 from Sam to Alex).
	resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodPost, "/api/groups/"+gA+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 4800,
		"method":       "venmo",
		"settled_date": "2026-10-31",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("settle: %d %s", resp.StatusCode, string(body))
	}

	// Create a second expense and soft-delete it.
	_, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"payee":           "Deleted Bill",
		"description":     "Mistake",
		"expense_date":    "2026-11-01",
		"amount_minor":    2500,
		"paid_by_user_id": alex.ID,
	})
	var delExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &delExp)
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/expenses/"+delExp.ID, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("delete exp failed: %d", r.StatusCode)
	}

	// Cross-group expense created in Group B as Eve (who IS a member of Group B).
	resp, body = doRefundReq(t, ts, sessions, eve.ID, http.MethodPost, "/api/groups/"+gB+"/expenses", map[string]any{
		"description":     "Other group expense",
		"expense_date":    "2026-11-05",
		"amount_minor":    3000,
		"paid_by_user_id": eve.ID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create Group B expense as Eve: %d %s", resp.StatusCode, string(body))
	}
	var expB ExpenseDetailDTO
	if err := json.Unmarshal(body, &expB); err != nil {
		t.Fatalf("decode expB: %v", err)
	}

	// Auth checks (401 unauthenticated, 403 non-member Eve on Group A) for new endpoints.
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPatch, "/api/groups/" + gA + "/recurring/" + rule1.ID, map[string]any{"amount_minor": 9100}},
		{http.MethodGet, "/api/groups/" + gA + "/recurring/" + rule1.ID + "/linkable-expenses", nil},
		{http.MethodPost, "/api/groups/" + gA + "/recurring/" + rule1.ID + "/expenses", map[string]any{"expense_id": exp1.ID}},
		{http.MethodDelete, "/api/groups/" + gA + "/recurring/" + rule1.ID + "/expenses/" + exp1.ID, nil},
	} {
		if r, _ := doRefundReq(t, ts, sessions, "", tc.method, tc.path, tc.body); r.StatusCode != http.StatusUnauthorized {
			t.Errorf("unauth %s %s = %d, want 401", tc.method, tc.path, r.StatusCode)
		}
		if r, _ := doRefundReq(t, ts, sessions, eve.ID, tc.method, tc.path, tc.body); r.StatusCode != http.StatusForbidden {
			t.Errorf("non-member %s %s = %d, want 403", tc.method, tc.path, r.StatusCode)
		}
	}

	// Cross-group 404 checks for PATCH, linkable, attach (expB in gB), detach (expB in gB).
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/recurring/nonexistent-rule", map[string]any{"amount_minor": 9100}); r.StatusCode != http.StatusNotFound {
		t.Fatalf("missing rule PATCH = %d, want 404", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/recurring/nonexistent-rule/linkable-expenses", nil); r.StatusCode != http.StatusNotFound {
		t.Fatalf("missing rule linkable = %d, want 404", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+rule1.ID+"/expenses", map[string]any{"expense_id": expB.ID}); r.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-group expense attach = %d, want 404", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+rule1.ID+"/expenses/"+expB.ID, nil); r.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-group expense detach = %d, want 404", r.StatusCode)
	}

	// Empty expense_id attach -> 422.
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+rule1.ID+"/expenses", map[string]any{"expense_id": "   "}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("empty expense_id attach = %d, want 422", r.StatusCode)
	}

	// PATCH switching split_mode to equal/exact/percent/shares without required config -> 422.
	// Note: equal defaults to all members in computeSplitsForCreate when participants is empty,
	// whereas exact/percent/shares require explicit maps; verify exact, percent, shares fail 422
	// and equal with empty non-member participant fails 422.
	for _, payload := range []map[string]any{
		{"split_mode": "exact"},
		{"split_mode": "percent"},
		{"split_mode": "shares"},
		{"split_mode": "equal", "participants": []string{eve.ID}},
	} {
		if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/recurring/"+rule1.ID, payload); r.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("PATCH invalid split config %+v = %d (%s), want 422", payload, r.StatusCode, string(b))
		}
	}

	// Deleted expense attach & detach -> 409 Conflict.
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+rule1.ID+"/expenses", map[string]any{"expense_id": delExp.ID}); r.StatusCode != http.StatusConflict {
		t.Fatalf("attach deleted expense = %d (%s), want 409", r.StatusCode, string(b))
	}
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+rule1.ID+"/expenses/"+delExp.ID, nil); r.StatusCode != http.StatusConflict {
		t.Fatalf("detach deleted expense = %d (%s), want 409", r.StatusCode, string(b))
	}

	// Search linkable expenses by formatted amount "96.00" and verify deleted expense is excluded.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/recurring/"+rule1.ID+"/linkable-expenses", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("linkable list: %d %s", resp.StatusCode, string(body))
	}
	var linkable struct {
		Expenses []LinkableExpenseDTO `json:"expenses"`
	}
	_ = json.Unmarshal(body, &linkable)
	for _, item := range linkable.Expenses {
		if item.ID == delExp.ID {
			t.Fatalf("deleted expense %s must not appear in linkable list", delExp.ID)
		}
	}

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/recurring/"+rule1.ID+"/linkable-expenses?q=96.00", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("linkable search: %d %s", resp.StatusCode, string(body))
	}
	_ = json.Unmarshal(body, &linkable)
	if len(linkable.Expenses) != 1 || linkable.Expenses[0].ID != exp1.ID {
		t.Fatalf("expected exp1 in linkable search, got %+v", linkable.Expenses)
	}

	// Attach settled exp1 to rule1.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+rule1.ID+"/expenses", map[string]any{"expense_id": exp1.ID})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("attach exp1 to rule1: %d %s", resp.StatusCode, string(body))
	}
	var linkRes struct {
		Expense ExpenseDetailDTO `json:"expense"`
		Rule    RecurringRuleDTO `json:"rule"`
	}
	_ = json.Unmarshal(body, &linkRes)
	if linkRes.Expense.RecurringRuleID != rule1.ID || linkRes.Rule.InstanceCount != 1 {
		t.Fatalf("unexpected attach result: exp.rule=%q rule.count=%d", linkRes.Expense.RecurringRuleID, linkRes.Rule.InstanceCount)
	}

	// Verify exp1 is excluded from rule1's own linkable list.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/recurring/"+rule1.ID+"/linkable-expenses", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("linkable list after attach: %d %s", resp.StatusCode, string(body))
	}
	_ = json.Unmarshal(body, &linkable)
	for _, item := range linkable.Expenses {
		if item.ID == exp1.ID {
			t.Fatalf("already-attached expense %s must not appear in rule1 linkable list", exp1.ID)
		}
	}

	// Verify settled ledger balance & adjustments unchanged!
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/ledger", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET ledger: %d %s", resp.StatusCode, string(body))
	}
	var l LedgerResponse
	_ = json.Unmarshal(body, &l)
	if l.YourBalanceMinor != 0 || len(l.OpenAdjustments) != 0 {
		t.Fatalf("linking settled expense changed ledger: bal=%d adjs=%d", l.YourBalanceMinor, len(l.OpenAdjustments))
	}

	// Idempotent re-attach: returns 200 and does NOT duplicate recurring_linked activity.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+rule1.ID+"/expenses", map[string]any{"expense_id": exp1.ID})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("idempotent re-attach: %d %s", resp.StatusCode, string(body))
	}
	_, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/activity", nil)
	var act1 struct {
		Activities []ActivityLogDTO `json:"activities"`
	}
	_ = json.Unmarshal(body, &act1)
	linkedCount := 0
	for _, a := range act1.Activities {
		if a.Action == "recurring_linked" && a.EntityID == exp1.ID {
			linkedCount++
		}
	}
	if linkedCount != 1 {
		t.Fatalf("expected 1 recurring_linked log after idempotent re-attach, got %d", linkedCount)
	}

	// Linkable list for rule2 shows exp1 with current_recurring_rule_id == rule1.ID.
	_, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/recurring/"+rule2.ID+"/linkable-expenses", nil)
	_ = json.Unmarshal(body, &linkable)
	foundWithPrev := false
	for _, item := range linkable.Expenses {
		if item.ID == exp1.ID && item.CurrentRecurringRuleID == rule1.ID && item.CurrentRecurringRuleTitle != "" {
			foundWithPrev = true
		}
	}
	if !foundWithPrev {
		t.Fatalf("expected exp1 with rule1 badge in rule2 linkable list, got %+v", linkable.Expenses)
	}

	// Reassign exp1 from rule1 -> rule2.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+rule2.ID+"/expenses", map[string]any{"expense_id": exp1.ID})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reassign exp1 to rule2: %d %s", resp.StatusCode, string(body))
	}

	// JSON backup export must preserve recurring_rule_id and instance_count.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/export?format=json", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("JSON export: %d %s", resp.StatusCode, string(body))
	}
	var backup GroupBackupExport
	if err := json.Unmarshal(body, &backup); err != nil {
		t.Fatalf("decode backup: %v", err)
	}
	foundBackupExp := false
	for _, be := range backup.Expenses {
		if be.ID == exp1.ID && be.RecurringRuleID == rule2.ID {
			foundBackupExp = true
		}
	}
	if !foundBackupExp {
		t.Fatalf("JSON backup missing recurring_rule_id=%q on exp1", rule2.ID)
	}
	for _, br := range backup.RecurringRules {
		if br.ID == rule1.ID && br.InstanceCount != 0 {
			t.Fatalf("backup rule1 instance_count=%d, want 0", br.InstanceCount)
		}
		if br.ID == rule2.ID && br.InstanceCount != 1 {
			t.Fatalf("backup rule2 instance_count=%d, want 1", br.InstanceCount)
		}
	}

	// Detach exp1 from wrong rule (rule1) -> 409 Conflict.
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+rule1.ID+"/expenses/"+exp1.ID, nil); r.StatusCode != http.StatusConflict {
		t.Fatalf("detach wrong rule = %d (%s), want 409", r.StatusCode, string(b))
	}

	// Detach exp1 from rule2 -> 200 OK, RecurringRuleID cleared, rule2 instance_count == 0.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+rule2.ID+"/expenses/"+exp1.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detach exp1 from rule2: %d %s", resp.StatusCode, string(body))
	}
	var detachRes struct {
		Expense ExpenseDetailDTO `json:"expense"`
		Rule    RecurringRuleDTO `json:"rule"`
	}
	if err := json.Unmarshal(body, &detachRes); err != nil {
		t.Fatalf("decode detachRes: %v", err)
	}
	if detachRes.Expense.RecurringRuleID != "" || detachRes.Rule.InstanceCount != 0 {
		t.Fatalf("expected detached expense and 0 count, got exp.rule=%q rule.count=%d", detachRes.Expense.RecurringRuleID, detachRes.Rule.InstanceCount)
	}

	// Confirm recurring_unlinked activity log exists.
	_, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/activity", nil)
	_ = json.Unmarshal(body, &act1)
	foundUnlinked := false
	for _, a := range act1.Activities {
		if a.Action == "recurring_unlinked" && a.EntityID == exp1.ID {
			foundUnlinked = true
		}
	}
	if !foundUnlinked {
		t.Fatalf("expected recurring_unlinked activity log, got %+v", act1.Activities)
	}

	// Stop rule1 and verify attaching & detaching historical bills on a stopped rule still works.
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+rule1.ID, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("stop rule1: %d %s", r.StatusCode, string(b))
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+rule1.ID+"/expenses", map[string]any{"expense_id": exp1.ID})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("attach exp1 to stopped rule1 = %d (%s), want 200", resp.StatusCode, string(body))
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+rule1.ID+"/expenses/"+exp1.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detach exp1 from stopped rule1 = %d (%s), want 200", resp.StatusCode, string(body))
	}
}

func TestRecurringBulkLinkExpenses(t *testing.T) {
	ts, sessions, _, alex, _, eve, gA, gB := setupRefundAPITest(t)

	// Create two rules in Group A.
	createRule := func(payee, desc string, amount int64) RecurringRuleDTO {
		t.Helper()
		resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
			"payee":           payee,
			"description":     desc,
			"amount_minor":    amount,
			"paid_by_user_id": alex.ID,
			"frequency":       "monthly",
			"next_run_date":   "2026-12-01",
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create rule %s: %d %s", desc, resp.StatusCode, string(body))
		}
		var r RecurringRuleDTO
		if err := json.Unmarshal(body, &r); err != nil {
			t.Fatalf("decode rule: %v", err)
		}
		return r
	}
	createExpense := func(groupID, userID, payee, desc, date string, amount int64) ExpenseDetailDTO {
		t.Helper()
		resp, body := doRefundReq(t, ts, sessions, userID, http.MethodPost, "/api/groups/"+groupID+"/expenses", map[string]any{
			"payee":           payee,
			"description":     desc,
			"expense_date":    date,
			"amount_minor":    amount,
			"paid_by_user_id": userID,
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create expense %s: %d %s", desc, resp.StatusCode, string(body))
		}
		var e ExpenseDetailDTO
		if err := json.Unmarshal(body, &e); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return e
	}

	rentRule := createRule("Acme Apartments", "Rent", 200000)
	otherRule := createRule("City Utilities", "Electric", 12000)

	expRent1 := createExpense(gA, alex.ID, "Acme Apartments", "May Rent", "2026-05-01", 200000)
	expRent2 := createExpense(gA, alex.ID, "Acme Apartments", "June Rent", "2026-06-01", 200000)
	expReassign := createExpense(gA, alex.ID, "Acme Apartments", "April Rent", "2026-04-01", 200000)
	expSingle := createExpense(gA, alex.ID, "Acme Apartments", "July Rent", "2026-07-01", 200000)
	expOther := createExpense(gA, alex.ID, "Trader Joe's", "Groceries", "2026-11-20", 8500)
	expDeleted := createExpense(gA, alex.ID, "Old Bill", "Cancelled", "2026-03-01", 5000)
	expWrongGroup := createExpense(gB, eve.ID, "Group B Rent", "Wrong Group", "2026-05-01", 150000)

	// Attach expReassign to otherRule first.
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+otherRule.ID+"/expenses", map[string]any{"expense_id": expReassign.ID}); r.StatusCode != http.StatusOK {
		t.Fatalf("attach expReassign to otherRule: %d %s", r.StatusCode, string(b))
	}
	// Soft-delete expDeleted.
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/expenses/"+expDeleted.ID, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("delete expDeleted: %d %s", r.StatusCode, string(b))
	}

	// Auth & validation checks.
	linksPath := "/api/groups/" + gA + "/recurring/" + rentRule.ID + "/links"
	if r, _ := doRefundReq(t, ts, sessions, "", http.MethodPost, linksPath, map[string]any{"expense_ids": []string{expRent1.ID}}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth bulk link = %d, want 401", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, eve.ID, http.MethodPost, linksPath, map[string]any{"expense_ids": []string{expRent1.ID}}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member bulk link = %d, want 403", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/nonexistent-rule/links", map[string]any{"expense_ids": []string{expRent1.ID}}); r.StatusCode != http.StatusNotFound {
		t.Fatalf("nonexistent rule bulk link = %d, want 404", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, linksPath, map[string]any{"expense_ids": []string{}}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("empty expense_ids = %d, want 422", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, linksPath, map[string]any{"expense_ids": []string{expRent1.ID, "   "}}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("whitespace expense_id = %d, want 422", r.StatusCode)
	}
	tooMany := make([]string, 201)
	for i := range tooMany {
		tooMany[i] = "exp-id"
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, linksPath, map[string]any{"expense_ids": tooMany}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("over-limit expense_ids = %d, want 422", r.StatusCode)
	}

	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, linksPath, map[string]any{"expense_ids": []string{strings.Repeat("a", 129)}}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("over-length expense_id = %d, want 422", r.StatusCode)
	}

	// Atomicity / rollback checks: invalid, wrong-group, or deleted ID must reject entire batch.
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, linksPath, map[string]any{"expense_ids": []string{expRent1.ID, "missing-exp"}}); r.StatusCode != http.StatusNotFound || strings.Contains(string(b), "missing-exp") {
		t.Fatalf("missing exp in batch = %d (%s), want 404 without reflecting ID", r.StatusCode, string(b))
	}
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, linksPath, map[string]any{"expense_ids": []string{expRent1.ID, expWrongGroup.ID}}); r.StatusCode != http.StatusNotFound {
		t.Fatalf("wrong-group exp in batch = %d (%s), want 404", r.StatusCode, string(b))
	}
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, linksPath, map[string]any{"expense_ids": []string{expRent1.ID, expDeleted.ID}}); r.StatusCode != http.StatusConflict {
		t.Fatalf("deleted exp in batch = %d (%s), want 409", r.StatusCode, string(b))
	}

	// Confirm rollback left expRent1 unlinked and rentRule instance_count == 0.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/expenses/"+expRent1.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get expRent1 after rollback: %d %s", resp.StatusCode, string(body))
	}
	var rolledBackExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &rolledBackExp)
	if rolledBackExp.RecurringRuleID != "" {
		t.Fatalf("expected rollback to leave expRent1 unlinked, got recurring_rule_id=%q", rolledBackExp.RecurringRuleID)
	}

	// Smart sort order: matching unlinked expenses rank ahead of already-linked matches and newer non-matches.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/recurring/"+rentRule.ID+"/linkable-expenses", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("linkable list: %d %s", resp.StatusCode, string(body))
	}
	var linkable struct {
		Expenses []LinkableExpenseDTO `json:"expenses"`
	}
	_ = json.Unmarshal(body, &linkable)
	if len(linkable.Expenses) < 5 {
		t.Fatalf("expected at least 5 linkable expenses, got %d", len(linkable.Expenses))
	}
	if linkable.Expenses[len(linkable.Expenses)-1].ID != expOther.ID {
		t.Fatalf("expected non-matching newer expense %s last, got %s (order=%+v)", expOther.ID, linkable.Expenses[len(linkable.Expenses)-1].ID, linkable.Expenses)
	}
	if linkable.Expenses[3].ID != expReassign.ID {
		t.Fatalf("expected already-linked match %s after unlinked matches, got %s", expReassign.ID, linkable.Expenses[3].ID)
	}

	// Atomic batch link with duplicate expRent1 and one reassignment (expReassign).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, linksPath, map[string]any{
		"expense_ids": []string{expRent1.ID, expRent2.ID, expReassign.ID, expRent1.ID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bulk link: %d %s", resp.StatusCode, string(body))
	}
	var bulkRes struct {
		Rule            RecurringRuleDTO `json:"rule"`
		LinkedCount     int              `json:"linked_count"`
		ReassignedCount int              `json:"reassigned_count"`
		LinkedIDs       []string         `json:"linked_ids"`
	}
	if err := json.Unmarshal(body, &bulkRes); err != nil {
		t.Fatalf("decode bulkRes: %v", err)
	}
	if bulkRes.LinkedCount != 3 || bulkRes.ReassignedCount != 1 || bulkRes.Rule.InstanceCount != 3 {
		t.Fatalf("unexpected bulkRes: %+v", bulkRes)
	}
	wantIDs := []string{expRent1.ID, expRent2.ID, expReassign.ID}
	if len(bulkRes.LinkedIDs) != len(wantIDs) {
		t.Fatalf("linked_ids len=%d, want %d (%v)", len(bulkRes.LinkedIDs), len(wantIDs), bulkRes.LinkedIDs)
	}
	for i := range wantIDs {
		if bulkRes.LinkedIDs[i] != wantIDs[i] {
			t.Fatalf("linked_ids[%d]=%q, want %q", i, bulkRes.LinkedIDs[i], wantIDs[i])
		}
	}

	// Activity log must contain ONE single summary row for the 3-expense bulk link, NOT 3 expense rows.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/activity", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET activity: %d %s", resp.StatusCode, string(body))
	}
	var act struct {
		Activities []ActivityLogDTO `json:"activities"`
	}
	_ = json.Unmarshal(body, &act)
	bulkSummaryCount := 0
	perExpLogCount := 0
	for _, a := range act.Activities {
		if a.Action == "recurring_linked" && a.EntityType == "recurring" && a.EntityID == rentRule.ID {
			bulkSummaryCount++
			if !strings.Contains(a.Summary, "linked 3 expenses") {
				t.Fatalf("unexpected bulk summary: %q", a.Summary)
			}
			var meta recurringBulkLinkAuditState
			if err := json.Unmarshal([]byte(a.AfterJSON), &meta); err != nil {
				t.Fatalf("decode bulk after_json: %v", err)
			}
			if meta.Count != 3 || meta.ReassignedCount != 1 || len(meta.Expenses) != 3 {
				t.Fatalf("unexpected bulk metadata: %+v", meta)
			}
			foundReassignMeta := false
			for _, it := range meta.Expenses {
				if it.ExpenseID == expReassign.ID && it.PreviousRecurringRuleID == otherRule.ID {
					foundReassignMeta = true
				}
			}
			if !foundReassignMeta {
				t.Fatalf("missing reassignment metadata in %+v", meta.Expenses)
			}
		}
		if a.Action == "recurring_linked" && a.EntityType == "expense" && (a.EntityID == expRent1.ID || a.EntityID == expRent2.ID) {
			perExpLogCount++
		}
	}
	if bulkSummaryCount != 1 {
		t.Fatalf("expected 1 bulk recurring_linked summary log, got %d", bulkSummaryCount)
	}
	if perExpLogCount != 0 {
		t.Fatalf("expected 0 flooded per-expense activity logs for bulk link, got %d", perExpLogCount)
	}

	// Each linked expense must still show a synthesized recurring_linked entry in its own detail history.
	for _, check := range []struct {
		id         string
		expectFrom string
	}{
		{expRent1.ID, ""},
		{expRent2.ID, ""},
		{expReassign.ID, "Reassigned from"},
	} {
		resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/expenses/"+check.id, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("get expense %s: %d %s", check.id, resp.StatusCode, string(body))
		}
		var detail ExpenseDetailDTO
		_ = json.Unmarshal(body, &detail)
		if detail.RecurringRuleID != rentRule.ID {
			t.Fatalf("expense %s recurring_rule_id=%q, want %q", check.id, detail.RecurringRuleID, rentRule.ID)
		}
		foundHist := false
		for _, h := range detail.History {
			if h.Event == "recurring_linked" && strings.HasPrefix(h.ID, "bulk-link-") {
				if check.expectFrom != "" && !strings.Contains(h.Detail, check.expectFrom) {
					t.Fatalf("expected reassignment detail %q on %s, got %q", check.expectFrom, check.id, h.Detail)
				}
				foundHist = true
			}
		}
		if !foundHist {
			t.Fatalf("expected synthesized bulk-link history entry on expense %s, got %+v", check.id, detail.History)
		}
	}

	// Idempotent re-submit of already linked IDs emits no extra logs.
	actCountBefore := len(act.Activities)
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, linksPath, map[string]any{
		"expense_ids": []string{expRent1.ID, expRent2.ID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("idempotent bulk link: %d %s", resp.StatusCode, string(body))
	}
	_ = json.Unmarshal(body, &bulkRes)
	if bulkRes.LinkedCount != 0 || bulkRes.ReassignedCount != 0 || len(bulkRes.LinkedIDs) != 0 || bulkRes.Rule.InstanceCount != 3 {
		t.Fatalf("expected no-op idempotent re-submit result (0 linked/reassigned/ids, instance_count=3), got %+v", bulkRes)
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/activity", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET activity after idempotent re-submit: %d %s", resp.StatusCode, string(body))
	}
	_ = json.Unmarshal(body, &act)
	if len(act.Activities) != actCountBefore {
		t.Fatalf("expected activity count unchanged (%d) after idempotent re-submit, got %d", actCountBefore, len(act.Activities))
	}

	// Single-item batch emits the normal single-expense recurring_linked entry.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, linksPath, map[string]any{
		"expense_ids": []string{expSingle.ID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("single-item bulk link: %d %s", resp.StatusCode, string(body))
	}
	_ = json.Unmarshal(body, &bulkRes)
	if bulkRes.LinkedCount != 1 || bulkRes.Rule.InstanceCount != 4 {
		t.Fatalf("unexpected single-item bulkRes: %+v", bulkRes)
	}
	_, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/activity", nil)
	_ = json.Unmarshal(body, &act)
	foundSingleExpLog := false
	for _, a := range act.Activities {
		if a.Action == "recurring_linked" && a.EntityType == "expense" && a.EntityID == expSingle.ID {
			foundSingleExpLog = true
		}
	}
	if !foundSingleExpLog {
		t.Fatalf("expected normal single-expense recurring_linked log for 1-item batch, got %+v", act.Activities)
	}
}

func TestRecurringBulkUnlinkExpenses(t *testing.T) {
	ts, sessions, _, alex, _, eve, gA, gB := setupRefundAPITest(t)

	createRule := func(payee, desc string, amount int64) RecurringRuleDTO {
		t.Helper()
		resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
			"payee":           payee,
			"description":     desc,
			"amount_minor":    amount,
			"paid_by_user_id": alex.ID,
			"frequency":       "monthly",
			"next_run_date":   "2026-12-01",
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create rule %s: %d %s", desc, resp.StatusCode, string(body))
		}
		var r RecurringRuleDTO
		if err := json.Unmarshal(body, &r); err != nil {
			t.Fatalf("decode rule: %v", err)
		}
		return r
	}
	createExpense := func(groupID, userID, payee, desc, date string, amount int64) ExpenseDetailDTO {
		t.Helper()
		resp, body := doRefundReq(t, ts, sessions, userID, http.MethodPost, "/api/groups/"+groupID+"/expenses", map[string]any{
			"payee":           payee,
			"description":     desc,
			"expense_date":    date,
			"amount_minor":    amount,
			"paid_by_user_id": userID,
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create expense %s: %d %s", desc, resp.StatusCode, string(body))
		}
		var e ExpenseDetailDTO
		if err := json.Unmarshal(body, &e); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return e
	}

	rentRule := createRule("Acme Apartments", "Rent", 200000)
	otherRule := createRule("City Utilities", "Electric", 12000)

	expRent1 := createExpense(gA, alex.ID, "Acme Apartments", "May Rent", "2026-05-01", 200000)
	expRent2 := createExpense(gA, alex.ID, "Acme Apartments", "June Rent", "2026-06-01", 200000)
	expSingle := createExpense(gA, alex.ID, "Acme Apartments", "July Rent", "2026-07-01", 200000)
	expOtherRule := createExpense(gA, alex.ID, "City Utilities", "June Electric", "2026-06-05", 12000)
	expUnlinked := createExpense(gA, alex.ID, "Trader Joe's", "Groceries", "2026-11-20", 8500)
	expDeleted := createExpense(gA, alex.ID, "Old Bill", "Cancelled", "2026-03-01", 5000)
	expWrongGroup := createExpense(gB, eve.ID, "Group B Rent", "Wrong Group", "2026-05-01", 150000)

	// Bulk-link 3 expenses to rentRule and 1 expense to otherRule.
	linksPath := "/api/groups/" + gA + "/recurring/" + rentRule.ID + "/links"
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, linksPath, map[string]any{
		"expense_ids": []string{expRent1.ID, expRent2.ID, expSingle.ID},
	}); r.StatusCode != http.StatusOK {
		t.Fatalf("seed bulk link: %d %s", r.StatusCode, string(b))
	}
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+otherRule.ID+"/expenses", map[string]any{
		"expense_id": expOtherRule.ID,
	}); r.StatusCode != http.StatusOK {
		t.Fatalf("attach expOtherRule: %d %s", r.StatusCode, string(b))
	}
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/expenses/"+expDeleted.ID, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("delete expDeleted: %d %s", r.StatusCode, string(b))
	}

	unlinksPath := "/api/groups/" + gA + "/recurring/" + rentRule.ID + "/unlinks"

	// Auth & validation checks.
	if r, _ := doRefundReq(t, ts, sessions, "", http.MethodPost, unlinksPath, map[string]any{"expense_ids": []string{expRent1.ID}}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth bulk unlink = %d, want 401", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, eve.ID, http.MethodPost, unlinksPath, map[string]any{"expense_ids": []string{expRent1.ID}}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member bulk unlink = %d, want 403", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/nonexistent-rule/unlinks", map[string]any{"expense_ids": []string{expRent1.ID}}); r.StatusCode != http.StatusNotFound {
		t.Fatalf("nonexistent rule bulk unlink = %d, want 404", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, unlinksPath, map[string]any{"expense_ids": []string{}}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("empty expense_ids = %d, want 422", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, unlinksPath, map[string]any{"expense_ids": nil}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("null expense_ids = %d, want 422", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, unlinksPath, map[string]any{"expense_ids": []string{expRent1.ID, "   "}}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("whitespace expense_id = %d, want 422", r.StatusCode)
	}
	tooMany := make([]string, 201)
	for i := range tooMany {
		tooMany[i] = "exp-id"
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, unlinksPath, map[string]any{"expense_ids": tooMany}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("over-limit expense_ids = %d, want 422", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, unlinksPath, map[string]any{"expense_ids": []string{strings.Repeat("a", 129)}}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("over-length expense_id = %d, want 422", r.StatusCode)
	}

	// Atomicity / rollback checks: invalid, wrong-group, or deleted ID rejects entire batch.
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, unlinksPath, map[string]any{"expense_ids": []string{expRent1.ID, "missing-exp"}}); r.StatusCode != http.StatusNotFound || strings.Contains(string(b), "missing-exp") {
		t.Fatalf("missing exp in bulk unlink = %d (%s), want 404 without reflecting ID", r.StatusCode, string(b))
	}
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, unlinksPath, map[string]any{"expense_ids": []string{expRent1.ID, expWrongGroup.ID}}); r.StatusCode != http.StatusNotFound || strings.Contains(string(b), expWrongGroup.ID) {
		t.Fatalf("wrong-group exp in bulk unlink = %d (%s), want 404 without reflecting ID", r.StatusCode, string(b))
	}
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, unlinksPath, map[string]any{"expense_ids": []string{expRent1.ID, expDeleted.ID}}); r.StatusCode != http.StatusConflict {
		t.Fatalf("deleted exp in bulk unlink = %d (%s), want 409", r.StatusCode, string(b))
	}

	// Confirm rollback left expRent1 linked to rentRule.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/expenses/"+expRent1.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get expRent1 after rollback: %d %s", resp.StatusCode, string(body))
	}
	var rolledBackExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &rolledBackExp)
	if rolledBackExp.RecurringRuleID != rentRule.ID {
		t.Fatalf("expected rollback to leave expRent1 linked to %s, got %q", rentRule.ID, rolledBackExp.RecurringRuleID)
	}

	// Atomic batch unlink: 2 linked expenses (with duplicate), plus 1 already-unlinked and 1 linked to otherRule (ignored safely).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, unlinksPath, map[string]any{
		"expense_ids": []string{expRent1.ID, expRent2.ID, expRent1.ID, expUnlinked.ID, expOtherRule.ID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bulk unlink: %d %s", resp.StatusCode, string(body))
	}
	var bulkRes struct {
		Rule          RecurringRuleDTO `json:"rule"`
		UnlinkedCount int              `json:"unlinked_count"`
		UnlinkedIDs   []string         `json:"unlinked_ids"`
	}
	if err := json.Unmarshal(body, &bulkRes); err != nil {
		t.Fatalf("decode bulkRes: %v", err)
	}
	if bulkRes.UnlinkedCount != 2 || bulkRes.Rule.InstanceCount != 1 {
		t.Fatalf("unexpected bulkRes: %+v", bulkRes)
	}
	wantIDs := []string{expRent1.ID, expRent2.ID}
	if len(bulkRes.UnlinkedIDs) != len(wantIDs) {
		t.Fatalf("unlinked_ids len=%d, want %d (%v)", len(bulkRes.UnlinkedIDs), len(wantIDs), bulkRes.UnlinkedIDs)
	}
	for i := range wantIDs {
		if bulkRes.UnlinkedIDs[i] != wantIDs[i] {
			t.Fatalf("unlinked_ids[%d]=%q, want %q", i, bulkRes.UnlinkedIDs[i], wantIDs[i])
		}
	}

	// Confirm expOtherRule is still linked to otherRule.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/expenses/"+expOtherRule.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get expOtherRule: %d %s", resp.StatusCode, string(body))
	}
	var otherExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &otherExp)
	if otherExp.RecurringRuleID != otherRule.ID {
		t.Fatalf("expected expOtherRule to remain linked to %s, got %q", otherRule.ID, otherExp.RecurringRuleID)
	}

	// Activity log must contain ONE single summary row for the 2-expense bulk unlink, NOT 2 expense rows,
	// and after_json must NOT contain redundant expense_ids array.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/activity", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET activity: %d %s", resp.StatusCode, string(body))
	}
	var act struct {
		Activities []ActivityLogDTO `json:"activities"`
	}
	_ = json.Unmarshal(body, &act)
	bulkSummaryCount := 0
	perExpLogCount := 0
	for _, a := range act.Activities {
		if a.Action == "recurring_unlinked" && a.EntityType == "recurring" && a.EntityID == rentRule.ID {
			bulkSummaryCount++
			if !strings.Contains(a.Summary, "unlinked 2 expenses from") {
				t.Fatalf("unexpected bulk unlink summary: %q", a.Summary)
			}
			var rawMap map[string]any
			if err := json.Unmarshal([]byte(a.AfterJSON), &rawMap); err != nil {
				t.Fatalf("decode bulk after_json raw map: %v", err)
			}
			if _, hasRedundant := rawMap["expense_ids"]; hasRedundant {
				t.Fatalf("after_json must not contain redundant expense_ids array: %s", a.AfterJSON)
			}
			var meta recurringBulkLinkAuditState
			if err := json.Unmarshal([]byte(a.AfterJSON), &meta); err != nil {
				t.Fatalf("decode bulk after_json: %v", err)
			}
			if meta.RecurringRuleID != rentRule.ID || meta.Count != 2 || len(meta.Expenses) != 2 {
				t.Fatalf("unexpected bulk unlink metadata: %+v", meta)
			}
		}
		if a.Action == "recurring_unlinked" && a.EntityType == "expense" && (a.EntityID == expRent1.ID || a.EntityID == expRent2.ID) {
			perExpLogCount++
		}
	}
	if bulkSummaryCount != 1 {
		t.Fatalf("expected 1 bulk recurring_unlinked summary log, got %d", bulkSummaryCount)
	}
	if perExpLogCount != 0 {
		t.Fatalf("expected 0 flooded per-expense activity logs for bulk unlink, got %d", perExpLogCount)
	}

	// Each unlinked expense must show a synthesized recurring_unlinked entry in its own detail history.
	for _, expID := range wantIDs {
		resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/expenses/"+expID, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("get expense %s: %d %s", expID, resp.StatusCode, string(body))
		}
		var detail ExpenseDetailDTO
		_ = json.Unmarshal(body, &detail)
		if detail.RecurringRuleID != "" {
			t.Fatalf("expense %s recurring_rule_id=%q, want empty", expID, detail.RecurringRuleID)
		}
		foundHist := false
		for _, h := range detail.History {
			if h.Event == "recurring_unlinked" && strings.HasPrefix(h.ID, "bulk-unlink-") {
				if !strings.Contains(h.Detail, "bulk unlink of 2 expenses") {
					t.Fatalf("unexpected bulk unlink history detail on %s: %q", expID, h.Detail)
				}
				foundHist = true
			}
		}
		if !foundHist {
			t.Fatalf("expected synthesized bulk-unlink history entry on expense %s, got %+v", expID, detail.History)
		}
	}

	// Skipped expenses (already unlinked or linked to another rule) must NOT receive a synthesized recurring_unlinked history entry.
	for _, skippedID := range []string{expUnlinked.ID, expOtherRule.ID} {
		resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/expenses/"+skippedID, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("get skipped expense %s: %d %s", skippedID, resp.StatusCode, string(body))
		}
		var detail ExpenseDetailDTO
		_ = json.Unmarshal(body, &detail)
		for _, h := range detail.History {
			if h.Event == "recurring_unlinked" {
				t.Fatalf("skipped expense %s unexpectedly received recurring_unlinked history entry: %+v", skippedID, h)
			}
		}
	}

	// Idempotent re-submit emits 0 extra activity logs and unlinked_count == 0.
	actCountBefore := len(act.Activities)
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, unlinksPath, map[string]any{
		"expense_ids": []string{expRent1.ID, expRent2.ID, expOtherRule.ID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("idempotent bulk unlink: %d %s", resp.StatusCode, string(body))
	}
	_ = json.Unmarshal(body, &bulkRes)
	if bulkRes.UnlinkedCount != 0 || len(bulkRes.UnlinkedIDs) != 0 || bulkRes.Rule.InstanceCount != 1 {
		t.Fatalf("expected no-op idempotent re-submit (0 unlinked/ids, instance_count=1), got %+v", bulkRes)
	}
	_, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/activity", nil)
	_ = json.Unmarshal(body, &act)
	if len(act.Activities) != actCountBefore {
		t.Fatalf("expected activity count unchanged (%d) after idempotent re-submit, got %d", actCountBefore, len(act.Activities))
	}

	// Single-item batch emits the normal single-expense recurring_unlinked entry without a duplicate bulk-unlink- entry.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, unlinksPath, map[string]any{
		"expense_ids": []string{expSingle.ID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("single-item bulk unlink: %d %s", resp.StatusCode, string(body))
	}
	_ = json.Unmarshal(body, &bulkRes)
	if bulkRes.UnlinkedCount != 1 || bulkRes.Rule.InstanceCount != 0 {
		t.Fatalf("unexpected single-item bulkRes: %+v", bulkRes)
	}
	_, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/activity", nil)
	_ = json.Unmarshal(body, &act)
	foundSingleExpLog := false
	for _, a := range act.Activities {
		if a.Action == "recurring_unlinked" && a.EntityType == "expense" && a.EntityID == expSingle.ID {
			foundSingleExpLog = true
		}
	}
	if !foundSingleExpLog {
		t.Fatalf("expected normal single-expense recurring_unlinked log for 1-item batch, got %+v", act.Activities)
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/expenses/"+expSingle.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get expSingle: %d %s", resp.StatusCode, string(body))
	}
	var singleDetail ExpenseDetailDTO
	_ = json.Unmarshal(body, &singleDetail)
	singleUnlinkCount := 0
	for _, h := range singleDetail.History {
		if strings.HasPrefix(h.ID, "bulk-unlink-") {
			t.Fatalf("expSingle must not receive a synthesized bulk-unlink- entry, got %+v", h)
		}
		if h.Event == "recurring_unlinked" {
			singleUnlinkCount++
		}
	}
	if singleUnlinkCount != 1 {
		t.Fatalf("expected exactly 1 recurring_unlinked history entry on expSingle, got %d (%+v)", singleUnlinkCount, singleDetail.History)
	}
}
