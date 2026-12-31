package api

import (
	"context"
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
	// authCacheHeadersMiddleware already sets Cache-Control: private, no-store and Vary: Cookie.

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

	var (
		authStatus = http.StatusOK
		authMsg    string
	)
	err = s.runReadTx(r.Context(), func(ctx context.Context, q *sqlc.Queries) error {
		var (
			groupID   string
			isDeleted bool
		)
		expRow, expErr := q.GetExpenseByReceiptURI(ctx, sql.NullString{String: uri, Valid: true})
		if expErr == nil {
			groupID = expRow.GroupID
			isDeleted = expRow.DeletedAt.Valid
		} else if errors.Is(expErr, sql.ErrNoRows) {
			eaRow, eaErr := q.GetExpenseByAttachmentURI(ctx, uri)
			if eaErr == nil {
				groupID = eaRow.GroupID
				isDeleted = eaRow.DeletedAt.Valid
			} else if errors.Is(eaErr, sql.ErrNoRows) {
				refRow, refErr := q.GetRefundByReceiptURI(ctx, sql.NullString{String: uri, Valid: true})
				if refErr == nil {
					groupID = refRow.GroupID
					isDeleted = refRow.DeletedAt.Valid
				} else if errors.Is(refErr, sql.ErrNoRows) {
					raRow, raErr := q.GetRefundByAttachmentURI(ctx, uri)
					if raErr == nil {
						groupID = raRow.GroupID
						isDeleted = raRow.DeletedAt.Valid
					} else if errors.Is(raErr, sql.ErrNoRows) {
						att, attErr := q.GetAttachmentByURI(ctx, uri)
						if attErr != nil {
							if errors.Is(attErr, sql.ErrNoRows) {
								authStatus = http.StatusNotFound
								authMsg = "attachment not found"
								return nil
							}
							return attErr
						}
						groupID = att.GroupID
					} else {
						return raErr
					}
				} else {
					return refErr
				}
			} else {
				return eaErr
			}
		} else {
			return expErr
		}

		// Always check membership before revealing whether a referenced expense is soft-deleted.
		isMember, memErr := q.IsGroupMember(ctx, sqlc.IsGroupMemberParams{
			GroupID: groupID,
			UserID:  user.ID,
		})
		if memErr != nil {
			return memErr
		}
		if !isMember {
			authStatus = http.StatusForbidden
			authMsg = "forbidden"
			return nil
		}
		if isDeleted {
			authStatus = http.StatusNotFound
			authMsg = "attachment not found"
			return nil
		}
		return nil
	})
	if err != nil {
		log.Printf("authorize attachment failed: %v", err)
		http.Error(w, "failed to authorize attachment", http.StatusInternalServerError)
		return
	}
	if authStatus != http.StatusOK {
		http.Error(w, authMsg, authStatus)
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
	if contentType == "application/octet-stream" || contentType == "application/pdf" {
		w.Header().Set("Content-Disposition", `attachment; filename="`+id+`"`)
	} else {
		w.Header().Set("Content-Disposition", `inline; filename="`+id+`"`)
	}
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, rc); err != nil {
		log.Printf("stream attachment failed: %v", err)
	}
}
