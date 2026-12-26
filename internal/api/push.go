package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/push"
)

const (
	maxPushUserAgentRunes       = 256
	maxPushSubscriptionsPerUser = 20
	maxPushSubscribesPerMin     = 20
	pushSubRateWindow           = time.Minute
	maxPushTestsPerMin          = 5
	pushTestRateWindow          = time.Minute
)

// PushConfigDTO reports whether Web Push notifications are configured and exposes the VAPID public key.
type PushConfigDTO struct {
	Enabled        bool   `json:"enabled" doc:"Whether server-side Web Push delivery is configured"`
	VAPIDPublicKey string `json:"vapid_public_key" doc:"Base64url-encoded VAPID public key when enabled"`
}

// PushKeysDTO holds Web Push encryption keys supplied by PushSubscription.toJSON().
type PushKeysDTO struct {
	P256dh string `json:"p256dh" minLength:"1" maxLength:"512" doc:"Client P-256 ECDH public key"`
	Auth   string `json:"auth" minLength:"1" maxLength:"512" doc:"Client authentication secret"`
}

// PushSubscriptionDTO describes a stored Web Push subscription owned by the caller.
type PushSubscriptionDTO struct {
	ID        string `json:"id"`
	Endpoint  string `json:"endpoint"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// PushTestResultDTO summarizes the delivery outcome of a test Web Push notification.
type PushTestResultDTO struct {
	Targets   int    `json:"targets" doc:"Number of active push subscriptions targeted"`
	Sent      int    `json:"sent" doc:"Number of subscriptions that accepted the notification"`
	Gone      int    `json:"gone" doc:"Number of expired subscriptions pruned"`
	Failed    int    `json:"failed" doc:"Number of subscriptions where delivery failed"`
	LastError string `json:"last_error,omitempty" doc:"Truncated error message from the first failed delivery, if any"`
}

type pushConfigOutput struct {
	Body PushConfigDTO
}

type subscribePushInput struct {
	UserAgent string `header:"User-Agent"`
	Body      struct {
		Endpoint string      `json:"endpoint" minLength:"1" maxLength:"2048" doc:"HTTPS Web Push endpoint URL"`
		Keys     PushKeysDTO `json:"keys" doc:"Web Push encryption keys"`
	}
}

type subscribePushOutput struct {
	Body PushSubscriptionDTO
}

type unsubscribePushInput struct {
	Body struct {
		Endpoint string `json:"endpoint" minLength:"1" maxLength:"2048" doc:"HTTPS Web Push endpoint URL to remove"`
	}
}

type testPushOutput struct {
	Body PushTestResultDTO
}

type okOutput struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

func (s *server) registerPushRoutes(humaAPI huma.API) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-push-config",
		Method:      http.MethodGet,
		Path:        "/api/push/config",
		Summary:     "Get Web Push configuration",
		Description: "Returns whether Web Push is enabled on the server and its VAPID public key.",
		Tags:        []string{"Push"},
	}, s.handleGetPushConfig)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "subscribe-push",
		Method:      http.MethodPost,
		Path:        "/api/push/subscribe",
		Summary:     "Subscribe device to Web Push",
		Description: "Registers or updates a Web Push subscription owned by the authenticated user.",
		Tags:        []string{"Push"},
	}, s.handleSubscribePush)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "unsubscribe-push",
		Method:      http.MethodDelete,
		Path:        "/api/push/subscribe",
		Summary:     "Unsubscribe device from Web Push",
		Description: "Removes a Web Push subscription owned by the authenticated user.",
		Tags:        []string{"Push"},
	}, s.handleUnsubscribePush)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "test-push",
		Method:      http.MethodPost,
		Path:        "/api/push/test",
		Summary:     "Send test Web Push notification",
		Description: "Sends a test Web Push notification to all subscriptions owned by the authenticated user.",
		Tags:        []string{"Push"},
	}, s.handleTestPush)
}

func groupLedgerURL(groupID string) string {
	return "/groups/" + url.PathEscape(groupID) + "/ledger"
}

func groupActivityURL(groupID string) string {
	return "/groups/" + url.PathEscape(groupID) + "/activity"
}

func groupSettingsURL(groupID string) string {
	return "/groups/" + url.PathEscape(groupID) + "/settings"
}

func expenseURL(groupID, expenseID string) string {
	return "/groups/" + url.PathEscape(groupID) + "/expenses/" + url.PathEscape(expenseID)
}

func settlementURL(groupID, checkpointID string) string {
	return "/groups/" + url.PathEscape(groupID) + "/settlements/" + url.PathEscape(checkpointID)
}

func (s *server) notifyGroup(ctx context.Context, groupID, actorUserID string, msg push.Message) {
	s.enqueueGroupPush(ctx, groupID, actorUserID, msg, nil)
}

// notifyGroupWithURL enqueues a debounced group push notification.
// When non-nil, urlForUser runs inside a BEGIN IMMEDIATE transaction on first
// enqueue and must not query s.deps.DB.
func (s *server) notifyGroupWithURL(ctx context.Context, groupID, actorUserID string, msg push.Message, urlForUser func(userID string) string) {
	s.enqueueGroupPush(ctx, groupID, actorUserID, msg, urlForUser)
}

func (s *server) notifyGroupImmediate(ctx context.Context, groupID, actorUserID string, msg push.Message) {
	if s.deps.Push == nil || !s.deps.Push.Enabled() {
		return
	}
	s.deps.Push.NotifyGroup(ctx, groupID, actorUserID, msg)
}

func (s *server) notifyGroupWithURLImmediate(ctx context.Context, groupID, actorUserID string, msg push.Message, urlForUser func(userID string) string) {
	if s.deps.Push == nil || !s.deps.Push.Enabled() {
		return
	}
	s.deps.Push.NotifyGroupWithURL(ctx, groupID, actorUserID, msg, urlForUser)
}

func checkRateLimit(limiter *receiptRateLimiter, userID, msg string) error {
	allowed, retryAfter := limiter.allow(userID)
	if !allowed {
		return huma.Error429TooManyRequests(fmt.Sprintf("%s (retry in %ds)", msg, retryAfter))
	}
	return nil
}

func (s *server) handleGetPushConfig(ctx context.Context, _ *struct{}) (*pushConfigOutput, error) {
	if _, ok := auth.UserFromContext(ctx); !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	enabled := s.deps.Push != nil && s.deps.Push.Enabled()
	pubKey := ""
	if enabled {
		pubKey = s.deps.Push.VAPIDPublicKey()
	}
	return &pushConfigOutput{
		Body: PushConfigDTO{
			Enabled:        enabled,
			VAPIDPublicKey: pubKey,
		},
	}, nil
}

func (s *server) handleSubscribePush(ctx context.Context, in *subscribePushInput) (*subscribePushOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}
	if s.deps.Push == nil || !s.deps.Push.Enabled() {
		return nil, huma.Error503ServiceUnavailable("Web Push is not configured on this server")
	}
	if err := checkRateLimit(s.pushSubLimiter, caller.ID, "too many push subscription requests"); err != nil {
		return nil, err
	}

	endpoint := strings.TrimSpace(in.Body.Endpoint)
	if err := push.ValidateEndpoint(endpoint); err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	p256dh := strings.TrimSpace(in.Body.Keys.P256dh)
	if err := push.ValidateSubscriptionKey(p256dh, "p256dh"); err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	authKey := strings.TrimSpace(in.Body.Keys.Auth)
	if err := push.ValidateSubscriptionKey(authKey, "auth"); err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}

	userAgent := truncateRunes(strings.TrimSpace(in.UserAgent), maxPushUserAgentRunes)
	var sub sqlc.PushSubscription
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		existing, lookupErr := q.GetPushSubscriptionByEndpoint(ctx, endpoint)
		if lookupErr == nil {
			if existing.UserID != caller.ID {
				return huma.Error409Conflict("push endpoint is already registered to another user")
			}
		} else if !errors.Is(lookupErr, sql.ErrNoRows) {
			return lookupErr
		} else {
			count, countErr := q.CountPushSubscriptionsForUser(ctx, caller.ID)
			if countErr != nil {
				return countErr
			}
			if count >= maxPushSubscriptionsPerUser {
				return huma.Error422UnprocessableEntity(
					fmt.Sprintf("maximum of %d push subscriptions per user reached", maxPushSubscriptionsPerUser),
				)
			}
		}

		now := db.NowRFC3339()
		upserted, err := q.UpsertPushSubscription(ctx, sqlc.UpsertPushSubscriptionParams{
			ID:        db.NewID(),
			UserID:    caller.ID,
			Endpoint:  endpoint,
			P256dh:    p256dh,
			Auth:      authKey,
			UserAgent: userAgent,
			CreatedAt: now,
			UpdatedAt: now,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("push endpoint is already registered to another user")
			}
			return err
		}
		sub = upserted
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("upsert push subscription failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to save push subscription")
	}

	return &subscribePushOutput{
		Body: PushSubscriptionDTO{
			ID:        sub.ID,
			Endpoint:  sub.Endpoint,
			CreatedAt: sub.CreatedAt,
			UpdatedAt: sub.UpdatedAt,
		},
	}, nil
}

func (s *server) handleUnsubscribePush(ctx context.Context, in *unsubscribePushInput) (*okOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	endpoint := strings.TrimSpace(in.Body.Endpoint)
	if endpoint == "" {
		return nil, huma.Error422UnprocessableEntity("endpoint is required")
	}

	if _, err := s.deps.Queries.DeletePushSubscriptionForUser(ctx, sqlc.DeletePushSubscriptionForUserParams{
		UserID:   caller.ID,
		Endpoint: endpoint,
	}); err != nil {
		log.Printf("delete push subscription failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to remove push subscription")
	}

	out := &okOutput{}
	out.Body.OK = true
	return out, nil
}

func (s *server) handleTestPush(ctx context.Context, _ *struct{}) (*testPushOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.Push == nil || !s.deps.Push.Enabled() {
		return nil, huma.Error503ServiceUnavailable("Web Push is not configured on this server.")
	}
	if err := checkRateLimit(s.pushTestLimiter, caller.ID, "too many test push notification requests"); err != nil {
		return nil, err
	}

	res := s.deps.Push.NotifyUser(ctx, caller.ID, push.Message{
		Title: "SplitLedger",
		Body:  "Test notification — push delivery is working.",
		URL:   "/",
		Tag:   "push-test",
	})
	return &testPushOutput{
		Body: PushTestResultDTO{
			Targets:   res.Targets,
			Sent:      res.Sent,
			Gone:      res.Gone,
			Failed:    res.Failed,
			LastError: res.LastError,
		},
	}, nil
}
