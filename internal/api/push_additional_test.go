package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/push"
)

func subscribeUserForPush(t *testing.T, env *pushInviteEnv, userID, endpoint string) {
	t.Helper()
	resp, body := env.do(t, http.MethodPost, "/api/push/subscribe", map[string]any{
		"endpoint": endpoint,
		"keys":     map[string]string{"p256dh": "p256dh-" + userID, "auth": "auth-" + userID},
	}, userID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("subscribe %s failed (%d): %s", userID, resp.StatusCode, string(body))
	}
}

func TestBulkEditPushNotifications(t *testing.T) {
	env := newPushInviteEnv(t, true)
	subscribeUserForPush(t, env, env.alex.ID, "https://push.example.com/alex")
	subscribeUserForPush(t, env, env.sam.ID, "https://push.example.com/sam")

	createExp := func(desc string, amt int64) api.ExpenseDetailDTO {
		resp, body := env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", env.group.ID), map[string]any{
			"description":     desc,
			"expense_date":    "2026-12-20",
			"amount_minor":    amt,
			"paid_by_user_id": env.alex.ID,
			"split_mode":      "equal",
			"participants":    []string{env.alex.ID, env.sam.ID},
		}, env.alex.ID)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create expense %q failed (%d): %s", desc, resp.StatusCode, string(body))
		}
		var detail api.ExpenseDetailDTO
		if err := json.Unmarshal(body, &detail); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return detail
	}

	e1 := createExp("Coffee", 1200)
	e2 := createExp("Lunch", 2400)
	env.flushPush(t)

	// 1. Multi-expense bulk edit sends exactly one summary push to Sam (not Alex).
	env.sender.reset()
	resp, body := env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/bulk", env.group.ID), map[string]any{
		"expense_ids": []string{e1.ID, e2.ID},
		"tags_add":    []string{"racing"},
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bulk edit failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	got := env.sender.events()
	if len(got) != 1 {
		t.Fatalf("expected 1 summary push, got %d: %+v", len(got), got)
	}
	if got[0].sub.UserID != env.sam.ID {
		t.Fatalf("expected recipient Sam, got %s", got[0].sub.UserID)
	}
	if got[0].msg.Title != "Household" {
		t.Fatalf("unexpected title: %q", got[0].msg.Title)
	}
	if got[0].msg.Body != "Alex bulk-edited 2 expenses (added #racing)" {
		t.Fatalf("unexpected bulk edit push body: %q", got[0].msg.Body)
	}
	if got[0].msg.URL != "/groups/"+env.group.ID+"/activity" {
		t.Fatalf("unexpected url: %q", got[0].msg.URL)
	}
	if got[0].msg.Tag != "bulk-edit-"+env.group.ID {
		t.Fatalf("unexpected tag: %q", got[0].msg.Tag)
	}

	// 2. No-op bulk edit sends 0 pushes.
	env.sender.reset()
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/bulk", env.group.ID), map[string]any{
		"expense_ids": []string{e1.ID, e2.ID},
		"tags_add":    []string{"racing"},
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("no-op bulk edit failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 0 {
		t.Fatalf("expected 0 pushes on no-op bulk edit, got %+v", got)
	}

	// 3. Single-expense bulk edit sends 1 accurate push deep-linked to that expense.
	env.sender.reset()
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/bulk", env.group.ID), map[string]any{
		"expense_ids": []string{e1.ID},
		"tags_add":    []string{"racing", "trip"},
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("single bulk edit failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	got = env.sender.events()
	if len(got) != 1 {
		t.Fatalf("expected 1 push for single-expense bulk edit, got %d: %+v", len(got), got)
	}
	if got[0].msg.Body != "Alex edited Coffee (added #trip)" {
		t.Fatalf("unexpected single bulk edit push body: %q", got[0].msg.Body)
	}
	wantSingleURL := "/groups/" + env.group.ID + "/expenses/" + e1.ID
	if got[0].msg.URL != wantSingleURL {
		t.Fatalf("unexpected single bulk edit url: got %q, want %q", got[0].msg.URL, wantSingleURL)
	}
	if got[0].msg.Tag != "expense-"+e1.ID {
		t.Fatalf("unexpected single bulk edit tag: got %q, want %q", got[0].msg.Tag, "expense-"+e1.ID)
	}

	// 4. Mixed metadata + recurring link bulk edit on 2 expenses.
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring", env.group.ID), map[string]any{
		"description":     "Monthly Club",
		"amount_minor":    5000,
		"paid_by_user_id": env.alex.ID,
		"next_run_date":   "2026-12-01",
	}, env.alex.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create recurring failed (%d): %s", resp.StatusCode, string(body))
	}
	var rule api.RecurringRuleDTO
	if err := json.Unmarshal(body, &rule); err != nil {
		t.Fatalf("decode recurring rule: %v", err)
	}
	env.sender.reset()
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/bulk", env.group.ID), map[string]any{
		"expense_ids":       []string{e1.ID, e2.ID},
		"metadata_set":      map[string]string{"project": "winter"},
		"recurring_action":  "link",
		"recurring_rule_id": rule.ID,
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mixed bulk edit failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	got = env.sender.events()
	if len(got) != 1 || got[0].msg.Body != "Alex bulk-edited 2 expenses (set metadata project · linked to Monthly Club)" {
		t.Fatalf("unexpected mixed bulk edit push: %+v", got)
	}

	// 5. Large tag list triggers push body truncation (<= 240 runes).
	longTags := make([]string, 0, 12)
	for i := 0; i < 12; i++ {
		longTags = append(longTags, fmt.Sprintf("tag-%02d-%s", i, strings.Repeat("x", 24)))
	}
	env.sender.reset()
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/bulk", env.group.ID), map[string]any{
		"expense_ids":  []string{e1.ID, e2.ID},
		"tags_replace": longTags,
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("long-tags bulk edit failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	got = env.sender.events()
	if len(got) != 1 {
		t.Fatalf("expected 1 push for long-tags bulk edit, got %d", len(got))
	}
	if runeLen := utf8.RuneCountInString(got[0].msg.Body); runeLen != 240 {
		t.Fatalf("expected truncated push body of 240 runes, got %d: %q", runeLen, got[0].msg.Body)
	}

	// 6. Failed bulk edit requests (422 empty payload, 409 deleted expense) send 0 pushes.
	env.sender.reset()
	resp, _ = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/bulk", env.group.ID), map[string]any{
		"expense_ids": []string{e1.ID},
	}, env.alex.ID)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on empty bulk edit, got %d", resp.StatusCode)
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 0 {
		t.Fatalf("expected 0 pushes on 422 bulk edit, got %+v", got)
	}

	e3 := createExp("ToDelete", 500)
	resp, body = env.do(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", env.group.ID, e3.ID), nil, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete e3 failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	env.sender.reset()
	resp, _ = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/bulk", env.group.ID), map[string]any{
		"expense_ids": []string{e3.ID},
		"tags_add":    []string{"nope"},
	}, env.alex.ID)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on bulk editing deleted expense, got %d", resp.StatusCode)
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 0 {
		t.Fatalf("expected 0 pushes on 409 bulk edit, got %+v", got)
	}
}

func TestRestoreExpensePushNotification(t *testing.T) {
	env := newPushInviteEnv(t, true)
	subscribeUserForPush(t, env, env.alex.ID, "https://push.example.com/alex")
	subscribeUserForPush(t, env, env.sam.ID, "https://push.example.com/sam")

	resp, body := env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", env.group.ID), map[string]any{
		"payee":           "Blue Bottle",
		"description":     "Coffee & Pastries",
		"expense_date":    "2026-12-20",
		"amount_minor":    2400,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{env.alex.ID, env.sam.ID},
	}, env.alex.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create expense failed (%d): %s", resp.StatusCode, string(body))
	}
	var exp api.ExpenseDetailDTO
	if err := json.Unmarshal(body, &exp); err != nil {
		t.Fatalf("decode expense: %v", err)
	}

	resp, body = env.do(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", env.group.ID, exp.ID), nil, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete expense failed (%d): %s", resp.StatusCode, string(body))
	}

	// Restoring deleted expense notifies Sam (not actor Alex).
	env.flushPush(t)
	env.sender.reset()
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/restore", env.group.ID, exp.ID), nil, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("restore expense failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	got := env.sender.events()
	if len(got) != 1 {
		t.Fatalf("expected 1 push on restore, got %d: %+v", len(got), got)
	}
	if got[0].sub.UserID != env.sam.ID {
		t.Fatalf("expected Sam to be notified, got %s", got[0].sub.UserID)
	}
	wantBody := "Alex restored Blue Bottle — Coffee & Pastries ($24.00)"
	if got[0].msg.Body != wantBody {
		t.Fatalf("got body %q, want %q", got[0].msg.Body, wantBody)
	}
	wantURL := "/groups/" + env.group.ID + "/expenses/" + exp.ID
	if got[0].msg.URL != wantURL {
		t.Fatalf("got url %q, want %q", got[0].msg.URL, wantURL)
	}
	if got[0].msg.Tag != "expense-"+exp.ID {
		t.Fatalf("got tag %q, want %q", got[0].msg.Tag, "expense-"+exp.ID)
	}

	// Restoring an already active expense fails with 409 and sends 0 pushes.
	env.sender.reset()
	resp, _ = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/restore", env.group.ID, exp.ID), nil, env.alex.ID)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on active expense restore, got %d", resp.StatusCode)
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 0 {
		t.Fatalf("expected 0 pushes on 409 restore, got %+v", got)
	}

	// Settle, delete, and restore -> clears reversal adjustment back to zero (no open adjustment suffix).
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", env.group.ID), map[string]any{
		"from_user_id": env.sam.ID,
		"to_user_id":   env.alex.ID,
		"amount_minor": 1200,
		"method":       "venmo",
		"settled_date": "2026-12-22",
	}, env.sam.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("settlement failed (%d): %s", resp.StatusCode, string(body))
	}
	resp, body = env.do(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", env.group.ID, exp.ID), nil, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete settled expense failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	env.sender.reset()
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/restore", env.group.ID, exp.ID), nil, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("restore settled expense failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 1 || got[0].msg.Body != wantBody {
		t.Fatalf("unexpected settled restore push events: %+v", got)
	}

	// Edit settled expense, delete it, and restore it -> still differs from checkpoint so push notes post-settlement adjustment.
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", env.group.ID, exp.ID), map[string]any{
		"amount_minor": 3000,
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit settled expense failed (%d): %s", resp.StatusCode, string(body))
	}
	resp, body = env.do(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", env.group.ID, exp.ID), nil, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete modified settled expense failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	env.sender.reset()
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/restore", env.group.ID, exp.ID), nil, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("restore modified settled expense failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 1 || !strings.Contains(strings.ToLower(got[0].msg.Body), "post-settlement adjustment") {
		t.Fatalf("expected post-settlement adjustment push on modified restore, got %+v", got)
	}
}

func TestDeleteRefundPushNotification(t *testing.T) {
	env := newPushInviteEnv(t, true)
	subscribeUserForPush(t, env, env.alex.ID, "https://push.example.com/alex")
	subscribeUserForPush(t, env, env.sam.ID, "https://push.example.com/sam")

	resp, body := env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", env.group.ID), map[string]any{
		"payee":           "Amazon",
		"description":     "Order",
		"expense_date":    "2026-12-20",
		"amount_minor":    6000,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{env.alex.ID, env.sam.ID},
	}, env.alex.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create expense failed (%d): %s", resp.StatusCode, string(body))
	}
	var exp api.ExpenseDetailDTO
	if err := json.Unmarshal(body, &exp); err != nil {
		t.Fatalf("decode expense: %v", err)
	}

	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", env.group.ID, exp.ID), map[string]any{
		"description":  "Returned cable",
		"refund_date":  "2026-12-21",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 1800,
	}, env.alex.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create refund failed (%d): %s", resp.StatusCode, string(body))
	}
	var ref api.RefundDTO
	if err := json.Unmarshal(body, &ref); err != nil {
		t.Fatalf("decode refund: %v", err)
	}

	// Deleting refund notifies Sam (not actor Alex) and deep-links to parent expense.
	env.flushPush(t)
	env.sender.reset()
	resp, body = env.do(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/refunds/%s", env.group.ID, ref.ID), nil, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete refund failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	got := env.sender.events()
	if len(got) != 1 {
		t.Fatalf("expected 1 push on refund delete, got %d: %+v", len(got), got)
	}
	if got[0].sub.UserID != env.sam.ID {
		t.Fatalf("expected Sam to be notified, got %s", got[0].sub.UserID)
	}
	wantBody := "Alex deleted a $18.00 refund on Amazon — Order"
	if got[0].msg.Body != wantBody {
		t.Fatalf("got body %q, want %q", got[0].msg.Body, wantBody)
	}
	wantURL := "/groups/" + env.group.ID + "/expenses/" + exp.ID
	if got[0].msg.URL != wantURL {
		t.Fatalf("got url %q, want %q", got[0].msg.URL, wantURL)
	}
	if got[0].msg.Tag != "refund-"+ref.ID {
		t.Fatalf("got tag %q, want %q", got[0].msg.Tag, "refund-"+ref.ID)
	}

	// Re-deleting sends 409 and 0 pushes.
	env.sender.reset()
	resp, _ = env.do(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/refunds/%s", env.group.ID, ref.ID), nil, env.alex.ID)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on double delete refund, got %d", resp.StatusCode)
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 0 {
		t.Fatalf("expected 0 pushes on 409 refund delete, got %+v", got)
	}

	// JPY group refund delete formatting assertion.
	resp, body = env.do(t, http.MethodPost, "/api/groups", map[string]any{
		"name":       "Tokyo Trip",
		"currency":   "JPY",
		"member_ids": []string{env.sam.ID},
	}, env.alex.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create JPY group failed (%d): %s", resp.StatusCode, string(body))
	}
	var jpyGrp api.GroupDetailDTO
	if err := json.Unmarshal(body, &jpyGrp); err != nil {
		t.Fatalf("decode JPY group: %v", err)
	}
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", jpyGrp.ID), map[string]any{
		"payee":           "Shinjuku",
		"description":     "Ramen",
		"expense_date":    "2026-12-20",
		"amount_minor":    4000,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{env.alex.ID, env.sam.ID},
	}, env.alex.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create JPY expense failed (%d): %s", resp.StatusCode, string(body))
	}
	var jpyExp api.ExpenseDetailDTO
	if err := json.Unmarshal(body, &jpyExp); err != nil {
		t.Fatalf("decode JPY expense: %v", err)
	}
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", jpyGrp.ID, jpyExp.ID), map[string]any{
		"description":  "Overcharge",
		"refund_date":  "2026-12-21",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 1500,
	}, env.alex.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create JPY refund failed (%d): %s", resp.StatusCode, string(body))
	}
	var jpyRef api.RefundDTO
	if err := json.Unmarshal(body, &jpyRef); err != nil {
		t.Fatalf("decode JPY refund: %v", err)
	}
	env.flushPush(t)
	env.sender.reset()
	resp, body = env.do(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/refunds/%s", jpyGrp.ID, jpyRef.ID), nil, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete JPY refund failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	got = env.sender.events()
	if len(got) != 1 || got[0].msg.Body != "Alex deleted a ¥1,500 refund on Shinjuku — Ramen" {
		t.Fatalf("unexpected JPY refund delete push: %+v", got)
	}
}

func TestGroupSettingsAndDefaultSplitPushNotifications(t *testing.T) {
	env := newPushInviteEnv(t, true)
	subscribeUserForPush(t, env, env.alex.ID, "https://push.example.com/alex")
	subscribeUserForPush(t, env, env.sam.ID, "https://push.example.com/sam")

	// 1. Default split change notifies Sam with clear percent breakdown.
	env.sender.reset()
	splitPayload := map[string]any{
		"default_split_mode": "percent",
		"default_split_config": map[string]any{
			"percents": map[string]float64{
				env.alex.ID: 60,
				env.sam.ID:  40,
			},
		},
	}
	resp, body := env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/default-split", env.group.ID), splitPayload, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update default split failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	got := env.sender.events()
	if len(got) != 1 {
		t.Fatalf("expected 1 push on default split update, got %d: %+v", len(got), got)
	}
	if got[0].sub.UserID != env.sam.ID {
		t.Fatalf("expected Sam to be notified, got %s", got[0].sub.UserID)
	}
	wantBody := "Alex changed Household default split to percent (Alex 60%, Sam 40%)"
	if got[0].msg.Body != wantBody {
		t.Fatalf("got body %q, want %q", got[0].msg.Body, wantBody)
	}
	if got[0].msg.URL != "/groups/"+env.group.ID+"/settings" {
		t.Fatalf("got url %q, want %q", got[0].msg.URL, "/groups/"+env.group.ID+"/settings")
	}
	if got[0].msg.Tag != "group-"+env.group.ID {
		t.Fatalf("got tag %q, want %q", got[0].msg.Tag, "group-"+env.group.ID)
	}

	// 2. No-op default split update sends 0 pushes.
	env.sender.reset()
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/default-split", env.group.ID), splitPayload, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("no-op default split failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 0 {
		t.Fatalf("expected 0 pushes on no-op default split, got %+v", got)
	}

	// 3. Rename only.
	env.sender.reset()
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s", env.group.ID), map[string]any{
		"name": "Little Family",
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename group failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	got = env.sender.events()
	if len(got) != 1 || got[0].msg.Title != "Little Family" || got[0].msg.Body != "Alex renamed group to Little Family" {
		t.Fatalf("unexpected rename push: %+v", got)
	}

	// 4. Icon set and clear.
	env.sender.reset()
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s", env.group.ID), map[string]any{
		"icon": "🏡",
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set icon failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 1 || got[0].msg.Body != "Alex changed Little Family icon to 🏡" {
		t.Fatalf("unexpected set icon push: %+v", got)
	}
	env.sender.reset()
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s", env.group.ID), map[string]any{
		"icon": "",
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear icon failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 1 || got[0].msg.Body != "Alex cleared Little Family icon" {
		t.Fatalf("unexpected clear icon push: %+v", got)
	}

	// 5. No-op group update sends 0 pushes.
	env.sender.reset()
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s", env.group.ID), map[string]any{
		"name": "Little Family",
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("no-op group update failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 0 {
		t.Fatalf("expected 0 pushes on no-op group update, got %+v", got)
	}

	// 6. Categories add, reorder, and removal.
	var grpDetail api.GroupDetailDTO
	if err := json.Unmarshal(body, &grpDetail); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	withPets := append(slices.Clone(grpDetail.Categories), "Pets")
	withPetsIcons := maps.Clone(grpDetail.CategoryIcons)
	withPetsIcons["Pets"] = "🐾"
	env.sender.reset()
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s", env.group.ID), map[string]any{
		"categories":     withPets,
		"category_icons": withPetsIcons,
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add category failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 1 || got[0].msg.Body != "Alex updated Little Family categories (+Pets)" {
		t.Fatalf("unexpected categories add push: %+v", got)
	}

	reordered := slices.Clone(withPets)
	reordered[0], reordered[1] = reordered[1], reordered[0]
	env.sender.reset()
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s", env.group.ID), map[string]any{
		"categories": reordered,
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reorder categories failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 1 || got[0].msg.Body != "Alex updated Little Family categories (reordered)" {
		t.Fatalf("unexpected categories reorder push: %+v", got)
	}

	env.sender.reset()
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s", env.group.ID), map[string]any{
		"categories": grpDetail.Categories,
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remove category failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 1 || got[0].msg.Body != "Alex updated Little Family categories (-Pets)" {
		t.Fatalf("unexpected categories remove push: %+v", got)
	}

	// 7. Large category list triggers push body truncation (<= 240 runes).
	manyCats := slices.Clone(grpDetail.Categories)
	manyIcons := maps.Clone(grpDetail.CategoryIcons)
	for i := 0; i < 10; i++ {
		cat := fmt.Sprintf("Cat%02d%s", i, strings.Repeat("z", 28))
		manyCats = append(manyCats, cat)
		manyIcons[cat] = "🏷️"
	}
	env.sender.reset()
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s", env.group.ID), map[string]any{
		"categories":     manyCats,
		"category_icons": manyIcons,
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("large categories update failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	got = env.sender.events()
	if len(got) != 1 {
		t.Fatalf("expected 1 push for large categories update, got %d", len(got))
	}
	if runeLen := utf8.RuneCountInString(got[0].msg.Body); runeLen != 240 {
		t.Fatalf("expected truncated group push body of 240 runes, got %d: %q", runeLen, got[0].msg.Body)
	}

	// 8. Simplify debts toggle off.
	env.sender.reset()
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s", env.group.ID), map[string]any{
		"simplify_debts": false,
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update simplify debts failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 1 || got[0].msg.Body != "Alex turned off Simplify Debts for Little Family" {
		t.Fatalf("unexpected simplify debts push: %+v", got)
	}

	// 9. Multiple changes combined in one push.
	env.sender.reset()
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s", env.group.ID), map[string]any{
		"name":           "Household",
		"simplify_debts": true,
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("multi update group failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 1 || got[0].msg.Body != "Alex updated Household: renamed, simplify debts on" {
		t.Fatalf("unexpected multi group update push: %+v", got)
	}

	// 10. 409 currency rejection after financial history exists sends 0 pushes.
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", env.group.ID), map[string]any{
		"description":     "Seed",
		"expense_date":    "2026-12-20",
		"amount_minor":    1000,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{env.alex.ID, env.sam.ID},
	}, env.alex.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("seed expense failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	env.sender.reset()
	resp, _ = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s", env.group.ID), map[string]any{
		"currency": "JPY",
	}, env.alex.ID)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on currency change with history, got %d", resp.StatusCode)
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 0 {
		t.Fatalf("expected 0 pushes on 409 currency update, got %+v", got)
	}
}

func TestInviteAcceptAndMergeStubPushNotifications(t *testing.T) {
	env := newPushInviteEnv(t, true)
	subscribeUserForPush(t, env, env.alex.ID, "https://push.example.com/alex")
	subscribeUserForPush(t, env, env.sam.ID, "https://push.example.com/sam")
	subscribeUserForPush(t, env, env.jordan.ID, "https://push.example.com/jordan")

	wantURL := "/groups/" + env.group.ID + "/settings"

	// 1. Invite accept notifies existing members (Alex and Sam), not Jordan.
	resp, body := env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/invites", env.group.ID), nil, env.alex.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite failed (%d): %s", resp.StatusCode, string(body))
	}
	var inv api.GroupInviteCreatedDTO
	if err := json.Unmarshal(body, &inv); err != nil {
		t.Fatalf("decode invite: %v", err)
	}
	env.sender.reset()
	resp, body = env.do(t, http.MethodPost, "/api/invites/"+inv.Token+"/accept", nil, env.jordan.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("accept invite failed (%d): %s", resp.StatusCode, string(body))
	}
	got := env.sender.events()
	if len(got) != 2 {
		t.Fatalf("expected 2 pushes (Alex + Sam) on invite accept, got %d: %+v", len(got), got)
	}
	for _, ev := range got {
		if ev.sub.UserID == env.jordan.ID {
			t.Fatal("joining user Jordan must not be notified")
		}
		if ev.msg.Body != "Jordan joined Household via invite link" {
			t.Fatalf("unexpected invite accept body: %q", ev.msg.Body)
		}
		if ev.msg.URL != wantURL {
			t.Fatalf("unexpected invite accept url: got %q, want %q", ev.msg.URL, wantURL)
		}
		if ev.msg.Tag != "group-"+env.group.ID {
			t.Fatalf("unexpected invite accept tag: %q", ev.msg.Tag)
		}
	}

	// Failed invite replay returns 409 and sends 0 pushes.
	env.sender.reset()
	resp, _ = env.do(t, http.MethodPost, "/api/invites/"+inv.Token+"/accept", nil, env.jordan.ID)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on invite replay, got %d", resp.StatusCode)
	}
	if got := env.sender.events(); len(got) != 0 {
		t.Fatalf("expected 0 pushes on failed invite accept, got %+v", got)
	}

	// 2. Failed merge (non-stub user) returns 422 and sends 0 pushes.
	env.sender.reset()
	resp, _ = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/members/merge", env.group.ID), map[string]any{
		"stub_user_id":   env.jordan.ID,
		"target_user_id": env.sam.ID,
	}, env.alex.ID)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 merging non-stub user, got %d", resp.StatusCode)
	}
	if got := env.sender.events(); len(got) != 0 {
		t.Fatalf("expected 0 pushes on failed merge, got %+v", got)
	}

	// 3. Merging a placeholder member notifies other group members (Sam + Jordan), not actor Alex.
	ctx := context.Background()
	now := db.NowRFC3339()
	stub, err := env.q.CreateStubUser(ctx, sqlc.CreateStubUserParams{
		ID: "u_stub_ghost", Email: "stub+ghost@stub.splitledger.local", Name: "Ghost", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("create stub user: %v", err)
	}
	if err := env.q.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
		GroupID: env.group.ID, UserID: stub.ID, Role: "member", JoinedAt: now,
	}); err != nil {
		t.Fatalf("add stub to group: %v", err)
	}
	env.sender.reset()
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/members/merge", env.group.ID), map[string]any{
		"stub_user_id":   stub.ID,
		"target_user_id": env.sam.ID,
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("merge stub failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	got = env.sender.events()
	if len(got) != 2 {
		t.Fatalf("expected 2 pushes (Sam + Jordan) on merge stub, got %d: %+v", len(got), got)
	}
	for _, ev := range got {
		if ev.sub.UserID == env.alex.ID {
			t.Fatal("actor Alex must not be notified")
		}
		if ev.msg.Body != "Alex merged placeholder Ghost into Sam" {
			t.Fatalf("unexpected merge stub body: %q", ev.msg.Body)
		}
		if ev.msg.URL != wantURL {
			t.Fatalf("unexpected merge stub url: got %q, want %q", ev.msg.URL, wantURL)
		}
		if ev.msg.Tag != "group-"+env.group.ID {
			t.Fatalf("unexpected merge stub tag: %q", ev.msg.Tag)
		}
	}
}

func TestPushTestEndpoint(t *testing.T) {
	// 1. Disabled push returns 503 with clear message.
	disabledEnv := newPushInviteEnv(t, false)
	resp, body := disabledEnv.do(t, http.MethodPost, "/api/push/test", nil, disabledEnv.alex.ID)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when push disabled, got %d: %s", resp.StatusCode, string(body))
	}
	if !strings.Contains(string(body), "Web Push is not configured on this server.") {
		t.Fatalf("unexpected disabled message: %s", string(body))
	}

	// 2. Unauthenticated returns 401.
	env := newPushInviteEnv(t, true)
	resp, body = env.do(t, http.MethodPost, "/api/push/test", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 when unauthenticated, got %d: %s", resp.StatusCode, string(body))
	}

	// 3. No subscriptions returns zero counts.
	resp, body = env.do(t, http.MethodPost, "/api/push/test", nil, env.jordan.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with zero targets, got %d: %s", resp.StatusCode, string(body))
	}
	var res api.PushTestResultDTO
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if res.Targets != 0 || res.Sent != 0 || res.Gone != 0 || res.Failed != 0 || res.LastError != "" {
		t.Fatalf("expected zero PushTestResultDTO, got %+v", res)
	}

	// 4. Sends ONLY to caller's own subscriptions, prunes gone, and reports exact counts + last_error.
	subscribeUserForPush(t, env, env.alex.ID, "https://push.example.com/alex-ok")
	subscribeUserForPush(t, env, env.alex.ID, "https://push.example.com/alex-gone")
	subscribeUserForPush(t, env, env.alex.ID, "https://push.example.com/alex-fail")
	subscribeUserForPush(t, env, env.sam.ID, "https://push.example.com/sam-other")

	env.sender.mu.Lock()
	env.sender.errFor["https://push.example.com/alex-gone"] = push.ErrSubscriptionGone
	env.sender.errFor["https://push.example.com/alex-fail"] = errors.New("push service returned HTTP 502")
	env.sender.mu.Unlock()
	env.sender.reset()

	resp, body = env.do(t, http.MethodPost, "/api/push/test", nil, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on test push, got %d: %s", resp.StatusCode, string(body))
	}
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if res.Targets != 3 || res.Sent != 1 || res.Gone != 1 || res.Failed != 1 {
		t.Fatalf("unexpected test push result: %+v", res)
	}
	if res.LastError != "push service returned HTTP 502" {
		t.Fatalf("unexpected last_error: %q", res.LastError)
	}
	for _, ev := range env.sender.events() {
		if ev.sub.UserID != env.alex.ID {
			t.Fatalf("test push leaked to other user %s", ev.sub.UserID)
		}
		if ev.msg.Title != "SplitLedger" || ev.msg.URL != "/" || ev.msg.Tag != "push-test" {
			t.Fatalf("unexpected test push message: %+v", ev.msg)
		}
	}
	count, err := env.q.CountPushSubscriptionsForUser(context.Background(), env.alex.ID)
	if err != nil {
		t.Fatalf("count alex subs: %v", err)
	}
	if count != 2 {
		t.Fatalf("expected gone subscription pruned leaving 2 subs, got %d", count)
	}

	// 5. Rate-limits per user after 5 requests per minute (alex already sent 1 above).
	for i := 2; i <= 5; i++ {
		resp, body = env.do(t, http.MethodPost, "/api/push/test", nil, env.alex.ID)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 on attempt %d, got %d: %s", i, resp.StatusCode, string(body))
		}
	}
	resp, body = env.do(t, http.MethodPost, "/api/push/test", nil, env.alex.ID)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 6th test push in 1m, got %d: %s", resp.StatusCode, string(body))
	}

	// Another user (sam) is not blocked by alex's rate limit.
	resp, body = env.do(t, http.MethodPost, "/api/push/test", nil, env.sam.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected sam to succeed despite alex rate limit, got %d: %s", resp.StatusCode, string(body))
	}
}

func TestSettlementPushDeepLinks(t *testing.T) {
	env := newPushInviteEnv(t, true)
	ctx := context.Background()
	if err := env.q.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
		GroupID: env.group.ID, UserID: env.jordan.ID, Role: "member", JoinedAt: db.NowRFC3339(),
	}); err != nil {
		t.Fatalf("add jordan: %v", err)
	}
	subscribeUserForPush(t, env, env.alex.ID, "https://push.example.com/alex")
	subscribeUserForPush(t, env, env.sam.ID, "https://push.example.com/sam")
	subscribeUserForPush(t, env, env.jordan.ID, "https://push.example.com/jordan")

	// Sam pays $100 split equally between Alex and Sam (Alex owes Sam $50; Jordan unaffected at $0).
	resp, body := env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", env.group.ID), map[string]any{
		"description":     "Groceries",
		"expense_date":    "2026-12-20",
		"amount_minor":    10000,
		"paid_by_user_id": env.sam.ID,
		"split_mode":      "equal",
		"participants":    []string{env.alex.ID, env.sam.ID},
	}, env.sam.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create expense failed (%d): %s", resp.StatusCode, string(body))
	}

	wantLedgerURL := "/groups/" + env.group.ID + "/ledger"

	// 1. Partial payment ($20 of $50) closes no checkpoints -> both Sam and Jordan get /ledger.
	env.sender.reset()
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", env.group.ID), map[string]any{
		"from_user_id": env.alex.ID,
		"to_user_id":   env.sam.ID,
		"amount_minor": 2000,
		"method":       "venmo",
		"settled_date": "2026-12-21",
	}, env.alex.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("partial settlement failed (%d): %s", resp.StatusCode, string(body))
	}
	gotByUser := make(map[string]string)
	for _, ev := range env.sender.events() {
		gotByUser[ev.sub.UserID] = ev.msg.URL
	}
	if len(gotByUser) != 2 || gotByUser[env.sam.ID] != wantLedgerURL || gotByUser[env.jordan.ID] != wantLedgerURL {
		t.Fatalf("partial settlement push urls = %+v, want sam & jordan -> %q", gotByUser, wantLedgerURL)
	}

	// 2. Final payment ($30 of $50) closes checkpoints for both Alex and Sam ->
	//    Sam receives Sam's OWN checkpoint URL (200 OK), Jordan receives /ledger (no 403), Alex is excluded.
	env.sender.reset()
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", env.group.ID), map[string]any{
		"from_user_id": env.alex.ID,
		"to_user_id":   env.sam.ID,
		"amount_minor": 3000,
		"method":       "venmo",
		"settled_date": "2026-12-22",
	}, env.alex.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("final settlement failed (%d): %s", resp.StatusCode, string(body))
	}
	var stOut struct {
		NewCheckpoints []api.UserCheckpointDTO `json:"new_checkpoints"`
	}
	if err := json.Unmarshal(body, &stOut); err != nil {
		t.Fatalf("decode final settlement: %v", err)
	}
	var samCPID string
	for _, cp := range stOut.NewCheckpoints {
		if cp.UserID == env.sam.ID {
			samCPID = cp.ID
		}
	}
	if samCPID == "" {
		t.Fatalf("expected checkpoint for Sam in %+v", stOut.NewCheckpoints)
	}
	wantSamURL := "/groups/" + env.group.ID + "/settlements/" + samCPID

	gotByUser = make(map[string]string)
	for _, ev := range env.sender.events() {
		if ev.sub.UserID == env.alex.ID {
			t.Fatal("actor Alex must not be notified")
		}
		gotByUser[ev.sub.UserID] = ev.msg.URL
	}
	if len(gotByUser) != 2 || gotByUser[env.sam.ID] != wantSamURL || gotByUser[env.jordan.ID] != wantLedgerURL {
		t.Fatalf("final settlement push urls = %+v, want sam=%q jordan=%q", gotByUser, wantSamURL, wantLedgerURL)
	}

	// Verify Sam's deep-linked checkpoint API actually succeeds (200 OK).
	resp, body = env.do(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", env.group.ID, samCPID), nil, env.sam.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET sam checkpoint detail failed (%d): %s", resp.StatusCode, string(body))
	}
}
