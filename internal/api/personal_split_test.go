package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestPersonalSplitModeLifecycle(t *testing.T) {
	env := newPushInviteEnv(t, false)

	// 1. Reject conflicting split config on personal create.
	badCases := []struct {
		name string
		body map[string]any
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
			name: "items supplied",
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
	}
	for _, tc := range badCases {
		t.Run("reject "+tc.name, func(t *testing.T) {
			resp, body := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", tc.body, env.alex.ID)
			if resp.StatusCode != http.StatusUnprocessableEntity && resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400/422 (body=%s)", resp.StatusCode, string(body))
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

	// Reject explicit items on patch to personal.
	badPatchResp, badPatchBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+created.ID, map[string]any{
		"split_mode": "personal",
		"items": []map[string]any{
			{"name": "Strings", "amount_minor": 3200, "quantity": 1, "assigned_user_ids": []string{env.alex.ID}},
		},
	}, env.alex.ID)
	if badPatchResp.StatusCode != http.StatusUnprocessableEntity && badPatchResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("patch personal with items = %d, want 400/422 (body=%s)", badPatchResp.StatusCode, string(badPatchBody))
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
