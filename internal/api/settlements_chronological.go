package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

type chronologicalEntryKind uint8

const (
	chronologicalEntryOpenAdjustment chronologicalEntryKind = iota
	chronologicalEntrySettledAdjustment
	chronologicalEntryOpenExpense
	chronologicalEntrySettledExpense
	chronologicalEntryOpenRefund
	chronologicalEntrySettledRefund
	chronologicalEntryOpenSettlement
	chronologicalEntrySettledSettlement
)

type chronologicalLedgerCursor struct {
	Date      string                 `json:"date"`
	CreatedAt string                 `json:"created_at"`
	Kind      chronologicalEntryKind `json:"kind"`
	ID        string                 `json:"id"`
}

type chronologicalEntry struct {
	kind      chronologicalEntryKind
	date      string
	createdAt string
	id        string
	itemIdx   int
}

type chronologicalPageResult struct {
	openExpenses       []OpenExpenseSummaryDTO
	openRefunds        []RefundDTO
	openAdjustments    []AdjustmentDTO
	openSettlements    []SettlementDTO
	settledItems       []SettledItemDTO
	settledRefunds     []SettledRefundDTO
	settledSettlements []SettledSettlementDTO
	settledAdjustments []AdjustmentDTO
	totalCount         int
	hasMore            bool
	nextCursor         string
}

func dateOnlyPrefix(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 10 && s[4] == '-' && s[7] == '-' {
		return s[:10]
	}
	return ""
}

func adjustmentTransactionDate(adj AdjustmentDTO) string {
	return firstNonEmpty(adj.ExpenseDate, firstNonEmpty(adj.SettledDate, dateOnlyPrefix(adj.CreatedAt)))
}

func encodeChronologicalCursor(c chronologicalLedgerCursor) string {
	raw, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeChronologicalCursor(raw string) (chronologicalLedgerCursor, error) {
	var c chronologicalLedgerCursor
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return c, errors.New("invalid cursor")
	}
	var payload struct {
		Date      string                  `json:"date"`
		CreatedAt string                  `json:"created_at"`
		Kind      *chronologicalEntryKind `json:"kind"`
		ID        string                  `json:"id"`
	}
	dec := json.NewDecoder(bytes.NewReader(decoded))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		return c, errors.New("invalid cursor")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return c, errors.New("invalid cursor")
	}
	if strings.TrimSpace(payload.ID) == "" {
		return c, errors.New("invalid cursor id")
	}
	if payload.Kind == nil || *payload.Kind > chronologicalEntrySettledSettlement {
		return c, errors.New("invalid cursor kind")
	}
	if payload.Date != "" {
		if _, err := validateISODate(payload.Date); err != nil {
			return c, errors.New("invalid cursor date")
		}
	}
	return chronologicalLedgerCursor{
		Date:      payload.Date,
		CreatedAt: payload.CreatedAt,
		Kind:      *payload.Kind,
		ID:        payload.ID,
	}, nil
}

func parseLedgerViewAndChronologicalParams(in *getLedgerInput) (view string, limit int, cursor *chronologicalLedgerCursor, err error) {
	rawView := strings.ToLower(strings.TrimSpace(in.View))
	switch rawView {
	case "", "grouped":
		view = "grouped"
	case "chronological":
		view = "chronological"
	default:
		return "", 0, nil, errors.New("view must be either 'grouped' or 'chronological'")
	}

	if in.Limit < 0 || in.Limit > maxSettledItemsLimit {
		return "", 0, nil, fmt.Errorf("limit must be between 1 and %d", maxSettledItemsLimit)
	}
	limit = in.Limit
	if limit == 0 {
		limit = defaultSettledItemsLimit
	}

	trimmedCursor := strings.TrimSpace(in.Cursor)
	if trimmedCursor != "" {
		if view != "chronological" {
			return "", 0, nil, errors.New("cursor is only supported when view=chronological")
		}
		if strings.TrimSpace(in.SettledCursor) != "" || in.SettledBeforeSeq > 0 {
			return "", 0, nil, errors.New("cannot combine cursor with settled_cursor or settled_before_seq")
		}
		decoded, err := decodeChronologicalCursor(trimmedCursor)
		if err != nil {
			return "", 0, nil, err
		}
		cursor = &decoded
	}
	if view == "chronological" && (strings.TrimSpace(in.SettledCursor) != "" || in.SettledBeforeSeq > 0) {
		return "", 0, nil, errors.New("settled_cursor and settled_before_seq are not supported when view=chronological")
	}
	return view, limit, cursor, nil
}

func compareChronologicalEntry(a, b chronologicalEntry) int {
	if a.date != b.date {
		return strings.Compare(b.date, a.date)
	}
	if a.createdAt != b.createdAt {
		return strings.Compare(b.createdAt, a.createdAt)
	}
	if a.kind != b.kind {
		if a.kind < b.kind {
			return -1
		}
		return 1
	}
	return strings.Compare(b.id, a.id)
}

func paginateChronologicalLedger(
	openExpenses []OpenExpenseSummaryDTO,
	openRefunds []RefundDTO,
	openAdjustments []AdjustmentDTO,
	openSettlements []SettlementDTO,
	settledItems []SettledItemDTO,
	settledRefunds []SettledRefundDTO,
	settledSettlements []SettledSettlementDTO,
	settledAdjustments []AdjustmentDTO,
	limit int,
	cursor *chronologicalLedgerCursor,
) chronologicalPageResult {
	total := len(openExpenses) + len(openRefunds) + len(openAdjustments) + len(openSettlements) +
		len(settledItems) + len(settledRefunds) + len(settledSettlements) + len(settledAdjustments)
	entries := make([]chronologicalEntry, 0, total)

	for i, adj := range openAdjustments {
		entries = append(entries, chronologicalEntry{
			kind:      chronologicalEntryOpenAdjustment,
			date:      adjustmentTransactionDate(adj),
			createdAt: adj.CreatedAt,
			id:        adj.ID,
			itemIdx:   i,
		})
	}
	for i, adj := range settledAdjustments {
		entries = append(entries, chronologicalEntry{
			kind:      chronologicalEntrySettledAdjustment,
			date:      adjustmentTransactionDate(adj),
			createdAt: adj.CreatedAt,
			id:        adj.ID,
			itemIdx:   i,
		})
	}
	for i, exp := range openExpenses {
		entries = append(entries, chronologicalEntry{
			kind:      chronologicalEntryOpenExpense,
			date:      exp.ExpenseDate,
			createdAt: exp.CreatedAt,
			id:        exp.ID,
			itemIdx:   i,
		})
	}
	for i, item := range settledItems {
		entries = append(entries, chronologicalEntry{
			kind:      chronologicalEntrySettledExpense,
			date:      item.ExpenseDate,
			createdAt: item.CreatedAt,
			id:        item.SnapshotID,
			itemIdx:   i,
		})
	}
	for i, rf := range openRefunds {
		entries = append(entries, chronologicalEntry{
			kind:      chronologicalEntryOpenRefund,
			date:      rf.RefundDate,
			createdAt: rf.CreatedAt,
			id:        rf.ID,
			itemIdx:   i,
		})
	}
	for i, rf := range settledRefunds {
		entries = append(entries, chronologicalEntry{
			kind:      chronologicalEntrySettledRefund,
			date:      rf.RefundDate,
			createdAt: rf.CreatedAt,
			id:        rf.SnapshotID,
			itemIdx:   i,
		})
	}
	for i, st := range openSettlements {
		entries = append(entries, chronologicalEntry{
			kind:      chronologicalEntryOpenSettlement,
			date:      st.SettledDate,
			createdAt: st.CreatedAt,
			id:        st.ID,
			itemIdx:   i,
		})
	}
	for i, st := range settledSettlements {
		entries = append(entries, chronologicalEntry{
			kind:      chronologicalEntrySettledSettlement,
			date:      st.SettledDate,
			createdAt: st.CreatedAt,
			id:        st.ID + ":" + st.CheckpointID,
			itemIdx:   i,
		})
	}

	slices.SortFunc(entries, compareChronologicalEntry)

	startIdx := 0
	if cursor != nil {
		anchor := chronologicalEntry{
			kind:      cursor.Kind,
			date:      cursor.Date,
			createdAt: cursor.CreatedAt,
			id:        cursor.ID,
		}
		for startIdx < len(entries) && compareChronologicalEntry(entries[startIdx], anchor) <= 0 {
			startIdx++
		}
	}

	remaining := entries[startIdx:]
	hasMore := len(remaining) > limit
	pageSlice := remaining
	if hasMore {
		pageSlice = remaining[:limit]
	}

	res := chronologicalPageResult{
		openExpenses:       []OpenExpenseSummaryDTO{},
		openRefunds:        []RefundDTO{},
		openAdjustments:    []AdjustmentDTO{},
		openSettlements:    []SettlementDTO{},
		settledItems:       []SettledItemDTO{},
		settledRefunds:     []SettledRefundDTO{},
		settledSettlements: []SettledSettlementDTO{},
		settledAdjustments: []AdjustmentDTO{},
		totalCount:         total,
		hasMore:            hasMore,
	}

	for _, e := range pageSlice {
		switch e.kind {
		case chronologicalEntryOpenAdjustment:
			res.openAdjustments = append(res.openAdjustments, openAdjustments[e.itemIdx])
		case chronologicalEntrySettledAdjustment:
			res.settledAdjustments = append(res.settledAdjustments, settledAdjustments[e.itemIdx])
		case chronologicalEntryOpenExpense:
			res.openExpenses = append(res.openExpenses, openExpenses[e.itemIdx])
		case chronologicalEntrySettledExpense:
			res.settledItems = append(res.settledItems, settledItems[e.itemIdx])
		case chronologicalEntryOpenRefund:
			res.openRefunds = append(res.openRefunds, openRefunds[e.itemIdx])
		case chronologicalEntrySettledRefund:
			res.settledRefunds = append(res.settledRefunds, settledRefunds[e.itemIdx])
		case chronologicalEntryOpenSettlement:
			res.openSettlements = append(res.openSettlements, openSettlements[e.itemIdx])
		case chronologicalEntrySettledSettlement:
			res.settledSettlements = append(res.settledSettlements, settledSettlements[e.itemIdx])
		}
	}

	if hasMore && len(pageSlice) > 0 {
		last := pageSlice[len(pageSlice)-1]
		res.nextCursor = encodeChronologicalCursor(chronologicalLedgerCursor{
			Date:      last.date,
			CreatedAt: last.createdAt,
			Kind:      last.kind,
			ID:        last.id,
		})
	}
	return res
}
