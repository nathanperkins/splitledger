package api

import (
	"strings"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func (agg *spendingAggregator) processExpenses(exps []sqlc.Expense, itemsByExp map[string][]sqlc.ExpenseItem) {
	for _, exp := range exps {
		if exp.DeletedAt.Valid {
			continue
		}
		if agg.opts.ExcludePersonal && isPersonalSpendingExpense(exp, agg.opts.OwedByExp[exp.ID]) {
			continue
		}
		inPeriod := agg.matchesRowDate(exp.ExpenseDate)
		inPriorPeriod := agg.hasPriorPeriod && agg.priorPeriod.MatchesDate(exp.ExpenseDate)
		expYM, hasExpYM := ledger.ExtractYearMonth(exp.ExpenseDate)
		inPaceWindow := agg.isCurrentMonth && hasExpYM && agg.paceWindowStart != "" && expYM >= agg.paceWindowStart && expYM <= agg.paceWindowEnd
		needsPriorActivityScan := agg.isCurrentMonth && hasExpYM && expYM < agg.opts.Period.Key
		trendBucket := agg.trendBucketForDate(exp.ExpenseDate)
		if !inPeriod && trendBucket == nil && !inPriorPeriod && !inPaceWindow && !needsPriorActivityScan {
			continue
		}

		contrib, ok := resolveExpenseContribution(exp, itemsByExp[exp.ID], agg.opts, agg.canonicalCat)
		if !ok {
			continue
		}

		if needsPriorActivityScan && (agg.earliestActiveMonthBeforeCurrent == "" || expYM < agg.earliestActiveMonthBeforeCurrent) {
			agg.earliestActiveMonthBeforeCurrent = expYM
		}

		if inPeriod {
			for sliceCat, sliceMinor := range contrib.alloc {
				if sliceMinor == 0 {
					continue
				}
				lowCat := strings.ToLower(sliceCat)
				if _, exists := agg.availCatMap[lowCat]; !exists {
					agg.availCatMap[lowCat] = sliceCat
				}
			}
			if len(contrib.tags) == 0 {
				agg.hasUntagged = true
			} else {
				for _, tag := range contrib.tags {
					agg.availTagSet[tag] = struct{}{}
				}
			}
		}

		matchesTag := ledger.MatchesSpendingTagFiltersWithExcludes(contrib.tags, agg.filterTags, agg.opts.FilterUntagged, agg.excludeTags, agg.opts.ExcludeUntagged)
		if inPriorPeriod && matchesTag {
			recordPriorCategoryDelta(agg.priorCatAgg, contrib.alloc, false)
		}

		if !ledger.MatchesAnySpendingCategorySliceWithExcludes(contrib.alloc, agg.filterCategories, agg.excludeCategories) || !matchesTag {
			continue
		}

		hasCatFilter := len(agg.filterCategories) > 0 || len(agg.excludeCategories) > 0
		matchedMinor := contrib.amountMinor
		if hasCatFilter {
			matchedMinor = ledger.MatchedSpendingCategorySliceAmountWithExcludes(contrib.alloc, agg.filterCategories, agg.excludeCategories)
		}

		if inPaceWindow {
			agg.paceWindowNet[expYM] += matchedMinor
		}
		if trendBucket != nil {
			trendBucket.GrossSpendMinor += matchedMinor
			agg.recordTrendCatDelta(trendBucket.Key, contrib.alloc, false)
		}
		if !inPeriod {
			continue
		}

		agg.gross += matchedMinor
		agg.recordDailyPoint(exp.ExpenseDate, matchedMinor)
		if agg.includeWrapped {
			agg.wrappedExpenseCount++
			if hasExpYM {
				agg.wrappedMonthNet[expYM] += matchedMinor
			}
			if agg.wrappedMemberAgg != nil {
				isPersonalExp := isPersonalSpendingExpense(exp, agg.opts.OwedByExp[exp.ID])
				expMemberMap := scaleMemberMapForFilter(agg.opts.Scope, agg.opts.CallerID, agg.opts.OwedByExp[exp.ID], contrib.amountMinor, matchedMinor, hasCatFilter)
				accumulateExpenseMembers(agg.wrappedMemberAgg, expMemberMap, isPersonalExp, agg.opts.Scope, agg.opts.CallerID, agg.opts.MemberNames)
			}
			expCatLabel := ledger.MatchedSpendingCategoryDisplayWithExcludes(contrib.alloc, agg.filterCategories, agg.excludeCategories, contrib.category)
			if isBetterBiggestExpense(agg.wrappedBiggest, matchedMinor, exp.ExpenseDate, exp.ID) {
				agg.wrappedBiggest = &SpendingWrappedExpenseDTO{
					ExpenseID:   exp.ID,
					Date:        exp.ExpenseDate,
					Payee:       exp.Payee,
					Description: exp.Description,
					Category:    expCatLabel,
					AmountMinor: matchedMinor,
				}
			}
		}
		isPersonal := isPersonalSpendingExpense(exp, agg.opts.OwedByExp[exp.ID])
		accumulateSharedPersonalExpense(&agg.sharedPersonal, isPersonal, matchedMinor)
		isFixed := isRecurringExpense(exp)
		accumulateFixedVariableExpense(&agg.fixedVariable, isFixed, matchedMinor)
		mKey, mDisplay, mFromPayee := resolveMerchantIdentity(exp.Payee, exp.Description)
		mEntry := ensureMerchantAgg(agg.merchantAgg, mKey)
		mEntry.gross += matchedMinor
		mEntry.visitCount++
		if mFromPayee {
			recordMerchantName(&mEntry.expPayeeNames, mDisplay)
		} else {
			recordMerchantName(&mEntry.expDescNames, mDisplay)
		}

		for sliceCat, sliceMinor := range contrib.alloc {
			if sliceMinor == 0 {
				continue
			}
			if hasCatFilter && !ledger.MatchesSpendingCategoryFilterWithExcludes(sliceCat, agg.filterCategories, agg.excludeCategories) {
				continue
			}
			agg.ensureCat(sliceCat).GrossSpendMinor += sliceMinor
		}
		if len(contrib.tags) == 0 {
			agg.ensureUntagged().GrossSpendMinor += matchedMinor
		} else {
			for _, tag := range contrib.tags {
				agg.ensureTag(tag).GrossSpendMinor += matchedMinor
			}
		}

		if agg.opts.IncludeItems {
			origAmt, origCurr, fxRate, _, _ := fxFieldsFromSQL(
				exp.OriginalAmountMinor, exp.OriginalCurrency, exp.FxRate, exp.FxRateDate, exp.FxSource,
			)
			curr := strings.TrimSpace(exp.Currency)
			if curr == "" {
				curr = agg.groupCurrency
			}
			itemTags := contrib.tags
			if itemTags == nil {
				itemTags = []string{}
			}
			var filteredMinor int64
			if hasCatFilter && matchedMinor != contrib.amountMinor {
				filteredMinor = matchedMinor
			}
			var totalMinorPtr *int64
			if agg.opts.Scope == SpendingScopeMyShare && contrib.totalAmountMinor != contrib.amountMinor {
				tot := contrib.totalAmountMinor
				totalMinorPtr = &tot
			}
			agg.items = append(agg.items, SpendingItemDTO{
				Kind:                  "expense",
				ID:                    exp.ID,
				ExpenseID:             exp.ID,
				Date:                  exp.ExpenseDate,
				Payee:                 exp.Payee,
				MerchantKey:           mKey,
				Description:           exp.Description,
				Icon:                  exp.Icon,
				Category:              contrib.category,
				CategoryBreakdown:     categorySlicesToDTO(contrib.alloc, contrib.category),
				FilteredCategoryMinor: filteredMinor,
				Tags:                  itemTags,
				AmountMinor:           contrib.amountMinor,
				TotalAmountMinor:      totalMinorPtr,
				Currency:              curr,
				OriginalAmountMinor:   origAmt,
				OriginalCurrency:      origCurr,
				FXRate:                fxRate,
				PaidByUserID:          exp.PaidByUserID,
				PaidByName:            agg.opts.MemberNames[exp.PaidByUserID],
				CreatedAt:             exp.CreatedAt,
			})
		}
	}
}

func (agg *spendingAggregator) processRefunds(refunds []sqlc.Refund, itemsByExp map[string][]sqlc.ExpenseItem) {
	for _, r := range refunds {
		if r.DeletedAt.Valid {
			continue
		}
		inPeriod := agg.matchesRowDate(r.RefundDate)
		inPriorPeriod := agg.hasPriorPeriod && agg.priorPeriod.MatchesDate(r.RefundDate)
		rYM, hasRYM := ledger.ExtractYearMonth(r.RefundDate)
		inPaceWindow := agg.isCurrentMonth && hasRYM && agg.paceWindowStart != "" && rYM >= agg.paceWindowStart && rYM <= agg.paceWindowEnd
		needsPriorActivityScan := agg.isCurrentMonth && hasRYM && rYM < agg.opts.Period.Key
		trendBucket := agg.trendBucketForDate(r.RefundDate)
		if !inPeriod && trendBucket == nil && !inPriorPeriod && !inPaceWindow && !needsPriorActivityScan {
			continue
		}

		parent, hasParent := agg.expByID[r.ExpenseID]
		if agg.opts.ExcludePersonal && hasParent && isPersonalSpendingExpense(parent, agg.opts.OwedByExp[parent.ID]) {
			continue
		}
		contrib, ok := resolveRefundContribution(r, parent, hasParent, itemsByExp[r.ExpenseID], agg.opts, agg.canonicalCat)
		if !ok {
			continue
		}

		if needsPriorActivityScan && r.Status == string(ledger.RefundConfirmed) && (agg.earliestActiveMonthBeforeCurrent == "" || rYM < agg.earliestActiveMonthBeforeCurrent) {
			agg.earliestActiveMonthBeforeCurrent = rYM
		}

		if inPeriod {
			for sliceCat, sliceMinor := range contrib.alloc {
				if sliceMinor == 0 {
					continue
				}
				lowCat := strings.ToLower(sliceCat)
				if _, exists := agg.availCatMap[lowCat]; !exists {
					agg.availCatMap[lowCat] = sliceCat
				}
			}
			if len(contrib.tags) == 0 {
				agg.hasUntagged = true
			} else {
				for _, tag := range contrib.tags {
					agg.availTagSet[tag] = struct{}{}
				}
			}
		}

		matchesTag := ledger.MatchesSpendingTagFiltersWithExcludes(contrib.tags, agg.filterTags, agg.opts.FilterUntagged, agg.excludeTags, agg.opts.ExcludeUntagged)
		if inPriorPeriod && r.Status == string(ledger.RefundConfirmed) && matchesTag {
			recordPriorCategoryDelta(agg.priorCatAgg, contrib.alloc, true)
		}

		if !ledger.MatchesAnySpendingCategorySliceWithExcludes(contrib.alloc, agg.filterCategories, agg.excludeCategories) || !matchesTag {
			continue
		}

		hasCatFilter := len(agg.filterCategories) > 0 || len(agg.excludeCategories) > 0
		matchedMinor := contrib.amountMinor
		if hasCatFilter {
			matchedMinor = ledger.MatchedSpendingCategorySliceAmountWithExcludes(contrib.alloc, agg.filterCategories, agg.excludeCategories)
		}

		if inPaceWindow && r.Status == string(ledger.RefundConfirmed) {
			agg.paceWindowNet[rYM] -= matchedMinor
		}
		if trendBucket != nil {
			if r.Status == string(ledger.RefundConfirmed) {
				trendBucket.ConfirmedRefundsMinor += matchedMinor
				agg.recordTrendCatDelta(trendBucket.Key, contrib.alloc, true)
			} else if r.Status == string(ledger.RefundPending) {
				trendBucket.PendingRefundsMinor += matchedMinor
			}
		}
		if !inPeriod {
			continue
		}

		isPersonal := hasParent && isPersonalSpendingExpense(parent, agg.opts.OwedByExp[parent.ID])
		isFixed := hasParent && isRecurringExpense(parent)
		var mKey, mDisplay string
		var mFromPayee bool
		if hasParent {
			mKey, mDisplay, mFromPayee = resolveMerchantIdentity(parent.Payee, parent.Description)
		} else {
			mKey, mDisplay, mFromPayee = resolveMerchantIdentity("", r.Description)
		}

		if r.Status == string(ledger.RefundConfirmed) {
			agg.confirmed += matchedMinor
			agg.recordDailyPoint(r.RefundDate, -matchedMinor)
			if agg.includeWrapped {
				agg.wrappedConfirmedRefundCount++
				if hasRYM {
					agg.wrappedMonthNet[rYM] -= matchedMinor
				}
				if agg.wrappedMemberAgg != nil {
					refMemberMap := scaleMemberMapForFilter(agg.opts.Scope, agg.opts.CallerID, refundModelToDomain(r).CreditedByUser, contrib.amountMinor, matchedMinor, hasCatFilter)
					accumulateRefundMembers(agg.wrappedMemberAgg, refMemberMap, isPersonal, r.Status, agg.opts.Scope, agg.opts.CallerID, agg.opts.MemberNames)
				}
			}
			accumulateSharedPersonalRefund(&agg.sharedPersonal, isPersonal, r.Status, matchedMinor)
			accumulateFixedVariableRefund(&agg.fixedVariable, isFixed, r.Status, matchedMinor)
			mEntry := ensureMerchantAgg(agg.merchantAgg, mKey)
			mEntry.confirmed += matchedMinor
			mEntry.refundCount++
			if mFromPayee {
				recordMerchantName(&mEntry.refPayeeNames, mDisplay)
			} else {
				recordMerchantName(&mEntry.refDescNames, mDisplay)
			}
			for sliceCat, sliceMinor := range contrib.alloc {
				if sliceMinor == 0 {
					continue
				}
				if hasCatFilter && !ledger.MatchesSpendingCategoryFilterWithExcludes(sliceCat, agg.filterCategories, agg.excludeCategories) {
					continue
				}
				agg.ensureCat(sliceCat).ConfirmedRefundsMinor += sliceMinor
			}
			if len(contrib.tags) == 0 {
				agg.ensureUntagged().ConfirmedRefundsMinor += matchedMinor
			} else {
				for _, tag := range contrib.tags {
					agg.ensureTag(tag).ConfirmedRefundsMinor += matchedMinor
				}
			}
			if agg.opts.IncludeItems {
				agg.confirmedByExp[r.ExpenseID] += matchedMinor
			}
		} else if r.Status == string(ledger.RefundPending) {
			agg.pending += matchedMinor
			accumulateSharedPersonalRefund(&agg.sharedPersonal, isPersonal, r.Status, matchedMinor)
			accumulateFixedVariableRefund(&agg.fixedVariable, isFixed, r.Status, matchedMinor)
			mEntry := ensureMerchantAgg(agg.merchantAgg, mKey)
			mEntry.pending += matchedMinor
			mEntry.refundCount++
			if mFromPayee {
				recordMerchantName(&mEntry.refPayeeNames, mDisplay)
			} else {
				recordMerchantName(&mEntry.refDescNames, mDisplay)
			}
			for sliceCat, sliceMinor := range contrib.alloc {
				if sliceMinor == 0 {
					continue
				}
				if hasCatFilter && !ledger.MatchesSpendingCategoryFilterWithExcludes(sliceCat, agg.filterCategories, agg.excludeCategories) {
					continue
				}
				agg.ensureCat(sliceCat).PendingRefundsMinor += sliceMinor
			}
			if len(contrib.tags) == 0 {
				agg.ensureUntagged().PendingRefundsMinor += matchedMinor
			} else {
				for _, tag := range contrib.tags {
					agg.ensureTag(tag).PendingRefundsMinor += matchedMinor
				}
			}
			if agg.opts.IncludeItems {
				agg.pendingByExp[r.ExpenseID] += matchedMinor
			}
		}

		if agg.opts.IncludeItems && (r.Status == string(ledger.RefundConfirmed) || r.Status == string(ledger.RefundPending)) {
			curr := strings.TrimSpace(r.Currency)
			if curr == "" {
				curr = agg.groupCurrency
			}
			itemTags := contrib.tags
			if itemTags == nil {
				itemTags = []string{}
			}
			var parentDesc, parentDate, parentIcon string
			parentDeleted := false
			if hasParent {
				parentDesc = expenseDisplayTitle(parent.Payee, parent.Description)
				parentDate = parent.ExpenseDate
				parentIcon = parent.Icon
				parentDeleted = parent.DeletedAt.Valid
			}
			var filteredMinor int64
			if hasCatFilter && matchedMinor != contrib.amountMinor {
				filteredMinor = matchedMinor
			}
			var totalMinorPtr *int64
			if agg.opts.Scope == SpendingScopeMyShare && contrib.totalAmountMinor != contrib.amountMinor {
				tot := contrib.totalAmountMinor
				totalMinorPtr = &tot
			}
			agg.items = append(agg.items, SpendingItemDTO{
				Kind:                  "refund",
				ID:                    r.ID,
				ExpenseID:             r.ExpenseID,
				Date:                  r.RefundDate,
				MerchantKey:           mKey,
				Description:           r.Description,
				ParentDescription:     parentDesc,
				ParentDate:            parentDate,
				ParentDeleted:         parentDeleted,
				Icon:                  parentIcon,
				Category:              contrib.category,
				CategoryBreakdown:     categorySlicesToDTO(contrib.alloc, contrib.category),
				FilteredCategoryMinor: filteredMinor,
				Tags:                  itemTags,
				AmountMinor:           contrib.amountMinor,
				TotalAmountMinor:      totalMinorPtr,
				Currency:              curr,
				PaidByUserID:          r.ReceivedByUserID,
				PaidByName:            agg.opts.MemberNames[r.ReceivedByUserID],
				RefundStatus:          r.Status,
				CreatedAt:             r.CreatedAt,
			})
		}
	}
}
