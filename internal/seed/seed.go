package seed

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

// Options configures optional local development demo seeding.
type Options struct {
	DB             *sql.DB
	Queries        *sqlc.Queries
	Sessions       *auth.SessionManager
	Router         http.Handler
	DevAuthEnabled bool
	SeedDemoEnv    string
}

func isSeedDemoDisabled(raw string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return false
	}
	if trimmed == "no" || trimmed == "off" {
		return true
	}
	enabled, err := strconv.ParseBool(trimmed)
	if err != nil {
		return false
	}
	return !enabled
}

// RunIfDevEmpty seeds rich demo users, groups (Household, Tahoe Trip, Costa Rica
// Trip, and Japan Trip), multi-month expenses, multi-currency FX entries and
// reconciled JPY settlements, adjustments, refunds, recurring rules, private
// statement and Splitwise import drafts plus a completed Splitwise import batch,
// comments, reactions, and a soft-deleted expense strictly when DevAuthEnabled
// is true, SeedDemoEnv is not disabled ("false", "0", "no", "off", etc.), and
// the users table is empty.
//
// All ledger mutations execute directly against opts.Router.ServeHTTP using
// signed session cookies (without importing net/http/httptest, keeping
// production flag.CommandLine clean).
func RunIfDevEmpty(ctx context.Context, opts Options) (seeded bool, retErr error) {
	if !opts.DevAuthEnabled {
		return false, nil
	}
	if isSeedDemoDisabled(opts.SeedDemoEnv) {
		return false, nil
	}
	if opts.DB == nil || opts.Queries == nil || opts.Sessions == nil || opts.Router == nil {
		return false, fmt.Errorf("seed: DB, Queries, Sessions, and Router are required")
	}

	var userCount int
	if err := opts.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&userCount); err != nil {
		return false, fmt.Errorf("seed: count users: %w", err)
	}
	if userCount > 0 {
		return false, nil
	}

	createdUserIDs := make([]string, 0, 4)
	createdGroupIDs := make([]string, 0, 4)
	succeeded := false
	defer func() {
		if !succeeded {
			if cleanupErr := cleanupPartialSeed(context.Background(), opts.DB, createdUserIDs, createdGroupIDs); cleanupErr != nil {
				log.Printf("seed: cleanup partial seed failed: %v", cleanupErr)
				retErr = errors.Join(retErr, fmt.Errorf("cleanup partial seed: %w", cleanupErr))
			}
		}
	}()

	alex, err := opts.Queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID:          db.NewID(),
		Email:       "alex@example.com",
		Name:        "Alex",
		AvatarUrl:   "",
		AvatarEmoji: "🦊",
		AvatarColor: "#0f766e",
		VenmoHandle: "alex-demo",
		GoogleSub:   sql.NullString{},
		CreatedAt:   db.NowRFC3339(),
	})
	if err != nil {
		return false, fmt.Errorf("seed: create Alex: %w", err)
	}
	createdUserIDs = append(createdUserIDs, alex.ID)

	sam, err := opts.Queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID:          db.NewID(),
		Email:       "sam@example.com",
		Name:        "Sam",
		AvatarUrl:   "",
		AvatarEmoji: "🦦",
		AvatarColor: "#4338ca",
		VenmoHandle: "sam-demo",
		GoogleSub:   sql.NullString{},
		CreatedAt:   db.NowRFC3339(),
	})
	if err != nil {
		return false, fmt.Errorf("seed: create Sam: %w", err)
	}
	createdUserIDs = append(createdUserIDs, sam.ID)

	jordan, err := opts.Queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID:          db.NewID(),
		Email:       "jordan@example.com",
		Name:        "Jordan",
		AvatarUrl:   "",
		AvatarEmoji: "🐻",
		AvatarColor: "#b45309",
		VenmoHandle: "jordan-demo",
		GoogleSub:   sql.NullString{},
		CreatedAt:   db.NowRFC3339(),
	})
	if err != nil {
		return false, fmt.Errorf("seed: create Jordan: %w", err)
	}
	createdUserIDs = append(createdUserIDs, jordan.ID)

	taylor, err := opts.Queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID:          db.NewID(),
		Email:       "taylor@example.com",
		Name:        "Taylor",
		AvatarUrl:   "",
		AvatarEmoji: "🌻",
		AvatarColor: "#be123c",
		VenmoHandle: "taylor-demo",
		GoogleSub:   sql.NullString{},
		CreatedAt:   db.NowRFC3339(),
	})
	if err != nil {
		return false, fmt.Errorf("seed: create Taylor: %w", err)
	}
	createdUserIDs = append(createdUserIDs, taylor.ID)

	c := &apiClient{
		router:   opts.Router,
		sessions: opts.Sessions,
		cookies:  make(map[string]string),
	}

	hhID, err := seedHousehold(ctx, c, alex, sam)
	if hhID != "" {
		createdGroupIDs = append(createdGroupIDs, hhID)
	}
	if err != nil {
		return false, err
	}

	tahoeID, err := seedTahoeTrip(ctx, c, alex, sam, jordan)
	if tahoeID != "" {
		createdGroupIDs = append(createdGroupIDs, tahoeID)
	}
	if err != nil {
		return false, err
	}

	costaRicaID, err := seedCostaRicaTrip(ctx, c, alex, sam, jordan, taylor)
	if costaRicaID != "" {
		createdGroupIDs = append(createdGroupIDs, costaRicaID)
	}
	if err != nil {
		return false, err
	}

	japanID, err := seedJapanTrip(ctx, opts.Queries, c, alex, sam, jordan)
	if japanID != "" {
		createdGroupIDs = append(createdGroupIDs, japanID)
	}
	if err != nil {
		return false, err
	}

	succeeded = true
	return true, nil
}

// cleanupPartialSeed removes rows created during a failed seed run in reverse
// foreign-key order inside a transaction so ON DELETE RESTRICT constraints do
// not block cleanup and the next dev startup can retry cleanly against an empty
// users table.
func cleanupPartialSeed(ctx context.Context, sqlDB *sql.DB, userIDs, groupIDs []string) error {
	if len(userIDs) == 0 && len(groupIDs) == 0 {
		return nil
	}
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin cleanup tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, gid := range groupIDs {
		groupDeletes := []struct {
			name  string
			query string
			args  []any
		}{
			{"activity_logs", "DELETE FROM activity_logs WHERE group_id = ?", []any{gid}},
			{"reactions", "DELETE FROM reactions WHERE group_id = ?", []any{gid}},
			{"expense_comments", "DELETE FROM expense_comments WHERE expense_id IN (SELECT id FROM expenses WHERE group_id = ?)", []any{gid}},
			{"refund_user_snapshots", "DELETE FROM refund_user_snapshots WHERE expense_id IN (SELECT id FROM expenses WHERE group_id = ?) OR user_checkpoint_id IN (SELECT id FROM user_checkpoints WHERE group_id = ?)", []any{gid, gid}},
			{"import_draft_rows", "DELETE FROM import_draft_rows WHERE draft_id IN (SELECT id FROM import_drafts WHERE target_group_id = ?)", []any{gid}},
			{"refunds", "DELETE FROM refunds WHERE group_id = ?", []any{gid}},
			{"adjustments", "DELETE FROM adjustments WHERE group_id = ?", []any{gid}},
			{"expense_user_snapshots", "DELETE FROM expense_user_snapshots WHERE expense_id IN (SELECT id FROM expenses WHERE group_id = ?) OR user_checkpoint_id IN (SELECT id FROM user_checkpoints WHERE group_id = ?)", []any{gid, gid}},
			{"settlement_user_checkpoints", "DELETE FROM settlement_user_checkpoints WHERE settlement_id IN (SELECT id FROM settlements WHERE group_id = ?) OR user_checkpoint_id IN (SELECT id FROM user_checkpoints WHERE group_id = ?)", []any{gid, gid}},
			{"user_checkpoints", "DELETE FROM user_checkpoints WHERE group_id = ?", []any{gid}},
			{"settlements", "DELETE FROM settlements WHERE group_id = ?", []any{gid}},
			{"expense_items", "DELETE FROM expense_items WHERE expense_id IN (SELECT id FROM expenses WHERE group_id = ?)", []any{gid}},
			{"expense_splits", "DELETE FROM expense_splits WHERE expense_id IN (SELECT id FROM expenses WHERE group_id = ?)", []any{gid}},
			{"expenses", "DELETE FROM expenses WHERE group_id = ?", []any{gid}},
			{"import_drafts", "DELETE FROM import_drafts WHERE target_group_id = ?", []any{gid}},
			{"recurring_rules", "DELETE FROM recurring_rules WHERE group_id = ?", []any{gid}},
			{"group_invites", "DELETE FROM group_invites WHERE group_id = ?", []any{gid}},
			{"group_members", "DELETE FROM group_members WHERE group_id = ?", []any{gid}},
			{"attachments", "DELETE FROM attachments WHERE group_id = ?", []any{gid}},
			{"groups", "DELETE FROM groups WHERE id = ?", []any{gid}},
		}
		for _, step := range groupDeletes {
			if _, err := tx.ExecContext(ctx, step.query, step.args...); err != nil {
				return fmt.Errorf("delete %s for group %s: %w", step.name, gid, err)
			}
		}
	}

	for _, uid := range userIDs {
		userDeletes := []struct {
			name  string
			query string
			args  []any
		}{
			{"push_subscriptions", "DELETE FROM push_subscriptions WHERE user_id = ?", []any{uid}},
			{"import_drafts_by_owner", "DELETE FROM import_drafts WHERE owner_user_id = ?", []any{uid}},
			{"users", "DELETE FROM users WHERE id = ?", []any{uid}},
		}
		for _, step := range userDeletes {
			if _, err := tx.ExecContext(ctx, step.query, step.args...); err != nil {
				return fmt.Errorf("delete %s for user %s: %w", step.name, uid, err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit cleanup tx: %w", err)
	}
	return nil
}

type responseRecorder struct {
	header http.Header
	buf    bytes.Buffer
	code   int
}

func newResponseRecorder() *responseRecorder {
	return &responseRecorder{
		header: make(http.Header),
		code:   http.StatusOK,
	}
}

func (r *responseRecorder) Header() http.Header {
	return r.header
}

func (r *responseRecorder) WriteHeader(statusCode int) {
	r.code = statusCode
}

func (r *responseRecorder) Write(p []byte) (int, error) {
	return r.buf.Write(p)
}

type apiClient struct {
	router   http.Handler
	sessions *auth.SessionManager
	cookies  map[string]string
}

func (c *apiClient) cookieFor(userID string) (string, error) {
	if cached, ok := c.cookies[userID]; ok {
		return cached, nil
	}
	token, err := c.sessions.Sign(userID)
	if err != nil {
		return "", fmt.Errorf("sign session for %s: %w", userID, err)
	}
	val := c.sessions.BuildCookie(token).String()
	// Send only name=value in Cookie request header.
	nv, _, _ := strings.Cut(val, ";")
	c.cookies[userID] = nv
	return nv, nil
}

func (c *apiClient) do(ctx context.Context, userID, method, path string, body any, wantStatus int, out any) error {
	cookie, err := c.cookieFor(userID)
	if err != nil {
		return err
	}

	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal %s %s: %w", method, path, err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}

	req, err := http.NewRequestWithContext(ctx, method, "http://splitledger.local"+path, reader)
	if err != nil {
		return fmt.Errorf("build %s %s: %w", method, path, err)
	}
	req.Host = "splitledger.local"
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	rec := newResponseRecorder()
	c.router.ServeHTTP(rec, req)

	respBytes := rec.buf.Bytes()
	if rec.code != wantStatus {
		return fmt.Errorf("%s %s returned status %d (want %d): %s", method, path, rec.code, wantStatus, string(respBytes))
	}
	if out != nil && len(respBytes) > 0 {
		if err := json.Unmarshal(respBytes, out); err != nil {
			return fmt.Errorf("decode %s %s: %w", method, path, err)
		}
	}
	return nil
}

func (c *apiClient) doMultipartCSV(ctx context.Context, userID, path, filename, csvContent string, wantStatus int, out any) error {
	return c.doMultipartFile(ctx, userID, path, filename, "text/csv; charset=utf-8", csvContent, nil, wantStatus, out)
}

func (c *apiClient) doMultipartFile(ctx context.Context, userID, path, filename, contentType, content string, fields map[string]string, wantStatus int, out any) error {
	cookie, err := c.cookieFor(userID)
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename))
	hdr.Set("Content-Type", contentType)
	part, err := mw.CreatePart(hdr)
	if err != nil {
		return fmt.Errorf("create multipart part: %w", err)
	}
	if _, err := part.Write([]byte(content)); err != nil {
		return fmt.Errorf("write multipart file: %w", err)
	}
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			return fmt.Errorf("write multipart field %s: %w", k, err)
		}
	}
	if err := mw.Close(); err != nil {
		return fmt.Errorf("close multipart writer: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://splitledger.local"+path, &buf)
	if err != nil {
		return fmt.Errorf("build multipart POST %s: %w", path, err)
	}
	req.Host = "splitledger.local"
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", mw.FormDataContentType())

	rec := newResponseRecorder()
	c.router.ServeHTTP(rec, req)

	respBytes := rec.buf.Bytes()
	if rec.code != wantStatus {
		return fmt.Errorf("POST %s returned status %d (want %d): %s", path, rec.code, wantStatus, string(respBytes))
	}
	if out != nil && len(respBytes) > 0 {
		if err := json.Unmarshal(respBytes, out); err != nil {
			return fmt.Errorf("decode POST %s: %w", path, err)
		}
	}
	return nil
}

type idResp struct {
	ID string `json:"id"`
}

func seedHousehold(ctx context.Context, c *apiClient, alex, sam sqlc.User) (string, error) {
	var grp idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":               "Household",
		"icon":               "🏡",
		"default_split_mode": "equal",
		"simplify_debts":     true,
		"member_ids":         []string{sam.ID},
	}, http.StatusCreated, &grp); err != nil {
		return "", fmt.Errorf("seed Household group: %w", err)
	}
	base := "/api/groups/" + grp.ID

	// Add custom category "Pets" to Household.
	hhCats := append(ledger.DefaultCategories(), "Pets")
	hhIcons := ledger.StarterCategoryIcons()
	hhIcons["Pets"] = "🐾"
	if err := c.do(ctx, alex.ID, http.MethodPatch, base, map[string]any{
		"categories":     hhCats,
		"category_icons": hhIcons,
	}, http.StatusOK, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Household custom category Pets: %w", err)
	}

	// -------------------------------------------------------------------------
	// Cycle C1 (Oct 2026, settled 2026-10-31):
	// Alex: +120000 - 7400 - 4800 + 6800 + 900 (refund) = +115500 (+$1,155.00)
	// -------------------------------------------------------------------------
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Parkview Apartments",
		"description":     "October Rent & HOA",
		"icon":            "🏠",
		"category":        "Housing",
		"expense_date":    "2026-10-01",
		"amount_minor":    240000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{"rent"},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Oct rent: %w", err)
	}

	var octGroceries idResp
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Trader Joe's",
		"description":     "October Pantry Run",
		"icon":            "🛒",
		"category":        "Groceries",
		"expense_date":    "2026-10-10",
		"amount_minor":    14800,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, &octGroceries); err != nil {
		return grp.ID, fmt.Errorf("seed Oct groceries: %w", err)
	}

	var octPGE idResp
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "PG&E",
		"description":     "October Electric & Gas",
		"icon":            "⚡",
		"category":        "Utilities",
		"expense_date":    "2026-10-18",
		"amount_minor":    9600,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, &octPGE); err != nil {
		return grp.ID, fmt.Errorf("seed Oct utilities: %w", err)
	}

	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Nopa",
		"description":     "Friday Night Dinner",
		"icon":            "🍽️",
		"category":        "Dining",
		"expense_date":    "2026-10-24",
		"amount_minor":    13600,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Oct dinner: %w", err)
	}

	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses/"+octGroceries.ID+"/refunds", map[string]any{
		"description":         "Returned damaged olive oil bottle",
		"refund_date":         "2026-10-20",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"amount_minor":        1800,
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Oct partial refund: %w", err)
	}

	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 115500,
		"method":       "venmo",
		"note":         "October settle up",
		"settled_date": "2026-10-31",
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Household settlement C1: %w", err)
	}

	// -------------------------------------------------------------------------
	// Cycle C2 (Nov 2026, settled 2026-11-30):
	// Alex: -8200 + 2600 + 9000 - 7000 - 5600 = -9200 (-$92.00)
	// -------------------------------------------------------------------------
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Whole Foods",
		"description":     "November Produce & Basics",
		"icon":            "🛒",
		"category":        "Groceries",
		"expense_date":    "2026-11-04",
		"amount_minor":    16400,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Nov groceries: %w", err)
	}

	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "CVS Pharmacy",
		"description":     "Flu Shots & Vitamins",
		"icon":            "💊",
		"category":        "Health",
		"expense_date":    "2026-11-09",
		"amount_minor":    5200,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Nov pharmacy: %w", err)
	}

	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "SF SPCA Vet",
		"description":     "Annual Vet Checkup",
		"icon":            "🐾",
		"category":        "Pets",
		"expense_date":    "2026-11-14",
		"amount_minor":    18000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Nov vet visit: %w", err)
	}

	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "The Fillmore",
		"description":     "Concert Tickets",
		"icon":            "🎵",
		"category":        "Entertainment",
		"expense_date":    "2026-11-21",
		"amount_minor":    14000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Nov concert: %w", err)
	}

	var novPGE idResp
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "PG&E",
		"description":     "November Electric & Gas",
		"icon":            "⚡",
		"category":        "Utilities",
		"expense_date":    "2026-11-26",
		"amount_minor":    11200,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, &novPGE); err != nil {
		return grp.ID, fmt.Errorf("seed Nov utilities: %w", err)
	}

	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/settlements", map[string]any{
		"from_user_id": alex.ID,
		"to_user_id":   sam.ID,
		"amount_minor": 9200,
		"method":       "bank",
		"note":         "November settle up",
		"settled_date": "2026-11-30",
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Household settlement C2: %w", err)
	}

	// -------------------------------------------------------------------------
	// Cycle C3 (early Dec 2026, settled 2026-12-15):
	// Iconic E2E anchor items: Alex +$60 - $20 + $50 = +$90.00
	// -------------------------------------------------------------------------
	var tjGroceries idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Trader Joe's",
		"description":     "Groceries",
		"icon":            "🛒",
		"category":        "Groceries",
		"expense_date":    "2026-12-05",
		"amount_minor":    12000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, &tjGroceries); err != nil {
		return grp.ID, fmt.Errorf("seed TJ's groceries: %w", err)
	}

	var decPGE idResp
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "PG&E",
		"description":     "Electric Bill",
		"icon":            "⚡",
		"category":        "Utilities",
		"expense_date":    "2026-12-08",
		"amount_minor":    4000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, &decPGE); err != nil {
		return grp.ID, fmt.Errorf("seed electric bill: %w", err)
	}

	var sushi idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Rintaro",
		"description":     "Sushi Dinner",
		"icon":            "🍣",
		"category":        "Dining",
		"expense_date":    "2026-12-10",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{"date-night"},
		"comment":         "Omakase anniversary dinner",
	}, http.StatusCreated, &sushi); err != nil {
		return grp.ID, fmt.Errorf("seed sushi dinner: %w", err)
	}

	for _, uid := range []string{alex.ID, sam.ID} {
		if err := c.do(ctx, uid, http.MethodPost, base+"/reactions", map[string]any{
			"entity_type": "expense",
			"entity_id":   sushi.ID,
			"emoji":       "🍣",
		}, http.StatusOK, nil); err != nil {
			return grp.ID, fmt.Errorf("seed sushi reaction: %w", err)
		}
	}

	// Settlement C3 (2026-12-15): Sam pays Alex $90.00 via venmo -> stamps C3 for both.
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 9000,
		"method":       "venmo",
		"note":         "Mid-month settle up",
		"settled_date": "2026-12-15",
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Household settlement C3: %w", err)
	}

	// -------------------------------------------------------------------------
	// Open Cycle (above Dec 15 settlement line):
	// Alex: +800 (adj) + 1000 (park) - 1200 (coffee) + 3400 (target)
	//     + 6600 (amazon) + 3210 (TJ) - 900 (refund)
	//     + 4400 (Costco) - 5000 (Chewy) + 3500 (Walgreens) = +15810 (+$158.10)
	// -------------------------------------------------------------------------

	// Post-settlement edit on Sushi Dinner: $100.00 -> $116.00 (creates Adjustment +$8.00 / -$8.00).
	if err := c.do(ctx, alex.ID, http.MethodPatch, base+"/expenses/"+sushi.ID, map[string]any{
		"amount_minor": 11600,
	}, http.StatusOK, nil); err != nil {
		return grp.ID, fmt.Errorf("seed sushi post-settlement edit: %w", err)
	}
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses/"+sushi.ID+"/comments", map[string]any{
		"body": "Tip settled on card statement — added the extra $16.",
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed sushi tip comment: %w", err)
	}
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/reactions", map[string]any{
		"entity_type": "expense",
		"entity_id":   sushi.ID,
		"emoji":       "🔥",
	}, http.StatusOK, nil); err != nil {
		return grp.ID, fmt.Errorf("seed sushi fire reaction: %w", err)
	}

	// Backdated open expense (dated before 2026-12-15 settlement line).
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "SFMTA",
		"description":     "Parking Ticket",
		"icon":            "🅿️",
		"category":        "Transport",
		"expense_date":    "2026-12-11",
		"amount_minor":    2000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
		"comment":         "Forgot to enter this before we settled!",
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed parking ticket: %w", err)
	}

	// Soft-deleted expense (shows in Activity Log with Undo / Restore).
	var dupCoffee idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"description":     "Duplicate Coffee Charge",
		"icon":            "🗑️",
		"category":        "Dining",
		"expense_date":    "2026-12-17",
		"amount_minor":    1250,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, &dupCoffee); err != nil {
		return grp.ID, fmt.Errorf("seed duplicate coffee charge: %w", err)
	}
	if err := c.do(ctx, alex.ID, http.MethodDelete, base+"/expenses/"+dupCoffee.ID, nil, http.StatusOK, nil); err != nil {
		return grp.ID, fmt.Errorf("seed delete duplicate coffee charge: %w", err)
	}

	// Everyday open expenses.
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Blue Bottle",
		"description":     "Coffee & Pastries",
		"icon":            "☕",
		"category":        "Dining",
		"expense_date":    "2026-12-18",
		"amount_minor":    2400,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed coffee & pastries: %w", err)
	}

	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Target",
		"description":     "",
		"icon":            "🛋️",
		"category":        "Household",
		"expense_date":    "2026-12-19",
		"amount_minor":    8500,
		"paid_by_user_id": alex.ID,
		"split_mode":      "percent",
		"percents": map[string]float64{
			alex.ID: 60,
			sam.ID:  40,
		},
		"tags": []string{},
		"metadata": map[string]string{
			"store": "Target",
			"city":  "SF",
		},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Target household: %w", err)
	}

	var amazon struct {
		ID    string `json:"id"`
		Items []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"items"`
	}
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Amazon",
		"description":     "Order",
		"icon":            "📦",
		"category":        "Shopping",
		"expense_date":    "2026-12-20",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"tax_minor":       1000,
		"items": []map[string]any{
			{
				"name":              "Yoga Mat",
				"amount_minor":      4000,
				"quantity":          1,
				"assigned_user_ids": []string{sam.ID},
			},
			{
				"name":              "Soap Refill (2-pack)",
				"amount_minor":      4000,
				"quantity":          2,
				"assigned_user_ids": []string{alex.ID, sam.ID},
			},
			{
				"name":              "USB-C Braided Cable",
				"amount_minor":      2000,
				"quantity":          1,
				"assigned_user_ids": []string{alex.ID},
			},
		},
		"tags": []string{"household"},
	}, http.StatusCreated, &amazon); err != nil {
		return grp.ID, fmt.Errorf("seed Amazon order: %w", err)
	}
	var yogaMatID string
	for _, it := range amazon.Items {
		if it.Name == "Yoga Mat" {
			yogaMatID = it.ID
			break
		}
	}
	if yogaMatID == "" {
		return grp.ID, fmt.Errorf("seed Amazon order: missing Yoga Mat item ID")
	}
	for _, r := range []struct {
		uid   string
		emoji string
	}{
		{alex.ID, "📦"},
		{sam.ID, "📦"},
		{sam.ID, "👍"},
	} {
		if err := c.do(ctx, r.uid, http.MethodPost, base+"/reactions", map[string]any{
			"entity_type": "expense",
			"entity_id":   amazon.ID,
			"emoji":       r.emoji,
		}, http.StatusOK, nil); err != nil {
			return grp.ID, fmt.Errorf("seed Amazon reaction: %w", err)
		}
	}

	// Non-itemized receipt with stored line items summing to $80.00 + $8.00 tax = $88.00 paid.
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Costco",
		"description":     "Household & Pantry Stock-Up",
		"icon":            "🧾",
		"category":        "Household",
		"expense_date":    "2026-12-21",
		"amount_minor":    8800,
		"tax_minor":       800,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"items": []map[string]any{
			{
				"name":              "Paper Towels (12-pack)",
				"amount_minor":      2200,
				"quantity":          1,
				"assigned_user_ids": []string{alex.ID, sam.ID},
			},
			{
				"name":              "Olive Oil (2L)",
				"amount_minor":      2400,
				"quantity":          1,
				"assigned_user_ids": []string{alex.ID, sam.ID},
			},
			{
				"name":              "Dishwasher Pods",
				"amount_minor":      1800,
				"quantity":          1,
				"assigned_user_ids": []string{alex.ID, sam.ID},
			},
			{
				"name":              "Cold Brew Multi-Pack",
				"amount_minor":      1600,
				"quantity":          1,
				"assigned_user_ids": []string{alex.ID, sam.ID},
			},
		},
		"tags": []string{"groceries"},
		"metadata": map[string]string{
			"order_id": "COST-4410",
			"card":     "Visa *4242",
		},
		"comment": "$10.00 Costco instant coupon applied across item prices at checkout.",
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Costco stock-up: %w", err)
	}

	// Shares split expense (2:1 shares -> Alex owes $50.00, Sam owes $25.00).
	var chewy idResp
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Chewy",
		"description":     "Dog Food & Treats",
		"icon":            "🐾",
		"category":        "Pets",
		"expense_date":    "2026-12-21",
		"amount_minor":    7500,
		"paid_by_user_id": sam.ID,
		"split_mode":      "shares",
		"shares": map[string]float64{
			alex.ID: 2,
			sam.ID:  1,
		},
		"tags": []string{},
		"metadata": map[string]string{
			"order_id": "CHWY-8821",
		},
	}, http.StatusCreated, &chewy); err != nil {
		return grp.ID, fmt.Errorf("seed Chewy dog food: %w", err)
	}
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/reactions", map[string]any{
		"entity_type": "expense",
		"entity_id":   chewy.ID,
		"emoji":       "🐾",
	}, http.StatusOK, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Chewy reaction: %w", err)
	}

	var weeklyTJ idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Trader Joe's",
		"description":     "Weekly Run",
		"icon":            "🛒",
		"category":        "Groceries",
		"expense_date":    "2026-12-22",
		"amount_minor":    6420,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
		"comment":         "Grabbed extra oat milk & eggs for the week.",
	}, http.StatusCreated, &weeklyTJ); err != nil {
		return grp.ID, fmt.Errorf("seed weekly TJ's run: %w", err)
	}
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/reactions", map[string]any{
		"entity_type": "expense",
		"entity_id":   weeklyTJ.ID,
		"emoji":       "🛒",
	}, http.StatusOK, nil); err != nil {
		return grp.ID, fmt.Errorf("seed weekly TJ's reaction: %w", err)
	}

	// Exact split expense (Alex $23.40, Sam $35.00).
	var walgreens idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Walgreens",
		"description":     "Pharmacy & First Aid",
		"icon":            "💊",
		"category":        "Health",
		"expense_date":    "2026-12-23",
		"amount_minor":    5840,
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor": map[string]int64{
			alex.ID: 2340,
			sam.ID:  3500,
		},
		"tags":    []string{},
		"comment": "Grabbed allergy meds and bandages.",
	}, http.StatusCreated, &walgreens); err != nil {
		return grp.ID, fmt.Errorf("seed Walgreens pharmacy: %w", err)
	}
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/reactions", map[string]any{
		"entity_type": "expense",
		"entity_id":   walgreens.ID,
		"emoji":       "👍",
	}, http.StatusOK, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Walgreens reaction: %w", err)
	}

	// Linked confirmed refund on settled Trader Joe's Groceries ($18.00 proportional, received by Alex -> Alex -$9.00, Sam +$9.00).
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses/"+tjGroceries.ID+"/refunds", map[string]any{
		"description":         "Returned spoiled avocados & olive oil",
		"refund_date":         "2026-12-19",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
		"amount_minor":        1800,
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed TJ confirmed refund: %w", err)
	}

	// Linked pending items refund on Amazon Order (Yoga Mat qty 1 -> $0.00 until confirmed).
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses/"+amazon.ID+"/refunds", map[string]any{
		"description":         "Refund: Yoga Mat (Amazon Order)",
		"refund_date":         "2026-12-22",
		"mode":                "items",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"items": []map[string]any{
			{
				"expense_item_id": yogaMatID,
				"quantity":        1,
			},
		},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Amazon pending refund: %w", err)
	}

	// All 5 recurring cadences ($0.00 balance impact until confirmed).
	recurringRules := []map[string]any{
		{
			"payee":           "Sonic",
			"description":     "Fiber Internet",
			"icon":            "🌐",
			"category":        "Utilities",
			"tags":            []string{"internet"},
			"amount_minor":    5000,
			"paid_by_user_id": alex.ID,
			"split_mode":      "default",
			"frequency":       "monthly",
			"day_of_month":    1,
			"next_run_date":   "2026-12-01",
		},
		{
			"payee":           "",
			"description":     "Curbside Compost & Trash",
			"icon":            "♻️",
			"category":        "Utilities",
			"tags":            []string{"household"},
			"amount_minor":    1800,
			"paid_by_user_id": sam.ID,
			"split_mode":      "default",
			"frequency":       "weekly",
			"next_run_date":   "2026-12-21",
		},
		{
			"payee":           "",
			"description":     "Lawn & Garden Service",
			"icon":            "🌿",
			"category":        "Household",
			"tags":            []string{},
			"amount_minor":    6500,
			"paid_by_user_id": alex.ID,
			"split_mode":      "default",
			"frequency":       "biweekly",
			"next_run_date":   "2027-01-07",
		},
		{
			"payee":           "",
			"description":     "City Water & Sewer",
			"icon":            "💧",
			"category":        "Utilities",
			"tags":            []string{},
			"amount_minor":    13500,
			"paid_by_user_id": sam.ID,
			"split_mode":      "default",
			"frequency":       "quarterly",
			"day_of_month":    1,
			"next_run_date":   "2027-02-01",
		},
		{
			"payee":           "Amazon",
			"description":     "Prime Membership",
			"icon":            "📦",
			"category":        "Shopping",
			"tags":            []string{"subscription"},
			"amount_minor":    13900,
			"paid_by_user_id": alex.ID,
			"split_mode":      "default",
			"frequency":       "yearly",
			"day_of_month":    15,
			"next_run_date":   "2027-06-15",
		},
	}
	for _, rule := range recurringRules {
		if err := c.do(ctx, alex.ID, http.MethodPost, base+"/recurring", rule, http.StatusCreated, nil); err != nil {
			return grp.ID, fmt.Errorf("seed recurring rule %q: %w", rule["description"], err)
		}
	}

	// Non-due PG&E monthly rule linked to the 3 existing historical PG&E expenses
	// ($96.00 -> $112.00 -> $40.00) so demo mode shows real history & trend with zero balance impact.
	var pgeRule idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/recurring", map[string]any{
		"payee":           "PG&E",
		"description":     "Electric & Gas",
		"icon":            "⚡",
		"category":        "Utilities",
		"tags":            []string{},
		"amount_minor":    9600,
		"paid_by_user_id": sam.ID,
		"split_mode":      "default",
		"frequency":       "monthly",
		"day_of_month":    18,
		"next_run_date":   "2027-01-18",
	}, http.StatusCreated, &pgeRule); err != nil {
		return grp.ID, fmt.Errorf("seed PG&E recurring rule: %w", err)
	}
	for _, expID := range []string{octPGE.ID, novPGE.ID, decPGE.ID} {
		if err := c.do(ctx, alex.ID, http.MethodPost, base+"/recurring/"+pgeRule.ID+"/expenses", map[string]any{
			"expense_id": expID,
		}, http.StatusOK, nil); err != nil {
			return grp.ID, fmt.Errorf("link PG&E expense %s to recurring rule: %w", expID, err)
		}
	}

	// Active private statement import draft owned by Alex in Household.
	// Generic bank CSV sign convention: negative = expense, positive = refund.
	sampleCSV := strings.Join([]string{
		"Date,Description,Category,Amount",
		"2026-12-22,Trader Joe's Weekly Run,Groceries,-64.20",
		"2026-12-23,Target Refund,Household,15.40",
		"2026-12-21,Whole Foods Market,Groceries,-72.85",
		"2026-12-20,Philz Coffee,Dining,-16.50",
	}, "\n") + "\n"
	var draft struct {
		ID   string `json:"id"`
		Rows []struct {
			ID          string `json:"id"`
			Description string `json:"description"`
		} `json:"rows"`
	}
	if err := c.doMultipartCSV(ctx, alex.ID, base+"/imports/parse", "december-statement-demo.csv", sampleCSV, http.StatusCreated, &draft); err != nil {
		return grp.ID, fmt.Errorf("seed Household statement import draft: %w", err)
	}
	for _, row := range draft.Rows {
		var patch map[string]any
		switch {
		case strings.Contains(row.Description, "Trader Joe's"):
			patch = map[string]any{
				"payee":       "Trader Joe's",
				"description": "Weekly Run",
			}
		case strings.Contains(row.Description, "Target Refund"):
			patch = map[string]any{
				"payee":       "Target",
				"description": "Refund",
			}
		case strings.Contains(row.Description, "Whole Foods"):
			patch = map[string]any{
				"payee":       "Whole Foods",
				"description": "",
				"metadata": map[string]string{
					"card":     "Visa *4242",
					"store":    "Noe Valley",
					"order_id": "WFM-3109",
				},
			}
		case strings.Contains(row.Description, "Philz Coffee"):
			patch = map[string]any{
				"payee":       "Philz Coffee",
				"description": "",
			}
		}
		if patch == nil {
			continue
		}
		if err := c.do(ctx, alex.ID, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+row.ID, patch, http.StatusOK, nil); err != nil {
			return grp.ID, fmt.Errorf("seed import draft row %q: %w", row.Description, err)
		}
	}

	return grp.ID, nil
}

func seedTahoeTrip(ctx context.Context, c *apiClient, alex, sam, jordan sqlc.User) (string, error) {
	var grp idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":               "Tahoe Trip",
		"icon":               "🎿",
		"default_split_mode": "equal",
		"simplify_debts":     true,
		"member_ids":         []string{sam.ID, jordan.ID},
	}, http.StatusCreated, &grp); err != nil {
		return "", fmt.Errorf("seed Tahoe Trip group: %w", err)
	}
	base := "/api/groups/" + grp.ID

	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"description":     "Truckee Cabin",
		"icon":            "🏔️",
		"category":        "Travel",
		"expense_date":    "2026-12-12",
		"amount_minor":    30000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID, jordan.ID},
		"tags":            []string{},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Truckee cabin: %w", err)
	}

	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"description":     "Cabin Snacks",
		"icon":            "🧀",
		"category":        "Groceries",
		"expense_date":    "2026-12-13",
		"amount_minor":    6000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID, jordan.ID},
		"tags":            []string{},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed cabin snacks: %w", err)
	}

	// Sam pays Alex $60.00 -> stamps Sam's personal settlement line C1 while Alex & Jordan remain open.
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 6000,
		"method":       "venmo",
		"note":         "Settling cabin & snacks",
		"settled_date": "2026-12-15",
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Tahoe settlement for Sam: %w", err)
	}

	// Expenses below are strictly between Alex & Jordan so Sam remains cleanly settled at $0.00.
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"description":     "Lift Tickets",
		"icon":            "🎿",
		"category":        "Travel",
		"expense_date":    "2026-12-16",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, jordan.ID},
		"tags":            []string{},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed lift tickets: %w", err)
	}

	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Alpenglow Sports",
		"description":     "Ski Rentals",
		"icon":            "⛷️",
		"category":        "Travel",
		"expense_date":    "2026-12-17",
		"amount_minor":    18000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "shares",
		"shares": map[string]float64{
			alex.ID:   1,
			jordan.ID: 2,
		},
		"tags": []string{"rentals"},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed ski rentals: %w", err)
	}

	var gasChains idResp
	if err := c.do(ctx, jordan.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Chevron",
		"description":     "Gas & Snow Chains",
		"icon":            "⛽",
		"category":        "Transport",
		"expense_date":    "2026-12-18",
		"amount_minor":    9400,
		"paid_by_user_id": jordan.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, jordan.ID},
		"tags":            []string{},
		"metadata": map[string]string{
			"station": "Truckee",
			"vehicle": "Subaru",
		},
		"comment": "Picked up chains before Donner Pass.",
	}, http.StatusCreated, &gasChains); err != nil {
		return grp.ID, fmt.Errorf("seed gas & snow chains: %w", err)
	}
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/reactions", map[string]any{
		"entity_type": "expense",
		"entity_id":   gasChains.ID,
		"emoji":       "⛽",
	}, http.StatusOK, nil); err != nil {
		return grp.ID, fmt.Errorf("seed gas reaction: %w", err)
	}

	return grp.ID, nil
}

func seedCostaRicaTrip(ctx context.Context, c *apiClient, alex, sam, jordan, taylor sqlc.User) (string, error) {
	var grp idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":               "Costa Rica Trip",
		"icon":               "🌴",
		"default_split_mode": "equal",
		"simplify_debts":     true,
		"member_ids":         []string{sam.ID, jordan.ID, taylor.ID},
	}, http.StatusCreated, &grp); err != nil {
		return "", fmt.Errorf("seed Costa Rica Trip group: %w", err)
	}
	base := "/api/groups/" + grp.ID

	// Add custom category "Excursions".
	crCats := append(ledger.DefaultCategories(), "Excursions")
	crIcons := ledger.StarterCategoryIcons()
	crIcons["Excursions"] = "🌋"
	if err := c.do(ctx, alex.ID, http.MethodPatch, base, map[string]any{
		"categories":     crCats,
		"category_icons": crIcons,
	}, http.StatusOK, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Costa Rica custom category Excursions: %w", err)
	}

	// 1. Equal split paid by Alex: $800.00 -> each $200.00 (Alex +60000, Sam -20000, Jordan -20000, Taylor -20000)
	var villa idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Airbnb",
		"description":     "Tamarindo Villa (3 nights)",
		"icon":            "🏖️",
		"category":        "Travel",
		"expense_date":    "2026-12-04",
		"amount_minor":    80000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID, jordan.ID, taylor.ID},
		"tags":            []string{"lodging"},
		"metadata": map[string]string{
			"location": "Tamarindo",
			"nights":   "3",
		},
	}, http.StatusCreated, &villa); err != nil {
		return grp.ID, fmt.Errorf("seed Tamarindo villa: %w", err)
	}
	for _, uid := range []string{alex.ID, taylor.ID} {
		if err := c.do(ctx, uid, http.MethodPost, base+"/reactions", map[string]any{
			"entity_type": "expense",
			"entity_id":   villa.ID,
			"emoji":       "🌴",
		}, http.StatusOK, nil); err != nil {
			return grp.ID, fmt.Errorf("seed villa reaction: %w", err)
		}
	}

	// 2. Shares split paid by Sam: $320.00 (2:2:3:1 -> $80/$80/$120/$40)
	var zipline idResp
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Arenal Adventures",
		"description":     "Zipline & Hot Springs Tour",
		"icon":            "🌋",
		"category":        "Excursions",
		"expense_date":    "2026-12-05",
		"amount_minor":    32000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "shares",
		"shares": map[string]float64{
			alex.ID:   2,
			sam.ID:    2,
			jordan.ID: 3,
			taylor.ID: 1,
		},
		"tags":    []string{},
		"comment": "Jordan added the GoPro rental bundle!",
	}, http.StatusCreated, &zipline); err != nil {
		return grp.ID, fmt.Errorf("seed zipline tour: %w", err)
	}
	for _, uid := range []string{jordan.ID, sam.ID} {
		if err := c.do(ctx, uid, http.MethodPost, base+"/reactions", map[string]any{
			"entity_type": "expense",
			"entity_id":   zipline.ID,
			"emoji":       "🔥",
		}, http.StatusOK, nil); err != nil {
			return grp.ID, fmt.Errorf("seed zipline reaction: %w", err)
		}
	}

	// 3. Percent split paid by Jordan: $300.00 (30/20/30/20 -> $90/$60/$90/$60)
	var suv idResp
	if err := c.do(ctx, jordan.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Vamos Rent-A-Car",
		"description":     "4x4 SUV Rental & Insurance",
		"icon":            "🚙",
		"category":        "Transport",
		"expense_date":    "2026-12-06",
		"amount_minor":    30000,
		"paid_by_user_id": jordan.ID,
		"split_mode":      "percent",
		"percents": map[string]float64{
			alex.ID:   30,
			sam.ID:    20,
			jordan.ID: 30,
			taylor.ID: 20,
		},
		"tags": []string{},
		"metadata": map[string]string{
			"agency":  "Vamos",
			"vehicle": "Toyota Prado",
		},
	}, http.StatusCreated, &suv); err != nil {
		return grp.ID, fmt.Errorf("seed SUV rental: %w", err)
	}

	// 4. Itemized group dinner paid by Taylor: subtotal $160.00 + $16.00 tax + $24.00 tip = $200.00
	// Shares: Alex $63.75, Sam $51.25, Jordan $48.75, Taylor $36.25
	var dinner idResp
	if err := c.do(ctx, taylor.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Pang's Seafood",
		"description":     "Farewell Group Dinner",
		"icon":            "🐟",
		"category":        "Dining",
		"expense_date":    "2026-12-07",
		"paid_by_user_id": taylor.ID,
		"split_mode":      "itemized",
		"tax_minor":       1600,
		"tip_minor":       2400,
		"items": []map[string]any{
			{
				"name":              "Ceviche Platter",
				"amount_minor":      3600,
				"quantity":          1,
				"assigned_user_ids": []string{alex.ID, sam.ID, jordan.ID, taylor.ID},
			},
			{
				"name":              "Grilled Snapper",
				"amount_minor":      6400,
				"quantity":          2,
				"assigned_user_ids": []string{alex.ID, sam.ID},
			},
			{
				"name":              "Casado & Plantains",
				"amount_minor":      4000,
				"quantity":          2,
				"assigned_user_ids": []string{jordan.ID, taylor.ID},
			},
			{
				"name":              "Imperial Beer Bucket",
				"amount_minor":      2000,
				"quantity":          1,
				"assigned_user_ids": []string{alex.ID, jordan.ID},
			},
		},
		"tags":    []string{},
		"comment": "Best snapper of the trip!",
	}, http.StatusCreated, &dinner); err != nil {
		return grp.ID, fmt.Errorf("seed farewell dinner: %w", err)
	}
	for _, r := range []struct {
		uid   string
		emoji string
	}{
		{alex.ID, "🐟"},
		{taylor.ID, "❤️"},
	} {
		if err := c.do(ctx, r.uid, http.MethodPost, base+"/reactions", map[string]any{
			"entity_type": "expense",
			"entity_id":   dinner.ID,
			"emoji":       r.emoji,
		}, http.StatusOK, nil); err != nil {
			return grp.ID, fmt.Errorf("seed dinner reaction: %w", err)
		}
	}

	// 5. Exact split paid by Alex: $110.00 (Alex $25, Sam $30, Jordan $20, Taylor $35)
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Auto Mercado",
		"description":     "Beach Snacks & Sunscreen",
		"icon":            "🛒",
		"category":        "Groceries",
		"expense_date":    "2026-12-08",
		"amount_minor":    11000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor": map[string]int64{
			alex.ID:   2500,
			sam.ID:    3000,
			jordan.ID: 2000,
			taylor.ID: 3500,
		},
		"tags": []string{},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Auto Mercado snacks: %w", err)
	}

	// 6. Equal split paid by Taylor: $120.00 (each $30.00)
	if err := c.do(ctx, taylor.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Witch's Rock Surf",
		"description":     "Surfboard Rentals",
		"icon":            "🏄",
		"category":        "Excursions",
		"expense_date":    "2026-12-08",
		"amount_minor":    12000,
		"paid_by_user_id": taylor.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID, jordan.ID, taylor.ID},
		"tags":            []string{"surf"},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed surfboard rentals: %w", err)
	}

	// Confirmed linked refund on SUV rental ($60.00 proportional, received by Jordan -> Jordan -4200, Alex +1800, Sam +1200, Taylor +1200).
	if err := c.do(ctx, jordan.ID, http.MethodPost, base+"/expenses/"+suv.ID+"/refunds", map[string]any{
		"description":         "Refunded unused CDW deposit",
		"refund_date":         "2026-12-09",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": jordan.ID,
		"amount_minor":        6000,
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed SUV refund: %w", err)
	}

	// Partial settlement payment (no checkpoint yet): Taylor pays Alex $100.00 via venmo.
	if err := c.do(ctx, taylor.ID, http.MethodPost, base+"/settlements", map[string]any{
		"from_user_id": taylor.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 10000,
		"method":       "venmo",
		"note":         "Partial payment toward villa",
		"settled_date": "2026-12-10",
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Costa Rica partial settlement: %w", err)
	}

	return grp.ID, nil
}

func seedJapanTrip(ctx context.Context, queries *sqlc.Queries, c *apiClient, alex, sam, jordan sqlc.User) (string, error) {
	var grp idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":               "Japan Trip",
		"icon":               "🗾",
		"currency":           "USD",
		"default_split_mode": "equal",
		"simplify_debts":     true,
		"member_ids":         []string{sam.ID, jordan.ID},
	}, http.StatusCreated, &grp); err != nil {
		return "", fmt.Errorf("seed Japan Trip group: %w", err)
	}
	base := "/api/groups/" + grp.ID

	// Pre-populate historical JPY->USD rates in fx_rates so Splitwise JSON parsing
	// executes 100% offline and deterministically with source="frankfurter_v2".
	fetchedAt := db.NowRFC3339()
	for _, r := range []struct {
		date string
		rate string
	}{
		{"2026-11-18", "0.0066"},
		{"2026-11-19", "0.0066"},
		{"2026-11-20", "0.0065"},
		{"2026-11-22", "0.0065"},
		{"2026-12-08", "0.0066"},
		{"2026-12-09", "0.0065"},
		{"2026-12-10", "0.0065"},
	} {
		if err := queries.UpsertFXRate(ctx, sqlc.UpsertFXRateParams{
			BaseCurrency:  "JPY",
			QuoteCurrency: "USD",
			RateDate:      r.date,
			EffectiveDate: r.date,
			RateText:      r.rate,
			Source:        "frankfurter_v2",
			FetchedAt:     fetchedAt,
		}); err != nil {
			return grp.ID, fmt.Errorf("seed fx_rates %s: %w", r.date, err)
		}
	}

	swMembers := map[string]any{
		"101": map[string]any{"action": "map", "user_id": alex.ID},
		"102": map[string]any{"action": "map", "user_id": sam.ID},
		"103": map[string]any{"action": "map", "user_id": jordan.ID},
	}
	swMappingsJSON, err := json.Marshal(swMembers)
	if err != nil {
		return grp.ID, fmt.Errorf("marshal Splitwise member mappings: %w", err)
	}

	// -------------------------------------------------------------------------
	// Completed Splitwise import batch (Tokyo leg, 4 JPY expenses):
	//   Alex:   +3960 + 26400 - 1300 - 650 = +28410 (+$284.10)
	//   Sam:    -1980 - 13200 + 2600 - 650 = -13230 (-$132.30)
	//   Jordan: -1980 - 13200 - 1300 + 1300 = -15180 (-$151.80)
	// -------------------------------------------------------------------------
	tokyoSWJSON := `{
		"user": { "id": 101, "first_name": "Alex", "email": "alex@example.com" },
		"groups": [
			{
				"id": 801,
				"name": "Japan Trip",
				"members": [
					{ "id": 101, "first_name": "Alex", "email": "alex@example.com" },
					{ "id": 102, "first_name": "Sam", "email": "sam@example.com" },
					{ "id": 103, "first_name": "Jordan", "email": "jordan@example.com" }
				]
			}
		],
		"expenses": [
			{
				"id": 8101,
				"group_id": 801,
				"description": "JR East Shinkansen to Tokyo",
				"payment": false,
				"cost": "9000",
				"currency_code": "JPY",
				"date": "2026-11-18T10:30:00Z",
				"category": { "id": 32, "name": "Train" },
				"users": [
					{ "user_id": 101, "paid_share": "9000", "owed_share": "3000" },
					{ "user_id": 102, "paid_share": "0", "owed_share": "3000" },
					{ "user_id": 103, "paid_share": "0", "owed_share": "3000" }
				]
			},
			{
				"id": 8102,
				"group_id": 801,
				"description": "Shinjuku Prince Hotel (3 Nights)",
				"payment": false,
				"cost": "60000",
				"currency_code": "JPY",
				"date": "2026-11-19T15:00:00Z",
				"category": { "id": 35, "name": "Hotel" },
				"users": [
					{ "user_id": 101, "paid_share": "60000", "owed_share": "20000" },
					{ "user_id": 102, "paid_share": "0", "owed_share": "20000" },
					{ "user_id": 103, "paid_share": "0", "owed_share": "20000" }
				]
			},
			{
				"id": 8103,
				"group_id": 801,
				"description": "Ichiran Ramen Dinner",
				"payment": false,
				"cost": "6000",
				"currency_code": "JPY",
				"date": "2026-11-20T19:45:00Z",
				"category": { "id": 13, "name": "Dining out" },
				"users": [
					{ "user_id": 101, "paid_share": "0", "owed_share": "2000" },
					{ "user_id": 102, "paid_share": "6000", "owed_share": "2000" },
					{ "user_id": 103, "paid_share": "0", "owed_share": "2000" }
				]
			},
			{
				"id": 8104,
				"group_id": 801,
				"description": "7-Eleven",
				"payment": false,
				"cost": "3000",
				"currency_code": "JPY",
				"date": "2026-11-22T08:15:00Z",
				"category": { "id": 12, "name": "Groceries" },
				"users": [
					{ "user_id": 101, "paid_share": "0", "owed_share": "1000" },
					{ "user_id": 102, "paid_share": "0", "owed_share": "1000" },
					{ "user_id": 103, "paid_share": "3000", "owed_share": "1000" }
				]
			}
		]
	}`

	var tokyoDraftResp struct {
		Draft struct {
			ID   string `json:"id"`
			Rows []struct {
				ID          string `json:"id"`
				Description string `json:"description"`
			} `json:"rows"`
		} `json:"draft"`
	}
	if err := c.doMultipartFile(ctx, alex.ID, base+"/imports/splitwise/parse", "splitwise-tokyo-leg.json", "application/json", tokyoSWJSON, map[string]string{
		"splitwise_group_id":   "801",
		"member_mappings_json": string(swMappingsJSON),
		"include_settlements":  "false",
	}, http.StatusCreated, &tokyoDraftResp); err != nil {
		return grp.ID, fmt.Errorf("seed Japan Splitwise Tokyo draft: %w", err)
	}

	for _, row := range tokyoDraftResp.Draft.Rows {
		var patch map[string]any
		switch {
		case strings.Contains(row.Description, "Shinkansen"):
			patch = map[string]any{"payee": "JR East", "description": "Shinkansen to Tokyo"}
		case strings.Contains(row.Description, "Hotel"):
			patch = map[string]any{"payee": "Shinjuku Prince Hotel", "description": "3 Nights Lodging"}
		case strings.Contains(row.Description, "Ichiran"):
			patch = map[string]any{"payee": "Ichiran", "description": "Ramen Dinner"}
		case strings.Contains(row.Description, "7-Eleven"):
			patch = map[string]any{"payee": "7-Eleven", "description": ""}
		}
		if patch != nil {
			if err := c.do(ctx, alex.ID, http.MethodPatch, "/api/import-drafts/"+tokyoDraftResp.Draft.ID+"/rows/"+row.ID, patch, http.StatusOK, nil); err != nil {
				return grp.ID, fmt.Errorf("patch Japan Tokyo draft row %q: %w", row.Description, err)
			}
		}
	}

	if err := c.do(ctx, alex.ID, http.MethodPost, "/api/import-drafts/"+tokyoDraftResp.Draft.ID+"/commit", map[string]any{}, http.StatusOK, nil); err != nil {
		return grp.ID, fmt.Errorf("commit Japan Splitwise Tokyo batch: %w", err)
	}

	// -------------------------------------------------------------------------
	// Reconciled JPY settlements closing Tokyo leg to $0.00 (stamps C1 for all 3):
	//   Sam pays Alex    ¥20,000 @ 0.006615 = $132.30 exact -> Sam C1
	//   Jordan pays Alex ¥23,000 @ 0.0066   = $151.80 exact -> Alex C1, Jordan C1
	// -------------------------------------------------------------------------
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 20000,
		"currency":     "JPY",
		"fx_rate":      "0.006615",
		"fx_rate_date": "2026-11-24",
		"method":       "cash",
		"note":         "Tokyo leg cash settle (reconciled JPY rate)",
		"settled_date": "2026-11-24",
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Japan JPY settlement Sam->Alex: %w", err)
	}
	if err := c.do(ctx, jordan.ID, http.MethodPost, base+"/settlements", map[string]any{
		"from_user_id": jordan.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 23000,
		"currency":     "JPY",
		"fx_rate":      "0.0066",
		"fx_rate_date": "2026-11-24",
		"method":       "cash",
		"note":         "Tokyo leg cash settle (reconciled JPY rate)",
		"settled_date": "2026-11-24",
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Japan JPY settlement Jordan->Alex: %w", err)
	}

	// -------------------------------------------------------------------------
	// Open Cycle (Kyoto/Osaka, above C1):
	//   Alex:   +1980 - 1188 - 536 + 938 - 800  = +394   (+$3.94)
	//   Sam:    -990  + 2376 - 536 - 469 + 1600 = +1981  (+$19.81)
	//   Jordan: -990  - 1188 + 1072 - 469 - 800 = -2375  (-$23.75)
	// -------------------------------------------------------------------------
	openExpenses := []struct {
		actor string
		body  map[string]any
		label string
	}{
		{
			actor: alex.ID,
			label: "JR Central Shinkansen",
			body: map[string]any{
				"payee":           "JR Central",
				"description":     "Shinkansen Kyoto → Osaka",
				"icon":            "🚄",
				"category":        "Transport",
				"expense_date":    "2026-12-01",
				"amount_minor":    4500,
				"currency":        "JPY",
				"fx_rate":         "0.0066",
				"fx_rate_date":    "2026-12-01",
				"paid_by_user_id": alex.ID,
				"split_mode":      "equal",
				"participants":    []string{alex.ID, sam.ID, jordan.ID},
				"tags":            []string{"rail"},
			},
		},
		{
			actor: sam.ID,
			label: "Ippudo Ramen",
			body: map[string]any{
				"payee":           "Ippudo",
				"description":     "Hakata Ramen",
				"icon":            "🍜",
				"category":        "Dining",
				"expense_date":    "2026-12-02",
				"amount_minor":    5400,
				"currency":        "JPY",
				"fx_rate":         "0.0066",
				"fx_rate_date":    "2026-12-02",
				"paid_by_user_id": sam.ID,
				"split_mode":      "equal",
				"participants":    []string{alex.ID, sam.ID, jordan.ID},
				"tags":            []string{},
			},
		},
		{
			actor: jordan.ID,
			label: "FamilyMart",
			body: map[string]any{
				"payee":           "FamilyMart",
				"description":     "",
				"icon":            "🏪",
				"category":        "Groceries",
				"expense_date":    "2026-12-03",
				"amount_minor":    2400,
				"currency":        "JPY",
				"fx_rate":         "0.0067",
				"fx_rate_date":    "2026-12-03",
				"paid_by_user_id": jordan.ID,
				"split_mode":      "equal",
				"participants":    []string{alex.ID, sam.ID, jordan.ID},
				"tags":            []string{},
			},
		},
		{
			actor: alex.ID,
			label: "Kyoto Bus Day Pass",
			body: map[string]any{
				"payee":           "",
				"description":     "Kyoto Bus Day Pass",
				"icon":            "🚌",
				"category":        "Transport",
				"expense_date":    "2026-12-04",
				"amount_minor":    2100,
				"currency":        "JPY",
				"fx_rate":         "0.0067",
				"fx_rate_date":    "2026-12-04",
				"paid_by_user_id": alex.ID,
				"split_mode":      "equal",
				"participants":    []string{alex.ID, sam.ID, jordan.ID},
				"tags":            []string{},
			},
		},
		{
			actor: sam.ID,
			label: "Airalo eSIM",
			body: map[string]any{
				"payee":           "Airalo",
				"description":     "Japan eSIM Data Plan",
				"icon":            "📶",
				"category":        "Travel",
				"expense_date":    "2026-12-05",
				"amount_minor":    2400,
				"currency":        "USD",
				"paid_by_user_id": sam.ID,
				"split_mode":      "equal",
				"participants":    []string{alex.ID, sam.ID, jordan.ID},
				"tags":            []string{"esim"},
			},
		},
	}
	for _, item := range openExpenses {
		if err := c.do(ctx, item.actor, http.MethodPost, base+"/expenses", item.body, http.StatusCreated, nil); err != nil {
			return grp.ID, fmt.Errorf("seed Japan %s: %w", item.label, err)
		}
	}

	// -------------------------------------------------------------------------
	// Pending Splitwise import draft (left uncommitted for Alex to review):
	// Showcases JPY FX conversion and category mapping in the Import tab.
	// -------------------------------------------------------------------------
	pendingSWJSON := `{
		"user": { "id": 101, "first_name": "Alex", "email": "alex@example.com" },
		"groups": [
			{
				"id": 802,
				"name": "Japan Trip - Kyoto",
				"members": [
					{ "id": 101, "first_name": "Alex", "email": "alex@example.com" },
					{ "id": 102, "first_name": "Sam", "email": "sam@example.com" },
					{ "id": 103, "first_name": "Jordan", "email": "jordan@example.com" }
				]
			}
		],
		"expenses": [
			{
				"id": 8201,
				"group_id": 802,
				"description": "Kichi Kichi Omurice Dinner",
				"payment": false,
				"cost": "4800",
				"currency_code": "JPY",
				"date": "2026-12-08T19:00:00Z",
				"category": { "id": 13, "name": "Dining out" },
				"users": [
					{ "user_id": 101, "paid_share": "4800", "owed_share": "1600" },
					{ "user_id": 102, "paid_share": "0", "owed_share": "1600" },
					{ "user_id": 103, "paid_share": "0", "owed_share": "1600" }
				]
			},
			{
				"id": 8202,
				"group_id": 802,
				"description": "Don Quijote Souvenirs & Snacks",
				"payment": false,
				"cost": "6000",
				"currency_code": "JPY",
				"date": "2026-12-09T16:30:00Z",
				"category": { "id": 24, "name": "Shopping" },
				"users": [
					{ "user_id": 101, "paid_share": "0", "owed_share": "2000" },
					{ "user_id": 102, "paid_share": "0", "owed_share": "2000" },
					{ "user_id": 103, "paid_share": "6000", "owed_share": "2000" }
				]
			},
			{
				"id": 8203,
				"group_id": 802,
				"description": "JR West Haruka Airport Express",
				"payment": false,
				"cost": "8400",
				"currency_code": "JPY",
				"date": "2026-12-10T09:00:00Z",
				"category": { "id": 32, "name": "Train" },
				"users": [
					{ "user_id": 101, "paid_share": "0", "owed_share": "2800" },
					{ "user_id": 102, "paid_share": "8400", "owed_share": "2800" },
					{ "user_id": 103, "paid_share": "0", "owed_share": "2800" }
				]
			},
			{
				"id": 8204,
				"group_id": 802,
				"description": "Lawson",
				"payment": false,
				"cost": "1500",
				"currency_code": "JPY",
				"date": "2026-12-10T11:20:00Z",
				"category": { "id": 12, "name": "Groceries" },
				"users": [
					{ "user_id": 101, "paid_share": "1500", "owed_share": "500" },
					{ "user_id": 102, "paid_share": "0", "owed_share": "500" },
					{ "user_id": 103, "paid_share": "0", "owed_share": "500" }
				]
			}
		]
	}`

	var pendingDraftResp struct {
		Draft struct {
			ID   string `json:"id"`
			Rows []struct {
				ID          string `json:"id"`
				Description string `json:"description"`
			} `json:"rows"`
		} `json:"draft"`
	}
	if err := c.doMultipartFile(ctx, alex.ID, base+"/imports/splitwise/parse", "splitwise-kyoto-pending.json", "application/json", pendingSWJSON, map[string]string{
		"splitwise_group_id":   "802",
		"member_mappings_json": string(swMappingsJSON),
		"include_settlements":  "false",
	}, http.StatusCreated, &pendingDraftResp); err != nil {
		return grp.ID, fmt.Errorf("seed Japan pending Splitwise draft: %w", err)
	}
	for _, row := range pendingDraftResp.Draft.Rows {
		var patch map[string]any
		switch {
		case strings.Contains(row.Description, "Kichi Kichi"):
			patch = map[string]any{"payee": "Kichi Kichi", "description": "Omurice Dinner"}
		case strings.Contains(row.Description, "Don Quijote"):
			patch = map[string]any{"payee": "Don Quijote", "description": "Souvenirs & Snacks"}
		case strings.Contains(row.Description, "Haruka"):
			patch = map[string]any{"payee": "JR West", "description": "Haruka Airport Express"}
		case strings.Contains(row.Description, "Lawson"):
			patch = map[string]any{"payee": "Lawson", "description": ""}
		}
		if patch != nil {
			if err := c.do(ctx, alex.ID, http.MethodPatch, "/api/import-drafts/"+pendingDraftResp.Draft.ID+"/rows/"+row.ID, patch, http.StatusOK, nil); err != nil {
				return grp.ID, fmt.Errorf("patch Japan pending draft row %q: %w", row.Description, err)
			}
		}
	}

	return grp.ID, nil
}
