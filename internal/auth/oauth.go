package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// OAuthStateCookieName stores the short-lived CSRF state token for Google OAuth.
	OAuthStateCookieName = "splitledger_oauth_state"

	defaultGoogleAuthURL     = "https://accounts.google.com/o/oauth2/v2/auth"
	defaultGoogleTokenURL    = "https://oauth2.googleapis.com/token" //nolint:gosec // G101: public OAuth endpoint URL, not a credential
	defaultGoogleUserInfoURL = "https://openidconnect.googleapis.com/v1/userinfo"
	oauthCallbackPath        = "/api/auth/google/callback"
	oauthStateMaxAgeSeconds  = 600
	maxOAuthResponseBytes    = 1 << 20
)

var (
	// ErrInvalidOAuthState indicates a missing or mismatched OAuth CSRF state cookie.
	ErrInvalidOAuthState = errors.New("invalid oauth state")
	// ErrUnverifiedEmail indicates the Google account email is not verified.
	ErrUnverifiedEmail = errors.New("google account email is not verified")
	// ErrOAuthUpstream indicates an upstream error exchanging the code or fetching user info.
	ErrOAuthUpstream = errors.New("oauth upstream failure")
)

// GoogleIdentity holds the verified profile returned by Google OAuth.
type GoogleIdentity struct {
	Sub           string
	Email         string
	Name          string
	AvatarURL     string
	EmailVerified bool
}

// OAuthConfig configures Google OAuth2 authorization code sign-in.
type OAuthConfig struct {
	ClientID          string
	ClientSecret      string
	RedirectURL       string
	AuthURL           string
	TokenURL          string
	UserInfoURL       string
	ExchangeAndVerify func(ctx context.Context, code string) (GoogleIdentity, error)
}

// Configured reports whether Google OAuth has enough configuration to handle logins.
func (c OAuthConfig) Configured() bool {
	return (c.ClientID != "" && c.ClientSecret != "" && c.RedirectURL != "") || c.ExchangeAndVerify != nil
}

// AuthCodeURL constructs the Google authorization endpoint URL for state.
func (c OAuthConfig) AuthCodeURL(state string) string {
	authURL := c.AuthURL
	if authURL == "" {
		authURL = defaultGoogleAuthURL
	}
	u, err := url.Parse(authURL)
	if err != nil {
		return authURL
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", c.ClientID)
	q.Set("redirect_uri", c.RedirectURL)
	q.Set("scope", "openid email profile")
	q.Set("state", state)
	u.RawQuery = q.Encode()
	return u.String()
}

// ExchangeCode exchanges an authorization code and returns the verified GoogleIdentity.
func (c OAuthConfig) ExchangeCode(ctx context.Context, code string) (GoogleIdentity, error) {
	var (
		id  GoogleIdentity
		err error
	)
	if c.ExchangeAndVerify != nil {
		id, err = c.ExchangeAndVerify(ctx, code)
	} else {
		id, err = c.defaultExchangeAndVerify(ctx, code)
	}
	if err != nil {
		return GoogleIdentity{}, err
	}
	id.Sub = strings.TrimSpace(id.Sub)
	id.Email = strings.ToLower(strings.TrimSpace(id.Email))
	id.Name = strings.TrimSpace(id.Name)
	id.AvatarURL = strings.TrimSpace(id.AvatarURL)
	if id.Sub == "" || id.Email == "" {
		return GoogleIdentity{}, ErrOAuthUpstream
	}
	if !id.EmailVerified {
		return GoogleIdentity{}, ErrUnverifiedEmail
	}
	return id, nil
}

func (c OAuthConfig) defaultExchangeAndVerify(ctx context.Context, code string) (GoogleIdentity, error) {
	tokenURL := c.TokenURL
	if tokenURL == "" {
		tokenURL = defaultGoogleTokenURL
	}
	userInfoURL := c.UserInfoURL
	if userInfoURL == "" {
		userInfoURL = defaultGoogleUserInfoURL
	}

	client := &http.Client{Timeout: 10 * time.Second}

	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", c.ClientID)
	form.Set("client_secret", c.ClientSecret)
	form.Set("redirect_uri", c.RedirectURL)
	form.Set("grant_type", "authorization_code")

	tokenReq, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return GoogleIdentity{}, fmt.Errorf("%w: build token request", ErrOAuthUpstream)
	}
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	tokenResp, err := client.Do(tokenReq)
	if err != nil {
		return GoogleIdentity{}, fmt.Errorf("%w: token exchange request", ErrOAuthUpstream)
	}
	defer func() { _ = tokenResp.Body.Close() }()

	if tokenResp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(tokenResp.Body, maxOAuthResponseBytes))
		return GoogleIdentity{}, fmt.Errorf("%w: token endpoint returned %d", ErrOAuthUpstream, tokenResp.StatusCode)
	}

	var tokenPayload struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(tokenResp.Body, maxOAuthResponseBytes)).Decode(&tokenPayload); err != nil {
		return GoogleIdentity{}, fmt.Errorf("%w: decode token response", ErrOAuthUpstream)
	}
	if tokenPayload.AccessToken == "" {
		return GoogleIdentity{}, fmt.Errorf("%w: missing access token", ErrOAuthUpstream)
	}

	infoReq, err := http.NewRequestWithContext(ctx, http.MethodGet, userInfoURL, nil)
	if err != nil {
		return GoogleIdentity{}, fmt.Errorf("%w: build userinfo request", ErrOAuthUpstream)
	}
	infoReq.Header.Set("Authorization", "Bearer "+tokenPayload.AccessToken)

	infoResp, err := client.Do(infoReq)
	if err != nil {
		return GoogleIdentity{}, fmt.Errorf("%w: userinfo request", ErrOAuthUpstream)
	}
	defer func() { _ = infoResp.Body.Close() }()

	if infoResp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(infoResp.Body, maxOAuthResponseBytes))
		return GoogleIdentity{}, fmt.Errorf("%w: userinfo endpoint returned %d", ErrOAuthUpstream, infoResp.StatusCode)
	}

	var infoPayload struct {
		Sub           string `json:"sub"`
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		Name          string `json:"name"`
		Picture       string `json:"picture"`
	}
	if err := json.NewDecoder(io.LimitReader(infoResp.Body, maxOAuthResponseBytes)).Decode(&infoPayload); err != nil {
		return GoogleIdentity{}, fmt.Errorf("%w: decode userinfo response", ErrOAuthUpstream)
	}

	return GoogleIdentity{
		Sub:           infoPayload.Sub,
		Email:         infoPayload.Email,
		Name:          infoPayload.Name,
		AvatarURL:     infoPayload.Picture,
		EmailVerified: infoPayload.EmailVerified,
	}, nil
}

// RandomState generates 32 cryptographically random bytes encoded with base64url.
func RandomState() (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate oauth state: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf[:]), nil
}

// SetStateCookie writes the short-lived HttpOnly, SameSite=Lax OAuth state cookie.
func SetStateCookie(w http.ResponseWriter, state string, isProd bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     OAuthStateCookieName,
		Value:    state,
		Path:     oauthCallbackPath,
		MaxAge:   oauthStateMaxAgeSeconds,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isProd,
	})
}

// ValidateAndClearStateCookie clears the OAuth state cookie and verifies queryState in constant time.
func ValidateAndClearStateCookie(w http.ResponseWriter, r *http.Request, queryState string, isProd bool) error {
	http.SetCookie(w, &http.Cookie{
		Name:     OAuthStateCookieName,
		Value:    "",
		Path:     oauthCallbackPath,
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isProd,
	})

	cookie, err := r.Cookie(OAuthStateCookieName)
	if err != nil || cookie.Value == "" || queryState == "" {
		return ErrInvalidOAuthState
	}
	if subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(queryState)) != 1 {
		return ErrInvalidOAuthState
	}
	return nil
}
