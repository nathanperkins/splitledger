package ledger

import (
	"fmt"
	"strings"
	"time"
)

const (
	RecurringFrequencyWeekly    = "weekly"
	RecurringFrequencyBiweekly  = "biweekly"
	RecurringFrequencyMonthly   = "monthly"
	RecurringFrequencyQuarterly = "quarterly"
	RecurringFrequencyYearly    = "yearly"
)

// ValidateRecurringFrequency trims, lowercases, and validates a recurring bill
// frequency. Empty input defaults to "monthly" for backward compatibility.
func ValidateRecurringFrequency(raw string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" {
		return RecurringFrequencyMonthly, nil
	}
	switch norm {
	case RecurringFrequencyWeekly,
		RecurringFrequencyBiweekly,
		RecurringFrequencyMonthly,
		RecurringFrequencyQuarterly,
		RecurringFrequencyYearly:
		return norm, nil
	default:
		return "", fmt.Errorf("invalid recurring frequency %q (must be weekly, biweekly, monthly, quarterly, or yearly)", raw)
	}
}

// AdvanceRecurringDate advances an ISO YYYY-MM-DD date according to frequency
// using pure calendar arithmetic.
//
// For weekly (+7 days) and biweekly (+14 days), anchorDay is ignored.
// For monthly (+1 month), quarterly (+3 months), and yearly (+1 year),
// anchorDay (clamped to >= 1) is clamped to the last calendar day of the target
// month so month-end and leap-day schedules recover their original day in
// subsequent periods (e.g., Jan 31 -> Feb 28 -> Mar 31, Feb 29 2024 -> Feb 28
// 2025 -> Feb 29 2028).
func AdvanceRecurringDate(isoDate string, anchorDay int, frequency string) (string, error) {
	freq, err := ValidateRecurringFrequency(frequency)
	if err != nil {
		return "", err
	}
	t, ok := parseStrictISODate(isoDate)
	if !ok {
		return "", fmt.Errorf("invalid ISO date %q: expected YYYY-MM-DD", isoDate)
	}

	switch freq {
	case RecurringFrequencyWeekly:
		next := t.AddDate(0, 0, 7)
		if next.Year() > 9999 {
			return "", fmt.Errorf("next_run_date year %d exceeds maximum supported year 9999", next.Year())
		}
		return next.Format("2006-01-02"), nil
	case RecurringFrequencyBiweekly:
		next := t.AddDate(0, 0, 14)
		if next.Year() > 9999 {
			return "", fmt.Errorf("next_run_date year %d exceeds maximum supported year 9999", next.Year())
		}
		return next.Format("2006-01-02"), nil
	case RecurringFrequencyMonthly:
		return advanceCalendarMonths(t, anchorDay, 1)
	case RecurringFrequencyQuarterly:
		return advanceCalendarMonths(t, anchorDay, 3)
	case RecurringFrequencyYearly:
		return advanceCalendarMonths(t, anchorDay, 12)
	default:
		return "", fmt.Errorf("unsupported recurring frequency %q", freq)
	}
}

const maxRecurringAdvanceIterations = 10000

// NextUpcomingRecurringDate returns the first occurrence on or after asOf
// starting from storedNextRunDate. If storedNextRunDate >= asOf, it is returned
// unchanged. Otherwise it advances via AdvanceRecurringDate until >= asOf,
// returning an error if inputs are invalid or the safety iteration cap is hit.
func NextUpcomingRecurringDate(storedNextRunDate string, anchorDay int, frequency string, asOf string) (string, error) {
	freq, err := ValidateRecurringFrequency(frequency)
	if err != nil {
		return "", err
	}
	if _, ok := parseStrictISODate(storedNextRunDate); !ok {
		return "", fmt.Errorf("invalid ISO date %q: expected YYYY-MM-DD", storedNextRunDate)
	}
	if _, ok := parseStrictISODate(asOf); !ok {
		return "", fmt.Errorf("invalid ISO date %q: expected YYYY-MM-DD", asOf)
	}
	if storedNextRunDate >= asOf {
		return storedNextRunDate, nil
	}
	current := storedNextRunDate
	for range maxRecurringAdvanceIterations {
		next, err := AdvanceRecurringDate(current, anchorDay, freq)
		if err != nil {
			return "", err
		}
		if next <= current {
			return "", fmt.Errorf("recurring date failed to advance from %q", current)
		}
		current = next
		if current >= asOf {
			return current, nil
		}
	}
	return "", fmt.Errorf("exceeded %d iterations advancing recurring date from %q to %q", maxRecurringAdvanceIterations, storedNextRunDate, asOf)
}

func advanceCalendarMonths(t time.Time, anchorDay int, addMonths int) (string, error) {
	year, month, _ := t.Date()
	totalMonths := year*12 + int(month-1) + addMonths
	nextYear := totalMonths / 12
	nextMonth := time.Month(totalMonths%12 + 1)
	if nextYear > 9999 {
		return "", fmt.Errorf("next_run_date year %d exceeds maximum supported year 9999", nextYear)
	}
	// Day 0 of (nextMonth + 1) resolves to the last calendar day of nextMonth.
	lastDay := time.Date(nextYear, nextMonth+1, 0, 0, 0, 0, 0, time.UTC).Day()
	day := anchorDay
	if day < 1 {
		day = 1
	}
	if day > lastDay {
		day = lastDay
	}
	return fmt.Sprintf("%04d-%02d-%02d", nextYear, int(nextMonth), day), nil
}
