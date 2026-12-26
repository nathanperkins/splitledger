package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/push"
)

type spyPushSender struct {
	mu     sync.Mutex
	sent   []spyPushEvent
	errFor map[string]error
}

type spyPushEvent struct {
	sub push.Subscription
	msg push.Message
}

func (s *spyPushSender) Send(_ context.Context, sub push.Subscription, msg push.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, spyPushEvent{sub: sub, msg: msg})
	if err, ok := s.errFor[sub.Endpoint]; ok {
		return err
	}
	return nil
}

func (s *spyPushSender) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = nil
}

func (s *spyPushSender) events() []spyPushEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]spyPushEvent, len(s.sent))
	copy(out, s.sent)
	return out
}

type pushInviteEnv struct {
	sqlDB    *sql.DB
	q        *sqlc.Queries
	sessions *auth.SessionManager
	sender   *spyPushSender
	pushSvc  *push.Service
	server   *httptest.Server
	alex     sqlc.User
	sam      sqlc.User
	jordan   sqlc.User
	group    sqlc.Group
}

func (e *pushInviteEnv) flushPush(t *testing.T) int {
	t.Helper()
	return api.FlushPendingPushNotifications(context.Background(), e.sqlDB, e.pushSvc, true)
}

func newPushInviteEnv(t *testing.T, enablePush bool) *pushInviteEnv {
	t.Helper()
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	q := sqlc.New(sqlDB)
	sessions, err := auth.NewSessionManager([]byte("test-secret-key-32-bytes-minimum!"), false)
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}

	now := db.NowRFC3339()
	alex, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_alex", Email: "alex@example.com", Name: "Alex", VenmoHandle: "alex-demo", CreatedAt: now})
	if err != nil {
		t.Fatalf("create alex: %v", err)
	}
	sam, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_sam", Email: "sam@example.com", Name: "Sam", VenmoHandle: "sam-demo", CreatedAt: now})
	if err != nil {
		t.Fatalf("create sam: %v", err)
	}
	jordan, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_jordan", Email: "jordan@example.com", Name: "Jordan", VenmoHandle: "jordan-demo", CreatedAt: now})
	if err != nil {
		t.Fatalf("create jordan: %v", err)
	}
	grp, err := q.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID:                     "g_home",
		Name:                   "Household",
		Icon:                   "🏠",
		DefaultSplitMode:       "equal",
		DefaultSplitConfigJson: "{}",
		SimplifyDebts:          1,
		CreatedAt:              now,
	})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	for _, u := range []struct {
		id   string
		role string
	}{{alex.ID, "owner"}, {sam.ID, "member"}} {
		if err := q.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
			GroupID: grp.ID, UserID: u.id, Role: u.role, JoinedAt: now,
		}); err != nil {
			t.Fatalf("add member %s: %v", u.id, err)
		}
	}

	sender := &spyPushSender{errFor: make(map[string]error)}
	var pushSvc *push.Service
	if enablePush {
		pushSvc = push.NewService(push.NewSQLCStore(q), sender, "BEl62iUYgUivxIkv69yViEuiBIa-Ib9-SkvMeAtA3LFgDzkrxZJjSgSnfckjBJuBkr3qBUYIHBQFLXYp5Nksh8U")
	}
	r, _ := api.NewRouter(api.Deps{
		DB:       sqlDB,
		Queries:  q,
		Sessions: sessions,
		Push:     pushSvc,
		Env:      "test",
		DevAuth:  true,
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	return &pushInviteEnv{
		sqlDB:    sqlDB,
		q:        q,
		sessions: sessions,
		sender:   sender,
		pushSvc:  pushSvc,
		server:   srv,
		alex:     alex,
		sam:      sam,
		jordan:   jordan,
		group:    grp,
	}
}

func (e *pushInviteEnv) doWithHeaders(method, path string, body any, userID string, headers map[string]string) (*http.Response, []byte, error) {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.server.URL+path, rdr)
	if err != nil {
		return nil, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if userID != "" {
		tok, err := e.sessions.Sign(userID)
		if err != nil {
			return nil, nil, err
		}
		req.AddCookie(e.sessions.BuildCookie(tok))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	return resp, data, err
}

func (e *pushInviteEnv) do(t *testing.T, method, path string, body any, userID string) (*http.Response, []byte) {
	t.Helper()
	resp, data, err := e.doWithHeaders(method, path, body, userID, nil)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, path, err)
	}
	return resp, data
}

func assertPrivateNoStoreAndVaryCookie(t *testing.T, resp *http.Response, label string) {
	t.Helper()
	if got := resp.Header.Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("%s: expected Cache-Control private, no-store, got %q", label, got)
	}
	hasVaryCookie := false
	for _, v := range resp.Header.Values("Vary") {
		for _, tok := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "Cookie") {
				hasVaryCookie = true
			}
		}
	}
	if !hasVaryCookie {
		t.Fatalf("%s: expected Vary: Cookie, got %v", label, resp.Header.Values("Vary"))
	}
}

func TestPushConfigDisabledAndEnabled(t *testing.T) {
	disabledEnv := newPushInviteEnv(t, false)
	resp, _ := disabledEnv.do(t, http.MethodGet, "/api/push/config", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated push config, got %d", resp.StatusCode)
	}
	resp, body := disabledEnv.do(t, http.MethodGet, "/api/push/config", nil, disabledEnv.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 push config, got %d: %s", resp.StatusCode, string(body))
	}
	assertPrivateNoStoreAndVaryCookie(t, resp, "GET /api/push/config")
	var cfg api.PushConfigDTO
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if cfg.Enabled || cfg.VAPIDPublicKey != "" {
		t.Fatalf("expected disabled config, got %+v", cfg)
	}
	resp, _ = disabledEnv.do(t, http.MethodPost, "/api/push/subscribe", map[string]any{
		"endpoint": "https://push.example.com/sub/alex",
		"keys":     map[string]string{"p256dh": "k1", "auth": "a1"},
	}, disabledEnv.alex.ID)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when subscribing with push disabled, got %d", resp.StatusCode)
	}

	enabledEnv := newPushInviteEnv(t, true)
	resp, body = enabledEnv.do(t, http.MethodGet, "/api/push/config", nil, enabledEnv.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 enabled push config, got %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatalf("decode enabled config: %v", err)
	}
	if !cfg.Enabled || cfg.VAPIDPublicKey == "" {
		t.Fatalf("expected enabled config with VAPID key, got %+v", cfg)
	}
}

func TestPushSubscribeSSRFKeyRotationCapCSRFAndIsolation(t *testing.T) {
	env := newPushInviteEnv(t, true)

	// CSRF cross-site rejection on push subscribe.
	resp, _, err := env.doWithHeaders(http.MethodPost, "/api/push/subscribe", map[string]any{
		"endpoint": "https://push.example.com/sub/csrf",
		"keys":     map[string]string{"p256dh": "BLhN5v1", "auth": "tBHItJI"},
	}, env.alex.ID, map[string]string{"Sec-Fetch-Site": "cross-site"})
	if err != nil {
		t.Fatalf("csrf subscribe err: %v", err)
	}
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-site push subscribe, got %d", resp.StatusCode)
	}

	badEndpoints := []string{
		"http://push.example.com/insecure",
		"https://push.example.com:8443/port",
		"https://localhost/sub",
		"https://127.0.0.1/sub",
		"https://169.254.169.254/latest/meta-data/",
		"file:///etc/passwd",
	}
	for _, ep := range badEndpoints {
		resp, body := env.do(t, http.MethodPost, "/api/push/subscribe", map[string]any{
			"endpoint": ep,
			"keys":     map[string]string{"p256dh": "BLhN5v1", "auth": "tBHItJI"},
		}, env.alex.ID)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("endpoint %q expected 422, got %d: %s", ep, resp.StatusCode, string(body))
		}
	}

	// Invalid p256dh/auth keys rejected with 422.
	for _, tc := range []map[string]string{
		{"p256dh": "bad key!", "auth": "tBHItJI"},
		{"p256dh": "BLhN5v1", "auth": "bad$auth"},
	} {
		resp, _ := env.do(t, http.MethodPost, "/api/push/subscribe", map[string]any{
			"endpoint": "https://push.example.com/sub/badkeys",
			"keys":     tc,
		}, env.alex.ID)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422 for invalid keys %+v, got %d", tc, resp.StatusCode)
		}
	}

	// Alex subscribes cleanly and rotates keys idempotently keeping the same ID.
	alexEp := "https://push.example.com/sub/alex"
	resp, body := env.do(t, http.MethodPost, "/api/push/subscribe", map[string]any{
		"endpoint": alexEp,
		"keys":     map[string]string{"p256dh": "BLhN5v1", "auth": "tBHItJI"},
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("alex subscribe failed (%d): %s", resp.StatusCode, string(body))
	}
	assertPrivateNoStoreAndVaryCookie(t, resp, "POST /api/push/subscribe")
	var firstSub api.PushSubscriptionDTO
	_ = json.Unmarshal(body, &firstSub)

	resp, body = env.do(t, http.MethodPost, "/api/push/subscribe", map[string]any{
		"endpoint": alexEp,
		"keys":     map[string]string{"p256dh": "RotatedKey", "auth": "RotatedAuth"},
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("alex key rotation failed (%d): %s", resp.StatusCode, string(body))
	}
	var rotatedSub api.PushSubscriptionDTO
	_ = json.Unmarshal(body, &rotatedSub)
	if rotatedSub.ID != firstSub.ID {
		t.Fatalf("expected same subscription ID on key rotation, got %q vs %q", rotatedSub.ID, firstSub.ID)
	}

	// Sam cannot hijack Alex's endpoint.
	resp, _ = env.do(t, http.MethodPost, "/api/push/subscribe", map[string]any{
		"endpoint": alexEp,
		"keys":     map[string]string{"p256dh": "EvilKey", "auth": "EvilAuth"},
	}, env.sam.ID)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on cross-user endpoint takeover, got %d", resp.StatusCode)
	}

	// Sam cannot delete Alex's endpoint.
	resp, _ = env.do(t, http.MethodDelete, "/api/push/subscribe", map[string]string{
		"endpoint": alexEp,
	}, env.sam.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 idempotent unsubscribe, got %d", resp.StatusCode)
	}
	if _, err := env.q.GetPushSubscriptionByEndpoint(context.Background(), alexEp); err != nil {
		t.Fatalf("alex subscription must remain intact after sam delete: %v", err)
	}

	// Alex can unsubscribe their own endpoint.
	resp, _ = env.do(t, http.MethodDelete, "/api/push/subscribe", map[string]string{
		"endpoint": alexEp,
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("alex unsubscribe failed: %d", resp.StatusCode)
	}
	if _, err := env.q.GetPushSubscriptionByEndpoint(context.Background(), alexEp); err != sql.ErrNoRows {
		t.Fatalf("expected alex subscription deleted, got %v", err)
	}

	// Enforce per-user subscription cap (20) using direct DB insert for the first 20 so rate limit is not hit.
	now := db.NowRFC3339()
	for i := 0; i < 20; i++ {
		if _, err := env.q.UpsertPushSubscription(context.Background(), sqlc.UpsertPushSubscriptionParams{
			ID:        fmt.Sprintf("cap_%d", i),
			UserID:    env.jordan.ID,
			Endpoint:  fmt.Sprintf("https://push.example.com/jordan/%d", i),
			P256dh:    "BLhN5v1",
			Auth:      "tBHItJI",
			UserAgent: "test",
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("seed cap sub %d: %v", i, err)
		}
	}
	// Updating an existing endpoint owned by Jordan must still succeed at the cap.
	resp, body = env.do(t, http.MethodPost, "/api/push/subscribe", map[string]any{
		"endpoint": "https://push.example.com/jordan/0",
		"keys":     map[string]string{"p256dh": "UpdatedKey", "auth": "UpdatedAuth"},
	}, env.jordan.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected updating existing owned sub at cap to succeed, got %d: %s", resp.StatusCode, string(body))
	}
	// Adding a 21st distinct endpoint must be rejected with 422.
	resp, body = env.do(t, http.MethodPost, "/api/push/subscribe", map[string]any{
		"endpoint": "https://push.example.com/jordan/20",
		"keys":     map[string]string{"p256dh": "BLhN5v1", "auth": "tBHItJI"},
	}, env.jordan.ID)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 when exceeding 20-subscription cap, got %d: %s", resp.StatusCode, string(body))
	}
}

func TestPushEventFanOutAndGonePruning(t *testing.T) {
	env := newPushInviteEnv(t, true)
	sub := func(userID, ep string) {
		resp, body := env.do(t, http.MethodPost, "/api/push/subscribe", map[string]any{
			"endpoint": ep,
			"keys":     map[string]string{"p256dh": "BLhN5v1", "auth": "tBHItJI"},
		}, userID)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("subscribe %s failed (%d): %s", userID, resp.StatusCode, string(body))
		}
	}
	sub(env.alex.ID, "https://push.example.com/alex")
	sub(env.sam.ID, "https://push.example.com/sam-live")
	sub(env.sam.ID, "https://push.example.com/sam-gone")
	env.sender.errFor["https://push.example.com/sam-gone"] = push.ErrSubscriptionGone

	// 1. Expense created triggers push to Sam, never Alex, and prunes sam-gone.
	resp, body := env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", env.group.ID), map[string]any{
		"description":     "Dinner",
		"expense_date":    "2026-12-20",
		"amount_minor":    6000,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{env.alex.ID, env.sam.ID},
	}, env.alex.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create expense failed (%d): %s", resp.StatusCode, string(body))
	}
	var exp api.ExpenseDetailDTO
	_ = json.Unmarshal(body, &exp)

	wantExpURL := "/groups/" + env.group.ID + "/expenses/" + exp.ID
	env.flushPush(t)
	events := env.sender.events()
	if len(events) != 2 {
		t.Fatalf("expected 2 attempts to Sam devices, got %d: %+v", len(events), events)
	}
	for _, ev := range events {
		if ev.sub.UserID == env.alex.ID {
			t.Fatal("actor Alex must never be notified")
		}
		if ev.msg.Body != "Alex added Dinner ($60.00)" {
			t.Fatalf("unexpected push body: %q", ev.msg.Body)
		}
		if ev.msg.URL != wantExpURL {
			t.Fatalf("unexpected expense create push url: got %q, want %q", ev.msg.URL, wantExpURL)
		}
	}
	if _, err := env.q.GetPushSubscriptionByEndpoint(context.Background(), "https://push.example.com/sam-gone"); err != sql.ErrNoRows {
		t.Fatalf("expected gone subscription pruned, got %v", err)
	}

	// 2. Comment triggers push to Sam only.
	env.sender.reset()
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/comments", env.group.ID, exp.ID), map[string]string{
		"body": "Yum!",
	}, env.alex.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("comment failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 1 || got[0].sub.UserID != env.sam.ID || !strings.Contains(got[0].msg.Body, "commented on Dinner") || got[0].msg.URL != wantExpURL {
		t.Fatalf("unexpected comment push events: %+v", got)
	}

	// 3. Reaction triggers push once; idempotent retry sends 0 duplicate pushes.
	env.sender.reset()
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/reactions", env.group.ID), map[string]string{
		"entity_type": "expense",
		"entity_id":   exp.ID,
		"emoji":       "❤️",
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reaction failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 1 || !strings.Contains(got[0].msg.Body, "reacted ❤️") || got[0].msg.URL != wantExpURL {
		t.Fatalf("unexpected reaction push events: %+v", got)
	}
	env.sender.reset()
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/reactions", env.group.ID), map[string]string{
		"entity_type": "expense",
		"entity_id":   exp.ID,
		"emoji":       "❤️",
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("duplicate reaction failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 0 {
		t.Fatalf("expected 0 duplicate pushes on idempotent reaction retry, got %+v", got)
	}

	// 4. Recurring bill confirm triggers push to Sam deep-linked to the created expense.
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring", env.group.ID), map[string]any{
		"description":     "Internet",
		"amount_minor":    5000,
		"paid_by_user_id": env.alex.ID,
		"next_run_date":   "2026-12-01",
	}, env.alex.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create recurring failed (%d): %s", resp.StatusCode, string(body))
	}
	var rule api.RecurringRuleDTO
	_ = json.Unmarshal(body, &rule)
	env.sender.reset()
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring/%s/confirm", env.group.ID, rule.ID), map[string]any{
		"expected_run_date": "2026-12-01",
	}, env.alex.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("confirm recurring failed (%d): %s", resp.StatusCode, string(body))
	}
	var confirmOut struct {
		Expense api.ExpenseDetailDTO `json:"expense"`
	}
	if err := json.Unmarshal(body, &confirmOut); err != nil {
		t.Fatalf("decode confirm recurring: %v", err)
	}
	wantRecurringExpURL := "/groups/" + env.group.ID + "/expenses/" + confirmOut.Expense.ID
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 1 || got[0].sub.UserID != env.sam.ID || !strings.Contains(got[0].msg.Body, "confirmed recurring Internet") || got[0].msg.URL != wantRecurringExpURL {
		t.Fatalf("unexpected recurring confirm push events: %+v (want url %q)", got, wantRecurringExpURL)
	}

	// 5. Refund logged (pending) then confirmed triggers pushes to Sam deep-linked to parent expense.
	env.sender.reset()
	amt := int64(1000)
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", env.group.ID, exp.ID), map[string]any{
		"refund_date":  "2026-12-21",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": amt,
	}, env.alex.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("refund failed (%d): %s", resp.StatusCode, string(body))
	}
	var ref api.RefundDTO
	_ = json.Unmarshal(body, &ref)
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 1 || !strings.Contains(got[0].msg.Body, "pending $10.00 refund") || got[0].msg.URL != wantExpURL {
		t.Fatalf("unexpected pending refund push events: %+v (want url %q)", got, wantExpURL)
	}

	env.sender.reset()
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/refunds/%s", env.group.ID, ref.ID), map[string]any{
		"status": "confirmed",
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("confirm refund failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 1 || !strings.Contains(got[0].msg.Body, "confirmed $10.00 refund") || got[0].msg.URL != wantExpURL {
		t.Fatalf("unexpected confirmed refund push events: %+v (want url %q)", got, wantExpURL)
	}

	// Delete the refund so we can later test deleting a settled expense reversal push.
	resp, _ = env.do(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/refunds/%s", env.group.ID, ref.ID), nil, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete refund failed: %d", resp.StatusCode)
	}
	env.flushPush(t)

	// 6. Settlement triggers immediate push to Alex (actor is Sam) mentioning Settlement Line checkpoint and deep-linking to Alex's checkpoint.
	env.sender.reset()
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", env.group.ID), map[string]any{
		"from_user_id": env.sam.ID,
		"to_user_id":   env.alex.ID,
		"amount_minor": 5500,
		"method":       "venmo",
		"settled_date": "2026-12-22",
	}, env.sam.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("settlement failed (%d): %s", resp.StatusCode, string(body))
	}
	var stOut struct {
		NewCheckpoints []api.UserCheckpointDTO `json:"new_checkpoints"`
	}
	if err := json.Unmarshal(body, &stOut); err != nil {
		t.Fatalf("decode settlement: %v", err)
	}
	var alexCPID string
	for _, cp := range stOut.NewCheckpoints {
		if cp.UserID == env.alex.ID {
			alexCPID = cp.ID
		}
	}
	if alexCPID == "" {
		t.Fatalf("expected checkpoint for Alex in %+v", stOut.NewCheckpoints)
	}
	wantSettlementURL := "/groups/" + env.group.ID + "/settlements/" + alexCPID
	if got := env.sender.events(); len(got) != 1 || got[0].sub.UserID != env.alex.ID || !strings.Contains(got[0].msg.Body, "Settlement Line checkpoint") || got[0].msg.URL != wantSettlementURL {
		t.Fatalf("unexpected settlement push events: %+v (want url %q)", got, wantSettlementURL)
	}

	// 7. PATCH settled expense sends post-settlement adjustment push.
	env.sender.reset()
	resp, body = env.do(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", env.group.ID, exp.ID), map[string]any{
		"amount_minor": 7000,
	}, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch settled expense failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 1 || !strings.Contains(strings.ToLower(got[0].msg.Body), "post-settlement adjustment") || got[0].msg.URL != wantExpURL {
		t.Fatalf("unexpected settled edit push events: %+v", got)
	}

	// 8. DELETE settled expense sends post-settlement adjustment reversal push.
	env.sender.reset()
	resp, body = env.do(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", env.group.ID, exp.ID), nil, env.alex.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete settled expense failed (%d): %s", resp.StatusCode, string(body))
	}
	env.flushPush(t)
	if got := env.sender.events(); len(got) != 1 || !strings.Contains(strings.ToLower(got[0].msg.Body), "post-settlement adjustment reversal") || got[0].msg.URL != wantExpURL {
		t.Fatalf("unexpected settled delete push events: %+v", got)
	}
}

func TestGroupInvitesSecurityConcurrencyAndRateLimit(t *testing.T) {
	env := newPushInviteEnv(t, false)
	ctx := context.Background()

	// CSRF cross-site rejection on invite creation.
	resp, _, err := env.doWithHeaders(http.MethodPost, fmt.Sprintf("/api/groups/%s/invites", env.group.ID), nil, env.alex.ID, map[string]string{"Sec-Fetch-Site": "cross-site"})
	if err != nil {
		t.Fatalf("csrf invite err: %v", err)
	}
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-site invite creation, got %d", resp.StatusCode)
	}

	// Non-member Jordan cannot mint an invite for Household.
	resp, _ = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/invites", env.group.ID), nil, env.jordan.ID)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for non-member invite creation, got %d", resp.StatusCode)
	}

	// Alex creates an invite.
	resp, body := env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/invites", env.group.ID), nil, env.alex.ID)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite failed (%d): %s", resp.StatusCode, string(body))
	}
	assertPrivateNoStoreAndVaryCookie(t, resp, "POST /api/groups/{id}/invites")
	var created api.GroupInviteCreatedDTO
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatalf("decode invite: %v", err)
	}
	if created.Token == "" || created.InviteURL != "/invite/"+created.Token {
		t.Fatalf("unexpected created invite: %+v", created)
	}

	// Raw token must NEVER be stored in DB — only lowercase SHA-256 hex hash.
	var storedHash string
	if err := env.sqlDB.QueryRowContext(ctx, `SELECT token_hash FROM group_invites WHERE id = ?`, created.ID).Scan(&storedHash); err != nil {
		t.Fatalf("read stored token_hash: %v", err)
	}
	sum := sha256.Sum256([]byte(created.Token))
	wantHash := hex.EncodeToString(sum[:])
	if storedHash != wantHash || storedHash == created.Token {
		t.Fatalf("token_hash mismatch: got %q, want %q", storedHash, wantHash)
	}

	// Unauthenticated preview and accept return 401.
	resp, _ = env.do(t, http.MethodGet, "/api/invites/"+created.Token, nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated invite preview, got %d", resp.StatusCode)
	}
	resp, _ = env.do(t, http.MethodPost, "/api/invites/"+created.Token+"/accept", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated invite accept, got %d", resp.StatusCode)
	}

	// Unknown token returns 404.
	resp, _ = env.do(t, http.MethodGet, "/api/invites/not-a-valid-stored-token-12345", nil, env.jordan.ID)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown invite token, got %d", resp.StatusCode)
	}

	// Existing member (Sam) gets already_member=true and accepting returns 409 WITHOUT consuming the invite.
	resp, body = env.do(t, http.MethodGet, "/api/invites/"+created.Token, nil, env.sam.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preview as Sam failed (%d): %s", resp.StatusCode, string(body))
	}
	assertPrivateNoStoreAndVaryCookie(t, resp, "GET /api/invites/{token}")
	var preview api.InvitePreviewDTO
	_ = json.Unmarshal(body, &preview)
	if preview.Status != "valid" || !preview.AlreadyMember {
		t.Fatalf("unexpected Sam preview: %+v", preview)
	}
	resp, _ = env.do(t, http.MethodPost, "/api/invites/"+created.Token+"/accept", nil, env.sam.ID)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 when existing member accepts invite, got %d", resp.StatusCode)
	}

	// Concurrent double-accept race: collect results over a channel and assert on main goroutine.
	outsider, err := env.q.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_casey", Email: "casey@example.com", Name: "Casey", CreatedAt: db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create outsider: %v", err)
	}
	type raceResult struct {
		userID string
		status int
		err    error
	}
	results := make(chan raceResult, 2)
	var wg sync.WaitGroup
	for _, uid := range []string{env.jordan.ID, outsider.ID} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			r, _, reqErr := env.doWithHeaders(http.MethodPost, "/api/invites/"+created.Token+"/accept", nil, id, nil)
			st := 0
			if r != nil {
				st = r.StatusCode
			}
			results <- raceResult{userID: id, status: st, err: reqErr}
		}(uid)
	}
	wg.Wait()
	close(results)

	var winnerID string
	var wins, conflicts int
	for res := range results {
		if res.err != nil {
			t.Fatalf("concurrent accept request failed for %s: %v", res.userID, res.err)
		}
		switch res.status {
		case http.StatusOK:
			wins++
			winnerID = res.userID
		case http.StatusConflict:
			conflicts++
		default:
			t.Fatalf("unexpected concurrent accept status %d for %s", res.status, res.userID)
		}
	}
	if wins != 1 || conflicts != 1 {
		t.Fatalf("expected 1 win and 1 conflict, got wins=%d conflicts=%d", wins, conflicts)
	}

	// Verify post-race DB state: only 1 new group_members row and accepted_by == winnerID.
	var memberCount int
	if err := env.sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM group_members WHERE group_id = ?`, env.group.ID).Scan(&memberCount); err != nil {
		t.Fatalf("count members: %v", err)
	}
	if memberCount != 3 {
		t.Fatalf("expected 3 total members (Alex, Sam, winner), got %d", memberCount)
	}
	var acceptedBy string
	if err := env.sqlDB.QueryRowContext(ctx, `SELECT accepted_by FROM group_invites WHERE id = ?`, created.ID).Scan(&acceptedBy); err != nil {
		t.Fatalf("read accepted_by: %v", err)
	}
	if acceptedBy != winnerID {
		t.Fatalf("expected accepted_by=%q matching HTTP 200 winner, got %q", winnerID, acceptedBy)
	}

	// Reopening used invite shows status="used" and replay returns 409.
	resp, body = env.do(t, http.MethodGet, "/api/invites/"+created.Token, nil, env.jordan.ID)
	_ = json.Unmarshal(body, &preview)
	if preview.Status != "used" {
		t.Fatalf("expected used status after accept, got %+v", preview)
	}
	resp, _ = env.do(t, http.MethodPost, "/api/invites/"+created.Token+"/accept", nil, outsider.ID)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on used invite replay, got %d", resp.StatusCode)
	}

	// Expired invite returns status="expired" and accept returns 410.
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/invites", env.group.ID), nil, env.alex.ID)
	var expInv api.GroupInviteCreatedDTO
	_ = json.Unmarshal(body, &expInv)
	past := time.Now().UTC().Add(-time.Hour).Format(db.FixedWidthRFC3339Layout)
	if _, err := env.sqlDB.ExecContext(ctx, `UPDATE group_invites SET expires_at = ? WHERE id = ?`, past, expInv.ID); err != nil {
		t.Fatalf("backdate invite: %v", err)
	}
	resp, body = env.do(t, http.MethodGet, "/api/invites/"+expInv.Token, nil, env.jordan.ID)
	_ = json.Unmarshal(body, &preview)
	if preview.Status != "expired" {
		t.Fatalf("expected expired status, got %+v", preview)
	}
	resp, _ = env.do(t, http.MethodPost, "/api/invites/"+expInv.Token+"/accept", nil, env.jordan.ID)
	if resp.StatusCode != http.StatusGone {
		t.Fatalf("expected 410 for expired invite accept, got %d", resp.StatusCode)
	}

	// Revoked invite returns status="revoked" and accept returns 410.
	resp, body = env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/invites", env.group.ID), nil, env.alex.ID)
	var revInv api.GroupInviteCreatedDTO
	_ = json.Unmarshal(body, &revInv)
	if _, err := env.q.RevokeGroupInvite(ctx, sqlc.RevokeGroupInviteParams{
		RevokedAt: sql.NullString{String: db.NowRFC3339(), Valid: true},
		ID:        revInv.ID,
		GroupID:   env.group.ID,
	}); err != nil {
		t.Fatalf("revoke invite: %v", err)
	}
	resp, body = env.do(t, http.MethodGet, "/api/invites/"+revInv.Token, nil, env.jordan.ID)
	_ = json.Unmarshal(body, &preview)
	if preview.Status != "revoked" {
		t.Fatalf("expected revoked status, got %+v", preview)
	}
	resp, _ = env.do(t, http.MethodPost, "/api/invites/"+revInv.Token+"/accept", nil, env.jordan.ID)
	if resp.StatusCode != http.StatusGone {
		t.Fatalf("expected 410 for revoked invite accept, got %d", resp.StatusCode)
	}

	// Rate limit check on POST /api/groups/{id}/invites (already created 3; next 17 succeed, 21st returns 429).
	for i := 3; i < 20; i++ {
		r, b := env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/invites", env.group.ID), nil, env.alex.ID)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("invite %d expected 201, got %d: %s", i, r.StatusCode, string(b))
		}
	}
	r, _ := env.do(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/invites", env.group.ID), nil, env.alex.ID)
	if r.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after 20 invites/hour, got %d", r.StatusCode)
	}
}
