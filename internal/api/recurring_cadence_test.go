package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestRecurringCadencesAPIAllFiveAndExport(t *testing.T) {
	ts, sessions, _, alex, sam, _, gA, _ := setupRefundAPITest(t)

	// 1. Omitted frequency defaults to "monthly" for backward compatibility.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"payee":           "Legacy Utility",
		"description":     "Monthly plan",
		"expense_date":    "2026-01-31",
		"amount_minor":    5000,
		"paid_by_user_id": alex.ID,
		"repeat_monthly":  true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create legacy monthly expense status=%d body=%s", resp.StatusCode, string(body))
	}
	var legacyExp ExpenseDetailDTO
	if err := json.Unmarshal(body, &legacyExp); err != nil {
		t.Fatalf("decode legacyExp: %v", err)
	}
	if legacyExp.RecurringRuleID == "" {
		t.Fatalf("expected recurring_rule_id on legacy expense")
	}

	// 2. Invalid/conflicting cadence specs rejected with 422 on expense create and recurring create.
	badExpenseCases := []map[string]any{
		{
			"description":         "Bad Freq",
			"expense_date":        "2026-01-15",
			"amount_minor":        1000,
			"paid_by_user_id":     alex.ID,
			"repeat_monthly":      true,
			"recurring_frequency": "daily",
		},
		{
			"description":              "Out of range months",
			"expense_date":             "2026-01-15",
			"amount_minor":             1000,
			"paid_by_user_id":          alex.ID,
			"repeat_monthly":           true,
			"recurring_frequency":      "custom",
			"recurring_interval_count": 61,
			"recurring_interval_unit":  "months",
		},
		{
			"description":              "Conflicting preset + custom interval",
			"expense_date":             "2026-01-15",
			"amount_minor":             1000,
			"paid_by_user_id":          alex.ID,
			"repeat_monthly":           true,
			"recurring_frequency":      "monthly",
			"recurring_interval_count": 6,
			"recurring_interval_unit":  "months",
		},
	}
	for _, payload := range badExpenseCases {
		resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", payload)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("invalid expense %v status=%d want 422 body=%s", payload["description"], resp.StatusCode, string(body))
		}
	}

	badRuleCases := []map[string]any{
		{
			"description":     "Missing custom interval",
			"amount_minor":    1000,
			"paid_by_user_id": alex.ID,
			"frequency":       "custom",
			"next_run_date":   "2026-02-01",
		},
		{
			"description":     "Zero count",
			"amount_minor":    1000,
			"paid_by_user_id": alex.ID,
			"frequency":       "custom",
			"interval_count":  0,
			"interval_unit":   "months",
			"next_run_date":   "2026-02-01",
		},
		{
			"description":     "Days above max",
			"amount_minor":    1000,
			"paid_by_user_id": alex.ID,
			"frequency":       "custom",
			"interval_count":  366,
			"interval_unit":   "days",
			"next_run_date":   "2026-02-01",
		},
		{
			"description":     "Invalid unit",
			"amount_minor":    1000,
			"paid_by_user_id": alex.ID,
			"frequency":       "custom",
			"interval_count":  2,
			"interval_unit":   "decades",
			"next_run_date":   "2026-02-01",
		},
	}
	for _, payload := range badRuleCases {
		resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", payload)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("invalid recurring %v status=%d want 422 body=%s", payload["description"], resp.StatusCode, string(body))
		}
	}

	// 3. Auto-canonicalization: custom 1 month -> monthly.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
		"payee":           "Canonical Monthly",
		"amount_minor":    2500,
		"paid_by_user_id": alex.ID,
		"frequency":       "custom",
		"interval_count":  1,
		"interval_unit":   "months",
		"day_of_month":    10,
		"next_run_date":   "2026-02-10",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("canonical create status=%d body=%s", resp.StatusCode, string(body))
	}
	var canonRule RecurringRuleDTO
	if err := json.Unmarshal(body, &canonRule); err != nil {
		t.Fatalf("decode canonRule: %v", err)
	}
	if canonRule.Frequency != "monthly" || canonRule.IntervalCount != 1 || canonRule.IntervalUnit != "months" {
		t.Fatalf("expected custom 1 month to canonicalize to monthly/1/months, got %+v", canonRule)
	}

	// 4. Exercise presets, custom intervals, and legacy aliases across create -> confirm -> skip -> stop.
	cases := []struct {
		name           string
		viaExpense     bool
		payee          string
		amountMinor    int64
		freq           string
		intervalCount  int
		intervalUnit   string
		wantFreq       string
		wantCount      int
		wantUnit       string
		startDate      string
		anchorDay      int
		wantFirstDue   string
		wantAfterConf  string
		wantAfterSkip  string
		wantStopPhrase string
	}{
		{
			name:           "weekly via expense",
			viaExpense:     true,
			payee:          "Cleaners",
			amountMinor:    4000,
			freq:           "weekly",
			wantFreq:       "weekly",
			wantCount:      1,
			wantUnit:       "weeks",
			startDate:      "2026-12-28",
			wantFirstDue:   "2027-01-04",
			wantAfterConf:  "2027-01-11",
			wantAfterSkip:  "2027-01-18",
			wantStopPhrase: "stopped weekly repeat",
		},
		{
			name:           "biweekly alias via expense",
			viaExpense:     true,
			payee:          "Lawn Care",
			amountMinor:    4000,
			freq:           "biweekly",
			wantFreq:       "custom",
			wantCount:      2,
			wantUnit:       "weeks",
			startDate:      "2026-12-28",
			wantFirstDue:   "2027-01-11",
			wantAfterConf:  "2027-01-25",
			wantAfterSkip:  "2027-02-08",
			wantStopPhrase: "stopped every 2 weeks repeat",
		},
		{
			name:           "monthly clamping via standalone rule",
			viaExpense:     false,
			payee:          "Fiber",
			amountMinor:    4000,
			freq:           "monthly",
			wantFreq:       "monthly",
			wantCount:      1,
			wantUnit:       "months",
			startDate:      "2026-01-31",
			anchorDay:      31,
			wantFirstDue:   "2026-01-31",
			wantAfterConf:  "2026-02-28",
			wantAfterSkip:  "2026-03-31",
			wantStopPhrase: "stopped monthly repeat",
		},
		{
			name:           "quarterly alias clamping via expense",
			viaExpense:     true,
			payee:          "Water District",
			amountMinor:    4000,
			freq:           "quarterly",
			wantFreq:       "custom",
			wantCount:      3,
			wantUnit:       "months",
			startDate:      "2026-11-30",
			wantFirstDue:   "2027-02-28",
			wantAfterConf:  "2027-05-30",
			wantAfterSkip:  "2027-08-30",
			wantStopPhrase: "stopped every 3 months repeat",
		},
		{
			name:           "semiannual alias via expense",
			viaExpense:     true,
			payee:          "Umbrella Policy",
			amountMinor:    9000,
			freq:           "semiannual",
			wantFreq:       "custom",
			wantCount:      6,
			wantUnit:       "months",
			startDate:      "2026-01-15",
			wantFirstDue:   "2026-07-15",
			wantAfterConf:  "2027-01-15",
			wantAfterSkip:  "2027-07-15",
			wantStopPhrase: "stopped every 6 months repeat",
		},
		{
			name:           "custom 6 months Goose Insurance with month-end clamping",
			viaExpense:     false,
			payee:          "Goose Insurance",
			amountMinor:    245868,
			freq:           "custom",
			intervalCount:  6,
			intervalUnit:   "months",
			wantFreq:       "custom",
			wantCount:      6,
			wantUnit:       "months",
			startDate:      "2026-08-31",
			anchorDay:      31,
			wantFirstDue:   "2026-08-31",
			wantAfterConf:  "2027-02-28",
			wantAfterSkip:  "2027-08-31",
			wantStopPhrase: "stopped every 6 months repeat",
		},
		{
			name:           "custom 10 days via expense",
			viaExpense:     true,
			payee:          "Pool Chemicals",
			amountMinor:    1800,
			freq:           "custom",
			intervalCount:  10,
			intervalUnit:   "days",
			wantFreq:       "custom",
			wantCount:      10,
			wantUnit:       "days",
			startDate:      "2027-01-01",
			wantFirstDue:   "2027-01-11",
			wantAfterConf:  "2027-01-21",
			wantAfterSkip:  "2027-01-31",
			wantStopPhrase: "stopped every 10 days repeat",
		},
		{
			name:           "custom 2 years leap day via standalone rule",
			viaExpense:     false,
			payee:          "SSL Cert",
			amountMinor:    5500,
			freq:           "custom",
			intervalCount:  2,
			intervalUnit:   "years",
			wantFreq:       "custom",
			wantCount:      2,
			wantUnit:       "years",
			startDate:      "2024-02-29",
			anchorDay:      29,
			wantFirstDue:   "2024-02-29",
			wantAfterConf:  "2026-02-28",
			wantAfterSkip:  "2028-02-29",
			wantStopPhrase: "stopped every 2 years repeat",
		},
		{
			name:           "yearly leap day via standalone rule",
			viaExpense:     false,
			payee:          "Domain Renewal",
			amountMinor:    4000,
			freq:           "yearly",
			wantFreq:       "yearly",
			wantCount:      1,
			wantUnit:       "years",
			startDate:      "2024-02-29",
			anchorDay:      29,
			wantFirstDue:   "2024-02-29",
			wantAfterConf:  "2025-02-28",
			wantAfterSkip:  "2026-02-28",
			wantStopPhrase: "stopped yearly repeat",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var ruleID string
			if tc.viaExpense {
				payload := map[string]any{
					"payee":               tc.payee,
					"expense_date":        tc.startDate,
					"amount_minor":        tc.amountMinor,
					"paid_by_user_id":     alex.ID,
					"repeat_monthly":      true,
					"recurring_frequency": tc.freq,
				}
				if tc.intervalCount > 0 {
					payload["recurring_interval_count"] = tc.intervalCount
					payload["recurring_interval_unit"] = tc.intervalUnit
				}
				resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", payload)
				if resp.StatusCode != http.StatusCreated {
					t.Fatalf("create expense status=%d body=%s", resp.StatusCode, string(body))
				}
				var exp ExpenseDetailDTO
				if err := json.Unmarshal(body, &exp); err != nil {
					t.Fatalf("decode exp: %v", err)
				}
				ruleID = exp.RecurringRuleID
			} else {
				payload := map[string]any{
					"payee":           tc.payee,
					"amount_minor":    tc.amountMinor,
					"paid_by_user_id": alex.ID,
					"frequency":       tc.freq,
					"day_of_month":    tc.anchorDay,
					"next_run_date":   tc.startDate,
				}
				if tc.intervalCount > 0 {
					payload["interval_count"] = tc.intervalCount
					payload["interval_unit"] = tc.intervalUnit
				}
				resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", payload)
				if resp.StatusCode != http.StatusCreated {
					t.Fatalf("create rule status=%d body=%s", resp.StatusCode, string(body))
				}
				var rule RecurringRuleDTO
				if err := json.Unmarshal(body, &rule); err != nil {
					t.Fatalf("decode rule: %v", err)
				}
				ruleID = rule.ID
				if rule.Frequency != tc.wantFreq || rule.IntervalCount != tc.wantCount || rule.IntervalUnit != tc.wantUnit {
					t.Fatalf("created rule cadence=%s/%d/%s want %s/%d/%s", rule.Frequency, rule.IntervalCount, rule.IntervalUnit, tc.wantFreq, tc.wantCount, tc.wantUnit)
				}
			}

			// Verify list returns expected cadence and first due date.
			resp, body := doRefundReq(t, ts, sessions, sam.ID, http.MethodGet, "/api/groups/"+gA+"/recurring?as_of="+tc.wantFirstDue, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("list recurring status=%d body=%s", resp.StatusCode, string(body))
			}
			var listed struct {
				Rules []RecurringRuleDTO `json:"rules"`
			}
			if err := json.Unmarshal(body, &listed); err != nil {
				t.Fatalf("decode list: %v", err)
			}
			var found *RecurringRuleDTO
			for i := range listed.Rules {
				if listed.Rules[i].ID == ruleID {
					found = &listed.Rules[i]
					break
				}
			}
			if found == nil {
				t.Fatalf("rule %s not found in list", ruleID)
			}
			if found.Frequency != tc.wantFreq || found.IntervalCount != tc.wantCount || found.IntervalUnit != tc.wantUnit {
				t.Fatalf("listed cadence=%s/%d/%s want %s/%d/%s", found.Frequency, found.IntervalCount, found.IntervalUnit, tc.wantFreq, tc.wantCount, tc.wantUnit)
			}
			if found.NextRunDate != tc.wantFirstDue {
				t.Fatalf("listed next_run_date=%q want %q", found.NextRunDate, tc.wantFirstDue)
			}

			// Confirm advances by one cadence period.
			resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+ruleID+"/confirm", map[string]any{
				"expected_run_date": tc.wantFirstDue,
			})
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("confirm status=%d body=%s", resp.StatusCode, string(body))
			}
			var confirmed struct {
				Rule RecurringRuleDTO `json:"rule"`
			}
			if err := json.Unmarshal(body, &confirmed); err != nil {
				t.Fatalf("decode confirm: %v", err)
			}
			if confirmed.Rule.NextRunDate != tc.wantAfterConf {
				t.Fatalf("after confirm next_run_date=%q want %q", confirmed.Rule.NextRunDate, tc.wantAfterConf)
			}

			// Skip advances by another cadence period.
			resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+ruleID+"/skip", map[string]any{
				"expected_run_date": tc.wantAfterConf,
			})
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("skip status=%d body=%s", resp.StatusCode, string(body))
			}
			var skipped struct {
				Rule RecurringRuleDTO `json:"rule"`
			}
			if err := json.Unmarshal(body, &skipped); err != nil {
				t.Fatalf("decode skip: %v", err)
			}
			if skipped.Rule.NextRunDate != tc.wantAfterSkip {
				t.Fatalf("after skip next_run_date=%q want %q", skipped.Rule.NextRunDate, tc.wantAfterSkip)
			}

			// Stop rule and check activity summary names the cadence.
			resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/recurring/"+ruleID, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("stop status=%d body=%s", resp.StatusCode, string(body))
			}
			resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/activity?limit=10", nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("activity status=%d body=%s", resp.StatusCode, string(body))
			}
			if !strings.Contains(string(body), tc.wantStopPhrase) {
				t.Fatalf("expected activity log to contain %q, got %s", tc.wantStopPhrase, string(body))
			}
		})
	}

	// 5. Verify JSON backup export includes frequency, interval_count, and interval_unit with schema_version=2.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/export?format=json", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export json status=%d body=%s", resp.StatusCode, string(body))
	}
	var backup GroupBackupExport
	if err := json.Unmarshal(body, &backup); err != nil {
		t.Fatalf("decode backup: %v", err)
	}
	if backup.SchemaVersion != 2 {
		t.Fatalf("schema_version=%d want 2", backup.SchemaVersion)
	}
	seenFreq := map[string]bool{}
	seenGoose := false
	for _, rr := range backup.RecurringRules {
		seenFreq[rr.Frequency] = true
		if rr.ID == legacyExp.RecurringRuleID && (rr.Frequency != "monthly" || rr.IntervalCount != 1 || rr.IntervalUnit != "months") {
			t.Fatalf("legacy rule exported cadence=%s/%d/%s want monthly/1/months", rr.Frequency, rr.IntervalCount, rr.IntervalUnit)
		}
		if rr.Payee == "Goose Insurance" {
			seenGoose = true
			if rr.Frequency != "custom" || rr.IntervalCount != 6 || rr.IntervalUnit != "months" {
				t.Fatalf("Goose Insurance exported cadence=%s/%d/%s want custom/6/months", rr.Frequency, rr.IntervalCount, rr.IntervalUnit)
			}
		}
	}
	if !seenGoose {
		t.Fatalf("expected Goose Insurance in JSON backup recurring_rules")
	}
	for _, f := range []string{"weekly", "monthly", "yearly", "custom"} {
		if !seenFreq[f] {
			t.Fatalf("expected JSON backup recurring_rules to include frequency %q, seen=%v", f, seenFreq)
		}
	}
}

func TestRecurringCustomCadencePatch(t *testing.T) {
	ts, sessions, _, alex, _, _, gA, _ := setupRefundAPITest(t)

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
		"payee":           "Goose Insurance",
		"amount_minor":    245868,
		"paid_by_user_id": alex.ID,
		"frequency":       "custom",
		"interval_count":  3,
		"interval_unit":   "months",
		"day_of_month":    15,
		"next_run_date":   "2027-07-15",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create rule: %d %s", resp.StatusCode, string(body))
	}
	var created RecurringRuleDTO
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatalf("decode created: %v", err)
	}
	ruleID := created.ID

	var patchRes struct {
		Rule RecurringRuleDTO `json:"rule"`
	}
	// Update interval_count alone (3 -> 6 months).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/recurring/"+ruleID, map[string]any{"interval_count": 6})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH interval_count 3->6: %d %s", resp.StatusCode, string(body))
	}
	if err := json.Unmarshal(body, &patchRes); err != nil {
		t.Fatalf("decode patchRes 1: %v", err)
	}
	if patchRes.Rule.Frequency != "custom" || patchRes.Rule.IntervalCount != 6 || patchRes.Rule.IntervalUnit != "months" {
		t.Fatalf("expected custom/6/months after count-only patch, got %+v", patchRes.Rule)
	}

	// Canonicalize custom 1 month -> monthly via PATCH.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/recurring/"+ruleID, map[string]any{
		"frequency":      "custom",
		"interval_count": 1,
		"interval_unit":  "months",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH custom 1m->monthly: %d %s", resp.StatusCode, string(body))
	}
	if err := json.Unmarshal(body, &patchRes); err != nil {
		t.Fatalf("decode patchRes 2: %v", err)
	}
	if patchRes.Rule.Frequency != "monthly" || patchRes.Rule.IntervalCount != 1 || patchRes.Rule.IntervalUnit != "months" {
		t.Fatalf("expected canonical monthly/1/months, got %+v", patchRes.Rule)
	}

	// Switching preset -> custom without specifying interval must fail with 422.
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/recurring/"+ruleID, map[string]any{"frequency": "custom"}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("PATCH monthly->custom without interval = %d (%s), want 422", r.StatusCode, string(b))
	}

	// Switching monthly -> custom (6 months) explicitly succeeds.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/recurring/"+ruleID, map[string]any{
		"frequency":      "custom",
		"interval_count": 6,
		"interval_unit":  "months",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH monthly->custom 6m: %d %s", resp.StatusCode, string(body))
	}
	if err := json.Unmarshal(body, &patchRes); err != nil {
		t.Fatalf("decode patchRes 3: %v", err)
	}
	if patchRes.Rule.Frequency != "custom" || patchRes.Rule.IntervalCount != 6 || patchRes.Rule.IntervalUnit != "months" {
		t.Fatalf("expected custom/6/months, got %+v", patchRes.Rule)
	}
}

func TestMCPCreateRecurringBillsCustomCadence(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	futureDue := "2099-07-15"

	customRes, customBody := h.callTool(t, h.alexToken, "create_recurring_bills", map[string]any{
		"group_id": groupID,
		"bills": []map[string]any{
			{"payee": "Goose Insurance", "amount": "2458.68", "paid_by": "Alex", "frequency": "custom", "interval_count": 6, "interval_unit": "months", "day_of_month": 15, "next_run_date": futureDue},
			{"payee": "Canon Monthly", "amount": "12.00", "paid_by": "Alex", "frequency": "custom", "interval_count": 1, "interval_unit": "months", "day_of_month": 15, "next_run_date": futureDue},
			{"payee": "Too Many Months", "amount": "12.00", "paid_by": "Alex", "frequency": "custom", "interval_count": 61, "interval_unit": "months", "day_of_month": 15, "next_run_date": futureDue},
		},
	})
	if customRes.IsError {
		t.Fatalf("create_recurring_bills custom batch unexpectedly errored at top level: %+v", customBody)
	}
	customResults := customBody["results"].([]any)
	gooseItem, canonItem, badItem := customResults[0].(map[string]any), customResults[1].(map[string]any), customResults[2].(map[string]any)
	gooseRule, canonRule := gooseItem["rule"].(map[string]any), canonItem["rule"].(map[string]any)
	if gooseItem["status"] != "created" || gooseRule["frequency"] != "custom" || gooseRule["interval_count"] != float64(6) || gooseRule["interval_unit"] != "months" {
		t.Fatalf("expected Goose Insurance created custom/6/months, got %+v", gooseItem)
	}
	if canonItem["status"] != "created" || canonRule["frequency"] != "monthly" || canonRule["interval_count"] != float64(1) || canonRule["interval_unit"] != "months" {
		t.Fatalf("expected Canon Monthly canonicalized monthly/1/months, got %+v", canonItem)
	}
	if badItem["status"] != "failed" || badItem["error"] != "validation_error" {
		t.Fatalf("expected 61 months rejected with validation_error, got %+v", badItem)
	}

	// Verify skip_recurring_bill returns interval_count and interval_unit for custom rules.
	skipRes, skipBody := h.callTool(t, h.alexToken, "skip_recurring_bill", map[string]any{
		"group_id": groupID,
		"rule_id":  gooseRule["id"].(string),
	})
	if skipRes.IsError {
		t.Fatalf("skip_recurring_bill failed: %+v", skipBody)
	}
	skippedRule := skipBody["rule"].(map[string]any)
	if skippedRule["frequency"] != "custom" || skippedRule["interval_count"] != float64(6) || skippedRule["interval_unit"] != "months" {
		t.Fatalf("skip_recurring_bill missing custom cadence fields: %+v", skippedRule)
	}
}
