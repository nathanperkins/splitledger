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
		"amount_cents":    5000,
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

	// 2. Invalid frequency rejected with 422 on both expense create and recurring create.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":         "Bad Freq",
		"expense_date":        "2026-01-15",
		"amount_cents":        1000,
		"paid_by_user_id":     alex.ID,
		"repeat_monthly":      true,
		"recurring_frequency": "daily",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid expense recurring_frequency status=%d want 422 body=%s", resp.StatusCode, string(body))
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
		"description":     "Bad Rule",
		"amount_cents":    1000,
		"paid_by_user_id": alex.ID,
		"frequency":       "custom",
		"next_run_date":   "2026-02-01",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid recurring frequency status=%d want 422 body=%s", resp.StatusCode, string(body))
	}

	// 3. Exercise all 5 cadences across create -> confirm -> skip (with leap year & month-end clamping).
	cases := []struct {
		name           string
		viaExpense     bool
		payee          string
		freq           string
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
			freq:           "weekly",
			startDate:      "2026-12-28",
			wantFirstDue:   "2027-01-04",
			wantAfterConf:  "2027-01-11",
			wantAfterSkip:  "2027-01-18",
			wantStopPhrase: "stopped weekly repeat",
		},
		{
			name:           "biweekly via expense",
			viaExpense:     true,
			payee:          "Lawn Care",
			freq:           "biweekly",
			startDate:      "2026-12-28",
			wantFirstDue:   "2027-01-11",
			wantAfterConf:  "2027-01-25",
			wantAfterSkip:  "2027-02-08",
			wantStopPhrase: "stopped biweekly repeat",
		},
		{
			name:           "monthly clamping via standalone rule",
			viaExpense:     false,
			payee:          "Fiber",
			freq:           "monthly",
			startDate:      "2026-01-31",
			anchorDay:      31,
			wantFirstDue:   "2026-01-31",
			wantAfterConf:  "2026-02-28",
			wantAfterSkip:  "2026-03-31",
			wantStopPhrase: "stopped monthly repeat",
		},
		{
			name:           "quarterly clamping via expense",
			viaExpense:     true,
			payee:          "Water District",
			freq:           "quarterly",
			startDate:      "2026-11-30",
			wantFirstDue:   "2027-02-28",
			wantAfterConf:  "2027-05-30",
			wantAfterSkip:  "2027-08-30",
			wantStopPhrase: "stopped quarterly repeat",
		},
		{
			name:           "yearly leap day via standalone rule",
			viaExpense:     false,
			payee:          "Domain Renewal",
			freq:           "yearly",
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
				resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
					"payee":               tc.payee,
					"expense_date":        tc.startDate,
					"amount_cents":        4000,
					"paid_by_user_id":     alex.ID,
					"repeat_monthly":      true,
					"recurring_frequency": tc.freq,
				})
				if resp.StatusCode != http.StatusCreated {
					t.Fatalf("create expense status=%d body=%s", resp.StatusCode, string(body))
				}
				var exp ExpenseDetailDTO
				if err := json.Unmarshal(body, &exp); err != nil {
					t.Fatalf("decode exp: %v", err)
				}
				ruleID = exp.RecurringRuleID
			} else {
				resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
					"payee":           tc.payee,
					"amount_cents":    4000,
					"paid_by_user_id": alex.ID,
					"frequency":       tc.freq,
					"day_of_month":    tc.anchorDay,
					"next_run_date":   tc.startDate,
				})
				if resp.StatusCode != http.StatusCreated {
					t.Fatalf("create rule status=%d body=%s", resp.StatusCode, string(body))
				}
				var rule RecurringRuleDTO
				if err := json.Unmarshal(body, &rule); err != nil {
					t.Fatalf("decode rule: %v", err)
				}
				ruleID = rule.ID
				if rule.Frequency != tc.freq {
					t.Fatalf("created rule frequency=%q want %q", rule.Frequency, tc.freq)
				}
			}

			// Verify list returns expected frequency and first due date.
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
			if found.Frequency != tc.freq {
				t.Fatalf("listed frequency=%q want %q", found.Frequency, tc.freq)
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

	// 4. Verify JSON backup export includes frequency on recurring_rules with schema_version=1.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/export?format=json", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export json status=%d body=%s", resp.StatusCode, string(body))
	}
	var backup GroupBackupExport
	if err := json.Unmarshal(body, &backup); err != nil {
		t.Fatalf("decode backup: %v", err)
	}
	if backup.SchemaVersion != 1 {
		t.Fatalf("schema_version=%d want 1", backup.SchemaVersion)
	}
	seenFreq := map[string]bool{}
	for _, rr := range backup.RecurringRules {
		seenFreq[rr.Frequency] = true
		if rr.ID == legacyExp.RecurringRuleID && rr.Frequency != "monthly" {
			t.Fatalf("legacy rule exported frequency=%q want monthly", rr.Frequency)
		}
	}
	for _, f := range []string{"weekly", "biweekly", "monthly", "quarterly", "yearly"} {
		if !seenFreq[f] {
			t.Fatalf("expected JSON backup recurring_rules to include frequency %q, seen=%v", f, seenFreq)
		}
	}
}
