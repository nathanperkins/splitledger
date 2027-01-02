package api

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

type tagSuggestInput struct {
	GroupID     string `path:"groupId" doc:"Group identifier"`
	Payee       string `query:"payee" maxLength:"120" doc:"Optional payee name"`
	Description string `query:"description" maxLength:"200" doc:"Optional expense description"`
}

type tagSuggestOutput struct {
	Body struct {
		Category string   `json:"category"`
		Tags     []string `json:"tags"`
		Icon     string   `json:"icon"`
	}
}

const maxGroupSuggestions = 200

type groupSuggestionsInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
}

// GroupSuggestionsResponse returns distinct group tags, metadata keys, payees, and descriptions for autocomplete.
type GroupSuggestionsResponse struct {
	Tags              []string            `json:"tags" doc:"Distinct normalized tags used in non-deleted expenses and active recurring rules, ranked by frequency then alphabetically (max 200)"`
	MetadataKeys      []string            `json:"metadata_keys" doc:"Distinct metadata keys used in non-deleted expenses, ranked by frequency then alphabetically (max 200)"`
	Payees            []string            `json:"payees" doc:"Distinct normalized payees from non-deleted expenses and active recurring rules, ranked by frequency descending, latest date descending, then alphabetically (max 200)"`
	Descriptions      []string            `json:"descriptions" doc:"Distinct normalized descriptions from non-deleted expenses and active recurring rules, ranked by frequency descending, latest date descending, then alphabetically (max 200)"`
	PayeeDescriptions map[string][]string `json:"payee_descriptions" doc:"Top descriptions grouped by canonical payee from non-deleted expenses and active recurring rules (max 10 per payee)"`
}

type groupSuggestionsOutput struct {
	Body GroupSuggestionsResponse
}

type expensePathInput struct {
	GroupID   string `path:"groupId" doc:"Group identifier"`
	ExpenseID string `path:"expenseId" doc:"Expense identifier"`
}

type expenseDetailOutput struct {
	Body ExpenseDetailDTO
}

type createExpenseOutput struct {
	Status int
	Body   ExpenseDetailDTO
}

type createExpenseInput struct {
	GroupID        string `path:"groupId" doc:"Group identifier"`
	IdempotencyKey string `header:"Idempotency-Key" doc:"Optional idempotency key (1-128 chars: letters, digits, ., _, :, -) to prevent duplicate expenses on retry"`
	Body           struct {
		Payee                  string             `json:"payee,omitempty" maxLength:"120" doc:"Optional payee name (payee or description is required)"`
		Description            string             `json:"description,omitempty" maxLength:"200" doc:"Optional expense description (payee or description is required)"`
		ExpenseDate            string             `json:"expense_date" maxLength:"10" doc:"ISO date (YYYY-MM-DD)"`
		Icon                   string             `json:"icon,omitempty" maxLength:"32" doc:"Optional emoji icon (auto-suggested if omitted)"`
		Category               string             `json:"category,omitempty" maxLength:"40" doc:"Optional exclusive category (auto-suggested if omitted)"`
		Tags                   []string           `json:"tags,omitempty" maxItems:"20" doc:"Optional freeform tags (max 20, <= 64 bytes each)"`
		Metadata               map[string]string  `json:"metadata,omitempty" doc:"Optional arbitrary key/value metadata (max 30 entries)"`
		AmountMinor            int64              `json:"amount_minor,omitempty" minimum:"0" doc:"Total amount in cents (optional only for itemized mode)"`
		Currency               *string            `json:"currency,omitempty" maxLength:"8" doc:"ISO currency code (USD or JPY; defaults to group primary currency)"`
		FXRate                 *string            `json:"fx_rate,omitempty" maxLength:"64" doc:"Optional manual exchange rate override (1 input currency = rate group currency)"`
		FXRateDate             *string            `json:"fx_rate_date,omitempty" maxLength:"10" doc:"Optional ISO date (YYYY-MM-DD) for manual FX rate"`
		PaidByUserID           string             `json:"paid_by_user_id" minLength:"1" maxLength:"128" doc:"User ID of the payer"`
		SplitMode              string             `json:"split_mode,omitempty" enum:"equal,exact,percent,shares,itemized,personal" doc:"Split mode (omit to apply group default)"`
		Participants           []string           `json:"participants,omitempty" maxItems:"50" doc:"Participant IDs for equal splits"`
		ExactMinor             map[string]int64   `json:"exact_minor,omitempty" doc:"Exact minor-unit amounts per user ID"`
		Percents               map[string]float64 `json:"percents,omitempty" doc:"Percentages per user ID (summing to 100)"`
		Shares                 map[string]float64 `json:"shares,omitempty" doc:"Positive share weights per user ID"`
		Items                  []ExpenseItemDTO   `json:"items,omitempty" maxItems:"200" doc:"Optional line items (used for split math in itemized mode; stored for visibility and item refunds in any mode)"`
		TaxMinor               int64              `json:"tax_minor,omitempty" minimum:"0" doc:"Optional tax amount in minor units"`
		TipMinor               int64              `json:"tip_minor,omitempty" minimum:"0" doc:"Optional tip amount in minor units"`
		ReceiptURI             string             `json:"receipt_uri,omitempty" maxLength:"256" doc:"Optional local:// receipt attachment URI"`
		ReceiptURIs            []string           `json:"receipt_uris,omitempty" maxItems:"10" doc:"Optional ordered local:// receipt attachment URIs (max 10; page 1 syncs to receipt_uri)"`
		Comment                string             `json:"comment,omitempty" maxLength:"2000" doc:"Optional initial comment"`
		RepeatMonthly          bool               `json:"repeat_monthly,omitempty" doc:"When true, creates a recurring bill rule starting at the next cycle (unsupported for itemized expenses)"`
		RecurringFrequency     string             `json:"recurring_frequency,omitempty" maxLength:"32" doc:"Recurrence cadence preset (weekly, monthly, yearly; defaults to monthly) or custom with recurring_interval_count and recurring_interval_unit. Legacy aliases biweekly, quarterly, and semiannual normalize to custom intervals."`
		RecurringIntervalCount int                `json:"recurring_interval_count,omitempty" minimum:"0" maximum:"365" doc:"Repeat interval count when recurring_frequency is custom (days: 1..365, weeks: 1..52, months: 1..60, years: 1..10)"`
		RecurringIntervalUnit  string             `json:"recurring_interval_unit,omitempty" enum:"days,weeks,months,years" doc:"Repeat interval unit when recurring_frequency is custom"`
	}
}

type expenseEditFieldsBody struct {
	Payee        *string            `json:"payee,omitempty" maxLength:"120"`
	Description  *string            `json:"description,omitempty" maxLength:"200"`
	ExpenseDate  *string            `json:"expense_date,omitempty" maxLength:"10"`
	Icon         *string            `json:"icon,omitempty" maxLength:"32"`
	Category     *string            `json:"category,omitempty" maxLength:"40"`
	Tags         []string           `json:"tags,omitempty" maxItems:"20"`
	Metadata     map[string]string  `json:"metadata,omitempty"`
	AmountMinor  *int64             `json:"amount_minor,omitempty" minimum:"0"`
	Currency     *string            `json:"currency,omitempty" maxLength:"8"`
	FXRate       *string            `json:"fx_rate,omitempty" maxLength:"64"`
	FXRateDate   *string            `json:"fx_rate_date,omitempty" maxLength:"10"`
	PaidByUserID *string            `json:"paid_by_user_id,omitempty" maxLength:"128"`
	SplitMode    *string            `json:"split_mode,omitempty" enum:"equal,exact,percent,shares,itemized,personal"`
	Participants []string           `json:"participants,omitempty" maxItems:"50"`
	ExactMinor   map[string]int64   `json:"exact_minor,omitempty"`
	Percents     map[string]float64 `json:"percents,omitempty"`
	Shares       map[string]float64 `json:"shares,omitempty"`
	Items        []ExpenseItemDTO   `json:"items,omitempty" maxItems:"200"`
	TaxMinor     *int64             `json:"tax_minor,omitempty" minimum:"0"`
	TipMinor     *int64             `json:"tip_minor,omitempty" minimum:"0"`
	ReceiptURI   *string            `json:"receipt_uri,omitempty" maxLength:"256"`
	ReceiptURIs  []string           `json:"receipt_uris,omitempty" maxItems:"10"`
}

type patchExpenseInput struct {
	GroupID   string `path:"groupId" doc:"Group identifier"`
	ExpenseID string `path:"expenseId" doc:"Expense identifier"`
	Body      expenseEditFieldsBody
}

type editPreviewOutput struct {
	Body EditPreviewResponse
}

type createCommentInput struct {
	GroupID   string `path:"groupId" doc:"Group identifier"`
	ExpenseID string `path:"expenseId" doc:"Expense identifier"`
	Body      struct {
		Body string `json:"body" minLength:"1" maxLength:"2000" doc:"Comment text"`
	}
}

type createCommentOutput struct {
	Body ExpenseCommentDTO
}

type reactionBody struct {
	EntityType string `json:"entity_type" enum:"expense,comment" doc:"Target entity type"`
	EntityID   string `json:"entity_id" minLength:"1" maxLength:"128" doc:"Target expense or comment ID"`
	Emoji      string `json:"emoji" minLength:"1" maxLength:"32" doc:"Arbitrary emoji string"`
}

type reactionInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	Body    reactionBody
}

type reactionOutput struct {
	Body struct {
		EntityType string             `json:"entity_type"`
		EntityID   string             `json:"entity_id"`
		Reactions  []ReactionGroupDTO `json:"reactions"`
	}
}

func (s *server) registerExpenseRoutes(humaAPI huma.API) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "suggest-tags",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/tags/suggest",
		Summary:     "Suggest tags and icon",
		Description: "Suggests normalized tags and an emoji icon from group merchant history and deterministic rules.",
		Tags:        []string{"Expenses"},
	}, s.handleSuggestTags)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-group-suggestions",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/suggestions",
		Summary:     "List group autocomplete suggestions",
		Description: "Returns distinct normalized tags and metadata keys used in the group, ranked by frequency then alphabetically (up to 200 each).",
		Tags:        []string{"Expenses"},
	}, s.handleGetGroupSuggestions)

	huma.Register(humaAPI, huma.Operation{
		OperationID:   "create-expense",
		Method:        http.MethodPost,
		Path:          "/api/groups/{groupId}/expenses",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create expense",
		Description:   "Creates a shared expense with flexible splits, optional itemized tax/tip allocation, tags, metadata, and initial comment.",
		Tags:          []string{"Expenses"},
	}, s.handleCreateExpense)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-expense",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/expenses/{expenseId}",
		Summary:     "Get expense detail and history",
		Description: "Returns the unified Item Detail & History view for an expense.",
		Tags:        []string{"Expenses"},
	}, s.handleGetExpense)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "preview-edit-expense",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/expenses/{expenseId}/preview-edit",
		Summary:     "Preview expense edit",
		Description: "Non-mutating preview showing recalculated splits and post-settlement adjustment deltas per affected member.",
		Tags:        []string{"Expenses"},
	}, s.handlePreviewEditExpense)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "update-expense",
		Method:      http.MethodPatch,
		Path:        "/api/groups/{groupId}/expenses/{expenseId}",
		Summary:     "Update expense",
		Description: "Updates an expense in place and reconciles any post-settlement adjustments anchored to each user's latest snapshot.",
		Tags:        []string{"Expenses"},
	}, s.handleUpdateExpense)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "delete-expense",
		Method:      http.MethodDelete,
		Path:        "/api/groups/{groupId}/expenses/{expenseId}",
		Summary:     "Soft-delete expense",
		Description: "Soft-deletes an expense and creates reversal adjustments for any settled members.",
		Tags:        []string{"Expenses"},
	}, s.handleDeleteExpense)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "restore-expense",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/expenses/{expenseId}/restore",
		Summary:     "Restore expense",
		Description: "Restores a soft-deleted expense and removes or recomputes post-settlement adjustments.",
		Tags:        []string{"Expenses"},
	}, s.handleRestoreExpense)

	huma.Register(humaAPI, huma.Operation{
		OperationID:   "create-expense-comment",
		Method:        http.MethodPost,
		Path:          "/api/groups/{groupId}/expenses/{expenseId}/comments",
		DefaultStatus: http.StatusCreated,
		Summary:       "Add expense comment",
		Description:   "Adds a comment to an expense and records it in the activity log.",
		Tags:          []string{"Expenses"},
	}, s.handleCreateComment)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "add-reaction",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/reactions",
		Summary:     "Add emoji reaction",
		Description: "Adds an arbitrary emoji reaction to an expense or comment in the group.",
		Tags:        []string{"Expenses"},
	}, s.handleAddReaction)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "delete-reaction",
		Method:      http.MethodDelete,
		Path:        "/api/groups/{groupId}/reactions",
		Summary:     "Remove emoji reaction",
		Description: "Removes the authenticated user's emoji reaction from an expense or comment in the group.",
		Tags:        []string{"Expenses"},
	}, s.handleDeleteReaction)

	registerBulkExpenseRoutes(humaAPI, s)
}

func resolvePatchedCategory(requested *string, existingRaw string, groupCats []string) (string, error) {
	existingCat := strings.TrimSpace(existingRaw)
	if existingCat == "" {
		existingCat = ledger.DefaultFallbackCategory
	}
	if requested == nil {
		return existingCat, nil
	}
	raw := *requested
	if !containsControlChar(raw) {
		cleaned := strings.Join(strings.Fields(raw), " ")
		if cleaned != "" && strings.EqualFold(cleaned, existingCat) {
			return existingCat, nil
		}
	}
	return ledger.ResolveCategory(raw, groupCats)
}

func (s *server) handleSuggestTags(ctx context.Context, in *tagSuggestInput) (*tagSuggestOutput, error) {
	_, group, err := s.requireGroupMember(ctx, in.GroupID)
	if err != nil {
		return nil, err
	}
	exps, err := s.deps.Queries.ListGroupActiveExpenses(ctx, group.ID)
	if err != nil {
		log.Printf("list expenses for tag suggest failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to compute tag suggestions")
	}
	payee := strings.TrimSpace(in.Payee)
	desc := strings.TrimSpace(in.Description)
	history := buildMerchantHistory(exps)
	tags, _ := ledger.SuggestTags(expenseMatchKey(payee, desc), history)
	if len(tags) == 0 && payee != "" && desc != "" {
		descTags, _ := ledger.SuggestTags(desc, history)
		if len(descTags) > 0 {
			tags = descTags
		}
	}
	if tags == nil {
		tags = []string{}
	}
	groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
	groupCategoryIcons := parseGroupCategoryIconsJSON(group.CategoryIconsJson, groupCats)
	category, catIcon := ledger.SuggestCategoryFromFields(payee, desc, tags, buildCategoryHistory(exps), groupCats)
	tags = ledger.FilterCategoryDuplicateTags(tags, category)
	var icon string
	if catIcon != "" && catIcon != "🧾" && catIcon != ledger.DefaultCategoryIcon(category) {
		icon = catIcon
	} else {
		icon = ledger.ResolveCategoryIcon("", category, groupCategoryIcons)
	}
	out := &tagSuggestOutput{}
	out.Body.Category = category
	out.Body.Tags = tags
	out.Body.Icon = icon
	return out, nil
}

func rankSuggestions(counts map[string]int, limit int) []string {
	if len(counts) == 0 || limit <= 0 {
		return []string{}
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int {
		if c := cmp.Compare(counts[b], counts[a]); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	if len(keys) > limit {
		keys = keys[:limit]
	}
	return keys
}

func (s *server) handleGetGroupSuggestions(ctx context.Context, in *groupSuggestionsInput) (*groupSuggestionsOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	out := &groupSuggestionsOutput{
		Body: GroupSuggestionsResponse{
			Tags:              []string{},
			MetadataKeys:      []string{},
			Payees:            []string{},
			Descriptions:      []string{},
			PayeeDescriptions: map[string][]string{},
		},
	}
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		_, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		exps, err := q.ListGroupActiveExpenses(ctx, group.ID)
		if err != nil {
			return err
		}
		rules, err := q.ListGroupRecurringRules(ctx, group.ID)
		if err != nil {
			return err
		}
		tagCounts := make(map[string]int)
		metaKeyCounts := make(map[string]int)
		textRecords := make([]ledger.SuggestionRecord, 0, len(exps)+len(rules))
		for _, exp := range exps {
			for _, tag := range ledger.NormalizeTags(parseTagsJSON(exp.TagsJson)) {
				tagCounts[tag]++
			}
			for key := range parseMetadataJSON(exp.MetadataJson) {
				trimmed := strings.TrimSpace(key)
				if trimmed != "" {
					metaKeyCounts[trimmed]++
				}
			}
			textRecords = append(textRecords, ledger.SuggestionRecord{
				Payee:       exp.Payee,
				Description: exp.Description,
				Date:        exp.ExpenseDate,
			})
		}
		for _, rule := range rules {
			if rule.Active != 1 {
				continue
			}
			for _, tag := range ledger.NormalizeTags(parseTagsJSON(rule.TagsJson)) {
				tagCounts[tag]++
			}
			ruleDate := rule.UpdatedAt
			if len(ruleDate) >= 10 {
				ruleDate = ruleDate[:10]
			} else {
				ruleDate = rule.NextRunDate
			}
			textRecords = append(textRecords, ledger.SuggestionRecord{
				Payee:       rule.Payee,
				Description: rule.Description,
				Date:        ruleDate,
			})
		}
		rankedText := ledger.RankPayeeDescriptionSuggestions(textRecords, maxGroupSuggestions, maxGroupSuggestions, 10)
		out.Body.Tags = rankSuggestions(tagCounts, maxGroupSuggestions)
		out.Body.MetadataKeys = rankSuggestions(metaKeyCounts, maxGroupSuggestions)
		out.Body.Payees = rankedText.Payees
		out.Body.Descriptions = rankedText.Descriptions
		out.Body.PayeeDescriptions = rankedText.PayeeDescriptions
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "list group suggestions failed", "failed to load group suggestions")
	}
	return out, nil
}

func (s *server) handleGetExpense(ctx context.Context, in *expensePathInput) (*expenseDetailOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	var detail ExpenseDetailDTO
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		d, err := s.loadExpenseDetailTx(ctx, q, group.ID, in.ExpenseID, caller.ID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		detail = d
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "get expense failed", "failed to load expense")
	}
	return &expenseDetailOutput{Body: detail}, nil
}
