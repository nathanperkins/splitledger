package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
	"github.com/nathanperkins/splitledger/internal/statement"
)

const (
	maxImportUploadBytes         = 10 << 20 // 10 MiB max statement file size
	maxSplitwiseUploadBytes      = 20 << 20 // 20 MiB max Splitwise JSON export size
	maxConcurrentImportParses    = 4
	maxImportParsesPerMin        = 20
	importRateWindow             = time.Minute
	maxActiveImportDraftsPerUser = 20
	maxImportFilenameBytes       = 120
	maxImportFormFieldBytes      = 32
)

// ImportSplitConfig stores optional per-row split overrides inside a private import draft.
type ImportSplitConfig struct {
	Participants []string           `json:"participants,omitempty"`
	ExactMinor   map[string]int64   `json:"exact_minor,omitempty"`
	Percents     map[string]float64 `json:"percents,omitempty"`
	Shares       map[string]float64 `json:"shares,omitempty"`
}

func (c ImportSplitConfig) isEmpty() bool {
	return len(c.Participants) == 0 && len(c.ExactMinor) == 0 && len(c.Percents) == 0 && len(c.Shares) == 0
}

func pruneImportSplitConfig(mode string, cfg ImportSplitConfig) ImportSplitConfig {
	switch mode {
	case "equal":
		return ImportSplitConfig{Participants: cfg.Participants}
	case "exact":
		return ImportSplitConfig{ExactMinor: cfg.ExactMinor}
	case "percent":
		return ImportSplitConfig{Percents: cfg.Percents}
	case "shares":
		return ImportSplitConfig{Shares: cfg.Shares}
	default:
		return ImportSplitConfig{}
	}
}

// ImportDraftRowDTO describes a single normalized candidate row inside a private import draft.
type ImportDraftRowDTO struct {
	ID                       string            `json:"id"`
	DraftID                  string            `json:"draft_id"`
	RowIndex                 int               `json:"row_index"`
	RowDate                  string            `json:"row_date"`
	Payee                    string            `json:"payee"`
	Description              string            `json:"description"`
	AmountMinor              int64             `json:"amount_minor"`
	Currency                 string            `json:"currency"`
	OriginalAmountMinor      *int64            `json:"original_amount_minor,omitempty"`
	OriginalCurrency         string            `json:"original_currency,omitempty"`
	FXRate                   string            `json:"fx_rate,omitempty"`
	FXRateDate               string            `json:"fx_rate_date,omitempty"`
	FXSource                 string            `json:"fx_source,omitempty"`
	IsRefund                 bool              `json:"is_refund"`
	IsSettlement             bool              `json:"is_settlement"`
	SettlementToUserID       string            `json:"settlement_to_user_id,omitempty"`
	SettlementMethod         string            `json:"settlement_method,omitempty"`
	Note                     string            `json:"note,omitempty"`
	Category                 string            `json:"category"`
	Tags                     []string          `json:"tags"`
	Metadata                 map[string]string `json:"metadata"`
	PaidByUserID             string            `json:"paid_by_user_id"`
	SplitMode                string            `json:"split_mode" enum:"default,equal,exact,percent,shares,personal"`
	SplitConfig              ImportSplitConfig `json:"split_config"`
	Fingerprint              string            `json:"fingerprint"`
	DuplicateOfExpenseID     string            `json:"duplicate_of_expense_id,omitempty"`
	DuplicateOfDescription   string            `json:"duplicate_of_description,omitempty"`
	DuplicateReason          string            `json:"duplicate_reason,omitempty"`
	DuplicateReasonLabel     string            `json:"duplicate_reason_label,omitempty"`
	ReplaceExisting          bool              `json:"replace_existing"`
	ReplaceExpenseID         string            `json:"replace_expense_id,omitempty"`
	ReplaceExpenseDesc       string            `json:"replace_expense_description,omitempty"`
	SuggestedParentExpenseID string            `json:"suggested_parent_expense_id,omitempty"`
	SuggestedParentDesc      string            `json:"suggested_parent_description,omitempty"`
	Selected                 bool              `json:"selected"`
	CommittedAt              string            `json:"committed_at,omitempty"`
	CommittedExpenseID       string            `json:"committed_expense_id,omitempty"`
	CommittedRefundID        string            `json:"committed_refund_id,omitempty"`
	CommittedSettlementID    string            `json:"committed_settlement_id,omitempty"`
}

// ImportDraftSummaryDTO summarizes a caller-owned import draft for list views.
type ImportDraftSummaryDTO struct {
	ID              string   `json:"id"`
	OwnerUserID     string   `json:"owner_user_id"`
	TargetGroupID   string   `json:"target_group_id"`
	Source          string   `json:"source" enum:"usaa,citi,usbank,bilt,splitwise,generic,pdf"`
	ParserMode      string   `json:"parser_mode" enum:"local_csv,local_pdf,gemini_pdf,mock_pdf,splitwise_json"`
	FilenameHint    string   `json:"filename_hint"`
	Warnings        []string `json:"warnings"`
	TotalRows       int      `json:"total_rows"`
	UncommittedRows int      `json:"uncommitted_rows"`
	CommittedRows   int      `json:"committed_rows"`
	SelectedRows    int      `json:"selected_rows"`
	DuplicateRows   int      `json:"duplicate_rows"`
	CreatedAt       string   `json:"created_at"`
	UpdatedAt       string   `json:"updated_at"`
}

// ImportDraftDTO returns full metadata and candidate rows for a private import draft.
type ImportDraftDTO struct {
	ID              string              `json:"id"`
	OwnerUserID     string              `json:"owner_user_id"`
	TargetGroupID   string              `json:"target_group_id"`
	Source          string              `json:"source" enum:"usaa,citi,usbank,bilt,splitwise,generic,pdf"`
	ParserMode      string              `json:"parser_mode" enum:"local_csv,local_pdf,gemini_pdf,mock_pdf,splitwise_json"`
	FilenameHint    string              `json:"filename_hint"`
	Warnings        []string            `json:"warnings"`
	TotalRows       int                 `json:"total_rows"`
	UncommittedRows int                 `json:"uncommitted_rows"`
	CommittedRows   int                 `json:"committed_rows"`
	SelectedRows    int                 `json:"selected_rows"`
	DuplicateRows   int                 `json:"duplicate_rows"`
	CreatedAt       string              `json:"created_at"`
	UpdatedAt       string              `json:"updated_at"`
	PendingStubs    []UserDTO           `json:"pending_stubs,omitempty"`
	Rows            []ImportDraftRowDTO `json:"rows"`
}

// CommitImportDraftResponse is returned after atomically committing selected draft rows.
type CommitImportDraftResponse struct {
	Draft                ImportDraftDTO     `json:"draft"`
	CommittedExpenses    []ExpenseDetailDTO `json:"committed_expenses"`
	ReplacedExpenses     []ExpenseDetailDTO `json:"replaced_expenses"`
	CommittedRefunds     []RefundDTO        `json:"committed_refunds"`
	CommittedSettlements []SettlementDTO    `json:"committed_settlements"`
	RemainingUncommitted int                `json:"remaining_uncommitted_count"`
	Cleared              bool               `json:"cleared"`
}

type listImportDraftsInput struct {
	GroupID        string `query:"group_id" maxLength:"128" doc:"Optional target group ID filter"`
	IncludeCleared bool   `query:"include_cleared" doc:"When true, includes fully committed drafts in addition to active drafts"`
}

type listImportDraftsOutput struct {
	Body struct {
		Drafts []ImportDraftSummaryDTO `json:"drafts"`
	}
}

type importDraftPathInput struct {
	DraftID string `path:"draftId" doc:"Import draft identifier"`
}

type importDraftRowPathInput struct {
	DraftID string `path:"draftId" doc:"Import draft identifier"`
	RowID   string `path:"rowId" doc:"Import draft row identifier"`
}

type patchImportDraftRowInput struct {
	DraftID string `path:"draftId" doc:"Import draft identifier"`
	RowID   string `path:"rowId" doc:"Import draft row identifier"`
	Body    struct {
		RowDate                  *string            `json:"row_date,omitempty" maxLength:"10" doc:"ISO transaction date (YYYY-MM-DD)"`
		Payee                    *string            `json:"payee,omitempty" maxLength:"120" doc:"Optional payee name (payee or description is required)"`
		Description              *string            `json:"description,omitempty" maxLength:"200" doc:"Optional expense description (payee or description is required)"`
		AmountMinor              *int64             `json:"amount_minor,omitempty" minimum:"1" doc:"Positive amount in minor units"`
		IsRefund                 *bool              `json:"is_refund,omitempty" doc:"Whether row represents a merchant refund/credit"`
		IsSettlement             *bool              `json:"is_settlement,omitempty" doc:"Whether row represents a settlement payment between members"`
		SettlementToUserID       *string            `json:"settlement_to_user_id,omitempty" maxLength:"128" doc:"Recipient user ID for settlement rows"`
		SettlementMethod         *string            `json:"settlement_method,omitempty" enum:"venmo,zelle,cash,bank" doc:"Payment method for settlement rows"`
		Note                     *string            `json:"note,omitempty" maxLength:"500" doc:"Optional note persisted as comment on expenses or note on settlements"`
		Category                 *string            `json:"category,omitempty" maxLength:"40" doc:"Exclusive category for this row"`
		Tags                     []string           `json:"tags,omitempty" maxItems:"20" doc:"Normalized category tags"`
		Metadata                 map[string]string  `json:"metadata,omitempty" doc:"Optional arbitrary key/value metadata (max 30 entries)"`
		PaidByUserID             *string            `json:"paid_by_user_id,omitempty" maxLength:"128" doc:"Group member user ID paying (or receiving refund)"`
		SplitMode                *string            `json:"split_mode,omitempty" enum:"default,equal,exact,percent,shares,personal" doc:"Split mode override or 'default' to inherit group default"`
		SplitConfig              *ImportSplitConfig `json:"split_config,omitempty" doc:"Per-row split configuration when split_mode is not 'default'"`
		ReplaceExisting          *bool              `json:"replace_existing,omitempty" doc:"When true, committing this expense row updates replace_expense_id in place instead of creating a new expense"`
		ReplaceExpenseID         *string            `json:"replace_expense_id,omitempty" maxLength:"128" doc:"Target existing expense ID to replace on commit (empty string clears)"`
		SuggestedParentExpenseID *string            `json:"suggested_parent_expense_id,omitempty" maxLength:"128" doc:"Linked parent expense ID for refund rows (empty string clears)"`
		Selected                 *bool              `json:"selected,omitempty" doc:"Whether row is selected for commit"`
	}
}

type importDraftOutput struct {
	Body ImportDraftDTO
}

type commitImportDraftOutput struct {
	Body CommitImportDraftResponse
}

func (s *server) registerImportRoutes(r *chi.Mux, humaAPI huma.API) {
	// Multipart uploads registered directly on Chi (matching receipts.go) for streaming
	// MaxBytesReader enforcement and strict in-memory zero-retention processing.
	r.Post("/api/groups/{groupId}/imports/parse", s.handleParseStatementImport)
	r.Post("/api/groups/{groupId}/imports/splitwise/inspect", s.handleInspectSplitwiseImport)
	r.Post("/api/groups/{groupId}/imports/splitwise/parse", s.handleParseSplitwiseImport)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "list-import-drafts",
		Method:      http.MethodGet,
		Path:        "/api/import-drafts",
		Summary:     "List private import drafts",
		Description: "Returns only the authenticated caller's private statement import drafts with summary counts (active drafts by default).",
		Tags:        []string{"Imports"},
	}, s.handleListImportDrafts)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-import-draft",
		Method:      http.MethodGet,
		Path:        "/api/import-drafts/{draftId}",
		Summary:     "Get private import draft",
		Description: "Returns a single caller-owned statement import draft and its candidate rows. Strictly 403 Forbidden for any other user.",
		Tags:        []string{"Imports"},
	}, s.handleGetImportDraft)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "update-import-draft-row",
		Method:      http.MethodPatch,
		Path:        "/api/import-drafts/{draftId}/rows/{rowId}",
		Summary:     "Edit draft row",
		Description: "Updates fields on an uncommitted row inside a caller-owned import draft and refreshes fingerprint and duplicate/refund suggestions.",
		Tags:        []string{"Imports"},
	}, s.handleUpdateImportDraftRow)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "delete-import-draft-row",
		Method:      http.MethodDelete,
		Path:        "/api/import-drafts/{draftId}/rows/{rowId}",
		Summary:     "Discard draft row",
		Description: "Deletes an uncommitted row from a caller-owned import draft.",
		Tags:        []string{"Imports"},
	}, s.handleDeleteImportDraftRow)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "commit-import-draft",
		Method:      http.MethodPost,
		Path:        "/api/import-drafts/{draftId}/commit",
		Summary:     "Commit selected draft rows",
		Description: "Atomically commits all selected uncommitted rows into group expenses and confirmed proportional linked refunds.",
		Tags:        []string{"Imports"},
	}, s.handleCommitImportDraft)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "delete-import-draft",
		Method:      http.MethodDelete,
		Path:        "/api/import-drafts/{draftId}",
		Summary:     "Discard import draft",
		Description: "Deletes a caller-owned import draft and cascades all of its rows.",
		Tags:        []string{"Imports"},
	}, s.handleDeleteImportDraft)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "list-import-batch-items",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/import-batches/{draftId}/items",
		Summary:     "List committed import batch items",
		Description: "Returns a paginated list of committed rows for an import batch belonging to the group, joined with live entity status.",
		Tags:        []string{"Imports"},
	}, s.handleListImportBatchItems)
}

func writeImportStatusError(w http.ResponseWriter, err error, fallbackMsg string) {
	var statusErr huma.StatusError
	if errors.As(err, &statusErr) {
		writeProblemError(w, statusErr.GetStatus(), statusErr.Error())
		return
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		writeProblemError(w, http.StatusRequestTimeout, "import request canceled or timed out")
		return
	}
	log.Printf("%s: %s", fallbackMsg, truncateForLog(err.Error()))
	writeProblemError(w, http.StatusInternalServerError, fallbackMsg)
}

func (s *server) handleParseStatementImport(w http.ResponseWriter, r *http.Request) {
	// authCacheHeadersMiddleware already sets Cache-Control: private, no-store and Vary: Cookie.
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		writeProblemError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		writeProblemError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}

	groupID := strings.TrimSpace(chi.URLParam(r, "groupId"))
	_, group, err := s.requireGroupMember(r.Context(), groupID)
	if err != nil {
		writeImportStatusError(w, err, "failed to authorize statement import")
		return
	}

	if allowed, retrySec := s.importLimiter.allow(user.ID); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		writeProblemError(w, http.StatusTooManyRequests, "rate limit exceeded: please wait before importing more statements")
		return
	}

	if s.importSem != nil {
		select {
		case s.importSem <- struct{}{}:
			defer func() { <-s.importSem }()
		default:
			w.Header().Set("Retry-After", "1")
			writeProblemError(w, http.StatusServiceUnavailable, "statement parser is busy; please retry shortly")
			return
		}
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxImportUploadBytes+maxMultipartOverhead)
	mr, err := r.MultipartReader()
	if err != nil {
		writeProblemError(w, http.StatusBadRequest, "expected multipart/form-data upload with a \"file\" field")
		return
	}

	var (
		data         []byte
		filenameHint string
		foundFile    bool
		allowGemini  = true
	)
	// Always wipe raw statement bytes from memory before returning (zero-retention guarantee).
	defer func() {
		clear(data)
	}()

	// Loop through all parts so optional "allow_gemini_pdf" overrides work regardless of field order.
	for {
		part, partErr := mr.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}
		if partErr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(partErr, &maxErr) {
				writeProblemError(w, http.StatusRequestEntityTooLarge, "statement file exceeds 10 MiB limit")
				return
			}
			writeProblemError(w, http.StatusBadRequest, "malformed multipart upload")
			return
		}

		switch part.FormName() {
		case "file":
			if foundFile {
				_, _ = io.Copy(io.Discard, part)
				_ = part.Close()
				continue
			}
			if rawName := part.FileName(); rawName != "" {
				filenameHint = sanitizeFilenameHint(rawName)
			}
			buf, readErr := io.ReadAll(io.LimitReader(part, maxImportUploadBytes+1))
			_ = part.Close()
			if readErr != nil {
				clear(buf)
				var maxErr *http.MaxBytesError
				if errors.As(readErr, &maxErr) {
					writeProblemError(w, http.StatusRequestEntityTooLarge, "statement file exceeds 10 MiB limit")
					return
				}
				writeProblemError(w, http.StatusBadRequest, "failed to read uploaded file")
				return
			}
			if len(buf) > maxImportUploadBytes {
				clear(buf)
				writeProblemError(w, http.StatusRequestEntityTooLarge, "statement file exceeds 10 MiB limit")
				return
			}
			data = buf
			foundFile = true

		case "allow_gemini_pdf":
			valBytes, readErr := io.ReadAll(io.LimitReader(part, maxImportFormFieldBytes+1))
			_ = part.Close()
			if readErr != nil || len(valBytes) > maxImportFormFieldBytes {
				writeProblemError(w, http.StatusBadRequest, "invalid allow_gemini_pdf field")
				return
			}
			rawVal := strings.TrimSpace(string(valBytes))
			if rawVal != "" {
				parsed, parseErr := strconv.ParseBool(rawVal)
				if parseErr != nil {
					writeProblemError(w, http.StatusUnprocessableEntity, "allow_gemini_pdf must be a boolean")
					return
				}
				allowGemini = parsed
			}

		default:
			_, _ = io.Copy(io.Discard, part)
			_ = part.Close()
		}
	}

	if !foundFile {
		writeProblemError(w, http.StatusBadRequest, "missing multipart file field \"file\"")
		return
	}
	if len(data) == 0 {
		writeProblemError(w, http.StatusUnprocessableEntity, "uploaded file is empty")
		return
	}

	var parsed statement.ParseResult
	switch {
	case statement.IsPDFBytes(data):
		baseExtractor := s.deps.StatementPDF
		if baseExtractor == nil {
			baseExtractor = statement.NewGeminiPDFExtractor("", "")
		}
		extractor := &quotaPDFExtractor{
			inner:  baseExtractor,
			quota:  s.geminiQuota,
			userID: user.ID,
		}
		parsed, err = statement.ParsePDF(r.Context(), statement.PDFParseRequest{
			Data:        data,
			Filename:    filenameHint,
			AllowGemini: allowGemini,
			Extractor:   extractor,
		})
		if err != nil {
			var quotaErr *geminiQuotaExceededError
			if errors.As(err, &quotaErr) {
				w.Header().Set("Retry-After", strconv.Itoa(quotaErr.retryAfterSec))
				writeProblemError(w, http.StatusTooManyRequests, quotaErr.Error())
				return
			}
			if errors.Is(err, statement.ErrPDFLocalExtractionFailed) {
				writeProblemErrorWithCode(w, http.StatusUnprocessableEntity, "pdf_local_extraction_failed", err.Error(), map[string]any{
					"allow_gemini_retry": true,
				})
				return
			}
			if errors.Is(err, statement.ErrInvalidPDF) || errors.Is(err, statement.ErrNoTransactions) {
				writeProblemError(w, http.StatusUnprocessableEntity, err.Error())
				return
			}
			if isGeminiCreditsExhaustedError(err) {
				log.Printf("statement PDF extraction failed (Gemini credits depleted): %s", truncateForLog(err.Error()))
				writeProblemErrorWithCode(
					w,
					http.StatusPaymentRequired,
					"gemini_credits_exhausted",
					"PDF statement extraction failed because the Gemini API key is out of credits — add credits or check billing in Google AI Studio, then try again.",
					nil,
				)
				return
			}
			if isTimeoutError(err) {
				writeProblemError(w, http.StatusGatewayTimeout, "PDF statement extraction timed out")
				return
			}
			if errors.Is(err, context.Canceled) {
				writeProblemError(w, http.StatusRequestTimeout, "PDF statement extraction was canceled")
				return
			}
			log.Printf("statement PDF extraction failed: %s", truncateForLog(err.Error()))
			writeProblemError(w, http.StatusBadGateway, "PDF statement extraction failed; please try again")
			return
		}

	case strings.HasSuffix(strings.ToLower(filenameHint), ".pdf"):
		writeProblemError(w, http.StatusUnprocessableEntity, statement.ErrInvalidPDF.Error())
		return

	case isLikelyCSVBytes(data):
		parsed, err = statement.ParseCSV(data)
		if err != nil {
			if errors.Is(err, statement.ErrUnsupportedCSV) || errors.Is(err, statement.ErrNoTransactions) {
				writeProblemError(w, http.StatusUnprocessableEntity, err.Error())
				return
			}
			log.Printf("statement CSV parse failed: %s", truncateForLog(err.Error()))
			writeProblemError(w, http.StatusUnprocessableEntity, "failed to parse CSV statement")
			return
		}

	default:
		writeProblemError(w, http.StatusUnsupportedMediaType, "unsupported file type: upload a CSV or PDF statement")
		return
	}

	// Abort before opening a write transaction if the client disconnected during parsing.
	if err := r.Context().Err(); err != nil {
		writeProblemError(w, http.StatusRequestTimeout, "import request canceled before saving draft")
		return
	}

	var draftDTO ImportDraftDTO
	err = s.runWriteTx(r.Context(), func(ctx context.Context, q *sqlc.Queries) error {
		caller, grp, txErr := s.requireGroupMemberTx(ctx, q, group.ID)
		if txErr != nil {
			return txErr
		}
		activeCount, txErr := q.CountActiveImportDraftsForOwner(ctx, caller.ID)
		if txErr != nil {
			return txErr
		}
		if activeCount >= maxActiveImportDraftsPerUser {
			return huma.Error409Conflict(fmt.Sprintf(
				"maximum of %d active import drafts reached; please commit or discard an existing draft before uploading another",
				maxActiveImportDraftsPerUser,
			))
		}

		activeExps, txErr := q.ListGroupActiveExpenses(ctx, grp.ID)
		if txErr != nil {
			return txErr
		}
		members, txErr := loadGroupMembersData(ctx, q, grp.ID)
		if txErr != nil {
			return txErr
		}

		merchantHistory := buildMerchantHistory(activeExps)
		categoryHistory := buildCategoryHistory(activeExps)
		groupCats := parseGroupCategoriesJSON(grp.CategoriesJson)
		existing := buildDuplicateExistingList(activeExps, members.Names)

		warnings := parsed.Warnings
		if warnings == nil {
			warnings = []string{}
		}
		now := db.NowRFC3339()
		draftID := db.NewID()
		draft, txErr := q.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
			ID:            draftID,
			OwnerUserID:   caller.ID,
			TargetGroupID: grp.ID,
			Source:        parsed.Source,
			ParserMode:    parsed.ParserMode,
			FilenameHint:  filenameHint,
			WarningsJson:  marshalJSONString(warnings, "[]"),
			CreatedAt:     now,
			UpdatedAt:     now,
		})
		if txErr != nil {
			return txErr
		}

		rowModels := make([]sqlc.ImportDraftRow, 0, len(parsed.Rows))
		for i, row := range parsed.Rows {
			fp := ledger.ExpenseFingerprint(row.Date, row.AmountMinor, row.Description)

			histTags, _ := ledger.SuggestTags(row.Description, merchantHistory)
			mergedTags := make([]string, 0, len(histTags)+len(row.SuggestedTags))
			mergedTags = append(mergedTags, histTags...)
			mergedTags = append(mergedTags, row.SuggestedTags...)
			allTags := ledger.NormalizeTags(mergedTags)

			rowCategory := ""
			if hint := strings.TrimSpace(row.CategoryHint); hint != "" {
				if resolved, err := ledger.ResolveCategory(hint, groupCats); err == nil {
					rowCategory = resolved
				} else if hintCat, _ := ledger.SuggestCategory(hint, []string{hint}, nil, groupCats); hintCat != ledger.DefaultFallbackCategory {
					rowCategory = hintCat
				}
			}
			if rowCategory == "" {
				rowCategory, _ = ledger.SuggestCategory(row.Description, allTags, categoryHistory, groupCats)
			}
			normTags := ledger.FilterCategoryDuplicateTags(allTags, rowCategory)
			if len(normTags) > statement.MaxSuggestedTagsPerRow {
				normTags = normTags[:statement.MaxSuggestedTagsPerRow]
			}
			if normTags == nil {
				normTags = []string{}
			}

			var (
				isRefundInt     int64
				dupExpID        sql.NullString
				dupReason       string
				suggestedParent sql.NullString
				selectedInt     int64 = 1
			)
			if row.IsRefund {
				isRefundInt = 1
				if match := ledger.SuggestRefundParent(ledger.RefundCandidate{
					Description: row.Description,
					RefundDate:  row.Date,
					AmountMinor: row.AmountMinor,
				}, existing); match != nil {
					suggestedParent = sql.NullString{String: match.ExpenseID, Valid: true}
					selectedInt = 1
				} else {
					// Unlinked refund rows default unchecked because commit requires a parent expense.
					selectedInt = 0
				}
			} else {
				matches := ledger.FindPossibleDuplicates(ledger.DuplicateCandidate{
					Description: row.Description,
					ExpenseDate: row.Date,
					AmountMinor: row.AmountMinor,
					Fingerprint: fp,
				}, existing)
				if len(matches) > 0 {
					dupExpID = sql.NullString{String: matches[0].ExpenseID, Valid: true}
					dupReason = matches[0].Reason
					selectedInt = 0
				}
			}

			meta := row.Metadata
			if meta == nil {
				meta = map[string]string{}
			}
			rm, txErr := q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
				ID:                       db.NewID(),
				DraftID:                  draft.ID,
				RowIndex:                 int64(i),
				RowDate:                  row.Date,
				Description:              row.Description,
				AmountMinor:              row.AmountMinor,
				IsRefund:                 isRefundInt,
				Category:                 rowCategory,
				TagsJson:                 marshalJSONString(normTags, "[]"),
				MetadataJson:             marshalJSONString(meta, "{}"),
				PaidByUserID:             caller.ID,
				SplitMode:                "default",
				SplitConfigJson:          "{}",
				Fingerprint:              fp,
				DuplicateOfExpenseID:     dupExpID,
				DuplicateReason:          dupReason,
				ReplaceExisting:          0,
				ReplaceExpenseID:         sql.NullString{},
				SuggestedParentExpenseID: suggestedParent,
				Selected:                 selectedInt,
				CommittedAt:              sql.NullString{},
				CommittedExpenseID:       sql.NullString{},
				CommittedRefundID:        sql.NullString{},
				SourceCreatedAt:          sql.NullString{String: row.SourceCreatedAt, Valid: row.SourceCreatedAt != ""},
				SourceUpdatedAt:          sql.NullString{String: row.SourceUpdatedAt, Valid: row.SourceUpdatedAt != ""},
			})
			if txErr != nil {
				return txErr
			}
			rowModels = append(rowModels, rm)
		}

		draftDTO = buildImportDraftDTO(draft, rowModels, activeExps)
		return nil
	})
	if err != nil {
		writeImportStatusError(w, err, "failed to save import draft")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	if err := json.NewEncoder(w).Encode(draftDTO); err != nil {
		log.Printf("encode parse statement response failed: %s", truncateForLog(err.Error()))
	}
}

func (s *server) handleListImportDrafts(ctx context.Context, in *listImportDraftsInput) (*listImportDraftsOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	includeCleared := int64(0)
	if in.IncludeCleared {
		includeCleared = 1
	}

	rows, err := s.deps.Queries.ListImportDraftsWithCountsForOwner(ctx, sqlc.ListImportDraftsWithCountsForOwnerParams{
		OwnerUserID:    caller.ID,
		GroupID:        strings.TrimSpace(in.GroupID),
		IncludeCleared: includeCleared,
	})
	if err != nil {
		log.Printf("list import drafts failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to list import drafts")
	}

	drafts := make([]ImportDraftSummaryDTO, 0, len(rows))
	for _, d := range rows {
		warnings := parseStringSliceJSON(d.WarningsJson)
		if warnings == nil {
			warnings = []string{}
		}
		drafts = append(drafts, ImportDraftSummaryDTO{
			ID:              d.ID,
			OwnerUserID:     d.OwnerUserID,
			TargetGroupID:   d.TargetGroupID,
			Source:          d.Source,
			ParserMode:      d.ParserMode,
			FilenameHint:    d.FilenameHint,
			Warnings:        warnings,
			TotalRows:       int(d.TotalRows),
			UncommittedRows: int(d.UncommittedRows),
			CommittedRows:   int(d.CommittedRows),
			SelectedRows:    int(d.SelectedRows),
			DuplicateRows:   int(d.DuplicateRows),
			CreatedAt:       d.CreatedAt,
			UpdatedAt:       d.UpdatedAt,
		})
	}
	out := &listImportDraftsOutput{}
	out.Body.Drafts = drafts
	return out, nil
}

func (s *server) handleGetImportDraft(ctx context.Context, in *importDraftPathInput) (*importDraftOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	var dto ImportDraftDTO
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		draft, txErr := loadOwnedImportDraftTx(ctx, q, in.DraftID, caller.ID)
		if txErr != nil {
			return txErr
		}
		rows, txErr := q.ListImportDraftRows(ctx, draft.ID)
		if txErr != nil {
			return txErr
		}
		// Only enrich with live group descriptions if caller is still a member of target_group_id.
		isMember, txErr := q.IsGroupMember(ctx, sqlc.IsGroupMemberParams{
			GroupID: draft.TargetGroupID,
			UserID:  caller.ID,
		})
		if txErr != nil {
			return txErr
		}
		var (
			activeExps   []sqlc.Expense
			pendingStubs []UserDTO
		)
		if isMember {
			activeExps, txErr = q.ListGroupActiveExpenses(ctx, draft.TargetGroupID)
			if txErr != nil {
				return txErr
			}
			pendingStubs, txErr = loadDraftPendingStubsTx(ctx, q, draft.TargetGroupID, draft.ID)
			if txErr != nil {
				return txErr
			}
		}
		dto = buildImportDraftDTO(draft, rows, activeExps)
		dto.PendingStubs = pendingStubs
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("get import draft failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load import draft")
	}
	return &importDraftOutput{Body: dto}, nil
}

func (s *server) handleUpdateImportDraftRow(ctx context.Context, in *patchImportDraftRowInput) (*importDraftOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	var dto ImportDraftDTO
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		draft, txErr := loadOwnedImportDraftTx(ctx, q, in.DraftID, caller.ID)
		if txErr != nil {
			return txErr
		}
		// Re-verify caller is still a member of target_group_id before mutating or referencing group data.
		_, grp, txErr := s.requireGroupMemberTx(ctx, q, draft.TargetGroupID)
		if txErr != nil {
			return txErr
		}
		row, txErr := q.GetImportDraftRow(ctx, sqlc.GetImportDraftRowParams{
			ID:      in.RowID,
			DraftID: draft.ID,
		})
		if txErr != nil {
			if errors.Is(txErr, sql.ErrNoRows) {
				return huma.Error404NotFound("import draft row not found")
			}
			return txErr
		}
		if row.CommittedAt.Valid {
			return huma.Error409Conflict("cannot edit a committed import draft row")
		}

		members, txErr := loadDraftAllowedMembersTx(ctx, q, draft.TargetGroupID, draft.ID)
		if txErr != nil {
			return txErr
		}
		activeExps, txErr := q.ListGroupActiveExpenses(ctx, draft.TargetGroupID)
		if txErr != nil {
			return txErr
		}

		rowDate := row.RowDate
		if in.Body.RowDate != nil {
			parsedDate, vErr := validateISODate(*in.Body.RowDate)
			if vErr != nil {
				return huma.Error422UnprocessableEntity(vErr.Error())
			}
			rowDate = parsedDate
		}

		rawPayee := row.Payee
		if in.Body.Payee != nil {
			rawPayee = strings.ToValidUTF8(*in.Body.Payee, "")
		}
		rawDesc := row.Description
		if in.Body.Description != nil {
			rawDesc = strings.ToValidUTF8(*in.Body.Description, "")
		}
		payee, desc, mdErr := validatePayeeAndDescription(rawPayee, rawDesc)
		if mdErr != nil {
			return huma.Error422UnprocessableEntity(mdErr.Error())
		}

		amountMinor := row.AmountMinor
		if in.Body.AmountMinor != nil {
			if *in.Body.AmountMinor <= 0 || *in.Body.AmountMinor > ledger.MaxLedgerAmountMinor {
				return huma.Error422UnprocessableEntity("amount_minor must be positive and within ledger bounds")
			}
			amountMinor = *in.Body.AmountMinor
		}

		wasRefund := row.IsRefund == 1
		isRefund := wasRefund
		if in.Body.IsRefund != nil {
			isRefund = *in.Body.IsRefund
		}

		wasSettlement := row.IsSettlement == 1
		isSettlement := wasSettlement
		if in.Body.IsSettlement != nil {
			isSettlement = *in.Body.IsSettlement
		}
		if isRefund && isSettlement {
			return huma.Error422UnprocessableEntity("a draft row cannot be both a refund and a settlement")
		}

		note := row.Note
		if in.Body.Note != nil {
			note = strings.TrimSpace(strings.ToValidUTF8(*in.Body.Note, ""))
			if len([]rune(note)) > statement.MaxNoteRunes {
				return huma.Error422UnprocessableEntity(fmt.Sprintf("note must be at most %d characters", statement.MaxNoteRunes))
			}
		}

		category, catErr := resolvePatchedCategory(in.Body.Category, row.Category, parseGroupCategoriesJSON(grp.CategoriesJson))
		if catErr != nil {
			return huma.Error422UnprocessableEntity(catErr.Error())
		}

		tags := parseStringSliceJSON(row.TagsJson)
		if in.Body.Tags != nil {
			normTags, vErr := validateTags(in.Body.Tags)
			if vErr != nil {
				return huma.Error422UnprocessableEntity(vErr.Error())
			}
			tags = normTags
		}

		metadata := parseMetadataJSON(row.MetadataJson)
		if in.Body.Metadata != nil {
			normMeta, vErr := validateMetadata(in.Body.Metadata)
			if vErr != nil {
				return huma.Error422UnprocessableEntity(vErr.Error())
			}
			metadata = normMeta
		}

		paidBy := row.PaidByUserID
		if in.Body.PaidByUserID != nil {
			paidBy = strings.TrimSpace(*in.Body.PaidByUserID)
			if _, ok := members.Set[paidBy]; !ok {
				return huma.Error422UnprocessableEntity("paid_by_user_id must be a member of the target group")
			}
		}

		settlementTo := row.SettlementToUserID
		settlementMethod := row.SettlementMethod
		if in.Body.SettlementToUserID != nil {
			target := strings.TrimSpace(*in.Body.SettlementToUserID)
			if target == "" {
				settlementTo = sql.NullString{}
			} else {
				if _, ok := members.Set[target]; !ok {
					return huma.Error422UnprocessableEntity("settlement_to_user_id must be a member of the target group")
				}
				settlementTo = sql.NullString{String: target, Valid: true}
			}
		}
		if in.Body.SettlementMethod != nil {
			m := strings.TrimSpace(*in.Body.SettlementMethod)
			switch m {
			case "", "venmo", "zelle", "cash", "bank":
				settlementMethod = m
			default:
				return huma.Error422UnprocessableEntity("invalid settlement_method")
			}
		}
		if isSettlement {
			if !settlementTo.Valid || strings.TrimSpace(settlementTo.String) == "" {
				return huma.Error422UnprocessableEntity("settlement_to_user_id is required for settlement rows")
			}
			if settlementTo.String == paidBy {
				return huma.Error422UnprocessableEntity("paid_by_user_id and settlement_to_user_id must differ")
			}
			if settlementMethod == "" {
				settlementMethod = "bank"
			}
		} else {
			settlementTo = sql.NullString{}
			settlementMethod = ""
		}

		splitMode := row.SplitMode
		splitCfg := parseImportSplitConfig(row.SplitConfigJson)
		if isSettlement {
			splitMode = "default"
			splitCfg = ImportSplitConfig{}
		} else {
			if in.Body.SplitMode != nil {
				splitMode = strings.TrimSpace(*in.Body.SplitMode)
				switch splitMode {
				case "default", "equal", "exact", "percent", "shares", "personal":
				default:
					return huma.Error422UnprocessableEntity("invalid split_mode")
				}
				if splitMode == "default" || splitMode == "personal" {
					if in.Body.SplitConfig != nil && !in.Body.SplitConfig.isEmpty() {
						return huma.Error422UnprocessableEntity(fmt.Sprintf("split_config must be empty when split_mode is '%s'", splitMode))
					}
					splitCfg = ImportSplitConfig{}
				}
			}
			if in.Body.SplitConfig != nil {
				if (splitMode == "default" || splitMode == "personal") && !in.Body.SplitConfig.isEmpty() {
					return huma.Error422UnprocessableEntity(fmt.Sprintf("split_config must be empty when split_mode is '%s'", splitMode))
				}
				splitCfg = pruneImportSplitConfig(splitMode, *in.Body.SplitConfig)
			} else if splitMode != "default" {
				splitCfg = pruneImportSplitConfig(splitMode, splitCfg)
			}
		}

		if !isSettlement && splitMode != "default" && (in.Body.SplitMode != nil || in.Body.SplitConfig != nil || in.Body.AmountMinor != nil || in.Body.PaidByUserID != nil) {
			if _, vErr := ledger.ComputeSplits(ledger.SplitInput{
				Mode:           ledger.SplitMode(splitMode),
				AmountMinor:    amountMinor,
				PaidByUserID:   paidBy,
				Participants:   splitCfg.Participants,
				ExactMinor:     splitCfg.ExactMinor,
				Percents:       splitCfg.Percents,
				Shares:         splitCfg.Shares,
				AllowedMembers: members.Set,
			}); vErr != nil {
				return huma.Error422UnprocessableEntity(vErr.Error())
			}
		}

		suggestedParent := row.SuggestedParentExpenseID
		if in.Body.SuggestedParentExpenseID != nil {
			parentID := strings.TrimSpace(*in.Body.SuggestedParentExpenseID)
			if parentID == "" {
				suggestedParent = sql.NullString{}
			} else {
				if !isRefund {
					return huma.Error422UnprocessableEntity("suggested_parent_expense_id can only be set on refund rows")
				}
				parentExp, pErr := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
					ID:      parentID,
					GroupID: draft.TargetGroupID,
				})
				if pErr != nil {
					if errors.Is(pErr, sql.ErrNoRows) {
						return huma.Error422UnprocessableEntity("suggested_parent_expense_id not found in target group")
					}
					return pErr
				}
				if parentExp.DeletedAt.Valid {
					return huma.Error422UnprocessableEntity("suggested_parent_expense_id refers to a deleted expense")
				}
				suggestedParent = sql.NullString{String: parentExp.ID, Valid: true}
			}
		}

		selectedInt := row.Selected
		if in.Body.Selected != nil {
			if *in.Body.Selected {
				selectedInt = 1
			} else {
				selectedInt = 0
			}
		}

		isRefundInt := int64(0)
		if isRefund {
			isRefundInt = 1
		}
		isSettlementInt := int64(0)
		if isSettlement {
			isSettlementInt = 1
		}

		fp := row.Fingerprint
		dupExpID := row.DuplicateOfExpenseID
		dupReason := row.DuplicateReason
		matchInputsChanged := in.Body.RowDate != nil || in.Body.Payee != nil || in.Body.Description != nil ||
			in.Body.AmountMinor != nil || in.Body.IsRefund != nil || in.Body.IsSettlement != nil ||
			in.Body.PaidByUserID != nil || in.Body.SettlementToUserID != nil || in.Body.SettlementMethod != nil
		if matchInputsChanged {
			if isSettlement {
				suggestedParent = sql.NullString{}
				dupExpID = sql.NullString{}
				dupReason = ""
				fp = ledger.ExpenseFingerprint(rowDate, amountMinor, fmt.Sprintf("settlement:%s:%s:%s", paidBy, settlementTo.String, settlementMethod))
				existingSts, stErr := q.ListGroupSettlements(ctx, draft.TargetGroupID)
				if stErr != nil {
					return stErr
				}
				for _, st := range existingSts {
					if st.FromUserID == paidBy && st.ToUserID == settlementTo.String && st.AmountMinor == amountMinor && st.SettledDate == rowDate {
						dupReason = duplicateReasonExistingSettlement
						break
					}
				}
			} else {
				fp = ledger.ExpenseFingerprint(rowDate, amountMinor, expenseMatchKey(payee, desc))
				existing := buildDuplicateExistingList(activeExps, members.Names)
				if isRefund {
					dupExpID = sql.NullString{}
					dupReason = ""
					if !wasRefund && in.Body.SuggestedParentExpenseID == nil && !suggestedParent.Valid {
						if match := ledger.SuggestRefundParent(ledger.RefundCandidate{
							Payee:       payee,
							Description: desc,
							RefundDate:  rowDate,
							AmountMinor: amountMinor,
						}, existing); match != nil {
							suggestedParent = sql.NullString{String: match.ExpenseID, Valid: true}
						}
					}
				} else {
					suggestedParent = sql.NullString{}
					matches := ledger.FindPossibleDuplicates(ledger.DuplicateCandidate{
						Payee:       payee,
						Description: desc,
						ExpenseDate: rowDate,
						AmountMinor: amountMinor,
						Fingerprint: fp,
					}, existing)
					if len(matches) > 0 {
						dupExpID = sql.NullString{String: matches[0].ExpenseID, Valid: true}
						dupReason = matches[0].Reason
					} else {
						dupExpID = sql.NullString{}
						dupReason = ""
					}
				}
			}
		}

		replaceExisting := row.ReplaceExisting == 1
		replaceExpenseID := row.ReplaceExpenseID
		clearedExplicitly := false
		validatedReplaceID := ""
		if in.Body.ReplaceExpenseID != nil {
			targetID := strings.TrimSpace(*in.Body.ReplaceExpenseID)
			if targetID == "" {
				replaceExpenseID = sql.NullString{}
				clearedExplicitly = true
			} else {
				if isRefund || isSettlement {
					return huma.Error422UnprocessableEntity("replace_expense_id can only be set on expense rows")
				}
				targetExp, tErr := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
					ID:      targetID,
					GroupID: draft.TargetGroupID,
				})
				if tErr != nil {
					if errors.Is(tErr, sql.ErrNoRows) {
						return huma.Error422UnprocessableEntity("replace_expense_id not found in target group")
					}
					return tErr
				}
				if targetExp.DeletedAt.Valid {
					return huma.Error422UnprocessableEntity("replace_expense_id refers to a deleted expense")
				}
				replaceExpenseID = sql.NullString{String: targetExp.ID, Valid: true}
				validatedReplaceID = targetExp.ID
			}
		}
		if in.Body.ReplaceExisting != nil {
			if *in.Body.ReplaceExisting && (isRefund || isSettlement) {
				return huma.Error422UnprocessableEntity("replace_existing can only be enabled on expense rows")
			}
			replaceExisting = *in.Body.ReplaceExisting
		}
		if isRefund || isSettlement || !replaceExisting {
			replaceExisting = false
			replaceExpenseID = sql.NullString{}
		} else {
			if !replaceExpenseID.Valid && !clearedExplicitly && dupExpID.Valid {
				replaceExpenseID = dupExpID
			}
			if !replaceExpenseID.Valid {
				return huma.Error422UnprocessableEntity("replace_expense_id is required when replace_existing is true")
			}
			if ((in.Body.ReplaceExisting != nil && *in.Body.ReplaceExisting) || in.Body.ReplaceExpenseID != nil) &&
				replaceExpenseID.String != validatedReplaceID {
				targetExp, tErr := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
					ID:      replaceExpenseID.String,
					GroupID: draft.TargetGroupID,
				})
				if tErr != nil {
					if errors.Is(tErr, sql.ErrNoRows) {
						return huma.Error422UnprocessableEntity("replace_expense_id not found in target group")
					}
					return tErr
				}
				if targetExp.DeletedAt.Valid {
					return huma.Error422UnprocessableEntity("replace_expense_id refers to a deleted expense")
				}
			}
		}

		replaceExistingInt := int64(0)
		if replaceExisting {
			replaceExistingInt = 1
		}

		if _, txErr := q.UpdateImportDraftRow(ctx, sqlc.UpdateImportDraftRowParams{
			RowDate:                  rowDate,
			Payee:                    payee,
			Description:              desc,
			AmountMinor:              amountMinor,
			IsRefund:                 isRefundInt,
			IsSettlement:             isSettlementInt,
			SettlementToUserID:       settlementTo,
			SettlementMethod:         settlementMethod,
			Note:                     note,
			Category:                 category,
			TagsJson:                 marshalJSONString(tags, "[]"),
			MetadataJson:             marshalJSONString(metadata, "{}"),
			PaidByUserID:             paidBy,
			SplitMode:                splitMode,
			SplitConfigJson:          marshalJSONString(splitCfg, "{}"),
			Fingerprint:              fp,
			DuplicateOfExpenseID:     dupExpID,
			DuplicateReason:          dupReason,
			ReplaceExisting:          replaceExistingInt,
			ReplaceExpenseID:         replaceExpenseID,
			SuggestedParentExpenseID: suggestedParent,
			Selected:                 selectedInt,
			ID:                       row.ID,
			DraftID:                  draft.ID,
		}); txErr != nil {
			if errors.Is(txErr, sql.ErrNoRows) {
				return huma.Error409Conflict("cannot edit a committed import draft row")
			}
			return txErr
		}
		if amountMinor != row.AmountMinor && (row.OriginalAmountMinor.Valid || row.FxSource != "") {
			rowCurr := strings.TrimSpace(row.Currency)
			if rowCurr == "" {
				rowCurr = ledger.DefaultCurrency
			}
			if _, txErr := q.SetImportDraftRowFX(ctx, sqlc.SetImportDraftRowFXParams{
				Currency: rowCurr,
				FxSource: "",
				ID:       row.ID,
				DraftID:  draft.ID,
			}); txErr != nil {
				if errors.Is(txErr, sql.ErrNoRows) {
					return huma.Error409Conflict("cannot edit a committed import draft row")
				}
				return txErr
			}
		}

		now := db.NowRFC3339()
		if txErr := q.TouchImportDraftUpdatedAt(ctx, sqlc.TouchImportDraftUpdatedAtParams{
			UpdatedAt: now,
			ID:        draft.ID,
		}); txErr != nil {
			return txErr
		}
		draft.UpdatedAt = now

		rows, txErr := q.ListImportDraftRows(ctx, draft.ID)
		if txErr != nil {
			return txErr
		}
		pendingStubs, txErr := loadDraftPendingStubsTx(ctx, q, draft.TargetGroupID, draft.ID)
		if txErr != nil {
			return txErr
		}
		dto = buildImportDraftDTO(draft, rows, activeExps)
		dto.PendingStubs = pendingStubs
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("update import draft row failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to update import draft row")
	}
	return &importDraftOutput{Body: dto}, nil
}

func (s *server) handleDeleteImportDraftRow(ctx context.Context, in *importDraftRowPathInput) (*importDraftOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	var dto ImportDraftDTO
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		draft, txErr := loadOwnedImportDraftTx(ctx, q, in.DraftID, caller.ID)
		if txErr != nil {
			return txErr
		}
		// Re-verify caller is still a member of target_group_id before mutating rows.
		if _, _, txErr := s.requireGroupMemberTx(ctx, q, draft.TargetGroupID); txErr != nil {
			return txErr
		}
		row, txErr := q.GetImportDraftRow(ctx, sqlc.GetImportDraftRowParams{
			ID:      in.RowID,
			DraftID: draft.ID,
		})
		if txErr != nil {
			if errors.Is(txErr, sql.ErrNoRows) {
				return huma.Error404NotFound("import draft row not found")
			}
			return txErr
		}
		if row.CommittedAt.Valid {
			return huma.Error409Conflict("cannot delete a committed import draft row")
		}
		stubIDs, txErr := loadDraftStubIDsFromRowsTx(ctx, q, []sqlc.ImportDraftRow{row})
		if txErr != nil {
			return txErr
		}
		deleted, txErr := q.DeleteUncommittedImportDraftRow(ctx, sqlc.DeleteUncommittedImportDraftRowParams{
			ID:      row.ID,
			DraftID: draft.ID,
		})
		if txErr != nil {
			return txErr
		}
		if deleted == 0 {
			return huma.Error409Conflict("cannot delete a committed import draft row")
		}
		if len(stubIDs) > 0 {
			if txErr := q.DeleteOrphanStubUsers(ctx, stubIDs); txErr != nil {
				return txErr
			}
		}
		now := db.NowRFC3339()
		if txErr := q.TouchImportDraftUpdatedAt(ctx, sqlc.TouchImportDraftUpdatedAtParams{
			UpdatedAt: now,
			ID:        draft.ID,
		}); txErr != nil {
			return txErr
		}
		draft.UpdatedAt = now

		rows, txErr := q.ListImportDraftRows(ctx, draft.ID)
		if txErr != nil {
			return txErr
		}
		activeExps, txErr := q.ListGroupActiveExpenses(ctx, draft.TargetGroupID)
		if txErr != nil {
			return txErr
		}
		pendingStubs, txErr := loadDraftPendingStubsTx(ctx, q, draft.TargetGroupID, draft.ID)
		if txErr != nil {
			return txErr
		}
		dto = buildImportDraftDTO(draft, rows, activeExps)
		dto.PendingStubs = pendingStubs
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("delete import draft row failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to delete import draft row")
	}
	return &importDraftOutput{Body: dto}, nil
}

func (s *server) handleCommitImportDraft(ctx context.Context, in *importDraftPathInput) (*commitImportDraftOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	var (
		resp      CommitImportDraftResponse
		groupID   string
		groupName string
		pushBody  string
	)
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		draft, txErr := loadOwnedImportDraftTx(ctx, q, in.DraftID, caller.ID)
		if txErr != nil {
			return txErr
		}
		// Re-verify caller is still a member of the target group inside the write transaction.
		txCaller, group, txErr := s.requireGroupMemberTx(ctx, q, draft.TargetGroupID)
		if txErr != nil {
			return txErr
		}
		groupID = group.ID
		groupName = group.Name

		members, txErr := loadGroupMembersData(ctx, q, group.ID)
		if txErr != nil {
			return txErr
		}
		rows, txErr := q.ListImportDraftRows(ctx, draft.ID)
		if txErr != nil {
			return txErr
		}

		var selected []sqlc.ImportDraftRow
		for _, r := range rows {
			if r.Selected == 1 && !r.CommittedAt.Valid {
				selected = append(selected, r)
			}
		}
		if len(selected) == 0 {
			return huma.Error422UnprocessableEntity("no selected uncommitted rows to commit")
		}

		now := db.NowRFC3339()

		// Add any stub users referenced by selected rows to group_members atomically at commit time.
		draftStubIDs, txErr := loadDraftStubIDsFromRowsTx(ctx, q, selected)
		if txErr != nil {
			return txErr
		}
		if len(draftStubIDs) > 0 {
			for _, stubID := range draftStubIDs {
				if txErr := q.EnsureGroupMember(ctx, sqlc.EnsureGroupMemberParams{
					GroupID:  group.ID,
					UserID:   stubID,
					Role:     "member",
					JoinedAt: now,
				}); txErr != nil {
					return txErr
				}
			}
			members, txErr = loadGroupMembersData(ctx, q, group.ID)
			if txErr != nil {
				return txErr
			}
		}

		activeExps, txErr := q.ListGroupActiveExpenses(ctx, group.ID)
		if txErr != nil {
			return txErr
		}
		merchantHistory := buildMerchantHistory(activeExps)

		latestCP, txErr := s.loadLatestCheckpointDTO(ctx, q, group.ID, txCaller.ID)
		if txErr != nil {
			return txErr
		}

		committedExpenses := make([]ExpenseDetailDTO, 0)
		replacedExpenses := make([]ExpenseDetailDTO, 0)
		committedRefunds := make([]RefundDTO, 0)
		committedSettlements := make([]SettlementDTO, 0)
		seenReplaceTargets := make(map[string]bool)
		hasSettlements := false

		// Reject multiple selected rows targeting the exact same expense for replacement.
		for _, row := range selected {
			if row.IsSettlement == 1 {
				hasSettlements = true
				continue
			}
			if row.IsRefund == 1 || row.ReplaceExisting != 1 {
				continue
			}
			targetID := strings.TrimSpace(row.ReplaceExpenseID.String)
			if targetID == "" {
				continue
			}
			if seenReplaceTargets[targetID] {
				return huma.Error422UnprocessableEntity("multiple selected rows cannot replace the same expense in one commit")
			}
			seenReplaceTargets[targetID] = true
		}

		// Commit replacements first. When settlements are present, commit opening-balance
		// carry-forward rows first, then remaining rows chronologically by source_created_at ASC
		// when all non-opening rows provide it (falling back to row_date ASC, is_settlement ASC,
		// is_refund ASC, row_index ASC for bank CSVs or mixed drafts) so historical settlement
		// lines stamp checkpoints accurately.
		orderedSelected := make([]sqlc.ImportDraftRow, 0, len(selected))
		if hasSettlements {
			type commitSortEntry struct {
				row       sqlc.ImportDraftRow
				isOpening bool
			}
			var rest []commitSortEntry
			allHaveSourceCreatedAt := true
			for _, row := range selected {
				if row.IsRefund == 0 && row.IsSettlement == 0 && row.ReplaceExisting == 1 {
					orderedSelected = append(orderedSelected, row)
					continue
				}
				meta := parseMetadataJSON(row.MetadataJson)
				isOpening := meta["splitwise_opening_balance"] == "true"
				if !isOpening && (!row.SourceCreatedAt.Valid || strings.TrimSpace(row.SourceCreatedAt.String) == "") {
					allHaveSourceCreatedAt = false
				}
				rest = append(rest, commitSortEntry{
					row:       row,
					isOpening: isOpening,
				})
			}
			slices.SortFunc(rest, func(a, b commitSortEntry) int {
				if a.isOpening != b.isOpening {
					if a.isOpening {
						return -1
					}
					return 1
				}
				if allHaveSourceCreatedAt && !a.isOpening {
					ca := strings.TrimSpace(a.row.SourceCreatedAt.String)
					cb := strings.TrimSpace(b.row.SourceCreatedAt.String)
					if ca != cb {
						return strings.Compare(ca, cb)
					}
				}
				if a.row.RowDate != b.row.RowDate {
					return strings.Compare(a.row.RowDate, b.row.RowDate)
				}
				if a.row.IsSettlement != b.row.IsSettlement {
					if a.row.IsSettlement < b.row.IsSettlement {
						return -1
					}
					return 1
				}
				if a.row.IsRefund != b.row.IsRefund {
					if a.row.IsRefund < b.row.IsRefund {
						return -1
					}
					return 1
				}
				if a.row.RowIndex < b.row.RowIndex {
					return -1
				}
				if a.row.RowIndex > b.row.RowIndex {
					return 1
				}
				return 0
			})
			for _, entry := range rest {
				orderedSelected = append(orderedSelected, entry.row)
			}
		} else {
			for _, row := range selected {
				if row.IsRefund == 0 && row.ReplaceExisting == 1 {
					orderedSelected = append(orderedSelected, row)
				}
			}
			for _, row := range selected {
				if row.IsRefund == 0 && row.ReplaceExisting != 1 {
					orderedSelected = append(orderedSelected, row)
				}
			}
			for _, row := range selected {
				if row.IsRefund == 1 {
					orderedSelected = append(orderedSelected, row)
				}
			}
		}

		isBatch := len(orderedSelected) >= 2
		for _, row := range orderedSelected {
			switch {
			case row.IsSettlement == 1:
				stDTO, txErr := s.commitImportSettlementRowTx(ctx, q, draft, row, txCaller, group, members, now, isBatch)
				if txErr != nil {
					return txErr
				}
				committedSettlements = append(committedSettlements, stDTO)
			case row.IsRefund == 1:
				refDTO, txErr := s.commitImportRefundRowTx(ctx, q, draft, row, txCaller, group, members, latestCP, now, isBatch)
				if txErr != nil {
					return txErr
				}
				committedRefunds = append(committedRefunds, refDTO)
			default:
				expDTO, replaced, txErr := s.commitImportExpenseRowTx(ctx, q, draft, row, txCaller, group, members, merchantHistory, now, isBatch)
				if txErr != nil {
					return txErr
				}
				if replaced {
					replacedExpenses = append(replacedExpenses, expDTO)
				} else {
					committedExpenses = append(committedExpenses, expDTO)
				}
			}
		}

		if isBatch {
			groupCurr := strings.TrimSpace(group.Currency)
			if groupCurr == "" {
				groupCurr = ledger.DefaultCurrency
			}
			batchState := buildImportBatchAuditState(draft, groupCurr, committedExpenses, replacedExpenses, committedRefunds, committedSettlements)
			batchSummary := formatImportBatchSummary(txCaller.Name, batchState)
			if _, txErr := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
				ID:          db.NewID(),
				GroupID:     group.ID,
				EntityType:  "import_batch",
				EntityID:    draft.ID,
				Action:      "imported",
				ActorUserID: txCaller.ID,
				Summary:     batchSummary,
				BeforeJson:  sql.NullString{},
				AfterJson:   sql.NullString{String: marshalJSONString(batchState, "{}"), Valid: true},
				CreatedAt:   now,
			}); txErr != nil {
				return txErr
			}
		}

		if txErr := q.TouchImportDraftUpdatedAt(ctx, sqlc.TouchImportDraftUpdatedAtParams{
			UpdatedAt: now,
			ID:        draft.ID,
		}); txErr != nil {
			return txErr
		}
		draft.UpdatedAt = now

		if len(replacedExpenses) > 0 {
			activeExps, txErr = q.ListGroupActiveExpenses(ctx, group.ID)
			if txErr != nil {
				return txErr
			}
		}

		updatedRows, txErr := q.ListImportDraftRows(ctx, draft.ID)
		if txErr != nil {
			return txErr
		}
		updatedDraftDTO := buildImportDraftDTO(draft, updatedRows, activeExps)
		pendingStubs, txErr := loadDraftPendingStubsTx(ctx, q, group.ID, draft.ID)
		if txErr != nil {
			return txErr
		}
		updatedDraftDTO.PendingStubs = pendingStubs
		remaining, txErr := q.CountUncommittedImportDraftRows(ctx, draft.ID)
		if txErr != nil {
			return txErr
		}

		pushBody = formatImportCommitPushBody(txCaller.Name, len(committedExpenses), len(replacedExpenses), len(committedRefunds), len(committedSettlements))
		resp = CommitImportDraftResponse{
			Draft:                updatedDraftDTO,
			CommittedExpenses:    committedExpenses,
			ReplacedExpenses:     replacedExpenses,
			CommittedRefunds:     committedRefunds,
			CommittedSettlements: committedSettlements,
			RemainingUncommitted: int(remaining),
			Cleared:              remaining == 0,
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("commit import draft failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to commit import draft")
	}

	s.notifyGroupChanged(groupID)
	// Send exactly one summary partner push notification after the write transaction commits.
	if pushBody != "" {
		s.notifyGroup(ctx, groupID, caller.ID, push.Message{
			Title: groupName,
			Body:  pushBody,
			URL:   groupActivityURL(groupID),
			Tag:   "import-" + in.DraftID,
		})
		s.checkAndNotifyBudgetThresholds(ctx, groupID)
	}

	return &commitImportDraftOutput{Body: resp}, nil
}

func resolvedFXFromDraftRow(row sqlc.ImportDraftRow, groupCurrency string) (resolvedFX, error) {
	canonCurr := strings.TrimSpace(row.Currency)
	if canonCurr == "" {
		canonCurr = groupCurrency
	}
	if canonCurr == "" {
		canonCurr = ledger.DefaultCurrency
	}
	if strings.TrimSpace(row.Currency) != "" && groupCurrency != "" && canonCurr != groupCurrency {
		return resolvedFX{}, huma.Error409Conflict(fmt.Sprintf("import draft row currency (%s) does not match group primary currency (%s)", canonCurr, groupCurrency))
	}
	if !row.OriginalAmountMinor.Valid || !row.OriginalCurrency.Valid || row.OriginalCurrency.String == canonCurr {
		return resolvedFX{
			isForeign:            false,
			canonicalCurrency:    canonCurr,
			canonicalAmountMinor: row.AmountMinor,
			fxSource:             "",
		}, nil
	}
	fxRate := strings.TrimSpace(row.FxRate.String)
	fxDate := strings.TrimSpace(row.FxRateDate.String)
	if !row.FxRate.Valid || fxRate == "" || !row.FxRateDate.Valid || fxDate == "" {
		return resolvedFX{}, huma.Error422UnprocessableEntity("foreign-currency import draft row is missing fx_rate or fx_rate_date")
	}
	fxSrc := strings.TrimSpace(row.FxSource)
	if fxSrc != "manual" && fxSrc != "frankfurter_v2" {
		return resolvedFX{}, huma.Error422UnprocessableEntity(fmt.Sprintf("foreign-currency import draft row has invalid fx_source %q", row.FxSource))
	}
	return resolvedFX{
		isForeign:            true,
		canonicalCurrency:    canonCurr,
		canonicalAmountMinor: row.AmountMinor,
		originalAmountMinor:  row.OriginalAmountMinor.Int64,
		originalCurrency:     row.OriginalCurrency.String,
		fxRate:               fxRate,
		fxRateDate:           fxDate,
		fxSource:             fxSrc,
	}, nil
}

func importRowTimestamps(row sqlc.ImportDraftRow, fallbackNow string) (createdAt, updatedAt string, hasSource bool) {
	createdAt = strings.TrimSpace(row.SourceCreatedAt.String)
	if !row.SourceCreatedAt.Valid || createdAt == "" {
		return fallbackNow, fallbackNow, false
	}
	updatedAt = strings.TrimSpace(row.SourceUpdatedAt.String)
	if !row.SourceUpdatedAt.Valid || updatedAt == "" {
		updatedAt = createdAt
	}
	return createdAt, updatedAt, true
}

func (s *server) commitImportSettlementRowTx(
	ctx context.Context,
	q *sqlc.Queries,
	draft sqlc.ImportDraft,
	row sqlc.ImportDraftRow,
	caller *sqlc.User,
	group sqlc.Group,
	members groupMembersData,
	now string,
	skipActivityLog bool,
) (SettlementDTO, error) {
	rowTitle := expenseDisplayTitle(row.Payee, row.Description)
	fromID := strings.TrimSpace(row.PaidByUserID)
	toID := strings.TrimSpace(row.SettlementToUserID.String)
	if !row.SettlementToUserID.Valid || toID == "" {
		return SettlementDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("settlement row %q requires settlement_to_user_id", rowTitle))
	}
	if fromID == toID {
		return SettlementDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("settlement row %q sender and recipient must differ", rowTitle))
	}
	if _, ok := members.Set[fromID]; !ok {
		return SettlementDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("settlement row %q sender must be a group member", rowTitle))
	}
	if _, ok := members.Set[toID]; !ok {
		return SettlementDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("settlement row %q recipient must be a group member", rowTitle))
	}
	method := strings.TrimSpace(row.SettlementMethod)
	if method == "" {
		method = "bank"
	}
	switch method {
	case "venmo", "zelle", "cash", "bank":
	default:
		return SettlementDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("settlement row %q has invalid method %q", rowTitle, method))
	}

	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}
	rowFX, err := resolvedFXFromDraftRow(row, groupCurr)
	if err != nil {
		return SettlementDTO{}, err
	}
	if method == "venmo" && (rowFX.canonicalCurrency != ledger.DefaultCurrency || (rowFX.isForeign && rowFX.originalCurrency != ledger.DefaultCurrency)) {
		return SettlementDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("settlement row %q: Venmo settlements are only supported in USD for USD groups", rowTitle))
	}
	createdAt, _, _ := importRowTimestamps(row, now)
	res, err := s.createSettlementTx(ctx, q, caller, group, members, fromID, toID, row.AmountMinor, method, strings.TrimSpace(row.Note), row.RowDate, createdAt, now, &rowFX, skipActivityLog)
	if err != nil {
		return SettlementDTO{}, err
	}

	if _, err := q.MarkImportDraftRowCommitted(ctx, sqlc.MarkImportDraftRowCommittedParams{
		CommittedAt:           sql.NullString{String: now, Valid: true},
		CommittedExpenseID:    sql.NullString{},
		CommittedRefundID:     sql.NullString{},
		CommittedSettlementID: sql.NullString{String: res.Settlement.ID, Valid: true},
		ID:                    row.ID,
		DraftID:               draft.ID,
	}); err != nil {
		return SettlementDTO{}, err
	}
	return res.Settlement, nil
}

func (s *server) commitImportExpenseRowTx(
	ctx context.Context,
	q *sqlc.Queries,
	draft sqlc.ImportDraft,
	row sqlc.ImportDraftRow,
	caller *sqlc.User,
	group sqlc.Group,
	members groupMembersData,
	merchantHistory map[string][]string,
	now string,
	skipActivityLog bool,
) (ExpenseDetailDTO, bool, error) {
	rowTitle := expenseDisplayTitle(row.Payee, row.Description)
	if _, ok := members.Set[row.PaidByUserID]; !ok {
		return ExpenseDetailDTO{}, false, huma.Error422UnprocessableEntity(fmt.Sprintf("expense row %q paid_by_user_id must be a group member", rowTitle))
	}
	if row.ReplaceExisting == 1 {
		expDTO, err := s.replaceImportExpenseRowTx(ctx, q, draft, row, caller, group, rowTitle, now)
		return expDTO, true, err
	}
	splitModeArg := row.SplitMode
	if splitModeArg == "default" {
		splitModeArg = ""
	}
	cfg := parseImportSplitConfig(row.SplitConfigJson)
	mode, splitRes, _, err := computeSplitsForCreate(
		group, members,
		row.AmountMinor, row.PaidByUserID, splitModeArg,
		cfg.Participants, cfg.ExactMinor, cfg.Percents, cfg.Shares,
		nil, 0, 0,
	)
	if err != nil {
		return ExpenseDetailDTO{}, false, huma.Error422UnprocessableEntity(fmt.Sprintf("expense row %q: %s", rowTitle, err.Error()))
	}

	normTags := parseStringSliceJSON(row.TagsJson)
	if normTags == nil {
		normTags = []string{}
	}
	rowMeta := parseMetadataJSON(row.MetadataJson)
	createdAt, updatedAt, hasSourceTS := importRowTimestamps(row, now)
	if hasSourceTS {
		if rowMeta == nil {
			rowMeta = map[string]string{}
		}
		if _, exists := rowMeta["imported_at"]; !exists && len(rowMeta) >= maxMetadataEntries {
			return ExpenseDetailDTO{}, false, huma.Error422UnprocessableEntity(fmt.Sprintf("expense row %q: at most %d metadata entries are allowed per expense (remove one key to leave room for imported_at)", rowTitle, maxMetadataEntries))
		}
		rowMeta["imported_at"] = now
	}
	groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
	rowCategory := strings.TrimSpace(row.Category)
	if rowCategory == "" {
		rowCategory = ledger.DefaultFallbackCategory
	} else if resolved, err := ledger.ResolveCategory(rowCategory, groupCats); err == nil {
		rowCategory = resolved
	}
	matchKey := expenseMatchKey(row.Payee, row.Description)
	icon := ""

	// Preserve row.Fingerprint when non-empty; store NULL when normalized merchant is empty.
	fp := strings.TrimSpace(row.Fingerprint)
	if fp == "" {
		fp = ledger.ExpenseFingerprint(row.RowDate, splitRes.TotalMinor, matchKey)
	}
	var fpNull sql.NullString
	if fp != "" {
		fpNull = sql.NullString{String: fp, Valid: true}
	}

	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}
	rowFX, err := resolvedFXFromDraftRow(row, groupCurr)
	if err != nil {
		return ExpenseDetailDTO{}, false, err
	}

	expID := db.NewID()
	if _, err := q.CreateExpense(ctx, sqlc.CreateExpenseParams{
		ID:                expID,
		GroupID:           group.ID,
		Payee:             row.Payee,
		Description:       row.Description,
		Icon:              icon,
		Category:          rowCategory,
		TagsJson:          marshalJSONString(normTags, "[]"),
		MetadataJson:      marshalJSONString(rowMeta, "{}"),
		ExpenseDate:       row.RowDate,
		AmountMinor:       splitRes.TotalMinor,
		Currency:          rowFX.canonicalCurrency,
		PaidByUserID:      row.PaidByUserID,
		SplitMode:         mode,
		TaxMinor:          0,
		TipMinor:          0,
		ReceiptUri:        sql.NullString{},
		ImportFingerprint: fpNull,
		RecurringRuleID:   sql.NullString{},
		DeletedAt:         sql.NullString{},
		CreatedBy:         caller.ID,
		CreatedAt:         createdAt,
		UpdatedAt:         updatedAt,
	}); err != nil {
		return ExpenseDetailDTO{}, false, err
	}
	if rowFX.isForeign {
		origAmt, origCurr, fxRate, fxRateDate, fxSource := rowFX.dbColumns()
		if _, err := q.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
			Currency:            rowFX.canonicalCurrency,
			OriginalAmountMinor: origAmt,
			OriginalCurrency:    origCurr,
			FxRate:              fxRate,
			FxRateDate:          fxRateDate,
			FxSource:            fxSource,
			UpdatedAt:           updatedAt,
			ID:                  expID,
			GroupID:             group.ID,
		}); err != nil {
			return ExpenseDetailDTO{}, false, err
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
			return ExpenseDetailDTO{}, false, err
		}
	}

	if noteBody := strings.TrimSpace(row.Note); noteBody != "" {
		if _, err := q.CreateExpenseComment(ctx, sqlc.CreateExpenseCommentParams{
			ID:        db.NewID(),
			ExpenseID: expID,
			UserID:    caller.ID,
			Body:      noteBody,
			CreatedAt: now,
		}); err != nil {
			return ExpenseDetailDTO{}, false, err
		}
	}

	var auditOrigAmt *int64
	var auditOrigCurr, auditFXRate, auditFXDate, auditFXSrc string
	if rowFX.isForeign {
		v := rowFX.originalAmountMinor
		auditOrigAmt = &v
		auditOrigCurr = rowFX.originalCurrency
		auditFXRate = rowFX.fxRate
		auditFXDate = rowFX.fxRateDate
		auditFXSrc = rowFX.fxSource
	}
	auditAfter := expenseAuditState{
		Payee:               row.Payee,
		Description:         row.Description,
		Icon:                icon,
		ExpenseDate:         row.RowDate,
		AmountMinor:         splitRes.TotalMinor,
		Currency:            rowFX.canonicalCurrency,
		OriginalAmountMinor: auditOrigAmt,
		OriginalCurrency:    auditOrigCurr,
		FXRate:              auditFXRate,
		FXRateDate:          auditFXDate,
		FXSource:            auditFXSrc,
		PaidByUserID:        row.PaidByUserID,
		SplitMode:           mode,
		Splits:              splitRes.OwedByUser,
		Category:            rowCategory,
		Tags:                normTags,
		Metadata:            rowMeta,
	}
	if !skipActivityLog {
		summary := fmt.Sprintf("%s imported %s (%s)", caller.Name, expenseDisplayTitle(row.Payee, row.Description), ledger.FormatMinorCurrencyGrouped(splitRes.TotalMinor, rowFX.canonicalCurrency))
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
			return ExpenseDetailDTO{}, false, err
		}
	}

	if _, err := q.MarkImportDraftRowCommitted(ctx, sqlc.MarkImportDraftRowCommittedParams{
		CommittedAt:           sql.NullString{String: now, Valid: true},
		CommittedExpenseID:    sql.NullString{String: expID, Valid: true},
		CommittedRefundID:     sql.NullString{},
		CommittedSettlementID: sql.NullString{},
		ID:                    row.ID,
		DraftID:               draft.ID,
	}); err != nil {
		return ExpenseDetailDTO{}, false, err
	}

	detail, err := s.loadExpenseDetailTx(ctx, q, group.ID, expID, caller.ID)
	return detail, false, err
}

func (s *server) replaceImportExpenseRowTx(
	ctx context.Context,
	q *sqlc.Queries,
	draft sqlc.ImportDraft,
	row sqlc.ImportDraftRow,
	caller *sqlc.User,
	group sqlc.Group,
	rowTitle string,
	now string,
) (ExpenseDetailDTO, error) {
	if !row.ReplaceExpenseID.Valid || strings.TrimSpace(row.ReplaceExpenseID.String) == "" {
		return ExpenseDetailDTO{}, huma.Error409Conflict(fmt.Sprintf("expense row %q: replacement target expense is missing", rowTitle))
	}
	targetID := strings.TrimSpace(row.ReplaceExpenseID.String)
	existing, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
		ID:      targetID,
		GroupID: group.ID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ExpenseDetailDTO{}, huma.Error409Conflict(fmt.Sprintf("expense row %q: target expense was not found in group", rowTitle))
		}
		return ExpenseDetailDTO{}, err
	}
	if existing.DeletedAt.Valid {
		return ExpenseDetailDTO{}, huma.Error409Conflict(fmt.Sprintf("expense row %q: cannot replace deleted expense %q", rowTitle, expenseDisplayTitle(existing.Payee, existing.Description)))
	}

	expDate := row.RowDate
	amountMinor := row.AmountMinor
	paidBy := row.PaidByUserID

	fields := expenseEditFieldsBody{
		ExpenseDate:  &expDate,
		AmountMinor:  &amountMinor,
		PaidByUserID: &paidBy,
		// Preserve receipt_uri and icon unconditionally on import replace; existing metadata
		// is preserved unless the draft row adds or updates specific metadata keys below.
	}

	// Preserve existing payee/description when the imported row omits that field.
	if m := strings.TrimSpace(row.Payee); m != "" {
		fields.Payee = &m
	} else if strings.TrimSpace(existing.Payee) == "" {
		empty := ""
		fields.Payee = &empty
	}
	if d := strings.TrimSpace(row.Description); d != "" {
		fields.Description = &d
	} else if strings.TrimSpace(existing.Description) == "" {
		empty := ""
		fields.Description = &empty
	}

	// Preserve a curated existing category when the imported row only has fallback "Other".
	rowCat := strings.TrimSpace(row.Category)
	existingCat := strings.TrimSpace(existing.Category)
	if rowCat != "" && (rowCat != ledger.DefaultFallbackCategory || existingCat == "" || existingCat == ledger.DefaultFallbackCategory) {
		fields.Category = &rowCat
	}

	// Merge non-empty imported tags with existing tags so manual tags are never wiped.
	rowTags := parseStringSliceJSON(row.TagsJson)
	if len(rowTags) > 0 {
		merged := append(parseTagsJSON(existing.TagsJson), rowTags...)
		normMerged := ledger.NormalizeTags(merged)
		if len(normMerged) > 20 {
			normMerged = normMerged[:20]
		}
		fields.Tags = normMerged
	}

	// Merge non-empty imported metadata with existing metadata so untouched keys are never wiped.
	rowMeta := parseMetadataJSON(row.MetadataJson)
	if len(rowMeta) > 0 {
		mergedMeta := parseMetadataJSON(existing.MetadataJson)
		for k, v := range rowMeta {
			mergedMeta[k] = v
		}
		validatedMeta, vErr := validateMetadata(mergedMeta)
		if vErr != nil {
			return ExpenseDetailDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("expense row %q: %s", rowTitle, vErr.Error()))
		}
		fields.Metadata = validatedMeta
	}

	if row.SplitMode != "default" {
		mode := row.SplitMode
		cfg := parseImportSplitConfig(row.SplitConfigJson)
		fields.SplitMode = &mode
		switch mode {
		case "equal":
			fields.Participants = cfg.Participants
		case "exact":
			fields.ExactMinor = cfg.ExactMinor
		case "percent":
			fields.Percents = cfg.Percents
		case "shares":
			fields.Shares = cfg.Shares
		}
	} else if existing.SplitMode == string(ledger.SplitItemized) && existing.AmountMinor != row.AmountMinor {
		// Itemized items can only be kept when the total is unchanged; otherwise apply group default
		// (active item refunds remain strictly protected by applyExpenseUpdateTx with 409 Conflict).
		defMode := group.DefaultSplitMode
		var defCfg DefaultSplitConfigDTO
		_ = json.Unmarshal([]byte(group.DefaultSplitConfigJson), &defCfg)
		fields.SplitMode = &defMode
		switch defMode {
		case "equal":
			fields.Participants = defCfg.Participants
		case "percent":
			fields.Percents = defCfg.Percents
		case "shares":
			fields.Shares = defCfg.Shares
		}
	}

	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}
	rowFX, err := resolvedFXFromDraftRow(row, groupCurr)
	if err != nil {
		return ExpenseDetailDTO{}, err
	}
	res, err := s.applyExpenseUpdateTx(ctx, q, caller, group, existing, fields, " (via statement import)", &rowFX, false, nil, nil)
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			if statusErr.GetStatus() == http.StatusUnprocessableEntity {
				return ExpenseDetailDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("expense row %q: %s", rowTitle, statusErr.Error()))
			}
			if statusErr.GetStatus() == http.StatusConflict {
				return ExpenseDetailDTO{}, huma.Error409Conflict(fmt.Sprintf("expense row %q: %s", rowTitle, statusErr.Error()))
			}
		}
		return ExpenseDetailDTO{}, err
	}

	if _, err := q.MarkImportDraftRowCommitted(ctx, sqlc.MarkImportDraftRowCommittedParams{
		CommittedAt:           sql.NullString{String: now, Valid: true},
		CommittedExpenseID:    sql.NullString{String: res.Updated.ID, Valid: true},
		CommittedRefundID:     sql.NullString{},
		CommittedSettlementID: sql.NullString{},
		ID:                    row.ID,
		DraftID:               draft.ID,
	}); err != nil {
		return ExpenseDetailDTO{}, err
	}

	return res.Detail, nil
}

func (s *server) commitImportRefundRowTx(
	ctx context.Context,
	q *sqlc.Queries,
	draft sqlc.ImportDraft,
	row sqlc.ImportDraftRow,
	caller *sqlc.User,
	group sqlc.Group,
	members groupMembersData,
	latestCP *UserCheckpointDTO,
	now string,
	skipActivityLog bool,
) (RefundDTO, error) {
	rowTitle := expenseDisplayTitle(row.Payee, row.Description)
	if _, ok := members.Set[row.PaidByUserID]; !ok {
		return RefundDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("refund row %q paid_by_user_id must be a group member", rowTitle))
	}
	if !row.SuggestedParentExpenseID.Valid || strings.TrimSpace(row.SuggestedParentExpenseID.String) == "" {
		return RefundDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("refund row %q must be linked to a parent expense before committing", rowTitle))
	}
	parentID := strings.TrimSpace(row.SuggestedParentExpenseID.String)
	parent, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
		ID:      parentID,
		GroupID: group.ID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return RefundDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("parent expense for refund row %q was not found in group", rowTitle))
		}
		return RefundDTO{}, err
	}
	parentTitle := expenseDisplayTitle(parent.Payee, parent.Description)
	if parent.DeletedAt.Valid {
		return RefundDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("cannot commit refund row %q against deleted expense %q", rowTitle, parentTitle))
	}

	existingRefunds, err := q.ListExpenseRefunds(ctx, sqlc.ListExpenseRefundsParams{
		GroupID:   group.ID,
		ExpenseID: parent.ID,
	})
	if err != nil {
		return RefundDTO{}, err
	}
	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}
	if rowCurr := strings.TrimSpace(row.Currency); rowCurr != "" && rowCurr != groupCurr {
		return RefundDTO{}, huma.Error409Conflict(fmt.Sprintf("import draft row currency (%s) does not match group primary currency (%s)", rowCurr, groupCurr))
	}
	remaining := computeRemainingRefundableMinor(parent.AmountMinor, existingRefunds, "")
	if row.AmountMinor > remaining {
		return RefundDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf(
			"refund row %q (%s) exceeds remaining refundable balance (%s) on %q",
			rowTitle,
			ledger.FormatMinorCurrency(row.AmountMinor, groupCurr),
			ledger.FormatMinorCurrency(remaining, groupCurr),
			parentTitle,
		))
	}

	splitRows, err := q.ListExpenseSplits(ctx, parent.ID)
	if err != nil {
		return RefundDTO{}, err
	}
	parentOwed := make(map[string]int64, len(splitRows))
	for _, sp := range splitRows {
		parentOwed[sp.UserID] = sp.OwedMinor
	}

	splitRes, err := ledger.ComputeRefundSplits(ledger.RefundSplitInput{
		Mode:               ledger.RefundProportional,
		ParentAmountMinor:  parent.AmountMinor,
		ParentOwedByUser:   parentOwed,
		AmountMinor:        row.AmountMinor,
		MaxRefundableMinor: &remaining,
		AllowedMembers:     members.Set,
	})
	if err != nil {
		return RefundDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("refund row %q: %s", rowTitle, err.Error()))
	}

	createdAt, updatedAt, _ := importRowTimestamps(row, now)
	created, err := q.CreateRefund(ctx, sqlc.CreateRefundParams{
		ID:                db.NewID(),
		GroupID:           group.ID,
		ExpenseID:         parent.ID,
		Description:       rowTitle,
		RefundDate:        row.RowDate,
		AmountMinor:       splitRes.AmountMinor,
		Currency:          groupCurr,
		ReceivedByUserID:  row.PaidByUserID,
		Mode:              string(ledger.RefundProportional),
		RefundedItemsJson: "[]",
		SplitsJson:        marshalJSONString(splitRes.CreditedByUser, "{}"),
		Status:            string(ledger.RefundConfirmed),
		Note:              "",
		DeletedAt:         sql.NullString{},
		CreatedBy:         caller.ID,
		CreatedAt:         createdAt,
		UpdatedAt:         updatedAt,
	})
	if err != nil {
		return RefundDTO{}, err
	}

	if !skipActivityLog {
		summary := fmt.Sprintf("%s imported a %s refund on %s", caller.Name, ledger.FormatMinorCurrencyGrouped(created.AmountMinor, created.Currency), parentTitle)
		auditAfter := buildRefundAuditState(created, splitRes.CreditedByUser)
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    parent.ID,
			Action:      "refund_created",
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{String: marshalJSONString(auditAfter, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return RefundDTO{}, err
		}
	}

	if _, err := q.MarkImportDraftRowCommitted(ctx, sqlc.MarkImportDraftRowCommittedParams{
		CommittedAt:           sql.NullString{String: now, Valid: true},
		CommittedExpenseID:    sql.NullString{},
		CommittedRefundID:     sql.NullString{String: created.ID, Valid: true},
		CommittedSettlementID: sql.NullString{},
		ID:                    row.ID,
		DraftID:               draft.ID,
	}); err != nil {
		return RefundDTO{}, err
	}

	return refundToDTO(created, parentTitle, map[string]string{}, members.Names, caller.ID, latestCP, false), nil
}

func (s *server) handleDeleteImportDraft(ctx context.Context, in *importDraftPathInput) (*okOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		draft, txErr := loadOwnedImportDraftTx(ctx, q, in.DraftID, caller.ID)
		if txErr != nil {
			return txErr
		}
		rows, txErr := q.ListImportDraftRows(ctx, draft.ID)
		if txErr != nil {
			return txErr
		}
		stubIDs, txErr := loadDraftStubIDsFromRowsTx(ctx, q, rows)
		if txErr != nil {
			return txErr
		}
		// Intentionally allow owners who were removed from target_group_id to discard stale drafts.
		if txErr := q.DeleteImportDraft(ctx, draft.ID); txErr != nil {
			return txErr
		}
		if len(stubIDs) > 0 {
			return q.DeleteOrphanStubUsers(ctx, stubIDs)
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("delete import draft failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to discard import draft")
	}
	out := &okOutput{}
	out.Body.OK = true
	return out, nil
}

func loadOwnedImportDraftTx(ctx context.Context, q *sqlc.Queries, draftID, callerID string) (sqlc.ImportDraft, error) {
	draft, err := q.GetImportDraftByID(ctx, strings.TrimSpace(draftID))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return sqlc.ImportDraft{}, huma.Error404NotFound("import draft not found")
		}
		return sqlc.ImportDraft{}, err
	}
	// Strictly private to owner_user_id — even same-group partners receive 403 Forbidden.
	if draft.OwnerUserID != callerID {
		return sqlc.ImportDraft{}, huma.Error403Forbidden("import draft is private to its owner")
	}
	return draft, nil
}

func buildDuplicateExistingList(activeExps []sqlc.Expense, memberNames map[string]string) []ledger.DuplicateExisting {
	existing := make([]ledger.DuplicateExisting, 0, len(activeExps))
	for _, ex := range activeExps {
		existing = append(existing, ledger.DuplicateExisting{
			ExpenseID:         ex.ID,
			Payee:             ex.Payee,
			Description:       ex.Description,
			ExpenseDate:       ex.ExpenseDate,
			AmountMinor:       ex.AmountMinor,
			PaidByUserID:      ex.PaidByUserID,
			PaidByName:        memberNames[ex.PaidByUserID],
			ImportFingerprint: ex.ImportFingerprint.String,
		})
	}
	return existing
}

const duplicateReasonExistingSettlement = "existing_settlement"

func loadDraftStubIDsFromRowsTx(ctx context.Context, q *sqlc.Queries, rows []sqlc.ImportDraftRow) ([]string, error) {
	seen := make(map[string]bool)
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" {
			seen[id] = true
		}
	}
	for _, r := range rows {
		add(r.PaidByUserID)
		if r.SettlementToUserID.Valid {
			add(r.SettlementToUserID.String)
		}
		if r.SplitMode != "default" {
			cfg := parseImportSplitConfig(r.SplitConfigJson)
			for _, uid := range cfg.Participants {
				add(uid)
			}
			for uid := range cfg.ExactMinor {
				add(uid)
			}
			for uid := range cfg.Percents {
				add(uid)
			}
			for uid := range cfg.Shares {
				add(uid)
			}
		}
	}
	var stubIDs []string
	for id := range seen {
		u, err := q.GetUserByID(ctx, id)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return nil, err
		}
		if u.IsStub == 1 {
			stubIDs = append(stubIDs, u.ID)
		}
	}
	slices.Sort(stubIDs)
	return stubIDs, nil
}

func loadDraftAllowedMembersTx(ctx context.Context, q *sqlc.Queries, groupID, draftID string) (groupMembersData, error) {
	members, err := loadGroupMembersData(ctx, q, groupID)
	if err != nil {
		return groupMembersData{}, err
	}
	rows, err := q.ListImportDraftRows(ctx, draftID)
	if err != nil {
		return groupMembersData{}, err
	}
	stubIDs, err := loadDraftStubIDsFromRowsTx(ctx, q, rows)
	if err != nil {
		return groupMembersData{}, err
	}
	for _, stubID := range stubIDs {
		if _, exists := members.Set[stubID]; exists {
			continue
		}
		u, uErr := q.GetUserByID(ctx, stubID)
		if uErr != nil {
			if errors.Is(uErr, sql.ErrNoRows) {
				continue
			}
			return groupMembersData{}, uErr
		}
		members.IDs = append(members.IDs, u.ID)
		members.Set[u.ID] = struct{}{}
		members.Names[u.ID] = u.Name
		members.ByID[u.ID] = sqlc.ListGroupMembersRow{
			ID:          u.ID,
			Email:       u.Email,
			Name:        u.Name,
			AvatarUrl:   u.AvatarUrl,
			AvatarEmoji: u.AvatarEmoji,
			AvatarColor: u.AvatarColor,
			AvatarUri:   u.AvatarUri,
			VenmoHandle: u.VenmoHandle,
			IsStub:      u.IsStub,
			Role:        "member",
			JoinedAt:    u.CreatedAt,
		}
	}
	return members, nil
}

func loadDraftPendingStubsTx(ctx context.Context, q *sqlc.Queries, groupID, draftID string) ([]UserDTO, error) {
	rows, err := q.ListImportDraftRows(ctx, draftID)
	if err != nil {
		return nil, err
	}
	stubIDs, err := loadDraftStubIDsFromRowsTx(ctx, q, rows)
	if err != nil || len(stubIDs) == 0 {
		return nil, err
	}
	members, err := loadGroupMembersData(ctx, q, groupID)
	if err != nil {
		return nil, err
	}
	var out []UserDTO
	for _, id := range stubIDs {
		if _, inGroup := members.Set[id]; inGroup {
			continue
		}
		u, uErr := q.GetUserByID(ctx, id)
		if uErr != nil {
			if errors.Is(uErr, sql.ErrNoRows) {
				continue
			}
			return nil, uErr
		}
		if u.IsStub == 1 {
			out = append(out, userToDTO(u))
		}
	}
	return out, nil
}

// buildImportDraftDTO maps persisted draft rows to DTOs. When activeExps is nil
// (e.g. caller is no longer a group member), live duplicate/parent references are omitted.
func buildImportDraftDTO(draft sqlc.ImportDraft, rowModels []sqlc.ImportDraftRow, activeExps []sqlc.Expense) ImportDraftDTO {
	var expByID map[string]sqlc.Expense
	if activeExps != nil {
		expByID = make(map[string]sqlc.Expense, len(activeExps))
		for _, ex := range activeExps {
			expByID[ex.ID] = ex
		}
	}

	rows := make([]ImportDraftRowDTO, 0, len(rowModels))
	var uncommitted, committed, selected, duplicates int
	for _, rm := range rowModels {
		dupID := ""
		dupDesc := ""
		dupReason := ""
		dupLabel := ""
		if rm.IsSettlement == 1 && rm.DuplicateReason == duplicateReasonExistingSettlement {
			dupReason = rm.DuplicateReason
			dupLabel = "Matches existing settlement"
		} else if expByID != nil && rm.DuplicateOfExpenseID.Valid {
			if ex, ok := expByID[rm.DuplicateOfExpenseID.String]; ok {
				dupID = ex.ID
				dupDesc = expenseDisplayTitle(ex.Payee, ex.Description)
				dupReason = rm.DuplicateReason
				if dupReason == ledger.DuplicateReasonExactFingerprint {
					dupLabel = formatDuplicateReasonLabel(dupReason, 0)
				} else if dupReason != "" {
					if dayDiff, ok := isoDateDayDiff(rm.RowDate, ex.ExpenseDate); ok {
						dupLabel = formatDuplicateReasonLabel(dupReason, dayDiff)
					} else {
						dupLabel = "Possible duplicate"
					}
				}
			}
		}

		replaceID := ""
		replaceDesc := ""
		if expByID != nil && rm.ReplaceExpenseID.Valid {
			replaceID = rm.ReplaceExpenseID.String
			if ex, ok := expByID[replaceID]; ok {
				replaceDesc = expenseDisplayTitle(ex.Payee, ex.Description)
			}
		}

		parentID := ""
		parentDesc := ""
		if expByID != nil && rm.SuggestedParentExpenseID.Valid {
			if ex, ok := expByID[rm.SuggestedParentExpenseID.String]; ok {
				parentID = ex.ID
				parentDesc = expenseDisplayTitle(ex.Payee, ex.Description)
			}
		}

		if rm.CommittedAt.Valid {
			committed++
		} else {
			uncommitted++
			if rm.Selected == 1 {
				selected++
			}
			if dupID != "" || dupReason == duplicateReasonExistingSettlement {
				duplicates++
			}
		}

		tags := parseStringSliceJSON(rm.TagsJson)
		if tags == nil {
			tags = []string{}
		}
		rowCat := strings.TrimSpace(rm.Category)
		if rowCat == "" {
			rowCat = ledger.DefaultFallbackCategory
		}

		origAmt, origCurr, fxRate, fxRateDate, fxSource := fxFieldsFromSQL(
			rm.OriginalAmountMinor, rm.OriginalCurrency, rm.FxRate, rm.FxRateDate, rm.FxSource,
		)
		rowCurr := strings.TrimSpace(rm.Currency)
		if rowCurr == "" {
			rowCurr = ledger.DefaultCurrency
		}

		rows = append(rows, ImportDraftRowDTO{
			ID:                       rm.ID,
			DraftID:                  rm.DraftID,
			RowIndex:                 int(rm.RowIndex),
			RowDate:                  rm.RowDate,
			Payee:                    rm.Payee,
			Description:              rm.Description,
			AmountMinor:              rm.AmountMinor,
			Currency:                 rowCurr,
			OriginalAmountMinor:      origAmt,
			OriginalCurrency:         origCurr,
			FXRate:                   fxRate,
			FXRateDate:               fxRateDate,
			FXSource:                 fxSource,
			IsRefund:                 rm.IsRefund == 1,
			IsSettlement:             rm.IsSettlement == 1,
			SettlementToUserID:       rm.SettlementToUserID.String,
			SettlementMethod:         rm.SettlementMethod,
			Note:                     rm.Note,
			Category:                 rowCat,
			Tags:                     tags,
			Metadata:                 parseMetadataJSON(rm.MetadataJson),
			PaidByUserID:             rm.PaidByUserID,
			SplitMode:                rm.SplitMode,
			SplitConfig:              parseImportSplitConfig(rm.SplitConfigJson),
			Fingerprint:              rm.Fingerprint,
			DuplicateOfExpenseID:     dupID,
			DuplicateOfDescription:   dupDesc,
			DuplicateReason:          dupReason,
			DuplicateReasonLabel:     dupLabel,
			ReplaceExisting:          rm.ReplaceExisting == 1,
			ReplaceExpenseID:         replaceID,
			ReplaceExpenseDesc:       replaceDesc,
			SuggestedParentExpenseID: parentID,
			SuggestedParentDesc:      parentDesc,
			Selected:                 rm.Selected == 1,
			CommittedAt:              rm.CommittedAt.String,
			CommittedExpenseID:       rm.CommittedExpenseID.String,
			CommittedRefundID:        rm.CommittedRefundID.String,
			CommittedSettlementID:    rm.CommittedSettlementID.String,
		})
	}

	warnings := parseStringSliceJSON(draft.WarningsJson)
	if warnings == nil {
		warnings = []string{}
	}

	return ImportDraftDTO{
		ID:              draft.ID,
		OwnerUserID:     draft.OwnerUserID,
		TargetGroupID:   draft.TargetGroupID,
		Source:          draft.Source,
		ParserMode:      draft.ParserMode,
		FilenameHint:    draft.FilenameHint,
		Warnings:        warnings,
		TotalRows:       len(rows),
		UncommittedRows: uncommitted,
		CommittedRows:   committed,
		SelectedRows:    selected,
		DuplicateRows:   duplicates,
		CreatedAt:       draft.CreatedAt,
		UpdatedAt:       draft.UpdatedAt,
		Rows:            rows,
	}
}

func parseImportSplitConfig(raw string) ImportSplitConfig {
	var cfg ImportSplitConfig
	if strings.TrimSpace(raw) == "" {
		return cfg
	}
	_ = json.Unmarshal([]byte(raw), &cfg)
	if len(cfg.ExactMinor) == 0 {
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

func sanitizeFilenameHint(raw string) string {
	normalized := strings.ReplaceAll(strings.TrimSpace(raw), `\`, `/`)
	base := path.Base(normalized)
	if base == "." || base == "/" || base == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(base))
	for _, r := range strings.ToValidUTF8(base, "") {
		if r < 0x20 || r == 0x7f || isBidiControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	clean := strings.TrimSpace(b.String())
	if clean == "" || clean == "." {
		return ""
	}
	if len(clean) <= maxImportFilenameBytes {
		return clean
	}
	cut := maxImportFilenameBytes
	for cut > 0 && !utf8.RuneStart(clean[cut]) {
		cut--
	}
	return strings.TrimSpace(clean[:cut])
}

func isBidiControl(r rune) bool {
	return (r >= 0x202a && r <= 0x202e) ||
		(r >= 0x2066 && r <= 0x2069) ||
		r == 0x200e || r == 0x200f || r == 0x061c
}

func isLikelyCSVBytes(data []byte) bool {
	if bytes.IndexByte(data, 0) >= 0 {
		return false
	}
	ct := http.DetectContentType(data)
	switch {
	case strings.HasPrefix(ct, "image/"),
		strings.HasPrefix(ct, "audio/"),
		strings.HasPrefix(ct, "video/"),
		strings.HasPrefix(ct, "font/"),
		ct == "application/zip",
		ct == "application/x-gzip",
		ct == "application/gzip",
		ct == "application/pdf",
		ct == "application/wasm":
		return false
	}
	return true
}

func writeProblemErrorWithCode(w http.ResponseWriter, status int, code, detail string, extra map[string]any) {
	payload := map[string]any{
		"title":  http.StatusText(status),
		"status": status,
		"code":   code,
		"detail": detail,
	}
	for k, v := range extra {
		payload[k] = v
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func formatImportCommitPushBody(actorName string, expenseCount, replacedCount, refundCount, settlementCount int) string {
	if replacedCount == 0 {
		var parts []string
		if expenseCount == 1 {
			parts = append(parts, "1 expense")
		} else if expenseCount > 1 {
			parts = append(parts, fmt.Sprintf("%d expenses", expenseCount))
		}
		if refundCount == 1 {
			parts = append(parts, "1 refund")
		} else if refundCount > 1 {
			parts = append(parts, fmt.Sprintf("%d refunds", refundCount))
		}
		if settlementCount == 1 {
			parts = append(parts, "1 settlement")
		} else if settlementCount > 1 {
			parts = append(parts, fmt.Sprintf("%d settlements", settlementCount))
		}
		if len(parts) == 0 {
			return ""
		}
		if settlementCount == 0 {
			return fmt.Sprintf("%s imported %s from statement", actorName, strings.Join(parts, " and "))
		}
		return fmt.Sprintf("%s imported %s from statement", actorName, strings.Join(parts, ", "))
	}
	if expenseCount == 0 && refundCount == 0 && settlementCount == 0 {
		noun := "expense"
		if replacedCount > 1 {
			noun = "expenses"
		}
		return fmt.Sprintf("%s updated %d %s from statement", actorName, replacedCount, noun)
	}
	var parts []string
	if expenseCount == 1 {
		parts = append(parts, "1 new expense")
	} else if expenseCount > 1 {
		parts = append(parts, fmt.Sprintf("%d new expenses", expenseCount))
	}
	if replacedCount == 1 {
		parts = append(parts, "1 updated expense")
	} else if replacedCount > 1 {
		parts = append(parts, fmt.Sprintf("%d updated expenses", replacedCount))
	}
	if refundCount == 1 {
		parts = append(parts, "1 refund")
	} else if refundCount > 1 {
		parts = append(parts, fmt.Sprintf("%d refunds", refundCount))
	}
	if settlementCount == 1 {
		parts = append(parts, "1 settlement")
	} else if settlementCount > 1 {
		parts = append(parts, fmt.Sprintf("%d settlements", settlementCount))
	}
	return fmt.Sprintf("%s imported %s from statement", actorName, strings.Join(parts, ", "))
}

const maxImportBatchPreviewItems = 50

type importBatchItemDTO struct {
	EntityType  string `json:"entity_type"`
	ID          string `json:"id"`
	ExpenseID   string `json:"expense_id,omitempty"`
	Action      string `json:"action,omitempty"`
	Title       string `json:"title"`
	Date        string `json:"date"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
}

type importBatchAuditState struct {
	DraftID          string               `json:"draft_id"`
	Source           string               `json:"source"`
	FilenameHint     string               `json:"filename_hint,omitempty"`
	ExpenseCount     int                  `json:"expense_count"`
	ReplacedCount    int                  `json:"replaced_count"`
	RefundCount      int                  `json:"refund_count"`
	SettlementCount  int                  `json:"settlement_count"`
	TotalItems       int                  `json:"total_items"`
	TotalAmountMinor int64                `json:"total_amount_minor"`
	Currency         string               `json:"currency"`
	DateMin          string               `json:"date_min,omitempty"`
	DateMax          string               `json:"date_max,omitempty"`
	Items            []importBatchItemDTO `json:"items"`
	ItemsTruncated   bool                 `json:"items_truncated,omitempty"`
}

func buildImportBatchAuditState(
	draft sqlc.ImportDraft,
	groupCurrency string,
	committedExpenses []ExpenseDetailDTO,
	replacedExpenses []ExpenseDetailDTO,
	committedRefunds []RefundDTO,
	committedSettlements []SettlementDTO,
) importBatchAuditState {
	total := len(committedExpenses) + len(replacedExpenses) + len(committedRefunds) + len(committedSettlements)
	allItems := make([]importBatchItemDTO, 0, total)
	var dateMin, dateMax string
	trackDate := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" {
			return
		}
		if dateMin == "" || d < dateMin {
			dateMin = d
		}
		if dateMax == "" || d > dateMax {
			dateMax = d
		}
	}

	var expenseTotal, refundTotal, settlementTotal int64
	for _, exp := range committedExpenses {
		trackDate(exp.ExpenseDate)
		expenseTotal += exp.AmountMinor
		curr := strings.TrimSpace(exp.Currency)
		if curr == "" {
			curr = groupCurrency
		}
		allItems = append(allItems, importBatchItemDTO{
			EntityType:  "expense",
			ID:          exp.ID,
			Title:       expenseDisplayTitle(exp.Payee, exp.Description),
			Date:        exp.ExpenseDate,
			AmountMinor: exp.AmountMinor,
			Currency:    curr,
		})
	}
	for _, exp := range replacedExpenses {
		trackDate(exp.ExpenseDate)
		expenseTotal += exp.AmountMinor
		curr := strings.TrimSpace(exp.Currency)
		if curr == "" {
			curr = groupCurrency
		}
		allItems = append(allItems, importBatchItemDTO{
			EntityType:  "expense",
			ID:          exp.ID,
			Action:      "replaced",
			Title:       expenseDisplayTitle(exp.Payee, exp.Description),
			Date:        exp.ExpenseDate,
			AmountMinor: exp.AmountMinor,
			Currency:    curr,
		})
	}
	for _, ref := range committedRefunds {
		trackDate(ref.RefundDate)
		refundTotal += ref.AmountMinor
		curr := strings.TrimSpace(ref.Currency)
		if curr == "" {
			curr = groupCurrency
		}
		title := strings.TrimSpace(ref.Description)
		if title == "" {
			if ref.ExpenseDescription != "" {
				title = "Refund: " + ref.ExpenseDescription
			} else {
				title = "Refund"
			}
		}
		allItems = append(allItems, importBatchItemDTO{
			EntityType:  "refund",
			ID:          ref.ID,
			ExpenseID:   ref.ExpenseID,
			Title:       title,
			Date:        ref.RefundDate,
			AmountMinor: ref.AmountMinor,
			Currency:    curr,
		})
	}
	for _, st := range committedSettlements {
		trackDate(st.SettledDate)
		settlementTotal += st.AmountMinor
		curr := strings.TrimSpace(st.Currency)
		if curr == "" {
			curr = groupCurrency
		}
		allItems = append(allItems, importBatchItemDTO{
			EntityType:  "settlement",
			ID:          st.ID,
			Title:       fmt.Sprintf("%s paid %s (%s)", st.FromName, st.ToName, st.Method),
			Date:        st.SettledDate,
			AmountMinor: st.AmountMinor,
			Currency:    curr,
		})
	}

	// Sort newest-first so the bounded preview surfaces the most recent imported items.
	slices.SortFunc(allItems, func(a, b importBatchItemDTO) int {
		if a.Date != b.Date {
			return strings.Compare(b.Date, a.Date)
		}
		if a.Title != b.Title {
			return strings.Compare(a.Title, b.Title)
		}
		return strings.Compare(a.ID, b.ID)
	})

	truncated := len(allItems) > maxImportBatchPreviewItems
	preview := allItems
	if truncated {
		preview = allItems[:maxImportBatchPreviewItems]
	}

	totalAmount := expenseTotal
	if len(committedExpenses)+len(replacedExpenses) == 0 {
		if len(committedRefunds) > 0 {
			totalAmount = refundTotal
		} else {
			totalAmount = settlementTotal
		}
	}

	return importBatchAuditState{
		DraftID:          draft.ID,
		Source:           draft.Source,
		FilenameHint:     draft.FilenameHint,
		ExpenseCount:     len(committedExpenses),
		ReplacedCount:    len(replacedExpenses),
		RefundCount:      len(committedRefunds),
		SettlementCount:  len(committedSettlements),
		TotalItems:       total,
		TotalAmountMinor: totalAmount,
		Currency:         groupCurrency,
		DateMin:          dateMin,
		DateMax:          dateMax,
		Items:            preview,
		ItemsTruncated:   truncated,
	}
}

func formatImportBatchSummary(actorName string, st importBatchAuditState) string {
	actor := strings.TrimSpace(actorName)
	if actor == "" {
		actor = "Member"
	}
	sourceLabel := formatImportSourceLabel(st.Source)
	dateRange := formatImportDateRange(st.DateMin, st.DateMax)
	suffix := " from " + sourceLabel
	if dateRange != "" {
		suffix += " (" + dateRange + ")"
	}

	if st.ReplacedCount > 0 && st.ExpenseCount == 0 && st.RefundCount == 0 && st.SettlementCount == 0 {
		noun := "expenses"
		if st.ReplacedCount == 1 {
			noun = "expense"
		}
		return fmt.Sprintf("%s updated %s %s%s", actor, formatIntWithCommas(st.ReplacedCount), noun, suffix)
	}

	var parts []string
	if st.ExpenseCount > 0 {
		noun := "expenses"
		if st.ExpenseCount == 1 {
			noun = "expense"
		}
		if st.ReplacedCount > 0 {
			noun = "new " + noun
		}
		parts = append(parts, fmt.Sprintf("%s %s", formatIntWithCommas(st.ExpenseCount), noun))
	}
	if st.ReplacedCount > 0 {
		noun := "updated expenses"
		if st.ReplacedCount == 1 {
			noun = "updated expense"
		}
		parts = append(parts, fmt.Sprintf("%s %s", formatIntWithCommas(st.ReplacedCount), noun))
	}
	if st.SettlementCount > 0 {
		noun := "settlements"
		if st.SettlementCount == 1 {
			noun = "settlement"
		}
		parts = append(parts, fmt.Sprintf("%s %s", formatIntWithCommas(st.SettlementCount), noun))
	}
	if st.RefundCount > 0 {
		noun := "refunds"
		if st.RefundCount == 1 {
			noun = "refund"
		}
		parts = append(parts, fmt.Sprintf("%s %s", formatIntWithCommas(st.RefundCount), noun))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("%s imported items%s", actor, suffix)
	}
	return fmt.Sprintf("%s imported %s%s", actor, joinHumanParts(parts), suffix)
}

func formatImportSourceLabel(source string) string {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "splitwise":
		return "Splitwise JSON"
	case "usaa":
		return "USAA"
	case "citi":
		return "Citi"
	case "usbank":
		return "U.S. Bank"
	case "bilt":
		return "Bilt"
	case "pdf":
		return "PDF statement"
	case "generic", "":
		return "statement"
	default:
		return source
	}
}

func formatImportDateRange(dateMin, dateMax string) string {
	tMin, errMin := time.Parse("2006-01-02", strings.TrimSpace(dateMin))
	tMax, errMax := time.Parse("2006-01-02", strings.TrimSpace(dateMax))
	if errMin != nil && errMax != nil {
		return ""
	}
	if errMin != nil {
		return tMax.Format("Jan 2006")
	}
	if errMax != nil {
		return tMin.Format("Jan 2006")
	}
	minLabel := tMin.Format("Jan 2006")
	maxLabel := tMax.Format("Jan 2006")
	if minLabel == maxLabel {
		return minLabel
	}
	return minLabel + " – " + maxLabel
}

func formatIntWithCommas(n int) string {
	neg := n < 0
	s := strconv.Itoa(n)
	if neg {
		s = s[1:]
	}
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + (len(s)-1)/3 + 1)
	if neg {
		b.WriteByte('-')
	}
	lead := len(s) % 3
	if lead == 0 {
		lead = 3
	}
	b.WriteString(s[:lead])
	for i := lead; i < len(s); i += 3 {
		b.WriteByte(',')
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

func joinHumanParts(parts []string) string {
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	case 2:
		return parts[0] + " and " + parts[1]
	default:
		return strings.Join(parts[:len(parts)-1], ", ") + ", and " + parts[len(parts)-1]
	}
}

const (
	defaultImportBatchItemsLimit = 50
	maxImportBatchItemsLimit     = 200
)

// ImportBatchItemPageDTO represents one committed row from an import batch joined with live status.
type ImportBatchItemPageDTO struct {
	EntityType  string `json:"entity_type"`
	ID          string `json:"id"`
	ExpenseID   string `json:"expense_id,omitempty"`
	Action      string `json:"action,omitempty"`
	Title       string `json:"title"`
	Date        string `json:"date"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	Status      string `json:"status" enum:"live,deleted,missing"`
	Deleted     bool   `json:"deleted"`
}

type listImportBatchItemsInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	DraftID string `path:"draftId" doc:"Import batch draft identifier"`
	Limit   int    `query:"limit" doc:"Max items per page (default 50, min 1, max 200)"`
	Offset  int    `query:"offset" doc:"Zero-based offset (default 0)"`
}

type listImportBatchItemsOutput struct {
	Body struct {
		Items      []ImportBatchItemPageDTO `json:"items"`
		TotalCount int                      `json:"total_count"`
		Offset     int                      `json:"offset"`
		Limit      int                      `json:"limit"`
		HasMore    bool                     `json:"has_more"`
	}
}

func (s *server) handleListImportBatchItems(ctx context.Context, in *listImportBatchItemsInput) (*listImportBatchItemsOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	limit := in.Limit
	if limit == 0 {
		limit = defaultImportBatchItemsLimit
	} else if limit < 0 || limit > maxImportBatchItemsLimit {
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("limit must be between 1 and %d", maxImportBatchItemsLimit))
	}
	offset := in.Offset
	if offset < 0 {
		return nil, huma.Error422UnprocessableEntity("offset must be non-negative")
	}

	var (
		items      []ImportBatchItemPageDTO
		totalCount int
	)
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		_, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		draft, err := q.GetImportDraftByID(ctx, in.DraftID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("import batch not found")
			}
			return err
		}
		if draft.TargetGroupID != group.ID {
			return huma.Error404NotFound("import batch not found")
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		groupCurr := strings.TrimSpace(group.Currency)
		if groupCurr == "" {
			groupCurr = ledger.DefaultCurrency
		}

		count, err := q.CountCommittedImportBatchItems(ctx, draft.ID)
		if err != nil {
			return err
		}
		totalCount = int(count)

		rows, err := q.ListCommittedImportBatchItems(ctx, sqlc.ListCommittedImportBatchItemsParams{
			GroupID:    group.ID,
			DraftID:    draft.ID,
			LimitRows:  int64(limit),
			OffsetRows: int64(offset),
		})
		if err != nil {
			return err
		}

		items = make([]ImportBatchItemPageDTO, 0, len(rows))
		for _, r := range rows {
			curr := firstNonEmpty(r.Currency, groupCurr)
			dto := ImportBatchItemPageDTO{
				Title:       expenseDisplayTitle(r.Payee, r.Description),
				Date:        r.RowDate,
				AmountMinor: r.AmountMinor,
				Currency:    curr,
				Status:      "missing",
			}

			switch {
			case r.IsSettlement == 1 || r.CommittedSettlementID.Valid:
				dto.EntityType = "settlement"
				fromID := r.PaidByUserID
				toID := ""
				if r.SettlementToUserID.Valid {
					toID = r.SettlementToUserID.String
				}
				method := strings.TrimSpace(r.SettlementMethod)
				if r.LiveSettlementID.Valid {
					dto.ID = r.LiveSettlementID.String
					dto.Status = "live"
					if r.LiveSettlementFromUserID.Valid {
						fromID = r.LiveSettlementFromUserID.String
					}
					if r.LiveSettlementToUserID.Valid {
						toID = r.LiveSettlementToUserID.String
					}
					if r.LiveSettlementMethod.Valid && strings.TrimSpace(r.LiveSettlementMethod.String) != "" {
						method = strings.TrimSpace(r.LiveSettlementMethod.String)
					}
					if r.LiveSettlementDate.Valid && r.LiveSettlementDate.String != "" {
						dto.Date = r.LiveSettlementDate.String
					}
					if r.LiveSettlementAmountMinor.Valid {
						dto.AmountMinor = r.LiveSettlementAmountMinor.Int64
					}
					if r.LiveSettlementCurrency.Valid && strings.TrimSpace(r.LiveSettlementCurrency.String) != "" {
						dto.Currency = strings.TrimSpace(r.LiveSettlementCurrency.String)
					}
				} else if r.CommittedSettlementID.Valid {
					dto.ID = r.CommittedSettlementID.String
				}
				fromName := memberDisplayName(members.Names, fromID)
				toName := memberDisplayName(members.Names, toID)
				if method == "" {
					method = "bank"
				}
				dto.Title = fmt.Sprintf("%s paid %s (%s)", fromName, toName, method)

			case r.IsRefund == 1 || r.CommittedRefundID.Valid:
				dto.EntityType = "refund"
				refTitle := strings.TrimSpace(r.Description)
				if refTitle == "" {
					refTitle = "Refund"
				}
				dto.Title = refTitle
				if r.LiveRefundID.Valid {
					dto.ID = r.LiveRefundID.String
					if r.LiveRefundExpenseID.Valid {
						dto.ExpenseID = r.LiveRefundExpenseID.String
					}
					if r.LiveRefundDescription.Valid && strings.TrimSpace(r.LiveRefundDescription.String) != "" {
						dto.Title = strings.TrimSpace(r.LiveRefundDescription.String)
					}
					if r.LiveRefundDate.Valid && r.LiveRefundDate.String != "" {
						dto.Date = r.LiveRefundDate.String
					}
					if r.LiveRefundAmountMinor.Valid {
						dto.AmountMinor = r.LiveRefundAmountMinor.Int64
					}
					if r.LiveRefundCurrency.Valid && strings.TrimSpace(r.LiveRefundCurrency.String) != "" {
						dto.Currency = strings.TrimSpace(r.LiveRefundCurrency.String)
					}
					if r.LiveRefundDeletedAt.Valid {
						dto.Status = "deleted"
						dto.Deleted = true
					} else {
						dto.Status = "live"
					}
				} else if r.CommittedRefundID.Valid {
					dto.ID = r.CommittedRefundID.String
				}

			default:
				dto.EntityType = "expense"
				if r.ReplaceExisting == 1 {
					dto.Action = "replaced"
				}
				if r.LiveExpenseID.Valid {
					dto.ID = r.LiveExpenseID.String
					dto.ExpenseID = r.LiveExpenseID.String
					payee := r.Payee
					desc := r.Description
					if r.LiveExpensePayee.Valid {
						payee = r.LiveExpensePayee.String
					}
					if r.LiveExpenseDescription.Valid {
						desc = r.LiveExpenseDescription.String
					}
					dto.Title = expenseDisplayTitle(payee, desc)
					if r.LiveExpenseDate.Valid && r.LiveExpenseDate.String != "" {
						dto.Date = r.LiveExpenseDate.String
					}
					if r.LiveExpenseAmountMinor.Valid {
						dto.AmountMinor = r.LiveExpenseAmountMinor.Int64
					}
					if r.LiveExpenseCurrency.Valid && strings.TrimSpace(r.LiveExpenseCurrency.String) != "" {
						dto.Currency = strings.TrimSpace(r.LiveExpenseCurrency.String)
					}
					if r.LiveExpenseDeletedAt.Valid {
						dto.Status = "deleted"
						dto.Deleted = true
					} else {
						dto.Status = "live"
					}
				} else if r.CommittedExpenseID.Valid {
					dto.ID = r.CommittedExpenseID.String
					dto.ExpenseID = r.CommittedExpenseID.String
				}
			}

			items = append(items, dto)
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("list import batch items failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load import batch items")
	}

	out := &listImportBatchItemsOutput{}
	out.Body.Items = items
	out.Body.TotalCount = totalCount
	out.Body.Offset = offset
	out.Body.Limit = limit
	out.Body.HasMore = offset+len(items) < totalCount
	return out, nil
}
