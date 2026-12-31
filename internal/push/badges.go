package push

import (
	"context"
	"log"
	"math"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

// BadgeCounter is an optional Store capability that resolves a recipient's total
// unread notification count across all groups for Web Push badge_count delivery.
type BadgeCounter interface {
	CountUnreadNotificationsForUser(ctx context.Context, userID string) (int64, error)
}

// BatchBadgeCounter is an optional Store capability that resolves unread notification
// counts for multiple recipients in a single query.
type BatchBadgeCounter interface {
	CountUnreadNotificationsForUsers(ctx context.Context, userIDs []string) (map[string]int64, error)
}

func (s *sqlcStore) CountUnreadNotificationsForUser(ctx context.Context, userID string) (int64, error) {
	return s.q.CountTotalUnreadNotificationsForUser(ctx, sqlc.CountTotalUnreadNotificationsForUserParams{
		UserID:      userID,
		ActorUserID: userID,
	})
}

func (s *sqlcStore) CountUnreadNotificationsForUsers(ctx context.Context, userIDs []string) (map[string]int64, error) {
	if len(userIDs) == 0 {
		return map[string]int64{}, nil
	}
	rows, err := s.q.CountUnreadNotificationsForUsers(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(userIDs))
	for _, uid := range userIDs {
		out[uid] = 0
	}
	for _, r := range rows {
		out[r.UserID] = r.UnreadCount
	}
	return out, nil
}

func clampBadgeInt(count int64) int {
	if count < 0 {
		return 0
	}
	if count > math.MaxInt {
		return math.MaxInt
	}
	return int(count)
}

func uniqueTargetUserIDs(targets []Subscription) []string {
	seen := make(map[string]struct{}, len(targets))
	ids := make([]string, 0, len(targets))
	for _, target := range targets {
		if _, ok := seen[target.UserID]; ok {
			continue
		}
		seen[target.UserID] = struct{}{}
		ids = append(ids, target.UserID)
	}
	return ids
}

func resolveRecipientBadges(ctx context.Context, store Store, targets []Subscription, perSubTimeout time.Duration) map[string]int {
	if len(targets) == 0 || ctx.Err() != nil {
		return nil
	}
	userIDs := uniqueTargetUserIDs(targets)
	if len(userIDs) == 0 {
		return nil
	}
	if batch, ok := store.(BatchBadgeCounter); ok {
		lookupCtx, cancel := context.WithTimeout(ctx, perSubTimeout)
		counts, err := batch.CountUnreadNotificationsForUsers(lookupCtx, userIDs)
		cancel()
		if err != nil {
			log.Printf("push: batched badge count lookup failed for %d user(s): %s", len(userIDs), truncateRunes(err.Error(), maxLogErrRunes))
			return nil
		}
		badges := make(map[string]int, len(userIDs))
		for _, uid := range userIDs {
			badges[uid] = clampBadgeInt(counts[uid])
		}
		return badges
	}
	counter, ok := store.(BadgeCounter)
	if !ok {
		return nil
	}
	badges := make(map[string]int, len(userIDs))
	for _, uid := range userIDs {
		if ctx.Err() != nil {
			break
		}
		lookupCtx, cancel := context.WithTimeout(ctx, perSubTimeout)
		count, err := counter.CountUnreadNotificationsForUser(lookupCtx, uid)
		cancel()
		if err != nil {
			log.Printf("push: badge count lookup failed for user %s: %s", uid, truncateRunes(err.Error(), maxLogErrRunes))
			continue
		}
		badges[uid] = clampBadgeInt(count)
	}
	return badges
}
