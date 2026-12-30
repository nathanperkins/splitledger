package reconcile

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func parseStringSliceJSON(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

// --- Check 1: expense_splits_sum ---

func checkExpenseSplitsSum(ctx context.Context, sqlDB *sql.DB) (CheckResult, []rawFinding, error) {
	start := time.Now()
	acc := newCheckAccumulator("expense_splits_sum")

	rows, err := sqlc.New(sqlDB).ListActiveExpensesWithSplitsForReconciliation(ctx)
	if err != nil {
		return CheckResult{}, nil, err
	}

	var (
		curExpID   string
		curGroupID string
		curAmount  int64
		curSum     = new(big.Int)
		curCount   int
		hasCur     bool
	)
	flush := func() {
		if !hasCur {
			return
		}
		if curAmount <= 0 {
			acc.add(rawFinding{
				fingerprint: "expense_splits_sum:invalid_amount:" + curExpID,
				severity:    SeverityError,
				groupID:     strPtr(curGroupID),
				entityID:    strPtr(curExpID),
				summary:     fmt.Sprintf("expense %s has non-positive amount_minor=%d", curExpID, curAmount),
				actualMinor: int64Ptr(curAmount),
			})
			return
		}
		if curCount == 0 {
			acc.add(rawFinding{
				fingerprint:   "expense_splits_sum:missing_splits:" + curExpID,
				severity:      SeverityError,
				groupID:       strPtr(curGroupID),
				entityID:      strPtr(curExpID),
				summary:       fmt.Sprintf("expense %s has no split rows", curExpID),
				expectedMinor: int64Ptr(curAmount),
				actualMinor:   int64Ptr(0),
			})
			return
		}
		expected := big.NewInt(curAmount)
		if curSum.Cmp(expected) != 0 {
			var actualPtr *int64
			if curSum.IsInt64() {
				actualPtr = int64Ptr(curSum.Int64())
			}
			acc.add(rawFinding{
				fingerprint:   "expense_splits_sum:" + curExpID,
				severity:      SeverityError,
				groupID:       strPtr(curGroupID),
				entityID:      strPtr(curExpID),
				summary:       fmt.Sprintf("expense %s split sum (%s) != amount_minor (%d)", curExpID, curSum.String(), curAmount),
				expectedMinor: int64Ptr(curAmount),
				actualMinor:   actualPtr,
			})
		}
	}

	for _, row := range rows {
		if !hasCur || row.ID != curExpID {
			flush()
			curExpID = row.ID
			curGroupID = row.GroupID
			curAmount = row.AmountMinor
			curSum.SetInt64(0)
			curCount = 0
			hasCur = true
		}
		if row.SplitID.Valid && row.OwedMinor.Valid {
			curCount++
			if row.OwedMinor.Int64 < 0 {
				acc.add(rawFinding{
					fingerprint: "expense_splits_sum:negative_split:" + row.SplitID.String,
					severity:    SeverityError,
					groupID:     strPtr(row.GroupID),
					entityID:    strPtr(row.ID),
					summary:     fmt.Sprintf("expense %s split %s has negative owed_minor=%d", row.ID, row.SplitID.String, row.OwedMinor.Int64),
					actualMinor: int64Ptr(row.OwedMinor.Int64),
				})
			}
			curSum.Add(curSum, big.NewInt(row.OwedMinor.Int64))
		}
	}
	flush()

	res, findings := acc.finalize(time.Since(start))
	return res, findings, nil
}

// --- Check 2: expense_items_sum ---

func checkExpenseItemsSum(ctx context.Context, sqlDB *sql.DB) (CheckResult, []rawFinding, error) {
	start := time.Now()
	acc := newCheckAccumulator("expense_items_sum")

	rows, err := sqlc.New(sqlDB).ListActiveExpensesWithItemsForReconciliation(ctx)
	if err != nil {
		return CheckResult{}, nil, err
	}

	var (
		curExpID   string
		curGroupID string
		curMode    string
		curAmount  int64
		curTax     int64
		curTip     int64
		curItems   []ledger.ExpenseItem
		hasCur     bool
		hasNeg     bool
		hasProp    bool
		assignedOK bool
	)
	flush := func() {
		if !hasCur {
			return
		}
		if curTax < 0 || curTip < 0 || curAmount < 0 {
			hasNeg = true
			acc.add(rawFinding{
				fingerprint: "expense_items_sum:negative_header:" + curExpID,
				severity:    SeverityError,
				groupID:     strPtr(curGroupID),
				entityID:    strPtr(curExpID),
				summary:     fmt.Sprintf("expense %s has negative amount/tax/tip (tax=%d tip=%d)", curExpID, curTax, curTip),
				actualMinor: int64Ptr(curAmount),
			})
		}
		if hasProp && !assignedOK {
			acc.add(rawFinding{
				fingerprint: "expense_items_sum:prop_zero_assigned:" + curExpID,
				severity:    SeverityError,
				groupID:     strPtr(curGroupID),
				entityID:    strPtr(curExpID),
				summary:     fmt.Sprintf("expense %s has proportional item(s) but assigned items subtotal is not positive", curExpID),
			})
		}
		if !hasNeg && !ledger.ItemsTotalMatches(curItems, curTax, curTip, curAmount) {
			total := ledger.SumItemsTotalBig(curItems, curTax, curTip)
			var actualPtr *int64
			if total.IsInt64() {
				actualPtr = int64Ptr(total.Int64())
			}
			sev := SeverityWarning
			if curMode == string(ledger.SplitItemized) {
				sev = SeverityError
			}
			acc.add(rawFinding{
				fingerprint:   "expense_items_sum:" + curExpID,
				severity:      sev,
				groupID:       strPtr(curGroupID),
				entityID:      strPtr(curExpID),
				summary:       fmt.Sprintf("expense %s (%s) items+tax+tip (%s) != amount_minor (%d)", curExpID, curMode, total.String(), curAmount),
				expectedMinor: int64Ptr(curAmount),
				actualMinor:   actualPtr,
			})
		}
	}

	for _, row := range rows {
		if !hasCur || row.ID != curExpID {
			flush()
			curExpID = row.ID
			curGroupID = row.GroupID
			curMode = row.SplitMode
			curAmount = row.AmountMinor
			curTax = row.TaxMinor
			curTip = row.TipMinor
			curItems = curItems[:0]
			hasCur = true
			hasNeg = false
			hasProp = false
			assignedOK = false
		}
		rawAllocMode := ledger.ItemAllocationMode(row.AllocationMode)
		allocMode := ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(row.AllocationMode)))
		if row.ItemAmountMinor < 0 && rawAllocMode != ledger.ItemAllocationProportional {
			hasNeg = true
			acc.add(rawFinding{
				fingerprint: "expense_items_sum:negative_item:" + row.ItemID,
				severity:    SeverityError,
				groupID:     strPtr(row.GroupID),
				entityID:    strPtr(row.ID),
				summary:     fmt.Sprintf("expense %s item %s has negative amount_minor=%d", row.ID, row.ItemID, row.ItemAmountMinor),
				actualMinor: int64Ptr(row.ItemAmountMinor),
			})
		}
		if row.Quantity < 1 {
			acc.add(rawFinding{
				fingerprint: "expense_items_sum:invalid_qty:" + row.ItemID,
				severity:    SeverityError,
				groupID:     strPtr(row.GroupID),
				entityID:    strPtr(row.ID),
				summary:     fmt.Sprintf("expense %s item %s has invalid quantity=%d", row.ID, row.ItemID, row.Quantity),
				actualMinor: int64Ptr(row.Quantity),
			})
		}
		if !rawAllocMode.Valid() {
			acc.add(rawFinding{
				fingerprint: "expense_items_sum:invalid_alloc_mode:" + row.ItemID,
				severity:    SeverityError,
				groupID:     strPtr(row.GroupID),
				entityID:    strPtr(row.ID),
				summary:     fmt.Sprintf("expense %s item %s has invalid allocation_mode=%q", row.ID, row.ItemID, row.AllocationMode),
			})
		} else if rawAllocMode == ledger.ItemAllocationProportional {
			hasProp = true
			if len(parseStringSliceJSON(row.AssignedUserIdsJson)) > 0 {
				acc.add(rawFinding{
					fingerprint: "expense_items_sum:prop_assigned:" + row.ItemID,
					severity:    SeverityError,
					groupID:     strPtr(row.GroupID),
					entityID:    strPtr(row.ID),
					summary:     fmt.Sprintf("expense %s proportional item %s has non-empty assigned_user_ids", row.ID, row.ItemID),
				})
			}
			if row.ItemAmountMinor < 0 && strings.TrimSpace(row.Category) != "" {
				catHash := shortHash(strings.ToLower(strings.TrimSpace(row.Category)))
				acc.add(rawFinding{
					fingerprint: "expense_items_sum:neg_prop_category:" + row.ItemID,
					severity:    SeverityError,
					groupID:     strPtr(row.GroupID),
					entityID:    strPtr(row.ID),
					summary:     fmt.Sprintf("expense %s negative proportional item %s has non-empty category (hash=%s)", row.ID, row.ItemID, catHash),
				})
			}
		} else if row.ItemAmountMinor > 0 {
			assignedOK = true
		}
		curItems = append(curItems, ledger.ExpenseItem{
			ID:             row.ItemID,
			AmountMinor:    row.ItemAmountMinor,
			Quantity:       int(row.Quantity),
			Category:       row.Category,
			AllocationMode: allocMode,
		})
	}
	flush()

	res, findings := acc.finalize(time.Since(start))
	return res, findings, nil
}

// --- Check 3: refunds_integrity ---

func checkRefundsIntegrity(ctx context.Context, sqlDB *sql.DB) (CheckResult, []rawFinding, error) {
	start := time.Now()
	acc := newCheckAccumulator("refunds_integrity")
	q := sqlc.New(sqlDB)

	type parentExp struct {
		groupID     string
		amountMinor int64
	}
	expRows, err := q.ListExpenseParentsForReconciliation(ctx)
	if err != nil {
		return CheckResult{}, nil, err
	}
	parents := make(map[string]parentExp, len(expRows))
	for _, row := range expRows {
		parents[row.ID] = parentExp{groupID: row.GroupID, amountMinor: row.AmountMinor}
	}

	type itemMeta struct {
		expenseID      string
		allocationMode string
	}
	itemRows, err := q.ListExpenseItemMetaForReconciliation(ctx)
	if err != nil {
		return CheckResult{}, nil, err
	}
	itemByID := make(map[string]itemMeta, len(itemRows))
	for _, row := range itemRows {
		itemByID[row.ID] = itemMeta{expenseID: row.ExpenseID, allocationMode: row.AllocationMode}
	}

	type refundRow struct {
		id                string
		groupID           string
		expenseID         string
		amountMinor       int64
		mode              string
		refundedItemsJSON string
		splitsJSON        string
	}
	rRows, err := q.ListActiveRefundsForReconciliation(ctx)
	if err != nil {
		return CheckResult{}, nil, err
	}
	refunds := make([]refundRow, 0, len(rRows))
	for _, row := range rRows {
		refunds = append(refunds, refundRow{
			id:                row.ID,
			groupID:           row.GroupID,
			expenseID:         row.ExpenseID,
			amountMinor:       row.AmountMinor,
			mode:              row.Mode,
			refundedItemsJSON: row.RefundedItemsJson,
			splitsJSON:        row.SplitsJson,
		})
	}

	cumulativeByExp := make(map[string]*big.Int)
	for _, r := range refunds {
		if r.amountMinor <= 0 {
			acc.add(rawFinding{
				fingerprint: "refunds_integrity:invalid_amount:" + r.id,
				severity:    SeverityError,
				groupID:     strPtr(r.groupID),
				entityID:    strPtr(r.id),
				summary:     fmt.Sprintf("refund %s has non-positive amount_minor=%d", r.id, r.amountMinor),
				actualMinor: int64Ptr(r.amountMinor),
			})
		}

		parent, parentExists := parents[r.expenseID]
		if !parentExists {
			acc.add(rawFinding{
				fingerprint: "refunds_integrity:missing_parent:" + r.id,
				severity:    SeverityError,
				groupID:     strPtr(r.groupID),
				entityID:    strPtr(r.id),
				summary:     fmt.Sprintf("refund %s references missing expense %s", r.id, r.expenseID),
			})
		} else {
			if parent.groupID != r.groupID {
				acc.add(rawFinding{
					fingerprint: "refunds_integrity:group_mismatch:" + r.id,
					severity:    SeverityError,
					groupID:     strPtr(r.groupID),
					entityID:    strPtr(r.id),
					summary:     fmt.Sprintf("refund %s group_id %s != parent expense %s group_id %s", r.id, r.groupID, r.expenseID, parent.groupID),
				})
			}
			sum := cumulativeByExp[r.expenseID]
			if sum == nil {
				sum = new(big.Int)
				cumulativeByExp[r.expenseID] = sum
			}
			sum.Add(sum, big.NewInt(r.amountMinor))
		}

		// Validate splits_json strictly.
		var splits map[string]int64
		if err := json.Unmarshal([]byte(r.splitsJSON), &splits); err != nil || len(splits) == 0 {
			acc.add(rawFinding{
				fingerprint:   "refunds_integrity:invalid_splits_json:" + r.id,
				severity:      SeverityError,
				groupID:       strPtr(r.groupID),
				entityID:      strPtr(r.id),
				summary:       fmt.Sprintf("refund %s has invalid or empty splits_json", r.id),
				expectedMinor: int64Ptr(r.amountMinor),
			})
		} else {
			splitSum := new(big.Int)
			userIDs := make([]string, 0, len(splits))
			for uid := range splits {
				userIDs = append(userIDs, uid)
			}
			slices.Sort(userIDs)
			for _, uid := range userIDs {
				credited := splits[uid]
				if credited < 0 {
					acc.add(rawFinding{
						fingerprint: fmt.Sprintf("refunds_integrity:negative_credit:%s:%s", r.id, uid),
						severity:    SeverityError,
						groupID:     strPtr(r.groupID),
						entityID:    strPtr(r.id),
						summary:     fmt.Sprintf("refund %s has negative credited_minor=%d for user %s", r.id, credited, uid),
						actualMinor: int64Ptr(credited),
					})
				}
				splitSum.Add(splitSum, big.NewInt(credited))
			}
			if r.amountMinor > 0 && splitSum.Cmp(big.NewInt(r.amountMinor)) != 0 {
				var actualPtr *int64
				if splitSum.IsInt64() {
					actualPtr = int64Ptr(splitSum.Int64())
				}
				acc.add(rawFinding{
					fingerprint:   "refunds_integrity:splits_sum:" + r.id,
					severity:      SeverityError,
					groupID:       strPtr(r.groupID),
					entityID:      strPtr(r.id),
					summary:       fmt.Sprintf("refund %s splits_json sum (%s) != amount_minor (%d)", r.id, splitSum.String(), r.amountMinor),
					expectedMinor: int64Ptr(r.amountMinor),
					actualMinor:   actualPtr,
				})
			}
		}

		// Validate refunded_items_json references.
		trimmedItems := strings.TrimSpace(r.refundedItemsJSON)
		if trimmedItems == "" {
			trimmedItems = "[]"
		}
		var items []ledger.RefundItemSelection
		if err := json.Unmarshal([]byte(trimmedItems), &items); err != nil {
			acc.add(rawFinding{
				fingerprint: "refunds_integrity:invalid_items_json:" + r.id,
				severity:    SeverityError,
				groupID:     strPtr(r.groupID),
				entityID:    strPtr(r.id),
				summary:     fmt.Sprintf("refund %s has invalid refunded_items_json", r.id),
			})
		} else {
			if r.mode == string(ledger.RefundItems) && len(items) == 0 {
				acc.add(rawFinding{
					fingerprint: "refunds_integrity:empty_items:" + r.id,
					severity:    SeverityWarning,
					groupID:     strPtr(r.groupID),
					entityID:    strPtr(r.id),
					summary:     fmt.Sprintf("items-mode refund %s has empty refunded_items_json", r.id),
				})
			}
			for i, sel := range items {
				refKey := sel.ExpenseItemID
				if refKey == "" {
					refKey = fmt.Sprintf("idx_%d", i)
				}
				meta, exists := itemByID[sel.ExpenseItemID]
				if sel.ExpenseItemID == "" || !exists || meta.expenseID != r.expenseID {
					acc.add(rawFinding{
						fingerprint: fmt.Sprintf("refunds_integrity:orphan_item:%s:%s", r.id, refKey),
						severity:    SeverityError,
						groupID:     strPtr(r.groupID),
						entityID:    strPtr(r.id),
						summary:     fmt.Sprintf("refund %s references missing or mismatched expense_item %s", r.id, refKey),
					})
				} else if r.mode == string(ledger.RefundItems) &&
					ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(meta.allocationMode))) == ledger.ItemAllocationProportional {
					acc.add(rawFinding{
						fingerprint: fmt.Sprintf("refunds_integrity:proportional_item:%s:%s", r.id, refKey),
						severity:    SeverityError,
						groupID:     strPtr(r.groupID),
						entityID:    strPtr(r.id),
						summary:     fmt.Sprintf("items-mode refund %s references proportional expense_item %s", r.id, refKey),
					})
				}
				if sel.Quantity < 1 {
					acc.add(rawFinding{
						fingerprint: fmt.Sprintf("refunds_integrity:invalid_item_qty:%s:%s", r.id, refKey),
						severity:    SeverityError,
						groupID:     strPtr(r.groupID),
						entityID:    strPtr(r.id),
						summary:     fmt.Sprintf("refund %s item %s has invalid quantity=%d", r.id, refKey, sel.Quantity),
						actualMinor: int64Ptr(int64(sel.Quantity)),
					})
				}
				if sel.AmountMinor < 0 {
					acc.add(rawFinding{
						fingerprint: fmt.Sprintf("refunds_integrity:negative_item_amount:%s:%s", r.id, refKey),
						severity:    SeverityError,
						groupID:     strPtr(r.groupID),
						entityID:    strPtr(r.id),
						summary:     fmt.Sprintf("refund %s item %s has negative amount_minor=%d", r.id, refKey, sel.AmountMinor),
						actualMinor: int64Ptr(sel.AmountMinor),
					})
				}
			}
		}
	}

	expIDs := make([]string, 0, len(cumulativeByExp))
	for id := range cumulativeByExp {
		expIDs = append(expIDs, id)
	}
	slices.Sort(expIDs)
	for _, expID := range expIDs {
		parent := parents[expID]
		total := cumulativeByExp[expID]
		if total.Cmp(big.NewInt(parent.amountMinor)) > 0 {
			var actualPtr *int64
			if total.IsInt64() {
				actualPtr = int64Ptr(total.Int64())
			}
			acc.add(rawFinding{
				fingerprint:   "refunds_integrity:over_refunded:" + expID,
				severity:      SeverityError,
				groupID:       strPtr(parent.groupID),
				entityID:      strPtr(expID),
				summary:       fmt.Sprintf("expense %s cumulative active refunds (%s) > amount_minor (%d)", expID, total.String(), parent.amountMinor),
				expectedMinor: int64Ptr(parent.amountMinor),
				actualMinor:   actualPtr,
			})
		}
	}

	res, findings := acc.finalize(time.Since(start))
	return res, findings, nil
}

// --- Check 4: category_icons_coverage ---

func checkCategoryIconsCoverage(ctx context.Context, sqlDB *sql.DB) (CheckResult, []rawFinding, error) {
	start := time.Now()
	acc := newCheckAccumulator("category_icons_coverage")

	rows, err := sqlc.New(sqlDB).ListGroupCategoriesForReconciliation(ctx)
	if err != nil {
		return CheckResult{}, nil, err
	}

	for _, row := range rows {
		groupID, catsJSON, iconsJSON := row.ID, row.CategoriesJson, row.CategoryIconsJson

		var cats []string
		if strings.TrimSpace(catsJSON) == "" {
			cats = ledger.DefaultCategories()
		} else if err := json.Unmarshal([]byte(catsJSON), &cats); err != nil {
			acc.add(rawFinding{
				fingerprint: "category_icons_coverage:invalid_categories_json:" + groupID,
				severity:    SeverityWarning,
				groupID:     strPtr(groupID),
				entityID:    strPtr(groupID),
				summary:     fmt.Sprintf("group %s has invalid categories_json", groupID),
			})
			continue
		} else if len(cats) == 0 {
			cats = ledger.DefaultCategories()
		}

		icons := map[string]string{}
		if strings.TrimSpace(iconsJSON) != "" {
			if err := json.Unmarshal([]byte(iconsJSON), &icons); err != nil {
				acc.add(rawFinding{
					fingerprint: "category_icons_coverage:invalid_icons_json:" + groupID,
					severity:    SeverityWarning,
					groupID:     strPtr(groupID),
					entityID:    strPtr(groupID),
					summary:     fmt.Sprintf("group %s has invalid category_icons_json", groupID),
				})
				continue
			}
		}

		lowerIcons := make(map[string]string, len(icons))
		keys := make([]string, 0, len(icons))
		for k := range icons {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			lower := strings.ToLower(strings.TrimSpace(k))
			if lower == "" {
				continue
			}
			if _, exists := lowerIcons[lower]; !exists {
				lowerIcons[lower] = icons[k]
			}
		}

		for _, cat := range cats {
			normCat := strings.ToLower(strings.TrimSpace(cat))
			if normCat == "" {
				continue
			}
			catHash := shortHash(normCat)
			rawIcon, ok := icons[cat]
			if !ok {
				rawIcon, ok = lowerIcons[normCat]
			}
			if !ok || strings.TrimSpace(rawIcon) == "" {
				acc.add(rawFinding{
					fingerprint: fmt.Sprintf("category_icons_coverage:%s:%s", groupID, catHash),
					severity:    SeverityWarning,
					groupID:     strPtr(groupID),
					entityID:    strPtr(groupID),
					summary:     fmt.Sprintf("group %s category entry (%s) is missing an icon", groupID, catHash),
				})
				continue
			}
			if _, err := ledger.ValidateCategoryIcon(rawIcon); err != nil {
				acc.add(rawFinding{
					fingerprint: fmt.Sprintf("category_icons_coverage:invalid_icon:%s:%s", groupID, catHash),
					severity:    SeverityWarning,
					groupID:     strPtr(groupID),
					entityID:    strPtr(groupID),
					summary:     fmt.Sprintf("group %s category entry (%s) has invalid icon", groupID, catHash),
				})
			}
		}
	}
	res, findings := acc.finalize(time.Since(start))
	return res, findings, nil
}
