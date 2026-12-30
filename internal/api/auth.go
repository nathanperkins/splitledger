package api

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/storage"
)

// UserDTO represents an authenticated or listed user returned by the API.
type UserDTO struct {
	ID             string `json:"id" doc:"Unique user identifier"`
	Email          string `json:"email" doc:"User email address"`
	Name           string `json:"name" doc:"Display name"`
	AvatarURL      string `json:"avatar_url" doc:"Google OAuth HTTPS avatar URL"`
	AvatarEmoji    string `json:"avatar_emoji" doc:"Custom avatar emoji"`
	AvatarColor    string `json:"avatar_color" doc:"Allowlisted avatar background color hex"`
	AvatarPhotoURL string `json:"avatar_photo_url" doc:"Authenticated URL for custom uploaded profile photo, if set"`
	VenmoHandle    string `json:"venmo_handle" doc:"Venmo handle without leading @"`
	IsStub         bool   `json:"is_stub" doc:"Whether this user is a non-loginable placeholder member"`
	IsAdmin        bool   `json:"is_admin" doc:"Whether this user is a global administrator"`
	CreatedAt      string `json:"created_at" doc:"Creation timestamp (RFC3339)"`
}

func userToDTO(u sqlc.User) UserDTO {
	return UserDTO{
		ID:             u.ID,
		Email:          u.Email,
		Name:           u.Name,
		AvatarURL:      sanitizeGoogleAvatarURL(u.AvatarUrl),
		AvatarEmoji:    u.AvatarEmoji,
		AvatarColor:    u.AvatarColor,
		AvatarPhotoURL: avatarPhotoURL(u.ID, u.AvatarUri),
		VenmoHandle:    u.VenmoHandle,
		IsStub:         u.IsStub == 1,
		CreatedAt:      u.CreatedAt,
	}
}

func (s *server) userDTO(u sqlc.User) UserDTO {
	dto := userToDTO(u)
	dto.IsAdmin = s.isAdminUser(&u)
	return dto
}

type authUserOutput struct {
	SetCookie string `header:"Set-Cookie" doc:"Session cookie header"`
	Body      UserDTO
}

type userOutput struct {
	Body UserDTO
}

type devUsersOutput struct {
	Body struct {
		Users []UserDTO `json:"users" doc:"Available users for development switching"`
	}
}

type devSwitchInput struct {
	Body struct {
		UserID string `json:"user_id,omitempty" doc:"Existing user ID to sign in as"`
		Email  string `json:"email,omitempty" doc:"Existing user email to sign in as"`
	}
}

type updateMeInput struct {
	Body struct {
		Name             *string `json:"name,omitempty" maxLength:"120" doc:"Updated display name"`
		VenmoHandle      *string `json:"venmo_handle,omitempty" maxLength:"64" doc:"Updated Venmo handle (empty string clears it)"`
		AvatarEmoji      *string `json:"avatar_emoji,omitempty" maxLength:"32" doc:"Custom avatar emoji (empty string clears it; setting a non-empty emoji clears any uploaded photo)"`
		AvatarColor      *string `json:"avatar_color,omitempty" maxLength:"32" doc:"Allowlisted avatar background color hex preset (empty string clears it)"`
		ClearAvatarPhoto *bool   `json:"clear_avatar_photo,omitempty" doc:"When true, removes the custom uploaded profile photo"`
	}
}

type logoutOutput struct {
	SetCookie string `header:"Set-Cookie" doc:"Clearing session cookie header"`
	Body      struct {
		OK bool `json:"ok"`
	}
}

type authSessionOutput struct {
	Body struct {
		Authenticated  bool     `json:"authenticated" doc:"Whether the caller has a valid session cookie"`
		User           *UserDTO `json:"user,omitempty" doc:"Authenticated user profile when signed in"`
		DevAuthEnabled bool     `json:"dev_auth_enabled" doc:"Whether the local dev user switcher is enabled"`
		OAuthEnabled   bool     `json:"oauth_enabled" doc:"Whether Google OAuth login is configured"`
		MCPEnabled     bool     `json:"mcp_enabled" doc:"Whether the remote MCP server is enabled"`
		MCPURL         string   `json:"mcp_url,omitempty" doc:"Remote MCP endpoint URL when MCP is enabled"`
	}
}

func (s *server) registerAuthRoutes(r *chi.Mux, humaAPI huma.API) {
	r.Get("/api/auth/google/login", s.handleGoogleLogin)
	r.Get("/api/auth/google/callback", s.handleGoogleCallback)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-auth-session",
		Method:      http.MethodGet,
		Path:        "/api/auth/session",
		Summary:     "Get auth session status",
		Description: "Returns current authentication status and enabled login methods without emitting 401/403 when signed out.",
		Tags:        []string{"Auth"},
	}, s.handleGetSession)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "dev-switch-user",
		Method:      http.MethodPost,
		Path:        "/api/auth/dev-switch",
		Summary:     "Switch active dev user",
		Description: "Signs in as an existing user when DEV_AUTH=true and ENV is not production.",
		Tags:        []string{"Auth"},
	}, s.handleDevSwitch)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "list-dev-users",
		Method:      http.MethodGet,
		Path:        "/api/auth/dev-users",
		Summary:     "List dev users",
		Description: "Lists existing users available for the dev user switcher.",
		Tags:        []string{"Auth"},
	}, s.handleListDevUsers)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-me",
		Method:      http.MethodGet,
		Path:        "/api/auth/me",
		Summary:     "Get current user",
		Description: "Returns the authenticated user's profile.",
		Tags:        []string{"Auth"},
	}, s.handleGetMe)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "update-me",
		Method:      http.MethodPatch,
		Path:        "/api/auth/me",
		Summary:     "Update current user profile",
		Description: "Updates the authenticated user's display name and/or Venmo handle.",
		Tags:        []string{"Auth"},
	}, s.handleUpdateMe)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "logout",
		Method:      http.MethodPost,
		Path:        "/api/auth/logout",
		Summary:     "Log out",
		Description: "Clears the session cookie.",
		Tags:        []string{"Auth"},
	}, s.handleLogout)
}

func (s *server) handleGoogleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.deps.OAuth.Configured() {
		http.Error(w, "Google OAuth is not configured", http.StatusServiceUnavailable)
		return
	}
	state, err := auth.RandomState()
	if err != nil {
		log.Printf("generate oauth state: %v", err)
		http.Error(w, "failed to initialize sign-in", http.StatusInternalServerError)
		return
	}
	auth.SetStateCookie(w, state, s.isProd)
	http.Redirect(w, r, s.deps.OAuth.AuthCodeURL(state), http.StatusFound)
}

func (s *server) handleGoogleCallback(w http.ResponseWriter, r *http.Request) {
	if !s.deps.OAuth.Configured() || s.deps.Queries == nil || s.deps.Sessions == nil {
		http.Error(w, "Google OAuth is not configured", http.StatusServiceUnavailable)
		return
	}

	queryState := r.URL.Query().Get("state")
	if err := auth.ValidateAndClearStateCookie(w, r, queryState, s.isProd); err != nil {
		http.Error(w, "invalid OAuth state", http.StatusBadRequest)
		return
	}

	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		http.Error(w, "missing authorization code", http.StatusBadRequest)
		return
	}

	identity, err := s.deps.OAuth.ExchangeCode(r.Context(), code)
	if err != nil {
		if errors.Is(err, auth.ErrUnverifiedEmail) {
			http.Error(w, "Google account email must be verified", http.StatusUnauthorized)
			return
		}
		log.Printf("oauth callback exchange failed: %v", err)
		http.Error(w, "Google sign-in failed", http.StatusBadGateway)
		return
	}

	if !s.isEmailAllowed(identity.Email) {
		log.Printf("oauth callback rejected: email not in ALLOWED_EMAILS")
		http.Error(w, "email is not allowed to sign in", http.StatusForbidden)
		return
	}

	user, err := s.upsertGoogleUser(r.Context(), identity)
	if err != nil {
		if errors.Is(err, errAccountConflict) {
			http.Error(w, "account is already linked to another Google identity", http.StatusConflict)
			return
		}
		log.Printf("upsert google user failed: %v", err)
		http.Error(w, "failed to complete sign-in", http.StatusInternalServerError)
		return
	}

	if err := s.deps.Sessions.SetCookie(w, user.ID); err != nil {
		log.Printf("set session cookie failed: %v", err)
		http.Error(w, "failed to create session", http.StatusInternalServerError)
		return
	}
	if s.deps.MCPEnabled {
		if pendingCookie, err := r.Cookie(auth.OAuthPendingCookieName); err == nil {
			auth.ClearPendingAuthCookie(w, s.isProd)
			if pendingID, verr := s.deps.Sessions.VerifyPendingAuth(pendingCookie.Value); verr == nil {
				http.Redirect(w, r, "/oauth/authorize?pending="+url.QueryEscape(pendingID), http.StatusFound)
				return
			}
		}
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

func (s *server) isEmailAllowed(email string) bool {
	if len(s.allowedEmails) == 0 {
		return true
	}
	_, ok := s.allowedEmails[strings.ToLower(strings.TrimSpace(email))]
	return ok
}

var errAccountConflict = errors.New("google sub mismatch for existing email")

func (s *server) upsertGoogleUser(ctx context.Context, identity auth.GoogleIdentity) (sqlc.User, error) {
	sub := sql.NullString{String: identity.Sub, Valid: true}
	googleAvatarURL := sanitizeGoogleAvatarURL(identity.AvatarURL)

	user, err := s.deps.Queries.GetUserByGoogleSub(ctx, sub)
	if err == nil {
		if user.IsStub == 1 {
			return sqlc.User{}, errAccountConflict
		}
		hasCustomAvatar := (user.AvatarUri.Valid && strings.TrimSpace(user.AvatarUri.String) != "") || user.AvatarEmoji != ""
		if !hasCustomAvatar && googleAvatarURL != "" && user.AvatarUrl != googleAvatarURL {
			if refreshed, updateErr := s.deps.Queries.UpdateUserGoogleAvatarIfUnset(ctx, sqlc.UpdateUserGoogleAvatarIfUnsetParams{
				AvatarUrl: googleAvatarURL,
				ID:        user.ID,
			}); updateErr == nil {
				return refreshed, nil
			}
		}
		return user, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return sqlc.User{}, err
	}

	// Safe to match and link by email strictly because ExchangeCode verified EmailVerified == true.
	existing, err := s.deps.Queries.GetUserByEmail(ctx, identity.Email)
	if err == nil {
		if existing.IsStub == 1 {
			return sqlc.User{}, errAccountConflict
		}
		if existing.GoogleSub.Valid && existing.GoogleSub.String != "" && existing.GoogleSub.String != identity.Sub {
			return sqlc.User{}, errAccountConflict
		}
		linked, linkErr := s.deps.Queries.UpdateUserGoogleLink(ctx, sqlc.UpdateUserGoogleLinkParams{
			GoogleSub: sub,
			Name:      identity.Name,
			AvatarUrl: googleAvatarURL,
			ID:        existing.ID,
		})
		if linkErr != nil {
			if errors.Is(linkErr, sql.ErrNoRows) || isSQLiteUniqueConstraintError(linkErr) {
				return sqlc.User{}, errAccountConflict
			}
			return sqlc.User{}, linkErr
		}
		return linked, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return sqlc.User{}, err
	}

	name := identity.Name
	if name == "" {
		localPart, _, _ := strings.Cut(identity.Email, "@")
		name = localPart
	}
	created, err := s.deps.Queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID:          db.NewID(),
		Email:       identity.Email,
		Name:        name,
		AvatarUrl:   googleAvatarURL,
		VenmoHandle: "",
		GoogleSub:   sub,
		CreatedAt:   db.NowRFC3339(),
	})
	if err != nil {
		if isSQLiteUniqueConstraintError(err) {
			return sqlc.User{}, errAccountConflict
		}
		return sqlc.User{}, err
	}
	return created, nil
}

func (s *server) handleDevSwitch(ctx context.Context, in *devSwitchInput) (*authUserOutput, error) {
	if !s.devAuthEnabled {
		return nil, huma.Error403Forbidden("dev user switcher is disabled")
	}
	if s.deps.Queries == nil || s.deps.Sessions == nil {
		return nil, huma.Error503ServiceUnavailable("database or session manager unavailable")
	}

	userID := strings.TrimSpace(in.Body.UserID)
	email := strings.ToLower(strings.TrimSpace(in.Body.Email))
	if userID == "" && email == "" {
		return nil, huma.Error400BadRequest("user_id or email is required")
	}

	var (
		user sqlc.User
		err  error
	)
	if userID != "" {
		user, err = s.deps.Queries.GetUserByID(ctx, userID)
	} else {
		user, err = s.deps.Queries.GetUserByEmail(ctx, email)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, huma.Error404NotFound("user not found")
		}
		log.Printf("dev switch lookup failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to look up user")
	}
	if user.IsStub == 1 {
		return nil, huma.Error403Forbidden("placeholder members cannot sign in")
	}

	token, err := s.deps.Sessions.Sign(user.ID)
	if err != nil {
		log.Printf("dev switch sign session failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to create session")
	}

	return &authUserOutput{
		SetCookie: s.deps.Sessions.BuildCookie(token).String(),
		Body:      s.userDTO(user),
	}, nil
}

func (s *server) handleListDevUsers(ctx context.Context, _ *struct{}) (*devUsersOutput, error) {
	if !s.devAuthEnabled {
		return nil, huma.Error403Forbidden("dev user switcher is disabled")
	}
	if s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	users, err := s.deps.Queries.ListNonStubUsers(ctx)
	if err != nil {
		log.Printf("list dev users failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to list users")
	}

	out := &devUsersOutput{}
	out.Body.Users = make([]UserDTO, 0, len(users))
	for _, u := range users {
		out.Body.Users = append(out.Body.Users, s.userDTO(u))
	}
	return out, nil
}

func (s *server) handleGetSession(ctx context.Context, _ *struct{}) (*authSessionOutput, error) {
	out := &authSessionOutput{}
	out.Body.DevAuthEnabled = s.devAuthEnabled
	out.Body.OAuthEnabled = s.deps.OAuth.Configured()
	out.Body.MCPEnabled = s.deps.MCPEnabled
	if s.deps.MCPEnabled && s.publicURL != "" {
		out.Body.MCPURL = s.publicURL + "/mcp"
	}
	if user, ok := auth.UserFromContext(ctx); ok {
		dto := s.userDTO(*user)
		out.Body.Authenticated = true
		out.Body.User = &dto
	}
	return out, nil
}

func (s *server) handleGetMe(ctx context.Context, _ *struct{}) (*userOutput, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	return &userOutput{Body: s.userDTO(*user)}, nil
}

func (s *server) handleUpdateMe(ctx context.Context, in *updateMeInput) (*userOutput, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	var (
		validatedName  *string
		validatedVenmo *string
		validatedEmoji *string
		validatedColor *string
	)
	if in.Body.Name != nil {
		trimmed := strings.TrimSpace(*in.Body.Name)
		if trimmed == "" {
			return nil, huma.Error422UnprocessableEntity("name must not be empty")
		}
		validatedName = &trimmed
	}
	if in.Body.VenmoHandle != nil {
		trimmed := strings.TrimSpace(*in.Body.VenmoHandle)
		if trimmed == "" {
			empty := ""
			validatedVenmo = &empty
		} else {
			links, err := ledger.BuildVenmoLinks(trimmed, 100, "")
			if err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			h := links.Handle
			validatedVenmo = &h
		}
	}
	clearPhoto := in.Body.ClearAvatarPhoto != nil && *in.Body.ClearAvatarPhoto
	if in.Body.AvatarEmoji != nil {
		validated, err := validateAvatarEmoji(*in.Body.AvatarEmoji)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		validatedEmoji = &validated
		if validated != "" {
			clearPhoto = true
		}
	}
	if in.Body.AvatarColor != nil {
		validated, err := validateAvatarColor(*in.Body.AvatarColor)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		validatedColor = &validated
	}

	var (
		updated      sqlc.User
		deleteOldURI string
	)
	err := s.runWriteTx(ctx, func(txCtx context.Context, q *sqlc.Queries) error {
		current, getErr := q.GetUserByID(txCtx, user.ID)
		if getErr != nil {
			return getErr
		}
		name := current.Name
		if validatedName != nil {
			name = *validatedName
		}
		venmoHandle := current.VenmoHandle
		if validatedVenmo != nil {
			venmoHandle = *validatedVenmo
		}
		avatarEmoji := current.AvatarEmoji
		if validatedEmoji != nil {
			avatarEmoji = *validatedEmoji
		}
		avatarColor := current.AvatarColor
		if validatedColor != nil {
			avatarColor = *validatedColor
		}
		avatarURI := current.AvatarUri
		if clearPhoto {
			if current.AvatarUri.Valid && strings.TrimSpace(current.AvatarUri.String) != "" {
				deleteOldURI = current.AvatarUri.String
			}
			avatarURI = sql.NullString{}
		}

		row, updErr := q.UpdateUserProfile(txCtx, sqlc.UpdateUserProfileParams{
			Name:        name,
			VenmoHandle: venmoHandle,
			AvatarEmoji: avatarEmoji,
			AvatarColor: avatarColor,
			AvatarUri:   avatarURI,
			ID:          user.ID,
		})
		if updErr != nil {
			return updErr
		}
		updated = row
		return nil
	})
	if err != nil {
		log.Printf("update profile failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to update profile")
	}

	if deleteOldURI != "" && s.deps.Storage != nil {
		if delErr := s.deps.Storage.Delete(context.Background(), deleteOldURI); delErr != nil && !errors.Is(delErr, storage.ErrNotFound) {
			log.Printf("cleanup cleared avatar %q failed: %s", deleteOldURI, truncateForLog(delErr.Error()))
		}
	}
	s.notifyUserGroupsChanged(ctx, updated.ID)
	return &userOutput{Body: s.userDTO(updated)}, nil
}

func (s *server) handleLogout(_ context.Context, _ *struct{}) (*logoutOutput, error) {
	var setCookie string
	if s.deps.Sessions != nil {
		setCookie = s.deps.Sessions.BuildClearCookie().String()
	} else {
		sm := &http.Cookie{
			Name:     auth.SessionCookieName,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   s.isProd,
		}
		setCookie = sm.String()
	}

	out := &logoutOutput{SetCookie: setCookie}
	out.Body.OK = true
	return out, nil
}
