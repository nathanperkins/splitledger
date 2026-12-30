package api

import (
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"
)

func makeTrendBuckets(period ResolvedSpendingPeriod, trendMonths int, minYear, maxYear int, activeYears map[int]struct{}, now time.Time) ([]SpendingTrendBucketDTO, map[string]*SpendingTrendBucketDTO) {
	buckets := make([]SpendingTrendBucketDTO, 0)
	byKey := make(map[string]*SpendingTrendBucketDTO)

	addMonthBuckets := func(monthKeys []string, includeYearOnShort bool, activeKey string) {
		buckets = make([]SpendingTrendBucketDTO, len(monthKeys))
		for i, ym := range monthKeys {
			t, err := time.Parse("2006-01", ym)
			shortLabel := ym
			fullLabel := ym
			if err == nil {
				if includeYearOnShort && (i == 0 || strings.HasSuffix(ym, "-01") || (i == len(monthKeys)-1 && monthKeys[0][:4] != ym[:4])) {
					shortLabel = t.Format("Jan '06")
				} else {
					shortLabel = t.Format("Jan")
				}
				fullLabel = t.Format("January 2006")
			}
			buckets[i] = SpendingTrendBucketDTO{
				Key:         ym,
				Label:       shortLabel,
				FullLabel:   fullLabel,
				Granularity: "month",
				IsActive:    activeKey != "" && ym == activeKey,
			}
			byKey[ym] = &buckets[i]
		}
	}

	switch period.Period {
	case SpendingPeriodMonth:
		count := trendMonths
		if count < 1 {
			count = 3
		}
		monthKeys := expandTrailingMonths(period.Key, count)
		addMonthBuckets(monthKeys, count <= 3, period.Key)

	case SpendingPeriodQuarter:
		startMonth := (period.Quarter-1)*3 + 1
		monthKeys := make([]string, 3)
		for i := 0; i < 3; i++ {
			monthKeys[i] = fmt.Sprintf("%04d-%02d", period.Year, startMonth+i)
		}
		addMonthBuckets(monthKeys, false, "")

	case SpendingPeriodYear:
		// Consistent 12-month Jan..Dec axis so quarters and seasonal comparisons stay aligned;
		// inactive or future months render cleanly as 0.
		monthKeys := make([]string, 12)
		for i := 0; i < 12; i++ {
			monthKeys[i] = fmt.Sprintf("%04d-%02d", period.Year, i+1)
		}
		addMonthBuckets(monthKeys, false, "")

	case SpendingPeriodAllTime:
		if minYear <= 0 {
			return buckets, byKey
		}
		if now.IsZero() {
			now = time.Now().UTC()
		}
		endYear := maxYear
		if curYear := now.UTC().Year(); curYear > endYear {
			endYear = curYear
		}
		if endYear < minYear {
			endYear = minYear
		}
		// When a wide span (>100 years, e.g. typo date 1900 or 2999) exists, emit sparse
		// active-year buckets rather than dropping old years so sum(trends) == summary.net_spend_minor.
		if endYear-minYear > 100 && len(activeYears) > 0 {
			years := make([]int, 0, len(activeYears))
			for y := range activeYears {
				years = append(years, y)
			}
			slices.Sort(years)
			buckets = make([]SpendingTrendBucketDTO, len(years))
			for i, yr := range years {
				y := strconv.Itoa(yr)
				buckets[i] = SpendingTrendBucketDTO{
					Key:         y,
					Label:       y,
					FullLabel:   y,
					Granularity: "year",
				}
				byKey[y] = &buckets[i]
			}
			return buckets, byKey
		}
		count := endYear - minYear + 1
		buckets = make([]SpendingTrendBucketDTO, count)
		for i := 0; i < count; i++ {
			y := strconv.Itoa(minYear + i)
			buckets[i] = SpendingTrendBucketDTO{
				Key:         y,
				Label:       y,
				FullLabel:   y,
				Granularity: "year",
			}
			byKey[y] = &buckets[i]
		}
	}

	return buckets, byKey
}

func trendBucketKeyForDate(period SpendingPeriod, isoDate string) (string, bool) {
	ym, ok := extractYearMonth(isoDate)
	if !ok {
		return "", false
	}
	if period == SpendingPeriodAllTime {
		return ym[:4], true
	}
	return ym, true
}

const (
	maxCategoryMovers    = 3
	maxPaceRollingMonths = 6
)

type priorCatAggEntry struct {
	category  string
	gross     int64
	confirmed int64
}

func resolvePriorSpendingPeriod(p ResolvedSpendingPeriod) (ResolvedSpendingPeriod, bool) {
	switch p.Period {
	case SpendingPeriodMonth:
		t := time.Date(p.Year, time.Month(p.Month), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
		if t.Year() < 1 {
			return ResolvedSpendingPeriod{}, false
		}
		fromDate, toDate := monthDateBounds(t.Year(), int(t.Month()))
		return ResolvedSpendingPeriod{
			Period:   SpendingPeriodMonth,
			Key:      t.Format("2006-01"),
			Label:    t.Format("January 2006"),
			FromDate: fromDate,
			ToDate:   toDate,
			Year:     t.Year(),
			Month:    int(t.Month()),
		}, true
	case SpendingPeriodQuarter:
		prevYear := p.Year
		prevQuarter := p.Quarter - 1
		if prevQuarter < 1 {
			prevQuarter = 4
			prevYear--
		}
		if prevYear < 1 {
			return ResolvedSpendingPeriod{}, false
		}
		fromDate, toDate := quarterDateBounds(prevYear, prevQuarter)
		return ResolvedSpendingPeriod{
			Period:   SpendingPeriodQuarter,
			Key:      fmt.Sprintf("%04d-Q%d", prevYear, prevQuarter),
			Label:    fmt.Sprintf("Q%d %04d", prevQuarter, prevYear),
			FromDate: fromDate,
			ToDate:   toDate,
			Year:     prevYear,
			Quarter:  prevQuarter,
		}, true
	case SpendingPeriodYear:
		prevYear := p.Year - 1
		if prevYear < 1 {
			return ResolvedSpendingPeriod{}, false
		}
		key := fmt.Sprintf("%04d", prevYear)
		return ResolvedSpendingPeriod{
			Period:   SpendingPeriodYear,
			Key:      key,
			Label:    key,
			FromDate: fmt.Sprintf("%04d-01-01", prevYear),
			ToDate:   fmt.Sprintf("%04d-12-31", prevYear),
			Year:     prevYear,
		}, true
	default:
		return ResolvedSpendingPeriod{}, false
	}
}

func roundHalfAwayFromZeroBigDiv(numerator *big.Int, denominator int64) int64 {
	if numerator == nil || denominator <= 0 {
		return 0
	}
	neg := numerator.Sign() < 0
	num := new(big.Int).Abs(numerator)
	den := big.NewInt(denominator)
	q, r := new(big.Int).QuoRem(num, den, new(big.Int))
	if new(big.Int).Lsh(r, 1).Cmp(den) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if neg {
		q.Neg(q)
	}
	return q.Int64()
}

func roundHalfAwayFromZeroMulDiv(a, b, denominator int64) int64 {
	if denominator <= 0 {
		return 0
	}
	prod := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	return roundHalfAwayFromZeroBigDiv(prod, denominator)
}

func computeDeltaPct(delta, prior int64) *float64 {
	if prior <= 0 {
		return nil
	}
	pct := math.Round((float64(delta)/float64(prior))*1000) / 10
	if pct == 0 {
		pct = 0
	}
	return &pct
}

func cmpAbsInt64Desc(a, b int64) int {
	absA := new(big.Int).Abs(big.NewInt(a))
	absB := new(big.Int).Abs(big.NewInt(b))
	return absB.Cmp(absA)
}

func recordPriorCategoryDelta(agg map[string]*priorCatAggEntry, alloc map[string]int64, isRefund bool) {
	for sliceCat, sliceMinor := range alloc {
		if sliceMinor == 0 {
			continue
		}
		lowKey := strings.ToLower(sliceCat)
		pe, exists := agg[lowKey]
		if !exists {
			pe = &priorCatAggEntry{category: sliceCat}
			agg[lowKey] = pe
		}
		if isRefund {
			pe.confirmed += sliceMinor
		} else {
			pe.gross += sliceMinor
		}
	}
}

func buildCategoryMovers(catAgg map[string]*CategorySpendingDTO, priorCatAgg map[string]*priorCatAggEntry) []SpendingCategoryMoverDTO {
	seen := make(map[string]struct{}, len(catAgg)+len(priorCatAgg))
	movers := make([]SpendingCategoryMoverDTO, 0)
	addKey := func(lowKey string) {
		if _, done := seen[lowKey]; done {
			return
		}
		seen[lowKey] = struct{}{}
		var currNet, priorNet int64
		var category string
		if ce, ok := catAgg[lowKey]; ok {
			currNet = ce.NetSpendMinor
			category = ce.Category
		}
		if pe, ok := priorCatAgg[lowKey]; ok {
			priorNet = pe.gross - pe.confirmed
			if category == "" {
				category = pe.category
			}
		}
		delta := currNet - priorNet
		if delta == 0 {
			return
		}
		movers = append(movers, SpendingCategoryMoverDTO{
			Category:        category,
			CurrentNetMinor: currNet,
			PriorNetMinor:   priorNet,
			DeltaMinor:      delta,
			DeltaPct:        computeDeltaPct(delta, priorNet),
		})
	}
	for k := range catAgg {
		addKey(k)
	}
	for k := range priorCatAgg {
		addKey(k)
	}
	if len(movers) == 0 {
		return nil
	}
	slices.SortFunc(movers, func(a, b SpendingCategoryMoverDTO) int {
		if cmp := cmpAbsInt64Desc(a.DeltaMinor, b.DeltaMinor); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(strings.ToLower(a.Category), strings.ToLower(b.Category)); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Category, b.Category)
	})
	if len(movers) > maxCategoryMovers {
		movers = movers[:maxCategoryMovers]
	}
	return movers
}
