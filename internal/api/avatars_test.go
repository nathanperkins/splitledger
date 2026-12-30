package api_test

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
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/storage"
)

func uploadAvatarRequest(t *testing.T, h *testHarness, cookie *http.Cookie, filename, contentType string, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	hdr := make(map[string][]string)
	hdr["Content-Disposition"] = []string{`form-data; name="file"; filename="` + filename + `"`}
	if contentType != "" {
		hdr["Content-Type"] = []string{contentType}
	}
	part, err := mw.CreatePart(hdr)
	if err != nil {
		t.Fatalf("create multipart part: %v", err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatalf("write multipart data: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/auth/me/avatar", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func makeJPEGWithEXIF(base []byte, secret string) []byte {
	// Insert an APP1 (0xFF 0xE1) EXIF segment immediately after the SOI (0xFF 0xD8) marker.
	payload := append([]byte("Exif\x00\x00"), []byte(secret)...)
	seg := make([]byte, 4+len(payload))
	seg[0] = 0xFF
	seg[1] = 0xE1
	binary.BigEndian.PutUint16(seg[2:4], uint16(2+len(payload)))
	copy(seg[4:], payload)

	out := make([]byte, 0, len(base)+len(seg))
	out = append(out, base[:2]...)
	out = append(out, seg...)
	out = append(out, base[2:]...)
	return out
}

func makeWebPWithEXIFAndXMP(secret string) []byte {
	var body bytes.Buffer
	// VP8X chunk (10 bytes): flags byte has EXIF (0x08) and XMP (0x04) set; 2x2 canvas.
	body.WriteString("VP8X")
	var sz [4]byte
	binary.LittleEndian.PutUint32(sz[:], 10)
	body.Write(sz[:])
	vp8x := make([]byte, 10)
	vp8x[0] = 0x0c // EXIF | XMP
	vp8x[4] = 1    // width-1 = 1
	vp8x[7] = 1    // height-1 = 1
	body.Write(vp8x)

	// VP8L chunk (6 bytes) copied from sampleWebP.
	body.Write(sampleWebP[12:26])

	// EXIF chunk containing secret GPS marker.
	exif := []byte("GPS:" + secret)
	body.WriteString("EXIF")
	binary.LittleEndian.PutUint32(sz[:], uint32(len(exif)))
	body.Write(sz[:])
	body.Write(exif)
	if len(exif)&1 == 1 {
		body.WriteByte(0)
	}

	// XMP chunk containing secret marker.
	xmp := []byte("<xmp>" + secret + "</xmp>")
	body.WriteString("XMP ")
	binary.LittleEndian.PutUint32(sz[:], uint32(len(xmp)))
	body.Write(sz[:])
	body.Write(xmp)
	if len(xmp)&1 == 1 {
		body.WriteByte(0)
	}

	var out bytes.Buffer
	out.WriteString("RIFF")
	binary.LittleEndian.PutUint32(sz[:], uint32(4+body.Len()))
	out.Write(sz[:])
	out.WriteString("WEBP")
	out.Write(body.Bytes())
	return out.Bytes()
}

func TestAvatarUploadFormatsStripMetadataReplaceAndClear(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)

	// Unauthenticated upload returns 401 with private no-store cache headers.
	unauthRec := uploadAvatarRequest(t, h, nil, "a.png", "image/png", samplePNG)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth upload status = %d, want 401", unauthRec.Code)
	}
	if got := unauthRec.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("401 upload Cache-Control = %q, want private, no-store", got)
	}

	const exifSecret = "SECRET_GPS_37.7749_-122.4194"
	jpegWithEXIF := makeJPEGWithEXIF(sampleJPEG, exifSecret)
	webpWithEXIF := makeWebPWithEXIFAndXMP(exifSecret)

	var prevURI string
	for _, tc := range []struct {
		name     string
		filename string
		mime     string
		data     []byte
		wantType string
		noSubstr string
	}{
		{"jpeg_strips_exif", "avatar.jpg", "image/jpeg", jpegWithEXIF, "image/jpeg", exifSecret},
		{"png_sniffed", "avatar.png", "text/plain", samplePNG, "image/png", ""},
		{"webp_strips_exif_xmp", "avatar.webp", "image/webp", webpWithEXIF, "image/webp", exifSecret},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := uploadAvatarRequest(t, h, alexCookie, tc.filename, tc.mime, tc.data)
			if rec.Code != http.StatusOK {
				t.Fatalf("upload %s status = %d body=%s", tc.name, rec.Code, rec.Body.String())
			}
			var dto api.UserDTO
			if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
				t.Fatalf("decode dto: %v", err)
			}
			if !strings.HasPrefix(dto.AvatarPhotoURL, "/api/users/"+h.alex.ID+"/avatar?v=") {
				t.Fatalf("unexpected avatar_photo_url: %q", dto.AvatarPhotoURL)
			}

			userRow, err := h.queries.GetUserByID(context.Background(), h.alex.ID)
			if err != nil {
				t.Fatalf("load user row: %v", err)
			}
			if !userRow.AvatarUri.Valid || userRow.AvatarUri.String == "" {
				t.Fatal("expected avatar_uri to be persisted")
			}
			if prevURI != "" {
				if _, err := h.store.Open(context.Background(), prevURI); !errors.Is(err, storage.ErrNotFound) {
					t.Fatalf("expected replaced avatar %q to be deleted, got err=%v", prevURI, err)
				}
			}
			prevURI = userRow.AvatarUri.String

			// GET serves bytes with sniffed Content-Type, CSP sandbox, nosniff, Vary: Cookie, and private caching.
			getReq := httptest.NewRequest(http.MethodGet, dto.AvatarPhotoURL, nil)
			getReq.AddCookie(alexCookie)
			getRec := httptest.NewRecorder()
			h.router.ServeHTTP(getRec, getReq)
			if getRec.Code != http.StatusOK {
				t.Fatalf("GET avatar status = %d body=%s", getRec.Code, getRec.Body.String())
			}
			if got := getRec.Header().Get("Content-Type"); got != tc.wantType {
				t.Fatalf("Content-Type = %q, want %q", got, tc.wantType)
			}
			if got := getRec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
			}
			if got := getRec.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
				t.Fatalf("CSP = %q, want default-src 'none'; sandbox", got)
			}
			if got := getRec.Header().Get("Cache-Control"); got != "private, max-age=300" {
				t.Fatalf("Cache-Control = %q, want private, max-age=300", got)
			}
			if !strings.Contains(getRec.Header().Get("Vary"), "Cookie") {
				t.Fatalf("expected Vary: Cookie, got %q", getRec.Header().Get("Vary"))
			}
			if tc.noSubstr != "" && bytes.Contains(getRec.Body.Bytes(), []byte(tc.noSubstr)) {
				t.Fatalf("expected metadata %q to be stripped from %s", tc.noSubstr, tc.name)
			}
			if tc.wantType == "image/jpeg" || tc.wantType == "image/png" {
				if _, format, err := image.DecodeConfig(bytes.NewReader(getRec.Body.Bytes())); err != nil {
					t.Fatalf("sanitized %s failed DecodeConfig: %v", tc.name, err)
				} else if !strings.Contains(tc.wantType, format) {
					t.Fatalf("decoded format = %q, want %s", format, tc.wantType)
				}
			}
			if tc.wantType == "image/webp" {
				// Confirm VP8X flags cleared EXIF (0x08) and XMP (0x04).
				body := getRec.Body.Bytes()
				if len(body) >= 21 && string(body[12:16]) == "VP8X" && body[20]&0x0c != 0 {
					t.Fatalf("expected VP8X EXIF/XMP bits cleared, got 0x%02x", body[20])
				}
			}
		})
	}

	// Clearing via PATCH /api/auth/me deletes the stored file and clears avatar_photo_url.
	clearRec := h.doJSON(t, http.MethodPatch, "/api/auth/me", map[string]any{
		"clear_avatar_photo": true,
	}, alexCookie)
	if clearRec.Code != http.StatusOK {
		t.Fatalf("clear photo status = %d body=%s", clearRec.Code, clearRec.Body.String())
	}
	var cleared api.UserDTO
	if err := json.Unmarshal(clearRec.Body.Bytes(), &cleared); err != nil {
		t.Fatalf("decode cleared dto: %v", err)
	}
	if cleared.AvatarPhotoURL != "" {
		t.Fatalf("expected empty avatar_photo_url after clear, got %q", cleared.AvatarPhotoURL)
	}
	if _, err := h.store.Open(context.Background(), prevURI); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("expected cleared avatar %q to be deleted, got err=%v", prevURI, err)
	}
}

func TestAvatarUploadValidationRejectsInvalidOversizedSVGAndRateLimit(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)

	// Fake image (plain text disguised as PNG).
	if rec := uploadAvatarRequest(t, h, alexCookie, "fake.png", "image/png", []byte("not really an image")); rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("fake image status = %d, want 415", rec.Code)
	}

	// SVG payload disguised as PNG -> 415.
	svgData := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	if rec := uploadAvatarRequest(t, h, alexCookie, "xss.svg", "image/svg+xml", svgData); rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("svg upload status = %d, want 415", rec.Code)
	}

	// Corrupt PNG header with valid PNG magic bytes -> 422.
	corruptPNG := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDRcorrupt")
	if rec := uploadAvatarRequest(t, h, alexCookie, "corrupt.png", "image/png", corruptPNG); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("corrupt PNG status = %d, want 422", rec.Code)
	}

	// Empty file -> 422.
	if rec := uploadAvatarRequest(t, h, alexCookie, "empty.png", "image/png", nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("empty file status = %d, want 422", rec.Code)
	}

	// Decompression bomb (> 4096px dimension) -> 422.
	bomb := makeBombWebP(5000, 5000)
	if rec := uploadAvatarRequest(t, h, alexCookie, "bomb.webp", "image/webp", bomb); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("oversized-dimension webp status = %d, want 422", rec.Code)
	}

	// Oversized file (> 2 MiB) -> 413.
	tooBig := make([]byte, (2<<20)+10)
	copy(tooBig, samplePNG)
	if rec := uploadAvatarRequest(t, h, alexCookie, "huge.png", "image/png", tooBig); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf(">2 MiB upload status = %d, want 413", rec.Code)
	}

	// Per-user rate limit (10/min): 11th request for Sam returns 429 with Retry-After.
	samCookie := h.sessionCookie(t, h.sam.ID)
	for i := 0; i < 10; i++ {
		if rec := uploadAvatarRequest(t, h, samCookie, "s.png", "image/png", samplePNG); rec.Code != http.StatusOK {
			t.Fatalf("sam upload #%d status = %d, want 200", i+1, rec.Code)
		}
	}
	rateLimited := uploadAvatarRequest(t, h, samCookie, "s.png", "image/png", samplePNG)
	if rateLimited.Code != http.StatusTooManyRequests {
		t.Fatalf("11th upload status = %d, want 429", rateLimited.Code)
	}
	if rateLimited.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 429 response")
	}
}

func TestAvatarProfileValidationSharedGroupAuthAndTamperedBlob(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	// Reject arbitrary CSS / non-allowlisted color preset.
	if rec := h.doJSON(t, http.MethodPatch, "/api/auth/me", map[string]any{
		"avatar_color": "#ff00ff;background:url(x)",
	}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid color status = %d, want 422 body=%s", rec.Code, rec.Body.String())
	}

	// Reject control characters in emoji.
	if rec := h.doJSON(t, http.MethodPatch, "/api/auth/me", map[string]any{
		"avatar_emoji": "🦊\x00",
	}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("control char emoji status = %d, want 422 body=%s", rec.Code, rec.Body.String())
	}

	// Reject bidi override format control (unicode.Cf) in emoji.
	if rec := h.doJSON(t, http.MethodPatch, "/api/auth/me", map[string]any{
		"avatar_emoji": "🦊\u202E",
	}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bidi override emoji status = %d, want 422 body=%s", rec.Code, rec.Body.String())
	}

	// Reject > 32 runes emoji.
	if rec := h.doJSON(t, http.MethodPatch, "/api/auth/me", map[string]any{
		"avatar_emoji": strings.Repeat("🦊", 33),
	}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf(">32 rune emoji status = %d, want 422 body=%s", rec.Code, rec.Body.String())
	}

	// Upload photo for Alex first.
	uploadRec := uploadAvatarRequest(t, h, alexCookie, "alex.png", "image/png", samplePNG)
	if uploadRec.Code != http.StatusOK {
		t.Fatalf("upload failed: %d %s", uploadRec.Code, uploadRec.Body.String())
	}
	alexRow, _ := h.queries.GetUserByID(context.Background(), h.alex.ID)
	uploadedURI := alexRow.AvatarUri.String

	// Updating name/venmo_handle alone preserves uploaded avatar_uri (atomic read-modify-write).
	nameRec := h.doJSON(t, http.MethodPatch, "/api/auth/me", map[string]any{
		"name": "Alex Updated",
	}, alexCookie)
	if nameRec.Code != http.StatusOK {
		t.Fatalf("update name status = %d body=%s", nameRec.Code, nameRec.Body.String())
	}
	var nameDTO api.UserDTO
	_ = json.Unmarshal(nameRec.Body.Bytes(), &nameDTO)
	if nameDTO.AvatarPhotoURL == "" || nameDTO.Name != "Alex Updated" {
		t.Fatalf("expected name update to preserve avatar photo, got %+v", nameDTO)
	}

	// Unauthenticated -> 401 with private, no-store and Vary: Cookie.
	req := httptest.NewRequest(http.MethodGet, "/api/users/"+h.alex.ID+"/avatar", nil)
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET status = %d, want 401", rec.Code)
	}
	if rec.Header().Get("Cache-Control") != "private, no-store" || !strings.Contains(rec.Header().Get("Vary"), "Cookie") {
		t.Fatalf("401 headers mismatch: cc=%q vary=%q", rec.Header().Get("Cache-Control"), rec.Header().Get("Vary"))
	}

	// Unrelated user (Jordan shares no group with Alex) -> 403 with private, no-store.
	req = httptest.NewRequest(http.MethodGet, "/api/users/"+h.alex.ID+"/avatar", nil)
	req.AddCookie(jordanCookie)
	rec = httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unrelated user GET status = %d, want 403", rec.Code)
	}
	if rec.Header().Get("Cache-Control") != "private, no-store" || !strings.Contains(rec.Header().Get("Vary"), "Cookie") {
		t.Fatalf("403 headers mismatch: cc=%q vary=%q", rec.Header().Get("Cache-Control"), rec.Header().Get("Vary"))
	}

	// Create a shared group for Alex and Sam.
	grpRec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
		"name":       "Household",
		"member_ids": []string{h.sam.ID},
	}, alexCookie)
	if grpRec.Code != http.StatusCreated {
		t.Fatalf("create group status = %d body=%s", grpRec.Code, grpRec.Body.String())
	}

	// Groupmate Sam can fetch Alex's uploaded avatar -> 200.
	req = httptest.NewRequest(http.MethodGet, "/api/users/"+h.alex.ID+"/avatar", nil)
	req.AddCookie(samCookie)
	rec = httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("groupmate GET status = %d, want 200", rec.Code)
	}

	// Authorized fetch for a member with no photo -> 404 with private, no-store.
	req = httptest.NewRequest(http.MethodGet, "/api/users/"+h.sam.ID+"/avatar", nil)
	req.AddCookie(alexCookie)
	rec = httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing photo GET status = %d, want 404", rec.Code)
	}
	if rec.Header().Get("Cache-Control") != "private, no-store" || !strings.Contains(rec.Header().Get("Vary"), "Cookie") {
		t.Fatalf("404 headers mismatch: cc=%q vary=%q", rec.Header().Get("Cache-Control"), rec.Header().Get("Vary"))
	}

	// Tampered SVG blob in storage must be rejected with 415 on GET.
	svgURI, err := h.store.Put(context.Background(), "avatar_tampered.png", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
	if err != nil {
		t.Fatalf("seed tampered blob: %v", err)
	}
	if _, err := h.queries.UpdateUserAvatarPhoto(context.Background(), sqlc.UpdateUserAvatarPhotoParams{
		AvatarUri: sql.NullString{String: svgURI, Valid: true},
		ID:        h.sam.ID,
	}); err != nil {
		t.Fatalf("point sam at tampered blob: %v", err)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/users/"+h.sam.ID+"/avatar", nil)
	req.AddCookie(alexCookie)
	rec = httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("tampered SVG blob GET status = %d, want 415", rec.Code)
	}

	// Setting an emoji + allowlisted color clears the uploaded photo cleanly and exposes both in GroupDetailDTO.
	patchRec := h.doJSON(t, http.MethodPatch, "/api/auth/me", map[string]any{
		"avatar_emoji": "🦊",
		"avatar_color": "#0F766E",
	}, alexCookie)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("patch emoji/color status = %d body=%s", patchRec.Code, patchRec.Body.String())
	}
	var patched api.UserDTO
	_ = json.Unmarshal(patchRec.Body.Bytes(), &patched)
	if patched.AvatarEmoji != "🦊" || patched.AvatarColor != "#0f766e" || patched.AvatarPhotoURL != "" {
		t.Fatalf("unexpected patched dto: %+v", patched)
	}
	if _, err := h.store.Open(context.Background(), uploadedURI); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("expected photo %q to be deleted after switching to emoji, got err=%v", uploadedURI, err)
	}

	var grpDetail api.GroupDetailDTO
	_ = json.Unmarshal(grpRec.Body.Bytes(), &grpDetail)
	getGrp := h.doJSON(t, http.MethodGet, "/api/groups/"+grpDetail.ID, nil, samCookie)
	if getGrp.Code != http.StatusOK {
		t.Fatalf("get group status = %d body=%s", getGrp.Code, getGrp.Body.String())
	}
	var refreshedGrp api.GroupDetailDTO
	_ = json.Unmarshal(getGrp.Body.Bytes(), &refreshedGrp)
	var foundAlex bool
	for _, m := range refreshedGrp.Members {
		if m.ID == h.alex.ID {
			foundAlex = true
			if m.AvatarEmoji != "🦊" || m.AvatarColor != "#0f766e" || m.AvatarPhotoURL != "" {
				t.Fatalf("group member avatar mismatch: %+v", m)
			}
		}
	}
	if !foundAlex {
		t.Fatal("Alex missing from group members")
	}
}

func TestGoogleOAuthAvatarAutoImportPreservationAndURLSanitization(t *testing.T) {
	ctx := context.Background()
	var currentIdentity auth.GoogleIdentity
	oauthCfg := auth.OAuthConfig{
		ExchangeAndVerify: func(_ context.Context, _ string) (auth.GoogleIdentity, error) {
			return currentIdentity, nil
		},
	}
	h := newTestHarness(t, "development", false, oauthCfg)

	doOAuthLogin := func(id auth.GoogleIdentity) *httptest.ResponseRecorder {
		currentIdentity = id
		loginReq := httptest.NewRequest(http.MethodGet, "/api/auth/google/login", nil)
		loginRec := httptest.NewRecorder()
		h.router.ServeHTTP(loginRec, loginReq)
		var stateCookie *http.Cookie
		for _, c := range loginRec.Result().Cookies() {
			if c.Name == auth.OAuthStateCookieName {
				stateCookie = c
			}
		}
		if stateCookie == nil {
			t.Fatal("missing oauth state cookie")
		}
		cbReq := httptest.NewRequest(http.MethodGet, "/api/auth/google/callback?code=ok&state="+stateCookie.Value, nil)
		cbReq.AddCookie(stateCookie)
		cbRec := httptest.NewRecorder()
		h.router.ServeHTTP(cbRec, cbReq)
		return cbRec
	}

	// 1. Existing user with custom emoji preserves emoji and does NOT auto-import Google picture.
	_, err := h.queries.UpdateUserProfile(ctx, sqlc.UpdateUserProfileParams{
		Name:        h.alex.Name,
		VenmoHandle: h.alex.VenmoHandle,
		AvatarEmoji: "🦊",
		AvatarColor: "#0f766e",
		AvatarUri:   sql.NullString{},
		ID:          h.alex.ID,
	})
	if err != nil {
		t.Fatalf("set custom emoji: %v", err)
	}
	cb := doOAuthLogin(auth.GoogleIdentity{
		Sub:           "sub-alex-1",
		Email:         h.alex.Email,
		Name:          "Alex",
		AvatarURL:     "https://lh3.googleusercontent.com/alex-google.png",
		EmailVerified: true,
	})
	if cb.Code != http.StatusFound {
		t.Fatalf("oauth callback status = %d body=%s", cb.Code, cb.Body.String())
	}
	alexAfter, _ := h.queries.GetUserByID(ctx, h.alex.ID)
	if alexAfter.AvatarEmoji != "🦊" || alexAfter.AvatarUrl != "" {
		t.Fatalf("expected custom emoji preserved and avatar_url unchanged, got emoji=%q url=%q", alexAfter.AvatarEmoji, alexAfter.AvatarUrl)
	}

	// 2. Existing user with NO custom avatar DOES auto-import valid https:// picture.
	cb = doOAuthLogin(auth.GoogleIdentity{
		Sub:           "sub-sam-1",
		Email:         h.sam.Email,
		Name:          "Sam",
		AvatarURL:     "https://lh3.googleusercontent.com/sam-google.png",
		EmailVerified: true,
	})
	if cb.Code != http.StatusFound {
		t.Fatalf("sam oauth callback status = %d body=%s", cb.Code, cb.Body.String())
	}
	samAfter, _ := h.queries.GetUserByID(ctx, h.sam.ID)
	if samAfter.AvatarUrl != "https://lh3.googleusercontent.com/sam-google.png" {
		t.Fatalf("expected Sam avatar_url imported, got %q", samAfter.AvatarUrl)
	}

	// 3. Reject insecure / malformed Google avatar URLs cleanly.
	for _, tc := range []struct {
		email string
		sub   string
		url   string
	}{
		{"httpuser@example.com", "sub-new-http", "http://insecure.example.com/p.png"},
		{"jsuser@example.com", "sub-new-js", "javascript:alert(1)"},
		{"datauser@example.com", "sub-new-data", "data:image/png;base64,abc"},
		{"userinfo@example.com", "sub-new-ui", "https://user:pass@example.com/p.png"},
		{"ctrluser@example.com", "sub-new-ctrl", "https://example.com/p.png\nX-Injected: 1"},
		{"wsuser@example.com", "sub-new-ws", "https://example.com/my photo.png"},
	} {
		cb = doOAuthLogin(auth.GoogleIdentity{
			Sub:           tc.sub,
			Email:         tc.email,
			Name:          "Test",
			AvatarURL:     tc.url,
			EmailVerified: true,
		})
		if cb.Code != http.StatusFound {
			t.Fatalf("oauth callback for %q status = %d body=%s", tc.url, cb.Code, cb.Body.String())
		}
		u, _ := h.queries.GetUserByEmail(ctx, tc.email)
		if u.AvatarUrl != "" {
			t.Fatalf("expected %q to be rejected, got %q", tc.url, u.AvatarUrl)
		}
	}

	// 4. Returning user with custom photo keeps custom photo on repeat OAuth login.
	samCookie := h.sessionCookie(t, h.sam.ID)
	if rec := uploadAvatarRequest(t, h, samCookie, "sam.png", "image/png", samplePNG); rec.Code != http.StatusOK {
		t.Fatalf("sam photo upload failed: %d", rec.Code)
	}
	cb = doOAuthLogin(auth.GoogleIdentity{
		Sub:           "sub-sam-1",
		Email:         h.sam.Email,
		Name:          "Sam",
		AvatarURL:     "https://lh3.googleusercontent.com/sam-google-v2.png",
		EmailVerified: true,
	})
	if cb.Code != http.StatusFound {
		t.Fatalf("repeat sam oauth callback status = %d", cb.Code)
	}
	samAfterRepeat, _ := h.queries.GetUserByID(ctx, h.sam.ID)
	if samAfterRepeat.AvatarUrl != "https://lh3.googleusercontent.com/sam-google.png" || !samAfterRepeat.AvatarUri.Valid {
		t.Fatalf("expected custom photo to prevent Google avatar overwrite, got url=%q uri=%v", samAfterRepeat.AvatarUrl, samAfterRepeat.AvatarUri)
	}
}
