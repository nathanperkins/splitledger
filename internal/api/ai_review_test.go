package api_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/nathanperkins/splitledger/internal/aireview"
	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

type stubAIReviewer struct {
	mu         sync.Mutex
	configured bool
	model      string
	fn         func(ctx context.Context, req aireview.ReviewRequest) (aireview.ReviewResult, error)
	calls      []aireview.ReviewRequest
}

func (s *stubAIReviewer) Configured() bool { return s.configured }
func (s *stubAIReviewer) Model() string {
	if s.model != "" {
		return s.model
	}
	return "stub-model"
}
func (s *stubAIReviewer) ReviewExpense(ctx context.Context, req aireview.ReviewRequest) (aireview.ReviewResult, error) {
	s.mu.Lock()
	s.calls = append(s.calls, req)
	fn := s.fn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return aireview.ReviewResult{
		Duplicates:      []aireview.DuplicateFinding{},
		Matches:         []aireview.MatchFinding{},
		ProposedChanges: []aireview.MetadataChange{},
	}, nil
}

func captureLogs(t *testing.T, fn func()) string {
	t.Helper()
	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(origOut)
	fn()
	return buf.String()
}

func TestAIReviewAuthAndValidation(t *testing.T) {
	stub := &stubAIReviewer{configured: true}
	h := newTestHarnessWithConfigure(t, "development", true, func(_ *sql.DB, _ *sqlc.Queries, deps *api.Deps) {
		deps.AIReviewer = stub
	})
	group := mustCreateGroup(t, h, "Household", []string{"sam@example.com"}, true, h.alex.ID)
	url := fmt.Sprintf("/api/groups/%s/expenses/ai-review", group.ID)

	alexCookie := h.sessionCookie(t, h.alex.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	validBody := map[string]any{
		"mode":         "create",
		"payee":        "Costco",
		"expense_date": "2027-01-02",
		"amount_minor": 10000,
	}

	if rec := h.doJSON(t, http.MethodPost, url, validBody, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated = %d, want 401", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, url, validBody, jordanCookie); rec.Code != http.StatusForbidden {
		t.Fatalf("non-member = %d, want 403", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/groups/no-such-group/expenses/ai-review", validBody, alexCookie); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown group = %d, want 404", rec.Code)
	}

	badBodies := []struct {
		name string
		body map[string]any
	}{
		{"invalid mode", map[string]any{"mode": "delete", "payee": "A", "expense_date": "2027-01-02", "amount_minor": 100}},
		{"empty payee and desc", map[string]any{"mode": "create", "payee": " ", "description": "", "expense_date": "2027-01-02", "amount_minor": 100}},
		{"bad date", map[string]any{"mode": "create", "payee": "A", "expense_date": "2027-13-01", "amount_minor": 100}},
		{"negative amount", map[string]any{"mode": "create", "payee": "A", "expense_date": "2027-01-02", "amount_minor": -1}},
		{"excessive amount", map[string]any{"mode": "create", "payee": "A", "expense_date": "2027-01-02", "amount_minor": ledger.MaxLedgerAmountMinor + 1}},
	}
	for _, tc := range badBodies {
		rec := h.doJSON(t, http.MethodPost, url, tc.body, alexCookie)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: status = %d, want 422 (body=%s)", tc.name, rec.Code, rec.Body.String())
		}
	}
}

func TestAIReviewCreateAndUpdateEnrichmentAndNoLeaks(t *testing.T) {
	stub := &stubAIReviewer{configured: true}
	h := newTestHarnessWithConfigure(t, "development", true, func(_ *sql.DB, _ *sqlc.Queries, deps *api.Deps) {
		deps.AIReviewer = stub
	})
	group := mustCreateGroup(t, h, "Household", []string{"sam@example.com"}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)
	url := fmt.Sprintf("/api/groups/%s/expenses/ai-review", group.ID)

	// Seed an expense with receipt_uri and internal converted_to_* metadata.
	dupExp := mustCreateExpense(t, h, group.ID, h.alex.ID, map[string]any{
		"payee":           "Trader Joe's",
		"description":     "Weekly groceries",
		"expense_date":    "2027-01-01",
		"amount_minor":    6400,
		"category":        "Groceries",
		"tags":            []string{"weekly"},
		"paid_by_user_id": h.alex.ID,
		"metadata":        map[string]string{"store": "101"},
	})
	similarExp := mustCreateExpense(t, h, group.ID, h.sam.ID, map[string]any{
		"payee":           "Trader Joe's",
		"description":     "Party snacks",
		"expense_date":    "2026-12-20",
		"amount_minor":    3200,
		"category":        "Groceries",
		"paid_by_user_id": h.sam.ID,
	})
	// Stamp a fake receipt_uri and converted_to_refund_id directly in SQLite to verify neither leaks.
	if _, err := h.db.ExecContext(context.Background(),
		`UPDATE expenses SET receipt_uri = ?, metadata_json = ? WHERE id = ?`,
		"local://secret-receipt-uri.png",
		`{"store":"101","converted_to_refund_id":"internal-ref-id"}`,
		dupExp.ID,
	); err != nil {
		t.Fatalf("seed secret receipt/metadata: %v", err)
	}

	// Create a recurring rule.
	rrRec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring", group.ID), map[string]any{
		"payee":           "Trader Joe's",
		"description":     "Monthly staples",
		"amount_minor":    6400,
		"paid_by_user_id": h.alex.ID,
		"frequency":       "monthly",
		"next_run_date":   "2027-01-15",
		"category":        "Groceries",
	}, alexCookie)
	if rrRec.Code != http.StatusCreated && rrRec.Code != http.StatusOK {
		t.Fatalf("create recurring = %d (body=%s)", rrRec.Code, rrRec.Body.String())
	}
	var rr api.RecurringRuleDTO
	if err := json.Unmarshal(rrRec.Body.Bytes(), &rr); err != nil {
		t.Fatalf("decode recurring: %v", err)
	}

	dupExp2 := mustCreateExpense(t, h, group.ID, h.sam.ID, map[string]any{
		"payee":           "Trader Joes",
		"description":     "Groceries dup 2",
		"expense_date":    "2027-01-01",
		"amount_minor":    6400,
		"category":        "Groceries",
		"paid_by_user_id": h.sam.ID,
	})

	stub.fn = func(_ context.Context, req aireview.ReviewRequest) (aireview.ReviewResult, error) {
		rawReq, _ := json.Marshal(req)
		s := string(rawReq)
		if strings.Contains(s, "secret-receipt-uri") || strings.Contains(s, "receipt_uri") {
			t.Errorf("receipt_uri leaked into AI review request: %s", s)
		}
		if strings.Contains(s, "alex@example.com") || strings.Contains(s, "sam@example.com") {
			t.Errorf("email leaked into AI review request: %s", s)
		}
		if strings.Contains(s, "converted_to_refund_id") || strings.Contains(s, "internal-ref-id") {
			t.Errorf("converted_to_* metadata leaked into AI review request: %s", s)
		}
		if len(req.Members) != 2 {
			t.Errorf("expected 2 members in review request, got %+v", req.Members)
		}
		fixAmt := int64(6400)
		return aireview.ReviewResult{
			Summary: "Looks like a duplicate and amount typo.",
			Duplicates: []aireview.DuplicateFinding{
				{ExpenseID: dupExp.ID, Confidence: "high", Reason: "Already shown deterministically"},
				{ExpenseID: dupExp2.ID, Confidence: "medium", Reason: "New AI-discovered duplicate"},
				{ExpenseID: "hallucinated-exp", Confidence: "high", Reason: "Should be dropped"},
			},
			Matches: []aireview.MatchFinding{
				{Kind: "recurring_rule", TargetID: rr.ID, Reason: "Matches monthly staples"},
				{Kind: "similar_expense", TargetID: similarExp.ID, Reason: "Earlier Trader Joe's run"},
				{Kind: "similar_expense", TargetID: dupExp.ID, Reason: "Already duplicate, should drop"},
			},
			ProposedChanges: []aireview.MetadataChange{
				{Field: "payee", Reason: "Normalize punctuation", ProposedString: "Trader Joe's"},
				{Field: "category", Reason: "Matches history", ProposedString: "groceries"},
				{Field: "tags", Reason: "Add recurring tag", ProposedTags: []string{"#Groceries", "weekly"}},
				{Field: "icon", Reason: "Better emoji", ProposedString: "🛒"},
				{Field: "metadata", Reason: "Preserve store", ProposedMetadata: map[string]string{"store": "101", "converted_to_parent_expense_id": "bad"}},
				{Field: "amount_minor", Reason: "Decimal typo vs recent $64", ProposedMinor: &fixAmt},
				{Field: "paid_by_user_id", Reason: "Usually Sam pays", ProposedString: h.sam.ID},
				{Field: "split_mode", Reason: "Personal purchase", ProposedString: "personal"},
				{Field: "expense_date", Reason: "Date typo", ProposedString: "2027-01-01"},
			},
		}, nil
	}

	rec := h.doJSON(t, http.MethodPost, url, map[string]any{
		"mode":                        "create",
		"payee":                       "Trader Joes",
		"description":                 "Weekly groceries",
		"expense_date":                "2027-01-02",
		"amount_minor":                640000,
		"paid_by_user_id":             h.alex.ID,
		"category":                    "Other",
		"tags":                        []string{"weekly"},
		"icon":                        "🧾",
		"metadata":                    map[string]string{"note": "quick run", "converted_to_refund_id": "strip-me"},
		"already_shown_duplicate_ids": []string{dupExp.ID},
	}, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("ai-review create = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	assertPrivateNoStoreHeaders(t, rec.Header(), "ai-review")

	var resp api.AIReviewExpenseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Status != "ok" {
		t.Fatalf("status = %q, want ok", resp.Status)
	}
	// dupExp filtered out by already_shown_duplicate_ids; only dupExp2 remains!
	if len(resp.Duplicates) != 1 || resp.Duplicates[0].ExpenseID != dupExp2.ID || resp.Duplicates[0].PaidByName != "Sam" {
		t.Fatalf("unexpected duplicates: %+v", resp.Duplicates)
	}
	if len(resp.Matches) != 2 {
		t.Fatalf("unexpected matches: %+v", resp.Matches)
	}
	if resp.Matches[0].Kind != "recurring_rule" || resp.Matches[0].TargetID != rr.ID || resp.Matches[0].Frequency != "monthly" {
		t.Fatalf("unexpected recurring match: %+v", resp.Matches[0])
	}
	if resp.Matches[1].Kind != "similar_expense" || resp.Matches[1].TargetID != similarExp.ID {
		t.Fatalf("unexpected similar match: %+v", resp.Matches[1])
	}
	if len(resp.ProposedChanges) != 9 {
		t.Fatalf("len(proposed_changes) = %d, want 9 (%+v)", len(resp.ProposedChanges), resp.ProposedChanges)
	}
	// Financial changes sorted first!
	if resp.ProposedChanges[0].Field != "amount_minor" || !resp.ProposedChanges[0].Financial || *resp.ProposedChanges[0].CurrentMinor != 640000 || *resp.ProposedChanges[0].ProposedMinor != 6400 {
		t.Fatalf("change[0] = %+v", resp.ProposedChanges[0])
	}
	if resp.ProposedChanges[1].Field != "paid_by_user_id" || !resp.ProposedChanges[1].Financial || resp.ProposedChanges[1].CurrentLabel != "Alex" || resp.ProposedChanges[1].ProposedLabel != "Sam" {
		t.Fatalf("change[1] = %+v", resp.ProposedChanges[1])
	}
	if resp.ProposedChanges[2].Field != "split_mode" || !resp.ProposedChanges[2].Financial || resp.ProposedChanges[2].CurrentString != "equal" || resp.ProposedChanges[2].ProposedString != "personal" {
		t.Fatalf("change[2] = %+v", resp.ProposedChanges[2])
	}
	if resp.ProposedChanges[3].Field != "payee" || resp.ProposedChanges[3].ProposedString != "Trader Joe's" {
		t.Fatalf("change[3] = %+v", resp.ProposedChanges[3])
	}
	if resp.ProposedChanges[8].Field != "expense_date" || resp.ProposedChanges[8].ProposedString != "2027-01-01" {
		t.Fatalf("change[8] = %+v", resp.ProposedChanges[8])
	}
	if resp.ProposedChanges[7].ProposedMetadata == nil {
		t.Fatalf("expected non-nil proposed_metadata")
	}
	if _, leaked := (*resp.ProposedChanges[7].ProposedMetadata)["converted_to_parent_expense_id"]; leaked {
		t.Fatalf("converted_to_* leaked in response metadata")
	}

	// has_items=true + split_mode=itemized suppresses amount_minor and split_mode.
	recItem := h.doJSON(t, http.MethodPost, url, map[string]any{
		"mode":            "create",
		"payee":           "Trader Joes",
		"expense_date":    "2027-01-02",
		"amount_minor":    640000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "itemized",
		"has_items":       true,
	}, alexCookie)
	if recItem.Code != http.StatusOK {
		t.Fatalf("ai-review itemized = %d, want 200", recItem.Code)
	}
	var itemResp api.AIReviewExpenseResponse
	if err := json.Unmarshal(recItem.Body.Bytes(), &itemResp); err != nil {
		t.Fatalf("decode itemized response: %v", err)
	}
	for _, ch := range itemResp.ProposedChanges {
		if ch.Field == "amount_minor" || ch.Field == "split_mode" {
			t.Fatalf("expected %s suppressed when has_items=true & itemized", ch.Field)
		}
	}

	// Update mode excludes exclude_expense_id from context.
	recUpd := h.doJSON(t, http.MethodPost, url, map[string]any{
		"mode":               "update",
		"exclude_expense_id": dupExp.ID,
		"payee":              "Trader Joe's",
		"expense_date":       "2027-01-01",
		"amount_minor":       6400,
	}, alexCookie)
	if recUpd.Code != http.StatusOK {
		t.Fatalf("ai-review update = %d, want 200", recUpd.Code)
	}
	lastReq := stub.calls[len(stub.calls)-1]
	for _, ex := range lastReq.RecentExpenses {
		if ex.ExpenseID == dupExp.ID {
			t.Fatalf("expected exclude_expense_id %q omitted from update context", dupExp.ID)
		}
	}
}

func TestAIReviewFailOpenAndBackendLogs(t *testing.T) {
	t.Run("unconfigured", func(t *testing.T) {
		h := newTestHarnessWithConfigure(t, "development", true, func(_ *sql.DB, _ *sqlc.Queries, deps *api.Deps) {
			deps.AIReviewer = nil
		})
		group := mustCreateGroup(t, h, "Household", []string{"sam@example.com"}, true, h.alex.ID)
		url := fmt.Sprintf("/api/groups/%s/expenses/ai-review", group.ID)
		cookie := h.sessionCookie(t, h.alex.ID)
		var resp api.AIReviewExpenseResponse
		logs := captureLogs(t, func() {
			rec := h.doJSON(t, http.MethodPost, url, map[string]any{
				"mode": "create", "payee": "Coffee", "expense_date": "2027-01-02", "amount_minor": 500,
			}, cookie)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		})
		if resp.Status != "unavailable" || len(resp.Duplicates) != 0 || len(resp.Matches) != 0 || len(resp.ProposedChanges) != 0 {
			t.Fatalf("unexpected response: %+v", resp)
		}
		if !strings.Contains(logs, "ai expense review unavailable") || !strings.Contains(logs, "unconfigured") {
			t.Fatalf("expected unconfigured backend log, got %q", logs)
		}
	})

	t.Run("provider error", func(t *testing.T) {
		stub := &stubAIReviewer{
			configured: true,
			fn: func(context.Context, aireview.ReviewRequest) (aireview.ReviewResult, error) {
				return aireview.ReviewResult{}, errors.New("upstream 502 bad gateway")
			},
		}
		h := newTestHarnessWithConfigure(t, "development", true, func(_ *sql.DB, _ *sqlc.Queries, deps *api.Deps) {
			deps.AIReviewer = stub
		})
		group := mustCreateGroup(t, h, "Household", []string{"sam@example.com"}, true, h.alex.ID)
		url := fmt.Sprintf("/api/groups/%s/expenses/ai-review", group.ID)
		cookie := h.sessionCookie(t, h.alex.ID)
		var resp api.AIReviewExpenseResponse
		logs := captureLogs(t, func() {
			rec := h.doJSON(t, http.MethodPost, url, map[string]any{
				"mode": "create", "payee": "Coffee", "expense_date": "2027-01-02", "amount_minor": 500,
			}, cookie)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		})
		if resp.Status != "unavailable" {
			t.Fatalf("status = %q, want unavailable", resp.Status)
		}
		if !strings.Contains(logs, "provider_error") || !strings.Contains(logs, "upstream 502") {
			t.Fatalf("expected provider_error log, got %q", logs)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		stub := &stubAIReviewer{
			configured: true,
			fn: func(context.Context, aireview.ReviewRequest) (aireview.ReviewResult, error) {
				return aireview.ReviewResult{}, context.DeadlineExceeded
			},
		}
		h := newTestHarnessWithConfigure(t, "development", true, func(_ *sql.DB, _ *sqlc.Queries, deps *api.Deps) {
			deps.AIReviewer = stub
		})
		group := mustCreateGroup(t, h, "Household", []string{"sam@example.com"}, true, h.alex.ID)
		url := fmt.Sprintf("/api/groups/%s/expenses/ai-review", group.ID)
		cookie := h.sessionCookie(t, h.alex.ID)
		var resp api.AIReviewExpenseResponse
		logs := captureLogs(t, func() {
			rec := h.doJSON(t, http.MethodPost, url, map[string]any{
				"mode": "create", "payee": "Coffee", "expense_date": "2027-01-02", "amount_minor": 500,
			}, cookie)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		})
		if resp.Status != "unavailable" {
			t.Fatalf("status = %q, want unavailable", resp.Status)
		}
		if !strings.Contains(logs, "deadline exceeded") {
			t.Fatalf("expected timeout log, got %q", logs)
		}
	})

	t.Run("rate limited", func(t *testing.T) {
		stub := &stubAIReviewer{configured: true}
		h := newTestHarnessWithConfigure(t, "development", true, func(_ *sql.DB, _ *sqlc.Queries, deps *api.Deps) {
			deps.AIReviewer = stub
		})
		group := mustCreateGroup(t, h, "Household", []string{"sam@example.com"}, true, h.alex.ID)
		url := fmt.Sprintf("/api/groups/%s/expenses/ai-review", group.ID)
		cookie := h.sessionCookie(t, h.alex.ID)
		body := map[string]any{
			"mode": "create", "payee": "Coffee", "expense_date": "2027-01-02", "amount_minor": 500,
		}
		for range 30 {
			rec := h.doJSON(t, http.MethodPost, url, body, cookie)
			if rec.Code != http.StatusOK {
				t.Fatalf("warmup status = %d, want 200", rec.Code)
			}
		}
		var resp api.AIReviewExpenseResponse
		logs := captureLogs(t, func() {
			rec := h.doJSON(t, http.MethodPost, url, body, cookie)
			if rec.Code != http.StatusOK {
				t.Fatalf("rate limited status = %d, want 200", rec.Code)
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		})
		if resp.Status != "unavailable" {
			t.Fatalf("status = %q, want unavailable", resp.Status)
		}
		if !strings.Contains(logs, "rate_limited") {
			t.Fatalf("expected rate_limited log, got %q", logs)
		}
	})

	t.Run("quota exhausted", func(t *testing.T) {
		stub := &stubAIReviewer{configured: true}
		h := newTestHarnessWithConfigure(t, "development", true, func(_ *sql.DB, _ *sqlc.Queries, deps *api.Deps) {
			deps.AIReviewer = stub
			deps.Quota = &api.QuotaConfig{
				GeminiUserHourlyLimit:  1,
				GeminiUserDailyLimit:   10,
				GeminiGlobalDailyLimit: 10,
			}
		})
		group := mustCreateGroup(t, h, "Household", []string{"sam@example.com"}, true, h.alex.ID)
		url := fmt.Sprintf("/api/groups/%s/expenses/ai-review", group.ID)
		cookie := h.sessionCookie(t, h.alex.ID)
		body := map[string]any{
			"mode": "create", "payee": "Coffee", "expense_date": "2027-01-02", "amount_minor": 500,
		}
		_ = h.doJSON(t, http.MethodPost, url, body, cookie)
		var resp api.AIReviewExpenseResponse
		logs := captureLogs(t, func() {
			rec := h.doJSON(t, http.MethodPost, url, body, cookie)
			if rec.Code != http.StatusOK {
				t.Fatalf("quota status = %d, want 200", rec.Code)
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		})
		if resp.Status != "unavailable" {
			t.Fatalf("status = %q, want unavailable", resp.Status)
		}
		if !strings.Contains(logs, "quota_user_hourly") {
			t.Fatalf("expected quota_user_hourly log, got %q", logs)
		}
	})

	t.Run("busy semaphore", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		stub := &stubAIReviewer{
			configured: true,
			fn: func(context.Context, aireview.ReviewRequest) (aireview.ReviewResult, error) {
				select {
				case started <- struct{}{}:
				default:
				}
				<-release
				return aireview.ReviewResult{}, nil
			},
		}
		h := newTestHarnessWithConfigure(t, "development", true, func(_ *sql.DB, _ *sqlc.Queries, deps *api.Deps) {
			deps.AIReviewer = stub
		})
		group := mustCreateGroup(t, h, "Household", []string{"sam@example.com"}, true, h.alex.ID)
		url := fmt.Sprintf("/api/groups/%s/expenses/ai-review", group.ID)
		cookie := h.sessionCookie(t, h.alex.ID)
		body := map[string]any{
			"mode": "create", "payee": "Coffee", "expense_date": "2027-01-02", "amount_minor": 500,
		}
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = h.doJSON(t, http.MethodPost, url, body, cookie)
			}()
		}
		for range 4 {
			<-started
		}
		var resp api.AIReviewExpenseResponse
		logs := captureLogs(t, func() {
			rec := h.doJSON(t, http.MethodPost, url, body, cookie)
			if rec.Code != http.StatusOK {
				t.Fatalf("busy status = %d, want 200", rec.Code)
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		})
		close(release)
		wg.Wait()
		if resp.Status != "unavailable" || !strings.Contains(logs, "busy") {
			t.Fatalf("expected busy unavailable, got resp=%+v logs=%q", resp, logs)
		}
	})
}

func TestAIReviewMetadataBoundsEmptyClearRecurringCapAndQuotaOrder(t *testing.T) {
	stub := &stubAIReviewer{configured: true}
	h := newTestHarnessWithConfigure(t, "development", true, func(_ *sql.DB, _ *sqlc.Queries, deps *api.Deps) {
		deps.AIReviewer = stub
		deps.Quota = &api.QuotaConfig{
			GeminiUserHourlyLimit:  1,
			GeminiUserDailyLimit:   10,
			GeminiGlobalDailyLimit: 10,
		}
	})
	group := mustCreateGroup(t, h, "Household", []string{"sam@example.com"}, true, h.alex.ID)
	otherGroup := mustCreateGroup(t, h, "JordanOnly", nil, false, h.jordan.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)
	url := fmt.Sprintf("/api/groups/%s/expenses/ai-review", group.ID)

	// Membership 403 must NOT consume Gemini quota.
	forbRec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/ai-review", otherGroup.ID), map[string]any{
		"mode": "create", "payee": "Coffee", "expense_date": "2027-01-02", "amount_minor": 500,
	}, alexCookie)
	if forbRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on other group, got %d", forbRec.Code)
	}

	// Metadata bounds validation (422 before hitting AI).
	tooMany := make(map[string]string, 31)
	for i := range 31 {
		tooMany[fmt.Sprintf("k%d", i)] = "v"
	}
	for _, tc := range []struct {
		name string
		meta map[string]string
	}{
		{"too many entries", tooMany},
		{"key too long", map[string]string{strings.Repeat("k", 65): "v"}},
		{"value too long", map[string]string{"k": strings.Repeat("v", 501)}},
		{"control char value", map[string]string{"k": "bad\x07val"}},
		{"duplicate trimmed key", map[string]string{"k": "1", " k ": "2"}},
	} {
		rec := h.doJSON(t, http.MethodPost, url, map[string]any{
			"mode": "create", "payee": "Coffee", "expense_date": "2027-01-02", "amount_minor": 500, "metadata": tc.meta,
		}, alexCookie)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: status = %d, want 422 (body=%s)", tc.name, rec.Code, rec.Body.String())
		}
	}

	// Seed 30 recurring rules and verify only 25 reach AIReviewer.
	for i := range 30 {
		rrRec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring", group.ID), map[string]any{
			"payee":           fmt.Sprintf("Sub %02d", i),
			"amount_minor":    1000,
			"paid_by_user_id": h.alex.ID,
			"frequency":       "monthly",
			"next_run_date":   "2027-02-01",
		}, alexCookie)
		if rrRec.Code != http.StatusCreated && rrRec.Code != http.StatusOK {
			t.Fatalf("seed recurring %d failed: %d %s", i, rrRec.Code, rrRec.Body.String())
		}
	}

	// Empty proposed_tags and proposed_metadata must remain present in raw JSON ([] and {}).
	stub.fn = func(_ context.Context, req aireview.ReviewRequest) (aireview.ReviewResult, error) {
		if len(req.RecurringRules) != aireview.DefaultMaxContextRecurringRules {
			t.Errorf("recurring rules sent = %d, want %d", len(req.RecurringRules), aireview.DefaultMaxContextRecurringRules)
		}
		return aireview.ReviewResult{
			ProposedChanges: []aireview.MetadataChange{
				{Field: "tags", Reason: "Clear tags", ProposedTags: []string{}},
				{Field: "metadata", Reason: "Clear meta", ProposedMetadata: map[string]string{}},
			},
		}, nil
	}
	rec := h.doJSON(t, http.MethodPost, url, map[string]any{
		"mode":         "create",
		"payee":        "Coffee",
		"expense_date": "2027-01-02",
		"amount_minor": 500,
		"tags":         []string{"temp"},
		"metadata":     map[string]string{"note": "temp"},
	}, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("ai-review ok = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	bodyStr := rec.Body.String()
	if !strings.Contains(bodyStr, `"status":"ok"`) {
		t.Fatalf("expected status ok (403 must not burn quota), got %s", bodyStr)
	}
	if !strings.Contains(bodyStr, `"proposed_tags":[]`) {
		t.Fatalf("expected empty proposed_tags preserved in JSON, got %s", bodyStr)
	}
	if !strings.Contains(bodyStr, `"proposed_metadata":{}`) {
		t.Fatalf("expected empty proposed_metadata preserved in JSON, got %s", bodyStr)
	}
}
