package aireview

import (
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

// SanitizeResult validates, deduplicates, strips disallowed keys/values, removes
// hallucinated IDs, drops no-op changes, sorts financial changes first, and enforces
// length/count caps.
func SanitizeResult(req ReviewRequest, raw ReviewResult) ReviewResult {
	excludeID := strings.TrimSpace(req.ExcludeExpenseID)
	recentIDs := make(map[string]struct{}, len(req.RecentExpenses))
	for _, ex := range req.RecentExpenses {
		id := strings.TrimSpace(ex.ExpenseID)
		if id != "" && id != excludeID {
			recentIDs[id] = struct{}{}
		}
	}
	ruleIDs := make(map[string]struct{}, len(req.RecurringRules))
	for _, rule := range req.RecurringRules {
		id := strings.TrimSpace(rule.RuleID)
		if id != "" {
			ruleIDs[id] = struct{}{}
		}
	}

	dups := make([]DuplicateFinding, 0, min(len(raw.Duplicates), maxDuplicates))
	dupSet := make(map[string]struct{}, maxDuplicates)
	for _, d := range raw.Duplicates {
		if len(dups) >= maxDuplicates {
			break
		}
		id := strings.TrimSpace(d.ExpenseID)
		if id == "" || id == excludeID {
			continue
		}
		if _, ok := recentIDs[id]; !ok {
			continue
		}
		if _, seen := dupSet[id]; seen {
			continue
		}
		conf := strings.ToLower(strings.TrimSpace(d.Confidence))
		switch conf {
		case ConfidenceHigh, ConfidenceMedium, ConfidenceLow:
		default:
			conf = ConfidenceMedium
		}
		dupSet[id] = struct{}{}
		dups = append(dups, DuplicateFinding{
			ExpenseID:  id,
			Confidence: conf,
			Reason:     truncateChars(cleanSingleLine(d.Reason), maxReasonChars),
		})
	}

	matches := make([]MatchFinding, 0, min(len(raw.Matches), maxMatches))
	matchSeen := make(map[string]struct{}, maxMatches)
	for _, m := range raw.Matches {
		if len(matches) >= maxMatches {
			break
		}
		kind := strings.ToLower(strings.TrimSpace(m.Kind))
		targetID := strings.TrimSpace(m.TargetID)
		if targetID == "" {
			continue
		}
		switch kind {
		case MatchKindRecurringRule:
			if _, ok := ruleIDs[targetID]; !ok {
				continue
			}
		case MatchKindSimilarExpense:
			if targetID == excludeID {
				continue
			}
			if _, ok := recentIDs[targetID]; !ok {
				continue
			}
			if _, isDup := dupSet[targetID]; isDup {
				continue
			}
		default:
			continue
		}
		key := kind + "\x00" + targetID
		if _, seen := matchSeen[key]; seen {
			continue
		}
		matchSeen[key] = struct{}{}
		matches = append(matches, MatchFinding{
			Kind:     kind,
			TargetID: targetID,
			Reason:   truncateChars(cleanSingleLine(m.Reason), maxReasonChars),
		})
	}

	catLookup := make(map[string]string, len(req.Categories))
	for _, c := range req.Categories {
		trimmed := strings.TrimSpace(c)
		if trimmed != "" {
			catLookup[strings.ToLower(trimmed)] = trimmed
		}
	}

	memberLookup := make(map[string]string, len(req.Members))
	for _, m := range req.Members {
		id := strings.TrimSpace(m.ID)
		if id != "" {
			memberLookup[id] = strings.TrimSpace(m.Name)
		}
	}

	curSplitMode := strings.ToLower(strings.TrimSpace(req.Proposed.SplitMode))
	suppressAmount := shouldSuppressAmountChange(req, curSplitMode)
	suppressSplitMode := req.HasItems && curSplitMode == "itemized"

	curDate := strings.TrimSpace(req.Proposed.ExpenseDate)
	curPaidBy := strings.TrimSpace(req.Proposed.PaidByUserID)
	curPayee := strings.TrimSpace(req.Proposed.Payee)
	curDesc := strings.TrimSpace(req.Proposed.Description)
	curCat := strings.TrimSpace(req.Proposed.Category)
	curIcon := strings.TrimSpace(req.Proposed.Icon)
	curTags := normalizeSortedTags(req.Proposed.Tags)
	curMeta := StripInternalMetadata(req.Proposed.Metadata)

	changes := make([]MetadataChange, 0, min(len(raw.ProposedChanges), 10))
	seenFields := make(map[string]struct{}, 10)
	for _, ch := range raw.ProposedChanges {
		field := strings.ToLower(strings.TrimSpace(ch.Field))
		if _, seen := seenFields[field]; seen {
			continue
		}
		reason := truncateChars(cleanSingleLine(ch.Reason), maxReasonChars)
		switch field {
		case FieldAmountMinor:
			if suppressAmount || ch.ProposedMinor == nil {
				continue
			}
			val := *ch.ProposedMinor
			if val <= 0 || val > ledger.MaxLedgerAmountMinor || val == req.Proposed.AmountMinor {
				continue
			}
			v := val
			seenFields[field] = struct{}{}
			changes = append(changes, MetadataChange{
				Field:         FieldAmountMinor,
				Financial:     true,
				Reason:        reason,
				ProposedMinor: &v,
			})
		case FieldPaidByUserID:
			val := strings.TrimSpace(ch.ProposedString)
			if val == "" || val == curPaidBy {
				continue
			}
			if _, ok := memberLookup[val]; !ok {
				continue
			}
			seenFields[field] = struct{}{}
			changes = append(changes, MetadataChange{
				Field:          FieldPaidByUserID,
				Financial:      true,
				Reason:         reason,
				ProposedString: val,
			})
		case FieldSplitMode:
			if suppressSplitMode {
				continue
			}
			val := strings.ToLower(strings.TrimSpace(ch.ProposedString))
			if (val != "equal" && val != "personal") || val == curSplitMode {
				continue
			}
			seenFields[field] = struct{}{}
			changes = append(changes, MetadataChange{
				Field:          FieldSplitMode,
				Financial:      true,
				Reason:         reason,
				ProposedString: val,
			})
		case FieldExpenseDate:
			val := strings.TrimSpace(ch.ProposedString)
			parsed, ok := parseISODate(val)
			if !ok {
				continue
			}
			canon := parsed.Format("2006-01-02")
			if canon == curDate {
				continue
			}
			seenFields[field] = struct{}{}
			changes = append(changes, MetadataChange{
				Field:          FieldExpenseDate,
				Reason:         reason,
				ProposedString: canon,
			})
		case FieldPayee:
			val := strings.TrimSpace(ch.ProposedString)
			if containsControlChar(val) || utf8.RuneCountInString(val) > maxPayeeChars {
				continue
			}
			if val == curPayee || (val == "" && curDesc == "") {
				continue
			}
			seenFields[field] = struct{}{}
			changes = append(changes, MetadataChange{
				Field:          FieldPayee,
				Reason:         reason,
				ProposedString: val,
			})
		case FieldDescription:
			val := strings.TrimSpace(ch.ProposedString)
			if containsControlChar(val) || utf8.RuneCountInString(val) > maxDescriptionChars {
				continue
			}
			if val == curDesc || (curPayee == "" && val == "") {
				continue
			}
			seenFields[field] = struct{}{}
			changes = append(changes, MetadataChange{
				Field:          FieldDescription,
				Reason:         reason,
				ProposedString: val,
			})
		case FieldCategory:
			if len(catLookup) == 0 {
				continue
			}
			rawCat := strings.TrimSpace(ch.ProposedString)
			if rawCat == "" {
				continue
			}
			canon, ok := catLookup[strings.ToLower(rawCat)]
			if !ok || canon == curCat {
				continue
			}
			seenFields[field] = struct{}{}
			changes = append(changes, MetadataChange{
				Field:          FieldCategory,
				Reason:         reason,
				ProposedString: canon,
			})
		case FieldTags:
			norm, ok := sanitizeTags(ch.ProposedTags)
			if !ok || slices.Equal(norm, curTags) {
				continue
			}
			seenFields[field] = struct{}{}
			changes = append(changes, MetadataChange{
				Field:        FieldTags,
				Reason:       reason,
				ProposedTags: norm,
			})
		case FieldIcon:
			val := strings.TrimSpace(ch.ProposedString)
			if val == "" || containsControlChar(val) || len(val) > maxIconBytes {
				continue
			}
			if val == curIcon {
				continue
			}
			seenFields[field] = struct{}{}
			changes = append(changes, MetadataChange{
				Field:          FieldIcon,
				Reason:         reason,
				ProposedString: val,
			})
		case FieldMetadata:
			if ch.ProposedMetadata == nil {
				continue
			}
			meta := sanitizeProposedMetadata(ch.ProposedMetadata)
			if maps.Equal(meta, curMeta) {
				continue
			}
			seenFields[field] = struct{}{}
			changes = append(changes, MetadataChange{
				Field:            FieldMetadata,
				Reason:           reason,
				ProposedMetadata: meta,
			})
		default:
			continue
		}
	}

	// Prevent simultaneous clearing of both payee and description (even if only one is checked).
	effPayee := curPayee
	effDesc := curDesc
	for _, ch := range changes {
		if ch.Field == FieldPayee {
			effPayee = ch.ProposedString
		} else if ch.Field == FieldDescription {
			effDesc = ch.ProposedString
		}
	}
	if effPayee == "" && effDesc == "" {
		filtered := changes[:0]
		for _, ch := range changes {
			if (ch.Field == FieldPayee || ch.Field == FieldDescription) && ch.ProposedString == "" {
				continue
			}
			filtered = append(filtered, ch)
		}
		changes = filtered
	}

	slices.SortStableFunc(changes, func(a, b MetadataChange) int {
		if a.Financial == b.Financial {
			return 0
		}
		if a.Financial {
			return -1
		}
		return 1
	})

	return ReviewResult{
		Summary:         truncateChars(cleanSingleLine(raw.Summary), maxSummaryChars),
		Duplicates:      dups,
		Matches:         matches,
		ProposedChanges: changes,
	}
}

func shouldSuppressAmountChange(req ReviewRequest, curSplitMode string) bool {
	if req.HasItems || curSplitMode == "itemized" || curSplitMode == "exact" {
		return true
	}
	origCurr := strings.TrimSpace(req.Proposed.OriginalCurrency)
	groupCurr := strings.TrimSpace(req.GroupCurrency)
	if origCurr != "" && groupCurr != "" && !strings.EqualFold(origCurr, groupCurr) {
		return true
	}
	propCurr := strings.TrimSpace(req.Proposed.Currency)
	if propCurr != "" && groupCurr != "" && !strings.EqualFold(propCurr, groupCurr) {
		return true
	}
	return false
}

func sanitizeTags(raw []string) ([]string, bool) {
	if raw == nil {
		return nil, false
	}
	for _, t := range raw {
		if containsControlChar(t) {
			return nil, false
		}
	}
	norm := normalizeSortedTags(raw)
	if len(norm) > maxTagsPerExpense {
		norm = norm[:maxTagsPerExpense]
	}
	for _, t := range norm {
		if len(t) > maxTagBytes {
			return nil, false
		}
	}
	return norm, true
}

func normalizeSortedTags(raw []string) []string {
	norm := ledger.NormalizeTags(raw)
	if norm == nil {
		return []string{}
	}
	out := append([]string{}, norm...)
	slices.Sort(out)
	return out
}

func sanitizeProposedMetadata(raw map[string]string) map[string]string {
	out := make(map[string]string, min(len(raw), maxMetadataEntries))
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if len(out) >= maxMetadataEntries {
			break
		}
		if containsControlChar(k) {
			continue
		}
		tk := strings.TrimSpace(k)
		if tk == "" || strings.HasPrefix(strings.ToLower(tk), internalMetadataPrefix) || len(tk) > maxMetadataKeyBytes {
			continue
		}
		v := raw[k]
		if containsControlChar(v) || len(v) > maxMetadataValueBytes {
			continue
		}
		out[tk] = v
	}
	return out
}

func cleanSingleLine(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\r' || r == '\n' || r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func containsControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func truncateChars(s string, maxChars int) string {
	if maxChars <= 0 || utf8.RuneCountInString(s) <= maxChars {
		return s
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:maxChars]))
}
