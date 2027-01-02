package bdd_test

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

type reconcileBDDState struct {
	debitRes    mcpToolCallResult
	refundRes   mcpToolCallResult
	redactedRes mcpToolCallResult
}

var reconcileStateBySC = map[*scenarioContext]*reconcileBDDState{}

func (sc *scenarioContext) reconcileState() *reconcileBDDState {
	st, ok := reconcileStateBySC[sc]
	if !ok {
		st = &reconcileBDDState{}
		reconcileStateBySC[sc] = st
	}
	return st
}

func registerMCPReconcileSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	ctx.Step(`^"([^"]*)" calls MCP tool "check_duplicate_expenses" with debit candidates carrying "([^"]*)", foreign currency "([^"]*)", or near-amount tip deltas, and refund candidates with "([^"]*)" "refund"$`, sc.whenMCPCheckDuplicateReconcile)
	ctx.Step(`^debit matches rank "([^"]*)", "([^"]*)", "([^"]*)", "([^"]*)", "([^"]*)", and "([^"]*)" with enriched metadata and "([^"]*)"$`, sc.thenDebitMatchesRankWithMetadata)
	ctx.Step(`^refund candidates return "([^"]*)" and "([^"]*)" while rejecting foreign currencies$`, sc.thenRefundCandidatesReturnAndRejectFX)
	ctx.Step(`^every match or refund whose record or parent is outside the MCP visibility window is redacted strictly to "([^"]*)" even when "([^"]*)" is supplied$`, sc.thenOutOfWindowMatchesRedactedEvenWithExclude)
}

func (sc *scenarioContext) whenMCPCheckDuplicateReconcile(userName, orderKey, foreignCurr, kindKey string) error {
	ctx := context.Background()
	st := &reconcileBDDState{}
	reconcileStateBySC[sc] = st

	alex, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	gid := sc.activeGroup
	tok := sc.mcp().tokensByUser[userName]
	if tok == "" {
		tok = sc.mcp().lastAccessToken
	}

	recentDate := daysAgoISO(2)
	shiftedDate := daysAgoISO(1)
	oldDate := daysAgoISO(130)

	// 1. Seed visible debit target matching all 6 reasons on a single multi-match candidate?
	// Easier & clearer: seed 6 distinct visible expenses on distinct merchants/amounts around recentDate,
	// plus 1 exact candidate testing metadata order_id + recurring_hints + 1 FX JPY + 1 near-amount.
	orderExpID, err := sc.seedDatedExpense(gid, alex.ID, "Amazon Warehouse", daysAgoISO(10), 4500, nil, "")
	if err != nil {
		return err
	}
	if _, err := sc.sqlDB.ExecContext(ctx, `UPDATE expenses SET metadata_json = ? WHERE id = ?`, `{"`+orderKey+`":"ORD-9001"}`, orderExpID); err != nil {
		return err
	}

	exactExpID, err := sc.seedDatedExpense(gid, alex.ID, "Coffee Roasters", recentDate, 1200, nil, "")
	if err != nil {
		return err
	}
	if _, err := sc.sqlDB.ExecContext(ctx, `UPDATE expenses SET metadata_json = ? WHERE id = ?`, `{"`+orderKey+`":"ORD-EXACT"}`, exactExpID); err != nil {
		return err
	}

	fxExpID, err := sc.seedDatedExpense(gid, alex.ID, "Tokyo Ramen", recentDate, 2000, nil, "")
	if err != nil {
		return err
	}
	if _, err := sc.queries.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
		Currency:            "USD",
		OriginalAmountMinor: sql.NullInt64{Int64: 3000, Valid: true},
		OriginalCurrency:    sql.NullString{String: foreignCurr, Valid: true},
		FxRate:              sql.NullString{String: "0.006667", Valid: true},
		FxRateDate:          sql.NullString{String: recentDate, Valid: true},
		FxSource:            "manual",
		UpdatedAt:           db.NowRFC3339(),
		ID:                  fxExpID,
		GroupID:             gid,
	}); err != nil {
		return err
	}

	// Similar expense: shifted by 1 day, same amount, high merchant overlap.
	if _, err := sc.seedDatedExpense(gid, alex.ID, "Corner Bakery Cafe", shiftedDate, 1850, nil, ""); err != nil {
		return err
	}
	// Same amount date: shifted by 1 day, same amount, different merchant name.
	if _, err := sc.seedDatedExpense(gid, alex.ID, "Mystery Vendor", shiftedDate, 2777, nil, ""); err != nil {
		return err
	}
	// Near amount same merchant (tip delta: 5000 vs 5800).
	if _, err := sc.seedDatedExpense(gid, alex.ID, "Sushi Bar", recentDate, 5000, nil, ""); err != nil {
		return err
	}

	// Active recurring rule matching Coffee Roasters for recurring_hints.
	if _, err := sc.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              db.NewID(),
		GroupID:         gid,
		Payee:           "Coffee Roasters",
		Description:     "Beans subscription",
		Category:        "Groceries",
		TagsJson:        "[]",
		AmountMinor:     1200,
		Currency:        "USD",
		PaidByUserID:    alex.ID,
		SplitMode:       "equal",
		SplitConfigJson: "{}",
		Frequency:       "monthly",
		IntervalCount:   1,
		IntervalUnit:    "months",
		DayOfMonth:      int64(time.Now().UTC().Day()),
		NextRunDate:     recentDate,
		Active:          1,
		CreatedBy:       alex.ID,
		CreatedAt:       db.NowRFC3339(),
		UpdatedAt:       db.NowRFC3339(),
	}); err != nil {
		return err
	}

	// Visible refund target + existing refund on Coffee Roasters.
	if _, err := sc.queries.CreateRefund(ctx, sqlc.CreateRefundParams{
		ID:                db.NewID(),
		GroupID:           gid,
		ExpenseID:         exactExpID,
		Description:       "Coffee Roasters partial return",
		RefundDate:        recentDate,
		AmountMinor:       500,
		Currency:          "USD",
		ReceivedByUserID:  alex.ID,
		Mode:              "proportional",
		RefundedItemsJson: "[]",
		SplitsJson:        fmt.Sprintf(`{%q:500}`, alex.ID),
		Status:            "confirmed",
		Note:              "",
		CreatedBy:         alex.ID,
		CreatedAt:         db.NowRFC3339(),
		UpdatedAt:         db.NowRFC3339(),
	}); err != nil {
		return err
	}

	// Seed an old settled expense (outside 100d window) with order_id and a refund on it.
	hiddenExpID, err := sc.seedDatedExpense(gid, alex.ID, "Old Secret Store", oldDate, 9900, nil, "")
	if err != nil {
		return err
	}
	if _, err := sc.sqlDB.ExecContext(ctx, `UPDATE expenses SET metadata_json = ? WHERE id = ?`, `{"`+orderKey+`":"ORD-HIDDEN"}`, hiddenExpID); err != nil {
		return err
	}
	// Settle exact balance so hiddenExpID (130d ago) sits beneath the caller's settlement line.
	sam, err := sc.userByName("Sam")
	if err != nil {
		return err
	}
	led, err := sc.getLedger(gid, alex.ID, true, "", "")
	if err != nil {
		return err
	}
	var samBal int64
	for _, b := range led.Balances {
		if b.UserID == sam.ID {
			samBal = b.BalanceMinor
		}
	}
	if samBal >= 0 {
		return fmt.Errorf("expected Sam to owe Alex before settling hidden expense, got %d", samBal)
	}
	if err := sc.recordSettlementAPI(sam.ID, alex.ID, -samBal, "cash", daysAgoISO(120), "old_cp"); err != nil {
		return err
	}
	if _, err := sc.queries.CreateRefund(ctx, sqlc.CreateRefundParams{
		ID:                db.NewID(),
		GroupID:           gid,
		ExpenseID:         hiddenExpID,
		Description:       "Old Secret Store return",
		RefundDate:        recentDate,
		AmountMinor:       1000,
		Currency:          "USD",
		ReceivedByUserID:  alex.ID,
		Mode:              "proportional",
		RefundedItemsJson: "[]",
		SplitsJson:        fmt.Sprintf(`{%q:1000}`, alex.ID),
		Status:            "confirmed",
		Note:              "",
		CreatedBy:         alex.ID,
		CreatedAt:         db.NowRFC3339(),
		UpdatedAt:         db.NowRFC3339(),
	}); err != nil {
		return err
	}

	// Also seed a single candidate target with same merchant/date as multiple matches?
	// We check each reason across the batch and assert the ranking order within a multi-match candidate too.
	// Debit batch call:
	debitRes, err := sc.callMCPTool(tok, "check_duplicate_expenses", map[string]any{
		"group_id": gid,
		"candidates": []any{
			map[string]any{kindKey: "debit", "date": recentDate, "amount": "45.00", "currency": "USD", "payee": "Amazon", orderKey: "ORD-9001"},
			map[string]any{kindKey: "debit", "date": recentDate, "amount": "12.00", "currency": "USD", "payee": "Coffee Roasters"},
			map[string]any{kindKey: "debit", "date": recentDate, "amount": "3000", "currency": foreignCurr, "payee": "Tokyo Ramen"},
			map[string]any{kindKey: "debit", "date": recentDate, "amount": "18.50", "currency": "USD", "payee": "Corner Bakery"},
			map[string]any{kindKey: "debit", "date": recentDate, "amount": "27.77", "currency": "USD", "payee": "Other Place"},
			map[string]any{kindKey: "debit", "date": recentDate, "amount": "58.00", "currency": "USD", "payee": "Sushi Bar"},
		},
	})
	if err != nil {
		return err
	}
	st.debitRes = debitRes

	// Refund batch call (valid group currency + invalid foreign currency):
	refundRes, err := sc.callMCPTool(tok, "check_duplicate_expenses", map[string]any{
		"group_id": gid,
		"candidates": []any{
			map[string]any{kindKey: "refund", "date": recentDate, "amount": "5.00", "currency": "USD", "payee": "Coffee Roasters"},
			map[string]any{kindKey: "refund", "date": recentDate, "amount": "500", "currency": foreignCurr, "payee": "Tokyo Ramen"},
		},
	})
	if err != nil {
		return err
	}
	st.refundRes = refundRes

	// Out-of-window redaction check with exclude_expense_id:
	redactedRes, err := sc.callMCPTool(tok, "check_duplicate_expenses", map[string]any{
		"group_id": gid,
		"candidates": []any{
			map[string]any{kindKey: "debit", "date": recentDate, "amount": "1.00", "currency": "USD", "payee": "Probe", orderKey: "ORD-HIDDEN", "exclude_expense_id": hiddenExpID},
			map[string]any{kindKey: "refund", "date": recentDate, "amount": "10.00", "currency": "USD", "payee": "Old Secret Store", "exclude_expense_id": hiddenExpID},
		},
	})
	if err != nil {
		return err
	}
	st.redactedRes = redactedRes
	return nil
}

func (sc *scenarioContext) thenDebitMatchesRankWithMetadata(r0, r1, r2, r3, r4, r5, hintsKey string) error {
	st := sc.reconcileState()
	if st.debitRes.isError {
		return fmt.Errorf("debit check_duplicate_expenses failed: %s", st.debitRes.contentText)
	}
	results, _ := st.debitRes.body["results"].([]any)
	wantReasons := []string{r0, r1, r2, r3, r4, r5}
	if len(results) != len(wantReasons) {
		return fmt.Errorf("expected %d debit results, got %d", len(wantReasons), len(results))
	}
	for i, want := range wantReasons {
		item := results[i].(map[string]any)
		matches, _ := item["matches"].([]any)
		if len(matches) == 0 {
			return fmt.Errorf("candidate %d expected match reason %q, got no matches: %+v", i, want, item)
		}
		m0 := matches[0].(map[string]any)
		if m0["reason"] != want {
			return fmt.Errorf("candidate %d match[0].reason = %v, want %q", i, m0["reason"], want)
		}
		if _, ok := m0["split_mode"]; !ok {
			return fmt.Errorf("candidate %d missing enriched split_mode: %+v", i, m0)
		}
		if _, ok := m0["refund_count"]; !ok {
			return fmt.Errorf("candidate %d missing enriched refund_count: %+v", i, m0)
		}
	}
	coffee := results[1].(map[string]any)
	hints, _ := coffee[hintsKey].([]any)
	if len(hints) == 0 {
		return fmt.Errorf("expected %s for Coffee Roasters, got %+v", hintsKey, coffee)
	}
	return nil
}

func (sc *scenarioContext) thenRefundCandidatesReturnAndRejectFX(existingKey, parentsKey string) error {
	st := sc.reconcileState()
	if st.refundRes.isError {
		return fmt.Errorf("refund check_duplicate_expenses failed: %s", st.refundRes.contentText)
	}
	results, _ := st.refundRes.body["results"].([]any)
	if len(results) != 2 {
		return fmt.Errorf("expected 2 refund results, got %d", len(results))
	}
	r0 := results[0].(map[string]any)
	if ex, _ := r0[existingKey].([]any); len(ex) == 0 {
		return fmt.Errorf("expected non-empty %s, got %+v", existingKey, r0)
	}
	if ps, _ := r0[parentsKey].([]any); len(ps) == 0 {
		return fmt.Errorf("expected non-empty %s, got %+v", parentsKey, r0)
	}
	r1 := results[1].(map[string]any)
	if r1["status"] != "failed" {
		return fmt.Errorf("expected foreign-currency refund candidate to fail, got %+v", r1)
	}
	return nil
}

func (sc *scenarioContext) thenOutOfWindowMatchesRedactedEvenWithExclude(_, _ string) error {
	st := sc.reconcileState()
	if st.redactedRes.isError {
		return fmt.Errorf("redacted check_duplicate_expenses failed: %s", st.redactedRes.contentText)
	}
	results, _ := st.redactedRes.body["results"].([]any)
	if len(results) != 2 {
		return fmt.Errorf("expected 2 redacted results, got %d", len(results))
	}
	assertOnlyOutside := func(label string, arr []any) error {
		if len(arr) == 0 {
			return fmt.Errorf("%s: expected redacted entry, got empty", label)
		}
		for _, raw := range arr {
			m := raw.(map[string]any)
			if len(m) != 1 || m["outside_mcp_window"] != true {
				return fmt.Errorf("%s leaked fields: %+v", label, m)
			}
		}
		return nil
	}
	debitMatches, _ := results[0].(map[string]any)["matches"].([]any)
	if err := assertOnlyOutside("debit order_id match", debitMatches); err != nil {
		return err
	}
	refundMatches, _ := results[1].(map[string]any)["existing_refund_matches"].([]any)
	if err := assertOnlyOutside("existing_refund_matches on hidden parent", refundMatches); err != nil {
		return err
	}
	return nil
}
