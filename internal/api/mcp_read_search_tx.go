package api

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

var mcpValidSearchSplitModes = map[string]struct{}{
	"shared":   {},
	"personal": {},
	"equal":    {},
	"exact":    {},
	"percent":  {},
	"shares":   {},
	"itemized": {},
}

func matchesMCPSplitModeFilter(itemSplitMode string, splitRows []sqlc.ExpenseSplit, filterSplitMode string) bool {
	if filterSplitMode == "" {
		return true
	}
	switch filterSplitMode {
	case "personal":
		return isPersonalExpenseSplits(itemSplitMode, splitRows)
	case "shared":
		return !isPersonalExpenseSplits(itemSplitMode, splitRows)
	default:
		return itemSplitMode == filterSplitMode
	}
}

func computePendingRefundAgeDays(refundDate string, now time.Time) *int {
	parsed, err := time.Parse("2006-01-02", strings.TrimSpace(refundDate))
	if err != nil {
		return nil
	}
	todayUTC := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	days := int(todayUTC.Sub(parsed) / (24 * time.Hour))
	if days < 0 {
		days = 0
	}
	return &days
}

// searchGroupItemsMCPTx is the dedicated filter + keyset pagination helper enforcing Section 7.6.
func (s *server) searchGroupItemsMCPTx(
	ctx context.Context,
	q *sqlc.Queries,
	group sqlc.Group,
	callerID string,
	f mcpSearchExpenseFilter,
	now time.Time,
) ([]mcpSearchItem, int, mcpSearchSummary, string, bool, *mcpVisibilityWindow, error) {
	members, err := loadGroupMembersData(ctx, q, group.ID)
	if err != nil {
		return nil, 0, mcpSearchSummary{}, "", false, nil, err
	}
	var payerID string
	if f.PayerRef != "" {
		m, err := resolveMCPGroupMember(members, f.PayerRef, callerID)
		if err != nil {
			return nil, 0, mcpSearchSummary{}, "", false, nil, fmt.Errorf("%w: %s", errMCPValidation, err.Error())
		}
		payerID = m.ID
	}

	dd, err := loadGroupDomainData(ctx, q, group.ID)
	if err != nil {
		return nil, 0, mcpSearchSummary{}, "", false, nil, err
	}
	allItemRows, err := q.ListGroupExpenseItems(ctx, group.ID)
	if err != nil {
		return nil, 0, mcpSearchSummary{}, "", false, nil, err
	}
	itemsByExp := groupItemsByExpense(allItemRows)
	groupCatCanonical := make(map[string]string)
	for _, c := range parseGroupCategoriesJSON(group.CategoriesJson) {
		groupCatCanonical[strings.ToLower(c)] = c
	}
	canonicalCat := func(raw string) string {
		c := strings.TrimSpace(raw)
		if c == "" {
			c = ledger.DefaultFallbackCategory
		}
		if canon, ok := groupCatCanonical[strings.ToLower(c)]; ok {
			return canon
		}
		return c
	}
	win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, callerID, now)
	if err != nil {
		return nil, 0, mcpSearchSummary{}, "", false, nil, err
	}

	allComments, err := q.ListGroupComments(ctx, group.ID)
	if err != nil {
		return nil, 0, mcpSearchSummary{}, "", false, nil, err
	}
	commentsByExp := make(map[string][]string)
	for _, c := range allComments {
		commentsByExp[c.ExpenseID] = append(commentsByExp[c.ExpenseID], c.Body)
	}

	activeRefundCountByExp := make(map[string]int)
	for _, r := range dd.refundRows {
		if r.DeletedAt.Valid {
			continue
		}
		if (r.RefundDate != "" && r.RefundDate >= win.rollingCutoffDate) || !win.IsRefundSettledForCaller(r, nil) {
			activeRefundCountByExp[r.ExpenseID]++
		}
	}

	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}

	type expVisState struct {
		visible bool
		settled bool
	}
	expByID := make(map[string]sqlc.Expense, len(dd.expRows))
	expStateByID := make(map[string]expVisState, len(dd.expRows))
	matched := make([]mcpSearchItem, 0)
	filterCategories := ledger.NormalizeSpendingCategoryFilters(nil, f.Category)
	excludeCategories := ledger.NormalizeSpendingCategoryFilters(f.ExcludeCategories, "")
	excludeTags := ledger.NormalizeSpendingTagFilters(f.ExcludeTags, "")
	var filterTags []string
	if f.Tag != "" {
		filterTags = []string{f.Tag}
	}
	hasParentExclude := len(excludeCategories) > 0 || len(excludeTags) > 0 || f.ExcludeUntagged

	for _, exp := range dd.expRows {
		expByID[exp.ID] = exp
		if exp.DeletedAt.Valid {
			expStateByID[exp.ID] = expVisState{visible: false, settled: false}
			continue
		}
		spRows := dd.splitsByExp[exp.ID]
		// Strictly enforce Section 7.6 visibility window once per expense before matching or returning.
		settled := win.IsExpenseSettledForCaller(exp, spRows)
		visible := (exp.ExpenseDate != "" && exp.ExpenseDate >= win.rollingCutoffDate) || !settled
		expStateByID[exp.ID] = expVisState{visible: visible, settled: settled}
		if !visible {
			continue
		}
		if f.RefundStatus != "" {
			continue
		}
		if f.Settled != nil && settled != *f.Settled {
			continue
		}
		if payerID != "" && exp.PaidByUserID != payerID {
			continue
		}
		if f.DateFrom != "" && exp.ExpenseDate < f.DateFrom {
			continue
		}
		if f.DateTo != "" && exp.ExpenseDate > f.DateTo {
			continue
		}
		hasReceipt := exp.ReceiptUri.Valid && strings.TrimSpace(exp.ReceiptUri.String) != ""
		if f.HasReceipt != nil && hasReceipt != *f.HasReceipt {
			continue
		}
		var recRuleID string
		if exp.RecurringRuleID.Valid {
			recRuleID = strings.TrimSpace(exp.RecurringRuleID.String)
		}
		if f.Recurring != nil && (recRuleID != "") != *f.Recurring {
			continue
		}
		if !matchesMCPSplitModeFilter(exp.SplitMode, spRows, f.SplitMode) {
			continue
		}
		cat := canonicalCat(exp.Category)
		expAlloc := allocateExpenseCategoriesWithLog(exp, itemsByExp[exp.ID], canonicalCat)
		if !ledger.MatchesAnySpendingCategorySliceWithExcludes(expAlloc, filterCategories, excludeCategories) {
			continue
		}
		tags := parseTagsJSON(exp.TagsJson)
		if f.Untagged != nil && (len(tags) == 0) != *f.Untagged {
			continue
		}
		if !ledger.MatchesSpendingTagFiltersWithExcludes(tags, filterTags, false, excludeTags, f.ExcludeUntagged) {
			continue
		}
		metadata := parseMetadataJSON(exp.MetadataJson)
		if f.Query != "" {
			fields := append([]string{exp.Payee, exp.Description, cat}, commentsByExp[exp.ID]...)
			for sliceCat := range expAlloc {
				if !strings.EqualFold(sliceCat, cat) {
					fields = append(fields, sliceCat)
				}
			}
			for k, v := range metadata {
				fields = append(fields, k, v)
			}
			fields = appendAmountSearchCandidates(fields, exp.AmountMinor, exp.Currency)
			fields = appendOptionalFXAmountCandidates(fields, exp.OriginalAmountMinor, exp.OriginalCurrency)
			if !matchesQueryFilter(f.Query, fields...) {
				continue
			}
		}

		dom := expenseModelToDomain(exp, spRows)
		var userNet int64
		if dom.PaidByUserID == callerID || dom.OwedByUser[callerID] != 0 {
			userNet = ledger.ExpenseUserNet(dom, callerID)
		}
		var origAmt *int64
		var origCurr string
		if exp.OriginalAmountMinor.Valid {
			v := exp.OriginalAmountMinor.Int64
			origAmt = &v
		}
		if exp.OriginalCurrency.Valid {
			origCurr = exp.OriginalCurrency.String
		}

		commentCnt := len(commentsByExp[exp.ID])
		refundCnt := activeRefundCountByExp[exp.ID]

		item := mcpSearchItem{
			ItemType:            "expense",
			ID:                  exp.ID,
			Date:                exp.ExpenseDate,
			Payee:               exp.Payee,
			Description:         exp.Description,
			Title:               expenseDisplayTitle(exp.Payee, exp.Description),
			Category:            cat,
			CategoryBreakdown:   formatMCPCategoryBreakdown(categorySlicesToDTO(expAlloc, cat), exp.Currency),
			Tags:                tags,
			Metadata:            metadata,
			AmountMinor:         exp.AmountMinor,
			Currency:            exp.Currency,
			AmountFormatted:     formatMCPMoney(exp.AmountMinor, exp.Currency),
			OriginalAmountMinor: origAmt,
			OriginalCurrency:    origCurr,
			PaidByUserID:        exp.PaidByUserID,
			PaidByName:          members.Names[exp.PaidByUserID],
			SplitMode:           exp.SplitMode,
			HasReceipt:          &hasReceipt,
			CommentCount:        &commentCnt,
			RefundCount:         &refundCnt,
			RecurringRuleID:     recRuleID,
			UserNetMinor:        userNet,
			UserNetFormatted:    formatMCPSignedMoney(userNet, exp.Currency),
			Settled:             settled,
			CreatedAt:           exp.CreatedAt,
			URL:                 mcpExpenseURL(s.publicURL, group.ID, exp.ID),
		}
		if win.callerOpenAdjExpIDs[exp.ID] {
			delta := win.callerOpenAdjDeltaByExp[exp.ID]
			item.HasOpenAdjustment = true
			item.OpenAdjustmentDeltaMinor = delta
			item.OpenAdjustmentDeltaFormatted = formatMCPSignedMoney(delta, groupCurr)
		}
		matched = append(matched, item)
	}

	if f.IncludeRefunds && f.HasReceipt == nil {
		for _, r := range dd.refundRows {
			if r.DeletedAt.Valid {
				continue
			}
			if f.RefundStatus != "" && r.Status != f.RefundStatus {
				continue
			}
			settled := win.IsRefundSettledForCaller(r, nil)
			visible := (r.RefundDate != "" && r.RefundDate >= win.rollingCutoffDate) || !settled
			if !visible {
				continue
			}
			if f.Settled != nil && settled != *f.Settled {
				continue
			}
			if payerID != "" && r.ReceivedByUserID != payerID {
				continue
			}
			if f.DateFrom != "" && r.RefundDate < f.DateFrom {
				continue
			}
			if f.DateTo != "" && r.RefundDate > f.DateTo {
				continue
			}

			// Never read, filter, or return fields from an out-of-window or deleted parent expense.
			parent, hasParent := expByID[r.ExpenseID]
			parentVisible := hasParent && !parent.DeletedAt.Valid && expStateByID[r.ExpenseID].visible
			var parentExpID, parentPayee, parentDesc, cat, itemURL string
			var tags []string
			var rAlloc map[string]int64
			domR := refundModelToDomain(r)
			if parentVisible {
				parentExpID = r.ExpenseID
				parentPayee = parent.Payee
				parentDesc = parent.Description
				cat = canonicalCat(parent.Category)
				tags = parseTagsJSON(parent.TagsJson)
				itemURL = mcpExpenseURL(s.publicURL, group.ID, r.ExpenseID)
				rAlloc = ledger.AllocateRefundCategories(
					cat,
					parent.AmountMinor,
					expenseItemsSQLToDomain(itemsByExp[r.ExpenseID]),
					parent.TaxMinor,
					parent.TipMinor,
					domR,
					canonicalCat,
				)
			}
			if (f.Category != "" || hasParentExclude) && (!parentVisible || !ledger.MatchesAnySpendingCategorySliceWithExcludes(rAlloc, filterCategories, excludeCategories)) {
				continue
			}
			if f.Untagged != nil && (!parentVisible || (len(tags) == 0) != *f.Untagged) {
				continue
			}
			if (f.Tag != "" || len(excludeTags) > 0 || f.ExcludeUntagged) && (!parentVisible || !ledger.MatchesSpendingTagFiltersWithExcludes(tags, filterTags, false, excludeTags, f.ExcludeUntagged)) {
				continue
			}
			if f.Recurring != nil {
				if !parentVisible {
					continue
				}
				parentRec := parent.RecurringRuleID.Valid && strings.TrimSpace(parent.RecurringRuleID.String) != ""
				if parentRec != *f.Recurring {
					continue
				}
			}
			if f.SplitMode != "" {
				if !parentVisible || !matchesMCPSplitModeFilter(parent.SplitMode, dd.splitsByExp[parent.ID], f.SplitMode) {
					continue
				}
			}
			if f.Query != "" {
				fields := []string{r.Description, r.Note}
				if parentVisible {
					fields = append(fields, parentPayee, parentDesc, cat)
				}
				fields = appendAmountSearchCandidates(fields, r.AmountMinor, r.Currency)
				if !matchesQueryFilter(f.Query, fields...) {
					continue
				}
			}

			var userNet int64
			if domR.ReceivedByUserID == callerID || domR.CreditedByUser[callerID] != 0 {
				userNet = ledger.RefundUserNet(domR, callerID)
			}
			if tags == nil {
				tags = []string{}
			}
			var refBreakdown []mcpCategoryBreakdownEntry
			if parentVisible {
				refBreakdown = formatMCPCategoryBreakdown(categorySlicesToDTO(rAlloc, cat), r.Currency)
			}
			var ageDays *int
			if r.Status == string(ledger.RefundPending) {
				ageDays = computePendingRefundAgeDays(r.RefundDate, now)
			}
			matched = append(matched, mcpSearchItem{
				ItemType:          "refund",
				CategoryBreakdown: refBreakdown,
				ID:                r.ID,
				ParentExpenseID:   parentExpID,
				Date:              r.RefundDate,
				Payee:             parentPayee,
				Description:       r.Description,
				Note:              r.Note,
				Title:             r.Description,
				Category:          cat,
				Tags:              tags,
				Metadata:          map[string]string{},
				AmountMinor:       r.AmountMinor,
				Currency:          r.Currency,
				AmountFormatted:   formatMCPMoney(r.AmountMinor, r.Currency),
				PaidByUserID:      r.ReceivedByUserID,
				PaidByName:        members.Names[r.ReceivedByUserID],
				Status:            r.Status,
				RefundStatus:      r.Status,
				AgeDays:           ageDays,
				UserNetMinor:      userNet,
				UserNetFormatted:  formatMCPSignedMoney(userNet, r.Currency),
				Settled:           settled,
				CreatedAt:         r.CreatedAt,
				URL:               itemURL,
			})
		}
	}

	summary := computeMCPSearchSummary(matched, groupCurr, f.Category, excludeCategories)

	if f.SortBy == "amount" {
		slices.SortFunc(matched, func(a, b mcpSearchItem) int {
			if a.AmountMinor != b.AmountMinor {
				if a.AmountMinor > b.AmountMinor {
					return -1
				}
				return 1
			}
			if a.Date != b.Date {
				return strings.Compare(b.Date, a.Date)
			}
			if a.CreatedAt != b.CreatedAt {
				return strings.Compare(b.CreatedAt, a.CreatedAt)
			}
			return strings.Compare(b.ID, a.ID)
		})
	} else {
		slices.SortFunc(matched, func(a, b mcpSearchItem) int {
			if a.Date != b.Date {
				return strings.Compare(b.Date, a.Date)
			}
			if a.CreatedAt != b.CreatedAt {
				return strings.Compare(b.CreatedAt, a.CreatedAt)
			}
			return strings.Compare(b.ID, a.ID)
		})
	}

	total := len(matched)
	start := 0
	if f.Cursor != nil {
		start = total
		for i, item := range matched {
			var cmp int
			if f.SortBy == "amount" {
				cmp = cmpMCPAmountKeyset(item.AmountMinor, item.Date, item.CreatedAt, item.ID, f.Cursor)
			} else {
				cmp = cmpMCPKeyset(item.Date, item.CreatedAt, item.ID, f.Cursor)
			}
			if cmp < 0 {
				start = i
				break
			}
		}
	}
	if start >= total {
		return []mcpSearchItem{}, total, summary, "", false, win, nil
	}
	end := start + f.Limit
	hasMore := false
	nextCursor := ""
	if end < total {
		hasMore = true
		last := matched[end-1]
		if f.SortBy == "amount" {
			nextCursor = encodeMCPAmountCursor(last.AmountMinor, last.Date, last.CreatedAt, last.ID)
		} else {
			nextCursor = encodeMCPCursor(last.Date, last.CreatedAt, last.ID)
		}
	} else {
		end = total
	}
	return matched[start:end], total, summary, nextCursor, hasMore, win, nil
}
