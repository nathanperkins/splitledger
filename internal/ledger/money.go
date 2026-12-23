package ledger

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
)

// DefaultCurrency is the default ISO 4217 currency code for ledger records.
const DefaultCurrency = "USD"

// FormatCents formats an integer cent amount as USD (e.g., "$10.00", "-$5.00", "$0.00").
// It computes magnitude in uint64 so math.MinInt64 never overflows.
func FormatCents(cents int64) string {
	neg := cents < 0
	var mag uint64
	if neg {
		mag = uint64(-(cents + 1)) + 1
	} else {
		mag = uint64(cents)
	}
	dollars := mag / 100
	rem := mag % 100
	if neg {
		return fmt.Sprintf("-$%d.%02d", dollars, rem)
	}
	return fmt.Sprintf("$%d.%02d", dollars, rem)
}

// FormatSignedCents formats an integer cent amount with an explicit leading "+"
// for positive values (e.g., "+$10.00", "-$5.00", "$0.00").
func FormatSignedCents(cents int64) string {
	if cents > 0 {
		return "+" + FormatCents(cents)
	}
	return FormatCents(cents)
}

// AllocateExactWeights splits totalCents across keys proportionally to non-negative
// integer weights using exact big.Int arithmetic and largest-remainder rounding.
// Leftover cents go to keys with the largest exact remainders, tie-breaking by
// userID ascending. The returned amounts strictly sum to totalCents.
func AllocateExactWeights(totalCents int64, weights map[string]int64) (map[string]int64, error) {
	if totalCents < 0 {
		return nil, fmt.Errorf("total cents must be non-negative, got %d", totalCents)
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
	if totalCents == 0 {
		for userID := range weights {
			result[userID] = 0
		}
		return result, nil
	}

	type remainderEntry struct {
		userID string
		rem    *big.Int
	}

	totalBig := big.NewInt(totalCents)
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

	leftover := totalCents - assigned
	for i := int64(0); i < leftover; i++ {
		result[remainders[i].userID]++
	}
	return result, nil
}

// AllocateFloatWeights splits totalCents across keys proportionally to non-negative
// finite float64 weights using exact big.Rat decimal parsing and largest-remainder
// rounding. Leftover cents go to keys with the largest exact remainders,
// tie-breaking by userID ascending. The returned amounts strictly sum to totalCents.
func AllocateFloatWeights(totalCents int64, weights map[string]float64) (map[string]int64, error) {
	if totalCents < 0 {
		return nil, fmt.Errorf("total cents must be non-negative, got %d", totalCents)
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
	if totalCents == 0 {
		for userID := range weights {
			result[userID] = 0
		}
		return result, nil
	}

	type remainderEntry struct {
		userID string
		rem    *big.Rat
	}

	totalRat := new(big.Rat).SetInt64(totalCents)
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

	leftover := totalCents - assigned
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
