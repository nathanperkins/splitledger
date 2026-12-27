package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestPersonalSplitModeLifecycle(t *testing.T) {
	env := newPushInviteEnv(t, false)

	// 1. Reject conflicting split config on personal create.
	badCases := []struct {
		name          string
		wantErrSubstr string
		body          map[string]any
	}{
		{
			name: "other participant",
			body: map[string]any{
				"payee":           "Solo",
				"expense_date":    "2026-12-20",
				"amount_minor":    2500,
				"paid_by_user_id": env.alex.ID,
				"split_mode":      "personal",
				"participants":    []string{env.alex.ID, env.sam.ID},
			},
		},
		{
			name: "exact_minor supplied",
			body: map[string]any{
				"payee":           "Solo",
				"expense_date":    "2026-12-20",
				"amount_minor":    2500,
				"paid_by_user_id": env.alex.ID,
				"split_mode":      "personal",
				"exact_minor":     map[string]int64{env.alex.ID: 2500},
			},
		},
		{
			name: "percents supplied",
			body: map[string]any{
				"payee":           "Solo",
				"expense_date":    "2026-12-20",
				"amount_minor":    2500,
				"paid_by_user_id": env.alex.ID,
				"split_mode":      "personal",
				"percents":        map[string]float64{env.alex.ID: 100},
			},
		},
		{
			name:          "items with payer assigned_user_ids",
			wantErrSubstr: "assigned_user_ids",
			body: map[string]any{
				"payee":           "Solo",
				"expense_date":    "2026-12-20",
				"amount_minor":    2500,
				"paid_by_user_id": env.alex.ID,
				"split_mode":      "personal",
				"items": []map[string]any{
					{"name": "Strings", "amount_minor": 2500, "quantity": 1, "assigned_user_ids": []string{env.alex.ID}},
				},
			},
		},
		{
			name:          "items with other assigned_user_ids",
			wantErrSubstr: "assigned_user_ids",
			body: map[string]any{
				"payee":           "Solo",
				"expense_date":    "2026-12-20",
				"amount_minor":    2500,
				"paid_by_user_id": env.alex.ID,
				"split_mode":      "personal",
				"items": []map[string]any{
					{"name": "Strings", "amount_minor": 2500, "quantity": 1, "assigned_user_ids": []string{env.sam.ID}},
				},
			},
		},
	}
	for _, tc := range badCases {
		t.Run("reject "+tc.name, func(t *testing.T) {
			resp, body := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", tc.body, env.alex.ID)
			if resp.StatusCode != http.StatusUnprocessableEntity && resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400/422 (body=%s)", resp.StatusCode, string(body))
			}
			if tc.wantErrSubstr != "" && !strings.Contains(string(body), tc.wantErrSubstr) {
				t.Fatalf("body = %s, want substring %q", string(body), tc.wantErrSubstr)
			}
		})
	}

	// 2. Reject personal as group default_split_mode on both PATCH /default-split and POST /groups.
	defResp, defBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/default-split", map[string]any{
		"default_split_mode": "personal",
	}, env.alex.ID)
	if defResp.StatusCode != http.StatusUnprocessableEntity && defResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("group default-split personal status = %d, want 400/422 (body=%s)", defResp.StatusCode, string(defBody))
	}
	newGrpResp, newGrpBody := env.do(t, http.MethodPost, "/api/groups", map[string]any{
		"name":               "Invalid Personal Default",
		"default_split_mode": "personal",
	}, env.alex.ID)
	if newGrpResp.StatusCode != http.StatusUnprocessableEntity && newGrpResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST /groups personal default status = %d, want 400/422 (body=%s)", newGrpResp.StatusCode, string(newGrpBody))
	}

	// 3. Create personal expense: 100% assigned to payer, $0 balance impact for everyone.
	createResp, createBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"payee":           "Guitar Center",
		"description":     "New strings",
		"expense_date":    "2026-12-20",
		"amount_minor":    3200,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "personal",
		"category":        "Shopping",
	}, env.alex.ID)
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create personal expense = %d, want 201 (body=%s)", createResp.StatusCode, string(createBody))
	}
	var created api.ExpenseDetailDTO
	if err := json.Unmarshal(createBody, &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}
	if created.SplitMode != "personal" {
		t.Fatalf("split_mode = %q, want personal", created.SplitMode)
	}
	if len(created.Splits) != 1 || created.Splits[0].UserID != env.alex.ID || created.Splits[0].OwedMinor != 3200 {
		t.Fatalf("unexpected splits for personal expense: %+v", created.Splits)
	}

	getLedger := func(userID string) api.LedgerResponse {
		t.Helper()
		resp, body := env.do(t, http.MethodGet, "/api/groups/"+env.group.ID+"/ledger?include_settled=true", nil, userID)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET ledger = %d (body=%s)", resp.StatusCode, string(body))
		}
		var out api.LedgerResponse
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("unmarshal ledger: %v", err)
		}
		return out
	}

	ledAlex := getLedger(env.alex.ID)
	if ledAlex.YourBalanceMinor != 0 || ledAlex.OpenCycleNetMinor != 0 {
		t.Fatalf("alex balance = %d / open = %d, want 0", ledAlex.YourBalanceMinor, ledAlex.OpenCycleNetMinor)
	}
	ledSam := getLedger(env.sam.ID)
	if ledSam.YourBalanceMinor != 0 {
		t.Fatalf("sam balance = %d, want 0", ledSam.YourBalanceMinor)
	}

	// 4. Switch personal -> equal, then equal -> personal, then change payer while staying personal.
	patchToEqualResp, patchToEqualBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+created.ID, map[string]any{
		"split_mode":   "equal",
		"participants": []string{env.alex.ID, env.sam.ID},
	}, env.alex.ID)
	if patchToEqualResp.StatusCode != http.StatusOK {
		t.Fatalf("patch to equal = %d (body=%s)", patchToEqualResp.StatusCode, string(patchToEqualBody))
	}
	if got := getLedger(env.alex.ID).YourBalanceMinor; got != 1600 {
		t.Fatalf("after switching to equal, alex balance = %d, want 1600", got)
	}

	// Reject items with assigned_user_ids on patch to personal.
	badPatchResp, badPatchBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+created.ID, map[string]any{
		"split_mode": "personal",
		"items": []map[string]any{
			{"name": "Strings", "amount_minor": 3200, "quantity": 1, "assigned_user_ids": []string{env.alex.ID}},
		},
	}, env.alex.ID)
	if badPatchResp.StatusCode != http.StatusUnprocessableEntity && badPatchResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("patch personal with assigned items = %d, want 400/422 (body=%s)", badPatchResp.StatusCode, string(badPatchBody))
	}
	if !strings.Contains(string(badPatchBody), "assigned_user_ids") {
		t.Fatalf("patch personal body = %s, want substring %q", string(badPatchBody), "assigned_user_ids")
	}

	patchBackResp, patchBackBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+created.ID, map[string]any{
		"split_mode": "personal",
	}, env.alex.ID)
	if patchBackResp.StatusCode != http.StatusOK {
		t.Fatalf("patch back to personal = %d (body=%s)", patchBackResp.StatusCode, string(patchBackBody))
	}
	if got := getLedger(env.alex.ID).YourBalanceMinor; got != 0 {
		t.Fatalf("after switching back to personal, alex balance = %d, want 0", got)
	}

	// Changing payer on a personal expense reassigns 100% to the new payer with $0 balance impact.
	changePayerResp, changePayerBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+created.ID, map[string]any{
		"paid_by_user_id": env.sam.ID,
	}, env.alex.ID)
	if changePayerResp.StatusCode != http.StatusOK {
		t.Fatalf("change payer on personal = %d (body=%s)", changePayerResp.StatusCode, string(changePayerBody))
	}
	var updatedPayer api.ExpenseDetailDTO
	if err := json.Unmarshal(changePayerBody, &updatedPayer); err != nil {
		t.Fatalf("unmarshal updatedPayer: %v", err)
	}
	if updatedPayer.SplitMode != "personal" || len(updatedPayer.Splits) != 1 || updatedPayer.Splits[0].UserID != env.sam.ID || updatedPayer.Splits[0].OwedMinor != 3200 {
		t.Fatalf("unexpected splits after payer change: mode=%q splits=%+v", updatedPayer.SplitMode, updatedPayer.Splits)
	}
	if got := getLedger(env.sam.ID).YourBalanceMinor; got != 0 {
		t.Fatalf("sam balance after payer change = %d, want 0", got)
	}

	// 5. Proportional refund on personal expense keeps 100% with payer ($0 balance impact).
	refundResp, refundBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses/"+created.ID+"/refunds", map[string]any{
		"description":         "Returned pack",
		"refund_date":         "2026-12-21",
		"amount_minor":        1000,
		"received_by_user_id": env.sam.ID,
		"mode":                "proportional",
	}, env.sam.ID)
	if refundResp.StatusCode != http.StatusCreated {
		t.Fatalf("create refund on personal expense = %d (body=%s)", refundResp.StatusCode, string(refundBody))
	}
	if got := getLedger(env.sam.ID).YourBalanceMinor; got != 0 {
		t.Fatalf("sam balance after personal refund = %d, want 0", got)
	}

	// 6. Settle personal expense (along with a shared expense so settlement has a transfer), then edit it above the line.
	sharedResp, sharedBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"payee":           "Market",
		"expense_date":    "2026-12-22",
		"amount_minor":    2000,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{env.alex.ID, env.sam.ID},
	}, env.alex.ID)
	if sharedResp.StatusCode != http.StatusCreated {
		t.Fatalf("create shared expense = %d (body=%s)", sharedResp.StatusCode, string(sharedBody))
	}
	settleResp, settleBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/settlements", map[string]any{
		"from_user_id": env.sam.ID,
		"to_user_id":   env.alex.ID,
		"amount_minor": 1000,
		"method":       "venmo",
		"settled_date": "2026-12-23",
	}, env.sam.ID)
	if settleResp.StatusCode != http.StatusCreated {
		t.Fatalf("settle = %d (body=%s)", settleResp.StatusCode, string(settleBody))
	}

	// Settled personal expense appears with split_mode="personal".
	afterSettle := getLedger(env.sam.ID)
	var foundPersonal bool
	for _, it := range afterSettle.SettledItems {
		if it.ExpenseID == created.ID {
			foundPersonal = true
			if it.SplitMode != "personal" {
				t.Fatalf("settled personal split_mode = %q, want personal", it.SplitMode)
			}
			if it.UserNetMinor != 0 {
				t.Fatalf("settled personal user_net_minor = %d, want 0", it.UserNetMinor)
			}
		}
	}
	if !foundPersonal {
		t.Fatalf("expected settled personal expense %s in SettledItems", created.ID)
	}

	// Editing settled personal expense to equal creates an adjustment; reverting back to personal clears balance back to 0.
	editSettledResp, editSettledBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+created.ID, map[string]any{
		"split_mode":   "equal",
		"participants": []string{env.alex.ID, env.sam.ID},
	}, env.sam.ID)
	if editSettledResp.StatusCode != http.StatusOK {
		t.Fatalf("edit settled personal -> equal = %d (body=%s)", editSettledResp.StatusCode, string(editSettledBody))
	}
	if got := getLedger(env.sam.ID).YourBalanceMinor; got != 1600 {
		t.Fatalf("sam balance after switching settled personal->equal = %d, want 1600", got)
	}
	revertResp, revertBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+created.ID, map[string]any{
		"split_mode": "personal",
	}, env.sam.ID)
	if revertResp.StatusCode != http.StatusOK {
		t.Fatalf("revert settled equal -> personal = %d (body=%s)", revertResp.StatusCode, string(revertBody))
	}
	if got := getLedger(env.sam.ID).YourBalanceMinor; got != 0 {
		t.Fatalf("sam balance after reverting to personal = %d, want 0", got)
	}

	// 7. Create a personal recurring rule and confirm it.
	rrResp, rrBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/recurring", map[string]any{
		"payee":           "Solo Gym",
		"description":     "Gym membership",
		"category":        "Health",
		"amount_minor":    4500,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "personal",
		"frequency":       "monthly",
		"day_of_month":    1,
		"next_run_date":   "2026-12-01",
	}, env.alex.ID)
	if rrResp.StatusCode != http.StatusCreated {
		t.Fatalf("create personal recurring rule = %d (body=%s)", rrResp.StatusCode, string(rrBody))
	}
	var rr api.RecurringRuleDTO
	if err := json.Unmarshal(rrBody, &rr); err != nil {
		t.Fatalf("unmarshal recurring rule: %v", err)
	}
	if rr.SplitMode != "personal" {
		t.Fatalf("recurring split_mode = %q, want personal", rr.SplitMode)
	}
	confResp, confBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/recurring/"+rr.ID+"/confirm", map[string]any{
		"expected_run_date": "2026-12-01",
		"amount_minor":      4500,
		"paid_by_user_id":   env.sam.ID,
	}, env.alex.ID)
	if confResp.StatusCode != http.StatusCreated && confResp.StatusCode != http.StatusOK {
		t.Fatalf("confirm personal recurring rule = %d (body=%s)", confResp.StatusCode, string(confBody))
	}
	var confirmedWrap struct {
		Expense api.ExpenseDetailDTO `json:"expense"`
	}
	if err := json.Unmarshal(confBody, &confirmedWrap); err != nil {
		t.Fatalf("unmarshal confirmed expense: %v", err)
	}
	if confirmedWrap.Expense.SplitMode != "personal" {
		t.Fatalf("confirmed expense split_mode = %q, want personal (body=%s)", confirmedWrap.Expense.SplitMode, string(confBody))
	}
	if confirmedWrap.Expense.PaidByUserID != env.sam.ID || len(confirmedWrap.Expense.Splits) != 1 || confirmedWrap.Expense.Splits[0].UserID != env.sam.ID || confirmedWrap.Expense.Splits[0].OwedMinor != 4500 {
		t.Fatalf("confirmed personal recurring payer override splits mismatch: paidBy=%q splits=%+v", confirmedWrap.Expense.PaidByUserID, confirmedWrap.Expense.Splits)
	}
	if got := getLedger(env.alex.ID).YourBalanceMinor; got != 0 {
		t.Fatalf("alex balance after confirming personal recurring with payer override = %d, want 0", got)
	}

	// 8. Import draft row: reject non-empty split_config for personal, accept empty, and commit with $0 balance impact.
	ctx := context.Background()
	now := db.NowRFC3339()
	draft, err := env.q.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
		ID:            "draft_personal_1",
		OwnerUserID:   env.alex.ID,
		TargetGroupID: env.group.ID,
		Source:        "generic",
		ParserMode:    "local_csv",
		FilenameHint:  "personal.csv",
		WarningsJson:  "[]",
		CreatedAt:     now,
		UpdatedAt:     now,
	})
	if err != nil {
		t.Fatalf("create import draft: %v", err)
	}
	impRow, err := env.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:              "draft_row_personal_1",
		DraftID:         draft.ID,
		RowIndex:        0,
		RowDate:         "2026-12-24",
		Payee:           "Bookshop",
		Description:     "Novel",
		AmountMinor:     1800,
		Category:        "Shopping",
		TagsJson:        "[]",
		MetadataJson:    "{}",
		PaidByUserID:    env.alex.ID,
		SplitMode:       "default",
		SplitConfigJson: "{}",
		Fingerprint:     "fp_personal_import_1",
		Selected:        1,
	})
	if err != nil {
		t.Fatalf("create import draft row: %v", err)
	}
	badImpResp, badImpBody := env.do(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+impRow.ID, map[string]any{
		"split_mode":   "personal",
		"split_config": map[string]any{"shares": map[string]float64{env.alex.ID: 1, env.sam.ID: 1}},
	}, env.alex.ID)
	if badImpResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("patch import row personal with split_config = %d, want 422 (body=%s)", badImpResp.StatusCode, string(badImpBody))
	}
	okImpResp, okImpBody := env.do(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+impRow.ID, map[string]any{
		"split_mode": "personal",
	}, env.alex.ID)
	if okImpResp.StatusCode != http.StatusOK {
		t.Fatalf("patch import row personal = %d (body=%s)", okImpResp.StatusCode, string(okImpBody))
	}
	commitResp, commitBody := env.do(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", map[string]any{}, env.alex.ID)
	if commitResp.StatusCode != http.StatusOK && commitResp.StatusCode != http.StatusCreated {
		t.Fatalf("commit personal import draft = %d (body=%s)", commitResp.StatusCode, string(commitBody))
	}
	if got := getLedger(env.alex.ID).YourBalanceMinor; got != 0 {
		t.Fatalf("alex balance after committing personal import = %d, want 0", got)
	}

	// 9. Export JSON preserves split_mode="personal".
	expResp, expBody := env.do(t, http.MethodGet, "/api/groups/"+env.group.ID+"/export?format=json", nil, env.alex.ID)
	if expResp.StatusCode != http.StatusOK {
		t.Fatalf("export json = %d (body=%s)", expResp.StatusCode, string(expBody))
	}
	var exported struct {
		Expenses []struct {
			SplitMode string `json:"split_mode"`
		} `json:"expenses"`
	}
	if err := json.Unmarshal(expBody, &exported); err != nil {
		t.Fatalf("unmarshal export: %v", err)
	}
	var foundExportPersonal int
	for _, e := range exported.Expenses {
		if e.SplitMode == "personal" {
			foundExportPersonal++
		}
	}
	if foundExportPersonal < 3 {
		t.Fatalf("expected at least 3 personal expenses in export, got %d", foundExportPersonal)
	}
}

func TestPersonalExpenseItemsTaxTip(t *testing.T) {
	env := newPushInviteEnv(t, false)
	base := "/api/groups/" + env.group.ID + "/expenses"

	getLedger := func(userID string) api.LedgerResponse {
		t.Helper()
		resp, body := env.do(t, http.MethodGet, "/api/groups/"+env.group.ID+"/ledger?include_settled=true", nil, userID)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET ledger = %d (body=%s)", resp.StatusCode, string(body))
		}
		var out api.LedgerResponse
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("unmarshal ledger: %v", err)
		}
		return out
	}

	// 1. Reject create with mismatched total.
	mismatchResp, mismatchBody := env.do(t, http.MethodPost, base, map[string]any{
		"payee":           "24 Hours of Lemons",
		"expense_date":    "2026-09-25",
		"amount_minor":    4305,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "personal",
		"items": []map[string]any{
			{"name": "Spectator Ticket", "amount_minor": 4000, "quantity": 1},
		},
		"tax_minor": 200,
	}, env.alex.ID)
	if mismatchResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("mismatch create = %d, want 422 (body=%s)", mismatchResp.StatusCode, string(mismatchBody))
	}

	// 2. Create personal expense with unassigned items, tax, and tip matching amount_minor.
	createResp, createBody := env.do(t, http.MethodPost, base, map[string]any{
		"payee":           "24 Hours of Lemons",
		"expense_date":    "2026-09-25",
		"amount_minor":    4505,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "personal",
		"items": []map[string]any{
			{"name": "Spectator Ticket", "amount_minor": 4000, "quantity": 1},
			{"name": "Fees", "amount_minor": 305, "quantity": 1},
		},
		"tax_minor": 100,
		"tip_minor": 100,
	}, env.alex.ID)
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create personal with items = %d, want 201 (body=%s)", createResp.StatusCode, string(createBody))
	}
	var created api.ExpenseDetailDTO
	if err := json.Unmarshal(createBody, &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}
	if created.SplitMode != "personal" || len(created.Items) != 2 || created.TaxMinor != 100 || created.TipMinor != 100 {
		t.Fatalf("unexpected created personal expense: mode=%q items=%d tax=%d tip=%d", created.SplitMode, len(created.Items), created.TaxMinor, created.TipMinor)
	}
	if len(created.Splits) != 1 || created.Splits[0].UserID != env.alex.ID || created.Splits[0].OwedMinor != 4505 {
		t.Fatalf("unexpected splits: %+v", created.Splits)
	}
	if got := getLedger(env.alex.ID).YourBalanceMinor; got != 0 {
		t.Fatalf("alex balance = %d, want 0", got)
	}
	if got := getLedger(env.sam.ID).YourBalanceMinor; got != 0 {
		t.Fatalf("sam balance = %d, want 0", got)
	}

	// 3. No-op PATCH with identical items (preserving IDs) succeeds cleanly and preserves items/tax/tip/splits.
	noopResp, noopBody := env.do(t, http.MethodPatch, base+"/"+created.ID, map[string]any{
		"items": []map[string]any{
			{"id": created.Items[0].ID, "name": "Spectator Ticket", "amount_minor": 4000, "quantity": 1},
			{"id": created.Items[1].ID, "name": "Fees", "amount_minor": 305, "quantity": 1},
		},
	}, env.alex.ID)
	if noopResp.StatusCode != http.StatusOK {
		t.Fatalf("noop patch = %d, want 200 (body=%s)", noopResp.StatusCode, string(noopBody))
	}
	var noopDTO api.ExpenseDetailDTO
	if err := json.Unmarshal(noopBody, &noopDTO); err != nil {
		t.Fatalf("unmarshal noopDTO: %v", err)
	}
	if len(noopDTO.Items) != 2 || noopDTO.Items[0].ID != created.Items[0].ID || noopDTO.Items[1].ID != created.Items[1].ID {
		t.Fatalf("noop patch did not preserve item IDs: got=%+v want=%+v", noopDTO.Items, created.Items)
	}
	if noopDTO.TaxMinor != 100 || noopDTO.TipMinor != 100 {
		t.Fatalf("noop patch tax/tip = %d/%d, want 100/100", noopDTO.TaxMinor, noopDTO.TipMinor)
	}
	if len(noopDTO.Splits) != 1 || noopDTO.Splits[0].UserID != env.alex.ID || noopDTO.Splits[0].OwedMinor != 4505 {
		t.Fatalf("noop patch splits = %+v, want {alex: 4505}", noopDTO.Splits)
	}

	// 4. Updating amount_minor without updating items fails total validation.
	badAmtResp, badAmtBody := env.do(t, http.MethodPatch, base+"/"+created.ID, map[string]any{
		"amount_minor": 5000,
	}, env.alex.ID)
	if badAmtResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("bad amount patch = %d, want 422 (body=%s)", badAmtResp.StatusCode, string(badAmtBody))
	}
	if !strings.Contains(string(badAmtBody), "must match") {
		t.Fatalf("bad amount patch body = %s, want substring %q", string(badAmtBody), "must match")
	}

	// 4b. Patching tax_minor/tip_minor only on personal expense with stored items: reject mismatch, accept valid rebalance.
	badTaxResp, badTaxBody := env.do(t, http.MethodPatch, base+"/"+created.ID, map[string]any{
		"tax_minor": 50,
	}, env.alex.ID)
	if badTaxResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("bad tax patch = %d, want 422 (body=%s)", badTaxResp.StatusCode, string(badTaxBody))
	}
	if !strings.Contains(string(badTaxBody), "must match") {
		t.Fatalf("bad tax patch body = %s, want substring %q", string(badTaxBody), "must match")
	}
	rebalResp, rebalBody := env.do(t, http.MethodPatch, base+"/"+created.ID, map[string]any{
		"tax_minor": 200,
		"tip_minor": 0,
	}, env.alex.ID)
	if rebalResp.StatusCode != http.StatusOK {
		t.Fatalf("rebalance tax/tip patch = %d, want 200 (body=%s)", rebalResp.StatusCode, string(rebalBody))
	}
	var rebalanced api.ExpenseDetailDTO
	if err := json.Unmarshal(rebalBody, &rebalanced); err != nil {
		t.Fatalf("unmarshal rebalanced: %v", err)
	}
	if rebalanced.TaxMinor != 200 || rebalanced.TipMinor != 0 || rebalanced.AmountMinor != 4505 {
		t.Fatalf("unexpected rebalanced expense: tax=%d tip=%d amount=%d", rebalanced.TaxMinor, rebalanced.TipMinor, rebalanced.AmountMinor)
	}

	// 4c. Reject negative tax_minor/tip_minor and zero quantity via HTTP on personal create and patch.
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   map[string]any
	}{
		{"create negative tax", http.MethodPost, base, map[string]any{"payee": "Bad", "expense_date": "2026-09-25", "amount_minor": 1000, "paid_by_user_id": env.alex.ID, "split_mode": "personal", "tax_minor": -10}},
		{"create negative tip", http.MethodPost, base, map[string]any{"payee": "Bad", "expense_date": "2026-09-25", "amount_minor": 1000, "paid_by_user_id": env.alex.ID, "split_mode": "personal", "tip_minor": -10}},
		{"create zero quantity", http.MethodPost, base, map[string]any{"payee": "Bad", "expense_date": "2026-09-25", "amount_minor": 1000, "paid_by_user_id": env.alex.ID, "split_mode": "personal", "items": []map[string]any{{"name": "X", "amount_minor": 1000, "quantity": 0}}}},
		{"patch negative tax", http.MethodPatch, base + "/" + created.ID, map[string]any{"tax_minor": -10}},
		{"patch negative tip", http.MethodPatch, base + "/" + created.ID, map[string]any{"tip_minor": -10}},
		{"patch zero quantity", http.MethodPatch, base + "/" + created.ID, map[string]any{"items": []map[string]any{{"name": "X", "amount_minor": 4305, "quantity": 0}}}},
	} {
		t.Run("reject "+tc.name, func(t *testing.T) {
			resp, body := env.do(t, tc.method, tc.path, tc.body, env.alex.ID)
			if resp.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("%s status = %d, want 422 (body=%s)", tc.name, resp.StatusCode, string(body))
			}
		})
	}

	// 5. Tax/tip without items is accepted on personal expenses.
	taxOnlyResp, taxOnlyBody := env.do(t, http.MethodPost, base, map[string]any{
		"payee":           "Solo Cafe",
		"expense_date":    "2026-09-26",
		"amount_minor":    1500,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "personal",
		"tax_minor":       120,
		"tip_minor":       200,
	}, env.alex.ID)
	if taxOnlyResp.StatusCode != http.StatusCreated {
		t.Fatalf("tax/tip-only personal = %d, want 201 (body=%s)", taxOnlyResp.StatusCode, string(taxOnlyBody))
	}
	var taxOnly api.ExpenseDetailDTO
	if err := json.Unmarshal(taxOnlyBody, &taxOnly); err != nil {
		t.Fatalf("unmarshal taxOnly: %v", err)
	}
	if taxOnly.TaxMinor != 120 || taxOnly.TipMinor != 200 || len(taxOnly.Items) != 0 {
		t.Fatalf("unexpected taxOnly expense: %+v", taxOnly)
	}

	// 6. Attach items to an existing itemless personal expense via PATCH.
	attachResp, attachBody := env.do(t, http.MethodPatch, base+"/"+taxOnly.ID, map[string]any{
		"items": []map[string]any{
			{"name": "Latte", "amount_minor": 1180, "quantity": 1},
		},
	}, env.alex.ID)
	if attachResp.StatusCode != http.StatusOK {
		t.Fatalf("attach items to personal = %d, want 200 (body=%s)", attachResp.StatusCode, string(attachBody))
	}
	var attached api.ExpenseDetailDTO
	if err := json.Unmarshal(attachBody, &attached); err != nil {
		t.Fatalf("unmarshal attached: %v", err)
	}
	if len(attached.Items) != 1 || attached.Items[0].Name != "Latte" || len(attached.Items[0].AssignedUserIDs) != 0 {
		t.Fatalf("unexpected attached items: %+v", attached.Items)
	}

	// 7. Switching personal (with unassigned items) -> itemized without items fails (no assignees).
	toItemizedResp, toItemizedBody := env.do(t, http.MethodPatch, base+"/"+attached.ID, map[string]any{
		"split_mode": "itemized",
	}, env.alex.ID)
	if toItemizedResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("personal->itemized without assignees = %d, want 422 (body=%s)", toItemizedResp.StatusCode, string(toItemizedBody))
	}

	// 8. Clear items on personal expense via PATCH items: [].
	clearResp, clearBody := env.do(t, http.MethodPatch, base+"/"+attached.ID, map[string]any{
		"items": []map[string]any{},
	}, env.alex.ID)
	if clearResp.StatusCode != http.StatusOK {
		t.Fatalf("clear items on personal = %d, want 200 (body=%s)", clearResp.StatusCode, string(clearBody))
	}
	var cleared api.ExpenseDetailDTO
	if err := json.Unmarshal(clearBody, &cleared); err != nil {
		t.Fatalf("unmarshal cleared: %v", err)
	}
	if len(cleared.Items) != 0 {
		t.Fatalf("expected 0 items after clear, got %d", len(cleared.Items))
	}

	// 9. Switching itemized (with assigned items) -> personal preserves stored items when omitted, or clears with items: [].
	itemizedResp, itemizedBody := env.do(t, http.MethodPost, base, map[string]any{
		"payee":           "Shared Gear",
		"expense_date":    "2026-09-27",
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Gloves", "amount_minor": 3000, "quantity": 1, "assigned_user_ids": []string{env.alex.ID, env.sam.ID}},
		},
	}, env.alex.ID)
	if itemizedResp.StatusCode != http.StatusCreated {
		t.Fatalf("create itemized = %d (body=%s)", itemizedResp.StatusCode, string(itemizedBody))
	}
	var itemized api.ExpenseDetailDTO
	if err := json.Unmarshal(itemizedBody, &itemized); err != nil {
		t.Fatalf("unmarshal itemized: %v", err)
	}
	switchResp, switchBody := env.do(t, http.MethodPatch, base+"/"+itemized.ID, map[string]any{
		"split_mode": "personal",
	}, env.alex.ID)
	if switchResp.StatusCode != http.StatusOK {
		t.Fatalf("itemized->personal omitting items = %d (body=%s)", switchResp.StatusCode, string(switchBody))
	}
	var switched api.ExpenseDetailDTO
	if err := json.Unmarshal(switchBody, &switched); err != nil {
		t.Fatalf("unmarshal switched: %v", err)
	}
	if switched.SplitMode != "personal" || len(switched.Items) != 1 {
		t.Fatalf("expected personal mode preserving 1 item, got mode=%q items=%d", switched.SplitMode, len(switched.Items))
	}
	if len(switched.Items[0].AssignedUserIDs) != 2 {
		t.Fatalf("expected preserved assigned_user_ids on omitted-items switch, got %+v", switched.Items[0].AssignedUserIDs)
	}
	if len(switched.Splits) != 1 || switched.Splits[0].UserID != env.alex.ID || switched.Splits[0].OwedMinor != 3000 {
		t.Fatalf("unexpected splits after itemized->personal: %+v", switched.Splits)
	}
	if got := getLedger(env.alex.ID).YourBalanceMinor; got != 0 {
		t.Fatalf("alex balance after itemized->personal = %d, want 0", got)
	}

	// Switching itemized -> personal with items: [] clears stored items.
	itemized2Resp, itemized2Body := env.do(t, http.MethodPost, base, map[string]any{
		"payee":           "Shared Gear 2",
		"expense_date":    "2026-09-27",
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Helmet", "amount_minor": 5000, "quantity": 1, "assigned_user_ids": []string{env.alex.ID, env.sam.ID}},
		},
	}, env.alex.ID)
	if itemized2Resp.StatusCode != http.StatusCreated {
		t.Fatalf("create itemized2 = %d (body=%s)", itemized2Resp.StatusCode, string(itemized2Body))
	}
	var itemized2 api.ExpenseDetailDTO
	if err := json.Unmarshal(itemized2Body, &itemized2); err != nil {
		t.Fatalf("unmarshal itemized2: %v", err)
	}
	swClearResp, swClearBody := env.do(t, http.MethodPatch, base+"/"+itemized2.ID, map[string]any{
		"split_mode": "personal",
		"items":      []map[string]any{},
	}, env.alex.ID)
	if swClearResp.StatusCode != http.StatusOK {
		t.Fatalf("itemized->personal items:[] = %d (body=%s)", swClearResp.StatusCode, string(swClearBody))
	}
	var swCleared api.ExpenseDetailDTO
	if err := json.Unmarshal(swClearBody, &swCleared); err != nil {
		t.Fatalf("unmarshal swCleared: %v", err)
	}
	if swCleared.SplitMode != "personal" || len(swCleared.Items) != 0 {
		t.Fatalf("expected personal mode with 0 items, got mode=%q items=%d", swCleared.SplitMode, len(swCleared.Items))
	}
	if len(swCleared.Splits) != 1 || swCleared.Splits[0].UserID != env.alex.ID || swCleared.Splits[0].OwedMinor != 5000 {
		t.Fatalf("unexpected splits after itemized->personal clear: %+v", swCleared.Splits)
	}

	// 10. Items-mode refund on a personal expense with stored items includes proportional tax/tip and keeps 100% with payer ($0 balance impact).
	itemRefundResp, itemRefundBody := env.do(t, http.MethodPost, base+"/"+created.ID+"/refunds", map[string]any{
		"description":         "Refunded fees",
		"refund_date":         "2026-09-28",
		"received_by_user_id": env.alex.ID,
		"mode":                "items",
		"items": []map[string]any{
			{"expense_item_id": created.Items[1].ID, "quantity": 1},
		},
	}, env.alex.ID)
	if itemRefundResp.StatusCode != http.StatusCreated {
		t.Fatalf("items refund on personal = %d (body=%s)", itemRefundResp.StatusCode, string(itemRefundBody))
	}
	var refundResp api.RefundDTO
	if err := json.Unmarshal(itemRefundBody, &refundResp); err != nil {
		t.Fatalf("unmarshal refundResp: %v", err)
	}
	// 305 + roundHalfUp(200 * 305 / 4305) = 305 + 14 = 319.
	if refundResp.Mode != "items" || refundResp.AmountMinor != 319 {
		t.Fatalf("unexpected refund DTO: mode=%q amount_minor=%d (want items/319)", refundResp.Mode, refundResp.AmountMinor)
	}
	if len(refundResp.CreditedByUser) != 1 || refundResp.CreditedByUser[env.alex.ID] != 319 {
		t.Fatalf("unexpected refund credited_by_user: %+v (want {%s: 319})", refundResp.CreditedByUser, env.alex.ID)
	}
	if got := getLedger(env.alex.ID).YourBalanceMinor; got != 0 {
		t.Fatalf("alex balance after personal item refund = %d, want 0", got)
	}
	if got := getLedger(env.sam.ID).YourBalanceMinor; got != 0 {
		t.Fatalf("sam balance after personal item refund = %d, want 0", got)
	}
}
