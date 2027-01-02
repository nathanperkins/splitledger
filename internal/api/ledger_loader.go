package api

import (
	"context"
	"log"
	"math/big"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

type ledgerFilterParams struct {
	qLower            string
	filterCategories  []string
	excludeCategories []string
	filterTags        []string
	filterUntagged    bool
	excludeTags       []string
	excludeUntagged   bool
	dateRange         ledger.DateRange
}

func (f ledgerFilterParams) hasCategoryOrTagFilter() bool {
	return len(f.filterCategories) > 0 || len(f.excludeCategories) > 0 ||
		len(f.filterTags) > 0 || f.filterUntagged ||
		len(f.excludeTags) > 0 || f.excludeUntagged
}

type settledNonCallerExp struct {
	exp sqlc.Expense
	sn  sqlc.ExpenseUserSnapshot
	cp  sqlc.UserCheckpoint
}

type settledNonCallerRefund struct {
	r  sqlc.Refund
	rs sqlc.RefundUserSnapshot
	cp sqlc.UserCheckpoint
}

type settledNonCallerSt struct {
	st          sqlc.Settlement
	settledDate string
}

type ledgerSnapshotState struct {
	checkpoints                  []UserCheckpointDTO
	latestCP                     *UserCheckpointDTO
	cpByID                       map[string]sqlc.UserCheckpoint
	stByID                       map[string]SettlementDTO
	latestExpSnapByExpUser       map[string]map[string]sqlc.ExpenseUserSnapshot
	latestSnaps                  []sqlc.ExpenseUserSnapshot
	hasSnapshot                  map[string]struct{}
	latestRefundSnapByRefundUser map[string]map[string]sqlc.RefundUserSnapshot
	latestRefundSnaps            []sqlc.RefundUserSnapshot
	hasRefundSnapshot            map[string]struct{}
	settledRefundIDs             map[string]bool
}

type ledgerMetadataState struct {
	openAdjRows       []sqlc.Adjustment
	openAdjExpSet     map[string]bool
	settledCPByStUser map[string]map[string]sqlc.UserCheckpoint
	commentCounts     map[string]int64
	commentsByExp     map[string][]string
	expReactions      map[string][]sqlc.Reaction
	expByID           map[string]sqlc.Expense
	itemsByExp        map[string][]sqlc.ExpenseItem
	itemNamesByExp    map[string]map[string]string
	canonicalCat      func(string) string
	refundByID        map[string]sqlc.Refund
	refundAttsByID    map[string][]ReceiptAttachmentDTO
}

type ledgerLoaderState struct {
	caller  *sqlc.User
	group   sqlc.Group
	members groupMembersData
	dd      groupDomainData
	snaps   ledgerSnapshotState
	meta    ledgerMetadataState
	filters ledgerFilterParams
	tags    ledger.TagCatalog
}

func parseLedgerFilterParams(in *getLedgerInput) (ledgerFilterParams, error) {
	dateRange, err := ledger.ParseDateRange(in.DateFrom, in.DateTo)
	if err != nil {
		return ledgerFilterParams{}, huma.Error422UnprocessableEntity(err.Error())
	}
	filterCategories, err := validateSpendingCategoryFilters(in.Category, "")
	if err != nil {
		return ledgerFilterParams{}, err
	}
	filterTags, err := validateSpendingTagFilters(in.Tag, "")
	if err != nil {
		return ledgerFilterParams{}, err
	}
	excludeCategories, err := validateSpendingCategoryFilters(in.ExcludeCategory, "")
	if err != nil {
		return ledgerFilterParams{}, err
	}
	excludeTags, err := validateSpendingTagFilters(in.ExcludeTag, "")
	if err != nil {
		return ledgerFilterParams{}, err
	}
	return ledgerFilterParams{
		qLower:            strings.ToLower(strings.TrimSpace(in.Q)),
		filterCategories:  filterCategories,
		excludeCategories: excludeCategories,
		filterTags:        filterTags,
		filterUntagged:    in.Untagged,
		excludeTags:       excludeTags,
		excludeUntagged:   in.ExcludeUntagged,
		dateRange:         dateRange,
	}, nil
}

func (s *server) loadLedgerTx(ctx context.Context, q *sqlc.Queries, caller *sqlc.User, group sqlc.Group, in *getLedgerInput) (*getLedgerOutput, error) {
	members, err := loadGroupMembersData(ctx, q, group.ID)
	if err != nil {
		log.Printf("ledger load members failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load group members")
	}

	dd, err := loadGroupDomainData(ctx, q, group.ID)
	if err != nil {
		log.Printf("ledger load domain data failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load ledger data")
	}

	balances := ledger.ComputeLifetimeBalancesWithRefunds(members.IDs, dd.domainExps, dd.domainRefunds, dd.domainSts)
	balDTOs, transferDTOs := buildBalanceAndTransferDTOs(members, balances)

	snaps, err := loadLedgerSnapshots(ctx, q, group.ID, caller.ID, dd, members)
	if err != nil {
		return nil, err
	}

	meta, filters, err := loadLedgerMetadata(ctx, q, group, caller.ID, dd, snaps.cpByID, in)
	if err != nil {
		return nil, err
	}

	st := &ledgerLoaderState{
		caller:  caller,
		group:   group,
		members: members,
		dd:      dd,
		snaps:   snaps,
		meta:    meta,
		filters: filters,
	}

	cycleNet := new(big.Int)
	openExpenses, settledNonCallerExps := collectOpenExpenses(st, cycleNet)
	openRefunds, settledNonCallerRefunds := collectOpenRefunds(st, cycleNet)
	openAdjustments, openAdjByExp := collectOpenAdjustments(st, cycleNet)
	openSettlements, settledNonCallerSts := collectOpenSettlements(st, cycleNet)
	settledNonCallerStCount := countFilteredSettledNonCallerSts(st, settledNonCallerSts)
	for _, sn := range snaps.latestSnaps {
		st.tags.Record(parseTagsJSON(meta.expByID[sn.ExpenseID].TagsJson))
	}
	for _, sc := range settledNonCallerExps {
		st.tags.Record(parseTagsJSON(sc.exp.TagsJson))
	}

	ledgerView, chronoLimit, chronoCursor, err := parseLedgerViewAndChronologicalParams(in)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	isChronological := ledgerView == "chronological"

	settledCyclesLimit, settledItemsLimit, settledCursor, err := parseSettledPaginationParams(in)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}

	settled := settledLedgerResult{
		items:       []SettledItemDTO{},
		refunds:     []SettledRefundDTO{},
		settlements: []SettledSettlementDTO{},
		adjustments: []AdjustmentDTO{},
	}
	if in.IncludeSettled || isChronological {
		settled, openExpenses, openRefunds, openAdjustments, openSettlements, err = loadAndPaginateSettledLedger(
			ctx, q, st,
			openExpenses, openRefunds, openAdjustments, openSettlements,
			openAdjByExp, settledNonCallerExps, settledNonCallerRefunds, settledNonCallerSts,
			isChronological, chronoLimit, chronoCursor,
			settledCyclesLimit, settledItemsLimit, settledCursor,
		)
		if err != nil {
			return nil, err
		}
	}

	dueRecurring, err := loadDueRecurringDTOs(ctx, q, group.ID, members, filters, &st.tags, in.AsOf)
	if err != nil {
		return nil, err
	}

	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}
	return &getLedgerOutput{
		Body: LedgerResponse{
			GroupID:                 group.ID,
			Currency:                groupCurr,
			View:                    ledgerView,
			YourBalanceMinor:        balances[caller.ID],
			OpenCycleNetMinor:       cycleNet.Int64(),
			SimplifyDebts:           group.SimplifyDebts == 1,
			Balances:                balDTOs,
			SimplifiedTransfers:     transferDTOs,
			LatestCheckpoint:        snaps.latestCP,
			DueRecurring:            dueRecurring,
			OpenExpenses:            openExpenses,
			OpenRefunds:             openRefunds,
			OpenAdjustments:         openAdjustments,
			OpenSettlements:         openSettlements,
			Checkpoints:             snaps.checkpoints,
			SettledCount:            len(snaps.latestSnaps) + len(snaps.latestRefundSnaps) + len(settledNonCallerExps) + len(settledNonCallerRefunds) + settledNonCallerStCount,
			SettledHasMore:          settled.hasMore,
			SettledNextCursor:       settled.nextCursor,
			SettledCycles:           settled.cycles,
			ChronologicalTotalCount: settled.chronoTotalCount,
			ChronologicalHasMore:    settled.chronoHasMore,
			ChronologicalNextCursor: settled.chronoNextCursor,
			SettledItems:            settled.items,
			SettledRefunds:          settled.refunds,
			SettledSettlements:      settled.settlements,
			SettledAdjustments:      settled.adjustments,
			AvailableTags:           st.tags.Tags(),
			HasUntagged:             st.tags.HasUntagged(),
		},
	}, nil
}

func loadLedgerSnapshots(ctx context.Context, q *sqlc.Queries, groupID, callerID string, dd groupDomainData, members groupMembersData) (ledgerSnapshotState, error) {
	cpRows, err := q.ListUserCheckpoints(ctx, sqlc.ListUserCheckpointsParams{
		GroupID: groupID,
		UserID:  callerID,
	})
	if err != nil {
		log.Printf("ledger load checkpoints failed: %v", err)
		return ledgerSnapshotState{}, huma.Error500InternalServerError("failed to load checkpoints")
	}
	allGroupCPs, err := q.ListGroupCheckpoints(ctx, groupID)
	if err != nil {
		log.Printf("ledger load group checkpoints failed: %v", err)
		return ledgerSnapshotState{}, huma.Error500InternalServerError("failed to load group checkpoints")
	}
	cpByID := make(map[string]sqlc.UserCheckpoint, len(allGroupCPs))
	for _, cp := range allGroupCPs {
		cpByID[cp.ID] = cp
	}

	stByID := make(map[string]SettlementDTO, len(dd.stRows))
	for _, st := range dd.stRows {
		stByID[st.ID] = settlementToDTO(st, members.Names, callerID)
	}

	checkpoints := make([]UserCheckpointDTO, 0, len(cpRows))
	var latestCP *UserCheckpointDTO
	for i, cp := range cpRows {
		dto := checkpointToDTO(cp)
		if stDTO, ok := stByID[cp.SettlementID]; ok && (stDTO.FromUserID == callerID || stDTO.ToUserID == callerID) {
			stCopy := stDTO
			dto.Settlement = &stCopy
		}
		checkpoints = append(checkpoints, dto)
		if i == 0 {
			cpCopy := dto
			latestCP = &cpCopy
		}
	}

	allGroupExpSnaps, err := q.ListGroupExpenseSnapshots(ctx, groupID)
	if err != nil {
		log.Printf("ledger load group expense snapshots failed: %v", err)
		return ledgerSnapshotState{}, huma.Error500InternalServerError("failed to load expense snapshots")
	}
	latestExpSnapByExpUser := make(map[string]map[string]sqlc.ExpenseUserSnapshot)
	callerLatestExpSnap := make(map[string]sqlc.ExpenseUserSnapshot)
	for _, sn := range allGroupExpSnaps {
		byUser := latestExpSnapByExpUser[sn.ExpenseID]
		if byUser == nil {
			byUser = make(map[string]sqlc.ExpenseUserSnapshot)
			latestExpSnapByExpUser[sn.ExpenseID] = byUser
		}
		// Rows are ordered by uc.seq ASC, created_at ASC, rowid ASC so later rows overwrite earlier ones.
		byUser[sn.UserID] = sn
		if sn.UserID == callerID {
			callerLatestExpSnap[sn.ExpenseID] = sn
		}
	}
	latestSnaps := make([]sqlc.ExpenseUserSnapshot, 0, len(callerLatestExpSnap))
	hasSnapshot := make(map[string]struct{}, len(callerLatestExpSnap))
	for expID, sn := range callerLatestExpSnap {
		hasSnapshot[expID] = struct{}{}
		latestSnaps = append(latestSnaps, sn)
	}
	slices.SortFunc(latestSnaps, func(a, b sqlc.ExpenseUserSnapshot) int {
		if a.ExpenseDate != b.ExpenseDate {
			return strings.Compare(b.ExpenseDate, a.ExpenseDate)
		}
		if a.CreatedAt != b.CreatedAt {
			return strings.Compare(b.CreatedAt, a.CreatedAt)
		}
		return strings.Compare(b.ID, a.ID)
	})

	allGroupRefundSnaps, err := q.ListGroupRefundSnapshots(ctx, groupID)
	if err != nil {
		log.Printf("ledger load group refund snapshots failed: %v", err)
		return ledgerSnapshotState{}, huma.Error500InternalServerError("failed to load refund snapshots")
	}
	latestRefundSnapByRefundUser := make(map[string]map[string]sqlc.RefundUserSnapshot)
	callerLatestRefundSnap := make(map[string]sqlc.RefundUserSnapshot)
	settledRefundIDs := make(map[string]bool)
	for _, rs := range allGroupRefundSnaps {
		settledRefundIDs[rs.RefundID] = true
		byUser := latestRefundSnapByRefundUser[rs.RefundID]
		if byUser == nil {
			byUser = make(map[string]sqlc.RefundUserSnapshot)
			latestRefundSnapByRefundUser[rs.RefundID] = byUser
		}
		byUser[rs.UserID] = rs
		if rs.UserID == callerID {
			callerLatestRefundSnap[rs.RefundID] = rs
		}
	}
	latestRefundSnaps := make([]sqlc.RefundUserSnapshot, 0, len(callerLatestRefundSnap))
	hasRefundSnapshot := make(map[string]struct{}, len(callerLatestRefundSnap))
	for refundID, rs := range callerLatestRefundSnap {
		hasRefundSnapshot[refundID] = struct{}{}
		latestRefundSnaps = append(latestRefundSnaps, rs)
	}
	slices.SortFunc(latestRefundSnaps, func(a, b sqlc.RefundUserSnapshot) int {
		if a.RefundDate != b.RefundDate {
			return strings.Compare(b.RefundDate, a.RefundDate)
		}
		if a.CreatedAt != b.CreatedAt {
			return strings.Compare(b.CreatedAt, a.CreatedAt)
		}
		return strings.Compare(b.ID, a.ID)
	})

	return ledgerSnapshotState{
		checkpoints:                  checkpoints,
		latestCP:                     latestCP,
		cpByID:                       cpByID,
		stByID:                       stByID,
		latestExpSnapByExpUser:       latestExpSnapByExpUser,
		latestSnaps:                  latestSnaps,
		hasSnapshot:                  hasSnapshot,
		latestRefundSnapByRefundUser: latestRefundSnapByRefundUser,
		latestRefundSnaps:            latestRefundSnaps,
		hasRefundSnapshot:            hasRefundSnapshot,
		settledRefundIDs:             settledRefundIDs,
	}, nil
}

func loadLedgerMetadata(ctx context.Context, q *sqlc.Queries, group sqlc.Group, callerID string, dd groupDomainData, cpByID map[string]sqlc.UserCheckpoint, in *getLedgerInput) (ledgerMetadataState, ledgerFilterParams, error) {
	openAdjRows, err := q.ListOpenAdjustmentsForUser(ctx, sqlc.ListOpenAdjustmentsForUserParams{
		GroupID:        group.ID,
		AffectedUserID: callerID,
	})
	if err != nil {
		log.Printf("ledger load open adjustments failed: %v", err)
		return ledgerMetadataState{}, ledgerFilterParams{}, huma.Error500InternalServerError("failed to load open adjustments")
	}
	allGroupAdjs, err := q.ListGroupAdjustments(ctx, group.ID)
	if err != nil {
		log.Printf("ledger load group adjustments failed: %v", err)
		return ledgerMetadataState{}, ledgerFilterParams{}, huma.Error500InternalServerError("failed to load group adjustments")
	}
	openAdjExpSet := make(map[string]bool)
	for _, adj := range allGroupAdjs {
		if !adj.SettledCheckpointID.Valid {
			openAdjExpSet[adj.ExpenseID] = true
		}
	}

	allGroupSUCs, err := q.ListGroupSettlementUserCheckpoints(ctx, group.ID)
	if err != nil {
		log.Printf("ledger load settlement checkpoints failed: %v", err)
		return ledgerMetadataState{}, ledgerFilterParams{}, huma.Error500InternalServerError("failed to load settlement checkpoints")
	}
	settledCPByStUser := make(map[string]map[string]sqlc.UserCheckpoint)
	for _, suc := range allGroupSUCs {
		byUser := settledCPByStUser[suc.SettlementID]
		if byUser == nil {
			byUser = make(map[string]sqlc.UserCheckpoint)
			settledCPByStUser[suc.SettlementID] = byUser
		}
		byUser[suc.UserID] = cpByID[suc.UserCheckpointID]
	}

	commentCountsRows, err := q.ListGroupCommentCounts(ctx, group.ID)
	if err != nil {
		log.Printf("ledger load comment counts failed: %v", err)
		return ledgerMetadataState{}, ledgerFilterParams{}, huma.Error500InternalServerError("failed to load comment counts")
	}
	commentCounts := make(map[string]int64, len(commentCountsRows))
	for _, row := range commentCountsRows {
		commentCounts[row.ExpenseID] = row.CommentCount
	}

	filters, err := parseLedgerFilterParams(in)
	if err != nil {
		return ledgerMetadataState{}, ledgerFilterParams{}, err
	}
	var commentsByExp map[string][]string
	if filters.qLower != "" {
		allComments, err := q.ListGroupComments(ctx, group.ID)
		if err != nil {
			log.Printf("ledger load comments for search failed: %v", err)
			return ledgerMetadataState{}, ledgerFilterParams{}, huma.Error500InternalServerError("failed to search comments")
		}
		commentsByExp = make(map[string][]string)
		for _, c := range allComments {
			commentsByExp[c.ExpenseID] = append(commentsByExp[c.ExpenseID], c.Body)
		}
	}

	reactionRows, err := q.ListGroupReactions(ctx, group.ID)
	if err != nil {
		log.Printf("ledger load reactions failed: %v", err)
		return ledgerMetadataState{}, ledgerFilterParams{}, huma.Error500InternalServerError("failed to load reactions")
	}
	expReactions := make(map[string][]sqlc.Reaction)
	for _, r := range reactionRows {
		if r.EntityType == "expense" {
			expReactions[r.EntityID] = append(expReactions[r.EntityID], r)
		}
	}

	expByID := make(map[string]sqlc.Expense, len(dd.expRows))
	for _, exp := range dd.expRows {
		expByID[exp.ID] = exp
	}
	allItemRows, err := q.ListGroupExpenseItems(ctx, group.ID)
	if err != nil {
		log.Printf("ledger load expense items failed: %v", err)
		return ledgerMetadataState{}, ledgerFilterParams{}, huma.Error500InternalServerError("failed to load expense items")
	}
	itemsByExp := groupItemsByExpense(allItemRows)
	itemNamesByExp := make(map[string]map[string]string)
	for _, it := range allItemRows {
		m := itemNamesByExp[it.ExpenseID]
		if m == nil {
			m = make(map[string]string)
			itemNamesByExp[it.ExpenseID] = m
		}
		m[it.ID] = it.Name
	}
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
	refundByID := make(map[string]sqlc.Refund, len(dd.refundRows))
	for _, r := range dd.refundRows {
		refundByID[r.ID] = r
	}
	refundAttsByID, err := loadRefundReceiptAttachmentsByRefundID(ctx, q, group.ID, "")
	if err != nil {
		log.Printf("ledger load refund attachments failed: %v", err)
		return ledgerMetadataState{}, ledgerFilterParams{}, huma.Error500InternalServerError("failed to load refund attachments")
	}

	return ledgerMetadataState{
		openAdjRows:       openAdjRows,
		openAdjExpSet:     openAdjExpSet,
		settledCPByStUser: settledCPByStUser,
		commentCounts:     commentCounts,
		commentsByExp:     commentsByExp,
		expReactions:      expReactions,
		expByID:           expByID,
		itemsByExp:        itemsByExp,
		itemNamesByExp:    itemNamesByExp,
		canonicalCat:      canonicalCat,
		refundByID:        refundByID,
		refundAttsByID:    refundAttsByID,
	}, filters, nil
}

type settledLedgerResult struct {
	items            []SettledItemDTO
	refunds          []SettledRefundDTO
	settlements      []SettledSettlementDTO
	adjustments      []AdjustmentDTO
	hasMore          bool
	nextCursor       string
	cycles           []SettledCyclePageInfoDTO
	chronoTotalCount int
	chronoHasMore    bool
	chronoNextCursor string
}

func loadAndPaginateSettledLedger(
	ctx context.Context,
	q *sqlc.Queries,
	st *ledgerLoaderState,
	openExpenses []OpenExpenseSummaryDTO,
	openRefunds []RefundDTO,
	openAdjustments []AdjustmentDTO,
	openSettlements []SettlementDTO,
	openAdjByExp map[string]string,
	settledNonCallerExps []settledNonCallerExp,
	settledNonCallerRefunds []settledNonCallerRefund,
	settledNonCallerSts []settledNonCallerSt,
	isChronological bool,
	chronoLimit int,
	chronoCursor *chronologicalLedgerCursor,
	settledCyclesLimit int,
	settledItemsLimit int,
	settledCursor settledLedgerCursor,
) (settledLedgerResult, []OpenExpenseSummaryDTO, []RefundDTO, []AdjustmentDTO, []SettlementDTO, error) {
	settledSettlements, err := buildSettledSettlementDTOs(ctx, q, st, settledNonCallerSts)
	if err != nil {
		return settledLedgerResult{}, nil, nil, nil, nil, err
	}
	settledAdjustments, err := buildSettledAdjustmentDTOs(ctx, q, st)
	if err != nil {
		return settledLedgerResult{}, nil, nil, nil, nil, err
	}
	settledItems := buildSettledItemDTOs(st, openAdjByExp, settledNonCallerExps)
	settledRefunds := buildSettledRefundDTOs(st, settledNonCallerRefunds)

	res := settledLedgerResult{
		items:       settledItems,
		refunds:     settledRefunds,
		settlements: settledSettlements,
		adjustments: settledAdjustments,
	}
	if isChronological {
		cPage := paginateChronologicalLedger(
			openExpenses, openRefunds, openAdjustments, openSettlements,
			settledItems, settledRefunds, settledSettlements, settledAdjustments,
			chronoLimit, chronoCursor,
		)
		res.items = cPage.settledItems
		res.refunds = cPage.settledRefunds
		res.settlements = cPage.settledSettlements
		res.adjustments = cPage.settledAdjustments
		res.chronoTotalCount = cPage.totalCount
		res.chronoHasMore = cPage.hasMore
		res.chronoNextCursor = cPage.nextCursor
		return res, cPage.openExpenses, cPage.openRefunds, cPage.openAdjustments, cPage.openSettlements, nil
	}

	page := paginateSettledLedger(
		st.snaps.checkpoints,
		settledItems, settledRefunds, settledSettlements, settledAdjustments,
		settledCyclesLimit, settledItemsLimit, settledCursor,
	)
	res.items = page.items
	res.refunds = page.refunds
	res.settlements = page.settlements
	res.adjustments = page.adjustments
	res.hasMore = page.hasMore
	res.nextCursor = page.nextCursor
	res.cycles = page.cycles
	return res, openExpenses, openRefunds, openAdjustments, openSettlements, nil
}

func loadDueRecurringDTOs(ctx context.Context, q *sqlc.Queries, groupID string, members groupMembersData, filters ledgerFilterParams, tagCatalog *ledger.TagCatalog, rawAsOf string) ([]RecurringRuleDTO, error) {
	asOf, err := resolveAsOfDate(rawAsOf)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	dueRecurringRows, err := q.ListDueRecurringRules(ctx, sqlc.ListDueRecurringRulesParams{
		GroupID:     groupID,
		NextRunDate: asOf,
	})
	if err != nil {
		log.Printf("ledger load due recurring rules failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load due recurring bills")
	}
	dueCounts, err := loadRecurringInstanceCountsTx(ctx, q, groupID)
	if err != nil {
		log.Printf("ledger load recurring instance counts failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load recurring bill counts")
	}
	dueRecurring := make([]RecurringRuleDTO, 0, len(dueRecurringRows))
	for _, rr := range dueRecurringRows {
		tags := parseTagsJSON(rr.TagsJson)
		tagCatalog.Record(tags)
		if !filters.dateRange.Matches(rr.NextRunDate) {
			continue
		}
		if !ledger.MatchesSpendingCategoryFilterWithExcludes(rr.Category, filters.filterCategories, filters.excludeCategories) {
			continue
		}
		if !ledger.MatchesSpendingTagFiltersWithExcludes(tags, filters.filterTags, filters.filterUntagged, filters.excludeTags, filters.excludeUntagged) {
			continue
		}
		if filters.qLower != "" && !matchesQueryFilter(filters.qLower, rr.Payee, rr.Description) {
			continue
		}
		dto := recurringRuleToDTO(rr, members.Names, asOf)
		dto.InstanceCount = dueCounts[rr.ID]
		dueRecurring = append(dueRecurring, dto)
	}
	return dueRecurring, nil
}
