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
