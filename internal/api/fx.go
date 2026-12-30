package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/fx"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

// FXRateResponse describes the JSON payload returned by GET /api/fx/rate.
type FXRateResponse struct {
	Base          string `json:"base" doc:"Source ISO 4217 currency code (USD or JPY)"`
	Quote         string `json:"quote" doc:"Target ISO 4217 currency code (USD or JPY)"`
	RequestedDate string `json:"requested_date" doc:"Requested ISO date (YYYY-MM-DD)"`
	EffectiveDate string `json:"effective_date" doc:"Effective rate date returned by provider or cache (YYYY-MM-DD)"`
	Rate          string `json:"rate" doc:"Positive decimal exchange rate (1 base = rate quote)"`
	Source        string `json:"source" enum:"identity,frankfurter_v2,manual" doc:"Rate source"`
}

const minFXDateISO = "1999-01-04"

type getFXRateInput struct {
	Base  string `query:"base" maxLength:"8" doc:"Source currency code (USD or JPY)"`
	Quote string `query:"quote" maxLength:"8" doc:"Target currency code (USD or JPY)"`
	Date  string `query:"date" maxLength:"10" doc:"Optional ISO date (YYYY-MM-DD); defaults to today UTC"`
}

type getFXRateOutput struct {
	Body FXRateResponse
}

func (s *server) registerFXRoutes(humaAPI huma.API) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-fx-rate",
		Method:      http.MethodGet,
		Path:        "/api/fx/rate",
		Summary:     "Get historical FX exchange rate",
		Description: "Returns the cached or Frankfurter v2 historical exchange rate for 1 `base` currency in `quote` currency on `date` (YYYY-MM-DD, defaulting to today UTC). Same-currency requests return an identity rate of 1.",
		Tags:        []string{"FX"},
	}, s.handleGetFXRate)
}

type fxRateMemoEntry struct {
	rate fx.Rate
	err  error
}

type fxRateMemo map[string]fxRateMemoEntry

func (s *server) getFXRateLimited(ctx context.Context, userID, baseCode, quoteCode, reqDate string) (fx.Rate, error) {
	return s.getFXRateLimitedMode(ctx, userID, baseCode, quoteCode, reqDate, false, nil)
}

func (s *server) getFXRateLimitedMode(ctx context.Context, userID, baseCode, quoteCode, reqDate string, readOnly bool, memo fxRateMemo) (fx.Rate, error) {
	if s.deps.FXService == nil {
		return fx.Rate{}, huma.Error503ServiceUnavailable("FX rate service unavailable")
	}
	memoKey := baseCode + "|" + quoteCode + "|" + reqDate
	if memo != nil && baseCode != quoteCode {
		if entry, ok := memo[memoKey]; ok {
			return entry.rate, entry.err
		}
	}
	var gate func() error
	if s.fxUserLimiter != nil && userID != "" {
		gate = func() error {
			if ok, retrySec := s.fxUserLimiter.allow(userID); !ok {
				return &fx.RateLimitError{
					RetryAfterSec: retrySec,
					Message:       fmt.Sprintf("too many uncached FX rate lookups (retry in %ds)", retrySec),
				}
			}
			return nil
		}
	}
	var (
		rate fx.Rate
		err  error
	)
	if readOnly {
		rate, err = s.deps.FXService.GetRateReadOnly(ctx, baseCode, quoteCode, reqDate, gate)
	} else {
		rate, err = s.deps.FXService.GetRateWithGate(ctx, baseCode, quoteCode, reqDate, gate)
	}
	if memo != nil && baseCode != quoteCode && ctx.Err() == nil {
		memo[memoKey] = fxRateMemoEntry{rate: rate, err: err}
	}
	return rate, err
}

func fxRateLimitHumaError(err error) error {
	retrySec := 1
	var rlErr *fx.RateLimitError
	if errors.As(err, &rlErr) && rlErr.RetryAfterSec > 0 {
		retrySec = rlErr.RetryAfterSec
	}
	return huma.ErrorWithHeaders(
		huma.Error429TooManyRequests(err.Error()),
		http.Header{"Retry-After": {strconv.Itoa(retrySec)}},
	)
}

func (s *server) handleGetFXRate(ctx context.Context, in *getFXRateInput) (*getFXRateOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}

	baseCode, err := ledger.ValidateSupportedCurrency(in.Base)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("base: " + err.Error())
	}
	quoteCode, err := ledger.ValidateSupportedCurrency(in.Quote)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("quote: " + err.Error())
	}

	nowUTC := time.Now().UTC()
	maxDate := nowUTC.AddDate(0, 0, 1).Format("2006-01-02")
	reqDate := strings.TrimSpace(in.Date)
	if reqDate == "" {
		reqDate = nowUTC.Format("2006-01-02")
	} else {
		reqDate, err = validateISODate(reqDate)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		if reqDate < minFXDateISO || reqDate > maxDate {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("date must be between %s and %s", minFXDateISO, maxDate))
		}
	}

	if baseCode == quoteCode {
		return &getFXRateOutput{
			Body: FXRateResponse{
				Base:          baseCode,
				Quote:         quoteCode,
				RequestedDate: reqDate,
				EffectiveDate: reqDate,
				Rate:          "1",
				Source:        fx.SourceIdentity,
			},
		}, nil
	}

	if s.deps.FXService == nil {
		return nil, huma.Error503ServiceUnavailable("FX rate service unavailable")
	}

	rate, err := s.getFXRateLimited(ctx, caller.ID, baseCode, quoteCode, reqDate)
	if err != nil {
		var rlErr *fx.RateLimitError
		if errors.As(err, &rlErr) || errors.Is(err, fx.ErrRateLimited) {
			return nil, fxRateLimitHumaError(err)
		}
		log.Printf("get fx rate %s/%s on %s failed: %v", baseCode, quoteCode, reqDate, err)
		return nil, huma.Error502BadGateway("failed to fetch exchange rate")
	}

	return &getFXRateOutput{
		Body: FXRateResponse{
			Base:          rate.Base,
			Quote:         rate.Quote,
			RequestedDate: rate.RequestedDate,
			EffectiveDate: rate.EffectiveDate,
			Rate:          rate.RateText,
			Source:        rate.Source,
		},
	}, nil
}

// resolvedFX holds the canonical ledger currency/amount and optional original FX metadata.
// When isForeign is false, DB FX columns MUST be stored as NULL/"" (never "identity").
type resolvedFX struct {
	isForeign            bool
	canonicalCurrency    string
	canonicalAmountMinor int64
	originalAmountMinor  int64
	originalCurrency     string
	fxRate               string
	fxRateDate           string
	fxSource             string
}

func (r resolvedFX) dbColumns() (
	origAmount sql.NullInt64,
	origCurrency sql.NullString,
	fxRate sql.NullString,
	fxRateDate sql.NullString,
	fxSource string,
) {
	if !r.isForeign {
		return sql.NullInt64{}, sql.NullString{}, sql.NullString{}, sql.NullString{}, ""
	}
	rateStr := strings.TrimSpace(r.fxRate)
	dateStr := strings.TrimSpace(r.fxRateDate)
	return sql.NullInt64{Int64: r.originalAmountMinor, Valid: true},
		sql.NullString{String: r.originalCurrency, Valid: true},
		sql.NullString{String: rateStr, Valid: rateStr != ""},
		sql.NullString{String: dateStr, Valid: dateStr != ""},
		r.fxSource
}

// resolveFXInput converts origAmountMinor from inputCurrency into groupCurrency.
// It MUST be called BEFORE opening any SQLite write transaction (BEGIN IMMEDIATE)
// so outbound Frankfurter HTTP calls never hold the single-connection DB lock.
func (s *server) resolveFXInput(
	ctx context.Context,
	inputCurrency string,
	groupCurrency string,
	rateDate string,
	origAmountMinor int64,
	manualRate *string,
	manualRateDate *string,
) (resolvedFX, error) {
	return s.resolveFXInputMode(ctx, inputCurrency, groupCurrency, rateDate, origAmountMinor, manualRate, manualRateDate, false, nil)
}

func (s *server) resolveFXInputReadOnly(
	ctx context.Context,
	inputCurrency string,
	groupCurrency string,
	rateDate string,
	origAmountMinor int64,
	manualRate *string,
	manualRateDate *string,
	memo fxRateMemo,
) (resolvedFX, error) {
	return s.resolveFXInputMode(ctx, inputCurrency, groupCurrency, rateDate, origAmountMinor, manualRate, manualRateDate, true, memo)
}

func (s *server) resolveFXInputMode(
	ctx context.Context,
	inputCurrency string,
	groupCurrency string,
	rateDate string,
	origAmountMinor int64,
	manualRate *string,
	manualRateDate *string,
	readOnly bool,
	memo fxRateMemo,
) (resolvedFX, error) {
	srcCurr, err := ledger.ValidateSupportedCurrency(inputCurrency)
	if err != nil {
		return resolvedFX{}, huma.Error422UnprocessableEntity(err.Error())
	}
	dstCurr, err := ledger.ValidateSupportedCurrency(groupCurrency)
	if err != nil {
		return resolvedFX{}, huma.Error422UnprocessableEntity(err.Error())
	}

	var trimmedManualRate string
	if manualRate != nil {
		trimmedManualRate = strings.TrimSpace(*manualRate)
	}
	var trimmedManualDate string
	if manualRateDate != nil {
		trimmedManualDate = strings.TrimSpace(*manualRateDate)
	}

	if srcCurr == dstCurr {
		if trimmedManualRate != "" {
			if _, err := ledger.ConvertMinorWithRate(0, srcCurr, dstCurr, trimmedManualRate); err != nil {
				return resolvedFX{}, huma.Error422UnprocessableEntity(err.Error())
			}
		}
		if trimmedManualDate != "" {
			if _, err := validateISODate(trimmedManualDate); err != nil {
				return resolvedFX{}, huma.Error422UnprocessableEntity(err.Error())
			}
		}
		return resolvedFX{
			isForeign:            false,
			canonicalCurrency:    dstCurr,
			canonicalAmountMinor: origAmountMinor,
			fxSource:             "",
		}, nil
	}

	if origAmountMinor <= 0 || origAmountMinor > ledger.MaxLedgerAmountMinor {
		return resolvedFX{}, huma.Error422UnprocessableEntity("amount_minor must be positive and within ledger bounds for foreign-currency entries")
	}

	var (
		rateText   string
		fxRateDate string
		fxSource   string
	)
	if trimmedManualRate != "" {
		validatedRate, err := fx.ValidateManualRate(trimmedManualRate)
		if err != nil {
			return resolvedFX{}, huma.Error422UnprocessableEntity(err.Error())
		}
		rateText = validatedRate
		fxSource = fx.SourceManual
		if trimmedManualDate != "" {
			validDate, err := validateISODate(trimmedManualDate)
			if err != nil {
				return resolvedFX{}, huma.Error422UnprocessableEntity(err.Error())
			}
			fxRateDate = validDate
		} else {
			fxRateDate = rateDate
		}
	} else {
		if s.deps.FXService == nil {
			return resolvedFX{}, huma.Error503ServiceUnavailable("FX rate service unavailable")
		}
		var userID string
		if caller, ok := auth.UserFromContext(ctx); ok && caller != nil {
			userID = caller.ID
		}
		rate, err := s.getFXRateLimitedMode(ctx, userID, srcCurr, dstCurr, rateDate, readOnly, memo)
		if err != nil {
			var rlErr *fx.RateLimitError
			if errors.As(err, &rlErr) || errors.Is(err, fx.ErrRateLimited) {
				return resolvedFX{}, fxRateLimitHumaError(err)
			}
			log.Printf("resolve fx rate %s/%s on %s failed: %v", srcCurr, dstCurr, rateDate, err)
			return resolvedFX{}, huma.Error502BadGateway("failed to fetch exchange rate")
		}
		rateText = rate.RateText
		fxRateDate = rate.EffectiveDate
		fxSource = rate.Source
		if fxSource != fx.SourceManual && fxSource != fx.SourceFrankfurterV2 {
			return resolvedFX{}, huma.Error502BadGateway("invalid exchange rate source returned by FX service")
		}
	}

	converted, err := ledger.ConvertMinorWithRate(origAmountMinor, srcCurr, dstCurr, rateText)
	if err != nil {
		return resolvedFX{}, huma.Error422UnprocessableEntity(err.Error())
	}
	if converted <= 0 {
		return resolvedFX{}, huma.Error422UnprocessableEntity(fmt.Sprintf("converted amount rounds to zero in %s", dstCurr))
	}
	if converted > ledger.MaxLedgerAmountMinor {
		return resolvedFX{}, huma.Error422UnprocessableEntity("converted amount exceeds maximum ledger limit")
	}

	return resolvedFX{
		isForeign:            true,
		canonicalCurrency:    dstCurr,
		canonicalAmountMinor: converted,
		originalAmountMinor:  origAmountMinor,
		originalCurrency:     srcCurr,
		fxRate:               rateText,
		fxRateDate:           fxRateDate,
		fxSource:             fxSource,
	}, nil
}

// resolveExactSplitsForFX converts foreign-currency exact_minor shares when their sum matches
// originalAmountMinor, using exact big.Int largest-remainder rounding so the converted map
// strictly sums to canonicalAmountMinor. If the sum already matches canonicalAmountMinor,
// it is returned as-is.
func resolveExactSplitsForFX(exactMinor map[string]int64, fxRes resolvedFX) (map[string]int64, error) {
	if !fxRes.isForeign || len(exactMinor) == 0 {
		return exactMinor, nil
	}
	sum := new(big.Int)
	for uid, v := range exactMinor {
		if v < 0 {
			return nil, fmt.Errorf("exact split for %q must be non-negative, got %d", uid, v)
		}
		sum.Add(sum, big.NewInt(v))
	}
	if sum.Cmp(big.NewInt(fxRes.originalAmountMinor)) == 0 {
		return ledger.AllocateExactWeights(fxRes.canonicalAmountMinor, exactMinor)
	}
	// Caller either passed already-converted canonical splits or an invalid total;
	// let computeSplits validate exact sum against canonicalAmountMinor.
	return exactMinor, nil
}

func fxFieldsFromSQL(
	origAmount sql.NullInt64,
	origCurrency sql.NullString,
	fxRate sql.NullString,
	fxRateDate sql.NullString,
	fxSource string,
) (*int64, string, string, string, string) {
	var amt *int64
	if origAmount.Valid {
		v := origAmount.Int64
		amt = &v
	}
	var curr, rate, date string
	if origCurrency.Valid {
		curr = origCurrency.String
	}
	if fxRate.Valid {
		rate = fxRate.String
	}
	if fxRateDate.Valid {
		date = fxRateDate.String
	}
	return amt, curr, rate, date, fxSource
}
