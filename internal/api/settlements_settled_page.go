package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	defaultSettledCyclesLimit = 5
	maxSettledCyclesLimit     = 20
	defaultSettledItemsLimit  = 100
	maxSettledItemsLimit      = 300

	defaultActivityLimit = 50
	maxActivityLimit     = 200
)

type settledLedgerCursor struct {
	BeforeSeq    *int `json:"before_seq,omitempty"`
	WithinSeq    *int `json:"within_seq,omitempty"`
	WithinOffset int  `json:"within_offset,omitempty"`
	OrphanOffset *int `json:"orphan_offset,omitempty"`
}

func encodeSettledCursor(c settledLedgerCursor) string {
	raw, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeSettledCursor(raw string) (settledLedgerCursor, error) {
	var c settledLedgerCursor
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return c, errors.New("invalid settled_cursor")
	}
	dec := json.NewDecoder(bytes.NewReader(decoded))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, errors.New("invalid settled_cursor")
	}
	if c.BeforeSeq != nil && *c.BeforeSeq < 0 {
		return c, errors.New("invalid settled_cursor before_seq")
	}
	if c.WithinSeq != nil && *c.WithinSeq < 0 {
		return c, errors.New("invalid settled_cursor within_seq")
	}
	if c.WithinOffset < 0 {
		return c, errors.New("invalid settled_cursor within_offset")
	}
	if c.OrphanOffset != nil && *c.OrphanOffset < 0 {
		return c, errors.New("invalid settled_cursor orphan_offset")
	}
	if c.WithinSeq == nil && c.WithinOffset > 0 {
		return c, errors.New("invalid settled_cursor within_offset without within_seq")
	}
	return c, nil
}

func parseSettledPaginationParams(in *getLedgerInput) (cyclesLimit, itemsLimit int, cursor settledLedgerCursor, err error) {
	cyclesLimit = in.SettledCyclesLimit
	if cyclesLimit == 0 {
		cyclesLimit = defaultSettledCyclesLimit
	} else if cyclesLimit < 0 || cyclesLimit > maxSettledCyclesLimit {
		return 0, 0, cursor, fmt.Errorf("settled_cycles_limit must be between 1 and %d", maxSettledCyclesLimit)
	}

	itemsLimit = in.SettledItemsLimit
	if itemsLimit == 0 {
		itemsLimit = defaultSettledItemsLimit
	} else if itemsLimit < 0 || itemsLimit > maxSettledItemsLimit {
		return 0, 0, cursor, fmt.Errorf("settled_items_limit must be between 1 and %d", maxSettledItemsLimit)
	}

	if in.SettledBeforeSeq < 0 {
		return 0, 0, cursor, errors.New("settled_before_seq must be non-negative")
	}

	trimmedCursor := strings.TrimSpace(in.SettledCursor)
	if trimmedCursor != "" && in.SettledBeforeSeq > 0 {
		return 0, 0, cursor, errors.New("cannot specify both settled_cursor and settled_before_seq")
	}
	if trimmedCursor != "" {
		cursor, err = decodeSettledCursor(trimmedCursor)
		if err != nil {
			return 0, 0, cursor, err
		}
	} else if in.SettledBeforeSeq > 0 {
		seq := in.SettledBeforeSeq
		cursor.BeforeSeq = &seq
	}
	return cyclesLimit, itemsLimit, cursor, nil
}

type settledEntryKind uint8

const (
	settledEntryClosingSettlement settledEntryKind = iota
	settledEntryAdjustment
	settledEntryItem
	settledEntryRefund
	settledEntryEarlierSettlement
)

type settledTimelineEntry struct {
	kind      settledEntryKind
	date      string
	createdAt string
	id        string
	itemIdx   int
}

type settledPageResult struct {
	items       []SettledItemDTO
	refunds     []SettledRefundDTO
	settlements []SettledSettlementDTO
	adjustments []AdjustmentDTO
	hasMore     bool
	nextCursor  string
	cycles      []SettledCyclePageInfoDTO
}

func sortSettledTimelineEntries(entries []settledTimelineEntry) {
	slices.SortFunc(entries, func(a, b settledTimelineEntry) int {
		if a.date != b.date {
			return strings.Compare(b.date, a.date)
		}
		if a.createdAt != b.createdAt {
			return strings.Compare(b.createdAt, a.createdAt)
		}
		return strings.Compare(b.id, a.id)
	})
}

func paginateSettledLedger(
	checkpoints []UserCheckpointDTO,
	allItems []SettledItemDTO,
	allRefunds []SettledRefundDTO,
	allSettlements []SettledSettlementDTO,
	allAdjustments []AdjustmentDTO,
	cyclesLimit int,
	itemsLimit int,
	cursor settledLedgerCursor,
) settledPageResult {
	knownCPIDs := make(map[string]UserCheckpointDTO, len(checkpoints))
	for _, cp := range checkpoints {
		knownCPIDs[cp.ID] = cp
	}

	closingStByCP := make(map[string][]settledTimelineEntry)
	earlierStByCP := make(map[string][]settledTimelineEntry)
	var orphanTimeline []settledTimelineEntry
	for idx, st := range allSettlements {
		cp, ok := knownCPIDs[st.CheckpointID]
		if !ok {
			orphanTimeline = append(orphanTimeline, settledTimelineEntry{
				kind:      settledEntryEarlierSettlement,
				date:      st.SettledDate,
				createdAt: st.CreatedAt,
				id:        st.ID,
				itemIdx:   idx,
			})
			continue
		}
		if st.ID == cp.SettlementID {
			closingStByCP[cp.ID] = append(closingStByCP[cp.ID], settledTimelineEntry{
				kind:      settledEntryClosingSettlement,
				date:      st.SettledDate,
				createdAt: st.CreatedAt,
				id:        st.ID,
				itemIdx:   idx,
			})
		} else {
			earlierStByCP[cp.ID] = append(earlierStByCP[cp.ID], settledTimelineEntry{
				kind:      settledEntryEarlierSettlement,
				date:      st.SettledDate,
				createdAt: st.CreatedAt,
				id:        st.ID,
				itemIdx:   idx,
			})
		}
	}

	adjByCP := make(map[string][]settledTimelineEntry)
	var orphanAdjs []settledTimelineEntry
	for idx, adj := range allAdjustments {
		entry := settledTimelineEntry{
			kind:      settledEntryAdjustment,
			date:      adj.SettledDate,
			createdAt: adj.CreatedAt,
			id:        adj.ID,
			itemIdx:   idx,
		}
		if _, ok := knownCPIDs[adj.SettledCheckpointID]; !ok {
			orphanAdjs = append(orphanAdjs, entry)
			continue
		}
		adjByCP[adj.SettledCheckpointID] = append(adjByCP[adj.SettledCheckpointID], entry)
	}

	itemsByCP := make(map[string][]settledTimelineEntry)
	for idx, item := range allItems {
		entry := settledTimelineEntry{
			kind:      settledEntryItem,
			date:      item.ExpenseDate,
			createdAt: item.CreatedAt,
			id:        item.SnapshotID,
			itemIdx:   idx,
		}
		if _, ok := knownCPIDs[item.CheckpointID]; !ok {
			orphanTimeline = append(orphanTimeline, entry)
			continue
		}
		itemsByCP[item.CheckpointID] = append(itemsByCP[item.CheckpointID], entry)
	}

	refundsByCP := make(map[string][]settledTimelineEntry)
	for idx, rf := range allRefunds {
		entry := settledTimelineEntry{
			kind:      settledEntryRefund,
			date:      rf.RefundDate,
			createdAt: rf.CreatedAt,
			id:        rf.SnapshotID,
			itemIdx:   idx,
		}
		if _, ok := knownCPIDs[rf.CheckpointID]; !ok {
			orphanTimeline = append(orphanTimeline, entry)
			continue
		}
		refundsByCP[rf.CheckpointID] = append(refundsByCP[rf.CheckpointID], entry)
	}

	res := settledPageResult{
		items:       []SettledItemDTO{},
		refunds:     []SettledRefundDTO{},
		settlements: []SettledSettlementDTO{},
		adjustments: []AdjustmentDTO{},
	}

	emit := func(e settledTimelineEntry) {
		switch e.kind {
		case settledEntryClosingSettlement, settledEntryEarlierSettlement:
			res.settlements = append(res.settlements, allSettlements[e.itemIdx])
		case settledEntryAdjustment:
			res.adjustments = append(res.adjustments, allAdjustments[e.itemIdx])
		case settledEntryItem:
			res.items = append(res.items, allItems[e.itemIdx])
		case settledEntryRefund:
			res.refunds = append(res.refunds, allRefunds[e.itemIdx])
		}
	}

	itemsEmitted := 0
	cyclesEmitted := 0
	var lastCompletedSeq int
	haveCompletedSeq := false

	// Checkpoints are ordered seq DESC (newest first).
	if cursor.OrphanOffset == nil {
		for _, cp := range checkpoints {
			startOffset := 0
			resumingCycle := false
			if cursor.WithinSeq != nil {
				if cp.Seq > *cursor.WithinSeq {
					continue
				}
				if cp.Seq == *cursor.WithinSeq {
					startOffset = cursor.WithinOffset
					resumingCycle = true
				}
			} else if cursor.BeforeSeq != nil && cp.Seq >= *cursor.BeforeSeq {
				continue
			}

			// Build ordered entries for this cycle:
			// 1. Closing payment pinned first (only on offset 0 so resuming never duplicates it).
			// 2. Settled adjustments (preserving query order).
			// 3. Settled items, refunds, and earlier settlements interleaved chronologically DESC.
			timeline := make([]settledTimelineEntry, 0, len(itemsByCP[cp.ID])+len(refundsByCP[cp.ID])+len(earlierStByCP[cp.ID]))
			timeline = append(timeline, itemsByCP[cp.ID]...)
			timeline = append(timeline, refundsByCP[cp.ID]...)
			timeline = append(timeline, earlierStByCP[cp.ID]...)
			sortSettledTimelineEntries(timeline)

			ordered := make([]settledTimelineEntry, 0, len(closingStByCP[cp.ID])+len(adjByCP[cp.ID])+len(timeline))
			ordered = append(ordered, closingStByCP[cp.ID]...)
			ordered = append(ordered, adjByCP[cp.ID]...)
			ordered = append(ordered, timeline...)

			totalInCycle := len(ordered)
			if totalInCycle == 0 || startOffset >= totalInCycle {
				continue
			}

			remaining := itemsLimit - itemsEmitted
			needCount := totalInCycle - startOffset

			if cyclesEmitted >= cyclesLimit || itemsEmitted >= itemsLimit {
				res.hasMore = true
				if haveCompletedSeq {
					seq := lastCompletedSeq
					res.nextCursor = encodeSettledCursor(settledLedgerCursor{BeforeSeq: &seq})
				} else if cursor.BeforeSeq != nil {
					seq := *cursor.BeforeSeq
					res.nextCursor = encodeSettledCursor(settledLedgerCursor{BeforeSeq: &seq})
				}
				return res
			}

			// Preserve complete cycles when we already emitted at least one cycle on this page.
			if itemsEmitted > 0 && needCount > remaining {
				res.hasMore = true
				seq := lastCompletedSeq
				res.nextCursor = encodeSettledCursor(settledLedgerCursor{BeforeSeq: &seq})
				return res
			}

			take := needCount
			splitCycle := false
			if take > remaining {
				take = remaining
				splitCycle = true
			}
			for _, e := range ordered[startOffset : startOffset+take] {
				emit(e)
			}
			itemsEmitted += take
			cyclesEmitted++
			loadedSoFar := startOffset + take
			res.cycles = append(res.cycles, SettledCyclePageInfoDTO{
				CheckpointID:  cp.ID,
				CheckpointSeq: cp.Seq,
				Label:         cp.Label,
				TotalItems:    totalInCycle,
				LoadedItems:   loadedSoFar,
				HasMore:       splitCycle,
			})

			if splitCycle || (resumingCycle && loadedSoFar < totalInCycle) {
				seq := cp.Seq
				res.hasMore = true
				res.nextCursor = encodeSettledCursor(settledLedgerCursor{
					WithinSeq:    &seq,
					WithinOffset: loadedSoFar,
				})
				return res
			}
			lastCompletedSeq = cp.Seq
			haveCompletedSeq = true
		}
	}

	// Non-caller / orphan settled entries appear after all caller checkpoints.
	sortSettledTimelineEntries(orphanTimeline)
	orphanOrdered := make([]settledTimelineEntry, 0, len(orphanAdjs)+len(orphanTimeline))
	orphanOrdered = append(orphanOrdered, orphanAdjs...)
	orphanOrdered = append(orphanOrdered, orphanTimeline...)

	orphanStart := 0
	if cursor.OrphanOffset != nil {
		orphanStart = *cursor.OrphanOffset
	}
	if orphanStart < len(orphanOrdered) {
		remaining := itemsLimit - itemsEmitted
		needCount := len(orphanOrdered) - orphanStart
		if cyclesEmitted >= cyclesLimit || itemsEmitted >= itemsLimit || (itemsEmitted > 0 && needCount > remaining) {
			off := orphanStart
			res.hasMore = true
			res.nextCursor = encodeSettledCursor(settledLedgerCursor{OrphanOffset: &off})
			return res
		}
		take := needCount
		if take > remaining {
			take = remaining
		}
		for _, e := range orphanOrdered[orphanStart : orphanStart+take] {
			emit(e)
		}
		nextOff := orphanStart + take
		if nextOff < len(orphanOrdered) {
			res.hasMore = true
			res.nextCursor = encodeSettledCursor(settledLedgerCursor{OrphanOffset: &nextOff})
			return res
		}
	}

	return res
}
