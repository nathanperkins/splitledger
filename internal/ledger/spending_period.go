package ledger

import "time"

// ExpandTrailingMonths returns count consecutive YYYY-MM month strings ending at endMonth.
func ExpandTrailingMonths(endMonth string, count int) []string {
	endTime, err := time.Parse("2006-01", endMonth)
	if err != nil || count < 1 {
		return nil
	}
	months := make([]string, 0, count)
	for i := count - 1; i >= 0; i-- {
		months = append(months, endTime.AddDate(0, -i, 0).Format("2006-01"))
	}
	return months
}

// ExtractYearMonth returns the YYYY-MM prefix of an ISO date (YYYY-MM or YYYY-MM-DD...).
func ExtractYearMonth(isoDate string) (string, bool) {
	if len(isoDate) < 7 || (len(isoDate) != 7 && isoDate[7] != '-') {
		return "", false
	}
	return isoDate[:7], true
}
