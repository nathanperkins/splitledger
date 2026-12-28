package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/api"
)

func mustDecodeJSON[T any](t *testing.T, body []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode json %s: %v", string(body), err)
	}
	return out
}

func subscribePush(t *testing.T, env *pushInviteEnv, userID, endpoint string) {
	t.Helper()
	resp, raw := env.do(t, http.MethodPost, "/api/push/subscribe", map[string]any{
		"endpoint": endpoint,
		"keys": map[string]any{
			"p256dh": "BLhN5v1",
			"auth":   "tBHItJI",
		},
	}, userID)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("subscribe push %s status=%d body=%s", userID, resp.StatusCode, string(raw))
	}
}

func createTestExpense(t *testing.T, env *pushInviteEnv, userID, desc, cat, date, splitMode string, amountMinor int64) string {
	t.Helper()
	body := map[string]any{
		"payee":           desc,
		"description":     desc,
		"category":        cat,
		"amount_minor":    amountMinor,
		"paid_by_user_id": userID,
		"expense_date":    date,
		"split_mode":      splitMode,
	}
	if splitMode == "equal" {
		body["participants"] = []string{env.alex.ID, env.sam.ID}
	}
	resp, raw := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", body, userID)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("create expense status=%d body=%s", resp.StatusCode, string(raw))
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode expense id: %v", err)
	}
	return out.ID
}

func createTestRefund(t *testing.T, env *pushInviteEnv, userID, expenseID, date, status string, amountMinor int64) string {
	t.Helper()
	resp, raw := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses/"+expenseID+"/refunds", map[string]any{
		"amount_minor":        amountMinor,
		"description":         "Credit",
		"refund_date":         date,
		"status":              status,
		"received_by_user_id": userID,
		"mode":                "proportional",
	}, userID)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("create refund status=%d body=%s", resp.StatusCode, string(raw))
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode refund id: %v", err)
	}
	return out.ID
}

func TestGroupBudgetsCRUDValidationAuthAndSharedNetSpend(t *testing.T) {
	env := newPushInviteEnv(t, false)
	now := time.Now().UTC()
	firstOfMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	curYM := firstOfMonth.Format("2006-01")
	curDate := curYM + "-05"
	prevYM := firstOfMonth.AddDate(0, -1, 0).Format("2006-01")
	prevDate := prevYM + "-10"
	nextYM := firstOfMonth.AddDate(0, 1, 0).Format("2006-01")

	// Initially empty
	resp, raw := env.do(t, http.MethodGet, "/api/groups/"+env.group.ID+"/budgets?month="+curYM, nil, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get initial status=%d body=%s", resp.StatusCode, string(raw))
	}
	initDTO := mustDecodeJSON[api.GroupBudgetsStatusDTO](t, raw)
	if initDTO.HasBudgets || initDTO.Overall != nil || len(initDTO.Categories) != 0 {
		t.Fatalf("expected empty budgets, got %+v", initDTO)
	}
	if !initDTO.IsCurrentMonth || initDTO.PacePct < 1 || initDTO.PacePct > 100 {
		t.Fatalf("unexpected current month pace: %+v", initDTO)
	}

	// Non-member rejected with 403 on GET, PUT, DELETE
	for _, tc := range []struct {
		method string
		body   any
	}{
		{http.MethodGet, nil},
		{http.MethodPut, map[string]any{"overall_target_minor": 10000, "categories": []any{}}},
		{http.MethodDelete, nil},
	} {
		resp, _ := env.do(t, tc.method, "/api/groups/"+env.group.ID+"/budgets", tc.body, env.jordan.ID)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for non-member %s, got %d", tc.method, resp.StatusCode)
		}
	}

	// Validation: invalid overall target, duplicate categories (case-insensitive), empty category
	for _, bad := range []map[string]any{
		{"overall_target_minor": 0, "categories": []any{}},
		{"categories": []map[string]any{
			{"category": "Groceries", "target_minor": 5000},
			{"category": "groceries", "target_minor": 6000},
		}},
		{"categories": []map[string]any{
			{"category": "   ", "target_minor": 5000},
		}},
	} {
		resp, raw := env.do(t, http.MethodPut, "/api/groups/"+env.group.ID+"/budgets", bad, env.alex.ID)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422 for %+v, got %d body=%s", bad, resp.StatusCode, string(raw))
		}
	}

	// Seed shared + personal expenses and confirmed/pending refunds
	grocExp := createTestExpense(t, env, env.alex.ID, "Market", "Groceries", curDate, "equal", 10000)
	_ = createTestExpense(t, env, env.sam.ID, "Dinner", "Dining", curDate, "equal", 5000)
	persExp := createTestExpense(t, env, env.alex.ID, "Solo Headphones", "Groceries", curDate, "personal", 20000)
	createTestRefund(t, env, env.alex.ID, grocExp, curDate, "confirmed", 2000) // lowers Groceries shared net to 8000
	createTestRefund(t, env, env.alex.ID, grocExp, curDate, "pending", 1500)   // ignored
	createTestRefund(t, env, env.alex.ID, persExp, curDate, "confirmed", 5000) // ignored (parent is personal)
	// Past month shared expense
	_ = createTestExpense(t, env, env.alex.ID, "Last Month Shop", "Groceries", prevDate, "equal", 4000)

	// Configure budgets: overall $200.00, Groceries $100.00, Dining $40.00
	resp, raw = env.do(t, http.MethodPut, "/api/groups/"+env.group.ID+"/budgets", map[string]any{
		"overall_target_minor": 20000,
		"categories": []map[string]any{
			{"category": "Groceries", "target_minor": 10000},
			{"category": "Dining", "target_minor": 4000},
		},
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put budgets status=%d body=%s", resp.StatusCode, string(raw))
	}
	saved := mustDecodeJSON[api.GroupBudgetsStatusDTO](t, raw)
	if !saved.HasBudgets || saved.Overall == nil {
		t.Fatalf("expected budgets saved, got %+v", saved)
	}
	// Shared net spend: Groceries (10000 - 2000 = 8000) + Dining (5000) = 13000; personal excluded!
	if saved.Overall.SpentMinor != 13000 || saved.Overall.RemainingMinor != 7000 || saved.Overall.Status != "ok" {
		t.Fatalf("unexpected overall status: %+v", saved.Overall)
	}
	// Sorted by used_pct desc: Dining 125% (over) before Groceries 80% (warning)
	if len(saved.Categories) != 2 {
		t.Fatalf("expected 2 category rows, got %d", len(saved.Categories))
	}
	dining, groc := saved.Categories[0], saved.Categories[1]
	if dining.Category != "Dining" || dining.SpentMinor != 5000 || dining.RemainingMinor != -1000 || dining.Status != "over" || dining.UsedPct != 125 {
		t.Fatalf("unexpected dining row: %+v", dining)
	}
	if groc.Category != "Groceries" || groc.SpentMinor != 8000 || groc.RemainingMinor != 2000 || groc.Status != "warning" || groc.UsedPct != 80 {
		t.Fatalf("unexpected groceries row: %+v", groc)
	}

	// Past month pace = 100%, future month pace = 0%
	_, raw = env.do(t, http.MethodGet, "/api/groups/"+env.group.ID+"/budgets?month="+prevYM, nil, env.sam.ID)
	prevDTO := mustDecodeJSON[api.GroupBudgetsStatusDTO](t, raw)
	if prevDTO.IsCurrentMonth || prevDTO.PacePct != 100 || prevDTO.Overall == nil || prevDTO.Overall.SpentMinor != 4000 {
		t.Fatalf("unexpected past month dto: %+v", prevDTO)
	}

	_, raw = env.do(t, http.MethodGet, "/api/groups/"+env.group.ID+"/budgets?month="+nextYM, nil, env.sam.ID)
	nextDTO := mustDecodeJSON[api.GroupBudgetsStatusDTO](t, raw)
	if nextDTO.IsCurrentMonth || nextDTO.PacePct != 0 || nextDTO.Overall == nil || nextDTO.Overall.SpentMinor != 0 {
		t.Fatalf("unexpected future month dto: %+v", nextDTO)
	}

	// DELETE clears budgets
	resp, raw = env.do(t, http.MethodDelete, "/api/groups/"+env.group.ID+"/budgets", nil, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete budgets status=%d body=%s", resp.StatusCode, string(raw))
	}
	_, raw = env.do(t, http.MethodGet, "/api/groups/"+env.group.ID+"/budgets?month="+curYM, nil, env.alex.ID)
	cleared := mustDecodeJSON[api.GroupBudgetsStatusDTO](t, raw)
	if cleared.HasBudgets || cleared.Overall != nil || len(cleared.Categories) != 0 {
		t.Fatalf("expected cleared budgets, got %+v", cleared)
	}
}

func TestBudgetThresholdPushAlertsAndDedup(t *testing.T) {
	env := newPushInviteEnv(t, true)
	subscribePush(t, env, env.alex.ID, "https://fcm.googleapis.com/fcm/send/alex-device")
	subscribePush(t, env, env.sam.ID, "https://fcm.googleapis.com/fcm/send/sam-device")

	now := time.Now().UTC()
	firstOfMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	curDate := firstOfMonth.Format("2006-01") + "-05"
	prevDate := firstOfMonth.AddDate(0, -1, 0).Format("2006-01") + "-10"

	alertsOff := false
	resp, raw := env.do(t, http.MethodPut, "/api/groups/"+env.group.ID+"/budgets", map[string]any{
		"categories": []map[string]any{
			{"category": "Groceries", "target_minor": 10000, "alerts_enabled": true},
			{"category": "Dining", "target_minor": 10000, "alerts_enabled": true},
			{"category": "Travel", "target_minor": 10000, "alerts_enabled": alertsOff},
		},
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put budgets status=%d body=%s", resp.StatusCode, string(raw))
	}

	budgetEvents := func() []spyPushEvent {
		var out []spyPushEvent
		for _, ev := range env.sender.events() {
			if strings.HasPrefix(ev.msg.Tag, "budget-") {
				out = append(out, ev)
			}
		}
		return out
	}

	// 1. Backdated past-month expense exceeding 100% sends zero alerts.
	env.sender.reset()
	_ = createTestExpense(t, env, env.alex.ID, "Old Groceries", "Groceries", prevDate, "equal", 15000)
	if got := len(budgetEvents()); got != 0 {
		t.Fatalf("past-month expense fired %d budget alerts, want 0", got)
	}

	// 2. Category with alerts disabled sends zero alerts.
	env.sender.reset()
	_ = createTestExpense(t, env, env.alex.ID, "Train", "Travel", curDate, "equal", 12000)
	if got := len(budgetEvents()); got != 0 {
		t.Fatalf("alerts_enabled=false fired %d budget alerts, want 0", got)
	}

	// 3. Crossing 80% notifies BOTH Alex (actor) and Sam.
	env.sender.reset()
	_ = createTestExpense(t, env, env.alex.ID, "Trader Joes", "Groceries", curDate, "equal", 8500)
	evts := budgetEvents()
	if len(evts) != 2 {
		t.Fatalf("expected 2 budget alerts (both members) at 85%%, got %d: %+v", len(evts), evts)
	}
	if !strings.Contains(evts[0].msg.Title, "85%") || !strings.HasSuffix(evts[0].msg.Tag, "-80") {
		t.Fatalf("unexpected 80%% alert payload: %+v", evts[0].msg)
	}

	// 4. Another expense still in 80-99% does NOT resend 80% alert.
	env.sender.reset()
	_ = createTestExpense(t, env, env.alex.ID, "Corner Shop", "Groceries", curDate, "equal", 1000)
	if got := len(budgetEvents()); got != 0 {
		t.Fatalf("expected 0 duplicate 80%% alerts at 95%%, got %d", got)
	}

	// 5. Crossing 100% sends 100% alert to both members.
	env.sender.reset()
	_ = createTestExpense(t, env, env.alex.ID, "Cheese", "Groceries", curDate, "equal", 1000)
	evts = budgetEvents()
	if len(evts) != 2 || !strings.HasSuffix(evts[0].msg.Tag, "-100") {
		t.Fatalf("expected 2 budget alerts at 100%%, got %d: %+v", len(evts), evts)
	}

	// 6. Direct jump from <80% to >=100% sends ONLY 100% (no 80% ping).
	env.sender.reset()
	diningExp := createTestExpense(t, env, env.sam.ID, "Tasting Menu", "Dining", curDate, "equal", 11000)
	evts = budgetEvents()
	if len(evts) != 2 {
		t.Fatalf("expected 2 alerts (100%% only for 2 members) on direct jump, got %d: %+v", len(evts), evts)
	}
	for _, ev := range evts {
		if !strings.HasSuffix(ev.msg.Tag, "-100") {
			t.Fatalf("expected only -100 tag on direct jump, got %s", ev.msg.Tag)
		}
	}

	// 7. Dropping to 85% via refund does NOT fire a stale 80% alert.
	env.sender.reset()
	createTestRefund(t, env, env.sam.ID, diningExp, curDate, "confirmed", 2500)
	if got := len(budgetEvents()); got != 0 {
		t.Fatalf("expected 0 stale 80%% alerts after refund drop, got %d: %+v", got, budgetEvents())
	}

	// 8. DELETE clears alert history so re-adding budgets re-enables alerts in the same month.
	delResp, _ := env.do(t, http.MethodDelete, "/api/groups/"+env.group.ID+"/budgets", nil, env.alex.ID)
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("delete budgets status=%d", delResp.StatusCode)
	}
	reResp, _ := env.do(t, http.MethodPut, "/api/groups/"+env.group.ID+"/budgets", map[string]any{
		"categories": []map[string]any{
			{"category": "Dining", "target_minor": 10000, "alerts_enabled": true},
		},
	}, env.alex.ID)
	if reResp.StatusCode != http.StatusOK {
		t.Fatalf("re-put budgets status=%d", reResp.StatusCode)
	}
	env.sender.reset()
	_ = createTestExpense(t, env, env.sam.ID, "Dessert", "Dining", curDate, "equal", 500)
	evts = budgetEvents()
	if len(evts) != 2 || !strings.HasSuffix(evts[0].msg.Tag, "-80") {
		t.Fatalf("expected 2 re-enabled 80%% alerts after DELETE+PUT, got %d: %+v", len(evts), evts)
	}
}
