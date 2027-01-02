package api

import (
	"context"
	"log"
	"math/big"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func collectOpenExpenses(st *ledgerLoaderState, cycleNet *big.Int) ([]OpenExpenseSummaryDTO, []settledNonCallerExp) {
	openExpenses := []OpenExpenseSummaryDTO{}
	var settledNonCallerExps []settledNonCallerExp
	callerID := st.caller.ID
	for _, exp := range st.dd.expRows {
		if _, settled := st.snaps.hasSnapshot[exp.ID]; settled {
			continue
		}
		spRows := st.dd.splitsByExp[exp.ID]
		dom := expenseModelToDomain(exp, spRows)
		callerInvolved := dom.PaidByUserID == callerID || dom.OwedByUser[callerID] != 0
		if exp.DeletedAt.Valid {
			if !callerInvolved && st.meta.openAdjExpSet[exp.ID] {
				if sn, cp, allSettled := latestSettledExpSnapshot(expenseActualParticipants(dom), st.snaps.latestExpSnapByExpUser[exp.ID], st.snaps.cpByID); allSettled {
					settledNonCallerExps = append(settledNonCallerExps, settledNonCallerExp{exp: exp, sn: sn, cp: cp})
				}
			}
			continue
		}
		if !callerInvolved && !st.meta.openAdjExpSet[exp.ID] {
			if sn, cp, allSettled := latestSettledExpSnapshot(expenseActualParticipants(dom), st.snaps.latestExpSnapByExpUser[exp.ID], st.snaps.cpByID); allSettled {
				settledNonCallerExps = append(settledNonCallerExps, settledNonCallerExp{exp: exp, sn: sn, cp: cp})
				continue
			}
		}
		var userNet int64
		if callerInvolved {
			userNet = ledger.ExpenseUserNet(dom, callerID)
			// Always accumulate unfiltered open cycle net so OpenCycleNet == YourBalance.
			cycleNet.Add(cycleNet, big.NewInt(userNet))
		}
		tags := parseTagsJSON(exp.TagsJson)
		st.tags.Record(tags)
		if !st.filters.dateRange.Matches(exp.ExpenseDate) {
			continue
		}

		expCategory := st.meta.canonicalCat(exp.Category)
		expAlloc := allocateExpenseCategoriesWithLog(exp, st.meta.itemsByExp[exp.ID], st.meta.canonicalCat)
		if !ledger.MatchesAnySpendingCategorySliceWithExcludes(expAlloc, st.filters.filterCategories, st.filters.excludeCategories) {
			continue
		}
		if !ledger.MatchesSpendingTagFiltersWithExcludes(tags, st.filters.filterTags, st.filters.filterUntagged, st.filters.excludeTags, st.filters.excludeUntagged) {
			continue
		}
		if st.filters.qLower != "" {
			fields := append([]string{exp.Payee, exp.Description, expCategory}, st.meta.commentsByExp[exp.ID]...)
			for sliceCat := range expAlloc {
				if !strings.EqualFold(sliceCat, expCategory) {
					fields = append(fields, sliceCat)
				}
			}
			fields = appendAmountSearchCandidates(fields, exp.AmountMinor, exp.Currency)
			fields = appendOptionalFXAmountCandidates(fields, exp.OriginalAmountMinor, exp.OriginalCurrency)
			if !matchesQueryFilter(st.filters.qLower, fields...) {
				continue
			}
		}

		isBackdated := st.snaps.latestCP != nil &&
			exp.ExpenseDate != "" &&
			st.snaps.latestCP.SettledDate != "" &&
			exp.ExpenseDate < st.snaps.latestCP.SettledDate

		splitsDTO := make([]ExpenseSplitDTO, 0, len(spRows))
		for _, sp := range spRows {
			splitsDTO = append(splitsDTO, ExpenseSplitDTO{
				UserID:     sp.UserID,
				UserName:   st.members.Names[sp.UserID],
				OwedMinor:  sp.OwedMinor,
				ShareValue: sp.ShareValue,
			})
		}

		origAmt, origCurr, fxRate, fxRateDate, fxSource := fxFieldsFromSQL(
			exp.OriginalAmountMinor, exp.OriginalCurrency, exp.FxRate, exp.FxRateDate, exp.FxSource,
		)
		openExpenses = append(openExpenses, OpenExpenseSummaryDTO{
			ID:                  exp.ID,
			Payee:               exp.Payee,
			Description:         exp.Description,
			Icon:                exp.Icon,
			Category:            expCategory,
			CategoryBreakdown:   categorySlicesToDTO(expAlloc, expCategory),
			Tags:                tags,
			Metadata:            parseMetadataJSON(exp.MetadataJson),
			ExpenseDate:         exp.ExpenseDate,
			AmountMinor:         exp.AmountMinor,
			Currency:            exp.Currency,
			OriginalAmountMinor: origAmt,
			OriginalCurrency:    origCurr,
			FXRate:              fxRate,
			FXRateDate:          fxRateDate,
			FXSource:            fxSource,
			PaidByUserID:        exp.PaidByUserID,
			PaidByName:          st.members.Names[exp.PaidByUserID],
			SplitMode:           exp.SplitMode,
			CallerInvolved:      callerInvolved,
			UserNetMinor:        userNet,
			IsBackdated:         isBackdated,
			CommentCount:        st.meta.commentCounts[exp.ID],
			Reactions:           groupReactions(st.meta.expReactions[exp.ID], st.members.Names, callerID),
			Splits:              splitsDTO,
			CreatedAt:           exp.CreatedAt,
			UpdatedAt:           exp.UpdatedAt,
		})
	}
	return openExpenses, settledNonCallerExps
}

func collectOpenRefunds(st *ledgerLoaderState, cycleNet *big.Int) ([]RefundDTO, []settledNonCallerRefund) {
	openRefunds := []RefundDTO{}
	var settledNonCallerRefunds []settledNonCallerRefund
	callerID := st.caller.ID
	for _, r := range st.dd.refundRows {
		if r.DeletedAt.Valid {
			continue
		}
		if _, settled := st.snaps.hasRefundSnapshot[r.ID]; settled {
			continue
		}
		domR := refundModelToDomain(r)
		callerInvolved := domR.ReceivedByUserID == callerID || domR.CreditedByUser[callerID] != 0
		if !callerInvolved && r.Status == string(ledger.RefundConfirmed) {
			if rs, cp, allSettled := latestSettledRefundSnapshot(refundActualParticipants(domR), st.snaps.latestRefundSnapByRefundUser[r.ID], st.snaps.cpByID); allSettled {
				settledNonCallerRefunds = append(settledNonCallerRefunds, settledNonCallerRefund{r: r, rs: rs, cp: cp})
				continue
			}
		}
		if callerInvolved {
			// Always accumulate unfiltered open cycle net so OpenCycleNet == YourBalance.
			cycleNet.Add(cycleNet, big.NewInt(ledger.RefundUserNet(domR, callerID)))
		}
		if !st.filters.dateRange.Matches(r.RefundDate) {
			continue
		}

		parent := st.meta.expByID[r.ExpenseID]
		rAlloc := ledger.AllocateRefundCategories(
			parent.Category,
			parent.AmountMinor,
			expenseItemsSQLToDomain(st.meta.itemsByExp[r.ExpenseID]),
			parent.TaxMinor,
			parent.TipMinor,
			domR,
			st.meta.canonicalCat,
		)
		if !ledger.MatchesAnySpendingCategorySliceWithExcludes(rAlloc, st.filters.filterCategories, st.filters.excludeCategories) {
			continue
		}
		tags := parseTagsJSON(parent.TagsJson)
		if !ledger.MatchesSpendingTagFiltersWithExcludes(tags, st.filters.filterTags, st.filters.filterUntagged, st.filters.excludeTags, st.filters.excludeUntagged) {
			continue
		}
		if st.filters.qLower != "" {
			refCurr := strings.TrimSpace(r.Currency)
			if refCurr == "" {
				refCurr = parent.Currency
			}
			fields := []string{r.Description, parent.Payee, parent.Description, r.Note}
			fields = appendAmountSearchCandidates(fields, r.AmountMinor, refCurr)
			if !matchesQueryFilter(st.filters.qLower, fields...) {
				continue
			}
		}

		openRefunds = append(openRefunds, withRefundAttachments(refundToDTO(
			r, expenseDisplayTitle(parent.Payee, parent.Description), st.meta.itemNamesByExp[r.ExpenseID], st.members.Names, callerID, st.snaps.latestCP, st.snaps.settledRefundIDs[r.ID],
		), st.meta.refundAttsByID))
	}
	return openRefunds, settledNonCallerRefunds
}

func adjustmentMatchesLedgerFilters(adj sqlc.Adjustment, exp sqlc.Expense, st *ledgerLoaderState) bool {
	if st.filters.dateRange.IsActive() {
		settledDate := ""
		if adj.SettledCheckpointID.Valid {
			settledDate = st.snaps.cpByID[adj.SettledCheckpointID.String].SettledDate
		}
		adjDate := firstNonEmpty(exp.ExpenseDate, firstNonEmpty(settledDate, dateOnlyPrefix(adj.CreatedAt)))
		if !st.filters.dateRange.Matches(adjDate) {
			return false
		}
	}
	expAlloc := allocateExpenseCategoriesWithLog(exp, st.meta.itemsByExp[exp.ID], st.meta.canonicalCat)
	if !ledger.MatchesAnySpendingCategorySliceWithExcludes(expAlloc, st.filters.filterCategories, st.filters.excludeCategories) {
		return false
	}
	tags := parseTagsJSON(exp.TagsJson)
	if !ledger.MatchesSpendingTagFiltersWithExcludes(tags, st.filters.filterTags, st.filters.filterUntagged, st.filters.excludeTags, st.filters.excludeUntagged) {
		return false
	}
	if st.filters.qLower != "" {
		fields := append([]string{exp.Payee, exp.Description, adj.Summary}, st.meta.commentsByExp[exp.ID]...)
		fields = appendAmountSearchCandidates(fields, adj.UpdatedTotalMinor, exp.Currency)
		fields = appendAmountSearchCandidates(fields, adj.BaselineTotalMinor, exp.Currency)
		fields = appendAmountSearchCandidates(fields, adj.DeltaMinor, exp.Currency)
		fields = appendOptionalFXAmountCandidates(fields, exp.OriginalAmountMinor, exp.OriginalCurrency)
		if !matchesQueryFilter(st.filters.qLower, fields...) {
			return false
		}
	}
	return true
}

func collectOpenAdjustments(st *ledgerLoaderState, cycleNet *big.Int) ([]AdjustmentDTO, map[string]string) {
	openAdjByExp := make(map[string]string, len(st.meta.openAdjRows))
	openAdjustments := []AdjustmentDTO{}
	for _, adj := range st.meta.openAdjRows {
		openAdjByExp[adj.ExpenseID] = adj.ID
		// Always accumulate unfiltered open cycle net.
		cycleNet.Add(cycleNet, big.NewInt(adj.DeltaMinor))

		exp := st.meta.expByID[adj.ExpenseID]
		if !adjustmentMatchesLedgerFilters(adj, exp, st) {
			continue
		}
		openAdjustments = append(openAdjustments, adjustmentToDTO(adj, exp, st.snaps.cpByID, st.members.Names))
	}
	return openAdjustments, openAdjByExp
}

func collectOpenSettlements(st *ledgerLoaderState, cycleNet *big.Int) ([]SettlementDTO, []settledNonCallerSt) {
	openSettlements := []SettlementDTO{}
	var settledNonCallerSts []settledNonCallerSt
	callerID := st.caller.ID
	// dd.stRows is ordered settled_date ASC, created_at ASC, rowid ASC; iterate in reverse to match DESC feed order.
	for i := len(st.dd.stRows) - 1; i >= 0; i-- {
		row := st.dd.stRows[i]
		settledCPs := st.meta.settledCPByStUser[row.ID]
		callerInvolved := row.FromUserID == callerID || row.ToUserID == callerID
		if callerInvolved {
			if _, ok := settledCPs[callerID]; ok {
				continue
			}
		} else {
			fromCP, fromSettled := settledCPs[row.FromUserID]
			toCP, toSettled := settledCPs[row.ToUserID]
			if fromSettled && toSettled {
				settledDate := fromCP.SettledDate
				if toCP.SettledDate > settledDate {
					settledDate = toCP.SettledDate
				}
				settledNonCallerSts = append(settledNonCallerSts, settledNonCallerSt{st: row, settledDate: settledDate})
				continue
			}
		}
		if row.FromUserID == callerID {
			cycleNet.Add(cycleNet, big.NewInt(row.AmountMinor))
		} else if row.ToUserID == callerID {
			cycleNet.Sub(cycleNet, big.NewInt(row.AmountMinor))
		}
		if !st.filters.dateRange.Matches(row.SettledDate) {
			continue
		}
		if st.filters.qLower != "" {
			fromName := st.members.Names[row.FromUserID]
			toName := st.members.Names[row.ToUserID]
			if !matchesSettlementQuery(st.filters.qLower, fromName, toName, row.Method, row.Note, row.AmountMinor, row.Currency, row.OriginalAmountMinor, row.OriginalCurrency) {
				continue
			}
		}
		openSettlements = append(openSettlements, settlementToDTO(row, st.members.Names, callerID))
	}
	return openSettlements, settledNonCallerSts
}

func countFilteredSettledNonCallerSts(st *ledgerLoaderState, settledNonCallerSts []settledNonCallerSt) int {
	if st.filters.hasCategoryOrTagFilter() {
		return 0
	}
	count := 0
	for _, sc := range settledNonCallerSts {
		if !st.filters.dateRange.Matches(sc.st.SettledDate) {
			continue
		}
		fromName := st.members.Names[sc.st.FromUserID]
		toName := st.members.Names[sc.st.ToUserID]
		if !matchesSettlementQuery(st.filters.qLower, fromName, toName, sc.st.Method, sc.st.Note, sc.st.AmountMinor, sc.st.Currency, sc.st.OriginalAmountMinor, sc.st.OriginalCurrency) {
			continue
		}
		count++
	}
	return count
}

func buildSettledSettlementDTO(row sqlc.Settlement, names map[string]string, qLower string, callerInvolved bool, cpID string, cpSeq int, cpLabel, cpSettledDate string) (SettledSettlementDTO, bool) {
	fromName := names[row.FromUserID]
	toName := names[row.ToUserID]
	if !matchesSettlementQuery(qLower, fromName, toName, row.Method, row.Note, row.AmountMinor, row.Currency, row.OriginalAmountMinor, row.OriginalCurrency) {
		return SettledSettlementDTO{}, false
	}
	origAmt, origCurr, fxRate, fxRateDate, fxSource := fxFieldsFromSQL(
		row.OriginalAmountMinor, row.OriginalCurrency, row.FxRate, row.FxRateDate, row.FxSource,
	)
	stCurrency := strings.TrimSpace(row.Currency)
	if stCurrency == "" {
		stCurrency = ledger.DefaultCurrency
	}
	return SettledSettlementDTO{
		ID:                    row.ID,
		GroupID:               row.GroupID,
		FromUserID:            row.FromUserID,
		FromName:              fromName,
		ToUserID:              row.ToUserID,
		ToName:                toName,
		AmountMinor:           row.AmountMinor,
		Currency:              stCurrency,
		OriginalAmountMinor:   origAmt,
		OriginalCurrency:      origCurr,
		FXRate:                fxRate,
		FXRateDate:            fxRateDate,
		FXSource:              fxSource,
		Method:                row.Method,
		Note:                  row.Note,
		SettledDate:           row.SettledDate,
		CallerInvolved:        callerInvolved,
		CreatedBy:             row.CreatedBy,
		CreatedAt:             row.CreatedAt,
		CheckpointID:          cpID,
		CheckpointSeq:         cpSeq,
		CheckpointLabel:       cpLabel,
		CheckpointSettledDate: cpSettledDate,
	}, true
}

func buildSettledSettlementDTOs(ctx context.Context, q *sqlc.Queries, st *ledgerLoaderState, settledNonCallerSts []settledNonCallerSt) ([]SettledSettlementDTO, error) {
	settledSettlements := []SettledSettlementDTO{}
	if st.filters.hasCategoryOrTagFilter() {
		return settledSettlements, nil
	}
	settledStRows, err := q.ListSettledSettlementsForUser(ctx, sqlc.ListSettledSettlementsForUserParams{
		GroupID: st.group.ID,
		UserID:  st.caller.ID,
	})
	if err != nil {
		log.Printf("ledger load settled settlements failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load settled settlements")
	}
	for _, row := range settledStRows {
		if !st.filters.dateRange.Matches(row.SettledDate) {
			continue
		}
		stModel := sqlc.Settlement{
			ID:                  row.ID,
			GroupID:             row.GroupID,
			FromUserID:          row.FromUserID,
			ToUserID:            row.ToUserID,
			AmountMinor:         row.AmountMinor,
			Method:              row.Method,
			Note:                row.Note,
			SettledDate:         row.SettledDate,
			CreatedBy:           row.CreatedBy,
			CreatedAt:           row.CreatedAt,
			Currency:            row.Currency,
			OriginalAmountMinor: row.OriginalAmountMinor,
			OriginalCurrency:    row.OriginalCurrency,
			FxRate:              row.FxRate,
			FxRateDate:          row.FxRateDate,
			FxSource:            row.FxSource,
		}
		if dto, ok := buildSettledSettlementDTO(stModel, st.members.Names, st.filters.qLower, true, row.UserCheckpointID, int(row.CheckpointSeq), checkpointLabel(int(row.CheckpointSeq)), row.CheckpointSettledDate); ok {
			settledSettlements = append(settledSettlements, dto)
		}
	}
	for _, sc := range settledNonCallerSts {
		if !st.filters.dateRange.Matches(sc.st.SettledDate) {
			continue
		}
		if dto, ok := buildSettledSettlementDTO(sc.st, st.members.Names, st.filters.qLower, false, "", 0, "", sc.settledDate); ok {
			settledSettlements = append(settledSettlements, dto)
		}
	}
	return settledSettlements, nil
}

func buildSettledAdjustmentDTOs(ctx context.Context, q *sqlc.Queries, st *ledgerLoaderState) ([]AdjustmentDTO, error) {
	settledAdjRows, err := q.ListSettledAdjustmentsForUser(ctx, sqlc.ListSettledAdjustmentsForUserParams{
		GroupID:        st.group.ID,
		AffectedUserID: st.caller.ID,
	})
	if err != nil {
		log.Printf("ledger load settled adjustments failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load settled adjustments")
	}
	settledAdjustments := []AdjustmentDTO{}
	for _, adj := range settledAdjRows {
		exp := st.meta.expByID[adj.ExpenseID]
		if !adjustmentMatchesLedgerFilters(adj, exp, st) {
			continue
		}
		settledAdjustments = append(settledAdjustments, adjustmentToDTO(adj, exp, st.snaps.cpByID, st.members.Names))
	}
	return settledAdjustments, nil
}

func buildSettledItemDTO(st *ledgerLoaderState, sn sqlc.ExpenseUserSnapshot, exp sqlc.Expense, hasLive bool, cpID string, cpSeq int, cpLabel, settledDate string, callerInvolved bool, openAdjID string) (SettledItemDTO, bool) {
	payee, description, icon, expenseDate := resolveSettledExpenseMeta(sn, exp, hasLive)
	if !st.filters.dateRange.Matches(expenseDate) {
		return SettledItemDTO{}, false
	}
	snapCat := strings.TrimSpace(exp.Category)
	if snapCat == "" {
		snapCat = strings.TrimSpace(sn.Category)
	}
	snapCat = st.meta.canonicalCat(snapCat)
	expAlloc := map[string]int64{snapCat: sn.TotalMinor}
	if hasLive && len(st.meta.itemsByExp[sn.ExpenseID]) > 0 {
		if exp.AmountMinor == sn.TotalMinor {
			expAlloc = allocateExpenseCategoriesWithLog(exp, st.meta.itemsByExp[sn.ExpenseID], st.meta.canonicalCat)
		} else if sn.TotalMinor > 0 {
			liveAlloc := allocateExpenseCategoriesWithLog(exp, st.meta.itemsByExp[sn.ExpenseID], st.meta.canonicalCat)
			if len(liveAlloc) > 1 {
				if scaled, allocErr := ledger.AllocateExactWeights(sn.TotalMinor, liveAlloc); allocErr == nil {
					expAlloc = scaled
				}
			}
		}
	}
	if !ledger.MatchesAnySpendingCategorySliceWithExcludes(expAlloc, st.filters.filterCategories, st.filters.excludeCategories) {
		return SettledItemDTO{}, false
	}
	tags := parseTagsJSON(exp.TagsJson)
	if !ledger.MatchesSpendingTagFiltersWithExcludes(tags, st.filters.filterTags, st.filters.filterUntagged, st.filters.excludeTags, st.filters.excludeUntagged) {
		return SettledItemDTO{}, false
	}
	if st.filters.qLower != "" {
		fields := append([]string{payee, description, snapCat}, st.meta.commentsByExp[sn.ExpenseID]...)
		for sliceCat := range expAlloc {
			if !strings.EqualFold(sliceCat, snapCat) {
				fields = append(fields, sliceCat)
			}
		}
		fields = appendAmountSearchCandidates(fields, sn.TotalMinor, exp.Currency)
		fields = appendOptionalFXAmountCandidates(fields, exp.OriginalAmountMinor, exp.OriginalCurrency)
		if !matchesQueryFilter(st.filters.qLower, fields...) {
			return SettledItemDTO{}, false
		}
	}

	var adjDelta, adjTotal int64
	var removed bool
	if exp.DeletedAt.Valid {
		adjTotal = 0
		adjDelta = -sn.TotalMinor
		removed = sn.TotalMinor > 0
	} else {
		adjTotal = exp.AmountMinor
		adjDelta = exp.AmountMinor - sn.TotalMinor
	}

	var owedMinor, userNetMinor int64
	if callerInvolved {
		owedMinor = sn.OwedMinor
		userNetMinor = sn.UserNetMinor
	}
	return SettledItemDTO{
		SnapshotID:         sn.ID,
		ExpenseID:          sn.ExpenseID,
		CheckpointID:       cpID,
		CheckpointSeq:      cpSeq,
		CheckpointLabel:    cpLabel,
		SettledDate:        settledDate,
		Payee:              payee,
		Description:        description,
		Icon:               icon,
		Category:           snapCat,
		CategoryBreakdown:  categorySlicesToDTO(expAlloc, snapCat),
		Tags:               tags,
		ExpenseDate:        expenseDate,
		TotalMinor:         sn.TotalMinor,
		PaidByUserID:       sn.PaidByUserID,
		PaidByName:         st.members.Names[sn.PaidByUserID],
		SplitMode:          exp.SplitMode,
		OwedMinor:          owedMinor,
		CallerInvolved:     callerInvolved,
		UserNetMinor:       userNetMinor,
		AdjustedDeltaMinor: adjDelta,
		AdjustedTotalMinor: adjTotal,
		RemovedAboveLine:   removed,
		OpenAdjustmentID:   openAdjID,
		CommentCount:       st.meta.commentCounts[sn.ExpenseID],
		Reactions:          groupReactions(st.meta.expReactions[sn.ExpenseID], st.members.Names, st.caller.ID),
		Splits:             parseSplitsJSON(sn.SplitsJson),
		CreatedAt:          firstNonEmpty(exp.CreatedAt, sn.CreatedAt),
	}, true
}

func buildSettledItemDTOs(st *ledgerLoaderState, openAdjByExp map[string]string, settledNonCallerExps []settledNonCallerExp) []SettledItemDTO {
	settledItems := []SettledItemDTO{}
	for _, sn := range st.snaps.latestSnaps {
		exp, hasLive := st.meta.expByID[sn.ExpenseID]
		cp := st.snaps.cpByID[sn.UserCheckpointID]
		if dto, ok := buildSettledItemDTO(st, sn, exp, hasLive, sn.UserCheckpointID, int(cp.Seq), checkpointLabel(int(cp.Seq)), cp.SettledDate, true, openAdjByExp[sn.ExpenseID]); ok {
			settledItems = append(settledItems, dto)
		}
	}
	for _, sc := range settledNonCallerExps {
		if dto, ok := buildSettledItemDTO(st, sc.sn, sc.exp, true, "", 0, "", sc.cp.SettledDate, false, ""); ok {
			settledItems = append(settledItems, dto)
		}
	}
	return settledItems
}

func buildSettledRefundDTO(st *ledgerLoaderState, rs sqlc.RefundUserSnapshot, ref sqlc.Refund, hasLive bool, cpID string, cpSeq int, cpLabel, settledDate string, callerInvolved bool) (SettledRefundDTO, bool) {
	description, refundDate := resolveSettledRefundMeta(rs, ref, hasLive)
	if !st.filters.dateRange.Matches(refundDate) {
		return SettledRefundDTO{}, false
	}
	parent := st.meta.expByID[rs.ExpenseID]
	var domR ledger.Refund
	if hasLive {
		domR = refundModelToDomain(ref)
		domR.AmountMinor = rs.AmountMinor
	} else {
		domR = ledger.Refund{ID: rs.RefundID, ExpenseID: rs.ExpenseID, AmountMinor: rs.AmountMinor}
	}
	rAlloc := ledger.AllocateRefundCategories(
		parent.Category,
		parent.AmountMinor,
		expenseItemsSQLToDomain(st.meta.itemsByExp[rs.ExpenseID]),
		parent.TaxMinor,
		parent.TipMinor,
		domR,
		st.meta.canonicalCat,
	)
	if !ledger.MatchesAnySpendingCategorySliceWithExcludes(rAlloc, st.filters.filterCategories, st.filters.excludeCategories) {
		return SettledRefundDTO{}, false
	}
	tags := parseTagsJSON(parent.TagsJson)
	if !ledger.MatchesSpendingTagFiltersWithExcludes(tags, st.filters.filterTags, st.filters.filterUntagged, st.filters.excludeTags, st.filters.excludeUntagged) {
		return SettledRefundDTO{}, false
	}
	if st.filters.qLower != "" {
		refCurr := strings.TrimSpace(ref.Currency)
		if refCurr == "" {
			refCurr = parent.Currency
		}
		fields := []string{description, ref.Note, parent.Payee, parent.Description}
		fields = appendAmountSearchCandidates(fields, rs.AmountMinor, refCurr)
		if !matchesQueryFilter(st.filters.qLower, fields...) {
			return SettledRefundDTO{}, false
		}
	}
	var creditedMinor, userNetMinor int64
	if callerInvolved {
		creditedMinor = rs.CreditedMinor
		userNetMinor = rs.UserNetMinor
	}
	return SettledRefundDTO{
		SnapshotID:       rs.ID,
		RefundID:         rs.RefundID,
		ExpenseID:        rs.ExpenseID,
		CheckpointID:     cpID,
		CheckpointSeq:    cpSeq,
		CheckpointLabel:  cpLabel,
		SettledDate:      settledDate,
		Description:      description,
		RefundDate:       refundDate,
		AmountMinor:      rs.AmountMinor,
		ReceivedByUserID: rs.ReceivedByUserID,
		ReceivedByName:   st.members.Names[rs.ReceivedByUserID],
		CreditedMinor:    creditedMinor,
		CallerInvolved:   callerInvolved,
		UserNetMinor:     userNetMinor,
		CreditedByUser:   parseSplitsJSON(rs.SplitsJson),
		CreatedAt:        firstNonEmpty(ref.CreatedAt, rs.CreatedAt),
	}, true
}

func buildSettledRefundDTOs(st *ledgerLoaderState, settledNonCallerRefunds []settledNonCallerRefund) []SettledRefundDTO {
	settledRefunds := []SettledRefundDTO{}
	for _, rs := range st.snaps.latestRefundSnaps {
		ref, hasLive := st.meta.refundByID[rs.RefundID]
		cp := st.snaps.cpByID[rs.UserCheckpointID]
		if dto, ok := buildSettledRefundDTO(st, rs, ref, hasLive, rs.UserCheckpointID, int(cp.Seq), checkpointLabel(int(cp.Seq)), cp.SettledDate, true); ok {
			settledRefunds = append(settledRefunds, dto)
		}
	}
	for _, sc := range settledNonCallerRefunds {
		if dto, ok := buildSettledRefundDTO(st, sc.rs, sc.r, true, "", 0, "", sc.cp.SettledDate, false); ok {
			settledRefunds = append(settledRefunds, dto)
		}
	}
	return settledRefunds
}
