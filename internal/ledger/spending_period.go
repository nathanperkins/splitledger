package ledger

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// DefaultRollingDays is the default rolling spending window length in days.
const DefaultRollingDays = 30

// ExpandTrailingMonths returns count consecutive YYYY-MM month strings ending at endMonth.
func ExpandTrailingMonths(endMonth string, count int) []string {
	endTime, err := time.Parse("2006-01", endMonth)
	if err != nil || count < 1 {
		return nil
	}
	months := make([]string, 0, count)
	for i := count - 1; i >= 0; i-- {
		months = append(months, endTime.AddDate(0, -i, 0).Format("2006-01"))
	}
	return months
}

// ExtractYearMonth returns the YYYY-MM prefix of an ISO date (YYYY-MM or YYYY-MM-DD...).
func ExtractYearMonth(isoDate string) (string, bool) {
	if len(isoDate) < 7 || (len(isoDate) != 7 && isoDate[7] != '-') {
		return "", false
	}
	return isoDate[:7], true
}

// ValidateQuarter validates YYYY-Q1 through YYYY-Q4 (year 0001..9999).
func ValidateQuarter(raw string) (int, int, string, error) {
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

// ValidateYear validates a 4-digit calendar year YYYY (0001..9999).
func ValidateYear(raw string) (int, string, error) {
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

// MonthDateBounds returns inclusive YYYY-MM-DD start and end dates for a calendar month.
func MonthDateBounds(year, month int) (string, string) {
	start := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, -1)
	return start.Format("2006-01-02"), end.Format("2006-01-02")
}

// QuarterDateBounds returns inclusive YYYY-MM-DD start and end dates for a calendar quarter.
func QuarterDateBounds(year, quarter int) (string, string) {
	startMonth := (quarter-1)*3 + 1
	start := time.Date(year, time.Month(startMonth), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 3, -1)
	return start.Format("2006-01-02"), end.Format("2006-01-02")
}

// IsValidRollingDays reports whether days is a supported rolling window length.
func IsValidRollingDays(days int) bool {
	return days == 30 || days == 90 || days == 365
}

// ParseISOPlainDate parses a strict YYYY-MM-DD date with year in 0001..9999.
func ParseISOPlainDate(raw string) (time.Time, string, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != 10 || trimmed[4] != '-' || trimmed[7] != '-' {
		return time.Time{}, "", fmt.Errorf("invalid date %q: expected YYYY-MM-DD", raw)
	}
	t, err := time.Parse("2006-01-02", trimmed)
	if err != nil || t.Year() < 1 || t.Year() > 9999 {
		return time.Time{}, "", fmt.Errorf("invalid date %q: expected YYYY-MM-DD", raw)
	}
	return t.UTC(), t.Format("2006-01-02"), nil
}

// ResolveRollingDateBounds returns inclusive [fromDate, toDate] covering exactly days calendar days.
func ResolveRollingDateBounds(days int, toDate string, now time.Time) (string, string, error) {
	if !IsValidRollingDays(days) {
		return "", "", fmt.Errorf("invalid rolling days %d: expected 30, 90, or 365", days)
	}
	var endTime time.Time
	var resolvedTo string
	if strings.TrimSpace(toDate) == "" {
		if now.IsZero() {
			now = time.Now().UTC()
		} else {
			now = now.UTC()
		}
		endTime = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		resolvedTo = endTime.Format("2006-01-02")
	} else {
		var err error
		endTime, resolvedTo, err = ParseISOPlainDate(toDate)
		if err != nil {
			return "", "", err
		}
	}
	startTime := endTime.AddDate(0, 0, -(days - 1))
	if startTime.Year() < 1 {
		return "", "", fmt.Errorf("rolling %d-day window ending %s precedes year 0001", days, resolvedTo)
	}
	return startTime.Format("2006-01-02"), resolvedTo, nil
}

// ResolvePriorRollingDateBounds returns the immediately preceding contiguous days-length window.
func ResolvePriorRollingDateBounds(days int, fromDate string) (string, string, bool) {
	if !IsValidRollingDays(days) {
		return "", "", false
	}
	startTime, _, err := ParseISOPlainDate(fromDate)
	if err != nil {
		return "", "", false
	}
	priorEnd := startTime.AddDate(0, 0, -1)
	priorStart := priorEnd.AddDate(0, 0, -(days - 1))
	if priorStart.Year() < 1 || priorEnd.Year() < 1 {
		return "", "", false
	}
	return priorStart.Format("2006-01-02"), priorEnd.Format("2006-01-02"), true
}

// FormatShortMonthDay formats YYYY-MM-DD as "Dec 4".
func FormatShortMonthDay(isoDate string) string {
	t, _, err := ParseISOPlainDate(isoDate)
	if err != nil {
		return isoDate
	}
	return t.Format("Jan 2")
}

// FormatRollingDateRange formats an inclusive YYYY-MM-DD span unambiguously.
func FormatRollingDateRange(fromDate, toDate string) string {
	start, sNorm, sErr := ParseISOPlainDate(fromDate)
	end, eNorm, eErr := ParseISOPlainDate(toDate)
	if sErr != nil || eErr != nil {
		if sNorm != "" && eNorm != "" {
			return sNorm + " – " + eNorm
		}
		return fromDate + " – " + toDate
	}
	if sNorm == eNorm {
		return start.Format("Jan 2, 2006")
	}
	if start.Year() == end.Year() {
		return fmt.Sprintf("%s – %s", start.Format("Jan 2"), end.Format("Jan 2, 2006"))
	}
	return fmt.Sprintf("%s – %s", start.Format("Jan 2, 2006"), end.Format("Jan 2, 2006"))
}

// RollingTrendRange describes one contiguous bucket in a rolling spending window.
type RollingTrendRange struct {
	Key       string
	Label     string
	FullLabel string
	FromDate  string
	ToDate    string
}

// BuildRollingTrendRanges partitions [fromDate, toDate] into contiguous, non-overlapping buckets:
// 30 -> 6x5d, 90 -> 6x15d, 365 -> 7x30d + 5x31d (12 buckets).
func BuildRollingTrendRanges(fromDate, toDate string, days int) []RollingTrendRange {
	if !IsValidRollingDays(days) {
		return nil
	}
	start, _, err := ParseISOPlainDate(fromDate)
	if err != nil {
		return nil
	}
	end, endStr, err := ParseISOPlainDate(toDate)
	if err != nil {
		return nil
	}
	var spans []int
	switch days {
	case 30:
		spans = []int{5, 5, 5, 5, 5, 5}
	case 90:
		spans = []int{15, 15, 15, 15, 15, 15}
	case 365:
		spans = []int{30, 30, 30, 30, 30, 30, 30, 31, 31, 31, 31, 31}
	}
	out := make([]RollingTrendRange, 0, len(spans))
	cur := start
	for _, span := range spans {
		bEnd := cur.AddDate(0, 0, span-1)
		bFrom := cur.Format("2006-01-02")
		bTo := bEnd.Format("2006-01-02")
		label := cur.Format("Jan 2")
		if days == 365 {
			mid := cur.AddDate(0, 0, span/2)
			label = mid.Format("Jan")
		}
		out = append(out, RollingTrendRange{
			Key:       bFrom + "_" + bTo,
			Label:     label,
			FullLabel: FormatRollingDateRange(bFrom, bTo),
			FromDate:  bFrom,
			ToDate:    bTo,
		})
		cur = bEnd.AddDate(0, 0, 1)
	}
	if len(out) == 0 || out[len(out)-1].ToDate != endStr || end.Before(start) {
		return nil
	}
	if days == 365 {
		counts := make(map[string]int, len(out))
		for _, r := range out {
			counts[r.Label]++
		}
		for i := range out {
			if counts[out[i].Label] > 1 {
				if t, _, err := ParseISOPlainDate(out[i].FromDate); err == nil {
					out[i].Label = t.Format("Jan 2")
				}
			}
		}
	}
	return out
}
