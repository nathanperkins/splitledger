package api

import (
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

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
	Period         ResolvedSpendingPeriod
	MonthSet       map[string]struct{} // Optional exact YYYY-MM set override (e.g. MCP multi-month ranges)
	Scope          SpendingScope
	CallerID       string
	OwedByExp      map[string]map[string]int64
	Involvement    *spendingInvolvementFilter
	FilterCategory string
	FilterTag      string
	FilterUntagged bool
	IncludeItems   bool
	IncludeTrends  bool
	TrendMonths    int
	Now            time.Time
	MemberNames    map[string]string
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

	var trendBuckets []SpendingTrendBucketDTO
	var trendByKey map[string]*SpendingTrendBucketDTO
	if opts.IncludeTrends {
		trendBuckets, trendByKey = makeTrendBuckets(opts.Period, opts.TrendMonths, minActiveYear, maxActiveYear, activeYears, opts.Now)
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
	for _, exp := range exps {
		if exp.DeletedAt.Valid {
			continue
		}
		inPeriod := matchesRowDate(exp.ExpenseDate)
		var trendBucket *SpendingTrendBucketDTO
		if opts.IncludeTrends {
			if bk, ok := trendBucketKeyForDate(opts.Period.Period, exp.ExpenseDate); ok {
				trendBucket = trendByKey[bk]
			}
		}
		if !inPeriod && trendBucket == nil {
			continue
		}

		contrib, ok := resolveExpenseContribution(exp, itemsByExp[exp.ID], opts, canonicalCat)
		if !ok {
			continue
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

		if !matchesAnyCategorySlice(contrib.alloc, opts.FilterCategory) || !matchesSpendingTagFilter(contrib.tags, opts.FilterTag, opts.FilterUntagged) {
			continue
		}

		matchedMinor := contrib.amountMinor
		if opts.FilterCategory != "" {
			matchedMinor = matchedCategorySliceAmount(contrib.alloc, opts.FilterCategory)
		}

		if trendBucket != nil {
			trendBucket.GrossSpendMinor += matchedMinor
		}
		if !inPeriod {
			continue
		}

		gross += matchedMinor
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
		var trendBucket *SpendingTrendBucketDTO
		if opts.IncludeTrends {
			if bk, ok := trendBucketKeyForDate(opts.Period.Period, r.RefundDate); ok {
				trendBucket = trendByKey[bk]
			}
		}
		if !inPeriod && trendBucket == nil {
			continue
		}

		parent, hasParent := expByID[r.ExpenseID]
		contrib, ok := resolveRefundContribution(r, parent, hasParent, itemsByExp[r.ExpenseID], opts, canonicalCat)
		if !ok {
			continue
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

		if !matchesAnyCategorySlice(contrib.alloc, opts.FilterCategory) || !matchesSpendingTagFilter(contrib.tags, opts.FilterTag, opts.FilterUntagged) {
			continue
		}

		matchedMinor := contrib.amountMinor
		if opts.FilterCategory != "" {
			matchedMinor = matchedCategorySliceAmount(contrib.alloc, opts.FilterCategory)
		}

		if trendBucket != nil {
			if r.Status == string(ledger.RefundConfirmed) {
				trendBucket.ConfirmedRefundsMinor += matchedMinor
			} else if r.Status == string(ledger.RefundPending) {
				trendBucket.PendingRefundsMinor += matchedMinor
			}
		}
		if !inPeriod {
			continue
		}

		if r.Status == string(ledger.RefundConfirmed) {
			confirmed += matchedMinor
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
		NetSpendMinor:         gross - confirmed,
		PendingRefundsMinor:   pending,
		ByCategory:            byCategory,
		ByTag:                 byTag,
		Trends:                trendBuckets,
		Items:                 items,
	}
}
