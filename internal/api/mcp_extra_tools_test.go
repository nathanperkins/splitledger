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
	today := time.Now().UTC().Format("2006-01-02")

	var fxHits atomic.Int32
	h := newMCPTestHarnessWithConfigure(t, []string{"alex@example.com"}, nil, 40, func(sqlDB *sql.DB, queries *sqlc.Queries, deps *Deps) {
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
		deps.FXService = fx.NewService(queries, fx.WithBaseURL(fxServer.URL))
	})
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))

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
		IntervalCount:   1,
		IntervalUnit:    "months",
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
		IntervalCount:   1,
		IntervalUnit:    "months",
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
