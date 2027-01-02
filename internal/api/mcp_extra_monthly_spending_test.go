package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
)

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

func TestMCPGetMonthlySpendingInvolvementFilter(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com", "eve@example.com"}, nil, 40)
	eve := seedInternalTestUser(t, ctx, h.queries, db.NewID(), "eve@example.com", "Eve", "eve-v")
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

	// Combinable OR union: tag="no-tag" + untagged=true returns both (1500 + 4000 = 5500).
	resUnion, unionBody := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id": groupID,
		"month":    "2026-03",
		"tag":      "no-tag",
		"untagged": true,
	})
	if resUnion.IsError {
		t.Fatalf("expected tag+untagged=true OR union to succeed, got %s", resUnion.Content[0].Text)
	}
	if int64(unionBody["net_spend_minor"].(float64)) != 5500 || unionBody["active_untagged"] != true || unionBody["active_tag"] != "no-tag" {
		t.Fatalf("unexpected tag+untagged OR union payload: %+v", unionBody)
	}
	if u := unionBody["url"].(string); !strings.Contains(u, "tag=no-tag") || !strings.Contains(u, "untagged=true") {
		t.Fatalf("expected URL with both tag=no-tag and untagged=true, got %q", u)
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
