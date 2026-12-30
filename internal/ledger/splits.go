package ledger

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
)

// SplitMode identifies how an expense amount is divided across participants.
type SplitMode string

const (
	SplitEqual    SplitMode = "equal"
	SplitExact    SplitMode = "exact"
	SplitPercent  SplitMode = "percent"
	SplitShares   SplitMode = "shares"
	SplitItemized SplitMode = "itemized"
	SplitPersonal SplitMode = "personal"
)

// Valid reports whether m is a supported split mode.
func (m SplitMode) Valid() bool {
	switch m {
	case SplitEqual, SplitExact, SplitPercent, SplitShares, SplitItemized, SplitPersonal:
		return true
	default:
		return false
	}
}

// ItemAllocationMode identifies how an expense line item is allocated across participants.
type ItemAllocationMode string

const (
	ItemAllocationAssigned     ItemAllocationMode = "assigned"
	ItemAllocationProportional ItemAllocationMode = "proportional"
)

// Valid reports whether m is a supported item allocation mode.
func (m ItemAllocationMode) Valid() bool {
	switch m {
	case ItemAllocationAssigned, ItemAllocationProportional:
		return true
	default:
		return false
	}
}

// NormalizeItemAllocationMode returns ItemAllocationAssigned for an empty value.
func NormalizeItemAllocationMode(m ItemAllocationMode) ItemAllocationMode {
	if m == "" {
		return ItemAllocationAssigned
	}
	return m
}

// ValidateItemAllocationModes enforces allocation_mode invariants across a list of line items:
// - allocation_mode must be empty, 'assigned', or 'proportional'
// - proportional items must not have assigned_user_ids
// - negative amounts are allowed ONLY on proportional items (within ±MaxLedgerAmountMinor)
// - negative proportional items cannot have an explicit non-empty category
// - if any proportional item exists, the sum of assigned items must be strictly positive
func ValidateItemAllocationModes(items []ExpenseItem) error {
	hasProportional := false
	assignedSum := new(big.Int)
	for i, item := range items {
		mode := NormalizeItemAllocationMode(item.AllocationMode)
		if !mode.Valid() {
			return fmt.Errorf("item %d (%q) has invalid allocation_mode %q", i, item.Name, item.AllocationMode)
		}
		if mode == ItemAllocationProportional {
			if item.AmountMinor < -MaxLedgerAmountMinor || item.AmountMinor > MaxLedgerAmountMinor {
				return fmt.Errorf("proportional item %d (%q) amount_minor out of allowed range, got %d", i, item.Name, item.AmountMinor)
			}
			if len(item.AssignedUserIDs) > 0 {
				return fmt.Errorf("proportional item %d (%q) cannot include assigned_user_ids", i, item.Name)
			}
			if item.AmountMinor < 0 && strings.TrimSpace(item.Category) != "" {
				return fmt.Errorf("negative proportional item %d (%q) cannot have an explicit category", i, item.Name)
			}
			hasProportional = true
			continue
		}
		if item.AmountMinor < 0 {
			return fmt.Errorf("item %d (%q) amount must be non-negative, got %d", i, item.Name, item.AmountMinor)
		}
		if item.AmountMinor > 0 {
			assignedSum.Add(assignedSum, big.NewInt(item.AmountMinor))
		}
	}
	if hasProportional && assignedSum.Sign() <= 0 {
		return errors.New("proportional items require assigned items with a positive subtotal")
	}
	return nil
}

// ExpenseItem represents a single line item inside an itemized expense.
// AmountMinor is the line total in cents.
type ExpenseItem struct {
	ID              string
	Name            string
	AmountMinor     int64
	Quantity        int
	AssignedUserIDs []string
	Category        string
	AllocationMode  ItemAllocationMode
}

// SplitInput holds the parameters for computing expense splits.
type SplitInput struct {
	Mode           SplitMode
	AmountMinor    int64
	PaidByUserID   string
	Participants   []string
	ExactMinor     map[string]int64
	Percents       map[string]float64
	Shares         map[string]float64
	Items          []ExpenseItem
	TaxMinor       int64
	TipMinor       int64
	AllowedMembers map[string]struct{}
}

// SplitShare is a single participant's calculated share of an expense.
type SplitShare struct {
	UserID     string
	OwedMinor  int64
	ShareValue float64
}

// SplitResult is the validated, exact-sum result of computing expense splits.
type SplitResult struct {
	TotalMinor int64
	Shares     []SplitShare
	OwedByUser map[string]int64
}

// DefaultSplitConfig defines a group's non-retroactive default split rule.
type DefaultSplitConfig struct {
	Mode         SplitMode
	Participants []string
	Percents     map[string]float64
	Shares       map[string]float64
}

var (
	percentTarget    = big.NewRat(100, 1)
	percentTolerance = big.NewRat(5, 100) // ±0.05%
)

// ComputeSplits validates in and returns exact cent allocations whose sum equals TotalMinor.
func ComputeSplits(in SplitInput) (SplitResult, error) {
	if !in.Mode.Valid() {
		return SplitResult{}, fmt.Errorf("invalid split mode %q", in.Mode)
	}

	var (
		totalMinor  int64
		owedByUser  map[string]int64
		shareValues map[string]float64
		err         error
	)

	switch in.Mode {
	case SplitEqual:
		totalMinor, owedByUser, shareValues, err = computeEqualSplits(in)
	case SplitExact:
		totalMinor, owedByUser, shareValues, err = computeExactSplits(in)
	case SplitPercent:
		totalMinor, owedByUser, shareValues, err = computePercentSplits(in)
	case SplitShares:
		totalMinor, owedByUser, shareValues, err = computeShareSplits(in)
	case SplitItemized:
		totalMinor, owedByUser, shareValues, err = computeItemizedSplits(in)
	case SplitPersonal:
		totalMinor, owedByUser, shareValues, err = computePersonalSplits(in)
	}
	if err != nil {
		return SplitResult{}, err
	}

	return buildSplitResult(totalMinor, owedByUser, shareValues), nil
}

func computePersonalSplits(in SplitInput) (int64, map[string]int64, map[string]float64, error) {
	if in.AmountMinor <= 0 {
		return 0, nil, nil, fmt.Errorf("amount must be positive, got %d", in.AmountMinor)
	}
	if in.PaidByUserID == "" {
		return 0, nil, nil, errors.New("personal split requires paid_by_user_id")
	}
	if err := validateMember(in.PaidByUserID, in.AllowedMembers); err != nil {
		return 0, nil, nil, fmt.Errorf("personal split payer: %w", err)
	}
	if len(in.Participants) > 0 && (len(in.Participants) != 1 || in.Participants[0] != in.PaidByUserID) {
		return 0, nil, nil, errors.New("personal split cannot include other participants")
	}
	if len(in.ExactMinor) > 0 || len(in.Percents) > 0 || len(in.Shares) > 0 {
		return 0, nil, nil, errors.New("personal split cannot include exact, percent, or shares split config")
	}
	if in.TaxMinor < 0 {
		return 0, nil, nil, fmt.Errorf("tax cents must be non-negative, got %d", in.TaxMinor)
	}
	if in.TipMinor < 0 {
		return 0, nil, nil, fmt.Errorf("tip cents must be non-negative, got %d", in.TipMinor)
	}
	if len(in.Items) > 0 {
		for i, item := range in.Items {
			if item.Quantity < 1 {
				return 0, nil, nil, fmt.Errorf("item %d (%q) quantity must be at least 1, got %d", i, item.Name, item.Quantity)
			}
			if len(item.AssignedUserIDs) > 0 {
				return 0, nil, nil, fmt.Errorf("personal split item %d (%q) cannot include assigned_user_ids", i, item.Name)
			}
		}
		if err := ValidateItemAllocationModes(in.Items); err != nil {
			return 0, nil, nil, err
		}
		if err := ValidateItemsTotal(in.Items, in.TaxMinor, in.TipMinor, in.AmountMinor, DefaultCurrency); err != nil {
			return 0, nil, nil, err
		}
	}
	return in.AmountMinor, map[string]int64{in.PaidByUserID: in.AmountMinor}, map[string]float64{in.PaidByUserID: 1}, nil
}

func computeEqualSplits(in SplitInput) (int64, map[string]int64, map[string]float64, error) {
	if in.AmountMinor <= 0 {
		return 0, nil, nil, fmt.Errorf("amount must be positive, got %d", in.AmountMinor)
	}
	if len(in.Participants) == 0 {
		return 0, nil, nil, errors.New("equal split requires at least one participant")
	}

	weights := make(map[string]int64, len(in.Participants))
	shareValues := make(map[string]float64, len(in.Participants))
	for _, userID := range in.Participants {
		if err := validateMember(userID, in.AllowedMembers); err != nil {
			return 0, nil, nil, fmt.Errorf("equal split participant: %w", err)
		}
		if _, dup := weights[userID]; dup {
			return 0, nil, nil, fmt.Errorf("duplicate participant %q in equal split", userID)
		}
		weights[userID] = 1
		shareValues[userID] = 1
	}

	owed, err := AllocateExactWeights(in.AmountMinor, weights)
	if err != nil {
		return 0, nil, nil, err
	}
	return in.AmountMinor, owed, shareValues, nil
}

func computeExactSplits(in SplitInput) (int64, map[string]int64, map[string]float64, error) {
	if in.AmountMinor <= 0 {
		return 0, nil, nil, fmt.Errorf("amount must be positive, got %d", in.AmountMinor)
	}
	if len(in.ExactMinor) == 0 {
		return 0, nil, nil, errors.New("exact split requires at least one entry")
	}

	sum := new(big.Int)
	owed := make(map[string]int64, len(in.ExactMinor))
	shareValues := make(map[string]float64, len(in.ExactMinor))
	for userID, cents := range in.ExactMinor {
		if err := validateMember(userID, in.AllowedMembers); err != nil {
			return 0, nil, nil, fmt.Errorf("exact split member: %w", err)
		}
		if cents < 0 {
			return 0, nil, nil, fmt.Errorf("exact split for %q must be non-negative, got %d", userID, cents)
		}
		owed[userID] = cents
		shareValues[userID] = float64(cents)
		sum.Add(sum, big.NewInt(cents))
	}

	expected := big.NewInt(in.AmountMinor)
	if sum.Cmp(expected) != 0 {
		return 0, nil, nil, fmt.Errorf("exact splits must sum to %s (got %s)", FormatMinor(in.AmountMinor), formatBigMinor(sum))
	}
	return in.AmountMinor, owed, shareValues, nil
}

func computePercentSplits(in SplitInput) (int64, map[string]int64, map[string]float64, error) {
	if in.AmountMinor <= 0 {
		return 0, nil, nil, fmt.Errorf("amount must be positive, got %d", in.AmountMinor)
	}
	if err := validatePercents(in.Percents, in.AllowedMembers); err != nil {
		return 0, nil, nil, err
	}

	owed, err := AllocateFloatWeights(in.AmountMinor, in.Percents)
	if err != nil {
		return 0, nil, nil, err
	}
	shareValues := make(map[string]float64, len(in.Percents))
	for userID, p := range in.Percents {
		shareValues[userID] = p
	}
	return in.AmountMinor, owed, shareValues, nil
}

func computeShareSplits(in SplitInput) (int64, map[string]int64, map[string]float64, error) {
	if in.AmountMinor <= 0 {
		return 0, nil, nil, fmt.Errorf("amount must be positive, got %d", in.AmountMinor)
	}
	if err := validateShares(in.Shares, in.AllowedMembers); err != nil {
		return 0, nil, nil, err
	}

	owed, err := AllocateFloatWeights(in.AmountMinor, in.Shares)
	if err != nil {
		return 0, nil, nil, err
	}
	shareValues := make(map[string]float64, len(in.Shares))
	for userID, s := range in.Shares {
		shareValues[userID] = s
	}
	return in.AmountMinor, owed, shareValues, nil
}

func computeItemizedSplits(in SplitInput) (int64, map[string]int64, map[string]float64, error) {
	if in.AmountMinor < 0 {
		return 0, nil, nil, fmt.Errorf("amount must be non-negative, got %d", in.AmountMinor)
	}
	if len(in.Items) == 0 {
		return 0, nil, nil, errors.New("itemized split requires at least one item")
	}
	if in.TaxMinor < 0 {
		return 0, nil, nil, fmt.Errorf("tax cents must be non-negative, got %d", in.TaxMinor)
	}
	if in.TipMinor < 0 {
		return 0, nil, nil, fmt.Errorf("tip cents must be non-negative, got %d", in.TipMinor)
	}

	preTaxSubtotal := make(map[string]int64)
	allAssigned := make(map[string]struct{})
	subtotalBig := new(big.Int)
	propItemsBig := new(big.Int)
	hasProportional := false

	for i, item := range in.Items {
		if item.Quantity < 1 {
			return 0, nil, nil, fmt.Errorf("item %d (%q) quantity must be at least 1, got %d", i, item.Name, item.Quantity)
		}
		mode := NormalizeItemAllocationMode(item.AllocationMode)
		if !mode.Valid() {
			return 0, nil, nil, fmt.Errorf("item %d (%q) has invalid allocation_mode %q", i, item.Name, item.AllocationMode)
		}
		if mode == ItemAllocationProportional {
			if item.AmountMinor < -MaxLedgerAmountMinor || item.AmountMinor > MaxLedgerAmountMinor {
				return 0, nil, nil, fmt.Errorf("proportional item %d (%q) amount_minor out of allowed range, got %d", i, item.Name, item.AmountMinor)
			}
			if len(item.AssignedUserIDs) > 0 {
				return 0, nil, nil, fmt.Errorf("proportional item %d (%q) cannot include assigned_user_ids", i, item.Name)
			}
			if item.AmountMinor < 0 && strings.TrimSpace(item.Category) != "" {
				return 0, nil, nil, fmt.Errorf("negative proportional item %d (%q) cannot have an explicit category", i, item.Name)
			}
			hasProportional = true
			propItemsBig.Add(propItemsBig, big.NewInt(item.AmountMinor))
			continue
		}
		if item.AmountMinor < 0 {
			return 0, nil, nil, fmt.Errorf("item %d (%q) amount must be non-negative, got %d", i, item.Name, item.AmountMinor)
		}
		if len(item.AssignedUserIDs) == 0 {
			return 0, nil, nil, fmt.Errorf("item %d (%q) must be assigned to at least one member", i, item.Name)
		}

		itemWeights := make(map[string]int64, len(item.AssignedUserIDs))
		for _, userID := range item.AssignedUserIDs {
			if err := validateMember(userID, in.AllowedMembers); err != nil {
				return 0, nil, nil, fmt.Errorf("item %d (%q) assignee: %w", i, item.Name, err)
			}
			if _, dup := itemWeights[userID]; dup {
				return 0, nil, nil, fmt.Errorf("item %d (%q) has duplicate assignee %q", i, item.Name, userID)
			}
			itemWeights[userID] = 1
			allAssigned[userID] = struct{}{}
			if _, exists := preTaxSubtotal[userID]; !exists {
				preTaxSubtotal[userID] = 0
			}
		}

		itemAlloc, err := AllocateExactWeights(item.AmountMinor, itemWeights)
		if err != nil {
			return 0, nil, nil, fmt.Errorf("item %d (%q): %w", i, item.Name, err)
		}
		subtotalBig.Add(subtotalBig, big.NewInt(item.AmountMinor))
		if !subtotalBig.IsInt64() {
			return 0, nil, nil, errors.New("itemized assigned subtotal overflows int64")
		}
		for userID, cents := range itemAlloc {
			preTaxSubtotal[userID] += cents
		}
	}

	if hasProportional && subtotalBig.Sign() <= 0 {
		return 0, nil, nil, errors.New("proportional items require assigned items with a positive subtotal")
	}

	propNetBig := new(big.Int).Add(big.NewInt(in.TaxMinor), big.NewInt(in.TipMinor))
	propNetBig.Add(propNetBig, propItemsBig)
	computedTotalBig := new(big.Int).Add(subtotalBig, propNetBig)
	if computedTotalBig.Sign() <= 0 {
		return 0, nil, nil, errors.New("itemized grand total must be positive")
	}
	if !computedTotalBig.IsInt64() {
		return 0, nil, nil, errors.New("itemized grand total overflows int64")
	}
	if !propNetBig.IsInt64() {
		return 0, nil, nil, errors.New("net proportional total overflows int64")
	}
	computedTotal := computedTotalBig.Int64()
	if in.AmountMinor > 0 && in.AmountMinor != computedTotal {
		return 0, nil, nil, fmt.Errorf("itemized amount %s does not match computed grand total %s", FormatMinor(in.AmountMinor), FormatMinor(computedTotal))
	}

	// Allocate netted proportional charges (tax + tip + proportional items) once
	// proportionally to pre-tax subtotals of assigned items, or equally if subtotal is zero.
	propWeights := preTaxSubtotal
	if subtotalBig.Sign() == 0 {
		propWeights = make(map[string]int64, len(allAssigned))
		for userID := range allAssigned {
			propWeights[userID] = 1
		}
	}

	propAlloc, err := AllocateSignedExactWeights(propNetBig.Int64(), propWeights)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("proportional allocation: %w", err)
	}

	owed := make(map[string]int64, len(preTaxSubtotal))
	shareValues := make(map[string]float64, len(preTaxSubtotal))
	for userID, sub := range preTaxSubtotal {
		finalOwed := sub + propAlloc[userID]
		if finalOwed < 0 {
			return 0, nil, nil, fmt.Errorf("proportional discounts push member %q share negative (%s)", userID, FormatMinor(finalOwed))
		}
		owed[userID] = finalOwed
		shareValues[userID] = float64(sub)
	}
	return computedTotal, owed, shareValues, nil
}

// ValidateDefaultSplitConfig validates a group's default split rule against groupMemberIDs.
// Supported default modes are equal, percent, and shares.
func ValidateDefaultSplitConfig(cfg DefaultSplitConfig, groupMemberIDs []string) error {
	allowed, err := buildMemberSet(groupMemberIDs)
	if err != nil {
		return err
	}

	switch cfg.Mode {
	case SplitEqual:
		seen := make(map[string]struct{}, len(cfg.Participants))
		for _, userID := range cfg.Participants {
			if err := validateMember(userID, allowed); err != nil {
				return fmt.Errorf("default equal split participant: %w", err)
			}
			if _, dup := seen[userID]; dup {
				return fmt.Errorf("duplicate participant %q in default equal split", userID)
			}
			seen[userID] = struct{}{}
		}
		return nil
	case SplitPercent:
		return validatePercents(cfg.Percents, allowed)
	case SplitShares:
		return validateShares(cfg.Shares, allowed)
	default:
		return fmt.Errorf("unsupported default split mode %q", cfg.Mode)
	}
}

// ApplyDefaultSplit computes splits for amountMinor using cfg and groupMemberIDs.
// If cfg.Mode is equal and cfg.Participants is empty, all groupMemberIDs participate.
func ApplyDefaultSplit(cfg DefaultSplitConfig, groupMemberIDs []string, amountMinor int64) (SplitResult, error) {
	if err := ValidateDefaultSplitConfig(cfg, groupMemberIDs); err != nil {
		return SplitResult{}, err
	}
	allowed, err := buildMemberSet(groupMemberIDs)
	if err != nil {
		return SplitResult{}, err
	}

	in := SplitInput{
		Mode:           cfg.Mode,
		AmountMinor:    amountMinor,
		AllowedMembers: allowed,
	}
	switch cfg.Mode {
	case SplitEqual:
		if len(cfg.Participants) == 0 {
			in.Participants = slices.Clone(groupMemberIDs)
		} else {
			in.Participants = slices.Clone(cfg.Participants)
		}
	case SplitPercent:
		in.Percents = cloneFloat64Map(cfg.Percents)
	case SplitShares:
		in.Shares = cloneFloat64Map(cfg.Shares)
	default:
		return SplitResult{}, fmt.Errorf("unsupported default split mode %q", cfg.Mode)
	}
	return ComputeSplits(in)
}

func validatePercents(percents map[string]float64, allowed map[string]struct{}) error {
	if len(percents) == 0 {
		return errors.New("percent split requires at least one entry")
	}

	sum := new(big.Rat)
	for userID, p := range percents {
		if err := validateMember(userID, allowed); err != nil {
			return fmt.Errorf("percent split member: %w", err)
		}
		if math.IsNaN(p) || math.IsInf(p, 0) {
			return fmt.Errorf("percent for %q must be finite, got %v", userID, p)
		}
		if p < 0 {
			return fmt.Errorf("percent for %q must be non-negative, got %v", userID, p)
		}
		s := strconv.FormatFloat(p, 'f', -1, 64)
		r, ok := new(big.Rat).SetString(s)
		if !ok {
			return fmt.Errorf("percent for %q cannot be parsed: %q", userID, s)
		}
		sum.Add(sum, r)
	}

	diff := new(big.Rat).Sub(sum, percentTarget)
	diff.Abs(diff)
	if diff.Cmp(percentTolerance) > 0 {
		sumFloat, _ := sum.Float64()
		return fmt.Errorf("percent splits must sum to 100%% (±0.05%%), got %.4f%%", sumFloat)
	}
	return nil
}

func validateShares(shares map[string]float64, allowed map[string]struct{}) error {
	if len(shares) == 0 {
		return errors.New("shares split requires at least one entry")
	}
	for userID, s := range shares {
		if err := validateMember(userID, allowed); err != nil {
			return fmt.Errorf("shares split member: %w", err)
		}
		if math.IsNaN(s) || math.IsInf(s, 0) {
			return fmt.Errorf("share weight for %q must be finite, got %v", userID, s)
		}
		if s <= 0 {
			return fmt.Errorf("share weight for %q must be positive, got %v", userID, s)
		}
	}
	return nil
}

func validateMember(userID string, allowed map[string]struct{}) error {
	if userID == "" {
		return errors.New("user ID must not be empty")
	}
	if allowed != nil {
		if _, ok := allowed[userID]; !ok {
			return fmt.Errorf("user %q is not a group member", userID)
		}
	}
	return nil
}

func buildMemberSet(memberIDs []string) (map[string]struct{}, error) {
	if len(memberIDs) == 0 {
		return nil, errors.New("group must have at least one member")
	}
	set := make(map[string]struct{}, len(memberIDs))
	for _, id := range memberIDs {
		if id == "" {
			return nil, errors.New("group member ID must not be empty")
		}
		if _, dup := set[id]; dup {
			return nil, fmt.Errorf("duplicate group member %q", id)
		}
		set[id] = struct{}{}
	}
	return set, nil
}

func buildSplitResult(totalMinor int64, owedByUser map[string]int64, shareValues map[string]float64) SplitResult {
	userIDs := make([]string, 0, len(owedByUser))
	for userID := range owedByUser {
		userIDs = append(userIDs, userID)
	}
	slices.Sort(userIDs)

	shares := make([]SplitShare, len(userIDs))
	owedCopy := make(map[string]int64, len(userIDs))
	for i, userID := range userIDs {
		owed := owedByUser[userID]
		owedCopy[userID] = owed
		shares[i] = SplitShare{
			UserID:     userID,
			OwedMinor:  owed,
			ShareValue: shareValues[userID],
		}
	}

	return SplitResult{
		TotalMinor: totalMinor,
		Shares:     shares,
		OwedByUser: owedCopy,
	}
}

func formatBigMinor(v *big.Int) string {
	if v.IsInt64() {
		return FormatMinor(v.Int64())
	}
	neg := v.Sign() < 0
	abs := new(big.Int).Abs(v)
	hundred := big.NewInt(100)
	dollars, rem := new(big.Int).QuoRem(abs, hundred, new(big.Int))
	if neg {
		return fmt.Sprintf("-$%s.%02d", dollars.String(), rem.Int64())
	}
	return fmt.Sprintf("$%s.%02d", dollars.String(), rem.Int64())
}

func cloneFloat64Map(src map[string]float64) map[string]float64 {
	if src == nil {
		return nil
	}
	dst := make(map[string]float64, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
