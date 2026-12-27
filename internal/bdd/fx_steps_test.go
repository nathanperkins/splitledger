package bdd_test

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/fx"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

type fxMockRate struct {
	rate          string
	effectiveDate string
}

func (sc *scenarioContext) resetFXState() {
	sc.fxMu.Lock()
	sc.fxRoutes = make(map[string]fxMockRate)
	sc.fxCalls = make(map[string]int)
	sc.fxMu.Unlock()
	sc.fxMockNow = time.Time{}
	sc.fxQuota = nil
	sc.lastFXResp = nil
	sc.lastFXStatus = 0
	sc.lastFXHeader = nil
}

func (sc *scenarioContext) ensureFXServer() error {
	if sc.fxProvider == nil {
		sc.fxProvider = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v2/rate/"), "/")
			if len(parts) != 2 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			base, quote := parts[0], parts[1]
			reqDate := r.URL.Query().Get("date")
			key := base + "|" + quote + "|" + reqDate

			sc.fxMu.Lock()
			if sc.fxCalls == nil {
				sc.fxCalls = make(map[string]int)
			}
			sc.fxCalls[key]++
			mr, ok := sc.fxRoutes[key]
			sc.fxMu.Unlock()

			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"rate not mocked"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"base":%q,"quote":%q,"date":%q,"rate":%s}`, base, quote, mr.effectiveDate, mr.rate)
		}))
	}
	var opts []fx.Option
	opts = append(opts, fx.WithBaseURL(sc.fxProvider.URL), fx.WithErrorCacheTTL(0))
	if !sc.fxMockNow.IsZero() {
		fixed := sc.fxMockNow
		opts = append(opts, fx.WithNow(func() time.Time { return fixed }))
	}
	sc.fxService = fx.NewService(sc.queries, opts...)
	return sc.restartRouterKeepingState()
}

func (sc *scenarioContext) fxPairKey(base, quote, reqDate string) string {
	return strings.ToUpper(strings.TrimSpace(base)) + "|" + strings.ToUpper(strings.TrimSpace(quote)) + "|" + strings.TrimSpace(reqDate)
}

func (sc *scenarioContext) fxSetMockRate(base, quote, reqDate, rate, effDate string) {
	sc.fxMu.Lock()
	if sc.fxRoutes == nil {
		sc.fxRoutes = make(map[string]fxMockRate)
	}
	sc.fxRoutes[sc.fxPairKey(base, quote, reqDate)] = fxMockRate{rate: rate, effectiveDate: effDate}
	sc.fxMu.Unlock()
}

func (sc *scenarioContext) fxCallCount(base, quote, reqDate string) int {
	sc.fxMu.Lock()
	defer sc.fxMu.Unlock()
	return sc.fxCalls[sc.fxPairKey(base, quote, reqDate)]
}

func parseCurrencyMinor(raw string) (currency string, minor int64, err error) {
	s := strings.TrimSpace(raw)
	neg := false
	switch {
	case strings.HasPrefix(s, "-"):
		neg = true
		s = strings.TrimSpace(strings.TrimPrefix(s, "-"))
	case strings.HasPrefix(s, "+"):
		s = strings.TrimSpace(strings.TrimPrefix(s, "+"))
	}
	switch {
	case strings.HasPrefix(s, "¥"):
		currency = "JPY"
		num := strings.ReplaceAll(strings.TrimSpace(strings.TrimPrefix(s, "¥")), ",", "")
		val, perr := strconv.ParseInt(num, 10, 64)
		if perr != nil {
			return "", 0, fmt.Errorf("invalid JPY amount %q: %w", raw, perr)
		}
		minor = val
	case strings.HasPrefix(s, "$"):
		currency = "USD"
		val, perr := parseDollarMinor(s)
		if perr != nil {
			return "", 0, perr
		}
		minor = val
	default:
		return "", 0, fmt.Errorf("unsupported currency prefix in %q", raw)
	}
	if neg {
		minor = -minor
	}
	return currency, minor, nil
}

func registerFXSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	// Setup / Background
	ctx.Step(`^a group "([^"]*)" with primary currency "([^"]*)" and members:$`, sc.givenGroupWithCurrencyTable)
	ctx.Step(`^a group "([^"]*)" with primary currency "([^"]*)" and members "([^"]*)" and "([^"]*)"$`, sc.givenGroupWithCurrencyTwoMembers)
	ctx.Step(`^today in UTC is "([^"]*)"$`, sc.givenTodayInUTC)
	ctx.Step(`^the per-user FX rate limit is (\d+) per minute$`, sc.givenPerUserFXRateLimit)
	ctx.Step(`^the FX provider returns rate "([^"]*)" with effective date "([^"]*)" for "([^"]*)" to "([^"]*)" on "([^"]*)"$`, sc.givenFXProviderReturnsRate)
	ctx.Step(`^the FX provider returns rate "([^"]*)" for "([^"]*)" to "([^"]*)" on today in UTC$`, sc.givenFXProviderReturnsRateToday)

	// Group creation & currency updates
	ctx.Step(`^"([^"]*)" creates a group "([^"]*)" with primary currency "([^"]*)" and members "([^"]*)", "([^"]*)", and "([^"]*)"$`, sc.whenCreatesGroupWithCurrencyThree)
	ctx.Step(`^"([^"]*)" attempts to create a group "([^"]*)" with primary currency "([^"]*)"$`, sc.whenAttemptsCreateGroupWithCurrency)
	ctx.Step(`^"([^"]*)" updates "([^"]*)" primary currency to "([^"]*)"$`, sc.whenUpdatesGroupCurrency)
	ctx.Step(`^"([^"]*)" attempts to update "([^"]*)" primary currency back to "([^"]*)"$`, sc.whenUpdatesGroupCurrency)
	ctx.Step(`^the request succeeds with group currency "([^"]*)"$`, sc.thenRequestSucceedsGroupCurrency)
	ctx.Step(`^"([^"]*)" still has primary currency "([^"]*)"$`, sc.thenGroupHasPrimaryCurrency)

	// Expenses
	ctx.Step(`^"([^"]*)" adds an expense "([^"]*)" on "([^"]*)" for "([^"]*)" paid by "([^"]*)" split "([^"]*)"$`, sc.whenAddsFXExpense)
	ctx.Step(`^"([^"]*)" adds another expense "([^"]*)" on "([^"]*)" for "([^"]*)" paid by "([^"]*)" split "([^"]*)"$`, sc.whenAddsFXExpense)
	ctx.Step(`^"([^"]*)" adds an expense "([^"]*)" on "([^"]*)" for "([^"]*)" with manual fx_rate "([^"]*)" paid by "([^"]*)" split "([^"]*)"$`, sc.whenAddsFXExpenseManual)
	ctx.Step(`^"([^"]*)" attempts to add an expense "([^"]*)" on "([^"]*)" for "([^"]*)" with manual fx_rate "([^"]*)"$`, sc.whenAttemptsFXExpenseManual)
	ctx.Step(`^"([^"]*)" edits "([^"]*)" to "([^"]*)" in "([^"]*)"$`, sc.whenEditsFXExpenseToCurrency)
	ctx.Step(`^"([^"]*)" adds a JPY expense "([^"]*)" on "([^"]*)" for "([^"]*)" with exact splits (\w+) (\d+) and (\w+) (\d+)$`, sc.whenAddsJPYExactExpense)
	ctx.Step(`^"([^"]*)" adds a JPY personal expense "([^"]*)" on "([^"]*)" for "([^"]*)" paid by "([^"]*)"$`, sc.whenAddsJPYPersonalExpense)
	ctx.Step(`^"([^"]*)" attempts a foreign-currency itemized JPY expense in "([^"]*)"$`, sc.whenAttemptsForeignItemizedJPY)
	ctx.Step(`^"([^"]*)" adds an itemized JPY expense "([^"]*)" with assigned "([^"]*)" (\d+) for "([^"]*)", "([^"]*)" (\d+) for "([^"]*)", proportional "([^"]*)" (\d+), and proportional "([^"]*)" (-?\d+)$`, sc.whenAddsPrimaryJPYItemizedWithProportional)

	// Settlements & Venmo
	ctx.Step(`^"([^"]*)" settles using method "([^"]*)" for "([^"]*)" on "([^"]*)" with manual fx_rate "([^"]*)"$`, sc.whenSettlesWithManualFX)
	ctx.Step(`^"([^"]*)" attempts to settle in "([^"]*)" using method "([^"]*)"$`, sc.whenAttemptsSettleInGroupMethod)
	ctx.Step(`^"([^"]*)" attempts to fetch the Venmo link for "([^"]*)"$`, sc.whenAttemptsVenmoLinkForGroup)

	// FX Rate API
	ctx.Step(`^"([^"]*)" attempts to fetch an FX rate from "([^"]*)" to "([^"]*)" on "([^"]*)"$`, sc.whenAttemptsFetchFXRate)
	ctx.Step(`^"([^"]*)" attempts to fetch an FX rate from "([^"]*)" to "([^"]*)" on 2 days from today in UTC$`, sc.whenAttemptsFetchFXRatePlus2Days)
	ctx.Step(`^"([^"]*)" requests GET /api/fx/rate for "([^"]*)" to "([^"]*)" on "([^"]*)"$`, sc.whenRequestsFXRate)
	ctx.Step(`^"([^"]*)" requests GET /api/fx/rate for "([^"]*)" to "([^"]*)" without a date$`, sc.whenRequestsFXRateNoDate)

	// Splitwise JSON Import & CSV Export
	ctx.Step(`^"([^"]*)" parses a Splitwise JSON export containing a "([^"]*)" expense of "([^"]*)", an unsupported "([^"]*)" expense of "([^"]*)", and a cutoff date$`, sc.whenParsesSplitwiseFXExport)
	ctx.Step(`^"([^"]*)" commits the selected draft rows$`, sc.whenCommitsSelectedFXDraftRows)
	ctx.Step(`^"([^"]*)" downloads the group CSV export for FX verification$`, sc.whenDownloadsFXCSVExport)

	// Assertions
	ctx.Step(`^the request is rejected with status 409 Conflict$`, sc.thenFXRejectedStatus(http.StatusConflict))
	ctx.Step(`^the request is rejected with status 422 Unprocessable Entity$`, sc.thenFXRejectedStatus(http.StatusUnprocessableEntity))
	ctx.Step(`^the expense has canonical currency "([^"]*)" and amount_minor (\d+)$`, sc.thenExpenseCanonicalCurrencyAndMinor)
	ctx.Step(`^all group net balances in "([^"]*)" sum to "([^"]*)"$`, sc.thenFXGroupNetBalancesSumTo)
	ctx.Step(`^the expense stores canonical amount "([^"]*)" in "([^"]*)"$`, sc.thenExpenseStoresCanonical)
	ctx.Step(`^"([^"]*)" stores canonical amount "([^"]*)" in "([^"]*)"$`, sc.thenNamedExpenseStoresCanonical)
	ctx.Step(`^the expense stores FX metadata:$`, sc.thenExpenseStoresFXMetadata)
	ctx.Step(`^"([^"]*)" has cleared FX metadata with fx_source "([^"]*)"$`, sc.thenNamedExpenseClearedFXMetadata)
	ctx.Step(`^the FX rate for "([^"]*)/([^"]*)" on "([^"]*)" is cached in SQLite with effective date "([^"]*)"$`, sc.thenFXRateCachedWithEffectiveDate)
	ctx.Step(`^no row exists in the fx_rates cache for "([^"]*)/([^"]*)" on "([^"]*)"$`, sc.thenNoFXRateCacheRow)
	ctx.Step(`^the FX provider was called only (\d+) time for "([^"]*)/([^"]*)" on "([^"]*)"$`, sc.thenFXProviderCalledTimes)
	ctx.Step(`^the response returns rate "([^"]*)" with effective date "([^"]*)"$`, sc.thenFXResponseRateAndDate)
	ctx.Step(`^the response returns rate "([^"]*)" with effective date equal to today in UTC$`, sc.thenFXResponseRateToday)
	ctx.Step(`^the last FX response is HTTP (\d+) with Retry-After$`, sc.thenLastFXResponseStatusRetryAfter)
	ctx.Step(`^the settlement stores canonical amount "([^"]*)" in "([^"]*)" and original "([^"]*)" with fx_source "([^"]*)"$`, sc.thenSettlementStoresFX)
	ctx.Step(`^the "([^"]*)" row is included with canonical amount "([^"]*)" and original amount_minor (\d+) in "([^"]*)"$`, sc.thenDraftRowIncludedWithFX)
	ctx.Step(`^the "([^"]*)" row is skipped with an explicit unsupported-currency warning$`, sc.thenDraftRowSkippedUnsupportedCurrency)
	ctx.Step(`^the committed expense stores canonical amount "([^"]*)", original_amount_minor (\d+), original_currency "([^"]*)", fx_rate "([^"]*)", and fx_source "([^"]*)"$`, sc.thenCommittedExpenseStoresFX)
	ctx.Step(`^the expense stores canonical amount "([^"]*)" with (\w+) owed "([^"]*)" and (\w+) owed "([^"]*)"$`, sc.thenExpenseCanonicalAndTwoOwed)
	ctx.Step(`^the expense stores canonical amount "([^"]*)" in "([^"]*)" with split_mode "([^"]*)" and 100% owed by "([^"]*)"$`, sc.thenExpenseCanonicalPersonal)
	ctx.Step(`^the JPY expense total is "([^"]*)" with (\w+) owed "([^"]*)" and (\w+) owed "([^"]*)"$`, sc.thenJPYExpenseTotalAndTwoOwed)
	ctx.Step(`^the CSV export contains "([^"]*)", "([^"]*)", "([^"]*)", "([^"]*)", and "([^"]*)"$`, sc.thenCSVExportContainsFXValues)
}

func (sc *scenarioContext) createGroupWithCurrencyAPI(name, currency string, memberIDs []string) (string, int, []byte, error) {
	if len(memberIDs) == 0 {
		return "", 0, nil, fmt.Errorf("group %q requires at least one member", name)
	}
	ownerID := memberIDs[0]
	var others []string
	if len(memberIDs) > 1 {
		others = memberIDs[1:]
	}
	var created api.GroupDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, "/api/groups", map[string]any{
		"name":       name,
		"currency":   currency,
		"member_ids": others,
	}, ownerID, &created)
	if err != nil {
		return "", code, body, err
	}
	if code == http.StatusCreated {
		sc.groupsByName[name] = created.ID
		sc.activeGroup = created.ID
		if sc.activeUserID == "" {
			sc.activeUserID = ownerID
		}
	}
	return created.ID, code, body, nil
}

func (sc *scenarioContext) givenGroupWithCurrencyTable(name, currency string, tbl *godog.Table) error {
	if err := sc.ensureFXServer(); err != nil {
		return err
	}
	var memberIDs []string
	for _, row := range tbl.Rows[1:] {
		u, err := sc.ensureUser(row.Cells[0].Value, row.Cells[1].Value, row.Cells[2].Value, row.Cells[3].Value)
		if err != nil {
			return err
		}
		memberIDs = append(memberIDs, u.ID)
	}
	_, code, body, err := sc.createGroupWithCurrencyAPI(name, currency, memberIDs)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create group %q (%s) failed (%d): %s", name, currency, code, string(body))
	}
	return nil
}

func (sc *scenarioContext) givenGroupWithCurrencyTwoMembers(name, currency, m1, m2 string) error {
	u1, err := sc.ensureUser("", m1, "", "")
	if err != nil {
		return err
	}
	u2, err := sc.ensureUser("", m2, "", "")
	if err != nil {
		return err
	}
	_, code, body, err := sc.createGroupWithCurrencyAPI(name, currency, []string{u1.ID, u2.ID})
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create group %q (%s) failed (%d): %s", name, currency, code, string(body))
	}
	return nil
}

func (sc *scenarioContext) givenTodayInUTC(dateISO string) error {
	t, err := time.Parse("2006-01-02", dateISO)
	if err != nil {
		return err
	}
	sc.fxMockNow = t.UTC().Add(12 * time.Hour)
	return sc.ensureFXServer()
}

func (sc *scenarioContext) givenPerUserFXRateLimit(limit int) error {
	q := api.DefaultQuotaConfig()
	q.FXUserPerMinLimit = limit
	sc.fxQuota = &q
	return sc.ensureFXServer()
}

func (sc *scenarioContext) givenFXProviderReturnsRate(rate, effDate, base, quote, reqDate string) error {
	sc.fxSetMockRate(base, quote, reqDate, rate, effDate)
	return nil
}

func (sc *scenarioContext) fxTodayUTC() time.Time {
	if !sc.fxMockNow.IsZero() {
		return sc.fxMockNow.UTC()
	}
	sc.fxMockNow = time.Now().UTC()
	return sc.fxMockNow
}

func (sc *scenarioContext) givenFXProviderReturnsRateToday(rate, base, quote string) error {
	today := sc.fxTodayUTC().Format("2006-01-02")
	sc.fxSetMockRate(base, quote, today, rate, today)
	return nil
}

func (sc *scenarioContext) whenCreatesGroupWithCurrencyThree(actorName, groupName, currency, m1, m2, m3 string) error {
	var memberIDs []string
	for _, name := range []string{m1, m2, m3} {
		u, err := sc.ensureUser("", name, "", "")
		if err != nil {
			return err
		}
		memberIDs = append(memberIDs, u.ID)
	}
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	// Put actor first so they create the group.
	ordered := []string{actor.ID}
	for _, id := range memberIDs {
		if id != actor.ID {
			ordered = append(ordered, id)
		}
	}
	_, code, body, err := sc.createGroupWithCurrencyAPI(groupName, currency, ordered)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create group %q (%s) failed (%d): %s", groupName, currency, code, string(body))
	}
	return nil
}

func (sc *scenarioContext) whenAttemptsCreateGroupWithCurrency(actorName, groupName, currency string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	_, _, _, err = sc.createGroupWithCurrencyAPI(groupName, currency, []string{actor.ID})
	return err
}

func (sc *scenarioContext) whenUpdatesGroupCurrency(actorName, groupName, currency string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	gid, ok := sc.groupsByName[groupName]
	if !ok {
		return fmt.Errorf("unknown group %q", groupName)
	}
	_, _, _, err = sc.do(http.MethodPatch, "/api/groups/"+gid, map[string]any{
		"currency": currency,
	}, actor.ID)
	return err
}

func (sc *scenarioContext) thenRequestSucceedsGroupCurrency(want string) error {
	if sc.lastStatus < 200 || sc.lastStatus >= 300 {
		return fmt.Errorf("expected 2xx, got %d: %s", sc.lastStatus, string(sc.lastBody))
	}
	var g api.GroupDetailDTO
	if err := json.Unmarshal(sc.lastBody, &g); err != nil {
		return fmt.Errorf("decode group: %w", err)
	}
	if g.Currency != want {
		return fmt.Errorf("group currency = %q, want %q", g.Currency, want)
	}
	return nil
}

func (sc *scenarioContext) thenGroupHasPrimaryCurrency(groupName, want string) error {
	gid, ok := sc.groupsByName[groupName]
	if !ok {
		return fmt.Errorf("unknown group %q", groupName)
	}
	var g api.GroupDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, "/api/groups/"+gid, nil, sc.activeUserID, &g)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("GET group failed (%d): %s", code, string(body))
	}
	if g.Currency != want {
		return fmt.Errorf("group %q currency = %q, want %q", groupName, g.Currency, want)
	}
	return nil
}

func (sc *scenarioContext) postFXExpense(actorID, desc, date, currency string, amountMinor int64, paidByID, splitMode, manualRate string, extra map[string]any) error {
	payload := map[string]any{
		"description":     desc,
		"expense_date":    date,
		"amount_minor":    amountMinor,
		"currency":        currency,
		"paid_by_user_id": paidByID,
		"split_mode":      splitMode,
	}
	if manualRate != "" {
		payload["fx_rate"] = manualRate
	}
	if splitMode == "equal" {
		if _, has := extra["participants"]; !has {
			rows, err := sc.queries.ListGroupMembers(context.Background(), sc.activeGroup)
			if err != nil {
				return fmt.Errorf("list group members for equal split: %w", err)
			}
			ids := make([]string, 0, len(rows))
			for _, m := range rows {
				ids = append(ids, m.ID)
			}
			payload["participants"] = ids
		}
	}
	for k, v := range extra {
		payload[k] = v
	}
	var created api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), payload, actorID, &created)
	if err != nil {
		return err
	}
	if code == http.StatusCreated {
		sc.lastExpense = &created
		sc.expensesByDesc[desc] = created.ID
		sc.expenseRecords[desc] = recordedExpense{ID: created.ID, AmountMinor: created.AmountMinor, ExpenseDate: created.ExpenseDate}
	} else {
		_ = body
	}
	return nil
}

func (sc *scenarioContext) whenAddsFXExpense(actorName, desc, date, amtRaw, paidByName, splitMode string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	payer, err := sc.userByName(paidByName)
	if err != nil {
		return err
	}
	curr, minor, err := parseCurrencyMinor(amtRaw)
	if err != nil {
		return err
	}
	if err := sc.postFXExpense(actor.ID, desc, date, curr, minor, payer.ID, splitMode, "", nil); err != nil {
		return err
	}
	if sc.lastStatus != http.StatusCreated {
		return fmt.Errorf("create expense %q failed (%d): %s", desc, sc.lastStatus, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) whenAddsFXExpenseManual(actorName, desc, date, amtRaw, manualRate, paidByName, splitMode string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	payer, err := sc.userByName(paidByName)
	if err != nil {
		return err
	}
	curr, minor, err := parseCurrencyMinor(amtRaw)
	if err != nil {
		return err
	}
	if err := sc.postFXExpense(actor.ID, desc, date, curr, minor, payer.ID, splitMode, manualRate, nil); err != nil {
		return err
	}
	if sc.lastStatus != http.StatusCreated {
		return fmt.Errorf("create manual FX expense %q failed (%d): %s", desc, sc.lastStatus, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) whenAttemptsFXExpenseManual(actorName, desc, date, amtRaw, manualRate string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	curr, minor, err := parseCurrencyMinor(amtRaw)
	if err != nil {
		return err
	}
	return sc.postFXExpense(actor.ID, desc, date, curr, minor, actor.ID, "equal", manualRate, nil)
}

func (sc *scenarioContext) whenEditsFXExpenseToCurrency(actorName, desc, amtRaw, currency string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID, ok := sc.expensesByDesc[desc]
	if !ok {
		return fmt.Errorf("unknown expense %q", desc)
	}
	_, minor, err := parseCurrencyMinor(amtRaw)
	if err != nil {
		return err
	}
	var updated api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), map[string]any{
		"amount_minor": minor,
		"currency":     currency,
	}, actor.ID, &updated)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("PATCH expense %q failed (%d): %s", desc, code, string(body))
	}
	sc.lastExpense = &updated
	return nil
}

func (sc *scenarioContext) whenAddsJPYExactExpense(actorName, desc, date, amtRaw, u1Name string, u1Amt int64, u2Name string, u2Amt int64) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	u1, err := sc.userByName(u1Name)
	if err != nil {
		return err
	}
	u2, err := sc.userByName(u2Name)
	if err != nil {
		return err
	}
	curr, minor, err := parseCurrencyMinor(amtRaw)
	if err != nil {
		return err
	}
	extra := map[string]any{
		"exact_minor": map[string]int64{
			u1.ID: u1Amt,
			u2.ID: u2Amt,
		},
	}
	if err := sc.postFXExpense(actor.ID, desc, date, curr, minor, actor.ID, "exact", "", extra); err != nil {
		return err
	}
	if sc.lastStatus != http.StatusCreated {
		return fmt.Errorf("create JPY exact expense failed (%d): %s", sc.lastStatus, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) whenAddsJPYPersonalExpense(actorName, desc, date, amtRaw, paidByName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	payer, err := sc.userByName(paidByName)
	if err != nil {
		return err
	}
	curr, minor, err := parseCurrencyMinor(amtRaw)
	if err != nil {
		return err
	}
	if err := sc.postFXExpense(actor.ID, desc, date, curr, minor, payer.ID, "personal", "", nil); err != nil {
		return err
	}
	if sc.lastStatus != http.StatusCreated {
		return fmt.Errorf("create JPY personal expense failed (%d): %s", sc.lastStatus, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) whenAttemptsForeignItemizedJPY(actorName, groupName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	gid, ok := sc.groupsByName[groupName]
	if !ok {
		return fmt.Errorf("unknown group %q", groupName)
	}
	sc.activeGroup = gid
	return sc.postFXExpense(actor.ID, "Bad Foreign Itemized", "2026-12-20", "JPY", 1000, actor.ID, "itemized", "0.0065", map[string]any{
		"items": []map[string]any{
			{"name": "Ramen", "amount_minor": 1000, "quantity": 1, "assigned_user_ids": []string{actor.ID}},
		},
	})
}

func (sc *scenarioContext) whenAddsPrimaryJPYItemizedWithProportional(
	actorName, desc, item1Name string, item1Amt int64, item1User,
	item2Name string, item2Amt int64, item2User,
	prop1Name string, prop1Amt int64,
	prop2Name string, prop2Amt int64,
) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	u1, err := sc.userByName(item1User)
	if err != nil {
		return err
	}
	u2, err := sc.userByName(item2User)
	if err != nil {
		return err
	}
	total := item1Amt + item2Amt + prop1Amt + prop2Amt
	extra := map[string]any{
		"items": []map[string]any{
			{"name": item1Name, "amount_minor": item1Amt, "quantity": 1, "assigned_user_ids": []string{u1.ID}, "allocation_mode": "assigned"},
			{"name": item2Name, "amount_minor": item2Amt, "quantity": 1, "assigned_user_ids": []string{u2.ID}, "allocation_mode": "assigned"},
			{"name": prop1Name, "amount_minor": prop1Amt, "quantity": 1, "allocation_mode": "proportional"},
			{"name": prop2Name, "amount_minor": prop2Amt, "quantity": 1, "allocation_mode": "proportional"},
		},
	}
	if err := sc.postFXExpense(actor.ID, desc, "2026-12-20", "JPY", total, actor.ID, "itemized", "", extra); err != nil {
		return err
	}
	if sc.lastStatus != http.StatusCreated {
		return fmt.Errorf("create JPY itemized expense failed (%d): %s", sc.lastStatus, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) whenSettlesWithManualFX(fromName, method, amtRaw, date, manualRate string) error {
	from, err := sc.userByName(fromName)
	if err != nil {
		return err
	}
	// Find the other member in the two-person Household group.
	var toID string
	for _, u := range sc.usersByID {
		if u.ID != from.ID {
			toID = u.ID
			break
		}
	}
	curr, minor, err := parseCurrencyMinor(amtRaw)
	if err != nil {
		return err
	}
	_, _, _, err = sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", sc.activeGroup), map[string]any{
		"from_user_id": from.ID,
		"to_user_id":   toID,
		"amount_minor": minor,
		"currency":     curr,
		"fx_rate":      manualRate,
		"method":       method,
		"settled_date": date,
	}, from.ID)
	if err != nil {
		return err
	}
	if sc.lastStatus != http.StatusCreated {
		return fmt.Errorf("FX settlement failed (%d): %s", sc.lastStatus, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) whenAttemptsSettleInGroupMethod(fromName, groupName, method string) error {
	from, err := sc.userByName(fromName)
	if err != nil {
		return err
	}
	gid, ok := sc.groupsByName[groupName]
	if !ok {
		return fmt.Errorf("unknown group %q", groupName)
	}
	var toID string
	for _, u := range sc.usersByID {
		if u.ID != from.ID {
			toID = u.ID
			break
		}
	}
	_, _, _, err = sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", gid), map[string]any{
		"from_user_id": from.ID,
		"to_user_id":   toID,
		"amount_minor": 500,
		"method":       method,
		"settled_date": "2026-12-18",
	}, from.ID)
	return err
}

func (sc *scenarioContext) whenAttemptsVenmoLinkForGroup(actorName, groupName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	gid, ok := sc.groupsByName[groupName]
	if !ok {
		return fmt.Errorf("unknown group %q", groupName)
	}
	var toID string
	for _, u := range sc.usersByID {
		if u.ID != actor.ID {
			toID = u.ID
			break
		}
	}
	path := fmt.Sprintf("/api/groups/%s/venmo-link?to_user_id=%s&amount_minor=750", gid, url.QueryEscape(toID))
	_, _, _, err = sc.do(http.MethodGet, path, nil, actor.ID)
	return err
}

func (sc *scenarioContext) doFXRateGET(actorName, base, quote, dateISO string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	q := url.Values{}
	q.Set("base", base)
	q.Set("quote", quote)
	if dateISO != "" {
		q.Set("date", dateISO)
	}
	code, body, resp, err := sc.do(http.MethodGet, "/api/fx/rate?"+q.Encode(), nil, actor.ID)
	if err != nil {
		return err
	}
	sc.lastFXStatus = code
	sc.lastFXHeader = resp.Header.Clone()
	if code == http.StatusOK {
		var out api.FXRateResponse
		if err := json.Unmarshal(body, &out); err != nil {
			return fmt.Errorf("decode FX rate response: %w", err)
		}
		sc.lastFXResp = &out
	} else {
		sc.lastFXResp = nil
	}
	return nil
}

func (sc *scenarioContext) whenAttemptsFetchFXRate(actorName, base, quote, dateISO string) error {
	return sc.doFXRateGET(actorName, base, quote, dateISO)
}

func (sc *scenarioContext) whenAttemptsFetchFXRatePlus2Days(actorName, base, quote string) error {
	dateISO := sc.fxTodayUTC().AddDate(0, 0, 2).Format("2006-01-02")
	return sc.doFXRateGET(actorName, base, quote, dateISO)
}

func (sc *scenarioContext) whenRequestsFXRate(actorName, base, quote, dateISO string) error {
	return sc.doFXRateGET(actorName, base, quote, dateISO)
}

func (sc *scenarioContext) whenRequestsFXRateNoDate(actorName, base, quote string) error {
	return sc.doFXRateGET(actorName, base, quote, "")
}

func (sc *scenarioContext) whenParsesSplitwiseFXExport(actorName, cur1, amt1, cur2, amt2 string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	sam, err := sc.userByName("Sam")
	if err != nil {
		return err
	}
	payload := map[string]any{
		"user": map[string]any{"id": 10, "first_name": actor.Name, "email": actor.Email},
		"groups": []map[string]any{
			{
				"id":   77,
				"name": "FX Export Group",
				"members": []map[string]any{
					{"id": 10, "first_name": actor.Name, "email": actor.Email},
					{"id": 20, "first_name": sam.Name, "email": sam.Email},
				},
			},
		},
		"expenses": []map[string]any{
			{
				"id":            1,
				"group_id":      77,
				"description":   "Tokyo Ramen",
				"cost":          amt1,
				"currency_code": cur1,
				"date":          "2026-12-18T12:00:00Z",
				"payment":       false,
				"users": []map[string]any{
					{"user_id": 10, "paid_share": amt1, "owed_share": "2500"},
					{"user_id": 20, "paid_share": "0", "owed_share": "2500"},
				},
			},
			{
				"id":            2,
				"group_id":      77,
				"description":   "Paris Cafe",
				"cost":          amt2,
				"currency_code": cur2,
				"date":          "2026-12-18T14:00:00Z",
				"payment":       false,
				"users": []map[string]any{
					{"user_id": 10, "paid_share": amt2, "owed_share": "10.00"},
					{"user_id": 20, "paid_share": "0.00", "owed_share": "10.00"},
				},
			},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	mappings, err := json.Marshal(map[string]api.SplitwiseMemberMappingAction{
		"10": {Action: "map", UserID: actor.ID},
		"20": {Action: "map", UserID: sam.ID},
	})
	if err != nil {
		return err
	}
	code, body, err := sc.postSplitwiseMultipart(
		actor.ID,
		"/api/groups/"+sc.activeGroup+"/imports/splitwise/parse",
		"sw-fx.json",
		raw,
		map[string]string{
			"splitwise_group_id":      "77",
			"member_mappings_json":    string(mappings),
			"date_from":               "2026-12-15",
			"include_settlements":     "true",
			"include_opening_balance": "false",
		},
	)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("splitwise FX parse failed (%d): %s", code, string(body))
	}
	var parsed api.SplitwiseParseResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return fmt.Errorf("decode splitwise parse: %w", err)
	}
	sc.lastImportDraft = &parsed.Draft
	return nil
}

func (sc *scenarioContext) whenCommitsSelectedFXDraftRows(actorName string) error {
	if sc.lastImportDraft == nil {
		return fmt.Errorf("no active import draft")
	}
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	var resp api.CommitImportDraftResponse
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/import-drafts/%s/commit", sc.lastImportDraft.ID), map[string]any{}, actor.ID, &resp)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("commit draft failed (%d): %s", code, string(body))
	}
	sc.lastCommitResp = &resp
	return nil
}

func (sc *scenarioContext) whenDownloadsFXCSVExport(actorName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	code, body, resp, err := sc.do(http.MethodGet, fmt.Sprintf("/api/groups/%s/export?format=csv", sc.activeGroup), nil, actor.ID)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("CSV export failed (%d): %s", code, string(body))
	}
	sc.lastExportCT = resp.Header.Get("Content-Type")
	sc.lastExportBody = body
	return nil
}

func (sc *scenarioContext) thenFXRejectedStatus(want int) func() error {
	return func() error {
		if sc.lastStatus != want {
			return fmt.Errorf("status = %d, want %d (body=%s)", sc.lastStatus, want, string(sc.lastBody))
		}
		return nil
	}
}

func (sc *scenarioContext) thenExpenseCanonicalCurrencyAndMinor(wantCurr string, wantMinor int64) error {
	if sc.lastExpense == nil {
		return fmt.Errorf("no expense recorded")
	}
	if sc.lastExpense.Currency != wantCurr || sc.lastExpense.AmountMinor != wantMinor {
		return fmt.Errorf("expense = (%s, %d), want (%s, %d)", sc.lastExpense.Currency, sc.lastExpense.AmountMinor, wantCurr, wantMinor)
	}
	return nil
}

func (sc *scenarioContext) thenExpenseSplitsTotalExact(amtRaw string) error {
	if sc.lastExpense == nil {
		return fmt.Errorf("no expense recorded")
	}
	_, want, err := parseCurrencyMinor(amtRaw)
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

func (sc *scenarioContext) thenFXGroupNetBalancesSumTo(groupName, amtRaw string) error {
	gid, ok := sc.groupsByName[groupName]
	if !ok {
		return fmt.Errorf("unknown group %q", groupName)
	}
	_, want, err := parseCurrencyMinor(amtRaw)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(gid, sc.activeUserID, true, "", "")
	if err != nil {
		return err
	}
	var sum int64
	for _, b := range l.Balances {
		sum += b.BalanceMinor
	}
	if sum != want {
		return fmt.Errorf("net balances sum in %q = %d, want %d", groupName, sum, want)
	}
	return nil
}

func (sc *scenarioContext) thenExpenseStoresCanonical(amtRaw, wantCurr string) error {
	if sc.lastExpense == nil {
		return fmt.Errorf("no expense recorded")
	}
	_, wantMinor, err := parseCurrencyMinor(amtRaw)
	if err != nil {
		return err
	}
	if sc.lastExpense.Currency != wantCurr || sc.lastExpense.AmountMinor != wantMinor {
		return fmt.Errorf("expense = (%s, %d), want (%s, %d)", sc.lastExpense.Currency, sc.lastExpense.AmountMinor, wantCurr, wantMinor)
	}
	return nil
}

func (sc *scenarioContext) thenNamedExpenseStoresCanonical(desc, amtRaw, wantCurr string) error {
	expID, ok := sc.expensesByDesc[desc]
	if !ok {
		return fmt.Errorf("unknown expense %q", desc)
	}
	exp, err := sc.getExpense(sc.activeGroup, expID, sc.activeUserID)
	if err != nil {
		return err
	}
	sc.lastExpense = exp
	return sc.thenExpenseStoresCanonical(amtRaw, wantCurr)
}

func (sc *scenarioContext) thenExpenseStoresFXMetadata(tbl *godog.Table) error {
	if sc.lastExpense == nil {
		return fmt.Errorf("no expense recorded")
	}
	row := tbl.Rows[1]
	wantOrigMinor, err := strconv.ParseInt(row.Cells[0].Value, 10, 64)
	if err != nil {
		return err
	}
	wantOrigCurr := row.Cells[1].Value
	wantRate := row.Cells[2].Value
	wantRateDate := row.Cells[3].Value
	wantSource := row.Cells[4].Value
	e := sc.lastExpense
	if e.OriginalAmountMinor == nil || *e.OriginalAmountMinor != wantOrigMinor {
		return fmt.Errorf("original_amount_minor = %v, want %d", e.OriginalAmountMinor, wantOrigMinor)
	}
	if e.OriginalCurrency != wantOrigCurr || e.FXRate != wantRate || e.FXRateDate != wantRateDate || e.FXSource != wantSource {
		return fmt.Errorf("FX metadata = (%s, %s, %s, %s), want (%s, %s, %s, %s)",
			e.OriginalCurrency, e.FXRate, e.FXRateDate, e.FXSource,
			wantOrigCurr, wantRate, wantRateDate, wantSource)
	}
	return nil
}

func (sc *scenarioContext) thenNamedExpenseClearedFXMetadata(desc, wantSource string) error {
	expID, ok := sc.expensesByDesc[desc]
	if !ok {
		return fmt.Errorf("unknown expense %q", desc)
	}
	e, err := sc.getExpense(sc.activeGroup, expID, sc.activeUserID)
	if err != nil {
		return err
	}
	if e.OriginalAmountMinor != nil || e.OriginalCurrency != "" || e.FXRate != "" || e.FXRateDate != "" || e.FXSource != wantSource {
		return fmt.Errorf("expected cleared FX metadata, got orig_amt=%v orig_curr=%q rate=%q date=%q source=%q",
			e.OriginalAmountMinor, e.OriginalCurrency, e.FXRate, e.FXRateDate, e.FXSource)
	}
	return nil
}

func (sc *scenarioContext) thenFXRateCachedWithEffectiveDate(base, quote, reqDate, wantEffDate string) error {
	var effDate string
	err := sc.sqlDB.QueryRowContext(context.Background(),
		`SELECT effective_date FROM fx_rates WHERE base_currency = ? AND quote_currency = ? AND rate_date = ?`,
		base, quote, reqDate).Scan(&effDate)
	if err != nil {
		return fmt.Errorf("expected cached fx_rates row for %s/%s on %s: %w", base, quote, reqDate, err)
	}
	if effDate != wantEffDate {
		return fmt.Errorf("cached effective_date = %q, want %q", effDate, wantEffDate)
	}
	return nil
}

func (sc *scenarioContext) thenNoFXRateCacheRow(base, quote, reqDate string) error {
	var count int
	err := sc.sqlDB.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM fx_rates WHERE base_currency = ? AND quote_currency = ? AND rate_date = ?`,
		base, quote, reqDate).Scan(&count)
	if err != nil {
		return err
	}
	if count != 0 {
		return fmt.Errorf("expected 0 fx_rates rows for %s/%s on %s, got %d", base, quote, reqDate, count)
	}
	return nil
}

func (sc *scenarioContext) thenFXProviderCalledTimes(want int, base, quote, reqDate string) error {
	if got := sc.fxCallCount(base, quote, reqDate); got != want {
		return fmt.Errorf("FX provider calls for %s/%s on %s = %d, want %d", base, quote, reqDate, got, want)
	}
	return nil
}

func (sc *scenarioContext) thenFXResponseRateAndDate(wantRate, wantEffDate string) error {
	if sc.lastFXStatus != http.StatusOK || sc.lastFXResp == nil {
		return fmt.Errorf("expected 200 FX response, got %d (%s)", sc.lastFXStatus, string(sc.lastBody))
	}
	if sc.lastFXResp.Rate != wantRate || sc.lastFXResp.EffectiveDate != wantEffDate {
		return fmt.Errorf("FX response = (%s, %s), want (%s, %s)", sc.lastFXResp.Rate, sc.lastFXResp.EffectiveDate, wantRate, wantEffDate)
	}
	return nil
}

func (sc *scenarioContext) thenFXResponseRateToday(wantRate string) error {
	return sc.thenFXResponseRateAndDate(wantRate, sc.fxTodayUTC().Format("2006-01-02"))
}

func (sc *scenarioContext) thenLastFXResponseStatusRetryAfter(wantStatus int) error {
	if sc.lastFXStatus != wantStatus {
		return fmt.Errorf("last FX status = %d, want %d (body=%s)", sc.lastFXStatus, wantStatus, string(sc.lastBody))
	}
	if sc.lastFXHeader == nil || sc.lastFXHeader.Get("Retry-After") == "" {
		return fmt.Errorf("missing Retry-After header on HTTP %d", wantStatus)
	}
	return nil
}

func (sc *scenarioContext) thenSettlementStoresFX(amtRaw, wantCurr, origRaw, wantSource string) error {
	var resp struct {
		Settlement api.SettlementDTO `json:"settlement"`
	}
	if err := json.Unmarshal(sc.lastBody, &resp); err != nil {
		return fmt.Errorf("decode settlement: %w", err)
	}
	_, wantMinor, err := parseCurrencyMinor(amtRaw)
	if err != nil {
		return err
	}
	origCurr, origMinor, err := parseCurrencyMinor(origRaw)
	if err != nil {
		return err
	}
	st := resp.Settlement
	if st.Currency != wantCurr || st.AmountMinor != wantMinor {
		return fmt.Errorf("settlement = (%s, %d), want (%s, %d)", st.Currency, st.AmountMinor, wantCurr, wantMinor)
	}
	if st.OriginalAmountMinor == nil || *st.OriginalAmountMinor != origMinor || st.OriginalCurrency != origCurr || st.FXSource != wantSource {
		return fmt.Errorf("settlement FX = (%v, %s, %s), want (%d, %s, %s)",
			st.OriginalAmountMinor, st.OriginalCurrency, st.FXSource, origMinor, origCurr, wantSource)
	}
	return nil
}

func (sc *scenarioContext) thenDraftRowIncludedWithFX(origCurr, amtRaw string, origMinor int64, wantOrigCurr string) error {
	if sc.lastImportDraft == nil {
		return fmt.Errorf("no active import draft")
	}
	_, wantMinor, err := parseCurrencyMinor(amtRaw)
	if err != nil {
		return err
	}
	for _, r := range sc.lastImportDraft.Rows {
		if r.OriginalCurrency == origCurr && r.OriginalAmountMinor != nil && *r.OriginalAmountMinor == origMinor {
			if r.AmountMinor != wantMinor || r.OriginalCurrency != wantOrigCurr {
				return fmt.Errorf("draft row FX mismatch: got amount=%d orig=%v %s", r.AmountMinor, r.OriginalAmountMinor, r.OriginalCurrency)
			}
			return nil
		}
	}
	return fmt.Errorf("draft row with %s %d not found in %+v", origCurr, origMinor, sc.lastImportDraft.Rows)
}

func (sc *scenarioContext) thenDraftRowSkippedUnsupportedCurrency(currency string) error {
	if sc.lastImportDraft == nil {
		return fmt.Errorf("no active import draft")
	}
	for _, r := range sc.lastImportDraft.Rows {
		if r.OriginalCurrency == currency || r.Currency == currency {
			return fmt.Errorf("expected unsupported currency %s row to be skipped, found row %+v", currency, r)
		}
	}
	for _, w := range sc.lastImportDraft.Warnings {
		if strings.Contains(strings.ToLower(w), "unsupported currency") {
			return nil
		}
	}
	return fmt.Errorf("expected unsupported-currency warning for %s, got warnings=%v", currency, sc.lastImportDraft.Warnings)
}

func (sc *scenarioContext) thenCommittedExpenseStoresFX(amtRaw string, origMinor int64, origCurr, fxRate, fxSource string) error {
	_, wantMinor, err := parseCurrencyMinor(amtRaw)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, sc.activeUserID, true, "", "")
	if err != nil {
		return err
	}
	for _, item := range l.OpenExpenses {
		detail, err := sc.getExpense(sc.activeGroup, item.ID, sc.activeUserID)
		if err != nil {
			return err
		}
		if detail.AmountMinor == wantMinor && detail.OriginalAmountMinor != nil && *detail.OriginalAmountMinor == origMinor &&
			detail.OriginalCurrency == origCurr && detail.FXRate == fxRate && detail.FXSource == fxSource {
			return nil
		}
	}
	return fmt.Errorf("no committed expense matching (%d, orig=%d %s, rate=%s, source=%s)", wantMinor, origMinor, origCurr, fxRate, fxSource)
}

func (sc *scenarioContext) thenExpenseCanonicalAndTwoOwed(amtRaw, u1Name, u1Raw, u2Name, u2Raw string) error {
	if sc.lastExpense == nil {
		return fmt.Errorf("no expense recorded")
	}
	_, wantTotal, err := parseCurrencyMinor(amtRaw)
	if err != nil {
		return err
	}
	if sc.lastExpense.AmountMinor != wantTotal {
		return fmt.Errorf("amount_minor = %d, want %d", sc.lastExpense.AmountMinor, wantTotal)
	}
	owed := map[string]int64{}
	for _, sp := range sc.lastExpense.Splits {
		owed[sp.UserID] = sp.OwedMinor
	}
	for _, pair := range []struct{ name, raw string }{{u1Name, u1Raw}, {u2Name, u2Raw}} {
		u, err := sc.userByName(pair.name)
		if err != nil {
			return err
		}
		_, want, err := parseCurrencyMinor(pair.raw)
		if err != nil {
			return err
		}
		if got := owed[u.ID]; got != want {
			return fmt.Errorf("%s owed = %d, want %d", pair.name, got, want)
		}
	}
	return nil
}

func (sc *scenarioContext) thenExpenseCanonicalPersonal(amtRaw, wantCurr, wantMode, ownerName string) error {
	if sc.lastExpense == nil {
		return fmt.Errorf("no expense recorded")
	}
	owner, err := sc.userByName(ownerName)
	if err != nil {
		return err
	}
	_, wantMinor, err := parseCurrencyMinor(amtRaw)
	if err != nil {
		return err
	}
	e := sc.lastExpense
	if e.Currency != wantCurr || e.AmountMinor != wantMinor || e.SplitMode != wantMode {
		return fmt.Errorf("expense = (%s, %d, %s), want (%s, %d, %s)", e.Currency, e.AmountMinor, e.SplitMode, wantCurr, wantMinor, wantMode)
	}
	if len(e.Splits) != 1 || e.Splits[0].UserID != owner.ID || e.Splits[0].OwedMinor != wantMinor {
		return fmt.Errorf("expected 100%% personal split for %s (%d), got %+v", ownerName, wantMinor, e.Splits)
	}
	return nil
}

func (sc *scenarioContext) thenJPYExpenseTotalAndTwoOwed(totalRaw, u1Name, u1Raw, u2Name, u2Raw string) error {
	return sc.thenExpenseCanonicalAndTwoOwed(totalRaw, u1Name, u1Raw, u2Name, u2Raw)
}

func (sc *scenarioContext) thenCSVExportContainsFXValues(v1, v2, v3, v4, v5 string) error {
	r := csv.NewReader(strings.NewReader(string(sc.lastExportBody)))
	records, err := r.ReadAll()
	if err != nil && err != io.EOF {
		return fmt.Errorf("parse CSV: %w", err)
	}
	if len(records) < 2 {
		return fmt.Errorf("expected header + data rows in CSV, got %d rows", len(records))
	}
	header := records[0]
	if !slices.Contains(header, v1) {
		return fmt.Errorf("CSV header %v missing column %q", header, v1)
	}
	joined := string(sc.lastExportBody)
	for _, want := range []string{v2, v3, v4, v5} {
		if !strings.Contains(joined, want) {
			return fmt.Errorf("CSV export missing %q (body=%s)", want, joined)
		}
	}
	// Verify the formatted original_amount column specifically equals v2 for the JPY row.
	colIdx := slices.Index(header, v1)
	if colIdx < 0 {
		return fmt.Errorf("missing %q column", v1)
	}
	for _, row := range records[1:] {
		if colIdx < len(row) && row[colIdx] == v2 {
			_ = ledger.DefaultCurrency
			return nil
		}
	}
	return fmt.Errorf("no CSV row had %s == %q", v1, v2)
}
