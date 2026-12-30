package fx_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
)

func TestGetRateReadOnlyDoesNotPoisonErrCacheOnCallerDeadline(t *testing.T) {
	q := openFXTestQueries(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			time.Sleep(150 * time.Millisecond)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"base":"JPY","quote":"USD","date":"2026-12-10","rate":0.0067}`)
	}))
	t.Cleanup(srv.Close)

	svc := fx.NewService(q,
		fx.WithBaseURL(srv.URL),
		fx.WithHTTPClient(srv.Client()),
		fx.WithErrorCacheTTL(time.Minute),
	)

	shortCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := svc.GetRateReadOnly(shortCtx, "JPY", "USD", "2026-12-10", nil); err == nil {
		t.Fatal("expected deadline error from GetRateReadOnly")
	}

	// Next call with a normal context must succeed and NOT hit a poisoned errCache entry.
	rate, err := svc.GetRateReadOnly(context.Background(), "JPY", "USD", "2026-12-10", nil)
	if err != nil {
		t.Fatalf("expected clean lookup after caller deadline, got err=%v", err)
	}
	if rate.RateText != "0.0067" {
		t.Fatalf("unexpected rate=%+v", rate)
	}
	if _, err := q.GetFXRate(context.Background(), sqlc.GetFXRateParams{
		BaseCurrency: "JPY", QuoteCurrency: "USD", RateDate: "2026-12-10",
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected GetRateReadOnly to leave fx_rates empty, got err=%v", err)
	}
}

func TestGetRateReadOnlyDoesNotSuppressCachingForConcurrentWrite(t *testing.T) {
	q := openFXTestQueries(t)
	startedRO := make(chan struct{}, 1)
	releaseRO := make(chan struct{})
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			startedRO <- struct{}{}
			<-releaseRO
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"base":"JPY","quote":"USD","date":"2026-12-11","rate":0.0068}`)
	}))
	t.Cleanup(srv.Close)

	svc := fx.NewService(q, fx.WithBaseURL(srv.URL), fx.WithHTTPClient(srv.Client()))

	roErrCh := make(chan error, 1)
	go func() {
		_, err := svc.GetRateReadOnly(context.Background(), "JPY", "USD", "2026-12-11", nil)
		roErrCh <- err
	}()
	<-startedRO

	// Concurrent persisting lookup must run independently and populate SQLite cache.
	writeRate, err := svc.GetRateWithGate(context.Background(), "JPY", "USD", "2026-12-11", nil)
	if err != nil {
		t.Fatalf("GetRateWithGate failed: %v", err)
	}
	if writeRate.RateText != "0.0068" {
		t.Fatalf("unexpected write rate=%+v", writeRate)
	}
	close(releaseRO)
	if roErr := <-roErrCh; roErr != nil {
		t.Fatalf("GetRateReadOnly failed: %v", roErr)
	}

	cached, err := q.GetFXRate(context.Background(), sqlc.GetFXRateParams{
		BaseCurrency: "JPY", QuoteCurrency: "USD", RateDate: "2026-12-11",
	})
	if err != nil {
		t.Fatalf("expected concurrent GetRateWithGate to persist fx_rates row, got err=%v", err)
	}
	if cached.RateText != "0.0068" {
		t.Fatalf("unexpected cached rate=%+v", cached)
	}
}
