package ledger

import (
	"slices"
	"strings"
)

// NormalizeSpendingCategoryFilters trims and collapses whitespace in each
// category filter, deduplicates case-insensitively while preserving first-seen
// order, and omits empty entries. When categories has no non-empty entries, it
// falls back to legacySingle.
func NormalizeSpendingCategoryFilters(categories []string, legacySingle string) []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(raw string) {
		cleaned := strings.Join(strings.Fields(raw), " ")
		if cleaned == "" {
			return
		}
		low := strings.ToLower(cleaned)
		if _, exists := seen[low]; exists {
			return
		}
		seen[low] = struct{}{}
		out = append(out, cleaned)
	}
	for _, raw := range categories {
		add(raw)
	}
	if len(out) == 0 {
		add(legacySingle)
	}
	return out
}

// MatchesSpendingCategoryFilter reports whether category matches any filter
// case-insensitively (with blank category normalized to DefaultFallbackCategory).
// An empty filters slice matches every category.
func MatchesSpendingCategoryFilter(category string, filters []string) bool {
	if len(filters) == 0 {
		return true
	}
	cat := strings.TrimSpace(category)
	if cat == "" {
		cat = DefaultFallbackCategory
	}
	for _, f := range filters {
		ft := strings.TrimSpace(f)
		if ft != "" && strings.EqualFold(cat, ft) {
			return true
		}
	}
	return false
}

// MatchesAnySpendingCategorySlice reports whether alloc contains at least one
// non-zero slice matching any filter in filters (or always true when empty).
func MatchesAnySpendingCategorySlice(alloc map[string]int64, filters []string) bool {
	if len(filters) == 0 {
		return true
	}
	for cat, amt := range alloc {
		if amt != 0 && MatchesSpendingCategoryFilter(cat, filters) {
			return true
		}
	}
	return false
}

// MatchedSpendingCategorySliceAmount sums all category slices in alloc whose
// category matches any filter in filters using exact int64 minor units.
func MatchedSpendingCategorySliceAmount(alloc map[string]int64, filters []string) int64 {
	if len(filters) == 0 {
		return 0
	}
	var total int64
	for cat, amt := range alloc {
		if MatchesSpendingCategoryFilter(cat, filters) {
			total += amt
		}
	}
	return total
}

// MatchedSpendingCategoryDisplay returns a canonical display label for the
// matching non-zero category slices in alloc. It returns fallback when no
// filter is active or nothing matches, the slice label when one slice matches,
// or deterministically sorted comma-joined slice labels when multiple match.
func MatchedSpendingCategoryDisplay(alloc map[string]int64, filters []string, fallback string) string {
	if len(filters) == 0 {
		return fallback
	}
	var matched []string
	seen := make(map[string]struct{})
	for sliceCat, sliceMinor := range alloc {
		if sliceMinor == 0 || !MatchesSpendingCategoryFilter(sliceCat, filters) {
			continue
		}
		label := strings.TrimSpace(sliceCat)
		if label == "" {
			label = DefaultFallbackCategory
		}
		low := strings.ToLower(label)
		if _, exists := seen[low]; exists {
			continue
		}
		seen[low] = struct{}{}
		matched = append(matched, label)
	}
	if len(matched) == 0 {
		return fallback
	}
	if len(matched) == 1 {
		return matched[0]
	}
	slices.SortFunc(matched, func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	return strings.Join(matched, ", ")
}

// MatchesSpendingCategoryFilterWithExcludes reports whether category satisfies
// the optional include list and does not match any entry in exclude (case-insensitive,
// with blank category normalized to DefaultFallbackCategory). Exclude wins on overlap.
func MatchesSpendingCategoryFilterWithExcludes(category string, include, exclude []string) bool {
	if len(include) > 0 && !MatchesSpendingCategoryFilter(category, include) {
		return false
	}
	if len(exclude) > 0 && MatchesSpendingCategoryFilter(category, exclude) {
		return false
	}
	return true
}

// MatchesAnySpendingCategorySliceWithExcludes reports whether alloc contains at
// least one non-zero slice matching include (if non-empty) and not excluded by
// exclude (always true when both include and exclude are empty).
func MatchesAnySpendingCategorySliceWithExcludes(alloc map[string]int64, include, exclude []string) bool {
	if len(include) == 0 && len(exclude) == 0 {
		return true
	}
	for cat, amt := range alloc {
		if amt != 0 && MatchesSpendingCategoryFilterWithExcludes(cat, include, exclude) {
			return true
		}
	}
	return false
}

// MatchedSpendingCategorySliceAmountWithExcludes sums all category slices in alloc
// matching include (if non-empty) and not excluded by exclude using exact int64 minor units.
func MatchedSpendingCategorySliceAmountWithExcludes(alloc map[string]int64, include, exclude []string) int64 {
	if len(include) == 0 && len(exclude) == 0 {
		return 0
	}
	var total int64
	for cat, amt := range alloc {
		if MatchesSpendingCategoryFilterWithExcludes(cat, include, exclude) {
			total += amt
		}
	}
	return total
}

// MatchedSpendingCategoryDisplayWithExcludes returns a canonical display label for
// the matching non-zero category slices in alloc after applying include and exclude filters.
func MatchedSpendingCategoryDisplayWithExcludes(alloc map[string]int64, include, exclude []string, fallback string) string {
	if len(include) == 0 && len(exclude) == 0 {
		return fallback
	}
	var matched []string
	seen := make(map[string]struct{})
	for sliceCat, sliceMinor := range alloc {
		if sliceMinor == 0 || !MatchesSpendingCategoryFilterWithExcludes(sliceCat, include, exclude) {
			continue
		}
		label := strings.TrimSpace(sliceCat)
		if label == "" {
			label = DefaultFallbackCategory
		}
		low := strings.ToLower(label)
		if _, exists := seen[low]; exists {
			continue
		}
		seen[low] = struct{}{}
		matched = append(matched, label)
	}
	if len(matched) == 0 {
		return fallback
	}
	if len(matched) == 1 {
		return matched[0]
	}
	slices.SortFunc(matched, func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	return strings.Join(matched, ", ")
}

// ResolveActiveSpendingCategories canonicalizes normalized category filters
// against group-defined and observed category names (preserving filter order).
// It also returns single = resolved[0] only when len(resolved) == 1.
func ResolveActiveSpendingCategories(filters []string, groupCanon, observedCanon map[string]string) ([]string, string) {
	if len(filters) == 0 {
		return nil, ""
	}
	resolved := make([]string, 0, len(filters))
	for _, f := range filters {
		low := strings.ToLower(f)
		if canon, ok := groupCanon[low]; ok {
			resolved = append(resolved, canon)
		} else if avail, ok := observedCanon[low]; ok {
			resolved = append(resolved, avail)
		} else {
			resolved = append(resolved, f)
		}
	}
	single := ""
	if len(resolved) == 1 {
		single = resolved[0]
	}
	return resolved, single
}
