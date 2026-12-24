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
	server     *httptest.Server
	alex       sqlc.User
	sam        sqlc.User
	group      sqlc.Group
}

func newImportTestEnv(t *testing.T, enablePush bool) *importTestEnv {
	t.Helper()
	ctx := context.Background()

	sqlDB, err := db.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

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
				{Date: "2026-12-20", Description: "BILT DINING", AmountCents: 4500, IsRefund: false, SuggestedTags: []string{"dining"}},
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

func (e *importTestEnv) seedExpense(t *testing.T, desc, date string, amountCents int64, tags []string) api.ExpenseDetailDTO {
	t.Helper()
	resp, body := e.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", e.group.ID), e.alex.ID, map[string]any{
		"description":     desc,
		"expense_date":    date,
		"amount_cents":    amountCents,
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
			// Row 0: Costco duplicate flagged, unchecked, tagged groceries.
			if draft.Rows[0].DuplicateOfDescription != "Costco Wholesale Run" || draft.Rows[0].Selected {
				t.Fatalf("costco row unexpected: %+v", draft.Rows[0])
			}
			if !slices.Contains(draft.Rows[0].Tags, "groceries") {
				t.Fatalf("expected groceries tag on costco row, got %v", draft.Rows[0].Tags)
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

	// Unstructured PDF with opt-in disabled: 422 and extractor call count == 0.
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
		t.Fatalf("extractor called %d times when opt-in disabled", env.pdfSpy.calls.Load())
	}

	// Re-upload with allow_gemini_pdf=true placed AFTER file part to verify order-independent parsing.
	resp, body = env.uploadStatement(t, env.alex.ID, "bilt.pdf", unstructuredPDF, "true", true, nil)
	env.assertPrivateNoStore(t, resp)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 on opt-in PDF, got %d: %s", resp.StatusCode, string(body))
	}
	if env.pdfSpy.calls.Load() != 1 {
		t.Fatalf("extractor called %d times, want 1", env.pdfSpy.calls.Load())
	}
	var draft api.ImportDraftDTO
	if err := json.Unmarshal(body, &draft); err != nil {
		t.Fatalf("decode opt-in draft: %v", err)
	}
	if draft.ParserMode != statement.ModeGeminiPDF || draft.Source != statement.SourcePDF || len(draft.Rows) != 1 {
		t.Fatalf("unexpected opt-in draft: %+v", draft)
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

	// PATCH validation edge cases: attaching parent to non-refund rejected (422), exact split mismatch on amount_cents change (422).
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
		"split_config": map[string]any{"exact_cents": map[string]int64{env.alex.ID: 3000, env.sam.ID: 2500}},
	})
	if rExact.StatusCode != http.StatusOK {
		t.Fatalf("set valid exact split = %d, want 200", rExact.StatusCode)
	}
	rExactMismatch, _ := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[2].ID, env.alex.ID, map[string]any{
		"amount_cents": 6000,
	})
	if rExactMismatch.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("amount_cents change invalidating exact split = %d, want 422", rExactMismatch.StatusCode)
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

	// Re-link refund row and commit selected (rows 0 and 1; row 2 remains uncommitted).
	if rRelink, bRelink := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[1].ID, env.alex.ID, map[string]any{
		"suggested_parent_expense_id": tj.ID,
	}); rRelink.StatusCode != http.StatusOK {
		t.Fatalf("relink refund row failed (%d): %s", rRelink.StatusCode, string(bRelink))
	}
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

	// Verify activity_logs recorded both committed rows.
	var actCount int
	if err := env.sqlDB.QueryRow(`SELECT COUNT(*) FROM activity_logs WHERE entity_id IN (?, ?)`, commitOut.CommittedExpenses[0].ID, tj.ID).Scan(&actCount); err != nil {
		t.Fatalf("count activity logs: %v", err)
	}
	if actCount < 2 {
		t.Fatalf("expected at least 2 activity_logs entries, got %d", actCount)
	}

	// Exactly ONE partner push notification sent to Sam and ZERO to actor Alex.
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
		"amount_cents": 1999,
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
			RowDate: "2026-12-20", Description: "Item", AmountCents: 100,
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
