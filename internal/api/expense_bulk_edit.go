package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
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

func (s *server) handleBulkUpdateExpenses(ctx context.Context, in *bulkUpdateExpensesInput) (*bulkUpdateExpensesOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	expenseIDs, err := normalizeBulkExpenseIDs(in.Body.ExpenseIDs)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}

	hasCategory := in.Body.Category != nil
	hasTagsReplace := in.Body.TagsReplace != nil
	tagsAdd, err := normalizeBulkTagList(in.Body.TagsAdd, "tags_add")
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	tagsRemove, err := normalizeBulkTagList(in.Body.TagsRemove, "tags_remove")
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	var tagsReplace *[]string
	if hasTagsReplace {
		if len(in.Body.TagsAdd) > 0 || len(in.Body.TagsRemove) > 0 {
			return nil, huma.Error422UnprocessableEntity("tags_replace cannot be combined with tags_add or tags_remove")
		}
		normRep, err := normalizeBulkTagList(*in.Body.TagsReplace, "tags_replace")
		if err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		tagsReplace = &normRep
	}
	hasTagsAdd := len(tagsAdd) > 0
	hasTagsRemove := len(tagsRemove) > 0
	hasTagOp := hasTagsReplace || hasTagsAdd || hasTagsRemove

	var metadataSet map[string]string
	if len(in.Body.MetadataSet) > 0 {
		validated, err := validateMetadata(in.Body.MetadataSet)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		metadataSet = validated
	}
	metadataRemove, err := normalizeBulkMetadataRemoveKeys(in.Body.MetadataRemove)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	if len(metadataSet) > 0 && len(metadataRemove) > 0 {
		var overlap []string
		for _, k := range metadataRemove {
			if _, dup := metadataSet[k]; dup {
				overlap = append(overlap, k)
			}
		}
		if len(overlap) > 0 {
			slices.Sort(overlap)
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("metadata keys cannot be both set and removed: %s", strings.Join(overlap, ", ")))
		}
	}
	hasMetaOp := len(metadataSet) > 0 || len(metadataRemove) > 0

	var recurringAction, recurringRuleID string
	if in.Body.RecurringAction != nil {
		recurringAction = strings.TrimSpace(*in.Body.RecurringAction)
		switch recurringAction {
		case "link":
			if in.Body.RecurringRuleID == nil || strings.TrimSpace(*in.Body.RecurringRuleID) == "" {
				return nil, huma.Error422UnprocessableEntity("recurring_rule_id is required when recurring_action is link")
			}
			recurringRuleID = strings.TrimSpace(*in.Body.RecurringRuleID)
		case "unlink":
			if in.Body.RecurringRuleID != nil && strings.TrimSpace(*in.Body.RecurringRuleID) != "" {
				return nil, huma.Error422UnprocessableEntity("recurring_rule_id must be omitted when recurring_action is unlink")
			}
		default:
			return nil, huma.Error422UnprocessableEntity("recurring_action must be link or unlink")
		}
	} else if in.Body.RecurringRuleID != nil && strings.TrimSpace(*in.Body.RecurringRuleID) != "" {
		return nil, huma.Error422UnprocessableEntity("recurring_action is required when recurring_rule_id is provided")
	}
	hasRecurringOp := recurringAction != ""

	if !hasCategory && !hasTagOp && !hasMetaOp && !hasRecurringOp {
		return nil, huma.Error422UnprocessableEntity("at least one field to update must be provided")
	}

	removeTagSet := make(map[string]struct{}, len(tagsRemove))
	for _, t := range tagsRemove {
		removeTagSet[t] = struct{}{}
	}
	removeMetaSet := make(map[string]struct{}, len(metadataRemove))
	for _, k := range metadataRemove {
		removeMetaSet[k] = struct{}{}
	}

	var (
		actorID   string
		groupName string
		pushBody  string
	)
	updatedIDs := []string{}
	skippedCount := 0

	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		groupName = group.Name

		var resolvedCategory string
		if hasCategory {
			if containsControlChar(*in.Body.Category) {
				return huma.Error422UnprocessableEntity("category must not contain control characters")
			}
			cat, err := ledger.ResolveCategory(*in.Body.Category, parseGroupCategoriesJSON(group.CategoriesJson))
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			resolvedCategory = cat
		}

		var (
			targetRuleTitle string
			ruleTitles      map[string]string
		)
		if hasRecurringOp {
			if recurringAction == "link" {
				rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
					ID:      recurringRuleID,
					GroupID: group.ID,
				})
				if err != nil {
					if errors.Is(err, sql.ErrNoRows) {
						return huma.Error404NotFound("recurring bill not found")
					}
					return err
				}
				targetRuleTitle = expenseDisplayTitle(rule.Payee, rule.Description)
			}
			rules, err := q.ListGroupRecurringRules(ctx, group.ID)
			if err != nil {
				return err
			}
			ruleTitles = make(map[string]string, len(rules))
			for _, r := range rules {
				ruleTitles[r.ID] = expenseDisplayTitle(r.Payee, r.Description)
			}
		}

		type pendingUpdate struct {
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
		pending := make([]pendingUpdate, 0, len(expenseIDs))

		// Validate every requested expense exists in this group, is non-deleted, and obeys limits before mutating any row.
		for _, expID := range expenseIDs {
			exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
				ID:      expID,
				GroupID: group.ID,
			})
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return huma.Error404NotFound("one or more expenses were not found")
				}
				return err
			}
			if exp.DeletedAt.Valid {
				return huma.Error409Conflict("cannot edit a deleted expense")
			}

			existingCategory := strings.TrimSpace(exp.Category)
			if existingCategory == "" {
				existingCategory = ledger.DefaultFallbackCategory
			}
			existingTags := parseTagsJSON(exp.TagsJson)
			existingMeta := parseMetadataJSON(exp.MetadataJson)

			nextCategory := existingCategory
			if hasCategory {
				nextCategory = resolvedCategory
			}

			nextTags := existingTags
			if hasCategory || hasTagOp {
				if tagsReplace != nil {
					nextTags = slices.Clone(*tagsReplace)
				} else {
					nextTags = ledger.NormalizeTags(existingTags)
					if hasTagsRemove {
						filtered := make([]string, 0, len(nextTags))
						for _, t := range nextTags {
							if _, rm := removeTagSet[t]; !rm {
								filtered = append(filtered, t)
							}
						}
						nextTags = filtered
					}
					if hasTagsAdd {
						nextTags = append(nextTags, tagsAdd...)
					}
				}
				nextTags = ledger.FilterCategoryDuplicateTags(ledger.NormalizeTags(nextTags), nextCategory)
				if nextTags == nil {
					nextTags = []string{}
				}
			}

			nextMeta := existingMeta
			if hasMetaOp {
				cloned := make(map[string]string, len(existingMeta)+len(metadataSet))
				maps.Copy(cloned, existingMeta)
				for k := range removeMetaSet {
					delete(cloned, k)
				}
				maps.Copy(cloned, metadataSet)
				if len(cloned) > maxMetadataEntries {
					return huma.Error422UnprocessableEntity(fmt.Sprintf("at most %d metadata entries are allowed per expense", maxMetadataEntries))
				}
				nextMeta = cloned
			}

			nextRecurring := exp.RecurringRuleID
			switch recurringAction {
			case "link":
				nextRecurring = sql.NullString{String: recurringRuleID, Valid: true}
			case "unlink":
				nextRecurring = sql.NullString{}
			}

			catChanged := nextCategory != existingCategory
			tagsChanged := (hasCategory || hasTagOp) && !stringSetsEqual(existingTags, nextTags)
			metaChanged := hasMetaOp && !maps.Equal(existingMeta, nextMeta)
			recurringChanged := hasRecurringOp && !nullStringEqual(exp.RecurringRuleID, nextRecurring)

			if !catChanged && !tagsChanged && !metaChanged && !recurringChanged {
				skippedCount++
				continue
			}

			if tagsChanged && len(nextTags) > maxTagsPerExpense {
				return huma.Error422UnprocessableEntity(fmt.Sprintf("at most %d tags are allowed per expense", maxTagsPerExpense))
			}

			// Keep existing tag order verbatim when tags did not change.
			if !tagsChanged {
				nextTags = existingTags
			}
			// Keep existing metadata untouched when metadata did not change.
			if !metaChanged {
				nextMeta = existingMeta
			}

			pending = append(pending, pendingUpdate{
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

		now := db.NowRFC3339()
		updatedIDs = make([]string, 0, len(pending))
		bulkItems := make([]bulkEditExpenseItem, 0, len(pending))

		for _, p := range pending {
			if _, err := q.BulkUpdateExpenseMetadata(ctx, sqlc.BulkUpdateExpenseMetadataParams{
				Category:        p.nextCategory,
				TagsJson:        marshalJSONString(p.nextTags, "[]"),
				MetadataJson:    marshalJSONString(p.nextMeta, "{}"),
				RecurringRuleID: p.nextRecurring,
				UpdatedAt:       now,
				ID:              p.exp.ID,
				GroupID:         group.ID,
			}); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return huma.Error409Conflict("cannot edit a deleted expense")
				}
				return err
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

		switch len(pending) {
		case 0:
			// All selected expenses were no-ops: emit zero activity log rows and zero pushes.
		case 1:
			p := pending[0]
			expTitle := expenseDisplayTitle(p.exp.Payee, p.exp.Description)
			var recurringSummary string
			if p.metaFieldsChange {
				existingSplits, err := q.ListExpenseSplits(ctx, p.exp.ID)
				if err != nil {
					return err
				}
				owed := make(map[string]int64, len(existingSplits))
				for _, sp := range existingSplits {
					owed[sp.UserID] = sp.OwedMinor
				}
				origAmt, origCurr, fxRate, fxDate, fxSrc := fxFieldsFromSQL(
					p.exp.OriginalAmountMinor, p.exp.OriginalCurrency, p.exp.FxRate, p.exp.FxRateDate, p.exp.FxSource,
				)
				beforeState := expenseAuditState{
					Payee:               p.exp.Payee,
					Description:         p.exp.Description,
					Icon:                p.exp.Icon,
					ExpenseDate:         p.exp.ExpenseDate,
					AmountMinor:         p.exp.AmountMinor,
					Currency:            p.exp.Currency,
					OriginalAmountMinor: origAmt,
					OriginalCurrency:    origCurr,
					FXRate:              fxRate,
					FXRateDate:          fxDate,
					FXSource:            fxSrc,
					PaidByUserID:        p.exp.PaidByUserID,
					SplitMode:           p.exp.SplitMode,
					Splits:              owed,
					Category:            p.existingCategory,
					Tags:                p.existingTags,
					Metadata:            p.existingMeta,
					ReceiptURI:          p.exp.ReceiptUri.String,
				}
				afterState := beforeState
				afterState.Category = p.nextCategory
				afterState.Tags = p.nextTags
				afterState.Metadata = p.nextMeta
				if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
					ID:          db.NewID(),
					GroupID:     group.ID,
					EntityType:  "expense",
					EntityID:    p.exp.ID,
					Action:      "edited",
					ActorUserID: caller.ID,
					Summary:     fmt.Sprintf("%s edited %s", caller.Name, expTitle),
					BeforeJson:  sql.NullString{String: marshalJSONString(beforeState, "{}"), Valid: true},
					AfterJson:   sql.NullString{String: marshalJSONString(afterState, "{}"), Valid: true},
					CreatedAt:   now,
				}); err != nil {
					return err
				}
			}
			if p.recurringChanged {
				var prevRuleID, prevRuleTitle string
				if p.exp.RecurringRuleID.Valid && p.exp.RecurringRuleID.String != "" {
					prevRuleID = p.exp.RecurringRuleID.String
					prevRuleTitle = ruleTitles[prevRuleID]
				}
				if p.nextRecurring.Valid && p.nextRecurring.String != "" {
					beforeAudit := recurringLinkAuditState{
						ExpenseID:          p.exp.ID,
						RecurringRuleID:    prevRuleID,
						RecurringRuleTitle: prevRuleTitle,
					}
					afterAudit := recurringLinkAuditState{
						ExpenseID:             p.exp.ID,
						RecurringRuleID:       p.nextRecurring.String,
						RecurringRuleTitle:    targetRuleTitle,
						PreviousRecurringRule: prevRuleID,
					}
					recurringSummary = fmt.Sprintf("%s linked %s to recurring %s", caller.Name, expTitle, targetRuleTitle)
					if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
						ID:          db.NewID(),
						GroupID:     group.ID,
						EntityType:  "expense",
						EntityID:    p.exp.ID,
						Action:      "recurring_linked",
						ActorUserID: caller.ID,
						Summary:     recurringSummary,
						BeforeJson:  sql.NullString{String: marshalJSONString(beforeAudit, "{}"), Valid: true},
						AfterJson:   sql.NullString{String: marshalJSONString(afterAudit, "{}"), Valid: true},
						CreatedAt:   now,
					}); err != nil {
						return err
					}
				} else {
					beforeAudit := recurringLinkAuditState{
						ExpenseID:          p.exp.ID,
						RecurringRuleID:    prevRuleID,
						RecurringRuleTitle: prevRuleTitle,
					}
					afterAudit := recurringLinkAuditState{
						ExpenseID:             p.exp.ID,
						PreviousRecurringRule: prevRuleID,
					}
					label := prevRuleTitle
					if label == "" {
						label = "recurring bill"
					}
					recurringSummary = fmt.Sprintf("%s unlinked %s from recurring %s", caller.Name, expTitle, label)
					if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
						ID:          db.NewID(),
						GroupID:     group.ID,
						EntityType:  "expense",
						EntityID:    p.exp.ID,
						Action:      "recurring_unlinked",
						ActorUserID: caller.ID,
						Summary:     recurringSummary,
						BeforeJson:  sql.NullString{String: marshalJSONString(beforeAudit, "{}"), Valid: true},
						AfterJson:   sql.NullString{String: marshalJSONString(afterAudit, "{}"), Valid: true},
						CreatedAt:   now,
					}); err != nil {
						return err
					}
				}
			}
			if p.metaFieldsChange {
				var (
					singleTagsReplace *[]string
					singleTagsAdd     []string
					singleTagsRemove  []string
					singleMetaSet     map[string]string
					singleMetaRemove  []string
					singleRecAction   string
				)
				if p.tagsChanged {
					if tagsReplace != nil {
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
					singleRecAction = recurringAction
				}
				singleChanges := buildBulkEditChangesSummary(
					p.catChanged,
					p.nextCategory,
					singleTagsReplace,
					singleTagsRemove,
					singleTagsAdd,
					singleMetaRemove,
					singleMetaSet,
					singleRecAction,
					targetRuleTitle,
				)
				if singleChanges != "" {
					pushBody = fmt.Sprintf("%s edited %s (%s)", caller.Name, expTitle, singleChanges)
				} else {
					pushBody = fmt.Sprintf("%s edited %s", caller.Name, expTitle)
				}
			} else if recurringSummary != "" {
				pushBody = recurringSummary
			}
		default:
			var auditTagsReplace *[]string
			if tagsReplace != nil {
				filteredRep := *tagsReplace
				if hasCategory {
					filteredRep = ledger.FilterCategoryDuplicateTags(filteredRep, resolvedCategory)
					if filteredRep == nil {
						filteredRep = []string{}
					}
				}
				auditTagsReplace = &filteredRep
			}
			var auditTagsAdd []string
			if hasTagsAdd {
				auditTagsAdd = tagsAdd
				if hasCategory {
					auditTagsAdd = ledger.FilterCategoryDuplicateTags(tagsAdd, resolvedCategory)
				}
			}
			changesSummary := buildBulkEditChangesSummary(
				hasCategory,
				resolvedCategory,
				auditTagsReplace,
				tagsRemove,
				auditTagsAdd,
				metadataRemove,
				metadataSet,
				recurringAction,
				targetRuleTitle,
			)
			if changesSummary == "" {
				changesSummary = "updated metadata"
			}
			summary := fmt.Sprintf("%s bulk-edited %d expenses (%s)", caller.Name, len(pending), changesSummary)
			pushBody = summary
			batchAudit := bulkEditAuditState{
				Count:              len(pending),
				ChangesSummary:     changesSummary,
				Category:           resolvedCategory,
				TagsAdd:            auditTagsAdd,
				TagsRemove:         tagsRemove,
				TagsReplace:        auditTagsReplace,
				MetadataSet:        metadataSet,
				MetadataRemove:     metadataRemove,
				RecurringAction:    recurringAction,
				RecurringRuleID:    recurringRuleID,
				RecurringRuleTitle: targetRuleTitle,
				Expenses:           bulkItems,
			}
			if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
				ID:          db.NewID(),
				GroupID:     group.ID,
				EntityType:  "expense",
				EntityID:    group.ID,
				Action:      "bulk_edited",
				ActorUserID: caller.ID,
				Summary:     summary,
				BeforeJson:  sql.NullString{},
				AfterJson:   sql.NullString{String: marshalJSONString(batchAudit, "{}"), Valid: true},
				CreatedAt:   now,
			}); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("bulk update expenses failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to bulk update expenses")
	}

	if len(updatedIDs) > 0 {
		s.notifyGroupChanged(in.GroupID)
	}
	if pushBody != "" {
		pushURL := groupActivityURL(in.GroupID)
		pushTag := "bulk-edit-" + in.GroupID
		if len(updatedIDs) == 1 {
			pushURL = expenseURL(in.GroupID, updatedIDs[0])
			pushTag = "expense-" + updatedIDs[0]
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
