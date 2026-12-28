package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
	"github.com/nathanperkins/splitledger/internal/receipt"
	"github.com/nathanperkins/splitledger/internal/statement"
	"github.com/nathanperkins/splitledger/internal/storage"
)

func makeTinyJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, color.RGBA{R: 120, G: 180, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

func makeMultipartReq(t *testing.T, urlPath, fieldName, filename, contentType string, fileBytes []byte, extraFields map[string]string, cookie *http.Cookie) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, fieldName, filename))
	h.Set("Content-Type", contentType)
	pw, err := mw.CreatePart(h)
	if err != nil {
		t.Fatalf("create part: %v", err)
	}
	if _, err := pw.Write(fileBytes); err != nil {
		t.Fatalf("write part: %v", err)
	}
	for k, v := range extraFields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("write field %s: %v", k, err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, urlPath, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return req
}

func TestReceiptRateLimiterStaleEvictionAndMaxKeys(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	l := newReceiptRateLimiter(2, time.Minute)
	l.nowFn = func() time.Time { return now }
	l.pruneEvery = 4

	for i := 0; i < 3; i++ {
		if ok, _ := l.allow(fmt.Sprintf("user-%d", i)); !ok {
			t.Fatalf("expected user-%d allowed", i)
		}
	}
	if got := l.keyCount(); got != 3 {
		t.Fatalf("keyCount = %d, want 3", got)
	}

	// Advance past window; next call triggers amortized stale-key eviction even below 256 keys.
	now = now.Add(2 * time.Minute)
	if ok, _ := l.allow("fresh-user"); !ok {
		t.Fatal("expected fresh-user allowed")
	}
	if got := l.keyCount(); got != 1 {
		t.Fatalf("keyCount after stale eviction = %d, want 1", got)
	}

	// Verify maxKeys cap rejects unknown keys while active map is saturated.
	capped := newReceiptRateLimiter(5, time.Minute)
	capped.nowFn = func() time.Time { return now }
	capped.maxKeys = 2
	if ok, _ := capped.allow("u1"); !ok {
		t.Fatal("u1 should be allowed")
	}
	if ok, _ := capped.allow("u2"); !ok {
		t.Fatal("u2 should be allowed")
	}
	if ok, retry := capped.allow("u3"); ok || retry < 1 {
		t.Fatalf("u3 should be rejected when active maxKeys full, got (%t, %d)", ok, retry)
	}

	// Once expired, pruning frees capacity for u3.
	now = now.Add(2 * time.Minute)
	if ok, _ := capped.allow("u3"); !ok {
		t.Fatal("u3 should be allowed after u1/u2 expire")
	}
	if got := capped.keyCount(); got != 1 {
		t.Fatalf("capped keyCount = %d, want 1", got)
	}
}

func TestGeminiQuotaHourlyDailyGlobalAndEviction(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	q := newGeminiQuota(2, 3, 4)
	q.nowFn = func() time.Time { return now }

	// User A hits hourly cap (2/hr).
	if ok, _, _ := q.allow("a", "receipt_scan", "mock"); !ok {
		t.Fatal("a #1 allowed")
	}
	if ok, _, _ := q.allow("a", "pdf_import", "mock_pdf"); !ok {
		t.Fatal("a #2 allowed")
	}
	if ok, reason, retry := q.allow("a", "receipt_scan", "mock"); ok || reason != "user_hourly" || retry < 1 {
		t.Fatalf("a #3 want user_hourly denial, got (%t, %q, %d)", ok, reason, retry)
	}

	// Advance 61m: user A hourly resets, daily still has 2 used -> 1 more allowed, then user_daily.
	now = now.Add(61 * time.Minute)
	if ok, _, _ := q.allow("a", "receipt_scan", "mock"); !ok {
		t.Fatal("a #3 after 1h allowed")
	}
	if ok, reason, _ := q.allow("a", "receipt_scan", "mock"); ok || reason != "user_daily" {
		t.Fatalf("a #4 want user_daily denial, got (%t, %q)", ok, reason)
	}

	// User B uses the 4th global slot; subsequent user C hits global_daily without consuming C's user quota.
	if ok, _, _ := q.allow("b", "receipt_scan", "mock"); !ok {
		t.Fatal("b #1 allowed")
	}
	if ok, reason, _ := q.allow("c", "receipt_scan", "mock"); ok || reason != "global_daily" {
		t.Fatalf("c #1 want global_daily denial, got (%t, %q)", ok, reason)
	}
	if _, exists := q.userHourly["c"]; exists {
		t.Fatal("global_daily denial must not consume user C hourly slot")
	}
	if _, exists := q.userDaily["c"]; exists {
		t.Fatal("global_daily denial must not consume user C daily slot")
	}

	// Advance >24h: all stale keys evicted cleanly.
	now = now.Add(25 * time.Hour)
	if ok, _, _ := q.allow("d", "receipt_scan", "mock"); !ok {
		t.Fatal("d #1 allowed after 24h")
	}
	if len(q.userDaily) != 1 || len(q.globalDaily) != 1 {
		t.Fatalf("expected stale keys evicted: userDaily=%d globalDaily=%d", len(q.userDaily), len(q.globalDaily))
	}
}

func TestUploadQuotaHourlyCountAndDailyBytes(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	u := newUploadQuota(2, 100)
	u.nowFn = func() time.Time { return now }

	if ok, _, _ := u.allow("u1", 60); !ok {
		t.Fatal("first 60B upload should pass")
	}
	if ok, reason, _ := u.check("u1", 50); ok || reason != "daily_bytes" {
		t.Fatalf("dry check 50B should fail daily_bytes, got (%t, %q)", ok, reason)
	}
	if ok, _, _ := u.allow("u1", 40); !ok {
		t.Fatal("second 40B upload should pass (100/100B, 2/2)")
	}
	if ok, reason, _ := u.allow("u1", 1); ok || reason != "hourly_count" {
		t.Fatalf("third upload should fail hourly_count, got (%t, %q)", ok, reason)
	}

	now = now.Add(61 * time.Minute)
	if ok, reason, _ := u.allow("u1", 1); ok || reason != "daily_bytes" {
		t.Fatalf("after 1h should still fail daily_bytes, got (%t, %q)", ok, reason)
	}

	now = now.Add(24 * time.Hour)
	if ok, _, _ := u.allow("u1", 90); !ok {
		t.Fatal("after 24h should reset both windows")
	}
}

type quotaReceiptStub struct {
	calls atomic.Int32
}

func (s *quotaReceiptStub) Extract(_ context.Context, _ receipt.ExtractRequest) (receipt.ExtractionResult, error) {
	s.calls.Add(1)
	return receipt.ExtractionResult{
		Merchant:   "Market",
		Date:       "2026-12-26",
		Items:      []receipt.LineItem{{Name: "Item", AmountMinor: 100, Quantity: 1}},
		TotalMinor: 100,
		ParserMode: receipt.ModeGemini,
	}, nil
}

type quotaPDFStub struct {
	calls atomic.Int32
}

func (s *quotaPDFStub) Extract(_ context.Context, _ statement.PDFExtractRequest) (statement.ParseResult, error) {
	s.calls.Add(1)
	return statement.ParseResult{
		Source:     statement.SourcePDF,
		ParserMode: statement.ModeGeminiPDF,
		Rows: []statement.ParsedRow{{
			Date:        "2026-12-26",
			Description: "Coffee",
			AmountMinor: 500,
		}},
	}, nil
}

func setupQuotaTestServer(t *testing.T, quota QuotaConfig, fxSrvURL string, recExt receipt.Extractor, pdfExt statement.PDFExtractor) (http.Handler, *sqlc.Queries, *storage.LocalStorage, string, sqlc.User, *http.Cookie, string) {
	t.Helper()
	ctx := context.Background()
	sqlDB := OpenTestDB(t)
	rootDir := t.TempDir()
	store, err := storage.NewLocalStorage(rootDir)
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	sessions, err := auth.NewSessionManager([]byte("0123456789abcdef0123456789abcdef"), false)
	if err != nil {
		t.Fatalf("session manager: %v", err)
	}
	queries := sqlc.New(sqlDB)
	now := db.NowRFC3339()
	user, err := queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_quota", Email: "quota@example.com", Name: "Quota User", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	grp, err := queries.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID: "g_quota", Name: "Quota Group", DefaultSplitMode: "equal", DefaultSplitConfigJson: "{}", CategoryIconsJson: "{}", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed group: %v", err)
	}
	if err := queries.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
		GroupID: grp.ID, UserID: user.ID, Role: "owner", JoinedAt: now,
	}); err != nil {
		t.Fatalf("add member: %v", err)
	}
	tok, err := sessions.Sign(user.ID)
	if err != nil {
		t.Fatalf("sign session: %v", err)
	}
	cookie := sessions.BuildCookie(tok)

	var fxSvc *fx.Service
	if fxSrvURL != "" {
		fxSvc = fx.NewService(
			queries,
			fx.WithBaseURL(fxSrvURL),
			fx.WithNow(func() time.Time { return time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC) }),
			fx.WithOutboundLimiter(quota.FXGlobalPerMinLimit, time.Minute),
		)
	}

	router, _ := NewRouter(Deps{
		DB:           sqlDB,
		Queries:      queries,
		Sessions:     sessions,
		Storage:      store,
		Receipts:     recExt,
		StatementPDF: pdfExt,
		FXService:    fxSvc,
		Env:          "development",
		DevAuth:      true,
		Quota:        &quota,
	})
	return router, queries, store, rootDir, user, cookie, grp.ID
}

func TestReceiptAndPDFShareGeminiQuotaAndStorageCap(t *testing.T) {
	recExt := &quotaReceiptStub{}
	pdfExt := &quotaPDFStub{}
	jpegBytes := makeTinyJPEG(t)

	// Gemini cap = 2/hr, 2/day, 2 global/day; upload cap generous.
	qCfg := QuotaConfig{
		GeminiUserHourlyLimit:  2,
		GeminiUserDailyLimit:   2,
		GeminiGlobalDailyLimit: 2,
		UploadUserHourlyCount:  50,
		UploadUserDailyBytes:   50 << 20,
		MaxAttachmentsBytes:    50 << 20,
	}
	router, _, _, _, _, cookie, groupID := setupQuotaTestServer(t, qCfg, "", recExt, pdfExt)

	// Attach-only scan (allow_gemini=false) must NOT consume Gemini quota.
	attachReq := makeMultipartReq(t, "/api/groups/"+groupID+"/receipts/scan", "file", "r.jpg", "image/jpeg", jpegBytes, map[string]string{"allow_gemini": "false"}, cookie)
	attachRec := httptest.NewRecorder()
	router.ServeHTTP(attachRec, attachReq)
	if attachRec.Code != http.StatusCreated {
		t.Fatalf("attach-only scan = %d (%s)", attachRec.Code, attachRec.Body.String())
	}

	// Local-parseable PDF must NOT consume Gemini quota.
	pdfStream := "BT /F1 12 Tf (12/20/2026 Grocery Store 42.50) Tj ET"
	localPDF := []byte(fmt.Sprintf("%%PDF-1.4\n1 0 obj\n<< /Length %d >>\nstream\n%s\nendstream\nendobj\n%%%%EOF\n", len(pdfStream), pdfStream))
	localPDFReq := makeMultipartReq(t, "/api/groups/"+groupID+"/imports/parse", "file", "stmt.pdf", "application/pdf", localPDF, map[string]string{"allow_gemini_pdf": "true"}, cookie)
	localPDFRec := httptest.NewRecorder()
	router.ServeHTTP(localPDFRec, localPDFReq)
	if localPDFRec.Code != http.StatusCreated || pdfExt.calls.Load() != 0 {
		t.Fatalf("local PDF = %d (pdfExt calls=%d, body=%s)", localPDFRec.Code, pdfExt.calls.Load(), localPDFRec.Body.String())
	}

	// 1st Gemini receipt scan -> 201 (1/2).
	scanReq := makeMultipartReq(t, "/api/groups/"+groupID+"/receipts/scan", "file", "r.jpg", "image/jpeg", jpegBytes, map[string]string{"allow_gemini": "true"}, cookie)
	scanRec := httptest.NewRecorder()
	router.ServeHTTP(scanRec, scanReq)
	if scanRec.Code != http.StatusCreated || recExt.calls.Load() != 1 {
		t.Fatalf("1st gemini scan = %d (calls=%d, body=%s)", scanRec.Code, recExt.calls.Load(), scanRec.Body.String())
	}

	// 1st fallback Gemini PDF -> 201 (2/2).
	unstructuredPDF := []byte("%PDF-1.4\n(no transactions here)\n%%EOF")
	pdfReq1 := makeMultipartReq(t, "/api/groups/"+groupID+"/imports/parse", "file", "scan.pdf", "application/pdf", unstructuredPDF, map[string]string{"allow_gemini_pdf": "true"}, cookie)
	pdfRec1 := httptest.NewRecorder()
	router.ServeHTTP(pdfRec1, pdfReq1)
	if pdfRec1.Code != http.StatusCreated || pdfExt.calls.Load() != 1 {
		t.Fatalf("1st gemini PDF = %d (calls=%d, body=%s)", pdfRec1.Code, pdfExt.calls.Load(), pdfRec1.Body.String())
	}

	// Next receipt scan after Gemini quota exhaustion gracefully falls back to 201 attach_only with warning, extractor NOT called.
	scanDeniedReq := makeMultipartReq(t, "/api/groups/"+groupID+"/receipts/scan", "file", "r.jpg", "image/jpeg", jpegBytes, nil, cookie)
	scanDeniedRec := httptest.NewRecorder()
	router.ServeHTTP(scanDeniedRec, scanDeniedReq)
	if scanDeniedRec.Code != http.StatusCreated {
		t.Fatalf("quota-exhausted scan = %d, want 201 (body=%s)", scanDeniedRec.Code, scanDeniedRec.Body.String())
	}
	var fallback ScanReceiptResponse
	if err := json.NewDecoder(scanDeniedRec.Body).Decode(&fallback); err != nil {
		t.Fatalf("decode quota fallback scan: %v", err)
	}
	if fallback.ParserMode != receipt.ModeAttachOnly || fallback.Items == nil || len(fallback.Items) != 0 || fallback.SuggestedTags == nil || fallback.SuggestedCategory != "" || !strings.HasPrefix(fallback.ReceiptURI, "local://") {
		t.Fatalf("unexpected quota fallback scan: %+v", fallback)
	}
	if len(fallback.Warnings) == 0 || !strings.Contains(strings.ToLower(fallback.Warnings[0]), "hourly ai scan quota") {
		t.Fatalf("expected hourly quota warning, got %v", fallback.Warnings)
	}
	if recExt.calls.Load() != 1 {
		t.Fatalf("expected quota-exhausted scan not to invoke Gemini extractor, calls=%d", recExt.calls.Load())
	}

	// Attach-only scan (allow_gemini=false) must STILL succeed after Gemini quota is exhausted.
	attachAfterReq := makeMultipartReq(t, "/api/groups/"+groupID+"/receipts/scan", "file", "r.jpg", "image/jpeg", jpegBytes, map[string]string{"allow_gemini": "false"}, cookie)
	attachAfterRec := httptest.NewRecorder()
	router.ServeHTTP(attachAfterRec, attachAfterReq)
	if attachAfterRec.Code != http.StatusCreated {
		t.Fatalf("attach-only scan after gemini exhaustion = %d, want 201 (%s)", attachAfterRec.Code, attachAfterRec.Body.String())
	}

	// Next Gemini PDF -> 429 with positive integer Retry-After, extractor NOT called.
	pdfDeniedReq := makeMultipartReq(t, "/api/groups/"+groupID+"/imports/parse", "file", "scan.pdf", "application/pdf", unstructuredPDF, map[string]string{"allow_gemini_pdf": "true"}, cookie)
	pdfDeniedRec := httptest.NewRecorder()
	router.ServeHTTP(pdfDeniedRec, pdfDeniedReq)
	if pdfDeniedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("denied gemini PDF = %d (body=%s)", pdfDeniedRec.Code, pdfDeniedRec.Body.String())
	}
	assertPositiveRetryAfter(t, pdfDeniedRec, "denied gemini PDF")
	if pdfExt.calls.Load() != 1 {
		t.Fatalf("expected denied PDF not to invoke Gemini extractor, calls=%d", pdfExt.calls.Load())
	}

	// Storage cap returns 507 before calling Gemini or storing avatar/receipt.
	capExt := &quotaReceiptStub{}
	capCfg := QuotaConfig{
		GeminiUserHourlyLimit:  10,
		GeminiUserDailyLimit:   10,
		GeminiGlobalDailyLimit: 10,
		UploadUserHourlyCount:  10,
		UploadUserDailyBytes:   50 << 20,
		MaxAttachmentsBytes:    int64(len(jpegBytes)) - 1,
	}
	capRouter, _, _, _, _, capCookie, capGroupID := setupQuotaTestServer(t, capCfg, "", capExt, nil)

	capScanReq := makeMultipartReq(t, "/api/groups/"+capGroupID+"/receipts/scan", "file", "r.jpg", "image/jpeg", jpegBytes, map[string]string{"allow_gemini": "true"}, capCookie)
	capScanRec := httptest.NewRecorder()
	capRouter.ServeHTTP(capScanRec, capScanReq)
	if capScanRec.Code != http.StatusInsufficientStorage {
		t.Fatalf("storage cap receipt scan = %d, want 507 (body=%s)", capScanRec.Code, capScanRec.Body.String())
	}
	if capExt.calls.Load() != 0 {
		t.Fatalf("expected storage cap check to skip Gemini call, calls=%d", capExt.calls.Load())
	}

	capAvatarReq := makeMultipartReq(t, "/api/auth/me/avatar", "file", "a.jpg", "image/jpeg", jpegBytes, nil, capCookie)
	capAvatarRec := httptest.NewRecorder()
	capRouter.ServeHTTP(capAvatarRec, capAvatarReq)
	if capAvatarRec.Code != http.StatusInsufficientStorage {
		t.Fatalf("storage cap avatar upload = %d, want 507 (body=%s)", capAvatarRec.Code, capAvatarRec.Body.String())
	}

	// Avatar upload quota 429 includes positive integer Retry-After.
	avCfg := QuotaConfig{
		UploadUserHourlyCount: 1,
		UploadUserDailyBytes:  50 << 20,
		MaxAttachmentsBytes:   50 << 20,
	}
	avRouter, _, _, _, _, avCookie, _ := setupQuotaTestServer(t, avCfg, "", nil, nil)
	avRec1 := httptest.NewRecorder()
	avRouter.ServeHTTP(avRec1, makeMultipartReq(t, "/api/auth/me/avatar", "file", "a.jpg", "image/jpeg", jpegBytes, nil, avCookie))
	if avRec1.Code != http.StatusOK {
		t.Fatalf("first avatar upload = %d (%s)", avRec1.Code, avRec1.Body.String())
	}
	avRec2 := httptest.NewRecorder()
	avRouter.ServeHTTP(avRec2, makeMultipartReq(t, "/api/auth/me/avatar", "file", "a.jpg", "image/jpeg", jpegBytes, nil, avCookie))
	if avRec2.Code != http.StatusTooManyRequests {
		t.Fatalf("second avatar upload = %d, want 429 (%s)", avRec2.Code, avRec2.Body.String())
	}
	assertPositiveRetryAfter(t, avRec2, "avatar upload quota 429")
}

func assertPositiveRetryAfter(t *testing.T, rec *httptest.ResponseRecorder, label string) {
	t.Helper()
	raw := rec.Header().Get("Retry-After")
	if raw == "" {
		t.Fatalf("%s: missing Retry-After header", label)
	}
	var sec int
	if _, err := fmt.Sscanf(raw, "%d", &sec); err != nil || sec < 1 || fmt.Sprintf("%d", sec) != raw {
		t.Fatalf("%s: Retry-After = %q, want positive integer seconds", label, raw)
	}
}

func TestMaxKeysEnforcedWhenDailyCapDisabled(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	gq := newGeminiQuota(5, 0, 0)
	gq.nowFn = func() time.Time { return now }
	gq.maxKeys = 2
	if ok, _, _ := gq.allow("u1", "receipt_scan", "mock"); !ok {
		t.Fatal("gq u1 should pass")
	}
	if ok, _, _ := gq.allow("u2", "receipt_scan", "mock"); !ok {
		t.Fatal("gq u2 should pass")
	}
	if ok, reason, retry := gq.allow("u3", "receipt_scan", "mock"); ok || reason != "key_capacity" || retry < 1 {
		t.Fatalf("gq u3 want key_capacity denial when daily cap=0, got (%t, %q, %d)", ok, reason, retry)
	}

	uq := newUploadQuota(5, 0)
	uq.nowFn = func() time.Time { return now }
	uq.maxKeys = 2
	if ok, _, _ := uq.allow("u1", 10); !ok {
		t.Fatal("uq u1 should pass")
	}
	if ok, _, _ := uq.allow("u2", 10); !ok {
		t.Fatal("uq u2 should pass")
	}
	if ok, reason, retry := uq.allow("u3", 10); ok || reason != "key_capacity" || retry < 1 {
		t.Fatalf("uq u3 want key_capacity denial when daily bytes=0, got (%t, %q, %d)", ok, reason, retry)
	}
}

func TestFXEndpointUncachedRateLimitAllowsCacheHits(t *testing.T) {
	var hits atomic.Int32
	fxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		d := r.URL.Query().Get("date")
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"base":"JPY","quote":"USD","date":%q,"rate":0.0065}`, d)
	}))
	defer fxSrv.Close()

	qCfg := QuotaConfig{
		FXUserPerMinLimit:   1,
		FXGlobalPerMinLimit: 10,
	}
	router, _, _, _, _, cookie, groupID := setupQuotaTestServer(t, qCfg, fxSrv.URL, nil, nil)

	// First uncached lookup succeeds.
	req1 := httptest.NewRequest(http.MethodGet, "/api/fx/rate?base=JPY&quote=USD&date=2026-12-20", nil)
	req1.AddCookie(cookie)
	rec1 := httptest.NewRecorder()
	router.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first FX lookup = %d (%s)", rec1.Code, rec1.Body.String())
	}

	// Repeat cached lookup succeeds even though per-user FX limiter is exhausted.
	req2 := httptest.NewRequest(http.MethodGet, "/api/fx/rate?base=JPY&quote=USD&date=2026-12-20", nil)
	req2.AddCookie(cookie)
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("cached FX lookup = %d, want 200 (%s)", rec2.Code, rec2.Body.String())
	}

	// Second distinct uncached date hits 429 with positive integer Retry-After.
	req3 := httptest.NewRequest(http.MethodGet, "/api/fx/rate?base=JPY&quote=USD&date=2026-12-19", nil)
	req3.AddCookie(cookie)
	rec3 := httptest.NewRecorder()
	router.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusTooManyRequests {
		t.Fatalf("second uncached FX lookup = %d, want 429 (%s)", rec3.Code, rec3.Body.String())
	}
	assertPositiveRetryAfter(t, rec3, "GET /api/fx/rate 429")

	// Expense creation calling resolveFXInput also returns 429 with Retry-After on uncached miss.
	expBody := `{"description":"Ramen","expense_date":"2026-12-18","amount_minor":1500,"currency":"JPY","paid_by_user_id":"u_quota"}`
	expReq := httptest.NewRequest(http.MethodPost, "/api/groups/"+groupID+"/expenses", bytes.NewBufferString(expBody))
	expReq.Header.Set("Content-Type", "application/json")
	expReq.AddCookie(cookie)
	expRec := httptest.NewRecorder()
	router.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusTooManyRequests {
		t.Fatalf("resolveFXInput 429 = %d, want 429 (%s)", expRec.Code, expRec.Body.String())
	}
	assertPositiveRetryAfter(t, expRec, "POST expense resolveFXInput 429")

	if hits.Load() != 1 {
		t.Fatalf("expected 1 upstream FX HTTP call, got %d", hits.Load())
	}
}

func TestRunAttachmentGCConservativeSafety(t *testing.T) {
	ctx := context.Background()
	sqlDB := OpenTestDB(t)
	rootDir := t.TempDir()
	store, err := storage.NewLocalStorage(rootDir)
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	defer func() { _ = store.Close() }()

	queries := sqlc.New(sqlDB)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-DefaultAttachmentGCMinAge)
	oldTime := now.Add(-25 * time.Hour)
	recentTime := now.Add(-2 * time.Hour)
	oldStr := oldTime.Format(db.FixedWidthRFC3339Layout)
	recentStr := recentTime.Format(db.FixedWidthRFC3339Layout)

	putWithTime := func(id string, modTime time.Time, createAttRow bool, createdAt string) string {
		t.Helper()
		uri, err := store.Put(ctx, id, []byte("payload-"+id))
		if err != nil {
			t.Fatalf("put %s: %v", id, err)
		}
		if err := os.Chtimes(filepath.Join(rootDir, id), modTime, modTime); err != nil {
			t.Fatalf("chtimes %s: %v", id, err)
		}
		if createAttRow {
			if _, err := queries.CreateAttachment(ctx, sqlc.CreateAttachmentParams{
				ID: id, GroupID: "g_gc", Uri: uri, ContentType: "image/jpeg", SizeBytes: 10, UploadedBy: "u_gc", CreatedAt: createdAt,
			}); err != nil {
				t.Fatalf("create attachment row %s: %v", id, err)
			}
		}
		return uri
	}

	// Seed user with avatar_uri (NOT in attachments table, >24h old).
	avatarURI := putWithTime("avatar_keep.jpg", oldTime, false, "")
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO users (id, email, name, avatar_uri, created_at) VALUES (?, ?, ?, ?, ?)`,
		"u_gc", "gc@example.com", "GC User", avatarURI, oldStr); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if _, err := queries.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID: "g_gc", Name: "GC Group", DefaultSplitMode: "equal", DefaultSplitConfigJson: "{}", CategoryIconsJson: "{}", CreatedAt: oldStr,
	}); err != nil {
		t.Fatalf("insert group: %v", err)
	}

	// Active expense receipt (>24h old) -> KEEP (protected).
	activeURI := putWithTime("active_keep.jpg", oldTime, true, oldStr)
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, paid_by_user_id, split_mode, receipt_uri, created_by, created_at, updated_at)
		VALUES ('e_active', 'g_gc', 'Active', '2026-12-20', 100, 'u_gc', 'equal', ?, 'u_gc', ?, ?)`, activeURI, oldStr, oldStr); err != nil {
		t.Fatalf("insert active expense: %v", err)
	}
	// Page 2 attachment referenced ONLY via expense_attachments (>24h old) -> KEEP (protected).
	page2URI := putWithTime("active_page2_keep.jpg", oldTime, true, oldStr)
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO expense_attachments (expense_id, attachment_uri, position, created_at) VALUES ('e_active', ?, 1, ?)`, page2URI, oldStr); err != nil {
		t.Fatalf("insert page2 expense_attachment: %v", err)
	}

	// Soft-deleted expense receipt (>24h old) -> KEEP (protected, must remain restorable).
	deletedExpURI := putWithTime("softdel_keep.jpg", oldTime, true, oldStr)
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, paid_by_user_id, split_mode, receipt_uri, deleted_at, created_by, created_at, updated_at)
		VALUES ('e_softdel', 'g_gc', 'Deleted', '2026-12-20', 100, 'u_gc', 'equal', ?, ?, 'u_gc', ?, ?)`, deletedExpURI, oldStr, oldStr, oldStr); err != nil {
		t.Fatalf("insert soft-deleted expense: %v", err)
	}

	// Active import draft -> must stay untouched.
	if _, err := queries.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
		ID: "draft_1", OwnerUserID: "u_gc", TargetGroupID: "g_gc", Source: "generic", ParserMode: "local_csv",
		FilenameHint: "stmt.csv", WarningsJson: "[]", CreatedAt: oldStr, UpdatedAt: oldStr,
	}); err != nil {
		t.Fatalf("insert draft: %v", err)
	}

	// Unreferenced file <24h -> KEEP (recent #1).
	putWithTime("recent_orphan.jpg", recentTime, true, recentStr)

	// Unreferenced file at exact cutoff boundary (ModTime == cutoff) -> KEEP (recent #2).
	putWithTime("boundary_keep.jpg", cutoff, true, oldStr)

	// Unreferenced file old mtime on disk, but recent DB created_at -> KEEP (recent #3).
	putWithTime("skew_recent_row.jpg", oldTime, true, recentStr)

	// Symmetric skew: unreferenced file <24h mtime on disk, but old DB created_at -> KEEP (recent #4).
	putWithTime("skew_recent_file.jpg", recentTime, true, oldStr)

	// Unreferenced file with unparseable created_at -> KEEP (recent #5, fail-closed).
	putWithTime("bad_ts_keep.jpg", oldTime, true, "not-a-timestamp")

	// Unreferenced file >24h with matching old DB row -> DELETE both file & DB row.
	oldOrphanURI := putWithTime("old_orphan.jpg", oldTime, true, oldStr)

	// Disk-only unreferenced orphan >24h (no DB row) -> DELETE file.
	putWithTime("disk_only_orphan.jpg", oldTime, false, "")

	// Missing-file DB orphan row >24h -> DELETE DB row.
	missingURI := "local://missing_file_orphan.jpg"
	if _, err := queries.CreateAttachment(ctx, sqlc.CreateAttachmentParams{
		ID: "missing_file_orphan.jpg", GroupID: "g_gc", Uri: missingURI, ContentType: "image/jpeg", SizeBytes: 10, UploadedBy: "u_gc", CreatedAt: oldStr,
	}); err != nil {
		t.Fatalf("insert missing-file row: %v", err)
	}

	// Missing-file DB rows that MUST be preserved: recent (#6), malformed ts (#7), and referenced (#5 protected).
	missingRecentURI := "local://missing_recent.jpg"
	if _, err := queries.CreateAttachment(ctx, sqlc.CreateAttachmentParams{
		ID: "missing_recent.jpg", GroupID: "g_gc", Uri: missingRecentURI, ContentType: "image/jpeg", SizeBytes: 10, UploadedBy: "u_gc", CreatedAt: recentStr,
	}); err != nil {
		t.Fatalf("insert missing-recent row: %v", err)
	}
	missingBadTSURI := "local://missing_bad_ts.jpg"
	if _, err := queries.CreateAttachment(ctx, sqlc.CreateAttachmentParams{
		ID: "missing_bad_ts.jpg", GroupID: "g_gc", Uri: missingBadTSURI, ContentType: "image/jpeg", SizeBytes: 10, UploadedBy: "u_gc", CreatedAt: "bad-ts",
	}); err != nil {
		t.Fatalf("insert missing-bad-ts row: %v", err)
	}
	missingRefURI := "local://missing_referenced.jpg"
	if _, err := queries.CreateAttachment(ctx, sqlc.CreateAttachmentParams{
		ID: "missing_referenced.jpg", GroupID: "g_gc", Uri: missingRefURI, ContentType: "image/jpeg", SizeBytes: 10, UploadedBy: "u_gc", CreatedAt: oldStr,
	}); err != nil {
		t.Fatalf("insert missing-referenced row: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO expenses (id, group_id, description, expense_date, amount_minor, paid_by_user_id, split_mode, receipt_uri, created_by, created_at, updated_at)
		VALUES ('e_missing_ref', 'g_gc', 'Ref', '2026-12-20', 100, 'u_gc', 'equal', ?, 'u_gc', ?, ?)`, missingRefURI, oldStr, oldStr); err != nil {
		t.Fatalf("insert missing-ref expense: %v", err)
	}

	// Symlink escaping root and invalid filename -> SKIP safely.
	outsideTarget := filepath.Join(t.TempDir(), "outside.jpg")
	if err := os.WriteFile(outsideTarget, []byte("keep-me"), 0o600); err != nil {
		t.Fatalf("write outside target: %v", err)
	}
	if err := os.Symlink(outsideTarget, filepath.Join(rootDir, "symlink_orphan.jpg")); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	_ = os.Chtimes(filepath.Join(rootDir, "symlink_orphan.jpg"), oldTime, oldTime)
	if err := os.WriteFile(filepath.Join(rootDir, ".hidden_old.jpg"), []byte("keep"), 0o600); err != nil {
		t.Fatalf("write dotfile: %v", err)
	}
	_ = os.Chtimes(filepath.Join(rootDir, ".hidden_old.jpg"), oldTime, oldTime)

	res, err := RunAttachmentGC(ctx, sqlDB, store, now, DefaultAttachmentGCMinAge)
	if err != nil {
		t.Fatalf("RunAttachmentGC error: %v", err)
	}
	if res.ScannedFiles != 11 || res.DeletedFiles != 2 || res.DeletedRows != 2 ||
		res.SkippedProtected != 5 || res.SkippedRecent != 7 || res.Errors != 0 {
		t.Fatalf("unexpected GC result: %+v", res)
	}

	for _, mustExist := range []string{
		"avatar_keep.jpg",
		"active_keep.jpg",
		"active_page2_keep.jpg",
		"softdel_keep.jpg",
		"recent_orphan.jpg",
		"boundary_keep.jpg",
		"skew_recent_row.jpg",
		"skew_recent_file.jpg",
		"bad_ts_keep.jpg",
		".hidden_old.jpg",
	} {
		if _, err := os.Stat(filepath.Join(rootDir, mustExist)); err != nil {
			t.Errorf("expected %s to be preserved, stat err=%v", mustExist, err)
		}
	}
	if _, err := os.Stat(outsideTarget); err != nil {
		t.Errorf("expected outside symlink target preserved: %v", err)
	}
	for _, mustBeGone := range []string{"old_orphan.jpg", "disk_only_orphan.jpg"} {
		if _, err := os.Stat(filepath.Join(rootDir, mustBeGone)); !os.IsNotExist(err) {
			t.Errorf("expected %s deleted, stat err=%v", mustBeGone, err)
		}
	}
	for _, goneURI := range []string{oldOrphanURI, missingURI} {
		if _, err := queries.GetAttachmentByURI(ctx, goneURI); err == nil {
			t.Errorf("expected DB row %s deleted", goneURI)
		}
	}
	for _, keptURI := range []string{missingRecentURI, missingBadTSURI, missingRefURI, page2URI} {
		if _, err := queries.GetAttachmentByURI(ctx, keptURI); err != nil {
			t.Errorf("expected DB row %s preserved, err=%v", keptURI, err)
		}
	}
	var draftCount int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM import_drafts WHERE id = 'draft_1'`).Scan(&draftCount); err != nil || draftCount != 1 {
		t.Fatalf("expected active import draft preserved, count=%d err=%v", draftCount, err)
	}

	// Verify background worker executes a sweep deterministically and exits cleanly on cancel.
	swept := make(chan struct{}, 1)
	wCtx, cancel := context.WithCancel(context.Background())
	wait := StartAttachmentGCWorker(wCtx, sqlDB, store, AttachmentGCConfig{
		MinAge:       DefaultAttachmentGCMinAge,
		Interval:     time.Hour,
		InitialDelay: 0,
		NowFn: func() time.Time {
			select {
			case swept <- struct{}{}:
			default:
			}
			return now
		},
	})
	select {
	case <-swept:
	case <-time.After(2 * time.Second):
		cancel()
		wait()
		t.Fatal("timed out waiting for GC worker initial sweep")
	}
	cancel()
	wait()

	// Verify canceling during InitialDelay exits immediately without running a sweep.
	delaySwept := make(chan struct{}, 1)
	dCtx, dCancel := context.WithCancel(context.Background())
	dWait := StartAttachmentGCWorker(dCtx, sqlDB, store, AttachmentGCConfig{
		MinAge:       DefaultAttachmentGCMinAge,
		Interval:     time.Hour,
		InitialDelay: time.Hour,
		NowFn: func() time.Time {
			select {
			case delaySwept <- struct{}{}:
			default:
			}
			return now
		},
	})
	dCancel()
	dWait()
	select {
	case <-delaySwept:
		t.Fatal("GC worker must not run a sweep when canceled during InitialDelay")
	default:
	}
}
