package api_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
	"github.com/nathanperkins/splitledger/internal/storage"
)

func csvHeaderIndex(header []string) map[string]int {
	idx := make(map[string]int, len(header))
	for i, col := range header {
		idx[col] = i
	}
	return idx
}

func newFXTestHarness(t *testing.T, fxStatus int, fxHandler func(base, quote, date string) (string, string)) (*testHarness, *atomic.Int64, *httptest.Server) {
	t.Helper()
	ctx := context.Background()

	sqlDB, err := db.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	store, err := storage.NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	secret := []byte("0123456789abcdef0123456789abcdef")
	sessions, err := auth.NewSessionManager(secret, false)
	if err != nil {
		t.Fatalf("new session manager: %v", err)
	}

	queries := sqlc.New(sqlDB)
	now := db.NowRFC3339()

	alex, err := queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_alex", Email: "alex@example.com", Name: "Alex", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed alex: %v", err)
	}
	sam, err := queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_sam", Email: "sam@example.com", Name: "Sam", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed sam: %v", err)
	}
	jordan, err := queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_jordan", Email: "jordan@example.com", Name: "Jordan", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed jordan: %v", err)
	}

	var hits atomic.Int64
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)

		// Concurrency invariant check: outbound FX HTTP must NEVER execute while
		// holding SQLite's single-connection write transaction lock.
		pingCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		var one int
		if err := sqlDB.QueryRowContext(pingCtx, "SELECT 1").Scan(&one); err != nil {
			t.Errorf("SQLite lock contention during FX HTTP call: %v", err)
		}

		if fxStatus != 0 && fxStatus != http.StatusOK {
			w.WriteHeader(fxStatus)
			_, _ = w.Write([]byte(`{"error":"upstream failure"}`))
			return
		}
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v2/rate/"), "/")
		if len(parts) != 2 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		base, quote := parts[0], parts[1]
		reqDate := r.URL.Query().Get("date")
		rate, effDate := fxHandler(base, quote, reqDate)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"base":%q,"quote":%q,"date":%q,"rate":%s}`, base, quote, effDate, rate)
	}))
	t.Cleanup(provider.Close)

	fxSvc := fx.NewService(
		queries,
		fx.WithBaseURL(provider.URL),
		fx.WithNow(func() time.Time { return time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC) }),
	)

	r, _ := api.NewRouter(api.Deps{
		DB:        sqlDB,
		Queries:   queries,
		Sessions:  sessions,
		Storage:   store,
		FXService: fxSvc,
		Env:       "development",
		DevAuth:   true,
	})

	h := &testHarness{
		router:   r,
		db:       sqlDB,
		queries:  queries,
		sessions: sessions,
		store:    store,
		alex:     alex,
		sam:      sam,
		jordan:   jordan,
	}
	return h, &hits, provider
}

func TestGetFXRateEndpoint(t *testing.T) {
	h, hits, _ := newFXTestHarness(t, http.StatusOK, func(base, quote, date string) (string, string) {
		if base == "JPY" && quote == "USD" {
			return "0.006667", date
		}
		return "150", date
	})
	alexCookie := h.sessionCookie(t, h.alex.ID)

	// Unauthenticated -> 401.
	if rec := h.doJSON(t, http.MethodGet, "/api/fx/rate?base=JPY&quote=USD&date=2026-12-20", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth /api/fx/rate = %d, want 401", rec.Code)
	}

	// Same currency -> identity without hitting upstream.
	idRec := h.doJSON(t, http.MethodGet, "/api/fx/rate?base=JPY&quote=JPY&date=2026-12-20", nil, alexCookie)
	if idRec.Code != http.StatusOK {
		t.Fatalf("identity /api/fx/rate = %d (body=%s)", idRec.Code, idRec.Body.String())
	}
	var idResp api.FXRateResponse
	if err := json.NewDecoder(idRec.Body).Decode(&idResp); err != nil {
		t.Fatalf("decode identity: %v", err)
	}
	if idResp.Rate != "1" || idResp.Source != "identity" || hits.Load() != 0 {
		t.Fatalf("unexpected identity response %+v (hits=%d)", idResp, hits.Load())
	}

	// Validation errors including date bounds -> 422.
	for _, q := range []string{
		"base=EUR&quote=USD&date=2026-12-20",
		"base=JPY&quote=USD&date=not-a-date",
		"base=JPY&quote=USD&date=1999-01-03",
		"base=JPY&quote=USD&date=2099-01-01",
		"base=&quote=USD",
	} {
		if rec := h.doJSON(t, http.MethodGet, "/api/fx/rate?"+q, nil, alexCookie); rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("bad query %q = %d, want 422", q, rec.Code)
		}
	}

	// Cache miss then cache hit -> upstream hit only once.
	rec1 := h.doJSON(t, http.MethodGet, "/api/fx/rate?base=JPY&quote=USD&date=2026-12-20", nil, alexCookie)
	if rec1.Code != http.StatusOK {
		t.Fatalf("fx rate fetch = %d (body=%s)", rec1.Code, rec1.Body.String())
	}
	var resp1 api.FXRateResponse
	if err := json.NewDecoder(rec1.Body).Decode(&resp1); err != nil {
		t.Fatalf("decode resp1: %v", err)
	}
	if resp1.Base != "JPY" || resp1.Quote != "USD" || resp1.Rate != "0.006667" || resp1.Source != "frankfurter_v2" {
		t.Fatalf("unexpected resp1: %+v", resp1)
	}
	rec2 := h.doJSON(t, http.MethodGet, "/api/fx/rate?base=JPY&quote=USD&date=2026-12-20", nil, alexCookie)
	if rec2.Code != http.StatusOK || hits.Load() != 1 {
		t.Fatalf("expected cache hit (hits=%d), code=%d", hits.Load(), rec2.Code)
	}

	// Nil FXService returns 503 on cross-currency lookup.
	offline := newTestHarness(t, "development", true, auth.OAuthConfig{})
	offlineCookie := offline.sessionCookie(t, offline.alex.ID)
	if rec := offline.doJSON(t, http.MethodGet, "/api/fx/rate?base=JPY&quote=USD&date=2026-12-20", nil, offlineCookie); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline /api/fx/rate = %d, want 503", rec.Code)
	}

	// Upstream error returns sanitized 502.
	badH, _, _ := newFXTestHarness(t, http.StatusInternalServerError, nil)
	badRec := badH.doJSON(t, http.MethodGet, "/api/fx/rate?base=JPY&quote=USD&date=2026-12-20", nil, badH.sessionCookie(t, badH.alex.ID))
	if badRec.Code != http.StatusBadGateway {
		t.Fatalf("upstream 500 -> %d, want 502", badRec.Code)
	}
}

func TestGroupPrimaryCurrencyLifecycleAnd409Guard(t *testing.T) {
	h, _, _ := newFXTestHarness(t, http.StatusOK, func(base, quote, date string) (string, string) {
		return "150", date
	})
	ts := httptest.NewServer(h.router)
	defer ts.Close()
	alexCookie := h.sessionCookie(t, h.alex.ID)

	// Invalid currency -> 422.
	if rec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
		"name": "Bad", "currency": "EUR",
	}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("create group EUR = %d, want 422", rec.Code)
	}

	// Default USD, update to JPY before history succeeds.
	g := mustCreateGroup(t, h, "NoHistory", []string{"sam@example.com"}, true, h.alex.ID)
	if g.Currency != "USD" {
		t.Fatalf("default group currency = %q, want USD", g.Currency)
	}
	patchRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+g.ID, map[string]any{"currency": "JPY"}, alexCookie)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("update empty group currency = %d (body=%s)", patchRec.Code, patchRec.Body.String())
	}
	var updated api.GroupDetailDTO
	if err := json.NewDecoder(patchRec.Body).Decode(&updated); err != nil {
		t.Fatalf("decode updated group: %v", err)
	}
	if updated.Currency != "JPY" {
		t.Fatalf("updated group currency = %q, want JPY", updated.Currency)
	}

	// After expense exists -> 409.
	mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description": "Ramen", "expense_date": "2026-12-20", "amount_minor": 1500, "paid_by_user_id": h.alex.ID,
	})
	if rec := h.doJSON(t, http.MethodPatch, "/api/groups/"+g.ID, map[string]any{"currency": "USD"}, alexCookie); rec.Code != http.StatusConflict {
		t.Fatalf("change currency after expense = %d, want 409", rec.Code)
	}

	// After settlement exists -> 409.
	gSt := mustCreateGroup(t, h, "WithSettlement", []string{"sam@example.com"}, true, h.alex.ID)
	stRec := h.doJSON(t, http.MethodPost, "/api/groups/"+gSt.ID+"/settlements", map[string]any{
		"from_user_id": h.sam.ID, "to_user_id": h.alex.ID, "amount_minor": 500, "method": "cash", "settled_date": "2026-12-20",
	}, alexCookie)
	if stRec.Code != http.StatusCreated {
		t.Fatalf("create settlement = %d (body=%s)", stRec.Code, stRec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPatch, "/api/groups/"+gSt.ID, map[string]any{"currency": "JPY"}, alexCookie); rec.Code != http.StatusConflict {
		t.Fatalf("change currency after settlement = %d, want 409", rec.Code)
	}

	// After recurring rule exists -> 409.
	gRR := mustCreateGroup(t, h, "WithRecurring", []string{"sam@example.com"}, true, h.alex.ID)
	rrRec := h.doJSON(t, http.MethodPost, "/api/groups/"+gRR.ID+"/recurring", map[string]any{
		"description": "Rent", "amount_minor": 100000, "paid_by_user_id": h.alex.ID, "next_run_date": "2026-12-20",
	}, alexCookie)
	if rrRec.Code != http.StatusCreated {
		t.Fatalf("create recurring = %d (body=%s)", rrRec.Code, rrRec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPatch, "/api/groups/"+gRR.ID, map[string]any{"currency": "JPY"}, alexCookie); rec.Code != http.StatusConflict {
		t.Fatalf("change currency after recurring = %d, want 409", rec.Code)
	}

	// After an uncommitted import draft row targets the group -> 409.
	gDraft := mustCreateGroup(t, h, "WithDraft", []string{"sam@example.com"}, true, h.alex.ID)
	swBytes := []byte(`{
		"user": { "id": 10, "first_name": "Alex", "email": "alex@example.com" },
		"groups": [{ "id": 55, "name": "D", "members": [{ "id": 10, "first_name": "Alex", "email": "alex@example.com" }] }],
		"expenses": [{
			"id": 1, "group_id": 55, "description": "Coffee",
			"cost": "5.00", "currency_code": "USD", "date": "2026-12-10T12:00:00Z", "payment": false,
			"users": [{ "user_id": 10, "paid_share": "5.00", "owed_share": "5.00" }]
		}]
	}`)
	mappingJSON, err := json.Marshal(map[string]map[string]string{
		"10": {"action": "map", "user_id": h.alex.ID},
	})
	if err != nil {
		t.Fatalf("marshal mapping: %v", err)
	}
	pCode, pBody := postSplitwiseMultipartTest(t, ts.URL, fmt.Sprintf("/api/groups/%s/imports/splitwise/parse", gDraft.ID), alexCookie, "sw.json", swBytes, map[string]string{
		"splitwise_group_id":   "55",
		"member_mappings_json": string(mappingJSON),
	})
	if pCode != http.StatusCreated {
		t.Fatalf("parse draft = %d (body=%s)", pCode, string(pBody))
	}
	if rec := h.doJSON(t, http.MethodPatch, "/api/groups/"+gDraft.ID, map[string]any{"currency": "JPY"}, alexCookie); rec.Code != http.StatusConflict {
		t.Fatalf("change currency after import draft = %d, want 409", rec.Code)
	}
}

func TestExpensesSettlementsRefundsRecurringAndExportFX(t *testing.T) {
	h, _, _ := newFXTestHarness(t, http.StatusOK, func(base, quote, date string) (string, string) {
		if base == "JPY" && quote == "USD" {
			return "0.005", date
		}
		if base == "USD" && quote == "JPY" {
			return "150", date
		}
		return "1", date
	})
	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)

	if rec := h.doJSON(t, http.MethodPatch, "/api/auth/me", map[string]string{"venmo_handle": "alex-fx"}, alexCookie); rec.Code != http.StatusOK {
		t.Fatalf("set venmo handle = %d", rec.Code)
	}

	usdGroup := mustCreateGroup(t, h, "US Trip", []string{"sam@example.com"}, true, h.alex.ID)

	// 1. Create JPY expense inside USD group with auto FX fetch + foreign exact_minor splits.
	exp1 := mustCreateExpense(t, h, usdGroup.ID, h.alex.ID, map[string]any{
		"description":     "Tokyo Dinner",
		"expense_date":    "2026-12-20",
		"amount_minor":    1500,
		"currency":        "JPY",
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "exact",
		"exact_minor": map[string]int64{
			h.alex.ID: 1000,
			h.sam.ID:  500,
		},
	})
	if exp1.Currency != "USD" || exp1.AmountMinor != 750 {
		t.Fatalf("exp1 = %d %s, want 750 USD", exp1.AmountMinor, exp1.Currency)
	}
	if exp1.OriginalAmountMinor == nil || *exp1.OriginalAmountMinor != 1500 || exp1.OriginalCurrency != "JPY" || exp1.FXRate != "0.005" || exp1.FXSource != "frankfurter_v2" {
		t.Fatalf("exp1 FX metadata = %+v", exp1)
	}
	var splitSum int64
	for _, sp := range exp1.Splits {
		splitSum += sp.OwedMinor
	}
	if splitSum != 750 {
		t.Fatalf("exp1 split sum = %d, want 750", splitSum)
	}

	// 2. Manual rate override must NOT pollute shared fx_rates cache.
	expManual := mustCreateExpense(t, h, usdGroup.ID, h.alex.ID, map[string]any{
		"description":     "Card JPY",
		"expense_date":    "2026-12-19",
		"amount_minor":    1000,
		"currency":        "JPY",
		"fx_rate":         "0.007",
		"fx_rate_date":    "2026-12-18",
		"paid_by_user_id": h.alex.ID,
	})
	if expManual.AmountMinor != 700 || expManual.FXSource != "manual" || expManual.FXRate != "0.007" || expManual.FXRateDate != "2026-12-18" {
		t.Fatalf("expManual = %+v", expManual)
	}
	var cachedCount int
	if err := h.db.QueryRow(`SELECT COUNT(*) FROM fx_rates WHERE rate_date = '2026-12-19' AND source = 'manual'`).Scan(&cachedCount); err != nil || cachedCount != 0 {
		t.Fatalf("manual override polluted fx_rates cache: count=%d err=%v", cachedCount, err)
	}

	// Edit manual expense keeping canonical amount equal (700 cents = 1400 JPY @ 0.005) -> activity log records FX diff.
	fxDiffRec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", usdGroup.ID, expManual.ID), map[string]any{
		"currency":     "JPY",
		"amount_minor": 1400,
		"fx_rate":      "0.005",
		"fx_rate_date": "2026-12-19",
	}, alexCookie)
	if fxDiffRec.Code != http.StatusOK {
		t.Fatalf("fx-only patch = %d (body=%s)", fxDiffRec.Code, fxDiffRec.Body.String())
	}
	actUSDRec := h.doJSON(t, http.MethodGet, "/api/groups/"+usdGroup.ID+"/activity", nil, alexCookie)
	if actUSDRec.Code != http.StatusOK {
		t.Fatalf("usd activity = %d", actUSDRec.Code)
	}
	var actResp struct {
		Activities []api.ActivityLogDTO `json:"activities"`
	}
	if err := json.NewDecoder(actUSDRec.Body).Decode(&actResp); err != nil {
		t.Fatalf("decode usd activity: %v", err)
	}
	if len(actResp.Activities) == 0 || !strings.Contains(actResp.Activities[0].Summary, "[FX ¥1,400 @ 0.005]") ||
		!strings.Contains(actResp.Activities[0].BeforeJSON, `"original_amount_minor":1000`) ||
		!strings.Contains(actResp.Activities[0].AfterJSON, `"original_amount_minor":1400`) {
		t.Fatalf("expected FX diff in activity log, got: %+v", actResp.Activities)
	}

	// 3. Rejections: tiny amount rounding to 0, non-unit manual rate on same-currency, foreign itemized, Venmo JPY settlement.
	if rec := h.doJSON(t, http.MethodPost, "/api/groups/"+usdGroup.ID+"/expenses", map[string]any{
		"description": "Tiny", "expense_date": "2026-12-20", "amount_minor": 1, "currency": "JPY", "fx_rate": "0.001", "paid_by_user_id": h.alex.ID,
	}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("zero-rounding JPY expense = %d, want 422", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/groups/"+usdGroup.ID+"/expenses", map[string]any{
		"description": "BadManual", "expense_date": "2026-12-20", "amount_minor": 1000, "currency": "USD", "fx_rate": "1.2", "paid_by_user_id": h.alex.ID,
	}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("non-unit manual rate on same-currency = %d, want 422", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/groups/"+usdGroup.ID+"/expenses", map[string]any{
		"description": "ItemizedJPY", "expense_date": "2026-12-20", "amount_minor": 1000, "currency": "JPY", "paid_by_user_id": h.alex.ID, "split_mode": "itemized",
		"items": []map[string]any{{"name": "Tea", "amount_minor": 1000, "quantity": 1, "assigned_user_ids": []string{h.alex.ID}}},
	}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("foreign itemized expense = %d, want 422", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/groups/"+usdGroup.ID+"/settlements", map[string]any{
		"from_user_id": h.sam.ID, "to_user_id": h.alex.ID, "amount_minor": 500, "currency": "JPY", "method": "venmo", "settled_date": "2026-12-20",
	}, samCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("JPY venmo settlement in USD group = %d, want 422", rec.Code)
	}

	// 4. Editing exp1 amount_minor without currency clears stale FX metadata atomically.
	patchRec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", usdGroup.ID, exp1.ID), map[string]any{
		"amount_minor": 800,
		"split_mode":   "equal",
		"participants": []string{h.alex.ID, h.sam.ID},
	}, alexCookie)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("patch exp1 = %d (body=%s)", patchRec.Code, patchRec.Body.String())
	}
	var exp1Patched api.ExpenseDetailDTO
	if err := json.NewDecoder(patchRec.Body).Decode(&exp1Patched); err != nil {
		t.Fatalf("decode exp1Patched: %v", err)
	}
	if exp1Patched.AmountMinor != 800 || exp1Patched.OriginalAmountMinor != nil || exp1Patched.OriginalCurrency != "" || exp1Patched.FXSource != "" || exp1Patched.FXRate != "" {
		t.Fatalf("stale FX metadata not cleared: %+v", exp1Patched)
	}

	// 5. Foreign JPY settlement inside USD group.
	stRec := h.doJSON(t, http.MethodPost, "/api/groups/"+usdGroup.ID+"/settlements", map[string]any{
		"from_user_id": h.sam.ID, "to_user_id": h.alex.ID, "amount_minor": 500, "currency": "JPY", "method": "cash", "settled_date": "2026-12-20",
	}, samCookie)
	if stRec.Code != http.StatusCreated {
		t.Fatalf("JPY settlement = %d (body=%s)", stRec.Code, stRec.Body.String())
	}
	var stOut struct {
		Settlement api.SettlementDTO `json:"settlement"`
	}
	if err := json.NewDecoder(stRec.Body).Decode(&stOut); err != nil {
		t.Fatalf("decode stOut: %v", err)
	}
	if stOut.Settlement.Currency != "USD" || stOut.Settlement.AmountMinor != 250 || stOut.Settlement.OriginalAmountMinor == nil || *stOut.Settlement.OriginalAmountMinor != 500 || stOut.Settlement.OriginalCurrency != "JPY" {
		t.Fatalf("unexpected settlement DTO: %+v", stOut.Settlement)
	}

	// 6. Export CSV & JSON for USD group contains FX metadata (and cleared exp1 has empty FX cols).
	csvRec := h.doJSON(t, http.MethodGet, "/api/groups/"+usdGroup.ID+"/export?format=csv", nil, alexCookie)
	if csvRec.Code != http.StatusOK {
		t.Fatalf("usd csv export = %d", csvRec.Code)
	}
	csvRows, err := csv.NewReader(bytes.NewReader(csvRec.Body.Bytes())).ReadAll()
	if err != nil || len(csvRows) < 2 {
		t.Fatalf("parse usd csv: err=%v rows=%d", err, len(csvRows))
	}
	idx := csvHeaderIndex(csvRows[0])
	for _, col := range []string{"original_amount_minor", "original_amount", "original_currency", "fx_rate", "fx_rate_date", "fx_source"} {
		if _, ok := idx[col]; !ok {
			t.Fatalf("csv header missing %q: %v", col, csvRows[0])
		}
	}
	foundFXExpense, foundClearedExpense, foundFXSettlement := false, false, false
	for _, row := range csvRows[1:] {
		if row[idx["record_type"]] == "expense" && row[idx["description"]] == "Card JPY" {
			foundFXExpense = true
			if row[idx["original_amount_minor"]] != "1400" || row[idx["original_amount"]] != "1400" || row[idx["original_currency"]] != "JPY" ||
				row[idx["fx_rate"]] != "0.005" || row[idx["fx_rate_date"]] != "2026-12-19" || row[idx["fx_source"]] != "manual" {
				t.Fatalf("unexpected FX expense CSV row: %+v", row)
			}
		}
		if row[idx["record_type"]] == "expense" && row[idx["description"]] == "Tokyo Dinner" {
			foundClearedExpense = true
			if row[idx["original_amount_minor"]] != "" || row[idx["original_currency"]] != "" || row[idx["fx_rate"]] != "" || row[idx["fx_source"]] != "" {
				t.Fatalf("expected cleared FX columns on exp1 CSV row: %+v", row)
			}
		}
		if row[idx["record_type"]] == "settlement" {
			foundFXSettlement = true
			if row[idx["original_amount_minor"]] != "500" || row[idx["original_amount"]] != "500" || row[idx["original_currency"]] != "JPY" ||
				row[idx["fx_rate"]] != "0.005" || row[idx["fx_rate_date"]] != "2026-12-20" || row[idx["fx_source"]] != "frankfurter_v2" {
				t.Fatalf("unexpected FX settlement CSV row: %+v", row)
			}
		}
	}
	if !foundFXExpense || !foundClearedExpense || !foundFXSettlement {
		t.Fatalf("USD CSV missing rows: fxExp=%v clearedExp=%v fxSt=%v", foundFXExpense, foundClearedExpense, foundFXSettlement)
	}

	// JSON backup must preserve both expense and settlement FX metadata.
	jsonRec := h.doJSON(t, http.MethodGet, "/api/groups/"+usdGroup.ID+"/export?format=json", nil, alexCookie)
	if jsonRec.Code != http.StatusOK {
		t.Fatalf("usd json export = %d", jsonRec.Code)
	}
	var backup api.GroupBackupExport
	if err := json.NewDecoder(jsonRec.Body).Decode(&backup); err != nil {
		t.Fatalf("decode json backup: %v", err)
	}
	if backup.Group.Currency != "USD" || len(backup.Settlements) != 1 {
		t.Fatalf("unexpected backup summary: group=%s settlements=%d", backup.Group.Currency, len(backup.Settlements))
	}
	bSt := backup.Settlements[0]
	if bSt.Currency != "USD" || bSt.OriginalAmountMinor == nil || *bSt.OriginalAmountMinor != 500 || bSt.OriginalCurrency != "JPY" || bSt.FXRate != "0.005" || bSt.FXSource != "frankfurter_v2" {
		t.Fatalf("JSON backup lost settlement FX metadata: %+v", bSt)
	}
	foundBackupExp := false
	for _, be := range backup.Expenses {
		if be.Description == "Card JPY" {
			foundBackupExp = true
			if be.OriginalAmountMinor == nil || *be.OriginalAmountMinor != 1400 || be.OriginalCurrency != "JPY" || be.FXSource != "manual" {
				t.Fatalf("JSON backup lost expense FX metadata: %+v", be)
			}
		}
	}
	if !foundBackupExp {
		t.Fatalf("JSON backup missing Card JPY expense")
	}

	// 7. JPY group: USD expense conversion, Venmo 422 guards, refund/recurring inheritance, JPY CSV formatting.
	jpyGroupRec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
		"name": "Japan", "member_emails": []string{"sam@example.com"}, "currency": "JPY",
	}, alexCookie)
	if jpyGroupRec.Code != http.StatusCreated {
		t.Fatalf("create JPY group = %d", jpyGroupRec.Code)
	}
	var jpyGroup api.GroupDetailDTO
	if err := json.NewDecoder(jpyGroupRec.Body).Decode(&jpyGroup); err != nil {
		t.Fatalf("decode jpyGroup: %v", err)
	}

	usdInJPY := mustCreateExpense(t, h, jpyGroup.ID, h.alex.ID, map[string]any{
		"description": "Flight fee", "expense_date": "2026-12-20", "amount_minor": 1250, "currency": "USD", "paid_by_user_id": h.alex.ID,
	})
	if usdInJPY.Currency != "JPY" || usdInJPY.AmountMinor != 1875 || usdInJPY.OriginalCurrency != "USD" || *usdInJPY.OriginalAmountMinor != 1250 {
		t.Fatalf("usdInJPY = %+v, want 1875 JPY from 1250 USD cents", usdInJPY)
	}

	// Venmo link AND Venmo settlement must fail with 422 on JPY group.
	if rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/venmo-link?to_user_id=%s&amount_minor=1000", jpyGroup.ID, h.alex.ID), nil, samCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("JPY venmo-link = %d, want 422", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/groups/"+jpyGroup.ID+"/settlements", map[string]any{
		"from_user_id": h.sam.ID, "to_user_id": h.alex.ID, "amount_minor": 750, "method": "venmo", "settled_date": "2026-12-22",
	}, samCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("JPY group venmo settlement = %d, want 422", rec.Code)
	}

	// Refund inherits JPY and rejects USD.
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", jpyGroup.ID, usdInJPY.ID), map[string]any{
		"refund_date": "2026-12-21", "mode": "proportional", "amount_minor": 100, "currency": "USD",
	}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("USD refund in JPY group = %d, want 422", rec.Code)
	}
	refRec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", jpyGroup.ID, usdInJPY.ID), map[string]any{
		"refund_date": "2026-12-21", "mode": "proportional", "amount_minor": 375,
	}, alexCookie)
	if refRec.Code != http.StatusCreated {
		t.Fatalf("JPY refund = %d (body=%s)", refRec.Code, refRec.Body.String())
	}
	var refDTO api.RefundDTO
	if err := json.NewDecoder(refRec.Body).Decode(&refDTO); err != nil {
		t.Fatalf("decode refDTO: %v", err)
	}
	if refDTO.Currency != "JPY" {
		t.Fatalf("refund currency = %q, want JPY", refDTO.Currency)
	}

	// Recurring rule inherits JPY and rejects USD.
	if rec := h.doJSON(t, http.MethodPost, "/api/groups/"+jpyGroup.ID+"/recurring", map[string]any{
		"description": "Phone", "amount_minor": 5000, "currency": "USD", "paid_by_user_id": h.alex.ID, "next_run_date": "2026-12-25",
	}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("USD recurring in JPY group = %d, want 422", rec.Code)
	}
	rrRec := h.doJSON(t, http.MethodPost, "/api/groups/"+jpyGroup.ID+"/recurring", map[string]any{
		"description": "Phone", "amount_minor": 5000, "paid_by_user_id": h.alex.ID, "next_run_date": "2026-12-25",
	}, alexCookie)
	if rrRec.Code != http.StatusCreated {
		t.Fatalf("JPY recurring = %d (body=%s)", rrRec.Code, rrRec.Body.String())
	}
	var rrDTO api.RecurringRuleDTO
	if err := json.NewDecoder(rrRec.Body).Decode(&rrDTO); err != nil {
		t.Fatalf("decode recurring: %v", err)
	}
	if rrDTO.Currency != "JPY" {
		t.Fatalf("recurring currency = %q, want JPY", rrDTO.Currency)
	}

	// Settle JPY group to create a checkpoint, then verify CSV export formats JPY with 0 decimals and no hardcoded USD.
	stJPYRec := h.doJSON(t, http.MethodPost, "/api/groups/"+jpyGroup.ID+"/settlements", map[string]any{
		"from_user_id": h.sam.ID, "to_user_id": h.alex.ID, "amount_minor": 750, "method": "cash", "settled_date": "2026-12-22",
	}, samCookie)
	if stJPYRec.Code != http.StatusCreated {
		t.Fatalf("JPY group settlement = %d (body=%s)", stJPYRec.Code, stJPYRec.Body.String())
	}
	jpyCSVRec := h.doJSON(t, http.MethodGet, "/api/groups/"+jpyGroup.ID+"/export?format=csv", nil, alexCookie)
	if jpyCSVRec.Code != http.StatusOK {
		t.Fatalf("jpy csv export = %d", jpyCSVRec.Code)
	}
	jpyCSVRows, err := csv.NewReader(bytes.NewReader(jpyCSVRec.Body.Bytes())).ReadAll()
	if err != nil {
		t.Fatalf("parse jpy csv: %v", err)
	}
	jIdx := csvHeaderIndex(jpyCSVRows[0])
	var foundExp, foundRef, foundSt, foundSL bool
	for _, row := range jpyCSVRows[1:] {
		switch row[jIdx["record_type"]] {
		case "expense":
			foundExp = true
			if row[jIdx["amount"]] != "1875" || row[jIdx["currency"]] != "JPY" || row[jIdx["original_amount_minor"]] != "1250" || row[jIdx["original_amount"]] != "12.50" || row[jIdx["original_currency"]] != "USD" {
				t.Fatalf("unexpected JPY expense CSV row: %+v", row)
			}
		case "refund":
			foundRef = true
			if row[jIdx["amount"]] != "375" || row[jIdx["currency"]] != "JPY" {
				t.Fatalf("unexpected JPY refund CSV row: %+v", row)
			}
		case "settlement":
			foundSt = true
			if row[jIdx["amount"]] != "750" || row[jIdx["currency"]] != "JPY" {
				t.Fatalf("unexpected JPY settlement CSV row: %+v", row)
			}
		case "settlement_line":
			foundSL = true
			if row[jIdx["amount"]] != "0" || row[jIdx["currency"]] != "JPY" {
				t.Fatalf("unexpected JPY settlement_line CSV row: %+v", row)
			}
		}
	}
	if !foundExp || !foundRef || !foundSt || !foundSL {
		t.Fatalf("JPY CSV missing rows: exp=%v ref=%v st=%v sl=%v", foundExp, foundRef, foundSt, foundSL)
	}

	actRec := h.doJSON(t, http.MethodGet, "/api/groups/"+jpyGroup.ID+"/activity", nil, alexCookie)
	if actRec.Code != http.StatusOK {
		t.Fatalf("jpy activity = %d", actRec.Code)
	}
	if !strings.Contains(actRec.Body.String(), "¥1,875") {
		t.Fatalf("expected ¥1,875 in JPY group activity log, got: %s", actRec.Body.String())
	}
}

func TestSplitwiseImportFXEndToEnd(t *testing.T) {
	h, _, _ := newFXTestHarness(t, http.StatusOK, func(base, quote, date string) (string, string) {
		if base == "JPY" && quote == "USD" {
			return "0.006", date
		}
		return "1", date
	})
	ts := httptest.NewServer(h.router)
	defer ts.Close()

	alexCookie := h.sessionCookie(t, h.alex.ID)
	g := mustCreateGroup(t, h, "SplitwiseFX", []string{"sam@example.com"}, true, h.alex.ID)

	swBytes := []byte(`{
		"user": { "id": 10, "first_name": "Alex", "email": "alex@example.com" },
		"groups": [{ "id": 55, "name": "Japan", "members": [
			{ "id": 10, "first_name": "Alex", "email": "alex@example.com" },
			{ "id": 20, "first_name": "Sam", "email": "sam@example.com" }
		]}],
		"expenses": [
			{
				"id": 1, "group_id": 55, "description": "Sushi",
				"cost": "1500.00", "currency_code": "JPY", "date": "2026-12-10T12:00:00Z", "payment": false,
				"users": [
					{ "user_id": 10, "paid_share": "1500.00", "owed_share": "750.00" },
					{ "user_id": 20, "paid_share": "0.00", "owed_share": "750.00" }
				]
			},
			{
				"id": 2, "group_id": 55, "description": "Payment",
				"cost": "500.00", "currency_code": "JPY", "date": "2026-12-11T12:00:00Z", "payment": true,
				"repayments": [{ "from": 10, "to": 20, "amount": "500.00" }],
				"users": [
					{ "user_id": 10, "paid_share": "0.00", "owed_share": "500.00" },
					{ "user_id": 20, "paid_share": "500.00", "owed_share": "0.00" }
				]
			}
		]
	}`)

	insCode, insBody := postSplitwiseMultipartTest(t, ts.URL, fmt.Sprintf("/api/groups/%s/imports/splitwise/inspect", g.ID), alexCookie, "sw.json", swBytes, nil)
	if insCode != http.StatusOK {
		t.Fatalf("inspect = %d (body=%s)", insCode, string(insBody))
	}
	var ins api.SplitwiseInspectResponse
	if err := json.Unmarshal(insBody, &ins); err != nil {
		t.Fatalf("decode inspect: %v", err)
	}
	if ins.TargetGroupCurrency != "USD" || ins.Groups[0].CurrencyCounts["JPY"] != 2 {
		t.Fatalf("unexpected inspect response: %+v", ins)
	}

	mappingJSON, err := json.Marshal(map[string]map[string]string{
		"10": {"action": "map", "user_id": h.alex.ID},
		"20": {"action": "map", "user_id": h.sam.ID},
	})
	if err != nil {
		t.Fatalf("marshal mapping: %v", err)
	}
	parseCode, parseBody := postSplitwiseMultipartTest(t, ts.URL, fmt.Sprintf("/api/groups/%s/imports/splitwise/parse", g.ID), alexCookie, "sw.json", swBytes, map[string]string{
		"splitwise_group_id":   "55",
		"member_mappings_json": string(mappingJSON),
		"include_settlements":  "true",
	})
	if parseCode != http.StatusCreated {
		t.Fatalf("parse = %d (body=%s)", parseCode, string(parseBody))
	}
	var parsed api.SplitwiseParseResponse
	if err := json.Unmarshal(parseBody, &parsed); err != nil {
		t.Fatalf("decode parse: %v", err)
	}
	if parsed.BalancePreview.Currency != "USD" || len(parsed.Draft.Rows) != 2 {
		t.Fatalf("unexpected parse response: %+v", parsed)
	}
	// Sushi: Alex +450, Sam -450; Payment: Sam +300, Alex -300 -> Expected net: Alex +150, Sam -150.
	if parsed.BalancePreview.ExpectedPostImportBalances[h.alex.ID] != 150 || parsed.BalancePreview.ExpectedPostImportBalances[h.sam.ID] != -150 {
		t.Fatalf("unexpected expected_post_import_balances: %+v", parsed.BalancePreview.ExpectedPostImportBalances)
	}
	expRow := parsed.Draft.Rows[0]
	stRow := parsed.Draft.Rows[1]
	if expRow.AmountMinor != 900 || expRow.Currency != "USD" || expRow.OriginalAmountMinor == nil || *expRow.OriginalAmountMinor != 1500 ||
		expRow.OriginalCurrency != "JPY" || expRow.FXRate != "0.006" || expRow.FXRateDate != "2026-12-10" || expRow.FXSource != "frankfurter_v2" {
		t.Fatalf("unexpected draft expense row FX: %+v", expRow)
	}
	if stRow.AmountMinor != 300 || stRow.Currency != "USD" || stRow.OriginalAmountMinor == nil || *stRow.OriginalAmountMinor != 500 ||
		stRow.OriginalCurrency != "JPY" || stRow.FXRate != "0.006" || stRow.FXRateDate != "2026-12-11" {
		t.Fatalf("unexpected draft settlement row FX: %+v", stRow)
	}

	// Commit draft and verify FX metadata & split conservation propagated into expenses and settlements.
	commitCode, commitBody := doSplitwiseJSONTest(t, ts.URL, http.MethodPost, fmt.Sprintf("/api/import-drafts/%s/commit", parsed.Draft.ID), map[string]any{}, alexCookie)
	if commitCode != http.StatusOK {
		t.Fatalf("commit = %d (body=%s)", commitCode, string(commitBody))
	}
	var commitResp api.CommitImportDraftResponse
	if err := json.Unmarshal(commitBody, &commitResp); err != nil {
		t.Fatalf("decode commit: %v", err)
	}
	if len(commitResp.CommittedExpenses) != 1 || len(commitResp.CommittedSettlements) != 1 {
		t.Fatalf("unexpected commit counts: %+v", commitResp)
	}
	ce := commitResp.CommittedExpenses[0]
	cs := commitResp.CommittedSettlements[0]
	if ce.AmountMinor != 900 || ce.OriginalAmountMinor == nil || *ce.OriginalAmountMinor != 1500 || ce.OriginalCurrency != "JPY" ||
		ce.FXRate != "0.006" || ce.FXRateDate != "2026-12-10" || ce.FXSource != "frankfurter_v2" {
		t.Fatalf("committed expense missing FX metadata: %+v", ce)
	}
	var ceSplitSum int64
	for _, sp := range ce.Splits {
		ceSplitSum += sp.OwedMinor
	}
	if ceSplitSum != 900 {
		t.Fatalf("committed expense split sum = %d, want 900", ceSplitSum)
	}
	if cs.AmountMinor != 300 || cs.OriginalAmountMinor == nil || *cs.OriginalAmountMinor != 500 || cs.OriginalCurrency != "JPY" ||
		cs.FXRate != "0.006" || cs.FXRateDate != "2026-12-11" || cs.FXSource != "frankfurter_v2" {
		t.Fatalf("committed settlement missing FX metadata: %+v", cs)
	}

	// Replace existing USD expense with foreign-converted Splitwise row -> updates FX metadata atomically.
	existingExp := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description": "Sushi", "expense_date": "2026-12-10", "amount_minor": 900, "paid_by_user_id": h.alex.ID,
	})
	parseCodeRep, parseBodyRep := postSplitwiseMultipartTest(t, ts.URL, fmt.Sprintf("/api/groups/%s/imports/splitwise/parse", g.ID), alexCookie, "sw.json", swBytes, map[string]string{
		"splitwise_group_id":   "55",
		"member_mappings_json": string(mappingJSON),
		"include_settlements":  "false",
	})
	if parseCodeRep != http.StatusCreated {
		t.Fatalf("parseRep = %d (body=%s)", parseCodeRep, string(parseBodyRep))
	}
	var parsedRep api.SplitwiseParseResponse
	if err := json.Unmarshal(parseBodyRep, &parsedRep); err != nil {
		t.Fatalf("decode parsedRep: %v", err)
	}
	repRow := parsedRep.Draft.Rows[0]
	repPatchCode, repPatchBody := doSplitwiseJSONTest(t, ts.URL, http.MethodPatch, fmt.Sprintf("/api/import-drafts/%s/rows/%s", parsedRep.Draft.ID, repRow.ID), map[string]any{
		"selected":           true,
		"replace_existing":   true,
		"replace_expense_id": existingExp.ID,
	}, alexCookie)
	if repPatchCode != http.StatusOK {
		t.Fatalf("repPatch = %d (body=%s)", repPatchCode, string(repPatchBody))
	}
	repCommitCode, repCommitBody := doSplitwiseJSONTest(t, ts.URL, http.MethodPost, fmt.Sprintf("/api/import-drafts/%s/commit", parsedRep.Draft.ID), map[string]any{}, alexCookie)
	if repCommitCode != http.StatusOK {
		t.Fatalf("repCommit = %d (body=%s)", repCommitCode, string(repCommitBody))
	}
	var repCommitResp api.CommitImportDraftResponse
	if err := json.Unmarshal(repCommitBody, &repCommitResp); err != nil {
		t.Fatalf("decode repCommitResp: %v", err)
	}
	if len(repCommitResp.ReplacedExpenses) != 1 {
		t.Fatalf("expected 1 replaced expense, got %d", len(repCommitResp.ReplacedExpenses))
	}
	re := repCommitResp.ReplacedExpenses[0]
	if re.ID != existingExp.ID || re.OriginalAmountMinor == nil || *re.OriginalAmountMinor != 1500 || re.OriginalCurrency != "JPY" || re.FXRate != "0.006" || re.FXSource != "frankfurter_v2" {
		t.Fatalf("replaced expense missing FX metadata: %+v", re)
	}

	// Foreign settlement draft with method=venmo must fail commit with 422.
	parseCodeVenmo, parseBodyVenmo := postSplitwiseMultipartTest(t, ts.URL, fmt.Sprintf("/api/groups/%s/imports/splitwise/parse", g.ID), alexCookie, "sw.json", swBytes, map[string]string{
		"splitwise_group_id":   "55",
		"member_mappings_json": string(mappingJSON),
		"include_settlements":  "true",
	})
	if parseCodeVenmo != http.StatusCreated {
		t.Fatalf("parseVenmo = %d (body=%s)", parseCodeVenmo, string(parseBodyVenmo))
	}
	var parsedVenmo api.SplitwiseParseResponse
	if err := json.Unmarshal(parseBodyVenmo, &parsedVenmo); err != nil {
		t.Fatalf("decode parsedVenmo: %v", err)
	}
	vStRow := parsedVenmo.Draft.Rows[1]
	vPatchCode, vPatchBody := doSplitwiseJSONTest(t, ts.URL, http.MethodPatch, fmt.Sprintf("/api/import-drafts/%s/rows/%s", parsedVenmo.Draft.ID, vStRow.ID), map[string]any{
		"selected":          true,
		"settlement_method": "venmo",
	}, alexCookie)
	if vPatchCode != http.StatusOK {
		t.Fatalf("vPatch = %d (body=%s)", vPatchCode, string(vPatchBody))
	}
	vCommitCode, vCommitBody := doSplitwiseJSONTest(t, ts.URL, http.MethodPost, fmt.Sprintf("/api/import-drafts/%s/commit", parsedVenmo.Draft.ID), map[string]any{}, alexCookie)
	if vCommitCode != http.StatusUnprocessableEntity {
		t.Fatalf("foreign JPY venmo import commit = %d, want 422 (body=%s)", vCommitCode, string(vCommitBody))
	}

	// Editing a foreign-converted draft row amount clears its stale FX metadata.
	row2 := parsedVenmo.Draft.Rows[0]
	patchCode, patchBody := doSplitwiseJSONTest(t, ts.URL, http.MethodPatch, fmt.Sprintf("/api/import-drafts/%s/rows/%s", parsedVenmo.Draft.ID, row2.ID), map[string]any{
		"amount_minor": 1000,
		"split_mode":   "equal",
		"split_config": map[string]any{"participants": []string{h.alex.ID, h.sam.ID}},
	}, alexCookie)
	if patchCode != http.StatusOK {
		t.Fatalf("patch draft row = %d (body=%s)", patchCode, string(patchBody))
	}
	var patchedDraft api.ImportDraftDTO
	if err := json.Unmarshal(patchBody, &patchedDraft); err != nil {
		t.Fatalf("decode patched draft: %v", err)
	}
	pr := patchedDraft.Rows[0]
	if pr.AmountMinor != 1000 || pr.OriginalAmountMinor != nil || pr.OriginalCurrency != "" || pr.FXSource != "" {
		t.Fatalf("stale FX metadata not cleared on draft row edit: %+v", pr)
	}
}
