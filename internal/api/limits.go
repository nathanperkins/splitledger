package api

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/nathanperkins/splitledger/internal/statement"
)

const (
	// DefaultGeminiUserHourlyLimit caps per-user Gemini extraction calls per hour.
	DefaultGeminiUserHourlyLimit = 30
	// DefaultGeminiUserDailyLimit caps per-user Gemini extraction calls per 24 hours.
	DefaultGeminiUserDailyLimit = 100
	// DefaultGeminiGlobalDailyLimit caps total server-wide Gemini extraction calls per 24 hours.
	DefaultGeminiGlobalDailyLimit = 250

	// DefaultUploadUserHourlyCount caps per-user file uploads (receipts + avatars) per hour.
	DefaultUploadUserHourlyCount = 60
	// DefaultUploadUserDailyBytes caps per-user uploaded bytes (receipts + avatars) per 24 hours.
	DefaultUploadUserDailyBytes int64 = 200 << 20 // 200 MiB
	// DefaultMaxAttachmentsBytes caps cumulative regular-file bytes stored in ATTACHMENTS_DIR.
	DefaultMaxAttachmentsBytes int64 = 1 << 30 // 1 GiB

	// DefaultFXUserPerMinLimit caps per-user uncached FX lookups per minute.
	DefaultFXUserPerMinLimit = 60
	// DefaultFXGlobalPerMinLimit caps global outbound uncached FX lookups per minute.
	DefaultFXGlobalPerMinLimit = 120

	defaultLimiterMaxKeys    = 4096
	defaultLimiterPruneEvery = 128
	dailyQuotaWindow         = 24 * time.Hour
	hourlyQuotaWindow        = time.Hour
)

// QuotaConfig holds in-memory sustained quota and storage budget settings.
// When passed as a non-nil pointer in Deps.Quota, a value <= 0 disables that specific cap.
type QuotaConfig struct {
	GeminiUserHourlyLimit  int
	GeminiUserDailyLimit   int
	GeminiGlobalDailyLimit int
	UploadUserHourlyCount  int
	UploadUserDailyBytes   int64
	MaxAttachmentsBytes    int64
	FXUserPerMinLimit      int
	FXGlobalPerMinLimit    int
}

// DefaultQuotaConfig returns production-safe defaults for household use.
func DefaultQuotaConfig() QuotaConfig {
	return QuotaConfig{
		GeminiUserHourlyLimit:  DefaultGeminiUserHourlyLimit,
		GeminiUserDailyLimit:   DefaultGeminiUserDailyLimit,
		GeminiGlobalDailyLimit: DefaultGeminiGlobalDailyLimit,
		UploadUserHourlyCount:  DefaultUploadUserHourlyCount,
		UploadUserDailyBytes:   DefaultUploadUserDailyBytes,
		MaxAttachmentsBytes:    DefaultMaxAttachmentsBytes,
		FXUserPerMinLimit:      DefaultFXUserPerMinLimit,
		FXGlobalPerMinLimit:    DefaultFXGlobalPerMinLimit,
	}
}

type receiptRateLimiter struct {
	mu            sync.Mutex
	limit         int
	window        time.Duration
	nowFn         func() time.Time
	maxKeys       int
	pruneEvery    int
	opsSincePrune int
	lastPrune     time.Time
	hits          map[string][]time.Time
}

func newReceiptRateLimiter(limit int, window time.Duration) *receiptRateLimiter {
	return &receiptRateLimiter{
		limit:      limit,
		window:     window,
		nowFn:      time.Now,
		maxKeys:    defaultLimiterMaxKeys,
		pruneEvery: defaultLimiterPruneEvery,
		hits:       make(map[string][]time.Time),
	}
}

func (l *receiptRateLimiter) pruneLocked(now time.Time, cutoff time.Time) {
	for k, times := range l.hits {
		kept := pruneOldTimes(times, cutoff)
		if len(kept) == 0 {
			delete(l.hits, k)
		} else {
			l.hits[k] = kept
		}
	}
	l.opsSincePrune = 0
	l.lastPrune = now
}

func (l *receiptRateLimiter) allow(userID string) (ok bool, retryAfterSec int) {
	if l == nil || l.limit <= 0 {
		return true, 0
	}
	now := l.nowFn()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.hits == nil {
		l.hits = make(map[string][]time.Time)
	}
	l.opsSincePrune++

	pruned := false
	needsPrune := (l.pruneEvery > 0 && l.opsSincePrune >= l.pruneEvery) ||
		l.lastPrune.IsZero() || now.Sub(l.lastPrune) >= l.window
	if needsPrune {
		l.pruneLocked(now, cutoff)
		pruned = true
	}

	existing, exists := l.hits[userID]
	if !exists && l.maxKeys > 0 && len(l.hits) >= l.maxKeys {
		// Re-prune expired entries once before failing closed against unbounded key floods.
		if !pruned {
			l.pruneLocked(now, cutoff)
		}
		if len(l.hits) >= l.maxKeys {
			return false, retryAfterSeconds(l.window)
		}
	}

	recent := pruneOldTimes(existing, cutoff)
	if len(recent) >= l.limit {
		wait := l.window - now.Sub(recent[0])
		l.hits[userID] = recent
		return false, retryAfterSeconds(wait)
	}
	l.hits[userID] = append(recent, now)
	return true, 0
}

func (l *receiptRateLimiter) keyCount() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.hits)
}

func pruneOldTimes(times []time.Time, cutoff time.Time) []time.Time {
	kept := times[:0]
	for _, ts := range times {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	// Release references/zero tail slots for deterministic memory hygiene.
	clear(times[len(kept):])
	return kept
}

func retryAfterSeconds(wait time.Duration) int {
	if wait <= 0 {
		return 1
	}
	sec := int(wait.Seconds()) + 1
	if sec < 1 {
		return 1
	}
	return sec
}

// geminiQuota enforces per-user hourly, per-user daily, and global daily caps atomically
// under a single mutex so a denial on one tier never consumes slots in the other tiers.
type geminiQuota struct {
	mu             sync.Mutex
	userHourlyLim  int
	userDailyLim   int
	globalDailyLim int
	nowFn          func() time.Time
	maxKeys        int
	pruneEvery     int
	opsSincePrune  int
	lastPrune      time.Time
	userHourly     map[string][]time.Time
	userDaily      map[string][]time.Time
	globalDaily    []time.Time
}

func newGeminiQuota(userHourlyLim, userDailyLim, globalDailyLim int) *geminiQuota {
	return &geminiQuota{
		userHourlyLim:  userHourlyLim,
		userDailyLim:   userDailyLim,
		globalDailyLim: globalDailyLim,
		nowFn:          time.Now,
		maxKeys:        defaultLimiterMaxKeys,
		pruneEvery:     defaultLimiterPruneEvery,
		userHourly:     make(map[string][]time.Time),
		userDaily:      make(map[string][]time.Time),
	}
}

func (q *geminiQuota) pruneLocked(now time.Time) {
	hourCutoff := now.Add(-hourlyQuotaWindow)
	dayCutoff := now.Add(-dailyQuotaWindow)
	for k, times := range q.userHourly {
		kept := pruneOldTimes(times, hourCutoff)
		if len(kept) == 0 {
			delete(q.userHourly, k)
		} else {
			q.userHourly[k] = kept
		}
	}
	for k, times := range q.userDaily {
		kept := pruneOldTimes(times, dayCutoff)
		if len(kept) == 0 {
			delete(q.userDaily, k)
		} else {
			q.userDaily[k] = kept
		}
	}
	q.globalDaily = pruneOldTimes(q.globalDaily, dayCutoff)
	q.opsSincePrune = 0
	q.lastPrune = now
}

func (q *geminiQuota) allow(userID, feature, mode string) (ok bool, reason string, retryAfterSec int) {
	if q == nil {
		return true, "", 0
	}
	if q.userHourlyLim <= 0 && q.userDailyLim <= 0 && q.globalDailyLim <= 0 {
		return true, "", 0
	}
	now := q.nowFn()
	hourCutoff := now.Add(-hourlyQuotaWindow)
	dayCutoff := now.Add(-dailyQuotaWindow)

	q.mu.Lock()
	defer q.mu.Unlock()

	if q.userHourly == nil {
		q.userHourly = make(map[string][]time.Time)
	}
	if q.userDaily == nil {
		q.userDaily = make(map[string][]time.Time)
	}
	q.opsSincePrune++
	pruned := false
	if (q.pruneEvery > 0 && q.opsSincePrune >= q.pruneEvery) ||
		q.lastPrune.IsZero() || now.Sub(q.lastPrune) >= hourlyQuotaWindow {
		q.pruneLocked(now)
		pruned = true
	}

	uh := pruneOldTimes(q.userHourly[userID], hourCutoff)
	ud := pruneOldTimes(q.userDaily[userID], dayCutoff)
	gd := pruneOldTimes(q.globalDaily, dayCutoff)

	// Persist pruned slices back immediately (deleting empty maps to reclaim memory).
	if len(uh) == 0 {
		delete(q.userHourly, userID)
	} else {
		q.userHourly[userID] = uh
	}
	if len(ud) == 0 {
		delete(q.userDaily, userID)
	} else {
		q.userDaily[userID] = ud
	}
	q.globalDaily = gd

	if q.maxKeys > 0 {
		_, inHourly := q.userHourly[userID]
		_, inDaily := q.userDaily[userID]
		hourlyFull := q.userHourlyLim > 0 && !inHourly && len(q.userHourly) >= q.maxKeys
		dailyFull := q.userDailyLim > 0 && !inDaily && len(q.userDaily) >= q.maxKeys
		if hourlyFull || dailyFull {
			if !pruned {
				q.pruneLocked(now)
				hourlyFull = q.userHourlyLim > 0 && !inHourly && len(q.userHourly) >= q.maxKeys
				dailyFull = q.userDailyLim > 0 && !inDaily && len(q.userDaily) >= q.maxKeys
			}
			if hourlyFull || dailyFull {
				log.Printf("gemini quota denied: feature=%s mode=%s reason=key_capacity", feature, mode)
				return false, "key_capacity", retryAfterSeconds(hourlyQuotaWindow)
			}
		}
	}

	// Check all three limits before mutating any counter.
	if q.userHourlyLim > 0 && len(uh) >= q.userHourlyLim {
		retry := retryAfterSeconds(hourlyQuotaWindow - now.Sub(uh[0]))
		log.Printf("gemini quota denied: feature=%s mode=%s reason=user_hourly count=%d limit=%d", feature, mode, len(uh), q.userHourlyLim)
		return false, "user_hourly", retry
	}
	if q.userDailyLim > 0 && len(ud) >= q.userDailyLim {
		retry := retryAfterSeconds(dailyQuotaWindow - now.Sub(ud[0]))
		log.Printf("gemini quota denied: feature=%s mode=%s reason=user_daily count=%d limit=%d", feature, mode, len(ud), q.userDailyLim)
		return false, "user_daily", retry
	}
	if q.globalDailyLim > 0 && len(gd) >= q.globalDailyLim {
		retry := retryAfterSeconds(dailyQuotaWindow - now.Sub(gd[0]))
		log.Printf("gemini quota denied: feature=%s mode=%s reason=global_daily count=%d limit=%d", feature, mode, len(gd), q.globalDailyLim)
		return false, "global_daily", retry
	}

	if q.userHourlyLim > 0 {
		q.userHourly[userID] = append(uh, now)
	}
	if q.userDailyLim > 0 {
		q.userDaily[userID] = append(ud, now)
	}
	if q.globalDailyLim > 0 {
		q.globalDaily = append(gd, now)
	}

	log.Printf(
		"gemini usage: feature=%s mode=%s user_hour=%d/%d user_day=%d/%d global_day=%d/%d",
		feature,
		mode,
		len(q.userHourly[userID]),
		q.userHourlyLim,
		len(q.userDaily[userID]),
		q.userDailyLim,
		len(q.globalDaily),
		q.globalDailyLim,
	)
	return true, "", 0
}

type uploadByteEvent struct {
	at    time.Time
	bytes int64
}

func pruneOldByteEvents(events []uploadByteEvent, cutoff time.Time) ([]uploadByteEvent, int64) {
	kept := events[:0]
	var total int64
	for _, ev := range events {
		if ev.at.After(cutoff) {
			kept = append(kept, ev)
			total += ev.bytes
		}
	}
	clear(events[len(kept):])
	return kept, total
}

// uploadQuota tracks sustained per-user hourly upload counts and daily uploaded bytes.
type uploadQuota struct {
	mu             sync.Mutex
	hourlyCountLim int
	dailyBytesLim  int64
	nowFn          func() time.Time
	maxKeys        int
	pruneEvery     int
	opsSincePrune  int
	lastPrune      time.Time
	hourlyCounts   map[string][]time.Time
	dailyBytes     map[string][]uploadByteEvent
}

func newUploadQuota(hourlyCountLim int, dailyBytesLim int64) *uploadQuota {
	return &uploadQuota{
		hourlyCountLim: hourlyCountLim,
		dailyBytesLim:  dailyBytesLim,
		nowFn:          time.Now,
		maxKeys:        defaultLimiterMaxKeys,
		pruneEvery:     defaultLimiterPruneEvery,
		hourlyCounts:   make(map[string][]time.Time),
		dailyBytes:     make(map[string][]uploadByteEvent),
	}
}

func (u *uploadQuota) pruneLocked(now time.Time) {
	hourCutoff := now.Add(-hourlyQuotaWindow)
	dayCutoff := now.Add(-dailyQuotaWindow)
	for k, times := range u.hourlyCounts {
		kept := pruneOldTimes(times, hourCutoff)
		if len(kept) == 0 {
			delete(u.hourlyCounts, k)
		} else {
			u.hourlyCounts[k] = kept
		}
	}
	for k, events := range u.dailyBytes {
		kept, _ := pruneOldByteEvents(events, dayCutoff)
		if len(kept) == 0 {
			delete(u.dailyBytes, k)
		} else {
			u.dailyBytes[k] = kept
		}
	}
	u.opsSincePrune = 0
	u.lastPrune = now
}

func (u *uploadQuota) evaluate(userID string, sizeBytes int64, record bool) (ok bool, reason string, retryAfterSec int) {
	if u == nil {
		return true, "", 0
	}
	if u.hourlyCountLim <= 0 && u.dailyBytesLim <= 0 {
		return true, "", 0
	}
	if sizeBytes < 0 {
		sizeBytes = 0
	}
	now := u.nowFn()
	hourCutoff := now.Add(-hourlyQuotaWindow)
	dayCutoff := now.Add(-dailyQuotaWindow)

	u.mu.Lock()
	defer u.mu.Unlock()

	if u.hourlyCounts == nil {
		u.hourlyCounts = make(map[string][]time.Time)
	}
	if u.dailyBytes == nil {
		u.dailyBytes = make(map[string][]uploadByteEvent)
	}
	u.opsSincePrune++
	pruned := false
	if (u.pruneEvery > 0 && u.opsSincePrune >= u.pruneEvery) ||
		u.lastPrune.IsZero() || now.Sub(u.lastPrune) >= hourlyQuotaWindow {
		u.pruneLocked(now)
		pruned = true
	}

	hc := pruneOldTimes(u.hourlyCounts[userID], hourCutoff)
	dbEvents, usedBytes := pruneOldByteEvents(u.dailyBytes[userID], dayCutoff)
	if len(hc) == 0 {
		delete(u.hourlyCounts, userID)
	} else {
		u.hourlyCounts[userID] = hc
	}
	if len(dbEvents) == 0 {
		delete(u.dailyBytes, userID)
	} else {
		u.dailyBytes[userID] = dbEvents
	}

	if u.maxKeys > 0 {
		_, inHourly := u.hourlyCounts[userID]
		_, inDaily := u.dailyBytes[userID]
		hourlyFull := u.hourlyCountLim > 0 && !inHourly && len(u.hourlyCounts) >= u.maxKeys
		dailyFull := u.dailyBytesLim > 0 && !inDaily && len(u.dailyBytes) >= u.maxKeys
		if hourlyFull || dailyFull {
			if !pruned {
				u.pruneLocked(now)
				hourlyFull = u.hourlyCountLim > 0 && !inHourly && len(u.hourlyCounts) >= u.maxKeys
				dailyFull = u.dailyBytesLim > 0 && !inDaily && len(u.dailyBytes) >= u.maxKeys
			}
			if hourlyFull || dailyFull {
				return false, "key_capacity", retryAfterSeconds(hourlyQuotaWindow)
			}
		}
	}

	if u.hourlyCountLim > 0 && len(hc) >= u.hourlyCountLim {
		return false, "hourly_count", retryAfterSeconds(hourlyQuotaWindow - now.Sub(hc[0]))
	}
	if u.dailyBytesLim > 0 && (usedBytes >= u.dailyBytesLim || sizeBytes > u.dailyBytesLim-usedBytes) {
		retry := retryAfterSeconds(dailyQuotaWindow)
		if len(dbEvents) > 0 {
			retry = retryAfterSeconds(dailyQuotaWindow - now.Sub(dbEvents[0].at))
		}
		return false, "daily_bytes", retry
	}

	if record {
		if u.hourlyCountLim > 0 {
			u.hourlyCounts[userID] = append(hc, now)
		}
		if u.dailyBytesLim > 0 {
			u.dailyBytes[userID] = append(dbEvents, uploadByteEvent{at: now, bytes: sizeBytes})
		}
	}
	return true, "", 0
}

func (u *uploadQuota) check(userID string, sizeBytes int64) (ok bool, reason string, retryAfterSec int) {
	return u.evaluate(userID, sizeBytes, false)
}

func (u *uploadQuota) allow(userID string, sizeBytes int64) (ok bool, reason string, retryAfterSec int) {
	return u.evaluate(userID, sizeBytes, true)
}

type storageUsageReporter interface {
	UsageBytes() (int64, error)
}

// checkAttachmentStorageCap enforces MAX_ATTACHMENTS_BYTES when the underlying storage
// adapter reports cumulative disk usage (e.g. *storage.LocalStorage).
func (s *server) checkAttachmentStorageCap(additionalBytes int64) (status int, msg string) {
	if s.maxAttachmentsBytes <= 0 || s.deps.Storage == nil {
		return 0, ""
	}
	reporter, ok := s.deps.Storage.(storageUsageReporter)
	if !ok {
		return 0, ""
	}
	used, err := reporter.UsageBytes()
	if err != nil {
		log.Printf("check attachment storage usage failed: %s", truncateForLog(err.Error()))
		return 500, "failed to verify attachment storage budget"
	}
	if additionalBytes < 0 {
		additionalBytes = 0
	}
	if used >= s.maxAttachmentsBytes || additionalBytes > s.maxAttachmentsBytes-used {
		log.Printf("attachment storage cap exceeded: used=%d add=%d max=%d", used, additionalBytes, s.maxAttachmentsBytes)
		return 507, "attachment storage quota exceeded; please contact an administrator"
	}
	return 0, ""
}

type geminiQuotaExceededError struct {
	reason        string
	retryAfterSec int
}

func (e *geminiQuotaExceededError) Error() string {
	return geminiQuotaMessage(e.reason)
}

func geminiQuotaMessage(reason string) string {
	switch reason {
	case "user_hourly":
		return "hourly AI scan quota exceeded; please try again later"
	case "user_daily":
		return "daily AI scan quota exceeded; please try again tomorrow"
	case "global_daily":
		return "daily AI scan limit reached across the server; please try again tomorrow"
	default:
		return "AI scan quota exceeded; please try again later"
	}
}

func uploadQuotaMessage(reason string) string {
	switch reason {
	case "daily_bytes":
		return "daily upload byte quota exceeded; please try again later"
	default:
		return "hourly upload quota exceeded; please try again later"
	}
}

type modeAwarePDFExtractor interface {
	Mode() string
}

// quotaPDFExtractor wraps a statement.PDFExtractor so Gemini quotas are charged only
// when statement.ParsePDF actually falls back to remote/mock AI extraction.
type quotaPDFExtractor struct {
	inner  statement.PDFExtractor
	quota  *geminiQuota
	userID string
}

func (e *quotaPDFExtractor) Extract(ctx context.Context, req statement.PDFExtractRequest) (statement.ParseResult, error) {
	if err := ctx.Err(); err != nil {
		return statement.ParseResult{}, err
	}
	mode := statement.ModeMockPDF
	if ma, ok := e.inner.(modeAwarePDFExtractor); ok && ma.Mode() != "" {
		mode = ma.Mode()
	}
	if allowed, reason, retrySec := e.quota.allow(e.userID, "pdf_import", mode); !allowed {
		return statement.ParseResult{}, &geminiQuotaExceededError{
			reason:        reason,
			retryAfterSec: retrySec,
		}
	}
	return e.inner.Extract(ctx, req)
}
