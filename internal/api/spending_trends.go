package api

import (
	"context"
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
		monthKeys := ledger.ExpandTrailingMonths(period.Key, count)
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

	case SpendingPeriodRolling:
		ranges := ledger.BuildRollingTrendRanges(period.FromDate, period.ToDate, period.RollingDays)
		buckets = make([]SpendingTrendBucketDTO, len(ranges))
		for i, r := range ranges {
			buckets[i] = SpendingTrendBucketDTO{
				Key:         r.Key,
				Label:       r.Label,
				FullLabel:   r.FullLabel,
				Granularity: "range",
			}
			byKey[r.Key] = &buckets[i]
		}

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
	ym, ok := ledger.ExtractYearMonth(isoDate)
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
	case SpendingPeriodRolling:
		priorFrom, priorTo, ok := ledger.ResolvePriorRollingDateBounds(p.RollingDays, p.FromDate)
		if !ok {
			return ResolvedSpendingPeriod{}, false
		}
		return ResolvedSpendingPeriod{
			Period:      SpendingPeriodRolling,
			Key:         fmt.Sprintf("rolling-%dd-%s", p.RollingDays, priorTo),
			Label:       fmt.Sprintf("Prior %d days (%s)", p.RollingDays, ledger.FormatRollingDateRange(priorFrom, priorTo)),
			FromDate:    priorFrom,
			ToDate:      priorTo,
			RollingDays: p.RollingDays,
		}, true
	case SpendingPeriodMonth:
		t := time.Date(p.Year, time.Month(p.Month), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
		if t.Year() < 1 {
			return ResolvedSpendingPeriod{}, false
		}
		fromDate, toDate := ledger.MonthDateBounds(t.Year(), int(t.Month()))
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
		fromDate, toDate := ledger.QuarterDateBounds(prevYear, prevQuarter)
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

func buildCategoryMovers(catAgg map[string]*CategorySpendingDTO, priorCatAgg map[string]*priorCatAggEntry, filterCategories, excludeCategories []string) []SpendingCategoryMoverDTO {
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
		if (len(filterCategories) > 0 || len(excludeCategories) > 0) && !ledger.MatchesSpendingCategoryFilterWithExcludes(category, filterCategories, excludeCategories) {
			return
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
			DeltaPct:        ledger.ComputeDeltaPct(delta, priorNet),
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
		if cmp := ledger.CmpAbsInt64Desc(a.DeltaMinor, b.DeltaMinor); cmp != 0 {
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

func computeSpendingTrendsFromRows(
	group sqlc.Group,
	exps []sqlc.Expense,
	itemsByExp map[string][]sqlc.ExpenseItem,
	refunds []sqlc.Refund,
	owedByExp map[string]map[string]int64,
	endMonth string,
	months int,
	filterCategories []string,
	filterTags []string,
	filterUntagged bool,
	excludeCategories []string,
	excludeTags []string,
	excludeUntagged bool,
	involvement *spendingInvolvementFilter,
	sharedOnly bool,
) SpendingTrendsDTO {
	monthList := ledger.ExpandTrailingMonths(endMonth, months)
	points := make([]SpendingTrendPointDTO, len(monthList))
	pointByMonth := make(map[string]*SpendingTrendPointDTO, len(monthList))
	for i, ym := range monthList {
		points[i] = SpendingTrendPointDTO{Month: ym}
		pointByMonth[ym] = &points[i]
	}

	groupCatCanonical := make(map[string]string)
	for _, c := range parseGroupCategoriesJSON(group.CategoriesJson) {
		groupCatCanonical[strings.ToLower(c)] = c
	}
	observedCanon := make(map[string]string)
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
	recordObserved := func(alloc map[string]int64) {
		for sliceCat := range alloc {
			low := strings.ToLower(sliceCat)
			if _, ok := observedCanon[low]; !ok {
				observedCanon[low] = sliceCat
			}
		}
	}
	normFilters := ledger.NormalizeSpendingCategoryFilters(filterCategories, "")
	normExcludeCats := ledger.NormalizeSpendingCategoryFilters(excludeCategories, "")
	normTags := ledger.NormalizeSpendingTagFilters(filterTags, "")
	normExcludeTags := ledger.NormalizeSpendingTagFilters(excludeTags, "")
	hasCatFilter := len(normFilters) > 0 || len(normExcludeCats) > 0

	expByID := make(map[string]sqlc.Expense, len(exps))
	for _, exp := range exps {
		expByID[exp.ID] = exp
		if exp.DeletedAt.Valid {
			continue
		}
		if sharedOnly && isPersonalSpendingExpense(exp, owedByExp[exp.ID]) {
			continue
		}
		ym, ok := ledger.ExtractYearMonth(exp.ExpenseDate)
		if !ok {
			continue
		}
		pt := pointByMonth[ym]
		if pt == nil || (involvement != nil && !involvement.involvesExpense(exp)) {
			continue
		}
		alloc := allocateExpenseCategoriesWithLog(exp, itemsByExp[exp.ID], canonicalCat)
		if hasCatFilter {
			recordObserved(alloc)
		}
		if !ledger.MatchesAnySpendingCategorySliceWithExcludes(alloc, normFilters, normExcludeCats) ||
			!ledger.MatchesSpendingTagFiltersWithExcludes(parseTagsJSON(exp.TagsJson), normTags, filterUntagged, normExcludeTags, excludeUntagged) {
			continue
		}
		if hasCatFilter {
			pt.GrossSpendMinor += ledger.MatchedSpendingCategorySliceAmountWithExcludes(alloc, normFilters, normExcludeCats)
		} else {
			pt.GrossSpendMinor += exp.AmountMinor
		}
	}

	for _, r := range refunds {
		if r.DeletedAt.Valid {
			continue
		}
		ym, ok := ledger.ExtractYearMonth(r.RefundDate)
		if !ok {
			continue
		}
		pt := pointByMonth[ym]
		if pt == nil {
			continue
		}
		parent, hasParent := expByID[r.ExpenseID]
		if sharedOnly && hasParent && isPersonalSpendingExpense(parent, owedByExp[parent.ID]) {
			continue
		}
		if involvement != nil && (!hasParent || !involvement.involvesExpense(parent)) {
			continue
		}
		parentCat := ledger.DefaultFallbackCategory
		var tags []string
		var parentItems []ledger.ExpenseItem
		var parentAmount, parentTax, parentTip int64
		if hasParent {
			parentCat = canonicalCat(parent.Category)
			tags = parseTagsJSON(parent.TagsJson)
			parentItems = expenseItemsSQLToDomain(itemsByExp[r.ExpenseID])
			parentAmount = parent.AmountMinor
			parentTax = parent.TaxMinor
			parentTip = parent.TipMinor
		}
		rAlloc := ledger.AllocateRefundCategories(
			parentCat, parentAmount, parentItems, parentTax, parentTip, refundModelToDomain(r), canonicalCat,
		)
		if hasCatFilter {
			recordObserved(rAlloc)
		}
		if !ledger.MatchesAnySpendingCategorySliceWithExcludes(rAlloc, normFilters, normExcludeCats) ||
			!ledger.MatchesSpendingTagFiltersWithExcludes(tags, normTags, filterUntagged, normExcludeTags, excludeUntagged) {
			continue
		}
		matchedMinor := r.AmountMinor
		if hasCatFilter {
			matchedMinor = ledger.MatchedSpendingCategorySliceAmountWithExcludes(rAlloc, normFilters, normExcludeCats)
		}
		if r.Status == string(ledger.RefundConfirmed) {
			pt.ConfirmedRefundsMinor += matchedMinor
		} else if r.Status == string(ledger.RefundPending) {
			pt.PendingRefundsMinor += matchedMinor
		}
	}

	activeCategories, activeCategory := ledger.ResolveActiveSpendingCategories(normFilters, groupCatCanonical, observedCanon)
	activeTags, activeTag := ledger.ResolveActiveSpendingTags(normTags)
	excludedCategories, _ := ledger.ResolveActiveSpendingCategories(normExcludeCats, groupCatCanonical, observedCanon)
	excludedTags, _ := ledger.ResolveActiveSpendingTags(normExcludeTags)

	sumNet := new(big.Int)
	for i := range points {
		points[i].NetSpendMinor = points[i].GrossSpendMinor - points[i].ConfirmedRefundsMinor
		sumNet.Add(sumNet, big.NewInt(points[i].NetSpendMinor))
	}

	var avgNet int64
	if len(points) > 0 {
		avgNet = ledger.RoundHalfAwayFromZeroBigDiv(sumNet, int64(len(points)))
	}

	var deltaMinor *int64
	var deltaPct *float64
	if len(points) >= 2 {
		delta := points[len(points)-1].NetSpendMinor - points[len(points)-2].NetSpendMinor
		deltaMinor = &delta
		deltaPct = ledger.ComputeDeltaPct(delta, points[len(points)-2].NetSpendMinor)
	}

	return SpendingTrendsDTO{
		GroupID:              group.ID,
		Month:                endMonth,
		Months:               len(points),
		ActiveCategory:       activeCategory,
		ActiveCategories:     activeCategories,
		ActiveTag:            activeTag,
		ActiveTags:           activeTags,
		ActiveUntagged:       filterUntagged,
		ExcludedCategories:   excludedCategories,
		ExcludedTags:         excludedTags,
		ExcludedUntagged:     excludeUntagged,
		InvolvedOnly:         involvement != nil,
		SharedOnly:           sharedOnly,
		Points:               points,
		AverageNetSpendMinor: avgNet,
		DeltaVsPriorMinor:    deltaMinor,
		DeltaVsPriorPct:      deltaPct,
	}
}

func (s *server) handleGetSpendingTrends(ctx context.Context, in *spendingTrendsInput) (*spendingTrendsOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	month, err := validateMonth(in.Month)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	months := in.Months
	if months < 1 || months > maxSpendingTrendMonths {
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("months must be between 1 and %d", maxSpendingTrendMonths))
	}

	filterCategories, err := validateSpendingCategoryFilters(in.Category, "")
	if err != nil {
		return nil, err
	}
	filterTags, err := validateSpendingTagFilters(in.Tag, "")
	if err != nil {
		return nil, err
	}
	excludeCategories, err := validateSpendingCategoryFilters(in.ExcludeCategory, "")
	if err != nil {
		return nil, err
	}
	excludeTags, err := validateSpendingTagFilters(in.ExcludeTag, "")
	if err != nil {
		return nil, err
	}

	var trends SpendingTrendsDTO
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		_, group, exps, itemsByExp, refunds, owedByExp, involvement, err := s.loadSpendingRowsForScopeTx(ctx, q, in.GroupID, in.SharedOnly || in.InvolvedOnly, in.InvolvedOnly)
		if err != nil {
			return err
		}
		trends = computeSpendingTrendsFromRows(
			group,
			exps,
			itemsByExp,
			refunds,
			owedByExp,
			month,
			months,
			filterCategories,
			filterTags,
			in.Untagged,
			excludeCategories,
			excludeTags,
			in.ExcludeUntagged,
			involvement,
			in.SharedOnly,
		)
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "get spending trends failed", "failed to load spending trends")
	}

	return &spendingTrendsOutput{Body: trends}, nil
}
