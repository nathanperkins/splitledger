package bdd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
)

func registerItemsPersonalSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	// 01_expenses_and_splits.feature
	ctx.Step(`^"([^"]*)" creates an itemized expense "([^"]*)" paid by "([^"]*)" with tax "([^"]*)", tip "([^"]*)", and allocation items:$`, sc.whenCreateItemizedAllocationExpense)
	ctx.Step(`^the expense total is "([^"]*)" with splits:$`, sc.thenExpenseTotalWithSplits)
	ctx.Step(`^"([^"]*)" net balances sum strictly to "([^"]*)"$`, sc.thenGroupNetBalancesSumTo)
	ctx.Step(`^"([^"]*)" attempts an itemized expense with a negative "([^"]*)" item "([^"]*)"$`, sc.whenAttemptNegativeItemizedItem)
	ctx.Step(`^"([^"]*)" attempts an itemized expense with a "proportional" item assigned to "([^"]*)"$`, sc.whenAttemptProportionalItemAssigned)
	ctx.Step(`^"([^"]*)" attempts an itemized expense with a negative "proportional" item carrying explicit category "([^"]*)"$`, sc.whenAttemptNegativeProportionalWithCategory)
	ctx.Step(`^"([^"]*)" attempts an itemized expense with only a "proportional" item and no positive assigned subtotal$`, sc.whenAttemptProportionalOnlyItemized)
	ctx.Step(`^"([^"]*)" creates a personal expense "([^"]*)" for "([^"]*)" paid by "([^"]*)" with tax "([^"]*)" and unassigned stored items:$`, sc.whenCreatePersonalExpenseWithItems)
	ctx.Step(`^"([^"]*)" has split_mode "([^"]*)" and 100% owed by "([^"]*)"$`, sc.thenExpenseSplitModeFullOwedBy)
	ctx.Step(`^"([^"]*)" attempts a personal expense with an assigned line item$`, sc.whenAttemptPersonalWithAssignedItem)
	ctx.Step(`^"([^"]*)" attempts to set "([^"]*)" default split mode to "([^"]*)"$`, sc.whenAttemptSetDefaultSplitMode)
	ctx.Step(`^"([^"]*)" attempts to add custom category "([^"]*)" without an emoji icon$`, sc.whenAttemptAddCategoryWithoutIcon)
	ctx.Step(`^"([^"]*)" adds custom category "([^"]*)" with icon "([^"]*)" to "([^"]*)"$`, sc.whenAddCategoryWithIcon)
	ctx.Step(`^"([^"]*)" adds an equal expense "([^"]*)" for "([^"]*)" in category "([^"]*)" with tax "([^"]*)" and categorized items:$`, sc.whenAddEqualExpenseWithCategorizedItems)
	ctx.Step(`^"([^"]*)" has category_breakdown:$`, sc.thenExpenseCategoryBreakdown)
	ctx.Step(`^"([^"]*)" adds an equal expense "([^"]*)" for "([^"]*)" with tax "([^"]*)" and unassigned items:$`, sc.whenAddEqualExpenseWithUnassignedItems)
	ctx.Step(`^"([^"]*)" edits "([^"]*)" items to "([^"]*)" "([^"]*)" and "([^"]*)" "([^"]*)" with tax "([^"]*)" and tip "([^"]*)" and total "([^"]*)"$`, sc.whenEditExpenseItemsTaxTotal)
	ctx.Step(`^the latest "edited" activity log for "([^"]*)" includes items, tax_minor, and tip_minor diffs$`, sc.thenLatestEditedLogHasItemDiffs)
	ctx.Step(`^"([^"]*)" re-submits an identical no-op edit for "([^"]*)"$`, sc.whenResubmitNoOpEdit)
	ctx.Step(`^no new activity log entry is created for "([^"]*)"$`, sc.thenNoNewActivityLogForExpense)

	// 02_settlement_lines_and_edits.feature
	ctx.Step(`^"([^"]*)" adds a personal expense "([^"]*)" for "([^"]*)" paid by "([^"]*)"$`, sc.givenAddPersonalExpense)
	ctx.Step(`^"([^"]*)" below checkpoint "([^"]*)" has split_mode "([^"]*)" and net impact "([^"]*)"$`, sc.thenSettledItemSplitModeAndNet)
	ctx.Step(`^"([^"]*)" changes settled "([^"]*)" split mode to "([^"]*)"$`, sc.whenChangeSettledSplitMode)
	ctx.Step(`^above checkpoint "([^"]*)", an adjustment card exists for "([^"]*)" and "([^"]*)" owes "([^"]*)" "([^"]*)"$`, sc.thenAdjustmentExistsAndOwes)
	ctx.Step(`^"([^"]*)" changes settled "([^"]*)" split mode back to "([^"]*)"$`, sc.whenChangeSettledSplitMode)
	ctx.Step(`^zero open adjustment cards exist for "([^"]*)" and balances are "([^"]*)"$`, sc.thenZeroAdjustmentsForExpenseAndBalances)
	ctx.Step(`^"([^"]*)" fetches settlement details for checkpoint "([^"]*)"$`, sc.whenFetchSettlementDetails)
	ctx.Step(`^the settlement detail reports total_payment_minor (\d+), net_settled_minor (\d+), and includes "([^"]*)"$`, sc.thenSettlementDetailMatches)
	ctx.Step(`^"([^"]*)" attempts to fetch "([^"]*)"'s checkpoint "([^"]*)" details$`, sc.whenOtherUserFetchesCheckpointDetails)
	ctx.Step(`^the request is rejected with status 403 Forbidden$`, sc.thenRejectedWith403)
	ctx.Step(`^"([^"]*)" bulk-updates "([^"]*)" and "([^"]*)" to category "([^"]*)" with tags "([^"]*)"$`, sc.whenBulkUpdateTwoExpenses)
	ctx.Step(`^the bulk update reports updated_count (\d+)$`, sc.thenBulkUpdateCount)
	ctx.Step(`^both "([^"]*)" and "([^"]*)" have category "([^"]*)" and tag "([^"]*)"$`, sc.thenBothExpensesHaveCategoryAndTag)
	ctx.Step(`^zero open adjustment cards exist and "([^"]*)" still owes "([^"]*)" "([^"]*)"$`, sc.thenZeroOpenAdjustmentsAndOwes)
}

func (sc *scenarioContext) parseOptionalSignedMinor(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "$") && !strings.HasPrefix(s, "-$") {
		if strings.HasPrefix(s, "-") {
			s = "-$" + strings.TrimPrefix(s, "-")
		} else {
			s = "$" + s
		}
	}
	return parseDollarMinor(s)
}

func (sc *scenarioContext) whenCreateItemizedAllocationExpense(actorName, desc, payerName, taxStr, tipStr string, tbl *godog.Table) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	payer, err := sc.userByName(payerName)
	if err != nil {
		return err
	}
	tax, err := parseDollarMinor(taxStr)
	if err != nil {
		return err
	}
	tip, err := parseDollarMinor(tipStr)
	if err != nil {
		return err
	}
	items := make([]map[string]any, 0, len(tbl.Rows)-1)
	var total int64 = tax + tip
	for _, row := range tbl.Rows[1:] {
		name := strings.TrimSpace(row.Cells[0].Value)
		amt, err := sc.parseOptionalSignedMinor(row.Cells[1].Value)
		if err != nil {
			return err
		}
		mode := strings.TrimSpace(row.Cells[2].Value)
		assignedRaw := strings.TrimSpace(row.Cells[3].Value)
		cat := strings.TrimSpace(row.Cells[4].Value)
		assignedIDs := []string{}
		if assignedRaw != "" {
			for _, part := range strings.Split(assignedRaw, ",") {
				u, err := sc.userByName(strings.TrimSpace(part))
				if err != nil {
					return err
				}
				assignedIDs = append(assignedIDs, u.ID)
			}
		}
		item := map[string]any{
			"name":              name,
			"amount_minor":      amt,
			"quantity":          1,
			"allocation_mode":   mode,
			"assigned_user_ids": assignedIDs,
		}
		if cat != "" {
			item["category"] = cat
		}
		items = append(items, item)
		total += amt
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    "2026-12-20",
		"amount_minor":    total,
		"paid_by_user_id": payer.ID,
		"split_mode":      "itemized",
		"tax_minor":       tax,
		"tip_minor":       tip,
		"items":           items,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create itemized allocation expense %q failed (%d): %s", desc, code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[desc] = detail.ID
	return nil
}

func (sc *scenarioContext) thenExpenseTotalWithSplits(totalStr string, tbl *godog.Table) error {
	if sc.lastExpense == nil {
		return fmt.Errorf("no last expense recorded")
	}
	wantTotal, err := parseDollarMinor(totalStr)
	if err != nil {
		return err
	}
	if sc.lastExpense.AmountMinor != wantTotal {
		return fmt.Errorf("expected total %d, got %d", wantTotal, sc.lastExpense.AmountMinor)
	}
	got := make(map[string]int64, len(sc.lastExpense.Splits))
	for _, sp := range sc.lastExpense.Splits {
		got[sp.UserID] = sp.OwedMinor
	}
	for _, row := range tbl.Rows[1:] {
		u, err := sc.userByName(row.Cells[0].Value)
		if err != nil {
			return err
		}
		want, err := parseDollarMinor(row.Cells[1].Value)
		if err != nil {
			return err
		}
		if got[u.ID] != want {
			return fmt.Errorf("expected %s owed %d, got %d", row.Cells[0].Value, want, got[u.ID])
		}
	}
	return nil
}

func (sc *scenarioContext) thenGroupNetBalancesSumTo(groupName, wantStr string) error {
	gid, ok := sc.groupsByName[groupName]
	if !ok {
		gid = sc.activeGroup
	}
	want, err := parseDollarMinor(wantStr)
	if err != nil {
		return err
	}
	ledgerResp, err := sc.getLedger(gid, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	var sum int64
	for _, mb := range ledgerResp.Balances {
		sum += mb.BalanceMinor
	}
	if sum != want {
		return fmt.Errorf("expected net balance sum %d in %q, got %d", want, groupName, sum)
	}
	return nil
}

func (sc *scenarioContext) whenAttemptNegativeItemizedItem(actorName, mode, amtStr string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := sc.parseOptionalSignedMinor(amtStr)
	if err != nil {
		return err
	}
	code, body, _, err := sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     "Bad Negative Item",
		"expense_date":    "2026-12-20",
		"amount_minor":    2000 + amt,
		"paid_by_user_id": actor.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Base", "amount_minor": 2000, "quantity": 1, "allocation_mode": "assigned", "assigned_user_ids": []string{actor.ID}},
			{"name": "Bad", "amount_minor": amt, "quantity": 1, "allocation_mode": mode, "assigned_user_ids": []string{actor.ID}},
		},
	}, actor.ID)
	if err != nil {
		return err
	}
	sc.lastStatus, sc.lastBody = code, body
	return nil
}

func (sc *scenarioContext) whenAttemptProportionalItemAssigned(actorName, assigneeName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	assignee, err := sc.userByName(assigneeName)
	if err != nil {
		return err
	}
	code, body, _, err := sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     "Bad Prop Assigned",
		"expense_date":    "2026-12-20",
		"amount_minor":    2500,
		"paid_by_user_id": actor.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Base", "amount_minor": 2000, "quantity": 1, "allocation_mode": "assigned", "assigned_user_ids": []string{actor.ID}},
			{"name": "Fee", "amount_minor": 500, "quantity": 1, "allocation_mode": "proportional", "assigned_user_ids": []string{assignee.ID}},
		},
	}, actor.ID)
	if err != nil {
		return err
	}
	sc.lastStatus, sc.lastBody = code, body
	return nil
}

func (sc *scenarioContext) whenAttemptNegativeProportionalWithCategory(actorName, category string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	code, body, _, err := sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     "Bad Neg Cat",
		"expense_date":    "2026-12-20",
		"amount_minor":    1500,
		"paid_by_user_id": actor.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Base", "amount_minor": 2000, "quantity": 1, "allocation_mode": "assigned", "assigned_user_ids": []string{actor.ID}},
			{"name": "Coupon", "amount_minor": -500, "quantity": 1, "allocation_mode": "proportional", "assigned_user_ids": []string{}, "category": category},
		},
	}, actor.ID)
	if err != nil {
		return err
	}
	sc.lastStatus, sc.lastBody = code, body
	return nil
}

func (sc *scenarioContext) whenAttemptProportionalOnlyItemized(actorName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	code, body, _, err := sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     "Prop Only",
		"expense_date":    "2026-12-20",
		"amount_minor":    500,
		"paid_by_user_id": actor.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Shipping", "amount_minor": 500, "quantity": 1, "allocation_mode": "proportional", "assigned_user_ids": []string{}},
		},
	}, actor.ID)
	if err != nil {
		return err
	}
	sc.lastStatus, sc.lastBody = code, body
	return nil
}

func (sc *scenarioContext) whenCreatePersonalExpenseWithItems(actorName, desc, amtStr, payerName, taxStr string, tbl *godog.Table) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	payer, err := sc.userByName(payerName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	tax, err := parseDollarMinor(taxStr)
	if err != nil {
		return err
	}
	items := make([]map[string]any, 0, len(tbl.Rows)-1)
	for _, row := range tbl.Rows[1:] {
		price, err := sc.parseOptionalSignedMinor(row.Cells[1].Value)
		if err != nil {
			return err
		}
		items = append(items, map[string]any{
			"name":              strings.TrimSpace(row.Cells[0].Value),
			"amount_minor":      price,
			"quantity":          1,
			"allocation_mode":   strings.TrimSpace(row.Cells[2].Value),
			"assigned_user_ids": []string{},
		})
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    "2026-12-20",
		"amount_minor":    amt,
		"paid_by_user_id": payer.ID,
		"split_mode":      "personal",
		"tax_minor":       tax,
		"items":           items,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create personal expense %q failed (%d): %s", desc, code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[desc] = detail.ID
	return nil
}

func (sc *scenarioContext) thenExpenseSplitModeFullOwedBy(desc, mode, payerName string) error {
	expID, ok := sc.expensesByDesc[desc]
	if !ok {
		return fmt.Errorf("unknown expense %q", desc)
	}
	payer, err := sc.userByName(payerName)
	if err != nil {
		return err
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), nil, sc.activeUserID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get expense %q failed (%d): %s %v", desc, code, string(body), err)
	}
	if detail.SplitMode != mode {
		return fmt.Errorf("expected split_mode %q, got %q", mode, detail.SplitMode)
	}
	if len(detail.Splits) != 1 || detail.Splits[0].UserID != payer.ID || detail.Splits[0].OwedMinor != detail.AmountMinor {
		return fmt.Errorf("expected 100%% (%d) owed by %s, got %+v", detail.AmountMinor, payerName, detail.Splits)
	}
	return nil
}

func (sc *scenarioContext) thenNamedGroupBalancesAllZero(groupName, wantStr string) error {
	gid, ok := sc.groupsByName[groupName]
	if !ok {
		gid = sc.activeGroup
	}
	want, err := parseDollarMinor(wantStr)
	if err != nil {
		return err
	}
	ledgerResp, err := sc.getLedger(gid, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	for _, mb := range ledgerResp.Balances {
		if mb.BalanceMinor != want {
			return fmt.Errorf("expected member %s net %d, got %d", mb.Name, want, mb.BalanceMinor)
		}
	}
	return nil
}

func (sc *scenarioContext) whenAttemptPersonalWithAssignedItem(actorName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	code, body, _, err := sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     "Bad Personal Assigned",
		"expense_date":    "2026-12-20",
		"amount_minor":    1000,
		"paid_by_user_id": actor.ID,
		"split_mode":      "personal",
		"items": []map[string]any{
			{"name": "Book", "amount_minor": 1000, "quantity": 1, "assigned_user_ids": []string{actor.ID}},
		},
	}, actor.ID)
	if err != nil {
		return err
	}
	sc.lastStatus, sc.lastBody = code, body
	return nil
}

func (sc *scenarioContext) whenAttemptSetDefaultSplitMode(actorName, groupName, mode string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	gid, ok := sc.groupsByName[groupName]
	if !ok {
		gid = sc.activeGroup
	}
	code, body, _, err := sc.do(http.MethodPatch, fmt.Sprintf("/api/groups/%s/default-split", gid), map[string]any{
		"default_split_mode":   mode,
		"default_split_config": map[string]any{},
	}, actor.ID)
	if err != nil {
		return err
	}
	sc.lastStatus, sc.lastBody = code, body
	return nil
}

func (sc *scenarioContext) whenAttemptAddCategoryWithoutIcon(actorName, catName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	var group api.GroupDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s", sc.activeGroup), nil, actor.ID, &group)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get group failed (%d): %s %v", code, string(body), err)
	}
	cats := append(append([]string{}, group.Categories...), catName)
	code, body, _, err = sc.do(http.MethodPatch, fmt.Sprintf("/api/groups/%s", sc.activeGroup), map[string]any{
		"categories": cats,
	}, actor.ID)
	if err != nil {
		return err
	}
	sc.lastStatus, sc.lastBody = code, body
	return nil
}

func (sc *scenarioContext) whenAddCategoryWithIcon(actorName, catName, icon, groupName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	gid, ok := sc.groupsByName[groupName]
	if !ok {
		gid = sc.activeGroup
	}
	var group api.GroupDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s", gid), nil, actor.ID, &group)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get group failed (%d): %s %v", code, string(body), err)
	}
	cats := append(append([]string{}, group.Categories...), catName)
	icons := make(map[string]string, len(group.CategoryIcons)+1)
	for k, v := range group.CategoryIcons {
		icons[k] = v
	}
	icons[catName] = icon
	code, body, _, err = sc.do(http.MethodPatch, fmt.Sprintf("/api/groups/%s", gid), map[string]any{
		"categories":     cats,
		"category_icons": icons,
	}, actor.ID)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("add category %q with icon failed (%d): %s", catName, code, string(body))
	}
	return nil
}

func (sc *scenarioContext) whenAddEqualExpenseWithCategorizedItems(actorName, desc, amtStr, category, taxStr string, tbl *godog.Table) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	tax, err := parseDollarMinor(taxStr)
	if err != nil {
		return err
	}
	items := make([]map[string]any, 0, len(tbl.Rows)-1)
	for _, row := range tbl.Rows[1:] {
		price, err := sc.parseOptionalSignedMinor(row.Cells[1].Value)
		if err != nil {
			return err
		}
		item := map[string]any{
			"name":              strings.TrimSpace(row.Cells[0].Value),
			"amount_minor":      price,
			"quantity":          1,
			"assigned_user_ids": []string{},
		}
		if cat := strings.TrimSpace(row.Cells[2].Value); cat != "" {
			item["category"] = cat
		}
		items = append(items, item)
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    "2026-12-20",
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
		"category":        category,
		"split_mode":      "equal",
		"participants":    sc.allActiveGroupUserIDs(),
		"tax_minor":       tax,
		"items":           items,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create categorized expense %q failed (%d): %s", desc, code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[desc] = detail.ID
	return nil
}

func (sc *scenarioContext) thenExpenseCategoryBreakdown(desc string, tbl *godog.Table) error {
	expID, ok := sc.expensesByDesc[desc]
	if !ok {
		return fmt.Errorf("unknown expense %q", desc)
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), nil, sc.activeUserID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get expense %q failed (%d): %s %v", desc, code, string(body), err)
	}
	got := make(map[string]int64, len(detail.CategoryBreakdown))
	for _, s := range detail.CategoryBreakdown {
		got[s.Category] = s.AmountMinor
	}
	for _, row := range tbl.Rows[1:] {
		cat := strings.TrimSpace(row.Cells[0].Value)
		want, err := parseDollarMinor(row.Cells[1].Value)
		if err != nil {
			return err
		}
		if got[cat] != want {
			return fmt.Errorf("category_breakdown[%s]: expected %d, got %d (full: %+v)", cat, want, got[cat], detail.CategoryBreakdown)
		}
	}
	return nil
}

func (sc *scenarioContext) whenAddEqualExpenseWithUnassignedItems(actorName, desc, amtStr, taxStr string, tbl *godog.Table) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	tax, err := parseDollarMinor(taxStr)
	if err != nil {
		return err
	}
	items := make([]map[string]any, 0, len(tbl.Rows)-1)
	for _, row := range tbl.Rows[1:] {
		price, err := sc.parseOptionalSignedMinor(row.Cells[1].Value)
		if err != nil {
			return err
		}
		items = append(items, map[string]any{
			"name":              strings.TrimSpace(row.Cells[0].Value),
			"amount_minor":      price,
			"quantity":          1,
			"assigned_user_ids": []string{},
		})
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    "2026-12-20",
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
		"split_mode":      "equal",
		"participants":    sc.allActiveGroupUserIDs(),
		"tax_minor":       tax,
		"items":           items,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create expense %q with unassigned items failed (%d): %s", desc, code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[desc] = detail.ID
	return nil
}

func (sc *scenarioContext) whenEditExpenseItemsTaxTotal(actorName, desc, item1Name, item1AmtStr, item2Name, item2AmtStr, taxStr, tipStr, totalStr string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[desc]
	a1, err := parseDollarMinor(item1AmtStr)
	if err != nil {
		return err
	}
	a2, err := parseDollarMinor(item2AmtStr)
	if err != nil {
		return err
	}
	tax, err := parseDollarMinor(taxStr)
	if err != nil {
		return err
	}
	tip, err := parseDollarMinor(tipStr)
	if err != nil {
		return err
	}
	total, err := parseDollarMinor(totalStr)
	if err != nil {
		return err
	}
	items := []map[string]any{
		{"name": item1Name, "amount_minor": a1, "quantity": 1, "assigned_user_ids": []string{}},
		{"name": item2Name, "amount_minor": a2, "quantity": 1, "assigned_user_ids": []string{}},
	}
	sc.lastStoredItems = items
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), map[string]any{
		"amount_minor": total,
		"tax_minor":    tax,
		"tip_minor":    tip,
		"items":        items,
	}, actor.ID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("edit expense items failed (%d): %s %v", code, string(body), err)
	}
	sc.lastExpense = &detail
	return nil
}

func (sc *scenarioContext) thenLatestEditedLogHasItemDiffs(desc string) error {
	expID := sc.expensesByDesc[desc]
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), nil, sc.activeUserID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get expense %q failed (%d): %s %v", desc, code, string(body), err)
	}
	for i := len(detail.History) - 1; i >= 0; i-- {
		h := detail.History[i]
		if h.Event != "edited" {
			continue
		}
		var before, after map[string]any
		if err := json.Unmarshal([]byte(h.BeforeJSON), &before); err != nil {
			return fmt.Errorf("parse before_json: %w", err)
		}
		if err := json.Unmarshal([]byte(h.AfterJSON), &after); err != nil {
			return fmt.Errorf("parse after_json: %w", err)
		}
		for _, k := range []string{"items", "tax_minor"} {
			if _, ok := before[k]; !ok {
				return fmt.Errorf("before_json missing %q: %s", k, h.BeforeJSON)
			}
			if _, ok := after[k]; !ok {
				return fmt.Errorf("after_json missing %q: %s", k, h.AfterJSON)
			}
		}
		if _, ok := after["tip_minor"]; !ok {
			return fmt.Errorf("after_json missing \"tip_minor\": %s", h.AfterJSON)
		}
		sc.lastActivityBeforeID = h.ID
		return nil
	}
	return fmt.Errorf("no edited history entry found for %q", desc)
}

func (sc *scenarioContext) whenResubmitNoOpEdit(actorName, desc string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[desc]
	var cur api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), nil, actor.ID, &cur)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get expense failed (%d): %s %v", code, string(body), err)
	}
	items := make([]map[string]any, 0, len(cur.Items))
	for _, it := range cur.Items {
		items = append(items, map[string]any{
			"id":                it.ID,
			"name":              it.Name,
			"amount_minor":      it.AmountMinor,
			"quantity":          it.Quantity,
			"allocation_mode":   it.AllocationMode,
			"assigned_user_ids": it.AssignedUserIDs,
			"category":          it.Category,
		})
	}
	code, body, _, err = sc.do(http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), map[string]any{
		"amount_minor": cur.AmountMinor,
		"tax_minor":    cur.TaxMinor,
		"tip_minor":    cur.TipMinor,
		"items":        items,
	}, actor.ID)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("no-op PATCH failed (%d): %s %v", code, string(body), err)
	}
	return nil
}

func (sc *scenarioContext) thenNoNewActivityLogForExpense(desc string) error {
	expID := sc.expensesByDesc[desc]
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), nil, sc.activeUserID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get expense %q failed (%d): %s %v", desc, code, string(body), err)
	}
	if len(detail.History) == 0 {
		return fmt.Errorf("expected history entries for %q", desc)
	}
	last := detail.History[len(detail.History)-1]
	if last.ID != sc.lastActivityBeforeID {
		return fmt.Errorf("expected no new activity log entry (last=%s), got new entry %s (%s)", sc.lastActivityBeforeID, last.ID, last.Summary)
	}
	return nil
}

// 02_settlement_lines_and_edits.feature steps

func (sc *scenarioContext) givenAddPersonalExpense(actorName, desc, amtStr, payerName string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	payer, err := sc.userByName(payerName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    "2026-12-10",
		"amount_minor":    amt,
		"paid_by_user_id": payer.ID,
		"split_mode":      "personal",
	}, actor.ID, &detail)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("create personal expense %q failed (%d): %s %v", desc, code, string(body), err)
	}
	sc.expensesByDesc[desc] = detail.ID
	return nil
}

func (sc *scenarioContext) thenSettledItemSplitModeAndNet(desc, cpLabel, mode, netStr string) error {
	wantNet, err := parseDollarMinor(netStr)
	if err != nil {
		return err
	}
	cpMap, ok := sc.cpLabels[cpLabel]
	if !ok {
		return fmt.Errorf("unknown checkpoint %q", cpLabel)
	}
	cpID := cpMap[sc.activeUserID]
	var detail api.SettlementCheckpointDetailResponse
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", sc.activeGroup, cpID), nil, sc.activeUserID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get checkpoint detail failed (%d): %s %v", code, string(body), err)
	}
	for _, e := range detail.Expenses {
		if e.Description == desc || e.Payee == desc {
			var expDetail api.ExpenseDetailDTO
			ecode, ebody, eerr := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, e.ExpenseID), nil, sc.activeUserID, &expDetail)
			if eerr != nil || ecode != http.StatusOK {
				return fmt.Errorf("get expense %q failed (%d): %s %v", desc, ecode, string(ebody), eerr)
			}
			if expDetail.SplitMode != mode {
				return fmt.Errorf("expected settled %q split_mode %q, got %q", desc, mode, expDetail.SplitMode)
			}
			if e.UserNetMinor != wantNet {
				return fmt.Errorf("expected settled %q user_net_minor %d, got %d", desc, wantNet, e.UserNetMinor)
			}
			return nil
		}
	}
	return fmt.Errorf("settled expense %q not found in checkpoint %q", desc, cpLabel)
}

func (sc *scenarioContext) whenChangeSettledSplitMode(actorName, desc, mode string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[desc]
	payload := map[string]any{"split_mode": mode}
	if mode == "equal" {
		payload["participants"] = sc.allActiveGroupUserIDs()
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), payload, actor.ID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("change split mode of %q to %q failed (%d): %s %v", desc, mode, code, string(body), err)
	}
	sc.lastExpense = &detail
	return nil
}

func (sc *scenarioContext) thenAdjustmentExistsAndOwes(cpLabel, desc, debtorName, creditorName, amtStr string) error {
	_ = cpLabel
	expID := sc.expensesByDesc[desc]
	ledgerResp, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	found := false
	for _, adj := range ledgerResp.OpenAdjustments {
		if adj.ExpenseID == expID {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("expected open adjustment for %q, got %+v", desc, ledgerResp.OpenAdjustments)
	}
	return sc.thenUserOwesUserStrict(debtorName, creditorName, amtStr)
}

func (sc *scenarioContext) thenZeroAdjustmentsForExpenseAndBalances(desc, wantStr string) error {
	expID := sc.expensesByDesc[desc]
	ledgerResp, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	for _, adj := range ledgerResp.OpenAdjustments {
		if adj.ExpenseID == expID {
			return fmt.Errorf("expected zero open adjustments for %q, got %+v", desc, adj)
		}
	}
	return sc.thenAllBalancesEqualValue(wantStr)
}

func (sc *scenarioContext) whenFetchSettlementDetails(actorName, cpLabel string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	cpMap, ok := sc.cpLabels[cpLabel]
	if !ok {
		return fmt.Errorf("unknown checkpoint %q", cpLabel)
	}
	cpID := cpMap[actor.ID]
	var detail api.SettlementCheckpointDetailResponse
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", sc.activeGroup, cpID), nil, actor.ID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("fetch settlement details failed (%d): %s %v", code, string(body), err)
	}
	sc.lastSettlementDetail = &detail
	return nil
}

func (sc *scenarioContext) thenSettlementDetailMatches(totalPay, netSettled int64, expDesc string) error {
	if sc.lastSettlementDetail == nil {
		return fmt.Errorf("no settlement detail loaded")
	}
	if sc.lastSettlementDetail.TotalPaymentMinor != totalPay {
		return fmt.Errorf("expected total_payment_minor %d, got %d", totalPay, sc.lastSettlementDetail.TotalPaymentMinor)
	}
	if sc.lastSettlementDetail.NetSettledMinor != netSettled && sc.lastSettlementDetail.NetSettledMinor != -netSettled {
		return fmt.Errorf("expected |net_settled_minor| %d, got %d", netSettled, sc.lastSettlementDetail.NetSettledMinor)
	}
	for _, e := range sc.lastSettlementDetail.Expenses {
		if e.Description == expDesc || e.Payee == expDesc {
			return nil
		}
	}
	return fmt.Errorf("expected settled expense %q in settlement details", expDesc)
}

func (sc *scenarioContext) whenOtherUserFetchesCheckpointDetails(callerName, ownerName, cpLabel string) error {
	caller, err := sc.userByName(callerName)
	if err != nil {
		return err
	}
	owner, err := sc.userByName(ownerName)
	if err != nil {
		return err
	}
	cpID := sc.cpLabels[cpLabel][owner.ID]
	code, body, _, err := sc.do(http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", sc.activeGroup, cpID), nil, caller.ID)
	if err != nil {
		return err
	}
	sc.lastStatus, sc.lastBody = code, body
	return nil
}

func (sc *scenarioContext) whenBulkUpdateTwoExpenses(actorName, desc1, desc2, category, tagsCSV string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	ids := []string{sc.expensesByDesc[desc1], sc.expensesByDesc[desc2]}
	tags := strings.Split(tagsCSV, ",")
	var out struct {
		UpdatedCount int      `json:"updated_count"`
		UpdatedIDs   []string `json:"updated_ids"`
	}
	code, body, err := sc.doJSON(http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/bulk", sc.activeGroup), map[string]any{
		"expense_ids": ids,
		"category":    category,
		"tags_add":    tags,
	}, actor.ID, &out)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("bulk update failed (%d): %s %v", code, string(body), err)
	}
	sc.lastBulkUpdatedCount = out.UpdatedCount
	sc.lastBulkExpenseIDs = out.UpdatedIDs
	return nil
}

func (sc *scenarioContext) thenBulkUpdateCount(want int) error {
	if sc.lastBulkUpdatedCount != want {
		return fmt.Errorf("expected updated_count %d, got %d", want, sc.lastBulkUpdatedCount)
	}
	return nil
}

func (sc *scenarioContext) thenBothExpensesHaveCategoryAndTag(desc1, desc2, category, tag string) error {
	for _, desc := range []string{desc1, desc2} {
		expID := sc.expensesByDesc[desc]
		var detail api.ExpenseDetailDTO
		code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), nil, sc.activeUserID, &detail)
		if err != nil || code != http.StatusOK {
			return fmt.Errorf("get %q failed (%d): %s %v", desc, code, string(body), err)
		}
		if detail.Category != category {
			return fmt.Errorf("expected %q category %q, got %q", desc, category, detail.Category)
		}
		hasTag := false
		for _, t := range detail.Tags {
			if t == tag {
				hasTag = true
				break
			}
		}
		if !hasTag {
			return fmt.Errorf("expected %q to include tag %q, got %v", desc, tag, detail.Tags)
		}
	}
	return nil
}

func (sc *scenarioContext) thenZeroOpenAdjustmentsAndOwes(debtorName, creditorName, amtStr string) error {
	ledgerResp, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if len(ledgerResp.OpenAdjustments) != 0 {
		return fmt.Errorf("expected 0 open adjustments, got %d", len(ledgerResp.OpenAdjustments))
	}
	return sc.thenUserOwesUserStrict(debtorName, creditorName, amtStr)
}
