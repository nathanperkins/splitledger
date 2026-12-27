package ledger

import (
	"math"
	"testing"
)

func TestCanonicalizeItemCategory(t *testing.T) {
	groupCats := []string{"Groceries", "Gaming", "Household", "Other"}

	// Empty inherits parent.
	if got, err := CanonicalizeItemCategory("", "Groceries", groupCats); err != nil || got != "" {
		t.Fatalf("empty = (%q, %v), want (\"\", nil)", got, err)
	}
	// Matching parent (case-insensitive) collapses to "".
	if got, err := CanonicalizeItemCategory("groceries", "Groceries", groupCats); err != nil || got != "" {
		t.Fatalf("matching parent = (%q, %v), want (\"\", nil)", got, err)
	}
	// Valid override returns canonical group casing.
	if got, err := CanonicalizeItemCategory("gaming", "Groceries", groupCats); err != nil || got != "Gaming" {
		t.Fatalf("valid override = (%q, %v), want (\"Gaming\", nil)", got, err)
	}
	// Unknown category rejected.
	if _, err := CanonicalizeItemCategory("UnknownCat", "Groceries", groupCats); err == nil {
		t.Fatal("expected error for unknown item category")
	}
}

func TestValidateItemsTotal(t *testing.T) {
	items := []ExpenseItem{
		{Name: "Milk", AmountMinor: 1000, Quantity: 1},
		{Name: "Game", AmountMinor: 2500, Quantity: 1},
	}
	if err := ValidateItemsTotal(items, 300, 200, 4000, "USD"); err != nil {
		t.Fatalf("expected valid total, got %v", err)
	}
	if err := ValidateItemsTotal(items, 300, 200, 3999, "USD"); err == nil {
		t.Fatal("expected mismatch error for 4000 != 3999")
	}
	// Empty items always valid.
	if err := ValidateItemsTotal(nil, 0, 0, 1000, "USD"); err != nil {
		t.Fatalf("empty items should pass, got %v", err)
	}
	// Overflow guarded with big.Int.
	overflowItems := []ExpenseItem{
		{Name: "Huge1", AmountMinor: math.MaxInt64, Quantity: 1},
		{Name: "Huge2", AmountMinor: 1, Quantity: 1},
	}
	if err := ValidateItemsTotal(overflowItems, 0, 0, math.MaxInt64, "USD"); err == nil {
		t.Fatal("expected error on big.Int overflow sum")
	}
}

func TestAllocateExpenseCategoriesExactTaxTipAndNoDoubleCount(t *testing.T) {
	// Mixed Costco receipt: 3 categories where tax+tip produce fractional cents requiring largest-remainder rounding.
	items := []ExpenseItem{
		{ID: "i1", Name: "Produce", AmountMinor: 1000, Quantity: 1, Category: ""},            // inherits Groceries
		{ID: "i2", Name: "Headset", AmountMinor: 1000, Quantity: 1, Category: "Gaming"},      // override Gaming
		{ID: "i3", Name: "Dish Soap", AmountMinor: 1000, Quantity: 1, Category: "Household"}, // override Household
	}
	// Subtotal 3000 + propNet (tax 100 + tip 1 = 101) = 3101.
	// propNet 101 split 3 ways = 33, 33, 33 with remainder 2 -> alphabetically first two ("Gaming", "Groceries") get +1.
	alloc := AllocateExpenseCategories("Groceries", 3101, items, 100, 1, nil)
	if len(alloc) != 3 {
		t.Fatalf("expected 3 categories, got %+v", alloc)
	}
	var sum int64
	for _, v := range alloc {
		sum += v
	}
	if sum != 3101 {
		t.Fatalf("category sum = %d, want 3101 (no double-counting!)", sum)
	}
	if alloc["Gaming"] != 1034 || alloc["Groceries"] != 1034 || alloc["Household"] != 1033 {
		t.Fatalf("unexpected largest-remainder alloc: %+v", alloc)
	}

	// All items inheriting parent -> single category with full amount.
	inheritItems := []ExpenseItem{
		{ID: "a", Name: "Apples", AmountMinor: 500, Quantity: 1, Category: ""},
		{ID: "b", Name: "Bananas", AmountMinor: 500, Quantity: 1, Category: ""},
	}
	inheritAlloc := AllocateExpenseCategories("Groceries", 1100, inheritItems, 100, 0, nil)
	if len(inheritAlloc) != 1 || inheritAlloc["Groceries"] != 1100 {
		t.Fatalf("all-inherit alloc = %+v, want {Groceries:1100}", inheritAlloc)
	}

	// Legacy unreconciled row falls back strictly to parent category.
	legacyAlloc := AllocateExpenseCategories("Groceries", 5000, items, 100, 1, nil)
	if len(legacyAlloc) != 1 || legacyAlloc["Groceries"] != 5000 {
		t.Fatalf("legacy unreconciled alloc = %+v, want {Groceries:5000}", legacyAlloc)
	}

	// Zero-subtotal items with tax/tip allocate evenly by item count.
	zeroItems := []ExpenseItem{
		{ID: "z1", Name: "Free Sample", AmountMinor: 0, Quantity: 1, Category: ""},
		{ID: "z2", Name: "Promo DLC", AmountMinor: 0, Quantity: 1, Category: "Gaming"},
	}
	zeroAlloc := AllocateExpenseCategories("Groceries", 101, zeroItems, 101, 0, nil)
	if zeroAlloc["Gaming"]+zeroAlloc["Groceries"] != 101 {
		t.Fatalf("zero-subtotal alloc sum = %+v, want 101", zeroAlloc)
	}
}

func TestAllocateRefundCategories(t *testing.T) {
	items := []ExpenseItem{
		{ID: "groc", Name: "Cheese", AmountMinor: 8000, Quantity: 1, Category: ""},
		{ID: "game", Name: "Controller", AmountMinor: 2000, Quantity: 1, Category: "Gaming"},
	}
	// Parent total = 10000 + 1000 tax = 11000 -> Groceries 8800, Gaming 2200.

	// 1. Itemized refund targeting only Gaming item (with tax: 2200).
	itemRef := Refund{
		ID:          "r1",
		Mode:        RefundItems,
		AmountMinor: 2200,
		RefundedItems: []RefundItemSelection{
			{ExpenseItemID: "game", Quantity: 1, AmountMinor: 2200},
		},
	}
	gotItem := AllocateRefundCategories("Groceries", 11000, items, 1000, 0, itemRef, nil)
	if len(gotItem) != 1 || gotItem["Gaming"] != 2200 {
		t.Fatalf("itemized refund alloc = %+v, want {Gaming:2200}", gotItem)
	}

	// 2. Non-itemized proportional refund ($11.00 = 1100) splits 80/20 -> Groceries 880, Gaming 220.
	propRef := Refund{
		ID:          "r2",
		Mode:        RefundProportional,
		AmountMinor: 1100,
	}
	gotProp := AllocateRefundCategories("Groceries", 11000, items, 1000, 0, propRef, nil)
	if gotProp["Groceries"] != 880 || gotProp["Gaming"] != 220 {
		t.Fatalf("proportional refund alloc = %+v, want {Groceries:880, Gaming:220}", gotProp)
	}

	// 3. Full refund matches parent slices exactly.
	fullRef := Refund{
		ID:          "r3",
		Mode:        RefundFull,
		AmountMinor: 11000,
	}
	gotFull := AllocateRefundCategories("Groceries", 11000, items, 1000, 0, fullRef, nil)
	if gotFull["Groceries"] != 8800 || gotFull["Gaming"] != 2200 {
		t.Fatalf("full refund alloc = %+v, want {Groceries:8800, Gaming:2200}", gotFull)
	}
}

func TestAllocateRefundCategoriesGuardsAndEdgeCases(t *testing.T) {
	items := []ExpenseItem{
		{ID: "i1", Name: "Produce", AmountMinor: 6000, Quantity: 1, Category: ""},
		{ID: "i2", Name: "Headset", AmountMinor: 4000, Quantity: 1, Category: "gaming"},
		{ID: "i3", Name: "Mouse", AmountMinor: 2000, Quantity: 1, Category: "Gaming"},
	}
	// Total = 12000 + 1200 tax = 13200. Gaming (case-insensitive merge) = 6000, Groceries = 6000.

	// 1. Residual path when all matched item amounts are strictly less than refund.AmountMinor.
	resRef := Refund{
		ID:          "r-res",
		Mode:        RefundItems,
		AmountMinor: 6600,
		RefundedItems: []RefundItemSelection{
			{ExpenseItemID: "i2", Quantity: 1, AmountMinor: 4000},
			{ExpenseItemID: "i3", Quantity: 1, AmountMinor: 2000},
		},
	}
	gotRes := AllocateRefundCategories("Groceries", 13200, items, 1200, 0, resRef, nil)
	if len(gotRes) != 1 || gotRes["gaming"]+gotRes["Gaming"] != 6600 {
		t.Fatalf("residual itemized refund alloc = %+v, want single merged Gaming=6600", gotRes)
	}

	// 2. Unmatched ExpenseItemID (!allMatched) falls back to proportional parent slices instead of dumping residual onto matched item.
	unmatchedRef := Refund{
		ID:          "r-miss",
		Mode:        RefundItems,
		AmountMinor: 6600,
		RefundedItems: []RefundItemSelection{
			{ExpenseItemID: "i2", Quantity: 1, AmountMinor: 4000},
			{ExpenseItemID: "deleted-item", Quantity: 1, AmountMinor: 2600},
		},
	}
	gotUnmatched := AllocateRefundCategories("Groceries", 13200, items, 1200, 0, unmatchedRef, nil)
	if gotUnmatched["Groceries"] != 3300 || gotUnmatched["gaming"]+gotUnmatched["Gaming"] != 3300 {
		t.Fatalf("unmatched item refund should fall back proportionally to 3300/3300, got %+v", gotUnmatched)
	}

	// 3. Legacy unreconciled parent expense (items+tax != amountMinor) falls back strictly to parent category.
	legacyRef := Refund{
		ID:          "r-legacy",
		Mode:        RefundItems,
		AmountMinor: 4000,
		RefundedItems: []RefundItemSelection{
			{ExpenseItemID: "i2", Quantity: 1, AmountMinor: 4000},
		},
	}
	gotLegacy := AllocateRefundCategories("Groceries", 10000, items, 1200, 0, legacyRef, nil)
	if len(gotLegacy) != 1 || gotLegacy["Groceries"] != 4000 {
		t.Fatalf("legacy unreconciled refund should fall back to parent {Groceries:4000}, got %+v", gotLegacy)
	}

	// 4. Negative tax, tip, or item amount must fail ItemsTotalMatches even if algebraic sum equals amountMinor.
	if ItemsTotalMatches([]ExpenseItem{{AmountMinor: 1100}}, -100, 0, 1000) {
		t.Fatal("expected ItemsTotalMatches=false for negative tax")
	}
	if ItemsTotalMatches([]ExpenseItem{{AmountMinor: 1100}}, 0, -100, 1000) {
		t.Fatal("expected ItemsTotalMatches=false for negative tip")
	}
	if ItemsTotalMatches([]ExpenseItem{{AmountMinor: -100}, {AmountMinor: 1100}}, 0, 0, 1000) {
		t.Fatal("expected ItemsTotalMatches=false for negative item amount")
	}

	// 5. Case-insensitive duplicate categories collapse cleanly on expense allocation.
	expAlloc := AllocateExpenseCategories("Groceries", 13200, items, 1200, 0, nil)
	if len(expAlloc) != 2 || expAlloc["Groceries"] != 6600 || expAlloc["gaming"]+expAlloc["Gaming"] != 6600 {
		t.Fatalf("expected case-insensitive merge into 2 slices of 6600 each, got %+v", expAlloc)
	}
}

func TestAllocateExpenseCategoriesProportionalItems(t *testing.T) {
	// Uncategorized proportional item joins tax+tip into single propNet spread across assigned items' categories.
	items := []ExpenseItem{
		{ID: "i1", Name: "Produce", AmountMinor: 1000, Quantity: 1, Category: ""},
		{ID: "i2", Name: "Headset", AmountMinor: 1000, Quantity: 1, Category: "Gaming"},
		{ID: "i3", Name: "Soap", AmountMinor: 1000, Quantity: 1, Category: "Household"},
		{ID: "p1", Name: "CRV", AmountMinor: 50, Quantity: 1, AllocationMode: ItemAllocationProportional},
		{ID: "p2", Name: "Express Shipping", AmountMinor: 200, Quantity: 1, Category: "Shipping", AllocationMode: ItemAllocationProportional},
	}
	// Assigned subtotal = 3000. uncatProp (50) + tax (50) + tip (1) = 101 -> Gaming +34, Groceries +34, Household +33.
	// Explicit categorized proportional item -> Shipping: 200 (untouched by tax/tip).
	alloc := AllocateExpenseCategories("Groceries", 3301, items, 50, 1, nil)
	if alloc["Gaming"] != 1034 || alloc["Groceries"] != 1034 || alloc["Household"] != 1033 || alloc["Shipping"] != 200 {
		t.Fatalf("unexpected proportional category alloc: %+v", alloc)
	}

	// Single assigned category + explicitly categorized proportional item keeps both slices distinct.
	singleAssigned := []ExpenseItem{
		{ID: "a1", Name: "Jacket", AmountMinor: 10000, Quantity: 1, Category: ""},
		{ID: "s1", Name: "Shipping", AmountMinor: 1000, Quantity: 1, Category: "Shipping", AllocationMode: ItemAllocationProportional},
	}
	allocSingle := AllocateExpenseCategories("Shopping", 11800, singleAssigned, 800, 0, nil)
	if len(allocSingle) != 2 || allocSingle["Shopping"] != 10800 || allocSingle["Shipping"] != 1000 {
		t.Fatalf("single-assigned + explicit-prop alloc = %+v, want {Shopping:10800 Shipping:1000}", allocSingle)
	}

	// Explicit category on proportional item matching parent stays in parent slice (does NOT spread).
	matchParent := []ExpenseItem{
		{ID: "g1", Name: "Milk", AmountMinor: 1000, Quantity: 1, Category: ""},
		{ID: "g2", Name: "Game", AmountMinor: 1000, Quantity: 1, Category: "Gaming"},
		{ID: "p1", Name: "CRV", AmountMinor: 200, Quantity: 1, Category: "Groceries", AllocationMode: ItemAllocationProportional},
	}
	allocMatchParent := AllocateExpenseCategories("Groceries", 2300, matchParent, 100, 0, nil)
	if len(allocMatchParent) != 2 || allocMatchParent["Groceries"] != 1250 || allocMatchParent["Gaming"] != 1050 {
		t.Fatalf("match-parent explicit prop alloc = %+v, want {Groceries:1250 Gaming:1050}", allocMatchParent)
	}

	// Non-parent assigned item + explicit proportional item matching parent keeps both separate.
	nonParentAssigned := []ExpenseItem{
		{ID: "g2", Name: "Game", AmountMinor: 1000, Quantity: 1, Category: "Gaming"},
		{ID: "p1", Name: "CRV", AmountMinor: 200, Quantity: 1, Category: "Groceries", AllocationMode: ItemAllocationProportional},
	}
	allocNonParent := AllocateExpenseCategories("Groceries", 1300, nonParentAssigned, 100, 0, nil)
	if len(allocNonParent) != 2 || allocNonParent["Gaming"] != 1100 || allocNonParent["Groceries"] != 200 {
		t.Fatalf("non-parent assigned + explicit parent prop alloc = %+v, want {Gaming:1100 Groceries:200}", allocNonParent)
	}

	// Case-insensitive merge across assigned and explicit proportional item.
	caseItems := []ExpenseItem{
		{ID: "g1", Name: "Game", AmountMinor: 1000, Quantity: 1, Category: "gaming"},
		{ID: "p1", Name: "Shipping", AmountMinor: 200, Quantity: 1, Category: "Gaming", AllocationMode: ItemAllocationProportional},
	}
	allocCase := AllocateExpenseCategories("Groceries", 1200, caseItems, 0, 0, nil)
	if len(allocCase) != 1 || allocCase["gaming"] != 1200 {
		t.Fatalf("case-insensitive merge alloc = %+v, want {gaming:1200}", allocCase)
	}
}

func TestAllocateExpenseCategoriesWithProportionalDiscount(t *testing.T) {
	items := []ExpenseItem{
		{ID: "g1", Name: "Produce", AmountMinor: 6000, Quantity: 1, Category: "Groceries"},
		{ID: "h1", Name: "Soap", AmountMinor: 4000, Quantity: 1, Category: "Household"},
		{ID: "c1", Name: "Coupon", AmountMinor: -1000, Quantity: 1, AllocationMode: ItemAllocationProportional},
	}
	if !ItemsTotalMatches(items, 500, 0, 9500) {
		t.Fatal("expected ItemsTotalMatches to allow negative proportional item")
	}
	alloc := AllocateExpenseCategories("Other", 9500, items, 500, 0, nil)
	// propNet = -500 -> Groceries -300 (5700), Household -200 (3800)
	if alloc["Groceries"] != 5700 || alloc["Household"] != 3800 {
		t.Fatalf("alloc = %+v, want {Groceries:5700 Household:3800}", alloc)
	}

	// Negative assigned item rejected by ItemsTotalMatches.
	badAssigned := []ExpenseItem{
		{ID: "g1", Name: "Produce", AmountMinor: 6000, Quantity: 1, Category: "Groceries"},
		{ID: "b1", Name: "Bad", AmountMinor: -1000, Quantity: 1, Category: "Groceries", AllocationMode: ItemAllocationAssigned},
	}
	if ItemsTotalMatches(badAssigned, 0, 0, 5000) {
		t.Fatal("expected ItemsTotalMatches to reject negative assigned item")
	}

	// Negative proportional item with explicit category falls back cleanly to parent category.
	negCat := []ExpenseItem{
		{ID: "g1", Name: "Produce", AmountMinor: 6000, Quantity: 1, Category: "Groceries"},
		{ID: "h1", Name: "Soap", AmountMinor: 4000, Quantity: 1, Category: "Household"},
		{ID: "c1", Name: "Coupon", AmountMinor: -1000, Quantity: 1, Category: "Groceries", AllocationMode: ItemAllocationProportional},
	}
	fb := AllocateExpenseCategories("Other", 9000, negCat, 0, 0, nil)
	if len(fb) != 1 || fb["Other"] != 9000 {
		t.Fatalf("expected fallback to parent category, got %+v", fb)
	}

	// Large offsetting items that would wrap int64 fall back cleanly to parent category.
	bigItems := []ExpenseItem{
		{ID: "a1", Name: "A1", AmountMinor: MaxLedgerAmountMinor, Quantity: 1, Category: "Groceries"},
		{ID: "a2", Name: "A2", AmountMinor: MaxLedgerAmountMinor, Quantity: 1, Category: "Groceries"},
		{ID: "a3", Name: "A3", AmountMinor: MaxLedgerAmountMinor, Quantity: 1, Category: "Groceries"},
		{ID: "a4", Name: "A4", AmountMinor: MaxLedgerAmountMinor, Quantity: 1, Category: "Groceries"},
		{ID: "a5", Name: "A5", AmountMinor: MaxLedgerAmountMinor, Quantity: 1, Category: "Household"},
		{ID: "d1", Name: "D1", AmountMinor: -MaxLedgerAmountMinor, Quantity: 1, AllocationMode: ItemAllocationProportional},
		{ID: "d2", Name: "D2", AmountMinor: -MaxLedgerAmountMinor, Quantity: 1, AllocationMode: ItemAllocationProportional},
		{ID: "d3", Name: "D3", AmountMinor: -MaxLedgerAmountMinor, Quantity: 1, AllocationMode: ItemAllocationProportional},
		{ID: "d4", Name: "D4", AmountMinor: -MaxLedgerAmountMinor, Quantity: 1, AllocationMode: ItemAllocationProportional},
	}
	bigAlloc := AllocateExpenseCategories("Other", MaxLedgerAmountMinor, bigItems, 0, 0, nil)
	if len(bigAlloc) != 1 || bigAlloc["Other"] != MaxLedgerAmountMinor {
		t.Fatalf("expected safe parent fallback on int64 overflow, got %+v", bigAlloc)
	}
}
