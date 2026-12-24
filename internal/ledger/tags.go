package ledger

import (
	"regexp"
	"slices"
	"strings"
)

var (
	storeNumberRe   = regexp.MustCompile(`#\s*\d+`)
	storeWordNumRe  = regexp.MustCompile(`\bstore\s+#?\d+\b`)
	apostropheRe    = regexp.MustCompile(`['’]`)
	nonAlnumSpaceRe = regexp.MustCompile(`[^\p{L}\p{N}\s]+`)
	defaultTagIcon  = "🧾"
)

type keywordRule struct {
	tags     []string
	icon     string
	phrases  []string
	wordOnly []string
}

var keywordRules = []keywordRule{
	{
		tags: []string{"groceries"},
		icon: "🛒",
		phrases: []string{
			"trader joe", "costco", "whole foods", "safeway", "kroger", "aldi",
			"grocer", "supermarket", "sprouts", "wegmans", "publix",
		},
		wordOnly: []string{"target", "market"},
	},
	{
		tags: []string{"utilities"},
		icon: "⚡",
		phrases: []string{
			"pg&e", "pge", "pg e", "sonic", "electric", "electricity", "water bill",
			"gas bill", "utilit", "internet", "fiber", "comcast", "xfinity",
			"at&t", "verizon", "t-mobile",
		},
	},
	{
		tags: []string{"dining", "coffee"},
		icon: "☕",
		phrases: []string{
			"coffee", "cafe", "café", "espresso", "latte", "starbucks",
			"blue bottle", "peet", "philz",
		},
	},
	{
		tags: []string{"dining"},
		icon: "🍽️",
		phrases: []string{
			"ramen", "sushi", "pizza", "burger", "taco", "restaurant",
			"dinner", "lunch", "brunch", "bakery", "boba", "chipotle",
			"doordash", "ubereats",
		},
		wordOnly: []string{"bar", "thai", "pho"},
	},
	{
		tags: []string{"housing"},
		icon: "🏠",
		phrases: []string{
			"mortgage", "landlord", "lease", "apartment", "storage", "insurance",
		},
		wordOnly: []string{"rent", "hoa"},
	},
	{
		tags: []string{"travel"},
		icon: "✈️",
		phrases: []string{
			"lyft", "flight", "airline", "hotel", "airbnb", "vrbo",
			"amtrak", "bart", "caltrain", "parking",
			"chevron", "cabin", "lift ticket", "travel",
		},
		wordOnly: []string{"uber", "train", "toll", "gas", "shell", "ski"},
	},
	{
		tags: []string{"entertainment"},
		icon: "🎟️",
		phrases: []string{
			"concert", "movie", "cinema", "theater", "theatre", "ticket",
			"spotify", "netflix", "hulu", "disney", "museum", "bowling", "entertainment",
		},
	},
}

// NormalizeTags strips leading "#", trims whitespace, lowercases, collapses internal
// whitespace to "-", drops empties, and deduplicates preserving first-seen order.
func NormalizeTags(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		t := strings.TrimSpace(item)
		t = strings.TrimLeft(t, "#")
		t = strings.TrimSpace(strings.ToLower(t))
		if t == "" {
			continue
		}
		fields := strings.Fields(t)
		if len(fields) == 0 {
			continue
		}
		norm := strings.Join(fields, "-")
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}

// NormalizeMerchantKey lowercases description, removes store numbers and punctuation
// noise (preserving Unicode letters and digits), and collapses whitespace into a
// canonical lookup key.
func NormalizeMerchantKey(description string) string {
	s := strings.ToLower(description)
	s = storeWordNumRe.ReplaceAllString(s, " ")
	s = storeNumberRe.ReplaceAllString(s, " ")
	s = apostropheRe.ReplaceAllString(s, "")
	s = nonAlnumSpaceRe.ReplaceAllString(s, " ")
	return strings.Join(strings.Fields(s), " ")
}

// SuggestTags returns auto-suggested normalized tags and an emoji icon for description.
// It checks normalized merchantHistory first, then deterministic local keyword rules.
func SuggestTags(description string, merchantHistory map[string][]string) ([]string, string) {
	key := NormalizeMerchantKey(description)

	if key != "" && len(merchantHistory) > 0 {
		if rawTags, ok := lookupMerchantHistory(description, key, merchantHistory); ok {
			norm := NormalizeTags(rawTags)
			if len(norm) > 0 {
				icon := matchIcon(strings.Join(norm, " "))
				if icon == defaultTagIcon {
					icon = matchIcon(description)
				}
				return norm, icon
			}
		}
	}

	if tags, icon, ok := matchRule(description); ok {
		return NormalizeTags(tags), icon
	}
	return []string{}, defaultTagIcon
}

func lookupMerchantHistory(rawDescription, normalizedKey string, merchantHistory map[string][]string) ([]string, bool) {
	if raw, ok := merchantHistory[normalizedKey]; ok && len(raw) > 0 {
		return raw, true
	}
	keys := make([]string, 0, len(merchantHistory))
	for k := range merchantHistory {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if NormalizeMerchantKey(k) == normalizedKey && len(merchantHistory[k]) > 0 {
			return merchantHistory[k], true
		}
	}

	// Overlap fallback via NormalizeMerchantForMatch so variants like
	// "COSTCO WHSE #0421" inherit tags from "Costco Wholesale Run" and
	// "SQ *Target #10" matches "Target", while avoiding single-word false
	// positives like "Target" inheriting from "Target Household".
	queryNorm := NormalizeMerchantForMatch(rawDescription)
	if queryNorm == "" {
		return nil, false
	}
	for _, k := range keys {
		if len(merchantHistory[k]) > 0 && NormalizeMerchantForMatch(k) == queryNorm {
			return merchantHistory[k], true
		}
	}
	var (
		bestKey    string
		bestScore  float64
		bestShared int
	)
	for _, k := range keys {
		if len(merchantHistory[k]) == 0 {
			continue
		}
		shared := meaningfulSharedTokens(queryNorm, k)
		if shared < 2 {
			continue
		}
		score := TokenOverlapCoefficient(queryNorm, k)
		if score < DuplicateMinOverlap {
			continue
		}
		if bestKey == "" ||
			score > bestScore ||
			(score == bestScore && shared > bestShared) {
			bestKey = k
			bestScore = score
			bestShared = shared
		}
	}
	if bestKey != "" {
		return merchantHistory[bestKey], true
	}
	return nil, false
}

func matchRule(text string) ([]string, string, bool) {
	lower := strings.ToLower(text)
	normalized := NormalizeMerchantKey(text)
	wordSet := make(map[string]struct{})
	for _, w := range strings.Fields(normalized) {
		wordSet[w] = struct{}{}
	}

	for _, rule := range keywordRules {
		for _, p := range rule.phrases {
			if strings.Contains(lower, p) || (normalized != "" && strings.Contains(normalized, p)) {
				return rule.tags, rule.icon, true
			}
		}
		for _, w := range rule.wordOnly {
			if _, ok := wordSet[w]; ok {
				return rule.tags, rule.icon, true
			}
		}
	}
	return nil, defaultTagIcon, false
}

func matchIcon(text string) string {
	_, icon, ok := matchRule(text)
	if !ok {
		return defaultTagIcon
	}
	return icon
}
