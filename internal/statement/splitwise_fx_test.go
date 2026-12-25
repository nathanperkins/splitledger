package statement

import (
	"fmt"
	"strings"
	"testing"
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

	jpyReject := []string{"1500.5", "1500.50", "1500.01", "$1500", "EUR 100", "100 USD", "-(-500)", "-1500-", "+1500-"}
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
