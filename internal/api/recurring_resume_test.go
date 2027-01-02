package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

func TestRecurringResumeLifecycleAndGuards(t *testing.T) {
	ts, sessions, _, alex, sam, outsider, gA, _ := setupRefundAPITest(t)

	// 1. Create a recurring bill via an expense so it starts with 1 linked instance.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"payee":               "Spotify",
		"description":         "Family Plan",
		"expense_date":        "2026-06-15",
		"amount_minor":        1699,
		"paid_by_user_id":     alex.ID,
		"repeat_monthly":      true,
		"recurring_frequency": "monthly",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create recurring expense status=%d body=%s", resp.StatusCode, string(body))
	}
	var createdExp ExpenseDetailDTO
	if err := json.Unmarshal(body, &createdExp); err != nil {
		t.Fatalf("decode createdExp: %v", err)
	}
	ruleID := createdExp.RecurringRuleID
	if ruleID == "" {
		t.Fatal("expected recurring_rule_id on created expense")
	}

	// Create a second linked expense by confirming the initial due date (2026-07-15).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+ruleID+"/confirm", map[string]any{
		"expected_run_date": "2026-07-15",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("confirm initial occurrence status=%d body=%s", resp.StatusCode, string(body))
	}
	// Now rule next_run_date is 2026-08-15 with 2 linked instances.

	// 2. Unauthenticated (401), non-member (403), missing rule (404), already active (409).
	unauthReq, err := http.NewRequest(http.MethodPost, ts.URL+"/api/groups/"+gA+"/recurring/"+ruleID+"/resume", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("new unauth req: %v", err)
	}
	unauthReq.Header.Set("Content-Type", "application/json")
	unauthResp, err := http.DefaultClient.Do(unauthReq)
	if err != nil {
		t.Fatalf("unauth do: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated resume status=%d want 401", unauthResp.StatusCode)
	}

	resp, body = doRefundReq(t, ts, sessions, outsider.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+ruleID+"/resume", map[string]any{})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("outsider resume status=%d want 403 body=%s", resp.StatusCode, string(body))
	}

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/nonexistent-rule-id/resume", map[string]any{})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing rule resume status=%d want 404 body=%s", resp.StatusCode, string(body))
	}

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+ruleID+"/resume", map[string]any{})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("active rule resume status=%d want 409 body=%s", resp.StatusCode, string(body))
	}

	// 3. Stop the rule and verify linked history stays at 2.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+ruleID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stop rule status=%d body=%s", resp.StatusCode, string(body))
	}
	var stoppedWrap struct {
		Rule RecurringRuleDTO `json:"rule"`
	}
	if err := json.Unmarshal(body, &stoppedWrap); err != nil {
		t.Fatalf("decode stoppedWrap: %v", err)
	}
	if stoppedWrap.Rule.Active {
		t.Fatal("expected stopped rule to be inactive")
	}
	if stoppedWrap.Rule.InstanceCount != 2 {
		t.Fatalf("stopped instance_count=%d want 2", stoppedWrap.Rule.InstanceCount)
	}

	// 4. Invalid next_run_date returns 422 while stopped.
	resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+ruleID+"/resume", map[string]any{
		"next_run_date": "2027-13-40",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid next_run_date status=%d want 422 body=%s", resp.StatusCode, string(body))
	}

	// 5. Default resume advances stale paused date (2026-08-15) to next upcoming occurrence >= today UTC.
	today := time.Now().UTC().Format("2006-01-02")
	wantDefaultNext, err := ledger.NextUpcomingRecurringDate("2026-08-15", 15, ledger.RecurringFrequencyMonthly, today)
	if err != nil {
		t.Fatalf("compute wantDefaultNext: %v", err)
	}
	resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+ruleID+"/resume", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default resume status=%d body=%s", resp.StatusCode, string(body))
	}
	var resumedWrap struct {
		Rule RecurringRuleDTO `json:"rule"`
	}
	if err := json.Unmarshal(body, &resumedWrap); err != nil {
		t.Fatalf("decode resumedWrap: %v", err)
	}
	if !resumedWrap.Rule.Active {
		t.Fatal("expected resumed rule to be active")
	}
	if resumedWrap.Rule.NextRunDate != wantDefaultNext {
		t.Fatalf("resumed next_run_date=%q want %q", resumedWrap.Rule.NextRunDate, wantDefaultNext)
	}
	if resumedWrap.Rule.InstanceCount != 2 {
		t.Fatalf("resumed instance_count=%d want 2", resumedWrap.Rule.InstanceCount)
	}
	if resumedWrap.Rule.DayOfMonth != 15 {
		t.Fatalf("resumed day_of_month=%d want 15", resumedWrap.Rule.DayOfMonth)
	}
	if resumedWrap.Rule.AmountMinor != 1699 {
		t.Fatalf("resumed amount_minor=%d want 1699", resumedWrap.Rule.AmountMinor)
	}

	// 6. Verify recurring_resumed activity log entry with before/after diff.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/activity", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list activity status=%d body=%s", resp.StatusCode, string(body))
	}
	var actResp struct {
		Activities []ActivityLogDTO `json:"activities"`
	}
	if err := json.Unmarshal(body, &actResp); err != nil {
		t.Fatalf("decode activity: %v", err)
	}
	foundResumed := false
	for _, a := range actResp.Activities {
		if a.Action == "recurring_resumed" && a.EntityID == ruleID {
			foundResumed = true
			if !strings.Contains(a.Summary, "resumed monthly repeat for Spotify") {
				t.Fatalf("unexpected resume summary: %q", a.Summary)
			}
			if a.BeforeJSON == "" || a.AfterJSON == "" {
				t.Fatalf("expected before_json and after_json on recurring_resumed, got before=%q after=%q", a.BeforeJSON, a.AfterJSON)
			}
			if !strings.Contains(a.BeforeJSON, `"active":false`) || !strings.Contains(a.AfterJSON, `"active":true`) {
				t.Fatalf("expected active false->true diff, got before=%s after=%s", a.BeforeJSON, a.AfterJSON)
			}
			break
		}
	}
	if !foundResumed {
		t.Fatalf("expected recurring_resumed activity log entry for %s", ruleID)
	}

	// 7. Post-resume confirm, skip, and edit all work seamlessly on the reactivated rule.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+ruleID+"/confirm", map[string]any{
		"expected_run_date": wantDefaultNext,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("post-resume confirm status=%d body=%s", resp.StatusCode, string(body))
	}
	var confResp struct {
		Rule RecurringRuleDTO `json:"rule"`
	}
	if err := json.Unmarshal(body, &confResp); err != nil {
		t.Fatalf("decode post-resume confirm: %v", err)
	}
	if confResp.Rule.InstanceCount != 3 {
		t.Fatalf("post-resume confirm instance_count=%d want 3", confResp.Rule.InstanceCount)
	}

	afterSkipExpected, err := ledger.AdvanceRecurringDate(confResp.Rule.NextRunDate, confResp.Rule.DayOfMonth, confResp.Rule.Frequency)
	if err != nil {
		t.Fatalf("advance after skip: %v", err)
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+ruleID+"/skip", map[string]any{
		"expected_run_date": confResp.Rule.NextRunDate,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("post-resume skip status=%d body=%s", resp.StatusCode, string(body))
	}
	var skipWrap struct {
		Rule RecurringRuleDTO `json:"rule"`
	}
	if err := json.Unmarshal(body, &skipWrap); err != nil {
		t.Fatalf("decode post-resume skip: %v", err)
	}
	if skipWrap.Rule.NextRunDate != afterSkipExpected {
		t.Fatalf("post-resume skip next_run_date=%q want %q", skipWrap.Rule.NextRunDate, afterSkipExpected)
	}

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/recurring/"+ruleID, map[string]any{
		"amount_minor": 1999,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("post-resume edit status=%d body=%s", resp.StatusCode, string(body))
	}
}

func TestRecurringResumeCustomOverridesAndExactSplitGuard(t *testing.T) {
	ts, sessions, _, alex, sam, _, gA, _ := setupRefundAPITest(t)

	// 1. Standalone monthly rule with custom next_run_date/day_of_month/amount_minor on resume.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
		"payee":           "Cloud Storage",
		"amount_minor":    999,
		"paid_by_user_id": alex.ID,
		"frequency":       "monthly",
		"day_of_month":    31,
		"next_run_date":   "2026-01-31",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create monthly rule status=%d body=%s", resp.StatusCode, string(body))
	}
	var monthlyRule RecurringRuleDTO
	if err := json.Unmarshal(body, &monthlyRule); err != nil {
		t.Fatalf("decode monthlyRule: %v", err)
	}

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+monthlyRule.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stop monthlyRule status=%d body=%s", resp.StatusCode, string(body))
	}

	// Resume with explicit next_run_date (should derive day_of_month=20) and updated amount_minor.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+monthlyRule.ID+"/resume", map[string]any{
		"next_run_date": "2027-04-20",
		"amount_minor":  1299,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("custom resume status=%d body=%s", resp.StatusCode, string(body))
	}
	var customWrap struct {
		Rule RecurringRuleDTO `json:"rule"`
	}
	if err := json.Unmarshal(body, &customWrap); err != nil {
		t.Fatalf("decode customWrap: %v", err)
	}
	if customWrap.Rule.NextRunDate != "2027-04-20" || customWrap.Rule.DayOfMonth != 20 || customWrap.Rule.AmountMinor != 1299 {
		t.Fatalf("unexpected custom resume rule: next=%q day=%d amount=%d", customWrap.Rule.NextRunDate, customWrap.Rule.DayOfMonth, customWrap.Rule.AmountMinor)
	}

	// Stop again and resume with explicit day_of_month=31 alongside clamped date 2027-02-28.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+monthlyRule.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second stop status=%d body=%s", resp.StatusCode, string(body))
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+monthlyRule.ID+"/resume", map[string]any{
		"next_run_date": "2027-02-28",
		"day_of_month":  31,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("explicit anchor resume status=%d body=%s", resp.StatusCode, string(body))
	}
	if err := json.Unmarshal(body, &customWrap); err != nil {
		t.Fatalf("decode explicit anchor wrap: %v", err)
	}
	if customWrap.Rule.NextRunDate != "2027-02-28" || customWrap.Rule.DayOfMonth != 31 {
		t.Fatalf("expected next=2027-02-28 day=31, got next=%q day=%d", customWrap.Rule.NextRunDate, customWrap.Rule.DayOfMonth)
	}

	// 2. Exact-split rule rejects amount_minor changes with 422, allows same amount or omitted amount.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
		"payee":           "Shared Fiber",
		"amount_minor":    6000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor": map[string]int64{
			alex.ID: 4000,
			sam.ID:  2000,
		},
		"frequency":     "monthly",
		"next_run_date": "2027-02-01",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create exact rule status=%d body=%s", resp.StatusCode, string(body))
	}
	var exactRule RecurringRuleDTO
	if err := json.Unmarshal(body, &exactRule); err != nil {
		t.Fatalf("decode exactRule: %v", err)
	}

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+exactRule.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stop exact rule status=%d body=%s", resp.StatusCode, string(body))
	}

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+exactRule.ID+"/resume", map[string]any{
		"amount_minor": 7500,
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("exact split amount change status=%d want 422 body=%s", resp.StatusCode, string(body))
	}
	if !strings.Contains(string(body), "Edit Rule") {
		t.Fatalf("expected helpful Edit Rule hint in 422 body, got %s", string(body))
	}

	// Same amount_minor succeeds on exact-split rule.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+exactRule.ID+"/resume", map[string]any{
		"amount_minor": 6000,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("exact split unchanged amount resume status=%d body=%s", resp.StatusCode, string(body))
	}
	if err := json.Unmarshal(body, &customWrap); err != nil {
		t.Fatalf("decode exact resume wrap: %v", err)
	}
	if !customWrap.Rule.Active || customWrap.Rule.AmountMinor != 6000 {
		t.Fatalf("expected exact rule active at 6000, got active=%v amount=%d", customWrap.Rule.Active, customWrap.Rule.AmountMinor)
	}

	// Omitted amount_minor succeeds on exact-split rule and preserves amount.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+exactRule.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second stop exact rule status=%d body=%s", resp.StatusCode, string(body))
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+exactRule.ID+"/resume", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("exact split omitted amount resume status=%d body=%s", resp.StatusCode, string(body))
	}
	if err := json.Unmarshal(body, &customWrap); err != nil {
		t.Fatalf("decode exact omitted resume wrap: %v", err)
	}
	if !customWrap.Rule.Active || customWrap.Rule.AmountMinor != 6000 {
		t.Fatalf("expected exact rule active at 6000 with omitted amount, got active=%v amount=%d", customWrap.Rule.Active, customWrap.Rule.AmountMinor)
	}
}

func TestRecurringResumeValidationAndAnchorEdgeCases(t *testing.T) {
	ts, sessions, _, alex, _, _, gA, _ := setupRefundAPITest(t)

	// Create a second group where alex IS a member so cross-group lookup hits 404 (not 403).
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":     "Alex Second Group",
		"currency": "USD",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create second group status=%d body=%s", resp.StatusCode, string(body))
	}
	var secondGroup GroupDetailDTO
	if err := json.Unmarshal(body, &secondGroup); err != nil {
		t.Fatalf("decode secondGroup: %v", err)
	}
	gOther := secondGroup.ID

	// 1. Cross-group rule ID returns 404.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
		"payee":           "Cross Group Sub",
		"amount_minor":    1500,
		"paid_by_user_id": alex.ID,
		"frequency":       "monthly",
		"day_of_month":    31,
		"next_run_date":   "2026-01-31",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create rule status=%d body=%s", resp.StatusCode, string(body))
	}
	var anchorRule RecurringRuleDTO
	if err := json.Unmarshal(body, &anchorRule); err != nil {
		t.Fatalf("decode anchorRule: %v", err)
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+anchorRule.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stop anchorRule status=%d body=%s", resp.StatusCode, string(body))
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gOther+"/recurring/"+anchorRule.ID+"/resume", map[string]any{})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-group resume status=%d want 404 body=%s", resp.StatusCode, string(body))
	}

	// 2. amount_minor <= 0, > MaxLedgerAmountMinor, and day_of_month out of range return 422.
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"amount zero", map[string]any{"amount_minor": 0}},
		{"amount negative", map[string]any{"amount_minor": -100}},
		{"amount exceeds max", map[string]any{"amount_minor": ledger.MaxLedgerAmountMinor + 1}},
		{"day_of_month negative", map[string]any{"day_of_month": -1}},
		{"day_of_month 32", map[string]any{"day_of_month": 32}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+anchorRule.ID+"/resume", tc.body)
			if r.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("%s status=%d want 422 body=%s", tc.name, r.StatusCode, string(b))
			}
		})
	}

	// 3. Default resume preserves anchor day_of_month=31 even across February clamping.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+anchorRule.ID+"/resume", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("anchor 31 default resume status=%d body=%s", resp.StatusCode, string(body))
	}
	var wrap struct {
		Rule RecurringRuleDTO `json:"rule"`
	}
	if err := json.Unmarshal(body, &wrap); err != nil {
		t.Fatalf("decode anchor 31 wrap: %v", err)
	}
	if wrap.Rule.DayOfMonth != 31 {
		t.Fatalf("expected day_of_month=31 preserved across February, got %d (next_run_date=%q)", wrap.Rule.DayOfMonth, wrap.Rule.NextRunDate)
	}

	// 4. Future-dated stopped rule keeps its stored next_run_date when resumed with {}.
	futureDate := "2099-06-15"
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
		"payee":           "Future Annual",
		"amount_minor":    5000,
		"paid_by_user_id": alex.ID,
		"frequency":       "yearly",
		"day_of_month":    15,
		"next_run_date":   futureDate,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create future rule status=%d body=%s", resp.StatusCode, string(body))
	}
	var futureRule RecurringRuleDTO
	if err := json.Unmarshal(body, &futureRule); err != nil {
		t.Fatalf("decode futureRule: %v", err)
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+futureRule.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stop future rule status=%d body=%s", resp.StatusCode, string(body))
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+futureRule.ID+"/resume", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resume future rule status=%d body=%s", resp.StatusCode, string(body))
	}
	if err := json.Unmarshal(body, &wrap); err != nil {
		t.Fatalf("decode future resume wrap: %v", err)
	}
	if wrap.Rule.NextRunDate != futureDate {
		t.Fatalf("future rule next_run_date=%q want unchanged %q", wrap.Rule.NextRunDate, futureDate)
	}

	// 5. Weekly and custom 2-week resumes with explicit next_run_date do not overwrite day_of_month.
	for _, tc := range []struct {
		name  string
		freq  string
		count int
		unit  string
	}{
		{name: "weekly", freq: ledger.RecurringFrequencyWeekly, count: 1, unit: ledger.RecurringIntervalUnitWeeks},
		{name: "custom_2_weeks", freq: ledger.RecurringFrequencyCustom, count: 2, unit: ledger.RecurringIntervalUnitWeeks},
	} {
		t.Run(tc.name+" preserves day_of_month", func(t *testing.T) {
			r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
				"payee":           "Cadence " + tc.name,
				"amount_minor":    2000,
				"paid_by_user_id": alex.ID,
				"frequency":       tc.freq,
				"interval_count":  tc.count,
				"interval_unit":   tc.unit,
				"day_of_month":    12,
				"next_run_date":   "2026-03-12",
			})
			if r.StatusCode != http.StatusCreated {
				t.Fatalf("create %s rule status=%d body=%s", tc.name, r.StatusCode, string(b))
			}
			var rule RecurringRuleDTO
			if err := json.Unmarshal(b, &rule); err != nil {
				t.Fatalf("decode %s rule: %v", tc.name, err)
			}
			origDay := rule.DayOfMonth
			r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+rule.ID, nil)
			if r.StatusCode != http.StatusOK {
				t.Fatalf("stop %s rule status=%d body=%s", tc.name, r.StatusCode, string(b))
			}
			r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+rule.ID+"/resume", map[string]any{
				"next_run_date": "2027-04-25",
			})
			if r.StatusCode != http.StatusOK {
				t.Fatalf("resume %s rule status=%d body=%s", tc.name, r.StatusCode, string(b))
			}
			var resumedWrap struct {
				Rule RecurringRuleDTO `json:"rule"`
			}
			if err := json.Unmarshal(b, &resumedWrap); err != nil {
				t.Fatalf("decode resumed %s wrap: %v", tc.name, err)
			}
			if resumedWrap.Rule.NextRunDate != "2027-04-25" {
				t.Fatalf("%s next_run_date=%q want 2027-04-25", tc.name, resumedWrap.Rule.NextRunDate)
			}
			if resumedWrap.Rule.DayOfMonth != origDay {
				t.Fatalf("%s day_of_month=%d want preserved %d", tc.name, resumedWrap.Rule.DayOfMonth, origDay)
			}
		})
	}

	// 6. Custom 6-month rule advances by 6-month increments on default resume.
	t.Run("custom 6 months resume advances", func(t *testing.T) {
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
			"payee":           "Goose Insurance",
			"amount_minor":    245868,
			"paid_by_user_id": alex.ID,
			"frequency":       ledger.RecurringFrequencyCustom,
			"interval_count":  6,
			"interval_unit":   ledger.RecurringIntervalUnitMonths,
			"day_of_month":    15,
			"next_run_date":   "2025-01-15",
		})
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create 6m rule status=%d body=%s", r.StatusCode, string(b))
		}
		var rule RecurringRuleDTO
		if err := json.Unmarshal(b, &rule); err != nil {
			t.Fatalf("decode 6m rule: %v", err)
		}
		r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+rule.ID, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("stop 6m rule status=%d body=%s", r.StatusCode, string(b))
		}
		r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+rule.ID+"/resume", map[string]any{})
		if r.StatusCode != http.StatusOK {
			t.Fatalf("resume 6m rule status=%d body=%s", r.StatusCode, string(b))
		}
		var resumedWrap struct {
			Rule RecurringRuleDTO `json:"rule"`
		}
		if err := json.Unmarshal(b, &resumedWrap); err != nil {
			t.Fatalf("decode resumed 6m wrap: %v", err)
		}
		wantNext, err := ledger.NextUpcomingRecurringCadenceDate("2025-01-15", 15, ledger.RecurringCadence{
			Frequency:     ledger.RecurringFrequencyCustom,
			IntervalCount: 6,
			IntervalUnit:  ledger.RecurringIntervalUnitMonths,
		}, time.Now().UTC().Format("2006-01-02"))
		if err != nil {
			t.Fatalf("compute wantNext: %v", err)
		}
		if resumedWrap.Rule.NextRunDate != wantNext {
			t.Fatalf("6m resumed next_run_date=%q want %q", resumedWrap.Rule.NextRunDate, wantNext)
		}
	})
}
