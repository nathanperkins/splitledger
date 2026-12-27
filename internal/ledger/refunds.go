package ledger

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
)

// RefundMode identifies how a linked refund's credits are distributed across members.
type RefundMode string

const (
	RefundFull         RefundMode = "full"
	RefundItems        RefundMode = "items"
	RefundProportional RefundMode = "proportional"
	RefundCustom       RefundMode = "custom"
)

// Valid reports whether m is a supported refund mode.
func (m RefundMode) Valid() bool {
	switch m {
	case RefundFull, RefundItems, RefundProportional, RefundCustom:
		return true
	default:
		return false
	}
}

// RefundStatus tracks whether a refund credit is awaiting posting or confirmed.
type RefundStatus string

const (
	RefundPending   RefundStatus = "pending"
	RefundConfirmed RefundStatus = "confirmed"
)

// Valid reports whether s is a supported refund status.
func (s RefundStatus) Valid() bool {
	switch s {
	case RefundPending, RefundConfirmed:
		return true
	default:
		return false
	}
}

// RefundItemSelection identifies a line item and returned quantity inside an items-mode refund.
// AmountMinor holds the allocated refund total for this item (including proportional tax/tip or override).
type RefundItemSelection struct {
	ExpenseItemID string `json:"expense_item_id"`
	Quantity      int    `json:"quantity"`
	AmountMinor   int64  `json:"amount_minor"`
}

// Refund represents a linked merchant refund tied to an existing expense.
type Refund struct {
	ID               string
	ExpenseID        string
	Description      string
	RefundDate       string
	AmountMinor      int64
	Currency         string
	ReceivedByUserID string
	Mode             RefundMode
	Status           RefundStatus
	RefundedItems    []RefundItemSelection
	CreditedByUser   map[string]int64
	Deleted          bool
}

// RefundUserSnapshot is an immutable record of a confirmed refund as settled
// beneath a specific user's checkpoint.
type RefundUserSnapshot struct {
	RefundID         string
	ExpenseID        string
	UserCheckpointID string
	UserID           string
	Description      string
	RefundDate       string
	AmountMinor      int64
	ReceivedByUserID string
	CreditedMinor    int64
	UserNetMinor     int64
	CreditedByUser   map[string]int64
}

// RefundSplitInput holds the parameters required to compute exact refund credits.
type RefundSplitInput struct {
	Mode               RefundMode
	ParentSplitMode    SplitMode
	ParentAmountMinor  int64
	ParentOwedByUser   map[string]int64
	ParentItems        []ExpenseItem
	ParentTaxMinor     int64
	ParentTipMinor     int64
	PriorRefundedQty   map[string]int
	SelectedItems      []RefundItemSelection
	AmountMinor        int64
	MaxRefundableMinor *int64
	CustomCredits      map[string]int64
	AllowedMembers     map[string]struct{}
}

// RefundSplitResult is the validated, exact-sum credit allocation for a refund.
type RefundSplitResult struct {
	AmountMinor    int64
	CreditedByUser map[string]int64
	Items          []RefundItemSelection
}

// RefundUserNet returns the net effect of r on userID (credited - received),
// or 0 if r is soft-deleted or still pending.
func RefundUserNet(r Refund, userID string) int64 {
	if r.Deleted || r.Status == RefundPending {
		return 0
	}
	var received int64
	if r.ReceivedByUserID == userID {
		received = r.AmountMinor
	}
	return r.CreditedByUser[userID] - received
}

// ComputeRefundSplits validates in and computes exact per-member refund credits
// whose sum strictly equals AmountMinor.
func ComputeRefundSplits(in RefundSplitInput) (RefundSplitResult, error) {
	if !in.Mode.Valid() {
		return RefundSplitResult{}, fmt.Errorf("invalid refund mode %q", in.Mode)
	}
	if in.AmountMinor < 0 {
		return RefundSplitResult{}, fmt.Errorf("refund amount must be non-negative, got %d", in.AmountMinor)
	}
	if in.AmountMinor > MaxLedgerAmountMinor {
		return RefundSplitResult{}, fmt.Errorf("refund amount %d exceeds maximum %d", in.AmountMinor, MaxLedgerAmountMinor)
	}

	switch in.Mode {
	case RefundFull:
		return computeFullRefundSplits(in)
	case RefundItems:
		return computeItemRefundSplits(in)
	case RefundProportional:
		return computeProportionalRefundSplits(in)
	case RefundCustom:
		return computeCustomRefundSplits(in)
	default:
		return RefundSplitResult{}, fmt.Errorf("invalid refund mode %q", in.Mode)
	}
}

func computeFullRefundSplits(in RefundSplitInput) (RefundSplitResult, error) {
	if in.ParentAmountMinor <= 0 {
		return RefundSplitResult{}, fmt.Errorf("parent expense amount must be positive, got %d", in.ParentAmountMinor)
	}
	if in.ParentAmountMinor > MaxLedgerAmountMinor {
		return RefundSplitResult{}, fmt.Errorf("parent expense amount %d exceeds maximum %d", in.ParentAmountMinor, MaxLedgerAmountMinor)
	}
	if in.AmountMinor > 0 && in.AmountMinor != in.ParentAmountMinor {
		return RefundSplitResult{}, fmt.Errorf("full refund amount %s must match parent expense amount %s",
			FormatMinor(in.AmountMinor), FormatMinor(in.ParentAmountMinor))
	}
	if err := checkMaxRefundable(in.ParentAmountMinor, in.MaxRefundableMinor); err != nil {
		return RefundSplitResult{}, err
	}
	if err := validateCreditMapSum(in.ParentOwedByUser, in.ParentAmountMinor, in.AllowedMembers, "parent split"); err != nil {
		return RefundSplitResult{}, err
	}
	return RefundSplitResult{
		AmountMinor:    in.ParentAmountMinor,
		CreditedByUser: cloneInt64Map(in.ParentOwedByUser),
		Items:          []RefundItemSelection{},
	}, nil
}

func computeItemRefundSplits(in RefundSplitInput) (RefundSplitResult, error) {
	if len(in.SelectedItems) == 0 {
		return RefundSplitResult{}, errors.New("items refund requires at least one selected item")
	}
	if in.ParentTaxMinor < 0 {
		return RefundSplitResult{}, fmt.Errorf("parent tax cents must be non-negative, got %d", in.ParentTaxMinor)
	}
	if in.ParentTipMinor < 0 {
		return RefundSplitResult{}, fmt.Errorf("parent tip cents must be non-negative, got %d", in.ParentTipMinor)
	}

	parentByID := make(map[string]ExpenseItem, len(in.ParentItems))
	parentSubtotal := new(big.Int)
	parentPropItems := new(big.Int)
	for _, item := range in.ParentItems {
		if item.ID == "" {
			return RefundSplitResult{}, errors.New("parent expense item ID must not be empty")
		}
		if item.Quantity < 1 {
			return RefundSplitResult{}, fmt.Errorf("parent item %q quantity must be at least 1, got %d", item.Name, item.Quantity)
		}
		mode := NormalizeItemAllocationMode(item.AllocationMode)
		if !mode.Valid() {
			return RefundSplitResult{}, fmt.Errorf("parent item %q has invalid allocation_mode %q", item.Name, item.AllocationMode)
		}
		if mode != ItemAllocationProportional && item.AmountMinor < 0 {
			return RefundSplitResult{}, fmt.Errorf("parent item %q amount must be non-negative, got %d", item.Name, item.AmountMinor)
		}
		parentByID[item.ID] = item
		if mode == ItemAllocationProportional {
			parentPropItems.Add(parentPropItems, big.NewInt(item.AmountMinor))
		} else {
			parentSubtotal.Add(parentSubtotal, big.NewInt(item.AmountMinor))
		}
	}

	parentIsNonItemized := in.ParentSplitMode != "" && in.ParentSplitMode != SplitItemized
	validatedParentOwed := false
	validateParentOwed := func() error {
		if validatedParentOwed {
			return nil
		}
		if len(in.ParentOwedByUser) == 0 {
			return errors.New("items refund requires non-empty parent splits when items have no assigned members")
		}
		for uid, w := range in.ParentOwedByUser {
			if err := validateMember(uid, in.AllowedMembers); err != nil {
				return fmt.Errorf("parent split member: %w", err)
			}
			if w < 0 {
				return fmt.Errorf("parent split for %q must be non-negative, got %d", uid, w)
			}
		}
		validatedParentOwed = true
		return nil
	}

	seen := make(map[string]struct{}, len(in.SelectedItems))
	returnedSubs := make(map[string]int64, len(in.SelectedItems))
	selectedSubTotal := new(big.Int)

	for _, sel := range in.SelectedItems {
		if sel.ExpenseItemID == "" {
			return RefundSplitResult{}, errors.New("selected expense_item_id must not be empty")
		}
		if _, dup := seen[sel.ExpenseItemID]; dup {
			return RefundSplitResult{}, fmt.Errorf("duplicate selected expense item %q", sel.ExpenseItemID)
		}
		seen[sel.ExpenseItemID] = struct{}{}

		item, ok := parentByID[sel.ExpenseItemID]
		if !ok {
			return RefundSplitResult{}, fmt.Errorf("expense item %q does not belong to parent expense", sel.ExpenseItemID)
		}
		if NormalizeItemAllocationMode(item.AllocationMode) == ItemAllocationProportional {
			return RefundSplitResult{}, fmt.Errorf("cannot directly refund proportional item %q", item.Name)
		}
		if sel.Quantity < 1 {
			return RefundSplitResult{}, fmt.Errorf("item %q refund quantity must be at least 1, got %d", item.Name, sel.Quantity)
		}
		if parentIsNonItemized || len(item.AssignedUserIDs) == 0 {
			if err := validateParentOwed(); err != nil {
				if len(in.ParentOwedByUser) == 0 && !parentIsNonItemized {
					return RefundSplitResult{}, fmt.Errorf("item %q has no assigned members", item.Name)
				}
				return RefundSplitResult{}, err
			}
		} else {
			seenAssignees := make(map[string]struct{}, len(item.AssignedUserIDs))
			for _, uid := range item.AssignedUserIDs {
				if err := validateMember(uid, in.AllowedMembers); err != nil {
					return RefundSplitResult{}, fmt.Errorf("item %q assignee: %w", item.Name, err)
				}
				if _, dup := seenAssignees[uid]; dup {
					return RefundSplitResult{}, fmt.Errorf("item %q has duplicate assignee %q", item.Name, uid)
				}
				seenAssignees[uid] = struct{}{}
			}
		}

		prior := in.PriorRefundedQty[item.ID]
		if prior < 0 {
			return RefundSplitResult{}, fmt.Errorf("item %q has negative prior refunded quantity %d", item.Name, prior)
		}
		remaining := item.Quantity - prior
		if remaining < 0 {
			remaining = 0
		}
		if sel.Quantity > remaining {
			return RefundSplitResult{}, fmt.Errorf("cannot refund quantity %d of %q: only %d remains refundable",
				sel.Quantity, item.Name, remaining)
		}

		retSub := roundHalfUpBigRatio(big.NewInt(item.AmountMinor), big.NewInt(int64(sel.Quantity)), big.NewInt(int64(item.Quantity)))
		if !retSub.IsInt64() {
			return RefundSplitResult{}, fmt.Errorf("item %q returned subtotal overflows int64", item.Name)
		}
		returnedSubs[item.ID] = retSub.Int64()
		selectedSubTotal.Add(selectedSubTotal, retSub)
	}

	parentPropNet := new(big.Int).Add(big.NewInt(in.ParentTaxMinor), big.NewInt(in.ParentTipMinor))
	parentPropNet.Add(parentPropNet, parentPropItems)
	extraTotal := new(big.Int)
	if parentSubtotal.Sign() > 0 && parentPropNet.Sign() != 0 && selectedSubTotal.Sign() > 0 {
		if parentPropNet.Sign() > 0 {
			extraTotal = roundHalfUpBigRatio(parentPropNet, selectedSubTotal, parentSubtotal)
		} else {
			absNet := new(big.Int).Abs(parentPropNet)
			extraTotal = new(big.Int).Neg(roundHalfUpBigRatio(absNet, selectedSubTotal, parentSubtotal))
		}
	}
	defaultTotalBig := new(big.Int).Add(selectedSubTotal, extraTotal)
	if !defaultTotalBig.IsInt64() {
		return RefundSplitResult{}, errors.New("computed item refund total overflows int64")
	}

	targetAmount := defaultTotalBig.Int64()
	if in.AmountMinor > 0 {
		targetAmount = in.AmountMinor
		if err := checkMaxRefundable(targetAmount, in.MaxRefundableMinor); err != nil {
			return RefundSplitResult{}, err
		}
	} else {
		if defaultTotalBig.Sign() <= 0 {
			return RefundSplitResult{}, errors.New("computed item refund total is non-positive due to proportional discounts; specify an explicit refund amount")
		}
		if in.MaxRefundableMinor != nil {
			maxCap := *in.MaxRefundableMinor
			if maxCap < 0 {
				maxCap = 0
			}
			if targetAmount > maxCap {
				if maxCap == 0 {
					return RefundSplitResult{}, fmt.Errorf("refund amount %s exceeds remaining refundable balance (%s)",
						FormatMinor(targetAmount), FormatMinor(0))
				}
				targetAmount = maxCap
			}
		}
	}
	if targetAmount <= 0 {
		return RefundSplitResult{}, errors.New("refund amount must be positive")
	}
	if targetAmount > MaxLedgerAmountMinor {
		return RefundSplitResult{}, fmt.Errorf("refund amount %d exceeds maximum %d", targetAmount, MaxLedgerAmountMinor)
	}

	lineWeights := returnedSubs
	if selectedSubTotal.Sign() == 0 {
		lineWeights = make(map[string]int64, len(in.SelectedItems))
		for _, sel := range in.SelectedItems {
			lineWeights[sel.ExpenseItemID] = 1
		}
	}

	lineAlloc, err := AllocateExactWeights(targetAmount, lineWeights)
	if err != nil {
		return RefundSplitResult{}, fmt.Errorf("allocate item refund amounts: %w", err)
	}

	outItems := make([]RefundItemSelection, 0, len(in.SelectedItems))
	for _, sel := range in.SelectedItems {
		item := parentByID[sel.ExpenseItemID]
		outItems = append(outItems, RefundItemSelection{
			ExpenseItemID: item.ID,
			Quantity:      sel.Quantity,
			AmountMinor:   lineAlloc[item.ID],
		})
	}

	var credited map[string]int64
	if parentIsNonItemized {
		// On non-itemized parents, allocate the entire item refund once against
		// the parent's owed_minor weights to avoid per-item rounding drift.
		credited, err = AllocateExactWeights(targetAmount, in.ParentOwedByUser)
		if err != nil {
			return RefundSplitResult{}, fmt.Errorf("allocate item refund by parent split: %w", err)
		}
	} else {
		credited = make(map[string]int64)
		for _, sel := range in.SelectedItems {
			item := parentByID[sel.ExpenseItemID]
			lineMinor := lineAlloc[item.ID]

			var weights map[string]int64
			if len(item.AssignedUserIDs) == 0 {
				weights = in.ParentOwedByUser
			} else {
				weights = make(map[string]int64, len(item.AssignedUserIDs))
				for _, uid := range item.AssignedUserIDs {
					weights[uid] = 1
				}
			}
			itemCredits, allocErr := AllocateExactWeights(lineMinor, weights)
			if allocErr != nil {
				return RefundSplitResult{}, fmt.Errorf("allocate item %q credits: %w", item.Name, allocErr)
			}
			for uid, c := range itemCredits {
				credited[uid] += c
			}
		}
	}

	return RefundSplitResult{
		AmountMinor:    targetAmount,
		CreditedByUser: credited,
		Items:          outItems,
	}, nil
}

func computeProportionalRefundSplits(in RefundSplitInput) (RefundSplitResult, error) {
	if in.AmountMinor <= 0 {
		return RefundSplitResult{}, fmt.Errorf("proportional refund amount must be positive, got %d", in.AmountMinor)
	}
	if err := checkMaxRefundable(in.AmountMinor, in.MaxRefundableMinor); err != nil {
		return RefundSplitResult{}, err
	}
	if len(in.ParentOwedByUser) == 0 {
		return RefundSplitResult{}, errors.New("proportional refund requires non-empty parent splits")
	}
	for uid, w := range in.ParentOwedByUser {
		if err := validateMember(uid, in.AllowedMembers); err != nil {
			return RefundSplitResult{}, fmt.Errorf("parent split member: %w", err)
		}
		if w < 0 {
			return RefundSplitResult{}, fmt.Errorf("parent split for %q must be non-negative, got %d", uid, w)
		}
	}
	credited, err := AllocateExactWeights(in.AmountMinor, in.ParentOwedByUser)
	if err != nil {
		return RefundSplitResult{}, fmt.Errorf("proportional refund allocation: %w", err)
	}
	return RefundSplitResult{
		AmountMinor:    in.AmountMinor,
		CreditedByUser: credited,
		Items:          []RefundItemSelection{},
	}, nil
}

func computeCustomRefundSplits(in RefundSplitInput) (RefundSplitResult, error) {
	if in.AmountMinor <= 0 {
		return RefundSplitResult{}, fmt.Errorf("custom refund amount must be positive, got %d", in.AmountMinor)
	}
	if err := checkMaxRefundable(in.AmountMinor, in.MaxRefundableMinor); err != nil {
		return RefundSplitResult{}, err
	}
	if err := validateCreditMapSum(in.CustomCredits, in.AmountMinor, in.AllowedMembers, "custom credit"); err != nil {
		return RefundSplitResult{}, err
	}
	return RefundSplitResult{
		AmountMinor:    in.AmountMinor,
		CreditedByUser: cloneInt64Map(in.CustomCredits),
		Items:          []RefundItemSelection{},
	}, nil
}

func checkMaxRefundable(amount int64, maxCap *int64) error {
	if maxCap == nil {
		return nil
	}
	capVal := *maxCap
	if capVal < 0 {
		capVal = 0
	}
	if amount > capVal {
		return fmt.Errorf("refund amount %s exceeds remaining refundable balance (%s)",
			FormatMinor(amount), FormatMinor(capVal))
	}
	return nil
}

func validateCreditMapSum(credits map[string]int64, expectedMinor int64, allowed map[string]struct{}, label string) error {
	if len(credits) == 0 {
		return fmt.Errorf("%s entries must not be empty", label)
	}
	sum := new(big.Int)
	for uid, cents := range credits {
		if err := validateMember(uid, allowed); err != nil {
			return fmt.Errorf("%s member: %w", label, err)
		}
		if cents < 0 {
			return fmt.Errorf("%s for %q must be non-negative, got %d", label, uid, cents)
		}
		sum.Add(sum, big.NewInt(cents))
	}
	if sum.Cmp(big.NewInt(expectedMinor)) != 0 {
		return fmt.Errorf("%s amounts must sum to %s (got %s)", label, FormatMinor(expectedMinor), formatBigMinor(sum))
	}
	return nil
}

func roundHalfUpBigRatio(a, b, d *big.Int) *big.Int {
	num := new(big.Int).Mul(a, b)
	twoNum := new(big.Int).Lsh(num, 1)
	twoNum.Add(twoNum, d)
	twoDenom := new(big.Int).Lsh(d, 1)
	return new(big.Int).Quo(twoNum, twoDenom)
}

func refundInvolvesUser(r Refund, userID string) bool {
	return r.ReceivedByUserID == userID || r.CreditedByUser[userID] != 0
}

func cloneRefund(r Refund) Refund {
	r.CreditedByUser = cloneInt64Map(r.CreditedByUser)
	if r.RefundedItems == nil {
		r.RefundedItems = []RefundItemSelection{}
	} else {
		r.RefundedItems = slices.Clone(r.RefundedItems)
	}
	return r
}
