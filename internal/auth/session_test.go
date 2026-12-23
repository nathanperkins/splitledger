package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSessionManagerSignVerifyAndExpiry(t *testing.T) {
	sm, err := NewSessionManager([]byte("dev-secret"), false)
	if err != nil {
		t.Fatalf("new session manager: %v", err)
	}

	baseTime := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	sm.now = func() time.Time { return baseTime }

	token, err := sm.Sign("user-123")
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	uid, err := sm.Verify(token)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if uid != "user-123" {
		t.Fatalf("uid = %q, want user-123", uid)
	}

	// Tampered payload rejected.
	parts := strings.SplitN(token, ".", 2)
	if _, err := sm.Verify(parts[0] + "A." + parts[1]); err == nil {
		t.Fatal("expected tampered payload to fail verification")
	}
	// Tampered signature rejected.
	if _, err := sm.Verify(parts[0] + "." + parts[1] + "A"); err == nil {
		t.Fatal("expected tampered signature to fail verification")
	}

	// Expired session rejected.
	sm.now = func() time.Time { return baseTime.Add(SessionTTL + time.Second) }
	if _, err := sm.Verify(token); err == nil {
		t.Fatal("expected expired token to fail verification")
	}
}

func TestSessionManagerProductionRules(t *testing.T) {
	if _, err := NewSessionManager([]byte("short-secret"), true); err == nil {
		t.Fatal("expected production manager to reject <32 byte secret")
	}
	if _, err := NewSessionManager([]byte("   short-secret                  "), true); err == nil {
		t.Fatal("expected production manager to reject whitespace-padded short secret")
	}
	if _, err := NewSessionManager([]byte("   \t\n   "), false); err == nil {
		t.Fatal("expected whitespace-only secret to be rejected")
	}
	if _, err := NewSessionManager(nil, false); err == nil {
		t.Fatal("expected empty secret to be rejected")
	}

	prodSecret := []byte("0123456789abcdef0123456789abcdef")
	sm, err := NewSessionManager(prodSecret, true)
	if err != nil {
		t.Fatalf("new prod session manager: %v", err)
	}
	cookie := sm.BuildCookie("tok")
	if !cookie.HttpOnly {
		t.Error("expected HttpOnly=true")
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("expected SameSite=Lax, got %v", cookie.SameSite)
	}
	if !cookie.Secure {
		t.Error("expected Secure=true in production")
	}
}

func TestOAuthStateCookieValidationAndClear(t *testing.T) {
	state, err := RandomState()
	if err != nil {
		t.Fatalf("random state: %v", err)
	}

	setRec := httptest.NewRecorder()
	SetStateCookie(setRec, state, true)
	cookies := setRec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected 1 state cookie, got %d", len(cookies))
	}
	sc := cookies[0]
	if !sc.HttpOnly || !sc.Secure || sc.SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected state cookie attributes: %+v", sc)
	}

	// Valid match clears cookie and succeeds.
	req := httptest.NewRequest(http.MethodGet, "/api/auth/google/callback?state="+state, nil)
	req.AddCookie(sc)
	rec := httptest.NewRecorder()
	if err := ValidateAndClearStateCookie(rec, req, state, true); err != nil {
		t.Fatalf("expected valid state cookie match, got %v", err)
	}
	cleared := rec.Result().Cookies()
	if len(cleared) != 1 || cleared[0].MaxAge != -1 {
		t.Fatalf("expected clearing cookie with MaxAge=-1, got %+v", cleared)
	}

	// Mismatched state fails and still clears cookie.
	badRec := httptest.NewRecorder()
	if err := ValidateAndClearStateCookie(badRec, req, "wrong-state", true); err == nil {
		t.Fatal("expected mismatched state to fail")
	}
	badCleared := badRec.Result().Cookies()
	if len(badCleared) != 1 || badCleared[0].MaxAge != -1 {
		t.Fatalf("expected clearing cookie on mismatch, got %+v", badCleared)
	}
}
