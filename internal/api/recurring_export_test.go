package api

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func TestAdvanceOneMonthClampingAndYearGuard(t *testing.T) {
	cases := []struct {
		name string
		date string
		day  int
		want string
	}{
		{"jan 31 non-leap to feb 28", "2026-01-31", 31, "2026-02-28"},
		{"feb 28 restores mar 31", "2026-02-28", 31, "2026-03-31"},
		{"mar 31 to apr 30", "2026-03-31", 31, "2026-04-30"},
		{"apr 30 restores may 31", "2026-04-30", 31, "2026-05-31"},
		{"jan 31 leap year to feb 29", "2024-01-31", 31, "2024-02-29"},
		{"feb 29 leap year restores mar 31", "2024-02-29", 31, "2024-03-31"},
		{"dec 15 rolls year to jan 15", "2026-12-15", 15, "2027-01-15"},
		{"jan 30 to feb 28", "2026-01-30", 30, "2026-02-28"},
		{"feb 28 restores mar 30", "2026-02-28", 30, "2026-03-30"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := advanceOneMonth(tc.date, tc.day)
			if err != nil {
				t.Fatalf("advanceOneMonth(%q, %d) unexpected err: %v", tc.date, tc.day, err)
			}
			if got != tc.want {
				t.Fatalf("advanceOneMonth(%q, %d) = %q, want %q", tc.date, tc.day, got, tc.want)
			}
		})
	}

	if got, err := advanceOneMonth("9999-12-31", 31); err == nil {
		t.Fatalf("expected error advancing past year 9999, got %q", got)
	}
}

func TestRecurringAuthCrossGroupIDORAndValidation(t *testing.T) {
	ts, sessions, _, alex, sam, eve, gA, gB := setupRefundAPITest(t)

	// Create recurring rule in Group B (owned by Eve).
	resp, body := doRefundReq(t, ts, sessions, eve.ID, http.MethodPost, "/api/groups/"+gB+"/recurring", map[string]any{
		"description":     "Group B Rent",
		"amount_minor":    200000,
		"paid_by_user_id": eve.ID,
		"day_of_month":    1,
		"next_run_date":   "2026-12-01",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create Group B rule status=%d body=%s", resp.StatusCode, string(body))
	}
	var ruleB RecurringRuleDTO
	if err := json.Unmarshal(body, &ruleB); err != nil {
		t.Fatalf("decode ruleB: %v", err)
	}

	// Unauthenticated requests -> 401.
	for _, ep := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/groups/" + gA + "/recurring", nil},
		{http.MethodPost, "/api/groups/" + gA + "/recurring", map[string]any{
			"description": "Unauth", "amount_minor": 1000, "paid_by_user_id": alex.ID, "next_run_date": "2026-12-01",
		}},
		{http.MethodPost, "/api/groups/" + gA + "/recurring/" + ruleB.ID + "/confirm", map[string]any{
			"expected_run_date": "2026-12-01",
		}},
		{http.MethodPost, "/api/groups/" + gA + "/recurring/" + ruleB.ID + "/skip", map[string]any{
			"expected_run_date": "2026-12-01",
		}},
		{http.MethodDelete, "/api/groups/" + gA + "/recurring/" + ruleB.ID, nil},
		{http.MethodGet, "/api/groups/" + gA + "/export?format=csv", nil},
		{http.MethodGet, "/api/groups/" + gA + "/export?format=json", nil},
	} {
		r, _ := doRefundReq(t, ts, sessions, "", ep.method, ep.path, ep.body)
		if r.StatusCode != http.StatusUnauthorized {
			t.Errorf("unauth %s %s = %d, want 401", ep.method, ep.path, r.StatusCode)
		}
	}

	// Non-member (Eve on Group A) -> 403.
	for _, ep := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/groups/" + gA + "/recurring", nil},
		{http.MethodPost, "/api/groups/" + gA + "/recurring", map[string]any{
			"description": "Sneak", "amount_minor": 1000, "paid_by_user_id": alex.ID, "next_run_date": "2026-12-01",
		}},
		{http.MethodPost, "/api/groups/" + gA + "/recurring/" + ruleB.ID + "/confirm", map[string]any{
			"expected_run_date": "2026-12-01",
		}},
		{http.MethodPost, "/api/groups/" + gA + "/recurring/" + ruleB.ID + "/skip", map[string]any{
			"expected_run_date": "2026-12-01",
		}},
		{http.MethodDelete, "/api/groups/" + gA + "/recurring/" + ruleB.ID, nil},
		{http.MethodGet, "/api/groups/" + gA + "/export?format=csv", nil},
		{http.MethodGet, "/api/groups/" + gA + "/export?format=json", nil},
	} {
		r, _ := doRefundReq(t, ts, sessions, eve.ID, ep.method, ep.path, ep.body)
		if r.StatusCode != http.StatusForbidden {
			t.Errorf("non-member %s %s = %d, want 403", ep.method, ep.path, r.StatusCode)
		}
	}

	// Cross-group IDOR (Alex on Group A referencing Group B's ruleID) -> 404.
	for _, ep := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/groups/" + gA + "/recurring/" + ruleB.ID + "/confirm", map[string]any{
			"expected_run_date": "2026-12-01",
		}},
		{http.MethodPost, "/api/groups/" + gA + "/recurring/" + ruleB.ID + "/skip", map[string]any{
			"expected_run_date": "2026-12-01",
		}},
		{http.MethodDelete, "/api/groups/" + gA + "/recurring/" + ruleB.ID, nil},
	} {
		r, _ := doRefundReq(t, ts, sessions, alex.ID, ep.method, ep.path, ep.body)
		if r.StatusCode != http.StatusNotFound {
			t.Errorf("cross-group IDOR %s %s = %d, want 404", ep.method, ep.path, r.StatusCode)
		}
	}

	// repeat_monthly on itemized expense rejected with 422.
	r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "Itemized Receipt",
		"expense_date":    "2026-12-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"repeat_monthly":  true,
		"items": []map[string]any{
			{"name": "Item 1", "amount_minor": 1000, "quantity": 1, "assigned_user_ids": []string{alex.ID, sam.ID}},
		},
	})
	if r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("itemized repeat_monthly status=%d want 422 body=%s", r.StatusCode, string(b))
	}

	// Year 9999-12-31 repeat_monthly expense rejected cleanly with 422.
	r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "End of Time Bill",
		"expense_date":    "9999-12-31",
		"amount_minor":    1000,
		"paid_by_user_id": alex.ID,
		"repeat_monthly":  true,
	})
	if r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("year 9999 repeat_monthly status=%d want 422 body=%s", r.StatusCode, string(b))
	}

	// POST /recurring validation parity tests.
	tooManyTags := make([]string, 21)
	for i := range tooManyTags {
		tooManyTags[i] = fmt.Sprintf("tag%d", i)
	}
	badCreateCases := []struct {
		name string
		body map[string]any
	}{
		{"empty description", map[string]any{
			"description": "   ", "amount_minor": 1000, "paid_by_user_id": alex.ID, "next_run_date": "2026-12-01",
		}},
		{"non-member payer", map[string]any{
			"description": "Bill", "amount_minor": 1000, "paid_by_user_id": eve.ID, "next_run_date": "2026-12-01",
		}},
		{"non-USD currency", map[string]any{
			"description": "Bill", "amount_minor": 1000, "currency": "EUR", "paid_by_user_id": alex.ID, "next_run_date": "2026-12-01",
		}},
		{"exact_minor mismatch", map[string]any{
			"description": "Bill", "amount_minor": 1000, "paid_by_user_id": alex.ID, "split_mode": "exact",
			"exact_minor": map[string]int64{alex.ID: 600, sam.ID: 300}, "next_run_date": "2026-12-01",
		}},
		{"invalid calendar date 2026-02-29", map[string]any{
			"description": "Bill", "amount_minor": 1000, "paid_by_user_id": alex.ID, "next_run_date": "2026-02-29",
		}},
		{"amount exceeds MaxLedgerAmountMinor", map[string]any{
			"description": "Bill", "amount_minor": ledger.MaxLedgerAmountMinor + 1, "paid_by_user_id": alex.ID, "next_run_date": "2026-12-01",
		}},
		{"more than 20 tags", map[string]any{
			"description": "Bill", "amount_minor": 1000, "paid_by_user_id": alex.ID, "tags": tooManyTags, "next_run_date": "2026-12-01",
		}},
	}
	for _, tc := range badCreateCases {
		t.Run("POST recurring/"+tc.name, func(t *testing.T) {
			rr, rb := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", tc.body)
			if rr.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("status=%d want 422 body=%s", rr.StatusCode, string(rb))
			}
		})
	}

	// Invalid export format -> 400 application/problem+json; nonexistent group -> 404 application/problem+json.
	r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/export?format=xml", nil)
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid export format status=%d want 400", r.StatusCode)
	}
	if ct := r.Header.Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
		t.Errorf("invalid export format Content-Type=%q want application/problem+json (body=%s)", ct, string(b))
	}
	r, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/export", nil)
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing export format status=%d want 400", r.StatusCode)
	}
	r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/nonexistent-group/export?format=csv", nil)
	if r.StatusCode != http.StatusNotFound {
		t.Fatalf("nonexistent group export status=%d want 404 body=%s", r.StatusCode, string(b))
	}
	if ct := r.Header.Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
		t.Errorf("404 export Content-Type=%q want application/problem+json", ct)
	}
}

func TestRecurringConfirmSkipGuardsAdjustmentsAndLedgerFilters(t *testing.T) {
	ts, sessions, _, alex, sam, eve, gA, _ := setupRefundAPITest(t)

	// 1. Exact split rule (including 0-cent entry & uneven adjustment) + strict confirm/skip validation.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
		"description":     "Gym Pass",
		"tags":            []string{"fitness", "monthly"},
		"amount_minor":    5000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 5000, sam.ID: 0},
		"day_of_month":    15,
		"next_run_date":   "2026-12-15",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create exact recurring status=%d body=%s", resp.StatusCode, string(body))
	}
	var gymRule RecurringRuleDTO
	if err := json.Unmarshal(body, &gymRule); err != nil {
		t.Fatalf("decode gymRule: %v", err)
	}

	// Verify GET /ledger?as_of=...&tag=...&q=... filtering on due_recurring.
	checkLedgerDueCount := func(query string, want int) {
		t.Helper()
		lr, lb := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/ledger"+query, nil)
		if lr.StatusCode != http.StatusOK {
			t.Fatalf("GET ledger%s status=%d body=%s", query, lr.StatusCode, string(lb))
		}
		var l LedgerResponse
		if err := json.Unmarshal(lb, &l); err != nil {
			t.Fatalf("decode ledger: %v", err)
		}
		if len(l.DueRecurring) != want {
			t.Fatalf("GET ledger%s due_recurring len=%d, want %d (%+v)", query, len(l.DueRecurring), want, l.DueRecurring)
		}
	}
	checkLedgerDueCount("?as_of=2026-12-14", 0)
	checkLedgerDueCount("?as_of=2026-12-15", 1)
	checkLedgerDueCount("?as_of=2026-12-15&tag=fitness", 1)
	checkLedgerDueCount("?as_of=2026-12-15&tag=groceries", 0)
	checkLedgerDueCount("?as_of=2026-12-15&q=gym", 1)
	checkLedgerDueCount("?as_of=2026-12-15&q=internet", 0)

	// Omitted expected_run_date -> 422 on confirm & skip.
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+gymRule.ID+"/confirm", map[string]any{}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("confirm without expected_run_date = %d, want 422", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+gymRule.ID+"/skip", map[string]any{}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("skip without expected_run_date = %d, want 422", r.StatusCode)
	}

	// Stale expected_run_date -> 409 on confirm & skip.
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+gymRule.ID+"/confirm", map[string]any{
		"expected_run_date": "2026-11-15",
	}); r.StatusCode != http.StatusConflict {
		t.Fatalf("confirm stale expected_run_date = %d, want 409", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+gymRule.ID+"/skip", map[string]any{
		"expected_run_date": "2026-11-15",
	}); r.StatusCode != http.StatusConflict {
		t.Fatalf("skip stale expected_run_date = %d, want 409", r.StatusCode)
	}

	// Empty explicit expense_date / whitespace paid_by_user_id / non-member paid_by_user_id -> 422.
	for _, bad := range []map[string]any{
		{"expected_run_date": "2026-12-15", "expense_date": ""},
		{"expected_run_date": "2026-12-15", "paid_by_user_id": "   "},
		{"expected_run_date": "2026-12-15", "paid_by_user_id": eve.ID},
	} {
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+gymRule.ID+"/confirm", bad)
		if r.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("confirm with %v = %d want 422 body=%s", bad, r.StatusCode, string(b))
		}
	}

	// Confirm exact rule with adjusted amount ($55.00), paid_by_user_id override (Sam), expense_date override, and note -> preserves 0-cent entry for Sam!
	resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+gymRule.ID+"/confirm", map[string]any{
		"expected_run_date": "2026-12-15",
		"amount_minor":      5500,
		"expense_date":      "2026-12-16",
		"paid_by_user_id":   sam.ID,
		"note":              "Annual rate bump",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("confirm adjusted exact rule status=%d body=%s", resp.StatusCode, string(body))
	}
	var gymConf struct {
		Expense ExpenseDetailDTO `json:"expense"`
		Rule    RecurringRuleDTO `json:"rule"`
	}
	if err := json.Unmarshal(body, &gymConf); err != nil {
		t.Fatalf("decode gymConf: %v", err)
	}
	if gymConf.Expense.ExpenseDate != "2026-12-16" || gymConf.Expense.PaidByUserID != sam.ID {
		t.Fatalf("overrides not applied: date=%s paidBy=%s", gymConf.Expense.ExpenseDate, gymConf.Expense.PaidByUserID)
	}
	if len(gymConf.Expense.Comments) != 1 || gymConf.Expense.Comments[0].Body != "Annual rate bump" {
		t.Fatalf("expected note comment on confirmed expense, got %+v", gymConf.Expense.Comments)
	}
	gymOwed := map[string]int64{}
	for _, sp := range gymConf.Expense.Splits {
		gymOwed[sp.UserID] = sp.OwedMinor
	}
	if gymOwed[alex.ID] != 5500 || gymOwed[sam.ID] != 0 {
		t.Fatalf("exact 0-cent preservation failed: %v", gymOwed)
	}

	// Skip Jan 15 -> next becomes Feb 15; confirming skipped Jan 15 returns 409; confirming Feb 15 succeeds!
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+gymRule.ID+"/skip", map[string]any{
		"expected_run_date": "2027-01-15",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("skip 2027-01-15 status=%d want 200", resp.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+gymRule.ID+"/confirm", map[string]any{
		"expected_run_date": "2027-01-15",
	}); r.StatusCode != http.StatusConflict {
		t.Fatalf("confirm after skip status=%d want 409", r.StatusCode)
	}
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+gymRule.ID+"/confirm", map[string]any{
		"expected_run_date": "2027-02-15",
	}); r.StatusCode != http.StatusCreated {
		t.Fatalf("confirm 2027-02-15 after skip status=%d want 201 body=%s", r.StatusCode, string(b))
	}

	// 2. Adjusted exact split with uneven BigInt rounding (3000/2000 -> 5501: 3301 + 2200 = 5501).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
		"description":     "Uneven Exact Bill",
		"amount_minor":    5000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 3000, sam.ID: 2000},
		"next_run_date":   "2026-12-10",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create uneven exact status=%d body=%s", resp.StatusCode, string(body))
	}
	var unevenRule RecurringRuleDTO
	_ = json.Unmarshal(body, &unevenRule)
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+unevenRule.ID+"/confirm", map[string]any{
		"expected_run_date": "2026-12-10",
		"amount_minor":      5501,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("confirm uneven exact status=%d body=%s", resp.StatusCode, string(body))
	}
	var unevenConf struct {
		Expense ExpenseDetailDTO `json:"expense"`
	}
	_ = json.Unmarshal(body, &unevenConf)
	var sum int64
	for _, sp := range unevenConf.Expense.Splits {
		sum += sp.OwedMinor
	}
	if sum != 5501 {
		t.Fatalf("uneven exact adjusted split sum = %d, want 5501 (%+v)", sum, unevenConf.Expense.Splits)
	}

	// 3. Adjusted percent (70/30) and shares (2:1) recurring confirmations.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
		"description":     "Percent Bill",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "percent",
		"percents":        map[string]float64{alex.ID: 70, sam.ID: 30},
		"next_run_date":   "2026-12-10",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create percent rule status=%d body=%s", resp.StatusCode, string(body))
	}
	var pctRule RecurringRuleDTO
	_ = json.Unmarshal(body, &pctRule)
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+pctRule.ID+"/confirm", map[string]any{
		"expected_run_date": "2026-12-10",
		"amount_minor":      20000,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("confirm percent rule status=%d body=%s", resp.StatusCode, string(body))
	}
	var pctConf struct {
		Expense ExpenseDetailDTO `json:"expense"`
	}
	_ = json.Unmarshal(body, &pctConf)
	pctOwed := map[string]int64{}
	for _, sp := range pctConf.Expense.Splits {
		pctOwed[sp.UserID] = sp.OwedMinor
	}
	if pctOwed[alex.ID] != 14000 || pctOwed[sam.ID] != 6000 {
		t.Fatalf("percent adjusted splits = %v, want alex=14000 sam=6000", pctOwed)
	}

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
		"description":     "Shares Bill",
		"amount_minor":    9000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "shares",
		"shares":          map[string]float64{alex.ID: 2, sam.ID: 1},
		"next_run_date":   "2026-12-10",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create shares rule status=%d body=%s", resp.StatusCode, string(body))
	}
	var shRule RecurringRuleDTO
	_ = json.Unmarshal(body, &shRule)
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+shRule.ID+"/confirm", map[string]any{
		"expected_run_date": "2026-12-10",
		"amount_minor":      12000,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("confirm shares rule status=%d body=%s", resp.StatusCode, string(body))
	}
	var shConf struct {
		Expense ExpenseDetailDTO `json:"expense"`
	}
	_ = json.Unmarshal(body, &shConf)
	shOwed := map[string]int64{}
	for _, sp := range shConf.Expense.Splits {
		shOwed[sp.UserID] = sp.OwedMinor
	}
	if shOwed[alex.ID] != 8000 || shOwed[sam.ID] != 4000 {
		t.Fatalf("shares adjusted splits = %v, want alex=8000 sam=4000", shOwed)
	}

	// 4. Year 9999-12-31 confirm & skip rejected cleanly with 422.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
		"description":     "Far Future Bill",
		"amount_minor":    1000,
		"paid_by_user_id": alex.ID,
		"next_run_date":   "9999-12-31",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create 9999 rule status=%d body=%s", resp.StatusCode, string(body))
	}
	var farRule RecurringRuleDTO
	_ = json.Unmarshal(body, &farRule)
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+farRule.ID+"/confirm", map[string]any{
		"expected_run_date": "9999-12-31",
	}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("confirm 9999-12-31 status=%d want 422", r.StatusCode)
	}
	if r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+farRule.ID+"/skip", map[string]any{
		"expected_run_date": "9999-12-31",
	}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("skip 9999-12-31 status=%d want 422", r.StatusCode)
	}
}

func TestRecurringDefaultSplitInheritanceMonthEndAndStop(t *testing.T) {
	ts, sessions, _, alex, sam, _, gA, _ := setupRefundAPITest(t)

	// Create expense on 2026-01-31 with repeat_monthly=true using group default split.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "Month-End Rent",
		"expense_date":    "2026-01-31",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"tags":            []string{"housing"},
		"repeat_monthly":  true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repeat expense status=%d body=%s", resp.StatusCode, string(body))
	}
	var createdExp ExpenseDetailDTO
	if err := json.Unmarshal(body, &createdExp); err != nil {
		t.Fatalf("decode created expense: %v", err)
	}
	if createdExp.RecurringRuleID == "" {
		t.Fatal("expected recurring_rule_id to be populated")
	}

	// Change group default split to 60/40 BEFORE confirming February's recurring bill.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/default-split", map[string]any{
		"default_split_mode": "percent",
		"default_split_config": map[string]any{
			"percents": map[string]float64{alex.ID: 60, sam.ID: 40},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update default split status=%d body=%s", resp.StatusCode, string(body))
	}

	// Confirm Feb 28 (clamped from day 31) -> should inherit 60/40 and advance to Mar 31!
	resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+createdExp.RecurringRuleID+"/confirm", map[string]any{
		"expected_run_date": "2026-02-28",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("confirm feb 28 status=%d body=%s", resp.StatusCode, string(body))
	}
	var conf struct {
		Expense ExpenseDetailDTO `json:"expense"`
		Rule    RecurringRuleDTO `json:"rule"`
	}
	if err := json.Unmarshal(body, &conf); err != nil {
		t.Fatalf("decode confirm: %v", err)
	}
	if conf.Rule.NextRunDate != "2026-03-31" {
		t.Fatalf("rule next_run_date = %q, want 2026-03-31", conf.Rule.NextRunDate)
	}
	if conf.Expense.SplitMode != "percent" {
		t.Fatalf("confirmed expense split_mode = %q, want percent (inherited current default)", conf.Expense.SplitMode)
	}
	owed := make(map[string]int64)
	for _, sp := range conf.Expense.Splits {
		owed[sp.UserID] = sp.OwedMinor
	}
	if owed[alex.ID] != 6000 || owed[sam.ID] != 4000 {
		t.Fatalf("confirmed splits = %v, want alex=6000 sam=4000", owed)
	}

	// Stop repeating -> active becomes false, subsequent confirm/skip/delete returns 409.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+createdExp.RecurringRuleID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stop recurring status=%d body=%s", resp.StatusCode, string(body))
	}
	var stopped struct {
		Rule RecurringRuleDTO `json:"rule"`
	}
	if err := json.Unmarshal(body, &stopped); err != nil {
		t.Fatalf("decode stop: %v", err)
	}
	if stopped.Rule.Active {
		t.Fatal("expected rule.Active = false after DELETE")
	}

	rConf, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+createdExp.RecurringRuleID+"/confirm", map[string]any{
		"expected_run_date": "2026-03-31",
	})
	if rConf.StatusCode != http.StatusConflict {
		t.Fatalf("confirm inactive rule = %d, want 409", rConf.StatusCode)
	}
	rSkip, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+createdExp.RecurringRuleID+"/skip", map[string]any{
		"expected_run_date": "2026-03-31",
	})
	if rSkip.StatusCode != http.StatusConflict {
		t.Fatalf("skip inactive rule = %d, want 409", rSkip.StatusCode)
	}
	rDel, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+createdExp.RecurringRuleID, nil)
	if rDel.StatusCode != http.StatusConflict {
		t.Fatalf("delete inactive rule = %d, want 409", rDel.StatusCode)
	}
}

func TestRecurringConcurrentDoubleConfirmAndSkipRace(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "race.db")
	sqlDB, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open file db: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	q := sqlc.New(sqlDB)
	sessions, err := auth.NewSessionManager([]byte("recurring-race-test-secret-32-by"), false)
	if err != nil {
		t.Fatalf("session manager: %v", err)
	}
	router, _ := NewRouter(Deps{
		DB:       sqlDB,
		Queries:  q,
		Sessions: sessions,
		Env:      "test",
		DevAuth:  true,
	})
	ts := httptest.NewServer(router)
	defer ts.Close()

	now := db.NowRFC3339()
	alex, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u-alex", Email: "alex@example.com", Name: "Alex", CreatedAt: now})
	if err != nil {
		t.Fatalf("create alex: %v", err)
	}
	sam, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u-sam", Email: "sam@example.com", Name: "Sam", CreatedAt: now})
	if err != nil {
		t.Fatalf("create sam: %v", err)
	}
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":       "Race Group",
		"member_ids": []string{sam.ID},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+grp.ID+"/recurring", map[string]any{
		"description":     "Sonic Fiber",
		"amount_minor":    5000,
		"paid_by_user_id": alex.ID,
		"day_of_month":    1,
		"next_run_date":   "2026-12-01",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create recurring status=%d body=%s", resp.StatusCode, string(body))
	}
	var rule RecurringRuleDTO
	if err := json.Unmarshal(body, &rule); err != nil {
		t.Fatalf("decode rule: %v", err)
	}

	// 1. Two concurrent confirmations for the exact same due date -> 1x201 + 1x409.
	start := make(chan struct{})
	statuses := make([]int, 2)
	var wg sync.WaitGroup
	users := []string{alex.ID, sam.ID}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			r, _ := doRefundReq(t, ts, sessions, users[idx], http.MethodPost, "/api/groups/"+grp.ID+"/recurring/"+rule.ID+"/confirm", map[string]any{
				"expected_run_date": "2026-12-01",
			})
			statuses[idx] = r.StatusCode
		}(i)
	}
	close(start)
	wg.Wait()

	created, conflict := 0, 0
	for _, st := range statuses {
		switch st {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
			conflict++
		}
	}
	if created != 1 || conflict != 1 {
		t.Fatalf("concurrent double-confirm statuses = %v, want strictly 1x201 and 1x409", statuses)
	}

	exps, err := q.ListGroupActiveExpenses(ctx, grp.ID)
	if err != nil {
		t.Fatalf("list expenses: %v", err)
	}
	if len(exps) != 1 {
		t.Fatalf("active expense count = %d, want 1", len(exps))
	}

	// 2. Concurrent skip + confirm on the next occurrence (2027-01-01) -> strictly one wins and one gets 409.
	start2 := make(chan struct{})
	var confirmStatus, skipStatus int
	var wg2 sync.WaitGroup
	wg2.Add(2)
	go func() {
		defer wg2.Done()
		<-start2
		r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+grp.ID+"/recurring/"+rule.ID+"/confirm", map[string]any{
			"expected_run_date": "2027-01-01",
		})
		confirmStatus = r.StatusCode
	}()
	go func() {
		defer wg2.Done()
		<-start2
		r, _ := doRefundReq(t, ts, sessions, sam.ID, http.MethodPost, "/api/groups/"+grp.ID+"/recurring/"+rule.ID+"/skip", map[string]any{
			"expected_run_date": "2027-01-01",
		})
		skipStatus = r.StatusCode
	}()
	close(start2)
	wg2.Wait()

	confirmWon := confirmStatus == http.StatusCreated && skipStatus == http.StatusConflict
	skipWon := skipStatus == http.StatusOK && confirmStatus == http.StatusConflict
	if !confirmWon && !skipWon {
		t.Fatalf("concurrent skip+confirm statuses = (confirm=%d, skip=%d), want exactly one winner and one 409", confirmStatus, skipStatus)
	}
}

func TestCSVFormulaNeutralizationAndJSONBackupCompleteness(t *testing.T) {
	ts, sessions, queries, alex, sam, _, _, _ := setupRefundAPITest(t)

	// Create a valid group via API, then inject quotes/CRLF directly in SQLite to simulate a
	// legacy row and keep defense-in-depth Content-Disposition slugifying covered.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":       "Café \"Home\" Ledger",
		"member_ids": []string{sam.ID},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create special-name group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode grp: %v", err)
	}
	gA := grp.ID
	if _, err := queries.UpdateGroupDetails(context.Background(), sqlc.UpdateGroupDetailsParams{
		Name:           "Café \"Home\"\r\nLedger",
		Icon:           grp.Icon,
		SimplifyDebts:  1,
		CategoriesJson: marshalJSONString(append(grp.Categories, "=EVILCAT"), "[]"),
		ID:             gA,
	}); err != nil {
		t.Fatalf("seed legacy CRLF group name: %v", err)
	}

	// 1. Formula-payload expense with tags, metadata, initial comment, and repeat_monthly.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"payee":           "=SUM(1,1)",
		"description":     "=CMD|' /C calc'!A0",
		"category":        "=EVILCAT",
		"expense_date":    "2026-12-05",
		"amount_minor":    1234,
		"paid_by_user_id": alex.ID,
		"tags":            []string{"+formula", "@tag"},
		"metadata":        map[string]string{"ref": "INV-99"},
		"comment":         "Check formula neutralization",
		"repeat_monthly":  true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create formula expense status=%d body=%s", resp.StatusCode, string(body))
	}
	var exp ExpenseDetailDTO
	if err := json.Unmarshal(body, &exp); err != nil {
		t.Fatalf("decode exp: %v", err)
	}

	// Expense reaction AND comment reaction (asserting 200 OK!).
	resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodPost, "/api/groups/"+gA+"/reactions", map[string]any{
		"entity_type": "expense", "entity_id": exp.ID, "emoji": "🧾",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add expense reaction status=%d body=%s", resp.StatusCode, string(body))
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/reactions", map[string]any{
		"entity_type": "comment", "entity_id": exp.Comments[0].ID, "emoji": "👍",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add comment reaction status=%d body=%s", resp.StatusCode, string(body))
	}

	// 2. Itemized expense (tests expense_items in JSON backup).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "Itemized Market",
		"expense_date":    "2026-12-06",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"tax_minor":       100,
		"items": []map[string]any{
			{"name": "Apples", "amount_minor": 1000, "quantity": 2, "assigned_user_ids": []string{alex.ID, sam.ID}},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create itemized expense status=%d body=%s", resp.StatusCode, string(body))
	}

	// 3. Soft-deleted expense (excluded from CSV, preserved in JSON).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "Deleted Noise Expense",
		"expense_date":    "2026-12-06",
		"amount_minor":    999,
		"paid_by_user_id": alex.ID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create deleted expense status=%d body=%s", resp.StatusCode, string(body))
	}
	var delExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &delExp)
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/expenses/"+delExp.ID, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("delete noise expense status=%d body=%s", r.StatusCode, string(b))
	}

	// 4. Confirmed refund + soft-deleted refund (excluded from CSV, preserved in JSON).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+exp.ID+"/refunds", map[string]any{
		"description":  "-2+3",
		"refund_date":  "2026-12-06",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 234,
		"note":         "=HYPERLINK(\"http://evil\")",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create refund status=%d body=%s", resp.StatusCode, string(body))
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+exp.ID+"/refunds", map[string]any{
		"description":  "Deleted Noise Refund",
		"refund_date":  "2026-12-06",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 100,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create deleted refund status=%d body=%s", resp.StatusCode, string(body))
	}
	var delRef RefundDTO
	_ = json.Unmarshal(body, &delRef)
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/refunds/"+delRef.ID, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("delete noise refund status=%d body=%s", r.StatusCode, string(b))
	}

	// 5. Settle exact balance ($10.50: $5.00 net from formula exp+refund + $5.50 from itemized) to stamp C1 + snapshots + settlement_user_checkpoints.
	resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodPost, "/api/groups/"+gA+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 1050,
		"method":       "venmo",
		"note":         "@evil-note",
		"settled_date": "2026-12-07",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create settlement status=%d body=%s", resp.StatusCode, string(body))
	}

	// 6. Post-settlement edit creating an adjustment.
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/expenses/"+exp.ID, map[string]any{
		"amount_minor": 1434,
	}); r.StatusCode != http.StatusOK {
		t.Fatalf("post-settlement edit status=%d body=%s", r.StatusCode, string(b))
	}

	// Verify CSV export headers, safe Content-Disposition, formula neutralization, and omission of deleted records.
	csvResp, csvBody := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/export?format=csv", nil)
	if csvResp.StatusCode != http.StatusOK {
		t.Fatalf("CSV export status=%d body=%s", csvResp.StatusCode, string(csvBody))
	}
	if ct := csvResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Errorf("CSV Content-Type = %q", ct)
	}
	if cc := csvResp.Header.Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("CSV Cache-Control = %q, want private, no-store", cc)
	}
	if vary := csvResp.Header.Get("Vary"); !strings.Contains(vary, "Cookie") {
		t.Errorf("CSV Vary = %q, want Cookie", vary)
	}
	if nosniff := csvResp.Header.Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Errorf("CSV X-Content-Type-Options = %q, want nosniff", nosniff)
	}
	disp := csvResp.Header.Get("Content-Disposition")
	if disp != `attachment; filename="splitledger-caf-home-ledger.csv"` {
		t.Errorf("CSV Content-Disposition = %q, want safe slugified filename", disp)
	}

	records, err := csv.NewReader(bytes.NewReader(csvBody)).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	if len(records) < 2 || records[0][3] != "payee" || records[0][4] != "description" || records[0][5] != "category" || records[0][6] != "tags" {
		t.Fatalf("unexpected CSV header: %v", records[0])
	}
	if strings.Contains(string(csvBody), "Deleted Noise Expense") || strings.Contains(string(csvBody), "Deleted Noise Refund") {
		t.Fatalf("CSV export should exclude soft-deleted expenses and refunds")
	}
	var foundExp, foundRef, foundSt, foundLine bool
	for _, row := range records[1:] {
		switch row[0] {
		case "expense":
			if strings.Contains(row[4], "CMD") {
				foundExp = true
				if row[3] != "'=SUM(1,1)" {
					t.Errorf("expense payee not neutralized: %q", row[3])
				}
				if !strings.HasPrefix(row[4], "'=CMD") {
					t.Errorf("expense description not neutralized: %q", row[4])
				}
				if row[5] != "'=EVILCAT" {
					t.Errorf("expense category starting with formula char not neutralized: %q", row[5])
				}
				if !strings.HasPrefix(row[6], "'") {
					t.Errorf("expense tags starting with formula char not neutralized: %q", row[6])
				}
				if row[7] != "1434" || row[8] != "14.34" {
					t.Errorf("numeric columns altered: amount_minor=%q amount=%q", row[7], row[8])
				}
			}
		case "refund":
			foundRef = true
			if row[4] != "'-2+3" {
				t.Errorf("refund description not neutralized: %q", row[4])
			}
			if row[5] != "'=EVILCAT" {
				t.Errorf("refund category not neutralized: %q", row[5])
			}
			if !strings.HasPrefix(row[13], "'=HYPERLINK") {
				t.Errorf("refund note not neutralized: %q", row[13])
			}
			if row[7] != "234" || row[8] != "2.34" {
				t.Errorf("refund numeric columns altered: %q %q", row[7], row[8])
			}
		case "settlement":
			foundSt = true
			if row[13] != "'@evil-note" {
				t.Errorf("settlement note not neutralized: %q", row[13])
			}
		case "settlement_line":
			foundLine = true
			if row[11] != "C1" {
				t.Errorf("settlement_line status = %q, want C1", row[11])
			}
		}
	}
	if !foundExp || !foundRef || !foundSt || !foundLine {
		t.Fatalf("missing CSV row types: exp=%t ref=%t st=%t line=%t", foundExp, foundRef, foundSt, foundLine)
	}

	// Verify lossless JSON backup export.
	jsonResp, jsonBody := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/export?format=json", nil)
	if jsonResp.StatusCode != http.StatusOK {
		t.Fatalf("JSON export status=%d body=%s", jsonResp.StatusCode, string(jsonBody))
	}
	if ct := jsonResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("JSON Content-Type = %q", ct)
	}
	if jdisp := jsonResp.Header.Get("Content-Disposition"); jdisp != `attachment; filename="splitledger-caf-home-ledger-backup.json"` {
		t.Errorf("JSON Content-Disposition = %q", jdisp)
	}
	// Verify compact JSON (single line + trailing newline).
	if bytes.Count(bytes.TrimRight(jsonBody, "\n"), []byte("\n")) != 0 {
		t.Errorf("expected compact single-line JSON backup")
	}
	var backup GroupBackupExport
	if err := json.Unmarshal(jsonBody, &backup); err != nil {
		t.Fatalf("decode JSON backup: %v", err)
	}
	if backup.SchemaVersion != 2 {
		t.Errorf("schema_version = %d, want 2", backup.SchemaVersion)
	}
	if backup.ExportedAt == "" || backup.Group.ID != gA || len(backup.Members) != 2 {
		t.Fatalf("unexpected backup header: %+v", backup.Group)
	}
	// Soft-deleted expense and itemized expense must all be preserved in lossless JSON backup.
	if len(backup.Expenses) != 3 {
		t.Fatalf("backup.Expenses len = %d, want 3 (active formula, itemized, soft-deleted)", len(backup.Expenses))
	}
	var sawItemized, sawDeletedExp, sawCommentReaction bool
	for _, e := range backup.Expenses {
		if e.ID == exp.ID {
			if e.Payee != "=SUM(1,1)" {
				t.Errorf("JSON backup altered payee: %q", e.Payee)
			}
			if e.Description != "=CMD|' /C calc'!A0" {
				t.Errorf("JSON backup altered description: %q", e.Description)
			}
			if e.Category != "=EVILCAT" {
				t.Errorf("JSON backup expense category = %q, want =EVILCAT", e.Category)
			}
			if len(e.Comments) == 1 && len(e.Comments[0].Reactions) == 1 {
				sawCommentReaction = true
			}
		}
		if len(e.Items) == 1 && e.Items[0].Name == "Apples" {
			sawItemized = true
			if e.Category != "Groceries" {
				t.Errorf("JSON backup itemized Market category = %q, want Groceries", e.Category)
			}
		}
		if e.ID == delExp.ID && e.DeletedAt != "" {
			sawDeletedExp = true
		}
	}
	if !sawItemized || !sawDeletedExp || !sawCommentReaction {
		t.Fatalf("JSON backup missing itemized=%t deletedExp=%t commentReaction=%t", sawItemized, sawDeletedExp, sawCommentReaction)
	}
	// Soft-deleted refund preserved in lossless JSON backup.
	if len(backup.Refunds) != 2 {
		t.Fatalf("backup.Refunds len = %d, want 2 (active + deleted)", len(backup.Refunds))
	}
	if len(backup.ReactionRows) != 2 || backup.ReactionRows[0].ID == "" || backup.ReactionRows[0].CreatedAt == "" {
		t.Fatalf("expected 2 raw reaction_rows with id and created_at, got %+v", backup.ReactionRows)
	}
	if len(backup.SettlementUserCheckpoints) != 2 {
		t.Fatalf("expected 2 settlement_user_checkpoints, got %+v", backup.SettlementUserCheckpoints)
	}
	if len(backup.Snapshots.ExpenseUserSnapshots) == 0 || len(backup.Snapshots.RefundUserSnapshots) == 0 {
		t.Fatalf("JSON backup missing snapshots: exp=%d ref=%d", len(backup.Snapshots.ExpenseUserSnapshots), len(backup.Snapshots.RefundUserSnapshots))
	}
	sawFormulaSnapPayee := false
	for _, sn := range backup.Snapshots.ExpenseUserSnapshots {
		if sn.Category == "" {
			t.Errorf("JSON backup snapshot %s missing category", sn.ID)
		}
		if sn.ExpenseID == exp.ID {
			sawFormulaSnapPayee = true
			if sn.Payee != "=SUM(1,1)" {
				t.Errorf("JSON backup snapshot %s payee = %q, want =SUM(1,1)", sn.ID, sn.Payee)
			}
		}
	}
	if !sawFormulaSnapPayee {
		t.Fatalf("JSON backup missing snapshot for formula expense %s", exp.ID)
	}
	if len(backup.Adjustments) != 2 {
		t.Fatalf("expected 2 adjustments (Alex + Sam), got %d", len(backup.Adjustments))
	}
	if len(backup.RecurringRules) != 1 || len(backup.ActivityLogs) == 0 {
		t.Fatalf("JSON backup missing recurring rules or activity logs: rules=%d logs=%d", len(backup.RecurringRules), len(backup.ActivityLogs))
	}
	if backup.RecurringRules[0].Category != "=EVILCAT" {
		t.Errorf("JSON backup recurring rule category = %q, want =EVILCAT", backup.RecurringRules[0].Category)
	}
}

func TestNeutralizeCSVText(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"", ""},
		{"Groceries", "Groceries"},
		{"=SUM(A1)", "'=SUM(A1)"},
		{"+1+1", "'+1+1"},
		{"-2+3", "'-2+3"},
		{"@cmd", "'@cmd"},
		{"\t=1", "'\t=1"},
		{"\r=1", "'\r=1"},
		{"\n=1", "'\n=1"},
		{" \n=1", "' \n=1"},
		{"\v=1", "'\v=1"},
		{"\f=1", "'\f=1"},
		{"\u00a0=1", "'\u00a0=1"},
		{"  =1", "'  =1"},
	}
	for _, tc := range cases {
		if got := neutralizeCSVText(tc.in); got != tc.want {
			t.Errorf("neutralizeCSVText(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRecurringLegacyExactCentsFallback(t *testing.T) {
	// Unit check: legacy exact_cents parses into ExactMinor and re-serializes as exact_minor only.
	parsed := parseRecurringSplitConfigJSON(`{"exact_cents":{"u1":500,"u2":500}}`)
	if parsed.ExactMinor["u1"] != 500 || parsed.ExactMinor["u2"] != 500 {
		t.Fatalf("parseRecurringSplitConfigJSON legacy = %+v, want u1=500 u2=500", parsed)
	}
	rawOut, err := json.Marshal(parsed)
	if err != nil {
		t.Fatalf("marshal parsed recurring config: %v", err)
	}
	if !strings.Contains(string(rawOut), `"exact_minor"`) || strings.Contains(string(rawOut), "exact_cents") {
		t.Fatalf("re-serialized recurring config = %s, want exact_minor only", string(rawOut))
	}

	// API check: seeded pre-014 recurring rule with exact_cents loads as exact_minor and confirms cleanly.
	ts, sessions, q, alex, sam, _, gA, _ := setupRefundAPITest(t)
	ctx := context.Background()
	now := db.NowRFC3339()
	rule, err := q.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rr_legacy_exact",
		GroupID:         gA,
		Payee:           "Legacy Utility",
		Description:     "Water",
		Icon:            "💧",
		Category:        "Utilities",
		TagsJson:        "[]",
		AmountMinor:     1000,
		Currency:        "USD",
		PaidByUserID:    alex.ID,
		SplitMode:       "exact",
		SplitConfigJson: fmt.Sprintf(`{"exact_cents":{%q:300,%q:700}}`, alex.ID, sam.ID),
		Frequency:       "monthly", IntervalCount: 1, IntervalUnit: "months",
		DayOfMonth:  1,
		NextRunDate: "2026-12-01",
		Active:      1,
		CreatedBy:   alex.ID,
		CreatedAt:   now,
		UpdatedAt:   now,
	})
	if err != nil {
		t.Fatalf("seed legacy recurring rule: %v", err)
	}

	// Confirm the due recurring rule using its legacy exact_cents split config.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+rule.ID+"/confirm", map[string]any{
		"expected_run_date": "2026-12-01",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("confirm legacy exact recurring rule status=%d body=%s", resp.StatusCode, string(body))
	}
	if strings.Contains(string(body), "exact_cents") {
		t.Fatalf("confirm response leaked exact_cents: %s", string(body))
	}
	var confirmed struct {
		Expense ExpenseDetailDTO `json:"expense"`
		Rule    RecurringRuleDTO `json:"rule"`
	}
	if err := json.Unmarshal(body, &confirmed); err != nil {
		t.Fatalf("decode confirm response: %v", err)
	}
	splitMap := map[string]int64{}
	for _, sp := range confirmed.Expense.Splits {
		splitMap[sp.UserID] = sp.OwedMinor
	}
	if splitMap[alex.ID] != 300 || splitMap[sam.ID] != 700 {
		t.Fatalf("confirmed splits = %+v, want %s=300 %s=700", splitMap, alex.ID, sam.ID)
	}
	if confirmed.Rule.SplitConfig.ExactMinor[alex.ID] != 300 || confirmed.Rule.SplitConfig.ExactMinor[sam.ID] != 700 {
		t.Fatalf("confirmed rule split_config = %+v, want exact_minor 300/700", confirmed.Rule.SplitConfig)
	}
}
