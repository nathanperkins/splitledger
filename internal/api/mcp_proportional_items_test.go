package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestMCPProportionalItemsAddAndUpdate(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	today := time.Now().UTC().Format("2006-01-02")

	// Reject proportional item with assigned_to.
	badRes, badBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{
			{
				"payee":      "Store",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "itemized",
				"items": []map[string]any{
					{"name": "Book", "amount": "20.00", "assigned_to": []string{"Alex"}},
					{"name": "Shipping", "amount": "5.00", "allocation_mode": "proportional", "assigned_to": []string{"Alex"}},
				},
			},
		},
	})
	badJSON, _ := json.Marshal(badBody)
	if !strings.Contains(string(badJSON), "assigned_to is not allowed for proportional items") {
		t.Fatalf("expected error for assigned_to on proportional item (isError=%v), got: %s", badRes.IsError, string(badJSON))
	}

	// Reject personal mode with proportional item and assigned_to.
	_, badPersBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{
			{
				"payee":      "Solo",
				"date":       today,
				"amount":     "25.00",
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Book", "amount": "20.00"},
					{"name": "Shipping", "amount": "5.00", "allocation_mode": "proportional", "assigned_to": []string{"Alex"}},
				},
			},
		},
	})
	badPersJSON, _ := json.Marshal(badPersBody)
	if !strings.Contains(string(badPersJSON), "assigned_to is not allowed") {
		t.Fatalf("expected error for assigned_to on personal proportional item, got: %s", string(badPersJSON))
	}

	// Reject invalid allocation_mode (JSON Schema enum validation via raw MCP POST).
	badModeRec := h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      99,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "add_expenses",
			"arguments": map[string]any{
				"group_id": groupID,
				"expenses": []map[string]any{
					{
						"payee":      "Store",
						"date":       today,
						"paid_by":    "Alex",
						"split_mode": "itemized",
						"items": []map[string]any{
							{"name": "Book", "amount": "20.00", "assigned_to": []string{"Alex"}, "allocation_mode": "even"},
						},
					},
				},
			},
		},
	}, nil)
	if !strings.Contains(badModeRec.Body.String(), "allocation_mode") || !strings.Contains(badModeRec.Body.String(), "enum") {
		t.Fatalf("expected JSON schema enum error for invalid allocation_mode, got status=%d body=%s", badModeRec.Code, badModeRec.Body.String())
	}

	// Create valid itemized expense with proportional shipping.
	addRes, addBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{
			{
				"payee":      "Store",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "itemized",
				"category":   "Shopping",
				"tax":        "2.00",
				"items": []map[string]any{
					{"name": "Book", "amount": "20.00", "assigned_to": []string{"Alex"}},
					{"name": "Lamp", "amount": "30.00", "assigned_to": []string{"Sam"}},
					{"name": "Shipping", "amount": "8.00", "allocation_mode": "proportional"},
				},
			},
		},
	})
	addJSON, _ := json.Marshal(addBody)
	if addRes.IsError {
		t.Fatalf("add_expenses failed: %s", string(addJSON))
	}
	type mcpItem struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		Category       string `json:"category"`
		AllocationMode string `json:"allocation_mode"`
	}
	type mcpSplit struct {
		UserID    string `json:"user_id"`
		OwedMinor int64  `json:"owed_minor"`
	}
	var parsed struct {
		Results []struct {
			Expense struct {
				ID          string     `json:"id"`
				AmountMinor int64      `json:"amount_minor"`
				Items       []mcpItem  `json:"items"`
				Splits      []mcpSplit `json:"splits"`
			} `json:"expense"`
		} `json:"results"`
	}
	if err := json.Unmarshal(addJSON, &parsed); err != nil {
		t.Fatalf("unmarshal add_expenses: %v (%s)", err, string(addJSON))
	}
	if len(parsed.Results) != 1 || parsed.Results[0].Expense.AmountMinor != 6000 {
		t.Fatalf("unexpected add_expenses result: %+v (%s)", parsed, string(addJSON))
	}
	r := parsed.Results[0].Expense
	owed := map[string]int64{}
	for _, sp := range r.Splits {
		owed[sp.UserID] = sp.OwedMinor
	}
	if owed[h.alex.ID] != 2400 || owed[h.sam.ID] != 3600 {
		t.Fatalf("add_expenses splits = %v, want alex=2400 sam=3600", owed)
	}
	var bookID, lampID, shipID string
	for _, it := range r.Items {
		if it.ID == "" {
			t.Fatalf("item %q has empty ID", it.Name)
		}
		switch it.Name {
		case "Book":
			bookID = it.ID
			if it.AllocationMode != "assigned" {
				t.Fatalf("Book allocation_mode = %q, want assigned", it.AllocationMode)
			}
		case "Lamp":
			lampID = it.ID
			if it.AllocationMode != "assigned" {
				t.Fatalf("Lamp allocation_mode = %q, want assigned", it.AllocationMode)
			}
		case "Shipping":
			shipID = it.ID
			if it.AllocationMode != "proportional" {
				t.Fatalf("Shipping allocation_mode = %q, want proportional", it.AllocationMode)
			}
		}
	}

	// get_expense_detail returns allocation_mode on all items.
	detRes, detBody := h.callTool(t, h.alexToken, "get_expense_detail", map[string]any{
		"group_id":   groupID,
		"expense_id": r.ID,
	})
	detJSON, _ := json.Marshal(detBody)
	if detRes.IsError {
		t.Fatalf("get_expense_detail failed: %s", string(detJSON))
	}
	var detParsed struct {
		Items []mcpItem `json:"items"`
	}
	if err := json.Unmarshal(detJSON, &detParsed); err != nil {
		t.Fatalf("unmarshal get_expense_detail: %v (%s)", err, string(detJSON))
	}
	if len(detParsed.Items) != 3 || detParsed.Items[2].AllocationMode != "proportional" {
		t.Fatalf("get_expense_detail items = %+v, want 3 with last proportional", detParsed.Items)
	}

	// Omitting allocation_mode on update_expenses preserves existing 'proportional' while updating category (including matching parent).
	updRes, updBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id": r.ID,
				"items": []map[string]any{
					{"id": bookID, "name": "Book", "amount": "20.00", "assigned_to": []string{"Alex"}},
					{"id": lampID, "name": "Lamp", "amount": "30.00", "assigned_to": []string{"Sam"}},
					{"id": shipID, "name": "Express Shipping", "amount": "8.00", "category": "Shopping"},
				},
			},
		},
	})
	updJSON, _ := json.Marshal(updBody)
	if updRes.IsError {
		t.Fatalf("update_expenses failed: %s", string(updJSON))
	}
	var updParsed struct {
		Results []struct {
			Expense struct {
				Items  []mcpItem  `json:"items"`
				Splits []mcpSplit `json:"splits"`
			} `json:"expense"`
		} `json:"results"`
	}
	if err := json.Unmarshal(updJSON, &updParsed); err != nil {
		t.Fatalf("unmarshal update_expenses: %v (%s)", err, string(updJSON))
	}
	updExp := updParsed.Results[0].Expense
	if len(updExp.Items) != 3 ||
		updExp.Items[2].Name != "Express Shipping" ||
		updExp.Items[2].AllocationMode != "proportional" ||
		updExp.Items[2].Category != "Shopping" {
		t.Fatalf("unexpected updated items: %+v", updExp.Items)
	}
	updOwed := map[string]int64{}
	for _, sp := range updExp.Splits {
		updOwed[sp.UserID] = sp.OwedMinor
	}
	if updOwed[h.alex.ID] != 2400 || updOwed[h.sam.ID] != 3600 {
		t.Fatalf("updated splits = %v, want unchanged 2400/3600", updOwed)
	}

	// Switching proportional -> assigned recomputes splits cleanly.
	swRes, swBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id": r.ID,
				"items": []map[string]any{
					{"id": bookID, "name": "Book", "amount": "20.00", "assigned_to": []string{"Alex"}},
					{"id": lampID, "name": "Lamp", "amount": "30.00", "assigned_to": []string{"Sam"}},
					{"id": shipID, "name": "Express Shipping", "amount": "8.00", "allocation_mode": "assigned", "assigned_to": []string{"Alex"}},
				},
			},
		},
	})
	swJSON, _ := json.Marshal(swBody)
	if swRes.IsError {
		t.Fatalf("switch update_expenses failed: %s", string(swJSON))
	}
	var swParsed struct {
		Results []struct {
			Expense struct {
				Items  []mcpItem  `json:"items"`
				Splits []mcpSplit `json:"splits"`
			} `json:"expense"`
		} `json:"results"`
	}
	if err := json.Unmarshal(swJSON, &swParsed); err != nil {
		t.Fatalf("unmarshal switch update_expenses: %v (%s)", err, string(swJSON))
	}
	swExp := swParsed.Results[0].Expense
	if swExp.Items[2].AllocationMode != "assigned" {
		t.Fatalf("expected switched mode=assigned, got %+v", swExp.Items[2])
	}
	swOwed := map[string]int64{}
	for _, sp := range swExp.Splits {
		swOwed[sp.UserID] = sp.OwedMinor
	}
	// Assigned: Alex=2800, Sam=3000 (sum=5800), tax=200 -> Alex gets 97, Sam gets 103.
	if swOwed[h.alex.ID] != 2897 || swOwed[h.sam.ID] != 3103 {
		t.Fatalf("switched splits = %v, want alex=2897 sam=3103", swOwed)
	}
}

func TestMCPProportionalNegativeDiscounts(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Coupon Group", "USD", []string{h.sam.ID})
	today := time.Now().UTC().Format("2006-01-02")

	// add_expenses with signed negative decimal string "-$10.00" on proportional item.
	res, body := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{
			{
				"payee":      "REI",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "itemized",
				"tax":        "5.00",
				"items": []map[string]any{
					{"name": "Jacket", "amount": "60.00", "assigned_to": []string{"Alex"}},
					{"name": "Boots", "amount": "40.00", "assigned_to": []string{"Sam"}},
					{"name": "Coupon", "amount": "-$10.00", "allocation_mode": "proportional"},
				},
			},
		},
	})
	rawJSON, _ := json.Marshal(body)
	if res.IsError {
		t.Fatalf("add_expenses with negative proportional coupon failed: %s", string(rawJSON))
	}
	var addOut struct {
		Results []struct {
			Expense struct {
				ID          string `json:"id"`
				AmountMinor int64  `json:"amount_minor"`
				Items       []struct {
					ID             string `json:"id"`
					Name           string `json:"name"`
					AmountMinor    int64  `json:"amount_minor"`
					AllocationMode string `json:"allocation_mode"`
				} `json:"items"`
				Splits []struct {
					UserID    string `json:"user_id"`
					OwedMinor int64  `json:"owed_minor"`
				} `json:"splits"`
			} `json:"expense"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rawJSON, &addOut); err != nil {
		t.Fatalf("unmarshal add_expenses: %v", err)
	}
	exp := addOut.Results[0].Expense
	if exp.AmountMinor != 9500 || exp.Items[2].AmountMinor != -1000 || exp.Items[2].AllocationMode != "proportional" {
		t.Fatalf("unexpected expense: %+v", exp)
	}
	owed := map[string]int64{}
	for _, sp := range exp.Splits {
		owed[sp.UserID] = sp.OwedMinor
	}
	// propNet = 500 - 1000 = -500 -> Alex: 5700, Sam: 3800
	if owed[h.alex.ID] != 5700 || owed[h.sam.ID] != 3800 {
		t.Fatalf("splits = %v, want alex=5700 sam=3800", owed)
	}

	// update_expenses omitting allocation_mode on existing negative proportional item preserves proportional mode.
	updRes, updBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id": exp.ID,
				"items": []map[string]any{
					{"id": exp.Items[0].ID, "name": "Jacket", "amount": "60.00", "assigned_to": []string{"Alex"}},
					{"id": exp.Items[1].ID, "name": "Boots", "amount": "40.00", "assigned_to": []string{"Sam"}},
					{"id": exp.Items[2].ID, "name": "Spring Coupon", "amount": "-15.00"},
				},
			},
		},
	})
	if updRes.IsError {
		updJSON, _ := json.Marshal(updBody)
		t.Fatalf("update_expenses preserving negative proportional mode failed: %s", string(updJSON))
	}

	// Reject switching proportional -> assigned while keeping negative amount.
	_, badSwitchBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id": exp.ID,
				"items": []map[string]any{
					{"id": exp.Items[0].ID, "name": "Jacket", "amount": "60.00", "assigned_to": []string{"Alex"}},
					{"id": exp.Items[1].ID, "name": "Boots", "amount": "40.00", "assigned_to": []string{"Sam"}},
					{"id": exp.Items[2].ID, "name": "Spring Coupon", "amount": "-15.00", "allocation_mode": "assigned", "assigned_to": []string{"Alex"}},
				},
			},
		},
	})
	badSwitchJSON, _ := json.Marshal(badSwitchBody)
	if !strings.Contains(string(badSwitchJSON), "non-negative") {
		t.Fatalf("expected non-negative error switching negative proportional item to assigned, got: %s", string(badSwitchJSON))
	}

	// Reject explicit category on negative proportional item.
	_, badCatBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{
			{
				"payee":      "REI",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "itemized",
				"items": []map[string]any{
					{"name": "Jacket", "amount": "60.00", "assigned_to": []string{"Alex"}},
					{"name": "Coupon", "amount": "-10.00", "allocation_mode": "proportional", "category": "Shopping"},
				},
			},
		},
	})
	badCatJSON, _ := json.Marshal(badCatBody)
	if !strings.Contains(string(badCatJSON), "category") {
		t.Fatalf("expected error for category on negative proportional item, got: %s", string(badCatJSON))
	}

	// JPY signed negative amount "-¥500" works cleanly.
	jpyGroup := mustCreateGroup(t, h, h.alex.ID, "Tokyo Coupon", "JPY", []string{h.sam.ID})
	jpyRes, jpyBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": jpyGroup,
		"expenses": []map[string]any{
			{
				"payee":      "Uniqlo",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "itemized",
				"items": []map[string]any{
					{"name": "Shirt", "amount": "3000", "assigned_to": []string{"Alex"}},
					{"name": "Pants", "amount": "2000", "assigned_to": []string{"Sam"}},
					{"name": "Coupon", "amount": "-¥500", "allocation_mode": "proportional"},
				},
			},
		},
	})
	jpyJSON, _ := json.Marshal(jpyBody)
	if jpyRes.IsError {
		t.Fatalf("JPY negative proportional coupon failed: %s", string(jpyJSON))
	}
	var jpyOut struct {
		Results []struct {
			Expense struct {
				AmountMinor int64 `json:"amount_minor"`
				Items       []struct {
					Name           string `json:"name"`
					AmountMinor    int64  `json:"amount_minor"`
					AllocationMode string `json:"allocation_mode"`
				} `json:"items"`
				Splits []struct {
					UserID    string `json:"user_id"`
					OwedMinor int64  `json:"owed_minor"`
				} `json:"splits"`
			} `json:"expense"`
		} `json:"results"`
	}
	if err := json.Unmarshal(jpyJSON, &jpyOut); err != nil {
		t.Fatalf("unmarshal JPY add_expenses: %v", err)
	}
	jpyExp := jpyOut.Results[0].Expense
	if jpyExp.AmountMinor != 4500 || len(jpyExp.Items) != 3 ||
		jpyExp.Items[2].AmountMinor != -500 || jpyExp.Items[2].AllocationMode != "proportional" {
		t.Fatalf("unexpected JPY expense: %+v", jpyExp)
	}
	jpyOwed := map[string]int64{}
	for _, sp := range jpyExp.Splits {
		jpyOwed[sp.UserID] = sp.OwedMinor
	}
	// -500 across 3000/2000 -> Alex: -300 (2700), Sam: -200 (1800)
	if jpyOwed[h.alex.ID] != 2700 || jpyOwed[h.sam.ID] != 1800 {
		t.Fatalf("JPY splits = %v, want alex=2700 sam=1800", jpyOwed)
	}
}
