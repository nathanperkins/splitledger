package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/push"
)

type debounceSpyEvent struct {
	sub push.Subscription
	msg push.Message
}

type debounceSpySender struct {
	mu     sync.Mutex
	sent   []debounceSpyEvent
	onSend func(ctx context.Context, sub push.Subscription, msg push.Message) error
}

func (s *debounceSpySender) Send(ctx context.Context, sub push.Subscription, msg push.Message) error {
	s.mu.Lock()
	s.sent = append(s.sent, debounceSpyEvent{sub: sub, msg: msg})
	cb := s.onSend
	s.mu.Unlock()
	if cb != nil {
		return cb(ctx, sub, msg)
	}
	return nil
}

func (s *debounceSpySender) events() []debounceSpyEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]debounceSpyEvent, len(s.sent))
	copy(out, s.sent)
	return out
}

func (s *debounceSpySender) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = nil
}

type debounceTestFixture struct {
	sqlDB    *sql.DB
	q        *sqlc.Queries
	sessions *auth.SessionManager
	sender   *debounceSpySender
	pushSvc  *push.Service
	srv      *httptest.Server
	alex     sqlc.User
	sam      sqlc.User
	jordan   sqlc.User
	groupA   sqlc.Group
	groupB   sqlc.Group
}

func newDebounceFixture(t *testing.T, enablePush bool) *debounceTestFixture {
	t.Helper()
	ctx := context.Background()
	sqlDB := openTestDB(t)

	q := sqlc.New(sqlDB)
	sessions, err := auth.NewSessionManager([]byte("debounce-test-secret-32-bytes!!!"), false)
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	now := db.NowRFC3339()

	alex, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_alex", Email: "alex@example.com", Name: "Alex", CreatedAt: now})
	if err != nil {
		t.Fatalf("create alex: %v", err)
	}
	sam, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_sam", Email: "sam@example.com", Name: "Sam", CreatedAt: now})
	if err != nil {
		t.Fatalf("create sam: %v", err)
	}
	jordan, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_jordan", Email: "jordan@example.com", Name: "Jordan", CreatedAt: now})
	if err != nil {
		t.Fatalf("create jordan: %v", err)
	}

	groupA, err := q.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID: "g_a", Name: "Household", Icon: "🏠",
		DefaultSplitMode: "equal", DefaultSplitConfigJson: "{}", SimplifyDebts: 1, CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("create groupA: %v", err)
	}
	groupB, err := q.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID: "g_b", Name: "Tahoe Trip", Icon: "🎿",
		DefaultSplitMode: "equal", DefaultSplitConfigJson: "{}", SimplifyDebts: 1, CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("create groupB: %v", err)
	}
	for _, gid := range []string{groupA.ID, groupB.ID} {
		for _, uid := range []string{alex.ID, sam.ID, jordan.ID} {
			if err := q.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
				GroupID: gid, UserID: uid, Role: "member", JoinedAt: now,
			}); err != nil {
				t.Fatalf("add %s to %s: %v", uid, gid, err)
			}
		}
	}

	for _, sub := range []struct {
		id, uid, ep string
	}{
		{"ps_alex", alex.ID, "https://push.example.com/alex"},
		{"ps_sam", sam.ID, "https://push.example.com/sam"},
		{"ps_jordan", jordan.ID, "https://push.example.com/jordan"},
	} {
		if _, err := q.UpsertPushSubscription(ctx, sqlc.UpsertPushSubscriptionParams{
			ID: sub.id, UserID: sub.uid, Endpoint: sub.ep,
			P256dh: "p256dh-" + sub.uid, Auth: "auth-" + sub.uid, UserAgent: "test",
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("upsert sub %s: %v", sub.id, err)
		}
	}

	sender := &debounceSpySender{}
	var pushSvc *push.Service
	if enablePush {
		pushSvc = push.NewService(push.NewSQLCStore(q), sender, "BEl62iUYgUivxIkv69yViEuiBIa-Ib9-SkvMeAtA3LFgDzkrxZJjSgSnfckjBJuBkr3qBUYIHBQFLXYp5Nksh8U")
	}
	r, _ := NewRouter(Deps{
		DB:       sqlDB,
		Queries:  q,
		Sessions: sessions,
		Push:     pushSvc,
		Env:      "test",
		DevAuth:  true,
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	return &debounceTestFixture{
		sqlDB:    sqlDB,
		q:        q,
		sessions: sessions,
		sender:   sender,
		pushSvc:  pushSvc,
		srv:      srv,
		alex:     alex,
		sam:      sam,
		jordan:   jordan,
		groupA:   groupA,
		groupB:   groupB,
	}
}

func (f *debounceTestFixture) doJSON(t *testing.T, method, path, userID string, body any) (*http.Response, []byte) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("marshal body: %v", err)
		}
	}
	req, err := http.NewRequest(method, f.srv.URL+path, &buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if userID != "" {
		tok, err := f.sessions.Sign(userID)
		if err != nil {
			t.Fatalf("sign session: %v", err)
		}
		req.AddCookie(f.sessions.BuildCookie(tok))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out bytes.Buffer
	if _, err := out.ReadFrom(resp.Body); err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp, out.Bytes()
}

func (f *debounceTestFixture) countPending(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM pending_push_notifications`).Scan(&n); err != nil {
		t.Fatalf("count pending_push_notifications: %v", err)
	}
	return n
}

func TestDebouncedPushSingleEventVerbatimAndPerUserURLs(t *testing.T) {
	f := newDebounceFixture(t, true)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	msg := push.Message{
		Title: "Household",
		Body:  "Alex updated something special",
		URL:   groupLedgerURL(f.groupA.ID),
		Tag:   "custom-tag-1",
	}
	err := enqueueGroupPushAt(ctx, f.sqlDB, f.groupA.ID, f.alex.ID, msg, func(userID string) string {
		if userID == f.sam.ID {
			return "/groups/g_a/expenses/exp-sam"
		}
		return "/groups/g_a/ledger"
	}, t0, PushDebounceIdle, PushDebounceMaxWait)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	// Not due yet at t0 + 1m59s.
	if n := flushPendingPushNotificationsAt(ctx, f.sqlDB, f.pushSvc, t0.Add(2*time.Minute-time.Second), false); n != 0 {
		t.Fatalf("flushed %d bursts before idle window elapsed, want 0", n)
	}
	if len(f.sender.events()) != 0 {
		t.Fatalf("unexpected early delivery: %+v", f.sender.events())
	}

	// Due at t0 + 2m: verbatim title/body/tag + per-user URL map preserved.
	if n := flushPendingPushNotificationsAt(ctx, f.sqlDB, f.pushSvc, t0.Add(2*time.Minute), false); n != 1 {
		t.Fatalf("flushed %d bursts at idle boundary, want 1", n)
	}
	got := f.sender.events()
	if len(got) != 2 {
		t.Fatalf("got %d deliveries (Sam + Jordan), want 2: %+v", len(got), got)
	}
	urlByUser := make(map[string]string, len(got))
	for _, ev := range got {
		if ev.sub.UserID == f.alex.ID {
			t.Fatal("actor must not be notified")
		}
		if ev.msg.Title != msg.Title || ev.msg.Body != msg.Body || ev.msg.Tag != msg.Tag {
			t.Fatalf("single event payload mutated: got %+v, want %+v", ev.msg, msg)
		}
		urlByUser[ev.sub.UserID] = ev.msg.URL
	}
	if urlByUser[f.sam.ID] != "/groups/g_a/expenses/exp-sam" || urlByUser[f.jordan.ID] != "/groups/g_a/ledger" {
		t.Fatalf("per-user URLs not preserved: %+v", urlByUser)
	}
	if f.countPending(t) != 0 {
		t.Fatalf("expected queue empty after flush, got %d", f.countPending(t))
	}
}

func TestDebouncedPushMixedBurstCollapsesToActivitySummary(t *testing.T) {
	f := newDebounceFixture(t, true)
	ctx := context.Background()

	// 1. Add expense.
	resp, body := f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", f.groupA.ID), f.alex.ID, map[string]any{
		"description":     "Dinner",
		"expense_date":    "2026-12-20",
		"amount_minor":    6000,
		"paid_by_user_id": f.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{f.alex.ID, f.sam.ID},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create expense = %d: %s", resp.StatusCode, string(body))
	}
	var exp ExpenseDetailDTO
	if err := json.Unmarshal(body, &exp); err != nil {
		t.Fatalf("decode expense: %v", err)
	}

	// 2. Add refund on that expense.
	resp, body = f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", f.groupA.ID, exp.ID), f.alex.ID, map[string]any{
		"refund_date":  "2026-12-21",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 1000,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create refund = %d: %s", resp.StatusCode, string(body))
	}

	// 3. Add comment on that expense.
	resp, body = f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/comments", f.groupA.ID, exp.ID), f.alex.ID, map[string]string{
		"body": "Split appetizers too",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create comment = %d: %s", resp.StatusCode, string(body))
	}

	// Nothing delivered yet while inside debounce window.
	if got := f.sender.events(); len(got) != 0 {
		t.Fatalf("expected 0 immediate pushes for mixed burst, got %d: %+v", len(got), got)
	}
	if n := f.countPending(t); n != 1 {
		t.Fatalf("expected 1 collapsed pending row, got %d", n)
	}

	// Flush all -> exactly 1 summary notification per non-actor member linking to Activity tab.
	flushed := FlushPendingPushNotifications(ctx, f.sqlDB, f.pushSvc, true)
	if flushed != 1 {
		t.Fatalf("flushed = %d, want 1", flushed)
	}
	got := f.sender.events()
	if len(got) != 2 {
		t.Fatalf("expected 2 deliveries (Sam + Jordan), got %d: %+v", len(got), got)
	}
	wantURL := "/groups/" + f.groupA.ID + "/activity"
	wantTag := "group-activity-" + f.groupA.ID + "-" + f.alex.ID
	for _, ev := range got {
		if ev.msg.Title != "Household" {
			t.Fatalf("summary title = %q, want %q", ev.msg.Title, "Household")
		}
		if ev.msg.Body != "Alex made 3 updates" {
			t.Fatalf("summary body = %q, want %q", ev.msg.Body, "Alex made 3 updates")
		}
		if ev.msg.URL != wantURL {
			t.Fatalf("summary url = %q, want %q", ev.msg.URL, wantURL)
		}
		if ev.msg.Tag != wantTag {
			t.Fatalf("summary tag = %q, want %q", ev.msg.Tag, wantTag)
		}
	}
}

func TestDebouncedPushSlidingWindowAndTenMinuteCap(t *testing.T) {
	f := newDebounceFixture(t, true)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	offsets := []time.Duration{
		0,
		1*time.Minute + 50*time.Second,
		3*time.Minute + 40*time.Second,
		5*time.Minute + 30*time.Second,
		7*time.Minute + 20*time.Second,
		9*time.Minute + 10*time.Second,
		9*time.Minute + 50*time.Second,
	}
	for i, off := range offsets {
		err := enqueueGroupPushAt(ctx, f.sqlDB, f.groupA.ID, f.alex.ID, push.Message{
			Title: "Household",
			Body:  fmt.Sprintf("Update %d", i+1),
			URL:   groupLedgerURL(f.groupA.ID),
			Tag:   fmt.Sprintf("tag-%d", i+1),
		}, func(_ string) string {
			return "/groups/g_a/custom"
		}, t0.Add(off), PushDebounceIdle, PushDebounceMaxWait)
		if err != nil {
			t.Fatalf("enqueue %d: %v", i, err)
		}
	}

	var sendAfterStr string
	var eventCount int64
	var userURLs sql.NullString
	if err := f.sqlDB.QueryRowContext(
		ctx,
		`SELECT send_after, event_count, user_urls_json FROM pending_push_notifications WHERE group_id = ? AND actor_user_id = ?`,
		f.groupA.ID, f.alex.ID,
	).Scan(&sendAfterStr, &eventCount, &userURLs); err != nil {
		t.Fatalf("query pending row: %v", err)
	}
	wantSendAfter := t0.Add(10 * time.Minute).Format(db.FixedWidthRFC3339Layout)
	if sendAfterStr != wantSendAfter {
		t.Fatalf("send_after = %q, want capped %q", sendAfterStr, wantSendAfter)
	}
	if eventCount != int64(len(offsets)) {
		t.Fatalf("event_count = %d, want %d", eventCount, len(offsets))
	}
	if userURLs.Valid {
		t.Fatalf("expected user_urls_json cleared when event_count >= 2, got %q", userURLs.String)
	}

	// Not due at 9m59s.
	if n := flushPendingPushNotificationsAt(ctx, f.sqlDB, f.pushSvc, t0.Add(9*time.Minute+59*time.Second), false); n != 0 {
		t.Fatalf("flushed %d bursts before 10m cap, want 0", n)
	}
	// Due at exactly 10m cap despite last event arriving at 9m50s.
	if n := flushPendingPushNotificationsAt(ctx, f.sqlDB, f.pushSvc, t0.Add(10*time.Minute), false); n != 1 {
		t.Fatalf("flushed %d bursts at 10m cap, want 1", n)
	}
	got := f.sender.events()
	if len(got) != 2 {
		t.Fatalf("expected 2 deliveries, got %d", len(got))
	}
	if got[0].msg.Body != fmt.Sprintf("Alex made %d updates", len(offsets)) {
		t.Fatalf("unexpected summary body: %q", got[0].msg.Body)
	}
	if got[0].msg.URL != "/groups/"+f.groupA.ID+"/activity" {
		t.Fatalf("expected Activity tab URL, got %q", got[0].msg.URL)
	}
}

func TestDebouncedPushImmediateBypassForSettlementsAndInvites(t *testing.T) {
	f := newDebounceFixture(t, true)
	ctx := context.Background()

	// Seed an expense (queued in debounce table, not yet sent).
	resp, body := f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", f.groupA.ID), f.alex.ID, map[string]any{
		"description":     "Groceries",
		"expense_date":    "2026-12-20",
		"amount_minor":    10000,
		"paid_by_user_id": f.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{f.alex.ID, f.sam.ID},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create expense = %d: %s", resp.StatusCode, string(body))
	}
	if got := f.sender.events(); len(got) != 0 {
		t.Fatalf("expense push must be debounced, got %+v", got)
	}
	if n := f.countPending(t); n != 1 {
		t.Fatalf("expected 1 queued expense push, got %d", n)
	}

	// 1. Settlement create delivers immediately without touching queued expense push.
	resp, body = f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", f.groupA.ID), f.sam.ID, map[string]any{
		"from_user_id": f.sam.ID,
		"to_user_id":   f.alex.ID,
		"amount_minor": 2000,
		"method":       "venmo",
		"settled_date": "2026-12-21",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create settlement = %d: %s", resp.StatusCode, string(body))
	}
	if got := f.sender.events(); len(got) != 2 {
		t.Fatalf("expected immediate settlement push to Alex + Jordan, got %d: %+v", len(got), got)
	}
	if n := f.countPending(t); n != 1 {
		t.Fatalf("settlement must leave queued expense push untouched, got %d pending", n)
	}

	// 2. MCP delete settlement bypasses debounce and delivers immediately.
	var stOut struct {
		Settlement struct {
			ID string `json:"id"`
		} `json:"settlement"`
	}
	if err := json.Unmarshal(body, &stOut); err != nil {
		t.Fatalf("decode settlement: %v", err)
	}
	f.sender.reset()
	s := &server{deps: Deps{DB: f.sqlDB, Queries: f.q, Push: f.pushSvc, MCPHistoryDays: defaultMCPHistoryDays}}
	delCtx := auth.WithUser(ctx, &f.sam)
	delRes, _, delErr := s.mcpDeleteSettlement(delCtx, nil, mcpDeleteSettlementInput{
		GroupID:      f.groupA.ID,
		SettlementID: stOut.Settlement.ID,
	})
	if delErr != nil || (delRes != nil && delRes.IsError) {
		t.Fatalf("mcpDeleteSettlement failed: res=%+v err=%v", delRes, delErr)
	}
	if got := f.sender.events(); len(got) != 2 {
		t.Fatalf("expected immediate settlement-delete push to Alex + Jordan, got %d: %+v", len(got), got)
	}

	// 3. Invite accept delivers immediately.
	now := db.NowRFC3339()
	newcomer, err := f.q.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_new", Email: "new@example.com", Name: "Taylor", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("create newcomer: %v", err)
	}
	resp, body = f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/invites", f.groupA.ID), f.alex.ID, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite = %d: %s", resp.StatusCode, string(body))
	}
	var inv GroupInviteCreatedDTO
	if err := json.Unmarshal(body, &inv); err != nil {
		t.Fatalf("decode invite: %v", err)
	}
	f.sender.reset()
	resp, body = f.doJSON(t, http.MethodPost, "/api/invites/"+inv.Token+"/accept", newcomer.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("accept invite = %d: %s", resp.StatusCode, string(body))
	}
	if got := f.sender.events(); len(got) != 3 {
		t.Fatalf("expected immediate invite-accept push to Alex + Sam + Jordan, got %d: %+v", len(got), got)
	}
	if n := f.countPending(t); n != 1 {
		t.Fatalf("invite accept must leave queued expense push untouched, got %d pending", n)
	}
}

func TestDebouncedPushIndependentKeysAndGracefulConcurrentFlush(t *testing.T) {
	f := newDebounceFixture(t, true)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	if err := enqueueGroupPushAt(ctx, f.sqlDB, f.groupA.ID, f.alex.ID, push.Message{Title: "Household", Body: "Alex A", URL: "/groups/g_a/ledger", Tag: "a1"}, nil, t0, PushDebounceIdle, PushDebounceMaxWait); err != nil {
		t.Fatalf("enqueue alex/A: %v", err)
	}
	if err := enqueueGroupPushAt(ctx, f.sqlDB, f.groupA.ID, f.sam.ID, push.Message{Title: "Household", Body: "Sam A", URL: "/groups/g_a/ledger", Tag: "a2"}, nil, t0.Add(time.Minute), PushDebounceIdle, PushDebounceMaxWait); err != nil {
		t.Fatalf("enqueue sam/A: %v", err)
	}
	if err := enqueueGroupPushAt(ctx, f.sqlDB, f.groupB.ID, f.alex.ID, push.Message{Title: "Tahoe Trip", Body: "Alex B", URL: "/groups/g_b/ledger", Tag: "b1"}, nil, t0.Add(time.Minute), PushDebounceIdle, PushDebounceMaxWait); err != nil {
		t.Fatalf("enqueue alex/B: %v", err)
	}

	// Only (groupA, alex) is due at t0 + 2m.
	if n := flushPendingPushNotificationsAt(ctx, f.sqlDB, f.pushSvc, t0.Add(2*time.Minute), false); n != 1 {
		t.Fatalf("flushed %d at t0+2m, want 1", n)
	}
	got := f.sender.events()
	if len(got) != 2 || got[0].msg.Body != "Alex A" {
		t.Fatalf("expected only Alex A burst flushed, got %+v", got)
	}
	if f.countPending(t) != 2 {
		t.Fatalf("expected 2 remaining bursts, got %d", f.countPending(t))
	}

	// Concurrent flushAll calls drain remaining 2 bursts before send_after without double delivery.
	f.sender.reset()
	var wg sync.WaitGroup
	flushedTotals := make(chan int, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			flushedTotals <- FlushPendingPushNotifications(ctx, f.sqlDB, f.pushSvc, true)
		}()
	}
	wg.Wait()
	close(flushedTotals)

	totalClaimed := 0
	for n := range flushedTotals {
		totalClaimed += n
	}
	if totalClaimed != 2 {
		t.Fatalf("concurrent flushAll claimed %d bursts total, want 2", totalClaimed)
	}
	// Each of the 2 bursts notifies 2 non-actor group members = 4 deliveries total.
	if got := f.sender.events(); len(got) != 4 {
		t.Fatalf("expected exactly 4 deliveries across concurrent flushes, got %d: %+v", len(got), got)
	}
	if f.countPending(t) != 0 {
		t.Fatalf("expected empty queue after flushAll, got %d", f.countPending(t))
	}
}

func TestDebouncedPushDeliveryRunsOutsideSQLiteWriteLock(t *testing.T) {
	f := newDebounceFixture(t, true)
	ctx := context.Background()

	var (
		mu       sync.Mutex
		probeErr error
		probed   int
	)
	f.sender.onSend = func(sendCtx context.Context, _ push.Subscription, _ push.Message) error {
		// On SetMaxOpenConns(1), this immediately deadlocks or times out if the SQLite connection/tx is still held.
		qCtx, cancel := context.WithTimeout(sendCtx, time.Second)
		defer cancel()
		var one int
		err := f.sqlDB.QueryRowContext(qCtx, `SELECT 1`).Scan(&one)
		mu.Lock()
		probed++
		if err != nil && probeErr == nil {
			probeErr = err
		} else if one != 1 && probeErr == nil {
			probeErr = fmt.Errorf("SELECT 1 = %d", one)
		}
		mu.Unlock()
		return nil
	}

	if err := enqueueGroupPushAt(ctx, f.sqlDB, f.groupA.ID, f.alex.ID, push.Message{
		Title: "Household", Body: "Lock check", URL: groupLedgerURL(f.groupA.ID), Tag: "lock-check",
	}, nil, time.Now().UTC(), PushDebounceIdle, PushDebounceMaxWait); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if n := FlushPendingPushNotifications(ctx, f.sqlDB, f.pushSvc, true); n != 1 {
		t.Fatalf("flushed = %d, want 1", n)
	}
	mu.Lock()
	defer mu.Unlock()
	if probed == 0 {
		t.Fatal("expected sender callback to execute")
	}
	if probeErr != nil {
		t.Fatalf("SQLite query inside push sender failed (lock leaked?): %v", probeErr)
	}
}

func TestDebouncedPushDisabledAndNilDBNoOp(t *testing.T) {
	f := newDebounceFixture(t, false)
	resp, body := f.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", f.groupA.ID), f.alex.ID, map[string]any{
		"description":     "NoPush",
		"expense_date":    "2026-12-20",
		"amount_minor":    1500,
		"paid_by_user_id": f.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{f.alex.ID, f.sam.ID},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create expense = %d: %s", resp.StatusCode, string(body))
	}
	if n := f.countPending(t); n != 0 {
		t.Fatalf("expected 0 pending rows when push is disabled, got %d", n)
	}

	// Enabled Push with nil DB (e.g. OpenAPI export router) must not panic or fail.
	s := &server{deps: Deps{DB: nil, Push: push.NewService(push.NewSQLCStore(f.q), f.sender, "BEl62iUYgUivxIkv69yViEuiBIa-Ib9-SkvMeAtA3LFgDzkrxZJjSgSnfckjBJuBkr3qBUYIHBQFLXYp5Nksh8U")}}
	s.notifyGroup(context.Background(), f.groupA.ID, f.alex.ID, push.Message{Title: "Household", Body: "NoDB", URL: "/"})
}

func TestMigration024AppliesOnFreshAndExistingDBs(t *testing.T) {
	ctx := context.Background()

	// Fresh DB.
	freshDB, err := db.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open fresh db: %v", err)
	}
	defer func() { _ = freshDB.Close() }()
	var count int
	if err := freshDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM pending_push_notifications`).Scan(&count); err != nil {
		t.Fatalf("query pending_push_notifications on fresh db: %v", err)
	}

	// Existing pre-024 DB upgraded cleanly with data preserved.
	dbPath := filepath.Join(t.TempDir(), "existing.db")
	preDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open pre db: %v", err)
	}
	preDB.SetMaxOpenConns(1)
	if _, err := preDB.ExecContext(ctx, `PRAGMA foreign_keys = ON;`); err != nil {
		t.Fatalf("fk pragma: %v", err)
	}
	tx, err := preDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin pre db tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version TEXT PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	migDir := filepath.Join("..", "db", "migrations")
	entries, err := os.ReadDir(migDir)
	if err != nil {
		t.Fatalf("readdir migrations: %v", err)
	}
	now := db.NowRFC3339()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") || entry.Name() == "024_pending_push_notifications.sql" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(migDir, entry.Name()))
		if err != nil {
			t.Fatalf("read migration %s: %v", entry.Name(), err)
		}
		if _, err := tx.ExecContext(ctx, string(raw)); err != nil {
			t.Fatalf("apply migration %s: %v", entry.Name(), err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, entry.Name(), now); err != nil {
			t.Fatalf("record migration %s: %v", entry.Name(), err)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO users (id, email, name, created_at) VALUES ('u_keep', 'keep@example.com', 'Keep', ?)`, now); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit pre db tx: %v", err)
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	var migApplied int
	if err := upgraded.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = '024_pending_push_notifications.sql'`).Scan(&migApplied); err != nil {
		t.Fatalf("check schema_migrations: %v", err)
	}
	if migApplied != 1 {
		t.Fatalf("expected 024 migration recorded once, got %d", migApplied)
	}
	var kept string
	if err := upgraded.QueryRowContext(ctx, `SELECT name FROM users WHERE id = 'u_keep'`).Scan(&kept); err != nil || kept != "Keep" {
		t.Fatalf("existing row lost after upgrade: name=%q err=%v", kept, err)
	}
	if err := upgraded.QueryRowContext(ctx, `SELECT COUNT(*) FROM pending_push_notifications`).Scan(&count); err != nil {
		t.Fatalf("query pending_push_notifications after upgrade: %v", err)
	}
}

func TestDebouncedPushWorkerFlushesOverdueOnStartupAndStopsCleanly(t *testing.T) {
	f := newDebounceFixture(t, true)
	ctx := context.Background()

	// Insert an overdue row simulating a leftover burst after an unclean crash.
	past := time.Now().UTC().Add(-5 * time.Minute)
	if err := enqueueGroupPushAt(ctx, f.sqlDB, f.groupA.ID, f.alex.ID, push.Message{
		Title: "Household", Body: "Crash recovery", URL: groupLedgerURL(f.groupA.ID), Tag: "crash-1",
	}, nil, past, PushDebounceIdle, PushDebounceMaxWait); err != nil {
		t.Fatalf("enqueue overdue: %v", err)
	}

	flushedCh := make(chan struct{})
	var closeOnce sync.Once
	f.sender.onSend = func(_ context.Context, _ push.Subscription, _ push.Message) error {
		if len(f.sender.events()) >= 2 {
			closeOnce.Do(func() { close(flushedCh) })
		}
		return nil
	}

	workerCtx, cancel := context.WithCancel(context.Background())
	wait := StartPushDebounceWorker(workerCtx, f.sqlDB, f.pushSvc, 50*time.Millisecond)
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-flushedCh:
	case <-timer.C:
	}
	cancel()
	wait()

	got := f.sender.events()
	if len(got) != 2 || got[0].msg.Body != "Crash recovery" {
		t.Fatalf("expected overdue burst flushed on worker startup, got %+v", got)
	}
	if n := f.countPending(t); n != 0 {
		t.Fatalf("expected pending_push_notifications empty after startup flush, got %d", n)
	}
}

func TestDebouncedPushBlankActorNameFallsBackToSomeone(t *testing.T) {
	msg, urlForUser := buildPendingPushPayload(sqlc.PendingPushNotification{
		GroupID:     "g_a",
		ActorUserID: "u_blank",
		EventCount:  4,
		ActorName:   "   ",
		GroupName:   "",
		Title:       "Fallback Group",
	})
	if urlForUser != nil {
		t.Fatalf("expected nil urlForUser for summary payload")
	}
	if msg.Title != "Fallback Group" || msg.Body != "Someone made 4 updates" || msg.URL != "/groups/g_a/activity" || msg.Tag != "group-activity-g_a-u_blank" {
		t.Fatalf("unexpected fallback summary message: %+v", msg)
	}
}

func TestDebouncedPushFlushCancelRequeuesRemaining(t *testing.T) {
	f := newDebounceFixture(t, true)
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	if err := enqueueGroupPushAt(context.Background(), f.sqlDB, f.groupA.ID, f.alex.ID, push.Message{
		Title: "Household", Body: "First burst", URL: groupLedgerURL(f.groupA.ID), Tag: "b1",
	}, nil, t0, PushDebounceIdle, PushDebounceMaxWait); err != nil {
		t.Fatalf("enqueue first burst: %v", err)
	}
	if err := enqueueGroupPushAt(context.Background(), f.sqlDB, f.groupB.ID, f.sam.ID, push.Message{
		Title: "Tahoe Trip", Body: "Second burst", URL: groupLedgerURL(f.groupB.ID), Tag: "b2",
	}, nil, t0.Add(time.Second), PushDebounceIdle, PushDebounceMaxWait); err != nil {
		t.Fatalf("enqueue second burst: %v", err)
	}

	flushCtx, cancel := context.WithCancel(context.Background())
	var once sync.Once
	f.sender.onSend = func(_ context.Context, _ push.Subscription, _ push.Message) error {
		once.Do(cancel)
		return nil
	}

	delivered := flushPendingPushNotificationsAt(flushCtx, f.sqlDB, f.pushSvc, t0.Add(2*time.Minute), true)
	if delivered != 1 {
		t.Fatalf("delivered = %d, want 1 before ctx cancel stopped loop", delivered)
	}
	if n := f.countPending(t); n != 1 {
		t.Fatalf("expected 1 remaining burst re-queued, got %d", n)
	}

	var remGroup, remActor, remBody, remSendAfter string
	if err := f.sqlDB.QueryRowContext(
		context.Background(),
		`SELECT group_id, actor_user_id, body, send_after FROM pending_push_notifications`,
	).Scan(&remGroup, &remActor, &remBody, &remSendAfter); err != nil {
		t.Fatalf("query requeued row: %v", err)
	}
	if remGroup != f.groupB.ID || remActor != f.sam.ID || remBody != "Second burst" {
		t.Fatalf("unexpected requeued row: group=%q actor=%q body=%q", remGroup, remActor, remBody)
	}
	wantSendAfter := t0.Add(2 * time.Minute).Format(db.FixedWidthRFC3339Layout)
	if remSendAfter != wantSendAfter {
		t.Fatalf("requeued send_after = %q, want %q", remSendAfter, wantSendAfter)
	}

	// Next healthy flush delivers the re-queued burst and drains the queue.
	f.sender.onSend = nil
	f.sender.reset()
	if n := flushPendingPushNotificationsAt(context.Background(), f.sqlDB, f.pushSvc, t0.Add(2*time.Minute), false); n != 1 {
		t.Fatalf("second flush delivered = %d, want 1", n)
	}
	got := f.sender.events()
	if len(got) != 2 || got[0].msg.Body != "Second burst" {
		t.Fatalf("expected second burst delivered after requeue, got %+v", got)
	}
	if n := f.countPending(t); n != 0 {
		t.Fatalf("expected empty queue after second flush, got %d", n)
	}
}

func TestDebouncedPushLongActorNamePreservesUpdateCount(t *testing.T) {
	longName := strings.Repeat("A", 300)
	msg, _ := buildPendingPushPayload(sqlc.PendingPushNotification{
		GroupID:     "g_a",
		ActorUserID: "u_long",
		EventCount:  7,
		ActorName:   longName,
		GroupName:   "Household",
	})
	if !strings.HasSuffix(msg.Body, " made 7 updates") {
		t.Fatalf("summary body clipped update count: %q", msg.Body)
	}
	wantPrefix := strings.Repeat("A", maxPushActorNameRunes) + " made 7 updates"
	if msg.Body != wantPrefix {
		t.Fatalf("got body %q (len=%d), want %q (len=%d)", msg.Body, len(msg.Body), wantPrefix, len(wantPrefix))
	}
}

func TestDebouncedPushEmptyActorFallbackAndNewMemberURLFallback(t *testing.T) {
	f := newDebounceFixture(t, true)
	ctx := context.Background()

	// 1. Empty actorUserID bypasses debounce and delivers immediately.
	s := &server{deps: Deps{DB: f.sqlDB, Queries: f.q, Push: f.pushSvc}}
	s.notifyGroup(ctx, f.groupA.ID, "", push.Message{
		Title: "Household", Body: "System alert", URL: "/groups/g_a/ledger", Tag: "sys-1",
	})
	if got := f.sender.events(); len(got) != 3 || got[0].msg.Body != "System alert" {
		t.Fatalf("expected immediate delivery to all 3 members for empty actor, got %+v", got)
	}
	if n := f.countPending(t); n != 0 {
		t.Fatalf("expected 0 pending rows after empty-actor fallback, got %d", n)
	}

	// 2. Single-event user_urls_json falls back to msg.URL for a member who joins after enqueue.
	f.sender.reset()
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	err := enqueueGroupPushAt(ctx, f.sqlDB, f.groupA.ID, f.alex.ID, push.Message{
		Title: "Household", Body: "Single event", URL: "/groups/g_a/ledger", Tag: "single-1",
	}, func(userID string) string {
		if userID == f.sam.ID {
			return "/groups/g_a/settlements/cp_sam"
		}
		return "/groups/g_a/ledger"
	}, t0, PushDebounceIdle, PushDebounceMaxWait)
	if err != nil {
		t.Fatalf("enqueue single event: %v", err)
	}

	now := db.NowRFC3339()
	newMember, err := f.q.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_late", Email: "late@example.com", Name: "Late", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("create late member: %v", err)
	}
	if err := f.q.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
		GroupID: f.groupA.ID, UserID: newMember.ID, Role: "member", JoinedAt: now,
	}); err != nil {
		t.Fatalf("add late member: %v", err)
	}
	if _, err := f.q.UpsertPushSubscription(ctx, sqlc.UpsertPushSubscriptionParams{
		ID: "ps_late", UserID: newMember.ID, Endpoint: "https://push.example.com/late",
		P256dh: "p256dh-late", Auth: "auth-late", UserAgent: "test", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("subscribe late member: %v", err)
	}

	if n := flushPendingPushNotificationsAt(ctx, f.sqlDB, f.pushSvc, t0.Add(2*time.Minute), false); n != 1 {
		t.Fatalf("flushed = %d, want 1", n)
	}
	urlByUser := make(map[string]string)
	for _, ev := range f.sender.events() {
		urlByUser[ev.sub.UserID] = ev.msg.URL
	}
	if urlByUser[f.sam.ID] != "/groups/g_a/settlements/cp_sam" {
		t.Fatalf("expected sam per-user url preserved, got %+v", urlByUser)
	}
	if urlByUser[newMember.ID] != "/groups/g_a/ledger" {
		t.Fatalf("expected newly joined member to fall back to msg.URL, got %+v", urlByUser)
	}
}

func TestDebouncedPushFirstEventClampsMaxWait(t *testing.T) {
	f := newDebounceFixture(t, true)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	if err := enqueueGroupPushAt(ctx, f.sqlDB, f.groupA.ID, f.alex.ID, push.Message{
		Title: "Household", Body: "Clamped", URL: "/groups/g_a/ledger", Tag: "clamp-1",
	}, nil, t0, 5*time.Minute, 90*time.Second); err != nil {
		t.Fatalf("enqueue clamped: %v", err)
	}
	var sendAfter string
	if err := f.sqlDB.QueryRowContext(
		ctx,
		`SELECT send_after FROM pending_push_notifications WHERE group_id = ? AND actor_user_id = ?`,
		f.groupA.ID, f.alex.ID,
	).Scan(&sendAfter); err != nil {
		t.Fatalf("query send_after: %v", err)
	}
	want := t0.Add(90 * time.Second).Format(db.FixedWidthRFC3339Layout)
	if sendAfter != want {
		t.Fatalf("first-event send_after = %q, want clamped maxWait %q", sendAfter, want)
	}
}
