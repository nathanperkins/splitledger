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
