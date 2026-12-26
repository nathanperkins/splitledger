package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func setupItemCatAPITestDB(t *testing.T) (*httptest.Server, *auth.SessionManager, *sqlc.Queries, func(string, ...any), sqlc.User, sqlc.User, sqlc.User, string) {
	t.Helper()
	ctx := context.Background()
	sqlDB := openTestDB(t)
	q := sqlc.New(sqlDB)
	sessions, err := auth.NewSessionManager([]byte("item-cat-api-test-secret-32byte!"), false)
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
	t.Cleanup(ts.Close)

	now := db.NowRFC3339()
	createUser := func(id, email, name string) sqlc.User {
		u, err := q.CreateUser(ctx, sqlc.CreateUserParams{
			ID: id, Email: email, Name: name, CreatedAt: now,
		})
		if err != nil {
			t.Fatalf("create user %s: %v", name, err)
		}
		return u
	}
	alex := createUser("u-alex", "alex@example.com", "Alex")
	sam := createUser("u-sam", "sam@example.com", "Sam")
	eve := createUser("u-eve", "eve@example.com", "Eve")

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Costco Crew",
		"member_ids":     []string{sam.ID, eve.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("unmarshal group: %v", err)
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+grp.ID, map[string]any{
		"categories": []string{"Groceries", "Gaming", "Household", "Other"},
		"category_icons": map[string]string{
			"Groceries": "🛒",
			"Gaming":    "🎮",
			"Household": "🏠",
			"Other":     "💸",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("configure group categories status=%d body=%s", resp.StatusCode, string(body))
	}
	execSQL := func(query string, args ...any) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("execSQL(%q): %v", query, err)
		}
	}
	return ts, sessions, q, execSQL, alex, sam, eve, grp.ID
}

func sliceMap(slices []ExpenseCategorySliceDTO) map[string]int64 {
	m := make(map[string]int64, len(slices))
	for _, s := range slices {
		m[s.Category] = s.AmountMinor
	}
	return m
}

func assertSpendingConserved(t *testing.T, s SpendingSummaryDTO) {
	t.Helper()
	var gross, confirmed, net, pending int64
	for _, c := range s.ByCategory {
		gross += c.GrossSpendMinor
		confirmed += c.ConfirmedRefundsMinor
		net += c.NetSpendMinor
		pending += c.PendingRefundsMinor
		if c.GrossSpendMinor-c.ConfirmedRefundsMinor != c.NetSpendMinor {
			t.Fatalf("category %q net mismatch: gross=%d confirmed=%d net=%d", c.Category, c.GrossSpendMinor, c.ConfirmedRefundsMinor, c.NetSpendMinor)
		}
	}
	if gross != s.GrossSpendMinor || confirmed != s.ConfirmedRefundsMinor || net != s.NetSpendMinor || pending != s.PendingRefundsMinor {
		t.Fatalf("spending category rollup mismatch: sum=(gross=%d conf=%d net=%d pend=%d) total=(gross=%d conf=%d net=%d pend=%d)",
			gross, confirmed, net, pending, s.GrossSpendMinor, s.ConfirmedRefundsMinor, s.NetSpendMinor, s.PendingRefundsMinor)
	}
}

func TestItemCategoriesMixedReceiptAndAllInherit(t *testing.T) {
	ts, sessions, _, _, alex, sam, _, gID := setupItemCatAPITestDB(t)

	// Mixed Costco itemized receipt: Groceries $80 (collapsed from case-insensitive "groceries"),
	// Gaming $25, tax $7.77, tip $2.23 -> total $115.00 (11500).
	// Largest-remainder tax+tip allocation (1000 cents across 8000:2500 = 16:5):
	// Groceries: 8000 + 762 = 8762, Gaming: 2500 + 238 = 2738 -> sum 11500.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gID+"/expenses", map[string]any{
		"payee":           "Costco",
		"description":     "Mixed Costco Run",
		"category":        "Groceries",
		"expense_date":    "2026-12-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"tax_minor":       777,
		"tip_minor":       223,
		"items": []map[string]any{
			{"name": "Bulk Produce", "amount_minor": 8000, "quantity": 1, "category": "groceries", "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"name": "Switch Controller", "amount_minor": 2500, "quantity": 1, "category": "Gaming", "assigned_user_ids": []string{sam.ID}},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create mixed receipt status=%d body=%s", resp.StatusCode, string(body))
	}
	var mixed ExpenseDetailDTO
	if err := json.Unmarshal(body, &mixed); err != nil {
		t.Fatalf("unmarshal mixed: %v", err)
	}
	if mixed.AmountMinor != 11500 {
		t.Fatalf("mixed amount_minor=%d, want 11500", mixed.AmountMinor)
	}
	// Parent-matching "groceries" collapsed to "".
	if mixed.Items[0].Category != "" {
		t.Fatalf("expected parent-matching item category collapsed to empty string, got %q", mixed.Items[0].Category)
	}
	if mixed.Items[1].Category != "Gaming" {
		t.Fatalf("expected Gaming item category, got %q", mixed.Items[1].Category)
	}
	gotSlices := sliceMap(mixed.CategoryBreakdown)
	if len(gotSlices) != 2 || gotSlices["Groceries"] != 8762 || gotSlices["Gaming"] != 2738 {
		t.Fatalf("mixed category_breakdown=%+v, want {Groceries:8762 Gaming:2738}", gotSlices)
	}

	// Single-category itemized expense where all items inherit parent -> no category_breakdown emitted.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gID+"/expenses", map[string]any{
		"payee":           "Trader Joe's",
		"description":     "Pure Groceries",
		"category":        "Groceries",
		"expense_date":    "2026-12-11",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Apples", "amount_minor": 500, "quantity": 1, "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"name": "Pasta", "amount_minor": 1000, "quantity": 1, "category": "", "assigned_user_ids": []string{alex.ID, sam.ID}},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create pure groceries status=%d body=%s", resp.StatusCode, string(body))
	}
	var pure ExpenseDetailDTO
	_ = json.Unmarshal(body, &pure)
	if len(pure.CategoryBreakdown) != 0 {
		t.Fatalf("expected empty category_breakdown for single-category itemized expense, got %+v", pure.CategoryBreakdown)
	}

	// Spending summary must NOT double-count parent total: Gross = 11500 + 1500 = 13000.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gID+"/spending?month=2026-12", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var sp SpendingSummaryDTO
	_ = json.Unmarshal(body, &sp)
	if sp.GrossSpendMinor != 13000 {
		t.Fatalf("spending gross=%d, want 13000 (no double counting)", sp.GrossSpendMinor)
	}
	assertSpendingConserved(t, sp)
	catTotals := make(map[string]int64)
	for _, c := range sp.ByCategory {
		catTotals[c.Category] = c.GrossSpendMinor
	}
	if catTotals["Groceries"] != 8762+1500 || catTotals["Gaming"] != 2738 {
		t.Fatalf("unexpected spending by_category=%+v", catTotals)
	}
}

func TestItemCategoriesAllModesEnforcementAndLegacyFallback(t *testing.T) {
	ts, sessions, _, execSQL, alex, sam, _, gID := setupItemCatAPITestDB(t)

	// 1. Non-itemized expenses with mismatched items + tax + tip != amount_minor -> 422.
	for _, tc := range []struct {
		name  string
		extra map[string]any
	}{
		{"equal", map[string]any{"split_mode": "equal", "participants": []string{alex.ID, sam.ID}}},
		{"percent", map[string]any{"split_mode": "percent", "percents": map[string]float64{alex.ID: 50, sam.ID: 50}}},
		{"shares", map[string]any{"split_mode": "shares", "shares": map[string]float64{alex.ID: 1, sam.ID: 1}}},
	} {
		payload := map[string]any{
			"payee":           "Target",
			"description":     "Mismatch " + tc.name,
			"category":        "Household",
			"expense_date":    "2026-12-10",
			"amount_minor":    5000,
			"tax_minor":       400,
			"tip_minor":       100,
			"paid_by_user_id": alex.ID,
			"items": []map[string]any{
				{"name": "Soap", "amount_minor": 4000, "quantity": 1},
			},
		}
		for k, v := range tc.extra {
			payload[k] = v
		}
		resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gID+"/expenses", payload)
		if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(body), "line items + tax + tip") {
			t.Fatalf("%s mismatch status=%d want 422, body=%s", tc.name, resp.StatusCode, string(body))
		}
	}

	// 2. Non-itemized equal expense with reconciling items (4000 + 500 tax = 4500) succeeds & splits categories.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gID+"/expenses", map[string]any{
		"payee":           "Target",
		"description":     "Reconciled Equal",
		"category":        "Household",
		"expense_date":    "2026-12-10",
		"amount_minor":    4500,
		"tax_minor":       500,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"items": []map[string]any{
			{"name": "Detergent", "amount_minor": 3000, "quantity": 1},
			{"name": "Game Pass", "amount_minor": 1000, "quantity": 1, "category": "Gaming"},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create reconciled equal status=%d body=%s", resp.StatusCode, string(body))
	}
	var eqExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &eqExp)
	eqSlices := sliceMap(eqExp.CategoryBreakdown)
	if eqSlices["Household"] != 3375 || eqSlices["Gaming"] != 1125 {
		t.Fatalf("reconciled equal breakdown=%+v, want {Household:3375 Gaming:1125}", eqSlices)
	}

	// 3. PATCH changing amount_minor/tax_minor/tip_minor out of sync -> 422.
	for _, patch := range []map[string]any{
		{"amount_minor": 4600},
		{"tax_minor": 600},
		{"tip_minor": 100},
	} {
		resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gID+"/expenses/"+eqExp.ID, patch)
		if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(body), "line items + tax + tip") {
			t.Fatalf("PATCH %v mismatch status=%d want 422, body=%s", patch, resp.StatusCode, string(body))
		}
	}
	// Unrelated metadata PATCH stays allowed.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gID+"/expenses/"+eqExp.ID, map[string]any{
		"description": "Reconciled Equal Updated",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unrelated PATCH status=%d body=%s", resp.StatusCode, string(body))
	}
	// Clearing items: [] while changing amount_minor succeeds.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gID+"/expenses/"+eqExp.ID, map[string]any{
		"amount_minor": 4600,
		"items":        []map[string]any{},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear items + change amount PATCH status=%d body=%s", resp.StatusCode, string(body))
	}

	// 4. Legacy DB row with unreconciled items falls back to parent category and logs WARN.
	execSQL(`DELETE FROM expense_splits WHERE expense_id = ?`, eqExp.ID)
	execSQL(`DELETE FROM expenses WHERE id = ?`, eqExp.ID)
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gID+"/expenses", map[string]any{
		"payee":           "OldStore",
		"description":     "Legacy Mismatch",
		"category":        "Groceries",
		"expense_date":    "2026-12-12",
		"amount_minor":    4000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create legacy base expense status=%d body=%s", resp.StatusCode, string(body))
	}
	var legacyExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &legacyExp)
	execSQL(`INSERT INTO expense_items (id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, category)
		VALUES (?, ?, ?, ?, ?, '[]', ?)`,
		"legacy-item-1", legacyExp.ID, "Old Item", 5000, 1, "Gaming")

	var logBuf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gID+"/spending?month=2026-12", nil)
	log.SetOutput(prevOut)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("legacy spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var sp SpendingSummaryDTO
	_ = json.Unmarshal(body, &sp)
	assertSpendingConserved(t, sp)
	if len(sp.ByCategory) != 1 || sp.ByCategory[0].Category != "Groceries" || sp.ByCategory[0].GrossSpendMinor != 4000 {
		t.Fatalf("expected legacy fallback strictly to parent Groceries=4000, got %+v", sp.ByCategory)
	}
	logStr := logBuf.String()
	for _, want := range []string{"WARN legacy expense items total mismatch", gID, legacyExp.ID, "5000", "4000"} {
		if !strings.Contains(logStr, want) {
			t.Fatalf("expected warning log to contain %q, got:\n%s", want, logStr)
		}
	}
}

func TestItemCategoriesRefundsInvolvedOnlySettlementAndTrends(t *testing.T) {
	ts, sessions, _, _, alex, sam, eve, gID := setupItemCatAPITestDB(t)

	// Mixed Costco receipt: Groceries $80 (Alex only), Gaming $20 (Sam only), tax $10 -> total $110.
	// Slices: Groceries = 8000 + 800 = 8800, Gaming = 2000 + 200 = 2200.
	// Eve is completely uninvolved.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gID+"/expenses", map[string]any{
		"payee":           "Costco",
		"description":     "Mixed Receipt Refund Flow",
		"category":        "Groceries",
		"expense_date":    "2026-12-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"tax_minor":       1000,
		"items": []map[string]any{
			{"name": "Steaks", "amount_minor": 8000, "quantity": 1, "assigned_user_ids": []string{alex.ID}},
			{"name": "Game Cartridge", "amount_minor": 2000, "quantity": 1, "category": "Gaming", "assigned_user_ids": []string{sam.ID}},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create mixed status=%d body=%s", resp.StatusCode, string(body))
	}
	var mixed ExpenseDetailDTO
	_ = json.Unmarshal(body, &mixed)
	gamingItemID := mixed.Items[1].ID

	// 1. Itemized confirmed refund targeting Gaming item ($20 + $2 tax = $22).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gID+"/expenses/"+mixed.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-12",
		"mode":        "items",
		"status":      "confirmed",
		"items":       []map[string]any{{"expense_item_id": gamingItemID, "quantity": 1}},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create gaming item refund status=%d body=%s", resp.StatusCode, string(body))
	}

	// 2. Non-itemized proportional pending refund ($10.00 -> allocates 80/20 = Groceries $8.00, Gaming $2.00).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gID+"/expenses/"+mixed.ID+"/refunds", map[string]any{
		"refund_date":  "2026-12-13",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 1000,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create pending proportional refund status=%d body=%s", resp.StatusCode, string(body))
	}

	// 3. Spending (whole group): Groceries gross 8800 / confirmed 0 / pending 800; Gaming gross 2200 / confirmed 2200 / pending 200.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gID+"/spending?month=2026-12", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var sp SpendingSummaryDTO
	_ = json.Unmarshal(body, &sp)
	assertSpendingConserved(t, sp)
	byCat := make(map[string]CategorySpendingDTO)
	for _, c := range sp.ByCategory {
		byCat[c.Category] = c
	}
	if byCat["Groceries"].GrossSpendMinor != 8800 || byCat["Groceries"].ConfirmedRefundsMinor != 0 || byCat["Groceries"].PendingRefundsMinor != 800 {
		t.Fatalf("unexpected Groceries rollup: %+v", byCat["Groceries"])
	}
	if byCat["Gaming"].GrossSpendMinor != 2200 || byCat["Gaming"].ConfirmedRefundsMinor != 2200 || byCat["Gaming"].PendingRefundsMinor != 200 {
		t.Fatalf("unexpected Gaming rollup: %+v", byCat["Gaming"])
	}

	// 4. involved_only=true: Sam is assigned to Gaming item -> sees full expense slices summing to 11000.
	resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodGet, "/api/groups/"+gID+"/spending?month=2026-12&involved_only=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sam involved_only spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var samSP SpendingSummaryDTO
	_ = json.Unmarshal(body, &samSP)
	if samSP.GrossSpendMinor != 11000 {
		t.Fatalf("sam involved_only gross=%d, want 11000", samSP.GrossSpendMinor)
	}
	assertSpendingConserved(t, samSP)
	samByCat := make(map[string]int64)
	for _, c := range samSP.ByCategory {
		samByCat[c.Category] = c.GrossSpendMinor
	}
	if samByCat["Groceries"] != 8800 || samByCat["Gaming"] != 2200 {
		t.Fatalf("sam involved_only by_category=%+v, want {Groceries:8800 Gaming:2200}", samByCat)
	}

	// Eve is completely uninvolved -> sees $0.
	resp, body = doRefundReq(t, ts, sessions, eve.ID, http.MethodGet, "/api/groups/"+gID+"/spending?month=2026-12&involved_only=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("eve involved_only spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var eveSP SpendingSummaryDTO
	_ = json.Unmarshal(body, &eveSP)
	if eveSP.GrossSpendMinor != 0 || len(eveSP.ByCategory) != 0 {
		t.Fatalf("eve involved_only should be empty, got gross=%d cats=%+v", eveSP.GrossSpendMinor, eveSP.ByCategory)
	}

	// 5. Spending category filter for Gaming returns mixed expense (2200) and pending proportional refund (200).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gID+"/spending?month=2026-12&category=Gaming&include_items=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("gaming spending filter status=%d body=%s", resp.StatusCode, string(body))
	}
	var gamingSP SpendingSummaryDTO
	_ = json.Unmarshal(body, &gamingSP)
	var foundMixedExpense, foundPendingRef bool
	for _, it := range gamingSP.Items {
		if it.Kind == "expense" && it.ID == mixed.ID {
			foundMixedExpense = true
			if it.FilteredCategoryMinor != 2200 || len(it.CategoryBreakdown) != 2 {
				t.Fatalf("gaming filtered mixed item unexpected: filtered=%d breakdown=%+v", it.FilteredCategoryMinor, it.CategoryBreakdown)
			}
		}
		if it.Kind == "refund" && it.RefundStatus == "pending" {
			foundPendingRef = true
			if it.FilteredCategoryMinor != 200 || len(it.CategoryBreakdown) != 2 {
				t.Fatalf("gaming filtered pending refund unexpected: filtered=%d breakdown=%+v", it.FilteredCategoryMinor, it.CategoryBreakdown)
			}
		}
	}
	if !foundMixedExpense || !foundPendingRef {
		t.Fatalf("expected mixed expense and pending refund in Gaming spending filter, items=%+v", gamingSP.Items)
	}

	// 6. Ledger category filter for Gaming returns mixed expense with category_breakdown.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gID+"/ledger?category=Gaming", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("gaming ledger filter status=%d body=%s", resp.StatusCode, string(body))
	}
	var led LedgerResponse
	_ = json.Unmarshal(body, &led)
	var foundInLedger bool
	for _, oe := range led.OpenExpenses {
		if oe.ID == mixed.ID {
			foundInLedger = true
			if len(oe.CategoryBreakdown) != 2 {
				t.Fatalf("expected category_breakdown on ledger open expense, got %+v", oe.CategoryBreakdown)
			}
		}
	}
	if !foundInLedger {
		t.Fatalf("expected mixed expense in Gaming ledger filter, open=%+v", led.OpenExpenses)
	}

	// 7. Spending trends filtered by Gaming reports exact Gaming slice (2200 gross, 2200 confirmed refund, 0 net, 200 pending).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gID+"/spending/trends?month=2026-12&months=3&category=Gaming", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("spending trends status=%d body=%s", resp.StatusCode, string(body))
	}
	var trends SpendingTrendsDTO
	_ = json.Unmarshal(body, &trends)
	var sawGamingTrend bool
	for _, p := range trends.Points {
		if p.Month == "2026-12" && p.GrossSpendMinor == 2200 && p.ConfirmedRefundsMinor == 2200 && p.PendingRefundsMinor == 200 {
			sawGamingTrend = true
		}
	}
	if !sawGamingTrend {
		t.Fatalf("expected Gaming (gross=2200, conf=2200, pend=200) in 2026-12 spending trends, got %+v", trends.Points)
	}

	// 8. Settlement checkpoint detail rolls up mixed expense and confirmed refund cleanly.
	// Add a $20 equal expense so Sam owes Alex $10.00 (since Gaming refund netted the mixed receipt to $0).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gID+"/expenses", map[string]any{
		"payee":           "Corner Market",
		"description":     "Extra Groceries",
		"category":        "Groceries",
		"expense_date":    "2026-12-14",
		"amount_minor":    2000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create extra groceries status=%d body=%s", resp.StatusCode, string(body))
	}
	resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodPost, "/api/groups/"+gID+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 1000,
		"method":       "venmo",
		"settled_date": "2026-12-20",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create settlement status=%d body=%s", resp.StatusCode, string(body))
	}
	var settleResp struct {
		NewCheckpoints []UserCheckpointDTO `json:"new_checkpoints"`
	}
	_ = json.Unmarshal(body, &settleResp)
	var cpID string
	for _, cp := range settleResp.NewCheckpoints {
		if cp.UserID == alex.ID {
			cpID = cp.ID
		}
	}
	if cpID == "" {
		t.Fatalf("expected Alex checkpoint after settlement, got %+v", settleResp.NewCheckpoints)
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gID+"/settlements/checkpoints/"+cpID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("checkpoint detail status=%d body=%s", resp.StatusCode, string(body))
	}
	var cpDetail SettlementCheckpointDetailResponse
	_ = json.Unmarshal(body, &cpDetail)
	var foundMixedCP bool
	for _, ce := range cpDetail.Expenses {
		if ce.ExpenseID == mixed.ID && len(ce.CategoryBreakdown) == 2 {
			foundMixedCP = true
		}
	}
	if !foundMixedCP {
		t.Fatalf("expected mixed expense category_breakdown on checkpoint detail, got %+v", cpDetail.Expenses)
	}
	var cpGross, cpConf, cpNet int64
	for _, c := range cpDetail.Spending.ByCategory {
		cpGross += c.GrossSpendMinor
		cpConf += c.ConfirmedRefundsMinor
		cpNet += c.NetSpendMinor
	}
	if cpGross != cpDetail.Spending.GrossSpendMinor || cpConf != cpDetail.Spending.ConfirmedRefundsMinor || cpNet != cpDetail.Spending.NetSpendMinor {
		t.Fatalf("checkpoint spending category rollup mismatch: cats=%+v total=(%d,%d,%d)",
			cpDetail.Spending.ByCategory, cpDetail.Spending.GrossSpendMinor, cpDetail.Spending.ConfirmedRefundsMinor, cpDetail.Spending.NetSpendMinor)
	}
}

func TestItemCategoriesArchivedOverridePreserved(t *testing.T) {
	ts, sessions, _, _, alex, sam, _, gID := setupItemCatAPITestDB(t)

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gID+"/expenses", map[string]any{
		"payee":           "Costco",
		"description":     "Archive Test",
		"category":        "Groceries",
		"expense_date":    "2026-12-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Food", "amount_minor": 2000, "quantity": 1, "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"name": "Controller", "amount_minor": 3000, "quantity": 1, "category": "Gaming", "assigned_user_ids": []string{sam.ID}},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create expense status=%d body=%s", resp.StatusCode, string(body))
	}
	var exp ExpenseDetailDTO
	_ = json.Unmarshal(body, &exp)

	// Remove "Gaming" from group categories.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gID, map[string]any{
		"categories": []string{"Groceries", "Household", "Other"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update group categories status=%d body=%s", resp.StatusCode, string(body))
	}

	// Unrelated PATCH preserves archived item override.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gID+"/expenses/"+exp.ID, map[string]any{
		"description": "Archive Test Updated",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unrelated PATCH status=%d body=%s", resp.StatusCode, string(body))
	}
	var after1 ExpenseDetailDTO
	_ = json.Unmarshal(body, &after1)
	if after1.Items[1].Category != "Gaming" {
		t.Fatalf("expected archived item category Gaming preserved on unrelated PATCH, got %q", after1.Items[1].Category)
	}

	// Resending the unchanged item with archived "Gaming" succeeds.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gID+"/expenses/"+exp.ID, map[string]any{
		"items": []map[string]any{
			{"id": exp.Items[0].ID, "name": "Food", "amount_minor": 2000, "quantity": 1, "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"id": exp.Items[1].ID, "name": "Controller", "amount_minor": 3000, "quantity": 1, "category": "Gaming", "assigned_user_ids": []string{sam.ID}},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unchanged archived item PATCH status=%d body=%s", resp.StatusCode, string(body))
	}

	// Changing item category to an unknown category is rejected with 422.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gID+"/expenses/"+exp.ID, map[string]any{
		"items": []map[string]any{
			{"id": exp.Items[0].ID, "name": "Food", "amount_minor": 2000, "quantity": 1, "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"id": exp.Items[1].ID, "name": "Controller", "amount_minor": 3000, "quantity": 1, "category": "NonExistent", "assigned_user_ids": []string{sam.ID}},
		},
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("unknown item category PATCH status=%d want 422, body=%s", resp.StatusCode, string(body))
	}

	// Changing parent category to match an active item override ("Household") collapses the override to "".
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gID+"/expenses/"+exp.ID, map[string]any{
		"category": "Household",
		"items": []map[string]any{
			{"id": exp.Items[0].ID, "name": "Food", "amount_minor": 2000, "quantity": 1, "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"id": exp.Items[1].ID, "name": "Controller", "amount_minor": 3000, "quantity": 1, "category": "Household", "assigned_user_ids": []string{sam.ID}},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("collapse parent-matching item PATCH status=%d body=%s", resp.StatusCode, string(body))
	}
	var collapsed ExpenseDetailDTO
	_ = json.Unmarshal(body, &collapsed)
	if collapsed.Items[1].Category != "" {
		t.Fatalf("expected item category collapsed to empty string when matching new parent, got %q", collapsed.Items[1].Category)
	}
}

func TestMCPItemCategoriesRoundTrip(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Mixed MCP Group", "USD", []string{h.sam.ID})
	today := time.Now().UTC().Format("2006-01-02")

	// Set allowed categories on group.
	req, _ := http.NewRequest(http.MethodPatch, testMCPPublicURL+"/api/groups/"+groupID, bytes.NewBufferString(`{"categories":["Groceries","Gaming","Household","Other"],"category_icons":{"Groceries":"🛒","Gaming":"🎮","Household":"🏠","Other":"💸"}}`))
	req.Header.Set("Content-Type", "application/json")
	tok, _ := h.sessions.Sign(h.alex.ID)
	req.AddCookie(h.sessions.BuildCookie(tok))
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch group categories status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 1. add_expenses with mixed item categories.
	addRes, addBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":       "Costco",
			"description": "MCP Mixed Run",
			"category":    "Groceries",
			"date":        today,
			"paid_by":     "Alex",
			"split_mode":  "itemized",
			"tax":         "10.00",
			"items": []map[string]any{
				{"name": "Milk & Eggs", "amount": "80.00", "quantity": 1, "assigned_to": []string{"Alex", "Sam"}},
				{"name": "Headset", "amount": "20.00", "quantity": 1, "category": "Gaming", "assigned_to": []string{"Sam"}},
			},
		}},
	})
	if addRes.IsError {
		t.Fatalf("add_expenses failed: %+v", addBody)
	}
	r0 := addBody["results"].([]any)[0].(map[string]any)
	expMap := r0["expense"].(map[string]any)
	expID := expMap["id"].(string)
	bd, ok := expMap["category_breakdown"].([]any)
	if !ok || len(bd) != 2 {
		t.Fatalf("expected 2-entry category_breakdown on add_expenses, got %+v", expMap["category_breakdown"])
	}

	// 2. get_expense_detail returns per-item category and category_breakdown.
	detRes, detBody := h.callTool(t, h.alexToken, "get_expense_detail", map[string]any{
		"group_id":   groupID,
		"expense_id": expID,
	})
	if detRes.IsError {
		t.Fatalf("get_expense_detail failed: %+v", detBody)
	}
	items := detBody["items"].([]any)
	if len(items) != 2 || items[1].(map[string]any)["category"] != "Gaming" {
		t.Fatalf("expected Gaming category on second item in get_expense_detail, got %+v", items)
	}
	if _, ok := detBody["category_breakdown"].([]any); !ok {
		t.Fatalf("expected category_breakdown in get_expense_detail, got %+v", detBody)
	}

	// Add an itemized confirmed refund targeting ONLY the Gaming item ($20 + $2 tax = $22).
	headsetID := items[1].(map[string]any)["id"].(string)
	refReq, _ := http.NewRequest(http.MethodPost, testMCPPublicURL+"/api/groups/"+groupID+"/expenses/"+expID+"/refunds", bytes.NewBufferString(`{"refund_date":"`+today+`","mode":"items","status":"confirmed","items":[{"expense_item_id":"`+headsetID+`","quantity":1}]}`))
	refReq.Header.Set("Content-Type", "application/json")
	refReq.AddCookie(h.sessions.BuildCookie(tok))
	refRec := httptest.NewRecorder()
	h.router.ServeHTTP(refRec, refReq)
	if refRec.Code != http.StatusCreated {
		t.Fatalf("create gaming item refund status=%d body=%s", refRec.Code, refRec.Body.String())
	}

	// 3. search_expenses filtered by Gaming finds mixed expense AND Gaming-only refund, narrowing summary strictly to Gaming slices!
	srchRes, srchBody := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id": groupID,
		"category": "Gaming",
	})
	if srchRes.IsError {
		t.Fatalf("search_expenses failed: %+v", srchBody)
	}
	srchItems := srchBody["items"].([]any)
	if len(srchItems) != 2 {
		t.Fatalf("expected 2 Gaming search hits (expense + itemized refund), got %+v", srchItems)
	}
	for _, rawIt := range srchItems {
		itMap := rawIt.(map[string]any)
		if itMap["item_type"] == "refund" {
			refBD, ok := itMap["category_breakdown"].([]any)
			if !ok || len(refBD) != 1 || refBD[0].(map[string]any)["category"] != "Gaming" {
				t.Fatalf("expected single Gaming category_breakdown slice on itemized refund, got %+v", itMap["category_breakdown"])
			}
		}
		if itMap["item_type"] == "expense" {
			if _, ok := itMap["category_breakdown"].([]any); !ok {
				t.Fatalf("expected category_breakdown on search expense, got %+v", itMap)
			}
		}
	}
	summary := srchBody["summary"].(map[string]any)
	if summary["gross_total"] != "$22.00" || summary["refunds_total"] != "$22.00" || summary["net_total"] != "$0.00" {
		t.Fatalf("expected filtered Gaming summary ($22.00 gross, $22.00 refund, $0.00 net), got %+v", summary)
	}
	sumCats := summary["by_category"].([]any)
	if len(sumCats) != 1 || sumCats[0].(map[string]any)["category"] != "Gaming" || int64(sumCats[0].(map[string]any)["total_minor"].(float64)) != 0 {
		t.Fatalf("expected single Gaming by_category=0 in filtered summary, got %+v", sumCats)
	}

	// 4. update_expenses changes item category to Household.
	milkID := items[0].(map[string]any)["id"].(string)
	updRes, updBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id": expID,
			"items": []map[string]any{
				{"id": milkID, "name": "Milk & Eggs", "amount": "80.00", "quantity": 1, "assigned_to": []string{"Alex", "Sam"}},
				{"id": headsetID, "name": "Headset", "amount": "20.00", "quantity": 1, "category": "Household", "assigned_to": []string{"Sam"}},
			},
		}},
	})
	if updRes.IsError {
		t.Fatalf("update_expenses failed: %+v", updBody)
	}
	u0 := updBody["results"].([]any)[0].(map[string]any)
	uExp := u0["expense"].(map[string]any)
	uItems := uExp["items"].([]any)
	if uItems[1].(map[string]any)["category"] != "Household" {
		t.Fatalf("expected updated item category Household, got %+v", uItems[1])
	}

	// 5. update_expenses omitting category preserves existing Household override.
	updOmitRes, updOmitBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id": expID,
			"items": []map[string]any{
				{"id": milkID, "name": "Milk & Eggs", "amount": "80.00", "quantity": 1, "assigned_to": []string{"Alex", "Sam"}},
				{"id": headsetID, "name": "Headset Pro", "amount": "20.00", "quantity": 1, "assigned_to": []string{"Sam"}},
			},
		}},
	})
	if updOmitRes.IsError {
		t.Fatalf("update_expenses omit category failed: %+v", updOmitBody)
	}
	uoItems := updOmitBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)["items"].([]any)
	if uoItems[1].(map[string]any)["category"] != "Household" {
		t.Fatalf("expected omitted category to preserve Household, got %+v", uoItems[1])
	}

	// 6. update_expenses with explicit empty string "" clears override back to inherit parent.
	updClearRes, updClearBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id": expID,
			"items": []map[string]any{
				{"id": milkID, "name": "Milk & Eggs", "amount": "80.00", "quantity": 1, "assigned_to": []string{"Alex", "Sam"}},
				{"id": headsetID, "name": "Headset Pro", "amount": "20.00", "quantity": 1, "category": "", "assigned_to": []string{"Sam"}},
			},
		}},
	})
	if updClearRes.IsError {
		t.Fatalf("update_expenses clear category failed: %+v", updClearBody)
	}
	ucItems := updClearBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)["items"].([]any)
	if catVal, exists := ucItems[1].(map[string]any)["category"]; exists && catVal != "" {
		t.Fatalf("expected explicit empty category to clear override, got %+v", ucItems[1])
	}
}
