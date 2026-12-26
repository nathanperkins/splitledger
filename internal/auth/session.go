package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	// SessionCookieName is the HTTP cookie carrying the signed session token.
	SessionCookieName = "splitledger_session"
	// SessionTTL defines how long signed sessions remain valid.
	SessionTTL = 30 * 24 * time.Hour

	minProdSecretBytes = 32
)

var (
	// ErrInvalidSession indicates a missing, malformed, tampered, or expired session cookie.
	ErrInvalidSession = errors.New("invalid session")
)

type sessionPayload struct {
	UserID string `json:"uid"`
	Exp    int64  `json:"exp"`
}

// SessionManager signs and verifies HMAC-SHA256 session cookies.
type SessionManager struct {
	secret []byte
	isProd bool
	now    func() time.Time
}

// NewSessionManager creates a SessionManager enforcing a strong secret in production.
func NewSessionManager(secret []byte, isProd bool) (*SessionManager, error) {
	trimmed := strings.TrimSpace(string(secret))
	if len(trimmed) == 0 {
		return nil, errors.New("session secret must not be empty")
	}
	if isProd && len(trimmed) < minProdSecretBytes {
		return nil, fmt.Errorf("production session secret must be at least %d bytes", minProdSecretBytes)
	}
	copied := make([]byte, len(secret))
	copy(copied, secret)
	return &SessionManager{
		secret: copied,
		isProd: isProd,
		now:    time.Now,
	}, nil
}

// IsProd reports whether cookies should carry the Secure attribute.
func (m *SessionManager) IsProd() bool {
	return m.isProd
}

// Sign returns a signed session token for userID valid for SessionTTL.
func (m *SessionManager) Sign(userID string) (string, error) {
	if strings.TrimSpace(userID) == "" {
		return "", errors.New("user id must not be empty")
	}
	payload := sessionPayload{
		UserID: userID,
		Exp:    m.now().UTC().Add(SessionTTL).Unix(),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal session payload: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	sig := m.mac(encoded)
	return encoded + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// Verify validates token's signature and expiration and returns the embedded user ID.
func (m *SessionManager) Verify(token string) (string, error) {
	encoded, encodedSig, ok := strings.Cut(token, ".")
	if !ok || encoded == "" || encodedSig == "" || strings.Contains(encodedSig, ".") {
		return "", ErrInvalidSession
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(encodedSig)
	if err != nil {
		return "", ErrInvalidSession
	}
	expectedSig := m.mac(encoded)
	if !hmac.Equal(gotSig, expectedSig) {
		return "", ErrInvalidSession
	}

	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", ErrInvalidSession
	}
	var payload sessionPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", ErrInvalidSession
	}
	if payload.UserID == "" || m.now().UTC().Unix() >= payload.Exp {
		return "", ErrInvalidSession
	}
	return payload.UserID, nil
}

// BuildCookie creates the HttpOnly, SameSite=Lax session cookie for token.
func (m *SessionManager) BuildCookie(token string) *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(SessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   m.isProd,
	}
}

// BuildClearCookie creates an expiring cookie that clears the session cookie in clients.
func (m *SessionManager) BuildClearCookie() *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   m.isProd,
	}
}

// SetCookie signs a session for userID and writes the session cookie header to w.
func (m *SessionManager) SetCookie(w http.ResponseWriter, userID string) error {
	token, err := m.Sign(userID)
	if err != nil {
		return err
	}
	http.SetCookie(w, m.BuildCookie(token))
	return nil
}

// ClearCookie writes a cookie expiration header to w.
func (m *SessionManager) ClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, m.BuildClearCookie())
}

// UserIDFromRequest extracts and verifies the session cookie from r.
func (m *SessionManager) UserIDFromRequest(r *http.Request) (string, error) {
	cookie, err := r.Cookie(SessionCookieName)
	if err != nil {
		return "", ErrInvalidSession
	}
	return m.Verify(cookie.Value)
}

func (m *SessionManager) mac(encoded string) []byte {
	h := hmac.New(sha256.New, m.secret)
	h.Write([]byte(encoded))
	return h.Sum(nil)
}

func (m *SessionManager) purposeMAC(purpose, encoded string) []byte {
	h := hmac.New(sha256.New, m.secret)
	h.Write([]byte(purpose))
	h.Write([]byte{0})
	h.Write([]byte(encoded))
	return h.Sum(nil)
}

func (m *SessionManager) signPurposePayload(purpose string, payload any) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal %s payload: %w", purpose, err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	sig := m.purposeMAC(purpose, encoded)
	return encoded + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (m *SessionManager) verifyPurposePayload(purpose, token string, out any) error {
	encoded, encodedSig, ok := strings.Cut(token, ".")
	if !ok || encoded == "" || encodedSig == "" || strings.Contains(encodedSig, ".") {
		return ErrInvalidSession
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(encodedSig)
	if err != nil {
		return ErrInvalidSession
	}
	expectedSig := m.purposeMAC(purpose, encoded)
	if !hmac.Equal(gotSig, expectedSig) {
		return ErrInvalidSession
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return ErrInvalidSession
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return ErrInvalidSession
	}
	return nil
}
