package api

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"maps"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
	"github.com/nathanperkins/splitledger/internal/storage"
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

// GroupSuggestionsResponse returns distinct group tags and metadata keys for autocomplete.
type GroupSuggestionsResponse struct {
	Tags         []string `json:"tags" doc:"Distinct normalized tags used in non-deleted expenses and active recurring rules, ranked by frequency then alphabetically (max 200)"`
	MetadataKeys []string `json:"metadata_keys" doc:"Distinct metadata keys used in non-deleted expenses, ranked by frequency then alphabetically (max 200)"`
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
		Payee              string             `json:"payee,omitempty" maxLength:"120" doc:"Optional payee name (payee or description is required)"`
		Description        string             `json:"description,omitempty" maxLength:"200" doc:"Optional expense description (payee or description is required)"`
		ExpenseDate        string             `json:"expense_date" maxLength:"10" doc:"ISO date (YYYY-MM-DD)"`
		Icon               string             `json:"icon,omitempty" maxLength:"32" doc:"Optional emoji icon (auto-suggested if omitted)"`
		Category           string             `json:"category,omitempty" maxLength:"40" doc:"Optional exclusive category (auto-suggested if omitted)"`
		Tags               []string           `json:"tags,omitempty" maxItems:"20" doc:"Optional freeform tags (max 20, <= 64 bytes each)"`
		Metadata           map[string]string  `json:"metadata,omitempty" doc:"Optional arbitrary key/value metadata (max 30 entries)"`
		AmountMinor        int64              `json:"amount_minor,omitempty" minimum:"0" doc:"Total amount in cents (optional only for itemized mode)"`
		Currency           *string            `json:"currency,omitempty" maxLength:"8" doc:"ISO currency code (USD or JPY; defaults to group primary currency)"`
		FXRate             *string            `json:"fx_rate,omitempty" maxLength:"64" doc:"Optional manual exchange rate override (1 input currency = rate group currency)"`
		FXRateDate         *string            `json:"fx_rate_date,omitempty" maxLength:"10" doc:"Optional ISO date (YYYY-MM-DD) for manual FX rate"`
		PaidByUserID       string             `json:"paid_by_user_id" minLength:"1" maxLength:"128" doc:"User ID of the payer"`
		SplitMode          string             `json:"split_mode,omitempty" enum:"equal,exact,percent,shares,itemized,personal" doc:"Split mode (omit to apply group default)"`
		Participants       []string           `json:"participants,omitempty" maxItems:"50" doc:"Participant IDs for equal splits"`
		ExactMinor         map[string]int64   `json:"exact_minor,omitempty" doc:"Exact minor-unit amounts per user ID"`
		Percents           map[string]float64 `json:"percents,omitempty" doc:"Percentages per user ID (summing to 100)"`
		Shares             map[string]float64 `json:"shares,omitempty" doc:"Positive share weights per user ID"`
		Items              []ExpenseItemDTO   `json:"items,omitempty" maxItems:"200" doc:"Optional line items (used for split math in itemized mode; stored for visibility and item refunds in any mode)"`
		TaxMinor           int64              `json:"tax_minor,omitempty" minimum:"0" doc:"Optional tax amount in minor units"`
		TipMinor           int64              `json:"tip_minor,omitempty" minimum:"0" doc:"Optional tip amount in minor units"`
		ReceiptURI         string             `json:"receipt_uri,omitempty" maxLength:"256" doc:"Optional local:// receipt attachment URI"`
		ReceiptURIs        []string           `json:"receipt_uris,omitempty" maxItems:"10" doc:"Optional ordered local:// receipt attachment URIs (max 10; page 1 syncs to receipt_uri)"`
		Comment            string             `json:"comment,omitempty" maxLength:"2000" doc:"Optional initial comment"`
		RepeatMonthly      bool               `json:"repeat_monthly,omitempty" doc:"When true, creates a recurring bill rule starting at the next cycle (unsupported for itemized expenses)"`
		RecurringFrequency string             `json:"recurring_frequency,omitempty" enum:"weekly,biweekly,monthly,quarterly,yearly" doc:"Recurrence cadence when repeat_monthly is true (defaults to monthly)"`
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
	tags, icon := ledger.SuggestTags(expenseMatchKey(payee, desc), history)
	if len(tags) == 0 && payee != "" && desc != "" {
		descTags, descIcon := ledger.SuggestTags(desc, history)
		if len(descTags) > 0 {
			tags = descTags
		}
		if icon == "" || icon == "🧾" {
			icon = descIcon
		}
	}
	if tags == nil {
		tags = []string{}
	}
	groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
	groupCategoryIcons := parseGroupCategoryIconsJSON(group.CategoryIconsJson, groupCats)
	category, catIcon := ledger.SuggestCategoryFromFields(payee, desc, tags, buildCategoryHistory(exps), groupCats)
	tags = ledger.FilterCategoryDuplicateTags(tags, category)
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
			Tags:         []string{},
			MetadataKeys: []string{},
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
		}
		for _, rule := range rules {
			if rule.Active != 1 {
				continue
			}
			for _, tag := range ledger.NormalizeTags(parseTagsJSON(rule.TagsJson)) {
				tagCounts[tag]++
			}
		}
		out.Body.Tags = rankSuggestions(tagCounts, maxGroupSuggestions)
		out.Body.MetadataKeys = rankSuggestions(metaKeyCounts, maxGroupSuggestions)
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("list group suggestions failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load group suggestions")
	}
	return out, nil
}

type createExpenseHook func(ctx context.Context, q *sqlc.Queries, caller *sqlc.User, group sqlc.Group, members groupMembersData, canonicalTotal int64) error

type expenseWindowGuard func(ctx context.Context, q *sqlc.Queries, caller *sqlc.User, group sqlc.Group, existing sqlc.Expense, spRows []sqlc.ExpenseSplit) error

const (
	idempotencyScopeCreateExpense = "create_expense"
	maxIdempotencyKeyLen          = 128
	idempotencyKeyTTL             = 30 * 24 * time.Hour
	idempotencyCleanupInterval    = time.Hour
)

func (s *server) maybeCleanupIdempotencyKeys(now time.Time) {
	if s.deps.Queries == nil {
		return
	}
	s.idempotencyCleanupMu.Lock()
	if s.idempotencyCleanupRunning || (!s.lastIdempotencyCleanup.IsZero() && now.Sub(s.lastIdempotencyCleanup) < idempotencyCleanupInterval) {
		s.idempotencyCleanupMu.Unlock()
		return
	}
	s.idempotencyCleanupRunning = true
	s.idempotencyCleanupMu.Unlock()

	cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cutoff := now.Add(-idempotencyKeyTTL).UTC().Format(db.FixedWidthRFC3339Layout)
	_, err := s.deps.Queries.PruneIdempotencyKeys(cleanupCtx, cutoff)

	s.idempotencyCleanupMu.Lock()
	s.idempotencyCleanupRunning = false
	if err == nil {
		s.lastIdempotencyCleanup = now
	}
	s.idempotencyCleanupMu.Unlock()

	if err != nil {
		log.Printf("idempotency key opportunistic cleanup failed: %v", err)
	}
}

func validateIdempotencyKey(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxIdempotencyKeyLen {
		return "", fmt.Errorf("Idempotency-Key must be 1-%d characters", maxIdempotencyKeyLen)
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if isAlphaNum || c == '.' || c == '_' || c == ':' || c == '-' {
			continue
		}
		return "", fmt.Errorf("Idempotency-Key contains invalid character; use only letters, digits, '.', '_', ':', or '-'")
	}
	return trimmed, nil
}

func (s *server) lookupIdempotentExpenseTx(
	ctx context.Context,
	q *sqlc.Queries,
	userID, groupID, key string,
) (ExpenseDetailDTO, bool, error) {
	row, err := q.GetIdempotencyKey(ctx, sqlc.GetIdempotencyKeyParams{
		UserID:  userID,
		GroupID: groupID,
		Scope:   idempotencyScopeCreateExpense,
		Key:     key,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ExpenseDetailDTO{}, false, nil
		}
		return ExpenseDetailDTO{}, false, err
	}
	detail, err := s.loadExpenseDetailTx(ctx, q, groupID, row.ResourceID, userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ExpenseDetailDTO{}, false, huma.Error409Conflict("idempotency key references a missing expense")
		}
		return ExpenseDetailDTO{}, false, err
	}
	return detail, true, nil
}

func (s *server) handleCreateExpense(ctx context.Context, in *createExpenseInput) (*createExpenseOutput, error) {
	out, replayed, err := s.createExpenseCore(ctx, in, nil, nil)
	if err != nil {
		return nil, err
	}
	status := http.StatusCreated
	if replayed {
		status = http.StatusOK
	}
	return &createExpenseOutput{Status: status, Body: out.Body}, nil
}

func (s *server) createExpenseWithFX(ctx context.Context, in *createExpenseInput, preResolvedFX *resolvedFX, beforeInsert createExpenseHook) (*expenseDetailOutput, error) {
	out, _, err := s.createExpenseCore(ctx, in, preResolvedFX, beforeInsert)
	return out, err
}

func (s *server) createExpenseCore(ctx context.Context, in *createExpenseInput, preResolvedFX *resolvedFX, beforeInsert createExpenseHook) (*expenseDetailOutput, bool, error) {
	preCaller, preGroup, err := s.requireGroupMember(ctx, in.GroupID)
	if err != nil {
		return nil, false, err
	}

	idempotencyKey, err := validateIdempotencyKey(in.IdempotencyKey)
	if err != nil {
		return nil, false, huma.Error422UnprocessableEntity(err.Error())
	}

	// Short-circuit replays before validation/FX lookup so retries succeed even if FX provider is unavailable.
	if idempotencyKey != "" {
		var (
			replayedDetail ExpenseDetailDTO
			found          bool
		)
		readErr := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
			var lookupErr error
			replayedDetail, found, lookupErr = s.lookupIdempotentExpenseTx(ctx, q, preCaller.ID, preGroup.ID, idempotencyKey)
			return lookupErr
		})
		if readErr != nil {
			var statusErr huma.StatusError
			if errors.As(readErr, &statusErr) {
				return nil, false, readErr
			}
			log.Printf("idempotency lookup failed: %v", readErr)
			return nil, false, huma.Error500InternalServerError("failed to check idempotency key")
		}
		if found {
			return &expenseDetailOutput{Body: replayedDetail}, true, nil
		}
	}

	payee, desc, err := validatePayeeAndDescription(in.Body.Payee, in.Body.Description)
	if err != nil {
		return nil, false, huma.Error422UnprocessableEntity(err.Error())
	}
	expDate, err := validateISODate(in.Body.ExpenseDate)
	if err != nil {
		return nil, false, huma.Error422UnprocessableEntity(err.Error())
	}
	groupCurrency := strings.TrimSpace(preGroup.Currency)
	if groupCurrency == "" {
		groupCurrency = ledger.DefaultCurrency
	}
	inputCurrency, err := validateCurrencyPtr(in.Body.Currency, groupCurrency)
	if err != nil {
		return nil, false, huma.Error422UnprocessableEntity(err.Error())
	}
	normTags, err := validateTags(in.Body.Tags)
	if err != nil {
		return nil, false, huma.Error422UnprocessableEntity(err.Error())
	}
	metadata, err := validateMetadata(in.Body.Metadata)
	if err != nil {
		return nil, false, huma.Error422UnprocessableEntity(err.Error())
	}

	paidBy := strings.TrimSpace(in.Body.PaidByUserID)
	receiptURIs, err := resolveExpenseReceiptURIs(in.Body.ReceiptURI, in.Body.ReceiptURIs, in.Body.ReceiptURIs != nil)
	if err != nil {
		return nil, false, err
	}
	for _, u := range receiptURIs {
		if _, err := storage.ParseLocalURI(u); err != nil {
			return nil, false, huma.Error422UnprocessableEntity(err.Error())
		}
	}
	var receiptURI sql.NullString
	if len(receiptURIs) > 0 {
		receiptURI = sql.NullString{String: receiptURIs[0], Valid: true}
	}

	// Fetch/validate FX rate strictly BEFORE acquiring the SQLite write lock.
	var fxRes resolvedFX
	if preResolvedFX != nil {
		fxRes = *preResolvedFX
	} else {
		fxRes, err = s.resolveFXInput(ctx, inputCurrency, groupCurrency, expDate, in.Body.AmountMinor, in.Body.FXRate, in.Body.FXRateDate)
		if err != nil {
			return nil, false, err
		}
	}
	if fxRes.isForeign && strings.TrimSpace(in.Body.SplitMode) == string(ledger.SplitItemized) {
		return nil, false, huma.Error422UnprocessableEntity("foreign-currency itemized expenses are not supported; enter line items in " + groupCurrency)
	}
	exactMinor, err := resolveExactSplitsForFX(in.Body.ExactMinor, fxRes)
	if err != nil {
		return nil, false, huma.Error422UnprocessableEntity(err.Error())
	}
	canonicalAmount := fxRes.canonicalAmountMinor

	commentText := strings.TrimSpace(in.Body.Comment)
	icon := strings.TrimSpace(in.Body.Icon)

	var (
		detail    ExpenseDetailDTO
		actorID   string
		groupName string
		pushBody  string
		replayed  bool
	)
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		if idempotencyKey != "" {
			existingDetail, found, lookupErr := s.lookupIdempotentExpenseTx(ctx, q, caller.ID, group.ID, idempotencyKey)
			if lookupErr != nil {
				return lookupErr
			}
			if found {
				detail = existingDetail
				replayed = true
				return nil
			}
		}
		txGroupCurr := strings.TrimSpace(group.Currency)
		if txGroupCurr == "" {
			txGroupCurr = ledger.DefaultCurrency
		}
		if txGroupCurr != fxRes.canonicalCurrency {
			return huma.Error409Conflict("group currency changed while saving expense; please retry")
		}
		actorID = caller.ID
		groupName = group.Name
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		if _, ok := members.Set[paidBy]; !ok {
			return huma.Error422UnprocessableEntity("paid_by_user_id must be a group member")
		}
		for _, u := range receiptURIs {
			if err := verifyReceiptURIForGroupTx(ctx, q, group.ID, u, ""); err != nil {
				return err
			}
		}

		mode, splitRes, dtoItems, err := computeSplitsForCreate(
			group, members,
			canonicalAmount, in.Body.PaidByUserID, in.Body.SplitMode,
			in.Body.Participants, exactMinor, in.Body.Percents, in.Body.Shares,
			in.Body.Items, in.Body.TaxMinor, in.Body.TipMinor,
		)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		if beforeInsert != nil {
			if err := beforeInsert(ctx, q, caller, group, members, splitRes.TotalMinor); err != nil {
				return err
			}
		}

		if in.Body.RepeatMonthly && mode == string(ledger.SplitItemized) {
			return huma.Error422UnprocessableEntity("repeat_monthly is not supported for itemized expenses")
		}

		groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
		var activeExps []sqlc.Expense
		loadActiveExps := func() ([]sqlc.Expense, error) {
			if activeExps != nil {
				return activeExps, nil
			}
			rows, listErr := q.ListGroupActiveExpenses(ctx, group.ID)
			if listErr != nil {
				return nil, listErr
			}
			activeExps = rows
			return activeExps, nil
		}

		var category string
		if strings.TrimSpace(in.Body.Category) != "" {
			resolved, catErr := ledger.ResolveCategory(in.Body.Category, groupCats)
			if catErr != nil {
				return huma.Error422UnprocessableEntity(catErr.Error())
			}
			category = resolved
		} else {
			exps, listErr := loadActiveExps()
			if listErr != nil {
				return listErr
			}
			suggestedCat, _ := ledger.SuggestCategoryFromFields(payee, desc, normTags, buildCategoryHistory(exps), groupCats)
			category = suggestedCat
		}

		dtoItems, err = normalizeExpenseItemCategories(dtoItems, nil, category, groupCats)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		now := db.NowRFC3339()
		expID := db.NewID()
		taxMinor := in.Body.TaxMinor
		tipMinor := in.Body.TipMinor

		var createdRule *sqlc.RecurringRule
		if in.Body.RepeatMonthly {
			frequency, err := ledger.ValidateRecurringFrequency(in.Body.RecurringFrequency)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			dayOfMonth, err := dayOfMonthFromISODate(expDate)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			nextRunDate, err := ledger.AdvanceRecurringDate(expDate, dayOfMonth, frequency)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			ruleSplitMode, ruleSplitCfg := buildRecurringSplitConfig(
				in.Body.SplitMode, mode, splitRes,
				in.Body.Participants, exactMinor, in.Body.Percents, in.Body.Shares,
			)
			ruleRow, err := q.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
				ID:              db.NewID(),
				GroupID:         group.ID,
				Payee:           payee,
				Description:     desc,
				Icon:            icon,
				Category:        category,
				TagsJson:        marshalJSONString(normTags, "[]"),
				AmountMinor:     splitRes.TotalMinor,
				Currency:        fxRes.canonicalCurrency,
				PaidByUserID:    paidBy,
				SplitMode:       ruleSplitMode,
				SplitConfigJson: marshalJSONString(ruleSplitCfg, "{}"),
				Frequency:       frequency,
				DayOfMonth:      int64(dayOfMonth),
				NextRunDate:     nextRunDate,
				Active:          1,
				CreatedBy:       caller.ID,
				CreatedAt:       now,
				UpdatedAt:       now,
			})
			if err != nil {
				return err
			}
			createdRule = &ruleRow
		}

		var recurringRuleIDNull sql.NullString
		if createdRule != nil {
			recurringRuleIDNull = sql.NullString{String: createdRule.ID, Valid: true}
		}

		if _, err := q.CreateExpense(ctx, sqlc.CreateExpenseParams{
			ID:                expID,
			GroupID:           group.ID,
			Payee:             payee,
			Description:       desc,
			Icon:              icon,
			Category:          category,
			TagsJson:          marshalJSONString(normTags, "[]"),
			MetadataJson:      marshalJSONString(metadata, "{}"),
			ExpenseDate:       expDate,
			AmountMinor:       splitRes.TotalMinor,
			Currency:          fxRes.canonicalCurrency,
			PaidByUserID:      paidBy,
			SplitMode:         mode,
			TaxMinor:          taxMinor,
			TipMinor:          tipMinor,
			ReceiptUri:        receiptURI,
			ImportFingerprint: nullableFingerprint(expDate, splitRes.TotalMinor, expenseMatchKey(payee, desc)),
			RecurringRuleID:   recurringRuleIDNull,
			DeletedAt:         sql.NullString{},
			CreatedBy:         caller.ID,
			CreatedAt:         now,
			UpdatedAt:         now,
		}); err != nil {
			if isSQLiteUniqueConstraintError(err) {
				return huma.Error409Conflict("receipt_uri is already attached to another expense")
			}
			return err
		}
		if len(receiptURIs) > 0 {
			if err := syncExpenseAttachmentsTx(ctx, q, expID, receiptURIs, now); err != nil {
				return err
			}
		}
		if fxRes.isForeign {
			origAmt, origCurr, fxRate, fxRateDate, fxSource := fxRes.dbColumns()
			if _, err := q.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
				Currency:            fxRes.canonicalCurrency,
				OriginalAmountMinor: origAmt,
				OriginalCurrency:    origCurr,
				FxRate:              fxRate,
				FxRateDate:          fxRateDate,
				FxSource:            fxSource,
				UpdatedAt:           now,
				ID:                  expID,
				GroupID:             group.ID,
			}); err != nil {
				return err
			}
		}

		for _, sh := range splitRes.Shares {
			if err := q.InsertExpenseSplit(ctx, sqlc.InsertExpenseSplitParams{
				ID:         db.NewID(),
				ExpenseID:  expID,
				UserID:     sh.UserID,
				OwedMinor:  sh.OwedMinor,
				ShareValue: sh.ShareValue,
			}); err != nil {
				return err
			}
		}

		for _, it := range dtoItems {
			if err := q.InsertExpenseItem(ctx, sqlc.InsertExpenseItemParams{
				ID:                  it.ID,
				ExpenseID:           expID,
				Name:                it.Name,
				AmountMinor:         it.AmountMinor,
				Quantity:            int64(it.Quantity),
				AssignedUserIdsJson: marshalJSONString(it.AssignedUserIDs, "[]"),
				Category:            it.Category,
				AllocationMode:      string(ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode)))),
			}); err != nil {
				return err
			}
		}

		title := expenseDisplayTitle(payee, desc)
		var auditOrigAmt *int64
		var auditOrigCurr, auditFXRate, auditFXDate, auditFXSrc string
		if fxRes.isForeign {
			v := fxRes.originalAmountMinor
			auditOrigAmt = &v
			auditOrigCurr = fxRes.originalCurrency
			auditFXRate = fxRes.fxRate
			auditFXDate = fxRes.fxRateDate
			auditFXSrc = fxRes.fxSource
		}
		auditAfter := expenseAuditState{
			Payee:               payee,
			Description:         desc,
			Icon:                icon,
			ExpenseDate:         expDate,
			AmountMinor:         splitRes.TotalMinor,
			Currency:            fxRes.canonicalCurrency,
			OriginalAmountMinor: auditOrigAmt,
			OriginalCurrency:    auditOrigCurr,
			FXRate:              auditFXRate,
			FXRateDate:          auditFXDate,
			FXSource:            auditFXSrc,
			PaidByUserID:        paidBy,
			SplitMode:           mode,
			Splits:              splitRes.OwedByUser,
			Category:            category,
			Tags:                normTags,
			Metadata:            metadata,
			ReceiptURI:          receiptURI.String,
		}
		summary := fmt.Sprintf("%s added %s (%s)", caller.Name, title, ledger.FormatMinorCurrency(splitRes.TotalMinor, fxRes.canonicalCurrency))
		pushBody = summary
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    expID,
			Action:      "created",
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{String: marshalJSONString(auditAfter, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		if createdRule != nil {
			ruleDTO := recurringRuleToDTO(*createdRule, members.Names, "")
			ruleDTO.InstanceCount = 1
			recurringAudit := struct {
				RecurringRuleDTO
				SourceExpenseID string `json:"source_expense_id"`
			}{
				RecurringRuleDTO: ruleDTO,
				SourceExpenseID:  expID,
			}
			if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
				ID:          db.NewID(),
				GroupID:     group.ID,
				EntityType:  "recurring",
				EntityID:    createdRule.ID,
				Action:      "recurring_created",
				ActorUserID: caller.ID,
				Summary:     fmt.Sprintf("%s set %s (%s) to repeat %s", caller.Name, title, ledger.FormatMinorCurrency(splitRes.TotalMinor, fxRes.canonicalCurrency), createdRule.Frequency),
				BeforeJson:  sql.NullString{},
				AfterJson:   sql.NullString{String: marshalJSONString(recurringAudit, "{}"), Valid: true},
				CreatedAt:   now,
			}); err != nil {
				return err
			}
		}

		if commentText != "" {
			cNow := db.NowRFC3339()
			if _, err := q.CreateExpenseComment(ctx, sqlc.CreateExpenseCommentParams{
				ID:        db.NewID(),
				ExpenseID: expID,
				UserID:    caller.ID,
				Body:      commentText,
				CreatedAt: cNow,
			}); err != nil {
				return err
			}
			if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
				ID:          db.NewID(),
				GroupID:     group.ID,
				EntityType:  "expense",
				EntityID:    expID,
				Action:      "comment",
				ActorUserID: caller.ID,
				Summary:     commentText,
				BeforeJson:  sql.NullString{},
				AfterJson:   sql.NullString{},
				CreatedAt:   cNow,
			}); err != nil {
				return err
			}
		}

		if idempotencyKey != "" {
			if err := q.InsertIdempotencyKey(ctx, sqlc.InsertIdempotencyKeyParams{
				UserID:     caller.ID,
				GroupID:    group.ID,
				Scope:      idempotencyScopeCreateExpense,
				Key:        idempotencyKey,
				ResourceID: expID,
				CreatedAt:  now,
			}); err != nil {
				return err
			}
		}

		detail, err = s.loadExpenseDetailTx(ctx, q, group.ID, expID, caller.ID)
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPPossibleDuplicate) {
			return nil, false, err
		}
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, false, err
		}
		log.Printf("create expense failed: %v", err)
		return nil, false, huma.Error500InternalServerError("failed to create expense")
	}

	if replayed {
		return &expenseDetailOutput{Body: detail}, true, nil
	}

	s.notifyGroupChanged(in.GroupID)
	s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
		Title: groupName,
		Body:  pushBody,
		URL:   expenseURL(in.GroupID, detail.ID),
		Tag:   "expense-" + detail.ID,
	})
	s.checkAndNotifyBudgetThresholds(ctx, in.GroupID, detail.ExpenseDate)
	if idempotencyKey != "" {
		s.maybeCleanupIdempotencyKeys(time.Now().UTC())
	}

	return &expenseDetailOutput{Body: detail}, false, nil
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
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("get expense failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load expense")
	}
	return &expenseDetailOutput{Body: detail}, nil
}

type expensePatchFXPrep struct {
	fxUpdate            *resolvedFX
	expectedGroupCurr   string
	usedExistingOrigAmt bool
	existingOrigAmt     int64
	existingOrigCurr    string
	usedExistingExpDate bool
	existingExpDate     string
}

func (s *server) prepareExpensePatchFX(
	ctx context.Context,
	groupID string,
	expenseID string,
	fields expenseEditFieldsBody,
) (expensePatchFXPrep, error) {
	touchesFX := fields.Currency != nil || fields.AmountMinor != nil || fields.FXRate != nil || fields.FXRateDate != nil
	if !touchesFX {
		return expensePatchFXPrep{}, nil
	}

	// Validate explicit currency syntax up front (e.g. rejects "EUR" or "   ").
	if fields.Currency != nil {
		if _, err := ledger.ValidateSupportedCurrency(*fields.Currency); err != nil {
			return expensePatchFXPrep{}, huma.Error422UnprocessableEntity(err.Error())
		}
	}

	var (
		group    sqlc.Group
		existing sqlc.Expense
	)
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		_, g, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      expenseID,
			GroupID: g.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		if exp.DeletedAt.Valid {
			return huma.Error409Conflict("cannot edit a deleted expense")
		}
		group = g
		existing = exp
		return nil
	})
	if err != nil {
		return expensePatchFXPrep{}, err
	}

	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}

	effDate := existing.ExpenseDate
	usedExistingExpDate := fields.ExpenseDate == nil
	if fields.ExpenseDate != nil {
		parsed, err := validateISODate(*fields.ExpenseDate)
		if err != nil {
			return expensePatchFXPrep{}, huma.Error422UnprocessableEntity(err.Error())
		}
		effDate = parsed
	}

	var inputCurr string
	switch {
	case fields.Currency != nil:
		inputCurr, _ = ledger.ValidateSupportedCurrency(*fields.Currency)
	case (fields.FXRate != nil && strings.TrimSpace(*fields.FXRate) != "") || (fields.FXRateDate != nil && strings.TrimSpace(*fields.FXRateDate) != "" && fields.AmountMinor == nil):
		if existing.OriginalCurrency.Valid && existing.OriginalCurrency.String != groupCurr {
			inputCurr = existing.OriginalCurrency.String
		} else {
			inputCurr = groupCurr
		}
	default:
		// Editing amount_minor without specifying currency edits the canonical group-currency amount
		// and clears any stale FX metadata.
		inputCurr = groupCurr
	}

	var (
		origAmt             int64
		usedExistingOrigAmt bool
	)
	if inputCurr != groupCurr {
		if fields.AmountMinor != nil {
			origAmt = *fields.AmountMinor
		} else if existing.OriginalCurrency.Valid && existing.OriginalCurrency.String == inputCurr && existing.OriginalAmountMinor.Valid {
			origAmt = existing.OriginalAmountMinor.Int64
			usedExistingOrigAmt = true
		} else {
			return expensePatchFXPrep{}, huma.Error422UnprocessableEntity("amount_minor is required when changing expense currency to " + inputCurr)
		}
	} else if fields.AmountMinor != nil {
		origAmt = *fields.AmountMinor
	}

	manualRate := fields.FXRate
	if manualRate == nil && inputCurr != groupCurr && fields.Currency == nil && fields.AmountMinor == nil && fields.FXRateDate != nil &&
		existing.OriginalCurrency.Valid && existing.OriginalCurrency.String == inputCurr && existing.FxSource == fx.SourceManual && existing.FxRate.Valid {
		r := existing.FxRate.String
		manualRate = &r
	}

	fxRes, err := s.resolveFXInput(ctx, inputCurr, groupCurr, effDate, origAmt, manualRate, fields.FXRateDate)
	if err != nil {
		return expensePatchFXPrep{}, err
	}
	return expensePatchFXPrep{
		fxUpdate:            &fxRes,
		expectedGroupCurr:   groupCurr,
		usedExistingOrigAmt: usedExistingOrigAmt,
		existingOrigAmt:     existing.OriginalAmountMinor.Int64,
		existingOrigCurr:    existing.OriginalCurrency.String,
		usedExistingExpDate: usedExistingExpDate && fxRes.isForeign,
		existingExpDate:     existing.ExpenseDate,
	}, nil
}

func (s *server) handlePreviewEditExpense(ctx context.Context, in *patchExpenseInput) (*editPreviewOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	fxPrep, err := s.prepareExpensePatchFX(ctx, in.GroupID, in.ExpenseID, in.Body)
	if err != nil {
		return nil, err
	}

	var resp EditPreviewResponse
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		if fxPrep.fxUpdate != nil {
			txGroupCurr := strings.TrimSpace(group.Currency)
			if txGroupCurr == "" {
				txGroupCurr = ledger.DefaultCurrency
			}
			if txGroupCurr != fxPrep.expectedGroupCurr {
				return huma.Error409Conflict("group currency changed while previewing edit; please retry")
			}
		}
		existing, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      in.ExpenseID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		if existing.DeletedAt.Valid {
			return huma.Error409Conflict("cannot edit a deleted expense")
		}

		mergedPayee := existing.Payee
		if in.Body.Payee != nil {
			mergedPayee = *in.Body.Payee
		}
		mergedDesc := existing.Description
		if in.Body.Description != nil {
			mergedDesc = *in.Body.Description
		}
		if _, _, err := validatePayeeAndDescription(mergedPayee, mergedDesc); err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}
		if in.Body.ExpenseDate != nil {
			if _, err := validateISODate(*in.Body.ExpenseDate); err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}
		if _, err := validateCurrencyPtr(in.Body.Currency, existing.Currency); err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}
		if in.Body.Category != nil {
			if _, err := resolvePatchedCategory(in.Body.Category, existing.Category, parseGroupCategoriesJSON(group.CategoriesJson)); err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}
		if in.Body.Tags != nil {
			if _, err := validateTags(in.Body.Tags); err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}
		if in.Body.Metadata != nil {
			if _, err := validateMetadata(in.Body.Metadata); err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}
		if in.Body.ReceiptURIs != nil {
			previewURIs, err := resolveExpenseReceiptURIs("", in.Body.ReceiptURIs, true)
			if err != nil {
				return err
			}
			for _, u := range previewURIs {
				if err := verifyReceiptURIForGroupTx(ctx, q, group.ID, u, existing.ID); err != nil {
					return err
				}
			}
		} else if in.Body.ReceiptURI != nil {
			if rawURI := strings.TrimSpace(*in.Body.ReceiptURI); rawURI != "" {
				if err := verifyReceiptURIForGroupTx(ctx, q, group.ID, rawURI, existing.ID); err != nil {
					return err
				}
			}
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		paidBy := existing.PaidByUserID
		if in.Body.PaidByUserID != nil {
			paidBy = strings.TrimSpace(*in.Body.PaidByUserID)
			if _, ok := members.Set[paidBy]; !ok {
				return huma.Error422UnprocessableEntity("paid_by_user_id must be a group member")
			}
		}

		existingSplits, err := q.ListExpenseSplits(ctx, existing.ID)
		if err != nil {
			return err
		}
		existingItems, err := q.ListExpenseItems(ctx, existing.ID)
		if err != nil {
			return err
		}

		patchAmountMinor := in.Body.AmountMinor
		patchExactMinor := in.Body.ExactMinor
		if fxPrep.fxUpdate != nil && fxPrep.fxUpdate.isForeign {
			effMode := existing.SplitMode
			if in.Body.SplitMode != nil && strings.TrimSpace(*in.Body.SplitMode) != "" {
				effMode = strings.TrimSpace(*in.Body.SplitMode)
			}
			if effMode == string(ledger.SplitItemized) {
				return huma.Error422UnprocessableEntity("foreign-currency itemized expenses are not supported; enter line items in " + fxPrep.fxUpdate.canonicalCurrency)
			}
			canon := fxPrep.fxUpdate.canonicalAmountMinor
			patchAmountMinor = &canon
			convertedExact, convErr := resolveExactSplitsForFX(patchExactMinor, *fxPrep.fxUpdate)
			if convErr != nil {
				return huma.Error422UnprocessableEntity(convErr.Error())
			}
			patchExactMinor = convertedExact
		}

		_, splitRes, dtoItems, _, _, itemsReplaced, err := computeSplitsForPatch(existing, existingSplits, existingItems, members, splitPatchParams{
			AmountMinor:  patchAmountMinor,
			PaidByUserID: in.Body.PaidByUserID,
			SplitMode:    in.Body.SplitMode,
			Participants: in.Body.Participants,
			ExactMinor:   patchExactMinor,
			Percents:     in.Body.Percents,
			Shares:       in.Body.Shares,
			Items:        in.Body.Items,
			TaxMinor:     in.Body.TaxMinor,
			TipMinor:     in.Body.TipMinor,
		})
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}
		if itemsReplaced && len(dtoItems) > 0 {
			groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
			parentCat, err := resolvePatchedCategory(in.Body.Category, existing.Category, groupCats)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			existingItemsByID := make(map[string]sqlc.ExpenseItem, len(existingItems))
			for _, it := range existingItems {
				existingItemsByID[it.ID] = it
			}
			if _, err := normalizeExpenseItemCategories(dtoItems, existingItemsByID, parentCat, groupCats); err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}

		updatedSplitsDTO := make([]ExpenseSplitDTO, 0, len(splitRes.Shares))
		for _, sh := range splitRes.Shares {
			updatedSplitsDTO = append(updatedSplitsDTO, ExpenseSplitDTO{
				UserID:     sh.UserID,
				UserName:   members.Names[sh.UserID],
				OwedMinor:  sh.OwedMinor,
				ShareValue: sh.ShareValue,
			})
		}

		snaps, err := q.ListLatestSnapshotsForExpense(ctx, sqlc.ListLatestSnapshotsForExpenseParams{
			GroupID:   group.ID,
			ExpenseID: existing.ID,
		})
		if err != nil {
			return err
		}
		openAdjs, err := q.ListOpenAdjustmentsForExpense(ctx, sqlc.ListOpenAdjustmentsForExpenseParams{
			GroupID:   group.ID,
			ExpenseID: existing.ID,
		})
		if err != nil {
			return err
		}
		hasOpenAdj := make(map[string]bool, len(openAdjs))
		for _, adj := range openAdjs {
			hasOpenAdj[adj.AffectedUserID] = true
		}

		previewExp := ledger.Expense{
			ID:           existing.ID,
			AmountMinor:  splitRes.TotalMinor,
			PaidByUserID: paidBy,
			OwedByUser:   splitRes.OwedByUser,
			Deleted:      false,
		}

		previews := []EditPreviewDTO{}
		var callerPreview *EditPreviewDTO
		for _, snap := range snaps {
			updatedNet := ledger.ExpenseUserNet(previewExp, snap.UserID)
			delta := updatedNet - snap.UserNetMinor
			if delta == 0 && !hasOpenAdj[snap.UserID] {
				continue
			}
			dto := EditPreviewDTO{
				AffectedUserID:             snap.UserID,
				AffectedUserName:           members.Names[snap.UserID],
				BaselineCheckpointID:       snap.UserCheckpointID,
				BaselineCheckpointLabel:    checkpointLabel(int(snap.CheckpointSeq)),
				BaselineSettledDate:        snap.CheckpointSettledDate,
				AlreadySettledTotalMinor:   snap.TotalMinor,
				AlreadySettledUserNetMinor: snap.UserNetMinor,
				UpdatedTotalMinor:          splitRes.TotalMinor,
				UpdatedUserNetMinor:        updatedNet,
				WillSettleNextDeltaMinor:   delta,
				CreatesOrUpdatesAdjustment: delta != 0,
				RemovesExistingAdjustment:  delta == 0 && hasOpenAdj[snap.UserID],
			}
			previews = append(previews, dto)
			if snap.UserID == caller.ID {
				cp := dto
				callerPreview = &cp
			}
		}

		resp = EditPreviewResponse{
			UpdatedAmountMinor: splitRes.TotalMinor,
			UpdatedSplits:      updatedSplitsDTO,
			Previews:           previews,
			CallerPreview:      callerPreview,
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("preview edit failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to preview edit")
	}

	return &editPreviewOutput{Body: resp}, nil
}

type expenseUpdateResult struct {
	Detail    ExpenseDetailDTO
	Updated   sqlc.Expense
	PushBody  string
	NoOp      bool
	AdjDelta  int64
	AdjDetail string
}

func nullInt64Equal(a, b sql.NullInt64) bool {
	return a.Valid == b.Valid && (!a.Valid || a.Int64 == b.Int64)
}

func nullStringEqual(a, b sql.NullString) bool {
	return a.Valid == b.Valid && (!a.Valid || a.String == b.String)
}

func stringSetsEqual(a, b []string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	sa := slices.Clone(a)
	sb := slices.Clone(b)
	slices.Sort(sa)
	slices.Sort(sb)
	sa = slices.Compact(sa)
	sb = slices.Compact(sb)
	return slices.Equal(sa, sb)
}

func expenseSplitsEqual(existing []sqlc.ExpenseSplit, next []ledger.SplitShare) bool {
	if len(existing) != len(next) {
		return false
	}
	byUser := make(map[string]sqlc.ExpenseSplit, len(existing))
	for _, sp := range existing {
		byUser[sp.UserID] = sp
	}
	if len(byUser) != len(existing) {
		return false
	}
	for _, sh := range next {
		prev, ok := byUser[sh.UserID]
		if !ok || prev.OwedMinor != sh.OwedMinor || prev.ShareValue != sh.ShareValue {
			return false
		}
	}
	return true
}

func expenseItemsEqual(existing []sqlc.ExpenseItem, next []ExpenseItemDTO) bool {
	if len(existing) != len(next) {
		return false
	}
	for i := range existing {
		oldIt := existing[i]
		newIt := next[i]
		oldMode := ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(oldIt.AllocationMode)))
		newMode := ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(newIt.AllocationMode)))
		if oldIt.ID != newIt.ID ||
			oldIt.Name != newIt.Name ||
			oldIt.AmountMinor != newIt.AmountMinor ||
			int(oldIt.Quantity) != newIt.Quantity ||
			strings.TrimSpace(oldIt.Category) != strings.TrimSpace(newIt.Category) ||
			oldMode != newMode ||
			!stringSetsEqual(parseStringSliceJSON(oldIt.AssignedUserIdsJson), newIt.AssignedUserIDs) {
			return false
		}
	}
	return true
}

type metadataPatch struct {
	set    map[string]string
	remove []string
}

func nonNilMetadata(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func validateMetadataPatch(rawSet map[string]string, rawRemove []string) (*metadataPatch, error) {
	var set map[string]string
	if len(rawSet) > 0 {
		validated, err := validateMetadata(rawSet)
		if err != nil {
			return nil, err
		}
		set = validated
	}
	remove, err := normalizeBulkMetadataRemoveKeys(rawRemove)
	if err != nil {
		return nil, err
	}
	if len(set) > 0 && len(remove) > 0 {
		var overlap []string
		for _, k := range remove {
			if _, dup := set[k]; dup {
				overlap = append(overlap, k)
			}
		}
		if len(overlap) > 0 {
			slices.Sort(overlap)
			return nil, fmt.Errorf("metadata keys cannot be both set and removed: %s", strings.Join(overlap, ", "))
		}
	}
	if len(set) == 0 && len(remove) == 0 {
		return nil, nil
	}
	return &metadataPatch{
		set:    set,
		remove: remove,
	}, nil
}

func applyMetadataPatch(existing map[string]string, patch *metadataPatch) (map[string]string, error) {
	if patch == nil || (len(patch.set) == 0 && len(patch.remove) == 0) {
		return nonNilMetadata(existing), nil
	}
	cloned := make(map[string]string, len(existing)+len(patch.set))
	maps.Copy(cloned, existing)
	for _, k := range patch.remove {
		delete(cloned, k)
	}
	maps.Copy(cloned, patch.set)
	if len(cloned) > maxMetadataEntries {
		return nil, fmt.Errorf("at most %d metadata entries are allowed per expense", maxMetadataEntries)
	}
	return cloned, nil
}

type tagPatch struct {
	add    []string
	remove []string
}

func validateTagPatch(rawAdd, rawRemove []string) (*tagPatch, error) {
	add, err := normalizeBulkTagList(rawAdd, "tags_add")
	if err != nil {
		return nil, err
	}
	remove, err := normalizeBulkTagList(rawRemove, "tags_remove")
	if err != nil {
		return nil, err
	}
	if len(add) == 0 && len(remove) == 0 {
		return nil, nil
	}
	return &tagPatch{
		add:    add,
		remove: remove,
	}, nil
}

func applyTagPatch(existing []string, patch *tagPatch, limitLabel string) ([]string, error) {
	if patch == nil || (len(patch.add) == 0 && len(patch.remove) == 0) {
		return ledger.NormalizeTags(existing), nil
	}
	next := ledger.NormalizeTags(existing)
	if len(patch.remove) > 0 {
		removeSet := make(map[string]struct{}, len(patch.remove))
		for _, t := range patch.remove {
			removeSet[t] = struct{}{}
		}
		filtered := make([]string, 0, len(next))
		for _, t := range next {
			if _, rm := removeSet[t]; !rm {
				filtered = append(filtered, t)
			}
		}
		next = filtered
	}
	if len(patch.add) > 0 {
		next = append(next, patch.add...)
	}
	next = ledger.NormalizeTags(next)
	if next == nil {
		next = []string{}
	}
	if len(next) > maxTagsPerExpense {
		return nil, fmt.Errorf("at most %d tags are allowed per %s", maxTagsPerExpense, limitLabel)
	}
	return next, nil
}

func (s *server) applyExpenseUpdateTx(
	ctx context.Context,
	q *sqlc.Queries,
	caller *sqlc.User,
	group sqlc.Group,
	existing sqlc.Expense,
	fields expenseEditFieldsBody,
	summarySuffix string,
	fxUpdate *resolvedFX,
	skipActivityLog bool,
	metaPatch *metadataPatch,
	tagsPatch *tagPatch,
) (expenseUpdateResult, error) {
	if existing.DeletedAt.Valid {
		return expenseUpdateResult{}, huma.Error409Conflict("cannot edit a deleted expense")
	}

	members, err := loadGroupMembersData(ctx, q, group.ID)
	if err != nil {
		return expenseUpdateResult{}, err
	}
	existingSplits, err := q.ListExpenseSplits(ctx, existing.ID)
	if err != nil {
		return expenseUpdateResult{}, err
	}
	existingItems, err := q.ListExpenseItems(ctx, existing.ID)
	if err != nil {
		return expenseUpdateResult{}, err
	}

	rawPayee := existing.Payee
	if fields.Payee != nil {
		rawPayee = *fields.Payee
	}
	rawDesc := existing.Description
	if fields.Description != nil {
		rawDesc = *fields.Description
	}
	payee, desc, err := validatePayeeAndDescription(rawPayee, rawDesc)
	if err != nil {
		return expenseUpdateResult{}, huma.Error422UnprocessableEntity(err.Error())
	}

	expDate := existing.ExpenseDate
	if fields.ExpenseDate != nil {
		parsed, err := validateISODate(*fields.ExpenseDate)
		if err != nil {
			return expenseUpdateResult{}, huma.Error422UnprocessableEntity(err.Error())
		}
		expDate = parsed
	}

	icon := existing.Icon
	if fields.Icon != nil {
		icon = strings.TrimSpace(*fields.Icon)
	}

	existingCategory := strings.TrimSpace(existing.Category)
	if existingCategory == "" {
		existingCategory = ledger.DefaultFallbackCategory
	}
	category, err := resolvePatchedCategory(fields.Category, existingCategory, parseGroupCategoriesJSON(group.CategoriesJson))
	if err != nil {
		return expenseUpdateResult{}, huma.Error422UnprocessableEntity(err.Error())
	}

	tags := parseTagsJSON(existing.TagsJson)
	if fields.Tags != nil {
		validatedTags, err := validateTags(fields.Tags)
		if err != nil {
			return expenseUpdateResult{}, huma.Error422UnprocessableEntity(err.Error())
		}
		tags = validatedTags
	} else if tagsPatch != nil && (len(tagsPatch.add) > 0 || len(tagsPatch.remove) > 0) {
		mergedTags, err := applyTagPatch(tags, tagsPatch, "expense")
		if err != nil {
			return expenseUpdateResult{}, huma.Error422UnprocessableEntity(err.Error())
		}
		tags = mergedTags
	}

	metadata := parseMetadataJSON(existing.MetadataJson)
	if fields.Metadata != nil {
		validatedMeta, err := validateMetadata(fields.Metadata)
		if err != nil {
			return expenseUpdateResult{}, huma.Error422UnprocessableEntity(err.Error())
		}
		metadata = validatedMeta
	} else if metaPatch != nil && (len(metaPatch.set) > 0 || len(metaPatch.remove) > 0) {
		mergedMeta, err := applyMetadataPatch(metadata, metaPatch)
		if err != nil {
			return expenseUpdateResult{}, huma.Error422UnprocessableEntity(err.Error())
		}
		metadata = mergedMeta
	}

	currency, err := validateCurrencyPtr(fields.Currency, existing.Currency)
	if err != nil {
		return expenseUpdateResult{}, huma.Error422UnprocessableEntity(err.Error())
	}
	patchAmountMinor := fields.AmountMinor
	patchExactMinor := fields.ExactMinor
	if fxUpdate != nil {
		currency = fxUpdate.canonicalCurrency
		if fxUpdate.isForeign {
			effMode := existing.SplitMode
			if fields.SplitMode != nil && strings.TrimSpace(*fields.SplitMode) != "" {
				effMode = strings.TrimSpace(*fields.SplitMode)
			}
			if effMode == string(ledger.SplitItemized) {
				return expenseUpdateResult{}, huma.Error422UnprocessableEntity("foreign-currency itemized expenses are not supported; enter line items in " + fxUpdate.canonicalCurrency)
			}
			canon := fxUpdate.canonicalAmountMinor
			patchAmountMinor = &canon
			convertedExact, convErr := resolveExactSplitsForFX(patchExactMinor, *fxUpdate)
			if convErr != nil {
				return expenseUpdateResult{}, huma.Error422UnprocessableEntity(convErr.Error())
			}
			patchExactMinor = convertedExact
		}
	}

	paidBy := existing.PaidByUserID
	if fields.PaidByUserID != nil {
		p := strings.TrimSpace(*fields.PaidByUserID)
		if _, ok := members.Set[p]; !ok {
			return expenseUpdateResult{}, huma.Error422UnprocessableEntity("paid_by_user_id must be a group member")
		}
		paidBy = p
	}

	existingAttRows, err := q.ListExpenseAttachments(ctx, existing.ID)
	if err != nil {
		return expenseUpdateResult{}, err
	}
	existingAttURIs := make([]string, 0, len(existingAttRows))
	for _, r := range existingAttRows {
		existingAttURIs = append(existingAttURIs, r.AttachmentUri)
	}
	if len(existingAttURIs) == 0 && existing.ReceiptUri.Valid && strings.TrimSpace(existing.ReceiptUri.String) != "" {
		existingAttURIs = []string{strings.TrimSpace(existing.ReceiptUri.String)}
	}

	receiptURI := existing.ReceiptUri
	nextAttURIs := existingAttURIs
	attachmentsChanged := false
	if fields.ReceiptURIs != nil {
		resolved, err := resolveExpenseReceiptURIs("", fields.ReceiptURIs, true)
		if err != nil {
			return expenseUpdateResult{}, err
		}
		for _, u := range resolved {
			if err := verifyReceiptURIForGroupTx(ctx, q, group.ID, u, existing.ID); err != nil {
				return expenseUpdateResult{}, err
			}
		}
		nextAttURIs = resolved
		if len(resolved) == 0 {
			receiptURI = sql.NullString{}
		} else {
			receiptURI = sql.NullString{String: resolved[0], Valid: true}
		}
		attachmentsChanged = !slices.Equal(existingAttURIs, nextAttURIs)
	} else if fields.ReceiptURI != nil {
		rawURI := strings.TrimSpace(*fields.ReceiptURI)
		if rawURI == "" {
			receiptURI = sql.NullString{}
			nextAttURIs = nil
		} else {
			if err := verifyReceiptURIForGroupTx(ctx, q, group.ID, rawURI, existing.ID); err != nil {
				return expenseUpdateResult{}, err
			}
			receiptURI = sql.NullString{String: rawURI, Valid: true}
			nextAttURIs = []string{rawURI}
		}
		attachmentsChanged = !slices.Equal(existingAttURIs, nextAttURIs)
	}

	mode, splitRes, dtoItems, taxMinor, tipMinor, itemsReplaced, err := computeSplitsForPatch(
		existing, existingSplits, existingItems, members, splitPatchParams{
			AmountMinor:  patchAmountMinor,
			PaidByUserID: fields.PaidByUserID,
			SplitMode:    fields.SplitMode,
			Participants: fields.Participants,
			ExactMinor:   patchExactMinor,
			Percents:     fields.Percents,
			Shares:       fields.Shares,
			Items:        fields.Items,
			TaxMinor:     fields.TaxMinor,
			TipMinor:     fields.TipMinor,
		},
	)
	if err != nil {
		return expenseUpdateResult{}, huma.Error422UnprocessableEntity(err.Error())
	}

	if itemsReplaced && len(dtoItems) > 0 {
		existingItemsByID := make(map[string]sqlc.ExpenseItem, len(existingItems))
		for _, it := range existingItems {
			existingItemsByID[it.ID] = it
		}
		dtoItems, err = normalizeExpenseItemCategories(dtoItems, existingItemsByID, category, parseGroupCategoriesJSON(group.CategoriesJson))
		if err != nil {
			return expenseUpdateResult{}, huma.Error422UnprocessableEntity(err.Error())
		}
	}

	existingTags := parseTagsJSON(existing.TagsJson)
	existingMeta := parseMetadataJSON(existing.MetadataJson)
	nextFingerprint := nullableFingerprint(expDate, splitRes.TotalMinor, expenseMatchKey(payee, desc))
	fxUnchanged := true
	if fxUpdate != nil {
		origAmt, origCurr, fxRate, fxRateDate, fxSource := fxUpdate.dbColumns()
		fxUnchanged = currency == existing.Currency &&
			nullInt64Equal(existing.OriginalAmountMinor, origAmt) &&
			nullStringEqual(existing.OriginalCurrency, origCurr) &&
			nullStringEqual(existing.FxRate, fxRate) &&
			nullStringEqual(existing.FxRateDate, fxRateDate) &&
			existing.FxSource == fxSource
	}
	isNoOp := payee == existing.Payee &&
		desc == existing.Description &&
		icon == existing.Icon &&
		category == existingCategory &&
		stringSetsEqual(existingTags, tags) &&
		maps.Equal(existingMeta, metadata) &&
		expDate == existing.ExpenseDate &&
		splitRes.TotalMinor == existing.AmountMinor &&
		currency == existing.Currency &&
		fxUnchanged &&
		paidBy == existing.PaidByUserID &&
		mode == existing.SplitMode &&
		expenseSplitsEqual(existingSplits, splitRes.Shares) &&
		taxMinor == existing.TaxMinor &&
		tipMinor == existing.TipMinor &&
		(!itemsReplaced || expenseItemsEqual(existingItems, dtoItems)) &&
		nullStringEqual(existing.ReceiptUri, receiptURI) &&
		!attachmentsChanged &&
		nullStringEqual(existing.ImportFingerprint, nextFingerprint)
	if isNoOp {
		detail, err := s.loadExpenseDetailTx(ctx, q, group.ID, existing.ID, caller.ID)
		if err != nil {
			return expenseUpdateResult{}, err
		}
		return expenseUpdateResult{
			Detail:  detail,
			Updated: existing,
			NoOp:    true,
		}, nil
	}

	// Protect active refunds against lowering expense total below the refunded sum,
	// and protect items-mode refunds against losing referenced items, lowering
	// quantity below already-refunded amounts, or switching away from itemized mode.
	switchingOffItemized := existing.SplitMode == string(ledger.SplitItemized) && mode != string(ledger.SplitItemized)
	amountChanged := splitRes.TotalMinor != existing.AmountMinor
	if switchingOffItemized || itemsReplaced || amountChanged {
		expRefunds, err := q.ListExpenseRefunds(ctx, sqlc.ListExpenseRefundsParams{
			GroupID:   group.ID,
			ExpenseID: existing.ID,
		})
		if err != nil {
			return expenseUpdateResult{}, err
		}
		if amountChanged {
			refundedBig := computeActiveRefundedBig(expRefunds, "")
			if big.NewInt(splitRes.TotalMinor).Cmp(refundedBig) < 0 {
				refundedLabel := refundedBig.String() + " minor units"
				if refundedBig.IsInt64() {
					refundedLabel = ledger.FormatMinorCurrency(refundedBig.Int64(), currency)
				}
				return expenseUpdateResult{}, huma.Error409Conflict(fmt.Sprintf(
					"cannot reduce expense amount to %s: %s is already refunded",
					ledger.FormatMinorCurrency(splitRes.TotalMinor, currency),
					refundedLabel,
				))
			}
		}
		if switchingOffItemized || itemsReplaced {
			hasActiveItemRefund := false
			priorItemQty := make(map[string]int)
			priorItemMinor := make(map[string]int64)
			for _, r := range expRefunds {
				if r.DeletedAt.Valid || r.Mode != string(ledger.RefundItems) {
					continue
				}
				hasActiveItemRefund = true
				for _, sel := range parseRefundItemsJSON(r.RefundedItemsJson) {
					priorItemQty[sel.ExpenseItemID] += sel.Quantity
					priorItemMinor[sel.ExpenseItemID] += sel.AmountMinor
				}
			}
			if hasActiveItemRefund {
				if switchingOffItemized {
					return expenseUpdateResult{}, huma.Error409Conflict("cannot switch split_mode away from itemized while active item refunds exist")
				}
				newItemByID := make(map[string]ExpenseItemDTO, len(dtoItems))
				for _, it := range dtoItems {
					newItemByID[it.ID] = it
				}
				for _, oldIt := range existingItems {
					refundedQty := priorItemQty[oldIt.ID]
					if refundedQty == 0 {
						continue
					}
					newIt, ok := newItemByID[oldIt.ID]
					if !ok {
						return expenseUpdateResult{}, huma.Error409Conflict(fmt.Sprintf("cannot delete item %q while %d unit(s) are refunded", oldIt.Name, refundedQty))
					}
					if ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(newIt.AllocationMode))) == ledger.ItemAllocationProportional {
						return expenseUpdateResult{}, huma.Error409Conflict(fmt.Sprintf("cannot change item %q to proportional while %d unit(s) are refunded", oldIt.Name, refundedQty))
					}
					if newIt.Quantity < refundedQty {
						return expenseUpdateResult{}, huma.Error409Conflict(fmt.Sprintf("cannot reduce quantity of %q to %d: %d unit(s) are already refunded", oldIt.Name, newIt.Quantity, refundedQty))
					}
					refundedMinor := priorItemMinor[oldIt.ID]
					if newIt.AmountMinor < refundedMinor && newIt.AmountMinor < oldIt.AmountMinor {
						return expenseUpdateResult{}, huma.Error409Conflict(fmt.Sprintf("cannot reduce amount of %q to %s: %s is already refunded", oldIt.Name, ledger.FormatMinorCurrency(newIt.AmountMinor, currency), ledger.FormatMinorCurrency(refundedMinor, currency)))
					}
				}
			}
		}
	}

	beforeOwed := make(map[string]int64, len(existingSplits))
	for _, sp := range existingSplits {
		beforeOwed[sp.UserID] = sp.OwedMinor
	}
	beforeOrigAmt, beforeOrigCurr, beforeFXRate, beforeFXDate, beforeFXSrc := fxFieldsFromSQL(
		existing.OriginalAmountMinor, existing.OriginalCurrency, existing.FxRate, existing.FxRateDate, existing.FxSource,
	)
	beforeItems := expenseItemsSQLToAudit(existingItems)
	beforeState := expenseAuditState{
		Payee:               existing.Payee,
		Description:         existing.Description,
		Icon:                existing.Icon,
		ExpenseDate:         existing.ExpenseDate,
		AmountMinor:         existing.AmountMinor,
		Currency:            existing.Currency,
		OriginalAmountMinor: beforeOrigAmt,
		OriginalCurrency:    beforeOrigCurr,
		FXRate:              beforeFXRate,
		FXRateDate:          beforeFXDate,
		FXSource:            beforeFXSrc,
		PaidByUserID:        existing.PaidByUserID,
		SplitMode:           existing.SplitMode,
		Splits:              beforeOwed,
		TaxMinor:            existing.TaxMinor,
		TipMinor:            existing.TipMinor,
		Items:               beforeItems,
		Category:            existingCategory,
		Tags:                existingTags,
		Metadata:            existingMeta,
		ReceiptURI:          existing.ReceiptUri.String,
	}

	now := db.NowRFC3339()
	updated, err := q.UpdateExpense(ctx, sqlc.UpdateExpenseParams{
		Payee:             payee,
		Description:       desc,
		Icon:              icon,
		Category:          category,
		TagsJson:          marshalJSONString(tags, "[]"),
		MetadataJson:      marshalJSONString(metadata, "{}"),
		ExpenseDate:       expDate,
		AmountMinor:       splitRes.TotalMinor,
		Currency:          currency,
		PaidByUserID:      paidBy,
		SplitMode:         mode,
		TaxMinor:          taxMinor,
		TipMinor:          tipMinor,
		ReceiptUri:        receiptURI,
		ImportFingerprint: nextFingerprint,
		UpdatedAt:         now,
		ID:                existing.ID,
		GroupID:           group.ID,
	})
	if err != nil {
		if isSQLiteUniqueConstraintError(err) {
			return expenseUpdateResult{}, huma.Error409Conflict("receipt_uri is already attached to another expense")
		}
		return expenseUpdateResult{}, err
	}
	if attachmentsChanged {
		if err := syncExpenseAttachmentsTx(ctx, q, existing.ID, nextAttURIs, now); err != nil {
			return expenseUpdateResult{}, err
		}
	}
	if fxUpdate != nil {
		origAmt, origCurr, fxRate, fxRateDate, fxSource := fxUpdate.dbColumns()
		updated, err = q.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
			Currency:            fxUpdate.canonicalCurrency,
			OriginalAmountMinor: origAmt,
			OriginalCurrency:    origCurr,
			FxRate:              fxRate,
			FxRateDate:          fxRateDate,
			FxSource:            fxSource,
			UpdatedAt:           now,
			ID:                  existing.ID,
			GroupID:             group.ID,
		})
		if err != nil {
			return expenseUpdateResult{}, err
		}
	}

	if err := q.DeleteExpenseSplits(ctx, existing.ID); err != nil {
		return expenseUpdateResult{}, err
	}
	for _, sh := range splitRes.Shares {
		if err := q.InsertExpenseSplit(ctx, sqlc.InsertExpenseSplitParams{
			ID:         db.NewID(),
			ExpenseID:  existing.ID,
			UserID:     sh.UserID,
			OwedMinor:  sh.OwedMinor,
			ShareValue: sh.ShareValue,
		}); err != nil {
			return expenseUpdateResult{}, err
		}
	}

	if itemsReplaced {
		if err := q.DeleteExpenseItems(ctx, existing.ID); err != nil {
			return expenseUpdateResult{}, err
		}
		for _, it := range dtoItems {
			if err := q.InsertExpenseItem(ctx, sqlc.InsertExpenseItemParams{
				ID:                  it.ID,
				ExpenseID:           existing.ID,
				Name:                it.Name,
				AmountMinor:         it.AmountMinor,
				Quantity:            int64(it.Quantity),
				AssignedUserIdsJson: marshalJSONString(it.AssignedUserIDs, "[]"),
				Category:            it.Category,
				AllocationMode:      string(ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode)))),
			}); err != nil {
				return expenseUpdateResult{}, err
			}
		}
	}

	adjDelta, adjDetail, err := s.reconcileAdjustmentsTx(
		ctx, q, group.ID, updated, splitRes.OwedByUser, caller.ID, ledger.AdjustmentEdit, members.Names, now,
	)
	if err != nil {
		return expenseUpdateResult{}, err
	}

	afterOrigAmt, afterOrigCurr, afterFXRate, afterFXDate, afterFXSrc := fxFieldsFromSQL(
		updated.OriginalAmountMinor, updated.OriginalCurrency, updated.FxRate, updated.FxRateDate, updated.FxSource,
	)
	fxChanged := existing.OriginalAmountMinor != updated.OriginalAmountMinor ||
		existing.OriginalCurrency != updated.OriginalCurrency ||
		existing.FxRate != updated.FxRate ||
		existing.FxSource != updated.FxSource

	title := expenseDisplayTitle(payee, desc)
	summary := fmt.Sprintf("%s edited %s", caller.Name, title)
	if existing.AmountMinor != updated.AmountMinor {
		summary = fmt.Sprintf("%s edited %s (%s → %s)",
			caller.Name, title, ledger.FormatMinorCurrency(existing.AmountMinor, existing.Currency), ledger.FormatMinorCurrency(updated.AmountMinor, updated.Currency))
	}
	if fxChanged {
		if afterOrigAmt != nil && afterOrigCurr != "" {
			if afterFXRate != "" {
				summary += fmt.Sprintf(" [FX %s @ %s]", ledger.FormatMinorCurrency(*afterOrigAmt, afterOrigCurr), afterFXRate)
			} else {
				summary += fmt.Sprintf(" [FX %s]", ledger.FormatMinorCurrency(*afterOrigAmt, afterOrigCurr))
			}
		} else {
			summary += " [FX cleared]"
		}
	}
	if summarySuffix != "" {
		summary += summarySuffix
	}
	pushBody := summary
	if adjDelta != 0 || adjDetail != "" {
		pushBody = fmt.Sprintf("%s — post-settlement adjustment above the settlement line", summary)
	}
	afterItems := beforeItems
	if itemsReplaced {
		afterItems = expenseItemsDTOToAudit(dtoItems)
	}
	afterState := expenseAuditState{
		Payee:               updated.Payee,
		Description:         updated.Description,
		Icon:                updated.Icon,
		ExpenseDate:         updated.ExpenseDate,
		AmountMinor:         updated.AmountMinor,
		Currency:            updated.Currency,
		OriginalAmountMinor: afterOrigAmt,
		OriginalCurrency:    afterOrigCurr,
		FXRate:              afterFXRate,
		FXRateDate:          afterFXDate,
		FXSource:            afterFXSrc,
		PaidByUserID:        updated.PaidByUserID,
		SplitMode:           updated.SplitMode,
		Splits:              splitRes.OwedByUser,
		TaxMinor:            updated.TaxMinor,
		TipMinor:            updated.TipMinor,
		Items:               afterItems,
		Category:            updated.Category,
		Tags:                tags,
		Metadata:            metadata,
		ReceiptURI:          updated.ReceiptUri.String,
		AdjDeltaMinor:       adjDelta,
		AdjDetail:           adjDetail,
	}
	if !skipActivityLog {
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    updated.ID,
			Action:      "edited",
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeState, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(afterState, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return expenseUpdateResult{}, err
		}
	}

	detail, err := s.loadExpenseDetailTx(ctx, q, group.ID, updated.ID, caller.ID)
	if err != nil {
		return expenseUpdateResult{}, err
	}
	return expenseUpdateResult{
		Detail:    detail,
		Updated:   updated,
		PushBody:  pushBody,
		AdjDelta:  adjDelta,
		AdjDetail: adjDetail,
	}, nil
}

func (s *server) handleUpdateExpense(ctx context.Context, in *patchExpenseInput) (*expenseDetailOutput, error) {
	return s.updateExpenseWithGuard(ctx, in, nil, nil, nil)
}

func (s *server) updateExpenseWithGuard(ctx context.Context, in *patchExpenseInput, guard expenseWindowGuard, metaPatch *metadataPatch, tagsPatch *tagPatch) (*expenseDetailOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	fxPrep, err := s.prepareExpensePatchFX(ctx, in.GroupID, in.ExpenseID, in.Body)
	if err != nil {
		return nil, err
	}

	var (
		res                 expenseUpdateResult
		actorID             string
		groupName           string
		previousExpenseDate string
	)
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		groupName = group.Name
		if fxPrep.fxUpdate != nil {
			txGroupCurr := strings.TrimSpace(group.Currency)
			if txGroupCurr == "" {
				txGroupCurr = ledger.DefaultCurrency
			}
			if txGroupCurr != fxPrep.expectedGroupCurr {
				return huma.Error409Conflict("group currency changed while updating expense; please retry")
			}
		}
		existing, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      in.ExpenseID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		previousExpenseDate = existing.ExpenseDate
		if guard != nil {
			spRows, err := q.ListExpenseSplits(ctx, existing.ID)
			if err != nil {
				return err
			}
			if err := guard(ctx, q, caller, group, existing, spRows); err != nil {
				return err
			}
		}
		if fxPrep.usedExistingOrigAmt &&
			(existing.OriginalAmountMinor.Int64 != fxPrep.existingOrigAmt || existing.OriginalCurrency.String != fxPrep.existingOrigCurr) {
			return huma.Error409Conflict("expense original amount changed while updating; please retry")
		}
		if fxPrep.usedExistingExpDate && existing.ExpenseDate != fxPrep.existingExpDate {
			return huma.Error409Conflict("expense date changed while updating; please retry")
		}
		res, err = s.applyExpenseUpdateTx(ctx, q, caller, group, existing, in.Body, "", fxPrep.fxUpdate, false, metaPatch, tagsPatch)
		return err
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) {
			return nil, err
		}
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("update expense failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to update expense")
	}

	if !res.NoOp {
		s.notifyGroupChanged(in.GroupID)
		s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
			Title: groupName,
			Body:  res.PushBody,
			URL:   expenseURL(in.GroupID, res.Detail.ID),
			Tag:   "expense-" + res.Detail.ID,
		})
		s.checkAndNotifyBudgetThresholds(ctx, in.GroupID, res.Detail.ExpenseDate, previousExpenseDate)
	}

	return &expenseDetailOutput{Body: res.Detail}, nil
}

func (s *server) handleDeleteExpense(ctx context.Context, in *expensePathInput) (*expenseDetailOutput, error) {
	return s.deleteExpenseWithGuard(ctx, in, nil)
}

func (s *server) deleteExpenseWithGuard(ctx context.Context, in *expensePathInput, guard expenseWindowGuard) (*expenseDetailOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	var (
		detail    ExpenseDetailDTO
		actorID   string
		groupName string
		pushBody  string
	)
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		groupName = group.Name
		existing, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      in.ExpenseID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		if guard != nil {
			spRows, err := q.ListExpenseSplits(ctx, existing.ID)
			if err != nil {
				return err
			}
			if err := guard(ctx, q, caller, group, existing, spRows); err != nil {
				return err
			}
		}
		if existing.DeletedAt.Valid {
			return huma.Error409Conflict("expense is already deleted")
		}

		expRefunds, err := q.ListExpenseRefunds(ctx, sqlc.ListExpenseRefundsParams{
			GroupID:   group.ID,
			ExpenseID: existing.ID,
		})
		if err != nil {
			return err
		}
		for _, r := range expRefunds {
			if !r.DeletedAt.Valid {
				return huma.Error409Conflict("cannot delete an expense with active linked refunds; delete its refunds first")
			}
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		splits, err := q.ListExpenseSplits(ctx, existing.ID)
		if err != nil {
			return err
		}
		owed := make(map[string]int64, len(splits))
		for _, sp := range splits {
			owed[sp.UserID] = sp.OwedMinor
		}

		now := db.NowRFC3339()
		deleted, err := q.SoftDeleteExpense(ctx, sqlc.SoftDeleteExpenseParams{
			DeletedAt: sql.NullString{String: now, Valid: true},
			UpdatedAt: now,
			ID:        existing.ID,
			GroupID:   group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("expense is already deleted")
			}
			return err
		}

		adjDelta, adjDetail, err := s.reconcileAdjustmentsTx(
			ctx, q, group.ID, deleted, owed, caller.ID, ledger.AdjustmentReversal, members.Names, now,
		)
		if err != nil {
			return err
		}

		summary := fmt.Sprintf("%s deleted %s (%s)", caller.Name, expenseDisplayTitle(deleted.Payee, deleted.Description), ledger.FormatMinorCurrency(existing.AmountMinor, existing.Currency))
		if adjDelta != 0 || adjDetail != "" {
			pushBody = fmt.Sprintf("%s — post-settlement adjustment reversal above the settlement line", summary)
		}

		delOrigAmt, delOrigCurr, delFXRate, delFXDate, delFXSrc := fxFieldsFromSQL(
			existing.OriginalAmountMinor, existing.OriginalCurrency, existing.FxRate, existing.FxRateDate, existing.FxSource,
		)
		beforeState := expenseAuditState{
			Payee:               existing.Payee,
			Description:         existing.Description,
			Icon:                existing.Icon,
			ExpenseDate:         existing.ExpenseDate,
			AmountMinor:         existing.AmountMinor,
			Currency:            existing.Currency,
			OriginalAmountMinor: delOrigAmt,
			OriginalCurrency:    delOrigCurr,
			FXRate:              delFXRate,
			FXRateDate:          delFXDate,
			FXSource:            delFXSrc,
			PaidByUserID:        existing.PaidByUserID,
			SplitMode:           existing.SplitMode,
			Splits:              owed,
			Category:            existing.Category,
			ReceiptURI:          existing.ReceiptUri.String,
		}
		afterState := expenseAuditState{
			Payee:         deleted.Payee,
			Description:   deleted.Description,
			Icon:          deleted.Icon,
			ExpenseDate:   deleted.ExpenseDate,
			AmountMinor:   0,
			Currency:      deleted.Currency,
			PaidByUserID:  deleted.PaidByUserID,
			SplitMode:     deleted.SplitMode,
			Splits:        map[string]int64{},
			Category:      deleted.Category,
			ReceiptURI:    deleted.ReceiptUri.String,
			Deleted:       true,
			AdjDeltaMinor: adjDelta,
			AdjDetail:     adjDetail,
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    deleted.ID,
			Action:      "deleted",
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeState, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(afterState, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		detail, err = s.loadExpenseDetailTx(ctx, q, group.ID, deleted.ID, caller.ID)
		return err
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) {
			return nil, err
		}
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("delete expense failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to delete expense")
	}

	s.notifyGroupChanged(in.GroupID)
	if pushBody != "" {
		s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
			Title: groupName,
			Body:  pushBody,
			URL:   expenseURL(in.GroupID, detail.ID),
			Tag:   "expense-" + detail.ID,
		})
	}

	return &expenseDetailOutput{Body: detail}, nil
}

func (s *server) handleRestoreExpense(ctx context.Context, in *expensePathInput) (*expenseDetailOutput, error) {
	return s.restoreExpenseWithGuard(ctx, in, nil)
}

func (s *server) restoreExpenseWithGuard(ctx context.Context, in *expensePathInput, guard expenseWindowGuard) (*expenseDetailOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	var (
		detail    ExpenseDetailDTO
		actorID   string
		groupName string
		pushBody  string
	)
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		groupName = group.Name
		existing, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      in.ExpenseID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		if guard != nil {
			spRows, err := q.ListExpenseSplits(ctx, existing.ID)
			if err != nil {
				return err
			}
			if err := guard(ctx, q, caller, group, existing, spRows); err != nil {
				return err
			}
		}
		if !existing.DeletedAt.Valid {
			return huma.Error409Conflict("expense is not deleted")
		}
		if convertedToRefundID(existing.MetadataJson) != "" {
			return huma.Error409Conflict("This expense was converted into a linked refund and cannot be restored.")
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		splits, err := q.ListExpenseSplits(ctx, existing.ID)
		if err != nil {
			return err
		}
		owed := make(map[string]int64, len(splits))
		for _, sp := range splits {
			owed[sp.UserID] = sp.OwedMinor
		}

		now := db.NowRFC3339()
		restored, err := q.RestoreExpense(ctx, sqlc.RestoreExpenseParams{
			UpdatedAt: now,
			ID:        existing.ID,
			GroupID:   group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("expense is not deleted")
			}
			return err
		}

		adjDelta, adjDetail, err := s.reconcileAdjustmentsTx(
			ctx, q, group.ID, restored, owed, caller.ID, ledger.AdjustmentEdit, members.Names, now,
		)
		if err != nil {
			return err
		}

		summary := fmt.Sprintf("%s restored %s (%s)", caller.Name, expenseDisplayTitle(restored.Payee, restored.Description), ledger.FormatMinorCurrency(restored.AmountMinor, restored.Currency))
		pushBody = summary
		if adjDelta != 0 || adjDetail != "" {
			pushBody = fmt.Sprintf("%s — post-settlement adjustment above the settlement line", summary)
		}

		resOrigAmt, resOrigCurr, resFXRate, resFXDate, resFXSrc := fxFieldsFromSQL(
			restored.OriginalAmountMinor, restored.OriginalCurrency, restored.FxRate, restored.FxRateDate, restored.FxSource,
		)
		afterState := expenseAuditState{
			Payee:               restored.Payee,
			Description:         restored.Description,
			Icon:                restored.Icon,
			ExpenseDate:         restored.ExpenseDate,
			AmountMinor:         restored.AmountMinor,
			Currency:            restored.Currency,
			OriginalAmountMinor: resOrigAmt,
			OriginalCurrency:    resOrigCurr,
			FXRate:              resFXRate,
			FXRateDate:          resFXDate,
			FXSource:            resFXSrc,
			PaidByUserID:        restored.PaidByUserID,
			SplitMode:           restored.SplitMode,
			Splits:              owed,
			Category:            restored.Category,
			ReceiptURI:          restored.ReceiptUri.String,
			AdjDeltaMinor:       adjDelta,
			AdjDetail:           adjDetail,
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    restored.ID,
			Action:      "restored",
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{String: marshalJSONString(afterState, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		detail, err = s.loadExpenseDetailTx(ctx, q, group.ID, restored.ID, caller.ID)
		return err
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) {
			return nil, err
		}
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("restore expense failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to restore expense")
	}

	s.notifyGroupChanged(in.GroupID)
	if pushBody != "" {
		s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
			Title: groupName,
			Body:  truncateRunes(pushBody, maxPushBodyRunes),
			URL:   expenseURL(in.GroupID, detail.ID),
			Tag:   "expense-" + detail.ID,
		})
		s.checkAndNotifyBudgetThresholds(ctx, in.GroupID, detail.ExpenseDate)
	}

	return &expenseDetailOutput{Body: detail}, nil
}

func (s *server) handleCreateComment(ctx context.Context, in *createCommentInput) (*createCommentOutput, error) {
	return s.createCommentWithGuard(ctx, in, nil)
}

func (s *server) createCommentWithGuard(ctx context.Context, in *createCommentInput, guard expenseWindowGuard) (*createCommentOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	body := strings.TrimSpace(in.Body.Body)
	if body == "" {
		return nil, huma.Error422UnprocessableEntity("comment body must not be empty")
	}

	var (
		created    sqlc.ExpenseComment
		callerID   string
		callerName string
		groupName  string
		expDesc    string
	)
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		callerID = caller.ID
		callerName = caller.Name
		groupName = group.Name

		exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      in.ExpenseID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		if guard != nil {
			splitRows, err := q.ListExpenseSplits(ctx, exp.ID)
			if err != nil {
				return err
			}
			if err := guard(ctx, q, caller, group, exp, splitRows); err != nil {
				return err
			}
		}
		if exp.DeletedAt.Valid {
			return huma.Error409Conflict("cannot comment on a deleted expense")
		}
		expDesc = expenseDisplayTitle(exp.Payee, exp.Description)

		now := db.NowRFC3339()
		c, err := q.CreateExpenseComment(ctx, sqlc.CreateExpenseCommentParams{
			ID:        db.NewID(),
			ExpenseID: exp.ID,
			UserID:    caller.ID,
			Body:      body,
			CreatedAt: now,
		})
		if err != nil {
			return err
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    exp.ID,
			Action:      "comment",
			ActorUserID: caller.ID,
			Summary:     body,
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{},
			CreatedAt:   now,
		}); err != nil {
			return err
		}
		created = c
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) {
			return nil, err
		}
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("create comment failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to add comment")
	}

	s.notifyGroupChanged(in.GroupID)
	s.notifyGroup(ctx, in.GroupID, callerID, push.Message{
		Title: groupName,
		Body:  fmt.Sprintf("%s commented on %s: %s", callerName, expDesc, truncateRunes(body, 120)),
		URL:   expenseURL(in.GroupID, created.ExpenseID),
		Tag:   "comment-" + created.ExpenseID,
	})

	return &createCommentOutput{
		Body: ExpenseCommentDTO{
			ID:        created.ID,
			ExpenseID: created.ExpenseID,
			UserID:    created.UserID,
			UserName:  callerName,
			Body:      created.Body,
			CreatedAt: created.CreatedAt,
			Reactions: []ReactionGroupDTO{},
		},
	}, nil
}

func verifyReactionTargetInGroup(ctx context.Context, q *sqlc.Queries, groupID, entityType, entityID string) (string, string, error) {
	switch entityType {
	case "expense":
		exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      entityID,
			GroupID: groupID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "", "", huma.Error404NotFound("expense not found in group")
			}
			return "", "", err
		}
		return expenseDisplayTitle(exp.Payee, exp.Description), exp.ID, nil
	case "comment":
		c, err := q.GetExpenseCommentInGroup(ctx, sqlc.GetExpenseCommentInGroupParams{
			ID:      entityID,
			GroupID: groupID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "", "", huma.Error404NotFound("comment not found in group")
			}
			return "", "", err
		}
		return "a comment", c.ExpenseID, nil
	default:
		return "", "", huma.Error422UnprocessableEntity("entity_type must be expense or comment")
	}
}

func (s *server) handleAddReaction(ctx context.Context, in *reactionInput) (*reactionOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	entityType := strings.TrimSpace(in.Body.EntityType)
	entityID := strings.TrimSpace(in.Body.EntityID)
	emoji := strings.TrimSpace(in.Body.Emoji)
	if emoji == "" {
		return nil, huma.Error422UnprocessableEntity("emoji must not be empty")
	}

	var (
		reactions     []ReactionGroupDTO
		actorID       string
		actorName     string
		groupName     string
		targetLabel   string
		expenseID     string
		reactionAdded bool
	)
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		actorName = caller.Name
		groupName = group.Name
		label, expID, err := verifyReactionTargetInGroup(ctx, q, group.ID, entityType, entityID)
		if err != nil {
			return err
		}
		targetLabel = label
		expenseID = expID
		inserted, err := q.AddReaction(ctx, sqlc.AddReactionParams{
			ID:         db.NewID(),
			GroupID:    group.ID,
			EntityType: entityType,
			EntityID:   entityID,
			UserID:     caller.ID,
			Emoji:      emoji,
			CreatedAt:  db.NowRFC3339(),
		})
		if err != nil {
			return err
		}
		reactionAdded = inserted > 0
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		rows, err := q.ListReactionsForEntity(ctx, sqlc.ListReactionsForEntityParams{
			GroupID:    group.ID,
			EntityType: entityType,
			EntityID:   entityID,
		})
		if err != nil {
			return err
		}
		reactions = groupReactions(rows, members.Names, caller.ID)
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("add reaction failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to add reaction")
	}

	if reactionAdded {
		s.notifyGroupChanged(in.GroupID)
		s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
			Title: groupName,
			Body:  fmt.Sprintf("%s reacted %s to %s", actorName, emoji, targetLabel),
			URL:   expenseURL(in.GroupID, expenseID),
			Tag:   "reaction-" + expenseID,
		})
	}

	out := &reactionOutput{}
	out.Body.EntityType = entityType
	out.Body.EntityID = entityID
	out.Body.Reactions = reactions
	return out, nil
}

func (s *server) handleDeleteReaction(ctx context.Context, in *reactionInput) (*reactionOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	entityType := strings.TrimSpace(in.Body.EntityType)
	entityID := strings.TrimSpace(in.Body.EntityID)
	emoji := strings.TrimSpace(in.Body.Emoji)
	if emoji == "" {
		return nil, huma.Error422UnprocessableEntity("emoji must not be empty")
	}

	var reactions []ReactionGroupDTO
	var reactionDeleted bool
	err := s.runWriteConnTx(ctx, func(ctx context.Context, conn *sql.Conn, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		if _, _, err := verifyReactionTargetInGroup(ctx, q, group.ID, entityType, entityID); err != nil {
			return err
		}
		res, err := conn.ExecContext(
			ctx,
			`DELETE FROM reactions WHERE group_id = ? AND entity_type = ? AND entity_id = ? AND user_id = ? AND emoji = ?`,
			group.ID,
			entityType,
			entityID,
			caller.ID,
			emoji,
		)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err == nil && n > 0 {
			reactionDeleted = true
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		rows, err := q.ListReactionsForEntity(ctx, sqlc.ListReactionsForEntityParams{
			GroupID:    group.ID,
			EntityType: entityType,
			EntityID:   entityID,
		})
		if err != nil {
			return err
		}
		reactions = groupReactions(rows, members.Names, caller.ID)
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("delete reaction failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to remove reaction")
	}

	if reactionDeleted {
		s.notifyGroupChanged(in.GroupID)
	}
	out := &reactionOutput{}
	out.Body.EntityType = entityType
	out.Body.EntityID = entityID
	out.Body.Reactions = reactions
	return out, nil
}
