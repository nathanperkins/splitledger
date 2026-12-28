package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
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

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

const (
	receiptIntakeTokenPrefix = "sl_intake_"
	receiptIntakeTokenBytes  = 32
	stagedReceiptIntakeTTL   = 30 * time.Minute
)

// ReceiptIntakeTokenStatusDTO describes the authenticated user's active intake token (never the plaintext secret).
type ReceiptIntakeTokenStatusDTO struct {
	Active      bool   `json:"active"`
	TokenPrefix string `json:"token_prefix,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
	LastUsedAt  string `json:"last_used_at,omitempty"`
	IntakeURL   string `json:"intake_url"`
}

// ReceiptIntakeTokenCreatedDTO returns a newly generated plaintext token exactly once.
type ReceiptIntakeTokenCreatedDTO struct {
	Token       string `json:"token"`
	TokenPrefix string `json:"token_prefix"`
	CreatedAt   string `json:"created_at"`
	IntakeURL   string `json:"intake_url"`
}

// StagedReceiptIntakeFileDTO describes a staged receipt file pending group selection / scan.
type StagedReceiptIntakeFileDTO struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
}

// StagedReceiptIntakeDTO describes a staged receipt intake waiting to be scanned in ScanReceiptDialog.
type StagedReceiptIntakeDTO struct {
	IntakeID  string                       `json:"intake_id"`
	ExpiresAt string                       `json:"expires_at"`
	Files     []StagedReceiptIntakeFileDTO `json:"files"`
}

// ReceiptIntakeUploadResponse is returned by POST /api/receipt-intake (201 Created).
type ReceiptIntakeUploadResponse struct {
	IntakeID  string `json:"intake_id"`
	FileCount int    `json:"file_count"`
	ExpiresAt string `json:"expires_at"`
	OpenURL   string `json:"open_url"`
}

// ScanStagedIntakeBody optionally selects a subset of staged file IDs (for queue mode).
type ScanStagedIntakeBody struct {
	FileIDs  []string `json:"file_ids,omitempty" maxItems:"10"`
	KeepOpen bool     `json:"keep_open,omitempty"`
}

type receiptIntakeTokenStatusOutput struct {
	Body ReceiptIntakeTokenStatusDTO
}

type receiptIntakeTokenCreatedOutput struct {
	Body ReceiptIntakeTokenCreatedDTO
}

type receiptIntakeRevokeOutput struct {
	Body struct {
		Revoked bool `json:"revoked"`
	}
}

type receiptIntakeGetInput struct {
	IntakeID string `path:"intakeId" maxLength:"128"`
}

type receiptIntakeGetOutput struct {
	Body StagedReceiptIntakeDTO
}

type receiptIntakeDiscardOutput struct {
	Body struct {
		Discarded bool `json:"discarded"`
	}
}

func (s *server) registerReceiptIntakeRoutes(r *chi.Mux, humaAPI huma.API) {
	// Write-only Bearer endpoint for iPhone Shortcuts / external share sheets (no session cookies).
	r.Post("/api/receipt-intake", s.handleUploadReceiptIntake)

	// Session-authenticated scan endpoint consuming staged files into a chosen group.
	r.Post("/api/groups/{groupId}/receipts/scan-intake/{intakeId}", s.handleScanStagedReceiptIntake)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-receipt-intake-token",
		Method:      http.MethodGet,
		Path:        "/api/users/me/receipt-intake-token",
		Summary:     "Get receipt intake token status",
		Description: "Returns metadata for the authenticated user's active write-only receipt intake token.",
		Tags:        []string{"Receipts"},
	}, s.handleGetReceiptIntakeToken)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "create-receipt-intake-token",
		Method:      http.MethodPost,
		Path:        "/api/users/me/receipt-intake-token",
		Summary:     "Generate or rotate receipt intake token",
		Description: "Revokes any existing active intake token for the user and returns a new write-only plaintext token once.",
		Tags:        []string{"Receipts"},
	}, s.handleCreateReceiptIntakeToken)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "delete-receipt-intake-token",
		Method:      http.MethodDelete,
		Path:        "/api/users/me/receipt-intake-token",
		Summary:     "Revoke receipt intake token",
		Description: "Revokes the authenticated user's active write-only receipt intake token.",
		Tags:        []string{"Receipts"},
	}, s.handleRevokeReceiptIntakeToken)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-staged-receipt-intake",
		Method:      http.MethodGet,
		Path:        "/api/receipt-intake/{intakeId}",
		Summary:     "Inspect a staged receipt intake",
		Description: "Returns metadata for a short-lived staged receipt intake owned by the authenticated user.",
		Tags:        []string{"Receipts"},
	}, s.handleGetStagedReceiptIntake)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "discard-staged-receipt-intake",
		Method:      http.MethodDelete,
		Path:        "/api/receipt-intake/{intakeId}",
		Summary:     "Discard a staged receipt intake",
		Description: "Marks a staged receipt intake as consumed and deletes its temporary storage blobs.",
		Tags:        []string{"Receipts"},
	}, s.handleDiscardStagedReceiptIntake)
}

func (s *server) resolveIntakeBaseURL(_ *http.Request) string {
	// Never trust spoofable X-Forwarded-Proto or Host headers when PUBLIC_URL is unset;
	// return a relative URL consistent with handleGetReceiptIntakeToken.
	return s.publicURL
}

func (s *server) tryLockIntakeScan(intakeID string) bool {
	s.intakeScanMu.Lock()
	defer s.intakeScanMu.Unlock()
	if s.intakeScanInFlight == nil {
		s.intakeScanInFlight = make(map[string]struct{})
	}
	if _, busy := s.intakeScanInFlight[intakeID]; busy {
		return false
	}
	s.intakeScanInFlight[intakeID] = struct{}{}
	return true
}

func (s *server) unlockIntakeScan(intakeID string) {
	s.intakeScanMu.Lock()
	delete(s.intakeScanInFlight, intakeID)
	s.intakeScanMu.Unlock()
}

func sanitizeIntakeFilename(raw string, idx int) string {
	normalized := strings.ReplaceAll(raw, "\\", "/")
	base := path.Base(normalized)
	var b strings.Builder
	b.Grow(len(base))
	for _, r := range base {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" || cleaned == "." || cleaned == ".." || cleaned == "/" {
		return fmt.Sprintf("receipt-%d", idx+1)
	}
	runes := []rune(cleaned)
	if len(runes) > 120 {
		cleaned = string(runes[:120])
	}
	return cleaned
}

func hashIntakeToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func generateIntakeToken() (raw string, hash string, prefix string, err error) {
	b := make([]byte, receiptIntakeTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", "", "", err
	}
	raw = receiptIntakeTokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	hash = hashIntakeToken(raw)
	prefix = raw
	if len(prefix) > 16 {
		prefix = prefix[:16]
	}
	return raw, hash, prefix, nil
}

func (s *server) handleGetReceiptIntakeToken(ctx context.Context, _ *struct{}) (*receiptIntakeTokenStatusOutput, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	intakeURL := "/api/receipt-intake"
	if s.publicURL != "" {
		intakeURL = s.publicURL + "/api/receipt-intake"
	}
	tok, err := s.deps.Queries.GetActiveReceiptIntakeTokenByUser(ctx, user.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &receiptIntakeTokenStatusOutput{
				Body: ReceiptIntakeTokenStatusDTO{
					Active:    false,
					IntakeURL: intakeURL,
				},
			}, nil
		}
		return nil, huma.Error500InternalServerError("failed to load receipt intake token")
	}
	return &receiptIntakeTokenStatusOutput{
		Body: ReceiptIntakeTokenStatusDTO{
			Active:      true,
			TokenPrefix: tok.TokenPrefix,
			CreatedAt:   tok.CreatedAt,
			LastUsedAt:  tok.LastUsedAt.String,
			IntakeURL:   intakeURL,
		},
	}, nil
}

func (s *server) handleCreateReceiptIntakeToken(ctx context.Context, _ *struct{}) (*receiptIntakeTokenCreatedOutput, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	raw, hash, prefix, err := generateIntakeToken()
	if err != nil {
		return nil, huma.Error500InternalServerError("failed to generate intake token")
	}
	nowStr := db.NowRFC3339()
	if err := s.runWriteTx(ctx, func(txCtx context.Context, q *sqlc.Queries) error {
		if err := q.RevokeActiveReceiptIntakeTokensByUser(txCtx, sqlc.RevokeActiveReceiptIntakeTokensByUserParams{
			RevokedAt: sql.NullString{String: nowStr, Valid: true},
			UserID:    user.ID,
		}); err != nil {
			return err
		}
		_, err := q.CreateReceiptIntakeToken(txCtx, sqlc.CreateReceiptIntakeTokenParams{
			ID:          db.NewID(),
			UserID:      user.ID,
			TokenHash:   hash,
			TokenPrefix: prefix,
			CreatedAt:   nowStr,
		})
		return err
	}); err != nil {
		log.Printf("create receipt intake token failed: %s", truncateForLog(err.Error()))
		return nil, huma.Error500InternalServerError("failed to save receipt intake token")
	}

	intakeURL := "/api/receipt-intake"
	if s.publicURL != "" {
		intakeURL = s.publicURL + "/api/receipt-intake"
	}
	return &receiptIntakeTokenCreatedOutput{
		Body: ReceiptIntakeTokenCreatedDTO{
			Token:       raw,
			TokenPrefix: prefix,
			CreatedAt:   nowStr,
			IntakeURL:   intakeURL,
		},
	}, nil
}

func (s *server) handleRevokeReceiptIntakeToken(ctx context.Context, _ *struct{}) (*receiptIntakeRevokeOutput, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	nowStr := db.NowRFC3339()
	if err := s.deps.Queries.RevokeActiveReceiptIntakeTokensByUser(ctx, sqlc.RevokeActiveReceiptIntakeTokensByUserParams{
		RevokedAt: sql.NullString{String: nowStr, Valid: true},
		UserID:    user.ID,
	}); err != nil {
		return nil, huma.Error500InternalServerError("failed to revoke receipt intake token")
	}
	out := &receiptIntakeRevokeOutput{}
	out.Body.Revoked = true
	return out, nil
}

func (s *server) cleanupExpiredUserIntakes(ctx context.Context, userID string, nowStr string) {
	if s.deps.DB == nil || s.deps.Queries == nil || s.deps.Storage == nil {
		return
	}
	expiredRows, err := s.deps.DB.QueryContext(ctx, `SELECT f.storage_uri FROM staged_receipt_intake_files f JOIN staged_receipt_intakes i ON i.id = f.intake_id WHERE i.user_id = ? AND (i.expires_at <= ? OR i.consumed_at IS NOT NULL)`, userID, nowStr)
	if err != nil {
		log.Printf("query expired staged intakes failed: %s", truncateForLog(err.Error()))
		return
	}
	var uris []string
	for expiredRows.Next() {
		var u string
		if scanErr := expiredRows.Scan(&u); scanErr != nil {
			_ = expiredRows.Close()
			log.Printf("scan expired staged intake URI failed: %s", truncateForLog(scanErr.Error()))
			return
		}
		uris = append(uris, u)
	}
	if rowsErr := expiredRows.Err(); rowsErr != nil {
		_ = expiredRows.Close()
		log.Printf("iterate expired staged intake URIs failed: %s", truncateForLog(rowsErr.Error()))
		return
	}
	_ = expiredRows.Close()
	if _, delErr := s.deps.Queries.DeleteExpiredStagedReceiptIntakesByUser(ctx, sqlc.DeleteExpiredStagedReceiptIntakesByUserParams{
		UserID:    userID,
		ExpiresAt: nowStr,
	}); delErr != nil {
		log.Printf("delete expired staged intakes failed: %s", truncateForLog(delErr.Error()))
		return
	}
	for _, u := range uris {
		_ = s.deps.Storage.Delete(ctx, u)
	}
}

// handleUploadReceiptIntake accepts write-only multipart uploads authenticated strictly by Bearer intake token.
func (s *server) handleUploadReceiptIntake(w http.ResponseWriter, r *http.Request) {
	if s.deps.Queries == nil || s.deps.Storage == nil {
		writeProblemError(w, http.StatusServiceUnavailable, "receipt intake storage unavailable")
		return
	}
	rawToken, hasBearer := extractBearerToken(r.Header.Get("Authorization"))
	if !hasBearer || rawToken == "" || !strings.HasPrefix(rawToken, receiptIntakeTokenPrefix) {
		writeProblemError(w, http.StatusUnauthorized, "valid receipt intake bearer token required")
		return
	}

	tok, err := s.deps.Queries.GetActiveReceiptIntakeTokenByHash(r.Context(), hashIntakeToken(rawToken))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeProblemError(w, http.StatusUnauthorized, "invalid or revoked receipt intake token")
			return
		}
		writeProblemError(w, http.StatusInternalServerError, "failed to verify receipt intake token")
		return
	}

	if s.intakeLimiter != nil {
		if allowed, retrySec := s.intakeLimiter.allow(tok.UserID); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			writeProblemError(w, http.StatusTooManyRequests, "too many receipt uploads; please retry shortly")
			return
		}
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxReceiptTotalBytes+maxMultipartOverhead)
	mr, err := r.MultipartReader()
	if err != nil {
		writeProblemError(w, http.StatusBadRequest, "expected multipart/form-data upload with \"files\" field")
		return
	}

	var (
		uploaded   []uploadedReceiptFile
		totalBytes int64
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
				return
			}
			writeProblemError(w, http.StatusBadRequest, "malformed multipart upload")
			return
		}
		switch part.FormName() {
		case "file", "files":
			if len(uploaded) >= maxReceiptPages {
				_, _ = io.Copy(io.Discard, part)
				_ = part.Close()
				writeProblemError(w, http.StatusUnprocessableEntity, "maximum 10 files per receipt upload")
				return
			}
			filename := sanitizeIntakeFilename(part.FileName(), len(uploaded))
			buf, readErr := io.ReadAll(io.LimitReader(part, maxReceiptUploadBytes+1))
			_ = part.Close()
			if readErr != nil {
				var maxErr *http.MaxBytesError
				if errors.As(readErr, &maxErr) {
					writeProblemError(w, http.StatusRequestEntityTooLarge, "receipt upload exceeds 14 MiB total limit")
					return
				}
				writeProblemError(w, http.StatusBadRequest, "failed to read uploaded file")
				return
			}
			if len(buf) == 0 {
				writeProblemError(w, http.StatusUnprocessableEntity, "uploaded file is empty")
				return
			}
			if len(buf) > maxReceiptUploadBytes {
				writeProblemError(w, http.StatusRequestEntityTooLarge, "receipt file exceeds 10 MiB limit")
				return
			}
			totalBytes += int64(len(buf))
			if totalBytes > maxReceiptTotalBytes {
				writeProblemError(w, http.StatusRequestEntityTooLarge, "receipt upload exceeds 14 MiB total limit")
				return
			}
			uploaded = append(uploaded, uploadedReceiptFile{data: buf, filenameHint: filename})
		default:
			_, _ = io.Copy(io.Discard, part)
			_ = part.Close()
		}
	}

	if len(uploaded) == 0 {
		writeProblemError(w, http.StatusBadRequest, "missing multipart file field \"files\"")
		return
	}

	for i := range uploaded {
		sniffedType, ext, fileStatus, fileErrMsg := validateReceiptFile(uploaded[i].data, uploaded[i].filenameHint)
		if fileStatus != 0 {
			writeProblemError(w, fileStatus, fileErrMsg)
			return
		}
		uploaded[i].sniffedType = sniffedType
		uploaded[i].ext = ext
	}

	if status, msg := s.checkAttachmentStorageCap(totalBytes); status != 0 {
		writeProblemError(w, status, msg)
		return
	}
	if allowed, reason, retrySec := s.uploadQuota.check(tok.UserID, totalBytes); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		writeProblemError(w, http.StatusTooManyRequests, uploadQuotaMessage(reason))
		return
	}

	now := time.Now().UTC()
	nowStr := now.Format(db.FixedWidthRFC3339Layout)
	expiresAt := now.Add(stagedReceiptIntakeTTL).Format(db.FixedWidthRFC3339Layout)
	intakeID := db.NewID()

	// Opportunistically sweep expired/consumed intakes for this user.
	s.cleanupExpiredUserIntakes(r.Context(), tok.UserID, nowStr)

	storedURIs := make([]string, 0, len(uploaded))
	cleanupBlobs := func() {
		for _, uri := range storedURIs {
			_ = s.deps.Storage.Delete(context.Background(), uri)
		}
	}
	for _, f := range uploaded {
		blobID := db.NewID() + f.ext
		uri, putErr := s.deps.Storage.Put(r.Context(), blobID, f.data)
		if putErr != nil {
			cleanupBlobs()
			log.Printf("store staged intake file failed: %s", truncateForLog(putErr.Error()))
			writeProblemError(w, http.StatusInternalServerError, "failed to stage receipt file")
			return
		}
		storedURIs = append(storedURIs, uri)
	}

	if err := s.runWriteTx(r.Context(), func(txCtx context.Context, q *sqlc.Queries) error {
		if _, err := q.CreateStagedReceiptIntake(txCtx, sqlc.CreateStagedReceiptIntakeParams{
			ID:        intakeID,
			UserID:    tok.UserID,
			ExpiresAt: expiresAt,
			CreatedAt: nowStr,
		}); err != nil {
			return err
		}
		for i, f := range uploaded {
			if err := q.CreateStagedReceiptIntakeFile(txCtx, sqlc.CreateStagedReceiptIntakeFileParams{
				ID:          db.NewID(),
				IntakeID:    intakeID,
				SortOrder:   int64(i),
				Filename:    f.filenameHint,
				ContentType: f.sniffedType,
				SizeBytes:   int64(len(f.data)),
				StorageUri:  storedURIs[i],
			}); err != nil {
				return err
			}
		}
		return q.TouchReceiptIntakeTokenLastUsed(txCtx, sqlc.TouchReceiptIntakeTokenLastUsedParams{
			LastUsedAt: sql.NullString{String: nowStr, Valid: true},
			ID:         tok.ID,
		})
	}); err != nil {
		cleanupBlobs()
		log.Printf("persist staged receipt intake failed: %s", truncateForLog(err.Error()))
		writeProblemError(w, http.StatusInternalServerError, "failed to save staged receipt intake")
		return
	}

	// Charge upload quota only after staging commits so failed uploads never burn quota.
	if s.uploadQuota != nil {
		_, _, _ = s.uploadQuota.allow(tok.UserID, totalBytes)
	}

	openURL := s.resolveIntakeBaseURL(r) + "/?intake_id=" + url.QueryEscape(intakeID)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	if err := json.NewEncoder(w).Encode(ReceiptIntakeUploadResponse{
		IntakeID:  intakeID,
		FileCount: len(uploaded),
		ExpiresAt: expiresAt,
		OpenURL:   openURL,
	}); err != nil {
		log.Printf("encode receipt intake response failed: %s", truncateForLog(err.Error()))
	}
}

func (s *server) handleGetStagedReceiptIntake(ctx context.Context, in *receiptIntakeGetInput) (*receiptIntakeGetOutput, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	intake, err := s.deps.Queries.GetStagedReceiptIntakeByID(ctx, in.IntakeID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, huma.Error404NotFound("staged receipt not found")
		}
		return nil, huma.Error500InternalServerError("failed to load staged receipt")
	}
	if intake.UserID != user.ID {
		return nil, huma.Error404NotFound("staged receipt not found")
	}
	nowStr := time.Now().UTC().Format(db.FixedWidthRFC3339Layout)
	if intake.ConsumedAt.Valid || intake.ExpiresAt <= nowStr {
		return nil, huma.Error410Gone("staged receipt has expired or was already used")
	}
	files, err := s.deps.Queries.ListStagedReceiptIntakeFiles(ctx, intake.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("failed to load staged receipt files")
	}
	outFiles := make([]StagedReceiptIntakeFileDTO, 0, len(files))
	for _, f := range files {
		outFiles = append(outFiles, StagedReceiptIntakeFileDTO{
			ID:          f.ID,
			Filename:    f.Filename,
			ContentType: f.ContentType,
			SizeBytes:   f.SizeBytes,
		})
	}
	return &receiptIntakeGetOutput{
		Body: StagedReceiptIntakeDTO{
			IntakeID:  intake.ID,
			ExpiresAt: intake.ExpiresAt,
			Files:     outFiles,
		},
	}, nil
}

func (s *server) handleDiscardStagedReceiptIntake(ctx context.Context, in *receiptIntakeGetInput) (*receiptIntakeDiscardOutput, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	intake, err := s.deps.Queries.GetStagedReceiptIntakeByID(ctx, in.IntakeID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, huma.Error404NotFound("staged receipt not found")
		}
		return nil, huma.Error500InternalServerError("failed to load staged receipt")
	}
	if intake.UserID != user.ID {
		return nil, huma.Error404NotFound("staged receipt not found")
	}
	files, err := s.deps.Queries.ListStagedReceiptIntakeFiles(ctx, intake.ID)
	if err != nil {
		log.Printf("list staged intake files for discard failed: %s", truncateForLog(err.Error()))
		return nil, huma.Error500InternalServerError("failed to load staged receipt files")
	}
	nowStr := time.Now().UTC().Format(db.FixedWidthRFC3339Layout)
	if err := s.deps.Queries.MarkStagedReceiptIntakeConsumed(ctx, sqlc.MarkStagedReceiptIntakeConsumedParams{
		ConsumedAt: sql.NullString{String: nowStr, Valid: true},
		ID:         intake.ID,
	}); err != nil {
		log.Printf("mark staged intake consumed on discard failed: %s", truncateForLog(err.Error()))
		return nil, huma.Error500InternalServerError("failed to discard staged receipt")
	}
	for _, f := range files {
		_ = s.deps.Storage.Delete(ctx, f.StorageUri)
	}
	out := &receiptIntakeDiscardOutput{}
	out.Body.Discarded = true
	return out, nil
}

func (s *server) handleScanStagedReceiptIntake(w http.ResponseWriter, r *http.Request) {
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
	intakeID := strings.TrimSpace(chi.URLParam(r, "intakeId"))
	_, group, err := s.requireGroupMember(r.Context(), groupID)
	if err != nil {
		writeExportStatusError(w, err, "failed to authorize receipt upload")
		return
	}

	intake, err := s.deps.Queries.GetStagedReceiptIntakeByID(r.Context(), intakeID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeProblemError(w, http.StatusNotFound, "staged receipt not found")
			return
		}
		writeProblemError(w, http.StatusInternalServerError, "failed to load staged receipt")
		return
	}
	if intake.UserID != user.ID {
		writeProblemError(w, http.StatusNotFound, "staged receipt not found")
		return
	}

	if !s.tryLockIntakeScan(intake.ID) {
		writeProblemError(w, http.StatusConflict, "staged receipt is already being scanned")
		return
	}
	defer s.unlockIntakeScan(intake.ID)

	// Re-read after acquiring the per-intake lock to close TOCTOU races.
	intake, err = s.deps.Queries.GetStagedReceiptIntakeByID(r.Context(), intake.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeProblemError(w, http.StatusGone, "staged receipt has expired or was already used")
			return
		}
		writeProblemError(w, http.StatusInternalServerError, "failed to load staged receipt")
		return
	}
	nowStr := time.Now().UTC().Format(db.FixedWidthRFC3339Layout)
	if intake.ConsumedAt.Valid || intake.ExpiresAt <= nowStr {
		writeProblemError(w, http.StatusGone, "staged receipt has expired or was already used")
		return
	}

	var body ScanStagedIntakeBody
	if r.Body != nil {
		const maxScanIntakeBodyBytes = 64 << 10
		raw, readErr := io.ReadAll(io.LimitReader(r.Body, maxScanIntakeBodyBytes+1))
		if readErr != nil {
			writeProblemError(w, http.StatusBadRequest, "failed to read request body")
			return
		}
		if len(raw) > maxScanIntakeBodyBytes {
			writeProblemError(w, http.StatusBadRequest, "request body too large")
			return
		}
		if len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				writeProblemError(w, http.StatusBadRequest, "invalid JSON request body")
				return
			}
		}
	}

	allFiles, err := s.deps.Queries.ListStagedReceiptIntakeFiles(r.Context(), intake.ID)
	if err != nil {
		log.Printf("list staged intake files failed: %s", truncateForLog(err.Error()))
		writeProblemError(w, http.StatusInternalServerError, "failed to load staged receipt files")
		return
	}
	if len(allFiles) == 0 {
		writeProblemError(w, http.StatusGone, "staged receipt has no remaining files")
		return
	}

	var selected []sqlc.StagedReceiptIntakeFile
	if len(body.FileIDs) == 0 {
		selected = allFiles
	} else {
		byID := make(map[string]sqlc.StagedReceiptIntakeFile, len(allFiles))
		for _, f := range allFiles {
			byID[f.ID] = f
		}
		seen := make(map[string]struct{}, len(body.FileIDs))
		for _, id := range body.FileIDs {
			if _, dup := seen[id]; dup {
				writeProblemError(w, http.StatusUnprocessableEntity, "duplicate staged file_id")
				return
			}
			seen[id] = struct{}{}
			f, ok := byID[id]
			if !ok {
				writeProblemError(w, http.StatusUnprocessableEntity, "invalid staged file_id")
				return
			}
			selected = append(selected, f)
		}
	}

	if s.receiptLimiter != nil {
		if allowed, retrySec := s.receiptLimiter.allow(user.ID); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			writeProblemError(w, http.StatusTooManyRequests, "too many receipt scans; please retry shortly")
			return
		}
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

	uploaded := make([]uploadedReceiptFile, 0, len(selected))
	var totalBytes int64
	for _, f := range selected {
		rc, openErr := s.deps.Storage.Open(r.Context(), f.StorageUri)
		if openErr != nil {
			writeProblemError(w, http.StatusGone, "staged receipt file is no longer available")
			return
		}
		data, readErr := io.ReadAll(io.LimitReader(rc, maxReceiptUploadBytes+1))
		_ = rc.Close()
		if readErr != nil || len(data) == 0 || len(data) > maxReceiptUploadBytes {
			writeProblemError(w, http.StatusUnprocessableEntity, "failed to read staged receipt file")
			return
		}
		totalBytes += int64(len(data))
		uploaded = append(uploaded, uploadedReceiptFile{data: data, filenameHint: f.Filename})
	}

	if !s.scanAndRespondReceiptFiles(w, r, user, group, uploaded, totalBytes, true, false) {
		return
	}

	// Atomically mark consumed or remove scanned file rows before deleting temporary blobs.
	var urisToDelete []string
	consumedAt := db.NowRFC3339()
	txErr := s.runWriteTx(context.Background(), func(txCtx context.Context, q *sqlc.Queries) error {
		if !body.KeepOpen {
			if err := q.MarkStagedReceiptIntakeConsumed(txCtx, sqlc.MarkStagedReceiptIntakeConsumedParams{
				ConsumedAt: sql.NullString{String: consumedAt, Valid: true},
				ID:         intake.ID,
			}); err != nil {
				return err
			}
			for _, f := range allFiles {
				urisToDelete = append(urisToDelete, f.StorageUri)
			}
			return nil
		}
		for _, f := range selected {
			if err := q.DeleteStagedReceiptIntakeFile(txCtx, sqlc.DeleteStagedReceiptIntakeFileParams{
				IntakeID: intake.ID,
				ID:       f.ID,
			}); err != nil {
				return err
			}
			urisToDelete = append(urisToDelete, f.StorageUri)
		}
		remaining, err := q.ListStagedReceiptIntakeFiles(txCtx, intake.ID)
		if err != nil {
			return err
		}
		if len(remaining) == 0 {
			return q.MarkStagedReceiptIntakeConsumed(txCtx, sqlc.MarkStagedReceiptIntakeConsumedParams{
				ConsumedAt: sql.NullString{String: consumedAt, Valid: true},
				ID:         intake.ID,
			})
		}
		return nil
	})
	if txErr != nil {
		log.Printf("consume staged receipt intake %q failed: %s", intake.ID, truncateForLog(txErr.Error()))
		return
	}
	for _, uri := range urisToDelete {
		_ = s.deps.Storage.Delete(context.Background(), uri)
	}
}
