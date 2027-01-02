package ledger

import (
	"slices"
	"testing"
)

func TestNormalizeSpendingCategoryFilters(t *testing.T) {
	tests := []struct {
		name         string
		categories   []string
		legacySingle string
		want         []string
	}{
		{
			name: "empty inputs",
			want: nil,
		},
		{
			name:         "legacy single fallback with whitespace",
			legacySingle: "  Home   Goods  ",
			want:         []string{"Home Goods"},
		},
		{
			name:         "categories wins over legacy single",
			categories:   []string{"Groceries", "Dining"},
			legacySingle: "Travel",
			want:         []string{"Groceries", "Dining"},
		},
		{
			name:         "blank categories falls back to legacy single",
			categories:   []string{"", "   \t "},
			legacySingle: "Utilities",
			want:         []string{"Utilities"},
		},
		{
			name:       "deduplicates case-insensitively preserving order",
			categories: []string{"  Groceries  ", "dining", "GROCERIES", "Home   Goods", "Dining"},
			want:       []string{"Groceries", "dining", "Home Goods"},
		},
		{
			name:       "preserves literal comma inside category name",
			categories: []string{"Health, Wellness", "Groceries"},
			want:       []string{"Health, Wellness", "Groceries"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := NormalizeSpendingCategoryFilters(tc.categories, tc.legacySingle)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("NormalizeSpendingCategoryFilters(%q, %q) = %q, want %q", tc.categories, tc.legacySingle, got, tc.want)
			}
		})
	}
}

func TestMatchesSpendingCategoryFilter(t *testing.T) {
	if !MatchesSpendingCategoryFilter("Groceries", nil) {
		t.Fatal("empty filter list should match any category")
	}
	if !MatchesSpendingCategoryFilter("", []string{DefaultFallbackCategory}) {
		t.Fatal("blank category should normalize to fallback category")
	}
	if !MatchesSpendingCategoryFilter("dining", []string{"Groceries", "Dining"}) {
		t.Fatal("should match case-insensitively")
	}
	if MatchesSpendingCategoryFilter("Travel", []string{"Groceries", "Dining"}) {
		t.Fatal("non-matching category should return false")
	}
	if !MatchesSpendingCategoryFilter("Groceries", []string{" groceries "}) {
		t.Fatal("should trim whitespace around filter entries")
	}
}

func TestSpendingCategorySliceHelpers(t *testing.T) {
	alloc := map[string]int64{
		"Groceries": 4505,
		"Dining":    2195,
		"Household": 3300,
		"Travel":    0,
	}

	if !MatchesAnySpendingCategorySlice(alloc, nil) {
		t.Fatal("empty filter should match any slice map")
	}
	if MatchesAnySpendingCategorySlice(alloc, []string{"Travel"}) {
		t.Fatal("zero-amount slice should not match")
	}
	if !MatchesAnySpendingCategorySlice(alloc, []string{"groceries", "dining"}) {
		t.Fatal("should match when at least one non-zero slice matches")
	}
	if got := MatchedSpendingCategorySliceAmount(alloc, []string{"groceries", "dining"}); got != 6700 {
		t.Fatalf("expected exact sum 6700, got %d", got)
	}
	if got := MatchedSpendingCategorySliceAmount(alloc, []string{"Pets"}); got != 0 {
		t.Fatalf("expected 0 for unmatched filter, got %d", got)
	}
	if got := MatchedSpendingCategorySliceAmount(alloc, nil); got != 0 {
		t.Fatalf("expected 0 for empty filter, got %d", got)
	}

	if got := MatchedSpendingCategoryDisplay(alloc, nil, "Mixed"); got != "Mixed" {
		t.Fatalf("expected fallback for empty filter, got %q", got)
	}
	if got := MatchedSpendingCategoryDisplay(alloc, []string{"dining"}, "Mixed"); got != "Dining" {
		t.Fatalf("expected canonical slice label Dining, got %q", got)
	}
	if got := MatchedSpendingCategoryDisplay(alloc, []string{"groceries", "dining"}, "Mixed"); got != "Dining, Groceries" {
		t.Fatalf("expected sorted comma-joined label 'Dining, Groceries', got %q", got)
	}
	if got := MatchedSpendingCategoryDisplay(alloc, []string{"Travel"}, "Mixed"); got != "Mixed" {
		t.Fatalf("expected fallback when only zero slice matches, got %q", got)
	}
	if got := MatchedSpendingCategoryDisplay(map[string]int64{"  ": 500}, []string{DefaultFallbackCategory}, "Fallback"); got != DefaultFallbackCategory {
		t.Fatalf("expected DefaultFallbackCategory for blank slice key, got %q", got)
	}
}

func TestResolveActiveSpendingCategories(t *testing.T) {
	groupCanon := map[string]string{"groceries": "Groceries", "dining": "Dining"}
	observedCanon := map[string]string{"pets": "Pets"}

	all, single := ResolveActiveSpendingCategories(nil, groupCanon, observedCanon)
	if len(all) != 0 || single != "" {
		t.Fatalf("expected empty result for nil filters, got (%v, %q)", all, single)
	}

	all, single = ResolveActiveSpendingCategories([]string{"dining"}, groupCanon, observedCanon)
	if !slices.Equal(all, []string{"Dining"}) || single != "Dining" {
		t.Fatalf("single filter mismatch: got (%v, %q)", all, single)
	}

	all, single = ResolveActiveSpendingCategories([]string{"pets", "groceries", "Custom"}, groupCanon, observedCanon)
	if !slices.Equal(all, []string{"Pets", "Groceries", "Custom"}) || single != "" {
		t.Fatalf("multi filter mismatch: got (%v, %q)", all, single)
	}
}
