package ledger

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// DefaultFallbackCategory is always included in every group's category list
	// and serves as the fallback when no category signal matches.
	DefaultFallbackCategory = "Other"

	// MaxGroupCategories is the maximum number of categories allowed per group.
	MaxGroupCategories = 50

	// MaxCategoryRunes is the maximum UTF-8 rune length of a single category name.
	MaxCategoryRunes = 40

	// MaxCategoryIconRunes is the maximum UTF-8 rune length of a category emoji icon
	// (matching group/avatar emoji limits and supporting compound ZWJ sequences).
	MaxCategoryIconRunes = 32
)

var defaultStarterCategories = []string{
	"Groceries",
	"Dining",
	"Household",
	"Utilities",
	"Housing",
	"Transport",
	"Travel",
	"Shopping",
	"Health",
	"Entertainment",
	"Other",
}

// DefaultCategories returns a fresh copy of the 11 starter categories.
func DefaultCategories() []string {
	return slices.Clone(defaultStarterCategories)
}

// StarterCategoryIcons returns a fresh map of the 11 starter categories (including Other)
// to their default emoji icons.
func StarterCategoryIcons() map[string]string {
	return DefaultCategoryIcons(defaultStarterCategories)
}

// DefaultCategoryIcons builds a fresh map assigning DefaultCategoryIcon to each category.
func DefaultCategoryIcons(categories []string) map[string]string {
	out := make(map[string]string, len(categories))
	for _, cat := range categories {
		out[cat] = DefaultCategoryIcon(cat)
	}
	return out
}

// DefaultCategoryIcon returns a sensible default emoji icon for a category name.
func DefaultCategoryIcon(category string) string {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "groceries":
		return "🛒"
	case "dining":
		return "🍽️"
	case "household":
		return "🛋️"
	case "utilities":
		return "⚡"
	case "housing":
		return "🏠"
	case "transport":
		return "🚗"
	case "travel":
		return "✈️"
	case "shopping":
		return "🛍️"
	case "health":
		return "🏥"
	case "entertainment":
		return "🎟️"
	default:
		return defaultTagIcon
	}
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// ValidateCategoryIcon validates a required category emoji icon consistently with
// group and avatar emoji limits (allowing ZWJ and variation selectors for compound emojis).
func ValidateCategoryIcon(raw string) (string, error) {
	if hasControlRune(raw) {
		return "", errors.New("category icon must not contain control characters")
	}
	for _, r := range raw {
		if unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return "", errors.New("category icon must not contain line or paragraph separators")
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("category icon must not be empty")
	}
	if utf8.RuneCountInString(trimmed) > MaxCategoryIconRunes {
		return "", fmt.Errorf("category icon must be at most %d characters", MaxCategoryIconRunes)
	}
	hasVisible := false
	for _, r := range trimmed {
		// Reject bidi overrides and invisible format controls except ZWJ and variation selectors.
		if unicode.Is(unicode.Cf, r) && r != '\u200D' && r != '\uFE0E' && r != '\uFE0F' {
			return "", errors.New("category icon must not contain unsupported format characters")
		}
		if r != '\u200D' && r != '\uFE0E' && r != '\uFE0F' {
			hasVisible = true
		}
	}
	if !hasVisible {
		return "", errors.New("category icon must contain a visible emoji character")
	}
	return trimmed, nil
}

// ResolveCategoryIcon returns the item's explicit emoji override when non-empty,
// otherwise the group's configured emoji for category (case-insensitive), falling
// back to DefaultCategoryIcon(category).
func ResolveCategoryIcon(icon, category string, categoryIcons map[string]string) string {
	if trimmed := strings.TrimSpace(icon); trimmed != "" {
		return trimmed
	}
	if len(categoryIcons) > 0 {
		if exact := strings.TrimSpace(categoryIcons[category]); exact != "" {
			return exact
		}
		target := strings.ToLower(strings.TrimSpace(category))
		if target != "" {
			keys := make([]string, 0, len(categoryIcons))
			for k := range categoryIcons {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				if strings.ToLower(strings.TrimSpace(k)) == target {
					if v := strings.TrimSpace(categoryIcons[k]); v != "" {
						return v
					}
				}
			}
		}
	}
	return DefaultCategoryIcon(category)
}

// NormalizeCategoryIconMap validates and normalizes a raw category->emoji map.
// It caps entries at MaxGroupCategories, rejects empty/control-char category keys,
// rejects duplicate keys after normalization or case-folding, and validates every emoji.
func NormalizeCategoryIconMap(raw map[string]string) (map[string]string, error) {
	if len(raw) == 0 {
		return map[string]string{}, nil
	}
	if len(raw) > MaxGroupCategories {
		return nil, fmt.Errorf("at most %d category icons are allowed per group", MaxGroupCategories)
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	out := make(map[string]string, len(raw))
	seenLower := make(map[string]string, len(raw))
	for _, rawKey := range keys {
		cleanKey, err := cleanCategoryName(rawKey)
		if err != nil {
			return nil, err
		}
		lower := strings.ToLower(cleanKey)
		if prev, dup := seenLower[lower]; dup {
			return nil, fmt.Errorf("duplicate category icon entry for %q (conflicts with %q)", cleanKey, prev)
		}
		cleanIcon, err := ValidateCategoryIcon(raw[rawKey])
		if err != nil {
			return nil, fmt.Errorf("category %q: %w", cleanKey, err)
		}
		seenLower[lower] = cleanKey
		out[cleanKey] = cleanIcon
	}
	return out, nil
}

// CloneCategoryIcons returns a shallow copy of a category icon map (never nil).
func CloneCategoryIcons(src map[string]string) map[string]string {
	if len(src) == 0 {
		return map[string]string{}
	}
	return maps.Clone(src)
}

func cleanCategoryName(raw string) (string, error) {
	if hasControlRune(raw) {
		return "", errors.New("category name must not contain control characters")
	}
	cleaned := strings.Join(strings.Fields(raw), " ")
	if cleaned == "" {
		return "", errors.New("category name must not be empty")
	}
	if utf8.RuneCountInString(cleaned) > MaxCategoryRunes {
		return "", fmt.Errorf("category %q exceeds maximum length of %d characters", cleaned, MaxCategoryRunes)
	}
	return cleaned, nil
}

// NormalizeGroupCategories validates, normalizes, and deduplicates a group's
// category list while preserving first-seen order and casing, capping at 50,
// and guaranteeing "Other" is always present.
func NormalizeGroupCategories(raw []string) ([]string, error) {
	out := make([]string, 0, len(raw)+1)
	seen := make(map[string]struct{}, len(raw)+1)
	hasOther := false

	for _, item := range raw {
		cleaned, err := cleanCategoryName(item)
		if err != nil {
			return nil, err
		}
		lower := strings.ToLower(cleaned)
		if lower == strings.ToLower(DefaultFallbackCategory) {
			cleaned = DefaultFallbackCategory
			hasOther = true
		}
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		out = append(out, cleaned)
	}

	if !hasOther {
		out = append(out, DefaultFallbackCategory)
	}

	if len(out) > MaxGroupCategories {
		return nil, fmt.Errorf("at most %d categories are allowed per group", MaxGroupCategories)
	}
	return out, nil
}

// NormalizeGroupCategoriesWithIcons validates, normalizes, and deduplicates a group's
// category list, rejects duplicate/colliding or unknown keys in rawIcons, and requires
// every resulting category (including "Other") to have a valid non-empty emoji icon
// in rawIcons (matched case-insensitively after trimming).
func NormalizeGroupCategoriesWithIcons(rawCategories []string, rawIcons map[string]string) ([]string, map[string]string, error) {
	cats, err := NormalizeGroupCategories(rawCategories)
	if err != nil {
		return nil, nil, err
	}
	if len(rawIcons) > MaxGroupCategories {
		return nil, nil, fmt.Errorf("at most %d category icons are allowed per group", MaxGroupCategories)
	}

	catLowerSet := make(map[string]string, len(cats))
	for _, cat := range cats {
		catLowerSet[strings.ToLower(cat)] = cat
	}

	// Build deterministic case-insensitive lookup while validating every provided icon,
	// rejecting colliding keys and unknown category entries.
	lowerIcons := make(map[string]string, len(rawIcons))
	seenKeys := make(map[string]string, len(rawIcons))
	rawKeys := make([]string, 0, len(rawIcons))
	for k := range rawIcons {
		rawKeys = append(rawKeys, k)
	}
	slices.Sort(rawKeys)
	for _, rawKey := range rawKeys {
		cleanKey, keyErr := cleanCategoryName(rawKey)
		if keyErr != nil {
			return nil, nil, keyErr
		}
		lower := strings.ToLower(cleanKey)
		if prev, dup := seenKeys[lower]; dup {
			return nil, nil, fmt.Errorf("duplicate category icon entry for %q (conflicts with %q)", cleanKey, prev)
		}
		if _, ok := catLowerSet[lower]; !ok {
			return nil, nil, fmt.Errorf("unknown category %q for this group", cleanKey)
		}
		cleanIcon, iconErr := ValidateCategoryIcon(rawIcons[rawKey])
		if iconErr != nil {
			return nil, nil, fmt.Errorf("category %q: %w", cleanKey, iconErr)
		}
		seenKeys[lower] = cleanKey
		lowerIcons[lower] = cleanIcon
	}

	outIcons := make(map[string]string, len(cats))
	for _, cat := range cats {
		icon, ok := lowerIcons[strings.ToLower(cat)]
		if !ok {
			return nil, nil, fmt.Errorf("category %q requires a non-empty emoji icon", cat)
		}
		outIcons[cat] = icon
	}
	return cats, outIcons, nil
}

// ResolveCategory validates a requested category name against the group's
// configured categories (case-insensitively) and returns the group's canonical casing.
func ResolveCategory(requested string, groupCategories []string) (string, error) {
	cleaned, err := cleanCategoryName(requested)
	if err != nil {
		return "", err
	}
	cats := groupCategories
	if len(cats) == 0 {
		cats = DefaultCategories()
	}
	for _, c := range cats {
		if strings.EqualFold(c, cleaned) {
			return c, nil
		}
	}
	return "", fmt.Errorf("unknown category %q for this group", cleaned)
}

type categoryKeywordRule struct {
	category string
	icon     string
	phrases  []string
	wordOnly []string
}

// categoryKeywordRules are evaluated in priority order so specific phrases
// (e.g. "Target Household", "Uber Eats", "Lift Ticket") win over broader terms.
var categoryKeywordRules = []categoryKeywordRule{
	{
		category: "Household",
		icon:     "🛋️",
		phrases: []string{
			"household", "cleaning", "cleaning supplies", "house cleaner", "house cleaners",
			"pest control", "exterminator", "detergent", "paper towel", "toilet paper",
			"laundry", "trash bag", "dish soap", "hand soap", "soap refill",
			"home depot", "lowe's", "lowes", "ace hardware", "hardware", "home improvement",
			"bed bath", "furniture", "handyman", "plumber", "electrician", "garage door",
		},
		wordOnly: []string{"ikea", "soap", "sponge", "bleach", "cleaner", "cleaners"},
	},
	{
		category: "Groceries",
		icon:     "🛒",
		phrases: []string{
			"trader joe", "costco", "whole foods", "safeway", "kroger",
			"grocer", "supermarket", "sprouts", "wegmans", "publix", "h mart", "hmart",
			"99 ranch", "mitsuwa", "nijiya", "marukai", "albertsons", "vons", "ralphs",
			"h-e-b", "meijer", "fred meyer", "winco", "farmers market", "instacart",
			"freshdirect", "erewhon", "7-eleven", "7-11", "7 eleven", "convenience store",
		},
		wordOnly: []string{"aldi", "lidl", "heb", "market", "produce", "bakery"},
	},
	{
		category: "Dining",
		icon:     "☕",
		phrases: []string{
			"coffee", "cafe", "café", "espresso", "latte", "starbucks",
			"blue bottle", "peet's", "peets", "philz", "pastry", "pastries",
		},
		wordOnly: []string{"boba"},
	},
	{
		category: "Dining",
		icon:     "🍽️",
		phrases: []string{
			"uber eats", "ubereats", "doordash", "grubhub", "postmates",
			"ramen", "sushi", "pizza", "burger", "taco", "restaurant",
			"dinner", "lunch", "brunch", "breakfast", "chipotle", "sweetgreen",
			"dining", "steakhouse", "bistro", "taqueria", "izakaya", "trattoria",
			"fast food", "fastfood", "wingstop", "in-n-out", "in n out",
			"chick-fil-a", "chick fil a", "chik fil a", "chick fila",
			"mcdonald", "wendy's", "wendys", "burger king", "taco bell", "panera",
			"panda express", "shake shack", "five guys", "popeyes", "raising cane",
			"mendocino farms", "the habit", "starbird", "pacific catch", "poke house",
			"smoke eaters", "sandwich", "chinese food", "korean bbq", "kbbq",
			"hawaiian bbq", "barbecue", "barbeque", "kebab", "kabob", "falafel",
			"shawarma", "noodle", "dumpling", "dim sum", "teriyaki", "bento", "udon",
			"curry", "bagel", "donut", "doughnut", "ice cream", "gelato", "dessert",
			"takeout", "buffet",
		},
		wordOnly: []string{
			"bar", "pub", "thai", "pho", "grill", "diner", "food", "bbq",
			"wings", "poke", "salad", "soup", "deli", "brewery", "winery",
			"cocktail", "liquor", "wine", "beer", "habit",
		},
	},
	{
		category: "Travel",
		icon:     "✈️",
		phrases: []string{
			"travel insurance", "trip insurance", "lift ticket", "flight", "airline",
			"global entry", "airfare", "baggage",
		},
	},
	{
		// Rideshare, taxi, parking, tolls, and auto insurance win over destination/housing terms
		// (e.g., "Uber to Hyatt", "Parking at Airport", "Car insurance").
		category: "Transport",
		icon:     "🚗",
		phrases: []string{
			"lyft", "parking", "fastrak", "fastrack", "fast track", "fas trak",
			"ezpass", "e-zpass", "bridge toll", "suica", "pasmo", "icoca",
			"clipper card", "clipper", "oyster card", "waymo", "zipcar",
			"auto insurance", "car insurance",
		},
		wordOnly: []string{"uber", "taxi", "cab", "toll", "tolls", "shuttle"},
	},
	{
		category: "Utilities",
		icon:     "⚡",
		phrases: []string{
			"pg&e", "pge", "pg e", "sonic", "electric", "electricity", "water bill",
			"water service", "water utility", "gas bill", "utilit", "utils",
			"internet", "fiber", "comcast", "xfinity", "at&t", "att phone", "verizon",
			"t-mobile", "phone bill", "phone plan", "mobile bill", "cell phone",
			"sewer", "trash service", "waste management", "garbage", "natural gas",
			"heating", "coned", "duke energy", "spectrum",
			"google fi", "google one", "google cloud", "icloud", "apple storage",
			"youtube premium", "aws",
		},
		wordOnly: []string{"wifi", "broadband", "att", "cellular", "trash", "recycling"},
	},
	{
		category: "Housing",
		icon:     "🏠",
		phrases: []string{
			"mortgage", "landlord", "lease", "apartment", "property tax",
			"property management", "hoa fee", "hoa dues", "security deposit",
			"renters insurance", "renter insurance", "home insurance",
			"homeowners insurance", "homeowner insurance", "housing", "storage unit",
		},
		wordOnly: []string{"rent", "hoa", "insurance", "maintenance"},
	},
	{
		category: "Travel",
		icon:     "✈️",
		phrases: []string{
			"hotel", "airbnb", "vrbo", "cabin", "resort", "travel", "boarding",
			"delta air", "united air", "american air", "southwest air", "alaska air",
			"expedia", "booking.com", "hotels.com", "tripadvisor",
			"marriott", "hilton", "hyatt", "westin", "sheraton", "four seasons",
			"country inn", "holiday inn", "luggage",
		},
		wordOnly: []string{"ski", "tsa", "hostel", "motel", "inn", "flights", "layover"},
	},
	{
		category: "Transport",
		icon:     "🚗",
		phrases: []string{
			"amtrak", "bart", "caltrain", "muni", "subway", "metro",
			"chevron", "gas station", "car wash", "oil change", "auto repair",
			"car rental", "rental car", "car registration", "smog check",
			"ev charging", "supercharger", "chargepoint", "transit", "transport",
			"mechanic",
		},
		wordOnly: []string{
			"train", "gas", "shell", "exxon", "mobil", "fuel", "bus",
			"dmv", "smog", "ferry", "commute", "scooter", "tire", "tires",
		},
	},
	{
		category: "Health",
		icon:     "🏥",
		phrases: []string{
			"pharmacy", "walgreens", "rite aid", "doctor", "dentist", "dental",
			"clinic", "hospital", "urgent care", "medical", "therapy", "therapist",
			"physical therapy", "optometry", "prescription", "copay", "health",
			"fitness", "pilates", "equinox", "planet fitness", "gym pass", "vitamin",
			"supplement", "chiropractor", "chiro", "dermatolog", "ibuprofen",
			"tylenol", "advil", "medicine", "medication", "bandage", "bandages",
			"first aid", "thermometer", "covid test", "rapid test", "pcr test",
			"lab test", "blood test", "checkup", "check-up", "contact lens",
			"eyeglasses", "massage",
		},
		wordOnly: []string{"cvs", "gym", "yoga", "vision", "spa", "wellness", "vaccine", "flu", "rx"},
	},
	{
		category: "Entertainment",
		icon:     "🎟️",
		phrases: []string{
			"concert", "movie", "cinema", "theater", "theatre", "ticket",
			"spotify", "netflix", "hulu", "disney", "hbo max", "paramount+",
			"peacock", "crunchyroll", "apple tv", "apple music", "youtube music",
			"audible", "kindle", "museum", "bowling", "entertainment", "comedy",
			"standup", "stand-up", "symphony", "opera", "live music", "festival",
			"arcade", "amusement", "theme park", "disneyland", "universal studios",
			"six flags", "great america", "genie plus", "lightning lane",
			"state park", "national park", "escape room", "karaoke", "mini golf",
			"topgolf", "board game", "video game", "steam", "playstation",
			"nintendo", "xbox", "twitch", "patreon", "alamo drafthouse",
			"regal cinema", "cinemark", "imax", "baseball", "basketball",
			"football", "soccer", "hockey", "ski pass",
		},
		wordOnly: []string{
			"hbo", "amc", "show", "zoo", "aquarium", "golf", "movies",
			"concerts", "stadium", "arena", "regal",
		},
	},
	{
		category: "Shopping",
		icon:     "🛍️",
		phrases: []string{
			"amazon", "walmart", "best buy", "bestbuy", "apple store", "apple.com",
			"nordstrom", "sephora", "uniqlo", "clothing", "bookstore", "electronics",
			"shopping", "patagonia", "gift card", "birthday gift", "bday gift",
			"wedding gift", "holiday gift", "gift box", "gift wrap", "t-shirt",
			"sweatshirt", "hoodie", "home goods", "homegoods", "marshalls",
			"tj maxx", "tjmaxx", "micro center", "shein", "temu", "aliexpress",
			"old navy", "lululemon", "dicks sporting", "macy's", "macys",
			"bloomingdale", "crate and barrel", "crate & barrel", "williams sonoma",
			"west elm", "pottery barn", "container store", "daiso", "muji",
		},
		wordOnly: []string{
			"target", "rei", "etsy", "ebay", "zara", "nike", "asos", "gap",
			"shoes", "apparel", "shirt", "shirts", "pants", "jacket", "coat",
			"dress", "socks", "sneakers", "jewelry", "watch", "gift", "gifts",
			"makeup", "skincare", "cosmetics", "shampoo", "conditioner", "lotion",
		},
	},
}

var tagCategoryAliases = map[string]string{
	"groceries":     "Groceries",
	"grocery":       "Groceries",
	"dining":        "Dining",
	"coffee":        "Dining",
	"food":          "Dining",
	"restaurant":    "Dining",
	"household":     "Household",
	"home":          "Household",
	"utilities":     "Utilities",
	"utility":       "Utilities",
	"internet":      "Utilities",
	"housing":       "Housing",
	"rent":          "Housing",
	"transport":     "Transport",
	"transit":       "Transport",
	"commute":       "Transport",
	"travel":        "Travel",
	"trip":          "Travel",
	"vacation":      "Travel",
	"shopping":      "Shopping",
	"health":        "Health",
	"medical":       "Health",
	"fitness":       "Health",
	"entertainment": "Entertainment",
	"other":         "Other",
}

func resolveInGroup(candidate string, groupCategories []string) (string, bool) {
	for _, c := range groupCategories {
		if strings.EqualFold(c, candidate) {
			return c, true
		}
	}
	return "", false
}

func fallbackOtherCategory(groupCategories []string) string {
	if resolved, ok := resolveInGroup(DefaultFallbackCategory, groupCategories); ok {
		return resolved
	}
	return DefaultFallbackCategory
}

func matchCategoryRule(text string) (string, string, bool) {
	lower := strings.ToLower(text)
	normalized := NormalizeMerchantKey(text)
	wordSet := make(map[string]struct{})
	for _, w := range strings.Fields(normalized) {
		wordSet[w] = struct{}{}
	}

	for _, rule := range categoryKeywordRules {
		for _, p := range rule.phrases {
			if strings.Contains(lower, p) || (normalized != "" && strings.Contains(normalized, p)) {
				return rule.category, rule.icon, true
			}
		}
		for _, w := range rule.wordOnly {
			if _, ok := wordSet[w]; ok {
				return rule.category, rule.icon, true
			}
		}
	}
	return "", defaultTagIcon, false
}

func lookupCategoryHistory(rawDescription, normalizedKey string, history map[string]string) (string, bool) {
	if len(history) == 0 || normalizedKey == "" {
		return "", false
	}
	if cat := strings.TrimSpace(history[normalizedKey]); cat != "" {
		return cat, true
	}
	keys := make([]string, 0, len(history))
	for k := range history {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if NormalizeMerchantKey(k) == normalizedKey {
			if cat := strings.TrimSpace(history[k]); cat != "" {
				return cat, true
			}
		}
	}

	queryNorm := NormalizeMerchantForMatch(rawDescription)
	if queryNorm == "" {
		return "", false
	}
	for _, k := range keys {
		if NormalizeMerchantForMatch(k) == queryNorm {
			if cat := strings.TrimSpace(history[k]); cat != "" {
				return cat, true
			}
		}
	}

	var (
		bestKey    string
		bestScore  float64
		bestShared int
	)
	for _, k := range keys {
		if strings.TrimSpace(history[k]) == "" {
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
		return strings.TrimSpace(history[bestKey]), true
	}
	return "", false
}

// SuggestCategory returns an auto-suggested exclusive category (guaranteed to be
// present in groupCategories, or "Other" if unavailable) and a matching emoji icon.
// It delegates to SuggestCategoryFromFields with an empty payee.
func SuggestCategory(description string, tags []string, history map[string]string, groupCategories []string) (category string, icon string) {
	return SuggestCategoryFromFields("", description, tags, history, groupCategories)
}

// SuggestCategoryFromFields returns an auto-suggested exclusive category (guaranteed to be
// present in groupCategories, or "Other" if unavailable) and a matching emoji icon.
//
// Priority:
//  1. Deterministic keyword match on description (if non-empty).
//  2. Deterministic keyword match on payee (if non-empty).
//  3. Explicit tag signals matching group categories (custom or starter) or aliases.
//  4. Group merchant history lookup (preferring payee when non-empty, falling back to description).
//  5. Fallback to "Other".
func SuggestCategoryFromFields(payee, description string, tags []string, history map[string]string, groupCategories []string) (category string, icon string) {
	cats := groupCategories
	if len(cats) == 0 {
		cats = DefaultCategories()
	}

	payee = strings.TrimSpace(payee)
	description = strings.TrimSpace(description)

	// 1. Deterministic keyword match on description first (if non-empty).
	if description != "" {
		if matchedCat, matchedIcon, ok := matchCategoryRule(description); ok {
			if resolved, exists := resolveInGroup(matchedCat, cats); exists {
				return resolved, matchedIcon
			}
		}
	}

	// 2. Deterministic keyword match on payee (if non-empty).
	if payee != "" {
		if matchedCat, matchedIcon, ok := matchCategoryRule(payee); ok {
			if resolved, exists := resolveInGroup(matchedCat, cats); exists {
				return resolved, matchedIcon
			}
		}
	}

	// 3. Explicit tag signals matching custom or starter group categories.
	normTags := NormalizeTags(tags)
	for _, tag := range normTags {
		spaced := strings.ReplaceAll(tag, "-", " ")
		if resolved, exists := resolveInGroup(tag, cats); exists {
			return resolved, DefaultCategoryIcon(resolved)
		}
		if spaced != tag {
			if resolved, exists := resolveInGroup(spaced, cats); exists {
				return resolved, DefaultCategoryIcon(resolved)
			}
		}
		if mapped, ok := tagCategoryAliases[tag]; ok {
			if resolved, exists := resolveInGroup(mapped, cats); exists {
				if tag == "coffee" {
					return resolved, "☕"
				}
				return resolved, DefaultCategoryIcon(resolved)
			}
		}
	}

	// 4. Group merchant history lookup (preferring payee when non-empty, falling back to description).
	historyQuery := payee
	if historyQuery == "" {
		historyQuery = description
	}
	if historyQuery != "" {
		key := NormalizeMerchantKey(historyQuery)
		if histCat, ok := lookupCategoryHistory(historyQuery, key, history); ok {
			if resolved, exists := resolveInGroup(histCat, cats); exists {
				return resolved, DefaultCategoryIcon(resolved)
			}
		}
	}

	// 5. Fallback to "Other".
	fallback := fallbackOtherCategory(cats)
	return fallback, DefaultCategoryIcon(fallback)
}

// FilterCategoryDuplicateTags returns a new slice omitting any tag that matches
// category after trimming whitespace, stripping leading "#", lowercasing, and
// collapsing internal whitespace to "-". An empty category returns a copy of tags unchanged.
func FilterCategoryDuplicateTags(tags []string, category string) []string {
	if len(tags) == 0 {
		return []string{}
	}
	normCats := NormalizeTags([]string{category})
	if len(normCats) == 0 {
		return slices.Clone(tags)
	}
	catSlug := normCats[0]
	catTrimmed := strings.ToLower(strings.TrimLeft(strings.TrimSpace(category), "#"))
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		normT := NormalizeTags([]string{t})
		if len(normT) > 0 && normT[0] == catSlug {
			continue
		}
		if catTrimmed != "" && strings.ToLower(strings.TrimLeft(strings.TrimSpace(t), "#")) == catTrimmed {
			continue
		}
		out = append(out, t)
	}
	return out
}
