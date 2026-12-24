package statement

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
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
		warnings = appendUniqueWarning(warnings, fmt.Sprintf("Automatically skipped %d autopay or bill-payment row(s).", skippedPayments))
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

	// 4. Bilt: Transaction Date, Post/Posted Date, Description, Category, Type, Amount (or Debit/Credit)
	if has("transaction date") && (has("post date") || has("posted date") || has("type") || has("card no.")) && (has("amount") || (has("debit") && has("credit"))) {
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

	var desc, origDesc, category, txType string
	switch m.source {
	case SourceUSBank:
		desc = csvField(rec, m.cols, "name", "memo", "description")
		txType = csvField(rec, m.cols, "transaction")
	case SourceSplitwise:
		desc = csvField(rec, m.cols, "description")
		category = csvField(rec, m.cols, "category")
		currency := strings.ToUpper(csvField(rec, m.cols, "currency"))
		if currency != "" && currency != "USD" {
			return ParsedRow{}, csvSkipNonUSD, false
		}
	case SourceBilt:
		desc = csvField(rec, m.cols, "description", "memo", "name")
		category = csvField(rec, m.cols, "category")
		txType = csvField(rec, m.cols, "type")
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
			if signed < 0 {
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

	return ParsedRow{
		Date:          dateISO,
		Description:   desc,
		AmountMinor:   amountMinor,
		IsRefund:      isRefund,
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
