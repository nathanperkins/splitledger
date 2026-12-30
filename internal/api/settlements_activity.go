package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

var (
	activityMonthPattern = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`)

	validActivityCategories = map[string]struct{}{
		"expenses":    {},
		"refunds":     {},
		"settlements": {},
		"recurring":   {},
		"imports":     {},
		"group":       {},
		"comments":    {},
		"other":       {},
	}

	activityGroupActions = map[string]struct{}{
		"group_updated":         {},
		"default_split_updated": {},
		"invite_created":        {},
		"member_joined":         {},
		"member_merged":         {},
	}

	activityExpenseActions = map[string]struct{}{
		"created":     {},
		"edited":      {},
		"bulk_edited": {},
		"deleted":     {},
		"restored":    {},
		"replaced":    {},
	}

	activitySafeSearchKeys = []string{
		"payee",
		"description",
		"note",
		"category",
		"filename_hint",
		"source",
		"method",
		"from_name",
		"to_name",
		"paid_by_name",
		"received_by_name",
		"stub_name",
		"target_name",
		"name",
		"adjustment_detail",
		"recurring_rule_title",
		"changes_summary",
	}

	activitySafeSearchArrayKeys = []string{"tags", "tags_add", "tags_remove", "tags_replace", "metadata_remove", "categories"}
)

func classifyActivityCategory(entityType, action string) string {
	act := strings.ToLower(strings.TrimSpace(action))
	et := strings.ToLower(strings.TrimSpace(entityType))
	if act == "comment" {
		return "comments"
	}
	if et == "refund" || strings.HasPrefix(act, "refund_") {
		return "refunds"
	}
	if et == "recurring" || strings.HasPrefix(act, "recurring_") {
		return "recurring"
	}
	if et == "settlement" || act == "settled" {
		return "settlements"
	}
	if et == "import_batch" || act == "imported" {
		return "imports"
	}
	if et == "group" {
		return "group"
	}
	if _, ok := activityGroupActions[act]; ok {
		return "group"
	}
	if et == "expense" {
		return "expenses"
	}
	if _, ok := activityExpenseActions[act]; ok {
		return "expenses"
	}
	return "other"
}

func appendSafeActivityJSONSearchParts(rawJSON string, parts *[]string) {
	trimmed := strings.TrimSpace(rawJSON)
	if trimmed == "" {
		return
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil || parsed == nil {
		return
	}
	for _, key := range activitySafeSearchKeys {
		if val, ok := parsed[key].(string); ok {
			if s := strings.TrimSpace(val); s != "" {
				*parts = append(*parts, strings.ToLower(s))
			}
		}
	}
	for _, key := range activitySafeSearchArrayKeys {
		arr, ok := parsed[key].([]any)
		if !ok {
			continue
		}
		for _, item := range arr {
			if s, ok := item.(string); ok {
				if trimmedItem := strings.TrimSpace(s); trimmedItem != "" {
					*parts = append(*parts, strings.ToLower(trimmedItem))
				}
			}
		}
	}
}

func activityMatchesQuery(l sqlc.ActivityLog, actorName, qLower string) bool {
	if qLower == "" {
		return true
	}
	parts := make([]string, 0, 8)
	if l.Summary != "" {
		parts = append(parts, strings.ToLower(l.Summary))
	}
	if actorName != "" {
		parts = append(parts, strings.ToLower(actorName))
	}
	if l.Action != "" {
		parts = append(parts, strings.ToLower(strings.ReplaceAll(l.Action, "_", " ")))
	}
	if l.OauthClientName.Valid && strings.TrimSpace(l.OauthClientName.String) != "" {
		parts = append(parts, strings.ToLower(strings.TrimSpace(l.OauthClientName.String)))
	}
	if l.AfterJson.Valid {
		appendSafeActivityJSONSearchParts(l.AfterJson.String, &parts)
	}
	if l.BeforeJson.Valid {
		appendSafeActivityJSONSearchParts(l.BeforeJson.String, &parts)
	}
	for _, p := range parts {
		if strings.Contains(p, qLower) {
			return true
		}
	}
	return false
}

func activityYearMonth(createdAt string, loc *time.Location) string {
	trimmed := strings.TrimSpace(createdAt)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) == 10 && trimmed[4] == '-' && trimmed[7] == '-' {
		return trimmed[:7]
	}
	if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return t.In(loc).Format("2006-01")
	}
	if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return t.In(loc).Format("2006-01")
	}
	if len(trimmed) >= 7 && activityMonthPattern.MatchString(trimmed[:7]) {
		return trimmed[:7]
	}
	return ""
}

func parseActivityParams(in *getActivityInput) (
	limit int,
	beforeCreatedAt string,
	beforeID string,
	qLower string,
	category string,
	actorUserID string,
	month string,
	source string,
	loc *time.Location,
	err error,
) {
	limit = in.Limit
	if limit == 0 {
		limit = defaultActivityLimit
	} else if limit < 0 || limit > maxActivityLimit {
		return 0, "", "", "", "", "", "", "", nil, fmt.Errorf("limit must be between 1 and %d", maxActivityLimit)
	}

	beforeCreatedAt = strings.TrimSpace(in.BeforeCreatedAt)
	beforeID = strings.TrimSpace(in.BeforeID)
	if (beforeCreatedAt == "") != (beforeID == "") {
		return 0, "", "", "", "", "", "", "", nil, errors.New("before_created_at and before_id must be provided together")
	}
	if beforeCreatedAt != "" {
		parsed, err := time.Parse(time.RFC3339Nano, beforeCreatedAt)
		if err != nil {
			parsed, err = time.Parse(time.RFC3339, beforeCreatedAt)
			if err != nil {
				return 0, "", "", "", "", "", "", "", nil, errors.New("before_created_at must be a valid RFC3339 timestamp")
			}
		}
		beforeCreatedAt = parsed.UTC().Format(db.FixedWidthRFC3339Layout)
	}

	qLower = strings.ToLower(strings.TrimSpace(in.Q))

	category = strings.ToLower(strings.TrimSpace(in.Category))
	if category == "all" {
		category = ""
	}
	if category != "" {
		if _, ok := validActivityCategories[category]; !ok {
			return 0, "", "", "", "", "", "", "", nil, fmt.Errorf("invalid category %q", category)
		}
	}

	actorUserID = strings.TrimSpace(in.ActorUserID)
	if actorUserID == "all" {
		actorUserID = ""
	}

	month = strings.TrimSpace(in.Month)
	if month == "all" {
		month = ""
	}
	if month != "" && !activityMonthPattern.MatchString(month) {
		return 0, "", "", "", "", "", "", "", nil, errors.New("month must be in YYYY-MM format")
	}

	source = strings.ToLower(strings.TrimSpace(in.Source))
	if source == "all" {
		source = ""
	}
	if source != "" {
		if _, ok := validActivitySources[source]; !ok {
			return 0, "", "", "", "", "", "", "", nil, fmt.Errorf("invalid source %q", source)
		}
	}

	tz := strings.TrimSpace(in.TZ)
	if tz == "" {
		loc = time.UTC
	} else if strings.EqualFold(tz, "local") {
		return 0, "", "", "", "", "", "", "", nil, fmt.Errorf("invalid timezone %q", tz)
	} else {
		loc, err = time.LoadLocation(tz)
		if err != nil {
			return 0, "", "", "", "", "", "", "", nil, fmt.Errorf("invalid timezone %q", tz)
		}
	}

	return limit, beforeCreatedAt, beforeID, qLower, category, actorUserID, month, source, loc, nil
}

func buildActivityActorOptions(members groupMembersData, historicalActorIDs map[string]struct{}) []ActivityActorOptionDTO {
	byID := make(map[string]ActivityActorOptionDTO, len(members.IDs)+len(historicalActorIDs))
	for _, id := range members.IDs {
		m := members.ByID[id]
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = id
		}
		byID[id] = ActivityActorOptionDTO{
			ID:           id,
			Name:         name,
			IsHistorical: false,
		}
	}
	for id := range historicalActorIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		if _, exists := byID[trimmed]; exists {
			continue
		}
		name := strings.TrimSpace(members.Names[trimmed])
		if name == "" {
			name = trimmed
		}
		byID[trimmed] = ActivityActorOptionDTO{
			ID:           trimmed,
			Name:         name,
			IsHistorical: true,
		}
	}
	out := make([]ActivityActorOptionDTO, 0, len(byID))
	for _, opt := range byID {
		out = append(out, opt)
	}
	slices.SortFunc(out, func(a, b ActivityActorOptionDTO) int {
		na := strings.ToLower(a.Name)
		nb := strings.ToLower(b.Name)
		if na != nb {
			return strings.Compare(na, nb)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (s *server) handleGetActivity(ctx context.Context, in *getActivityInput) (*activityOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	limit, beforeCreatedAt, beforeID, qLower, category, actorUserID, month, source, loc, err := parseActivityParams(in)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}

	hasFilter := qLower != "" || category != "" || actorUserID != "" || month != "" || source != ""

	var (
		activities          []ActivityLogDTO
		hasMore             bool
		nextBeforeCreatedAt string
		nextBeforeID        string
		totalCount          int
		actorOptions        []ActivityActorOptionDTO
		monthOptions        []string
		hasOtherCategory    bool
	)
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		_, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		// Batch-resolve names for all activity actors (including former members) before filtering.
		actorNameRows, err := q.ListGroupActivityActorNames(ctx, group.ID)
		if err != nil {
			return err
		}
		for _, row := range actorNameRows {
			if strings.TrimSpace(members.Names[row.ID]) == "" && strings.TrimSpace(row.Name) != "" {
				members.Names[row.ID] = strings.TrimSpace(row.Name)
			}
		}

		historicalActorIDs := make(map[string]struct{})
		monthSet := make(map[string]struct{})
		var pageLogs []sqlc.ActivityLog

		if !hasFilter {
			metaRows, err := q.ListGroupActivityMeta(ctx, group.ID)
			if err != nil {
				return err
			}
			totalCount = len(metaRows)
			for _, m := range metaRows {
				if m.ActorUserID != "" {
					historicalActorIDs[m.ActorUserID] = struct{}{}
				}
				if ym := activityYearMonth(m.CreatedAt, loc); ym != "" {
					monthSet[ym] = struct{}{}
				}
				if !hasOtherCategory && classifyActivityCategory(m.EntityType, m.Action) == "other" {
					hasOtherCategory = true
				}
			}

			rows, err := q.ListGroupActivityLogsPage(ctx, sqlc.ListGroupActivityLogsPageParams{
				GroupID:         group.ID,
				BeforeCreatedAt: beforeCreatedAt,
				BeforeID:        beforeID,
				LimitRows:       int64(limit + 1),
			})
			if err != nil {
				return err
			}
			if len(rows) > limit {
				hasMore = true
				pageLogs = rows[:limit]
			} else {
				pageLogs = rows
			}
		} else {
			allLogs, err := q.ListGroupActivityLogsByCreatedDescIDDesc(ctx, group.ID)
			if err != nil {
				return err
			}
			for _, l := range allLogs {
				if l.ActorUserID != "" {
					historicalActorIDs[l.ActorUserID] = struct{}{}
				}
				ym := activityYearMonth(l.CreatedAt, loc)
				if ym != "" {
					monthSet[ym] = struct{}{}
				}
				cat := classifyActivityCategory(l.EntityType, l.Action)
				if cat == "other" {
					hasOtherCategory = true
				}

				if category != "" && cat != category {
					continue
				}
				if actorUserID != "" && l.ActorUserID != actorUserID {
					continue
				}
				if month != "" && ym != month {
					continue
				}
				if source != "" && !activityLogMatchesSource(l.Source, source) {
					continue
				}
				if qLower != "" && !activityMatchesQuery(l, members.Names[l.ActorUserID], qLower) {
					continue
				}
				totalCount++

				if beforeCreatedAt != "" {
					if l.CreatedAt > beforeCreatedAt || (l.CreatedAt == beforeCreatedAt && l.ID >= beforeID) {
						continue
					}
				}
				if len(pageLogs) < limit {
					pageLogs = append(pageLogs, l)
				} else {
					hasMore = true
				}
			}
		}

		// Populate dropdown options across all historical activity logs.
		actorOptions = buildActivityActorOptions(members, historicalActorIDs)
		monthOptions = make([]string, 0, len(monthSet))
		for ym := range monthSet {
			monthOptions = append(monthOptions, ym)
		}
		slices.SortFunc(monthOptions, func(a, b string) int {
			return strings.Compare(b, a)
		})

		// Query deleted_at only for restorable expense/refund IDs actually present on this page.
		expIDSet := make(map[string]struct{})
		refundIDSet := make(map[string]struct{})
		parsedRefundIDs := make(map[string]string)
		for _, l := range pageLogs {
			if l.EntityType == "expense" && l.Action == "deleted" && l.EntityID != "" {
				expIDSet[l.EntityID] = struct{}{}
			} else if l.Action == "refund_deleted" && l.AfterJson.Valid && l.AfterJson.String != "" {
				var rs refundAuditState
				if json.Unmarshal([]byte(l.AfterJson.String), &rs) == nil && rs.RefundID != "" {
					refundIDSet[rs.RefundID] = struct{}{}
					parsedRefundIDs[l.ID] = rs.RefundID
				}
			}
		}
		isDeletedExp := make(map[string]bool, len(expIDSet))
		if len(expIDSet) > 0 {
			expIDs := make([]string, 0, len(expIDSet))
			for id := range expIDSet {
				expIDs = append(expIDs, id)
			}
			expFlags, err := q.ListDeletedFlagsForExpenses(ctx, sqlc.ListDeletedFlagsForExpensesParams{
				GroupID: group.ID,
				Ids:     expIDs,
			})
			if err != nil {
				return err
			}
			for _, f := range expFlags {
				isDeletedExp[f.ID] = f.DeletedAt.Valid
			}
		}
		isDeletedRefund := make(map[string]bool, len(refundIDSet))
		if len(refundIDSet) > 0 {
			refundIDs := make([]string, 0, len(refundIDSet))
			for id := range refundIDSet {
				refundIDs = append(refundIDs, id)
			}
			refFlags, err := q.ListDeletedFlagsForRefunds(ctx, sqlc.ListDeletedFlagsForRefundsParams{
				GroupID: group.ID,
				Ids:     refundIDs,
			})
			if err != nil {
				return err
			}
			for _, f := range refFlags {
				isDeletedRefund[f.ID] = f.DeletedAt.Valid
			}
		}

		activities = make([]ActivityLogDTO, 0, len(pageLogs))
		for _, l := range pageLogs {
			var beforeStr, afterStr string
			if l.BeforeJson.Valid {
				beforeStr = l.BeforeJson.String
			}
			if l.AfterJson.Valid {
				afterStr = l.AfterJson.String
			}
			canRestore := l.EntityType == "expense" && l.Action == "deleted" && isDeletedExp[l.EntityID]
			if !canRestore && l.Action == "refund_deleted" {
				if refID, ok := parsedRefundIDs[l.ID]; ok && isDeletedRefund[refID] {
					canRestore = true
				}
			}
			activities = append(activities, ActivityLogDTO{
				ID:              l.ID,
				GroupID:         l.GroupID,
				EntityType:      l.EntityType,
				EntityID:        l.EntityID,
				Action:          l.Action,
				ActorUserID:     l.ActorUserID,
				ActorName:       members.Names[l.ActorUserID],
				Source:          nullStringValue(l.Source),
				OAuthClientName: nullStringValue(l.OauthClientName),
				Summary:         l.Summary,
				BeforeJSON:      beforeStr,
				AfterJSON:       afterStr,
				CanRestore:      canRestore,
				CreatedAt:       l.CreatedAt,
			})
		}
		if hasMore && len(activities) > 0 {
			last := activities[len(activities)-1]
			nextBeforeCreatedAt = last.CreatedAt
			nextBeforeID = last.ID
		}
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "get activity failed", "failed to load activity log")
	}

	out := &activityOutput{}
	out.Body.Activities = activities
	out.Body.HasMore = hasMore
	out.Body.NextBeforeCreatedAt = nextBeforeCreatedAt
	out.Body.NextBeforeID = nextBeforeID
	out.Body.TotalCount = totalCount
	out.Body.ActorOptions = actorOptions
	out.Body.MonthOptions = monthOptions
	out.Body.HasOtherCategory = hasOtherCategory
	return out, nil
}
