package api_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
)

func fetchActivityLogs(t *testing.T, h *testHarness, groupID string, cookie *http.Cookie) []api.ActivityLogDTO {
	t.Helper()
	rec := h.doJSON(t, http.MethodGet, "/api/groups/"+groupID+"/activity", nil, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /activity = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var payload struct {
		Activities []api.ActivityLogDTO `json:"activities"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&payload); err != nil {
		t.Fatalf("decode activity response: %v", err)
	}
	return payload.Activities
}

func TestDefaultSplitActivityLogAndAuth(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	createRec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
		"name":       "Apartment",
		"member_ids": []string{h.sam.ID},
	}, alexCookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create group = %d, want 201 (body=%s)", createRec.Code, createRec.Body.String())
	}
	var group api.GroupDetailDTO
	if err := json.NewDecoder(createRec.Body).Decode(&group); err != nil {
		t.Fatalf("decode group: %v", err)
	}

	// Unauthenticated -> 401
	unauthRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+group.ID+"/default-split", map[string]any{
		"default_split_mode":   "percent",
		"default_split_config": map[string]any{"percents": map[string]float64{h.alex.ID: 60, h.sam.ID: 40}},
	}, nil)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth PATCH default-split = %d, want 401", unauthRec.Code)
	}

	// Non-member -> 403
	nonMemberRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+group.ID+"/default-split", map[string]any{
		"default_split_mode":   "percent",
		"default_split_config": map[string]any{"percents": map[string]float64{h.alex.ID: 60, h.sam.ID: 40}},
	}, jordanCookie)
	if nonMemberRec.Code != http.StatusForbidden {
		t.Fatalf("non-member PATCH default-split = %d, want 403", nonMemberRec.Code)
	}

	// Invalid percent sum -> 422 writes 0 logs
	invalidRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+group.ID+"/default-split", map[string]any{
		"default_split_mode":   "percent",
		"default_split_config": map[string]any{"percents": map[string]float64{h.alex.ID: 60, h.sam.ID: 30}},
	}, alexCookie)
	if invalidRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid PATCH default-split = %d, want 422 (body=%s)", invalidRec.Code, invalidRec.Body.String())
	}

	// No-op: group starts equal with implicit all members; explicit all members should not log.
	noopRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+group.ID+"/default-split", map[string]any{
		"default_split_mode":   "equal",
		"default_split_config": map[string]any{"participants": []string{h.alex.ID, h.sam.ID}},
	}, alexCookie)
	if noopRec.Code != http.StatusOK {
		t.Fatalf("no-op PATCH default-split = %d, want 200 (body=%s)", noopRec.Code, noopRec.Body.String())
	}
	if logs := fetchActivityLogs(t, h, group.ID, alexCookie); len(logs) != 0 {
		t.Fatalf("expected 0 activity logs after invalid/no-op/unauthorized calls, got %d: %+v", len(logs), logs)
	}

	// Change equal -> percent (60/40)
	pctRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+group.ID+"/default-split", map[string]any{
		"default_split_mode": "percent",
		"default_split_config": map[string]any{
			"percents": map[string]float64{h.alex.ID: 60, h.sam.ID: 40},
		},
	}, alexCookie)
	if pctRec.Code != http.StatusOK {
		t.Fatalf("percent PATCH default-split = %d, want 200 (body=%s)", pctRec.Code, pctRec.Body.String())
	}

	logs := fetchActivityLogs(t, h, group.ID, samCookie)
	if len(logs) != 1 {
		t.Fatalf("expected 1 activity log after percent change, got %d", len(logs))
	}
	entry := logs[0]
	if entry.EntityType != "group" || entry.EntityID != group.ID {
		t.Fatalf("unexpected entity: type=%q id=%q", entry.EntityType, entry.EntityID)
	}
	if entry.Action != "default_split_updated" {
		t.Fatalf("action = %q, want default_split_updated", entry.Action)
	}
	if entry.ActorUserID != h.alex.ID || entry.ActorName != "Alex" {
		t.Fatalf("unexpected actor: id=%q name=%q", entry.ActorUserID, entry.ActorName)
	}
	wantSummary := "Alex changed default split from equal (all members) to percent (Alex 60%, Sam 40%)"
	if entry.Summary != wantSummary {
		t.Fatalf("summary = %q, want %q", entry.Summary, wantSummary)
	}

	var beforeState, afterState struct {
		DefaultSplitMode   string                    `json:"default_split_mode"`
		DefaultSplitConfig api.DefaultSplitConfigDTO `json:"default_split_config"`
	}
	if err := json.Unmarshal([]byte(entry.BeforeJSON), &beforeState); err != nil {
		t.Fatalf("unmarshal before_json: %v (raw=%s)", err, entry.BeforeJSON)
	}
	if err := json.Unmarshal([]byte(entry.AfterJSON), &afterState); err != nil {
		t.Fatalf("unmarshal after_json: %v (raw=%s)", err, entry.AfterJSON)
	}
	if beforeState.DefaultSplitMode != "equal" {
		t.Fatalf("before mode = %q, want equal", beforeState.DefaultSplitMode)
	}
	if afterState.DefaultSplitMode != "percent" || afterState.DefaultSplitConfig.Percents[h.alex.ID] != 60 || afterState.DefaultSplitConfig.Percents[h.sam.ID] != 40 {
		t.Fatalf("unexpected after state: %+v", afterState)
	}

	// Repeating identical percent update should not create a duplicate activity log.
	noopPctRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+group.ID+"/default-split", map[string]any{
		"default_split_mode": "percent",
		"default_split_config": map[string]any{
			"percents": map[string]float64{h.alex.ID: 60, h.sam.ID: 40},
		},
	}, samCookie)
	if noopPctRec.Code != http.StatusOK {
		t.Fatalf("no-op percent PATCH = %d, want 200 (body=%s)", noopPctRec.Code, noopPctRec.Body.String())
	}
	if logs = fetchActivityLogs(t, h, group.ID, alexCookie); len(logs) != 1 {
		t.Fatalf("expected still 1 activity log after identical percent update, got %d", len(logs))
	}

	// Missing zero key vs explicit 0 in percent map should be treated as equal (no-op).
	pct100Omitted := h.doJSON(t, http.MethodPatch, "/api/groups/"+group.ID+"/default-split", map[string]any{
		"default_split_mode": "percent",
		"default_split_config": map[string]any{
			"percents": map[string]float64{h.alex.ID: 100},
		},
	}, alexCookie)
	if pct100Omitted.Code != http.StatusOK {
		t.Fatalf("percent 100 omitted PATCH = %d, want 200 (body=%s)", pct100Omitted.Code, pct100Omitted.Body.String())
	}
	pct100ExplicitZero := h.doJSON(t, http.MethodPatch, "/api/groups/"+group.ID+"/default-split", map[string]any{
		"default_split_mode": "percent",
		"default_split_config": map[string]any{
			"percents": map[string]float64{h.alex.ID: 100, h.sam.ID: 0},
		},
	}, samCookie)
	if pct100ExplicitZero.Code != http.StatusOK {
		t.Fatalf("percent 100 explicit zero PATCH = %d, want 200 (body=%s)", pct100ExplicitZero.Code, pct100ExplicitZero.Body.String())
	}
	if logs = fetchActivityLogs(t, h, group.ID, alexCookie); len(logs) != 2 {
		t.Fatalf("expected 2 logs (explicit zero key should be a no-op), got %d: %+v", len(logs), logs)
	}

	// Change percent -> shares (2:1), then repeat identical shares (no-op).
	sharesRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+group.ID+"/default-split", map[string]any{
		"default_split_mode": "shares",
		"default_split_config": map[string]any{
			"shares": map[string]float64{h.alex.ID: 2, h.sam.ID: 1},
		},
	}, samCookie)
	if sharesRec.Code != http.StatusOK {
		t.Fatalf("shares PATCH = %d, want 200 (body=%s)", sharesRec.Code, sharesRec.Body.String())
	}
	logs = fetchActivityLogs(t, h, group.ID, alexCookie)
	if len(logs) != 3 {
		t.Fatalf("expected 3 activity logs after shares update, got %d", len(logs))
	}
	if logs[0].Summary != "Sam changed default split from percent (Alex 100%) to shares (Alex 2, Sam 1)" {
		t.Fatalf("unexpected shares summary: %q", logs[0].Summary)
	}
	sharesNoop := h.doJSON(t, http.MethodPatch, "/api/groups/"+group.ID+"/default-split", map[string]any{
		"default_split_mode": "shares",
		"default_split_config": map[string]any{
			"shares": map[string]float64{h.sam.ID: 1, h.alex.ID: 2},
		},
	}, alexCookie)
	if sharesNoop.Code != http.StatusOK {
		t.Fatalf("shares no-op PATCH = %d, want 200 (body=%s)", sharesNoop.Code, sharesNoop.Body.String())
	}
	if logs = fetchActivityLogs(t, h, group.ID, alexCookie); len(logs) != 3 {
		t.Fatalf("expected still 3 logs after identical shares update, got %d", len(logs))
	}

	// Add Jordan so equal subset [Alex, Sam] differs from all members [Alex, Jordan, Sam].
	if addRec := h.doJSON(t, http.MethodPost, "/api/groups/"+group.ID+"/members", map[string]any{
		"email": h.jordan.Email,
	}, alexCookie); addRec.Code != http.StatusOK {
		t.Fatalf("add jordan = %d, want 200 (body=%s)", addRec.Code, addRec.Body.String())
	}
	eqAllRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+group.ID+"/default-split", map[string]any{
		"default_split_mode":   "equal",
		"default_split_config": map[string]any{},
	}, alexCookie)
	if eqAllRec.Code != http.StatusOK {
		t.Fatalf("equal all PATCH = %d, want 200 (body=%s)", eqAllRec.Code, eqAllRec.Body.String())
	}
	eqSubsetRec := h.doJSON(t, http.MethodPatch, "/api/groups/"+group.ID+"/default-split", map[string]any{
		"default_split_mode":   "equal",
		"default_split_config": map[string]any{"participants": []string{h.alex.ID, h.sam.ID}},
	}, alexCookie)
	if eqSubsetRec.Code != http.StatusOK {
		t.Fatalf("equal subset PATCH = %d, want 200 (body=%s)", eqSubsetRec.Code, eqSubsetRec.Body.String())
	}
	logs = fetchActivityLogs(t, h, group.ID, alexCookie)
	if len(logs) != 5 {
		t.Fatalf("expected 5 logs after equal all + equal subset, got %d", len(logs))
	}
	if logs[0].Summary != "Alex changed default split from equal (all members) to equal (Alex, Sam)" {
		t.Fatalf("unexpected equal subset summary: %q", logs[0].Summary)
	}
	// Reordered participants list is a no-op.
	eqSubsetReordered := h.doJSON(t, http.MethodPatch, "/api/groups/"+group.ID+"/default-split", map[string]any{
		"default_split_mode":   "equal",
		"default_split_config": map[string]any{"participants": []string{h.sam.ID, h.alex.ID}},
	}, samCookie)
	if eqSubsetReordered.Code != http.StatusOK {
		t.Fatalf("reordered subset PATCH = %d, want 200 (body=%s)", eqSubsetReordered.Code, eqSubsetReordered.Body.String())
	}
	if logs = fetchActivityLogs(t, h, group.ID, alexCookie); len(logs) != 5 {
		t.Fatalf("expected still 5 logs after reordered participant no-op, got %d", len(logs))
	}
}

func TestRecurringCreatedActivityIncludesSourceExpenseID(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)

	createRec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
		"name":       "House",
		"member_ids": []string{h.sam.ID},
	}, alexCookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create group = %d, want 201", createRec.Code)
	}
	var group api.GroupDetailDTO
	if err := json.NewDecoder(createRec.Body).Decode(&group); err != nil {
		t.Fatalf("decode group: %v", err)
	}

	expRec := h.doJSON(t, http.MethodPost, "/api/groups/"+group.ID+"/expenses", map[string]any{
		"description":     "Fiber Internet",
		"expense_date":    "2026-12-15",
		"amount_cents":    8000,
		"paid_by_user_id": h.alex.ID,
		"repeat_monthly":  true,
		"tags":            []string{"utilities"},
	}, alexCookie)
	if expRec.Code != http.StatusCreated {
		t.Fatalf("create repeat expense = %d, want 201 (body=%s)", expRec.Code, expRec.Body.String())
	}
	var exp api.ExpenseDetailDTO
	if err := json.NewDecoder(expRec.Body).Decode(&exp); err != nil {
		t.Fatalf("decode expense: %v", err)
	}
	if exp.RecurringRuleID == "" {
		t.Fatal("expected recurring_rule_id to be populated")
	}

	// Standalone recurring rule should omit source_expense_id.
	standaloneRec := h.doJSON(t, http.MethodPost, "/api/groups/"+group.ID+"/recurring", map[string]any{
		"description":     "Water Bill",
		"amount_cents":    4200,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "default",
		"day_of_month":    5,
		"next_run_date":   "2027-01-05",
	}, alexCookie)
	if standaloneRec.Code != http.StatusCreated {
		t.Fatalf("create standalone recurring = %d, want 201 (body=%s)", standaloneRec.Code, standaloneRec.Body.String())
	}
	var standalone api.RecurringRuleDTO
	if err := json.NewDecoder(standaloneRec.Body).Decode(&standalone); err != nil {
		t.Fatalf("decode standalone recurring: %v", err)
	}

	logs := fetchActivityLogs(t, h, group.ID, alexCookie)
	var expRecLog, standaloneRecLog *api.ActivityLogDTO
	for i := range logs {
		if logs[i].Action == "recurring_created" && logs[i].EntityID == exp.RecurringRuleID {
			expRecLog = &logs[i]
		}
		if logs[i].Action == "recurring_created" && logs[i].EntityID == standalone.ID {
			standaloneRecLog = &logs[i]
		}
	}
	if expRecLog == nil {
		t.Fatalf("expected recurring_created activity log for expense rule, got %+v", logs)
	}
	if expRecLog.EntityType != "recurring" {
		t.Fatalf("entity_type = %q, want recurring", expRecLog.EntityType)
	}

	var payload struct {
		ID              string   `json:"id"`
		GroupID         string   `json:"group_id"`
		SourceExpenseID string   `json:"source_expense_id"`
		Description     string   `json:"description"`
		AmountCents     int64    `json:"amount_cents"`
		PaidByUserID    string   `json:"paid_by_user_id"`
		PaidByName      string   `json:"paid_by_name"`
		SplitMode       string   `json:"split_mode"`
		Tags            []string `json:"tags"`
		Active          bool     `json:"active"`
		DayOfMonth      int      `json:"day_of_month"`
		NextRunDate     string   `json:"next_run_date"`
	}
	if err := json.Unmarshal([]byte(expRecLog.AfterJSON), &payload); err != nil {
		t.Fatalf("unmarshal recurring after_json: %v (raw=%s)", err, expRecLog.AfterJSON)
	}
	if payload.SourceExpenseID != exp.ID {
		t.Fatalf("source_expense_id = %q, want %q", payload.SourceExpenseID, exp.ID)
	}
	if payload.ID != exp.RecurringRuleID || payload.GroupID != group.ID {
		t.Fatalf("embedded rule IDs mismatch: %+v", payload)
	}
	if payload.PaidByUserID != h.alex.ID || payload.PaidByName != "Alex" || !payload.Active || payload.SplitMode != "default" {
		t.Fatalf("embedded RecurringRuleDTO fields mismatch: %+v", payload)
	}
	if !slices.Equal(payload.Tags, []string{"utilities"}) {
		t.Fatalf("tags = %v, want [utilities]", payload.Tags)
	}
	if payload.Description != "Fiber Internet" || payload.AmountCents != 8000 || payload.DayOfMonth != 15 || payload.NextRunDate != "2027-01-15" {
		t.Fatalf("unexpected recurring payload: %+v", payload)
	}

	if standaloneRecLog == nil {
		t.Fatalf("expected recurring_created activity log for standalone rule, got %+v", logs)
	}
	var standaloneRaw map[string]any
	if err := json.Unmarshal([]byte(standaloneRecLog.AfterJSON), &standaloneRaw); err != nil {
		t.Fatalf("unmarshal standalone after_json: %v", err)
	}
	if _, exists := standaloneRaw["source_expense_id"]; exists {
		t.Fatalf("standalone recurring log should omit source_expense_id, got %+v", standaloneRaw)
	}
}

func TestSettlementAndInviteActivityLogsStructuredAndSecretFree(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	createRec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
		"name":       "Loft",
		"member_ids": []string{h.sam.ID},
	}, alexCookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create group = %d, want 201", createRec.Code)
	}
	var group api.GroupDetailDTO
	if err := json.NewDecoder(createRec.Body).Decode(&group); err != nil {
		t.Fatalf("decode group: %v", err)
	}

	// Create invite and accept as Jordan; ensure raw token and its SHA-256 digest never enter activity logs.
	invRec := h.doJSON(t, http.MethodPost, "/api/groups/"+group.ID+"/invites", nil, alexCookie)
	if invRec.Code != http.StatusCreated {
		t.Fatalf("create invite = %d, want 201 (body=%s)", invRec.Code, invRec.Body.String())
	}
	var inv api.GroupInviteCreatedDTO
	if err := json.NewDecoder(invRec.Body).Decode(&inv); err != nil {
		t.Fatalf("decode invite: %v", err)
	}
	sum := sha256.Sum256([]byte(inv.Token))
	tokenHash := hex.EncodeToString(sum[:])

	accRec := h.doJSON(t, http.MethodPost, "/api/invites/"+inv.Token+"/accept", nil, jordanCookie)
	if accRec.Code != http.StatusOK {
		t.Fatalf("accept invite = %d, want 200 (body=%s)", accRec.Code, accRec.Body.String())
	}

	// Create an expense between Alex and Sam ($90 -> Sam owes Alex $45).
	expRec := h.doJSON(t, http.MethodPost, "/api/groups/"+group.ID+"/expenses", map[string]any{
		"description":     "Dinner",
		"expense_date":    "2026-12-20",
		"amount_cents":    9000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	}, alexCookie)
	if expRec.Code != http.StatusCreated {
		t.Fatalf("create expense = %d, want 201 (body=%s)", expRec.Code, expRec.Body.String())
	}

	// Full settlement ($45) -> zeroes both Alex and Sam balances and stamps Alex: C1, Sam: C1.
	setRec := h.doJSON(t, http.MethodPost, "/api/groups/"+group.ID+"/settlements", map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_cents": 4500,
		"method":       "venmo",
		"settled_date": "2026-12-21",
		"note":         "Thanks for dinner",
	}, samCookie)
	if setRec.Code != http.StatusCreated {
		t.Fatalf("create settlement = %d, want 201 (body=%s)", setRec.Code, setRec.Body.String())
	}
	var fullOut struct {
		Settlement api.SettlementDTO `json:"settlement"`
	}
	if err := json.NewDecoder(setRec.Body).Decode(&fullOut); err != nil {
		t.Fatalf("decode full settlement: %v", err)
	}

	// Separate expense and partial settlement for Jordan ($10 of $25) -> no checkpoints stamped; JSON must omit "checkpoints".
	exp2Rec := h.doJSON(t, http.MethodPost, "/api/groups/"+group.ID+"/expenses", map[string]any{
		"description":     "Coffee",
		"expense_date":    "2026-12-22",
		"amount_cents":    5000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.jordan.ID},
	}, alexCookie)
	if exp2Rec.Code != http.StatusCreated {
		t.Fatalf("create second expense = %d, want 201 (body=%s)", exp2Rec.Code, exp2Rec.Body.String())
	}
	partialRec := h.doJSON(t, http.MethodPost, "/api/groups/"+group.ID+"/settlements", map[string]any{
		"from_user_id": h.jordan.ID,
		"to_user_id":   h.alex.ID,
		"amount_cents": 1000,
		"method":       "cash",
		"settled_date": "2026-12-22",
		"note":         "Partial cash",
	}, jordanCookie)
	if partialRec.Code != http.StatusCreated {
		t.Fatalf("create partial settlement = %d, want 201 (body=%s)", partialRec.Code, partialRec.Body.String())
	}
	var partialOut struct {
		Settlement api.SettlementDTO `json:"settlement"`
	}
	if err := json.NewDecoder(partialRec.Body).Decode(&partialOut); err != nil {
		t.Fatalf("decode partial settlement: %v", err)
	}

	logs := fetchActivityLogs(t, h, group.ID, alexCookie)
	var sawInviteCreated, sawMemberJoined bool
	var partialLog, settled *api.ActivityLogDTO
	for i := range logs {
		l := logs[i]
		for _, field := range []string{l.Summary, l.BeforeJSON, l.AfterJSON} {
			if strings.Contains(field, inv.Token) || strings.Contains(field, tokenHash) {
				t.Fatalf("invite token or hash leaked into activity log: %+v", l)
			}
		}
		switch l.Action {
		case "invite_created":
			sawInviteCreated = true
		case "member_joined":
			sawMemberJoined = true
		case "settled":
			if l.EntityID == partialOut.Settlement.ID {
				partialLog = &logs[i]
			}
			if l.EntityID == fullOut.Settlement.ID {
				settled = &logs[i]
			}
		}
	}
	if !sawInviteCreated || !sawMemberJoined {
		t.Fatalf("expected both invite_created (%v) and member_joined (%v) logs", sawInviteCreated, sawMemberJoined)
	}
	if partialLog == nil {
		t.Fatalf("expected partial settled activity log, got %+v", logs)
	}
	var partialRaw map[string]any
	if err := json.Unmarshal([]byte(partialLog.AfterJSON), &partialRaw); err != nil {
		t.Fatalf("unmarshal partial settlement after_json: %v", err)
	}
	if _, exists := partialRaw["checkpoints"]; exists {
		t.Fatalf("partial settlement should omit checkpoints key, got %+v", partialRaw)
	}

	if settled == nil {
		t.Fatalf("expected full settled activity log, got %+v", logs)
	}
	var payload struct {
		SettlementID string   `json:"settlement_id"`
		FromUserID   string   `json:"from_user_id"`
		FromName     string   `json:"from_name"`
		ToUserID     string   `json:"to_user_id"`
		ToName       string   `json:"to_name"`
		AmountCents  int64    `json:"amount_cents"`
		Method       string   `json:"method"`
		SettledDate  string   `json:"settled_date"`
		Note         string   `json:"note"`
		Checkpoints  []string `json:"checkpoints"`
	}
	if err := json.Unmarshal([]byte(settled.AfterJSON), &payload); err != nil {
		t.Fatalf("unmarshal settlement after_json: %v (raw=%s)", err, settled.AfterJSON)
	}
	if payload.SettlementID != fullOut.Settlement.ID {
		t.Fatalf("settlement_id = %q, want %q", payload.SettlementID, fullOut.Settlement.ID)
	}
	if payload.FromName != "Sam" || payload.ToName != "Alex" || payload.AmountCents != 4500 || payload.Method != "venmo" || payload.SettledDate != "2026-12-21" || payload.Note != "Thanks for dinner" {
		t.Fatalf("unexpected settlement payload: %+v", payload)
	}
	wantCPs := []string{"Alex: C1", "Sam: C1"}
	if !slices.Equal(payload.Checkpoints, wantCPs) {
		t.Fatalf("checkpoints = %v, want %v", payload.Checkpoints, wantCPs)
	}
}
