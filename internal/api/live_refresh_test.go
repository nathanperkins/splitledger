package api_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

type sseFrame struct {
	ID    string
	Event string
	Data  string
}

func readNextSSEFrame(t *testing.T, r *bufio.Reader) sseFrame {
	t.Helper()
	var frame sseFrame
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read sse line: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if frame.Event != "" || frame.Data != "" || frame.ID != "" {
				return frame
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			// SSE heartbeat comment.
			continue
		}
		if v, ok := strings.CutPrefix(line, "id: "); ok {
			frame.ID = v
		} else if v, ok := strings.CutPrefix(line, "event: "); ok {
			frame.Event = v
		} else if v, ok := strings.CutPrefix(line, "data: "); ok {
			if frame.Data != "" {
				frame.Data += "\n"
			}
			frame.Data += v
		}
	}
}

func TestGroupEventHub(t *testing.T) {
	hub := api.NewGroupEventHub()
	defer hub.Close()

	if rev := hub.Revision("grp-a"); rev != 0 {
		t.Fatalf("initial revision = %d, want 0", rev)
	}

	revA, chA, unsubA := hub.Subscribe("grp-a")
	revB, chB, unsubB := hub.Subscribe("grp-b")
	if revA != 0 || revB != 0 {
		t.Fatalf("subscribe revisions = (%d, %d), want (0, 0)", revA, revB)
	}

	// Multiple Notify calls must not block a slow subscriber and should coalesce.
	if got := hub.Notify("grp-a"); got != 1 {
		t.Fatalf("notify 1 = %d, want 1", got)
	}
	if got := hub.Notify("grp-a"); got != 2 {
		t.Fatalf("notify 2 = %d, want 2", got)
	}
	if got := hub.Notify("grp-a"); got != 3 {
		t.Fatalf("notify 3 = %d, want 3", got)
	}

	select {
	case <-chA:
		if rev := hub.Revision("grp-a"); rev != 3 {
			t.Fatalf("coalesced latest revision = %d, want 3", rev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for grp-a notification")
	}

	// Multi-group isolation: grp-b must remain quiet.
	select {
	case <-chB:
		t.Fatal("grp-b subscriber unexpectedly notified for grp-a event")
	default:
	}

	// Unsubscribe is idempotent and stops further delivery.
	unsubA()
	unsubA()
	hub.Notify("grp-a")
	select {
	case <-chA:
		t.Fatal("unsubscribed grp-a listener received notification")
	default:
	}

	// Close terminates done channel and is idempotent.
	unsubB()
	hub.Close()
	hub.Close()
	select {
	case <-hub.Done():
	default:
		t.Fatal("expected hub Done() channel to be closed")
	}
}

type liveRefreshTestEnv struct {
	server   *httptest.Server
	sessions *auth.SessionManager
	hub      *api.GroupEventHub
	alex     sqlc.User
	sam      sqlc.User
	outsider sqlc.User
	group    sqlc.Group
	cancel   context.CancelFunc
}

func newLiveRefreshTestEnv(t *testing.T) *liveRefreshTestEnv {
	t.Helper()
	ctx := context.Background()
	sqlDB := api.OpenTestDB(t)
	q := sqlc.New(sqlDB)
	sessions, err := auth.NewSessionManager([]byte("live-refresh-unit-test-key-32b!!"), false)
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	now := db.NowRFC3339()

	alex, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: db.NewID(), Email: "alex@example.com", Name: "Alex", CreatedAt: now})
	if err != nil {
		t.Fatalf("create alex: %v", err)
	}
	sam, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: db.NewID(), Email: "sam@example.com", Name: "Sam", CreatedAt: now})
	if err != nil {
		t.Fatalf("create sam: %v", err)
	}
	outsider, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: db.NewID(), Email: "pat@example.com", Name: "Pat", CreatedAt: now})
	if err != nil {
		t.Fatalf("create outsider: %v", err)
	}
	group, err := q.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID:                     db.NewID(),
		Name:                   "Household",
		Icon:                   "🏠",
		DefaultSplitMode:       "equal",
		DefaultSplitConfigJson: "{}",
		SimplifyDebts:          1,
		CategoryIconsJson:      "{}",
		CreatedAt:              now,
	})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	for _, m := range []struct {
		id   string
		role string
	}{{alex.ID, "owner"}, {sam.ID, "member"}} {
		if err := q.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
			GroupID:  group.ID,
			UserID:   m.id,
			Role:     m.role,
			JoinedAt: now,
		}); err != nil {
			t.Fatalf("add member: %v", err)
		}
	}

	shutdownCtx, cancel := context.WithCancel(context.Background())
	hub := api.NewGroupEventHub()
	router, _ := api.NewRouter(api.Deps{
		DB:          sqlDB,
		Queries:     q,
		Sessions:    sessions,
		Env:         "test",
		GroupEvents: hub,
		ShutdownCtx: shutdownCtx,
	})
	ts := httptest.NewServer(router)
	t.Cleanup(func() {
		cancel()
		hub.Close()
		ts.Close()
	})
	return &liveRefreshTestEnv{
		server:   ts,
		sessions: sessions,
		hub:      hub,
		alex:     alex,
		sam:      sam,
		outsider: outsider,
		group:    group,
		cancel:   cancel,
	}
}

func (e *liveRefreshTestEnv) cookieFor(t *testing.T, userID string) *http.Cookie {
	t.Helper()
	tok, err := e.sessions.Sign(userID)
	if err != nil {
		t.Fatalf("sign session cookie: %v", err)
	}
	return e.sessions.BuildCookie(tok)
}

func (e *liveRefreshTestEnv) doJSON(t *testing.T, method, path string, body any, userID string) (*http.Response, []byte) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req, err := http.NewRequest(method, e.server.URL+path, &buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if userID != "" {
		req.AddCookie(e.cookieFor(t, userID))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request %s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, raw
}

func (e *liveRefreshTestEnv) openSSE(t *testing.T, ctx context.Context, path, userID, lastEventID string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.server.URL+path, nil)
	if err != nil {
		t.Fatalf("new sse request: %v", err)
	}
	if userID != "" {
		req.AddCookie(e.cookieFor(t, userID))
	}
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("open sse: %v", err)
	}
	return resp
}

func TestLiveRefreshSSEAuthAndHeaders(t *testing.T) {
	env := newLiveRefreshTestEnv(t)
	eventsPath := "/api/groups/" + env.group.ID + "/events"

	// Unauthenticated request (even with a bogus query token) returns 401.
	resp := env.openSSE(t, context.Background(), eventsPath+"?token=not-accepted", "", "")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", resp.StatusCode)
	}

	// Non-member returns 403.
	resp = env.openSSE(t, context.Background(), eventsPath, env.outsider.ID, "")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member status = %d, want 403", resp.StatusCode)
	}

	// Missing group returns 404.
	resp = env.openSSE(t, context.Background(), "/api/groups/does-not-exist/events", env.alex.ID, "")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing group status = %d, want 404", resp.StatusCode)
	}

	// Authorized member receives SSE headers and lightweight ready event.
	streamCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resp = env.openSSE(t, streamCtx, eventsPath, env.alex.ID, "")
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("member sse status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("Cache-Control = %q, want private, no-store", cc)
	}
	if xa := resp.Header.Get("X-Accel-Buffering"); xa != "no" {
		t.Fatalf("X-Accel-Buffering = %q, want no", xa)
	}
	if vary := resp.Header.Get("Vary"); vary != "Cookie" {
		t.Fatalf("Vary = %q, want Cookie", vary)
	}

	frame := readNextSSEFrame(t, bufio.NewReader(resp.Body))
	if frame.Event != "ready" {
		t.Fatalf("initial event = %q, want ready", frame.Event)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(frame.Data), &payload); err != nil {
		t.Fatalf("decode ready data %q: %v", frame.Data, err)
	}
	epoch, _ := payload["epoch"].(string)
	if len(payload) != 3 || payload["group_id"] != env.group.ID || payload["revision"] != float64(0) || epoch == "" || epoch != env.hub.Epoch() {
		t.Fatalf("unexpected ready payload: %#v (want epoch=%q)", payload, env.hub.Epoch())
	}
}

func TestLiveRefreshSSEMutationsAndCatchUp(t *testing.T) {
	env := newLiveRefreshTestEnv(t)
	eventsPath := "/api/groups/" + env.group.ID + "/events"

	streamCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp := env.openSSE(t, streamCtx, eventsPath, env.sam.ID, "")
	defer func() { _ = resp.Body.Close() }()
	reader := bufio.NewReader(resp.Body)

	ready := readNextSSEFrame(t, reader)
	if ready.Event != "ready" || ready.ID != "0" {
		t.Fatalf("ready frame = %+v, want event=ready id=0", ready)
	}

	// Failed mutation (invalid amount) must NOT bump revision or emit SSE update.
	badResp, _ := env.doJSON(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"payee":           "Bad Store",
		"amount_minor":    -50,
		"paid_by_user_id": env.alex.ID,
		"expense_date":    "2026-12-28",
		"split_mode":      "equal",
	}, env.alex.ID)
	if badResp.StatusCode < 400 {
		t.Fatalf("expected invalid expense to fail, got %d", badResp.StatusCode)
	}
	if rev := env.hub.Revision(env.group.ID); rev != 0 {
		t.Fatalf("revision bumped on failed mutation: %d", rev)
	}

	// 1. Create expense -> revision 1, no sensitive fields in payload.
	expResp, expRaw := env.doJSON(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"payee":           "Secret Merchant",
		"description":     "Private Note",
		"category":        "Groceries",
		"amount_minor":    4200,
		"paid_by_user_id": env.alex.ID,
		"expense_date":    "2026-12-28",
		"split_mode":      "equal",
		"participants":    []string{env.alex.ID, env.sam.ID},
	}, env.alex.ID)
	if expResp.StatusCode != http.StatusOK && expResp.StatusCode != http.StatusCreated {
		t.Fatalf("create expense status=%d body=%s", expResp.StatusCode, string(expRaw))
	}
	var expDTO struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(expRaw, &expDTO); err != nil {
		t.Fatalf("decode expense: %v", err)
	}

	upd1 := readNextSSEFrame(t, reader)
	if upd1.Event != "update" || upd1.ID != "1" {
		t.Fatalf("expense update frame = %+v, want event=update id=1", upd1)
	}
	if strings.Contains(upd1.Data, "Secret Merchant") || strings.Contains(upd1.Data, "Private Note") || strings.Contains(upd1.Data, "4200") {
		t.Fatalf("SSE payload leaked sensitive expense data: %s", upd1.Data)
	}

	// 2. Create comment -> revision 2.
	cResp, cRaw := env.doJSON(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses/"+expDTO.ID+"/comments", map[string]any{
		"body": "Thanks for grabbing groceries",
	}, env.alex.ID)
	if cResp.StatusCode != http.StatusOK && cResp.StatusCode != http.StatusCreated {
		t.Fatalf("create comment status=%d body=%s", cResp.StatusCode, string(cRaw))
	}
	upd2 := readNextSSEFrame(t, reader)
	if upd2.Event != "update" || upd2.ID != "2" {
		t.Fatalf("comment update frame = %+v, want event=update id=2", upd2)
	}

	// 3. Update group budgets -> revision 3.
	bResp, bRaw := env.doJSON(t, http.MethodPut, "/api/groups/"+env.group.ID+"/budgets", map[string]any{
		"overall_target_minor":   100000,
		"overall_alerts_enabled": false,
		"categories":             []any{},
	}, env.alex.ID)
	if bResp.StatusCode != http.StatusOK {
		t.Fatalf("put budgets status=%d body=%s", bResp.StatusCode, string(bRaw))
	}
	upd3 := readNextSSEFrame(t, reader)
	if upd3.Event != "update" || upd3.ID != "3" {
		t.Fatalf("budget update frame = %+v, want event=update id=3", upd3)
	}

	// 4. Record settlement -> revision 4.
	sResp, sRaw := env.doJSON(t, http.MethodPost, "/api/groups/"+env.group.ID+"/settlements", map[string]any{
		"from_user_id": env.sam.ID,
		"to_user_id":   env.alex.ID,
		"amount_minor": 2100,
		"method":       "venmo",
		"settled_date": "2026-12-28",
	}, env.sam.ID)
	if sResp.StatusCode != http.StatusOK && sResp.StatusCode != http.StatusCreated {
		t.Fatalf("create settlement status=%d body=%s", sResp.StatusCode, string(sRaw))
	}
	upd4 := readNextSSEFrame(t, reader)
	if upd4.Event != "update" || upd4.ID != "4" {
		t.Fatalf("settlement update frame = %+v, want event=update id=4", upd4)
	}

	// 5. Profile update triggers notifyUserGroupsChanged -> revision 5.
	pResp, pRaw := env.doJSON(t, http.MethodPatch, "/api/auth/me", map[string]any{
		"name": "Alex Updated",
	}, env.alex.ID)
	if pResp.StatusCode != http.StatusOK {
		t.Fatalf("update profile status=%d body=%s", pResp.StatusCode, string(pRaw))
	}
	upd5 := readNextSSEFrame(t, reader)
	if upd5.Event != "update" || upd5.ID != "5" {
		t.Fatalf("profile update frame = %+v, want event=update id=5", upd5)
	}

	// 6. Reconnect with Last-Event-ID: 0 -> immediate ready + catch-up update.
	recCtx, recCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer recCancel()
	recResp := env.openSSE(t, recCtx, eventsPath, env.sam.ID, "0")
	defer func() { _ = recResp.Body.Close() }()
	recReader := bufio.NewReader(recResp.Body)
	recReady := readNextSSEFrame(t, recReader)
	if recReady.Event != "ready" || recReady.ID != "5" {
		t.Fatalf("reconnect ready = %+v, want event=ready id=5", recReady)
	}
	recCatchUp := readNextSSEFrame(t, recReader)
	if recCatchUp.Event != "update" || recCatchUp.ID != "5" {
		t.Fatalf("reconnect catch-up = %+v, want event=update id=5", recCatchUp)
	}

	// 7. Query param ?since=2 also triggers immediate catch-up.
	sinceCtx, sinceCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer sinceCancel()
	sinceResp := env.openSSE(t, sinceCtx, eventsPath+"?since=2", env.sam.ID, "")
	defer func() { _ = sinceResp.Body.Close() }()
	sinceReader := bufio.NewReader(sinceResp.Body)
	if f := readNextSSEFrame(t, sinceReader); f.Event != "ready" || f.ID != "5" {
		t.Fatalf("since ready = %+v, want event=ready id=5", f)
	}
	if f := readNextSSEFrame(t, sinceReader); f.Event != "update" || f.ID != "5" {
		t.Fatalf("since catch-up = %+v, want event=update id=5", f)
	}

	// 8. Epoch mismatch triggers immediate catch-up even when revision matches.
	epCtx, epCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer epCancel()
	epResp := env.openSSE(t, epCtx, eventsPath+"?since=5&epoch=previous-boot-epoch", env.sam.ID, "")
	defer func() { _ = epResp.Body.Close() }()
	epReader := bufio.NewReader(epResp.Body)
	if f := readNextSSEFrame(t, epReader); f.Event != "ready" || f.ID != "5" {
		t.Fatalf("epoch mismatch ready = %+v, want event=ready id=5", f)
	}
	if f := readNextSSEFrame(t, epReader); f.Event != "update" || f.ID != "5" {
		t.Fatalf("epoch mismatch catch-up = %+v, want event=update id=5", f)
	}

	// 9. Invalid/overflowing Last-Event-ID and ?since= are ignored cleanly.
	invCtx, invCancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer invCancel()
	invResp := env.openSSE(t, invCtx, eventsPath+"?since=999999999999999999999999999999", env.sam.ID, "not-a-number")
	defer func() { _ = invResp.Body.Close() }()
	if invResp.StatusCode != http.StatusOK {
		t.Fatalf("invalid since/Last-Event-ID status = %d, want 200", invResp.StatusCode)
	}
	invReader := bufio.NewReader(invResp.Body)
	if f := readNextSSEFrame(t, invReader); f.Event != "ready" || f.ID != "5" {
		t.Fatalf("invalid since ready = %+v, want event=ready id=5", f)
	}
}

func TestLiveRefreshSSEShutdownCancelsOpenStream(t *testing.T) {
	env := newLiveRefreshTestEnv(t)
	eventsPath := "/api/groups/" + env.group.ID + "/events"

	reqCtx, reqCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer reqCancel()
	resp := env.openSSE(t, reqCtx, eventsPath, env.alex.ID, "")
	defer func() { _ = resp.Body.Close() }()

	reader := bufio.NewReader(resp.Body)
	if f := readNextSSEFrame(t, reader); f.Event != "ready" {
		t.Fatalf("expected ready event, got %+v", f)
	}

	env.cancel()

	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, reader)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected clean EOF on shutdown cancel, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SSE stream did not close promptly on shutdown context cancel")
	}
}

func TestLiveRefreshSSEHubCloseCancelsOpenStream(t *testing.T) {
	env := newLiveRefreshTestEnv(t)
	eventsPath := "/api/groups/" + env.group.ID + "/events"

	reqCtx, reqCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer reqCancel()
	resp := env.openSSE(t, reqCtx, eventsPath, env.alex.ID, "")
	defer func() { _ = resp.Body.Close() }()

	reader := bufio.NewReader(resp.Body)
	if f := readNextSSEFrame(t, reader); f.Event != "ready" {
		t.Fatalf("expected ready event, got %+v", f)
	}

	env.hub.Close()

	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, reader)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected clean EOF on hub.Close(), got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SSE stream did not close promptly on hub.Close()")
	}
}
