package ledger

import (
	"strings"
	"testing"
)

func TestParseDateRange(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		from    string
		to      string
		want    DateRange
		wantErr string
	}{
		{name: "empty", from: "", to: "", want: DateRange{}},
		{name: "whitespace only", from: "  ", to: "\t", want: DateRange{}},
		{name: "from only", from: "2026-03-01", to: "", want: DateRange{From: "2026-03-01"}},
		{name: "to only", from: "", to: "2026-03-31", want: DateRange{To: "2026-03-31"}},
		{name: "bounded with trim", from: " 2026-03-01 ", to: " 2026-03-31 ", want: DateRange{From: "2026-03-01", To: "2026-03-31"}},
		{name: "single day", from: "2026-03-15", to: "2026-03-15", want: DateRange{From: "2026-03-15", To: "2026-03-15"}},
		{name: "leap day valid", from: "2024-02-29", to: "2024-03-01", want: DateRange{From: "2024-02-29", To: "2024-03-01"}},
		{name: "non-leap feb 29 rejected", from: "2026-02-29", to: "", wantErr: "date_from"},
		{name: "impossible feb 30 rejected", from: "", to: "2026-02-30", wantErr: "date_to"},
		{name: "unpadded date rejected", from: "2026-3-1", to: "", wantErr: "date_from"},
		{name: "garbage rejected", from: "not-a-date", to: "", wantErr: "date_from"},
		{name: "inverted bounds rejected", from: "2026-03-20", to: "2026-03-10", wantErr: "date_from must not be after date_to"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseDateRange(tc.from, tc.to)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("ParseDateRange(%q, %q) expected error containing %q, got nil", tc.from, tc.to, tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ParseDateRange(%q, %q) error = %q, want substring %q", tc.from, tc.to, err.Error(), tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseDateRange(%q, %q) unexpected error: %v", tc.from, tc.to, err)
			}
			if got != tc.want {
				t.Fatalf("ParseDateRange(%q, %q) = %+v, want %+v", tc.from, tc.to, got, tc.want)
			}
		})
	}
}

func TestDateRangeMatches(t *testing.T) {
	t.Parallel()

	inactive := DateRange{}
	if inactive.IsActive() {
		t.Fatalf("empty DateRange should not be active")
	}
	if !inactive.Matches("") || !inactive.Matches("2020-01-01") {
		t.Fatalf("inactive DateRange must match all dates including empty")
	}

	bounded := DateRange{From: "2026-03-08", To: "2026-03-22"}
	if !bounded.IsActive() {
		t.Fatalf("bounded DateRange should be active")
	}

	cases := []struct {
		r    DateRange
		date string
		want bool
	}{
		{bounded, "2026-03-07", false},
		{bounded, "2026-03-08", true},
		{bounded, "2026-03-15", true},
		{bounded, "2026-03-22", true},
		{bounded, "2026-03-23", false},
		{bounded, "2026-03-15T23:59:59Z", true},
		{bounded, "2026-03-23T00:00:00Z", false},
		{bounded, "", false},
		{bounded, "   ", false},
		{DateRange{From: "2026-03-08"}, "2026-03-07", false},
		{DateRange{From: "2026-03-08"}, "2026-03-08", true},
		{DateRange{From: "2026-03-08"}, "2099-12-31", true},
		{DateRange{To: "2026-03-22"}, "2020-01-01", true},
		{DateRange{To: "2026-03-22"}, "2026-03-22", true},
		{DateRange{To: "2026-03-22"}, "2026-03-23", false},
		{DateRange{From: "2026-03-15", To: "2026-03-15"}, "2026-03-15", true},
		{DateRange{From: "2026-03-15", To: "2026-03-15"}, "2026-03-14", false},
	}

	for _, tc := range cases {
		if got := tc.r.Matches(tc.date); got != tc.want {
			t.Fatalf("%+v.Matches(%q) = %v, want %v", tc.r, tc.date, got, tc.want)
		}
	}
}
