package ledger

import (
	"reflect"
	"slices"
	"testing"
)

func TestRankPayeeDescriptionSuggestionsEmpty(t *testing.T) {
	got := RankPayeeDescriptionSuggestions(nil, 200, 200, 10)
	if got.Payees == nil || len(got.Payees) != 0 {
		t.Fatalf("expected non-nil empty Payees, got %#v", got.Payees)
	}
	if got.Descriptions == nil || len(got.Descriptions) != 0 {
		t.Fatalf("expected non-nil empty Descriptions, got %#v", got.Descriptions)
	}
	if got.PayeeDescriptions == nil || len(got.PayeeDescriptions) != 0 {
		t.Fatalf("expected non-nil empty PayeeDescriptions, got %#v", got.PayeeDescriptions)
	}

	gotPayees := RankPayees(nil, 10)
	if gotPayees == nil || len(gotPayees) != 0 {
		t.Fatalf("expected non-nil empty RankPayees, got %#v", gotPayees)
	}

	// Whitespace-only records are ignored.
	onlyBlank := RankPayeeDescriptionSuggestions([]SuggestionRecord{
		{Payee: "   \t ", Description: "\n  ", Date: "2026-12-01"},
	}, 10, 10, 10)
	if len(onlyBlank.Payees) != 0 || len(onlyBlank.Descriptions) != 0 || len(onlyBlank.PayeeDescriptions) != 0 {
		t.Fatalf("expected empty results for whitespace-only input, got %#v", onlyBlank)
	}
}

func TestRankPayeeDescriptionSuggestionsRankingAndCasing(t *testing.T) {
	records := []SuggestionRecord{
		// Whitespace collapsing + case-insensitive dedupe with latest date winning canonical casing.
		{Payee: "  trader   joe's ", Description: "weekly  groceries", Date: "2026-12-01"},
		{Payee: "Trader Joe's", Description: "Weekly Groceries", Date: "2026-12-10"},
		{Payee: "TRADER JOE'S", Description: "Snacks", Date: "2026-12-05"},
		// Frequency 2, newer date than Costco (same freq=2) -> should beat Costco.
		{Payee: "Blue Bottle", Description: "Coffee", Date: "2026-12-02"},
		{Payee: "blue  bottle", Description: "Latte", Date: "2026-12-15"},
		// Frequency 2, older date than Blue Bottle.
		{Payee: "Costco", Description: "Bulk run", Date: "2026-12-08"},
		{Payee: "Costco", Description: "Bulk run", Date: "2026-12-09"},
		// Tie on count=1 and date=2026-12-10 -> alphabetical case-insensitive ascending.
		{Payee: "zeta market", Description: "Fruit", Date: "2026-12-10"},
		{Payee: "Alpha Cafe", Description: "Pastry", Date: "2026-12-10"},
		// Payee without description -> present in Payees, omitted from PayeeDescriptions.
		{Payee: "Solo Payee", Description: "   ", Date: "2026-12-01"},
		// Description without payee -> present in Descriptions only.
		{Payee: "", Description: "Cash tip", Date: "2026-12-14"},
		// Same date casing tie-break must be deterministic (lexicographically smaller).
		{Payee: "target", Description: "soap", Date: "2026-12-03"},
		{Payee: "Target", Description: "Soap", Date: "2026-12-03"},
	}

	got := RankPayeeDescriptionSuggestions(records, 200, 200, 10)

	wantPayees := []string{
		"Trader Joe's", // count 3
		"blue bottle",  // count 2, 2026-12-15 (latest date casing, whitespace collapsed)
		"Costco",       // count 2, 2026-12-09
		"Target",       // count 2, 2026-12-03 ('T' < 't')
		"Alpha Cafe",   // count 1, 2026-12-10
		"zeta market",  // count 1, 2026-12-10
		"Solo Payee",   // count 1, 2026-12-01
	}
	if !slices.Equal(got.Payees, wantPayees) {
		t.Fatalf("Payees = %#v, want %#v", got.Payees, wantPayees)
	}

	wantOnlyPayees := RankPayees(records, 200)
	if !slices.Equal(wantOnlyPayees, wantPayees) {
		t.Fatalf("RankPayees = %#v, want %#v", wantOnlyPayees, wantPayees)
	}

	// Verify descriptions ordering (top entries):
	// Weekly Groceries (2, 12-10), Bulk run (2, 12-09), Soap (2, 12-03), then count=1 by date desc then alpha asc.
	wantDescs := []string{
		"Weekly Groceries",
		"Bulk run",
		"Soap",
		"Latte",
		"Cash tip",
		"Fruit",
		"Pastry",
		"Snacks",
		"Coffee",
	}
	if !slices.Equal(got.Descriptions, wantDescs) {
		t.Fatalf("Descriptions = %#v, want %#v", got.Descriptions, wantDescs)
	}

	// PayeeDescriptions keyed by canonical payee; Solo Payee omitted.
	wantPD := map[string][]string{
		"Trader Joe's": {"Weekly Groceries", "Snacks"},
		"blue bottle":  {"Latte", "Coffee"},
		"Costco":       {"Bulk run"},
		"Target":       {"Soap"},
		"Alpha Cafe":   {"Pastry"},
		"zeta market":  {"Fruit"},
	}
	if !reflect.DeepEqual(got.PayeeDescriptions, wantPD) {
		t.Fatalf("PayeeDescriptions = %#v, want %#v", got.PayeeDescriptions, wantPD)
	}
}

func TestRankPayeeDescriptionSuggestionsCapsAndFilter(t *testing.T) {
	records := []SuggestionRecord{
		{Payee: "Alpha", Description: "A1", Date: "2026-12-10"},
		{Payee: "Alpha", Description: "A2", Date: "2026-12-09"},
		{Payee: "Alpha", Description: "A3", Date: "2026-12-08"},
		{Payee: "Beta", Description: "B1", Date: "2026-12-07"},
		{Payee: "Beta", Description: "B2", Date: "2026-12-06"},
		{Payee: "Gamma", Description: "G1", Date: "2026-12-05"},
	}

	// Cap payees to 2 -> Gamma must not appear in PayeeDescriptions.
	// Cap descriptions to 2, per-payee to 2 -> Alpha gets [A1, A2].
	got := RankPayeeDescriptionSuggestions(records, 2, 2, 2)
	if !slices.Equal(got.Payees, []string{"Alpha", "Beta"}) {
		t.Fatalf("Payees = %v, want [Alpha Beta]", got.Payees)
	}
	if !slices.Equal(got.Descriptions, []string{"A1", "A2"}) {
		t.Fatalf("Descriptions = %v, want [A1 A2]", got.Descriptions)
	}
	if _, leaked := got.PayeeDescriptions["Gamma"]; leaked {
		t.Fatalf("capped-out payee Gamma leaked into PayeeDescriptions: %#v", got.PayeeDescriptions)
	}
	if !slices.Equal(got.PayeeDescriptions["Alpha"], []string{"A1", "A2"}) {
		t.Fatalf("Alpha descriptions = %v, want [A1 A2]", got.PayeeDescriptions["Alpha"])
	}
	if !slices.Equal(got.PayeeDescriptions["Beta"], []string{"B1", "B2"}) {
		t.Fatalf("Beta descriptions = %v, want [B1 B2]", got.PayeeDescriptions["Beta"])
	}

	// Non-positive limits return empty slices/maps.
	zero := RankPayeeDescriptionSuggestions(records, 0, -1, 0)
	if zero.Payees == nil || len(zero.Payees) != 0 ||
		zero.Descriptions == nil || len(zero.Descriptions) != 0 ||
		zero.PayeeDescriptions == nil || len(zero.PayeeDescriptions) != 0 {
		t.Fatalf("expected non-nil empty results for non-positive limits, got %#v", zero)
	}
}
