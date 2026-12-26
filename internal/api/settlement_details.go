package api

import (
	"context"
	"database/sql"
	"errors"
	"log"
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

func (s *server) handleGetSettlementCheckpointDetail(ctx context.Context, in *getSettlementCheckpointDetailInput) (*getSettlementCheckpointDetailOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	filterCategory := strings.Join(strings.Fields(in.Category), " ")
	filterTag := ""
	if strings.TrimSpace(in.Tag) != "" {
		nt := ledger.NormalizeTags([]string{in.Tag})
		if len(nt) > 0 {
			filterTag = nt[0]
		}
	}

	var resp SettlementCheckpointDetailResponse
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}

		cp, err := q.GetUserCheckpointInGroup(ctx, sqlc.GetUserCheckpointInGroupParams{
			ID:      in.CheckpointID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("settlement checkpoint not found")
			}
			return err
		}
		if cp.UserID != caller.ID {
			return huma.Error403Forbidden("you do not have access to this settlement checkpoint")
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}

		userCPs, err := q.ListUserCheckpoints(ctx, sqlc.ListUserCheckpointsParams{
			GroupID: group.ID,
			UserID:  caller.ID,
		})
		if err != nil {
			return err
		}
		var prevCPID, nextCPID, prevSettledDate string
		cpByID := make(map[string]sqlc.UserCheckpoint, len(userCPs))
		for _, other := range userCPs {
			cpByID[other.ID] = other
			if other.Seq == cp.Seq-1 {
				prevCPID = other.ID
				prevSettledDate = other.SettledDate
			} else if other.Seq == cp.Seq+1 {
				nextCPID = other.ID
			}
		}

		paymentRows, err := q.ListSettledSettlementsForCheckpoint(ctx, sqlc.ListSettledSettlementsForCheckpointParams{
			UserCheckpointID: cp.ID,
			GroupID:          group.ID,
		})
		if err != nil {
			return err
		}
		payments := make([]SettlementDTO, 0, len(paymentRows))
		var totalPaymentMinor int64
		for _, st := range paymentRows {
			payments = append(payments, settlementToDTO(st, members.Names, caller.ID))
			totalPaymentMinor += st.AmountMinor
		}

		adjRows, err := q.ListSettledAdjustmentsForCheckpoint(ctx, sqlc.ListSettledAdjustmentsForCheckpointParams{
			GroupID:             group.ID,
			SettledCheckpointID: sql.NullString{String: cp.ID, Valid: true},
			AffectedUserID:      caller.ID,
		})
		if err != nil {
			return err
		}

		allAdjs, err := q.ListGroupAdjustments(ctx, group.ID)
		if err != nil {
			return err
		}
		expHasAdjustment := make(map[string]bool, len(allAdjs))
		for _, a := range allAdjs {
			if a.AffectedUserID == caller.ID {
				expHasAdjustment[a.ExpenseID] = true
			}
		}

		expRows, err := q.ListGroupExpenses(ctx, group.ID)
		if err != nil {
			return err
		}
		expByID := make(map[string]sqlc.Expense, len(expRows))
		for _, e := range expRows {
			expByID[e.ID] = e
		}
		itemRows, err := q.ListGroupExpenseItems(ctx, group.ID)
		if err != nil {
			return err
		}
		itemsByExp := groupItemsByExpense(itemRows)

		refundRows, err := q.ListGroupRefunds(ctx, group.ID)
		if err != nil {
			return err
		}
		refundByID := make(map[string]sqlc.Refund, len(refundRows))
		for _, r := range refundRows {
			refundByID[r.ID] = r
		}

		snapRows, err := q.ListSnapshotsForCheckpoint(ctx, cp.ID)
		if err != nil {
			return err
		}
		refundSnapRows, err := q.ListRefundSnapshotsForCheckpoint(ctx, cp.ID)
		if err != nil {
			return err
		}

		groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
		groupCatIndex := make(map[string]int, len(groupCats))
		groupCatCanonical := make(map[string]string, len(groupCats))
		for idx, c := range groupCats {
			low := strings.ToLower(c)
			groupCatIndex[low] = idx
			groupCatCanonical[low] = c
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

		// Track expenses re-anchored strictly to close an adjustment in this checkpoint
		// so we do not double-count their full snapshot total alongside the adjustment delta.
		settledAdjExpIDs := make(map[string]struct{}, len(adjRows))
		adjustments := make([]SettlementDetailAdjustmentDTO, 0, len(adjRows))
		var netSettledMinor int64

		availCatMap := make(map[string]string)
		availTagSet := make(map[string]struct{})
		recordAvailable := func(cat string, tags []string) {
			low := strings.ToLower(cat)
			if _, exists := availCatMap[low]; !exists {
				availCatMap[low] = cat
			}
			for _, t := range tags {
				availTagSet[t] = struct{}{}
			}
		}

		for _, adj := range adjRows {
			settledAdjExpIDs[adj.ExpenseID] = struct{}{}
			exp, ok := expByID[adj.ExpenseID]
			cat := ledger.DefaultFallbackCategory
			var tags []string
			desc := ""
			icon := ""
			if ok {
				cat = canonicalCat(exp.Category)
				tags = parseTagsJSON(exp.TagsJson)
				desc = expenseDisplayTitle(exp.Payee, exp.Description)
				icon = exp.Icon
			}
			if tags == nil {
				tags = []string{}
			}

			baseCP := cpByID[adj.BaselineCheckpointID]
			adjustments = append(adjustments, SettlementDetailAdjustmentDTO{
				ID:                      adj.ID,
				ExpenseID:               adj.ExpenseID,
				Description:             desc,
				Icon:                    icon,
				Category:                cat,
				Tags:                    tags,
				Kind:                    adj.Kind,
				BaselineCheckpointLabel: checkpointLabel(int(baseCP.Seq)),
				BaselineSettledDate:     baseCP.SettledDate,
				BaselineTotalMinor:      adj.BaselineTotalMinor,
				BaselineUserNetMinor:    adj.BaselineUserNetMinor,
				UpdatedTotalMinor:       adj.UpdatedTotalMinor,
				UpdatedUserNetMinor:     adj.UpdatedUserNetMinor,
				DeltaMinor:              adj.DeltaMinor,
				Summary:                 adj.Summary,
			})
			netSettledMinor += adj.DeltaMinor
		}

		catAgg := make(map[string]*CategorySpendingDTO)
		tagAgg := make(map[string]*TagSpendingDTO)
		ensureCat := func(cat string) *CategorySpendingDTO {
			key := strings.ToLower(cat)
			entry, ok := catAgg[key]
			if !ok {
				entry = &CategorySpendingDTO{Category: cat}
				catAgg[key] = entry
			}
			return entry
		}
		ensureTag := func(tag string) *TagSpendingDTO {
			entry, ok := tagAgg[tag]
			if !ok {
				entry = &TagSpendingDTO{Tag: tag}
				tagAgg[tag] = entry
			}
			return entry
		}

		expenses := make([]SettlementDetailExpenseDTO, 0, len(snapRows))
		expCreatedAt := make(map[string]string, len(snapRows))
		var periodStart, periodEnd string
		var grossSpend, confirmedRefunds int64

		for _, sn := range snapRows {
			if _, isReanchored := settledAdjExpIDs[sn.ExpenseID]; isReanchored {
				continue
			}
			exp, hasLive := expByID[sn.ExpenseID]
			payee, description, icon, expenseDate := resolveSettledExpenseMeta(sn, exp, hasLive)
			var snapCatRaw string
			if hasLive {
				snapCatRaw = strings.TrimSpace(exp.Category)
			}
			if snapCatRaw == "" {
				snapCatRaw = strings.TrimSpace(sn.Category)
			}
			cat := canonicalCat(snapCatRaw)
			var tags []string
			if hasLive {
				tags = parseTagsJSON(exp.TagsJson)
			}
			if tags == nil {
				tags = []string{}
			}
			expAlloc := map[string]int64{cat: sn.TotalMinor}
			if hasLive && len(itemsByExp[sn.ExpenseID]) > 0 {
				if exp.AmountMinor == sn.TotalMinor {
					expAlloc = allocateExpenseCategoriesWithLog(exp, itemsByExp[sn.ExpenseID], canonicalCat)
				} else if sn.TotalMinor > 0 {
					liveAlloc := allocateExpenseCategoriesWithLog(exp, itemsByExp[sn.ExpenseID], canonicalCat)
					if len(liveAlloc) > 1 {
						if scaled, allocErr := ledger.AllocateExactWeights(sn.TotalMinor, liveAlloc); allocErr == nil {
							expAlloc = scaled
						}
					}
				}
			}
			for sliceCat, sliceMinor := range expAlloc {
				if sliceMinor != 0 {
					recordAvailable(sliceCat, nil)
				}
			}
			recordAvailable(cat, tags)

			hasBeenEdited := false
			if !hasLive || exp.DeletedAt.Valid {
				hasBeenEdited = true
			} else if expHasAdjustment[sn.ExpenseID] ||
				exp.AmountMinor != sn.TotalMinor ||
				exp.PaidByUserID != sn.PaidByUserID {
				hasBeenEdited = true
			}

			expCreatedAt[sn.ID] = firstNonEmpty(exp.CreatedAt, sn.CreatedAt)
			expenses = append(expenses, SettlementDetailExpenseDTO{
				SnapshotID:        sn.ID,
				ExpenseID:         sn.ExpenseID,
				Payee:             payee,
				Description:       description,
				Icon:              icon,
				Category:          cat,
				CategoryBreakdown: categorySlicesToDTO(expAlloc, cat),
				Tags:              tags,
				ExpenseDate:       expenseDate,
				TotalMinor:        sn.TotalMinor,
				PaidByUserID:      sn.PaidByUserID,
				PaidByName:        members.Names[sn.PaidByUserID],
				OwedMinor:         sn.OwedMinor,
				UserNetMinor:      sn.UserNetMinor,
				HasBeenEdited:     hasBeenEdited,
			})
			netSettledMinor += sn.UserNetMinor

			if expenseDate != "" {
				if periodStart == "" || expenseDate < periodStart {
					periodStart = expenseDate
				}
				if periodEnd == "" || expenseDate > periodEnd {
					periodEnd = expenseDate
				}
			}

			if matchesAnyCategorySlice(expAlloc, filterCategory) && matchesTagFilter(tags, filterTag) {
				matchedMinor := sn.TotalMinor
				if filterCategory != "" {
					matchedMinor = matchedCategorySliceAmount(expAlloc, filterCategory)
				}
				grossSpend += matchedMinor
				for sliceCat, sliceMinor := range expAlloc {
					if sliceMinor == 0 {
						continue
					}
					if filterCategory != "" && !matchesCategoryFilter(sliceCat, filterCategory) {
						continue
					}
					ensureCat(sliceCat).GrossSpendMinor += sliceMinor
				}
				for _, tag := range tags {
					ensureTag(tag).GrossSpendMinor += matchedMinor
				}
			}
		}
		slices.SortFunc(expenses, func(a, b SettlementDetailExpenseDTO) int {
			return compareSettledOrderDesc(
				a.ExpenseDate, expCreatedAt[a.SnapshotID], a.SnapshotID,
				b.ExpenseDate, expCreatedAt[b.SnapshotID], b.SnapshotID,
			)
		})

		refunds := make([]SettlementDetailRefundDTO, 0, len(refundSnapRows))
		refundCreatedAt := make(map[string]string, len(refundSnapRows))
		for _, rs := range refundSnapRows {
			parent, hasParent := expByID[rs.ExpenseID]
			cat := ledger.DefaultFallbackCategory
			var tags []string
			parentDesc := ""
			var parentItems []ledger.ExpenseItem
			var parentAmount, parentTax, parentTip int64
			if hasParent {
				cat = canonicalCat(parent.Category)
				tags = parseTagsJSON(parent.TagsJson)
				parentDesc = expenseDisplayTitle(parent.Payee, parent.Description)
				parentItems = expenseItemsSQLToDomain(itemsByExp[rs.ExpenseID])
				parentAmount = parent.AmountMinor
				parentTax = parent.TaxMinor
				parentTip = parent.TipMinor
			}
			if tags == nil {
				tags = []string{}
			}
			liveR, hasLiveRefund := refundByID[rs.RefundID]
			status := string(ledger.RefundConfirmed)
			var domR ledger.Refund
			if hasLiveRefund {
				if liveR.Status != "" {
					status = liveR.Status
				}
				domR = refundModelToDomain(liveR)
				domR.AmountMinor = rs.AmountMinor
			} else {
				domR = ledger.Refund{
					ID:          rs.RefundID,
					ExpenseID:   rs.ExpenseID,
					AmountMinor: rs.AmountMinor,
				}
			}
			rAlloc := ledger.AllocateRefundCategories(cat, parentAmount, parentItems, parentTax, parentTip, domR, canonicalCat)
			description, refundDate := resolveSettledRefundMeta(rs, liveR, hasLiveRefund)
			for sliceCat, sliceMinor := range rAlloc {
				if sliceMinor != 0 {
					recordAvailable(sliceCat, nil)
				}
			}
			recordAvailable(cat, tags)

			refundCreatedAt[rs.ID] = firstNonEmpty(liveR.CreatedAt, rs.CreatedAt)
			refunds = append(refunds, SettlementDetailRefundDTO{
				SnapshotID:        rs.ID,
				RefundID:          rs.RefundID,
				ExpenseID:         rs.ExpenseID,
				ParentDescription: parentDesc,
				Description:       description,
				Category:          cat,
				CategoryBreakdown: categorySlicesToDTO(rAlloc, cat),
				Tags:              tags,
				RefundDate:        refundDate,
				AmountMinor:       rs.AmountMinor,
				ReceivedByUserID:  rs.ReceivedByUserID,
				ReceivedByName:    members.Names[rs.ReceivedByUserID],
				CreditedMinor:     rs.CreditedMinor,
				UserNetMinor:      rs.UserNetMinor,
				Status:            status,
			})
			netSettledMinor += rs.UserNetMinor

			if matchesAnyCategorySlice(rAlloc, filterCategory) && matchesTagFilter(tags, filterTag) {
				matchedMinor := rs.AmountMinor
				if filterCategory != "" {
					matchedMinor = matchedCategorySliceAmount(rAlloc, filterCategory)
				}
				confirmedRefunds += matchedMinor
				for sliceCat, sliceMinor := range rAlloc {
					if sliceMinor == 0 {
						continue
					}
					if filterCategory != "" && !matchesCategoryFilter(sliceCat, filterCategory) {
						continue
					}
					ensureCat(sliceCat).ConfirmedRefundsMinor += sliceMinor
				}
				for _, tag := range tags {
					ensureTag(tag).ConfirmedRefundsMinor += matchedMinor
				}
			}
		}
		slices.SortFunc(refunds, func(a, b SettlementDetailRefundDTO) int {
			return compareSettledOrderDesc(
				a.RefundDate, refundCreatedAt[a.SnapshotID], a.SnapshotID,
				b.RefundDate, refundCreatedAt[b.SnapshotID], b.SnapshotID,
			)
		})

		if periodStart == "" {
			if prevSettledDate != "" {
				periodStart = prevSettledDate
			} else {
				periodStart = cp.SettledDate
			}
		}
		if periodEnd == "" {
			periodEnd = cp.SettledDate
		}

		availableCategories := make([]string, 0, len(availCatMap))
		for _, c := range availCatMap {
			availableCategories = append(availableCategories, c)
		}
		slices.SortFunc(availableCategories, func(a, b string) int {
			idxA, okA := groupCatIndex[strings.ToLower(a)]
			idxB, okB := groupCatIndex[strings.ToLower(b)]
			if okA && okB {
				return idxA - idxB
			}
			if okA {
				return -1
			}
			if okB {
				return 1
			}
			return strings.Compare(strings.ToLower(a), strings.ToLower(b))
		})

		availableTags := make([]string, 0, len(availTagSet))
		for tag := range availTagSet {
			availableTags = append(availableTags, tag)
		}
		slices.Sort(availableTags)

		byCategory := make([]CategorySpendingDTO, 0, len(catAgg))
		for _, entry := range catAgg {
			entry.NetSpendMinor = entry.GrossSpendMinor - entry.ConfirmedRefundsMinor
			byCategory = append(byCategory, *entry)
		}
		slices.SortFunc(byCategory, func(a, b CategorySpendingDTO) int {
			if a.NetSpendMinor != b.NetSpendMinor {
				if a.NetSpendMinor > b.NetSpendMinor {
					return -1
				}
				return 1
			}
			if a.GrossSpendMinor != b.GrossSpendMinor {
				if a.GrossSpendMinor > b.GrossSpendMinor {
					return -1
				}
				return 1
			}
			return strings.Compare(strings.ToLower(a.Category), strings.ToLower(b.Category))
		})

		byTag := make([]TagSpendingDTO, 0, len(tagAgg))
		for _, entry := range tagAgg {
			entry.NetSpendMinor = entry.GrossSpendMinor - entry.ConfirmedRefundsMinor
			byTag = append(byTag, *entry)
		}
		slices.SortFunc(byTag, func(a, b TagSpendingDTO) int {
			if a.NetSpendMinor != b.NetSpendMinor {
				if a.NetSpendMinor > b.NetSpendMinor {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Tag, b.Tag)
		})

		activeCategory := ""
		if filterCategory != "" {
			lowFilter := strings.ToLower(filterCategory)
			if canon, ok := groupCatCanonical[lowFilter]; ok {
				activeCategory = canon
			} else if avail, ok := availCatMap[lowFilter]; ok {
				activeCategory = avail
			} else {
				activeCategory = filterCategory
			}
		}

		resp = SettlementCheckpointDetailResponse{
			ID:                   cp.ID,
			GroupID:              cp.GroupID,
			UserID:               cp.UserID,
			Seq:                  int(cp.Seq),
			Label:                checkpointLabel(int(cp.Seq)),
			SettledDate:          cp.SettledDate,
			CreatedAt:            cp.CreatedAt,
			PeriodStartDate:      periodStart,
			PeriodEndDate:        periodEnd,
			PreviousCheckpointID: prevCPID,
			NextCheckpointID:     nextCPID,
			NetSettledMinor:      netSettledMinor,
			TotalPaymentMinor:    totalPaymentMinor,
			Payments:             payments,
			Expenses:             expenses,
			Refunds:              refunds,
			Adjustments:          adjustments,
			Spending: SettlementCycleSpendingDTO{
				ActiveCategory:        activeCategory,
				ActiveTag:             filterTag,
				AvailableCategories:   availableCategories,
				AvailableTags:         availableTags,
				GrossSpendMinor:       grossSpend,
				ConfirmedRefundsMinor: confirmedRefunds,
				NetSpendMinor:         grossSpend - confirmedRefunds,
				PendingRefundsMinor:   0,
				ByCategory:            byCategory,
				ByTag:                 byTag,
			},
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("get settlement checkpoint detail failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load settlement details")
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
