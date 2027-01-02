package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func (s *server) registerMCPExtraReadTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_activity_events",
		Title:       "List Activity Events",
		Description: "Lists recent SplitLedger group activity events (newest first) within the caller's MCP visibility window. Excludes out-of-window expense/refund events and scrubs internal receipt_uri fields.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"category": map[string]any{"type": "string", "enum": []string{"expenses", "refunds", "settlements", "comments", "recurring", "group", "other"}, "description": "Optional activity category filter."},
				"actor":    map[string]any{"type": "string", "description": "Optional actor user_id, email, or unique display name."},
				"query":    map[string]any{"type": "string", "description": "Optional search text matching summary or actor name."},
				"limit":    map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "description": "Max events to return (default 25)."},
				"cursor":   map[string]any{"type": "string", "description": "Opaque pagination cursor from a previous call."},
			},
			"required":             []string{"group_id"},
			"additionalProperties": false,
		},
		Annotations: mcpReadOnlyAnnotations("List Activity Events"),
	}, s.mcpListActivityEvents)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_suggestions",
		Title:       "List Suggestions",
		Description: "Returns a SplitLedger group's configured categories, frequent tags, frequent metadata keys, and recent payees computed strictly within the caller's MCP visibility window. Pass optional payee/description to get a suggested category and tags.",
		Annotations: mcpReadOnlyAnnotations("List Suggestions"),
	}, s.mcpListSuggestions)

	fxAnnotations := mcpReadOnlyAnnotations("Get FX Rate")
	openWorld := true
	fxAnnotations.OpenWorldHint = &openWorld
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_fx_rate",
		Title:       "Get FX Rate",
		Description: "Returns the cached or live historical FX exchange rate (fetched from api.frankfurter.dev when uncached) between USD and JPY for an optional YYYY-MM-DD date (defaults to today UTC).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"from": map[string]any{"type": "string", "enum": []string{"USD", "JPY"}, "description": "Source ISO 4217 currency code."},
				"to":   map[string]any{"type": "string", "enum": []string{"USD", "JPY"}, "description": "Target ISO 4217 currency code."},
				"date": map[string]any{"type": "string", "description": "Optional ISO date (YYYY-MM-DD); defaults to today UTC."},
			},
			"required":             []string{"from", "to"},
			"additionalProperties": false,
		},
		Annotations: fxAnnotations,
	}, s.mcpGetFXRate)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_settlements",
		Title:       "List Settlements",
		Description: "Lists settlements recorded in a SplitLedger group (newest first) within the caller's MCP visibility window, including open settlements and the caller's latest settlement checkpoint. Supports optional date range, member filter, and cursor pagination.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id":  map[string]any{"type": "string", "description": "Group identifier."},
				"date_from": map[string]any{"type": "string", "description": "Optional inclusive start date (YYYY-MM-DD)."},
				"date_to":   map[string]any{"type": "string", "description": "Optional inclusive end date (YYYY-MM-DD)."},
				"member":    map[string]any{"type": "string", "description": "Optional member user_id, email, unique display name, or \"me\"/\"self\"; matches settlements where the member is either sender or recipient."},
				"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "description": "Max settlements to return (default 25)."},
				"cursor":    map[string]any{"type": "string", "description": "Opaque pagination cursor from a previous call."},
			},
			"required":             []string{"group_id"},
			"additionalProperties": false,
		},
		Annotations: mcpReadOnlyAnnotations("List Settlements"),
	}, s.mcpListSettlements)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_spending_summary",
		Title:       "Get Spending Summary",
		Description: "Returns unrestricted aggregated spending analytics for a group over a rolling (30/90/365 days), month, quarter, year, or all_time period — including exact net totals, my_share_minor, shared_vs_personal, fixed_vs_variable, category/tag breakdowns with prior-period deltas, category-level insights (movers and current-month pace), and chronological trends. Never includes top_merchants, wrapped highlights, daily_net, or by_category_net in aggregate mode. Set include_by_payee=true to opt in to a merchant rollup strictly filtered to the caller's MCP visibility window.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id":           map[string]any{"type": "string", "description": "Group identifier."},
				"period":             map[string]any{"type": "string", "enum": []string{"rolling", "month", "quarter", "year", "all_time"}, "description": "Period granularity (default \"month\")."},
				"days":               map[string]any{"type": "integer", "enum": []int{30, 90, 365}, "description": "Optional rolling window length in days when period is \"rolling\" (default 30)."},
				"to_date":            map[string]any{"type": "string", "description": "Optional inclusive end date YYYY-MM-DD when period is \"rolling\" (defaults to current UTC date)."},
				"month":              map[string]any{"type": "string", "description": "Optional YYYY-MM month when period is \"month\" (defaults to current UTC month)."},
				"year":               map[string]any{"type": "integer", "minimum": 1, "maximum": 9999, "description": "Optional calendar year for period \"quarter\" or \"year\" (defaults to current UTC year)."},
				"quarter":            map[string]any{"type": "integer", "minimum": 1, "maximum": 4, "description": "Optional quarter 1-4 when period is \"quarter\" (defaults to current UTC quarter)."},
				"scope":              map[string]any{"type": "string", "enum": []string{"group", "my_share"}, "description": "Spending scope: \"group\" (default) or \"my_share\"."},
				"category":           map[string]any{"type": "string", "maxLength": maxSpendingCategoryFilterLen, "description": "Optional legacy single category filter."},
				"categories":         map[string]any{"type": "array", "maxItems": maxSpendingCategoryFilters, "items": map[string]any{"type": "string", "maxLength": maxSpendingCategoryFilterLen}, "description": "Optional list of category filters (case-insensitive; takes precedence over category when non-empty)."},
				"tag":                map[string]any{"type": "string", "maxLength": maxSpendingTagFilterLen, "description": "Optional legacy single tag filter (combinable with untagged=true)."},
				"tags":               map[string]any{"type": "array", "maxItems": maxSpendingTagFilters, "items": map[string]any{"type": "string", "maxLength": maxSpendingTagFilterLen}, "description": "Optional list of tag filters (OR union; takes precedence over tag when non-empty; combinable with untagged=true)."},
				"untagged":           map[string]any{"type": "boolean", "description": "Optional filter: true to include untagged expenses and refunds (combinable with tag/tags via OR union)."},
				"exclude_categories": map[string]any{"type": "array", "maxItems": maxSpendingCategoryFilters, "items": map[string]any{"type": "string", "maxLength": maxSpendingCategoryFilterLen}, "description": "Optional list of categories to exclude (case-insensitive; slice-aware on mixed-category receipts)."},
				"exclude_tags":       map[string]any{"type": "array", "maxItems": maxSpendingTagFilters, "items": map[string]any{"type": "string", "maxLength": maxSpendingTagFilterLen}, "description": "Optional list of tags to exclude."},
				"exclude_untagged":   map[string]any{"type": "boolean", "description": "Optional filter: true to exclude untagged expenses and refunds."},
				"involved_only":      map[string]any{"type": "boolean", "description": "Optional filter: true to include only expenses involving the caller when scope is \"group\"."},
				"shared_only":        map[string]any{"type": "boolean", "description": "Optional filter: true to exclude all personal expenses (split_mode=personal or exactly one member with non-zero owed_minor, regardless of payer) and their linked refunds."},
				"include_by_payee":   map[string]any{"type": "boolean", "description": "Opt-in merchant rollup strictly bounded by the caller's MCP visibility window (default false)."},
			},
			"required":             []string{"group_id"},
			"additionalProperties": false,
		},
		Annotations: mcpReadOnlyAnnotations("Get Spending Summary"),
	}, s.mcpGetSpendingSummary)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_group_budgets",
		Title:       "Get Group Budgets",
		Description: "Returns optional monthly overall and per-category budget targets for a group along with exact shared net spend (excluding personal / sole-ower expenses), remaining amount, percent used, pace delta, and status in integer minor units.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"month":    map[string]any{"type": "string", "description": "Optional YYYY-MM month (defaults to current UTC month)."},
			},
			"required":             []string{"group_id"},
			"additionalProperties": false,
		},
		Annotations: mcpReadOnlyAnnotations("Get Group Budgets"),
	}, s.mcpGetGroupBudgets)
}

// ---------------------------------------------------------------------------
// 9. list_activity_events
// ---------------------------------------------------------------------------

type mcpListActivityEventsInput struct {
	GroupID  string `json:"group_id" jsonschema:"Group identifier."`
	Category string `json:"category,omitempty" jsonschema:"Optional activity category filter: expenses, refunds, settlements, comments, recurring, group, or other."`
	Actor    string `json:"actor,omitempty" jsonschema:"Optional actor user_id, email, or unique display name."`
	Query    string `json:"query,omitempty" jsonschema:"Optional search text matching summary or actor name."`
	Limit    int    `json:"limit,omitempty" jsonschema:"Max events to return (default 25, max 100)."`
	Cursor   string `json:"cursor,omitempty" jsonschema:"Opaque pagination cursor from a previous call."`
}

var mcpValidActivityCategories = map[string]struct{}{
	"expenses":    {},
	"refunds":     {},
	"settlements": {},
	"comments":    {},
	"recurring":   {},
	"group":       {},
	"other":       {},
}

func extractRefundIDFromActivityJSON(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var obj struct {
		RefundID string `json:"refund_id"`
	}
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return ""
	}
	return strings.TrimSpace(obj.RefundID)
}

func extractExpenseIDsFromActivityJSON(raw string) ([]string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, false
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil || parsed == nil {
		return nil, false
	}
	seen := make(map[string]struct{})
	var ids []string
	addID := func(v string) {
		id := strings.TrimSpace(v)
		if id == "" {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if s, ok := parsed["expense_id"].(string); ok {
		addID(s)
	}
	if s, ok := parsed["source_expense_id"].(string); ok {
		addID(s)
	}
	if arr, ok := parsed["expense_ids"].([]any); ok {
		for _, item := range arr {
			if s, ok := item.(string); ok {
				addID(s)
			}
		}
	}
	if arr, ok := parsed["expenses"].([]any); ok {
		for _, item := range arr {
			if m, ok := item.(map[string]any); ok {
				if s, ok := m["expense_id"].(string); ok {
					addID(s)
				} else if s, ok := m["id"].(string); ok {
					addID(s)
				}
			}
		}
	}
	return ids, len(ids) > 0
}

func isActivityTimestampInWindow(createdAt string, win *mcpVisibilityWindow) bool {
	if len(createdAt) >= 10 && createdAt[:10] >= win.rollingCutoffDate {
		return true
	}
	if !win.hasSettlementLine || win.callerLatestCP == nil {
		return true
	}
	return createdAt >= win.callerLatestCP.CreatedAt
}

func isExpenseVisibleForActivity(exp sqlc.Expense, spRows []sqlc.ExpenseSplit, win *mcpVisibilityWindow) bool {
	if exp.ExpenseDate != "" && exp.ExpenseDate >= win.rollingCutoffDate {
		return true
	}
	if exp.DeletedAt.Valid {
		if win.callerOpenAdjExpIDs[exp.ID] {
			return true
		}
		if !win.hasSettlementLine || win.callerLatestCP == nil {
			return true
		}
		return exp.DeletedAt.String >= win.callerLatestCP.CreatedAt
	}
	return !win.IsExpenseSettledForCaller(exp, spRows)
}

func (s *server) mcpListActivityEvents(ctx context.Context, _ *mcp.CallToolRequest, in mcpListActivityEventsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	category := strings.ToLower(strings.TrimSpace(in.Category))
	if category != "" {
		if _, ok := mcpValidActivityCategories[category]; !ok {
			return mcpErrorResult("validation_error", fmt.Sprintf("invalid category %q: must be one of expenses, refunds, settlements, comments, recurring, group, other", in.Category), nil)
		}
	}
	cursor, err := decodeMCPActivityCursor(in.Cursor)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	limit := normalizeMCPLimit(in.Limit)
	actorRef := strings.TrimSpace(in.Actor)
	qLower := strings.ToLower(strings.TrimSpace(in.Query))
	now := time.Now().UTC()

	var payload map[string]any
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		var actorFilterID string
		if actorRef != "" {
			m, err := resolveMCPGroupMember(members, actorRef, caller.ID)
			if err != nil {
				return fmt.Errorf("%w: actor: %s", errMCPValidation, err.Error())
			}
			actorFilterID = m.ID
		}

		actorNameRows, err := q.ListGroupActivityActorNames(ctx, group.ID)
		if err != nil {
			return err
		}
		for _, row := range actorNameRows {
			if strings.TrimSpace(members.Names[row.ID]) == "" && strings.TrimSpace(row.Name) != "" {
				members.Names[row.ID] = strings.TrimSpace(row.Name)
			}
		}

		dd, err := loadGroupDomainData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}

		expVisibleByID := make(map[string]bool, len(dd.expRows))
		for _, exp := range dd.expRows {
			expVisibleByID[exp.ID] = isExpenseVisibleForActivity(exp, dd.splitsByExp[exp.ID], win)
		}

		refundVisibleByID := make(map[string]bool, len(dd.refundRows))
		for _, r := range dd.refundRows {
			parentVis := expVisibleByID[r.ExpenseID]
			refVis := win.IsRefundVisible(r, nil)
			if r.DeletedAt.Valid && r.RefundDate < win.rollingCutoffDate {
				if win.hasSettlementLine && win.callerLatestCP != nil && r.DeletedAt.String < win.callerLatestCP.CreatedAt {
					refVis = false
				}
			}
			refundVisibleByID[r.ID] = parentVis && refVis
		}

		stByID := make(map[string]sqlc.Settlement, len(dd.stRows))
		stVisibleByID := make(map[string]bool, len(dd.stRows))
		for _, st := range dd.stRows {
			stByID[st.ID] = st
			vis := win.IsSettlementVisible(st) ||
				(len(st.CreatedAt) >= 10 && st.CreatedAt[:10] >= win.rollingCutoffDate) ||
				(win.callerLatestCP != nil && st.ID == win.callerLatestCP.SettlementID)
			stVisibleByID[st.ID] = vis
		}

		allLogs, err := q.ListGroupActivityLogsByCreatedDescIDDesc(ctx, group.ID)
		if err != nil {
			return err
		}

		isLogVisible := func(l sqlc.ActivityLog) bool {
			et := strings.ToLower(strings.TrimSpace(l.EntityType))
			act := strings.ToLower(strings.TrimSpace(l.Action))

			// Section 7.5 excluded surfaces.
			if et == "import_batch" || act == "imported" || act == "invite_created" {
				return false
			}

			switch et {
			case "expense":
				if act == "bulk_edited" {
					ids, ok := extractExpenseIDsFromActivityJSON(l.AfterJson.String)
					if !ok {
						return false
					}
					for _, eid := range ids {
						if !expVisibleByID[eid] {
							return false
						}
					}
					return true
				}
				if !expVisibleByID[l.EntityID] {
					return false
				}
				if strings.HasPrefix(act, "refund_") {
					refID := extractRefundIDFromActivityJSON(l.AfterJson.String)
					if refID == "" {
						refID = extractRefundIDFromActivityJSON(l.BeforeJson.String)
					}
					if refID == "" || !refundVisibleByID[refID] {
						return false
					}
				}
				return true

			case "refund":
				return refundVisibleByID[l.EntityID]

			case "settlement":
				if _, exists := stByID[l.EntityID]; exists {
					return stVisibleByID[l.EntityID]
				}
				// Undone/deleted settlement audit record: visible within rolling window or open cycle.
				return isActivityTimestampInWindow(l.CreatedAt, win)

			case "recurring":
				ids, ok := extractExpenseIDsFromActivityJSON(l.AfterJson.String)
				if act == "recurring_linked" || act == "recurring_unlinked" || (act == "recurring_created" && ok) {
					if !ok {
						return false
					}
					for _, eid := range ids {
						if !expVisibleByID[eid] {
							return false
						}
					}
				}
				return isActivityTimestampInWindow(l.CreatedAt, win)

			case "group":
				return isActivityTimestampInWindow(l.CreatedAt, win)

			default:
				return false
			}
		}

		var (
			totalCount int
			pageEvents []map[string]any
			hasMore    bool
			nextCursor string
		)
		pageEvents = make([]map[string]any, 0, limit)

		for _, l := range allLogs {
			if !isLogVisible(l) {
				continue
			}

			cat := classifyActivityCategory(l.EntityType, l.Action)
			if category != "" && cat != category {
				continue
			}
			if actorFilterID != "" && l.ActorUserID != actorFilterID {
				continue
			}

			var beforeStr, afterStr string
			if l.BeforeJson.Valid {
				beforeStr = stripReceiptURIFromJSON(l.BeforeJson.String)
			}
			if l.AfterJson.Valid {
				afterStr = stripReceiptURIFromJSON(l.AfterJson.String)
			}

			actorName := members.Names[l.ActorUserID]
			if qLower != "" {
				scrubbed := l
				scrubbed.BeforeJson.String = beforeStr
				scrubbed.BeforeJson.Valid = beforeStr != ""
				scrubbed.AfterJson.String = afterStr
				scrubbed.AfterJson.Valid = afterStr != ""
				if !activityMatchesQuery(scrubbed, actorName, qLower) {
					continue
				}
			}

			totalCount++

			if cursor != nil {
				if l.CreatedAt > cursor.CreatedAt || (l.CreatedAt == cursor.CreatedAt && l.ID >= cursor.ID) {
					continue
				}
			}

			if len(pageEvents) < limit {
				ev := map[string]any{
					"id":            l.ID,
					"entity_type":   l.EntityType,
					"entity_id":     l.EntityID,
					"action":        l.Action,
					"category":      cat,
					"actor_user_id": l.ActorUserID,
					"actor_name":    actorName,
					"summary":       l.Summary,
					"created_at":    l.CreatedAt,
				}
				if l.Source.Valid && l.Source.String != "" {
					ev["source"] = l.Source.String
				}
				if l.OauthClientName.Valid && l.OauthClientName.String != "" {
					ev["oauth_client_name"] = l.OauthClientName.String
				}
				if beforeStr != "" {
					ev["before_json"] = beforeStr
				}
				if afterStr != "" {
					ev["after_json"] = afterStr
				}
				if l.EntityType == "expense" && l.Action != "bulk_edited" && l.EntityID != "" {
					if link := mcpExpenseURL(s.publicURL, group.ID, l.EntityID); link != "" {
						ev["url"] = link
					}
				}
				pageEvents = append(pageEvents, ev)
			} else {
				hasMore = true
			}
		}

		if hasMore && len(pageEvents) > 0 {
			last := pageEvents[len(pageEvents)-1]
			nextCursor = encodeMCPActivityCursor(last["created_at"].(string), last["id"].(string))
		}

		payload = map[string]any{
			"group_id":    group.ID,
			"group_name":  group.Name,
			"events":      pageEvents,
			"total_count": totalCount,
			"has_more":    hasMore,
			"next_cursor": nextCursor,
			"mcp_window":  win.Meta(),
			"url":         mcpGroupActivityURL(s.publicURL, group.ID),
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPValidation) {
			return mcpErrorResult("validation_error", strings.TrimPrefix(err.Error(), errMCPValidation.Error()+": "), nil)
		}
		return mapMCPTxError(err, "mcp list_activity_events failed", "failed to list activity events")
	}

	return mcpJSONResult(payload)
}

// ---------------------------------------------------------------------------
// 10. list_suggestions
// ---------------------------------------------------------------------------

type mcpListSuggestionsInput struct {
	GroupID     string `json:"group_id" jsonschema:"Group identifier."`
	Payee       string `json:"payee,omitempty" jsonschema:"Optional candidate payee/merchant name to suggest a category and tags."`
	Description string `json:"description,omitempty" jsonschema:"Optional candidate description to refine suggested category and tags."`
}

func (s *server) mcpListSuggestions(ctx context.Context, _ *mcp.CallToolRequest, in mcpListSuggestionsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	payeeQuery := strings.TrimSpace(in.Payee)
	descQuery := strings.TrimSpace(in.Description)
	now := time.Now().UTC()

	var payload map[string]any
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}
		exps, err := q.ListGroupActiveExpenses(ctx, group.ID)
		if err != nil {
			return err
		}
		splitRows, err := q.ListGroupExpenseSplits(ctx, group.ID)
		if err != nil {
			return err
		}
		splitsByExp := make(map[string][]sqlc.ExpenseSplit, len(exps))
		for _, sp := range splitRows {
			splitsByExp[sp.ExpenseID] = append(splitsByExp[sp.ExpenseID], sp)
		}
		rules, err := q.ListGroupRecurringRules(ctx, group.ID)
		if err != nil {
			return err
		}

		// Strictly filter active expenses to caller's Section 7.6 visibility window
		// so ZERO out-of-window payees, tags, or metadata keys ever leak.
		visibleExps := make([]sqlc.Expense, 0, len(exps))
		payeeRecords := make([]ledger.SuggestionRecord, 0, len(exps))
		tagCounts := make(map[string]int)
		metaKeyCounts := make(map[string]int)

		for _, exp := range exps {
			if !win.IsExpenseVisible(exp, splitsByExp[exp.ID]) {
				continue
			}
			visibleExps = append(visibleExps, exp)
			payeeRecords = append(payeeRecords, ledger.SuggestionRecord{
				Payee: exp.Payee,
				Date:  exp.ExpenseDate,
			})
			for _, tag := range ledger.NormalizeTags(parseTagsJSON(exp.TagsJson)) {
				tagCounts[tag]++
			}
			for key := range parseMetadataJSON(exp.MetadataJson) {
				trimmed := strings.TrimSpace(key)
				if trimmed != "" {
					metaKeyCounts[trimmed]++
				}
			}
		}

		// Active recurring rules are already visible via list_recurring_bills.
		for _, rule := range rules {
			if rule.Active != 1 {
				continue
			}
			for _, tag := range ledger.NormalizeTags(parseTagsJSON(rule.TagsJson)) {
				tagCounts[tag]++
			}
		}

		payees := ledger.RankPayees(payeeRecords, maxGroupSuggestions)

		categories := parseGroupCategoriesJSON(group.CategoriesJson)
		categoryIcons := parseGroupCategoryIconsJSON(group.CategoryIconsJson, categories)
		tags := rankSuggestions(tagCounts, maxGroupSuggestions)
		metadataKeys := rankSuggestions(metaKeyCounts, maxGroupSuggestions)

		payload = map[string]any{
			"group_id":       group.ID,
			"group_name":     group.Name,
			"categories":     categories,
			"category_icons": categoryIcons,
			"tags":           tags,
			"metadata_keys":  metadataKeys,
			"payees":         payees,
			"mcp_window":     win.Meta(),
			"url":            mcpGroupLedgerURL(s.publicURL, group.ID),
		}

		if payeeQuery != "" || descQuery != "" {
			history := buildMerchantHistory(visibleExps)
			sugTags, _ := ledger.SuggestTags(expenseMatchKey(payeeQuery, descQuery), history)
			if len(sugTags) == 0 && payeeQuery != "" && descQuery != "" {
				descTags, _ := ledger.SuggestTags(descQuery, history)
				if len(descTags) > 0 {
					sugTags = descTags
				}
			}
			if sugTags == nil {
				sugTags = []string{}
			}
			sugCat, _ := ledger.SuggestCategoryFromFields(payeeQuery, descQuery, sugTags, buildCategoryHistory(visibleExps), categories)
			sugTags = ledger.FilterCategoryDuplicateTags(sugTags, sugCat)
			if sugTags == nil {
				sugTags = []string{}
			}
			payload["suggested"] = map[string]any{
				"category": sugCat,
				"icon":     ledger.ResolveCategoryIcon("", sugCat, categoryIcons),
				"tags":     sugTags,
			}
		}
		return nil
	})
	if err != nil {
		return mapMCPTxError(err, "mcp list_suggestions failed", "failed to load group suggestions")
	}

	return mcpJSONResult(payload)
}

// ---------------------------------------------------------------------------
// 11. get_fx_rate
// ---------------------------------------------------------------------------

type mcpGetFXRateInput struct {
	From string `json:"from" jsonschema:"Source ISO 4217 currency code (USD or JPY)."`
	To   string `json:"to" jsonschema:"Target ISO 4217 currency code (USD or JPY)."`
	Date string `json:"date,omitempty" jsonschema:"Optional ISO date (YYYY-MM-DD); defaults to today UTC."`
}

func (s *server) mcpGetFXRate(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetFXRateInput) (*mcp.CallToolResult, any, error) {
	if _, ok := auth.UserFromContext(ctx); !ok {
		return mcpErrorResult("unauthorized", "authentication required", nil)
	}
	if strings.TrimSpace(in.From) == "" || strings.TrimSpace(in.To) == "" {
		return mcpErrorResult("validation_error", "from and to currency codes are required", nil)
	}

	// Outbound FX HTTP fetch inside handleGetFXRate runs strictly outside any DB write lock.
	res, err := s.handleGetFXRate(ctx, &getFXRateInput{
		Base:  strings.TrimSpace(in.From),
		Quote: strings.TrimSpace(in.To),
		Date:  strings.TrimSpace(in.Date),
	})
	if err != nil {
		return mcpFromHumaError(err)
	}

	b := res.Body
	return mcpJSONResult(map[string]any{
		"from":           b.Base,
		"to":             b.Quote,
		"base":           b.Base,
		"quote":          b.Quote,
		"requested_date": b.RequestedDate,
		"effective_date": b.EffectiveDate,
		"rate":           b.Rate,
		"source":         b.Source,
	})
}

// ---------------------------------------------------------------------------
// 12. list_settlements
// ---------------------------------------------------------------------------

type mcpListSettlementsInput struct {
	GroupID  string `json:"group_id" jsonschema:"Group identifier."`
	DateFrom string `json:"date_from,omitempty" jsonschema:"Optional inclusive start date (YYYY-MM-DD)."`
	DateTo   string `json:"date_to,omitempty" jsonschema:"Optional inclusive end date (YYYY-MM-DD)."`
	Member   string `json:"member,omitempty" jsonschema:"Optional member user_id, email, unique display name, or me/self."`
	Limit    int    `json:"limit,omitempty" jsonschema:"Max settlements to return (default 25, max 100)."`
	Cursor   string `json:"cursor,omitempty" jsonschema:"Opaque pagination cursor from a previous call."`
}

func (s *server) mcpListSettlements(ctx context.Context, _ *mcp.CallToolRequest, in mcpListSettlementsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	var dateFrom, dateTo string
	if strings.TrimSpace(in.DateFrom) != "" {
		d, err := validateISODate(in.DateFrom)
		if err != nil {
			return mcpErrorResult("validation_error", "date_from: "+err.Error(), nil)
		}
		dateFrom = d
	}
	if strings.TrimSpace(in.DateTo) != "" {
		d, err := validateISODate(in.DateTo)
		if err != nil {
			return mcpErrorResult("validation_error", "date_to: "+err.Error(), nil)
		}
		dateTo = d
	}
	if dateFrom != "" && dateTo != "" && dateFrom > dateTo {
		return mcpErrorResult("validation_error", "date_from must not be after date_to", nil)
	}

	cursor, err := decodeMCPCursor(in.Cursor)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	limit := normalizeMCPLimit(in.Limit)
	memberRef := strings.TrimSpace(in.Member)
	now := time.Now().UTC()

	var payload map[string]any
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		var memberFilterID string
		if memberRef != "" {
			m, err := resolveMCPGroupMember(members, memberRef, caller.ID)
			if err != nil {
				return fmt.Errorf("%w: member: %s", errMCPValidation, err.Error())
			}
			memberFilterID = m.ID
		}

		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}
		stRows, err := q.ListGroupSettlements(ctx, group.ID)
		if err != nil {
			return err
		}

		matched := make([]sqlc.Settlement, 0, len(stRows))
		for _, st := range stRows {
			// Enforce Section 7.6 visibility window with exact delete_settlement parity: open
			// settlements, settlements dated or created within the rolling day floor, or the
			// caller's latest checkpoint settlement.
			isLatestCP := win.callerLatestCP != nil && st.ID == win.callerLatestCP.SettlementID
			recentlyCreated := len(st.CreatedAt) >= 10 && st.CreatedAt[:10] >= win.rollingCutoffDate
			if !win.IsSettlementVisible(st) && !recentlyCreated && !isLatestCP {
				continue
			}
			if dateFrom != "" && st.SettledDate < dateFrom {
				continue
			}
			if dateTo != "" && st.SettledDate > dateTo {
				continue
			}
			if memberFilterID != "" && st.FromUserID != memberFilterID && st.ToUserID != memberFilterID {
				continue
			}
			matched = append(matched, st)
		}

		slices.SortFunc(matched, func(a, b sqlc.Settlement) int {
			if a.SettledDate != b.SettledDate {
				return strings.Compare(b.SettledDate, a.SettledDate)
			}
			if a.CreatedAt != b.CreatedAt {
				return strings.Compare(b.CreatedAt, a.CreatedAt)
			}
			return strings.Compare(b.ID, a.ID)
		})

		totalCount := len(matched)
		start := 0
		if cursor != nil {
			start = totalCount
			for i, st := range matched {
				if cmpMCPKeyset(st.SettledDate, st.CreatedAt, st.ID, cursor) < 0 {
					start = i
					break
				}
			}
		}

		pageItems := make([]map[string]any, 0, limit)
		hasMore := false
		nextCursor := ""
		if start < totalCount {
			end := start + limit
			if end < totalCount {
				hasMore = true
				last := matched[end-1]
				nextCursor = encodeMCPCursor(last.SettledDate, last.CreatedAt, last.ID)
			} else {
				end = totalCount
			}
			for _, st := range matched[start:end] {
				isLatestCP := win.callerLatestCP != nil && st.ID == win.callerLatestCP.SettlementID
				itemURL := mcpGroupLedgerURL(s.publicURL, group.ID)
				if cp, ok := win.settledCPByStUser[st.ID][caller.ID]; ok && cp.ID != "" {
					if deep := mcpSettlementURL(s.publicURL, group.ID, cp.ID); deep != "" {
						itemURL = deep
					}
				}
				entry := map[string]any{
					"id":                   st.ID,
					"date":                 st.SettledDate,
					"from_user_id":         st.FromUserID,
					"from_member":          members.Names[st.FromUserID],
					"to_user_id":           st.ToUserID,
					"to_member":            members.Names[st.ToUserID],
					"amount_minor":         st.AmountMinor,
					"currency":             st.Currency,
					"amount_formatted":     formatMCPMoney(st.AmountMinor, st.Currency),
					"method":               st.Method,
					"note":                 st.Note,
					"settled":              win.IsSettlementSettledForCaller(st),
					"is_latest_checkpoint": isLatestCP,
					"created_at":           st.CreatedAt,
					"url":                  itemURL,
				}
				if st.OriginalAmountMinor.Valid {
					origCurr := st.OriginalCurrency.String
					entry["original_amount_minor"] = st.OriginalAmountMinor.Int64
					entry["original_currency"] = origCurr
					entry["original_amount_formatted"] = formatMCPMoney(st.OriginalAmountMinor.Int64, origCurr)
					entry["fx_rate"] = st.FxRate.String
					entry["fx_rate_date"] = st.FxRateDate.String
					entry["fx_source"] = st.FxSource
				}
				pageItems = append(pageItems, entry)
			}
		}

		payload = map[string]any{
			"group_id":    group.ID,
			"group_name":  group.Name,
			"settlements": pageItems,
			"total_count": totalCount,
			"has_more":    hasMore,
			"next_cursor": nextCursor,
			"mcp_window":  win.Meta(),
			"url":         mcpGroupLedgerURL(s.publicURL, group.ID),
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPValidation) {
			return mcpErrorResult("validation_error", strings.TrimPrefix(err.Error(), errMCPValidation.Error()+": "), nil)
		}
		return mapMCPTxError(err, "mcp list_settlements failed", "failed to list settlements")
	}

	return mcpJSONResult(payload)
}

// ---------------------------------------------------------------------------
// 13. get_spending_summary (unrestricted aggregates; opt-in windowed by_payee)
// ---------------------------------------------------------------------------

const maxMCPByPayee = 25

type mcpGetSpendingSummaryInput struct {
	GroupID           string   `json:"group_id"`
	Period            string   `json:"period,omitempty"`
	Days              *int     `json:"days,omitempty"`
	ToDate            string   `json:"to_date,omitempty"`
	Month             string   `json:"month,omitempty"`
	Year              *int     `json:"year,omitempty"`
	Quarter           *int     `json:"quarter,omitempty"`
	Scope             string   `json:"scope,omitempty"`
	Category          string   `json:"category,omitempty"`
	Categories        []string `json:"categories,omitempty"`
	Tag               string   `json:"tag,omitempty"`
	Tags              []string `json:"tags,omitempty"`
	Untagged          bool     `json:"untagged,omitempty"`
	ExcludeCategories []string `json:"exclude_categories,omitempty"`
	ExcludeTags       []string `json:"exclude_tags,omitempty"`
	ExcludeUntagged   bool     `json:"exclude_untagged,omitempty"`
	InvolvedOnly      bool     `json:"involved_only,omitempty"`
	SharedOnly        bool     `json:"shared_only,omitempty"`
	IncludeByPayee    bool     `json:"include_by_payee,omitempty"`
}

func formatMCPCategorySpendingWithDeltas(rows []CategorySpendingDTO, curr string) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, c := range rows {
		entry := map[string]any{
			"category":                    c.Category,
			"gross_spend_minor":           c.GrossSpendMinor,
			"gross_spend_formatted":       formatMCPMoney(c.GrossSpendMinor, curr),
			"confirmed_refunds_minor":     c.ConfirmedRefundsMinor,
			"confirmed_refunds_formatted": formatMCPMoney(c.ConfirmedRefundsMinor, curr),
			"net_spend_minor":             c.NetSpendMinor,
			"net_spend_formatted":         formatMCPMoney(c.NetSpendMinor, curr),
			"pending_refunds_minor":       c.PendingRefundsMinor,
			"pending_refunds_formatted":   formatMCPMoney(c.PendingRefundsMinor, curr),
		}
		if c.PriorNetMinor != nil {
			entry["prior_net_minor"] = *c.PriorNetMinor
			entry["prior_net_formatted"] = formatMCPMoney(*c.PriorNetMinor, curr)
		}
		if c.DeltaMinor != nil {
			entry["delta_minor"] = *c.DeltaMinor
			entry["delta_formatted"] = formatMCPSignedMoney(*c.DeltaMinor, curr)
		}
		out = append(out, entry)
	}
	return out
}

func formatMCPSharedPersonal(sp *SpendingSharedPersonalDTO, curr string) map[string]any {
	if sp == nil {
		sp = &SpendingSharedPersonalDTO{}
	}
	return map[string]any{
		"shared_gross_minor":                   sp.SharedGrossMinor,
		"shared_gross_formatted":               formatMCPMoney(sp.SharedGrossMinor, curr),
		"shared_confirmed_refunds_minor":       sp.SharedConfirmedRefundsMinor,
		"shared_confirmed_refunds_formatted":   formatMCPMoney(sp.SharedConfirmedRefundsMinor, curr),
		"shared_net_minor":                     sp.SharedNetMinor,
		"shared_net_formatted":                 formatMCPMoney(sp.SharedNetMinor, curr),
		"shared_pending_refunds_minor":         sp.SharedPendingRefundsMinor,
		"shared_pending_refunds_formatted":     formatMCPMoney(sp.SharedPendingRefundsMinor, curr),
		"personal_gross_minor":                 sp.PersonalGrossMinor,
		"personal_gross_formatted":             formatMCPMoney(sp.PersonalGrossMinor, curr),
		"personal_confirmed_refunds_minor":     sp.PersonalConfirmedRefundsMinor,
		"personal_confirmed_refunds_formatted": formatMCPMoney(sp.PersonalConfirmedRefundsMinor, curr),
		"personal_net_minor":                   sp.PersonalNetMinor,
		"personal_net_formatted":               formatMCPMoney(sp.PersonalNetMinor, curr),
		"personal_pending_refunds_minor":       sp.PersonalPendingRefundsMinor,
		"personal_pending_refunds_formatted":   formatMCPMoney(sp.PersonalPendingRefundsMinor, curr),
	}
}

func formatMCPFixedVariable(fv *SpendingFixedVariableDTO, curr string) map[string]any {
	if fv == nil {
		fv = &SpendingFixedVariableDTO{}
	}
	return map[string]any{
		"fixed_gross_minor":                    fv.FixedGrossMinor,
		"fixed_gross_formatted":                formatMCPMoney(fv.FixedGrossMinor, curr),
		"fixed_confirmed_refunds_minor":        fv.FixedConfirmedRefundsMinor,
		"fixed_confirmed_refunds_formatted":    formatMCPMoney(fv.FixedConfirmedRefundsMinor, curr),
		"fixed_net_minor":                      fv.FixedNetMinor,
		"fixed_net_formatted":                  formatMCPMoney(fv.FixedNetMinor, curr),
		"fixed_pending_refunds_minor":          fv.FixedPendingRefundsMinor,
		"fixed_pending_refunds_formatted":      formatMCPMoney(fv.FixedPendingRefundsMinor, curr),
		"variable_gross_minor":                 fv.VariableGrossMinor,
		"variable_gross_formatted":             formatMCPMoney(fv.VariableGrossMinor, curr),
		"variable_confirmed_refunds_minor":     fv.VariableConfirmedRefundsMinor,
		"variable_confirmed_refunds_formatted": formatMCPMoney(fv.VariableConfirmedRefundsMinor, curr),
		"variable_net_minor":                   fv.VariableNetMinor,
		"variable_net_formatted":               formatMCPMoney(fv.VariableNetMinor, curr),
		"variable_pending_refunds_minor":       fv.VariablePendingRefundsMinor,
		"variable_pending_refunds_formatted":   formatMCPMoney(fv.VariablePendingRefundsMinor, curr),
	}
}

func formatMCPInsights(ins *SpendingInsightsDTO, curr string) map[string]any {
	if ins == nil {
		return nil
	}
	out := make(map[string]any)
	if ins.PriorPeriodLabel != "" {
		out["prior_period_label"] = ins.PriorPeriodLabel
	}
	if len(ins.CategoryMovers) > 0 {
		movers := make([]map[string]any, 0, len(ins.CategoryMovers))
		for _, m := range ins.CategoryMovers {
			entry := map[string]any{
				"category":              m.Category,
				"current_net_minor":     m.CurrentNetMinor,
				"current_net_formatted": formatMCPMoney(m.CurrentNetMinor, curr),
				"prior_net_minor":       m.PriorNetMinor,
				"prior_net_formatted":   formatMCPMoney(m.PriorNetMinor, curr),
				"delta_minor":           m.DeltaMinor,
				"delta_formatted":       formatMCPSignedMoney(m.DeltaMinor, curr),
			}
			if m.DeltaPct != nil {
				entry["delta_pct"] = *m.DeltaPct
			}
			movers = append(movers, entry)
		}
		out["category_movers"] = movers
	}
	if ins.Pace != nil {
		p := ins.Pace
		out["pace"] = map[string]any{
			"days_elapsed":            p.DaysElapsed,
			"days_in_month":           p.DaysInMonth,
			"daily_avg_minor":         p.DailyAvgMinor,
			"daily_avg_formatted":     formatMCPMoney(p.DailyAvgMinor, curr),
			"projected_net_minor":     p.ProjectedNetMinor,
			"projected_net_formatted": formatMCPMoney(p.ProjectedNetMinor, curr),
			"rolling_avg_minor":       p.RollingAvgMinor,
			"rolling_avg_formatted":   formatMCPMoney(p.RollingAvgMinor, curr),
			"rolling_avg_months":      p.RollingAvgMonths,
			"delta_vs_avg_minor":      p.DeltaVsAvgMinor,
			"delta_vs_avg_formatted":  formatMCPSignedMoney(p.DeltaVsAvgMinor, curr),
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func formatMCPTrendBuckets(buckets []SpendingTrendBucketDTO, curr string) []map[string]any {
	out := make([]map[string]any, 0, len(buckets))
	for _, b := range buckets {
		// Deliberately exclude by_category_net from MCP trend buckets.
		out = append(out, map[string]any{
			"key":                     b.Key,
			"label":                   b.Label,
			"full_label":              b.FullLabel,
			"granularity":             b.Granularity,
			"gross_spend_minor":       b.GrossSpendMinor,
			"confirmed_refunds_minor": b.ConfirmedRefundsMinor,
			"net_spend_minor":         b.NetSpendMinor,
			"net_spend_formatted":     formatMCPMoney(b.NetSpendMinor, curr),
			"pending_refunds_minor":   b.PendingRefundsMinor,
			"is_active":               b.IsActive,
		})
	}
	return out
}

type mcpByPayeeAggEntry struct {
	key           string
	gross         int64
	confirmed     int64
	pending       int64
	visitCount    int
	refundCount   int
	hasExpense    bool
	minExp        int64
	maxExp        int64
	hasRecurring  bool
	expPayeeNames map[string]int
	expDescNames  map[string]int
	refPayeeNames map[string]int
	refDescNames  map[string]int
}

func (e *mcpByPayeeAggEntry) displayName() string {
	if len(e.expPayeeNames) > 0 {
		return pickPreferredMerchantName(e.expPayeeNames)
	}
	if len(e.expDescNames) > 0 {
		return pickPreferredMerchantName(e.expDescNames)
	}
	if len(e.refPayeeNames) > 0 {
		return pickPreferredMerchantName(e.refPayeeNames)
	}
	if len(e.refDescNames) > 0 {
		return pickPreferredMerchantName(e.refDescNames)
	}
	return unknownMerchantDisplayName
}

func aggregateMCPByPayee(
	group sqlc.Group,
	exps []sqlc.Expense,
	itemsByExp map[string][]sqlc.ExpenseItem,
	splitsByExp map[string][]sqlc.ExpenseSplit,
	refunds []sqlc.Refund,
	opts SpendingAggregationOptions,
	win *mcpVisibilityWindow,
	curr string,
) ([]map[string]any, int, int) {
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

	expByID := make(map[string]sqlc.Expense, len(exps))
	expVisibleByID := make(map[string]bool, len(exps))
	for _, exp := range exps {
		expByID[exp.ID] = exp
		if exp.DeletedAt.Valid {
			expVisibleByID[exp.ID] = false
			continue
		}
		expVisibleByID[exp.ID] = win.IsExpenseVisible(exp, splitsByExp[exp.ID])
	}

	agg := make(map[string]*mcpByPayeeAggEntry)
	ensure := func(key string) *mcpByPayeeAggEntry {
		e, ok := agg[key]
		if !ok {
			e = &mcpByPayeeAggEntry{key: key}
			agg[key] = e
		}
		return e
	}

	hiddenExpenseCount := 0
	filterCategories := ledger.NormalizeSpendingCategoryFilters(opts.FilterCategories, opts.FilterCategory)
	excludeCategories := ledger.NormalizeSpendingCategoryFilters(opts.ExcludeCategories, "")
	filterTags := ledger.NormalizeSpendingTagFilters(opts.FilterTags, opts.FilterTag)
	excludeTags := ledger.NormalizeSpendingTagFilters(opts.ExcludeTags, "")
	hasCatFilter := len(filterCategories) > 0 || len(excludeCategories) > 0
	for _, exp := range exps {
		if exp.DeletedAt.Valid || !opts.Period.MatchesDate(exp.ExpenseDate) {
			continue
		}
		if opts.ExcludePersonal && isPersonalSpendingExpense(exp, opts.OwedByExp[exp.ID]) {
			continue
		}
		contrib, ok := resolveExpenseContribution(exp, itemsByExp[exp.ID], opts, canonicalCat)
		if !ok {
			continue
		}
		if !ledger.MatchesSpendingTagFiltersWithExcludes(contrib.tags, filterTags, opts.FilterUntagged, excludeTags, opts.ExcludeUntagged) ||
			!ledger.MatchesAnySpendingCategorySliceWithExcludes(contrib.alloc, filterCategories, excludeCategories) {
			continue
		}
		if !expVisibleByID[exp.ID] {
			hiddenExpenseCount++
			continue
		}

		matchedMinor := contrib.amountMinor
		if hasCatFilter {
			matchedMinor = ledger.MatchedSpendingCategorySliceAmountWithExcludes(contrib.alloc, filterCategories, excludeCategories)
		}
		mKey, mDisplay, mFromPayee := resolveMerchantIdentity(exp.Payee, exp.Description)
		entry := ensure(mKey)
		entry.gross += matchedMinor
		entry.visitCount++
		if !entry.hasExpense {
			entry.minExp = matchedMinor
			entry.maxExp = matchedMinor
			entry.hasExpense = true
		} else {
			if matchedMinor < entry.minExp {
				entry.minExp = matchedMinor
			}
			if matchedMinor > entry.maxExp {
				entry.maxExp = matchedMinor
			}
		}
		if isRecurringExpense(exp) {
			entry.hasRecurring = true
		}
		if mFromPayee {
			recordMerchantName(&entry.expPayeeNames, mDisplay)
		} else {
			recordMerchantName(&entry.expDescNames, mDisplay)
		}
	}

	for _, r := range refunds {
		if r.DeletedAt.Valid || !opts.Period.MatchesDate(r.RefundDate) {
			continue
		}
		if r.Status != string(ledger.RefundConfirmed) && r.Status != string(ledger.RefundPending) {
			continue
		}
		if !win.IsRefundVisible(r, nil) {
			continue
		}

		// Never read payee, description, category, tags, or items from an out-of-window or deleted parent.
		parent, hasParent := expByID[r.ExpenseID]
		parentVisible := hasParent && !parent.DeletedAt.Valid && expVisibleByID[r.ExpenseID]
		if !parentVisible && (len(excludeCategories) > 0 || len(excludeTags) > 0 || opts.ExcludeUntagged) {
			continue
		}
		if opts.ExcludePersonal && parentVisible && isPersonalSpendingExpense(parent, opts.OwedByExp[parent.ID]) {
			continue
		}
		var parentArg sqlc.Expense
		var parentItems []sqlc.ExpenseItem
		if parentVisible {
			parentArg = parent
			parentItems = itemsByExp[r.ExpenseID]
		}
		contrib, ok := resolveRefundContribution(r, parentArg, parentVisible, parentItems, opts, canonicalCat)
		if !ok {
			continue
		}
		if !ledger.MatchesSpendingTagFiltersWithExcludes(contrib.tags, filterTags, opts.FilterUntagged, excludeTags, opts.ExcludeUntagged) ||
			!ledger.MatchesAnySpendingCategorySliceWithExcludes(contrib.alloc, filterCategories, excludeCategories) {
			continue
		}

		matchedMinor := contrib.amountMinor
		if hasCatFilter {
			matchedMinor = ledger.MatchedSpendingCategorySliceAmountWithExcludes(contrib.alloc, filterCategories, excludeCategories)
		}
		var mKey, mDisplay string
		var mFromPayee bool
		if parentVisible {
			mKey, mDisplay, mFromPayee = resolveMerchantIdentity(parent.Payee, parent.Description)
		} else {
			mKey, mDisplay, mFromPayee = resolveMerchantIdentity("", r.Description)
		}

		entry := ensure(mKey)
		if r.Status == string(ledger.RefundConfirmed) {
			entry.confirmed += matchedMinor
		} else {
			entry.pending += matchedMinor
		}
		entry.refundCount++
		if mFromPayee {
			recordMerchantName(&entry.refPayeeNames, mDisplay)
		} else {
			recordMerchantName(&entry.refDescNames, mDisplay)
		}
	}

	type sortedRow struct {
		entry *mcpByPayeeAggEntry
		net   int64
	}
	rows := make([]sortedRow, 0, len(agg))
	for _, e := range agg {
		rows = append(rows, sortedRow{entry: e, net: e.gross - e.confirmed})
	}
	slices.SortFunc(rows, func(a, b sortedRow) int {
		if a.net != b.net {
			if a.net > b.net {
				return -1
			}
			return 1
		}
		if a.entry.visitCount != b.entry.visitCount {
			return b.entry.visitCount - a.entry.visitCount
		}
		return strings.Compare(a.entry.key, b.entry.key)
	})

	totalMerchants := len(rows)
	if len(rows) > maxMCPByPayee {
		rows = rows[:maxMCPByPayee]
	}

	out := make([]map[string]any, 0, len(rows))
	for _, sr := range rows {
		e := sr.entry
		var minExp, maxExp, avgExp int64
		if e.visitCount > 0 {
			minExp = e.minExp
			maxExp = e.maxExp
			avgExp = roundHalfAwayFromZeroDiv(e.gross, int64(e.visitCount))
		}
		out = append(out, map[string]any{
			"merchant_key":                e.key,
			"payee":                       e.displayName(),
			"net_spend_minor":             sr.net,
			"net_spend_formatted":         formatMCPMoney(sr.net, curr),
			"gross_spend_minor":           e.gross,
			"gross_spend_formatted":       formatMCPMoney(e.gross, curr),
			"confirmed_refunds_minor":     e.confirmed,
			"confirmed_refunds_formatted": formatMCPMoney(e.confirmed, curr),
			"pending_refunds_minor":       e.pending,
			"pending_refunds_formatted":   formatMCPMoney(e.pending, curr),
			"visit_count":                 e.visitCount,
			"refund_count":                e.refundCount,
			"min_expense_minor":           minExp,
			"min_expense_formatted":       formatMCPMoney(minExp, curr),
			"max_expense_minor":           maxExp,
			"max_expense_formatted":       formatMCPMoney(maxExp, curr),
			"avg_expense_minor":           avgExp,
			"avg_expense_formatted":       formatMCPMoney(avgExp, curr),
			"has_recurring":               e.hasRecurring,
		})
	}
	return out, hiddenExpenseCount, totalMerchants
}

func (s *server) mcpGetSpendingSummary(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetSpendingSummaryInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}

	now := time.Now().UTC()
	period, err := resolveMCPSpendingPeriod(in, now)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	scope, err := parseSpendingScope(in.Scope)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	filterCategories, err := validateSpendingCategoryFilters(in.Categories, in.Category)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	filterTags, err := validateSpendingTagFilters(in.Tags, in.Tag)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	excludeCategories, err := validateSpendingCategoryFilters(in.ExcludeCategories, "")
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	excludeTags, err := validateSpendingTagFilters(in.ExcludeTags, "")
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}

	var payload map[string]any
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		curr := strings.TrimSpace(group.Currency)
		if curr == "" {
			curr = ledger.DefaultCurrency
		}

		exps, err := q.ListGroupExpenses(ctx, group.ID)
		if err != nil {
			return err
		}
		itemRows, err := q.ListGroupExpenseItems(ctx, group.ID)
		if err != nil {
			return err
		}
		itemsByExp := groupItemsByExpense(itemRows)
		refunds, err := q.ListGroupRefunds(ctx, group.ID)
		if err != nil {
			return err
		}
		splitRows, err := q.ListGroupExpenseSplits(ctx, group.ID)
		if err != nil {
			return err
		}
		owedByExp := buildOwedByExpense(splitRows)

		var involvement *spendingInvolvementFilter
		if in.InvolvedOnly && scope != SpendingScopeMyShare {
			involvement = &spendingInvolvementFilter{
				CallerID:  caller.ID,
				OwedByExp: owedByExp,
			}
		}

		opts := SpendingAggregationOptions{
			Period:             period,
			Scope:              scope,
			CallerID:           caller.ID,
			OwedByExp:          owedByExp,
			Involvement:        involvement,
			FilterCategories:   filterCategories,
			FilterTags:         filterTags,
			FilterUntagged:     in.Untagged,
			ExcludeCategories:  excludeCategories,
			ExcludeTags:        excludeTags,
			ExcludeUntagged:    in.ExcludeUntagged,
			ExcludePersonal:    in.SharedOnly,
			IncludeItems:       false,
			IncludeTrends:      true,
			SkipWrappedMembers: true,
			TrendMonths:        3,
			Now:                now,
		}
		sum := aggregateSpendingFromRows(group, exps, itemsByExp, refunds, opts)

		myShareMinor := sum.NetSpendMinor
		if scope == SpendingScopeGroup {
			myOpts := opts
			myOpts.Scope = SpendingScopeMyShare
			myOpts.Involvement = nil
			myOpts.IncludeTrends = false
			mySum := aggregateSpendingFromRows(group, exps, itemsByExp, refunds, myOpts)
			myShareMinor = mySum.NetSpendMinor
		}

		payload = map[string]any{
			"group_id":                    sum.GroupID,
			"group_name":                  group.Name,
			"currency":                    curr,
			"period":                      sum.Period,
			"period_label":                sum.PeriodLabel,
			"from_date":                   sum.FromDate,
			"to_date":                     sum.ToDate,
			"scope":                       sum.Scope,
			"active_category":             sum.ActiveCategory,
			"active_tag":                  sum.ActiveTag,
			"active_untagged":             sum.ActiveUntagged,
			"involved_only":               sum.InvolvedOnly,
			"shared_only":                 sum.SharedOnly,
			"available_categories":        sum.AvailableCategories,
			"available_tags":              sum.AvailableTags,
			"has_untagged":                sum.HasUntagged,
			"gross_spend_minor":           sum.GrossSpendMinor,
			"gross_spend_formatted":       formatMCPMoney(sum.GrossSpendMinor, curr),
			"confirmed_refunds_minor":     sum.ConfirmedRefundsMinor,
			"confirmed_refunds_formatted": formatMCPMoney(sum.ConfirmedRefundsMinor, curr),
			"net_spend_minor":             sum.NetSpendMinor,
			"net_spend_formatted":         formatMCPMoney(sum.NetSpendMinor, curr),
			"pending_refunds_minor":       sum.PendingRefundsMinor,
			"pending_refunds_formatted":   formatMCPMoney(sum.PendingRefundsMinor, curr),
			"my_share_minor":              myShareMinor,
			"my_share_formatted":          formatMCPMoney(myShareMinor, curr),
			"shared_vs_personal":          formatMCPSharedPersonal(sum.SharedVsPersonal, curr),
			"fixed_vs_variable":           formatMCPFixedVariable(sum.FixedVsVariable, curr),
			"by_category":                 formatMCPCategorySpendingWithDeltas(sum.ByCategory, curr),
			"by_tag":                      formatMCPTagSpending(sum.ByTag, curr),
			"trends":                      formatMCPTrendBuckets(sum.Trends, curr),
			"history_limit_applied":       false,
			"url":                         mcpSpendingSummaryURL(s.publicURL, group.ID, period, scope, sum.ActiveCategories, sum.ActiveTags, sum.ExcludedCategories, sum.ExcludedTags, sum.ActiveUntagged, sum.ExcludedUntagged, sum.InvolvedOnly, sum.SharedOnly),
		}
		if len(sum.ActiveCategories) > 0 {
			payload["active_categories"] = sum.ActiveCategories
		}
		if len(sum.ActiveTags) > 0 {
			payload["active_tags"] = sum.ActiveTags
		}
		if len(sum.ExcludedCategories) > 0 {
			payload["excluded_categories"] = sum.ExcludedCategories
		}
		if len(sum.ExcludedTags) > 0 {
			payload["excluded_tags"] = sum.ExcludedTags
		}
		if sum.ExcludedUntagged {
			payload["excluded_untagged"] = true
		}
		if sum.RollingDays > 0 {
			payload["rolling_days"] = sum.RollingDays
		}
		if ins := formatMCPInsights(sum.Insights, curr); ins != nil {
			payload["insights"] = ins
		}

		if in.IncludeByPayee {
			win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
			if err != nil {
				return err
			}
			splitsByExp := make(map[string][]sqlc.ExpenseSplit, len(exps))
			for _, sp := range splitRows {
				splitsByExp[sp.ExpenseID] = append(splitsByExp[sp.ExpenseID], sp)
			}
			byPayee, hiddenCount, totalMerchants := aggregateMCPByPayee(group, exps, itemsByExp, splitsByExp, refunds, opts, win, curr)
			payload["by_payee"] = byPayee
			payload["by_payee_window_applied"] = true
			payload["by_payee_hidden_expense_count"] = hiddenCount
			payload["by_payee_total_merchants"] = totalMerchants
			payload["mcp_window"] = win.Meta()
		}
		return nil
	})
	if err != nil {
		return mapMCPTxError(err, "mcp get_spending_summary failed", "failed to load spending summary")
	}

	return mcpJSONResult(payload)
}

// ---------------------------------------------------------------------------
// 14. get_group_budgets
// ---------------------------------------------------------------------------

type mcpGetGroupBudgetsInput struct {
	GroupID string `json:"group_id" jsonschema:"Group identifier."`
	Month   string `json:"month,omitempty" jsonschema:"Optional YYYY-MM month (defaults to current UTC month)."`
}

func formatMCPBudgetRow(row BudgetStatusRowDTO, curr string) map[string]any {
	return map[string]any{
		"scope_key":            row.ScopeKey,
		"category":             row.Category,
		"target_minor":         row.TargetMinor,
		"target_formatted":     formatMCPMoney(row.TargetMinor, curr),
		"spent_minor":          row.SpentMinor,
		"spent_formatted":      formatMCPMoney(row.SpentMinor, curr),
		"remaining_minor":      row.RemainingMinor,
		"remaining_formatted":  formatMCPMoney(row.RemainingMinor, curr),
		"used_pct":             row.UsedPct,
		"pace_delta_minor":     row.PaceDeltaMinor,
		"pace_delta_formatted": formatMCPMoney(row.PaceDeltaMinor, curr),
		"status":               row.Status,
		"alerts_enabled":       row.AlertsEnabled,
	}
}

func (s *server) mcpGetGroupBudgets(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetGroupBudgetsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	now := time.Now().UTC()
	period, err := parseSpendingPeriod(string(SpendingPeriodMonth), strings.TrimSpace(in.Month), "", "", "", "", now)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}

	var status GroupBudgetsStatusDTO
	var groupName string
	err = s.runReadTx(ctx, func(txCtx context.Context, q *sqlc.Queries) error {
		_, group, err := s.requireGroupMemberTx(txCtx, q, groupID)
		if err != nil {
			return err
		}
		groupName = group.Name
		status, err = s.computeGroupBudgetsStatusTx(txCtx, q, group, period, now)
		return err
	})
	if err != nil {
		return mapMCPTxError(err, "mcp get_group_budgets failed", "failed to load group budgets")
	}

	categories := make([]map[string]any, 0, len(status.Categories))
	for _, row := range status.Categories {
		categories = append(categories, formatMCPBudgetRow(row, status.Currency))
	}
	payload := map[string]any{
		"group_id":             status.GroupID,
		"group_name":           groupName,
		"currency":             status.Currency,
		"month":                status.Month,
		"days_in_month":        status.DaysInMonth,
		"elapsed_days":         status.ElapsedDays,
		"is_current_month":     status.IsCurrentMonth,
		"pace_pct":             status.PacePct,
		"has_budgets":          status.HasBudgets,
		"categories":           categories,
		"available_categories": status.AvailableCategories,
	}
	if status.Overall != nil {
		payload["overall"] = formatMCPBudgetRow(*status.Overall, status.Currency)
	}
	if s.publicURL != "" {
		payload["url"] = strings.TrimRight(s.publicURL, "/") + groupSpendingURL(status.GroupID)
	}
	return mcpJSONResult(payload)
}
