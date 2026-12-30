package ledger

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// DefaultCurrency is the default ISO 4217 currency code for ledger records.
const DefaultCurrency = "USD"

// maxDecimalRateLen guards big.Rat parsing against oversized rate strings.
const maxDecimalRateLen = 64

var strictPositiveDecimalRe = regexp.MustCompile(`^(?:\d+(?:\.\d+)?|\.\d+)$`)

// ValidateSupportedCurrency trims and uppercases code and verifies it is a supported
// ledger currency (USD or JPY).
func ValidateSupportedCurrency(code string) (string, error) {
	normalized := strings.ToUpper(strings.TrimSpace(code))
	switch normalized {
	case "USD", "JPY":
		return normalized, nil
	default:
		return "", fmt.Errorf("unsupported currency %q: must be USD or JPY", code)
	}
}

// ValidatePositiveDecimalRate validates that raw (after trimming) is a strictly positive
// decimal number without signs, scientific notation, fractions, or NaN/Inf.
func ValidatePositiveDecimalRate(raw string) (string, error) {
	trimmed, _, err := parsePositiveDecimalRate(raw)
	if err != nil {
		return "", err
	}
	return trimmed, nil
}

func parsePositiveDecimalRate(raw string) (string, *big.Rat, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil, errors.New("exchange rate must not be empty")
	}
	if len(trimmed) > maxDecimalRateLen {
		return "", nil, fmt.Errorf("exchange rate exceeds maximum length of %d characters", maxDecimalRateLen)
	}
	if !strictPositiveDecimalRe.MatchString(trimmed) {
		return "", nil, fmt.Errorf("invalid exchange rate %q: must be a positive decimal number", raw)
	}
	rat, ok := new(big.Rat).SetString(trimmed)
	if !ok || rat.Sign() <= 0 {
		return "", nil, fmt.Errorf("invalid exchange rate %q: must be greater than zero", raw)
	}
	return trimmed, rat, nil
}

// CurrencyMinorUnitExponent returns the ISO 4217 minor-unit exponent for currency
// (e.g., USD/EUR/GBP/CAD/AUD → 2, JPY/KRW → 0, KWD/BHD/OMR → 3). Unknown codes default to 2.
func CurrencyMinorUnitExponent(currency string) int {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "JPY", "KRW":
		return 0
	case "KWD", "BHD", "OMR":
		return 3
	case "USD", "EUR", "GBP", "CAD", "AUD":
		return 2
	default:
		return 2
	}
}

func minorMagnitude(minor int64) (neg bool, mag uint64) {
	if minor < 0 {
		return true, uint64(-(minor + 1)) + 1 //nolint:gosec // G115: minor < 0 so -(minor+1) is in [0, math.MaxInt64]
	}
	return false, uint64(minor)
}

func formatUint64WithCommas(v uint64) string {
	s := strconv.FormatUint(v, 10)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + (len(s)-1)/3)
	lead := len(s) % 3
	if lead == 0 {
		lead = 3
	}
	b.WriteString(s[:lead])
	for i := lead; i < len(s); i += 3 {
		b.WriteByte(',')
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

// FormatMinor formats an integer minor-unit amount as USD (e.g., "$10.00", "-$5.00", "$0.00").
// It computes magnitude in uint64 so math.MinInt64 never overflows.
func FormatMinor(minor int64) string {
	neg, mag := minorMagnitude(minor)
	dollars := mag / 100
	rem := mag % 100
	if neg {
		return fmt.Sprintf("-$%d.%02d", dollars, rem)
	}
	return fmt.Sprintf("$%d.%02d", dollars, rem)
}

// FormatSignedMinor formats an integer minor-unit amount with an explicit leading "+"
// for positive values (e.g., "+$10.00", "-$5.00", "$0.00").
func FormatSignedMinor(minor int64) string {
	if minor > 0 {
		return "+" + FormatMinor(minor)
	}
	return FormatMinor(minor)
}

// FormatMinorCurrency formats an integer minor-unit amount for the given currency.
// JPY formats with 0 decimals and comma grouping (e.g., "¥5,000", "-¥5,000", "¥0").
// USD (and default) delegates to FormatMinor.
func FormatMinorCurrency(minor int64, currency string) string {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "JPY":
		neg, mag := minorMagnitude(minor)
		formatted := "¥" + formatUint64WithCommas(mag)
		if neg {
			return "-" + formatted
		}
		return formatted
	default:
		return FormatMinor(minor)
	}
}

// FormatSignedMinorCurrency formats an integer minor-unit amount for the given currency
// with an explicit leading "+" for positive values (e.g., "+¥5,000", "-¥5,000", "¥0").
func FormatSignedMinorCurrency(minor int64, currency string) string {
	if minor > 0 {
		return "+" + FormatMinorCurrency(minor, currency)
	}
	return FormatMinorCurrency(minor, currency)
}

// FormatMinorCurrencyGrouped formats an integer minor-unit amount with thousands comma
// grouping for all currencies (e.g., "$1,234.56", "-$1,234.56", "¥5,000").
func FormatMinorCurrencyGrouped(minor int64, currency string) string {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "JPY":
		return FormatMinorCurrency(minor, currency)
	default:
		neg, mag := minorMagnitude(minor)
		dollars := mag / 100
		rem := mag % 100
		formatted := fmt.Sprintf("$%s.%02d", formatUint64WithCommas(dollars), rem)
		if neg {
			return "-" + formatted
		}
		return formatted
	}
}

// ConvertMinorWithRate converts a non-negative minor-unit amount from srcCurrency to
// dstCurrency using exact big.Rat arithmetic and half-up rounding to the nearest integer
// minor unit of dstCurrency.
//
// For same-currency conversions, rateText may be empty or equal to "1".
// Small positive amounts that round below 0.5 destination minor units return 0; callers
// persisting strictly positive ledger amounts should check converted > 0.
func ConvertMinorWithRate(srcMinor int64, srcCurrency, dstCurrency, rateText string) (int64, error) {
	srcCode, err := ValidateSupportedCurrency(srcCurrency)
	if err != nil {
		return 0, fmt.Errorf("source currency: %w", err)
	}
	dstCode, err := ValidateSupportedCurrency(dstCurrency)
	if err != nil {
		return 0, fmt.Errorf("destination currency: %w", err)
	}
	if srcMinor < 0 {
		return 0, fmt.Errorf("source amount must be non-negative, got %d", srcMinor)
	}

	if srcCode == dstCode {
		if strings.TrimSpace(rateText) != "" {
			_, rat, err := parsePositiveDecimalRate(rateText)
			if err != nil {
				return 0, err
			}
			if rat.Cmp(big.NewRat(1, 1)) != 0 {
				return 0, fmt.Errorf("same-currency exchange rate for %s must be 1, got %q", srcCode, rateText)
			}
		}
		return srcMinor, nil
	}

	_, rateRat, err := parsePositiveDecimalRate(rateText)
	if err != nil {
		return 0, err
	}
	if srcMinor == 0 {
		return 0, nil
	}

	val := new(big.Rat).SetInt64(srcMinor)
	val.Mul(val, rateRat)

	expDiff := CurrencyMinorUnitExponent(dstCode) - CurrencyMinorUnitExponent(srcCode)
	if expDiff > 0 {
		scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(expDiff)), nil)
		val.Mul(val, new(big.Rat).SetInt(scale))
	} else if expDiff < 0 {
		scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-expDiff)), nil)
		val.Quo(val, new(big.Rat).SetInt(scale))
	}

	// Exact round half-up for non-negative rational num/denom:
	// increment quotient when 2*rem >= denom.
	denom := val.Denom()
	quot, rem := new(big.Int).QuoRem(val.Num(), denom, new(big.Int))
	doubleRem := new(big.Int).Lsh(rem, 1)
	if doubleRem.Cmp(denom) >= 0 {
		quot.Add(quot, big.NewInt(1))
	}
	if !quot.IsInt64() {
		return 0, fmt.Errorf("converted amount overflows int64 for %d %s -> %s at rate %q", srcMinor, srcCode, dstCode, strings.TrimSpace(rateText))
	}
	return quot.Int64(), nil
}

// AllocateExactWeights splits totalMinor across keys proportionally to non-negative
// integer weights using exact big.Int arithmetic and largest-remainder rounding.
// Leftover minor units go to keys with the largest exact remainders, tie-breaking by
// userID ascending. The returned amounts strictly sum to totalMinor.
func AllocateExactWeights(totalMinor int64, weights map[string]int64) (map[string]int64, error) {
	if totalMinor < 0 {
		return nil, fmt.Errorf("total minor units must be non-negative, got %d", totalMinor)
	}
	if len(weights) == 0 {
		return nil, errors.New("weights must not be empty")
	}

	sumW := new(big.Int)
	for userID, w := range weights {
		if userID == "" {
			return nil, errors.New("weight user ID must not be empty")
		}
		if w < 0 {
			return nil, fmt.Errorf("weight for %q must be non-negative, got %d", userID, w)
		}
		sumW.Add(sumW, big.NewInt(w))
	}
	if sumW.Sign() <= 0 {
		return nil, errors.New("sum of weights must be positive")
	}

	result := make(map[string]int64, len(weights))
	if totalMinor == 0 {
		for userID := range weights {
			result[userID] = 0
		}
		return result, nil
	}

	type remainderEntry struct {
		userID string
		rem    *big.Int
	}

	totalBig := big.NewInt(totalMinor)
	remainders := make([]remainderEntry, 0, len(weights))
	var assigned int64

	for userID, w := range weights {
		num := new(big.Int).Mul(totalBig, big.NewInt(w))
		q, r := new(big.Int).QuoRem(num, sumW, new(big.Int))
		floor := q.Int64()
		result[userID] = floor
		assigned += floor
		remainders = append(remainders, remainderEntry{userID: userID, rem: r})
	}

	slices.SortFunc(remainders, func(a, b remainderEntry) int {
		if c := b.rem.Cmp(a.rem); c != 0 {
			return c
		}
		if a.userID < b.userID {
			return -1
		}
		if a.userID > b.userID {
			return 1
		}
		return 0
	})

	leftover := totalMinor - assigned
	for i := int64(0); i < leftover; i++ {
		result[remainders[i].userID]++
	}
	return result, nil
}

// AllocateSignedExactWeights splits a positive, zero, or negative totalMinor across
// keys proportionally to non-negative integer weights using symmetric largest-remainder
// rounding: for negative totals, it returns the exact negation of
// AllocateExactWeights(-totalMinor, weights). The returned amounts strictly sum to totalMinor.
func AllocateSignedExactWeights(totalMinor int64, weights map[string]int64) (map[string]int64, error) {
	if totalMinor == math.MinInt64 {
		return nil, fmt.Errorf("total minor units %d overflows signed allocation", totalMinor)
	}
	if totalMinor >= 0 {
		return AllocateExactWeights(totalMinor, weights)
	}
	pos, err := AllocateExactWeights(-totalMinor, weights)
	if err != nil {
		return nil, err
	}
	neg := make(map[string]int64, len(pos))
	for k, v := range pos {
		neg[k] = -v
	}
	return neg, nil
}

// AllocateFloatWeights splits totalMinor across keys proportionally to non-negative
// finite float64 weights using exact big.Rat decimal parsing and largest-remainder
// rounding. Leftover minor units go to keys with the largest exact remainders,
// tie-breaking by userID ascending. The returned amounts strictly sum to totalMinor.
func AllocateFloatWeights(totalMinor int64, weights map[string]float64) (map[string]int64, error) {
	if totalMinor < 0 {
		return nil, fmt.Errorf("total minor units must be non-negative, got %d", totalMinor)
	}
	if len(weights) == 0 {
		return nil, errors.New("weights must not be empty")
	}

	ratWeights := make(map[string]*big.Rat, len(weights))
	sumW := new(big.Rat)
	for userID, w := range weights {
		if userID == "" {
			return nil, errors.New("weight user ID must not be empty")
		}
		r, err := parseFiniteNonNegRat(w)
		if err != nil {
			return nil, fmt.Errorf("weight for %q: %w", userID, err)
		}
		ratWeights[userID] = r
		sumW.Add(sumW, r)
	}
	if sumW.Sign() <= 0 {
		return nil, errors.New("sum of weights must be positive")
	}

	result := make(map[string]int64, len(weights))
	if totalMinor == 0 {
		for userID := range weights {
			result[userID] = 0
		}
		return result, nil
	}

	type remainderEntry struct {
		userID string
		rem    *big.Rat
	}

	totalRat := new(big.Rat).SetInt64(totalMinor)
	remainders := make([]remainderEntry, 0, len(weights))
	var assigned int64

	for userID, rw := range ratWeights {
		exact := new(big.Rat).Mul(totalRat, rw)
		exact.Quo(exact, sumW)
		q := new(big.Int).Quo(exact.Num(), exact.Denom())
		rem := new(big.Rat).Sub(exact, new(big.Rat).SetInt(q))
		floor := q.Int64()
		result[userID] = floor
		assigned += floor
		remainders = append(remainders, remainderEntry{userID: userID, rem: rem})
	}

	slices.SortFunc(remainders, func(a, b remainderEntry) int {
		if c := b.rem.Cmp(a.rem); c != 0 {
			return c
		}
		if a.userID < b.userID {
			return -1
		}
		if a.userID > b.userID {
			return 1
		}
		return 0
	})

	leftover := totalMinor - assigned
	for i := int64(0); i < leftover; i++ {
		result[remainders[i].userID]++
	}
	return result, nil
}

func parseFiniteNonNegRat(w float64) (*big.Rat, error) {
	if math.IsNaN(w) || math.IsInf(w, 0) {
		return nil, fmt.Errorf("must be a finite number, got %v", w)
	}
	if w < 0 {
		return nil, fmt.Errorf("must be non-negative, got %v", w)
	}
	s := strconv.FormatFloat(w, 'f', -1, 64)
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, fmt.Errorf("cannot parse %q as rational", s)
	}
	return r, nil
}
