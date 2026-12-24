package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
)

func TestGroupSuggestionsAPI(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	groupA := mustCreateGroup(t, h, "Household", []string{"sam@example.com"}, true, h.alex.ID)
	groupB := mustCreateGroup(t, h, "Trip", []string{"jordan@example.com"}, true, h.alex.ID)

	alexCookie := h.sessionCookie(t, h.alex.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)
	urlA := fmt.Sprintf("/api/groups/%s/suggestions", groupA.ID)

	// 1. Unauthenticated -> 401.
	if rec := h.doJSON(t, http.MethodGet, urlA, nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated suggestions = %d, want 401", rec.Code)
	}

	// 2. Non-member -> 403.
	if rec := h.doJSON(t, http.MethodGet, urlA, nil, jordanCookie); rec.Code != http.StatusForbidden {
		t.Fatalf("non-member suggestions = %d, want 403", rec.Code)
	}

	// 3. Empty group returns non-null empty arrays.
	emptyRec := h.doJSON(t, http.MethodGet, urlA, nil, alexCookie)
	if emptyRec.Code != http.StatusOK {
		t.Fatalf("empty suggestions = %d: %s", emptyRec.Code, emptyRec.Body.String())
	}
	var emptyResp api.GroupSuggestionsResponse
	if err := json.Unmarshal(emptyRec.Body.Bytes(), &emptyResp); err != nil {
		t.Fatalf("decode empty suggestions: %v", err)
	}
	if emptyResp.Tags == nil || len(emptyResp.Tags) != 0 {
		t.Fatalf("expected non-nil empty tags, got %#v", emptyResp.Tags)
	}
	if emptyResp.MetadataKeys == nil || len(emptyResp.MetadataKeys) != 0 {
		t.Fatalf("expected non-nil empty metadata_keys, got %#v", emptyResp.MetadataKeys)
	}

	// 4. Seed active expenses, a soft-deleted expense, active & stopped recurring rules, and another group's expense.
	createExp := func(groupID string, body map[string]any) api.ExpenseDetailDTO {
		t.Helper()
		rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", groupID), body, alexCookie)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create expense = %d: %s", rec.Code, rec.Body.String())
		}
		var out api.ExpenseDetailDTO
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}

	createExp(groupA.ID, map[string]any{
		"payee":           "Trader Joe's",
		"description":     "Weekly groceries",
		"expense_date":    "2026-12-10",
		"amount_cents":    5000,
		"paid_by_user_id": h.alex.ID,
		"tags":            []string{"#Groceries", "weekly", "GROCERIES"},
		"metadata":        map[string]string{"store": "TJ #4", "order_id": "ORD-1"},
	})
	createExp(groupA.ID, map[string]any{
		"payee":           "Costco",
		"description":     "Bulk run",
		"expense_date":    "2026-12-11",
		"amount_cents":    12000,
		"paid_by_user_id": h.alex.ID,
		"tags":            []string{"groceries", "alpha"},
		"metadata":        map[string]string{"order_id": "ORD-2", "receipt_ref": "R-2"},
	})
	// Soft-deleted expense — its unique tag and metadata key must be excluded.
	deleted := createExp(groupA.ID, map[string]any{
		"payee":           "Ghost Store",
		"description":     "Should be deleted",
		"expense_date":    "2026-12-12",
		"amount_cents":    2500,
		"paid_by_user_id": h.alex.ID,
		"tags":            []string{"deleted-only-tag"},
		"metadata":        map[string]string{"deleted_only_key": "gone"},
	})
	delRec := h.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", groupA.ID, deleted.ID), nil, alexCookie)
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete expense = %d: %s", delRec.Code, delRec.Body.String())
	}

	// Group B expense — must not leak into Group A.
	createExp(groupB.ID, map[string]any{
		"payee":           "Airbnb",
		"description":     "Cabin",
		"expense_date":    "2026-12-12",
		"amount_cents":    30000,
		"paid_by_user_id": h.alex.ID,
		"tags":            []string{"other-group-tag"},
		"metadata":        map[string]string{"other_group_key": "secret"},
	})

	// Active recurring rule (contributes tags: weekly, utilities) + stopped recurring rule (excluded).
	activeRule := createExp(groupA.ID, map[string]any{
		"payee":           "Sonic Fiber",
		"description":     "Internet",
		"expense_date":    "2026-12-01",
		"amount_cents":    6000,
		"paid_by_user_id": h.alex.ID,
		"tags":            []string{"weekly", "utilities"},
		"repeat_monthly":  true,
	})
	_ = activeRule

	// Seed a stopped recurring rule directly to verify inactive rules are ignored.
	ctx := context.Background()
	if _, err := h.db.ExecContext(ctx, `
		INSERT INTO recurring_rules (
			id, group_id, payee, description, icon, category, tags_json, amount_cents, currency,
			paid_by_user_id, split_mode, split_config_json, day_of_month, next_run_date,
			active, created_by, created_at, updated_at
		) VALUES (
			'rr_stopped', ?, 'Old Gym', 'Stopped membership', '', 'Health', '["stopped-tag"]',
			5000, 'USD', ?, 'default', '{}', 1, '2026-12-01', 0, ?, '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z'
		)
	`, groupA.ID, h.alex.ID, h.alex.ID); err != nil {
		t.Fatalf("insert stopped recurring rule: %v", err)
	}

	rec := h.doJSON(t, http.MethodGet, urlA, nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("suggestions = %d: %s", rec.Code, rec.Body.String())
	}
	var resp api.GroupSuggestionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode suggestions: %v", err)
	}

	// Counts:
	// tags: weekly=3 (exp1 + exp_sonic + rule_sonic), groceries=2 (exp1 deduped + exp2), utilities=2 (exp_sonic + rule_sonic), alpha=1
	// Tie between groceries and utilities -> alpha ascending.
	wantTags := []string{"weekly", "groceries", "utilities", "alpha"}
	if !slices.Equal(resp.Tags, wantTags) {
		t.Fatalf("tags = %v, want %v", resp.Tags, wantTags)
	}

	// metadata_keys: order_id=2, receipt_ref=1, store=1
	wantMetaKeys := []string{"order_id", "receipt_ref", "store"}
	if !slices.Equal(resp.MetadataKeys, wantMetaKeys) {
		t.Fatalf("metadata_keys = %v, want %v", resp.MetadataKeys, wantMetaKeys)
	}
}

func TestGroupSuggestionsCap200(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	group := mustCreateGroup(t, h, "LargeGroup", []string{"sam@example.com"}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)
	ctx := context.Background()

	// Insert 12 active expenses each with 20 distinct tags and 20 distinct metadata keys (240 total each).
	for i := range 12 {
		tags := make([]string, 20)
		meta := make(map[string]string, 20)
		for j := range 20 {
			idx := i*20 + j
			tags[j] = fmt.Sprintf("tag-%03d", idx)
			meta[fmt.Sprintf("key_%03d", idx)] = "val"
		}
		tagsJSON, _ := json.Marshal(tags)
		metaJSON, _ := json.Marshal(meta)
		if _, err := h.db.ExecContext(ctx, `
			INSERT INTO expenses (
				id, group_id, payee, description, icon, category, tags_json, metadata_json,
				expense_date, amount_cents, currency, paid_by_user_id, split_mode,
				created_by, created_at, updated_at
			) VALUES (?, ?, 'Bulk', ?, '', 'Other', ?, ?, '2026-12-10', 1000, 'USD', ?, 'equal', ?, '2026-12-10T00:00:00Z', '2026-12-10T00:00:00Z')
		`, fmt.Sprintf("e_cap_%d", i), group.ID, fmt.Sprintf("Expense %d", i), string(tagsJSON), string(metaJSON), h.alex.ID, h.alex.ID); err != nil {
			t.Fatalf("insert expense %d: %v", i, err)
		}
	}

	rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/suggestions", group.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("suggestions cap = %d: %s", rec.Code, rec.Body.String())
	}
	var resp api.GroupSuggestionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode cap suggestions: %v", err)
	}
	if len(resp.Tags) != 200 {
		t.Fatalf("len(tags) = %d, want 200", len(resp.Tags))
	}
	if len(resp.MetadataKeys) != 200 {
		t.Fatalf("len(metadata_keys) = %d, want 200", len(resp.MetadataKeys))
	}
	if resp.Tags[0] != "tag-000" || resp.Tags[199] != "tag-199" {
		t.Fatalf("unexpected tag bounds: first=%q last=%q", resp.Tags[0], resp.Tags[199])
	}
	if resp.MetadataKeys[0] != "key_000" || resp.MetadataKeys[199] != "key_199" {
		t.Fatalf("unexpected metadata key bounds: first=%q last=%q", resp.MetadataKeys[0], resp.MetadataKeys[199])
	}
}

func TestMetadataValidationAndHistory(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	group := mustCreateGroup(t, h, "MetaGroup", []string{"sam@example.com"}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)
	createURL := fmt.Sprintf("/api/groups/%s/expenses", group.ID)

	// Reject > 30 entries.
	tooMany := make(map[string]string, 31)
	for i := range 31 {
		tooMany[fmt.Sprintf("k%d", i)] = "v"
	}
	if rec := h.doJSON(t, http.MethodPost, createURL, map[string]any{
		"payee": "Store", "expense_date": "2026-12-10", "amount_cents": 1000,
		"paid_by_user_id": h.alex.ID, "metadata": tooMany,
	}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("31 metadata entries = %d, want 422", rec.Code)
	}

	// Reject control characters in key and value.
	if rec := h.doJSON(t, http.MethodPost, createURL, map[string]any{
		"payee": "Store", "expense_date": "2026-12-10", "amount_cents": 1000,
		"paid_by_user_id": h.alex.ID, "metadata": map[string]string{"bad\nkey": "val"},
	}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("control char metadata key = %d, want 422", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, createURL, map[string]any{
		"payee": "Store", "expense_date": "2026-12-10", "amount_cents": 1000,
		"paid_by_user_id": h.alex.ID, "metadata": map[string]string{"note": "bad\x00val"},
	}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("control char metadata value = %d, want 422", rec.Code)
	}

	// Reject duplicate trimmed keys.
	if rec := h.doJSON(t, http.MethodPost, createURL, map[string]any{
		"payee": "Store", "expense_date": "2026-12-10", "amount_cents": 1000,
		"paid_by_user_id": h.alex.ID, "metadata": map[string]string{"order_id": "1", " order_id ": "2"},
	}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("duplicate trimmed metadata keys = %d, want 422", rec.Code)
	}

	// Create valid expense with trimmed key and patch metadata-only -> verify history detail.
	createRec := h.doJSON(t, http.MethodPost, createURL, map[string]any{
		"payee": "Store", "expense_date": "2026-12-10", "amount_cents": 1000,
		"paid_by_user_id": h.alex.ID, "metadata": map[string]string{" order_id ": "ORD-9"},
	}, alexCookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create valid metadata expense = %d: %s", createRec.Code, createRec.Body.String())
	}
	var created api.ExpenseDetailDTO
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created: %v", err)
	}
	if created.Metadata["order_id"] != "ORD-9" {
		t.Fatalf("expected trimmed key order_id=ORD-9, got %+v", created.Metadata)
	}

	patchRec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", group.ID, created.ID), map[string]any{
		"metadata": map[string]string{"order_id": "ORD-10", "store": "SF"},
	}, alexCookie)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("patch metadata = %d: %s", patchRec.Code, patchRec.Body.String())
	}
	var patched api.ExpenseDetailDTO
	if err := json.Unmarshal(patchRec.Body.Bytes(), &patched); err != nil {
		t.Fatalf("decode patched: %v", err)
	}
	foundMetaDetail := false
	for _, hEntry := range patched.History {
		if hEntry.Event == "edited" && strings.Contains(hEntry.Detail, "Updated metadata") && strings.Contains(hEntry.AfterJSON, "ORD-10") {
			foundMetaDetail = true
		}
	}
	if !foundMetaDetail {
		t.Fatalf("expected edited history entry with metadata diff, got %+v", patched.History)
	}
}
