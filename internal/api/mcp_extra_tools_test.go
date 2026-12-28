package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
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
		"metadata":        map[string]string{"secret_old_meta": "hidden-val"},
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
		"metadata":        map[string]string{"receipt_id": "TJ-42"},
		"expense_date":    recentDate,
		"amount_minor":    4500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})

	// 1. General suggestions must omit out-of-window payees, tags, & metadata keys.
	res, body := h.callTool(t, h.alexToken, "list_suggestions", map[string]any{
		"group_id": groupID,
	})
	if res.IsError {
		t.Fatalf("list_suggestions failed: %+v", body)
	}
	raw := res.Content[0].Text
	if strings.Contains(raw, "Secret Old Clinic") || strings.Contains(raw, "secret-old-tag") || strings.Contains(raw, "secret_old_meta") {
		t.Fatalf("list_suggestions leaked out-of-window payee/tag/metadata key: %s", raw)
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
	metaKeys := body["metadata_keys"].([]any)
	if len(metaKeys) != 1 || metaKeys[0] != "receipt_id" {
		t.Fatalf("expected metadata_keys=[\"receipt_id\"], got %+v", metaKeys)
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
	sqlDB := openTestDB(t)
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

	// 3. Invalid currency (rejected by JSON Schema enum) / date (rejected by handler) rejected.
	badCurrRec := h.postMCP(t, roTok, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "get_fx_rate",
			"arguments": map[string]any{"from": "EUR", "to": "USD"},
		},
	}, nil)
	if badCurrRec.Code != http.StatusOK {
		t.Fatalf("unsupported currency HTTP %d body=%s", badCurrRec.Code, badCurrRec.Body.String())
	}
	var badCurrRPC jsonRPCResp
	if err := json.Unmarshal(badCurrRec.Body.Bytes(), &badCurrRPC); err != nil {
		t.Fatalf("decode unsupported currency rpc: %v", err)
	}
	var badCurrRes mcpToolCallResp
	if err := json.Unmarshal(badCurrRPC.Result, &badCurrRes); err != nil {
		t.Fatalf("decode unsupported currency result: %v", err)
	}
	if !badCurrRes.IsError || len(badCurrRes.Content) == 0 || !strings.Contains(badCurrRes.Content[0].Text, "enum") {
		t.Fatalf("unsupported currency expected schema enum error, got %+v", badCurrRes)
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
	if !confDelRes.IsError || confDelBody["status"] != "failed" {
		t.Fatalf("delete_refunds on settled refund expected isError=true status=failed, got isError=%v body=%+v", confDelRes.IsError, confDelBody)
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

	// 2. Read-only token must be rejected with insufficient_scope for ALL 19 write tools.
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
		{"create_recurring_bills", map[string]any{"group_id": groupID, "bills": []map[string]any{{"payee": "Fiber", "amount": "70.00", "paid_by": "Alex", "next_run_date": "2027-01-15"}}}},
		{"update_recurring_bills", map[string]any{"group_id": groupID, "updates": []map[string]any{{"rule_id": "r1", "amount": "75.00"}}}},
		{"stop_recurring_bills", map[string]any{"group_id": groupID, "rule_ids": []string{"r1"}}},
		{"link_expenses_to_recurring_bill", map[string]any{"group_id": groupID, "rule_id": "r1", "expense_ids": []string{recentID}}},
		{"unlink_expenses_from_recurring_bill", map[string]any{"group_id": groupID, "rule_id": "r1", "expense_ids": []string{recentID}}},
		{"update_group_categories", map[string]any{"group_id": groupID, "add": []string{"Pets"}}},
		{"merge_tags", map[string]any{"group_id": groupID, "source_tags": []string{"old"}, "target_tag": "new"}},
		{"add_comments", map[string]any{"group_id": groupID, "comments": []map[string]any{{"expense_id": recentID, "body": "Hi"}}}},
	}
	if len(writeCases) != 19 {
		t.Fatalf("expected 19 write tool cases, got %d", len(writeCases))
	}
	for _, tc := range writeCases {
		r, b := h.callTool(t, roTok, tc.name, tc.args)
		if !r.IsError || b["error"] != "insufficient_scope" {
			t.Fatalf("read-only %s expected insufficient_scope, got isError=%v body=%+v", tc.name, r.IsError, b)
		}
	}
}

func TestMCPExtraReviewEdgeCases(t *testing.T) {
	t.Run("list_activity_events_fail_closed_edge_cases", func(t *testing.T) {
		ctx := context.Background()
		h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
		groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

		oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
		settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
		recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

		oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Secret Old Internet",
			"expense_date":    oldDate,
			"amount_minor":    6000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 3000, settleDate)

		recentExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Recent Coffee",
			"expense_date":    recentDate,
			"amount_minor":    1000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})

		nowTS := db.NowRFC3339()
		logs := []sqlc.CreateActivityLogParams{
			{
				ID:          "act_rec_created_hidden_src",
				GroupID:     groupID,
				EntityType:  "recurring",
				EntityID:    "rec_1",
				Action:      "recurring_created",
				ActorUserID: h.alex.ID,
				Summary:     "Alex created recurring rule from Secret Old Internet",
				AfterJson:   sql.NullString{String: fmt.Sprintf(`{"source_expense_id":%q}`, oldExpID), Valid: true},
				CreatedAt:   nowTS,
			},
			{
				ID:          "act_rec_linked_malformed",
				GroupID:     groupID,
				EntityType:  "recurring",
				EntityID:    "rec_1",
				Action:      "recurring_linked",
				ActorUserID: h.alex.ID,
				Summary:     "Alex linked recurring rule malformed",
				AfterJson:   sql.NullString{String: `{not-valid-json`, Valid: true},
				CreatedAt:   nowTS,
			},
			{
				ID:          "act_refund_missing_id",
				GroupID:     groupID,
				EntityType:  "expense",
				EntityID:    recentExpID,
				Action:      "refund_created",
				ActorUserID: h.alex.ID,
				Summary:     "Alex recorded refund without refund_id",
				AfterJson:   sql.NullString{String: `{"amount_minor":500}`, Valid: true},
				CreatedAt:   nowTS,
			},
		}
		for _, p := range logs {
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
		raw := res.Content[0].Text
		for _, hidden := range []string{"act_rec_created_hidden_src", "act_rec_linked_malformed", "act_refund_missing_id", "Secret Old Internet"} {
			if strings.Contains(raw, hidden) {
				t.Fatalf("list_activity_events failed to fail-closed on %q: %s", hidden, raw)
			}
		}
	})

	t.Run("update_and_delete_refunds_window_custom_and_deleted_parent", func(t *testing.T) {
		ctx := context.Background()
		h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
		groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

		oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
		settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
		recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

		// 1. Settled out-of-window refund under an adjustment-lifted visible parent returns outside_mcp_window
		// with group ledger URL (never leaking hidden parent expense URL).
		oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Old Hotel",
			"expense_date":    oldDate,
			"amount_minor":    20000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		oldRfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, oldExpID), map[string]any{
			"mode":         "proportional",
			"amount_minor": 4000,
			"status":       "confirmed",
			"refund_date":  oldDate,
			"description":  "Old Settled Refund",
		})
		if oldRfRec.Code != http.StatusOK && oldRfRec.Code != http.StatusCreated {
			t.Fatalf("seed old refund: %d %s", oldRfRec.Code, oldRfRec.Body.String())
		}
		oldRfID := mustExtractJSONField(t, oldRfRec.Body.Bytes(), "id")
		mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 8000, settleDate)

		// Lift oldExpID into caller's open cycle by editing it via REST so it gets an open post-settlement adjustment.
		patchBody, _ := json.Marshal(map[string]any{"amount_minor": 22000})
		patchReq := httptest.NewRequest(http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", groupID, oldExpID), strings.NewReader(string(patchBody)))
		patchReq.Host = "ledger.example.com"
		patchReq.Header.Set("Content-Type", "application/json")
		patchReq.AddCookie(h.sessionCookie(t, h.alex.ID))
		patchRec := httptest.NewRecorder()
		h.router.ServeHTTP(patchRec, patchReq)
		if patchRec.Code != http.StatusOK {
			t.Fatalf("post-settlement edit failed: %d %s", patchRec.Code, patchRec.Body.String())
		}

		wantLedgerURL := fmt.Sprintf("%s/groups/%s/ledger", testMCPPublicURL, groupID)
		updOldRes, updOldBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{{"refund_id": oldRfID, "note": "should fail window"}},
		})
		if !updOldRes.IsError || updOldBody["status"] != "outside_mcp_window" {
			t.Fatalf("update_refunds expected isError=true status=outside_mcp_window, got isError=%v body=%+v", updOldRes.IsError, updOldBody)
		}
		u0 := updOldBody["results"].([]any)[0].(map[string]any)
		if u0["status"] != "outside_mcp_window" || u0["url"] != wantLedgerURL {
			t.Fatalf("expected outside_mcp_window with ledger url %s, got %+v", wantLedgerURL, u0)
		}
		delOldRes, delOldBody := h.callTool(t, h.alexToken, "delete_refunds", map[string]any{
			"group_id":   groupID,
			"refund_ids": []string{oldRfID},
		})
		if !delOldRes.IsError || delOldBody["status"] != "outside_mcp_window" {
			t.Fatalf("delete_refunds expected isError=true status=outside_mcp_window, got isError=%v body=%+v", delOldRes.IsError, delOldBody)
		}
		d0 := delOldBody["results"].([]any)[0].(map[string]any)
		if d0["status"] != "outside_mcp_window" || d0["url"] != wantLedgerURL {
			t.Fatalf("expected delete_refunds outside_mcp_window with ledger url %s, got %+v", wantLedgerURL, d0)
		}

		// 2. custom_credits valid update, amount mismatch (422), duplicate member (validation_error),
		// and full/items mode amount rejection (422).
		expID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Hardware Store",
			"expense_date":    recentDate,
			"amount_minor":    10000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		addCustRes, addCustBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
			"group_id": groupID,
			"refunds": []map[string]any{{
				"expense_id": expID,
				"mode":       "custom",
				"amount":     "20.00",
				"date":       recentDate,
				"custom_credits": []map[string]any{
					{"member": "Alex", "amount": "5.00"},
					{"member": "Sam", "amount": "15.00"},
				},
			}},
		})
		if addCustRes.IsError {
			t.Fatalf("add custom refund failed: %+v", addCustBody)
		}
		custRfID := addCustBody["results"].([]any)[0].(map[string]any)["refund_id"].(string)

		// Valid custom_credits update (omitting amount -> sums via big.Int to $25.00).
		okCustRes, okCustBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
			"group_id": groupID,
			"updates": []map[string]any{{
				"refund_id": custRfID,
				"custom_credits": []map[string]any{
					{"member": "Alex", "amount": "10.00"},
					{"member": "Sam", "amount": "15.00"},
				},
			}},
		})
		if okCustRes.IsError {
			t.Fatalf("valid custom_credits update failed: %+v", okCustBody)
		}
		okCustR0 := okCustBody["results"].([]any)[0].(map[string]any)
		if okCustR0["status"] != "updated" || int64(okCustR0["refund"].(map[string]any)["amount_minor"].(float64)) != 2500 {
			t.Fatalf("expected custom_credits sum=2500, got %+v", okCustR0)
		}

		// Mismatched amount vs custom_credits sum -> validation_error (422).
		misRes, misBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
			"group_id": groupID,
			"updates": []map[string]any{{
				"refund_id": custRfID,
				"amount":    "30.00",
				"custom_credits": []map[string]any{
					{"member": "Alex", "amount": "10.00"},
					{"member": "Sam", "amount": "15.00"},
				},
			}},
		})
		if !misRes.IsError || misBody["status"] != "failed" {
			t.Fatalf("mismatched custom_credits expected isError=true status=failed, got isError=%v body=%+v", misRes.IsError, misBody)
		}
		if misR0 := misBody["results"].([]any)[0].(map[string]any); misR0["status"] != "failed" || misR0["error"] != "validation_error" {
			t.Fatalf("expected validation_error on custom_credits sum mismatch, got %+v", misR0)
		}

		// Duplicate member in custom_credits -> validation_error.
		dupMemRes, dupMemBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
			"group_id": groupID,
			"updates": []map[string]any{{
				"refund_id": custRfID,
				"custom_credits": []map[string]any{
					{"member": "Alex", "amount": "5.00"},
					{"member": "Alex", "amount": "5.00"},
				},
			}},
		})
		if !dupMemRes.IsError || dupMemBody["status"] != "failed" {
			t.Fatalf("dup member custom_credits expected per-item failure, got %+v", dupMemBody)
		}
		if dmR0 := dupMemBody["results"].([]any)[0].(map[string]any); dmR0["status"] != "failed" || dmR0["error"] != "validation_error" {
			t.Fatalf("expected validation_error on duplicate member in custom_credits, got %+v", dmR0)
		}

		// Full-mode refund rejects direct amount edit (422 -> validation_error).
		fullExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Bookshop",
			"expense_date":    recentDate,
			"amount_minor":    3000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		addFullRes, addFullBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
			"group_id": groupID,
			"refunds":  []map[string]any{{"expense_id": fullExpID, "mode": "full", "date": recentDate}},
		})
		if addFullRes.IsError {
			t.Fatalf("add full refund failed: %+v", addFullBody)
		}
		fullRfID := addFullBody["results"].([]any)[0].(map[string]any)["refund_id"].(string)
		fullAmtRes, fullAmtBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{{"refund_id": fullRfID, "amount": "10.00"}},
		})
		if !fullAmtRes.IsError || fullAmtBody["status"] != "failed" {
			t.Fatalf("full refund amount update expected per-item error, got %+v", fullAmtBody)
		}
		if faR0 := fullAmtBody["results"].([]any)[0].(map[string]any); faR0["status"] != "failed" || faR0["error"] != "validation_error" {
			t.Fatalf("expected validation_error for amount edit on full refund, got %+v", faR0)
		}

		// Items-mode refund also rejects direct amount edit (422 -> validation_error).
		itemizedAddRes, itemizedAddBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
			"group_id": groupID,
			"expenses": []map[string]any{{
				"payee":      "Grocery Items",
				"date":       recentDate,
				"paid_by":    "Alex",
				"split_mode": "itemized",
				"items": []map[string]any{
					{"name": "Milk", "amount": "5.00", "quantity": 1, "assigned_to": []string{"Alex", "Sam"}},
					{"name": "Eggs", "amount": "6.00", "quantity": 1, "assigned_to": []string{"Sam"}},
				},
			}},
		})
		if itemizedAddRes.IsError {
			t.Fatalf("add itemized expense failed: %+v", itemizedAddBody)
		}
		itemizedExp := itemizedAddBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)
		itemizedExpID := itemizedExp["id"].(string)
		milkItemID := itemizedExp["items"].([]any)[0].(map[string]any)["id"].(string)
		addItemsRfRes, addItemsRfBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
			"group_id": groupID,
			"refunds": []map[string]any{{
				"expense_id": itemizedExpID,
				"mode":       "items",
				"date":       recentDate,
				"items":      []map[string]any{{"expense_item_id": milkItemID, "quantity": 1}},
			}},
		})
		if addItemsRfRes.IsError {
			t.Fatalf("add items refund failed: %+v", addItemsRfBody)
		}
		itemsRfID := addItemsRfBody["results"].([]any)[0].(map[string]any)["refund_id"].(string)
		itemsAmtRes, itemsAmtBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{{"refund_id": itemsRfID, "amount": "3.00"}},
		})
		if !itemsAmtRes.IsError || itemsAmtBody["status"] != "failed" {
			t.Fatalf("items refund amount update expected per-item error, got %+v", itemsAmtBody)
		}
		if iaR0 := itemsAmtBody["results"].([]any)[0].(map[string]any); iaR0["status"] != "failed" || iaR0["error"] != "validation_error" {
			t.Fatalf("expected validation_error for amount edit on items refund, got %+v", iaR0)
		}

		// 3. pending -> confirmed on a soft-deleted parent returns conflict (409).
		delParentExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Cancelled Order",
			"expense_date":    recentDate,
			"amount_minor":    4000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		pendRes, pendBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
			"group_id": groupID,
			"refunds": []map[string]any{{
				"expense_id": delParentExpID,
				"mode":       "proportional",
				"amount":     "10.00",
				"status":     "pending",
				"date":       recentDate,
			}},
		})
		if pendRes.IsError {
			t.Fatalf("add pending refund failed: %+v", pendBody)
		}
		pendRfID := pendBody["results"].([]any)[0].(map[string]any)["refund_id"].(string)
		// Soft-delete the parent expense directly in DB (or via delete_expenses) while pending refund exists.
		if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET deleted_at = ? WHERE id = ?`, db.NowRFC3339(), delParentExpID); err != nil {
			t.Fatalf("soft-delete parent expense: %v", err)
		}
		confDelParentRes, confDelParentBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{{"refund_id": pendRfID, "status": "confirmed"}},
		})
		if !confDelParentRes.IsError || confDelParentBody["status"] != "failed" {
			t.Fatalf("confirm refund on deleted parent expected per-item conflict, got %+v", confDelParentBody)
		}
		if cdR0 := confDelParentBody["results"].([]any)[0].(map[string]any); cdR0["status"] != "failed" || cdR0["error"] != "conflict" {
			t.Fatalf("expected conflict confirming pending refund on deleted parent, got %+v", cdR0)
		}
	})

	t.Run("search_expenses_ties_summary_hidden_parent_jpy_and_refund_count", func(t *testing.T) {
		h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
		groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

		oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
		settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
		recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

		// Seed two old expenses:
		// - oldHiddenExp: stays out-of-window, gets a recent confirmed refund ($15) -> category buckets into "Other" & get_group_summary omits parent_expense_id!
		// - oldLiftedExp: gets a settled old refund ($10), then post-settlement edited so parent becomes visible while old refund remains hidden -> refund_count MUST be 0!
		oldHiddenExp := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Secret Old Hidden Parent",
			"category":        "Travel",
			"expense_date":    oldDate,
			"amount_minor":    10000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		oldLiftedExp := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Lifted Parent",
			"category":        "Utilities",
			"expense_date":    oldDate,
			"amount_minor":    8000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		oldSettledRfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, oldLiftedExp), map[string]any{
			"mode":         "proportional",
			"amount_minor": 1000,
			"status":       "confirmed",
			"refund_date":  oldDate,
			"description":  "Hidden Old Settled Refund",
		})
		if oldSettledRfRec.Code != http.StatusOK && oldSettledRfRec.Code != http.StatusCreated {
			t.Fatalf("seed old settled refund: %d %s", oldSettledRfRec.Code, oldSettledRfRec.Body.String())
		}
		// Net Sam owes before settlement: 5000 + 4000 - 500 = 8500.
		mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 8500, settleDate)

		// Lift oldLiftedExp via REST post-settlement edit (amount 8000 -> 9000).
		patchBody, _ := json.Marshal(map[string]any{"amount_minor": 9000})
		patchReq := httptest.NewRequest(http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", groupID, oldLiftedExp), strings.NewReader(string(patchBody)))
		patchReq.Host = "ledger.example.com"
		patchReq.Header.Set("Content-Type", "application/json")
		patchReq.AddCookie(h.sessionCookie(t, h.alex.ID))
		patchRec := httptest.NewRecorder()
		h.router.ServeHTTP(patchRec, patchReq)
		if patchRec.Code != http.StatusOK {
			t.Fatalf("lift oldLiftedExp failed: %d %s", patchRec.Code, patchRec.Body.String())
		}

		// Add recent confirmed refund ($15) on out-of-window oldHiddenExp.
		recHiddenParentRf := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, oldHiddenExp), map[string]any{
			"mode":         "proportional",
			"amount_minor": 1500,
			"status":       "confirmed",
			"refund_date":  recentDate,
			"description":  "Late Hidden Parent Refund",
		})
		if recHiddenParentRf.Code != http.StatusOK && recHiddenParentRf.Code != http.StatusCreated {
			t.Fatalf("seed hidden parent refund: %d %s", recHiddenParentRf.Code, recHiddenParentRf.Body.String())
		}

		// Verify get_group_summary omits parent_expense_id on Late Hidden Parent Refund.
		gsRes, gsBody := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": groupID})
		if gsRes.IsError {
			t.Fatalf("get_group_summary failed: %+v", gsBody)
		}
		if strings.Contains(gsRes.Content[0].Text, "Secret Old Hidden Parent") {
			t.Fatalf("get_group_summary leaked hidden parent payee: %s", gsRes.Content[0].Text)
		}
		for _, raw := range gsBody["recent_items"].([]any) {
			it := raw.(map[string]any)
			if it["item_type"] == "refund" && it["description"] == "Late Hidden Parent Refund" {
				if pid, ok := it["parent_expense_id"]; ok && pid != "" {
					t.Fatalf("get_group_summary leaked parent_expense_id on hidden-parent refund: %+v", it)
				}
			}
		}

		// Seed 3 identical-amount ($25.00) expenses to test amount tie-breaking across page boundaries.
		tieIDs := make([]string, 3)
		for i := 0; i < 3; i++ {
			tieIDs[i] = mustCreateExpense(t, h, h.sam.ID, groupID, map[string]any{
				"payee":           fmt.Sprintf("Tie Merchant %d", i),
				"category":        "Groceries",
				"expense_date":    recentDate,
				"amount_minor":    2500,
				"paid_by_user_id": h.sam.ID,
				"split_mode":      "equal",
			})
		}

		// Walk all pages with limit=2, sort_by="amount": assert no skips/dups, identical summary across pages,
		// sum(by_category) == net_total_minor, and oldLiftedExp.refund_count == 0.
		var allItems []map[string]any
		var page1SummaryJSON string
		cursor := ""
		seen := make(map[string]bool)
		for page := 0; page < 10; page++ {
			args := map[string]any{"group_id": groupID, "sort_by": "amount", "limit": 2}
			if cursor != "" {
				args["cursor"] = cursor
			}
			pRes, pBody := h.callTool(t, h.alexToken, "search_expenses", args)
			if pRes.IsError {
				t.Fatalf("search_expenses page %d failed: %+v", page, pBody)
			}
			sumBytes, _ := json.Marshal(pBody["summary"])
			if page == 0 {
				page1SummaryJSON = string(sumBytes)
			} else if string(sumBytes) != page1SummaryJSON {
				t.Fatalf("summary changed between page 0 and page %d:\np0=%s\np%d=%s", page, page1SummaryJSON, page, string(sumBytes))
			}
			for _, raw := range pBody["items"].([]any) {
				it := raw.(map[string]any)
				id := it["id"].(string)
				if seen[id] {
					t.Fatalf("duplicate item %s across amount-sorted pages", id)
				}
				seen[id] = true
				allItems = append(allItems, it)
				if id == oldLiftedExp {
					if int(it["refund_count"].(float64)) != 0 {
						t.Fatalf("expected refund_count=0 (excluding hidden settled refund) on %s, got %+v", oldLiftedExp, it)
					}
				}
			}
			if !pBody["has_more"].(bool) {
				break
			}
			cursor = pBody["next_cursor"].(string)
		}
		if len(allItems) != 5 {
			t.Fatalf("expected 5 total visible items (oldLiftedExp + 3 tie exps + 1 hidden-parent refund), got %d", len(allItems))
		}
		for _, id := range tieIDs {
			if !seen[id] {
				t.Fatalf("tie-break pagination skipped expense %s", id)
			}
		}

		// Verify exact by_category sum == net_total_minor (Utilities 9000 + Groceries 7500 + Other -1500 = 15000) and exact by_payer.
		var sumObj map[string]any
		_ = json.Unmarshal([]byte(page1SummaryJSON), &sumObj)
		netMinor := int64(sumObj["net_total_minor"].(float64))
		if netMinor != 15000 {
			t.Fatalf("expected net_total_minor=15000, got %d (%+v)", netMinor, sumObj)
		}
		var catSum int64
		catTotals := make(map[string]int64)
		for _, raw := range sumObj["by_category"].([]any) {
			c := raw.(map[string]any)
			tot := int64(c["total_minor"].(float64))
			catSum += tot
			catTotals[c["category"].(string)] = tot
		}
		if catSum != netMinor || catTotals["Utilities"] != 9000 || catTotals["Groceries"] != 7500 || catTotals["Other"] != -1500 {
			t.Fatalf("expected sum(by_category)==net_total_minor (15000) with Other=-1500, got sum=%d map=%+v", catSum, catTotals)
		}
		payerTotals := make(map[string]int64)
		for _, raw := range sumObj["by_payer"].([]any) {
			p := raw.(map[string]any)
			payerTotals[p["name"].(string)] = int64(p["total_minor"].(float64))
		}
		if payerTotals["Alex"] != 9000 || payerTotals["Sam"] != 7500 {
			t.Fatalf("unexpected by_payer totals: %+v", payerTotals)
		}

		// Reverse cross-sort cursor rejection: pass date cursor to sort_by="amount".
		dateRes, dateBody := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
			"group_id": groupID,
			"sort_by":  "date",
			"limit":    2,
		})
		if dateRes.IsError || dateBody["next_cursor"].(string) == "" {
			t.Fatalf("date search expected next_cursor, got isError=%v body=%+v", dateRes.IsError, dateBody)
		}
		revRes, revBody := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
			"group_id": groupID,
			"sort_by":  "amount",
			"cursor":   dateBody["next_cursor"].(string),
		})
		if !revRes.IsError || revBody["error"] != "validation_error" {
			t.Fatalf("date cursor with sort_by=amount expected validation_error, got isError=%v body=%+v", revRes.IsError, revBody)
		}

		// JPY formatting in search_expenses summary (zero decimals).
		jpyGroup := mustCreateGroup(t, h, h.alex.ID, "Tokyo", "JPY", []string{h.sam.ID})
		mustCreateExpense(t, h, h.alex.ID, jpyGroup, map[string]any{
			"payee":           "Ichiran Ramen",
			"category":        "Dining",
			"expense_date":    recentDate,
			"amount_minor":    1500,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		jpyRes, jpyBody := h.callTool(t, h.alexToken, "search_expenses", map[string]any{"group_id": jpyGroup})
		if jpyRes.IsError {
			t.Fatalf("JPY search_expenses failed: %+v", jpyBody)
		}
		jpySum := jpyBody["summary"].(map[string]any)
		if jpySum["gross_total"] != "¥1,500" || jpySum["net_total"] != "¥1,500" {
			t.Fatalf("expected JPY zero-decimal summary formatting ¥1,500, got %+v", jpySum)
		}
	})

	t.Run("get_monthly_spending_year_boundary_leap_year_and_12m_cap", func(t *testing.T) {
		h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
		groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

		mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Leap Day Dinner",
			"category":        "Dining",
			"expense_date":    "2024-02-29",
			"amount_minor":    4200,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Nov Groceries",
			"category":        "Groceries",
			"expense_date":    "2025-11-15",
			"amount_minor":    5000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Dec Gift",
			"category":        "Shopping",
			"expense_date":    "2025-12-20",
			"amount_minor":    7500,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Jan Transit",
			"category":        "Travel",
			"expense_date":    "2026-01-10",
			"amount_minor":    3000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Feb Cafe",
			"category":        "Dining",
			"expense_date":    "2026-02-05",
			"amount_minor":    2000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})

		// 1. Leap year single & range (2024-02).
		leapRes, leapBody := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
			"group_id":   groupID,
			"from_month": "2024-02",
			"to_month":   "2024-02",
		})
		if leapRes.IsError || int64(leapBody["totals"].(map[string]any)["net_spend_minor"].(float64)) != 4200 {
			t.Fatalf("leap year 2024-02 failed: isError=%v body=%+v", leapRes.IsError, leapBody)
		}

		// 2. Year-boundary 4-month range (2025-11 -> 2026-02) with programmatic sum(months[]) == totals.
		ybRes, ybBody := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
			"group_id":   groupID,
			"from_month": "2025-11",
			"to_month":   "2026-02",
		})
		if ybRes.IsError || int(ybBody["month_count"].(float64)) != 4 {
			t.Fatalf("year-boundary range failed: isError=%v body=%+v", ybRes.IsError, ybBody)
		}
		var sumGross, sumNet, sumConfRf, sumPendRf int64
		gotMonths := make([]string, 0, 4)
		for _, raw := range ybBody["months"].([]any) {
			m := raw.(map[string]any)
			gotMonths = append(gotMonths, m["month"].(string))
			sumGross += int64(m["gross_spend_minor"].(float64))
			sumNet += int64(m["net_spend_minor"].(float64))
			sumConfRf += int64(m["confirmed_refunds_minor"].(float64))
			sumPendRf += int64(m["pending_refunds_minor"].(float64))
		}
		wantMonths := "2025-11,2025-12,2026-01,2026-02"
		if strings.Join(gotMonths, ",") != wantMonths {
			t.Fatalf("year-boundary months = %v, want %s", gotMonths, wantMonths)
		}
		tot := ybBody["totals"].(map[string]any)
		if sumGross != int64(tot["gross_spend_minor"].(float64)) || sumNet != int64(tot["net_spend_minor"].(float64)) ||
			sumConfRf != int64(tot["confirmed_refunds_minor"].(float64)) || sumPendRf != int64(tot["pending_refunds_minor"].(float64)) ||
			sumNet != 17500 {
			t.Fatalf("months sum != totals: gross=%d net=%d tot=%+v", sumGross, sumNet, tot)
		}

		// 3. Exact 12-month inclusive range OK (2026-01 -> 2026-12), 13-month rejected (2025-12 -> 2026-12).
		ok12Res, ok12Body := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
			"group_id":   groupID,
			"from_month": "2026-01",
			"to_month":   "2026-12",
		})
		if ok12Res.IsError || int(ok12Body["month_count"].(float64)) != 12 {
			t.Fatalf("12-month inclusive range expected ok, got isError=%v body=%+v", ok12Res.IsError, ok12Body)
		}
		bad13Res, bad13Body := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
			"group_id":   groupID,
			"from_month": "2025-12",
			"to_month":   "2026-12",
		})
		if !bad13Res.IsError || bad13Body["error"] != "validation_error" {
			t.Fatalf("13-month range expected validation_error, got isError=%v body=%+v", bad13Res.IsError, bad13Body)
		}
	})

	t.Run("delete_settlement_reconciliation_partial_closing_and_checkpoint_id", func(t *testing.T) {
		ctx := context.Background()
		h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
		groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
		recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

		// 1. Partial S1 ($20) + closing S2 ($30) on $100 expense (Sam owes $50):
		//    - Deleting S1 while closed by S2's checkpoint returns 409 conflict.
		//    - Deleting S2 via its user_checkpoint ID reopens S1 cleanly.
		//    - Deleting S1 then succeeds and restores full +$50 balance.
		expID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Weekend Groceries",
			"expense_date":    recentDate,
			"amount_minor":    10000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		s1Res, s1Body := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
			"group_id":    groupID,
			"from_member": "Sam",
			"to_member":   "Alex",
			"amount":      "20.00",
			"date":        recentDate,
		})
		if s1Res.IsError {
			t.Fatalf("record S1 failed: %+v", s1Body)
		}
		s1ID := s1Body["id"].(string)

		s2Res, s2Body := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
			"group_id":    groupID,
			"from_member": "Sam",
			"to_member":   "Alex",
			"amount":      "30.00",
			"date":        recentDate,
		})
		if s2Res.IsError {
			t.Fatalf("record S2 failed: %+v", s2Body)
		}
		s2ID := s2Body["id"].(string)

		// Post-settlement edit on expID ($100 -> $120) creates an open adjustment anchored on S2's checkpoint!
		updRes, updBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{{"expense_id": expID, "amount": "120.00"}},
		})
		if updRes.IsError {
			t.Fatalf("post-settlement edit failed: %+v", updBody)
		}
		adjsBefore, err := h.queries.ListGroupAdjustments(ctx, groupID)
		if err != nil || len(adjsBefore) == 0 {
			t.Fatalf("expected open post-settlement adjustment before undo, got %d (err=%v)", len(adjsBefore), err)
		}

		// Attempting to delete partial S1 (already closed by S2's checkpoint) returns conflict (409).
		delS1EarlyRes, delS1EarlyBody := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
			"group_id":      groupID,
			"settlement_id": s1ID,
		})
		if !delS1EarlyRes.IsError || delS1EarlyBody["error"] != "conflict" {
			t.Fatalf("expected conflict deleting partial S1 closed by S2, got isError=%v body=%+v", delS1EarlyRes.IsError, delS1EarlyBody)
		}

		// Find a checkpoint ID stamped by S2 and pass THAT checkpoint ID to delete_settlement!
		cps, err := h.queries.ListGroupCheckpoints(ctx, groupID)
		if err != nil || len(cps) == 0 {
			t.Fatalf("expected checkpoints from S2, got %d (err=%v)", len(cps), err)
		}
		var s2CheckpointID string
		for _, cp := range cps {
			if cp.SettlementID == s2ID {
				s2CheckpointID = cp.ID
				break
			}
		}
		if s2CheckpointID == "" {
			t.Fatalf("no checkpoint found for S2 (%s)", s2ID)
		}

		delS2Res, delS2Body := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
			"group_id":      groupID,
			"settlement_id": s2CheckpointID,
		})
		if delS2Res.IsError || delS2Body["status"] != "deleted" || delS2Body["id"] != s2ID {
			t.Fatalf("delete_settlement by checkpoint ID failed: isError=%v body=%+v", delS2Res.IsError, delS2Body)
		}

		// Open adjustment anchored to S2's removed checkpoint must be cleaned up / reconciled to 0!
		adjsAfter, err := h.queries.ListGroupAdjustments(ctx, groupID)
		if err != nil || len(adjsAfter) != 0 {
			t.Fatalf("expected 0 adjustments after undoing S2 (no earlier checkpoint), got %d (err=%v)", len(adjsAfter), err)
		}

		// Now S1 is reopened and deleting S1 succeeds, restoring full +$60 balance (from $120 expense).
		delS1Res, delS1Body := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
			"group_id":      groupID,
			"settlement_id": s1ID,
		})
		if delS1Res.IsError || delS1Body["status"] != "deleted" {
			t.Fatalf("delete reopened S1 failed: isError=%v body=%+v", delS1Res.IsError, delS1Body)
		}
		sumRes, sumBody := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": groupID})
		if sumRes.IsError || int64(sumBody["your_balance_minor"].(float64)) != 6000 {
			t.Fatalf("expected Alex balance +6000 after undoing S2 & S1, got isError=%v body=%+v", sumRes.IsError, sumBody)
		}
	})
}

func TestMCPGetMonthlySpendingInvolvementFilter(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com", "eve@example.com"}, nil, 40)
	eve, err := h.queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID:          db.NewID(),
		Email:       "eve@example.com",
		Name:        "Eve",
		VenmoHandle: "eve-v",
		CreatedAt:   db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create eve user: %v", err)
	}
	groupID := mustCreateGroup(t, h, h.alex.ID, "House MCP", "USD", []string{h.sam.ID, eve.ID})
	mustRef := func(actor, expID string, rfBody map[string]any) {
		t.Helper()
		rec := h.apiPost(t, actor, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, expID), rfBody)
		if rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
			t.Fatalf("seed refund failed: status=%d body=%s", rec.Code, rec.Body.String())
		}
	}

	// Jan: Alex personal ($25, Dining, #alex-jan) + Sam personal ($40, Shopping, #sam-jan) + confirmed refund ($10) on Sam personal.
	_ = mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Alex Shop",
		"category":        "Dining",
		"tags":            []string{"alex-jan"},
		"expense_date":    "2026-01-10",
		"amount_minor":    2500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "personal",
	})
	samJanID := mustCreateExpense(t, h, h.sam.ID, groupID, map[string]any{
		"payee":           "Secret Sam Store",
		"category":        "Shopping",
		"tags":            []string{"sam-jan"},
		"expense_date":    "2026-01-12",
		"amount_minor":    4000,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "personal",
	})
	mustRef(h.sam.ID, samJanID, map[string]any{
		"refund_date":  "2026-01-15",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 1000,
	})

	// Feb: Sam+Eve shared ($50, Travel, #sam-eve-feb) + Alex+Eve shared ($60, Groceries, #alex-eve-feb) + pending refund ($15) on Alex+Eve.
	_ = mustCreateExpense(t, h, h.sam.ID, groupID, map[string]any{
		"payee":           "Secret Sam Eve Flight",
		"category":        "Travel",
		"tags":            []string{"sam-eve-feb"},
		"expense_date":    "2026-02-05",
		"amount_minor":    5000,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
		"participants":    []string{h.sam.ID, eve.ID},
	})
	alexEveID := mustCreateExpense(t, h, eve.ID, groupID, map[string]any{
		"payee":           "Secret Alex Eve Market",
		"category":        "Groceries",
		"tags":            []string{"alex-eve-feb"},
		"expense_date":    "2026-02-08",
		"amount_minor":    6000,
		"paid_by_user_id": eve.ID,
		"split_mode":      "equal",
		"participants":    []string{eve.ID, h.alex.ID},
	})
	mustRef(eve.ID, alexEveID, map[string]any{
		"refund_date":  "2026-02-12",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 1500,
	})

	// 1. Single-month default (all group spending).
	res, allJan := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id": groupID,
		"month":    "2026-01",
	})
	if res.IsError {
		t.Fatalf("get_monthly_spending all Jan failed: %+v", allJan)
	}
	if allJan["involved_only"] != false || int64(allJan["gross_spend_minor"].(float64)) != 6500 || int64(allJan["confirmed_refunds_minor"].(float64)) != 1000 || int64(allJan["net_spend_minor"].(float64)) != 5500 {
		t.Fatalf("unexpected all Jan payload: %+v", allJan)
	}
	if urlStr, _ := allJan["url"].(string); strings.Contains(urlStr, "involved_only") {
		t.Fatalf("default URL should omit involved_only, got %q", urlStr)
	}

	// 2. Single-month involved_only=true for Alex.
	res, invJan := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id":      groupID,
		"month":         "2026-01",
		"involved_only": true,
	})
	if res.IsError {
		t.Fatalf("get_monthly_spending involved Jan failed: %+v", invJan)
	}
	if invJan["involved_only"] != true || int64(invJan["gross_spend_minor"].(float64)) != 2500 || int64(invJan["confirmed_refunds_minor"].(float64)) != 0 || int64(invJan["net_spend_minor"].(float64)) != 2500 {
		t.Fatalf("unexpected involved Jan payload: %+v", invJan)
	}
	if urlStr, _ := invJan["url"].(string); !strings.Contains(urlStr, "involved_only=true") {
		t.Fatalf("involved URL should contain involved_only=true, got %q", urlStr)
	}
	if cats := invJan["available_categories"].([]any); len(cats) != 1 || cats[0] != "Dining" {
		t.Fatalf("unexpected involved Jan available_categories: %+v", cats)
	}
	if tags := invJan["available_tags"].([]any); len(tags) != 1 || tags[0] != "alex-jan" {
		t.Fatalf("unexpected involved Jan available_tags: %+v", tags)
	}
	if strings.Contains(res.Content[0].Text, "Secret ") {
		t.Fatalf("MCP spending leaked line-item details: %s", res.Content[0].Text)
	}

	// 3. Multi-month range involved_only=true for Alex (Jan..Feb: gross 2500+6000=8500, confirmed 0, net 8500, pending 1500).
	res, invRange := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id":      groupID,
		"from_month":    "2026-01",
		"to_month":      "2026-02",
		"involved_only": true,
	})
	if res.IsError {
		t.Fatalf("get_monthly_spending involved range failed: %+v", invRange)
	}
	if invRange["involved_only"] != true {
		t.Fatalf("expected involved_only=true on range response: %+v", invRange)
	}
	if urlStr, _ := invRange["url"].(string); !strings.Contains(urlStr, "involved_only=true") {
		t.Fatalf("involved range URL should contain involved_only=true, got %q", urlStr)
	}
	totals := invRange["totals"].(map[string]any)
	if int64(totals["gross_spend_minor"].(float64)) != 8500 || int64(totals["confirmed_refunds_minor"].(float64)) != 0 || int64(totals["net_spend_minor"].(float64)) != 8500 || int64(totals["pending_refunds_minor"].(float64)) != 1500 {
		t.Fatalf("unexpected involved range totals: %+v", totals)
	}
	wantRangeCats := map[string]bool{"Dining": true, "Groceries": true}
	rangeCats := invRange["available_categories"].([]any)
	if len(rangeCats) != len(wantRangeCats) {
		t.Fatalf("unexpected involved range available_categories: %+v", rangeCats)
	}
	for _, c := range rangeCats {
		if !wantRangeCats[c.(string)] {
			t.Fatalf("unexpected category %q in involved range available_categories: %+v", c, rangeCats)
		}
	}
	wantRangeTags := map[string]bool{"alex-jan": true, "alex-eve-feb": true}
	rangeTags := invRange["available_tags"].([]any)
	if len(rangeTags) != len(wantRangeTags) {
		t.Fatalf("unexpected involved range available_tags: %+v", rangeTags)
	}
	for _, tg := range rangeTags {
		if !wantRangeTags[tg.(string)] {
			t.Fatalf("unexpected tag %q in involved range available_tags: %+v", tg, rangeTags)
		}
	}
	totalByCat := totals["by_category"].([]any)
	if len(totalByCat) != 2 {
		t.Fatalf("unexpected involved range totals.by_category: %+v", totalByCat)
	}
	for _, raw := range totalByCat {
		entry := raw.(map[string]any)
		if !wantRangeCats[entry["category"].(string)] {
			t.Fatalf("unexpected category in totals.by_category: %+v", entry)
		}
	}
	totalByTag := totals["by_tag"].([]any)
	if len(totalByTag) != 2 {
		t.Fatalf("unexpected involved range totals.by_tag: %+v", totalByTag)
	}
	for _, raw := range totalByTag {
		entry := raw.(map[string]any)
		if !wantRangeTags[entry["tag"].(string)] {
			t.Fatalf("unexpected tag in totals.by_tag: %+v", entry)
		}
	}
	months := invRange["months"].([]any)
	if len(months) != 2 {
		t.Fatalf("expected 2 months in range, got %d", len(months))
	}
	mJan := months[0].(map[string]any)
	if mJan["month"] != "2026-01" || int64(mJan["gross_spend_minor"].(float64)) != 2500 || int64(mJan["confirmed_refunds_minor"].(float64)) != 0 || int64(mJan["net_spend_minor"].(float64)) != 2500 || int64(mJan["pending_refunds_minor"].(float64)) != 0 {
		t.Fatalf("unexpected Jan entry in involved range: %+v", mJan)
	}
	if janCats := mJan["by_category"].([]any); len(janCats) != 1 || janCats[0].(map[string]any)["category"] != "Dining" {
		t.Fatalf("unexpected Jan by_category in involved range: %+v", janCats)
	}
	if janTags := mJan["by_tag"].([]any); len(janTags) != 1 || janTags[0].(map[string]any)["tag"] != "alex-jan" {
		t.Fatalf("unexpected Jan by_tag in involved range: %+v", janTags)
	}
	mFeb := months[1].(map[string]any)
	if mFeb["month"] != "2026-02" || int64(mFeb["gross_spend_minor"].(float64)) != 6000 || int64(mFeb["confirmed_refunds_minor"].(float64)) != 0 || int64(mFeb["net_spend_minor"].(float64)) != 6000 || int64(mFeb["pending_refunds_minor"].(float64)) != 1500 {
		t.Fatalf("unexpected Feb entry in involved range: %+v", mFeb)
	}
	if febCats := mFeb["by_category"].([]any); len(febCats) != 1 || febCats[0].(map[string]any)["category"] != "Groceries" {
		t.Fatalf("unexpected Feb by_category in involved range: %+v", febCats)
	}
	if febTags := mFeb["by_tag"].([]any); len(febTags) != 1 || febTags[0].(map[string]any)["tag"] != "alex-eve-feb" {
		t.Fatalf("unexpected Feb by_tag in involved range: %+v", febTags)
	}
	if strings.Contains(res.Content[0].Text, "Secret ") {
		t.Fatalf("MCP spending range leaked line-item details: %s", res.Content[0].Text)
	}
}

func TestMCPGetMonthlySpendingUntagged(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "MCP Untagged House", "USD", []string{h.sam.ID})

	_ = mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "No Tag Real",
		"category":        "Dining",
		"tags":            []string{"no tag"},
		"expense_date":    "2026-03-01",
		"amount_minor":    1500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	_ = mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Actually Untagged Mar",
		"category":        "Groceries",
		"expense_date":    "2026-03-05",
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	_ = mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Actually Untagged Apr",
		"category":        "Utilities",
		"expense_date":    "2026-04-05",
		"amount_minor":    2500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})

	// Mutual exclusion: tag + untagged=true returns validation error.
	resErr, _ := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id": groupID,
		"month":    "2026-03",
		"tag":      "no-tag",
		"untagged": true,
	})
	if !resErr.IsError {
		t.Fatalf("expected validation error for tag+untagged=true, got %s", resErr.Content[0].Text)
	}

	// Single-month unfiltered shows real tag and untagged: true separately.
	_, allMar := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id": groupID,
		"month":    "2026-03",
	})
	if allMar["has_untagged"] != true {
		t.Fatalf("expected has_untagged=true, got %+v", allMar)
	}
	byTag := allMar["by_tag"].([]any)
	if len(byTag) != 2 {
		t.Fatalf("expected 2 by_tag entries in Mar, got %+v", byTag)
	}
	first := byTag[0].(map[string]any)
	second := byTag[1].(map[string]any)
	if first["tag"] != "no-tag" || first["untagged"] == true {
		t.Fatalf("expected real no-tag first, got %+v", first)
	}
	if second["tag"] != "No tag" || second["untagged"] != true {
		t.Fatalf("expected untagged bucket second, got %+v", second)
	}

	// Single-month untagged=true filters strictly and sets URL query param.
	_, untMar := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id": groupID,
		"month":    "2026-03",
		"untagged": true,
	})
	if untMar["active_untagged"] != true || int64(untMar["net_spend_minor"].(float64)) != 4000 {
		t.Fatalf("unexpected untagged Mar payload: %+v", untMar)
	}
	if urlStr, _ := untMar["url"].(string); !strings.Contains(urlStr, "untagged=true") {
		t.Fatalf("expected untagged=true in URL, got %q", urlStr)
	}

	// Range untagged=true sums both untagged months and excludes real "no-tag".
	_, untRange := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id":   groupID,
		"from_month": "2026-03",
		"to_month":   "2026-04",
		"untagged":   true,
	})
	totals := untRange["totals"].(map[string]any)
	if untRange["active_untagged"] != true || int64(totals["net_spend_minor"].(float64)) != 6500 {
		t.Fatalf("unexpected untagged range payload: %+v", untRange)
	}
}

func TestMCPListSettlements(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)

	// Create a third member so member filtering distinguishes between participants.
	taylor, err := h.queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_taylor", Email: "taylor@example.com", Name: "Taylor", CreatedAt: db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create taylor: %v", err)
	}
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID, taylor.ID})
	privateGroup := mustCreateGroup(t, h, h.sam.ID, "Sam Private", "USD", nil)

	// 1. Verify list_settlements appears in tools/list under ledger:read.
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))
	roRec := h.postMCP(t, roTok, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	}, nil)
	if roRec.Code != http.StatusOK || !strings.Contains(roRec.Body.String(), `"list_settlements"`) {
		t.Fatalf("expected list_settlements in ledger:read tools/list: HTTP %d body=%s", roRec.Code, roRec.Body.String())
	}

	now := time.Now().UTC()
	d80 := now.AddDate(0, 0, -80).Format("2006-01-02")
	d60 := now.AddDate(0, 0, -60).Format("2006-01-02")
	d50 := now.AddDate(0, 0, -50).Format("2006-01-02")
	d20 := now.AddDate(0, 0, -20).Format("2006-01-02")
	d10 := now.AddDate(0, 0, -10).Format("2006-01-02")

	// Expense 1 (Alex pays $100 for Alex+Sam) settled by stOld (80d ago) -> later closed by stLatestCP (60d ago).
	_ = mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Old Rent 1",
		"expense_date":    d80,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	stOld := mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 5000, d80)
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE settlements SET created_at = ? WHERE id = ?`, d80+"T12:00:00Z", stOld); err != nil {
		t.Fatalf("backdate stOld created_at: %v", err)
	}

	// Expense 2 (Alex pays $60 for Alex+Sam) settled by stLatestCP (60d ago, older than rolling 40d cutoff).
	_ = mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Old Rent 2",
		"expense_date":    d60,
		"amount_minor":    6000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	stLatestCP := mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 3000, d60)
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE settlements SET created_at = ? WHERE id = ?`, d60+"T12:00:00Z", stLatestCP); err != nil {
		t.Fatalf("backdate stLatestCP created_at: %v", err)
	}

	// Open/partial settlement (50d ago, older than rolling 40d cutoff, NOT settled by any checkpoint).
	_ = mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Shared Dinner",
		"expense_date":    d50,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	stOpen := mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 1000, d50)

	// Recent settlements between Sam and Taylor (for member filtering + tie-break pagination + FX metadata).
	stTaylor := mustSettle(t, h, h.sam.ID, groupID, taylor.ID, h.sam.ID, 2500, d20)
	if _, err := h.srvDB.ExecContext(ctx, `
		UPDATE settlements
		SET original_amount_minor = 3750, original_currency = 'JPY', fx_rate = '150.0000', fx_rate_date = ?, fx_source = 'frankfurter_v2'
		WHERE id = ?`, d20, stTaylor); err != nil {
		t.Fatalf("update settlement FX columns: %v", err)
	}

	// Two settlements on d10 with identical created_at to test deterministic id DESC tie-breaking.
	stTieA := "st_tie_a"
	stTieB := "st_tie_b"
	tieTS := "2026-06-01T12:00:00Z"
	for _, id := range []string{stTieA, stTieB} {
		if _, err := h.srvDB.ExecContext(ctx, `
			INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_minor, method, note, settled_date, created_by, created_at, currency)
			VALUES (?, ?, ?, ?, 500, 'bank', 'tie test', ?, ?, ?, 'USD')`,
			id, groupID, h.sam.ID, h.alex.ID, d10, h.alex.ID, tieTS); err != nil {
			t.Fatalf("insert tie settlement %s: %v", id, err)
		}
	}

	// Find caller's latest checkpoint ID for deep link verification.
	var latestCPID string
	if err := h.srvDB.QueryRowContext(ctx, `
		SELECT user_checkpoint_id FROM settlement_user_checkpoints
		WHERE settlement_id = ? AND user_id = ?`, stLatestCP, h.alex.ID).Scan(&latestCPID); err != nil {
		t.Fatalf("query latest checkpoint for stLatestCP: %v", err)
	}

	// 2. Unfiltered list_settlements enforces Section 7.6 visibility strictly.
	res, body := h.callTool(t, roTok, "list_settlements", map[string]any{
		"group_id": groupID,
		"limit":    25,
	})
	if res.IsError {
		t.Fatalf("list_settlements failed: %+v", body)
	}
	if _, ok := body["mcp_window"].(map[string]any); !ok {
		t.Fatalf("expected mcp_window metadata in list_settlements: %+v", body)
	}
	sts := body["settlements"].([]any)
	byID := make(map[string]map[string]any, len(sts))
	order := make([]string, 0, len(sts))
	for _, raw := range sts {
		m := raw.(map[string]any)
		id := m["id"].(string)
		byID[id] = m
		order = append(order, id)
	}
	if _, leaked := byID[stOld]; leaked {
		t.Fatalf("older settled settlement %s leaked despite being outside rolling window and not latest checkpoint", stOld)
	}
	if got := byID[stLatestCP]; got == nil || got["is_latest_checkpoint"] != true || got["settled"] != true {
		t.Fatalf("expected latest checkpoint %s visible with settled=true, is_latest_checkpoint=true, got %+v", stLatestCP, got)
	} else {
		wantURL := testMCPPublicURL + "/groups/" + groupID + "/settlements/" + latestCPID
		if got["url"] != wantURL {
			t.Fatalf("latest checkpoint url = %v, want %q", got["url"], wantURL)
		}
	}
	if got := byID[stOpen]; got == nil || got["settled"] != false || got["is_latest_checkpoint"] != false {
		t.Fatalf("expected open settlement %s visible with settled=false, got %+v", stOpen, got)
	} else {
		wantLedger := testMCPPublicURL + "/groups/" + groupID + "/ledger"
		if got["url"] != wantLedger {
			t.Fatalf("open settlement url = %v, want %q", got["url"], wantLedger)
		}
	}
	if got := byID[stTaylor]; got == nil {
		t.Fatalf("expected FX settlement %s visible", stTaylor)
	} else {
		if int64(got["original_amount_minor"].(float64)) != 3750 ||
			got["original_currency"] != "JPY" ||
			got["original_amount_formatted"] != "¥3,750" ||
			got["fx_rate"] != "150.0000" ||
			got["fx_rate_date"] != d20 ||
			got["fx_source"] != "frankfurter_v2" {
			t.Fatalf("unexpected FX metadata on settlement: %+v", got)
		}
	}
	if _, hasFX := byID[stOpen]["original_amount_minor"]; hasFX {
		t.Fatalf("expected FX fields omitted on non-FX settlement: %+v", byID[stOpen])
	}
	// Verify descending sort with id DESC tie-break: st_tie_b, st_tie_a, stTaylor, stOpen, stLatestCP.
	wantOrder := []string{stTieB, stTieA, stTaylor, stOpen, stLatestCP}
	if strings.Join(order, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("sort order = %v, want %v", order, wantOrder)
	}

	// 3. Cursor pagination with limit=1 splits right across the equal-date/equal-created_at tie-break pair.
	var walked []string
	cursor := ""
	for page := 0; page < len(wantOrder); page++ {
		args := map[string]any{"group_id": groupID, "limit": 1}
		if cursor != "" {
			args["cursor"] = cursor
		}
		pRes, pBody := h.callTool(t, roTok, "list_settlements", args)
		if pRes.IsError {
			t.Fatalf("paginated list_settlements page %d failed: %+v", page, pBody)
		}
		if int(pBody["total_count"].(float64)) != len(wantOrder) {
			t.Fatalf("page %d total_count = %v, want %d", page, pBody["total_count"], len(wantOrder))
		}
		pageRows := pBody["settlements"].([]any)
		if len(pageRows) != 1 {
			t.Fatalf("page %d len = %d, want 1", page, len(pageRows))
		}
		walked = append(walked, pageRows[0].(map[string]any)["id"].(string))
		wantMore := page < len(wantOrder)-1
		if pBody["has_more"].(bool) != wantMore {
			t.Fatalf("page %d has_more = %v, want %v", page, pBody["has_more"], wantMore)
		}
		if !wantMore {
			if nc, _ := pBody["next_cursor"].(string); nc != "" {
				t.Fatalf("final page next_cursor = %q, want empty", nc)
			}
			break
		}
		cursor = pBody["next_cursor"].(string)
	}
	if strings.Join(walked, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("cursor walk = %v, want %v", walked, wantOrder)
	}

	extractIDs := func(body map[string]any) string {
		var ids []string
		for _, raw := range body["settlements"].([]any) {
			ids = append(ids, raw.(map[string]any)["id"].(string))
		}
		return strings.Join(ids, ",")
	}

	// 4. Member filters: "me" excludes Sam<->Taylor; "Taylor" returns only stTaylor; "Sam" matches both directions; invalid errors.
	meRes, meBody := h.callTool(t, roTok, "list_settlements", map[string]any{
		"group_id": groupID,
		"member":   "me",
	})
	if meRes.IsError {
		t.Fatalf("member=me failed: %+v", meBody)
	}
	if got := extractIDs(meBody); got != strings.Join([]string{stTieB, stTieA, stOpen, stLatestCP}, ",") {
		t.Fatalf("member=me ids = %s, want %v", got, []string{stTieB, stTieA, stOpen, stLatestCP})
	}
	tayRes, tayBody := h.callTool(t, roTok, "list_settlements", map[string]any{
		"group_id": groupID,
		"member":   "Taylor",
	})
	if tayRes.IsError || extractIDs(tayBody) != stTaylor {
		t.Fatalf("member=Taylor unexpected result: isError=%v body=%+v", tayRes.IsError, tayBody)
	}
	samRes, samBody := h.callTool(t, roTok, "list_settlements", map[string]any{
		"group_id": groupID,
		"member":   "Sam",
	})
	if samRes.IsError || extractIDs(samBody) != strings.Join(wantOrder, ",") {
		t.Fatalf("member=Sam unexpected result: isError=%v body=%+v", samRes.IsError, samBody)
	}
	badMemRes, badMemBody := h.callTool(t, roTok, "list_settlements", map[string]any{
		"group_id": groupID,
		"member":   "NobodyHere",
	})
	if !badMemRes.IsError || badMemBody["error"] != "validation_error" {
		t.Fatalf("invalid member expected validation_error, got isError=%v body=%+v", badMemRes.IsError, badMemBody)
	}

	// 5. Date filters & invalid date range.
	dfRes, dfBody := h.callTool(t, roTok, "list_settlements", map[string]any{
		"group_id":  groupID,
		"date_from": d20,
		"date_to":   d10,
	})
	if dfRes.IsError || extractIDs(dfBody) != strings.Join([]string{stTieB, stTieA, stTaylor}, ",") {
		t.Fatalf("date range filter unexpected: isError=%v body=%+v", dfRes.IsError, dfBody)
	}
	badRangeRes, badRangeBody := h.callTool(t, roTok, "list_settlements", map[string]any{
		"group_id":  groupID,
		"date_from": d10,
		"date_to":   d20,
	})
	if !badRangeRes.IsError || badRangeBody["error"] != "validation_error" {
		t.Fatalf("invalid date range expected validation_error, got isError=%v body=%+v", badRangeRes.IsError, badRangeBody)
	}

	// 6. Write-only token rejected with insufficient_scope; non-member rejected with forbidden.
	_, woTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:write", time.Now().UTC().Add(time.Hour))
	woRes, woBody := h.callTool(t, woTok, "list_settlements", map[string]any{
		"group_id": groupID,
	})
	if !woRes.IsError || woBody["error"] != "insufficient_scope" {
		t.Fatalf("write-only token expected insufficient_scope, got isError=%v body=%+v", woRes.IsError, woBody)
	}
	forbRes, forbBody := h.callTool(t, roTok, "list_settlements", map[string]any{
		"group_id": privateGroup,
	})
	if !forbRes.IsError || forbBody["error"] != "forbidden" {
		t.Fatalf("non-member expected forbidden, got isError=%v body=%+v", forbRes.IsError, forbBody)
	}
}

func TestMCPSearchExpensesFiltersAndPrivacy(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	now := time.Now().UTC()
	oldDate := now.AddDate(0, 0, -60).Format("2006-01-02")
	settleDate := now.AddDate(0, 0, -55).Format("2006-01-02")
	recentDate := now.AddDate(0, 0, -3).Format("2006-01-02")

	// Out-of-window settled expense: tagged, recurring, personal — parent privacy check.
	for _, rr := range []struct {
		id, payee, splitMode string
		amt                  int64
	}{
		{"rule_secret_old", "Secret Old Personal Bill", "personal", 4000},
		{"rule_fiber", "Fiber Internet", "equal", 8000},
	} {
		if _, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
			ID:              rr.id,
			GroupID:         groupID,
			Payee:           rr.payee,
			Category:        "Utilities",
			TagsJson:        `[]`,
			AmountMinor:     rr.amt,
			Currency:        "USD",
			PaidByUserID:    h.alex.ID,
			SplitMode:       rr.splitMode,
			SplitConfigJson: `{}`,
			Frequency:       "monthly",
			DayOfMonth:      1,
			NextRunDate:     recentDate,
			Active:          1,
			CreatedBy:       h.alex.ID,
			CreatedAt:       db.NowRFC3339(),
			UpdatedAt:       db.NowRFC3339(),
		}); err != nil {
			t.Fatalf("create recurring rule %s: %v", rr.id, err)
		}
	}
	oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Old Personal Bill",
		"tags":            []string{"secret-parent-tag"},
		"expense_date":    oldDate,
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "personal",
	})
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET recurring_rule_id = 'rule_secret_old' WHERE id = ?`, oldExpID); err != nil {
		t.Fatalf("set old recurring_rule_id: %v", err)
	}
	// Balance-creating expense so settlement succeeds and pushes oldExpID beneath settlement line.
	_ = mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Old Shared Rent",
		"expense_date":    oldDate,
		"amount_minor":    2000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 1000, settleDate)

	// In-window refund on out-of-window parent (inserted directly via sqlc).
	orphanRefID := "rf_orphan_parent"
	nowTS := db.NowRFC3339()
	if _, err := h.queries.CreateRefund(ctx, sqlc.CreateRefundParams{
		ID:                orphanRefID,
		GroupID:           groupID,
		ExpenseID:         oldExpID,
		Description:       "In-Window Mystery Refund",
		RefundDate:        recentDate,
		AmountMinor:       500,
		Currency:          "USD",
		ReceivedByUserID:  h.alex.ID,
		Mode:              "proportional",
		RefundedItemsJson: "[]",
		SplitsJson:        fmt.Sprintf(`{%q:500}`, h.alex.ID),
		Status:            "pending",
		Note:              "",
		CreatedBy:         h.alex.ID,
		CreatedAt:         nowTS,
		UpdatedAt:         nowTS,
	}); err != nil {
		t.Fatalf("insert orphan-parent refund: %v", err)
	}

	// Visible expenses covering every filter dimension.
	expEqualRecReceipt := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Fiber Internet",
		"tags":            []string{"utilities"},
		"expense_date":    recentDate,
		"amount_minor":    8000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET receipt_uri = '/api/attachments/internet.jpg', recurring_rule_id = 'rule_fiber' WHERE id = ?`, expEqualRecReceipt); err != nil {
		t.Fatalf("update Fiber Internet receipt/recurring: %v", err)
	}

	expPersonalUntagged := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Solo Coffee",
		"expense_date":    recentDate,
		"amount_minor":    600,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "personal",
	})
	expExact := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Exact Split Dinner",
		"expense_date":    recentDate,
		"amount_minor":    5000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "exact",
		"exact_minor": map[string]int64{
			h.alex.ID: 3000,
			h.sam.ID:  2000,
		},
	})

	// Add a confirmed refund on expEqualRecReceipt (tagged, recurring, equal/shared).
	rfRes, rfBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{{
			"expense_id":  expEqualRecReceipt,
			"mode":        "proportional",
			"amount":      "10.00",
			"status":      "confirmed",
			"description": "ISP promo credit",
			"date":        recentDate,
		}},
	})
	if rfRes.IsError {
		t.Fatalf("add_refunds failed: %+v", rfBody)
	}
	confRefID := rfBody["results"].([]any)[0].(map[string]any)["refund_id"].(string)

	searchWithSummary := func(args map[string]any) (map[string]bool, map[string]any) {
		t.Helper()
		a := map[string]any{"group_id": groupID, "limit": 50}
		for k, v := range args {
			a[k] = v
		}
		res, body := h.callTool(t, h.alexToken, "search_expenses", a)
		if res.IsError {
			t.Fatalf("search_expenses(%+v) failed: %+v", args, body)
		}
		if strings.Contains(res.Content[0].Text, "secret-parent-tag") || strings.Contains(res.Content[0].Text, "Secret Old Personal Bill") {
			t.Fatalf("search_expenses leaked out-of-window parent: %s", res.Content[0].Text)
		}
		out := make(map[string]bool)
		for _, raw := range body["items"].([]any) {
			out[raw.(map[string]any)["id"].(string)] = true
		}
		return out, body["summary"].(map[string]any)
	}
	assertExactSet := func(label string, got map[string]bool, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s got %d items (%+v), want %v", label, len(got), got, want)
		}
		for _, id := range want {
			if !got[id] {
				t.Fatalf("%s missing %s in %+v", label, id, got)
			}
		}
	}

	// untagged true/false & privacy on out-of-window parent refund.
	untaggedTrue, sumUT := searchWithSummary(map[string]any{"untagged": true})
	assertExactSet("untagged=true", untaggedTrue, expPersonalUntagged, expExact)
	if int(sumUT["expense_count"].(float64)) != 2 || int(sumUT["refund_count"].(float64)) != 0 {
		t.Fatalf("untagged=true summary unexpected: %+v", sumUT)
	}
	untaggedFalse, _ := searchWithSummary(map[string]any{"untagged": false})
	assertExactSet("untagged=false", untaggedFalse, expEqualRecReceipt, confRefID)
	// untagged=false + tag is allowed and narrows consistently.
	untaggedFalseTag, _ := searchWithSummary(map[string]any{"untagged": false, "tag": "utilities"})
	assertExactSet("untagged=false+tag", untaggedFalseTag, expEqualRecReceipt, confRefID)
	// Mutual exclusion: untagged=true + tag.
	if res, body := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id": groupID, "untagged": true, "tag": "utilities",
	}); !res.IsError || body["error"] != "validation_error" {
		t.Fatalf("expected validation_error for untagged=true + tag, got %+v", body)
	}

	// has_receipt true/false excludes all refunds.
	hasRecTrue, sumHRT := searchWithSummary(map[string]any{"has_receipt": true})
	assertExactSet("has_receipt=true", hasRecTrue, expEqualRecReceipt)
	if int(sumHRT["expense_count"].(float64)) != 1 || int(sumHRT["refund_count"].(float64)) != 0 {
		t.Fatalf("has_receipt=true summary unexpected: %+v", sumHRT)
	}
	hasRecFalse, sumHRF := searchWithSummary(map[string]any{"has_receipt": false})
	assertExactSet("has_receipt=false", hasRecFalse, expPersonalUntagged, expExact)
	if int(sumHRF["refund_count"].(float64)) != 0 {
		t.Fatalf("has_receipt=false summary must exclude refunds: %+v", sumHRF)
	}

	// refund_status pending/confirmed returns refunds only + validation errors.
	refPending, sumRP := searchWithSummary(map[string]any{"refund_status": "pending"})
	assertExactSet("refund_status=pending", refPending, orphanRefID)
	if int(sumRP["expense_count"].(float64)) != 0 || int64(sumRP["gross_total_minor"].(float64)) != 0 || int64(sumRP["pending_refunds_total_minor"].(float64)) <= 0 {
		t.Fatalf("refund_status=pending summary unexpected: %+v", sumRP)
	}
	refConfirmed, sumRC := searchWithSummary(map[string]any{"refund_status": "confirmed"})
	assertExactSet("refund_status=confirmed", refConfirmed, confRefID)
	if int(sumRC["expense_count"].(float64)) != 0 || int64(sumRC["gross_total_minor"].(float64)) != 0 || int(sumRC["refund_count"].(float64)) != 1 || int64(sumRC["refunds_total_minor"].(float64)) <= 0 {
		t.Fatalf("refund_status=confirmed summary unexpected: %+v", sumRC)
	}
	if res, body := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id": groupID, "refund_status": "confirmed", "include_refunds": false,
	}); !res.IsError || body["error"] != "validation_error" {
		t.Fatalf("expected validation_error for refund_status with include_refunds=false, got %+v", body)
	}
	if res, body := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id": groupID, "refund_status": "pending", "has_receipt": false,
	}); !res.IsError || body["error"] != "validation_error" {
		t.Fatalf("expected validation_error for refund_status with has_receipt, got %+v", body)
	}
	assertSchemaEnumRejected := func(args map[string]any, field string) {
		t.Helper()
		rec := h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{
			"jsonrpc": "2.0",
			"id":      99,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "search_expenses",
				"arguments": args,
			},
		}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("tools/call search_expenses (%s): HTTP %d body=%s", field, rec.Code, rec.Body.String())
		}
		var rpc jsonRPCResp
		if err := json.Unmarshal(rec.Body.Bytes(), &rpc); err != nil {
			t.Fatalf("decode rpc (%s): %v", field, err)
		}
		if rpc.Error != nil {
			if !strings.Contains(rpc.Error.Message, field) {
				t.Fatalf("expected RPC error mentioning %q, got %+v", field, rpc.Error)
			}
			return
		}
		var res mcpToolCallResp
		if err := json.Unmarshal(rpc.Result, &res); err != nil {
			t.Fatalf("decode result (%s): %v", field, err)
		}
		if !res.IsError || len(res.Content) != 1 || !strings.Contains(res.Content[0].Text, field) || !strings.Contains(res.Content[0].Text, "enum") {
			t.Fatalf("expected schema enum rejection for %s, got isError=%v content=%+v", field, res.IsError, res.Content)
		}
	}
	assertSchemaEnumRejected(map[string]any{"group_id": groupID, "refund_status": "bogus"}, "refund_status")

	// recurring true/false & privacy on out-of-window parent refund.
	recTrue, sumRec := searchWithSummary(map[string]any{"recurring": true})
	assertExactSet("recurring=true", recTrue, expEqualRecReceipt, confRefID)
	if int(sumRec["expense_count"].(float64)) != 1 || int(sumRec["refund_count"].(float64)) != 1 {
		t.Fatalf("recurring=true summary unexpected: %+v", sumRec)
	}
	recFalse, _ := searchWithSummary(map[string]any{"recurring": false})
	assertExactSet("recurring=false", recFalse, expPersonalUntagged, expExact)

	// split_mode shared/personal/exact/equal & privacy on out-of-window parent refund.
	smPersonal, _ := searchWithSummary(map[string]any{"split_mode": "personal"})
	assertExactSet("split_mode=personal", smPersonal, expPersonalUntagged)
	smShared, sumSh := searchWithSummary(map[string]any{"split_mode": "shared"})
	assertExactSet("split_mode=shared", smShared, expEqualRecReceipt, expExact, confRefID)
	if int(sumSh["expense_count"].(float64)) != 2 || int(sumSh["refund_count"].(float64)) != 1 {
		t.Fatalf("split_mode=shared summary unexpected: %+v", sumSh)
	}
	smExact, _ := searchWithSummary(map[string]any{"split_mode": "exact"})
	assertExactSet("split_mode=exact", smExact, expExact)
	smEqual, _ := searchWithSummary(map[string]any{"split_mode": "equal"})
	assertExactSet("split_mode=equal", smEqual, expEqualRecReceipt, confRefID)
	for _, unusedMode := range []string{"percent", "shares", "itemized"} {
		gotUnused, _ := searchWithSummary(map[string]any{"split_mode": unusedMode})
		assertExactSet("split_mode="+unusedMode, gotUnused)
	}
	assertSchemaEnumRejected(map[string]any{"group_id": groupID, "split_mode": "invalid_mode"}, "split_mode")

	// Unfiltered search still surfaces orphanRefID with no leaked parent metadata.
	allIDs, _ := searchWithSummary(nil)
	assertExactSet("unfiltered", allIDs, expEqualRecReceipt, expPersonalUntagged, expExact, confRefID, orphanRefID)
}

func TestMCPPendingRefundAgeDays(t *testing.T) {
	if got := computePendingRefundAgeDays("not-a-date", time.Now().UTC()); got != nil {
		t.Fatalf("expected nil age_days for invalid date, got %d", *got)
	}

	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	now := time.Now().UTC()
	d7 := now.AddDate(0, 0, -7).Format("2006-01-02")
	d5 := now.AddDate(0, 0, -5).Format("2006-01-02")
	today := now.Format("2006-01-02")
	future3 := now.AddDate(0, 0, 3).Format("2006-01-02")

	expID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Department Store",
		"expense_date":    d7,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})

	rfRes, rfBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{
			{"expense_id": expID, "mode": "proportional", "amount": "10.00", "status": "pending", "date": d7, "description": "Pending 7d"},
			{"expense_id": expID, "mode": "proportional", "amount": "10.00", "status": "confirmed", "date": d5, "description": "Confirmed 5d"},
			{"expense_id": expID, "mode": "proportional", "amount": "10.00", "status": "pending", "date": today, "description": "Pending today"},
			{"expense_id": expID, "mode": "proportional", "amount": "10.00", "status": "pending", "date": future3, "description": "Pending future"},
		},
	})
	if rfRes.IsError {
		t.Fatalf("add_refunds failed: %+v", rfBody)
	}
	results := rfBody["results"].([]any)
	rf7 := results[0].(map[string]any)["refund_id"].(string)
	rfConf := results[1].(map[string]any)["refund_id"].(string)
	rfToday := results[2].(map[string]any)["refund_id"].(string)
	rfFuture := results[3].(map[string]any)["refund_id"].(string)

	assertRefundAgeMap := func(surface string, byID map[string]map[string]any) {
		t.Helper()
		if len(byID) != 4 {
			t.Fatalf("%s refund count = %d, want 4", surface, len(byID))
		}
		if v, ok := byID[rf7]["age_days"]; !ok || int(v.(float64)) != 7 {
			t.Fatalf("%s pending 7d refund age_days = %v (present=%v), want 7", surface, v, ok)
		}
		if _, exists := byID[rfConf]; !exists {
			t.Fatalf("%s missing confirmed refund %s", surface, rfConf)
		}
		if v, ok := byID[rfConf]["age_days"]; ok {
			t.Fatalf("%s confirmed refund must omit age_days, got %v", surface, v)
		}
		if v, ok := byID[rfToday]["age_days"]; !ok || int(v.(float64)) != 0 {
			t.Fatalf("%s pending today refund age_days = %v (present=%v), want 0", surface, v, ok)
		}
		if v, ok := byID[rfFuture]["age_days"]; !ok || int(v.(float64)) != 0 {
			t.Fatalf("%s pending future refund age_days = %v (present=%v), want 0", surface, v, ok)
		}
	}

	// Fixed-clock unit checks for computePendingRefundAgeDays.
	fixedNow := time.Date(2026, 12, 28, 23, 59, 0, 0, time.UTC)
	if got := computePendingRefundAgeDays("2026-12-21", fixedNow); got == nil || *got != 7 {
		t.Fatalf("computePendingRefundAgeDays(7d ago) = %v, want 7", got)
	}
	if got := computePendingRefundAgeDays("2026-12-28", fixedNow); got == nil || *got != 0 {
		t.Fatalf("computePendingRefundAgeDays(today) = %v, want 0", got)
	}
	if got := computePendingRefundAgeDays("2027-01-02", fixedNow); got == nil || *got != 0 {
		t.Fatalf("computePendingRefundAgeDays(future) = %v, want 0", got)
	}
	if got := computePendingRefundAgeDays("not-a-date", fixedNow); got != nil {
		t.Fatalf("computePendingRefundAgeDays(invalid) = %v, want nil", got)
	}

	// 1. search_expenses
	sRes, sBody := h.callTool(t, h.alexToken, "search_expenses", map[string]any{"group_id": groupID, "limit": 25})
	if sRes.IsError {
		t.Fatalf("search_expenses failed: %+v", sBody)
	}
	sByID := make(map[string]map[string]any)
	for _, raw := range sBody["items"].([]any) {
		m := raw.(map[string]any)
		if m["item_type"] == "refund" {
			sByID[m["id"].(string)] = m
		}
	}
	assertRefundAgeMap("search_expenses", sByID)

	// 2. get_expense_detail
	dRes, dBody := h.callTool(t, h.alexToken, "get_expense_detail", map[string]any{"group_id": groupID, "expense_id": expID})
	if dRes.IsError {
		t.Fatalf("get_expense_detail failed: %+v", dBody)
	}
	dByID := make(map[string]map[string]any)
	for _, raw := range dBody["refunds"].([]any) {
		m := raw.(map[string]any)
		dByID[m["id"].(string)] = m
	}
	assertRefundAgeMap("get_expense_detail", dByID)

	// 3. get_group_summary
	gRes, gBody := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": groupID, "limit": 25})
	if gRes.IsError {
		t.Fatalf("get_group_summary failed: %+v", gBody)
	}
	gByID := make(map[string]map[string]any)
	for _, raw := range gBody["recent_items"].([]any) {
		m := raw.(map[string]any)
		if m["item_type"] == "refund" {
			gByID[m["id"].(string)] = m
		}
	}
	assertRefundAgeMap("get_group_summary", gByID)
}

func TestMCPMergeTags(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	otherGroupID := mustCreateGroup(t, h, h.alex.ID, "Travel", "USD", []string{h.sam.ID})
	privateGroupID := mustCreateGroup(t, h, h.sam.ID, "Sam Private", "USD", nil)

	oldDate := time.Now().UTC().AddDate(0, 0, -120).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -20).Format("2006-01-02")
	recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")
	newerDate := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")

	mustGetExp := func(id, gid string) sqlc.Expense {
		t.Helper()
		row, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: id, GroupID: gid})
		if err != nil {
			t.Fatalf("get expense %s in group %s: %v", id, gid, err)
		}
		return row
	}
	mustGetRule := func(id, gid string) sqlc.RecurringRule {
		t.Helper()
		row, err := h.queries.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{ID: id, GroupID: gid})
		if err != nil {
			t.Fatalf("get recurring rule %s in group %s: %v", id, gid, err)
		}
		return row
	}
	countMergeLogs := func(gid string) int {
		t.Helper()
		var n int
		if err := h.srvDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_logs WHERE group_id = ? AND action = 'tags_merged'`, gid).Scan(&n); err != nil {
			t.Fatalf("count tags_merged logs for %s: %v", gid, err)
		}
		return n
	}
	assertLatestMergeLog := func(wantSummary string, wantSource []string, wantTarget string, wantExp, wantRules int, forbidden []string) {
		t.Helper()
		var entType, entID, action, actorID, summary, beforeJSON, afterJSON, source, oauthClientNm string
		if err := h.srvDB.QueryRowContext(ctx, `
			SELECT entity_type, entity_id, action, actor_user_id, summary,
			       COALESCE(before_json, ''), COALESCE(after_json, ''),
			       COALESCE(source, ''), COALESCE(oauth_client_name, '')
			FROM activity_logs WHERE group_id = ? AND action = 'tags_merged'
			ORDER BY rowid DESC LIMIT 1
		`, groupID).Scan(&entType, &entID, &action, &actorID, &summary, &beforeJSON, &afterJSON, &source, &oauthClientNm); err != nil {
			t.Fatalf("read latest tags_merged log: %v", err)
		}
		if entType != "group" || entID != groupID || action != "tags_merged" {
			t.Fatalf("unexpected activity log identity: entity_type=%q entity_id=%q action=%q", entType, entID, action)
		}
		if actorID != h.alex.ID || source != "mcp" || oauthClientNm != "Gemini Test" {
			t.Fatalf("unexpected provenance: actor=%q source=%q client=%q", actorID, source, oauthClientNm)
		}
		if beforeJSON != "" {
			t.Fatalf("expected empty before_json, got %q", beforeJSON)
		}
		if summary != wantSummary {
			t.Fatalf("summary = %q, want %q", summary, wantSummary)
		}
		var afterMap map[string]any
		if err := json.Unmarshal([]byte(afterJSON), &afterMap); err != nil {
			t.Fatalf("unmarshal after_json %q: %v", afterJSON, err)
		}
		if len(afterMap) != 4 {
			t.Fatalf("after_json must have exactly 4 keys, got %+v", afterMap)
		}
		if !slices.Equal(toStringSlice(t, afterMap["source_tags"]), wantSource) ||
			afterMap["target_tag"] != wantTarget ||
			int(afterMap["updated_expenses"].(float64)) != wantExp ||
			int(afterMap["updated_recurring_rules"].(float64)) != wantRules {
			t.Fatalf("unexpected after_json payload: %+v", afterMap)
		}
		haystack := summary + beforeJSON + afterJSON
		for _, secret := range forbidden {
			if strings.Contains(haystack, secret) {
				t.Fatalf("activity_log leaked %q: summary=%q before=%q after=%q", secret, summary, beforeJSON, afterJSON)
			}
		}
	}

	// Seed active recurring rule (columns preserved + updated) and inactive rule (untouched).
	activeRule, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rec_merge_active",
		GroupID:         groupID,
		Payee:           "Weekly Box",
		Description:     "Produce delivery",
		Icon:            "🥕",
		Category:        "Groceries",
		TagsJson:        `["grocery","weekly"]`,
		AmountMinor:     5500,
		Currency:        "USD",
		PaidByUserID:    h.alex.ID,
		SplitMode:       "equal",
		SplitConfigJson: `{"participants":["` + h.alex.ID + `","` + h.sam.ID + `"]}`,
		Frequency:       "weekly",
		DayOfMonth:      1,
		NextRunDate:     recentDate,
		Active:          1,
		CreatedBy:       h.alex.ID,
		CreatedAt:       "2026-01-01T00:00:00Z",
		UpdatedAt:       "2026-01-01T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("create active recurring rule: %v", err)
	}
	inactiveRule, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rec_merge_inactive",
		GroupID:         groupID,
		Payee:           "Old CSA",
		Description:     "Cancelled produce box",
		Icon:            "📦",
		Category:        "Groceries",
		TagsJson:        `["grocery","market"]`,
		AmountMinor:     4000,
		Currency:        "USD",
		PaidByUserID:    h.alex.ID,
		SplitMode:       "equal",
		SplitConfigJson: "{}",
		Frequency:       "monthly",
		DayOfMonth:      15,
		NextRunDate:     recentDate,
		Active:          0,
		CreatedBy:       h.alex.ID,
		CreatedAt:       "2026-01-01T00:00:00Z",
		UpdatedAt:       "2026-01-01T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("create inactive recurring rule: %v", err)
	}

	// Cross-group isolation fixture (Alex is member of otherGroupID too).
	otherExpID := mustCreateExpense(t, h, h.alex.ID, otherGroupID, map[string]any{
		"payee":           "Airport Grocer",
		"expense_date":    recentDate,
		"amount_minor":    1500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"grocery"},
	})
	otherRule, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rec_other_group",
		GroupID:         otherGroupID,
		Payee:           "Trip Box",
		Description:     "Other group recurring",
		Icon:            "🧳",
		Category:        "Groceries",
		TagsJson:        `["grocery"]`,
		AmountMinor:     2000,
		Currency:        "USD",
		PaidByUserID:    h.alex.ID,
		SplitMode:       "equal",
		SplitConfigJson: "{}",
		Frequency:       "monthly",
		DayOfMonth:      5,
		NextRunDate:     recentDate,
		Active:          1,
		CreatedBy:       h.alex.ID,
		CreatedAt:       "2026-01-01T00:00:00Z",
		UpdatedAt:       "2026-01-01T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("create other group recurring rule: %v", err)
	}

	// 1. Old settled out-of-window expense with sensitive payee/description/date.
	secretPayee := "Secret Historical Market"
	secretDesc := "Private bulk pantry order"
	oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           secretPayee,
		"description":     secretDesc,
		"expense_date":    oldDate,
		"amount_minor":    12000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"category":        "Groceries",
		"tags":            []string{"grocery", "pantry"},
		"metadata":        map[string]string{"receipt_note": "keep-me"},
	})
	// Attach recurring_rule_id and receipt_uri to verify BulkUpdateExpenseMetadata preserves them.
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET recurring_rule_id = ?, receipt_uri = 'receipts/secret.jpg' WHERE id = ?`, activeRule.ID, oldExpID); err != nil {
		t.Fatalf("set recurring_rule_id/receipt_uri on old expense: %v", err)
	}
	oldBefore := mustGetExp(oldExpID, groupID)
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 6000, settleDate)

	// 2. Recent expense with both source tag and target tag (verifies dedup).
	recentDedupID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Corner Store",
		"expense_date":    recentDate,
		"amount_minor":    2500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"groceries", "grocery", "snacks"},
	})

	// 3. Soft-deleted expense with source tag (must remain untouched, including updated_at).
	deletedExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Deleted Shop",
		"expense_date":    recentDate,
		"amount_minor":    900,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"grocery", "market"},
	})
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET deleted_at = ?, updated_at = '2026-01-01T00:00:00Z' WHERE id = ?`, db.NowRFC3339(), deletedExpID); err != nil {
		t.Fatalf("soft-delete expense: %v", err)
	}
	deletedBefore := mustGetExp(deletedExpID, groupID)

	// 4. Unrelated expense (must remain untouched, including updated_at).
	unrelatedID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Cafe",
		"expense_date":    recentDate,
		"amount_minor":    800,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"coffee"},
	})
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET updated_at = '2026-01-01T00:00:00Z' WHERE id = ?`, unrelatedID); err != nil {
		t.Fatalf("set unrelated updated_at: %v", err)
	}
	unrelatedBefore := mustGetExp(unrelatedID, groupID)

	// 5. Validation errors.
	h.callToolExpectRejected(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": []string{},
		"target_tag":  "groceries",
	}, "minItems")
	tooMany := make([]string, maxMCPBatchSize+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("tag-%d", i)
	}
	h.callToolExpectRejected(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": tooMany,
		"target_tag":  "groceries",
	}, "maxItems")
	overlongTag := strings.Repeat("x", maxTagLength+1)
	valCases := []struct {
		name string
		args map[string]any
	}{
		{"empty group_id", map[string]any{"group_id": "", "source_tags": []string{"a"}, "target_tag": "b"}},
		{"whitespace group_id", map[string]any{"group_id": "   ", "source_tags": []string{"a"}, "target_tag": "b"}},
		{"blank source_tags item", map[string]any{"group_id": groupID, "source_tags": []string{"  #  "}, "target_tag": "b"}},
		{"blank target_tag", map[string]any{"group_id": groupID, "source_tags": []string{"a"}, "target_tag": "  #  "}},
		{"source only target_tag", map[string]any{"group_id": groupID, "source_tags": []string{"#Groceries", "groceries"}, "target_tag": "groceries"}},
		{"control char in group_id", map[string]any{"group_id": groupID + "\n", "source_tags": []string{"a"}, "target_tag": "b"}},
		{"control char in target_tag", map[string]any{"group_id": groupID, "source_tags": []string{"a"}, "target_tag": "b\x00"}},
		{"control char in source_tags", map[string]any{"group_id": groupID, "source_tags": []string{"a\t"}, "target_tag": "b"}},
		{"target_tag exceeds maxTagLength", map[string]any{"group_id": groupID, "source_tags": []string{"a"}, "target_tag": overlongTag}},
		{"source_tag exceeds maxTagLength", map[string]any{"group_id": groupID, "source_tags": []string{overlongTag}, "target_tag": "b"}},
	}
	for _, tc := range valCases {
		res, body := h.callTool(t, h.alexToken, "merge_tags", tc.args)
		if !res.IsError || body["error"] != "validation_error" {
			t.Fatalf("%s: expected validation_error, got isError=%v body=%+v", tc.name, res.IsError, body)
		}
	}

	// 6. Non-member rejected with forbidden.
	nonMemRes, nonMemBody := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    privateGroupID,
		"source_tags": []string{"old"},
		"target_tag":  "new",
	})
	if !nonMemRes.IsError || nonMemBody["error"] != "forbidden" {
		t.Fatalf("non-member expected forbidden, got isError=%v body=%+v", nonMemRes.IsError, nonMemBody)
	}

	// 7. Read-only token returns insufficient_scope.
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))
	roRes, roBody := h.callTool(t, roTok, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": []string{"grocery"},
		"target_tag":  "groceries",
	})
	if !roRes.IsError || roBody["error"] != "insufficient_scope" {
		t.Fatalf("read-only expected insufficient_scope, got isError=%v body=%+v", roRes.IsError, roBody)
	}

	// 8. Single-tag rename: updates old out-of-window expense, recent dedup expense, and active recurring rule.
	forbidden := []string{oldExpID, secretPayee, secretDesc, oldDate, recentDedupID, deletedExpID, activeRule.ID, activeRule.Payee, inactiveRule.ID, otherExpID, otherRule.ID}
	res, body := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": []string{"#Grocery"},
		"target_tag":  "groceries",
	})
	if res.IsError {
		t.Fatalf("merge_tags rename failed: %+v", body)
	}
	if len(res.StructuredContent) != 0 {
		t.Fatalf("structuredContent must be nil, got %s", string(res.StructuredContent))
	}
	if body["status"] != "ok" || body["scope"] != "group_wide" {
		t.Fatalf("unexpected status/scope: %+v", body)
	}
	if int(body["updated_expenses"].(float64)) != 2 || int(body["updated_recurring_rules"].(float64)) != 1 {
		t.Fatalf("expected 2 updated expenses and 1 updated recurring rule, got %+v", body)
	}
	if body["target_tag"] != "groceries" || !slices.Equal(toStringSlice(t, body["source_tags"]), []string{"grocery"}) {
		t.Fatalf("unexpected source_tags/target_tag: %+v", body)
	}
	rawResp, _ := json.Marshal(body)
	for _, secret := range forbidden {
		if strings.Contains(string(rawResp), secret) {
			t.Fatalf("merge_tags response leaked %q: %s", secret, string(rawResp))
		}
	}

	// Verify DB state of old out-of-window expense (tags updated, all other fields preserved).
	oldRow := mustGetExp(oldExpID, groupID)
	if !slices.Equal(parseTagsJSON(oldRow.TagsJson), []string{"groceries", "pantry"}) {
		t.Fatalf("old expense tags = %s, want [groceries pantry]", oldRow.TagsJson)
	}
	if oldRow.AmountMinor != oldBefore.AmountMinor ||
		oldRow.Currency != oldBefore.Currency ||
		oldRow.Payee != secretPayee ||
		oldRow.Description != secretDesc ||
		oldRow.ExpenseDate != oldDate ||
		oldRow.Category != "Groceries" ||
		oldRow.Icon != oldBefore.Icon ||
		oldRow.PaidByUserID != h.alex.ID ||
		oldRow.SplitMode != "equal" ||
		oldRow.TaxMinor != oldBefore.TaxMinor ||
		oldRow.TipMinor != oldBefore.TipMinor ||
		oldRow.ReceiptUri != oldBefore.ReceiptUri ||
		oldRow.MetadataJson != `{"receipt_note":"keep-me"}` ||
		!oldRow.RecurringRuleID.Valid ||
		oldRow.RecurringRuleID.String != activeRule.ID {
		t.Fatalf("old expense non-tag fields mutated: got=%+v before=%+v", oldRow, oldBefore)
	}

	// Verify dedup on recent expense.
	recentRow := mustGetExp(recentDedupID, groupID)
	if !slices.Equal(parseTagsJSON(recentRow.TagsJson), []string{"groceries", "snacks"}) {
		t.Fatalf("recent expense tags = %s, want [groceries snacks]", recentRow.TagsJson)
	}

	// Verify soft-deleted and unrelated expenses untouched (including updated_at).
	delRow := mustGetExp(deletedExpID, groupID)
	if !slices.Equal(parseTagsJSON(delRow.TagsJson), []string{"grocery", "market"}) || delRow.UpdatedAt != deletedBefore.UpdatedAt {
		t.Fatalf("soft-deleted expense mutated: got=%+v before=%+v", delRow, deletedBefore)
	}
	unrelRow := mustGetExp(unrelatedID, groupID)
	if !slices.Equal(parseTagsJSON(unrelRow.TagsJson), []string{"coffee"}) || unrelRow.UpdatedAt != unrelatedBefore.UpdatedAt {
		t.Fatalf("unrelated expense mutated: got=%+v before=%+v", unrelRow, unrelatedBefore)
	}

	// Verify active recurring rule updated (preserving every other column) and inactive rule untouched (including updated_at).
	actRuleAfter := mustGetRule(activeRule.ID, groupID)
	if !slices.Equal(parseTagsJSON(actRuleAfter.TagsJson), []string{"groceries", "weekly"}) {
		t.Fatalf("active rule tags = %s, want [groceries weekly]", actRuleAfter.TagsJson)
	}
	if actRuleAfter.Payee != activeRule.Payee || actRuleAfter.Description != activeRule.Description || actRuleAfter.Icon != activeRule.Icon || actRuleAfter.Category != activeRule.Category || actRuleAfter.AmountMinor != activeRule.AmountMinor || actRuleAfter.Currency != activeRule.Currency || actRuleAfter.PaidByUserID != activeRule.PaidByUserID || actRuleAfter.SplitMode != activeRule.SplitMode || actRuleAfter.SplitConfigJson != activeRule.SplitConfigJson || actRuleAfter.Frequency != activeRule.Frequency || actRuleAfter.DayOfMonth != activeRule.DayOfMonth || actRuleAfter.NextRunDate != activeRule.NextRunDate || actRuleAfter.Active != 1 {
		t.Fatalf("active rule non-tag columns mutated: %+v", actRuleAfter)
	}
	inactRuleAfter := mustGetRule(inactiveRule.ID, groupID)
	if !slices.Equal(parseTagsJSON(inactRuleAfter.TagsJson), []string{"grocery", "market"}) || inactRuleAfter.UpdatedAt != inactiveRule.UpdatedAt {
		t.Fatalf("inactive rule mutated: got=%+v before=%+v", inactRuleAfter, inactiveRule)
	}

	// Verify cross-group isolation.
	otherExpAfter := mustGetExp(otherExpID, otherGroupID)
	if !slices.Equal(parseTagsJSON(otherExpAfter.TagsJson), []string{"grocery"}) {
		t.Fatalf("other group expense mutated: %s", otherExpAfter.TagsJson)
	}
	otherRuleAfter := mustGetRule(otherRule.ID, otherGroupID)
	if !slices.Equal(parseTagsJSON(otherRuleAfter.TagsJson), []string{"grocery"}) {
		t.Fatalf("other group recurring rule mutated: %s", otherRuleAfter.TagsJson)
	}

	// Verify activity_logs row: strict keys, provenance, zero leaked details.
	if got := countMergeLogs(groupID); got != 1 {
		t.Fatalf("expected 1 tags_merged log row, got %d", got)
	}
	assertLatestMergeLog(
		"Renamed tag #grocery to #groceries (2 expenses, 1 recurring rule)",
		[]string{"grocery"},
		"groceries",
		2,
		1,
		forbidden,
	)

	// 9. Idempotent second call returns status="no_op", 0 counts, ZERO extra activity_logs rows, and does not touch updated_at.
	oldAfterRename := oldRow.UpdatedAt
	noopRes, noopBody := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": []string{"grocery"},
		"target_tag":  "groceries",
	})
	if noopRes.IsError {
		t.Fatalf("idempotent merge_tags failed: %+v", noopBody)
	}
	if noopBody["status"] != "no_op" || int(noopBody["updated_expenses"].(float64)) != 0 || int(noopBody["updated_recurring_rules"].(float64)) != 0 {
		t.Fatalf("expected no_op with 0 counts, got %+v", noopBody)
	}
	if got := countMergeLogs(groupID); got != 1 {
		t.Fatalf("no_op call must not write extra activity_logs row, got %d", got)
	}
	if got := mustGetExp(oldExpID, groupID).UpdatedAt; got != oldAfterRename {
		t.Fatalf("no_op mutated updated_at: got=%q want=%q", got, oldAfterRename)
	}

	// 10. Multi-tag merge with include_recurring: false leaves active rule untouched, dedups target_tag, and returns no_op when only rules match.
	multiExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Farmers Stand",
		"expense_date":    recentDate,
		"amount_minor":    1800,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"groceries", "market", "food-shop"},
	})
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE recurring_rules SET tags_json = ? WHERE id = ?`, `["market","weekly"]`, activeRule.ID); err != nil {
		t.Fatalf("update active rule tags: %v", err)
	}
	forbidden = append(forbidden, multiExpID, "Farmers Stand")
	incFalse := false
	mRes, mBody := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":          groupID,
		"source_tags":       []string{"#Market", "food shop", "groceries"},
		"target_tag":        "groceries",
		"include_recurring": incFalse,
	})
	if mRes.IsError {
		t.Fatalf("multi-tag merge failed: %+v", mBody)
	}
	if mBody["status"] != "ok" || int(mBody["updated_expenses"].(float64)) != 1 || int(mBody["updated_recurring_rules"].(float64)) != 0 {
		t.Fatalf("expected 1 updated expense and 0 updated rules, got %+v", mBody)
	}
	if !slices.Equal(toStringSlice(t, mBody["source_tags"]), []string{"market", "food-shop"}) {
		t.Fatalf("expected target_tag stripped from source_tags, got %+v", mBody["source_tags"])
	}
	if got := parseTagsJSON(mustGetExp(multiExpID, groupID).TagsJson); !slices.Equal(got, []string{"groceries"}) {
		t.Fatalf("multi expense tags = %v, want [groceries]", got)
	}
	if got := parseTagsJSON(mustGetRule(activeRule.ID, groupID).TagsJson); !slices.Equal(got, []string{"market", "weekly"}) {
		t.Fatalf("include_recurring=false must leave active rule untouched, got %v", got)
	}
	assertLatestMergeLog(
		"Merged tags #market, #food-shop into #groceries (1 expense)",
		[]string{"market", "food-shop"},
		"groceries",
		1,
		0,
		forbidden,
	)

	// include_recurring=false returns no_op when only a recurring rule matches.
	onlyRuleNoopRes, onlyRuleNoopBody := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":          groupID,
		"source_tags":       []string{"market"},
		"target_tag":        "groceries",
		"include_recurring": incFalse,
	})
	if onlyRuleNoopRes.IsError || onlyRuleNoopBody["status"] != "no_op" {
		t.Fatalf("expected no_op when only recurring rule matches with include_recurring=false, got isError=%v body=%+v", onlyRuleNoopRes.IsError, onlyRuleNoopBody)
	}

	// Duplicate source_tags normalize to a single tag and emit "Renamed tag..." wording; recurring-rule-only update.
	dupRes, dupBody := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": []string{"#Market", "market"},
		"target_tag":  "#Food Shop",
	})
	if dupRes.IsError {
		t.Fatalf("duplicate source_tags rename failed: %+v", dupBody)
	}
	if dupBody["target_tag"] != "food-shop" || !slices.Equal(toStringSlice(t, dupBody["source_tags"]), []string{"market"}) ||
		int(dupBody["updated_expenses"].(float64)) != 0 || int(dupBody["updated_recurring_rules"].(float64)) != 1 {
		t.Fatalf("unexpected recurring-only duplicate-source result: %+v", dupBody)
	}
	if got := parseTagsJSON(mustGetRule(activeRule.ID, groupID).TagsJson); !slices.Equal(got, []string{"food-shop", "weekly"}) {
		t.Fatalf("active rule tags = %v, want [food-shop weekly]", got)
	}
	assertLatestMergeLog(
		"Renamed tag #market to #food-shop (1 recurring rule)",
		[]string{"market"},
		"food-shop",
		0,
		1,
		forbidden,
	)

	// Default include_recurring=true multi-tag merge dedups an active rule that already contains target_tag.
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE recurring_rules SET tags_json = ? WHERE id = ?`, `["groceries","weekly","pantry-box"]`, activeRule.ID); err != nil {
		t.Fatalf("seed active rule with target_tag: %v", err)
	}
	mrRes, mrBody := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": []string{"weekly", "pantry-box"},
		"target_tag":  "groceries",
	})
	if mrRes.IsError || int(mrBody["updated_expenses"].(float64)) != 0 || int(mrBody["updated_recurring_rules"].(float64)) != 1 {
		t.Fatalf("expected multi-tag recurring rule merge/dedup, got isError=%v body=%+v", mrRes.IsError, mrBody)
	}
	if got := parseTagsJSON(mustGetRule(activeRule.ID, groupID).TagsJson); !slices.Equal(got, []string{"groceries"}) {
		t.Fatalf("active rule dedup tags = %v, want [groceries]", got)
	}

	// 11. Tag-limit guard rolls back entire transaction if a legacy expense exceeds maxTagsPerExpense.
	logsBeforeExpRB := countMergeLogs(groupID)
	legacyTags := make([]string, 0, maxTagsPerExpense+2)
	legacyTags = append(legacyTags, "legacy-src")
	for i := 0; i < maxTagsPerExpense+1; i++ {
		legacyTags = append(legacyTags, fmt.Sprintf("t%d", i))
	}
	legacyExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Legacy Bulk",
		"expense_date":    recentDate,
		"amount_minor":    500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET tags_json = ? WHERE id = ?`, marshalJSONString(legacyTags, "[]"), legacyExpID); err != nil {
		t.Fatalf("seed legacy tags: %v", err)
	}
	// Strictly newer date so validRollbackExpID is visited first (DESC order), verifying rollback of earlier mutation.
	validRollbackExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Should Roll Back",
		"expense_date":    newerDate,
		"amount_minor":    500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"legacy-src"},
	})
	rbRes, rbBody := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": []string{"legacy-src"},
		"target_tag":  "legacy-dst",
	})
	if !rbRes.IsError || rbBody["error"] != "validation_error" {
		t.Fatalf("expected validation_error from expense maxTagsPerExpense guard, got isError=%v body=%+v", rbRes.IsError, rbBody)
	}
	if got := parseTagsJSON(mustGetExp(validRollbackExpID, groupID).TagsJson); !slices.Equal(got, []string{"legacy-src"}) {
		t.Fatalf("expected rollback on sibling expense, got tags=%v", got)
	}
	if got := parseTagsJSON(mustGetExp(legacyExpID, groupID).TagsJson); !slices.Equal(got, legacyTags) {
		t.Fatalf("expected legacy expense unchanged, got tags=%v", got)
	}
	if got := countMergeLogs(groupID); got != logsBeforeExpRB {
		t.Fatalf("rolled-back expense merge wrote activity log: got=%d want=%d", got, logsBeforeExpRB)
	}

	// 12. Tag-limit guard on active recurring rule rolls back earlier expense mutation and writes zero logs.
	logsBeforeRuleRB := countMergeLogs(groupID)
	ruleRBExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Valid Before Rule Rollback",
		"expense_date":    newerDate,
		"amount_minor":    500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"rule-rb-src"},
	})
	legacyRuleTags := make([]string, 0, maxTagsPerExpense+2)
	legacyRuleTags = append(legacyRuleTags, "rule-rb-src")
	for i := 0; i < maxTagsPerExpense+1; i++ {
		legacyRuleTags = append(legacyRuleTags, fmt.Sprintf("rt%d", i))
	}
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE recurring_rules SET tags_json = ? WHERE id = ?`, marshalJSONString(legacyRuleTags, "[]"), activeRule.ID); err != nil {
		t.Fatalf("seed legacy recurring rule tags: %v", err)
	}
	rrbRes, rrbBody := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": []string{"rule-rb-src"},
		"target_tag":  "rule-rb-dst",
	})
	if !rrbRes.IsError || rrbBody["error"] != "validation_error" {
		t.Fatalf("expected validation_error from recurring rule maxTagsPerExpense guard, got isError=%v body=%+v", rrbRes.IsError, rrbBody)
	}
	if got := parseTagsJSON(mustGetExp(ruleRBExpID, groupID).TagsJson); !slices.Equal(got, []string{"rule-rb-src"}) {
		t.Fatalf("expected rollback on expense when recurring rule exceeds maxTagsPerExpense, got tags=%v", got)
	}
	if got := parseTagsJSON(mustGetRule(activeRule.ID, groupID).TagsJson); !slices.Equal(got, legacyRuleTags) {
		t.Fatalf("expected legacy recurring rule unchanged, got tags=%v", got)
	}
	if got := countMergeLogs(groupID); got != logsBeforeRuleRB {
		t.Fatalf("rolled-back recurring rule merge wrote activity log: got=%d want=%d", got, logsBeforeRuleRB)
	}
}
