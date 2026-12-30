package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/storage"
)

const (
	maxAvatarUploadBytes = 2 << 20 // 2 MiB max avatar image bytes
	maxAvatarDimension   = 4_096
	maxAvatarPixels      = int64(16_000_000)
	maxAvatarUploadsMin  = 10
	avatarRateWindow     = time.Minute
	maxAvatarEmojiRunes  = 32
	maxGoogleAvatarURLLn = 2_048
	avatarJPEGQuality    = 90
)

var allowedAvatarColors = []string{
	"#0f766e",
	"#1d4ed8",
	"#b45309",
	"#be123c",
	"#15803d",
	"#4338ca",
	"#0e7490",
	"#a16207",
}

func validateAvatarColor(raw string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return "", nil
	}
	if !slices.Contains(allowedAvatarColors, trimmed) {
		return "", fmt.Errorf("avatar_color must be empty or one of the allowed color presets")
	}
	return trimmed, nil
}

func validateAvatarEmoji(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if utf8.RuneCountInString(trimmed) > maxAvatarEmojiRunes {
		return "", fmt.Errorf("avatar_emoji must be at most %d characters", maxAvatarEmojiRunes)
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("avatar_emoji must not contain control characters")
		}
		// Reject bidi overrides and invisible format controls except ZWJ and variation selectors.
		if unicode.Is(unicode.Cf, r) && r != '\u200D' && r != '\uFE0E' && r != '\uFE0F' {
			return "", fmt.Errorf("avatar_emoji must not contain unsupported format characters")
		}
	}
	return trimmed, nil
}

func sanitizeGoogleAvatarURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxGoogleAvatarURLLn {
		return ""
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return ""
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil {
		return ""
	}
	return trimmed
}

func avatarPhotoURL(userID string, avatarURI sql.NullString) string {
	if !avatarURI.Valid || strings.TrimSpace(avatarURI.String) == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(avatarURI.String))
	version := hex.EncodeToString(sum[:6])
	return "/api/users/" + url.PathEscape(userID) + "/avatar?v=" + version
}

// sanitizeAvatarImageBytes strips EXIF/GPS/XMP/comment metadata by re-encoding JPEG/PNG
// with stdlib codecs and stripping EXIF/XMP chunks from WebP RIFF containers.
func sanitizeAvatarImageBytes(mime string, data []byte) ([]byte, error) {
	switch mime {
	case "image/jpeg":
		img, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("decode jpeg: %w", err)
		}
		var out bytes.Buffer
		if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: avatarJPEGQuality}); err != nil {
			return nil, fmt.Errorf("encode jpeg: %w", err)
		}
		return out.Bytes(), nil
	case "image/png":
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("decode png: %w", err)
		}
		var out bytes.Buffer
		if err := png.Encode(&out, img); err != nil {
			return nil, fmt.Errorf("encode png: %w", err)
		}
		return out.Bytes(), nil
	case "image/webp":
		return stripWebPMetadata(data)
	default:
		return nil, fmt.Errorf("unsupported avatar mime type %q", mime)
	}
}

// stripWebPMetadata removes EXIF and XMP metadata chunks from a RIFF/WEBP container
// and clears the corresponding VP8X feature flags without altering image bitstream chunks.
func stripWebPMetadata(data []byte) ([]byte, error) {
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return nil, errors.New("invalid webp header")
	}
	var body bytes.Buffer
	riffLen := uint32(4)
	for pos := 12; pos+8 <= len(data); {
		fourCC, sizeBytes := string(data[pos:pos+4]), data[pos+4:pos+8]
		size := binary.LittleEndian.Uint32(sizeBytes)
		payloadStart := pos + 8
		if uint64(payloadStart)+uint64(size) > uint64(len(data)) {
			return nil, errors.New("truncated webp chunk")
		}
		payloadEnd, pad := payloadStart+int(size), size&1
		pos = min(payloadEnd+int(pad), len(data))
		if fourCC == "EXIF" || fourCC == "XMP " {
			continue
		}
		payload := data[payloadStart:payloadEnd]
		if fourCC == "VP8X" && len(payload) >= 1 {
			payload = append([]byte(nil), payload...)
			payload[0] &^= 0x0c // clear XMP (bit 2) and EXIF (bit 3) flags
		}
		if uint64(riffLen)+8+uint64(size)+uint64(pad) > math.MaxUint32 {
			return nil, errors.New("webp payload exceeds uint32 RIFF size limit")
		}
		riffLen += 8 + size + pad
		body.WriteString(fourCC)
		body.Write(sizeBytes)
		body.Write(payload)
		if pad == 1 {
			body.WriteByte(0)
		}
	}
	if body.Len() == 0 {
		return nil, errors.New("webp contains no image chunks")
	}
	var out bytes.Buffer
	out.Grow(12 + body.Len())
	out.WriteString("RIFF")
	var riffSize [4]byte
	binary.LittleEndian.PutUint32(riffSize[:], riffLen)
	out.Write(riffSize[:])
	out.WriteString("WEBP")
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

func (s *server) registerAvatarRoutes(r *chi.Mux) {
	r.Post("/api/auth/me/avatar", s.handleUploadMyAvatar)
	r.Get("/api/users/{userId}/avatar", s.handleGetUserAvatar)
}

func (s *server) handleUploadMyAvatar(w http.ResponseWriter, r *http.Request) {
	// authCacheHeadersMiddleware already sets Cache-Control: private, no-store and Vary: Cookie.

	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		writeProblemError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if s.deps.DB == nil || s.deps.Queries == nil || s.deps.Storage == nil {
		writeProblemError(w, http.StatusServiceUnavailable, "avatar storage unavailable")
		return
	}

	if allowed, retrySec := s.avatarLimiter.allow(user.ID); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		writeProblemError(w, http.StatusTooManyRequests, "rate limit exceeded: please wait before uploading another avatar photo")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxAvatarUploadBytes+maxMultipartOverhead)
	mr, err := r.MultipartReader()
	if err != nil {
		writeProblemError(w, http.StatusBadRequest, "expected multipart/form-data upload with a \"file\" field")
		return
	}

	var (
		data      []byte
		foundFile bool
	)
	for {
		part, partErr := mr.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}
		if partErr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(partErr, &maxErr) {
				writeProblemError(w, http.StatusRequestEntityTooLarge, "profile photo exceeds 2 MiB limit")
				return
			}
			writeProblemError(w, http.StatusBadRequest, "malformed multipart upload")
			return
		}
		if part.FormName() != "file" {
			_, _ = io.Copy(io.Discard, part)
			_ = part.Close()
			continue
		}
		buf, readErr := io.ReadAll(io.LimitReader(part, maxAvatarUploadBytes+1))
		_ = part.Close()
		if readErr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(readErr, &maxErr) {
				writeProblemError(w, http.StatusRequestEntityTooLarge, "profile photo exceeds 2 MiB limit")
				return
			}
			log.Printf("read uploaded avatar failed: %s", truncateForLog(readErr.Error()))
			writeProblemError(w, http.StatusBadRequest, "failed to read uploaded file")
			return
		}
		data = buf
		foundFile = true
		break
	}

	if !foundFile {
		writeProblemError(w, http.StatusBadRequest, "missing multipart file field \"file\"")
		return
	}
	if len(data) == 0 {
		writeProblemError(w, http.StatusUnprocessableEntity, "uploaded file is empty")
		return
	}
	if len(data) > maxAvatarUploadBytes {
		writeProblemError(w, http.StatusRequestEntityTooLarge, "profile photo exceeds 2 MiB limit")
		return
	}

	sniffedMime, ext, imgStatus, imgErrMsg := validateImageBytes(data, maxAvatarDimension, maxAvatarPixels)
	if imgStatus != 0 {
		writeProblemError(w, imgStatus, imgErrMsg)
		return
	}

	cleanData, err := sanitizeAvatarImageBytes(sniffedMime, data)
	if err != nil {
		log.Printf("sanitize avatar image failed: %s", truncateForLog(err.Error()))
		writeProblemError(w, http.StatusUnprocessableEntity, "invalid or corrupt image data")
		return
	}
	if len(cleanData) == 0 || len(cleanData) > maxAvatarUploadBytes {
		writeProblemError(w, http.StatusRequestEntityTooLarge, "processed profile photo exceeds 2 MiB limit")
		return
	}

	if status, msg := s.checkAttachmentStorageCap(int64(len(cleanData))); status != 0 {
		writeProblemError(w, status, msg)
		return
	}
	if allowed, reason, retrySec := s.uploadQuota.allow(user.ID, int64(len(cleanData))); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		writeProblemError(w, http.StatusTooManyRequests, uploadQuotaMessage(reason))
		return
	}

	fileID := "avatar_" + db.NewID() + ext
	newURI, err := s.deps.Storage.Put(r.Context(), fileID, cleanData)
	if err != nil {
		log.Printf("store avatar failed: %s", truncateForLog(err.Error()))
		writeProblemError(w, http.StatusInternalServerError, "failed to store profile photo")
		return
	}

	var (
		updated sqlc.User
		oldURI  sql.NullString
	)
	err = s.runWriteTx(r.Context(), func(ctx context.Context, q *sqlc.Queries) error {
		current, getErr := q.GetUserByID(ctx, user.ID)
		if getErr != nil {
			return getErr
		}
		oldURI = current.AvatarUri
		row, updErr := q.UpdateUserAvatarPhoto(ctx, sqlc.UpdateUserAvatarPhotoParams{
			AvatarUri: sql.NullString{String: newURI, Valid: true},
			ID:        user.ID,
		})
		if updErr != nil {
			return updErr
		}
		updated = row
		return nil
	})
	if err != nil {
		if delErr := s.deps.Storage.Delete(context.Background(), newURI); delErr != nil {
			log.Printf("cleanup orphan avatar %q failed after DB error: %s", newURI, truncateForLog(delErr.Error()))
		}
		log.Printf("update avatar_uri failed: %s", truncateForLog(err.Error()))
		writeProblemError(w, http.StatusInternalServerError, "failed to save profile photo")
		return
	}

	if oldURI.Valid && oldURI.String != "" && oldURI.String != newURI {
		if delErr := s.deps.Storage.Delete(context.Background(), oldURI.String); delErr != nil && !errors.Is(delErr, storage.ErrNotFound) {
			log.Printf("cleanup previous avatar %q failed: %s", oldURI.String, truncateForLog(delErr.Error()))
		}
	}
	s.notifyUserGroupsChanged(r.Context(), user.ID)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(s.userDTO(updated)); err != nil {
		log.Printf("encode upload avatar response failed: %s", truncateForLog(err.Error()))
	}
}

func (s *server) handleGetUserAvatar(w http.ResponseWriter, r *http.Request) {
	// authCacheHeadersMiddleware already sets Cache-Control: private, no-store and Vary: Cookie;
	// 200 OK responses override Cache-Control below.

	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	if s.deps.Queries == nil || s.deps.Storage == nil {
		http.Error(w, "avatar storage unavailable", http.StatusServiceUnavailable)
		return
	}

	targetUserID := strings.TrimSpace(chi.URLParam(r, "userId"))
	if targetUserID == "" {
		http.Error(w, "invalid user id", http.StatusBadRequest)
		return
	}

	var (
		authStatus = http.StatusOK
		authMsg    string
		avatarURI  string
	)
	err := s.runReadTx(r.Context(), func(ctx context.Context, q *sqlc.Queries) error {
		if caller.ID != targetUserID {
			shares, shareErr := q.UsersShareGroup(ctx, sqlc.UsersShareGroupParams{
				UserID:   caller.ID,
				UserID_2: targetUserID,
			})
			if shareErr != nil {
				return shareErr
			}
			if !shares {
				authStatus = http.StatusForbidden
				authMsg = "forbidden"
				return nil
			}
		}

		target, userErr := q.GetUserByID(ctx, targetUserID)
		if userErr != nil {
			if errors.Is(userErr, sql.ErrNoRows) {
				authStatus = http.StatusNotFound
				authMsg = "avatar not found"
				return nil
			}
			return userErr
		}
		if !target.AvatarUri.Valid || strings.TrimSpace(target.AvatarUri.String) == "" {
			authStatus = http.StatusNotFound
			authMsg = "avatar not found"
			return nil
		}
		avatarURI = target.AvatarUri.String
		return nil
	})
	if err != nil {
		log.Printf("authorize user avatar failed: %s", truncateForLog(err.Error()))
		http.Error(w, "failed to authorize avatar", http.StatusInternalServerError)
		return
	}
	if authStatus != http.StatusOK {
		http.Error(w, authMsg, authStatus)
		return
	}

	rc, err := s.deps.Storage.Open(r.Context(), avatarURI)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			http.Error(w, "avatar not found", http.StatusNotFound)
			return
		}
		log.Printf("open user avatar failed: %s", truncateForLog(err.Error()))
		http.Error(w, "failed to read avatar", http.StatusInternalServerError)
		return
	}
	defer func() { _ = rc.Close() }()

	// Sniff actual bytes for Content-Type instead of trusting filename or client headers.
	var header [512]byte
	n, readErr := io.ReadFull(rc, header[:])
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		log.Printf("sniff user avatar failed: %s", truncateForLog(readErr.Error()))
		http.Error(w, "failed to read avatar", http.StatusInternalServerError)
		return
	}
	sniffed := http.DetectContentType(header[:n])
	switch sniffed {
	case "image/jpeg", "image/png", "image/webp":
	default:
		http.Error(w, "unsupported avatar format", http.StatusUnsupportedMediaType)
		return
	}

	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Header().Set("Content-Type", sniffed)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", "inline")
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, io.MultiReader(bytes.NewReader(header[:n]), rc)); err != nil {
		log.Printf("stream user avatar failed: %s", truncateForLog(err.Error()))
	}
}
