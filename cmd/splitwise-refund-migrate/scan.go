package main

import (
	"context"
	"flag"
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

var refundKeywordPatterns = []struct {
	label string
	re    *regexp.Regexp
}{
	{"cash back", regexp.MustCompile(`\bcash\s+back\b`)},
	{"money back", regexp.MustCompile(`\bmoney\s+back\b`)},
	{"refund", regexp.MustCompile(`\brefund(?:s|ed|ing)?\b`)},
	{"return", regexp.MustCompile(`\breturn(?:s|ed|ing)?\b`)},
	{"credit", regexp.MustCompile(`\bcredit(?:s|ed)?\b`)},
	{"cashback", regexp.MustCompile(`\bcashback\b`)},
	{"reimburse", regexp.MustCompile(`\breimburs(?:e|ed|es|ing|ement|ements)?\b`)},
	{"rebate", regexp.MustCompile(`\brebate(?:s)?\b`)},
	{"reversal", regexp.MustCompile(`\breversal(?:s)?\b`)},
	{"chargeback", regexp.MustCompile(`\bchargeback(?:s)?\b`)},
	{"cancel", regexp.MustCompile(`\bcancel(?:s|ed|led|ing|ling|lation|lations)?\b`)},
	{"void", regexp.MustCompile(`\bvoid(?:s|ed|ing)?\b`)},
	{"adjustment", regexp.MustCompile(`\badjustment(?:s)?\b`)},
}

var scanStopwords = map[string]struct{}{
	"the": {}, "and": {}, "for": {}, "from": {}, "with": {},
	"inc": {}, "llc": {}, "ltd": {}, "corp": {}, "co": {},
	"us": {}, "of": {}, "at": {}, "in": {}, "on": {}, "to": {},
	"by": {}, "or": {}, "an": {}, "a": {},
}

func runScan(args []string) error {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dbPath := fs.String("db", "", "Path to SplitLedger SQLite database (opened read-only)")
	groupRef := fs.String("group", "", "Group ID or exact group name")
	outPath := fs.String("out", "", "Output JSON plan path")
	csvPath := fs.String("csv", "", "Optional companion CSV path for spreadsheet review")
	allExpenses := fs.Bool("all-expenses", false, "Scan all active expenses instead of only Splitwise-imported ones")
	maxDays := fs.Int("max-days", 180, "Maximum days after parent expense when auto-matching (0 = unlimited)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*dbPath) == "" {
		return fmt.Errorf("scan: --db is required")
	}
	if strings.TrimSpace(*groupRef) == "" {
		return fmt.Errorf("scan: --group is required")
	}
	if strings.TrimSpace(*outPath) == "" {
		return fmt.Errorf("scan: --out is required")
	}
	if *maxDays < 0 {
		return fmt.Errorf("scan: --max-days must be >= 0, got %d", *maxDays)
	}

	ctx := context.Background()
	sqlDB, err := openReadOnlyDB(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = sqlDB.Close() }()

	g, err := resolveGroup(ctx, sqlDB, *groupRef)
	if err != nil {
		return err
	}
	st, err := loadGroupState(ctx, sqlDB, g)
	if err != nil {
		return err
	}

	plan, scannedCount := scanGroupCandidates(st, *allExpenses, *maxDays)
	if err := savePlanJSON(*outPath, plan); err != nil {
		return err
	}
	if strings.TrimSpace(*csvPath) != "" {
		if err := writePlanCSV(*csvPath, plan); err != nil {
			return err
		}
	}

	printScanSummary(g, scannedCount, plan, *outPath, *csvPath)
	return nil
}

func detectRefundKeywords(text string) []string {
	low := strings.ToLower(text)
	var hits []string
	for _, kw := range refundKeywordPatterns {
		if kw.re.MatchString(low) {
			hits = append(hits, kw.label)
		}
	}
	return hits
}

func stripRefundKeywords(text string) string {
	s := strings.ToLower(text)
	for _, kw := range refundKeywordPatterns {
		s = kw.re.ReplaceAllString(s, " ")
	}
	return strings.Join(strings.Fields(s), " ")
}

func matchTextForExpense(e dbExpense) string {
	p := strings.TrimSpace(e.Payee)
	d := strings.TrimSpace(e.Description)
	if p != "" && d != "" && !strings.EqualFold(p, d) {
		return p + " " + d
	}
	if p != "" {
		return p
	}
	return d
}

func strippedMerchantTokens(raw string) map[string]struct{} {
	norm := ledger.NormalizeMerchantForMatch(stripRefundKeywords(raw))
	fields := strings.Fields(norm)
	if len(fields) == 0 {
		return nil
	}
	filtered := make(map[string]struct{}, len(fields))
	all := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		all[f] = struct{}{}
		if _, stop := scanStopwords[f]; stop {
			continue
		}
		if len(f) == 1 {
			continue
		}
		filtered[f] = struct{}{}
	}
	if len(filtered) > 0 {
		return filtered
	}
	return all
}

func tokenOverlap(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	shared := 0
	for tok := range a {
		if _, ok := b[tok]; ok {
			shared++
		}
	}
	denom := min(len(a), len(b))
	return float64(shared) / float64(denom)
}

type parentCandidate struct {
	expense     dbExpense
	dayDiff     int
	hasDate     bool
	overlap     float64
	exactAmount bool
	payerFlip   bool
	score       float64
}

func scanGroupCandidates(st *groupState, allExpenses bool, maxDays int) (MigrationPlan, int) {
	// Precompute active expenses list and their normalized tokens.
	type expMeta struct {
		exp       dbExpense
		tokens    map[string]struct{}
		date      time.Time
		hasDate   bool
		remaining int64
	}

	activeMetas := make([]expMeta, 0, len(st.Expenses))
	for _, e := range st.Expenses {
		if e.DeletedAt.Valid {
			continue
		}
		d, hasDate := parseISODate(e.ExpenseDate)
		activeMetas = append(activeMetas, expMeta{
			exp:       e,
			tokens:    strippedMerchantTokens(matchTextForExpense(e)),
			date:      d,
			hasDate:   hasDate,
			remaining: st.remainingRefundableMinor(e),
		})
	}

	// Track which expense IDs themselves carry refund keywords to warn when picked as a parent.
	keywordByID := make(map[string][]string, len(activeMetas))
	for _, m := range activeMetas {
		combined := matchTextForExpense(m.exp)
		// Also inspect comments? Keep keyword detection focused on description/payee for low noise.
		kws := detectRefundKeywords(combined)
		if len(kws) > 0 {
			keywordByID[m.exp.ID] = kws
		}
	}

	var entries []PlanEntry
	scanned := 0
	candidateRevIDs := make(map[string]struct{})

	for _, rm := range activeMetas {
		rev := rm.exp
		if !allExpenses && rev.splitwiseID() == "" {
			continue
		}
		scanned++

		kws := keywordByID[rev.ID]
		hasKeyword := len(kws) > 0
		nets := analyzeExpenseNets(rev, st.MemberIDs)
		singleDebtor := ""
		debtMinor := int64(0)
		if len(nets.Debtors) == 1 {
			singleDebtor = nets.Debtors[0]
			debtMinor = nets.DebtMinor
		}

		revMatchable := rev.Currency == st.Group.Currency && rm.hasDate
		var best *parentCandidate
		if revMatchable {
			for _, pm := range activeMetas {
				parent := pm.exp
				if parent.ID == rev.ID {
					continue
				}
				// Currency must match both the group primary currency and the reverse expense.
				if parent.Currency != st.Group.Currency || parent.Currency != rev.Currency {
					continue
				}
				// Parent must have remaining refundable capacity.
				if pm.remaining <= 0 {
					continue
				}
				// Do not silently bypass date-window checks when either date is missing/invalid.
				if !pm.hasDate {
					continue
				}

				dayDiff := int(rm.date.Sub(pm.date).Hours() / 24)
				if dayDiff < ledger.RefundParentMinDays {
					continue
				}
				if maxDays > 0 && dayDiff > maxDays {
					continue
				}

				// Opposite-direction requirement: either different payer or negative net for parent's payer.
				payerFlip := parent.PaidByUserID != rev.PaidByUserID
				parentPayerNeg := nets.NetByUser[parent.PaidByUserID] < 0
				if !payerFlip && !parentPayerNeg {
					continue
				}

				// Amount feasibility: standard or minimal form.
				fitsStandard := rev.AmountMinor <= pm.remaining
				fitsMinimal := singleDebtor != "" && debtMinor > 0 && debtMinor <= pm.remaining
				if !fitsStandard && !fitsMinimal {
					continue
				}

				overlap := tokenOverlap(rm.tokens, pm.tokens)
				exactAmount := rev.AmountMinor == parent.AmountMinor || (singleDebtor != "" && debtMinor == parent.AmountMinor)

				// Filtering thresholds differ depending on whether the reverse expense carries a refund keyword.
				if hasKeyword {
					if len(rm.tokens) > 0 {
						// When meaningful tokens remain after stripping refund keywords, require either
						// token overlap or an exact amount match with opposite payer.
						if overlap < 0.4 && !(exactAmount && payerFlip) {
							continue
						}
					} else {
						// Generic description like "Refund" — require opposite payer and either exact amount or close date.
						if !payerFlip {
							continue
						}
						if !exactAmount && dayDiff > 60 {
							continue
						}
					}
				} else {
					// No keyword: require strong opposite-direction match against a same-day-or-earlier
					// non-refund parent expense to avoid false positives (e.g. matching a purchase to its own refund).
					if dayDiff < 0 {
						continue
					}
					if len(keywordByID[parent.ID]) > 0 {
						continue
					}
					if !payerFlip {
						continue
					}
					if overlap < 0.5 {
						continue
					}
					if !exactAmount && overlap < 0.8 {
						continue
					}
					if dayDiff > 60 && !exactAmount {
						continue
					}
				}

				// Composite score for ranking candidate parents (higher is better).
				score := overlap * 100.0
				if exactAmount {
					score += 40.0
				}
				if parent.PaidByUserID == singleDebtor && singleDebtor != "" {
					score += 15.0
				} else if payerFlip {
					score += 10.0
				}
				if fitsStandard {
					score += 5.0
				}
				if len(keywordByID[parent.ID]) > 0 {
					score -= 25.0
				}
				if dayDiff < 0 {
					score -= 10.0
				}
				score -= math.Min(float64(absInt(dayDiff))*0.15, 20.0)

				cand := parentCandidate{
					expense:     parent,
					dayDiff:     dayDiff,
					hasDate:     true,
					overlap:     overlap,
					exactAmount: exactAmount,
					payerFlip:   payerFlip,
					score:       score,
				}
				if best == nil || compareParentCandidates(cand, *best) < 0 {
					cp := cand
					best = &cp
				}
			}
		}

		// Keep if we found a refund keyword OR a strong parent match.
		if !hasKeyword && best == nil {
			continue
		}

		var parentPtr *dbExpense
		if best != nil {
			p := best.expense
			parentPtr = &p
		}

		entry := deriveConversionProposal(st, rev, parentPtr, false, "")
		if !rm.hasDate {
			entry.Warnings = appendUnique(entry.Warnings, fmt.Sprintf("missing_or_invalid_date: reverse expense date %q is not a valid YYYY-MM-DD date; auto-matching skipped", rev.ExpenseDate))
		}
		var signals []string
		if hasKeyword {
			signals = append(signals, "keyword: "+strings.Join(kws, ", "))
		}
		if best != nil {
			entry.TokenOverlap = math.Round(best.overlap*100) / 100
			if best.payerFlip {
				signals = append(signals, "opposite_payer")
			}
			if best.exactAmount {
				signals = append(signals, "exact_amount")
			} else {
				signals = append(signals, "partial_amount")
			}
			if best.overlap > 0 {
				signals = append(signals, fmt.Sprintf("token_overlap=%.2f", entry.TokenOverlap))
			}
			if best.hasDate {
				signals = append(signals, fmt.Sprintf("day_diff=%d", best.dayDiff))
			}
			if len(keywordByID[best.expense.ID]) > 0 {
				entry.Warnings = appendUnique(entry.Warnings, "parent_has_refund_keyword: suggested parent also contains refund keywords")
			}
		}
		entry.Signals = signals
		entry.Confidence = scoreConfidence(hasKeyword, best, entry.Eligible)

		entries = append(entries, entry)
		candidateRevIDs[rev.ID] = struct{}{}
	}

	// Flag any entry whose suggested parent is also surfaced as a reverse-expense candidate.
	for i := range entries {
		if entries[i].ParentExpenseID != "" {
			if _, ok := candidateRevIDs[entries[i].ParentExpenseID]; ok {
				entries[i].Warnings = appendUnique(entries[i].Warnings, "parent_is_candidate: suggested parent also appears as a candidate reverse expense")
			}
		}
	}

	slices.SortFunc(entries, func(a, b PlanEntry) int {
		if ra, rb := confidenceRank(a.Confidence), confidenceRank(b.Confidence); ra != rb {
			return ra - rb
		}
		if a.Eligible != b.Eligible {
			if a.Eligible {
				return -1
			}
			return 1
		}
		if a.RevDate != b.RevDate {
			if a.RevDate > b.RevDate {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ReverseExpenseID, b.ReverseExpenseID)
	})

	if entries == nil {
		entries = []PlanEntry{}
	}
	return MigrationPlan{
		SchemaVersion: planSchemaVersion,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		GroupID:       st.Group.ID,
		GroupName:     st.Group.Name,
		Currency:      st.Group.Currency,
		Entries:       entries,
	}, scanned
}

func compareParentCandidates(a, b parentCandidate) int {
	if a.score != b.score {
		if a.score > b.score {
			return -1
		}
		return 1
	}
	if a.expense.ExpenseDate != b.expense.ExpenseDate {
		if a.expense.ExpenseDate > b.expense.ExpenseDate {
			return -1
		}
		return 1
	}
	return strings.Compare(a.expense.ID, b.expense.ID)
}

func scoreConfidence(hasKeyword bool, best *parentCandidate, eligible bool) string {
	if best == nil {
		if hasKeyword {
			return "low"
		}
		return "none"
	}
	if hasKeyword {
		if eligible && (best.overlap >= 0.5 || (best.exactAmount && best.payerFlip)) {
			return "high"
		}
		return "medium"
	}
	if eligible && best.exactAmount && best.payerFlip && best.overlap >= 0.6 {
		return "medium"
	}
	return "low"
}

func confidenceRank(c string) int {
	switch c {
	case "high":
		return 0
	case "medium":
		return 1
	case "low":
		return 2
	default:
		return 3
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func printScanSummary(g dbGroup, scanned int, plan MigrationPlan, outPath, csvPath string) {
	byConf := map[string]int{"high": 0, "medium": 0, "low": 0, "none": 0}
	settled, unsettled, eligible, ineligible := 0, 0, 0, 0
	for _, e := range plan.Entries {
		byConf[e.Confidence]++
		if e.IsSettled {
			settled++
		} else {
			unsettled++
		}
		if e.Eligible {
			eligible++
		} else {
			ineligible++
		}
	}
	fmt.Printf("Scan complete for group %q (%s, %s)\n", g.Name, g.ID, g.Currency)
	fmt.Printf("  Expenses scanned: %d\n", scanned)
	fmt.Printf("  Candidates found: %d (high=%d, medium=%d, low=%d)\n",
		len(plan.Entries), byConf["high"], byConf["medium"], byConf["low"])
	fmt.Printf("  Status breakdown: eligible=%d, ineligible=%d | settled=%d, unsettled=%d\n",
		eligible, ineligible, settled, unsettled)
	fmt.Printf("  JSON plan written: %s\n", outPath)
	if strings.TrimSpace(csvPath) != "" {
		fmt.Printf("  CSV written:       %s\n", csvPath)
	}
	fmt.Printf("  Next step: review entries, set \"approve\": true on desired rows, then run apply --dry-run.\n")
}
