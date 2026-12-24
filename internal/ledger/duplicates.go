package ledger

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// DuplicateDateWindowDays is the inclusive ±day window for fuzzy duplicate matching.
	DuplicateDateWindowDays = 3
	// DuplicateMinOverlap is the minimum overlap coefficient |A ∩ B| / min(|A|, |B|).
	DuplicateMinOverlap = 0.4
	// RefundParentMinDays is the lower inclusive bound for (refundDate - expenseDate).
	RefundParentMinDays = -3
	// RefundParentMaxDays is the upper inclusive bound for (refundDate - expenseDate).
	RefundParentMaxDays = 60

	DuplicateReasonExactFingerprint = "exact_fingerprint"
	DuplicateReasonSimilarExpense   = "similar_expense"
	DuplicateReasonSameAmountDate   = "same_amount_date"

	secondsPerDay = 86400
)

// Ordered longer multi-word prefixes before shorter ones so chained prefixes strip cleanly.
// Word boundaries prevent mangling real words like "Debit Cardigans" or "Checkcardboard".
var merchantPrefixRe = regexp.MustCompile(
	`^(?:debit\s+card\s+purchase\b|debit\s+card\b|checkcard\b|paypal\s*\*|sq\s*\*|tst\s*\*|pos\b|purchase\b|ach\b)[\s*:\-]*`,
)

// AMZN MKTP US is stripped before multi-word merchant names ("AMZN MKTP US Whole Foods")
// while preserving "amazon" when followed by nothing or an opaque order code ("*2F9A1B").
var amznMktpPrefixRe = regexp.MustCompile(`^amzn\s+mktp\s+us(?:\s*\*|\b)[\s*:\-]*`)

// High-noise stopwords excluded from overlap scoring when both sides have at least
// one remaining meaningful token.
var merchantStopwords = map[string]struct{}{
	"the":  {},
	"and":  {},
	"for":  {},
	"from": {},
	"with": {},
	"inc":  {},
	"llc":  {},
	"ltd":  {},
	"corp": {},
	"co":   {},
	"us":   {},
	"of":   {},
	"at":   {},
	"in":   {},
	"on":   {},
	"to":   {},
	"by":   {},
	"or":   {},
	"an":   {},
	"a":    {},
}

// NormalizeMerchantForMatch produces a canonical merchant string for duplicate
// detection, fingerprinting, refund parent matching, and fuzzy tag history lookups.
// It keeps NormalizeMerchantKey untouched for exact tag lookup compatibility.
func NormalizeMerchantForMatch(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	for s != "" {
		next := storeWordNumRe.ReplaceAllString(s, " ")
		next = storeNumberRe.ReplaceAllString(next, " ")
		next = strings.TrimSpace(next)
		stripped := merchantPrefixRe.ReplaceAllString(next, "")
		if stripped != next {
			s = strings.TrimSpace(stripped)
			continue
		}
		if loc := amznMktpPrefixRe.FindStringIndex(next); loc != nil && loc[0] == 0 {
			rest := strings.TrimSpace(next[loc[1]:])
			if isOpaqueOrderCodeOrEmpty(rest) {
				if rest == "" {
					s = "amazon"
				} else {
					s = "amazon " + rest
				}
				break
			}
			s = rest
			continue
		}
		s = next
		break
	}
	s = apostropheRe.ReplaceAllString(s, "")
	s = nonAlnumSpaceRe.ReplaceAllString(s, " ")

	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	expanded := make([]string, 0, len(fields))
	for i := 0; i < len(fields); i++ {
		tok := fields[i]
		if tok == "trader" && i+1 < len(fields) && fields[i+1] == "joes" {
			expanded = append(expanded, "trader", "joe")
			i++
			continue
		}
		switch tok {
		case "whse":
			expanded = append(expanded, "wholesale")
		case "wholefds":
			expanded = append(expanded, "whole", "foods")
		case "mkt":
			expanded = append(expanded, "market")
		case "mktp":
			expanded = append(expanded, "marketplace")
		case "tjs":
			expanded = append(expanded, "trader", "joe")
		case "amzn":
			expanded = append(expanded, "amazon")
		default:
			expanded = append(expanded, tok)
		}
	}
	return strings.Join(expanded, " ")
}

func isOpaqueOrderCodeOrEmpty(rest string) bool {
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return true
	}
	if len(fields) == 1 {
		for _, r := range fields[0] {
			if r >= '0' && r <= '9' {
				return true
			}
		}
	}
	return false
}

// ExpenseFingerprint returns the lowercase hex SHA-256 fingerprint for a transaction:
// sha256(dateISO + "|" + amountCents + "|" + NormalizeMerchantForMatch(description)).
// Returns "" when NormalizeMerchantForMatch(description) is empty so punctuation-only
// descriptions never collide on exact_fingerprint.
func ExpenseFingerprint(dateISO string, amountCents int64, description string) string {
	norm := NormalizeMerchantForMatch(description)
	if norm == "" {
		return ""
	}
	payload := strings.TrimSpace(dateISO) + "|" + strconv.FormatInt(amountCents, 10) + "|" + norm
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

type tokenSets struct {
	raw      map[string]struct{}
	filtered map[string]struct{}
}

func buildTokenSets(raw string) tokenSets {
	norm := NormalizeMerchantForMatch(raw)
	fields := strings.Fields(norm)
	if len(fields) == 0 {
		return tokenSets{}
	}
	rawSet := make(map[string]struct{}, len(fields))
	filtSet := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		rawSet[f] = struct{}{}
		if isLowSignalToken(f) {
			continue
		}
		filtSet[f] = struct{}{}
	}
	return tokenSets{raw: rawSet, filtered: filtSet}
}

func isLowSignalToken(tok string) bool {
	if _, isStop := merchantStopwords[tok]; isStop {
		return true
	}
	// Skip single-character ASCII noise tokens (e.g. "a", "s", "x"), keeping CJK/non-ASCII runes.
	return len(tok) == 1 && utf8.RuneCountInString(tok) == 1
}

// TokenOverlapCoefficient returns |A ∩ B| / min(|A|, |B|) over normalized merchant
// token sets (filtering stopwords/single-char ASCII when both sides retain at least
// one meaningful token), returning 0 if either set is empty.
func TokenOverlapCoefficient(a, b string) float64 {
	return overlapFromSets(buildTokenSets(a), buildTokenSets(b))
}

func overlapFromSets(a, b tokenSets) float64 {
	if len(a.raw) == 0 || len(b.raw) == 0 {
		return 0
	}
	setA, setB := a.filtered, b.filtered
	if len(setA) == 0 || len(setB) == 0 {
		setA, setB = a.raw, b.raw
	}
	shared := 0
	for tok := range setA {
		if _, ok := setB[tok]; ok {
			shared++
		}
	}
	denom := min(len(setA), len(setB))
	return float64(shared) / float64(denom)
}

func meaningfulSharedTokens(a, b string) int {
	setA := buildTokenSets(a).filtered
	setB := buildTokenSets(b).filtered
	if len(setA) == 0 || len(setB) == 0 {
		return 0
	}
	shared := 0
	for tok := range setA {
		if _, ok := setB[tok]; ok {
			shared++
		}
	}
	return shared
}

func matchText(payee, description string) string {
	if p := strings.TrimSpace(payee); p != "" {
		return p
	}
	return description
}

// DuplicateCandidate describes an unsaved or edited expense being checked for duplicates.
type DuplicateCandidate struct {
	Payee            string
	Description      string
	ExpenseDate      string
	AmountCents      int64
	Fingerprint      string
	ExcludeExpenseID string
}

// DuplicateExisting describes an existing ledger expense to compare against.
type DuplicateExisting struct {
	ExpenseID         string
	Payee             string
	Description       string
	ExpenseDate       string
	AmountCents       int64
	PaidByUserID      string
	PaidByName        string
	ImportFingerprint string
	Deleted           bool
}

// DuplicateMatch represents a single matched possible duplicate expense.
type DuplicateMatch struct {
	ExpenseID    string
	Payee        string
	Description  string
	ExpenseDate  string
	AmountCents  int64
	PaidByUserID string
	PaidByName   string
	Reason       string
	DayDiff      int
	OverlapScore float64
}

// RefundCandidate describes a positive credit or return row seeking a parent expense.
type RefundCandidate struct {
	Payee       string
	Description string
	RefundDate  string
	AmountCents int64
}

// RefundParentMatch describes the suggested parent expense for a refund candidate.
type RefundParentMatch struct {
	ExpenseID    string
	Payee        string
	Description  string
	ExpenseDate  string
	AmountCents  int64
	PaidByUserID string
	PaidByName   string
	DayDiff      int
	OverlapScore float64
	AmountGap    int64
}

// FindPossibleDuplicates returns deterministically ordered duplicate candidates from
// active (non-deleted) existing expenses.
func FindPossibleDuplicates(cand DuplicateCandidate, existing []DuplicateExisting) []DuplicateMatch {
	candDateStr := strings.TrimSpace(cand.ExpenseDate)
	candDate, hasCandDate := parseStrictISODate(candDateStr)
	candMatchText := matchText(cand.Payee, cand.Description)
	candTokens := buildTokenSets(candMatchText)

	fp := strings.TrimSpace(cand.Fingerprint)
	if fp == "" && hasCandDate {
		fp = ExpenseFingerprint(candDateStr, cand.AmountCents, candMatchText)
	}

	matches := make([]DuplicateMatch, 0)
	for _, ex := range existing {
		if ex.Deleted {
			continue
		}
		if cand.ExcludeExpenseID != "" && ex.ExpenseID == cand.ExcludeExpenseID {
			continue
		}

		exDate, hasExDate := parseStrictISODate(strings.TrimSpace(ex.ExpenseDate))
		dayDiff := 0
		hasBothDates := hasCandDate && hasExDate
		if hasBothDates {
			dayDiff = daysBetweenUTC(candDate, exDate)
		}
		overlap := overlapFromSets(candTokens, buildTokenSets(matchText(ex.Payee, ex.Description)))

		exFP := strings.TrimSpace(ex.ImportFingerprint)
		isExact := fp != "" && exFP != "" && exFP == fp
		isSameAmountDate := hasBothDates &&
			ex.AmountCents == cand.AmountCents &&
			absInt(dayDiff) <= DuplicateDateWindowDays

		if !isExact && !isSameAmountDate {
			continue
		}

		reason := DuplicateReasonSameAmountDate
		if isExact {
			reason = DuplicateReasonExactFingerprint
		} else if overlap >= DuplicateMinOverlap {
			reason = DuplicateReasonSimilarExpense
		}
		matches = append(matches, DuplicateMatch{
			ExpenseID:    ex.ExpenseID,
			Payee:        ex.Payee,
			Description:  ex.Description,
			ExpenseDate:  ex.ExpenseDate,
			AmountCents:  ex.AmountCents,
			PaidByUserID: ex.PaidByUserID,
			PaidByName:   ex.PaidByName,
			Reason:       reason,
			DayDiff:      dayDiff,
			OverlapScore: overlap,
		})
	}

	slices.SortFunc(matches, func(a, b DuplicateMatch) int {
		if rankDiff := duplicateReasonRank(a.Reason) - duplicateReasonRank(b.Reason); rankDiff != 0 {
			return rankDiff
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
		if a.ExpenseDate != b.ExpenseDate {
			if a.ExpenseDate > b.ExpenseDate {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ExpenseID, b.ExpenseID)
	})

	return matches
}

func duplicateReasonRank(reason string) int {
	switch reason {
	case DuplicateReasonExactFingerprint:
		return 0
	case DuplicateReasonSimilarExpense:
		return 1
	case DuplicateReasonSameAmountDate:
		return 2
	default:
		return 3
	}
}

// SuggestRefundParent selects the best active parent expense for a refund candidate
// matching amount <= parent.AmountCents, day diff (refund - parent) in [-3, +60],
// and normalized merchant token overlap >= 0.4.
func SuggestRefundParent(cand RefundCandidate, existing []DuplicateExisting) *RefundParentMatch {
	if cand.AmountCents <= 0 {
		return nil
	}
	candDate, ok := parseStrictISODate(strings.TrimSpace(cand.RefundDate))
	if !ok {
		return nil
	}
	candTokens := buildTokenSets(matchText(cand.Payee, cand.Description))

	var best *RefundParentMatch
	for _, ex := range existing {
		if ex.Deleted || cand.AmountCents > ex.AmountCents {
			continue
		}
		exDate, ok := parseStrictISODate(strings.TrimSpace(ex.ExpenseDate))
		if !ok {
			continue
		}
		dayDiff := daysBetweenUTC(candDate, exDate)
		if dayDiff < RefundParentMinDays || dayDiff > RefundParentMaxDays {
			continue
		}
		overlap := overlapFromSets(candTokens, buildTokenSets(matchText(ex.Payee, ex.Description)))
		if overlap < DuplicateMinOverlap {
			continue
		}
		candidate := RefundParentMatch{
			ExpenseID:    ex.ExpenseID,
			Payee:        ex.Payee,
			Description:  ex.Description,
			ExpenseDate:  ex.ExpenseDate,
			AmountCents:  ex.AmountCents,
			PaidByUserID: ex.PaidByUserID,
			PaidByName:   ex.PaidByName,
			DayDiff:      dayDiff,
			OverlapScore: overlap,
			AmountGap:    ex.AmountCents - cand.AmountCents,
		}
		if best == nil || compareRefundParentMatch(candidate, *best) < 0 {
			cp := candidate
			best = &cp
		}
	}
	return best
}

func compareRefundParentMatch(a, b RefundParentMatch) int {
	if a.OverlapScore != b.OverlapScore {
		if a.OverlapScore > b.OverlapScore {
			return -1
		}
		return 1
	}
	if a.AmountGap != b.AmountGap {
		if a.AmountGap < b.AmountGap {
			return -1
		}
		return 1
	}
	if diff := absInt(a.DayDiff) - absInt(b.DayDiff); diff != 0 {
		return diff
	}
	// Prefer a past purchase (dayDiff >= 0) over a future date on equal |dayDiff|.
	aPast := a.DayDiff >= 0
	bPast := b.DayDiff >= 0
	if aPast != bPast {
		if aPast {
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

func parseStrictISODate(s string) (time.Time, bool) {
	if len(s) != 10 {
		return time.Time{}, false
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil || t.Format("2006-01-02") != s {
		return time.Time{}, false
	}
	return t.UTC(), true
}

func daysBetweenUTC(a, b time.Time) int {
	return int((a.Unix() - b.Unix()) / secondsPerDay)
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
