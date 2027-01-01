package ledger

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// DateRange represents an optional inclusive YYYY-MM-DD calendar date filter.
type DateRange struct {
	From string
	To   string
}

func validateDateRangeBound(label, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	t, err := time.Parse("2006-01-02", trimmed)
	if err != nil || trimmed != t.Format("2006-01-02") {
		return "", fmt.Errorf("%s: invalid date %q: expected YYYY-MM-DD", label, raw)
	}
	return trimmed, nil
}

// ParseDateRange validates optional inclusive YYYY-MM-DD bounds and ensures from <= to.
func ParseDateRange(rawFrom, rawTo string) (DateRange, error) {
	from, err := validateDateRangeBound("date_from", rawFrom)
	if err != nil {
		return DateRange{}, err
	}
	to, err := validateDateRangeBound("date_to", rawTo)
	if err != nil {
		return DateRange{}, err
	}
	if from != "" && to != "" && from > to {
		return DateRange{}, errors.New("date_from must not be after date_to")
	}
	return DateRange{From: from, To: to}, nil
}

// IsActive reports whether either bound is set.
func (r DateRange) IsActive() bool {
	return r.From != "" || r.To != ""
}

// Matches reports whether an ISO date (or RFC3339 timestamp prefix) falls inside the inclusive range.
func (r DateRange) Matches(isoDate string) bool {
	if !r.IsActive() {
		return true
	}
	d := strings.TrimSpace(isoDate)
	if len(d) >= 10 && d[4] == '-' && d[7] == '-' {
		d = d[:10]
	}
	if d == "" {
		return false
	}
	if r.From != "" && d < r.From {
		return false
	}
	if r.To != "" && d > r.To {
		return false
	}
	return true
}
