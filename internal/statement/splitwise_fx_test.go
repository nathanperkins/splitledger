package statement

import (
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

func TestParseAmountMinorForCurrency(t *testing.T) {
	jpyCases := []struct {
		raw  string
		want int64
	}{
		{"1500", 1500},
		{"1500.0", 1500},
		{"1500.00", 1500},
		{"¥1,500", 1500},
		{"￥1,500", 1500},
		{"JPY 12000", 12000},
		{"12000 JPY", 12000},
		{"-500", -500},
		{"(¥2,000)", -2000},
		{"(￥2,000)", -2000},
		{"0.00", 0},
	}
	for _, tc := range jpyCases {
		got, _, ok, err := parseAmountMinorForCurrency(tc.raw, "JPY")
		if err != nil || !ok || got != tc.want {
			t.Errorf("parseAmountMinorForCurrency(%q, JPY) = (%d, %v, %v), want (%d, true, nil)", tc.raw, got, ok, err, tc.want)
		}
	}

	jpyReject := []string{"1500.5", "1500.50", "1500.01", "826.98", "$1500", "EUR 100", "100 USD", "-(-500)", "-1500-", "+1500-"}
	for _, raw := range jpyReject {
		if got, _, ok, err := parseAmountMinorForCurrency(raw, "JPY"); err == nil {
			t.Errorf("parseAmountMinorForCurrency(%q, JPY) = (%d, %v, nil), want error", raw, got, ok)
		}
	}

	usdReject := []string{"¥1500", "￥1500", "-1500-", "+15.00-"}
	for _, raw := range usdReject {
		if got, _, ok, err := parseAmountMinorForCurrency(raw, "USD"); err == nil {
			t.Errorf("parseAmountMinorForCurrency(%q, USD) = (%d, %v, nil), want error", raw, got, ok)
		}
	}

	got, _, ok, err := parseAmountMinorForCurrency("15.00", "USD")
	if err != nil || !ok || got != 1500 {
		t.Fatalf("parseAmountMinorForCurrency(15.00, USD) = (%d, %v, %v), want (1500, true, nil)", got, ok, err)
	}
}

func TestSplitwiseJSONInspectAndParseJPY(t *testing.T) {
	raw := []byte(`{
		"user": { "id": 1, "first_name": "Alex", "email": "alex@example.com" },
		"groups": [
			{
				"id": 77,
				"name": "Tokyo Trip",
				"members": [
					{ "id": 1, "first_name": "Alex", "email": "alex@example.com" },
					{ "id": 2, "first_name": "Sam", "email": "sam@example.com" },
					{ "id": 3, "first_name": "Jordan", "email": "jordan@example.com" }
				]
			}
		],
		"expenses": [
			{
				"id": 100,
				"group_id": 77,
				"description": "Pre-cutoff train",
				"cost": "1000.00",
				"currency_code": "JPY",
				"date": "2026-11-01T12:00:00Z",
				"payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "1000.00", "owed_share": "500.00" },
					{ "user_id": 2, "paid_share": "0.00", "owed_share": "500.00" }
				]
			},
			{
				"id": 101,
				"group_id": 77,
				"description": "Ramen",
				"cost": "1000.00",
				"currency_code": "JPY",
				"date": "2026-12-02T12:00:00Z",
				"payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "1000.00", "owed_share": "334.00" },
					{ "user_id": 2, "paid_share": "0.00", "owed_share": "333.00" },
					{ "user_id": 3, "paid_share": "0.00", "owed_share": "333.00" }
				]
			},
			{
				"id": 102,
				"group_id": 77,
				"description": "Tiny candy",
				"cost": "1.00",
				"currency_code": "JPY",
				"date": "2026-12-03T12:00:00Z",
				"payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "1.00", "owed_share": "1.00" }
				]
			},
			{
				"id": 103,
				"group_id": 77,
				"description": "Payment",
				"cost": "500.00",
				"currency_code": "JPY",
				"date": "2026-12-04T12:00:00Z",
				"payment": true,
				"repayments": [
					{ "from": 1, "to": 2, "amount": "500.00" }
				],
				"users": [
					{ "user_id": 1, "paid_share": "0.00", "owed_share": "500.00" },
					{ "user_id": 2, "paid_share": "500.00", "owed_share": "0.00" }
				]
			},
			{
				"id": 104,
				"group_id": 77,
				"description": "Coffee USD",
				"cost": "4.50",
				"currency_code": "USD",
				"date": "2026-12-05T12:00:00Z",
				"payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "4.50", "owed_share": "2.25" },
					{ "user_id": 2, "paid_share": "0.00", "owed_share": "2.25" }
				]
			},
			{
				"id": 105,
				"group_id": 77,
				"description": "Euro snack",
				"cost": "10.00",
				"currency_code": "EUR",
				"date": "2026-12-06T12:00:00Z",
				"payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "10.00", "owed_share": "10.00" }
				]
			}
		]
	}`)

	inspected, err := InspectSplitwiseJSON(raw)
	if err != nil {
		t.Fatalf("InspectSplitwiseJSON: %v", err)
	}
	if len(inspected.Groups) != 1 {
		t.Fatalf("groups len = %d, want 1", len(inspected.Groups))
	}
	g := inspected.Groups[0]
	if g.ExpenseCount != 4 || g.SettlementCount != 1 || g.SkippedNonUSDCount != 1 {
		t.Fatalf("unexpected group counts: %+v", g)
	}
	if g.CurrencyCounts["JPY"] != 4 || g.CurrencyCounts["USD"] != 1 {
		t.Fatalf("unexpected currency_counts: %+v", g.CurrencyCounts)
	}

	resolver := func(base, quote, date string) (string, string, string, error) {
		if base == "JPY" && quote == "USD" {
			return "0.004", date, "frankfurter_v2", nil
		}
		return "", "", "", fmt.Errorf("unexpected pair %s/%s", base, quote)
	}

	res, err := ParseSplitwiseJSON(raw, SplitwiseParseOptions{
		SplitwiseGroupID:      77,
		DateFrom:              "2026-12-01",
		IncludeSettlements:    true,
		IncludeOpeningBalance: true,
		MemberMap: map[int64]string{
			1: "u_alex",
			2: "u_sam",
			3: "u_jordan",
		},
		TargetCurrency: "USD",
		FXResolver:     resolver,
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON: %v", err)
	}

	if res.Skipped.NonUSD != 1 || res.Skipped.NonPositive != 1 {
		t.Fatalf("unexpected skip stats: %+v", res.Skipped)
	}
	if res.PreCutoffBalances["u_alex"] != 200 || res.PreCutoffBalances["u_sam"] != -200 {
		t.Fatalf("preCutoffBalances = %+v, want alex=+200 sam=-200", res.PreCutoffBalances)
	}

	var ramen, payment, coffee *ParsedRow
	for i := range res.Rows {
		r := &res.Rows[i]
		switch r.Description {
		case "Ramen":
			ramen = r
		case "Payment":
			payment = r
		case "Coffee USD":
			coffee = r
		}
	}
	if ramen == nil || ramen.AmountMinor != 400 || ramen.Currency != "USD" {
		t.Fatalf("ramen = %+v, want 400 USD cents", ramen)
	}
	if ramen.OriginalAmountMinor == nil || *ramen.OriginalAmountMinor != 1000 || ramen.OriginalCurrency != "JPY" || ramen.FXRate != "0.004" || ramen.FXSource != "frankfurter_v2" {
		t.Fatalf("ramen FX metadata wrong: %+v", ramen)
	}
	var sumExact int64
	for _, v := range ramen.ExactMinor {
		sumExact += v
	}
	if sumExact != ramen.AmountMinor {
		t.Fatalf("ramen exact splits %+v sum to %d, want %d", ramen.ExactMinor, sumExact, ramen.AmountMinor)
	}

	if payment == nil || payment.AmountMinor != 200 || payment.OriginalAmountMinor == nil || *payment.OriginalAmountMinor != 500 || payment.OriginalCurrency != "JPY" {
		t.Fatalf("payment = %+v, want 200 USD cents from 500 JPY", payment)
	}
	if coffee == nil || coffee.AmountMinor != 450 || coffee.OriginalAmountMinor != nil || coffee.FXSource != "" {
		t.Fatalf("coffee = %+v, want 450 USD cents with empty FX metadata", coffee)
	}

	joined := strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, "¥1") || !strings.Contains(joined, "USD and JPY") {
		t.Fatalf("expected JPY and unsupported-currency warnings, got:\n%s", joined)
	}

	// Re-parse JPY rows into a JPY target group: no conversion, "1000.00" -> 1000 yen.
	jpyRes, err := ParseSplitwiseJSON(raw, SplitwiseParseOptions{
		SplitwiseGroupID:   77,
		DateFrom:           "2026-12-01",
		IncludeSettlements: true,
		MemberMap: map[int64]string{
			1: "u_alex",
			2: "u_sam",
			3: "u_jordan",
		},
		TargetCurrency: "JPY",
		FXResolver: func(base, quote, date string) (string, string, string, error) {
			if base == "USD" && quote == "JPY" {
				return "150", date, "frankfurter_v2", nil
			}
			return "", "", "", fmt.Errorf("unexpected pair %s/%s", base, quote)
		},
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON into JPY group: %v", err)
	}
	var foundRamenJPY, foundCoffeeJPY bool
	for _, r := range jpyRes.Rows {
		if r.Description == "Ramen" {
			foundRamenJPY = true
			if r.AmountMinor != 1000 || r.Currency != "JPY" || r.OriginalAmountMinor != nil || r.FXSource != "" {
				t.Fatalf("JPY ramen into JPY group = %+v, want 1000 JPY with empty FX metadata", r)
			}
			var sum int64
			for _, v := range r.ExactMinor {
				sum += v
			}
			if sum != r.AmountMinor {
				t.Fatalf("JPY ramen exact splits sum=%d want %d", sum, r.AmountMinor)
			}
		}
		if r.Description == "Coffee USD" {
			foundCoffeeJPY = true
			if r.AmountMinor != 675 || r.Currency != "JPY" || r.OriginalAmountMinor == nil || *r.OriginalAmountMinor != 450 || r.OriginalCurrency != "USD" {
				t.Fatalf("USD coffee into JPY group = %+v, want 675 JPY from 450 USD cents", r)
			}
			var sum int64
			for _, v := range r.ExactMinor {
				sum += v
			}
			if sum != r.AmountMinor {
				t.Fatalf("JPY coffee exact splits sum=%d want %d", sum, r.AmountMinor)
			}
		}
	}
	if !foundRamenJPY || !foundCoffeeJPY {
		t.Fatalf("missing expected rows in jpyRes: ramen=%v coffee=%v", foundRamenJPY, foundCoffeeJPY)
	}

	// Converted overflow above MaxLedgerAmountMinor must fail cleanly.
	if _, err := ParseSplitwiseJSON(raw, SplitwiseParseOptions{
		SplitwiseGroupID: 77,
		DateFrom:         "2026-12-01",
		MemberMap: map[int64]string{
			1: "u_alex",
			2: "u_sam",
			3: "u_jordan",
		},
		TargetCurrency: "JPY",
		FXResolver: func(base, quote, date string) (string, string, string, error) {
			return "1000000000000000000", date, "frankfurter_v2", nil
		},
	}); err == nil || !strings.Contains(err.Error(), "exceeds maximum ledger limit") {
		t.Fatalf("expected overflow error, got: %v", err)
	}
}

func TestParseSWAmountMinorForCurrency(t *testing.T) {
	jpyCases := []struct {
		raw             string
		want            int64
		wantRoundedFrom string
	}{
		{"1500", 1500, ""},
		{"1500.0", 1500, ""},
		{"1500.00", 1500, ""},
		{"826.98", 827, "826.98"},
		{"295.35", 295, "295.35"},
		{"889.81", 890, "889.81"},
		{"22647.98", 22648, "22647.98"},
		{"101156.42", 101156, "101156.42"},
		{"8.22", 8, "8.22"},
		{"4.41", 4, "4.41"},
		{"100.5", 101, "100.5"},
		{"100.50", 101, "100.5"},
		{"100.49", 100, "100.49"},
		{"0.4", 0, "0.4"},
		{"-100.5", -101, "-100.5"},
		{"-0.4", 0, "-0.4"},
		{"¥1,500.50", 1501, "1500.5"},
		{"(¥100.50)", -101, "-100.5"},
	}
	for _, tc := range jpyCases {
		got, _, ok, roundedFrom, err := parseSWAmountMinorForCurrency(tc.raw, "JPY")
		if err != nil || !ok || got != tc.want || roundedFrom != tc.wantRoundedFrom {
			t.Errorf("parseSWAmountMinorForCurrency(%q, JPY) = (%d, %v, %q, %v), want (%d, true, %q, nil)",
				tc.raw, got, ok, roundedFrom, err, tc.want, tc.wantRoundedFrom)
		}
	}

	overflowRaw := fmt.Sprintf("%d.5", ledger.MaxLedgerAmountMinor)
	jpyReject := []string{
		"abc",
		"$100",
		"$100.50",
		"100 USD",
		"EUR 100.25",
		"-(-100.5)",
		"-100.5-",
		"+100.5-",
		".",
		"1.2.3",
		"1." + strings.Repeat("9", 35),
		"1." + strings.Repeat("0", 130),
		overflowRaw,
	}
	for _, raw := range jpyReject {
		if got, _, ok, rf, err := parseSWAmountMinorForCurrency(raw, "JPY"); err == nil {
			t.Errorf("parseSWAmountMinorForCurrency(%q, JPY) = (%d, %v, %q, nil), want error", raw, got, ok, rf)
		}
	}

	// USD delegates strictly to parseSWExactMinorForCurrency.
	got, _, ok, rf, err := parseSWAmountMinorForCurrency("15.00", "USD")
	if err != nil || !ok || got != 1500 || rf != "" {
		t.Fatalf("parseSWAmountMinorForCurrency(15.00, USD) = (%d, %v, %q, %v), want (1500, true, \"\", nil)", got, ok, rf, err)
	}
	if _, _, _, _, err := parseSWAmountMinorForCurrency("¥1500", "USD"); err == nil {
		t.Fatal("parseSWAmountMinorForCurrency(¥1500, USD) expected error")
	}
}

func TestSplitwiseJSONFractionalJPY(t *testing.T) {
	raw := []byte(`{
		"user": { "id": 1, "first_name": "Alex" },
		"groups": [
			{
				"id": 99,
				"name": "Japan Trip",
				"members": [
					{ "id": 1, "first_name": "Alex" },
					{ "id": 2, "first_name": "Sam" },
					{ "id": 3, "first_name": "Jordan" },
					{ "id": 4, "first_name": "Casey" }
				]
			}
		],
		"expenses": [
			{
				"id": 1,
				"group_id": 99,
				"description": "Izakaya",
				"cost": "1540.0",
				"currency_code": "JPY",
				"date": "2026-08-15T12:00:00Z",
				"payment": false,
				"repayments": [{ "from": 2, "to": 1, "amount": "826.98" }]
			},
			{
				"id": 2,
				"group_id": 99,
				"description": "Coffee",
				"cost": "550.0",
				"currency_code": "JPY",
				"date": "2026-08-16T12:00:00Z",
				"payment": false,
				"repayments": [{ "from": 2, "to": 1, "amount": "295.35" }]
			},
			{
				"id": 3,
				"group_id": 99,
				"description": "Lunch",
				"cost": "1657.0",
				"currency_code": "JPY",
				"date": "2026-08-17T12:00:00Z",
				"payment": false,
				"repayments": [{ "from": 2, "to": 1, "amount": "889.81" }]
			},
			{
				"id": 4,
				"group_id": 99,
				"description": "Hotel",
				"cost": "42175.0",
				"currency_code": "JPY",
				"date": "2026-08-18T12:00:00Z",
				"payment": false,
				"repayments": [{ "from": 2, "to": 1, "amount": "22647.98" }]
			},
			{
				"id": 5,
				"group_id": 99,
				"description": "Amazon(usbc2lightening)",
				"cost": "8.22",
				"currency_code": "JPY",
				"date": "2026-08-19T12:00:00Z",
				"payment": false,
				"repayments": [{ "from": 2, "to": 1, "amount": "4.41" }]
			},
			{
				"id": 6,
				"group_id": 99,
				"description": "Payment",
				"cost": "101156.42",
				"currency_code": "JPY",
				"date": "2026-08-20T12:00:00Z",
				"payment": true,
				"repayments": [{ "from": 2, "to": 1, "amount": "101156.42" }]
			},
			{
				"id": 7,
				"group_id": 99,
				"description": "Sub-yen",
				"cost": "0.4",
				"currency_code": "JPY",
				"date": "2026-08-21T12:00:00Z",
				"payment": false,
				"repayments": [{ "from": 2, "to": 1, "amount": "0.2" }]
			},
			{
				"id": 8,
				"group_id": 99,
				"description": "Rebalance 2-rep",
				"cost": "100.4",
				"currency_code": "JPY",
				"date": "2026-08-22T12:00:00Z",
				"payment": false,
				"repayments": [
					{ "from": 2, "to": 1, "amount": "50.5" },
					{ "from": 3, "to": 1, "amount": "49.5" }
				]
			},
			{
				"id": 9,
				"group_id": 99,
				"description": "Rebalance 3-rep",
				"cost": "100.0",
				"currency_code": "JPY",
				"date": "2026-08-23T12:00:00Z",
				"payment": false,
				"repayments": [
					{ "from": 2, "to": 1, "amount": "33.5" },
					{ "from": 3, "to": 1, "amount": "33.5" },
					{ "from": 4, "to": 1, "amount": "33.0" }
				]
			},
			{
				"id": 10,
				"group_id": 99,
				"description": "Genuine exceed",
				"cost": "100",
				"currency_code": "JPY",
				"date": "2026-08-24T12:00:00Z",
				"payment": false,
				"repayments": [
					{ "from": 2, "to": 1, "amount": "50.5" },
					{ "from": 3, "to": 1, "amount": "50.5" }
				]
			},
			{
				"id": 11,
				"group_id": 99,
				"description": "Users rounded",
				"cost": "100.0",
				"currency_code": "JPY",
				"date": "2026-08-25T12:00:00Z",
				"payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "100.0", "owed_share": "33.5" },
					{ "user_id": 2, "paid_share": "0.0", "owed_share": "33.5" },
					{ "user_id": 3, "paid_share": "0.0", "owed_share": "33.0" }
				]
			},
			{
				"id": 12,
				"group_id": 99,
				"description": "Bad text rep",
				"cost": "500",
				"currency_code": "JPY",
				"date": "2026-08-26T12:00:00Z",
				"payment": false,
				"repayments": [{ "from": 2, "to": 1, "amount": "abc" }]
			},
			{
				"id": 13,
				"group_id": 99,
				"description": "Bad USD marker rep",
				"cost": "500",
				"currency_code": "JPY",
				"date": "2026-08-27T12:00:00Z",
				"payment": false,
				"repayments": [{ "from": 2, "to": 1, "amount": "$100" }]
			},
			{
				"id": 14,
				"group_id": 99,
				"description": "Bad zero rep",
				"cost": "500",
				"currency_code": "JPY",
				"date": "2026-08-28T12:00:00Z",
				"payment": false,
				"repayments": [{ "from": 2, "to": 1, "amount": "0.00" }]
			},
			{
				"id": 15,
				"group_id": 99,
				"description": "Bad self rep",
				"cost": "500",
				"currency_code": "JPY",
				"date": "2026-08-29T12:00:00Z",
				"payment": false,
				"repayments": [{ "from": 1, "to": 1, "amount": "100" }]
			},
			{
				"id": 16,
				"group_id": 99,
				"description": "Rebalance 101",
				"cost": "101.0",
				"currency_code": "JPY",
				"date": "2026-08-30T12:00:00Z",
				"payment": false,
				"repayments": [
					{ "from": 2, "to": 1, "amount": "33.67" },
					{ "from": 3, "to": 1, "amount": "33.67" },
					{ "from": 4, "to": 1, "amount": "33.66" }
				]
			},
			{
				"id": 17,
				"group_id": 99,
				"description": "Users rounded down",
				"cost": "100.0",
				"currency_code": "JPY",
				"date": "2026-08-31T12:00:00Z",
				"payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "100.0", "owed_share": "33.34" },
					{ "user_id": 2, "paid_share": "0.0", "owed_share": "33.33" },
					{ "user_id": 3, "paid_share": "0.0", "owed_share": "33.33" }
				]
			},
			{
				"id": 18,
				"group_id": 99,
				"description": "Users sub-yen total",
				"cost": "1.0",
				"currency_code": "JPY",
				"date": "2026-09-01T12:00:00Z",
				"payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "1.0", "owed_share": "0.4" },
					{ "user_id": 2, "paid_share": "0.0", "owed_share": "0.4" },
					{ "user_id": 3, "paid_share": "0.0", "owed_share": "0.2" }
				]
			},
			{
				"id": 19,
				"group_id": 99,
				"description": "Sub-yen rep absorbed",
				"cost": "1",
				"currency_code": "JPY",
				"date": "2026-09-02T12:00:00Z",
				"payment": false,
				"repayments": [{ "from": 2, "to": 1, "amount": "0.4" }]
			},
			{
				"id": 20,
				"group_id": 99,
				"description": "Rep-only fractional payment",
				"cost": "1000.00",
				"currency_code": "JPY",
				"date": "2026-09-03T12:00:00Z",
				"payment": true,
				"repayments": [{ "from": 2, "to": 1, "amount": "1000.42" }]
			},
			{
				"id": 21,
				"group_id": 99,
				"description": "Masked unrounded exceed",
				"cost": "100",
				"currency_code": "JPY",
				"date": "2026-09-04T12:00:00Z",
				"payment": false,
				"repayments": [
					{ "from": 2, "to": 1, "amount": "50.4" },
					{ "from": 3, "to": 1, "amount": "50.4" }
				]
			},
			{
				"id": 22,
				"group_id": 99,
				"description": "Sub-yen second payer",
				"cost": "100",
				"currency_code": "JPY",
				"date": "2026-09-05T12:00:00Z",
				"payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "99.6", "owed_share": "50" },
					{ "user_id": 2, "paid_share": "0.4", "owed_share": "50" }
				]
			},
			{
				"id": 23,
				"group_id": 99,
				"description": "Bad missing rep",
				"cost": "500",
				"currency_code": "JPY",
				"date": "2026-09-06T12:00:00Z",
				"payment": false,
				"repayments": [{ "from": 2, "to": 1, "amount": "" }]
			}
		]
	}`)

	memberMap := map[int64]string{
		1: "u_alex",
		2: "u_sam",
		3: "u_jordan",
		4: "u_casey",
	}

	res, err := ParseSplitwiseJSON(raw, SplitwiseParseOptions{
		SplitwiseGroupID:   99,
		IncludeSettlements: true,
		MemberMap:          memberMap,
		TargetCurrency:     "JPY",
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON(JPY): %v", err)
	}

	byDesc := make(map[string]ParsedRow, len(res.Rows))
	for _, r := range res.Rows {
		byDesc[r.Description] = r
		if !r.IsSettlement {
			var sum int64
			for _, v := range r.ExactMinor {
				sum += v
			}
			if sum != r.AmountMinor {
				t.Errorf("%q exact splits %+v sum to %d, want %d", r.Description, r.ExactMinor, sum, r.AmountMinor)
			}
		}
	}

	wantSplits := []struct {
		desc  string
		total int64
		exact map[string]int64
	}{
		{"Izakaya", 1540, map[string]int64{"u_sam": 827, "u_alex": 713}},
		{"Coffee", 550, map[string]int64{"u_sam": 295, "u_alex": 255}},
		{"Lunch", 1657, map[string]int64{"u_sam": 890, "u_alex": 767}},
		{"Hotel", 42175, map[string]int64{"u_sam": 22648, "u_alex": 19527}},
		{"Amazon(usbc2lightening)", 8, map[string]int64{"u_sam": 4, "u_alex": 4}},
		{"Rebalance 2-rep", 100, map[string]int64{"u_sam": 50, "u_jordan": 50}},
		{"Rebalance 3-rep", 100, map[string]int64{"u_sam": 33, "u_jordan": 34, "u_casey": 33}},
		{"Users rounded", 100, map[string]int64{"u_alex": 33, "u_jordan": 33, "u_sam": 34}},
		{"Rebalance 101", 101, map[string]int64{"u_sam": 34, "u_jordan": 34, "u_casey": 33}},
		{"Users rounded down", 100, map[string]int64{"u_alex": 34, "u_sam": 33, "u_jordan": 33}},
		{"Users sub-yen total", 1, map[string]int64{"u_alex": 1}},
		{"Sub-yen rep absorbed", 1, map[string]int64{"u_alex": 1}},
	}
	for _, tc := range wantSplits {
		r, ok := byDesc[tc.desc]
		if !ok {
			t.Errorf("missing expected row %q (warnings: %v)", tc.desc, res.Warnings)
			continue
		}
		if r.AmountMinor != tc.total {
			t.Errorf("%q AmountMinor = %d, want %d", tc.desc, r.AmountMinor, tc.total)
		}
		if len(r.ExactMinor) != len(tc.exact) {
			t.Errorf("%q ExactMinor = %+v, want %+v", tc.desc, r.ExactMinor, tc.exact)
			continue
		}
		for uid, wantAmt := range tc.exact {
			if r.ExactMinor[uid] != wantAmt {
				t.Errorf("%q ExactMinor[%s] = %d, want %d (full: %+v)", tc.desc, uid, r.ExactMinor[uid], wantAmt, r.ExactMinor)
			}
		}
	}

	pay, ok := byDesc["Payment"]
	if !ok || !pay.IsSettlement || pay.AmountMinor != 101156 {
		t.Fatalf("Payment settlement = %+v (ok=%v), want settlement ¥101,156", pay, ok)
	}
	repPay, ok := byDesc["Rep-only fractional payment"]
	if !ok || !repPay.IsSettlement || repPay.AmountMinor != 1000 {
		t.Fatalf("Rep-only fractional payment = %+v (ok=%v), want settlement ¥1,000", repPay, ok)
	}

	for _, skippedDesc := range []string{"Sub-yen", "Genuine exceed", "Masked unrounded exceed", "Sub-yen second payer", "Bad missing rep"} {
		if _, ok := byDesc[skippedDesc]; ok {
			t.Errorf("expected %q to be skipped", skippedDesc)
		}
	}

	joined := strings.Join(res.Warnings, "\n")
	wantWarnings := []string{
		`Rounded fractional JPY cost "8.22" → ¥8 on 2026-08-19 "Amazon(usbc2lightening)" — verify currency if this looks like USD.`,
		`Rounded fractional JPY cost "101156.42" → ¥101,156 on 2026-08-20 "Payment" — verify currency if this looks like USD.`,
		`Rounded fractional JPY repayment "1000.42" → ¥1,000 on 2026-09-03 "Rep-only fractional payment" — verify currency if this looks like USD.`,
		`Skipped expense 2026-08-24 "Genuine exceed" (¥100): repayments exceed total cost.`,
		`Skipped expense 2026-09-04 "Masked unrounded exceed" (¥100): repayments exceed total cost.`,
		`Skipped multi-payer expense 2026-09-05 "Sub-yen second payer" (¥100): SplitLedger requires a single payer.`,
		`invalid amount "abc"`,
		`currency marker does not match JPY in "$100"`,
		`zero/invalid amount "0.00"`,
		`invalid participant (from=1, to=1)`,
		`invalid repayment amounts (missing amount)`,
	}
	for _, want := range wantWarnings {
		if !strings.Contains(joined, want) {
			t.Errorf("expected warning containing %q, got:\n%s", want, joined)
		}
	}

	// Verify USD FX conversion preserves exact sum conservation on every imported row.
	usdRes, err := ParseSplitwiseJSON(raw, SplitwiseParseOptions{
		SplitwiseGroupID:   99,
		IncludeSettlements: true,
		MemberMap:          memberMap,
		TargetCurrency:     "USD",
		FXResolver: func(base, quote, date string) (string, string, string, error) {
			if base == "JPY" && quote == "USD" {
				return "0.0067", date, "frankfurter_v2", nil
			}
			return "", "", "", fmt.Errorf("unexpected pair %s/%s", base, quote)
		},
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON(USD): %v", err)
	}
	if len(usdRes.Rows) != len(res.Rows) {
		t.Fatalf("len(usdRes.Rows) = %d, want %d", len(usdRes.Rows), len(res.Rows))
	}
	for _, r := range usdRes.Rows {
		if r.IsSettlement {
			continue
		}
		var sum int64
		for _, v := range r.ExactMinor {
			sum += v
		}
		if sum != r.AmountMinor {
			t.Errorf("USD-converted %q exact splits %+v sum to %d, want %d", r.Description, r.ExactMinor, sum, r.AmountMinor)
		}
	}
}

func assertReconciledSettlement(t *testing.T, r ParsedRow, wantOrigMinor int64, wantOrigCurr, wantTargetCurr, wantDate, wantSpot string) {
	t.Helper()
	if !r.IsSettlement {
		t.Fatalf("row %q expected IsSettlement=true", r.Description)
	}
	if r.OriginalAmountMinor == nil || *r.OriginalAmountMinor != wantOrigMinor {
		t.Fatalf("row %q OriginalAmountMinor = %v, want %d", r.Description, r.OriginalAmountMinor, wantOrigMinor)
	}
	if r.OriginalCurrency != wantOrigCurr {
		t.Fatalf("row %q OriginalCurrency = %q, want %q", r.Description, r.OriginalCurrency, wantOrigCurr)
	}
	if r.FXSource != "manual" {
		t.Fatalf("row %q FXSource = %q, want %q", r.Description, r.FXSource, "manual")
	}
	if r.FXRateDate != wantDate {
		t.Fatalf("row %q FXRateDate = %q, want %q", r.Description, r.FXRateDate, wantDate)
	}
	if _, err := ledger.ValidatePositiveDecimalRate(r.FXRate); err != nil {
		t.Fatalf("row %q FXRate %q failed ValidatePositiveDecimalRate: %v", r.Description, r.FXRate, err)
	}
	gotConv, err := ledger.ConvertMinorWithRate(wantOrigMinor, wantOrigCurr, wantTargetCurr, r.FXRate)
	if err != nil {
		t.Fatalf("row %q ConvertMinorWithRate(%d, %s, %s, %q): %v", r.Description, wantOrigMinor, wantOrigCurr, wantTargetCurr, r.FXRate, err)
	}
	if gotConv != r.AmountMinor {
		t.Fatalf("row %q ConvertMinorWithRate = %d, want AmountMinor=%d (rate=%q)", r.Description, gotConv, r.AmountMinor, r.FXRate)
	}
	wantPhrase := fmt.Sprintf("Matched open %s balance (effective rate ", wantOrigCurr)
	if !strings.Contains(r.Note, wantPhrase) || !strings.Contains(r.Note, "vs spot "+wantSpot) {
		t.Fatalf("row %q Note = %q, want phrase %q and spot %q", r.Description, r.Note, wantPhrase, wantSpot)
	}
}

func assertZeroBalances(t *testing.T, balances map[string]int64) {
	t.Helper()
	var sum int64
	for uid, val := range balances {
		sum += val
		if val != 0 {
			t.Errorf("expected zero balance for %s, got %d (all: %+v)", uid, val, balances)
		}
	}
	if sum != 0 {
		t.Errorf("expected sum(balances)=0, got %d", sum)
	}
}

func TestSplitwiseFXSettlementReconcileFullTrip(t *testing.T) {
	raw := []byte(`{
		"user": { "id": 1, "first_name": "Alex" },
		"groups": [{
			"id": 42,
			"name": "Japan Aug",
			"members": [
				{ "id": 1, "first_name": "Alex" },
				{ "id": 2, "first_name": "Sam" }
			]
		}],
		"expenses": [
			{
				"id": 10,
				"group_id": 42,
				"description": "Izakaya",
				"cost": "1540.0",
				"currency_code": "JPY",
				"date": "2026-08-03T12:00:00Z",
				"payment": false,
				"repayments": [{ "from": 2, "to": 1, "amount": "826.98" }]
			},
			{
				"id": 11,
				"group_id": 42,
				"description": "Coffee",
				"cost": "550.0",
				"currency_code": "JPY",
				"date": "2026-08-10T12:00:00Z",
				"payment": false,
				"repayments": [{ "from": 2, "to": 1, "amount": "295.35" }]
			},
			{
				"id": 12,
				"group_id": 42,
				"description": "Hotel",
				"cost": "42175.0",
				"currency_code": "JPY",
				"date": "2026-08-19T12:00:00Z",
				"payment": false,
				"repayments": [{ "from": 2, "to": 1, "amount": "22647.98" }]
			},
			{
				"id": 13,
				"group_id": 42,
				"description": "Japan payoff",
				"details": "Wire transfer",
				"cost": "23770.00",
				"currency_code": "JPY",
				"date": "2026-08-24T12:00:00Z",
				"payment": true,
				"repayments": [{ "from": 1, "to": 2, "amount": "23770.00" }]
			}
		]
	}`)
	// Rounded JPY owed by Sam: 827 + 295 + 22648 = 23770 JPY.
	rates := map[string]string{
		"2026-08-03": "0.0064",
		"2026-08-10": "0.0066",
		"2026-08-19": "0.0068",
		"2026-08-24": "0.0071",
	}
	res, err := ParseSplitwiseJSON(raw, SplitwiseParseOptions{
		SplitwiseGroupID:   42,
		IncludeSettlements: true,
		MemberMap:          map[int64]string{1: "u_alex", 2: "u_sam"},
		TargetCurrency:     "USD",
		FXResolver: func(base, quote, date string) (string, string, string, error) {
			if base == "JPY" && quote == "USD" {
				if r, ok := rates[date]; ok {
					return r, date, "frankfurter_v2", nil
				}
			}
			return "", "", "", fmt.Errorf("unexpected FX lookup %s/%s on %s", base, quote, date)
		},
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON: %v", err)
	}

	assertZeroBalances(t, res.ExpectedPostImportBalances)

	pay := res.Rows[len(res.Rows)-1]
	assertReconciledSettlement(t, pay, 23770, "JPY", "USD", "2026-08-24", "0.0071")
	// Sam's exact converted shares: Izakaya 529¢ + Coffee 195¢ + Hotel 15401¢ = 16125¢.
	if pay.AmountMinor != 16125 {
		t.Fatalf("pay.AmountMinor = %d, want 16125", pay.AmountMinor)
	}
	if !strings.HasPrefix(pay.Note, "Wire transfer — ") {
		t.Fatalf("expected original note preserved, got %q", pay.Note)
	}
	if !strings.Contains(strings.Join(res.Warnings, "\n"), "Reconciled JPY settlement") {
		t.Fatalf("expected reconciliation warning, got %v", res.Warnings)
	}
}

func TestSplitwiseFXSettlementReconcileSequentialTrips(t *testing.T) {
	raw := []byte(`{
		"user": { "id": 1, "first_name": "Alex" },
		"groups": [{
			"id": 50,
			"name": "Two Trips",
			"members": [
				{ "id": 1, "first_name": "Alex" },
				{ "id": 2, "first_name": "Sam" }
			]
		}],
		"expenses": [
			{
				"id": 1, "group_id": 50, "description": "Trip1 Dinner", "cost": "10000", "currency_code": "JPY",
				"date": "2026-08-01T12:00:00Z", "payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "10000", "owed_share": "5000" },
					{ "user_id": 2, "paid_share": "0", "owed_share": "5000" }
				]
			},
			{
				"id": 2, "group_id": 50, "description": "Trip1 Train", "cost": "6000", "currency_code": "JPY",
				"date": "2026-08-05T12:00:00Z", "payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "6000", "owed_share": "3000" },
					{ "user_id": 2, "paid_share": "0", "owed_share": "3000" }
				]
			},
			{
				"id": 3, "group_id": 50, "description": "Trip1 Settle", "cost": "8000", "currency_code": "JPY",
				"date": "2026-08-20T12:00:00Z", "payment": true,
				"repayments": [{ "from": 1, "to": 2, "amount": "8000" }]
			},
			{
				"id": 4, "group_id": 50, "description": "Trip2 Hotel", "cost": "20000", "currency_code": "JPY",
				"date": "2026-10-01T12:00:00Z", "payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "20000", "owed_share": "10000" },
					{ "user_id": 2, "paid_share": "0", "owed_share": "10000" }
				]
			},
			{
				"id": 5, "group_id": 50, "description": "Trip2 Ramen", "cost": "4000", "currency_code": "JPY",
				"date": "2026-10-04T12:00:00Z", "payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "4000", "owed_share": "2000" },
					{ "user_id": 2, "paid_share": "0", "owed_share": "2000" }
				]
			},
			{
				"id": 6, "group_id": 50, "description": "Trip2 Settle", "cost": "12000", "currency_code": "JPY",
				"date": "2026-10-20T12:00:00Z", "payment": true,
				"repayments": [{ "from": 1, "to": 2, "amount": "12000" }]
			}
		]
	}`)
	rates := map[string]string{
		"2026-08-01": "0.0064",
		"2026-08-05": "0.0068",
		"2026-08-20": "0.0071",
		"2026-10-01": "0.0060",
		"2026-10-04": "0.0062",
		"2026-10-20": "0.0075",
	}
	res, err := ParseSplitwiseJSON(raw, SplitwiseParseOptions{
		SplitwiseGroupID:   50,
		IncludeSettlements: true,
		MemberMap:          map[int64]string{1: "u_alex", 2: "u_sam"},
		TargetCurrency:     "USD",
		FXResolver: func(base, quote, date string) (string, string, string, error) {
			return rates[date], date, "frankfurter_v2", nil
		},
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON: %v", err)
	}
	assertZeroBalances(t, res.ExpectedPostImportBalances)

	// Trip 1: 5000*0.64 + 3000*0.68 = 3200 + 2040 = 5240 cents.
	// Trip 2: 10000*0.60 + 2000*0.62 = 6000 + 1240 = 7240 cents.
	assertReconciledSettlement(t, res.Rows[2], 8000, "JPY", "USD", "2026-08-20", "0.0071")
	if res.Rows[2].AmountMinor != 5240 {
		t.Fatalf("Trip1 Settle AmountMinor = %d, want 5240", res.Rows[2].AmountMinor)
	}
	assertReconciledSettlement(t, res.Rows[5], 12000, "JPY", "USD", "2026-10-20", "0.0075")
	if res.Rows[5].AmountMinor != 7240 {
		t.Fatalf("Trip2 Settle AmountMinor = %d, want 7240", res.Rows[5].AmountMinor)
	}
}

func TestSplitwiseFXSettlementReconcileTolerance(t *testing.T) {
	jpyCases := []struct {
		name          string
		settleJPY     int64
		wantReconcile bool
	}{
		{"minus 5 yen reconciles", 9995, true},
		{"plus 5 yen reconciles", 10005, true},
		{"minus 6 yen keeps spot", 9994, false},
		{"plus 6 yen keeps spot", 10006, false},
	}
	for _, tc := range jpyCases {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(fmt.Sprintf(`{
				"user": { "id": 1, "first_name": "Alex" },
				"groups": [{ "id": 1, "name": "G", "members": [{ "id": 1, "first_name": "Alex" }, { "id": 2, "first_name": "Sam" }] }],
				"expenses": [
					{
						"id": 1, "group_id": 1, "description": "Hotel", "cost": "20000", "currency_code": "JPY",
						"date": "2026-08-01T12:00:00Z", "payment": false,
						"users": [
							{ "user_id": 1, "paid_share": "20000", "owed_share": "10000" },
							{ "user_id": 2, "paid_share": "0", "owed_share": "10000" }
						]
					},
					{
						"id": 2, "group_id": 1, "description": "Settle", "cost": "%d", "currency_code": "JPY",
						"date": "2026-08-10T12:00:00Z", "payment": true,
						"repayments": [{ "from": 1, "to": 2, "amount": "%d" }]
					}
				]
			}`, tc.settleJPY, tc.settleJPY))
			res, err := ParseSplitwiseJSON(raw, SplitwiseParseOptions{
				SplitwiseGroupID:   1,
				IncludeSettlements: true,
				MemberMap:          map[int64]string{1: "u_alex", 2: "u_sam"},
				TargetCurrency:     "USD",
				FXResolver: func(base, quote, date string) (string, string, string, error) {
					if date == "2026-08-01" {
						return "0.0064", date, "frankfurter_v2", nil
					}
					return "0.0072", date, "frankfurter_v2", nil
				},
			})
			if err != nil {
				t.Fatalf("ParseSplitwiseJSON: %v", err)
			}
			pay := res.Rows[1]
			if tc.wantReconcile {
				assertReconciledSettlement(t, pay, tc.settleJPY, "JPY", "USD", "2026-08-10", "0.0072")
				if pay.AmountMinor != 6400 {
					t.Fatalf("AmountMinor = %d, want 6400", pay.AmountMinor)
				}
				assertZeroBalances(t, res.ExpectedPostImportBalances)
			} else {
				if pay.FXSource != "frankfurter_v2" || pay.FXRate != "0.0072" {
					t.Fatalf("expected spot rate kept, got FXSource=%q FXRate=%q", pay.FXSource, pay.FXRate)
				}
				if strings.Contains(pay.Note, "Matched open") {
					t.Fatalf("did not expect reconcile note, got %q", pay.Note)
				}
			}
		})
	}

	// Exponent-2 tolerance (USD inside JPY group): ±2 cents triggers, ±3 cents does not.
	usdCases := []struct {
		name          string
		settleUSD     string
		settleCents   int64
		wantReconcile bool
	}{
		{"minus 2 cents reconciles", "9.98", 998, true},
		{"plus 2 cents reconciles", "10.02", 1002, true},
		{"minus 3 cents keeps spot", "9.97", 997, false},
		{"plus 3 cents keeps spot", "10.03", 1003, false},
	}
	for _, tc := range usdCases {
		t.Run("USD in JPY "+tc.name, func(t *testing.T) {
			raw := []byte(fmt.Sprintf(`{
				"user": { "id": 1, "first_name": "Alex" },
				"groups": [{ "id": 1, "name": "G", "members": [{ "id": 1, "first_name": "Alex" }, { "id": 2, "first_name": "Sam" }] }],
				"expenses": [
					{
						"id": 1, "group_id": 1, "description": "Dinner USD", "cost": "20.00", "currency_code": "USD",
						"date": "2026-08-01T12:00:00Z", "payment": false,
						"users": [
							{ "user_id": 1, "paid_share": "20.00", "owed_share": "10.00" },
							{ "user_id": 2, "paid_share": "0.00", "owed_share": "10.00" }
						]
					},
					{
						"id": 2, "group_id": 1, "description": "Settle USD", "cost": "%s", "currency_code": "USD",
						"date": "2026-08-10T12:00:00Z", "payment": true,
						"repayments": [{ "from": 1, "to": 2, "amount": "%s" }]
					}
				]
			}`, tc.settleUSD, tc.settleUSD))
			res, err := ParseSplitwiseJSON(raw, SplitwiseParseOptions{
				SplitwiseGroupID:   1,
				IncludeSettlements: true,
				MemberMap:          map[int64]string{1: "u_alex", 2: "u_sam"},
				TargetCurrency:     "JPY",
				FXResolver: func(base, quote, date string) (string, string, string, error) {
					if date == "2026-08-01" {
						return "150", date, "frankfurter_v2", nil
					}
					return "160", date, "frankfurter_v2", nil
				},
			})
			if err != nil {
				t.Fatalf("ParseSplitwiseJSON: %v", err)
			}
			pay := res.Rows[1]
			if tc.wantReconcile {
				assertReconciledSettlement(t, pay, tc.settleCents, "USD", "JPY", "2026-08-10", "160")
				if pay.AmountMinor != 1500 {
					t.Fatalf("AmountMinor = %d, want 1500", pay.AmountMinor)
				}
				assertZeroBalances(t, res.ExpectedPostImportBalances)
			} else if pay.FXSource != "frankfurter_v2" || pay.FXRate != "160" {
				t.Fatalf("expected spot rate kept, got FXSource=%q FXRate=%q", pay.FXSource, pay.FXRate)
			}
		})
	}
}

func TestSplitwiseFXSettlementPartialFlippedAndOverpayment(t *testing.T) {
	// Partial mid-trip settlement keeps spot rate; final settlement clears remainder to exact $0.00.
	partialRaw := []byte(`{
		"user": { "id": 1, "first_name": "Alex" },
		"groups": [{ "id": 1, "name": "Trip", "members": [{ "id": 1, "first_name": "Alex" }, { "id": 2, "first_name": "Sam" }] }],
		"expenses": [
			{
				"id": 1, "group_id": 1, "description": "Flight", "cost": "20000", "currency_code": "JPY",
				"date": "2026-08-01T12:00:00Z", "payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "20000", "owed_share": "10000" },
					{ "user_id": 2, "paid_share": "0", "owed_share": "10000" }
				]
			},
			{
				"id": 2, "group_id": 1, "description": "Partial", "cost": "4000", "currency_code": "JPY",
				"date": "2026-08-05T12:00:00Z", "payment": true,
				"repayments": [{ "from": 1, "to": 2, "amount": "4000" }]
			},
			{
				"id": 3, "group_id": 1, "description": "Train", "cost": "10000", "currency_code": "JPY",
				"date": "2026-08-08T12:00:00Z", "payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "10000", "owed_share": "5000" },
					{ "user_id": 2, "paid_share": "0", "owed_share": "5000" }
				]
			},
			{
				"id": 4, "group_id": 1, "description": "Final", "cost": "11000", "currency_code": "JPY",
				"date": "2026-08-15T12:00:00Z", "payment": true,
				"repayments": [{ "from": 1, "to": 2, "amount": "11000" }]
			}
		]
	}`)
	rates := map[string]string{
		"2026-08-01": "0.0064", // Sam owes 6400¢
		"2026-08-05": "0.0067", // partial 2680¢ -> remaining 3720¢ (6000 JPY)
		"2026-08-08": "0.0068", // +3400¢ -> remaining 7120¢ (11000 JPY)
		"2026-08-15": "0.0075", // final reconciled to 7120¢
	}
	res, err := ParseSplitwiseJSON(partialRaw, SplitwiseParseOptions{
		SplitwiseGroupID:   1,
		IncludeSettlements: true,
		MemberMap:          map[int64]string{1: "u_alex", 2: "u_sam"},
		TargetCurrency:     "USD",
		FXResolver: func(base, quote, date string) (string, string, string, error) {
			return rates[date], date, "frankfurter_v2", nil
		},
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON(partial): %v", err)
	}
	if res.Rows[1].FXSource != "frankfurter_v2" || res.Rows[1].FXRate != "0.0067" || res.Rows[1].AmountMinor != 2680 {
		t.Fatalf("partial settlement = %+v, want spot frankfurter_v2 0.0067 (2680¢)", res.Rows[1])
	}
	assertReconciledSettlement(t, res.Rows[3], 11000, "JPY", "USD", "2026-08-15", "0.0075")
	if res.Rows[3].AmountMinor != 7120 {
		t.Fatalf("final settlement AmountMinor = %d, want 7120", res.Rows[3].AmountMinor)
	}
	assertZeroBalances(t, res.ExpectedPostImportBalances)

	// Flipped direction + overpayment crossing zero + same-day expense/settlement ordering.
	flippedRaw := []byte(`{
		"user": { "id": 1, "first_name": "Alex" },
		"groups": [{ "id": 1, "name": "Flip", "members": [{ "id": 1, "first_name": "Alex" }, { "id": 2, "first_name": "Sam" }] }],
		"expenses": [
			{
				"id": 2, "group_id": 1, "description": "Alex overpays", "cost": "2000", "currency_code": "JPY",
				"date": "2026-08-02T12:00:00Z", "payment": true,
				"repayments": [{ "from": 2, "to": 1, "amount": "2000" }]
			},
			{
				"id": 10, "group_id": 1, "description": "Sam paid", "cost": "2000", "currency_code": "JPY",
				"date": "2026-08-02T12:00:00Z", "payment": false,
				"users": [
					{ "user_id": 2, "paid_share": "2000", "owed_share": "1000" },
					{ "user_id": 1, "paid_share": "0", "owed_share": "1000" }
				]
			},
			{
				"id": 20, "group_id": 1, "description": "Sam returns excess", "cost": "1000", "currency_code": "JPY",
				"date": "2026-08-10T12:00:00Z", "payment": true,
				"repayments": [{ "from": 1, "to": 2, "amount": "1000" }]
			}
		]
	}`)
	flipRes, err := ParseSplitwiseJSON(flippedRaw, SplitwiseParseOptions{
		SplitwiseGroupID:   1,
		IncludeSettlements: true,
		MemberMap:          map[int64]string{1: "u_alex", 2: "u_sam"},
		TargetCurrency:     "USD",
		FXResolver: func(base, quote, date string) (string, string, string, error) {
			if date == "2026-08-02" {
				return "0.0064", date, "frankfurter_v2", nil
			}
			return "0.0072", date, "frankfurter_v2", nil
		},
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON(flipped): %v", err)
	}
	// Expense (id=10) sorted before settlement (id=2) on 2026-08-02.
	if flipRes.Rows[0].Description != "Sam paid" || flipRes.Rows[1].Description != "Alex overpays" {
		t.Fatalf("expected expense before settlement on same date, got %q then %q", flipRes.Rows[0].Description, flipRes.Rows[1].Description)
	}
	// Alex overpaid 2000 JPY (1280¢) against 1000 JPY (640¢) -> spot kept; Sam now owes 1000 JPY (640¢).
	if flipRes.Rows[1].FXSource != "frankfurter_v2" {
		t.Fatalf("overpayment should keep spot rate, got %+v", flipRes.Rows[1])
	}
	assertReconciledSettlement(t, flipRes.Rows[2], 1000, "JPY", "USD", "2026-08-10", "0.0072")
	if flipRes.Rows[2].AmountMinor != 640 {
		t.Fatalf("Sam returns excess AmountMinor = %d, want 640", flipRes.Rows[2].AmountMinor)
	}
	assertZeroBalances(t, flipRes.ExpectedPostImportBalances)
}

func TestSplitwiseFXSettlementSameCurrencyUntouched(t *testing.T) {
	usdRaw := []byte(`{
		"user": { "id": 1, "first_name": "Alex" },
		"groups": [{ "id": 1, "name": "Home", "members": [{ "id": 1, "first_name": "Alex" }, { "id": 2, "first_name": "Sam" }] }],
		"expenses": [
			{
				"id": 1, "group_id": 1, "description": "Groceries", "cost": "50.00", "currency_code": "USD",
				"date": "2026-08-01T12:00:00Z", "payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "50.00", "owed_share": "25.00" },
					{ "user_id": 2, "paid_share": "0.00", "owed_share": "25.00" }
				]
			},
			{
				"id": 2, "group_id": 1, "description": "Payback", "cost": "25.00", "currency_code": "USD",
				"date": "2026-08-05T12:00:00Z", "payment": true,
				"repayments": [{ "from": 1, "to": 2, "amount": "25.00" }]
			}
		]
	}`)
	res, err := ParseSplitwiseJSON(usdRaw, SplitwiseParseOptions{
		SplitwiseGroupID:   1,
		IncludeSettlements: true,
		MemberMap:          map[int64]string{1: "u_alex", 2: "u_sam"},
		TargetCurrency:     "USD",
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON(USD): %v", err)
	}
	pay := res.Rows[1]
	if pay.OriginalAmountMinor != nil || pay.OriginalCurrency != "" || pay.FXRate != "" || pay.FXSource != "" || pay.Note != "" {
		t.Fatalf("USD settlement should be untouched, got %+v", pay)
	}
	assertZeroBalances(t, res.ExpectedPostImportBalances)

	jpyRaw := []byte(`{
		"user": { "id": 1, "first_name": "Alex" },
		"groups": [{ "id": 1, "name": "Tokyo", "members": [{ "id": 1, "first_name": "Alex" }, { "id": 2, "first_name": "Sam" }] }],
		"expenses": [
			{
				"id": 1, "group_id": 1, "description": "Ramen", "cost": "2000", "currency_code": "JPY",
				"date": "2026-08-01T12:00:00Z", "payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "2000", "owed_share": "1000" },
					{ "user_id": 2, "paid_share": "0", "owed_share": "1000" }
				]
			},
			{
				"id": 2, "group_id": 1, "description": "Payback JPY", "cost": "1000", "currency_code": "JPY",
				"date": "2026-08-05T12:00:00Z", "payment": true,
				"repayments": [{ "from": 1, "to": 2, "amount": "1000" }]
			}
		]
	}`)
	jpyRes, err := ParseSplitwiseJSON(jpyRaw, SplitwiseParseOptions{
		SplitwiseGroupID:   1,
		IncludeSettlements: true,
		MemberMap:          map[int64]string{1: "u_alex", 2: "u_sam"},
		TargetCurrency:     "JPY",
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON(JPY): %v", err)
	}
	jpyPay := jpyRes.Rows[1]
	if jpyPay.OriginalAmountMinor != nil || jpyPay.OriginalCurrency != "" || jpyPay.FXRate != "" || jpyPay.FXSource != "" || jpyPay.Note != "" {
		t.Fatalf("JPY settlement in JPY group should be untouched, got %+v", jpyPay)
	}
	assertZeroBalances(t, jpyRes.ExpectedPostImportBalances)
}

func TestSplitwiseFXSettlementPreCutoffSpanning(t *testing.T) {
	raw := []byte(`{
		"user": { "id": 1, "first_name": "Alex" },
		"groups": [{ "id": 1, "name": "Trip", "members": [{ "id": 1, "first_name": "Alex" }, { "id": 2, "first_name": "Sam" }] }],
		"expenses": [
			{
				"id": 1, "group_id": 1, "description": "Before cutoff", "cost": "10000", "currency_code": "JPY",
				"date": "2026-08-05T12:00:00Z", "payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "10000", "owed_share": "5000" },
					{ "user_id": 2, "paid_share": "0", "owed_share": "5000" }
				]
			},
			{
				"id": 2, "group_id": 1, "description": "After cutoff", "cost": "10000", "currency_code": "JPY",
				"date": "2026-08-15T12:00:00Z", "payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "10000", "owed_share": "5000" },
					{ "user_id": 2, "paid_share": "0", "owed_share": "5000" }
				]
			},
			{
				"id": 3, "group_id": 1, "description": "Settle all", "cost": "10000", "currency_code": "JPY",
				"date": "2026-08-24T12:00:00Z", "payment": true,
				"repayments": [{ "from": 1, "to": 2, "amount": "10000" }]
			}
		]
	}`)
	resolver := func(base, quote, date string) (string, string, string, error) {
		switch date {
		case "2026-08-05":
			return "0.0064", date, "frankfurter_v2", nil
		case "2026-08-15":
			return "0.0068", date, "frankfurter_v2", nil
		default:
			return "0.0072", date, "frankfurter_v2", nil
		}
	}

	// With opening balance included, pre-cutoff + post-cutoff reconcile to exact $0.00.
	withOB, err := ParseSplitwiseJSON(raw, SplitwiseParseOptions{
		SplitwiseGroupID:      1,
		DateFrom:              "2026-08-10",
		IncludeSettlements:    true,
		IncludeOpeningBalance: true,
		MemberMap:             map[int64]string{1: "u_alex", 2: "u_sam"},
		TargetCurrency:        "USD",
		FXResolver:            resolver,
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON(withOB): %v", err)
	}
	assertZeroBalances(t, withOB.ExpectedPostImportBalances)
	payWithOB := withOB.Rows[len(withOB.Rows)-1]
	assertReconciledSettlement(t, payWithOB, 10000, "JPY", "USD", "2026-08-24", "0.0072")
	if payWithOB.AmountMinor != 6600 {
		t.Fatalf("withOB settlement AmountMinor = %d, want 6600", payWithOB.AmountMinor)
	}

	// Without opening balance, pre-cutoff expense is excluded from tracker so 10000 JPY settlement
	// does not match the 5000 JPY post-cutoff balance and keeps spot rate.
	withoutOB, err := ParseSplitwiseJSON(raw, SplitwiseParseOptions{
		SplitwiseGroupID:      1,
		DateFrom:              "2026-08-10",
		IncludeSettlements:    true,
		IncludeOpeningBalance: false,
		MemberMap:             map[int64]string{1: "u_alex", 2: "u_sam"},
		TargetCurrency:        "USD",
		FXResolver:            resolver,
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON(withoutOB): %v", err)
	}
	payWithoutOB := withoutOB.Rows[len(withoutOB.Rows)-1]
	if payWithoutOB.FXSource != "frankfurter_v2" || payWithoutOB.FXRate != "0.0072" {
		t.Fatalf("withoutOB settlement should keep spot rate, got %+v", payWithoutOB)
	}
}

func TestSplitwiseFXSettlementTinyBalanceGuard(t *testing.T) {
	// owedForeign = 3 JPY, origMinor = 8 JPY: diff is 5 (within flat ±5 tolerance),
	// but 5*10=50 > max(3, 8)=8 (62.5% distortion) -> MUST NOT reconcile.
	tracker := newFXOpenBalanceTracker()
	tracker.add("u_alex", "u_sam", "JPY", 3, 2)
	if _, _, _, matched := tryReconcileFXSettlement(tracker, "u_sam", "u_alex", "JPY", "USD", 8); matched {
		t.Fatal("expected tiny balance (3 JPY vs 8 JPY) NOT to reconcile")
	}

	// End-to-end check: 3 JPY owed vs 8 JPY paid keeps spot rate.
	raw := []byte(`{
		"user": { "id": 1, "first_name": "Alex" },
		"groups": [{ "id": 1, "name": "Tiny", "members": [{ "id": 1, "first_name": "Alex" }, { "id": 2, "first_name": "Sam" }] }],
		"expenses": [
			{
				"id": 1, "group_id": 1, "description": "Tiny candy", "cost": "6", "currency_code": "JPY",
				"date": "2026-08-01T12:00:00Z", "payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "6", "owed_share": "3" },
					{ "user_id": 2, "paid_share": "0", "owed_share": "3" }
				]
			},
			{
				"id": 2, "group_id": 1, "description": "Overpay tiny", "cost": "8", "currency_code": "JPY",
				"date": "2026-08-05T12:00:00Z", "payment": true,
				"repayments": [{ "from": 1, "to": 2, "amount": "8" }]
			}
		]
	}`)
	res, err := ParseSplitwiseJSON(raw, SplitwiseParseOptions{
		SplitwiseGroupID:   1,
		IncludeSettlements: true,
		MemberMap:          map[int64]string{1: "u_alex", 2: "u_sam"},
		TargetCurrency:     "USD",
		FXResolver: func(base, quote, date string) (string, string, string, error) {
			if date == "2026-08-01" {
				return "0.0064", date, "frankfurter_v2", nil
			}
			return "0.0072", date, "frankfurter_v2", nil
		},
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON: %v", err)
	}
	if res.Rows[1].FXSource != "frankfurter_v2" || res.Rows[1].FXRate != "0.0072" {
		t.Fatalf("tiny balance settlement should keep spot rate, got %+v", res.Rows[1])
	}
	if strings.Contains(res.Rows[1].Note, "Matched open") {
		t.Fatalf("did not expect reconcile note for tiny balance, got %q", res.Rows[1].Note)
	}

	// Sanity check: 50 JPY owed vs 55 JPY paid (diff=5, 5*10=50 <= 55) DOES reconcile.
	tracker50 := newFXOpenBalanceTracker()
	tracker50.add("u_alex", "u_sam", "JPY", 50, 32)
	if canon, effRate, _, matched := tryReconcileFXSettlement(tracker50, "u_sam", "u_alex", "JPY", "USD", 55); !matched || canon != 32 || effRate == "" {
		t.Fatalf("expected 50 JPY vs 55 JPY to reconcile to 32¢, got matched=%v canon=%d rate=%q", matched, canon, effRate)
	}
}

func TestSplitwiseFXSettlementPreCutoffFullySettled(t *testing.T) {
	raw := []byte(`{
		"user": { "id": 1, "first_name": "Alex" },
		"groups": [{ "id": 1, "name": "Trip", "members": [{ "id": 1, "first_name": "Alex" }, { "id": 2, "first_name": "Sam" }] }],
		"expenses": [
			{
				"id": 1, "group_id": 1, "description": "Old hotel", "cost": "20000", "currency_code": "JPY",
				"date": "2026-08-01T12:00:00Z", "payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "20000", "owed_share": "10000" },
					{ "user_id": 2, "paid_share": "0", "owed_share": "10000" }
				]
			},
			{
				"id": 2, "group_id": 1, "description": "Old settle", "cost": "10000", "currency_code": "JPY",
				"date": "2026-08-05T12:00:00Z", "payment": true,
				"repayments": [{ "from": 1, "to": 2, "amount": "10000" }]
			},
			{
				"id": 3, "group_id": 1, "description": "Current coffee", "cost": "5.00", "currency_code": "USD",
				"date": "2026-08-20T12:00:00Z", "payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "5.00", "owed_share": "2.50" },
					{ "user_id": 2, "paid_share": "0.00", "owed_share": "2.50" }
				]
			}
		]
	}`)
	res, err := ParseSplitwiseJSON(raw, SplitwiseParseOptions{
		SplitwiseGroupID:      1,
		DateFrom:              "2026-08-10",
		IncludeSettlements:    true,
		IncludeOpeningBalance: true,
		MemberMap:             map[int64]string{1: "u_alex", 2: "u_sam"},
		TargetCurrency:        "USD",
		FXResolver: func(base, quote, date string) (string, string, string, error) {
			if date == "2026-08-01" {
				return "0.0064", date, "frankfurter_v2", nil
			}
			return "0.0073", date, "frankfurter_v2", nil
		},
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON: %v", err)
	}
	assertZeroBalances(t, res.PreCutoffBalances)
	if res.OpeningBalanceRowCount != 0 {
		t.Fatalf("OpeningBalanceRowCount = %d, want 0", res.OpeningBalanceRowCount)
	}
	joined := strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, "(pre-cutoff; applied to opening balance)") {
		t.Fatalf("expected pre-cutoff reconciliation warning, got:\n%s", joined)
	}
}

func TestSplitwiseFXSettlementSoloExpenseDoesNotPolluteTracker(t *testing.T) {
	raw := []byte(`{
		"user": { "id": 1, "first_name": "Alex" },
		"groups": [{ "id": 1, "name": "Trip", "members": [{ "id": 1, "first_name": "Alex" }, { "id": 2, "first_name": "Sam" }] }],
		"expenses": [
			{
				"id": 1, "group_id": 1, "description": "Solo souvenir", "cost": "5000", "currency_code": "JPY",
				"date": "2026-08-01T12:00:00Z", "payment": false,
				"created_by": { "id": 1, "first_name": "Alex" },
				"repayments": []
			},
			{
				"id": 2, "group_id": 1, "description": "Shared dinner", "cost": "10000", "currency_code": "JPY",
				"date": "2026-08-02T12:00:00Z", "payment": false,
				"users": [
					{ "user_id": 1, "paid_share": "10000", "owed_share": "5000" },
					{ "user_id": 2, "paid_share": "0", "owed_share": "5000" }
				]
			},
			{
				"id": 3, "group_id": 1, "description": "Settle dinner", "cost": "5000", "currency_code": "JPY",
				"date": "2026-08-10T12:00:00Z", "payment": true,
				"repayments": [{ "from": 1, "to": 2, "amount": "5000" }]
			}
		]
	}`)
	res, err := ParseSplitwiseJSON(raw, SplitwiseParseOptions{
		SplitwiseGroupID:   1,
		IncludeSettlements: true,
		MemberMap:          map[int64]string{1: "u_alex", 2: "u_sam"},
		TargetCurrency:     "USD",
		FXResolver: func(base, quote, date string) (string, string, string, error) {
			if date == "2026-08-02" {
				return "0.0064", date, "frankfurter_v2", nil
			}
			return "0.0072", date, "frankfurter_v2", nil
		},
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON: %v", err)
	}
	assertZeroBalances(t, res.ExpectedPostImportBalances)
	pay := res.Rows[len(res.Rows)-1]
	assertReconciledSettlement(t, pay, 5000, "JPY", "USD", "2026-08-10", "0.0072")
	if pay.AmountMinor != 3200 {
		t.Fatalf("pay.AmountMinor = %d, want 3200", pay.AmountMinor)
	}
}

func TestDeriveEffectiveFXRateAndFormatForNote(t *testing.T) {
	// Zero and negative inputs must fail cleanly.
	invalid := []struct {
		orig, target int64
	}{
		{0, 100},
		{100, 0},
		{-10, 100},
		{100, -10},
	}
	for _, tc := range invalid {
		if _, _, err := deriveEffectiveFXRate(tc.orig, tc.target, "JPY", "USD"); err == nil {
			t.Errorf("deriveEffectiveFXRate(%d, %d) expected error, got nil", tc.orig, tc.target)
		}
	}

	// Integer rate preserved cleanly (100 USD cents = $1.00 -> 150 JPY = rate 150).
	rate, rat, err := deriveEffectiveFXRate(100, 150, "USD", "JPY")
	if err != nil || rate != "150" {
		t.Fatalf("USD->JPY integer rate = (%q, %v), want (\"150\", nil)", rate, err)
	}
	if got := formatFXRateForNote(rat, rate); got != "150" {
		t.Fatalf("formatFXRateForNote(150) = %q, want \"150\"", got)
	}

	// Tiny rate that rounds to 0 at 6 decimals falls back to full effective rate.
	tinyRate, tinyRat, err := deriveEffectiveFXRate(1000000, 1, "JPY", "USD")
	if err != nil {
		t.Fatalf("tiny rate deriveEffectiveFXRate: %v", err)
	}
	if conv, cErr := ledger.ConvertMinorWithRate(1000000, "JPY", "USD", tinyRate); cErr != nil || conv != 1 {
		t.Fatalf("tiny rate round-trip = (%d, %v), want (1, nil) for rate %q", conv, cErr, tinyRate)
	}
	if got := formatFXRateForNote(tinyRat, tinyRate); got != tinyRate {
		t.Fatalf("formatFXRateForNote(tiny) = %q, want fallback %q", got, tinyRate)
	}

	// Nil / non-positive rat falls back.
	if got := formatFXRateForNote(nil, "0.0065"); got != "0.0065" {
		t.Fatalf("formatFXRateForNote(nil) = %q, want \"0.0065\"", got)
	}
	if got := formatFXRateForNote(big.NewRat(0, 1), "0.0065"); got != "0.0065" {
		t.Fatalf("formatFXRateForNote(0) = %q, want \"0.0065\"", got)
	}
}
