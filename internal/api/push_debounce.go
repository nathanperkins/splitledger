package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/push"
)

const (
	// PushDebounceIdle is the sliding idle delay before a queued group push burst flushes.
	PushDebounceIdle = 2 * time.Minute
	// PushDebounceMaxWait caps how long a continuous burst may be delayed from its first event.
	PushDebounceMaxWait = 10 * time.Minute
	// PushDebounceTickInterval is the default background worker poll interval.
	PushDebounceTickInterval = 10 * time.Second

	pushEnqueueTimeout    = 3 * time.Second
	pushClaimTimeout      = 3 * time.Second
	pushRequeueTimeout    = 2 * time.Second
	pushTickTimeout       = 15 * time.Second
	maxPushActorNameRunes = 80
	maxUserURLsJSONBytes  = 64 << 10
)

type pendingPushNotification struct {
	groupID      string
	actorUserID  string
	firstAt      string
	sendAfter    string
	eventCount   int64
	actorName    string
	groupName    string
	title        string
	body         string
	url          string
	tag          string
	userURLsJSON sql.NullString
}

func (s *server) enqueueGroupPush(ctx context.Context, groupID, actorUserID string, msg push.Message, urlForUser func(userID string) string) {
	if s.deps.Push == nil || !s.deps.Push.Enabled() {
		return
	}
	if s.deps.DB == nil || groupID == "" {
		return
	}
	if actorUserID == "" {
		s.deps.Push.NotifyGroupWithURL(ctx, groupID, actorUserID, msg, urlForUser)
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	enqueueCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pushEnqueueTimeout)
	defer cancel()

	if err := enqueueGroupPushAt(enqueueCtx, s.deps.DB, groupID, actorUserID, msg, urlForUser, time.Now().UTC(), PushDebounceIdle, PushDebounceMaxWait); err != nil {
		log.Printf("push: enqueue debounced notification failed for group=%s actor=%s: %v", groupID, actorUserID, err)
	}
}

func enqueueGroupPushAt(
	ctx context.Context,
	sqlDB *sql.DB,
	groupID, actorUserID string,
	msg push.Message,
	urlForUser func(userID string) string,
	now time.Time,
	idle, maxWait time.Duration,
) error {
	if sqlDB == nil || groupID == "" || actorUserID == "" {
		return nil
	}
	if idle <= 0 {
		idle = PushDebounceIdle
	}
	if maxWait <= 0 {
		maxWait = PushDebounceMaxWait
	}
	nowUTC := now.UTC()
	nowStr := nowUTC.Format(db.FixedWidthRFC3339Layout)
	safeURL := push.ValidateRelativeURL(msg.URL)

	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire write connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("begin immediate tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()

	actorName := lookupActorNameTx(ctx, conn, actorUserID)
	groupName := lookupGroupNameTx(ctx, conn, groupID, msg.Title)

	var firstAtStr string
	var existingCount int64
	err = conn.QueryRowContext(
		ctx,
		`SELECT first_at, event_count FROM pending_push_notifications WHERE group_id = ? AND actor_user_id = ?`,
		groupID, actorUserID,
	).Scan(&firstAtStr, &existingCount)

	switch {
	case errors.Is(err, sql.ErrNoRows):
		var userURLsJSON sql.NullString
		if urlForUser != nil {
			q := sqlc.New(conn)
			members, memErr := q.ListGroupMembers(ctx, groupID)
			if memErr != nil {
				return fmt.Errorf("list group members for push urls: %w", memErr)
			}
			perUser := make(map[string]string)
			for _, m := range members {
				if m.ID == actorUserID || m.IsStub != 0 {
					continue
				}
				perUser[m.ID] = push.ValidateRelativeURL(urlForUser(m.ID))
			}
			if len(perUser) > 0 {
				encoded, marshalErr := json.Marshal(perUser)
				if marshalErr != nil {
					return fmt.Errorf("marshal per-user push urls: %w", marshalErr)
				}
				if len(encoded) <= maxUserURLsJSONBytes {
					userURLsJSON = sql.NullString{String: string(encoded), Valid: true}
				}
			}
		}

		delay := idle
		if maxWait < delay {
			delay = maxWait
		}
		sendAfter := nowUTC.Add(delay).Format(db.FixedWidthRFC3339Layout)
		if _, err := conn.ExecContext(
			ctx,
			`INSERT INTO pending_push_notifications (
				group_id, actor_user_id, first_at, send_after, event_count,
				actor_name, group_name, title, body, url, tag, user_urls_json
			) VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?)`,
			groupID, actorUserID, nowStr, sendAfter,
			actorName, groupName, msg.Title, msg.Body, safeURL, msg.Tag, userURLsJSON,
		); err != nil {
			return fmt.Errorf("insert pending push notification: %w", err)
		}

	case err != nil:
		return fmt.Errorf("query pending push notification: %w", err)

	default:
		firstAt, parseErr := time.Parse(db.FixedWidthRFC3339Layout, firstAtStr)
		if parseErr != nil {
			firstAt = nowUTC
		}
		nextSendAfter := nowUTC.Add(idle)
		maxSendAfter := firstAt.Add(maxWait)
		if nextSendAfter.After(maxSendAfter) {
			nextSendAfter = maxSendAfter
		}
		if _, err := conn.ExecContext(
			ctx,
			`UPDATE pending_push_notifications
			 SET send_after = ?, event_count = event_count + 1, actor_name = ?, group_name = ?, user_urls_json = NULL
			 WHERE group_id = ? AND actor_user_id = ?`,
			nextSendAfter.Format(db.FixedWidthRFC3339Layout), actorName, groupName, groupID, actorUserID,
		); err != nil {
			return fmt.Errorf("update pending push notification: %w", err)
		}
	}

	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit pending push notification: %w", err)
	}
	committed = true
	return nil
}

func lookupActorNameTx(ctx context.Context, conn *sql.Conn, actorUserID string) string {
	var name string
	if err := conn.QueryRowContext(ctx, `SELECT name FROM users WHERE id = ?`, actorUserID).Scan(&name); err == nil {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			return trimmed
		}
	}
	return "Someone"
}

func lookupGroupNameTx(ctx context.Context, conn *sql.Conn, groupID, fallbackTitle string) string {
	var name string
	if err := conn.QueryRowContext(ctx, `SELECT name FROM groups WHERE id = ?`, groupID).Scan(&name); err == nil {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			return trimmed
		}
	}
	if trimmed := strings.TrimSpace(fallbackTitle); trimmed != "" {
		return trimmed
	}
	return "SplitLedger"
}

func claimDuePendingPushNotifications(ctx context.Context, sqlDB *sql.DB, now time.Time, flushAll bool) ([]pendingPushNotification, error) {
	claimCtx, cancel := context.WithTimeout(ctx, pushClaimTimeout)
	defer cancel()

	conn, err := sqlDB.Conn(claimCtx)
	if err != nil {
		return nil, fmt.Errorf("acquire write connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(claimCtx, "BEGIN IMMEDIATE"); err != nil {
		return nil, fmt.Errorf("begin immediate tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()

	nowStr := now.UTC().Format(db.FixedWidthRFC3339Layout)
	var rows *sql.Rows
	if flushAll {
		rows, err = conn.QueryContext(
			claimCtx,
			`SELECT group_id, actor_user_id, first_at, send_after, event_count,
			        actor_name, group_name, title, body, url, tag, user_urls_json
			 FROM pending_push_notifications
			 ORDER BY send_after ASC, group_id ASC, actor_user_id ASC`,
		)
	} else {
		rows, err = conn.QueryContext(
			claimCtx,
			`SELECT group_id, actor_user_id, first_at, send_after, event_count,
			        actor_name, group_name, title, body, url, tag, user_urls_json
			 FROM pending_push_notifications
			 WHERE send_after <= ?
			 ORDER BY send_after ASC, group_id ASC, actor_user_id ASC`,
			nowStr,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("query due pending push notifications: %w", err)
	}

	var claimed []pendingPushNotification
	for rows.Next() {
		var item pendingPushNotification
		if scanErr := rows.Scan(
			&item.groupID, &item.actorUserID, &item.firstAt, &item.sendAfter, &item.eventCount,
			&item.actorName, &item.groupName, &item.title, &item.body, &item.url, &item.tag, &item.userURLsJSON,
		); scanErr != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan pending push notification: %w", scanErr)
		}
		claimed = append(claimed, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate pending push notifications: %w", err)
	}
	_ = rows.Close()

	if len(claimed) > 0 {
		if flushAll {
			if _, err := conn.ExecContext(claimCtx, `DELETE FROM pending_push_notifications`); err != nil {
				return nil, fmt.Errorf("delete claimed pending push notifications: %w", err)
			}
		} else {
			if _, err := conn.ExecContext(claimCtx, `DELETE FROM pending_push_notifications WHERE send_after <= ?`, nowStr); err != nil {
				return nil, fmt.Errorf("delete due pending push notifications: %w", err)
			}
		}
	}

	if _, err := conn.ExecContext(claimCtx, "COMMIT"); err != nil {
		return nil, fmt.Errorf("commit claim pending push notifications: %w", err)
	}
	committed = true
	return claimed, nil
}

func buildPendingPushPayload(item pendingPushNotification) (push.Message, func(userID string) string) {
	if item.eventCount <= 1 {
		msg := push.Message{
			Title: item.title,
			Body:  item.body,
			URL:   push.ValidateRelativeURL(item.url),
			Tag:   item.tag,
		}
		var urlForUser func(userID string) string
		if item.userURLsJSON.Valid && strings.TrimSpace(item.userURLsJSON.String) != "" {
			var perUser map[string]string
			if err := json.Unmarshal([]byte(item.userURLsJSON.String), &perUser); err == nil && len(perUser) > 0 {
				fallbackURL := msg.URL
				urlForUser = func(userID string) string {
					if u, ok := perUser[userID]; ok && u != "" {
						return u
					}
					return fallbackURL
				}
			}
		}
		return msg, urlForUser
	}

	actorName := strings.TrimSpace(item.actorName)
	if actorName == "" {
		actorName = "Someone"
	} else {
		actorName = truncateRunes(actorName, maxPushActorNameRunes)
	}
	groupName := strings.TrimSpace(item.groupName)
	if groupName == "" {
		groupName = strings.TrimSpace(item.title)
	}
	if groupName == "" {
		groupName = "SplitLedger"
	}
	msg := push.Message{
		Title: groupName,
		Body:  truncateRunes(fmt.Sprintf("%s made %d updates", actorName, item.eventCount), maxPushBodyRunes),
		URL:   groupActivityURL(item.groupID),
		Tag:   "group-activity-" + item.groupID + "-" + item.actorUserID,
	}
	return msg, nil
}

func requeuePendingPushNotifications(sqlDB *sql.DB, items []pendingPushNotification, now time.Time) {
	if sqlDB == nil || len(items) == 0 {
		return
	}
	requeueCtx, cancel := context.WithTimeout(context.Background(), pushRequeueTimeout)
	defer cancel()

	conn, err := sqlDB.Conn(requeueCtx)
	if err != nil {
		log.Printf("push: requeue acquire connection failed for %d burst(s): %v", len(items), err)
		return
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(requeueCtx, "BEGIN IMMEDIATE"); err != nil {
		log.Printf("push: requeue begin tx failed for %d burst(s): %v", len(items), err)
		return
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()

	nowStr := now.UTC().Format(db.FixedWidthRFC3339Layout)
	for _, item := range items {
		if _, err := conn.ExecContext(
			requeueCtx,
			`INSERT OR IGNORE INTO pending_push_notifications (
				group_id, actor_user_id, first_at, send_after, event_count,
				actor_name, group_name, title, body, url, tag, user_urls_json
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			item.groupID, item.actorUserID, item.firstAt, nowStr, item.eventCount,
			item.actorName, item.groupName, item.title, item.body, item.url, item.tag, item.userURLsJSON,
		); err != nil {
			log.Printf("push: requeue insert failed for group=%s actor=%s: %v", item.groupID, item.actorUserID, err)
		}
	}

	if _, err := conn.ExecContext(requeueCtx, "COMMIT"); err != nil {
		log.Printf("push: requeue commit failed for %d burst(s): %v", len(items), err)
		return
	}
	committed = true
}

func flushPendingPushNotificationsAt(ctx context.Context, sqlDB *sql.DB, pushSvc *push.Service, now time.Time, flushAll bool) int {
	if sqlDB == nil || pushSvc == nil || !pushSvc.Enabled() {
		return 0
	}
	if ctx == nil {
		ctx = context.Background()
	}

	claimed, err := claimDuePendingPushNotifications(ctx, sqlDB, now, flushAll)
	if err != nil {
		log.Printf("push: claim pending notifications failed: %v", err)
		return 0
	}
	if len(claimed) == 0 {
		return 0
	}

	// SQLite connection and write lock are released before any Web Push HTTP calls run.
	for i, item := range claimed {
		if ctx.Err() != nil {
			requeuePendingPushNotifications(sqlDB, claimed[i:], now)
			return i
		}
		msg, urlForUser := buildPendingPushPayload(item)
		pushSvc.NotifyGroupWithURLContext(ctx, item.groupID, item.actorUserID, msg, urlForUser)
	}
	return len(claimed)
}

// FlushPendingPushNotifications atomically claims and delivers due pending group
// push notifications (send_after <= now). When flushAll is true, all queued rows
// are flushed regardless of send_after (used during graceful shutdown).
func FlushPendingPushNotifications(ctx context.Context, sqlDB *sql.DB, pushSvc *push.Service, flushAll bool) int {
	return flushPendingPushNotificationsAt(ctx, sqlDB, pushSvc, time.Now().UTC(), flushAll)
}

// StartPushDebounceWorker runs a background goroutine that flushes due pending
// group push notifications on every tick until ctx is canceled. The returned wait
// function blocks until the worker goroutine exits cleanly.
func StartPushDebounceWorker(ctx context.Context, sqlDB *sql.DB, pushSvc *push.Service, interval time.Duration) (wait func()) {
	if sqlDB == nil || pushSvc == nil || !pushSvc.Enabled() {
		return func() {}
	}
	if interval <= 0 {
		interval = PushDebounceTickInterval
	}
	if ctx == nil {
		ctx = context.Background()
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		// Flush any overdue notifications left behind by an unclean restart right away.
		tickFlush := func() {
			flushCtx, cancel := context.WithTimeout(context.Background(), pushTickTimeout)
			defer cancel()
			FlushPendingPushNotifications(flushCtx, sqlDB, pushSvc, false)
		}
		tickFlush()

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				tickFlush()
			}
		}
	}()
	return func() { <-done }
}
