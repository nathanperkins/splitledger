package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/receipt"
	"github.com/nathanperkins/splitledger/internal/storage"
)

func doBearerMultiUpload(t *testing.T, h *testHarness, bearerToken string, files []struct {
	name string
	ct   string
	data []byte
}) *httptest.ResponseRecorder {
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
	req := httptest.NewRequest(http.MethodPost, "/api/receipt-intake", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func TestReceiptIntakeTokenLifecycleWriteOnlyAndScan(t *testing.T) {
	h := newReceiptTestHarness(t, receipt.NewScanner("", ""))
	g := mustCreateGroup(t, h, "Household", []string{h.sam.Email}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	// 1. Initially inactive.
	stReq := httptest.NewRequest(http.MethodGet, "/api/users/me/receipt-intake-token", nil)
	stReq.AddCookie(alexCookie)
	stRes := httptest.NewRecorder()
	h.router.ServeHTTP(stRes, stReq)
	if stRes.Code != http.StatusOK {
		t.Fatalf("GET intake token status = %d: %s", stRes.Code, stRes.Body.String())
	}
	var st api.ReceiptIntakeTokenStatusDTO
	if err := json.Unmarshal(stRes.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if st.Active {
		t.Fatalf("expected inactive initially, got %+v", st)
	}

	// 2. Generate token — plaintext returned once; DB stores SHA-256 hash only.
	createReq := httptest.NewRequest(http.MethodPost, "/api/users/me/receipt-intake-token", nil)
	createReq.AddCookie(alexCookie)
	createRes := httptest.NewRecorder()
	h.router.ServeHTTP(createRes, createReq)
	if createRes.Code != http.StatusOK {
		t.Fatalf("POST intake token = %d: %s", createRes.Code, createRes.Body.String())
	}
	var created api.ReceiptIntakeTokenCreatedDTO
	if err := json.Unmarshal(createRes.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created token: %v", err)
	}
	if !strings.HasPrefix(created.Token, "sl_intake_") || created.TokenPrefix == "" {
		t.Fatalf("unexpected token format: %+v", created)
	}
	var storedHash string
	if err := h.db.QueryRow(`SELECT token_hash FROM receipt_intake_tokens WHERE user_id = ? AND revoked_at IS NULL`, h.alex.ID).Scan(&storedHash); err != nil {
		t.Fatalf("query stored hash: %v", err)
	}
	if storedHash == created.Token || strings.Contains(storedHash, created.Token[:12]) || len(storedHash) != 64 {
		t.Fatalf("expected 64-char SHA-256 hash without plaintext, got %q", storedHash)
	}

	// 3. Write-only enforcement: intake token MUST NOT work on other /api/* endpoints.
	for _, path := range []string{"/api/groups", "/api/auth/me", "/api/attachments/nonexistent.jpg", "/api/users/me/receipt-intake-token"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+created.Token)
		res := httptest.NewRecorder()
		h.router.ServeHTTP(res, req)
		if res.Code != http.StatusUnauthorized {
			t.Fatalf("intake token GET %s = %d, want 401", path, res.Code)
		}
	}

	// 4. Reject missing/bad token and session cookie without Bearer token on POST /api/receipt-intake.
	cookieOnly := httptest.NewRequest(http.MethodPost, "/api/receipt-intake", nil)
	cookieOnly.AddCookie(alexCookie)
	cookieOnlyRes := httptest.NewRecorder()
	h.router.ServeHTTP(cookieOnlyRes, cookieOnly)
	if cookieOnlyRes.Code != http.StatusUnauthorized {
		t.Fatalf("cookie-only POST /api/receipt-intake = %d, want 401", cookieOnlyRes.Code)
	}
	badTokRes := doBearerMultiUpload(t, h, "sl_intake_badtoken", []struct {
		name string
		ct   string
		data []byte
	}{{name: "r.jpg", ct: "image/jpeg", data: sampleJPEG}})
	if badTokRes.Code != http.StatusUnauthorized {
		t.Fatalf("bad token POST /api/receipt-intake = %d, want 401", badTokRes.Code)
	}

	// 5. Reject corrupt PDF (422) and >10 files (422).
	badPDFRes := doBearerMultiUpload(t, h, created.Token, []struct {
		name string
		ct   string
		data []byte
	}{{name: "bad.pdf", ct: "application/pdf", data: []byte("%PDF-1.4 truncated")}})
	if badPDFRes.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad PDF intake = %d, want 422", badPDFRes.Code)
	}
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
	if rec := doBearerMultiUpload(t, h, created.Token, tooMany); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("11 files intake = %d, want 422", rec.Code)
	}

	// 6. Valid multi-file upload (JPEG + PDF) -> 201 + open_url.
	validPDF := []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n")
	upRes := doBearerMultiUpload(t, h, created.Token, []struct {
		name string
		ct   string
		data []byte
	}{
		{name: "p1.jpg", ct: "image/jpeg", data: sampleJPEG},
		{name: "p2.pdf", ct: "application/pdf", data: validPDF},
	})
	if upRes.Code != http.StatusCreated {
		t.Fatalf("valid intake upload = %d: %s", upRes.Code, upRes.Body.String())
	}
	var up api.ReceiptIntakeUploadResponse
	if err := json.Unmarshal(upRes.Body.Bytes(), &up); err != nil {
		t.Fatalf("decode upload: %v", err)
	}
	if up.FileCount != 2 || !strings.Contains(up.OpenURL, "intake_id="+url.QueryEscape(up.IntakeID)) {
		t.Fatalf("unexpected upload response: %+v", up)
	}

	// 7. Cross-user GET returns 404; owner GET returns 200 with 2 files.
	otherGet := httptest.NewRequest(http.MethodGet, "/api/receipt-intake/"+up.IntakeID, nil)
	otherGet.AddCookie(samCookie)
	otherGetRes := httptest.NewRecorder()
	h.router.ServeHTTP(otherGetRes, otherGet)
	if otherGetRes.Code != http.StatusNotFound {
		t.Fatalf("other user GET intake = %d, want 404", otherGetRes.Code)
	}
	ownGet := httptest.NewRequest(http.MethodGet, "/api/receipt-intake/"+up.IntakeID, nil)
	ownGet.AddCookie(alexCookie)
	ownGetRes := httptest.NewRecorder()
	h.router.ServeHTTP(ownGetRes, ownGet)
	if ownGetRes.Code != http.StatusOK {
		t.Fatalf("owner GET intake = %d: %s", ownGetRes.Code, ownGetRes.Body.String())
	}
	var staged api.StagedReceiptIntakeDTO
	if err := json.Unmarshal(ownGetRes.Body.Bytes(), &staged); err != nil || len(staged.Files) != 2 {
		t.Fatalf("unexpected staged intake: %+v err=%v", staged, err)
	}

	// 8. Scan-intake rejects non-member (403) and duplicate file_ids (422).
	nonMemScan := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/groups/%s/receipts/scan-intake/%s", g.ID, up.IntakeID), strings.NewReader(`{}`))
	nonMemScan.Header.Set("Content-Type", "application/json")
	nonMemScan.AddCookie(jordanCookie)
	nonMemScanRes := httptest.NewRecorder()
	h.router.ServeHTTP(nonMemScanRes, nonMemScan)
	if nonMemScanRes.Code != http.StatusForbidden {
		t.Fatalf("non-member scan-intake = %d, want 403", nonMemScanRes.Code)
	}
	dupBody := fmt.Sprintf(`{"file_ids":[%q,%q]}`, staged.Files[0].ID, staged.Files[0].ID)
	dupScan := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/groups/%s/receipts/scan-intake/%s", g.ID, up.IntakeID), strings.NewReader(dupBody))
	dupScan.Header.Set("Content-Type", "application/json")
	dupScan.AddCookie(alexCookie)
	dupScanRes := httptest.NewRecorder()
	h.router.ServeHTTP(dupScanRes, dupScan)
	if dupScanRes.Code != http.StatusUnprocessableEntity {
		t.Fatalf("duplicate file_ids scan-intake = %d, want 422 (body=%s)", dupScanRes.Code, dupScanRes.Body.String())
	}

	// 9. Queue scan: scan file 1 with keep_open=true, then file 2 consuming intake.
	q1Body := fmt.Sprintf(`{"file_ids":[%q],"keep_open":true}`, staged.Files[0].ID)
	q1Req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/groups/%s/receipts/scan-intake/%s", g.ID, up.IntakeID), strings.NewReader(q1Body))
	q1Req.Header.Set("Content-Type", "application/json")
	q1Req.AddCookie(alexCookie)
	q1Res := httptest.NewRecorder()
	h.router.ServeHTTP(q1Res, q1Req)
	if q1Res.Code != http.StatusCreated {
		t.Fatalf("queue scan #1 = %d: %s", q1Res.Code, q1Res.Body.String())
	}
	q2Body := fmt.Sprintf(`{"file_ids":[%q],"keep_open":false}`, staged.Files[1].ID)
	q2Req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/groups/%s/receipts/scan-intake/%s", g.ID, up.IntakeID), strings.NewReader(q2Body))
	q2Req.Header.Set("Content-Type", "application/json")
	q2Req.AddCookie(alexCookie)
	q2Res := httptest.NewRecorder()
	h.router.ServeHTTP(q2Res, q2Req)
	if q2Res.Code != http.StatusCreated {
		t.Fatalf("queue scan #2 = %d: %s", q2Res.Code, q2Res.Body.String())
	}
	var q2Scan api.ScanReceiptResponse
	_ = json.Unmarshal(q2Res.Body.Bytes(), &q2Scan)
	if q2Scan.ContentType != "application/pdf" {
		t.Fatalf("expected PDF content type on file 2, got %q", q2Scan.ContentType)
	}

	// Consumed intake returns 410.
	goneGet := httptest.NewRequest(http.MethodGet, "/api/receipt-intake/"+up.IntakeID, nil)
	goneGet.AddCookie(alexCookie)
	goneGetRes := httptest.NewRecorder()
	h.router.ServeHTTP(goneGetRes, goneGet)
	if goneGetRes.Code != http.StatusGone {
		t.Fatalf("consumed GET intake = %d, want 410", goneGetRes.Code)
	}

	// 10. Rotate revokes old token; revoke disables new token.
	rotReq := httptest.NewRequest(http.MethodPost, "/api/users/me/receipt-intake-token", nil)
	rotReq.AddCookie(alexCookie)
	rotRes := httptest.NewRecorder()
	h.router.ServeHTTP(rotRes, rotReq)
	var rotated api.ReceiptIntakeTokenCreatedDTO
	_ = json.Unmarshal(rotRes.Body.Bytes(), &rotated)
	if rotated.Token == created.Token {
		t.Fatal("expected rotated token to differ from original")
	}
	oldTokRes := doBearerMultiUpload(t, h, created.Token, []struct {
		name string
		ct   string
		data []byte
	}{{name: "old.jpg", ct: "image/jpeg", data: sampleJPEG}})
	if oldTokRes.Code != http.StatusUnauthorized {
		t.Fatalf("old token after rotate = %d, want 401", oldTokRes.Code)
	}

	revReq := httptest.NewRequest(http.MethodDelete, "/api/users/me/receipt-intake-token", nil)
	revReq.AddCookie(alexCookie)
	revRes := httptest.NewRecorder()
	h.router.ServeHTTP(revRes, revReq)
	if revRes.Code != http.StatusOK {
		t.Fatalf("DELETE intake token = %d: %s", revRes.Code, revRes.Body.String())
	}
	afterRevRes := doBearerMultiUpload(t, h, rotated.Token, []struct {
		name string
		ct   string
		data []byte
	}{{name: "rev.jpg", ct: "image/jpeg", data: sampleJPEG}})
	if afterRevRes.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token upload = %d, want 401", afterRevRes.Code)
	}
}

func TestReceiptIntakeGCProtectsActiveAndSweepsExpired(t *testing.T) {
	ctx := context.Background()
	sqlDB := api.OpenTestDB(t)
	rootDir := t.TempDir()
	store, err := storage.NewLocalStorage(rootDir)
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	defer func() { _ = store.Close() }()

	queries := sqlc.New(sqlDB)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	oldTime := now.Add(-25 * time.Hour)
	oldStr := oldTime.Format(db.FixedWidthRFC3339Layout)
	futureStr := now.Add(20 * time.Minute).Format(db.FixedWidthRFC3339Layout)
	pastStr := now.Add(-5 * time.Minute).Format(db.FixedWidthRFC3339Layout)

	_, err = queries.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_int", Email: "int@example.com", Name: "Int", CreatedAt: oldStr})
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	activeURI, _ := store.Put(ctx, "staged_active.jpg", []byte("active"))
	_ = os.Chtimes(filepath.Join(rootDir, "staged_active.jpg"), oldTime, oldTime)
	expiredURI, _ := store.Put(ctx, "staged_expired.jpg", []byte("expired"))
	_ = os.Chtimes(filepath.Join(rootDir, "staged_expired.jpg"), oldTime, oldTime)

	_, _ = queries.CreateStagedReceiptIntake(ctx, sqlc.CreateStagedReceiptIntakeParams{ID: "in_active", UserID: "u_int", ExpiresAt: futureStr, CreatedAt: oldStr})
	_ = queries.CreateStagedReceiptIntakeFile(ctx, sqlc.CreateStagedReceiptIntakeFileParams{ID: "f_active", IntakeID: "in_active", SortOrder: 0, Filename: "a.jpg", ContentType: "image/jpeg", SizeBytes: 6, StorageUri: activeURI})
	_, _ = queries.CreateStagedReceiptIntake(ctx, sqlc.CreateStagedReceiptIntakeParams{ID: "in_expired", UserID: "u_int", ExpiresAt: pastStr, CreatedAt: oldStr})
	_ = queries.CreateStagedReceiptIntakeFile(ctx, sqlc.CreateStagedReceiptIntakeFileParams{ID: "f_expired", IntakeID: "in_expired", SortOrder: 0, Filename: "e.jpg", ContentType: "image/jpeg", SizeBytes: 7, StorageUri: expiredURI})

	if _, err := api.RunAttachmentGC(ctx, sqlDB, store, now, api.DefaultAttachmentGCMinAge); err != nil {
		t.Fatalf("RunAttachmentGC: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rootDir, "staged_active.jpg")); err != nil {
		t.Fatalf("expected active staged blob preserved, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(rootDir, "staged_expired.jpg")); !os.IsNotExist(err) {
		t.Fatalf("expected expired staged blob deleted, err=%v", err)
	}
}

func TestReceiptIntakeEdgeCasesAndSecurity(t *testing.T) {
	// 1. No PUBLIC_URL: spoofed X-Forwarded-Proto and Host MUST NOT influence open_url.
	h := newReceiptTestHarness(t, receipt.NewScanner("", ""))
	g := mustCreateGroup(t, h, "Household", []string{h.sam.Email}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)

	createReq := httptest.NewRequest(http.MethodPost, "/api/users/me/receipt-intake-token", nil)
	createReq.AddCookie(alexCookie)
	createRes := httptest.NewRecorder()
	h.router.ServeHTTP(createRes, createReq)
	var created api.ReceiptIntakeTokenCreatedDTO
	if err := json.Unmarshal(createRes.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created token: %v", err)
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", `form-data; name="files"; filename="../../evil\\receipt.jpg"`)
	hdr.Set("Content-Type", "image/jpeg")
	part, _ := mw.CreatePart(hdr)
	_, _ = part.Write(sampleJPEG)
	_ = mw.Close()
	spoofReq := httptest.NewRequest(http.MethodPost, "/api/receipt-intake", &buf)
	spoofReq.Host = "evil.example"
	spoofReq.Header.Set("X-Forwarded-Proto", "http")
	spoofReq.Header.Set("Content-Type", mw.FormDataContentType())
	spoofReq.Header.Set("Authorization", "Bearer "+created.Token)
	spoofRes := httptest.NewRecorder()
	h.router.ServeHTTP(spoofRes, spoofReq)
	if spoofRes.Code != http.StatusCreated {
		t.Fatalf("spoof-header upload = %d: %s", spoofRes.Code, spoofRes.Body.String())
	}
	var spoofUp api.ReceiptIntakeUploadResponse
	_ = json.Unmarshal(spoofRes.Body.Bytes(), &spoofUp)
	if !strings.HasPrefix(spoofUp.OpenURL, "/?intake_id=") {
		t.Fatalf("expected relative open_url without PUBLIC_URL, got %q", spoofUp.OpenURL)
	}

	// Verify filename was sanitized.
	getOwn := httptest.NewRequest(http.MethodGet, "/api/receipt-intake/"+spoofUp.IntakeID, nil)
	getOwn.AddCookie(alexCookie)
	getOwnRes := httptest.NewRecorder()
	h.router.ServeHTTP(getOwnRes, getOwn)
	var spoofStaged api.StagedReceiptIntakeDTO
	_ = json.Unmarshal(getOwnRes.Body.Bytes(), &spoofStaged)
	if len(spoofStaged.Files) != 1 || strings.ContainsAny(spoofStaged.Files[0].Filename, `/\`) {
		t.Fatalf("expected sanitized filename, got %+v", spoofStaged.Files)
	}

	// 2. Cross-user scan-intake by fellow group member (Sam in Household) returns 404.
	samScan := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/groups/%s/receipts/scan-intake/%s", g.ID, spoofUp.IntakeID), strings.NewReader(`{}`))
	samScan.Header.Set("Content-Type", "application/json")
	samScan.AddCookie(samCookie)
	samScanRes := httptest.NewRecorder()
	h.router.ServeHTTP(samScanRes, samScan)
	if samScanRes.Code != http.StatusNotFound {
		t.Fatalf("fellow member scan-intake = %d, want 404", samScanRes.Code)
	}

	// 3. Cross-user DELETE returns 404 and preserves intake; owner DELETE returns 200 and deletes blob.
	var stagedURI string
	if err := h.db.QueryRow(`SELECT storage_uri FROM staged_receipt_intake_files WHERE intake_id = ?`, spoofUp.IntakeID).Scan(&stagedURI); err != nil {
		t.Fatalf("query staged uri: %v", err)
	}
	samDel := httptest.NewRequest(http.MethodDelete, "/api/receipt-intake/"+spoofUp.IntakeID, nil)
	samDel.AddCookie(samCookie)
	samDelRes := httptest.NewRecorder()
	h.router.ServeHTTP(samDelRes, samDel)
	if samDelRes.Code != http.StatusNotFound {
		t.Fatalf("cross-user DELETE intake = %d, want 404", samDelRes.Code)
	}
	if rc, err := h.store.Open(context.Background(), stagedURI); err != nil {
		t.Fatalf("staged blob should survive cross-user DELETE: %v", err)
	} else {
		_ = rc.Close()
	}

	ownDel := httptest.NewRequest(http.MethodDelete, "/api/receipt-intake/"+spoofUp.IntakeID, nil)
	ownDel.AddCookie(alexCookie)
	ownDelRes := httptest.NewRecorder()
	h.router.ServeHTTP(ownDelRes, ownDel)
	if ownDelRes.Code != http.StatusOK {
		t.Fatalf("owner DELETE intake = %d: %s", ownDelRes.Code, ownDelRes.Body.String())
	}
	if _, err := h.store.Open(context.Background(), stagedURI); err == nil {
		t.Fatal("expected staged blob deleted after owner DELETE")
	}

	// 4. Expired intake returns 410 on both GET and POST scan-intake.
	expUpRes := doBearerMultiUpload(t, h, created.Token, []struct {
		name string
		ct   string
		data []byte
	}{{name: "exp.jpg", ct: "image/jpeg", data: sampleJPEG}})
	var expUp api.ReceiptIntakeUploadResponse
	_ = json.Unmarshal(expUpRes.Body.Bytes(), &expUp)
	pastStr := time.Now().UTC().Add(-10 * time.Minute).Format(db.FixedWidthRFC3339Layout)
	if _, err := h.db.Exec(`UPDATE staged_receipt_intakes SET expires_at = ? WHERE id = ?`, pastStr, expUp.IntakeID); err != nil {
		t.Fatalf("backdate expires_at: %v", err)
	}
	expGet := httptest.NewRequest(http.MethodGet, "/api/receipt-intake/"+expUp.IntakeID, nil)
	expGet.AddCookie(alexCookie)
	expGetRes := httptest.NewRecorder()
	h.router.ServeHTTP(expGetRes, expGet)
	if expGetRes.Code != http.StatusGone {
		t.Fatalf("expired GET intake = %d, want 410", expGetRes.Code)
	}
	expScan := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/groups/%s/receipts/scan-intake/%s", g.ID, expUp.IntakeID), strings.NewReader(`{}`))
	expScan.Header.Set("Content-Type", "application/json")
	expScan.AddCookie(alexCookie)
	expScanRes := httptest.NewRecorder()
	h.router.ServeHTTP(expScanRes, expScan)
	if expScanRes.Code != http.StatusGone {
		t.Fatalf("expired scan-intake = %d, want 410", expScanRes.Code)
	}

	// 5. keep_open=false with subset of file_ids marks intake consumed and deletes ALL remaining blobs.
	subUpRes := doBearerMultiUpload(t, h, created.Token, []struct {
		name string
		ct   string
		data []byte
	}{
		{name: "a.jpg", ct: "image/jpeg", data: sampleJPEG},
		{name: "b.jpg", ct: "image/jpeg", data: sampleJPEG},
	})
	var subUp api.ReceiptIntakeUploadResponse
	_ = json.Unmarshal(subUpRes.Body.Bytes(), &subUp)
	var firstFileID, firstURI, secondURI string
	rows, _ := h.db.Query(`SELECT id, storage_uri FROM staged_receipt_intake_files WHERE intake_id = ? ORDER BY sort_order ASC`, subUp.IntakeID)
	i := 0
	for rows.Next() {
		var fid, uri string
		_ = rows.Scan(&fid, &uri)
		if i == 0 {
			firstFileID, firstURI = fid, uri
		} else {
			secondURI = uri
		}
		i++
	}
	_ = rows.Close()
	subScan := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/groups/%s/receipts/scan-intake/%s", g.ID, subUp.IntakeID), strings.NewReader(fmt.Sprintf(`{"file_ids":[%q],"keep_open":false}`, firstFileID)))
	subScan.Header.Set("Content-Type", "application/json")
	subScan.AddCookie(alexCookie)
	subScanRes := httptest.NewRecorder()
	h.router.ServeHTTP(subScanRes, subScan)
	if subScanRes.Code != http.StatusCreated {
		t.Fatalf("subset keep_open=false scan = %d: %s", subScanRes.Code, subScanRes.Body.String())
	}
	for _, u := range []string{firstURI, secondURI} {
		if _, err := h.store.Open(context.Background(), u); err == nil {
			t.Fatalf("expected remaining staged blob %s deleted when keep_open=false", u)
		}
	}

	// 6. GC sweeps consumed_at IS NOT NULL rows and deletes their blobs.
	gcCtx := context.Background()
	consURI, _ := h.store.Put(gcCtx, "staged_consumed.jpg", []byte("consumed"))
	nowStr := time.Now().UTC().Format(db.FixedWidthRFC3339Layout)
	futureStr := time.Now().UTC().Add(30 * time.Minute).Format(db.FixedWidthRFC3339Layout)
	if _, err := h.db.Exec(`INSERT INTO staged_receipt_intakes (id, user_id, expires_at, consumed_at, created_at) VALUES ('in_cons', ?, ?, ?, ?)`, h.alex.ID, futureStr, nowStr, nowStr); err != nil {
		t.Fatalf("seed consumed intake: %v", err)
	}
	if _, err := h.db.Exec(`INSERT INTO staged_receipt_intake_files (id, intake_id, sort_order, filename, content_type, size_bytes, storage_uri) VALUES ('f_cons', 'in_cons', 0, 'c.jpg', 'image/jpeg', 8, ?)`, consURI); err != nil {
		t.Fatalf("seed consumed file: %v", err)
	}
	if _, err := api.RunAttachmentGC(gcCtx, h.db, h.store, time.Now().UTC(), api.DefaultAttachmentGCMinAge); err != nil {
		t.Fatalf("RunAttachmentGC consumed sweep: %v", err)
	}
	if _, err := h.store.Open(gcCtx, consURI); err == nil {
		t.Fatal("expected consumed staged blob deleted by GC")
	}

	// 7. Non-POST /api/receipt-intake is NOT exempt and is rejected by Chi with 405 Method Not Allowed.
	getIntakeEndpoint := httptest.NewRequest(http.MethodGet, "/api/receipt-intake", nil)
	getIntakeEndpointRes := httptest.NewRecorder()
	h.router.ServeHTTP(getIntakeEndpointRes, getIntakeEndpoint)
	if getIntakeEndpointRes.Code != http.StatusMethodNotAllowed {
		t.Fatalf("unauthenticated GET /api/receipt-intake = %d, want 405", getIntakeEndpointRes.Code)
	}
}

func TestReceiptIntakeDoesNotDoubleChargeUploadQuota(t *testing.T) {
	h := newReceiptTestHarness(t, receipt.NewScanner("", ""))
	qCfg := api.DefaultQuotaConfig()
	qCfg.UploadUserHourlyCount = 1
	qCfg.UploadUserDailyBytes = int64(len(sampleJPEG)) + 64
	r, _ := api.NewRouter(api.Deps{
		DB:       h.db,
		Queries:  h.queries,
		Sessions: h.sessions,
		Storage:  h.store,
		Receipts: receipt.NewScanner("", ""),
		Quota:    &qCfg,
		Env:      "development",
		DevAuth:  true,
	})
	h.router = r

	g := mustCreateGroup(t, h, "Quota Group", []string{h.sam.Email}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)

	createReq := httptest.NewRequest(http.MethodPost, "/api/users/me/receipt-intake-token", nil)
	createReq.AddCookie(alexCookie)
	createRes := httptest.NewRecorder()
	h.router.ServeHTTP(createRes, createReq)
	var created api.ReceiptIntakeTokenCreatedDTO
	_ = json.Unmarshal(createRes.Body.Bytes(), &created)

	upRes := doBearerMultiUpload(t, h, created.Token, []struct {
		name string
		ct   string
		data []byte
	}{{name: "one.jpg", ct: "image/jpeg", data: sampleJPEG}})
	if upRes.Code != http.StatusCreated {
		t.Fatalf("stage upload = %d: %s", upRes.Code, upRes.Body.String())
	}
	var up api.ReceiptIntakeUploadResponse
	_ = json.Unmarshal(upRes.Body.Bytes(), &up)

	scanReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/groups/%s/receipts/scan-intake/%s", g.ID, up.IntakeID), strings.NewReader(`{}`))
	scanReq.Header.Set("Content-Type", "application/json")
	scanReq.AddCookie(alexCookie)
	scanRes := httptest.NewRecorder()
	h.router.ServeHTTP(scanRes, scanReq)
	if scanRes.Code != http.StatusCreated {
		t.Fatalf("scan-intake with hourly limit=1 should succeed without double-charging quota, got %d: %s", scanRes.Code, scanRes.Body.String())
	}
}
