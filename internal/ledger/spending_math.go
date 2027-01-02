package ledger

import (
	"math"
	"math/big"
)

// ScaleCategorySlices allocates targetMinor across an existing category->minor map
// using exact integer largest-remainder rounding so slices strictly sum to targetMinor.
func ScaleCategorySlices(targetMinor int64, slices map[string]int64, fallbackCategory string) map[string]int64 {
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
	scaled, err := AllocateExactWeights(targetMinor, slices)
	if err != nil {
		return map[string]int64{fallbackCategory: targetMinor}
	}
	return scaled
}

// RoundHalfAwayFromZeroBigDiv divides numerator by positive denominator, rounding half away from zero.
func RoundHalfAwayFromZeroBigDiv(numerator *big.Int, denominator int64) int64 {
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

// RoundHalfAwayFromZeroMulDiv computes (a * b) / denominator using arbitrary-precision intermediates.
func RoundHalfAwayFromZeroMulDiv(a, b, denominator int64) int64 {
	if denominator <= 0 {
		return 0
	}
	prod := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	return RoundHalfAwayFromZeroBigDiv(prod, denominator)
}

// ComputeDeltaPct returns delta / prior rounded to 0.1 percentage points, or nil when prior <= 0.
func ComputeDeltaPct(delta, prior int64) *float64 {
	if prior <= 0 {
		return nil
	}
	pct := math.Round((float64(delta)/float64(prior))*1000) / 10
	if pct == 0 {
		pct = 0
	}
	return &pct
}

// CmpAbsInt64Desc orders two int64 values by descending absolute magnitude without int64 overflow.
func CmpAbsInt64Desc(a, b int64) int {
	absA := new(big.Int).Abs(big.NewInt(a))
	absB := new(big.Int).Abs(big.NewInt(b))
	return absB.Cmp(absA)
}
