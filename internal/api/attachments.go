package api

import (
	"database/sql"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/storage"
)

func (s *server) registerAttachmentRoutes(r *chi.Mux) {
	r.Get("/api/attachments/*", s.handleGetAttachment)
}

func (s *server) handleGetAttachment(w http.ResponseWriter, r *http.Request) {
	// Reject encoded/raw traversal attempts before any lookup or auth leak.
	escaped := strings.ToLower(r.URL.EscapedPath())
	if strings.Contains(escaped, "%2f") ||
		strings.Contains(escaped, "%5c") ||
		strings.Contains(escaped, "%00") ||
		strings.Contains(escaped, "..") {
		http.Error(w, "invalid attachment id", http.StatusBadRequest)
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/api/attachments/")
	if err := storage.ValidateAttachmentID(id); err != nil {
		http.Error(w, "invalid attachment id", http.StatusBadRequest)
		return
	}

	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	if s.deps.Queries == nil || s.deps.Storage == nil {
		http.Error(w, "attachment storage unavailable", http.StatusServiceUnavailable)
		return
	}

	uri, err := storage.LocalURI(id)
	if err != nil {
		http.Error(w, "invalid attachment id", http.StatusBadRequest)
		return
	}

	groupID, err := s.deps.Queries.GetExpenseGroupByReceiptURI(r.Context(), sql.NullString{String: uri, Valid: true})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "attachment not found", http.StatusNotFound)
			return
		}
		log.Printf("lookup attachment group failed: %v", err)
		http.Error(w, "failed to load attachment", http.StatusInternalServerError)
		return
	}

	isMember, err := s.deps.Queries.IsGroupMember(r.Context(), sqlc.IsGroupMemberParams{
		GroupID: groupID,
		UserID:  user.ID,
	})
	if err != nil {
		log.Printf("check attachment membership failed: %v", err)
		http.Error(w, "failed to authorize attachment", http.StatusInternalServerError)
		return
	}
	if !isMember {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	rc, err := s.deps.Storage.Open(r.Context(), uri)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			http.Error(w, "attachment not found", http.StatusNotFound)
			return
		}
		if errors.Is(err, storage.ErrInvalidID) || errors.Is(err, storage.ErrInvalidURI) {
			http.Error(w, "invalid attachment id", http.StatusBadRequest)
			return
		}
		log.Printf("open attachment failed: %v", err)
		http.Error(w, "failed to read attachment", http.StatusInternalServerError)
		return
	}
	defer func() { _ = rc.Close() }()

	contentType := storage.ContentTypeForExt(id)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=300")
	if contentType == "application/octet-stream" || contentType == "application/pdf" {
		w.Header().Set("Content-Disposition", `attachment; filename="`+id+`"`)
	}
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, rc); err != nil {
		log.Printf("stream attachment failed: %v", err)
	}
}
