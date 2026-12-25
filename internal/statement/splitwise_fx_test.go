package statement

import (
	"fmt"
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
