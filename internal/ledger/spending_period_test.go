package ledger

import (
	"testing"
	"time"
)

func TestValidateQuarterAndYear(t *testing.T) {
	y, q, key, err := ValidateQuarter("2026-q4")
	if err != nil || y != 2026 || q != 4 || key != "2026-Q4" {
		t.Fatalf("ValidateQuarter unexpected: y=%d q=%d key=%q err=%v", y, q, key, err)
	}
	for _, bad := range []string{"0000-Q1", "2026-Q0", "2026-Q5", "2026-01", "abcd-Q1"} {
		if _, _, _, err := ValidateQuarter(bad); err == nil {
			t.Errorf("expected ValidateQuarter(%q) error", bad)
		}
	}
	yr, yKey, err := ValidateYear("2027")
	if err != nil || yr != 2027 || yKey != "2027" {
		t.Fatalf("ValidateYear unexpected: y=%d key=%q err=%v", yr, yKey, err)
	}
	for _, bad := range []string{"0000", "26", "202a", "10000"} {
		if _, _, err := ValidateYear(bad); err == nil {
			t.Errorf("expected ValidateYear(%q) error", bad)
		}
	}
}

func TestResolveRollingDateBoundsAndPrior(t *testing.T) {
	now := time.Date(2027, 1, 2, 15, 30, 0, 0, time.UTC)
	from, to, err := ResolveRollingDateBounds(30, "", now)
	if err != nil || from != "2026-12-04" || to != "2027-01-02" {
		t.Fatalf("30d default = (%q, %q, %v), want (2026-12-04, 2027-01-02, nil)", from, to, err)
	}
	pFrom, pTo, ok := ResolvePriorRollingDateBounds(30, from)
	if !ok || pFrom != "2026-11-04" || pTo != "2026-12-03" {
		t.Fatalf("30d prior = (%q, %q, %v), want (2026-11-04, 2026-12-03, true)", pFrom, pTo, ok)
	}

	// Leap-year 365-day window ending 2025-02-28 spans 2024-03-01..2025-02-28 (365 days, excludes 2024-02-29).
	f365, t365, err := ResolveRollingDateBounds(365, "2025-02-28", now)
	if err != nil || f365 != "2024-03-01" || t365 != "2025-02-28" {
		t.Fatalf("365d leap = (%q, %q, %v), want (2024-03-01, 2025-02-28, nil)", f365, t365, err)
	}
	// Leap-year 90-day window ending 2024-03-30 spans Jan(31)+Feb(29)+Mar(30) = 90 days.
	f90, t90, err := ResolveRollingDateBounds(90, "2024-03-30", now)
	if err != nil || f90 != "2024-01-01" || t90 != "2024-03-30" {
		t.Fatalf("90d leap = (%q, %q, %v), want (2024-01-01, 2024-03-30, nil)", f90, t90, err)
	}

	// Error cases & year-0001 guard.
	if _, _, err := ResolveRollingDateBounds(14, "2027-01-02", now); err == nil {
		t.Error("expected error for unsupported days=14")
	}
	if _, _, err := ResolveRollingDateBounds(30, "2027-02-30", now); err == nil {
		t.Error("expected error for invalid calendar date")
	}
	if _, _, err := ResolveRollingDateBounds(30, "0001-01-10", now); err == nil {
		t.Error("expected error when rolling window precedes year 0001")
	}
	if _, _, ok := ResolvePriorRollingDateBounds(30, "0001-01-10"); ok {
		t.Error("expected ok=false when prior window precedes year 0001")
	}
}

func TestFormatRollingDateRange(t *testing.T) {
	cases := []struct {
		from, to, want string
	}{
		{"2026-11-04", "2026-12-03", "Nov 4 – Dec 3, 2026"},
		{"2026-12-04", "2027-01-02", "Dec 4, 2026 – Jan 2, 2027"},
		{"2027-01-02", "2027-01-02", "Jan 2, 2027"},
	}
	for _, tc := range cases {
		if got := FormatRollingDateRange(tc.from, tc.to); got != tc.want {
			t.Errorf("FormatRollingDateRange(%q, %q) = %q, want %q", tc.from, tc.to, got, tc.want)
		}
	}
	if got := FormatShortMonthDay("2026-12-04"); got != "Dec 4" {
		t.Errorf("FormatShortMonthDay = %q, want Dec 4", got)
	}
}

func TestBuildRollingTrendRangesPartition(t *testing.T) {
	now := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		days        int
		to          string
		wantBuckets int
	}{
		{30, "2027-01-02", 6},
		{90, "2024-03-30", 6},
		{365, "2026-12-31", 12},
		{365, "2024-12-31", 12},
	} {
		from, to, err := ResolveRollingDateBounds(tc.days, tc.to, now)
		if err != nil {
			t.Fatalf("days=%d to=%s err=%v", tc.days, tc.to, err)
		}
		ranges := BuildRollingTrendRanges(from, to, tc.days)
		if len(ranges) != tc.wantBuckets {
			t.Fatalf("days=%d to=%s got %d buckets, want %d", tc.days, tc.to, len(ranges), tc.wantBuckets)
		}
		if ranges[0].FromDate != from || ranges[len(ranges)-1].ToDate != to {
			t.Fatalf("days=%d bounds mismatch: got [%s..%s], want [%s..%s]",
				tc.days, ranges[0].FromDate, ranges[len(ranges)-1].ToDate, from, to)
		}
		totalDays := 0
		for i, r := range ranges {
			rs, _, err := ParseISOPlainDate(r.FromDate)
			if err != nil {
				t.Fatalf("invalid bucket start %q: %v", r.FromDate, err)
			}
			re, _, err := ParseISOPlainDate(r.ToDate)
			if err != nil {
				t.Fatalf("invalid bucket end %q: %v", r.ToDate, err)
			}
			span := int(re.Sub(rs).Hours()/24) + 1
			if span <= 0 {
				t.Fatalf("non-positive span for bucket %+v", r)
			}
			totalDays += span
			if i > 0 {
				prevEnd, _, _ := ParseISOPlainDate(ranges[i-1].ToDate)
				wantStart := prevEnd.AddDate(0, 0, 1).Format("2006-01-02")
				if r.FromDate != wantStart {
					t.Fatalf("gap/overlap at bucket %d: prevEnd=%s curStart=%s want=%s",
						i, ranges[i-1].ToDate, r.FromDate, wantStart)
				}
			}
		}
		if totalDays != tc.days {
			t.Fatalf("days=%d total bucket days=%d", tc.days, totalDays)
		}
	}
	if got := BuildRollingTrendRanges("2026-12-01", "2026-12-30", 14); got != nil {
		t.Fatalf("expected nil for invalid days=14, got %+v", got)
	}
	if got := BuildRollingTrendRanges("2026-12-01", "2026-12-29", 30); got != nil {
		t.Fatalf("expected nil for mismatched end date, got %+v", got)
	}
}

func TestBuildRollingTrendRangesUnique365Labels(t *testing.T) {
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for offset := 0; offset < 365; offset++ {
		s := start.AddDate(0, 0, offset)
		e := s.AddDate(0, 0, 364)
		ranges := BuildRollingTrendRanges(s.Format("2006-01-02"), e.Format("2006-01-02"), 365)
		if len(ranges) != 12 {
			t.Fatalf("start=%s got %d buckets, want 12", s.Format("2006-01-02"), len(ranges))
		}
		seen := make(map[string]bool, 12)
		for _, r := range ranges {
			if r.Label == "" {
				t.Fatalf("start=%s empty label in bucket %+v", s.Format("2006-01-02"), r)
			}
			if seen[r.Label] {
				t.Fatalf("start=%s duplicate label %q in %+v", s.Format("2006-01-02"), r.Label, ranges)
			}
			seen[r.Label] = true
		}
	}
}
