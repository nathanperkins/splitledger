package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
)

// RecurringSplitConfigDTO stores optional explicit split parameters when split_mode != "default".
type RecurringSplitConfigDTO struct {
	Participants []string           `json:"participants,omitempty" doc:"Participant user IDs for equal splits"`
	ExactMinor   map[string]int64   `json:"exact_minor,omitempty" doc:"Exact cent amounts per user ID"`
	Percents     map[string]float64 `json:"percents,omitempty" doc:"Percentages per user ID (summing to 100)"`
	Shares       map[string]float64 `json:"shares,omitempty" doc:"Positive share weights per user ID"`
}

// RecurringRuleDTO describes a recurring bill schedule and due suggestion.
type RecurringRuleDTO struct {
	ID           string                  `json:"id"`
	GroupID      string                  `json:"group_id"`
	Payee        string                  `json:"payee"`
	Description  string                  `json:"description"`
	Icon         string                  `json:"icon"`
	Category     string                  `json:"category"`
	Tags         []string                `json:"tags"`
	AmountMinor  int64                   `json:"amount_minor"`
	Currency     string                  `json:"currency"`
	PaidByUserID string                  `json:"paid_by_user_id"`
	PaidByName   string                  `json:"paid_by_name"`
	SplitMode    string                  `json:"split_mode" enum:"default,equal,exact,percent,shares"`
	SplitConfig  RecurringSplitConfigDTO `json:"split_config"`
	Frequency    string                  `json:"frequency" enum:"weekly,biweekly,monthly,quarterly,yearly"`
	DayOfMonth   int                     `json:"day_of_month"`
	NextRunDate  string                  `json:"next_run_date"`
	Active       bool                    `json:"active"`
	IsDue        bool                    `json:"is_due"`
	CreatedBy    string                  `json:"created_by"`
	CreatedAt    string                  `json:"created_at"`
	UpdatedAt    string                  `json:"updated_at"`
}

type listRecurringInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	AsOf    string `query:"as_of" maxLength:"10" doc:"Optional ISO date (YYYY-MM-DD) used to evaluate due recurring bills; defaults to today UTC"`
}

type listRecurringOutput struct {
	Body struct {
		Rules          []RecurringRuleDTO `json:"rules"`
		DueSuggestions []RecurringRuleDTO `json:"due_suggestions"`
	}
}

type createRecurringInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	Body    struct {
		Payee        string             `json:"payee,omitempty" maxLength:"120" doc:"Optional payee name (payee or description is required)"`
		Description  string             `json:"description,omitempty" maxLength:"200" doc:"Optional recurring bill description (payee or description is required)"`
		Icon         string             `json:"icon,omitempty" maxLength:"32" doc:"Optional emoji icon"`
		Category     string             `json:"category,omitempty" maxLength:"40" doc:"Optional exclusive category (auto-suggested if omitted)"`
		Tags         []string           `json:"tags,omitempty" maxItems:"20" doc:"Optional freeform tags"`
		AmountMinor  int64              `json:"amount_minor" minimum:"1" doc:"Expected bill amount in cents"`
		Currency     *string            `json:"currency,omitempty" maxLength:"8" doc:"ISO currency code (defaults to USD)"`
		PaidByUserID string             `json:"paid_by_user_id" minLength:"1" maxLength:"128" doc:"User ID of the usual payer"`
		SplitMode    string             `json:"split_mode,omitempty" enum:"default,equal,exact,percent,shares" doc:"Split mode (defaults to group default)"`
		Participants []string           `json:"participants,omitempty" maxItems:"50" doc:"Participant IDs for equal splits"`
		ExactMinor   map[string]int64   `json:"exact_minor,omitempty" doc:"Exact cent amounts per user ID"`
		Percents     map[string]float64 `json:"percents,omitempty" doc:"Percentages per user ID (summing to 100)"`
		Shares       map[string]float64 `json:"shares,omitempty" doc:"Positive share weights per user ID"`
		Frequency    string             `json:"frequency,omitempty" enum:"weekly,biweekly,monthly,quarterly,yearly" doc:"Recurrence cadence (defaults to monthly)"`
		DayOfMonth   int                `json:"day_of_month,omitempty" minimum:"0" maximum:"31" doc:"Original anchor day of month (1..31) for monthly/quarterly/yearly rules; defaults to day of next_run_date"`
		NextRunDate  string             `json:"next_run_date" maxLength:"10" doc:"Next due ISO date (YYYY-MM-DD)"`
	}
}

type recurringRuleOutput struct {
	Body RecurringRuleDTO
}

type recurringRuleWrappedOutput struct {
	Body struct {
		Rule RecurringRuleDTO `json:"rule"`
	}
}

type confirmRecurringInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	RuleID  string `path:"ruleId" doc:"Recurring rule identifier"`
	Body    struct {
		ExpectedRunDate string  `json:"expected_run_date" minLength:"10" maxLength:"10" doc:"Required idempotency guard matching the rule's current next_run_date (YYYY-MM-DD)"`
		AmountMinor     *int64  `json:"amount_minor,omitempty" minimum:"1" doc:"Optional adjusted amount in cents for this occurrence"`
		ExpenseDate     *string `json:"expense_date,omitempty" maxLength:"10" doc:"Optional expense ISO date (defaults to rule's next_run_date)"`
		PaidByUserID    *string `json:"paid_by_user_id,omitempty" maxLength:"128" doc:"Optional payer override for this occurrence"`
		Note            string  `json:"note,omitempty" maxLength:"500" doc:"Optional note recorded as an initial comment"`
	}
}

type confirmRecurringOutput struct {
	Body struct {
		Expense ExpenseDetailDTO `json:"expense"`
		Rule    RecurringRuleDTO `json:"rule"`
	}
}

type skipRecurringInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	RuleID  string `path:"ruleId" doc:"Recurring rule identifier"`
	Body    struct {
		ExpectedRunDate string `json:"expected_run_date" minLength:"10" maxLength:"10" doc:"Required idempotency guard matching the rule's current next_run_date (YYYY-MM-DD)"`
	}
}

type recurringPathInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	RuleID  string `path:"ruleId" doc:"Recurring rule identifier"`
}

func (s *server) registerRecurringAndExportRoutes(humaAPI huma.API, r *chi.Mux) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "list-recurring-rules",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/recurring",
		Summary:     "List recurring bills and due suggestions",
		Description: "Returns all recurring bill rules for the group and those currently due on or before as_of.",
		Tags:        []string{"Recurring"},
	}, s.handleListRecurring)

	huma.Register(humaAPI, huma.Operation{
		OperationID:   "create-recurring-rule",
		Method:        http.MethodPost,
		Path:          "/api/groups/{groupId}/recurring",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create recurring bill",
		Description:   "Creates a recurring bill schedule (weekly, biweekly, monthly, quarterly, or yearly) that surfaces as a suggested bill on each due date.",
		Tags:          []string{"Recurring"},
	}, s.handleCreateRecurring)

	huma.Register(humaAPI, huma.Operation{
		OperationID:   "confirm-recurring-rule",
		Method:        http.MethodPost,
		Path:          "/api/groups/{groupId}/recurring/{ruleId}/confirm",
		DefaultStatus: http.StatusCreated,
		Summary:       "Confirm suggested recurring bill",
		Description:   "Atomically posts the expense above the settlement line (with optional amount/date/payer adjustments) and advances next_run_date by one cadence period.",
		Tags:          []string{"Recurring"},
	}, s.handleConfirmRecurring)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "skip-recurring-rule",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/recurring/{ruleId}/skip",
		Summary:     "Skip suggested recurring bill",
		Description: "Advances next_run_date by one cadence period without creating an expense.",
		Tags:        []string{"Recurring"},
	}, s.handleSkipRecurring)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "stop-recurring-rule",
		Method:      http.MethodDelete,
		Path:        "/api/groups/{groupId}/recurring/{ruleId}",
		Summary:     "Stop recurring bill",
		Description: "Deactivates a recurring rule so it no longer surfaces future suggestions.",
		Tags:        []string{"Recurring"},
	}, s.handleStopRecurring)

	// Authenticated group-scoped export endpoints (CSV & JSON lossless backup).
	r.Get("/api/groups/{groupId}/export", s.handleExportGroup)
}

func resolveAsOfDate(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Now().UTC().Format("2006-01-02"), nil
	}
	return validateISODate(trimmed)
}

// advanceOneMonth advances an ISO YYYY-MM-DD date by one calendar month while
// clamping the stored dayOfMonth (1..31) to the last day of the target month.
func advanceOneMonth(isoDate string, dayOfMonth int) (string, error) {
	return ledger.AdvanceRecurringDate(isoDate, dayOfMonth, ledger.RecurringFrequencyMonthly)
}

func dayOfMonthFromISODate(isoDate string) (int, error) {
	t, err := time.Parse("2006-01-02", isoDate)
	if err != nil {
		return 0, err
	}
	return t.Day(), nil
}

func parseRecurringSplitConfigJSON(raw string) RecurringSplitConfigDTO {
	if strings.TrimSpace(raw) == "" {
		return RecurringSplitConfigDTO{}
	}
	var cfg RecurringSplitConfigDTO
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return RecurringSplitConfigDTO{}
	}
	if len(cfg.ExactMinor) == 0 && strings.Contains(raw, "exact_cents") {
		// Legacy read fallback for split_config_json blobs written before migration 014.
		var legacy struct {
			ExactCents map[string]int64 `json:"exact_cents"`
		}
		if err := json.Unmarshal([]byte(raw), &legacy); err == nil && len(legacy.ExactCents) > 0 {
			cfg.ExactMinor = legacy.ExactCents
		}
	}
	return cfg
}

func recurringRuleToDTO(r sqlc.RecurringRule, memberNames map[string]string, asOf string) RecurringRuleDTO {
	active := r.Active == 1
	isDue := active && asOf != "" && r.NextRunDate <= asOf
	cat := strings.TrimSpace(r.Category)
	if cat == "" {
		cat = ledger.DefaultFallbackCategory
	}
	freq, err := ledger.ValidateRecurringFrequency(r.Frequency)
	if err != nil {
		freq = ledger.RecurringFrequencyMonthly
	}
	return RecurringRuleDTO{
		ID:           r.ID,
		GroupID:      r.GroupID,
		Payee:        r.Payee,
		Description:  r.Description,
		Icon:         r.Icon,
		Category:     cat,
		Tags:         parseTagsJSON(r.TagsJson),
		AmountMinor:  r.AmountMinor,
		Currency:     r.Currency,
		PaidByUserID: r.PaidByUserID,
		PaidByName:   memberNames[r.PaidByUserID],
		SplitMode:    r.SplitMode,
		SplitConfig:  parseRecurringSplitConfigJSON(r.SplitConfigJson),
		Frequency:    freq,
		DayOfMonth:   int(r.DayOfMonth),
		NextRunDate:  r.NextRunDate,
		Active:       active,
		IsDue:        isDue,
		CreatedBy:    r.CreatedBy,
		CreatedAt:    r.CreatedAt,
		UpdatedAt:    r.UpdatedAt,
	}
}

func buildRecurringSplitConfig(
	requestedSplitMode string,
	resolvedMode string,
	splitRes ledger.SplitResult,
	participants []string,
	exactMinor map[string]int64,
	percents map[string]float64,
	shares map[string]float64,
) (string, RecurringSplitConfigDTO) {
	reqMode := strings.TrimSpace(requestedSplitMode)
	if reqMode == "" || reqMode == "default" {
		return "default", RecurringSplitConfigDTO{}
	}
	cfg := RecurringSplitConfigDTO{}
	switch resolvedMode {
	case string(ledger.SplitEqual):
		if len(participants) > 0 {
			cfg.Participants = slices.Clone(participants)
		} else {
			cfg.Participants = make([]string, 0, len(splitRes.Shares))
			for _, sh := range splitRes.Shares {
				cfg.Participants = append(cfg.Participants, sh.UserID)
			}
		}
	case string(ledger.SplitExact):
		if len(exactMinor) > 0 {
			cfg.ExactMinor = exactMinor
		} else {
			cfg.ExactMinor = splitRes.OwedByUser
		}
	case string(ledger.SplitPercent):
		cfg.Percents = percents
	case string(ledger.SplitShares):
		cfg.Shares = shares
	}
	return resolvedMode, cfg
}

func computeSplitsForRecurringConfirm(
	group sqlc.Group,
	members groupMembersData,
	rule sqlc.RecurringRule,
	effectiveAmount int64,
) (string, ledger.SplitResult, error) {
	if rule.SplitMode == "default" {
		mode, res, _, err := computeSplitsForCreate(
			group, members, effectiveAmount, "",
			nil, nil, nil, nil, nil, 0, 0,
		)
		return mode, res, err
	}

	cfg := parseRecurringSplitConfigJSON(rule.SplitConfigJson)
	// When an exact-split recurring bill's amount is adjusted on confirmation,
	// scale the exact shares proportionally via exact BigInt weights so large
	// amounts never lose precision and zero-cent entries are preserved.
	if rule.SplitMode == string(ledger.SplitExact) && effectiveAmount != rule.AmountMinor {
		scaled, err := ledger.AllocateExactWeights(effectiveAmount, cfg.ExactMinor)
		if err != nil {
			return "", ledger.SplitResult{}, err
		}
		mode, exactRes, _, err := computeSplitsForCreate(
			group, members, effectiveAmount, string(ledger.SplitExact),
			nil, scaled, nil, nil, nil, 0, 0,
		)
		return mode, exactRes, err
	}

	mode, res, _, err := computeSplitsForCreate(
		group, members, effectiveAmount, rule.SplitMode,
		cfg.Participants, cfg.ExactMinor, cfg.Percents, cfg.Shares,
		nil, 0, 0,
	)
	return mode, res, err
}

func (s *server) handleListRecurring(ctx context.Context, in *listRecurringInput) (*listRecurringOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	asOf, err := resolveAsOfDate(in.AsOf)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}

	var rulesDTO, dueDTO []RecurringRuleDTO
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		_, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		rows, err := q.ListGroupRecurringRules(ctx, group.ID)
		if err != nil {
			return err
		}
		rulesDTO = make([]RecurringRuleDTO, 0, len(rows))
		dueDTO = []RecurringRuleDTO{}
		for _, r := range rows {
			dto := recurringRuleToDTO(r, members.Names, asOf)
			rulesDTO = append(rulesDTO, dto)
			if dto.IsDue {
				dueDTO = append(dueDTO, dto)
			}
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("list recurring rules failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to list recurring bills")
	}

	out := &listRecurringOutput{}
	out.Body.Rules = rulesDTO
	out.Body.DueSuggestions = dueDTO
	return out, nil
}

func (s *server) handleCreateRecurring(ctx context.Context, in *createRecurringInput) (*recurringRuleOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	payee, desc, err := validatePayeeAndDescription(in.Body.Payee, in.Body.Description)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	if in.Body.AmountMinor <= 0 || in.Body.AmountMinor > ledger.MaxLedgerAmountMinor {
		return nil, huma.Error422UnprocessableEntity("amount_minor must be positive and within ledger bounds")
	}
	currency, err := validateCurrencyPtr(in.Body.Currency, ledger.DefaultCurrency)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	normTags, err := validateTags(in.Body.Tags)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	nextRunDate, err := validateISODate(in.Body.NextRunDate)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	frequency, err := ledger.ValidateRecurringFrequency(in.Body.Frequency)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	dayOfMonth := in.Body.DayOfMonth
	if dayOfMonth == 0 {
		dayOfMonth, err = dayOfMonthFromISODate(nextRunDate)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
	}
	if dayOfMonth < 1 || dayOfMonth > 31 {
		return nil, huma.Error422UnprocessableEntity("day_of_month must be between 1 and 31")
	}

	reqSplitMode := strings.TrimSpace(in.Body.SplitMode)
	if reqSplitMode == "" {
		reqSplitMode = "default"
	}
	switch reqSplitMode {
	case "default", "equal", "exact", "percent", "shares":
	default:
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("invalid split_mode %q", reqSplitMode))
	}

	paidBy := strings.TrimSpace(in.Body.PaidByUserID)
	icon := strings.TrimSpace(in.Body.Icon)
	asOf := time.Now().UTC().Format("2006-01-02")

	var dto RecurringRuleDTO
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		if _, ok := members.Set[paidBy]; !ok {
			return huma.Error422UnprocessableEntity("paid_by_user_id must be a group member")
		}

		// Validate split parameters against current group members.
		var ruleSplitMode string
		var ruleSplitCfg RecurringSplitConfigDTO
		if reqSplitMode == "default" {
			ruleSplitMode = "default"
			ruleSplitCfg = RecurringSplitConfigDTO{}
		} else {
			resolvedMode, splitRes, _, err := computeSplitsForCreate(
				group, members, in.Body.AmountMinor, reqSplitMode,
				in.Body.Participants, in.Body.ExactMinor, in.Body.Percents, in.Body.Shares,
				nil, 0, 0,
			)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			ruleSplitMode, ruleSplitCfg = buildRecurringSplitConfig(
				reqSplitMode, resolvedMode, splitRes,
				in.Body.Participants, in.Body.ExactMinor, in.Body.Percents, in.Body.Shares,
			)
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
			suggestedCat, suggestedIcon := ledger.SuggestCategoryFromFields(payee, desc, normTags, buildCategoryHistory(exps), groupCats)
			category = suggestedCat
			if icon == "" {
				if suggestedIcon != "" && suggestedIcon != "🧾" {
					icon = suggestedIcon
				} else {
					_, tagIcon := ledger.SuggestTags(expenseMatchKey(payee, desc), buildMerchantHistory(exps))
					if tagIcon != "" && tagIcon != "🧾" {
						icon = tagIcon
					} else {
						icon = suggestedIcon
					}
				}
			}
		}

		if icon == "" {
			exps, listErr := loadActiveExps()
			if listErr != nil {
				return listErr
			}
			_, tagIcon := ledger.SuggestTags(expenseMatchKey(payee, desc), buildMerchantHistory(exps))
			if tagIcon != "" && tagIcon != "🧾" {
				icon = tagIcon
			} else {
				icon = ledger.DefaultCategoryIcon(category)
			}
		}

		now := db.NowRFC3339()
		created, err := q.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
			ID:              db.NewID(),
			GroupID:         group.ID,
			Payee:           payee,
			Description:     desc,
			Icon:            icon,
			Category:        category,
			TagsJson:        marshalJSONString(normTags, "[]"),
			AmountMinor:     in.Body.AmountMinor,
			Currency:        currency,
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

		if _, err := q.CreateActivityLog(ctx, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "recurring",
			EntityID:    created.ID,
			Action:      "recurring_created",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s set %s (%s) to repeat %s", caller.Name, expenseDisplayTitle(created.Payee, created.Description), ledger.FormatMinor(created.AmountMinor), frequency),
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{String: marshalJSONString(recurringRuleToDTO(created, members.Names, asOf), "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		dto = recurringRuleToDTO(created, members.Names, asOf)
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("create recurring rule failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to create recurring bill")
	}

	return &recurringRuleOutput{Body: dto}, nil
}

func (s *server) handleConfirmRecurring(ctx context.Context, in *confirmRecurringInput) (*confirmRecurringOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	expectedRunDate, err := validateISODate(in.Body.ExpectedRunDate)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("expected_run_date is required: " + err.Error())
	}
	if in.Body.AmountMinor != nil {
		if *in.Body.AmountMinor <= 0 || *in.Body.AmountMinor > ledger.MaxLedgerAmountMinor {
			return nil, huma.Error422UnprocessableEntity("amount_minor must be positive and within ledger bounds")
		}
	}
	overrideDate := ""
	if in.Body.ExpenseDate != nil {
		parsed, err := validateISODate(*in.Body.ExpenseDate)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		overrideDate = parsed
	}
	overridePaidBy := ""
	if in.Body.PaidByUserID != nil {
		trimmed := strings.TrimSpace(*in.Body.PaidByUserID)
		if trimmed == "" {
			return nil, huma.Error422UnprocessableEntity("paid_by_user_id must not be empty")
		}
		overridePaidBy = trimmed
	}
	note := strings.TrimSpace(in.Body.Note)
	asOf := time.Now().UTC().Format("2006-01-02")

	var (
		expenseDetail ExpenseDetailDTO
		updatedRule   RecurringRuleDTO
		actorID       string
		groupName     string
		pushBody      string
	)
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		groupName = group.Name
		rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
			ID:      in.RuleID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("recurring bill not found")
			}
			return err
		}
		if rule.Active != 1 {
			return huma.Error409Conflict("recurring bill is no longer active")
		}
		if expectedRunDate != rule.NextRunDate {
			return huma.Error409Conflict(fmt.Sprintf("recurring bill for %s was already confirmed or skipped (next due %s)", expectedRunDate, rule.NextRunDate))
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}

		effectiveAmount := rule.AmountMinor
		if in.Body.AmountMinor != nil {
			effectiveAmount = *in.Body.AmountMinor
		}
		effectiveDate := rule.NextRunDate
		if overrideDate != "" {
			effectiveDate = overrideDate
		}
		effectivePaidBy := rule.PaidByUserID
		if overridePaidBy != "" {
			effectivePaidBy = overridePaidBy
		}
		if _, ok := members.Set[effectivePaidBy]; !ok {
			return huma.Error422UnprocessableEntity("paid_by_user_id must be a group member")
		}

		nextRunDate, err := ledger.AdvanceRecurringDate(rule.NextRunDate, int(rule.DayOfMonth), rule.Frequency)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		mode, splitRes, err := computeSplitsForRecurringConfirm(group, members, rule, effectiveAmount)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		now := db.NowRFC3339()
		advanced, err := q.AdvanceRecurringRuleNextRun(ctx, sqlc.AdvanceRecurringRuleNextRunParams{
			NewNextRunDate:      nextRunDate,
			UpdatedAt:           now,
			ID:                  rule.ID,
			GroupID:             group.ID,
			ExpectedNextRunDate: rule.NextRunDate,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("recurring bill was already confirmed or skipped")
			}
			return err
		}

		expID := db.NewID()
		tags := parseTagsJSON(rule.TagsJson)
		ruleCategory := strings.TrimSpace(rule.Category)
		if ruleCategory == "" {
			ruleCategory = ledger.DefaultFallbackCategory
		}
		if _, err := q.CreateExpense(ctx, sqlc.CreateExpenseParams{
			ID:                expID,
			GroupID:           group.ID,
			Payee:             rule.Payee,
			Description:       rule.Description,
			Icon:              rule.Icon,
			Category:          ruleCategory,
			TagsJson:          rule.TagsJson,
			MetadataJson:      "{}",
			ExpenseDate:       effectiveDate,
			AmountMinor:       splitRes.TotalMinor,
			Currency:          rule.Currency,
			PaidByUserID:      effectivePaidBy,
			SplitMode:         mode,
			TaxMinor:          0,
			TipMinor:          0,
			ReceiptUri:        sql.NullString{},
			ImportFingerprint: nullableFingerprint(effectiveDate, splitRes.TotalMinor, expenseMatchKey(rule.Payee, rule.Description)),
			DeletedAt:         sql.NullString{},
			CreatedBy:         caller.ID,
			CreatedAt:         now,
			UpdatedAt:         now,
		}); err != nil {
			return err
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

		auditAfter := expenseAuditState{
			Payee:        rule.Payee,
			Description:  rule.Description,
			ExpenseDate:  effectiveDate,
			AmountMinor:  splitRes.TotalMinor,
			PaidByUserID: effectivePaidBy,
			SplitMode:    mode,
			Splits:       splitRes.OwedByUser,
			Category:     ruleCategory,
			Tags:         tags,
		}
		summary := fmt.Sprintf("%s confirmed recurring %s (%s)", caller.Name, expenseDisplayTitle(rule.Payee, rule.Description), ledger.FormatMinor(splitRes.TotalMinor))
		pushBody = summary
		if _, err := q.CreateActivityLog(ctx, sqlc.CreateActivityLogParams{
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

		if note != "" {
			cNow := db.NowRFC3339()
			if _, err := q.CreateExpenseComment(ctx, sqlc.CreateExpenseCommentParams{
				ID:        db.NewID(),
				ExpenseID: expID,
				UserID:    caller.ID,
				Body:      note,
				CreatedAt: cNow,
			}); err != nil {
				return err
			}
			if _, err := q.CreateActivityLog(ctx, sqlc.CreateActivityLogParams{
				ID:          db.NewID(),
				GroupID:     group.ID,
				EntityType:  "expense",
				EntityID:    expID,
				Action:      "comment",
				ActorUserID: caller.ID,
				Summary:     note,
				BeforeJson:  sql.NullString{},
				AfterJson:   sql.NullString{},
				CreatedAt:   cNow,
			}); err != nil {
				return err
			}
		}

		expenseDetail, err = s.loadExpenseDetailTx(ctx, q, group.ID, expID, caller.ID)
		if err != nil {
			return err
		}
		expenseDetail.RecurringRuleID = advanced.ID
		updatedRule = recurringRuleToDTO(advanced, members.Names, asOf)
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("confirm recurring rule failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to confirm recurring bill")
	}

	s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
		Title: groupName,
		Body:  pushBody,
		URL:   "/",
		Tag:   "recurring-" + updatedRule.ID,
	})

	out := &confirmRecurringOutput{}
	out.Body.Expense = expenseDetail
	out.Body.Rule = updatedRule
	return out, nil
}

func (s *server) handleSkipRecurring(ctx context.Context, in *skipRecurringInput) (*recurringRuleWrappedOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	expectedRunDate, err := validateISODate(in.Body.ExpectedRunDate)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("expected_run_date is required: " + err.Error())
	}
	asOf := time.Now().UTC().Format("2006-01-02")

	var updatedRule RecurringRuleDTO
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
			ID:      in.RuleID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("recurring bill not found")
			}
			return err
		}
		if rule.Active != 1 {
			return huma.Error409Conflict("recurring bill is no longer active")
		}
		if expectedRunDate != rule.NextRunDate {
			return huma.Error409Conflict(fmt.Sprintf("recurring bill for %s was already confirmed or skipped (next due %s)", expectedRunDate, rule.NextRunDate))
		}

		nextRunDate, err := ledger.AdvanceRecurringDate(rule.NextRunDate, int(rule.DayOfMonth), rule.Frequency)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}
		now := db.NowRFC3339()
		advanced, err := q.AdvanceRecurringRuleNextRun(ctx, sqlc.AdvanceRecurringRuleNextRunParams{
			NewNextRunDate:      nextRunDate,
			UpdatedAt:           now,
			ID:                  rule.ID,
			GroupID:             group.ID,
			ExpectedNextRunDate: rule.NextRunDate,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("recurring bill was already confirmed or skipped")
			}
			return err
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		updatedRule = recurringRuleToDTO(advanced, members.Names, asOf)
		if _, err := q.CreateActivityLog(ctx, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "recurring",
			EntityID:    advanced.ID,
			Action:      "recurring_skipped",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s skipped recurring %s for %s", caller.Name, expenseDisplayTitle(advanced.Payee, advanced.Description), rule.NextRunDate),
			BeforeJson:  sql.NullString{String: marshalJSONString(recurringRuleToDTO(rule, members.Names, asOf), "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(updatedRule, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("skip recurring rule failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to skip recurring bill")
	}

	out := &recurringRuleWrappedOutput{}
	out.Body.Rule = updatedRule
	return out, nil
}

func (s *server) handleStopRecurring(ctx context.Context, in *recurringPathInput) (*recurringRuleWrappedOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	asOf := time.Now().UTC().Format("2006-01-02")

	var updatedRule RecurringRuleDTO
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
			ID:      in.RuleID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("recurring bill not found")
			}
			return err
		}
		if rule.Active != 1 {
			return huma.Error409Conflict("recurring bill is already stopped")
		}
		now := db.NowRFC3339()
		stopped, err := q.DeactivateRecurringRule(ctx, sqlc.DeactivateRecurringRuleParams{
			UpdatedAt: now,
			ID:        rule.ID,
			GroupID:   group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("recurring bill is already stopped")
			}
			return err
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		updatedRule = recurringRuleToDTO(stopped, members.Names, asOf)
		if _, err := q.CreateActivityLog(ctx, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "recurring",
			EntityID:    stopped.ID,
			Action:      "recurring_stopped",
			ActorUserID: caller.ID,
			Summary:     fmt.Sprintf("%s stopped %s repeat for %s", caller.Name, updatedRule.Frequency, expenseDisplayTitle(stopped.Payee, stopped.Description)),
			BeforeJson:  sql.NullString{String: marshalJSONString(recurringRuleToDTO(rule, members.Names, asOf), "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(updatedRule, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("stop recurring rule failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to stop recurring bill")
	}

	out := &recurringRuleWrappedOutput{}
	out.Body.Rule = updatedRule
	return out, nil
}
