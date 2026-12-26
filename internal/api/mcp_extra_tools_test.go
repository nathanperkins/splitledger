package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
)

func TestMCPListActivityEventsWindowAndReceiptScrubbing(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	privateGroup := mustCreateGroup(t, h, h.sam.ID, "Sam Private", "USD", nil)

	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	recentDate := time.Now().UTC().AddDate(0, 0, -3).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
	oldTS := time.Now().UTC().AddDate(0, 0, -60).Format(time.RFC3339)

	oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Old Dentist",
		"expense_date":    oldDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 5000, settleDate)

	recentExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Corner Bakery",
		"expense_date":    recentDate,
		"amount_minor":    1800,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})

	// Seed activity logs with nested receipt_uri, excluded surfaces (import_batch/invite_created),
	// and a bulk_edited log touching an out-of-window expense.
	nowTS := db.NowRFC3339()
	seedLogs := []sqlc.CreateActivityLogParams{
		{
			ID:          "act_old_receipt",
			GroupID:     groupID,
			EntityType:  "expense",
			EntityID:    oldExpID,
			Action:      "updated",
			ActorUserID: h.alex.ID,
			Summary:     "Alex updated Secret Old Dentist",
			BeforeJson:  sql.NullString{String: `{"payee":"Secret Old Dentist","receipt_uri":"/api/attachments/old.jpg"}`, Valid: true},
			AfterJson:   sql.NullString{String: `{"payee":"Secret Old Dentist","receipt_uri":"/api/attachments/old2.jpg"}`, Valid: true},
			CreatedAt:   oldTS,
		},
		{
			ID:          "act_recent_receipt",
			GroupID:     groupID,
			EntityType:  "expense",
			EntityID:    recentExpID,
			Action:      "updated",
			ActorUserID: h.alex.ID,
			Summary:     "Alex updated Corner Bakery",
			BeforeJson:  sql.NullString{String: `{"payee":"Corner Bakery","nested":{"receipt_uri":"/api/attachments/secret_before.jpg"},"amount_minor":1800}`, Valid: true},
			AfterJson:   sql.NullString{String: `{"payee":"Corner Bakery","receipt_uri":"/api/attachments/secret_after.jpg","amount_minor":1800}`, Valid: true},
			CreatedAt:   nowTS,
		},
		{
			ID:          "act_import",
			GroupID:     groupID,
			EntityType:  "import_batch",
			EntityID:    "imp_1",
			Action:      "imported",
			ActorUserID: h.alex.ID,
			Summary:     "Alex imported bank statement",
			AfterJson:   sql.NullString{String: `{"file":"chase_statement.csv"}`, Valid: true},
			CreatedAt:   nowTS,
		},
		{
			ID:          "act_invite",
			GroupID:     groupID,
			EntityType:  "group",
			EntityID:    groupID,
			Action:      "invite_created",
			ActorUserID: h.alex.ID,
			Summary:     "Alex created invite link",
			CreatedAt:   nowTS,
		},
		{
			ID:          "act_bulk_mixed",
			GroupID:     groupID,
			EntityType:  "expense",
			EntityID:    groupID,
			Action:      "bulk_edited",
			ActorUserID: h.alex.ID,
			Summary:     "Alex bulk edited 2 expenses",
			AfterJson:   sql.NullString{String: fmt.Sprintf(`{"expense_ids":[%q,%q]}`, oldExpID, recentExpID), Valid: true},
			CreatedAt:   nowTS,
		},
	}
	for _, p := range seedLogs {
		if _, err := h.queries.CreateActivityLog(ctx, p); err != nil {
			t.Fatalf("seed activity log %s: %v", p.ID, err)
		}
	}

	res, body := h.callTool(t, h.alexToken, "list_activity_events", map[string]any{
		"group_id": groupID,
		"limit":    50,
	})
	if res.IsError {
		t.Fatalf("list_activity_events failed: %+v", body)
	}
	rawText := res.Content[0].Text
	for _, forbidden := range []string{"Secret Old Dentist", "receipt_uri", "/api/attachments/", "chase_statement.csv", "invite_created", "act_bulk_mixed"} {
		if strings.Contains(rawText, forbidden) {
			t.Fatalf("list_activity_events leaked %q in response: %s", forbidden, rawText)
		}
	}
	events := body["events"].([]any)
	foundRecent := false
	foundSettlement := false
	for _, raw := range events {
		ev := raw.(map[string]any)
		if ev["id"] == "act_recent_receipt" {
			foundRecent = true
		}
		if ev["entity_type"] == "settlement" {
			foundSettlement = true
		}
	}
	if !foundRecent {
		t.Fatalf("expected act_recent_receipt in visible activity events, got %+v", events)
	}
	if !foundSettlement {
		t.Fatalf("expected settlement event in visible activity events, got %+v", events)
	}

	// Cursor pagination with limit=2 walks all events without duplicates.
	seenIDs := make(map[string]bool)
	cursor := ""
	totalReported := int(body["total_count"].(float64))
	for page := 0; page < 10; page++ {
		args := map[string]any{"group_id": groupID, "limit": 2}
		if cursor != "" {
			args["cursor"] = cursor
		}
		pRes, pBody := h.callTool(t, h.alexToken, "list_activity_events", args)
		if pRes.IsError {
			t.Fatalf("paginated list_activity_events page %d failed: %+v", page, pBody)
		}
		for _, raw := range pBody["events"].([]any) {
			id := raw.(map[string]any)["id"].(string)
			if seenIDs[id] {
				t.Fatalf("duplicate event id %s across cursor pages", id)
			}
			seenIDs[id] = true
		}
		if !pBody["has_more"].(bool) {
			break
		}
		cursor = pBody["next_cursor"].(string)
		if cursor == "" {
			t.Fatalf("has_more=true but next_cursor empty")
		}
	}
	if len(seenIDs) != totalReported {
		t.Fatalf("cursor walk collected %d events, want %d", len(seenIDs), totalReported)
	}

	// Category & query filters work.
	catRes, catBody := h.callTool(t, h.alexToken, "list_activity_events", map[string]any{
		"group_id": groupID,
		"category": "settlements",
	})
	if catRes.IsError || len(catBody["events"].([]any)) == 0 {
		t.Fatalf("settlements filter failed: isError=%v body=%+v", catRes.IsError, catBody)
	}
	for _, raw := range catBody["events"].([]any) {
		if raw.(map[string]any)["category"] != "settlements" {
			t.Fatalf("unexpected category in filtered result: %+v", raw)
		}
	}

	// Non-member rejected with forbidden.
	forbRes, forbBody := h.callTool(t, h.alexToken, "list_activity_events", map[string]any{
		"group_id": privateGroup,
	})
	if !forbRes.IsError || forbBody["error"] != "forbidden" {
		t.Fatalf("non-member list_activity_events expected forbidden, got isError=%v body=%+v", forbRes.IsError, forbBody)
	}
}

func TestMCPListSuggestionsNoWindowLeak(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	privateGroup := mustCreateGroup(t, h, h.sam.ID, "Sam Private", "USD", nil)

	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
	recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Old Clinic",
		"description":     "Old checkup",
		"category":        "Health",
		"tags":            []string{"secret-old-tag"},
		"expense_date":    oldDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 5000, settleDate)

	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Trader Joe's",
		"description":     "Weekly produce",
		"category":        "Groceries",
		"tags":            []string{"weekly-run"},
		"expense_date":    recentDate,
		"amount_minor":    4500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})

	// 1. General suggestions must omit out-of-window payees & tags.
	res, body := h.callTool(t, h.alexToken, "list_suggestions", map[string]any{
		"group_id": groupID,
	})
	if res.IsError {
		t.Fatalf("list_suggestions failed: %+v", body)
	}
	raw := res.Content[0].Text
	if strings.Contains(raw, "Secret Old Clinic") || strings.Contains(raw, "secret-old-tag") {
		t.Fatalf("list_suggestions leaked out-of-window payee/tag: %s", raw)
	}
	if len(body["categories"].([]any)) == 0 {
		t.Fatalf("expected group categories in list_suggestions: %+v", body)
	}
	payees := body["payees"].([]any)
	if len(payees) != 1 || payees[0] != "Trader Joe's" {
		t.Fatalf("expected payees=[\"Trader Joe's\"], got %+v", payees)
	}
	tags := body["tags"].([]any)
	if len(tags) != 1 || tags[0] != "weekly-run" {
		t.Fatalf("expected tags=[\"weekly-run\"], got %+v", tags)
	}

	// 2. Querying with out-of-window merchant name must NOT leak out-of-window tags.
	leakRes, leakBody := h.callTool(t, h.alexToken, "list_suggestions", map[string]any{
		"group_id": groupID,
		"payee":    "Secret Old Clinic",
	})
	if leakRes.IsError {
		t.Fatalf("list_suggestions(payee) failed: %+v", leakBody)
	}
	if strings.Contains(leakRes.Content[0].Text, "secret-old-tag") {
		t.Fatalf("contextual list_suggestions leaked out-of-window tag: %s", leakRes.Content[0].Text)
	}

	// 3. Querying with in-window merchant returns matching category & tags.
	sugRes, sugBody := h.callTool(t, h.alexToken, "list_suggestions", map[string]any{
		"group_id": groupID,
		"payee":    "Trader Joe's",
	})
	if sugRes.IsError {
		t.Fatalf("contextual list_suggestions failed: %+v", sugBody)
	}
	suggested := sugBody["suggested"].(map[string]any)
	if suggested["category"] != "Groceries" {
		t.Fatalf("expected suggested category Groceries, got %+v", suggested)
	}

	// 4. Non-member rejected.
	forbRes, forbBody := h.callTool(t, h.alexToken, "list_suggestions", map[string]any{
		"group_id": privateGroup,
	})
	if !forbRes.IsError || forbBody["error"] != "forbidden" {
		t.Fatalf("non-member list_suggestions expected forbidden, got isError=%v body=%+v", forbRes.IsError, forbBody)
	}
}

func TestMCPGetFXRateOutsideDBLock(t *testing.T) {
	ctx := context.Background()
	today := time.Now().UTC().Format("2006-01-02")

	var fxHits atomic.Int32
	sqlDB, err := db.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	queries := sqlc.New(sqlDB)
	now := db.NowRFC3339()
	alex, err := queries.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_alex", Email: "alex@example.com", Name: "Alex", CreatedAt: now})
	if err != nil {
		t.Fatalf("create alex: %v", err)
	}
	fxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fxHits.Add(1)
		// Prove SQLite is not write-locked during outbound FX HTTP call.
		pingCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		var one int
		if err := sqlDB.QueryRowContext(pingCtx, "SELECT 1").Scan(&one); err != nil {
			t.Errorf("SQLite lock contention during get_fx_rate HTTP call: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"base":"JPY","quote":"USD","date":%q,"rate":0.0067}`, today)
	}))
	t.Cleanup(fxServer.Close)
	fxSvc := fx.NewService(queries, fx.WithBaseURL(fxServer.URL))
	sessions, err := auth.NewSessionManager([]byte("0123456789abcdef0123456789abcdef"), false)
	if err != nil {
		t.Fatalf("new session manager: %v", err)
	}
	router, _ := NewRouter(Deps{
		DB:             sqlDB,
		Queries:        queries,
		Sessions:       sessions,
		FXService:      fxSvc,
		AllowedEmails:  []string{"alex@example.com"},
		Env:            "test",
		MCPEnabled:     true,
		PublicURL:      testMCPPublicURL,
		MCPHistoryDays: 40,
	})
	_, err = queries.CreateOAuthClient(ctx, sqlc.CreateOAuthClientParams{
		ID:                      "cli_fx_read",
		ClientName:              "FX Read Test",
		RedirectUrisJson:        `["https://oauth-redirect.googleusercontent.com/r/splitledger"]`,
		GrantTypesJson:          `["authorization_code","refresh_token"]`,
		Scope:                   "ledger:read",
		TokenEndpointAuthMethod: auth.OAuthAuthMethodNone,
		CreatedAt:               now,
	})
	if err != nil {
		t.Fatalf("create oauth client: %v", err)
	}
	_, roTok := seedOAuthGrant(t, queries, "cli_fx_read", alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))
	h := &mcpTestHarness{
		router:    router,
		srvDB:     sqlDB,
		queries:   queries,
		sessions:  sessions,
		alex:      alex,
		clientID:  "cli_fx_read",
		alexToken: roTok,
	}

	// 1. Identity pair returns rate="1" with 0 HTTP hits.
	idRes, idBody := h.callTool(t, roTok, "get_fx_rate", map[string]any{
		"from": "USD",
		"to":   "USD",
		"date": today,
	})
	if idRes.IsError || idBody["rate"] != "1" || fxHits.Load() != 0 {
		t.Fatalf("identity get_fx_rate unexpected: isError=%v body=%+v hits=%d", idRes.IsError, idBody, fxHits.Load())
	}

	// 2. Live JPY->USD fetch succeeds outside DB lock and caches for repeat call.
	liveRes, liveBody := h.callTool(t, roTok, "get_fx_rate", map[string]any{
		"from": "JPY",
		"to":   "USD",
		"date": today,
	})
	if liveRes.IsError || liveBody["rate"] != "0.0067" || fxHits.Load() != 1 {
		t.Fatalf("live get_fx_rate unexpected: isError=%v body=%+v hits=%d", liveRes.IsError, liveBody, fxHits.Load())
	}
	cachedRes, cachedBody := h.callTool(t, roTok, "get_fx_rate", map[string]any{
		"from": "JPY",
		"to":   "USD",
		"date": today,
	})
	if cachedRes.IsError || cachedBody["rate"] != "0.0067" || fxHits.Load() != 1 {
		t.Fatalf("cached get_fx_rate unexpected: isError=%v body=%+v hits=%d", cachedRes.IsError, cachedBody, fxHits.Load())
	}

	// 3. Invalid currency / date rejected.
	badCurrRes, badCurrBody := h.callTool(t, roTok, "get_fx_rate", map[string]any{
		"from": "EUR",
		"to":   "USD",
	})
	if !badCurrRes.IsError || badCurrBody["error"] != "validation_error" {
		t.Fatalf("unsupported currency expected validation_error, got isError=%v body=%+v", badCurrRes.IsError, badCurrBody)
	}
	badDateRes, badDateBody := h.callTool(t, roTok, "get_fx_rate", map[string]any{
		"from": "JPY",
		"to":   "USD",
		"date": "not-a-date",
	})
	if !badDateRes.IsError || badDateBody["error"] != "validation_error" {
		t.Fatalf("invalid date expected validation_error, got isError=%v body=%+v", badDateRes.IsError, badDateBody)
	}
}

func TestMCPGetMonthlySpendingMultiMonthRange(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	// Seed 3 historical months (well outside 40-day window) + settlement 2 days ago.
	m1Exp := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret January Grocer",
		"description":     "Private Jan note",
		"category":        "Groceries",
		"tags":            []string{"pantry"},
		"expense_date":    "2026-01-10",
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret February Bistro",
		"category":        "Dining",
		"tags":            []string{"date-night"},
		"expense_date":    "2026-02-14",
		"amount_minor":    6000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret March Market",
		"category":        "Groceries",
		"tags":            []string{"pantry"},
		"expense_date":    "2026-03-05",
		"amount_minor":    8000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	// Add a confirmed refund ($20.00) and a pending refund ($5.00) in January.
	for _, rfBody := range []map[string]any{
		{"mode": "proportional", "amount_minor": 2000, "status": "confirmed", "refund_date": "2026-01-15", "description": "Secret Damaged Item", "note": "secret refund note"},
		{"mode": "proportional", "amount_minor": 500, "status": "pending", "refund_date": "2026-01-18", "description": "Pending Credit"},
	} {
		rec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, m1Exp), rfBody)
		if rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
			t.Fatalf("seed refund failed: status=%d body=%s", rec.Code, rec.Body.String())
		}
	}
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 11000, time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02"))

	// 1. Valid 3-month range (unrestricted history, aggregates only, zero line-item leaks).
	res, body := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id":   groupID,
		"from_month": "2026-01",
		"to_month":   "2026-03",
	})
	if res.IsError {
		t.Fatalf("get_monthly_spending range failed: %+v", body)
	}
	raw := res.Content[0].Text
	for _, leak := range []string{"Secret January Grocer", "Private Jan note", "Secret February Bistro", "Secret March Market", "Secret Damaged Item", "secret refund note"} {
		if strings.Contains(raw, leak) {
			t.Fatalf("get_monthly_spending range leaked line-item text %q: %s", leak, raw)
		}
	}
	if body["from_month"] != "2026-01" || body["to_month"] != "2026-03" || int(body["month_count"].(float64)) != 3 {
		t.Fatalf("unexpected range metadata: %+v", body)
	}
	if body["history_limit_applied"] != false {
		t.Fatalf("expected history_limit_applied=false, got %v", body["history_limit_applied"])
	}
	months := body["months"].([]any)
	if len(months) != 3 {
		t.Fatalf("expected 3 month entries, got %d", len(months))
	}
	mJan := months[0].(map[string]any)
	if mJan["month"] != "2026-01" || int64(mJan["gross_spend_minor"].(float64)) != 10000 || int64(mJan["confirmed_refunds_minor"].(float64)) != 2000 || int64(mJan["net_spend_minor"].(float64)) != 8000 || int64(mJan["pending_refunds_minor"].(float64)) != 500 {
		t.Fatalf("unexpected Jan summary: %+v", mJan)
	}
	totals := body["totals"].(map[string]any)
	if int64(totals["gross_spend_minor"].(float64)) != 24000 || int64(totals["confirmed_refunds_minor"].(float64)) != 2000 || int64(totals["net_spend_minor"].(float64)) != 22000 || int64(totals["pending_refunds_minor"].(float64)) != 500 {
		t.Fatalf("unexpected combined totals: %+v", totals)
	}
	if totals["net_total"] != "$220.00" || totals["gross_total"] != "$240.00" {
		t.Fatalf("unexpected formatted totals: %+v", totals)
	}

	// 2. Single-month backward compatibility preserved.
	singleRes, singleBody := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id": groupID,
		"month":    "2026-01",
	})
	if singleRes.IsError {
		t.Fatalf("single-month get_monthly_spending failed: %+v", singleBody)
	}
	if singleBody["month"] != "2026-01" || int64(singleBody["net_spend_minor"].(float64)) != 8000 || singleBody["net_spend_formatted"] != "$80.00" {
		t.Fatalf("unexpected single-month response: %+v", singleBody)
	}

	// 3. Validation failures: >12 months, inverted range, mixing month+from_month, missing to_month, missing all.
	for _, tc := range []struct {
		label string
		args  map[string]any
	}{
		{"13 months", map[string]any{"group_id": groupID, "from_month": "2025-01", "to_month": "2026-01"}},
		{"inverted", map[string]any{"group_id": groupID, "from_month": "2026-05", "to_month": "2026-02"}},
		{"mixed", map[string]any{"group_id": groupID, "month": "2026-01", "from_month": "2026-01", "to_month": "2026-02"}},
		{"from only", map[string]any{"group_id": groupID, "from_month": "2026-01"}},
		{"neither", map[string]any{"group_id": groupID}},
	} {
		r, b := h.callTool(t, h.alexToken, "get_monthly_spending", tc.args)
		if !r.IsError || b["error"] != "validation_error" {
			t.Fatalf("get_monthly_spending (%s) expected validation_error, got isError=%v body=%+v", tc.label, r.IsError, b)
		}
	}
}

func TestMCPSearchExpensesSortByAmountSummaryAndAuditFields(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
	recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

	oldID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Hidden Old Yacht",
		"category":        "Travel",
		"expense_date":    oldDate,
		"amount_minor":    50000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 25000, settleDate)

	// Seed a recurring bill and confirm it to produce an expense with recurring_rule_id.
	rule, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rec_fiber",
		GroupID:         groupID,
		Payee:           "Sonic Fiber",
		Description:     "Monthly Internet",
		Icon:            "wifi",
		Category:        "Utilities",
		TagsJson:        `["internet"]`,
		AmountMinor:     8000,
		Currency:        "USD",
		PaidByUserID:    h.alex.ID,
		SplitMode:       "default",
		SplitConfigJson: "{}",
		Frequency:       "monthly",
		DayOfMonth:      1,
		NextRunDate:     recentDate,
		Active:          1,
		CreatedBy:       h.alex.ID,
		CreatedAt:       db.NowRFC3339(),
		UpdatedAt:       db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create recurring rule: %v", err)
	}
	confRes, confBody := h.callTool(t, h.alexToken, "confirm_recurring_bill", map[string]any{
		"group_id":          groupID,
		"rule_id":           rule.ID,
		"expected_run_date": recentDate,
	})
	if confRes.IsError {
		t.Fatalf("confirm recurring bill failed: %+v", confBody)
	}
	exp80ID := confBody["expense"].(map[string]any)["id"].(string)

	// Attach receipt_uri directly in DB, add a comment, and add a confirmed $20 refund on exp80ID.
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET receipt_uri = '/api/attachments/test-receipt.jpg' WHERE id = ?`, exp80ID); err != nil {
		t.Fatalf("set receipt_uri: %v", err)
	}
	cmRes, cmBody := h.callTool(t, h.alexToken, "add_comments", map[string]any{
		"group_id": groupID,
		"comments": []map[string]any{{"expense_id": exp80ID, "body": "Confirmed promo rate"}},
	})
	if cmRes.IsError {
		t.Fatalf("add_comments failed: %+v", cmBody)
	}
	rfRes, rfBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{{
			"expense_id":  exp80ID,
			"mode":        "proportional",
			"amount":      "20.00",
			"status":      "confirmed",
			"date":        recentDate,
			"description": "Outage credit",
			"note":        "2-day outage",
		}},
	})
	if rfRes.IsError {
		t.Fatalf("add_refunds failed: %+v", rfBody)
	}

	// Add an in-window refund ($15.00) on the out-of-window oldID to test parent_expense_id redaction.
	recOldRf := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, oldID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 1500,
		"status":       "pending",
		"refund_date":  recentDate,
		"description":  "Late rebate",
	})
	if recOldRf.Code != http.StatusOK && recOldRf.Code != http.StatusCreated {
		t.Fatalf("seed refund on old expense failed: status=%d body=%s", recOldRf.Code, recOldRf.Body.String())
	}

	// Add two more visible expenses ($30 Sam Groceries, $10 Alex Dining).
	mustCreateExpense(t, h, h.sam.ID, groupID, map[string]any{
		"payee":           "Local Market",
		"category":        "Groceries",
		"expense_date":    recentDate,
		"amount_minor":    3000,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
	})
	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Boba Shop",
		"category":        "Dining",
		"expense_date":    recentDate,
		"amount_minor":    1000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})

	// Search sorted by amount descending with limit=2 (smaller than total=5 to prove summary covers ALL matched visible items).
	res, body := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id": groupID,
		"sort_by":  "amount",
		"limit":    2,
	})
	if res.IsError {
		t.Fatalf("search_expenses sort_by=amount failed: %+v", body)
	}
	if strings.Contains(res.Content[0].Text, "Hidden Old Yacht") || strings.Contains(res.Content[0].Text, "/api/attachments/") {
		t.Fatalf("search_expenses leaked out-of-window expense or receipt_uri: %s", res.Content[0].Text)
	}
	if body["sort_by"] != "amount" || int(body["total_count"].(float64)) != 5 {
		t.Fatalf("expected sort_by=amount total_count=5, got %+v", body)
	}

	// Verify exact server-computed summary across all 5 matched visible items (3 expenses = $120, 1 confirmed refund = $20, 1 pending refund = $15, net = $100).
	summary := body["summary"].(map[string]any)
	if int(summary["matched_count"].(float64)) != 5 || int(summary["expense_count"].(float64)) != 3 || int(summary["refund_count"].(float64)) != 2 {
		t.Fatalf("unexpected summary counts: %+v", summary)
	}
	if int64(summary["gross_total_minor"].(float64)) != 12000 || summary["gross_total"] != "$120.00" {
		t.Fatalf("unexpected gross_total: %+v", summary)
	}
	if int64(summary["refunds_total_minor"].(float64)) != 2000 || summary["refunds_total"] != "$20.00" {
		t.Fatalf("unexpected refunds_total: %+v", summary)
	}
	if int64(summary["pending_refunds_total_minor"].(float64)) != 1500 || summary["pending_refunds_total"] != "$15.00" {
		t.Fatalf("unexpected pending_refunds_total: %+v", summary)
	}
	if int64(summary["net_total_minor"].(float64)) != 10000 || summary["net_total"] != "$100.00" {
		t.Fatalf("unexpected net_total: %+v", summary)
	}
	if len(summary["by_category"].([]any)) != 3 || len(summary["by_payer"].([]any)) != 2 {
		t.Fatalf("expected 3 categories & 2 payers in summary, got %+v", summary)
	}

	// Page 1 items: $80 Sonic Fiber, $30 Local Market. Check metadata-audit fields on Sonic Fiber!
	items1 := body["items"].([]any)
	if len(items1) != 2 {
		t.Fatalf("expected 2 items on page 1, got %d", len(items1))
	}
	i0 := items1[0].(map[string]any)
	if i0["id"] != exp80ID || int64(i0["amount_minor"].(float64)) != 8000 {
		t.Fatalf("expected exp80ID first (8000), got %+v", i0)
	}
	if i0["has_receipt"] != true || int(i0["comment_count"].(float64)) != 1 || int(i0["refund_count"].(float64)) != 1 || i0["recurring_rule_id"] != rule.ID {
		t.Fatalf("expected audit fields has_receipt=true comment_count=1 refund_count=1 recurring_rule_id=%s, got %+v", rule.ID, i0)
	}
	i1 := items1[1].(map[string]any)
	if int64(i1["amount_minor"].(float64)) != 3000 || i1["has_receipt"] != false || int(i1["comment_count"].(float64)) != 0 || int(i1["refund_count"].(float64)) != 0 {
		t.Fatalf("unexpected second item: %+v", i1)
	}

	// Cross-sort cursor must be rejected.
	amtCursor := body["next_cursor"].(string)
	badCurRes, badCurBody := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id": groupID,
		"sort_by":  "date",
		"cursor":   amtCursor,
	})
	if !badCurRes.IsError || badCurBody["error"] != "validation_error" {
		t.Fatalf("mismatched sort_by cursor expected validation_error, got isError=%v body=%+v", badCurRes.IsError, badCurBody)
	}

	// Page 2 with sort_by="amount" returns $20 refund (with visible parent_expense_id), $15 refund (parent_expense_id omitted!), $10 Boba Shop.
	res2, body2 := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id": groupID,
		"sort_by":  "amount",
		"limit":    5,
		"cursor":   amtCursor,
	})
	if res2.IsError {
		t.Fatalf("page 2 sort_by=amount failed: %+v", body2)
	}
	items2 := body2["items"].([]any)
	if len(items2) != 3 {
		t.Fatalf("expected 3 remaining items on page 2, got %d: %+v", len(items2), items2)
	}
	rfVisible := items2[0].(map[string]any)
	rfHiddenParent := items2[1].(map[string]any)
	exp10 := items2[2].(map[string]any)
	if rfVisible["item_type"] != "refund" || rfVisible["parent_expense_id"] != exp80ID || rfVisible["refund_status"] != "confirmed" || rfVisible["note"] != "2-day outage" {
		t.Fatalf("unexpected visible-parent refund item: %+v", rfVisible)
	}
	if rfHiddenParent["item_type"] != "refund" || rfHiddenParent["refund_status"] != "pending" {
		t.Fatalf("unexpected hidden-parent refund item: %+v", rfHiddenParent)
	}
	if _, hasParentID := rfHiddenParent["parent_expense_id"]; hasParentID {
		t.Fatalf("refund with out-of-window parent must NOT expose parent_expense_id: %+v", rfHiddenParent)
	}
	if exp10["item_type"] != "expense" || int64(exp10["amount_minor"].(float64)) != 1000 {
		t.Fatalf("unexpected last item: %+v", exp10)
	}
}

func TestMCPCheckDuplicateExpensesBatch(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
	today := time.Now().UTC().Format("2006-01-02")

	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Old Landlord",
		"expense_date":    oldDate,
		"amount_minor":    120000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 60000, settleDate)

	recentID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Blue Bottle",
		"expense_date":    today,
		"amount_minor":    1250,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})

	// 1. Mixed batch: visible duplicate + new + out-of-window-redacted + invalid candidate.
	res, body := h.callTool(t, h.alexToken, "check_duplicate_expenses", map[string]any{
		"group_id": groupID,
		"candidates": []map[string]any{
			{"date": today, "amount": "12.50", "payee": "Blue Bottle"},
			{"date": today, "amount": "99.99", "payee": "Unique Cafe"},
			{"date": oldDate, "amount": "1200.00", "payee": "Rent check"},
			{"date": today, "amount": "-5.00", "payee": "Invalid"},
		},
	})
	if res.IsError {
		t.Fatalf("check_duplicate_expenses batch failed: %+v", body)
	}
	if strings.Contains(res.Content[0].Text, "Secret Old Landlord") {
		t.Fatalf("check_duplicate_expenses leaked out-of-window payee: %s", res.Content[0].Text)
	}
	results := body["results"].([]any)
	if len(results) != 4 {
		t.Fatalf("expected 4 results, got %d", len(results))
	}
	r0 := results[0].(map[string]any)
	r1 := results[1].(map[string]any)
	r2 := results[2].(map[string]any)
	r3 := results[3].(map[string]any)
	if r0["has_matches"] != true || r0["matches"].([]any)[0].(map[string]any)["expense_id"] != recentID {
		t.Fatalf("result[0] expected visible match %s, got %+v", recentID, r0)
	}
	if r1["has_matches"] != false || len(r1["matches"].([]any)) != 0 {
		t.Fatalf("result[1] expected no matches, got %+v", r1)
	}
	if r2["has_matches"] != true || r2["matches"].([]any)[0].(map[string]any)["outside_mcp_window"] != true {
		t.Fatalf("result[2] expected redacted outside_mcp_window match, got %+v", r2)
	}
	if r3["status"] != "failed" || r3["error"] != "validation_error" {
		t.Fatalf("result[3] expected failed validation_error, got %+v", r3)
	}
	sum := body["summary"].(map[string]any)
	if int(sum["total"].(float64)) != 4 || int(sum["with_matches"].(float64)) != 2 || int(sum["without_matches"].(float64)) != 1 || int(sum["failed"].(float64)) != 1 {
		t.Fatalf("unexpected batch check_duplicate_expenses summary: %+v", sum)
	}

	// 2. Empty and >25 candidates rejected.
	tooMany := make([]map[string]any, maxMCPBatchSize+1)
	for i := range tooMany {
		tooMany[i] = map[string]any{"date": today, "amount": "1.00", "payee": "X"}
	}
	h.callToolExpectRejected(t, h.alexToken, "check_duplicate_expenses", map[string]any{"group_id": groupID, "candidates": []map[string]any{}}, "minItems")
	h.callToolExpectRejected(t, h.alexToken, "check_duplicate_expenses", map[string]any{"group_id": groupID, "candidates": tooMany}, "maxItems")
}

func TestMCPUpdateAndDeleteRefunds(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	privateGroup := mustCreateGroup(t, h, h.sam.ID, "Sam Private", "USD", nil)

	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
	recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

	oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Old Flight",
		"expense_date":    oldDate,
		"amount_minor":    20000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	// Seed a refund on oldExpID (settled by settleDate) and a second unsnapshotted refund on oldExpID.
	oldRfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, oldExpID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 4000,
		"status":       "confirmed",
		"refund_date":  oldDate,
		"description":  "Secret Old Refund",
	})
	if oldRfRec.Code != http.StatusOK && oldRfRec.Code != http.StatusCreated {
		t.Fatalf("seed old refund failed: %d %s", oldRfRec.Code, oldRfRec.Body.String())
	}
	oldRfID := mustExtractJSONField(t, oldRfRec.Body.Bytes(), "id")

	// Settle oldExpID ($200) - oldRf ($40) => Sam owes $80 (8000).
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 8000, settleDate)

	// Private group refund for cross-group IDOR testing.
	privExpID := mustCreateExpense(t, h, h.sam.ID, privateGroup, map[string]any{
		"payee":           "Sam Secret Jacket",
		"expense_date":    recentDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
		"participants":    []string{h.sam.ID},
	})
	privRfRec := h.apiPost(t, h.sam.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", privateGroup, privExpID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 2000,
		"status":       "confirmed",
		"refund_date":  recentDate,
		"description":  "Sam Secret Refund",
	})
	if privRfRec.Code != http.StatusOK && privRfRec.Code != http.StatusCreated {
		t.Fatalf("seed private refund failed: %d %s", privRfRec.Code, privRfRec.Body.String())
	}
	privRfID := mustExtractJSONField(t, privRfRec.Body.Bytes(), "id")

	// Recent in-window expense ($100 equal -> Sam owes $50) + pending proportional refund ($10).
	recentExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Target Run",
		"expense_date":    recentDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	addRfRes, addRfBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{{
			"expense_id":  recentExpID,
			"mode":        "proportional",
			"amount":      "10.00",
			"status":      "pending",
			"date":        recentDate,
			"description": "Pending return",
		}},
	})
	if addRfRes.IsError {
		t.Fatalf("add_refunds failed: %+v", addRfBody)
	}
	recentRfID := addRfBody["results"].([]any)[0].(map[string]any)["refund_id"].(string)

	// 1. update_refunds: duplicate refund_id rejected; >25 rejected.
	dupRes, dupBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{"refund_id": recentRfID, "note": "a"},
			{"refund_id": " " + recentRfID + " ", "note": "b"},
		},
	})
	if !dupRes.IsError || dupBody["error"] != "validation_error" {
		t.Fatalf("update_refunds duplicate refund_id expected validation_error, got isError=%v body=%+v", dupRes.IsError, dupBody)
	}
	tooManyUpd := make([]map[string]any, maxMCPBatchSize+1)
	for i := range tooManyUpd {
		tooManyUpd[i] = map[string]any{"refund_id": fmt.Sprintf("rf_%d", i), "note": "x"}
	}
	h.callToolExpectRejected(t, h.alexToken, "update_refunds", map[string]any{"group_id": groupID, "updates": tooManyUpd}, "maxItems")

	// 2. Mixed update_refunds: confirm + bump amount to $20.00, out-of-window refund, cross-group refund.
	updRes, updBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{"refund_id": recentRfID, "status": "confirmed", "amount": "20.00", "description": "Confirmed return", "note": "received"},
			{"refund_id": oldRfID, "note": "hacked"},
			{"refund_id": privRfID, "note": "idor"},
		},
	})
	if updRes.IsError {
		t.Fatalf("update_refunds mixed failed: %+v", updBody)
	}
	for _, leak := range []string{"Secret Old Flight", "Secret Old Refund", "Sam Secret Jacket", "Sam Secret Refund"} {
		if strings.Contains(updRes.Content[0].Text, leak) {
			t.Fatalf("update_refunds leaked %q: %s", leak, updRes.Content[0].Text)
		}
	}
	updResults := updBody["results"].([]any)
	u0 := updResults[0].(map[string]any)
	u1 := updResults[1].(map[string]any)
	u2 := updResults[2].(map[string]any)
	if u0["status"] != "updated" {
		t.Fatalf("expected u0 updated, got %+v", u0)
	}
	rfObj := u0["refund"].(map[string]any)
	if rfObj["refund_status"] != "confirmed" || int64(rfObj["amount_minor"].(float64)) != 2000 || rfObj["description"] != "Confirmed return" {
		t.Fatalf("unexpected updated refund payload: %+v", rfObj)
	}
	if u1["status"] != "outside_mcp_window" || u1["url"] == "" {
		t.Fatalf("expected u1 outside_mcp_window with url, got %+v", u1)
	}
	if u2["status"] != "failed" || u2["error"] != "not_found" {
		t.Fatalf("expected u2 cross-group not_found, got %+v", u2)
	}
	uSum := updBody["summary"].(map[string]any)
	if int(uSum["total"].(float64)) != 3 || int(uSum["updated"].(float64)) != 1 || int(uSum["outside_mcp_window"].(float64)) != 1 || int(uSum["failed"].(float64)) != 1 {
		t.Fatalf("unexpected update_refunds summary: %+v", uSum)
	}

	// Confirm balance reflects $100 expense - $20 confirmed refund => Sam owes $40 (Alex +4000).
	sumRes, sumBody := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": groupID})
	if sumRes.IsError || int64(sumBody["your_balance_minor"].(float64)) != 4000 {
		t.Fatalf("expected Alex balance +4000 after $20 refund update, got isError=%v body=%+v", sumRes.IsError, sumBody)
	}

	// 3. delete_refunds: deduped recent refund + out-of-window refund + cross-group refund.
	delRes, delBody := h.callTool(t, h.alexToken, "delete_refunds", map[string]any{
		"group_id":   groupID,
		"refund_ids": []string{recentRfID, oldRfID, recentRfID, privRfID},
	})
	if delRes.IsError {
		t.Fatalf("delete_refunds failed: %+v", delBody)
	}
	for _, leak := range []string{"Secret Old Flight", "Secret Old Refund", "Sam Secret Jacket", "Sam Secret Refund"} {
		if strings.Contains(delRes.Content[0].Text, leak) {
			t.Fatalf("delete_refunds leaked %q: %s", leak, delRes.Content[0].Text)
		}
	}
	delResults := delBody["results"].([]any)
	if len(delResults) != 3 {
		t.Fatalf("expected 3 deduplicated delete_refunds results, got %d: %+v", len(delResults), delResults)
	}
	if delResults[0].(map[string]any)["status"] != "deleted" {
		t.Fatalf("expected delResults[0]=deleted, got %+v", delResults[0])
	}
	if delResults[1].(map[string]any)["status"] != "outside_mcp_window" || delResults[1].(map[string]any)["url"] == "" {
		t.Fatalf("expected delResults[1]=outside_mcp_window with url, got %+v", delResults[1])
	}
	if delResults[2].(map[string]any)["status"] != "failed" || delResults[2].(map[string]any)["error"] != "not_found" {
		t.Fatalf("expected delResults[2]=failed/not_found, got %+v", delResults[2])
	}

	// Confirm DB soft-deleted recentRfID and balance restored to +5000.
	rfRow, err := h.queries.GetRefundInGroup(ctx, sqlc.GetRefundInGroupParams{ID: recentRfID, GroupID: groupID})
	if err != nil || !rfRow.DeletedAt.Valid {
		t.Fatalf("expected recentRfID soft-deleted, got row=%+v err=%v", rfRow, err)
	}
	sumRes2, sumBody2 := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": groupID})
	if sumRes2.IsError || int64(sumBody2["your_balance_minor"].(float64)) != 5000 {
		t.Fatalf("expected Alex balance restored to +5000 after delete_refunds, got isError=%v body=%+v", sumRes2.IsError, sumBody2)
	}

	// 4. Settled refund within window returns conflict on delete_refunds.
	settledRfAdd, settledRfBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{{
			"expense_id":  recentExpID,
			"mode":        "proportional",
			"amount":      "10.00",
			"status":      "confirmed",
			"date":        recentDate,
			"description": "Will be settled",
		}},
	})
	if settledRfAdd.IsError {
		t.Fatalf("add_refunds failed: %+v", settledRfBody)
	}
	settledRfID := settledRfBody["results"].([]any)[0].(map[string]any)["refund_id"].(string)
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 4500, recentDate)
	confDelRes, confDelBody := h.callTool(t, h.alexToken, "delete_refunds", map[string]any{
		"group_id":   groupID,
		"refund_ids": []string{settledRfID},
	})
	if confDelRes.IsError {
		t.Fatalf("delete_refunds on settled refund expected per-item conflict, got isError=true body=%+v", confDelBody)
	}
	c0 := confDelBody["results"].([]any)[0].(map[string]any)
	if c0["status"] != "failed" || c0["error"] != "conflict" {
		t.Fatalf("expected per-item conflict on settled refund delete, got %+v", c0)
	}

	tooManyDel := make([]string, maxMCPBatchSize+1)
	for i := range tooManyDel {
		tooManyDel[i] = fmt.Sprintf("rf_%d", i)
	}
	h.callToolExpectRejected(t, h.alexToken, "delete_refunds", map[string]any{"group_id": groupID, "refund_ids": tooManyDel}, "maxItems")
}

func TestMCPDeleteSettlementWindowAndUndo(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	privateGroup := mustCreateGroup(t, h, h.sam.ID, "Sam Private", "USD", nil)

	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	midDate := time.Now().UTC().AddDate(0, 0, -10).Format("2006-01-02")
	recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

	// 1. Partial settlement (0 checkpoints) undone cleanly.
	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Dinner",
		"expense_date":    recentDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	partialRes, partialBody := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
		"group_id":    groupID,
		"from_member": "Sam",
		"to_member":   "Alex",
		"amount":      "20.00",
		"date":        recentDate,
	})
	if partialRes.IsError {
		t.Fatalf("record partial settlement failed: %+v", partialBody)
	}
	partialID := partialBody["id"].(string)

	undoPartialRes, undoPartialBody := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
		"group_id":      groupID,
		"settlement_id": partialID,
	})
	if undoPartialRes.IsError || undoPartialBody["status"] != "deleted" {
		t.Fatalf("delete_settlement partial failed: isError=%v body=%+v", undoPartialRes.IsError, undoPartialBody)
	}
	sumAfterPartial, sumBodyPartial := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": groupID})
	if sumAfterPartial.IsError || int64(sumBodyPartial["your_balance_minor"].(float64)) != 5000 {
		t.Fatalf("expected balance restored to +5000 after undoing partial settlement, got %+v", sumBodyPartial)
	}

	// 2. Full settlement (with checkpoints) undone cleanly, removing checkpoints and logging settlement_deleted.
	fullRes, fullBody := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
		"group_id":    groupID,
		"from_member": "Sam",
		"to_member":   "Alex",
		"amount":      "50.00",
		"date":        recentDate,
	})
	if fullRes.IsError {
		t.Fatalf("record full settlement failed: %+v", fullBody)
	}
	fullID := fullBody["id"].(string)
	undoFullRes, undoFullBody := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
		"group_id":      groupID,
		"settlement_id": fullID,
	})
	if undoFullRes.IsError || undoFullBody["status"] != "deleted" {
		t.Fatalf("delete_settlement full failed: isError=%v body=%+v", undoFullRes.IsError, undoFullBody)
	}
	if len(undoFullBody["removed_checkpoints"].([]any)) == 0 {
		t.Fatalf("expected removed_checkpoints non-empty for full settlement undo: %+v", undoFullBody)
	}
	cps, err := h.queries.ListGroupCheckpoints(ctx, groupID)
	if err != nil || len(cps) != 0 {
		t.Fatalf("expected 0 checkpoints after undoing sole full settlement, got %d (err=%v)", len(cps), err)
	}
	sumAfterFull, sumBodyFull := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": groupID})
	if sumAfterFull.IsError || int64(sumBodyFull["your_balance_minor"].(float64)) != 5000 {
		t.Fatalf("expected balance restored to +5000 after undoing full settlement, got %+v", sumBodyFull)
	}

	// 3. Old historical checkpoint (>40d) rejected with outside_mcp_window once a newer checkpoint exists;
	// while an older (>40d) checkpoint that IS the caller's latest checkpoint (open-cycle boundary) is allowed.
	g2 := mustCreateGroup(t, h, h.alex.ID, "History Group", "USD", []string{h.sam.ID})
	mustCreateExpense(t, h, h.alex.ID, g2, map[string]any{
		"payee":           "Old Trip",
		"expense_date":    oldDate,
		"amount_minor":    6000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	oldStRes, oldStBody := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
		"group_id":    g2,
		"from_member": "Sam",
		"to_member":   "Alex",
		"amount":      "30.00",
		"date":        oldDate,
		"note":        "Secret Historical Settlement Note",
	})
	if oldStRes.IsError {
		t.Fatalf("seed old settlement failed: %+v", oldStBody)
	}
	oldStID := oldStBody["id"].(string)
	// Backdate settlement created_at and user_checkpoints created_at to 60 days ago.
	oldCreatedTS := time.Now().UTC().AddDate(0, 0, -60).Format(time.RFC3339)
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE settlements SET created_at = ? WHERE id = ?`, oldCreatedTS, oldStID); err != nil {
		t.Fatalf("backdate settlement: %v", err)
	}
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE user_checkpoints SET created_at = ? WHERE settlement_id = ?`, oldCreatedTS, oldStID); err != nil {
		t.Fatalf("backdate checkpoints: %v", err)
	}

	// Add a second recent expense & settlement so oldStID is no longer the caller's latest checkpoint.
	mustCreateExpense(t, h, h.alex.ID, g2, map[string]any{
		"payee":           "Mid Dinner",
		"expense_date":    midDate,
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	midStRes, midStBody := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
		"group_id":    g2,
		"from_member": "Sam",
		"to_member":   "Alex",
		"amount":      "20.00",
		"date":        midDate,
	})
	if midStRes.IsError {
		t.Fatalf("seed mid settlement failed: %+v", midStBody)
	}
	midStID := midStBody["id"].(string)

	// Trying to delete oldStID (outside rolling window AND superseded by midStID) returns outside_mcp_window with zero leakage.
	outRes, outBody := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
		"group_id":      g2,
		"settlement_id": oldStID,
	})
	if !outRes.IsError || outBody["error"] != "outside_mcp_window" || outBody["url"] == "" {
		t.Fatalf("expected outside_mcp_window for old historical settlement, got isError=%v body=%+v", outRes.IsError, outBody)
	}
	if strings.Contains(outRes.Content[0].Text, "Secret Historical Settlement Note") {
		t.Fatalf("delete_settlement leaked out-of-window settlement note: %s", outRes.Content[0].Text)
	}

	// Add a third recent settlement so midStID (in-window) has a newer checkpoint -> conflict.
	mustCreateExpense(t, h, h.alex.ID, g2, map[string]any{
		"payee":           "Recent Lunch",
		"expense_date":    recentDate,
		"amount_minor":    2000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	recentStRes, recentStBody := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
		"group_id":    g2,
		"from_member": "Sam",
		"to_member":   "Alex",
		"amount":      "10.00",
		"date":        recentDate,
	})
	if recentStRes.IsError {
		t.Fatalf("seed recent settlement failed: %+v", recentStBody)
	}
	recentStID := recentStBody["id"].(string)

	confRes, confBody := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
		"group_id":      g2,
		"settlement_id": midStID,
	})
	if !confRes.IsError || confBody["error"] != "conflict" {
		t.Fatalf("expected conflict when deleting older in-window checkpoint, got isError=%v body=%+v", confRes.IsError, confBody)
	}

	// Undo recentStID and midStID cleanly -> now oldStID IS the caller's latest checkpoint (open-cycle boundary), so deleting it succeeds!
	for _, id := range []string{recentStID, midStID, oldStID} {
		r, b := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
			"group_id":      g2,
			"settlement_id": id,
		})
		if r.IsError || b["status"] != "deleted" {
			t.Fatalf("expected sequential undo of %s to succeed, got isError=%v body=%+v", id, r.IsError, b)
		}
	}

	// 4. Cross-group settlement ID (real settlement in a separate group) returns not_found with zero leakage.
	casey, err := h.queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID:        "u_casey_st",
		Email:     "casey@example.com",
		Name:      "Casey",
		CreatedAt: db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create casey: %v", err)
	}
	samCaseyGroup := mustCreateGroup(t, h, h.sam.ID, "Sam Casey Group", "USD", []string{casey.ID})
	mustCreateExpense(t, h, h.sam.ID, samCaseyGroup, map[string]any{
		"payee":           "Sam Casey Trip",
		"expense_date":    recentDate,
		"amount_minor":    4000,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
		"participants":    []string{h.sam.ID, casey.ID},
	})
	otherStID := mustSettle(t, h, h.sam.ID, samCaseyGroup, casey.ID, h.sam.ID, 2000, recentDate)
	notFoundRes, notFoundBody := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
		"group_id":      groupID,
		"settlement_id": otherStID,
	})
	if !notFoundRes.IsError || notFoundBody["error"] != "not_found" {
		t.Fatalf("expected not_found for cross-group settlement_id, got isError=%v body=%+v", notFoundRes.IsError, notFoundBody)
	}
	_ = privateGroup
}

func mustExtractJSONField(t *testing.T, raw []byte, key string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal json: %v body=%s", err, string(raw))
	}
	v, ok := m[key].(string)
	if !ok || v == "" {
		t.Fatalf("expected non-empty string field %q in %+v", key, m)
	}
	return v
}

func TestMCPSkipRecurringBill(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	otherGroup := mustCreateGroup(t, h, h.sam.ID, "Sam Private", "USD", nil)

	rule, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rec_skip_1",
		GroupID:         groupID,
		Payee:           "Streaming Plan",
		Description:     "Monthly TV",
		Icon:            "tv",
		Category:        "Entertainment",
		TagsJson:        "[]",
		AmountMinor:     1500,
		Currency:        "USD",
		PaidByUserID:    h.alex.ID,
		SplitMode:       "equal",
		SplitConfigJson: "{}",
		Frequency:       "monthly",
		DayOfMonth:      15,
		NextRunDate:     "2026-12-15",
		Active:          1,
		CreatedBy:       h.alex.ID,
		CreatedAt:       db.NowRFC3339(),
		UpdatedAt:       db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create recurring rule: %v", err)
	}
	privRule, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rec_priv_1",
		GroupID:         otherGroup,
		Payee:           "Sam Secret Sub",
		Description:     "Private",
		Icon:            "tv",
		Category:        "Entertainment",
		TagsJson:        "[]",
		AmountMinor:     1000,
		Currency:        "USD",
		PaidByUserID:    h.sam.ID,
		SplitMode:       "equal",
		SplitConfigJson: "{}",
		Frequency:       "monthly",
		DayOfMonth:      1,
		NextRunDate:     "2026-12-01",
		Active:          1,
		CreatedBy:       h.sam.ID,
		CreatedAt:       db.NowRFC3339(),
		UpdatedAt:       db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create private recurring rule: %v", err)
	}

	// 1. Skip with omitted expected_run_date advances 2026-12-15 -> 2027-01-15.
	res1, body1 := h.callTool(t, h.alexToken, "skip_recurring_bill", map[string]any{
		"group_id": groupID,
		"rule_id":  rule.ID,
	})
	if res1.IsError || body1["status"] != "skipped" || body1["skipped_run_date"] != "2026-12-15" {
		t.Fatalf("skip_recurring_bill (omitted expected_run_date) failed: isError=%v body=%+v", res1.IsError, body1)
	}
	if body1["rule"].(map[string]any)["next_run_date"] != "2027-01-15" {
		t.Fatalf("expected next_run_date=2027-01-15, got %+v", body1["rule"])
	}

	// 2. Skip with explicit matching expected_run_date advances 2027-01-15 -> 2027-02-15.
	res2, body2 := h.callTool(t, h.alexToken, "skip_recurring_bill", map[string]any{
		"group_id":          groupID,
		"rule_id":           rule.ID,
		"expected_run_date": "2027-01-15",
	})
	if res2.IsError || body2["rule"].(map[string]any)["next_run_date"] != "2027-02-15" {
		t.Fatalf("skip_recurring_bill (explicit expected_run_date) failed: isError=%v body=%+v", res2.IsError, body2)
	}

	// 3. Stale expected_run_date returns conflict.
	staleRes, staleBody := h.callTool(t, h.alexToken, "skip_recurring_bill", map[string]any{
		"group_id":          groupID,
		"rule_id":           rule.ID,
		"expected_run_date": "2026-12-15",
	})
	if !staleRes.IsError || staleBody["error"] != "conflict" {
		t.Fatalf("stale skip_recurring_bill expected conflict, got isError=%v body=%+v", staleRes.IsError, staleBody)
	}

	// 4. Cross-group rule_id inside valid group_id returns not_found with zero leakage.
	idorRes, idorBody := h.callTool(t, h.alexToken, "skip_recurring_bill", map[string]any{
		"group_id": groupID,
		"rule_id":  privRule.ID,
	})
	if !idorRes.IsError || idorBody["error"] != "not_found" {
		t.Fatalf("cross-group skip_recurring_bill expected not_found, got isError=%v body=%+v", idorRes.IsError, idorBody)
	}
	if strings.Contains(idorRes.Content[0].Text, "Sam Secret Sub") {
		t.Fatalf("cross-group skip_recurring_bill leaked private payee: %s", idorRes.Content[0].Text)
	}
}

func TestMCPAddCommentsAndReadOnlyScopeMatrix(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	privateGroup := mustCreateGroup(t, h, h.sam.ID, "Sam Private", "USD", nil)

	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
	recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

	oldID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Old Expense",
		"expense_date":    oldDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 5000, settleDate)

	recentID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Grocer",
		"expense_date":    recentDate,
		"amount_minor":    2500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	privExpID := mustCreateExpense(t, h, h.sam.ID, privateGroup, map[string]any{
		"payee":           "Sam Secret Item",
		"expense_date":    recentDate,
		"amount_minor":    2000,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
		"participants":    []string{h.sam.ID},
	})

	// 1. Mixed batch add_comments: valid + empty + control char + out-of-window + cross-group.
	res, body := h.callTool(t, h.alexToken, "add_comments", map[string]any{
		"group_id": groupID,
		"comments": []map[string]any{
			{"expense_id": recentID, "body": "Split looks right!"},
			{"expense_id": recentID, "body": "   "},
			{"expense_id": recentID, "body": "bad\x00comment"},
			{"expense_id": oldID, "body": "Commenting on old item"},
			{"expense_id": privExpID, "body": "IDOR comment"},
		},
	})
	if res.IsError {
		t.Fatalf("add_comments mixed batch failed: %+v", body)
	}
	for _, leak := range []string{"Secret Old Expense", "Sam Secret Item"} {
		if strings.Contains(res.Content[0].Text, leak) {
			t.Fatalf("add_comments leaked %q: %s", leak, res.Content[0].Text)
		}
	}
	results := body["results"].([]any)
	if len(results) != 5 {
		t.Fatalf("expected 5 results, got %d", len(results))
	}
	if results[0].(map[string]any)["status"] != "created" || results[0].(map[string]any)["comment_id"] == "" {
		t.Fatalf("result[0] expected created, got %+v", results[0])
	}
	if results[1].(map[string]any)["status"] != "failed" || results[1].(map[string]any)["error"] != "validation_error" {
		t.Fatalf("result[1] expected failed validation_error, got %+v", results[1])
	}
	if results[2].(map[string]any)["status"] != "failed" || results[2].(map[string]any)["error"] != "validation_error" {
		t.Fatalf("result[2] expected failed validation_error, got %+v", results[2])
	}
	if results[3].(map[string]any)["status"] != "outside_mcp_window" || results[3].(map[string]any)["url"] == "" {
		t.Fatalf("result[3] expected outside_mcp_window with url, got %+v", results[3])
	}
	if results[4].(map[string]any)["status"] != "failed" || results[4].(map[string]any)["error"] != "not_found" {
		t.Fatalf("result[4] expected cross-group not_found, got %+v", results[4])
	}
	sum := body["summary"].(map[string]any)
	if int(sum["total"].(float64)) != 5 || int(sum["created"].(float64)) != 1 || int(sum["outside_mcp_window"].(float64)) != 1 || int(sum["failed"].(float64)) != 3 {
		t.Fatalf("unexpected add_comments summary: %+v", sum)
	}

	// >25 rejected.
	tooMany := make([]map[string]any, maxMCPBatchSize+1)
	for i := range tooMany {
		tooMany[i] = map[string]any{"expense_id": recentID, "body": "hi"}
	}
	h.callToolExpectRejected(t, h.alexToken, "add_comments", map[string]any{"group_id": groupID, "comments": tooMany}, "maxItems")

	// 2. Read-only token must be rejected with insufficient_scope for ALL 13 write tools.
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))
	writeCases := []struct {
		name string
		args map[string]any
	}{
		{"add_expenses", map[string]any{"group_id": groupID, "expenses": []map[string]any{{"payee": "X", "amount": "5.00", "paid_by": "Alex"}}}},
		{"update_expenses", map[string]any{"group_id": groupID, "updates": []map[string]any{{"expense_id": recentID, "payee": "Y"}}}},
		{"delete_expenses", map[string]any{"group_id": groupID, "expense_ids": []string{recentID}}},
		{"restore_expenses", map[string]any{"group_id": groupID, "expense_ids": []string{recentID}}},
		{"add_refunds", map[string]any{"group_id": groupID, "refunds": []map[string]any{{"expense_id": recentID, "mode": "full"}}}},
		{"update_refunds", map[string]any{"group_id": groupID, "updates": []map[string]any{{"refund_id": "rf_1", "note": "x"}}}},
		{"delete_refunds", map[string]any{"group_id": groupID, "refund_ids": []string{"rf_1"}}},
		{"record_settlement", map[string]any{"group_id": groupID, "from_member": "Sam", "to_member": "Alex", "amount": "5.00"}},
		{"delete_settlement", map[string]any{"group_id": groupID, "settlement_id": "st_1"}},
		{"confirm_recurring_bill", map[string]any{"group_id": groupID, "rule_id": "r1", "expected_run_date": "2026-12-15"}},
		{"skip_recurring_bill", map[string]any{"group_id": groupID, "rule_id": "r1"}},
		{"update_group_categories", map[string]any{"group_id": groupID, "add": []string{"Pets"}}},
		{"add_comments", map[string]any{"group_id": groupID, "comments": []map[string]any{{"expense_id": recentID, "body": "Hi"}}}},
	}
	if len(writeCases) != 13 {
		t.Fatalf("expected 13 write tool cases, got %d", len(writeCases))
	}
	for _, tc := range writeCases {
		r, b := h.callTool(t, roTok, tc.name, tc.args)
		if !r.IsError || b["error"] != "insufficient_scope" {
			t.Fatalf("read-only %s expected insufficient_scope, got isError=%v body=%+v", tc.name, r.IsError, b)
		}
	}
}
