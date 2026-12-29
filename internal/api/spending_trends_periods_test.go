package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestSpendingTrendsAPI(t *testing.T) {
	ts, sessions, _, alex, sam, eve, _, _ := setupRefundAPITest(t)

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Trends Group",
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
	getTrends := func(actor, qs string) SpendingTrendsDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodGet, "/api/groups/"+gid+"/spending/trends"+qs, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET trends%s status=%d body=%s", qs, r.StatusCode, string(b))
		}
		var out SpendingTrendsDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode trends%s: %v", qs, err)
		}
		return out
	}

	// Auth & membership checks.
	resp, _ = doRefundReq(t, ts, sessions, "", http.MethodGet, "/api/groups/"+gid+"/spending/trends?month=2026-01", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth trends status=%d want 401", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, eve.ID, http.MethodGet, "/api/groups/"+gid+"/spending/trends?month=2026-01", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member trends status=%d want 403", resp.StatusCode)
	}

	// 422 validation errors for bad month and out-of-range/invalid months.
	badQueries := []string{
		"",
		"?month=2026-13",
		"?month=2026-00",
		"?month=bad",
		"?month=2026-01&months=0",
		"?month=2026-01&months=-3",
		"?month=2026-01&months=13",
		"?month=2026-01&months=abc",
	}
	for _, qs := range badQueries {
		resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/trends"+qs, nil)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("trends%s status=%d want 422 body=%s", qs, resp.StatusCode, string(body))
		}
	}

	// Empty / all-zero 3M window returns all 3 months with zeros and no delta pct.
	empty := getTrends(alex.ID, "?month=2026-01")
	if empty.Months != 3 || len(empty.Points) != 3 {
		t.Fatalf("empty default trends = %+v, want 3 points", empty)
	}
	if empty.Points[0].Month != "2025-11" || empty.Points[1].Month != "2025-12" || empty.Points[2].Month != "2026-01" {
		t.Fatalf("year rollover months = %+v, want 2025-11..2026-01", empty.Points)
	}
	if empty.AverageNetSpendMinor != 0 || empty.DeltaVsPriorMinor == nil || *empty.DeltaVsPriorMinor != 0 || empty.DeltaVsPriorPct != nil {
		t.Fatalf("unexpected empty summary: %+v", empty)
	}

	// Seed multi-month data spanning 2025-10 through 2026-01 (with 2025-09, 2025-10 empty except 2025-08).
	// 2025-08: Groceries $40.00 (Alex+Sam)
	_ = mustExp(alex.ID, map[string]any{
		"payee":           "Aug Market",
		"expense_date":    "2025-08-15",
		"amount_minor":    4000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	// 2025-11: Groceries $100.00 (Alex+Sam, #weekly) -> net 10000
	novExp := mustExp(alex.ID, map[string]any{
		"payee":           "Nov Market",
		"expense_date":    "2025-11-10",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	// Deleted expense in 2025-11 must be excluded.
	delExp := mustExp(alex.ID, map[string]any{
		"payee":           "Deleted Order",
		"expense_date":    "2025-11-12",
		"amount_minor":    9900,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gid+"/expenses/"+delExp.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete expense status=%d body=%s", resp.StatusCode, string(body))
	}

	// 2025-12: Sam personal Dining $80.00 (#solo) -> excluded when involved_only=true for Alex.
	_ = mustExp(sam.ID, map[string]any{
		"payee":           "Sam Solo Dinner",
		"expense_date":    "2025-12-05",
		"amount_minor":    8000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
		"category":        "Dining",
		"tags":            []string{"solo"},
	})
	// 2025-12: Confirmed refund $20.00 linked to Nov Groceries (reduces Dec net spend!).
	_ = mustRef(alex.ID, novExp.ID, map[string]any{
		"refund_date":  "2025-12-20",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 2000,
	})
	// 2026-01: Groceries $120.00 (Alex+Sam, #weekly) plus $15.00 pending refund (excluded from net) and $10.00 confirmed refund.
	janExp := mustExp(alex.ID, map[string]any{
		"payee":           "Jan Market",
		"expense_date":    "2026-01-04",
		"amount_minor":    12000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	_ = mustRef(alex.ID, janExp.ID, map[string]any{
		"refund_date":  "2026-01-06",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 1500,
	})
	_ = mustRef(alex.ID, janExp.ID, map[string]any{
		"refund_date":  "2026-01-07",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 1000,
	})

	// 3M ending 2026-01 (default all-group):
	// 2025-11: gross=10000 confirmed=0    net=10000 pending=0
	// 2025-12: gross=8000  confirmed=2000 net=6000  pending=0
	// 2026-01: gross=12000 confirmed=1000 net=11000 pending=1500
	// Average: (10000+6000+11000)/3 = 9000
	// Delta vs prior: 11000 - 6000 = +5000 (+83.3%)
	t3 := getTrends(alex.ID, "?month=2026-01&months=3")
	if t3.Months != 3 || len(t3.Points) != 3 {
		t.Fatalf("t3 unexpected len: %+v", t3)
	}
	want3 := []SpendingTrendPointDTO{
		{Month: "2025-11", GrossSpendMinor: 10000, ConfirmedRefundsMinor: 0, NetSpendMinor: 10000, PendingRefundsMinor: 0},
		{Month: "2025-12", GrossSpendMinor: 8000, ConfirmedRefundsMinor: 2000, NetSpendMinor: 6000, PendingRefundsMinor: 0},
		{Month: "2026-01", GrossSpendMinor: 12000, ConfirmedRefundsMinor: 1000, NetSpendMinor: 11000, PendingRefundsMinor: 1500},
	}
	for i, w := range want3 {
		if t3.Points[i] != w {
			t.Fatalf("t3 point[%d] = %+v, want %+v", i, t3.Points[i], w)
		}
	}
	if t3.AverageNetSpendMinor != 9000 {
		t.Fatalf("t3 avg = %d, want 9000", t3.AverageNetSpendMinor)
	}
	if t3.DeltaVsPriorMinor == nil || *t3.DeltaVsPriorMinor != 5000 {
		t.Fatalf("t3 delta minor = %v, want 5000", t3.DeltaVsPriorMinor)
	}
	if t3.DeltaVsPriorPct == nil || *t3.DeltaVsPriorPct != 83.3 {
		t.Fatalf("t3 delta pct = %v, want 83.3", t3.DeltaVsPriorPct)
	}

	// Category filter (case-insensitive) + tag filter:
	// 2025-11: net=10000, 2025-12: gross=0 confirmed=2000 net=-2000 (cross-month refund!), 2026-01: net=11000
	// Average: (10000 - 2000 + 11000)/3 = 19000/3 = 6333.33 -> 6333
	// Delta: 11000 - (-2000) = 13000; prior <= 0 so DeltaVsPriorPct must be nil!
	tCat := getTrends(alex.ID, "?month=2026-01&months=3&category=groceries&tag=WEEKLY")
	if tCat.ActiveCategory != "Groceries" || tCat.ActiveTag != "weekly" {
		t.Fatalf("tCat filters = cat:%q tag:%q, want Groceries/weekly", tCat.ActiveCategory, tCat.ActiveTag)
	}
	if tCat.Points[1].NetSpendMinor != -2000 {
		t.Fatalf("tCat 2025-12 net = %d, want -2000", tCat.Points[1].NetSpendMinor)
	}
	if tCat.AverageNetSpendMinor != 6333 {
		t.Fatalf("tCat avg = %d, want 6333", tCat.AverageNetSpendMinor)
	}
	if tCat.DeltaVsPriorMinor == nil || *tCat.DeltaVsPriorMinor != 13000 {
		t.Fatalf("tCat delta = %v, want 13000", tCat.DeltaVsPriorMinor)
	}
	if tCat.DeltaVsPriorPct != nil {
		t.Fatalf("tCat delta pct = %v, want nil when prior <= 0", *tCat.DeltaVsPriorPct)
	}

	// involved_only=true excludes Sam's solo $80 expense in 2025-12 for Alex.
	tInv := getTrends(alex.ID, "?month=2026-01&months=3&involved_only=true")
	if !tInv.InvolvedOnly || tInv.Points[1].GrossSpendMinor != 0 || tInv.Points[1].NetSpendMinor != -2000 {
		t.Fatalf("tInv unexpected: %+v", tInv)
	}

	// 6M ending 2026-01 includes sparse months 2025-09 & 2025-10 with zeros and 2025-08 with 4000.
	t6 := getTrends(alex.ID, "?month=2026-01&months=6")
	if len(t6.Points) != 6 || t6.Points[0].Month != "2025-08" || t6.Points[0].NetSpendMinor != 4000 ||
		t6.Points[1].Month != "2025-09" || t6.Points[1].NetSpendMinor != 0 ||
		t6.Points[2].Month != "2025-10" || t6.Points[2].NetSpendMinor != 0 {
		t.Fatalf("t6 unexpected points: %+v", t6.Points)
	}
	// Sum over 6M: 4000 + 0 + 0 + 10000 + 6000 + 11000 = 31000 / 6 = 5166.666 -> 5167 (half away from zero).
	if t6.AverageNetSpendMinor != 5167 {
		t.Fatalf("t6 avg = %d, want 5167", t6.AverageNetSpendMinor)
	}

	// 12M window returns 12 chronological months ending 2026-01 (starts 2025-02).
	t12 := getTrends(alex.ID, "?month=2026-01&months=12")
	if len(t12.Points) != 12 || t12.Points[0].Month != "2025-02" || t12.Points[11].Month != "2026-01" {
		t.Fatalf("t12 unexpected bounds: len=%d first=%s last=%s", len(t12.Points), t12.Points[0].Month, t12.Points[len(t12.Points)-1].Month)
	}

	// 1M window omits delta fields.
	t1 := getTrends(alex.ID, "?month=2026-01&months=1")
	if len(t1.Points) != 1 || t1.AverageNetSpendMinor != 11000 || t1.DeltaVsPriorMinor != nil || t1.DeltaVsPriorPct != nil {
		t.Fatalf("t1 unexpected: %+v", t1)
	}

	// Parity check: /spending/trends point for 2026-01 matches GET /spending?month=2026-01 identically.
	for _, extraQS := range []string{"", "&involved_only=true", "&category=groceries&tag=WEEKLY"} {
		resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-01"+extraQS, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET spending%s status=%d body=%s", extraQS, resp.StatusCode, string(body))
		}
		var sum SpendingSummaryDTO
		if err := json.Unmarshal(body, &sum); err != nil {
			t.Fatalf("decode spending%s: %v", extraQS, err)
		}
		tr := getTrends(alex.ID, "?month=2026-01&months=3"+extraQS)
		last := tr.Points[len(tr.Points)-1]
		if last.GrossSpendMinor != sum.GrossSpendMinor ||
			last.ConfirmedRefundsMinor != sum.ConfirmedRefundsMinor ||
			last.NetSpendMinor != sum.NetSpendMinor ||
			last.PendingRefundsMinor != sum.PendingRefundsMinor ||
			tr.ActiveCategory != sum.ActiveCategory ||
			tr.ActiveTag != sum.ActiveTag ||
			tr.InvolvedOnly != sum.InvolvedOnly {
			t.Fatalf("parity mismatch for %q: trend=%+v summary=%+v", extraQS, tr, sum)
		}
	}

	// prior == 0 && curr > 0 omits delta_vs_prior_pct (no division by zero).
	// Using 2025-10 (0) -> 2025-11 (10000) in a 2M window ending 2025-11.
	tPriorZero := getTrends(alex.ID, "?month=2025-11&months=2")
	if tPriorZero.Points[0].NetSpendMinor != 0 || tPriorZero.Points[1].NetSpendMinor != 10000 {
		t.Fatalf("tPriorZero points = %+v, want [0, 10000]", tPriorZero.Points)
	}
	if tPriorZero.DeltaVsPriorMinor == nil || *tPriorZero.DeltaVsPriorMinor != 10000 {
		t.Fatalf("tPriorZero delta minor = %v, want 10000", tPriorZero.DeltaVsPriorMinor)
	}
	if tPriorZero.DeltaVsPriorPct != nil {
		t.Fatalf("tPriorZero delta pct = %v, want nil when prior == 0", *tPriorZero.DeltaVsPriorPct)
	}

	// Leap-year rollover: 2024-03 with months=3 returns 2024-01, 2024-02, 2024-03.
	tLeap := getTrends(alex.ID, "?month=2024-03&months=3")
	if len(tLeap.Points) != 3 ||
		tLeap.Points[0].Month != "2024-01" ||
		tLeap.Points[1].Month != "2024-02" ||
		tLeap.Points[2].Month != "2024-03" {
		t.Fatalf("leap-year rollover points = %+v, want 2024-01..2024-03", tLeap.Points)
	}

	// Negative half-away-from-zero average rounding:
	// 2025-10: 0, 2025-11: -1000, 2025-12: -1001 => sum=-2001, 2M window avg = -2001/2 = -1000.5 -> -1001.
	// Using a fresh group so earlier expenses do not affect the sum.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Negative Avg Group",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create neg group status=%d body=%s", resp.StatusCode, string(body))
	}
	var negGrp GroupDetailDTO
	if err := json.Unmarshal(body, &negGrp); err != nil {
		t.Fatalf("decode negGrp: %v", err)
	}
	negExpResp, negExpBody := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+negGrp.ID+"/expenses", map[string]any{
		"payee":           "Old Purchase",
		"expense_date":    "2025-09-10",
		"amount_minor":    5000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Shopping",
	})
	if negExpResp.StatusCode != http.StatusCreated {
		t.Fatalf("create negExp status=%d body=%s", negExpResp.StatusCode, string(negExpBody))
	}
	var negExp ExpenseDetailDTO
	if err := json.Unmarshal(negExpBody, &negExp); err != nil {
		t.Fatalf("decode negExp: %v", err)
	}
	for _, refPayload := range []map[string]any{
		{"refund_date": "2025-11-10", "mode": "proportional", "status": "confirmed", "amount_minor": 1000},
		{"refund_date": "2025-12-10", "mode": "proportional", "status": "confirmed", "amount_minor": 1001},
	} {
		rr, rb := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+negGrp.ID+"/expenses/"+negExp.ID+"/refunds", refPayload)
		if rr.StatusCode != http.StatusCreated {
			t.Fatalf("create neg refund status=%d body=%s", rr.StatusCode, string(rb))
		}
	}
	nr, nb := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+negGrp.ID+"/spending/trends?month=2025-12&months=2", nil)
	if nr.StatusCode != http.StatusOK {
		t.Fatalf("GET neg trends status=%d body=%s", nr.StatusCode, string(nb))
	}
	var negTrends SpendingTrendsDTO
	if err := json.Unmarshal(nb, &negTrends); err != nil {
		t.Fatalf("decode negTrends: %v", err)
	}
	if negTrends.AverageNetSpendMinor != -1001 {
		t.Fatalf("negTrends avg = %d, want -1001 (half away from zero)", negTrends.AverageNetSpendMinor)
	}
}

func TestSpendingPeriodBreakoutsAndScopeAPI(t *testing.T) {
	ts, sessions, _, alex, sam, _, _, _ := setupRefundAPITest(t)

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Period Breakouts",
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
	getSpending := func(actor, query string) SpendingSummaryDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodGet, "/api/groups/"+gid+"/spending"+query, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET spending%s status=%d body=%s", query, r.StatusCode, string(b))
		}
		var out SpendingSummaryDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode spending%s: %v", query, err)
		}
		return out
	}

	// Validation: invalid period / quarter / year / scope / trend_months -> 400; invalid month -> 422.
	for _, bad := range []string{
		"?period=decade",
		"?period=quarter&quarter=2026-Q5",
		"?period=quarter&quarter=2026-12",
		"?period=quarter&quarter=0000-Q1",
		"?period=year&year=26",
		"?period=year&year=0000",
		"?period=month&month=2026-12&scope=personal",
		"?period=month&month=2026-12&trend_months=0",
		"?period=month&month=2026-12&trend_months=13",
		"?period=month&month=2026-12&trend_months=-1",
	} {
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending"+bad, nil)
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("GET spending%s status=%d want 400 body=%s", bad, r.StatusCode, string(b))
		}
	}
	for _, n := range []int{1, 12} {
		s := getSpending(alex.ID, fmt.Sprintf("?period=month&month=2026-12&trend_months=%d", n))
		if len(s.Trends) != n {
			t.Fatalf("trend_months=%d got %d buckets", n, len(s.Trends))
		}
	}
	r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?period=month&month=2026-13", nil)
	if r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid month status=%d want 422 body=%s", r.StatusCode, string(b))
	}

	// Seed multi-year ledger data:
	// 2024-06-15: Travel $200.00 (equal 50/50 -> Alex 10000, Sam 10000), tag "summer"
	mustExp(alex.ID, map[string]any{
		"description":     "2024 Flight",
		"amount_minor":    20000,
		"expense_date":    "2024-06-15",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Travel",
		"tags":            []string{"summer"},
	})
	// 2025-12-20: Shopping $80.00 (equal -> Alex 4000, Sam 4000), tag "winter"
	exp2025 := mustExp(alex.ID, map[string]any{
		"description":     "2025 Winter Coat",
		"amount_minor":    8000,
		"expense_date":    "2025-12-20",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Shopping",
		"tags":            []string{"winter"},
	})
	// Cross-period confirmed refund on 2026-01-10 for $20.00 (equal credit -> Alex 1000, Sam 1000)
	mustRef(alex.ID, exp2025.ID, map[string]any{
		"description":         "Coat partial refund",
		"refund_date":         "2026-01-10",
		"mode":                "custom",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
		"amount_minor":        2000,
		"custom_credits":      map[string]int64{alex.ID: 1000, sam.ID: 1000},
	})
	// 2026-10-05 (Q4): Groceries $100.00 (exact 60/40 -> Alex 6000, Sam 4000), tag "weekly"
	expOct := mustExp(alex.ID, map[string]any{
		"description":     "October Groceries",
		"amount_minor":    10000,
		"expense_date":    "2026-10-05",
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 6000, sam.ID: 4000},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	// CRITICAL: Refund received by SAM (received_by_user_id: sam.ID), NOT Alex,
	// with custom credits {alex: 1500, sam: 1000}.
	// Alex's my_share MUST drop by CreditedByUser[alex] = 1500 (NOT RefundUserNet = -1500 or 0)!
	// Sam's my_share MUST drop by CreditedByUser[sam] = 1000 (NOT RefundUserNet = 1500)!
	mustRef(sam.ID, expOct.ID, map[string]any{
		"description":         "Damaged produce credit",
		"refund_date":         "2026-11-02",
		"mode":                "custom",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"amount_minor":        2500,
		"custom_credits":      map[string]int64{alex.ID: 1500, sam.ID: 1000},
	})
	// Pending refund in Q4 (2026-12-03): $10.00 (equal -> Alex 500, Sam 500)
	mustRef(alex.ID, expOct.ID, map[string]any{
		"description":         "Pending bottle return",
		"refund_date":         "2026-12-03",
		"mode":                "custom",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"amount_minor":        1000,
		"custom_credits":      map[string]int64{alex.ID: 500, sam.ID: 500},
	})
	// 2026-12-12 (Q4): Sam's personal expense $50.00 (Sam owes 5000, Alex owes 0)
	mustExp(sam.ID, map[string]any{
		"description":     "Sam Headphones",
		"amount_minor":    5000,
		"expense_date":    "2026-12-12",
		"paid_by_user_id": sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{sam.ID: 5000},
		"category":        "Shopping",
		"tags":            []string{"personal"},
	})

	// 1. Month period (backward compatible ?month=2026-11 with trends).
	nov := getSpending(alex.ID, "?month=2026-11&trend_months=3")
	if nov.Period != "month" || nov.Scope != "group" || nov.Month != "2026-11" || nov.PeriodLabel != "November 2026" {
		t.Fatalf("unexpected nov metadata: %+v", nov)
	}
	if nov.FromDate != "2026-11-01" || nov.ToDate != "2026-11-30" {
		t.Fatalf("unexpected nov bounds: %s..%s", nov.FromDate, nov.ToDate)
	}
	if nov.GrossSpendMinor != 0 || nov.ConfirmedRefundsMinor != 2500 || nov.NetSpendMinor != -2500 {
		t.Fatalf("unexpected nov group totals: %+v", nov)
	}
	if len(nov.Trends) != 3 || nov.Trends[0].Key != "2026-09" || nov.Trends[1].Key != "2026-10" || nov.Trends[2].Key != "2026-11" || !nov.Trends[2].IsActive {
		t.Fatalf("unexpected nov trends: %+v", nov.Trends)
	}
	if nov.Trends[1].NetSpendMinor != 10000 || nov.Trends[2].NetSpendMinor != -2500 {
		t.Fatalf("unexpected nov trend values: %+v", nov.Trends)
	}

	// 2. Quarter period (2026-Q4): group vs my_share!
	// Group Q4: gross = 10000 + 5000 = 15000, confirmed = 2500, net = 12500, pending = 1000
	q4Group := getSpending(alex.ID, "?period=quarter&quarter=2026-Q4&scope=group&include_items=true")
	if q4Group.Period != "quarter" || q4Group.Month != "2026-Q4" || q4Group.PeriodLabel != "Q4 2026" || q4Group.FromDate != "2026-10-01" || q4Group.ToDate != "2026-12-31" {
		t.Fatalf("unexpected q4Group meta: %+v", q4Group)
	}
	if q4Group.GrossSpendMinor != 15000 || q4Group.ConfirmedRefundsMinor != 2500 || q4Group.NetSpendMinor != 12500 || q4Group.PendingRefundsMinor != 1000 {
		t.Fatalf("unexpected q4Group totals: %+v", q4Group)
	}
	if len(q4Group.Trends) != 3 || q4Group.Trends[0].Key != "2026-10" || q4Group.Trends[1].Key != "2026-11" || q4Group.Trends[2].Key != "2026-12" {
		t.Fatalf("unexpected q4Group trends: %+v", q4Group.Trends)
	}
	if q4Group.Trends[0].NetSpendMinor != 10000 || q4Group.Trends[1].NetSpendMinor != -2500 || q4Group.Trends[2].NetSpendMinor != 5000 {
		t.Fatalf("unexpected q4Group trend amounts: %+v", q4Group.Trends)
	}
	assertSpendingItemsReconcile(t, "q4Group", q4Group)

	// Alex my_share Q4 (refund received by SAM, credited 1500 to Alex!):
	// Gross = 6000 (Sam's personal 5000 excluded!), Confirmed = 1500, Net = 4500, Pending = 500.
	q4Alex := getSpending(alex.ID, "?period=quarter&quarter=2026-q4&scope=my_share&include_items=true")
	if q4Alex.Month != "2026-Q4" || q4Alex.Scope != "my_share" {
		t.Fatalf("unexpected q4Alex meta: %+v", q4Alex)
	}
	if q4Alex.GrossSpendMinor != 6000 || q4Alex.ConfirmedRefundsMinor != 1500 || q4Alex.NetSpendMinor != 4500 || q4Alex.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected q4Alex my_share totals (must use CreditedByUser, not RefundUserNet): %+v", q4Alex)
	}
	if q4Alex.Trends[0].NetSpendMinor != 6000 || q4Alex.Trends[1].NetSpendMinor != -1500 || q4Alex.Trends[2].NetSpendMinor != 0 {
		t.Fatalf("unexpected q4Alex my_share trends: %+v", q4Alex.Trends)
	}
	assertSpendingItemsReconcile(t, "q4Alex", q4Alex)
	// Verify total_amount_minor is populated on split items in my_share mode.
	foundExpTotal := false
	foundRefTotal := false
	for _, it := range q4Alex.Items {
		if it.Kind == "expense" && it.AmountMinor == 6000 && it.TotalAmountMinor != nil && *it.TotalAmountMinor == 10000 {
			foundExpTotal = true
		}
		if it.Kind == "refund" && it.RefundStatus == "confirmed" && it.AmountMinor == 1500 && it.TotalAmountMinor != nil && *it.TotalAmountMinor == 2500 {
			foundRefTotal = true
		}
	}
	if !foundExpTotal || !foundRefTotal {
		t.Fatalf("expected total_amount_minor on split my_share items, got %+v", q4Alex.Items)
	}

	// Sam my_share Q4 (Sam received $25 refund, credited only 1000!):
	// Gross = 4000 + 5000 = 9000, Confirmed = 1000, Net = 8000, Pending = 500.
	q4Sam := getSpending(sam.ID, "?period=quarter&quarter=2026-Q4&scope=my_share&include_items=true")
	if q4Sam.GrossSpendMinor != 9000 || q4Sam.ConfirmedRefundsMinor != 1000 || q4Sam.NetSpendMinor != 8000 || q4Sam.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected q4Sam my_share totals: %+v", q4Sam)
	}
	assertSpendingItemsReconcile(t, "q4Sam", q4Sam)

	// 3. Year period (2026): includes cross-period Jan 2026 refund (-2000 group, -1000 alex) + Q4 items.
	// 12 monthly trend bars Jan..Dec.
	y2026Group := getSpending(alex.ID, "?period=year&year=2026&scope=group")
	if y2026Group.Period != "year" || y2026Group.Month != "2026" || y2026Group.FromDate != "2026-01-01" || y2026Group.ToDate != "2026-12-31" {
		t.Fatalf("unexpected y2026Group meta: %+v", y2026Group)
	}
	if y2026Group.GrossSpendMinor != 15000 || y2026Group.ConfirmedRefundsMinor != 4500 || y2026Group.NetSpendMinor != 10500 || y2026Group.PendingRefundsMinor != 1000 {
		t.Fatalf("unexpected y2026Group totals: %+v", y2026Group)
	}
	if len(y2026Group.Trends) != 12 || y2026Group.Trends[0].Key != "2026-01" || y2026Group.Trends[11].Key != "2026-12" {
		t.Fatalf("expected 12 monthly trend buckets for year period, got %+v", y2026Group.Trends)
	}
	if y2026Group.Trends[0].NetSpendMinor != -2000 || y2026Group.Trends[9].NetSpendMinor != 10000 || y2026Group.Trends[10].NetSpendMinor != -2500 || y2026Group.Trends[11].NetSpendMinor != 5000 {
		t.Fatalf("unexpected y2026Group trend values: %+v", y2026Group.Trends)
	}

	// Category + Tag filter across year period and my_share scope.
	y2026AlexGroc := getSpending(alex.ID, "?period=year&year=2026&scope=my_share&category=Groceries&tag=weekly&include_items=true")
	if y2026AlexGroc.GrossSpendMinor != 6000 || y2026AlexGroc.ConfirmedRefundsMinor != 1500 || y2026AlexGroc.NetSpendMinor != 4500 || y2026AlexGroc.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected y2026AlexGroc totals: %+v", y2026AlexGroc)
	}
	if y2026AlexGroc.Trends[0].NetSpendMinor != 0 || y2026AlexGroc.Trends[9].NetSpendMinor != 6000 || y2026AlexGroc.Trends[10].NetSpendMinor != -1500 {
		t.Fatalf("unexpected y2026AlexGroc filtered trends: %+v", y2026AlexGroc.Trends)
	}
	assertSpendingItemsReconcile(t, "y2026AlexGroc", y2026AlexGroc)

	// 4. All-time period: yearly bars spanning 2024 through max(2026, current UTC year).
	// Group all-time: gross = 20000 + 8000 + 10000 + 5000 = 43000; confirmed = 2000 + 2500 = 4500; net = 38500; pending = 1000
	expectedEndYear := 2026
	if cur := time.Now().UTC().Year(); cur > expectedEndYear {
		expectedEndYear = cur
	}
	expectedAllTimeLen := expectedEndYear - 2024 + 1

	allGroup := getSpending(alex.ID, "?period=all_time&scope=group&include_items=true")
	if allGroup.Period != "all_time" || allGroup.PeriodLabel != "All Time" || allGroup.FromDate != "2024-06-15" || allGroup.ToDate != "2026-12-12" {
		t.Fatalf("unexpected allGroup meta: %+v", allGroup)
	}
	if allGroup.GrossSpendMinor != 43000 || allGroup.ConfirmedRefundsMinor != 4500 || allGroup.NetSpendMinor != 38500 || allGroup.PendingRefundsMinor != 1000 {
		t.Fatalf("unexpected allGroup totals: %+v", allGroup)
	}
	if len(allGroup.Trends) != expectedAllTimeLen || allGroup.Trends[0].Key != "2024" || allGroup.Trends[1].Key != "2025" || allGroup.Trends[2].Key != "2026" {
		t.Fatalf("unexpected allGroup yearly trend buckets (want len=%d): %+v", expectedAllTimeLen, allGroup.Trends)
	}
	if allGroup.Trends[0].Granularity != "year" || allGroup.Trends[0].NetSpendMinor != 20000 || allGroup.Trends[1].NetSpendMinor != 8000 || allGroup.Trends[2].NetSpendMinor != 10500 {
		t.Fatalf("unexpected allGroup trend values: %+v", allGroup.Trends)
	}
	assertSpendingItemsReconcile(t, "allGroup", allGroup)

	// Alex my_share all-time filtered by tag=winter (cross-year expense + refund):
	// Gross = 4000 (2025), Confirmed = 1000 (2026), Net = 3000!
	allAlexWinter := getSpending(alex.ID, "?period=all_time&scope=my_share&tag=winter&include_items=true")
	if allAlexWinter.GrossSpendMinor != 4000 || allAlexWinter.ConfirmedRefundsMinor != 1000 || allAlexWinter.NetSpendMinor != 3000 {
		t.Fatalf("unexpected allAlexWinter totals: %+v", allAlexWinter)
	}
	if len(allAlexWinter.Trends) != expectedAllTimeLen || allAlexWinter.Trends[0].NetSpendMinor != 0 || allAlexWinter.Trends[1].NetSpendMinor != 4000 || allAlexWinter.Trends[2].NetSpendMinor != -1000 {
		t.Fatalf("unexpected allAlexWinter yearly trends (want len=%d): %+v", expectedAllTimeLen, allAlexWinter.Trends)
	}
	assertSpendingItemsReconcile(t, "allAlexWinter", allAlexWinter)

	// 5. All-time on a brand-new empty group returns empty trends and zero totals.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Empty Spending Group",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create empty group status=%d body=%s", resp.StatusCode, string(body))
	}
	var emptyGrp GroupDetailDTO
	if err := json.Unmarshal(body, &emptyGrp); err != nil {
		t.Fatalf("decode emptyGrp: %v", err)
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+emptyGrp.ID+"/spending?period=all_time&scope=my_share", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty all_time status=%d body=%s", resp.StatusCode, string(body))
	}
	var emptySum SpendingSummaryDTO
	if err := json.Unmarshal(body, &emptySum); err != nil {
		t.Fatalf("decode emptySum: %v", err)
	}
	if emptySum.NetSpendMinor != 0 || emptySum.FromDate != "" || emptySum.ToDate != "" || len(emptySum.Trends) != 0 {
		t.Fatalf("unexpected empty all_time summary: %+v", emptySum)
	}
}

func TestSpendingEdgeCasesBreakoutsAndMyShare(t *testing.T) {
	ts, sessions, _, alex, sam, _, _, _ := setupRefundAPITest(t)

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Edge Cases Group",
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
	mustRef := func(actor, expID string, payload map[string]any) {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
	}
	getSpending := func(actor, query string) SpendingSummaryDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodGet, "/api/groups/"+gid+"/spending"+query, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET spending%s status=%d body=%s", query, r.StatusCode, string(b))
		}
		var out SpendingSummaryDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode spending%s: %v", query, err)
		}
		return out
	}

	// 1. Mixed-category itemized receipt + partial refund in my_share: sum(by_category) == net_spend_minor.
	mixed := mustExp(alex.ID, map[string]any{
		"description":     "Target Mixed Run",
		"amount_minor":    10000,
		"tax_minor":       0,
		"tip_minor":       0,
		"expense_date":    "2026-02-14",
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 6001, sam.ID: 3999},
		"category":        "Shopping",
		"items": []map[string]any{
			{"name": "Apples", "amount_minor": 3000, "quantity": 1, "category": "Groceries", "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"name": "Lamp", "amount_minor": 7000, "quantity": 1, "category": "Household", "assigned_user_ids": []string{alex.ID, sam.ID}},
		},
	})
	mustRef(sam.ID, mixed.ID, map[string]any{
		"description":         "Partial mixed return",
		"refund_date":         "2026-02-20",
		"mode":                "custom",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"amount_minor":        1500,
		"custom_credits":      map[string]int64{alex.ID: 901, sam.ID: 599},
	})
	febAlex := getSpending(alex.ID, "?period=month&month=2026-02&scope=my_share&include_items=true")
	if febAlex.GrossSpendMinor != 6001 || febAlex.ConfirmedRefundsMinor != 901 || febAlex.NetSpendMinor != 5100 {
		t.Fatalf("unexpected febAlex mixed totals: %+v", febAlex)
	}
	var catSum int64
	for _, c := range febAlex.ByCategory {
		catSum += c.NetSpendMinor
	}
	if catSum != febAlex.NetSpendMinor {
		t.Fatalf("mixed my_share by_category sum=%d != net=%d (%+v)", catSum, febAlex.NetSpendMinor, febAlex.ByCategory)
	}
	assertSpendingItemsReconcile(t, "febAlexMixed", febAlex)

	// 2. scope=my_share&involved_only=true excludes caller-paid $0-owed expense (involved_only forced false in DTO).
	mustExp(alex.ID, map[string]any{
		"description":     "Paid for Sam only",
		"amount_minor":    4000,
		"expense_date":    "2026-02-25",
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{sam.ID: 4000},
		"category":        "Dining",
	})
	febBoth := getSpending(alex.ID, "?period=month&month=2026-02&scope=my_share&involved_only=true")
	if febBoth.InvolvedOnly {
		t.Fatalf("expected involved_only=false when scope=my_share")
	}
	if febBoth.GrossSpendMinor != 6001 || febBoth.NetSpendMinor != 5100 {
		t.Fatalf("expected caller-paid $0-owed expense excluded in my_share: %+v", febBoth)
	}

	// 3. Exact quarter and year boundaries: 2025-12-31, 2026-01-01, 2026-03-31, 2026-04-01.
	mustExp(alex.ID, map[string]any{
		"description":     "NYE 2025",
		"amount_minor":    1000,
		"expense_date":    "2025-12-31",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
	})
	mustExp(alex.ID, map[string]any{
		"description":     "NYD 2026",
		"amount_minor":    2000,
		"expense_date":    "2026-01-01",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
	})
	mustExp(alex.ID, map[string]any{
		"description":     "Q1 end",
		"amount_minor":    3000,
		"expense_date":    "2026-03-31",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
	})
	mustExp(alex.ID, map[string]any{
		"description":     "Q2 start",
		"amount_minor":    4000,
		"expense_date":    "2026-04-01",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
	})
	q1 := getSpending(alex.ID, "?period=quarter&quarter=2026-Q1&scope=group")
	// Includes 2026-01-01 (2000), 2026-02-14 (10000 - 1500 = 8500), 2026-02-25 (4000), 2026-03-31 (3000) -> 17500.
	if q1.NetSpendMinor != 17500 {
		t.Fatalf("expected Q1 net=17500 excluding 2025-12-31 and 2026-04-01, got %+v", q1)
	}
	y2025 := getSpending(alex.ID, "?period=year&year=2025&scope=group")
	if y2025.NetSpendMinor != 1000 {
		t.Fatalf("expected 2025 net=1000 (2025-12-31 only), got %+v", y2025)
	}

	// 4. Sparse-year all_time cap: typo year 1900 + 2026 preserves sum(trends) == net_spend_minor.
	mustExp(alex.ID, map[string]any{
		"description":     "Typo year 1900",
		"amount_minor":    700,
		"expense_date":    "1900-05-01",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Other",
	})
	sparseAll := getSpending(alex.ID, "?period=all_time&scope=group")
	if len(sparseAll.Trends) != 3 {
		t.Fatalf("expected sparse 3 active years [1900, 2025, 2026], got %+v", sparseAll.Trends)
	}
	if sparseAll.Trends[0].Key != "1900" || sparseAll.Trends[1].Key != "2025" || sparseAll.Trends[2].Key != "2026" {
		t.Fatalf("unexpected sparse years: %+v", sparseAll.Trends)
	}
	var trendSum int64
	for _, b := range sparseAll.Trends {
		trendSum += b.NetSpendMinor
	}
	if trendSum != sparseAll.NetSpendMinor {
		t.Fatalf("sparse all_time trendSum=%d != net=%d", trendSum, sparseAll.NetSpendMinor)
	}
}
