package ledger

import (
	"slices"
	"strings"
	"time"
)

const (
	// DuplicateReasonOrderID marks a deterministic match between candidate order_id/external_id
	// and an existing expense's metadata keys (order_id, external_id, statement_ref).
	DuplicateReasonOrderID = "order_id_match"
	// DuplicateReasonFXOriginalMatch marks a foreign-currency candidate matching an existing
	// expense's original_amount_minor + original_currency within ±DuplicateDateWindowDays.
	DuplicateReasonFXOriginalMatch = "fx_original_match"
	// DuplicateReasonNearAmount marks a soft same-currency, same-merchant match whose amount
	// differs by > 0 and <= max(200, 15% of larger) minor units.
	DuplicateReasonNearAmount = "near_amount_same_merchant"

	// RefundParentReasonOrderID marks a refund parent matched via order_id metadata.
	RefundParentReasonOrderID = "order_id_match"
	// RefundParentReasonMerchantAmount marks a refund parent matched via amount/date/merchant overlap.
	RefundParentReasonMerchantAmount = "merchant_amount_window"

	// ReconcileNearAmountMinMinor is the floor tolerance (minor units) for near-amount matching.
	ReconcileNearAmountMinMinor int64 = 200
	// ReconcileNearAmountMaxPct is the percentage tolerance (15%) of the larger amount.
	ReconcileNearAmountMaxPct int64 = 15
	// ReconcileRecurringDateWindowDays is the inclusive ±day window around next_run_date.
	ReconcileRecurringDateWindowDays = 7
	// DefaultMaxRefundParentCandidates caps ranked refund parent suggestions.
	DefaultMaxRefundParentCandidates = 5
	// DefaultMaxRecurringHints caps ranked recurring rule hints.
	DefaultMaxRecurringHints = 3

	recurringHintReasonExact = "exact_amount_schedule"
	recurringHintReasonNear  = "near_amount_schedule"
)

// ReconcileCandidate describes a debit candidate checked during batch reconciliation.
type ReconcileCandidate struct {
	Payee            string
	Description      string
	ExpenseDate      string
	AmountMinor      int64
	Currency         string
	GroupCurrency    string
	Fingerprint      string
	OrderID          string
	ExternalID       string
	ExcludeExpenseID string
}

// ReconcileExisting describes an active ledger expense with currency, FX original
// amounts, and metadata for reconciliation matching.
type ReconcileExisting struct {
	DuplicateExisting
	Currency            string
	OriginalAmountMinor int64
	OriginalCurrency    string
	HasOriginalAmount   bool
	Metadata            map[string]string
}

// ReconcileMatch describes a single ranked match against an existing ledger expense.
type ReconcileMatch struct {
	ExpenseID           string
	Payee               string
	Description         string
	ExpenseDate         string
	AmountMinor         int64
	Currency            string
	PaidByUserID        string
	PaidByName          string
	Reason              string
	DayDiff             int
	OverlapScore        float64
	AmountDiffMinor     int64
	OriginalAmountMinor int64
	OriginalCurrency    string
	HasOriginalAmount   bool
}

// ReconcileRefundCandidate describes a refund/credit candidate seeking existing refunds
// or a parent expense.
type ReconcileRefundCandidate struct {
	Payee       string
	Description string
	RefundDate  string
	AmountMinor int64
	OrderID     string
	ExternalID  string
}

// ReconcileRefundParentMatch extends RefundParentMatch with the deterministic match reason.
type ReconcileRefundParentMatch struct {
	RefundParentMatch
	Reason string
}

// ExistingRefundForMatch describes an active (non-deleted) group refund with parent context.
type ExistingRefundForMatch struct {
	RefundID          string
	ExpenseID         string
	Description       string
	RefundDate        string
	AmountMinor       int64
	Currency          string
	Status            string
	Mode              string
	ReceivedByUserID  string
	ReceivedByName    string
	ParentPayee       string
	ParentDescription string
	ParentMetadata    map[string]string
	Deleted           bool
}

// ExistingRefundMatch represents a matched already-recorded refund.
type ExistingRefundMatch struct {
	RefundID         string
	ExpenseID        string
	Description      string
	RefundDate       string
	AmountMinor      int64
	Currency         string
	Status           string
	Mode             string
	ReceivedByUserID string
	ReceivedByName   string
	Reason           string
	DayDiff          int
	OverlapScore     float64
}

// RecurringRuleForMatch describes an active recurring bill schedule template.
type RecurringRuleForMatch struct {
	RuleID       string
	Payee        string
	Description  string
	AmountMinor  int64
	Currency     string
	Frequency    string
	DayOfMonth   int
	NextRunDate  string
	PaidByUserID string
	PaidByName   string
	Active       bool
}

// RecurringRuleHint represents a matching active recurring bill rule for a debit candidate.
type RecurringRuleHint struct {
	RuleID          string
	Payee           string
	Description     string
	AmountMinor     int64
	Currency        string
	Frequency       string
	DayOfMonth      int
	NextRunDate     string
	PaidByUserID    string
	PaidByName      string
	MatchReason     string
	AmountDiffMinor int64
	DayDiff         int
	OverlapScore    float64
}

// FindReconciliationMatches returns deterministically ranked, per-ExpenseID deduplicated
// matches across order_id_match, exact_fingerprint, fx_original_match, similar_expense,
// same_amount_date, and near_amount_same_merchant.
//
// When cand.Currency differs from cand.GroupCurrency, group-currency minor amounts are
// never compared directly against cand.AmountMinor (only order_id_match and
// fx_original_match run).
func FindReconciliationMatches(cand ReconcileCandidate, existing []ReconcileExisting, maxMatches int) []ReconcileMatch {
	candCurr := normalizeUpperCurrency(cand.Currency)
	groupCurr := normalizeUpperCurrency(cand.GroupCurrency)
	if groupCurr == "" {
		groupCurr = candCurr
	}
	if candCurr == "" {
		candCurr = groupCurr
	}
	sameAsGroupCurr := candCurr == groupCurr

	candDateStr := strings.TrimSpace(cand.ExpenseDate)
	candDate, hasCandDate := parseStrictISODate(candDateStr)
	candTokens := buildTokenSets(matchText(cand.Payee, cand.Description))
	candIDs := normalizeCandidateRefIDs(cand.OrderID, cand.ExternalID)

	bestByExp := make(map[string]ReconcileMatch)
	record := func(m ReconcileMatch) {
		prev, exists := bestByExp[m.ExpenseID]
		if !exists || compareReconcileMatch(m, prev) < 0 {
			bestByExp[m.ExpenseID] = m
		}
	}

	// Build DuplicateExisting slice only when currencies align with the group's primary currency.
	var dupExisting []DuplicateExisting
	exByID := make(map[string]ReconcileExisting, len(existing))
	if sameAsGroupCurr {
		dupExisting = make([]DuplicateExisting, 0, len(existing))
	}
	for _, ex := range existing {
		if ex.Deleted {
			continue
		}
		if cand.ExcludeExpenseID != "" && ex.ExpenseID == cand.ExcludeExpenseID {
			continue
		}
		exByID[ex.ExpenseID] = ex
		if sameAsGroupCurr {
			dupExisting = append(dupExisting, ex.DuplicateExisting)
		}

		exDate, hasExDate := parseStrictISODate(strings.TrimSpace(ex.ExpenseDate))
		hasBothDates := hasCandDate && hasExDate
		dayDiff := 0
		if hasBothDates {
			dayDiff = daysBetweenUTC(candDate, exDate)
		}
		overlap := overlapFromSets(candTokens, buildTokenSets(matchText(ex.Payee, ex.Description)))

		exCurr := normalizeUpperCurrency(ex.Currency)
		if exCurr == "" {
			exCurr = groupCurr
		}

		amountDiff := computeReconcileAmountDiff(cand.AmountMinor, candCurr, ex, exCurr)

		baseMatch := ReconcileMatch{
			ExpenseID:           ex.ExpenseID,
			Payee:               ex.Payee,
			Description:         ex.Description,
			ExpenseDate:         ex.ExpenseDate,
			AmountMinor:         ex.AmountMinor,
			Currency:            exCurr,
			PaidByUserID:        ex.PaidByUserID,
			PaidByName:          ex.PaidByName,
			DayDiff:             dayDiff,
			OverlapScore:        overlap,
			AmountDiffMinor:     amountDiff,
			OriginalAmountMinor: ex.OriginalAmountMinor,
			OriginalCurrency:    normalizeUpperCurrency(ex.OriginalCurrency),
			HasOriginalAmount:   ex.HasOriginalAmount,
		}

		// 1. Deterministic order_id / external_id / statement_ref match (ignores date shift and amount diff).
		if matchesOrderID(candIDs, ex.Metadata) {
			m := baseMatch
			m.Reason = DuplicateReasonOrderID
			record(m)
		}

		// 2. FX original amount + currency match within ±DuplicateDateWindowDays.
		if hasBothDates &&
			absInt(dayDiff) <= DuplicateDateWindowDays &&
			ex.HasOriginalAmount &&
			candCurr != "" &&
			normalizeUpperCurrency(ex.OriginalCurrency) == candCurr &&
			ex.OriginalAmountMinor == cand.AmountMinor {
			m := baseMatch
			m.Reason = DuplicateReasonFXOriginalMatch
			m.AmountDiffMinor = 0
			record(m)
		}

		// 3. Soft near-amount match: strictly same currency, ±DuplicateDateWindowDays, overlap >= 0.4.
		if sameAsGroupCurr &&
			candCurr == exCurr &&
			hasBothDates &&
			absInt(dayDiff) <= DuplicateDateWindowDays &&
			overlap >= DuplicateMinOverlap &&
			withinNearAmountTolerance(cand.AmountMinor, ex.AmountMinor) {
			m := baseMatch
			m.Reason = DuplicateReasonNearAmount
			m.AmountDiffMinor = cand.AmountMinor - ex.AmountMinor
			record(m)
		}
	}

	// Reuse FindPossibleDuplicates for exact_fingerprint / similar_expense / same_amount_date.
	if sameAsGroupCurr {
		dupMatches := FindPossibleDuplicates(DuplicateCandidate{
			Payee:            cand.Payee,
			Description:      cand.Description,
			ExpenseDate:      cand.ExpenseDate,
			AmountMinor:      cand.AmountMinor,
			Fingerprint:      cand.Fingerprint,
			ExcludeExpenseID: cand.ExcludeExpenseID,
		}, dupExisting)
		for _, dm := range dupMatches {
			ex := exByID[dm.ExpenseID]
			exCurr := normalizeUpperCurrency(ex.Currency)
			if exCurr == "" {
				exCurr = groupCurr
			}
			record(ReconcileMatch{
				ExpenseID:           dm.ExpenseID,
				Payee:               dm.Payee,
				Description:         dm.Description,
				ExpenseDate:         dm.ExpenseDate,
				AmountMinor:         dm.AmountMinor,
				Currency:            exCurr,
				PaidByUserID:        dm.PaidByUserID,
				PaidByName:          dm.PaidByName,
				Reason:              dm.Reason,
				DayDiff:             dm.DayDiff,
				OverlapScore:        dm.OverlapScore,
				AmountDiffMinor:     cand.AmountMinor - dm.AmountMinor,
				OriginalAmountMinor: ex.OriginalAmountMinor,
				OriginalCurrency:    normalizeUpperCurrency(ex.OriginalCurrency),
				HasOriginalAmount:   ex.HasOriginalAmount,
			})
		}
	}

	out := make([]ReconcileMatch, 0, len(bestByExp))
	for _, m := range bestByExp {
		out = append(out, m)
	}
	slices.SortFunc(out, compareReconcileMatch)
	if maxMatches > 0 && len(out) > maxMatches {
		out = out[:maxMatches]
	}
	return out
}

func reconcileReasonRank(reason string) int {
	switch reason {
	case DuplicateReasonOrderID:
		return 0
	case DuplicateReasonExactFingerprint:
		return 1
	case DuplicateReasonFXOriginalMatch:
		return 2
	case DuplicateReasonSimilarExpense:
		return 3
	case DuplicateReasonSameAmountDate:
		return 4
	case DuplicateReasonNearAmount:
		return 5
	default:
		return 6
	}
}

func compareReconcileMatch(a, b ReconcileMatch) int {
	if rankDiff := reconcileReasonRank(a.Reason) - reconcileReasonRank(b.Reason); rankDiff != 0 {
		return rankDiff
	}
	if diff := absInt(a.DayDiff) - absInt(b.DayDiff); diff != 0 {
		return diff
	}
	aAmtDiff := absInt64(a.AmountDiffMinor)
	bAmtDiff := absInt64(b.AmountDiffMinor)
	if aAmtDiff != bAmtDiff {
		if aAmtDiff < bAmtDiff {
			return -1
		}
		return 1
	}
	if a.OverlapScore != b.OverlapScore {
		if a.OverlapScore > b.OverlapScore {
			return -1
		}
		return 1
	}
	if a.ExpenseDate != b.ExpenseDate {
		if a.ExpenseDate > b.ExpenseDate {
			return -1
		}
		return 1
	}
	return strings.Compare(a.ExpenseID, b.ExpenseID)
}

func computeReconcileAmountDiff(candAmt int64, candCurr string, ex ReconcileExisting, exCurr string) int64 {
	if candCurr == exCurr {
		return candAmt - ex.AmountMinor
	}
	if ex.HasOriginalAmount && normalizeUpperCurrency(ex.OriginalCurrency) == candCurr {
		return candAmt - ex.OriginalAmountMinor
	}
	return 0
}

// SuggestRefundParents returns deterministically ranked parent expense candidates for a
// refund/credit candidate. Matches reuse SuggestRefundParent criteria (amount <= parent,
// dayDiff in [-3, +60], merchant overlap >= 0.4) and additionally match on order_id metadata
// even when overlap is lower or the return falls outside [-3, +60] days.
func SuggestRefundParents(cand ReconcileRefundCandidate, existing []ReconcileExisting, maxResults int) []ReconcileRefundParentMatch {
	if cand.AmountMinor <= 0 {
		return nil
	}
	candDate, ok := parseStrictISODate(strings.TrimSpace(cand.RefundDate))
	if !ok {
		return nil
	}
	if maxResults <= 0 {
		maxResults = DefaultMaxRefundParentCandidates
	}
	candTokens := buildTokenSets(matchText(cand.Payee, cand.Description))
	candIDs := normalizeCandidateRefIDs(cand.OrderID, cand.ExternalID)

	matches := make([]ReconcileRefundParentMatch, 0)
	for _, ex := range existing {
		if ex.Deleted || cand.AmountMinor > ex.AmountMinor {
			continue
		}
		exDate, hasExDate := parseStrictISODate(strings.TrimSpace(ex.ExpenseDate))
		dayDiff := 0
		if hasExDate {
			dayDiff = daysBetweenUTC(candDate, exDate)
		}
		overlap := overlapFromSets(candTokens, buildTokenSets(matchText(ex.Payee, ex.Description)))
		orderMatched := matchesOrderID(candIDs, ex.Metadata)

		reason := ""
		if orderMatched {
			reason = RefundParentReasonOrderID
		} else if hasExDate &&
			dayDiff >= RefundParentMinDays &&
			dayDiff <= RefundParentMaxDays &&
			overlap >= DuplicateMinOverlap {
			reason = RefundParentReasonMerchantAmount
		} else {
			continue
		}

		matches = append(matches, ReconcileRefundParentMatch{
			RefundParentMatch: RefundParentMatch{
				ExpenseID:    ex.ExpenseID,
				Payee:        ex.Payee,
				Description:  ex.Description,
				ExpenseDate:  ex.ExpenseDate,
				AmountMinor:  ex.AmountMinor,
				PaidByUserID: ex.PaidByUserID,
				PaidByName:   ex.PaidByName,
				DayDiff:      dayDiff,
				OverlapScore: overlap,
				AmountGap:    ex.AmountMinor - cand.AmountMinor,
			},
			Reason: reason,
		})
	}

	slices.SortFunc(matches, func(a, b ReconcileRefundParentMatch) int {
		aOrder := a.Reason == RefundParentReasonOrderID
		bOrder := b.Reason == RefundParentReasonOrderID
		if aOrder != bOrder {
			if aOrder {
				return -1
			}
			return 1
		}
		return compareRefundParentMatch(a.RefundParentMatch, b.RefundParentMatch)
	})
	if len(matches) > maxResults {
		matches = matches[:maxResults]
	}
	return matches
}

// FindMatchingExistingRefunds matches a refund candidate against active (non-deleted)
// group refunds sharing the same currency, exact amount_minor, and |day_diff| <= 3,
// requiring merchant overlap >= DuplicateMinOverlap against refund description or parent
// payee/description, OR matching parent metadata order_id/external_id/statement_ref.
func FindMatchingExistingRefunds(cand ReconcileRefundCandidate, currency string, refunds []ExistingRefundForMatch, maxResults int) []ExistingRefundMatch {
	if cand.AmountMinor <= 0 {
		return nil
	}
	candDate, ok := parseStrictISODate(strings.TrimSpace(cand.RefundDate))
	if !ok {
		return nil
	}
	candCurr := normalizeUpperCurrency(currency)
	candTokens := buildTokenSets(matchText(cand.Payee, cand.Description))
	candIDs := normalizeCandidateRefIDs(cand.OrderID, cand.ExternalID)

	matches := make([]ExistingRefundMatch, 0)
	for _, rf := range refunds {
		if rf.Deleted || rf.AmountMinor != cand.AmountMinor {
			continue
		}
		rfCurr := normalizeUpperCurrency(rf.Currency)
		if candCurr != "" && rfCurr != "" && rfCurr != candCurr {
			continue
		}
		rfDate, hasRfDate := parseStrictISODate(strings.TrimSpace(rf.RefundDate))
		if !hasRfDate {
			continue
		}
		dayDiff := daysBetweenUTC(candDate, rfDate)
		if absInt(dayDiff) > DuplicateDateWindowDays {
			continue
		}

		overlapDesc := overlapFromSets(candTokens, buildTokenSets(rf.Description))
		overlapParent := overlapFromSets(candTokens, buildTokenSets(matchText(rf.ParentPayee, rf.ParentDescription)))
		bestOverlap := max(overlapDesc, overlapParent)
		orderMatched := matchesOrderID(candIDs, rf.ParentMetadata)

		reason := ""
		if orderMatched {
			reason = DuplicateReasonOrderID
		} else if bestOverlap >= DuplicateMinOverlap {
			reason = DuplicateReasonSimilarExpense
		} else {
			continue
		}

		matches = append(matches, ExistingRefundMatch{
			RefundID:         rf.RefundID,
			ExpenseID:        rf.ExpenseID,
			Description:      rf.Description,
			RefundDate:       rf.RefundDate,
			AmountMinor:      rf.AmountMinor,
			Currency:         rfCurr,
			Status:           rf.Status,
			Mode:             rf.Mode,
			ReceivedByUserID: rf.ReceivedByUserID,
			ReceivedByName:   rf.ReceivedByName,
			Reason:           reason,
			DayDiff:          dayDiff,
			OverlapScore:     bestOverlap,
		})
	}

	slices.SortFunc(matches, func(a, b ExistingRefundMatch) int {
		aOrder := a.Reason == DuplicateReasonOrderID
		bOrder := b.Reason == DuplicateReasonOrderID
		if aOrder != bOrder {
			if aOrder {
				return -1
			}
			return 1
		}
		if diff := absInt(a.DayDiff) - absInt(b.DayDiff); diff != 0 {
			return diff
		}
		if a.OverlapScore != b.OverlapScore {
			if a.OverlapScore > b.OverlapScore {
				return -1
			}
			return 1
		}
		if a.RefundDate != b.RefundDate {
			if a.RefundDate > b.RefundDate {
				return -1
			}
			return 1
		}
		return strings.Compare(a.RefundID, b.RefundID)
	})
	if maxResults > 0 && len(matches) > maxResults {
		matches = matches[:maxResults]
	}
	return matches
}

// MatchRecurringRuleHints matches a debit candidate against active recurring bill rules
// sharing currency, merchant overlap >= DuplicateMinOverlap, exact or near amount, and
// date proximity within ±7 days of next_run_date or matching cadence day-of-month/weekday.
func MatchRecurringRuleHints(cand ReconcileCandidate, rules []RecurringRuleForMatch, maxResults int) []RecurringRuleHint {
	candCurr := normalizeUpperCurrency(cand.Currency)
	if candCurr == "" {
		candCurr = normalizeUpperCurrency(cand.GroupCurrency)
	}
	candDate, ok := parseStrictISODate(strings.TrimSpace(cand.ExpenseDate))
	if !ok || cand.AmountMinor <= 0 {
		return nil
	}
	if maxResults <= 0 {
		maxResults = DefaultMaxRecurringHints
	}
	candTokens := buildTokenSets(matchText(cand.Payee, cand.Description))

	hints := make([]RecurringRuleHint, 0)
	for _, r := range rules {
		if !r.Active {
			continue
		}
		ruleCurr := normalizeUpperCurrency(r.Currency)
		if candCurr != "" && ruleCurr != "" && ruleCurr != candCurr {
			continue
		}
		overlap := overlapFromSets(candTokens, buildTokenSets(matchText(r.Payee, r.Description)))
		if overlap < DuplicateMinOverlap {
			continue
		}
		isExactAmt := cand.AmountMinor == r.AmountMinor
		isNearAmt := withinNearAmountTolerance(cand.AmountMinor, r.AmountMinor)
		if !isExactAmt && !isNearAmt {
			continue
		}

		dateMatched, dayDiff := matchesRecurringSchedule(candDate, r)
		if !dateMatched {
			continue
		}

		reason := recurringHintReasonNear
		if isExactAmt {
			reason = recurringHintReasonExact
		}
		hints = append(hints, RecurringRuleHint{
			RuleID:          r.RuleID,
			Payee:           r.Payee,
			Description:     r.Description,
			AmountMinor:     r.AmountMinor,
			Currency:        ruleCurr,
			Frequency:       r.Frequency,
			DayOfMonth:      r.DayOfMonth,
			NextRunDate:     r.NextRunDate,
			PaidByUserID:    r.PaidByUserID,
			PaidByName:      r.PaidByName,
			MatchReason:     reason,
			AmountDiffMinor: cand.AmountMinor - r.AmountMinor,
			DayDiff:         dayDiff,
			OverlapScore:    overlap,
		})
	}

	slices.SortFunc(hints, func(a, b RecurringRuleHint) int {
		aExact := a.AmountDiffMinor == 0
		bExact := b.AmountDiffMinor == 0
		if aExact != bExact {
			if aExact {
				return -1
			}
			return 1
		}
		if diff := absInt(a.DayDiff) - absInt(b.DayDiff); diff != 0 {
			return diff
		}
		aAmt := absInt64(a.AmountDiffMinor)
		bAmt := absInt64(b.AmountDiffMinor)
		if aAmt != bAmt {
			if aAmt < bAmt {
				return -1
			}
			return 1
		}
		if a.OverlapScore != b.OverlapScore {
			if a.OverlapScore > b.OverlapScore {
				return -1
			}
			return 1
		}
		return strings.Compare(a.RuleID, b.RuleID)
	})
	if len(hints) > maxResults {
		hints = hints[:maxResults]
	}
	return hints
}

func matchesRecurringSchedule(candDate time.Time, r RecurringRuleForMatch) (bool, int) {
	nextDate, hasNext := parseStrictISODate(strings.TrimSpace(r.NextRunDate))
	dayDiff := 0
	if hasNext {
		dayDiff = daysBetweenUTC(candDate, nextDate)
		if absInt(dayDiff) <= ReconcileRecurringDateWindowDays {
			return true, dayDiff
		}
	}

	freq, err := ValidateRecurringFrequency(r.Frequency)
	if err != nil {
		freq = RecurringFrequencyMonthly
	}
	switch freq {
	case RecurringFrequencyWeekly:
		if hasNext && candDate.Weekday() == nextDate.Weekday() {
			return true, dayDiff
		}
	case RecurringFrequencyBiweekly:
		if hasNext && candDate.Weekday() == nextDate.Weekday() && absInt(dayDiff)%14 == 0 {
			return true, dayDiff
		}
	case RecurringFrequencyMonthly:
		anchor := r.DayOfMonth
		if anchor < 1 {
			anchor = 1
		}
		lastDay := time.Date(candDate.Year(), candDate.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
		if anchor > lastDay {
			anchor = lastDay
		}
		if candDate.Day() == anchor {
			return true, dayDiff
		}
	case RecurringFrequencyQuarterly:
		if hasNext {
			monthDiff := (candDate.Year()-nextDate.Year())*12 + int(candDate.Month()-nextDate.Month())
			if monthDiff%3 != 0 {
				return false, dayDiff
			}
		}
		anchor := r.DayOfMonth
		if anchor < 1 {
			anchor = 1
		}
		lastDay := time.Date(candDate.Year(), candDate.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
		if anchor > lastDay {
			anchor = lastDay
		}
		if candDate.Day() == anchor {
			return true, dayDiff
		}
	case RecurringFrequencyYearly:
		if hasNext && candDate.Month() == nextDate.Month() {
			anchor := r.DayOfMonth
			if anchor < 1 {
				anchor = nextDate.Day()
			}
			lastDay := time.Date(candDate.Year(), candDate.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
			if anchor > lastDay {
				anchor = lastDay
			}
			if candDate.Day() == anchor {
				return true, dayDiff
			}
		}
	}
	return false, dayDiff
}

func normalizeUpperCurrency(raw string) string {
	return strings.ToUpper(strings.TrimSpace(raw))
}

func normalizeCandidateRefIDs(orderID, externalID string) []string {
	var out []string
	seen := make(map[string]struct{}, 2)
	for _, raw := range []string{orderID, externalID} {
		norm := strings.ToLower(strings.TrimSpace(raw))
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}

func matchesOrderID(candIDs []string, metadata map[string]string) bool {
	if len(candIDs) == 0 || len(metadata) == 0 {
		return false
	}
	for k, v := range metadata {
		key := strings.ToLower(strings.TrimSpace(k))
		if key != "order_id" && key != "external_id" && key != "statement_ref" {
			continue
		}
		val := strings.ToLower(strings.TrimSpace(v))
		if val == "" {
			continue
		}
		if slices.Contains(candIDs, val) {
			return true
		}
	}
	return false
}

func withinNearAmountTolerance(a, b int64) bool {
	if a <= 0 || b <= 0 || a == b {
		return false
	}
	larger := max(a, b)
	diff := absInt64(a - b)
	// Overflow-safe computation of 15% of larger.
	pctTol := (larger/100)*ReconcileNearAmountMaxPct + ((larger%100)*ReconcileNearAmountMaxPct)/100
	tol := max(ReconcileNearAmountMinMinor, pctTol)
	return diff <= tol
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
