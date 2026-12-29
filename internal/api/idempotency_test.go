package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func postExpenseWithIdempotencyKey(
	t *testing.T,
	h *testHarness,
	groupID, actorID, idemKey string,
	payload map[string]any,
) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req := httptest.NewRequest(
		http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses", groupID),
		bytes.NewReader(raw),
	)
	req.Header.Set("Content-Type", "application/json")
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}
	req.AddCookie(h.sessionCookie(t, actorID))
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func TestCreateExpenseIdempotencyReplayAndScoping(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	groupA := mustCreateGroup(t, h, "Group A", []string{"sam@example.com"}, true, h.alex.ID)
	groupB := mustCreateGroup(t, h, "Group B", []string{"sam@example.com"}, true, h.alex.ID)

	payload := map[string]any{
		"payee":           "Corner Market",
		"description":     "Milk and eggs",
		"expense_date":    "2026-12-20",
		"amount_minor":    1450,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
		"comment":         "Offline entry",
	}

	// 1. First request creates expense with 201 Created.
	const sharedKey = "offline-exp-key-001"
	rec1 := postExpenseWithIdempotencyKey(t, h, groupA.ID, h.alex.ID, sharedKey, payload)
	if rec1.Code != http.StatusCreated {
		t.Fatalf("first create = %d, want 201 (body=%s)", rec1.Code, rec1.Body.String())
	}
	var exp1 api.ExpenseDetailDTO
	if err := json.NewDecoder(rec1.Body).Decode(&exp1); err != nil {
		t.Fatalf("decode first expense: %v", err)
	}

	// 2. Replay with same key (and surrounding whitespace) returns 200 OK with exact same expense ID.
	rec2 := postExpenseWithIdempotencyKey(t, h, groupA.ID, h.alex.ID, "  "+sharedKey+"  ", payload)
	if rec2.Code != http.StatusOK {
		t.Fatalf("replay create = %d, want 200 (body=%s)", rec2.Code, rec2.Body.String())
	}
	var exp2 api.ExpenseDetailDTO
	if err := json.NewDecoder(rec2.Body).Decode(&exp2); err != nil {
		t.Fatalf("decode replay expense: %v", err)
	}
	if exp2.ID != exp1.ID {
		t.Fatalf("replay returned expense %q, want %q", exp2.ID, exp1.ID)
	}

	// Assert no duplicate expense rows, no duplicate comments, and no duplicate activity logs.
	ctx := context.Background()
	var expCount int
	if err := h.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM expenses WHERE group_id = ?`, groupA.ID).Scan(&expCount); err != nil {
		t.Fatalf("count expenses: %v", err)
	}
	if expCount != 1 {
		t.Fatalf("expected 1 expense in groupA, got %d", expCount)
	}

	var createdLogCount int
	if err := h.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_logs WHERE group_id = ? AND action = 'created'`, groupA.ID).Scan(&createdLogCount); err != nil {
		t.Fatalf("count activity logs: %v", err)
	}
	if createdLogCount != 1 {
		t.Fatalf("expected 1 created activity log, got %d", createdLogCount)
	}

	var commentLogCount int
	if err := h.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_logs WHERE group_id = ? AND action = 'comment'`, groupA.ID).Scan(&commentLogCount); err != nil {
		t.Fatalf("count comment logs: %v", err)
	}
	if commentLogCount != 1 {
		t.Fatalf("expected 1 comment activity log, got %d", commentLogCount)
	}

	// 3. Different user in same group can reuse the same key safely.
	recSam := postExpenseWithIdempotencyKey(t, h, groupA.ID, h.sam.ID, sharedKey, map[string]any{
		"description":     "Sam expense",
		"expense_date":    "2026-12-20",
		"amount_minor":    2000,
		"paid_by_user_id": h.sam.ID,
	})
	if recSam.Code != http.StatusCreated {
		t.Fatalf("sam create with same key = %d, want 201 (body=%s)", recSam.Code, recSam.Body.String())
	}
	var expSam api.ExpenseDetailDTO
	if err := json.NewDecoder(recSam.Body).Decode(&expSam); err != nil {
		t.Fatalf("decode sam expense: %v", err)
	}
	if expSam.ID == exp1.ID {
		t.Fatalf("expected distinct expense ID for different user reusing key")
	}

	// 4. Same user in different group can reuse the same key safely.
	recGroupB := postExpenseWithIdempotencyKey(t, h, groupB.ID, h.alex.ID, sharedKey, map[string]any{
		"description":     "Group B expense",
		"expense_date":    "2026-12-20",
		"amount_minor":    3000,
		"paid_by_user_id": h.alex.ID,
	})
	if recGroupB.Code != http.StatusCreated {
		t.Fatalf("groupB create with same key = %d, want 201 (body=%s)", recGroupB.Code, recGroupB.Body.String())
	}
	var expGroupB api.ExpenseDetailDTO
	if err := json.NewDecoder(recGroupB.Body).Decode(&expGroupB); err != nil {
		t.Fatalf("decode groupB expense: %v", err)
	}
	if expGroupB.ID == exp1.ID {
		t.Fatalf("expected distinct expense ID for different group reusing key")
	}

	// 5. Invalid and oversized Idempotency-Key values are rejected with 422.
	for _, badKey := range []string{
		"   ",
		"bad key with spaces",
		"bad/slash",
		strings.Repeat("a", 129),
	} {
		recBad := postExpenseWithIdempotencyKey(t, h, groupA.ID, h.alex.ID, badKey, payload)
		if recBad.Code != http.StatusUnprocessableEntity && recBad.Code != http.StatusBadRequest {
			t.Fatalf("bad key %q = %d, want 400 or 422 (body=%s)", badKey, recBad.Code, recBad.Body.String())
		}
	}

	// 6. Unauthenticated (401) and non-member (403) cannot probe an existing key.
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	unauthReq := httptest.NewRequest(
		http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses", groupA.ID),
		bytes.NewReader(rawPayload),
	)
	unauthReq.Header.Set("Content-Type", "application/json")
	unauthReq.Header.Set("Idempotency-Key", sharedKey)
	unauthRec := httptest.NewRecorder()
	h.router.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated probe = %d, want 401 (body=%s)", unauthRec.Code, unauthRec.Body.String())
	}

	nonMemberRec := postExpenseWithIdempotencyKey(t, h, groupA.ID, h.jordan.ID, sharedKey, payload)
	if nonMemberRec.Code != http.StatusForbidden {
		t.Fatalf("non-member probe = %d, want 403 (body=%s)", nonMemberRec.Code, nonMemberRec.Body.String())
	}

	// 7. Replay when referenced expense row is missing returns 409 Conflict.
	if err := h.queries.InsertIdempotencyKey(ctx, sqlc.InsertIdempotencyKeyParams{
		UserID:     h.alex.ID,
		GroupID:    groupA.ID,
		Scope:      "create_expense",
		Key:        "dangling-key-001",
		ResourceID: "exp_does_not_exist",
		CreatedAt:  "2026-12-20T00:00:00.000000000Z",
	}); err != nil {
		t.Fatalf("insert dangling idempotency key: %v", err)
	}
	danglingRec := postExpenseWithIdempotencyKey(t, h, groupA.ID, h.alex.ID, "dangling-key-001", payload)
	if danglingRec.Code != http.StatusConflict {
		t.Fatalf("dangling replay = %d, want 409 (body=%s)", danglingRec.Code, danglingRec.Body.String())
	}
}

func TestCreateExpenseIdempotencyConcurrentRequests(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	g := mustCreateGroup(t, h, "Concurrent Group", []string{"sam@example.com"}, true, h.alex.ID)

	payload := map[string]any{
		"description":     "Concurrent coffee",
		"expense_date":    "2026-12-21",
		"amount_minor":    650,
		"paid_by_user_id": h.alex.ID,
	}
	const key = "concurrent-exp-key-002"
	const workers = 5

	var (
		wg  sync.WaitGroup
		mu  sync.Mutex
		ids = make([]string, 0, workers)
	)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			rec := postExpenseWithIdempotencyKey(t, h, g.ID, h.alex.ID, key, payload)
			if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
				t.Errorf("concurrent create = %d (body=%s)", rec.Code, rec.Body.String())
				return
			}
			var exp api.ExpenseDetailDTO
			if err := json.NewDecoder(rec.Body).Decode(&exp); err != nil {
				t.Errorf("decode concurrent expense: %v", err)
				return
			}
			mu.Lock()
			ids = append(ids, exp.ID)
			mu.Unlock()
		}()
	}
	wg.Wait()

	if len(ids) != workers {
		t.Fatalf("expected %d responses, got %d", workers, len(ids))
	}
	for _, id := range ids[1:] {
		if id != ids[0] {
			t.Fatalf("concurrent responses returned mismatched IDs: %v", ids)
		}
	}

	ctx := context.Background()
	var expCount int
	if err := h.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM expenses WHERE group_id = ?`, g.ID).Scan(&expCount); err != nil {
		t.Fatalf("count expenses: %v", err)
	}
	if expCount != 1 {
		t.Fatalf("expected exactly 1 expense after concurrent retries, got %d", expCount)
	}

	var createdLogCount int
	if err := h.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_logs WHERE group_id = ? AND action = 'created'`, g.ID).Scan(&createdLogCount); err != nil {
		t.Fatalf("count activity logs: %v", err)
	}
	if createdLogCount != 1 {
		t.Fatalf("expected exactly 1 created activity log after concurrent retries, got %d", createdLogCount)
	}
}

func TestIdempotencyKeysMigrationAndPrune(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	ctx := context.Background()

	var name string
	if err := h.db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'idempotency_keys'`).Scan(&name); err != nil {
		t.Fatalf("expected idempotency_keys table to exist: %v", err)
	}

	g := mustCreateGroup(t, h, "Prune Group", []string{"sam@example.com"}, true, h.alex.ID)
	rec := postExpenseWithIdempotencyKey(t, h, g.ID, h.alex.ID, "prune-new-key", map[string]any{
		"description":     "Recent entry",
		"expense_date":    "2026-12-22",
		"amount_minor":    100,
		"paid_by_user_id": h.alex.ID,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d, want 201", rec.Code)
	}

	if _, err := h.db.ExecContext(ctx, `
		INSERT INTO idempotency_keys (user_id, group_id, scope, key, resource_id, created_at)
		VALUES (?, ?, 'create_expense', 'prune-old-key', 'exp_old', '2020-01-01T00:00:00.000000000Z')
	`, h.alex.ID, g.ID); err != nil {
		t.Fatalf("insert old key: %v", err)
	}

	pruned, err := h.queries.PruneIdempotencyKeys(ctx, "2025-01-01T00:00:00.000000000Z")
	if err != nil {
		t.Fatalf("PruneIdempotencyKeys: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("pruned = %d, want 1", pruned)
	}

	var remainingKey string
	if err := h.db.QueryRowContext(ctx, `SELECT key FROM idempotency_keys WHERE group_id = ?`, g.ID).Scan(&remainingKey); err != nil {
		t.Fatalf("query remaining key: %v", err)
	}
	if remainingKey != "prune-new-key" {
		t.Fatalf("remaining key = %q, want %q", remainingKey, "prune-new-key")
	}
}
