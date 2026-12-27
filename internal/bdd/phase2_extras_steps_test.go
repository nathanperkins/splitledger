package bdd_test

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
)

func registerPhase2ExtrasSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	// Recurring monthly bills (suggested-then-confirmed)
	ctx.Step(`^"([^"]*)" adds an expense "([^"]*)" on "([^"]*)" for "([^"]*)" with "Repeat monthly" enabled$`, sc.givenAddExpenseRepeatMonthly)
	ctx.Step(`^"([^"]*)" adds an expense "([^"]*)" on "([^"]*)" for "([^"]*)" repeating "([^"]*)"$`, sc.givenAddExpenseRepeatFrequency)
	ctx.Step(`^"([^"]*)" checks due recurring bills on "([^"]*)"$`, sc.whenUserChecksDueRecurringOn)
	ctx.Step(`^"([^"]*)" for "([^"]*)" appears as a due suggestion dated "([^"]*)" with "([^"]*)" balance impact$`, sc.thenDueSuggestionAppearsZeroImpact)
	ctx.Step(`^"([^"]*)" confirms the suggested "([^"]*)" bill for "([^"]*)" adjusted to "([^"]*)"$`, sc.whenUserConfirmsRecurringAdjusted)
	ctx.Step(`^one expense "([^"]*)" for "([^"]*)" dated "([^"]*)" is created$`, sc.thenOneExpenseCreatedForDate)
	ctx.Step(`^the rule's next_run_date advances to "([^"]*)"$`, sc.thenRuleNextRunDateIs)
	ctx.Step(`^"([^"]*)" attempts to confirm "([^"]*)" for "([^"]*)" a second time$`, sc.whenUserAttemptsDuplicateConfirm)
	ctx.Step(`^the duplicate confirmation is rejected with HTTP 409 Conflict and no duplicate expense is created$`, sc.thenDuplicateConfirmRejected409)
	ctx.Step(`^"([^"]*)" skips the suggested "([^"]*)" bill for "([^"]*)"$`, sc.whenUserSkipsRecurring)
	ctx.Step(`^the rule's next_run_date advances to "([^"]*)" without creating a new expense$`, sc.thenRuleNextRunAdvancesWithoutExpense)
	ctx.Step(`^"([^"]*)" updates the recurring "([^"]*)" rule amount to "([^"]*)" and frequency to "([^"]*)"$`, sc.whenUserUpdatesRecurringRule)
	ctx.Step(`^the recurring "([^"]*)" rule has amount "([^"]*)" and frequency "([^"]*)" while the earlier "([^"]*)" and "([^"]*)" expenses remain unchanged$`, sc.thenRecurringRuleUpdatedNonRetroactive)
	ctx.Step(`^"([^"]*)" attaches expense "([^"]*)" dated "([^"]*)" to recurring rule "([^"]*)"$`, sc.whenUserAttachesExpenseToRecurring)
	ctx.Step(`^viewing recurring rule "([^"]*)" shows (\d+) linked instances totaling "([^"]*)"$`, sc.thenRecurringRuleDetailShowsStats)
	ctx.Step(`^"([^"]*)" detaches expense "([^"]*)" dated "([^"]*)" from recurring rule "([^"]*)"$`, sc.whenUserDetachesExpenseFromRecurring)

	// Monthly net spending & tag breakdown
	ctx.Step(`^"([^"]*)" adds "([^"]*)" expense of "([^"]*)" tagged "([^"]*)" in "([^"]*)"$`, sc.givenAddTaggedExpenseInMonth)
	ctx.Step(`^"([^"]*)" adds a (confirmed|pending) "([^"]*)" refund linked to "([^"]*)" in "([^"]*)"$`, sc.givenAddStatusRefundInMonth)
	ctx.Step(`^the "([^"]*)" spending summary reports:$`, sc.thenSpendingSummaryReportsTable)
	ctx.Step(`^the tag breakdown shows "([^"]*)" under "([^"]*)" and "([^"]*)" under "([^"]*)" without doubling headline Net Spend$`, sc.thenTagBreakdownMatchesWithoutDoubling)

	// CSV & JSON export
	ctx.Step(`^"([^"]*)" contains expenses, linked refunds, and a settlement checkpoint$`, sc.givenGroupWithRichExportData)
	ctx.Step(`^"([^"]*)" downloads CSV export$`, sc.whenUserDownloadsCSVExport)
	ctx.Step(`^the response has Content-Type "([^"]*)" containing expense, tags, refund, and settlement_line rows$`, sc.thenCSVExportContainsAllRowTypes)
	ctx.Step(`^"([^"]*)" downloads JSON backup export$`, sc.whenUserDownloadsJSONExport)
	ctx.Step(`^the response contains full splits, snapshots, adjustments, comments, reactions, metadata, and activity logs$`, sc.thenJSONBackupIsLossless)
	ctx.Step(`^"([^"]*)" adds "([^"]*)" expense of "([^"]*)" with no tags in "([^"]*)"$`, sc.givenAddUntaggedExpenseInMonth)
	ctx.Step(`^the "([^"]*)" spending tag breakdown includes "No tag" with net "([^"]*)" and has_untagged true$`, sc.thenSpendingHasUntaggedBucket)
	ctx.Step(`^"([^"]*)" filters "([^"]*)" spending with untagged=true and include_items=true$`, sc.whenFilterSpendingUntaggedWithItems)
	ctx.Step(`^only "([^"]*)" is returned with Net Spend "([^"]*)"$`, sc.thenOnlyExpenseReturnedWithNetSpend)
	ctx.Step(`^"([^"]*)" filters "([^"]*)" spending with both tag "([^"]*)" and untagged=true$`, sc.whenFilterSpendingTagAndUntagged)
	ctx.Step(`^the spending request is rejected with HTTP (\d+)$`, sc.thenSpendingRejectedHTTP)
	ctx.Step(`^"([^"]*)" adds an equal expense "([^"]*)" in "([^"]*)" dated "([^"]*)" for "([^"]*)" with tax "([^"]*)" and items "([^"]*)" "([^"]*)" and "([^"]*)" "([^"]*)" in "([^"]*)"$`, sc.givenAddMixedCartExpense)
	ctx.Step(`^"([^"]*)" confirms an items refund of "([^"]*)" on "([^"]*)" in "([^"]*)"$`, sc.givenConfirmItemRefundOnMixedCart)
	ctx.Step(`^the "([^"]*)" spending category breakdown reports net "([^"]*)" for "([^"]*)" and "([^"]*)" for "([^"]*)"$`, sc.thenSpendingTwoCategoryNet)
	ctx.Step(`^"([^"]*)" filters "([^"]*)" spending by category "([^"]*)" with include_items=true$`, sc.whenFilterSpendingCategoryWithItems)
	ctx.Step(`^the matching items report filtered_category_minor (\d+) for "([^"]*)"$`, sc.thenMatchingItemsFilteredMinor)
	ctx.Step(`^"([^"]*)" requests (\d+)-month spending trends ending "([^"]*)"$`, sc.whenRequestSpendingTrends)
	ctx.Step(`^the trend points are chronological for "([^"]*)", "([^"]*)", "([^"]*)" with average "([^"]*)" and delta vs prior "([^"]*)"$`, sc.thenTrendsChronologicalAvgDelta)
	ctx.Step(`^"([^"]*)" bulk-attaches the (\d+) unlinked "([^"]*)" expenses to recurring rule "([^"]*)"$`, sc.whenBulkAttachRecurring)
	ctx.Step(`^"([^"]*)" bulk-detaches those (\d+) "([^"]*)" expenses from recurring rule "([^"]*)"$`, sc.whenBulkDetachRecurring)
}

func (sc *scenarioContext) givenAddExpenseRepeatMonthly(actorName, desc, date, amtStr string) error {
	return sc.givenAddExpenseRepeatFrequency(actorName, desc, date, amtStr, "")
}

func (sc *scenarioContext) givenAddExpenseRepeatFrequency(actorName, desc, date, amtStr, freq string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"description":     desc,
		"expense_date":    date,
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
		"tags":            []string{"utilities", "internet"},
		"repeat_monthly":  true,
	}
	if freq != "" {
		payload["recurring_frequency"] = freq
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), payload, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create recurring expense %q failed (%d): %s", desc, code, string(body))
	}
	if detail.RecurringRuleID == "" {
		return fmt.Errorf("expected recurring_rule_id on created expense %q", desc)
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[desc] = detail.ID
	sc.recurringByDesc[desc] = detail.RecurringRuleID

	// Snapshot member balances before checking due recurring suggestions so we can prove $0.00 impact.
	for name, u := range sc.usersByName {
		l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
		if err != nil {
			return err
		}
		sc.balanceBeforeDue[name] = l.YourBalanceMinor
	}
	return nil
}

func (sc *scenarioContext) whenUserChecksDueRecurringOn(userName, asOf string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	sc.lastCheckedUser = userName
	var res struct {
		Rules          []api.RecurringRuleDTO `json:"rules"`
		DueSuggestions []api.RecurringRuleDTO `json:"due_suggestions"`
	}
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/recurring?as_of=%s", sc.activeGroup, asOf), nil, u.ID, &res)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("GET recurring failed (%d): %s", code, string(body))
	}
	sc.lastDueSuggestions = res.DueSuggestions
	if len(res.Rules) > 0 {
		r := res.Rules[0]
		sc.lastRecurring = &r
	}

	// Also verify ledger?as_of=... surfaces the same due suggestions with unchanged balances.
	var ledgerResp api.LedgerResponse
	code, body, err = sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?as_of=%s", sc.activeGroup, asOf), nil, u.ID, &ledgerResp)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("GET ledger?as_of failed (%d): %s", code, string(body))
	}
	sc.lastLedger = &ledgerResp
	return nil
}

func (sc *scenarioContext) thenDueSuggestionAppearsZeroImpact(desc, amtStr, dueDate, impactStr string) error {
	wantAmt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	wantImpact, err := parseDollarMinor(impactStr)
	if err != nil {
		return err
	}
	if wantImpact != 0 {
		return fmt.Errorf("expected $0.00 impact assertion, got %s", impactStr)
	}
	found := false
	for _, s := range sc.lastDueSuggestions {
		if s.Description == desc && s.AmountMinor == wantAmt && s.NextRunDate == dueDate && s.IsDue {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("due suggestion %q (%s, %s) not found in %+v", desc, amtStr, dueDate, sc.lastDueSuggestions)
	}
	if sc.lastLedger == nil {
		return fmt.Errorf("expected ledger response with due_recurring")
	}
	foundInLedger := false
	for _, s := range sc.lastLedger.DueRecurring {
		if s.Description == desc && s.NextRunDate == dueDate {
			foundInLedger = true
			break
		}
	}
	if !foundInLedger {
		return fmt.Errorf("due suggestion %q missing from ledger.due_recurring (%+v)", desc, sc.lastLedger.DueRecurring)
	}
	// Assert sc.lastLedger.YourBalanceMinor directly against the pre-due balance.
	if prev, ok := sc.balanceBeforeDue[sc.lastCheckedUser]; ok && sc.lastLedger.YourBalanceMinor != prev {
		return fmt.Errorf("lastLedger (%s) YourBalanceMinor = %d, want unchanged %d", sc.lastCheckedUser, sc.lastLedger.YourBalanceMinor, prev)
	}
	if sc.lastLedger.OpenCycleNetMinor != sc.lastLedger.YourBalanceMinor {
		return fmt.Errorf("lastLedger OpenCycleNet (%d) != YourBalance (%d)", sc.lastLedger.OpenCycleNetMinor, sc.lastLedger.YourBalanceMinor)
	}
	for name, u := range sc.usersByName {
		l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
		if err != nil {
			return err
		}
		if err := assertOpenCycleNetInvariant(l, u.ID, name); err != nil {
			return err
		}
		if prev, ok := sc.balanceBeforeDue[name]; ok && l.YourBalanceMinor != prev {
			return fmt.Errorf("%s balance changed from %d to %d before confirming recurring bill", name, prev, l.YourBalanceMinor)
		}
	}
	return nil
}

func (sc *scenarioContext) whenUserConfirmsRecurringAdjusted(userName, desc, expectedDate, adjAmtStr string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	ruleID := sc.recurringByDesc[desc]
	if ruleID == "" {
		return fmt.Errorf("unknown recurring rule %q", desc)
	}
	amt, err := parseDollarMinor(adjAmtStr)
	if err != nil {
		return err
	}
	var res struct {
		Expense api.ExpenseDetailDTO `json:"expense"`
		Rule    api.RecurringRuleDTO `json:"rule"`
	}
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring/%s/confirm", sc.activeGroup, ruleID), map[string]any{
		"expected_run_date": expectedDate,
		"amount_minor":      amt,
	}, u.ID, &res)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("confirm recurring failed (%d): %s", code, string(body))
	}
	sc.lastExpense = &res.Expense
	sc.lastRecurring = &res.Rule
	return nil
}

func (sc *scenarioContext) thenOneExpenseCreatedForDate(desc, amtStr, expDate string) error {
	wantAmt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	count := 0
	for _, e := range l.OpenExpenses {
		if e.Description == desc && e.ExpenseDate == expDate {
			count++
			if e.AmountMinor != wantAmt {
				return fmt.Errorf("confirmed expense %q amount = %d, want %d", desc, e.AmountMinor, wantAmt)
			}
		}
	}
	if count != 1 {
		return fmt.Errorf("found %d expenses for %q dated %s, want 1", count, desc, expDate)
	}
	return nil
}

func (sc *scenarioContext) thenRuleNextRunDateIs(wantDate string) error {
	if sc.lastRecurring == nil {
		return fmt.Errorf("no recurring rule in context")
	}
	// Re-fetch from GET /recurring to verify persistence rather than relying solely on the mutation response.
	var res struct {
		Rules []api.RecurringRuleDTO `json:"rules"`
	}
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/recurring", sc.activeGroup), nil, sc.activeUserID, &res)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("re-fetch GET /recurring failed (%d, %v): %s", code, err, string(body))
	}
	for _, r := range res.Rules {
		if r.ID == sc.lastRecurring.ID {
			if r.NextRunDate != wantDate {
				return fmt.Errorf("persisted rule next_run_date = %q, want %q", r.NextRunDate, wantDate)
			}
			rCopy := r
			sc.lastRecurring = &rCopy
			return nil
		}
	}
	return fmt.Errorf("recurring rule %s not found in GET /recurring", sc.lastRecurring.ID)
}

func (sc *scenarioContext) whenUserAttemptsDuplicateConfirm(userName, desc, expectedDate string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	ruleID := sc.recurringByDesc[desc]
	if ruleID == "" {
		return fmt.Errorf("unknown recurring rule %q", desc)
	}
	_, _, _, err = sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring/%s/confirm", sc.activeGroup, ruleID), map[string]any{
		"expected_run_date": expectedDate,
	}, u.ID)
	return err
}

func (sc *scenarioContext) thenDuplicateConfirmRejected409() error {
	if sc.lastStatus != http.StatusConflict {
		return fmt.Errorf("duplicate confirm status = %d, want 409 (body=%s)", sc.lastStatus, string(sc.lastBody))
	}
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	count := 0
	for _, e := range l.OpenExpenses {
		if e.Description == "Sonic Fiber Internet" && e.ExpenseDate == "2026-12-01" {
			count++
		}
	}
	if count != 1 {
		return fmt.Errorf("duplicate expense created: count = %d, want 1", count)
	}
	return nil
}

func (sc *scenarioContext) whenUserSkipsRecurring(userName, desc, expectedDate string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	ruleID := sc.recurringByDesc[desc]
	if ruleID == "" {
		return fmt.Errorf("unknown recurring rule %q", desc)
	}
	var res struct {
		Rule api.RecurringRuleDTO `json:"rule"`
	}
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring/%s/skip", sc.activeGroup, ruleID), map[string]any{
		"expected_run_date": expectedDate,
	}, u.ID, &res)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("skip recurring failed (%d): %s", code, string(body))
	}
	sc.lastRecurring = &res.Rule
	return nil
}

func (sc *scenarioContext) thenRuleNextRunAdvancesWithoutExpense(wantDate string) error {
	if err := sc.thenRuleNextRunDateIs(wantDate); err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	for _, e := range l.OpenExpenses {
		if e.Description == "Sonic Fiber Internet" && e.ExpenseDate == "2027-01-01" {
			return fmt.Errorf("unexpected expense created for skipped date 2027-01-01")
		}
	}
	return nil
}

func (sc *scenarioContext) whenUserUpdatesRecurringRule(userName, desc, amtStr, freq string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	ruleID := sc.recurringByDesc[desc]
	if ruleID == "" {
		return fmt.Errorf("unknown recurring rule %q", desc)
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	var res struct {
		Rule api.RecurringRuleDTO `json:"rule"`
	}
	code, body, err := sc.doJSON(http.MethodPatch, fmt.Sprintf("/api/groups/%s/recurring/%s", sc.activeGroup, ruleID), map[string]any{
		"amount_minor": amt,
		"frequency":    freq,
	}, u.ID, &res)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("patch recurring rule %q failed (%d): %s", desc, code, string(body))
	}
	sc.lastRecurring = &res.Rule
	return nil
}

func (sc *scenarioContext) thenRecurringRuleUpdatedNonRetroactive(desc, amtStr, freq, earlier1Str, earlier2Str string) error {
	ruleID := sc.recurringByDesc[desc]
	if ruleID == "" {
		return fmt.Errorf("unknown recurring rule %q", desc)
	}
	wantAmt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	want1, err := parseDollarMinor(earlier1Str)
	if err != nil {
		return err
	}
	want2, err := parseDollarMinor(earlier2Str)
	if err != nil {
		return err
	}
	var detail api.RecurringRuleDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/recurring/%s", sc.activeGroup, ruleID), nil, sc.activeUserID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get recurring rule %q failed (%d, %v): %s", desc, code, err, string(body))
	}
	if detail.Rule.AmountMinor != wantAmt || detail.Rule.Frequency != freq {
		return fmt.Errorf("rule = (%d, %q), want (%d, %q)", detail.Rule.AmountMinor, detail.Rule.Frequency, wantAmt, freq)
	}
	found := map[int64]bool{}
	for _, inst := range detail.Instances {
		found[inst.AmountMinor] = true
	}
	if !found[want1] || !found[want2] {
		return fmt.Errorf("expected earlier instances %d and %d unchanged, got %+v", want1, want2, detail.Instances)
	}
	return nil
}

func (sc *scenarioContext) findExpenseIDByDescAndDate(desc, expDate string) (string, error) {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, true, "", "")
	if err != nil {
		return "", err
	}
	for _, e := range l.OpenExpenses {
		if e.Description == desc && e.ExpenseDate == expDate {
			return e.ID, nil
		}
	}
	for _, e := range l.SettledItems {
		if e.Description == desc && e.ExpenseDate == expDate {
			return e.ExpenseID, nil
		}
	}
	return "", fmt.Errorf("expense %q dated %s not found", desc, expDate)
}

func (sc *scenarioContext) whenUserAttachesExpenseToRecurring(userName, expDesc, expDate, ruleDesc string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	ruleID := sc.recurringByDesc[ruleDesc]
	if ruleID == "" {
		return fmt.Errorf("unknown recurring rule %q", ruleDesc)
	}
	expID, err := sc.findExpenseIDByDescAndDate(expDesc, expDate)
	if err != nil {
		return err
	}
	var res struct {
		Expense api.ExpenseDetailDTO `json:"expense"`
		Rule    api.RecurringRuleDTO `json:"rule"`
	}
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring/%s/expenses", sc.activeGroup, ruleID), map[string]any{
		"expense_id": expID,
	}, u.ID, &res)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("attach expense failed (%d, %v): %s", code, err, string(body))
	}
	sc.lastExpense = &res.Expense
	sc.lastRecurring = &res.Rule
	return nil
}

func (sc *scenarioContext) thenRecurringRuleDetailShowsStats(ruleDesc string, wantCount int, wantTotalStr string) error {
	ruleID := sc.recurringByDesc[ruleDesc]
	if ruleID == "" {
		return fmt.Errorf("unknown recurring rule %q", ruleDesc)
	}
	wantTotal, err := parseDollarMinor(wantTotalStr)
	if err != nil {
		return err
	}
	var detail api.RecurringRuleDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/recurring/%s", sc.activeGroup, ruleID), nil, sc.activeUserID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get recurring rule %q failed (%d, %v): %s", ruleDesc, code, err, string(body))
	}
	if detail.Rule.InstanceCount != wantCount || detail.Stats.InstanceCount != wantCount || len(detail.Instances) != wantCount {
		return fmt.Errorf("instance count mismatch: rule=%d stats=%d instances=%d want=%d",
			detail.Rule.InstanceCount, detail.Stats.InstanceCount, len(detail.Instances), wantCount)
	}
	if detail.Stats.TotalMinor != wantTotal {
		return fmt.Errorf("stats total_minor = %d, want %d", detail.Stats.TotalMinor, wantTotal)
	}
	return nil
}

func (sc *scenarioContext) whenUserDetachesExpenseFromRecurring(userName, expDesc, expDate, ruleDesc string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	ruleID := sc.recurringByDesc[ruleDesc]
	if ruleID == "" {
		return fmt.Errorf("unknown recurring rule %q", ruleDesc)
	}
	expID, err := sc.findExpenseIDByDescAndDate(expDesc, expDate)
	if err != nil {
		return err
	}
	var res struct {
		Expense api.ExpenseDetailDTO `json:"expense"`
		Rule    api.RecurringRuleDTO `json:"rule"`
	}
	code, body, err := sc.doJSON(http.MethodDelete, fmt.Sprintf("/api/groups/%s/recurring/%s/expenses/%s", sc.activeGroup, ruleID, expID), nil, u.ID, &res)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("detach expense failed (%d, %v): %s", code, err, string(body))
	}
	sc.lastExpense = &res.Expense
	sc.lastRecurring = &res.Rule
	return nil
}

func (sc *scenarioContext) givenAddTaggedExpenseInMonth(actorName, desc, amtStr, tagsCSV, month string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	var tags []string
	for _, part := range strings.Split(tagsCSV, ",") {
		if t := strings.TrimSpace(part); t != "" {
			tags = append(tags, t)
		}
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    month + "-10",
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
		"tags":            tags,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create tagged expense %q failed (%d): %s", desc, code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[desc] = detail.ID
	return nil
}

func (sc *scenarioContext) givenAddStatusRefundInMonth(actorName, status, amtStr, expDesc, month string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[expDesc]
	if expID == "" {
		return fmt.Errorf("unknown expense %q", expDesc)
	}
	return sc.postRefund(actor.ID, expID, map[string]any{
		"refund_date":  month + "-15",
		"mode":         "proportional",
		"status":       status,
		"amount_minor": amt,
	}, true)
}

func (sc *scenarioContext) thenSpendingSummaryReportsTable(month string, tbl *godog.Table) error {
	s, err := sc.getSpending(month)
	if err != nil {
		return err
	}
	sc.lastSpending = s
	for _, row := range tableToMaps(tbl) {
		want, err := parseDollarMinor(row["value"])
		if err != nil {
			return err
		}
		var got int64
		switch row["metric"] {
		case "Gross Spend":
			got = s.GrossSpendMinor
		case "Confirmed Refunds":
			got = s.ConfirmedRefundsMinor
		case "Net Spend":
			got = s.NetSpendMinor
		case "Pending Returns":
			got = s.PendingRefundsMinor
		default:
			return fmt.Errorf("unknown spending metric %q", row["metric"])
		}
		if got != want {
			return fmt.Errorf("spending %s = %d, want %d", row["metric"], got, want)
		}
	}
	return nil
}

func (sc *scenarioContext) thenTagBreakdownMatchesWithoutDoubling(amt1Str, tag1, amt2Str, tag2 string) error {
	if sc.lastSpending == nil {
		return fmt.Errorf("no spending summary in context")
	}
	want1, err := parseDollarMinor(amt1Str)
	if err != nil {
		return err
	}
	want2, err := parseDollarMinor(amt2Str)
	if err != nil {
		return err
	}
	byTag := make(map[string]api.TagSpendingDTO, len(sc.lastSpending.ByTag))
	for _, t := range sc.lastSpending.ByTag {
		byTag[t.Tag] = t
	}
	t1, ok1 := byTag[tag1]
	if !ok1 {
		return fmt.Errorf("tag %q missing from by_tag (%+v)", tag1, sc.lastSpending.ByTag)
	}
	t2, ok2 := byTag[tag2]
	if !ok2 {
		return fmt.Errorf("tag %q missing from by_tag (%+v)", tag2, sc.lastSpending.ByTag)
	}
	if t1.NetSpendMinor != want1 {
		return fmt.Errorf("tag %q net spend = %d, want %d", tag1, t1.NetSpendMinor, want1)
	}
	if t2.NetSpendMinor != want2 {
		return fmt.Errorf("tag %q net spend = %d, want %d", tag2, t2.NetSpendMinor, want2)
	}
	if sc.lastSpending.NetSpendMinor != want1 {
		return fmt.Errorf("headline NetSpend = %d, want %d (must not double-count multi-tagged expense)", sc.lastSpending.NetSpendMinor, want1)
	}
	return nil
}

func (sc *scenarioContext) givenGroupWithRichExportData(groupName string) error {
	if gid, ok := sc.groupsByName[groupName]; ok {
		sc.activeGroup = gid
	}
	alex, err := sc.userByName("Alex")
	if err != nil {
		return err
	}
	sam, err := sc.userByName("Sam")
	if err != nil {
		return err
	}

	// 1. Expense with tags, metadata, initial comment, and repeat_monthly.
	var exp api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     "Trader Joe's Groceries",
		"icon":            "🛒",
		"expense_date":    "2026-12-05",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"tags":            []string{"groceries", "household"},
		"metadata":        map[string]string{"store": "Trader Joe's", "order_ref": "TJ-42"},
		"comment":         "Weekly stock-up",
		"repeat_monthly":  true,
	}, alex.ID, &exp)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("seed export expense failed (%d, %v): %s", code, err, string(body))
	}
	sc.expensesByDesc[exp.Description] = exp.ID

	// 2. Itemized expense so JSON backup verifies expense_items as well.
	var itemExp api.ExpenseDetailDTO
	code, body, err = sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     "Target Supplies",
		"expense_date":    "2026-12-06",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"tax_minor":       200,
		"items": []map[string]any{
			{"name": "Paper Towels", "amount_minor": 2000, "quantity": 1, "assigned_user_ids": []string{alex.ID, sam.ID}},
		},
		"tags": []string{"household"},
	}, alex.ID, &itemExp)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("seed export itemized expense failed (%d, %v): %s", code, err, string(body))
	}

	// 3. Reaction on expense.
	code, body, _, err = sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/reactions", sc.activeGroup), map[string]any{
		"entity_type": "expense",
		"entity_id":   exp.ID,
		"emoji":       "🛒",
	}, sam.ID)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("seed export reaction failed (%d, %v): %s", code, err, string(body))
	}

	// 4. Linked confirmed refund before settlement so refund_user_snapshots is populated too.
	if err := sc.postRefund(alex.ID, exp.ID, map[string]any{
		"description":  "Returned bruised produce",
		"refund_date":  "2026-12-08",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 1000,
		"note":         "Store credit applied",
	}, true); err != nil {
		return err
	}

	// 5. Settlement creating checkpoint C1 + expense_user_snapshots + refund_user_snapshots + settlement_user_checkpoints.
	// Net owed by Sam: +$50 (TJ) + $11 (Target) - $5 (refund) = $56.00 (5600 cents).
	if err := sc.recordSettlementAPI(sam.ID, alex.ID, 5600, "venmo", "2026-12-10", "C1"); err != nil {
		return err
	}

	// 6. Post-settlement edit creating open adjustments.
	code, body, _, err = sc.do(http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, exp.ID), map[string]any{
		"amount_minor": 11000,
	}, alex.ID)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("seed export adjustment edit failed (%d, %v): %s", code, err, string(body))
	}
	return nil
}

func (sc *scenarioContext) whenUserDownloadsCSVExport(userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	code, body, resp, err := sc.do(http.MethodGet, fmt.Sprintf("/api/groups/%s/export?format=csv", sc.activeGroup), nil, u.ID)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("CSV export status = %d, want 200 (body=%s)", code, string(body))
	}
	sc.lastExportCT = resp.Header.Get("Content-Type")
	sc.lastExportHeaders = resp.Header.Clone()
	sc.lastExportBody = body
	return nil
}

func (sc *scenarioContext) thenCSVExportContainsAllRowTypes(wantCT string) error {
	if !strings.HasPrefix(strings.ToLower(sc.lastExportCT), strings.ToLower(wantCT)) {
		return fmt.Errorf("Content-Type = %q, want prefix %q", sc.lastExportCT, wantCT)
	}
	if disp := sc.lastExportHeaders.Get("Content-Disposition"); !strings.Contains(disp, "attachment;") || !strings.Contains(disp, ".csv") {
		return fmt.Errorf("unexpected Content-Disposition: %q", disp)
	}
	if cc := sc.lastExportHeaders.Get("Cache-Control"); cc != "private, no-store" {
		return fmt.Errorf("Cache-Control = %q, want private, no-store", cc)
	}
	if nosniff := sc.lastExportHeaders.Get("X-Content-Type-Options"); nosniff != "nosniff" {
		return fmt.Errorf("X-Content-Type-Options = %q, want nosniff", nosniff)
	}

	rows, err := csv.NewReader(bytes.NewReader(sc.lastExportBody)).ReadAll()
	if err != nil {
		return fmt.Errorf("parse CSV: %w", err)
	}
	if len(rows) < 5 {
		return fmt.Errorf("expected at least header + 4 rows, got %d", len(rows))
	}
	col := make(map[string]int, len(rows[0]))
	for i, name := range rows[0] {
		col[name] = i
	}
	for _, reqCol := range []string{"record_type", "description", "tags", "amount_minor", "amount", "status", "linked_expense_id"} {
		if _, ok := col[reqCol]; !ok {
			return fmt.Errorf("CSV missing required column %q in header %v", reqCol, rows[0])
		}
	}

	seenTypes := make(map[string]bool)
	seenExpenseTagsAndAmt := false
	seenRefundInheritedTagsAndAmt := false
	for _, r := range rows[1:] {
		rt := r[col["record_type"]]
		seenTypes[rt] = true
		if rt == "expense" && r[col["description"]] == "Trader Joe's Groceries" {
			if strings.Contains(r[col["tags"]], "groceries") && r[col["amount_minor"]] == "11000" && r[col["amount"]] == "110.00" {
				seenExpenseTagsAndAmt = true
			}
		}
		if rt == "refund" && r[col["description"]] == "Returned bruised produce" {
			if strings.Contains(r[col["tags"]], "groceries") && r[col["amount_minor"]] == "1000" && r[col["amount"]] == "10.00" {
				seenRefundInheritedTagsAndAmt = true
			}
		}
	}
	for _, need := range []string{"expense", "refund", "settlement", "settlement_line"} {
		if !seenTypes[need] {
			return fmt.Errorf("CSV export missing record_type %q (seen=%v)", need, seenTypes)
		}
	}
	if !seenExpenseTagsAndAmt {
		return fmt.Errorf("CSV export missing expected Trader Joe's expense tags/amount")
	}
	if !seenRefundInheritedTagsAndAmt {
		return fmt.Errorf("CSV export missing expected refund inherited tags/amount")
	}
	return nil
}

func (sc *scenarioContext) whenUserDownloadsJSONExport(userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	code, body, resp, err := sc.do(http.MethodGet, fmt.Sprintf("/api/groups/%s/export?format=json", sc.activeGroup), nil, u.ID)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("JSON export status = %d, want 200 (body=%s)", code, string(body))
	}
	sc.lastExportCT = resp.Header.Get("Content-Type")
	sc.lastExportHeaders = resp.Header.Clone()
	sc.lastExportBody = body
	var backup api.GroupBackupExport
	if err := json.Unmarshal(body, &backup); err != nil {
		return fmt.Errorf("decode JSON backup: %w", err)
	}
	sc.lastBackup = &backup
	return nil
}

func (sc *scenarioContext) thenJSONBackupIsLossless() error {
	if !strings.HasPrefix(strings.ToLower(sc.lastExportCT), "application/json") {
		return fmt.Errorf("JSON export Content-Type = %q, want application/json", sc.lastExportCT)
	}
	b := sc.lastBackup
	if b == nil {
		return fmt.Errorf("no JSON backup decoded")
	}
	if b.SchemaVersion != 2 {
		return fmt.Errorf("schema_version = %d, want 2", b.SchemaVersion)
	}
	if len(b.Members) != 2 {
		return fmt.Errorf("members len = %d, want 2", len(b.Members))
	}
	if len(b.Settlements) != 1 || b.Settlements[0].AmountMinor != 5600 {
		return fmt.Errorf("unexpected settlements in JSON backup: %+v", b.Settlements)
	}
	if len(b.Expenses) != 2 {
		return fmt.Errorf("expenses len = %d, want 2", len(b.Expenses))
	}

	var foundTJ, foundItemized bool
	for _, exp := range b.Expenses {
		switch exp.Description {
		case "Trader Joe's Groceries":
			foundTJ = true
			if len(exp.Splits) != 2 {
				return fmt.Errorf("expected 2 splits on TJ expense, got %d", len(exp.Splits))
			}
			if len(exp.Tags) != 2 || exp.Tags[0] != "groceries" || exp.Tags[1] != "household" {
				return fmt.Errorf("unexpected TJ tags: %v", exp.Tags)
			}
			if len(exp.Comments) != 1 || exp.Comments[0].Body != "Weekly stock-up" {
				return fmt.Errorf("unexpected TJ comments: %+v", exp.Comments)
			}
			if len(exp.Reactions) != 1 || exp.Reactions[0].Emoji != "🛒" {
				return fmt.Errorf("unexpected TJ reactions: %+v", exp.Reactions)
			}
			if exp.Metadata["order_ref"] != "TJ-42" || exp.Metadata["store"] != "Trader Joe's" {
				return fmt.Errorf("unexpected TJ metadata: %v", exp.Metadata)
			}
		case "Target Supplies":
			foundItemized = true
			if len(exp.Items) != 1 || exp.Items[0].Name != "Paper Towels" {
				return fmt.Errorf("expected itemized Paper Towels in JSON backup, got %+v", exp.Items)
			}
		}
	}
	if !foundTJ || !foundItemized {
		return fmt.Errorf("missing expected expenses in JSON backup: tj=%t itemized=%t", foundTJ, foundItemized)
	}
	if len(b.ReactionRows) != 1 || b.ReactionRows[0].Emoji != "🛒" || b.ReactionRows[0].ID == "" || b.ReactionRows[0].CreatedAt == "" {
		return fmt.Errorf("unexpected raw reaction_rows: %+v", b.ReactionRows)
	}
	if len(b.Snapshots.ExpenseUserSnapshots) == 0 {
		return fmt.Errorf("expected expense_user_snapshots in JSON backup")
	}
	if len(b.Snapshots.RefundUserSnapshots) == 0 {
		return fmt.Errorf("expected refund_user_snapshots in JSON backup")
	}
	if len(b.Checkpoints) != 2 {
		return fmt.Errorf("checkpoints len = %d, want 2", len(b.Checkpoints))
	}
	if len(b.SettlementUserCheckpoints) != 2 {
		return fmt.Errorf("settlement_user_checkpoints len = %d, want 2", len(b.SettlementUserCheckpoints))
	}
	if len(b.Adjustments) != 2 {
		return fmt.Errorf("adjustments len = %d, want 2", len(b.Adjustments))
	}
	if len(b.Refunds) != 1 || b.Refunds[0].AmountMinor != 1000 || b.Refunds[0].Description != "Returned bruised produce" {
		return fmt.Errorf("unexpected refunds in JSON backup: %+v", b.Refunds)
	}
	if len(b.RecurringRules) != 1 || b.RecurringRules[0].Description != "Trader Joe's Groceries" {
		return fmt.Errorf("unexpected recurring_rules in JSON backup: %+v", b.RecurringRules)
	}
	if len(b.ActivityLogs) == 0 {
		return fmt.Errorf("expected activity_logs in JSON backup")
	}
	return nil
}

func (sc *scenarioContext) givenAddUntaggedExpenseInMonth(actorName, desc, amtStr, month string) error {
	sc.allowSeedOwed = false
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
		"expense_date":    month + "-15",
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
		"split_mode":      "equal",
		"participants":    sc.allActiveGroupUserIDs(),
	}, actor.ID, &detail)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("create untagged expense %q failed (%d): %s %v", desc, code, string(body), err)
	}
	sc.expensesByDesc[desc] = detail.ID
	return nil
}

func (sc *scenarioContext) thenSpendingHasUntaggedBucket(month, netStr string) error {
	wantNet, err := parseDollarMinor(netStr)
	if err != nil {
		return err
	}
	var summary api.SpendingSummaryDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/spending?month=%s", sc.activeGroup, month), nil, sc.activeUserID, &summary)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get spending failed (%d): %s %v", code, string(body), err)
	}
	if !summary.HasUntagged {
		return fmt.Errorf("expected has_untagged true")
	}
	for _, t := range summary.ByTag {
		if t.Tag == "No tag" && t.Untagged && t.NetSpendMinor == wantNet {
			return nil
		}
	}
	return fmt.Errorf("expected No tag bucket with net %d, got %+v", wantNet, summary.ByTag)
}

func (sc *scenarioContext) whenFilterSpendingUntaggedWithItems(actorName, month string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	var summary api.SpendingSummaryDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/spending?month=%s&untagged=true&include_items=true", sc.activeGroup, month), nil, actor.ID, &summary)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("filter untagged failed (%d): %s %v", code, string(body), err)
	}
	sc.lastSpending = &summary
	return nil
}

func (sc *scenarioContext) thenOnlyExpenseReturnedWithNetSpend(desc, netStr string) error {
	wantNet, err := parseDollarMinor(netStr)
	if err != nil {
		return err
	}
	if sc.lastSpending == nil {
		return fmt.Errorf("no spending summary")
	}
	if sc.lastSpending.NetSpendMinor != wantNet {
		return fmt.Errorf("expected NetSpend %d, got %d", wantNet, sc.lastSpending.NetSpendMinor)
	}
	if len(sc.lastSpending.Items) != 1 || (sc.lastSpending.Items[0].Description != desc && sc.lastSpending.Items[0].Payee != desc) {
		return fmt.Errorf("expected only %q, got %+v", desc, sc.lastSpending.Items)
	}
	return nil
}

func (sc *scenarioContext) whenFilterSpendingTagAndUntagged(actorName, month, tag string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	code, body, _, err := sc.do(http.MethodGet, fmt.Sprintf("/api/groups/%s/spending?month=%s&tag=%s&untagged=true", sc.activeGroup, month, tag), nil, actor.ID)
	if err != nil {
		return err
	}
	sc.lastStatus, sc.lastBody = code, body
	return nil
}

func (sc *scenarioContext) thenSpendingRejectedHTTP(want int) error {
	if sc.lastStatus != want {
		return fmt.Errorf("expected HTTP %d, got %d: %s", want, sc.lastStatus, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) givenAddMixedCartExpense(actorName, desc, parentCat, date, totalStr, taxStr, i1Name, i1AmtStr, i2Name, i2AmtStr, i2Cat string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	total, _ := parseDollarMinor(totalStr)
	tax, _ := parseDollarMinor(taxStr)
	a1, _ := parseDollarMinor(i1AmtStr)
	a2, _ := parseDollarMinor(i2AmtStr)
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    date,
		"amount_minor":    total,
		"paid_by_user_id": actor.ID,
		"category":        parentCat,
		"split_mode":      "equal",
		"participants":    sc.allActiveGroupUserIDs(),
		"tax_minor":       tax,
		"items": []map[string]any{
			{"name": i1Name, "amount_minor": a1, "quantity": 1, "assigned_user_ids": []string{}},
			{"name": i2Name, "amount_minor": a2, "quantity": 1, "assigned_user_ids": []string{}, "category": i2Cat},
		},
	}, actor.ID, &detail)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("create mixed cart expense failed (%d): %s %v", code, string(body), err)
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[desc] = detail.ID
	return nil
}

func (sc *scenarioContext) givenConfirmItemRefundOnMixedCart(actorName, itemName, expDesc, month string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[expDesc]
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), nil, actor.ID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get mixed cart failed (%d): %s %v", code, string(body), err)
	}
	var itemID string
	for _, it := range detail.Items {
		if it.Name == itemName {
			itemID = it.ID
			break
		}
	}
	if itemID == "" {
		return fmt.Errorf("item %q not found on %q", itemName, expDesc)
	}
	code, body, _, err = sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", sc.activeGroup, expID), map[string]any{
		"refund_date":         month + "-21",
		"mode":                "items",
		"status":              "confirmed",
		"received_by_user_id": actor.ID,
		"items":               []map[string]any{{"expense_item_id": itemID, "quantity": 1}},
	}, actor.ID)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("refund mixed cart item failed (%d): %s %v", code, string(body), err)
	}
	return nil
}

func (sc *scenarioContext) thenSpendingTwoCategoryNet(month, net1Str, cat1, net2Str, cat2 string) error {
	return sc.thenMonthlySpendingTwoCategories(month, net1Str, cat1, net2Str, cat2)
}

func (sc *scenarioContext) whenFilterSpendingCategoryWithItems(actorName, month, category string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	var summary api.SpendingSummaryDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/spending?month=%s&category=%s&include_items=true", sc.activeGroup, month, category), nil, actor.ID, &summary)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("filter category spending failed (%d): %s %v", code, string(body), err)
	}
	sc.lastSpending = &summary
	return nil
}

func (sc *scenarioContext) thenMatchingItemsFilteredMinor(wantMinor int64, desc string) error {
	if sc.lastSpending == nil {
		return fmt.Errorf("no spending summary")
	}
	for _, it := range sc.lastSpending.Items {
		if (it.Description == desc || it.Payee == desc) && it.Kind == "expense" {
			if it.FilteredCategoryMinor != wantMinor {
				return fmt.Errorf("expected filtered_category_minor %d for %q, got %d", wantMinor, desc, it.FilteredCategoryMinor)
			}
			return nil
		}
	}
	return fmt.Errorf("expense %q not found in spending items: %+v", desc, sc.lastSpending.Items)
}

func (sc *scenarioContext) whenRequestSpendingTrends(actorName string, months int, endMonth string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	var trends api.SpendingTrendsDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/spending/trends?month=%s&months=%d", sc.activeGroup, endMonth, months), nil, actor.ID, &trends)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get trends failed (%d): %s %v", code, string(body), err)
	}
	sc.lastTrends = &trends
	return nil
}

func (sc *scenarioContext) thenTrendsChronologicalAvgDelta(m1, m2, m3, avgStr, deltaStr string) error {
	wantAvg, err := parseDollarMinor(avgStr)
	if err != nil {
		return err
	}
	wantDelta, err := sc.parseOptionalSignedMinor(deltaStr)
	if err != nil {
		return err
	}
	if sc.lastTrends == nil || len(sc.lastTrends.Points) != 3 {
		return fmt.Errorf("expected 3 trend points, got %+v", sc.lastTrends)
	}
	if sc.lastTrends.Points[0].Month != m1 || sc.lastTrends.Points[1].Month != m2 || sc.lastTrends.Points[2].Month != m3 {
		return fmt.Errorf("unexpected month order: %+v", sc.lastTrends.Points)
	}
	if sc.lastTrends.AverageNetSpendMinor != wantAvg {
		return fmt.Errorf("expected avg %d, got %d", wantAvg, sc.lastTrends.AverageNetSpendMinor)
	}
	if sc.lastTrends.DeltaVsPriorMinor == nil || *sc.lastTrends.DeltaVsPriorMinor != wantDelta {
		return fmt.Errorf("expected delta %d, got %v", wantDelta, sc.lastTrends.DeltaVsPriorMinor)
	}
	return nil
}

func (sc *scenarioContext) whenBulkAttachRecurring(actorName string, wantCount int, desc, ruleDesc string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	ruleID := sc.recurringByDesc[ruleDesc]
	var linkable struct {
		Expenses []struct {
			ID string `json:"id"`
		} `json:"expenses"`
	}
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/recurring/%s/linkable-expenses", sc.activeGroup, ruleID), nil, actor.ID, &linkable)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get linkable expenses failed (%d): %s %v", code, string(body), err)
	}
	ids := make([]string, 0, len(linkable.Expenses))
	for _, it := range linkable.Expenses {
		ids = append(ids, it.ID)
	}
	if len(ids) != wantCount {
		return fmt.Errorf("expected %d linkable expenses for %q, got %d", wantCount, desc, len(ids))
	}
	sc.lastBulkRuleIDs = ids
	code, body, _, err = sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring/%s/links", sc.activeGroup, ruleID), map[string]any{
		"expense_ids": ids,
	}, actor.ID)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("bulk link failed (%d): %s %v", code, string(body), err)
	}
	return nil
}

func (sc *scenarioContext) whenBulkDetachRecurring(actorName string, wantCount int, _ string, ruleDesc string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	ruleID := sc.recurringByDesc[ruleDesc]
	if len(sc.lastBulkRuleIDs) != wantCount {
		return fmt.Errorf("expected %d stored bulk IDs, got %d", wantCount, len(sc.lastBulkRuleIDs))
	}
	code, body, _, err := sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring/%s/unlinks", sc.activeGroup, ruleID), map[string]any{
		"expense_ids": sc.lastBulkRuleIDs,
	}, actor.ID)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("bulk unlink failed (%d): %s %v", code, string(body), err)
	}
	return nil
}
