package bdd_test

import (
	"context"
	"fmt"

	"github.com/cucumber/godog"
)

type previewBDDState struct {
	res         mcpToolCallResult
	countsStart map[string]int
}

var previewStateBySC = map[*scenarioContext]*previewBDDState{}

func (sc *scenarioContext) previewState() *previewBDDState {
	st, ok := previewStateBySC[sc]
	if !ok {
		st = &previewBDDState{}
		previewStateBySC[sc] = st
	}
	return st
}

func registerMCPPreviewSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	ctx.Step(`^"([^"]*)" calls MCP tool "preview_mutations" with add_expenses, update_expenses, and add_refunds entries$`, sc.whenMCPPreviewMutationsCombined)
	ctx.Step(`^"preview_mutations" returns dry_run true with per-item statuses, computed splits, diffs, and refund caps$`, sc.thenPreviewReturnsDryRunReport)
	ctx.Step(`^out-of-window update or refund targets return "([^"]*)" without leaking expense fields$`, sc.thenPreviewOutsideWindowNoLeak)
	ctx.Step(`^duplicate warnings on add_expenses redact out-of-window matches to outside_mcp_window true$`, sc.thenPreviewAddDupRedacted)
	ctx.Step(`^no rows are written to expenses, expense_splits, expense_items, refunds, activity_logs, or fx_rates$`, sc.thenPreviewZeroDBWrites)
}

func (sc *scenarioContext) snapshotPreviewTableCounts() (map[string]int, error) {
	tables := []string{"expenses", "expense_splits", "expense_items", "refunds", "activity_logs", "fx_rates"}
	counts := make(map[string]int, len(tables))
	for _, tbl := range tables {
		var n int
		if err := sc.sqlDB.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM "+tbl).Scan(&n); err != nil {
			return nil, fmt.Errorf("count %s: %w", tbl, err)
		}
		counts[tbl] = n
	}
	return counts, nil
}

func (sc *scenarioContext) whenMCPPreviewMutationsCombined(userName string) error {
	st := &previewBDDState{}
	previewStateBySC[sc] = st

	alex, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	sam, err := sc.userByName("Sam")
	if err != nil {
		return err
	}
	gid := sc.activeGroup
	tok := sc.mcp().tokensByUser[userName]
	if tok == "" {
		tok = sc.mcp().lastAccessToken
	}

	oldDate := daysAgoISO(130)
	recentDate := daysAgoISO(2)

	// Seed an old expense (130d ago) and settle it below Alex's settlement line.
	oldID, err := sc.seedDatedExpense(gid, alex.ID, "Old Secret Hotel", oldDate, 8000, nil, "")
	if err != nil {
		return err
	}
	if err := sc.recordSettlementAPI(sam.ID, alex.ID, 4000, "cash", daysAgoISO(120), "preview_old_cp"); err != nil {
		return err
	}

	// Seed a recent visible expense for valid update + refund previews.
	recentID, err := sc.seedDatedExpense(gid, alex.ID, "Neighborhood Bistro", recentDate, 4000, nil, "")
	if err != nil {
		return err
	}

	countsStart, err := sc.snapshotPreviewTableCounts()
	if err != nil {
		return err
	}
	st.countsStart = countsStart

	res, err := sc.callMCPTool(tok, "preview_mutations", map[string]any{
		"group_id": gid,
		"add_expenses": []any{
			map[string]any{"payee": "New Bakery", "amount": "24.00", "currency": "USD", "date": recentDate, "paid_by": "me"},
			map[string]any{"payee": "Old Secret Hotel", "amount": "80.00", "currency": "USD", "date": oldDate, "paid_by": "me"},
		},
		"update_expenses": []any{
			map[string]any{"expense_id": recentID, "amount": "50.00"},
			map[string]any{"expense_id": oldID, "amount": "90.00"},
		},
		"add_refunds": []any{
			map[string]any{"expense_id": recentID, "mode": "proportional", "amount": "10.00", "date": recentDate},
			map[string]any{"expense_id": oldID, "mode": "full", "date": recentDate},
		},
	})
	if err != nil {
		return err
	}
	st.res = res
	return nil
}

func (sc *scenarioContext) thenPreviewReturnsDryRunReport() error {
	st := sc.previewState()
	if st.res.isError {
		return fmt.Errorf("preview_mutations returned isError=true: %s", st.res.contentText)
	}
	if st.res.body["dry_run"] != true {
		return fmt.Errorf("expected dry_run=true, got %+v", st.res.body)
	}
	adds, _ := st.res.body["add_expenses"].([]any)
	if len(adds) != 2 {
		return fmt.Errorf("expected 2 add_expenses previews, got %d", len(adds))
	}
	add0 := adds[0].(map[string]any)
	if add0["status"] != "valid" {
		return fmt.Errorf("add_expenses[0].status = %v, want valid", add0["status"])
	}
	if comp, ok := add0["computed"].(map[string]any); !ok || comp["splits"] == nil {
		return fmt.Errorf("add_expenses[0] missing computed.splits: %+v", add0)
	}

	updates, _ := st.res.body["update_expenses"].([]any)
	if len(updates) != 2 {
		return fmt.Errorf("expected 2 update_expenses previews, got %d", len(updates))
	}
	upd0 := updates[0].(map[string]any)
	if upd0["status"] != "valid" {
		return fmt.Errorf("update_expenses[0].status = %v, want valid", upd0["status"])
	}
	if diff, ok := upd0["diff"].(map[string]any); !ok || diff["amount_minor"] == nil {
		return fmt.Errorf("update_expenses[0] missing diff.amount_minor: %+v", upd0)
	}

	refunds, _ := st.res.body["add_refunds"].([]any)
	if len(refunds) != 2 {
		return fmt.Errorf("expected 2 add_refunds previews, got %d", len(refunds))
	}
	ref0 := refunds[0].(map[string]any)
	if ref0["status"] != "valid" {
		return fmt.Errorf("add_refunds[0].status = %v, want valid", ref0["status"])
	}
	compRef, ok := ref0["computed"].(map[string]any)
	if !ok || compRef["remaining_refundable_after_minor"] == nil {
		return fmt.Errorf("add_refunds[0] missing remaining_refundable_after_minor: %+v", ref0)
	}
	return nil
}

func (sc *scenarioContext) thenPreviewOutsideWindowNoLeak(wantStatus string) error {
	st := sc.previewState()
	updates := st.res.body["update_expenses"].([]any)
	upd1 := updates[1].(map[string]any)
	if upd1["status"] != wantStatus {
		return fmt.Errorf("update_expenses[1].status = %v, want %q", upd1["status"], wantStatus)
	}
	if _, leaked := upd1["diff"]; leaked {
		return fmt.Errorf("update_expenses[1] leaked diff: %+v", upd1)
	}
	if _, leaked := upd1["computed"]; leaked {
		return fmt.Errorf("update_expenses[1] leaked computed: %+v", upd1)
	}

	refunds := st.res.body["add_refunds"].([]any)
	ref1 := refunds[1].(map[string]any)
	if ref1["status"] != wantStatus {
		return fmt.Errorf("add_refunds[1].status = %v, want %q", ref1["status"], wantStatus)
	}
	if _, leaked := ref1["computed"]; leaked {
		return fmt.Errorf("add_refunds[1] leaked computed: %+v", ref1)
	}
	return nil
}

func (sc *scenarioContext) thenPreviewAddDupRedacted() error {
	st := sc.previewState()
	adds := st.res.body["add_expenses"].([]any)
	add1 := adds[1].(map[string]any)
	if add1["status"] != "possible_duplicate" {
		return fmt.Errorf("add_expenses[1].status = %v, want possible_duplicate", add1["status"])
	}
	matches, _ := add1["matches"].([]any)
	if len(matches) == 0 {
		return fmt.Errorf("add_expenses[1] expected redacted match, got empty: %+v", add1)
	}
	for _, raw := range matches {
		m := raw.(map[string]any)
		if len(m) != 1 || m["outside_mcp_window"] != true {
			return fmt.Errorf("add_expenses[1] match leaked fields: %+v", m)
		}
	}
	return nil
}

func (sc *scenarioContext) thenPreviewZeroDBWrites() error {
	st := sc.previewState()
	countsEnd, err := sc.snapshotPreviewTableCounts()
	if err != nil {
		return err
	}
	for tbl, before := range st.countsStart {
		if after := countsEnd[tbl]; after != before {
			return fmt.Errorf("table %s mutated during preview_mutations: before=%d after=%d", tbl, before, after)
		}
	}
	return nil
}
