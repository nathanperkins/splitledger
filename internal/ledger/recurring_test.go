package ledger

import "testing"

func TestValidateRecurringFrequency(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", RecurringFrequencyMonthly},
		{"   ", RecurringFrequencyMonthly},
		{"weekly", RecurringFrequencyWeekly},
		{"Weekly", RecurringFrequencyWeekly},
		{" biweekly ", RecurringFrequencyBiweekly},
		{"monthly", RecurringFrequencyMonthly},
		{"QUARTERLY", RecurringFrequencyQuarterly},
		{"yearly", RecurringFrequencyYearly},
	}
	for _, tc := range cases {
		got, err := ValidateRecurringFrequency(tc.in)
		if err != nil {
			t.Fatalf("ValidateRecurringFrequency(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("ValidateRecurringFrequency(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	for _, bad := range []string{"daily", "annual", "every_2_weeks", "custom", "bi-weekly"} {
		if got, err := ValidateRecurringFrequency(bad); err == nil {
			t.Fatalf("ValidateRecurringFrequency(%q) = %q, want error", bad, got)
		}
	}
}

func TestAdvanceRecurringDate(t *testing.T) {
	cases := []struct {
		name      string
		date      string
		anchorDay int
		freq      string
		want      string
	}{
		// Weekly
		{"weekly basic", "2026-03-01", 1, RecurringFrequencyWeekly, "2026-03-08"},
		{"weekly month rollover", "2026-01-28", 28, RecurringFrequencyWeekly, "2026-02-04"},
		{"weekly leap feb", "2024-02-25", 25, RecurringFrequencyWeekly, "2024-03-03"},
		{"weekly year rollover", "2026-12-28", 28, RecurringFrequencyWeekly, "2027-01-04"},

		// Biweekly
		{"biweekly basic", "2026-03-01", 1, RecurringFrequencyBiweekly, "2026-03-15"},
		{"biweekly month rollover", "2026-02-20", 20, RecurringFrequencyBiweekly, "2026-03-06"},
		{"biweekly leap feb", "2024-02-20", 20, RecurringFrequencyBiweekly, "2024-03-05"},
		{"biweekly year rollover", "2026-12-28", 28, RecurringFrequencyBiweekly, "2027-01-11"},

		// Monthly
		{"monthly jan 31 non-leap to feb 28", "2026-01-31", 31, RecurringFrequencyMonthly, "2026-02-28"},
		{"monthly feb 28 restores mar 31", "2026-02-28", 31, RecurringFrequencyMonthly, "2026-03-31"},
		{"monthly mar 31 to apr 30", "2026-03-31", 31, RecurringFrequencyMonthly, "2026-04-30"},
		{"monthly apr 30 restores may 31", "2026-04-30", 31, RecurringFrequencyMonthly, "2026-05-31"},
		{"monthly may 31 to jun 30", "2026-05-31", 31, RecurringFrequencyMonthly, "2026-06-30"},
		{"monthly aug 31 to sep 30", "2026-08-31", 31, RecurringFrequencyMonthly, "2026-09-30"},
		{"monthly oct 31 to nov 30", "2026-10-31", 31, RecurringFrequencyMonthly, "2026-11-30"},
		{"monthly nov 30 restores dec 31", "2026-11-30", 31, RecurringFrequencyMonthly, "2026-12-31"},
		{"monthly jan 31 leap year to feb 29", "2024-01-31", 31, RecurringFrequencyMonthly, "2024-02-29"},
		{"monthly feb 29 leap year restores mar 31", "2024-02-29", 31, RecurringFrequencyMonthly, "2024-03-31"},
		{"monthly dec year rollover", "2026-12-28", 28, RecurringFrequencyMonthly, "2027-01-28"},
		{"monthly empty freq defaults monthly", "2026-01-15", 15, "", "2026-02-15"},
		{"monthly anchor day 0 clamped to 1", "2026-01-01", 0, RecurringFrequencyMonthly, "2026-02-01"},
		{"monthly negative anchor day clamped to 1", "2026-01-15", -5, RecurringFrequencyMonthly, "2026-02-01"},
		{"monthly anchor day > 31 clamped to month end", "2026-01-15", 40, RecurringFrequencyMonthly, "2026-02-28"},

		// Quarterly
		{"quarterly basic", "2026-01-15", 15, RecurringFrequencyQuarterly, "2026-04-15"},
		{"quarterly anchor 31 nov to feb non-leap", "2026-11-30", 31, RecurringFrequencyQuarterly, "2027-02-28"},
		{"quarterly anchor 31 feb to may 31", "2027-02-28", 31, RecurringFrequencyQuarterly, "2027-05-31"},
		{"quarterly anchor 31 nov 2023 to feb 29 2024", "2023-11-30", 31, RecurringFrequencyQuarterly, "2024-02-29"},
		{"quarterly anchor 31 feb 2024 to may 31 2024", "2024-02-29", 31, RecurringFrequencyQuarterly, "2024-05-31"},
		{"quarterly anchor 31 may to aug 31", "2024-05-31", 31, RecurringFrequencyQuarterly, "2024-08-31"},
		{"quarterly anchor 31 aug to nov 30", "2024-08-31", 31, RecurringFrequencyQuarterly, "2024-11-30"},
		{"quarterly dec year rollover", "2026-12-28", 28, RecurringFrequencyQuarterly, "2027-03-28"},

		// Yearly
		{"yearly basic", "2026-06-15", 15, RecurringFrequencyYearly, "2027-06-15"},
		{"yearly non-leap to leap recovery", "2023-02-28", 29, RecurringFrequencyYearly, "2024-02-29"},
		{"yearly leap day 2024 to 2025", "2024-02-29", 29, RecurringFrequencyYearly, "2025-02-28"},
		{"yearly leap day 2025 to 2026", "2025-02-28", 29, RecurringFrequencyYearly, "2026-02-28"},
		{"yearly leap day 2026 to 2027", "2026-02-28", 29, RecurringFrequencyYearly, "2027-02-28"},
		{"yearly leap day 2027 restores feb 29 2028", "2027-02-28", 29, RecurringFrequencyYearly, "2028-02-29"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := AdvanceRecurringDate(tc.date, tc.anchorDay, tc.freq)
			if err != nil {
				t.Fatalf("AdvanceRecurringDate(%q, %d, %q) unexpected err: %v", tc.date, tc.anchorDay, tc.freq, err)
			}
			if got != tc.want {
				t.Fatalf("AdvanceRecurringDate(%q, %d, %q) = %q, want %q", tc.date, tc.anchorDay, tc.freq, got, tc.want)
			}
		})
	}

	// Year > 9999 guards across all cadences.
	for _, tc := range []struct {
		date string
		freq string
	}{
		{"9999-12-28", RecurringFrequencyWeekly},
		{"9999-12-20", RecurringFrequencyBiweekly},
		{"9999-12-31", RecurringFrequencyMonthly},
		{"9999-10-15", RecurringFrequencyQuarterly},
		{"9999-01-01", RecurringFrequencyYearly},
	} {
		if got, err := AdvanceRecurringDate(tc.date, 31, tc.freq); err == nil {
			t.Fatalf("expected year overflow error for (%q, %q), got %q", tc.date, tc.freq, got)
		}
	}

	// Invalid frequency & invalid/non-padded dates.
	if _, err := AdvanceRecurringDate("2026-01-01", 1, "daily"); err == nil {
		t.Fatal("expected error for invalid frequency")
	}
	if _, err := AdvanceRecurringDate("2026-13-01", 1, RecurringFrequencyMonthly); err == nil {
		t.Fatal("expected error for invalid ISO date")
	}
	if _, err := AdvanceRecurringDate("2026-2-5", 5, RecurringFrequencyMonthly); err == nil {
		t.Fatal("expected error for non-padded ISO date")
	}
}

func TestNextUpcomingRecurringDate(t *testing.T) {
	cases := []struct {
		name      string
		stored    string
		anchorDay int
		freq      string
		asOf      string
		want      string
	}{
		{"already future unchanged", "2027-03-15", 15, RecurringFrequencyMonthly, "2027-01-01", "2027-03-15"},
		{"same day unchanged", "2027-01-01", 1, RecurringFrequencyMonthly, "2027-01-01", "2027-01-01"},
		{"monthly paused multiple months", "2026-08-15", 15, RecurringFrequencyMonthly, "2027-01-01", "2027-01-15"},
		{"monthly anchor 31 clamps feb non-leap", "2026-01-31", 31, RecurringFrequencyMonthly, "2026-02-10", "2026-02-28"},
		{"monthly anchor 31 recovers mar 31", "2026-01-31", 31, RecurringFrequencyMonthly, "2026-03-01", "2026-03-31"},
		{"monthly anchor 31 clamps feb leap year", "2024-01-31", 31, RecurringFrequencyMonthly, "2024-02-15", "2024-02-29"},
		{"monthly anchor 31 recovers mar 31 after leap feb", "2024-01-31", 31, RecurringFrequencyMonthly, "2024-03-01", "2024-03-31"},
		{"monthly exact hit on advanced date", "2026-11-30", 31, RecurringFrequencyMonthly, "2026-12-31", "2026-12-31"},
		{"weekly advances by 7 days", "2026-12-14", 14, RecurringFrequencyWeekly, "2027-01-01", "2027-01-04"},
		{"biweekly advances by 14 days", "2026-11-30", 30, RecurringFrequencyBiweekly, "2027-01-01", "2027-01-11"},
		{"quarterly anchor 31 nov to feb non-leap", "2026-08-31", 31, RecurringFrequencyQuarterly, "2027-01-01", "2027-02-28"},
		{"quarterly anchor 31 recovers may 31", "2026-11-30", 31, RecurringFrequencyQuarterly, "2027-03-01", "2027-05-31"},
		{"yearly leap day feb 29 2024 to 2025", "2024-02-29", 29, RecurringFrequencyYearly, "2025-01-01", "2025-02-28"},
		{"yearly leap day recovers feb 29 2028", "2024-02-29", 29, RecurringFrequencyYearly, "2027-03-01", "2028-02-29"},
		{"empty freq defaults monthly", "2026-10-10", 10, "", "2027-01-01", "2027-01-10"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NextUpcomingRecurringDate(tc.stored, tc.anchorDay, tc.freq, tc.asOf)
			if err != nil {
				t.Fatalf("NextUpcomingRecurringDate(%q, %d, %q, %q) unexpected err: %v", tc.stored, tc.anchorDay, tc.freq, tc.asOf, err)
			}
			if got != tc.want {
				t.Fatalf("NextUpcomingRecurringDate(%q, %d, %q, %q) = %q, want %q", tc.stored, tc.anchorDay, tc.freq, tc.asOf, got, tc.want)
			}
		})
	}

	if _, err := NextUpcomingRecurringDate("2026-13-01", 1, RecurringFrequencyMonthly, "2027-01-01"); err == nil {
		t.Fatal("expected error for invalid storedNextRunDate")
	}
	if _, err := NextUpcomingRecurringDate("2026-01-01", 1, RecurringFrequencyMonthly, "2027-1-1"); err == nil {
		t.Fatal("expected error for invalid asOf date")
	}
	if _, err := NextUpcomingRecurringDate("2026-01-01", 1, "daily", "2027-01-01"); err == nil {
		t.Fatal("expected error for invalid frequency")
	}
	if _, err := NextUpcomingRecurringDate("1800-01-01", 1, RecurringFrequencyWeekly, "2100-01-01"); err == nil {
		t.Fatal("expected iteration cap error for oversized weekly gap")
	}
}
