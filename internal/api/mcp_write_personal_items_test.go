package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/auth"
)

func TestMCPPersonalExpenseItemsTaxTip(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	rwTok := h.alexToken
	groupID := mustCreateGroup(t, h, h.alex.ID, "Little Family", "USD", []string{h.sam.ID})
	today := time.Now().UTC().Format("2006-01-02")

	// 1. Create all 3 repro cases from #304, an expense with tax + tip, and a qty>1 line-total case.
	addRes, addBody := h.callTool(t, rwTok, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{
			{
				"payee":      "iRacing.com",
				"amount":     "40.00",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Account Recharge Gift", "amount": "10.00", "quantity": 1},
					{"name": "Account Recharge Gift", "amount": "10.00", "quantity": 1},
					{"name": "Account Recharge Gift", "amount": "10.00", "quantity": 1},
					{"name": "Account Recharge Gift", "amount": "10.00", "quantity": 1},
				},
			},
			{
				"payee":      "24 Hours of Lemons",
				"amount":     "43.05",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Spectator Ticket", "amount": "40.00", "quantity": 1},
					{"name": "Fees", "amount": "3.05", "quantity": 1},
				},
			},
			{
				"payee":      "True Performance Motorsport",
				"amount":     "2575.00",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "24H Lemons Race Seat", "amount": "2500.00", "quantity": 1},
					{"name": "Processing fee (3%)", "amount": "75.00", "quantity": 1},
				},
			},
			{
				"payee":      "Track Cafe",
				"amount":     "25.00",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Sandwich", "amount": "20.00", "quantity": 1},
				},
				"tax": "2.00",
				"tip": "3.00",
			},
			{
				"payee":      "Multi-Qty Shop",
				"amount":     "20.00",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Spark Plugs", "amount": "20.00", "quantity": 2},
				},
			},
			{
				"payee":      "Should Fail Assigned",
				"amount":     "10.00",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Item", "amount": "10.00", "assigned_to": []string{"Alex"}},
				},
			},
			{
				"payee":      "Should Fail Blank Assigned",
				"amount":     "10.00",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Item", "amount": "10.00", "assigned_to": []string{""}},
				},
			},
			{
				"payee":      "Should Fail Mismatch",
				"amount":     "15.00",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Item", "amount": "10.00"},
				},
				"tax": "1.00",
			},
			{
				"payee":      "Should Fail Foreign",
				"currency":   "JPY",
				"amount":     "1000",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Item", "amount": "1000"},
				},
			},
		},
	})
	if addRes.IsError {
		t.Fatalf("add_expenses failed: %+v", addBody)
	}
	summary := addBody["summary"].(map[string]any)
	if int(summary["created"].(float64)) != 5 || int(summary["failed"].(float64)) != 4 {
		t.Fatalf("unexpected summary: %+v results=%+v", summary, addBody["results"])
	}
	results := addBody["results"].([]any)
	type wantItem struct {
		name  string
		minor int64
		qty   int
	}
	wantCreated := []struct {
		amountMinor int64
		taxMinor    int64
		tipMinor    int64
		items       []wantItem
	}{
		{4000, 0, 0, []wantItem{
			{"Account Recharge Gift", 1000, 1},
			{"Account Recharge Gift", 1000, 1},
			{"Account Recharge Gift", 1000, 1},
			{"Account Recharge Gift", 1000, 1},
		}},
		{4305, 0, 0, []wantItem{
			{"Spectator Ticket", 4000, 1},
			{"Fees", 305, 1},
		}},
		{257500, 0, 0, []wantItem{
			{"24H Lemons Race Seat", 250000, 1},
			{"Processing fee (3%)", 7500, 1},
		}},
		{2500, 200, 300, []wantItem{
			{"Sandwich", 2000, 1},
		}},
		{2000, 0, 0, []wantItem{
			{"Spark Plugs", 2000, 2},
		}},
	}
	for i, want := range wantCreated {
		r := results[i].(map[string]any)
		exp := r["expense"].(map[string]any)
		if exp["split_mode"] != "personal" {
			t.Fatalf("result[%d] split_mode = %v, want personal", i, exp["split_mode"])
		}
		if int64(exp["user_net_minor"].(float64)) != 0 {
			t.Fatalf("result[%d] user_net_minor = %v, want 0", i, exp["user_net_minor"])
		}
		if int64(exp["tax_minor"].(float64)) != want.taxMinor || int64(exp["tip_minor"].(float64)) != want.tipMinor {
			t.Fatalf("result[%d] tax/tip = %v/%v, want %d/%d", i, exp["tax_minor"], exp["tip_minor"], want.taxMinor, want.tipMinor)
		}
		splits := exp["splits"].([]any)
		if len(splits) != 1 {
			t.Fatalf("result[%d] splits len = %d, want 1 (%+v)", i, len(splits), splits)
		}
		sp := splits[0].(map[string]any)
		if sp["user_id"] != h.alex.ID || int64(sp["owed_minor"].(float64)) != want.amountMinor {
			t.Fatalf("result[%d] split = %+v, want user=%s owed=%d", i, sp, h.alex.ID, want.amountMinor)
		}
		gotItems := exp["items"].([]any)
		if len(gotItems) != len(want.items) {
			t.Fatalf("result[%d] items len = %d, want %d", i, len(gotItems), len(want.items))
		}
		for j, wi := range want.items {
			gi := gotItems[j].(map[string]any)
			if gi["name"] != wi.name || int64(gi["amount_minor"].(float64)) != wi.minor || int(gi["quantity"].(float64)) != wi.qty {
				t.Fatalf("result[%d].items[%d] = %+v, want %+v", i, j, gi, wi)
			}
			if assigned, ok := gi["assigned_to"].([]any); ok && len(assigned) != 0 {
				t.Fatalf("result[%d].items[%d].assigned_to = %+v, want empty", i, j, assigned)
			}
		}
	}
	if msg := results[5].(map[string]any)["message"].(string); !strings.Contains(msg, "assigned_to is not allowed for personal expenses") {
		t.Fatalf("expected assigned_to rejection message, got %q", msg)
	}
	if msg := results[6].(map[string]any)["message"].(string); !strings.Contains(msg, "assigned_to is not allowed for personal expenses") {
		t.Fatalf("expected blank assigned_to rejection message, got %q", msg)
	}
	if msg := results[7].(map[string]any)["message"].(string); !strings.Contains(msg, "must match") {
		t.Fatalf("expected total mismatch message, got %q", msg)
	}
	if msg := results[8].(map[string]any)["message"].(string); !strings.Contains(msg, "foreign-currency") {
		t.Fatalf("expected foreign-currency rejection message, got %q", msg)
	}

	// 2. Create an itemless personal expense, then attach items/tax/tip via update_expenses.
	plainExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Solo Hardware",
		"expense_date":    today,
		"amount_minor":    4305,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "personal",
	})
	updRes, updBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id": plainExpID,
				"items": []map[string]any{
					{"name": "Wrench", "amount": "40.00", "quantity": 1},
				},
				"tax": "3.05",
			},
		},
	})
	if updRes.IsError {
		t.Fatalf("update_expenses attach items failed: %+v", updBody)
	}
	updItem := updBody["results"].([]any)[0].(map[string]any)
	if updItem["status"] != "updated" {
		t.Fatalf("expected updated status, got %+v", updItem)
	}
	updExp := updItem["expense"].(map[string]any)
	if len(updExp["items"].([]any)) != 1 || int64(updExp["tax_minor"].(float64)) != 305 || int64(updExp["user_net_minor"].(float64)) != 0 {
		t.Fatalf("unexpected updated personal expense: %+v", updExp)
	}

	// Reject assigned_to on update_expenses when split_mode is omitted or assigned_to is blank.
	for _, tc := range []struct {
		name     string
		assigned []string
	}{
		{"omitted split_mode", []string{"Sam"}},
		{"blank assigned_to", []string{""}},
	} {
		t.Run("update reject "+tc.name, func(t *testing.T) {
			res, body := h.callTool(t, rwTok, "update_expenses", map[string]any{
				"group_id": groupID,
				"updates": []map[string]any{{
					"expense_id": plainExpID,
					"items": []map[string]any{
						{"name": "Wrench", "amount": "40.00", "assigned_to": tc.assigned},
					},
				}},
			})
			if !res.IsError || body["status"] != "failed" {
				t.Fatalf("update_expenses expected isError=true status=failed, got isError=%v body=%+v", res.IsError, body)
			}
			item := body["results"].([]any)[0].(map[string]any)
			msg, _ := item["message"].(string)
			if item["status"] != "failed" || !strings.Contains(msg, "assigned_to is not allowed for personal expenses") {
				t.Fatalf("expected assigned_to failure for %s, got %+v", tc.name, item)
			}
		})
	}

	// Verify MCP schema rejects empty/whitespace split_mode, AND Go-level guard still rejects assigned_to if schema is bypassed.
	directSrv := &server{deps: Deps{DB: h.srvDB, Queries: h.queries}}
	directCtx := auth.WithUser(context.Background(), &h.alex)
	for _, tc := range []struct {
		name      string
		splitMode string
	}{
		{"empty split_mode", ""},
		{"whitespace split_mode", "   "},
	} {
		t.Run("update reject "+tc.name, func(t *testing.T) {
			schemaRec := h.postMCP(t, rwTok, "2025-11-25", map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"method":  "tools/call",
				"params": map[string]any{
					"name": "update_expenses",
					"arguments": map[string]any{
						"group_id": groupID,
						"updates": []map[string]any{{
							"expense_id": plainExpID,
							"split_mode": tc.splitMode,
							"items": []map[string]any{
								{"name": "Wrench", "amount": "40.00", "assigned_to": []string{"Sam"}},
							},
						}},
					},
				},
			}, nil)
			if !strings.Contains(schemaRec.Body.String(), "enum:") {
				t.Fatalf("expected MCP schema enum rejection for %s, got: %s", tc.name, schemaRec.Body.String())
			}
			sm := tc.splitMode
			out := directSrv.updateMCPExpenseItem(directCtx, groupID, mcpUpdateExpenseItemInput{
				ExpenseID: plainExpID,
				SplitMode: &sm,
				Items: []mcpExpenseItemEntry{
					{Name: "Wrench", Amount: json.RawMessage(`"40.00"`), AssignedTo: []string{"Sam"}},
				},
			}, time.Now().UTC())
			if out.status != "failed" || !strings.Contains(out.errMessage, "assigned_to is not allowed for personal expenses") {
				t.Fatalf("expected Go-level assigned_to failure for %s, got %+v", tc.name, out)
			}
		})
	}

	// Reject tax/tip-only update causing mismatch, then allow valid tax/tip rebalance.
	badTaxRes, badTaxBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id": plainExpID,
				"tax":        "1.00",
			},
		},
	})
	if !badTaxRes.IsError || badTaxBody["status"] != "failed" {
		t.Fatalf("update_expenses bad tax expected isError=true status=failed, got isError=%v body=%+v", badTaxRes.IsError, badTaxBody)
	}
	badTaxItem := badTaxBody["results"].([]any)[0].(map[string]any)
	if badTaxItem["status"] != "failed" || !strings.Contains(badTaxItem["message"].(string), "must match") {
		t.Fatalf("expected tax mismatch failure on update, got %+v", badTaxItem)
	}

	rebalRes, rebalBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id": plainExpID,
				"tax":        "2.05",
				"tip":        "1.00",
			},
		},
	})
	if rebalRes.IsError {
		t.Fatalf("update_expenses rebalance failed: %+v", rebalBody)
	}
	rebalItem := rebalBody["results"].([]any)[0].(map[string]any)
	if rebalItem["status"] != "updated" {
		t.Fatalf("expected updated status on rebalance, got %+v", rebalItem)
	}
	rebalExp := rebalItem["expense"].(map[string]any)
	if int64(rebalExp["tax_minor"].(float64)) != 205 || int64(rebalExp["tip_minor"].(float64)) != 100 {
		t.Fatalf("expected tax=205 tip=100 after rebalance, got %+v", rebalExp)
	}

	// Reject amount change that invalidates stored items total.
	badAmtRes, badAmtBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id": plainExpID,
				"amount":     "50.00",
			},
		},
	})
	if !badAmtRes.IsError || badAmtBody["status"] != "failed" {
		t.Fatalf("update_expenses bad amount unexpected tool error: %+v", badAmtBody)
	}
	badAmtItem := badAmtBody["results"].([]any)[0].(map[string]any)
	if badAmtItem["status"] != "failed" || !strings.Contains(badAmtItem["message"].(string), "must match") {
		t.Fatalf("expected amount mismatch failure on update, got %+v", badAmtItem)
	}

	// Reject switching itemized -> personal when items include assigned_to.
	itemizedExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Shared Dinner",
		"expense_date":    today,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Ramen", "amount_minor": 2000, "quantity": 1, "assigned_user_ids": []string{h.alex.ID, h.sam.ID}},
		},
	})
	swBadRes, swBadBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id": itemizedExpID,
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Ramen", "amount": "20.00", "assigned_to": []string{"Alex"}},
				},
			},
		},
	})
	if !swBadRes.IsError || swBadBody["status"] != "failed" {
		t.Fatalf("update_expenses itemized->personal unexpected tool error: %+v", swBadBody)
	}
	swBadItem := swBadBody["results"].([]any)[0].(map[string]any)
	if swBadItem["status"] != "failed" || !strings.Contains(swBadItem["message"].(string), "assigned_to is not allowed for personal expenses") {
		t.Fatalf("expected assigned_to failure switching itemized->personal, got %+v", swBadItem)
	}

	// Clear items via items: [].
	clrRes, clrBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id": plainExpID,
				"items":      []map[string]any{},
			},
		},
	})
	if clrRes.IsError {
		t.Fatalf("update_expenses clear failed: %+v", clrBody)
	}
	clrExp := clrBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)
	if len(clrExp["items"].([]any)) != 0 {
		t.Fatalf("expected 0 items after clear, got %+v", clrExp["items"])
	}
}
