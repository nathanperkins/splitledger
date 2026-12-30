package bdd_test

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func registerExpenseSplitsSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	// --- 01: Expenses, default splits, split modes, tags, reactions, filtering ---
	ctx.Step(`^"([^"]*)" adds an expense:$`, sc.whenUserAddsExpenseTable)
	ctx.Step(`^the expense splits total exactly "([^"]*)"$`, sc.thenExpenseSplitsTotal)
	ctx.Step(`^member owed amounts are deterministic:$`, sc.thenMemberOwedDeterministic)
	ctx.Step(`^all group net balances sum to "([^"]*)"$`, sc.thenAllBalancesSumTo)

	ctx.Step(`^"([^"]*)" default split is "([^"]*)" with "([^"]*)"$`, sc.givenGroupDefaultSplit)
	ctx.Step(`^"([^"]*)" adds (?:an|a new) expense "([^"]*)" for "([^"]*)" paid by "([^"]*)" without overriding the split$`, sc.whenAddExpenseDefaultSplit)
	ctx.Step(`^"([^"]*)" owes "([^"]*)" and "([^"]*)" owes "([^"]*)"$`, sc.thenTwoMembersOwe)
	ctx.Step(`^"([^"]*)" changes "([^"]*)" default split to "equal" \(50/50\)$`, sc.whenChangeDefaultSplitEqual)
	ctx.Step(`^"([^"]*)" (?:remains|is) split "([^"]*)"$`, sc.thenExpenseSplitIs)

	ctx.Step(`^"([^"]*)" adds an expense "([^"]*)" for "([^"]*)" paid by "([^"]*)" using "([^"]*)" with "([^"]*)"$`, sc.whenAddExpenseWithMode)
	ctx.Step(`^"([^"]*)" owes "([^"]*)" and "([^"]*)" has net balance "([^"]*)"$`, sc.thenMemberOwesAndOtherNet)

	ctx.Step(`^"([^"]*)" attempts to add an expense "([^"]*)" for "([^"]*)" with exact splits "([^"]*)"$`, sc.whenAttemptInvalidExactSplit)
	ctx.Step(`^the request is rejected with a validation error explaining exact splits must sum to "([^"]*)"$`, sc.thenRejectedExactSplitSum)
	ctx.Step(`^no expense is created$`, sc.thenNoExpenseCreated)

	ctx.Step(`^"([^"]*)" adds an itemized expense "([^"]*)" on "([^"]*)" paid by "([^"]*)":$`, sc.whenDraftItemizedExpense)
	ctx.Step(`^tax is "([^"]*)" and tip is "([^"]*)"$`, sc.whenSubmitItemizedWithTaxTip)
	ctx.Step(`^the computed grand total is "([^"]*)"$`, sc.thenComputedGrandTotal)
	ctx.Step(`^"([^"]*)" owes "([^"]*)" "([^"]*)"$`, sc.userOwesUser)
}

func (sc *scenarioContext) whenUserAddsExpenseTable(actorName string, tbl *godog.Table) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	rows := tableToMaps(tbl)
	if len(rows) == 0 {
		return fmt.Errorf("expected at least one expense row")
	}
	row := rows[0]
	amt, err := parseDollarMinor(row["amount"])
	if err != nil {
		return err
	}
	paidBy, err := sc.userByName(row["paid_by"])
	if err != nil {
		return err
	}
	var participants []string
	for _, pn := range parseCSVNames(row["participants"]) {
		pu, err := sc.userByName(pn)
		if err != nil {
			return err
		}
		participants = append(participants, pu.ID)
	}
	var tags []string
	if row["tags"] != "" {
		for _, t := range strings.Split(row["tags"], ",") {
			tags = append(tags, strings.TrimSpace(t))
		}
	}

	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     row["description"],
		"expense_date":    row["date"],
		"icon":            row["icon"],
		"tags":            tags,
		"amount_minor":    amt,
		"paid_by_user_id": paidBy.ID,
		"split_mode":      row["split_mode"],
		"participants":    participants,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create expense failed (%d): %s", code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[detail.Description] = detail.ID
	return nil
}

func (sc *scenarioContext) thenExpenseSplitsTotal(expected string) error {
	if sc.lastExpense == nil || len(sc.lastExpense.Splits) == 0 {
		return fmt.Errorf("expected non-empty expense splits")
	}
	_, want, err := parseCurrencyMinor(expected)
	if err != nil {
		return err
	}
	var sum int64
	for _, sp := range sc.lastExpense.Splits {
		sum += sp.OwedMinor
	}
	if sum != want {
		return fmt.Errorf("splits sum = %d, want %d", sum, want)
	}
	return nil
}

func (sc *scenarioContext) thenMemberOwedDeterministic(tbl *godog.Table) error {
	rows := tableToMaps(tbl)
	if len(rows) == 0 {
		return fmt.Errorf("expected expected owed rows")
	}
	owedByName := make(map[string]int64, len(sc.lastExpense.Splits))
	for _, sp := range sc.lastExpense.Splits {
		owedByName[sp.UserName] = sp.OwedMinor
	}
	if len(owedByName) != len(rows) {
		return fmt.Errorf("split participant count = %d, want %d", len(owedByName), len(rows))
	}
	for _, row := range rows {
		_, want, err := parseCurrencyMinor(row["owed"])
		if err != nil {
			return err
		}
		got, ok := owedByName[row["member"]]
		if !ok {
			return fmt.Errorf("member %q missing from splits %+v", row["member"], owedByName)
		}
		if got != want {
			return fmt.Errorf("%s owed = %s, want %s", row["member"], ledger.FormatMinor(got), ledger.FormatMinor(want))
		}
	}
	return nil
}

func (sc *scenarioContext) thenAllBalancesSumTo(expected string) error {
	want, err := parseDollarMinor(expected)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.Balances) == 0 {
		return fmt.Errorf("expected non-empty balances")
	}
	var sum int64
	for _, b := range l.Balances {
		sum += b.BalanceMinor
	}
	if sum != want {
		return fmt.Errorf("balance sum = %s, want %s", ledger.FormatMinor(sum), ledger.FormatMinor(want))
	}
	return nil
}

func (sc *scenarioContext) givenGroupDefaultSplit(groupName, mode, config string) error {
	gid, ok := sc.groupsByName[groupName]
	if !ok {
		return fmt.Errorf("unknown group %q", groupName)
	}
	pairs, err := parseSplitPairs(config)
	if err != nil {
		return err
	}
	cfg := map[string]any{}
	switch mode {
	case "percent":
		pcts := map[string]float64{}
		for name, raw := range pairs {
			u, err := sc.userByName(name)
			if err != nil {
				return err
			}
			v, err := strconv.ParseFloat(strings.TrimSuffix(raw, "%"), 64)
			if err != nil {
				return err
			}
			pcts[u.ID] = v
		}
		cfg["percents"] = pcts
	case "shares":
		sh := map[string]float64{}
		for name, raw := range pairs {
			u, err := sc.userByName(name)
			if err != nil {
				return err
			}
			v, err := strconv.ParseFloat(raw, 64)
			if err != nil {
				return err
			}
			sh[u.ID] = v
		}
		cfg["shares"] = sh
	}
	code, body, err := sc.doJSON(http.MethodPatch, fmt.Sprintf("/api/groups/%s/default-split", gid), map[string]any{
		"default_split_mode":   mode,
		"default_split_config": cfg,
	}, sc.activeUserID, nil)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("update default split failed (%d): %s", code, string(body))
	}
	return nil
}

func (sc *scenarioContext) whenAddExpenseDefaultSplit(actorName, desc, amount, paidByName string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	paidBy, err := sc.userByName(paidByName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amount)
	if err != nil {
		return err
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    "2026-12-18",
		"amount_minor":    amt,
		"paid_by_user_id": paidBy.ID,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create default-split expense failed (%d): %s", code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[detail.Description] = detail.ID
	return nil
}

func (sc *scenarioContext) thenTwoMembersOwe(n1, a1, n2, a2 string) error {
	owed := map[string]int64{}
	for _, sp := range sc.lastExpense.Splits {
		owed[sp.UserName] = sp.OwedMinor
	}
	if len(owed) != 2 {
		return fmt.Errorf("expected 2 splits, got %d (%+v)", len(owed), owed)
	}
	g1, ok1 := owed[n1]
	g2, ok2 := owed[n2]
	if !ok1 || !ok2 {
		return fmt.Errorf("missing expected split member(s) %s/%s in %+v", n1, n2, owed)
	}
	w1, err := parseDollarMinor(a1)
	if err != nil {
		return err
	}
	w2, err := parseDollarMinor(a2)
	if err != nil {
		return err
	}
	if g1 != w1 || g2 != w2 {
		return fmt.Errorf("got %s=%s, %s=%s; want %s, %s",
			n1, ledger.FormatMinor(g1), n2, ledger.FormatMinor(g2),
			ledger.FormatMinor(w1), ledger.FormatMinor(w2))
	}
	return nil
}

func (sc *scenarioContext) whenChangeDefaultSplitEqual(actorName, groupName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	gid := sc.groupsByName[groupName]
	code, body, err := sc.doJSON(http.MethodPatch, fmt.Sprintf("/api/groups/%s/default-split", gid), map[string]any{
		"default_split_mode":   "equal",
		"default_split_config": map[string]any{},
	}, actor.ID, nil)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("change default split to equal failed (%d): %s", code, string(body))
	}
	return nil
}

func (sc *scenarioContext) thenExpenseSplitIs(desc, spec string) error {
	expID, ok := sc.expensesByDesc[desc]
	if !ok {
		return fmt.Errorf("unknown expense %q", desc)
	}
	detail, err := sc.getExpense(sc.activeGroup, expID, sc.activeUserID)
	if err != nil {
		return err
	}
	owed := map[string]int64{}
	for _, sp := range detail.Splits {
		owed[sp.UserName] = sp.OwedMinor
	}
	pairs, err := parseSplitPairs(spec)
	if err != nil {
		return err
	}
	if len(owed) != len(pairs) {
		return fmt.Errorf("%s split count = %d, want %d", desc, len(owed), len(pairs))
	}
	for name, amtStr := range pairs {
		want, err := parseDollarMinor(amtStr)
		if err != nil {
			return err
		}
		got, found := owed[name]
		if !found {
			return fmt.Errorf("%s missing split for %s", desc, name)
		}
		if got != want {
			return fmt.Errorf("%s split for %s = %s, want %s", desc, name, ledger.FormatMinor(got), ledger.FormatMinor(want))
		}
	}
	return nil
}

func (sc *scenarioContext) whenAddExpenseWithMode(actorName, desc, amount, paidByName, mode, config string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	paidBy, err := sc.userByName(paidByName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amount)
	if err != nil {
		return err
	}
	pairs, err := parseSplitPairs(config)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"description":     desc,
		"expense_date":    "2026-12-18",
		"amount_minor":    amt,
		"paid_by_user_id": paidBy.ID,
		"split_mode":      mode,
	}
	switch mode {
	case "exact":
		m := map[string]int64{}
		for name, raw := range pairs {
			u, err := sc.userByName(name)
			if err != nil {
				return err
			}
			c, err := parseDollarMinor(raw)
			if err != nil {
				return err
			}
			m[u.ID] = c
		}
		payload["exact_minor"] = m
	case "percent":
		m := map[string]float64{}
		for name, raw := range pairs {
			u, err := sc.userByName(name)
			if err != nil {
				return err
			}
			v, err := strconv.ParseFloat(strings.TrimSuffix(raw, "%"), 64)
			if err != nil {
				return err
			}
			m[u.ID] = v
		}
		payload["percents"] = m
	case "shares":
		m := map[string]float64{}
		for name, raw := range pairs {
			u, err := sc.userByName(name)
			if err != nil {
				return err
			}
			v, err := strconv.ParseFloat(raw, 64)
			if err != nil {
				return err
			}
			m[u.ID] = v
		}
		payload["shares"] = m
	}

	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), payload, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create %s expense failed (%d): %s", mode, code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[detail.Description] = detail.ID
	return nil
}

func (sc *scenarioContext) thenMemberOwesAndOtherNet(owedName, owedAmt, otherName, otherNet string) error {
	wantOwed, err := parseDollarMinor(owedAmt)
	if err != nil {
		return err
	}
	wantNet, err := parseDollarMinor(otherNet)
	if err != nil {
		return err
	}
	var gotOwed int64
	foundSplit := false
	for _, sp := range sc.lastExpense.Splits {
		if sp.UserName == owedName {
			gotOwed = sp.OwedMinor
			foundSplit = true
		}
	}
	if !foundSplit {
		return fmt.Errorf("member %q missing from expense splits %+v", owedName, sc.lastExpense.Splits)
	}
	if gotOwed != wantOwed {
		return fmt.Errorf("%s owed = %s, want %s", owedName, ledger.FormatMinor(gotOwed), ledger.FormatMinor(wantOwed))
	}
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	foundBal := false
	for _, b := range l.Balances {
		if b.Name == otherName {
			foundBal = true
			if b.BalanceMinor != wantNet {
				return fmt.Errorf("%s net balance = %s, want %s", otherName, ledger.FormatSignedMinor(b.BalanceMinor), ledger.FormatSignedMinor(wantNet))
			}
		}
	}
	if !foundBal {
		return fmt.Errorf("member %q missing from balances %+v", otherName, l.Balances)
	}
	return nil
}

func (sc *scenarioContext) whenAttemptInvalidExactSplit(actorName, desc, amount, config string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amount)
	if err != nil {
		return err
	}
	pairs, err := parseSplitPairs(config)
	if err != nil {
		return err
	}
	exact := map[string]int64{}
	for name, raw := range pairs {
		u, err := sc.userByName(name)
		if err != nil {
			return err
		}
		c, err := parseDollarMinor(raw)
		if err != nil {
			return err
		}
		exact[u.ID] = c
	}
	_, _, err = sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    "2026-12-18",
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
		"split_mode":      "exact",
		"exact_minor":     exact,
	}, actor.ID, nil)
	return err
}

func (sc *scenarioContext) thenRejectedExactSplitSum(expectedSum string) error {
	if sc.lastStatus != http.StatusUnprocessableEntity {
		return fmt.Errorf("status = %d, want 422 (body=%s)", sc.lastStatus, string(sc.lastBody))
	}
	if !strings.Contains(string(sc.lastBody), expectedSum) {
		return fmt.Errorf("expected error mentioning %s, got %s", expectedSum, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) thenNoExpenseCreated() error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenExpenses) != 0 {
		return fmt.Errorf("expected 0 expenses, got %d", len(l.OpenExpenses))
	}
	return nil
}

func (sc *scenarioContext) whenDraftItemizedExpense(_, desc, date, paidByName string, tbl *godog.Table) error {
	sc.allowSeedOwed = false
	paidBy, err := sc.userByName(paidByName)
	if err != nil {
		return err
	}
	var items []api.ExpenseItemDTO
	for _, row := range tableToMaps(tbl) {
		qty, err := strconv.Atoi(row["qty"])
		if err != nil {
			return err
		}
		amt, err := parseDollarMinor(row["amount"])
		if err != nil {
			return err
		}
		var assigned []string
		for _, n := range parseCSVNames(row["assigned_to"]) {
			u, err := sc.userByName(n)
			if err != nil {
				return err
			}
			assigned = append(assigned, u.ID)
		}
		items = append(items, api.ExpenseItemDTO{
			Name:            row["item"],
			Quantity:        qty,
			AmountMinor:     amt,
			AssignedUserIDs: assigned,
		})
	}
	sc.itemizedDraft = &pendingItemized{
		description: desc,
		date:        date,
		paidByID:    paidBy.ID,
		items:       items,
	}
	return nil
}

func (sc *scenarioContext) whenSubmitItemizedWithTaxTip(taxStr, tipStr string) error {
	tax, err := parseDollarMinor(taxStr)
	if err != nil {
		return err
	}
	tip, err := parseDollarMinor(tipStr)
	if err != nil {
		return err
	}
	if sc.receiptDraftActive {
		sc.receiptDraftTax = tax
		sc.receiptDraftTip = tip
		return nil
	}
	if sc.itemizedDraft == nil {
		return fmt.Errorf("no itemized draft prepared")
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     sc.itemizedDraft.description,
		"expense_date":    sc.itemizedDraft.date,
		"paid_by_user_id": sc.itemizedDraft.paidByID,
		"split_mode":      "itemized",
		"items":           sc.itemizedDraft.items,
		"tax_minor":       tax,
		"tip_minor":       tip,
	}, sc.activeUserID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create itemized expense failed (%d): %s", code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[detail.Description] = detail.ID
	sc.itemizedDraft = nil
	return nil
}

func (sc *scenarioContext) thenComputedGrandTotal(expected string) error {
	want, err := parseDollarMinor(expected)
	if err != nil {
		return err
	}
	if sc.lastExpense.AmountMinor != want {
		return fmt.Errorf("grand total = %s, want %s", ledger.FormatMinor(sc.lastExpense.AmountMinor), ledger.FormatMinor(want))
	}
	return nil
}

func (sc *scenarioContext) userOwesUser(fromName, toName, expected string) error {
	// Strictly gated: seeding is only permitted before any expense/settlement/attempt runs
	// (used solely by `Given "Sam" owes "Alex" "$42.50"` in specs/06).
	if sc.allowSeedOwed {
		sc.allowSeedOwed = false
		from, err := sc.userByName(fromName)
		if err != nil {
			return err
		}
		to, err := sc.userByName(toName)
		if err != nil {
			return err
		}
		want, err := parseDollarMinor(expected)
		if err != nil {
			return err
		}
		var detail api.ExpenseDetailDTO
		code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
			"description":     "Seeded Balance",
			"expense_date":    "2026-12-20",
			"amount_minor":    want,
			"paid_by_user_id": to.ID,
			"split_mode":      "exact",
			"exact_minor": map[string]int64{
				from.ID: want,
				to.ID:   0,
			},
		}, to.ID, &detail)
		if err != nil {
			return err
		}
		if code != http.StatusCreated {
			return fmt.Errorf("seed balance expense failed (%d): %s", code, string(body))
		}
		sc.expensesByDesc[detail.Description] = detail.ID
		return sc.thenUserOwesUserStrict(fromName, toName, expected)
	}
	return sc.thenUserOwesUserStrict(fromName, toName, expected)
}

func (sc *scenarioContext) thenUserOwesUserStrict(fromName, toName, expected string) error {
	from, err := sc.userByName(fromName)
	if err != nil {
		return err
	}
	to, err := sc.userByName(toName)
	if err != nil {
		return err
	}
	want, err := parseDollarMinor(expected)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, from.ID, false, "", "")
	if err != nil {
		return err
	}
	var got int64
	found := false
	for _, tr := range l.SimplifiedTransfers {
		if tr.FromUserID == from.ID && tr.ToUserID == to.ID {
			got = tr.AmountMinor
			found = true
		}
	}
	if !found && want != 0 {
		return fmt.Errorf("expected transfer %s -> %s for %s, got %+v", fromName, toName, ledger.FormatMinor(want), l.SimplifiedTransfers)
	}
	if got != want {
		return fmt.Errorf("%s owes %s = %s, want %s (transfers=%+v)", fromName, toName, ledger.FormatMinor(got), ledger.FormatMinor(want), l.SimplifiedTransfers)
	}
	return nil
}
