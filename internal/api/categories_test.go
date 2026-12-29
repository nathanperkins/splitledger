package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

func TestGroupCategoriesCRUDAndActivityLog(t *testing.T) {
	ts, sessions, _, alex, _, eve, gA, _ := setupRefundAPITest(t)

	// New group starts with the 11 starter categories.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET group status=%d body=%s", resp.StatusCode, string(body))
	}
	var detail GroupDetailDTO
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatalf("decode group detail: %v", err)
	}
	if !slices.Equal(detail.Categories, ledger.DefaultCategories()) {
		t.Fatalf("initial categories = %v, want %v", detail.Categories, ledger.DefaultCategories())
	}

	// Non-member cannot update categories.
	resp, _ = doRefundReq(t, ts, sessions, eve.ID, http.MethodPatch, "/api/groups/"+gA, map[string]any{
		"categories": []string{"Pets"},
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member PATCH categories = %d, want 403", resp.StatusCode)
	}

	// Invalid category payloads rejected with 422.
	tooMany := make([]string, 0, 51)
	for i := 0; i < 50; i++ {
		tooMany = append(tooMany, fmt.Sprintf("Cat %d", i+1))
	}
	for _, tc := range []struct {
		name string
		cats []string
	}{
		{"blank item", []string{"Groceries", "   "}},
		{"control char", []string{"Pets\nBad"}},
		{"over 40 runes", []string{strings.Repeat("x", 41)}},
		{"over 50 total with Other", tooMany},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA, map[string]any{
				"categories": tc.cats,
			})
			if r.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("PATCH invalid categories (%s) = %d, want 422 body=%s", tc.name, r.StatusCode, string(b))
			}
		})
	}

	// Adding custom categories normalizes whitespace, dedupes case-insensitively, and ensures "Other".
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA, map[string]any{
		"categories": []string{"  Groceries ", "Pets", "pets", "Date   Night"},
		"category_icons": map[string]string{
			"Groceries":  "🛒",
			"Pets":       "🐾",
			"Date Night": "🍷",
			"Other":      "📝",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH valid categories = %d body=%s", resp.StatusCode, string(body))
	}
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatalf("decode updated group: %v", err)
	}
	wantCats := []string{"Groceries", "Pets", "Date Night", "Other"}
	if !slices.Equal(detail.Categories, wantCats) {
		t.Fatalf("updated categories = %v, want %v", detail.Categories, wantCats)
	}

	// Submitting an equivalent list suppresses no-op group_updated log entries.
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA, map[string]any{
		"categories": []string{"Groceries", "Pets", "Date Night", "Other"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("no-op PATCH categories = %d", resp.StatusCode)
	}

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/activity", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET activity = %d body=%s", resp.StatusCode, string(body))
	}
	var actResp struct {
		Activities []ActivityLogDTO `json:"activities"`
	}
	if err := json.Unmarshal(body, &actResp); err != nil {
		t.Fatalf("decode activity: %v", err)
	}
	groupUpdatedCount := 0
	for _, a := range actResp.Activities {
		if a.Action == "group_updated" {
			groupUpdatedCount++
			if !strings.Contains(a.Summary, "categories") {
				t.Errorf("group_updated summary missing categories: %q", a.Summary)
			}
			if !strings.Contains(a.AfterJSON, `"Pets"`) {
				t.Errorf("group_updated after_json missing Pets: %s", a.AfterJSON)
			}
		}
	}
	if groupUpdatedCount != 1 {
		t.Fatalf("group_updated log count = %d, want 1 (no-op suppressed)", groupUpdatedCount)
	}
}

func TestExpenseCategoriesAutoSuggestPatchInvariantAndLedgerFilter(t *testing.T) {
	ts, sessions, _, alex, sam, _, gA, _ := setupRefundAPITest(t)

	// Add custom category "Pets" to Group A.
	withPets := append(ledger.DefaultCategories(), "Pets")
	withPetsIcons := ledger.DefaultCategoryIcons(withPets)
	withPetsIcons["Pets"] = "🐾"
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA, map[string]any{
		"categories":     withPets,
		"category_icons": withPetsIcons,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add Pets category status=%d body=%s", resp.StatusCode, string(body))
	}

	// 1. Unknown category rejected with 422.
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "Mystery",
		"category":        "Nonexistent",
		"expense_date":    "2026-12-01",
		"amount_minor":    1000,
		"paid_by_user_id": alex.ID,
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("unknown category create = %d, want 422", resp.StatusCode)
	}

	// 2. Omitted category auto-suggests from description ("Trader Joe's" -> Groceries).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "Trader Joe's Weekly Run",
		"expense_date":    "2026-12-02",
		"amount_minor":    5000,
		"paid_by_user_id": alex.ID,
		"tags":            []string{"weekly"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("auto-suggest create = %d body=%s", resp.StatusCode, string(body))
	}
	var tjExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &tjExp)
	if tjExp.Category != "Groceries" {
		t.Fatalf("auto-suggested category = %q, want Groceries", tjExp.Category)
	}

	// 3. Explicit custom category canonicalized case-insensitively ("pets" -> "Pets").
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "Chewy AutoShip",
		"category":        "  pets ",
		"expense_date":    "2026-12-03",
		"amount_minor":    4000,
		"paid_by_user_id": alex.ID,
		"tags":            []string{"vet"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("custom category create = %d body=%s", resp.StatusCode, string(body))
	}
	var petExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &petExp)
	if petExp.Category != "Pets" {
		t.Fatalf("canonicalized category = %q, want Pets", petExp.Category)
	}

	// 4. GET /tags/suggest learns merchant history ("Chewy AutoShip #99" -> "Pets").
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/tags/suggest?description=Chewy+AutoShip+%2399", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET tags/suggest = %d body=%s", resp.StatusCode, string(body))
	}
	var sug struct {
		Category string   `json:"category"`
		Tags     []string `json:"tags"`
		Icon     string   `json:"icon"`
	}
	_ = json.Unmarshal(body, &sug)
	if sug.Category != "Pets" {
		t.Fatalf("tags/suggest category = %q, want Pets", sug.Category)
	}
	if !slices.Equal(sug.Tags, []string{"vet"}) {
		t.Fatalf("tags/suggest tags = %v, want [vet]", sug.Tags)
	}

	// Verify auto-suggestion omits a tag matching the suggested category while keeping non-matching tags,
	// and creating an expense with an explicit tag still preserves the user's explicit tag.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "Blue Bottle Coffee",
		"expense_date":    "2026-12-21",
		"amount_minor":    750,
		"paid_by_user_id": alex.ID,
		"tags":            []string{"dining", "coffee"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("coffee create = %d body=%s", resp.StatusCode, string(body))
	}
	var coffeeExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &coffeeExp)
	if !slices.Equal(coffeeExp.Tags, []string{"dining", "coffee"}) {
		t.Fatalf("explicitly submitted tags should be preserved, got %v", coffeeExp.Tags)
	}

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/tags/suggest?description=Blue+Bottle+Coffee", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET coffee tags/suggest = %d body=%s", resp.StatusCode, string(body))
	}
	_ = json.Unmarshal(body, &sug)
	if sug.Category != "Dining" {
		t.Fatalf("coffee suggest category = %q, want Dining", sug.Category)
	}
	if !slices.Equal(sug.Tags, []string{"coffee"}) {
		t.Fatalf("coffee suggest tags = %v, want [coffee] (omitting duplicate dining)", sug.Tags)
	}

	// 5. Ledger ?category= filter (case-insensitive exact match) and combined with ?tag=.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/ledger?category=pets", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET ledger?category=pets = %d body=%s", resp.StatusCode, string(body))
	}
	var led LedgerResponse
	_ = json.Unmarshal(body, &led)
	if len(led.OpenExpenses) != 1 || led.OpenExpenses[0].ID != petExp.ID || led.OpenExpenses[0].Category != "Pets" {
		t.Fatalf("ledger?category=pets open expenses = %+v, want only Chewy AutoShip", led.OpenExpenses)
	}

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/ledger?category=pets&tag=weekly", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET ledger?category=pets&tag=weekly = %d", resp.StatusCode)
	}
	_ = json.Unmarshal(body, &led)
	if len(led.OpenExpenses) != 0 {
		t.Fatalf("ledger?category=pets&tag=weekly should be empty, got %d", len(led.OpenExpenses))
	}

	// 6. Remove "Pets" from group categories and verify PATCH preservation invariant!
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA, map[string]any{
		"categories": ledger.DefaultCategories(),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remove Pets category = %d body=%s", resp.StatusCode, string(body))
	}

	// 6a. Unrelated PATCH (omitting category) preserves removed "Pets".
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/expenses/"+petExp.ID, map[string]any{
		"amount_minor": 4200,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unrelated PATCH on archived category = %d body=%s", resp.StatusCode, string(body))
	}
	_ = json.Unmarshal(body, &petExp)
	if petExp.Category != "Pets" {
		t.Fatalf("unrelated PATCH altered archived category to %q, want Pets", petExp.Category)
	}

	// 6b. Re-submitting same removed category (case-insensitive) preserves "Pets".
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/expenses/"+petExp.ID, map[string]any{
		"category":    "pets",
		"description": "Chewy AutoShip Updated",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("same-category PATCH on archived category = %d body=%s", resp.StatusCode, string(body))
	}
	_ = json.Unmarshal(body, &petExp)
	if petExp.Category != "Pets" {
		t.Fatalf("same-category PATCH altered archived category to %q, want Pets", petExp.Category)
	}

	// 6c. Explicit blank category or another unknown category rejected with 422.
	for _, badCat := range []string{"", "   ", "AnotherUnknown"} {
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/expenses/"+petExp.ID, map[string]any{
			"category": badCat,
		})
		if r.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("PATCH category=%q status=%d want 422 body=%s", badCat, r.StatusCode, string(b))
		}
		pr, pb := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+petExp.ID+"/preview-edit", map[string]any{
			"category": badCat,
		})
		if pr.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("preview-edit category=%q status=%d want 422 body=%s", badCat, pr.StatusCode, string(pb))
		}
	}

	// 6d. Reassigning to a valid group category succeeds and records before/after in activity log.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/expenses/"+petExp.ID, map[string]any{
		"category": "shopping",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH category to Shopping = %d body=%s", resp.StatusCode, string(body))
	}
	_ = json.Unmarshal(body, &petExp)
	if petExp.Category != "Shopping" {
		t.Fatalf("updated category = %q, want Shopping", petExp.Category)
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/activity", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET activity = %d body=%s", resp.StatusCode, string(body))
	}
	var actList struct {
		Activities []ActivityLogDTO `json:"activities"`
	}
	_ = json.Unmarshal(body, &actList)
	var sawCatDiff bool
	for _, act := range actList.Activities {
		if act.EntityID == petExp.ID && act.Action == "edited" && strings.Contains(act.BeforeJSON, `"Pets"`) && strings.Contains(act.AfterJSON, `"Shopping"`) {
			sawCatDiff = true
		}
	}
	if !sawCatDiff {
		t.Fatalf("expected edited activity log with before Pets and after Shopping, got %+v", actList.Activities)
	}

	// 7. Settle and verify settled snapshot carries category and ledger?include_settled=true&category= filters it.
	resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodPost, "/api/groups/"+gA+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 4975, // 4600 + 375 (half of Blue Bottle Coffee 750)
		"method":       "venmo",
		"settled_date": "2026-12-05",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("settle status=%d body=%s", resp.StatusCode, string(body))
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/ledger?include_settled=true&category=Shopping", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET settled ledger?category=Shopping = %d body=%s", resp.StatusCode, string(body))
	}
	_ = json.Unmarshal(body, &led)
	if len(led.SettledItems) != 1 || led.SettledItems[0].Category != "Shopping" {
		t.Fatalf("settled items filtered by Shopping = %+v, want 1 Shopping item", led.SettledItems)
	}
}

func TestSettledExpenseCategoryEditDisplayAndRollups(t *testing.T) {
	ts, sessions, _, alex, sam, eve, _, _ := setupRefundAPITest(t)

	// Create a 3-member group (Alex, Sam, Eve) so we can test both caller-involved and non-caller settled views.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Track Crew",
		"member_ids":     []string{sam.ID, eve.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create 3-member group = %d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}

	// Add custom category "Racing".
	withRacing := append(ledger.DefaultCategories(), "Racing")
	withRacingIcons := ledger.DefaultCategoryIcons(withRacing)
	withRacingIcons["Racing"] = "🏎️"
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+grp.ID, map[string]any{
		"categories":     withRacing,
		"category_icons": withRacingIcons,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add Racing category = %d body=%s", resp.StatusCode, string(body))
	}

	// Create an expense between Alex and Sam only (Eve is not involved) with initial category "Other".
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+grp.ID+"/expenses", map[string]any{
		"description":     "Track Day Registration",
		"category":        "Other",
		"expense_date":    "2026-12-01",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create expense = %d body=%s", resp.StatusCode, string(body))
	}
	var exp ExpenseDetailDTO
	if err := json.Unmarshal(body, &exp); err != nil {
		t.Fatalf("decode expense: %v", err)
	}

	// Settle up between Sam and Alex so Alex gets a checkpoint snapshot with Category "Other".
	resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodPost, "/api/groups/"+grp.ID+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 5000,
		"method":       "venmo",
		"settled_date": "2026-12-05",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("settle status=%d body=%s", resp.StatusCode, string(body))
	}
	var settleResp struct {
		NewCheckpoints []UserCheckpointDTO `json:"new_checkpoints"`
	}
	if err := json.Unmarshal(body, &settleResp); err != nil {
		t.Fatalf("decode settlement response: %v", err)
	}
	var alexCPID string
	for _, cp := range settleResp.NewCheckpoints {
		if cp.UserID == alex.ID {
			alexCPID = cp.ID
		}
	}
	if alexCPID == "" {
		t.Fatalf("expected Alex checkpoint in %+v", settleResp.NewCheckpoints)
	}

	// Edit the settled expense's category from "Other" to "Racing" via single-item PATCH.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+grp.ID+"/expenses/"+exp.ID, map[string]any{
		"category": "Racing",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH settled expense category = %d body=%s", resp.StatusCode, string(body))
	}

	// 1. ItemDetailView reflects live Category="Racing" while preserving immutable LatestSnapshot.Category="Other".
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+grp.ID+"/expenses/"+exp.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET expense detail = %d body=%s", resp.StatusCode, string(body))
	}
	var detail ExpenseDetailDTO
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatalf("decode expense detail: %v", err)
	}
	if detail.Category != "Racing" {
		t.Fatalf("expense detail Category = %q, want Racing", detail.Category)
	}
	if detail.LatestSnapshot == nil || detail.LatestSnapshot.Category != "Other" {
		t.Fatalf("LatestSnapshot.Category = %+v, want immutable snapshot category Other", detail.LatestSnapshot)
	}

	// 2. LedgerFeed for involved caller (Alex) and non-participant (Eve) both show "Racing" and filter/search cleanly.
	for _, tc := range []struct {
		name           string
		userID         string
		callerInvolved bool
	}{
		{name: "caller_involved", userID: alex.ID, callerInvolved: true},
		{name: "non_participant", userID: eve.ID, callerInvolved: false},
	} {
		t.Run("ledger_"+tc.name, func(t *testing.T) {
			r, b := doRefundReq(t, ts, sessions, tc.userID, http.MethodGet, "/api/groups/"+grp.ID+"/ledger?include_settled=true", nil)
			if r.StatusCode != http.StatusOK {
				t.Fatalf("GET ledger = %d body=%s", r.StatusCode, string(b))
			}
			var led LedgerResponse
			if err := json.Unmarshal(b, &led); err != nil {
				t.Fatalf("decode ledger: %v", err)
			}
			if len(led.SettledItems) != 1 {
				t.Fatalf("settled items len = %d, want 1 (%+v)", len(led.SettledItems), led.SettledItems)
			}
			item := led.SettledItems[0]
			if item.ExpenseID != exp.ID || item.Category != "Racing" || item.CallerInvolved != tc.callerInvolved {
				t.Fatalf("unexpected settled item: %+v (want expense=%s category=Racing callerInvolved=%v)", item, exp.ID, tc.callerInvolved)
			}

			// ?category=Racing matches
			r, b = doRefundReq(t, ts, sessions, tc.userID, http.MethodGet, "/api/groups/"+grp.ID+"/ledger?include_settled=true&category=Racing", nil)
			if r.StatusCode != http.StatusOK {
				t.Fatalf("GET ledger?category=Racing = %d body=%s", r.StatusCode, string(b))
			}
			var ledCatRacing LedgerResponse
			if err := json.Unmarshal(b, &ledCatRacing); err != nil {
				t.Fatalf("decode ledger?category=Racing: %v", err)
			}
			if len(ledCatRacing.SettledItems) != 1 || ledCatRacing.SettledItems[0].ExpenseID != exp.ID {
				t.Fatalf("ledger?category=Racing settled items = %+v, want [%s]", ledCatRacing.SettledItems, exp.ID)
			}

			// ?category=Other does not match
			r, b = doRefundReq(t, ts, sessions, tc.userID, http.MethodGet, "/api/groups/"+grp.ID+"/ledger?include_settled=true&category=Other", nil)
			if r.StatusCode != http.StatusOK {
				t.Fatalf("GET ledger?category=Other = %d body=%s", r.StatusCode, string(b))
			}
			var ledCatOther LedgerResponse
			if err := json.Unmarshal(b, &ledCatOther); err != nil {
				t.Fatalf("decode ledger?category=Other: %v", err)
			}
			if len(ledCatOther.SettledItems) != 0 {
				t.Fatalf("ledger?category=Other settled items = %+v, want empty", ledCatOther.SettledItems)
			}

			// ?q=Racing matches
			r, b = doRefundReq(t, ts, sessions, tc.userID, http.MethodGet, "/api/groups/"+grp.ID+"/ledger?include_settled=true&q=Racing", nil)
			if r.StatusCode != http.StatusOK {
				t.Fatalf("GET ledger?q=Racing = %d body=%s", r.StatusCode, string(b))
			}
			var ledQRacing LedgerResponse
			if err := json.Unmarshal(b, &ledQRacing); err != nil {
				t.Fatalf("decode ledger?q=Racing: %v", err)
			}
			if len(ledQRacing.SettledItems) != 1 || ledQRacing.SettledItems[0].ExpenseID != exp.ID {
				t.Fatalf("ledger?q=Racing settled items = %+v, want [%s]", ledQRacing.SettledItems, exp.ID)
			}
		})
	}

	// 3. SettlementDetailView returns updated category on Expenses and in Spending rollups.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+grp.ID+"/settlements/checkpoints/"+alexCPID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET settlement detail = %d body=%s", resp.StatusCode, string(body))
	}
	var sd SettlementCheckpointDetailResponse
	if err := json.Unmarshal(body, &sd); err != nil {
		t.Fatalf("decode settlement detail: %v", err)
	}
	if len(sd.Expenses) != 1 || sd.Expenses[0].ExpenseID != exp.ID || sd.Expenses[0].Category != "Racing" {
		t.Fatalf("settlement detail expenses = %+v, want 1 Racing expense (%s)", sd.Expenses, exp.ID)
	}
	if !slices.Equal(sd.Spending.AvailableCategories, []string{"Racing"}) {
		t.Fatalf("settlement detail AvailableCategories = %v, want [Racing]", sd.Spending.AvailableCategories)
	}
	if len(sd.Spending.ByCategory) != 1 || sd.Spending.ByCategory[0].Category != "Racing" || sd.Spending.ByCategory[0].NetSpendMinor != 10000 {
		t.Fatalf("settlement detail ByCategory = %+v, want [{Category:Racing NetSpendMinor:10000}]", sd.Spending.ByCategory)
	}

	// ?category=Racing filter on settlement detail matches, ?category=Other yields zero spend.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+grp.ID+"/settlements/checkpoints/"+alexCPID+"?category=Racing", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET settlement detail?category=Racing = %d body=%s", resp.StatusCode, string(body))
	}
	var sdRacing SettlementCheckpointDetailResponse
	if err := json.Unmarshal(body, &sdRacing); err != nil {
		t.Fatalf("decode settlement detail?category=Racing: %v", err)
	}
	if sdRacing.Spending.GrossSpendMinor != 10000 {
		t.Fatalf("settlement detail?category=Racing GrossSpendMinor = %d, want 10000", sdRacing.Spending.GrossSpendMinor)
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+grp.ID+"/settlements/checkpoints/"+alexCPID+"?category=Other", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET settlement detail?category=Other = %d body=%s", resp.StatusCode, string(body))
	}
	var sdOther SettlementCheckpointDetailResponse
	if err := json.Unmarshal(body, &sdOther); err != nil {
		t.Fatalf("decode settlement detail?category=Other: %v", err)
	}
	if sdOther.Spending.GrossSpendMinor != 0 {
		t.Fatalf("settlement detail?category=Other GrossSpendMinor = %d, want 0", sdOther.Spending.GrossSpendMinor)
	}
}

func TestSpendingByCategoryAndInteractiveFilters(t *testing.T) {
	ts, sessions, _, alex, _, _, gA, _ := setupRefundAPITest(t)

	// Add custom category "Pets".
	withPets := append(ledger.DefaultCategories(), "Pets")
	withPetsIcons := ledger.DefaultCategoryIcons(withPets)
	withPetsIcons["Pets"] = "🐾"
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA, map[string]any{
		"categories":     withPets,
		"category_icons": withPetsIcons,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add Pets status=%d body=%s", resp.StatusCode, string(body))
	}

	// Expense 1: Groceries $100 with #weekly + #organic
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "Trader Joe's",
		"category":        "Groceries",
		"expense_date":    "2026-12-04",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"tags":            []string{"weekly", "organic"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create groceries exp = %d body=%s", resp.StatusCode, string(body))
	}
	var grocExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &grocExp)

	// Confirmed refund $20 + pending refund $10 on Groceries.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+grocExp.ID+"/refunds", map[string]any{
		"description":  "Damaged produce",
		"refund_date":  "2026-12-05",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 2000,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create confirmed refund = %d body=%s", resp.StatusCode, string(body))
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+grocExp.ID+"/refunds", map[string]any{
		"description":  "Pending return",
		"refund_date":  "2026-12-06",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 1000,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create pending refund = %d body=%s", resp.StatusCode, string(body))
	}

	// Expense 2: Pets $60 with #vet
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "Neighborhood Vet",
		"category":        "Pets",
		"expense_date":    "2026-12-10",
		"amount_minor":    6000,
		"paid_by_user_id": alex.ID,
		"tags":            []string{"vet"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create pets exp = %d body=%s", resp.StatusCode, string(body))
	}

	// 1. Unfiltered spending summary.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/spending?month=2026-12", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET spending unfiltered = %d body=%s", resp.StatusCode, string(body))
	}
	var sum SpendingSummaryDTO
	_ = json.Unmarshal(body, &sum)
	if sum.GrossSpendMinor != 16000 || sum.ConfirmedRefundsMinor != 2000 || sum.NetSpendMinor != 14000 || sum.PendingRefundsMinor != 1000 {
		t.Fatalf("unfiltered KPIs = %+v", sum)
	}
	if !slices.Equal(sum.AvailableCategories, []string{"Groceries", "Pets"}) {
		t.Fatalf("available_categories = %v, want [Groceries Pets]", sum.AvailableCategories)
	}
	if !slices.Equal(sum.AvailableTags, []string{"organic", "vet", "weekly"}) {
		t.Fatalf("available_tags = %v, want [organic vet weekly]", sum.AvailableTags)
	}
	if len(sum.ByCategory) != 2 || sum.ByCategory[0].Category != "Groceries" || sum.ByCategory[0].NetSpendMinor != 8000 || sum.ByCategory[0].PendingRefundsMinor != 1000 {
		t.Fatalf("unexpected by_category: %+v", sum.ByCategory)
	}
	if sum.ByCategory[1].Category != "Pets" || sum.ByCategory[1].NetSpendMinor != 6000 {
		t.Fatalf("unexpected second category: %+v", sum.ByCategory[1])
	}

	// 2. Filtered by ?category=pets -> KPIs/breakdowns narrowed, but available_* remain FULL month sets!
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/spending?month=2026-12&category=pets", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET spending?category=pets = %d body=%s", resp.StatusCode, string(body))
	}
	var petSum SpendingSummaryDTO
	_ = json.Unmarshal(body, &petSum)
	if petSum.ActiveCategory != "Pets" || petSum.GrossSpendMinor != 6000 || petSum.NetSpendMinor != 6000 || petSum.ConfirmedRefundsMinor != 0 {
		t.Fatalf("filtered pets KPIs = %+v", petSum)
	}
	if !slices.Equal(petSum.AvailableCategories, []string{"Groceries", "Pets"}) {
		t.Fatalf("available_categories changed while filtered: %v", petSum.AvailableCategories)
	}
	if !slices.Equal(petSum.AvailableTags, []string{"organic", "vet", "weekly"}) {
		t.Fatalf("available_tags changed while filtered: %v", petSum.AvailableTags)
	}
	if len(petSum.ByCategory) != 1 || petSum.ByCategory[0].Category != "Pets" {
		t.Fatalf("filtered pets by_category = %+v", petSum.ByCategory)
	}
	if len(petSum.ByTag) != 1 || petSum.ByTag[0].Tag != "vet" {
		t.Fatalf("filtered pets by_tag = %+v", petSum.ByTag)
	}

	// 3. Filtered by ?tag=weekly -> narrows to Groceries including its confirmed & pending refunds.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/spending?month=2026-12&tag=weekly", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET spending?tag=weekly = %d body=%s", resp.StatusCode, string(body))
	}
	var tagSum SpendingSummaryDTO
	_ = json.Unmarshal(body, &tagSum)
	if tagSum.ActiveTag != "weekly" || tagSum.GrossSpendMinor != 10000 || tagSum.ConfirmedRefundsMinor != 2000 || tagSum.NetSpendMinor != 8000 || tagSum.PendingRefundsMinor != 1000 {
		t.Fatalf("filtered tag=weekly KPIs = %+v", tagSum)
	}
	if !slices.Equal(tagSum.AvailableCategories, []string{"Groceries", "Pets"}) {
		t.Fatalf("available_categories changed under tag filter: %v", tagSum.AvailableCategories)
	}
}

func TestRecurringAndImportDraftCategories(t *testing.T) {
	ts, sessions, _, alex, _, _, gA, _ := setupRefundAPITest(t)

	// Add custom category "Pets".
	withPets := append(ledger.DefaultCategories(), "Pets")
	withPetsIcons := ledger.DefaultCategoryIcons(withPets)
	withPetsIcons["Pets"] = "🐾"
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA, map[string]any{
		"categories":     withPets,
		"category_icons": withPetsIcons,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add Pets status=%d body=%s", resp.StatusCode, string(body))
	}

	// 1. Recurring rule created with custom category "Pets" preserves it on confirm even after "Pets" is removed from group.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
		"description":     "Pet Insurance",
		"category":        "Pets",
		"amount_minor":    3500,
		"paid_by_user_id": alex.ID,
		"day_of_month":    1,
		"next_run_date":   "2026-12-01",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create recurring Pets rule = %d body=%s", resp.StatusCode, string(body))
	}
	var petRule RecurringRuleDTO
	_ = json.Unmarshal(body, &petRule)
	if petRule.Category != "Pets" {
		t.Fatalf("recurring rule category = %q, want Pets", petRule.Category)
	}

	// 2. Statement import (Splitwise CSV with Category column + custom category).
	csvContent := "Date,Description,Category,Cost,Currency,Alex,Sam\n" +
		"2026-12-10,Chewy Delivery,Pets,45.00,USD,22.50,-22.50\n" +
		"2026-12-11,Trader Joe's,Groceries,80.00,USD,40.00,-40.00\n"

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "splitwise.csv")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	_, _ = fw.Write([]byte(csvContent))
	_ = mw.Close()

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/groups/"+gA+"/imports/parse", &buf)
	if err != nil {
		t.Fatalf("new parse request: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	token, _ := sessions.Sign(alex.ID)
	req.AddCookie(sessions.BuildCookie(token))
	parseResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("parse request failed: %v", err)
	}
	defer func() {
		if err := parseResp.Body.Close(); err != nil {
			t.Errorf("close parse response body: %v", err)
		}
	}()
	if parseResp.StatusCode != http.StatusCreated {
		t.Fatalf("parse CSV status = %d, want 201", parseResp.StatusCode)
	}
	var draft ImportDraftDTO
	if err := json.NewDecoder(parseResp.Body).Decode(&draft); err != nil {
		t.Fatalf("decode draft: %v", err)
	}
	if len(draft.Rows) != 2 {
		t.Fatalf("draft rows len = %d, want 2", len(draft.Rows))
	}
	if draft.Rows[0].Category != "Pets" || draft.Rows[1].Category != "Groceries" {
		t.Fatalf("parsed row categories = [%q, %q], want [Pets, Groceries]", draft.Rows[0].Category, draft.Rows[1].Category)
	}

	// Edit row 1 category via PATCH (valid -> 200, unknown -> 422).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[1].ID, map[string]any{
		"category": "Household",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH draft row category = %d body=%s", resp.StatusCode, string(body))
	}
	_ = json.Unmarshal(body, &draft)
	if draft.Rows[1].Category != "Household" {
		t.Fatalf("patched row category = %q, want Household", draft.Rows[1].Category)
	}
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[1].ID, map[string]any{
		"category": "NotACategory",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("PATCH draft row invalid category = %d, want 422", resp.StatusCode)
	}

	// Now remove "Pets" from group categories BEFORE confirming recurring rule & committing import draft!
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA, map[string]any{
		"categories": ledger.DefaultCategories(),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remove Pets status=%d body=%s", resp.StatusCode, string(body))
	}

	// Confirm recurring rule still succeeds and preserves "Pets".
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring/"+petRule.ID+"/confirm", map[string]any{
		"expected_run_date": "2026-12-01",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("confirm Pets recurring after removal = %d body=%s", resp.StatusCode, string(body))
	}
	var conf struct {
		Expense ExpenseDetailDTO `json:"expense"`
	}
	_ = json.Unmarshal(body, &conf)
	if conf.Expense.Category != "Pets" {
		t.Fatalf("confirmed recurring expense category = %q, want Pets", conf.Expense.Category)
	}

	// Commit import draft still succeeds and preserves "Pets" and "Household".
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("commit draft after category removal = %d body=%s", resp.StatusCode, string(body))
	}
	var commitResp CommitImportDraftResponse
	_ = json.Unmarshal(body, &commitResp)
	if len(commitResp.CommittedExpenses) != 2 {
		t.Fatalf("committed expenses = %d, want 2", len(commitResp.CommittedExpenses))
	}
	if commitResp.CommittedExpenses[0].Category != "Pets" || commitResp.CommittedExpenses[1].Category != "Household" {
		t.Fatalf("committed expense categories = [%q, %q], want [Pets, Household]",
			commitResp.CommittedExpenses[0].Category, commitResp.CommittedExpenses[1].Category)
	}
}
