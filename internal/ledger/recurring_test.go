package ledger

import "testing"

func TestResolveRecurringCadence(t *testing.T) {
	cases := []struct {
		name    string
		freq    string
		count   int
		unit    string
		want    RecurringCadence
		wantPh  string
		wantAnc bool
	}{
		{"empty defaults monthly", "", 0, "", RecurringCadence{RecurringFrequencyMonthly, 1, RecurringIntervalUnitMonths}, "monthly", true},
		{"whitespace defaults monthly", "   ", 0, "  ", RecurringCadence{RecurringFrequencyMonthly, 1, RecurringIntervalUnitMonths}, "monthly", true},
		{"empty freq with interval treats as custom", "", 6, "months", RecurringCadence{RecurringFrequencyCustom, 6, RecurringIntervalUnitMonths}, "every 6 months", true},
		{"weekly preset", "Weekly", 0, "", RecurringCadence{RecurringFrequencyWeekly, 1, RecurringIntervalUnitWeeks}, "weekly", false},
		{"monthly preset", "monthly", 0, "", RecurringCadence{RecurringFrequencyMonthly, 1, RecurringIntervalUnitMonths}, "monthly", true},
		{"yearly preset", "YEARLY", 0, "", RecurringCadence{RecurringFrequencyYearly, 1, RecurringIntervalUnitYears}, "yearly", true},
		{"biweekly alias normalizes custom 2 weeks", " biweekly ", 0, "", RecurringCadence{RecurringFrequencyCustom, 2, RecurringIntervalUnitWeeks}, "every 2 weeks", false},
		{"quarterly alias normalizes custom 3 months", "QUARTERLY", 0, "", RecurringCadence{RecurringFrequencyCustom, 3, RecurringIntervalUnitMonths}, "every 3 months", true},
		{"semiannual alias", "semiannual", 0, "", RecurringCadence{RecurringFrequencyCustom, 6, RecurringIntervalUnitMonths}, "every 6 months", true},
		{"semi-annual alias", "semi-annual", 0, "", RecurringCadence{RecurringFrequencyCustom, 6, RecurringIntervalUnitMonths}, "every 6 months", true},
		{"semi_annual alias", "semi_annual", 0, "", RecurringCadence{RecurringFrequencyCustom, 6, RecurringIntervalUnitMonths}, "every 6 months", true},
		{"preset with matching interval allowed", "monthly", 1, "months", RecurringCadence{RecurringFrequencyMonthly, 1, RecurringIntervalUnitMonths}, "monthly", true},
		{"custom 1 day stays custom", "custom", 1, "days", RecurringCadence{RecurringFrequencyCustom, 1, RecurringIntervalUnitDays}, "every day", false},
		{"custom 10 days", "custom", 10, "days", RecurringCadence{RecurringFrequencyCustom, 10, RecurringIntervalUnitDays}, "every 10 days", false},
		{"custom 365 days max", "custom", 365, "days", RecurringCadence{RecurringFrequencyCustom, 365, RecurringIntervalUnitDays}, "every 365 days", false},
		{"custom 4 weeks", "custom", 4, "weeks", RecurringCadence{RecurringFrequencyCustom, 4, RecurringIntervalUnitWeeks}, "every 4 weeks", false},
		{"custom 52 weeks max", "custom", 52, "weeks", RecurringCadence{RecurringFrequencyCustom, 52, RecurringIntervalUnitWeeks}, "every 52 weeks", false},
		{"custom 6 months", "custom", 6, "months", RecurringCadence{RecurringFrequencyCustom, 6, RecurringIntervalUnitMonths}, "every 6 months", true},
		{"custom 60 months max", "custom", 60, "months", RecurringCadence{RecurringFrequencyCustom, 60, RecurringIntervalUnitMonths}, "every 60 months", true},
		{"custom 2 years", "custom", 2, "years", RecurringCadence{RecurringFrequencyCustom, 2, RecurringIntervalUnitYears}, "every 2 years", true},
		{"custom 10 years max", "custom", 10, "years", RecurringCadence{RecurringFrequencyCustom, 10, RecurringIntervalUnitYears}, "every 10 years", true},
		{"canonicalize 1 week to weekly", "custom", 1, "weeks", RecurringCadence{RecurringFrequencyWeekly, 1, RecurringIntervalUnitWeeks}, "weekly", false},
		{"canonicalize 1 month to monthly", "custom", 1, "months", RecurringCadence{RecurringFrequencyMonthly, 1, RecurringIntervalUnitMonths}, "monthly", true},
		{"canonicalize 1 year to yearly", "custom", 1, "years", RecurringCadence{RecurringFrequencyYearly, 1, RecurringIntervalUnitYears}, "yearly", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveRecurringCadence(tc.freq, tc.count, tc.unit)
			if err != nil {
				t.Fatalf("ResolveRecurringCadence(%q, %d, %q) unexpected error: %v", tc.freq, tc.count, tc.unit, err)
			}
			if got != tc.want {
				t.Fatalf("ResolveRecurringCadence(%q, %d, %q) = %+v, want %+v", tc.freq, tc.count, tc.unit, got, tc.want)
			}
			if got.ActivityPhrase() != tc.wantPh {
				t.Fatalf("ActivityPhrase() = %q, want %q", got.ActivityPhrase(), tc.wantPh)
			}
			if got.IsDayOfMonthAnchored() != tc.wantAnc {
				t.Fatalf("IsDayOfMonthAnchored() = %v, want %v", got.IsDayOfMonthAnchored(), tc.wantAnc)
			}
		})
	}

	invalid := []struct {
		name  string
		freq  string
		count int
		unit  string
	}{
		{"daily rejected", "daily", 0, ""},
		{"annual rejected", "annual", 0, ""},
		{"every_2_weeks rejected", "every_2_weeks", 0, ""},
		{"bi-weekly rejected", "bi-weekly", 0, ""},
		{"custom missing unit and count", "custom", 0, ""},
		{"custom invalid unit", "custom", 2, "quarters"},
		{"custom days zero", "custom", 0, "days"},
		{"custom days negative", "custom", -1, "days"},
		{"custom days over max", "custom", 366, "days"},
		{"custom weeks over max", "custom", 53, "weeks"},
		{"custom months over max", "custom", 61, "months"},
		{"custom years over max", "custom", 11, "years"},
		{"preset conflicts with count", "monthly", 6, "months"},
		{"preset conflicts with unit", "weekly", 1, "days"},
		{"alias conflicts with count", "quarterly", 6, "months"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ResolveRecurringCadence(tc.freq, tc.count, tc.unit); err == nil {
				t.Fatalf("ResolveRecurringCadence(%q, %d, %q) = %+v, want error", tc.freq, tc.count, tc.unit, got)
			}
		})
	}
}

func TestValidateRecurringFrequency(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", RecurringFrequencyMonthly},
		{"   ", RecurringFrequencyMonthly},
		{"weekly", RecurringFrequencyWeekly},
		{"Weekly", RecurringFrequencyWeekly},
		{" biweekly ", RecurringFrequencyCustom},
		{"monthly", RecurringFrequencyMonthly},
		{"QUARTERLY", RecurringFrequencyCustom},
		{"semiannual", RecurringFrequencyCustom},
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

func TestAdvanceRecurringCadenceDate(t *testing.T) {
	cases := []struct {
		name      string
		date      string
		anchorDay int
		cad       RecurringCadence
		want      string
	}{
		// Weekly
		{"weekly basic", "2026-03-01", 1, RecurringCadence{RecurringFrequencyWeekly, 1, RecurringIntervalUnitWeeks}, "2026-03-08"},
		{"weekly month rollover", "2026-01-28", 28, RecurringCadence{RecurringFrequencyWeekly, 1, RecurringIntervalUnitWeeks}, "2026-02-04"},
		{"weekly leap feb", "2024-02-25", 25, RecurringCadence{RecurringFrequencyWeekly, 1, RecurringIntervalUnitWeeks}, "2024-03-03"},
		{"weekly year rollover", "2026-12-28", 28, RecurringCadence{RecurringFrequencyWeekly, 1, RecurringIntervalUnitWeeks}, "2027-01-04"},

		// Custom days
		{"custom 1 day", "2026-12-31", 31, RecurringCadence{RecurringFrequencyCustom, 1, RecurringIntervalUnitDays}, "2027-01-01"},
		{"custom 10 days", "2026-02-25", 25, RecurringCadence{RecurringFrequencyCustom, 10, RecurringIntervalUnitDays}, "2026-03-07"},
		{"custom 10 days leap year", "2024-02-25", 25, RecurringCadence{RecurringFrequencyCustom, 10, RecurringIntervalUnitDays}, "2024-03-06"},

		// Custom weeks (including biweekly)
		{"custom 2 weeks basic", "2026-03-01", 1, RecurringCadence{RecurringFrequencyCustom, 2, RecurringIntervalUnitWeeks}, "2026-03-15"},
		{"custom 2 weeks year rollover", "2026-12-28", 28, RecurringCadence{RecurringFrequencyCustom, 2, RecurringIntervalUnitWeeks}, "2027-01-11"},
		{"custom 4 weeks", "2026-01-01", 1, RecurringCadence{RecurringFrequencyCustom, 4, RecurringIntervalUnitWeeks}, "2026-01-29"},

		// Monthly
		{"monthly jan 31 non-leap to feb 28", "2026-01-31", 31, RecurringCadence{RecurringFrequencyMonthly, 1, RecurringIntervalUnitMonths}, "2026-02-28"},
		{"monthly feb 28 restores mar 31", "2026-02-28", 31, RecurringCadence{RecurringFrequencyMonthly, 1, RecurringIntervalUnitMonths}, "2026-03-31"},
		{"monthly jan 31 leap year to feb 29", "2024-01-31", 31, RecurringCadence{RecurringFrequencyMonthly, 1, RecurringIntervalUnitMonths}, "2024-02-29"},
		{"monthly feb 29 leap year restores mar 31", "2024-02-29", 31, RecurringCadence{RecurringFrequencyMonthly, 1, RecurringIntervalUnitMonths}, "2024-03-31"},
		{"monthly anchor day 0 clamped to 1", "2026-01-01", 0, RecurringCadence{RecurringFrequencyMonthly, 1, RecurringIntervalUnitMonths}, "2026-02-01"},
		{"monthly anchor day > 31 clamped to month end", "2026-01-15", 40, RecurringCadence{RecurringFrequencyMonthly, 1, RecurringIntervalUnitMonths}, "2026-02-28"},

		// Custom months (quarterly, 6-month semi-annual)
		{"quarterly basic", "2026-01-15", 15, RecurringCadence{RecurringFrequencyCustom, 3, RecurringIntervalUnitMonths}, "2026-04-15"},
		{"quarterly anchor 31 nov to feb non-leap", "2026-11-30", 31, RecurringCadence{RecurringFrequencyCustom, 3, RecurringIntervalUnitMonths}, "2027-02-28"},
		{"quarterly anchor 31 feb to may 31", "2027-02-28", 31, RecurringCadence{RecurringFrequencyCustom, 3, RecurringIntervalUnitMonths}, "2027-05-31"},
		{"semiannual basic", "2026-11-15", 15, RecurringCadence{RecurringFrequencyCustom, 6, RecurringIntervalUnitMonths}, "2027-05-15"},
		{"semiannual anchor 31 aug to feb non-leap", "2026-08-31", 31, RecurringCadence{RecurringFrequencyCustom, 6, RecurringIntervalUnitMonths}, "2027-02-28"},
		{"semiannual anchor 31 feb recovers aug 31", "2027-02-28", 31, RecurringCadence{RecurringFrequencyCustom, 6, RecurringIntervalUnitMonths}, "2027-08-31"},
		{"semiannual anchor 31 aug 2023 to feb 29 2024", "2023-08-31", 31, RecurringCadence{RecurringFrequencyCustom, 6, RecurringIntervalUnitMonths}, "2024-02-29"},

		// Yearly & custom years
		{"yearly basic", "2026-06-15", 15, RecurringCadence{RecurringFrequencyYearly, 1, RecurringIntervalUnitYears}, "2027-06-15"},
		{"yearly leap day 2024 to 2025", "2024-02-29", 29, RecurringCadence{RecurringFrequencyYearly, 1, RecurringIntervalUnitYears}, "2025-02-28"},
		{"yearly leap day 2027 restores feb 29 2028", "2027-02-28", 29, RecurringCadence{RecurringFrequencyYearly, 1, RecurringIntervalUnitYears}, "2028-02-29"},
		{"custom 2 years leap day clamps 2026", "2024-02-29", 29, RecurringCadence{RecurringFrequencyCustom, 2, RecurringIntervalUnitYears}, "2026-02-28"},
		{"custom 2 years leap day recovers 2028", "2026-02-28", 29, RecurringCadence{RecurringFrequencyCustom, 2, RecurringIntervalUnitYears}, "2028-02-29"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := AdvanceRecurringCadenceDate(tc.date, tc.anchorDay, tc.cad)
			if err != nil {
				t.Fatalf("AdvanceRecurringCadenceDate(%q, %d, %+v) unexpected err: %v", tc.date, tc.anchorDay, tc.cad, err)
			}
			if got != tc.want {
				t.Fatalf("AdvanceRecurringCadenceDate(%q, %d, %+v) = %q, want %q", tc.date, tc.anchorDay, tc.cad, got, tc.want)
			}
		})
	}

	// Year > 9999 guards across units.
	for _, tc := range []struct {
		date string
		cad  RecurringCadence
	}{
		{"9999-12-25", RecurringCadence{RecurringFrequencyCustom, 10, RecurringIntervalUnitDays}},
		{"9999-12-28", RecurringCadence{RecurringFrequencyWeekly, 1, RecurringIntervalUnitWeeks}},
		{"9999-12-20", RecurringCadence{RecurringFrequencyCustom, 2, RecurringIntervalUnitWeeks}},
		{"9999-12-31", RecurringCadence{RecurringFrequencyMonthly, 1, RecurringIntervalUnitMonths}},
		{"9999-08-15", RecurringCadence{RecurringFrequencyCustom, 6, RecurringIntervalUnitMonths}},
		{"9999-01-01", RecurringCadence{RecurringFrequencyYearly, 1, RecurringIntervalUnitYears}},
		{"9998-06-01", RecurringCadence{RecurringFrequencyCustom, 2, RecurringIntervalUnitYears}},
	} {
		if got, err := AdvanceRecurringCadenceDate(tc.date, 31, tc.cad); err == nil {
			t.Fatalf("expected year overflow error for (%q, %+v), got %q", tc.date, tc.cad, got)
		}
	}

	// Wrapper compatibility & invalid dates.
	if got, err := AdvanceRecurringDate("2026-08-31", 31, "semiannual"); err != nil || got != "2027-02-28" {
		t.Fatalf("AdvanceRecurringDate semiannual = (%q, %v), want (2027-02-28, nil)", got, err)
	}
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
		cad       RecurringCadence
		asOf      string
		want      string
	}{
		{"already future unchanged", "2027-03-15", 15, RecurringCadence{RecurringFrequencyMonthly, 1, RecurringIntervalUnitMonths}, "2027-01-01", "2027-03-15"},
		{"same day unchanged", "2027-01-01", 1, RecurringCadence{RecurringFrequencyMonthly, 1, RecurringIntervalUnitMonths}, "2027-01-01", "2027-01-01"},
		{"monthly anchor 31 clamps feb non-leap", "2026-01-31", 31, RecurringCadence{RecurringFrequencyMonthly, 1, RecurringIntervalUnitMonths}, "2026-02-10", "2026-02-28"},
		{"monthly anchor 31 recovers mar 31", "2026-01-31", 31, RecurringCadence{RecurringFrequencyMonthly, 1, RecurringIntervalUnitMonths}, "2026-03-01", "2026-03-31"},
		{"weekly advances by 7 days", "2026-12-14", 14, RecurringCadence{RecurringFrequencyWeekly, 1, RecurringIntervalUnitWeeks}, "2027-01-01", "2027-01-04"},
		{"custom 2 weeks", "2026-11-30", 30, RecurringCadence{RecurringFrequencyCustom, 2, RecurringIntervalUnitWeeks}, "2027-01-01", "2027-01-11"},
		{"custom 10 days", "2026-12-15", 15, RecurringCadence{RecurringFrequencyCustom, 10, RecurringIntervalUnitDays}, "2027-01-01", "2027-01-04"},
		{"custom 6 months recovers aug 31", "2026-08-31", 31, RecurringCadence{RecurringFrequencyCustom, 6, RecurringIntervalUnitMonths}, "2027-03-01", "2027-08-31"},
		{"custom 2 years recovers leap day", "2024-02-29", 29, RecurringCadence{RecurringFrequencyCustom, 2, RecurringIntervalUnitYears}, "2027-01-01", "2028-02-29"},
		{"empty defaults monthly", "2026-10-10", 10, RecurringCadence{}, "2027-01-01", "2027-01-10"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NextUpcomingRecurringCadenceDate(tc.stored, tc.anchorDay, tc.cad, tc.asOf)
			if err != nil {
				t.Fatalf("NextUpcomingRecurringCadenceDate(%q, %d, %+v, %q) unexpected err: %v", tc.stored, tc.anchorDay, tc.cad, tc.asOf, err)
			}
			if got != tc.want {
				t.Fatalf("NextUpcomingRecurringCadenceDate(%q, %d, %+v, %q) = %q, want %q", tc.stored, tc.anchorDay, tc.cad, tc.asOf, got, tc.want)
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

func TestResolvePatchedRecurringCadence(t *testing.T) {
	strPtr := func(s string) *string { return &s }
	intPtr := func(n int) *int { return &n }

	monthly := RecurringCadence{RecurringFrequencyMonthly, 1, RecurringIntervalUnitMonths}
	sixMonths := RecurringCadence{RecurringFrequencyCustom, 6, RecurringIntervalUnitMonths}

	cases := []struct {
		name     string
		existing RecurringCadence
		freq     *string
		count    *int
		unit     *string
		want     RecurringCadence
		wantErr  bool
	}{
		{"no-op preserves existing", sixMonths, nil, nil, nil, sixMonths, false},
		{"monthly to custom 6 months", monthly, strPtr("custom"), intPtr(6), strPtr("months"), sixMonths, false},
		{"monthly to custom missing interval rejected", monthly, strPtr("custom"), nil, nil, RecurringCadence{}, true},
		{"custom update count only", sixMonths, nil, intPtr(3), nil, RecurringCadence{RecurringFrequencyCustom, 3, RecurringIntervalUnitMonths}, false},
		{"custom update count to 1 canonicalizes to monthly", sixMonths, nil, intPtr(1), nil, monthly, false},
		{"custom with freq=custom preserves omitted unit", sixMonths, strPtr("custom"), intPtr(4), nil, RecurringCadence{RecurringFrequencyCustom, 4, RecurringIntervalUnitMonths}, false},
		{"custom switch to weekly ignores omitted interval", sixMonths, strPtr("weekly"), nil, nil, RecurringCadence{RecurringFrequencyWeekly, 1, RecurringIntervalUnitWeeks}, false},
		{"custom switch to weekly with mismatched count rejected", sixMonths, strPtr("weekly"), intPtr(2), nil, RecurringCadence{}, true},
		{"preset update unit only converts to custom", monthly, nil, nil, strPtr("days"), RecurringCadence{RecurringFrequencyCustom, 1, RecurringIntervalUnitDays}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolvePatchedRecurringCadence(tc.existing, tc.freq, tc.count, tc.unit)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
