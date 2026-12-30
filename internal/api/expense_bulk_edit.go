package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
)

type bulkUpdateExpensesInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	Body    struct {
		ExpenseIDs      []string          `json:"expense_ids" minItems:"1" maxItems:"200" doc:"Expense IDs to update (trimmed, deduplicated, max 200)"`
		Category        *string           `json:"category,omitempty" maxLength:"40" doc:"Optional group category to set on all selected expenses"`
		TagsAdd         []string          `json:"tags_add,omitempty" maxItems:"20" doc:"Optional tags to merge onto existing tags without removing others"`
		TagsRemove      []string          `json:"tags_remove,omitempty" maxItems:"20" doc:"Optional tags to remove from selected expenses"`
		TagsReplace     *[]string         `json:"tags_replace,omitempty" maxItems:"20" doc:"Optional replacement tags list (cannot be combined with tags_add or tags_remove)"`
		MetadataSet     map[string]string `json:"metadata_set,omitempty" doc:"Optional metadata key-value pairs to add or overwrite"`
		MetadataRemove  []string          `json:"metadata_remove,omitempty" maxItems:"30" doc:"Optional metadata keys to remove"`
		RecurringAction *string           `json:"recurring_action,omitempty" enum:"link,unlink" doc:"Optional recurring bill action (link or unlink)"`
		RecurringRuleID *string           `json:"recurring_rule_id,omitempty" maxLength:"128" doc:"Target recurring rule ID (required when recurring_action is link)"`
	}
}

type bulkUpdateExpensesOutput struct {
	Body struct {
		UpdatedCount int      `json:"updated_count"`
		SkippedCount int      `json:"skipped_count"`
		UpdatedIDs   []string `json:"updated_ids"`
	}
}

type bulkEditExpenseItem struct {
	ExpenseID   string `json:"expense_id"`
	Title       string `json:"title"`
	ExpenseDate string `json:"expense_date,omitempty"`
	AmountMinor int64  `json:"amount_minor,omitempty"`
	Currency    string `json:"currency,omitempty"`
}

type bulkEditAuditState struct {
	Count              int                   `json:"count"`
	ChangesSummary     string                `json:"changes_summary"`
	Category           string                `json:"category,omitempty"`
	TagsAdd            []string              `json:"tags_add,omitempty"`
	TagsRemove         []string              `json:"tags_remove,omitempty"`
	TagsReplace        *[]string             `json:"tags_replace,omitempty"`
	MetadataSet        map[string]string     `json:"metadata_set,omitempty"`
	MetadataRemove     []string              `json:"metadata_remove,omitempty"`
	RecurringAction    string                `json:"recurring_action,omitempty"`
	RecurringRuleID    string                `json:"recurring_rule_id,omitempty"`
	RecurringRuleTitle string                `json:"recurring_rule_title,omitempty"`
	Expenses           []bulkEditExpenseItem `json:"expenses"`
}

func registerBulkExpenseRoutes(humaAPI huma.API, s *server) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "bulk-update-expenses",
		Method:      http.MethodPatch,
		Path:        "/api/groups/{groupId}/expenses/bulk",
		Summary:     "Bulk update expense metadata",
		Description: "Atomically applies non-financial updates (category, tags, metadata, recurring bill link) to multiple open or settled expenses without modifying balances, splits, or settlement checkpoints.",
		Tags:        []string{"Expenses"},
	}, s.handleBulkUpdateExpenses)
}

func normalizeBulkTagList(raw []string, fieldName string) ([]string, error) {
	if len(raw) > maxTagsPerExpense {
		return nil, fmt.Errorf("%s cannot exceed %d tags", fieldName, maxTagsPerExpense)
	}
	for _, t := range raw {
		if containsControlChar(t) {
			return nil, fmt.Errorf("%s must not contain control characters", fieldName)
		}
	}
	norm := ledger.NormalizeTags(raw)
	if norm == nil {
		norm = []string{}
	}
	if len(norm) > maxTagsPerExpense {
		return nil, fmt.Errorf("%s cannot exceed %d tags", fieldName, maxTagsPerExpense)
	}
	for _, t := range norm {
		if len(t) > maxTagLength {
			return nil, fmt.Errorf("tag %q exceeds maximum length of %d bytes", t, maxTagLength)
		}
	}
	return norm, nil
}

func normalizeBulkMetadataRemoveKeys(raw []string) ([]string, error) {
	if len(raw) > maxMetadataEntries {
		return nil, fmt.Errorf("metadata_remove cannot exceed %d keys", maxMetadataEntries)
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, k := range raw {
		if containsControlChar(k) {
			return nil, errors.New("metadata_remove keys must not contain control characters")
		}
		trimmed := strings.TrimSpace(k)
		if trimmed == "" {
			continue
		}
		if len(trimmed) > maxMetadataKeyLength {
			return nil, fmt.Errorf("metadata key %q exceeds maximum length of %d bytes", trimmed, maxMetadataKeyLength)
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out, nil
}

func formatHashTagList(tags []string) string {
	parts := make([]string, 0, len(tags))
	for _, t := range tags {
		parts = append(parts, "#"+t)
	}
	return strings.Join(parts, ", ")
}

func buildBulkEditChangesSummary(
	hasCategory bool,
	category string,
	tagsReplace *[]string,
	tagsRemove []string,
	tagsAdd []string,
	metadataRemove []string,
	metadataSet map[string]string,
	recurringAction string,
	recurringRuleTitle string,
) string {
	parts := make([]string, 0, 6)
	if hasCategory {
		parts = append(parts, "category → "+category)
	}
	if tagsReplace != nil {
		if len(*tagsReplace) == 0 {
			parts = append(parts, "cleared tags")
		} else {
			parts = append(parts, "tags → "+formatHashTagList(*tagsReplace))
		}
	} else {
		if len(tagsAdd) > 0 {
			parts = append(parts, "added "+formatHashTagList(tagsAdd))
		}
		if len(tagsRemove) > 0 {
			parts = append(parts, "removed "+formatHashTagList(tagsRemove))
		}
	}
	if len(metadataSet) > 0 {
		keys := make([]string, 0, len(metadataSet))
		for k := range metadataSet {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		parts = append(parts, "set metadata "+strings.Join(keys, ", "))
	}
	if len(metadataRemove) > 0 {
		sorted := slices.Clone(metadataRemove)
		slices.Sort(sorted)
		parts = append(parts, "removed metadata "+strings.Join(sorted, ", "))
	}
	switch recurringAction {
	case "link":
		if recurringRuleTitle != "" {
			parts = append(parts, "linked to "+recurringRuleTitle)
		} else {
			parts = append(parts, "linked recurring bill")
		}
	case "unlink":
		parts = append(parts, "unlinked recurring bill")
	}
	return strings.Join(parts, " · ")
}

type bulkEditRequest struct {
	expenseIDs      []string
	hasCategory     bool
	rawCategory     string
	tagsAdd         []string
	tagsRemove      []string
	tagsReplace     *[]string
	hasTagOp        bool
	removeTagSet    map[string]struct{}
	metadataSet     map[string]string
	metadataRemove  []string
	hasMetaOp       bool
	removeMetaSet   map[string]struct{}
	recurringAction string
	recurringRuleID string
	hasRecurringOp  bool
}

type bulkPendingUpdate struct {
	exp              sqlc.Expense
	existingCategory string
	existingTags     []string
	existingMeta     map[string]string
	nextCategory     string
	nextTags         []string
	nextMeta         map[string]string
	nextRecurring    sql.NullString
	catChanged       bool
	tagsChanged      bool
	metaChanged      bool
	metaFieldsChange bool
	recurringChanged bool
}

func toStringSet(items []string) map[string]struct{} {
	set := make(map[string]struct{}, len(items))
	for _, s := range items {
		set[s] = struct{}{}
	}
	return set
}

func parseBulkUpdateRequest(in *bulkUpdateExpensesInput) (bulkEditRequest, error) {
	expenseIDs, err := normalizeBulkExpenseIDs(in.Body.ExpenseIDs)
	if err != nil {
		return bulkEditRequest{}, huma.Error422UnprocessableEntity(err.Error())
	}
	req := bulkEditRequest{
		expenseIDs:  expenseIDs,
		hasCategory: in.Body.Category != nil,
	}
	if req.hasCategory {
		req.rawCategory = *in.Body.Category
	}

	req.tagsAdd, err = normalizeBulkTagList(in.Body.TagsAdd, "tags_add")
	if err != nil {
		return bulkEditRequest{}, huma.Error422UnprocessableEntity(err.Error())
	}
	req.tagsRemove, err = normalizeBulkTagList(in.Body.TagsRemove, "tags_remove")
	if err != nil {
		return bulkEditRequest{}, huma.Error422UnprocessableEntity(err.Error())
	}
	if in.Body.TagsReplace != nil {
		if len(in.Body.TagsAdd) > 0 || len(in.Body.TagsRemove) > 0 {
			return bulkEditRequest{}, huma.Error422UnprocessableEntity("tags_replace cannot be combined with tags_add or tags_remove")
		}
		normRep, err := normalizeBulkTagList(*in.Body.TagsReplace, "tags_replace")
		if err != nil {
			return bulkEditRequest{}, huma.Error422UnprocessableEntity(err.Error())
		}
		req.tagsReplace = &normRep
	}
	req.hasTagOp = req.tagsReplace != nil || len(req.tagsAdd) > 0 || len(req.tagsRemove) > 0

	if len(in.Body.MetadataSet) > 0 {
		validated, err := validateMetadata(in.Body.MetadataSet)
		if err != nil {
			return bulkEditRequest{}, huma.Error422UnprocessableEntity(err.Error())
		}
		req.metadataSet = validated
	}
	req.metadataRemove, err = normalizeBulkMetadataRemoveKeys(in.Body.MetadataRemove)
	if err != nil {
		return bulkEditRequest{}, huma.Error422UnprocessableEntity(err.Error())
	}
	if len(req.metadataSet) > 0 && len(req.metadataRemove) > 0 {
		var overlap []string
		for _, k := range req.metadataRemove {
			if _, dup := req.metadataSet[k]; dup {
				overlap = append(overlap, k)
			}
		}
		if len(overlap) > 0 {
			slices.Sort(overlap)
			return bulkEditRequest{}, huma.Error422UnprocessableEntity(fmt.Sprintf("metadata keys cannot be both set and removed: %s", strings.Join(overlap, ", ")))
		}
	}
	req.hasMetaOp = len(req.metadataSet) > 0 || len(req.metadataRemove) > 0

	if in.Body.RecurringAction != nil {
		req.recurringAction = strings.TrimSpace(*in.Body.RecurringAction)
		switch req.recurringAction {
		case "link":
			if in.Body.RecurringRuleID == nil || strings.TrimSpace(*in.Body.RecurringRuleID) == "" {
				return bulkEditRequest{}, huma.Error422UnprocessableEntity("recurring_rule_id is required when recurring_action is link")
			}
			req.recurringRuleID = strings.TrimSpace(*in.Body.RecurringRuleID)
		case "unlink":
			if in.Body.RecurringRuleID != nil && strings.TrimSpace(*in.Body.RecurringRuleID) != "" {
				return bulkEditRequest{}, huma.Error422UnprocessableEntity("recurring_rule_id must be omitted when recurring_action is unlink")
			}
		default:
			return bulkEditRequest{}, huma.Error422UnprocessableEntity("recurring_action must be link or unlink")
		}
	} else if in.Body.RecurringRuleID != nil && strings.TrimSpace(*in.Body.RecurringRuleID) != "" {
		return bulkEditRequest{}, huma.Error422UnprocessableEntity("recurring_action is required when recurring_rule_id is provided")
	}
	req.hasRecurringOp = req.recurringAction != ""

	if !req.hasCategory && !req.hasTagOp && !req.hasMetaOp && !req.hasRecurringOp {
		return bulkEditRequest{}, huma.Error422UnprocessableEntity("at least one field to update must be provided")
	}
	req.removeTagSet = toStringSet(req.tagsRemove)
	req.removeMetaSet = toStringSet(req.metadataRemove)
	return req, nil
}

func resolveBulkEditTargetsTx(ctx context.Context, q *sqlc.Queries, group sqlc.Group, req bulkEditRequest) (string, string, map[string]string, error) {
	var resolvedCategory string
	if req.hasCategory {
		if containsControlChar(req.rawCategory) {
			return "", "", nil, huma.Error422UnprocessableEntity("category must not contain control characters")
		}
		cat, err := ledger.ResolveCategory(req.rawCategory, parseGroupCategoriesJSON(group.CategoriesJson))
		if err != nil {
			return "", "", nil, huma.Error422UnprocessableEntity(err.Error())
		}
		resolvedCategory = cat
	}

	var (
		targetRuleTitle string
		ruleTitles      map[string]string
	)
	if req.hasRecurringOp {
		if req.recurringAction == "link" {
			rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
				ID:      req.recurringRuleID,
				GroupID: group.ID,
			})
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return "", "", nil, huma.Error404NotFound("recurring bill not found")
				}
				return "", "", nil, err
			}
			targetRuleTitle = expenseDisplayTitle(rule.Payee, rule.Description)
		}
		rules, err := q.ListGroupRecurringRules(ctx, group.ID)
		if err != nil {
			return "", "", nil, err
		}
		ruleTitles = make(map[string]string, len(rules))
		for _, r := range rules {
			ruleTitles[r.ID] = expenseDisplayTitle(r.Payee, r.Description)
		}
	}
	return resolvedCategory, targetRuleTitle, ruleTitles, nil
}

// buildBulkPendingUpdatesTx validates every requested expense exists in this group,
// is non-deleted, and obeys limits before mutating any row.
func buildBulkPendingUpdatesTx(ctx context.Context, q *sqlc.Queries, groupID string, req bulkEditRequest, resolvedCategory string) ([]bulkPendingUpdate, int, error) {
	pending := make([]bulkPendingUpdate, 0, len(req.expenseIDs))
	skippedCount := 0
	for _, expID := range req.expenseIDs {
		exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: expID, GroupID: groupID})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, 0, huma.Error404NotFound("one or more expenses were not found")
			}
			return nil, 0, err
		}
		if exp.DeletedAt.Valid {
			return nil, 0, huma.Error409Conflict("cannot edit a deleted expense")
		}

		existingCategory := strings.TrimSpace(exp.Category)
		if existingCategory == "" {
			existingCategory = ledger.DefaultFallbackCategory
		}
		existingTags := parseTagsJSON(exp.TagsJson)
		existingMeta := parseMetadataJSON(exp.MetadataJson)

		nextCategory := existingCategory
		if req.hasCategory {
			nextCategory = resolvedCategory
		}

		nextTags := existingTags
		if req.hasCategory || req.hasTagOp {
			if req.tagsReplace != nil {
				nextTags = slices.Clone(*req.tagsReplace)
			} else {
				nextTags = ledger.NormalizeTags(existingTags)
				if len(req.tagsRemove) > 0 {
					filtered := make([]string, 0, len(nextTags))
					for _, t := range nextTags {
						if _, rm := req.removeTagSet[t]; !rm {
							filtered = append(filtered, t)
						}
					}
					nextTags = filtered
				}
				if len(req.tagsAdd) > 0 {
					nextTags = append(nextTags, req.tagsAdd...)
				}
			}
			nextTags = ledger.FilterCategoryDuplicateTags(ledger.NormalizeTags(nextTags), nextCategory)
			if nextTags == nil {
				nextTags = []string{}
			}
		}

		nextMeta := existingMeta
		if req.hasMetaOp {
			cloned := make(map[string]string, len(existingMeta)+len(req.metadataSet))
			maps.Copy(cloned, existingMeta)
			for k := range req.removeMetaSet {
				delete(cloned, k)
			}
			maps.Copy(cloned, req.metadataSet)
			if len(cloned) > maxMetadataEntries {
				return nil, 0, huma.Error422UnprocessableEntity(fmt.Sprintf("at most %d metadata entries are allowed per expense", maxMetadataEntries))
			}
			nextMeta = cloned
		}

		nextRecurring := exp.RecurringRuleID
		switch req.recurringAction {
		case "link":
			nextRecurring = sql.NullString{String: req.recurringRuleID, Valid: true}
		case "unlink":
			nextRecurring = sql.NullString{}
		}

		catChanged := nextCategory != existingCategory
		tagsChanged := (req.hasCategory || req.hasTagOp) && !stringSetsEqual(existingTags, nextTags)
		metaChanged := req.hasMetaOp && !maps.Equal(existingMeta, nextMeta)
		recurringChanged := req.hasRecurringOp && !nullStringEqual(exp.RecurringRuleID, nextRecurring)
		if !catChanged && !tagsChanged && !metaChanged && !recurringChanged {
			skippedCount++
			continue
		}
		if tagsChanged && len(nextTags) > maxTagsPerExpense {
			return nil, 0, huma.Error422UnprocessableEntity(fmt.Sprintf("at most %d tags are allowed per expense", maxTagsPerExpense))
		}
		// Keep existing tag order and metadata untouched when unchanged.
		if !tagsChanged {
			nextTags = existingTags
		}
		if !metaChanged {
			nextMeta = existingMeta
		}

		pending = append(pending, bulkPendingUpdate{
			exp:              exp,
			existingCategory: existingCategory,
			existingTags:     existingTags,
			existingMeta:     existingMeta,
			nextCategory:     nextCategory,
			nextTags:         nextTags,
			nextMeta:         nextMeta,
			nextRecurring:    nextRecurring,
			catChanged:       catChanged,
			tagsChanged:      tagsChanged,
			metaChanged:      metaChanged,
			metaFieldsChange: catChanged || tagsChanged || metaChanged,
			recurringChanged: recurringChanged,
		})
	}
	return pending, skippedCount, nil
}

func applyBulkPendingUpdatesTx(ctx context.Context, q *sqlc.Queries, groupID string, pending []bulkPendingUpdate, now string) ([]string, []bulkEditExpenseItem, error) {
	updatedIDs := make([]string, 0, len(pending))
	bulkItems := make([]bulkEditExpenseItem, 0, len(pending))
	for _, p := range pending {
		if _, err := q.BulkUpdateExpenseMetadata(ctx, sqlc.BulkUpdateExpenseMetadataParams{
			Category:        p.nextCategory,
			TagsJson:        marshalJSONString(p.nextTags, "[]"),
			MetadataJson:    marshalJSONString(p.nextMeta, "{}"),
			RecurringRuleID: p.nextRecurring,
			UpdatedAt:       now,
			ID:              p.exp.ID,
			GroupID:         groupID,
		}); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, nil, huma.Error409Conflict("cannot edit a deleted expense")
			}
			return nil, nil, err
		}
		updatedIDs = append(updatedIDs, p.exp.ID)
		bulkItems = append(bulkItems, bulkEditExpenseItem{
			ExpenseID:   p.exp.ID,
			Title:       expenseDisplayTitle(p.exp.Payee, p.exp.Description),
			ExpenseDate: p.exp.ExpenseDate,
			AmountMinor: p.exp.AmountMinor,
			Currency:    p.exp.Currency,
		})
	}
	return updatedIDs, bulkItems, nil
}

func recordSingleBulkEditAuditTx(
	ctx context.Context,
	q *sqlc.Queries,
	caller *sqlc.User,
	groupID string,
	p bulkPendingUpdate,
	req bulkEditRequest,
	targetRuleTitle string,
	ruleTitles map[string]string,
	now string,
) (string, error) {
	expTitle := expenseDisplayTitle(p.exp.Payee, p.exp.Description)
	if p.metaFieldsChange {
		existingSplits, err := q.ListExpenseSplits(ctx, p.exp.ID)
		if err != nil {
			return "", err
		}
		owed := make(map[string]int64, len(existingSplits))
		for _, sp := range existingSplits {
			owed[sp.UserID] = sp.OwedMinor
		}
		origAmt, origCurr, fxRate, fxDate, fxSrc := fxFieldsFromSQL(
			p.exp.OriginalAmountMinor, p.exp.OriginalCurrency, p.exp.FxRate, p.exp.FxRateDate, p.exp.FxSource,
		)
		beforeState := expenseAuditState{
			Payee: p.exp.Payee, Description: p.exp.Description, Icon: p.exp.Icon,
			ExpenseDate: p.exp.ExpenseDate, AmountMinor: p.exp.AmountMinor, Currency: p.exp.Currency,
			OriginalAmountMinor: origAmt, OriginalCurrency: origCurr,
			FXRate: fxRate, FXRateDate: fxDate, FXSource: fxSrc,
			PaidByUserID: p.exp.PaidByUserID, SplitMode: p.exp.SplitMode, Splits: owed,
			Category: p.existingCategory, Tags: p.existingTags, Metadata: p.existingMeta,
			ReceiptURI: p.exp.ReceiptUri.String,
		}
		afterState := beforeState
		afterState.Category, afterState.Tags, afterState.Metadata = p.nextCategory, p.nextTags, p.nextMeta
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID: db.NewID(), GroupID: groupID, EntityType: "expense", EntityID: p.exp.ID,
			Action: "edited", ActorUserID: caller.ID, Summary: fmt.Sprintf("%s edited %s", caller.Name, expTitle),
			BeforeJson: sql.NullString{String: marshalJSONString(beforeState, "{}"), Valid: true},
			AfterJson:  sql.NullString{String: marshalJSONString(afterState, "{}"), Valid: true},
			CreatedAt:  now,
		}); err != nil {
			return "", err
		}
	}

	var recurringSummary string
	if p.recurringChanged {
		var prevRuleID, prevRuleTitle string
		if p.exp.RecurringRuleID.Valid && p.exp.RecurringRuleID.String != "" {
			prevRuleID = p.exp.RecurringRuleID.String
			prevRuleTitle = ruleTitles[prevRuleID]
		}
		beforeAudit := recurringLinkAuditState{ExpenseID: p.exp.ID, RecurringRuleID: prevRuleID, RecurringRuleTitle: prevRuleTitle}
		afterAudit := recurringLinkAuditState{ExpenseID: p.exp.ID, PreviousRecurringRule: prevRuleID}
		action := "recurring_unlinked"
		if p.nextRecurring.Valid && p.nextRecurring.String != "" {
			action = "recurring_linked"
			afterAudit.RecurringRuleID = p.nextRecurring.String
			afterAudit.RecurringRuleTitle = targetRuleTitle
			recurringSummary = fmt.Sprintf("%s linked %s to recurring %s", caller.Name, expTitle, targetRuleTitle)
		} else {
			recurringSummary = fmt.Sprintf("%s unlinked %s from recurring %s", caller.Name, expTitle, firstNonEmpty(prevRuleTitle, "recurring bill"))
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID: db.NewID(), GroupID: groupID, EntityType: "expense", EntityID: p.exp.ID,
			Action: action, ActorUserID: caller.ID, Summary: recurringSummary,
			BeforeJson: sql.NullString{String: marshalJSONString(beforeAudit, "{}"), Valid: true},
			AfterJson:  sql.NullString{String: marshalJSONString(afterAudit, "{}"), Valid: true},
			CreatedAt:  now,
		}); err != nil {
			return "", err
		}
	}

	if !p.metaFieldsChange {
		return recurringSummary, nil
	}
	var (
		singleTagsReplace *[]string
		singleTagsAdd     []string
		singleTagsRemove  []string
		singleMetaSet     map[string]string
		singleMetaRemove  []string
		singleRecAction   string
	)
	if p.tagsChanged {
		if req.tagsReplace != nil {
			rep := slices.Clone(p.nextTags)
			singleTagsReplace = &rep
		} else {
			singleTagsAdd, singleTagsRemove = diffStringSlices(p.existingTags, p.nextTags)
		}
	}
	if p.metaChanged {
		for k, v := range p.nextMeta {
			if prev, ok := p.existingMeta[k]; !ok || prev != v {
				if singleMetaSet == nil {
					singleMetaSet = make(map[string]string)
				}
				singleMetaSet[k] = v
			}
		}
		for k := range p.existingMeta {
			if _, ok := p.nextMeta[k]; !ok {
				singleMetaRemove = append(singleMetaRemove, k)
			}
		}
	}
	if p.recurringChanged {
		singleRecAction = req.recurringAction
	}
	singleChanges := buildBulkEditChangesSummary(
		p.catChanged, p.nextCategory, singleTagsReplace, singleTagsRemove, singleTagsAdd,
		singleMetaRemove, singleMetaSet, singleRecAction, targetRuleTitle,
	)
	if singleChanges != "" {
		return fmt.Sprintf("%s edited %s (%s)", caller.Name, expTitle, singleChanges), nil
	}
	return fmt.Sprintf("%s edited %s", caller.Name, expTitle), nil
}

func recordBatchBulkEditAuditTx(
	ctx context.Context,
	q *sqlc.Queries,
	caller *sqlc.User,
	groupID string,
	bulkItems []bulkEditExpenseItem,
	req bulkEditRequest,
	resolvedCategory string,
	targetRuleTitle string,
	now string,
) (string, error) {
	var auditTagsReplace *[]string
	if req.tagsReplace != nil {
		filteredRep := *req.tagsReplace
		if req.hasCategory {
			filteredRep = ledger.FilterCategoryDuplicateTags(filteredRep, resolvedCategory)
			if filteredRep == nil {
				filteredRep = []string{}
			}
		}
		auditTagsReplace = &filteredRep
	}
	var auditTagsAdd []string
	if len(req.tagsAdd) > 0 {
		auditTagsAdd = req.tagsAdd
		if req.hasCategory {
			auditTagsAdd = ledger.FilterCategoryDuplicateTags(req.tagsAdd, resolvedCategory)
		}
	}
	changesSummary := buildBulkEditChangesSummary(
		req.hasCategory, resolvedCategory, auditTagsReplace, req.tagsRemove, auditTagsAdd,
		req.metadataRemove, req.metadataSet, req.recurringAction, targetRuleTitle,
	)
	if changesSummary == "" {
		changesSummary = "updated metadata"
	}
	summary := fmt.Sprintf("%s bulk-edited %d expenses (%s)", caller.Name, len(bulkItems), changesSummary)
	batchAudit := bulkEditAuditState{
		Count: len(bulkItems), ChangesSummary: changesSummary, Category: resolvedCategory,
		TagsAdd: auditTagsAdd, TagsRemove: req.tagsRemove, TagsReplace: auditTagsReplace,
		MetadataSet: req.metadataSet, MetadataRemove: req.metadataRemove,
		RecurringAction: req.recurringAction, RecurringRuleID: req.recurringRuleID,
		RecurringRuleTitle: targetRuleTitle, Expenses: bulkItems,
	}
	if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
		ID: db.NewID(), GroupID: groupID, EntityType: "expense", EntityID: groupID,
		Action: "bulk_edited", ActorUserID: caller.ID, Summary: summary,
		BeforeJson: sql.NullString{}, AfterJson: sql.NullString{String: marshalJSONString(batchAudit, "{}"), Valid: true},
		CreatedAt: now,
	}); err != nil {
		return "", err
	}
	return summary, nil
}

func (s *server) handleBulkUpdateExpenses(ctx context.Context, in *bulkUpdateExpensesInput) (*bulkUpdateExpensesOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	req, err := parseBulkUpdateRequest(in)
	if err != nil {
		return nil, err
	}

	var (
		actorID, groupName, pushBody string
		skippedCount                 int
	)
	updatedIDs := []string{}

	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID, groupName = caller.ID, group.Name

		resolvedCategory, targetRuleTitle, ruleTitles, err := resolveBulkEditTargetsTx(ctx, q, group, req)
		if err != nil {
			return err
		}
		pending, skipped, err := buildBulkPendingUpdatesTx(ctx, q, group.ID, req, resolvedCategory)
		if err != nil {
			return err
		}
		skippedCount = skipped

		now := db.NowRFC3339()
		var bulkItems []bulkEditExpenseItem
		updatedIDs, bulkItems, err = applyBulkPendingUpdatesTx(ctx, q, group.ID, pending, now)
		if err != nil {
			return err
		}
		switch len(pending) {
		case 0:
			// All selected expenses were no-ops: emit zero activity log rows and zero pushes.
		case 1:
			pushBody, err = recordSingleBulkEditAuditTx(ctx, q, caller, group.ID, pending[0], req, targetRuleTitle, ruleTitles, now)
		default:
			pushBody, err = recordBatchBulkEditAuditTx(ctx, q, caller, group.ID, bulkItems, req, resolvedCategory, targetRuleTitle, now)
		}
		return err
	})
	if err != nil {
		return nil, mapTxError(err, "bulk update expenses failed", "failed to bulk update expenses")
	}

	if len(updatedIDs) > 0 {
		s.notifyGroupChanged(in.GroupID)
	}
	if pushBody != "" {
		pushURL, pushTag := groupActivityURL(in.GroupID), "bulk-edit-"+in.GroupID
		if len(updatedIDs) == 1 {
			pushURL, pushTag = expenseURL(in.GroupID, updatedIDs[0]), "expense-"+updatedIDs[0]
		}
		s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
			Title: groupName,
			Body:  truncateRunes(pushBody, maxPushBodyRunes),
			URL:   pushURL,
			Tag:   pushTag,
		})
	}

	out := &bulkUpdateExpensesOutput{}
	out.Body.UpdatedCount = len(updatedIDs)
	out.Body.SkippedCount = skippedCount
	out.Body.UpdatedIDs = updatedIDs
	return out, nil
}
