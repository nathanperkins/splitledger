package ledger

import (
	"fmt"
	"math/big"
	"slices"
	"strings"
)

// CategorySlice represents a single category's exact minor-unit allocation of an expense or refund.
type CategorySlice struct {
	Category    string
	AmountMinor int64
}

// EffectiveItemCategory returns the effective category for a line item, falling back to
// parentCategory when itemCategory is blank, and DefaultFallbackCategory when both are blank.
func EffectiveItemCategory(itemCategory, parentCategory string) string {
	if c := strings.TrimSpace(itemCategory); c != "" {
		return c
	}
	if p := strings.TrimSpace(parentCategory); p != "" {
		return p
	}
	return DefaultFallbackCategory
}

// CanonicalizeItemCategory validates an optional per-item category override against
// groupCategories. Empty strings mean "inherit parent category" and return "".
// Valid overrides matching parentCategory case-insensitively also collapse to "".
func CanonicalizeItemCategory(requested, parentCategory string, groupCategories []string) (string, error) {
	if strings.TrimSpace(requested) == "" {
		return "", nil
	}
	resolved, err := ResolveCategory(requested, groupCategories)
	if err != nil {
		return "", err
	}
	parent := strings.TrimSpace(parentCategory)
	if parent != "" && strings.EqualFold(resolved, parent) {
		return "", nil
	}
	return resolved, nil
}

// SumItemsTotalBig computes sum(item.AmountMinor) + taxMinor + tipMinor using big.Int.
func SumItemsTotalBig(items []ExpenseItem, taxMinor, tipMinor int64) *big.Int {
	total := new(big.Int)
	for _, it := range items {
		total.Add(total, big.NewInt(it.AmountMinor))
	}
	total.Add(total, big.NewInt(taxMinor))
	total.Add(total, big.NewInt(tipMinor))
	return total
}

// ItemsTotalMatches reports whether sum(items.AmountMinor) + taxMinor + tipMinor
// equals amountMinor exactly using arbitrary-precision arithmetic.
// Negative amounts are allowed only on proportional items.
func ItemsTotalMatches(items []ExpenseItem, taxMinor, tipMinor, amountMinor int64) bool {
	if len(items) == 0 {
		return true
	}
	if taxMinor < 0 || tipMinor < 0 || amountMinor < 0 {
		return false
	}
	for _, it := range items {
		if it.AmountMinor < 0 && NormalizeItemAllocationMode(it.AllocationMode) != ItemAllocationProportional {
			return false
		}
	}
	return SumItemsTotalBig(items, taxMinor, tipMinor).Cmp(big.NewInt(amountMinor)) == 0
}

// ValidateItemsTotal enforces that whenever items are attached to an expense,
// sum(items.AmountMinor) + taxMinor + tipMinor equals amountMinor exactly.
func ValidateItemsTotal(items []ExpenseItem, taxMinor, tipMinor, amountMinor int64, currency string) error {
	if len(items) == 0 {
		return nil
	}
	total := SumItemsTotalBig(items, taxMinor, tipMinor)
	if total.Cmp(big.NewInt(amountMinor)) != 0 {
		got := formatBigMinor(total)
		if total.IsInt64() {
			got = FormatMinorCurrency(total.Int64(), currency)
		}
		return fmt.Errorf("line items + tax + tip (%s) must match expense total (%s)", got, FormatMinorCurrency(amountMinor, currency))
	}
	return nil
}

func resolveCanonicalMapKey(raw string, canonicalByLower map[string]string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		trimmed = DefaultFallbackCategory
	}
	low := strings.ToLower(trimmed)
	if canon, ok := canonicalByLower[low]; ok {
		return canon
	}
	canonicalByLower[low] = trimmed
	return trimmed
}

// AllocateExpenseCategories distributes an expense's amountMinor across effective item
// categories (with taxMinor, tipMinor, and uncategorized proportional items allocated
// proportionally via signed largest-remainder rounding to the exact cent). It never
// double-counts the parent total.
//
// If len(items) == 0, if a legacy DB row has items + tax + tip != amountMinor, if a
// negative proportional item carries an explicit category, or if any resulting slice
// would be negative due to a steep discount, it falls back strictly to parentCategory
// with amountMinor.
func AllocateExpenseCategories(
	parentCategory string,
	amountMinor int64,
	items []ExpenseItem,
	taxMinor int64,
	tipMinor int64,
	canonicalCat func(string) string,
) map[string]int64 {
	canon := func(s string) string {
		if canonicalCat != nil {
			return canonicalCat(s)
		}
		return s
	}
	effParent := canon(EffectiveItemCategory("", parentCategory))
	if amountMinor <= 0 || len(items) == 0 {
		return map[string]int64{effParent: amountMinor}
	}
	if !ItemsTotalMatches(items, taxMinor, tipMinor, amountMinor) {
		return map[string]int64{effParent: amountMinor}
	}

	canonicalByLower := make(map[string]string)
	subByCatBig := make(map[string]*big.Int)
	countByCat := make(map[string]int64)
	explicitPropByCatBig := make(map[string]*big.Int)
	subSumBig := new(big.Int)
	uncatPropSumBig := new(big.Int)

	for _, it := range items {
		mode := NormalizeItemAllocationMode(it.AllocationMode)
		if mode == ItemAllocationProportional {
			if strings.TrimSpace(it.Category) != "" {
				if it.AmountMinor < 0 {
					return map[string]int64{effParent: amountMinor}
				}
				cat := resolveCanonicalMapKey(canon(strings.TrimSpace(it.Category)), canonicalByLower)
				if explicitPropByCatBig[cat] == nil {
					explicitPropByCatBig[cat] = new(big.Int)
				}
				explicitPropByCatBig[cat].Add(explicitPropByCatBig[cat], big.NewInt(it.AmountMinor))
			} else {
				uncatPropSumBig.Add(uncatPropSumBig, big.NewInt(it.AmountMinor))
			}
			continue
		}
		cat := resolveCanonicalMapKey(canon(EffectiveItemCategory(it.Category, effParent)), canonicalByLower)
		if subByCatBig[cat] == nil {
			subByCatBig[cat] = new(big.Int)
		}
		subByCatBig[cat].Add(subByCatBig[cat], big.NewInt(it.AmountMinor))
		countByCat[cat]++
		subSumBig.Add(subSumBig, big.NewInt(it.AmountMinor))
	}

	if len(subByCatBig) == 0 {
		return map[string]int64{effParent: amountMinor}
	}

	if !subSumBig.IsInt64() {
		return map[string]int64{effParent: amountMinor}
	}
	subByCat := make(map[string]int64, len(subByCatBig))
	for cat, v := range subByCatBig {
		if !v.IsInt64() {
			return map[string]int64{effParent: amountMinor}
		}
		subByCat[cat] = v.Int64()
	}
	explicitPropByCat := make(map[string]int64, len(explicitPropByCatBig))
	for cat, v := range explicitPropByCatBig {
		if !v.IsInt64() {
			return map[string]int64{effParent: amountMinor}
		}
		explicitPropByCat[cat] = v.Int64()
	}

	propNetBig := new(big.Int).Add(big.NewInt(taxMinor), big.NewInt(tipMinor))
	propNetBig.Add(propNetBig, uncatPropSumBig)
	if !propNetBig.IsInt64() {
		return map[string]int64{effParent: amountMinor}
	}

	if len(subByCat) == 1 && len(explicitPropByCat) == 0 {
		for cat := range subByCat {
			return map[string]int64{cat: amountMinor}
		}
	}

	weights := subByCat
	if subSumBig.Sign() == 0 {
		weights = countByCat
	}
	propAlloc, err := AllocateSignedExactWeights(propNetBig.Int64(), weights)
	if err != nil {
		return map[string]int64{effParent: amountMinor}
	}

	out := make(map[string]int64, len(subByCat)+len(explicitPropByCat))
	for cat, sub := range subByCat {
		val := new(big.Int).Add(big.NewInt(sub), big.NewInt(propAlloc[cat]))
		if !val.IsInt64() || val.Sign() < 0 {
			return map[string]int64{effParent: amountMinor}
		}
		out[cat] = val.Int64()
	}
	for cat, amt := range explicitPropByCat {
		val := new(big.Int).Add(big.NewInt(out[cat]), big.NewInt(amt))
		if !val.IsInt64() || val.Sign() < 0 {
			return map[string]int64{effParent: amountMinor}
		}
		out[cat] = val.Int64()
	}
	return out
}

// AllocateRefundCategories distributes refund.AmountMinor across categories with exact
// cent conservation (sum of returned values strictly equals refund.AmountMinor).
//
// For items-mode refunds, refunded item amounts are assigned directly to each refunded
// expense item's effective category (plus any positive residual proportionally).
// For full, proportional, custom, or unreconciled refunds, refund.AmountMinor is
// allocated proportionally across the parent expense's category slices.
func AllocateRefundCategories(
	parentCategory string,
	parentAmountMinor int64,
	parentItems []ExpenseItem,
	parentTaxMinor int64,
	parentTipMinor int64,
	refund Refund,
	canonicalCat func(string) string,
) map[string]int64 {
	canon := func(s string) string {
		if canonicalCat != nil {
			return canonicalCat(s)
		}
		return s
	}
	effParent := canon(EffectiveItemCategory("", parentCategory))
	if refund.AmountMinor <= 0 {
		return map[string]int64{effParent: refund.AmountMinor}
	}

	if refund.Mode == RefundItems && len(refund.RefundedItems) > 0 && len(parentItems) > 0 &&
		ItemsTotalMatches(parentItems, parentTaxMinor, parentTipMinor, parentAmountMinor) {
		itemByID := make(map[string]ExpenseItem, len(parentItems))
		for _, it := range parentItems {
			itemByID[it.ID] = it
		}
		canonicalByLower := make(map[string]string)
		byCat := make(map[string]int64)
		var matchedSum int64
		allMatched := true
		for _, sel := range refund.RefundedItems {
			it, ok := itemByID[sel.ExpenseItemID]
			if !ok {
				allMatched = false
				continue
			}
			if sel.AmountMinor < 0 {
				allMatched = false
				break
			}
			cat := resolveCanonicalMapKey(canon(EffectiveItemCategory(it.Category, effParent)), canonicalByLower)
			byCat[cat] += sel.AmountMinor
			matchedSum += sel.AmountMinor
		}
		if len(byCat) > 0 && allMatched && matchedSum == refund.AmountMinor {
			return byCat
		}
		if len(byCat) > 0 && allMatched && matchedSum > 0 && matchedSum < refund.AmountMinor {
			diff := refund.AmountMinor - matchedSum
			remAlloc, err := AllocateExactWeights(diff, byCat)
			if err == nil {
				for cat, extra := range remAlloc {
					byCat[cat] += extra
				}
				return byCat
			}
		}
	}

	parentSlices := AllocateExpenseCategories(parentCategory, parentAmountMinor, parentItems, parentTaxMinor, parentTipMinor, canonicalCat)
	if len(parentSlices) <= 1 {
		for cat := range parentSlices {
			return map[string]int64{cat: refund.AmountMinor}
		}
		return map[string]int64{effParent: refund.AmountMinor}
	}

	// Ensure weights sum positively before proportional allocation.
	var weightSum int64
	for _, w := range parentSlices {
		if w > 0 {
			weightSum += w
		}
	}
	if weightSum <= 0 {
		return map[string]int64{effParent: refund.AmountMinor}
	}
	if refund.AmountMinor == weightSum {
		return parentSlices
	}
	alloc, err := AllocateExactWeights(refund.AmountMinor, parentSlices)
	if err != nil {
		return map[string]int64{effParent: refund.AmountMinor}
	}
	return alloc
}

// SortedCategorySlices converts a category->minor map into a deterministically ordered slice
// (AmountMinor descending, then category name case-insensitive ascending), omitting zero entries
// unless all entries are zero.
func SortedCategorySlices(alloc map[string]int64) []CategorySlice {
	if len(alloc) == 0 {
		return nil
	}
	out := make([]CategorySlice, 0, len(alloc))
	for cat, amt := range alloc {
		if amt == 0 {
			continue
		}
		out = append(out, CategorySlice{Category: cat, AmountMinor: amt})
	}
	if len(out) == 0 {
		return nil
	}
	slices.SortFunc(out, func(a, b CategorySlice) int {
		if a.AmountMinor != b.AmountMinor {
			if a.AmountMinor > b.AmountMinor {
				return -1
			}
			return 1
		}
		if ca, cb := strings.ToLower(a.Category), strings.ToLower(b.Category); ca != cb {
			return strings.Compare(ca, cb)
		}
		return strings.Compare(a.Category, b.Category)
	})
	return out
}
