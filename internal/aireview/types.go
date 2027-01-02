package aireview

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

const (
	// DefaultMaxContextExpenses caps the number of active group expenses sent to AI review.
	DefaultMaxContextExpenses = 40
	// DefaultMaxContextRecurringRules caps the number of recurring rules sent to AI review.
	DefaultMaxContextRecurringRules = 25
	// NearbyDateWindowDays prioritizes expenses within ±14 days of the proposed expense date.
	NearbyDateWindowDays = 14

	ModeCreate = "create"
	ModeUpdate = "update"

	ConfidenceHigh   = "high"
	ConfidenceMedium = "medium"
	ConfidenceLow    = "low"

	MatchKindRecurringRule  = "recurring_rule"
	MatchKindSimilarExpense = "similar_expense"

	FieldAmountMinor  = "amount_minor"
	FieldPaidByUserID = "paid_by_user_id"
	FieldSplitMode    = "split_mode"
	FieldExpenseDate  = "expense_date"
	FieldPayee        = "payee"
	FieldDescription  = "description"
	FieldCategory     = "category"
	FieldTags         = "tags"
	FieldIcon         = "icon"
	FieldMetadata     = "metadata"

	internalMetadataPrefix = "converted_to_"
)

// IsFinancialField reports whether a proposed change field affects amounts, payer, or splits.
func IsFinancialField(field string) bool {
	switch strings.ToLower(strings.TrimSpace(field)) {
	case FieldAmountMinor, FieldPaidByUserID, FieldSplitMode:
		return true
	default:
		return false
	}
}

// Reviewer evaluates a proposed expense against recent group context.
type Reviewer interface {
	Configured() bool
	Model() string
	ReviewExpense(ctx context.Context, req ReviewRequest) (ReviewResult, error)
}

// ContextMember identifies a group member by ID and display name (never email).
type ContextMember struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ReviewRequest contains the sanitized ledger context sent to the AI reviewer.
// It intentionally omits receipt URIs, user emails, and converted_to_* metadata.
type ReviewRequest struct {
	Mode             string                 `json:"mode"`
	ExcludeExpenseID string                 `json:"exclude_expense_id,omitempty"`
	GroupCurrency    string                 `json:"group_currency"`
	Categories       []string               `json:"categories"`
	Members          []ContextMember        `json:"members,omitempty"`
	HasItems         bool                   `json:"has_items,omitempty"`
	Proposed         ProposedExpense        `json:"proposed"`
	RecentExpenses   []ContextExpense       `json:"recent_expenses"`
	RecurringRules   []ContextRecurringRule `json:"recurring_rules"`
}

// ProposedExpense represents the expense being created or updated.
type ProposedExpense struct {
	Payee               string            `json:"payee,omitempty"`
	Description         string            `json:"description,omitempty"`
	ExpenseDate         string            `json:"expense_date"`
	AmountMinor         int64             `json:"amount_minor"`
	Currency            string            `json:"currency"`
	OriginalAmountMinor *int64            `json:"original_amount_minor,omitempty"`
	OriginalCurrency    string            `json:"original_currency,omitempty"`
	PaidByUserID        string            `json:"paid_by_user_id,omitempty"`
	PaidByName          string            `json:"paid_by_name,omitempty"`
	Category            string            `json:"category,omitempty"`
	Tags                []string          `json:"tags"`
	Icon                string            `json:"icon,omitempty"`
	Metadata            map[string]string `json:"metadata"`
	SplitMode           string            `json:"split_mode,omitempty"`
	RecurringRuleID     string            `json:"recurring_rule_id,omitempty"`
}

// ContextExpense is a sanitized active group expense included for comparison.
type ContextExpense struct {
	ExpenseID       string            `json:"expense_id"`
	Payee           string            `json:"payee,omitempty"`
	Description     string            `json:"description,omitempty"`
	ExpenseDate     string            `json:"expense_date"`
	AmountMinor     int64             `json:"amount_minor"`
	Currency        string            `json:"currency"`
	PaidByUserID    string            `json:"paid_by_user_id"`
	PaidByName      string            `json:"paid_by_name"`
	Category        string            `json:"category,omitempty"`
	Tags            []string          `json:"tags"`
	Icon            string            `json:"icon,omitempty"`
	Metadata        map[string]string `json:"metadata"`
	RecurringRuleID string            `json:"recurring_rule_id,omitempty"`
}

// ContextRecurringRule is a sanitized group recurring rule included for matching.
type ContextRecurringRule struct {
	RuleID      string   `json:"rule_id"`
	Payee       string   `json:"payee,omitempty"`
	Description string   `json:"description,omitempty"`
	Category    string   `json:"category,omitempty"`
	Tags        []string `json:"tags"`
	Icon        string   `json:"icon,omitempty"`
	AmountMinor int64    `json:"amount_minor"`
	Currency    string   `json:"currency"`
	Frequency   string   `json:"frequency"`
	NextRunDate string   `json:"next_run_date"`
	Active      bool     `json:"active"`
}

// ReviewResult is the structured output from AI pre-save review.
type ReviewResult struct {
	Summary         string             `json:"summary"`
	Duplicates      []DuplicateFinding `json:"duplicates"`
	Matches         []MatchFinding     `json:"matches"`
	ProposedChanges []MetadataChange   `json:"proposed_changes"`
}

// DuplicateFinding flags a possible duplicate expense from RecentExpenses.
type DuplicateFinding struct {
	ExpenseID  string `json:"expense_id"`
	Confidence string `json:"confidence"`
	Reason     string `json:"reason"`
}

// MatchFinding flags a related recurring rule or similar past expense.
type MatchFinding struct {
	Kind     string `json:"kind"`
	TargetID string `json:"target_id"`
	Reason   string `json:"reason"`
}

// MetadataChange proposes an improvement to a single financial, core, or metadata field.
type MetadataChange struct {
	Field            string            `json:"field"`
	Financial        bool              `json:"financial,omitempty"`
	Reason           string            `json:"reason"`
	ProposedString   string            `json:"proposed_string,omitempty"`
	ProposedMinor    *int64            `json:"proposed_minor,omitempty"`
	ProposedTags     []string          `json:"proposed_tags,omitempty"`
	ProposedMetadata map[string]string `json:"proposed_metadata,omitempty"`
}

// StripInternalMetadata returns a cloned metadata map with internal converted_to_* keys removed.
func StripInternalMetadata(meta map[string]string) map[string]string {
	if len(meta) == 0 {
		return map[string]string{}
	}
	out := make(map[string]string, len(meta))
	for k, v := range meta {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(k)), internalMetadataPrefix) {
			continue
		}
		out[k] = v
	}
	return out
}

func cloneContextExpense(e ContextExpense) ContextExpense {
	e.Tags = append([]string{}, e.Tags...)
	if e.Tags == nil {
		e.Tags = []string{}
	}
	e.Metadata = StripInternalMetadata(e.Metadata)
	return e
}

func cloneProposedExpense(p ProposedExpense) ProposedExpense {
	p.Tags = append([]string{}, p.Tags...)
	if p.Tags == nil {
		p.Tags = []string{}
	}
	p.Metadata = StripInternalMetadata(p.Metadata)
	if p.OriginalAmountMinor != nil {
		v := *p.OriginalAmountMinor
		p.OriginalAmountMinor = &v
	}
	return p
}

// SelectContextExpenses picks up to limit active expenses prioritized by:
// 1) within ±14 days of proposed.ExpenseDate,
// 2) matching/similar payee or description tokens,
// 3) most recent active expenses.
// It excludes excludeID and strips internal converted_to_* metadata keys.
func SelectContextExpenses(all []ContextExpense, proposed ProposedExpense, excludeID string, limit int) []ContextExpense {
	if limit <= 0 {
		limit = DefaultMaxContextExpenses
	}
	exclude := strings.TrimSpace(excludeID)
	propDate, hasPropDate := parseISODate(proposed.ExpenseDate)
	propTokens := tokenizeMerchantText(proposed.Payee, proposed.Description)

	type candidate struct {
		exp      ContextExpense
		bucket   int
		dayDiff  int
		overlap  float64
		dateKey  string
		origIdx  int
	}

	cands := make([]candidate, 0, len(all))
	seen := make(map[string]struct{}, len(all))
	for idx, raw := range all {
		id := strings.TrimSpace(raw.ExpenseID)
		if id == "" || id == exclude {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		exp := cloneContextExpense(raw)
		exp.ExpenseID = id

		expDate, hasExpDate := parseISODate(exp.ExpenseDate)
		dayDiff := 1 << 30
		nearby := false
		if hasPropDate && hasExpDate {
			diff := int(propDate.Sub(expDate).Hours() / 24)
			if diff < 0 {
				diff = -diff
			}
			dayDiff = diff
			if diff <= NearbyDateWindowDays {
				nearby = true
			}
		}

		overlap := tokenOverlapScore(propTokens, tokenizeMerchantText(exp.Payee, exp.Description))

		bucket := 3
		if nearby {
			bucket = 1
		} else if overlap > 0 {
			bucket = 2
		}

		cands = append(cands, candidate{
			exp:     exp,
			bucket:  bucket,
			dayDiff: dayDiff,
			overlap: overlap,
			dateKey: exp.ExpenseDate,
			origIdx: idx,
		})
	}

	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.bucket != b.bucket {
			return a.bucket < b.bucket
		}
		switch a.bucket {
		case 1:
			if a.dayDiff != b.dayDiff {
				return a.dayDiff < b.dayDiff
			}
			if a.overlap != b.overlap {
				return a.overlap > b.overlap
			}
		case 2:
			if a.overlap != b.overlap {
				return a.overlap > b.overlap
			}
		}
		if a.dateKey != b.dateKey {
			return a.dateKey > b.dateKey
		}
		return a.origIdx < b.origIdx
	})

	if len(cands) > limit {
		cands = cands[:limit]
	}
	out := make([]ContextExpense, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.exp)
	}
	return out
}

func parseISODate(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if len(s) != 10 {
		return time.Time{}, false
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil || t.Format("2006-01-02") != s {
		return time.Time{}, false
	}
	return t.UTC(), true
}

func tokenizeMerchantText(payee, description string) map[string]struct{} {
	combined := strings.TrimSpace(payee + " " + description)
	if combined == "" {
		return nil
	}
	norm := ledger.NormalizeMerchantForMatch(combined)
	if norm == "" {
		return nil
	}
	fields := strings.Fields(norm)
	if len(fields) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		if len(f) <= 1 {
			continue
		}
		out[f] = struct{}{}
	}
	return out
}

func tokenOverlapScore(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	if inter == 0 {
		return 0
	}
	denom := len(a)
	if len(b) < denom {
		denom = len(b)
	}
	return float64(inter) / float64(denom)
}
