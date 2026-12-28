package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestMCPGetGroupBudgetsReadOnly(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 30)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Budget House", "USD", []string{h.sam.ID})

	now := time.Now().UTC()
	curYM := now.Format("2006-01")
	curDate := curYM + "-01"
	if curDate > now.Format("2006-01-02") {
		curDate = now.Format("2006-01-02")
	}

	// Shared expense ($75) + personal expense ($200, must be excluded from budgets).
	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Supermarket",
		"description":     "Supermarket",
		"category":        "Groceries",
		"amount_minor":    7500,
		"paid_by_user_id": h.alex.ID,
		"expense_date":    curDate,
		"split_mode":      "equal",
	})
	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Private Watch",
		"description":     "Private Watch",
		"category":        "Groceries",
		"amount_minor":    20000,
		"paid_by_user_id": h.alex.ID,
		"expense_date":    curDate,
		"split_mode":      "personal",
	})

	nowStr := db.NowRFC3339()
	if err := h.queries.UpsertGroupBudget(ctx, sqlc.UpsertGroupBudgetParams{
		GroupID: groupID, ScopeKey: "", Category: "", TargetMinor: 10000, AlertsEnabled: 1, UpdatedByUserID: h.alex.ID, UpdatedAt: nowStr,
	}); err != nil {
		t.Fatalf("upsert overall budget: %v", err)
	}
	if err := h.queries.UpsertGroupBudget(ctx, sqlc.UpsertGroupBudgetParams{
		GroupID: groupID, ScopeKey: "groceries", Category: "Groceries", TargetMinor: 8000, AlertsEnabled: 1, UpdatedByUserID: h.alex.ID, UpdatedAt: nowStr,
	}); err != nil {
		t.Fatalf("upsert groceries budget: %v", err)
	}

	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", now.Add(time.Hour))
	res, body := h.callTool(t, roTok, "get_group_budgets", map[string]any{
		"group_id": groupID,
		"month":    curYM,
	})
	if res.IsError {
		t.Fatalf("get_group_budgets failed: %+v", body)
	}
	if body["has_budgets"] != true {
		t.Fatalf("expected has_budgets=true, got %+v", body)
	}
	overall := body["overall"].(map[string]any)
	if int64(overall["spent_minor"].(float64)) != 7500 || overall["status"] != "ok" {
		t.Fatalf("unexpected overall in MCP response: %+v", overall)
	}
	cats := body["categories"].([]any)
	groc := cats[0].(map[string]any)
	if int64(groc["spent_minor"].(float64)) != 7500 || groc["status"] != "warning" {
		t.Fatalf("unexpected groceries in MCP response: %+v", groc)
	}
	if strings.Contains(res.Content[0].Text, "Private Watch") || strings.Contains(res.Content[0].Text, "Supermarket") {
		t.Fatalf("get_group_budgets must not leak expense descriptions: %s", res.Content[0].Text)
	}
}
