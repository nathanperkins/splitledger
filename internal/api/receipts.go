package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"net/http"
	"path/filepath"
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
	"github.com/nathanperkins/splitledger/internal/receipt"
	"github.com/nathanperkins/splitledger/internal/storage"
)

const (
	maxReceiptUploadBytes     = 10 << 20 // 10 MiB max image bytes
	maxMultipartOverhead      = 64 << 10 // 64 KiB framing headroom so exact 10 MiB uploads succeed
	maxReceiptDimension       = 10_000
	maxReceiptPixels          = int64(40_000_000)
	maxConcurrentReceiptScans = 4
	maxReceiptScansPerMin     = 20
	receiptRateWindow         = time.Minute
	maxLoggedErrorLen         = 300
)

// ScanReceiptResponse is returned by POST /api/groups/{groupId}/receipts/scan.
type ScanReceiptResponse struct {
	AttachmentID         string             `json:"attachment_id"`
	ReceiptURI           string             `json:"receipt_uri"`
	PreviewURL           string             `json:"preview_url"`
	ContentType          string             `json:"content_type"`
	SizeBytes            int64              `json:"size_bytes"`
	Merchant             string             `json:"merchant"`
	SuggestedPayee       string             `json:"suggested_payee"`
	SuggestedDescription string             `json:"suggested_description"`
	Date                 string             `json:"date"`
	Icon                 string             `json:"icon"`
	SuggestedCategory    string             `json:"suggested_category"`
	SuggestedTags        []string           `json:"suggested_tags"`
	Items                []receipt.LineItem `json:"items"`
	TaxMinor             int64              `json:"tax_minor"`
	TipMinor             int64              `json:"tip_minor"`
	TotalMinor           int64              `json:"total_minor"`
	ParserMode           string             `json:"parser_mode"`
	Warnings             []string           `json:"warnings"`
}

type modeAwareReceiptExtractor interface {
	Mode() string
	Model() string
}

type receiptConfigOutput struct {
	Body struct {
		GeminiConfigured bool   `json:"gemini_configured" doc:"Whether a live Gemini API key is configured on the server"`
		GeminiModel      string `json:"gemini_model" doc:"Configured Gemini model name when live extraction is enabled"`
		ExtractionMode   string `json:"extraction_mode" enum:"gemini,mock" doc:"Extraction mode used automatically when scanning receipts"`
	}
}

func (s *server) registerReceiptRoutes(r *chi.Mux, humaAPI huma.API) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-receipt-config",
		Method:      http.MethodGet,
		Path:        "/api/receipts/config",
		Summary:     "Get receipt scanner configuration",
		Description: "Reports whether live Gemini extraction is configured on the server or whether automatic receipt parsing runs in deterministic mock mode.",
		Tags:        []string{"Receipts"},
	}, s.handleGetReceiptConfig)

	// Registered directly on Chi (matching attachments.go and export.go) so multipart uploads
	// stream directly under an explicit http.MaxBytesReader cap with RFC 9457 problem+json errors.
	r.Post("/api/groups/{groupId}/receipts/scan", s.handleScanReceipt)
}

func (s *server) handleGetReceiptConfig(ctx context.Context, _ *struct{}) (*receiptConfigOutput, error) {
	if _, ok := auth.UserFromContext(ctx); !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	out := &receiptConfigOutput{}
	out.Body.GeminiModel = receipt.DefaultModel
	out.Body.ExtractionMode = receipt.ModeMock
	if ma, ok := s.deps.Receipts.(modeAwareReceiptExtractor); ok {
		if m := strings.TrimSpace(ma.Model()); m != "" {
			out.Body.GeminiModel = m
		}
		if ma.Mode() == receipt.ModeGemini {
			out.Body.GeminiConfigured = true
			out.Body.ExtractionMode = receipt.ModeGemini
		}
	}
	return out, nil
}

func (s *server) handleScanReceipt(w http.ResponseWriter, r *http.Request) {
	// authCacheHeadersMiddleware already sets Cache-Control: private, no-store and Vary: Cookie.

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
	_, group, err := s.requireGroupMember(r.Context(), groupID)
	if err != nil {
		writeExportStatusError(w, err, "failed to authorize receipt upload")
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

	r.Body = http.MaxBytesReader(w, r.Body, maxReceiptUploadBytes+maxMultipartOverhead)
	mr, err := r.MultipartReader()
	if err != nil {
		writeProblemError(w, http.StatusBadRequest, "expected multipart/form-data upload with a \"file\" field")
		return
	}

	var (
		data            []byte
		filenameHint    string
		foundFile       bool
		allowGemini     = true
		seenAllowGemini bool
	)
	// Loop through all parts so optional "allow_gemini" overrides work regardless of field order.
	for {
		part, partErr := mr.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}
		if partErr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(partErr, &maxErr) {
				writeProblemError(w, http.StatusRequestEntityTooLarge, "receipt image exceeds 10 MiB limit")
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
				filenameHint = filepath.Base(rawName)
			}
			buf, readErr := io.ReadAll(io.LimitReader(part, maxReceiptUploadBytes+1))
			_ = part.Close()
			if readErr != nil {
				var maxErr *http.MaxBytesError
				if errors.As(readErr, &maxErr) {
					writeProblemError(w, http.StatusRequestEntityTooLarge, "receipt image exceeds 10 MiB limit")
					return
				}
				log.Printf("read uploaded receipt failed: %v", truncateForLog(readErr.Error()))
				writeProblemError(w, http.StatusBadRequest, "failed to read uploaded file")
				return
			}
			data = buf
			foundFile = true

		case "allow_gemini":
			if seenAllowGemini {
				_, _ = io.Copy(io.Discard, part)
				_ = part.Close()
				writeProblemError(w, http.StatusUnprocessableEntity, "duplicate allow_gemini field")
				return
			}
			seenAllowGemini = true
			valBytes, readErr := io.ReadAll(io.LimitReader(part, maxImportFormFieldBytes+1))
			_ = part.Close()
			if readErr != nil {
				var maxErr *http.MaxBytesError
				if errors.As(readErr, &maxErr) {
					writeProblemError(w, http.StatusRequestEntityTooLarge, "receipt image exceeds 10 MiB limit")
					return
				}
				writeProblemError(w, http.StatusBadRequest, "invalid allow_gemini field")
				return
			}
			if len(valBytes) > maxImportFormFieldBytes {
				writeProblemError(w, http.StatusBadRequest, "invalid allow_gemini field")
				return
			}
			rawVal := strings.TrimSpace(string(valBytes))
			if rawVal != "" {
				parsed, parseErr := strconv.ParseBool(rawVal)
				if parseErr != nil {
					writeProblemError(w, http.StatusUnprocessableEntity, "allow_gemini must be a boolean")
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
	if len(data) > maxReceiptUploadBytes {
		writeProblemError(w, http.StatusRequestEntityTooLarge, "receipt image exceeds 10 MiB limit")
		return
	}

	sniffedType, ext, imgStatus, imgErrMsg := validateReceiptImage(data)
	if imgStatus != 0 {
		writeProblemError(w, imgStatus, imgErrMsg)
		return
	}

	var (
		extracted         receipt.ExtractionResult
		suggestedCategory string
	)
	if allowGemini {
		// Pre-check upload quota and storage budget before burning Gemini tokens.
		if status, msg := s.checkAttachmentStorageCap(int64(len(data))); status != 0 {
			writeProblemError(w, status, msg)
			return
		}
		if allowed, reason, retrySec := s.uploadQuota.check(user.ID, int64(len(data))); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			writeProblemError(w, http.StatusTooManyRequests, uploadQuotaMessage(reason))
			return
		}

		activeExps, err := s.deps.Queries.ListGroupActiveExpenses(r.Context(), group.ID)
		if err != nil {
			log.Printf("list expenses for receipt scan tag history failed: %v", truncateForLog(err.Error()))
			writeProblemError(w, http.StatusInternalServerError, "failed to load group merchant history")
			return
		}
		history := buildMerchantHistory(activeExps)

		if err := r.Context().Err(); err != nil {
			writeProblemError(w, http.StatusRequestTimeout, "receipt scanning was canceled")
			return
		}

		extractor := s.deps.Receipts
		if extractor == nil {
			extractor = receipt.NewScanner("", "")
		}
		mode := receipt.ModeMock
		if ma, ok := extractor.(modeAwareReceiptExtractor); ok && strings.TrimSpace(ma.Mode()) != "" {
			mode = ma.Mode()
		}
		if allowed, reason, _ := s.geminiQuota.allow(user.ID, "receipt_scan", mode); !allowed {
			msg := geminiQuotaMessage(reason)
			if len(msg) > 0 {
				msg = strings.ToUpper(msg[:1]) + msg[1:]
			}
			extracted = receipt.ExtractionResult{
				Icon:          "",
				SuggestedTags: []string{},
				Items:         []receipt.LineItem{},
				ParserMode:    receipt.ModeAttachOnly,
				Warnings:      []string{msg + " — your receipt was saved and attached. Enter the details manually below."},
			}
		} else {
			groupCats := parseGroupCategoriesJSON(group.CategoriesJson)

			// Run extraction before persisting so client cancellations never leave orphan blobs or DB rows.
			extracted, err = extractor.Extract(r.Context(), receipt.ExtractRequest{
				Data:            data,
				ContentType:     sniffedType,
				Filename:        filenameHint,
				MerchantHistory: history,
				Categories:      groupCats,
			})
			if err != nil {
				if errors.Is(err, context.Canceled) || r.Context().Err() != nil {
					writeProblemError(w, http.StatusRequestTimeout, "receipt scanning was canceled")
					return
				}
				warningMsg := "Automatic receipt parsing failed — your receipt was saved and attached. Enter the details manually below."
				if errors.Is(err, context.DeadlineExceeded) {
					warningMsg = "Automatic receipt parsing timed out — your receipt was saved and attached. Enter the details manually below."
				}
				log.Printf("receipt extraction failed (falling back to manual entry): %s", truncateForLog(err.Error()))
				extracted = receipt.ExtractionResult{
					Icon:          "",
					SuggestedTags: []string{},
					Items:         []receipt.LineItem{},
					ParserMode:    receipt.ModeAttachOnly,
					Warnings:      []string{warningMsg},
				}
			} else {
				suggestedCategory, _ = ledger.SuggestCategoryFromFields(
					extracted.Merchant,
					"",
					extracted.SuggestedTags,
					buildCategoryHistory(activeExps),
					groupCats,
				)
				extracted = receipt.NormalizeAndCheckWithCategories(extracted, history, groupCats, suggestedCategory)
			}
		}
	} else {
		extracted = receipt.ExtractionResult{
			Icon:          "",
			SuggestedTags: []string{},
			Items:         []receipt.LineItem{},
			ParserMode:    receipt.ModeAttachOnly,
			Warnings:      []string{},
		}
	}

	// Abort before writing storage/DB if the client disconnected during extraction.
	if err := r.Context().Err(); err != nil {
		writeProblemError(w, http.StatusRequestTimeout, "request canceled before saving receipt")
		return
	}

	if status, msg := s.checkAttachmentStorageCap(int64(len(data))); status != 0 {
		writeProblemError(w, status, msg)
		return
	}
	if allowed, reason, retrySec := s.uploadQuota.allow(user.ID, int64(len(data))); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		writeProblemError(w, http.StatusTooManyRequests, uploadQuotaMessage(reason))
		return
	}

	attachmentID := db.NewID() + ext
	uri, err := s.deps.Storage.Put(r.Context(), attachmentID, data)
	if err != nil {
		log.Printf("store receipt attachment failed: %s", truncateForLog(err.Error()))
		writeProblemError(w, http.StatusInternalServerError, "failed to store receipt image")
		return
	}

	if _, err := s.deps.Queries.CreateAttachment(r.Context(), sqlc.CreateAttachmentParams{
		ID:          attachmentID,
		GroupID:     group.ID,
		Uri:         uri,
		ContentType: sniffedType,
		SizeBytes:   int64(len(data)),
		UploadedBy:  user.ID,
		CreatedAt:   db.NowRFC3339(),
	}); err != nil {
		if delErr := s.deps.Storage.Delete(context.Background(), uri); delErr != nil {
			log.Printf("cleanup orphan receipt %q failed after DB error: %s", uri, truncateForLog(delErr.Error()))
		}
		log.Printf("insert attachment metadata failed: %s", truncateForLog(err.Error()))
		writeProblemError(w, http.StatusInternalServerError, "failed to save receipt attachment metadata")
		return
	}

	resp := ScanReceiptResponse{
		AttachmentID:         attachmentID,
		ReceiptURI:           uri,
		PreviewURL:           "/api/attachments/" + attachmentID,
		ContentType:          sniffedType,
		SizeBytes:            int64(len(data)),
		Merchant:             extracted.Merchant,
		SuggestedPayee:       extracted.Merchant,
		SuggestedDescription: "",
		Date:                 extracted.Date,
		Icon:                 extracted.Icon,
		SuggestedCategory:    suggestedCategory,
		SuggestedTags:        extracted.SuggestedTags,
		Items:                extracted.Items,
		TaxMinor:             extracted.TaxMinor,
		TipMinor:             extracted.TipMinor,
		TotalMinor:           extracted.TotalMinor,
		ParserMode:           extracted.ParserMode,
		Warnings:             extracted.Warnings,
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		log.Printf("encode scan receipt response failed: %s", truncateForLog(err.Error()))
	}
}

func validateReceiptImage(data []byte) (mime, ext string, errStatus int, errMsg string) {
	return validateImageBytes(data, maxReceiptDimension, maxReceiptPixels)
}

func validateImageBytes(data []byte, maxDimension int, maxPixels int64) (mime, ext string, errStatus int, errMsg string) {
	sniffed := http.DetectContentType(data)
	var (
		width  int
		height int
		ok     bool
	)
	switch sniffed {
	case "image/jpeg":
		ext = ".jpg"
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return "", "", http.StatusUnprocessableEntity, "invalid or corrupt JPEG image header"
		}
		width, height, ok = cfg.Width, cfg.Height, true
	case "image/png":
		ext = ".png"
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return "", "", http.StatusUnprocessableEntity, "invalid or corrupt PNG image header"
		}
		width, height, ok = cfg.Width, cfg.Height, true
	case "image/webp":
		ext = ".webp"
		width, height, ok = parseWebPDimensions(data)
		if !ok {
			return "", "", http.StatusUnprocessableEntity, "invalid or corrupt WebP image header"
		}
	default:
		return "", "", http.StatusUnsupportedMediaType, "unsupported file type: only JPEG, PNG, and WebP images are allowed"
	}

	if !ok || width <= 0 || height <= 0 {
		return "", "", http.StatusUnprocessableEntity, "image dimensions are invalid"
	}
	if width > maxDimension || height > maxDimension || int64(width)*int64(height) > maxPixels {
		return "", "", http.StatusUnprocessableEntity, "image dimensions exceed maximum supported resolution"
	}
	return sniffed, ext, 0, ""
}

// parseWebPDimensions reads VP8X, VP8L, or lossy VP8 keyframe dimensions directly
// from the RIFF/WEBP container header without decoding pixel data.
func parseWebPDimensions(data []byte) (width, height int, ok bool) {
	if len(data) < 21 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0, 0, false
	}
	chunkType := string(data[12:16])
	chunkSize := binary.LittleEndian.Uint32(data[16:20])
	switch chunkType {
	case "VP8X":
		if chunkSize < 10 || len(data) < 30 {
			return 0, 0, false
		}
		w := 1 + int(data[24]) + (int(data[25]) << 8) + (int(data[26]) << 16)
		h := 1 + int(data[27]) + (int(data[28]) << 8) + (int(data[29]) << 16)
		return w, h, true
	case "VP8L":
		if chunkSize < 5 || len(data) < 25 || data[20] != 0x2f {
			return 0, 0, false
		}
		bits := binary.LittleEndian.Uint32(data[21:25])
		w := 1 + int(bits&0x3fff)
		h := 1 + int((bits>>14)&0x3fff)
		return w, h, true
	case "VP8 ":
		if chunkSize < 10 || len(data) < 30 {
			return 0, 0, false
		}
		// Bit 0 of the 3-byte frame tag must be 0 for a keyframe; bytes 23..25 hold VP8 start code.
		if data[20]&0x01 != 0 || data[23] != 0x9d || data[24] != 0x01 || data[25] != 0x2a {
			return 0, 0, false
		}
		w := int(binary.LittleEndian.Uint16(data[26:28]) & 0x3fff)
		h := int(binary.LittleEndian.Uint16(data[28:30]) & 0x3fff)
		return w, h, true
	default:
		return 0, 0, false
	}
}

func truncateForLog(s string) string {
	if len(s) <= maxLoggedErrorLen {
		return s
	}
	cut := maxLoggedErrorLen
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "...(truncated)"
}

func verifyReceiptURIForGroupTx(ctx context.Context, q *sqlc.Queries, groupID, rawURI, currentExpenseURI string) error {
	if _, err := storage.ParseLocalURI(rawURI); err != nil {
		return huma.Error422UnprocessableEntity(err.Error())
	}
	if currentExpenseURI != "" && rawURI == currentExpenseURI {
		return nil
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
	if _, err := q.GetExpenseByReceiptURI(ctx, sql.NullString{String: rawURI, Valid: true}); err == nil {
		return huma.Error409Conflict("receipt_uri is already attached to another expense")
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}
