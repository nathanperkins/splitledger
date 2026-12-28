package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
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
				if act == "recurring_linked" || act == "recurring_unlinked" {
					ids, ok := extractExpenseIDsFromActivityJSON(l.AfterJson.String)
					if !ok {
						return false
					}
					for _, eid := range ids {
						if !expVisibleByID[eid] {
							return false
						}
					}
				} else if act == "recurring_created" {
					if ids, ok := extractExpenseIDsFromActivityJSON(l.AfterJson.String); ok {
						for _, eid := range ids {
							if !expVisibleByID[eid] {
								return false
							}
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
		var statusErr interface{ GetStatus() int }
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp list_activity_events failed: %v", err)
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to list activity events")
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
		tagCounts := make(map[string]int)
		metaKeyCounts := make(map[string]int)
		type payeeStat struct {
			canonical  string
			count      int
			latestDate string
		}
		payeeStats := make(map[string]*payeeStat)

		for _, exp := range exps {
			if !win.IsExpenseVisible(exp, splitsByExp[exp.ID]) {
				continue
			}
			visibleExps = append(visibleExps, exp)
			for _, tag := range ledger.NormalizeTags(parseTagsJSON(exp.TagsJson)) {
				tagCounts[tag]++
			}
			for key := range parseMetadataJSON(exp.MetadataJson) {
				trimmed := strings.TrimSpace(key)
				if trimmed != "" {
					metaKeyCounts[trimmed]++
				}
			}
			p := strings.TrimSpace(exp.Payee)
			if p != "" {
				key := strings.ToLower(p)
				st, ok := payeeStats[key]
				if !ok {
					st = &payeeStat{canonical: p, latestDate: exp.ExpenseDate}
					payeeStats[key] = st
				}
				st.count++
				if exp.ExpenseDate > st.latestDate {
					st.latestDate = exp.ExpenseDate
					st.canonical = p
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

		payeeList := make([]*payeeStat, 0, len(payeeStats))
		for _, st := range payeeStats {
			payeeList = append(payeeList, st)
		}
		slices.SortFunc(payeeList, func(a, b *payeeStat) int {
			if c := cmp.Compare(b.count, a.count); c != 0 {
				return c
			}
			if a.latestDate != b.latestDate {
				return strings.Compare(b.latestDate, a.latestDate)
			}
			return strings.Compare(strings.ToLower(a.canonical), strings.ToLower(b.canonical))
		})
		if len(payeeList) > maxGroupSuggestions {
			payeeList = payeeList[:maxGroupSuggestions]
		}
		payees := make([]string, 0, len(payeeList))
		for _, st := range payeeList {
			payees = append(payees, st.canonical)
		}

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
		var statusErr interface{ GetStatus() int }
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp list_suggestions failed: %v", err)
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to load group suggestions")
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
		var statusErr interface{ GetStatus() int }
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp list_settlements failed: %v", err)
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to list settlements")
	}

	return mcpJSONResult(payload)
}
