package api_test

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/genai"
	"google.golang.org/genai/interactions/models/apierrors"
	"google.golang.org/genai/interactions/models/components"
	"google.golang.org/genai/interactions/models/interactions"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/receipt"
	"github.com/nathanperkins/splitledger/internal/storage"
)

var (
	sampleJPEG []byte
	samplePNG  []byte
	sampleWebP []byte
)

func init() {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 250, G: 247, B: 242, A: 255})

	var jbuf bytes.Buffer
	if err := jpeg.Encode(&jbuf, img, &jpeg.Options{Quality: 85}); err != nil {
		panic(err)
	}
	sampleJPEG = jbuf.Bytes()

	var pbuf bytes.Buffer
	if err := png.Encode(&pbuf, img); err != nil {
		panic(err)
	}
	samplePNG = pbuf.Bytes()

	// Valid VP8L 2x2 lossless WebP header (signature 0x2f, width-1=1, height-1=1).
	sampleWebP = make([]byte, 26)
	copy(sampleWebP[0:4], "RIFF")
	binary.LittleEndian.PutUint32(sampleWebP[4:8], uint32(len(sampleWebP)-8))
	copy(sampleWebP[8:12], "WEBP")
	copy(sampleWebP[12:16], "VP8L")
	binary.LittleEndian.PutUint32(sampleWebP[16:20], 6)
	sampleWebP[20] = 0x2f
	bits := uint32(1) | (uint32(1) << 14) // 2x2
	binary.LittleEndian.PutUint32(sampleWebP[21:25], bits)
}

func makeBombWebP(w, h int) []byte {
	b := make([]byte, 30)
	copy(b[0:4], "RIFF")
	binary.LittleEndian.PutUint32(b[4:8], uint32(len(b)-8))
	copy(b[8:12], "WEBP")
	copy(b[12:16], "VP8X")
	binary.LittleEndian.PutUint32(b[16:20], 10)
	wm := uint32(w - 1)
	hm := uint32(h - 1)
	b[24], b[25], b[26] = byte(wm), byte(wm>>8), byte(wm>>16)
	b[27], b[28], b[29] = byte(hm), byte(hm>>8), byte(hm>>16)
	return b
}

type stubExtractor struct {
	res receipt.ExtractionResult
	err error
}

func (s stubExtractor) Extract(_ context.Context, _ receipt.ExtractRequest) (receipt.ExtractionResult, error) {
	return s.res, s.err
}

type failingStorage struct {
	inner       storage.Adapter
	putErr      error
	deleteCalls atomic.Int32
}

func (f *failingStorage) Put(ctx context.Context, id string, data []byte) (string, error) {
	if f.putErr != nil {
		return "", f.putErr
	}
	return f.inner.Put(ctx, id, data)
}

func (f *failingStorage) Open(ctx context.Context, uri string) (io.ReadCloser, error) {
	return f.inner.Open(ctx, uri)
}

func (f *failingStorage) Delete(ctx context.Context, uri string) error {
	f.deleteCalls.Add(1)
	return f.inner.Delete(ctx, uri)
}

func newReceiptTestHarnessWithStorage(t *testing.T, ext receipt.Extractor, adapter storage.Adapter) *testHarness {
	t.Helper()
	ctx := context.Background()

	sqlDB := api.OpenTestDB(t)

	local, err := storage.NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	t.Cleanup(func() { _ = local.Close() })

	store := adapter
	if store == nil {
		store = local
	}

	sessions, err := auth.NewSessionManager([]byte("0123456789abcdef0123456789abcdef"), false)
	if err != nil {
		t.Fatalf("new session manager: %v", err)
	}

	queries := sqlc.New(sqlDB)
	now := db.NowRFC3339()

	alex, err := queries.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_alex", Email: "alex@example.com", Name: "Alex", CreatedAt: now})
	if err != nil {
		t.Fatalf("seed alex: %v", err)
	}
	sam, err := queries.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_sam", Email: "sam@example.com", Name: "Sam", CreatedAt: now})
	if err != nil {
		t.Fatalf("seed sam: %v", err)
	}
	jordan, err := queries.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_jordan", Email: "jordan@example.com", Name: "Jordan", CreatedAt: now})
	if err != nil {
		t.Fatalf("seed jordan: %v", err)
	}

	r, _ := api.NewRouter(api.Deps{
		DB:       sqlDB,
		Queries:  queries,
		Sessions: sessions,
		Storage:  store,
		Receipts: ext,
		Env:      "development",
		DevAuth:  true,
	})
	return &testHarness{
		router:   r,
		db:       sqlDB,
		queries:  queries,
		sessions: sessions,
		store:    local,
		alex:     alex,
		sam:      sam,
		jordan:   jordan,
	}
}

func newReceiptTestHarness(t *testing.T, ext receipt.Extractor) *testHarness {
	return newReceiptTestHarnessWithStorage(t, ext, nil)
}

func doMultipartUploadWithFields(
	t *testing.T,
	h *testHarness,
	path, fieldName, filename, partContentType string,
	payload []byte,
	fields map[string]string,
	fieldsAfterFile bool,
	cookie *http.Cookie,
) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	writeFields := func() {
		for k, v := range fields {
			if err := mw.WriteField(k, v); err != nil {
				t.Fatalf("write multipart field %s: %v", k, err)
			}
		}
	}
	if !fieldsAfterFile {
		writeFields()
	}
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, fieldName, filename))
	if partContentType != "" {
		hdr.Set("Content-Type", partContentType)
	}
	part, err := mw.CreatePart(hdr)
	if err != nil {
		t.Fatalf("create multipart part: %v", err)
	}
	if _, err := part.Write(payload); err != nil {
		t.Fatalf("write multipart payload: %v", err)
	}
	if fieldsAfterFile {
		writeFields()
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func doMultipartUpload(
	t *testing.T,
	h *testHarness,
	path, fieldName, filename, partContentType string,
	payload []byte,
	cookie *http.Cookie,
) *httptest.ResponseRecorder {
	t.Helper()
	return doMultipartUploadWithFields(t, h, path, fieldName, filename, partContentType, payload, nil, false, cookie)
}

func assertPrivateNoStoreVary(t *testing.T, rec *httptest.ResponseRecorder, label string) {
	t.Helper()
	if cc := rec.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("%s Cache-Control = %q, want private, no-store", label, cc)
	}
	if !strings.Contains(strings.ToLower(rec.Header().Get("Vary")), "cookie") {
		t.Errorf("%s Vary = %q, want Cookie", label, rec.Header().Get("Vary"))
	}
}

func TestReceiptScanAuthMimeDimensionsBoundaryAndFormats(t *testing.T) {
	h := newReceiptTestHarness(t, nil)
	g := mustCreateGroup(t, h, "Household", []string{h.sam.Email}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	scanPath := fmt.Sprintf("/api/groups/%s/receipts/scan", g.ID)

	// Unauthenticated -> 401 problem+json + private no-store + Vary: Cookie.
	unauth := doMultipartUpload(t, h, scanPath, "file", "r.jpg", "image/jpeg", sampleJPEG, nil)
	if unauth.Code != http.StatusUnauthorized || !strings.Contains(unauth.Header().Get("Content-Type"), "application/problem+json") {
		t.Fatalf("unauth scan = %d ct=%q body=%s", unauth.Code, unauth.Header().Get("Content-Type"), unauth.Body.String())
	}
	assertPrivateNoStoreVary(t, unauth, "unauth scan")

	// Non-member -> 403 problem+json.
	nonMember := doMultipartUpload(t, h, scanPath, "file", "r.jpg", "image/jpeg", sampleJPEG, jordanCookie)
	if nonMember.Code != http.StatusForbidden || !strings.Contains(nonMember.Header().Get("Content-Type"), "application/problem+json") {
		t.Fatalf("non-member scan = %d ct=%q body=%s", nonMember.Code, nonMember.Header().Get("Content-Type"), nonMember.Body.String())
	}

	// Nonexistent group -> 404.
	missingGroup := doMultipartUpload(t, h, "/api/groups/does-not-exist/receipts/scan", "file", "r.jpg", "image/jpeg", sampleJPEG, alexCookie)
	if missingGroup.Code != http.StatusNotFound {
		t.Fatalf("missing group scan = %d, want 404", missingGroup.Code)
	}

	// Malformed non-multipart Content-Type -> 400 problem+json.
	nonMP := httptest.NewRequest(http.MethodPost, scanPath, strings.NewReader(`{"not":"multipart"}`))
	nonMP.Header.Set("Content-Type", "application/json")
	nonMP.AddCookie(alexCookie)
	nonMPRec := httptest.NewRecorder()
	h.router.ServeHTTP(nonMPRec, nonMP)
	if nonMPRec.Code != http.StatusBadRequest || !strings.Contains(nonMPRec.Header().Get("Content-Type"), "application/problem+json") {
		t.Fatalf("non-multipart scan = %d ct=%q", nonMPRec.Code, nonMPRec.Header().Get("Content-Type"))
	}

	// Spoofed Content-Type / SVG / HTML / EXE rejected with 415.
	badPayloads := []struct {
		name string
		data []byte
	}{
		{"evil.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)},
		{"page.html", []byte(`<!DOCTYPE html><html><body>hi</body></html>`)},
		{"prog.exe", []byte{'M', 'Z', 0x90, 0x00, 0x03, 0x00, 0x00, 0x00}},
	}
	for _, tc := range badPayloads {
		rec := doMultipartUpload(t, h, scanPath, "file", tc.name, "image/jpeg", tc.data, alexCookie)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("bad upload %s = %d, want 415 (body=%s)", tc.name, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Header().Get("Content-Type"), "application/problem+json") {
			t.Fatalf("bad upload %s ct=%q want application/problem+json", tc.name, rec.Header().Get("Content-Type"))
		}
	}

	// Corrupt/polyglot magic-byte JPEG and decompression-bomb WebP rejected with 422.
	corruptJPEG := []byte{0xff, 0xd8, 0xff, 0xe0, 'J', 'F', 'I', 'F', '<', 's', 'c', 'r', 'i', 'p', 't', '>'}
	corruptRec := doMultipartUpload(t, h, scanPath, "file", "polyglot.jpg", "image/jpeg", corruptJPEG, alexCookie)
	if corruptRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("corrupt/polyglot JPEG = %d, want 422 (body=%s)", corruptRec.Code, corruptRec.Body.String())
	}
	bombRec := doMultipartUpload(t, h, scanPath, "file", "bomb.webp", "image/webp", makeBombWebP(12000, 12000), alexCookie)
	if bombRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("decompression bomb WebP = %d, want 422 (body=%s)", bombRec.Code, bombRec.Body.String())
	}

	// Missing "file" field -> 400.
	wrongField := doMultipartUpload(t, h, scanPath, "image", "r.jpg", "image/jpeg", sampleJPEG, alexCookie)
	if wrongField.Code != http.StatusBadRequest {
		t.Fatalf("wrong field = %d, want 400", wrongField.Code)
	}

	// Empty file -> 422.
	empty := doMultipartUpload(t, h, scanPath, "file", "empty.jpg", "image/jpeg", nil, alexCookie)
	if empty.Code != http.StatusUnprocessableEntity {
		t.Fatalf("empty file = %d, want 422", empty.Code)
	}

	// Exact 10 MiB valid JPEG succeeds (201), while 10 MiB + 1 byte returns 413.
	exact10 := make([]byte, 10<<20)
	copy(exact10, sampleJPEG)
	exactRec := doMultipartUpload(t, h, scanPath, "file", "exact10.jpg", "image/jpeg", exact10, alexCookie)
	if exactRec.Code != http.StatusCreated {
		t.Fatalf("exact 10 MiB upload = %d, want 201 (body=%s)", exactRec.Code, exactRec.Body.String())
	}
	over10 := make([]byte, (10<<20)+1)
	copy(over10, sampleJPEG)
	bigRec := doMultipartUpload(t, h, scanPath, "file", "big.jpg", "image/jpeg", over10, alexCookie)
	if bigRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("10 MiB + 1 upload = %d, want 413 (body=%s)", bigRec.Code, bigRec.Body.String())
	}

	// Valid JPEG, PNG, WebP all succeed with server-side UUID filenames and preview auth.
	formats := []struct {
		clientName string
		data       []byte
		wantMIME   string
		wantExt    string
	}{
		{"../../target-receipt.jpg", sampleJPEG, "image/jpeg", ".jpg"},
		{"receipt.png", samplePNG, "image/png", ".png"},
		{"receipt.webp", sampleWebP, "image/webp", ".webp"},
	}
	for _, tc := range formats {
		rec := doMultipartUploadWithFields(t, h, scanPath, "file", tc.clientName, "application/octet-stream", tc.data, map[string]string{"allow_gemini": "true"}, false, alexCookie)
		if rec.Code != http.StatusCreated {
			t.Fatalf("valid %s scan = %d: %s", tc.clientName, rec.Code, rec.Body.String())
		}
		assertPrivateNoStoreVary(t, rec, "scan "+tc.clientName)
		var out api.ScanReceiptResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode scan response: %v", err)
		}
		if strings.Contains(out.AttachmentID, "target-receipt") || strings.Contains(out.AttachmentID, "..") {
			t.Fatalf("client filename leaked into attachment_id: %q", out.AttachmentID)
		}
		if !strings.HasSuffix(out.AttachmentID, tc.wantExt) || !strings.HasPrefix(out.ReceiptURI, "local://") {
			t.Fatalf("unexpected attachment_id=%q receipt_uri=%q", out.AttachmentID, out.ReceiptURI)
		}
		if out.ContentType != tc.wantMIME || out.SizeBytes != int64(len(tc.data)) {
			t.Fatalf("unexpected mime/size: %q %d", out.ContentType, out.SizeBytes)
		}
		if out.ParserMode != receipt.ModeMock || len(out.Warnings) == 0 {
			t.Fatalf("expected mock mode warning, got mode=%q warnings=%v", out.ParserMode, out.Warnings)
		}

		memberPreview := h.doJSON(t, http.MethodGet, out.PreviewURL, nil, alexCookie)
		if memberPreview.Code != http.StatusOK {
			t.Fatalf("member preview %s = %d, want 200", out.PreviewURL, memberPreview.Code)
		}
		assertPrivateNoStoreVary(t, memberPreview, "member preview")
		if disp := memberPreview.Header().Get("Content-Disposition"); disp != `inline; filename="`+out.AttachmentID+`"` {
			t.Fatalf("preview Content-Disposition = %q", disp)
		}
		if csp := memberPreview.Header().Get("Content-Security-Policy"); csp != "default-src 'none'; sandbox" {
			t.Fatalf("preview CSP = %q", csp)
		}
		if nosniff := memberPreview.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
			t.Fatalf("preview nosniff = %q", nosniff)
		}
		if !bytes.Equal(memberPreview.Body.Bytes(), tc.data) {
			t.Fatalf("preview bytes mismatch for %s", tc.clientName)
		}

		nonMemberPreview := h.doJSON(t, http.MethodGet, out.PreviewURL, nil, jordanCookie)
		if nonMemberPreview.Code != http.StatusForbidden {
			t.Fatalf("non-member preview %s = %d, want 403", out.PreviewURL, nonMemberPreview.Code)
		}
		assertPrivateNoStoreVary(t, nonMemberPreview, "non-member preview")
	}

	// Missing attachment 404 and unauthenticated 401 also carry private, no-store + Vary: Cookie.
	missingPreview := h.doJSON(t, http.MethodGet, "/api/attachments/00000000-0000-4000-8000-000000000000.jpg", nil, alexCookie)
	if missingPreview.Code != http.StatusNotFound {
		t.Fatalf("missing preview = %d, want 404", missingPreview.Code)
	}
	assertPrivateNoStoreVary(t, missingPreview, "404 preview")
	unauthPreview := h.doJSON(t, http.MethodGet, "/api/attachments/00000000-0000-4000-8000-000000000000.jpg", nil, nil)
	if unauthPreview.Code != http.StatusUnauthorized {
		t.Fatalf("unauth preview = %d, want 401", unauthPreview.Code)
	}
	assertPrivateNoStoreVary(t, unauthPreview, "401 preview")
}

func TestReceiptCrossGroupPreviewEditPatchSoftDeleteAndErrors(t *testing.T) {
	h := newReceiptTestHarness(t, nil)
	gA := mustCreateGroup(t, h, "Group A", []string{h.sam.Email}, true, h.alex.ID)
	gB := mustCreateGroup(t, h, "Group B", nil, true, h.jordan.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	scanReceipt := func(groupID string, cookie *http.Cookie, name string) api.ScanReceiptResponse {
		rec := doMultipartUpload(t, h, fmt.Sprintf("/api/groups/%s/receipts/scan", groupID), "file", name, "image/jpeg", sampleJPEG, cookie)
		if rec.Code != http.StatusCreated {
			t.Fatalf("scan %s = %d: %s", name, rec.Code, rec.Body.String())
		}
		var out api.ScanReceiptResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode scan: %v", err)
		}
		return out
	}

	scanA1 := scanReceipt(gA.ID, alexCookie, "target-1.jpg")
	scanA2 := scanReceipt(gA.ID, alexCookie, "target-2.jpg")

	// Cross-group hijack on POST /expenses in Group B -> 403.
	hijackPost := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", gB.ID), map[string]any{
		"description":     "Hijack Attempt",
		"expense_date":    "2026-12-20",
		"amount_minor":    1000,
		"paid_by_user_id": h.jordan.ID,
		"receipt_uri":     scanA1.ReceiptURI,
	}, jordanCookie)
	if hijackPost.Code != http.StatusForbidden {
		t.Fatalf("cross-group POST receipt_uri = %d, want 403", hijackPost.Code)
	}

	// Unknown and uppercase LOCAL:// URIs -> 422.
	for _, badURI := range []string{
		"local://00000000-0000-4000-8000-000000000000.jpg",
		"LOCAL://" + scanA1.AttachmentID,
	} {
		rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", gB.ID), map[string]any{
			"description":     "Bad Receipt",
			"expense_date":    "2026-12-20",
			"amount_minor":    1000,
			"paid_by_user_id": h.jordan.ID,
			"receipt_uri":     badURI,
		}, jordanCookie)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("POST bad receipt_uri %q = %d, want 422", badURI, rec.Code)
		}
	}

	// Valid expenses in Group A and Group B.
	aExp := mustCreateExpense(t, h, gA.ID, h.alex.ID, map[string]any{
		"description":     "Target Run",
		"expense_date":    "2026-12-20",
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "itemized",
		"receipt_uri":     scanA1.ReceiptURI,
		"tax_minor":       400,
		"tip_minor":       0,
		"items": []map[string]any{
			{"name": "Dish Soap", "amount_minor": 1000, "quantity": 1, "assigned_user_ids": []string{h.alex.ID, h.sam.ID}},
			{"name": "Running Hat", "amount_minor": 3000, "quantity": 1, "assigned_user_ids": []string{h.sam.ID}},
		},
	})
	aExp2 := mustCreateExpense(t, h, gA.ID, h.alex.ID, map[string]any{
		"description":     "Second Expense",
		"expense_date":    "2026-12-20",
		"amount_minor":    1000,
		"paid_by_user_id": h.alex.ID,
	})
	bExp := mustCreateExpense(t, h, gB.ID, h.jordan.ID, map[string]any{
		"description":     "Jordan Coffee",
		"expense_date":    "2026-12-20",
		"amount_minor":    600,
		"paid_by_user_id": h.jordan.ID,
	})

	// preview-edit parity: 403 cross-group, 422 unknown, 409 duplicate.
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/preview-edit", gB.ID, bExp.ID), map[string]any{"receipt_uri": scanA1.ReceiptURI}, jordanCookie); rec.Code != http.StatusForbidden {
		t.Fatalf("preview-edit cross-group = %d, want 403", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/preview-edit", gA.ID, aExp2.ID), map[string]any{"receipt_uri": "local://00000000-0000-4000-8000-000000000000.jpg"}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("preview-edit unknown = %d, want 422", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/preview-edit", gA.ID, aExp2.ID), map[string]any{"receipt_uri": scanA1.ReceiptURI}, alexCookie); rec.Code != http.StatusConflict {
		t.Fatalf("preview-edit duplicate = %d, want 409", rec.Code)
	}

	// PATCH: cross-group 403, uppercase 422, duplicate 409, keep same 200, swap 200, clear 200.
	if rec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", gB.ID, bExp.ID), map[string]any{"receipt_uri": scanA1.ReceiptURI}, jordanCookie); rec.Code != http.StatusForbidden {
		t.Fatalf("PATCH cross-group = %d, want 403", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", gA.ID, aExp2.ID), map[string]any{"receipt_uri": "LOCAL://" + scanA2.AttachmentID}, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PATCH uppercase LOCAL:// = %d, want 422", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", gA.ID, aExp2.ID), map[string]any{"receipt_uri": scanA1.ReceiptURI}, alexCookie); rec.Code != http.StatusConflict {
		t.Fatalf("PATCH duplicate = %d, want 409", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", gA.ID, aExp.ID), map[string]any{"description": "Target Run Updated", "receipt_uri": scanA1.ReceiptURI}, alexCookie); rec.Code != http.StatusOK {
		t.Fatalf("PATCH keeping same URI = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", gA.ID, aExp2.ID), map[string]any{"receipt_uri": scanA2.ReceiptURI}, alexCookie); rec.Code != http.StatusOK {
		t.Fatalf("PATCH swap URI = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", gA.ID, aExp2.ID), map[string]any{"receipt_uri": ""}, alexCookie); rec.Code != http.StatusOK {
		t.Fatalf("PATCH clear URI = %d: %s", rec.Code, rec.Body.String())
	}

	// Soft-deleted expense receipt: member gets 404, non-member gets 403 (no existence leak!).
	if rec := h.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", gA.ID, aExp.ID), nil, alexCookie); rec.Code != http.StatusOK {
		t.Fatalf("delete expense = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodGet, scanA1.PreviewURL, nil, alexCookie); rec.Code != http.StatusNotFound {
		t.Fatalf("member GET soft-deleted receipt = %d, want 404", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, scanA1.PreviewURL, nil, jordanCookie); rec.Code != http.StatusForbidden {
		t.Fatalf("non-member GET soft-deleted receipt = %d, want 403", rec.Code)
	}

	// Extractor failures: upstream error and deadline exceeded gracefully fall back to 201 attach_only with warning and persisted receipt.
	for _, tc := range []struct {
		name        string
		err         error
		wantWarning string
	}{
		{"upstream", errors.New("gemini down " + strings.Repeat("x", 500)), "failed"},
		{"timeout", context.DeadlineExceeded, "timed out"},
		{"interactions_api_504", &apierrors.APIError{StatusCode: http.StatusGatewayTimeout, Message: "Deadline expired"}, "timed out"},
		{"interactions_server_504", &apierrors.CreateInteractionServerError{
			HTTPMeta: components.HTTPMetadata{Response: &http.Response{StatusCode: http.StatusGatewayTimeout}},
		}, "timed out"},
		{"interactions_server_deadline_code", &apierrors.CreateInteractionServerError{
			Error_: interactions.Error{Code: genai.Ptr("DEADLINE_EXCEEDED")},
		}, "timed out"},
		{"genai_504", genai.APIError{Code: http.StatusGatewayTimeout, Status: "DEADLINE_EXCEEDED"}, "timed out"},
		{"interactions_client_402_status", &apierrors.CreateInteractionClientError{
			HTTPMeta: components.HTTPMetadata{Response: &http.Response{StatusCode: http.StatusPaymentRequired}},
			Error_:   interactions.Error{Message: genai.Ptr("Your prepayment credits are depleted.")},
		}, "out of credits"},
		{"interactions_client_payment_required_code", &apierrors.CreateInteractionClientError{
			Error_: interactions.Error{
				Code:    genai.Ptr("payment_required"),
				Message: genai.Ptr("Your prepayment credits are depleted."),
			},
		}, "out of credits"},
		{"interactions_api_402", &apierrors.APIError{
			StatusCode: http.StatusPaymentRequired,
			Message:    "Your prepayment credits are depleted.",
		}, "out of credits"},
		{"genai_402", genai.APIError{
			Code:    http.StatusPaymentRequired,
			Status:  "PAYMENT_REQUIRED",
			Message: "Your prepayment credits are depleted.",
		}, "out of credits"},
	} {
		eh := newReceiptTestHarness(t, stubExtractor{err: tc.err})
		eg := mustCreateGroup(t, eh, "ErrGroup", nil, true, eh.alex.ID)
		rec := doMultipartUploadWithFields(t, eh, fmt.Sprintf("/api/groups/%s/receipts/scan", eg.ID), "file", "r.jpg", "image/jpeg", sampleJPEG, nil, true, eh.sessionCookie(t, eh.alex.ID))
		if rec.Code != http.StatusCreated {
			t.Fatalf("extractor %s status = %d, want 201 (body=%s)", tc.name, rec.Code, rec.Body.String())
		}
		var out api.ScanReceiptResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode fallback response: %v", err)
		}
		if out.ParserMode != receipt.ModeAttachOnly || out.Items == nil || len(out.Items) != 0 || out.SuggestedTags == nil || out.SuggestedCategory != "" || !strings.HasPrefix(out.ReceiptURI, "local://") {
			t.Fatalf("extractor %s unexpected fallback response: %+v", tc.name, out)
		}
		if strings.Contains(rec.Body.String(), "gemini down") || strings.Contains(strings.ToLower(rec.Body.String()), "prepayment credits are depleted") {
			t.Fatalf("extractor %s leaked raw upstream error to client: %s", tc.name, rec.Body.String())
		}
		if len(out.Warnings) == 0 || !strings.Contains(strings.ToLower(out.Warnings[0]), tc.wantWarning) {
			t.Fatalf("extractor %s expected warning containing %q, got %v", tc.name, tc.wantWarning, out.Warnings)
		}
		var cnt int
		if err := eh.db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM attachments").Scan(&cnt); err != nil {
			t.Fatalf("count attachments: %v", err)
		}
		if cnt != 1 {
			t.Fatalf("extractor %s persisted %d rows, want 1", tc.name, cnt)
		}
	}

	// Client cancellation during extraction still returns 408 with zero persisted rows.
	{
		ch := newReceiptTestHarness(t, stubExtractor{err: context.Canceled})
		cg := mustCreateGroup(t, ch, "CancelGroup", nil, true, ch.alex.ID)
		rec := doMultipartUploadWithFields(t, ch, fmt.Sprintf("/api/groups/%s/receipts/scan", cg.ID), "file", "r.jpg", "image/jpeg", sampleJPEG, nil, true, ch.sessionCookie(t, ch.alex.ID))
		if rec.Code != http.StatusRequestTimeout {
			t.Fatalf("extractor canceled status = %d, want 408 (body=%s)", rec.Code, rec.Body.String())
		}
		var cnt int
		if err := ch.db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM attachments").Scan(&cnt); err != nil {
			t.Fatalf("count attachments: %v", err)
		}
		if cnt != 0 {
			t.Fatalf("extractor canceled persisted %d rows, want 0", cnt)
		}
	}

	// Storage.Put failure -> 500 with 0 DB rows.
	localPutFail, err := storage.NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatalf("local storage: %v", err)
	}
	t.Cleanup(func() { _ = localPutFail.Close() })
	putFailStore := &failingStorage{inner: localPutFail, putErr: errors.New("disk full")}
	ph := newReceiptTestHarnessWithStorage(t, nil, putFailStore)
	pg := mustCreateGroup(t, ph, "PutFail", nil, true, ph.alex.ID)
	putFailRec := doMultipartUpload(t, ph, fmt.Sprintf("/api/groups/%s/receipts/scan", pg.ID), "file", "r.jpg", "image/jpeg", sampleJPEG, ph.sessionCookie(t, ph.alex.ID))
	if putFailRec.Code != http.StatusInternalServerError {
		t.Fatalf("Storage.Put failure status = %d, want 500", putFailRec.Code)
	}
	var putCnt int
	if err := ph.db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM attachments").Scan(&putCnt); err != nil || putCnt != 0 {
		t.Fatalf("Storage.Put failure DB count = %d (err=%v), want 0", putCnt, err)
	}

	// CreateAttachment DB failure -> 500 and Storage.Delete invoked to avoid orphan file.
	localDBFail, err := storage.NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatalf("local storage: %v", err)
	}
	t.Cleanup(func() { _ = localDBFail.Close() })
	dbFailStore := &failingStorage{inner: localDBFail}
	dh := newReceiptTestHarnessWithStorage(t, nil, dbFailStore)
	dg := mustCreateGroup(t, dh, "DBFail", nil, true, dh.alex.ID)
	// Force INSERT INTO attachments to fail cleanly via SQLite trigger.
	if _, err := dh.db.ExecContext(context.Background(), `
		CREATE TRIGGER fail_att_insert BEFORE INSERT ON attachments
		BEGIN SELECT RAISE(ABORT, 'simulated insert failure'); END;
	`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	dbFailRec := doMultipartUpload(t, dh, fmt.Sprintf("/api/groups/%s/receipts/scan", dg.ID), "file", "r.jpg", "image/jpeg", sampleJPEG, dh.sessionCookie(t, dh.alex.ID))
	if dbFailRec.Code != http.StatusInternalServerError {
		t.Fatalf("CreateAttachment failure status = %d, want 500 (body=%s)", dbFailRec.Code, dbFailRec.Body.String())
	}
	if dbFailStore.deleteCalls.Load() != 1 {
		t.Fatalf("expected Storage.Delete called once on DB failure, got %d", dbFailStore.deleteCalls.Load())
	}
}

func TestReceiptScanRateLimit429(t *testing.T) {
	h := newReceiptTestHarness(t, nil)
	g := mustCreateGroup(t, h, "RateGroup", nil, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)
	scanPath := fmt.Sprintf("/api/groups/%s/receipts/scan", g.ID)

	for i := 0; i < 20; i++ {
		rec := doMultipartUpload(t, h, scanPath, "file", "r.jpg", "image/jpeg", sampleJPEG, alexCookie)
		if rec.Code != http.StatusCreated {
			t.Fatalf("scan %d = %d, want 201", i+1, rec.Code)
		}
	}
	limited := doMultipartUpload(t, h, scanPath, "file", "r.jpg", "image/jpeg", sampleJPEG, alexCookie)
	if limited.Code != http.StatusTooManyRequests {
		t.Fatalf("21st scan = %d, want 429 (body=%s)", limited.Code, limited.Body.String())
	}
	if limited.Header().Get("Retry-After") == "" {
		t.Fatalf("expected Retry-After header on 429 response")
	}
}

type countingExtractor struct {
	calls atomic.Int32
	res   receipt.ExtractionResult
}

func (c *countingExtractor) Extract(_ context.Context, _ receipt.ExtractRequest) (receipt.ExtractionResult, error) {
	c.calls.Add(1)
	return c.res, nil
}

func TestReceiptOptInAndConfig(t *testing.T) {
	ext := &countingExtractor{
		res: receipt.ExtractionResult{
			Merchant:   "Trader Joe's",
			Date:       "2026-12-20",
			Items:      []receipt.LineItem{{Name: "Milk", AmountMinor: 450, Quantity: 1}},
			TotalMinor: 450,
			ParserMode: receipt.ModeGemini,
		},
	}
	h := newReceiptTestHarness(t, ext)
	g := mustCreateGroup(t, h, "Household", []string{h.sam.Email}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)
	scanPath := fmt.Sprintf("/api/groups/%s/receipts/scan", g.ID)

	// /api/receipts/config requires auth.
	unauthCfg := h.doJSON(t, http.MethodGet, "/api/receipts/config", nil, nil)
	if unauthCfg.Code != http.StatusUnauthorized {
		t.Fatalf("unauth config = %d, want 401", unauthCfg.Code)
	}
	assertPrivateNoStoreVary(t, unauthCfg, "unauth config")

	// Mock scanner reports gemini_configured=false, extraction_mode=mock.
	mockH := newReceiptTestHarness(t, receipt.NewScanner("", ""))
	cfgRec := mockH.doJSON(t, http.MethodGet, "/api/receipts/config", nil, mockH.sessionCookie(t, mockH.alex.ID))
	if cfgRec.Code != http.StatusOK {
		t.Fatalf("mock config = %d: %s", cfgRec.Code, cfgRec.Body.String())
	}
	assertPrivateNoStoreVary(t, cfgRec, "mock config")
	var cfgBody struct {
		GeminiConfigured bool   `json:"gemini_configured"`
		GeminiModel      string `json:"gemini_model"`
		ExtractionMode   string `json:"extraction_mode"`
	}
	if err := json.Unmarshal(cfgRec.Body.Bytes(), &cfgBody); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if cfgBody.GeminiConfigured || cfgBody.ExtractionMode != receipt.ModeMock || cfgBody.GeminiModel != receipt.DefaultModel {
		t.Fatalf("unexpected mock config: %+v", cfgBody)
	}

	// Configured scanner reports gemini_configured=true, extraction_mode=gemini.
	liveH := newReceiptTestHarness(t, receipt.NewScanner("fake-key", "gemini-flash-lite-latest"))
	liveRec := liveH.doJSON(t, http.MethodGet, "/api/receipts/config", nil, liveH.sessionCookie(t, liveH.alex.ID))
	if liveRec.Code != http.StatusOK {
		t.Fatalf("live config = %d: %s", liveRec.Code, liveRec.Body.String())
	}
	if err := json.Unmarshal(liveRec.Body.Bytes(), &cfgBody); err != nil {
		t.Fatalf("decode live config: %v", err)
	}
	if !cfgBody.GeminiConfigured || cfgBody.ExtractionMode != receipt.ModeGemini || cfgBody.GeminiModel != "gemini-flash-lite-latest" {
		t.Fatalf("unexpected live config: %+v", cfgBody)
	}

	// Omitted allow_gemini runs extraction by default (1 call).
	defaultScan := doMultipartUploadWithFields(t, h, scanPath, "file", "default.jpg", "image/jpeg", sampleJPEG, nil, false, alexCookie)
	if defaultScan.Code != http.StatusCreated {
		t.Fatalf("default scan = %d: %s", defaultScan.Code, defaultScan.Body.String())
	}
	var defaultOut api.ScanReceiptResponse
	if err := json.Unmarshal(defaultScan.Body.Bytes(), &defaultOut); err != nil {
		t.Fatalf("decode default scan: %v", err)
	}
	if defaultOut.ParserMode != receipt.ModeGemini || len(defaultOut.Items) != 1 || defaultOut.Merchant != "Trader Joe's" {
		t.Fatalf("unexpected default scan response: %+v", defaultOut)
	}
	if !strings.HasPrefix(defaultOut.ReceiptURI, "local://") {
		t.Fatalf("expected valid receipt_uri, got %q", defaultOut.ReceiptURI)
	}
	if got := ext.calls.Load(); got != 1 {
		t.Fatalf("expected 1 extractor call when allow_gemini omitted, got %d", got)
	}

	// Explicit allow_gemini=false skips extraction (still 1 total call).
	rec := doMultipartUploadWithFields(t, h, scanPath, "file", "plain.jpg", "image/jpeg", sampleJPEG, map[string]string{"allow_gemini": "false"}, false, alexCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("attach_only scan = %d: %s", rec.Code, rec.Body.String())
	}
	var attachOut api.ScanReceiptResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &attachOut); err != nil {
		t.Fatalf("decode attach_only: %v", err)
	}
	if attachOut.ParserMode != receipt.ModeAttachOnly || len(attachOut.Items) != 0 || attachOut.Merchant != "" || attachOut.TotalMinor != 0 {
		t.Fatalf("unexpected attach_only response: %+v", attachOut)
	}
	if !strings.HasPrefix(attachOut.ReceiptURI, "local://") {
		t.Fatalf("expected valid receipt_uri, got %q", attachOut.ReceiptURI)
	}
	if got := ext.calls.Load(); got != 1 {
		t.Fatalf("expected no extra extractor call when allow_gemini=false, got %d", got)
	}

	// Invalid boolean allow_gemini -> 422 problem+json.
	badBool := doMultipartUploadWithFields(t, h, scanPath, "file", "r.jpg", "image/jpeg", sampleJPEG, map[string]string{"allow_gemini": "maybe"}, false, alexCookie)
	if badBool.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid allow_gemini = %d, want 422", badBool.Code)
	}

	// allow_gemini=true placed AFTER file part triggers extraction (order-independent).
	optIn := doMultipartUploadWithFields(t, h, scanPath, "file", "tj.jpg", "image/jpeg", sampleJPEG, map[string]string{"allow_gemini": "true"}, true, alexCookie)
	if optIn.Code != http.StatusCreated {
		t.Fatalf("opt-in scan = %d: %s", optIn.Code, optIn.Body.String())
	}
	var out api.ScanReceiptResponse
	if err := json.Unmarshal(optIn.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode opt-in: %v", err)
	}
	if out.ParserMode != receipt.ModeGemini || len(out.Items) != 1 || out.Merchant != "Trader Joe's" {
		t.Fatalf("unexpected opt-in response: %+v", out)
	}
	if got := ext.calls.Load(); got != 2 {
		t.Fatalf("expected 2 total extractor calls when allow_gemini=true, got %d", got)
	}

	// Whitespace/uppercase booleans parse cleanly via strconv.ParseBool after TrimSpace.
	wsFalse := doMultipartUploadWithFields(t, h, scanPath, "file", "ws.jpg", "image/jpeg", sampleJPEG, map[string]string{"allow_gemini": " FALSE "}, false, alexCookie)
	if wsFalse.Code != http.StatusCreated {
		t.Fatalf("allow_gemini=' FALSE ' = %d: %s", wsFalse.Code, wsFalse.Body.String())
	}
	var wsOut api.ScanReceiptResponse
	_ = json.Unmarshal(wsFalse.Body.Bytes(), &wsOut)
	if wsOut.ParserMode != receipt.ModeAttachOnly || ext.calls.Load() != 2 {
		t.Fatalf("expected attach_only and 0 extra calls for ' FALSE ', got mode=%q calls=%d", wsOut.ParserMode, ext.calls.Load())
	}
	wsTrue := doMultipartUploadWithFields(t, h, scanPath, "file", "ws2.jpg", "image/jpeg", sampleJPEG, map[string]string{"allow_gemini": " True "}, false, alexCookie)
	if wsTrue.Code != http.StatusCreated {
		t.Fatalf("allow_gemini=' True ' = %d: %s", wsTrue.Code, wsTrue.Body.String())
	}
	var wsTrueOut api.ScanReceiptResponse
	_ = json.Unmarshal(wsTrue.Body.Bytes(), &wsTrueOut)
	if wsTrueOut.ParserMode != receipt.ModeGemini || ext.calls.Load() != 3 {
		t.Fatalf("expected gemini and 3 total calls for ' True ', got mode=%q calls=%d", wsTrueOut.ParserMode, ext.calls.Load())
	}

	// Duplicate allow_gemini parts fail closed with 422.
	var dupBuf bytes.Buffer
	dupMW := multipart.NewWriter(&dupBuf)
	_ = dupMW.WriteField("allow_gemini", "true")
	_ = dupMW.WriteField("allow_gemini", "false")
	dupHdr := make(textproto.MIMEHeader)
	dupHdr.Set("Content-Disposition", `form-data; name="file"; filename="dup.jpg"`)
	dupHdr.Set("Content-Type", "image/jpeg")
	dupPart, err := dupMW.CreatePart(dupHdr)
	if err != nil {
		t.Fatalf("create dup part: %v", err)
	}
	_, _ = dupPart.Write(sampleJPEG)
	_ = dupMW.Close()
	dupReq := httptest.NewRequest(http.MethodPost, scanPath, &dupBuf)
	dupReq.Header.Set("Content-Type", dupMW.FormDataContentType())
	dupReq.AddCookie(alexCookie)
	dupRec := httptest.NewRecorder()
	h.router.ServeHTTP(dupRec, dupReq)
	if dupRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("duplicate allow_gemini = %d, want 422 (body=%s)", dupRec.Code, dupRec.Body.String())
	}
	if got := ext.calls.Load(); got != 3 {
		t.Fatalf("expected duplicate allow_gemini to skip extraction (calls=3), got %d", got)
	}
}

type nthFailStorage struct {
	inner       storage.Adapter
	failOnPut   int32
	puts        atomic.Int32
	deleteCalls atomic.Int32
}

func (n *nthFailStorage) Put(ctx context.Context, id string, data []byte) (string, error) {
	if n.puts.Add(1) == n.failOnPut {
		return "", errors.New("simulated second-page disk error")
	}
	return n.inner.Put(ctx, id, data)
}

func (n *nthFailStorage) Open(ctx context.Context, uri string) (io.ReadCloser, error) {
	return n.inner.Open(ctx, uri)
}

func (n *nthFailStorage) Delete(ctx context.Context, uri string) error {
	n.deleteCalls.Add(1)
	return n.inner.Delete(ctx, uri)
}

func doMultiFileUpload(t *testing.T, h *testHarness, path string, files []struct {
	name string
	ct   string
	data []byte
}, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, f := range files {
		hdr := make(textproto.MIMEHeader)
		hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="files"; filename="%s"`, f.name))
		hdr.Set("Content-Type", f.ct)
		part, err := mw.CreatePart(hdr)
		if err != nil {
			t.Fatalf("create multipart part: %v", err)
		}
		if _, err := part.Write(f.data); err != nil {
			t.Fatalf("write multipart part: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func makeBombPDF() []byte {
	// Decompresses to > 4 MiB (exceeding maxPDFDecompressedStreamBytes) from tiny input.
	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	chunk := bytes.Repeat([]byte("A"), 64*1024)
	for range 80 { // 5 MiB uncompressed
		_, _ = zw.Write(chunk)
	}
	_ = zw.Close()
	compressed := zbuf.Bytes()
	var pdf bytes.Buffer
	fmt.Fprintf(&pdf, "%%PDF-1.4\n1 0 obj\n<< /Filter /FlateDecode /Length %d >>\nstream\n", len(compressed))
	pdf.Write(compressed)
	pdf.WriteString("\nendstream\nendobj\n%%EOF\n")
	return pdf.Bytes()
}

func TestPDFAndMultiPageReceipts(t *testing.T) {
	h := newReceiptTestHarness(t, receipt.NewScanner("", ""))
	g := mustCreateGroup(t, h, "Household", []string{h.sam.Email}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)
	scanPath := fmt.Sprintf("/api/groups/%s/receipts/scan", g.ID)
	expPath := fmt.Sprintf("/api/groups/%s/expenses", g.ID)

	// 1. Corrupt / truncated PDF -> 422.
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"fake.pdf", []byte("%PDF-1.4 fake pdf document without trailer")},
		{"text.pdf", []byte("plain text pretending to be a pdf")},
		{"bomb.pdf", makeBombPDF()},
	} {
		rec := doMultipartUpload(t, h, scanPath, "file", tc.name, "application/pdf", tc.data, alexCookie)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("bad PDF %s = %d, want 422 (body=%s)", tc.name, rec.Code, rec.Body.String())
		}
	}

	// 2. Valid PDF receipt -> 201, content_type=application/pdf, .pdf URI, mock Amazon invoice.
	validPDF := []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n")
	pdfRec := doMultipartUpload(t, h, scanPath, "file", "amazon-order.pdf", "application/pdf", validPDF, alexCookie)
	if pdfRec.Code != http.StatusCreated {
		t.Fatalf("valid PDF scan = %d: %s", pdfRec.Code, pdfRec.Body.String())
	}
	var pdfScan api.ScanReceiptResponse
	if err := json.Unmarshal(pdfRec.Body.Bytes(), &pdfScan); err != nil {
		t.Fatalf("decode pdf scan: %v", err)
	}
	if pdfScan.ContentType != "application/pdf" || !strings.HasSuffix(pdfScan.ReceiptURI, ".pdf") || len(pdfScan.Attachments) != 1 {
		t.Fatalf("unexpected pdf scan response: %+v", pdfScan)
	}
	if pdfScan.Merchant != "Amazon" || pdfScan.ParserMode != receipt.ModeMock {
		t.Fatalf("expected mock Amazon invoice for PDF, got %+v", pdfScan)
	}

	// 3. >10 files rejected with 422.
	tooMany := make([]struct {
		name string
		ct   string
		data []byte
	}, 11)
	for i := range tooMany {
		tooMany[i] = struct {
			name string
			ct   string
			data []byte
		}{name: fmt.Sprintf("p%d.jpg", i), ct: "image/jpeg", data: sampleJPEG}
	}
	if rec := doMultiFileUpload(t, h, scanPath, tooMany, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("11 files scan = %d, want 422 (body=%s)", rec.Code, rec.Body.String())
	}

	// 4. Multi-page 2-file scan returns ordered attachments and persists on create + patch.
	multiRec := doMultiFileUpload(t, h, scanPath, []struct {
		name string
		ct   string
		data []byte
	}{
		{name: "page1.jpg", ct: "image/jpeg", data: sampleJPEG},
		{name: "page2.pdf", ct: "application/pdf", data: validPDF},
	}, alexCookie)
	if multiRec.Code != http.StatusCreated {
		t.Fatalf("multi-page scan = %d: %s", multiRec.Code, multiRec.Body.String())
	}
	var multiScan api.ScanReceiptResponse
	if err := json.Unmarshal(multiRec.Body.Bytes(), &multiScan); err != nil {
		t.Fatalf("decode multi-page scan: %v", err)
	}
	if len(multiScan.Attachments) != 2 || multiScan.ReceiptURI != multiScan.Attachments[0].ReceiptURI {
		t.Fatalf("unexpected multi-page attachments: %+v", multiScan)
	}

	createBody := fmt.Sprintf(`{
		"description": "Two page receipt",
		"expense_date": "2026-12-28",
		"amount_minor": 4400,
		"paid_by_user_id": %q,
		"split_mode": "equal",
		"participants": [%q, %q],
		"receipt_uri": %q,
		"receipt_uris": [%q, %q]
	}`, h.alex.ID, h.alex.ID, h.sam.ID, multiScan.Attachments[0].ReceiptURI, multiScan.Attachments[0].ReceiptURI, multiScan.Attachments[1].ReceiptURI)
	createReq := httptest.NewRequest(http.MethodPost, expPath, strings.NewReader(createBody))
	createReq.Header.Set("Content-Type", "application/json")
	createReq.AddCookie(alexCookie)
	createRes := httptest.NewRecorder()
	h.router.ServeHTTP(createRes, createReq)
	if createRes.Code != http.StatusCreated {
		t.Fatalf("create multi-page expense = %d: %s", createRes.Code, createRes.Body.String())
	}
	var exp api.ExpenseDetailDTO
	if err := json.Unmarshal(createRes.Body.Bytes(), &exp); err != nil {
		t.Fatalf("decode created expense: %v", err)
	}
	if len(exp.ReceiptAttachments) != 2 ||
		exp.ReceiptAttachments[0].ReceiptURI != multiScan.Attachments[0].ReceiptURI ||
		exp.ReceiptAttachments[1].ReceiptURI != multiScan.Attachments[1].ReceiptURI {
		t.Fatalf("expected 2 ordered receipt_attachments, got %+v", exp.ReceiptAttachments)
	}

	// 5. Page 2+ auth: non-member gets 403; cross-expense theft gets 409; soft-deleted gets 404.
	page2Path := multiScan.Attachments[1].PreviewURL
	nonMemReq := httptest.NewRequest(http.MethodGet, page2Path, nil)
	nonMemReq.AddCookie(jordanCookie)
	nonMemRes := httptest.NewRecorder()
	h.router.ServeHTTP(nonMemRes, nonMemReq)
	if nonMemRes.Code != http.StatusForbidden {
		t.Fatalf("non-member GET page2 = %d, want 403", nonMemRes.Code)
	}

	theftBody := fmt.Sprintf(`{
		"description": "Steal page 2",
		"expense_date": "2026-12-28",
		"amount_minor": 1000,
		"paid_by_user_id": %q,
		"split_mode": "equal",
		"participants": [%q, %q],
		"receipt_uri": %q
	}`, h.alex.ID, h.alex.ID, h.sam.ID, multiScan.Attachments[1].ReceiptURI)
	theftReq := httptest.NewRequest(http.MethodPost, expPath, strings.NewReader(theftBody))
	theftReq.Header.Set("Content-Type", "application/json")
	theftReq.AddCookie(alexCookie)
	theftRes := httptest.NewRecorder()
	h.router.ServeHTTP(theftRes, theftReq)
	if theftRes.Code != http.StatusConflict {
		t.Fatalf("cross-expense page2 theft = %d, want 409 (body=%s)", theftRes.Code, theftRes.Body.String())
	}

	// Patching receipt_uris down to 1 page updates expense_attachments cleanly.
	patchBody := fmt.Sprintf(`{"receipt_uris": [%q]}`, multiScan.Attachments[0].ReceiptURI)
	patchReq := httptest.NewRequest(http.MethodPatch, expPath+"/"+exp.ID, strings.NewReader(patchBody))
	patchReq.Header.Set("Content-Type", "application/json")
	patchReq.AddCookie(alexCookie)
	patchRes := httptest.NewRecorder()
	h.router.ServeHTTP(patchRes, patchReq)
	if patchRes.Code != http.StatusOK {
		t.Fatalf("patch receipt_uris = %d: %s", patchRes.Code, patchRes.Body.String())
	}
	var patched api.ExpenseDetailDTO
	_ = json.Unmarshal(patchRes.Body.Bytes(), &patched)
	if len(patched.ReceiptAttachments) != 1 || patched.ReceiptAttachments[0].ReceiptURI != multiScan.Attachments[0].ReceiptURI {
		t.Fatalf("expected 1 receipt_attachment after patch, got %+v", patched.ReceiptAttachments)
	}

	// Soft-delete hides page 2 attachment (re-attach page 2 first, then delete).
	reattachReq := httptest.NewRequest(http.MethodPatch, expPath+"/"+exp.ID, strings.NewReader(fmt.Sprintf(`{"receipt_uris": [%q, %q]}`, multiScan.Attachments[0].ReceiptURI, multiScan.Attachments[1].ReceiptURI)))
	reattachReq.Header.Set("Content-Type", "application/json")
	reattachReq.AddCookie(alexCookie)
	reattachRes := httptest.NewRecorder()
	h.router.ServeHTTP(reattachRes, reattachReq)
	if reattachRes.Code != http.StatusOK {
		t.Fatalf("reattach page2 = %d: %s", reattachRes.Code, reattachRes.Body.String())
	}
	delReq := httptest.NewRequest(http.MethodDelete, expPath+"/"+exp.ID, nil)
	delReq.AddCookie(alexCookie)
	delRes := httptest.NewRecorder()
	h.router.ServeHTTP(delRes, delReq)
	if delRes.Code != http.StatusOK {
		t.Fatalf("delete expense = %d: %s", delRes.Code, delRes.Body.String())
	}
	goneReq := httptest.NewRequest(http.MethodGet, page2Path, nil)
	goneReq.AddCookie(alexCookie)
	goneRes := httptest.NewRecorder()
	h.router.ServeHTTP(goneRes, goneReq)
	if goneRes.Code != http.StatusNotFound {
		t.Fatalf("soft-deleted GET page2 = %d, want 404", goneRes.Code)
	}

	// 6. Partial storage failure on page 2 rolls back page 1 with zero orphan blobs/rows.
	baseStore, err := storage.NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatalf("new local storage: %v", err)
	}
	defer func() { _ = baseStore.Close() }()
	flaky := &nthFailStorage{inner: baseStore, failOnPut: 2}
	hFail := newReceiptTestHarnessWithStorage(t, receipt.NewScanner("", ""), flaky)
	gFail := mustCreateGroup(t, hFail, "Household", []string{hFail.sam.Email}, true, hFail.alex.ID)
	failRes := doMultiFileUpload(t, hFail, fmt.Sprintf("/api/groups/%s/receipts/scan", gFail.ID), []struct {
		name string
		ct   string
		data []byte
	}{
		{name: "p1.jpg", ct: "image/jpeg", data: sampleJPEG},
		{name: "p2.jpg", ct: "image/jpeg", data: sampleJPEG},
	}, hFail.sessionCookie(t, hFail.alex.ID))
	if failRes.Code != http.StatusInternalServerError {
		t.Fatalf("partial put failure = %d, want 500 (body=%s)", failRes.Code, failRes.Body.String())
	}
	if flaky.deleteCalls.Load() != 1 {
		t.Fatalf("expected rollback Delete of page 1 (1 call), got %d", flaky.deleteCalls.Load())
	}
	var attCount int
	if err := hFail.db.QueryRow(`SELECT COUNT(*) FROM attachments`).Scan(&attCount); err != nil {
		t.Fatalf("count attachments: %v", err)
	}
	if attCount != 0 {
		t.Fatalf("expected 0 attachment rows after rollback, got %d", attCount)
	}

	// 7. ValidatePDFSafety bypass attempts rejected with 422.
	makeNestedDictBomb := func() []byte {
		var zbuf bytes.Buffer
		zw := zlib.NewWriter(&zbuf)
		chunk := bytes.Repeat([]byte("B"), 64*1024)
		for range 80 {
			_, _ = zw.Write(chunk)
		}
		_ = zw.Close()
		c := zbuf.Bytes()
		var b bytes.Buffer
		fmt.Fprintf(&b, "%%PDF-1.4\n1 0 obj\n<< /Filter /FlateDecode /DecodeParms << /Columns 4 >> /Length %d >>\nstream\n", len(c))
		b.Write(c)
		b.WriteString("\nendstream\nendobj\n%%EOF\n")
		return b.Bytes()
	}
	makeImageSubtypeBomb := func() []byte {
		var zbuf bytes.Buffer
		zw := zlib.NewWriter(&zbuf)
		chunk := bytes.Repeat([]byte("C"), 64*1024)
		for range 80 {
			_, _ = zw.Write(chunk)
		}
		_ = zw.Close()
		c := zbuf.Bytes()
		var b bytes.Buffer
		fmt.Fprintf(&b, "%%PDF-1.4\n1 0 obj\n<< /Subtype /Image /Filter /Flate#44ecode /Length %d >>\nstream\n", len(c))
		b.Write(c)
		b.WriteString("\nendstream\nendobj\n%%EOF\n")
		return b.Bytes()
	}
	makeManyStreamsPDF := func() []byte {
		var b bytes.Buffer
		b.WriteString("%PDF-1.4\n")
		for i := range 260 {
			fmt.Fprintf(&b, "%d 0 obj\n<< /Length 0 >>\nstream\n\nendstream\nendobj\n", i+1)
		}
		b.WriteString("%%EOF\n")
		return b.Bytes()
	}
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"nested-dict-bomb.pdf", makeNestedDictBomb()},
		{"image-subtype-escaped-bomb.pdf", makeImageSubtypeBomb()},
		{"too-many-streams.pdf", makeManyStreamsPDF()},
	} {
		rec := doMultipartUpload(t, h, scanPath, "file", tc.name, "application/pdf", tc.data, alexCookie)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("bypass PDF %s = %d, want 422 (body=%s)", tc.name, rec.Code, rec.Body.String())
		}
	}

	// 8. Valid JPEG containing %PDF- bytes in trailing comment/metadata is still sniffed as image/jpeg.
	jpegWithPDFMarker := append(append([]byte(nil), sampleJPEG[:2]...), append([]byte{0xff, 0xfe, 0x00, 0x0c, '%', 'P', 'D', 'F', '-', '1', '.', '4', 'x', 'x'}, sampleJPEG[2:]...)...)
	jpgRec := doMultipartUpload(t, h, scanPath, "file", "exif-pdf.jpg", "image/jpeg", jpegWithPDFMarker, alexCookie)
	if jpgRec.Code != http.StatusCreated {
		t.Fatalf("JPEG with %%PDF- comment = %d: %s", jpgRec.Code, jpgRec.Body.String())
	}
	var jpgScan api.ScanReceiptResponse
	_ = json.Unmarshal(jpgRec.Body.Bytes(), &jpgScan)
	if jpgScan.ContentType != "image/jpeg" || !strings.HasSuffix(jpgScan.ReceiptURI, ".jpg") {
		t.Fatalf("expected image/jpeg for JPEG with %%PDF- comment, got ct=%q uri=%q", jpgScan.ContentType, jpgScan.ReceiptURI)
	}

	// 9. GET PDF attachment sets safe download headers.
	pdfGetReq := httptest.NewRequest(http.MethodGet, pdfScan.PreviewURL, nil)
	pdfGetReq.AddCookie(alexCookie)
	pdfGetRes := httptest.NewRecorder()
	h.router.ServeHTTP(pdfGetRes, pdfGetReq)
	if pdfGetRes.Code != http.StatusOK {
		t.Fatalf("GET pdf attachment = %d", pdfGetRes.Code)
	}
	if pdfGetRes.Header().Get("Content-Type") != "application/pdf" {
		t.Fatalf("PDF Content-Type = %q, want application/pdf", pdfGetRes.Header().Get("Content-Type"))
	}
	if !strings.Contains(pdfGetRes.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("PDF Content-Disposition = %q, want attachment", pdfGetRes.Header().Get("Content-Disposition"))
	}
	if pdfGetRes.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("PDF X-Content-Type-Options = %q, want nosniff", pdfGetRes.Header().Get("X-Content-Type-Options"))
	}
	if !strings.Contains(pdfGetRes.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("PDF CSP = %q, want sandbox", pdfGetRes.Header().Get("Content-Security-Policy"))
	}

	// 10. PATCH reorder & PATCH receipt_uris: [] clear.
	reordScan := doMultiFileUpload(t, h, scanPath, []struct {
		name string
		ct   string
		data []byte
	}{
		{name: "r1.jpg", ct: "image/jpeg", data: sampleJPEG},
		{name: "r2.jpg", ct: "image/jpeg", data: sampleJPEG},
	}, alexCookie)
	var rs api.ScanReceiptResponse
	_ = json.Unmarshal(reordScan.Body.Bytes(), &rs)
	c2Req := httptest.NewRequest(http.MethodPost, expPath, strings.NewReader(fmt.Sprintf(`{
		"description": "Reorder test",
		"expense_date": "2026-12-28",
		"amount_minor": 1200,
		"paid_by_user_id": %q,
		"split_mode": "equal",
		"participants": [%q, %q],
		"receipt_uris": [%q, %q]
	}`, h.alex.ID, h.alex.ID, h.sam.ID, rs.Attachments[0].ReceiptURI, rs.Attachments[1].ReceiptURI)))
	c2Req.Header.Set("Content-Type", "application/json")
	c2Req.AddCookie(alexCookie)
	c2Res := httptest.NewRecorder()
	h.router.ServeHTTP(c2Res, c2Req)
	var exp2 api.ExpenseDetailDTO
	_ = json.Unmarshal(c2Res.Body.Bytes(), &exp2)

	reorderReq := httptest.NewRequest(http.MethodPatch, expPath+"/"+exp2.ID, strings.NewReader(fmt.Sprintf(`{"receipt_uris": [%q, %q]}`, rs.Attachments[1].ReceiptURI, rs.Attachments[0].ReceiptURI)))
	reorderReq.Header.Set("Content-Type", "application/json")
	reorderReq.AddCookie(alexCookie)
	reorderRes := httptest.NewRecorder()
	h.router.ServeHTTP(reorderRes, reorderReq)
	if reorderRes.Code != http.StatusOK {
		t.Fatalf("reorder receipt_uris = %d: %s", reorderRes.Code, reorderRes.Body.String())
	}
	var exp2Reord api.ExpenseDetailDTO
	_ = json.Unmarshal(reorderRes.Body.Bytes(), &exp2Reord)
	if exp2Reord.ReceiptURI != rs.Attachments[1].ReceiptURI {
		t.Fatalf("expected primary receipt_uri updated to page 2 %q, got %q", rs.Attachments[1].ReceiptURI, exp2Reord.ReceiptURI)
	}

	clearReq := httptest.NewRequest(http.MethodPatch, expPath+"/"+exp2.ID, strings.NewReader(`{"receipt_uris": []}`))
	clearReq.Header.Set("Content-Type", "application/json")
	clearReq.AddCookie(alexCookie)
	clearRes := httptest.NewRecorder()
	h.router.ServeHTTP(clearRes, clearReq)
	if clearRes.Code != http.StatusOK {
		t.Fatalf("clear receipt_uris = %d: %s", clearRes.Code, clearRes.Body.String())
	}
	var exp2Cleared api.ExpenseDetailDTO
	_ = json.Unmarshal(clearRes.Body.Bytes(), &exp2Cleared)
	if exp2Cleared.ReceiptURI != "" || len(exp2Cleared.ReceiptAttachments) != 0 {
		t.Fatalf("expected receipt_uri and receipt_attachments cleared, got uri=%q len=%d", exp2Cleared.ReceiptURI, len(exp2Cleared.ReceiptAttachments))
	}
}
