package ledger

import (
	"fmt"
	"strings"
	"time"
)

const (
	RecurringFrequencyWeekly  = "weekly"
	RecurringFrequencyMonthly = "monthly"
	RecurringFrequencyYearly  = "yearly"
	RecurringFrequencyCustom  = "custom"

	RecurringIntervalUnitDays   = "days"
	RecurringIntervalUnitWeeks  = "weeks"
	RecurringIntervalUnitMonths = "months"
	RecurringIntervalUnitYears  = "years"

	MaxRecurringIntervalDays   = 365
	MaxRecurringIntervalWeeks  = 52
	MaxRecurringIntervalMonths = 60
	MaxRecurringIntervalYears  = 10
)

// RecurringCadence represents a canonical recurring bill schedule.
// Presets use (weekly, 1, weeks), (monthly, 1, months), and (yearly, 1, years);
// all other valid intervals use frequency="custom".
type RecurringCadence struct {
	Frequency     string
	IntervalCount int
	IntervalUnit  string
}

// IsDayOfMonthAnchored reports whether the cadence advances by calendar months
// or years and therefore preserves an anchor day-of-month (1..31).
func (c RecurringCadence) IsDayOfMonthAnchored() bool {
	return c.IntervalUnit == RecurringIntervalUnitMonths || c.IntervalUnit == RecurringIntervalUnitYears
}

// ActivityPhrase returns a short human-readable cadence phrase suitable for
// activity log summaries (e.g., "monthly", "every day", "every 6 months").
func (c RecurringCadence) ActivityPhrase() string {
	switch c.Frequency {
	case RecurringFrequencyWeekly:
		return RecurringFrequencyWeekly
	case RecurringFrequencyMonthly:
		return RecurringFrequencyMonthly
	case RecurringFrequencyYearly:
		return RecurringFrequencyYearly
	}
	if c.IntervalCount == 1 && c.IntervalUnit == RecurringIntervalUnitDays {
		return "every day"
	}
	if c.IntervalCount == 1 {
		return "every " + strings.TrimSuffix(c.IntervalUnit, "s")
	}
	return fmt.Sprintf("every %d %s", c.IntervalCount, c.IntervalUnit)
}

func maxIntervalForUnit(unit string) (int, bool) {
	switch unit {
	case RecurringIntervalUnitDays:
		return MaxRecurringIntervalDays, true
	case RecurringIntervalUnitWeeks:
		return MaxRecurringIntervalWeeks, true
	case RecurringIntervalUnitMonths:
		return MaxRecurringIntervalMonths, true
	case RecurringIntervalUnitYears:
		return MaxRecurringIntervalYears, true
	default:
		return 0, false
	}
}

func canonicalPresetForInterval(count int, unit string) (string, bool) {
	if count != 1 {
		return "", false
	}
	switch unit {
	case RecurringIntervalUnitWeeks:
		return RecurringFrequencyWeekly, true
	case RecurringIntervalUnitMonths:
		return RecurringFrequencyMonthly, true
	case RecurringIntervalUnitYears:
		return RecurringFrequencyYearly, true
	default:
		return "", false
	}
}

// ResolveRecurringCadence validates and canonicalizes a recurring bill cadence.
// Empty frequency with zero intervalCount and empty unit defaults to monthly.
// Legacy aliases ("biweekly", "quarterly", "semiannual"/"semi-annual"/"semi_annual")
// normalize to custom intervals. Custom intervals equivalent to a preset
// (1 weeks, 1 months, 1 years) auto-canonicalize to weekly/monthly/yearly.
func ResolveRecurringCadence(rawFreq string, intervalCount int, rawUnit string) (RecurringCadence, error) {
	freq := strings.ToLower(strings.TrimSpace(rawFreq))
	unit := strings.ToLower(strings.TrimSpace(rawUnit))

	if freq == "" {
		if intervalCount == 0 && unit == "" {
			return RecurringCadence{
				Frequency:     RecurringFrequencyMonthly,
				IntervalCount: 1,
				IntervalUnit:  RecurringIntervalUnitMonths,
			}, nil
		}
		freq = RecurringFrequencyCustom
	}

	var presetTarget RecurringCadence
	hasTarget := true
	switch freq {
	case RecurringFrequencyWeekly:
		presetTarget = RecurringCadence{Frequency: RecurringFrequencyWeekly, IntervalCount: 1, IntervalUnit: RecurringIntervalUnitWeeks}
	case RecurringFrequencyMonthly:
		presetTarget = RecurringCadence{Frequency: RecurringFrequencyMonthly, IntervalCount: 1, IntervalUnit: RecurringIntervalUnitMonths}
	case RecurringFrequencyYearly:
		presetTarget = RecurringCadence{Frequency: RecurringFrequencyYearly, IntervalCount: 1, IntervalUnit: RecurringIntervalUnitYears}
	case "biweekly":
		presetTarget = RecurringCadence{Frequency: RecurringFrequencyCustom, IntervalCount: 2, IntervalUnit: RecurringIntervalUnitWeeks}
	case "quarterly":
		presetTarget = RecurringCadence{Frequency: RecurringFrequencyCustom, IntervalCount: 3, IntervalUnit: RecurringIntervalUnitMonths}
	case "semiannual", "semi-annual", "semi_annual":
		presetTarget = RecurringCadence{Frequency: RecurringFrequencyCustom, IntervalCount: 6, IntervalUnit: RecurringIntervalUnitMonths}
	case RecurringFrequencyCustom:
		hasTarget = false
	default:
		return RecurringCadence{}, fmt.Errorf("invalid recurring frequency %q (must be weekly, monthly, yearly, or custom)", rawFreq)
	}

	if hasTarget {
		if (intervalCount != 0 && intervalCount != presetTarget.IntervalCount) || (unit != "" && unit != presetTarget.IntervalUnit) {
			return RecurringCadence{}, fmt.Errorf(
				"frequency %q conflicts with interval (%d %s); use frequency=%q for custom intervals",
				rawFreq, intervalCount, unit, RecurringFrequencyCustom,
			)
		}
		return presetTarget, nil
	}

	maxCount, ok := maxIntervalForUnit(unit)
	if !ok {
		return RecurringCadence{}, fmt.Errorf("invalid interval_unit %q (must be days, weeks, months, or years)", rawUnit)
	}
	if intervalCount < 1 || intervalCount > maxCount {
		return RecurringCadence{}, fmt.Errorf("interval_count for %s must be between 1 and %d", unit, maxCount)
	}
	if canonicalFreq, isPreset := canonicalPresetForInterval(intervalCount, unit); isPreset {
		return RecurringCadence{
			Frequency:     canonicalFreq,
			IntervalCount: intervalCount,
			IntervalUnit:  unit,
		}, nil
	}
	return RecurringCadence{
		Frequency:     RecurringFrequencyCustom,
		IntervalCount: intervalCount,
		IntervalUnit:  unit,
	}, nil
}

// NormalizeRecurringCadenceOrDefault resolves raw cadence fields and falls back
// to monthly (1 month) when stored values are unexpectedly invalid.
func NormalizeRecurringCadenceOrDefault(rawFreq string, intervalCount int, rawUnit string) RecurringCadence {
	cad, err := ResolveRecurringCadence(rawFreq, intervalCount, rawUnit)
	if err != nil {
		return RecurringCadence{
			Frequency:     RecurringFrequencyMonthly,
			IntervalCount: 1,
			IntervalUnit:  RecurringIntervalUnitMonths,
		}
	}
	return cad
}

// ResolvePatchedRecurringCadence merges partial PATCH cadence updates against
// an existing RecurringCadence. Switching from a preset to "custom" requires
// both countPtr and unitPtr; switching to a preset ignores omitted interval
// pointers while rejecting mismatched explicit ones.
func ResolvePatchedRecurringCadence(existing RecurringCadence, freqPtr *string, countPtr *int, unitPtr *string) (RecurringCadence, error) {
	if freqPtr == nil && countPtr == nil && unitPtr == nil {
		return existing, nil
	}
	count, unit := 0, ""
	if freqPtr != nil {
		rawFreq := strings.TrimSpace(*freqPtr)
		if rawFreq == "" {
			return RecurringCadence{}, fmt.Errorf("frequency cannot be empty")
		}
		if strings.EqualFold(rawFreq, RecurringFrequencyCustom) && existing.Frequency == RecurringFrequencyCustom {
			count, unit = existing.IntervalCount, existing.IntervalUnit
		}
		if countPtr != nil {
			if *countPtr <= 0 {
				return RecurringCadence{}, fmt.Errorf("interval_count must be positive")
			}
			count = *countPtr
		}
		if unitPtr != nil {
			if strings.TrimSpace(*unitPtr) == "" {
				return RecurringCadence{}, fmt.Errorf("interval_unit cannot be empty")
			}
			unit = *unitPtr
		}
		return ResolveRecurringCadence(rawFreq, count, unit)
	}
	count, unit = existing.IntervalCount, existing.IntervalUnit
	if countPtr != nil {
		if *countPtr <= 0 {
			return RecurringCadence{}, fmt.Errorf("interval_count must be positive")
		}
		count = *countPtr
	}
	if unitPtr != nil {
		if strings.TrimSpace(*unitPtr) == "" {
			return RecurringCadence{}, fmt.Errorf("interval_unit cannot be empty")
		}
		unit = *unitPtr
	}
	return ResolveRecurringCadence(RecurringFrequencyCustom, count, unit)
}

// ValidateRecurringFrequency trims, lowercases, and validates a recurring bill
// frequency string without custom interval parameters. Empty input defaults to
// "monthly" for backward compatibility; legacy aliases ("biweekly", "quarterly",
// "semiannual") normalize to "custom".
func ValidateRecurringFrequency(raw string) (string, error) {
	cad, err := ResolveRecurringCadence(raw, 0, "")
	if err != nil {
		return "", err
	}
	return cad.Frequency, nil
}

// AdvanceRecurringCadenceDate advances an ISO YYYY-MM-DD date according to
// cadence using pure calendar arithmetic.
//
// For days (+N days) and weeks (+7*N days), anchorDay is ignored.
// For months (+N months) and years (+12*N months), anchorDay (clamped to >= 1)
// is clamped to the last calendar day of the target month so month-end and
// leap-day schedules recover their original day in subsequent periods.
func AdvanceRecurringCadenceDate(isoDate string, anchorDay int, cadence RecurringCadence) (string, error) {
	cad, err := ResolveRecurringCadence(cadence.Frequency, cadence.IntervalCount, cadence.IntervalUnit)
	if err != nil {
		return "", err
	}
	t, ok := parseStrictISODate(isoDate)
	if !ok {
		return "", fmt.Errorf("invalid ISO date %q: expected YYYY-MM-DD", isoDate)
	}

	switch cad.IntervalUnit {
	case RecurringIntervalUnitDays:
		next := t.AddDate(0, 0, cad.IntervalCount)
		if next.Year() > 9999 {
			return "", fmt.Errorf("next_run_date year %d exceeds maximum supported year 9999", next.Year())
		}
		return next.Format("2006-01-02"), nil
	case RecurringIntervalUnitWeeks:
		next := t.AddDate(0, 0, 7*cad.IntervalCount)
		if next.Year() > 9999 {
			return "", fmt.Errorf("next_run_date year %d exceeds maximum supported year 9999", next.Year())
		}
		return next.Format("2006-01-02"), nil
	case RecurringIntervalUnitMonths:
		return advanceCalendarMonths(t, anchorDay, cad.IntervalCount)
	case RecurringIntervalUnitYears:
		return advanceCalendarMonths(t, anchorDay, 12*cad.IntervalCount)
	default:
		return "", fmt.Errorf("unsupported recurring interval_unit %q", cad.IntervalUnit)
	}
}

// AdvanceRecurringDate advances an ISO YYYY-MM-DD date according to a preset or
// legacy alias frequency string using pure calendar arithmetic.
func AdvanceRecurringDate(isoDate string, anchorDay int, frequency string) (string, error) {
	cad, err := ResolveRecurringCadence(frequency, 0, "")
	if err != nil {
		return "", err
	}
	return AdvanceRecurringCadenceDate(isoDate, anchorDay, cad)
}

const maxRecurringAdvanceIterations = 10000

// NextUpcomingRecurringCadenceDate returns the first occurrence on or after asOf
// starting from storedNextRunDate. If storedNextRunDate >= asOf, it is returned
// unchanged. Otherwise it advances via AdvanceRecurringCadenceDate until >= asOf,
// returning an error if inputs are invalid or the safety iteration cap is hit.
func NextUpcomingRecurringCadenceDate(storedNextRunDate string, anchorDay int, cadence RecurringCadence, asOf string) (string, error) {
	cad, err := ResolveRecurringCadence(cadence.Frequency, cadence.IntervalCount, cadence.IntervalUnit)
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
		next, err := AdvanceRecurringCadenceDate(current, anchorDay, cad)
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

// NextUpcomingRecurringDate returns the first occurrence on or after asOf
// starting from storedNextRunDate for a preset or legacy alias frequency string.
func NextUpcomingRecurringDate(storedNextRunDate string, anchorDay int, frequency string, asOf string) (string, error) {
	cad, err := ResolveRecurringCadence(frequency, 0, "")
	if err != nil {
		return "", err
	}
	return NextUpcomingRecurringCadenceDate(storedNextRunDate, anchorDay, cad, asOf)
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
