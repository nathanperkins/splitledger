package api

import (
	"context"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

// SpendingTagOverviewDTO summarizes all-time spending totals, counts, and date span for a single tag
// (or the untagged bucket).
type SpendingTagOverviewDTO struct {
	Tag                   string `json:"tag"`
	Untagged              bool   `json:"untagged,omitempty" doc:"True for the aggregate bucket of expenses and refunds with no tags"`
	GrossSpendMinor       int64  `json:"gross_spend_minor"`
	ConfirmedRefundsMinor int64  `json:"confirmed_refunds_minor"`
	NetSpendMinor         int64  `json:"net_spend_minor"`
	PendingRefundsMinor   int64  `json:"pending_refunds_minor"`
	ExpenseCount          int    `json:"expense_count"`
	RefundCount           int    `json:"refund_count"`
	FirstDate             string `json:"first_date,omitempty" doc:"Earliest active expense or refund date (YYYY-MM-DD) under this tag"`
	LastDate              string `json:"last_date,omitempty" doc:"Latest active expense or refund date (YYYY-MM-DD) under this tag"`
}

// SpendingTagsResponseDTO returns the all-time tag directory and optional detailed breakdown for a selected tag.
type SpendingTagsResponseDTO struct {
	GroupID               string                     `json:"group_id"`
	Scope                 string                     `json:"scope" enum:"group,my_share"`
	SharedOnly            bool                       `json:"shared_only,omitempty"`
	Tags                  []SpendingTagOverviewDTO   `json:"tags"`
	SelectedTag           string                     `json:"selected_tag,omitempty"`
	Untagged              bool                       `json:"untagged,omitempty"`
	FromDate              string                     `json:"from_date,omitempty"`
	ToDate                string                     `json:"to_date,omitempty"`
	GrossSpendMinor       int64                      `json:"gross_spend_minor"`
	ConfirmedRefundsMinor int64                      `json:"confirmed_refunds_minor"`
	NetSpendMinor         int64                      `json:"net_spend_minor"`
	PendingRefundsMinor   int64                      `json:"pending_refunds_minor"`
	SharedVsPersonal      *SpendingSharedPersonalDTO `json:"shared_vs_personal,omitempty"`
	Wrapped               *SpendingWrappedDTO        `json:"wrapped,omitempty" doc:"Notable highlights for the selected tag or untagged bucket (by_member omitted since top-level by_member is already present)"`
	ByCategory            []CategorySpendingDTO      `json:"by_category"`
	ByMember              []SpendingMemberShareDTO   `json:"by_member"`
	Items                 []SpendingItemDTO          `json:"items,omitempty"`
}

// SpendingTagsAggregationOptions configures all-time tag directory and selected-tag detail aggregation.
type SpendingTagsAggregationOptions struct {
	Scope          SpendingScope
	CallerID       string
	OwedByExp      map[string]map[string]int64
	MemberNames    map[string]string
	SelectedTag    string
	SelectUntagged bool
	SharedOnly     bool
	IncludeItems   bool
}

func expandTagDateBounds(entry *SpendingTagOverviewDTO, isoDate string) {
	dateKey := strings.TrimSpace(isoDate)
	if len(dateKey) > 10 {
		dateKey = dateKey[:10]
	}
	if dateKey == "" {
		return
	}
	if entry.FirstDate == "" || dateKey < entry.FirstDate {
		entry.FirstDate = dateKey
	}
	if entry.LastDate == "" || dateKey > entry.LastDate {
		entry.LastDate = dateKey
	}
}

func uniqueTags(tags []string) []string {
	if len(tags) <= 1 {
		return tags
	}
	seen := make(map[string]struct{}, len(tags))
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out
}

func aggregateSpendingTagsFromRows(
	group sqlc.Group,
	exps []sqlc.Expense,
	itemsByExp map[string][]sqlc.ExpenseItem,
	refunds []sqlc.Refund,
	opts SpendingTagsAggregationOptions,
) SpendingTagsResponseDTO {
	scope := opts.Scope
	if scope == "" {
		scope = SpendingScopeGroup
	}
	opts.Scope = scope

	selectedTag := opts.SelectedTag
	selectUntagged := opts.SelectUntagged
	if selectUntagged {
		selectedTag = ""
	}
	hasSelection := selectUntagged || selectedTag != ""

	baseOpts := SpendingAggregationOptions{
		Period: ResolvedSpendingPeriod{
			Period: SpendingPeriodAllTime,
			Key:    string(SpendingPeriodAllTime),
			Label:  "All Time",
		},
		Scope:              scope,
		CallerID:           opts.CallerID,
		OwedByExp:          opts.OwedByExp,
		FilterTag:          selectedTag,
		FilterUntagged:     selectUntagged,
		ExcludePersonal:    opts.SharedOnly,
		IncludeItems:       opts.IncludeItems,
		IncludeTrends:      false,
		SkipWrappedMembers: true,
		MemberNames:        opts.MemberNames,
	}

	expByID := make(map[string]sqlc.Expense, len(exps))
	for _, exp := range exps {
		expByID[exp.ID] = exp
	}

	tagAgg := make(map[string]*SpendingTagOverviewDTO)
	var untaggedEntry *SpendingTagOverviewDTO
	ensureTag := func(tag string) *SpendingTagOverviewDTO {
		entry, ok := tagAgg[tag]
		if !ok {
			entry = &SpendingTagOverviewDTO{Tag: tag}
			tagAgg[tag] = entry
		}
		return entry
	}
	ensureUntagged := func() *SpendingTagOverviewDTO {
		if untaggedEntry == nil {
			untaggedEntry = &SpendingTagOverviewDTO{Tag: "No tag", Untagged: true}
		}
		return untaggedEntry
	}

	var sharedPersonal SpendingSharedPersonalDTO
	memberAgg := make(map[string]*SpendingMemberShareDTO)

	for _, exp := range exps {
		if exp.DeletedAt.Valid {
			continue
		}
		if opts.SharedOnly && isPersonalSpendingExpense(exp, opts.OwedByExp[exp.ID]) {
			continue
		}
		var amountMinor int64
		if scope == SpendingScopeMyShare {
			amountMinor = opts.OwedByExp[exp.ID][opts.CallerID]
			if amountMinor == 0 {
				continue
			}
		} else {
			amountMinor = exp.AmountMinor
		}
		tags := uniqueTags(parseTagsJSON(exp.TagsJson))
		if len(tags) == 0 {
			entry := ensureUntagged()
			entry.GrossSpendMinor += amountMinor
			entry.ExpenseCount++
			expandTagDateBounds(entry, exp.ExpenseDate)
		} else {
			for _, tag := range tags {
				entry := ensureTag(tag)
				entry.GrossSpendMinor += amountMinor
				entry.ExpenseCount++
				expandTagDateBounds(entry, exp.ExpenseDate)
			}
		}
		if hasSelection && ledger.MatchesSpendingTagFilters(tags, ledger.NormalizeSpendingTagFilters(nil, selectedTag), selectUntagged) {
			isPersonal := isPersonalSpendingExpense(exp, opts.OwedByExp[exp.ID])
			accumulateSharedPersonalExpense(&sharedPersonal, isPersonal, amountMinor)
			accumulateExpenseMembers(memberAgg, opts.OwedByExp[exp.ID], isPersonal, scope, opts.CallerID, opts.MemberNames)
		}
	}

	for _, r := range refunds {
		if r.DeletedAt.Valid {
			continue
		}
		if r.Status != string(ledger.RefundConfirmed) && r.Status != string(ledger.RefundPending) {
			continue
		}
		parent, hasParent := expByID[r.ExpenseID]
		if opts.SharedOnly && hasParent && isPersonalSpendingExpense(parent, opts.OwedByExp[parent.ID]) {
			continue
		}
		domR := refundModelToDomain(r)
		var amountMinor int64
		if scope == SpendingScopeMyShare {
			amountMinor = domR.CreditedByUser[opts.CallerID]
			if amountMinor == 0 {
				continue
			}
		} else {
			amountMinor = r.AmountMinor
		}
		var tags []string
		if hasParent {
			tags = uniqueTags(parseTagsJSON(parent.TagsJson))
		}
		recordRefund := func(entry *SpendingTagOverviewDTO) {
			if r.Status == string(ledger.RefundConfirmed) {
				entry.ConfirmedRefundsMinor += amountMinor
			} else {
				entry.PendingRefundsMinor += amountMinor
			}
			entry.RefundCount++
			expandTagDateBounds(entry, r.RefundDate)
		}
		if len(tags) == 0 {
			recordRefund(ensureUntagged())
		} else {
			for _, tag := range tags {
				recordRefund(ensureTag(tag))
			}
		}
		if hasSelection && ledger.MatchesSpendingTagFilters(tags, ledger.NormalizeSpendingTagFilters(nil, selectedTag), selectUntagged) {
			isPersonal := hasParent && isPersonalSpendingExpense(parent, opts.OwedByExp[parent.ID])
			accumulateSharedPersonalRefund(&sharedPersonal, isPersonal, r.Status, amountMinor)
			accumulateRefundMembers(memberAgg, domR.CreditedByUser, isPersonal, r.Status, scope, opts.CallerID, opts.MemberNames)
		}
	}

	tagCap := len(tagAgg)
	if untaggedEntry != nil {
		tagCap++
	}
	tagsOut := make([]SpendingTagOverviewDTO, 0, tagCap)
	for _, entry := range tagAgg {
		entry.NetSpendMinor = entry.GrossSpendMinor - entry.ConfirmedRefundsMinor
		tagsOut = append(tagsOut, *entry)
	}
	if untaggedEntry != nil {
		untaggedEntry.NetSpendMinor = untaggedEntry.GrossSpendMinor - untaggedEntry.ConfirmedRefundsMinor
		tagsOut = append(tagsOut, *untaggedEntry)
	}
	slices.SortFunc(tagsOut, func(a, b SpendingTagOverviewDTO) int {
		if a.Untagged != b.Untagged {
			if a.Untagged {
				return 1
			}
			return -1
		}
		if a.NetSpendMinor != b.NetSpendMinor {
			if a.NetSpendMinor > b.NetSpendMinor {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Tag, b.Tag)
	})

	resp := SpendingTagsResponseDTO{
		GroupID:    group.ID,
		Scope:      string(scope),
		SharedOnly: opts.SharedOnly,
		Tags:       tagsOut,
		ByCategory: []CategorySpendingDTO{},
		ByMember:   []SpendingMemberShareDTO{},
	}

	if !hasSelection {
		return resp
	}

	// Reuse aggregateSpendingFromRows for selected-tag totals, mixed-category slices, and sorted items
	// so every minor-unit invariant stays 100% consistent with GET /spending.
	detail := aggregateSpendingFromRows(group, exps, itemsByExp, refunds, baseOpts)
	finalizeSharedPersonal(&sharedPersonal)

	var fromDate, toDate string
	if selectUntagged && untaggedEntry != nil {
		fromDate = untaggedEntry.FirstDate
		toDate = untaggedEntry.LastDate
	} else if !selectUntagged {
		if entry, ok := tagAgg[selectedTag]; ok {
			fromDate = entry.FirstDate
			toDate = entry.LastDate
		}
	}

	var wrapped *SpendingWrappedDTO
	if detail.Wrapped != nil {
		wCopy := *detail.Wrapped
		wCopy.ByMember = nil
		wrapped = &wCopy
	}

	resp.SelectedTag = selectedTag
	resp.Untagged = selectUntagged
	resp.FromDate = fromDate
	resp.ToDate = toDate
	resp.GrossSpendMinor = detail.GrossSpendMinor
	resp.ConfirmedRefundsMinor = detail.ConfirmedRefundsMinor
	resp.NetSpendMinor = detail.NetSpendMinor
	resp.PendingRefundsMinor = detail.PendingRefundsMinor
	resp.SharedVsPersonal = &sharedPersonal
	resp.Wrapped = wrapped
	resp.ByCategory = detail.ByCategory
	resp.ByMember = finalizeMemberShares(memberAgg)
	if opts.IncludeItems {
		if detail.Items == nil {
			resp.Items = []SpendingItemDTO{}
		} else {
			resp.Items = detail.Items
		}
	}

	return resp
}

func (s *server) handleGetSpendingTags(ctx context.Context, in *spendingTagsInput) (*spendingTagsOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	scope, err := parseSpendingScope(in.Scope)
	if err != nil {
		return nil, err
	}
	if in.Untagged && strings.TrimSpace(in.Tag) != "" {
		return nil, huma.Error422UnprocessableEntity("tag and untagged=true cannot be combined")
	}

	var selectedTag string
	if st := ledger.NormalizeSpendingTagFilters(nil, in.Tag); len(st) > 0 {
		selectedTag = st[0]
	}

	var resp SpendingTagsResponseDTO
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		callerID, group, exps, itemsByExp, refunds, owedByExp, _, err := s.loadSpendingRowsForScopeTx(ctx, q, in.GroupID, true, false)
		if err != nil {
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		resp = aggregateSpendingTagsFromRows(group, exps, itemsByExp, refunds, SpendingTagsAggregationOptions{
			Scope:          scope,
			CallerID:       callerID,
			OwedByExp:      owedByExp,
			MemberNames:    members.Names,
			SelectedTag:    selectedTag,
			SelectUntagged: in.Untagged,
			SharedOnly:     in.SharedOnly,
			IncludeItems:   in.IncludeItems,
		})
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "get spending tags failed", "failed to load spending tags")
	}

	return &spendingTagsOutput{Body: resp}, nil
}
