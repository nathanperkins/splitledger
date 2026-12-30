package fx

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

const (
	// DefaultBaseURL is the public Frankfurter v2 API endpoint.
	DefaultBaseURL = "https://api.frankfurter.dev"
	// DefaultHTTPTimeout bounds outbound FX lookups.
	DefaultHTTPTimeout = 10 * time.Second

	SourceFrankfurterV2 = "frankfurter_v2"
	SourceManual        = "manual"
	SourceIdentity      = "identity"

	maxResponseBytes      = 64 << 10
	dateISOLayout         = "2006-01-02"
	DefaultErrorCacheTTL  = 30 * time.Second
	maxNegativeCacheItems = 256
)

// ErrRateLimited is returned when an uncached outbound FX lookup exceeds configured limits.
var ErrRateLimited = errors.New("fx rate limit exceeded")

// RateLimitError wraps ErrRateLimited with a Retry-After hint in seconds.
type RateLimitError struct {
	RetryAfterSec int
	Message       string
}

func (e *RateLimitError) Error() string {
	if e == nil || e.Message == "" {
		return ErrRateLimited.Error()
	}
	return e.Message
}

func (e *RateLimitError) Unwrap() error {
	return ErrRateLimited
}

// Rate represents a resolved historical FX conversion rate where 1 Base = RateText Quote.
type Rate struct {
	Base          string
	Quote         string
	RequestedDate string
	EffectiveDate string
	RateText      string
	Source        string
}

type inflightCall struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	rate    Rate
	err     error
}

type cachedFXError struct {
	err       error
	expiresAt time.Time
}

type outboundWindowLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	hits   []time.Time
}

func (l *outboundWindowLimiter) allow(now time.Time) (bool, int) {
	if l == nil || l.limit <= 0 {
		return true, 0
	}
	cutoff := now.Add(-l.window)
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.hits[:0]
	for _, ts := range l.hits {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	clear(l.hits[len(kept):])
	l.hits = kept
	if len(l.hits) >= l.limit {
		wait := l.window - now.Sub(l.hits[0])
		sec := int(wait.Seconds()) + 1
		if sec < 1 {
			sec = 1
		}
		return false, sec
	}
	l.hits = append(l.hits, now)
	return true, 0
}

// Service resolves and caches historical FX rates in SQLite using Frankfurter v2.
type Service struct {
	queries     *sqlc.Queries
	baseURL     string
	client      *http.Client
	now         func() time.Time
	errCacheTTL time.Duration
	outboundLim *outboundWindowLimiter

	mu       sync.Mutex
	inflight map[string]*inflightCall
	errCache map[string]cachedFXError
}

// Option configures a Service.
type Option func(*Service)

// WithBaseURL overrides the Frankfurter API base URL.
func WithBaseURL(baseURL string) Option {
	return func(s *Service) {
		s.baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	}
}

// WithHTTPClient overrides the HTTP client used for outbound rate fetches.
func WithHTTPClient(client *http.Client) Option {
	return func(s *Service) {
		if client != nil {
			s.client = client
		}
	}
}

// WithNow overrides the clock used for cache-eligibility and fetched_at timestamps.
func WithNow(now func() time.Time) Option {
	return func(s *Service) {
		if now != nil {
			s.now = now
		}
	}
}

// WithErrorCacheTTL overrides the in-memory negative cache TTL for transient upstream FX errors.
// A non-positive TTL disables negative error caching.
func WithErrorCacheTTL(ttl time.Duration) Option {
	return func(s *Service) {
		s.errCacheTTL = ttl
	}
}

// WithOutboundLimiter limits uncached outbound HTTP fetches to the FX provider.
// Cache hits, same-currency lookups, and coalesced singleflight waiters never consume quota.
// A non-positive limit disables the outbound limiter.
func WithOutboundLimiter(limit int, window time.Duration) Option {
	return func(s *Service) {
		if limit > 0 && window > 0 {
			s.outboundLim = &outboundWindowLimiter{
				limit:  limit,
				window: window,
			}
		} else {
			s.outboundLim = nil
		}
	}
}

// NewService constructs a Service backed by the fx_rates cache table.
func NewService(queries *sqlc.Queries, opts ...Option) *Service {
	s := &Service{
		queries: queries,
		baseURL: DefaultBaseURL,
		client: &http.Client{
			Timeout: DefaultHTTPTimeout,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		now:         time.Now,
		errCacheTTL: DefaultErrorCacheTTL,
		inflight:    make(map[string]*inflightCall),
		errCache:    make(map[string]cachedFXError),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// ValidateManualRate validates a user-supplied exchange rate as a strict positive decimal.
func ValidateManualRate(rateText string) (string, error) {
	return ledger.ValidatePositiveDecimalRate(rateText)
}

func validateBaseURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", errors.New("fx base URL must not be empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid fx base URL %q: %w", raw, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("invalid fx base URL %q: scheme must be http or https", raw)
	}
	if u.Host == "" {
		return "", fmt.Errorf("invalid fx base URL %q: host must not be empty", raw)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("invalid fx base URL %q: query and fragment are not allowed", raw)
	}
	return trimmed, nil
}

func validateDateISO(dateISO string) (string, error) {
	trimmed := strings.TrimSpace(dateISO)
	if len(trimmed) != len(dateISOLayout) {
		return "", fmt.Errorf("invalid date %q: expected YYYY-MM-DD", dateISO)
	}
	parsed, err := time.Parse(dateISOLayout, trimmed)
	if err != nil || parsed.Format(dateISOLayout) != trimmed {
		return "", fmt.Errorf("invalid date %q: expected valid YYYY-MM-DD calendar date", dateISO)
	}
	return trimmed, nil
}

func (s *Service) fetchTimeout() time.Duration {
	if s.client != nil && s.client.Timeout > 0 {
		return s.client.Timeout
	}
	return DefaultHTTPTimeout
}

// GetRate returns the historical FX rate for 1 base -> quote on dateISO (YYYY-MM-DD).
// Same-currency requests return an identity rate without touching SQLite or HTTP.
// Cross-currency lookups read from fx_rates first and fall back to Frankfurter v2,
// deduplicating concurrent cache misses for the same (base, quote, date).
func (s *Service) GetRate(ctx context.Context, base, quote, dateISO string) (Rate, error) {
	return s.GetRateWithGate(ctx, base, quote, dateISO, nil)
}

// GetRateWithGate behaves like GetRate, invoking beforeFetch only when an uncached
// outbound HTTP request is about to be initiated (after DB cache, negative error cache,
// and singleflight coalescing checks). Cache hits and coalesced waiters never call
// beforeFetch or consume the global outbound limiter.
func (s *Service) GetRateWithGate(ctx context.Context, base, quote, dateISO string, beforeFetch func() error) (Rate, error) {
	return s.getRate(ctx, base, quote, dateISO, beforeFetch, true)
}

// GetRateReadOnly behaves like GetRateWithGate except that it never writes fetched
// rates to the SQLite fx_rates cache table (used by read-only dry-run previews).
func (s *Service) GetRateReadOnly(ctx context.Context, base, quote, dateISO string, beforeFetch func() error) (Rate, error) {
	return s.getRate(ctx, base, quote, dateISO, beforeFetch, false)
}

func (s *Service) getRate(ctx context.Context, base, quote, dateISO string, beforeFetch func() error, persist bool) (Rate, error) {
	if s == nil {
		return Rate{}, errors.New("fx service is nil")
	}
	baseCode, err := ledger.ValidateSupportedCurrency(base)
	if err != nil {
		return Rate{}, fmt.Errorf("base currency: %w", err)
	}
	quoteCode, err := ledger.ValidateSupportedCurrency(quote)
	if err != nil {
		return Rate{}, fmt.Errorf("quote currency: %w", err)
	}
	reqDate, err := validateDateISO(dateISO)
	if err != nil {
		return Rate{}, err
	}

	if baseCode == quoteCode {
		return Rate{
			Base:          baseCode,
			Quote:         quoteCode,
			RequestedDate: reqDate,
			EffectiveDate: reqDate,
			RateText:      "1",
			Source:        SourceIdentity,
		}, nil
	}

	if s.queries == nil {
		return Rate{}, errors.New("fx service queries must not be nil")
	}

	cached, err := s.queries.GetFXRate(ctx, sqlc.GetFXRateParams{
		BaseCurrency:  baseCode,
		QuoteCurrency: quoteCode,
		RateDate:      reqDate,
	})
	if err == nil {
		return rateFromCachedRow(cached), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Rate{}, fmt.Errorf("lookup cached fx rate %s/%s on %s: %w", baseCode, quoteCode, reqDate, err)
	}

	if err := ctx.Err(); err != nil {
		return Rate{}, err
	}

	key := baseCode + "|" + quoteCode + "|" + reqDate
	now := s.now()
	s.mu.Lock()
	if s.inflight == nil {
		s.inflight = make(map[string]*inflightCall)
	}
	if s.errCacheTTL > 0 && len(s.errCache) > 0 {
		if entry, ok := s.errCache[key]; ok {
			if now.Before(entry.expiresAt) {
				s.mu.Unlock()
				return Rate{}, entry.err
			}
			delete(s.errCache, key)
		}
	}
	if !persist {
		// Never coalesce read-only lookups with s.inflight so a preview call cannot
		// suppress caching for a concurrent write caller, and never call UpsertFXRate.
		s.mu.Unlock()
		if beforeFetch != nil {
			if gateErr := beforeFetch(); gateErr != nil {
				return Rate{}, gateErr
			}
		}
		if ok, retrySec := s.outboundLim.allow(s.now()); !ok {
			return Rate{}, &RateLimitError{
				RetryAfterSec: retrySec,
				Message:       fmt.Sprintf("FX provider rate limit exceeded (retry in %ds)", retrySec),
			}
		}
		fetchCtx, cancel := context.WithTimeout(ctx, s.fetchTimeout())
		defer cancel()
		rate, fetchErr := s.fetchFrankfurterV2(fetchCtx, baseCode, quoteCode, reqDate)
		if fetchErr != nil {
			if ctx.Err() == nil {
				s.storeCachedError(key, fetchErr)
			}
			return Rate{}, fetchErr
		}
		s.clearCachedError(key)
		return rate, nil
	}
	// Note: s.mu is intentionally released before invoking beforeFetch so caller-supplied
	// limiters never run under the FX service lock (avoiding lock-ordering inversions).
	// If another caller inserts into inflight concurrently, the re-check below coalesces
	// cleanly onto the existing flight (worst case: one extra per-user token check).
	call, exists := s.inflight[key]
	if !exists {
		if beforeFetch != nil {
			s.mu.Unlock()
			if gateErr := beforeFetch(); gateErr != nil {
				return Rate{}, gateErr
			}
			s.mu.Lock()
			if s.inflight == nil {
				s.inflight = make(map[string]*inflightCall)
			}
			if s.errCacheTTL > 0 && len(s.errCache) > 0 {
				if entry, ok := s.errCache[key]; ok {
					if s.now().Before(entry.expiresAt) {
						s.mu.Unlock()
						return Rate{}, entry.err
					}
					delete(s.errCache, key)
				}
			}
			call, exists = s.inflight[key]
		}
	}
	if !exists {
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.fetchTimeout())
		call = &inflightCall{
			done:    make(chan struct{}),
			cancel:  cancel,
			waiters: 1,
		}
		s.inflight[key] = call
		s.mu.Unlock()

		go func() {
			defer func() {
				cancel()
				s.mu.Lock()
				if s.inflight[key] == call {
					delete(s.inflight, key)
				}
				s.mu.Unlock()
				close(call.done)
			}()
			call.rate, call.err = s.fetchAndCache(fetchCtx, baseCode, quoteCode, reqDate, key)
		}()
	} else {
		call.waiters++
		s.mu.Unlock()
	}

	select {
	case <-call.done:
		return call.rate, call.err
	case <-ctx.Done():
		s.mu.Lock()
		call.waiters--
		if call.waiters == 0 {
			if s.inflight[key] == call {
				delete(s.inflight, key)
			}
			call.cancel()
		}
		s.mu.Unlock()
		return Rate{}, ctx.Err()
	}
}

func (s *Service) storeCachedError(key string, err error) {
	if s.errCacheTTL <= 0 || err == nil || errors.Is(err, context.Canceled) {
		return
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.errCache == nil {
		s.errCache = make(map[string]cachedFXError)
	}
	if len(s.errCache) >= maxNegativeCacheItems {
		for k, entry := range s.errCache {
			if !now.Before(entry.expiresAt) {
				delete(s.errCache, k)
			}
		}
		if len(s.errCache) >= maxNegativeCacheItems {
			// Still full of active negative entries: skip inserting to keep memory strictly bounded.
			return
		}
	}
	s.errCache[key] = cachedFXError{
		err:       err,
		expiresAt: now.Add(s.errCacheTTL),
	}
}

func (s *Service) clearCachedError(key string) {
	s.mu.Lock()
	if len(s.errCache) > 0 {
		delete(s.errCache, key)
	}
	s.mu.Unlock()
}

func rateFromCachedRow(cached sqlc.FxRate) Rate {
	return Rate{
		Base:          cached.BaseCurrency,
		Quote:         cached.QuoteCurrency,
		RequestedDate: cached.RateDate,
		EffectiveDate: cached.EffectiveDate,
		RateText:      cached.RateText,
		Source:        cached.Source,
	}
}

func (s *Service) fetchAndCache(ctx context.Context, baseCode, quoteCode, reqDate, cacheKey string) (Rate, error) {
	// Re-check SQLite inside the singleflight leader so a caller that missed the initial
	// cache lookup just before another flight completed and cleared s.inflight does not
	// issue a redundant upstream HTTP request.
	cached, err := s.queries.GetFXRate(ctx, sqlc.GetFXRateParams{
		BaseCurrency:  baseCode,
		QuoteCurrency: quoteCode,
		RateDate:      reqDate,
	})
	if err == nil {
		s.clearCachedError(cacheKey)
		return rateFromCachedRow(cached), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Rate{}, fmt.Errorf("lookup cached fx rate %s/%s on %s: %w", baseCode, quoteCode, reqDate, err)
	}

	if ok, retrySec := s.outboundLim.allow(s.now()); !ok {
		return Rate{}, &RateLimitError{
			RetryAfterSec: retrySec,
			Message:       fmt.Sprintf("FX provider rate limit exceeded (retry in %ds)", retrySec),
		}
	}

	rate, err := s.fetchFrankfurterV2(ctx, baseCode, quoteCode, reqDate)
	if err != nil {
		s.storeCachedError(cacheKey, err)
		return Rate{}, err
	}
	s.clearCachedError(cacheKey)

	nowUTC := s.now().UTC()
	todayUTC := nowUTC.Format(dateISOLayout)
	// Skip caching future dates and same-day responses whose effective_date lags behind
	// today, so provisional rates are not frozen permanently. Past weekend/holiday dates
	// (with prior business-day effective_date <= reqDate) are safe to cache permanently.
	shouldCache := reqDate < todayUTC || (reqDate == todayUTC && rate.EffectiveDate == reqDate)
	if shouldCache {
		fetchedAt := nowUTC.Format(db.FixedWidthRFC3339Layout)
		if err := s.queries.UpsertFXRate(ctx, sqlc.UpsertFXRateParams{
			BaseCurrency:  rate.Base,
			QuoteCurrency: rate.Quote,
			RateDate:      rate.RequestedDate,
			EffectiveDate: rate.EffectiveDate,
			RateText:      rate.RateText,
			Source:        rate.Source,
			FetchedAt:     fetchedAt,
		}); err != nil {
			return Rate{}, fmt.Errorf("cache fx rate %s/%s on %s: %w", baseCode, quoteCode, reqDate, err)
		}
	}

	return rate, nil
}

type frankfurterV2RateResponse struct {
	Base  string      `json:"base"`
	Quote string      `json:"quote"`
	Date  string      `json:"date"`
	Rate  json.Number `json:"rate"`
}

func (s *Service) fetchFrankfurterV2(ctx context.Context, base, quote, reqDate string) (Rate, error) {
	baseURL, err := validateBaseURL(s.baseURL)
	if err != nil {
		return Rate{}, err
	}

	query := url.Values{}
	query.Set("date", reqDate)
	endpoint := fmt.Sprintf("%s/v2/rate/%s/%s?%s",
		baseURL,
		url.PathEscape(base),
		url.PathEscape(quote),
		query.Encode(),
	)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Rate{}, fmt.Errorf("build fx request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return Rate{}, fmt.Errorf("fetch fx rate %s/%s on %s: %w", base, quote, reqDate, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		msg := strings.TrimSpace(string(snippet))
		if msg != "" {
			return Rate{}, fmt.Errorf("fx provider returned HTTP %d: %q", resp.StatusCode, msg)
		}
		return Rate{}, fmt.Errorf("fx provider returned HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return Rate{}, fmt.Errorf("read fx response: %w", err)
	}
	if len(body) > maxResponseBytes {
		return Rate{}, fmt.Errorf("fx response exceeded %d bytes", maxResponseBytes)
	}

	var payload frankfurterV2RateResponse
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&payload); err != nil {
		return Rate{}, fmt.Errorf("decode fx response: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return Rate{}, errors.New("decode fx response: unexpected trailing data")
	}

	respBase := strings.ToUpper(strings.TrimSpace(payload.Base))
	respQuote := strings.ToUpper(strings.TrimSpace(payload.Quote))
	if respBase != base || respQuote != quote {
		return Rate{}, fmt.Errorf("fx response currency mismatch: got %q/%q, want %s/%s", payload.Base, payload.Quote, base, quote)
	}
	effectiveDate, err := validateDateISO(payload.Date)
	if err != nil {
		return Rate{}, fmt.Errorf("fx response date: %w", err)
	}
	if effectiveDate > reqDate {
		return Rate{}, fmt.Errorf("fx response effective date %q is after requested date %q", effectiveDate, reqDate)
	}
	// Strict fixed-point decimal parsing is intentional for USD/JPY so rates never
	// suffer silent float64 rounding or ambiguous scientific/fraction encodings.
	rateText, err := ledger.ValidatePositiveDecimalRate(payload.Rate.String())
	if err != nil {
		return Rate{}, fmt.Errorf("fx response rate: %w", err)
	}

	return Rate{
		Base:          base,
		Quote:         quote,
		RequestedDate: reqDate,
		EffectiveDate: effectiveDate,
		RateText:      rateText,
		Source:        SourceFrankfurterV2,
	}, nil
}
