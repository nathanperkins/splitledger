package statement

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/genai"
	"google.golang.org/genai/interactions/models/interactions"
	"google.golang.org/genai/interactions/models/operations"
)

const (
	pdfExtractTimeout             = 25 * time.Second
	maxPDFStreams                 = 256
	maxPDFDecompressedStreamBytes = 4 << 20  // 4 MiB per stream
	maxPDFTotalDecompressedBytes  = 16 << 20 // 16 MiB total decompressed bytes
	maxPDFTextLines               = 5000
	pdfHeaderScanLimit            = 1024
)

// PDFParseRequest configures zero-retention PDF statement parsing.
type PDFParseRequest struct {
	Data        []byte
	Filename    string
	AllowGemini bool
	Extractor   PDFExtractor
}

// IsPDFBytes reports whether data contains the %PDF- magic header within the first 1024 bytes.
func IsPDFBytes(data []byte) bool {
	if len(data) < 5 {
		return false
	}
	head := data
	if len(head) > pdfHeaderScanLimit {
		head = head[:pdfHeaderScanLimit]
	}
	return bytes.Contains(head, []byte("%PDF-"))
}

// ValidatePDFSafety verifies data has a %PDF- header, an %%EOF trailer, and does not trigger stream
// decompression bomb limits. Used by both PDF statement imports and PDF receipt scans.
func ValidatePDFSafety(data []byte) error {
	if !IsPDFBytes(data) {
		return ErrInvalidPDF
	}
	tail := data
	if len(tail) > 2048 {
		tail = tail[len(tail)-2048:]
	}
	if !bytes.Contains(tail, []byte("%%EOF")) {
		return fmt.Errorf("%w: missing %%EOF trailer", ErrInvalidPDF)
	}
	if err := validatePDFStreamSafety(data); err != nil {
		return err
	}
	return nil
}

func decodePDFNameEscapes(raw []byte) []byte {
	if !bytes.ContainsRune(raw, '#') {
		return raw
	}
	out := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '#' && i+2 < len(raw) {
			if decoded, err := hex.DecodeString(string(raw[i+1 : i+3])); err == nil && len(decoded) == 1 {
				out = append(out, decoded[0])
				i += 2
				continue
			}
		}
		out = append(out, raw[i])
	}
	return out
}

func extractEnclosingPDFDict(before []byte) []byte {
	const maxLookback = 4096
	if len(before) > maxLookback {
		before = before[len(before)-maxLookback:]
	}
	// Walk backwards from endstream/stream marker matching nested << >> delimiters.
	end := bytes.LastIndex(before, []byte(">>"))
	if end < 0 {
		return before
	}
	depth := 1
	i := end - 2
	for i >= 0 {
		if i > 0 && before[i] == '>' && before[i-1] == '>' {
			depth++
			i -= 2
			continue
		}
		if i > 0 && before[i] == '<' && before[i-1] == '<' {
			depth--
			if depth == 0 {
				return before[i-1 : end+2]
			}
			i -= 2
			continue
		}
		i--
	}
	return before[:end+2]
}

func dictHasFlateFilter(dict []byte) bool {
	decoded := decodePDFNameEscapes(dict)
	for _, token := range [][]byte{
		[]byte("/FlateDecode"),
		[]byte("/Fl "),
		[]byte("/Fl\t"),
		[]byte("/Fl\r"),
		[]byte("/Fl\n"),
		[]byte("/Fl/"),
		[]byte("/Fl]"),
		[]byte("/Fl>"),
		[]byte("/Fl<"),
	} {
		if bytes.Contains(decoded, token) {
			return true
		}
	}
	return false
}

func validatePDFStreamSafety(data []byte) error {
	var totalDecompressed int64
	streams := 0
	pos := 0
	for {
		rel := bytes.Index(data[pos:], []byte("stream"))
		if rel < 0 {
			break
		}
		sStart := pos + rel
		// Require delimiter before "stream" so words like "endstream" or "upstream" are ignored.
		if sStart > 0 && isPDFNameOrWordByte(data[sStart-1]) {
			pos = sStart + 6
			continue
		}
		payloadStart := sStart + 6
		if payloadStart < len(data) && data[payloadStart] == '\r' {
			payloadStart++
		}
		if payloadStart < len(data) && data[payloadStart] == '\n' {
			payloadStart++
		}
		endRel := bytes.Index(data[payloadStart:], []byte("endstream"))
		if endRel < 0 {
			break
		}
		rawStream := bytes.TrimRight(data[payloadStart:payloadStart+endRel], "\r\n")
		pos = payloadStart + endRel + len("endstream")

		streams++
		if streams > maxPDFStreams {
			return fmt.Errorf("%w: PDF exceeded safe stream count limit", ErrInvalidPDF)
		}

		dict := extractEnclosingPDFDict(data[:sStart])
		if !dictHasFlateFilter(dict) {
			continue
		}
		zr, err := zlib.NewReader(bytes.NewReader(rawStream))
		if err != nil {
			continue
		}
		remaining := maxPDFTotalDecompressedBytes - totalDecompressed
		limit := int64(maxPDFDecompressedStreamBytes)
		if remaining < limit {
			limit = remaining
		}
		n, copyErr := io.Copy(io.Discard, io.LimitReader(zr, limit+1))
		_ = zr.Close()
		if n > limit || (copyErr != nil && !errors.Is(copyErr, io.EOF) && !errors.Is(copyErr, io.ErrUnexpectedEOF)) {
			if n > limit {
				return fmt.Errorf("%w: PDF stream exceeded safe decompression limits", ErrInvalidPDF)
			}
			continue
		}
		totalDecompressed += n
		if totalDecompressed > maxPDFTotalDecompressedBytes {
			return fmt.Errorf("%w: PDF stream exceeded safe decompression limits", ErrInvalidPDF)
		}
	}
	return nil
}

func isPDFNameOrWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// ParsePDF attempts pure-Go local text extraction first. When local extraction yields
// zero valid transactions and req.AllowGemini is true (the API default), it invokes
// req.Extractor transiently in memory. Never touches disk or logs raw PDF bytes.
func ParsePDF(ctx context.Context, req PDFParseRequest) (ParseResult, error) {
	if !IsPDFBytes(req.Data) {
		return ParseResult{}, ErrInvalidPDF
	}

	localRes, bombDetected := parseLocalPDF(req.Data)
	// Never forward a decompression bomb to Gemini.
	if bombDetected {
		return ParseResult{}, fmt.Errorf("%w: PDF stream exceeded safe decompression limits", ErrInvalidPDF)
	}
	if len(localRes.Rows) > 0 {
		return localRes, nil
	}

	if !req.AllowGemini {
		return ParseResult{}, ErrPDFLocalExtractionFailed
	}

	extractor := req.Extractor
	if extractor == nil {
		extractor = NewGeminiPDFExtractor("", "")
	}
	return extractor.Extract(ctx, PDFExtractRequest{
		Data:     req.Data,
		Filename: req.Filename,
	})
}

func parseLocalPDF(data []byte) (ParseResult, bool) {
	lines, bombDetected, truncated := extractPDFTextLines(data)
	rows := make([]ParsedRow, 0, 32)
	skippedPayments := 0
	var warnings []string

	for _, line := range lines {
		row, skipPayment, ok := parsePDFTextLine(line)
		if skipPayment {
			skippedPayments++
			continue
		}
		if !ok {
			continue
		}
		if len(rows) >= MaxParsedRows {
			warnings = appendUniqueWarning(warnings, fmt.Sprintf("Truncated imported statement rows to maximum of %d entries.", MaxParsedRows))
			break
		}
		rows = append(rows, row)
	}

	if truncated {
		warnings = appendUniqueWarning(warnings, "PDF exceeded local stream or line scan limits; some pages may have been skipped.")
	}
	if skippedPayments > 0 {
		warnings = appendUniqueWarning(warnings, fmt.Sprintf("Automatically skipped %d autopay or bill-payment row(s).", skippedPayments))
	}
	if len(rows) == 0 {
		return ParseResult{Source: SourcePDF, ParserMode: ModeLocalPDF}, bombDetected
	}
	return ParseResult{
		Source:          SourcePDF,
		ParserMode:      ModeLocalPDF,
		Rows:            rows,
		Warnings:        warnings,
		SkippedPayments: skippedPayments,
	}, bombDetected
}

func extractPDFTextLines(data []byte) (lines []string, bombDetected bool, truncated bool) {
	var (
		offset            int
		streamCount       int
		totalDecompressed int
	)

	streamMarker := []byte("stream")
	endStreamMarker := []byte("endstream")

	for offset < len(data) {
		if streamCount >= maxPDFStreams || len(lines) >= maxPDFTextLines {
			truncated = true
			break
		}
		if totalDecompressed >= maxPDFTotalDecompressedBytes {
			bombDetected = true
			break
		}
		rel := bytes.Index(data[offset:], streamMarker)
		if rel < 0 {
			break
		}
		pos := offset + rel
		// Ensure "stream" is a standalone keyword (not "endstream" or part of an identifier).
		if pos > 0 && isPDFTokenByte(data[pos-1]) {
			offset = pos + len(streamMarker)
			continue
		}
		after := pos + len(streamMarker)
		if after >= len(data) {
			break
		}
		// PDF spec requires EOL (\r\n or \n) immediately after "stream".
		var payloadStart int
		if data[after] == '\r' && after+1 < len(data) && data[after+1] == '\n' {
			payloadStart = after + 2
		} else if data[after] == '\n' || data[after] == '\r' {
			payloadStart = after + 1
		} else {
			offset = after
			continue
		}

		endRel := bytes.Index(data[payloadStart:], endStreamMarker)
		if endRel < 0 {
			break
		}
		payloadEnd := payloadStart + endRel
		offset = payloadEnd + len(endStreamMarker)

		// Trim single EOL before endstream.
		if payloadEnd > payloadStart && data[payloadEnd-1] == '\n' {
			payloadEnd--
			if payloadEnd > payloadStart && data[payloadEnd-1] == '\r' {
				payloadEnd--
			}
		} else if payloadEnd > payloadStart && data[payloadEnd-1] == '\r' {
			payloadEnd--
		}

		streamCount++
		rawStream := data[payloadStart:payloadEnd]

		dictStart := max(0, pos-512)
		dict := data[dictStart:pos]
		if idx := bytes.LastIndex(dict, []byte("<<")); idx >= 0 {
			dict = dict[idx:]
		}
		if bytes.Contains(dict, []byte("/Subtype /Image")) || bytes.Contains(dict, []byte("/Subtype/Image")) {
			continue
		}

		isFlate := bytes.Contains(dict, []byte("/FlateDecode")) || bytes.Contains(dict, []byte("/Fl ")) || bytes.Contains(dict, []byte("/Fl]")) || bytes.Contains(dict, []byte("/Fl/"))

		var content []byte
		if isFlate {
			remaining := maxPDFTotalDecompressedBytes - totalDecompressed
			capBytes := min(maxPDFDecompressedStreamBytes, remaining)
			if capBytes <= 0 {
				bombDetected = true
				break
			}
			decompressed, exceeded, err := inflateBounded(rawStream, capBytes)
			if exceeded {
				bombDetected = true
				break
			}
			if err != nil {
				continue
			}
			totalDecompressed += len(decompressed)
			content = decompressed
		} else {
			if len(rawStream) > maxPDFTotalDecompressedBytes-totalDecompressed {
				bombDetected = true
				break
			}
			totalDecompressed += len(rawStream)
			content = rawStream
		}

		streamLines := extractTextOperators(content, maxPDFTextLines-len(lines))
		lines = append(lines, streamLines...)
	}

	return lines, bombDetected, truncated
}

func isPDFTokenByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func inflateBounded(raw []byte, maxBytes int) (out []byte, exceeded bool, err error) {
	zr, err := zlib.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = zr.Close() }()

	buf, err := io.ReadAll(io.LimitReader(zr, int64(maxBytes)+1))
	if err != nil {
		return nil, false, err
	}
	if len(buf) > maxBytes {
		return nil, true, nil
	}
	return buf, false, nil
}

// extractTextOperators scans a PDF content stream for Tj, TJ, ', and " text showing operators
// while tracking line breaks on Td, TD, T*, Tm, ', ", and ET.
func extractTextOperators(stream []byte, maxLines int) []string {
	var (
		lines       []string
		cur         strings.Builder
		lastOperand string
		inArray     bool
		arrParts    strings.Builder
		i           int
	)

	flushLine := func() {
		if len(lines) >= maxLines {
			cur.Reset()
			return
		}
		if s := collapseSpaces(cur.String()); s != "" {
			lines = append(lines, s)
		}
		cur.Reset()
	}

	for i < len(stream) && len(lines) < maxLines {
		b := stream[i]
		switch {
		case isPDFWhitespace(b):
			i++
		case b == '%':
			// Comment to end of line.
			for i < len(stream) && stream[i] != '\n' && stream[i] != '\r' {
				i++
			}
		case b == '(':
			decoded, next := readPDFLiteralString(stream, i)
			i = next
			if inArray {
				arrParts.WriteString(decoded)
			} else {
				lastOperand = decoded
			}
		case b == '<':
			if i+1 < len(stream) && stream[i+1] == '<' {
				i += 2
				continue
			}
			decoded, next := readPDFHexString(stream, i)
			i = next
			if inArray {
				arrParts.WriteString(decoded)
			} else {
				lastOperand = decoded
			}
		case b == '>':
			if i+1 < len(stream) && stream[i+1] == '>' {
				i += 2
			} else {
				i++
			}
		case b == '[':
			inArray = true
			arrParts.Reset()
			i++
		case b == ']':
			inArray = false
			lastOperand = arrParts.String()
			arrParts.Reset()
			i++
		case b == '-' || b == '+' || (b >= '0' && b <= '9') || b == '.':
			start := i
			i++
			for i < len(stream) && ((stream[i] >= '0' && stream[i] <= '9') || stream[i] == '.') {
				i++
			}
			if inArray {
				if adj, err := strconv.ParseFloat(string(stream[start:i]), 64); err == nil && adj < -100 {
					arrParts.WriteByte(' ')
				}
			}
		case b == '\'' || b == '"':
			flushLine()
			if lastOperand != "" {
				cur.WriteString(lastOperand)
				lastOperand = ""
			}
			i++
		case b == '/':
			// PDF name token.
			i++
			for i < len(stream) && !isPDFWhitespace(stream[i]) && !isPDFDelimiter(stream[i]) {
				i++
			}
		default:
			start := i
			for i < len(stream) && !isPDFWhitespace(stream[i]) && !isPDFDelimiter(stream[i]) {
				i++
			}
			if i == start {
				i++
				continue
			}
			op := string(stream[start:i])
			switch op {
			case "Tj", "TJ":
				if lastOperand != "" {
					if cur.Len() > 0 && !strings.HasSuffix(cur.String(), " ") && !strings.HasPrefix(lastOperand, " ") {
						cur.WriteByte(' ')
					}
					cur.WriteString(lastOperand)
					lastOperand = ""
				}
			case "T*", "Td", "TD", "Tm", "ET":
				flushLine()
				lastOperand = ""
			}
		}
	}
	flushLine()
	return lines
}

func isPDFWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '\f' || b == 0
}

func isPDFDelimiter(b byte) bool {
	return b == '(' || b == ')' || b == '<' || b == '>' || b == '[' || b == ']' || b == '{' || b == '}' || b == '/' || b == '%'
}

func readPDFLiteralString(data []byte, start int) (string, int) {
	var out bytes.Buffer
	depth := 1
	i := start + 1
	for i < len(data) && depth > 0 {
		b := data[i]
		if b == '\\' && i+1 < len(data) {
			i++
			switch data[i] {
			case 'n':
				out.WriteByte('\n')
			case 'r':
				out.WriteByte('\r')
			case 't':
				out.WriteByte('\t')
			case 'b':
				out.WriteByte('\b')
			case 'f':
				out.WriteByte('\f')
			case '(', ')', '\\':
				out.WriteByte(data[i])
			case '\r':
				if i+1 < len(data) && data[i+1] == '\n' {
					i++
				}
			case '\n':
				// Line continuation.
			default:
				if data[i] >= '0' && data[i] <= '7' {
					oct := int(data[i] - '0')
					for k := 0; k < 2 && i+1 < len(data) && data[i+1] >= '0' && data[i+1] <= '7'; k++ {
						i++
						oct = oct*8 + int(data[i]-'0')
					}
					if oct >= 0x20 && oct <= 0x7e {
						out.WriteByte(byte(oct))
					} else if oct == '\t' || oct == ' ' {
						out.WriteByte(' ')
					}
				} else {
					out.WriteByte(data[i])
				}
			}
			i++
			continue
		}
		if b == '(' {
			depth++
			out.WriteByte(b)
			i++
			continue
		}
		if b == ')' {
			depth--
			if depth > 0 {
				out.WriteByte(b)
			}
			i++
			continue
		}
		out.WriteByte(b)
		i++
	}
	return out.String(), i
}

func readPDFHexString(data []byte, start int) (string, int) {
	var hexDigits []byte
	i := start + 1
	for i < len(data) && data[i] != '>' {
		b := data[i]
		if !isPDFWhitespace(b) {
			hexDigits = append(hexDigits, b)
		}
		i++
	}
	if i < len(data) && data[i] == '>' {
		i++
	}
	if len(hexDigits)%2 == 1 {
		hexDigits = append(hexDigits, '0')
	}
	decoded, err := hex.DecodeString(string(hexDigits))
	if err != nil {
		return "", i
	}
	// Basic UTF-16BE BOM handling if present.
	if len(decoded) >= 2 && decoded[0] == 0xfe && decoded[1] == 0xff {
		var out strings.Builder
		for j := 2; j+1 < len(decoded); j += 2 {
			r := rune(decoded[j])<<8 | rune(decoded[j+1])
			if r != 0 {
				out.WriteRune(r)
			}
		}
		return out.String(), i
	}
	return string(decoded), i
}

// Matches "YYYY-MM-DD DESCRIPTION AMOUNT" or "MM/DD/YYYY DESCRIPTION AMOUNT [CR|DB]".
var pdfTransactionLineRe = regexp.MustCompile(
	`^(\d{4}[-/]\d{2}[-/]\d{2}|\d{1,2}/\d{1,2}/\d{2,4})\s+(.+?)\s+(\(?[-+]?\s*(?:\$|USD\s*)?[\d,]+\.\d{2}[-+]?\)?(?:\s*(?:CR|DB|DR))?)$`,
)

// On credit card / bank PDF statements, purchases appear positive and refunds/credits
// appear negative, parenthesized, or suffixed with CR.
func parsePDFTextLine(line string) (row ParsedRow, skipPayment bool, ok bool) {
	m := pdfTransactionLineRe.FindStringSubmatch(collapseSpaces(line))
	if m == nil {
		return ParsedRow{}, false, false
	}
	dateISO, validDate := parseStatementDate(m[1])
	if !validDate {
		return ParsedRow{}, false, false
	}
	desc := truncateRunes(collapseSpaces(m[2]), MaxDescriptionRunes)
	if desc == "" {
		return ParsedRow{}, false, false
	}
	if isAutopayOrPayment(desc, "", "") {
		return ParsedRow{}, true, false
	}

	signed, isCreditMarker, hasAmt, err := parseAmountMinor(m[3])
	if err != nil || !hasAmt || signed == 0 {
		return ParsedRow{}, false, false
	}
	if signed < 0 {
		return ParsedRow{
			Date:        dateISO,
			Description: desc,
			AmountMinor: -signed,
			IsRefund:    true,
		}, false, true
	}
	return ParsedRow{
		Date:        dateISO,
		Description: desc,
		AmountMinor: signed,
		IsRefund:    isCreditMarker,
	}, false, true
}

type pdfGenerateFunc func(ctx context.Context, model string, req PDFExtractRequest) ([]byte, error)

// GeminiPDFExtractor extracts transactions from PDF statement bytes strictly in memory using
// Gemini (defaulting to gemini-3.5-flash-lite) or offline deterministic mock mode when
// GEMINI_API_KEY is unset.
type GeminiPDFExtractor struct {
	apiKey string
	model  string

	mu         sync.Mutex
	client     *genai.Client
	generateFn pdfGenerateFunc
	nowFn      func() time.Time
}

// NewGeminiPDFExtractor creates a GeminiPDFExtractor. When apiKey is blank, deterministic offline
// mock extraction is used. When model is blank, DefaultModel ("gemini-3.5-flash-lite") is used.
func NewGeminiPDFExtractor(apiKey, model string) *GeminiPDFExtractor {
	cleanModel := strings.TrimSpace(model)
	if cleanModel == "" {
		cleanModel = DefaultModel
	}
	return &GeminiPDFExtractor{
		apiKey: strings.TrimSpace(apiKey),
		model:  cleanModel,
		nowFn:  func() time.Time { return time.Now().UTC() },
	}
}

// Model returns the configured Gemini model name.
func (e *GeminiPDFExtractor) Model() string {
	if e == nil || e.model == "" {
		return DefaultModel
	}
	return e.model
}

// Mode returns ModeGeminiPDF when an API key is configured, or ModeMockPDF otherwise.
func (e *GeminiPDFExtractor) Mode() string {
	if e == nil || e.apiKey == "" {
		return ModeMockPDF
	}
	return ModeGeminiPDF
}

// Extract invokes Gemini transiently in memory (with a 25s timeout and typed JSON schema)
// or returns deterministic offline mock rows when GEMINI_API_KEY is unset.
func (e *GeminiPDFExtractor) Extract(ctx context.Context, req PDFExtractRequest) (ParseResult, error) {
	if e == nil || (e.apiKey == "" && e.generateFn == nil) {
		now := time.Now().UTC()
		if e != nil && e.nowFn != nil {
			now = e.nowFn()
		}
		return mockPDFExtract(now), nil
	}

	extractCtx, cancel := context.WithTimeout(ctx, pdfExtractTimeout)
	defer cancel()

	var (
		raw []byte
		err error
	)
	if e.generateFn != nil {
		raw, err = e.generateFn(extractCtx, e.Model(), req)
	} else {
		raw, err = e.callGemini(extractCtx, req)
	}
	if err != nil {
		return ParseResult{}, err
	}

	res, err := sanitizeGeminiPDFJSON(raw)
	if err != nil {
		return ParseResult{}, err
	}
	return res, nil
}

func (e *GeminiPDFExtractor) getClient() (*genai.Client, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.client != nil {
		return e.client, nil
	}
	// Use context.Background() so a canceled request never poisons the cached client.
	cfg := &genai.ClientConfig{
		APIKey:  e.apiKey,
		Backend: genai.BackendGeminiAPI,
	}
	if strings.TrimSpace(os.Getenv("GOOGLE_GENAI_API_VERSION")) == "" {
		cfg.HTTPOptions = genai.HTTPOptions{APIVersion: DefaultAPIVersion}
	}
	client, err := genai.NewClient(context.Background(), cfg)
	if err != nil {
		return nil, fmt.Errorf("create gemini client: %w", err)
	}
	e.client = client
	return client, nil
}

func statementPDFResponseSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"transactions": map[string]any{
				"type":        "array",
				"description": "Candidate purchases and merchant refunds/credits extracted from the statement. Exclude credit-card autopay and bill-payment rows.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"date": map[string]any{
							"type":        "string",
							"description": "Transaction date formatted as YYYY-MM-DD.",
						},
						"description": map[string]any{
							"type":        "string",
							"description": "Merchant or transaction description.",
						},
						"amount_minor": map[string]any{
							"type":        "integer",
							"minimum":     1,
							"description": "Positive transaction amount in integer USD cents.",
						},
						"is_refund": map[string]any{
							"type":        "boolean",
							"description": "True for merchant refunds or credits, false for purchases.",
						},
						"suggested_tags": map[string]any{
							"type":        "array",
							"description": "0 to 3 concise lowercase category tags.",
							"items":       map[string]any{"type": "string"},
						},
					},
					"required": []string{"date", "description", "amount_minor", "is_refund"},
				},
			},
			"warnings": map[string]any{
				"type":        "array",
				"description": "Optional extraction warnings.",
				"items":       map[string]any{"type": "string"},
			},
		},
		"required": []string{"transactions"},
	}
}

func buildStatementPDFInteractionRequest(model string, req PDFExtractRequest) operations.CreateInteractionRequest {
	prompt := "Extract every purchase and merchant refund/credit transaction from this bank or credit card statement PDF. Return date (YYYY-MM-DD), description, positive integer amount_minor (USD cents), is_refund (true for merchant returns/credits, false for purchases), and optional concise lowercase suggested_tags. Skip autopay, online payment, and bill-payment rows."
	encoded := base64.StdEncoding.EncodeToString(req.Data)
	contents := []interactions.Content{
		interactions.NewContent(interactions.TextContent{Text: prompt}),
		interactions.NewContent(interactions.DocumentContent{
			Data:     genai.Ptr(encoded),
			MimeType: interactions.DocumentContentMimeTypeApplicationPdf.ToPointer(),
		}),
	}
	input := interactions.NewInteractionsInput(contents)
	format := interactions.NewCreateModelInteractionResponseFormat(
		interactions.NewResponseFormat(interactions.TextResponseFormat{
			MimeType: interactions.TextResponseFormatMimeTypeApplicationJSON.ToPointer(),
			Schema:   statementPDFResponseSchema(),
		}),
	)

	return operations.CreateInteractionRequest{
		Body: operations.NewCreateInteractionRequestBody(interactions.CreateModelInteraction{
			Model: interactions.Model(model),
			// Keep Store=false so bank/credit-card statement PDFs are never retained in Google API logs.
			Store: genai.Ptr(false),
			Input: &input,
			GenerationConfig: &interactions.GenerationConfig{
				ThinkingLevel: interactions.ThinkingLevelLow.ToPointer(),
			},
			ResponseFormat: &format,
		}),
	}
}

func (e *GeminiPDFExtractor) callGemini(ctx context.Context, req PDFExtractRequest) ([]byte, error) {
	client, err := e.getClient()
	if err != nil {
		return nil, err
	}

	interactionReq := buildStatementPDFInteractionRequest(e.Model(), req)
	resp, err := client.Interactions.Create(ctx, interactionReq, operations.WithAutomaticContinuation(false))
	if err != nil {
		return nil, fmt.Errorf("gemini pdf interaction create: %w", err)
	}
	var text string
	if resp != nil && resp.Interaction != nil {
		if out := resp.Interaction.GetOutputText(); out != nil {
			text = strings.TrimSpace(*out)
		}
	}
	if text == "" {
		return nil, errors.New("gemini returned empty PDF extraction response")
	}
	return []byte(text), nil
}

type geminiPDFPayload struct {
	Transactions []struct {
		Date          string          `json:"date"`
		Description   string          `json:"description"`
		AmountMinor   json.RawMessage `json:"amount_minor"`
		IsRefund      bool            `json:"is_refund"`
		SuggestedTags []string        `json:"suggested_tags"`
	} `json:"transactions"`
	Warnings []string `json:"warnings"`
}

func sanitizeGeminiPDFJSON(raw []byte) (ParseResult, error) {
	var payload geminiPDFPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ParseResult{}, fmt.Errorf("parse gemini PDF JSON: %w", err)
	}

	rows := make([]ParsedRow, 0, len(payload.Transactions))
	warnings := make([]string, 0, len(payload.Warnings)+2)
	for _, w := range payload.Warnings {
		if trimmed := truncateRunes(strings.TrimSpace(strings.ToValidUTF8(w, "")), 240); trimmed != "" {
			warnings = appendUniqueWarning(warnings, trimmed)
		}
	}
	skippedPayments := 0
	skippedInvalid := 0

	for _, tx := range payload.Transactions {
		dateISO, validDate := parseStatementDate(tx.Date)
		if !validDate {
			skippedInvalid++
			continue
		}
		desc := truncateRunes(collapseSpaces(strings.ToValidUTF8(tx.Description, "")), MaxDescriptionRunes)
		if desc == "" {
			skippedInvalid++
			continue
		}
		if isAutopayOrPayment(desc, "", "") {
			skippedPayments++
			continue
		}
		amt, validAmt := parseBoundedJSONMinor(tx.AmountMinor)
		if !validAmt {
			skippedInvalid++
			continue
		}
		if len(rows) >= MaxParsedRows {
			warnings = appendUniqueWarning(warnings, fmt.Sprintf("Truncated imported statement rows to maximum of %d entries.", MaxParsedRows))
			break
		}
		rows = append(rows, ParsedRow{
			Date:          dateISO,
			Description:   desc,
			AmountMinor:   amt,
			IsRefund:      tx.IsRefund,
			SuggestedTags: normalizeParserTags(tx.SuggestedTags),
		})
	}

	if skippedPayments > 0 {
		warnings = appendUniqueWarning(warnings, fmt.Sprintf("Automatically skipped %d autopay or bill-payment row(s).", skippedPayments))
	}
	if skippedInvalid > 0 {
		warnings = appendUniqueWarning(warnings, fmt.Sprintf("Skipped %d invalid transaction(s) returned by Gemini.", skippedInvalid))
	}
	if len(rows) == 0 {
		return ParseResult{}, ErrNoTransactions
	}

	return ParseResult{
		Source:          SourcePDF,
		ParserMode:      ModeGeminiPDF,
		Rows:            rows,
		Warnings:        warnings,
		SkippedPayments: skippedPayments,
	}, nil
}

func parseBoundedJSONMinor(raw json.RawMessage) (int64, bool) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return 0, false
	}
	var bi big.Int
	if _, ok := bi.SetString(s, 10); !ok {
		return 0, false
	}
	if bi.Sign() <= 0 || bi.Cmp(maxLedgerBig) > 0 {
		return 0, false
	}
	return bi.Int64(), true
}

func mockPDFExtract(now time.Time) ParseResult {
	d := now.UTC().Format("2006-01-02")
	return ParseResult{
		Source:     SourcePDF,
		ParserMode: ModeMockPDF,
		Rows: []ParsedRow{
			{
				Date:          d,
				Description:   "BLUE BOTTLE COFFEE",
				AmountMinor:   1475,
				IsRefund:      false,
				SuggestedTags: []string{"coffee", "dining"},
			},
			{
				Date:          d,
				Description:   "TRADER JOE'S #122",
				AmountMinor:   6420,
				IsRefund:      false,
				SuggestedTags: []string{"groceries"},
			},
		},
		Warnings: []string{MockPDFWarningText},
	}
}
