package api

import (
	"math/big"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

// SpendingSharedPersonalDTO breaks down spending totals between shared expenses and
// personal expenses (split_mode == "personal" or exactly one member with non-zero
// owed_minor, regardless of who paid) in exact integer minor units.
// Reusable across Tags (#351), Insights (#355), and future analytics views.
type SpendingSharedPersonalDTO struct {
	SharedGrossMinor              int64 `json:"shared_gross_minor"`
	SharedConfirmedRefundsMinor   int64 `json:"shared_confirmed_refunds_minor"`
	SharedNetMinor                int64 `json:"shared_net_minor"`
	SharedPendingRefundsMinor     int64 `json:"shared_pending_refunds_minor"`
	PersonalGrossMinor            int64 `json:"personal_gross_minor"`
	PersonalConfirmedRefundsMinor int64 `json:"personal_confirmed_refunds_minor"`
	PersonalNetMinor              int64 `json:"personal_net_minor"`
	PersonalPendingRefundsMinor   int64 `json:"personal_pending_refunds_minor"`
}

// SpendingMemberShareDTO reports a single member's spending share using exact integer minor units
// (owed_minor minus CreditedByUser[userID], split across shared and personal expenses).
// Reusable across Tags (#351), Insights (#355), and future analytics views.
type SpendingMemberShareDTO struct {
	UserID                string `json:"user_id"`
	Name                  string `json:"name"`
	GrossSpendMinor       int64  `json:"gross_spend_minor"`
	ConfirmedRefundsMinor int64  `json:"confirmed_refunds_minor"`
	NetSpendMinor         int64  `json:"net_spend_minor"`
	PendingRefundsMinor   int64  `json:"pending_refunds_minor"`
	SharedNetMinor        int64  `json:"shared_net_minor"`
	PersonalNetMinor      int64  `json:"personal_net_minor"`
}

func accumulateSharedPersonalExpense(sp *SpendingSharedPersonalDTO, isPersonal bool, amountMinor int64) {
	if isPersonal {
		sp.PersonalGrossMinor += amountMinor
	} else {
		sp.SharedGrossMinor += amountMinor
	}
}

func accumulateSharedPersonalRefund(sp *SpendingSharedPersonalDTO, isPersonal bool, refundStatus string, amountMinor int64) {
	if refundStatus == string(ledger.RefundConfirmed) {
		if isPersonal {
			sp.PersonalConfirmedRefundsMinor += amountMinor
		} else {
			sp.SharedConfirmedRefundsMinor += amountMinor
		}
	} else if refundStatus == string(ledger.RefundPending) {
		if isPersonal {
			sp.PersonalPendingRefundsMinor += amountMinor
		} else {
			sp.SharedPendingRefundsMinor += amountMinor
		}
	}
}

func finalizeSharedPersonal(sp *SpendingSharedPersonalDTO) {
	sp.SharedNetMinor = sp.SharedGrossMinor - sp.SharedConfirmedRefundsMinor
	sp.PersonalNetMinor = sp.PersonalGrossMinor - sp.PersonalConfirmedRefundsMinor
}

// isPersonalSpendingExpense reports whether exp is personal in spending analytics,
// budgets, and semantic MCP filters: either explicitly stored as split_mode="personal"
// OR having exactly one member bearing a non-zero owed_minor share (regardless of who paid).
// When owedByUser is empty/nil (e.g. synthetic unit tests without splits), it falls back
// to exp.SplitMode == "personal".
func isPersonalSpendingExpense(exp sqlc.Expense, owedByUser map[string]int64) bool {
	if exp.SplitMode == string(ledger.SplitPersonal) {
		return true
	}
	nonZero := 0
	for _, owed := range owedByUser {
		if owed != 0 {
			nonZero++
			if nonZero > 1 {
				return false
			}
		}
	}
	return nonZero == 1
}

// isPersonalExpenseSplits is the []sqlc.ExpenseSplit equivalent of isPersonalSpendingExpense
// for callers holding raw split rows (such as MCP search_expenses).
func isPersonalExpenseSplits(splitMode string, splitRows []sqlc.ExpenseSplit) bool {
	if splitMode == string(ledger.SplitPersonal) {
		return true
	}
	nonZero := 0
	for _, sp := range splitRows {
		if sp.OwedMinor != 0 {
			nonZero++
			if nonZero > 1 {
				return false
			}
		}
	}
	return nonZero == 1
}

const (
	maxTopMerchants            = 8
	unknownMerchantKey         = "unknown"
	unknownMerchantDisplayName = "Unknown"
)

// SpendingFixedVariableDTO breaks down spending totals between fixed expenses
// (linked to a recurring rule) and variable expenses in exact integer minor units.
type SpendingFixedVariableDTO struct {
	FixedGrossMinor               int64 `json:"fixed_gross_minor"`
	FixedConfirmedRefundsMinor    int64 `json:"fixed_confirmed_refunds_minor"`
	FixedNetMinor                 int64 `json:"fixed_net_minor"`
	FixedPendingRefundsMinor      int64 `json:"fixed_pending_refunds_minor"`
	VariableGrossMinor            int64 `json:"variable_gross_minor"`
	VariableConfirmedRefundsMinor int64 `json:"variable_confirmed_refunds_minor"`
	VariableNetMinor              int64 `json:"variable_net_minor"`
	VariablePendingRefundsMinor   int64 `json:"variable_pending_refunds_minor"`
}

// SpendingMerchantDTO aggregates spending and refund totals for a normalized merchant key.
type SpendingMerchantDTO struct {
	MerchantKey           string `json:"merchant_key"`
	DisplayName           string `json:"display_name"`
	GrossSpendMinor       int64  `json:"gross_spend_minor"`
	ConfirmedRefundsMinor int64  `json:"confirmed_refunds_minor"`
	NetSpendMinor         int64  `json:"net_spend_minor"`
	PendingRefundsMinor   int64  `json:"pending_refunds_minor"`
	VisitCount            int    `json:"visit_count"`
	RefundCount           int    `json:"refund_count"`
	AvgExpenseMinor       int64  `json:"avg_expense_minor"`
}

func isRecurringExpense(exp sqlc.Expense) bool {
	return exp.RecurringRuleID.Valid && strings.TrimSpace(exp.RecurringRuleID.String) != ""
}

func accumulateFixedVariableExpense(fv *SpendingFixedVariableDTO, isFixed bool, amountMinor int64) {
	if isFixed {
		fv.FixedGrossMinor += amountMinor
	} else {
		fv.VariableGrossMinor += amountMinor
	}
}

func accumulateFixedVariableRefund(fv *SpendingFixedVariableDTO, isFixed bool, refundStatus string, amountMinor int64) {
	if refundStatus == string(ledger.RefundConfirmed) {
		if isFixed {
			fv.FixedConfirmedRefundsMinor += amountMinor
		} else {
			fv.VariableConfirmedRefundsMinor += amountMinor
		}
	} else if refundStatus == string(ledger.RefundPending) {
		if isFixed {
			fv.FixedPendingRefundsMinor += amountMinor
		} else {
			fv.VariablePendingRefundsMinor += amountMinor
		}
	}
}

func finalizeFixedVariable(fv *SpendingFixedVariableDTO) {
	fv.FixedNetMinor = fv.FixedGrossMinor - fv.FixedConfirmedRefundsMinor
	fv.VariableNetMinor = fv.VariableGrossMinor - fv.VariableConfirmedRefundsMinor
}

// roundHalfAwayFromZeroDiv divides numerator by denominator using exact big.Int arithmetic
// with half-away-from-zero rounding. Returns 0 when denominator <= 0.
func roundHalfAwayFromZeroDiv(numerator, denominator int64) int64 {
	if denominator <= 0 {
		return 0
	}
	neg := numerator < 0
	num := new(big.Int).Abs(big.NewInt(numerator))
	den := big.NewInt(denominator)
	q, r := new(big.Int).QuoRem(num, den, new(big.Int))
	if new(big.Int).Lsh(r, 1).Cmp(den) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if neg {
		q.Neg(q)
	}
	return q.Int64()
}

// resolveMerchantIdentity returns (merchantKey, displayName, fromPayee) for a row.
// Prefers non-empty payee over description, normalizing via ledger.NormalizeMerchantKey.
// If NormalizeMerchantKey returns "" (e.g., punctuation-only), falls back deterministically
// to strings.ToLower(strings.TrimSpace(raw)) so distinct symbol labels stay distinct, or
// "unknown" when both payee and description are blank.
func resolveMerchantIdentity(payee, description string) (string, string, bool) {
	p := strings.TrimSpace(payee)
	d := strings.TrimSpace(description)
	raw := p
	fromPayee := p != ""
	if raw == "" {
		raw = d
	}
	if raw == "" {
		return unknownMerchantKey, unknownMerchantDisplayName, false
	}
	key := ledger.NormalizeMerchantKey(raw)
	if key == "" {
		key = strings.ToLower(raw)
	}
	return key, raw, fromPayee
}

type merchantAggEntry struct {
	key           string
	gross         int64
	confirmed     int64
	pending       int64
	visitCount    int
	refundCount   int
	expPayeeNames map[string]int
	expDescNames  map[string]int
	refPayeeNames map[string]int
	refDescNames  map[string]int
}

func recordMerchantName(m *map[string]int, name string) {
	if name == "" {
		return
	}
	if *m == nil {
		*m = make(map[string]int)
	}
	(*m)[name]++
}

func pickPreferredMerchantName(counts map[string]int) string {
	var best string
	bestCount := -1
	bestLen := 0
	for name, count := range counts {
		nameLen := utf8.RuneCountInString(name)
		if best == "" || count > bestCount {
			best = name
			bestCount = count
			bestLen = nameLen
			continue
		}
		if count < bestCount {
			continue
		}
		if nameLen < bestLen {
			best = name
			bestLen = nameLen
			continue
		}
		if nameLen > bestLen {
			continue
		}
		lowBest := strings.ToLower(best)
		lowName := strings.ToLower(name)
		if lowName < lowBest || (lowName == lowBest && name < best) {
			best = name
		}
	}
	return best
}

func (e *merchantAggEntry) displayName() string {
	if len(e.expPayeeNames) > 0 {
		return pickPreferredMerchantName(e.expPayeeNames)
	}
	if len(e.expDescNames) > 0 {
		return pickPreferredMerchantName(e.expDescNames)
	}
	if len(e.refPayeeNames) > 0 {
		return pickPreferredMerchantName(e.refPayeeNames)
	}
	if len(e.refDescNames) > 0 {
		return pickPreferredMerchantName(e.refDescNames)
	}
	return unknownMerchantDisplayName
}

func ensureMerchantAgg(agg map[string]*merchantAggEntry, key string) *merchantAggEntry {
	entry, ok := agg[key]
	if !ok {
		entry = &merchantAggEntry{key: key}
		agg[key] = entry
	}
	return entry
}

func finalizeTopMerchants(agg map[string]*merchantAggEntry) []SpendingMerchantDTO {
	out := make([]SpendingMerchantDTO, 0, len(agg))
	for _, entry := range agg {
		var avg int64
		if entry.visitCount > 0 {
			avg = roundHalfAwayFromZeroDiv(entry.gross, int64(entry.visitCount))
		}
		out = append(out, SpendingMerchantDTO{
			MerchantKey:           entry.key,
			DisplayName:           entry.displayName(),
			GrossSpendMinor:       entry.gross,
			ConfirmedRefundsMinor: entry.confirmed,
			NetSpendMinor:         entry.gross - entry.confirmed,
			PendingRefundsMinor:   entry.pending,
			VisitCount:            entry.visitCount,
			RefundCount:           entry.refundCount,
			AvgExpenseMinor:       avg,
		})
	}
	slices.SortFunc(out, func(a, b SpendingMerchantDTO) int {
		if a.NetSpendMinor != b.NetSpendMinor {
			if a.NetSpendMinor > b.NetSpendMinor {
				return -1
			}
			return 1
		}
		if a.VisitCount != b.VisitCount {
			return b.VisitCount - a.VisitCount
		}
		lowA := strings.ToLower(a.DisplayName)
		lowB := strings.ToLower(b.DisplayName)
		if lowA != lowB {
			return strings.Compare(lowA, lowB)
		}
		if a.DisplayName != b.DisplayName {
			return strings.Compare(a.DisplayName, b.DisplayName)
		}
		return strings.Compare(a.MerchantKey, b.MerchantKey)
	})
	if len(out) > maxTopMerchants {
		out = out[:maxTopMerchants]
	}
	return out
}

func ensureMemberShare(byMember map[string]*SpendingMemberShareDTO, userID string, memberNames map[string]string) *SpendingMemberShareDTO {
	entry, ok := byMember[userID]
	if !ok {
		name := ""
		if memberNames != nil {
			name = strings.TrimSpace(memberNames[userID])
		}
		if name == "" {
			name = "Former member"
		}
		entry = &SpendingMemberShareDTO{
			UserID: userID,
			Name:   name,
		}
		byMember[userID] = entry
	}
	return entry
}

func accumulateExpenseMembers(
	byMember map[string]*SpendingMemberShareDTO,
	owedByUser map[string]int64,
	isPersonal bool,
	scope SpendingScope,
	callerID string,
	memberNames map[string]string,
) {
	addFor := func(userID string, owed int64) {
		if owed == 0 {
			return
		}
		entry := ensureMemberShare(byMember, userID, memberNames)
		entry.GrossSpendMinor += owed
		if isPersonal {
			entry.PersonalNetMinor += owed
		} else {
			entry.SharedNetMinor += owed
		}
	}
	if scope == SpendingScopeMyShare {
		addFor(callerID, owedByUser[callerID])
		return
	}
	for userID, owed := range owedByUser {
		addFor(userID, owed)
	}
}

func accumulateRefundMembers(
	byMember map[string]*SpendingMemberShareDTO,
	creditedByUser map[string]int64,
	isPersonal bool,
	refundStatus string,
	scope SpendingScope,
	callerID string,
	memberNames map[string]string,
) {
	if refundStatus != string(ledger.RefundConfirmed) && refundStatus != string(ledger.RefundPending) {
		return
	}
	addFor := func(userID string, credited int64) {
		if credited == 0 {
			return
		}
		entry := ensureMemberShare(byMember, userID, memberNames)
		if refundStatus == string(ledger.RefundConfirmed) {
			entry.ConfirmedRefundsMinor += credited
			if isPersonal {
				entry.PersonalNetMinor -= credited
			} else {
				entry.SharedNetMinor -= credited
			}
		} else {
			entry.PendingRefundsMinor += credited
		}
	}
	if scope == SpendingScopeMyShare {
		// Always credit the member whose spend was refunded (CreditedByUser), not who received the payout.
		addFor(callerID, creditedByUser[callerID])
		return
	}
	for userID, credited := range creditedByUser {
		addFor(userID, credited)
	}
}

func finalizeMemberShares(byMember map[string]*SpendingMemberShareDTO) []SpendingMemberShareDTO {
	out := make([]SpendingMemberShareDTO, 0, len(byMember))
	for _, entry := range byMember {
		if entry.GrossSpendMinor == 0 && entry.ConfirmedRefundsMinor == 0 && entry.PendingRefundsMinor == 0 {
			continue
		}
		entry.NetSpendMinor = entry.GrossSpendMinor - entry.ConfirmedRefundsMinor
		out = append(out, *entry)
	}
	slices.SortFunc(out, func(a, b SpendingMemberShareDTO) int {
		if a.NetSpendMinor != b.NetSpendMinor {
			if a.NetSpendMinor > b.NetSpendMinor {
				return -1
			}
			return 1
		}
		if a.GrossSpendMinor != b.GrossSpendMinor {
			if a.GrossSpendMinor > b.GrossSpendMinor {
				return -1
			}
			return 1
		}
		nameCmp := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		if nameCmp != 0 {
			return nameCmp
		}
		return strings.Compare(a.UserID, b.UserID)
	})
	return out
}

// scaleMemberMapForFilter allocates a category-filtered slice across members proportionally
// to the expense/refund's OwedByExp/CreditedByUser map (matching mixed-receipt my_share
// proportional scaling parity) so wrapped.by_member strictly sums to net_spend_minor.
// Falls back to the unscaled memberMap when empty, when any member weight is negative,
// when no positive weights exist, or on allocation error (e.g. math.MinInt64).
func scaleMemberMapForFilter(
	scope SpendingScope,
	callerID string,
	memberMap map[string]int64,
	totalMinor, matchedMinor int64,
	isFiltered bool,
) map[string]int64 {
	if !isFiltered || matchedMinor == totalMinor {
		return memberMap
	}
	if scope == SpendingScopeMyShare {
		return map[string]int64{callerID: matchedMinor}
	}
	if len(memberMap) == 0 {
		return memberMap
	}
	posWeights := make(map[string]int64, len(memberMap))
	for uid, amt := range memberMap {
		if amt < 0 {
			// Cannot allocate proportionally against mixed-sign weights without flipping intent.
			return memberMap
		}
		if amt > 0 {
			posWeights[uid] = amt
		}
	}
	if len(posWeights) == 0 {
		return memberMap
	}
	scaled, err := ledger.AllocateSignedExactWeights(matchedMinor, posWeights)
	if err != nil {
		return memberMap
	}
	return scaled
}

func isBetterBiggestExpense(current *SpendingWrappedExpenseDTO, amountMinor int64, date, id string) bool {
	if current == nil {
		return true
	}
	if amountMinor != current.AmountMinor {
		return amountMinor > current.AmountMinor
	}
	if date != current.Date {
		return date > current.Date
	}
	return id < current.ExpenseID
}

func pickMostVisitedMerchant(agg map[string]*merchantAggEntry) *SpendingWrappedMerchantDTO {
	var best *merchantAggEntry
	var bestNet int64
	for _, entry := range agg {
		if entry.visitCount <= 0 {
			continue
		}
		net := entry.gross - entry.confirmed
		if best == nil ||
			entry.visitCount > best.visitCount ||
			(entry.visitCount == best.visitCount && net > bestNet) ||
			(entry.visitCount == best.visitCount && net == bestNet && entry.key < best.key) {
			best = entry
			bestNet = net
		}
	}
	if best == nil {
		return nil
	}
	return &SpendingWrappedMerchantDTO{
		MerchantKey:   best.key,
		DisplayName:   best.displayName(),
		VisitCount:    best.visitCount,
		NetSpendMinor: bestNet,
	}
}

func pickHighestSpendMonth(monthNet map[string]int64) *SpendingWrappedMonthDTO {
	if len(monthNet) <= 1 {
		return nil
	}
	var bestMonth string
	var bestNet int64
	hasBest := false
	for ym, net := range monthNet {
		if !hasBest || net > bestNet || (net == bestNet && ym > bestMonth) {
			bestMonth = ym
			bestNet = net
			hasBest = true
		}
	}
	if !hasBest || bestNet <= 0 {
		return nil
	}
	label := bestMonth
	if t, err := time.Parse("2006-01", bestMonth); err == nil {
		label = t.Format("January 2006")
	}
	return &SpendingWrappedMonthDTO{
		Month:         bestMonth,
		Label:         label,
		NetSpendMinor: bestNet,
	}
}
