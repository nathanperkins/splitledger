package bdd_test

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
)

func registerCategorySteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	ctx.Step(`^"([^"]*)" adds custom category "([^"]*)" to "([^"]*)"$`, sc.whenUserAddsCustomCategory)
	ctx.Step(`^"([^"]*)" removes custom category "([^"]*)" from "([^"]*)"$`, sc.whenUserRemovesCustomCategory)
	ctx.Step(`^"([^"]*)" adds an expense "([^"]*)" for "([^"]*)" in category "([^"]*)" tagged "([^"]*)" split equally$`, sc.whenUserAddsExpenseWithCategoryAndTags)
	ctx.Step(`^"([^"]*)" adds an expense "([^"]*)" for "([^"]*)" with automatic category split equally$`, sc.whenUserAddsExpenseWithAutoCategory)
	ctx.Step(`^"([^"]*)" has category "([^"]*)"$`, sc.thenExpenseHasCategory)
	ctx.Step(`^"([^"]*)" still has category "([^"]*)"$`, sc.thenExpenseHasCategory)
	ctx.Step(`^"([^"]*)" filters the ledger by category "([^"]*)"$`, sc.whenUserFiltersLedgerByCategory)
	ctx.Step(`^"([^"]*)" adds "([^"]*)" expense of "([^"]*)" in category "([^"]*)" tagged "([^"]*)" in "([^"]*)"$`, sc.givenAddCategorizedExpenseInMonth)
	ctx.Step(`^the category breakdown reports:$`, sc.thenCategoryBreakdownReportsTable)
	ctx.Step(`^"([^"]*)" filters "([^"]*)" spending by category "([^"]*)"$`, sc.whenUserFiltersSpendingByCategory)
	ctx.Step(`^the filtered spending Net Spend is "([^"]*)" with available categories "([^"]*)" and available tags "([^"]*)"$`, sc.thenFilteredSpendingMatches)
}

func (sc *scenarioContext) resolveGroupID(groupName string) string {
	if gid, ok := sc.groupsByName[groupName]; ok {
		return gid
	}
	return sc.activeGroup
}

func (sc *scenarioContext) whenUserAddsCustomCategory(actorName, category, groupName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	gid := sc.resolveGroupID(groupName)
	var detail api.GroupDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s", gid), nil, actor.ID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("GET group failed (%d, %v): %s", code, err, string(body))
	}
	next := append(slices.Clone(detail.Categories), category)
	icons := make(map[string]string, len(detail.CategoryIcons)+1)
	for k, v := range detail.CategoryIcons {
		icons[k] = v
	}
	if _, exists := icons[category]; !exists {
		icons[category] = "🐾"
	}
	var updated api.GroupDetailDTO
	code, body, err = sc.doJSON(http.MethodPatch, fmt.Sprintf("/api/groups/%s", gid), map[string]any{
		"categories":     next,
		"category_icons": icons,
	}, actor.ID, &updated)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("PATCH group categories failed (%d, %v): %s", code, err, string(body))
	}
	return nil
}

func (sc *scenarioContext) whenUserRemovesCustomCategory(actorName, category, groupName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	gid := sc.resolveGroupID(groupName)
	var detail api.GroupDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s", gid), nil, actor.ID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("GET group failed (%d, %v): %s", code, err, string(body))
	}
	next := make([]string, 0, len(detail.Categories))
	for _, c := range detail.Categories {
		if !strings.EqualFold(c, category) {
			next = append(next, c)
		}
	}
	icons := make(map[string]string, len(detail.CategoryIcons))
	for k, v := range detail.CategoryIcons {
		if !strings.EqualFold(k, category) {
			icons[k] = v
		}
	}
	var updated api.GroupDetailDTO
	code, body, err = sc.doJSON(http.MethodPatch, fmt.Sprintf("/api/groups/%s", gid), map[string]any{
		"categories":     next,
		"category_icons": icons,
	}, actor.ID, &updated)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("PATCH remove group category failed (%d, %v): %s", code, err, string(body))
	}
	return nil
}

func (sc *scenarioContext) whenUserAddsExpenseWithCategoryAndTags(actorName, desc, amtStr, category, tagsCSV string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	var tags []string
	for _, t := range strings.Split(tagsCSV, ",") {
		if clean := strings.TrimSpace(t); clean != "" {
			tags = append(tags, clean)
		}
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"category":        category,
		"expense_date":    "2026-12-18",
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
		"tags":            tags,
	}, actor.ID, &detail)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("create categorized expense %q failed (%d, %v): %s", desc, code, err, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[desc] = detail.ID
	return nil
}

func (sc *scenarioContext) whenUserAddsExpenseWithAutoCategory(actorName, desc, amtStr string) error {
	actor, err := sc.userByName(actorName)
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
		"expense_date":    "2026-12-19",
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
	}, actor.ID, &detail)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("create auto-category expense %q failed (%d, %v): %s", desc, code, err, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[desc] = detail.ID
	return nil
}

func (sc *scenarioContext) thenExpenseHasCategory(desc, wantCat string) error {
	expID := sc.expensesByDesc[desc]
	if expID == "" {
		return fmt.Errorf("unknown expense %q", desc)
	}
	actorID := sc.activeUserID
	if actorID == "" {
		u, err := sc.userByName("Alex")
		if err != nil {
			return err
		}
		actorID = u.ID
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), nil, actorID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("GET expense %q failed (%d, %v): %s", desc, code, err, string(body))
	}
	if detail.Category != wantCat {
		return fmt.Errorf("expense %q category = %q, want %q", desc, detail.Category, wantCat)
	}
	return nil
}

func (sc *scenarioContext) whenUserFiltersLedgerByCategory(actorName, category string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	qs := url.Values{}
	qs.Set("category", category)
	var led api.LedgerResponse
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?%s", sc.activeGroup, qs.Encode()), nil, actor.ID, &led)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("GET ledger?category=%s failed (%d, %v): %s", category, code, err, string(body))
	}
	sc.lastLedger = &led
	return nil
}

func (sc *scenarioContext) givenAddCategorizedExpenseInMonth(actorName, desc, amtStr, category, tagsCSV, month string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	var tags []string
	for _, t := range strings.Split(tagsCSV, ",") {
		if clean := strings.TrimSpace(t); clean != "" {
			tags = append(tags, clean)
		}
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"category":        category,
		"expense_date":    month + "-10",
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
		"tags":            tags,
	}, actor.ID, &detail)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("create categorized expense %q failed (%d, %v): %s", desc, code, err, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[desc] = detail.ID
	return nil
}

func (sc *scenarioContext) thenCategoryBreakdownReportsTable(tbl *godog.Table) error {
	if sc.lastSpending == nil {
		return fmt.Errorf("no spending summary in context")
	}
	byCat := make(map[string]api.CategorySpendingDTO, len(sc.lastSpending.ByCategory))
	for _, c := range sc.lastSpending.ByCategory {
		byCat[c.Category] = c
	}
	for _, row := range tableToMaps(tbl) {
		wantNet, err := parseDollarMinor(row["net"])
		if err != nil {
			return err
		}
		got, ok := byCat[row["category"]]
		if !ok {
			return fmt.Errorf("category %q missing from by_category (%+v)", row["category"], sc.lastSpending.ByCategory)
		}
		if got.NetSpendMinor != wantNet {
			return fmt.Errorf("category %q net = %d, want %d", row["category"], got.NetSpendMinor, wantNet)
		}
	}
	return nil
}

func (sc *scenarioContext) whenUserFiltersSpendingByCategory(actorName, month, category string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	qs := url.Values{}
	qs.Set("month", month)
	qs.Set("category", category)
	var summary api.SpendingSummaryDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/spending?%s", sc.activeGroup, qs.Encode()), nil, actor.ID, &summary)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("GET spending filtered failed (%d, %v): %s", code, err, string(body))
	}
	sc.lastSpending = &summary
	return nil
}

func (sc *scenarioContext) thenFilteredSpendingMatches(netStr, wantCatsCSV, wantTagsCSV string) error {
	if sc.lastSpending == nil {
		return fmt.Errorf("no spending summary in context")
	}
	wantNet, err := parseDollarMinor(netStr)
	if err != nil {
		return err
	}
	if sc.lastSpending.NetSpendMinor != wantNet {
		return fmt.Errorf("filtered NetSpend = %d, want %d", sc.lastSpending.NetSpendMinor, wantNet)
	}
	wantCats := strings.Split(wantCatsCSV, ",")
	if !slices.Equal(sc.lastSpending.AvailableCategories, wantCats) {
		return fmt.Errorf("available_categories = %v, want %v", sc.lastSpending.AvailableCategories, wantCats)
	}
	wantTags := strings.Split(wantTagsCSV, ",")
	if !slices.Equal(sc.lastSpending.AvailableTags, wantTags) {
		return fmt.Errorf("available_tags = %v, want %v", sc.lastSpending.AvailableTags, wantTags)
	}
	return nil
}
