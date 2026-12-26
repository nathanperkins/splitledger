package ledger

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestDefaultCategoriesReturnsFreshCopy(t *testing.T) {
	c1 := DefaultCategories()
	want := []string{
		"Groceries", "Dining", "Household", "Utilities", "Housing",
		"Transport", "Travel", "Shopping", "Health", "Entertainment", "Other",
	}
	if !slices.Equal(c1, want) {
		t.Fatalf("DefaultCategories() = %v, want %v", c1, want)
	}
	c1[0] = "Mutated"
	c2 := DefaultCategories()
	if c2[0] != "Groceries" {
		t.Fatalf("DefaultCategories() returned shared backing array: %v", c2)
	}
}

func TestNormalizeGroupCategories(t *testing.T) {
	t.Run("trims collapses whitespace deduplicates case-insensitively and ensures Other", func(t *testing.T) {
		got, err := NormalizeGroupCategories([]string{
			"  Groceries  ",
			"date   night",
			"GROCERIES",
			"Pets",
			"pets",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []string{"Groceries", "date night", "Pets", "Other"}
		if !slices.Equal(got, want) {
			t.Fatalf("NormalizeGroupCategories = %v, want %v", got, want)
		}
	})

	t.Run("normalizes other casing to Other in place", func(t *testing.T) {
		got, err := NormalizeGroupCategories([]string{"other", "Pets", "OTHER"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []string{"Other", "Pets"}
		if !slices.Equal(got, want) {
			t.Fatalf("NormalizeGroupCategories = %v, want %v", got, want)
		}
	})

	t.Run("empty input defaults to Other", func(t *testing.T) {
		got, err := NormalizeGroupCategories(nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []string{"Other"}
		if !slices.Equal(got, want) {
			t.Fatalf("NormalizeGroupCategories(nil) = %v, want %v", got, want)
		}
	})

	t.Run("rejects blank entry", func(t *testing.T) {
		if _, err := NormalizeGroupCategories([]string{"Groceries", "   "}); err == nil {
			t.Fatal("expected error for blank category")
		}
	})

	t.Run("rejects control characters", func(t *testing.T) {
		for _, bad := range []string{"Gro\nceries", "Pets\x00", "Tab\tCat"} {
			if _, err := NormalizeGroupCategories([]string{bad}); err == nil {
				t.Fatalf("expected error for control char in %q", bad)
			}
		}
	})

	t.Run("rejects rune length over 40", func(t *testing.T) {
		exact40 := strings.Repeat("a", 40)
		if _, err := NormalizeGroupCategories([]string{exact40}); err != nil {
			t.Fatalf("40-rune category should succeed, got: %v", err)
		}
		over40 := strings.Repeat("é", 41)
		if _, err := NormalizeGroupCategories([]string{over40}); err == nil {
			t.Fatal("expected error for 41-rune category")
		}
	})

	t.Run("enforces max 50 categories including Other", func(t *testing.T) {
		fortyNine := make([]string, 0, 49)
		for i := 0; i < 49; i++ {
			fortyNine = append(fortyNine, fmt.Sprintf("Cat %d", i+1))
		}
		got, err := NormalizeGroupCategories(fortyNine)
		if err != nil {
			t.Fatalf("49 custom + Other should succeed, got: %v", err)
		}
		if len(got) != 50 {
			t.Fatalf("len = %d, want 50", len(got))
		}

		fifty := append(slices.Clone(fortyNine), "Cat 50")
		if _, err := NormalizeGroupCategories(fifty); err == nil {
			t.Fatal("expected error when 50 custom + appended Other exceeds 50")
		}
	})
}

func TestResolveCategory(t *testing.T) {
	cats := []string{"Groceries", "Pets", "Date Night", "Other"}

	got, err := ResolveCategory("  date   night ", cats)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "Date Night" {
		t.Fatalf("ResolveCategory = %q, want Date Night", got)
	}

	if _, err := ResolveCategory("UnknownCat", cats); err == nil {
		t.Fatal("expected error for unknown category")
	}

	if _, err := ResolveCategory("   ", cats); err == nil {
		t.Fatal("expected error for empty category")
	}
}

func TestSuggestCategoryPriorityAndSignals(t *testing.T) {
	starter := DefaultCategories()
	withPets := append(DefaultCategories(), "Pets")

	cases := []struct {
		name     string
		desc     string
		tags     []string
		history  map[string]string
		cats     []string
		wantCat  string
		wantIcon string
	}{
		{
			name:     "groceries keyword",
			desc:     "Trader Joe's Weekly Run",
			cats:     starter,
			wantCat:  "Groceries",
			wantIcon: "🛒",
		},
		{
			name:     "coffee dining keyword",
			desc:     "Blue Bottle Coffee",
			cats:     starter,
			wantCat:  "Dining",
			wantIcon: "☕",
		},
		{
			name:     "uber eats matches dining over transport",
			desc:     "Uber Eats Sushi",
			cats:     starter,
			wantCat:  "Dining",
			wantIcon: "🍽️",
		},
		{
			name:     "transport keyword uber",
			desc:     "Uber to Airport",
			cats:     starter,
			wantCat:  "Transport",
			wantIcon: "🚗",
		},
		{
			name:     "transport keyword parking",
			desc:     "Parking Ticket",
			cats:     starter,
			wantCat:  "Transport",
			wantIcon: "🚗",
		},
		{
			name:     "transport keyword bart and caltrain",
			desc:     "BART Clipper Reload",
			cats:     starter,
			wantCat:  "Transport",
			wantIcon: "🚗",
		},
		{
			name:     "travel lift ticket beats entertainment ticket",
			desc:     "Lift Tickets Palisades",
			cats:     starter,
			wantCat:  "Travel",
			wantIcon: "✈️",
		},
		{
			name:     "travel airbnb cabin",
			desc:     "Truckee Cabin Airbnb",
			cats:     starter,
			wantCat:  "Travel",
			wantIcon: "✈️",
		},
		{
			name:     "household target household beats shopping target",
			desc:     "Target Household",
			cats:     starter,
			wantCat:  "Household",
			wantIcon: "🛋️",
		},
		{
			name:     "shopping amazon order",
			desc:     "Amazon Order",
			cats:     starter,
			wantCat:  "Shopping",
			wantIcon: "🛍️",
		},
		{
			name:     "utilities sonic fiber",
			desc:     "Sonic Fiber Internet",
			cats:     starter,
			wantCat:  "Utilities",
			wantIcon: "⚡",
		},
		{
			name:     "housing rent",
			desc:     "December Rent",
			cats:     starter,
			wantCat:  "Housing",
			wantIcon: "🏠",
		},
		{
			name:     "health pharmacy",
			desc:     "CVS Pharmacy #0412",
			cats:     starter,
			wantCat:  "Health",
			wantIcon: "🏥",
		},
		{
			name:     "entertainment concert",
			desc:     "Concert Tickets",
			cats:     starter,
			wantCat:  "Entertainment",
			wantIcon: "🎟️",
		},
		{
			name:     "description keyword takes priority over conflicting history",
			desc:     "Trader Joe's #145",
			history:  map[string]string{"Trader Joe's": "Shopping"},
			cats:     starter,
			wantCat:  "Groceries",
			wantIcon: "🛒",
		},
		{
			name:     "custom group category matched via tag",
			desc:     "Chewy AutoShip",
			tags:     []string{"#pets", "monthly"},
			cats:     withPets,
			wantCat:  "Pets",
			wantIcon: "🧾",
		},
		{
			name:     "merchant history used when no description or tag signal",
			desc:     "Chewy #42",
			history:  map[string]string{"Chewy": "Pets"},
			cats:     withPets,
			wantCat:  "Pets",
			wantIcon: "🧾",
		},
		{
			name:     "falls back to Other if starter category removed from group",
			desc:     "Trader Joe's Groceries",
			cats:     []string{"Dining", "Other"},
			wantCat:  "Other",
			wantIcon: "🧾",
		},
		{
			name:     "falls back to Other if history category was removed from group",
			desc:     "Chewy Order",
			history:  map[string]string{"Chewy Order": "Pets"},
			cats:     starter,
			wantCat:  "Other",
			wantIcon: "🧾",
		},
		{
			name:     "unknown merchant defaults to Other",
			desc:     "Miscellaneous Reimburse",
			cats:     starter,
			wantCat:  "Other",
			wantIcon: "🧾",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotCat, gotIcon := SuggestCategory(tc.desc, tc.tags, tc.history, tc.cats)
			if gotCat != tc.wantCat || gotIcon != tc.wantIcon {
				t.Fatalf("SuggestCategory(%q, %v) = (%q, %q), want (%q, %q)",
					tc.desc, tc.tags, gotCat, gotIcon, tc.wantCat, tc.wantIcon)
			}
		})
	}
}

func TestSuggestCategoryFromFieldsDescriptionFirst(t *testing.T) {
	starter := DefaultCategories()
	withPets := append(DefaultCategories(), "Pets")

	cases := []struct {
		name     string
		payee    string
		desc     string
		tags     []string
		history  map[string]string
		cats     []string
		wantCat  string
		wantIcon string
	}{
		{
			name:     "description ibuprofen beats Target payee",
			payee:    "Target",
			desc:     "Ibuprofen & bandages",
			cats:     starter,
			wantCat:  "Health",
			wantIcon: "🏥",
		},
		{
			name:     "description yoga mat beats Amazon payee",
			payee:    "Amazon",
			desc:     "Yoga mat",
			cats:     starter,
			wantCat:  "Health",
			wantIcon: "🏥",
		},
		{
			name:     "description coffee beans beats Amazon payee",
			payee:    "Amazon",
			desc:     "Coffee beans",
			cats:     starter,
			wantCat:  "Dining",
			wantIcon: "☕",
		},
		{
			name:     "falls back to payee keyword when description has no match",
			payee:    "Trader Joe's",
			desc:     "Weekly run",
			cats:     starter,
			wantCat:  "Groceries",
			wantIcon: "🛒",
		},
		{
			name:     "payee-only falls back to payee keyword",
			payee:    "Blue Bottle",
			desc:     "",
			cats:     starter,
			wantCat:  "Dining",
			wantIcon: "☕",
		},
		{
			name:     "tags apply before history when neither field matches keywords",
			payee:    "Local Shop",
			desc:     "Monthly supply",
			tags:     []string{"pets"},
			history:  map[string]string{"Local Shop": "Shopping"},
			cats:     withPets,
			wantCat:  "Pets",
			wantIcon: "🧾",
		},
		{
			name:     "history prefers payee over description when no keyword or tag match",
			payee:    "Chewy",
			desc:     "AutoShip box",
			history:  map[string]string{"Chewy": "Pets", "AutoShip box": "Shopping"},
			cats:     withPets,
			wantCat:  "Pets",
			wantIcon: "🧾",
		},
		{
			name:     "history falls back to description when payee empty",
			payee:    "",
			desc:     "Chewy AutoShip",
			history:  map[string]string{"Chewy AutoShip": "Pets"},
			cats:     withPets,
			wantCat:  "Pets",
			wantIcon: "🧾",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotCat, gotIcon := SuggestCategoryFromFields(tc.payee, tc.desc, tc.tags, tc.history, tc.cats)
			if gotCat != tc.wantCat || gotIcon != tc.wantIcon {
				t.Fatalf("SuggestCategoryFromFields(%q, %q, %v) = (%q, %q), want (%q, %q)",
					tc.payee, tc.desc, tc.tags, gotCat, gotIcon, tc.wantCat, tc.wantIcon)
			}
		})
	}
}

func TestSuggestCategoryExpandedCoverage(t *testing.T) {
	starter := DefaultCategories()
	cases := []struct {
		desc string
		want string
	}{
		// Household
		{"House cleaners biweekly", "Household"},
		{"Pest control quarterly", "Household"},
		{"Exterminator visit", "Household"},
		{"Ace Hardware nails", "Household"},
		{"Garage door repair", "Household"},
		{"Handyman drywall patch", "Household"},
		{"Plumber emergency visit", "Household"},
		{"Electrician outlet install", "Household"},
		{"Home Depot lumber", "Household"},
		{"IKEA bookshelf", "Household"},
		{"Laundry detergent", "Household"},
		// Groceries
		{"H Mart weekly produce", "Groceries"},
		{"HMart snacks", "Groceries"},
		{"99 Ranch Market", "Groceries"},
		{"Mitsuwa Marketplace", "Groceries"},
		{"Albertsons run", "Groceries"},
		{"Vons grocery delivery", "Groceries"},
		{"WinCo bulk bins", "Groceries"},
		{"Lidl groceries", "Groceries"},
		{"7-Eleven milk and bread", "Groceries"},
		{"7-11 water", "Groceries"},
		{"H-E-B weekly shop", "Groceries"},
		// Dining
		{"Wingstop combo", "Dining"},
		{"In-N-Out Drive Thru", "Dining"},
		{"Chick-fil-A lunch", "Dining"},
		{"McDonald's breakfast", "Dining"},
		{"Panda Express bowl", "Dining"},
		{"Shake Shack burgers", "Dining"},
		{"Five Guys fries", "Dining"},
		{"Mendocino Farms salad", "Dining"},
		{"The Habit Burger", "Dining"},
		{"Korean BBQ dinner", "Dining"},
		{"KBBQ Friday night", "Dining"},
		{"Hawaiian BBQ plate", "Dining"},
		{"Afghan kebab platter", "Dining"},
		{"Chinese food takeout", "Dining"},
		{"Dim sum Sunday", "Dining"},
		{"Turkey sandwich", "Dining"},
		{"Poke bowl", "Dining"},
		{"Dumpling house", "Dining"},
		{"Udon noodles", "Dining"},
		{"Thai curry", "Dining"},
		{"Fast food stop", "Dining"},
		{"Local brewery flight", "Dining"},
		{"Cocktail bar tab", "Dining"},
		{"Wine store bottle", "Dining"},
		// Utilities
		{"City Utils monthly", "Utilities"},
		{"Water bill Q3", "Utilities"},
		{"Water service fee", "Utilities"},
		{"Waste Management quarterly", "Utilities"},
		{"Garbage pickup", "Utilities"},
		{"Recycling fee", "Utilities"},
		{"Natural gas heating", "Utilities"},
		{"AT&T wireless plan", "Utilities"},
		{"ATT phone April", "Utilities"},
		{"Google Fi mobile bill", "Utilities"},
		{"Google One storage", "Utilities"},
		{"Google Cloud billing", "Utilities"},
		{"iCloud storage plan", "Utilities"},
		{"Apple storage monthly", "Utilities"},
		{"YouTube Premium family", "Utilities"},
		{"AWS hosting", "Utilities"},
		// Housing
		{"Renters insurance annual", "Housing"},
		{"Homeowners insurance", "Housing"},
		{"Security deposit", "Housing"},
		{"HOA monthly dues", "Housing"},
		{"Property management fee", "Housing"},
		{"Monthly apartment rent", "Housing"},
		{"Building maintenance", "Housing"},
		// Travel + priority over Housing insurance
		{"Travel insurance policy", "Travel"},
		{"Trip insurance", "Travel"},
		{"Global Entry renewal", "Travel"},
		{"United Airlines roundtrip", "Travel"},
		{"Airfare SFO to HND", "Travel"},
		{"Checked baggage fee", "Travel"},
		{"Marriott Downtown", "Travel"},
		{"Holiday Inn Express", "Travel"},
		{"Country Inn stay", "Travel"},
		{"Booking.com reservation", "Travel"},
		{"Hostel deposit", "Travel"},
		// Transport + priority over Travel hotels & Housing insurance
		{"Uber to Hyatt", "Transport"},
		{"Lyft to hotel", "Transport"},
		{"Parking at Marriott", "Transport"},
		{"Airport shuttle", "Transport"},
		{"Yellow taxi fare", "Transport"},
		{"Auto insurance 6 months", "Transport"},
		{"Car insurance renewal", "Transport"},
		{"Car rental weekend", "Transport"},
		{"Car registration DMV", "Transport"},
		{"Smog check", "Transport"},
		{"Bridge toll FasTrak", "Transport"},
		{"FasTrack invoice", "Transport"},
		{"Suica card reload", "Transport"},
		{"Pasmo transit top up", "Transport"},
		{"Clipper Card load", "Transport"},
		{"EV charging session", "Transport"},
		{"Tesla Supercharger", "Transport"},
		{"Tire rotation", "Transport"},
		{"Oil change and mechanic", "Transport"},
		// Health
		{"COVID test kit", "Health"},
		{"Rapid test pharmacy", "Health"},
		{"PCR test clinic", "Health"},
		{"Blood test copay", "Health"},
		{"Annual checkup", "Health"},
		{"Physical therapy visit", "Health"},
		{"Deep tissue massage", "Health"},
		{"Day spa pass", "Health"},
		{"Contact lens reorder", "Health"},
		{"Eyeglasses frames", "Health"},
		{"Gym week pass", "Health"},
		{"Flu vaccine", "Health"},
		{"Vitamin supplements", "Health"},
		// Entertainment
		{"AMC movie tickets", "Entertainment"},
		{"Regal Cinema evening", "Entertainment"},
		{"Cinemark IMAX", "Entertainment"},
		{"Netflix subscription", "Entertainment"},
		{"Apple TV monthly", "Entertainment"},
		{"HBO Max plan", "Entertainment"},
		{"Crunchyroll annual", "Entertainment"},
		{"YouTube Music", "Entertainment"},
		{"Audible membership", "Entertainment"},
		{"Disneyland tickets", "Entertainment"},
		{"Genie Plus add-on", "Entertainment"},
		{"Universal Studios pass", "Entertainment"},
		{"Great America admission", "Entertainment"},
		{"National Park pass", "Entertainment"},
		{"Art museum admission", "Entertainment"},
		{"Topgolf outing", "Entertainment"},
		{"Karaoke room", "Entertainment"},
		{"Escape room booking", "Entertainment"},
		{"Baseball game tickets", "Entertainment"},
		{"Xbox Game Pass", "Entertainment"},
		// Shopping
		{"Birthday gift", "Shopping"},
		{"Bday gift for colleague", "Shopping"},
		{"Wedding gift registry", "Shopping"},
		{"Gift card", "Shopping"},
		{"Cotton t-shirt", "Shopping"},
		{"Winter jacket", "Shopping"},
		{"Running sneakers", "Shopping"},
		{"HomeGoods lamp", "Shopping"},
		{"TJ Maxx haul", "Shopping"},
		{"Uniqlo basics", "Shopping"},
		{"Daiso organizers", "Shopping"},
		{"Muji stationery", "Shopping"},
		{"Shein order", "Shopping"},
		{"Crate and Barrel plates", "Shopping"},
		{"Shampoo and conditioner", "Shopping"},
		// False-positive guards (generic words shouldn't misclassify)
		{"Water bottle", "Other"},
		{"Max reimbursement", "Other"},
		{"Dinner at hotel restaurant", "Dining"},
		{"Coffee at airport cafe", "Dining"},
		{"Uber Eats pizza delivery", "Dining"},
		{"Unlabeled expense", "Other"},
	}

	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			got, _ := SuggestCategory(tc.desc, nil, nil, starter)
			if got != tc.want {
				t.Errorf("SuggestCategory(%q) = %q, want %q", tc.desc, got, tc.want)
			}
		})
	}
}

func TestFilterCategoryDuplicateTags(t *testing.T) {
	cases := []struct {
		name     string
		tags     []string
		category string
		want     []string
	}{
		{
			name:     "omits exact case-insensitive match",
			tags:     []string{"dining", "coffee"},
			category: "Dining",
			want:     []string{"coffee"},
		},
		{
			name:     "omits leading hash and whitespace match",
			tags:     []string{" #Household ", "groceries"},
			category: "  household  ",
			want:     []string{"groceries"},
		},
		{
			name:     "omits slugified multi-word match",
			tags:     []string{"date-night", "date night", "anniversary"},
			category: "Date Night",
			want:     []string{"anniversary"},
		},
		{
			name:     "omits utilities duplicate while keeping internet",
			tags:     []string{"utilities", "internet"},
			category: "Utilities",
			want:     []string{"internet"},
		},
		{
			name:     "empty category keeps all tags",
			tags:     []string{"groceries", "weekly"},
			category: "",
			want:     []string{"groceries", "weekly"},
		},
		{
			name:     "all duplicates returns empty non-nil slice",
			tags:     []string{"groceries"},
			category: "Groceries",
			want:     []string{},
		},
		{
			name:     "nil tags returns empty non-nil slice",
			tags:     nil,
			category: "Dining",
			want:     []string{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FilterCategoryDuplicateTags(tc.tags, tc.category)
			if got == nil {
				t.Fatalf("FilterCategoryDuplicateTags(%v, %q) returned nil, want non-nil %v", tc.tags, tc.category, tc.want)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("FilterCategoryDuplicateTags(%v, %q) = %v, want %v", tc.tags, tc.category, got, tc.want)
			}
		})
	}
}

func TestStarterCategoryIconsReturnsFreshCopy(t *testing.T) {
	m1 := StarterCategoryIcons()
	if len(m1) != len(DefaultCategories()) {
		t.Fatalf("len(StarterCategoryIcons()) = %d, want %d", len(m1), len(DefaultCategories()))
	}
	for _, cat := range DefaultCategories() {
		if m1[cat] == "" {
			t.Fatalf("starter category %q has empty icon", cat)
		}
		if m1[cat] != DefaultCategoryIcon(cat) {
			t.Fatalf("StarterCategoryIcons()[%q] = %q, want %q", cat, m1[cat], DefaultCategoryIcon(cat))
		}
	}
	if m1["Other"] != defaultTagIcon {
		t.Fatalf("StarterCategoryIcons()[Other] = %q, want %q", m1["Other"], defaultTagIcon)
	}
	m1["Dining"] = "🍕"
	if StarterCategoryIcons()["Dining"] != "🍽️" {
		t.Fatal("StarterCategoryIcons returned shared map")
	}
}

func TestValidateCategoryIcon(t *testing.T) {
	valid := []string{"🛒", "🍽️", "👨‍👩‍👧‍👦", "🏳️‍🌈", "  🐾  "}
	for _, raw := range valid {
		got, err := ValidateCategoryIcon(raw)
		if err != nil {
			t.Fatalf("ValidateCategoryIcon(%q) unexpected error: %v", raw, err)
		}
		if got != strings.TrimSpace(raw) {
			t.Fatalf("ValidateCategoryIcon(%q) = %q, want %q", raw, got, strings.TrimSpace(raw))
		}
	}

	invalid := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"whitespace", "   "},
		{"control char", "🐾\x00"},
		{"leading tab", "\t🥕"},
		{"newline", "🐾\n"},
		{"bidi override", "🐾\u202E"},
		{"arabic format char U+0600", "\u0600"},
		{"end of ayah U+06DD", "\u06DD"},
		{"invisible ZWJ+VS16 only", "\u200D\uFE0F"},
		{"invisible ZWJ only", "\u200D"},
		{"line separator U+2028", "🥕\u2028"},
		{"paragraph separator U+2029", "🥕\u2029"},
		{"over 32 runes", strings.Repeat("🛒", MaxCategoryIconRunes+1)},
	}
	for _, tc := range invalid {
		if _, err := ValidateCategoryIcon(tc.raw); err == nil {
			t.Fatalf("ValidateCategoryIcon(%s) expected error, got nil", tc.name)
		}
	}
}

func TestResolveCategoryIcon(t *testing.T) {
	groupIcons := map[string]string{
		"Dining": "🌮",
		"Pets":   "🐾",
	}
	if got := ResolveCategoryIcon("🍕", "Dining", groupIcons); got != "🍕" {
		t.Fatalf("explicit override = %q, want 🍕", got)
	}
	if got := ResolveCategoryIcon("   ", "dining", groupIcons); got != "🌮" {
		t.Fatalf("case-insensitive group icon = %q, want 🌮", got)
	}
	if got := ResolveCategoryIcon("", "Pets", groupIcons); got != "🐾" {
		t.Fatalf("custom group icon = %q, want 🐾", got)
	}
	if got := ResolveCategoryIcon("", "Groceries", groupIcons); got != "🛒" {
		t.Fatalf("starter fallback = %q, want 🛒", got)
	}
	if got := ResolveCategoryIcon("", "Unknown", groupIcons); got != defaultTagIcon {
		t.Fatalf("unknown fallback = %q, want %q", got, defaultTagIcon)
	}
}

func TestNormalizeGroupCategoriesWithIcons(t *testing.T) {
	t.Run("requires explicit non-empty icon for every category including Other", func(t *testing.T) {
		if _, _, err := NormalizeGroupCategoriesWithIcons(
			[]string{"Groceries", "Other"},
			map[string]string{"Groceries": "🛒"},
		); err == nil {
			t.Fatal("expected error when Other icon is missing")
		}
		if _, _, err := NormalizeGroupCategoriesWithIcons(
			[]string{"Groceries", "Other"},
			map[string]string{"Groceries": "🛒", "Other": "   "},
		); err == nil {
			t.Fatal("expected error when Other icon is whitespace")
		}
		if _, _, err := NormalizeGroupCategoriesWithIcons(
			[]string{"Groceries"},
			map[string]string{"Groceries": "🛒"},
		); err == nil {
			t.Fatal("expected error when auto-appended Other icon is missing")
		}
	})

	t.Run("rejects unknown keys, colliding keys, and >50 icon entries", func(t *testing.T) {
		if _, _, err := NormalizeGroupCategoriesWithIcons(
			[]string{"Family", "dining", "Other"},
			map[string]string{
				"family": "👨‍👩‍👧‍👦",
				"DINING": "🌮",
				"OTHER":  "📦",
				"Unused": "🚗",
			},
		); err == nil {
			t.Fatal("expected error for unknown key Unused")
		}
		if _, _, err := NormalizeGroupCategoriesWithIcons(
			[]string{"Dining", "Other"},
			map[string]string{
				"Dining": "🍽️",
				"dining": "🌮",
				"Other":  "🧾",
			},
		); err == nil {
			t.Fatal("expected error for colliding case-insensitive icon keys")
		}
		tooMany := make(map[string]string, MaxGroupCategories+1)
		for i := 0; i <= MaxGroupCategories; i++ {
			tooMany[fmt.Sprintf("C%d", i)] = "🏷️"
		}
		if _, err := NormalizeCategoryIconMap(tooMany); err == nil {
			t.Fatal("expected error for >50 icon entries in NormalizeCategoryIconMap")
		}
	})

	t.Run("normalizes casing and preserves valid ZWJ emojis", func(t *testing.T) {
		cats, icons, err := NormalizeGroupCategoriesWithIcons(
			[]string{"  Family ", "dining", "other"},
			map[string]string{
				"family": "👨‍👩‍👧‍👦",
				"DINING": " 🌮 ",
				"OTHER":  "📦",
			},
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantCats := []string{"Family", "dining", "Other"}
		if !slices.Equal(cats, wantCats) {
			t.Fatalf("cats = %v, want %v", cats, wantCats)
		}
		if icons["Family"] != "👨‍👩‍👧‍👦" || icons["dining"] != "🌮" || icons["Other"] != "📦" {
			t.Fatalf("unexpected icons: %+v", icons)
		}
	})
}
