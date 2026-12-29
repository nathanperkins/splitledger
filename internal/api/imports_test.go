package api_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/push"
	"github.com/nathanperkins/splitledger/internal/statement"
	"github.com/nathanperkins/splitledger/internal/storage"
	"google.golang.org/genai"
	"google.golang.org/genai/interactions/models/apierrors"
	"google.golang.org/genai/interactions/models/interactions"
)

type spyStatementPDFExtractor struct {
	calls atomic.Int32
	res   statement.ParseResult
	err   error
}

func (s *spyStatementPDFExtractor) Extract(_ context.Context, _ statement.PDFExtractRequest) (statement.ParseResult, error) {
	s.calls.Add(1)
	return s.res, s.err
}

type importTestEnv struct {
	sqlDB      *sql.DB
	q          *sqlc.Queries
	sessions   *auth.SessionManager
	storageDir string
	store      *storage.LocalStorage
	pdfSpy     *spyStatementPDFExtractor
	pushSpy    *spyPushSender
	pushSvc    *push.Service
	server     *httptest.Server
	alex       sqlc.User
	sam        sqlc.User
	group      sqlc.Group
}

func newImportTestEnv(t *testing.T, enablePush bool) *importTestEnv {
	t.Helper()
	ctx := context.Background()

	sqlDB := api.OpenTestDB(t)

	dir := t.TempDir()
	store, err := storage.NewLocalStorage(dir)
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	sessions, err := auth.NewSessionManager([]byte("import-test-secret-32-bytes-ok!!"), false)
	if err != nil {
		t.Fatalf("session manager: %v", err)
	}

	q := sqlc.New(sqlDB)
	now := db.NowRFC3339()
	alex, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_alex", Email: "alex@example.com", Name: "Alex", CreatedAt: now})
	if err != nil {
		t.Fatalf("create alex: %v", err)
	}
	sam, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_sam", Email: "sam@example.com", Name: "Sam", CreatedAt: now})
	if err != nil {
		t.Fatalf("create sam: %v", err)
	}
	group, err := q.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID:                     "g_home",
		Name:                   "Household",
		DefaultSplitMode:       "equal",
		DefaultSplitConfigJson: "{}",
		SimplifyDebts:          1,
		CreatedAt:              now,
	})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	for _, uid := range []string{alex.ID, sam.ID} {
		if err := q.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
			GroupID:  group.ID,
			UserID:   uid,
			Role:     "member",
			JoinedAt: now,
		}); err != nil {
			t.Fatalf("add member %s: %v", uid, err)
		}
	}

	pdfSpy := &spyStatementPDFExtractor{
		res: statement.ParseResult{
			Source:     statement.SourcePDF,
			ParserMode: statement.ModeGeminiPDF,
			Rows: []statement.ParsedRow{
				{Date: "2026-12-20", Description: "BILT DINING", AmountMinor: 4500, IsRefund: false, SuggestedTags: []string{"dining"}},
			},
		},
	}

	var (
		pushSpy *spyPushSender
		pushSvc *push.Service
	)
	if enablePush {
		pushSpy = &spyPushSender{errFor: map[string]error{}}
		pushSvc = push.NewService(push.NewSQLCStore(q), pushSpy, "BEl62iUYgUivxIkv69yViEuiBIa-Ib9-SkvMeAtA3LFgDzkrxZJjSgSnfckjBJuBkr3qBUYIHBQFLXYp5Nksh8U")
		for _, sub := range []struct {
			id, userID, ep string
		}{
			{"ps_alex", alex.ID, "https://push.example.com/alex"},
			{"ps_sam", sam.ID, "https://push.example.com/sam"},
		} {
			if _, err := q.UpsertPushSubscription(ctx, sqlc.UpsertPushSubscriptionParams{
				ID:        sub.id,
				UserID:    sub.userID,
				Endpoint:  sub.ep,
				P256dh:    "k_" + sub.userID,
				Auth:      "a_" + sub.userID,
				UserAgent: "test",
				CreatedAt: now,
				UpdatedAt: now,
			}); err != nil {
				t.Fatalf("insert push sub %s: %v", sub.id, err)
			}
		}
	}

	router, _ := api.NewRouter(api.Deps{
		DB:           sqlDB,
		Queries:      q,
		Sessions:     sessions,
		Storage:      store,
		StatementPDF: pdfSpy,
		Push:         pushSvc,
		Env:          "test",
		DevAuth:      true,
	})
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	return &importTestEnv{
		sqlDB:      sqlDB,
		q:          q,
		sessions:   sessions,
		storageDir: dir,
		store:      store,
		pdfSpy:     pdfSpy,
		pushSpy:    pushSpy,
		pushSvc:    pushSvc,
		server:     srv,
		alex:       alex,
		sam:        sam,
		group:      group,
	}
}

func (e *importTestEnv) cookie(t *testing.T, userID string) *http.Cookie {
	t.Helper()
	tok, err := e.sessions.Sign(userID)
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return e.sessions.BuildCookie(tok)
}

func (e *importTestEnv) assertNoStoredFiles(t *testing.T) {
	t.Helper()
	entries, err := os.ReadDir(e.storageDir)
	if err != nil {
		t.Fatalf("read storage dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 files in attachment storage dir, found %d", len(entries))
	}
	var count int
	if err := e.sqlDB.QueryRow(`SELECT COUNT(*) FROM attachments`).Scan(&count); err != nil {
		t.Fatalf("count attachments: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected 0 rows in attachments table, found %d", count)
	}
}

func (e *importTestEnv) assertPrivateNoStore(t *testing.T, resp *http.Response) {
	t.Helper()
	if got := resp.Header.Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("Cache-Control = %q, want private, no-store", got)
	}
	if !strings.Contains(resp.Header.Get("Vary"), "Cookie") {
		t.Fatalf("Vary header = %q, want Cookie", resp.Header.Get("Vary"))
	}
}

func (e *importTestEnv) uploadStatement(t *testing.T, userID, filename string, data []byte, allowGeminiField string, fileFirst bool, extraHeaders map[string]string) (*http.Response, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	writeFile := func() {
		hdr := make(textproto.MIMEHeader)
		hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename))
		hdr.Set("Content-Type", "application/octet-stream")
		p, err := mw.CreatePart(hdr)
		if err != nil {
			t.Fatalf("create file part: %v", err)
		}
		if _, err := p.Write(data); err != nil {
			t.Fatalf("write file part: %v", err)
		}
	}
	writeToggle := func() {
		if allowGeminiField == "" {
			return
		}
		if err := mw.WriteField("allow_gemini_pdf", allowGeminiField); err != nil {
			t.Fatalf("write allow_gemini_pdf: %v", err)
		}
	}
	if fileFirst {
		writeFile()
		writeToggle()
	} else {
		writeToggle()
		writeFile()
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}

	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/groups/%s/imports/parse", e.server.URL, e.group.ID), &buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	if userID != "" {
		req.AddCookie(e.cookie(t, userID))
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, body
}

func (e *importTestEnv) doJSON(t *testing.T, method, path, userID string, body any) (*http.Response, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.server.URL+path, r)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if userID != "" {
		req.AddCookie(e.cookie(t, userID))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	data, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, data
}

func (e *importTestEnv) seedExpense(t *testing.T, desc, date string, amountMinor int64, tags []string) api.ExpenseDetailDTO {
	t.Helper()
	resp, body := e.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", e.group.ID), e.alex.ID, map[string]any{
		"description":     desc,
		"expense_date":    date,
		"amount_minor":    amountMinor,
		"paid_by_user_id": e.alex.ID,
		"tags":            tags,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("seed expense %q failed (%d): %s", desc, resp.StatusCode, string(body))
	}
	var out api.ExpenseDetailDTO
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode expense: %v", err)
	}
	return out
}

func TestImports_ParseAllCSVFormatsAndZeroRetention(t *testing.T) {
	env := newImportTestEnv(t, false)
	env.seedExpense(t, "Costco Wholesale Run", "2026-12-20", 14200, []string{"groceries"})
	env.seedExpense(t, "Trader Joe's Groceries", "2026-12-05", 12000, []string{"groceries"})

	cases := []struct {
		source string
		file   string
		csv    string
	}{
		{"usaa", `C:\Users\Alex\usaa` + "\u202e" + ".csv", "Date,Description,Original Description,Category,Amount,Status\n2026-12-21,COSTCO WHSE #0421,COSTCO WHSE #0421,Shopping,-142.00,Posted\n2026-12-19,TRADER JOE'S #122,TRADER JOE'S #122,Groceries,18.00,Posted\n2026-12-22,AUTOPAY PAYMENT - THANK YOU,AUTOPAY PAYMENT - THANK YOU,Payment,500.00,Posted\n"},
		{"citi", "citi.csv", "Status,Date,Description,Debit,Credit\nCleared,12/21/2026,COSTCO WHSE #0421,142.00,\nCleared,12/19/2026,TRADER JOE'S #122,,-18.00\nCleared,12/22/2026,ONLINE PAYMENT - THANK YOU,,-500.00\n"},
		{"usbank", "usbank.csv", "Date,Transaction,Name,Memo,Amount\n12/21/2026,DEBIT,COSTCO WHSE #0421,WAREHOUSE,-142.00\n12/19/2026,CREDIT,TRADER JOE'S #122,RETURN,18.00\n12/22/2026,CREDIT,PAYMENT RECEIVED,AUTOPAY,500.00\n"},
		{"bilt", "bilt.csv", "Transaction Date,Post Date,Description,Category,Type,Amount\n12/21/2026,12/22/2026,COSTCO WHSE #0421,Groceries,Sale,-142.00\n12/19/2026,12/20/2026,TRADER JOE'S #122,Groceries,Return,18.00\n12/22/2026,12/22/2026,PAYMENT - THANK YOU,Payment,Payment,500.00\n"},
		{"splitwise", "splitwise.csv", "Date,Description,Category,Cost,Currency\n2026-12-21,COSTCO WHSE #0421,Groceries,142.00,USD\n2026-12-19,TRADER JOE'S #122,Groceries,-18.00,USD\n2026-12-22,Total balance,,0.00,USD\n"},
		{"generic", "generic.csv", "Date,Description,Amount\n2026-12-21,COSTCO WHSE #0421,-142.00\n2026-12-19,TRADER JOE'S #122,18.00\n2026-12-22,DIRECTPAY,500.00\n"},
	}

	for _, tc := range cases {
		t.Run(tc.source, func(t *testing.T) {
			resp, body := env.uploadStatement(t, env.alex.ID, tc.file, []byte(tc.csv), "", true, nil)
			env.assertPrivateNoStore(t, resp)
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("parse %s failed (%d): %s", tc.source, resp.StatusCode, string(body))
			}
			var draft api.ImportDraftDTO
			if err := json.Unmarshal(body, &draft); err != nil {
				t.Fatalf("decode draft: %v", err)
			}
			if tc.source == "usaa" && (strings.Contains(draft.FilenameHint, `\`) || strings.ContainsRune(draft.FilenameHint, '\u202e')) {
				t.Fatalf("filename_hint not sanitized: %q", draft.FilenameHint)
			}
			if draft.Source != tc.source || draft.ParserMode != statement.ModeLocalCSV {
				t.Fatalf("got source=%q mode=%q, want %q/local_csv", draft.Source, draft.ParserMode, tc.source)
			}
			if len(draft.Rows) != 2 {
				t.Fatalf("expected 2 rows (autopay skipped), got %d", len(draft.Rows))
			}
			// Row 0: Costco duplicate flagged, unchecked. Category-duplicate "groceries" tag is omitted when category is Groceries.
			if draft.Rows[0].DuplicateOfDescription != "Costco Wholesale Run" || draft.Rows[0].Selected {
				t.Fatalf("costco row unexpected: %+v", draft.Rows[0])
			}
			if tc.source == "usaa" {
				if draft.Rows[0].Category != "Shopping" || !slices.Contains(draft.Rows[0].Tags, "groceries") {
					t.Fatalf("expected usaa costco row to keep cross-cutting groceries tag under Shopping, got cat=%q tags=%v", draft.Rows[0].Category, draft.Rows[0].Tags)
				}
			} else if slices.Contains(draft.Rows[0].Tags, "groceries") {
				t.Fatalf("expected %s costco row (category=%q) to omit duplicate groceries tag, got %v", tc.source, draft.Rows[0].Category, draft.Rows[0].Tags)
			}
			// Row 1: Trader Joe's refund suggesting parent.
			if !draft.Rows[1].IsRefund || draft.Rows[1].SuggestedParentDesc != "Trader Joe's Groceries" {
				t.Fatalf("refund row unexpected: %+v", draft.Rows[1])
			}
		})
	}
	env.assertNoStoredFiles(t)
}

func TestImports_PDFExtractionOptInAndUnsupportedAndHeaders(t *testing.T) {
	env := newImportTestEnv(t, false)

	// Unstructured PDF with explicit allow_gemini_pdf=false: 422 and extractor call count == 0.
	unstructuredPDF := []byte("%PDF-1.4\n1 0 obj\n<< /Length 22 >>\nstream\nBT (No table rows) Tj ET\nendstream\nendobj\n%%EOF\n")
	resp, body := env.uploadStatement(t, env.alex.ID, "bilt.pdf", unstructuredPDF, "false", true, nil)
	env.assertPrivateNoStore(t, resp)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d: %s", resp.StatusCode, string(body))
	}
	if !strings.Contains(string(body), "pdf_local_extraction_failed") || !strings.Contains(strings.ToLower(string(body)), "gemini") {
		t.Fatalf("expected opt-in explanation in 422 body: %s", string(body))
	}
	if env.pdfSpy.calls.Load() != 0 {
		t.Fatalf("extractor called %d times when allow_gemini_pdf=false", env.pdfSpy.calls.Load())
	}

	// Default upload (allow_gemini_pdf omitted) automatically falls back to Gemini transiently.
	resp, body = env.uploadStatement(t, env.alex.ID, "bilt.pdf", unstructuredPDF, "", true, nil)
	env.assertPrivateNoStore(t, resp)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 on automatic fallback PDF, got %d: %s", resp.StatusCode, string(body))
	}
	if env.pdfSpy.calls.Load() != 1 {
		t.Fatalf("extractor called %d times, want 1", env.pdfSpy.calls.Load())
	}
	var draft api.ImportDraftDTO
	if err := json.Unmarshal(body, &draft); err != nil {
		t.Fatalf("decode fallback draft: %v", err)
	}
	if draft.ParserMode != statement.ModeGeminiPDF || draft.Source != statement.SourcePDF || len(draft.Rows) != 1 {
		t.Fatalf("unexpected fallback draft: %+v", draft)
	}

	// Locally parseable PDF succeeds without calling Gemini extractor.
	localPDF := []byte("%PDF-1.4\n1 0 obj\n<< /Length 48 >>\nstream\nBT (2026-12-20 BLUE BOTTLE COFFEE 14.75) Tj ET\nendstream\nendobj\n%%EOF\n")
	resp, body = env.uploadStatement(t, env.alex.ID, "local.pdf", localPDF, "", true, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 on local PDF, got %d: %s", resp.StatusCode, string(body))
	}
	if env.pdfSpy.calls.Load() != 1 {
		t.Fatalf("extractor should not have been called for local PDF, calls=%d", env.pdfSpy.calls.Load())
	}

	// Unsupported binary upload returns 415.
	binResp, _ := env.uploadStatement(t, env.alex.ID, "evil.exe", []byte{0x00, 0x01, 0x02, 0x03, 0xff}, "", true, nil)
	if binResp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for binary garbage, got %d", binResp.StatusCode)
	}

	// Unauthenticated returns 401.
	unauthResp, _ := env.uploadStatement(t, "", "citi.csv", []byte("Date,Description,Amount\n2026-12-20,Coffee,-5.00\n"), "", true, nil)
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauth parse, got %d", unauthResp.StatusCode)
	}

	// CSRF cross-origin returns 403.
	csrfResp, _ := env.uploadStatement(t, env.alex.ID, "citi.csv", []byte("Date,Description,Amount\n2026-12-20,Coffee,-5.00\n"), "", true, map[string]string{
		"Origin": "https://evil.example.com",
	})
	if csrfResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin CSRF, got %d", csrfResp.StatusCode)
	}

	env.assertNoStoredFiles(t)
}

func TestImports_PrivacyIsolationEditPartialCommitAndRollback(t *testing.T) {
	env := newImportTestEnv(t, true)
	tj := env.seedExpense(t, "Trader Joe's Groceries", "2026-12-05", 12000, []string{"groceries"})
	env.pushSpy.reset()

	csvData := "date,description,debit,credit\n" +
		"2026-12-22,BLUE BOTTLE COFFEE,14.75,\n" +
		"2026-12-19,TRADER JOE'S #122,,18.00\n" +
		"2026-12-23,WHOLE FOODS MKT,55.00,\n"
	resp, body := env.uploadStatement(t, env.alex.ID, "citi-dec.csv", []byte(csvData), "", true, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("parse failed (%d): %s", resp.StatusCode, string(body))
	}
	var draft api.ImportDraftDTO
	if err := json.Unmarshal(body, &draft); err != nil {
		t.Fatalf("decode draft: %v", err)
	}

	// Partner (Sam) isolation: GET/PATCH/DELETE/commit all 403, list is empty.
	listResp, listBody := env.doJSON(t, http.MethodGet, "/api/import-drafts?group_id="+env.group.ID, env.sam.ID, nil)
	env.assertPrivateNoStore(t, listResp)
	if listResp.StatusCode != http.StatusOK || !strings.Contains(string(listBody), `"drafts":[]`) {
		t.Fatalf("sam list drafts unexpected (%d): %s", listResp.StatusCode, string(listBody))
	}
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/import-drafts/" + draft.ID, nil},
		{http.MethodPatch, "/api/import-drafts/" + draft.ID + "/rows/" + draft.Rows[0].ID, map[string]any{"description": "Hack"}},
		{http.MethodDelete, "/api/import-drafts/" + draft.ID + "/rows/" + draft.Rows[0].ID, nil},
		{http.MethodPost, "/api/import-drafts/" + draft.ID + "/commit", nil},
		{http.MethodDelete, "/api/import-drafts/" + draft.ID, nil},
	} {
		r, _ := env.doJSON(t, tc.method, tc.path, env.sam.ID, tc.body)
		env.assertPrivateNoStore(t, r)
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("sam %s %s = %d, want 403", tc.method, tc.path, r.StatusCode)
		}
	}

	// Unknown draft returns 404.
	r404, _ := env.doJSON(t, http.MethodGet, "/api/import-drafts/nonexistent", env.alex.ID, nil)
	if r404.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown draft = %d, want 404", r404.StatusCode)
	}

	// PATCH validation edge cases: attaching parent to non-refund rejected (422), exact split mismatch on amount_minor change (422).
	rBadParent, _ := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[0].ID, env.alex.ID, map[string]any{
		"suggested_parent_expense_id": tj.ID,
	})
	if rBadParent.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("parent on non-refund row = %d, want 422", rBadParent.StatusCode)
	}
	rNonMember, _ := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[0].ID, env.alex.ID, map[string]any{
		"paid_by_user_id": "u_outsider",
	})
	if rNonMember.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("non-member payer = %d, want 422", rNonMember.StatusCode)
	}
	rExact, _ := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[2].ID, env.alex.ID, map[string]any{
		"split_mode":   "exact",
		"split_config": map[string]any{"exact_minor": map[string]int64{env.alex.ID: 3000, env.sam.ID: 2500}},
	})
	if rExact.StatusCode != http.StatusOK {
		t.Fatalf("set valid exact split = %d, want 200", rExact.StatusCode)
	}
	rExactMismatch, _ := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[2].ID, env.alex.ID, map[string]any{
		"amount_minor": 6000,
	})
	if rExactMismatch.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("amount_minor change invalidating exact split = %d, want 422", rExactMismatch.StatusCode)
	}
	// Reset row 2 back to default split and uncheck it for partial commit.
	if rReset, bReset := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[2].ID, env.alex.ID, map[string]any{
		"split_mode": "default",
		"selected":   false,
	}); rReset.StatusCode != http.StatusOK {
		t.Fatalf("reset row 2 failed (%d): %s", rReset.StatusCode, string(bReset))
	}

	// Edit row 0 (Blue Bottle).
	origFP := draft.Rows[0].Fingerprint
	patchResp, patchBody := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[0].ID, env.alex.ID, map[string]any{
		"description": "Blue Bottle Morning Latte",
		"tags":        []string{"coffee", "dining"},
	})
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("patch row 0 failed (%d): %s", patchResp.StatusCode, string(patchBody))
	}
	if err := json.Unmarshal(patchBody, &draft); err != nil {
		t.Fatalf("decode patched draft: %v", err)
	}
	if draft.Rows[0].Fingerprint == origFP {
		t.Fatalf("expected fingerprint to recompute after description edit")
	}

	// Unlinking refund row and committing fails with 422 and rolls back atomically (0 expenses created).
	if rUnlink, bUnlink := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[1].ID, env.alex.ID, map[string]any{
		"suggested_parent_expense_id": "",
	}); rUnlink.StatusCode != http.StatusOK {
		t.Fatalf("unlink refund row failed (%d): %s", rUnlink.StatusCode, string(bUnlink))
	}
	failCommitResp, _ := env.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", env.alex.ID, nil)
	if failCommitResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("unlinked refund commit = %d, want 422", failCommitResp.StatusCode)
	}
	var expCount int
	if err := env.sqlDB.QueryRow(`SELECT COUNT(*) FROM expenses WHERE description = 'Blue Bottle Morning Latte'`).Scan(&expCount); err != nil {
		t.Fatalf("count expenses: %v", err)
	}
	if expCount != 0 {
		t.Fatalf("expected rollback to prevent expense creation, found %d", expCount)
	}
	var rollbackBatchCount int
	if err := env.sqlDB.QueryRow(`SELECT COUNT(*) FROM activity_logs WHERE entity_type = 'import_batch' AND entity_id = ?`, draft.ID).Scan(&rollbackBatchCount); err != nil {
		t.Fatalf("count rollback import_batch logs: %v", err)
	}
	if rollbackBatchCount != 0 {
		t.Fatalf("expected rollback to leave 0 import_batch rows, found %d", rollbackBatchCount)
	}

	// Re-link refund row and commit selected (rows 0 and 1; row 2 remains uncommitted).
	if rRelink, bRelink := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[1].ID, env.alex.ID, map[string]any{
		"suggested_parent_expense_id": tj.ID,
	}); rRelink.StatusCode != http.StatusOK {
		t.Fatalf("relink refund row failed (%d): %s", rRelink.StatusCode, string(bRelink))
	}
	api.FlushPendingPushNotifications(context.Background(), env.sqlDB, env.pushSvc, true)
	env.pushSpy.reset()
	commitResp, commitBody := env.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", env.alex.ID, nil)
	if commitResp.StatusCode != http.StatusOK {
		t.Fatalf("commit failed (%d): %s", commitResp.StatusCode, string(commitBody))
	}
	var commitOut api.CommitImportDraftResponse
	if err := json.Unmarshal(commitBody, &commitOut); err != nil {
		t.Fatalf("decode commit response: %v", err)
	}
	if len(commitOut.CommittedExpenses) != 1 || len(commitOut.CommittedRefunds) != 1 {
		t.Fatalf("unexpected committed counts: exp=%d ref=%d", len(commitOut.CommittedExpenses), len(commitOut.CommittedRefunds))
	}
	if commitOut.RemainingUncommitted != 1 || commitOut.Cleared {
		t.Fatalf("expected 1 remaining uncommitted row, got remaining=%d cleared=%t", commitOut.RemainingUncommitted, commitOut.Cleared)
	}

	// Verify multi-row commit wrote ONE import_batch activity_logs row (not per-item rows).
	// Note: tj already has its own pre-existing "created" log from seedExpense.
	var perItemCount int
	if err := env.sqlDB.QueryRow(`SELECT COUNT(*) FROM activity_logs WHERE entity_id = ? OR (entity_id = ? AND action = 'refund_created')`, commitOut.CommittedExpenses[0].ID, tj.ID).Scan(&perItemCount); err != nil {
		t.Fatalf("count per-item activity logs: %v", err)
	}
	if perItemCount != 0 {
		t.Fatalf("expected 0 per-item activity_logs rows for multi-row import, got %d", perItemCount)
	}
	var batchCount int
	if err := env.sqlDB.QueryRow(`SELECT COUNT(*) FROM activity_logs WHERE entity_type = 'import_batch' AND entity_id = ? AND action = 'imported'`, draft.ID).Scan(&batchCount); err != nil {
		t.Fatalf("count import_batch activity logs: %v", err)
	}
	if batchCount != 1 {
		t.Fatalf("expected 1 import_batch activity_logs entry, got %d", batchCount)
	}

	// Per-item history must still show the imported entry on the expense detail view.
	detailResp, detailBody := env.doJSON(t, http.MethodGet, "/api/groups/"+env.group.ID+"/expenses/"+commitOut.CommittedExpenses[0].ID, env.alex.ID, nil)
	if detailResp.StatusCode != http.StatusOK {
		t.Fatalf("GET imported expense detail = %d: %s", detailResp.StatusCode, string(detailBody))
	}
	var detail api.ExpenseDetailDTO
	if err := json.Unmarshal(detailBody, &detail); err != nil {
		t.Fatalf("decode expense detail: %v", err)
	}
	foundImported := false
	for _, h := range detail.History {
		if h.Event == "created" && strings.Contains(h.Summary, "imported") {
			foundImported = true
			break
		}
	}
	if !foundImported {
		t.Fatalf("expected synthesized imported history entry on expense detail, got %+v", detail.History)
	}

	// Parent expense detail must also show the synthesized imported refund entry.
	tjResp, tjBody := env.doJSON(t, http.MethodGet, "/api/groups/"+env.group.ID+"/expenses/"+tj.ID, env.alex.ID, nil)
	if tjResp.StatusCode != http.StatusOK {
		t.Fatalf("GET parent expense detail = %d: %s", tjResp.StatusCode, string(tjBody))
	}
	var tjDetail api.ExpenseDetailDTO
	if err := json.Unmarshal(tjBody, &tjDetail); err != nil {
		t.Fatalf("decode parent expense detail: %v", err)
	}
	foundImportedRefund := false
	for _, h := range tjDetail.History {
		if h.Event == "refund_created" && strings.Contains(h.Summary, "imported") {
			foundImportedRefund = true
			break
		}
	}
	if !foundImportedRefund {
		t.Fatalf("expected synthesized imported refund history entry on parent expense detail, got %+v", tjDetail.History)
	}

	// Exactly ONE partner push notification sent to Sam and ZERO to actor Alex (after debounce flush).
	api.FlushPendingPushNotifications(context.Background(), env.sqlDB, env.pushSvc, true)
	events := env.pushSpy.events()
	if len(events) != 1 {
		t.Fatalf("expected 1 push event to partner, got %d", len(events))
	}
	if events[0].sub.Endpoint != "https://push.example.com/sam" {
		t.Fatalf("expected push to Sam only, got %q", events[0].sub.Endpoint)
	}
	if !strings.Contains(events[0].msg.Body, "1 expense and 1 refund") {
		t.Fatalf("unexpected push body: %q", events[0].msg.Body)
	}
	wantURL := "/groups/" + env.group.ID + "/activity"
	if events[0].msg.URL != wantURL {
		t.Fatalf("unexpected push url: got %q, want %q", events[0].msg.URL, wantURL)
	}

	// Editing or deleting an already-committed row returns 409 Conflict.
	r409Edit, _ := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[0].ID, env.alex.ID, map[string]any{"description": "Nope"})
	if r409Edit.StatusCode != http.StatusConflict {
		t.Fatalf("edit committed row = %d, want 409", r409Edit.StatusCode)
	}
	r409Del, _ := env.doJSON(t, http.MethodDelete, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[0].ID, env.alex.ID, nil)
	if r409Del.StatusCode != http.StatusConflict {
		t.Fatalf("delete committed row = %d, want 409", r409Del.StatusCode)
	}

	// Commit remaining row 2 -> cleared: true, omitted from active list, still readable via GET /{draftId} and ?include_cleared=true.
	if rSel, bSel := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[2].ID, env.alex.ID, map[string]any{"selected": true}); rSel.StatusCode != http.StatusOK {
		t.Fatalf("select row 2 failed (%d): %s", rSel.StatusCode, string(bSel))
	}
	fullResp, fullBody := env.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", env.alex.ID, nil)
	if fullResp.StatusCode != http.StatusOK {
		t.Fatalf("full commit failed (%d): %s", fullResp.StatusCode, string(fullBody))
	}
	var fullOut api.CommitImportDraftResponse
	if err := json.Unmarshal(fullBody, &fullOut); err != nil {
		t.Fatalf("decode full commit: %v", err)
	}
	if !fullOut.Cleared || fullOut.RemainingUncommitted != 0 {
		t.Fatalf("expected cleared=true remaining=0, got cleared=%t remaining=%d", fullOut.Cleared, fullOut.RemainingUncommitted)
	}
	// Double-commit returns 422.
	if rDouble, _ := env.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", env.alex.ID, nil); rDouble.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("double commit = %d, want 422", rDouble.StatusCode)
	}
	// Active list omits cleared draft; ?include_cleared=true includes it; GET /{draftId} returns 200.
	_, activeListBody := env.doJSON(t, http.MethodGet, "/api/import-drafts", env.alex.ID, nil)
	if strings.Contains(string(activeListBody), draft.ID) {
		t.Fatalf("expected cleared draft to be omitted from active list: %s", string(activeListBody))
	}
	_, allListBody := env.doJSON(t, http.MethodGet, "/api/import-drafts?include_cleared=true", env.alex.ID, nil)
	if !strings.Contains(string(allListBody), draft.ID) {
		t.Fatalf("expected cleared draft in ?include_cleared=true list: %s", string(allListBody))
	}
	if rGet, _ := env.doJSON(t, http.MethodGet, "/api/import-drafts/"+draft.ID, env.alex.ID, nil); rGet.StatusCode != http.StatusOK {
		t.Fatalf("GET cleared draft = %d, want 200", rGet.StatusCode)
	}

	// Re-uploading the committed expense detects exact_fingerprint duplicate; a second row offset
	// by 1 day with an unrelated description and the same amount detects same_amount_date;
	// editing only description downgrades to same_amount_date; changing amount clears the duplicate.
	reuploadCSV := "date,description,debit,credit\n" +
		"2026-12-22,Blue Bottle Morning Latte,14.75,\n" +
		"2026-12-23,Corner Hardware Store,14.75,\n"
	reResp, reBody := env.uploadStatement(t, env.alex.ID, "reupload.csv", []byte(reuploadCSV), "", true, nil)
	if reResp.StatusCode != http.StatusCreated {
		t.Fatalf("reupload failed (%d): %s", reResp.StatusCode, string(reBody))
	}
	var reDraft api.ImportDraftDTO
	if err := json.Unmarshal(reBody, &reDraft); err != nil {
		t.Fatalf("decode reupload draft: %v", err)
	}
	if len(reDraft.Rows) != 2 {
		t.Fatalf("expected 2 reupload rows, got %d", len(reDraft.Rows))
	}
	if reDraft.Rows[0].DuplicateReason != "exact_fingerprint" || reDraft.Rows[0].DuplicateReasonLabel != "Exact match" || reDraft.Rows[0].Selected {
		t.Fatalf("expected exact_fingerprint duplicate unchecked, got %+v", reDraft.Rows[0])
	}
	if reDraft.Rows[1].DuplicateReason != "same_amount_date" || reDraft.Rows[1].DuplicateReasonLabel != "Same amount, 1 day apart" || reDraft.Rows[1].Selected {
		t.Fatalf("expected same_amount_date duplicate (1 day apart) unchecked, got %+v", reDraft.Rows[1])
	}
	rDescEdit, bDescEdit := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+reDraft.ID+"/rows/"+reDraft.Rows[0].ID, env.alex.ID, map[string]any{
		"description": "Unrelated Book Store",
	})
	if rDescEdit.StatusCode != http.StatusOK {
		t.Fatalf("patch description failed (%d): %s", rDescEdit.StatusCode, string(bDescEdit))
	}
	var descEditedDraft api.ImportDraftDTO
	_ = json.Unmarshal(bDescEdit, &descEditedDraft)
	if descEditedDraft.Rows[0].DuplicateReason != "same_amount_date" || descEditedDraft.Rows[0].DuplicateReasonLabel != "Same amount & date" {
		t.Fatalf("expected same_amount_date after editing only description, got %+v", descEditedDraft.Rows[0])
	}
	rClearDup, bClearDup := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+reDraft.ID+"/rows/"+reDraft.Rows[0].ID, env.alex.ID, map[string]any{
		"amount_minor": 1999,
	})
	if rClearDup.StatusCode != http.StatusOK {
		t.Fatalf("patch clear dup failed (%d): %s", rClearDup.StatusCode, string(bClearDup))
	}
	var clearedDupDraft api.ImportDraftDTO
	_ = json.Unmarshal(bClearDup, &clearedDupDraft)
	if clearedDupDraft.Rows[0].DuplicateOfExpenseID != "" {
		t.Fatalf("expected stale duplicate cleared after changing amount, got %+v", clearedDupDraft.Rows[0])
	}

	// Multiple refunds in one batch exceeding remaining balance ($102 left on $120 - $18) rolls back entire batch (including expense).
	batchOverCSV := "date,description,debit,credit\n" +
		"2026-12-23,ATOMIC CHECK EXPENSE,25.00,\n" +
		"2026-12-22,TRADER JOE'S #122,,60.00\n" +
		"2026-12-23,TRADER JOE'S #122,,60.00\n"
	oResp, oBody := env.uploadStatement(t, env.alex.ID, "batch-over.csv", []byte(batchOverCSV), "", true, nil)
	var oDraft api.ImportDraftDTO
	_ = json.Unmarshal(oBody, &oDraft)
	if oResp.StatusCode != http.StatusCreated || oDraft.Rows[1].SuggestedParentExpenseID != tj.ID || oDraft.Rows[2].SuggestedParentExpenseID != tj.ID {
		t.Fatalf("batch over-refund setup unexpected (%d): %+v", oResp.StatusCode, oDraft)
	}
	ocResp, _ := env.doJSON(t, http.MethodPost, "/api/import-drafts/"+oDraft.ID+"/commit", env.alex.ID, nil)
	if ocResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("batch over-refund commit = %d, want 422", ocResp.StatusCode)
	}
	var atomicExpCount, atomicRefCount int
	_ = env.sqlDB.QueryRow(`SELECT COUNT(*) FROM expenses WHERE description = 'ATOMIC CHECK EXPENSE'`).Scan(&atomicExpCount)
	_ = env.sqlDB.QueryRow(`SELECT COUNT(*) FROM refunds WHERE expense_id = ?`, tj.ID).Scan(&atomicRefCount)
	if atomicExpCount != 0 || atomicRefCount != 1 {
		t.Fatalf("expected full rollback (0 new exp, 1 prior ref), got exp=%d ref=%d", atomicExpCount, atomicRefCount)
	}

	// Soft-deleted parent fails at commit with 422 (use a fresh parent with no prior refunds so soft-delete succeeds).
	targetExp := env.seedExpense(t, "Target Returns Test", "2026-12-10", 5000, []string{"shopping"})
	delParentCSV := "date,description,debit,credit\n2026-12-22,Target Returns Test,,20.00\n"
	dpResp, dpBody := env.uploadStatement(t, env.alex.ID, "del-parent.csv", []byte(delParentCSV), "", true, nil)
	if dpResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload del-parent failed (%d): %s", dpResp.StatusCode, string(dpBody))
	}
	var dpDraft api.ImportDraftDTO
	_ = json.Unmarshal(dpBody, &dpDraft)
	if dpDraft.Rows[0].SuggestedParentExpenseID != targetExp.ID {
		t.Fatalf("expected suggested parent %s, got %+v", targetExp.ID, dpDraft.Rows[0])
	}
	if rDel, bDel := env.doJSON(t, http.MethodDelete, "/api/groups/"+env.group.ID+"/expenses/"+targetExp.ID, env.alex.ID, nil); rDel.StatusCode != http.StatusOK {
		t.Fatalf("soft-delete parent failed (%d): %s", rDel.StatusCode, string(bDel))
	}
	if rDelCommit, _ := env.doJSON(t, http.MethodPost, "/api/import-drafts/"+dpDraft.ID+"/commit", env.alex.ID, nil); rDelCommit.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("commit against soft-deleted parent = %d, want 422", rDelCommit.StatusCode)
	}

	// Discard draft deletes it and cascades rows.
	delResp, _ := env.doJSON(t, http.MethodDelete, "/api/import-drafts/"+oDraft.ID, env.alex.ID, nil)
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("delete draft = %d, want 200", delResp.StatusCode)
	}
	afterDel, _ := env.doJSON(t, http.MethodGet, "/api/import-drafts/"+oDraft.ID, env.alex.ID, nil)
	if afterDel.StatusCode != http.StatusNotFound {
		t.Fatalf("get deleted draft = %d, want 404", afterDel.StatusCode)
	}

	env.assertNoStoredFiles(t)
}

func TestImports_PunctuationOnlyFingerprintNullAndPostRemovalGuard(t *testing.T) {
	env := newImportTestEnv(t, false)
	env.seedExpense(t, "Costco Wholesale Run", "2026-12-20", 14200, []string{"groceries"})

	// Punctuation-only description stores SQL NULL import_fingerprint on commit.
	csvData := "Date,Description,Amount\n" +
		"2026-12-21,***,-9.99\n" +
		"2026-12-21,COSTCO WHSE #0421,-142.00\n"
	resp, body := env.uploadStatement(t, env.alex.ID, "punct.csv", []byte(csvData), "", true, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("parse failed (%d): %s", resp.StatusCode, string(body))
	}
	var draft api.ImportDraftDTO
	_ = json.Unmarshal(body, &draft)
	if draft.Rows[0].Fingerprint != "" {
		t.Fatalf("expected empty fingerprint for punctuation-only description, got %q", draft.Rows[0].Fingerprint)
	}
	cResp, cBody := env.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", env.alex.ID, nil)
	if cResp.StatusCode != http.StatusOK {
		t.Fatalf("commit punct failed (%d): %s", cResp.StatusCode, string(cBody))
	}
	var cOut api.CommitImportDraftResponse
	_ = json.Unmarshal(cBody, &cOut)
	var fp sql.NullString
	if err := env.sqlDB.QueryRow(`SELECT import_fingerprint FROM expenses WHERE id = ?`, cOut.CommittedExpenses[0].ID).Scan(&fp); err != nil {
		t.Fatalf("query fingerprint: %v", err)
	}
	if fp.Valid {
		t.Fatalf("expected SQL NULL import_fingerprint, got %q", fp.String)
	}

	// Simulate removing Alex from the group: PATCH/DELETE row return 403, GET omits live descriptions, DELETE draft succeeds.
	if _, err := env.sqlDB.Exec(`DELETE FROM group_members WHERE group_id = ? AND user_id = ?`, env.group.ID, env.alex.ID); err != nil {
		t.Fatalf("remove member: %v", err)
	}
	if r, _ := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[1].ID, env.alex.ID, map[string]any{"description": "X"}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("removed member PATCH row = %d, want 403", r.StatusCode)
	}
	if r, _ := env.doJSON(t, http.MethodDelete, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[1].ID, env.alex.ID, nil); r.StatusCode != http.StatusForbidden {
		t.Fatalf("removed member DELETE row = %d, want 403", r.StatusCode)
	}
	gResp, gBody := env.doJSON(t, http.MethodGet, "/api/import-drafts/"+draft.ID, env.alex.ID, nil)
	if gResp.StatusCode != http.StatusOK {
		t.Fatalf("removed member GET draft = %d, want 200", gResp.StatusCode)
	}
	if strings.Contains(string(gBody), "Costco Wholesale Run") {
		t.Fatalf("removed member GET leaked live group expense description: %s", string(gBody))
	}
	if r, _ := env.doJSON(t, http.MethodDelete, "/api/import-drafts/"+draft.ID, env.alex.ID, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("removed member DELETE draft = %d, want 200", r.StatusCode)
	}
}

func TestImports_ActiveDraftCapAndRateLimit429(t *testing.T) {
	env := newImportTestEnv(t, false)
	ctx := context.Background()
	now := db.NowRFC3339()

	// Seed 20 active drafts directly so we hit the cap without tripping the 20/min upload rate limiter.
	for i := 0; i < 20; i++ {
		dID := fmt.Sprintf("d_cap_%d", i)
		if _, err := env.q.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
			ID: dID, OwnerUserID: env.alex.ID, TargetGroupID: env.group.ID,
			Source: "generic", ParserMode: "local_csv", WarningsJson: "[]",
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("seed draft %d: %v", i, err)
		}
		if _, err := env.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
			ID: fmt.Sprintf("dr_cap_%d", i), DraftID: dID, RowIndex: 0,
			RowDate: "2026-12-20", Description: "Item", AmountMinor: 100,
			TagsJson: "[]", PaidByUserID: env.alex.ID, SplitMode: "default",
			SplitConfigJson: "{}", Fingerprint: "fp", Selected: 1,
		}); err != nil {
			t.Fatalf("seed draft row %d: %v", i, err)
		}
	}

	csvBytes := []byte("Date,Description,Amount\n2026-12-20,Coffee,-5.00\n")
	capResp, _ := env.uploadStatement(t, env.alex.ID, "cap.csv", csvBytes, "", true, nil)
	if capResp.StatusCode != http.StatusConflict {
		t.Fatalf("21st active draft = %d, want 409", capResp.StatusCode)
	}

	var got429 bool
	for i := 0; i < 25; i++ {
		resp, _ := env.uploadStatement(t, env.alex.ID, "rl.csv", csvBytes, "", true, nil)
		if resp.StatusCode == http.StatusTooManyRequests {
			got429 = true
			if resp.Header.Get("Retry-After") == "" {
				t.Fatalf("expected Retry-After header on 429 response")
			}
			break
		}
	}
	if !got429 {
		t.Fatalf("expected 429 Too Many Requests after exceeding 20/min import limit")
	}
}

func TestImports_ReplaceExistingDuplicateAndValidationErrors(t *testing.T) {
	e := newImportTestEnv(t, false)
	orig := e.seedExpense(t, "Trader Joe's Weekly", "2026-12-10", 10000, []string{"weekly"})

	// Attach metadata, comment, and reaction to the original expense.
	resp, body := e.doJSON(t, http.MethodPatch, "/api/groups/"+e.group.ID+"/expenses/"+orig.ID, e.alex.ID, map[string]any{
		"category": "Groceries",
		"metadata": map[string]string{"receipt_ref": "ORD-42"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch orig metadata = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPost, "/api/groups/"+e.group.ID+"/expenses/"+orig.ID+"/comments", e.sam.ID, map[string]any{
		"body": "Original comment preserved",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add comment = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPost, "/api/groups/"+e.group.ID+"/reactions", e.sam.ID, map[string]any{
		"entity_type": "expense",
		"entity_id":   orig.ID,
		"emoji":       "🙌",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add reaction = %d: %s", resp.StatusCode, body)
	}

	// Settle up so replacing orig also verifies post-settlement adjustment creation.
	resp, body = e.doJSON(t, http.MethodPost, "/api/groups/"+e.group.ID+"/settlements", e.sam.ID, map[string]any{
		"from_user_id": e.sam.ID,
		"to_user_id":   e.alex.ID,
		"amount_minor": 5000,
		"method":       "venmo",
		"settled_date": "2026-12-11",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("settle up = %d: %s", resp.StatusCode, body)
	}

	// Create a second group and expense for cross-group validation check.
	resp, body = e.doJSON(t, http.MethodPost, "/api/groups", e.alex.ID, map[string]any{
		"name": "Other Group",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create other group = %d: %s", resp.StatusCode, body)
	}
	var otherGroup struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &otherGroup); err != nil {
		t.Fatalf("decode other group: %v", err)
	}
	resp, body = e.doJSON(t, http.MethodPost, "/api/groups/"+otherGroup.ID+"/expenses", e.alex.ID, map[string]any{
		"description":     "Other group expense",
		"expense_date":    "2026-12-10",
		"amount_minor":    2500,
		"paid_by_user_id": e.alex.ID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create other expense = %d: %s", resp.StatusCode, body)
	}
	var otherExp api.ExpenseDetailDTO
	if err := json.Unmarshal(body, &otherExp); err != nil {
		t.Fatalf("decode other expense: %v", err)
	}

	// Upload CSV with matching duplicate row, a second same-amount row, a non-dup row, and a refund row.
	csvData := strings.Join([]string{
		"Date,Description,Amount",
		"2026-12-10,TRADER JOES #042,-100.00",
		"2026-12-10,TRADER JOES #042,-100.00",
		"2026-12-12,Blue Bottle,-12.50",
		"2026-12-12,TRADER JOES RETURN,10.00",
	}, "\n")
	resp, body = e.uploadStatement(t, e.alex.ID, "stmt.csv", []byte(csvData), "", true, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload csv = %d: %s", resp.StatusCode, body)
	}
	var draft api.ImportDraftDTO
	if err := json.Unmarshal(body, &draft); err != nil {
		t.Fatalf("decode draft: %v", err)
	}
	if len(draft.Rows) != 4 {
		t.Fatalf("expected 4 rows, got %d", len(draft.Rows))
	}
	dupRow1, dupRow2, newRow, refundRow := draft.Rows[0], draft.Rows[1], draft.Rows[2], draft.Rows[3]
	if dupRow1.ReplaceExisting || dupRow1.Selected {
		t.Fatalf("expected duplicate row unchecked and replace_existing=false by default: %+v", dupRow1)
	}

	// Refund row rejects replace_existing: true with 422.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+refundRow.ID, e.alex.ID, map[string]any{
		"replace_existing":   true,
		"replace_expense_id": orig.ID,
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("refund replace_existing = %d, want 422 (%s)", resp.StatusCode, body)
	}

	// Cross-group replace_expense_id rejected with 422.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+dupRow1.ID, e.alex.ID, map[string]any{
		"replace_existing":   true,
		"replace_expense_id": otherExp.ID,
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("cross-group replace_expense_id = %d, want 422 (%s)", resp.StatusCode, body)
	}

	// Enable replace_existing on dupRow1 with updated amount ($108.00) and select it.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+dupRow1.ID, e.alex.ID, map[string]any{
		"amount_minor":       10800,
		"replace_existing":   true,
		"replace_expense_id": orig.ID,
		"selected":           true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable replace_existing on dupRow1 = %d: %s", resp.StatusCode, body)
	}

	// Also mark dupRow2 targeting the SAME expense: commit must reject with 422.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+dupRow2.ID, e.alex.ID, map[string]any{
		"replace_existing":   true,
		"replace_expense_id": orig.ID,
		"selected":           true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable replace_existing on dupRow2 = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", e.alex.ID, nil)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("double replacement commit = %d, want 422 (%s)", resp.StatusCode, body)
	}

	// Turn off replace_existing on dupRow2 and leave it unselected; keep newRow unselected.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+dupRow2.ID, e.alex.ID, map[string]any{
		"replace_existing": false,
		"selected":         false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable dupRow2 = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+newRow.ID, e.alex.ID, map[string]any{
		"selected": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unselect newRow = %d: %s", resp.StatusCode, body)
	}

	// Commit dupRow1 as an in-place replacement.
	resp, body = e.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("commit replacement = %d: %s", resp.StatusCode, body)
	}
	var commitResp api.CommitImportDraftResponse
	if err := json.Unmarshal(body, &commitResp); err != nil {
		t.Fatalf("decode commit response: %v", err)
	}
	if len(commitResp.CommittedExpenses) != 0 || len(commitResp.ReplacedExpenses) != 1 {
		t.Fatalf("expected 0 new, 1 replaced; got %d new, %d replaced", len(commitResp.CommittedExpenses), len(commitResp.ReplacedExpenses))
	}
	replaced := commitResp.ReplacedExpenses[0]
	if replaced.ID != orig.ID {
		t.Fatalf("replaced expense id = %s, want %s", replaced.ID, orig.ID)
	}
	if replaced.AmountMinor != 10800 {
		t.Fatalf("replaced amount_minor = %d, want 10800", replaced.AmountMinor)
	}
	if replaced.Category != "Groceries" {
		t.Fatalf("expected curated category Groceries preserved, got %q", replaced.Category)
	}
	if replaced.Metadata["receipt_ref"] != "ORD-42" {
		t.Fatalf("expected metadata preserved, got %+v", replaced.Metadata)
	}
	if len(replaced.Comments) != 1 || replaced.Comments[0].Body != "Original comment preserved" {
		t.Fatalf("expected comment preserved, got %+v", replaced.Comments)
	}
	if len(replaced.Reactions) != 1 || replaced.Reactions[0].Emoji != "🙌" {
		t.Fatalf("expected reaction preserved, got %+v", replaced.Reactions)
	}
	if len(replaced.Adjustments) == 0 || replaced.Adjustments[0].DeltaMinor != 400 {
		t.Fatalf("expected post-settlement adjustment delta 400, got %+v", replaced.Adjustments)
	}

	// Now verify default replace_existing: false creates a new expense instead of replacing.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+dupRow2.ID, e.alex.ID, map[string]any{
		"selected": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("select dupRow2 = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("commit dupRow2 as new = %d: %s", resp.StatusCode, body)
	}
	var commit2 api.CommitImportDraftResponse
	if err := json.Unmarshal(body, &commit2); err != nil {
		t.Fatalf("decode commit2: %v", err)
	}
	if len(commit2.CommittedExpenses) != 1 || len(commit2.ReplacedExpenses) != 0 {
		t.Fatalf("expected 1 new, 0 replaced; got %d new, %d replaced", len(commit2.CommittedExpenses), len(commit2.ReplacedExpenses))
	}
	if commit2.CommittedExpenses[0].ID == orig.ID {
		t.Fatalf("expected separate new expense ID when replace_existing=false")
	}

	// Verify deleted target at commit time returns 409 Conflict AND rolls back any paired new expense.
	target2 := e.seedExpense(t, "Target Store", "2026-12-15", 3300, nil)
	csv2 := strings.Join([]string{
		"Date,Description,Amount",
		"2026-12-15,TARGET STORE,-33.00",
		"2026-12-16,Atomic Rollback Coffee,-9.50",
		"2026-12-17,Brand New Non Dup,-14.00",
	}, "\n")
	resp, body = e.uploadStatement(t, e.alex.ID, "stmt2.csv", []byte(csv2), "", true, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload csv2 = %d: %s", resp.StatusCode, body)
	}
	var draft2 api.ImportDraftDTO
	if err := json.Unmarshal(body, &draft2); err != nil {
		t.Fatalf("decode draft2: %v", err)
	}

	// replace_existing: true with no target (and no duplicate_of_expense_id) returns 422.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft2.ID+"/rows/"+draft2.Rows[2].ID, e.alex.ID, map[string]any{
		"replace_existing":   true,
		"replace_expense_id": "",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("replace_existing without target = %d, want 422 (%s)", resp.StatusCode, body)
	}

	// Explicitly clearing replace_expense_id: "" on a duplicate row with replace_existing: true returns 422 (does not snap back).
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft2.ID+"/rows/"+draft2.Rows[0].ID, e.alex.ID, map[string]any{
		"replace_existing":   true,
		"replace_expense_id": "",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("explicit clear replace_expense_id with replace_existing=true = %d, want 422 (%s)", resp.StatusCode, body)
	}

	// Stale replace_expense_id must NOT persist when replace_existing is false.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft2.ID+"/rows/"+draft2.Rows[0].ID, e.alex.ID, map[string]any{
		"replace_existing":   false,
		"replace_expense_id": target2.ID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch false+id = %d: %s", resp.StatusCode, body)
	}
	var afterFalse api.ImportDraftDTO
	if err := json.Unmarshal(body, &afterFalse); err != nil {
		t.Fatalf("decode afterFalse: %v", err)
	}
	if afterFalse.Rows[0].ReplaceExisting || afterFalse.Rows[0].ReplaceExpenseID != "" {
		t.Fatalf("expected replace_existing=false and empty replace_expense_id, got %+v", afterFalse.Rows[0])
	}

	// Switching a replace_existing: true row to is_refund: true clears both replace_existing and replace_expense_id.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft2.ID+"/rows/"+draft2.Rows[0].ID, e.alex.ID, map[string]any{
		"replace_existing":   true,
		"replace_expense_id": target2.ID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable replace on row 0 = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft2.ID+"/rows/"+draft2.Rows[0].ID, e.alex.ID, map[string]any{
		"is_refund": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("flip row 0 to refund = %d: %s", resp.StatusCode, body)
	}
	var afterRefund api.ImportDraftDTO
	if err := json.Unmarshal(body, &afterRefund); err != nil {
		t.Fatalf("decode afterRefund: %v", err)
	}
	if !afterRefund.Rows[0].IsRefund || afterRefund.Rows[0].ReplaceExisting || afterRefund.Rows[0].ReplaceExpenseID != "" {
		t.Fatalf("expected refund flip to clear replace fields, got %+v", afterRefund.Rows[0])
	}

	// Flip row 0 back to expense, enable replace_existing targeting target2, keep row 1 (valid new expense) selected.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft2.ID+"/rows/"+draft2.Rows[0].ID, e.alex.ID, map[string]any{
		"is_refund":          false,
		"replace_existing":   true,
		"replace_expense_id": target2.ID,
		"selected":           true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set replace target2 = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft2.ID+"/rows/"+draft2.Rows[2].ID, e.alex.ID, map[string]any{
		"selected": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unselect row 2 = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodDelete, "/api/groups/"+e.group.ID+"/expenses/"+target2.ID, e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete target2 = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft2.ID+"/commit", e.alex.ID, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("commit with deleted target = %d, want 409 (%s)", resp.StatusCode, body)
	}
	var errBody struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(body, &errBody); err != nil {
		t.Fatalf("decode 409 body: %v (%s)", err, body)
	}
	if !strings.Contains(errBody.Detail, `expense row "TARGET STORE":`) {
		t.Fatalf("expected row-prefixed 409 error detail, got: %q", errBody.Detail)
	}
	// Confirm rollback atomicity: "Atomic Rollback Coffee" must NOT have been persisted.
	activeAfterRollback, err := e.q.ListGroupActiveExpenses(context.Background(), e.group.ID)
	if err != nil {
		t.Fatalf("list active expenses after rollback: %v", err)
	}
	for _, ex := range activeAfterRollback {
		if ex.Description == "Atomic Rollback Coffee" {
			t.Fatalf("expected batch commit rollback to persist 0 new expenses, found %+v", ex)
		}
	}

	// Non-member owner calling GET /api/import-drafts/{draftId} must NOT receive replace_expense_id.
	if _, err := e.sqlDB.Exec(`DELETE FROM group_members WHERE group_id = ? AND user_id = ?`, e.group.ID, e.alex.ID); err != nil {
		t.Fatalf("remove alex from group: %v", err)
	}
	resp, body = e.doJSON(t, http.MethodGet, "/api/import-drafts/"+draft2.ID, e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("removed member GET draft = %d: %s", resp.StatusCode, body)
	}
	var exMemberDraft api.ImportDraftDTO
	if err := json.Unmarshal(body, &exMemberDraft); err != nil {
		t.Fatalf("decode exMemberDraft: %v", err)
	}
	if exMemberDraft.Rows[0].ReplaceExpenseID != "" || exMemberDraft.Rows[0].ReplaceExpenseDesc != "" {
		t.Fatalf("expected non-member GET to omit replace_expense_id/desc, got %+v", exMemberDraft.Rows[0])
	}
}

func TestImports_DraftRowMetadataValidationCommitAndReplace(t *testing.T) {
	e := newImportTestEnv(t, false)
	orig := e.seedExpense(t, "Costco Run", "2026-12-10", 12000, []string{"groceries"})
	resp, body := e.doJSON(t, http.MethodPatch, "/api/groups/"+e.group.ID+"/expenses/"+orig.ID, e.alex.ID, map[string]any{
		"metadata": map[string]string{
			"receipt_ref": "ORIG-REF",
			"store":       "SF #144",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("seed orig metadata = %d: %s", resp.StatusCode, body)
	}

	csvData := strings.Join([]string{
		"Date,Description,Amount",
		"2026-12-10,COSTCO WHSE #0421,-120.00",
		"2026-12-12,Blue Bottle Hayes,-14.75",
		"2026-12-13,Clear Me Cafe,-9.50",
	}, "\n")
	resp, body = e.uploadStatement(t, e.alex.ID, "meta.csv", []byte(csvData), "", true, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload csv = %d: %s", resp.StatusCode, body)
	}

	// Verify metadata serializes as {} (never null) on freshly parsed rows.
	if !strings.Contains(string(body), `"metadata":{}`) {
		t.Fatalf("expected non-null empty metadata object in parse response, got: %s", string(body))
	}

	var draft api.ImportDraftDTO
	if err := json.Unmarshal(body, &draft); err != nil {
		t.Fatalf("decode draft: %v", err)
	}
	if len(draft.Rows) != 3 {
		t.Fatalf("expected 3 rows, got %d", len(draft.Rows))
	}
	dupRow, newRow, clearRow := draft.Rows[0], draft.Rows[1], draft.Rows[2]

	// Invalid metadata payloads must return 422.
	tooMany := make(map[string]string, 31)
	for i := 0; i < 31; i++ {
		tooMany[fmt.Sprintf("k%d", i)] = "v"
	}
	invalidCases := []struct {
		name string
		meta map[string]string
	}{
		{"too_many", tooMany},
		{"empty_key", map[string]string{"   ": "val"}},
		{"control_key", map[string]string{"bad\nkey": "val"}},
		{"control_val", map[string]string{"note": "bad\x00val"}},
		{"dup_trimmed_key", map[string]string{"order_id": "1", " order_id ": "2"}},
		{"key_too_long", map[string]string{strings.Repeat("k", 65): "v"}},
		{"val_too_long", map[string]string{"note": strings.Repeat("v", 501)}},
	}
	for _, tc := range invalidCases {
		resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+newRow.ID, e.alex.ID, map[string]any{
			"metadata": tc.meta,
		})
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("invalid metadata %s: got %d, want 422 (%s)", tc.name, resp.StatusCode, body)
		}
	}

	// Patch valid multi-pair metadata (including trimmed key) on newRow.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+newRow.ID, e.alex.ID, map[string]any{
		"metadata": map[string]string{
			" order_id ": "BB-100",
			"store":      "Hayes Valley",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch newRow metadata = %d: %s", resp.StatusCode, body)
	}

	// Patch unrelated field omitting metadata must preserve saved metadata.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+newRow.ID, e.alex.ID, map[string]any{
		"description": "Blue Bottle Morning Latte",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch newRow desc = %d: %s", resp.StatusCode, body)
	}
	var updatedDraft api.ImportDraftDTO
	if err := json.Unmarshal(body, &updatedDraft); err != nil {
		t.Fatalf("decode updated draft: %v", err)
	}
	gotNew := updatedDraft.Rows[1]
	if gotNew.Metadata["order_id"] != "BB-100" || gotNew.Metadata["store"] != "Hayes Valley" || len(gotNew.Metadata) != 2 {
		t.Fatalf("expected metadata preserved after unrelated patch, got %+v", gotNew.Metadata)
	}

	// Patch metadata then explicitly clear it with {} on clearRow.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+clearRow.ID, e.alex.ID, map[string]any{
		"metadata": map[string]string{"temp_key": "remove-me"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set clearRow metadata = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+clearRow.ID, e.alex.ID, map[string]any{
		"metadata": map[string]string{},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear clearRow metadata = %d: %s", resp.StatusCode, body)
	}
	var clearedDraft api.ImportDraftDTO
	if err := json.Unmarshal(body, &clearedDraft); err != nil {
		t.Fatalf("decode cleared draft: %v", err)
	}
	if len(clearedDraft.Rows[2].Metadata) != 0 {
		t.Fatalf("expected empty metadata after clear, got %+v", clearedDraft.Rows[2].Metadata)
	}

	// Enable replace_existing on dupRow with non-empty metadata merging into orig:
	// should update receipt_ref, add import_ref, and preserve untouched store="SF #144".
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+dupRow.ID, e.alex.ID, map[string]any{
		"replace_existing":   true,
		"replace_expense_id": orig.ID,
		"selected":           true,
		"metadata": map[string]string{
			"receipt_ref": "IMP-REF",
			"import_ref":  "STMT-2026-12",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch dupRow replace+metadata = %d: %s", resp.StatusCode, body)
	}

	// Commit all 3 rows (1 replacement + 2 new expenses).
	resp, body = e.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("commit draft = %d: %s", resp.StatusCode, body)
	}
	var commitResp api.CommitImportDraftResponse
	if err := json.Unmarshal(body, &commitResp); err != nil {
		t.Fatalf("decode commit response: %v", err)
	}
	if len(commitResp.ReplacedExpenses) != 1 || len(commitResp.CommittedExpenses) != 2 {
		t.Fatalf("expected 1 replaced and 2 new, got %d replaced / %d new", len(commitResp.ReplacedExpenses), len(commitResp.CommittedExpenses))
	}

	replaced := commitResp.ReplacedExpenses[0]
	if replaced.Metadata["receipt_ref"] != "IMP-REF" || replaced.Metadata["import_ref"] != "STMT-2026-12" || replaced.Metadata["store"] != "SF #144" {
		t.Fatalf("unexpected merged replace metadata: %+v", replaced.Metadata)
	}

	var bbExp api.ExpenseDetailDTO
	for _, ex := range commitResp.CommittedExpenses {
		if ex.Description == "Blue Bottle Morning Latte" {
			bbExp = ex
		}
	}
	if bbExp.ID == "" {
		t.Fatal("missing committed Blue Bottle Morning Latte expense")
	}
	if bbExp.Metadata["order_id"] != "BB-100" || bbExp.Metadata["store"] != "Hayes Valley" {
		t.Fatalf("expected committed metadata on Blue Bottle expense, got %+v", bbExp.Metadata)
	}
	foundCreatedMeta := false
	for _, h := range bbExp.History {
		if h.Event == "created" && strings.Contains(h.AfterJSON, "BB-100") {
			foundCreatedMeta = true
		}
	}
	if !foundCreatedMeta {
		t.Fatalf("expected created history audit state to include metadata, got %+v", bbExp.History)
	}

	// Verify newly committed metadata keys show up in group suggestions autocomplete.
	resp, body = e.doJSON(t, http.MethodGet, "/api/groups/"+e.group.ID+"/suggestions", e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET suggestions = %d: %s", resp.StatusCode, body)
	}
	var sugg api.GroupSuggestionsResponse
	if err := json.Unmarshal(body, &sugg); err != nil {
		t.Fatalf("decode suggestions: %v", err)
	}
	for _, wantKey := range []string{"order_id", "store", "import_ref", "receipt_ref"} {
		if !slices.Contains(sugg.MetadataKeys, wantKey) {
			t.Fatalf("expected %q in suggestions metadata_keys %v", wantKey, sugg.MetadataKeys)
		}
	}

	// Verify merged metadata exceeding 30 entries on replace returns 422 and leaves target unchanged.
	fullMeta := make(map[string]string, 29)
	for i := 0; i < 29; i++ {
		fullMeta[fmt.Sprintf("orig_%02d", i)] = "v"
	}
	resp, body = e.doJSON(t, http.MethodPatch, "/api/groups/"+e.group.ID+"/expenses/"+orig.ID, e.alex.ID, map[string]any{
		"metadata": fullMeta,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("seed 29 metadata keys = %d: %s", resp.StatusCode, body)
	}
	overflowCSV := strings.Join([]string{
		"Date,Description,Amount",
		"2026-12-10,COSTCO WHSE #0421,-120.00",
		"2026-12-14,Atomic Sibling Coffee,-8.50",
	}, "\n")
	resp, body = e.uploadStatement(t, e.alex.ID, "overflow.csv", []byte(overflowCSV), "", true, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload overflow csv = %d: %s", resp.StatusCode, body)
	}
	var overflowDraft api.ImportDraftDTO
	if err := json.Unmarshal(body, &overflowDraft); err != nil {
		t.Fatalf("decode overflow draft: %v", err)
	}
	if len(overflowDraft.Rows) != 2 {
		t.Fatalf("expected 2 rows in overflow draft, got %d", len(overflowDraft.Rows))
	}
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+overflowDraft.ID+"/rows/"+overflowDraft.Rows[0].ID, e.alex.ID, map[string]any{
		"replace_existing":   true,
		"replace_expense_id": orig.ID,
		"selected":           true,
		"metadata": map[string]string{
			"extra_1": "a",
			"extra_2": "b",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch overflow draft row = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPost, "/api/import-drafts/"+overflowDraft.ID+"/commit", e.alex.ID, nil)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 when merged metadata exceeds 30 entries, got %d (%s)", resp.StatusCode, body)
	}

	// Verify atomic rollback: orig keeps its exact 29 keys, both draft rows stay uncommitted,
	// and the sibling row was NOT created in the group.
	resp, body = e.doJSON(t, http.MethodGet, "/api/groups/"+e.group.ID+"/expenses/"+orig.ID, e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("refetch orig expense = %d: %s", resp.StatusCode, body)
	}
	var origAfter api.ExpenseDetailDTO
	if err := json.Unmarshal(body, &origAfter); err != nil {
		t.Fatalf("decode orig after rollback: %v", err)
	}
	if len(origAfter.Metadata) != 29 {
		t.Fatalf("expected orig metadata count 29 after rollback, got %d (%+v)", len(origAfter.Metadata), origAfter.Metadata)
	}
	for k, v := range fullMeta {
		if origAfter.Metadata[k] != v {
			t.Fatalf("expected orig metadata[%q]=%q after rollback, got %q", k, v, origAfter.Metadata[k])
		}
	}

	resp, body = e.doJSON(t, http.MethodGet, "/api/import-drafts/"+overflowDraft.ID, e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("refetch overflow draft = %d: %s", resp.StatusCode, body)
	}
	var draftAfter api.ImportDraftDTO
	if err := json.Unmarshal(body, &draftAfter); err != nil {
		t.Fatalf("decode overflow draft after rollback: %v", err)
	}
	for _, r := range draftAfter.Rows {
		if r.CommittedAt != "" {
			t.Fatalf("expected draft row %q uncommitted after rollback, got committed_at=%q", r.Description, r.CommittedAt)
		}
	}

	activeExps, err := e.q.ListGroupActiveExpenses(context.Background(), e.group.ID)
	if err != nil {
		t.Fatalf("list group active expenses after rollback: %v", err)
	}
	for _, ex := range activeExps {
		if ex.Description == "Atomic Sibling Coffee" {
			t.Fatalf("expected sibling expense NOT created after rollback, found %+v", ex)
		}
	}
}

func TestImportLegacyExactCentsFallback(t *testing.T) {
	e := newImportTestEnv(t, false)
	ctx := context.Background()
	now := db.NowRFC3339()

	draft, err := e.q.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
		ID:            "d_legacy_exact",
		OwnerUserID:   e.alex.ID,
		TargetGroupID: e.group.ID,
		Source:        "generic",
		ParserMode:    "local_csv",
		CreatedAt:     now,
		UpdatedAt:     now,
	})
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	legacyCfg := fmt.Sprintf(`{"exact_cents":{%q:500,%q:500}}`, e.alex.ID, e.sam.ID)
	row, err := e.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:              "dr_legacy_exact",
		DraftID:         draft.ID,
		RowIndex:        0,
		RowDate:         "2026-12-20",
		Payee:           "Corner Store",
		Description:     "Snacks",
		Category:        "Groceries",
		TagsJson:        "[]",
		AmountMinor:     1000,
		PaidByUserID:    e.alex.ID,
		SplitMode:       "exact",
		SplitConfigJson: legacyCfg,
		Fingerprint:     "fp_legacy_exact",
		Selected:        1,
	})
	if err != nil {
		t.Fatalf("create draft row: %v", err)
	}

	// GET reads legacy exact_cents and exposes exact_minor only.
	resp, body := e.doJSON(t, http.MethodGet, "/api/import-drafts/"+draft.ID, e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET draft status=%d body=%s", resp.StatusCode, string(body))
	}
	if strings.Contains(string(body), "exact_cents") || !strings.Contains(string(body), `"exact_minor"`) {
		t.Fatalf("GET draft JSON should emit exact_minor only, got: %s", string(body))
	}
	var gotDraft api.ImportDraftDTO
	if err := json.Unmarshal(body, &gotDraft); err != nil {
		t.Fatalf("decode draft: %v", err)
	}
	if len(gotDraft.Rows) != 1 || gotDraft.Rows[0].SplitConfig.ExactMinor[e.alex.ID] != 500 || gotDraft.Rows[0].SplitConfig.ExactMinor[e.sam.ID] != 500 {
		t.Fatalf("unexpected ExactMinor from legacy draft row: %+v", gotDraft.Rows)
	}

	// Re-saving via PATCH writes exact_minor only to SQLite.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+row.ID, e.alex.ID, map[string]any{
		"description": "Snacks updated",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH draft row status=%d body=%s", resp.StatusCode, string(body))
	}
	var storedCfg string
	if err := e.sqlDB.QueryRowContext(ctx, `SELECT split_config_json FROM import_draft_rows WHERE id = ?`, row.ID).Scan(&storedCfg); err != nil {
		t.Fatalf("read stored split_config_json: %v", err)
	}
	if strings.Contains(storedCfg, "exact_cents") || !strings.Contains(storedCfg, `"exact_minor"`) {
		t.Fatalf("re-saved split_config_json should contain exact_minor only, got: %s", storedCfg)
	}
}

func TestImports_BatchActivityLogGroupingAndPerItemHistory(t *testing.T) {
	e := newImportTestEnv(t, false)
	ctx := context.Background()

	// 1. Multi-row import (54 expenses + 1 settlement = 55 rows across Jun 2023 – Dec 2026).
	draft, err := e.q.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
		ID:            db.NewID(),
		OwnerUserID:   e.alex.ID,
		TargetGroupID: e.group.ID,
		Source:        "splitwise",
		ParserMode:    "splitwise_json",
		FilenameHint:  "splitwise-export.json",
		WarningsJson:  "[]",
		CreatedAt:     "2026-12-25T00:00:00Z",
		UpdatedAt:     "2026-12-25T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("create batch draft: %v", err)
	}
	var wantExpenseTotal int64
	for i := 0; i < 54; i++ {
		date := "2024-05-10"
		amt := int64(2500)
		desc := fmt.Sprintf("Coffee Run %02d", i)
		if i == 0 {
			date = "2023-06-15"
			amt = 123456 // $1,234.56 to verify comma grouping in synthesized history
			desc = "Big Grocery Haul"
		} else if i == 53 {
			date = "2026-12-01"
		}
		wantExpenseTotal += amt
		if _, err := e.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
			ID:              db.NewID(),
			DraftID:         draft.ID,
			RowIndex:        int64(i),
			RowDate:         date,
			Payee:           "Store",
			Description:     desc,
			AmountMinor:     amt,
			Category:        "Groceries",
			TagsJson:        "[]",
			MetadataJson:    "{}",
			PaidByUserID:    e.alex.ID,
			SplitMode:       "default",
			SplitConfigJson: "{}",
			Fingerprint:     fmt.Sprintf("fp_batch_%d", i),
			Selected:        1,
		}); err != nil {
			t.Fatalf("create batch expense row %d: %v", i, err)
		}
	}
	if _, err := e.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:                 db.NewID(),
		DraftID:            draft.ID,
		RowIndex:           54,
		RowDate:            "2025-01-15",
		Description:        "Venmo payoff",
		AmountMinor:        5000,
		IsSettlement:       1,
		SettlementToUserID: sql.NullString{String: e.alex.ID, Valid: true},
		SettlementMethod:   "venmo",
		TagsJson:           "[]",
		MetadataJson:       "{}",
		PaidByUserID:       e.sam.ID,
		SplitMode:          "default",
		SplitConfigJson:    "{}",
		Fingerprint:        "fp_batch_settlement",
		Selected:           1,
	}); err != nil {
		t.Fatalf("create batch settlement row: %v", err)
	}

	commitResp, commitBody := e.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", e.alex.ID, nil)
	if commitResp.StatusCode != http.StatusOK {
		t.Fatalf("batch commit = %d: %s", commitResp.StatusCode, string(commitBody))
	}
	var commitOut api.CommitImportDraftResponse
	if err := json.Unmarshal(commitBody, &commitOut); err != nil {
		t.Fatalf("decode batch commit: %v", err)
	}
	if len(commitOut.CommittedExpenses) != 54 || len(commitOut.CommittedSettlements) != 1 {
		t.Fatalf("expected 54 expenses and 1 settlement, got %d / %d", len(commitOut.CommittedExpenses), len(commitOut.CommittedSettlements))
	}

	// Verify GET /activity returns exactly 1 import_batch entry (not 55 individual entries).
	actResp, actBody := e.doJSON(t, http.MethodGet, "/api/groups/"+e.group.ID+"/activity", e.alex.ID, nil)
	if actResp.StatusCode != http.StatusOK {
		t.Fatalf("GET activity = %d: %s", actResp.StatusCode, string(actBody))
	}
	var actOut struct {
		Activities []api.ActivityLogDTO `json:"activities"`
	}
	if err := json.Unmarshal(actBody, &actOut); err != nil {
		t.Fatalf("decode activity: %v", err)
	}
	if len(actOut.Activities) != 1 {
		t.Fatalf("expected 1 activity log entry after 55-row import, got %d: %+v", len(actOut.Activities), actOut.Activities)
	}
	batchLog := actOut.Activities[0]
	if batchLog.EntityType != "import_batch" || batchLog.EntityID != draft.ID || batchLog.Action != "imported" {
		t.Fatalf("unexpected batch activity log metadata: %+v", batchLog)
	}
	wantSummary := "Alex imported 54 expenses and 1 settlement from Splitwise JSON (Jun 2023 – Dec 2026)"
	if batchLog.Summary != wantSummary {
		t.Fatalf("batch summary = %q, want %q", batchLog.Summary, wantSummary)
	}
	var batchMeta struct {
		DraftID          string `json:"draft_id"`
		Source           string `json:"source"`
		FilenameHint     string `json:"filename_hint"`
		ExpenseCount     int    `json:"expense_count"`
		SettlementCount  int    `json:"settlement_count"`
		RefundCount      int    `json:"refund_count"`
		ReplacedCount    int    `json:"replaced_count"`
		TotalItems       int    `json:"total_items"`
		TotalAmountMinor int64  `json:"total_amount_minor"`
		Currency         string `json:"currency"`
		DateMin          string `json:"date_min"`
		DateMax          string `json:"date_max"`
		ItemsTruncated   bool   `json:"items_truncated"`
		Items            []struct {
			EntityType  string `json:"entity_type"`
			ID          string `json:"id"`
			Title       string `json:"title"`
			Date        string `json:"date"`
			AmountMinor int64  `json:"amount_minor"`
			Currency    string `json:"currency"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(batchLog.AfterJSON), &batchMeta); err != nil {
		t.Fatalf("decode batch after_json: %v (raw=%s)", err, batchLog.AfterJSON)
	}
	if batchMeta.DraftID != draft.ID || batchMeta.Source != "splitwise" || batchMeta.FilenameHint != "splitwise-export.json" {
		t.Fatalf("unexpected batch draft/source metadata: %+v", batchMeta)
	}
	if batchMeta.ExpenseCount != 54 || batchMeta.SettlementCount != 1 || batchMeta.RefundCount != 0 || batchMeta.ReplacedCount != 0 {
		t.Fatalf("unexpected batch counts: %+v", batchMeta)
	}
	if batchMeta.TotalItems != 55 || len(batchMeta.Items) != 50 || !batchMeta.ItemsTruncated {
		t.Fatalf("expected capped preview len=50 total=55 truncated=true, got len=%d total=%d truncated=%t", len(batchMeta.Items), batchMeta.TotalItems, batchMeta.ItemsTruncated)
	}
	if batchMeta.TotalAmountMinor != wantExpenseTotal || batchMeta.Currency != "USD" {
		t.Fatalf("unexpected batch total: %d %s, want %d USD", batchMeta.TotalAmountMinor, batchMeta.Currency, wantExpenseTotal)
	}
	if batchMeta.DateMin != "2023-06-15" || batchMeta.DateMax != "2026-12-01" {
		t.Fatalf("unexpected batch date range: %s – %s", batchMeta.DateMin, batchMeta.DateMax)
	}

	// Opening the imported $1,234.56 expense still shows its imported history entry with comma grouping.
	var bigExpID string
	for _, exp := range commitOut.CommittedExpenses {
		if exp.Description == "Big Grocery Haul" {
			bigExpID = exp.ID
			break
		}
	}
	if bigExpID == "" {
		t.Fatal("missing Big Grocery Haul in committed expenses")
	}
	detailResp, detailBody := e.doJSON(t, http.MethodGet, "/api/groups/"+e.group.ID+"/expenses/"+bigExpID, e.alex.ID, nil)
	if detailResp.StatusCode != http.StatusOK {
		t.Fatalf("GET imported expense detail = %d: %s", detailResp.StatusCode, string(detailBody))
	}
	var bigDetail api.ExpenseDetailDTO
	if err := json.Unmarshal(detailBody, &bigDetail); err != nil {
		t.Fatalf("decode big expense detail: %v", err)
	}
	foundBigHistory := false
	for _, h := range bigDetail.History {
		if h.Event == "created" && strings.Contains(h.Summary, "Alex imported") && strings.Contains(h.Summary, "$1,234.56") && strings.Contains(h.Detail, "Imported on 2023-06-15 at $1,234.56") {
			foundBigHistory = true
			break
		}
	}
	if !foundBigHistory {
		t.Fatalf("expected synthesized imported history entry with $1,234.56, got %+v", bigDetail.History)
	}

	// 2. Single-row import still emits a single normal item activity log row with comma grouping.
	singleDraft, err := e.q.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
		ID:            db.NewID(),
		OwnerUserID:   e.alex.ID,
		TargetGroupID: e.group.ID,
		Source:        "citi",
		ParserMode:    "local_csv",
		FilenameHint:  "citi.csv",
		WarningsJson:  "[]",
		CreatedAt:     "2026-12-25T01:00:00Z",
		UpdatedAt:     "2026-12-25T01:00:00Z",
	})
	if err != nil {
		t.Fatalf("create single draft: %v", err)
	}
	if _, err := e.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:              db.NewID(),
		DraftID:         singleDraft.ID,
		RowIndex:        0,
		RowDate:         "2026-12-20",
		Payee:           "Hotel",
		Description:     "Weekend Stay",
		AmountMinor:     150075,
		Category:        "Travel",
		TagsJson:        "[]",
		MetadataJson:    "{}",
		PaidByUserID:    e.alex.ID,
		SplitMode:       "default",
		SplitConfigJson: "{}",
		Fingerprint:     "fp_single_hotel",
		Selected:        1,
	}); err != nil {
		t.Fatalf("create single row: %v", err)
	}
	singleResp, singleBody := e.doJSON(t, http.MethodPost, "/api/import-drafts/"+singleDraft.ID+"/commit", e.alex.ID, nil)
	if singleResp.StatusCode != http.StatusOK {
		t.Fatalf("single commit = %d: %s", singleResp.StatusCode, string(singleBody))
	}
	var singleOut api.CommitImportDraftResponse
	if err := json.Unmarshal(singleBody, &singleOut); err != nil {
		t.Fatalf("decode single commit: %v", err)
	}
	singleExpID := singleOut.CommittedExpenses[0].ID

	actResp2, actBody2 := e.doJSON(t, http.MethodGet, "/api/groups/"+e.group.ID+"/activity", e.alex.ID, nil)
	if actResp2.StatusCode != http.StatusOK {
		t.Fatalf("GET activity after single commit = %d: %s", actResp2.StatusCode, string(actBody2))
	}
	var actOut2 struct {
		Activities []api.ActivityLogDTO `json:"activities"`
	}
	if err := json.Unmarshal(actBody2, &actOut2); err != nil {
		t.Fatalf("decode activity 2: %v", err)
	}
	if len(actOut2.Activities) != 2 {
		t.Fatalf("expected 2 total activity log entries (1 batch + 1 single), got %d", len(actOut2.Activities))
	}
	var singleLog *api.ActivityLogDTO
	for i := range actOut2.Activities {
		if actOut2.Activities[i].EntityID == singleExpID {
			singleLog = &actOut2.Activities[i]
			break
		}
	}
	if singleLog == nil {
		t.Fatalf("expected single-row expense activity log for %s, got %+v", singleExpID, actOut2.Activities)
	}
	if singleLog.EntityType != "expense" || singleLog.Action != "created" || !strings.Contains(singleLog.Summary, "$1,500.75") {
		t.Fatalf("unexpected single-row import activity log: %+v", singleLog)
	}
}

func TestImports_BatchHistoryEdgeCases(t *testing.T) {
	e := newImportTestEnv(t, false)
	ctx := context.Background()

	// Seed an existing expense to be replaced inside a multi-row import batch.
	orig := e.seedExpense(t, "Existing Grocery", "2026-12-01", 8000, []string{"groceries"})

	draft, err := e.q.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
		ID:            db.NewID(),
		OwnerUserID:   e.alex.ID,
		TargetGroupID: e.group.ID,
		Source:        "splitwise",
		ParserMode:    "splitwise_json",
		FilenameHint:  "edge-cases.json",
		WarningsJson:  "[]",
		CreatedAt:     "2026-12-25T00:00:00Z",
		UpdatedAt:     "2026-12-25T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}

	// Row 0: replace_existing = true targeting orig.
	if _, err := e.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:               db.NewID(),
		DraftID:          draft.ID,
		RowIndex:         0,
		RowDate:          "2026-12-01",
		Payee:            "Existing Grocery",
		Description:      "Existing Grocery Updated",
		AmountMinor:      9200,
		Category:         "Groceries",
		TagsJson:         "[]",
		MetadataJson:     "{}",
		PaidByUserID:     e.alex.ID,
		SplitMode:        "default",
		SplitConfigJson:  "{}",
		Fingerprint:      "fp_edge_replace",
		ReplaceExisting:  1,
		ReplaceExpenseID: sql.NullString{String: orig.ID, Valid: true},
		Selected:         1,
	}); err != nil {
		t.Fatalf("create replace row: %v", err)
	}

	// Row 1: new foreign-currency (JPY in USD group) expense.
	fxRow, err := e.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:              db.NewID(),
		DraftID:         draft.ID,
		RowIndex:        1,
		RowDate:         "2026-12-10",
		Payee:           "Tokyo Ramen",
		Description:     "Dinner in Shinjuku",
		AmountMinor:     3200, // $32.00 canonical USD
		Category:        "Dining",
		TagsJson:        "[]",
		MetadataJson:    "{}",
		PaidByUserID:    e.alex.ID,
		SplitMode:       "default",
		SplitConfigJson: "{}",
		Fingerprint:     "fp_edge_fx",
		Selected:        1,
	})
	if err != nil {
		t.Fatalf("create FX row: %v", err)
	}
	if _, err := e.q.SetImportDraftRowFX(ctx, sqlc.SetImportDraftRowFXParams{
		Currency:            "USD",
		OriginalAmountMinor: sql.NullInt64{Int64: 5000, Valid: true},
		OriginalCurrency:    sql.NullString{String: "JPY", Valid: true},
		FxRate:              sql.NullString{String: "0.0064", Valid: true},
		FxRateDate:          sql.NullString{String: "2026-12-10", Valid: true},
		FxSource:            "manual",
		ID:                  fxRow.ID,
		DraftID:             draft.ID,
	}); err != nil {
		t.Fatalf("set FX on draft row: %v", err)
	}

	// Row 2: refund on orig (will be soft-deleted after commit).
	if _, err := e.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:                       db.NewID(),
		DraftID:                  draft.ID,
		RowIndex:                 2,
		RowDate:                  "2026-12-03",
		Payee:                    "Existing Grocery",
		Description:              "Spoiled produce credit",
		AmountMinor:              1000,
		IsRefund:                 1,
		TagsJson:                 "[]",
		MetadataJson:             "{}",
		PaidByUserID:             e.alex.ID,
		SplitMode:                "default",
		SplitConfigJson:          "{}",
		Fingerprint:              "fp_edge_refund",
		SuggestedParentExpenseID: sql.NullString{String: orig.ID, Valid: true},
		Selected:                 1,
	}); err != nil {
		t.Fatalf("create refund row: %v", err)
	}

	commitResp, commitBody := e.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", e.alex.ID, nil)
	if commitResp.StatusCode != http.StatusOK {
		t.Fatalf("commit edge draft = %d: %s", commitResp.StatusCode, string(commitBody))
	}
	var commitOut api.CommitImportDraftResponse
	if err := json.Unmarshal(commitBody, &commitOut); err != nil {
		t.Fatalf("decode edge commit: %v", err)
	}
	if len(commitOut.ReplacedExpenses) != 1 || len(commitOut.CommittedExpenses) != 1 || len(commitOut.CommittedRefunds) != 1 {
		t.Fatalf("unexpected commit counts: replaced=%d exp=%d ref=%d", len(commitOut.ReplacedExpenses), len(commitOut.CommittedExpenses), len(commitOut.CommittedRefunds))
	}

	// 1. Replaced expense inside a batch must still retain its "edited" history entry.
	foundReplacedEdited := false
	for _, h := range commitOut.ReplacedExpenses[0].History {
		if h.Event == "edited" && strings.Contains(h.Summary, "via statement import") {
			foundReplacedEdited = true
			break
		}
	}
	if !foundReplacedEdited {
		t.Fatalf("expected replaced expense in batch to keep edited history entry, got %+v", commitOut.ReplacedExpenses[0].History)
	}

	// 2. Edit the batch-imported FX expense and verify its synthesized "imported" history entry
	// still reflects the original imported amount/date/title/FX values.
	fxExpID := commitOut.CommittedExpenses[0].ID
	patchResp, patchBody := e.doJSON(t, http.MethodPatch, "/api/groups/"+e.group.ID+"/expenses/"+fxExpID, e.alex.ID, map[string]any{
		"description":  "Renamed After Edit",
		"amount_minor": 4500,
		"expense_date": "2026-12-12",
	})
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH fx expense = %d: %s", patchResp.StatusCode, string(patchBody))
	}
	var patchedDetail api.ExpenseDetailDTO
	if err := json.Unmarshal(patchBody, &patchedDetail); err != nil {
		t.Fatalf("decode patched fx expense: %v", err)
	}
	var importedEntry *api.HistoryEntryDTO
	for i := range patchedDetail.History {
		if patchedDetail.History[i].Event == "created" {
			importedEntry = &patchedDetail.History[i]
			break
		}
	}
	if importedEntry == nil {
		t.Fatalf("missing synthesized imported entry after edit: %+v", patchedDetail.History)
	}
	if !strings.Contains(importedEntry.Summary, "Dinner in Shinjuku") || !strings.Contains(importedEntry.Summary, "$32.00") {
		t.Fatalf("synthesized imported summary mutated after edit: %q", importedEntry.Summary)
	}
	if !strings.Contains(importedEntry.Detail, "Imported on 2026-12-10 at $32.00") {
		t.Fatalf("synthesized imported detail mutated after edit: %q", importedEntry.Detail)
	}
	var auditState struct {
		Description         string `json:"description"`
		ExpenseDate         string `json:"expense_date"`
		AmountMinor         int64  `json:"amount_minor"`
		OriginalAmountMinor *int64 `json:"original_amount_minor"`
		OriginalCurrency    string `json:"original_currency"`
		FXRate              string `json:"fx_rate"`
		FXRateDate          string `json:"fx_rate_date"`
		FXSource            string `json:"fx_source"`
	}
	if err := json.Unmarshal([]byte(importedEntry.AfterJSON), &auditState); err != nil {
		t.Fatalf("decode imported after_json: %v", err)
	}
	if auditState.AmountMinor != 3200 || auditState.ExpenseDate != "2026-12-10" || auditState.Description != "Dinner in Shinjuku" {
		t.Fatalf("synthesized imported state mutated after edit: %+v", auditState)
	}
	if auditState.OriginalAmountMinor == nil || *auditState.OriginalAmountMinor != 5000 ||
		auditState.OriginalCurrency != "JPY" || auditState.FXRate != "0.0064" ||
		auditState.FXRateDate != "2026-12-10" || auditState.FXSource != "manual" {
		t.Fatalf("expected original JPY FX fields preserved in synthesized after_json, got %+v", auditState)
	}

	// 3. Soft-delete the batch-imported refund and verify its synthesized refund_created entry
	// still has deleted: false in after_json.
	refundID := commitOut.CommittedRefunds[0].ID
	delResp, delBody := e.doJSON(t, http.MethodDelete, "/api/groups/"+e.group.ID+"/refunds/"+refundID, e.alex.ID, nil)
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE refund = %d: %s", delResp.StatusCode, string(delBody))
	}
	origResp, origBody := e.doJSON(t, http.MethodGet, "/api/groups/"+e.group.ID+"/expenses/"+orig.ID, e.alex.ID, nil)
	if origResp.StatusCode != http.StatusOK {
		t.Fatalf("GET orig expense = %d: %s", origResp.StatusCode, string(origBody))
	}
	var origDetail api.ExpenseDetailDTO
	if err := json.Unmarshal(origBody, &origDetail); err != nil {
		t.Fatalf("decode orig expense: %v", err)
	}
	var refundCreatedEntry *api.HistoryEntryDTO
	for i := range origDetail.History {
		if origDetail.History[i].Event == "refund_created" && origDetail.History[i].ID == "imported-refund-"+refundID {
			refundCreatedEntry = &origDetail.History[i]
			break
		}
	}
	if refundCreatedEntry == nil {
		t.Fatalf("missing synthesized refund_created entry after soft-delete: %+v", origDetail.History)
	}
	var refundAudit struct {
		RefundID string `json:"refund_id"`
		Deleted  bool   `json:"deleted"`
	}
	if err := json.Unmarshal([]byte(refundCreatedEntry.AfterJSON), &refundAudit); err != nil {
		t.Fatalf("decode synthesized refund after_json: %v", err)
	}
	if refundAudit.RefundID != refundID || refundAudit.Deleted {
		t.Fatalf("expected synthesized refund_created after_json deleted=false, got %+v", refundAudit)
	}
}

func TestImports_PDFGeminiCreditsExhausted(t *testing.T) {
	env := newImportTestEnv(t, false)
	env.pdfSpy.err = &apierrors.CreateInteractionClientError{
		Error_: interactions.Error{
			Code:    genai.Ptr("payment_required"),
			Message: genai.Ptr("Your prepayment credits are depleted."),
		},
	}

	unstructuredPDF := []byte("%PDF-1.4\n1 0 obj\n<< /Length 22 >>\nstream\nBT (No table rows) Tj ET\nendstream\nendobj\n%%EOF\n")
	resp, body := env.uploadStatement(t, env.alex.ID, "bilt.pdf", unstructuredPDF, "", true, nil)
	env.assertPrivateNoStore(t, resp)
	if resp.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("expected 402 Payment Required, got %d: %s", resp.StatusCode, string(body))
	}
	raw := string(body)
	if strings.Contains(strings.ToLower(raw), "prepayment credits are depleted") {
		t.Fatalf("leaked raw upstream error to client: %s", raw)
	}
	var problem struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
		Title  string `json:"title"`
	}
	if err := json.Unmarshal(body, &problem); err != nil {
		t.Fatalf("decode 402 problem body: %v (raw=%s)", err, raw)
	}
	if problem.Code != "gemini_credits_exhausted" {
		t.Fatalf("problem.code = %q, want gemini_credits_exhausted (raw=%s)", problem.Code, raw)
	}
	combined := strings.ToLower(problem.Detail + " " + problem.Title)
	if !strings.Contains(combined, "out of credits") {
		t.Fatalf("expected out of credits message in 402 response, got %s", raw)
	}
}
