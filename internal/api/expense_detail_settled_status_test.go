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
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func mustGetExpenseDetailRaw(t *testing.T, h *testHarness, groupID, expenseID string, cookie *http.Cookie) (api.ExpenseDetailDTO, map[string]any) {
	t.Helper()
	rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", groupID, expenseID), nil, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("get expense %s = %d, want 200 (body=%s)", expenseID, rec.Code, rec.Body.String())
	}
	raw := rec.Body.Bytes()
	var out api.ExpenseDetailDTO
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode expense %s: %v", expenseID, err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode raw expense map %s: %v", expenseID, err)
	}
	return out, m
}

func mustGetExpenseDetail(t *testing.T, h *testHarness, groupID, expenseID string, cookie *http.Cookie) api.ExpenseDetailDTO {
	t.Helper()
	out, _ := mustGetExpenseDetailRaw(t, h, groupID, expenseID, cookie)
	return out
}

func settledHistoryEntries(entries []api.HistoryEntryDTO) []api.HistoryEntryDTO {
	var out []api.HistoryEntryDTO
	for _, h := range entries {
		if h.Event == "settled" {
			out = append(out, h)
		}
	}
	return out
}

func TestExpenseDetailParticipantSettlementStatus(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	g := mustCreateGroup(t, h, "Settlement Status Group", []string{"sam@example.com", "jordan@example.com"}, true, h.alex.ID)

	pat, err := h.queries.CreateStubUser(ctx, sqlc.CreateStubUserParams{
		ID:        "u_pat_stub",
		Email:     "stub+u_pat_stub@stub.splitledger.local",
		Name:      "Pat",
		CreatedAt: db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create stub user pat: %v", err)
	}
	if err := h.queries.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
		GroupID:  g.ID,
		UserID:   pat.ID,
		Role:     "member",
		JoinedAt: db.NowRFC3339(),
	}); err != nil {
		t.Fatalf("add pat to group: %v", err)
	}

	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	// 1. Two-member expense between Sam and Jordan (Alex is a non-participant viewer).
	exp2 := mustCreateExpense(t, h, g.ID, h.sam.ID, map[string]any{
		"description":     "Concert tickets",
		"expense_date":    "2026-12-10",
		"amount_minor":    6000,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
		"participants":    []string{h.sam.ID, h.jordan.ID},
	})

	// Unsettled: non-participant sees open and settled_participant_names omitted from raw JSON.
	openNonPart, openRaw := mustGetExpenseDetailRaw(t, h, g.ID, exp2.ID, alexCookie)
	if openNonPart.CallerIsParticipant {
		t.Fatalf("expected caller_is_participant=false for Alex, got true")
	}
	if openNonPart.SettlementStatus != "open" {
		t.Fatalf("settlement_status = %q, want open", openNonPart.SettlementStatus)
	}
	if openNonPart.LatestSnapshot != nil {
		t.Fatalf("expected latest_snapshot=nil for non-participant, got %+v", openNonPart.LatestSnapshot)
	}
	if len(openNonPart.SettledParticipantNames) != 0 {
		t.Fatalf("settled_participant_names = %v, want empty", openNonPart.SettledParticipantNames)
	}
	if _, exists := openRaw["settled_participant_names"]; exists {
		t.Fatalf("expected settled_participant_names to be omitted from raw JSON when open, got %v", openRaw["settled_participant_names"])
	}
	if !slices.Equal(openNonPart.OpenParticipantNames, []string{"Jordan", "Sam"}) {
		t.Fatalf("open_participant_names = %v, want [Jordan Sam]", openNonPart.OpenParticipantNames)
	}
	if got := settledHistoryEntries(openNonPart.History); len(got) != 0 {
		t.Fatalf("expected 0 settled history entries for open expense, got %+v", got)
	}

	// Unsettled: participant sees open with existing behavior.
	openPart := mustGetExpenseDetail(t, h, g.ID, exp2.ID, samCookie)
	if !openPart.CallerIsParticipant {
		t.Fatalf("expected caller_is_participant=true for Sam, got false")
	}
	if openPart.SettlementStatus != "open" {
		t.Fatalf("participant settlement_status = %q, want open", openPart.SettlementStatus)
	}
	if openPart.LatestSnapshot != nil {
		t.Fatalf("expected latest_snapshot=nil for open participant, got %+v", openPart.LatestSnapshot)
	}

	// 2. Jordan settles $30 to Sam -> both Sam and Jordan get checkpoints/snapshots (C1).
	rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.jordan.ID,
		"to_user_id":   h.sam.ID,
		"amount_minor": 3000,
		"method":       "venmo",
		"settled_date": "2026-12-12",
	}, jordanCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("settle jordan->sam = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}

	// Non-participant sees settled + participant settled entries in history, open_participant_names omitted, latest_snapshot == nil.
	settledNonPart, settledRaw := mustGetExpenseDetailRaw(t, h, g.ID, exp2.ID, alexCookie)
	if settledNonPart.CallerIsParticipant {
		t.Fatalf("expected caller_is_participant=false for Alex, got true")
	}
	if settledNonPart.SettlementStatus != "settled" {
		t.Fatalf("settlement_status = %q, want settled", settledNonPart.SettlementStatus)
	}
	if settledNonPart.LatestSnapshot != nil {
		t.Fatalf("expected latest_snapshot=nil for non-participant, got %+v", settledNonPart.LatestSnapshot)
	}
	if !slices.Equal(settledNonPart.SettledParticipantNames, []string{"Jordan", "Sam"}) {
		t.Fatalf("settled_participant_names = %v, want [Jordan Sam]", settledNonPart.SettledParticipantNames)
	}
	if len(settledNonPart.OpenParticipantNames) != 0 {
		t.Fatalf("open_participant_names = %v, want empty", settledNonPart.OpenParticipantNames)
	}
	if _, exists := settledRaw["open_participant_names"]; exists {
		t.Fatalf("expected open_participant_names to be omitted from raw JSON when settled, got %v", settledRaw["open_participant_names"])
	}
	settledHist := settledHistoryEntries(settledNonPart.History)
	if len(settledHist) != 2 {
		t.Fatalf("expected 2 settled history entries for non-participant, got %d (%+v)", len(settledHist), settledHist)
	}
	seenActors := map[string]bool{}
	for _, entry := range settledHist {
		seenActors[entry.ActorName] = true
		if !strings.Contains(entry.Summary, entry.ActorName) || !strings.Contains(entry.Summary, "C1") {
			t.Fatalf("unexpected non-participant settled summary: %q (actor=%q, cp=%q)", entry.Summary, entry.ActorName, entry.CheckpointLabel)
		}
	}
	if !seenActors["Sam"] || !seenActors["Jordan"] {
		t.Fatalf("expected settled history entries for Sam and Jordan, got %+v", seenActors)
	}

	// Participant (Sam) still gets own latest_snapshot and own unchanged history.
	settledPart := mustGetExpenseDetail(t, h, g.ID, exp2.ID, samCookie)
	if !settledPart.CallerIsParticipant {
		t.Fatalf("expected caller_is_participant=true for Sam, got false")
	}
	if settledPart.SettlementStatus != "settled" {
		t.Fatalf("participant settlement_status = %q, want settled", settledPart.SettlementStatus)
	}
	if settledPart.LatestSnapshot == nil || settledPart.LatestSnapshot.CheckpointLabel != "C1" {
		t.Fatalf("expected latest_snapshot C1 for Sam, got %+v", settledPart.LatestSnapshot)
	}
	samSettledHist := settledHistoryEntries(settledPart.History)
	if len(samSettledHist) != 1 {
		t.Fatalf("expected 1 settled history entry for Sam, got %d (%+v)", len(samSettledHist), samSettledHist)
	}
	if !strings.HasPrefix(samSettledHist[0].Summary, "Settled in checkpoint C1") {
		t.Fatalf("participant settled summary changed: %q", samSettledHist[0].Summary)
	}

	// 2b. Post-settlement edit on exp2 ($60 -> $80) creates open adjustments for Sam and Jordan -> flips off "settled".
	rec = h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, exp2.ID), map[string]any{
		"amount_minor": 8000,
	}, samCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch exp2 = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	adjOpenNonPart, adjOpenRaw := mustGetExpenseDetailRaw(t, h, g.ID, exp2.ID, alexCookie)
	if adjOpenNonPart.SettlementStatus != "open" {
		t.Fatalf("settlement_status with open adjustments = %q, want open", adjOpenNonPart.SettlementStatus)
	}
	if _, exists := adjOpenRaw["settled_participant_names"]; exists {
		t.Fatalf("expected settled_participant_names omitted when all participants have open adjustments, got %v", adjOpenRaw["settled_participant_names"])
	}
	if !slices.Equal(adjOpenNonPart.OpenParticipantNames, []string{"Jordan", "Sam"}) {
		t.Fatalf("open_participant_names with open adjustments = %v, want [Jordan Sam]", adjOpenNonPart.OpenParticipantNames)
	}

	// Re-settle the $10 adjustment in C2 -> flips back to "settled" with both C1 and C2 snapshots in non-participant history.
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.jordan.ID,
		"to_user_id":   h.sam.ID,
		"amount_minor": 1000,
		"method":       "venmo",
		"settled_date": "2026-12-13",
	}, jordanCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("settle C2 adjustment jordan->sam = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}
	resettledNonPart := mustGetExpenseDetail(t, h, g.ID, exp2.ID, alexCookie)
	if resettledNonPart.SettlementStatus != "settled" {
		t.Fatalf("settlement_status after C2 re-settle = %q, want settled", resettledNonPart.SettlementStatus)
	}
	if !slices.Equal(resettledNonPart.SettledParticipantNames, []string{"Jordan", "Sam"}) {
		t.Fatalf("settled_participant_names after C2 = %v, want [Jordan Sam]", resettledNonPart.SettledParticipantNames)
	}
	if len(resettledNonPart.OpenParticipantNames) != 0 {
		t.Fatalf("open_participant_names after C2 = %v, want empty", resettledNonPart.OpenParticipantNames)
	}
	resettledHist := settledHistoryEntries(resettledNonPart.History)
	if len(resettledHist) != 4 {
		t.Fatalf("expected 4 settled history entries (C1+C2 for Sam and Jordan), got %d (%+v)", len(resettledHist), resettledHist)
	}
	seenCPActor := map[string]int{}
	for _, entry := range resettledHist {
		seenCPActor[entry.CheckpointLabel+":"+entry.ActorName]++
	}
	for _, key := range []string{"C1:Jordan", "C1:Sam", "C2:Jordan", "C2:Sam"} {
		if seenCPActor[key] != 1 {
			t.Fatalf("expected exactly 1 history entry for %s, got %+v", key, seenCPActor)
		}
	}

	// Verify deterministic ordering across repeated reads.
	resettledAgain := mustGetExpenseDetail(t, h, g.ID, exp2.ID, alexCookie)
	againHist := settledHistoryEntries(resettledAgain.History)
	if len(againHist) != len(resettledHist) {
		t.Fatalf("history length changed across reads: %d vs %d", len(againHist), len(resettledHist))
	}
	for i := range resettledHist {
		if resettledHist[i].ID != againHist[i].ID {
			t.Fatalf("history order not deterministic at index %d: %s vs %s", i, resettledHist[i].ID, againHist[i].ID)
		}
	}

	// 3. Three-member expense: Sam pays $90 split equally between Sam, Jordan, and Pat ($30 each).
	exp3 := mustCreateExpense(t, h, g.ID, h.sam.ID, map[string]any{
		"description":     "Cabin rental",
		"expense_date":    "2026-12-15",
		"amount_minor":    9000,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
		"participants":    []string{h.sam.ID, h.jordan.ID, pat.ID},
	})

	// Jordan pays Sam $30 -> Jordan hits 0 (settled on exp3), while Sam (+30) and Pat (-30) stay open.
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.jordan.ID,
		"to_user_id":   h.sam.ID,
		"amount_minor": 3000,
		"method":       "zelle",
		"settled_date": "2026-12-16",
	}, jordanCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("partial settle jordan->sam = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}

	// Non-participant sees partially_settled with sorted settled & open participant names.
	partialNonPart := mustGetExpenseDetail(t, h, g.ID, exp3.ID, alexCookie)
	if partialNonPart.CallerIsParticipant {
		t.Fatalf("expected caller_is_participant=false for Alex, got true")
	}
	if partialNonPart.SettlementStatus != "partially_settled" {
		t.Fatalf("settlement_status = %q, want partially_settled", partialNonPart.SettlementStatus)
	}
	if partialNonPart.LatestSnapshot != nil {
		t.Fatalf("expected latest_snapshot=nil for non-participant, got %+v", partialNonPart.LatestSnapshot)
	}
	if !slices.Equal(partialNonPart.SettledParticipantNames, []string{"Jordan"}) {
		t.Fatalf("settled_participant_names = %v, want [Jordan]", partialNonPart.SettledParticipantNames)
	}
	if !slices.Equal(partialNonPart.OpenParticipantNames, []string{"Pat", "Sam"}) {
		t.Fatalf("open_participant_names = %v, want [Pat Sam]", partialNonPart.OpenParticipantNames)
	}
	partialHist := settledHistoryEntries(partialNonPart.History)
	if len(partialHist) != 1 || partialHist[0].ActorName != "Jordan" {
		t.Fatalf("expected only Jordan settled history entry for non-participant, got %+v", partialHist)
	}

	// Open participant (Sam) sees partially_settled with latest_snapshot == nil and no other-user settled history.
	partialOpenPart := mustGetExpenseDetail(t, h, g.ID, exp3.ID, samCookie)
	if !partialOpenPart.CallerIsParticipant {
		t.Fatalf("expected caller_is_participant=true for Sam, got false")
	}
	if partialOpenPart.SettlementStatus != "partially_settled" {
		t.Fatalf("settlement_status = %q, want partially_settled", partialOpenPart.SettlementStatus)
	}
	if partialOpenPart.LatestSnapshot != nil {
		t.Fatalf("expected latest_snapshot=nil for open participant Sam, got %+v", partialOpenPart.LatestSnapshot)
	}
	if !slices.Equal(partialOpenPart.SettledParticipantNames, []string{"Jordan"}) {
		t.Fatalf("settled_participant_names = %v, want [Jordan]", partialOpenPart.SettledParticipantNames)
	}
	if !slices.Equal(partialOpenPart.OpenParticipantNames, []string{"Pat", "Sam"}) {
		t.Fatalf("open_participant_names = %v, want [Pat Sam]", partialOpenPart.OpenParticipantNames)
	}
	if got := settledHistoryEntries(partialOpenPart.History); len(got) != 0 {
		t.Fatalf("expected 0 settled history entries for open participant Sam, got %+v", got)
	}

	// Settled participant (Jordan) keeps own latest_snapshot and own settled history entry.
	partialSettledPart := mustGetExpenseDetail(t, h, g.ID, exp3.ID, jordanCookie)
	if !partialSettledPart.CallerIsParticipant {
		t.Fatalf("expected caller_is_participant=true for Jordan, got false")
	}
	if partialSettledPart.SettlementStatus != "partially_settled" {
		t.Fatalf("settlement_status = %q, want partially_settled", partialSettledPart.SettlementStatus)
	}
	if partialSettledPart.LatestSnapshot == nil {
		t.Fatalf("expected latest_snapshot for settled participant Jordan, got nil")
	}
	jordanHist := settledHistoryEntries(partialSettledPart.History)
	if len(jordanHist) != 1 || !strings.HasPrefix(jordanHist[0].Summary, "Settled in checkpoint ") {
		t.Fatalf("unexpected settled history for Jordan: %+v", jordanHist)
	}

	// 4. Payer with owed_minor = 0 (Sam pays $50 strictly for Jordan) AND 0-owed non-payer split row for Alex.
	expZeroOwed := mustCreateExpense(t, h, g.ID, h.sam.ID, map[string]any{
		"description":     "Paid for Jordan",
		"expense_date":    "2026-12-17",
		"amount_minor":    5000,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "exact",
		"exact_minor": map[string]int64{
			h.jordan.ID: 5000,
		},
	})
	if _, err := h.db.ExecContext(ctx,
		`INSERT INTO expense_splits (id, expense_id, user_id, owed_minor, share_value) VALUES (?, ?, ?, 0, 0)`,
		db.NewID(), expZeroOwed.ID, h.alex.ID,
	); err != nil {
		t.Fatalf("insert 0-owed split row for Alex: %v", err)
	}
	// Even if a snapshot row exists for the 0-owed non-payer, it must be excluded from participant status & history.
	var jordanCPID string
	if err := h.db.QueryRowContext(ctx,
		`SELECT id FROM user_checkpoints WHERE group_id = ? AND user_id = ? ORDER BY seq DESC LIMIT 1`,
		g.ID, h.jordan.ID,
	).Scan(&jordanCPID); err != nil {
		t.Fatalf("lookup checkpoint id: %v", err)
	}
	if _, err := h.queries.CreateExpenseUserSnapshot(ctx, sqlc.CreateExpenseUserSnapshotParams{
		ID:               "snap_alex_zero_owed",
		ExpenseID:        expZeroOwed.ID,
		UserCheckpointID: jordanCPID,
		UserID:           h.alex.ID,
		Payee:            "",
		Description:      "Paid for Jordan",
		Icon:             "",
		Category:         "Other",
		ExpenseDate:      "2026-12-17",
		TotalMinor:       5000,
		PaidByUserID:     h.sam.ID,
		OwedMinor:        0,
		UserNetMinor:     0,
		SplitsJson:       "{}",
		CreatedAt:        db.NowRFC3339(),
	}); err != nil {
		t.Fatalf("insert stray 0-owed snapshot: %v", err)
	}

	alexZeroView := mustGetExpenseDetail(t, h, g.ID, expZeroOwed.ID, alexCookie)
	if alexZeroView.CallerIsParticipant {
		t.Fatalf("expected 0-owed non-payer Alex to have caller_is_participant=false")
	}
	if alexZeroView.SettlementStatus != "open" {
		t.Fatalf("0-owed non-payer settlement_status = %q, want open", alexZeroView.SettlementStatus)
	}
	if len(alexZeroView.SettledParticipantNames) != 0 {
		t.Fatalf("expected 0-owed non-payer excluded from settled_participant_names, got %v", alexZeroView.SettledParticipantNames)
	}
	if !slices.Equal(alexZeroView.OpenParticipantNames, []string{"Jordan", "Sam"}) {
		t.Fatalf("expected payer Sam (owed=0) and Jordan in open_participant_names, got %v", alexZeroView.OpenParticipantNames)
	}
	if got := settledHistoryEntries(alexZeroView.History); len(got) != 0 {
		t.Fatalf("expected 0-owed non-payer snapshot excluded from non-participant history, got %+v", got)
	}

	samPayerZeroOwed := mustGetExpenseDetail(t, h, g.ID, expZeroOwed.ID, samCookie)
	if !samPayerZeroOwed.CallerIsParticipant {
		t.Fatalf("expected payer Sam with owed_minor=0 to have caller_is_participant=true")
	}

	// 5. Solo expense (paid_by == sole owed user).
	expSolo := mustCreateExpense(t, h, g.ID, h.sam.ID, map[string]any{
		"description":     "Solo coffee",
		"expense_date":    "2026-12-18",
		"amount_minor":    600,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
		"participants":    []string{h.sam.ID},
	})
	soloNonPart := mustGetExpenseDetail(t, h, g.ID, expSolo.ID, alexCookie)
	if soloNonPart.CallerIsParticipant {
		t.Fatalf("expected caller_is_participant=false for Alex on solo expense")
	}
	if soloNonPart.SettlementStatus != "open" {
		t.Fatalf("solo settlement_status = %q, want open", soloNonPart.SettlementStatus)
	}
	if !slices.Equal(soloNonPart.OpenParticipantNames, []string{"Sam"}) {
		t.Fatalf("solo open_participant_names = %v, want [Sam]", soloNonPart.OpenParticipantNames)
	}
	soloPart := mustGetExpenseDetail(t, h, g.ID, expSolo.ID, samCookie)
	if !soloPart.CallerIsParticipant {
		t.Fatalf("expected caller_is_participant=true for Sam on solo expense")
	}
}
