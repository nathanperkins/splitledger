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

	sessions := newTestSessionManager(t, false)

	q := sqlc.New(sqlDB)
	now := db.NowRFC3339()
	alex := seedTestUser(t, q, "u_alex", "alex@example.com", "Alex", now)
	sam := seedTestUser(t, q, "u_sam", "sam@example.com", "Sam", now)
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
	return signTestSessionCookie(t, e.sessions, userID)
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
	return doServerJSON(t, e.server.URL, e.sessions, method, path, body, userID, nil)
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
