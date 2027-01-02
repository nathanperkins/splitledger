package api

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

const (
	mcpDuplicateKindDebit  = "debit"
	mcpDuplicateKindRefund = "refund"
	maxMCPRefIDRunes       = 128
)

func validateMCPDuplicateKind(raw string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	switch norm {
	case "", mcpDuplicateKindDebit:
		return mcpDuplicateKindDebit, nil
	case mcpDuplicateKindRefund:
		return mcpDuplicateKindRefund, nil
	default:
		return "", fmt.Errorf("invalid kind %q (must be \"debit\" or \"refund\")", raw)
	}
}

func validateMCPRefID(raw, field string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if utf8.RuneCountInString(trimmed) > maxMCPRefIDRunes {
		return "", fmt.Errorf("%s cannot exceed %d characters", field, maxMCPRefIDRunes)
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("%s must not contain control characters", field)
		}
	}
	return trimmed, nil
}

type mcpReconcileContext struct {
	groupID           string
	groupCurr         string
	publicURL         string
	now               time.Time
	members           groupMembersData
	win               *mcpVisibilityWindow
	activeExpByID     map[string]sqlc.Expense
	metaByExpID       map[string]map[string]string
	visibleByID       map[string]bool
	refundVisibleByID map[string]bool
	refundCountByExp  map[string]int
	reconcileExisting []ledger.ReconcileExisting
	existingRefunds   []ledger.ExistingRefundForMatch
	recurringRules    []ledger.RecurringRuleForMatch
}

func (s *server) loadMCPReconcileContextTx(
	ctx context.Context,
	q *sqlc.Queries,
	group sqlc.Group,
	groupCurr string,
	members groupMembersData,
	win *mcpVisibilityWindow,
	now time.Time,
) (*mcpReconcileContext, error) {
	activeExps, err := q.ListGroupActiveExpenses(ctx, group.ID)
	if err != nil {
		return nil, err
	}
	splitRows, err := q.ListGroupExpenseSplits(ctx, group.ID)
	if err != nil {
		return nil, err
	}
	groupRefunds, err := q.ListGroupRefunds(ctx, group.ID)
	if err != nil {
		return nil, err
	}
	ruleRows, err := q.ListGroupRecurringRules(ctx, group.ID)
	if err != nil {
		return nil, err
	}

	splitsByExp := make(map[string][]sqlc.ExpenseSplit, len(activeExps))
	for _, sp := range splitRows {
		splitsByExp[sp.ExpenseID] = append(splitsByExp[sp.ExpenseID], sp)
	}

	activeExpByID := make(map[string]sqlc.Expense, len(activeExps))
	visibleByID := make(map[string]bool, len(activeExps))
	metaByExpID := make(map[string]map[string]string, len(activeExps))
	reconcileExisting := make([]ledger.ReconcileExisting, 0, len(activeExps))
	for _, ex := range activeExps {
		activeExpByID[ex.ID] = ex
		visibleByID[ex.ID] = win.IsExpenseVisible(ex, splitsByExp[ex.ID])
		meta := parseMetadataJSON(ex.MetadataJson)
		metaByExpID[ex.ID] = meta

		exCurr := strings.TrimSpace(ex.Currency)
		if exCurr == "" {
			exCurr = groupCurr
		}
		hasOrig := ex.OriginalAmountMinor.Valid && strings.TrimSpace(ex.OriginalCurrency.String) != ""
		reconcileExisting = append(reconcileExisting, ledger.ReconcileExisting{
			DuplicateExisting: ledger.DuplicateExisting{
				ExpenseID:         ex.ID,
				Payee:             ex.Payee,
				Description:       ex.Description,
				ExpenseDate:       ex.ExpenseDate,
				AmountMinor:       ex.AmountMinor,
				PaidByUserID:      ex.PaidByUserID,
				PaidByName:        members.Names[ex.PaidByUserID],
				ImportFingerprint: ex.ImportFingerprint.String,
			},
			Currency:            exCurr,
			OriginalAmountMinor: ex.OriginalAmountMinor.Int64,
			OriginalCurrency:    ex.OriginalCurrency.String,
			HasOriginalAmount:   hasOrig,
			Metadata:            meta,
		})
	}

	refundCountByExp := make(map[string]int, len(groupRefunds))
	refundVisibleByID := make(map[string]bool, len(groupRefunds))
	existingRefunds := make([]ledger.ExistingRefundForMatch, 0, len(groupRefunds))
	for _, rf := range groupRefunds {
		if rf.DeletedAt.Valid {
			continue
		}
		parent, hasParent := activeExpByID[rf.ExpenseID]
		if !hasParent {
			continue
		}
		// Section 7.6: refund visibility requires both the refund itself AND its parent
		// expense to be visible so parent payee/description/metadata and hidden refund
		// counts never leak (e.g. when a settled expense is lifted back into open cycle).
		isVisible := win.IsRefundVisible(rf, nil) && visibleByID[rf.ExpenseID]
		refundVisibleByID[rf.ID] = isVisible
		if isVisible {
			refundCountByExp[rf.ExpenseID]++
		}

		rfCurr := strings.TrimSpace(rf.Currency)
		if rfCurr == "" {
			rfCurr = groupCurr
		}
		existingRefunds = append(existingRefunds, ledger.ExistingRefundForMatch{
			RefundID:          rf.ID,
			ExpenseID:         rf.ExpenseID,
			Description:       rf.Description,
			RefundDate:        rf.RefundDate,
			AmountMinor:       rf.AmountMinor,
			Currency:          rfCurr,
			Status:            rf.Status,
			Mode:              rf.Mode,
			ReceivedByUserID:  rf.ReceivedByUserID,
			ReceivedByName:    members.Names[rf.ReceivedByUserID],
			ParentPayee:       parent.Payee,
			ParentDescription: parent.Description,
			ParentMetadata:    metaByExpID[rf.ExpenseID],
		})
	}

	recurringRules := make([]ledger.RecurringRuleForMatch, 0, len(ruleRows))
	for _, rr := range ruleRows {
		if rr.Active != 1 {
			continue
		}
		rrCurr := strings.TrimSpace(rr.Currency)
		if rrCurr == "" {
			rrCurr = groupCurr
		}
		recurringRules = append(recurringRules, ledger.RecurringRuleForMatch{
			RuleID:        rr.ID,
			Payee:         rr.Payee,
			Description:   rr.Description,
			AmountMinor:   rr.AmountMinor,
			Currency:      rrCurr,
			Frequency:     rr.Frequency,
			IntervalCount: int(rr.IntervalCount),
			IntervalUnit:  rr.IntervalUnit,
			DayOfMonth:    int(rr.DayOfMonth),
			NextRunDate:   rr.NextRunDate,
			PaidByUserID:  rr.PaidByUserID,
			PaidByName:    members.Names[rr.PaidByUserID],
			Active:        true,
		})
	}

	return &mcpReconcileContext{
		groupID:           group.ID,
		groupCurr:         groupCurr,
		publicURL:         s.publicURL,
		now:               now,
		members:           members,
		win:               win,
		activeExpByID:     activeExpByID,
		metaByExpID:       metaByExpID,
		visibleByID:       visibleByID,
		refundVisibleByID: refundVisibleByID,
		refundCountByExp:  refundCountByExp,
		reconcileExisting: reconcileExisting,
		existingRefunds:   existingRefunds,
		recurringRules:    recurringRules,
	}, nil
}

func (rctx *mcpReconcileContext) evaluateDebit(
	payee, desc, expDate, curr string,
	amountMinor int64,
	orderID, externalID, excludeID string,
) (matches []map[string]any, fingerprint string, recurringHints []map[string]any) {
	if curr == rctx.groupCurr {
		fingerprint = ledger.ExpenseFingerprint(expDate, amountMinor, expenseMatchKey(payee, desc))
	}

	// Never pass ExcludeExpenseID into domain matching so out-of-window entries are redacted
	// before exclusion (preventing callers from probing hidden expense existence).
	cand := ledger.ReconcileCandidate{
		Payee:         payee,
		Description:   desc,
		ExpenseDate:   expDate,
		AmountMinor:   amountMinor,
		Currency:      curr,
		GroupCurrency: rctx.groupCurr,
		Fingerprint:   fingerprint,
		OrderID:       orderID,
		ExternalID:    externalID,
	}
	rawMatches := ledger.FindReconciliationMatches(cand, rctx.reconcileExisting, maxDuplicateMatches)

	matches = make([]map[string]any, 0, len(rawMatches))
	for _, m := range rawMatches {
		if !rctx.visibleByID[m.ExpenseID] {
			matches = append(matches, map[string]any{
				"outside_mcp_window": true,
			})
			continue
		}
		if excludeID != "" && m.ExpenseID == excludeID {
			continue
		}
		matches = append(matches, rctx.formatVisibleMatch(m, curr))
	}

	rawHints := ledger.MatchRecurringRuleHints(cand, rctx.recurringRules, ledger.DefaultMaxRecurringHints)
	if len(rawHints) > 0 {
		recurringHints = make([]map[string]any, 0, len(rawHints))
		for _, h := range rawHints {
			entry := map[string]any{
				"rule_id":          h.RuleID,
				"payee":            h.Payee,
				"description":      h.Description,
				"amount_minor":     h.AmountMinor,
				"currency":         h.Currency,
				"amount_formatted": formatMCPMoney(h.AmountMinor, h.Currency),
				"frequency":        h.Frequency,
				"interval_count":   h.IntervalCount,
				"interval_unit":    h.IntervalUnit,
				"day_of_month":     h.DayOfMonth,
				"next_run_date":    h.NextRunDate,
				"paid_by_user_id":  h.PaidByUserID,
				"paid_by_name":     h.PaidByName,
				"match_reason":     h.MatchReason,
				"day_diff":         h.DayDiff,
				"overlap_score":    h.OverlapScore,
				"url":              mcpRecurringRuleURL(rctx.publicURL, rctx.groupID, h.RuleID),
			}
			if h.AmountDiffMinor != 0 {
				entry["amount_diff_minor"] = h.AmountDiffMinor
				entry["amount_diff_formatted"] = formatMCPSignedMoney(h.AmountDiffMinor, h.Currency)
			}
			recurringHints = append(recurringHints, entry)
		}
	}
	return matches, fingerprint, recurringHints
}

func (rctx *mcpReconcileContext) formatVisibleMatch(m ledger.ReconcileMatch, candCurr string) map[string]any {
	exp := rctx.activeExpByID[m.ExpenseID]
	exCurr := m.Currency
	if exCurr == "" {
		exCurr = rctx.groupCurr
	}
	entry := map[string]any{
		"expense_id":       m.ExpenseID,
		"payee":            m.Payee,
		"description":      m.Description,
		"metadata":         nonNilMetadata(rctx.metaByExpID[m.ExpenseID]),
		"expense_date":     m.ExpenseDate,
		"amount_minor":     m.AmountMinor,
		"currency":         exCurr,
		"amount_formatted": formatMCPMoney(m.AmountMinor, exCurr),
		"paid_by_user_id":  m.PaidByUserID,
		"paid_by_name":     m.PaidByName,
		"split_mode":       exp.SplitMode,
		"refund_count":     rctx.refundCountByExp[m.ExpenseID],
		"reason":           m.Reason,
		"reason_label":     formatDuplicateReasonLabel(m.Reason, m.DayDiff),
		"day_diff":         m.DayDiff,
		"overlap_score":    m.OverlapScore,
		"url":              mcpExpenseURL(rctx.publicURL, rctx.groupID, m.ExpenseID),
	}
	if exp.RecurringRuleID.Valid && strings.TrimSpace(exp.RecurringRuleID.String) != "" {
		entry["recurring_rule_id"] = exp.RecurringRuleID.String
	}
	if m.HasOriginalAmount && m.OriginalCurrency != "" {
		entry["original_amount_minor"] = m.OriginalAmountMinor
		entry["original_currency"] = m.OriginalCurrency
		entry["original_amount_formatted"] = formatMCPMoney(m.OriginalAmountMinor, m.OriginalCurrency)
	}
	if m.AmountDiffMinor != 0 {
		diffCurr := candCurr
		if diffCurr == "" {
			diffCurr = exCurr
		}
		entry["amount_diff_minor"] = m.AmountDiffMinor
		entry["amount_diff_formatted"] = formatMCPSignedMoney(m.AmountDiffMinor, diffCurr)
	}
	return entry
}

func (rctx *mcpReconcileContext) evaluateRefund(
	payee, desc, refundDate, curr string,
	amountMinor int64,
	orderID, externalID, excludeID string,
) (existingMatches []map[string]any, parentCandidates []map[string]any) {
	cand := ledger.ReconcileRefundCandidate{
		Payee:       payee,
		Description: desc,
		RefundDate:  refundDate,
		AmountMinor: amountMinor,
		OrderID:     orderID,
		ExternalID:  externalID,
	}

	rawExisting := ledger.FindMatchingExistingRefunds(cand, curr, rctx.existingRefunds, maxDuplicateMatches)
	existingMatches = make([]map[string]any, 0, len(rawExisting))
	for _, rm := range rawExisting {
		if !rctx.refundVisibleByID[rm.RefundID] || !rctx.visibleByID[rm.ExpenseID] {
			existingMatches = append(existingMatches, map[string]any{
				"outside_mcp_window": true,
			})
			continue
		}
		parent := rctx.activeExpByID[rm.ExpenseID]
		entry := map[string]any{
			"refund_id":           rm.RefundID,
			"expense_id":          rm.ExpenseID,
			"parent_payee":        parent.Payee,
			"description":         rm.Description,
			"refund_date":         rm.RefundDate,
			"amount_minor":        rm.AmountMinor,
			"currency":            rm.Currency,
			"amount_formatted":    formatMCPMoney(rm.AmountMinor, rm.Currency),
			"status":              rm.Status,
			"mode":                rm.Mode,
			"received_by_user_id": rm.ReceivedByUserID,
			"received_by_name":    rm.ReceivedByName,
			"reason":              rm.Reason,
			"reason_label":        formatDuplicateReasonLabel(rm.Reason, rm.DayDiff),
			"day_diff":            rm.DayDiff,
			"overlap_score":       rm.OverlapScore,
			"url":                 mcpExpenseURL(rctx.publicURL, rctx.groupID, rm.ExpenseID),
		}
		if rm.Status == string(ledger.RefundPending) {
			if ageDays := computePendingRefundAgeDays(rm.RefundDate, rctx.now); ageDays != nil {
				entry["age_days"] = *ageDays
			}
		}
		existingMatches = append(existingMatches, entry)
	}

	rawParents := ledger.SuggestRefundParents(cand, rctx.reconcileExisting, ledger.DefaultMaxRefundParentCandidates)
	parentCandidates = make([]map[string]any, 0, len(rawParents))
	for _, p := range rawParents {
		if !rctx.visibleByID[p.ExpenseID] {
			parentCandidates = append(parentCandidates, map[string]any{
				"outside_mcp_window": true,
			})
			continue
		}
		if excludeID != "" && p.ExpenseID == excludeID {
			continue
		}
		parent := rctx.activeExpByID[p.ExpenseID]
		parentCurr := strings.TrimSpace(parent.Currency)
		if parentCurr == "" {
			parentCurr = rctx.groupCurr
		}
		entry := map[string]any{
			"expense_id":           p.ExpenseID,
			"payee":                p.Payee,
			"description":          p.Description,
			"metadata":             nonNilMetadata(rctx.metaByExpID[p.ExpenseID]),
			"expense_date":         p.ExpenseDate,
			"amount_minor":         p.AmountMinor,
			"currency":             parentCurr,
			"amount_formatted":     formatMCPMoney(p.AmountMinor, parentCurr),
			"amount_gap_minor":     p.AmountGap,
			"amount_gap_formatted": formatMCPMoney(p.AmountGap, parentCurr),
			"paid_by_user_id":      p.PaidByUserID,
			"paid_by_name":         p.PaidByName,
			"split_mode":           parent.SplitMode,
			"refund_count":         rctx.refundCountByExp[p.ExpenseID],
			"reason":               p.Reason,
			"reason_label":         formatRefundParentReasonLabel(p.Reason, p.DayDiff),
			"day_diff":             p.DayDiff,
			"overlap_score":        p.OverlapScore,
			"url":                  mcpExpenseURL(rctx.publicURL, rctx.groupID, p.ExpenseID),
		}
		if parent.RecurringRuleID.Valid && strings.TrimSpace(parent.RecurringRuleID.String) != "" {
			entry["recurring_rule_id"] = parent.RecurringRuleID.String
		}
		parentCandidates = append(parentCandidates, entry)
	}
	return existingMatches, parentCandidates
}

func formatRefundParentReasonLabel(reason string, dayDiff int) string {
	if reason == ledger.RefundParentReasonOrderID {
		return "Order ID match"
	}
	if dayDiff == 0 {
		return "Same date, eligible parent"
	}
	if dayDiff == 1 {
		return "1 day after purchase"
	}
	if dayDiff > 1 {
		return fmt.Sprintf("%d days after purchase", dayDiff)
	}
	return fmt.Sprintf("%d days before purchase", -dayDiff)
}
