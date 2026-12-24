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
	"net/url"
	"path"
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
	ExactCents   map[string]int64   `json:"exact_cents,omitempty"`
	Percents     map[string]float64 `json:"percents,omitempty"`
	Shares       map[string]float64 `json:"shares,omitempty"`
}

func (c ImportSplitConfig) isEmpty() bool {
	return len(c.Participants) == 0 && len(c.ExactCents) == 0 && len(c.Percents) == 0 && len(c.Shares) == 0
}

func pruneImportSplitConfig(mode string, cfg ImportSplitConfig) ImportSplitConfig {
	switch mode {
	case "equal":
		return ImportSplitConfig{Participants: cfg.Participants}
	case "exact":
		return ImportSplitConfig{ExactCents: cfg.ExactCents}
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
	AmountCents              int64             `json:"amount_cents"`
	IsRefund                 bool              `json:"is_refund"`
	Category                 string            `json:"category"`
	Tags                     []string          `json:"tags"`
	PaidByUserID             string            `json:"paid_by_user_id"`
	SplitMode                string            `json:"split_mode" enum:"default,equal,exact,percent,shares"`
	SplitConfig              ImportSplitConfig `json:"split_config"`
	Fingerprint              string            `json:"fingerprint"`
	DuplicateOfExpenseID     string            `json:"duplicate_of_expense_id,omitempty"`
	DuplicateOfDescription   string            `json:"duplicate_of_description,omitempty"`
	DuplicateReason          string            `json:"duplicate_reason,omitempty"`
	DuplicateReasonLabel     string            `json:"duplicate_reason_label,omitempty"`
	SuggestedParentExpenseID string            `json:"suggested_parent_expense_id,omitempty"`
	SuggestedParentDesc      string            `json:"suggested_parent_description,omitempty"`
	Selected                 bool              `json:"selected"`
	CommittedAt              string            `json:"committed_at,omitempty"`
	CommittedExpenseID       string            `json:"committed_expense_id,omitempty"`
	CommittedRefundID        string            `json:"committed_refund_id,omitempty"`
}

// ImportDraftSummaryDTO summarizes a caller-owned import draft for list views.
type ImportDraftSummaryDTO struct {
	ID              string   `json:"id"`
	OwnerUserID     string   `json:"owner_user_id"`
	TargetGroupID   string   `json:"target_group_id"`
	Source          string   `json:"source" enum:"usaa,citi,usbank,bilt,splitwise,generic,pdf"`
	ParserMode      string   `json:"parser_mode" enum:"local_csv,local_pdf,gemini_pdf,mock_pdf"`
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
	ParserMode      string              `json:"parser_mode" enum:"local_csv,local_pdf,gemini_pdf,mock_pdf"`
	FilenameHint    string              `json:"filename_hint"`
	Warnings        []string            `json:"warnings"`
	TotalRows       int                 `json:"total_rows"`
	UncommittedRows int                 `json:"uncommitted_rows"`
	CommittedRows   int                 `json:"committed_rows"`
	SelectedRows    int                 `json:"selected_rows"`
	DuplicateRows   int                 `json:"duplicate_rows"`
	CreatedAt       string              `json:"created_at"`
	UpdatedAt       string              `json:"updated_at"`
	Rows            []ImportDraftRowDTO `json:"rows"`
}

// CommitImportDraftResponse is returned after atomically committing selected draft rows.
type CommitImportDraftResponse struct {
	Draft                ImportDraftDTO     `json:"draft"`
	CommittedExpenses    []ExpenseDetailDTO `json:"committed_expenses"`
	CommittedRefunds     []RefundDTO        `json:"committed_refunds"`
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
		AmountCents              *int64             `json:"amount_cents,omitempty" minimum:"1" doc:"Positive amount in cents"`
		IsRefund                 *bool              `json:"is_refund,omitempty" doc:"Whether row represents a merchant refund/credit"`
		Category                 *string            `json:"category,omitempty" maxLength:"40" doc:"Exclusive category for this row"`
		Tags                     []string           `json:"tags,omitempty" maxItems:"20" doc:"Normalized category tags"`
		PaidByUserID             *string            `json:"paid_by_user_id,omitempty" maxLength:"128" doc:"Group member user ID paying (or receiving refund)"`
		SplitMode                *string            `json:"split_mode,omitempty" enum:"default,equal,exact,percent,shares" doc:"Split mode override or 'default' to inherit group default"`
		SplitConfig              *ImportSplitConfig `json:"split_config,omitempty" doc:"Per-row split configuration when split_mode is not 'default'"`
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
	// Multipart upload registered directly on Chi (matching receipts.go) for streaming
	// MaxBytesReader enforcement and strict in-memory zero-retention processing.
	r.Post("/api/groups/{groupId}/imports/parse", s.handleParseStatementImport)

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
		allowGemini  bool
	)
	// Always wipe raw statement bytes from memory before returning (zero-retention guarantee).
	defer func() {
		clear(data)
	}()

	// Loop through all parts so "allow_gemini_pdf" is read regardless of multipart field order.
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
		extractor := s.deps.StatementPDF
		if extractor == nil {
			extractor = statement.NewGeminiPDFExtractor("", "")
		}
		parsed, err = statement.ParsePDF(r.Context(), statement.PDFParseRequest{
			Data:        data,
			Filename:    filenameHint,
			AllowGemini: allowGemini,
			Extractor:   extractor,
		})
		if err != nil {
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
			if errors.Is(err, context.DeadlineExceeded) {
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
			fp := ledger.ExpenseFingerprint(row.Date, row.AmountCents, row.Description)

			histTags, _ := ledger.SuggestTags(row.Description, merchantHistory)
			mergedTags := make([]string, 0, len(histTags)+len(row.SuggestedTags))
			mergedTags = append(mergedTags, histTags...)
			mergedTags = append(mergedTags, row.SuggestedTags...)
			normTags := ledger.NormalizeTags(mergedTags)
			if len(normTags) > statement.MaxSuggestedTagsPerRow {
				normTags = normTags[:statement.MaxSuggestedTagsPerRow]
			}
			if normTags == nil {
				normTags = []string{}
			}

			rowCategory := ""
			if hint := strings.TrimSpace(row.CategoryHint); hint != "" {
				if resolved, err := ledger.ResolveCategory(hint, groupCats); err == nil {
					rowCategory = resolved
				} else if hintCat, _ := ledger.SuggestCategory(hint, []string{hint}, nil, groupCats); hintCat != ledger.DefaultFallbackCategory {
					rowCategory = hintCat
				}
			}
			if rowCategory == "" {
				rowCategory, _ = ledger.SuggestCategory(row.Description, normTags, categoryHistory, groupCats)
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
					AmountCents: row.AmountCents,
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
					AmountCents: row.AmountCents,
					Fingerprint: fp,
				}, existing)
				if len(matches) > 0 {
					dupExpID = sql.NullString{String: matches[0].ExpenseID, Valid: true}
					dupReason = matches[0].Reason
					selectedInt = 0
				}
			}

			rm, txErr := q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
				ID:                       db.NewID(),
				DraftID:                  draft.ID,
				RowIndex:                 int64(i),
				RowDate:                  row.Date,
				Description:              row.Description,
				AmountCents:              row.AmountCents,
				IsRefund:                 isRefundInt,
				Category:                 rowCategory,
				TagsJson:                 marshalJSONString(normTags, "[]"),
				PaidByUserID:             caller.ID,
				SplitMode:                "default",
				SplitConfigJson:          "{}",
				Fingerprint:              fp,
				DuplicateOfExpenseID:     dupExpID,
				DuplicateReason:          dupReason,
				SuggestedParentExpenseID: suggestedParent,
				Selected:                 selectedInt,
				CommittedAt:              sql.NullString{},
				CommittedExpenseID:       sql.NullString{},
				CommittedRefundID:        sql.NullString{},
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
		var activeExps []sqlc.Expense
		if isMember {
			activeExps, txErr = q.ListGroupActiveExpenses(ctx, draft.TargetGroupID)
			if txErr != nil {
				return txErr
			}
		}
		dto = buildImportDraftDTO(draft, rows, activeExps)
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

		members, txErr := loadGroupMembersData(ctx, q, draft.TargetGroupID)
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

		amountCents := row.AmountCents
		if in.Body.AmountCents != nil {
			if *in.Body.AmountCents <= 0 || *in.Body.AmountCents > ledger.MaxLedgerAmountCents {
				return huma.Error422UnprocessableEntity("amount_cents must be positive and within ledger bounds")
			}
			amountCents = *in.Body.AmountCents
		}

		wasRefund := row.IsRefund == 1
		isRefund := wasRefund
		if in.Body.IsRefund != nil {
			isRefund = *in.Body.IsRefund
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

		paidBy := row.PaidByUserID
		if in.Body.PaidByUserID != nil {
			paidBy = strings.TrimSpace(*in.Body.PaidByUserID)
			if _, ok := members.Set[paidBy]; !ok {
				return huma.Error422UnprocessableEntity("paid_by_user_id must be a member of the target group")
			}
		}

		splitMode := row.SplitMode
		splitCfg := parseImportSplitConfig(row.SplitConfigJson)
		if in.Body.SplitMode != nil {
			splitMode = strings.TrimSpace(*in.Body.SplitMode)
			switch splitMode {
			case "default", "equal", "exact", "percent", "shares":
			default:
				return huma.Error422UnprocessableEntity("invalid split_mode")
			}
			if splitMode == "default" {
				if in.Body.SplitConfig != nil && !in.Body.SplitConfig.isEmpty() {
					return huma.Error422UnprocessableEntity("split_config must be empty when split_mode is 'default'")
				}
				splitCfg = ImportSplitConfig{}
			}
		}
		if in.Body.SplitConfig != nil {
			if splitMode == "default" && !in.Body.SplitConfig.isEmpty() {
				return huma.Error422UnprocessableEntity("split_config must be empty when split_mode is 'default'")
			}
			splitCfg = pruneImportSplitConfig(splitMode, *in.Body.SplitConfig)
		} else if splitMode != "default" {
			splitCfg = pruneImportSplitConfig(splitMode, splitCfg)
		}

		if splitMode != "default" && (in.Body.SplitMode != nil || in.Body.SplitConfig != nil || in.Body.AmountCents != nil) {
			if _, vErr := ledger.ComputeSplits(ledger.SplitInput{
				Mode:           ledger.SplitMode(splitMode),
				AmountCents:    amountCents,
				Participants:   splitCfg.Participants,
				ExactCents:     splitCfg.ExactCents,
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

		fp := row.Fingerprint
		dupExpID := row.DuplicateOfExpenseID
		dupReason := row.DuplicateReason
		matchInputsChanged := in.Body.RowDate != nil || in.Body.Payee != nil || in.Body.Description != nil || in.Body.AmountCents != nil || in.Body.IsRefund != nil
		if matchInputsChanged {
			fp = ledger.ExpenseFingerprint(rowDate, amountCents, expenseMatchKey(payee, desc))
			existing := buildDuplicateExistingList(activeExps, members.Names)
			if isRefund {
				dupExpID = sql.NullString{}
				dupReason = ""
				if !wasRefund && in.Body.SuggestedParentExpenseID == nil && !suggestedParent.Valid {
					if match := ledger.SuggestRefundParent(ledger.RefundCandidate{
						Payee:       payee,
						Description: desc,
						RefundDate:  rowDate,
						AmountCents: amountCents,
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
					AmountCents: amountCents,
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

		if _, txErr := q.UpdateImportDraftRow(ctx, sqlc.UpdateImportDraftRowParams{
			RowDate:                  rowDate,
			Payee:                    payee,
			Description:              desc,
			AmountCents:              amountCents,
			IsRefund:                 isRefundInt,
			Category:                 category,
			TagsJson:                 marshalJSONString(tags, "[]"),
			PaidByUserID:             paidBy,
			SplitMode:                splitMode,
			SplitConfigJson:          marshalJSONString(splitCfg, "{}"),
			Fingerprint:              fp,
			DuplicateOfExpenseID:     dupExpID,
			DuplicateReason:          dupReason,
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
		dto = buildImportDraftDTO(draft, rows, activeExps)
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
		dto = buildImportDraftDTO(draft, rows, activeExps)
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

		activeExps, txErr := q.ListGroupActiveExpenses(ctx, group.ID)
		if txErr != nil {
			return txErr
		}
		merchantHistory := buildMerchantHistory(activeExps)

		latestCP, txErr := s.loadLatestCheckpointDTO(ctx, q, group.ID, txCaller.ID)
		if txErr != nil {
			return txErr
		}

		now := db.NowRFC3339()
		committedExpenses := make([]ExpenseDetailDTO, 0)
		committedRefunds := make([]RefundDTO, 0)

		for _, row := range selected {
			if row.IsRefund == 1 {
				refDTO, txErr := s.commitImportRefundRowTx(ctx, q, draft, row, txCaller, group, members, latestCP, now)
				if txErr != nil {
					return txErr
				}
				committedRefunds = append(committedRefunds, refDTO)
			} else {
				expDTO, txErr := s.commitImportExpenseRowTx(ctx, q, draft, row, txCaller, group, members, merchantHistory, now)
				if txErr != nil {
					return txErr
				}
				committedExpenses = append(committedExpenses, expDTO)
			}
		}

		if txErr := q.TouchImportDraftUpdatedAt(ctx, sqlc.TouchImportDraftUpdatedAtParams{
			UpdatedAt: now,
			ID:        draft.ID,
		}); txErr != nil {
			return txErr
		}
		draft.UpdatedAt = now

		updatedRows, txErr := q.ListImportDraftRows(ctx, draft.ID)
		if txErr != nil {
			return txErr
		}
		updatedDraftDTO := buildImportDraftDTO(draft, updatedRows, activeExps)
		remaining, txErr := q.CountUncommittedImportDraftRows(ctx, draft.ID)
		if txErr != nil {
			return txErr
		}

		pushBody = formatImportCommitPushBody(txCaller.Name, len(committedExpenses), len(committedRefunds))
		resp = CommitImportDraftResponse{
			Draft:                updatedDraftDTO,
			CommittedExpenses:    committedExpenses,
			CommittedRefunds:     committedRefunds,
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

	// Send exactly one summary partner push notification after the write transaction commits.
	if pushBody != "" {
		s.notifyGroup(ctx, groupID, caller.ID, push.Message{
			Title: groupName,
			Body:  pushBody,
			URL:   "/?group=" + url.QueryEscape(groupID),
			Tag:   "import-" + in.DraftID,
		})
	}

	return &commitImportDraftOutput{Body: resp}, nil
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
) (ExpenseDetailDTO, error) {
	rowTitle := expenseDisplayTitle(row.Payee, row.Description)
	if _, ok := members.Set[row.PaidByUserID]; !ok {
		return ExpenseDetailDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("expense row %q paid_by_user_id must be a group member", rowTitle))
	}
	splitModeArg := row.SplitMode
	if splitModeArg == "default" {
		splitModeArg = ""
	}
	cfg := parseImportSplitConfig(row.SplitConfigJson)
	mode, splitRes, _, err := computeSplitsForCreate(
		group, members,
		row.AmountCents, splitModeArg,
		cfg.Participants, cfg.ExactCents, cfg.Percents, cfg.Shares,
		nil, 0, 0,
	)
	if err != nil {
		return ExpenseDetailDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("expense row %q: %s", rowTitle, err.Error()))
	}

	normTags := parseStringSliceJSON(row.TagsJson)
	if normTags == nil {
		normTags = []string{}
	}
	groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
	rowCategory := strings.TrimSpace(row.Category)
	if rowCategory == "" {
		rowCategory = ledger.DefaultFallbackCategory
	} else if resolved, err := ledger.ResolveCategory(rowCategory, groupCats); err == nil {
		rowCategory = resolved
	}
	matchKey := expenseMatchKey(row.Payee, row.Description)
	_, icon := ledger.SuggestTags(matchKey, merchantHistory)
	if icon == "" || icon == "🧾" {
		icon = ledger.DefaultCategoryIcon(rowCategory)
	}

	// Preserve row.Fingerprint when non-empty; store NULL when normalized merchant is empty.
	fp := strings.TrimSpace(row.Fingerprint)
	if fp == "" {
		fp = ledger.ExpenseFingerprint(row.RowDate, splitRes.TotalCents, matchKey)
	}
	var fpNull sql.NullString
	if fp != "" {
		fpNull = sql.NullString{String: fp, Valid: true}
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
		MetadataJson:      "{}",
		ExpenseDate:       row.RowDate,
		AmountCents:       splitRes.TotalCents,
		Currency:          ledger.DefaultCurrency,
		PaidByUserID:      row.PaidByUserID,
		SplitMode:         mode,
		TaxCents:          0,
		TipCents:          0,
		ReceiptUri:        sql.NullString{},
		ImportFingerprint: fpNull,
		DeletedAt:         sql.NullString{},
		CreatedBy:         caller.ID,
		CreatedAt:         now,
		UpdatedAt:         now,
	}); err != nil {
		return ExpenseDetailDTO{}, err
	}

	for _, sh := range splitRes.Shares {
		if err := q.InsertExpenseSplit(ctx, sqlc.InsertExpenseSplitParams{
			ID:         db.NewID(),
			ExpenseID:  expID,
			UserID:     sh.UserID,
			OwedCents:  sh.OwedCents,
			ShareValue: sh.ShareValue,
		}); err != nil {
			return ExpenseDetailDTO{}, err
		}
	}

	auditAfter := expenseAuditState{
		Payee:        row.Payee,
		Description:  row.Description,
		ExpenseDate:  row.RowDate,
		AmountCents:  splitRes.TotalCents,
		PaidByUserID: row.PaidByUserID,
		SplitMode:    mode,
		Splits:       splitRes.OwedByUser,
		Category:     rowCategory,
		Tags:         normTags,
	}
	summary := fmt.Sprintf("%s imported %s (%s)", caller.Name, expenseDisplayTitle(row.Payee, row.Description), ledger.FormatCents(splitRes.TotalCents))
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
		return ExpenseDetailDTO{}, err
	}

	if _, err := q.MarkImportDraftRowCommitted(ctx, sqlc.MarkImportDraftRowCommittedParams{
		CommittedAt:        sql.NullString{String: now, Valid: true},
		CommittedExpenseID: sql.NullString{String: expID, Valid: true},
		CommittedRefundID:  sql.NullString{},
		ID:                 row.ID,
		DraftID:            draft.ID,
	}); err != nil {
		return ExpenseDetailDTO{}, err
	}

	return s.loadExpenseDetailTx(ctx, q, group.ID, expID, caller.ID)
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
	var refundedTotal int64
	for _, er := range existingRefunds {
		if er.DeletedAt.Valid {
			continue
		}
		refundedTotal += er.AmountCents
	}
	remaining := parent.AmountCents - refundedTotal
	if remaining < 0 {
		remaining = 0
	}
	if row.AmountCents > remaining {
		return RefundDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf(
			"refund row %q (%s) exceeds remaining refundable balance (%s) on %q",
			rowTitle,
			ledger.FormatCents(row.AmountCents),
			ledger.FormatCents(remaining),
			parentTitle,
		))
	}

	splitRows, err := q.ListExpenseSplits(ctx, parent.ID)
	if err != nil {
		return RefundDTO{}, err
	}
	parentOwed := make(map[string]int64, len(splitRows))
	for _, sp := range splitRows {
		parentOwed[sp.UserID] = sp.OwedCents
	}

	splitRes, err := ledger.ComputeRefundSplits(ledger.RefundSplitInput{
		Mode:              ledger.RefundProportional,
		ParentAmountCents: parent.AmountCents,
		ParentOwedByUser:  parentOwed,
		AmountCents:       row.AmountCents,
		AllowedMembers:    members.Set,
	})
	if err != nil {
		return RefundDTO{}, huma.Error422UnprocessableEntity(fmt.Sprintf("refund row %q: %s", rowTitle, err.Error()))
	}

	created, err := q.CreateRefund(ctx, sqlc.CreateRefundParams{
		ID:                db.NewID(),
		GroupID:           group.ID,
		ExpenseID:         parent.ID,
		Description:       rowTitle,
		RefundDate:        row.RowDate,
		AmountCents:       splitRes.AmountCents,
		Currency:          ledger.DefaultCurrency,
		ReceivedByUserID:  row.PaidByUserID,
		Mode:              string(ledger.RefundProportional),
		RefundedItemsJson: "[]",
		SplitsJson:        marshalJSONString(splitRes.CreditedByUser, "{}"),
		Status:            string(ledger.RefundConfirmed),
		Note:              "",
		DeletedAt:         sql.NullString{},
		CreatedBy:         caller.ID,
		CreatedAt:         now,
		UpdatedAt:         now,
	})
	if err != nil {
		return RefundDTO{}, err
	}

	summary := fmt.Sprintf("%s imported a %s refund on %s", caller.Name, ledger.FormatCents(created.AmountCents), parentTitle)
	auditAfter := buildRefundAuditState(created, splitRes.CreditedByUser)
	if _, err := q.CreateActivityLog(ctx, sqlc.CreateActivityLogParams{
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

	if _, err := q.MarkImportDraftRowCommitted(ctx, sqlc.MarkImportDraftRowCommittedParams{
		CommittedAt:        sql.NullString{String: now, Valid: true},
		CommittedExpenseID: sql.NullString{},
		CommittedRefundID:  sql.NullString{String: created.ID, Valid: true},
		ID:                 row.ID,
		DraftID:            draft.ID,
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
		// Intentionally allow owners who were removed from target_group_id to discard stale drafts.
		return q.DeleteImportDraft(ctx, draft.ID)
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
			AmountCents:       ex.AmountCents,
			PaidByUserID:      ex.PaidByUserID,
			PaidByName:        memberNames[ex.PaidByUserID],
			ImportFingerprint: ex.ImportFingerprint.String,
		})
	}
	return existing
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
		if expByID != nil && rm.DuplicateOfExpenseID.Valid {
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
			if dupID != "" {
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

		rows = append(rows, ImportDraftRowDTO{
			ID:                       rm.ID,
			DraftID:                  rm.DraftID,
			RowIndex:                 int(rm.RowIndex),
			RowDate:                  rm.RowDate,
			Payee:                    rm.Payee,
			Description:              rm.Description,
			AmountCents:              rm.AmountCents,
			IsRefund:                 rm.IsRefund == 1,
			Category:                 rowCat,
			Tags:                     tags,
			PaidByUserID:             rm.PaidByUserID,
			SplitMode:                rm.SplitMode,
			SplitConfig:              parseImportSplitConfig(rm.SplitConfigJson),
			Fingerprint:              rm.Fingerprint,
			DuplicateOfExpenseID:     dupID,
			DuplicateOfDescription:   dupDesc,
			DuplicateReason:          dupReason,
			DuplicateReasonLabel:     dupLabel,
			SuggestedParentExpenseID: parentID,
			SuggestedParentDesc:      parentDesc,
			Selected:                 rm.Selected == 1,
			CommittedAt:              rm.CommittedAt.String,
			CommittedExpenseID:       rm.CommittedExpenseID.String,
			CommittedRefundID:        rm.CommittedRefundID.String,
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

func formatImportCommitPushBody(actorName string, expenseCount, refundCount int) string {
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
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf("%s imported %s from statement", actorName, strings.Join(parts, " and "))
}
