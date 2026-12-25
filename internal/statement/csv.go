package statement

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

type csvColumnMap struct {
	source string
	cols   map[string]int
}

// ParseCSV auto-detects the bank/service CSV format and parses candidate transactions strictly
// in memory. Never touches the filesystem or logs raw statement contents.
func ParseCSV(data []byte) (ParseResult, error) {
	trimmed := bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if len(bytes.TrimSpace(trimmed)) == 0 {
		return ParseResult{}, ErrNoTransactions
	}

	reader := csv.NewReader(bytes.NewReader(trimmed))
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	reader.TrimLeadingSpace = true

	var (
		mapping   csvColumnMap
		hasHeader bool
		warnings  []string
	)

	// Scan up to the first 5 non-empty lines to tolerate bank preamble/title rows.
	nonEmptySeen := 0
	for !hasHeader {
		rec, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ParseResult{}, fmt.Errorf("%w: malformed CSV header", ErrUnsupportedCSV)
		}
		if isBlankCSVRecord(rec) {
			continue
		}
		nonEmptySeen++
		if m, ok := detectCSVFormat(rec); ok {
			mapping = m
			hasHeader = true
			break
		}
		if nonEmptySeen >= 5 {
			break
		}
	}
	if !hasHeader {
		return ParseResult{}, ErrUnsupportedCSV
	}

	rows := make([]ParsedRow, 0, 64)
	skippedPayments := 0
	skippedNonUSD := 0
	skippedPending := 0
	skippedInvalid := 0

	for {
		rec, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			skippedInvalid++
			continue
		}
		if isBlankCSVRecord(rec) {
			continue
		}

		row, skipReason, ok := parseCSVRecord(mapping, rec)
		switch skipReason {
		case csvSkipPayment:
			skippedPayments++
			continue
		case csvSkipNonUSD:
			skippedNonUSD++
			continue
		case csvSkipPending:
			skippedPending++
			continue
		}
		if !ok {
			skippedInvalid++
			continue
		}

		if len(rows) >= MaxParsedRows {
			warnings = appendUniqueWarning(warnings, fmt.Sprintf("Truncated imported statement rows to maximum of %d entries.", MaxParsedRows))
			break
		}
		rows = append(rows, row)
	}

	if skippedPayments > 0 {
		warnings = appendUniqueWarning(warnings, fmt.Sprintf("Automatically skipped %d autopay, bill-payment, or statement-credit row(s).", skippedPayments))
	}
	if skippedPending > 0 {
		warnings = appendUniqueWarning(warnings, fmt.Sprintf("Skipped %d pending transaction row(s); only cleared/posted transactions are imported.", skippedPending))
	}
	if skippedNonUSD > 0 {
		warnings = appendUniqueWarning(warnings, fmt.Sprintf("Skipped %d non-USD row(s); only USD transactions are supported.", skippedNonUSD))
	}
	if skippedInvalid > 0 {
		warnings = appendUniqueWarning(warnings, fmt.Sprintf("Skipped %d unrecognized or zero-amount row(s).", skippedInvalid))
	}
	if len(rows) == 0 {
		return ParseResult{}, ErrNoTransactions
	}

	return ParseResult{
		Source:          mapping.source,
		ParserMode:      ModeLocalCSV,
		Rows:            rows,
		Warnings:        warnings,
		SkippedPayments: skippedPayments,
	}, nil
}

type csvSkipReason uint8

const (
	csvSkipNone csvSkipReason = iota
	csvSkipPayment
	csvSkipNonUSD
	csvSkipPending
)

func isBlankCSVRecord(rec []string) bool {
	for _, f := range rec {
		if strings.TrimSpace(strings.TrimPrefix(f, "\xef\xbb\xbf")) != "" {
			return false
		}
	}
	return true
}

func normalizeHeader(raw string) string {
	s := strings.ToValidUTF8(strings.TrimPrefix(raw, "\xef\xbb\xbf"), "")
	return strings.ToLower(collapseSpaces(s))
}

func detectCSVFormat(header []string) (csvColumnMap, bool) {
	cols := make(map[string]int, len(header))
	for i, h := range header {
		key := normalizeHeader(h)
		if key == "" {
			continue
		}
		if _, exists := cols[key]; !exists {
			cols[key] = i
		}
	}

	has := func(name string) bool {
		_, ok := cols[name]
		return ok
	}

	// 1. Splitwise: Date, Description, Category, Cost, ...
	if has("date") && has("description") && has("cost") {
		return csvColumnMap{source: SourceSplitwise, cols: cols}, true
	}

	// 2. USAA: Date, Description, Original Description, Category, Amount, Status
	if has("original description") && has("date") && has("amount") {
		return csvColumnMap{source: SourceUSAA, cols: cols}, true
	}

	// 3. US Bank: Date, Transaction, Name, Memo, Amount
	if has("transaction") && has("name") && has("amount") && has("date") {
		return csvColumnMap{source: SourceUSBank, cols: cols}, true
	}

	// 4. Bilt: Transaction Date, Post/Posted Date, Description, Category, Type, Amount (or real export with Raw Merchant Name / Card Last 4 / Name on Card)
	if has("transaction date") && (has("post date") || has("posted date") || has("type") || has("card no.") || has("card last 4") || has("name on card") || has("raw merchant name")) && (has("amount") || (has("debit") && has("credit"))) {
		return csvColumnMap{source: SourceBilt, cols: cols}, true
	}

	// 5. Citi: Status, Date, Description, Debit, Credit (also matches Date, Description, Debit, Credit)
	if has("date") && has("description") && has("debit") && has("credit") {
		return csvColumnMap{source: SourceCiti, cols: cols}, true
	}

	// 6. Generic CSV: Date/Transaction Date + Description/Name/Merchant/Memo + Amount or Debit/Credit.
	hasDate := has("date") || has("transaction date") || has("posting date")
	hasDesc := has("description") || has("name") || has("merchant") || has("memo")
	hasAmt := has("amount") || (has("debit") && has("credit"))
	if hasDate && hasDesc && hasAmt {
		return csvColumnMap{source: SourceGeneric, cols: cols}, true
	}

	return csvColumnMap{}, false
}

func csvField(rec []string, cols map[string]int, names ...string) string {
	for _, name := range names {
		if idx, ok := cols[name]; ok && idx >= 0 && idx < len(rec) {
			val := strings.ToValidUTF8(strings.TrimSpace(strings.TrimPrefix(rec[idx], "\xef\xbb\xbf")), "")
			if val != "" {
				return val
			}
		}
	}
	return ""
}

func parseCSVRecord(m csvColumnMap, rec []string) (row ParsedRow, skipReason csvSkipReason, ok bool) {
	dateRaw := csvField(rec, m.cols, "date", "transaction date", "posting date")
	dateISO, validDate := parseStatementDate(dateRaw)
	if !validDate {
		return ParsedRow{}, csvSkipNone, false
	}

	if m.source == SourceCiti && strings.EqualFold(csvField(rec, m.cols, "status"), "pending") {
		return ParsedRow{}, csvSkipPending, false
	}

	var (
		desc, origDesc, category, txType string
		rawMerchant, usBankMCC           string
		metadata                         map[string]string
	)
	setMeta := func(k, v string) {
		if v == "" {
			return
		}
		v = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, v))
		if v == "" {
			return
		}
		if metadata == nil {
			metadata = make(map[string]string)
		}
		metadata[k] = v
	}

	switch m.source {
	case SourceUSBank:
		rawName := csvField(rec, m.cols, "name", "memo", "description")
		desc = cleanUSBankName(rawName)
		origDesc = rawName
		txType = csvField(rec, m.cols, "transaction")
		arn, mcc := parseUSBankMemo(csvField(rec, m.cols, "memo"))
		setMeta("arn", arn)
		if mcc != "" {
			usBankMCC = mcc
			setMeta("mcc", mcc)
		}
	case SourceSplitwise:
		desc = csvField(rec, m.cols, "description")
		category = csvField(rec, m.cols, "category")
		currency := strings.ToUpper(csvField(rec, m.cols, "currency"))
		if currency != "" && currency != "USD" {
			return ParsedRow{}, csvSkipNonUSD, false
		}
	case SourceBilt:
		desc = csvField(rec, m.cols, "description", "raw merchant name", "memo", "name")
		rawMerchant = csvField(rec, m.cols, "raw merchant name")
		origDesc = rawMerchant
		category = csvField(rec, m.cols, "category")
		txType = csvField(rec, m.cols, "type")
		setMeta("card_last4", truncateUTF8Bytes(collapseSpaces(csvField(rec, m.cols, "card last 4", "card no.")), 64))
		setMeta("card_name", truncateUTF8Bytes(collapseSpaces(csvField(rec, m.cols, "name on card")), 100))
	case SourceCiti:
		rawDesc := csvField(rec, m.cols, "description", "merchant", "name", "memo")
		var cardLast4 string
		desc, cardLast4 = cleanCitiDescription(rawDesc)
		origDesc = rawDesc
		category = csvField(rec, m.cols, "category")
		txType = csvField(rec, m.cols, "type", "transaction")
		setMeta("card_last4", cardLast4)
	case SourceUSAA:
		desc = csvField(rec, m.cols, "description", "original description")
		origDesc = csvField(rec, m.cols, "original description")
		category = csvField(rec, m.cols, "category")
	default:
		desc = csvField(rec, m.cols, "description", "merchant", "name", "memo")
		category = csvField(rec, m.cols, "category")
		txType = csvField(rec, m.cols, "type", "transaction")
	}

	desc = truncateRunes(collapseSpaces(desc), MaxDescriptionRunes)
	if desc == "" {
		return ParsedRow{}, csvSkipNone, false
	}

	if m.source == SourceBilt && rawMerchant != "" {
		normRaw := truncateRunes(collapseSpaces(rawMerchant), MaxDescriptionRunes)
		if normRaw != "" && !strings.EqualFold(normRaw, desc) {
			setMeta("raw_merchant_name", truncateUTF8Bytes(normRaw, 500))
		}
		rawMerchant = normRaw
	}

	if isAutopayOrPayment(desc, category, txType) || (origDesc != "" && isAutopayOrPayment(origDesc, category, txType)) {
		return ParsedRow{}, csvSkipPayment, false
	}

	var (
		amountMinor int64
		isRefund    bool
	)

	switch m.source {
	case SourceSplitwise:
		signed, _, hasAmt, err := parseAmountMinor(csvField(rec, m.cols, "cost"))
		if errors.Is(err, errNonUSDCurrency) {
			return ParsedRow{}, csvSkipNonUSD, false
		}
		if err != nil || !hasAmt || signed == 0 {
			return ParsedRow{}, csvSkipNone, false
		}
		if signed < 0 {
			amountMinor = -signed
			isRefund = true
		} else {
			amountMinor = signed
			isRefund = false
		}
	case SourceCiti:
		amt, ref, skip, valid := parseDebitCredit(rec, m.cols)
		if skip != csvSkipNone || !valid {
			return ParsedRow{}, skip, false
		}
		amountMinor = amt
		isRefund = ref
	default:
		_, hasDebit := m.cols["debit"]
		_, hasCredit := m.cols["credit"]
		if hasDebit && hasCredit && csvField(rec, m.cols, "amount") == "" {
			amt, ref, skip, valid := parseDebitCredit(rec, m.cols)
			if skip != csvSkipNone || !valid {
				return ParsedRow{}, skip, false
			}
			amountMinor = amt
			isRefund = ref
		} else {
			signed, isCreditMarker, hasAmt, err := parseAmountMinor(csvField(rec, m.cols, "amount"))
			if errors.Is(err, errNonUSDCurrency) {
				return ParsedRow{}, csvSkipNonUSD, false
			}
			if err != nil || !hasAmt || signed == 0 {
				return ParsedRow{}, csvSkipNone, false
			}
			_, hasTypeCol := m.cols["type"]
			_, hasRawMerchant := m.cols["raw merchant name"]
			_, hasCardLast4 := m.cols["card last 4"]
			_, hasNameOnCard := m.cols["name on card"]
			_, hasPostedDate := m.cols["posted date"]
			if m.source == SourceBilt && !hasTypeCol && (hasRawMerchant || hasCardLast4 || hasNameOnCard || hasPostedDate) {
				// Newer Bilt CSV exports have no Type column and use positive amounts
				// for charges and negative amounts for refunds/credits/payments.
				if signed < 0 {
					amountMinor = -signed
					isRefund = true
				} else {
					amountMinor = signed
					isRefund = false
				}
			} else if signed < 0 {
				amountMinor = -signed
				isRefund = false
			} else {
				amountMinor = signed
				isRefund = true
			}
			// Explicit bank type columns override ambiguous positive amounts.
			upperType := strings.ToUpper(txType)
			if isCreditMarker || upperType == "CREDIT" || upperType == "RETURN" || upperType == "REFUND" {
				isRefund = true
			} else if upperType == "DEBIT" || upperType == "SALE" || upperType == "PURCHASE" {
				isRefund = false
			}
		}
	}

	if amountMinor <= 0 {
		return ParsedRow{}, csvSkipNone, false
	}

	var (
		tags         []string
		categoryHint string
	)
	if category != "" {
		lowCat := strings.ToLower(strings.TrimSpace(category))
		if lowCat != "general" && lowCat != "payment" && lowCat != "payments" {
			categoryHint = truncateRunes(collapseSpaces(category), 40)
			if m.source == SourceSplitwise && lowCat != "other" {
				tags = normalizeParserTags([]string{category})
			}
		}
	}
	if categoryHint == "" {
		switch m.source {
		case SourceBilt:
			if rawMerchant != "" {
				if descCat, _ := ledger.SuggestCategory(desc, nil, nil, nil); descCat == ledger.DefaultFallbackCategory {
					if rawCat, _ := ledger.SuggestCategory(rawMerchant, nil, nil, nil); rawCat != ledger.DefaultFallbackCategory {
						categoryHint = rawCat
					}
				}
			}
		case SourceUSBank:
			if usBankMCC != "" {
				if mccCat, ok := usBankMCCCategories[usBankMCC]; ok {
					if descCat, _ := ledger.SuggestCategory(desc, nil, nil, nil); descCat == ledger.DefaultFallbackCategory {
						categoryHint = mccCat
					}
				}
			}
		}
	}

	return ParsedRow{
		Date:          dateISO,
		Description:   desc,
		AmountMinor:   amountMinor,
		IsRefund:      isRefund,
		Metadata:      metadata,
		CategoryHint:  categoryHint,
		SuggestedTags: tags,
	}, csvSkipNone, true
}

func parseDebitCredit(rec []string, cols map[string]int) (amountMinor int64, isRefund bool, skip csvSkipReason, ok bool) {
	debitRaw := csvField(rec, cols, "debit")
	creditRaw := csvField(rec, cols, "credit")

	if debitRaw != "" {
		signed, _, has, err := parseAmountMinor(debitRaw)
		if errors.Is(err, errNonUSDCurrency) {
			return 0, false, csvSkipNonUSD, false
		}
		if err != nil {
			return 0, false, csvSkipNone, false
		}
		if has && signed != 0 {
			if signed < 0 {
				return -signed, true, csvSkipNone, true
			}
			return signed, false, csvSkipNone, true
		}
	}
	if creditRaw != "" {
		signed, _, has, err := parseAmountMinor(creditRaw)
		if errors.Is(err, errNonUSDCurrency) {
			return 0, false, csvSkipNonUSD, false
		}
		if err != nil {
			return 0, false, csvSkipNone, false
		}
		if has && signed != 0 {
			if signed < 0 {
				return -signed, true, csvSkipNone, true
			}
			return signed, true, csvSkipNone, true
		}
	}
	return 0, false, csvSkipNone, false
}

var (
	citiNullCardRe     = regexp.MustCompile(`(?i)\s+null\s+x+(\d{4})\s*$`)
	usBankPhoneStateRe = regexp.MustCompile(`\s+(?:\+?1[-.\s])?(?:\(\d{3}\)[-.\s]?|\d{3}[-.\s])\d{3}[-.\s]\d{4}\s+([A-Z]{2})\s*$`)
	usBankPhoneRe      = regexp.MustCompile(`\s+(?:\+?1[-.\s])?(?:\(\d{3}\)[-.\s]?|\d{3}[-.\s])\d{3}[-.\s]\d{4}\b`)
	multiSpaceStateRe  = regexp.MustCompile(`\s{2,}([A-Z]{2})\s*$`)
	trailStateRe       = regexp.MustCompile(`\s+([A-Z]{2})\s*$`)
)

var usStateCodes = map[string]bool{
	"AL": true, "AK": true, "AZ": true, "AR": true, "CA": true, "CO": true,
	"CT": true, "DE": true, "DC": true, "FL": true, "GA": true, "HI": true,
	"ID": true, "IL": true, "IN": true, "IA": true, "KS": true, "KY": true,
	"LA": true, "ME": true, "MD": true, "MA": true, "MI": true, "MN": true,
	"MS": true, "MO": true, "MT": true, "NE": true, "NV": true, "NH": true,
	"NJ": true, "NM": true, "NY": true, "NC": true, "ND": true, "OH": true,
	"OK": true, "OR": true, "PA": true, "RI": true, "SC": true, "SD": true,
	"TN": true, "TX": true, "UT": true, "VT": true, "VA": true, "WA": true,
	"WV": true, "WI": true, "WY": true,
}

// ambiguousStateCodes collide with common merchant suffixes/words (e.g. "ACME CO")
// and are only stripped when preceded by extra column padding or a phone number.
var ambiguousStateCodes = map[string]bool{
	"CO": true, "ID": true, "IN": true, "ME": true, "OK": true, "OR": true,
}

var prepositionsBeforeState = map[string]bool{
	"OF": true, "FOR": true, "TO": true, "AT": true, "IN": true, "BY": true,
	"AND": true, "THE": true, "&": true,
}

// usBankMCCCategories maps common household ISO 18245 MCC codes to canonical
// SplitLedger starter category names (see internal/ledger/categories.go).
var usBankMCCCategories = map[string]string{
	// Utilities
	"4812": "Utilities",
	"4814": "Utilities",
	"4816": "Utilities",
	"4899": "Utilities",
	"4900": "Utilities",
	// Groceries
	"5300": "Groceries", // Wholesale clubs (e.g. Costco)
	"5411": "Groceries",
	"5422": "Groceries",
	"5441": "Groceries",
	"5451": "Groceries",
	"5462": "Groceries",
	"5499": "Groceries",
	// Dining
	"5811": "Dining",
	"5812": "Dining",
	"5813": "Dining", // Bars, pubs, breweries
	"5814": "Dining",
	// Entertainment
	"7829": "Entertainment",
	"7832": "Entertainment",
	"7841": "Entertainment",
	"7911": "Entertainment",
	"7922": "Entertainment",
	"7929": "Entertainment",
	"7932": "Entertainment",
	"7933": "Entertainment",
	"7941": "Entertainment",
	"7991": "Entertainment",
	"7992": "Entertainment",
	"7993": "Entertainment",
	"7994": "Entertainment",
	"7996": "Entertainment",
	"7998": "Entertainment",
	"7999": "Entertainment",
	// Transport
	"4111": "Transport",
	"4112": "Transport",
	"4121": "Transport",
	"4131": "Transport",
	"4784": "Transport",
	"5541": "Transport",
	"5542": "Transport",
	"7512": "Transport",
	"7523": "Transport",
	"7538": "Transport",
	"7542": "Transport",
	// Travel
	"4511": "Travel",
	"4722": "Travel",
	"7011": "Travel",
	// Health
	"5912": "Health",
	"8011": "Health",
	"8021": "Health",
	"8031": "Health",
	"8041": "Health",
	"8042": "Health",
	"8043": "Health",
	"8049": "Health",
	"8062": "Health",
	"8071": "Health",
	"8099": "Health",
	// Household
	"5200": "Household",
	"5211": "Household",
	"5231": "Household",
	"5251": "Household",
	"5261": "Household",
	"5712": "Household",
	"5719": "Household",
	"7210": "Household",
	"7216": "Household",
	"7349": "Household",
	"7699": "Household",
	// Housing
	"6513": "Housing",
	// Shopping
	"5310": "Shopping",
	"5311": "Shopping",
	"5331": "Shopping",
	"5399": "Shopping",
	"5651": "Shopping",
	"5661": "Shopping",
	"5691": "Shopping",
	"5732": "Shopping",
	"5734": "Shopping",
	"5941": "Shopping",
	"5942": "Shopping",
	"5945": "Shopping",
	"5977": "Shopping",
	"5999": "Shopping",
}

func cleanCitiDescription(raw string) (cleaned, cardLast4 string) {
	loc := citiNullCardRe.FindStringSubmatchIndex(raw)
	if loc == nil {
		return raw, ""
	}
	last4 := raw[loc[2]:loc[3]]
	prefix := strings.TrimSpace(raw[:loc[0]])
	if prefix == "" {
		return raw, last4
	}
	return prefix, last4
}

func cleanUSBankName(raw string) string {
	s := strings.TrimRight(raw, " \t")
	if s == "" {
		return raw
	}

	// Strip trailing "<phone> <STATE>" together so ambiguous state codes (e.g. CO)
	// are removed only when directly following a phone number.
	if loc := usBankPhoneStateRe.FindStringSubmatchIndex(s); loc != nil {
		code := s[loc[2]:loc[3]]
		prefix := strings.TrimRight(s[:loc[0]], " \t")
		if usStateCodes[code] && len(strings.TrimSpace(prefix)) >= 2 {
			s = prefix
		}
	}

	// Strip any remaining embedded or trailing phone numbers.
	if cleaned := usBankPhoneRe.ReplaceAllString(s, " "); strings.TrimSpace(cleaned) != "" {
		s = strings.TrimRight(cleaned, " \t")
	}

	// Strip trailing 2-letter uppercase US state code.
	if loc := multiSpaceStateRe.FindStringSubmatchIndex(s); loc != nil {
		code := s[loc[2]:loc[3]]
		prefix := strings.TrimSpace(s[:loc[0]])
		if usStateCodes[code] && len(prefix) >= 2 && !endsWithPreposition(prefix) {
			s = prefix
		}
	} else if loc := trailStateRe.FindStringSubmatchIndex(s); loc != nil {
		code := s[loc[2]:loc[3]]
		prefix := strings.TrimSpace(s[:loc[0]])
		if usStateCodes[code] && !ambiguousStateCodes[code] && len(prefix) >= 2 && !endsWithPreposition(prefix) {
			s = prefix
		}
	}

	if strings.TrimSpace(s) == "" {
		return raw
	}
	return s
}

func endsWithPreposition(prefix string) bool {
	fields := strings.Fields(prefix)
	if len(fields) == 0 {
		return false
	}
	return prepositionsBeforeState[strings.ToUpper(fields[len(fields)-1])]
}

// parseUSBankMemo extracts a card-network ARN (20-26 ASCII digits) and an optional
// normalized 4-digit MCC (ignoring internal bank placeholders below 0700 such as
// 00300/00263) from US Bank's semicolon-delimited Memo column.
func parseUSBankMemo(memo string) (arn, mcc string) {
	if !strings.Contains(memo, ";") {
		return "", ""
	}
	parts := strings.Split(memo, ";")
	for i, raw := range parts {
		p := strings.TrimSpace(raw)
		if p == "" || !isAllASCIIDigits(p) {
			continue
		}
		if arn == "" && len(p) >= 20 && len(p) <= 26 {
			arn = p
			continue
		}
		if mcc == "" && i == 1 && (len(p) == 4 || len(p) == 5) {
			n, err := strconv.Atoi(p)
			if err == nil && n >= 700 && n <= 9999 {
				mcc = fmt.Sprintf("%04d", n)
			}
		}
	}
	return arn, mcc
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
