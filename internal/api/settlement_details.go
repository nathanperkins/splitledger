package api

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

// SettlementDetailExpenseDTO describes a settled expense snapshot inside a cycle.
type SettlementDetailExpenseDTO struct {
	SnapshotID        string                    `json:"snapshot_id"`
	ExpenseID         string                    `json:"expense_id"`
	Payee             string                    `json:"payee"`
	Description       string                    `json:"description"`
	Icon              string                    `json:"icon"`
	Category          string                    `json:"category"`
	CategoryBreakdown []ExpenseCategorySliceDTO `json:"category_breakdown,omitempty"`
	Tags              []string                  `json:"tags"`
	ExpenseDate       string                    `json:"expense_date"`
	TotalMinor        int64                     `json:"total_minor"`
	PaidByUserID      string                    `json:"paid_by_user_id"`
	PaidByName        string                    `json:"paid_by_name"`
	OwedMinor         int64                     `json:"owed_minor"`
	UserNetMinor      int64                     `json:"user_net_minor"`
	HasBeenEdited     bool                      `json:"has_been_edited"`
}

// SettlementDetailRefundDTO describes a settled refund snapshot inside a cycle.
type SettlementDetailRefundDTO struct {
	SnapshotID        string                    `json:"snapshot_id"`
	RefundID          string                    `json:"refund_id"`
	ExpenseID         string                    `json:"expense_id"`
	ParentDescription string                    `json:"parent_description"`
	Description       string                    `json:"description"`
	Category          string                    `json:"category"`
	CategoryBreakdown []ExpenseCategorySliceDTO `json:"category_breakdown,omitempty"`
	Tags              []string                  `json:"tags"`
	RefundDate        string                    `json:"refund_date"`
	AmountMinor       int64                     `json:"amount_minor"`
	ReceivedByUserID  string                    `json:"received_by_user_id"`
	ReceivedByName    string                    `json:"received_by_name"`
	CreditedMinor     int64                     `json:"credited_minor"`
	UserNetMinor      int64                     `json:"user_net_minor"`
	Status            string                    `json:"status"`
}

// SettlementDetailAdjustmentDTO describes a post-settlement adjustment closed in a cycle.
type SettlementDetailAdjustmentDTO struct {
	ID                      string   `json:"id"`
	ExpenseID               string   `json:"expense_id"`
	Description             string   `json:"description"`
	Icon                    string   `json:"icon"`
	Category                string   `json:"category"`
	Tags                    []string `json:"tags"`
	Kind                    string   `json:"kind" enum:"edit,reversal"`
	BaselineCheckpointLabel string   `json:"baseline_checkpoint_label"`
	BaselineSettledDate     string   `json:"baseline_settled_date"`
	BaselineTotalMinor      int64    `json:"baseline_total_minor"`
	BaselineUserNetMinor    int64    `json:"baseline_user_net_minor"`
	UpdatedTotalMinor       int64    `json:"updated_total_minor"`
	UpdatedUserNetMinor     int64    `json:"updated_user_net_minor"`
	DeltaMinor              int64    `json:"delta_minor"`
	Summary                 string   `json:"summary"`
}

// SettlementCycleSpendingDTO summarizes gross spend, confirmed refunds, net spend, and category/tag rollups for a settled cycle.
type SettlementCycleSpendingDTO struct {
	ActiveCategory        string                `json:"active_category,omitempty"`
	ActiveTag             string                `json:"active_tag,omitempty"`
	AvailableCategories   []string              `json:"available_categories"`
	AvailableTags         []string              `json:"available_tags"`
	GrossSpendMinor       int64                 `json:"gross_spend_minor"`
	ConfirmedRefundsMinor int64                 `json:"confirmed_refunds_minor"`
	NetSpendMinor         int64                 `json:"net_spend_minor"`
	PendingRefundsMinor   int64                 `json:"pending_refunds_minor"`
	ByCategory            []CategorySpendingDTO `json:"by_category"`
	ByTag                 []TagSpendingDTO      `json:"by_tag"`
}

// SettlementCheckpointDetailResponse describes a single user settlement cycle with timeline, payments, settled items, and spending graphs.
type SettlementCheckpointDetailResponse struct {
	ID                   string                          `json:"id"`
	GroupID              string                          `json:"group_id"`
	UserID               string                          `json:"user_id"`
	Seq                  int                             `json:"seq"`
	Label                string                          `json:"label"`
	SettledDate          string                          `json:"settled_date"`
	CreatedAt            string                          `json:"created_at"`
	PeriodStartDate      string                          `json:"period_start_date"`
	PeriodEndDate        string                          `json:"period_end_date"`
	PreviousCheckpointID string                          `json:"previous_checkpoint_id,omitempty"`
	NextCheckpointID     string                          `json:"next_checkpoint_id,omitempty"`
	NetSettledMinor      int64                           `json:"net_settled_minor" doc:"Signed net balance settled for the caller across expenses, refunds, and adjustments in this cycle"`
	TotalPaymentMinor    int64                           `json:"total_payment_minor" doc:"Unsigned gross transfer volume (sum of payment amount_minor) linked to this checkpoint"`
	Payments             []SettlementDTO                 `json:"payments"`
	Expenses             []SettlementDetailExpenseDTO    `json:"expenses"`
	Refunds              []SettlementDetailRefundDTO     `json:"refunds"`
	Adjustments          []SettlementDetailAdjustmentDTO `json:"adjustments"`
	Spending             SettlementCycleSpendingDTO      `json:"spending"`
}

type getSettlementCheckpointDetailInput struct {
	GroupID      string `path:"groupId" doc:"Group identifier"`
	CheckpointID string `path:"checkpointId" doc:"User settlement checkpoint identifier"`
	Category     string `query:"category" maxLength:"40" doc:"Optional exclusive category filter (case-insensitive exact match)"`
	Tag          string `query:"tag" maxLength:"64" doc:"Optional tag filter"`
}

type getSettlementCheckpointDetailOutput struct {
	Body SettlementCheckpointDetailResponse
}

type settlementDetailData struct {
	cp                sqlc.UserCheckpoint
	prevCPID          string
	nextCPID          string
	prevSettledDate   string
	cpByID            map[string]sqlc.UserCheckpoint
	members           groupMembersData
	paymentRows       []sqlc.Settlement
	adjRows           []sqlc.Adjustment
	expHasAdjustment  map[string]bool
	expByID           map[string]sqlc.Expense
	itemsByExp        map[string][]sqlc.ExpenseItem
	refundByID        map[string]sqlc.Refund
	snapRows          []sqlc.ExpenseUserSnapshot
	refundSnapRows    []sqlc.RefundUserSnapshot
	groupCatIndex     map[string]int
	groupCatCanonical map[string]string
}

func (d *settlementDetailData) canonicalCat(raw string) string {
	c := strings.TrimSpace(raw)
	if c == "" {
		c = ledger.DefaultFallbackCategory
	}
	if canon, ok := d.groupCatCanonical[strings.ToLower(c)]; ok {
		return canon
	}
	return c
}

type settlementSpendingAcc struct {
	filterCategory   string
	filterCategories []string
	filterTag        string
	availCatMap      map[string]string
	availTagSet      map[string]struct{}
	catAgg           map[string]*CategorySpendingDTO
	tagAgg           map[string]*TagSpendingDTO
	grossSpend       int64
	confirmedRefunds int64
}

func newSettlementSpendingAcc(rawCategory, rawTag string) *settlementSpendingAcc {
	filterTag := ""
	if strings.TrimSpace(rawTag) != "" {
		if nt := ledger.NormalizeTags([]string{rawTag}); len(nt) > 0 {
			filterTag = nt[0]
		}
	}
	filterCategory := strings.Join(strings.Fields(rawCategory), " ")
	return &settlementSpendingAcc{
		filterCategory:   filterCategory,
		filterCategories: ledger.NormalizeSpendingCategoryFilters(nil, filterCategory),
		filterTag:        filterTag,
		availCatMap:      make(map[string]string),
		availTagSet:      make(map[string]struct{}),
		catAgg:           make(map[string]*CategorySpendingDTO),
		tagAgg:           make(map[string]*TagSpendingDTO),
	}
}

func (a *settlementSpendingAcc) recordAvailable(cat string, tags []string) {
	low := strings.ToLower(cat)
	if _, exists := a.availCatMap[low]; !exists {
		a.availCatMap[low] = cat
	}
	for _, t := range tags {
		a.availTagSet[t] = struct{}{}
	}
}

func (a *settlementSpendingAcc) recordSlices(alloc map[string]int64, cat string, tags []string) {
	for sliceCat, sliceMinor := range alloc {
		if sliceMinor != 0 {
			a.recordAvailable(sliceCat, nil)
		}
	}
	a.recordAvailable(cat, tags)
}

func (a *settlementSpendingAcc) addAlloc(alloc map[string]int64, tags []string, totalMinor int64, isRefund bool) {
	if !ledger.MatchesAnySpendingCategorySlice(alloc, a.filterCategories) || !matchesTagFilter(tags, a.filterTag) {
		return
	}
	matchedMinor := totalMinor
	if len(a.filterCategories) > 0 {
		matchedMinor = ledger.MatchedSpendingCategorySliceAmount(alloc, a.filterCategories)
	}
	if isRefund {
		a.confirmedRefunds += matchedMinor
	} else {
		a.grossSpend += matchedMinor
	}
	for sliceCat, sliceMinor := range alloc {
		if sliceMinor == 0 || (a.filterCategory != "" && !matchesCategoryFilter(sliceCat, a.filterCategory)) {
			continue
		}
		key := strings.ToLower(sliceCat)
		entry, ok := a.catAgg[key]
		if !ok {
			entry = &CategorySpendingDTO{Category: sliceCat}
			a.catAgg[key] = entry
		}
		if isRefund {
			entry.ConfirmedRefundsMinor += sliceMinor
		} else {
			entry.GrossSpendMinor += sliceMinor
		}
	}
	for _, tag := range tags {
		entry, ok := a.tagAgg[tag]
		if !ok {
			entry = &TagSpendingDTO{Tag: tag}
			a.tagAgg[tag] = entry
		}
		if isRefund {
			entry.ConfirmedRefundsMinor += matchedMinor
		} else {
			entry.GrossSpendMinor += matchedMinor
		}
	}
}

func (a *settlementSpendingAcc) toDTO(groupCatIndex map[string]int, groupCatCanonical map[string]string) SettlementCycleSpendingDTO {
	availableCategories := make([]string, 0, len(a.availCatMap))
	for _, c := range a.availCatMap {
		availableCategories = append(availableCategories, c)
	}
	slices.SortFunc(availableCategories, func(x, y string) int {
		idxX, okX := groupCatIndex[strings.ToLower(x)]
		idxY, okY := groupCatIndex[strings.ToLower(y)]
		if okX && okY {
			return idxX - idxY
		}
		if okX {
			return -1
		}
		if okY {
			return 1
		}
		return strings.Compare(strings.ToLower(x), strings.ToLower(y))
	})

	availableTags := make([]string, 0, len(a.availTagSet))
	for tag := range a.availTagSet {
		availableTags = append(availableTags, tag)
	}
	slices.Sort(availableTags)

	byCategory := make([]CategorySpendingDTO, 0, len(a.catAgg))
	for _, entry := range a.catAgg {
		entry.NetSpendMinor = entry.GrossSpendMinor - entry.ConfirmedRefundsMinor
		byCategory = append(byCategory, *entry)
	}
	slices.SortFunc(byCategory, func(x, y CategorySpendingDTO) int {
		if x.NetSpendMinor != y.NetSpendMinor {
			if x.NetSpendMinor > y.NetSpendMinor {
				return -1
			}
			return 1
		}
		if x.GrossSpendMinor != y.GrossSpendMinor {
			if x.GrossSpendMinor > y.GrossSpendMinor {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(x.Category), strings.ToLower(y.Category))
	})

	byTag := make([]TagSpendingDTO, 0, len(a.tagAgg))
	for _, entry := range a.tagAgg {
		entry.NetSpendMinor = entry.GrossSpendMinor - entry.ConfirmedRefundsMinor
		byTag = append(byTag, *entry)
	}
	slices.SortFunc(byTag, func(x, y TagSpendingDTO) int {
		if x.NetSpendMinor != y.NetSpendMinor {
			if x.NetSpendMinor > y.NetSpendMinor {
				return -1
			}
			return 1
		}
		return strings.Compare(x.Tag, y.Tag)
	})

	activeCategory := ""
	if a.filterCategory != "" {
		lowFilter := strings.ToLower(a.filterCategory)
		if canon, ok := groupCatCanonical[lowFilter]; ok {
			activeCategory = canon
		} else if avail, ok := a.availCatMap[lowFilter]; ok {
			activeCategory = avail
		} else {
			activeCategory = a.filterCategory
		}
	}

	return SettlementCycleSpendingDTO{
		ActiveCategory:        activeCategory,
		ActiveTag:             a.filterTag,
		AvailableCategories:   availableCategories,
		AvailableTags:         availableTags,
		GrossSpendMinor:       a.grossSpend,
		ConfirmedRefundsMinor: a.confirmedRefunds,
		NetSpendMinor:         a.grossSpend - a.confirmedRefunds,
		PendingRefundsMinor:   0,
		ByCategory:            byCategory,
		ByTag:                 byTag,
	}
}

func loadSettlementDetailDataTx(ctx context.Context, q *sqlc.Queries, group sqlc.Group, callerID, checkpointID string) (*settlementDetailData, error) {
	cp, err := q.GetUserCheckpointInGroup(ctx, sqlc.GetUserCheckpointInGroupParams{ID: checkpointID, GroupID: group.ID})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, huma.Error404NotFound("settlement checkpoint not found")
		}
		return nil, err
	}
	if cp.UserID != callerID {
		return nil, huma.Error403Forbidden("you do not have access to this settlement checkpoint")
	}
	members, err := loadGroupMembersData(ctx, q, group.ID)
	if err != nil {
		return nil, err
	}
	userCPs, err := q.ListUserCheckpoints(ctx, sqlc.ListUserCheckpointsParams{GroupID: group.ID, UserID: callerID})
	if err != nil {
		return nil, err
	}
	d := &settlementDetailData{
		cp:                cp,
		cpByID:            make(map[string]sqlc.UserCheckpoint, len(userCPs)),
		members:           members,
		expHasAdjustment:  make(map[string]bool),
		groupCatIndex:     make(map[string]int),
		groupCatCanonical: make(map[string]string),
	}
	for _, other := range userCPs {
		d.cpByID[other.ID] = other
		switch other.Seq {
		case cp.Seq - 1:
			d.prevCPID, d.prevSettledDate = other.ID, other.SettledDate
		case cp.Seq + 1:
			d.nextCPID = other.ID
		}
	}
	if d.paymentRows, err = q.ListSettledSettlementsForCheckpoint(ctx, sqlc.ListSettledSettlementsForCheckpointParams{
		UserCheckpointID: cp.ID, GroupID: group.ID,
	}); err != nil {
		return nil, err
	}
	if d.adjRows, err = q.ListSettledAdjustmentsForCheckpoint(ctx, sqlc.ListSettledAdjustmentsForCheckpointParams{
		GroupID: group.ID, SettledCheckpointID: sql.NullString{String: cp.ID, Valid: true}, AffectedUserID: callerID,
	}); err != nil {
		return nil, err
	}
	allAdjs, err := q.ListGroupAdjustments(ctx, group.ID)
	if err != nil {
		return nil, err
	}
	for _, a := range allAdjs {
		if a.AffectedUserID == callerID {
			d.expHasAdjustment[a.ExpenseID] = true
		}
	}
	expRows, err := q.ListGroupExpenses(ctx, group.ID)
	if err != nil {
		return nil, err
	}
	d.expByID = make(map[string]sqlc.Expense, len(expRows))
	for _, e := range expRows {
		d.expByID[e.ID] = e
	}
	itemRows, err := q.ListGroupExpenseItems(ctx, group.ID)
	if err != nil {
		return nil, err
	}
	d.itemsByExp = groupItemsByExpense(itemRows)
	refundRows, err := q.ListGroupRefunds(ctx, group.ID)
	if err != nil {
		return nil, err
	}
	d.refundByID = make(map[string]sqlc.Refund, len(refundRows))
	for _, r := range refundRows {
		d.refundByID[r.ID] = r
	}
	if d.snapRows, err = q.ListSnapshotsForCheckpoint(ctx, cp.ID); err != nil {
		return nil, err
	}
	if d.refundSnapRows, err = q.ListRefundSnapshotsForCheckpoint(ctx, cp.ID); err != nil {
		return nil, err
	}
	for idx, c := range parseGroupCategoriesJSON(group.CategoriesJson) {
		low := strings.ToLower(c)
		d.groupCatIndex[low] = idx
		d.groupCatCanonical[low] = c
	}
	return d, nil
}

func buildSettlementDetailAdjustments(d *settlementDetailData) ([]SettlementDetailAdjustmentDTO, map[string]struct{}, int64) {
	// Track expenses re-anchored strictly to close an adjustment in this checkpoint
	// so we do not double-count their full snapshot total alongside the adjustment delta.
	settledAdjExpIDs := make(map[string]struct{}, len(d.adjRows))
	adjustments := make([]SettlementDetailAdjustmentDTO, 0, len(d.adjRows))
	var netMinor int64
	for _, adj := range d.adjRows {
		settledAdjExpIDs[adj.ExpenseID] = struct{}{}
		exp, ok := d.expByID[adj.ExpenseID]
		cat, desc, icon := ledger.DefaultFallbackCategory, "", ""
		var tags []string
		if ok {
			cat = d.canonicalCat(exp.Category)
			tags = parseTagsJSON(exp.TagsJson)
			desc = expenseDisplayTitle(exp.Payee, exp.Description)
			icon = exp.Icon
		}
		if tags == nil {
			tags = []string{}
		}
		baseCP := d.cpByID[adj.BaselineCheckpointID]
		adjustments = append(adjustments, SettlementDetailAdjustmentDTO{
			ID: adj.ID, ExpenseID: adj.ExpenseID, Description: desc, Icon: icon, Category: cat, Tags: tags,
			Kind: adj.Kind, BaselineCheckpointLabel: checkpointLabel(int(baseCP.Seq)), BaselineSettledDate: baseCP.SettledDate,
			BaselineTotalMinor: adj.BaselineTotalMinor, BaselineUserNetMinor: adj.BaselineUserNetMinor,
			UpdatedTotalMinor: adj.UpdatedTotalMinor, UpdatedUserNetMinor: adj.UpdatedUserNetMinor,
			DeltaMinor: adj.DeltaMinor, Summary: adj.Summary,
		})
		netMinor += adj.DeltaMinor
	}
	return adjustments, settledAdjExpIDs, netMinor
}

func buildSettlementDetailExpenses(d *settlementDetailData, settledAdjExpIDs map[string]struct{}, acc *settlementSpendingAcc) ([]SettlementDetailExpenseDTO, int64, string, string) {
	expenses := make([]SettlementDetailExpenseDTO, 0, len(d.snapRows))
	expCreatedAt := make(map[string]string, len(d.snapRows))
	var netMinor int64
	var periodStart, periodEnd string
	for _, sn := range d.snapRows {
		if _, isReanchored := settledAdjExpIDs[sn.ExpenseID]; isReanchored {
			continue
		}
		exp, hasLive := d.expByID[sn.ExpenseID]
		payee, description, icon, expenseDate := resolveSettledExpenseMeta(sn, exp, hasLive)
		var snapCatRaw string
		if hasLive {
			snapCatRaw = strings.TrimSpace(exp.Category)
		}
		if snapCatRaw == "" {
			snapCatRaw = strings.TrimSpace(sn.Category)
		}
		cat := d.canonicalCat(snapCatRaw)
		var tags []string
		if hasLive {
			tags = parseTagsJSON(exp.TagsJson)
		}
		if tags == nil {
			tags = []string{}
		}
		expAlloc := map[string]int64{cat: sn.TotalMinor}
		if hasLive && len(d.itemsByExp[sn.ExpenseID]) > 0 {
			if exp.AmountMinor == sn.TotalMinor {
				expAlloc = allocateExpenseCategoriesWithLog(exp, d.itemsByExp[sn.ExpenseID], d.canonicalCat)
			} else if sn.TotalMinor > 0 {
				liveAlloc := allocateExpenseCategoriesWithLog(exp, d.itemsByExp[sn.ExpenseID], d.canonicalCat)
				if len(liveAlloc) > 1 {
					if scaled, allocErr := ledger.AllocateExactWeights(sn.TotalMinor, liveAlloc); allocErr == nil {
						expAlloc = scaled
					}
				}
			}
		}
		acc.recordSlices(expAlloc, cat, tags)

		hasBeenEdited := !hasLive || exp.DeletedAt.Valid || d.expHasAdjustment[sn.ExpenseID] ||
			exp.AmountMinor != sn.TotalMinor || exp.PaidByUserID != sn.PaidByUserID
		expCreatedAt[sn.ID] = firstNonEmpty(exp.CreatedAt, sn.CreatedAt)
		expenses = append(expenses, SettlementDetailExpenseDTO{
			SnapshotID: sn.ID, ExpenseID: sn.ExpenseID, Payee: payee, Description: description, Icon: icon,
			Category: cat, CategoryBreakdown: categorySlicesToDTO(expAlloc, cat), Tags: tags,
			ExpenseDate: expenseDate, TotalMinor: sn.TotalMinor, PaidByUserID: sn.PaidByUserID,
			PaidByName: d.members.Names[sn.PaidByUserID], OwedMinor: sn.OwedMinor,
			UserNetMinor: sn.UserNetMinor, HasBeenEdited: hasBeenEdited,
		})
		netMinor += sn.UserNetMinor
		if expenseDate != "" {
			if periodStart == "" || expenseDate < periodStart {
				periodStart = expenseDate
			}
			if periodEnd == "" || expenseDate > periodEnd {
				periodEnd = expenseDate
			}
		}
		acc.addAlloc(expAlloc, tags, sn.TotalMinor, false)
	}
	slices.SortFunc(expenses, func(a, b SettlementDetailExpenseDTO) int {
		return compareSettledOrderDesc(
			a.ExpenseDate, expCreatedAt[a.SnapshotID], a.SnapshotID,
			b.ExpenseDate, expCreatedAt[b.SnapshotID], b.SnapshotID,
		)
	})
	return expenses, netMinor, periodStart, periodEnd
}

func buildSettlementDetailRefunds(d *settlementDetailData, acc *settlementSpendingAcc) ([]SettlementDetailRefundDTO, int64) {
	refunds := make([]SettlementDetailRefundDTO, 0, len(d.refundSnapRows))
	refundCreatedAt := make(map[string]string, len(d.refundSnapRows))
	var netMinor int64
	for _, rs := range d.refundSnapRows {
		parent, hasParent := d.expByID[rs.ExpenseID]
		cat, parentDesc := ledger.DefaultFallbackCategory, ""
		var tags []string
		var parentItems []ledger.ExpenseItem
		var parentAmount, parentTax, parentTip int64
		if hasParent {
			cat = d.canonicalCat(parent.Category)
			tags = parseTagsJSON(parent.TagsJson)
			parentDesc = expenseDisplayTitle(parent.Payee, parent.Description)
			parentItems = expenseItemsSQLToDomain(d.itemsByExp[rs.ExpenseID])
			parentAmount, parentTax, parentTip = parent.AmountMinor, parent.TaxMinor, parent.TipMinor
		}
		if tags == nil {
			tags = []string{}
		}
		liveR, hasLiveRefund := d.refundByID[rs.RefundID]
		status := string(ledger.RefundConfirmed)
		var domR ledger.Refund
		if hasLiveRefund {
			if liveR.Status != "" {
				status = liveR.Status
			}
			domR = refundModelToDomain(liveR)
			domR.AmountMinor = rs.AmountMinor
		} else {
			domR = ledger.Refund{ID: rs.RefundID, ExpenseID: rs.ExpenseID, AmountMinor: rs.AmountMinor}
		}
		rAlloc := ledger.AllocateRefundCategories(cat, parentAmount, parentItems, parentTax, parentTip, domR, d.canonicalCat)
		description, refundDate := resolveSettledRefundMeta(rs, liveR, hasLiveRefund)
		acc.recordSlices(rAlloc, cat, tags)
		refundCreatedAt[rs.ID] = firstNonEmpty(liveR.CreatedAt, rs.CreatedAt)
		refunds = append(refunds, SettlementDetailRefundDTO{
			SnapshotID: rs.ID, RefundID: rs.RefundID, ExpenseID: rs.ExpenseID, ParentDescription: parentDesc,
			Description: description, Category: cat, CategoryBreakdown: categorySlicesToDTO(rAlloc, cat),
			Tags: tags, RefundDate: refundDate, AmountMinor: rs.AmountMinor,
			ReceivedByUserID: rs.ReceivedByUserID, ReceivedByName: d.members.Names[rs.ReceivedByUserID],
			CreditedMinor: rs.CreditedMinor, UserNetMinor: rs.UserNetMinor, Status: status,
		})
		netMinor += rs.UserNetMinor
		acc.addAlloc(rAlloc, tags, rs.AmountMinor, true)
	}
	slices.SortFunc(refunds, func(a, b SettlementDetailRefundDTO) int {
		return compareSettledOrderDesc(
			a.RefundDate, refundCreatedAt[a.SnapshotID], a.SnapshotID,
			b.RefundDate, refundCreatedAt[b.SnapshotID], b.SnapshotID,
		)
	})
	return refunds, netMinor
}

func (s *server) handleGetSettlementCheckpointDetail(ctx context.Context, in *getSettlementCheckpointDetailInput) (*getSettlementCheckpointDetailOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	acc := newSettlementSpendingAcc(in.Category, in.Tag)

	var resp SettlementCheckpointDetailResponse
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		d, err := loadSettlementDetailDataTx(ctx, q, group, caller.ID, in.CheckpointID)
		if err != nil {
			return err
		}
		payments := make([]SettlementDTO, 0, len(d.paymentRows))
		var totalPaymentMinor int64
		for _, st := range d.paymentRows {
			payments = append(payments, settlementToDTO(st, d.members.Names, caller.ID))
			totalPaymentMinor += st.AmountMinor
		}
		adjustments, settledAdjExpIDs, adjNet := buildSettlementDetailAdjustments(d)
		expenses, expNet, periodStart, periodEnd := buildSettlementDetailExpenses(d, settledAdjExpIDs, acc)
		refunds, refNet := buildSettlementDetailRefunds(d, acc)

		if periodStart == "" {
			periodStart = firstNonEmpty(d.prevSettledDate, d.cp.SettledDate)
		}
		if periodEnd == "" {
			periodEnd = d.cp.SettledDate
		}
		resp = SettlementCheckpointDetailResponse{
			ID: d.cp.ID, GroupID: d.cp.GroupID, UserID: d.cp.UserID,
			Seq: int(d.cp.Seq), Label: checkpointLabel(int(d.cp.Seq)),
			SettledDate: d.cp.SettledDate, CreatedAt: d.cp.CreatedAt,
			PeriodStartDate: periodStart, PeriodEndDate: periodEnd,
			PreviousCheckpointID: d.prevCPID, NextCheckpointID: d.nextCPID,
			NetSettledMinor: adjNet + expNet + refNet, TotalPaymentMinor: totalPaymentMinor,
			Payments: payments, Expenses: expenses, Refunds: refunds, Adjustments: adjustments,
			Spending: acc.toDTO(d.groupCatIndex, d.groupCatCanonical),
		}
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "get settlement checkpoint detail failed", "failed to load settlement details")
	}
	return &getSettlementCheckpointDetailOutput{Body: resp}, nil
}

// compareSettledOrderDesc orders settled items newest-first by resolved live date,
// breaking ties by created_at DESC then snapshot id DESC (matching sortSettledTimelineEntries).
func compareSettledOrderDesc(dateA, createdA, idA, dateB, createdB, idB string) int {
	if dateA != dateB {
		return strings.Compare(dateB, dateA)
	}
	if createdA != createdB {
		return strings.Compare(createdB, createdA)
	}
	return strings.Compare(idB, idA)
}
