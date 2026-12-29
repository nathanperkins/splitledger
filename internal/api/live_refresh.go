package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

const defaultSSEHeartbeatInterval = 25 * time.Second

type groupEventSub struct {
	ch chan struct{}
}

type groupEventState struct {
	rev  uint64
	subs map[*groupEventSub]struct{}
}

// GroupEventHub tracks monotonic per-group revision counters and fans out
// coalesced non-blocking notifications to active SSE subscribers.
type GroupEventHub struct {
	mu     sync.Mutex
	epoch  string
	groups map[string]*groupEventState
	closed bool
	done   chan struct{}
}

func newHubEpoch() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return hex.EncodeToString(buf[:])
	}
	return strconv.FormatInt(time.Now().UnixNano(), 16)
}

// NewGroupEventHub initializes an empty GroupEventHub with a unique process boot epoch.
func NewGroupEventHub() *GroupEventHub {
	return &GroupEventHub{
		epoch:  newHubEpoch(),
		groups: make(map[string]*groupEventState),
		done:   make(chan struct{}),
	}
}

// Epoch returns the unique boot epoch string for this hub instance.
func (h *GroupEventHub) Epoch() string {
	if h == nil {
		return ""
	}
	return h.epoch
}

// Notify increments the group's revision counter and wakes all active
// subscribers without blocking. It must only be called after DB commit succeeds.
func (h *GroupEventHub) Notify(groupID string) uint64 {
	if h == nil {
		return 0
	}
	id := strings.TrimSpace(groupID)
	if id == "" {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return 0
	}
	st := h.groups[id]
	if st == nil {
		st = &groupEventState{subs: make(map[*groupEventSub]struct{})}
		h.groups[id] = st
	}
	st.rev++
	for sub := range st.subs {
		select {
		case sub.ch <- struct{}{}:
		default:
			// Coalesced: subscriber will read the latest revision on wakeup.
		}
	}
	return st.rev
}

// Revision returns the latest monotonic revision observed for groupID.
func (h *GroupEventHub) Revision(groupID string) uint64 {
	if h == nil {
		return 0
	}
	id := strings.TrimSpace(groupID)
	if id == "" {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if st := h.groups[id]; st != nil {
		return st.rev
	}
	return 0
}

// Subscribe registers a listener for groupID and returns the current revision,
// a size-1 coalesced notification channel, and an idempotent unsubscribe func.
func (h *GroupEventHub) Subscribe(groupID string) (uint64, <-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	if h == nil {
		return 0, ch, func() {}
	}
	id := strings.TrimSpace(groupID)
	sub := &groupEventSub{ch: ch}

	h.mu.Lock()
	st := h.groups[id]
	if st == nil {
		st = &groupEventState{subs: make(map[*groupEventSub]struct{})}
		h.groups[id] = st
	}
	rev := st.rev
	if !h.closed {
		st.subs[sub] = struct{}{}
	}
	h.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			h.mu.Lock()
			if cur := h.groups[id]; cur != nil {
				delete(cur.subs, sub)
			}
			h.mu.Unlock()
		})
	}
	return rev, ch, unsubscribe
}

// Done is closed when Close is called so active streams exit promptly on shutdown.
func (h *GroupEventHub) Done() <-chan struct{} {
	if h == nil {
		return nil
	}
	return h.done
}

// Close closes the hub and unsubscribes all listeners. Safe to call multiple times.
func (h *GroupEventHub) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	for _, st := range h.groups {
		clear(st.subs)
	}
	close(h.done)
}

func (s *server) notifyGroupChanged(groupID string) {
	if s == nil || s.groupEvents == nil {
		return
	}
	s.groupEvents.Notify(groupID)
}

func (s *server) notifyUserGroupsChanged(ctx context.Context, userID string) {
	if s == nil || s.groupEvents == nil || s.deps.Queries == nil {
		return
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return
	}
	lookupCtx := context.Background()
	if ctx != nil && ctx.Err() == nil {
		lookupCtx = context.WithoutCancel(ctx)
	}
	lookupCtx, cancel := context.WithTimeout(lookupCtx, 2*time.Second)
	defer cancel()
	groups, err := s.deps.Queries.ListGroupsForUser(lookupCtx, uid)
	if err != nil {
		log.Printf("notify user groups changed lookup failed for user=%s: %v", uid, err)
		return
	}
	for _, g := range groups {
		s.notifyGroupChanged(g.ID)
	}
}

func (s *server) registerLiveRefreshRoutes(r *chi.Mux) {
	r.Get("/api/groups/{groupId}/events", s.handleGroupEventsSSE)
}

type sseGroupEventPayload struct {
	GroupID  string `json:"group_id"`
	Revision uint64 `json:"revision"`
	Epoch    string `json:"epoch"`
}

func parseSinceRevision(r *http.Request) (uint64, bool) {
	if raw := strings.TrimSpace(r.Header.Get("Last-Event-ID")); raw != "" {
		if rev, err := strconv.ParseUint(raw, 10, 64); err == nil {
			return rev, true
		}
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("since")); raw != "" {
		if rev, err := strconv.ParseUint(raw, 10, 64); err == nil {
			return rev, true
		}
	}
	return 0, false
}

func writeSSEEvent(w io.Writer, eventName, groupID string, revision uint64, epoch string) error {
	payload, err := json.Marshal(sseGroupEventPayload{
		GroupID:  groupID,
		Revision: revision,
		Epoch:    epoch,
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", revision, eventName, payload)
	return err
}

func flushSSE(rc *http.ResponseController, w http.ResponseWriter) error {
	err := rc.Flush()
	if err == nil {
		return nil
	}
	if errors.Is(err, http.ErrNotSupported) {
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		return nil
	}
	return err
}

func (s *server) handleGroupEventsSSE(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	if s.deps.Queries == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	groupID := strings.TrimSpace(chi.URLParam(r, "groupId"))
	if groupID == "" {
		http.Error(w, "group not found", http.StatusNotFound)
		return
	}
	if _, err := s.deps.Queries.GetGroupByID(r.Context(), groupID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "group not found", http.StatusNotFound)
			return
		}
		log.Printf("sse group lookup failed: %v", err)
		http.Error(w, "failed to load group", http.StatusInternalServerError)
		return
	}
	isMember, err := s.deps.Queries.IsGroupMember(r.Context(), sqlc.IsGroupMemberParams{
		GroupID: groupID,
		UserID:  user.ID,
	})
	if err != nil {
		log.Printf("sse membership lookup failed: %v", err)
		http.Error(w, "failed to verify membership", http.StatusInternalServerError)
		return
	}
	if !isMember {
		http.Error(w, "not a member of this group", http.StatusForbidden)
		return
	}

	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		log.Printf("sse clear write deadline failed: %v", err)
	}

	sinceRev, hasSince := parseSinceRevision(r)
	sinceEpoch := strings.TrimSpace(r.URL.Query().Get("epoch"))
	epoch := s.groupEvents.Epoch()
	currentRev, notifyCh, unsubscribe := s.groupEvents.Subscribe(groupID)
	defer unsubscribe()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	h.Set("Vary", "Cookie")
	w.WriteHeader(http.StatusOK)

	if err := writeSSEEvent(w, "ready", groupID, currentRev, epoch); err != nil {
		return
	}
	epochMismatch := sinceEpoch != "" && sinceEpoch != epoch
	if epochMismatch || (hasSince && sinceRev != currentRev) {
		if err := writeSSEEvent(w, "update", groupID, currentRev, epoch); err != nil {
			return
		}
	}
	if err := flushSSE(rc, w); err != nil {
		return
	}

	lastSentRev := currentRev
	interval := s.sseHeartbeatInterval
	if interval <= 0 {
		interval = defaultSSEHeartbeatInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var shutdownDone <-chan struct{}
	if s.shutdownCtx != nil {
		shutdownDone = s.shutdownCtx.Done()
	}
	hubDone := s.groupEvents.Done()
	reqDone := r.Context().Done()

	for {
		select {
		case <-reqDone:
			return
		case <-shutdownDone:
			return
		case <-hubDone:
			return
		case <-notifyCh:
			rev := s.groupEvents.Revision(groupID)
			if rev == lastSentRev {
				continue
			}
			if err := writeSSEEvent(w, "update", groupID, rev, epoch); err != nil {
				return
			}
			if err := flushSSE(rc, w); err != nil {
				return
			}
			lastSentRev = rev
		case <-ticker.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			if err := flushSSE(rc, w); err != nil {
				return
			}
		}
	}
}
