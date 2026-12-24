package ledger

import (
	"math"
	"testing"
)

func TestCurrencyMinorUnitExponent(t *testing.T) {
	tests := []struct {
		currency string
		want     int
	}{
		{"USD", 2},
		{"usd", 2},
		{" EUR ", 2},
		{"GBP", 2},
		{"CAD", 2},
		{"AUD", 2},
		{"JPY", 0},
		{"KRW", 0},
		{"KWD", 3},
		{"BHD", 3},
		{"OMR", 3},
		{"", 2},
		{"ZZZ", 2},
	}
	for _, tc := range tests {
		if got := CurrencyMinorUnitExponent(tc.currency); got != tc.want {
			t.Errorf("CurrencyMinorUnitExponent(%q) = %d, want %d", tc.currency, got, tc.want)
		}
	}
}

func TestFormatMinor(t *testing.T) {
	tests := []struct {
		minor int64
		want  string
	}{
		{0, "$0.00"},
		{1, "$0.01"},
		{99, "$0.99"},
		{100, "$1.00"},
		{1000, "$10.00"},
		{123456, "$1234.56"},
		{-1, "-$0.01"},
		{-500, "-$5.00"},
		{-123456, "-$1234.56"},
		{math.MaxInt64, "$92233720368547758.07"},
		{math.MinInt64, "-$92233720368547758.08"},
	}

	for _, tc := range tests {
		got := FormatMinor(tc.minor)
		if got != tc.want {
			t.Errorf("FormatMinor(%d) = %q, want %q", tc.minor, got, tc.want)
		}
	}
}

func TestFormatSignedMinor(t *testing.T) {
	tests := []struct {
		minor int64
		want  string
	}{
		{0, "$0.00"},
		{1, "+$0.01"},
		{1000, "+$10.00"},
		{-500, "-$5.00"},
		{math.MinInt64, "-$92233720368547758.08"},
		{math.MaxInt64, "+$92233720368547758.07"},
	}

	for _, tc := range tests {
		got := FormatSignedMinor(tc.minor)
		if got != tc.want {
			t.Errorf("FormatSignedMinor(%d) = %q, want %q", tc.minor, got, tc.want)
		}
	}
}

func TestAllocateExactWeights(t *testing.T) {
	t.Run("equal 3-way tie-break by userID ascending", func(t *testing.T) {
		got, err := AllocateExactWeights(1000, map[string]int64{
			"Alex":   1,
			"Sam":    1,
			"Jordan": 1,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got["Alex"] != 334 || got["Jordan"] != 333 || got["Sam"] != 333 {
			t.Fatalf("got %v, want Alex=334, Jordan=333, Sam=333", got)
		}
	})

	t.Run("zero total returns zero for all keys", func(t *testing.T) {
		got, err := AllocateExactWeights(0, map[string]int64{"a": 3, "b": 2})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got["a"] != 0 || got["b"] != 0 || len(got) != 2 {
			t.Fatalf("got %v, want a=0, b=0", got)
		}
	})

	t.Run("zero weight user gets zero", func(t *testing.T) {
		got, err := AllocateExactWeights(100, map[string]int64{"a": 1, "b": 0, "c": 1})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got["a"] != 50 || got["b"] != 0 || got["c"] != 50 {
			t.Fatalf("got %v, want a=50, b=0, c=50", got)
		}
	})

	t.Run("overflow-scale total and weights", func(t *testing.T) {
		total := int64(math.MaxInt64)
		weights := map[string]int64{
			"a": math.MaxInt64,
			"b": math.MaxInt64,
			"c": math.MaxInt64,
		}
		got, err := AllocateExactWeights(total, weights)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// 9223372036854775807 = 3 * 3074457345618258602 + 1
		if got["a"] != 3074457345618258603 || got["b"] != 3074457345618258602 || got["c"] != 3074457345618258602 {
			t.Fatalf("unexpected overflow allocation: %v", got)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		cases := []struct {
			name    string
			total   int64
			weights map[string]int64
		}{
			{"negative total", -1, map[string]int64{"a": 1}},
			{"empty weights", 100, map[string]int64{}},
			{"empty user id", 100, map[string]int64{"": 1}},
			{"negative weight", 100, map[string]int64{"a": -1, "b": 2}},
			{"zero sum weights", 100, map[string]int64{"a": 0, "b": 0}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := AllocateExactWeights(tc.total, tc.weights); err == nil {
					t.Errorf("expected error for %s, got nil", tc.name)
				}
			})
		}
	})
}

func TestAllocateFloatWeights(t *testing.T) {
	t.Run("60/40 split exact", func(t *testing.T) {
		got, err := AllocateFloatWeights(10000, map[string]float64{"Alex": 60, "Sam": 40})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got["Alex"] != 6000 || got["Sam"] != 4000 {
			t.Fatalf("got %v, want Alex=6000, Sam=4000", got)
		}
	})

	t.Run("equal decimal tie-break avoids IEEE-754 jitter", func(t *testing.T) {
		got, err := AllocateFloatWeights(1000, map[string]float64{
			"charlie": 33.33,
			"alice":   33.33,
			"bob":     33.33,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got["alice"] != 334 || got["bob"] != 333 || got["charlie"] != 333 {
			t.Fatalf("got %v, want alice=334, bob=333, charlie=333", got)
		}
	})

	t.Run("zero total returns zero for all keys", func(t *testing.T) {
		got, err := AllocateFloatWeights(0, map[string]float64{"a": 1.5, "b": 2.5})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got["a"] != 0 || got["b"] != 0 || len(got) != 2 {
			t.Fatalf("got %v, want a=0, b=0", got)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		cases := []struct {
			name    string
			total   int64
			weights map[string]float64
		}{
			{"negative total", -1, map[string]float64{"a": 1}},
			{"empty weights", 100, map[string]float64{}},
			{"empty user id", 100, map[string]float64{"": 1}},
			{"negative weight", 100, map[string]float64{"a": -0.1, "b": 1}},
			{"zero sum weights", 100, map[string]float64{"a": 0, "b": 0}},
			{"NaN weight", 100, map[string]float64{"a": math.NaN(), "b": 1}},
			{"+Inf weight", 100, map[string]float64{"a": math.Inf(1), "b": 1}},
			{"-Inf weight", 100, map[string]float64{"a": math.Inf(-1), "b": 1}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := AllocateFloatWeights(tc.total, tc.weights); err == nil {
					t.Errorf("expected error for %s, got nil", tc.name)
				}
			})
		}
	})
}
