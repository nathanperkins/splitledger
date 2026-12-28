package bdd_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
	"github.com/nathanperkins/splitledger/internal/push"
	"github.com/nathanperkins/splitledger/internal/receipt"
	"github.com/nathanperkins/splitledger/internal/statement"
	"github.com/nathanperkins/splitledger/internal/storage"
	"github.com/nathanperkins/splitledger/internal/testdb"
)

func newHTTPTestServer(h http.Handler) *httptest.Server {
	return httptest.NewServer(h)
}

func TestFeatures(t *testing.T) {
	suite := godog.TestSuite{
		ScenarioInitializer: func(ctx *godog.ScenarioContext) {
			sc := newScenarioContext(t)
			ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
				if err := sc.startServer("development", true, auth.OAuthConfig{}); err != nil {
					return c, err
				}
				return c, nil
			})
			ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
				sc.cleanup()
				return c, nil
			})
			registerSteps(ctx, sc)
			registerCategorySteps(ctx, sc)
			registerPayeeSteps(ctx, sc)
			registerDuplicateReplaceSteps(ctx, sc)
			registerItemsPersonalSteps(ctx, sc)
			registerSecurityOpsSteps(ctx, sc)
		},
		Options: &godog.Options{
			Format:   "pretty",
			Paths:    []string{"../../specs"},
			Tags:     "@phase1 && @api",
			Strict:   true,
			TestingT: t,
		},
	}

	if suite.Run() != 0 {
		t.Fatal("non-zero status returned, failed to run feature tests")
	}
}

func TestRefundsFeatures(t *testing.T) {
	suite := godog.TestSuite{
		ScenarioInitializer: func(ctx *godog.ScenarioContext) {
			sc := newScenarioContext(t)
			ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
				if err := sc.startServer("development", true, auth.OAuthConfig{}); err != nil {
					return c, err
				}
				return c, nil
			})
			ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
				sc.cleanup()
				return c, nil
			})
			registerSteps(ctx, sc)
			registerRefundSteps(ctx, sc)
		},
		Options: &godog.Options{
			Format:   "pretty",
			Paths:    []string{"../../specs/03_refunds.feature"},
			Tags:     "@phase2 && @api",
			Strict:   true,
			TestingT: t,
		},
	}

	if suite.Run() != 0 {
		t.Fatal("non-zero status returned, failed to run refunds feature tests")
	}
}

func TestPhase2ExtrasFeatures(t *testing.T) {
	suite := godog.TestSuite{
		ScenarioInitializer: func(ctx *godog.ScenarioContext) {
			sc := newScenarioContext(t)
			ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
				if err := sc.startServer("development", true, auth.OAuthConfig{}); err != nil {
					return c, err
				}
				return c, nil
			})
			ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
				sc.cleanup()
				return c, nil
			})
			registerSteps(ctx, sc)
			registerRefundSteps(ctx, sc)
			registerPhase2ExtrasSteps(ctx, sc)
			registerCategorySteps(ctx, sc)
			registerPayeeSteps(ctx, sc)
		},
		Options: &godog.Options{
			Format:   "pretty",
			Paths:    []string{"../../specs/06_venmo_recurring_spending_push.feature"},
			Tags:     "@phase2 && @api",
			Strict:   true,
			TestingT: t,
		},
	}

	if suite.Run() != 0 {
		t.Fatal("non-zero status returned, failed to run phase2 extras feature tests")
	}
}

func TestReceiptScanningFeatures(t *testing.T) {
	suite := godog.TestSuite{
		ScenarioInitializer: func(ctx *godog.ScenarioContext) {
			sc := newScenarioContext(t)
			ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
				if err := sc.startServer("development", true, auth.OAuthConfig{}); err != nil {
					return c, err
				}
				return c, nil
			})
			ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
				sc.cleanup()
				return c, nil
			})
			registerSteps(ctx, sc)
			registerReceiptSteps(ctx, sc)
		},
		Options: &godog.Options{
			Format:   "pretty",
			Paths:    []string{"../../specs/04_receipt_scanning.feature"},
			Tags:     "@phase3 && @api",
			Strict:   true,
			TestingT: t,
		},
	}

	if suite.Run() != 0 {
		t.Fatal("non-zero status returned, failed to run receipt scanning feature tests")
	}
}

func TestPhase3PushFeatures(t *testing.T) {
	suite := godog.TestSuite{
		ScenarioInitializer: func(ctx *godog.ScenarioContext) {
			sc := newScenarioContext(t)
			ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
				sc.pushSender = &bddPushSender{errFor: make(map[string]error)}
				if err := sc.startServerWithPush("development", true, auth.OAuthConfig{}, sc.pushSender, "BEl62iUYgUivxIkv69yViEuiBIa-Ib9-SkvMeAtA3LFgDzkrxZJjSgSnfckjBJuBkr3qBUYIHBQFLXYp5Nksh8U"); err != nil {
					return c, err
				}
				return c, nil
			})
			ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
				sc.cleanup()
				return c, nil
			})
			registerSteps(ctx, sc)
			registerPushSteps(ctx, sc)
			ctx.Step(`^"([^"]*)" adds an expense "([^"]*)" on "([^"]*)" for "([^"]*)" with "Repeat monthly" enabled$`, sc.givenAddExpenseRepeatMonthly)
		},
		Options: &godog.Options{
			Format:   "pretty",
			Paths:    []string{"../../specs/06_venmo_recurring_spending_push.feature"},
			Tags:     "@phase3 && @api",
			Strict:   true,
			TestingT: t,
		},
	}

	if suite.Run() != 0 {
		t.Fatal("non-zero status returned, failed to run phase3 push feature tests")
	}
}

func TestStatementImportFeatures(t *testing.T) {
	suite := godog.TestSuite{
		ScenarioInitializer: func(ctx *godog.ScenarioContext) {
			sc := newScenarioContext(t)
			ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
				sc.statementPDFSpy = &bddStatementPDFSpy{
					model: statement.NewGeminiPDFExtractor("", "").Model(),
					res: statement.ParseResult{
						Source:     statement.SourcePDF,
						ParserMode: statement.ModeGeminiPDF,
						Rows: []statement.ParsedRow{
							{Date: "2026-12-20", Description: "BILT DINING", AmountMinor: 4500, IsRefund: false, SuggestedTags: []string{"dining"}},
						},
					},
				}
				if err := sc.startServer("development", true, auth.OAuthConfig{}); err != nil {
					return c, err
				}
				return c, nil
			})
			ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
				sc.cleanup()
				return c, nil
			})
			registerSteps(ctx, sc)
			registerStatementImportSteps(ctx, sc)
			registerDuplicateReplaceSteps(ctx, sc)
		},
		Options: &godog.Options{
			Format:   "pretty",
			Paths:    []string{"../../specs/05_statement_import_drafts.feature"},
			Tags:     "@phase4 && @api",
			Strict:   true,
			TestingT: t,
		},
	}

	if suite.Run() != 0 {
		t.Fatal("non-zero status returned, failed to run statement import feature tests")
	}
}

func TestMultiCurrencyFXFeatures(t *testing.T) {
	suite := godog.TestSuite{
		ScenarioInitializer: func(ctx *godog.ScenarioContext) {
			sc := newScenarioContext(t)
			ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
				sc.resetFXState()
				if err := sc.startServer("development", true, auth.OAuthConfig{}); err != nil {
					return c, err
				}
				return c, nil
			})
			ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
				sc.cleanup()
				return c, nil
			})
			registerSteps(ctx, sc)
			registerFXSteps(ctx, sc)
		},
		Options: &godog.Options{
			Format:   "pretty",
			Paths:    []string{"../../specs/08_multi_currency_fx.feature"},
			Tags:     "@phase5 && @api",
			Strict:   true,
			TestingT: t,
		},
	}

	if suite.Run() != 0 {
		t.Fatal("non-zero status returned, failed to run multi-currency FX feature tests")
	}
}

func TestMCPIntegrationFeatures(t *testing.T) {
	suite := godog.TestSuite{
		ScenarioInitializer: func(ctx *godog.ScenarioContext) {
			sc := newScenarioContext(t)
			ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
				sc.resetMCPState()
				if err := sc.startServer("development", true, auth.OAuthConfig{}); err != nil {
					return c, err
				}
				return c, nil
			})
			ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
				sc.cleanup()
				return c, nil
			})
			registerSteps(ctx, sc)
			registerMCPSteps(ctx, sc)
		},
		Options: &godog.Options{
			Format:   "pretty",
			Paths:    []string{"../../specs/09_mcp_integration.feature"},
			Tags:     "@phase6 && @api",
			Strict:   true,
			TestingT: t,
		},
	}

	if suite.Run() != 0 {
		t.Fatal("non-zero status returned, failed to run MCP integration feature tests")
	}
}

type pendingItemized struct {
	description string
	date        string
	paidByID    string
	items       []api.ExpenseItemDTO
}

type venmoResponse struct {
	Handle          string `json:"handle"`
	RecipientName   string `json:"recipient_name"`
	AmountMinor     int64  `json:"amount_minor"`
	AmountFormatted string `json:"amount_formatted"`
	Note            string `json:"note"`
	MobileDeepLink  string `json:"mobile_deep_link"`
	DesktopURL      string `json:"desktop_url"`
}

type tagSuggestResp struct {
	Tags []string `json:"tags"`
	Icon string   `json:"icon"`
}

type reactionsResp struct {
	EntityType string                 `json:"entity_type"`
	EntityID   string                 `json:"entity_id"`
	Reactions  []api.ReactionGroupDTO `json:"reactions"`
}

type recordedExpense struct {
	ID          string
	AmountMinor int64
	ExpenseDate string
}

type scenarioContext struct {
	t        *testing.T
	tempDir  string
	sqlDB    *sql.DB
	queries  *sqlc.Queries
	sessions *auth.SessionManager
	store    *storage.LocalStorage
	server   *httptest.Server
	client   *http.Client

	usersByName  map[string]sqlc.User
	usersByID    map[string]sqlc.User
	groupsByName map[string]string
	activeGroup  string
	activeUserID string

	expensesByDesc        map[string]string
	expenseRecords        map[string]recordedExpense
	recurringByDesc       map[string]string
	commentsByBody        map[string]string
	draftsByAlias         map[string]string
	cpLabels              map[string]map[string]string // label -> userID -> checkpointID
	lastExpense           *api.ExpenseDetailDTO
	lastRefund            *api.RefundDTO
	lastRecurring         *api.RecurringRuleDTO
	lastDueSuggestions    []api.RecurringRuleDTO
	lastSpending          *api.SpendingSummaryDTO
	lastExportCT          string
	lastExportHeaders     http.Header
	lastExportBody        []byte
	lastBackup            *api.GroupBackupExport
	lastCheckedUser       string
	lastPreview           *api.EditPreviewResponse
	lastLedger            *api.LedgerResponse
	lastTagSuggest        *tagSuggestResp
	lastDupCheck          *api.CheckDuplicatesResponse
	lastDupCheckAmount    int64
	lastDupCheckDate      string
	lastVenmo             *venmoResponse
	lastStatus            int
	lastBody              []byte
	lastResp              *http.Response
	lastStatuses          []int
	itemizedDraft         *pendingItemized
	allowSeedOwed         bool
	firstExpID            string
	secondExpID           string
	firstViewJSON         []byte
	secondViewJSON        []byte
	lastSettlementMethod  string
	oauthState            *http.Cookie
	allowedEmails         []string
	adminEmails           []string
	reconciliationGuard   *api.ReconciliationGuard
	env                   string
	balanceBeforeDue      map[string]int64
	receiptExtractor      receipt.Extractor
	statementPDFSpy       *bddStatementPDFSpy
	lastImportDraft       *api.ImportDraftDTO
	lastCommitResp        *api.CommitImportDraftResponse
	configuredGeminiModel string
	lastScan              *api.ScanReceiptResponse
	lastIntakeToken       string
	lastIntakeID          string
	lastIntakeOpenURL     string
	receiptDraftItems     []receiptItemDraft
	receiptDraftActive    bool
	receiptDraftTax       int64
	receiptDraftTip       int64
	pushSender            *bddPushSender
	pushSvc               *push.Service
	lastSettlementDetail  *api.SettlementCheckpointDetailResponse
	lastBulkUpdatedCount  int
	lastBulkExpenseIDs    []string
	lastActivityBeforeID  string
	lastStoredItems       []map[string]any
	lastRefundableItems   []api.RefundableItemDTO
	lastReceiptTaxMinor   int64
	lastTrends            *api.SpendingTrendsDTO
	lastReconciliation    *api.ReconciliationStatusDTO
	lastBatchItems        *api.ImportBatchItemPageDTO
	lastBulkRuleIDs       []string
	lastRecurringID       string
	lastPushFlushCount    int

	// FX suite state
	fxService    *fx.Service
	fxProvider   *httptest.Server
	fxMockNow    time.Time
	fxQuota      *api.QuotaConfig
	fxMu         sync.Mutex
	fxRoutes     map[string]fxMockRate
	fxCalls      map[string]int
	lastFXResp   *api.FXRateResponse
	lastFXStatus int
	lastFXHeader http.Header

	// MCP & OAuth suite state
	mcpEnabled     bool
	publicURL      string
	mcpHistoryDays int
	mcpIconURL     string
	spaDistDir     string
	mcpState       *mcpScenarioState
}

func newScenarioContext(t *testing.T) *scenarioContext {
	return &scenarioContext{
		t:                t,
		usersByName:      make(map[string]sqlc.User),
		usersByID:        make(map[string]sqlc.User),
		groupsByName:     make(map[string]string),
		expensesByDesc:   make(map[string]string),
		expenseRecords:   make(map[string]recordedExpense),
		recurringByDesc:  make(map[string]string),
		commentsByBody:   make(map[string]string),
		draftsByAlias:    make(map[string]string),
		cpLabels:         make(map[string]map[string]string),
		balanceBeforeDue: make(map[string]int64),
		allowSeedOwed:    true,
	}
}

func (sc *scenarioContext) startServer(env string, devAuth bool, oauth auth.OAuthConfig) error {
	return sc.startServerWithPush(env, devAuth, oauth, nil, "")
}

func (sc *scenarioContext) startServerWithPush(env string, devAuth bool, oauth auth.OAuthConfig, pushSender push.Sender, vapidPublicKey string) error {
	sc.cleanup()
	ctx := context.Background()

	sqlDB, err := testdb.OpenDB(ctx)
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	sc.sqlDB = sqlDB
	sc.queries = sqlc.New(sqlDB)

	dir := sc.t.TempDir()
	sc.tempDir = dir
	store, err := storage.NewLocalStorage(dir)
	if err != nil {
		return fmt.Errorf("open storage: %w", err)
	}
	sc.store = store

	sessions, err := auth.NewSessionManager([]byte("bdd-test-secret-key-32-bytes-ok!"), env == "production")
	if err != nil {
		return fmt.Errorf("new session manager: %w", err)
	}
	sc.sessions = sessions
	sc.env = env

	var pushSvc *push.Service
	if pushSender != nil && vapidPublicKey != "" {
		pushSvc = push.NewService(push.NewSQLCStore(sc.queries), pushSender, vapidPublicKey)
	}
	sc.pushSvc = pushSvc

	var stmtPDF statement.PDFExtractor
	if sc.statementPDFSpy != nil {
		stmtPDF = sc.statementPDFSpy
	}

	router, _ := api.NewRouter(api.Deps{
		DB:                  sqlDB,
		Queries:             sc.queries,
		Sessions:            sessions,
		OAuth:               oauth,
		AllowedEmails:       sc.allowedEmails,
		AdminEmails:         sc.adminEmails,
		Storage:             store,
		Receipts:            sc.receiptExtractor,
		StatementPDF:        stmtPDF,
		Push:                pushSvc,
		FXService:           sc.fxService,
		Quota:               sc.fxQuota,
		ReconciliationGuard: sc.reconciliationGuard,
		Env:                 env,
		DevAuth:             devAuth,
		MCPEnabled:          sc.mcpEnabled,
		PublicURL:           sc.publicURL,
		MCPHistoryDays:      sc.mcpHistoryDays,
		MCPIconURL:          sc.mcpIconURL,
	})
	if sc.spaDistDir != "" {
		api.MountSPA(router, sc.spaDistDir)
	}
	sc.server = httptest.NewServer(router)
	sc.client = &http.Client{
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return nil
}

func (sc *scenarioContext) cleanup() {
	if sc.server != nil {
		sc.server.Close()
		sc.server = nil
	}
	if sc.fxProvider != nil {
		sc.fxProvider.Close()
		sc.fxProvider = nil
	}
	sc.fxService = nil
	if sc.store != nil {
		_ = sc.store.Close()
		sc.store = nil
	}
	if sc.sqlDB != nil {
		_ = sc.sqlDB.Close()
		sc.sqlDB = nil
	}
}

func (sc *scenarioContext) ensureUser(id, name, email, venmo string) (sqlc.User, error) {
	if u, ok := sc.usersByName[name]; ok {
		return u, nil
	}
	ctx := context.Background()
	if id == "" {
		id = "user-" + strings.ToLower(strings.ReplaceAll(name, " ", "-"))
	}
	if email == "" {
		email = strings.ToLower(strings.ReplaceAll(name, " ", ".")) + "@example.com"
	}
	if venmo == "" {
		venmo = "@" + strings.ToLower(strings.ReplaceAll(name, " ", "-")) + "-demo"
	}
	cleanVenmo := strings.TrimPrefix(strings.TrimSpace(venmo), "@")

	u, err := sc.queries.GetUserByEmail(ctx, email)
	if err == sql.ErrNoRows {
		u, err = sc.queries.CreateUser(ctx, sqlc.CreateUserParams{
			ID:          id,
			Email:       email,
			Name:        name,
			VenmoHandle: cleanVenmo,
			CreatedAt:   db.NowRFC3339(),
		})
	}
	if err != nil {
		return sqlc.User{}, err
	}
	sc.usersByName[name] = u
	sc.usersByID[u.ID] = u
	return u, nil
}

func (sc *scenarioContext) userByName(name string) (sqlc.User, error) {
	u, ok := sc.usersByName[strings.TrimSpace(name)]
	if !ok {
		return sqlc.User{}, fmt.Errorf("unknown user %q", name)
	}
	return u, nil
}

func (sc *scenarioContext) cookieFor(userID string) (*http.Cookie, error) {
	token, err := sc.sessions.Sign(userID)
	if err != nil {
		return nil, err
	}
	return sc.sessions.BuildCookie(token), nil
}

func (sc *scenarioContext) do(method, path string, body any, asUserID string, extraCookies ...*http.Cookie) (int, []byte, *http.Response, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, sc.server.URL+path, reader)
	if err != nil {
		return 0, nil, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if asUserID != "" {
		c, err := sc.cookieFor(asUserID)
		if err != nil {
			return 0, nil, nil, err
		}
		req.AddCookie(c)
	}
	for _, c := range extraCookies {
		req.AddCookie(c)
	}
	resp, err := sc.client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, nil, err
	}
	sc.lastStatus = resp.StatusCode
	sc.lastBody = data
	sc.lastResp = resp
	return resp.StatusCode, data, resp, nil
}

func (sc *scenarioContext) doJSON(method, path string, body any, asUserID string, out any) (int, []byte, error) {
	code, data, _, err := sc.do(method, path, body, asUserID)
	if err != nil {
		return code, data, err
	}
	if out != nil && code >= 200 && code < 300 {
		if err := json.Unmarshal(data, out); err != nil {
			return code, data, fmt.Errorf("decode %s %s response: %w (body=%s)", method, path, err, string(data))
		}
	}
	return code, data, nil
}

func (sc *scenarioContext) createGroupAPI(name string, memberIDs []string, simplifyDebts bool) (string, error) {
	if len(memberIDs) == 0 {
		return "", fmt.Errorf("group %q requires at least one member", name)
	}
	ownerID := memberIDs[0]
	var others []string
	if len(memberIDs) > 1 {
		others = memberIDs[1:]
	}
	var created api.GroupDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, "/api/groups", map[string]any{
		"name":           name,
		"member_ids":     others,
		"simplify_debts": simplifyDebts,
	}, ownerID, &created)
	if err != nil {
		return "", err
	}
	if code != http.StatusCreated {
		return "", fmt.Errorf("create group %q failed (%d): %s", name, code, string(body))
	}
	sc.groupsByName[name] = created.ID
	sc.activeGroup = created.ID
	if sc.activeUserID == "" {
		sc.activeUserID = ownerID
	}
	return created.ID, nil
}

func (sc *scenarioContext) getLedger(groupID, userID string, includeSettled bool, q, tag string) (*api.LedgerResponse, error) {
	path := fmt.Sprintf("/api/groups/%s/ledger?include_settled=%t", groupID, includeSettled)
	if q != "" {
		path += "&q=" + strings.ReplaceAll(q, " ", "%20")
	}
	if tag != "" {
		path += "&tag=" + strings.ReplaceAll(tag, " ", "%20")
	}
	var res api.LedgerResponse
	code, body, err := sc.doJSON(http.MethodGet, path, nil, userID, &res)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("GET ledger failed (%d): %s", code, string(body))
	}
	return &res, nil
}

func (sc *scenarioContext) getExpense(groupID, expenseID, userID string) (*api.ExpenseDetailDTO, error) {
	var res api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", groupID, expenseID), nil, userID, &res)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("GET expense failed (%d): %s", code, string(body))
	}
	return &res, nil
}

func (sc *scenarioContext) recordSettlementAPI(fromID, toID string, amountMinor int64, method, date, label string) error {
	var res struct {
		Settlement     api.SettlementDTO       `json:"settlement"`
		NewCheckpoints []api.UserCheckpointDTO `json:"new_checkpoints"`
	}
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", sc.activeGroup), map[string]any{
		"from_user_id": fromID,
		"to_user_id":   toID,
		"amount_minor": amountMinor,
		"method":       method,
		"settled_date": date,
	}, fromID, &res)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create settlement failed (%d): %s", code, string(body))
	}
	sc.allowSeedOwed = false
	sc.lastSettlementMethod = res.Settlement.Method
	if label != "" {
		if sc.cpLabels[label] == nil {
			sc.cpLabels[label] = make(map[string]string)
		}
		for _, cp := range res.NewCheckpoints {
			sc.cpLabels[label][cp.UserID] = cp.ID
		}
	}
	return nil
}

func parseDollarMinor(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	neg := false
	switch {
	case strings.HasPrefix(s, "-"):
		neg = true
		s = strings.TrimPrefix(s, "-")
	case strings.HasPrefix(s, "+"):
		s = strings.TrimPrefix(s, "+")
	}
	s = strings.TrimPrefix(strings.TrimSpace(s), "$")
	s = strings.ReplaceAll(s, ",", "")
	if strings.HasPrefix(s, "-") {
		neg = true
		s = strings.TrimPrefix(s, "-")
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid dollar amount %q: %w", raw, err)
	}
	cents := int64(math.Round(f * 100))
	if neg {
		cents = -cents
	}
	return cents, nil
}

func parseSplitPairs(raw string) (map[string]string, error) {
	out := make(map[string]string)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			return nil, fmt.Errorf("invalid pair %q", part)
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out, nil
}

func parseCSVNames(raw string) []string {
	cleaned := strings.ReplaceAll(raw, " and ", ",")
	parts := strings.Split(cleaned, ",")
	var out []string
	for _, p := range parts {
		s := strings.Trim(strings.TrimSpace(p), `"`)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}
