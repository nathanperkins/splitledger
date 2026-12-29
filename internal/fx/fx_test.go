package fx_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
	"github.com/nathanperkins/splitledger/internal/testdb"
)

func openFXTestQueries(t *testing.T) *sqlc.Queries {
	t.Helper()
	return sqlc.New(testdb.Open(t))
}

func TestGetRateCacheMissThenHitAndExactPrecision(t *testing.T) {
	ctx := context.Background()
	q := openFXTestQueries(t)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/v2/rate/JPY/USD" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("date"); got != "2026-12-20" {
			t.Errorf("unexpected date query %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		// Weekend date resolves to prior Friday effective date; >17-digit decimal proves json.Number preservation.
		_, _ = w.Write([]byte(`{"date":"2026-12-18","base":"JPY","quote":"USD","rate":0.0064839201745678912345}`))
	}))
	defer srv.Close()

	fixedNow := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	svc := fx.NewService(q, fx.WithBaseURL(srv.URL+"/"), fx.WithNow(func() time.Time { return fixedNow }))

	got, err := svc.GetRate(ctx, " jpy ", "usd", "2026-12-20")
	if err != nil {
		t.Fatalf("first GetRate failed: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 HTTP request on cache miss, got %d", hits.Load())
	}
	if got.Base != "JPY" || got.Quote != "USD" || got.RequestedDate != "2026-12-20" ||
		got.EffectiveDate != "2026-12-18" || got.RateText != "0.0064839201745678912345" ||
		got.Source != fx.SourceFrankfurterV2 {
		t.Fatalf("unexpected rate: %+v", got)
	}

	row, err := q.GetFXRate(ctx, sqlc.GetFXRateParams{
		BaseCurrency:  "JPY",
		QuoteCurrency: "USD",
		RateDate:      "2026-12-20",
	})
	if err != nil {
		t.Fatalf("GetFXRate cache lookup failed: %v", err)
	}
	if row.EffectiveDate != "2026-12-18" || row.RateText != "0.0064839201745678912345" ||
		row.FetchedAt != fixedNow.Format(db.FixedWidthRFC3339Layout) {
		t.Fatalf("unexpected cached row: %+v", row)
	}

	got2, err := svc.GetRate(ctx, "JPY", "USD", "2026-12-20")
	if err != nil {
		t.Fatalf("second GetRate failed: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected cache hit to skip HTTP (hits=1), got %d", hits.Load())
	}
	if got2 != got {
		t.Fatalf("cached rate %+v != first rate %+v", got2, got)
	}
}

func TestGetRateCacheEligibilityForTodayAndFutureDates(t *testing.T) {
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	t.Run("same-day provisional rate not cached", func(t *testing.T) {
		q := openFXTestQueries(t)
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			_, _ = w.Write([]byte(`{"date":"2026-12-24","base":"JPY","quote":"USD","rate":0.0065}`))
		}))
		defer srv.Close()

		svc := fx.NewService(q, fx.WithBaseURL(srv.URL), fx.WithNow(func() time.Time { return fixedNow }))
		if _, err := svc.GetRate(ctx, "JPY", "USD", "2026-12-25"); err != nil {
			t.Fatalf("first GetRate failed: %v", err)
		}
		if _, err := svc.GetRate(ctx, "JPY", "USD", "2026-12-25"); err != nil {
			t.Fatalf("second GetRate failed: %v", err)
		}
		if hits.Load() != 2 {
			t.Fatalf("expected provisional same-day rate not to cache (hits=2), got %d", hits.Load())
		}
	})

	t.Run("same-day exact effective_date cached", func(t *testing.T) {
		q := openFXTestQueries(t)
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			_, _ = w.Write([]byte(`{"date":"2026-12-25","base":"JPY","quote":"USD","rate":0.0065}`))
		}))
		defer srv.Close()

		svc := fx.NewService(q, fx.WithBaseURL(srv.URL), fx.WithNow(func() time.Time { return fixedNow }))
		if _, err := svc.GetRate(ctx, "JPY", "USD", "2026-12-25"); err != nil {
			t.Fatalf("first GetRate failed: %v", err)
		}
		if _, err := svc.GetRate(ctx, "JPY", "USD", "2026-12-25"); err != nil {
			t.Fatalf("second GetRate failed: %v", err)
		}
		if hits.Load() != 1 {
			t.Fatalf("expected same-day exact rate to cache (hits=1), got %d", hits.Load())
		}
	})

	t.Run("future date not cached", func(t *testing.T) {
		q := openFXTestQueries(t)
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			_, _ = w.Write([]byte(`{"date":"2026-12-25","base":"JPY","quote":"USD","rate":0.0065}`))
		}))
		defer srv.Close()

		svc := fx.NewService(q, fx.WithBaseURL(srv.URL), fx.WithNow(func() time.Time { return fixedNow }))
		if _, err := svc.GetRate(ctx, "JPY", "USD", "2026-12-28"); err != nil {
			t.Fatalf("first GetRate failed: %v", err)
		}
		if _, err := svc.GetRate(ctx, "JPY", "USD", "2026-12-28"); err != nil {
			t.Fatalf("second GetRate failed: %v", err)
		}
		if hits.Load() != 2 {
			t.Fatalf("expected future date not to cache (hits=2), got %d", hits.Load())
		}
	})
}

func TestGetRateConcurrentDeduplication(t *testing.T) {
	ctx := context.Background()
	q := openFXTestQueries(t)

	var hits atomic.Int32
	started := make(chan struct{})
	var startedOnce sync.Once
	gate := make(chan struct{})
	var closeGateOnce sync.Once
	closeGate := func() { closeGateOnce.Do(func() { close(gate) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		startedOnce.Do(func() { close(started) })
		<-gate
		_, _ = w.Write([]byte(`{"date":"2026-12-18","base":"JPY","quote":"USD","rate":0.0065}`))
	}))
	defer srv.Close()

	fixedNow := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	svc := fx.NewService(q, fx.WithBaseURL(srv.URL), fx.WithNow(func() time.Time { return fixedNow }))

	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	rates := make([]fx.Rate, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rates[idx], errs[idx] = svc.GetRate(ctx, "JPY", "USD", "2026-12-20")
		}(i)
	}
	startTimer := time.NewTimer(5 * time.Second)
	defer startTimer.Stop()
	select {
	case <-started:
	case <-startTimer.C:
		closeGate()
		wg.Wait()
		t.Fatal("timed out waiting for first FX HTTP request to start")
	}
	pollCtx, pollCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer pollCancel()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for fx.InflightWaiters(svc, "JPY", "USD", "2026-12-20") < n {
		select {
		case <-pollCtx.Done():
			closeGate()
			wg.Wait()
			t.Fatalf("timed out waiting for %d coalesced waiters (got %d)", n, fx.InflightWaiters(svc, "JPY", "USD", "2026-12-20"))
		case <-ticker.C:
		}
	}
	closeGate()
	wg.Wait()

	if hits.Load() != 1 {
		t.Fatalf("expected singleflight dedupe to issue 1 HTTP request, got %d", hits.Load())
	}
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("goroutine %d failed: %v", i, errs[i])
		}
		if rates[i].RateText != "0.0065" {
			t.Fatalf("goroutine %d got rate %+v", i, rates[i])
		}
	}
}

func TestGetRateRechecksCacheAfterGate(t *testing.T) {
	ctx := context.Background()
	q := openFXTestQueries(t)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"date":"2026-12-18","base":"JPY","quote":"USD","rate":0.0099}`))
	}))
	defer srv.Close()

	fixedNow := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	svc := fx.NewService(q, fx.WithBaseURL(srv.URL), fx.WithNow(func() time.Time { return fixedNow }))

	got, err := svc.GetRateWithGate(ctx, "JPY", "USD", "2026-12-20", func() error {
		// Simulate another singleflight leader writing the rate to SQLite and clearing s.inflight
		// between this caller's initial cache miss and entering fetchAndCache.
		return q.UpsertFXRate(ctx, sqlc.UpsertFXRateParams{
			BaseCurrency:  "JPY",
			QuoteCurrency: "USD",
			RateDate:      "2026-12-20",
			EffectiveDate: "2026-12-18",
			RateText:      "0.0065",
			Source:        fx.SourceFrankfurterV2,
			FetchedAt:     fixedNow.Format(db.FixedWidthRFC3339Layout),
		})
	})
	if err != nil {
		t.Fatalf("GetRateWithGate failed: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected cache recheck to avoid upstream HTTP request, got %d hits", hits.Load())
	}
	if got.RateText != "0.0065" || got.EffectiveDate != "2026-12-18" || got.Source != fx.SourceFrankfurterV2 {
		t.Fatalf("unexpected cached rate: %+v", got)
	}
}

func TestGetRateRejectsRedirects(t *testing.T) {
	ctx := context.Background()
	q := openFXTestQueries(t)

	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = w.Write([]byte(`{"date":"2026-12-18","base":"JPY","quote":"USD","rate":0.0065}`))
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v2/rate/JPY/USD?date=2026-12-20", http.StatusFound)
	}))
	defer redirector.Close()

	svc := fx.NewService(q, fx.WithBaseURL(redirector.URL))
	if _, err := svc.GetRate(ctx, "JPY", "USD", "2026-12-20"); err == nil {
		t.Fatal("expected error when upstream responds with HTTP 302 redirect")
	}
	if targetHits.Load() != 0 {
		t.Fatalf("expected redirect target not to be requested (hits=0), got %d", targetHits.Load())
	}
}

func TestGetRateSameCurrencyBypassesDBAndHTTP(t *testing.T) {
	ctx := context.Background()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	svc := fx.NewService(nil, fx.WithBaseURL(srv.URL))
	got, err := svc.GetRate(ctx, "usd", " USD ", "2026-12-25")
	if err != nil {
		t.Fatalf("same-currency GetRate failed: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 HTTP hits, got %d", hits.Load())
	}
	if got.Base != "USD" || got.Quote != "USD" || got.RequestedDate != "2026-12-25" ||
		got.EffectiveDate != "2026-12-25" || got.RateText != "1" || got.Source != fx.SourceIdentity {
		t.Fatalf("unexpected identity rate: %+v", got)
	}
}

func TestGetRateValidationErrors(t *testing.T) {
	ctx := context.Background()
	q := openFXTestQueries(t)
	svc := fx.NewService(q, fx.WithBaseURL("http://127.0.0.1:0"))

	cases := []struct {
		name  string
		base  string
		quote string
		date  string
	}{
		{"unsupported base", "EUR", "USD", "2026-12-20"},
		{"unsupported quote", "USD", "GBP", "2026-12-20"},
		{"empty date", "JPY", "USD", ""},
		{"short date", "JPY", "USD", "2026-12-2"},
		{"non-calendar date", "JPY", "USD", "2026-02-30"},
		{"timestamp instead of date", "JPY", "USD", "2026-12-20T00:00:00Z"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := svc.GetRate(ctx, tc.base, tc.quote, tc.date); err == nil {
				t.Fatalf("expected error, got %+v", got)
			}
		})
	}

	for _, badURL := range []string{"", "ftp://example.com", "https://example.com?foo=bar", "https://example.com#frag"} {
		badSvc := fx.NewService(q, fx.WithBaseURL(badURL))
		if _, err := badSvc.GetRate(ctx, "JPY", "USD", "2026-12-20"); err == nil {
			t.Errorf("expected error for invalid base URL %q", badURL)
		}
	}
}

func TestGetRateProviderErrorResponses(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"non-200 status", http.StatusBadGateway, "upstream down"},
		{"malformed json", http.StatusOK, `{not json`},
		{"trailing garbage", http.StatusOK, `{"date":"2026-12-18","base":"JPY","quote":"USD","rate":0.0065} trailing`},
		{"base mismatch", http.StatusOK, `{"date":"2026-12-18","base":"EUR","quote":"USD","rate":0.0065}`},
		{"quote mismatch", http.StatusOK, `{"date":"2026-12-18","base":"JPY","quote":"EUR","rate":0.0065}`},
		{"invalid date", http.StatusOK, `{"date":"2026-13-01","base":"JPY","quote":"USD","rate":0.0065}`},
		{"effective date after requested date", http.StatusOK, `{"date":"2026-12-21","base":"JPY","quote":"USD","rate":0.0065}`},
		{"zero rate", http.StatusOK, `{"date":"2026-12-18","base":"JPY","quote":"USD","rate":0}`},
		{"negative rate", http.StatusOK, `{"date":"2026-12-18","base":"JPY","quote":"USD","rate":-0.0065}`},
		{"scientific notation rate", http.StatusOK, `{"date":"2026-12-18","base":"JPY","quote":"USD","rate":6.5e-3}`},
		{"oversized body", http.StatusOK, `{"date":"2026-12-18","base":"JPY","quote":"USD","rate":0.0065,"pad":"` + strings.Repeat("a", 70*1024) + `"}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := openFXTestQueries(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			svc := fx.NewService(q, fx.WithBaseURL(srv.URL))
			if got, err := svc.GetRate(ctx, "JPY", "USD", "2026-12-20"); err == nil {
				t.Fatalf("expected error for %s, got %+v", tc.name, got)
			}
		})
	}
}

func TestGetRateMidRequestContextCancellation(t *testing.T) {
	q := openFXTestQueries(t)
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	svc := fx.NewService(q, fx.WithBaseURL(srv.URL))
	errCh := make(chan error, 1)
	go func() {
		_, err := svc.GetRate(ctx, "JPY", "USD", "2026-12-20")
		errCh <- err
	}()

	<-started
	cancel()

	err := <-errCh
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestValidateManualRate(t *testing.T) {
	got, err := fx.ValidateManualRate(" 154.321 ")
	if err != nil || got != "154.321" {
		t.Fatalf("ValidateManualRate = (%q, %v), want (\"154.321\", nil)", got, err)
	}
	if _, err := fx.ValidateManualRate("0"); err == nil {
		t.Fatal("expected error for zero manual rate")
	}
}

func TestGetRateNegativeErrorCache(t *testing.T) {
	ctx := context.Background()
	q := openFXTestQueries(t)

	var hits atomic.Int32
	var shouldFail atomic.Bool
	shouldFail.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if shouldFail.Load() {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("upstream outage"))
			return
		}
		_, _ = w.Write([]byte(`{"date":"2026-12-18","base":"JPY","quote":"USD","rate":0.0065}`))
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	svc := fx.NewService(
		q,
		fx.WithBaseURL(srv.URL),
		fx.WithErrorCacheTTL(30*time.Second),
		fx.WithNow(func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		}),
	)

	var gateCalls atomic.Int32
	gate := func() error {
		gateCalls.Add(1)
		return nil
	}

	if _, err := svc.GetRateWithGate(ctx, "JPY", "USD", "2026-12-20", gate); err == nil {
		t.Fatal("expected first call to fail")
	}
	if _, err := svc.GetRateWithGate(ctx, "JPY", "USD", "2026-12-20", gate); err == nil {
		t.Fatal("expected second call to return cached error")
	}
	if hits.Load() != 1 {
		t.Fatalf("expected negative cache to suppress retry (hits=1), got %d", hits.Load())
	}
	if gateCalls.Load() != 1 {
		t.Fatalf("expected gate not to be charged on negative cache hit (calls=1), got %d", gateCalls.Load())
	}

	// Advance past TTL and recover.
	shouldFail.Store(false)
	mu.Lock()
	now = now.Add(31 * time.Second)
	mu.Unlock()

	got, err := svc.GetRateWithGate(ctx, "JPY", "USD", "2026-12-20", gate)
	if err != nil {
		t.Fatalf("expected recovery after negative cache TTL, got %v", err)
	}
	if got.RateText != "0.0065" || hits.Load() != 2 {
		t.Fatalf("unexpected recovery result %+v (hits=%d)", got, hits.Load())
	}
}

func TestGetRateOutboundLimiterSkipsCacheHits(t *testing.T) {
	ctx := context.Background()
	q := openFXTestQueries(t)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		reqDate := r.URL.Query().Get("date")
		_, _ = w.Write([]byte(`{"date":"` + reqDate + `","base":"JPY","quote":"USD","rate":0.0065}`))
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	svc := fx.NewService(
		q,
		fx.WithBaseURL(srv.URL),
		fx.WithNow(func() time.Time { return now }),
		fx.WithOutboundLimiter(1, time.Minute),
	)

	var gateCalls atomic.Int32
	gate := func() error {
		gateCalls.Add(1)
		return nil
	}

	// Same-currency identity bypasses limiter and gate.
	if _, err := svc.GetRateWithGate(ctx, "USD", "USD", "2026-12-20", gate); err != nil {
		t.Fatalf("identity call failed: %v", err)
	}
	if gateCalls.Load() != 0 {
		t.Fatalf("expected identity lookup not to invoke gate, got %d", gateCalls.Load())
	}

	// First uncached lookup succeeds and populates SQLite cache.
	if _, err := svc.GetRateWithGate(ctx, "JPY", "USD", "2026-12-18", gate); err != nil {
		t.Fatalf("first uncached call failed: %v", err)
	}
	// Cached lookup must STILL succeed even though outbound limiter is exhausted (1/min).
	if _, err := svc.GetRateWithGate(ctx, "JPY", "USD", "2026-12-18", gate); err != nil {
		t.Fatalf("cached call must not be rate limited: %v", err)
	}
	if gateCalls.Load() != 1 {
		t.Fatalf("expected gate invoked only once on cache miss, got %d", gateCalls.Load())
	}

	// Second distinct uncached date must fail with ErrRateLimited.
	_, err := svc.GetRateWithGate(ctx, "JPY", "USD", "2026-12-17", gate)
	if !errors.Is(err, fx.ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited, got %v", err)
	}
	var rlErr *fx.RateLimitError
	if !errors.As(err, &rlErr) || rlErr.RetryAfterSec < 1 {
		t.Fatalf("expected RateLimitError with RetryAfterSec >= 1, got %#v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected only 1 upstream HTTP call, got %d", hits.Load())
	}
}

func TestGetRateCanceledNotNegativeCachedAndCacheSaturation(t *testing.T) {
	t.Run("context canceled is not negatively cached", func(t *testing.T) {
		q := openFXTestQueries(t)
		var hits atomic.Int32
		started := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hits.Add(1) == 1 {
				close(started)
				<-r.Context().Done()
				return
			}
			_, _ = w.Write([]byte(`{"date":"2026-12-18","base":"JPY","quote":"USD","rate":0.0065}`))
		}))
		defer srv.Close()

		svc := fx.NewService(q, fx.WithBaseURL(srv.URL), fx.WithErrorCacheTTL(time.Minute))
		cancelCtx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			_, err := svc.GetRate(cancelCtx, "JPY", "USD", "2026-12-20")
			errCh <- err
		}()
		<-started
		cancel()
		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}

		// Follow-up request must hit upstream rather than returning a cached cancellation error.
		got, err := svc.GetRate(context.Background(), "JPY", "USD", "2026-12-20")
		if err != nil {
			t.Fatalf("follow-up request should succeed, got %v", err)
		}
		if got.RateText != "0.0065" || hits.Load() != 2 {
			t.Fatalf("unexpected follow-up result %+v (hits=%d)", got, hits.Load())
		}
	})

	t.Run("negative cache caps active entries and recovers after TTL", func(t *testing.T) {
		ctx := context.Background()
		q := openFXTestQueries(t)
		var hits atomic.Int32
		var fail atomic.Bool
		fail.Store(true)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			if fail.Load() {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			d := r.URL.Query().Get("date")
			_, _ = w.Write([]byte(`{"date":"` + d + `","base":"JPY","quote":"USD","rate":0.0065}`))
		}))
		defer srv.Close()

		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		var mu sync.Mutex
		svc := fx.NewService(
			q,
			fx.WithBaseURL(srv.URL),
			fx.WithErrorCacheTTL(30*time.Second),
			fx.WithNow(func() time.Time {
				mu.Lock()
				defer mu.Unlock()
				return now
			}),
		)

		start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
		// Fill past maxNegativeCacheItems (256) with distinct dates.
		for i := 0; i < 258; i++ {
			d := start.AddDate(0, 0, i).Format("2006-01-02")
			if _, err := svc.GetRate(ctx, "JPY", "USD", d); err == nil {
				t.Fatalf("expected failure for %s", d)
			}
		}
		hitsAfterFill := hits.Load()
		if hitsAfterFill != 258 {
			t.Fatalf("expected 258 initial misses, got %d", hitsAfterFill)
		}

		// The 257th/258th entries were NOT cached because the negative cache was saturated;
		// re-requesting the 258th date hits upstream again, while the 1st date IS cached.
		firstDate := start.Format("2006-01-02")
		overflowDate := start.AddDate(0, 0, 257).Format("2006-01-02")
		if _, err := svc.GetRate(ctx, "JPY", "USD", firstDate); err == nil {
			t.Fatal("expected cached failure for firstDate")
		}
		if hits.Load() != hitsAfterFill {
			t.Fatalf("expected firstDate to stay negatively cached, hits=%d want %d", hits.Load(), hitsAfterFill)
		}
		if _, err := svc.GetRate(ctx, "JPY", "USD", overflowDate); err == nil {
			t.Fatal("expected failure for overflowDate")
		}
		if hits.Load() != hitsAfterFill+1 {
			t.Fatalf("expected overflowDate not inserted when negative cache saturated, hits=%d want %d", hits.Load(), hitsAfterFill+1)
		}

		// Advance past TTL: expired entries are evicted and requests recover cleanly.
		fail.Store(false)
		mu.Lock()
		now = now.Add(31 * time.Second)
		mu.Unlock()
		if _, err := svc.GetRate(ctx, "JPY", "USD", overflowDate); err != nil {
			t.Fatalf("expected recovery for overflowDate after TTL, got %v", err)
		}
	})
}
