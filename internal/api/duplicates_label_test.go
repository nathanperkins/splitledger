package api

import (
	"testing"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

func TestFormatDuplicateReasonLabel(t *testing.T) {
	tests := []struct {
		reason  string
		dayDiff int
		want    string
	}{
		{ledger.DuplicateReasonExactFingerprint, 0, "Exact match"},
		{ledger.DuplicateReasonExactFingerprint, 2, "Exact match"},
		{ledger.DuplicateReasonSimilarExpense, 0, "Same amount & date, similar merchant"},
		{ledger.DuplicateReasonSimilarExpense, 1, "Same amount, 1 day apart, similar merchant"},
		{ledger.DuplicateReasonSimilarExpense, -1, "Same amount, 1 day apart, similar merchant"},
		{ledger.DuplicateReasonSimilarExpense, 3, "Same amount, 3 days apart, similar merchant"},
		{ledger.DuplicateReasonSimilarExpense, -2, "Same amount, 2 days apart, similar merchant"},
		{ledger.DuplicateReasonSameAmountDate, 0, "Same amount & date"},
		{ledger.DuplicateReasonSameAmountDate, 1, "Same amount, 1 day apart"},
		{ledger.DuplicateReasonSameAmountDate, -1, "Same amount, 1 day apart"},
		{ledger.DuplicateReasonSameAmountDate, 3, "Same amount, 3 days apart"},
		{ledger.DuplicateReasonSameAmountDate, -2, "Same amount, 2 days apart"},
		{"unknown_reason", 0, "Possible duplicate"},
		{"", 1, "Possible duplicate"},
	}
	for _, tc := range tests {
		if got := formatDuplicateReasonLabel(tc.reason, tc.dayDiff); got != tc.want {
			t.Errorf("formatDuplicateReasonLabel(%q, %d) = %q, want %q", tc.reason, tc.dayDiff, got, tc.want)
		}
	}
}
