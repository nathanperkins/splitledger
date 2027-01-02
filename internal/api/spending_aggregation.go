package api

import (
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

type spendingAggregator struct {
	group             sqlc.Group
	opts              SpendingAggregationOptions
	filterCategories  []string
	excludeCategories []string
	filterTags        []string
	excludeTags       []string
	now               time.Time
	groupCurrency     string
	groupCatIndex     map[string]int
	groupCatCanonical map[string]string
	expByID           map[string]sqlc.Expense

	fromDate      string
	toDate        string
	minActiveYear int
	maxActiveYear int
	minActiveDate string
	maxActiveDate string
	activeYears   map[int]struct{}

	priorPeriod    ResolvedSpendingPeriod
	hasPriorPeriod bool
	priorCatAgg    map[string]*priorCatAggEntry

	isCurrentMonth                   bool
	paceMonths                       []string
	paceWindowNet                    map[string]int64
	paceWindowStart                  string
	paceWindowEnd                    string
	earliestActiveMonthBeforeCurrent string

	trendBuckets []SpendingTrendBucketDTO
	trendByKey   map[string]*SpendingTrendBucketDTO
	trendRanges  []ledger.RollingTrendRange
	trendCatAgg  map[string]map[string]*priorCatAggEntry

	includeDailyNet bool
	dailyAgg        map[string]*SpendingDailyPointDTO

	includeWrapped              bool
	wrappedBiggest              *SpendingWrappedExpenseDTO
	wrappedExpenseCount         int
	wrappedConfirmedRefundCount int
	wrappedMonthNet             map[string]int64
	wrappedMemberAgg            map[string]*SpendingMemberShareDTO

	availCatMap    map[string]string
	availTagSet    map[string]struct{}
	hasUntagged    bool
	catAgg         map[string]*CategorySpendingDTO
	tagAgg         map[string]*TagSpendingDTO
	untaggedEntry  *TagSpendingDTO
	items          []SpendingItemDTO
	confirmedByExp map[string]int64
	pendingByExp   map[string]int64

	gross          int64
	confirmed      int64
	pending        int64
	sharedPersonal SpendingSharedPersonalDTO
	fixedVariable  SpendingFixedVariableDTO
	merchantAgg    map[string]*merchantAggEntry
}

func aggregateSpendingFromRows(
	group sqlc.Group,
	exps []sqlc.Expense,
	itemsByExp map[string][]sqlc.ExpenseItem,
	refunds []sqlc.Refund,
	opts SpendingAggregationOptions,
) SpendingSummaryDTO {
	agg := newSpendingAggregator(group, exps, refunds, opts)
	agg.processExpenses(exps, itemsByExp)
	agg.processRefunds(refunds, itemsByExp)
	return agg.buildSummary()
}

func newSpendingAggregator(
	group sqlc.Group,
	exps []sqlc.Expense,
	refunds []sqlc.Refund,
	opts SpendingAggregationOptions,
) *spendingAggregator {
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

	expByID := make(map[string]sqlc.Expense, len(exps))
	for _, exp := range exps {
		expByID[exp.ID] = exp
	}

	agg := &spendingAggregator{
		group:             group,
		opts:              opts,
		filterCategories:  ledger.NormalizeSpendingCategoryFilters(opts.FilterCategories, opts.FilterCategory),
		excludeCategories: ledger.NormalizeSpendingCategoryFilters(opts.ExcludeCategories, ""),
		filterTags:        ledger.NormalizeSpendingTagFilters(opts.FilterTags, opts.FilterTag),
		excludeTags:       ledger.NormalizeSpendingTagFilters(opts.ExcludeTags, ""),
		now:               now,
		groupCurrency:     groupCurrency,
		groupCatIndex:     groupCatIndex,
		groupCatCanonical: groupCatCanonical,
		expByID:           expByID,
		fromDate:          opts.Period.FromDate,
		toDate:            opts.Period.ToDate,
		availCatMap:       make(map[string]string),
		availTagSet:       make(map[string]struct{}),
		catAgg:            make(map[string]*CategorySpendingDTO),
		tagAgg:            make(map[string]*TagSpendingDTO),
		merchantAgg:       make(map[string]*merchantAggEntry),
	}

	// For all_time, compute active date span and min/max years across records matching scope/involvement
	// before applying category/tag filters so chart axes stay stable across filter chip toggles.
	if opts.Period.Period == SpendingPeriodAllTime {
		agg.activeYears = make(map[int]struct{})
		agg.scanAllTimeActiveDates(exps, refunds)
	}

	agg.priorPeriod, agg.hasPriorPeriod = resolvePriorSpendingPeriod(opts.Period)
	if len(opts.MonthSet) > 0 {
		agg.hasPriorPeriod = false
	}
	if agg.hasPriorPeriod {
		agg.priorCatAgg = make(map[string]*priorCatAggEntry)
	}

	agg.isCurrentMonth = len(opts.MonthSet) == 0 &&
		opts.Period.Period == SpendingPeriodMonth &&
		opts.Period.Key == now.Format("2006-01")
	if agg.isCurrentMonth && agg.hasPriorPeriod {
		agg.paceMonths = ledger.ExpandTrailingMonths(agg.priorPeriod.Key, maxPaceRollingMonths)
		if len(agg.paceMonths) > 0 {
			agg.paceWindowStart = agg.paceMonths[0]
			agg.paceWindowEnd = agg.paceMonths[len(agg.paceMonths)-1]
			agg.paceWindowNet = make(map[string]int64, len(agg.paceMonths))
		}
	}

	if opts.IncludeTrends {
		agg.trendBuckets, agg.trendByKey = makeTrendBuckets(opts.Period, opts.TrendMonths, agg.minActiveYear, agg.maxActiveYear, agg.activeYears, now)
		if opts.Period.Period == SpendingPeriodRolling {
			agg.trendRanges = ledger.BuildRollingTrendRanges(opts.Period.FromDate, opts.Period.ToDate, opts.Period.RollingDays)
		}
		agg.trendCatAgg = make(map[string]map[string]*priorCatAggEntry, len(agg.trendBuckets))
	}

	agg.includeDailyNet = len(opts.MonthSet) == 0 && opts.Period.Period == SpendingPeriodMonth
	if agg.includeDailyNet {
		agg.dailyAgg = make(map[string]*SpendingDailyPointDTO)
	}

	agg.includeWrapped = len(opts.MonthSet) == 0 &&
		(opts.Period.Period == SpendingPeriodQuarter ||
			opts.Period.Period == SpendingPeriodYear ||
			opts.Period.Period == SpendingPeriodAllTime ||
			(opts.Period.Period == SpendingPeriodRolling && opts.Period.RollingDays >= 90))
	if agg.includeWrapped {
		agg.wrappedMonthNet = make(map[string]int64)
		if !opts.SkipWrappedMembers && len(opts.OwedByExp) > 0 {
			agg.wrappedMemberAgg = make(map[string]*SpendingMemberShareDTO)
		}
	}

	if opts.IncludeItems {
		agg.items = make([]SpendingItemDTO, 0)
		agg.confirmedByExp = make(map[string]int64)
		agg.pendingByExp = make(map[string]int64)
	}

	return agg
}

func (agg *spendingAggregator) canonicalCat(raw string) string {
	c := strings.TrimSpace(raw)
	if c == "" {
		c = ledger.DefaultFallbackCategory
	}
	if canon, ok := agg.groupCatCanonical[strings.ToLower(c)]; ok {
		return canon
	}
	return c
}

func (agg *spendingAggregator) recordActiveDate(isoDate string) {
	ym, ok := ledger.ExtractYearMonth(isoDate)
	if !ok {
		return
	}
	if y, err := strconv.Atoi(ym[:4]); err == nil && y > 0 {
		if agg.minActiveYear == 0 || y < agg.minActiveYear {
			agg.minActiveYear = y
		}
		if y > agg.maxActiveYear {
			agg.maxActiveYear = y
		}
		if agg.activeYears != nil {
			agg.activeYears[y] = struct{}{}
		}
	}
	dateKey := isoDate
	if len(dateKey) > 10 {
		dateKey = dateKey[:10]
	}
	if agg.minActiveDate == "" || dateKey < agg.minActiveDate {
		agg.minActiveDate = dateKey
	}
	if agg.maxActiveDate == "" || dateKey > agg.maxActiveDate {
		agg.maxActiveDate = dateKey
	}
}

func (agg *spendingAggregator) scanAllTimeActiveDates(exps []sqlc.Expense, refunds []sqlc.Refund) {
	for _, exp := range exps {
		if exp.DeletedAt.Valid {
			continue
		}
		if agg.opts.ExcludePersonal && isPersonalSpendingExpense(exp, agg.opts.OwedByExp[exp.ID]) {
			continue
		}
		if agg.opts.Scope == SpendingScopeMyShare {
			if agg.opts.OwedByExp[exp.ID][agg.opts.CallerID] == 0 {
				continue
			}
		} else if agg.opts.Involvement != nil && !agg.opts.Involvement.involvesExpense(exp) {
			continue
		}
		agg.recordActiveDate(exp.ExpenseDate)
	}
	for _, r := range refunds {
		if r.DeletedAt.Valid {
			continue
		}
		parent, hasParent := agg.expByID[r.ExpenseID]
		if agg.opts.ExcludePersonal && hasParent && isPersonalSpendingExpense(parent, agg.opts.OwedByExp[parent.ID]) {
			continue
		}
		if agg.opts.Scope == SpendingScopeMyShare {
			if parseSplitsJSON(r.SplitsJson)[agg.opts.CallerID] == 0 {
				continue
			}
		} else if agg.opts.Involvement != nil {
			if !hasParent || !agg.opts.Involvement.involvesExpense(parent) {
				continue
			}
		}
		agg.recordActiveDate(r.RefundDate)
	}
	agg.fromDate = agg.minActiveDate
	agg.toDate = agg.maxActiveDate
}

func (agg *spendingAggregator) recordTrendCatDelta(bucketKey string, alloc map[string]int64, isRefund bool) {
	bm := agg.trendCatAgg[bucketKey]
	if bm == nil {
		bm = make(map[string]*priorCatAggEntry)
		agg.trendCatAgg[bucketKey] = bm
	}
	for sliceCat, sliceMinor := range alloc {
		if sliceMinor == 0 {
			continue
		}
		if (len(agg.filterCategories) > 0 || len(agg.excludeCategories) > 0) && !ledger.MatchesSpendingCategoryFilterWithExcludes(sliceCat, agg.filterCategories, agg.excludeCategories) {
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

func (agg *spendingAggregator) recordDailyPoint(isoDate string, netDelta int64) {
	if !agg.includeDailyNet || len(isoDate) < 10 {
		return
	}
	dateKey := isoDate[:10]
	pt := agg.dailyAgg[dateKey]
	if pt == nil {
		pt = &SpendingDailyPointDTO{Date: dateKey}
		agg.dailyAgg[dateKey] = pt
	}
	pt.NetSpendMinor += netDelta
	pt.ItemCount++
}

func (agg *spendingAggregator) ensureCat(cat string) *CategorySpendingDTO {
	key := strings.ToLower(cat)
	entry, ok := agg.catAgg[key]
	if !ok {
		entry = &CategorySpendingDTO{Category: cat}
		agg.catAgg[key] = entry
	}
	return entry
}

func (agg *spendingAggregator) ensureTag(tag string) *TagSpendingDTO {
	entry, ok := agg.tagAgg[tag]
	if !ok {
		entry = &TagSpendingDTO{Tag: tag}
		agg.tagAgg[tag] = entry
	}
	return entry
}

func (agg *spendingAggregator) ensureUntagged() *TagSpendingDTO {
	if agg.untaggedEntry == nil {
		agg.untaggedEntry = &TagSpendingDTO{Tag: "No tag", Untagged: true}
	}
	return agg.untaggedEntry
}

func (agg *spendingAggregator) matchesRowDate(isoDate string) bool {
	if len(agg.opts.MonthSet) > 0 {
		ym, ok := ledger.ExtractYearMonth(isoDate)
		if !ok {
			return false
		}
		_, match := agg.opts.MonthSet[ym]
		return match
	}
	return agg.opts.Period.MatchesDate(isoDate)
}

func (agg *spendingAggregator) trendBucketForDate(isoDate string) *SpendingTrendBucketDTO {
	if !agg.opts.IncludeTrends {
		return nil
	}
	if agg.opts.Period.Period == SpendingPeriodRolling {
		if len(isoDate) < 10 || isoDate[4] != '-' || isoDate[7] != '-' {
			return nil
		}
		d := isoDate[:10]
		for _, r := range agg.trendRanges {
			if d >= r.FromDate && d <= r.ToDate {
				return agg.trendByKey[r.Key]
			}
		}
		return nil
	}
	if bk, ok := trendBucketKeyForDate(agg.opts.Period.Period, isoDate); ok {
		return agg.trendByKey[bk]
	}
	return nil
}

func (agg *spendingAggregator) buildSummary() SpendingSummaryDTO {
	if agg.opts.IncludeTrends {
		for i := range agg.trendBuckets {
			agg.trendBuckets[i].NetSpendMinor = agg.trendBuckets[i].GrossSpendMinor - agg.trendBuckets[i].ConfirmedRefundsMinor
			if bm := agg.trendCatAgg[agg.trendBuckets[i].Key]; len(bm) > 0 {
				catMap := make(map[string]int64, len(bm))
				for _, ce := range bm {
					net := ce.gross - ce.confirmed
					if net != 0 {
						catMap[ce.category] = net
					}
				}
				if len(catMap) > 0 {
					agg.trendBuckets[i].ByCategoryNet = catMap
				}
			}
		}
	}

	if agg.opts.IncludeItems {
		for i := range agg.items {
			if agg.items[i].Kind == "expense" {
				agg.items[i].ConfirmedRefundsMinor = agg.confirmedByExp[agg.items[i].ID]
				agg.items[i].PendingRefundsMinor = agg.pendingByExp[agg.items[i].ID]
			}
		}
		slices.SortFunc(agg.items, func(a, b SpendingItemDTO) int {
			if a.Date != b.Date {
				return strings.Compare(b.Date, a.Date)
			}
			if a.CreatedAt != b.CreatedAt {
				return strings.Compare(b.CreatedAt, a.CreatedAt)
			}
			return strings.Compare(b.ID, a.ID)
		})
	}

	availableCategories := make([]string, 0, len(agg.availCatMap))
	for _, c := range agg.availCatMap {
		availableCategories = append(availableCategories, c)
	}
	slices.SortFunc(availableCategories, func(a, b string) int {
		idxA, okA := agg.groupCatIndex[strings.ToLower(a)]
		idxB, okB := agg.groupCatIndex[strings.ToLower(b)]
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

	availableTags := make([]string, 0, len(agg.availTagSet))
	for tag := range agg.availTagSet {
		availableTags = append(availableTags, tag)
	}
	slices.Sort(availableTags)

	byCategory := make([]CategorySpendingDTO, 0, len(agg.catAgg))
	for _, entry := range agg.catAgg {
		entry.NetSpendMinor = entry.GrossSpendMinor - entry.ConfirmedRefundsMinor
		if agg.hasPriorPeriod {
			var priorNet int64
			if pe, ok := agg.priorCatAgg[strings.ToLower(entry.Category)]; ok {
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
	if agg.hasPriorPeriod && len(agg.filterCategories) != 1 {
		categoryMovers = buildCategoryMovers(agg.catAgg, agg.priorCatAgg, agg.filterCategories, agg.excludeCategories)
	}

	netSpend := agg.gross - agg.confirmed
	var pace *SpendingPaceDTO
	if agg.isCurrentMonth {
		daysElapsed := agg.now.Day()
		daysInMonth := time.Date(agg.now.Year(), agg.now.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
		var dailyAvg, projected int64
		if netSpend > 0 {
			dailyAvg = roundHalfAwayFromZeroDiv(netSpend, int64(daysElapsed))
			projected = ledger.RoundHalfAwayFromZeroMulDiv(netSpend, int64(daysInMonth), int64(daysElapsed))
		}
		var rollingMonths int
		var rollingAvg, deltaVsAvg int64
		if agg.earliestActiveMonthBeforeCurrent != "" && len(agg.paceMonths) > 0 {
			rollingSum := new(big.Int)
			for i := len(agg.paceMonths) - 1; i >= 0; i-- {
				ym := agg.paceMonths[i]
				if ym < agg.earliestActiveMonthBeforeCurrent {
					break
				}
				rollingMonths++
				rollingSum.Add(rollingSum, big.NewInt(agg.paceWindowNet[ym]))
			}
			if rollingMonths > 0 {
				rollingAvg = ledger.RoundHalfAwayFromZeroBigDiv(rollingSum, int64(rollingMonths))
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
		if agg.hasPriorPeriod {
			insights.PriorPeriodLabel = agg.priorPeriod.Label
		}
	}

	byTagCap := len(agg.tagAgg)
	if agg.untaggedEntry != nil {
		byTagCap++
	}
	byTag := make([]TagSpendingDTO, 0, byTagCap)
	for _, entry := range agg.tagAgg {
		entry.NetSpendMinor = entry.GrossSpendMinor - entry.ConfirmedRefundsMinor
		byTag = append(byTag, *entry)
	}
	if agg.untaggedEntry != nil {
		agg.untaggedEntry.NetSpendMinor = agg.untaggedEntry.GrossSpendMinor - agg.untaggedEntry.ConfirmedRefundsMinor
		byTag = append(byTag, *agg.untaggedEntry)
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

	activeCategories, activeCategory := ledger.ResolveActiveSpendingCategories(agg.filterCategories, agg.groupCatCanonical, agg.availCatMap)
	activeTags, activeTag := ledger.ResolveActiveSpendingTags(agg.filterTags)
	excludedCategories, _ := ledger.ResolveActiveSpendingCategories(agg.excludeCategories, agg.groupCatCanonical, agg.availCatMap)
	excludedTags, _ := ledger.ResolveActiveSpendingTags(agg.excludeTags)

	finalizeSharedPersonal(&agg.sharedPersonal)
	finalizeFixedVariable(&agg.fixedVariable)
	topMerchants := finalizeTopMerchants(agg.merchantAgg)

	var dailyNet []SpendingDailyPointDTO
	if agg.includeDailyNet && len(agg.dailyAgg) > 0 {
		dailyNet = make([]SpendingDailyPointDTO, 0, len(agg.dailyAgg))
		for _, pt := range agg.dailyAgg {
			dailyNet = append(dailyNet, *pt)
		}
		slices.SortFunc(dailyNet, func(a, b SpendingDailyPointDTO) int {
			return strings.Compare(a.Date, b.Date)
		})
	}

	var wrapped *SpendingWrappedDTO
	if agg.includeWrapped && (agg.wrappedExpenseCount > 0 || agg.wrappedConfirmedRefundCount > 0) {
		var wrappedMembers []SpendingMemberShareDTO
		if agg.wrappedMemberAgg != nil {
			wrappedMembers = finalizeMemberShares(agg.wrappedMemberAgg)
		}
		wrapped = &SpendingWrappedDTO{
			BiggestExpense:             agg.wrappedBiggest,
			MostVisitedMerchant:        pickMostVisitedMerchant(agg.merchantAgg),
			HighestSpendMonth:          pickHighestSpendMonth(agg.wrappedMonthNet),
			TotalRefundsRecoveredMinor: agg.confirmed,
			ExpenseCount:               agg.wrappedExpenseCount,
			RefundCount:                agg.wrappedConfirmedRefundCount,
			ByMember:                   wrappedMembers,
		}
	}

	return SpendingSummaryDTO{
		GroupID:               agg.group.ID,
		Month:                 agg.opts.Period.Key,
		Period:                string(agg.opts.Period.Period),
		PeriodLabel:           agg.opts.Period.Label,
		FromDate:              agg.fromDate,
		ToDate:                agg.toDate,
		RollingDays:           agg.opts.Period.RollingDays,
		Scope:                 string(agg.opts.Scope),
		ActiveCategory:        activeCategory,
		ActiveCategories:      activeCategories,
		ActiveTag:             activeTag,
		ActiveTags:            activeTags,
		ActiveUntagged:        agg.opts.FilterUntagged,
		ExcludedCategories:    excludedCategories,
		ExcludedTags:          excludedTags,
		ExcludedUntagged:      agg.opts.ExcludeUntagged,
		InvolvedOnly:          agg.opts.Involvement != nil && agg.opts.Scope != SpendingScopeMyShare,
		SharedOnly:            agg.opts.ExcludePersonal,
		AvailableCategories:   availableCategories,
		AvailableTags:         availableTags,
		HasUntagged:           agg.hasUntagged,
		GrossSpendMinor:       agg.gross,
		ConfirmedRefundsMinor: agg.confirmed,
		NetSpendMinor:         netSpend,
		PendingRefundsMinor:   agg.pending,
		SharedVsPersonal:      &agg.sharedPersonal,
		FixedVsVariable:       &agg.fixedVariable,
		TopMerchants:          topMerchants,
		Insights:              insights,
		DailyNet:              dailyNet,
		Wrapped:               wrapped,
		ByCategory:            byCategory,
		ByTag:                 byTag,
		Trends:                agg.trendBuckets,
		Items:                 agg.items,
	}
}
