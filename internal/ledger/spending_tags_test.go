package ledger

import (
	"slices"
	"testing"
)

func TestNormalizeSpendingTagFilters(t *testing.T) {
	tests := []struct {
		name         string
		tags         []string
		legacySingle string
		want         []string
	}{
		{name: "empty", tags: nil, legacySingle: "", want: nil},
		{name: "whitespace only", tags: []string{"  ", "# "}, legacySingle: "   ", want: nil},
		{name: "legacy fallback", tags: nil, legacySingle: " #Weekly Run ", want: []string{"weekly-run"}},
		{name: "whitespace tags fall back to legacy", tags: []string{"  "}, legacySingle: "#Trip", want: []string{"trip"}},
		{name: "tags take precedence over legacy", tags: []string{"#Food", "Weekly"}, legacySingle: "ignored", want: []string{"food", "weekly"}},
		{name: "dedup preserves first-seen order", tags: []string{"Weekly", "#food", "WEEKLY", "date night", "#date-night"}, legacySingle: "", want: []string{"weekly", "food", "date-night"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := NormalizeSpendingTagFilters(tc.tags, tc.legacySingle)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("NormalizeSpendingTagFilters(%v, %q) = %v, want %v", tc.tags, tc.legacySingle, got, tc.want)
			}
		})
	}
}

func TestMatchesSpendingTagFilters(t *testing.T) {
	tests := []struct {
		name           string
		itemTags       []string
		filterTags     []string
		filterUntagged bool
		want           bool
	}{
		{name: "unfiltered matches tagged", itemTags: []string{"weekly"}, want: true},
		{name: "unfiltered matches untagged", itemTags: nil, want: true},
		{name: "untagged only matches untagged", itemTags: nil, filterUntagged: true, want: true},
		{name: "untagged only rejects tagged", itemTags: []string{"weekly"}, filterUntagged: true, want: false},
		{name: "single tag matches normalized item tag", itemTags: []string{"#Weekly Run"}, filterTags: []string{"weekly-run"}, want: true},
		{name: "multi tag OR matches first", itemTags: []string{"food"}, filterTags: []string{"food", "trip"}, want: true},
		{name: "multi tag OR matches second", itemTags: []string{"trip"}, filterTags: []string{"food", "trip"}, want: true},
		{name: "multi tag OR rejects non-matching", itemTags: []string{"bills"}, filterTags: []string{"food", "trip"}, want: false},
		{name: "multi tag OR rejects untagged", itemTags: nil, filterTags: []string{"food", "trip"}, want: false},
		{name: "tag plus untagged matches tag", itemTags: []string{"food"}, filterTags: []string{"food"}, filterUntagged: true, want: true},
		{name: "tag plus untagged matches untagged", itemTags: nil, filterTags: []string{"food"}, filterUntagged: true, want: true},
		{name: "tag plus untagged rejects other tag", itemTags: []string{"bills"}, filterTags: []string{"food"}, filterUntagged: true, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := MatchesSpendingTagFilters(tc.itemTags, tc.filterTags, tc.filterUntagged)
			if got != tc.want {
				t.Fatalf("MatchesSpendingTagFilters(%v, %v, %v) = %v, want %v", tc.itemTags, tc.filterTags, tc.filterUntagged, got, tc.want)
			}
		})
	}
}

func TestResolveActiveSpendingTags(t *testing.T) {
	if list, single := ResolveActiveSpendingTags(nil); list != nil || single != "" {
		t.Fatalf("expected nil, empty; got %v, %q", list, single)
	}
	if list, single := ResolveActiveSpendingTags([]string{"weekly"}); !slices.Equal(list, []string{"weekly"}) || single != "weekly" {
		t.Fatalf("single mismatch: %v, %q", list, single)
	}
	if list, single := ResolveActiveSpendingTags([]string{"weekly", "food"}); !slices.Equal(list, []string{"weekly", "food"}) || single != "" {
		t.Fatalf("multi mismatch: %v, %q", list, single)
	}
}

func TestMatchesSpendingTagFiltersWithExcludes(t *testing.T) {
	tests := []struct {
		name            string
		itemTags        []string
		includeTags     []string
		includeUntagged bool
		excludeTags     []string
		excludeUntagged bool
		want            bool
	}{
		{name: "unfiltered matches tagged", itemTags: []string{"racing"}, want: true},
		{name: "unfiltered matches untagged", itemTags: nil, want: true},
		{name: "exclude tag drops matching item", itemTags: []string{"racing", "sim-racing"}, excludeTags: []string{"sim-racing"}, want: false},
		{name: "exclude tag keeps non-matching item", itemTags: []string{"racing", "track-day"}, excludeTags: []string{"sim-racing"}, want: true},
		{name: "exclude tag keeps untagged item", itemTags: nil, excludeTags: []string{"sim-racing"}, want: true},
		{name: "include racing exclude sim-racing keeps real racing", itemTags: []string{"racing", "track-day"}, includeTags: []string{"racing"}, excludeTags: []string{"sim-racing"}, want: true},
		{name: "include racing exclude sim-racing drops overlap", itemTags: []string{"#Racing", "#Sim Racing"}, includeTags: []string{"racing"}, excludeTags: []string{"sim-racing"}, want: false},
		{name: "include racing exclude sim-racing drops untagged", itemTags: nil, includeTags: []string{"racing"}, excludeTags: []string{"sim-racing"}, want: false},
		{name: "exclude untagged keeps tagged", itemTags: []string{"racing"}, excludeUntagged: true, want: true},
		{name: "exclude untagged drops untagged", itemTags: nil, excludeUntagged: true, want: false},
		{name: "exclude wins when untagged both included and excluded", itemTags: nil, includeUntagged: true, excludeUntagged: true, want: false},
		{name: "include tag plus include untagged minus exclude untagged keeps tag", itemTags: []string{"racing"}, includeTags: []string{"racing"}, includeUntagged: true, excludeUntagged: true, want: true},
		{name: "include tag plus include untagged minus exclude untagged drops untagged", itemTags: nil, includeTags: []string{"racing"}, includeUntagged: true, excludeUntagged: true, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := MatchesSpendingTagFiltersWithExcludes(tc.itemTags, tc.includeTags, tc.includeUntagged, tc.excludeTags, tc.excludeUntagged)
			if got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTagCatalog(t *testing.T) {
	var empty TagCatalog
	if got := empty.Tags(); got == nil || len(got) != 0 {
		t.Fatalf("empty Tags() = %#v, want non-nil empty slice", got)
	}
	if empty.HasUntagged() {
		t.Fatalf("empty HasUntagged() = true, want false")
	}

	var onlyTags TagCatalog
	onlyTags.RecordTagsOnly(nil)
	onlyTags.RecordTagsOnly([]string{"  ", "#"})
	onlyTags.RecordTagsOnly([]string{"#Zebra", "alpha", "  ALPHA  "})
	if onlyTags.HasUntagged() {
		t.Fatalf("RecordTagsOnly must not set HasUntagged")
	}
	if want := []string{"alpha", "zebra"}; !slices.Equal(onlyTags.Tags(), want) {
		t.Fatalf("onlyTags.Tags() = %v, want %v", onlyTags.Tags(), want)
	}

	var mixed TagCatalog
	mixed.Record([]string{"#Japan-2026", "travel", "JAPAN-2026"})
	mixed.Record([]string{"groceries"})
	if mixed.HasUntagged() {
		t.Fatalf("expected HasUntagged=false before blank/nil Record")
	}
	mixed.Record([]string{"  ", "# "})
	if !mixed.HasUntagged() {
		t.Fatalf("expected HasUntagged=true after whitespace-only Record")
	}
	if want := []string{"groceries", "japan-2026", "travel"}; !slices.Equal(mixed.Tags(), want) {
		t.Fatalf("mixed.Tags() = %v, want %v", mixed.Tags(), want)
	}
}
