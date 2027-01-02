package ledger

import (
	"slices"
	"strings"
)

// NormalizeSpendingTagFilters normalizes tag filters using NormalizeTags rules
// (strip leading "#", trim, lowercase, collapse internal whitespace to "-", drop
// empties, deduplicate preserving first-seen order). When tags yields no
// non-empty entries, it falls back to legacySingle.
func NormalizeSpendingTagFilters(tags []string, legacySingle string) []string {
	out := NormalizeTags(tags)
	if len(out) == 0 && strings.TrimSpace(legacySingle) != "" {
		out = NormalizeTags([]string{legacySingle})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// MatchesSpendingTagFilters reports whether itemTags matches the active tag
// filter (OR union across filterTags and optional filterUntagged). When both
// filterTags is empty and filterUntagged is false, every item matches.
func MatchesSpendingTagFilters(itemTags, filterTags []string, filterUntagged bool) bool {
	if len(filterTags) == 0 && !filterUntagged {
		return true
	}
	if len(itemTags) == 0 {
		return filterUntagged
	}
	if len(filterTags) == 0 {
		return false
	}
	for _, rawItem := range itemTags {
		normItem := NormalizeTags([]string{rawItem})
		if len(normItem) == 0 {
			continue
		}
		if slices.Contains(filterTags, normItem[0]) {
			return true
		}
	}
	return false
}

// MatchesSpendingTagFiltersWithExcludes evaluates the include tag/untagged union
// followed by AND-NOT exclusions for excludeTags and excludeUntagged. Exclude wins
// on overlap (e.g. includeUntagged && excludeUntagged returns false for untagged items).
func MatchesSpendingTagFiltersWithExcludes(itemTags, includeTags []string, includeUntagged bool, excludeTags []string, excludeUntagged bool) bool {
	if (len(includeTags) > 0 || includeUntagged) && !MatchesSpendingTagFilters(itemTags, includeTags, includeUntagged) {
		return false
	}
	if len(itemTags) == 0 {
		return !excludeUntagged
	}
	if len(excludeTags) > 0 {
		for _, rawItem := range itemTags {
			normItem := NormalizeTags([]string{rawItem})
			if len(normItem) == 0 {
				continue
			}
			if slices.Contains(excludeTags, normItem[0]) {
				return false
			}
		}
	}
	return true
}

// ResolveActiveSpendingTags returns the normalized active tag filter slice and
// legacy single string (populated only when len(filters) == 1).
func ResolveActiveSpendingTags(filters []string) ([]string, string) {
	if len(filters) == 0 {
		return nil, ""
	}
	resolved := slices.Clone(filters)
	single := ""
	if len(resolved) == 1 {
		single = resolved[0]
	}
	return resolved, single
}

// TagCatalog tracks distinct normalized tags and whether any recorded item had no tags.
// The zero value is ready for use.
type TagCatalog struct {
	tags        map[string]struct{}
	hasUntagged bool
}

// Record normalizes rawTags, marking hasUntagged when none survive normalization
// and otherwise adding each normalized tag to the catalog.
func (c *TagCatalog) Record(rawTags []string) {
	norm := NormalizeTags(rawTags)
	if len(norm) == 0 {
		c.hasUntagged = true
		return
	}
	c.addNormalized(norm)
}

// RecordTagsOnly normalizes rawTags and adds them to the catalog without updating hasUntagged.
func (c *TagCatalog) RecordTagsOnly(rawTags []string) {
	norm := NormalizeTags(rawTags)
	if len(norm) == 0 {
		return
	}
	c.addNormalized(norm)
}

func (c *TagCatalog) addNormalized(norm []string) {
	if c.tags == nil {
		c.tags = make(map[string]struct{}, len(norm))
	}
	for _, tag := range norm {
		c.tags[tag] = struct{}{}
	}
}

// Tags returns a non-nil alphabetically sorted slice of recorded tags.
func (c *TagCatalog) Tags() []string {
	out := make([]string, 0, len(c.tags))
	for tag := range c.tags {
		out = append(out, tag)
	}
	slices.Sort(out)
	return out
}

// HasUntagged reports whether Record observed any item without tags.
func (c *TagCatalog) HasUntagged() bool {
	return c.hasUntagged
}
