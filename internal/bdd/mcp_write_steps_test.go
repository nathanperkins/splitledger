package bdd_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
)

func registerMCPWriteSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	// Core add_expenses / itemized / JPY / annotations / restore
	ctx.Step(`^"([^"]*)" calls MCP tool "add_expenses" on "([^"]*)" with payee "([^"]*)", amount "([^"]*)", currency "([^"]*)", date "([^"]*)", paid_by "([^"]*)"$`, sc.whenMCPAddExpense)
	ctx.Step(`^an expense is created with amount_minor (\d+), split_mode "([^"]*)", Alex owed (\d+), and Sam owed (\d+)$`, sc.thenMCPExpenseCreatedSplit)
	ctx.Step(`^the tool result includes a deep link "https://ledger\.example\.com/groups/<groupId>/expenses/<expenseId>"$`, sc.thenMCPResultHasDeepLink)
	ctx.Step(`^"([^"]*)" calls MCP tool "add_expenses" again with the same payee, amount, currency, and date without "force: true"$`, sc.whenMCPAddDuplicateNoForce)
	ctx.Step(`^no duplicate expense is created and the result reports status "([^"]*)" with the existing match$`, sc.thenMCPPossibleDuplicate)
	ctx.Step(`^"([^"]*)" retries with "force: true"$`, sc.whenMCPAddDuplicateForce)
	ctx.Step(`^a second expense is created with amount_minor (\d+)$`, sc.thenMCPSecondExpenseCreated)
	ctx.Step(`^"([^"]*)" calls MCP tool "add_expenses" on "([^"]*)" with split_mode "itemized", payee "([^"]*)", amount "([^"]*)", currency "([^"]*)", date "([^"]*)", paid_by "([^"]*)", tax "([^"]*)", tip "([^"]*)", and items:$`, sc.whenMCPAddItemized)
	ctx.Step(`^an itemized expense is created with amount_minor (\d+), Alex owed (\d+), and Sam owed (\d+)$`, sc.thenMCPItemizedCreated)
	ctx.Step(`^the tool returns a validation error and no expense is created$`, sc.thenMCPValidationErrorNoExpense)
	ctx.Step(`^the tool returns a validation error$`, sc.thenMCPValidationError)
	ctx.Step(`^the tool returns an error explaining Venmo links are USD-only$`, sc.thenMCPVenmoUSDOnlyError)

	ctx.Step(`^"([^"]*)" creates an expense via "add_expenses", soft-deletes it via "delete_expenses", restores it twice via "restore_expenses"$`, sc.whenMCPCreateDeleteRestoreTwice)
	ctx.Step(`^both restore calls succeed without error, the expense is active, and the actions appear in the group's activity log attributed to "([^"]*)"$`, sc.thenBothRestoresSucceedAndLogged)

	// New Milestone 0.8 / 0.9 MCP scenarios
	ctx.Step(`^"([^"]*)" calls MCP tool "add_expenses" with proportional shipping "([^"]*)" and negative coupon "([^"]*)" on "([^"]*)"$`, sc.whenMCPAddProportionalAndNegative)
	ctx.Step(`^the MCP itemized expense total is (\d+) with Alex owed (\d+) and Sam owed (\d+)$`, sc.thenMCPItemizedCreated)
	ctx.Step(`^"([^"]*)" calls MCP tool "update_expenses" preserving item IDs without specifying allocation_mode$`, sc.whenMCPUpdatePreservingItemIDs)
	ctx.Step(`^the proportional and negative items preserve allocation_mode "([^"]*)"$`, sc.thenProportionalModePreserved)
	ctx.Step(`^"([^"]*)" calls MCP tool "add_expenses" with a proportional item carrying assigned_to or a negative item carrying category$`, sc.whenMCPAddBadProportionalOrNegative)
	ctx.Step(`^"([^"]*)" calls MCP tool "add_expenses" with split_mode "personal", amount "([^"]*)", tax "([^"]*)", and unassigned items$`, sc.whenMCPAddPersonalWithItems)
	ctx.Step(`^an expense is created with split_mode "personal" and 100% owed by "([^"]*)"$`, sc.thenMCPExpensePersonal100Pct)
	ctx.Step(`^"([^"]*)" calls MCP tool "add_expenses" with split_mode "personal" and an assigned item$`, sc.whenMCPAddPersonalAssignedItem)
	ctx.Step(`^"([^"]*)" creates an MCP expense "([^"]*)" with tags "([^"]*)" and metadata "([^"]*)"="([^"]*)"$`, sc.whenMCPCreateWithTagsAndMeta)
	ctx.Step(`^"([^"]*)" calls MCP tool "update_expenses" with tags_add "([^"]*)", tags_remove "([^"]*)", metadata_set "([^"]*)"="([^"]*)", and metadata_remove "([^"]*)"$`, sc.whenMCPUpdateCollectionFields)
	ctx.Step(`^"([^"]*)" has tags "([^"]*)" and metadata "([^"]*)"="([^"]*)"$`, sc.thenExpenseHasTagsAndMeta)
	ctx.Step(`^"([^"]*)" calls MCP tool "update_expenses" combining tags and tags_add$`, sc.whenMCPUpdateConflictingTags)
	ctx.Step(`^"([^"]*)" calls MCP tool "update_group_categories" adding "([^"]*)" without category_icons$`, sc.whenMCPUpdateCategoriesNoIcon)
	ctx.Step(`^"([^"]*)" calls MCP tool "update_group_categories" adding "([^"]*)" with category_icons "([^"]*)"$`, sc.whenMCPUpdateCategoriesWithIcon)
	ctx.Step(`^"([^"]*)" categories include "([^"]*)" with icon "([^"]*)"$`, sc.thenGroupCategoriesIncludeIcon)
	ctx.Step(`^"([^"]*)" calls MCP tool "create_recurring_bills" linking "([^"]*)"$`, sc.whenMCPCreateRecurringLinking)
	ctx.Step(`^the new recurring bill reports 1 linked instance for "([^"]*)"$`, sc.thenRecurringReportsOneLinked)
}

func (sc *scenarioContext) whenMCPAddExpense(userName, groupName, payee, amount, currency, dateISO, paidBy string) error {
	tok := sc.mcp().tokensByUser[userName]
	gid, ok := sc.groupsByName[groupName]
	if !ok {
		return fmt.Errorf("unknown group %q", groupName)
	}
	sc.mcp().lastTargetGroupID = gid
	res, err := sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": gid,
		"expenses": []map[string]any{
			{"payee": payee, "amount": amount, "currency": currency, "date": dateISO, "paid_by": paidBy},
		},
	})
	if err != nil {
		return err
	}
	if !res.isError {
		if results, _ := res.body["results"].([]any); len(results) > 0 {
			if first, ok := results[0].(map[string]any); ok {
				if exp, ok := first["expense"].(map[string]any); ok {
					if id, _ := exp["id"].(string); id != "" {
						sc.mcp().lastExpenseID = id
					}
					if u, _ := exp["url"].(string); u != "" {
						sc.mcp().lastExpenseURL = u
					}
				}
				if u, _ := first["url"].(string); u != "" {
					sc.mcp().lastExpenseURL = u
				}
			}
		}
	}
	return nil
}

func (sc *scenarioContext) extractFirstExpenseMap() (map[string]any, error) {
	res := sc.mcp().lastTool
	if res.isError {
		return nil, fmt.Errorf("MCP tool failed: %s", res.contentText)
	}
	results, _ := res.body["results"].([]any)
	if len(results) == 0 {
		return nil, fmt.Errorf("no results in %v", res.body)
	}
	first, _ := results[0].(map[string]any)
	exp, _ := first["expense"].(map[string]any)
	if exp == nil {
		return nil, fmt.Errorf("no expense object in %v", first)
	}
	return exp, nil
}

func (sc *scenarioContext) thenMCPExpenseCreatedSplit(wantMinor int64, wantMode string, alexOwed, samOwed int64) error {
	exp, err := sc.extractFirstExpenseMap()
	if err != nil {
		return err
	}
	if int64(exp["amount_minor"].(float64)) != wantMinor || exp["split_mode"] != wantMode {
		return fmt.Errorf("expense = (%v, %v), want (%d, %s)", exp["amount_minor"], exp["split_mode"], wantMinor, wantMode)
	}
	alex, _ := sc.userByName("Alex")
	sam, _ := sc.userByName("Sam")
	owed := map[string]int64{}
	for _, s := range exp["splits"].([]any) {
		sm := s.(map[string]any)
		owed[sm["user_id"].(string)] = int64(sm["owed_minor"].(float64))
	}
	if owed[alex.ID] != alexOwed || owed[sam.ID] != samOwed {
		return fmt.Errorf("owed = %v, want alex=%d sam=%d", owed, alexOwed, samOwed)
	}
	return nil
}

func (sc *scenarioContext) thenMCPResultHasDeepLink() error {
	want := fmt.Sprintf("https://ledger.example.com/groups/%s/expenses/%s", sc.activeGroup, sc.mcp().lastExpenseID)
	if !strings.Contains(sc.mcp().lastTool.contentText, want) {
		return fmt.Errorf("expected deep link %q in %s", want, sc.mcp().lastTool.contentText)
	}
	return nil
}

func (sc *scenarioContext) whenMCPAddDuplicateNoForce(userName string) error {
	return sc.whenMCPAddExpense(userName, "Household", "Trader Joe's", "42.50", "USD", "2026-12-20", userName)
}

func (sc *scenarioContext) thenMCPPossibleDuplicate(wantStatus string) error {
	results, ok := sc.mcp().lastTool.body["results"].([]any)
	if !ok || len(results) == 0 {
		return fmt.Errorf("expected duplicate result, got %v", sc.mcp().lastTool.body)
	}
	first, ok := results[0].(map[string]any)
	if !ok || first["status"] != wantStatus {
		return fmt.Errorf("status = %v, want %q", first["status"], wantStatus)
	}
	if !strings.Contains(sc.mcp().lastTool.contentText, sc.mcp().lastExpenseID) {
		return fmt.Errorf("expected existing expense match %q in duplicate response: %s", sc.mcp().lastExpenseID, sc.mcp().lastTool.contentText)
	}
	var count int
	if err := sc.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM expenses WHERE group_id = ?`, sc.activeGroup).Scan(&count); err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("expected no duplicate expense created (count=1), got %d", count)
	}
	return nil
}

func (sc *scenarioContext) whenMCPAddDuplicateForce(userName string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{"payee": "Trader Joe's", "amount": "42.50", "currency": "USD", "date": "2026-12-20", "paid_by": userName, "force": true},
		},
	})
	return err
}

func (sc *scenarioContext) thenMCPSecondExpenseCreated(wantMinor int64) error {
	exp, err := sc.extractFirstExpenseMap()
	if err != nil {
		return err
	}
	if int64(exp["amount_minor"].(float64)) != wantMinor {
		return fmt.Errorf("amount_minor = %v, want %d", exp["amount_minor"], wantMinor)
	}
	var count int
	if err := sc.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM expenses WHERE group_id = ?`, sc.activeGroup).Scan(&count); err != nil {
		return err
	}
	if count != 2 {
		return fmt.Errorf("expected 2 expenses, got %d", count)
	}
	return nil
}

func (sc *scenarioContext) whenMCPAddItemized(userName, groupName, payee, amount, currency, dateISO, paidBy, tax, tip string, tbl *godog.Table) error {
	var items []map[string]any
	for _, row := range tbl.Rows[1:] {
		items = append(items, map[string]any{
			"name":        row.Cells[0].Value,
			"amount":      row.Cells[1].Value,
			"assigned_to": parseCSVNames(row.Cells[2].Value),
		})
	}
	tok := sc.mcp().tokensByUser[userName]
	gid := sc.groupsByName[groupName]
	_, err := sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": gid,
		"expenses": []map[string]any{
			{
				"payee":      payee,
				"amount":     amount,
				"currency":   currency,
				"date":       dateISO,
				"paid_by":    paidBy,
				"split_mode": "itemized",
				"tax":        tax,
				"tip":        tip,
				"items":      items,
			},
		},
	})
	return err
}

func (sc *scenarioContext) thenMCPItemizedCreated(wantTotal, alexOwed, samOwed int64) error {
	exp, err := sc.extractFirstExpenseMap()
	if err != nil {
		return err
	}
	if int64(exp["amount_minor"].(float64)) != wantTotal {
		return fmt.Errorf("amount_minor = %v, want %d", exp["amount_minor"], wantTotal)
	}
	alex, _ := sc.userByName("Alex")
	sam, _ := sc.userByName("Sam")
	owed := map[string]int64{}
	for _, s := range exp["splits"].([]any) {
		sm := s.(map[string]any)
		owed[sm["user_id"].(string)] = int64(sm["owed_minor"].(float64))
	}
	if owed[alex.ID] != alexOwed || owed[sam.ID] != samOwed {
		return fmt.Errorf("owed = %v, want alex=%d sam=%d", owed, alexOwed, samOwed)
	}
	return nil
}

func (sc *scenarioContext) thenMCPValidationError() error {
	res := sc.mcp().lastTool
	if res.body != nil {
		if res.body["error"] == "validation_error" {
			return nil
		}
		if results, ok := res.body["results"].([]any); ok && len(results) > 0 {
			if first, ok := results[0].(map[string]any); ok {
				if first["error"] == "validation_error" {
					return nil
				}
			}
		}
	}
	lower := strings.ToLower(res.contentText)
	if res.isError && (strings.Contains(lower, "validation_error") || strings.Contains(lower, "validating \"arguments\"")) {
		return nil
	}
	return fmt.Errorf("expected structured validation_error, got isError=%v body=%s", res.isError, res.contentText)
}

func (sc *scenarioContext) thenMCPValidationErrorNoExpense() error {
	if err := sc.thenMCPValidationError(); err != nil {
		return err
	}
	gid := sc.mcp().lastTargetGroupID
	if gid == "" {
		gid = sc.activeGroup
	}
	var count int
	if err := sc.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM expenses WHERE group_id = ?`, gid).Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return fmt.Errorf("expected 0 expenses in group %q, got %d", gid, count)
	}
	return nil
}

func (sc *scenarioContext) thenMCPVenmoUSDOnlyError() error {
	res := sc.mcp().lastTool
	if !res.isError {
		return fmt.Errorf("expected error for JPY Venmo link, got success: %s", res.contentText)
	}
	if !strings.Contains(strings.ToUpper(res.contentText), "USD") {
		return fmt.Errorf("expected USD-only Venmo error, got %q", res.contentText)
	}
	return nil
}

func (sc *scenarioContext) whenMCPCreateDeleteRestoreTwice(userName string) error {
	if err := sc.whenMCPAddExpense(userName, "Household", "Audit Item", "15.00", "USD", time.Now().UTC().Format("2006-01-02"), userName); err != nil {
		return err
	}
	eid := sc.mcp().lastExpenseID
	tok := sc.mcp().tokensByUser[userName]
	if res, err := sc.callMCPTool(tok, "delete_expenses", map[string]any{"group_id": sc.activeGroup, "expense_ids": []string{eid}}); err != nil || res.isError {
		return fmt.Errorf("delete_expenses failed: %v %s", err, res.contentText)
	}
	for i := 0; i < 2; i++ {
		if res, err := sc.callMCPTool(tok, "restore_expenses", map[string]any{"group_id": sc.activeGroup, "expense_ids": []string{eid}}); err != nil || res.isError {
			return fmt.Errorf("restore_expenses #%d failed: %v %s", i+1, err, res.contentText)
		}
	}
	return nil
}

func (sc *scenarioContext) thenBothRestoresSucceedAndLogged(userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	exp, err := sc.getExpense(sc.activeGroup, sc.mcp().lastExpenseID, u.ID)
	if err != nil {
		return err
	}
	if exp.DeletedAt != "" {
		return fmt.Errorf("expected restored expense to be active (deleted_at=%q)", exp.DeletedAt)
	}
	var res struct {
		Activities []api.ActivityLogDTO `json:"activities"`
	}
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/activity", sc.activeGroup), nil, u.ID, &res)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("GET activity failed (%d): %v %s", code, err, string(body))
	}
	if len(res.Activities) == 0 {
		return fmt.Errorf("expected activity rows")
	}
	for _, a := range res.Activities {
		if a.ActorUserID == u.ID && strings.Contains(a.Action, "restored") {
			return nil
		}
	}
	return fmt.Errorf("expected restored activity attributed to %s in %+v", userName, res.Activities)
}

// --- New Milestone 0.8 / 0.9 MCP scenarios ---

func (sc *scenarioContext) whenMCPAddProportionalAndNegative(userName, shipping, coupon, payee string) error {
	tok := sc.mcp().tokensByUser[userName]
	res, err := sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{
				"payee":      payee,
				"date":       time.Now().UTC().Format("2006-01-02"),
				"paid_by":    userName,
				"split_mode": "itemized",
				"tax":        "5.00",
				"items": []map[string]any{
					{"name": "Jacket", "amount": "60.00", "assigned_to": []string{"Alex"}},
					{"name": "Gloves", "amount": "40.00", "assigned_to": []string{"Sam"}},
					{"name": "Shipping", "amount": shipping, "allocation_mode": "proportional"},
					{"name": "Coupon", "amount": coupon, "allocation_mode": "proportional"},
				},
			},
		},
	})
	if err != nil {
		return err
	}
	if exp, eerr := sc.extractFirstExpenseMap(); eerr == nil {
		sc.mcp().lastExpenseID = exp["id"].(string)
		sc.mcp().lastItemIDs = make(map[string]string)
		for _, it := range exp["items"].([]any) {
			im := it.(map[string]any)
			sc.mcp().lastItemIDs[im["name"].(string)] = im["id"].(string)
		}
	}
	_ = res
	return nil
}

func (sc *scenarioContext) whenMCPUpdatePreservingItemIDs(userName string) error {
	tok := sc.mcp().tokensByUser[userName]
	ids := sc.mcp().lastItemIDs
	_, err := sc.callMCPTool(tok, "update_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"updates": []map[string]any{
			{
				"expense_id": sc.mcp().lastExpenseID,
				"tax":        "5.00",
				"items": []map[string]any{
					{"id": ids["Jacket"], "name": "Jacket", "amount": "60.00", "assigned_to": []string{"Alex"}},
					{"id": ids["Gloves"], "name": "Gloves", "amount": "40.00", "assigned_to": []string{"Sam"}},
					{"id": ids["Shipping"], "name": "Shipping", "amount": "5.00"},
					{"id": ids["Coupon"], "name": "Coupon", "amount": "-15.00"},
				},
			},
		},
	})
	return err
}

func (sc *scenarioContext) thenProportionalModePreserved(wantMode string) error {
	exp, err := sc.extractFirstExpenseMap()
	if err != nil {
		return err
	}
	items, ok := exp["items"].([]any)
	if !ok {
		return fmt.Errorf("missing items array in %v", exp)
	}
	seen := map[string]bool{}
	for _, it := range items {
		im := it.(map[string]any)
		name, _ := im["name"].(string)
		if name == "Shipping" || name == "Coupon" {
			seen[name] = true
			if im["allocation_mode"] != wantMode {
				return fmt.Errorf("item %s allocation_mode = %v, want %q", name, im["allocation_mode"], wantMode)
			}
		}
	}
	if !seen["Shipping"] || !seen["Coupon"] {
		return fmt.Errorf("expected both Shipping and Coupon items, saw %v", seen)
	}
	return nil
}

func (sc *scenarioContext) whenMCPAddBadProportionalOrNegative(userName string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{
				"payee":      "Bad Prop",
				"date":       time.Now().UTC().Format("2006-01-02"),
				"paid_by":    userName,
				"split_mode": "itemized",
				"items": []map[string]any{
					{"name": "Book", "amount": "20.00", "assigned_to": []string{"Alex"}},
					{"name": "Ship", "amount": "5.00", "allocation_mode": "proportional", "assigned_to": []string{"Alex"}},
				},
			},
		},
	})
	if err != nil {
		return err
	}
	if verr := sc.thenMCPValidationError(); verr != nil {
		return verr
	}
	if !strings.Contains(strings.ToLower(sc.mcp().lastTool.contentText), "assigned_to") {
		return fmt.Errorf("expected proportional assigned_to validation error, got %s", sc.mcp().lastTool.contentText)
	}
	_, err = sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{
				"payee":      "Bad Neg",
				"date":       time.Now().UTC().Format("2006-01-02"),
				"paid_by":    userName,
				"split_mode": "itemized",
				"items": []map[string]any{
					{"name": "Book", "amount": "20.00", "assigned_to": []string{"Alex"}},
					{"name": "Promo", "amount": "-5.00", "allocation_mode": "proportional", "category": "Shopping"},
				},
			},
		},
	})
	if err != nil {
		return err
	}
	if !strings.Contains(strings.ToLower(sc.mcp().lastTool.contentText), "category") {
		return fmt.Errorf("expected negative item category validation error, got %s", sc.mcp().lastTool.contentText)
	}
	return nil
}

func (sc *scenarioContext) whenMCPAddPersonalWithItems(userName, amount, tax string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{
				"payee":      "Solo Receipt",
				"amount":     amount,
				"currency":   "USD",
				"date":       time.Now().UTC().Format("2006-01-02"),
				"paid_by":    userName,
				"split_mode": "personal",
				"tax":        tax,
				"items": []map[string]any{
					{"name": "Ticket", "amount": "30.00"},
					{"name": "Fee", "amount": "3.00"},
				},
			},
		},
	})
	return err
}

func (sc *scenarioContext) thenMCPExpensePersonal100Pct(ownerName string) error {
	exp, err := sc.extractFirstExpenseMap()
	if err != nil {
		return err
	}
	if exp["split_mode"] != "personal" {
		return fmt.Errorf("split_mode = %v, want personal", exp["split_mode"])
	}
	owner, _ := sc.userByName(ownerName)
	splits, ok := exp["splits"].([]any)
	if !ok || len(splits) != 1 {
		return fmt.Errorf("expected 1 personal split for %s, got %v", ownerName, exp["splits"])
	}
	sm, ok := splits[0].(map[string]any)
	if !ok || sm["user_id"] != owner.ID {
		return fmt.Errorf("expected 100%% personal split for %s, got %v", ownerName, splits)
	}
	amtMinor, ok1 := exp["amount_minor"].(float64)
	owedMinor, ok2 := sm["owed_minor"].(float64)
	if !ok1 || !ok2 || int64(owedMinor) != int64(amtMinor) {
		return fmt.Errorf("personal split owed_minor = %v, want amount_minor = %v", sm["owed_minor"], exp["amount_minor"])
	}
	return nil
}

func (sc *scenarioContext) whenMCPAddPersonalAssignedItem(userName string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{
				"payee":      "Bad Personal",
				"amount":     "20.00",
				"currency":   "USD",
				"date":       time.Now().UTC().Format("2006-01-02"),
				"paid_by":    userName,
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Item", "amount": "20.00", "assigned_to": []string{"Alex"}},
				},
			},
		},
	})
	return err
}

func (sc *scenarioContext) whenMCPCreateWithTagsAndMeta(userName, payee, tagsCSV, metaKey, metaVal string) error {
	tok := sc.mcp().tokensByUser[userName]
	tags := strings.Split(tagsCSV, ",")
	_, err := sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{
				"payee":    payee,
				"amount":   "12.00",
				"currency": "USD",
				"date":     time.Now().UTC().Format("2006-01-02"),
				"paid_by":  userName,
				"tags":     tags,
				"metadata": map[string]string{metaKey: metaVal},
			},
		},
	})
	if err != nil {
		return err
	}
	exp, err := sc.extractFirstExpenseMap()
	if err != nil {
		return err
	}
	sc.mcp().lastExpenseID = exp["id"].(string)
	sc.expensesByDesc[payee] = sc.mcp().lastExpenseID
	return nil
}

func (sc *scenarioContext) whenMCPUpdateCollectionFields(userName, tagAdd, tagRem, metaKey, metaVal, metaRem string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "update_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"updates": []map[string]any{
			{
				"expense_id":      sc.mcp().lastExpenseID,
				"tags_add":        []string{tagAdd},
				"tags_remove":     []string{tagRem},
				"metadata_set":    map[string]string{metaKey: metaVal},
				"metadata_remove": []string{metaRem},
			},
		},
	})
	return err
}

func (sc *scenarioContext) thenExpenseHasTagsAndMeta(payee, wantTagsCSV, metaKey, metaVal string) error {
	alex, _ := sc.userByName("Alex")
	exp, err := sc.getExpense(sc.activeGroup, sc.expensesByDesc[payee], alex.ID)
	if err != nil {
		return err
	}
	wantTags := strings.Split(wantTagsCSV, ",")
	if len(exp.Tags) != len(wantTags) {
		return fmt.Errorf("tags = %v (len %d), want %v (len %d)", exp.Tags, len(exp.Tags), wantTags, len(wantTags))
	}
	for _, wt := range wantTags {
		if !slices.Contains(exp.Tags, wt) {
			return fmt.Errorf("tags = %v, missing %q", exp.Tags, wt)
		}
	}
	if slices.Contains(exp.Tags, "morning") {
		return fmt.Errorf("tags = %v, expected removed tag \"morning\" to be absent", exp.Tags)
	}
	if got := exp.Metadata[metaKey]; got != metaVal {
		return fmt.Errorf("metadata[%q] = %q, want %q", metaKey, got, metaVal)
	}
	if _, exists := exp.Metadata["order_id"]; exists {
		return fmt.Errorf("metadata = %v, expected removed key \"order_id\" to be absent", exp.Metadata)
	}
	return nil
}

func (sc *scenarioContext) whenMCPUpdateConflictingTags(userName string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "update_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"updates": []map[string]any{
			{
				"expense_id": sc.mcp().lastExpenseID,
				"tags":       []string{"x"},
				"tags_add":   []string{"y"},
			},
		},
	})
	return err
}

func (sc *scenarioContext) whenMCPUpdateCategoriesNoIcon(userName, catName string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "update_group_categories", map[string]any{
		"group_id": sc.activeGroup,
		"add":      []string{catName},
	})
	return err
}

func (sc *scenarioContext) whenMCPUpdateCategoriesWithIcon(userName, catName, icon string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "update_group_categories", map[string]any{
		"group_id":       sc.activeGroup,
		"add":            []string{catName},
		"category_icons": map[string]string{catName: icon},
	})
	return err
}

func (sc *scenarioContext) thenGroupCategoriesIncludeIcon(groupName, catName, icon string) error {
	gid := sc.groupsByName[groupName]
	res, err := sc.callMCPTool(sc.mcp().lastAccessToken, "get_group_summary", map[string]any{"group_id": gid})
	if err != nil || res.isError {
		return fmt.Errorf("get_group_summary failed: %v %s", err, res.contentText)
	}
	icons, _ := res.body["category_icons"].(map[string]any)
	if icons[catName] != icon {
		return fmt.Errorf("category_icons[%q] = %v, want %q", catName, icons[catName], icon)
	}
	return nil
}

func (sc *scenarioContext) whenMCPCreateRecurringLinking(userName, payee string) error {
	tok := sc.mcp().tokensByUser[userName]
	expID := sc.expensesByDesc[payee]
	nextRun := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	_, err := sc.callMCPTool(tok, "create_recurring_bills", map[string]any{
		"group_id": sc.activeGroup,
		"bills": []map[string]any{
			{
				"payee":            payee,
				"amount":           "12.00",
				"paid_by":          userName,
				"frequency":        "monthly",
				"next_run_date":    nextRun,
				"link_expense_ids": []string{expID},
			},
		},
	})
	return err
}

func (sc *scenarioContext) thenRecurringReportsOneLinked(payee string) error {
	res := sc.mcp().lastTool
	if res.isError {
		return fmt.Errorf("create_recurring_bills failed: %s", res.contentText)
	}
	results, ok := res.body["results"].([]any)
	if !ok || len(results) == 0 {
		return fmt.Errorf("expected results array in %s", res.contentText)
	}
	first, ok := results[0].(map[string]any)
	if !ok {
		return fmt.Errorf("unexpected first result in %s", res.contentText)
	}
	linked, ok := first["linked_count"].(float64)
	if !ok || int(linked) != 1 {
		return fmt.Errorf("expected linked_count == 1 for %q, got %v (body=%s)", payee, first["linked_count"], res.contentText)
	}
	if !strings.Contains(res.contentText, payee) {
		return fmt.Errorf("expected payee %q in %s", payee, res.contentText)
	}
	return nil
}
