package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestMCPAddRefundModes(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	today := time.Now().UTC().Format("2006-01-02")

	// Expense A: full refund.
	expA := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "REI",
		"expense_date":    today,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	fullRes, fullResp := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{{
			"expense_id": expA,
			"mode":       "full",
			"date":       today,
		}},
	})
	fullBody := fullResp["results"].([]any)[0].(map[string]any)["refund"].(map[string]any)
	if fullRes.IsError || int64(fullBody["amount_minor"].(float64)) != 10000 || fullBody["mode"] != "full" || fullBody["refund_status"] != "confirmed" {
		t.Fatalf("full refund failed: isError=%v body=%+v", fullRes.IsError, fullResp)
	}

	// Expense B: proportional + custom/non-payer/pending refunds in a single batch call.
	expB := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Amazon",
		"expense_date":    today,
		"amount_minor":    8000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	batchRes, batchResp := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{
			{
				"expense_id": expB,
				"mode":       "proportional",
				"amount":     "20.00",
				"date":       today,
			},
			{
				"expense_id":  expB,
				"mode":        "custom",
				"amount":      "15.00",
				"received_by": "Sam",
				"status":      "pending",
				"date":        today,
				"custom_credits": []map[string]any{
					{"member": "Alex", "amount": "5.00"},
					{"member": "Sam", "amount": "10.00"},
				},
			},
		},
	})
	if batchRes.IsError {
		t.Fatalf("proportional + custom refunds failed: %+v", batchResp)
	}
	resList := batchResp["results"].([]any)
	propBody := resList[0].(map[string]any)["refund"].(map[string]any)
	if int64(propBody["amount_minor"].(float64)) != 2000 || propBody["mode"] != "proportional" {
		t.Fatalf("proportional refund unexpected: %+v", propBody)
	}
	customBody := resList[1].(map[string]any)["refund"].(map[string]any)
	if customBody["received_by_user_id"] != h.sam.ID || customBody["refund_status"] != "pending" || int64(customBody["amount_minor"].(float64)) != 1500 {
		t.Fatalf("unexpected custom refund body: %+v", customBody)
	}
}

func TestMCPRecordSettlementAndCheckpoints(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	today := time.Now().UTC().Format("2006-01-02")

	// Alex paid $100 equal -> Sam owes Alex $50.
	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Dinner",
		"expense_date":    today,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})

	// 1. Partial settlement of $20.00.
	pRes, pBody := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
		"group_id":    groupID,
		"from_member": "Sam",
		"to_member":   "Alex",
		"amount":      "20.00",
		"method":      "venmo",
		"date":        today,
		"note":        "partial payment",
	})
	if pRes.IsError || pBody["status"] != "recorded" || int64(pBody["amount_minor"].(float64)) != 2000 {
		t.Fatalf("partial settlement failed: isError=%v body=%+v", pRes.IsError, pBody)
	}
	var sum int64
	balByName := make(map[string]int64)
	for _, raw := range pBody["balances"].([]any) {
		b := raw.(map[string]any)
		v := int64(b["balance_minor"].(float64))
		sum += v
		balByName[b["name"].(string)] = v
	}
	if sum != 0 || balByName["Alex"] != 3000 || balByName["Sam"] != -3000 {
		t.Fatalf("after partial settlement: sum=%d balances=%+v, want Alex=3000 Sam=-3000", sum, balByName)
	}
	if cps := pBody["new_checkpoints"].([]any); len(cps) != 0 {
		t.Fatalf("expected 0 checkpoints after partial settlement, got %+v", cps)
	}

	// 2. Full remaining settlement of $30.00 advances checkpoints and zeros balances.
	fRes, fBody := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
		"group_id":    groupID,
		"from_member": "Sam",
		"to_member":   "Alex",
		"amount":      "30.00",
		"date":        today,
	})
	if fRes.IsError || fBody["status"] != "recorded" {
		t.Fatalf("full settlement failed: isError=%v body=%+v", fRes.IsError, fBody)
	}
	sum = 0
	for _, raw := range fBody["balances"].([]any) {
		b := raw.(map[string]any)
		v := int64(b["balance_minor"].(float64))
		sum += v
		if v != 0 {
			t.Fatalf("expected zero balance for %s after full settlement, got %d", b["name"], v)
		}
	}
	if sum != 0 {
		t.Fatalf("expected zero-sum balances, got %d", sum)
	}
	if cps := fBody["new_checkpoints"].([]any); len(cps) == 0 {
		t.Fatalf("expected new_checkpoints after full settlement")
	}
}

func TestMCPConfirmRecurringBill(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	now := db.NowRFC3339()

	rule, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rec_internet",
		GroupID:         groupID,
		Payee:           "Comcast",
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
		IntervalCount:   1,
		IntervalUnit:    "months",
		DayOfMonth:      15,
		NextRunDate:     "2026-12-15",
		Active:          1,
		CreatedBy:       h.alex.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	})
	if err != nil {
		t.Fatalf("create recurring rule: %v", err)
	}

	// 1a. Missing expected_run_date rejected by MCP schema validator.
	missRec := h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "confirm_recurring_bill",
			"arguments": map[string]any{
				"group_id": groupID,
				"rule_id":  rule.ID,
			},
		},
	}, nil)
	if missRec.Code != http.StatusOK {
		t.Fatalf("missing expected_run_date HTTP %d body=%s", missRec.Code, missRec.Body.String())
	}
	var missRPC jsonRPCResp
	if err := json.Unmarshal(missRec.Body.Bytes(), &missRPC); err != nil {
		t.Fatalf("decode miss rpc: %v", err)
	}
	var missCall mcpToolCallResp
	if err := json.Unmarshal(missRPC.Result, &missCall); err != nil {
		t.Fatalf("decode miss call: %v", err)
	}
	if !missCall.IsError || len(missCall.Content) == 0 || !strings.Contains(missCall.Content[0].Text, "expected_run_date") {
		t.Fatalf("expected schema error mentioning expected_run_date, got %+v", missCall)
	}

	// 1b. Empty expected_run_date rejected by handler with validation_error.
	emptyRes, emptyBody := h.callTool(t, h.alexToken, "confirm_recurring_bill", map[string]any{
		"group_id":          groupID,
		"rule_id":           rule.ID,
		"expected_run_date": "",
	})
	if !emptyRes.IsError || emptyBody["error"] != "validation_error" {
		t.Fatalf("expected validation_error for empty expected_run_date, got isError=%v body=%+v", emptyRes.IsError, emptyBody)
	}

	// 2. Valid confirmation with overrides creates linked expense and advances next_run_date.
	okRes, okBody := h.callTool(t, h.alexToken, "confirm_recurring_bill", map[string]any{
		"group_id":          groupID,
		"rule_id":           rule.ID,
		"expected_run_date": "2026-12-15",
		"amount":            "85.00",
		"date":              "2026-12-16",
		"paid_by":           "Sam",
		"note":              "price increase",
	})
	if okRes.IsError || okBody["status"] != "confirmed" {
		t.Fatalf("confirm_recurring_bill failed: isError=%v body=%+v", okRes.IsError, okBody)
	}
	exp := okBody["expense"].(map[string]any)
	if int64(exp["amount_minor"].(float64)) != 8500 || exp["paid_by_user_id"] != h.sam.ID || exp["expense_date"] != "2026-12-16" || exp["recurring_rule_id"] != rule.ID {
		t.Fatalf("unexpected confirmed expense: %+v", exp)
	}
	updatedRule := okBody["rule"].(map[string]any)
	if updatedRule["next_run_date"] != "2027-01-15" {
		t.Fatalf("expected next_run_date=2027-01-15, got %v", updatedRule["next_run_date"])
	}

	// 3. Re-confirming stale expected_run_date returns conflict.
	staleRes, staleBody := h.callTool(t, h.alexToken, "confirm_recurring_bill", map[string]any{
		"group_id":          groupID,
		"rule_id":           rule.ID,
		"expected_run_date": "2026-12-15",
	})
	if !staleRes.IsError || staleBody["error"] != "conflict" {
		t.Fatalf("expected conflict on double confirm, got isError=%v body=%+v", staleRes.IsError, staleBody)
	}
}
