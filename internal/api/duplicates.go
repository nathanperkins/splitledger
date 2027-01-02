package api

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/aireview"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

const (
	maxDuplicateChecksPerMin = 120
	duplicateCheckRateWindow = time.Minute
	maxDuplicateMatches      = 20
	maxAIReviewsPerMin       = 30
	aiReviewRateWindow       = time.Minute
	maxConcurrentAIReviews   = 4
)

func nullableFingerprint(dateISO string, amountMinor int64, description string) sql.NullString {
	fp := ledger.ExpenseFingerprint(dateISO, amountMinor, description)
	if fp == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: fp, Valid: true}
}

// DuplicateMatchDTO describes an active group expense that may duplicate a candidate.
type DuplicateMatchDTO struct {
	ExpenseID    string  `json:"expense_id"`
	Payee        string  `json:"payee"`
	Description  string  `json:"description"`
	ExpenseDate  string  `json:"expense_date"`
	AmountMinor  int64   `json:"amount_minor"`
	PaidByUserID string  `json:"paid_by_user_id"`
	PaidByName   string  `json:"paid_by_name"`
	Reason       string  `json:"reason" enum:"exact_fingerprint,similar_expense,same_amount_date"`
	ReasonLabel  string  `json:"reason_label"`
	DayDiff      int     `json:"day_diff"`
	OverlapScore float64 `json:"overlap_score"`
}

// CheckDuplicatesInput validates input for POST /api/groups/{groupId}/expenses/check-duplicates.
type CheckDuplicatesInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	Body    struct {
		Payee            string `json:"payee,omitempty" maxLength:"120" doc:"Optional candidate payee name"`
		Description      string `json:"description,omitempty" maxLength:"200" doc:"Optional candidate expense description"`
		ExpenseDate      string `json:"expense_date" maxLength:"10" doc:"Candidate ISO date (YYYY-MM-DD)"`
		AmountMinor      int64  `json:"amount_minor" minimum:"1" doc:"Candidate amount in cents"`
		ExcludeExpenseID string `json:"exclude_expense_id,omitempty" maxLength:"128" doc:"Optional expense ID to exclude when editing"`
	}
}

// CheckDuplicatesResponse returns the candidate fingerprint and any possible duplicate matches.
type CheckDuplicatesResponse struct {
	Fingerprint string              `json:"fingerprint"`
	Matches     []DuplicateMatchDTO `json:"matches"`
}

type checkDuplicatesOutput struct {
	Body CheckDuplicatesResponse
}

func (s *server) registerDuplicateRoutes(humaAPI huma.API) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "check-duplicate-expenses",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/expenses/check-duplicates",
		Summary:     "Check for possible duplicate expenses",
		Description: "Read-only rate-limited check returning up to 20 active group expenses matching the candidate by exact fingerprint or the same amount within ±3 days (ranked exact_fingerprint, similar_expense, same_amount_date).",
		Tags:        []string{"Expenses"},
	}, s.handleCheckDuplicates)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "ai-review-expense",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/expenses/ai-review",
		Summary:     "AI pre-save review for an expense",
		Description: "Read-only fail-open AI review comparing a proposed create or update expense against recent group expenses and recurring rules. Returns status='unavailable' with HTTP 200 when AI is unconfigured, rate limited, busy, over quota, or fails.",
		Tags:        []string{"Expenses"},
	}, s.handleAIReviewExpense)
}

func (s *server) handleCheckDuplicates(ctx context.Context, in *CheckDuplicatesInput) (*checkDuplicatesOutput, error) {
	caller, _, err := s.requireGroupMember(ctx, in.GroupID)
	if err != nil {
		return nil, err
	}
	if err := checkRateLimit(s.dupCheckLimiter, caller.ID, "too many duplicate checks"); err != nil {
		return nil, err
	}

	payee, desc, err := validatePayeeAndDescription(in.Body.Payee, in.Body.Description)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	expDate, err := validateISODate(in.Body.ExpenseDate)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	if in.Body.AmountMinor <= 0 || in.Body.AmountMinor > ledger.MaxLedgerAmountMinor {
		return nil, huma.Error422UnprocessableEntity("amount_minor must be positive and within ledger bounds")
	}
	parsedDate, err := time.Parse("2006-01-02", expDate)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("invalid expense_date")
	}
	minDate := parsedDate.AddDate(0, 0, -ledger.DuplicateDateWindowDays).Format("2006-01-02")
	maxDate := parsedDate.AddDate(0, 0, ledger.DuplicateDateWindowDays).Format("2006-01-02")

	excludeID := strings.TrimSpace(in.Body.ExcludeExpenseID)
	fingerprint := ledger.ExpenseFingerprint(expDate, in.Body.AmountMinor, expenseMatchKey(payee, desc))

	resp := CheckDuplicatesResponse{
		Fingerprint: fingerprint,
		Matches:     []DuplicateMatchDTO{},
	}

	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		_, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		candidates, err := q.ListDuplicateCandidateExpenses(ctx, sqlc.ListDuplicateCandidateExpensesParams{
			GroupID:     group.ID,
			Fingerprint: fingerprint,
			MinDate:     minDate,
			MaxDate:     maxDate,
		})
		if err != nil {
			return err
		}
		existing := make([]ledger.DuplicateExisting, 0, len(candidates))
		for _, ex := range candidates {
			existing = append(existing, ledger.DuplicateExisting{
				ExpenseID:         ex.ID,
				Payee:             ex.Payee,
				Description:       ex.Description,
				ExpenseDate:       ex.ExpenseDate,
				AmountMinor:       ex.AmountMinor,
				PaidByUserID:      ex.PaidByUserID,
				PaidByName:        members.Names[ex.PaidByUserID],
				ImportFingerprint: ex.ImportFingerprint.String,
			})
		}
		matches := ledger.FindPossibleDuplicates(ledger.DuplicateCandidate{
			Payee:            payee,
			Description:      desc,
			ExpenseDate:      expDate,
			AmountMinor:      in.Body.AmountMinor,
			Fingerprint:      fingerprint,
			ExcludeExpenseID: excludeID,
		}, existing)
		if len(matches) > maxDuplicateMatches {
			matches = matches[:maxDuplicateMatches]
		}
		dtos := make([]DuplicateMatchDTO, 0, len(matches))
		for _, m := range matches {
			dtos = append(dtos, DuplicateMatchDTO{
				ExpenseID:    m.ExpenseID,
				Payee:        m.Payee,
				Description:  m.Description,
				ExpenseDate:  m.ExpenseDate,
				AmountMinor:  m.AmountMinor,
				PaidByUserID: m.PaidByUserID,
				PaidByName:   m.PaidByName,
				Reason:       m.Reason,
				ReasonLabel:  formatDuplicateReasonLabel(m.Reason, m.DayDiff),
				DayDiff:      m.DayDiff,
				OverlapScore: m.OverlapScore,
			})
		}
		resp.Matches = dtos
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "check duplicates failed", "failed to check duplicate expenses")
	}

	return &checkDuplicatesOutput{Body: resp}, nil
}

func formatDuplicateReasonLabel(reason string, dayDiff int) string {
	absDays := dayDiff
	if absDays < 0 {
		absDays = -absDays
	}
	switch reason {
	case ledger.DuplicateReasonOrderID:
		return "Order ID match"
	case ledger.DuplicateReasonPendingRefund:
		switch {
		case dayDiff == 0:
			return "Pending refund, same date"
		case dayDiff == 1:
			return "Pending refund, posted 1 day later"
		case dayDiff > 1:
			return fmt.Sprintf("Pending refund, posted %d days later", dayDiff)
		case dayDiff == -1:
			return "Pending refund, posted 1 day earlier"
		default:
			return fmt.Sprintf("Pending refund, posted %d days earlier", -dayDiff)
		}
	case ledger.DuplicateReasonExactFingerprint:
		return "Exact match"
	case ledger.DuplicateReasonFXOriginalMatch:
		switch absDays {
		case 0:
			return "Same foreign-currency amount & date"
		case 1:
			return "Same foreign-currency amount, 1 day apart"
		default:
			return fmt.Sprintf("Same foreign-currency amount, %d days apart", absDays)
		}
	case ledger.DuplicateReasonSimilarExpense:
		switch absDays {
		case 0:
			return "Same amount & date, similar payee"
		case 1:
			return "Same amount, 1 day apart, similar payee"
		default:
			return fmt.Sprintf("Same amount, %d days apart, similar payee", absDays)
		}
	case ledger.DuplicateReasonSameAmountDate:
		switch absDays {
		case 0:
			return "Same amount & date"
		case 1:
			return "Same amount, 1 day apart"
		default:
			return fmt.Sprintf("Same amount, %d days apart", absDays)
		}
	case ledger.DuplicateReasonNearAmount:
		switch absDays {
		case 0:
			return "Near amount & same date, similar payee"
		case 1:
			return "Near amount, 1 day apart, similar payee"
		default:
			return fmt.Sprintf("Near amount, %d days apart, similar payee", absDays)
		}
	default:
		return "Possible duplicate"
	}
}

func isoDateDayDiff(candDateStr, exDateStr string) (int, bool) {
	candDate, err := time.Parse("2006-01-02", strings.TrimSpace(candDateStr))
	if err != nil {
		return 0, false
	}
	exDate, err := time.Parse("2006-01-02", strings.TrimSpace(exDateStr))
	if err != nil {
		return 0, false
	}
	return int((candDate.UTC().Unix() - exDate.UTC().Unix()) / 86400), true
}

// AIReviewExpenseInput validates input for POST /api/groups/{groupId}/expenses/ai-review.
type AIReviewExpenseInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	Body    struct {
		Mode                     string            `json:"mode" enum:"create,update" doc:"Review mode: create or update"`
		ExcludeExpenseID         string            `json:"exclude_expense_id,omitempty" maxLength:"128" doc:"Existing expense ID when editing"`
		Payee                    string            `json:"payee,omitempty" maxLength:"120" doc:"Proposed payee name"`
		Description              string            `json:"description,omitempty" maxLength:"200" doc:"Proposed description"`
		ExpenseDate              string            `json:"expense_date" maxLength:"10" doc:"Proposed ISO date (YYYY-MM-DD)"`
		AmountMinor              int64             `json:"amount_minor" minimum:"0" doc:"Proposed amount in minor units"`
		Currency                 string            `json:"currency,omitempty" maxLength:"8" doc:"Proposed currency code"`
		OriginalAmountMinor      *int64            `json:"original_amount_minor,omitempty" doc:"Optional original foreign currency minor units"`
		OriginalCurrency         string            `json:"original_currency,omitempty" maxLength:"8" doc:"Optional original foreign currency code"`
		PaidByUserID             string            `json:"paid_by_user_id,omitempty" maxLength:"128" doc:"User ID of payer"`
		Category                 string            `json:"category,omitempty" maxLength:"64" doc:"Proposed category"`
		Tags                     []string          `json:"tags,omitempty" maxItems:"20" doc:"Proposed tags"`
		Icon                     string            `json:"icon,omitempty" maxLength:"32" doc:"Proposed emoji icon"`
		Metadata                 map[string]string `json:"metadata,omitempty" doc:"Proposed metadata key/value map"`
		SplitMode                string            `json:"split_mode,omitempty" maxLength:"32" doc:"Proposed split mode"`
		HasItems                 bool              `json:"has_items,omitempty" doc:"Whether the proposed expense includes line items"`
		RecurringRuleID          string            `json:"recurring_rule_id,omitempty" maxLength:"128" doc:"Already linked recurring rule ID, if any"`
		AlreadyShownDuplicateIDs []string          `json:"already_shown_duplicate_ids,omitempty" maxItems:"50" doc:"Duplicate expense IDs already shown by deterministic duplicate check"`
	}
}

// AIReviewDuplicateDTO is an enriched possible duplicate returned by AI review.
type AIReviewDuplicateDTO struct {
	ExpenseID    string `json:"expense_id"`
	Payee        string `json:"payee"`
	Description  string `json:"description"`
	ExpenseDate  string `json:"expense_date"`
	AmountMinor  int64  `json:"amount_minor"`
	Currency     string `json:"currency"`
	PaidByUserID string `json:"paid_by_user_id"`
	PaidByName   string `json:"paid_by_name"`
	Confidence   string `json:"confidence" enum:"high,medium,low"`
	Reason       string `json:"reason"`
}

// AIReviewMatchDTO is an enriched recurring rule or similar expense match returned by AI review.
type AIReviewMatchDTO struct {
	Kind        string `json:"kind" enum:"recurring_rule,similar_expense"`
	TargetID    string `json:"target_id"`
	Title       string `json:"title"`
	Subtitle    string `json:"subtitle,omitempty"`
	ExpenseDate string `json:"expense_date,omitempty"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	Frequency   string `json:"frequency,omitempty"`
	Reason      string `json:"reason"`
}

// AIReviewChangeDTO describes a single proposed financial, core, or metadata diff with current and proposed values.
type AIReviewChangeDTO struct {
	Field            string             `json:"field" enum:"amount_minor,paid_by_user_id,split_mode,expense_date,payee,description,category,tags,icon,metadata"`
	Financial        bool               `json:"financial,omitempty"`
	Reason           string             `json:"reason"`
	CurrentString    string             `json:"current_string,omitempty"`
	ProposedString   string             `json:"proposed_string,omitempty"`
	CurrentLabel     string             `json:"current_label,omitempty"`
	ProposedLabel    string             `json:"proposed_label,omitempty"`
	CurrentMinor     *int64             `json:"current_minor,omitempty"`
	ProposedMinor    *int64             `json:"proposed_minor,omitempty"`
	CurrentTags      *[]string          `json:"current_tags,omitempty"`
	ProposedTags     *[]string          `json:"proposed_tags,omitempty"`
	CurrentMetadata  *map[string]string `json:"current_metadata,omitempty"`
	ProposedMetadata *map[string]string `json:"proposed_metadata,omitempty"`
}

// AIReviewExpenseResponse is returned by POST /api/groups/{groupId}/expenses/ai-review.
type AIReviewExpenseResponse struct {
	Status          string                 `json:"status" enum:"ok,unavailable"`
	Summary         string                 `json:"summary"`
	Duplicates      []AIReviewDuplicateDTO `json:"duplicates"`
	Matches         []AIReviewMatchDTO     `json:"matches"`
	ProposedChanges []AIReviewChangeDTO    `json:"proposed_changes"`
}

type aiReviewExpenseOutput struct {
	Body AIReviewExpenseResponse
}

func aiReviewUnavailableOutput(reason, groupID, userID, detail string) *aiReviewExpenseOutput {
	if detail != "" {
		log.Printf("ai expense review unavailable: reason=%s group=%s user=%s err=%s", reason, groupID, userID, truncateForLog(detail))
	} else {
		log.Printf("ai expense review unavailable: reason=%s group=%s user=%s", reason, groupID, userID)
	}
	return &aiReviewExpenseOutput{
		Body: AIReviewExpenseResponse{
			Status:          "unavailable",
			Summary:         "",
			Duplicates:      []AIReviewDuplicateDTO{},
			Matches:         []AIReviewMatchDTO{},
			ProposedChanges: []AIReviewChangeDTO{},
		},
	}
}

func validateAIReviewMetadata(meta map[string]string) error {
	if len(meta) == 0 {
		return nil
	}
	if len(meta) > maxMetadataEntries {
		return fmt.Errorf("at most %d metadata entries are allowed per expense", maxMetadataEntries)
	}
	seen := make(map[string]struct{}, len(meta))
	for k, v := range meta {
		if containsControlChar(k) {
			return fmt.Errorf("metadata keys must not contain control characters")
		}
		if containsControlChar(v) {
			return fmt.Errorf("metadata value for key %q must not contain control characters", strings.TrimSpace(k))
		}
		tk := strings.TrimSpace(k)
		if tk == "" {
			return fmt.Errorf("metadata keys must not be empty")
		}
		if len(tk) > maxMetadataKeyLength {
			return fmt.Errorf("metadata key %q exceeds maximum length of %d bytes", tk, maxMetadataKeyLength)
		}
		if len(v) > maxMetadataValueLength {
			return fmt.Errorf("metadata value for key %q exceeds maximum length of %d bytes", tk, maxMetadataValueLength)
		}
		if _, dup := seen[tk]; dup {
			return fmt.Errorf("duplicate metadata key %q", tk)
		}
		seen[tk] = struct{}{}
	}
	return nil
}

func (s *server) handleAIReviewExpense(ctx context.Context, in *AIReviewExpenseInput) (*aiReviewExpenseOutput, error) {
	caller, group, err := s.requireGroupMember(ctx, in.GroupID)
	if err != nil {
		return nil, err
	}

	mode := strings.ToLower(strings.TrimSpace(in.Body.Mode))
	if mode != aireview.ModeCreate && mode != aireview.ModeUpdate {
		return nil, huma.Error422UnprocessableEntity("mode must be 'create' or 'update'")
	}
	payee, desc, err := validatePayeeAndDescription(in.Body.Payee, in.Body.Description)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	expDate, err := validateISODate(in.Body.ExpenseDate)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	if in.Body.AmountMinor < 0 || in.Body.AmountMinor > ledger.MaxLedgerAmountMinor {
		return nil, huma.Error422UnprocessableEntity("amount_minor must be non-negative and within ledger bounds")
	}

	groupCurrency := strings.TrimSpace(group.Currency)
	if groupCurrency == "" {
		groupCurrency = ledger.DefaultCurrency
	}
	currency := groupCurrency
	if trimmed := strings.TrimSpace(in.Body.Currency); trimmed != "" {
		validCurr, cErr := ledger.ValidateSupportedCurrency(trimmed)
		if cErr != nil {
			return nil, huma.Error422UnprocessableEntity(cErr.Error())
		}
		currency = validCurr
	}
	origCurrency := ""
	if trimmed := strings.TrimSpace(in.Body.OriginalCurrency); trimmed != "" {
		validOrig, cErr := ledger.ValidateSupportedCurrency(trimmed)
		if cErr != nil {
			return nil, huma.Error422UnprocessableEntity(cErr.Error())
		}
		origCurrency = validOrig
	}

	if err := validateAIReviewMetadata(in.Body.Metadata); err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}

	// Fail open silently to the user (200 status="unavailable") with backend logging.
	if s.deps.AIReviewer == nil || !s.deps.AIReviewer.Configured() {
		return aiReviewUnavailableOutput("unconfigured", group.ID, caller.ID, ""), nil
	}
	if s.aiReviewLimiter != nil {
		if ok, _ := s.aiReviewLimiter.allow(caller.ID); !ok {
			return aiReviewUnavailableOutput("rate_limited", group.ID, caller.ID, ""), nil
		}
	}
	if s.aiReviewSem != nil {
		select {
		case s.aiReviewSem <- struct{}{}:
			defer func() { <-s.aiReviewSem }()
		default:
			return aiReviewUnavailableOutput("busy", group.ID, caller.ID, ""), nil
		}
	}

	excludeID := strings.TrimSpace(in.Body.ExcludeExpenseID)
	proposedTags := ledger.NormalizeTags(in.Body.Tags)
	if proposedTags == nil {
		proposedTags = []string{}
	}
	proposedMeta := aireview.StripInternalMetadata(in.Body.Metadata)

	var (
		reviewReq   aireview.ReviewRequest
		expByID     map[string]aireview.ContextExpense
		ruleByID    map[string]aireview.ContextRecurringRule
		memberNames map[string]string
	)

	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		_, g, txErr := s.requireGroupMemberTx(ctx, q, group.ID)
		if txErr != nil {
			return txErr
		}
		members, txErr := loadGroupMembersData(ctx, q, g.ID)
		if txErr != nil {
			return txErr
		}
		memberNames = members.Names
		memberIDs := make([]string, 0, len(members.Names))
		for id := range members.Names {
			memberIDs = append(memberIDs, id)
		}
		slices.Sort(memberIDs)
		ctxMembers := make([]aireview.ContextMember, 0, len(memberIDs))
		for _, id := range memberIDs {
			ctxMembers = append(ctxMembers, aireview.ContextMember{
				ID:   id,
				Name: members.Names[id],
			})
		}

		activeRows, txErr := q.ListGroupActiveExpenses(ctx, g.ID)
		if txErr != nil {
			return txErr
		}
		ruleRows, txErr := q.ListGroupRecurringRules(ctx, g.ID)
		if txErr != nil {
			return txErr
		}

		allCtxExp := make([]aireview.ContextExpense, 0, len(activeRows))
		for _, row := range activeRows {
			allCtxExp = append(allCtxExp, aireview.ContextExpense{
				ExpenseID:       row.ID,
				Payee:           row.Payee,
				Description:     row.Description,
				ExpenseDate:     row.ExpenseDate,
				AmountMinor:     row.AmountMinor,
				Currency:        row.Currency,
				PaidByUserID:    row.PaidByUserID,
				PaidByName:      members.Names[row.PaidByUserID],
				Category:        row.Category,
				Tags:            parseTagsJSON(row.TagsJson),
				Icon:            row.Icon,
				Metadata:        aireview.StripInternalMetadata(parseMetadataJSON(row.MetadataJson)),
				RecurringRuleID: row.RecurringRuleID.String,
			})
		}

		splitMode := strings.TrimSpace(in.Body.SplitMode)
		if splitMode == "" {
			splitMode = strings.TrimSpace(g.DefaultSplitMode)
		}

		proposed := aireview.ProposedExpense{
			Payee:               payee,
			Description:         desc,
			ExpenseDate:         expDate,
			AmountMinor:         in.Body.AmountMinor,
			Currency:            currency,
			OriginalAmountMinor: in.Body.OriginalAmountMinor,
			OriginalCurrency:    origCurrency,
			PaidByUserID:        strings.TrimSpace(in.Body.PaidByUserID),
			PaidByName:          members.Names[strings.TrimSpace(in.Body.PaidByUserID)],
			Category:            strings.TrimSpace(in.Body.Category),
			Tags:                proposedTags,
			Icon:                strings.TrimSpace(in.Body.Icon),
			Metadata:            proposedMeta,
			SplitMode:           splitMode,
			RecurringRuleID:     strings.TrimSpace(in.Body.RecurringRuleID),
		}

		selected := aireview.SelectContextExpenses(allCtxExp, proposed, excludeID, aireview.DefaultMaxContextExpenses)
		expByID = make(map[string]aireview.ContextExpense, len(selected))
		for _, ex := range selected {
			expByID[ex.ExpenseID] = ex
		}

		ruleCap := min(len(ruleRows), aireview.DefaultMaxContextRecurringRules)
		rules := make([]aireview.ContextRecurringRule, 0, ruleCap)
		ruleByID = make(map[string]aireview.ContextRecurringRule, ruleCap)
		for _, rr := range ruleRows[:ruleCap] {
			cr := aireview.ContextRecurringRule{
				RuleID:      rr.ID,
				Payee:       rr.Payee,
				Description: rr.Description,
				Category:    rr.Category,
				Tags:        parseTagsJSON(rr.TagsJson),
				Icon:        rr.Icon,
				AmountMinor: rr.AmountMinor,
				Currency:    rr.Currency,
				Frequency:   ledger.NormalizeRecurringCadenceOrDefault(rr.Frequency, int(rr.IntervalCount), rr.IntervalUnit).ActivityPhrase(),
				NextRunDate: rr.NextRunDate,
				Active:      rr.Active != 0,
			}
			rules = append(rules, cr)
			ruleByID[cr.RuleID] = cr
		}

		reviewReq = aireview.ReviewRequest{
			Mode:             mode,
			ExcludeExpenseID: excludeID,
			GroupCurrency:    g.Currency,
			Categories:       parseGroupCategoriesJSON(g.CategoriesJson),
			Members:          ctxMembers,
			HasItems:         in.Body.HasItems,
			Proposed:         proposed,
			RecentExpenses:   selected,
			RecurringRules:   rules,
		}
		return nil
	})
	if err != nil {
		if _, isStatusErr := asHumaStatusError(err); isStatusErr {
			return nil, err
		}
		return aiReviewUnavailableOutput("context_error", group.ID, caller.ID, err.Error()), nil
	}

	if s.geminiQuota != nil {
		if ok, reason, _ := s.geminiQuota.allow(caller.ID, "expense_ai_review", "gemini"); !ok {
			return aiReviewUnavailableOutput("quota_"+reason, group.ID, caller.ID, ""), nil
		}
	}

	rawRes, err := s.deps.AIReviewer.ReviewExpense(ctx, reviewReq)
	if err != nil {
		return aiReviewUnavailableOutput("provider_error", group.ID, caller.ID, err.Error()), nil
	}
	res := aireview.SanitizeResult(reviewReq, rawRes)

	alreadyShownDups := make(map[string]struct{}, len(in.Body.AlreadyShownDuplicateIDs))
	for _, id := range in.Body.AlreadyShownDuplicateIDs {
		if tid := strings.TrimSpace(id); tid != "" {
			alreadyShownDups[tid] = struct{}{}
		}
	}

	dups := make([]AIReviewDuplicateDTO, 0, len(res.Duplicates))
	for _, d := range res.Duplicates {
		if _, alreadyShown := alreadyShownDups[d.ExpenseID]; alreadyShown {
			continue
		}
		ex, ok := expByID[d.ExpenseID]
		if !ok {
			continue
		}
		dups = append(dups, AIReviewDuplicateDTO{
			ExpenseID:    ex.ExpenseID,
			Payee:        ex.Payee,
			Description:  ex.Description,
			ExpenseDate:  ex.ExpenseDate,
			AmountMinor:  ex.AmountMinor,
			Currency:     ex.Currency,
			PaidByUserID: ex.PaidByUserID,
			PaidByName:   ex.PaidByName,
			Confidence:   d.Confidence,
			Reason:       d.Reason,
		})
	}

	matches := make([]AIReviewMatchDTO, 0, len(res.Matches))
	for _, m := range res.Matches {
		switch m.Kind {
		case aireview.MatchKindRecurringRule:
			rr, ok := ruleByID[m.TargetID]
			if !ok {
				continue
			}
			subtitle := rr.Frequency
			if rr.NextRunDate != "" {
				subtitle = strings.TrimSpace(subtitle + " · next " + rr.NextRunDate)
			}
			matches = append(matches, AIReviewMatchDTO{
				Kind:        m.Kind,
				TargetID:    rr.RuleID,
				Title:       expenseDisplayTitle(rr.Payee, rr.Description),
				Subtitle:    subtitle,
				AmountMinor: rr.AmountMinor,
				Currency:    rr.Currency,
				Frequency:   rr.Frequency,
				Reason:      m.Reason,
			})
		case aireview.MatchKindSimilarExpense:
			ex, ok := expByID[m.TargetID]
			if !ok {
				continue
			}
			matches = append(matches, AIReviewMatchDTO{
				Kind:        m.Kind,
				TargetID:    ex.ExpenseID,
				Title:       expenseDisplayTitle(ex.Payee, ex.Description),
				Subtitle:    ex.PaidByName,
				ExpenseDate: ex.ExpenseDate,
				AmountMinor: ex.AmountMinor,
				Currency:    ex.Currency,
				Reason:      m.Reason,
			})
		}
	}

	changes := make([]AIReviewChangeDTO, 0, len(res.ProposedChanges))
	for _, ch := range res.ProposedChanges {
		dto := AIReviewChangeDTO{
			Field:     ch.Field,
			Financial: ch.Financial || aireview.IsFinancialField(ch.Field),
			Reason:    ch.Reason,
		}
		switch ch.Field {
		case aireview.FieldAmountMinor:
			if ch.ProposedMinor == nil {
				continue
			}
			curAmt := reviewReq.Proposed.AmountMinor
			propAmt := *ch.ProposedMinor
			dto.CurrentMinor = &curAmt
			dto.ProposedMinor = &propAmt
		case aireview.FieldPaidByUserID:
			dto.CurrentString = reviewReq.Proposed.PaidByUserID
			dto.ProposedString = ch.ProposedString
			dto.CurrentLabel = memberNames[reviewReq.Proposed.PaidByUserID]
			dto.ProposedLabel = memberNames[ch.ProposedString]
		case aireview.FieldSplitMode:
			dto.CurrentString = reviewReq.Proposed.SplitMode
			dto.ProposedString = ch.ProposedString
		case aireview.FieldExpenseDate:
			dto.CurrentString = reviewReq.Proposed.ExpenseDate
			dto.ProposedString = ch.ProposedString
		case aireview.FieldPayee:
			dto.CurrentString = reviewReq.Proposed.Payee
			dto.ProposedString = ch.ProposedString
		case aireview.FieldDescription:
			dto.CurrentString = reviewReq.Proposed.Description
			dto.ProposedString = ch.ProposedString
		case aireview.FieldCategory:
			dto.CurrentString = reviewReq.Proposed.Category
			dto.ProposedString = ch.ProposedString
		case aireview.FieldIcon:
			dto.CurrentString = reviewReq.Proposed.Icon
			dto.ProposedString = ch.ProposedString
		case aireview.FieldTags:
			curTags := append([]string{}, reviewReq.Proposed.Tags...)
			propTags := append([]string{}, ch.ProposedTags...)
			dto.CurrentTags = &curTags
			dto.ProposedTags = &propTags
		case aireview.FieldMetadata:
			curMeta := aireview.StripInternalMetadata(reviewReq.Proposed.Metadata)
			propMeta := aireview.StripInternalMetadata(ch.ProposedMetadata)
			dto.CurrentMetadata = &curMeta
			dto.ProposedMetadata = &propMeta
		default:
			continue
		}
		changes = append(changes, dto)
	}

	return &aiReviewExpenseOutput{
		Body: AIReviewExpenseResponse{
			Status:          "ok",
			Summary:         res.Summary,
			Duplicates:      dups,
			Matches:         matches,
			ProposedChanges: changes,
		},
	}, nil
}
