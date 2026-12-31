package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func (f *debounceTestFixture) doNotifJSON(t *testing.T, method, path, userID string, body any) (int, []byte) {
	t.Helper()
	resp, raw := f.doJSON(t, method, path, userID, body)
	return resp.StatusCode, raw
}

func TestNotificationEndpointsAuthAndLifecycle(t *testing.T) {
	f := newDebounceFixture(t, true)
	ctx := context.Background()

	// Unauthenticated callers receive 401.
	if code, _ := f.doNotifJSON(t, http.MethodGet, "/api/notifications/unread", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("unauth GET unread = %d, want 401", code)
	}
	if code, _ := f.doNotifJSON(t, http.MethodPost, "/api/notifications/read", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("unauth POST read = %d, want 401", code)
	}

	// Mark Sam and Alex read at baseline.
	for _, uid := range []string{f.sam.ID, f.alex.ID} {
		code, _ := f.doNotifJSON(t, http.MethodPost, "/api/notifications/read", uid, nil)
		if code != http.StatusOK {
			t.Fatalf("baseline mark read for %s = %d", uid, code)
		}
	}

	// Alex adds expenses in groupA (2) and groupB (1).
	for _, tc := range []struct {
		groupID string
		desc    string
	}{
		{f.groupA.ID, "Groceries"},
		{f.groupB.ID, "Lift Tickets"},
		{f.groupA.ID, "Coffee"},
	} {
		code, raw := f.doNotifJSON(t, http.MethodPost, "/api/groups/"+tc.groupID+"/expenses", f.alex.ID, map[string]any{
			"description":     tc.desc,
			"expense_date":    "2026-12-20",
			"amount_minor":    2500,
			"paid_by_user_id": f.alex.ID,
			"split_mode":      "equal",
			"participants":    []string{f.alex.ID, f.sam.ID, f.jordan.ID},
		})
		if code != http.StatusCreated {
			t.Fatalf("create expense %q = %d: %s", tc.desc, code, string(raw))
		}
	}

	// Shift Jordan's groupB joined_at into the future and add an early groupA log to verify joined_at filtering.
	earlyTS := time.Now().UTC().Add(-24 * time.Hour).Format(db.FixedWidthRFC3339Layout)
	if _, err := f.sqlDB.ExecContext(ctx,
		`UPDATE group_members SET joined_at = ? WHERE group_id = ? AND user_id = ?`,
		time.Now().UTC().Add(time.Hour).Format(db.FixedWidthRFC3339Layout), f.groupB.ID, f.jordan.ID,
	); err != nil {
		t.Fatalf("shift jordan joined_at: %v", err)
	}
	if _, err := f.q.CreateActivityLog(ctx, sqlc.CreateActivityLogParams{
		ID: db.NewID(), GroupID: f.groupA.ID, EntityType: "expense", EntityID: "old_e",
		Action: "created", ActorUserID: f.alex.ID, Summary: "Old expense", CreatedAt: earlyTS,
	}); err != nil {
		t.Fatalf("insert early activity: %v", err)
	}

	// Alex (actor) sees 0 unread.
	code, raw := f.doNotifJSON(t, http.MethodGet, "/api/notifications/unread", f.alex.ID, nil)
	if code != http.StatusOK {
		t.Fatalf("alex unread = %d: %s", code, string(raw))
	}
	var alexUnread UnreadNotificationsDTO
	if err := json.Unmarshal(raw, &alexUnread); err != nil {
		t.Fatalf("decode alex unread: %v", err)
	}
	if alexUnread.TotalUnread != 0 || len(alexUnread.ByGroup) != 0 {
		t.Fatalf("expected 0 unread for actor alex, got %+v", alexUnread)
	}

	// Sam sees 2 in groupA and 1 in groupB (total 3; earlyTS excluded by Sam's baseline watermark).
	code, raw = f.doNotifJSON(t, http.MethodGet, "/api/notifications/unread", f.sam.ID, nil)
	if code != http.StatusOK {
		t.Fatalf("sam unread = %d: %s", code, string(raw))
	}
	var samUnread UnreadNotificationsDTO
	if err := json.Unmarshal(raw, &samUnread); err != nil {
		t.Fatalf("decode sam unread: %v", err)
	}
	if samUnread.TotalUnread != 3 || samUnread.ByGroup[f.groupA.ID] != 2 || samUnread.ByGroup[f.groupB.ID] != 1 {
		t.Fatalf("sam unread = %+v, want total=3 groupA=2 groupB=1", samUnread)
	}

	// Jordan sees only groupA (joined_at in groupB is in the future, and earlyTS is before groupA joined_at).
	code, raw = f.doNotifJSON(t, http.MethodGet, "/api/notifications/unread", f.jordan.ID, nil)
	if code != http.StatusOK {
		t.Fatalf("jordan unread = %d: %s", code, string(raw))
	}
	var jordanUnread UnreadNotificationsDTO
	if err := json.Unmarshal(raw, &jordanUnread); err != nil {
		t.Fatalf("decode jordan unread: %v", err)
	}
	if jordanUnread.TotalUnread != 2 || jordanUnread.ByGroup[f.groupA.ID] != 2 || jordanUnread.ByGroup[f.groupB.ID] != 0 {
		t.Fatalf("jordan unread = %+v, want total=2 groupA=2 groupB=0", jordanUnread)
	}

	// Flushing debounced pushes sends Sam badge_count=3, Jordan badge_count=2, and nothing to Alex.
	FlushPendingPushNotifications(ctx, f.sqlDB, f.pushSvc, true)
	events := f.sender.events()
	gotBadge := make(map[string]int)
	for _, ev := range events {
		if ev.sub.UserID == f.alex.ID {
			t.Fatalf("actor alex unexpectedly received push: %+v", ev.msg)
		}
		if ev.msg.BadgeCount == nil {
			t.Fatalf("expected non-nil badge_count for %s", ev.sub.UserID)
		}
		gotBadge[ev.sub.UserID] = *ev.msg.BadgeCount
	}
	if gotBadge[f.sam.ID] != 3 {
		t.Fatalf("sam push badge_count = %d, want 3", gotBadge[f.sam.ID])
	}
	if gotBadge[f.jordan.ID] != 2 {
		t.Fatalf("jordan push badge_count = %d, want 2", gotBadge[f.jordan.ID])
	}

	// Marking read returns cleared counts and zeroes server unread state (cross-device).
	code, raw = f.doNotifJSON(t, http.MethodPost, "/api/notifications/read", f.sam.ID, nil)
	if code != http.StatusOK {
		t.Fatalf("sam mark read = %d: %s", code, string(raw))
	}
	var marked MarkNotificationsReadDTO
	if err := json.Unmarshal(raw, &marked); err != nil {
		t.Fatalf("decode mark read: %v", err)
	}
	if marked.TotalUnread != 0 || len(marked.ByGroup) != 0 {
		t.Fatalf("expected remaining unread=0, got %+v", marked)
	}
	if marked.ClearedTotal != 3 || marked.ClearedByGroup[f.groupA.ID] != 2 || marked.ClearedByGroup[f.groupB.ID] != 1 {
		t.Fatalf("unexpected cleared counts: %+v", marked)
	}

	// Follow-up GET unread returns 0 and empty map.
	code, raw = f.doNotifJSON(t, http.MethodGet, "/api/notifications/unread", f.sam.ID, nil)
	if code != http.StatusOK {
		t.Fatalf("sam follow-up unread = %d: %s", code, string(raw))
	}
	var followUp UnreadNotificationsDTO
	if err := json.Unmarshal(raw, &followUp); err != nil {
		t.Fatalf("decode sam follow-up unread: %v", err)
	}
	if followUp.TotalUnread != 0 || len(followUp.ByGroup) != 0 {
		t.Fatalf("sam follow-up unread = %+v, want 0", followUp)
	}

	// Immediate settlement push AFTER Sam reads shows badge_count=1 (only the settlement).
	f.sender.reset()
	code, raw = f.doNotifJSON(t, http.MethodPost, "/api/groups/"+f.groupA.ID+"/settlements", f.alex.ID, map[string]any{
		"from_user_id": f.alex.ID,
		"to_user_id":   f.sam.ID,
		"amount_minor": 1000,
		"method":       "venmo",
		"settled_date": "2026-12-20",
	})
	if code != http.StatusCreated {
		t.Fatalf("create settlement = %d: %s", code, string(raw))
	}
	sawSam := false
	for _, ev := range f.sender.events() {
		if ev.sub.UserID == f.sam.ID {
			sawSam = true
			if ev.msg.BadgeCount == nil {
				t.Fatal("sam settlement push badge_count = nil, want 1")
			}
			if *ev.msg.BadgeCount != 1 {
				t.Fatalf("sam settlement push badge_count = %d, want 1", *ev.msg.BadgeCount)
			}
		}
	}
	if !sawSam {
		t.Fatal("expected immediate settlement push for sam")
	}

	// Read-before-flush: Alex adds expense, Sam reads BEFORE debounce flush -> flushed push carries badge_count=0.
	f.sender.reset()
	code, raw = f.doNotifJSON(t, http.MethodPost, "/api/groups/"+f.groupA.ID+"/expenses", f.alex.ID, map[string]any{
		"description":     "Dinner",
		"expense_date":    "2026-12-20",
		"amount_minor":    4000,
		"paid_by_user_id": f.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{f.alex.ID, f.sam.ID, f.jordan.ID},
	})
	if code != http.StatusCreated {
		t.Fatalf("create dinner = %d: %s", code, string(raw))
	}
	if code, _ := f.doNotifJSON(t, http.MethodPost, "/api/notifications/read", f.sam.ID, nil); code != http.StatusOK {
		t.Fatalf("sam read before flush = %d", code)
	}
	FlushPendingPushNotifications(ctx, f.sqlDB, f.pushSvc, true)
	sawSam = false
	for _, ev := range f.sender.events() {
		if ev.sub.UserID == f.sam.ID {
			sawSam = true
			if ev.msg.BadgeCount == nil {
				t.Fatal("sam read-before-flush push badge_count = nil, want 0")
			}
			if *ev.msg.BadgeCount != 0 {
				t.Fatalf("sam read-before-flush push badge_count = %d, want 0", *ev.msg.BadgeCount)
			}
		}
	}
	if !sawSam {
		t.Fatal("expected flushed push for sam after read-before-flush")
	}

	// Monotonicity: UpsertUserNotificationState never moves last_seen_at or updated_at backwards.
	futureTS := time.Now().UTC().Add(48 * time.Hour).Format(db.FixedWidthRFC3339Layout)
	if _, err := f.q.UpsertUserNotificationState(ctx, sqlc.UpsertUserNotificationStateParams{
		UserID: f.sam.ID, LastSeenAt: futureTS, UpdatedAt: futureTS,
	}); err != nil {
		t.Fatalf("seed future watermark: %v", err)
	}
	code, raw = f.doNotifJSON(t, http.MethodPost, "/api/notifications/read", f.sam.ID, nil)
	if code != http.StatusOK {
		t.Fatalf("sam mark read with future watermark = %d: %s", code, string(raw))
	}
	var monoOut MarkNotificationsReadDTO
	if err := json.Unmarshal(raw, &monoOut); err != nil {
		t.Fatalf("decode mono out: %v", err)
	}
	if monoOut.SeenAt != futureTS {
		t.Fatalf("watermark regressed: got %q, want %q", monoOut.SeenAt, futureTS)
	}
	stateAfter, err := f.q.GetUserNotificationState(ctx, f.sam.ID)
	if err != nil {
		t.Fatalf("reload sam notification state: %v", err)
	}
	if stateAfter.UpdatedAt != futureTS {
		t.Fatalf("updated_at regressed: got %q, want %q", stateAfter.UpdatedAt, futureTS)
	}
}

func TestMigration037BackfillsExistingUsersToZeroUnread(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_037.db")

	preDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	tx, err := preDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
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
	now := "2026-12-01T10:00:00.000000000Z"
	later := "2026-12-05T12:00:00.000000000Z"
	newest := "2026-12-06T09:00:00.000000000Z"
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") || entry.Name() == "037_notification_read_state.sql" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(migDir, entry.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		if _, err := tx.ExecContext(ctx, string(raw)); err != nil {
			t.Fatalf("exec %s: %v", entry.Name(), err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, entry.Name(), now); err != nil {
			t.Fatalf("record %s: %v", entry.Name(), err)
		}
	}
	// Seed 3 real users (u_a, u_b in g1/g2; u_empty with no activity), 1 stub user, 2 groups, and 2 activity logs.
	if _, err := tx.ExecContext(ctx, `INSERT INTO users (id, email, name, is_stub, created_at) VALUES ('u_a', 'a@example.com', 'A', 0, ?), ('u_b', 'b@example.com', 'B', 0, ?), ('u_empty', 'empty@example.com', 'Empty', 0, ?), ('u_stub', 'stub@example.invalid', 'Stub', 1, ?)`, now, now, now, now); err != nil {
		t.Fatalf("insert users: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO groups (id, name, created_at) VALUES ('g1', 'Home', ?), ('g2', 'Trip', ?)`, now, now); err != nil {
		t.Fatalf("insert groups: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO group_members (group_id, user_id, role, joined_at) VALUES ('g1', 'u_a', 'owner', ?), ('g1', 'u_b', 'member', ?), ('g2', 'u_b', 'owner', ?), ('g1', 'u_stub', 'member', ?)`, now, now, now, now); err != nil {
		t.Fatalf("insert members: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO activity_logs (id, group_id, entity_type, entity_id, action, actor_user_id, summary, created_at) VALUES ('act1', 'g1', 'expense', 'e1', 'created', 'u_a', 'A added lunch', ?), ('act2', 'g2', 'expense', 'e2', 'created', 'u_b', 'B added flight', ?)`, later, newest); err != nil {
		t.Fatalf("insert activity: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit pre-037 db: %v", err)
	}
	if err := preDB.Close(); err != nil {
		t.Fatalf("close pre-037 db: %v", err)
	}

	upgraded, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("upgrade db: %v", err)
	}
	defer func() { _ = upgraded.Close() }()

	q := sqlc.New(upgraded)
	// u_a sees g1 max (later). u_b sees max across g1 and g2 (newest). u_empty falls back to created_at (now).
	stateA, err := q.GetUserNotificationState(ctx, "u_a")
	if err != nil || stateA.LastSeenAt != later || stateA.UpdatedAt != later {
		t.Fatalf("u_a state = %+v err=%v, want %q", stateA, err, later)
	}
	stateB, err := q.GetUserNotificationState(ctx, "u_b")
	if err != nil || stateB.LastSeenAt != newest || stateB.UpdatedAt != newest {
		t.Fatalf("u_b state = %+v err=%v, want %q", stateB, err, newest)
	}
	stateEmpty, err := q.GetUserNotificationState(ctx, "u_empty")
	if err != nil || stateEmpty.LastSeenAt != now || stateEmpty.UpdatedAt != now {
		t.Fatalf("u_empty state = %+v err=%v, want %q", stateEmpty, err, now)
	}
	unreadB, err := q.CountTotalUnreadNotificationsForUser(ctx, sqlc.CountTotalUnreadNotificationsForUserParams{UserID: "u_b", ActorUserID: "u_b"})
	if err != nil || unreadB != 0 {
		t.Fatalf("u_b unread = %d err=%v, want 0", unreadB, err)
	}
	if _, err := q.GetUserNotificationState(ctx, "u_stub"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for stub user, got err=%v", err)
	}

	// Post-upgrade transition: new activity strictly after watermark increments unread to 1.
	afterTS := "2026-12-07T10:00:00.000000000Z"
	if _, err := q.CreateActivityLog(ctx, sqlc.CreateActivityLogParams{
		ID: "act3", GroupID: "g1", EntityType: "expense", EntityID: "e3",
		Action: "created", ActorUserID: "u_a", Summary: "A added dinner", CreatedAt: afterTS,
	}); err != nil {
		t.Fatalf("insert post-upgrade activity: %v", err)
	}
	unreadB, err = q.CountTotalUnreadNotificationsForUser(ctx, sqlc.CountTotalUnreadNotificationsForUserParams{UserID: "u_b", ActorUserID: "u_b"})
	if err != nil || unreadB != 1 {
		t.Fatalf("u_b post-upgrade unread = %d err=%v, want 1", unreadB, err)
	}
}
