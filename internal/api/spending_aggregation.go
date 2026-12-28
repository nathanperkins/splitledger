package api

import (
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

// SpendingPeriod identifies the calendar breakout granularity for spending analytics.
type SpendingPeriod string

const (
	SpendingPeriodMonth   SpendingPeriod = "month"
	SpendingPeriodQuarter SpendingPeriod = "quarter"
	SpendingPeriodYear    SpendingPeriod = "year"
	SpendingPeriodAllTime SpendingPeriod = "all_time"
)

// SpendingScope identifies whether spending totals represent all group spend or the caller's share.
type SpendingScope string

const (
	SpendingScopeGroup   SpendingScope = "group"
	SpendingScopeMyShare SpendingScope = "my_share"
)

// ResolvedSpendingPeriod holds a validated, normalized spending period window and its display metadata.
type ResolvedSpendingPeriod struct {
	Period   SpendingPeriod
	Key      string // "2026-12" | "2026-Q4" | "2026" | "all_time"
	Label    string // "December 2026" | "Q4 2026" | "2026" | "All Time"
	FromDate string // Inclusive YYYY-MM-DD (empty when unbounded before data scan)
	ToDate   string // Inclusive YYYY-MM-DD (empty when unbounded before data scan)
	Year     int
	Month    int // 1..12 when Period == month
	Quarter  int // 1..4 when Period == quarter
}

// MatchesDate reports whether an ISO date (YYYY-MM-DD or YYYY-MM) falls within this period.
func (p ResolvedSpendingPeriod) MatchesDate(isoDate string) bool {
	ym, ok := extractYearMonth(isoDate)
	if !ok {
		return false
	}
	switch p.Period {
	case SpendingPeriodAllTime:
		return true
	case SpendingPeriodMonth:
		return ym == p.Key
	case SpendingPeriodQuarter:
		return len(p.FromDate) >= 7 && len(p.ToDate) >= 7 && ym >= p.FromDate[:7] && ym <= p.ToDate[:7]
	case SpendingPeriodYear:
		return ym[:4] == p.Key
	default:
		return false
	}
}

// SpendingAggregationOptions configures the shared integer minor-unit spending aggregation engine.
// Designed for reuse across Spending breakouts (#356), Tags (#351), Insights (#355), Scoped Exports (#357), and MCP (#359).
type SpendingAggregationOptions struct {
	Period             ResolvedSpendingPeriod
	MonthSet           map[string]struct{} // Optional exact YYYY-MM set override (e.g. MCP multi-month ranges)
	Scope              SpendingScope
	CallerID           string
	OwedByExp          map[string]map[string]int64
	Involvement        *spendingInvolvementFilter
	FilterCategory     string
	FilterTag          string
	FilterUntagged     bool
	ExcludePersonal    bool
	IncludeItems       bool
	IncludeTrends      bool
	SkipWrappedMembers bool
	TrendMonths        int
	Now                time.Time
	MemberNames        map[string]string
}

func validateQuarter(raw string) (int, int, string, error) {
	trimmed := strings.ToUpper(strings.TrimSpace(raw))
	if len(trimmed) != 7 || trimmed[4] != '-' || trimmed[5] != 'Q' {
		return 0, 0, "", fmt.Errorf("invalid quarter %q: expected YYYY-Q1 through YYYY-Q4", raw)
	}
	yearStr := trimmed[:4]
	if yearStr == "0000" {
		return 0, 0, "", fmt.Errorf("invalid quarter %q: year must be 0001-9999", raw)
	}
	year, err := strconv.Atoi(yearStr)
	if err != nil || year < 1 || year > 9999 {
		return 0, 0, "", fmt.Errorf("invalid quarter %q: expected YYYY-Q1 through YYYY-Q4", raw)
	}
	q := int(trimmed[6] - '0')
	if q < 1 || q > 4 {
		return 0, 0, "", fmt.Errorf("invalid quarter %q: expected YYYY-Q1 through YYYY-Q4", raw)
	}
	return year, q, fmt.Sprintf("%04d-Q%d", year, q), nil
}

func validateYear(raw string) (int, string, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != 4 || trimmed == "0000" {
		return 0, "", fmt.Errorf("invalid year %q: expected YYYY", raw)
	}
	for i := 0; i < 4; i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, "", fmt.Errorf("invalid year %q: expected YYYY", raw)
		}
	}
	year, err := strconv.Atoi(trimmed)
	if err != nil || year < 1 || year > 9999 {
		return 0, "", fmt.Errorf("invalid year %q: expected YYYY", raw)
	}
	return year, fmt.Sprintf("%04d", year), nil
}

func parseSpendingScope(raw string) (SpendingScope, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	switch trimmed {
	case "", string(SpendingScopeGroup):
		return SpendingScopeGroup, nil
	case string(SpendingScopeMyShare):
		return SpendingScopeMyShare, nil
	default:
		return "", huma.Error400BadRequest(fmt.Sprintf("invalid scope %q: expected group or my_share", raw))
	}
}

func validateTrendMonths(raw int) (int, error) {
	if raw < 1 || raw > maxSpendingTrendMonths {
		return 0, huma.Error400BadRequest(fmt.Sprintf("trend_months must be between 1 and %d", maxSpendingTrendMonths))
	}
	return raw, nil
}

func monthDateBounds(year, month int) (string, string) {
	start := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, -1)
	return start.Format("2006-01-02"), end.Format("2006-01-02")
}

func quarterDateBounds(year, quarter int) (string, string) {
	startMonth := (quarter-1)*3 + 1
	start := time.Date(year, time.Month(startMonth), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 3, -1)
	return start.Format("2006-01-02"), end.Format("2006-01-02")
}

// parseSpendingPeriod validates and resolves period/month/quarter/year query parameters.
// Invalid period, quarter, or year returns 400 Bad Request; invalid month returns 422
// to preserve backward compatibility with the existing month validation contract.
func parseSpendingPeriod(rawPeriod, rawMonth, rawQuarter, rawYear string, now time.Time) (ResolvedSpendingPeriod, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	periodNorm := strings.ToLower(strings.TrimSpace(rawPeriod))
	if periodNorm == "" {
		periodNorm = string(SpendingPeriodMonth)
	}

	switch SpendingPeriod(periodNorm) {
	case SpendingPeriodMonth:
		var ym string
		if strings.TrimSpace(rawMonth) == "" {
			ym = now.Format("2006-01")
		} else {
			var err error
			ym, err = validateMonth(rawMonth)
			if err != nil {
				return ResolvedSpendingPeriod{}, huma.Error422UnprocessableEntity(err.Error())
			}
		}
		t, _ := time.Parse("2006-01", ym)
		fromDate, toDate := monthDateBounds(t.Year(), int(t.Month()))
		return ResolvedSpendingPeriod{
			Period:   SpendingPeriodMonth,
			Key:      ym,
			Label:    t.Format("January 2006"),
			FromDate: fromDate,
			ToDate:   toDate,
			Year:     t.Year(),
			Month:    int(t.Month()),
		}, nil

	case SpendingPeriodQuarter:
		var year, quarter int
		var key string
		if strings.TrimSpace(rawQuarter) == "" {
			year = now.Year()
			quarter = (int(now.Month())-1)/3 + 1
			key = fmt.Sprintf("%04d-Q%d", year, quarter)
		} else {
			var err error
			year, quarter, key, err = validateQuarter(rawQuarter)
			if err != nil {
				return ResolvedSpendingPeriod{}, huma.Error400BadRequest(err.Error())
			}
		}
		fromDate, toDate := quarterDateBounds(year, quarter)
		return ResolvedSpendingPeriod{
			Period:   SpendingPeriodQuarter,
			Key:      key,
			Label:    fmt.Sprintf("Q%d %04d", quarter, year),
			FromDate: fromDate,
			ToDate:   toDate,
			Year:     year,
			Quarter:  quarter,
		}, nil

	case SpendingPeriodYear:
		var year int
		var key string
		if strings.TrimSpace(rawYear) == "" {
			year = now.Year()
			key = fmt.Sprintf("%04d", year)
		} else {
			var err error
			year, key, err = validateYear(rawYear)
			if err != nil {
				return ResolvedSpendingPeriod{}, huma.Error400BadRequest(err.Error())
			}
		}
		return ResolvedSpendingPeriod{
			Period:   SpendingPeriodYear,
			Key:      key,
			Label:    key,
			FromDate: fmt.Sprintf("%04d-01-01", year),
			ToDate:   fmt.Sprintf("%04d-12-31", year),
			Year:     year,
		}, nil

	case SpendingPeriodAllTime:
		return ResolvedSpendingPeriod{
			Period: SpendingPeriodAllTime,
			Key:    string(SpendingPeriodAllTime),
			Label:  "All Time",
		}, nil

	default:
		return ResolvedSpendingPeriod{}, huma.Error400BadRequest(fmt.Sprintf("invalid period %q: expected month, quarter, year, or all_time", rawPeriod))
	}
}

// scaleCategorySlices allocates targetMinor across an existing category->minor map
// using exact integer largest-remainder rounding so slices strictly sum to targetMinor.
func scaleCategorySlices(targetMinor int64, slices map[string]int64, fallbackCategory string) map[string]int64 {
	if len(slices) == 0 {
		return map[string]int64{fallbackCategory: targetMinor}
	}
	if len(slices) == 1 {
		for cat := range slices {
			return map[string]int64{cat: targetMinor}
		}
	}
	var weightSum big.Int
	allNonNeg := true
	for _, w := range slices {
		if w < 0 {
			allNonNeg = false
			break
		}
		weightSum.Add(&weightSum, big.NewInt(w))
	}
	if !allNonNeg || weightSum.Sign() <= 0 || targetMinor < 0 {
		return map[string]int64{fallbackCategory: targetMinor}
	}
	if weightSum.IsInt64() && weightSum.Int64() == targetMinor {
		return slices
	}
	scaled, err := ledger.AllocateExactWeights(targetMinor, slices)
	if err != nil {
		return map[string]int64{fallbackCategory: targetMinor}
	}
	return scaled
}

type spendingRowContribution struct {
	amountMinor      int64
	totalAmountMinor int64
	alloc            map[string]int64
	category         string
	tags             []string
}

func resolveExpenseContribution(
	exp sqlc.Expense,
	items []sqlc.ExpenseItem,
	opts SpendingAggregationOptions,
	canonicalCat func(string) string,
) (spendingRowContribution, bool) {
	if opts.Scope == SpendingScopeMyShare {
		owed := opts.OwedByExp[exp.ID][opts.CallerID]
		if owed == 0 {
			return spendingRowContribution{}, false
		}
		expCat := canonicalCat(exp.Category)
		fullAlloc := allocateExpenseCategoriesWithLog(exp, items, canonicalCat)
		// v1 allocates my_share across mixed-category receipts proportionally via AllocateExactWeights
		// so category slices conserve the exact integer minor-unit caller share across all split modes.
		return spendingRowContribution{
			amountMinor:      owed,
			totalAmountMinor: exp.AmountMinor,
			alloc:            scaleCategorySlices(owed, fullAlloc, expCat),
			category:         expCat,
			tags:             parseTagsJSON(exp.TagsJson),
		}, true
	}

	if opts.Involvement != nil && !opts.Involvement.involvesExpense(exp) {
		return spendingRowContribution{}, false
	}
	expCat := canonicalCat(exp.Category)
	return spendingRowContribution{
		amountMinor:      exp.AmountMinor,
		totalAmountMinor: exp.AmountMinor,
		alloc:            allocateExpenseCategoriesWithLog(exp, items, canonicalCat),
		category:         expCat,
		tags:             parseTagsJSON(exp.TagsJson),
	}, true
}

func resolveRefundContribution(
	r sqlc.Refund,
	parent sqlc.Expense,
	hasParent bool,
	parentItemRows []sqlc.ExpenseItem,
	opts SpendingAggregationOptions,
	canonicalCat func(string) string,
) (spendingRowContribution, bool) {
	domR := refundModelToDomain(r)
	if opts.Scope == SpendingScopeMyShare {
		// Critical: credit caller using CreditedByUser[callerID], NOT RefundUserNet,
		// because who received the refund does not change whose spend was refunded.
		if domR.CreditedByUser[opts.CallerID] == 0 {
			return spendingRowContribution{}, false
		}
	} else if opts.Involvement != nil && (!hasParent || !opts.Involvement.involvesExpense(parent)) {
		return spendingRowContribution{}, false
	}

	parentCat := ledger.DefaultFallbackCategory
	var tags []string
	var parentItems []ledger.ExpenseItem
	var parentAmount, parentTax, parentTip int64
	if hasParent {
		parentCat = canonicalCat(parent.Category)
		tags = parseTagsJSON(parent.TagsJson)
		parentItems = expenseItemsSQLToDomain(parentItemRows)
		parentAmount = parent.AmountMinor
		parentTax = parent.TaxMinor
		parentTip = parent.TipMinor
	}
	rAlloc := ledger.AllocateRefundCategories(
		parentCat,
		parentAmount,
		parentItems,
		parentTax,
		parentTip,
		domR,
		canonicalCat,
	)

	if opts.Scope == SpendingScopeMyShare {
		credited := domR.CreditedByUser[opts.CallerID]
		// v1 scales my_share refund credits proportionally across mixed-category slices
		// to preserve exact integer minor-unit conservation.
		return spendingRowContribution{
			amountMinor:      credited,
			totalAmountMinor: r.AmountMinor,
			alloc:            scaleCategorySlices(credited, rAlloc, parentCat),
			category:         parentCat,
			tags:             tags,
		}, true
	}

	return spendingRowContribution{
		amountMinor:      r.AmountMinor,
		totalAmountMinor: r.AmountMinor,
		alloc:            rAlloc,
		category:         parentCat,
		tags:             tags,
	}, true
}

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

func aggregateSpendingFromRows(
	group sqlc.Group,
	exps []sqlc.Expense,
	itemsByExp map[string][]sqlc.ExpenseItem,
	refunds []sqlc.Refund,
	opts SpendingAggregationOptions,
) SpendingSummaryDTO {
	scope := opts.Scope
	if scope == "" {
		scope = SpendingScopeGroup
	}
	opts.Scope = scope

	now := time.Now().UTC()
	if !opts.Now.IsZero() {
		now = opts.Now.UTC()
	}

	groupCurrency := strings.TrimSpace(group.Currency)
	if groupCurrency == "" {
		groupCurrency = ledger.DefaultCurrency
	}

	groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
	groupCatIndex := make(map[string]int, len(groupCats))
	groupCatCanonical := make(map[string]string, len(groupCats))
	for idx, c := range groupCats {
		low := strings.ToLower(c)
		groupCatIndex[low] = idx
		groupCatCanonical[low] = c
	}

	canonicalCat := func(raw string) string {
		c := strings.TrimSpace(raw)
		if c == "" {
			c = ledger.DefaultFallbackCategory
		}
		if canon, ok := groupCatCanonical[strings.ToLower(c)]; ok {
			return canon
		}
		return c
	}

	expByID := make(map[string]sqlc.Expense, len(exps))
	for _, exp := range exps {
		expByID[exp.ID] = exp
	}

	// For all_time, compute active date span and min/max years across records matching scope/involvement
	// before applying category/tag filters so chart axes stay stable across filter chip toggles.
	fromDate := opts.Period.FromDate
	toDate := opts.Period.ToDate
	var minActiveYear, maxActiveYear int
	var minActiveDate, maxActiveDate string
	var activeYears map[int]struct{}
	if opts.Period.Period == SpendingPeriodAllTime {
		activeYears = make(map[int]struct{})
	}
	recordActiveDate := func(isoDate string) {
		ym, ok := extractYearMonth(isoDate)
		if !ok {
			return
		}
		if y, err := strconv.Atoi(ym[:4]); err == nil && y > 0 {
			if minActiveYear == 0 || y < minActiveYear {
				minActiveYear = y
			}
			if y > maxActiveYear {
				maxActiveYear = y
			}
			if activeYears != nil {
				activeYears[y] = struct{}{}
			}
		}
		dateKey := isoDate
		if len(dateKey) > 10 {
			dateKey = dateKey[:10]
		}
		if minActiveDate == "" || dateKey < minActiveDate {
			minActiveDate = dateKey
		}
		if maxActiveDate == "" || dateKey > maxActiveDate {
			maxActiveDate = dateKey
		}
	}

	if opts.Period.Period == SpendingPeriodAllTime {
		for _, exp := range exps {
			if exp.DeletedAt.Valid {
				continue
			}
			if opts.Scope == SpendingScopeMyShare {
				if opts.OwedByExp[exp.ID][opts.CallerID] == 0 {
					continue
				}
			} else if opts.Involvement != nil && !opts.Involvement.involvesExpense(exp) {
				continue
			}
			recordActiveDate(exp.ExpenseDate)
		}
		for _, r := range refunds {
			if r.DeletedAt.Valid {
				continue
			}
			if opts.Scope == SpendingScopeMyShare {
				if parseSplitsJSON(r.SplitsJson)[opts.CallerID] == 0 {
					continue
				}
			} else if opts.Involvement != nil {
				parent, hasParent := expByID[r.ExpenseID]
				if !hasParent || !opts.Involvement.involvesExpense(parent) {
					continue
				}
			}
			recordActiveDate(r.RefundDate)
		}
		fromDate = minActiveDate
		toDate = maxActiveDate
	}

	priorPeriod, hasPriorPeriod := resolvePriorSpendingPeriod(opts.Period)
	if len(opts.MonthSet) > 0 {
		hasPriorPeriod = false
	}
	var priorCatAgg map[string]*priorCatAggEntry
	if hasPriorPeriod {
		priorCatAgg = make(map[string]*priorCatAggEntry)
	}

	isCurrentMonth := len(opts.MonthSet) == 0 &&
		opts.Period.Period == SpendingPeriodMonth &&
		opts.Period.Key == now.Format("2006-01")
	var paceMonths []string
	var paceWindowNet map[string]int64
	var paceWindowStart, paceWindowEnd string
	var earliestActiveMonthBeforeCurrent string
	if isCurrentMonth && hasPriorPeriod {
		paceMonths = expandTrailingMonths(priorPeriod.Key, maxPaceRollingMonths)
		if len(paceMonths) > 0 {
			paceWindowStart = paceMonths[0]
			paceWindowEnd = paceMonths[len(paceMonths)-1]
			paceWindowNet = make(map[string]int64, len(paceMonths))
		}
	}

	var trendBuckets []SpendingTrendBucketDTO
	var trendByKey map[string]*SpendingTrendBucketDTO
	var trendCatAgg map[string]map[string]*priorCatAggEntry
	if opts.IncludeTrends {
		trendBuckets, trendByKey = makeTrendBuckets(opts.Period, opts.TrendMonths, minActiveYear, maxActiveYear, activeYears, now)
		trendCatAgg = make(map[string]map[string]*priorCatAggEntry, len(trendBuckets))
	}

	includeDailyNet := len(opts.MonthSet) == 0 && opts.Period.Period == SpendingPeriodMonth
	var dailyAgg map[string]*SpendingDailyPointDTO
	if includeDailyNet {
		dailyAgg = make(map[string]*SpendingDailyPointDTO)
	}

	includeWrapped := len(opts.MonthSet) == 0 &&
		(opts.Period.Period == SpendingPeriodQuarter ||
			opts.Period.Period == SpendingPeriodYear ||
			opts.Period.Period == SpendingPeriodAllTime)
	var wrappedBiggest *SpendingWrappedExpenseDTO
	var wrappedExpenseCount, wrappedConfirmedRefundCount int
	var wrappedMonthNet map[string]int64
	var wrappedMemberAgg map[string]*SpendingMemberShareDTO
	if includeWrapped {
		wrappedMonthNet = make(map[string]int64)
		if !opts.SkipWrappedMembers && len(opts.OwedByExp) > 0 {
			wrappedMemberAgg = make(map[string]*SpendingMemberShareDTO)
		}
	}

	recordTrendCatDelta := func(bucketKey string, alloc map[string]int64, isRefund bool) {
		bm := trendCatAgg[bucketKey]
		if bm == nil {
			bm = make(map[string]*priorCatAggEntry)
			trendCatAgg[bucketKey] = bm
		}
		for sliceCat, sliceMinor := range alloc {
			if sliceMinor == 0 {
				continue
			}
			if opts.FilterCategory != "" && !matchesCategoryFilter(sliceCat, opts.FilterCategory) {
				continue
			}
			lowKey := strings.ToLower(sliceCat)
			entry := bm[lowKey]
			if entry == nil {
				entry = &priorCatAggEntry{category: sliceCat}
				bm[lowKey] = entry
			}
			if isRefund {
				entry.confirmed += sliceMinor
			} else {
				entry.gross += sliceMinor
			}
		}
	}

	recordDailyPoint := func(isoDate string, netDelta int64) {
		if !includeDailyNet || len(isoDate) < 10 {
			return
		}
		dateKey := isoDate[:10]
		pt := dailyAgg[dateKey]
		if pt == nil {
			pt = &SpendingDailyPointDTO{Date: dateKey}
			dailyAgg[dateKey] = pt
		}
		pt.NetSpendMinor += netDelta
		pt.ItemCount++
	}

	availCatMap := make(map[string]string)
	availTagSet := make(map[string]struct{})
	hasUntagged := false
	catAgg := make(map[string]*CategorySpendingDTO)
	tagAgg := make(map[string]*TagSpendingDTO)
	var untaggedEntry *TagSpendingDTO
	var items []SpendingItemDTO
	var confirmedByExp map[string]int64
	var pendingByExp map[string]int64
	if opts.IncludeItems {
		items = make([]SpendingItemDTO, 0)
		confirmedByExp = make(map[string]int64)
		pendingByExp = make(map[string]int64)
	}

	ensureCat := func(cat string) *CategorySpendingDTO {
		key := strings.ToLower(cat)
		entry, ok := catAgg[key]
		if !ok {
			entry = &CategorySpendingDTO{Category: cat}
			catAgg[key] = entry
		}
		return entry
	}
	ensureTag := func(tag string) *TagSpendingDTO {
		entry, ok := tagAgg[tag]
		if !ok {
			entry = &TagSpendingDTO{Tag: tag}
			tagAgg[tag] = entry
		}
		return entry
	}
	ensureUntagged := func() *TagSpendingDTO {
		if untaggedEntry == nil {
			untaggedEntry = &TagSpendingDTO{Tag: "No tag", Untagged: true}
		}
		return untaggedEntry
	}

	matchesRowDate := func(isoDate string) bool {
		if len(opts.MonthSet) > 0 {
			ym, ok := extractYearMonth(isoDate)
			if !ok {
				return false
			}
			_, match := opts.MonthSet[ym]
			return match
		}
		return opts.Period.MatchesDate(isoDate)
	}

	var gross, confirmed, pending int64
	var sharedPersonal SpendingSharedPersonalDTO
	var fixedVariable SpendingFixedVariableDTO
	merchantAgg := make(map[string]*merchantAggEntry)
	for _, exp := range exps {
		if exp.DeletedAt.Valid {
			continue
		}
		if opts.ExcludePersonal && exp.SplitMode == string(ledger.SplitPersonal) {
			continue
		}
		inPeriod := matchesRowDate(exp.ExpenseDate)
		inPriorPeriod := hasPriorPeriod && priorPeriod.MatchesDate(exp.ExpenseDate)
		expYM, hasExpYM := extractYearMonth(exp.ExpenseDate)
		inPaceWindow := isCurrentMonth && hasExpYM && paceWindowStart != "" && expYM >= paceWindowStart && expYM <= paceWindowEnd
		needsPriorActivityScan := isCurrentMonth && hasExpYM && expYM < opts.Period.Key
		var trendBucket *SpendingTrendBucketDTO
		if opts.IncludeTrends {
			if bk, ok := trendBucketKeyForDate(opts.Period.Period, exp.ExpenseDate); ok {
				trendBucket = trendByKey[bk]
			}
		}
		if !inPeriod && trendBucket == nil && !inPriorPeriod && !inPaceWindow && !needsPriorActivityScan {
			continue
		}

		contrib, ok := resolveExpenseContribution(exp, itemsByExp[exp.ID], opts, canonicalCat)
		if !ok {
			continue
		}

		if needsPriorActivityScan && (earliestActiveMonthBeforeCurrent == "" || expYM < earliestActiveMonthBeforeCurrent) {
			earliestActiveMonthBeforeCurrent = expYM
		}

		if inPeriod {
			for sliceCat, sliceMinor := range contrib.alloc {
				if sliceMinor == 0 {
					continue
				}
				lowCat := strings.ToLower(sliceCat)
				if _, exists := availCatMap[lowCat]; !exists {
					availCatMap[lowCat] = sliceCat
				}
			}
			if len(contrib.tags) == 0 {
				hasUntagged = true
			} else {
				for _, tag := range contrib.tags {
					availTagSet[tag] = struct{}{}
				}
			}
		}

		matchesTag := matchesSpendingTagFilter(contrib.tags, opts.FilterTag, opts.FilterUntagged)
		if inPriorPeriod && matchesTag {
			recordPriorCategoryDelta(priorCatAgg, contrib.alloc, false)
		}

		if !matchesAnyCategorySlice(contrib.alloc, opts.FilterCategory) || !matchesTag {
			continue
		}

		matchedMinor := contrib.amountMinor
		if opts.FilterCategory != "" {
			matchedMinor = matchedCategorySliceAmount(contrib.alloc, opts.FilterCategory)
		}

		if inPaceWindow {
			paceWindowNet[expYM] += matchedMinor
		}
		if trendBucket != nil {
			trendBucket.GrossSpendMinor += matchedMinor
			recordTrendCatDelta(trendBucket.Key, contrib.alloc, false)
		}
		if !inPeriod {
			continue
		}

		gross += matchedMinor
		recordDailyPoint(exp.ExpenseDate, matchedMinor)
		if includeWrapped {
			wrappedExpenseCount++
			if hasExpYM {
				wrappedMonthNet[expYM] += matchedMinor
			}
			if wrappedMemberAgg != nil {
				isPersonalExp := exp.SplitMode == string(ledger.SplitPersonal)
				expMemberMap := scaleMemberMapForFilter(opts.Scope, opts.CallerID, opts.OwedByExp[exp.ID], contrib.amountMinor, matchedMinor, opts.FilterCategory != "")
				accumulateExpenseMembers(wrappedMemberAgg, expMemberMap, isPersonalExp, opts.Scope, opts.CallerID, opts.MemberNames)
			}
			expCatLabel := matchedCategoryDisplay(contrib.alloc, opts.FilterCategory, contrib.category)
			if isBetterBiggestExpense(wrappedBiggest, matchedMinor, exp.ExpenseDate, exp.ID) {
				wrappedBiggest = &SpendingWrappedExpenseDTO{
					ExpenseID:   exp.ID,
					Date:        exp.ExpenseDate,
					Payee:       exp.Payee,
					Description: exp.Description,
					Category:    expCatLabel,
					AmountMinor: matchedMinor,
				}
			}
		}
		isPersonal := exp.SplitMode == string(ledger.SplitPersonal)
		accumulateSharedPersonalExpense(&sharedPersonal, isPersonal, matchedMinor)
		isFixed := isRecurringExpense(exp)
		accumulateFixedVariableExpense(&fixedVariable, isFixed, matchedMinor)
		mKey, mDisplay, mFromPayee := resolveMerchantIdentity(exp.Payee, exp.Description)
		mEntry := ensureMerchantAgg(merchantAgg, mKey)
		mEntry.gross += matchedMinor
		mEntry.visitCount++
		if mFromPayee {
			recordMerchantName(&mEntry.expPayeeNames, mDisplay)
		} else {
			recordMerchantName(&mEntry.expDescNames, mDisplay)
		}

		for sliceCat, sliceMinor := range contrib.alloc {
			if sliceMinor == 0 {
				continue
			}
			if opts.FilterCategory != "" && !matchesCategoryFilter(sliceCat, opts.FilterCategory) {
				continue
			}
			ensureCat(sliceCat).GrossSpendMinor += sliceMinor
		}
		if len(contrib.tags) == 0 {
			ensureUntagged().GrossSpendMinor += matchedMinor
		} else {
			for _, tag := range contrib.tags {
				ensureTag(tag).GrossSpendMinor += matchedMinor
			}
		}

		if opts.IncludeItems {
			origAmt, origCurr, fxRate, _, _ := fxFieldsFromSQL(
				exp.OriginalAmountMinor, exp.OriginalCurrency, exp.FxRate, exp.FxRateDate, exp.FxSource,
			)
			curr := strings.TrimSpace(exp.Currency)
			if curr == "" {
				curr = groupCurrency
			}
			itemTags := contrib.tags
			if itemTags == nil {
				itemTags = []string{}
			}
			var filteredMinor int64
			if opts.FilterCategory != "" && matchedMinor != contrib.amountMinor {
				filteredMinor = matchedMinor
			}
			var totalMinorPtr *int64
			if opts.Scope == SpendingScopeMyShare && contrib.totalAmountMinor != contrib.amountMinor {
				tot := contrib.totalAmountMinor
				totalMinorPtr = &tot
			}
			items = append(items, SpendingItemDTO{
				Kind:                  "expense",
				ID:                    exp.ID,
				ExpenseID:             exp.ID,
				Date:                  exp.ExpenseDate,
				Payee:                 exp.Payee,
				MerchantKey:           mKey,
				Description:           exp.Description,
				Icon:                  exp.Icon,
				Category:              contrib.category,
				CategoryBreakdown:     categorySlicesToDTO(contrib.alloc, contrib.category),
				FilteredCategoryMinor: filteredMinor,
				Tags:                  itemTags,
				AmountMinor:           contrib.amountMinor,
				TotalAmountMinor:      totalMinorPtr,
				Currency:              curr,
				OriginalAmountMinor:   origAmt,
				OriginalCurrency:      origCurr,
				FXRate:                fxRate,
				PaidByUserID:          exp.PaidByUserID,
				PaidByName:            opts.MemberNames[exp.PaidByUserID],
				CreatedAt:             exp.CreatedAt,
			})
		}
	}

	for _, r := range refunds {
		if r.DeletedAt.Valid {
			continue
		}
		inPeriod := matchesRowDate(r.RefundDate)
		inPriorPeriod := hasPriorPeriod && priorPeriod.MatchesDate(r.RefundDate)
		rYM, hasRYM := extractYearMonth(r.RefundDate)
		inPaceWindow := isCurrentMonth && hasRYM && paceWindowStart != "" && rYM >= paceWindowStart && rYM <= paceWindowEnd
		needsPriorActivityScan := isCurrentMonth && hasRYM && rYM < opts.Period.Key
		var trendBucket *SpendingTrendBucketDTO
		if opts.IncludeTrends {
			if bk, ok := trendBucketKeyForDate(opts.Period.Period, r.RefundDate); ok {
				trendBucket = trendByKey[bk]
			}
		}
		if !inPeriod && trendBucket == nil && !inPriorPeriod && !inPaceWindow && !needsPriorActivityScan {
			continue
		}

		parent, hasParent := expByID[r.ExpenseID]
		if opts.ExcludePersonal && hasParent && parent.SplitMode == string(ledger.SplitPersonal) {
			continue
		}
		contrib, ok := resolveRefundContribution(r, parent, hasParent, itemsByExp[r.ExpenseID], opts, canonicalCat)
		if !ok {
			continue
		}

		if needsPriorActivityScan && r.Status == string(ledger.RefundConfirmed) && (earliestActiveMonthBeforeCurrent == "" || rYM < earliestActiveMonthBeforeCurrent) {
			earliestActiveMonthBeforeCurrent = rYM
		}

		if inPeriod {
			for sliceCat, sliceMinor := range contrib.alloc {
				if sliceMinor == 0 {
					continue
				}
				lowCat := strings.ToLower(sliceCat)
				if _, exists := availCatMap[lowCat]; !exists {
					availCatMap[lowCat] = sliceCat
				}
			}
			if len(contrib.tags) == 0 {
				hasUntagged = true
			} else {
				for _, tag := range contrib.tags {
					availTagSet[tag] = struct{}{}
				}
			}
		}

		matchesTag := matchesSpendingTagFilter(contrib.tags, opts.FilterTag, opts.FilterUntagged)
		if inPriorPeriod && r.Status == string(ledger.RefundConfirmed) && matchesTag {
			recordPriorCategoryDelta(priorCatAgg, contrib.alloc, true)
		}

		if !matchesAnyCategorySlice(contrib.alloc, opts.FilterCategory) || !matchesTag {
			continue
		}

		matchedMinor := contrib.amountMinor
		if opts.FilterCategory != "" {
			matchedMinor = matchedCategorySliceAmount(contrib.alloc, opts.FilterCategory)
		}

		if inPaceWindow && r.Status == string(ledger.RefundConfirmed) {
			paceWindowNet[rYM] -= matchedMinor
		}
		if trendBucket != nil {
			if r.Status == string(ledger.RefundConfirmed) {
				trendBucket.ConfirmedRefundsMinor += matchedMinor
				recordTrendCatDelta(trendBucket.Key, contrib.alloc, true)
			} else if r.Status == string(ledger.RefundPending) {
				trendBucket.PendingRefundsMinor += matchedMinor
			}
		}
		if !inPeriod {
			continue
		}

		isPersonal := hasParent && parent.SplitMode == string(ledger.SplitPersonal)
		isFixed := hasParent && isRecurringExpense(parent)
		var mKey, mDisplay string
		var mFromPayee bool
		if hasParent {
			mKey, mDisplay, mFromPayee = resolveMerchantIdentity(parent.Payee, parent.Description)
		} else {
			mKey, mDisplay, mFromPayee = resolveMerchantIdentity("", r.Description)
		}

		if r.Status == string(ledger.RefundConfirmed) {
			confirmed += matchedMinor
			recordDailyPoint(r.RefundDate, -matchedMinor)
			if includeWrapped {
				wrappedConfirmedRefundCount++
				if hasRYM {
					wrappedMonthNet[rYM] -= matchedMinor
				}
				if wrappedMemberAgg != nil {
					refMemberMap := scaleMemberMapForFilter(opts.Scope, opts.CallerID, refundModelToDomain(r).CreditedByUser, contrib.amountMinor, matchedMinor, opts.FilterCategory != "")
					accumulateRefundMembers(wrappedMemberAgg, refMemberMap, isPersonal, r.Status, opts.Scope, opts.CallerID, opts.MemberNames)
				}
			}
			accumulateSharedPersonalRefund(&sharedPersonal, isPersonal, r.Status, matchedMinor)
			accumulateFixedVariableRefund(&fixedVariable, isFixed, r.Status, matchedMinor)
			mEntry := ensureMerchantAgg(merchantAgg, mKey)
			mEntry.confirmed += matchedMinor
			mEntry.refundCount++
			if mFromPayee {
				recordMerchantName(&mEntry.refPayeeNames, mDisplay)
			} else {
				recordMerchantName(&mEntry.refDescNames, mDisplay)
			}
			for sliceCat, sliceMinor := range contrib.alloc {
				if sliceMinor == 0 {
					continue
				}
				if opts.FilterCategory != "" && !matchesCategoryFilter(sliceCat, opts.FilterCategory) {
					continue
				}
				ensureCat(sliceCat).ConfirmedRefundsMinor += sliceMinor
			}
			if len(contrib.tags) == 0 {
				ensureUntagged().ConfirmedRefundsMinor += matchedMinor
			} else {
				for _, tag := range contrib.tags {
					ensureTag(tag).ConfirmedRefundsMinor += matchedMinor
				}
			}
			if opts.IncludeItems {
				confirmedByExp[r.ExpenseID] += matchedMinor
			}
		} else if r.Status == string(ledger.RefundPending) {
			pending += matchedMinor
			accumulateSharedPersonalRefund(&sharedPersonal, isPersonal, r.Status, matchedMinor)
			accumulateFixedVariableRefund(&fixedVariable, isFixed, r.Status, matchedMinor)
			mEntry := ensureMerchantAgg(merchantAgg, mKey)
			mEntry.pending += matchedMinor
			mEntry.refundCount++
			if mFromPayee {
				recordMerchantName(&mEntry.refPayeeNames, mDisplay)
			} else {
				recordMerchantName(&mEntry.refDescNames, mDisplay)
			}
			for sliceCat, sliceMinor := range contrib.alloc {
				if sliceMinor == 0 {
					continue
				}
				if opts.FilterCategory != "" && !matchesCategoryFilter(sliceCat, opts.FilterCategory) {
					continue
				}
				ensureCat(sliceCat).PendingRefundsMinor += sliceMinor
			}
			if len(contrib.tags) == 0 {
				ensureUntagged().PendingRefundsMinor += matchedMinor
			} else {
				for _, tag := range contrib.tags {
					ensureTag(tag).PendingRefundsMinor += matchedMinor
				}
			}
			if opts.IncludeItems {
				pendingByExp[r.ExpenseID] += matchedMinor
			}
		}

		if opts.IncludeItems && (r.Status == string(ledger.RefundConfirmed) || r.Status == string(ledger.RefundPending)) {
			curr := strings.TrimSpace(r.Currency)
			if curr == "" {
				curr = groupCurrency
			}
			itemTags := contrib.tags
			if itemTags == nil {
				itemTags = []string{}
			}
			var parentDesc, parentDate, parentIcon string
			parentDeleted := false
			if hasParent {
				parentDesc = expenseDisplayTitle(parent.Payee, parent.Description)
				parentDate = parent.ExpenseDate
				parentIcon = parent.Icon
				parentDeleted = parent.DeletedAt.Valid
			}
			var filteredMinor int64
			if opts.FilterCategory != "" && matchedMinor != contrib.amountMinor {
				filteredMinor = matchedMinor
			}
			var totalMinorPtr *int64
			if opts.Scope == SpendingScopeMyShare && contrib.totalAmountMinor != contrib.amountMinor {
				tot := contrib.totalAmountMinor
				totalMinorPtr = &tot
			}
			items = append(items, SpendingItemDTO{
				Kind:                  "refund",
				ID:                    r.ID,
				ExpenseID:             r.ExpenseID,
				Date:                  r.RefundDate,
				MerchantKey:           mKey,
				Description:           r.Description,
				ParentDescription:     parentDesc,
				ParentDate:            parentDate,
				ParentDeleted:         parentDeleted,
				Icon:                  parentIcon,
				Category:              contrib.category,
				CategoryBreakdown:     categorySlicesToDTO(contrib.alloc, contrib.category),
				FilteredCategoryMinor: filteredMinor,
				Tags:                  itemTags,
				AmountMinor:           contrib.amountMinor,
				TotalAmountMinor:      totalMinorPtr,
				Currency:              curr,
				PaidByUserID:          r.ReceivedByUserID,
				PaidByName:            opts.MemberNames[r.ReceivedByUserID],
				RefundStatus:          r.Status,
				CreatedAt:             r.CreatedAt,
			})
		}
	}

	if opts.IncludeTrends {
		for i := range trendBuckets {
			trendBuckets[i].NetSpendMinor = trendBuckets[i].GrossSpendMinor - trendBuckets[i].ConfirmedRefundsMinor
			if bm := trendCatAgg[trendBuckets[i].Key]; len(bm) > 0 {
				catMap := make(map[string]int64, len(bm))
				for _, ce := range bm {
					net := ce.gross - ce.confirmed
					if net != 0 {
						catMap[ce.category] = net
					}
				}
				if len(catMap) > 0 {
					trendBuckets[i].ByCategoryNet = catMap
				}
			}
		}
	}

	if opts.IncludeItems {
		for i := range items {
			if items[i].Kind == "expense" {
				items[i].ConfirmedRefundsMinor = confirmedByExp[items[i].ID]
				items[i].PendingRefundsMinor = pendingByExp[items[i].ID]
			}
		}
		slices.SortFunc(items, func(a, b SpendingItemDTO) int {
			if a.Date != b.Date {
				return strings.Compare(b.Date, a.Date)
			}
			if a.CreatedAt != b.CreatedAt {
				return strings.Compare(b.CreatedAt, a.CreatedAt)
			}
			return strings.Compare(b.ID, a.ID)
		})
	}

	availableCategories := make([]string, 0, len(availCatMap))
	for _, c := range availCatMap {
		availableCategories = append(availableCategories, c)
	}
	slices.SortFunc(availableCategories, func(a, b string) int {
		idxA, okA := groupCatIndex[strings.ToLower(a)]
		idxB, okB := groupCatIndex[strings.ToLower(b)]
		if okA && okB {
			return idxA - idxB
		}
		if okA {
			return -1
		}
		if okB {
			return 1
		}
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})

	availableTags := make([]string, 0, len(availTagSet))
	for tag := range availTagSet {
		availableTags = append(availableTags, tag)
	}
	slices.Sort(availableTags)

	byCategory := make([]CategorySpendingDTO, 0, len(catAgg))
	for _, entry := range catAgg {
		entry.NetSpendMinor = entry.GrossSpendMinor - entry.ConfirmedRefundsMinor
		if hasPriorPeriod {
			var priorNet int64
			if pe, ok := priorCatAgg[strings.ToLower(entry.Category)]; ok {
				priorNet = pe.gross - pe.confirmed
			}
			delta := entry.NetSpendMinor - priorNet
			entry.PriorNetMinor = &priorNet
			entry.DeltaMinor = &delta
		}
		byCategory = append(byCategory, *entry)
	}
	slices.SortFunc(byCategory, func(a, b CategorySpendingDTO) int {
		if a.NetSpendMinor != b.NetSpendMinor {
			if a.NetSpendMinor > b.NetSpendMinor {
				return -1
			}
			return 1
		}
		if a.GrossSpendMinor != b.GrossSpendMinor {
			if a.GrossSpendMinor > b.GrossSpendMinor {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Category), strings.ToLower(b.Category))
	})

	var categoryMovers []SpendingCategoryMoverDTO
	if hasPriorPeriod && opts.FilterCategory == "" {
		categoryMovers = buildCategoryMovers(catAgg, priorCatAgg)
	}

	netSpend := gross - confirmed
	var pace *SpendingPaceDTO
	if isCurrentMonth {
		daysElapsed := now.Day()
		daysInMonth := time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
		var dailyAvg, projected int64
		if netSpend > 0 {
			dailyAvg = roundHalfAwayFromZeroDiv(netSpend, int64(daysElapsed))
			projected = roundHalfAwayFromZeroMulDiv(netSpend, int64(daysInMonth), int64(daysElapsed))
		}
		var rollingMonths int
		var rollingAvg, deltaVsAvg int64
		if earliestActiveMonthBeforeCurrent != "" && len(paceMonths) > 0 {
			rollingSum := new(big.Int)
			for i := len(paceMonths) - 1; i >= 0; i-- {
				ym := paceMonths[i]
				if ym < earliestActiveMonthBeforeCurrent {
					break
				}
				rollingMonths++
				rollingSum.Add(rollingSum, big.NewInt(paceWindowNet[ym]))
			}
			if rollingMonths > 0 {
				rollingAvg = roundHalfAwayFromZeroBigDiv(rollingSum, int64(rollingMonths))
				deltaVsAvg = projected - rollingAvg
			}
		}
		pace = &SpendingPaceDTO{
			DaysElapsed:       daysElapsed,
			DaysInMonth:       daysInMonth,
			DailyAvgMinor:     dailyAvg,
			ProjectedNetMinor: projected,
			RollingAvgMinor:   rollingAvg,
			RollingAvgMonths:  rollingMonths,
			DeltaVsAvgMinor:   deltaVsAvg,
		}
	}

	var insights *SpendingInsightsDTO
	if len(categoryMovers) > 0 || pace != nil {
		insights = &SpendingInsightsDTO{
			CategoryMovers: categoryMovers,
			Pace:           pace,
		}
		if hasPriorPeriod {
			insights.PriorPeriodLabel = priorPeriod.Label
		}
	}

	byTagCap := len(tagAgg)
	if untaggedEntry != nil {
		byTagCap++
	}
	byTag := make([]TagSpendingDTO, 0, byTagCap)
	for _, entry := range tagAgg {
		entry.NetSpendMinor = entry.GrossSpendMinor - entry.ConfirmedRefundsMinor
		byTag = append(byTag, *entry)
	}
	if untaggedEntry != nil {
		untaggedEntry.NetSpendMinor = untaggedEntry.GrossSpendMinor - untaggedEntry.ConfirmedRefundsMinor
		byTag = append(byTag, *untaggedEntry)
	}
	slices.SortFunc(byTag, func(a, b TagSpendingDTO) int {
		if a.Untagged != b.Untagged {
			if a.Untagged {
				return 1
			}
			return -1
		}
		return strings.Compare(a.Tag, b.Tag)
	})

	activeCategory := ""
	if opts.FilterCategory != "" {
		lowFilter := strings.ToLower(opts.FilterCategory)
		if canon, ok := groupCatCanonical[lowFilter]; ok {
			activeCategory = canon
		} else if avail, ok := availCatMap[lowFilter]; ok {
			activeCategory = avail
		} else {
			activeCategory = opts.FilterCategory
		}
	}

	finalizeSharedPersonal(&sharedPersonal)
	finalizeFixedVariable(&fixedVariable)
	topMerchants := finalizeTopMerchants(merchantAgg)

	var dailyNet []SpendingDailyPointDTO
	if includeDailyNet && len(dailyAgg) > 0 {
		dailyNet = make([]SpendingDailyPointDTO, 0, len(dailyAgg))
		for _, pt := range dailyAgg {
			dailyNet = append(dailyNet, *pt)
		}
		slices.SortFunc(dailyNet, func(a, b SpendingDailyPointDTO) int {
			return strings.Compare(a.Date, b.Date)
		})
	}

	var wrapped *SpendingWrappedDTO
	if includeWrapped && (wrappedExpenseCount > 0 || wrappedConfirmedRefundCount > 0) {
		var wrappedMembers []SpendingMemberShareDTO
		if wrappedMemberAgg != nil {
			wrappedMembers = finalizeMemberShares(wrappedMemberAgg)
		}
		wrapped = &SpendingWrappedDTO{
			BiggestExpense:             wrappedBiggest,
			MostVisitedMerchant:        pickMostVisitedMerchant(merchantAgg),
			HighestSpendMonth:          pickHighestSpendMonth(wrappedMonthNet),
			TotalRefundsRecoveredMinor: confirmed,
			ExpenseCount:               wrappedExpenseCount,
			RefundCount:                wrappedConfirmedRefundCount,
			ByMember:                   wrappedMembers,
		}
	}

	return SpendingSummaryDTO{
		GroupID:               group.ID,
		Month:                 opts.Period.Key,
		Period:                string(opts.Period.Period),
		PeriodLabel:           opts.Period.Label,
		FromDate:              fromDate,
		ToDate:                toDate,
		Scope:                 string(opts.Scope),
		ActiveCategory:        activeCategory,
		ActiveTag:             opts.FilterTag,
		ActiveUntagged:        opts.FilterUntagged,
		InvolvedOnly:          opts.Involvement != nil && opts.Scope != SpendingScopeMyShare,
		AvailableCategories:   availableCategories,
		AvailableTags:         availableTags,
		HasUntagged:           hasUntagged,
		GrossSpendMinor:       gross,
		ConfirmedRefundsMinor: confirmed,
		NetSpendMinor:         netSpend,
		PendingRefundsMinor:   pending,
		SharedVsPersonal:      &sharedPersonal,
		FixedVsVariable:       &fixedVariable,
		TopMerchants:          topMerchants,
		Insights:              insights,
		DailyNet:              dailyNet,
		Wrapped:               wrapped,
		ByCategory:            byCategory,
		ByTag:                 byTag,
		Trends:                trendBuckets,
		Items:                 items,
	}
}

// SpendingSharedPersonalDTO breaks down spending totals between shared expenses and
// personal (split_mode == "personal") expenses in exact integer minor units.
// Reusable across Tags (#351), Insights (#355), and future analytics views.
type SpendingSharedPersonalDTO struct {
	SharedGrossMinor              int64 `json:"shared_gross_minor"`
	SharedConfirmedRefundsMinor   int64 `json:"shared_confirmed_refunds_minor"`
	SharedNetMinor                int64 `json:"shared_net_minor"`
	SharedPendingRefundsMinor     int64 `json:"shared_pending_refunds_minor"`
	PersonalGrossMinor            int64 `json:"personal_gross_minor"`
	PersonalConfirmedRefundsMinor int64 `json:"personal_confirmed_refunds_minor"`
	PersonalNetMinor              int64 `json:"personal_net_minor"`
	PersonalPendingRefundsMinor   int64 `json:"personal_pending_refunds_minor"`
}

// SpendingMemberShareDTO reports a single member's spending share using exact integer minor units
// (owed_minor minus CreditedByUser[userID], split across shared and personal expenses).
// Reusable across Tags (#351), Insights (#355), and future analytics views.
type SpendingMemberShareDTO struct {
	UserID                string `json:"user_id"`
	Name                  string `json:"name"`
	GrossSpendMinor       int64  `json:"gross_spend_minor"`
	ConfirmedRefundsMinor int64  `json:"confirmed_refunds_minor"`
	NetSpendMinor         int64  `json:"net_spend_minor"`
	PendingRefundsMinor   int64  `json:"pending_refunds_minor"`
	SharedNetMinor        int64  `json:"shared_net_minor"`
	PersonalNetMinor      int64  `json:"personal_net_minor"`
}

// SpendingTagOverviewDTO summarizes all-time spending totals, counts, and date span for a single tag
// (or the untagged bucket).
type SpendingTagOverviewDTO struct {
	Tag                   string `json:"tag"`
	Untagged              bool   `json:"untagged,omitempty" doc:"True for the aggregate bucket of expenses and refunds with no tags"`
	GrossSpendMinor       int64  `json:"gross_spend_minor"`
	ConfirmedRefundsMinor int64  `json:"confirmed_refunds_minor"`
	NetSpendMinor         int64  `json:"net_spend_minor"`
	PendingRefundsMinor   int64  `json:"pending_refunds_minor"`
	ExpenseCount          int    `json:"expense_count"`
	RefundCount           int    `json:"refund_count"`
	FirstDate             string `json:"first_date,omitempty" doc:"Earliest active expense or refund date (YYYY-MM-DD) under this tag"`
	LastDate              string `json:"last_date,omitempty" doc:"Latest active expense or refund date (YYYY-MM-DD) under this tag"`
}

// SpendingTagsResponseDTO returns the all-time tag directory and optional detailed breakdown for a selected tag.
type SpendingTagsResponseDTO struct {
	GroupID               string                     `json:"group_id"`
	Scope                 string                     `json:"scope" enum:"group,my_share"`
	Tags                  []SpendingTagOverviewDTO   `json:"tags"`
	SelectedTag           string                     `json:"selected_tag,omitempty"`
	Untagged              bool                       `json:"untagged,omitempty"`
	FromDate              string                     `json:"from_date,omitempty"`
	ToDate                string                     `json:"to_date,omitempty"`
	GrossSpendMinor       int64                      `json:"gross_spend_minor"`
	ConfirmedRefundsMinor int64                      `json:"confirmed_refunds_minor"`
	NetSpendMinor         int64                      `json:"net_spend_minor"`
	PendingRefundsMinor   int64                      `json:"pending_refunds_minor"`
	SharedVsPersonal      *SpendingSharedPersonalDTO `json:"shared_vs_personal,omitempty"`
	Wrapped               *SpendingWrappedDTO        `json:"wrapped,omitempty" doc:"Notable highlights for the selected tag or untagged bucket (by_member omitted since top-level by_member is already present)"`
	ByCategory            []CategorySpendingDTO      `json:"by_category"`
	ByMember              []SpendingMemberShareDTO   `json:"by_member"`
	Items                 []SpendingItemDTO          `json:"items,omitempty"`
}

// SpendingTagsAggregationOptions configures all-time tag directory and selected-tag detail aggregation.
type SpendingTagsAggregationOptions struct {
	Scope          SpendingScope
	CallerID       string
	OwedByExp      map[string]map[string]int64
	MemberNames    map[string]string
	SelectedTag    string
	SelectUntagged bool
	IncludeItems   bool
}

func accumulateSharedPersonalExpense(sp *SpendingSharedPersonalDTO, isPersonal bool, amountMinor int64) {
	if isPersonal {
		sp.PersonalGrossMinor += amountMinor
	} else {
		sp.SharedGrossMinor += amountMinor
	}
}

func accumulateSharedPersonalRefund(sp *SpendingSharedPersonalDTO, isPersonal bool, refundStatus string, amountMinor int64) {
	if refundStatus == string(ledger.RefundConfirmed) {
		if isPersonal {
			sp.PersonalConfirmedRefundsMinor += amountMinor
		} else {
			sp.SharedConfirmedRefundsMinor += amountMinor
		}
	} else if refundStatus == string(ledger.RefundPending) {
		if isPersonal {
			sp.PersonalPendingRefundsMinor += amountMinor
		} else {
			sp.SharedPendingRefundsMinor += amountMinor
		}
	}
}

func finalizeSharedPersonal(sp *SpendingSharedPersonalDTO) {
	sp.SharedNetMinor = sp.SharedGrossMinor - sp.SharedConfirmedRefundsMinor
	sp.PersonalNetMinor = sp.PersonalGrossMinor - sp.PersonalConfirmedRefundsMinor
}

const (
	maxTopMerchants            = 8
	unknownMerchantKey         = "unknown"
	unknownMerchantDisplayName = "Unknown"
)

// SpendingFixedVariableDTO breaks down spending totals between fixed expenses
// (linked to a recurring rule) and variable expenses in exact integer minor units.
type SpendingFixedVariableDTO struct {
	FixedGrossMinor               int64 `json:"fixed_gross_minor"`
	FixedConfirmedRefundsMinor    int64 `json:"fixed_confirmed_refunds_minor"`
	FixedNetMinor                 int64 `json:"fixed_net_minor"`
	FixedPendingRefundsMinor      int64 `json:"fixed_pending_refunds_minor"`
	VariableGrossMinor            int64 `json:"variable_gross_minor"`
	VariableConfirmedRefundsMinor int64 `json:"variable_confirmed_refunds_minor"`
	VariableNetMinor              int64 `json:"variable_net_minor"`
	VariablePendingRefundsMinor   int64 `json:"variable_pending_refunds_minor"`
}

// SpendingMerchantDTO aggregates spending and refund totals for a normalized merchant key.
type SpendingMerchantDTO struct {
	MerchantKey           string `json:"merchant_key"`
	DisplayName           string `json:"display_name"`
	GrossSpendMinor       int64  `json:"gross_spend_minor"`
	ConfirmedRefundsMinor int64  `json:"confirmed_refunds_minor"`
	NetSpendMinor         int64  `json:"net_spend_minor"`
	PendingRefundsMinor   int64  `json:"pending_refunds_minor"`
	VisitCount            int    `json:"visit_count"`
	RefundCount           int    `json:"refund_count"`
	AvgExpenseMinor       int64  `json:"avg_expense_minor"`
}

func isRecurringExpense(exp sqlc.Expense) bool {
	return exp.RecurringRuleID.Valid && strings.TrimSpace(exp.RecurringRuleID.String) != ""
}

func accumulateFixedVariableExpense(fv *SpendingFixedVariableDTO, isFixed bool, amountMinor int64) {
	if isFixed {
		fv.FixedGrossMinor += amountMinor
	} else {
		fv.VariableGrossMinor += amountMinor
	}
}

func accumulateFixedVariableRefund(fv *SpendingFixedVariableDTO, isFixed bool, refundStatus string, amountMinor int64) {
	if refundStatus == string(ledger.RefundConfirmed) {
		if isFixed {
			fv.FixedConfirmedRefundsMinor += amountMinor
		} else {
			fv.VariableConfirmedRefundsMinor += amountMinor
		}
	} else if refundStatus == string(ledger.RefundPending) {
		if isFixed {
			fv.FixedPendingRefundsMinor += amountMinor
		} else {
			fv.VariablePendingRefundsMinor += amountMinor
		}
	}
}

func finalizeFixedVariable(fv *SpendingFixedVariableDTO) {
	fv.FixedNetMinor = fv.FixedGrossMinor - fv.FixedConfirmedRefundsMinor
	fv.VariableNetMinor = fv.VariableGrossMinor - fv.VariableConfirmedRefundsMinor
}

// roundHalfAwayFromZeroDiv divides numerator by denominator using exact big.Int arithmetic
// with half-away-from-zero rounding. Returns 0 when denominator <= 0.
func roundHalfAwayFromZeroDiv(numerator, denominator int64) int64 {
	if denominator <= 0 {
		return 0
	}
	neg := numerator < 0
	num := new(big.Int).Abs(big.NewInt(numerator))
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

// resolveMerchantIdentity returns (merchantKey, displayName, fromPayee) for a row.
// Prefers non-empty payee over description, normalizing via ledger.NormalizeMerchantKey.
// If NormalizeMerchantKey returns "" (e.g., punctuation-only), falls back deterministically
// to strings.ToLower(strings.TrimSpace(raw)) so distinct symbol labels stay distinct, or
// "unknown" when both payee and description are blank.
func resolveMerchantIdentity(payee, description string) (string, string, bool) {
	p := strings.TrimSpace(payee)
	d := strings.TrimSpace(description)
	raw := p
	fromPayee := p != ""
	if raw == "" {
		raw = d
	}
	if raw == "" {
		return unknownMerchantKey, unknownMerchantDisplayName, false
	}
	key := ledger.NormalizeMerchantKey(raw)
	if key == "" {
		key = strings.ToLower(raw)
	}
	return key, raw, fromPayee
}

type merchantAggEntry struct {
	key           string
	gross         int64
	confirmed     int64
	pending       int64
	visitCount    int
	refundCount   int
	expPayeeNames map[string]int
	expDescNames  map[string]int
	refPayeeNames map[string]int
	refDescNames  map[string]int
}

func recordMerchantName(m *map[string]int, name string) {
	if name == "" {
		return
	}
	if *m == nil {
		*m = make(map[string]int)
	}
	(*m)[name]++
}

func pickPreferredMerchantName(counts map[string]int) string {
	var best string
	bestCount := -1
	bestLen := 0
	for name, count := range counts {
		nameLen := utf8.RuneCountInString(name)
		if best == "" || count > bestCount {
			best = name
			bestCount = count
			bestLen = nameLen
			continue
		}
		if count < bestCount {
			continue
		}
		if nameLen < bestLen {
			best = name
			bestLen = nameLen
			continue
		}
		if nameLen > bestLen {
			continue
		}
		lowBest := strings.ToLower(best)
		lowName := strings.ToLower(name)
		if lowName < lowBest || (lowName == lowBest && name < best) {
			best = name
		}
	}
	return best
}

func (e *merchantAggEntry) displayName() string {
	if len(e.expPayeeNames) > 0 {
		return pickPreferredMerchantName(e.expPayeeNames)
	}
	if len(e.expDescNames) > 0 {
		return pickPreferredMerchantName(e.expDescNames)
	}
	if len(e.refPayeeNames) > 0 {
		return pickPreferredMerchantName(e.refPayeeNames)
	}
	if len(e.refDescNames) > 0 {
		return pickPreferredMerchantName(e.refDescNames)
	}
	return unknownMerchantDisplayName
}

func ensureMerchantAgg(agg map[string]*merchantAggEntry, key string) *merchantAggEntry {
	entry, ok := agg[key]
	if !ok {
		entry = &merchantAggEntry{key: key}
		agg[key] = entry
	}
	return entry
}

func finalizeTopMerchants(agg map[string]*merchantAggEntry) []SpendingMerchantDTO {
	out := make([]SpendingMerchantDTO, 0, len(agg))
	for _, entry := range agg {
		var avg int64
		if entry.visitCount > 0 {
			avg = roundHalfAwayFromZeroDiv(entry.gross, int64(entry.visitCount))
		}
		out = append(out, SpendingMerchantDTO{
			MerchantKey:           entry.key,
			DisplayName:           entry.displayName(),
			GrossSpendMinor:       entry.gross,
			ConfirmedRefundsMinor: entry.confirmed,
			NetSpendMinor:         entry.gross - entry.confirmed,
			PendingRefundsMinor:   entry.pending,
			VisitCount:            entry.visitCount,
			RefundCount:           entry.refundCount,
			AvgExpenseMinor:       avg,
		})
	}
	slices.SortFunc(out, func(a, b SpendingMerchantDTO) int {
		if a.NetSpendMinor != b.NetSpendMinor {
			if a.NetSpendMinor > b.NetSpendMinor {
				return -1
			}
			return 1
		}
		if a.VisitCount != b.VisitCount {
			return b.VisitCount - a.VisitCount
		}
		lowA := strings.ToLower(a.DisplayName)
		lowB := strings.ToLower(b.DisplayName)
		if lowA != lowB {
			return strings.Compare(lowA, lowB)
		}
		if a.DisplayName != b.DisplayName {
			return strings.Compare(a.DisplayName, b.DisplayName)
		}
		return strings.Compare(a.MerchantKey, b.MerchantKey)
	})
	if len(out) > maxTopMerchants {
		out = out[:maxTopMerchants]
	}
	return out
}

func ensureMemberShare(byMember map[string]*SpendingMemberShareDTO, userID string, memberNames map[string]string) *SpendingMemberShareDTO {
	entry, ok := byMember[userID]
	if !ok {
		name := ""
		if memberNames != nil {
			name = strings.TrimSpace(memberNames[userID])
		}
		if name == "" {
			name = "Former member"
		}
		entry = &SpendingMemberShareDTO{
			UserID: userID,
			Name:   name,
		}
		byMember[userID] = entry
	}
	return entry
}

func accumulateExpenseMembers(
	byMember map[string]*SpendingMemberShareDTO,
	owedByUser map[string]int64,
	isPersonal bool,
	scope SpendingScope,
	callerID string,
	memberNames map[string]string,
) {
	addFor := func(userID string, owed int64) {
		if owed == 0 {
			return
		}
		entry := ensureMemberShare(byMember, userID, memberNames)
		entry.GrossSpendMinor += owed
		if isPersonal {
			entry.PersonalNetMinor += owed
		} else {
			entry.SharedNetMinor += owed
		}
	}
	if scope == SpendingScopeMyShare {
		addFor(callerID, owedByUser[callerID])
		return
	}
	for userID, owed := range owedByUser {
		addFor(userID, owed)
	}
}

func accumulateRefundMembers(
	byMember map[string]*SpendingMemberShareDTO,
	creditedByUser map[string]int64,
	isPersonal bool,
	refundStatus string,
	scope SpendingScope,
	callerID string,
	memberNames map[string]string,
) {
	if refundStatus != string(ledger.RefundConfirmed) && refundStatus != string(ledger.RefundPending) {
		return
	}
	addFor := func(userID string, credited int64) {
		if credited == 0 {
			return
		}
		entry := ensureMemberShare(byMember, userID, memberNames)
		if refundStatus == string(ledger.RefundConfirmed) {
			entry.ConfirmedRefundsMinor += credited
			if isPersonal {
				entry.PersonalNetMinor -= credited
			} else {
				entry.SharedNetMinor -= credited
			}
		} else {
			entry.PendingRefundsMinor += credited
		}
	}
	if scope == SpendingScopeMyShare {
		// Always credit the member whose spend was refunded (CreditedByUser), not who received the payout.
		addFor(callerID, creditedByUser[callerID])
		return
	}
	for userID, credited := range creditedByUser {
		addFor(userID, credited)
	}
}

func finalizeMemberShares(byMember map[string]*SpendingMemberShareDTO) []SpendingMemberShareDTO {
	out := make([]SpendingMemberShareDTO, 0, len(byMember))
	for _, entry := range byMember {
		if entry.GrossSpendMinor == 0 && entry.ConfirmedRefundsMinor == 0 && entry.PendingRefundsMinor == 0 {
			continue
		}
		entry.NetSpendMinor = entry.GrossSpendMinor - entry.ConfirmedRefundsMinor
		out = append(out, *entry)
	}
	slices.SortFunc(out, func(a, b SpendingMemberShareDTO) int {
		if a.NetSpendMinor != b.NetSpendMinor {
			if a.NetSpendMinor > b.NetSpendMinor {
				return -1
			}
			return 1
		}
		if a.GrossSpendMinor != b.GrossSpendMinor {
			if a.GrossSpendMinor > b.GrossSpendMinor {
				return -1
			}
			return 1
		}
		nameCmp := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		if nameCmp != 0 {
			return nameCmp
		}
		return strings.Compare(a.UserID, b.UserID)
	})
	return out
}

func expandTagDateBounds(entry *SpendingTagOverviewDTO, isoDate string) {
	dateKey := strings.TrimSpace(isoDate)
	if len(dateKey) > 10 {
		dateKey = dateKey[:10]
	}
	if dateKey == "" {
		return
	}
	if entry.FirstDate == "" || dateKey < entry.FirstDate {
		entry.FirstDate = dateKey
	}
	if entry.LastDate == "" || dateKey > entry.LastDate {
		entry.LastDate = dateKey
	}
}

func uniqueTags(tags []string) []string {
	if len(tags) <= 1 {
		return tags
	}
	seen := make(map[string]struct{}, len(tags))
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out
}

func aggregateSpendingTagsFromRows(
	group sqlc.Group,
	exps []sqlc.Expense,
	itemsByExp map[string][]sqlc.ExpenseItem,
	refunds []sqlc.Refund,
	opts SpendingTagsAggregationOptions,
) SpendingTagsResponseDTO {
	scope := opts.Scope
	if scope == "" {
		scope = SpendingScopeGroup
	}
	opts.Scope = scope

	selectedTag := opts.SelectedTag
	selectUntagged := opts.SelectUntagged
	if selectUntagged {
		selectedTag = ""
	}
	hasSelection := selectUntagged || selectedTag != ""

	baseOpts := SpendingAggregationOptions{
		Period: ResolvedSpendingPeriod{
			Period: SpendingPeriodAllTime,
			Key:    string(SpendingPeriodAllTime),
			Label:  "All Time",
		},
		Scope:              scope,
		CallerID:           opts.CallerID,
		OwedByExp:          opts.OwedByExp,
		FilterTag:          selectedTag,
		FilterUntagged:     selectUntagged,
		IncludeItems:       opts.IncludeItems,
		IncludeTrends:      false,
		SkipWrappedMembers: true,
		MemberNames:        opts.MemberNames,
	}

	expByID := make(map[string]sqlc.Expense, len(exps))
	for _, exp := range exps {
		expByID[exp.ID] = exp
	}

	tagAgg := make(map[string]*SpendingTagOverviewDTO)
	var untaggedEntry *SpendingTagOverviewDTO
	ensureTag := func(tag string) *SpendingTagOverviewDTO {
		entry, ok := tagAgg[tag]
		if !ok {
			entry = &SpendingTagOverviewDTO{Tag: tag}
			tagAgg[tag] = entry
		}
		return entry
	}
	ensureUntagged := func() *SpendingTagOverviewDTO {
		if untaggedEntry == nil {
			untaggedEntry = &SpendingTagOverviewDTO{Tag: "No tag", Untagged: true}
		}
		return untaggedEntry
	}

	var sharedPersonal SpendingSharedPersonalDTO
	memberAgg := make(map[string]*SpendingMemberShareDTO)

	for _, exp := range exps {
		if exp.DeletedAt.Valid {
			continue
		}
		var amountMinor int64
		if scope == SpendingScopeMyShare {
			amountMinor = opts.OwedByExp[exp.ID][opts.CallerID]
			if amountMinor == 0 {
				continue
			}
		} else {
			amountMinor = exp.AmountMinor
		}
		tags := uniqueTags(parseTagsJSON(exp.TagsJson))
		if len(tags) == 0 {
			entry := ensureUntagged()
			entry.GrossSpendMinor += amountMinor
			entry.ExpenseCount++
			expandTagDateBounds(entry, exp.ExpenseDate)
		} else {
			for _, tag := range tags {
				entry := ensureTag(tag)
				entry.GrossSpendMinor += amountMinor
				entry.ExpenseCount++
				expandTagDateBounds(entry, exp.ExpenseDate)
			}
		}
		if hasSelection && matchesSpendingTagFilter(tags, selectedTag, selectUntagged) {
			isPersonal := exp.SplitMode == string(ledger.SplitPersonal)
			accumulateSharedPersonalExpense(&sharedPersonal, isPersonal, amountMinor)
			accumulateExpenseMembers(memberAgg, opts.OwedByExp[exp.ID], isPersonal, scope, opts.CallerID, opts.MemberNames)
		}
	}

	for _, r := range refunds {
		if r.DeletedAt.Valid {
			continue
		}
		if r.Status != string(ledger.RefundConfirmed) && r.Status != string(ledger.RefundPending) {
			continue
		}
		domR := refundModelToDomain(r)
		var amountMinor int64
		if scope == SpendingScopeMyShare {
			amountMinor = domR.CreditedByUser[opts.CallerID]
			if amountMinor == 0 {
				continue
			}
		} else {
			amountMinor = r.AmountMinor
		}
		parent, hasParent := expByID[r.ExpenseID]
		var tags []string
		if hasParent {
			tags = uniqueTags(parseTagsJSON(parent.TagsJson))
		}
		recordRefund := func(entry *SpendingTagOverviewDTO) {
			if r.Status == string(ledger.RefundConfirmed) {
				entry.ConfirmedRefundsMinor += amountMinor
			} else {
				entry.PendingRefundsMinor += amountMinor
			}
			entry.RefundCount++
			expandTagDateBounds(entry, r.RefundDate)
		}
		if len(tags) == 0 {
			recordRefund(ensureUntagged())
		} else {
			for _, tag := range tags {
				recordRefund(ensureTag(tag))
			}
		}
		if hasSelection && matchesSpendingTagFilter(tags, selectedTag, selectUntagged) {
			isPersonal := hasParent && parent.SplitMode == string(ledger.SplitPersonal)
			accumulateSharedPersonalRefund(&sharedPersonal, isPersonal, r.Status, amountMinor)
			accumulateRefundMembers(memberAgg, domR.CreditedByUser, isPersonal, r.Status, scope, opts.CallerID, opts.MemberNames)
		}
	}

	tagCap := len(tagAgg)
	if untaggedEntry != nil {
		tagCap++
	}
	tagsOut := make([]SpendingTagOverviewDTO, 0, tagCap)
	for _, entry := range tagAgg {
		entry.NetSpendMinor = entry.GrossSpendMinor - entry.ConfirmedRefundsMinor
		tagsOut = append(tagsOut, *entry)
	}
	if untaggedEntry != nil {
		untaggedEntry.NetSpendMinor = untaggedEntry.GrossSpendMinor - untaggedEntry.ConfirmedRefundsMinor
		tagsOut = append(tagsOut, *untaggedEntry)
	}
	slices.SortFunc(tagsOut, func(a, b SpendingTagOverviewDTO) int {
		if a.Untagged != b.Untagged {
			if a.Untagged {
				return 1
			}
			return -1
		}
		if a.NetSpendMinor != b.NetSpendMinor {
			if a.NetSpendMinor > b.NetSpendMinor {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Tag, b.Tag)
	})

	resp := SpendingTagsResponseDTO{
		GroupID:    group.ID,
		Scope:      string(scope),
		Tags:       tagsOut,
		ByCategory: []CategorySpendingDTO{},
		ByMember:   []SpendingMemberShareDTO{},
	}

	if !hasSelection {
		return resp
	}

	// Reuse aggregateSpendingFromRows for selected-tag totals, mixed-category slices, and sorted items
	// so every minor-unit invariant stays 100% consistent with GET /spending.
	detail := aggregateSpendingFromRows(group, exps, itemsByExp, refunds, baseOpts)
	finalizeSharedPersonal(&sharedPersonal)

	var fromDate, toDate string
	if selectUntagged && untaggedEntry != nil {
		fromDate = untaggedEntry.FirstDate
		toDate = untaggedEntry.LastDate
	} else if !selectUntagged {
		if entry, ok := tagAgg[selectedTag]; ok {
			fromDate = entry.FirstDate
			toDate = entry.LastDate
		}
	}

	var wrapped *SpendingWrappedDTO
	if detail.Wrapped != nil {
		wCopy := *detail.Wrapped
		wCopy.ByMember = nil
		wrapped = &wCopy
	}

	resp.SelectedTag = selectedTag
	resp.Untagged = selectUntagged
	resp.FromDate = fromDate
	resp.ToDate = toDate
	resp.GrossSpendMinor = detail.GrossSpendMinor
	resp.ConfirmedRefundsMinor = detail.ConfirmedRefundsMinor
	resp.NetSpendMinor = detail.NetSpendMinor
	resp.PendingRefundsMinor = detail.PendingRefundsMinor
	resp.SharedVsPersonal = &sharedPersonal
	resp.Wrapped = wrapped
	resp.ByCategory = detail.ByCategory
	resp.ByMember = finalizeMemberShares(memberAgg)
	if opts.IncludeItems {
		if detail.Items == nil {
			resp.Items = []SpendingItemDTO{}
		} else {
			resp.Items = detail.Items
		}
	}

	return resp
}

func matchedCategoryDisplay(alloc map[string]int64, filterCategory, fallback string) string {
	if filterCategory == "" {
		return fallback
	}
	for sliceCat, sliceMinor := range alloc {
		if sliceMinor != 0 && matchesCategoryFilter(sliceCat, filterCategory) {
			return sliceCat
		}
	}
	return fallback
}

// scaleMemberMapForFilter allocates a category-filtered slice across members proportionally
// to the expense/refund's OwedByExp/CreditedByUser map (matching mixed-receipt my_share
// proportional scaling parity) so wrapped.by_member strictly sums to net_spend_minor.
// Falls back to the unscaled memberMap when empty, when any member weight is negative,
// when no positive weights exist, or on allocation error (e.g. math.MinInt64).
func scaleMemberMapForFilter(
	scope SpendingScope,
	callerID string,
	memberMap map[string]int64,
	totalMinor, matchedMinor int64,
	isFiltered bool,
) map[string]int64 {
	if !isFiltered || matchedMinor == totalMinor {
		return memberMap
	}
	if scope == SpendingScopeMyShare {
		return map[string]int64{callerID: matchedMinor}
	}
	if len(memberMap) == 0 {
		return memberMap
	}
	posWeights := make(map[string]int64, len(memberMap))
	for uid, amt := range memberMap {
		if amt < 0 {
			// Cannot allocate proportionally against mixed-sign weights without flipping intent.
			return memberMap
		}
		if amt > 0 {
			posWeights[uid] = amt
		}
	}
	if len(posWeights) == 0 {
		return memberMap
	}
	scaled, err := ledger.AllocateSignedExactWeights(matchedMinor, posWeights)
	if err != nil {
		return memberMap
	}
	return scaled
}

func isBetterBiggestExpense(current *SpendingWrappedExpenseDTO, amountMinor int64, date, id string) bool {
	if current == nil {
		return true
	}
	if amountMinor != current.AmountMinor {
		return amountMinor > current.AmountMinor
	}
	if date != current.Date {
		return date > current.Date
	}
	return id < current.ExpenseID
}

func pickMostVisitedMerchant(agg map[string]*merchantAggEntry) *SpendingWrappedMerchantDTO {
	var best *merchantAggEntry
	var bestNet int64
	for _, entry := range agg {
		if entry.visitCount <= 0 {
			continue
		}
		net := entry.gross - entry.confirmed
		if best == nil ||
			entry.visitCount > best.visitCount ||
			(entry.visitCount == best.visitCount && net > bestNet) ||
			(entry.visitCount == best.visitCount && net == bestNet && entry.key < best.key) {
			best = entry
			bestNet = net
		}
	}
	if best == nil {
		return nil
	}
	return &SpendingWrappedMerchantDTO{
		MerchantKey:   best.key,
		DisplayName:   best.displayName(),
		VisitCount:    best.visitCount,
		NetSpendMinor: bestNet,
	}
}

func pickHighestSpendMonth(monthNet map[string]int64) *SpendingWrappedMonthDTO {
	if len(monthNet) <= 1 {
		return nil
	}
	var bestMonth string
	var bestNet int64
	hasBest := false
	for ym, net := range monthNet {
		if !hasBest || net > bestNet || (net == bestNet && ym > bestMonth) {
			bestMonth = ym
			bestNet = net
			hasBest = true
		}
	}
	if !hasBest || bestNet <= 0 {
		return nil
	}
	label := bestMonth
	if t, err := time.Parse("2006-01", bestMonth); err == nil {
		label = t.Format("January 2006")
	}
	return &SpendingWrappedMonthDTO{
		Month:         bestMonth,
		Label:         label,
		NetSpendMinor: bestNet,
	}
}
