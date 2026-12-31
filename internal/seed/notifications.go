package seed

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func isSeedDemoDisabled(raw string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return false
	}
	if trimmed == "no" || trimmed == "off" {
		return true
	}
	enabled, err := strconv.ParseBool(trimmed)
	if err != nil {
		return false
	}
	return !enabled
}

func markSeededNotificationsRead(ctx context.Context, q *sqlc.Queries, userIDs []string) error {
	now := db.NowRFC3339()
	for _, uid := range userIDs {
		latest, err := q.GetLatestUnreadNotificationTimestampForUser(ctx, sqlc.GetLatestUnreadNotificationTimestampForUserParams{
			UserID:      uid,
			ActorUserID: uid,
		})
		if err != nil {
			return fmt.Errorf("seed: latest notification timestamp for %s: %w", uid, err)
		}
		seenAt := now
		if latest > seenAt {
			seenAt = latest
		}
		if _, err := q.UpsertUserNotificationState(ctx, sqlc.UpsertUserNotificationStateParams{
			UserID:     uid,
			LastSeenAt: seenAt,
			UpdatedAt:  now,
		}); err != nil {
			return fmt.Errorf("seed: mark notifications read for %s: %w", uid, err)
		}
	}
	return nil
}
