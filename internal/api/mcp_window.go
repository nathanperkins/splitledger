package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

const (
	defaultMCPHistoryDays = 100
	defaultMCPListLimit   = 25
	maxMCPListLimit       = 100
)

// mcpWindowMeta describes the caller's Section 7.6 MCP data visibility window.
type mcpWindowMeta struct {
	HistoryDays       int    `json:"history_days"`
	RollingCutoffDate string `json:"rolling_cutoff_date"`
	IncludesOpenCycle bool   `json:"includes_open_cycle"`
	HasSettlementLine bool   `json:"has_settlement_line"`
}

// mcpVisibilityWindow enforces the per-(group, caller) Section 7.6 visibility rule
// for both read tools and write tools (PR 4).
type mcpVisibilityWindow struct {
	callerID                string
	historyDays             int
	rollingCutoffDate       string
	hasSettlementLine       bool
	callerLatestCP          *sqlc.UserCheckpoint
	callerLatestExpSnap     map[string]sqlc.ExpenseUserSnapshot
	callerLatestRefundSnap  map[string]sqlc.RefundUserSnapshot
	allExpSnapsByExpUser    map[string]map[string]sqlc.ExpenseUserSnapshot
	allRefundSnapsByRefUser map[string]map[string]sqlc.RefundUserSnapshot
	settledCPByStUser       map[string]map[string]sqlc.UserCheckpoint
	callerOpenAdjExpIDs     map[string]bool
	callerOpenAdjDeltaByExp map[string]int64
	allOpenAdjExpIDs        map[string]bool
	cpByID                  map[string]sqlc.UserCheckpoint
}

func (w *mcpVisibilityWindow) Meta() mcpWindowMeta {
	return mcpWindowMeta{
		HistoryDays:       w.historyDays,
		RollingCutoffDate: w.rollingCutoffDate,
		IncludesOpenCycle: true,
		HasSettlementLine: w.hasSettlementLine,
	}
}

func (s *server) loadMCPVisibilityWindowTx(
	ctx context.Context,
	q *sqlc.Queries,
	groupID string,
	callerID string,
	now time.Time,
) (*mcpVisibilityWindow, error) {
	days := s.mcpHistoryDays
	if days <= 0 {
		days = defaultMCPHistoryDays
	}
	cutoff := now.UTC().AddDate(0, 0, -days).Format("2006-01-02")

	cpRows, err := q.ListUserCheckpoints(ctx, sqlc.ListUserCheckpointsParams{
		GroupID: groupID,
		UserID:  callerID,
	})
	if err != nil {
		return nil, err
	}
	var callerLatestCP *sqlc.UserCheckpoint
	if len(cpRows) > 0 {
		latest := cpRows[0]
		callerLatestCP = &latest
	}
	allGroupCPs, err := q.ListGroupCheckpoints(ctx, groupID)
	if err != nil {
		return nil, err
	}
	cpByID := make(map[string]sqlc.UserCheckpoint, len(allGroupCPs))
	for _, cp := range allGroupCPs {
		cpByID[cp.ID] = cp
	}

	allGroupExpSnaps, err := q.ListGroupExpenseSnapshots(ctx, groupID)
	if err != nil {
		return nil, err
	}
	allExpSnapsByExpUser := make(map[string]map[string]sqlc.ExpenseUserSnapshot)
	callerLatestExpSnap := make(map[string]sqlc.ExpenseUserSnapshot)
	for _, sn := range allGroupExpSnaps {
		byUser := allExpSnapsByExpUser[sn.ExpenseID]
		if byUser == nil {
			byUser = make(map[string]sqlc.ExpenseUserSnapshot)
			allExpSnapsByExpUser[sn.ExpenseID] = byUser
		}
		// Ordered by uc.seq ASC, created_at ASC, rowid ASC so later rows overwrite earlier ones.
		byUser[sn.UserID] = sn
		if sn.UserID == callerID {
			callerLatestExpSnap[sn.ExpenseID] = sn
		}
	}

	allGroupRefundSnaps, err := q.ListGroupRefundSnapshots(ctx, groupID)
	if err != nil {
		return nil, err
	}
	allRefundSnapsByRefUser := make(map[string]map[string]sqlc.RefundUserSnapshot)
	callerLatestRefundSnap := make(map[string]sqlc.RefundUserSnapshot)
	for _, rs := range allGroupRefundSnaps {
		byUser := allRefundSnapsByRefUser[rs.RefundID]
		if byUser == nil {
			byUser = make(map[string]sqlc.RefundUserSnapshot)
			allRefundSnapsByRefUser[rs.RefundID] = byUser
		}
		byUser[rs.UserID] = rs
		if rs.UserID == callerID {
			callerLatestRefundSnap[rs.RefundID] = rs
		}
	}

	allGroupSUCs, err := q.ListGroupSettlementUserCheckpoints(ctx, groupID)
	if err != nil {
		return nil, err
	}
	settledCPByStUser := make(map[string]map[string]sqlc.UserCheckpoint)
	for _, suc := range allGroupSUCs {
		byUser := settledCPByStUser[suc.SettlementID]
		if byUser == nil {
			byUser = make(map[string]sqlc.UserCheckpoint)
			settledCPByStUser[suc.SettlementID] = byUser
		}
		if cp, ok := cpByID[suc.UserCheckpointID]; ok {
			byUser[suc.UserID] = cp
		}
	}

	allGroupAdjs, err := q.ListGroupAdjustments(ctx, groupID)
	if err != nil {
		return nil, err
	}
	callerOpenAdjExpIDs := make(map[string]bool)
	callerOpenAdjDeltaByExp := make(map[string]int64)
	allOpenAdjExpIDs := make(map[string]bool)
	for _, adj := range allGroupAdjs {
		if !adj.SettledCheckpointID.Valid {
			allOpenAdjExpIDs[adj.ExpenseID] = true
			if adj.AffectedUserID == callerID {
				callerOpenAdjExpIDs[adj.ExpenseID] = true
				callerOpenAdjDeltaByExp[adj.ExpenseID] += adj.DeltaMinor
			}
		}
	}

	return &mcpVisibilityWindow{
		callerID:                callerID,
		historyDays:             days,
		rollingCutoffDate:       cutoff,
		hasSettlementLine:       len(cpRows) > 0,
		callerLatestCP:          callerLatestCP,
		callerLatestExpSnap:     callerLatestExpSnap,
		callerLatestRefundSnap:  callerLatestRefundSnap,
		allExpSnapsByExpUser:    allExpSnapsByExpUser,
		allRefundSnapsByRefUser: allRefundSnapsByRefUser,
		settledCPByStUser:       settledCPByStUser,
		callerOpenAdjExpIDs:     callerOpenAdjExpIDs,
		callerOpenAdjDeltaByExp: callerOpenAdjDeltaByExp,
		allOpenAdjExpIDs:        allOpenAdjExpIDs,
		cpByID:                  cpByID,
	}, nil
}

// IsExpenseSettledForCaller reports whether exp sits beneath the caller's settlement line
// (without an open adjustment card).
func (w *mcpVisibilityWindow) IsExpenseSettledForCaller(exp sqlc.Expense, spRows []sqlc.ExpenseSplit) bool {
	if !w.hasSettlementLine {
		return false
	}
	if _, settled := w.callerLatestExpSnap[exp.ID]; settled {
		return !w.callerOpenAdjExpIDs[exp.ID]
	}
	dom := expenseModelToDomain(exp, spRows)
	callerInvolved := dom.PaidByUserID == w.callerID || dom.OwedByUser[w.callerID] != 0
	if callerInvolved {
		return false
	}
	if exp.DeletedAt.Valid {
		// Mirror loadLedgerTx: a soft-deleted non-caller expense only surfaces as settled when it has an open adjustment.
		if w.allOpenAdjExpIDs[exp.ID] {
			_, _, allSettled := latestSettledExpSnapshot(expenseActualParticipants(dom), w.allExpSnapsByExpUser[exp.ID], w.cpByID)
			return allSettled
		}
		return false
	}
	if w.allOpenAdjExpIDs[exp.ID] {
		return false
	}
	_, _, allSettled := latestSettledExpSnapshot(expenseActualParticipants(dom), w.allExpSnapsByExpUser[exp.ID], w.cpByID)
	return allSettled
}

// IsExpenseVisible enforces Section 7.6:
// visible if date >= rolling_cutoff_date OR item sits above caller's latest settlement line
// (including post-settlement open adjustment cards, and all items if caller has no settlement line yet).
func (w *mcpVisibilityWindow) IsExpenseVisible(exp sqlc.Expense, spRows []sqlc.ExpenseSplit) bool {
	if exp.ExpenseDate != "" && exp.ExpenseDate >= w.rollingCutoffDate {
		return true
	}
	return !w.IsExpenseSettledForCaller(exp, spRows)
}

// IsRefundSettledForCaller reports whether r sits beneath the caller's settlement line.
func (w *mcpVisibilityWindow) IsRefundSettledForCaller(r sqlc.Refund, _ map[string]int64) bool {
	if !w.hasSettlementLine {
		return false
	}
	if _, settled := w.callerLatestRefundSnap[r.ID]; settled {
		return true
	}
	dom := refundModelToDomain(r)
	callerInvolved := dom.ReceivedByUserID == w.callerID || dom.CreditedByUser[w.callerID] != 0
	if callerInvolved {
		return false
	}
	// Mirror loadLedgerTx: pending non-caller refunds remain open.
	if r.Status != string(ledger.RefundConfirmed) {
		return false
	}
	_, _, allSettled := latestSettledRefundSnapshot(refundActualParticipants(dom), w.allRefundSnapsByRefUser[r.ID], w.cpByID)
	return allSettled
}

// IsRefundVisible enforces Section 7.6 for linked refunds.
func (w *mcpVisibilityWindow) IsRefundVisible(r sqlc.Refund, _ map[string]int64) bool {
	if r.RefundDate != "" && r.RefundDate >= w.rollingCutoffDate {
		return true
	}
	return !w.IsRefundSettledForCaller(r, nil)
}

// IsSettlementSettledForCaller reports whether st sits beneath the caller's settlement line.
func (w *mcpVisibilityWindow) IsSettlementSettledForCaller(st sqlc.Settlement) bool {
	if !w.hasSettlementLine {
		return false
	}
	settledCPs := w.settledCPByStUser[st.ID]
	callerInvolved := st.FromUserID == w.callerID || st.ToUserID == w.callerID
	if callerInvolved {
		_, ok := settledCPs[w.callerID]
		return ok
	}
	_, fromSettled := settledCPs[st.FromUserID]
	_, toSettled := settledCPs[st.ToUserID]
	return fromSettled && toSettled
}

// IsSettlementVisible enforces Section 7.6 for settlements: open/unsettled settlements remain
// visible regardless of age; settled settlements remain visible within the rolling day floor.
func (w *mcpVisibilityWindow) IsSettlementVisible(st sqlc.Settlement) bool {
	if st.SettledDate != "" && st.SettledDate >= w.rollingCutoffDate {
		return true
	}
	return !w.IsSettlementSettledForCaller(st)
}

// PWA deep link helpers.
func mcpGroupLedgerURL(publicURL, groupID string) string {
	if publicURL == "" {
		return ""
	}
	return publicURL + "/groups/" + url.PathEscape(groupID) + "/ledger"
}

func mcpGroupActivityURL(publicURL, groupID string) string {
	if publicURL == "" {
		return ""
	}
	return publicURL + "/groups/" + url.PathEscape(groupID) + "/activity"
}

func mcpGroupSettingsURL(publicURL, groupID string) string {
	if publicURL == "" {
		return ""
	}
	return publicURL + groupSettingsURL(groupID)
}

func mcpExpenseURL(publicURL, groupID, expenseID string) string {
	if publicURL == "" {
		return ""
	}
	return publicURL + "/groups/" + url.PathEscape(groupID) + "/expenses/" + url.PathEscape(expenseID)
}

func mcpSettlementURL(publicURL, groupID, checkpointID string) string {
	if publicURL == "" || checkpointID == "" {
		return ""
	}
	return publicURL + "/groups/" + url.PathEscape(groupID) + "/settlements/" + url.PathEscape(checkpointID)
}

func mcpSpendingURL(publicURL, groupID, month string, involvedOnly, untagged bool) string {
	if publicURL == "" {
		return ""
	}
	base := publicURL + "/groups/" + url.PathEscape(groupID) + "/spending"
	qs := url.Values{}
	if month != "" {
		qs.Set("month", month)
	}
	if untagged {
		qs.Set("untagged", "true")
	}
	if involvedOnly {
		qs.Set("involved_only", "true")
	}
	if encoded := qs.Encode(); encoded != "" {
		return base + "?" + encoded
	}
	return base
}

func mcpSpendingSummaryURL(
	publicURL, groupID string,
	p ResolvedSpendingPeriod,
	scope SpendingScope,
	category, tag string,
	untagged, involvedOnly bool,
) string {
	if publicURL == "" {
		return ""
	}
	base := publicURL + "/groups/" + url.PathEscape(groupID) + "/spending"
	qs := url.Values{}
	switch p.Period {
	case SpendingPeriodQuarter:
		qs.Set("period", string(SpendingPeriodQuarter))
		if p.Key != "" {
			qs.Set("quarter", p.Key)
		}
	case SpendingPeriodYear:
		qs.Set("period", string(SpendingPeriodYear))
		if p.Key != "" {
			qs.Set("year", p.Key)
		}
	case SpendingPeriodAllTime:
		qs.Set("period", string(SpendingPeriodAllTime))
	default:
		if p.Key != "" {
			qs.Set("month", p.Key)
		}
	}
	if scope == SpendingScopeMyShare {
		qs.Set("scope", string(SpendingScopeMyShare))
	}
	if category != "" {
		qs.Set("category", category)
	}
	if untagged {
		qs.Set("untagged", "true")
	} else if tag != "" {
		qs.Set("tag", tag)
	}
	if scope != SpendingScopeMyShare && involvedOnly {
		qs.Set("involved_only", "true")
	}
	if encoded := qs.Encode(); encoded != "" {
		return base + "?" + encoded
	}
	return base
}

func mcpRecurringURL(publicURL, groupID string) string {
	if publicURL == "" {
		return ""
	}
	return publicURL + "/groups/" + url.PathEscape(groupID) + "/recurring"
}

func mcpRecurringRuleURL(publicURL, groupID, ruleID string) string {
	if publicURL == "" {
		return ""
	}
	return publicURL + "/groups/" + url.PathEscape(groupID) + "/recurring/" + url.PathEscape(ruleID)
}

// mcpMoneyDTO pairs an integer minor-unit amount with its currency and formatted display string.
type mcpMoneyDTO struct {
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	Formatted   string `json:"formatted"`
}

func makeMCPMoney(minor int64, currency string) mcpMoneyDTO {
	curr := strings.ToUpper(strings.TrimSpace(currency))
	if curr == "" {
		curr = ledger.DefaultCurrency
	}
	return mcpMoneyDTO{
		AmountMinor: minor,
		Currency:    curr,
		Formatted:   ledger.FormatMinorCurrencyGrouped(minor, curr),
	}
}

func formatMCPMoney(minor int64, currency string) string {
	curr := strings.ToUpper(strings.TrimSpace(currency))
	if curr == "" {
		curr = ledger.DefaultCurrency
	}
	return ledger.FormatMinorCurrency(minor, curr)
}

func formatMCPSignedMoney(minor int64, currency string) string {
	curr := strings.ToUpper(strings.TrimSpace(currency))
	if curr == "" {
		curr = ledger.DefaultCurrency
	}
	return ledger.FormatSignedMinorCurrency(minor, curr)
}

const (
	mcpJSONRPCCodeServiceUnavailable int64 = -32003
	mcpJSONRPCCodeRateLimited        int64 = -32029
)

// mcpTerminalJSONRPCError maps terminal system errors to JSON-RPC wire errors
// so clients can distinguish infrastructure failures from recoverable tool errors.
func mcpTerminalJSONRPCError(code, message string) *jsonrpc.Error {
	var rpcCode int64
	switch code {
	case "rate_limited":
		rpcCode = mcpJSONRPCCodeRateLimited
	case "service_unavailable":
		rpcCode = mcpJSONRPCCodeServiceUnavailable
	case "internal_error":
		rpcCode = jsonrpc.CodeInternalError
	default:
		return nil
	}
	data, _ := json.Marshal(map[string]any{
		"error":   code,
		"message": message,
	})
	return &jsonrpc.Error{
		Code:    rpcCode,
		Message: message,
		Data:    data,
	}
}

func mcpAssignedUserNames(userIDs []string, names map[string]string) []string {
	out := make([]string, len(userIDs))
	for i, uid := range userIDs {
		if n := strings.TrimSpace(names[uid]); n != "" {
			out[i] = n
		} else {
			out[i] = uid
		}
	}
	return out
}

func mcpRefundCreditsList(credited map[string]int64, currency string, members groupMembersData) []map[string]any {
	out := make([]map[string]any, 0, len(credited))
	seen := make(map[string]bool, len(credited))
	appendEntry := func(uid string, amt int64) {
		name := strings.TrimSpace(members.Names[uid])
		if name == "" {
			name = uid
		}
		out = append(out, map[string]any{
			"user_id":            uid,
			"user_name":          name,
			"credited_minor":     amt,
			"credited_formatted": formatMCPMoney(amt, currency),
		})
	}
	for _, uid := range members.IDs {
		amt, ok := credited[uid]
		if !ok {
			continue
		}
		seen[uid] = true
		appendEntry(uid, amt)
	}
	var extras []string
	for uid := range credited {
		if !seen[uid] {
			extras = append(extras, uid)
		}
	}
	slices.Sort(extras)
	for _, uid := range extras {
		appendEntry(uid, credited[uid])
	}
	return out
}

// MCP JSON-in-TextContent result builders.
// StructuredContent is intentionally left nil because Gemini Connected Apps
// does not yet support structuredContent responses.
func mcpJSONResult(payload any) (*mcp.CallToolResult, any, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to serialize tool response")
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(raw)},
		},
	}, nil, nil
}

type mcpBatchCounts struct {
	successLabel      string // e.g. "created", "updated", "deleted", "restored", "stopped"
	succeeded         int
	possibleDuplicate int
	outsideWindow     int
	failed            int
	total             int
}

func mcpBatchIssueParts(c mcpBatchCounts) []string {
	var parts []string
	if c.possibleDuplicate > 0 {
		parts = append(parts, fmt.Sprintf("%d possible duplicate", c.possibleDuplicate))
	}
	if c.outsideWindow > 0 {
		parts = append(parts, fmt.Sprintf("%d outside window", c.outsideWindow))
	}
	if c.failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", c.failed))
	}
	return parts
}

// mcpBatchJSONResult attaches top-level status and message to a batch write
// tool payload. When zero items succeeded and at least one item was blocked or
// failed, IsError is set to true so callers and LLMs do not mistake an
// unsubmitted batch for a success. Partial successes stay IsError: false to
// avoid blind full-batch retries that could double-post saved items.
func mcpBatchJSONResult(payload map[string]any, c mcpBatchCounts) (*mcp.CallToolResult, any, error) {
	issues := c.possibleDuplicate + c.outsideWindow + c.failed
	var status string
	var msg string
	isError := false

	switch {
	case issues == 0:
		status = c.successLabel
		msg = fmt.Sprintf("Done: %d of %d %s.", c.succeeded, c.total, c.successLabel)
	case c.succeeded == 0:
		isError = true
		switch {
		case c.possibleDuplicate > 0 && c.failed == 0 && c.outsideWindow == 0:
			status = "possible_duplicate"
		case c.outsideWindow > 0 && c.failed == 0 && c.possibleDuplicate == 0:
			status = "outside_mcp_window"
		default:
			status = "failed"
		}
		parts := mcpBatchIssueParts(c)
		msg = fmt.Sprintf("NO CHANGES SAVED (0 of %d %s; %s).", c.total, c.successLabel, strings.Join(parts, ", "))
		if c.possibleDuplicate > 0 {
			msg += " Review the possible duplicate match(es) with the user and retry with force: true only after confirmation."
		}
	default:
		status = "partial_failure"
		parts := mcpBatchIssueParts(c)
		msg = fmt.Sprintf("PARTIAL: %d of %d %s (%s). Do NOT retry items that were already %s.", c.succeeded, c.total, c.successLabel, strings.Join(parts, ", "), c.successLabel)
	}

	payload["status"] = status
	payload["message"] = msg
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to serialize tool response")
	}
	return &mcp.CallToolResult{
		IsError: isError,
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(raw)},
		},
	}, nil, nil
}

func mcpErrorResult(code, message string, extra map[string]any) (*mcp.CallToolResult, any, error) {
	body := map[string]any{
		"error":   code,
		"message": message,
	}
	for k, v := range extra {
		body[k] = v
	}
	raw, err := json.Marshal(body)
	if err != nil {
		raw = []byte(`{"error":"internal_error","message":"failed to encode error"}`)
	}
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(raw)},
		},
	}, nil, nil
}

func mcpOutsideWindowMessage(win mcpWindowMeta) string {
	return fmt.Sprintf(
		"This expense is outside your MCP visibility window (settled and older than %d days, before %s). Open it directly in SplitLedger.",
		win.HistoryDays,
		win.RollingCutoffDate,
	)
}

func mcpOutsideWindowResult(publicURL, groupID, expenseID string, win mcpWindowMeta) (*mcp.CallToolResult, any, error) {
	extra := map[string]any{
		"mcp_window": win,
	}
	if link := mcpExpenseURL(publicURL, groupID, expenseID); link != "" {
		extra["url"] = link
	}
	return mcpErrorResult("outside_mcp_window", mcpOutsideWindowMessage(win), extra)
}

func mcpOutsideWindowLedgerResult(publicURL, groupID, msg string, win mcpWindowMeta) (*mcp.CallToolResult, any, error) {
	extra := map[string]any{
		"mcp_window": win,
	}
	if link := mcpGroupLedgerURL(publicURL, groupID); link != "" {
		extra["url"] = link
	}
	return mcpErrorResult("outside_mcp_window", msg, extra)
}

func mcpInsufficientScopeResult(requiredScope string) (*mcp.CallToolResult, any, error) {
	return mcpErrorResult(
		"insufficient_scope",
		fmt.Sprintf("This action requires the %q OAuth scope. Reconnect SplitLedger and allow write access to use it.", requiredScope),
		map[string]any{"required_scope": requiredScope},
	)
}

func mcpHumaErrorCodeAndMessage(err error) (string, string) {
	var statusErr huma.StatusError
	if errors.As(err, &statusErr) {
		code := "error"
		switch statusErr.GetStatus() {
		case http.StatusUnauthorized:
			code = "unauthorized"
		case http.StatusForbidden:
			code = "forbidden"
		case http.StatusNotFound:
			code = "not_found"
		case http.StatusConflict:
			code = "conflict"
		case http.StatusUnprocessableEntity, http.StatusBadRequest:
			code = "validation_error"
		case http.StatusTooManyRequests:
			code = "rate_limited"
		case http.StatusServiceUnavailable:
			code = "service_unavailable"
		default:
			code = "internal_error"
		}
		return code, statusErr.Error()
	}
	return "internal_error", "request failed"
}

func mcpFromHumaError(err error) (*mcp.CallToolResult, any, error) {
	code, msg := mcpHumaErrorCodeAndMessage(err)
	if rpcErr := mcpTerminalJSONRPCError(code, msg); rpcErr != nil {
		return nil, nil, rpcErr
	}
	return mcpErrorResult(code, msg, nil)
}

// Strict decimal amount parser — accepts JSON string or JSON number, rejects float drift,
// signs, scientific notation, and excess fractional digits for the target currency.
var mcpDecimalRe = regexp.MustCompile(`^\d+(?:\.\d+)?$`)

func parseMCPAmountRaw(raw any, currency string, allowZero bool) (int64, string, error) {
	return parseMCPAmountRawInternal(raw, currency, allowZero, false)
}

func parseMCPSignedAmountRaw(raw any, currency string, allowZero bool) (int64, string, error) {
	return parseMCPAmountRawInternal(raw, currency, allowZero, true)
}

func parseMCPAmountRawInternal(raw any, currency string, allowZero, allowNegative bool) (int64, string, error) {
	curr, err := ledger.ValidateSupportedCurrency(currency)
	if err != nil {
		return 0, "", err
	}
	if raw == nil {
		return 0, "", errors.New("amount is required")
	}

	var text string
	switch v := raw.(type) {
	case string:
		text = strings.TrimSpace(v)
	case json.Number:
		text = strings.TrimSpace(v.String())
	case json.RawMessage:
		trimmed := strings.TrimSpace(string(v))
		if trimmed == "" || trimmed == "null" {
			return 0, "", errors.New("amount is required")
		}
		if len(trimmed) > 128 {
			return 0, "", errors.New("invalid amount: exceeds maximum length of 64 characters")
		}
		if strings.HasPrefix(trimmed, "\"") {
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return 0, "", errors.New("amount must be a decimal string or number")
			}
			text = strings.TrimSpace(s)
		} else {
			text = trimmed
		}
	case float64:
		// Guard in case a caller passed a decoded float64 instead of json.Number/string.
		text = strconv.FormatFloat(v, 'f', -1, 64)
	case int64:
		text = strconv.FormatInt(v, 10)
	case int:
		text = strconv.Itoa(v)
	default:
		return 0, "", errors.New("amount must be a decimal string or number")
	}

	if text == "" {
		return 0, "", errors.New("amount must not be empty")
	}
	if len(text) > 64 {
		return 0, "", errors.New("invalid amount: exceeds maximum length of 64 characters")
	}

	neg := false
	numText := text
	if allowNegative {
		if strings.HasPrefix(numText, "-") {
			neg = true
			numText = strings.TrimSpace(numText[1:])
		}
		if curr == "JPY" {
			switch {
			case strings.HasPrefix(numText, "¥"):
				numText = strings.TrimSpace(strings.TrimPrefix(numText, "¥"))
			case strings.HasPrefix(numText, "￥"):
				numText = strings.TrimSpace(strings.TrimPrefix(numText, "￥"))
			}
		} else if strings.HasPrefix(numText, "$") {
			numText = strings.TrimSpace(strings.TrimPrefix(numText, "$"))
		}
		if !mcpDecimalRe.MatchString(numText) {
			return 0, "", fmt.Errorf("invalid amount %q: must be a decimal number without commas or exponent (leading '-' allowed only for proportional discounts)", text)
		}
	} else if !mcpDecimalRe.MatchString(numText) {
		return 0, "", fmt.Errorf("invalid amount %q: must be a non-negative decimal without sign, commas, or exponent", text)
	}

	exp := ledger.CurrencyMinorUnitExponent(curr)
	intPart, fracPart, hasDot := strings.Cut(numText, ".")
	if len(strings.TrimLeft(intPart, "0")) > 18 {
		return 0, "", fmt.Errorf("invalid amount %q: integer part exceeds maximum of 18 digits", text)
	}
	if hasDot {
		if exp == 0 {
			return 0, "", fmt.Errorf("invalid %s amount %q: %s does not support decimal places", curr, text, curr)
		}
		if len(fracPart) > exp {
			return 0, "", fmt.Errorf("invalid %s amount %q: supports at most %d decimal places", curr, text, exp)
		}
	}

	// Pad fractional digits strictly to exp without rounding.
	if exp > 0 {
		fracPart += strings.Repeat("0", exp-len(fracPart))
	}
	scaledStr := intPart + fracPart
	scaledBig, ok := new(big.Int).SetString(scaledStr, 10)
	if !ok {
		return 0, "", fmt.Errorf("invalid amount %q", text)
	}
	if !scaledBig.IsInt64() {
		return 0, "", fmt.Errorf("amount %q overflows allowed range", text)
	}
	minor := scaledBig.Int64()
	if minor > ledger.MaxLedgerAmountMinor {
		return 0, "", fmt.Errorf("amount %q is out of ledger bounds", text)
	}
	if neg && minor > 0 {
		minor = -minor
	}
	if !allowZero && minor == 0 {
		return 0, "", fmt.Errorf("amount %q must be greater than zero and within ledger bounds", text)
	}
	if !allowNegative && minor < 0 {
		return 0, "", fmt.Errorf("amount %q is out of ledger bounds", text)
	}
	return minor, curr, nil
}

// resolveMCPGroupMember resolves a member reference by exact user_id,
// case-insensitive email, case-insensitive unique display name, or (when
// callerID is provided and no member matches) the "me"/"self" aliases.
func resolveMCPGroupMember(members groupMembersData, ref, callerID string) (sqlc.ListGroupMembersRow, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return sqlc.ListGroupMembersRow{}, errors.New("member identifier must not be empty")
	}
	if m, ok := members.ByID[trimmed]; ok {
		return m, nil
	}

	lower := strings.ToLower(trimmed)
	var emailMatches []sqlc.ListGroupMembersRow
	for _, id := range members.IDs {
		m := members.ByID[id]
		if m.Email != "" && strings.ToLower(strings.TrimSpace(m.Email)) == lower {
			emailMatches = append(emailMatches, m)
		}
	}
	if len(emailMatches) == 1 {
		return emailMatches[0], nil
	}
	if len(emailMatches) > 1 {
		return sqlc.ListGroupMembersRow{}, formatAmbiguousMemberError(trimmed, emailMatches)
	}

	var nameMatches []sqlc.ListGroupMembersRow
	for _, id := range members.IDs {
		m := members.ByID[id]
		if strings.ToLower(strings.TrimSpace(m.Name)) == lower {
			nameMatches = append(nameMatches, m)
		}
	}
	if len(nameMatches) == 1 {
		return nameMatches[0], nil
	}
	if len(nameMatches) > 1 {
		return sqlc.ListGroupMembersRow{}, formatAmbiguousMemberError(trimmed, nameMatches)
	}

	if (lower == "me" || lower == "self") && callerID != "" {
		if m, ok := members.ByID[callerID]; ok {
			return m, nil
		}
	}

	avail := make([]string, 0, len(members.IDs))
	for _, id := range members.IDs {
		m := members.ByID[id]
		avail = append(avail, fmt.Sprintf("%s (id=%s)", m.Name, m.ID))
	}
	return sqlc.ListGroupMembersRow{}, fmt.Errorf("member %q not found in group; available members: %s", trimmed, strings.Join(avail, ", "))
}

func formatAmbiguousMemberError(ref string, matches []sqlc.ListGroupMembersRow) error {
	parts := make([]string, 0, len(matches))
	for _, m := range matches {
		if m.Email != "" {
			parts = append(parts, fmt.Sprintf("%s <%s> (id=%s)", m.Name, m.Email, m.ID))
		} else {
			parts = append(parts, fmt.Sprintf("%s (id=%s)", m.Name, m.ID))
		}
	}
	return fmt.Errorf("ambiguous member %q matches multiple group members: %s — please specify the exact user_id or email", ref, strings.Join(parts, ", "))
}

func normalizeMCPLimit(limit int) int {
	if limit <= 0 {
		return defaultMCPListLimit
	}
	if limit > maxMCPListLimit {
		return maxMCPListLimit
	}
	return limit
}

type mcpCursorPayload struct {
	SortBy      string `json:"s,omitempty"`
	AmountMinor *int64 `json:"a,omitempty"`
	Date        string `json:"d"`
	CreatedAt   string `json:"c"`
	ID          string `json:"i"`
}

func encodeMCPCursor(date, createdAt, id string) string {
	raw, _ := json.Marshal(mcpCursorPayload{
		Date:      date,
		CreatedAt: createdAt,
		ID:        id,
	})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func encodeMCPAmountCursor(amountMinor int64, date, createdAt, id string) string {
	amt := amountMinor
	raw, _ := json.Marshal(mcpCursorPayload{
		SortBy:      "amount",
		AmountMinor: &amt,
		Date:        date,
		CreatedAt:   createdAt,
		ID:          id,
	})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeMCPCursor(cursor string) (*mcpCursorPayload, error) {
	return decodeMCPCursorForSort(cursor, "date")
}

func decodeMCPCursorForSort(cursor, sortBy string) (*mcpCursorPayload, error) {
	trimmed := strings.TrimSpace(cursor)
	if trimmed == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil {
		return nil, errors.New("invalid pagination cursor")
	}
	var payload mcpCursorPayload
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Date == "" || payload.CreatedAt == "" || payload.ID == "" {
		return nil, errors.New("invalid pagination cursor")
	}
	if sortBy == "amount" {
		if payload.SortBy != "amount" || payload.AmountMinor == nil {
			return nil, errors.New("pagination cursor does not match sort_by=\"amount\"")
		}
	} else {
		if (payload.SortBy != "" && payload.SortBy != "date") || payload.AmountMinor != nil {
			return nil, errors.New("pagination cursor does not match sort_by=\"date\"")
		}
	}
	return &payload, nil
}

// cmpMCPKeyset compares an item's (date, created_at, id) against a cursor key
// in descending sort order: returns <0 when item comes strictly AFTER cursor.
func cmpMCPKeyset(date, createdAt, id string, cur *mcpCursorPayload) int {
	if date != cur.Date {
		return strings.Compare(date, cur.Date)
	}
	if createdAt != cur.CreatedAt {
		return strings.Compare(createdAt, cur.CreatedAt)
	}
	return strings.Compare(id, cur.ID)
}

// cmpMCPAmountKeyset compares an item's (amount_minor, date, created_at, id) against an amount cursor key
// in descending sort order: returns <0 when item comes strictly AFTER cursor.
func cmpMCPAmountKeyset(amountMinor int64, date, createdAt, id string, cur *mcpCursorPayload) int {
	if cur.AmountMinor != nil && amountMinor != *cur.AmountMinor {
		if amountMinor < *cur.AmountMinor {
			return -1
		}
		return 1
	}
	return cmpMCPKeyset(date, createdAt, id, cur)
}

type mcpActivityCursorPayload struct {
	CreatedAt string `json:"c"`
	ID        string `json:"i"`
}

func encodeMCPActivityCursor(createdAt, id string) string {
	raw, _ := json.Marshal(mcpActivityCursorPayload{
		CreatedAt: createdAt,
		ID:        id,
	})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeMCPActivityCursor(cursor string) (*mcpActivityCursorPayload, error) {
	trimmed := strings.TrimSpace(cursor)
	if trimmed == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil {
		return nil, errors.New("invalid pagination cursor")
	}
	var payload mcpActivityCursorPayload
	if err := json.Unmarshal(raw, &payload); err != nil || payload.CreatedAt == "" || payload.ID == "" {
		return nil, errors.New("invalid pagination cursor")
	}
	return &payload, nil
}

// sanitizeMCPHistory strips receipt_uri keys recursively from before_json/after_json
// so internal storage URIs never leak via expense edit history.
func sanitizeMCPHistory(entries []HistoryEntryDTO) []HistoryEntryDTO {
	if len(entries) == 0 {
		return entries
	}
	out := make([]HistoryEntryDTO, len(entries))
	for i, e := range entries {
		e.BeforeJSON = stripReceiptURIFromJSON(e.BeforeJSON)
		e.AfterJSON = stripReceiptURIFromJSON(e.AfterJSON)
		out[i] = e
	}
	return out
}

func stripReceiptURIFromJSON(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var decoded any
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		return ""
	}
	scrubReceiptURIKey(decoded)
	cleaned, err := json.Marshal(decoded)
	if err != nil {
		return ""
	}
	return string(cleaned)
}

func scrubReceiptURIKey(v any) {
	switch node := v.(type) {
	case map[string]any:
		delete(node, "receipt_uri")
		for _, child := range node {
			scrubReceiptURIKey(child)
		}
	case []any:
		for _, child := range node {
			scrubReceiptURIKey(child)
		}
	}
}
