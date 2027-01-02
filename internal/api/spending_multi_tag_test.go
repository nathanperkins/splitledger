package api

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSpendingMultiTagFiltersExportsAndTrends(t *testing.T) {
	ts, sessions, _, alex, sam, _, _, _ := setupRefundAPITest(t)

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Multi Tag Group",
		"member_ids":     []string{sam.ID},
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

	mustExp := func(payload map[string]any) ExpenseDetailDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}

	// Multi-tagged expense matching both selected tags must be counted only once.
	bothExp := mustExp(map[string]any{
		"payee":           "Market Co",
		"description":     "Weekly food",
		"amount_minor":    6000,
		"expense_date":    "2026-12-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly", "food"},
	})
	mustExp(map[string]any{
		"payee":           "Bistro",
		"description":     "Dinner out",
		"amount_minor":    4000,
		"expense_date":    "2026-12-12",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
		"tags":            []string{"date-night"},
	})
	mustExp(map[string]any{
		"payee":           "Metro",
		"description":     "Train card",
		"amount_minor":    2500,
		"expense_date":    "2026-12-15",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Transport",
	})
	mustExp(map[string]any{
		"payee":           "City Power",
		"description":     "Electric",
		"amount_minor":    5000,
		"expense_date":    "2026-12-20",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Utilities",
		"tags":            []string{"bills"},
	})
	// Confirmed refund on the multi-tagged expense must also be deducted once.
	r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gid+"/expenses/"+bothExp.ID+"/refunds", map[string]any{
		"description":         "Damaged item",
		"refund_date":         "2026-12-18",
		"amount_minor":        1000,
		"received_by_user_id": alex.ID,
		"mode":                "proportional",
		"status":              "confirmed",
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
	}

	// 1. Multi-tag OR union counts bothExp once (gross=10000, refund=1000, net=9000).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet,
		"/api/groups/"+gid+"/spending?month=2026-12&tag=weekly&tag=food&tag=%23DATE%20NIGHT&include_items=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET multi-tag spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var sum SpendingSummaryDTO
	if err := json.Unmarshal(body, &sum); err != nil {
		t.Fatalf("decode summary: %v", err)
	}
	if sum.ActiveTag != "" || !slices.Equal(sum.ActiveTags, []string{"weekly", "food", "date-night"}) || sum.ActiveUntagged {
		t.Fatalf("unexpected active tags: single=%q list=%v untagged=%v", sum.ActiveTag, sum.ActiveTags, sum.ActiveUntagged)
	}
	if sum.GrossSpendMinor != 10000 || sum.ConfirmedRefundsMinor != 1000 || sum.NetSpendMinor != 9000 {
		t.Fatalf("multi-tag totals double-counted or wrong: gross=%d ref=%d net=%d", sum.GrossSpendMinor, sum.ConfirmedRefundsMinor, sum.NetSpendMinor)
	}
	if len(sum.Items) != 3 {
		t.Fatalf("expected 3 items (2 exp + 1 ref), got %d: %+v", len(sum.Items), sum.Items)
	}

	// 2. Single tag populates legacy ActiveTag alongside ActiveTags.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet,
		"/api/groups/"+gid+"/spending?month=2026-12&tag=%23Weekly", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET single-tag status=%d body=%s", resp.StatusCode, string(body))
	}
	var singleSum SpendingSummaryDTO
	if err := json.Unmarshal(body, &singleSum); err != nil {
		t.Fatalf("decode singleSum: %v", err)
	}
	if singleSum.ActiveTag != "weekly" || !slices.Equal(singleSum.ActiveTags, []string{"weekly"}) {
		t.Fatalf("unexpected single active tag: %q %v", singleSum.ActiveTag, singleSum.ActiveTags)
	}

	// 3. Combining multiple tags + untagged=true OR union (6000+4000+2500=12500 gross, 1000 ref, 11500 net).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet,
		"/api/groups/"+gid+"/spending?month=2026-12&tag=weekly&tag=date-night&untagged=true&include_items=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET multi-tag+untagged status=%d body=%s", resp.StatusCode, string(body))
	}
	var combined SpendingSummaryDTO
	if err := json.Unmarshal(body, &combined); err != nil {
		t.Fatalf("decode combined: %v", err)
	}
	if combined.ActiveTag != "" || !slices.Equal(combined.ActiveTags, []string{"weekly", "date-night"}) || !combined.ActiveUntagged {
		t.Fatalf("unexpected combined flags: single=%q list=%v untagged=%v", combined.ActiveTag, combined.ActiveTags, combined.ActiveUntagged)
	}
	if combined.GrossSpendMinor != 12500 || combined.ConfirmedRefundsMinor != 1000 || combined.NetSpendMinor != 11500 {
		t.Fatalf("unexpected combined totals: gross=%d ref=%d net=%d", combined.GrossSpendMinor, combined.ConfirmedRefundsMinor, combined.NetSpendMinor)
	}

	// 4. Trends endpoint matches net spend with multi-tag + untagged.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet,
		"/api/groups/"+gid+"/spending/trends?month=2026-12&months=1&tag=weekly&tag=food&untagged=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET multi-tag trends status=%d body=%s", resp.StatusCode, string(body))
	}
	var trends SpendingTrendsDTO
	if err := json.Unmarshal(body, &trends); err != nil {
		t.Fatalf("decode trends: %v", err)
	}
	if trends.ActiveTag != "" || !slices.Equal(trends.ActiveTags, []string{"weekly", "food"}) || !trends.ActiveUntagged {
		t.Fatalf("unexpected trends active tags: %+v", trends)
	}
	if len(trends.Points) != 1 || trends.Points[0].NetSpendMinor != 7500 {
		t.Fatalf("unexpected trends points (want 7500): %+v", trends.Points)
	}

	// 5. Export JSON and CSV match multi-tag + untagged OR union.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet,
		"/api/groups/"+gid+"/spending/export?format=json&period=month&month=2026-12&tag=weekly&tag=date-night&untagged=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET export json status=%d body=%s", resp.StatusCode, string(body))
	}
	var expReport SpendingReportExport
	if err := json.Unmarshal(body, &expReport); err != nil {
		t.Fatalf("decode export json: %v", err)
	}
	if expReport.Filters.Tag != "" || !slices.Equal(expReport.Filters.Tags, []string{"weekly", "date-night"}) || !expReport.Filters.Untagged {
		t.Fatalf("unexpected export filters: %+v", expReport.Filters)
	}
	if expReport.Summary.NetSpendMinor != 11500 || len(expReport.Items) != 4 {
		t.Fatalf("unexpected export summary/items: net=%d items=%d", expReport.Summary.NetSpendMinor, len(expReport.Items))
	}

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet,
		"/api/groups/"+gid+"/spending/export?format=csv&period=month&month=2026-12&tag=weekly&tag=food&untagged=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET export csv status=%d body=%s", resp.StatusCode, string(body))
	}
	rows, err := csv.NewReader(strings.NewReader(string(body))).ReadAll()
	if err != nil {
		t.Fatalf("parse export csv: %v", err)
	}
	// Header + Market Co + Metro + refund = 4 rows.
	if len(rows) != 4 {
		t.Fatalf("expected 4 CSV rows (header + 3 records), got %d: %v", len(rows), rows)
	}

	// 6. Validation limits: >50 tags, >64 runes, or >256 raw bytes return 422; 64 runes accepted.
	ok64 := strings.Repeat("é", maxSpendingTagFilterLen)
	rOk, bOk := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&tag="+url.QueryEscape(ok64), nil)
	if rOk.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for 64-rune tag, got %d body=%s", rOk.StatusCode, string(bOk))
	}
	manyQs := url.Values{"month": {"2026-12"}}
	for i := 0; i < maxSpendingTagFilters+1; i++ {
		manyQs.Add("tag", "t"+string(rune('a'+(i%26))))
	}
	for _, ep := range []string{
		"/api/groups/" + gid + "/spending?" + manyQs.Encode(),
		"/api/groups/" + gid + "/spending/trends?" + manyQs.Encode(),
		"/api/groups/" + gid + "/spending/export?format=json&period=month&" + manyQs.Encode(),
	} {
		r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, ep, nil)
		if r.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422 for >50 tags on %s, got %d", ep, r.StatusCode)
		}
	}
	for _, badTag := range []string{strings.Repeat("a", maxSpendingTagFilterLen+1), strings.Repeat("é", maxSpendingTagFilterLen+1), strings.Repeat(" ", maxSpendingTagRawLen+1)} {
		qTag := url.QueryEscape(badTag)
		for _, ep := range []string{
			"/api/groups/" + gid + "/spending?period=month&month=2026-12&tag=" + qTag,
			"/api/groups/" + gid + "/spending/trends?month=2026-12&tag=" + qTag,
			"/api/groups/" + gid + "/spending/export?format=json&period=month&month=2026-12&tag=" + qTag,
		} {
			r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, ep, nil)
			if r.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("expected 422 for invalid tag len=%d on %s, got %d", len(badTag), ep, r.StatusCode)
			}
		}
	}
}

func TestMCPMultiTagSpendingTools(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 30)
	gid := mustCreateGroup(t, h, h.alex.ID, "MCP Multi Tag", "USD", []string{h.sam.ID})
	now := time.Now().UTC()
	curMonth := now.Format("2006-01")
	curDate := curMonth + "-01"
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", now.Add(time.Hour))

	marketID := mustCreateExpense(t, h, h.alex.ID, gid, map[string]any{
		"payee":           "Market Both",
		"amount_minor":    5000,
		"expense_date":    curDate,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly", "food"},
	})
	if _, err := h.srvDB.Exec(`UPDATE expenses SET receipt_uri = 'secret-receipt-key.jpg' WHERE id = ?`, marketID); err != nil {
		t.Fatalf("seed receipt_uri: %v", err)
	}
	mustCreateExpense(t, h, h.alex.ID, gid, map[string]any{
		"payee":           "Train Untagged",
		"amount_minor":    2000,
		"expense_date":    curDate,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
		"category":        "Transport",
	})
	mustCreateExpense(t, h, h.alex.ID, gid, map[string]any{
		"payee":           "Power Bills",
		"amount_minor":    3000,
		"expense_date":    curDate,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
		"category":        "Utilities",
		"tags":            []string{"bills"},
	})

	assertActiveTags := func(name string, payload map[string]any, want []string) {
		t.Helper()
		raw, ok := payload["active_tags"].([]any)
		if !ok || len(raw) != len(want) {
			t.Fatalf("%s active_tags = %#v, want %v", name, payload["active_tags"], want)
		}
		for i, w := range want {
			if raw[i] != w {
				t.Fatalf("%s active_tags[%d] = %#v, want %q", name, i, raw[i], w)
			}
		}
	}

	// get_spending_summary: tags overrides legacy tag, combinable with untagged, deduplicated totals & by_payee, no receipt_uri leak.
	res, body := h.callTool(t, roTok, "get_spending_summary", map[string]any{
		"group_id":         gid,
		"period":           "month",
		"month":            curMonth,
		"tag":              "bills",
		"tags":             []string{"weekly", "food"},
		"untagged":         true,
		"include_by_payee": true,
	})
	if res.IsError {
		t.Fatalf("get_spending_summary error: %+v", body)
	}
	if int64(body["net_spend_minor"].(float64)) != 7000 || body["active_untagged"] != true || body["active_tag"] != "" {
		t.Fatalf("unexpected summary payload: %+v", body)
	}
	assertActiveTags("get_spending_summary", body, []string{"weekly", "food"})
	byPayee, ok := body["by_payee"].([]any)
	if !ok || len(byPayee) != 2 {
		t.Fatalf("expected 2 by_payee rows (Market Both, Train Untagged), got %#v", body["by_payee"])
	}
	payeeTotals := make(map[string]int64, len(byPayee))
	for _, entry := range byPayee {
		m := entry.(map[string]any)
		payeeTotals[m["payee"].(string)] = int64(m["net_spend_minor"].(float64))
	}
	if payeeTotals["Market Both"] != 5000 || payeeTotals["Train Untagged"] != 2000 {
		t.Fatalf("unexpected by_payee totals: %+v", payeeTotals)
	}
	u := body["url"].(string)
	if !strings.Contains(u, "tag=weekly") || !strings.Contains(u, "tag=food") || !strings.Contains(u, "untagged=true") {
		t.Fatalf("expected multi-tag + untagged URL, got %q", u)
	}
	rawText := res.Content[0].Text
	if strings.Contains(rawText, "receipt_uri") || strings.Contains(rawText, "secret-receipt-key.jpg") {
		t.Fatalf("MCP response leaked receipt_uri or value: %s", rawText)
	}

	// get_monthly_spending single-month + multi-month range modes.
	sRes, sBody := h.callTool(t, roTok, "get_monthly_spending", map[string]any{
		"group_id": gid,
		"month":    curMonth,
		"tags":     []string{"weekly", "bills"},
		"untagged": true,
	})
	if sRes.IsError || int64(sBody["net_spend_minor"].(float64)) != 10000 {
		t.Fatalf("get_monthly_spending single unexpected: isErr=%v body=%+v", sRes.IsError, sBody)
	}
	assertActiveTags("get_monthly_spending single", sBody, []string{"weekly", "bills"})
	rRes, rBody := h.callTool(t, roTok, "get_monthly_spending", map[string]any{
		"group_id":   gid,
		"from_month": curMonth,
		"to_month":   curMonth,
		"tags":       []string{"weekly", "food"},
		"untagged":   true,
	})
	totals, _ := rBody["totals"].(map[string]any)
	if rRes.IsError || int64(totals["net_spend_minor"].(float64)) != 7000 {
		t.Fatalf("get_monthly_spending range unexpected: isErr=%v body=%+v", rRes.IsError, rBody)
	}
	assertActiveTags("get_monthly_spending range", rBody, []string{"weekly", "food"})
	if rURL := rBody["url"].(string); !strings.Contains(rURL, "tag=weekly") || !strings.Contains(rURL, "tag=food") || !strings.Contains(rURL, "untagged=true") {
		t.Fatalf("unexpected range url: %q", rURL)
	}

	// MCP validation limits: >50 tags or >64-char tag rejected.
	tooMany := make([]string, maxSpendingTagFilters+1)
	for i := range tooMany {
		tooMany[i] = "tag"
	}
	tooLong := strings.Repeat("a", maxSpendingTagFilterLen+1)
	for _, tc := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"get_spending_summary", map[string]any{"group_id": gid, "period": "month", "month": curMonth, "tags": tooMany}, "50"},
		{"get_spending_summary", map[string]any{"group_id": gid, "period": "month", "month": curMonth, "tags": []string{tooLong}}, "64"},
		{"get_monthly_spending", map[string]any{"group_id": gid, "month": curMonth, "tags": tooMany}, "50"},
		{"get_monthly_spending", map[string]any{"group_id": gid, "month": curMonth, "tags": []string{tooLong}}, "64"},
	} {
		h.callToolExpectRejected(t, roTok, tc.tool, tc.args, tc.want)
	}
}
