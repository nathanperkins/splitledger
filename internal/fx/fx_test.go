package fx_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
)

func openFXTestQueries(t *testing.T) *sqlc.Queries {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "fx_test.db")
	sqlDB, err := db.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return sqlc.New(sqlDB)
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
	gate := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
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
	time.Sleep(50 * time.Millisecond)
	close(gate)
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
