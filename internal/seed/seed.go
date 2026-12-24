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

// RunIfDevEmpty seeds rich demo users, groups, multi-month expenses,
// settlements, adjustments, refunds, recurring rules, a private statement
// import draft, comments, reactions, and a soft-deleted expense strictly when
// DevAuthEnabled is true, SeedDemoEnv is not disabled ("false", "0", "no",
// "off", etc.), and the users table is empty.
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
	createdGroupIDs := make([]string, 0, 3)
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
	cookie, err := c.cookieFor(userID)
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename))
	hdr.Set("Content-Type", "text/csv; charset=utf-8")
	part, err := mw.CreatePart(hdr)
	if err != nil {
		return fmt.Errorf("create multipart part: %w", err)
	}
	if _, err := part.Write([]byte(csvContent)); err != nil {
		return fmt.Errorf("write multipart csv: %w", err)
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
	if err := c.do(ctx, alex.ID, http.MethodPatch, base, map[string]any{
		"categories": hhCats,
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
		"tags":            []string{"housing", "rent"},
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
		"tags":            []string{"groceries"},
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
		"tags":            []string{"utilities"},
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
		"tags":            []string{"dining"},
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
		"tags":            []string{"groceries"},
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
		"tags":            []string{"health"},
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
		"tags":            []string{"pets"},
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
		"tags":            []string{"entertainment"},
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
		"tags":            []string{"utilities"},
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
		"description":     "Trader Joe's Groceries",
		"icon":            "🛒",
		"category":        "Groceries",
		"expense_date":    "2026-12-05",
		"amount_minor":    12000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{"groceries"},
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
		"tags":            []string{"utilities"},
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
		"tags":            []string{"dining", "date-night"},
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
		"tags":            []string{"transport"},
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
		"tags":            []string{"dining"},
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
		"tags":            []string{"dining"},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed coffee & pastries: %w", err)
	}

	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"description":     "Target Household",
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
		"tags": []string{"household"},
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
		"description":     "Amazon Order",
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

	// Non-itemized receipt with stored line items summing to $90.00 + $8.00 tax - $10.00 coupon = $88.00 paid.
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
				"amount_minor":      2400,
				"quantity":          1,
				"assigned_user_ids": []string{alex.ID, sam.ID},
			},
			{
				"name":              "Olive Oil (2L)",
				"amount_minor":      2600,
				"quantity":          1,
				"assigned_user_ids": []string{alex.ID, sam.ID},
			},
			{
				"name":              "Dishwasher Pods",
				"amount_minor":      2000,
				"quantity":          1,
				"assigned_user_ids": []string{alex.ID, sam.ID},
			},
			{
				"name":              "Cold Brew Multi-Pack",
				"amount_minor":      2000,
				"quantity":          1,
				"assigned_user_ids": []string{alex.ID, sam.ID},
			},
		},
		"tags": []string{"household", "groceries"},
		"metadata": map[string]string{
			"order_id": "COST-4410",
			"card":     "Visa *4242",
		},
		"comment": "$10.00 Costco instant coupon applied at checkout.",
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
		"tags": []string{"pets"},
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
		"description":     "Trader Joe's Weekly Run",
		"icon":            "🛒",
		"category":        "Groceries",
		"expense_date":    "2026-12-22",
		"amount_minor":    6420,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{"groceries"},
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
		"tags":    []string{"health"},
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
			"description":     "Sonic Fiber Internet",
			"icon":            "🌐",
			"category":        "Utilities",
			"tags":            []string{"utilities", "internet"},
			"amount_minor":    5000,
			"paid_by_user_id": alex.ID,
			"split_mode":      "default",
			"frequency":       "monthly",
			"day_of_month":    1,
			"next_run_date":   "2026-12-01",
		},
		{
			"description":     "Curbside Compost & Trash",
			"icon":            "♻️",
			"category":        "Utilities",
			"tags":            []string{"utilities", "household"},
			"amount_minor":    1800,
			"paid_by_user_id": sam.ID,
			"split_mode":      "default",
			"frequency":       "weekly",
			"next_run_date":   "2026-12-21",
		},
		{
			"description":     "Lawn & Garden Service",
			"icon":            "🌿",
			"category":        "Household",
			"tags":            []string{"household"},
			"amount_minor":    6500,
			"paid_by_user_id": alex.ID,
			"split_mode":      "default",
			"frequency":       "biweekly",
			"next_run_date":   "2027-01-07",
		},
		{
			"description":     "City Water & Sewer",
			"icon":            "💧",
			"category":        "Utilities",
			"tags":            []string{"utilities"},
			"amount_minor":    13500,
			"paid_by_user_id": sam.ID,
			"split_mode":      "default",
			"frequency":       "quarterly",
			"day_of_month":    1,
			"next_run_date":   "2027-02-01",
		},
		{
			"description":     "Amazon Prime Membership",
			"icon":            "📦",
			"category":        "Shopping",
			"tags":            []string{"shopping", "subscription"},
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
		"tags":            []string{"utilities"},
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
		if strings.Contains(row.Description, "Whole Foods") {
			if err := c.do(ctx, alex.ID, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+row.ID, map[string]any{
				"metadata": map[string]string{
					"card":     "Visa *4242",
					"store":    "Noe Valley",
					"order_id": "WFM-3109",
				},
			}, http.StatusOK, nil); err != nil {
				return grp.ID, fmt.Errorf("seed import draft row metadata: %w", err)
			}
			break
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
		"tags":            []string{"travel"},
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
		"tags":            []string{"groceries"},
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
		"tags":            []string{"travel"},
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
		"tags": []string{"travel", "rentals"},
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
		"tags":            []string{"transport"},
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
	if err := c.do(ctx, alex.ID, http.MethodPatch, base, map[string]any{
		"categories": crCats,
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
		"tags":            []string{"travel", "lodging"},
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
		"tags":    []string{"excursions"},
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
		"tags": []string{"transport"},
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
		"tags":    []string{"dining"},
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
		"tags": []string{"groceries"},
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
		"tags":            []string{"excursions", "surf"},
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
