package bdd_test

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
)

func registerRecurringCadenceSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	ctx.Step(`^"([^"]*)" creates a custom recurring rule "([^"]*)" for "([^"]*)" every (\d+) "([^"]*)" starting "([^"]*)"$`, sc.whenUserCreatesCustomRecurringRule)
	ctx.Step(`^the recurring "([^"]*)" rule has frequency "([^"]*)" and repeats every (\d+) "([^"]*)"$`, sc.thenRecurringRuleHasCadence)
	ctx.Step(`^the recurring "([^"]*)" rule repeats every (\d+) "([^"]*)"$`, sc.thenRecurringRuleRepeatsEvery)
	ctx.Step(`^"([^"]*)" confirms the suggested "([^"]*)" bill for "([^"]*)"$`, sc.whenUserConfirmsSuggestedBill)
}

func (sc *scenarioContext) whenUserCreatesCustomRecurringRule(userName, payee, amtStr string, count int, unit, startDate string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	parts := strings.Split(startDate, "-")
	if len(parts) != 3 {
		return fmt.Errorf("invalid startDate %q", startDate)
	}
	dayOfMonth, err := strconv.Atoi(parts[2])
	if err != nil {
		return fmt.Errorf("invalid day in %q: %w", startDate, err)
	}
	var created api.RecurringRuleDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring", sc.activeGroup), map[string]any{
		"payee":           payee,
		"description":     payee,
		"amount_minor":    amt,
		"paid_by_user_id": u.ID,
		"frequency":       "custom",
		"interval_count":  count,
		"interval_unit":   unit,
		"day_of_month":    dayOfMonth,
		"next_run_date":   startDate,
	}, u.ID, &created)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create custom recurring rule %q failed (%d): %s", payee, code, string(body))
	}
	sc.recurringByDesc[payee] = created.ID
	sc.lastRecurring = &created
	return nil
}

func (sc *scenarioContext) thenRecurringRuleHasCadence(desc, wantFreq string, wantCount int, wantUnit string) error {
	rule, err := sc.fetchRecurringRuleByDesc(desc)
	if err != nil {
		return err
	}
	if rule.Frequency != wantFreq || rule.IntervalCount != wantCount || rule.IntervalUnit != wantUnit {
		return fmt.Errorf("rule %q cadence = (%q, %d, %q), want (%q, %d, %q)", desc, rule.Frequency, rule.IntervalCount, rule.IntervalUnit, wantFreq, wantCount, wantUnit)
	}
	return nil
}

func (sc *scenarioContext) thenRecurringRuleRepeatsEvery(desc string, wantCount int, wantUnit string) error {
	rule, err := sc.fetchRecurringRuleByDesc(desc)
	if err != nil {
		return err
	}
	if rule.IntervalCount != wantCount || rule.IntervalUnit != wantUnit {
		return fmt.Errorf("rule %q interval = (%d, %q), want (%d, %q)", desc, rule.IntervalCount, rule.IntervalUnit, wantCount, wantUnit)
	}
	return nil
}

func (sc *scenarioContext) fetchRecurringRuleByDesc(desc string) (*api.RecurringRuleDTO, error) {
	ruleID := sc.recurringByDesc[desc]
	if ruleID == "" {
		return nil, fmt.Errorf("unknown recurring rule %q", desc)
	}
	var detail api.RecurringRuleDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/recurring/%s", sc.activeGroup, ruleID), nil, sc.activeUserID, &detail)
	if err != nil || code != http.StatusOK {
		return nil, fmt.Errorf("get recurring rule %q failed (%d, %v): %s", desc, code, err, string(body))
	}
	return &detail.Rule, nil
}

func (sc *scenarioContext) whenUserConfirmsSuggestedBill(userName, desc, expectedDate string) error {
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
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring/%s/confirm", sc.activeGroup, ruleID), map[string]any{
		"expected_run_date": expectedDate,
	}, u.ID, &res)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("confirm recurring rule %q failed (%d, %v): %s", desc, code, err, string(body))
	}
	sc.lastRecurring = &res.Rule
	return nil
}
