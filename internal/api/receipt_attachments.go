package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/receipt"
	"github.com/nathanperkins/splitledger/internal/storage"
)

// ScanRefundReceiptResponse is returned by POST /api/groups/{groupId}/expenses/{expenseId}/refunds/scan.
type ScanRefundReceiptResponse struct {
	AttachmentID         string                      `json:"attachment_id"`
	ReceiptURI           string                      `json:"receipt_uri"`
	PreviewURL           string                      `json:"preview_url"`
	ContentType          string                      `json:"content_type"`
	SizeBytes            int64                       `json:"size_bytes"`
	Attachments          []ReceiptAttachmentDTO      `json:"attachments"`
	RefundDate           string                      `json:"refund_date"`
	AmountMinor          int64                       `json:"amount_minor"`
	SuggestedDescription string                      `json:"suggested_description"`
	Note                 string                      `json:"note"`
	IsFullRefund         bool                        `json:"is_full_refund"`
	SuggestedMode        string                      `json:"suggested_mode"`
	MatchedItems         []receipt.MatchedRefundItem `json:"matched_items"`
	ParserMode           string                      `json:"parser_mode"`
	Warnings             []string                    `json:"warnings"`
}

func attachmentRowToDTO(attID, uri, contentType string, sizeBytes int64) (ReceiptAttachmentDTO, bool) {
	id := strings.TrimSpace(attID)
	if id == "" {
		if parsedID, err := storage.ParseLocalURI(uri); err == nil {
			id = parsedID
		}
	}
	if id == "" {
		return ReceiptAttachmentDTO{}, false
	}
	ct := strings.TrimSpace(contentType)
	if ct == "" {
		ct = storage.ContentTypeForExt(id)
	}
	return ReceiptAttachmentDTO{
		AttachmentID: id,
		ReceiptURI:   uri,
		PreviewURL:   "/api/attachments/" + id,
		ContentType:  ct,
		SizeBytes:    sizeBytes,
	}, true
}

func fallbackSingleAttachmentSlice(receiptURI string) []ReceiptAttachmentDTO {
	trimmed := strings.TrimSpace(receiptURI)
	if trimmed == "" {
		return []ReceiptAttachmentDTO{}
	}
	if attID, err := storage.ParseLocalURI(trimmed); err == nil {
		return []ReceiptAttachmentDTO{{
			AttachmentID: attID,
			ReceiptURI:   trimmed,
			PreviewURL:   "/api/attachments/" + attID,
			ContentType:  storage.ContentTypeForExt(attID),
		}}
	}
	return []ReceiptAttachmentDTO{}
}

func loadExpenseReceiptAttachments(ctx context.Context, q *sqlc.Queries, expenseID, receiptURI string) ([]ReceiptAttachmentDTO, error) {
	attRows, err := q.ListExpenseAttachments(ctx, expenseID)
	if err != nil {
		return nil, err
	}
	out := make([]ReceiptAttachmentDTO, 0, len(attRows))
	for _, row := range attRows {
		if dto, ok := attachmentRowToDTO(row.AttachmentID, row.AttachmentUri, row.ContentType, row.SizeBytes); ok {
			out = append(out, dto)
		}
	}
	if len(out) == 0 && receiptURI != "" {
		return fallbackSingleAttachmentSlice(receiptURI), nil
	}
	return out, nil
}

func loadRefundReceiptAttachments(ctx context.Context, q *sqlc.Queries, refundID, receiptURI string) ([]ReceiptAttachmentDTO, error) {
	attRows, err := q.ListRefundAttachments(ctx, refundID)
	if err != nil {
		return nil, err
	}
	out := make([]ReceiptAttachmentDTO, 0, len(attRows))
	for _, row := range attRows {
		if dto, ok := attachmentRowToDTO(row.AttachmentID, row.AttachmentUri, row.ContentType, row.SizeBytes); ok {
			out = append(out, dto)
		}
	}
	if len(out) == 0 && receiptURI != "" {
		return fallbackSingleAttachmentSlice(receiptURI), nil
	}
	return out, nil
}

func loadRefundReceiptAttachmentsByRefundID(ctx context.Context, q *sqlc.Queries, groupID, expenseID string) (map[string][]ReceiptAttachmentDTO, error) {
	out := make(map[string][]ReceiptAttachmentDTO)
	if expenseID != "" {
		rows, err := q.ListExpenseRefundAttachments(ctx, sqlc.ListExpenseRefundAttachmentsParams{
			GroupID:   groupID,
			ExpenseID: expenseID,
		})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if dto, ok := attachmentRowToDTO(row.AttachmentID, row.AttachmentUri, row.ContentType, row.SizeBytes); ok {
				out[row.RefundID] = append(out[row.RefundID], dto)
			}
		}
		return out, nil
	}
	rows, err := q.ListGroupRefundAttachments(ctx, groupID)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if dto, ok := attachmentRowToDTO(row.AttachmentID, row.AttachmentUri, row.ContentType, row.SizeBytes); ok {
			out[row.RefundID] = append(out[row.RefundID], dto)
		}
	}
	return out, nil
}

func withRefundAttachments(dto RefundDTO, byRefund map[string][]ReceiptAttachmentDTO) RefundDTO {
	if atts := byRefund[dto.ID]; len(atts) > 0 {
		dto.ReceiptAttachments = atts
		return dto
	}
	dto.ReceiptAttachments = fallbackSingleAttachmentSlice(dto.ReceiptURI)
	return dto
}

func verifyReceiptURIForEntityTx(ctx context.Context, q *sqlc.Queries, groupID, rawURI, currentExpenseID, currentRefundID string) error {
	if _, err := storage.ParseLocalURI(rawURI); err != nil {
		return huma.Error422UnprocessableEntity(err.Error())
	}
	att, err := q.GetAttachmentByURI(ctx, rawURI)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return huma.Error422UnprocessableEntity("receipt_uri attachment not found")
		}
		return err
	}
	if att.GroupID != groupID {
		return huma.Error403Forbidden("receipt_uri belongs to another group")
	}
	if expRow, err := q.GetExpenseByReceiptURI(ctx, sql.NullString{String: rawURI, Valid: true}); err == nil {
		if currentExpenseID == "" || expRow.ID != currentExpenseID {
			return huma.Error409Conflict("receipt_uri is already attached to another expense")
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if eaRow, err := q.GetExpenseByAttachmentURI(ctx, rawURI); err == nil {
		if currentExpenseID == "" || eaRow.ID != currentExpenseID {
			return huma.Error409Conflict("receipt_uri is already attached to another expense")
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if refRow, err := q.GetRefundByReceiptURI(ctx, sql.NullString{String: rawURI, Valid: true}); err == nil {
		if currentRefundID == "" || refRow.ID != currentRefundID {
			return huma.Error409Conflict("receipt_uri is already attached to another refund")
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if raRow, err := q.GetRefundByAttachmentURI(ctx, rawURI); err == nil {
		if currentRefundID == "" || raRow.ID != currentRefundID {
			return huma.Error409Conflict("receipt_uri is already attached to another refund")
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}

// resolveReceiptURIs normalizes and deduplicates receipt URIs (max 10) preserving order.
// When hasList is true (even empty), listURIs takes precedence; otherwise legacyURI is used.
func resolveReceiptURIs(legacyURI string, listURIs []string, hasList bool, entityLabel string) ([]string, error) {
	var raw []string
	if hasList {
		raw = listURIs
	} else if trimmed := strings.TrimSpace(legacyURI); trimmed != "" {
		raw = []string{trimmed}
	}
	if len(raw) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		u := strings.TrimSpace(r)
		if u == "" {
			continue
		}
		if _, dup := seen[u]; dup {
			continue
		}
		if len(out) >= maxReceiptPages {
			return nil, huma.Error422UnprocessableEntity("maximum 10 receipt attachments per " + entityLabel)
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out, nil
}

func syncRefundAttachmentsTx(ctx context.Context, q *sqlc.Queries, refundID string, uris []string, now string) error {
	if err := q.DeleteRefundAttachmentsByRefund(ctx, refundID); err != nil {
		return err
	}
	for i, u := range uris {
		if err := q.InsertRefundAttachment(ctx, sqlc.InsertRefundAttachmentParams{
			RefundID:      refundID,
			AttachmentUri: u,
			Position:      int64(i),
			CreatedAt:     now,
		}); err != nil {
			if isSQLiteUniqueConstraintError(err) {
				return huma.Error409Conflict("receipt_uri is already attached to another refund")
			}
			return err
		}
	}
	return nil
}

func parseReceiptMultipartUpload(w http.ResponseWriter, r *http.Request) ([]uploadedReceiptFile, int64, bool, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxReceiptTotalBytes+maxMultipartOverhead)
	mr, err := r.MultipartReader()
	if err != nil {
		writeProblemError(w, http.StatusBadRequest, "expected multipart/form-data upload with a \"file\" field")
		return nil, 0, false, false
	}

	var (
		uploaded        []uploadedReceiptFile
		totalBytes      int64
		allowGemini     = true
		seenAllowGemini bool
	)
	for {
		part, partErr := mr.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}
		if partErr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(partErr, &maxErr) {
				writeProblemError(w, http.StatusRequestEntityTooLarge, "receipt upload exceeds 14 MiB total limit")
				return nil, 0, false, false
			}
			writeProblemError(w, http.StatusBadRequest, "malformed multipart upload")
			return nil, 0, false, false
		}

		switch part.FormName() {
		case "file", "files":
			if len(uploaded) >= maxReceiptPages {
				_, _ = io.Copy(io.Discard, part)
				_ = part.Close()
				writeProblemError(w, http.StatusUnprocessableEntity, "maximum 10 files per receipt scan")
				return nil, 0, false, false
			}
			var filenameHint string
			if rawName := part.FileName(); rawName != "" {
				filenameHint = filepath.Base(rawName)
			}
			buf, readErr := io.ReadAll(io.LimitReader(part, maxReceiptUploadBytes+1))
			_ = part.Close()
			if readErr != nil {
				var maxErr *http.MaxBytesError
				if errors.As(readErr, &maxErr) {
					writeProblemError(w, http.StatusRequestEntityTooLarge, "receipt upload exceeds 14 MiB total limit")
					return nil, 0, false, false
				}
				log.Printf("read uploaded receipt failed: %v", truncateForLog(readErr.Error()))
				writeProblemError(w, http.StatusBadRequest, "failed to read uploaded file")
				return nil, 0, false, false
			}
			if len(buf) == 0 {
				writeProblemError(w, http.StatusUnprocessableEntity, "uploaded file is empty")
				return nil, 0, false, false
			}
			if len(buf) > maxReceiptUploadBytes {
				writeProblemError(w, http.StatusRequestEntityTooLarge, "receipt file exceeds 10 MiB limit")
				return nil, 0, false, false
			}
			totalBytes += int64(len(buf))
			if totalBytes > maxReceiptTotalBytes {
				writeProblemError(w, http.StatusRequestEntityTooLarge, "receipt upload exceeds 14 MiB total limit")
				return nil, 0, false, false
			}
			uploaded = append(uploaded, uploadedReceiptFile{data: buf, filenameHint: filenameHint})

		case "allow_gemini":
			if seenAllowGemini {
				_, _ = io.Copy(io.Discard, part)
				_ = part.Close()
				writeProblemError(w, http.StatusUnprocessableEntity, "duplicate allow_gemini field")
				return nil, 0, false, false
			}
			seenAllowGemini = true
			valBytes, readErr := io.ReadAll(io.LimitReader(part, maxImportFormFieldBytes+1))
			_ = part.Close()
			if readErr != nil {
				var maxErr *http.MaxBytesError
				if errors.As(readErr, &maxErr) {
					writeProblemError(w, http.StatusRequestEntityTooLarge, "receipt upload exceeds 14 MiB total limit")
					return nil, 0, false, false
				}
				writeProblemError(w, http.StatusBadRequest, "invalid allow_gemini field")
				return nil, 0, false, false
			}
			if len(valBytes) > maxImportFormFieldBytes {
				writeProblemError(w, http.StatusBadRequest, "invalid allow_gemini field")
				return nil, 0, false, false
			}
			if rawVal := strings.TrimSpace(string(valBytes)); rawVal != "" {
				parsed, parseErr := strconv.ParseBool(rawVal)
				if parseErr != nil {
					writeProblemError(w, http.StatusUnprocessableEntity, "allow_gemini must be a boolean")
					return nil, 0, false, false
				}
				allowGemini = parsed
			}

		default:
			_, _ = io.Copy(io.Discard, part)
			_ = part.Close()
		}
	}

	if len(uploaded) == 0 {
		writeProblemError(w, http.StatusBadRequest, "missing multipart file field \"file\"")
		return nil, 0, false, false
	}
	return uploaded, totalBytes, allowGemini, true
}

func (s *server) storeUploadedReceiptAttachments(
	ctx context.Context,
	user *sqlc.User,
	groupID string,
	uploaded []uploadedReceiptFile,
) ([]ReceiptAttachmentDTO, int, string) {
	attachments := make([]ReceiptAttachmentDTO, 0, len(uploaded))
	rollbackAttachments := func() {
		for _, att := range attachments {
			if err := s.deps.Queries.DeleteAttachmentByURI(context.Background(), att.ReceiptURI); err != nil {
				log.Printf("cleanup attachment row %q failed: %s", att.ReceiptURI, truncateForLog(err.Error()))
			}
			if delErr := s.deps.Storage.Delete(context.Background(), att.ReceiptURI); delErr != nil {
				log.Printf("cleanup orphan receipt %q failed: %s", att.ReceiptURI, truncateForLog(delErr.Error()))
			}
		}
	}

	nowStr := db.NowRFC3339()
	for _, f := range uploaded {
		attachmentID := db.NewID() + f.ext
		uri, err := s.deps.Storage.Put(ctx, attachmentID, f.data)
		if err != nil {
			rollbackAttachments()
			log.Printf("store receipt attachment failed: %s", truncateForLog(err.Error()))
			return nil, http.StatusInternalServerError, "failed to store receipt file"
		}
		if _, err := s.deps.Queries.CreateAttachment(ctx, sqlc.CreateAttachmentParams{
			ID:          attachmentID,
			GroupID:     groupID,
			Uri:         uri,
			ContentType: f.sniffedType,
			SizeBytes:   int64(len(f.data)),
			UploadedBy:  user.ID,
			CreatedAt:   nowStr,
		}); err != nil {
			if delErr := s.deps.Queries.DeleteAttachmentByURI(context.Background(), uri); delErr != nil {
				log.Printf("cleanup attachment row %q failed after DB error: %s", uri, truncateForLog(delErr.Error()))
			}
			if delErr := s.deps.Storage.Delete(context.Background(), uri); delErr != nil {
				log.Printf("cleanup orphan receipt %q failed after DB error: %s", uri, truncateForLog(delErr.Error()))
			}
			rollbackAttachments()
			log.Printf("insert attachment metadata failed: %s", truncateForLog(err.Error()))
			return nil, http.StatusInternalServerError, "failed to save receipt attachment metadata"
		}
		attachments = append(attachments, ReceiptAttachmentDTO{
			AttachmentID: attachmentID,
			ReceiptURI:   uri,
			PreviewURL:   "/api/attachments/" + attachmentID,
			ContentType:  f.sniffedType,
			SizeBytes:    int64(len(f.data)),
		})
	}
	return attachments, 0, ""
}

func (s *server) handleScanRefundReceipt(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		writeProblemError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if s.deps.Queries == nil || s.deps.Storage == nil {
		writeProblemError(w, http.StatusServiceUnavailable, "receipt storage unavailable")
		return
	}

	groupID := strings.TrimSpace(chi.URLParam(r, "groupId"))
	expenseID := strings.TrimSpace(chi.URLParam(r, "expenseId"))
	_, group, err := s.requireGroupMember(r.Context(), groupID)
	if err != nil {
		writeExportStatusError(w, err, "failed to authorize refund receipt upload")
		return
	}

	if allowed, retrySec := s.receiptLimiter.allow(user.ID); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		writeProblemError(w, http.StatusTooManyRequests, "rate limit exceeded: please wait before scanning more receipts")
		return
	}

	if s.receiptSem != nil {
		select {
		case s.receiptSem <- struct{}{}:
			defer func() { <-s.receiptSem }()
		default:
			w.Header().Set("Retry-After", "1")
			writeProblemError(w, http.StatusServiceUnavailable, "receipt scanner is busy; please retry shortly")
			return
		}
	}

	uploaded, totalBytes, allowGemini, ok := parseReceiptMultipartUpload(w, r)
	if !ok {
		return
	}

	pages := make([]receipt.Page, len(uploaded))
	for i := range uploaded {
		sniffedType, ext, fileStatus, fileErrMsg := validateReceiptFile(uploaded[i].data, uploaded[i].filenameHint)
		if fileStatus != 0 {
			writeProblemError(w, fileStatus, fileErrMsg)
			return
		}
		uploaded[i].sniffedType = sniffedType
		uploaded[i].ext = ext
		pages[i] = receipt.Page{
			Data:        uploaded[i].data,
			ContentType: sniffedType,
			Filename:    uploaded[i].filenameHint,
		}
	}

	var extractReq receipt.RefundExtractRequest
	err = s.runReadTx(r.Context(), func(ctx context.Context, q *sqlc.Queries) error {
		parent, pErr := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      expenseID,
			GroupID: group.ID,
		})
		if pErr != nil {
			if errors.Is(pErr, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return pErr
		}
		if parent.DeletedAt.Valid {
			return huma.Error409Conflict("cannot refund a deleted expense")
		}
		itemRows, iErr := q.ListExpenseItems(ctx, parent.ID)
		if iErr != nil {
			return iErr
		}
		existingRefunds, rErr := q.ListExpenseRefunds(ctx, sqlc.ListExpenseRefundsParams{
			GroupID:   group.ID,
			ExpenseID: parent.ID,
		})
		if rErr != nil {
			return rErr
		}
		hasActive := false
		for _, rf := range existingRefunds {
			if !rf.DeletedAt.Valid {
				hasActive = true
				break
			}
		}
		priorQty := computePriorRefundedQuantities(existingRefunds, "", itemRows)
		candidates := make([]receipt.RefundCandidateItem, 0, len(itemRows))
		for _, it := range itemRows {
			mode := ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode)))
			if mode != ledger.ItemAllocationAssigned || it.AmountMinor <= 0 {
				continue
			}
			rem := max(int(it.Quantity)-priorQty[it.ID], 0)
			candidates = append(candidates, receipt.RefundCandidateItem{
				ExpenseItemID:     it.ID,
				Name:              it.Name,
				AmountMinor:       it.AmountMinor,
				Quantity:          int(it.Quantity),
				RemainingQuantity: rem,
			})
		}
		curr := strings.TrimSpace(parent.Currency)
		if curr == "" {
			curr = strings.TrimSpace(group.Currency)
		}
		if curr == "" {
			curr = ledger.DefaultCurrency
		}
		extractReq = receipt.RefundExtractRequest{
			Pages:                    pages,
			ParentPayee:              parent.Payee,
			ParentDescription:        parent.Description,
			Currency:                 curr,
			ParentAmountMinor:        parent.AmountMinor,
			RemainingRefundableMinor: computeRemainingRefundableMinor(parent.AmountMinor, existingRefunds, ""),
			HasActiveRefunds:         hasActive,
			CandidateItems:           candidates,
		}
		return nil
	})
	if err != nil {
		writeExportStatusError(w, err, "failed to load parent expense for refund receipt scan")
		return
	}

	extracted := receipt.RefundExtractionResult{
		MatchedItems: []receipt.MatchedRefundItem{},
		ParserMode:   receipt.ModeAttachOnly,
		Warnings:     []string{},
	}
	if allowGemini {
		if status, msg := s.checkAttachmentStorageCap(totalBytes); status != 0 {
			writeProblemError(w, status, msg)
			return
		}
		if allowed, reason, retrySec := s.uploadQuota.check(user.ID, totalBytes); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			writeProblemError(w, http.StatusTooManyRequests, uploadQuotaMessage(reason))
			return
		}
		if r.Context().Err() != nil {
			writeProblemError(w, http.StatusRequestTimeout, "refund receipt scanning was canceled")
			return
		}

		var extractor receipt.RefundExtractor
		if re, ok := s.deps.Receipts.(receipt.RefundExtractor); ok {
			extractor = re
		} else {
			extractor = receipt.NewScanner("", "")
		}
		mode := receipt.ModeMock
		if ma, ok := extractor.(modeAwareReceiptExtractor); ok && strings.TrimSpace(ma.Mode()) != "" {
			mode = ma.Mode()
		}
		if allowed, reason, _ := s.geminiQuota.allow(user.ID, "refund_receipt_scan", mode); !allowed {
			msg := geminiQuotaMessage(reason)
			if len(msg) > 0 {
				msg = strings.ToUpper(msg[:1]) + msg[1:]
			}
			extracted.Warnings = []string{msg + " — your refund receipt was saved and attached. Enter the details manually below."}
		} else {
			res, extractErr := extractor.ExtractRefund(r.Context(), extractReq)
			if extractErr != nil {
				if errors.Is(extractErr, context.Canceled) || r.Context().Err() != nil {
					writeProblemError(w, http.StatusRequestTimeout, "refund receipt scanning was canceled")
					return
				}
				warningMsg := "Automatic refund receipt parsing failed — your receipt was saved and attached. Enter the details manually below."
				if isGeminiCreditsExhaustedError(extractErr) {
					warningMsg = "Automatic refund receipt parsing is unavailable because the Gemini API key is out of credits — your receipt was saved and attached. Enter the details manually below, and check billing in Google AI Studio."
				} else if isTimeoutError(extractErr) {
					warningMsg = "Automatic refund receipt parsing timed out — your receipt was saved and attached. Enter the details manually below."
				}
				log.Printf("refund receipt extraction failed (falling back to manual entry): %s", truncateForLog(extractErr.Error()))
				extracted.Warnings = []string{warningMsg}
			} else {
				extracted = receipt.NormalizeRefundExtraction(res, extractReq)
			}
		}
	}

	if r.Context().Err() != nil {
		writeProblemError(w, http.StatusRequestTimeout, "request canceled before saving refund receipt")
		return
	}
	if _, _, mErr := s.requireGroupMember(r.Context(), group.ID); mErr != nil {
		writeExportStatusError(w, mErr, "failed to authorize refund receipt upload")
		return
	}
	if status, msg := s.checkAttachmentStorageCap(totalBytes); status != 0 {
		writeProblemError(w, status, msg)
		return
	}
	if allowed, reason, retrySec := s.uploadQuota.allow(user.ID, totalBytes); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		writeProblemError(w, http.StatusTooManyRequests, uploadQuotaMessage(reason))
		return
	}

	attachments, errStatus, errMsg := s.storeUploadedReceiptAttachments(r.Context(), user, group.ID, uploaded)
	if errStatus != 0 {
		writeProblemError(w, errStatus, errMsg)
		return
	}
	primary := attachments[0]
	resp := ScanRefundReceiptResponse{
		AttachmentID:         primary.AttachmentID,
		ReceiptURI:           primary.ReceiptURI,
		PreviewURL:           primary.PreviewURL,
		ContentType:          primary.ContentType,
		SizeBytes:            primary.SizeBytes,
		Attachments:          attachments,
		RefundDate:           extracted.RefundDate,
		AmountMinor:          extracted.AmountMinor,
		SuggestedDescription: extracted.SuggestedDescription,
		Note:                 extracted.Note,
		IsFullRefund:         extracted.IsFullRefund,
		SuggestedMode:        extracted.SuggestedMode,
		MatchedItems:         extracted.MatchedItems,
		ParserMode:           extracted.ParserMode,
		Warnings:             extracted.Warnings,
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		log.Printf("encode scan refund receipt response failed: %s", truncateForLog(err.Error()))
	}
}

func loadExpenseReceiptCountTx(ctx context.Context, q *sqlc.Queries, expenseID string, receiptURI sql.NullString) (int, error) {
	rows, err := q.ListExpenseAttachments(ctx, expenseID)
	if err != nil {
		return 0, err
	}
	if len(rows) > 0 {
		return len(rows), nil
	}
	if receiptURI.Valid && strings.TrimSpace(receiptURI.String) != "" {
		return 1, nil
	}
	return 0, nil
}

func buildRefundAuditStatesWithCountTx(
	ctx context.Context,
	q *sqlc.Queries,
	existing sqlc.Refund,
	beforeSplits map[string]int64,
	updated sqlc.Refund,
	afterSplits map[string]int64,
) (refundAuditState, refundAuditState, error) {
	rows, err := q.ListRefundAttachments(ctx, existing.ID)
	if err != nil {
		return refundAuditState{}, refundAuditState{}, err
	}
	count := len(rows)
	if count == 0 && existing.ReceiptUri.Valid && strings.TrimSpace(existing.ReceiptUri.String) != "" {
		count = 1
	}
	before := buildRefundAuditState(existing, beforeSplits)
	before.ReceiptCount = count
	after := buildRefundAuditState(updated, afterSplits)
	after.ReceiptCount = count
	return before, after, nil
}

func enrichRefundDTOWithAttachmentsTx(ctx context.Context, q *sqlc.Queries, dto RefundDTO) RefundDTO {
	if atts, err := loadRefundReceiptAttachments(ctx, q, dto.ID, dto.ReceiptURI); err == nil {
		dto.ReceiptAttachments = atts
		return dto
	}
	dto.ReceiptAttachments = fallbackSingleAttachmentSlice(dto.ReceiptURI)
	return dto
}
