package push

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
)

type memStore struct {
	mu      sync.Mutex
	subs    []Subscription
	deleted []string
}

func (m *memStore) ListGroupSubscriptions(_ context.Context, _ string) ([]Subscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Subscription, len(m.subs))
	copy(out, m.subs)
	return out, nil
}

func (m *memStore) ListUserSubscriptions(_ context.Context, userID string) ([]Subscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Subscription
	for _, s := range m.subs {
		if s.UserID == userID {
			out = append(out, s)
		}
	}
	return out, nil
}

func (m *memStore) DeleteSubscription(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deleted = append(m.deleted, id)
	return nil
}

type sentCall struct {
	sub Subscription
	msg Message
}

type stubSender struct {
	mu     sync.Mutex
	calls  []sentCall
	errFor map[string]error
	panic  bool
	fn     func(ctx context.Context, sub Subscription, msg Message) error
}

func (s *stubSender) Send(ctx context.Context, sub Subscription, msg Message) error {
	if s.panic {
		panic("boom")
	}
	if s.fn != nil {
		return s.fn(ctx, sub, msg)
	}
	s.mu.Lock()
	s.calls = append(s.calls, sentCall{sub: sub, msg: msg})
	err := s.errFor[sub.ID]
	s.mu.Unlock()
	return err
}

func generateTestVAPIDKeys(t *testing.T) (pub, priv string) {
	t.Helper()
	privKey, pubKey, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		t.Fatalf("GenerateVAPIDKeys: %v", err)
	}
	return pubKey, privKey
}

func generateTestSubscriptionKeys(t *testing.T) (p256dh, auth string) {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate P-256 key: %v", err)
	}
	authBytes := make([]byte, 16)
	if _, err := rand.Read(authBytes); err != nil {
		t.Fatalf("generate auth secret: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
		base64.RawURLEncoding.EncodeToString(authBytes)
}

func TestServiceDisabledIsNoOp(t *testing.T) {
	store := &memStore{
		subs: []Subscription{
			{ID: "s1", UserID: "u_sam", Endpoint: "https://push.example.com/1", P256dh: "k1", Auth: "a1"},
		},
	}
	sender := &stubSender{}

	for _, tc := range []struct {
		name string
		svc  *Service
	}{
		{"nil service", nil},
		{"nil sender", NewService(store, nil, "pub")},
		{"nil store", NewService(nil, sender, "pub")},
		{"empty public key", NewService(store, sender, "   ")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.svc.Enabled() {
				t.Fatalf("expected disabled service")
			}
			if tc.svc.VAPIDPublicKey() != "" {
				t.Fatalf("expected empty public key when disabled")
			}
			tc.svc.NotifyGroup(context.Background(), "g1", "u_alex", Message{Title: "Hi", Body: "Test"})
		})
	}
	if len(sender.calls) != 0 {
		t.Fatalf("expected 0 sends when disabled, got %d", len(sender.calls))
	}
}

func TestNotifyGroupSkipsActorAndFansOutAcrossDevices(t *testing.T) {
	store := &memStore{
		subs: []Subscription{
			{ID: "s_alex_1", UserID: "u_alex", Endpoint: "https://push.example.com/alex-1", P256dh: "k", Auth: "a"},
			{ID: "s_sam_1", UserID: "u_sam", Endpoint: "https://push.example.com/sam-1", P256dh: "k", Auth: "a"},
			{ID: "s_sam_2", UserID: "u_sam", Endpoint: "https://push.example.com/sam-2", P256dh: "k", Auth: "a"},
			{ID: "s_jordan_1", UserID: "u_jordan", Endpoint: "https://push.example.com/jordan-1", P256dh: "k", Auth: "a"},
		},
	}
	sender := &stubSender{}
	svc := NewService(store, sender, "test-vapid-pub")

	svc.NotifyGroup(context.Background(), "g_home", "u_alex", Message{
		Title: "Household",
		Body:  "Alex added Dinner ($60.00)",
		URL:   "https://evil.example/phish",
		Tag:   "expense-1",
	})

	if len(sender.calls) != 3 {
		t.Fatalf("expected 3 deliveries (skipping actor), got %d", len(sender.calls))
	}
	for _, c := range sender.calls {
		if c.sub.UserID == "u_alex" {
			t.Fatalf("must never notify actor u_alex")
		}
		if c.msg.URL != "/" {
			t.Fatalf("expected unsafe URL to sanitize to '/', got %q", c.msg.URL)
		}
	}
}

func TestNotifyGroupBoundedConcurrencyAndPruning(t *testing.T) {
	store := &memStore{
		subs: []Subscription{
			{ID: "s_gone", UserID: "u_sam", Endpoint: "https://push.example.com/gone", P256dh: "k", Auth: "a"},
			{ID: "s_err", UserID: "u_sam", Endpoint: "https://push.example.com/err", P256dh: "k", Auth: "a"},
			{ID: "s_ok", UserID: "u_jordan", Endpoint: "https://push.example.com/ok", P256dh: "k", Auth: "a"},
			{ID: "s_bad", UserID: "u_jordan", Endpoint: "http://127.0.0.1/ssrf", P256dh: "k", Auth: "a"},
		},
	}
	sender := &stubSender{
		errFor: map[string]error{
			"s_gone": ErrSubscriptionGone,
			"s_err":  errors.New("temporary 503"),
		},
	}
	svc := NewService(store, sender, "test-vapid-pub")
	svc.NotifyGroup(context.Background(), "g_home", "u_alex", Message{Title: "Household", Body: "Test", URL: "/?tab=ledger"})

	if len(store.deleted) != 1 || store.deleted[0] != "s_gone" {
		t.Fatalf("expected only s_gone pruned, got %v", store.deleted)
	}
	if len(sender.calls) != 3 {
		t.Fatalf("expected invalid SSRF endpoint skipped and 3 sends attempted, got %d", len(sender.calls))
	}
	for _, c := range sender.calls {
		if c.msg.URL != "/?tab=ledger" {
			t.Fatalf("expected relative URL preserved, got %q", c.msg.URL)
		}
	}

	// Verify panic recovery.
	panicSvc := NewService(store, &stubSender{panic: true}, "test-vapid-pub")
	panicSvc.NotifyGroup(context.Background(), "g_home", "u_alex", Message{Title: "Household", Body: "Panic"})

	// Verify concurrent fan-out is bounded to maxConcurrentFanOut (4).
	many := make([]Subscription, 0, 8)
	for i := 0; i < 8; i++ {
		many = append(many, Subscription{
			ID: "s_" + string(rune('a'+i)), UserID: "u_sam",
			Endpoint: "https://push.example.com/" + string(rune('a'+i)), P256dh: "k", Auth: "a",
		})
	}
	var inFlight, maxSeen atomic.Int32
	reachedLimit := make(chan struct{})
	var openOnce sync.Once
	concSender := &stubSender{
		fn: func(ctx context.Context, _ Subscription, _ Message) error {
			cur := inFlight.Add(1)
			defer inFlight.Add(-1)
			for {
				prev := maxSeen.Load()
				if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
					break
				}
			}
			if cur >= maxConcurrentFanOut {
				openOnce.Do(func() { close(reachedLimit) })
			}
			timer := time.NewTimer(time.Second)
			defer timer.Stop()
			select {
			case <-reachedLimit:
			case <-ctx.Done():
			case <-timer.C:
			}
			return nil
		},
	}
	NewService(&memStore{subs: many}, concSender, "test-vapid-pub").NotifyGroup(
		context.Background(), "g_home", "u_alex", Message{Title: "Household", Body: "FanOut"},
	)
	if got := maxSeen.Load(); got < 2 || got > maxConcurrentFanOut {
		t.Fatalf("expected concurrency in [2..%d], got %d", maxConcurrentFanOut, got)
	}
}

func TestValidateEndpointSSRF(t *testing.T) {
	valid := []string{
		"https://fcm.googleapis.com/fcm/send/abc123",
		"https://fcm.googleapis.com:443/fcm/send/abc123",
		"https://updates.push.services.mozilla.com/wpush/v2/token",
		"https://web.push.apple.com/QAbc123",
		"https://push.example.com/sub/sam",
	}
	for _, raw := range valid {
		if err := ValidateEndpoint(raw); err != nil {
			t.Errorf("expected valid endpoint %q, got error: %v", raw, err)
		}
	}

	invalid := []string{
		"",
		"http://fcm.googleapis.com/fcm/send/abc",
		"file:///etc/passwd",
		"https://push.example.com:8443/sub",
		"https://localhost/push",
		"https://sub.localhost/push",
		"https://printer.local/push",
		"https://metadata.google.internal/computeMetadata/v1/",
		"https://127.0.0.1/push",
		"https://[::1]/push",
		"https://[::ffff:127.0.0.1]/push",
		"https://[fe80::1%25eth0]/push",
		"https://10.0.0.1/push",
		"https://172.16.0.1/push",
		"https://192.168.1.1/push",
		"https://169.254.169.254/latest/meta-data/",
		"https://100.64.0.1/push",
		"https://192.0.2.1/push",
		"https://198.18.0.1/push",
		"https://198.51.100.1/push",
		"https://203.0.113.1/push",
		"https://240.0.0.1/push",
		"https://[64:ff9b::1]/push",
		"https://[2001:db8::1]/push",
		"https://[fec0::1]/push",
		"https://0.0.0.0/push",
		"https://user:pass@push.example.com/sub",
		"https://push.example.com/sub#frag",
	}
	for _, raw := range invalid {
		if err := ValidateEndpoint(raw); err == nil {
			t.Errorf("expected endpoint %q to be rejected", raw)
		}
	}
}

func TestValidateSubscriptionKeyAndVAPIDKeys(t *testing.T) {
	if err := ValidateSubscriptionKey("BLhN5v1a-_+/=", "p256dh"); err != nil {
		t.Fatalf("expected valid key, got %v", err)
	}
	for _, bad := range []string{"", "   ", "bad key!", strings.Repeat("a", maxKeyLen+1)} {
		if err := ValidateSubscriptionKey(bad, "p256dh"); err == nil {
			t.Fatalf("expected key %q to fail validation", bad)
		}
	}

	pub, priv := generateTestVAPIDKeys(t)
	if _, err := NewWebPushSender(pub, priv, "MAILTO:admin@example.com"); err != nil {
		t.Fatalf("expected valid VAPID keys with uppercase MAILTO, got %v", err)
	}
	if _, err := NewWebPushSender("not-valid", priv, ""); err == nil {
		t.Fatal("expected invalid VAPID public key rejected")
	}
	if _, err := NewWebPushSender(pub, base64.RawURLEncoding.EncodeToString([]byte("short")), ""); err == nil {
		t.Fatal("expected short VAPID private key rejected")
	}
}

func TestWebPushSenderTransportHardening(t *testing.T) {
	pub, priv := generateTestVAPIDKeys(t)
	sender, err := NewWebPushSender(pub, priv, "mailto:test@example.com")
	if err != nil {
		t.Fatalf("NewWebPushSender: %v", err)
	}

	transport, ok := sender.httpClient.Transport.(*http.Transport)
	if !ok {
		t.Fatal("expected *http.Transport")
	}
	if transport.Proxy != nil {
		t.Fatal("expected Proxy == nil on WebPushSender transport")
	}

	// Dual-stack fallback: IPv6 fails, IPv4 succeeds.
	var dialed []string
	sender.lookupIPs = func(_ context.Context, _ string) ([]netip.Addr, error) {
		return []netip.Addr{
			netip.MustParseAddr("2606:2800:220:1:248:1893:25c8:1946"),
			netip.MustParseAddr("93.184.216.34"),
		}, nil
	}
	c1, c2 := net.Pipe()
	defer func() { _ = c1.Close(); _ = c2.Close() }()
	sender.dialFn = func(_ context.Context, _ string, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		if strings.HasPrefix(addr, "[") {
			return nil, errors.New("ipv6 unreachable")
		}
		return c1, nil
	}
	conn, err := sender.safeDialContext(context.Background(), "tcp", "push.example.com:443")
	if err != nil {
		t.Fatalf("expected IPv4 fallback to succeed, got %v", err)
	}
	if conn != c1 || len(dialed) != 2 {
		t.Fatalf("expected 2 dial attempts ending with IPv4, got %v", dialed)
	}

	// Reject entire resolution if ANY returned IP is blocked.
	sender.lookupIPs = func(_ context.Context, _ string) ([]netip.Addr, error) {
		return []netip.Addr{
			netip.MustParseAddr("93.184.216.34"),
			netip.MustParseAddr("127.0.0.1"),
		}, nil
	}
	if _, err := sender.safeDialContext(context.Background(), "tcp", "push.example.com:443"); err == nil {
		t.Fatal("expected blocked IP in DNS response to be rejected")
	}

	// TLS test server exercises Send status handling, redirect blocking, and URL-error redaction.
	var statusCode atomic.Int32
	statusCode.Store(http.StatusCreated)
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		code := int(statusCode.Load())
		if code == http.StatusFound {
			w.Header().Set("Location", "http://127.0.0.1/internal")
		}
		w.WriteHeader(code)
	}))
	defer tlsSrv.Close()

	// Point sender's HTTP client at the TLS test server while retaining CheckRedirect behavior.
	testTransport := tlsSrv.Client().Transport.(*http.Transport).Clone()
	testTransport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, tlsSrv.Listener.Addr().String())
	}
	sender.httpClient = &http.Client{
		Transport:     testTransport,
		Timeout:       2 * time.Second,
		CheckRedirect: sender.httpClient.CheckRedirect,
	}

	p256dh, auth := generateTestSubscriptionKeys(t)
	secretEndpoint := "https://push.example.com/secret-capability-token-xyz"
	sub := Subscription{ID: "s1", UserID: "u1", Endpoint: secretEndpoint, P256dh: p256dh, Auth: auth}
	msg := Message{Title: "Household", Body: "Hi", URL: "/"}

	if err := sender.Send(context.Background(), sub, msg); err != nil {
		t.Fatalf("expected 201 send ok, got %v", err)
	}
	statusCode.Store(http.StatusGone)
	if err := sender.Send(context.Background(), sub, msg); !errors.Is(err, ErrSubscriptionGone) {
		t.Fatalf("expected ErrSubscriptionGone on 410, got %v", err)
	}
	statusCode.Store(http.StatusNotFound)
	if err := sender.Send(context.Background(), sub, msg); !errors.Is(err, ErrSubscriptionGone) {
		t.Fatalf("expected ErrSubscriptionGone on 404, got %v", err)
	}
	statusCode.Store(http.StatusFound)
	if err := sender.Send(context.Background(), sub, msg); err == nil {
		t.Fatal("expected 302 redirect rejected")
	}
	statusCode.Store(http.StatusInternalServerError)
	if err := sender.Send(context.Background(), sub, msg); err == nil || strings.Contains(err.Error(), "secret-capability") {
		t.Fatalf("expected HTTP 500 error without endpoint leak, got %v", err)
	}

	// Transport *url.Error must strip secret endpoint URL from returned error.
	tlsSrv.Close()
	err = sender.Send(context.Background(), sub, msg)
	if err == nil {
		t.Fatal("expected transport error after server closed")
	}
	if strings.Contains(err.Error(), "secret-capability-token-xyz") || strings.Contains(err.Error(), secretEndpoint) {
		t.Fatalf("transport error leaked raw push endpoint URL: %v", err)
	}
}

func TestValidateRelativeURL(t *testing.T) {
	cases := map[string]string{
		"":                         "/",
		"/":                        "/",
		"/?group=g1&expense=e1":    "/?group=g1&expense=e1",
		"//evil.example/path":      "/",
		"https://evil.example/foo": "/",
		"/\\evil.example":          "/",
		"/bad\npath":               "/",
	}
	for in, want := range cases {
		if got := ValidateRelativeURL(in); got != want {
			t.Errorf("ValidateRelativeURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNotifyGroupSummaryLogging(t *testing.T) {
	var logBuf bytes.Buffer
	origOut := log.Writer()
	origFlags := log.Flags()
	log.SetOutput(&logBuf)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(origOut)
		log.SetFlags(origFlags)
	}()

	// Zero targets still emits a summary line.
	emptySvc := NewService(&memStore{}, &stubSender{}, "test-vapid-pub")
	emptySvc.NotifyGroup(context.Background(), "g_empty", "u_alex", Message{Title: "Empty", Body: "Test"})
	if !strings.Contains(logBuf.String(), "push: group=g_empty targets=0 sent=0 gone=0 failed=0") {
		t.Fatalf("expected zero-target summary log, got %q", logBuf.String())
	}

	logBuf.Reset()
	store := &memStore{
		subs: []Subscription{
			{ID: "s_ok", UserID: "u_sam", Endpoint: "https://push.example.com/secret-ok", P256dh: "k", Auth: "a"},
			{ID: "s_gone", UserID: "u_sam", Endpoint: "https://push.example.com/secret-gone", P256dh: "k", Auth: "a"},
			{ID: "s_err", UserID: "u_jordan", Endpoint: "https://push.example.com/secret-err", P256dh: "k", Auth: "a"},
			{ID: "s_actor", UserID: "u_alex", Endpoint: "https://push.example.com/secret-actor", P256dh: "k", Auth: "a"},
		},
	}
	sender := &stubSender{
		errFor: map[string]error{
			"s_gone": ErrSubscriptionGone,
			"s_err":  errors.New("temporary 503"),
		},
	}
	svc := NewService(store, sender, "test-vapid-pub")
	svc.NotifyGroup(context.Background(), "g_home", "u_alex", Message{Title: "Household", Body: "Test"})

	logs := logBuf.String()
	if !strings.Contains(logs, "push: pruned gone subscription s_gone") {
		t.Fatalf("expected prune log for s_gone, got %q", logs)
	}
	if !strings.Contains(logs, "push: group=g_home targets=3 sent=1 gone=1 failed=1") {
		t.Fatalf("expected group summary log, got %q", logs)
	}
	if strings.Contains(logs, "secret-") || strings.Contains(logs, "push.example.com") {
		t.Fatalf("logs must not leak push endpoints, got %q", logs)
	}
}

func TestNotifyUserResultAndErrorTruncation(t *testing.T) {
	var logBuf bytes.Buffer
	origOut := log.Writer()
	origFlags := log.Flags()
	log.SetOutput(&logBuf)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(origOut)
		log.SetFlags(origFlags)
	}()

	// Disabled service returns zero Result.
	if got := (*Service)(nil).NotifyUser(context.Background(), "u_alex", Message{Title: "Test"}); got != (Result{}) {
		t.Fatalf("expected zero Result for disabled service, got %+v", got)
	}

	store := &memStore{
		subs: []Subscription{
			{ID: "s_alex_ok", UserID: "u_alex", Endpoint: "https://push.example.com/alex-ok", P256dh: "k", Auth: "a"},
			{ID: "s_alex_gone", UserID: "u_alex", Endpoint: "https://push.example.com/alex-gone", P256dh: "k", Auth: "a"},
			{ID: "s_alex_fail", UserID: "u_alex", Endpoint: "https://push.example.com/alex-fail-secret", P256dh: "k", Auth: "a"},
			{ID: "s_sam_other", UserID: "u_sam", Endpoint: "https://push.example.com/sam-other", P256dh: "k", Auth: "a"},
		},
	}
	longReason := strings.Repeat("x", maxLogErrRunes+50)
	sender := &stubSender{
		errFor: map[string]error{
			"s_alex_gone": ErrSubscriptionGone,
			"s_alex_fail": &url.Error{
				Op:  "Post",
				URL: "https://push.example.com/alex-fail-secret",
				Err: errors.New(longReason),
			},
		},
	}
	svc := NewService(store, sender, "test-vapid-pub")
	res := svc.NotifyUser(context.Background(), "u_alex", Message{
		Title: "SplitLedger",
		Body:  "Test notification",
		URL:   "https://evil.example/phish",
		Tag:   "push-test",
	})

	if res.Targets != 3 || res.Sent != 1 || res.Gone != 1 || res.Failed != 1 {
		t.Fatalf("unexpected NotifyUser result: %+v", res)
	}
	if len([]rune(res.LastError)) != maxLogErrRunes {
		t.Fatalf("expected LastError truncated to %d runes, got %d (%q)", maxLogErrRunes, len([]rune(res.LastError)), res.LastError)
	}
	if strings.Contains(res.LastError, "alex-fail-secret") {
		t.Fatalf("LastError leaked raw endpoint URL: %q", res.LastError)
	}
	if len(store.deleted) != 1 || store.deleted[0] != "s_alex_gone" {
		t.Fatalf("expected s_alex_gone pruned, got %v", store.deleted)
	}
	for _, c := range sender.calls {
		if c.sub.UserID != "u_alex" {
			t.Fatalf("NotifyUser must only send to target user, sent to %s", c.sub.UserID)
		}
		if c.msg.URL != "/" {
			t.Fatalf("expected sanitized URL '/', got %q", c.msg.URL)
		}
	}
	logs := logBuf.String()
	if !strings.Contains(logs, "push: test user=u_alex targets=3 sent=1 gone=1 failed=1") {
		t.Fatalf("expected test summary log, got %q", logs)
	}
	if !strings.Contains(logs, "push: pruned gone subscription s_alex_gone") {
		t.Fatalf("expected prune log for s_alex_gone, got %q", logs)
	}
	if strings.Contains(logs, "alex-fail-secret") || strings.Contains(logs, "push.example.com") {
		t.Fatalf("logs leaked push endpoint URL: %q", logs)
	}
}

func TestNotifyGroupWithURL(t *testing.T) {
	store := &memStore{
		subs: []Subscription{
			{ID: "s_alex", UserID: "u_alex", Endpoint: "https://push.example.com/alex", P256dh: "k", Auth: "a"},
			{ID: "s_sam", UserID: "u_sam", Endpoint: "https://push.example.com/sam", P256dh: "k", Auth: "a"},
			{ID: "s_jordan", UserID: "u_jordan", Endpoint: "https://push.example.com/jordan", P256dh: "k", Auth: "a"},
			{ID: "s_evil", UserID: "u_evil", Endpoint: "https://push.example.com/evil", P256dh: "k", Auth: "a"},
		},
	}
	sender := &stubSender{}
	svc := NewService(store, sender, "test-vapid-pub")
	urls := map[string]string{
		"u_sam":    "/groups/g_home/settlements/cp_sam",
		"u_jordan": "/groups/g_home/ledger",
		"u_evil":   "https://evil.example/phish",
	}
	svc.NotifyGroupWithURL(context.Background(), "g_home", "u_alex", Message{
		Title: "Household",
		Body:  "Alex settled up",
		URL:   "/groups/g_home/ledger",
		Tag:   "settlement-1",
	}, func(userID string) string {
		return urls[userID]
	})

	if len(sender.calls) != 3 {
		t.Fatalf("expected 3 deliveries (excluding actor), got %d", len(sender.calls))
	}
	gotByUser := make(map[string]string, len(sender.calls))
	for _, c := range sender.calls {
		if c.sub.UserID == "u_alex" {
			t.Fatal("actor must not be notified")
		}
		gotByUser[c.sub.UserID] = c.msg.URL
	}
	if gotByUser["u_sam"] != "/groups/g_home/settlements/cp_sam" {
		t.Fatalf("sam url = %q, want /groups/g_home/settlements/cp_sam", gotByUser["u_sam"])
	}
	if gotByUser["u_jordan"] != "/groups/g_home/ledger" {
		t.Fatalf("jordan url = %q, want /groups/g_home/ledger", gotByUser["u_jordan"])
	}
	if gotByUser["u_evil"] != "/" {
		t.Fatalf("evil url = %q, want sanitized '/'", gotByUser["u_evil"])
	}
}

type badgeMemStore struct {
	*memStore
	counts map[string]int64
	errs   map[string]error
	mu     sync.Mutex
	calls  map[string]int
}

func (b *badgeMemStore) CountUnreadNotificationsForUser(_ context.Context, userID string) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.calls == nil {
		b.calls = make(map[string]int)
	}
	b.calls[userID]++
	if err, ok := b.errs[userID]; ok {
		return 0, err
	}
	return b.counts[userID], nil
}

func TestNotifyGroupBadgeCountPerRecipientAndFallback(t *testing.T) {
	store := &badgeMemStore{
		memStore: &memStore{
			subs: []Subscription{
				{ID: "s_alex", UserID: "u_alex", Endpoint: "https://push.example.com/alex", P256dh: "k", Auth: "a"},
				{ID: "s_sam_1", UserID: "u_sam", Endpoint: "https://push.example.com/sam-1", P256dh: "k", Auth: "a"},
				{ID: "s_sam_2", UserID: "u_sam", Endpoint: "https://push.example.com/sam-2", P256dh: "k", Auth: "a"},
				{ID: "s_jordan_1", UserID: "u_jordan", Endpoint: "https://push.example.com/jordan-1", P256dh: "k", Auth: "a"},
				{ID: "s_jordan_2", UserID: "u_jordan", Endpoint: "https://push.example.com/jordan-2", P256dh: "k", Auth: "a"},
				{ID: "s_pat", UserID: "u_pat", Endpoint: "https://push.example.com/pat", P256dh: "k", Auth: "a"},
			},
		},
		counts: map[string]int64{
			"u_sam": 4,
			"u_pat": 0,
		},
		errs: map[string]error{
			"u_jordan": errors.New("db hiccup"),
		},
	}
	sender := &stubSender{}
	svc := NewService(store, sender, "test-vapid-pub")

	svc.NotifyGroup(context.Background(), "g_home", "u_alex", Message{
		Title: "Household",
		Body:  "Alex added Lunch",
		URL:   "/groups/g_home/ledger",
	})

	if len(sender.calls) != 5 {
		t.Fatalf("expected 5 deliveries (excluding actor), got %d", len(sender.calls))
	}
	// Each recipient should be queried once even with multiple devices or errors.
	for _, uid := range []string{"u_sam", "u_jordan", "u_pat"} {
		if got := store.calls[uid]; got != 1 {
			t.Fatalf("badge lookup count for %s = %d, want 1", uid, got)
		}
	}
	for _, c := range sender.calls {
		switch c.sub.UserID {
		case "u_sam":
			if c.msg.BadgeCount == nil || *c.msg.BadgeCount != 4 {
				t.Fatalf("sam badge_count = %v, want 4", c.msg.BadgeCount)
			}
		case "u_pat":
			if c.msg.BadgeCount == nil || *c.msg.BadgeCount != 0 {
				t.Fatalf("pat badge_count = %v, want 0", c.msg.BadgeCount)
			}
		case "u_jordan":
			if c.msg.BadgeCount != nil {
				t.Fatalf("jordan badge_count = %v, want nil on lookup error", *c.msg.BadgeCount)
			}
		}
	}

	// NotifyUser (test push) must not populate a synthetic badge_count.
	sender.calls = nil
	svc.NotifyUser(context.Background(), "u_sam", Message{Title: "SplitLedger", Body: "Test", URL: "/"})
	if len(sender.calls) != 2 {
		t.Fatalf("expected 2 NotifyUser deliveries, got %d", len(sender.calls))
	}
	for _, c := range sender.calls {
		if c.msg.BadgeCount != nil {
			t.Fatalf("NotifyUser unexpectedly set badge_count=%d", *c.msg.BadgeCount)
		}
	}

	// Stores without BadgeCounter omit badge_count cleanly.
	plainSender := &stubSender{}
	plainSvc := NewService(&memStore{subs: []Subscription{
		{ID: "s_sam", UserID: "u_sam", Endpoint: "https://push.example.com/sam", P256dh: "k", Auth: "a"},
	}}, plainSender, "test-vapid-pub")
	plainSvc.NotifyGroup(context.Background(), "g_home", "u_alex", Message{Title: "Household", Body: "Hi", URL: "/"})
	if len(plainSender.calls) != 1 || plainSender.calls[0].msg.BadgeCount != nil {
		t.Fatalf("expected nil badge_count without BadgeCounter, got %+v", plainSender.calls)
	}
}

type batchBadgeMemStore struct {
	*memStore
	counts     map[string]int64
	err        error
	batchCalls int
	lastUsers  []string
}

func (b *batchBadgeMemStore) CountUnreadNotificationsForUsers(_ context.Context, userIDs []string) (map[string]int64, error) {
	b.batchCalls++
	b.lastUsers = append([]string(nil), userIDs...)
	if b.err != nil {
		return nil, b.err
	}
	return b.counts, nil
}

func TestNotifyGroupBatchBadgeCounter(t *testing.T) {
	store := &batchBadgeMemStore{
		memStore: &memStore{
			subs: []Subscription{
				{ID: "s_sam_1", UserID: "u_sam", Endpoint: "https://push.example.com/sam-1", P256dh: "k", Auth: "a"},
				{ID: "s_sam_2", UserID: "u_sam", Endpoint: "https://push.example.com/sam-2", P256dh: "k", Auth: "a"},
				{ID: "s_jordan", UserID: "u_jordan", Endpoint: "https://push.example.com/jordan", P256dh: "k", Auth: "a"},
			},
		},
		counts: map[string]int64{"u_sam": 3, "u_jordan": -2},
	}
	sender := &stubSender{}
	svc := NewService(store, sender, "test-vapid-pub")
	svc.NotifyGroup(context.Background(), "g_home", "u_alex", Message{Title: "Household", Body: "Hi", URL: "/"})

	if store.batchCalls != 1 {
		t.Fatalf("expected 1 batched lookup, got %d", store.batchCalls)
	}
	if len(store.lastUsers) != 2 {
		t.Fatalf("expected 2 unique user IDs, got %v", store.lastUsers)
	}
	for _, c := range sender.calls {
		switch c.sub.UserID {
		case "u_sam":
			if c.msg.BadgeCount == nil || *c.msg.BadgeCount != 3 {
				t.Fatalf("sam badge_count = %v, want 3", c.msg.BadgeCount)
			}
		case "u_jordan":
			if c.msg.BadgeCount == nil || *c.msg.BadgeCount != 0 {
				t.Fatalf("jordan badge_count = %v, want clamped 0", c.msg.BadgeCount)
			}
		}
	}

	// Error fallback still delivers pushes with nil badge_count.
	store.err = errors.New("sqlite busy")
	sender.calls = nil
	svc.NotifyGroup(context.Background(), "g_home", "u_alex", Message{Title: "Household", Body: "Hi", URL: "/"})
	if len(sender.calls) != 3 {
		t.Fatalf("expected 3 deliveries on batch error, got %d", len(sender.calls))
	}
	for _, c := range sender.calls {
		if c.msg.BadgeCount != nil {
			t.Fatalf("expected nil badge_count on batch error, got %d", *c.msg.BadgeCount)
		}
	}
}
