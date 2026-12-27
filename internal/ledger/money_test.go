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

func TestValidateSupportedCurrency(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"USD", "USD"},
		{"usd", "USD"},
		{" jpy ", "JPY"},
		{"JPY", "JPY"},
	}
	for _, tc := range valid {
		got, err := ValidateSupportedCurrency(tc.in)
		if err != nil {
			t.Errorf("ValidateSupportedCurrency(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("ValidateSupportedCurrency(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{"", " ", "EUR", "GBP", "KRW", "US", "USDD", "123"}
	for _, in := range invalid {
		if got, err := ValidateSupportedCurrency(in); err == nil {
			t.Errorf("ValidateSupportedCurrency(%q) = %q, want error", in, got)
		}
	}
}

func TestValidatePositiveDecimalRate(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"1", "1"},
		{" 154.25 ", "154.25"},
		{"0.006483", "0.006483"},
		{".0065", ".0065"},
		{"100.0000000000001", "100.0000000000001"},
	}
	for _, tc := range valid {
		got, err := ValidatePositiveDecimalRate(tc.in)
		if err != nil {
			t.Errorf("ValidatePositiveDecimalRate(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("ValidatePositiveDecimalRate(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"0",
		"0.0",
		"-1",
		"-0.0065",
		"+1.5",
		"1/2",
		"1e-2",
		"1E3",
		"1.",
		"NaN",
		"Inf",
		"+Inf",
		"1,000.5",
		"1.2.3",
		"abc",
		"0." + "123456789012345678901234567890123456789012345678901234567890123",
	}
	for _, in := range invalid {
		if got, err := ValidatePositiveDecimalRate(in); err == nil {
			t.Errorf("ValidatePositiveDecimalRate(%q) = %q, want error", in, got)
		}
	}

	rate64 := "0." + "12345678901234567890123456789012345678901234567890123456789012"
	if len(rate64) != 64 {
		t.Fatalf("expected rate64 length 64, got %d", len(rate64))
	}
	if got, err := ValidatePositiveDecimalRate(rate64); err != nil || got != rate64 {
		t.Errorf("ValidatePositiveDecimalRate(len=64) = (%q, %v), want (%q, nil)", got, err, rate64)
	}
	rate65 := rate64 + "3"
	if _, err := ValidatePositiveDecimalRate(rate65); err == nil {
		t.Errorf("ValidatePositiveDecimalRate(len=65) = nil error, want error")
	}
}

func TestFormatMinorCurrency(t *testing.T) {
	tests := []struct {
		minor      int64
		currency   string
		want       string
		wantSigned string
	}{
		{0, "USD", "$0.00", "$0.00"},
		{1000, "USD", "$10.00", "+$10.00"},
		{-500, "USD", "-$5.00", "-$5.00"},
		{123456, "usd", "$1234.56", "+$1234.56"},
		{0, "JPY", "¥0", "¥0"},
		{5, "JPY", "¥5", "+¥5"},
		{999, "JPY", "¥999", "+¥999"},
		{1000, "JPY", "¥1,000", "+¥1,000"},
		{5000, " jpy ", "¥5,000", "+¥5,000"},
		{-5000, "JPY", "-¥5,000", "-¥5,000"},
		{123456789, "JPY", "¥123,456,789", "+¥123,456,789"},
		{math.MaxInt64, "JPY", "¥9,223,372,036,854,775,807", "+¥9,223,372,036,854,775,807"},
		{math.MinInt64, "JPY", "-¥9,223,372,036,854,775,808", "-¥9,223,372,036,854,775,808"},
		{1000, "", "$10.00", "+$10.00"},
	}

	for _, tc := range tests {
		if got := FormatMinorCurrency(tc.minor, tc.currency); got != tc.want {
			t.Errorf("FormatMinorCurrency(%d, %q) = %q, want %q", tc.minor, tc.currency, got, tc.want)
		}
		if got := FormatSignedMinorCurrency(tc.minor, tc.currency); got != tc.wantSigned {
			t.Errorf("FormatSignedMinorCurrency(%d, %q) = %q, want %q", tc.minor, tc.currency, got, tc.wantSigned)
		}
	}
}

func TestFormatMinorCurrencyGrouped(t *testing.T) {
	tests := []struct {
		minor    int64
		currency string
		want     string
	}{
		{0, "USD", "$0.00"},
		{2500, "USD", "$25.00"},
		{123456, "USD", "$1,234.56"},
		{-123456, "USD", "-$1,234.56"},
		{123456789, "usd", "$1,234,567.89"},
		{math.MaxInt64, "USD", "$92,233,720,368,547,758.07"},
		{math.MinInt64, "USD", "-$92,233,720,368,547,758.08"},
		{0, "JPY", "¥0"},
		{5000, "JPY", "¥5,000"},
		{-5000, "JPY", "-¥5,000"},
		{100000, "", "$1,000.00"},
	}

	for _, tc := range tests {
		if got := FormatMinorCurrencyGrouped(tc.minor, tc.currency); got != tc.want {
			t.Errorf("FormatMinorCurrencyGrouped(%d, %q) = %q, want %q", tc.minor, tc.currency, got, tc.want)
		}
	}
}

func TestConvertMinorWithRate(t *testing.T) {
	tests := []struct {
		name     string
		srcMinor int64
		srcCur   string
		dstCur   string
		rate     string
		want     int64
	}{
		{"JPY to USD exact", 5000, "JPY", "USD", "0.0065", 3250},
		{"JPY to USD half-up exact tie", 1, "JPY", "USD", "0.005", 1},
		{"JPY to USD just below half rounds down", 1, "JPY", "USD", "0.00499999999", 0},
		{"JPY to USD high precision avoids float drift", 1000, "JPY", "USD", "0.00665", 665},
		{"JPY to USD lowercase trimmed", 2000, " jpy ", " usd ", " 0.007 ", 1400},
		{"USD to JPY exact", 1000, "USD", "JPY", "150", 1500},
		{"USD to JPY half-up tie", 1000, "USD", "JPY", "154.25", 1543},
		{"USD to JPY half-up below", 1000, "USD", "JPY", "154.24999", 1542},
		{"USD to JPY tiny rounds to 0", 1, "USD", "JPY", "49.99", 0},
		{"USD to JPY tiny rounds to 1", 1, "USD", "JPY", "50", 1},
		{"same currency USD empty rate", 1234, "USD", "USD", "", 1234},
		{"same currency USD unit rate", 1234, "USD", "USD", "1", 1234},
		{"same currency JPY unit decimal", 5000, "JPY", "JPY", "1.000", 5000},
		{"zero amount cross currency", 0, "JPY", "USD", "0.0065", 0},
		{"large JPY to USD exact", 100000000, "JPY", "USD", "0.00654321", 65432100},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ConvertMinorWithRate(tc.srcMinor, tc.srcCur, tc.dstCur, tc.rate)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("ConvertMinorWithRate(%d, %q, %q, %q) = %d, want %d",
					tc.srcMinor, tc.srcCur, tc.dstCur, tc.rate, got, tc.want)
			}
		})
	}

	errCases := []struct {
		name     string
		srcMinor int64
		srcCur   string
		dstCur   string
		rate     string
	}{
		{"negative amount", -1, "JPY", "USD", "0.0065"},
		{"negative same-currency amount", -1, "USD", "USD", "1"},
		{"unsupported source currency", 100, "EUR", "USD", "1.1"},
		{"unsupported dest currency", 100, "USD", "EUR", "0.9"},
		{"empty cross-currency rate", 100, "JPY", "USD", ""},
		{"zero rate", 100, "JPY", "USD", "0"},
		{"negative rate", 100, "JPY", "USD", "-0.0065"},
		{"fraction rate rejected", 100, "JPY", "USD", "1/150"},
		{"scientific notation rejected", 100, "JPY", "USD", "6.5e-3"},
		{"non-unit same currency rate", 100, "USD", "USD", "1.5"},
		{"invalid same currency rate", 100, "USD", "USD", "abc"},
		{"overflow int64", math.MaxInt64, "JPY", "USD", "1"},
		{"half-up rounding overflow past MaxInt64", math.MaxInt64, "USD", "JPY", "100.000000000000000006"},
	}

	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ConvertMinorWithRate(tc.srcMinor, tc.srcCur, tc.dstCur, tc.rate); err == nil {
				t.Fatalf("expected error, got %d", got)
			}
		})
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

func TestAllocateSignedExactWeights(t *testing.T) {
	t.Run("positive delegates identically", func(t *testing.T) {
		got, err := AllocateSignedExactWeights(100, map[string]int64{"a": 1, "b": 1, "c": 1})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got["a"] != 34 || got["b"] != 33 || got["c"] != 33 {
			t.Fatalf("got %v, want a=34 b=33 c=33", got)
		}
	})

	t.Run("negative symmetric rounding", func(t *testing.T) {
		got, err := AllocateSignedExactWeights(-100, map[string]int64{"a": 1, "b": 1, "c": 1})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got["a"] != -34 || got["b"] != -33 || got["c"] != -33 {
			t.Fatalf("got %v, want a=-34 b=-33 c=-33", got)
		}
	})

	t.Run("zero returns zeros", func(t *testing.T) {
		got, err := AllocateSignedExactWeights(0, map[string]int64{"a": 2, "b": 1})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got["a"] != 0 || got["b"] != 0 {
			t.Fatalf("got %v, want zeros", got)
		}
	})

	t.Run("MinInt64 overflows safely", func(t *testing.T) {
		if _, err := AllocateSignedExactWeights(math.MinInt64, map[string]int64{"a": 1}); err == nil {
			t.Fatal("expected overflow error for math.MinInt64")
		}
	})
}
