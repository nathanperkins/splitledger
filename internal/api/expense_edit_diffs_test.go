package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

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

	// Ensure nanosecond RFC3339 timestamps would differ if updated_at were written.
	time.Sleep(10 * time.Millisecond)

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

	time.Sleep(10 * time.Millisecond)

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
