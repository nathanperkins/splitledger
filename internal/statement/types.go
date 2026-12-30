package statement

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

const (
	SourceUSAA      = "usaa"
	SourceCiti      = "citi"
	SourceUSBank    = "usbank"
	SourceBilt      = "bilt"
	SourceSplitwise = "splitwise"
	SourceGeneric   = "generic"
	SourcePDF       = "pdf"

	ModeLocalCSV      = "local_csv"
	ModeLocalPDF      = "local_pdf"
	ModeGeminiPDF     = "gemini_pdf"
	ModeMockPDF       = "mock_pdf"
	ModeSplitwiseJSON = "splitwise_json"

	// DefaultModel is the default Gemini model used for opt-in transient PDF extraction.
	DefaultModel = "gemini-3.5-flash-lite"

	// DefaultAPIVersion targets v1beta so rolling *-latest model aliases (e.g. gemini-flash-latest)
	// resolve out of the box (google.golang.org/genai defaults BackendGeminiAPI to v1, which 404s on them).
	// Override with GOOGLE_GENAI_API_VERSION (e.g. "v1" for GA-only pinned models).
	DefaultAPIVersion = "v1beta"

	// MaxParsedRows caps parsed transactions per uploaded statement file.
	MaxParsedRows = 1000
	// MaxSplitwiseRows caps parsed transactions per uploaded Splitwise JSON export.
	MaxSplitwiseRows = 5000
	// MaxDescriptionRunes caps UTF-8 rune length of parsed descriptions.
	MaxDescriptionRunes = 200
	// MaxNoteRunes caps UTF-8 rune length of preserved notes/details.
	MaxNoteRunes = 500
	// MaxSuggestedTagsPerRow caps parser-supplied tags per transaction row.
	MaxSuggestedTagsPerRow = 5
	// MaxTagBytes caps individual tag byte length.
	MaxTagBytes = 64

	// MockPDFWarningText is surfaced whenever GEMINI_API_KEY is unset and opt-in PDF extraction uses mock data.
	MockPDFWarningText = "Mock mode: GEMINI_API_KEY is not configured — showing sample extracted PDF statement rows. Review and edit before committing."
)

var (
	// ErrPDFLocalExtractionFailed is returned when local PDF text extraction yields zero valid
	// transactions and per-upload Gemini opt-in is disabled.
	ErrPDFLocalExtractionFailed = errors.New(`could not extract transactions from this PDF locally; re-upload with "Allow sending this PDF transiently to Gemini if local parsing cannot read it" enabled to retry with transient Gemini extraction`)

	// ErrInvalidPDF indicates the uploaded bytes are not a valid PDF document.
	ErrInvalidPDF = errors.New("invalid or corrupt PDF file")

	// ErrUnsupportedCSV indicates the CSV header row could not be recognized.
	ErrUnsupportedCSV = errors.New("unsupported CSV format: expected Date, Description, and Amount (or Debit/Credit or Cost) columns")

	// ErrInvalidSplitwiseJSON indicates the uploaded bytes are not a valid Splitwise JSON export.
	ErrInvalidSplitwiseJSON = errors.New("invalid Splitwise JSON export")

	// ErrUnmappedSplitwiseMember indicates an included row references a Splitwise user with no mapping.
	ErrUnmappedSplitwiseMember = errors.New("unmapped Splitwise member")

	// ErrNoTransactions indicates parsing succeeded syntactically but produced zero candidate rows.
	ErrNoTransactions = errors.New("no valid transactions found in statement")

	errNonUSDCurrency = errors.New("non-USD currency is not supported")
)

var maxLedgerBig = big.NewInt(ledger.MaxLedgerAmountMinor)

// ParsedRow is a single normalized candidate transaction extracted strictly in memory.
type ParsedRow struct {
	Date                string            `json:"date"`
	Description         string            `json:"description"`
	AmountMinor         int64             `json:"amount_minor"`
	Currency            string            `json:"currency,omitempty"`
	OriginalAmountMinor *int64            `json:"original_amount_minor,omitempty"`
	OriginalCurrency    string            `json:"original_currency,omitempty"`
	FXRate              string            `json:"fx_rate,omitempty"`
	FXRateDate          string            `json:"fx_rate_date,omitempty"`
	FXSource            string            `json:"fx_source,omitempty"`
	IsRefund            bool              `json:"is_refund"`
	IsSettlement        bool              `json:"is_settlement,omitempty"`
	PaidByUserID        string            `json:"paid_by_user_id,omitempty"`
	SettlementToUserID  string            `json:"settlement_to_user_id,omitempty"`
	SettlementMethod    string            `json:"settlement_method,omitempty"`
	Note                string            `json:"note,omitempty"`
	SplitMode           string            `json:"split_mode,omitempty"`
	ExactMinor          map[string]int64  `json:"exact_minor,omitempty"`
	Metadata            map[string]string `json:"metadata,omitempty"`
	CategoryHint        string            `json:"category_hint,omitempty"`
	SuggestedTags       []string          `json:"suggested_tags,omitempty"`
	SourceCreatedAt     string            `json:"source_created_at,omitempty"`
	SourceUpdatedAt     string            `json:"source_updated_at,omitempty"`
}

// ParseResult contains normalized transactions and parser metadata.
type ParseResult struct {
	Source          string      `json:"source"`
	ParserMode      string      `json:"parser_mode"`
	Rows            []ParsedRow `json:"rows"`
	Warnings        []string    `json:"warnings"`
	SkippedPayments int         `json:"skipped_payments"`
}

// PDFExtractRequest carries raw PDF bytes strictly in memory for opt-in transient AI extraction.
type PDFExtractRequest struct {
	Data     []byte
	Filename string
}

// PDFExtractor parses raw PDF statement bytes into structured candidate transactions.
type PDFExtractor interface {
	Extract(ctx context.Context, req PDFExtractRequest) (ParseResult, error)
}

var (
	usdPrefixRe      = regexp.MustCompile(`(?i)^(?:usd|\$)\s*`)
	jpyPrefixRe      = regexp.MustCompile(`(?i)^(?:jpy|[¥￥])\s*`)
	jpySuffixRe      = regexp.MustCompile(`(?i)\s*jpy$`)
	nonUSDCurrencyRe = regexp.MustCompile(`(?i)(?:^(?:cad|eur|gbp|aud|jpy|chf|mxn)\s|€|£|[¥￥]|\b(?:cad|eur|gbp|aud|jpy|chf|mxn)$)`)
	nonJPYCurrencyRe = regexp.MustCompile(`(?i)(?:^(?:usd|cad|eur|gbp|aud|chf|mxn)\s|\$|€|£|\b(?:usd|cad|eur|gbp|aud|chf|mxn)$)`)
	multiSpaceRe     = regexp.MustCompile(`\s+`)
	autopayWordRe    = regexp.MustCompile(`\b(?:autopay|auto\s+pay|directpay|automatic\s+(?:payment|pymt)|online\s+(?:payment|pymt)\b.*thank\s+you|internet\s+(?:payment|pymt)\b.*thank\s+you|mobile\s+(?:payment|pymt)\b.*thank\s+you|epayment\b.*thank\s+you|payment\s*-?\s*thank\s+you|thank\s+you\s+for\s+your\s+payment|payment\s+received|credit\s+card\s+payment|rewards?\s+redeemed\s+for\s+statement\s+credit)\b`)
)

func collapseSpaces(s string) string {
	return strings.TrimSpace(multiSpaceRe.ReplaceAllString(s, " "))
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var count int
	for i := range s {
		if count == maxRunes {
			return strings.TrimSpace(s[:i])
		}
		count++
	}
	return s
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut])
}

func normalizeParserTags(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	filtered := make([]string, 0, len(raw))
	for _, t := range raw {
		tr := truncateUTF8Bytes(strings.TrimSpace(strings.ToValidUTF8(t, "")), MaxTagBytes)
		if tr != "" {
			filtered = append(filtered, tr)
		}
	}
	norm := ledger.NormalizeTags(filtered)
	if len(norm) > MaxSuggestedTagsPerRow {
		norm = norm[:MaxSuggestedTagsPerRow]
	}
	return norm
}

// parseStatementDate parses YYYY-MM-DD, YYYY/MM/DD, MM/DD/YYYY, M/D/YYYY, MM/DD/YY, and M/D/YY
// with strict calendar validation (rejecting e.g. 2026-02-30 or 13/01/2026).
func parseStatementDate(raw string) (string, bool) {
	s := strings.TrimSpace(strings.TrimPrefix(raw, "\xef\xbb\xbf"))
	if s == "" {
		return "", false
	}

	// ISO-style YYYY-MM-DD or YYYY/MM/DD.
	if len(s) == 10 && (s[4] == '-' || s[4] == '/') && s[7] == s[4] {
		sep := string(s[4])
		parts := strings.Split(s, sep)
		if len(parts) != 3 || len(parts[0]) != 4 || len(parts[1]) != 2 || len(parts[2]) != 2 {
			return "", false
		}
		y, okY := parseStrictDigits(parts[0])
		m, okM := parseStrictDigits(parts[1])
		d, okD := parseStrictDigits(parts[2])
		if !okY || !okM || !okD {
			return "", false
		}
		return formatValidDate(y, m, d)
	}

	// Slash-style M/D/YYYY, MM/DD/YYYY, M/D/YY, MM/DD/YY.
	if strings.Contains(s, "/") {
		parts := strings.Split(s, "/")
		if len(parts) != 3 {
			return "", false
		}
		m, okM := parseStrictDigits(parts[0])
		d, okD := parseStrictDigits(parts[1])
		y, okY := parseStrictDigits(parts[2])
		if !okM || !okD || !okY {
			return "", false
		}
		if len(parts[2]) == 2 {
			if y >= 70 {
				y += 1900
			} else {
				y += 2000
			}
		} else if len(parts[2]) != 4 {
			return "", false
		}
		return formatValidDate(y, m, d)
	}

	return "", false
}

func parseStrictDigits(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return v, true
}

func formatValidDate(year, month, day int) (string, bool) {
	if year < 1970 || year > 2100 || month < 1 || month > 12 || day < 1 || day > 31 {
		return "", false
	}
	t := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if t.Year() != year || int(t.Month()) != month || t.Day() != day {
		return "", false
	}
	return fmt.Sprintf("%04d-%02d-%02d", year, month, day), true
}

// parseAmountMinor parses USD currency strings like "$1,234.56", "($12.34)", "-45.10", "45.10-",
// or "12.00 CR" into signed integer cents using exact big.Int arithmetic (zero float rounding).
// Rejects non-USD markers with errNonUSDCurrency and rejects ambiguous double-negation inputs.
// Returns (signedMinor, isCreditMarker, ok, err).
func parseAmountMinor(raw string) (int64, bool, bool, error) {
	s := strings.TrimSpace(strings.TrimPrefix(raw, "\xef\xbb\xbf"))
	if s == "" {
		return 0, false, false, nil
	}

	if nonUSDCurrencyRe.MatchString(s) {
		return 0, false, false, errNonUSDCurrency
	}

	signCount := 0
	neg := false
	isCredit := false

	// Trailing CR/DB/DR markers (with or without leading space).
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

	// Leading/trailing sign before parens or currency symbol.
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
		return 0, false, false, fmt.Errorf("invalid double-signed amount %q", raw)
	}

	// Parenthesized negative: ($12.34) or (12.34). Reject double negation like -($12.34) or (-12.34).
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") && len(s) > 2 {
		if signCount > 0 {
			return 0, false, false, fmt.Errorf("invalid double-signed amount %q", raw)
		}
		signCount++
		neg = true
		s = strings.TrimSpace(s[1 : len(s)-1])
	}

	// Check for non-USD markers inside parentheses too, e.g. (€12.34).
	if nonUSDCurrencyRe.MatchString(s) {
		return 0, false, false, errNonUSDCurrency
	}

	// Strip USD currency symbol/code only.
	s = usdPrefixRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)

	// Handle sign after currency symbol (e.g. "$-12.34").
	if strings.HasPrefix(s, "-") {
		if signCount > 0 {
			return 0, false, false, fmt.Errorf("invalid double-signed amount %q", raw)
		}
		neg = true
		s = strings.TrimSpace(s[1:])
	} else if strings.HasPrefix(s, "+") {
		if signCount > 0 {
			return 0, false, false, fmt.Errorf("invalid double-signed amount %q", raw)
		}
		s = strings.TrimSpace(s[1:])
	}

	// Strip thousands separators.
	s = strings.ReplaceAll(s, ",", "")
	if s == "" {
		return 0, false, false, nil
	}

	dotParts := strings.Split(s, ".")
	if len(dotParts) > 2 {
		return 0, false, false, fmt.Errorf("invalid amount %q", raw)
	}
	wholeStr := dotParts[0]
	if wholeStr == "" {
		wholeStr = "0"
	}
	fracStr := ""
	if len(dotParts) == 2 {
		fracStr = dotParts[1]
	}
	for i := 0; i < len(wholeStr); i++ {
		if wholeStr[i] < '0' || wholeStr[i] > '9' {
			return 0, false, false, fmt.Errorf("invalid amount %q", raw)
		}
	}
	for i := 0; i < len(fracStr); i++ {
		if fracStr[i] < '0' || fracStr[i] > '9' {
			return 0, false, false, fmt.Errorf("invalid amount %q", raw)
		}
	}

	trimmedWhole := strings.TrimLeft(wholeStr, "0")
	if len(trimmedWhole) > 21 {
		return 0, false, false, fmt.Errorf("amount %q exceeds maximum ledger limit", raw)
	}
	if trimmedWhole == "" {
		trimmedWhole = "0"
	}

	whole, ok := new(big.Int).SetString(trimmedWhole, 10)
	if !ok {
		return 0, false, false, fmt.Errorf("invalid amount %q", raw)
	}
	cents := new(big.Int).Mul(whole, big.NewInt(100))

	switch len(fracStr) {
	case 0:
		// Whole dollars.
	case 1:
		d, _ := strconv.Atoi(fracStr)
		cents.Add(cents, big.NewInt(int64(d*10)))
	case 2:
		d, _ := strconv.Atoi(fracStr)
		cents.Add(cents, big.NewInt(int64(d)))
	default:
		d, _ := strconv.Atoi(fracStr[:2])
		cents.Add(cents, big.NewInt(int64(d)))
		if fracStr[2] >= '5' {
			cents.Add(cents, big.NewInt(1))
		}
	}

	if cents.Cmp(maxLedgerBig) > 0 {
		return 0, false, false, fmt.Errorf("amount %q exceeds maximum ledger limit", raw)
	}
	val := cents.Int64()
	if neg {
		val = -val
	}
	return val, isCredit, true, nil
}

// parseAmountMinorForCurrency parses a currency string in the given supported currency's
// minor units (USD → cents, JPY → whole yen). For JPY, "1500", "1500.0", and "1500.00"
// parse to 1500; nonzero fractional yen are rejected.
func parseAmountMinorForCurrency(raw, currency string) (int64, bool, bool, error) {
	curr := strings.ToUpper(strings.TrimSpace(currency))
	if curr == "" || curr == ledger.DefaultCurrency {
		return parseAmountMinor(raw)
	}
	if curr != "JPY" {
		return 0, false, false, fmt.Errorf("unsupported currency %q", currency)
	}

	s := strings.TrimSpace(strings.TrimPrefix(raw, "\xef\xbb\xbf"))
	if s == "" {
		return 0, false, false, nil
	}
	if nonJPYCurrencyRe.MatchString(s) {
		return 0, false, false, fmt.Errorf("currency marker does not match JPY in %q", raw)
	}

	signCount := 0
	neg := false
	isCredit := false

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
		return 0, false, false, fmt.Errorf("invalid double-signed amount %q", raw)
	}

	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") && len(s) > 2 {
		if signCount > 0 {
			return 0, false, false, fmt.Errorf("invalid double-signed amount %q", raw)
		}
		signCount++
		neg = true
		s = strings.TrimSpace(s[1 : len(s)-1])
	}

	if nonJPYCurrencyRe.MatchString(s) {
		return 0, false, false, fmt.Errorf("currency marker does not match JPY in %q", raw)
	}

	s = jpyPrefixRe.ReplaceAllString(s, "")
	s = jpySuffixRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)

	if strings.HasPrefix(s, "-") {
		if signCount > 0 {
			return 0, false, false, fmt.Errorf("invalid double-signed amount %q", raw)
		}
		neg = true
		s = strings.TrimSpace(s[1:])
	} else if strings.HasPrefix(s, "+") {
		if signCount > 0 {
			return 0, false, false, fmt.Errorf("invalid double-signed amount %q", raw)
		}
		s = strings.TrimSpace(s[1:])
	}

	s = strings.ReplaceAll(s, ",", "")
	if s == "" {
		return 0, false, false, nil
	}

	dotParts := strings.Split(s, ".")
	if len(dotParts) > 2 {
		return 0, false, false, fmt.Errorf("invalid amount %q", raw)
	}
	wholeStr := dotParts[0]
	if wholeStr == "" {
		wholeStr = "0"
	}
	fracStr := ""
	if len(dotParts) == 2 {
		fracStr = dotParts[1]
	}
	for i := 0; i < len(wholeStr); i++ {
		if wholeStr[i] < '0' || wholeStr[i] > '9' {
			return 0, false, false, fmt.Errorf("invalid amount %q", raw)
		}
	}
	for i := 0; i < len(fracStr); i++ {
		if fracStr[i] < '0' || fracStr[i] > '9' {
			return 0, false, false, fmt.Errorf("invalid amount %q", raw)
		}
		if fracStr[i] != '0' {
			return 0, false, false, fmt.Errorf("invalid fractional JPY amount %q", raw)
		}
	}

	trimmedWhole := strings.TrimLeft(wholeStr, "0")
	if len(trimmedWhole) > 21 {
		return 0, false, false, fmt.Errorf("amount %q exceeds maximum ledger limit", raw)
	}
	if trimmedWhole == "" {
		trimmedWhole = "0"
	}

	yen, ok := new(big.Int).SetString(trimmedWhole, 10)
	if !ok {
		return 0, false, false, fmt.Errorf("invalid amount %q", raw)
	}
	if yen.Cmp(maxLedgerBig) > 0 {
		return 0, false, false, fmt.Errorf("amount %q exceeds maximum ledger limit", raw)
	}
	val := yen.Int64()
	if neg {
		val = -val
	}
	return val, isCredit, true, nil
}

// isAutopayOrPayment identifies credit-card autopay, card-payment, and Splitwise settlement rows
// while avoiding false positives on shared checking bills like "Rent ACH Payment" or "Water Bill Payment".
func isAutopayOrPayment(description, category, txType string) bool {
	cat := strings.ToLower(strings.TrimSpace(category))
	typ := strings.ToLower(strings.TrimSpace(txType))
	if cat == "payment" || cat == "payments" || typ == "payment" || typ == "payments" || cat == "bill payment" {
		return true
	}

	desc := strings.ToLower(collapseSpaces(description))
	if desc == "" {
		return false
	}
	if desc == "total balance" || strings.HasPrefix(desc, "total balance ") {
		return true
	}
	if desc == "payment" || desc == "online pymt" || strings.HasPrefix(desc, "payment - bilt") {
		return true
	}
	return autopayWordRe.MatchString(desc)
}

func appendUniqueWarning(warnings []string, msg string) []string {
	for _, w := range warnings {
		if w == msg {
			return warnings
		}
	}
	return append(warnings, msg)
}
