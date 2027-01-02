package api

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

const (
	maxSpendingCategoryFilters   = 50
	maxSpendingCategoryFilterLen = 40
	maxSpendingCategoryRawLen    = maxSpendingCategoryFilterLen * 4
	maxSpendingTagFilters        = 50
	maxSpendingTagFilterLen      = 64
	maxSpendingTagRawLen         = maxSpendingTagFilterLen * 4
)

func validateSpendingTextFilters(kind string, maxCount, maxLen, maxRawLen int, values []string, legacySingle string, normalize func([]string, string) []string) ([]string, error) {
	if len(values) > maxCount {
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("at most %d %s filters may be specified", maxCount, kind))
	}
	for _, raw := range values {
		if len(raw) > maxRawLen {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("%s filter must be at most %d characters", kind, maxLen))
		}
	}
	if len(legacySingle) > maxRawLen {
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("%s filter must be at most %d characters", kind, maxLen))
	}
	normalized := normalize(values, legacySingle)
	if len(normalized) > maxCount {
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("at most %d %s filters may be specified", maxCount, kind))
	}
	for _, v := range normalized {
		if utf8.RuneCountInString(v) > maxLen {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("%s filter must be at most %d characters", kind, maxLen))
		}
	}
	return normalized, nil
}

func validateSpendingCategoryFilters(categories []string, legacySingle string) ([]string, error) {
	return validateSpendingTextFilters("category", maxSpendingCategoryFilters, maxSpendingCategoryFilterLen, maxSpendingCategoryRawLen, categories, legacySingle, ledger.NormalizeSpendingCategoryFilters)
}

func validateSpendingTagFilters(tags []string, legacySingle string) ([]string, error) {
	return validateSpendingTextFilters("tag", maxSpendingTagFilters, maxSpendingTagFilterLen, maxSpendingTagRawLen, tags, legacySingle, ledger.NormalizeSpendingTagFilters)
}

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
	ym, ok := ledger.ExtractYearMonth(isoDate)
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
	FilterCategories   []string
	FilterTag          string
	FilterTags         []string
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

// SpendingExportFiltersDTO records the resolved period and filters applied to a scoped spending export.
type SpendingExportFiltersDTO struct {
	Period       string   `json:"period"`
	PeriodLabel  string   `json:"period_label"`
	FromDate     string   `json:"from_date,omitempty"`
	ToDate       string   `json:"to_date,omitempty"`
	Scope        string   `json:"scope"`
	Category     string   `json:"category,omitempty"`
	Categories   []string `json:"categories,omitempty"`
	Tag          string   `json:"tag,omitempty"`
	Tags         []string `json:"tags,omitempty"`
	Untagged     bool     `json:"untagged"`
	InvolvedOnly bool     `json:"involved_only"`
	SharedOnly   bool     `json:"shared_only"`
}

func buildSpendingExportFilename(groupName string, period ResolvedSpendingPeriod, scope SpendingScope, sharedOnly bool, format string) string {
	slug := slugifyFilenamePart(groupName)
	periodSlug := period.Key
	if period.Period == SpendingPeriodAllTime {
		periodSlug = "all-time"
	}
	scopeSuffix := ""
	if scope == SpendingScopeMyShare {
		scopeSuffix = "-my-share"
	}
	if sharedOnly {
		scopeSuffix += "-shared-only"
	}
	if format == "json" {
		return sanitizeAttachmentFilename(fmt.Sprintf("splitledger-%s-%s%s-spending.json", slug, periodSlug, scopeSuffix))
	}
	return sanitizeAttachmentFilename(fmt.Sprintf("splitledger-%s-%s%s.csv", slug, periodSlug, scopeSuffix))
}
