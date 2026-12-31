package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

const (
	maxNotificationUnreadPerMin  = 240
	notificationUnreadRateWindow = time.Minute
	maxNotificationReadsPerMin   = 120
	notificationReadRateWindow   = time.Minute
)

// UnreadNotificationsDTO reports the authenticated user's unread activity notification counts across all groups.
type UnreadNotificationsDTO struct {
	TotalUnread int64            `json:"total_unread" doc:"Total unread notifications across all groups"`
	ByGroup     map[string]int64 `json:"by_group" doc:"Unread notification counts keyed by group ID"`
	SeenAt      string           `json:"seen_at,omitempty" doc:"Last recorded RFC3339 notification read watermark"`
}

// MarkNotificationsReadDTO reports the cleared counts and new watermark after marking notifications read.
type MarkNotificationsReadDTO struct {
	TotalUnread    int64            `json:"total_unread" doc:"Total unread notifications remaining (0)"`
	ByGroup        map[string]int64 `json:"by_group" doc:"Unread notifications remaining per group (empty)"`
	ClearedTotal   int64            `json:"cleared_total" doc:"Total unread notifications cleared by this request"`
	ClearedByGroup map[string]int64 `json:"cleared_by_group" doc:"Unread notifications cleared per group by this request"`
	SeenAt         string           `json:"seen_at" doc:"Updated monotonic RFC3339 notification read watermark"`
}

type unreadNotificationsOutput struct {
	Body UnreadNotificationsDTO
}

type markNotificationsReadOutput struct {
	Body MarkNotificationsReadDTO
}

func (s *server) registerNotificationRoutes(humaAPI huma.API) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-unread-notifications",
		Method:      http.MethodGet,
		Path:        "/api/notifications/unread",
		Summary:     "Get unread notification counts",
		Description: "Returns per-group and total unread activity notification counts for the authenticated user.",
		Tags:        []string{"Notifications"},
	}, s.handleGetUnreadNotifications)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "mark-notifications-read",
		Method:      http.MethodPost,
		Path:        "/api/notifications/read",
		Summary:     "Mark notifications read",
		Description: "Monotonically advances the authenticated user's notification read watermark and returns the counts cleared.",
		Tags:        []string{"Notifications"},
	}, s.handleMarkNotificationsRead)
}

func maxTimestampString(values ...string) string {
	best := ""
	for _, v := range values {
		if v > best {
			best = v
		}
	}
	return best
}

func collectUnreadByGroup(rows []sqlc.CountUnreadNotificationsByGroupRow) (map[string]int64, int64, string) {
	byGroup := make(map[string]int64, len(rows))
	var total int64
	latest := ""
	for _, row := range rows {
		if row.UnreadCount <= 0 {
			continue
		}
		byGroup[row.GroupID] = row.UnreadCount
		total += row.UnreadCount
		if row.MaxCreatedAt > latest {
			latest = row.MaxCreatedAt
		}
	}
	return byGroup, total, latest
}

func (s *server) handleGetUnreadNotifications(ctx context.Context, _ *struct{}) (*unreadNotificationsOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}
	if s.notificationUnreadLimiter != nil {
		if err := checkRateLimit(s.notificationUnreadLimiter, caller.ID, "too many unread notification requests"); err != nil {
			return nil, err
		}
	}

	var out UnreadNotificationsDTO
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		rows, err := q.CountUnreadNotificationsByGroup(ctx, sqlc.CountUnreadNotificationsByGroupParams{
			UserID:      caller.ID,
			ActorUserID: caller.ID,
		})
		if err != nil {
			return err
		}
		byGroup, total, _ := collectUnreadByGroup(rows)

		seenAt := ""
		state, stateErr := q.GetUserNotificationState(ctx, caller.ID)
		if stateErr == nil {
			seenAt = state.LastSeenAt
		} else if !errors.Is(stateErr, sql.ErrNoRows) {
			return stateErr
		}

		out = UnreadNotificationsDTO{
			TotalUnread: total,
			ByGroup:     byGroup,
			SeenAt:      seenAt,
		}
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "load unread notifications failed", "failed to load unread notifications")
	}

	return &unreadNotificationsOutput{Body: out}, nil
}

func (s *server) handleMarkNotificationsRead(ctx context.Context, _ *struct{}) (*markNotificationsReadOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}
	if s.notificationReadLimiter != nil {
		if err := checkRateLimit(s.notificationReadLimiter, caller.ID, "too many notification read requests"); err != nil {
			return nil, err
		}
	}

	var out MarkNotificationsReadDTO
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		rows, err := q.CountUnreadNotificationsByGroup(ctx, sqlc.CountUnreadNotificationsByGroupParams{
			UserID:      caller.ID,
			ActorUserID: caller.ID,
		})
		if err != nil {
			return err
		}
		clearedByGroup, clearedTotal, latestUnread := collectUnreadByGroup(rows)

		existingSeenAt := ""
		existing, stateErr := q.GetUserNotificationState(ctx, caller.ID)
		if stateErr == nil {
			existingSeenAt = existing.LastSeenAt
		} else if !errors.Is(stateErr, sql.ErrNoRows) {
			return stateErr
		}

		now := db.NowRFC3339()
		seenAt := maxTimestampString(now, latestUnread, existingSeenAt)
		// Avoid unnecessary write churn on no-op focus/visibility pings when nothing is unread.
		if existingSeenAt != "" && clearedTotal == 0 {
			out = MarkNotificationsReadDTO{
				TotalUnread:    0,
				ByGroup:        map[string]int64{},
				ClearedTotal:   0,
				ClearedByGroup: map[string]int64{},
				SeenAt:         existingSeenAt,
			}
			return nil
		}

		updated, err := q.UpsertUserNotificationState(ctx, sqlc.UpsertUserNotificationStateParams{
			UserID:     caller.ID,
			LastSeenAt: seenAt,
			UpdatedAt:  now,
		})
		if err != nil {
			return err
		}

		out = MarkNotificationsReadDTO{
			TotalUnread:    0,
			ByGroup:        map[string]int64{},
			ClearedTotal:   clearedTotal,
			ClearedByGroup: clearedByGroup,
			SeenAt:         updated.LastSeenAt,
		}
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "mark notifications read failed", "failed to mark notifications read")
	}

	return &markNotificationsReadOutput{Body: out}, nil
}
