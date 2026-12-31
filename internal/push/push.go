package push

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	webpush "github.com/SherClockHolmes/webpush-go"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

const (
	defaultSendTimeout    = 5 * time.Second
	defaultPerSubTimeout  = 3 * time.Second
	defaultDeleteTimeout  = 2 * time.Second
	maxConcurrentFanOut   = 4
	maxEndpointLen        = 2048
	maxKeyLen             = 512
	maxLogErrRunes        = 200
	vapidPublicKeyBytes   = 65
	vapidPrivateKeyBytes  = 32
	transportRespHdrLimit = 3 * time.Second
	transportIdleTimeout  = 30 * time.Second
	transportMaxIdleConns = 32
)

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("fec0::/10"),
}

// ErrSubscriptionGone signals that a push service returned 404 or 410 and the subscription should be pruned.
var ErrSubscriptionGone = errors.New("push subscription gone")

// Message is the JSON notification payload sent to subscribed PWA devices.
type Message struct {
	Title      string `json:"title"`
	Body       string `json:"body"`
	URL        string `json:"url"`
	Tag        string `json:"tag,omitempty"`
	BadgeCount *int   `json:"badge_count,omitempty"`
}

// Subscription represents a persisted Web Push device subscription.
type Subscription struct {
	ID       string
	UserID   string
	Endpoint string
	P256dh   string
	Auth     string
}

// Sender delivers a Web Push message to a single device subscription.
type Sender interface {
	Send(ctx context.Context, sub Subscription, msg Message) error
}

// Result summarizes a Web Push delivery fan-out.
type Result struct {
	Targets   int    `json:"targets"`
	Sent      int    `json:"sent"`
	Gone      int    `json:"gone"`
	Failed    int    `json:"failed"`
	LastError string `json:"last_error,omitempty"`
}

// Store abstracts lookup and pruning of push subscriptions.
type Store interface {
	ListGroupSubscriptions(ctx context.Context, groupID string) ([]Subscription, error)
	ListUserSubscriptions(ctx context.Context, userID string) ([]Subscription, error)
	DeleteSubscription(ctx context.Context, id string) error
}

type sqlcStore struct {
	q *sqlc.Queries
}

// NewSQLCStore wraps sqlc queries as a push.Store.
func NewSQLCStore(q *sqlc.Queries) Store {
	if q == nil {
		return nil
	}
	return &sqlcStore{q: q}
}

func toSubscriptions(rows []sqlc.PushSubscription) []Subscription {
	subs := make([]Subscription, 0, len(rows))
	for _, r := range rows {
		subs = append(subs, Subscription{
			ID:       r.ID,
			UserID:   r.UserID,
			Endpoint: r.Endpoint,
			P256dh:   r.P256dh,
			Auth:     r.Auth,
		})
	}
	return subs
}

func (s *sqlcStore) ListGroupSubscriptions(ctx context.Context, groupID string) ([]Subscription, error) {
	rows, err := s.q.ListPushSubscriptionsForGroupMembers(ctx, groupID)
	if err != nil {
		return nil, err
	}
	return toSubscriptions(rows), nil
}

func (s *sqlcStore) ListUserSubscriptions(ctx context.Context, userID string) ([]Subscription, error) {
	rows, err := s.q.ListPushSubscriptionsForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	return toSubscriptions(rows), nil
}

func (s *sqlcStore) DeleteSubscription(ctx context.Context, id string) error {
	return s.q.DeletePushSubscriptionByID(ctx, id)
}

// Service fans out post-commit Web Push notifications to other group members.
type Service struct {
	store          Store
	sender         Sender
	vapidPublicKey string
	sendTimeout    time.Duration
	perSubTimeout  time.Duration
	deleteTimeout  time.Duration
}

// NewService constructs a push Service. If store, sender, or vapidPublicKey is empty/nil,
// the service runs in graceful disabled no-op mode.
func NewService(store Store, sender Sender, vapidPublicKey string) *Service {
	return &Service{
		store:          store,
		sender:         sender,
		vapidPublicKey: strings.TrimSpace(vapidPublicKey),
		sendTimeout:    defaultSendTimeout,
		perSubTimeout:  defaultPerSubTimeout,
		deleteTimeout:  defaultDeleteTimeout,
	}
}

// Enabled reports whether server-side Web Push delivery is configured.
func (s *Service) Enabled() bool {
	return s != nil && s.store != nil && s.sender != nil && s.vapidPublicKey != ""
}

// VAPIDPublicKey returns the configured VAPID public key, or "" when push is disabled.
func (s *Service) VAPIDPublicKey() string {
	if !s.Enabled() {
		return ""
	}
	return s.vapidPublicKey
}

func (s *Service) timeouts() (overall, perSub, del time.Duration) {
	overall = s.sendTimeout
	if overall <= 0 {
		overall = defaultSendTimeout
	}
	perSub = s.perSubTimeout
	if perSub <= 0 {
		perSub = defaultPerSubTimeout
	}
	del = s.deleteTimeout
	if del <= 0 {
		del = defaultDeleteTimeout
	}
	return overall, perSub, del
}

func sanitizePushError(err error) string {
	var uerr *url.Error
	if errors.As(err, &uerr) && uerr.Err != nil {
		return uerr.Err.Error()
	}
	return err.Error()
}

func filterTargets(subs []Subscription, excludeUserID string) []Subscription {
	targets := make([]Subscription, 0, len(subs))
	for _, sub := range subs {
		if excludeUserID != "" && sub.UserID == excludeUserID {
			continue
		}
		if err := ValidateEndpoint(sub.Endpoint); err != nil {
			log.Printf("push: skipping invalid endpoint for subscription %s: %s", sub.ID, truncateRunes(err.Error(), maxLogErrRunes))
			continue
		}
		targets = append(targets, sub)
	}
	return targets
}

// deliverSubscriptions fans out msg to validated targets with bounded concurrency,
// prunes gone subscriptions, and returns delivery summary counts.
func (s *Service) deliverSubscriptions(ctx context.Context, targets []Subscription, msg Message, urlForUser func(userID string) string, badgeForUser func(userID string) *int, perSubTimeout, deleteTimeout time.Duration) Result {
	res := Result{Targets: len(targets)}
	if len(targets) == 0 {
		return res
	}

	var mu sync.Mutex
	recordFailure := func(errMsg string) {
		mu.Lock()
		res.Failed++
		if res.LastError == "" && errMsg != "" {
			res.LastError = truncateRunes(errMsg, maxLogErrRunes)
		}
		mu.Unlock()
	}

	sem := make(chan struct{}, maxConcurrentFanOut)
	var wg sync.WaitGroup
	for _, sub := range targets {
		wg.Add(1)
		go func(target Subscription) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					errMsg := truncateRunes(fmt.Sprint(r), maxLogErrRunes)
					log.Printf("push: recovered panic for subscription %s: %s", target.ID, errMsg)
					recordFailure(errMsg)
				}
			}()

			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				log.Printf("push: budget exhausted before sending to subscription %s", target.ID)
				recordFailure("delivery timed out")
				return
			}

			targetMsg := msg
			if urlForUser != nil {
				targetMsg.URL = ValidateRelativeURL(urlForUser(target.UserID))
			}
			if targetMsg.BadgeCount == nil && badgeForUser != nil {
				if count := badgeForUser(target.UserID); count != nil {
					v := *count
					targetMsg.BadgeCount = &v
				}
			}

			perSubCtx, perSubCancel := context.WithTimeout(ctx, perSubTimeout)
			sendErr := s.sender.Send(perSubCtx, target, targetMsg)
			perSubCancel()
			if sendErr == nil {
				mu.Lock()
				res.Sent++
				mu.Unlock()
				return
			}
			if errors.Is(sendErr, ErrSubscriptionGone) {
				mu.Lock()
				res.Gone++
				mu.Unlock()
				delCtx, delCancel := context.WithTimeout(context.WithoutCancel(ctx), deleteTimeout)
				delErr := s.store.DeleteSubscription(delCtx, target.ID)
				delCancel()
				if delErr != nil {
					log.Printf("push: prune dead subscription %s failed: %s", target.ID, truncateRunes(delErr.Error(), maxLogErrRunes))
				} else {
					log.Printf("push: pruned gone subscription %s", target.ID)
				}
				return
			}
			errMsg := truncateRunes(sanitizePushError(sendErr), maxLogErrRunes)
			log.Printf("push: send failed for subscription %s: %s", target.ID, errMsg)
			recordFailure(errMsg)
		}(sub)
	}
	wg.Wait()
	return res
}

// NotifyGroup delivers msg to every push subscription owned by members of groupID
// except actorUserID (never self-notifies). It uses bounded concurrency, never panics,
// and never returns an error to callers.
func (s *Service) NotifyGroup(ctx context.Context, groupID, actorUserID string, msg Message) {
	s.NotifyGroupWithURL(ctx, groupID, actorUserID, msg, nil)
}

// NotifyGroupWithURL delivers msg to every push subscription owned by members of groupID
// except actorUserID (never self-notifies). When urlForUser is non-nil, each recipient's
// click target URL is resolved dynamically and validated as same-origin relative.
// It detaches from caller cancellation so post-commit pushes still finish reliably while staying bounded.
func (s *Service) NotifyGroupWithURL(ctx context.Context, groupID, actorUserID string, msg Message, urlForUser func(userID string) string) {
	s.notifyGroupWithURL(ctx, groupID, actorUserID, msg, urlForUser, true)
}

// NotifyGroupWithURLContext behaves like NotifyGroupWithURL but respects ctx cancellation
// and deadlines while still applying the service's per-call timeout upper bound.
func (s *Service) NotifyGroupWithURLContext(ctx context.Context, groupID, actorUserID string, msg Message, urlForUser func(userID string) string) {
	s.notifyGroupWithURL(ctx, groupID, actorUserID, msg, urlForUser, false)
}

func (s *Service) notifyGroupWithURL(ctx context.Context, groupID, actorUserID string, msg Message, urlForUser func(userID string) string, detachCancel bool) {
	if !s.Enabled() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	overallTimeout, perSubTimeout, deleteTimeout := s.timeouts()

	baseCtx := ctx
	if detachCancel {
		baseCtx = context.WithoutCancel(ctx)
	}
	notifyCtx, cancel := context.WithTimeout(baseCtx, overallTimeout)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			log.Printf("push: recovered panic while notifying group %s: %s", groupID, truncateRunes(fmt.Sprint(r), maxLogErrRunes))
		}
	}()

	msg.URL = ValidateRelativeURL(msg.URL)
	subs, err := s.store.ListGroupSubscriptions(notifyCtx, groupID)
	if err != nil {
		log.Printf("push: list group subscriptions failed for %s: %s", groupID, truncateRunes(err.Error(), maxLogErrRunes))
		return
	}

	targets := filterTargets(subs, actorUserID)
	var badgeForUser func(userID string) *int
	if msg.BadgeCount == nil {
		resolved := resolveRecipientBadges(notifyCtx, s.store, targets, perSubTimeout)
		if len(resolved) > 0 {
			badgeForUser = func(userID string) *int {
				count, found := resolved[userID]
				if !found {
					return nil
				}
				v := count
				return &v
			}
		}
	}
	res := s.deliverSubscriptions(notifyCtx, targets, msg, urlForUser, badgeForUser, perSubTimeout, deleteTimeout)
	log.Printf("push: group=%s targets=%d sent=%d gone=%d failed=%d", groupID, res.Targets, res.Sent, res.Gone, res.Failed)
}

// NotifyUser delivers msg to every push subscription owned by userID using the same
// bounded-concurrency fan-out as NotifyGroup, returning delivery summary counts.
func (s *Service) NotifyUser(ctx context.Context, userID string, msg Message) (res Result) {
	if !s.Enabled() {
		return Result{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	overallTimeout, perSubTimeout, deleteTimeout := s.timeouts()

	notifyCtx, cancel := context.WithTimeout(ctx, overallTimeout)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			errMsg := truncateRunes(fmt.Sprint(r), maxLogErrRunes)
			log.Printf("push: recovered panic while notifying user %s: %s", userID, errMsg)
			if res.LastError == "" {
				res.LastError = errMsg
			}
		}
	}()

	msg.URL = ValidateRelativeURL(msg.URL)
	subs, err := s.store.ListUserSubscriptions(notifyCtx, userID)
	if err != nil {
		log.Printf("push: list user subscriptions failed for %s: %s", userID, truncateRunes(err.Error(), maxLogErrRunes))
		return Result{LastError: "failed to list push subscriptions"}
	}

	targets := filterTargets(subs, "")
	res = s.deliverSubscriptions(notifyCtx, targets, msg, nil, nil, perSubTimeout, deleteTimeout)
	log.Printf("push: test user=%s targets=%d sent=%d gone=%d failed=%d", userID, res.Targets, res.Sent, res.Gone, res.Failed)
	return res
}

// ValidateEndpoint checks that a Web Push subscription endpoint uses HTTPS on port 443
// and does not target localhost, local/internal hostnames, or non-public IP literals (SSRF defense).
func ValidateEndpoint(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("endpoint is required")
	}
	if len(trimmed) > maxEndpointLen {
		return fmt.Errorf("endpoint exceeds maximum length of %d bytes", maxEndpointLen)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid endpoint URL")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return fmt.Errorf("endpoint must use https://")
	}
	if u.Host == "" {
		return fmt.Errorf("endpoint host is required")
	}
	if u.User != nil {
		return fmt.Errorf("endpoint must not contain user credentials")
	}
	if u.Fragment != "" {
		return fmt.Errorf("endpoint must not contain a URL fragment")
	}
	if port := u.Port(); port != "" && port != "443" {
		return fmt.Errorf("endpoint port must be 443")
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" {
		return fmt.Errorf("endpoint host is required")
	}
	if isBlockedHostname(host) {
		return fmt.Errorf("endpoint host is not allowed")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if isBlockedIP(addr) {
			return fmt.Errorf("endpoint IP address is not allowed")
		}
	}
	return nil
}

// ValidateSubscriptionKey checks that a Web Push key (p256dh or auth) is non-empty, bounded, and base64-safe.
func ValidateSubscriptionKey(raw, field string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("%s key is required", field)
	}
	if len(trimmed) > maxKeyLen {
		return fmt.Errorf("%s key exceeds maximum length", field)
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		isValid := (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '+' || c == '/' || c == '='
		if !isValid {
			return fmt.Errorf("%s key contains invalid characters", field)
		}
	}
	return nil
}

// ValidateRelativeURL ensures notification click targets are strictly same-origin relative paths.
func ValidateRelativeURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "//") {
		return "/"
	}
	if strings.Contains(trimmed, "\\") {
		return "/"
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "/"
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "/"
	}
	return trimmed
}

func isBlockedHostname(host string) bool {
	if host == "localhost" ||
		host == "metadata.google.internal" ||
		host == "metadata" ||
		strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") {
		return true
	}
	return false
}

func isBlockedIP(addr netip.Addr) bool {
	if addr.Zone() != "" {
		return true
	}
	addr = addr.Unmap()
	if !addr.IsValid() || !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func decodeBase64URLKey(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if b, err := base64.RawURLEncoding.DecodeString(trimmed); err == nil {
		return b, nil
	}
	return base64.URLEncoding.DecodeString(trimmed)
}

func normalizeVAPIDSubject(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "notifications@splitledger.app"
	}
	if len(trimmed) >= len("mailto:") && strings.EqualFold(trimmed[:len("mailto:")], "mailto:") {
		return strings.TrimSpace(trimmed[len("mailto:"):])
	}
	return trimmed
}

// ValidateVAPIDKeys verifies that base64url-encoded VAPID keys decode to P-256 uncompressed public (65B)
// and scalar private (32B) byte lengths.
func ValidateVAPIDKeys(publicKey, privateKey string) error {
	pubBytes, err := decodeBase64URLKey(publicKey)
	if err != nil {
		return fmt.Errorf("invalid VAPID_PUBLIC_KEY encoding: %w", err)
	}
	if len(pubBytes) != vapidPublicKeyBytes || pubBytes[0] != 0x04 {
		return fmt.Errorf("VAPID_PUBLIC_KEY must decode to a %d-byte uncompressed P-256 point", vapidPublicKeyBytes)
	}
	privBytes, err := decodeBase64URLKey(privateKey)
	if err != nil {
		return fmt.Errorf("invalid VAPID_PRIVATE_KEY encoding: %w", err)
	}
	if len(privBytes) != vapidPrivateKeyBytes {
		return fmt.Errorf("VAPID_PRIVATE_KEY must decode to %d bytes", vapidPrivateKeyBytes)
	}
	return nil
}

// WebPushSender sends standard VAPID-signed encrypted Web Push requests over HTTPS.
type WebPushSender struct {
	publicKey  string
	privateKey string
	subject    string
	httpClient *http.Client
	lookupIPs  func(ctx context.Context, host string) ([]netip.Addr, error)
	dialFn     func(ctx context.Context, network, addr string) (net.Conn, error)
}

// NewWebPushSender builds a production Web Push Sender with SSRF-safe dial checks, Proxy: nil,
// dual-stack fallback dialing, and redirect blocking.
func NewWebPushSender(publicKey, privateKey, subject string) (*WebPushSender, error) {
	pub := strings.TrimSpace(publicKey)
	priv := strings.TrimSpace(privateKey)
	if pub == "" || priv == "" {
		return nil, fmt.Errorf("VAPID public and private keys are required")
	}
	if err := ValidateVAPIDKeys(pub, priv); err != nil {
		return nil, err
	}

	dialer := &net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}
	sender := &WebPushSender{
		publicKey:  pub,
		privateKey: priv,
		subject:    normalizeVAPIDSubject(subject),
		lookupIPs: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		},
		dialFn: dialer.DialContext,
	}
	sender.httpClient = sender.newHTTPClient()
	return sender, nil
}

func (w *WebPushSender) newHTTPClient() *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		TLSHandshakeTimeout:   3 * time.Second,
		ResponseHeaderTimeout: transportRespHdrLimit,
		IdleConnTimeout:       transportIdleTimeout,
		MaxIdleConns:          transportMaxIdleConns,
		DialContext:           w.safeDialContext,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   defaultPerSubTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (w *WebPushSender) safeDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	hostLower := strings.ToLower(strings.TrimSuffix(host, "."))
	if isBlockedHostname(hostLower) {
		return nil, fmt.Errorf("push endpoint host blocked")
	}
	ips, err := w.lookupIPs(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("push endpoint host resolved to no addresses")
	}
	// Validate every resolved IP before dialing any address.
	validated := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		if isBlockedIP(ip) {
			return nil, fmt.Errorf("push endpoint resolved to disallowed address")
		}
		validated = append(validated, ip.Unmap())
	}
	// Try each validated IP in order so dual-stack hosts fall back cleanly if IPv6 fails.
	var lastErr error
	for _, ip := range validated {
		conn, dialErr := w.dialFn(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	return nil, lastErr
}

// Send encrypts and delivers msg using VAPID authentication without leaking raw endpoint URLs on error.
func (w *WebPushSender) Send(ctx context.Context, sub Subscription, msg Message) error {
	if err := ValidateEndpoint(sub.Endpoint); err != nil {
		return err
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal push payload: %w", err)
	}
	resp, err := webpush.SendNotificationWithContext(ctx, payload, &webpush.Subscription{
		Endpoint: sub.Endpoint,
		Keys: webpush.Keys{
			P256dh: sub.P256dh,
			Auth:   sub.Auth,
		},
	}, &webpush.Options{
		Subscriber:      w.subject,
		VAPIDPublicKey:  w.publicKey,
		VAPIDPrivateKey: w.privateKey,
		TTL:             300,
		HTTPClient:      w.httpClient,
	})
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			return fmt.Errorf("send web push: %w", uerr.Err)
		}
		return fmt.Errorf("send web push: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return ErrSubscriptionGone
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("push service returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var count int
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}
