package bdd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func registerExpenseSocialSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	ctx.Step(`^"([^"]*)" adds "([^"]*)" for "([^"]*)" tagged "([^"]*)" with metadata '([^']*)'$`, sc.givenAddExpenseTaggedMetadata)
	ctx.Step(`^"([^"]*)" starts a new expense for "([^"]*)"$`, sc.whenSuggestTagsFor)
	ctx.Step(`^SplitLedger auto-suggests tags "([^"]*)" from group merchant history$`, sc.thenAutoSuggestedTags)
	ctx.Step(`^"([^"]*)" can edit tags or add arbitrary metadata keys before saving$`, sc.thenCanEditTagsAndMetadata)

	ctx.Step(`^"([^"]*)" adds an expense "([^"]*)" for "([^"]*)" split equally with comment "([^"]*)"$`, sc.givenAddExpenseEqualWithComment)
	ctx.Step(`^"([^"]*)" adds reactions "([^"]*)" and "([^"]*)" to "([^"]*)"$`, sc.whenAddTwoReactionsToExpense)
	ctx.Step(`^"([^"]*)" adds reaction "([^"]*)" to "([^"]*)"$`, sc.whenAddReactionToExpense)
	ctx.Step(`^"([^"]*)" adds reaction "([^"]*)" to the comment "([^"]*)"$`, sc.whenAddReactionToComment)
	ctx.Step(`^"([^"]*)" displays reactions "([^"]*)" \(([^)]*)\) and "([^"]*)" \(([^)]*)\)$`, sc.thenExpenseDisplaysTwoReactions)
	ctx.Step(`^the comment displays reaction "([^"]*)" \(([^)]*)\)$`, sc.thenCommentDisplaysReaction)
	ctx.Step(`^"([^"]*)" toggles off reaction "([^"]*)" on "([^"]*)"$`, sc.whenRemoveReactionFromExpense)
	ctx.Step(`^only "([^"]*)" \(([^)]*)\) remains on "([^"]*)"$`, sc.thenOnlyOneReactionRemains)

	ctx.Step(`^"([^"]*)" adds an expense "([^"]*)" for "([^"]*)" split equally with "([^"]*)" and comment "([^"]*)"$`, sc.givenAddExpenseEqualWithPartnerAndComment)
	ctx.Step(`^"([^"]*)" edits "([^"]*)" from "([^"]*)" to "([^"]*)"$`, sc.whenEditExpenseAmount)
	ctx.Step(`^"([^"]*)" displays one expense card for "([^"]*)" showing "([^"]*)"$`, sc.thenGroupShowsOneExpenseCard)
	ctx.Step(`^no adjustment card is created because the expense is unsettled$`, sc.thenNoAdjustmentCreated)
	ctx.Step(`^opening "([^"]*)" item history shows:$`, sc.thenOpeningExpenseHistoryShows)

	ctx.Step(`^"([^"]*)" adds an expense "([^"]*)" for "([^"]*)" split equally with "([^"]*)"$`, sc.givenAddExpenseEqualWithPartner)
	ctx.Step(`^"([^"]*)" deletes "([^"]*)"$`, sc.whenDeleteExpense)
	ctx.Step(`^"([^"]*)" no longer appears in the open cycle$`, sc.thenExpenseNotInOpenCycle)
	ctx.Step(`^"([^"]*)" net balances are all "([^"]*)"$`, sc.thenAllBalancesEqual)
	ctx.Step(`^"([^"]*)" clicks "Undo" on the delete entry in the Activity Log$`, sc.whenUndoDeleteFromActivityLog)
	ctx.Step(`^"([^"]*)" reappears in the open cycle$`, sc.thenExpenseInOpenCycle)

	ctx.Step(`^"([^"]*)" adds an expense "([^"]*)" for "([^"]*)" tagged "([^"]*)" split equally$`, sc.givenAddExpenseTaggedEqual)
	ctx.Step(`^"([^"]*)" filters the ledger by tag "([^"]*)" and searches "([^"]*)"$`, sc.whenFilterLedger)
	ctx.Step(`^"([^"]*)" filters the ledger from "([^"]*)" to "([^"]*)"$`, sc.whenFilterLedgerByDates)
	ctx.Step(`^only "([^"]*)" is visible in the feed$`, sc.thenOnlyExpenseVisibleInFeed)
	ctx.Step(`^the header balance still reflects the full unfiltered group balance of "([^"]*)"$`, sc.thenHeaderBalanceEquals)

}

func (sc *scenarioContext) givenAddExpenseTaggedMetadata(actorName, desc, amount, rawTags, rawMeta string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amount)
	if err != nil {
		return err
	}
	var meta map[string]string
	if err := json.Unmarshal([]byte(rawMeta), &meta); err != nil {
		return err
	}
	tags := strings.Split(rawTags, ",")
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    "2026-12-18",
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
		"tags":            tags,
		"metadata":        meta,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create tagged expense failed (%d): %s", code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[detail.Description] = detail.ID
	return nil
}

func (sc *scenarioContext) whenSuggestTagsFor(actorName, desc string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	var res tagSuggestResp
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/tags/suggest?description=%s", sc.activeGroup, url.QueryEscape(desc)), nil, actor.ID, &res)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("suggest tags failed (%d): %s", code, string(body))
	}
	sc.lastTagSuggest = &res
	return nil
}

func (sc *scenarioContext) thenAutoSuggestedTags(expectedCSV string) error {
	want := strings.Split(expectedCSV, ",")
	for i := range want {
		want[i] = strings.TrimSpace(want[i])
	}
	if !slices.Equal(sc.lastTagSuggest.Tags, want) {
		return fmt.Errorf("suggested tags = %v, want %v", sc.lastTagSuggest.Tags, want)
	}
	return nil
}

func (sc *scenarioContext) thenCanEditTagsAndMetadata(actorName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     "Trader Joe's #142",
		"expense_date":    "2026-12-19",
		"amount_minor":    4500,
		"paid_by_user_id": actor.ID,
		"tags":            []string{"groceries", "holiday"},
		"metadata":        map[string]string{"store": "Mission", "note_code": "X9"},
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create edited-tag expense failed (%d): %s", code, string(body))
	}
	if detail.Metadata["note_code"] != "X9" || !slices.Equal(detail.Tags, []string{"groceries", "holiday"}) {
		return fmt.Errorf("unexpected tags/metadata: tags=%v meta=%v", detail.Tags, detail.Metadata)
	}
	return nil
}

func (sc *scenarioContext) givenAddExpenseEqualWithComment(actorName, desc, amount, comment string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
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
		"paid_by_user_id": actor.ID,
		"comment":         comment,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create expense with comment failed (%d): %s", code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[detail.Description] = detail.ID
	for _, c := range detail.Comments {
		sc.commentsByBody[c.Body] = c.ID
	}
	return nil
}

func (sc *scenarioContext) givenAddExpenseEqualWithPartnerAndComment(actorName, desc, amount, _, comment string) error {
	return sc.givenAddExpenseEqualWithComment(actorName, desc, amount, comment)
}

func (sc *scenarioContext) givenAddExpenseEqualWithPartner(actorName, desc, amount, _ string) error {
	return sc.givenAddExpenseEqualWithComment(actorName, desc, amount, "")
}

func (sc *scenarioContext) addReaction(actorName, entityType, entityID, emoji string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	var res reactionsResp
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/reactions", sc.activeGroup), map[string]any{
		"entity_type": entityType,
		"entity_id":   entityID,
		"emoji":       emoji,
	}, actor.ID, &res)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("add reaction failed (%d): %s", code, string(body))
	}
	return nil
}

func (sc *scenarioContext) whenAddTwoReactionsToExpense(actorName, e1, e2, desc string) error {
	expID := sc.expensesByDesc[desc]
	if err := sc.addReaction(actorName, "expense", expID, e1); err != nil {
		return err
	}
	return sc.addReaction(actorName, "expense", expID, e2)
}

func (sc *scenarioContext) whenAddReactionToExpense(actorName, emoji, desc string) error {
	return sc.addReaction(actorName, "expense", sc.expensesByDesc[desc], emoji)
}

func (sc *scenarioContext) whenAddReactionToComment(actorName, emoji, commentBody string) error {
	cid, ok := sc.commentsByBody[commentBody]
	if !ok {
		return fmt.Errorf("unknown comment %q", commentBody)
	}
	return sc.addReaction(actorName, "comment", cid, emoji)
}

func checkReactionGroup(groups []api.ReactionGroupDTO, emoji, rawNames string) error {
	wantNames := parseCSVNames(rawNames)
	slices.Sort(wantNames)
	for _, g := range groups {
		if g.Emoji == emoji {
			got := slices.Clone(g.UserNames)
			slices.Sort(got)
			if !slices.Equal(got, wantNames) {
				return fmt.Errorf("reaction %s users = %v, want %v", emoji, got, wantNames)
			}
			return nil
		}
	}
	return fmt.Errorf("reaction %s not found in %+v", emoji, groups)
}

func (sc *scenarioContext) thenExpenseDisplaysTwoReactions(desc, e1, names1, e2, names2 string) error {
	detail, err := sc.getExpense(sc.activeGroup, sc.expensesByDesc[desc], sc.activeUserID)
	if err != nil {
		return err
	}
	if err := checkReactionGroup(detail.Reactions, e1, names1); err != nil {
		return err
	}
	return checkReactionGroup(detail.Reactions, e2, names2)
}

func (sc *scenarioContext) thenCommentDisplaysReaction(emoji, names string) error {
	detail, err := sc.getExpense(sc.activeGroup, sc.lastExpense.ID, sc.activeUserID)
	if err != nil {
		return err
	}
	if len(detail.Comments) == 0 {
		return fmt.Errorf("expected comment on expense")
	}
	return checkReactionGroup(detail.Comments[0].Reactions, emoji, names)
}

func (sc *scenarioContext) whenRemoveReactionFromExpense(actorName, emoji, desc string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	code, body, err := sc.doJSON(http.MethodDelete, fmt.Sprintf("/api/groups/%s/reactions", sc.activeGroup), map[string]any{
		"entity_type": "expense",
		"entity_id":   sc.expensesByDesc[desc],
		"emoji":       emoji,
	}, actor.ID, nil)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("delete reaction failed (%d): %s", code, string(body))
	}
	return nil
}

func (sc *scenarioContext) thenOnlyOneReactionRemains(emoji, names, desc string) error {
	detail, err := sc.getExpense(sc.activeGroup, sc.expensesByDesc[desc], sc.activeUserID)
	if err != nil {
		return err
	}
	if len(detail.Reactions) != 1 {
		return fmt.Errorf("expected 1 reaction group, got %d (%+v)", len(detail.Reactions), detail.Reactions)
	}
	return checkReactionGroup(detail.Reactions, emoji, names)
}

func (sc *scenarioContext) whenEditExpenseAmount(actorName, desc, _, newAmtStr string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID, ok := sc.expensesByDesc[desc]
	if !ok {
		return fmt.Errorf("unknown expense %q", desc)
	}
	amt, err := parseDollarMinor(newAmtStr)
	if err != nil {
		return err
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), map[string]any{
		"amount_minor": amt,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("PATCH expense failed (%d): %s", code, string(body))
	}
	sc.lastExpense = &detail
	return nil
}

func (sc *scenarioContext) thenGroupShowsOneExpenseCard(groupName, desc, amtStr string) error {
	gid := sc.groupsByName[groupName]
	want, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(gid, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	count := 0
	for _, e := range l.OpenExpenses {
		if e.Description == desc {
			count++
			if e.AmountMinor != want {
				return fmt.Errorf("%s amount = %s, want %s", desc, ledger.FormatMinor(e.AmountMinor), ledger.FormatMinor(want))
			}
		}
	}
	if count != 1 {
		return fmt.Errorf("expected 1 card for %q, got %d", desc, count)
	}
	return nil
}

func (sc *scenarioContext) thenNoAdjustmentCreated() error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenAdjustments) != 0 {
		return fmt.Errorf("expected 0 open adjustments, got %d", len(l.OpenAdjustments))
	}
	return nil
}

func (sc *scenarioContext) thenOpeningExpenseHistoryShows(desc string, tbl *godog.Table) error {
	detail, err := sc.getExpense(sc.activeGroup, sc.expensesByDesc[desc], sc.activeUserID)
	if err != nil {
		return err
	}
	rows := tableToMaps(tbl)
	if len(detail.History) != len(rows) {
		return fmt.Errorf("history len = %d, want %d (got %+v)", len(detail.History), len(rows), detail.History)
	}
	for i, row := range rows {
		wantEvent := row["event"]
		gotEvent := detail.History[i].Event
		// Feature 01 uses "updated" synonym for "edited".
		if wantEvent == "updated" && gotEvent == "edited" {
			gotEvent = "updated"
		}
		if gotEvent != wantEvent {
			return fmt.Errorf("history[%d].event = %q, want %q", i, detail.History[i].Event, wantEvent)
		}
		if detail.History[i].Summary != row["summary"] {
			return fmt.Errorf("history[%d].summary = %q, want %q", i, detail.History[i].Summary, row["summary"])
		}
	}
	return nil
}

func (sc *scenarioContext) whenDeleteExpense(actorName, desc string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	code, body, err := sc.doJSON(http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, sc.expensesByDesc[desc]), nil, actor.ID, nil)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("DELETE expense failed (%d): %s", code, string(body))
	}
	return nil
}

func (sc *scenarioContext) thenExpenseNotInOpenCycle(desc string) error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	for _, e := range l.OpenExpenses {
		if e.Description == desc {
			return fmt.Errorf("expected %q to not appear in open cycle", desc)
		}
	}
	return nil
}

func (sc *scenarioContext) thenAllBalancesEqual(groupName, amtStr string) error {
	want, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.groupsByName[groupName], sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.Balances) == 0 {
		return fmt.Errorf("expected non-empty balances")
	}
	for _, b := range l.Balances {
		if b.BalanceMinor != want {
			return fmt.Errorf("%s balance = %s, want %s", b.Name, ledger.FormatMinor(b.BalanceMinor), ledger.FormatMinor(want))
		}
	}
	return nil
}

func (sc *scenarioContext) whenUndoDeleteFromActivityLog(actorName string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	var actResp struct {
		Activities []api.ActivityLogDTO `json:"activities"`
	}
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/activity", sc.activeGroup), nil, actor.ID, &actResp)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("GET activity failed (%d): %s", code, string(body))
	}
	var targetExpID string
	for _, a := range actResp.Activities {
		if a.Action == "deleted" && a.CanRestore {
			targetExpID = a.EntityID
			break
		}
	}
	if targetExpID == "" {
		return fmt.Errorf("no restorable deleted entry found in activity log")
	}
	code, body, err = sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/restore", sc.activeGroup, targetExpID), nil, actor.ID, nil)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("restore expense failed (%d): %s", code, string(body))
	}
	return nil
}

func (sc *scenarioContext) thenExpenseInOpenCycle(desc string) error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	for _, e := range l.OpenExpenses {
		if e.Description == desc {
			return nil
		}
	}
	return fmt.Errorf("expected %q in open cycle", desc)
}

func (sc *scenarioContext) givenAddExpenseTaggedEqual(actorName, desc, amount, rawTags string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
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
		"paid_by_user_id": actor.ID,
		"tags":            strings.Split(rawTags, ","),
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create tagged equal expense failed (%d): %s", code, string(body))
	}
	sc.expensesByDesc[detail.Description] = detail.ID
	return nil
}

func (sc *scenarioContext) whenFilterLedger(actorName, tag, q string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, actor.ID, false, q, tag)
	if err != nil {
		return err
	}
	sc.lastLedger = l
	return nil
}

func (sc *scenarioContext) whenFilterLedgerByDates(actorName, dateFrom, dateTo string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	var l api.LedgerResponse
	path := fmt.Sprintf("/api/groups/%s/ledger?date_from=%s&date_to=%s", sc.activeGroup, url.QueryEscape(dateFrom), url.QueryEscape(dateTo))
	code, body, err := sc.doJSON(http.MethodGet, path, nil, actor.ID, &l)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("GET %s failed (%d): %s", path, code, string(body))
	}
	sc.lastLedger = &l
	return nil
}

func (sc *scenarioContext) thenOnlyExpenseVisibleInFeed(desc string) error {
	if len(sc.lastLedger.OpenExpenses) != 1 || sc.lastLedger.OpenExpenses[0].Description != desc {
		return fmt.Errorf("expected only %q in feed, got %+v", desc, sc.lastLedger.OpenExpenses)
	}
	return nil
}

func (sc *scenarioContext) thenHeaderBalanceEquals(amtStr string) error {
	want, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	if sc.lastLedger.YourBalanceMinor != want {
		return fmt.Errorf("your_balance_minor = %s, want %s",
			ledger.FormatSignedMinor(sc.lastLedger.YourBalanceMinor), ledger.FormatSignedMinor(want))
	}
	if sc.lastLedger.OpenCycleNetMinor != sc.lastLedger.YourBalanceMinor {
		return fmt.Errorf("open_cycle_net_minor (%d) != your_balance_minor (%d)",
			sc.lastLedger.OpenCycleNetMinor, sc.lastLedger.YourBalanceMinor)
	}
	return nil
}
