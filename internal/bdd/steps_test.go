package bdd_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func registerSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	// --- Shared setup / auth / groups ---
	ctx.Step(`^a group "([^"]*)" with members:$`, sc.givenGroupWithMembersTable)
	ctx.Step(`^a group "([^"]*)" with members "([^"]*)", "([^"]*)", and "([^"]*)"$`, sc.givenGroupWithThreeMembers)
	ctx.Step(`^a 2-person group "([^"]*)" with members "([^"]*)" and "([^"]*)"$`, sc.givenTwoPersonGroup)
	ctx.Step(`^a 3-person group "([^"]*)" with "([^"]*)", "([^"]*)", and "([^"]*)" and Simplify Debts enabled$`, sc.givenThreePersonGroupSimplify)
	ctx.Step(`^a group "([^"]*)" containing only "([^"]*)" and "([^"]*)"$`, sc.givenTwoPersonGroup)
	ctx.Step(`^an authenticated user "([^"]*)" who is NOT a member of "([^"]*)"$`, sc.givenNonMemberUser)
	ctx.Step(`^I am signed in as "([^"]*)"$`, sc.givenSignedInAs)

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
	ctx.Step(`^only "([^"]*)" is visible in the feed$`, sc.thenOnlyExpenseVisibleInFeed)
	ctx.Step(`^the header balance still reflects the full unfiltered group balance of "([^"]*)"$`, sc.thenHeaderBalanceEquals)

	ctx.Step(`^"([^"]*)" checks for duplicates on "([^"]*)" dated "([^"]*)" for "([^"]*)"$`, sc.whenCheckDuplicates)
	ctx.Step(`^the duplicate check warns that "([^"]*)" is a possible duplicate$`, sc.thenDuplicateCheckWarns)
	ctx.Step(`^the duplicate check warns that "([^"]*)" matches with reason "([^"]*)" and label "([^"]*)"$`, sc.thenDuplicateCheckWarnsWithReason)
	ctx.Step(`^"([^"]*)" confirms and saves "([^"]*)" on "([^"]*)" for "([^"]*)"$`, sc.whenConfirmAndSaveExpense)
	ctx.Step(`^both "([^"]*)" and "([^"]*)" exist in "([^"]*)"$`, sc.thenBothExpensesExistInGroup)

	// --- 02: Per-user settlement lines & post-settlement edits ---
	ctx.Step(`^"([^"]*)" adds an expense "([^"]*)" on "([^"]*)" for "([^"]*)" paid by "([^"]*)" split equally with "([^"]*)"$`, sc.givenAddExpenseOnDateEqual)
	ctx.Step(`^"([^"]*)" pays "([^"]*)" "([^"]*)" via "([^"]*)" on "([^"]*)"$`, sc.whenRecordSettlement)
	ctx.Step(`^"([^"]*)" still owes "([^"]*)" "([^"]*)"$`, sc.thenUserOwesUserStrict)
	ctx.Step(`^neither "([^"]*)" nor "([^"]*)" has a new settlement line checkpoint$`, sc.thenNeitherHasCheckpoint)
	ctx.Step(`^the "([^"]*)" payment appears inside the open cycle$`, sc.thenPaymentInOpenCycle)
	ctx.Step(`^a Settlement Line checkpoint dated "([^"]*)" is stamped for "([^"]*)" and "([^"]*)"$`, sc.thenCheckpointStampedForBoth)
	ctx.Step(`^the open cycle above the line is empty$`, sc.thenOpenCycleEmpty)
	ctx.Step(`^the net balance for both "([^"]*)" and "([^"]*)" is "([^"]*)"$`, sc.thenBothBalancesEqual)

	ctx.Step(`^"([^"]*)" settles "([^"]*)" via "([^"]*)" on "([^"]*)" creating checkpoint "([^"]*)"$`, sc.givenSettleCreatingCheckpoint)
	ctx.Step(`^"([^"]*)" pays "([^"]*)" "([^"]*)" via "([^"]*)" on "([^"]*)" creating checkpoint "([^"]*)"$`, sc.whenPayCreatingCheckpoint)
	ctx.Step(`^"([^"]*)" previews editing "([^"]*)" from "([^"]*)" to "([^"]*)"$`, sc.whenPreviewEditExpense)
	ctx.Step(`^the edit preview warns that an Adjustment card will appear above the "([^"]*)" settlement line$`, sc.thenPreviewWarnsAboveLine)
	ctx.Step(`^the preview shows already settled "([^"]*)", updated "([^"]*)", and will settle next "([^"]*)" for "([^"]*)"$`, sc.thenPreviewShowsValues)
	ctx.Step(`^"([^"]*)" saves the edit to "([^"]*)"$`, sc.whenSaveEditToAmount)
	ctx.Step(`^below checkpoint "([^"]*)", "([^"]*)" still displays its locked snapshot total "([^"]*)" with badge "([^"]*)"$`, sc.thenSnapshotLockedWithBadge)
	ctx.Step(`^above checkpoint "([^"]*)", one Adjustment card for "([^"]*)" shows:$`, sc.thenAdjustmentCardShowsTable)
	ctx.Step(`^the open cycle sum equals each user's lifetime net balance$`, sc.thenOpenCycleMatchesLifetimeAll)

	ctx.Step(`^"([^"]*)" clicks "([^"]*)" from below checkpoint "([^"]*)"$`, sc.whenUserOpensExpenseDetailFirst)
	ctx.Step(`^the Item Detail & History view shows:$`, sc.thenItemDetailHistoryShows)
	ctx.Step(`^"([^"]*)" closes it and clicks the "([^"]*)" Adjustment card above checkpoint "([^"]*)"$`, sc.whenUserOpensExpenseDetailSecond)
	ctx.Step(`^the exact same complete Item Detail & History view opens$`, sc.thenBothItemDetailViewsMatch)

	ctx.Step(`^"([^"]*)" edits "([^"]*)" a second time from "([^"]*)" to "([^"]*)"$`, sc.whenEditExpenseAmount)
	ctx.Step(`^exactly one Adjustment card for "([^"]*)" appears above checkpoint "([^"]*)"$`, sc.thenExactlyOneAdjustmentCard)
	ctx.Step(`^that card shows already settled "([^"]*)", updated to "([^"]*)", and will settle next "([^"]*)" for "([^"]*)"$`, sc.thenAdjustmentCardValuesForUser)
	ctx.Step(`^the item's full activity history contains both individual edits \("([^"]*)" and "([^"]*)"\)$`, sc.thenHistoryContainsBothEdits)

	ctx.Step(`^"([^"]*)" edits "([^"]*)" back to "([^"]*)"$`, sc.whenRevertExpenseToAmount)
	ctx.Step(`^the open Adjustment card above checkpoint "([^"]*)" is removed$`, sc.thenOpenAdjustmentRemoved)
	ctx.Step(`^both users' balances return to "([^"]*)"$`, sc.thenAllBalancesEqualValue)

	ctx.Step(`^a "Reversal" adjustment appears above checkpoint "([^"]*)" showing already settled "([^"]*)", updated "([^"]*)", and will settle next "([^"]*)" for "([^"]*)"$`, sc.thenReversalAdjustmentShows)
	ctx.Step(`^"([^"]*)" restores "([^"]*)" from the Activity Log$`, sc.whenRestoreExpense)
	ctx.Step(`^the Reversal adjustment disappears and balances return to "([^"]*)"$`, sc.thenReversalDisappearsAndZero)

	ctx.Step(`^the new Adjustment card above checkpoint "([^"]*)" anchors to already settled "([^"]*)" \(not "([^"]*)"\)$`, sc.thenAdjustmentAnchorsTo)
	ctx.Step(`^shows updated to "([^"]*)" and will settle next "([^"]*)" for "([^"]*)"$`, sc.thenAdjustmentShowsUpdatedAndDelta)

	ctx.Step(`^"([^"]*)" adds an expense "([^"]*)" dated "([^"]*)" for "([^"]*)" split equally$`, sc.whenAddBackdatedExpense)
	ctx.Step(`^"([^"]*)" appears above checkpoint "([^"]*)" with badge "Backdated"$`, sc.thenExpenseAppearsBackdated)

	ctx.Step(`^"([^"]*)" adds "([^"]*)" for "([^"]*)" paid by "([^"]*)" split equally \(\$[0-9.]+\s+each\)$`, sc.givenAddExpenseAllMembersEqual)
	ctx.Step(`^"([^"]*)" receives a personal Settlement Line checkpoint dated "([^"]*)" showing "Settled up"$`, sc.thenUserReceivesCheckpoint)
	ctx.Step(`^"([^"]*)" and "([^"]*)" do NOT receive settlement lines because ([^"]+) still owes ([^"]+) "([^"]*)"$`, sc.thenTwoUsersNoCheckpoint)
	ctx.Step(`^"([^"]*)" adds "([^"]*)" for "([^"]*)" paid by "([^"]*)" split equally between "([^"]*)" and "([^"]*)" only$`, sc.whenAddExpenseSubsetEqual)
	ctx.Step(`^"([^"]*)"'s view remains cleanly settled up with no new item above (?:[^"]+)'s line$`, sc.thenUserViewCleanlySettled)
	ctx.Step(`^"([^"]*)" edits "([^"]*)" from "([^"]*)" to "([^"]*)" \(split equally across all three\)$`, sc.whenEditExpenseAmount)
	ctx.Step(`^"([^"]*)" sees an Adjustment card above (?:[^"]+)'s "([^"]*)" line showing (?:[^"]+) owes "([^"]*)" next$`, sc.thenUserSeesAdjustmentOwesNext)
	ctx.Step(`^"OpenCycleNet\(U\) == LifetimeNet\(U\)" holds for "([^"]*)", "([^"]*)", and "([^"]*)"$`, sc.thenOpenCycleMatchesForThree)
	ctx.Step(`^"([^"]*)"'s settled history lists checkpoints "([^"]*)" then "([^"]*)" with triggering payment details:$`, sc.thenSettledHistoryCheckpoints)
	ctx.Step(`^"([^"]*)"'s settled payments under "([^"]*)" include both "([^"]*)" via "([^"]*)" and "([^"]*)" via "([^"]*)"$`, sc.thenSettledPaymentsIncludeBoth)
	ctx.Step(`^"([^"]*)"'s settled adjustments under "([^"]*)" include "([^"]*)" with delta "([^"]*)"$`, sc.thenSettledAdjustmentsInclude)

	// --- 06: Venmo ---
	ctx.Step(`^"([^"]*)" opens "Settle Up \(Venmo\)"$`, sc.whenUserOpensVenmoSettleUp)
	ctx.Step(`^the prefilled amount is "([^"]*)" and recipient is "([^"]*)"$`, sc.thenVenmoPrefilledAmountAndRecipient)
	ctx.Step(`^the mobile deep link is "([^"]*)"$`, sc.thenVenmoMobileDeepLink)
	ctx.Step(`^the desktop fallback link starts with "([^"]*)"$`, sc.thenVenmoDesktopStartsWith)
	ctx.Step(`^"([^"]*)" taps "Mark as Settled"$`, sc.whenUserMarksVenmoSettled)
	ctx.Step(`^a Settlement Line checkpoint is stamped via "([^"]*)" and balances hit "([^"]*)"$`, sc.thenSettlementStampedAndZero)

	// --- 07: Auth, Groups, Security ---
	ctx.Step(`^Google OAuth credentials are configured$`, sc.givenGoogleOAuthConfigured)
	ctx.Step(`^Google OAuth credentials are configured with ALLOWED_EMAILS "([^"]*)"$`, sc.givenGoogleOAuthConfiguredWithAllowlist)
	ctx.Step(`^a user completes the OAuth login callback with a valid state cookie and authorization code$`, sc.whenUserCompletesOAuthCallback)
	ctx.Step(`^an unlisted user "([^"]*)" completes the OAuth login callback$`, sc.whenSpecificUserCompletesOAuthCallback)
	ctx.Step(`^the response sets a session cookie with "HttpOnly" and "SameSite=Lax"$`, sc.thenResponseSetsSessionCookieAttrs)
	ctx.Step(`^no session cookie is set and no user exists for "([^"]*)"$`, sc.thenNoSessionCookieAndNoUser)
	ctx.Step(`^redirects the user to "([^"]*)"$`, sc.thenRedirectsTo)

	ctx.Step(`^the server runs with "ENV=production"$`, sc.givenServerProduction)
	ctx.Step(`^a client calls "POST /api/auth/dev-switch"$`, sc.whenClientCallsDevSwitch)
	ctx.Step(`^the server responds with HTTP 403 Forbidden$`, sc.thenStatus403)

	ctx.Step(`^"([^"]*)" requests "([^"]*)"'s ledger, activity log, recurring bills, or CSV/JSON exports$`, sc.whenNonMemberRequestsGroupEndpoints)
	ctx.Step(`^every request is rejected with HTTP 403 Forbidden$`, sc.thenEveryRequest403)

	ctx.Step(`^a receipt image attached to an expense in "([^"]*)" with URI "([^"]*)"$`, sc.givenReceiptAttachment)
	ctx.Step(`^a client requests "([^"]*)"$`, sc.whenClientRequestsGET)
	ctx.Step(`^the server responds with HTTP 400 or HTTP 404 and never reads outside the storage adapter root$`, sc.thenStatus400Or404)
	ctx.Step(`^non-member "([^"]*)" requests "([^"]*)"$`, sc.whenNonMemberRequestsGET)
}

func tableToMaps(t *godog.Table) []map[string]string {
	if t == nil || len(t.Rows) < 2 {
		return nil
	}
	headers := make([]string, len(t.Rows[0].Cells))
	for i, c := range t.Rows[0].Cells {
		headers[i] = strings.TrimSpace(c.Value)
	}
	out := make([]map[string]string, 0, len(t.Rows)-1)
	for _, r := range t.Rows[1:] {
		m := make(map[string]string, len(headers))
		for i, h := range headers {
			if i < len(r.Cells) {
				m[h] = strings.TrimSpace(r.Cells[i].Value)
			}
		}
		out = append(out, m)
	}
	return out
}

func assertOpenCycleNetInvariant(l *api.LedgerResponse, userID, userName string) error {
	var computed int64
	for _, e := range l.OpenExpenses {
		computed += e.UserNetMinor
	}
	for _, r := range l.OpenRefunds {
		computed += r.UserNetMinor
	}
	for _, a := range l.OpenAdjustments {
		computed += a.DeltaMinor
	}
	for _, st := range l.OpenSettlements {
		switch userID {
		case st.FromUserID:
			computed += st.AmountMinor
		case st.ToUserID:
			computed -= st.AmountMinor
		}
	}
	if computed != l.OpenCycleNetMinor {
		return fmt.Errorf("%s independently summed OpenCycleNet (%d) != API OpenCycleNet (%d)", userName, computed, l.OpenCycleNetMinor)
	}
	if l.OpenCycleNetMinor != l.YourBalanceMinor {
		return fmt.Errorf("%s OpenCycleNet (%d) != YourBalance (%d)", userName, l.OpenCycleNetMinor, l.YourBalanceMinor)
	}
	return nil
}

func (sc *scenarioContext) givenGroupWithMembersTable(groupName string, tbl *godog.Table) error {
	rows := tableToMaps(tbl)
	var memberIDs []string
	for _, row := range rows {
		u, err := sc.ensureUser(row["id"], row["name"], row["email"], row["venmo_handle"])
		if err != nil {
			return err
		}
		memberIDs = append(memberIDs, u.ID)
	}
	_, err := sc.createGroupAPI(groupName, memberIDs, true)
	return err
}

func (sc *scenarioContext) givenGroupWithThreeMembers(groupName, n1, n2, n3 string) error {
	var ids []string
	for _, name := range []string{n1, n2, n3} {
		u, err := sc.ensureUser("", name, "", "")
		if err != nil {
			return err
		}
		ids = append(ids, u.ID)
	}
	_, err := sc.createGroupAPI(groupName, ids, true)
	return err
}

func (sc *scenarioContext) givenTwoPersonGroup(groupName, n1, n2 string) error {
	u1, err := sc.ensureUser("", n1, "", "")
	if err != nil {
		return err
	}
	u2, err := sc.ensureUser("", n2, "", "")
	if err != nil {
		return err
	}
	_, err = sc.createGroupAPI(groupName, []string{u1.ID, u2.ID}, true)
	return err
}

func (sc *scenarioContext) givenThreePersonGroupSimplify(groupName, n1, n2, n3 string) error {
	return sc.givenGroupWithThreeMembers(groupName, n1, n2, n3)
}

func (sc *scenarioContext) givenNonMemberUser(name, _ string) error {
	_, err := sc.ensureUser("", name, "", "")
	return err
}

func (sc *scenarioContext) givenSignedInAs(name string) error {
	u, err := sc.ensureUser("", name, "", "")
	if err != nil {
		return err
	}
	sc.activeUserID = u.ID
	return nil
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

// --- 02: Settlements & Post-Settlement Edits ---

func (sc *scenarioContext) givenAddExpenseOnDateEqual(actorName, desc, date, amount, paidByName, partnerName string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	paidBy, err := sc.userByName(paidByName)
	if err != nil {
		return err
	}
	partner, err := sc.userByName(partnerName)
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
		"expense_date":    date,
		"amount_minor":    amt,
		"paid_by_user_id": paidBy.ID,
		"split_mode":      "equal",
		"participants":    []string{paidBy.ID, partner.ID},
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create expense %q failed (%d): %s", desc, code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[detail.Description] = detail.ID
	sc.expenseRecords[detail.Description] = recordedExpense{ID: detail.ID, AmountMinor: amt, ExpenseDate: date}
	return nil
}

func (sc *scenarioContext) whenRecordSettlement(fromName, toName, amtStr, method, date string) error {
	from, err := sc.userByName(fromName)
	if err != nil {
		return err
	}
	to, err := sc.userByName(toName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	return sc.recordSettlementAPI(from.ID, to.ID, amt, method, date, "")
}

func (sc *scenarioContext) thenNeitherHasCheckpoint(n1, n2 string) error {
	for _, name := range []string{n1, n2} {
		u, err := sc.userByName(name)
		if err != nil {
			return err
		}
		l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
		if err != nil {
			return err
		}
		if len(l.Checkpoints) != 0 {
			return fmt.Errorf("expected no checkpoints for %s, got %d", name, len(l.Checkpoints))
		}
	}
	return nil
}

func (sc *scenarioContext) thenPaymentInOpenCycle(amtStr string) error {
	want, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	for _, st := range l.OpenSettlements {
		if st.AmountMinor == want {
			return nil
		}
	}
	return fmt.Errorf("expected %s payment in open cycle, got %+v", amtStr, l.OpenSettlements)
}

func (sc *scenarioContext) thenCheckpointStampedForBoth(date, n1, n2 string) error {
	for _, name := range []string{n1, n2} {
		u, err := sc.userByName(name)
		if err != nil {
			return err
		}
		l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
		if err != nil {
			return err
		}
		if l.LatestCheckpoint == nil || l.LatestCheckpoint.SettledDate != date {
			return fmt.Errorf("expected checkpoint dated %s for %s, got %+v", date, name, l.LatestCheckpoint)
		}
	}
	return nil
}

func (sc *scenarioContext) thenOpenCycleEmpty() error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenExpenses) != 0 || len(l.OpenAdjustments) != 0 || len(l.OpenSettlements) != 0 {
		return fmt.Errorf("expected empty open cycle, got exp=%d adj=%d st=%d",
			len(l.OpenExpenses), len(l.OpenAdjustments), len(l.OpenSettlements))
	}
	return nil
}

func (sc *scenarioContext) thenBothBalancesEqual(n1, n2, amtStr string) error {
	want, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	for _, name := range []string{n1, n2} {
		found := false
		for _, b := range l.Balances {
			if b.Name == name {
				found = true
				if b.BalanceMinor != want {
					return fmt.Errorf("%s balance = %s, want %s", name, ledger.FormatMinor(b.BalanceMinor), ledger.FormatMinor(want))
				}
			}
		}
		if !found {
			return fmt.Errorf("user %s missing from balances", name)
		}
	}
	return nil
}

func (sc *scenarioContext) givenSettleCreatingCheckpoint(fromName, amtStr, method, date, label string) error {
	from, err := sc.userByName(fromName)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, from.ID, false, "", "")
	if err != nil {
		return err
	}
	var toID string
	for _, b := range l.Balances {
		if b.UserID != from.ID {
			toID = b.UserID
			break
		}
	}
	if toID == "" {
		return fmt.Errorf("could not resolve counterparty for %s", fromName)
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	return sc.recordSettlementAPI(from.ID, toID, amt, method, date, label)
}

func (sc *scenarioContext) whenPayCreatingCheckpoint(fromName, toName, amtStr, method, date, label string) error {
	from, err := sc.userByName(fromName)
	if err != nil {
		return err
	}
	to, err := sc.userByName(toName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	return sc.recordSettlementAPI(from.ID, to.ID, amt, method, date, label)
}

func (sc *scenarioContext) whenPreviewEditExpense(actorName, desc, _, newAmtStr string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[desc]
	amt, err := parseDollarMinor(newAmtStr)
	if err != nil {
		return err
	}
	var preview api.EditPreviewResponse
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/preview-edit", sc.activeGroup, expID), map[string]any{
		"amount_minor": amt,
	}, actor.ID, &preview)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("preview edit failed (%d): %s", code, string(body))
	}
	sc.lastPreview = &preview
	sc.lastExpense = &api.ExpenseDetailDTO{ID: expID, Description: desc}
	return nil
}

func (sc *scenarioContext) thenPreviewWarnsAboveLine(settledDate string) error {
	if sc.lastPreview == nil || sc.lastPreview.CallerPreview == nil {
		return fmt.Errorf("expected caller preview")
	}
	if !sc.lastPreview.CallerPreview.CreatesOrUpdatesAdjustment {
		return fmt.Errorf("expected CreatesOrUpdatesAdjustment = true")
	}
	if sc.lastPreview.CallerPreview.BaselineSettledDate != settledDate {
		return fmt.Errorf("baseline settled date = %q, want %q", sc.lastPreview.CallerPreview.BaselineSettledDate, settledDate)
	}
	return nil
}

func (sc *scenarioContext) thenPreviewShowsValues(settledStr, updatedStr, deltaStr, userName string) error {
	wSettled, err := parseDollarMinor(settledStr)
	if err != nil {
		return err
	}
	wUpdated, err := parseDollarMinor(updatedStr)
	if err != nil {
		return err
	}
	wDelta, err := parseDollarMinor(deltaStr)
	if err != nil {
		return err
	}
	for _, p := range sc.lastPreview.Previews {
		if p.AffectedUserName == userName {
			if p.AlreadySettledTotalMinor != wSettled || p.UpdatedTotalMinor != wUpdated || p.WillSettleNextDeltaMinor != wDelta {
				return fmt.Errorf("preview mismatch for %s: got settled=%d updated=%d delta=%d; want %d %d %d",
					userName, p.AlreadySettledTotalMinor, p.UpdatedTotalMinor, p.WillSettleNextDeltaMinor, wSettled, wUpdated, wDelta)
			}
			return nil
		}
	}
	return fmt.Errorf("no preview entry for %s", userName)
}

func (sc *scenarioContext) whenSaveEditToAmount(actorName, newAmtStr string) error {
	return sc.whenEditExpenseAmount(actorName, sc.lastExpense.Description, "", newAmtStr)
}

func (sc *scenarioContext) thenSnapshotLockedWithBadge(label, desc, settledStr, badge string) error {
	wantTotal, err := parseDollarMinor(settledStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, true, "", "")
	if err != nil {
		return err
	}
	for _, si := range l.SettledItems {
		if si.Description == desc && si.CheckpointLabel == label {
			if si.TotalMinor != wantTotal {
				return fmt.Errorf("snapshot total = %s, want %s", ledger.FormatMinor(si.TotalMinor), ledger.FormatMinor(wantTotal))
			}
			gotBadge := fmt.Sprintf("Adjusted %s above line", ledger.FormatSignedMinor(si.AdjustedDeltaMinor))
			if gotBadge != badge {
				return fmt.Errorf("badge = %q, want %q", gotBadge, badge)
			}
			return nil
		}
	}
	return fmt.Errorf("settled snapshot %q under %s not found in %+v", desc, label, l.SettledItems)
}

func (sc *scenarioContext) thenAdjustmentCardShowsTable(label, desc string, tbl *godog.Table) error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	var matching []api.AdjustmentDTO
	for _, a := range l.OpenAdjustments {
		if a.Description == desc && a.BaselineCheckpointLabel == label {
			matching = append(matching, a)
		}
	}
	if len(matching) != 1 {
		return fmt.Errorf("expected 1 adjustment card for %q above %s, got %d", desc, label, len(matching))
	}
	adj := matching[0]
	if adj.Kind != "edit" {
		return fmt.Errorf("adjustment kind = %q, want \"edit\"", adj.Kind)
	}
	rows := tableToMaps(tbl)
	if len(rows) == 0 {
		return fmt.Errorf("expected adjustment card table rows")
	}
	for _, row := range rows {
		switch row["field"] {
		case "Already settled":
			want := fmt.Sprintf("%s (%s)", ledger.FormatMinor(adj.BaselineTotalMinor), ledger.FormatMinor(adj.BaselineUserNetMinor))
			if want != row["value"] {
				return fmt.Errorf("Already settled = %q, want %q", want, row["value"])
			}
		case "Updated to":
			want := fmt.Sprintf("%s (%s)", ledger.FormatMinor(adj.UpdatedTotalMinor), ledger.FormatMinor(adj.UpdatedUserNetMinor))
			if want != row["value"] {
				return fmt.Errorf("Updated to = %q, want %q", want, row["value"])
			}
		case "Will settle next":
			want := ledger.FormatSignedMinor(adj.DeltaMinor)
			if want != row["value"] {
				return fmt.Errorf("Will settle next = %q, want %q", want, row["value"])
			}
		default:
			return fmt.Errorf("unknown adjustment card field %q", row["field"])
		}
	}
	return nil
}

func (sc *scenarioContext) thenOpenCycleMatchesLifetimeAll() error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.Balances) == 0 {
		return fmt.Errorf("expected non-empty balances")
	}
	for _, b := range l.Balances {
		ul, err := sc.getLedger(sc.activeGroup, b.UserID, false, "", "")
		if err != nil {
			return err
		}
		if err := assertOpenCycleNetInvariant(ul, b.UserID, b.Name); err != nil {
			return err
		}
	}
	return nil
}

func (sc *scenarioContext) whenUserOpensExpenseDetailFirst(userName, desc, cpLabel string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, true, "", "")
	if err != nil {
		return err
	}
	var expID string
	for _, si := range l.SettledItems {
		if si.Description == desc && si.CheckpointLabel == cpLabel {
			expID = si.ExpenseID
			break
		}
	}
	if expID == "" {
		return fmt.Errorf("settled item %q under checkpoint %s not found for %s", desc, cpLabel, userName)
	}
	detail, err := sc.getExpense(sc.activeGroup, expID, u.ID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	sc.firstExpID = expID
	sc.lastExpense = detail
	sc.firstViewJSON = raw
	return nil
}

func (sc *scenarioContext) thenItemDetailHistoryShows(tbl *godog.Table) error {
	rows := tableToMaps(tbl)
	if len(sc.lastExpense.History) != len(rows) {
		return fmt.Errorf("history len = %d, want %d (got %+v)", len(sc.lastExpense.History), len(rows), sc.lastExpense.History)
	}
	for i, row := range rows {
		if sc.lastExpense.History[i].Event != row["event"] {
			return fmt.Errorf("history[%d].event = %q, want %q", i, sc.lastExpense.History[i].Event, row["event"])
		}
		if sc.lastExpense.History[i].Detail != row["detail"] {
			return fmt.Errorf("history[%d].detail = %q, want %q", i, sc.lastExpense.History[i].Detail, row["detail"])
		}
	}
	return nil
}

func (sc *scenarioContext) whenUserOpensExpenseDetailSecond(userName, desc, cpLabel string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
	if err != nil {
		return err
	}
	var expID string
	for _, adj := range l.OpenAdjustments {
		if adj.Description == desc && adj.BaselineCheckpointLabel == cpLabel {
			expID = adj.ExpenseID
			break
		}
	}
	if expID == "" {
		return fmt.Errorf("adjustment card %q above checkpoint %s not found for %s", desc, cpLabel, userName)
	}
	detail, err := sc.getExpense(sc.activeGroup, expID, u.ID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	sc.secondExpID = expID
	sc.secondViewJSON = raw
	return nil
}

func (sc *scenarioContext) thenBothItemDetailViewsMatch() error {
	if sc.firstExpID == "" || sc.secondExpID == "" {
		return fmt.Errorf("missing expense ID(s) from ledger links: first=%q second=%q", sc.firstExpID, sc.secondExpID)
	}
	if sc.firstExpID != sc.secondExpID {
		return fmt.Errorf("settled item expense_id (%q) != adjustment card expense_id (%q)", sc.firstExpID, sc.secondExpID)
	}
	if string(sc.firstViewJSON) != string(sc.secondViewJSON) {
		return fmt.Errorf("item detail views differ:\nfirst:  %s\nsecond: %s", string(sc.firstViewJSON), string(sc.secondViewJSON))
	}
	return nil
}

func (sc *scenarioContext) thenExactlyOneAdjustmentCard(desc, label string) error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	count := 0
	for _, a := range l.OpenAdjustments {
		if a.Description == desc && a.BaselineCheckpointLabel == label {
			count++
		}
	}
	if count != 1 {
		return fmt.Errorf("expected exactly 1 adjustment for %q above %s, got %d", desc, label, count)
	}
	return nil
}

func (sc *scenarioContext) thenAdjustmentCardValuesForUser(settledStr, updatedStr, deltaStr, userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	wSettled, err := parseDollarMinor(settledStr)
	if err != nil {
		return err
	}
	wUpdated, err := parseDollarMinor(updatedStr)
	if err != nil {
		return err
	}
	wDelta, err := parseDollarMinor(deltaStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenAdjustments) != 1 {
		return fmt.Errorf("expected 1 open adjustment for %s, got %d", userName, len(l.OpenAdjustments))
	}
	a := l.OpenAdjustments[0]
	if a.BaselineTotalMinor != wSettled || a.UpdatedTotalMinor != wUpdated || a.DeltaMinor != wDelta {
		return fmt.Errorf("adjustment mismatch: got settled=%d updated=%d delta=%d; want %d %d %d",
			a.BaselineTotalMinor, a.UpdatedTotalMinor, a.DeltaMinor, wSettled, wUpdated, wDelta)
	}
	return nil
}

func (sc *scenarioContext) thenHistoryContainsBothEdits(edit1, edit2 string) error {
	detail, err := sc.getExpense(sc.activeGroup, sc.lastExpense.ID, sc.activeUserID)
	if err != nil {
		return err
	}
	found1, found2 := false, false
	for _, h := range detail.History {
		if strings.Contains(h.Summary, edit1) {
			found1 = true
		}
		if strings.Contains(h.Summary, edit2) {
			found2 = true
		}
	}
	if !found1 || !found2 {
		return fmt.Errorf("expected history to contain %q and %q, got %+v", edit1, edit2, detail.History)
	}
	return nil
}

func (sc *scenarioContext) whenRevertExpenseToAmount(actorName, desc, amtStr string) error {
	return sc.whenEditExpenseAmount(actorName, desc, "", amtStr)
}

func (sc *scenarioContext) thenOpenAdjustmentRemoved(label string) error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	for _, a := range l.OpenAdjustments {
		if a.BaselineCheckpointLabel == label {
			return fmt.Errorf("expected adjustment above %s to be removed, found %+v", label, a)
		}
	}
	return nil
}

func (sc *scenarioContext) thenAllBalancesEqualValue(amtStr string) error {
	want, err := parseDollarMinor(amtStr)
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
	for _, b := range l.Balances {
		if b.BalanceMinor != want {
			return fmt.Errorf("%s balance = %s, want %s", b.Name, ledger.FormatMinor(b.BalanceMinor), ledger.FormatMinor(want))
		}
	}
	return nil
}

func (sc *scenarioContext) thenReversalAdjustmentShows(label, settledStr, updatedStr, deltaStr, userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	wSettled, err := parseDollarMinor(settledStr)
	if err != nil {
		return err
	}
	wUpdated, err := parseDollarMinor(updatedStr)
	if err != nil {
		return err
	}
	wDelta, err := parseDollarMinor(deltaStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenAdjustments) != 1 {
		return fmt.Errorf("expected 1 reversal adjustment, got %d", len(l.OpenAdjustments))
	}
	a := l.OpenAdjustments[0]
	if a.Kind != "reversal" || a.BaselineCheckpointLabel != label ||
		a.BaselineTotalMinor != wSettled || a.UpdatedTotalMinor != wUpdated || a.DeltaMinor != wDelta {
		return fmt.Errorf("unexpected reversal adjustment: %+v", a)
	}
	return nil
}

func (sc *scenarioContext) whenRestoreExpense(actorName, desc string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/restore", sc.activeGroup, sc.expensesByDesc[desc]), nil, actor.ID, nil)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("restore failed (%d): %s", code, string(body))
	}
	return nil
}

func (sc *scenarioContext) thenReversalDisappearsAndZero(amtStr string) error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenAdjustments) != 0 {
		return fmt.Errorf("expected 0 open adjustments, got %d", len(l.OpenAdjustments))
	}
	return sc.thenAllBalancesEqualValue(amtStr)
}

func (sc *scenarioContext) thenAdjustmentAnchorsTo(label, anchoredStr, _ string) error {
	want, err := parseDollarMinor(anchoredStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenAdjustments) != 1 {
		return fmt.Errorf("expected 1 open adjustment above %s, got %d", label, len(l.OpenAdjustments))
	}
	a := l.OpenAdjustments[0]
	if a.BaselineCheckpointLabel != label || a.BaselineTotalMinor != want {
		return fmt.Errorf("adjustment anchored to %s @ %s, want %s @ %s",
			a.BaselineCheckpointLabel, ledger.FormatMinor(a.BaselineTotalMinor), label, ledger.FormatMinor(want))
	}
	return nil
}

func (sc *scenarioContext) thenAdjustmentShowsUpdatedAndDelta(updatedStr, deltaStr, userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	wUpdated, err := parseDollarMinor(updatedStr)
	if err != nil {
		return err
	}
	wDelta, err := parseDollarMinor(deltaStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenAdjustments) != 1 {
		return fmt.Errorf("expected 1 open adjustment, got %d", len(l.OpenAdjustments))
	}
	a := l.OpenAdjustments[0]
	if a.UpdatedTotalMinor != wUpdated || a.DeltaMinor != wDelta {
		return fmt.Errorf("got updated=%d delta=%d, want %d %d", a.UpdatedTotalMinor, a.DeltaMinor, wUpdated, wDelta)
	}
	return nil
}

func (sc *scenarioContext) whenAddBackdatedExpense(actorName, desc, date, amtStr string) error {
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
		"expense_date":    date,
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create backdated expense failed (%d): %s", code, string(body))
	}
	sc.expensesByDesc[detail.Description] = detail.ID
	return nil
}

func (sc *scenarioContext) thenExpenseAppearsBackdated(desc, label string) error {
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if l.LatestCheckpoint == nil || l.LatestCheckpoint.Label != label {
		return fmt.Errorf("expected latest checkpoint %s, got %+v", label, l.LatestCheckpoint)
	}
	for _, e := range l.OpenExpenses {
		if e.Description == desc {
			if !e.IsBackdated {
				return fmt.Errorf("expected %q to have is_backdated=true", desc)
			}
			return nil
		}
	}
	return fmt.Errorf("expected %q in open expenses", desc)
}

func (sc *scenarioContext) givenAddExpenseAllMembersEqual(actorName, desc, amtStr, paidByName string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	paidBy, err := sc.userByName(paidByName)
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
		"paid_by_user_id": paidBy.ID,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create expense %q failed (%d): %s", desc, code, string(body))
	}
	sc.expensesByDesc[detail.Description] = detail.ID
	return nil
}

func (sc *scenarioContext) thenUserReceivesCheckpoint(userName, date string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
	if err != nil {
		return err
	}
	if l.LatestCheckpoint == nil || l.LatestCheckpoint.SettledDate != date {
		return fmt.Errorf("expected checkpoint dated %s for %s, got %+v", date, userName, l.LatestCheckpoint)
	}
	if l.YourBalanceMinor != 0 {
		return fmt.Errorf("expected %s balance = $0.00, got %s", userName, ledger.FormatMinor(l.YourBalanceMinor))
	}
	return nil
}

func (sc *scenarioContext) thenTwoUsersNoCheckpoint(n1, n2, debtorName, creditorName, expectedOwed string) error {
	for _, name := range []string{n1, n2} {
		u, err := sc.userByName(name)
		if err != nil {
			return err
		}
		l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
		if err != nil {
			return err
		}
		if l.LatestCheckpoint != nil {
			return fmt.Errorf("expected NO checkpoint for %s, got %+v", name, l.LatestCheckpoint)
		}
	}
	return sc.thenUserOwesUserStrict(debtorName, creditorName, expectedOwed)
}

func (sc *scenarioContext) whenAddExpenseSubsetEqual(actorName, desc, amtStr, paidByName, p1, p2 string) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	paidBy, err := sc.userByName(paidByName)
	if err != nil {
		return err
	}
	u1, err := sc.userByName(p1)
	if err != nil {
		return err
	}
	u2, err := sc.userByName(p2)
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
		"expense_date":    "2026-12-16",
		"amount_minor":    amt,
		"paid_by_user_id": paidBy.ID,
		"split_mode":      "equal",
		"participants":    []string{u1.ID, u2.ID},
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create subset expense failed (%d): %s", code, string(body))
	}
	sc.expensesByDesc[detail.Description] = detail.ID
	return nil
}

func (sc *scenarioContext) thenUserViewCleanlySettled(userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
	if err != nil {
		return err
	}
	var involvedExps, involvedRefs, involvedSts int
	for _, exp := range l.OpenExpenses {
		if exp.CallerInvolved || exp.UserNetMinor != 0 {
			involvedExps++
		}
	}
	for _, ref := range l.OpenRefunds {
		if ref.CallerInvolved || ref.UserNetMinor != 0 {
			involvedRefs++
		}
	}
	for _, st := range l.OpenSettlements {
		if st.CallerInvolved || st.DeltaMinor != 0 {
			involvedSts++
		}
	}
	if involvedExps != 0 || involvedRefs != 0 || len(l.OpenAdjustments) != 0 || involvedSts != 0 || l.YourBalanceMinor != 0 || l.OpenCycleNetMinor != 0 {
		return fmt.Errorf("expected %s cleanly settled, got bal=%d openNet=%d exp=%d ref=%d adj=%d st=%d",
			userName, l.YourBalanceMinor, l.OpenCycleNetMinor, involvedExps, involvedRefs, len(l.OpenAdjustments), involvedSts)
	}
	return nil
}

func (sc *scenarioContext) thenUserSeesAdjustmentOwesNext(userName, date, amtStr string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	wantAbs, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenAdjustments) != 1 {
		return fmt.Errorf("expected 1 adjustment for %s, got %d", userName, len(l.OpenAdjustments))
	}
	a := l.OpenAdjustments[0]
	if a.BaselineSettledDate != date || a.DeltaMinor != -wantAbs {
		return fmt.Errorf("adjustment mismatch for %s: date=%s delta=%d (want %s, %d)",
			userName, a.BaselineSettledDate, a.DeltaMinor, date, -wantAbs)
	}
	return nil
}

func (sc *scenarioContext) thenOpenCycleMatchesForThree(n1, n2, n3 string) error {
	for _, name := range []string{n1, n2, n3} {
		u, err := sc.userByName(name)
		if err != nil {
			return err
		}
		l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
		if err != nil {
			return err
		}
		if err := assertOpenCycleNetInvariant(l, u.ID, name); err != nil {
			return err
		}
	}
	return nil
}

func (sc *scenarioContext) thenSettledHistoryCheckpoints(userName, firstLabel, secondLabel string, tbl *godog.Table) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, true, "", "")
	if err != nil {
		return err
	}
	if len(l.Checkpoints) != 2 {
		return fmt.Errorf("%s checkpoints len = %d, want 2 (%+v)", userName, len(l.Checkpoints), l.Checkpoints)
	}
	if l.Checkpoints[0].Label != firstLabel || l.Checkpoints[1].Label != secondLabel {
		return fmt.Errorf("%s checkpoint order = [%s, %s], want [%s, %s]",
			userName, l.Checkpoints[0].Label, l.Checkpoints[1].Label, firstLabel, secondLabel)
	}
	if l.LatestCheckpoint == nil || l.LatestCheckpoint.ID != l.Checkpoints[0].ID || l.LatestCheckpoint.Settlement == nil {
		return fmt.Errorf("%s latest_checkpoint missing or lacks triggering settlement: %+v", userName, l.LatestCheckpoint)
	}
	rows := tableToMaps(tbl)
	if len(rows) != len(l.Checkpoints) {
		return fmt.Errorf("expected %d table rows, got %d", len(l.Checkpoints), len(rows))
	}
	for i, row := range rows {
		cp := l.Checkpoints[i]
		if cp.Settlement == nil {
			return fmt.Errorf("%s checkpoint %s missing triggering settlement", userName, cp.Label)
		}
		wantAmt, err := parseDollarMinor(row["amount"])
		if err != nil {
			return err
		}
		if cp.Label != row["label"] ||
			cp.SettledDate != row["date"] ||
			cp.Settlement.FromName != row["from"] ||
			cp.Settlement.ToName != row["to"] ||
			cp.Settlement.AmountMinor != wantAmt ||
			cp.Settlement.Method != row["method"] {
			return fmt.Errorf("checkpoint %d mismatch: got label=%s date=%s settlement=%+v; want %+v",
				i, cp.Label, cp.SettledDate, cp.Settlement, row)
		}
	}
	return nil
}

func (sc *scenarioContext) thenSettledPaymentsIncludeBoth(userName, cpLabel, amt1Str, method1, amt2Str, method2 string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	amt1, err := parseDollarMinor(amt1Str)
	if err != nil {
		return err
	}
	amt2, err := parseDollarMinor(amt2Str)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, true, "", "")
	if err != nil {
		return err
	}
	var match1ID, match2ID string
	for _, st := range l.SettledSettlements {
		if st.CheckpointLabel != cpLabel {
			if (st.AmountMinor == amt1 && st.Method == method1) || (st.AmountMinor == amt2 && st.Method == method2) {
				return fmt.Errorf("%s payment (%s %s) unexpectedly appeared under checkpoint %s instead of %s",
					userName, ledger.FormatMinor(st.AmountMinor), st.Method, st.CheckpointLabel, cpLabel)
			}
			continue
		}
		if match1ID == "" && st.ID != match2ID && st.AmountMinor == amt1 && st.Method == method1 {
			match1ID = st.ID
			continue
		}
		if match2ID == "" && st.ID != match1ID && st.AmountMinor == amt2 && st.Method == method2 {
			match2ID = st.ID
			continue
		}
	}
	if match1ID == "" || match2ID == "" || match1ID == match2ID {
		return fmt.Errorf("%s settled_settlements under %s missing two distinct expected payments (%s %s: %q, %s %s: %q): %+v",
			userName, cpLabel, amt1Str, method1, match1ID, amt2Str, method2, match2ID, l.SettledSettlements)
	}
	return nil
}

func (sc *scenarioContext) thenSettledAdjustmentsInclude(userName, cpLabel, desc, deltaStr string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	wantDelta, err := parseDollarMinor(deltaStr)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, true, "", "")
	if err != nil {
		return err
	}
	for _, adj := range l.SettledAdjustments {
		if adj.SettledCheckpointLabel == cpLabel && adj.Description == desc && adj.DeltaMinor == wantDelta {
			return nil
		}
	}
	return fmt.Errorf("%s settled_adjustments under %s missing %q delta %s: %+v",
		userName, cpLabel, desc, deltaStr, l.SettledAdjustments)
}

// --- 06: Venmo ---

func (sc *scenarioContext) whenUserOpensVenmoSettleUp(actorName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, actor.ID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.SimplifiedTransfers) == 0 {
		return fmt.Errorf("expected transfer suggestion for %s", actorName)
	}
	tr := l.SimplifiedTransfers[0]
	var res venmoResponse
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/venmo-link?to_user_id=%s", sc.activeGroup, tr.ToUserID), nil, actor.ID, &res)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("GET venmo-link failed (%d): %s", code, string(body))
	}
	sc.lastVenmo = &res
	return nil
}

func (sc *scenarioContext) thenVenmoPrefilledAmountAndRecipient(amtStr, recipDisplay string) error {
	want, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	if sc.lastVenmo.AmountMinor != want {
		return fmt.Errorf("venmo amount = %d, want %d", sc.lastVenmo.AmountMinor, want)
	}
	wantFormatted := fmt.Sprintf("%d.%02d", want/100, want%100)
	if sc.lastVenmo.AmountFormatted != wantFormatted {
		return fmt.Errorf("venmo amount_formatted = %q, want %q", sc.lastVenmo.AmountFormatted, wantFormatted)
	}
	if sc.lastVenmo.Note != "SplitLedger settle up" {
		return fmt.Errorf("venmo note = %q, want %q", sc.lastVenmo.Note, "SplitLedger settle up")
	}
	gotDisplay := fmt.Sprintf("%s (@%s)", sc.lastVenmo.RecipientName, sc.lastVenmo.Handle)
	if gotDisplay != recipDisplay {
		return fmt.Errorf("venmo recipient = %q, want %q", gotDisplay, recipDisplay)
	}
	return nil
}

func (sc *scenarioContext) thenVenmoMobileDeepLink(want string) error {
	if sc.lastVenmo.MobileDeepLink != want {
		return fmt.Errorf("mobile_deep_link = %q, want %q", sc.lastVenmo.MobileDeepLink, want)
	}
	return nil
}

func (sc *scenarioContext) thenVenmoDesktopStartsWith(prefix string) error {
	if !strings.HasPrefix(sc.lastVenmo.DesktopURL, prefix) {
		return fmt.Errorf("desktop_url = %q, want prefix %q", sc.lastVenmo.DesktopURL, prefix)
	}
	if !strings.Contains(sc.lastVenmo.DesktopURL, "&note=SplitLedger%20settle%20up") {
		return fmt.Errorf("desktop_url = %q missing encoded note parameter", sc.lastVenmo.DesktopURL)
	}
	return nil
}

func (sc *scenarioContext) whenUserMarksVenmoSettled(actorName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, actor.ID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.SimplifiedTransfers) == 0 {
		return fmt.Errorf("expected transfer suggestion for %s", actorName)
	}
	tr := l.SimplifiedTransfers[0]
	return sc.recordSettlementAPI(actor.ID, tr.ToUserID, tr.AmountMinor, "venmo", "2026-12-23", "")
}

func (sc *scenarioContext) thenSettlementStampedAndZero(method, amtStr string) error {
	if sc.lastSettlementMethod != method {
		return fmt.Errorf("settlement method = %q, want %q", sc.lastSettlementMethod, method)
	}
	want, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	for _, name := range []string{"Sam", "Alex"} {
		u, err := sc.userByName(name)
		if err != nil {
			return err
		}
		l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
		if err != nil {
			return err
		}
		if l.LatestCheckpoint == nil {
			return fmt.Errorf("expected stamped checkpoint for %s", name)
		}
		if l.YourBalanceMinor != want {
			return fmt.Errorf("%s balance = %s, want %s", name, ledger.FormatMinor(l.YourBalanceMinor), ledger.FormatMinor(want))
		}
	}
	return nil
}

// --- 07: Auth, Groups, Security ---

func (sc *scenarioContext) givenGoogleOAuthConfigured() error {
	sc.allowedEmails = nil
	oauthCfg := auth.OAuthConfig{
		ClientID:     "test-client-id",
		ClientSecret: "test-client-secret",
		RedirectURL:  "http://localhost/api/auth/google/callback",
		ExchangeAndVerify: func(_ context.Context, _ string) (auth.GoogleIdentity, error) {
			return auth.GoogleIdentity{
				Sub:           "google-sub-bdd",
				Email:         "oauth.user@example.com",
				Name:          "OAuth User",
				EmailVerified: true,
			}, nil
		},
	}
	return sc.startServer("development", true, oauthCfg)
}

func (sc *scenarioContext) givenGoogleOAuthConfiguredWithAllowlist(raw string) error {
	var allowed []string
	for _, part := range strings.Split(raw, ",") {
		if e := strings.TrimSpace(part); e != "" {
			allowed = append(allowed, e)
		}
	}
	sc.allowedEmails = allowed
	oauthCfg := auth.OAuthConfig{
		ClientID:     "test-client-id",
		ClientSecret: "test-client-secret",
		RedirectURL:  "http://localhost/api/auth/google/callback",
		ExchangeAndVerify: func(_ context.Context, code string) (auth.GoogleIdentity, error) {
			return auth.GoogleIdentity{
				Sub:           "google-sub-" + code,
				Email:         code,
				Name:          "OAuth User",
				EmailVerified: true,
			}, nil
		},
	}
	return sc.startServer("development", true, oauthCfg)
}

func (sc *scenarioContext) whenUserCompletesOAuthCallback() error {
	return sc.whenSpecificUserCompletesOAuthCallback("ok-code")
}

func (sc *scenarioContext) whenSpecificUserCompletesOAuthCallback(codeParam string) error {
	code, _, resp, err := sc.do(http.MethodGet, "/api/auth/google/login", nil, "")
	if err != nil {
		return err
	}
	if code != http.StatusFound {
		return fmt.Errorf("login status = %d, want 302", code)
	}
	var stateCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == auth.OAuthStateCookieName {
			stateCookie = c
		}
	}
	if stateCookie == nil {
		return fmt.Errorf("missing oauth state cookie")
	}
	sc.oauthState = stateCookie
	_, _, _, err = sc.do(http.MethodGet, "/api/auth/google/callback?state="+stateCookie.Value+"&code="+url.QueryEscape(codeParam), nil, "", stateCookie)
	return err
}

func (sc *scenarioContext) thenNoSessionCookieAndNoUser(email string) error {
	var clearedState *http.Cookie
	for _, c := range sc.lastResp.Cookies() {
		if c.Name == auth.SessionCookieName {
			return fmt.Errorf("expected no session cookie, got %+v", c)
		}
		if c.Name == auth.OAuthStateCookieName {
			clearedState = c
		}
	}
	if clearedState == nil || (clearedState.MaxAge >= 0 && clearedState.Value != "") {
		return fmt.Errorf("expected OAuth state cookie to be cleared, got %+v", clearedState)
	}
	_, err := sc.queries.GetUserByEmail(context.Background(), strings.ToLower(strings.TrimSpace(email)))
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("expected no user row for %q, got err=%v", email, err)
	}
	return nil
}

func (sc *scenarioContext) thenResponseSetsSessionCookieAttrs() error {
	var sessionCookie, clearedState *http.Cookie
	for _, c := range sc.lastResp.Cookies() {
		switch c.Name {
		case auth.SessionCookieName:
			sessionCookie = c
		case auth.OAuthStateCookieName:
			clearedState = c
		}
	}
	if sessionCookie == nil {
		return fmt.Errorf("session cookie not set on response")
	}
	if !sessionCookie.HttpOnly {
		return fmt.Errorf("session cookie missing HttpOnly")
	}
	if sessionCookie.SameSite != http.SameSiteLaxMode {
		return fmt.Errorf("session cookie SameSite = %v, want Lax", sessionCookie.SameSite)
	}
	if clearedState == nil || (clearedState.MaxAge >= 0 && clearedState.Value != "") {
		return fmt.Errorf("expected OAuth state cookie to be cleared, got %+v", clearedState)
	}

	origResp := sc.lastResp
	origStatus := sc.lastStatus
	var me api.UserDTO
	code, meBody, _, err := sc.do(http.MethodGet, "/api/auth/me", nil, "", sessionCookie)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("GET /api/auth/me with OAuth session cookie = %d, want 200", code)
	}
	if err := json.Unmarshal(meBody, &me); err != nil {
		return err
	}
	if me.Email != "oauth.user@example.com" {
		return fmt.Errorf("unexpected authenticated user email %q", me.Email)
	}
	// Restore callback response for subsequent redirect assertion.
	sc.lastResp = origResp
	sc.lastStatus = origStatus
	return nil
}

func (sc *scenarioContext) thenRedirectsTo(location string) error {
	if sc.lastStatus != http.StatusFound {
		return fmt.Errorf("status = %d, want 302", sc.lastStatus)
	}
	if got := sc.lastResp.Header.Get("Location"); got != location {
		return fmt.Errorf("Location = %q, want %q", got, location)
	}
	return nil
}

func (sc *scenarioContext) givenServerProduction() error {
	return sc.startServer("production", true, auth.OAuthConfig{})
}

func (sc *scenarioContext) whenClientCallsDevSwitch() error {
	_, _, _, err := sc.do(http.MethodPost, "/api/auth/dev-switch", map[string]string{"email": "alex@example.com"}, "")
	return err
}

func (sc *scenarioContext) thenStatus403() error {
	if sc.lastStatus != http.StatusForbidden {
		return fmt.Errorf("status = %d, want 403 (body=%s)", sc.lastStatus, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) whenNonMemberRequestsGroupEndpoints(userName, groupName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	gid := sc.groupsByName[groupName]
	// Create a real recurring rule as an authorized member so non-member mutating probes target an existing resource.
	var seededRule api.RecurringRuleDTO
	rc, rb, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring", gid), map[string]any{
		"description":     "Member Rent",
		"amount_minor":    100000,
		"paid_by_user_id": sc.activeUserID,
		"next_run_date":   "2026-12-01",
	}, sc.activeUserID, &seededRule)
	if err != nil || rc != http.StatusCreated {
		return fmt.Errorf("seed recurring rule for 403 probe failed (%d, %v): %s", rc, err, string(rb))
	}

	// Assert 403 across all read and mutating group endpoints, including CSV/JSON exports and recurring rules.
	type probe struct {
		method string
		path   string
		body   any
	}
	probes := []probe{
		{http.MethodGet, fmt.Sprintf("/api/groups/%s", gid), nil},
		{http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger", gid), nil},
		{http.MethodGet, fmt.Sprintf("/api/groups/%s/activity", gid), nil},
		{http.MethodGet, fmt.Sprintf("/api/groups/%s/tags/suggest?description=coffee", gid), nil},
		{http.MethodGet, fmt.Sprintf("/api/groups/%s/venmo-link?to_user_id=%s", gid, sc.activeUserID), nil},
		{http.MethodGet, fmt.Sprintf("/api/groups/%s/export?format=csv", gid), nil},
		{http.MethodGet, fmt.Sprintf("/api/groups/%s/export?format=json", gid), nil},
		{http.MethodGet, fmt.Sprintf("/api/groups/%s/recurring", gid), nil},
		{http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring", gid), map[string]any{
			"description": "Sneak Bill", "amount_minor": 1000, "paid_by_user_id": sc.activeUserID, "next_run_date": "2026-12-01",
		}},
		{http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring/%s/confirm", gid, seededRule.ID), map[string]any{
			"expected_run_date": "2026-12-01",
		}},
		{http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring/%s/skip", gid, seededRule.ID), map[string]any{
			"expected_run_date": "2026-12-01",
		}},
		{http.MethodDelete, fmt.Sprintf("/api/groups/%s/recurring/%s", gid, seededRule.ID), nil},
		{http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", gid), map[string]any{
			"description": "Sneak", "expense_date": "2026-12-18", "amount_minor": 1000, "paid_by_user_id": u.ID,
		}},
		{http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", gid), map[string]any{
			"from_user_id": u.ID, "to_user_id": sc.activeUserID, "amount_minor": 1000, "method": "venmo", "settled_date": "2026-12-18",
		}},
		{http.MethodPatch, fmt.Sprintf("/api/groups/%s/default-split", gid), map[string]any{
			"default_split_mode": "equal", "default_split_config": map[string]any{},
		}},
	}
	sc.lastStatuses = nil
	for _, p := range probes {
		code, _, _, err := sc.do(p.method, p.path, p.body, u.ID)
		if err != nil {
			return err
		}
		sc.lastStatuses = append(sc.lastStatuses, code)
	}
	return nil
}

func (sc *scenarioContext) thenEveryRequest403() error {
	if len(sc.lastStatuses) == 0 {
		return fmt.Errorf("no requests recorded")
	}
	for i, code := range sc.lastStatuses {
		if code != http.StatusForbidden {
			return fmt.Errorf("request[%d] status = %d, want 403", i, code)
		}
	}
	return nil
}

func (sc *scenarioContext) givenReceiptAttachment(groupName, uri string) error {
	ctx := context.Background()
	alex, err := sc.ensureUser("", "Alex", "", "")
	if err != nil {
		return err
	}
	sam, err := sc.ensureUser("", "Sam", "", "")
	if err != nil {
		return err
	}
	if _, err := sc.ensureUser("", "Jordan", "", ""); err != nil {
		return err
	}
	gid, ok := sc.groupsByName[groupName]
	if !ok {
		gid, err = sc.createGroupAPI(groupName, []string{alex.ID, sam.ID}, true)
		if err != nil {
			return err
		}
	}
	fileID := strings.TrimPrefix(uri, "local://")
	if _, err := sc.store.Put(ctx, fileID, []byte("fake-jpeg")); err != nil {
		return err
	}
	if _, err := sc.queries.CreateAttachment(ctx, sqlc.CreateAttachmentParams{
		ID:          fileID,
		GroupID:     gid,
		Uri:         uri,
		ContentType: "image/jpeg",
		SizeBytes:   int64(len("fake-jpeg")),
		UploadedBy:  alex.ID,
		CreatedAt:   db.NowRFC3339(),
	}); err != nil {
		return err
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", gid), map[string]any{
		"description":     "Receipt Expense",
		"expense_date":    "2026-12-18",
		"amount_minor":    2500,
		"paid_by_user_id": alex.ID,
		"receipt_uri":     uri,
	}, alex.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create receipt expense via API failed (%d): %s", code, string(body))
	}
	// Verify authorized member can fetch the attachment cleanly.
	getCode, getBody, _, err := sc.do(http.MethodGet, "/api/attachments/"+fileID, nil, alex.ID)
	if err != nil {
		return err
	}
	if getCode != http.StatusOK || string(getBody) != "fake-jpeg" {
		return fmt.Errorf("member GET attachment = %d %q, want 200 fake-jpeg", getCode, string(getBody))
	}
	return nil
}

func (sc *scenarioContext) whenClientRequestsGET(path string) error {
	// Test both unauthenticated and authenticated traversal so neither path leaks.
	_, _, _, err := sc.do(http.MethodGet, path, nil, "")
	if err != nil {
		return err
	}
	if strings.Contains(string(sc.lastBody), "root:") {
		return fmt.Errorf("unauthenticated traversal leaked file content")
	}
	if sc.activeUserID != "" {
		if sc.lastStatus != http.StatusBadRequest && sc.lastStatus != http.StatusNotFound {
			return fmt.Errorf("unauthenticated traversal status = %d, want 400 or 404", sc.lastStatus)
		}
		_, _, _, err = sc.do(http.MethodGet, path, nil, sc.activeUserID)
		if err != nil {
			return err
		}
	}
	return nil
}

func (sc *scenarioContext) thenStatus400Or404() error {
	if sc.lastStatus != http.StatusBadRequest && sc.lastStatus != http.StatusNotFound {
		return fmt.Errorf("status = %d, want 400 or 404 (body=%s)", sc.lastStatus, string(sc.lastBody))
	}
	if strings.Contains(string(sc.lastBody), "root:") {
		return fmt.Errorf("traversal response leaked file content")
	}
	return nil
}

func (sc *scenarioContext) whenNonMemberRequestsGET(userName, path string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	_, _, _, err = sc.do(http.MethodGet, path, nil, u.ID)
	return err
}

func (sc *scenarioContext) whenCheckDuplicates(actorName, desc, dateStr, amount string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amount)
	if err != nil {
		return err
	}
	var res api.CheckDuplicatesResponse
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/check-duplicates", sc.activeGroup), map[string]any{
		"description":  desc,
		"expense_date": dateStr,
		"amount_minor": amt,
	}, actor.ID, &res)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("check-duplicates failed (%d): %s", code, string(body))
	}
	sc.lastDupCheck = &res
	sc.lastDupCheckAmount = amt
	sc.lastDupCheckDate = dateStr
	return nil
}

func (sc *scenarioContext) thenDuplicateCheckWarns(expectedDesc string) error {
	if sc.lastDupCheck == nil {
		return fmt.Errorf("expected duplicate check result, got nil")
	}
	if len(sc.lastDupCheck.Matches) == 0 {
		return fmt.Errorf("expected at least 1 duplicate match for %q, got 0", expectedDesc)
	}
	for _, m := range sc.lastDupCheck.Matches {
		if m.Description != expectedDesc {
			continue
		}
		if m.Reason != ledger.DuplicateReasonSimilarExpense {
			return fmt.Errorf("match reason = %q, want %q", m.Reason, ledger.DuplicateReasonSimilarExpense)
		}
		if m.DayDiff != 1 {
			return fmt.Errorf("match day_diff = %d, want 1", m.DayDiff)
		}
		if m.AmountMinor != 14200 {
			return fmt.Errorf("match amount_minor = %d, want 14200", m.AmountMinor)
		}
		if m.ReasonLabel != "Same amount, 1 day apart, similar payee" {
			return fmt.Errorf("match reason_label = %q, want %q", m.ReasonLabel, "Same amount, 1 day apart, similar payee")
		}
		return nil
	}
	return fmt.Errorf("expected duplicate warning mentioning %q, got %+v", expectedDesc, sc.lastDupCheck.Matches)
}

func (sc *scenarioContext) thenDuplicateCheckWarnsWithReason(expectedDesc, expectedReason, expectedLabel string) error {
	if sc.lastDupCheck == nil {
		return fmt.Errorf("expected duplicate check result, got nil")
	}
	candDate, err := time.Parse("2006-01-02", sc.lastDupCheckDate)
	if err != nil {
		return fmt.Errorf("invalid recorded check date %q: %w", sc.lastDupCheckDate, err)
	}
	for _, m := range sc.lastDupCheck.Matches {
		if m.Description != expectedDesc {
			continue
		}
		if m.Reason != expectedReason {
			return fmt.Errorf("match reason = %q, want %q", m.Reason, expectedReason)
		}
		if m.ReasonLabel != expectedLabel {
			return fmt.Errorf("match reason_label = %q, want %q", m.ReasonLabel, expectedLabel)
		}
		if m.AmountMinor != sc.lastDupCheckAmount {
			return fmt.Errorf("match amount_minor = %d, want %d", m.AmountMinor, sc.lastDupCheckAmount)
		}
		exDate, err := time.Parse("2006-01-02", m.ExpenseDate)
		if err != nil {
			return fmt.Errorf("invalid matched expense date %q: %w", m.ExpenseDate, err)
		}
		wantDayDiff := int((candDate.UTC().Unix() - exDate.UTC().Unix()) / 86400)
		if m.DayDiff != wantDayDiff {
			return fmt.Errorf("match day_diff = %d, want %d", m.DayDiff, wantDayDiff)
		}
		if rec, ok := sc.expenseRecords[expectedDesc]; ok && m.ExpenseDate != rec.ExpenseDate {
			return fmt.Errorf("match expense_date = %q, want %q", m.ExpenseDate, rec.ExpenseDate)
		}
		return nil
	}
	return fmt.Errorf("expected duplicate warning mentioning %q, got %+v", expectedDesc, sc.lastDupCheck.Matches)
}

func (sc *scenarioContext) whenConfirmAndSaveExpense(actorName, desc, dateStr, amount string) error {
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
		"expense_date":    dateStr,
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("confirmed create expense failed (%d): %s", code, string(body))
	}
	sc.lastExpense = &detail
	sc.expensesByDesc[detail.Description] = detail.ID
	sc.expenseRecords[detail.Description] = recordedExpense{ID: detail.ID, AmountMinor: amt, ExpenseDate: dateStr}
	return nil
}

func (sc *scenarioContext) thenBothExpensesExistInGroup(descA, descB, groupName string) error {
	gid, ok := sc.groupsByName[groupName]
	if !ok {
		return fmt.Errorf("unknown group %q", groupName)
	}
	l, err := sc.getLedger(gid, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.OpenExpenses) != 2 {
		return fmt.Errorf("expected exactly 2 open expenses in %q, got %d", groupName, len(l.OpenExpenses))
	}
	byDesc := make(map[string]api.OpenExpenseSummaryDTO, len(l.OpenExpenses))
	for _, e := range l.OpenExpenses {
		byDesc[e.Description] = e
	}
	expA, foundA := byDesc[descA]
	expB, foundB := byDesc[descB]
	if !foundA || !foundB {
		return fmt.Errorf("expected both %q (found=%t) and %q (found=%t) in %q", descA, foundA, descB, foundB, groupName)
	}
	wantA, okA := sc.expenseRecords[descA]
	wantB, okB := sc.expenseRecords[descB]
	if !okA || !okB {
		return fmt.Errorf("missing recorded expense expectations for %q (ok=%t) or %q (ok=%t)", descA, okA, descB, okB)
	}
	if expA.ID != wantA.ID || expA.AmountMinor != wantA.AmountMinor || expA.ExpenseDate != wantA.ExpenseDate {
		return fmt.Errorf("%q = (id=%s, %d, %s), want (id=%s, %d, %s)", descA, expA.ID, expA.AmountMinor, expA.ExpenseDate, wantA.ID, wantA.AmountMinor, wantA.ExpenseDate)
	}
	if expB.ID != wantB.ID || expB.AmountMinor != wantB.AmountMinor || expB.ExpenseDate != wantB.ExpenseDate {
		return fmt.Errorf("%q = (id=%s, %d, %s), want (id=%s, %d, %s)", descB, expB.ID, expB.AmountMinor, expB.ExpenseDate, wantB.ID, wantB.AmountMinor, wantB.ExpenseDate)
	}
	return nil
}
