package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

const (
	maxDuplicateChecksPerMin = 120
	duplicateCheckRateWindow = time.Minute
	maxDuplicateMatches      = 20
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
