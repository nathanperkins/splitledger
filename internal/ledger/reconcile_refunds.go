package ledger

import (
	"slices"
	"strings"
)

const (
	// DuplicateReasonPendingRefund marks a soft match against an active pending refund
	// sharing currency, exact amount_minor, merchant overlap >= DuplicateMinOverlap, and
	// a posting date offset in [PendingRefundMatchMinDays, PendingRefundMatchMaxDays].
	DuplicateReasonPendingRefund = "pending_refund_match"

	// PendingRefundMatchMinDays is the inclusive lower bound (days: candDate - rfDate)
	// when matching a statement credit against an existing pending refund.
	PendingRefundMatchMinDays = -3
	// PendingRefundMatchMaxDays is the inclusive upper bound (days: candDate - rfDate)
	// when matching a statement credit against an existing pending refund.
	PendingRefundMatchMaxDays = 60
)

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
// group refunds sharing the same currency and exact amount_minor:
//  1. order_id_match: parent metadata matches order_id/external_id/statement_ref regardless of date.
//  2. pending_refund_match: pending refund with dayDiff in [-3, +60] and overlap >= DuplicateMinOverlap.
//  3. similar_expense: confirmed/other refund with |dayDiff| <= 3 and overlap >= DuplicateMinOverlap.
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
		dayDiff := 0
		if hasRfDate {
			dayDiff = daysBetweenUTC(candDate, rfDate)
		}

		overlapDesc := overlapFromSets(candTokens, buildTokenSets(rf.Description))
		overlapParent := overlapFromSets(candTokens, buildTokenSets(matchText(rf.ParentPayee, rf.ParentDescription)))
		bestOverlap := max(overlapDesc, overlapParent)
		orderMatched := matchesOrderID(candIDs, rf.ParentMetadata)

		reason := ""
		isPending := strings.EqualFold(strings.TrimSpace(rf.Status), string(RefundPending))
		switch {
		case orderMatched:
			reason = DuplicateReasonOrderID
		case isPending && hasRfDate && dayDiff >= PendingRefundMatchMinDays && dayDiff <= PendingRefundMatchMaxDays && bestOverlap >= DuplicateMinOverlap:
			reason = DuplicateReasonPendingRefund
		case hasRfDate && absInt(dayDiff) <= DuplicateDateWindowDays && bestOverlap >= DuplicateMinOverlap:
			reason = DuplicateReasonSimilarExpense
		default:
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
		aPending := strings.EqualFold(strings.TrimSpace(a.Status), string(RefundPending))
		bPending := strings.EqualFold(strings.TrimSpace(b.Status), string(RefundPending))
		if aPending != bPending {
			if aPending {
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
