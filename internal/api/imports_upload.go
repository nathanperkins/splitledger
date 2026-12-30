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
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/statement"
)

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
