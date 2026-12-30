package bdd_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

func registerMCPWindowSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	// Windowing (@window)
	ctx.Step(`^"([^"]*)" has a settled expense "([^"]*)" dated (\d+) days ago and a settled expense "([^"]*)" dated (\d+) days ago$`, sc.givenTwoSettledExpensesDaysAgo)
	ctx.Step(`^"([^"]*)" settled up (\d+) days ago$`, sc.givenUserSettledDaysAgo)
	ctx.Step(`^"([^"]*)" has an open-cycle expense "([^"]*)" dated (\d+) days ago and a pre-settlement expense "([^"]*)" dated (\d+) days ago$`, sc.givenOpenAndPreSettlementExpenses)
	ctx.Step(`^"([^"]*)" calls MCP tool "search_expenses" on "([^"]*)"$`, sc.whenMCPSearchExpenses)
	ctx.Step(`^"([^"]*)" is returned with mcp_window metadata including includes_open_cycle true$`, sc.thenSearchReturnedWithWindowMeta)
	ctx.Step(`^"([^"]*)" is omitted$`, sc.thenSearchOmitted)
	ctx.Step(`^"([^"]*)" is returned$`, sc.thenSearchReturned)
	ctx.Step(`^"([^"]*)" is returned \(paginated within per-call limits\)$`, sc.thenSearchReturned)
	ctx.Step(`^"get_group_summary" returns exact net balances summing to zero$`, sc.thenMCPGroupSummaryZeroSum)
	ctx.Step(`^the tool returns an "outside_mcp_window" error containing the PWA deep link$`, sc.thenOutsideWindowWithDeepLink)
	ctx.Step(`^"([^"]*)" calls MCP tool "update_expenses", "delete_expenses", "restore_expenses", "add_refunds", or "add_comments" for "([^"]*)"$`, sc.whenMCPFiveWritesOutOfWindow)
	ctx.Step(`^each tool returns an "outside_mcp_window" error and modifies nothing$`, sc.thenEachToolOutsideWindow)
	ctx.Step(`^a new group "([^"]*)" with members "([^"]*)" and "([^"]*)" and no settlement checkpoints$`, sc.givenTwoPersonGroup)
	ctx.Step(`^"([^"]*)" has an unsettled expense "([^"]*)" dated (\d+) days ago$`, sc.givenUnsettledExpenseDaysAgo)
	ctx.Step(`^"([^"]*)" has a settled expense "([^"]*)" dated (\d+) days ago tagged "([^"]*)"$`, sc.givenSettledExpenseDaysAgoTagged)
	ctx.Step(`^"([^"]*)" calls MCP tool "get_monthly_spending" for the month containing "([^"]*)"$`, sc.whenMCPMonthlySpendingForExpense)
	ctx.Step(`^the aggregated spending totals include "([^"]*)" for that month with no line-item descriptions, payees, or notes$`, sc.thenMonthlySpendingAggregatedNoPII)
	ctx.Step(`^calling MCP tool "search_expenses" for that same month omits "([^"]*)"$`, sc.thenSearchSameMonthOmits)
}

// --- Windowing helpers ---

func daysAgoISO(days int) string {
	return time.Now().UTC().AddDate(0, 0, -days).Format("2006-01-02")
}

func (sc *scenarioContext) givenTwoSettledExpensesDaysAgo(groupName, desc1 string, days1 int, desc2 string, days2 int) error {
	gid := sc.groupsByName[groupName]
	alex, _ := sc.userByName("Alex")
	id1, err := sc.seedDatedExpense(gid, alex.ID, desc1, daysAgoISO(days1), 2000, nil, "")
	if err != nil {
		return err
	}
	id2, err := sc.seedDatedExpense(gid, alex.ID, desc2, daysAgoISO(days2), 1800, nil, "")
	if err != nil {
		return err
	}
	sc.mcp().oldExpenseID = id1
	sc.mcp().recentExpenseID = id2
	return nil
}

func (sc *scenarioContext) givenUserSettledDaysAgo(userName string, days int) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	members, err := sc.queries.ListGroupMembers(context.Background(), sc.activeGroup)
	if err != nil {
		return err
	}
	var otherID string
	for _, m := range members {
		if m.ID != u.ID {
			otherID = m.ID
			break
		}
	}
	if otherID == "" {
		return fmt.Errorf("no counterparty found in group %q", sc.activeGroup)
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, true, "", "")
	if err != nil {
		return err
	}
	var otherBal int64
	for _, b := range l.Balances {
		if b.UserID == otherID {
			otherBal = b.BalanceMinor
		}
	}
	fromID, toID, amt := otherID, u.ID, -otherBal
	if otherBal > 0 {
		fromID, toID, amt = u.ID, otherID, otherBal
	}
	if amt <= 0 {
		// Step appears before expense seeding (e.g., Long open cycle scenario): defer until pre-settlement expense is seeded.
		sc.mcp().pendingSettlementDays = days
		return nil
	}
	if err := sc.recordSettlementAPI(fromID, toID, amt, "cash", daysAgoISO(days), "mcp_settle"); err != nil {
		return err
	}
	if sc.cpLabels["mcp_settle"][u.ID] == "" {
		return fmt.Errorf("expected settlement checkpoint for %s after settling %d", userName, amt)
	}
	return nil
}

func (sc *scenarioContext) givenOpenAndPreSettlementExpenses(groupName, openDesc string, openDays int, oldDesc string, oldDays int) error {
	gid := sc.groupsByName[groupName]
	alex, err := sc.userByName("Alex")
	if err != nil {
		return err
	}
	settleDays := sc.mcp().pendingSettlementDays
	if settleDays <= 0 {
		return fmt.Errorf("expected pendingSettlementDays > 0 before seeding pre-settlement/open-cycle expenses")
	}
	if oldDays <= settleDays || settleDays <= openDays {
		return fmt.Errorf("expected oldDays (%d) > settleDays (%d) > openDays (%d)", oldDays, settleDays, openDays)
	}
	if _, err := sc.seedDatedExpense(gid, alex.ID, oldDesc, daysAgoISO(oldDays), 2500, nil, ""); err != nil {
		return err
	}
	sc.mcp().pendingSettlementDays = 0
	if err := sc.givenUserSettledDaysAgo("Alex", settleDays); err != nil {
		return err
	}
	if _, err := sc.seedDatedExpense(gid, alex.ID, openDesc, daysAgoISO(openDays), 3000, nil, ""); err != nil {
		return err
	}
	return nil
}

func (sc *scenarioContext) whenMCPSearchExpenses(userName, groupName string) error {
	tok := sc.mcp().tokensByUser[userName]
	gid := sc.groupsByName[groupName]
	_, err := sc.callMCPTool(tok, "search_expenses", map[string]any{"group_id": gid})
	return err
}

func (sc *scenarioContext) thenSearchReturnedWithWindowMeta(title string) error {
	res := sc.mcp().lastTool
	if res.isError {
		return fmt.Errorf("search_expenses failed: %s", res.contentText)
	}
	if !strings.Contains(res.contentText, title) {
		return fmt.Errorf("search_expenses missing %q: %s", title, res.contentText)
	}
	win, _ := res.body["mcp_window"].(map[string]any)
	if inc, _ := win["includes_open_cycle"].(bool); !inc {
		return fmt.Errorf("expected mcp_window.includes_open_cycle=true, got %v", win)
	}
	return nil
}

func (sc *scenarioContext) thenSearchOmitted(title string) error {
	if strings.Contains(sc.mcp().lastTool.contentText, title) {
		return fmt.Errorf("expected %q to be omitted from search_expenses: %s", title, sc.mcp().lastTool.contentText)
	}
	return nil
}

func (sc *scenarioContext) thenSearchReturned(title string) error {
	if sc.mcp().lastTool.isError || !strings.Contains(sc.mcp().lastTool.contentText, title) {
		return fmt.Errorf("expected %q in search_expenses, got %s", title, sc.mcp().lastTool.contentText)
	}
	return nil
}

func (sc *scenarioContext) thenMCPGroupSummaryZeroSum() error {
	res, err := sc.callMCPTool(sc.mcp().lastAccessToken, "get_group_summary", map[string]any{"group_id": sc.activeGroup})
	if err != nil || res.isError {
		return fmt.Errorf("get_group_summary failed: %v %s", err, res.contentText)
	}
	bals, ok := res.body["balances"].([]any)
	if !ok || len(bals) == 0 {
		return fmt.Errorf("expected non-empty balances array in get_group_summary, got %v", res.body)
	}
	var sum int64
	for _, b := range bals {
		bm, ok := b.(map[string]any)
		if !ok {
			return fmt.Errorf("unexpected balance entry %v", b)
		}
		if v, ok := bm["balance_minor"].(float64); ok {
			sum += int64(v)
		} else if v, ok := bm["net_minor"].(float64); ok {
			sum += int64(v)
		} else {
			return fmt.Errorf("balance entry missing numeric balance_minor/net_minor: %v", bm)
		}
	}
	if sum != 0 {
		return fmt.Errorf("group summary balances sum = %d, want 0 (balances=%v)", sum, bals)
	}
	return nil
}

func (sc *scenarioContext) thenOutsideWindowWithDeepLink() error {
	res := sc.mcp().lastTool
	if !res.isError || !strings.Contains(res.contentText, "outside_mcp_window") {
		return fmt.Errorf("expected outside_mcp_window error, got %s", res.contentText)
	}
	if !strings.Contains(res.contentText, "https://ledger.example.com/groups/") {
		return fmt.Errorf("expected PWA deep link in error, got %s", res.contentText)
	}
	return nil
}

func (sc *scenarioContext) whenMCPFiveWritesOutOfWindow(userName, desc string) error {
	tok := sc.mcp().tokensByUser[userName]
	eid := sc.expensesByDesc[desc]
	m := sc.mcp()
	m.toolWindowErrs = make(map[string]mcpToolCallResult)
	calls := []struct {
		name string
		args map[string]any
	}{
		{"update_expenses", map[string]any{"group_id": sc.activeGroup, "updates": []map[string]any{{"expense_id": eid, "payee": "Edited"}}}},
		{"delete_expenses", map[string]any{"group_id": sc.activeGroup, "expense_ids": []string{eid}}},
		{"restore_expenses", map[string]any{"group_id": sc.activeGroup, "expense_ids": []string{eid}}},
		{"add_refunds", map[string]any{"group_id": sc.activeGroup, "refunds": []map[string]any{{"expense_id": eid, "mode": "full", "amount": "20.00", "received_by": userName}}}},
		{"add_comments", map[string]any{"group_id": sc.activeGroup, "comments": []map[string]any{{"expense_id": eid, "body": "too old"}}}},
	}
	for _, c := range calls {
		res, err := sc.callMCPTool(tok, c.name, c.args)
		if err != nil {
			return err
		}
		m.toolWindowErrs[c.name] = res
	}
	return nil
}

func (sc *scenarioContext) thenEachToolOutsideWindow() error {
	wantTools := []string{"update_expenses", "delete_expenses", "restore_expenses", "add_refunds", "add_comments"}
	if len(sc.mcp().toolWindowErrs) != len(wantTools) {
		return fmt.Errorf("expected %d tool results, got %d (%v)", len(wantTools), len(sc.mcp().toolWindowErrs), sc.mcp().toolWindowErrs)
	}
	for _, name := range wantTools {
		res, ok := sc.mcp().toolWindowErrs[name]
		if !ok {
			return fmt.Errorf("missing tool result for %s", name)
		}
		matched := res.body["error"] == "outside_mcp_window"
		if !matched {
			if results, ok := res.body["results"].([]any); ok && len(results) > 0 {
				if first, ok := results[0].(map[string]any); ok {
					matched = first["status"] == "outside_mcp_window" || first["error"] == "outside_mcp_window"
				}
			}
		}
		if !matched {
			return fmt.Errorf("tool %s did not return structured outside_mcp_window: %s", name, res.contentText)
		}
	}
	// Verify DB state was completely untouched.
	eid := sc.mcp().oldExpenseID
	var payee string
	var deletedAt sql.NullString
	if err := sc.sqlDB.QueryRowContext(context.Background(), `SELECT payee, deleted_at FROM expenses WHERE id = ?`, eid).Scan(&payee, &deletedAt); err != nil {
		return err
	}
	if payee != "Old Rent" || (deletedAt.Valid && deletedAt.String != "") {
		return fmt.Errorf("out-of-window expense mutated: payee=%q deleted_at=%v", payee, deletedAt)
	}
	var refundCount, commentCount int
	if err := sc.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM refunds WHERE expense_id = ?`, eid).Scan(&refundCount); err != nil {
		return err
	}
	if err := sc.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM expense_comments WHERE expense_id = ?`, eid).Scan(&commentCount); err != nil {
		return err
	}
	if refundCount != 0 || commentCount != 0 {
		return fmt.Errorf("out-of-window writes leaked: refunds=%d comments=%d", refundCount, commentCount)
	}
	return nil
}

func (sc *scenarioContext) givenUnsettledExpenseDaysAgo(groupName, desc string, days int) error {
	gid := sc.groupsByName[groupName]
	alex, _ := sc.userByName("Alex")
	_, err := sc.seedDatedExpense(gid, alex.ID, desc, daysAgoISO(days), 50000, nil, "")
	return err
}

func (sc *scenarioContext) givenSettledExpenseDaysAgoTagged(groupName, desc string, days int, tag string) error {
	gid := sc.groupsByName[groupName]
	alex, _ := sc.userByName("Alex")
	dateISO := daysAgoISO(days)
	sc.mcp().lastExpenseMonth = dateISO[:7]
	sc.mcp().lastExpenseTitle = desc
	_, err := sc.seedDatedExpense(gid, alex.ID, desc, dateISO, 4000, []string{tag}, "")
	return err
}

func (sc *scenarioContext) whenMCPMonthlySpendingForExpense(userName, _ string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "get_monthly_spending", map[string]any{
		"group_id": sc.activeGroup,
		"month":    sc.mcp().lastExpenseMonth,
	})
	return err
}

func (sc *scenarioContext) thenMonthlySpendingAggregatedNoPII(tag string) error {
	res := sc.mcp().lastTool
	if res.isError {
		return fmt.Errorf("get_monthly_spending failed: %s", res.contentText)
	}
	if !strings.Contains(res.contentText, tag) {
		return fmt.Errorf("expected tag %q in monthly spending: %s", tag, res.contentText)
	}
	if strings.Contains(res.contentText, sc.mcp().lastExpenseTitle) {
		return fmt.Errorf("monthly spending leaked expense title %q", sc.mcp().lastExpenseTitle)
	}
	return nil
}

func (sc *scenarioContext) thenSearchSameMonthOmits(title string) error {
	ym := sc.mcp().lastExpenseMonth
	monthStart, err := time.Parse("2006-01", ym)
	if err != nil {
		return fmt.Errorf("parse month %q: %w", ym, err)
	}
	lastDay := monthStart.AddDate(0, 1, -1).Format("2006-01-02")
	_, err = sc.callMCPTool(sc.mcp().lastAccessToken, "search_expenses", map[string]any{
		"group_id":  sc.activeGroup,
		"date_from": ym + "-01",
		"date_to":   lastDay,
	})
	if err != nil {
		return err
	}
	return sc.thenSearchOmitted(title)
}
