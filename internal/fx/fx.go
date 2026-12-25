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

	maxResponseBytes = 64 << 10
	dateISOLayout    = "2006-01-02"
)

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

// Service resolves and caches historical FX rates in SQLite using Frankfurter v2.
type Service struct {
	queries *sqlc.Queries
	baseURL string
	client  *http.Client
	now     func() time.Time

	mu       sync.Mutex
	inflight map[string]*inflightCall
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
		now:      time.Now,
		inflight: make(map[string]*inflightCall),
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
		return Rate{
			Base:          cached.BaseCurrency,
			Quote:         cached.QuoteCurrency,
			RequestedDate: cached.RateDate,
			EffectiveDate: cached.EffectiveDate,
			RateText:      cached.RateText,
			Source:        cached.Source,
		}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Rate{}, fmt.Errorf("lookup cached fx rate %s/%s on %s: %w", baseCode, quoteCode, reqDate, err)
	}

	if err := ctx.Err(); err != nil {
		return Rate{}, err
	}

	key := baseCode + "|" + quoteCode + "|" + reqDate
	s.mu.Lock()
	if s.inflight == nil {
		s.inflight = make(map[string]*inflightCall)
	}
	call, exists := s.inflight[key]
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
			call.rate, call.err = s.fetchAndCache(fetchCtx, baseCode, quoteCode, reqDate)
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

func (s *Service) fetchAndCache(ctx context.Context, baseCode, quoteCode, reqDate string) (Rate, error) {
	rate, err := s.fetchFrankfurterV2(ctx, baseCode, quoteCode, reqDate)
	if err != nil {
		return Rate{}, err
	}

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
