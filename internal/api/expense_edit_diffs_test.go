package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestExpenseEditNoOpAndFieldAuditStates(t *testing.T) {
	env := newPushInviteEnv(t, true)
	ctx := context.Background()

	// Subscribe Sam so real edits send a push notification and no-op edits can prove 0 pushes.
	subResp, subBody := env.do(t, http.MethodPost, "/api/push/subscribe", map[string]any{
		"endpoint": "https://push.example.com/sub/sam-edit-diff",
		"keys": map[string]string{
			"p256dh": "BLhN5v1",
			"auth":   "tBHItJI",
		},
	}, env.sam.ID)
	if subResp.StatusCode != http.StatusOK && subResp.StatusCode != http.StatusCreated {
		t.Fatalf("subscribe sam = %d, body=%s", subResp.StatusCode, string(subBody))
	}

	// Seed two valid local:// attachments owned by the test group.
	now := db.NowRFC3339()
	receipt1URI := "local://receipt-one.png"
	receipt2URI := "local://receipt-two.jpg"
	for _, att := range []struct {
		id, uri, ctype string
	}{
		{id: "att_r1", uri: receipt1URI, ctype: "image/png"},
		{id: "att_r2", uri: receipt2URI, ctype: "image/jpeg"},
	} {
		if _, err := env.q.CreateAttachment(ctx, sqlc.CreateAttachmentParams{
			ID:          att.id,
			GroupID:     env.group.ID,
			Uri:         att.uri,
			ContentType: att.ctype,
			SizeBytes:   1234,
			UploadedBy:  env.alex.ID,
			CreatedAt:   now,
		}); err != nil {
			t.Fatalf("create attachment %s: %v", att.id, err)
		}
	}

	// Create an expense with tags, metadata, and category.
	createResp, createBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"payee":           "Sonic",
		"description":     "Sonic Fiber Internet",
		"expense_date":    "2026-12-20",
		"amount_minor":    8420,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{env.alex.ID, env.sam.ID},
		"category":        "Other",
		"tags":            []string{"fiber", "home"},
		"metadata":        map[string]string{"order_id": "99"},
	}, env.alex.ID)
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create expense = %d, want 201 (body=%s)", createResp.StatusCode, string(createBody))
	}
	var created api.ExpenseDetailDTO
	if err := json.Unmarshal(createBody, &created); err != nil {
		t.Fatalf("unmarshal created expense: %v", err)
	}

	getActivity := func() []api.ActivityLogDTO {
		t.Helper()
		resp, body := env.do(t, http.MethodGet, "/api/groups/"+env.group.ID+"/activity", nil, env.alex.ID)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /activity = %d, body=%s", resp.StatusCode, string(body))
		}
		var out struct {
			Activities []api.ActivityLogDTO `json:"activities"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("unmarshal activity: %v", err)
		}
		return out.Activities
	}

	initialLogs := getActivity()
	if len(initialLogs) != 1 {
		t.Fatalf("expected 1 activity log after create, got %d", len(initialLogs))
	}
	env.flushPush(t)
	env.sender.reset()

	// Backdate updated_at so any unintended write produces a visibly newer timestamp without sleeping.
	const backdatedTS = "2020-01-01T00:00:00.000000000Z"
	if _, err := env.sqlDB.ExecContext(ctx, `UPDATE expenses SET updated_at = ? WHERE id = ?`, backdatedTS, created.ID); err != nil {
		t.Fatalf("backdate updated_at: %v", err)
	}
	created.UpdatedAt = backdatedTS

	// 1. No-op PATCH with identical values (including reordered/different-case tags and explicit currency).
	noopResp, noopBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+created.ID, map[string]any{
		"payee":           "Sonic",
		"description":     "Sonic Fiber Internet",
		"expense_date":    "2026-12-20",
		"currency":        "USD",
		"amount_minor":    8420,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{env.sam.ID, env.alex.ID},
		"category":        "Other",
		"tags":            []string{"HOME", " fiber "},
		"metadata":        map[string]string{"order_id": "99"},
	}, env.alex.ID)
	if noopResp.StatusCode != http.StatusOK {
		t.Fatalf("no-op PATCH = %d, want 200 (body=%s)", noopResp.StatusCode, string(noopBody))
	}
	var afterNoop api.ExpenseDetailDTO
	if err := json.Unmarshal(noopBody, &afterNoop); err != nil {
		t.Fatalf("unmarshal no-op expense: %v", err)
	}
	if afterNoop.UpdatedAt != created.UpdatedAt {
		t.Fatalf("no-op PATCH mutated updated_at: got %q, want %q", afterNoop.UpdatedAt, created.UpdatedAt)
	}
	if logs := getActivity(); len(logs) != len(initialLogs) {
		t.Fatalf("no-op PATCH created activity logs: got %d, want %d", len(logs), len(initialLogs))
	}
	env.flushPush(t)
	if events := env.sender.events(); len(events) != 0 {
		t.Fatalf("no-op PATCH sent %d push notifications, want 0", len(events))
	}

	// 2. Single-field category edit logs edited event with accurate before_json / after_json and pushes.
	catResp, catBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+created.ID, map[string]any{
		"category": "Utilities",
	}, env.alex.ID)
	if catResp.StatusCode != http.StatusOK {
		t.Fatalf("category PATCH = %d, want 200 (body=%s)", catResp.StatusCode, string(catBody))
	}
	logs := getActivity()
	if len(logs) != 2 {
		t.Fatalf("expected 2 logs after category edit, got %d", len(logs))
	}
	if logs[0].Action != "edited" {
		t.Fatalf("expected latest action 'edited', got %q", logs[0].Action)
	}
	var catBefore, catAfter map[string]any
	if err := json.Unmarshal([]byte(logs[0].BeforeJSON), &catBefore); err != nil {
		t.Fatalf("unmarshal category before_json: %v", err)
	}
	if err := json.Unmarshal([]byte(logs[0].AfterJSON), &catAfter); err != nil {
		t.Fatalf("unmarshal category after_json: %v", err)
	}
	if catBefore["category"] != "Other" || catAfter["category"] != "Utilities" {
		t.Fatalf("unexpected category diff: before=%v after=%v", catBefore["category"], catAfter["category"])
	}
	env.flushPush(t)
	if len(env.sender.events()) != 1 {
		t.Fatalf("expected 1 push after category edit, got %d", len(env.sender.events()))
	}

	// 3. Single-field tags edit captures updated tags in before_json / after_json.
	env.sender.reset()
	tagsResp, tagsBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+created.ID, map[string]any{
		"tags": []string{"fiber", "internet"},
	}, env.alex.ID)
	if tagsResp.StatusCode != http.StatusOK {
		t.Fatalf("tags PATCH = %d, want 200 (body=%s)", tagsResp.StatusCode, string(tagsBody))
	}
	logs = getActivity()
	if len(logs) != 3 {
		t.Fatalf("expected 3 logs after tags edit, got %d", len(logs))
	}
	var tagsBefore, tagsAfter struct {
		Tags []string `json:"tags"`
	}
	if err := json.Unmarshal([]byte(logs[0].BeforeJSON), &tagsBefore); err != nil {
		t.Fatalf("unmarshal tags before_json: %v", err)
	}
	if err := json.Unmarshal([]byte(logs[0].AfterJSON), &tagsAfter); err != nil {
		t.Fatalf("unmarshal tags after_json: %v", err)
	}
	slices.Sort(tagsBefore.Tags)
	slices.Sort(tagsAfter.Tags)
	if !slices.Equal(tagsBefore.Tags, []string{"fiber", "home"}) || !slices.Equal(tagsAfter.Tags, []string{"fiber", "internet"}) {
		t.Fatalf("unexpected tags diff: before=%v after=%v", tagsBefore.Tags, tagsAfter.Tags)
	}

	// 4. Icon and receipt attach / replace / remove are tracked in before_json / after_json.
	for _, tc := range []struct {
		name        string
		patch       map[string]any
		wantBefIcon string
		wantAftIcon string
		wantBefURI  string
		wantAftURI  string
	}{
		{
			name:        "attach receipt and set icon",
			patch:       map[string]any{"icon": "🌐", "receipt_uri": receipt1URI},
			wantBefIcon: created.Icon,
			wantAftIcon: "🌐",
			wantBefURI:  "",
			wantAftURI:  receipt1URI,
		},
		{
			name:        "replace receipt",
			patch:       map[string]any{"receipt_uri": receipt2URI},
			wantBefIcon: "🌐",
			wantAftIcon: "🌐",
			wantBefURI:  receipt1URI,
			wantAftURI:  receipt2URI,
		},
		{
			name:        "remove receipt and clear icon",
			patch:       map[string]any{"icon": "", "receipt_uri": ""},
			wantBefIcon: "🌐",
			wantAftIcon: "",
			wantBefURI:  receipt2URI,
			wantAftURI:  "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, body := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+created.ID, tc.patch, env.alex.ID)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("PATCH %s = %d, want 200 (body=%s)", tc.name, resp.StatusCode, string(body))
			}
			latest := getActivity()[0]
			var bef, aft struct {
				Icon       string `json:"icon"`
				ReceiptURI string `json:"receipt_uri"`
			}
			if err := json.Unmarshal([]byte(latest.BeforeJSON), &bef); err != nil {
				t.Fatalf("unmarshal before_json: %v", err)
			}
			if err := json.Unmarshal([]byte(latest.AfterJSON), &aft); err != nil {
				t.Fatalf("unmarshal after_json: %v", err)
			}
			if bef.Icon != tc.wantBefIcon || aft.Icon != tc.wantAftIcon {
				t.Fatalf("icon mismatch: got %q -> %q, want %q -> %q", bef.Icon, aft.Icon, tc.wantBefIcon, tc.wantAftIcon)
			}
			if bef.ReceiptURI != tc.wantBefURI || aft.ReceiptURI != tc.wantAftURI {
				t.Fatalf("receipt_uri mismatch: got %q -> %q, want %q -> %q", bef.ReceiptURI, aft.ReceiptURI, tc.wantBefURI, tc.wantAftURI)
			}
		})
	}
}

func TestExpenseEditNoOpItemized(t *testing.T) {
	env := newPushInviteEnv(t, false)

	createResp, createBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"payee":           "Market",
		"description":     "Groceries",
		"expense_date":    "2026-12-21",
		"amount_minor":    0,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "itemized",
		"tax_minor":       100,
		"tip_minor":       0,
		"items": []map[string]any{
			{
				"name":              "Apples",
				"amount_minor":      500,
				"quantity":          2,
				"assigned_user_ids": []string{env.alex.ID, env.sam.ID},
			},
		},
	}, env.alex.ID)
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create itemized = %d, body=%s", createResp.StatusCode, string(createBody))
	}
	var created api.ExpenseDetailDTO
	if err := json.Unmarshal(createBody, &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}
	if len(created.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(created.Items))
	}

	// Backdate updated_at so any unintended write produces a visibly newer timestamp without sleeping.
	const backdatedTS = "2020-01-01T00:00:00.000000000Z"
	if _, err := env.sqlDB.ExecContext(context.Background(), `UPDATE expenses SET updated_at = ? WHERE id = ?`, backdatedTS, created.ID); err != nil {
		t.Fatalf("backdate updated_at: %v", err)
	}
	created.UpdatedAt = backdatedTS

	// Re-send exact same item with reversed assigned_user_ids order -> no-op.
	patchResp, patchBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+created.ID, map[string]any{
		"split_mode": "itemized",
		"tax_minor":  100,
		"tip_minor":  0,
		"items": []map[string]any{
			{
				"id":                created.Items[0].ID,
				"name":              "Apples",
				"amount_minor":      500,
				"quantity":          2,
				"assigned_user_ids": []string{env.sam.ID, env.alex.ID},
			},
		},
	}, env.alex.ID)
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("no-op itemized PATCH = %d, body=%s", patchResp.StatusCode, string(patchBody))
	}
	var after api.ExpenseDetailDTO
	if err := json.Unmarshal(patchBody, &after); err != nil {
		t.Fatalf("unmarshal after: %v", err)
	}
	if after.UpdatedAt != created.UpdatedAt {
		t.Fatalf("no-op itemized PATCH changed updated_at: %q -> %q", created.UpdatedAt, after.UpdatedAt)
	}

	actResp, actBody := env.do(t, http.MethodGet, "/api/groups/"+env.group.ID+"/activity", nil, env.alex.ID)
	if actResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /activity = %d, body=%s", actResp.StatusCode, string(actBody))
	}
	var out struct {
		Activities []api.ActivityLogDTO `json:"activities"`
	}
	if err := json.Unmarshal(actBody, &out); err != nil {
		t.Fatalf("unmarshal activity: %v", err)
	}
	if len(out.Activities) != 1 {
		t.Fatalf("expected 1 activity log after no-op itemized PATCH, got %d", len(out.Activities))
	}
}

func TestExpenseEditAuditItemsTaxTip(t *testing.T) {
	env := newPushInviteEnv(t, false)

	getActivity := func() []api.ActivityLogDTO {
		t.Helper()
		resp, body := env.do(t, http.MethodGet, "/api/groups/"+env.group.ID+"/activity", nil, env.alex.ID)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /activity = %d, body=%s", resp.StatusCode, string(body))
		}
		var out struct {
			Activities []api.ActivityLogDTO `json:"activities"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("unmarshal activity: %v", err)
		}
		return out.Activities
	}

	type auditItem struct {
		ID              string   `json:"id"`
		Name            string   `json:"name"`
		AmountMinor     int64    `json:"amount_minor"`
		Quantity        int      `json:"quantity"`
		AssignedUserIDs []string `json:"assigned_user_ids"`
		Category        string   `json:"category"`
	}
	type auditPayload struct {
		TaxMinor int64       `json:"tax_minor"`
		TipMinor int64       `json:"tip_minor"`
		Items    []auditItem `json:"items"`
	}
	decodeAudit := func(raw string) (auditPayload, map[string]any) {
		t.Helper()
		var p auditPayload
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatalf("unmarshal audit payload: %v (raw=%s)", err, raw)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatalf("unmarshal audit map: %v (raw=%s)", err, raw)
		}
		return p, m
	}

	// 1. Non-itemized equal expense -> attach items + tax + tip.
	createResp, createBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"payee":           "Corner Store",
		"description":     "Snacks",
		"expense_date":    "2026-12-22",
		"amount_minor":    1200,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{env.alex.ID, env.sam.ID},
		"category":        "Groceries",
	}, env.alex.ID)
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create equal = %d, body=%s", createResp.StatusCode, string(createBody))
	}
	var eqExp api.ExpenseDetailDTO
	if err := json.Unmarshal(createBody, &eqExp); err != nil {
		t.Fatalf("unmarshal eqExp: %v", err)
	}

	attachResp, attachBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+eqExp.ID, map[string]any{
		"tax_minor": 100,
		"tip_minor": 100,
		"items": []map[string]any{
			{
				"name":              "Chips",
				"amount_minor":      600,
				"quantity":          1,
				"assigned_user_ids": []string{env.sam.ID, env.alex.ID},
			},
			{
				"name":              "Soda",
				"amount_minor":      400,
				"quantity":          2,
				"assigned_user_ids": []string{env.alex.ID},
			},
		},
	}, env.alex.ID)
	if attachResp.StatusCode != http.StatusOK {
		t.Fatalf("attach items PATCH = %d, body=%s", attachResp.StatusCode, string(attachBody))
	}
	var afterAttach api.ExpenseDetailDTO
	if err := json.Unmarshal(attachBody, &afterAttach); err != nil {
		t.Fatalf("unmarshal afterAttach: %v", err)
	}

	latest := getActivity()[0]
	if latest.Action != "edited" {
		t.Fatalf("expected action edited, got %q", latest.Action)
	}
	bef, befMap := decodeAudit(latest.BeforeJSON)
	aft, aftMap := decodeAudit(latest.AfterJSON)
	if _, has := befMap["items"]; has {
		t.Fatalf("expected before_json to omit items on itemless expense, got %s", latest.BeforeJSON)
	}
	if _, has := befMap["tax_minor"]; has {
		t.Fatalf("expected before_json to omit zero tax_minor, got %s", latest.BeforeJSON)
	}
	if _, has := befMap["tip_minor"]; has {
		t.Fatalf("expected before_json to omit zero tip_minor, got %s", latest.BeforeJSON)
	}
	if len(bef.Items) != 0 || len(aft.Items) != 2 || len(afterAttach.Items) != 2 {
		t.Fatalf("expected items 0 -> 2, got %d -> %d (response=%d)", len(bef.Items), len(aft.Items), len(afterAttach.Items))
	}
	if aft.TaxMinor != 100 || aft.TipMinor != 100 {
		t.Fatalf("expected tax=100 tip=100 after attach, got tax=%d tip=%d", aft.TaxMinor, aft.TipMinor)
	}
	wantSortedBoth := []string{env.alex.ID, env.sam.ID}
	slices.Sort(wantSortedBoth)
	wantAttach := []auditItem{
		{ID: afterAttach.Items[0].ID, Name: "Chips", AmountMinor: 600, Quantity: 1, AssignedUserIDs: wantSortedBoth},
		{ID: afterAttach.Items[1].ID, Name: "Soda", AmountMinor: 400, Quantity: 2, AssignedUserIDs: []string{env.alex.ID}},
	}
	for i, want := range wantAttach {
		got := aft.Items[i]
		if got.ID != want.ID || got.Name != want.Name || got.AmountMinor != want.AmountMinor || got.Quantity != want.Quantity || !slices.Equal(got.AssignedUserIDs, want.AssignedUserIDs) {
			t.Fatalf("attach item[%d] mismatch: got=%+v want=%+v", i, got, want)
		}
	}
	if _, has := aftMap["items"]; !has {
		t.Fatalf("expected after_json to include items, got %s", latest.AfterJSON)
	}

	// 2. Clear all items and tax/tip back to empty/zero (exercises omitempty on after_json).
	clearResp, clearBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+eqExp.ID, map[string]any{
		"tax_minor": 0,
		"tip_minor": 0,
		"items":     []map[string]any{},
	}, env.alex.ID)
	if clearResp.StatusCode != http.StatusOK {
		t.Fatalf("clear items PATCH = %d, body=%s", clearResp.StatusCode, string(clearBody))
	}
	latest = getActivity()[0]
	bef, befMap = decodeAudit(latest.BeforeJSON)
	aft, aftMap = decodeAudit(latest.AfterJSON)
	if len(bef.Items) != 2 || len(aft.Items) != 0 {
		t.Fatalf("expected items 2 -> 0 on clear, got %d -> %d", len(bef.Items), len(aft.Items))
	}
	if _, has := befMap["items"]; !has {
		t.Fatalf("expected before_json to include items before clear, got %s", latest.BeforeJSON)
	}
	for _, omittedKey := range []string{"items", "tax_minor", "tip_minor"} {
		if _, has := aftMap[omittedKey]; has {
			t.Fatalf("expected after_json to omit %s after clear, got %s", omittedKey, latest.AfterJSON)
		}
	}
	if bef.TaxMinor != 100 || aft.TaxMinor != 0 || bef.TipMinor != 100 || aft.TipMinor != 0 {
		t.Fatalf("expected tax/tip 100 -> 0, got tax %d->%d tip %d->%d", bef.TaxMinor, aft.TaxMinor, bef.TipMinor, aft.TipMinor)
	}

	// 3. Itemized expense: edit amount, qty, category, assignees, and then tax/tip only.
	itemResp, itemBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"payee":           "Bistro",
		"description":     "Dinner",
		"expense_date":    "2026-12-23",
		"amount_minor":    0,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "itemized",
		"category":        "Dining",
		"tax_minor":       150,
		"tip_minor":       300,
		"items": []map[string]any{
			{
				"name":              "Pasta",
				"amount_minor":      1800,
				"quantity":          1,
				"category":          "Dining",
				"assigned_user_ids": []string{env.alex.ID},
			},
		},
	}, env.alex.ID)
	if itemResp.StatusCode != http.StatusCreated {
		t.Fatalf("create itemized = %d, body=%s", itemResp.StatusCode, string(itemBody))
	}
	var itemExp api.ExpenseDetailDTO
	if err := json.Unmarshal(itemBody, &itemExp); err != nil {
		t.Fatalf("unmarshal itemExp: %v", err)
	}
	itemID := itemExp.Items[0].ID

	editItemResp, editItemBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+itemExp.ID, map[string]any{
		"items": []map[string]any{
			{
				"id":                itemID,
				"name":              "Pasta",
				"amount_minor":      2000,
				"quantity":          2,
				"category":          "Groceries",
				"assigned_user_ids": []string{env.sam.ID, env.alex.ID},
			},
		},
	}, env.alex.ID)
	if editItemResp.StatusCode != http.StatusOK {
		t.Fatalf("edit item PATCH = %d, body=%s", editItemResp.StatusCode, string(editItemBody))
	}
	latest = getActivity()[0]
	bef, _ = decodeAudit(latest.BeforeJSON)
	aft, _ = decodeAudit(latest.AfterJSON)
	if len(bef.Items) != 1 || len(aft.Items) != 1 {
		t.Fatalf("expected 1 -> 1 item, got %d -> %d", len(bef.Items), len(aft.Items))
	}
	if bef.Items[0].ID != itemID || aft.Items[0].ID != itemID {
		t.Fatalf("expected preserved item ID %q, got %q -> %q", itemID, bef.Items[0].ID, aft.Items[0].ID)
	}
	if bef.Items[0].AmountMinor != 1800 || aft.Items[0].AmountMinor != 2000 {
		t.Fatalf("expected amount 1800 -> 2000, got %d -> %d", bef.Items[0].AmountMinor, aft.Items[0].AmountMinor)
	}
	if bef.Items[0].Quantity != 1 || aft.Items[0].Quantity != 2 {
		t.Fatalf("expected qty 1 -> 2, got %d -> %d", bef.Items[0].Quantity, aft.Items[0].Quantity)
	}
	if bef.Items[0].Category != "" || aft.Items[0].Category != "Groceries" {
		t.Fatalf("expected category \"\" (inherited) -> Groceries, got %q -> %q", bef.Items[0].Category, aft.Items[0].Category)
	}
	if !slices.Equal(bef.Items[0].AssignedUserIDs, []string{env.alex.ID}) || !slices.Equal(aft.Items[0].AssignedUserIDs, wantSortedBoth) {
		t.Fatalf("expected assignees [%s] -> %v, got %v -> %v", env.alex.ID, wantSortedBoth, bef.Items[0].AssignedUserIDs, aft.Items[0].AssignedUserIDs)
	}
	if bef.TaxMinor != 150 || aft.TaxMinor != 150 || bef.TipMinor != 300 || aft.TipMinor != 300 {
		t.Fatalf("expected tax=150 tip=300 preserved on item edit, got tax %d->%d tip %d->%d", bef.TaxMinor, aft.TaxMinor, bef.TipMinor, aft.TipMinor)
	}

	// 4. Tax & tip-only edit is non-no-op and preserves identical items on both sides.
	taxTipResp, taxTipBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+itemExp.ID, map[string]any{
		"tax_minor": 225,
		"tip_minor": 450,
	}, env.alex.ID)
	if taxTipResp.StatusCode != http.StatusOK {
		t.Fatalf("tax/tip PATCH = %d, body=%s", taxTipResp.StatusCode, string(taxTipBody))
	}
	latest = getActivity()[0]
	bef, _ = decodeAudit(latest.BeforeJSON)
	aft, _ = decodeAudit(latest.AfterJSON)
	if bef.TaxMinor != 150 || aft.TaxMinor != 225 || bef.TipMinor != 300 || aft.TipMinor != 450 {
		t.Fatalf("expected tax 150->225 tip 300->450, got tax %d->%d tip %d->%d", bef.TaxMinor, aft.TaxMinor, bef.TipMinor, aft.TipMinor)
	}
	wantPreserved := auditItem{
		ID:              itemID,
		Name:            "Pasta",
		AmountMinor:     2000,
		Quantity:        2,
		Category:        "Groceries",
		AssignedUserIDs: wantSortedBoth,
	}
	if len(bef.Items) != 1 || len(aft.Items) != 1 {
		t.Fatalf("expected 1 preserved item on both sides, got %+v -> %+v", bef.Items, aft.Items)
	}
	for label, got := range map[string]auditItem{"before": bef.Items[0], "after": aft.Items[0]} {
		if got.ID != wantPreserved.ID || got.Name != wantPreserved.Name || got.AmountMinor != wantPreserved.AmountMinor || got.Quantity != wantPreserved.Quantity || got.Category != wantPreserved.Category || !slices.Equal(got.AssignedUserIDs, wantPreserved.AssignedUserIDs) {
			t.Fatalf("%s item mismatch on tax/tip edit: got=%+v want=%+v", label, got, wantPreserved)
		}
	}

	// Verify expense detail history endpoint (consumed by ItemDetailView.tsx) exposes tax/tip/items snapshots.
	detailResp, detailBody := env.do(t, http.MethodGet, "/api/groups/"+env.group.ID+"/expenses/"+itemExp.ID, nil, env.alex.ID)
	if detailResp.StatusCode != http.StatusOK {
		t.Fatalf("GET expense detail = %d, body=%s", detailResp.StatusCode, string(detailBody))
	}
	var detail api.ExpenseDetailDTO
	if err := json.Unmarshal(detailBody, &detail); err != nil {
		t.Fatalf("unmarshal expense detail: %v", err)
	}
	foundTaxTipHistory := false
	for _, h := range detail.History {
		if h.Event == "edited" && h.ID == latest.ID {
			hBef, _ := decodeAudit(h.BeforeJSON)
			hAft, _ := decodeAudit(h.AfterJSON)
			if hBef.TaxMinor != 150 || hAft.TaxMinor != 225 || hBef.TipMinor != 300 || hAft.TipMinor != 450 {
				t.Fatalf("history entry tax/tip mismatch: before=%+v after=%+v", hBef, hAft)
			}
			if len(hBef.Items) != 1 || len(hAft.Items) != 1 || hAft.Items[0].Name != "Pasta" || !slices.Equal(hAft.Items[0].AssignedUserIDs, wantSortedBoth) {
				t.Fatalf("history entry items mismatch: before=%+v after=%+v", hBef.Items, hAft.Items)
			}
			foundTaxTipHistory = true
		}
	}
	if !foundTaxTipHistory {
		t.Fatalf("expected tax/tip edited entry %s in expense detail history, got %+v", latest.ID, detail.History)
	}

	// 5. Bulk edit on the itemized expense emits no spurious items/tax/tip diff.
	bulkResp, bulkBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/bulk", map[string]any{
		"expense_ids": []string{itemExp.ID},
		"tags_add":    []string{"date-night"},
	}, env.alex.ID)
	if bulkResp.StatusCode != http.StatusOK {
		t.Fatalf("bulk PATCH = %d, body=%s", bulkResp.StatusCode, string(bulkBody))
	}
	latest = getActivity()[0]
	if latest.Action != "edited" || latest.EntityID != itemExp.ID {
		t.Fatalf("expected bulk single-expense edited log for %s, got action=%q entity_id=%q", itemExp.ID, latest.Action, latest.EntityID)
	}
	_, befMap = decodeAudit(latest.BeforeJSON)
	_, aftMap = decodeAudit(latest.AfterJSON)
	for _, key := range []string{"items", "tax_minor", "tip_minor"} {
		_, inB := befMap[key]
		_, inA := aftMap[key]
		if inB || inA {
			t.Fatalf("expected bulk edit to omit %s on both sides, got before=%v after=%v", key, inB, inA)
		}
	}
	var bulkTagsAfter struct {
		Tags []string `json:"tags"`
	}
	if err := json.Unmarshal([]byte(latest.AfterJSON), &bulkTagsAfter); err != nil {
		t.Fatalf("unmarshal bulk after tags: %v", err)
	}
	if !slices.Contains(bulkTagsAfter.Tags, "date-night") {
		t.Fatalf("expected bulk after tags to include date-night, got %v", bulkTagsAfter.Tags)
	}
}

func TestExpenseEditAuditAllocationMode(t *testing.T) {
	env := newPushInviteEnv(t, false)

	createResp, createBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"payee":           "REI",
		"description":     "Order",
		"expense_date":    "2026-12-27",
		"amount_minor":    0,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Lamp", "amount_minor": 5000, "quantity": 1, "assigned_user_ids": []string{env.alex.ID}},
			{"name": "Shipping", "amount_minor": 1000, "quantity": 1, "assigned_user_ids": []string{env.sam.ID}, "allocation_mode": "assigned"},
		},
	}, env.alex.ID)
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d, body=%s", createResp.StatusCode, string(createBody))
	}
	var exp api.ExpenseDetailDTO
	if err := json.Unmarshal(createBody, &exp); err != nil {
		t.Fatalf("unmarshal exp: %v", err)
	}

	patchResp, patchBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+exp.ID, map[string]any{
		"items": []map[string]any{
			{"id": exp.Items[0].ID, "name": "Lamp", "amount_minor": 5000, "quantity": 1, "assigned_user_ids": []string{env.alex.ID}, "allocation_mode": "assigned"},
			{"id": exp.Items[1].ID, "name": "Shipping", "amount_minor": 1000, "quantity": 1, "assigned_user_ids": []string{}, "allocation_mode": "proportional"},
		},
	}, env.alex.ID)
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("patch = %d, body=%s", patchResp.StatusCode, string(patchBody))
	}

	actResp, actBody := env.do(t, http.MethodGet, "/api/groups/"+env.group.ID+"/activity", nil, env.alex.ID)
	if actResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /activity = %d, body=%s", actResp.StatusCode, string(actBody))
	}
	var out struct {
		Activities []api.ActivityLogDTO `json:"activities"`
	}
	if err := json.Unmarshal(actBody, &out); err != nil {
		t.Fatalf("unmarshal activity: %v", err)
	}
	if len(out.Activities) == 0 {
		t.Fatal("expected activity log entry")
	}
	latest := out.Activities[0]
	type auditPayload struct {
		Items []struct {
			Name           string `json:"name"`
			AllocationMode string `json:"allocation_mode"`
		} `json:"items"`
	}
	var before, after auditPayload
	if err := json.Unmarshal([]byte(latest.BeforeJSON), &before); err != nil {
		t.Fatalf("unmarshal before: %v", err)
	}
	if err := json.Unmarshal([]byte(latest.AfterJSON), &after); err != nil {
		t.Fatalf("unmarshal after: %v", err)
	}
	// Default "assigned" is omitted from audit JSON; "proportional" is included.
	if before.Items[0].AllocationMode != "" || before.Items[1].AllocationMode != "" {
		t.Fatalf("expected default assigned allocation_mode omitted in before JSON, got %+v", before.Items)
	}
	if after.Items[0].AllocationMode != "" || after.Items[1].AllocationMode != "proportional" {
		t.Fatalf("expected after JSON to omit assigned and emit proportional, got %+v", after.Items)
	}
}
