package ledger

import (
	"reflect"
	"strings"
	"testing"
)

func TestNormalizeTags(t *testing.T) {
	raw := []string{" #Groceries ", "date night", "#Date   Night", "", "  #  ", "DINING", "groceries"}
	want := []string{"groceries", "date-night", "dining"}
	got := NormalizeTags(raw)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("NormalizeTags(%v) = %v, want %v", raw, got, want)
	}
}

func TestNormalizeMerchantKey(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"Trader Joe's", "trader joes"},
		{"Trader Joe's #142", "trader joes"},
		{"Costco Wholesale # 423 - SOMA", "costco wholesale soma"},
		{"Target Store 1234", "target"},
		{"Target Store #123", "target"},
		{"Café Blue", "café blue"},
		{"東京ラーメン #12", "東京ラーメン"},
		{"  PG&E  ", "pg e"},
	}
	for _, tc := range tests {
		if got := NormalizeMerchantKey(tc.in); got != tc.want {
			t.Errorf("NormalizeMerchantKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSuggestTags(t *testing.T) {
	history := map[string][]string{
		"Trader Joe's #101": {"#Groceries", "weekly"},
		"My Custom Shop":    {"special", "gifts"},
		"Café Blue":         {"coffee", "favorite"},
		"東京ラーメン":            {"ramen", "favorite"},
	}

	t.Run("merchant history takes priority", func(t *testing.T) {
		tags, icon := SuggestTags("Trader Joe's #205", history)
		if !reflect.DeepEqual(tags, []string{"groceries", "weekly"}) {
			t.Fatalf("tags = %v, want [groceries weekly]", tags)
		}
		if icon != "🛒" {
			t.Fatalf("icon = %q, want 🛒", icon)
		}
	})

	t.Run("unicode merchant history lookup", func(t *testing.T) {
		tags, icon := SuggestTags("café blue #7", history)
		if !reflect.DeepEqual(tags, []string{"coffee", "favorite"}) || icon != "☕" {
			t.Fatalf("café blue got (%v, %q), want ([coffee favorite], ☕)", tags, icon)
		}
		tags, icon = SuggestTags("東京ラーメン #42", history)
		if !reflect.DeepEqual(tags, []string{"ramen", "favorite"}) || icon != "🍽️" {
			t.Fatalf("東京ラーメン got (%v, %q), want ([ramen favorite], 🍽️)", tags, icon)
		}
	})

	t.Run("merchant history fallback icon", func(t *testing.T) {
		tags, icon := SuggestTags("My Custom Shop", history)
		if !reflect.DeepEqual(tags, []string{"special", "gifts"}) || icon != "🧾" {
			t.Fatalf("got (%v, %q), want ([special gifts], 🧾)", tags, icon)
		}
	})

	t.Run("keyword rules", func(t *testing.T) {
		cases := []struct {
			desc     string
			wantTags []string
			wantIcon string
		}{
			{"Costco Wholesale", []string{"groceries"}, "🛒"},
			{"PG&E Electric", []string{"utilities"}, "⚡"},
			{"Coffee Run", []string{"dining", "coffee"}, "☕"},
			{"Sushi Dinner", []string{"dining"}, "🍽️"},
			{"Monthly Rent", []string{"housing"}, "🏠"},
			{"Lift Tickets", []string{"travel"}, "✈️"},
			{"Concert Tickets", []string{"entertainment"}, "🎟️"},
			{"Parent Teacher Assn", []string{}, "🧾"},
			{"Marketing SaaS", []string{}, "🧾"},
			{"Dog training", []string{}, "🧾"},
			{"Stroll in the park", []string{}, "🧾"},
			{"Exuberant party", []string{}, "🧾"},
			{"Retarget campaign", []string{}, "🧾"},
			{"Completely Unknown Vendor", []string{}, "🧾"},
		}
		for _, tc := range cases {
			tags, icon := SuggestTags(tc.desc, nil)
			if !reflect.DeepEqual(tags, tc.wantTags) || icon != tc.wantIcon {
				t.Errorf("SuggestTags(%q) = (%v, %q), want (%v, %q)", tc.desc, tags, icon, tc.wantTags, tc.wantIcon)
			}
		}
	})
}

func TestSpec06_BuildVenmoLinks(t *testing.T) {
	links, err := BuildVenmoLinks("@alex-demo", 4250, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	wantMobile := "venmo://paycharge?txn=pay&recipients=alex-demo&amount=42.50&note=SplitLedger%20settle%20up"
	wantDesktop := "https://venmo.com/alex-demo?txn=pay&amount=42.50&note=SplitLedger%20settle%20up"
	if links.Handle != "alex-demo" || links.AmountFormatted != "42.50" || links.Note != "SplitLedger settle up" {
		t.Fatalf("unexpected fields: %+v", links)
	}
	if links.MobileDeepLink != wantMobile {
		t.Fatalf("MobileDeepLink = %q, want %q", links.MobileDeepLink, wantMobile)
	}
	if links.DesktopURL != wantDesktop {
		t.Fatalf("DesktopURL = %q, want %q", links.DesktopURL, wantDesktop)
	}
}

func TestBuildVenmoLinksSpecialCharsAndValidation(t *testing.T) {
	links, err := BuildVenmoLinks("  @sam_user-1  ", 125, "Food & Drinks + Tip")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(links.MobileDeepLink, "note=Food%20%26%20Drinks%20%2B%20Tip") {
		t.Fatalf("mobile note not properly escaped: %q", links.MobileDeepLink)
	}
	if !strings.Contains(links.DesktopURL, "note=Food%20%26%20Drinks%20%2B%20Tip") {
		t.Fatalf("desktop note not properly escaped: %q", links.DesktopURL)
	}

	invalidHandles := []string{
		"",
		"@",
		"alex?txn=evil",
		"alex/path",
		"alex&note=hack",
		"alex#frag",
		"alex smith",
		"@@alex",
	}
	for _, h := range invalidHandles {
		if _, err := BuildVenmoLinks(h, 100, "test"); err == nil {
			t.Errorf("expected error for invalid Venmo handle %q", h)
		}
	}

	for _, amt := range []int64{0, -1, -500} {
		if _, err := BuildVenmoLinks("@alex", amt, "test"); err == nil {
			t.Errorf("expected error for invalid Venmo amount %d", amt)
		}
	}
}
