package statement

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

// SplitwiseMemberInfo describes a Splitwise user referenced in a group or friend export.
type SplitwiseMemberInfo struct {
	SplitwiseUserID int64  `json:"splitwise_user_id"`
	Name            string `json:"name"`
	Email           string `json:"email,omitempty"`
}

// SplitwiseFriendSummary summarizes non-group expenses involving a specific friend.
type SplitwiseFriendSummary struct {
	SplitwiseUserID      int64  `json:"splitwise_user_id"`
	Name                 string `json:"name"`
	Email                string `json:"email,omitempty"`
	ExpenseCount         int    `json:"expense_count"`
	SettlementCount      int    `json:"settlement_count"`
	MinDate              string `json:"min_date,omitempty"`
	MaxDate              string `json:"max_date,omitempty"`
	LatestSettlementDate string `json:"latest_settlement_date,omitempty"`
}

// SplitwiseGroupSummary summarizes one Splitwise group (or synthetic group 0 for non-group expenses).
type SplitwiseGroupSummary struct {
	SplitwiseGroupID     int64                    `json:"splitwise_group_id"`
	Name                 string                   `json:"name"`
	ExpenseCount         int                      `json:"expense_count"`
	SettlementCount      int                      `json:"settlement_count"`
	SkippedDeletedCount  int                      `json:"skipped_deleted_count"`
	SkippedNonUSDCount   int                      `json:"skipped_non_usd_count"`
	CurrencyCounts       map[string]int           `json:"currency_counts,omitempty"`
	MinDate              string                   `json:"min_date,omitempty"`
	MaxDate              string                   `json:"max_date,omitempty"`
	LatestSettlementDate string                   `json:"latest_settlement_date,omitempty"`
	Members              []SplitwiseMemberInfo    `json:"members"`
	Friends              []SplitwiseFriendSummary `json:"friends,omitempty"`
}

// SplitwiseInspectResult is returned by InspectSplitwiseJSON strictly from in-memory bytes.
type SplitwiseInspectResult struct {
	CurrentUser *SplitwiseMemberInfo    `json:"current_user,omitempty"`
	Groups      []SplitwiseGroupSummary `json:"groups"`
}

// SplitwiseFXResolver returns the FX rate (1 base = rate quote) on dateISO.
type SplitwiseFXResolver func(baseCurrency, quoteCurrency, dateISO string) (rateText, effectiveDate, source string, err error)

// SplitwiseParseOptions controls how ParseSplitwiseJSON filters, maps, and carries forward balances.
type SplitwiseParseOptions struct {
	SplitwiseGroupID      int64
	FriendUserIDs         []int64
	DateFrom              string
	DateTo                string
	IncludeSettlements    bool
	IncludeOpeningBalance bool
	MemberMap             map[int64]string
	ExcludedUserIDs       map[int64]bool
	TargetCurrency        string
	FXResolver            SplitwiseFXResolver
}

// SplitwiseSkipStats reports exact skipped row counts for transparency.
type SplitwiseSkipStats struct {
	Deleted        int `json:"deleted"`
	NonUSD         int `json:"non_usd"`
	NonPositive    int `json:"non_positive"`
	ExcludedMember int `json:"excluded_member"`
	MultiPayer     int `json:"multi_payer"`
	BeforeDateFrom int `json:"before_date_from"`
	AfterDateTo    int `json:"after_date_to"`
	Settlements    int `json:"settlements"`
}

// SplitwiseParseResult extends ParseResult with balance carry-forward preview and skip statistics.
type SplitwiseParseResult struct {
	ParseResult
	// PreCutoffBalances holds pre-cutoff net balances. When IncludeOpeningBalance is false,
	// foreign-currency pre-cutoff balances remain raw spot-converted for preview only.
	PreCutoffBalances          map[string]int64   `json:"pre_cutoff_balances"`
	ExpectedPostImportBalances map[string]int64   `json:"expected_post_import_balances"`
	OpeningBalanceRowCount     int                `json:"opening_balance_row_count"`
	Skipped                    SplitwiseSkipStats `json:"skipped"`
}

type swExport struct {
	User     *swUser     `json:"user"`
	Groups   []swGroup   `json:"groups"`
	Friends  []swUser    `json:"friends"`
	Expenses []swExpense `json:"expenses"`
}

type swUser struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Email     string `json:"email"`
}

type swGroup struct {
	ID      int64    `json:"id"`
	Name    string   `json:"name"`
	Members []swUser `json:"members"`
}

type swCategory struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type swExpenseShare struct {
	UserID     int64        `json:"user_id"`
	PaidShare  swFlexString `json:"paid_share"`
	OwedShare  swFlexString `json:"owed_share"`
	NetBalance swFlexString `json:"net_balance"`
	User       *swUser      `json:"user"`
}

type swRepayment struct {
	From   int64        `json:"from"`
	To     int64        `json:"to"`
	Amount swFlexString `json:"amount"`
}

type swExpense struct {
	ID                int64            `json:"id"`
	GroupID           *int64           `json:"group_id"`
	Description       string           `json:"description"`
	Details           string           `json:"details"`
	Payment           bool             `json:"payment"`
	Cost              swFlexString     `json:"cost"`
	CurrencyCode      string           `json:"currency_code"`
	Date              string           `json:"date"`
	CreatedAt         string           `json:"created_at"`
	UpdatedAt         string           `json:"updated_at"`
	CreatedBy         *swUser          `json:"created_by"`
	DeletedAt         *string          `json:"deleted_at"`
	Repeats           bool             `json:"repeats"`
	TransactionID     string           `json:"transaction_id"`
	TransactionMethod string           `json:"transaction_method"`
	Category          *swCategory      `json:"category"`
	Users             []swExpenseShare `json:"users"`
	Repayments        []swRepayment    `json:"repayments"`
}

// swFlexString decodes JSON strings, numbers, or null without floating-point rounding.
type swFlexString string

func (s *swFlexString) UnmarshalJSON(b []byte) error {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*s = ""
		return nil
	}
	if trimmed[0] == '"' {
		var str string
		if err := json.Unmarshal(trimmed, &str); err != nil {
			return err
		}
		*s = swFlexString(strings.TrimSpace(str))
		return nil
	}
	*s = swFlexString(string(trimmed))
	return nil
}

func (u swUser) displayName() string {
	name := collapseSpaces(strings.TrimSpace(u.FirstName + " " + u.LastName))
	if name != "" {
		return name
	}
	if em := strings.TrimSpace(u.Email); em != "" {
		local, _, _ := strings.Cut(em, "@")
		if local != "" {
			return local
		}
		return em
	}
	return fmt.Sprintf("User %d", u.ID)
}

func decodeSplitwiseExport(data []byte) (swExport, error) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return swExport{}, fmt.Errorf("%w: expected top-level JSON object", ErrInvalidSplitwiseJSON)
	}
	var doc swExport
	if err := json.Unmarshal(trimmed, &doc); err != nil {
		return swExport{}, fmt.Errorf("%w: %v", ErrInvalidSplitwiseJSON, err)
	}
	if doc.Expenses == nil && doc.Groups == nil && doc.Friends == nil && doc.User == nil {
		return swExport{}, fmt.Errorf("%w: missing groups, friends, or expenses", ErrInvalidSplitwiseJSON)
	}
	return doc, nil
}

func registerSWUser(users map[int64]SplitwiseMemberInfo, u swUser) {
	if u.ID == 0 {
		return
	}
	existing, ok := users[u.ID]
	name := u.displayName()
	email := strings.TrimSpace(u.Email)
	if !ok {
		users[u.ID] = SplitwiseMemberInfo{
			SplitwiseUserID: u.ID,
			Name:            name,
			Email:           email,
		}
		return
	}
	if (existing.Name == "" || strings.HasPrefix(existing.Name, "User ")) && name != "" && !strings.HasPrefix(name, "User ") {
		existing.Name = name
	}
	if existing.Email == "" && email != "" {
		existing.Email = email
	}
	users[u.ID] = existing
}

func buildSWUserDirectory(doc swExport) map[int64]SplitwiseMemberInfo {
	users := make(map[int64]SplitwiseMemberInfo)
	if doc.User != nil {
		registerSWUser(users, *doc.User)
	}
	for _, g := range doc.Groups {
		for _, m := range g.Members {
			registerSWUser(users, m)
		}
	}
	for _, f := range doc.Friends {
		registerSWUser(users, f)
	}
	for _, exp := range doc.Expenses {
		if exp.CreatedBy != nil {
			registerSWUser(users, *exp.CreatedBy)
		}
		for _, sh := range exp.Users {
			if sh.User != nil {
				u := *sh.User
				if u.ID == 0 {
					u.ID = sh.UserID
				}
				registerSWUser(users, u)
			}
		}
	}
	return users
}

func swExpenseGroupID(exp swExpense) int64 {
	if exp.GroupID == nil {
		return 0
	}
	return *exp.GroupID
}

func swExpenseDeleted(exp swExpense) bool {
	return exp.DeletedAt != nil && strings.TrimSpace(*exp.DeletedAt) != ""
}

func parseSplitwiseDate(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if len(s) >= 10 {
		if iso, ok := parseStatementDate(s[:10]); ok {
			return iso, true
		}
	}
	return parseStatementDate(s)
}

func swExpenseDate(exp swExpense) (string, bool) {
	if d, ok := parseSplitwiseDate(exp.Date); ok {
		return d, true
	}
	return parseSplitwiseDate(exp.CreatedAt)
}

func normalizeSplitwiseTimestamp(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC().Format(db.FixedWidthRFC3339Layout)
	}
	return ""
}

func splitwiseSortKey(exp swExpense) string {
	if ts := normalizeSplitwiseTimestamp(exp.CreatedAt); ts != "" {
		return ts
	}
	if d, ok := swExpenseDate(exp); ok {
		return d + "T00:00:00.000000000Z"
	}
	return ""
}

func swExpenseCurrency(exp swExpense) string {
	return strings.ToUpper(strings.TrimSpace(exp.CurrencyCode))
}

func isLikelySplitwiseJSONBytes(data []byte) bool {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	return len(trimmed) > 0 && trimmed[0] == '{'
}

// IsSplitwiseJSONBytes reports whether data starts like a JSON object export.
func IsSplitwiseJSONBytes(data []byte) bool {
	return isLikelySplitwiseJSONBytes(data)
}

// InspectSplitwiseJSON decodes a Splitwise JSON export strictly in memory and returns
// group summaries, member directories, non-group friend choices, and latest settlement dates.
func InspectSplitwiseJSON(data []byte) (SplitwiseInspectResult, error) {
	doc, err := decodeSplitwiseExport(data)
	if err != nil {
		return SplitwiseInspectResult{}, err
	}

	userDir := buildSWUserDirectory(doc)
	var currentUser *SplitwiseMemberInfo
	if doc.User != nil && doc.User.ID != 0 {
		info := userDir[doc.User.ID]
		currentUser = &info
	}

	groupOrder := make([]int64, 0, len(doc.Groups)+1)
	groupsByID := make(map[int64]*SplitwiseGroupSummary, len(doc.Groups)+1)
	memberSets := make(map[int64]map[int64]bool, len(doc.Groups)+1)

	ensureGroup := func(gid int64, name string) *SplitwiseGroupSummary {
		if existing, ok := groupsByID[gid]; ok {
			return existing
		}
		summary := &SplitwiseGroupSummary{
			SplitwiseGroupID: gid,
			Name:             name,
			Members:          []SplitwiseMemberInfo{},
		}
		groupsByID[gid] = summary
		memberSets[gid] = make(map[int64]bool)
		groupOrder = append(groupOrder, gid)
		return summary
	}

	for _, g := range doc.Groups {
		if g.ID <= 0 {
			continue
		}
		name := strings.TrimSpace(g.Name)
		if name == "" {
			name = fmt.Sprintf("Group %d", g.ID)
		}
		summary := ensureGroup(g.ID, name)
		for _, m := range g.Members {
			if m.ID != 0 {
				memberSets[g.ID][m.ID] = true
			}
		}
		_ = summary
	}

	friendStats := make(map[int64]*SplitwiseFriendSummary)
	ensureFriendStat := func(uid int64) *SplitwiseFriendSummary {
		if existing, ok := friendStats[uid]; ok {
			return existing
		}
		info, ok := userDir[uid]
		if !ok {
			info = SplitwiseMemberInfo{SplitwiseUserID: uid, Name: fmt.Sprintf("User %d", uid)}
		}
		fs := &SplitwiseFriendSummary{
			SplitwiseUserID: uid,
			Name:            info.Name,
			Email:           info.Email,
		}
		friendStats[uid] = fs
		return fs
	}

	for _, exp := range doc.Expenses {
		gid := swExpenseGroupID(exp)
		label := "Non-group expenses"
		if gid > 0 {
			label = fmt.Sprintf("Group %d", gid)
		}
		gs := ensureGroup(gid, label)

		participants := collectExpenseUserIDs(exp)
		for _, uid := range participants {
			memberSets[gid][uid] = true
		}

		if swExpenseDeleted(exp) {
			gs.SkippedDeletedCount++
			continue
		}
		rowCurr, currErr := ledger.ValidateSupportedCurrency(swExpenseCurrency(exp))
		if currErr != nil {
			gs.SkippedNonUSDCount++
			continue
		}
		if gs.CurrencyCounts == nil {
			gs.CurrencyCounts = make(map[string]int)
		}
		gs.CurrencyCounts[rowCurr]++

		dateISO, hasDate := swExpenseDate(exp)
		if hasDate {
			if gs.MinDate == "" || dateISO < gs.MinDate {
				gs.MinDate = dateISO
			}
			if gs.MaxDate == "" || dateISO > gs.MaxDate {
				gs.MaxDate = dateISO
			}
		}
		if exp.Payment {
			gs.SettlementCount++
			if hasDate && (gs.LatestSettlementDate == "" || dateISO > gs.LatestSettlementDate) {
				gs.LatestSettlementDate = dateISO
			}
		} else {
			gs.ExpenseCount++
		}

		if gid == 0 {
			for _, uid := range participants {
				if doc.User != nil && uid == doc.User.ID {
					continue
				}
				fs := ensureFriendStat(uid)
				if hasDate {
					if fs.MinDate == "" || dateISO < fs.MinDate {
						fs.MinDate = dateISO
					}
					if fs.MaxDate == "" || dateISO > fs.MaxDate {
						fs.MaxDate = dateISO
					}
				}
				if exp.Payment {
					fs.SettlementCount++
					if hasDate && (fs.LatestSettlementDate == "" || dateISO > fs.LatestSettlementDate) {
						fs.LatestSettlementDate = dateISO
					}
				} else {
					fs.ExpenseCount++
				}
			}
		}
	}

	// Keep group order stable: real groups sorted by name, then group 0 ("Non-group expenses") last.
	slices.SortFunc(groupOrder, func(a, b int64) int {
		if a == 0 {
			return 1
		}
		if b == 0 {
			return -1
		}
		ga := groupsByID[a]
		gb := groupsByID[b]
		if cmp := strings.Compare(strings.ToLower(ga.Name), strings.ToLower(gb.Name)); cmp != 0 {
			return cmp
		}
		if a < b {
			return -1
		}
		if a > b {
			return 1
		}
		return 0
	})

	groups := make([]SplitwiseGroupSummary, 0, len(groupOrder))
	for _, gid := range groupOrder {
		gs := groupsByID[gid]
		mIDs := make([]int64, 0, len(memberSets[gid]))
		for uid := range memberSets[gid] {
			mIDs = append(mIDs, uid)
		}
		slices.Sort(mIDs)
		members := make([]SplitwiseMemberInfo, 0, len(mIDs))
		for _, uid := range mIDs {
			info, ok := userDir[uid]
			if !ok {
				info = SplitwiseMemberInfo{SplitwiseUserID: uid, Name: fmt.Sprintf("User %d", uid)}
			}
			members = append(members, info)
		}
		gs.Members = members

		if gid == 0 && len(friendStats) > 0 {
			friends := make([]SplitwiseFriendSummary, 0, len(friendStats))
			for _, fs := range friendStats {
				friends = append(friends, *fs)
			}
			slices.SortFunc(friends, func(a, b SplitwiseFriendSummary) int {
				if cmp := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); cmp != 0 {
					return cmp
				}
				if a.SplitwiseUserID < b.SplitwiseUserID {
					return -1
				}
				return 1
			})
			gs.Friends = friends
		}
		groups = append(groups, *gs)
	}

	return SplitwiseInspectResult{
		CurrentUser: currentUser,
		Groups:      groups,
	}, nil
}

func collectExpenseUserIDs(exp swExpense) []int64 {
	seen := make(map[int64]bool)
	var out []int64
	add := func(id int64) {
		if id != 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	rowCurr := swExpenseCurrency(exp)
	if _, err := ledger.ValidateSupportedCurrency(rowCurr); err != nil {
		rowCurr = ledger.DefaultCurrency
	}
	for _, sh := range exp.Users {
		paid, _, _, _, _ := parseSWAmountMinorForCurrency(string(sh.PaidShare), rowCurr)
		owed, _, _, _, _ := parseSWAmountMinorForCurrency(string(sh.OwedShare), rowCurr)
		if paid != 0 || owed != 0 || len(exp.Repayments) == 0 {
			add(sh.UserID)
		}
	}
	for _, rep := range exp.Repayments {
		add(rep.From)
		add(rep.To)
	}
	if !exp.Payment && len(exp.Users) == 0 && len(exp.Repayments) == 0 && exp.CreatedBy != nil {
		add(exp.CreatedBy.ID)
	}
	return out
}

// parseSWExactMinor strictly parses decimal USD strings using exact big.Int arithmetic.
func parseSWExactMinor(raw string) (int64, bool, bool, error) {
	return parseSWExactMinorForCurrency(raw, ledger.DefaultCurrency)
}

// parseSWExactMinorForCurrency strictly parses decimal currency strings in the given
// supported currency's minor units (USD → cents, JPY → whole yen).
func parseSWExactMinorForCurrency(raw, currency string) (int64, bool, bool, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false, false, nil
	}
	return parseAmountMinorForCurrency(s, currency)
}

const (
	maxSWJPYRawFracDigits     = 128
	maxSWJPYTrimmedFracDigits = 32
)

// parseSWAmountMinorForCurrency parses Splitwise JSON amount strings. For USD (or empty),
// it delegates strictly to parseSWExactMinorForCurrency. For JPY, it parses strictly via
// math/big.Rat and rounds half-up to whole yen, returning roundedFrom (trimmed decimal
// string) when nonzero fractional digits were rounded.
func parseSWAmountMinorForCurrency(raw, currency string) (amountMinor int64, isCredit bool, hasAmt bool, roundedFrom string, err error) {
	amountMinor, isCredit, hasAmt, roundedFrom, _, err = parseSWAmountAndRatForCurrency(raw, currency)
	return amountMinor, isCredit, hasAmt, roundedFrom, err
}

func parseSWAmountAndRatForCurrency(raw, currency string) (amountMinor int64, isCredit bool, hasAmt bool, roundedFrom string, exactRat *big.Rat, err error) {
	curr := strings.ToUpper(strings.TrimSpace(currency))
	if curr != "JPY" {
		amt, cred, ok, pErr := parseSWExactMinorForCurrency(raw, currency)
		return amt, cred, ok, "", nil, pErr
	}

	rat, cred, ok, trimmed, jpyErr := parseSWJPYDecimal(raw)
	if jpyErr != nil {
		return 0, false, false, "", nil, jpyErr
	}
	if !ok {
		return 0, cred, false, "", nil, nil
	}
	rounded, rErr := roundRatHalfUp(rat, raw)
	if rErr != nil {
		return 0, false, false, "", nil, rErr
	}
	return rounded.Int64(), cred, true, trimmed, rat, nil
}

// parseSWJPYDecimal strictly parses a JPY decimal string (accepting optional sign,
// parens, CR/DB/DR markers, JPY/¥/￥ markers, and commas) into an exact *big.Rat.
// It rejects double signs, mismatched currency markers, non-numeric input, and
// oversized digit lengths. When nonzero fractional digits exist, trimmed returns a
// normalized decimal representation (e.g., "8.22", "-100.5").
func parseSWJPYDecimal(raw string) (rat *big.Rat, isCredit bool, hasAmt bool, trimmed string, err error) {
	s := strings.TrimSpace(strings.TrimPrefix(raw, "\xef\xbb\xbf"))
	if s == "" {
		return nil, false, false, "", nil
	}
	if nonJPYCurrencyRe.MatchString(s) {
		return nil, false, false, "", fmt.Errorf("currency marker does not match JPY in %q", raw)
	}

	signCount := 0
	neg := false

	upper := strings.ToUpper(s)
	switch {
	case strings.HasSuffix(upper, " CR"):
		isCredit = true
		s = strings.TrimSpace(s[:len(s)-3])
	case strings.HasSuffix(upper, "CR") && len(s) > 2 && s[len(s)-3] >= '0' && s[len(s)-3] <= '9':
		isCredit = true
		s = strings.TrimSpace(s[:len(s)-2])
	case strings.HasSuffix(upper, " DB"), strings.HasSuffix(upper, " DR"):
		s = strings.TrimSpace(s[:len(s)-3])
	case (strings.HasSuffix(upper, "DB") || strings.HasSuffix(upper, "DR")) && len(s) > 2 && s[len(s)-3] >= '0' && s[len(s)-3] <= '9':
		s = strings.TrimSpace(s[:len(s)-2])
	}

	if strings.HasPrefix(s, "-") {
		signCount++
		neg = true
		s = strings.TrimSpace(s[1:])
	} else if strings.HasPrefix(s, "+") {
		signCount++
		s = strings.TrimSpace(s[1:])
	}
	if strings.HasSuffix(s, "-") {
		signCount++
		neg = true
		s = strings.TrimSpace(s[:len(s)-1])
	} else if strings.HasSuffix(s, "+") {
		signCount++
		s = strings.TrimSpace(s[:len(s)-1])
	}
	if signCount > 1 {
		return nil, false, false, "", fmt.Errorf("invalid double-signed amount %q", raw)
	}

	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") && len(s) > 2 {
		if signCount > 0 {
			return nil, false, false, "", fmt.Errorf("invalid double-signed amount %q", raw)
		}
		signCount++
		neg = true
		s = strings.TrimSpace(s[1 : len(s)-1])
	}

	if nonJPYCurrencyRe.MatchString(s) {
		return nil, false, false, "", fmt.Errorf("currency marker does not match JPY in %q", raw)
	}

	s = jpyPrefixRe.ReplaceAllString(s, "")
	s = jpySuffixRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)

	if strings.HasPrefix(s, "-") {
		if signCount > 0 {
			return nil, false, false, "", fmt.Errorf("invalid double-signed amount %q", raw)
		}
		neg = true
		s = strings.TrimSpace(s[1:])
	} else if strings.HasPrefix(s, "+") {
		if signCount > 0 {
			return nil, false, false, "", fmt.Errorf("invalid double-signed amount %q", raw)
		}
		s = strings.TrimSpace(s[1:])
	}

	s = strings.ReplaceAll(s, ",", "")
	if s == "" {
		return nil, isCredit, false, "", nil
	}

	dotParts := strings.Split(s, ".")
	if len(dotParts) > 2 {
		return nil, false, false, "", fmt.Errorf("invalid amount %q", raw)
	}
	wholeStr := dotParts[0]
	fracStr := ""
	if len(dotParts) == 2 {
		fracStr = dotParts[1]
	}
	if wholeStr == "" && fracStr == "" {
		return nil, false, false, "", fmt.Errorf("invalid amount %q", raw)
	}
	if wholeStr == "" {
		wholeStr = "0"
	}
	for i := 0; i < len(wholeStr); i++ {
		if wholeStr[i] < '0' || wholeStr[i] > '9' {
			return nil, false, false, "", fmt.Errorf("invalid amount %q", raw)
		}
	}
	if len(fracStr) > maxSWJPYRawFracDigits {
		return nil, false, false, "", fmt.Errorf("fractional JPY amount %q has too many decimal digits", raw)
	}
	for i := 0; i < len(fracStr); i++ {
		if fracStr[i] < '0' || fracStr[i] > '9' {
			return nil, false, false, "", fmt.Errorf("invalid amount %q", raw)
		}
	}

	trimmedWhole := strings.TrimLeft(wholeStr, "0")
	if len(trimmedWhole) > 21 {
		return nil, false, false, "", fmt.Errorf("amount %q exceeds maximum ledger limit", raw)
	}
	if trimmedWhole == "" {
		trimmedWhole = "0"
	}

	trimmedFrac := strings.TrimRight(fracStr, "0")
	if len(trimmedFrac) > maxSWJPYTrimmedFracDigits {
		return nil, false, false, "", fmt.Errorf("fractional JPY amount %q has too many decimal digits", raw)
	}

	num, ok := new(big.Int).SetString(trimmedWhole+trimmedFrac, 10)
	if !ok {
		return nil, false, false, "", fmt.Errorf("invalid amount %q", raw)
	}
	denom := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(len(trimmedFrac))), nil)
	rat = new(big.Rat).SetFrac(num, denom)
	if neg && rat.Sign() != 0 {
		rat.Neg(rat)
	}
	if trimmedFrac != "" {
		trimmed = trimmedWhole + "." + trimmedFrac
		if neg {
			trimmed = "-" + trimmed
		}
	}
	return rat, isCredit, true, trimmed, nil
}

// roundRatHalfUp rounds a rational number half-up on magnitude (2*rem >= denom),
// preserving sign, and enforces ledger.MaxLedgerAmountMinor.
func roundRatHalfUp(r *big.Rat, raw string) (*big.Int, error) {
	neg := r.Sign() < 0
	abs := new(big.Rat).Abs(r)
	denom := abs.Denom()
	quot, rem := new(big.Int).QuoRem(abs.Num(), denom, new(big.Int))
	if new(big.Int).Lsh(rem, 1).Cmp(denom) >= 0 {
		quot.Add(quot, big.NewInt(1))
	}
	if quot.Cmp(maxLedgerBig) > 0 {
		return nil, fmt.Errorf("amount %q exceeds maximum ledger limit", raw)
	}
	if neg && quot.Sign() != 0 {
		quot.Neg(quot)
	}
	return quot, nil
}

type swRoundedShare struct {
	userID   int64
	rounded  int64
	exactRat *big.Rat
}

// adjustRoundedJPYShares adjusts rounded whole-yen shares by ±1 deterministically so
// their sum matches the target (delta = currentSum - target), prioritizing entries with
// the largest rounding error in the adjustment direction (tie-breaking by userID, then index).
func adjustRoundedJPYShares(items []swRoundedShare, delta int64) {
	if delta == 0 || len(items) == 0 {
		return
	}
	order := make([]int, len(items))
	for i := range order {
		order[i] = i
	}
	errRat := func(idx int) *big.Rat {
		return new(big.Rat).Sub(big.NewRat(items[idx].rounded, 1), items[idx].exactRat)
	}
	if delta > 0 {
		slices.SortFunc(order, func(a, b int) int {
			if c := errRat(b).Cmp(errRat(a)); c != 0 {
				return c
			}
			if items[a].userID != items[b].userID {
				if items[a].userID < items[b].userID {
					return -1
				}
				return 1
			}
			if a < b {
				return -1
			}
			if a > b {
				return 1
			}
			return 0
		})
		for delta > 0 {
			progressed := false
			for _, idx := range order {
				if delta == 0 {
					break
				}
				if items[idx].rounded > 0 {
					items[idx].rounded--
					delta--
					progressed = true
				}
			}
			if !progressed {
				break
			}
		}
		return
	}
	need := -delta
	slices.SortFunc(order, func(a, b int) int {
		if c := errRat(a).Cmp(errRat(b)); c != 0 {
			return c
		}
		if items[a].userID != items[b].userID {
			if items[a].userID < items[b].userID {
				return -1
			}
			return 1
		}
		if a < b {
			return -1
		}
		if a > b {
			return 1
		}
		return 0
	})
	for need > 0 {
		for _, idx := range order {
			if need == 0 {
				break
			}
			items[idx].rounded++
			need--
		}
	}
}

func mapSplitwiseCategory(cat *swCategory) string {
	if cat == nil {
		return ""
	}
	name := strings.TrimSpace(cat.Name)
	if name == "" {
		return ""
	}
	low := strings.ToLower(name)
	switch low {
	case "groceries":
		return "Groceries"
	case "dining out", "liquor", "food and drink - other", "coffee":
		return "Dining"
	case "household supplies", "furniture", "cleaning", "pets", "electronics", "home - other":
		return "Household"
	case "utilities", "electricity", "heat/gas", "water", "trash", "tv/phone/internet", "utilities - other":
		return "Utilities"
	case "rent", "mortgage", "maintenance", "insurance", "services":
		return "Housing"
	case "transportation", "gas/fuel", "car", "parking", "taxi", "bus/train", "bicycle", "transportation - other":
		return "Transport"
	case "hotel", "plane", "travel", "vacation":
		return "Travel"
	case "clothing", "gifts", "shopping":
		return "Shopping"
	case "medical expenses", "health":
		return "Health"
	case "entertainment", "movies", "music", "sports", "games", "entertainment - other", "life - other":
		return "Entertainment"
	case "general", "other", "payment", "payments":
		return ""
	}
	// Try matching existing starter categories directly or via keyword rules.
	if resolved, err := ledger.ResolveCategory(name, ledger.DefaultCategories()); err == nil {
		return resolved
	}
	suggested, _ := ledger.SuggestCategory(name, nil, nil, ledger.DefaultCategories())
	return suggested
}

func mapSplitwiseMethod(method, description string) string {
	m := strings.ToLower(strings.TrimSpace(method))
	switch {
	case strings.Contains(m, "venmo"):
		return "venmo"
	case strings.Contains(m, "zelle"):
		return "zelle"
	case strings.Contains(m, "cash"):
		return "cash"
	case m == "" || m == "offline":
		descLow := strings.ToLower(description)
		switch {
		case strings.Contains(descLow, "venmo"):
			return "venmo"
		case strings.Contains(descLow, "zelle"):
			return "zelle"
		case strings.Contains(descLow, "cash"):
			return "cash"
		default:
			return "bank"
		}
	default:
		return "bank"
	}
}

func addBalance(m map[string]int64, userID string, delta int64) {
	if delta == 0 || userID == "" {
		return
	}
	m[userID] = new(big.Int).Add(big.NewInt(m[userID]), big.NewInt(delta)).Int64()
}

type fxPairKey struct {
	userA    string
	userB    string
	currency string
}

type fxOpenBalance struct {
	foreign   *big.Int // signed: > 0 means userB owes userA
	canonical *big.Int // signed: > 0 means userB owes userA
}

// fxOpenBalanceTracker tracks running foreign- and primary-currency open balances
// per unordered pair of mapped users and foreign currency.
type fxOpenBalanceTracker struct {
	balances map[fxPairKey]*fxOpenBalance
}

func newFXOpenBalanceTracker() *fxOpenBalanceTracker {
	return &fxOpenBalanceTracker{
		balances: make(map[fxPairKey]*fxOpenBalance),
	}
}

func canonicalFXPair(fromUser, toUser, currency string) (key fxPairKey, inverted bool) {
	if fromUser > toUser {
		return fxPairKey{userA: toUser, userB: fromUser, currency: currency}, false
	}
	return fxPairKey{userA: fromUser, userB: toUser, currency: currency}, true
}

// add records that debtor owes payer (foreignAmt, canonAmt), or symmetrically
// that sender settled (foreignAmt, canonAmt) toward recipient.
func (t *fxOpenBalanceTracker) add(payer, debtor, currency string, foreignAmt, canonAmt int64) {
	if payer == "" || debtor == "" || payer == debtor || (foreignAmt == 0 && canonAmt == 0) {
		return
	}
	key, inverted := canonicalFXPair(debtor, payer, currency)
	bal, ok := t.balances[key]
	if !ok {
		bal = &fxOpenBalance{
			foreign:   new(big.Int),
			canonical: new(big.Int),
		}
		t.balances[key] = bal
	}
	fDelta := big.NewInt(foreignAmt)
	cDelta := big.NewInt(canonAmt)
	if inverted {
		fDelta.Neg(fDelta)
		cDelta.Neg(cDelta)
	}
	bal.foreign.Add(bal.foreign, fDelta)
	bal.canonical.Add(bal.canonical, cDelta)
	if bal.foreign.Sign() == 0 && bal.canonical.Sign() == 0 {
		delete(t.balances, key)
	}
}

// owed returns how much fromUser currently owes toUser in currency.
// Positive values mean fromUser owes toUser.
func (t *fxOpenBalanceTracker) owed(fromUser, toUser, currency string) (foreign, canonical *big.Int) {
	if fromUser == "" || toUser == "" || fromUser == toUser {
		return new(big.Int), new(big.Int)
	}
	key, inverted := canonicalFXPair(fromUser, toUser, currency)
	bal, ok := t.balances[key]
	if !ok {
		return new(big.Int), new(big.Int)
	}
	f := new(big.Int).Set(bal.foreign)
	c := new(big.Int).Set(bal.canonical)
	if inverted {
		f.Neg(f)
		c.Neg(c)
	}
	return f, c
}

// reset clears the open balance between user1 and user2 in currency.
func (t *fxOpenBalanceTracker) reset(user1, user2, currency string) {
	if user1 == "" || user2 == "" || user1 == user2 {
		return
	}
	key, _ := canonicalFXPair(user1, user2, currency)
	delete(t.balances, key)
}

// fxReconcileTolerance returns the rounding tolerance in source minor units when
// matching a foreign-currency settlement against an open balance (e.g., ±5 yen for
// exponent-0 currencies like JPY, ±2 minor units for exponent-2 currencies like USD).
func fxReconcileTolerance(currency string) int64 {
	switch ledger.CurrencyMinorUnitExponent(currency) {
	case 0:
		return 5
	default:
		return 2
	}
}

func trimFixedDecimal(s string) string {
	if strings.ContainsRune(s, '.') {
		s = strings.TrimRight(s, "0")
		s = strings.TrimRight(s, ".")
	}
	return s
}

func formatFXRateForNote(rat *big.Rat, fallback string) string {
	if rat == nil || rat.Sign() <= 0 {
		return fallback
	}
	s := trimFixedDecimal(rat.FloatString(6))
	if s == "" || s == "0" {
		return fallback
	}
	return s
}

// deriveEffectiveFXRate computes the positive decimal rate such that
// ledger.ConvertMinorWithRate(origMinor, srcCurrency, dstCurrency, rate) equals targetMinor exactly.
func deriveEffectiveFXRate(origMinor, targetMinor int64, srcCurrency, dstCurrency string) (string, *big.Rat, error) {
	if origMinor <= 0 || targetMinor <= 0 {
		return "", nil, fmt.Errorf("effective FX rate requires positive amounts (orig=%d, target=%d)", origMinor, targetMinor)
	}
	rat := new(big.Rat).SetFrac(big.NewInt(targetMinor), big.NewInt(origMinor))
	expDiff := ledger.CurrencyMinorUnitExponent(srcCurrency) - ledger.CurrencyMinorUnitExponent(dstCurrency)
	if expDiff > 0 {
		scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(expDiff)), nil)
		rat.Mul(rat, new(big.Rat).SetInt(scale))
	} else if expDiff < 0 {
		scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-expDiff)), nil)
		rat.Quo(rat, new(big.Rat).SetInt(scale))
	}

	precisions := []int{12, 16, 20, 24, 32, 40, 48}
	for _, prec := range precisions {
		cand := trimFixedDecimal(rat.FloatString(prec))
		if len(cand) > 64 {
			continue
		}
		valid, err := ledger.ValidatePositiveDecimalRate(cand)
		if err != nil {
			continue
		}
		conv, err := ledger.ConvertMinorWithRate(origMinor, srcCurrency, dstCurrency, valid)
		if err == nil && conv == targetMinor {
			return valid, rat, nil
		}
	}
	return "", nil, fmt.Errorf("could not format exact effective FX rate for %d %s -> %d %s", origMinor, srcCurrency, targetMinor, dstCurrency)
}

func tryReconcileFXSettlement(
	tracker *fxOpenBalanceTracker,
	fromMapped, toMapped, rowCurrency, canonicalCurrency string,
	origMinor int64,
) (canonMinor int64, effRate string, effRateRat *big.Rat, matched bool) {
	owedForeign, owedCanonical := tracker.owed(fromMapped, toMapped, rowCurrency)
	if owedForeign.Sign() <= 0 || owedCanonical.Sign() <= 0 {
		return 0, "", nil, false
	}
	if !owedCanonical.IsInt64() || owedCanonical.Int64() > ledger.MaxLedgerAmountMinor {
		return 0, "", nil, false
	}
	tol := fxReconcileTolerance(rowCurrency)
	origBig := big.NewInt(origMinor)
	diff := new(big.Int).Sub(owedForeign, origBig)
	diff.Abs(diff)
	if diff.Cmp(big.NewInt(tol)) > 0 {
		return 0, "", nil, false
	}
	// Guard against large relative distortions on tiny balances (e.g., 3 JPY vs 8 JPY).
	// Require diff <= 10% of max(origMinor, owedForeign).
	maxForeign := owedForeign
	if origBig.Cmp(maxForeign) > 0 {
		maxForeign = origBig
	}
	scaledDiff := new(big.Int).Mul(diff, big.NewInt(10))
	if scaledDiff.Cmp(maxForeign) > 0 {
		return 0, "", nil, false
	}
	targetMinor := owedCanonical.Int64()
	rateText, rateRat, err := deriveEffectiveFXRate(origMinor, targetMinor, rowCurrency, canonicalCurrency)
	if err != nil {
		return 0, "", nil, false
	}
	return targetMinor, rateText, rateRat, true
}

// ParseSplitwiseJSON parses a Splitwise JSON export strictly in memory using exact integer minor units.
func ParseSplitwiseJSON(data []byte, opts SplitwiseParseOptions) (SplitwiseParseResult, error) {
	doc, err := decodeSplitwiseExport(data)
	if err != nil {
		return SplitwiseParseResult{}, err
	}

	dateFrom := strings.TrimSpace(opts.DateFrom)
	if dateFrom != "" {
		norm, ok := parseStatementDate(dateFrom)
		if !ok {
			return SplitwiseParseResult{}, fmt.Errorf("%w: invalid date_from %q", ErrInvalidSplitwiseJSON, opts.DateFrom)
		}
		dateFrom = norm
	}
	dateTo := strings.TrimSpace(opts.DateTo)
	if dateTo != "" {
		norm, ok := parseStatementDate(dateTo)
		if !ok {
			return SplitwiseParseResult{}, fmt.Errorf("%w: invalid date_to %q", ErrInvalidSplitwiseJSON, opts.DateTo)
		}
		dateTo = norm
	}
	if dateFrom != "" && dateTo != "" && dateFrom > dateTo {
		return SplitwiseParseResult{}, fmt.Errorf("%w: date_from must not be after date_to", ErrInvalidSplitwiseJSON)
	}

	var targetCurrency string
	if strings.TrimSpace(opts.TargetCurrency) != "" {
		tc, tcErr := ledger.ValidateSupportedCurrency(opts.TargetCurrency)
		if tcErr != nil {
			return SplitwiseParseResult{}, fmt.Errorf("%w: %v", ErrInvalidSplitwiseJSON, tcErr)
		}
		targetCurrency = tc
	}

	userDir := buildSWUserDirectory(doc)
	friendFilter := make(map[int64]bool, len(opts.FriendUserIDs))
	if opts.SplitwiseGroupID == 0 {
		for _, fid := range opts.FriendUserIDs {
			if fid != 0 {
				friendFilter[fid] = true
			}
		}
	}
	selfID := int64(0)
	if doc.User != nil {
		selfID = doc.User.ID
	}

	lookupMapped := func(swUID int64) (string, error) {
		mapped := strings.TrimSpace(opts.MemberMap[swUID])
		if mapped == "" {
			info, ok := userDir[swUID]
			name := fmt.Sprintf("user %d", swUID)
			if ok && info.Name != "" {
				name = fmt.Sprintf("%s (%d)", info.Name, swUID)
			}
			return "", fmt.Errorf("%w: %s", ErrUnmappedSplitwiseMember, name)
		}
		return mapped, nil
	}

	type rawCandidate struct {
		dateISO string
		id      int64
		row     ParsedRow
	}

	var (
		warnings     []string
		skipped      SplitwiseSkipStats
		inRange      []rawCandidate
		preCutoffNet = make(map[string]int64)
		fxTracker    = newFXOpenBalanceTracker()
	)

	// Partition pre-cutoff rows (date < dateFrom) before post-cutoff rows so FX settlement
	// reconciliation never bleeds post-cutoff amounts into preCutoffNet. Within each partition,
	// sort deterministically by source created_at ASC (falling back to date at 00:00:00Z),
	// non-payments before payments, id ASC to match commit replay order.
	exps := slices.Clone(doc.Expenses)
	slices.SortFunc(exps, func(a, b swExpense) int {
		if dateFrom != "" {
			da, okA := swExpenseDate(a)
			db, okB := swExpenseDate(b)
			preA := okA && da < dateFrom
			preB := okB && db < dateFrom
			if preA != preB {
				if preA {
					return -1
				}
				return 1
			}
		}
		ka := splitwiseSortKey(a)
		kb := splitwiseSortKey(b)
		if ka != kb {
			return strings.Compare(ka, kb)
		}
		if a.Payment != b.Payment {
			if !a.Payment {
				return -1
			}
			return 1
		}
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})

	for _, exp := range exps {
		if swExpenseGroupID(exp) != opts.SplitwiseGroupID {
			continue
		}

		// Apply non-group friend filter strictly so unrelated friends aren't pulled in.
		if opts.SplitwiseGroupID == 0 && len(friendFilter) > 0 {
			participants := collectExpenseUserIDs(exp)
			hasSelectedFriend := false
			hasOtherNonSelf := false
			for _, uid := range participants {
				if selfID != 0 && uid == selfID {
					continue
				}
				if friendFilter[uid] {
					hasSelectedFriend = true
				} else {
					hasOtherNonSelf = true
				}
			}
			if !hasSelectedFriend || hasOtherNonSelf {
				continue
			}
		}

		if swExpenseDeleted(exp) {
			skipped.Deleted++
			continue
		}
		rowCurrency, currErr := ledger.ValidateSupportedCurrency(swExpenseCurrency(exp))
		if currErr != nil {
			skipped.NonUSD++
			continue
		}

		dateISO, okDate := swExpenseDate(exp)
		if !okDate {
			skipped.NonPositive++
			warnings = append(warnings, fmt.Sprintf("Skipped Splitwise row %q (id %d): missing or invalid date.", collapseSpaces(exp.Description), exp.ID))
			continue
		}

		costMinor, _, hasCost, costRoundedFrom, costRat, costErr := parseSWAmountAndRatForCurrency(string(exp.Cost), rowCurrency)
		if costErr != nil || !hasCost || costMinor <= 0 {
			skipped.NonPositive++
			continue
		}

		participants := collectExpenseUserIDs(exp)
		excluded := false
		for _, uid := range participants {
			if opts.ExcludedUserIDs[uid] {
				excluded = true
				break
			}
		}
		if excluded {
			skipped.ExcludedMember++
			continue
		}

		desc := truncateRunes(collapseSpaces(exp.Description), MaxDescriptionRunes)
		if desc == "" {
			if exp.Payment {
				desc = "Payment"
			} else {
				desc = "Splitwise expense"
			}
		}
		note := truncateRunes(strings.TrimSpace(strings.ToValidUTF8(exp.Details, "")), MaxNoteRunes)

		meta := map[string]string{
			"splitwise_id": strconv.FormatInt(exp.ID, 10),
		}
		if txID := strings.TrimSpace(exp.TransactionID); txID != "" {
			meta["splitwise_tx_id"] = txID
		}
		sourceCreatedAt := normalizeSplitwiseTimestamp(exp.CreatedAt)
		sourceUpdatedAt := normalizeSplitwiseTimestamp(exp.UpdatedAt)
		if sourceUpdatedAt == "" && sourceCreatedAt != "" {
			sourceUpdatedAt = sourceCreatedAt
		}

		// Filter by DateTo before mapping/emitting.
		if dateTo != "" && dateISO > dateTo {
			skipped.AfterDateTo++
			continue
		}

		isPreCutoff := dateFrom != "" && dateISO < dateFrom
		rowCostLabel := ledger.FormatMinorCurrency(costMinor, rowCurrency)
		canonicalCurrency := rowCurrency
		if targetCurrency != "" {
			canonicalCurrency = targetCurrency
		}
		convertRowAmount := func(origMinor int64) (converted int64, fxRate, fxDate, fxSrc string, ok bool, err error) {
			if rowCurrency == canonicalCurrency {
				return origMinor, "", "", "", true, nil
			}
			if opts.FXResolver == nil {
				return 0, "", "", "", false, fmt.Errorf("FX resolver required to convert %s to %s on %s", rowCurrency, canonicalCurrency, dateISO)
			}
			rateText, effDate, source, rErr := opts.FXResolver(rowCurrency, canonicalCurrency, dateISO)
			if rErr != nil {
				return 0, "", "", "", false, fmt.Errorf("resolve FX rate %s/%s on %s: %w", rowCurrency, canonicalCurrency, dateISO, rErr)
			}
			conv, cErr := ledger.ConvertMinorWithRate(origMinor, rowCurrency, canonicalCurrency, rateText)
			if cErr != nil {
				return 0, "", "", "", false, fmt.Errorf("convert %d %s -> %s on %s: %w", origMinor, rowCurrency, canonicalCurrency, dateISO, cErr)
			}
			if conv <= 0 {
				return 0, "", "", "", false, nil
			}
			if conv > ledger.MaxLedgerAmountMinor {
				return 0, "", "", "", false, fmt.Errorf("converted amount %d exceeds maximum ledger limit for %d %s -> %s on %s", conv, origMinor, rowCurrency, canonicalCurrency, dateISO)
			}
			if source != "manual" && source != "frankfurter_v2" {
				return 0, "", "", "", false, fmt.Errorf("invalid FX source %q for %s/%s on %s", source, rowCurrency, canonicalCurrency, dateISO)
			}
			return conv, rateText, effDate, source, true, nil
		}

		if exp.Payment {
			if !isPreCutoff && !opts.IncludeSettlements {
				skipped.Settlements++
				continue
			}
			// Invert Splitwise's debt-reversal repayment direction:
			// repayments[{ from: recipient, to: payer, amount }] -> payer pays recipient.
			var fromSW, toSW int64
			var stMinor int64
			var repRoundedFrom string
			switch len(exp.Repayments) {
			case 1:
				rep := exp.Repayments[0]
				amt, _, hasAmt, rRounded, repErr := parseSWAmountMinorForCurrency(string(rep.Amount), rowCurrency)
				if repErr != nil || !hasAmt || amt <= 0 {
					amt = costMinor
				} else {
					repRoundedFrom = rRounded
				}
				fromSW = rep.To
				toSW = rep.From
				stMinor = amt
			case 0:
				var payers, recipients []int64
				for _, sh := range exp.Users {
					p, _, _, _, _ := parseSWAmountMinorForCurrency(string(sh.PaidShare), rowCurrency)
					o, _, _, _, _ := parseSWAmountMinorForCurrency(string(sh.OwedShare), rowCurrency)
					if p > 0 {
						payers = append(payers, sh.UserID)
					}
					if o > 0 {
						recipients = append(recipients, sh.UserID)
					}
				}
				if len(payers) != 1 || len(recipients) != 1 {
					skipped.MultiPayer++
					warnings = append(warnings, fmt.Sprintf("Skipped payment %s %q (%s): ambiguous payer/recipient.", dateISO, desc, rowCostLabel))
					continue
				}
				fromSW = payers[0]
				toSW = recipients[0]
				stMinor = costMinor
			default:
				skipped.MultiPayer++
				warnings = append(warnings, fmt.Sprintf("Skipped payment %s %q (%s): multiple repayments cannot be represented as a single settlement.", dateISO, desc, rowCostLabel))
				continue
			}
			if fromSW == toSW {
				skipped.NonPositive++
				continue
			}

			fromMapped, err := lookupMapped(fromSW)
			if err != nil {
				return SplitwiseParseResult{}, err
			}
			toMapped, err := lookupMapped(toSW)
			if err != nil {
				return SplitwiseParseResult{}, err
			}
			if fromMapped == toMapped {
				skipped.NonPositive++
				continue
			}

			canonStMinor, fxRate, fxDate, fxSrc, convOK, err := convertRowAmount(stMinor)
			if err != nil {
				return SplitwiseParseResult{}, err
			}
			if !convOK {
				skipped.NonPositive++
				warnings = append(warnings, fmt.Sprintf("Skipped payment %s %q (%s): converted amount rounds to zero in %s.", dateISO, desc, rowCostLabel, canonicalCurrency))
				continue
			}
			trackFXBalance := rowCurrency != canonicalCurrency && (!isPreCutoff || opts.IncludeOpeningBalance)
			if trackFXBalance {
				spotRate := fxRate
				if reconciledMinor, effRate, effRateRat, matched := tryReconcileFXSettlement(fxTracker, fromMapped, toMapped, rowCurrency, canonicalCurrency, stMinor); matched {
					canonStMinor = reconciledMinor
					fxRate = effRate
					fxDate = dateISO
					fxSrc = "manual"
					fxTracker.reset(fromMapped, toMapped, rowCurrency)
					displayEff := formatFXRateForNote(effRateRat, effRate)
					if isPreCutoff {
						warnings = append(warnings, fmt.Sprintf("Reconciled %s settlement %q (%s) on %s to exact open balance: %s (effective rate %s vs spot %s) (pre-cutoff; applied to opening balance).", rowCurrency, desc, rowCostLabel, dateISO, ledger.FormatMinorCurrency(reconciledMinor, canonicalCurrency), displayEff, spotRate))
					} else {
						reconcileNote := fmt.Sprintf("Matched open %s balance (effective rate %s vs spot %s)", rowCurrency, displayEff, spotRate)
						if note != "" {
							note = truncateRunes(note+" — "+reconcileNote, MaxNoteRunes)
						} else {
							note = truncateRunes(reconcileNote, MaxNoteRunes)
						}
						warnings = append(warnings, fmt.Sprintf("Reconciled %s settlement %q (%s) on %s to exact open balance: %s (effective rate %s vs spot %s).", rowCurrency, desc, rowCostLabel, dateISO, ledger.FormatMinorCurrency(reconciledMinor, canonicalCurrency), displayEff, spotRate))
					}
				} else {
					fxTracker.add(fromMapped, toMapped, rowCurrency, stMinor, canonStMinor)
				}
			}
			if costRoundedFrom != "" {
				warnings = append(warnings, fmt.Sprintf("Rounded fractional JPY cost %q → %s on %s %q — verify currency if this looks like USD.", costRoundedFrom, rowCostLabel, dateISO, desc))
			}
			if len(exp.Repayments) == 1 && repRoundedFrom != "" && repRoundedFrom != costRoundedFrom {
				stLabel := ledger.FormatMinorCurrency(stMinor, rowCurrency)
				warnings = append(warnings, fmt.Sprintf("Rounded fractional JPY repayment %q → %s on %s %q — verify currency if this looks like USD.", repRoundedFrom, stLabel, dateISO, desc))
			}

			if isPreCutoff {
				addBalance(preCutoffNet, fromMapped, canonStMinor)
				addBalance(preCutoffNet, toMapped, -canonStMinor)
				skipped.BeforeDateFrom++
				continue
			}

			var origAmtPtr *int64
			var origCurr string
			if rowCurrency != canonicalCurrency {
				origVal := stMinor
				origAmtPtr = &origVal
				origCurr = rowCurrency
			}
			method := mapSplitwiseMethod(exp.TransactionMethod, desc)
			inRange = append(inRange, rawCandidate{
				dateISO: dateISO,
				id:      exp.ID,
				row: ParsedRow{
					Date:                dateISO,
					Description:         desc,
					AmountMinor:         canonStMinor,
					Currency:            canonicalCurrency,
					OriginalAmountMinor: origAmtPtr,
					OriginalCurrency:    origCurr,
					FXRate:              fxRate,
					FXRateDate:          fxDate,
					FXSource:            fxSrc,
					IsSettlement:        true,
					PaidByUserID:        fromMapped,
					SettlementToUserID:  toMapped,
					SettlementMethod:    method,
					Note:                note,
					Metadata:            meta,
					SourceCreatedAt:     sourceCreatedAt,
					SourceUpdatedAt:     sourceUpdatedAt,
				},
			})
			continue
		}

		// Regular expense (payment == false): require exactly 1 payer (skip multi-payer with explicit warning).
		var (
			payerSW    int64
			payerCount int
			payerPaid  int64
			owedBySW   = make(map[int64]int64)
			owedSum    = new(big.Int)
			shareBad   bool
		)
		if len(exp.Users) == 0 {
			if len(exp.Repayments) == 0 {
				if exp.CreatedBy != nil && exp.CreatedBy.ID != 0 && strings.TrimSpace(opts.MemberMap[exp.CreatedBy.ID]) != "" {
					payerSW = exp.CreatedBy.ID
					payerCount = 1
					payerPaid = costMinor
					owedBySW[payerSW] = costMinor
					owedSum.SetInt64(costMinor)
					zeroLabel := ledger.FormatMinorCurrency(0, rowCurrency)
					warnings = append(warnings, fmt.Sprintf("Imported %s %q (%s) as a solo expense (no repayments in Splitwise; %s balance impact).", dateISO, desc, rowCostLabel, zeroLabel))
				} else {
					skipped.NonPositive++
					warnings = append(warnings, fmt.Sprintf("Skipped expense %s %q (%s): missing share and repayment details.", dateISO, desc, rowCostLabel))
					continue
				}
			} else {
				var (
					repayBad        bool
					repayBadReason  string
					repayExceed     bool
					repaySum        = new(big.Int)
					unroundedRepSum = new(big.Rat)
					repShares       = make([]swRoundedShare, 0, len(exp.Repayments))
					costBig         = big.NewInt(costMinor)
					toSet           = make(map[int64]bool)
				)
				for _, rep := range exp.Repayments {
					amt, _, hasAmt, _, repRat, rErr := parseSWAmountAndRatForCurrency(string(rep.Amount), rowCurrency)
					if rErr != nil {
						repayBad = true
						repayBadReason = rErr.Error()
						break
					}
					if !hasAmt {
						repayBad = true
						repayBadReason = "missing amount"
						break
					}
					if (repRat != nil && repRat.Sign() <= 0) || (repRat == nil && amt <= 0) {
						repayBad = true
						repayBadReason = fmt.Sprintf("zero/invalid amount %q", string(rep.Amount))
						break
					}
					if rep.From == 0 || rep.To == 0 || rep.From == rep.To {
						repayBad = true
						repayBadReason = fmt.Sprintf("invalid participant (from=%d, to=%d)", rep.From, rep.To)
						break
					}
					toSet[rep.To] = true
					payerSW = rep.To
					repaySum.Add(repaySum, big.NewInt(amt))
					if repRat != nil {
						unroundedRepSum.Add(unroundedRepSum, repRat)
					}
					repShares = append(repShares, swRoundedShare{
						userID:   rep.From,
						rounded:  amt,
						exactRat: repRat,
					})
					if rowCurrency != "JPY" && repaySum.Cmp(costBig) > 0 {
						repayExceed = true
						break
					}
				}
				if repayBad {
					skipped.NonPositive++
					warnings = append(warnings, fmt.Sprintf("Skipped expense %s %q (%s): invalid repayment amounts (%s).", dateISO, desc, rowCostLabel, repayBadReason))
					continue
				}
				if rowCurrency == "JPY" && costRat != nil && unroundedRepSum.Cmp(costRat) > 0 {
					repayExceed = true
				} else if repaySum.Cmp(costBig) > 0 {
					if rowCurrency == "JPY" && costRat != nil {
						diff := new(big.Int).Sub(repaySum, costBig)
						if diff.IsInt64() {
							adjustRoundedJPYShares(repShares, diff.Int64())
							repaySum.Set(costBig)
						} else {
							repayExceed = true
						}
					} else {
						repayExceed = true
					}
				}
				if repayExceed {
					skipped.MultiPayer++
					warnings = append(warnings, fmt.Sprintf("Skipped expense %s %q (%s): repayments exceed total cost.", dateISO, desc, rowCostLabel))
					continue
				}
				if len(toSet) > 1 {
					skipped.MultiPayer++
					warnings = append(warnings, fmt.Sprintf("Skipped multi-payer expense %s %q (%s): SplitLedger requires a single payer.", dateISO, desc, rowCostLabel))
					continue
				}
				for _, s := range repShares {
					if s.rounded > 0 {
						owedBySW[s.userID] += s.rounded
					}
				}
				payerOwed := new(big.Int).Sub(costBig, repaySum).Int64()
				if payerOwed > 0 {
					owedBySW[payerSW] += payerOwed
				}
				owedSum.Set(costBig)
				payerCount = 1
				payerPaid = costMinor
			}
		} else {
			var (
				unroundedOwedSum = new(big.Rat)
				owedShares       = make([]swRoundedShare, 0, len(exp.Users))
			)
			for _, sh := range exp.Users {
				paid, _, _, _, paidRat, pErr := parseSWAmountAndRatForCurrency(string(sh.PaidShare), rowCurrency)
				owed, _, _, _, owedRat, oErr := parseSWAmountAndRatForCurrency(string(sh.OwedShare), rowCurrency)
				if pErr != nil || oErr != nil || (paidRat != nil && paidRat.Sign() < 0) || (paidRat == nil && paid < 0) || (owedRat != nil && owedRat.Sign() < 0) || (owedRat == nil && owed < 0) {
					shareBad = true
					break
				}
				if (paidRat != nil && paidRat.Sign() > 0) || (paidRat == nil && paid > 0) {
					payerCount++
					payerSW = sh.UserID
					payerPaid = paid
				}
				if (owedRat != nil && owedRat.Sign() > 0) || (owedRat == nil && owed > 0) {
					if owedRat != nil {
						unroundedOwedSum.Add(unroundedOwedSum, owedRat)
						owedShares = append(owedShares, swRoundedShare{
							userID:   sh.UserID,
							rounded:  owed,
							exactRat: owedRat,
						})
					}
					if owed > 0 {
						owedBySW[sh.UserID] += owed
						owedSum.Add(owedSum, big.NewInt(owed))
					}
				}
			}
			if !shareBad && payerCount == 1 && rowCurrency == "JPY" && costRat != nil {
				costBig := big.NewInt(costMinor)
				if owedSum.Cmp(costBig) != 0 && unroundedOwedSum.Cmp(costRat) == 0 {
					diff := new(big.Int).Sub(owedSum, costBig)
					if diff.IsInt64() {
						adjustRoundedJPYShares(owedShares, diff.Int64())
						owedBySW = make(map[int64]int64, len(owedShares))
						for _, s := range owedShares {
							if s.rounded > 0 {
								owedBySW[s.userID] += s.rounded
							}
						}
						owedSum.Set(costBig)
					}
				}
			}
		}
		if shareBad {
			skipped.NonPositive++
			warnings = append(warnings, fmt.Sprintf("Skipped expense %s %q (%s): invalid share amounts.", dateISO, desc, rowCostLabel))
			continue
		}
		if payerCount == 0 {
			skipped.NonPositive++
			warnings = append(warnings, fmt.Sprintf("Skipped expense %s %q (%s): no payer found in share details.", dateISO, desc, rowCostLabel))
			continue
		}
		if payerCount > 1 {
			skipped.MultiPayer++
			warnings = append(warnings, fmt.Sprintf("Skipped multi-payer expense %s %q (%s): SplitLedger requires a single payer.", dateISO, desc, rowCostLabel))
			continue
		}
		if payerPaid != costMinor || owedSum.Cmp(big.NewInt(costMinor)) != 0 {
			skipped.MultiPayer++
			warnings = append(warnings, fmt.Sprintf("Skipped expense %s %q (%s): shares do not sum to total cost.", dateISO, desc, rowCostLabel))
			continue
		}

		payerMapped, err := lookupMapped(payerSW)
		if err != nil {
			return SplitwiseParseResult{}, err
		}
		exactMapped := make(map[string]int64, len(owedBySW))
		for swUID, owed := range owedBySW {
			mapped, err := lookupMapped(swUID)
			if err != nil {
				return SplitwiseParseResult{}, err
			}
			exactMapped[mapped] += owed
		}

		canonCostMinor, fxRate, fxDate, fxSrc, convOK, err := convertRowAmount(costMinor)
		if err != nil {
			return SplitwiseParseResult{}, err
		}
		if !convOK {
			skipped.NonPositive++
			warnings = append(warnings, fmt.Sprintf("Skipped expense %s %q (%s): converted amount rounds to zero in %s.", dateISO, desc, rowCostLabel, canonicalCurrency))
			continue
		}
		canonExact := exactMapped
		var origAmtPtr *int64
		var origCurr string
		if rowCurrency != canonicalCurrency {
			origVal := costMinor
			origAmtPtr = &origVal
			origCurr = rowCurrency
			// Proportional exact big.Int largest-remainder rounding guarantees sum(canonExact) == canonCostMinor.
			canonExact, err = ledger.AllocateExactWeights(canonCostMinor, exactMapped)
			if err != nil {
				return SplitwiseParseResult{}, fmt.Errorf("convert exact splits for %q on %s: %w", desc, dateISO, err)
			}
		}
		if costRoundedFrom != "" {
			warnings = append(warnings, fmt.Sprintf("Rounded fractional JPY cost %q → %s on %s %q — verify currency if this looks like USD.", costRoundedFrom, rowCostLabel, dateISO, desc))
		}

		if rowCurrency != canonicalCurrency && (!isPreCutoff || opts.IncludeOpeningBalance) {
			for debtorMapped, foreignOwed := range exactMapped {
				if debtorMapped == payerMapped || foreignOwed <= 0 {
					continue
				}
				fxTracker.add(payerMapped, debtorMapped, rowCurrency, foreignOwed, canonExact[debtorMapped])
			}
		}

		if isPreCutoff {
			addBalance(preCutoffNet, payerMapped, canonCostMinor)
			for uid, owed := range canonExact {
				addBalance(preCutoffNet, uid, -owed)
			}
			skipped.BeforeDateFrom++
			continue
		}

		catHint := mapSplitwiseCategory(exp.Category)
		inRange = append(inRange, rawCandidate{
			dateISO: dateISO,
			id:      exp.ID,
			row: ParsedRow{
				Date:                dateISO,
				Description:         desc,
				AmountMinor:         canonCostMinor,
				Currency:            canonicalCurrency,
				OriginalAmountMinor: origAmtPtr,
				OriginalCurrency:    origCurr,
				FXRate:              fxRate,
				FXRateDate:          fxDate,
				FXSource:            fxSrc,
				PaidByUserID:        payerMapped,
				SplitMode:           string(ledger.SplitExact),
				ExactMinor:          canonExact,
				CategoryHint:        catHint,
				Note:                note,
				Metadata:            meta,
				SourceCreatedAt:     sourceCreatedAt,
				SourceUpdatedAt:     sourceUpdatedAt,
			},
		})
	}

	// Clean zero entries from preCutoffNet.
	for uid, val := range preCutoffNet {
		if val == 0 {
			delete(preCutoffNet, uid)
		}
	}

	rows := make([]ParsedRow, 0, len(inRange)+len(preCutoffNet))
	openingCount := 0
	if opts.IncludeOpeningBalance && dateFrom != "" && len(preCutoffNet) > 0 {
		openingCurr := targetCurrency
		if openingCurr == "" {
			openingCurr = ledger.DefaultCurrency
		}
		transfers := ledger.SimplifyDebts(preCutoffNet)
		openingTS := dateFrom + "T00:00:00.000000000Z"
		for _, cand := range inRange {
			if cand.row.SourceCreatedAt != "" && cand.row.SourceCreatedAt <= openingTS {
				if t, err := time.Parse(time.RFC3339Nano, cand.row.SourceCreatedAt); err == nil {
					openingTS = t.Add(-time.Nanosecond).UTC().Format(db.FixedWidthRFC3339Layout)
				}
			}
		}
		for _, tr := range transfers {
			if tr.AmountMinor <= 0 {
				continue
			}
			// Debtor owes creditor tr.AmountMinor -> creditor paid tr.AmountMinor solely on behalf of debtor.
			rows = append(rows, ParsedRow{
				Date:         dateFrom,
				Description:  "Opening balance carry-forward (Splitwise)",
				AmountMinor:  tr.AmountMinor,
				Currency:     openingCurr,
				PaidByUserID: tr.ToUserID,
				SplitMode:    string(ledger.SplitExact),
				ExactMinor: map[string]int64{
					tr.FromUserID: tr.AmountMinor,
				},
				CategoryHint: ledger.DefaultFallbackCategory,
				Metadata: map[string]string{
					"splitwise_opening_balance": "true",
				},
				SourceCreatedAt: openingTS,
				SourceUpdatedAt: openingTS,
			})
			openingCount++
		}
	}

	for _, cand := range inRange {
		if len(rows) >= MaxSplitwiseRows {
			warnings = appendUniqueWarning(warnings, fmt.Sprintf("Truncated imported Splitwise rows to maximum of %d entries.", MaxSplitwiseRows))
			break
		}
		rows = append(rows, cand.row)
	}

	if skipped.Deleted > 0 {
		warnings = appendUniqueWarning(warnings, fmt.Sprintf("Skipped %d deleted Splitwise row(s).", skipped.Deleted))
	}
	if skipped.NonUSD > 0 {
		warnings = appendUniqueWarning(warnings, fmt.Sprintf("Skipped %d Splitwise row(s) with unsupported currency; only USD and JPY transactions are supported.", skipped.NonUSD))
	}
	if skipped.ExcludedMember > 0 {
		warnings = appendUniqueWarning(warnings, fmt.Sprintf("Skipped %d Splitwise row(s) involving excluded member(s).", skipped.ExcludedMember))
	}
	if skipped.MultiPayer > 0 {
		warnings = appendUniqueWarning(warnings, fmt.Sprintf("Skipped %d multi-payer or ambiguous Splitwise row(s).", skipped.MultiPayer))
	}

	expectedNet := make(map[string]int64)
	for _, r := range rows {
		if r.IsSettlement {
			addBalance(expectedNet, r.PaidByUserID, r.AmountMinor)
			addBalance(expectedNet, r.SettlementToUserID, -r.AmountMinor)
			continue
		}
		addBalance(expectedNet, r.PaidByUserID, r.AmountMinor)
		for uid, owed := range r.ExactMinor {
			addBalance(expectedNet, uid, -owed)
		}
	}
	for uid, val := range expectedNet {
		if val == 0 {
			delete(expectedNet, uid)
		}
	}

	if len(rows) == 0 {
		return SplitwiseParseResult{}, ErrNoTransactions
	}

	if warnings == nil {
		warnings = []string{}
	}

	return SplitwiseParseResult{
		ParseResult: ParseResult{
			Source:     SourceSplitwise,
			ParserMode: ModeSplitwiseJSON,
			Rows:       rows,
			Warnings:   warnings,
		},
		PreCutoffBalances:          preCutoffNet,
		ExpectedPostImportBalances: expectedNet,
		OpeningBalanceRowCount:     openingCount,
		Skipped:                    skipped,
	}, nil
}
