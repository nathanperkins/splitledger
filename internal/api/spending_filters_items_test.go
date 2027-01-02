package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/db"
)

func TestSpendingInvolvementFilter(t *testing.T) {
	ts, sessions, _, alex, sam, eve, _, _ := setupRefundAPITest(t)

	// Create a 3-member group containing Alex, Sam, and Eve.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Roommates 3",
		"member_ids":     []string{sam.ID, eve.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create 3-member group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	gid := grp.ID

	mustExp := func(actor string, payload map[string]any) ExpenseDetailDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}
	mustRef := func(actor, expID string, payload map[string]any) RefundDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
		var out RefundDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode refund: %v", err)
		}
		return out
	}

	// 1. Alex's own personal expense ($20.00, Dining, #guitar) -> involves Alex only.
	_ = mustExp(alex.ID, map[string]any{
		"payee":           "Alex Strings",
		"expense_date":    "2026-12-01",
		"amount_minor":    2000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "personal",
		"category":        "Dining",
		"tags":            []string{"guitar"},
	})

	// 2. Sam's personal expense ($30.00, Shopping, #sam-only) -> does NOT involve Alex.
	samPersonal := mustExp(sam.ID, map[string]any{
		"payee":           "Sam Jacket",
		"expense_date":    "2026-12-02",
		"amount_minor":    3000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
		"category":        "Shopping",
		"tags":            []string{"sam-only"},
	})
	// Confirmed refund ($10.00) on Sam's personal expense (even if received_by Alex, follows parent!).
	_ = mustRef(sam.ID, samPersonal.ID, map[string]any{
		"refund_date":         "2026-12-03",
		"mode":                "proportional",
		"status":              "confirmed",
		"amount_minor":        1000,
		"received_by_user_id": alex.ID,
	})
	// Pending refund ($5.00) on Sam's personal expense.
	_ = mustRef(sam.ID, samPersonal.ID, map[string]any{
		"refund_date":  "2026-12-04",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 500,
	})

	// 3. Multi-user expense NOT involving Alex: Sam paid, split between Sam and Eve ($40.00, Travel, #sam-eve).
	samEve := mustExp(sam.ID, map[string]any{
		"payee":           "Sam Eve Train",
		"expense_date":    "2026-12-05",
		"amount_minor":    4000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{sam.ID, eve.ID},
		"category":        "Travel",
		"tags":            []string{"sam-eve"},
	})
	// Confirmed refund ($8.00) on Sam+Eve expense.
	_ = mustRef(sam.ID, samEve.ID, map[string]any{
		"refund_date":  "2026-12-06",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 800,
	})

	// 4. Multi-user expense where Alex is listed in exact_minor with 0 -> NOT involved ($50.00, Entertainment, #zero-alex).
	_ = mustExp(sam.ID, map[string]any{
		"payee":           "Concert For Two",
		"expense_date":    "2026-12-07",
		"amount_minor":    5000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 0, sam.ID: 2500, eve.ID: 2500},
		"category":        "Entertainment",
		"tags":            []string{"zero-alex"},
	})

	// 5. Alex as payer on a shared expense (paid by Alex, split 100% to Sam: $60.00, Utilities, #alex-paid).
	alexPaid := mustExp(alex.ID, map[string]any{
		"payee":           "Electric Deposit",
		"expense_date":    "2026-12-08",
		"amount_minor":    6000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{sam.ID: 6000},
		"category":        "Utilities",
		"tags":            []string{"alex-paid"},
	})
	// Confirmed refund ($15.00) received by Sam on Alex-paid expense -> follows parent (Alex IS involved!).
	_ = mustRef(alex.ID, alexPaid.ID, map[string]any{
		"refund_date":         "2026-12-09",
		"mode":                "proportional",
		"status":              "confirmed",
		"amount_minor":        1500,
		"received_by_user_id": sam.ID,
	})

	// 6. Alex as participant (Eve paid, split between Eve and Alex: $80.00, Groceries, #shared).
	eveAlex := mustExp(eve.ID, map[string]any{
		"payee":           "Whole Foods",
		"expense_date":    "2026-12-10",
		"amount_minor":    8000,
		"paid_by_user_id": eve.ID,
		"split_mode":      "equal",
		"participants":    []string{eve.ID, alex.ID},
		"category":        "Groceries",
		"tags":            []string{"shared"},
	})
	// Pending refund ($12.00) on Eve+Alex expense -> included for Alex!
	_ = mustRef(eve.ID, eveAlex.ID, map[string]any{
		"refund_date":  "2026-12-11",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 1200,
	})

	// 7. Cross-month refund: parent expense in 2026-11 (Sam+Eve only), confirmed refund in 2026-12 -> excluded for Alex in 2026-12!
	novSamEve := mustExp(sam.ID, map[string]any{
		"payee":           "Nov Hotel",
		"expense_date":    "2026-11-20",
		"amount_minor":    10000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{sam.ID, eve.ID},
		"category":        "Housing",
		"tags":            []string{"nov-only"},
	})
	_ = mustRef(sam.ID, novSamEve.ID, map[string]any{
		"refund_date":  "2026-12-12",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 2000,
	})

	// Sanity check: confirm Alex's spending summary with default (all group spending, involved_only omitted).
	// Gross: 2000 + 3000 + 4000 + 5000 + 6000 + 8000 = 28000
	// Confirmed refunds: 1000 + 800 + 1500 + 2000 = 5300
	// Net: 22700
	// Pending refunds: 500 + 1200 = 1700
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("all spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var allSum SpendingSummaryDTO
	if err := json.Unmarshal(body, &allSum); err != nil {
		t.Fatalf("decode allSum: %v", err)
	}
	if allSum.InvolvedOnly {
		t.Fatalf("default involved_only should be false, got true")
	}
	if allSum.GrossSpendMinor != 28000 || allSum.ConfirmedRefundsMinor != 5300 || allSum.NetSpendMinor != 22700 || allSum.PendingRefundsMinor != 1700 {
		t.Fatalf("unexpected all-group spending: %+v", allSum)
	}
	if len(allSum.AvailableCategories) != 7 || len(allSum.AvailableTags) != 7 {
		t.Fatalf("expected 7 categories and 7 tags for all-group, got cats=%v tags=%v", allSum.AvailableCategories, allSum.AvailableTags)
	}

	// Alex with involved_only=true:
	// Included expenses: Alex Strings (2000), Electric Deposit (6000), Whole Foods (8000) -> Gross 16000
	// Included confirmed refunds: Electric Deposit (1500) -> Confirmed 1500
	// Net: 14500
	// Included pending refunds: Whole Foods (1200) -> Pending 1200
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&involved_only=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("involved spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var invSum SpendingSummaryDTO
	if err := json.Unmarshal(body, &invSum); err != nil {
		t.Fatalf("decode invSum: %v", err)
	}
	if !invSum.InvolvedOnly {
		t.Fatalf("expected involved_only=true in response")
	}
	if invSum.GrossSpendMinor != 16000 || invSum.ConfirmedRefundsMinor != 1500 || invSum.NetSpendMinor != 14500 || invSum.PendingRefundsMinor != 1200 {
		t.Fatalf("unexpected Alex involved spending: %+v", invSum)
	}
	wantCats := map[string]bool{"Groceries": true, "Utilities": true, "Dining": true}
	if len(invSum.AvailableCategories) != len(wantCats) || len(invSum.ByCategory) != len(wantCats) {
		t.Fatalf("unexpected Alex involved categories: avail=%v by=%+v", invSum.AvailableCategories, invSum.ByCategory)
	}
	for _, c := range invSum.AvailableCategories {
		if !wantCats[c] {
			t.Fatalf("unexpected category %q in Alex involved available_categories=%v", c, invSum.AvailableCategories)
		}
	}
	wantTags := map[string]bool{"alex-paid": true, "guitar": true, "shared": true}
	if len(invSum.AvailableTags) != len(wantTags) || len(invSum.ByTag) != len(wantTags) {
		t.Fatalf("unexpected Alex involved tags: avail=%v by=%+v", invSum.AvailableTags, invSum.ByTag)
	}
	for _, tg := range invSum.AvailableTags {
		if !wantTags[tg] {
			t.Fatalf("unexpected tag %q in Alex involved available_tags=%v", tg, invSum.AvailableTags)
		}
	}

	// Combining involved_only=true with a non-involved category yields zeros (not Sam's personal spend).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&involved_only=true&category=Shopping", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("involved+category spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var invShop SpendingSummaryDTO
	_ = json.Unmarshal(body, &invShop)
	if invShop.GrossSpendMinor != 0 || invShop.ConfirmedRefundsMinor != 0 || invShop.NetSpendMinor != 0 || invShop.PendingRefundsMinor != 0 {
		t.Fatalf("expected zeros for Alex involved Shopping, got %+v", invShop)
	}

	// Verify Sam sees his personal + Sam+Eve + zero-Alex + Electric Deposit (Sam owes 6000) + Nov Hotel refund, and NOT Alex's personal or Eve+Alex.
	// Sam expenses: 3000 + 4000 + 5000 + 6000 = 18000
	// Sam confirmed refunds: 1000 + 800 + 1500 + 2000 = 5300
	// Sam net: 12700, Sam pending: 500
	resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&involved_only=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sam involved spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var samSum SpendingSummaryDTO
	_ = json.Unmarshal(body, &samSum)
	if samSum.GrossSpendMinor != 18000 || samSum.ConfirmedRefundsMinor != 5300 || samSum.NetSpendMinor != 12700 || samSum.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected Sam involved spending: %+v", samSum)
	}
}

func assertSpendingItemsReconcile(t *testing.T, label string, s SpendingSummaryDTO) {
	t.Helper()
	var gross, confirmed, pending int64
	for _, it := range s.Items {
		switch it.Kind {
		case "expense":
			gross += it.AmountMinor
		case "refund":
			switch it.RefundStatus {
			case "confirmed":
				confirmed += it.AmountMinor
			case "pending":
				pending += it.AmountMinor
			default:
				t.Fatalf("%s: unexpected refund_status %q on item %+v", label, it.RefundStatus, it)
			}
		default:
			t.Fatalf("%s: unexpected item kind %q on item %+v", label, it.Kind, it)
		}
	}
	if gross != s.GrossSpendMinor {
		t.Fatalf("%s: items gross=%d != summary gross=%d (items=%+v)", label, gross, s.GrossSpendMinor, s.Items)
	}
	if confirmed != s.ConfirmedRefundsMinor {
		t.Fatalf("%s: items confirmed=%d != summary confirmed=%d (items=%+v)", label, confirmed, s.ConfirmedRefundsMinor, s.Items)
	}
	if gross-confirmed != s.NetSpendMinor {
		t.Fatalf("%s: items net=%d != summary net=%d", label, gross-confirmed, s.NetSpendMinor)
	}
	if pending != s.PendingRefundsMinor {
		t.Fatalf("%s: items pending=%d != summary pending=%d (items=%+v)", label, pending, s.PendingRefundsMinor, s.Items)
	}
	// Verify deterministic sorting: date DESC, created_at DESC, id DESC.
	for i := 1; i < len(s.Items); i++ {
		prev, curr := s.Items[i-1], s.Items[i]
		if prev.Date < curr.Date {
			t.Fatalf("%s: items not sorted by date DESC at %d: %s < %s", label, i, prev.Date, curr.Date)
		}
		if prev.Date == curr.Date && prev.CreatedAt < curr.CreatedAt {
			t.Fatalf("%s: items not sorted by created_at DESC at %d: %s < %s", label, i, prev.CreatedAt, curr.CreatedAt)
		}
		if prev.Date == curr.Date && prev.CreatedAt == curr.CreatedAt && prev.ID < curr.ID {
			t.Fatalf("%s: items not sorted by id DESC at %d: %s < %s", label, i, prev.ID, curr.ID)
		}
	}
}

func TestSpendingIncludeItemsReconciliation(t *testing.T) {
	ctx := context.Background()
	ts, sqlDB, q, sessions := newInternalTestServer(t)
	now := db.NowRFC3339()

	alex := seedInternalTestUser(t, ctx, q, "u_alex_si", "alex-si@example.com", "Alex", "")
	sam := seedInternalTestUser(t, ctx, q, "u_sam_si", "sam-si@example.com", "Sam", "")
	eve := seedInternalTestUser(t, ctx, q, "u_eve_si", "eve-si@example.com", "Eve", "")

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Spending Items Group",
		"member_ids":     []string{sam.ID, eve.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	gid := grp.ID

	mustExp := func(actor string, payload map[string]any) ExpenseDetailDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}
	mustRef := func(actor, expID string, payload map[string]any) RefundDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
		var out RefundDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode refund: %v", err)
		}
		return out
	}

	// 1. Alex+Sam Groceries #weekly ($100.00) with in-month confirmed ($25.00) and pending ($10.00) refunds.
	grocExp := mustExp(alex.ID, map[string]any{
		"payee":           "Trader Joe's",
		"description":     "Weekly groceries",
		"icon":            "🛒",
		"expense_date":    "2026-12-05",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	_ = mustRef(alex.ID, grocExp.ID, map[string]any{
		"description":  "Refund: Returned apples",
		"refund_date":  "2026-12-10",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 2500,
	})
	_ = mustRef(alex.ID, grocExp.ID, map[string]any{
		"description":  "Refund: Pending milk credit",
		"refund_date":  "2026-12-11",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 1000,
	})

	// 2. FX-converted Groceries #weekly #travel expense paid by Sam, split Sam+Alex: ¥5,000 -> $32.50 USD canonical.
	fxExp := mustExp(sam.ID, map[string]any{
		"payee":           "Tokyo Mart",
		"description":     "Snacks",
		"icon":            "🍱",
		"expense_date":    "2026-12-08",
		"amount_minor":    3250,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{sam.ID, alex.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly", "travel"},
	})
	if _, err := sqlDB.ExecContext(ctx,
		`UPDATE expenses SET original_amount_minor = 5000, original_currency = 'JPY', fx_rate = '0.0065', fx_rate_date = '2026-12-08', fx_source = 'manual' WHERE id = ?`,
		fxExp.ID,
	); err != nil {
		t.Fatalf("annotate fx expense: %v", err)
	}

	// 3. Cross-month parent (2026-11) Groceries #weekly, paid by Alex+Sam, confirmed refund ($15.00) in 2026-12.
	novExp := mustExp(alex.ID, map[string]any{
		"payee":           "Costco Nov",
		"expense_date":    "2026-11-20",
		"amount_minor":    8000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	novRef := mustRef(alex.ID, novExp.ID, map[string]any{
		"description":  "Refund: Nov bulk return",
		"refund_date":  "2026-12-15",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 1500,
	})

	// 4. Soft-deleted parent in 2026-12 Groceries #weekly (Sam+Eve only, NOT involving Alex) with an active confirmed refund ($7.00).
	delExp := mustExp(sam.ID, map[string]any{
		"payee":           "Deleted Market",
		"expense_date":    "2026-12-03",
		"amount_minor":    4000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{sam.ID, eve.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	delRef := mustRef(sam.ID, delExp.ID, map[string]any{
		"description":  "Refund: Active on deleted parent",
		"refund_date":  "2026-12-16",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 700,
	})
	if _, err := sqlDB.ExecContext(ctx, `UPDATE expenses SET deleted_at = ? WHERE id = ?`, now, delExp.ID); err != nil {
		t.Fatalf("soft-delete parent expense: %v", err)
	}

	// 5. Sam-only Groceries #other ($20.00) -> should be excluded by tag=weekly and by involved_only=true for Alex.
	_ = mustExp(sam.ID, map[string]any{
		"payee":           "Sam Solo",
		"expense_date":    "2026-12-02",
		"amount_minor":    2000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
		"category":        "Groceries",
		"tags":            []string{"other"},
	})

	// Default call (no include_items) must omit items to keep default/MCP payloads compact.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&category=Groceries", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default spending status=%d body=%s", resp.StatusCode, string(body))
	}
	if strings.Contains(string(body), `"items"`) {
		t.Fatalf("expected default spending payload to omit items, got body=%s", string(body))
	}

	getSummary := func(actor, query string) SpendingSummaryDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodGet, "/api/groups/"+gid+"/spending?"+query, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("spending %s status=%d body=%s", query, r.StatusCode, string(b))
		}
		var s SpendingSummaryDTO
		if err := json.Unmarshal(b, &s); err != nil {
			t.Fatalf("decode spending %s: %v", query, err)
		}
		return s
	}

	// Combined category + tag (case-insensitive category, normalized #tag) for all group members.
	// Gross: 10000 + 3250 = 13250
	// Confirmed: 2500 + 1500 + 700 = 4700
	// Net: 8550
	// Pending: 1000
	allCatTag := getSummary(alex.ID, "month=2026-12&category=groceries&tag=%23WEEKLY&include_items=true")
	assertSpendingItemsReconcile(t, "all groceries+#weekly", allCatTag)
	if allCatTag.GrossSpendMinor != 13250 || allCatTag.ConfirmedRefundsMinor != 4700 || allCatTag.NetSpendMinor != 8550 || allCatTag.PendingRefundsMinor != 1000 {
		t.Fatalf("unexpected all groceries+#weekly summary: %+v", allCatTag)
	}
	if len(allCatTag.Items) != 6 {
		t.Fatalf("expected 6 items (2 expenses + 4 refunds), got %d: %+v", len(allCatTag.Items), allCatTag.Items)
	}

	var sawFX, sawCrossMonth, sawDeletedParent, sawGrocImpact bool
	for _, it := range allCatTag.Items {
		if it.ID == fxExp.ID {
			sawFX = true
			if it.AmountMinor != 3250 || it.OriginalAmountMinor == nil || *it.OriginalAmountMinor != 5000 || it.OriginalCurrency != "JPY" || it.FXRate != "0.0065" {
				t.Fatalf("unexpected FX item: %+v", it)
			}
			if it.PaidByName != "Sam" {
				t.Fatalf("expected FX paid_by_name=Sam, got %q", it.PaidByName)
			}
		}
		if it.ID == novRef.ID {
			sawCrossMonth = true
			if it.Kind != "refund" || it.ParentDate != "2026-11-20" || it.ParentDescription != "Costco Nov" || it.ParentDeleted {
				t.Fatalf("unexpected cross-month refund item: %+v", it)
			}
		}
		if it.ID == delRef.ID {
			sawDeletedParent = true
			if it.Kind != "refund" || !it.ParentDeleted || it.ParentDescription != "Deleted Market" {
				t.Fatalf("unexpected deleted-parent refund item: %+v", it)
			}
		}
		if it.ID == grocExp.ID {
			sawGrocImpact = true
			if it.ConfirmedRefundsMinor != 2500 || it.PendingRefundsMinor != 1000 {
				t.Fatalf("unexpected expense refund impact fields: %+v", it)
			}
		}
	}
	if !sawFX || !sawCrossMonth || !sawDeletedParent || !sawGrocImpact {
		t.Fatalf("missing expected items: fx=%v crossMonth=%v deletedParent=%v grocImpact=%v", sawFX, sawCrossMonth, sawDeletedParent, sawGrocImpact)
	}

	// Unauthenticated and non-member requests with include_items=true must be rejected.
	resp, _ = doRefundReq(t, ts, sessions, "", http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&include_items=true", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated spending include_items status=%d, want 401", resp.StatusCode)
	}
	outsider := seedInternalTestUser(t, ctx, q, "u_outsider_si", "outsider-si@example.com", "Outsider", "")
	resp, _ = doRefundReq(t, ts, sessions, outsider.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&include_items=true", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member spending include_items status=%d, want 403", resp.StatusCode)
	}

	// Active uninvolved cross-month parent (2026-11, Sam+Eve only) with confirmed refund in 2026-12.
	novUninvolved := mustExp(sam.ID, map[string]any{
		"payee":           "Sam Eve Nov Hotel",
		"expense_date":    "2026-11-22",
		"amount_minor":    6000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{sam.ID, eve.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	novUninvolvedRef := mustRef(sam.ID, novUninvolved.ID, map[string]any{
		"description":  "Refund: Sam Eve hotel credit",
		"refund_date":  "2026-12-18",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 900,
	})

	// Same filter with involved_only=true for Alex: excludes Deleted Market refund AND active uninvolved Sam+Eve cross-month refund AND Sam Solo.
	// Gross: 10000 + 3250 = 13250
	// Confirmed: 2500 + 1500 = 4000
	// Net: 9250
	// Pending: 1000
	invCatTag := getSummary(alex.ID, "month=2026-12&category=Groceries&tag=weekly&involved_only=true&include_items=true")
	assertSpendingItemsReconcile(t, "alex involved groceries+#weekly", invCatTag)
	if invCatTag.GrossSpendMinor != 13250 || invCatTag.ConfirmedRefundsMinor != 4000 || invCatTag.NetSpendMinor != 9250 || invCatTag.PendingRefundsMinor != 1000 {
		t.Fatalf("unexpected Alex involved groceries+#weekly summary: %+v", invCatTag)
	}
	for _, it := range invCatTag.Items {
		if it.ID == delRef.ID || it.ParentDescription == "Deleted Market" {
			t.Fatalf("expected deleted Sam+Eve parent refund to be excluded for Alex involved_only=true, got %+v", it)
		}
		if it.ID == novUninvolvedRef.ID || it.ParentDescription == "Sam Eve Nov Hotel" || it.Description == "Refund: Sam Eve hotel credit" {
			t.Fatalf("expected uninvolved cross-month parent refund to be excluded for Alex involved_only=true, got %+v", it)
		}
		if it.Payee == "Sam Solo" {
			t.Fatalf("expected uninvolved active personal expense to be excluded for Alex involved_only=true, got %+v", it)
		}
	}

	// Unfiltered involved_only=true for Alex must also omit active uninvolved Sam Solo and Sam Eve hotel refund.
	invUnfiltered := getSummary(alex.ID, "month=2026-12&involved_only=true&include_items=true")
	assertSpendingItemsReconcile(t, "alex involved unfiltered", invUnfiltered)
	for _, it := range invUnfiltered.Items {
		if it.Payee == "Sam Solo" || it.ParentDescription == "Sam Eve Nov Hotel" || it.ID == novUninvolvedRef.ID || it.ID == delRef.ID {
			t.Fatalf("unexpected uninvolved item leaked into involved_only=true&include_items=true: %+v", it)
		}
	}

	// Tag-only filter (#travel) matches only the FX-converted Tokyo Mart expense.
	travelOnly := getSummary(alex.ID, "month=2026-12&tag=travel&include_items=true")
	assertSpendingItemsReconcile(t, "travel tag only", travelOnly)
	if len(travelOnly.Items) != 1 || travelOnly.Items[0].ID != fxExp.ID {
		t.Fatalf("expected only fxExp for #travel, got %+v", travelOnly.Items)
	}

	// Unfiltered month with include_items=true includes Sam Solo too (13250 + 2000 = 15250) and Sam Eve hotel refund (4700 + 900 = 5600).
	unfiltered := getSummary(alex.ID, "month=2026-12&include_items=true")
	assertSpendingItemsReconcile(t, "unfiltered month", unfiltered)
	if unfiltered.GrossSpendMinor != 15250 || unfiltered.ConfirmedRefundsMinor != 5600 || len(unfiltered.Items) != 8 {
		t.Fatalf("unexpected unfiltered summary: gross=%d confirmed=%d items=%d", unfiltered.GrossSpendMinor, unfiltered.ConfirmedRefundsMinor, len(unfiltered.Items))
	}

	// Empty match reconciles to zero.
	empty := getSummary(alex.ID, "month=2026-12&category=Pets&include_items=true")
	assertSpendingItemsReconcile(t, "empty category", empty)
	if empty.GrossSpendMinor != 0 || empty.NetSpendMinor != 0 || len(empty.Items) != 0 {
		t.Fatalf("expected empty summary for Pets, got %+v", empty)
	}
}

func TestSpendingUntaggedBucketAndFilter(t *testing.T) {
	ts, sessions, _, alex, sam, _, gid, _ := setupRefundAPITest(t)

	mustExp := func(actor string, payload map[string]any) ExpenseDetailDTO {
		t.Helper()
		resp, body := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", resp.StatusCode, string(body))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}
	mustRef := func(actor, expID string, payload map[string]any) {
		t.Helper()
		resp, body := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", resp.StatusCode, string(body))
		}
	}

	// Real user tag literally named "no tag" (normalizes to "no-tag") must never collide with untagged.
	_ = mustExp(alex.ID, map[string]any{
		"payee":           "No Tag Cafe",
		"expense_date":    "2026-12-01",
		"amount_minor":    3000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
		"tags":            []string{"no tag"},
	})
	_ = mustExp(alex.ID, map[string]any{
		"payee":           "Weekly Market",
		"expense_date":    "2026-12-02",
		"amount_minor":    4000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	// Untagged expense in 2026-12 involving Alex & Sam ($50) with $10 confirmed + $5 pending refund.
	untaggedDec := mustExp(alex.ID, map[string]any{
		"payee":           "Untagged Grocery Run",
		"expense_date":    "2026-12-05",
		"amount_minor":    5000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{},
	})
	mustRef(alex.ID, untaggedDec.ID, map[string]any{
		"refund_date":  "2026-12-06",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 1000,
	})
	mustRef(alex.ID, untaggedDec.ID, map[string]any{
		"refund_date":  "2026-12-07",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 500,
	})
	// Untagged personal expense by Sam only ($15, Shopping) in 2026-12.
	_ = mustExp(sam.ID, map[string]any{
		"payee":           "Sam Untagged Solo",
		"expense_date":    "2026-12-08",
		"amount_minor":    1500,
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
		"category":        "Shopping",
	})
	// Untagged expense in 2026-11 ($20, Utilities) + cross-month confirmed refund in 2026-12 ($8).
	untaggedNov := mustExp(alex.ID, map[string]any{
		"payee":           "Nov Untag Utility",
		"expense_date":    "2026-11-10",
		"amount_minor":    2000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Utilities",
	})
	mustRef(alex.ID, untaggedNov.ID, map[string]any{
		"refund_date":  "2026-12-10",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 800,
	})
	// Month with ONLY tagged expenses (2026-10).
	_ = mustExp(alex.ID, map[string]any{
		"payee":           "Oct Tagged Only",
		"expense_date":    "2026-10-15",
		"amount_minor":    2500,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
		"tags":            []string{"autumn"},
	})
	// Month where Alex only has tagged, Sam has untagged (2026-09).
	_ = mustExp(alex.ID, map[string]any{
		"payee":           "Sep Alex Tagged",
		"expense_date":    "2026-09-03",
		"amount_minor":    1000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "personal",
		"category":        "Dining",
		"tags":            []string{"sep-tag"},
	})
	_ = mustExp(sam.ID, map[string]any{
		"payee":           "Sep Sam Untagged",
		"expense_date":    "2026-09-04",
		"amount_minor":    1200,
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
		"category":        "Shopping",
	})

	// 1. Unfiltered 2026-12 summary: available_tags has only real tags; by_tag ends with untagged bucket.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var allSum SpendingSummaryDTO
	if err := json.Unmarshal(body, &allSum); err != nil {
		t.Fatalf("decode allSum: %v", err)
	}
	if !allSum.HasUntagged {
		t.Fatalf("expected has_untagged=true, got false")
	}
	if allSum.ActiveUntagged {
		t.Fatalf("expected active_untagged=false when unfiltered")
	}
	if !slices.Equal(allSum.AvailableTags, []string{"no-tag", "weekly"}) {
		t.Fatalf("available_tags = %v, want [no-tag weekly]", allSum.AvailableTags)
	}
	if len(allSum.ByTag) != 3 {
		t.Fatalf("by_tag len = %d, want 3: %+v", len(allSum.ByTag), allSum.ByTag)
	}
	if allSum.ByTag[0].Tag != "no-tag" || allSum.ByTag[0].Untagged || allSum.ByTag[0].NetSpendMinor != 3000 {
		t.Fatalf("unexpected by_tag[0]: %+v", allSum.ByTag[0])
	}
	if allSum.ByTag[1].Tag != "weekly" || allSum.ByTag[1].Untagged || allSum.ByTag[1].NetSpendMinor != 4000 {
		t.Fatalf("unexpected by_tag[1]: %+v", allSum.ByTag[1])
	}
	untaggedRow := allSum.ByTag[2]
	if !untaggedRow.Untagged || untaggedRow.Tag != "No tag" || untaggedRow.GrossSpendMinor != 6500 || untaggedRow.ConfirmedRefundsMinor != 1800 || untaggedRow.NetSpendMinor != 4700 || untaggedRow.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected untagged by_tag[2]: %+v", untaggedRow)
	}

	// 2. Filtering ?untagged=true&include_items=true excludes real tags including "no-tag".
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&untagged=true&include_items=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET untagged spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var untSum SpendingSummaryDTO
	if err := json.Unmarshal(body, &untSum); err != nil {
		t.Fatalf("decode untSum: %v", err)
	}
	if !untSum.ActiveUntagged || untSum.ActiveTag != "" || !untSum.HasUntagged {
		t.Fatalf("unexpected filter flags on untSum: %+v", untSum)
	}
	if !slices.Equal(untSum.AvailableTags, []string{"no-tag", "weekly"}) {
		t.Fatalf("available_tags mutated while filtered: %v", untSum.AvailableTags)
	}
	if untSum.GrossSpendMinor != 6500 || untSum.ConfirmedRefundsMinor != 1800 || untSum.NetSpendMinor != 4700 || untSum.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected untagged totals: %+v", untSum)
	}
	if len(untSum.ByTag) != 1 || !untSum.ByTag[0].Untagged {
		t.Fatalf("expected only untagged row in by_tag, got %+v", untSum.ByTag)
	}
	if len(untSum.Items) != 5 {
		t.Fatalf("expected 5 untagged items (2 exp + 3 ref), got %d: %+v", len(untSum.Items), untSum.Items)
	}
	for _, it := range untSum.Items {
		if len(it.Tags) != 0 {
			t.Fatalf("found tagged item in untagged filter: %+v", it)
		}
	}

	// 3. Filtering ?tag=no-tag returns ONLY the real "no-tag" expense, NOT untagged items.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&tag=no-tag&include_items=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET tag=no-tag status=%d body=%s", resp.StatusCode, string(body))
	}
	var noTagReal SpendingSummaryDTO
	if err := json.Unmarshal(body, &noTagReal); err != nil {
		t.Fatalf("decode noTagReal: %v", err)
	}
	if noTagReal.ActiveUntagged || noTagReal.ActiveTag != "no-tag" || !noTagReal.HasUntagged {
		t.Fatalf("unexpected no-tag flags: %+v", noTagReal)
	}
	if noTagReal.GrossSpendMinor != 3000 || noTagReal.NetSpendMinor != 3000 || len(noTagReal.Items) != 1 || noTagReal.Items[0].Payee != "No Tag Cafe" {
		t.Fatalf("real tag no-tag collided with untagged: %+v", noTagReal)
	}

	// 4. Combining category + untagged=true intersects cleanly.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&category=Groceries&untagged=true&include_items=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET category+untagged status=%d body=%s", resp.StatusCode, string(body))
	}
	var grocUnt SpendingSummaryDTO
	_ = json.Unmarshal(body, &grocUnt)
	if grocUnt.GrossSpendMinor != 5000 || grocUnt.ConfirmedRefundsMinor != 1000 || grocUnt.NetSpendMinor != 4000 || grocUnt.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected Groceries+untagged totals: %+v", grocUnt)
	}

	// 5. Combinable OR union: tag + untagged=true returns 200 on both spending and trends.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&tag=weekly&untagged=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET tag=weekly+untagged status=%d body=%s", resp.StatusCode, string(body))
	}
	var wkUnt SpendingSummaryDTO
	_ = json.Unmarshal(body, &wkUnt)
	if !wkUnt.ActiveUntagged || wkUnt.ActiveTag != "weekly" || !slices.Equal(wkUnt.ActiveTags, []string{"weekly"}) || wkUnt.NetSpendMinor != 8700 {
		t.Fatalf("unexpected weekly+untagged summary: %+v", wkUnt)
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&tag=no-tag&untagged=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET tag=no-tag+untagged status=%d body=%s", resp.StatusCode, string(body))
	}
	var ntUnt SpendingSummaryDTO
	_ = json.Unmarshal(body, &ntUnt)
	if !ntUnt.ActiveUntagged || ntUnt.NetSpendMinor != 7700 {
		t.Fatalf("unexpected no-tag+untagged summary: %+v", ntUnt)
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/trends?month=2026-12&months=2&tag=weekly&untagged=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET trends tag=weekly+untagged status=%d body=%s", resp.StatusCode, string(body))
	}
	var wkUntTrends SpendingTrendsDTO
	_ = json.Unmarshal(body, &wkUntTrends)
	if !wkUntTrends.ActiveUntagged || wkUntTrends.ActiveTag != "weekly" || !slices.Equal(wkUntTrends.ActiveTags, []string{"weekly"}) {
		t.Fatalf("unexpected weekly+untagged trends flags: %+v", wkUntTrends)
	}

	// 6. Spending trends with ?untagged=true returns only untagged monthly net spend.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/trends?month=2026-12&months=2&untagged=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET trends untagged status=%d body=%s", resp.StatusCode, string(body))
	}
	var untTrends SpendingTrendsDTO
	if err := json.Unmarshal(body, &untTrends); err != nil {
		t.Fatalf("decode untTrends: %v", err)
	}
	if !untTrends.ActiveUntagged || untTrends.ActiveTag != "" {
		t.Fatalf("unexpected trends flags: %+v", untTrends)
	}
	if len(untTrends.Points) != 2 || untTrends.Points[0].NetSpendMinor != 2000 || untTrends.Points[1].NetSpendMinor != 4700 {
		t.Fatalf("unexpected untagged trends points: %+v", untTrends.Points)
	}

	// 7. Tagged-only month has has_untagged=false and empty untagged filter result.
	_, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-10", nil)
	var octSum SpendingSummaryDTO
	_ = json.Unmarshal(body, &octSum)
	if octSum.HasUntagged || len(octSum.ByTag) != 1 || octSum.ByTag[0].Untagged {
		t.Fatalf("expected no untagged in Oct: %+v", octSum)
	}
	_, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-10&untagged=true", nil)
	var octUnt SpendingSummaryDTO
	_ = json.Unmarshal(body, &octUnt)
	if octUnt.NetSpendMinor != 0 || len(octUnt.ByTag) != 0 || octUnt.HasUntagged {
		t.Fatalf("expected zeros for untagged Oct: %+v", octUnt)
	}

	// 8. involved_only=true scopes has_untagged to caller involvement.
	_, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-09&involved_only=true", nil)
	var sepInv SpendingSummaryDTO
	_ = json.Unmarshal(body, &sepInv)
	if sepInv.HasUntagged || len(sepInv.ByTag) != 1 || sepInv.ByTag[0].Tag != "sep-tag" {
		t.Fatalf("expected Alex Sep involved to have no untagged: %+v", sepInv)
	}
}
