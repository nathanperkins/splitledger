package receipt

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/genai"
	"google.golang.org/genai/interactions/models/interactions"
	"google.golang.org/genai/interactions/models/operations"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

const (
	// DefaultModel is the default Gemini model used for receipt extraction.
	DefaultModel = "gemini-3.5-flash-lite"

	// DefaultAPIVersion targets v1beta so rolling *-latest model aliases (e.g. gemini-flash-latest)
	// resolve out of the box (google.golang.org/genai defaults BackendGeminiAPI to v1, which 404s on them).
	// Override with GOOGLE_GENAI_API_VERSION (e.g. "v1" for GA-only pinned models).
	DefaultAPIVersion = "v1beta"

	// ModeGemini indicates live Gemini API extraction was used.
	ModeGemini = "gemini"

	// ModeMock indicates offline deterministic mock extraction was used.
	ModeMock = "mock"

	// ModeAttachOnly indicates the receipt photo was stored without running extraction.
	ModeAttachOnly = "attach_only"

	// MockWarningText is surfaced whenever GEMINI_API_KEY is unset and mock data is returned.
	MockWarningText = "Mock mode: GEMINI_API_KEY is not configured — showing sample extracted receipt items. Review and edit before saving."

	extractTimeout  = 45 * time.Second
	maxMergedTags   = 5
	maxItems        = 200
	maxItemQuantity = 10000
	maxMerchantLen  = 200
	maxItemNameLen  = 200
	maxIconBytes    = 32
	maxTagBytes     = 64
)

var maxLedgerBig = big.NewInt(ledger.MaxLedgerAmountMinor)

// LineItem represents a single extracted line item from a receipt image.
type LineItem struct {
	Name           string `json:"name"`
	AmountMinor    int64  `json:"amount_minor"`
	Quantity       int    `json:"quantity"`
	Category       string `json:"category,omitempty"`
	AllocationMode string `json:"allocation_mode,omitempty"`
}

// ExtractionResult is the structured output returned by a receipt extractor.
type ExtractionResult struct {
	Merchant      string     `json:"merchant"`
	Date          string     `json:"date"`
	Icon          string     `json:"icon"`
	SuggestedTags []string   `json:"suggested_tags"`
	Items         []LineItem `json:"items"`
	TaxMinor      int64      `json:"tax_minor"`
	TipMinor      int64      `json:"tip_minor"`
	TotalMinor    int64      `json:"total_minor"`
	ParserMode    string     `json:"parser_mode"`
	Warnings      []string   `json:"warnings"`
}

// Page represents a single receipt image or PDF document sent together for one extraction.
type Page struct {
	Data        []byte
	ContentType string
	Filename    string
}

// ExtractRequest provides image/PDF bytes (single or multi-page), sniffed MIME type(s),
// optional client filename hint(s), group merchant history for tag suggestions, and
// allowed group categories for per-item categorization.
type ExtractRequest struct {
	Data            []byte
	ContentType     string
	Filename        string
	Pages           []Page
	MerchantHistory map[string][]string
	Categories      []string
}

func (r ExtractRequest) effectivePages() []Page {
	if len(r.Pages) > 0 {
		return r.Pages
	}
	if len(r.Data) > 0 {
		return []Page{{
			Data:        r.Data,
			ContentType: r.ContentType,
			Filename:    r.Filename,
		}}
	}
	return nil
}

// Extractor parses a receipt (image(s) or PDF) into structured line items, totals, tags, and warnings.
type Extractor interface {
	Extract(ctx context.Context, req ExtractRequest) (ExtractionResult, error)
}

type generateFunc func(ctx context.Context, model string, req ExtractRequest) ([]byte, error)

// Scanner extracts receipt data using Gemini when APIKey is configured, or falls back
// to deterministic offline mock extraction when GEMINI_API_KEY is unset.
type Scanner struct {
	apiKey string
	model  string

	mu               sync.Mutex
	client           *genai.Client
	generateFn       generateFunc
	generateRefundFn generateRefundFunc
	nowFn            func() time.Time
}

// NewScanner builds a receipt Scanner. When apiKey is blank, offline mock mode is used.
// When model is blank, it defaults to DefaultModel ("gemini-3.5-flash-lite").
func NewScanner(apiKey, model string) *Scanner {
	cleanModel := strings.TrimSpace(model)
	if cleanModel == "" {
		cleanModel = DefaultModel
	}
	return &Scanner{
		apiKey: strings.TrimSpace(apiKey),
		model:  cleanModel,
		nowFn:  func() time.Time { return time.Now().UTC() },
	}
}

// Model returns the configured Gemini model name.
func (s *Scanner) Model() string {
	if s == nil || s.model == "" {
		return DefaultModel
	}
	return s.model
}

// Mode returns ModeGemini if an API key is configured, or ModeMock otherwise.
func (s *Scanner) Mode() string {
	if s == nil || s.apiKey == "" {
		return ModeMock
	}
	return ModeGemini
}

// Extract analyzes req.Data using the Gemini Interactions API (with a 45s timeout, store=false,
// low thinking level, and JSON schema output) or returns deterministic offline mock data when no API key is configured.
func (s *Scanner) Extract(ctx context.Context, req ExtractRequest) (ExtractionResult, error) {
	if s == nil || s.apiKey == "" {
		now := time.Now().UTC()
		if s != nil && s.nowFn != nil {
			now = s.nowFn()
		}
		pages := req.effectivePages()
		filename := req.Filename
		if filename == "" && len(pages) > 0 {
			filename = pages[0].Filename
		}
		return NormalizeAndCheckWithCategories(mockExtract(filename, now), req.MerchantHistory, req.Categories, ""), nil
	}

	extractCtx, cancel := context.WithTimeout(ctx, extractTimeout)
	defer cancel()

	var (
		raw []byte
		err error
	)
	if s.generateFn != nil {
		raw, err = s.generateFn(extractCtx, s.Model(), req)
	} else {
		raw, err = s.callGemini(extractCtx, req)
	}
	if err != nil {
		return ExtractionResult{}, err
	}

	parsed, err := parseGeminiJSON(raw)
	if err != nil {
		return ExtractionResult{}, err
	}
	parsed.Warnings = nil
	parsed.ParserMode = ModeGemini
	return NormalizeAndCheckWithCategories(parsed, req.MerchantHistory, req.Categories, ""), nil
}

func (s *Scanner) getClient() (*genai.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		return s.client, nil
	}
	// Use context.Background() so a canceled request never poisons the cached client.
	cfg := &genai.ClientConfig{
		APIKey:  s.apiKey,
		Backend: genai.BackendGeminiAPI,
	}
	if strings.TrimSpace(os.Getenv("GOOGLE_GENAI_API_VERSION")) == "" {
		cfg.HTTPOptions = genai.HTTPOptions{APIVersion: DefaultAPIVersion}
	}
	client, err := genai.NewClient(context.Background(), cfg)
	if err != nil {
		return nil, fmt.Errorf("create gemini client: %w", err)
	}
	s.client = client
	return client, nil
}

func receiptResponseSchema(allowedCategories []string) map[string]any {
	itemCatSchema := map[string]any{
		"type":        "string",
		"description": "Optional category for this line item (omit or leave empty if same as receipt category).",
	}
	if len(allowedCategories) > 0 {
		itemCatSchema["enum"] = append([]string(nil), allowedCategories...)
		itemCatSchema["description"] = "Category for this line item chosen strictly from the allowed group categories list."
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"merchant": map[string]any{
				"type":        "string",
				"description": "Store or restaurant name printed on the receipt.",
			},
			"date": map[string]any{
				"type":        "string",
				"description": "Receipt date formatted as YYYY-MM-DD, or empty string if unreadable.",
			},
			"icon": map[string]any{
				"type":        "string",
				"description": "Single emoji representing the merchant type.",
			},
			"suggested_tags": map[string]any{
				"type":        "array",
				"description": "1 to 3 concise lowercase freeform category tags.",
				"items":       map[string]any{"type": "string"},
			},
			"items": map[string]any{
				"type":        "array",
				"description": "Purchased line items with integer cent line totals.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"name": map[string]any{
							"type":        "string",
							"description": "Concise item description.",
						},
						"amount_minor": map[string]any{
							"type":        "integer",
							"description": "Line total in integer USD cents. Non-negative for regular items; negative ONLY for receipt-wide/cart-wide proportional discounts or coupons (with allocation_mode='proportional' and no category).",
						},
						"quantity": map[string]any{
							"type":        "integer",
							"minimum":     1,
							"description": "Item quantity (integer >= 1).",
						},
						"category": itemCatSchema,
						"allocation_mode": map[string]any{
							"type":        "string",
							"enum":        []string{"assigned", "proportional"},
							"description": "Use 'assigned' (default) for regular items, or 'proportional' for receipt-wide fees, shipping, or discounts/coupons.",
						},
					},
					"required": []string{"name", "amount_minor", "quantity"},
				},
			},
			"tax_minor": map[string]any{
				"type":        "integer",
				"minimum":     0,
				"description": "Total tax in integer USD cents.",
			},
			"tip_minor": map[string]any{
				"type":        "integer",
				"minimum":     0,
				"description": "Total tip or gratuity in integer USD cents.",
			},
			"total_minor": map[string]any{
				"type":        "integer",
				"minimum":     0,
				"description": "Final printed grand total in integer USD cents.",
			},
		},
		"required": []string{"merchant", "date", "icon", "suggested_tags", "items", "tax_minor", "tip_minor", "total_minor"},
	}
}

func pageContentBlock(p Page) (interactions.Content, error) {
	mimeType := strings.ToLower(strings.TrimSpace(p.ContentType))
	if idx := strings.IndexByte(mimeType, ';'); idx >= 0 {
		mimeType = strings.TrimSpace(mimeType[:idx])
	}
	encoded := base64.StdEncoding.EncodeToString(p.Data)
	if mimeType == "application/pdf" {
		return interactions.NewContent(interactions.DocumentContent{
			Data:     genai.Ptr(encoded),
			MimeType: interactions.DocumentContentMimeTypeApplicationPdf.ToPointer(),
		}), nil
	}
	var imgMime interactions.ImageContentMimeType
	switch mimeType {
	case "image/png":
		imgMime = interactions.ImageContentMimeTypeImagePng
	case "image/jpeg", "image/jpg":
		imgMime = interactions.ImageContentMimeTypeImageJpeg
	case "image/webp":
		imgMime = interactions.ImageContentMimeTypeImageWebp
	case "image/heic":
		imgMime = interactions.ImageContentMimeTypeImageHeic
	case "image/heif":
		imgMime = interactions.ImageContentMimeTypeImageHeif
	case "image/gif":
		imgMime = interactions.ImageContentMimeTypeImageGif
	case "image/bmp":
		imgMime = interactions.ImageContentMimeTypeImageBmp
	case "image/tiff":
		imgMime = interactions.ImageContentMimeTypeImageTiff
	default:
		return interactions.Content{}, fmt.Errorf("unsupported receipt content type: %q", p.ContentType)
	}
	return interactions.NewContent(interactions.ImageContent{
		Data:     genai.Ptr(encoded),
		MimeType: imgMime.ToPointer(),
	}), nil
}

func buildReceiptInteractionRequest(model string, req ExtractRequest) (operations.CreateInteractionRequest, error) {
	pages := req.effectivePages()
	if len(pages) == 0 {
		return operations.CreateInteractionRequest{}, errors.New("no receipt pages provided")
	}

	prompt := "Extract the merchant name, receipt date (YYYY-MM-DD or empty string if unreadable), single emoji icon, 1-3 concise lowercase suggested_tags, every purchased line item with line total in integer USD cents (amount_minor) and integer quantity (>=1), tax_minor, tip_minor, and final printed total_minor from the provided receipt image(s) or PDF document(s). Do not invent tax or tip if absent; use 0. Ensure sum(items.amount_minor) + tax_minor + tip_minor matches total_minor: keep item-specific discounts folded directly into the corresponding item's amount_minor, and for receipt-wide/cart-wide coupons or discounts emit a negative amount_minor line item with allocation_mode='proportional' and no category. Regular items use allocation_mode='assigned'."
	if len(pages) > 1 {
		prompt += " Multiple pages are provided for ONE single receipt. Treat all pages as a single continuous receipt, deduplicate any overlapping lines repeated across page boundaries, and emit one combined item list with a single tax_minor, tip_minor, and total_minor."
	}
	if len(req.Categories) > 0 {
		prompt += " For each non-discount line item, suggest a category chosen strictly from these allowed group categories: " + strings.Join(req.Categories, ", ") + "."
	}

	contents := make([]interactions.Content, 0, len(pages)+1)
	contents = append(contents, interactions.NewContent(interactions.TextContent{Text: prompt}))
	for _, p := range pages {
		block, err := pageContentBlock(p)
		if err != nil {
			return operations.CreateInteractionRequest{}, err
		}
		contents = append(contents, block)
	}

	input := interactions.NewInteractionsInput(contents)
	format := interactions.NewCreateModelInteractionResponseFormat(
		interactions.NewResponseFormat(interactions.TextResponseFormat{
			MimeType: interactions.TextResponseFormatMimeTypeApplicationJSON.ToPointer(),
			Schema:   receiptResponseSchema(req.Categories),
		}),
	)

	return operations.CreateInteractionRequest{
		Body: operations.NewCreateInteractionRequestBody(interactions.CreateModelInteraction{
			Model: interactions.Model(model),
			// Keep Store=false so receipt photos/PDFs are never retained in Google API logs.
			Store: genai.Ptr(false),
			Input: &input,
			GenerationConfig: &interactions.GenerationConfig{
				ThinkingLevel: interactions.ThinkingLevelLow.ToPointer(),
			},
			ResponseFormat: &format,
		}),
	}, nil
}

func (s *Scanner) callGemini(ctx context.Context, req ExtractRequest) ([]byte, error) {
	client, err := s.getClient()
	if err != nil {
		return nil, err
	}

	interactionReq, err := buildReceiptInteractionRequest(s.Model(), req)
	if err != nil {
		return nil, err
	}

	resp, err := client.Interactions.Create(ctx, interactionReq, operations.WithAutomaticContinuation(false))
	if err != nil {
		return nil, fmt.Errorf("gemini interaction create: %w", err)
	}
	var text string
	if resp != nil && resp.Interaction != nil {
		if out := resp.Interaction.GetOutputText(); out != nil {
			text = strings.TrimSpace(*out)
		}
	}
	if text == "" {
		return nil, errors.New("gemini returned empty response")
	}
	return []byte(text), nil
}

func parseGeminiJSON(raw []byte) (ExtractionResult, error) {
	var parsed ExtractionResult
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return ExtractionResult{}, fmt.Errorf("parse gemini JSON: %w", err)
	}
	return parsed, nil
}

func mockExtract(filename string, now time.Time) ExtractionResult {
	lower := strings.ToLower(strings.TrimSpace(filename))
	isMismatch := strings.Contains(lower, "mismatch")
	dateStr := now.UTC().Format("2006-01-02")

	if strings.Contains(lower, "dinner") || strings.Contains(lower, "ramen") {
		total := int64(7500)
		if isMismatch {
			total = 7700
		}
		return ExtractionResult{
			Merchant:      "Ramen House",
			Date:          dateStr,
			Icon:          "🍽️",
			SuggestedTags: []string{"dining", "ramen"},
			Items: []LineItem{
				{Name: "Ramen Bowl", AmountMinor: 3200, Quantity: 2},
				{Name: "Gyoza", AmountMinor: 1400, Quantity: 1},
				{Name: "Matcha Tea", AmountMinor: 1400, Quantity: 2},
			},
			TaxMinor:   500,
			TipMinor:   1000,
			TotalMinor: total,
			ParserMode: ModeMock,
			Warnings:   []string{MockWarningText},
		}
	}

	if strings.HasSuffix(lower, ".pdf") {
		total := int64(6480)
		if isMismatch {
			total = 6680
		}
		return ExtractionResult{
			Merchant:      "Amazon",
			Date:          dateStr,
			Icon:          "📦",
			SuggestedTags: []string{"shopping", "household"},
			Items: []LineItem{
				{Name: "LED Desk Lamp", AmountMinor: 3500, Quantity: 1, Category: "Household"},
				{Name: "USB-C Cable (2-Pack)", AmountMinor: 2500, Quantity: 1, Category: "Shopping"},
			},
			TaxMinor:   480,
			TipMinor:   0,
			TotalMinor: total,
			ParserMode: ModeMock,
			Warnings:   []string{MockWarningText},
		}
	}

	total := int64(4400)
	if isMismatch {
		total = 4600
	}
	return ExtractionResult{
		Merchant:      "Target",
		Date:          dateStr,
		Icon:          "🛒",
		SuggestedTags: []string{"groceries", "household"},
		Items: []LineItem{
			{Name: "Dish Soap", AmountMinor: 1000, Quantity: 1, Category: "Household"},
			{Name: "Running Hat", AmountMinor: 3000, Quantity: 1, Category: "Shopping"},
		},
		TaxMinor:   400,
		TipMinor:   0,
		TotalMinor: total,
		ParserMode: ModeMock,
		Warnings:   []string{MockWarningText},
	}
}

// NormalizeAndCheck validates and sanitizes an ExtractionResult, merges suggested tags
// with ledger.SuggestTags(merchant, history) (preserving merchant history tags first),
// enforces DTO length/quantity/amount bounds using *big.Int arithmetic, guarantees non-nil
// slices, and appends a mismatch warning whenever sum(items) + tax + tip differs from
// printed total_minor. It is idempotent so both Scanner and HTTP handlers can safely call it.
func NormalizeAndCheck(res ExtractionResult, history map[string][]string) ExtractionResult {
	return NormalizeAndCheckWithCategories(res, history, nil, "")
}

// NormalizeAndCheckWithCategories behaves like NormalizeAndCheck and additionally
// validates each extracted line item's suggested category against groupCategories
// (falling back to "" when omitted, invalid, or matching parentCategory case-insensitively).
func NormalizeAndCheckWithCategories(res ExtractionResult, history map[string][]string, groupCategories []string, parentCategory string) ExtractionResult {
	res.Merchant = truncateUTF8Bytes(strings.TrimSpace(res.Merchant), maxMerchantLen)
	if res.Merchant == "" {
		res.Merchant = "Receipt"
	}

	res.Date = sanitizeISODate(res.Date)
	res.Icon = truncateUTF8Bytes(strings.TrimSpace(res.Icon), maxIconBytes)
	res.ParserMode = strings.TrimSpace(res.ParserMode)
	if res.ParserMode != ModeGemini && res.ParserMode != ModeMock {
		res.ParserMode = ModeMock
	}

	warnings := make([]string, 0, len(res.Warnings)+3)
	for _, w := range res.Warnings {
		if trimmed := strings.TrimSpace(w); trimmed != "" && !slices.Contains(warnings, trimmed) {
			warnings = append(warnings, trimmed)
		}
	}
	if res.ParserMode == ModeMock && !hasWarningSubstring(warnings, "mock") {
		warnings = append(warnings, MockWarningText)
	}

	cleanItems := make([]LineItem, 0, len(res.Items))
	itemSum := new(big.Int)
	for _, it := range res.Items {
		if len(cleanItems) >= maxItems {
			warnings = appendUnique(warnings, fmt.Sprintf("Truncated receipt items to maximum of %d entries.", maxItems))
			break
		}
		name := truncateUTF8Bytes(strings.TrimSpace(it.Name), maxItemNameLen)
		if name == "" && it.AmountMinor == 0 {
			continue
		}
		if name == "" {
			name = "Item"
		}
		mode := ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode)))
		if !mode.Valid() {
			mode = ledger.ItemAllocationAssigned
		}
		if it.AmountMinor < 0 && mode != ledger.ItemAllocationProportional {
			warnings = appendUnique(warnings, fmt.Sprintf("Skipped negative line item %q (%s) — discounts should be adjusted manually.", name, ledger.FormatMinor(it.AmountMinor)))
			continue
		}
		amt := it.AmountMinor
		if amt > ledger.MaxLedgerAmountMinor {
			warnings = appendUnique(warnings, fmt.Sprintf("Line item %q amount exceeded maximum ledger limit and was capped.", name))
			amt = ledger.MaxLedgerAmountMinor
		} else if amt < -ledger.MaxLedgerAmountMinor {
			warnings = appendUnique(warnings, fmt.Sprintf("Line item %q discount exceeded maximum ledger limit and was capped.", name))
			amt = -ledger.MaxLedgerAmountMinor
		}
		qty := it.Quantity
		if qty < 1 {
			qty = 1
		} else if qty > maxItemQuantity {
			warnings = appendUnique(warnings, fmt.Sprintf("Line item %q quantity exceeded %d and was capped.", name, maxItemQuantity))
			qty = maxItemQuantity
		}
		itemCat := ""
		if amt < 0 {
			// Negative proportional discounts spread across assigned item categories and cannot carry an explicit category.
			itemCat = ""
		} else if strings.TrimSpace(it.Category) != "" {
			if len(groupCategories) > 0 {
				if resolved, err := ledger.CanonicalizeItemCategory(it.Category, parentCategory, groupCategories); err == nil {
					itemCat = resolved
				}
			} else if resolved, err := ledger.CanonicalizeItemCategory(it.Category, parentCategory, ledger.DefaultCategories()); err == nil {
				itemCat = resolved
			}
		}
		outAllocMode := ""
		if mode == ledger.ItemAllocationProportional {
			outAllocMode = string(ledger.ItemAllocationProportional)
		}
		cleanItems = append(cleanItems, LineItem{
			Name:           name,
			AmountMinor:    amt,
			Quantity:       qty,
			Category:       itemCat,
			AllocationMode: outAllocMode,
		})
		itemSum.Add(itemSum, big.NewInt(amt))
	}
	res.Items = cleanItems

	if res.TaxMinor < 0 {
		warnings = appendUnique(warnings, "Negative tax amount from extractor was reset to $0.00.")
		res.TaxMinor = 0
	} else if res.TaxMinor > ledger.MaxLedgerAmountMinor {
		warnings = appendUnique(warnings, "Tax amount exceeded maximum ledger limit and was capped.")
		res.TaxMinor = ledger.MaxLedgerAmountMinor
	}
	if res.TipMinor < 0 {
		warnings = appendUnique(warnings, "Negative tip amount from extractor was reset to $0.00.")
		res.TipMinor = 0
	} else if res.TipMinor > ledger.MaxLedgerAmountMinor {
		warnings = appendUnique(warnings, "Tip amount exceeded maximum ledger limit and was capped.")
		res.TipMinor = ledger.MaxLedgerAmountMinor
	}
	if res.TotalMinor < 0 {
		warnings = appendUnique(warnings, "Negative printed total from extractor was ignored.")
		res.TotalMinor = 0
	} else if res.TotalMinor > ledger.MaxLedgerAmountMinor {
		warnings = appendUnique(warnings, "Printed total exceeded maximum ledger limit and was capped.")
		res.TotalMinor = ledger.MaxLedgerAmountMinor
	}

	// Preserve merchant history / keyword-rule tags ahead of potentially noisy LLM tags.
	histTags, histIcon := ledger.SuggestTags(res.Merchant, history)
	merged := make([]string, 0, len(histTags)+len(res.SuggestedTags))
	for _, t := range histTags {
		if truncated := truncateUTF8Bytes(strings.TrimSpace(t), maxTagBytes); truncated != "" {
			merged = append(merged, truncated)
		}
	}
	for _, t := range res.SuggestedTags {
		if truncated := truncateUTF8Bytes(strings.TrimSpace(t), maxTagBytes); truncated != "" {
			merged = append(merged, truncated)
		}
	}
	normTags := ledger.NormalizeTags(merged)
	if len(normTags) > maxMergedTags {
		normTags = normTags[:maxMergedTags]
	}
	if normTags == nil {
		normTags = []string{}
	}
	res.SuggestedTags = normTags

	if res.Icon == "" {
		res.Icon = truncateUTF8Bytes(histIcon, maxIconBytes)
	}
	if res.Icon == "" {
		res.Icon = "🧾"
	}

	computedTotal := new(big.Int).Add(itemSum, big.NewInt(res.TaxMinor))
	computedTotal.Add(computedTotal, big.NewInt(res.TipMinor))
	if computedTotal.Cmp(maxLedgerBig) > 0 {
		warnings = appendUnique(warnings, "Computed sum of items, tax, and tip exceeds maximum ledger limit — please review and adjust.")
	}

	if res.TotalMinor == 0 && computedTotal.Sign() > 0 {
		if computedTotal.Cmp(maxLedgerBig) > 0 {
			res.TotalMinor = ledger.MaxLedgerAmountMinor
		} else {
			res.TotalMinor = computedTotal.Int64()
		}
	} else if res.TotalMinor > 0 {
		printedBig := big.NewInt(res.TotalMinor)
		if computedTotal.Cmp(printedBig) != 0 {
			diff := new(big.Int).Sub(printedBig, computedTotal)
			diff.Abs(diff)
			if !hasWarningSubstring(warnings, "differ from printed total") {
				warnings = append(warnings, fmt.Sprintf(
					"Extracted items + tax + tip (%s) differ from printed total (%s) by %s — please verify before saving.",
					formatBigMinor(computedTotal),
					formatBigMinor(printedBig),
					formatBigMinor(diff),
				))
			}
		}
	}

	res.Warnings = warnings
	return res
}

func formatBigMinor(v *big.Int) string {
	if v.IsInt64() {
		return ledger.FormatMinor(v.Int64())
	}
	neg := v.Sign() < 0
	abs := new(big.Int).Abs(v)
	dollars, rem := new(big.Int).QuoRem(abs, big.NewInt(100), new(big.Int))
	if neg {
		return fmt.Sprintf("-$%s.%02d", dollars.String(), rem.Int64())
	}
	return fmt.Sprintf("$%s.%02d", dollars.String(), rem.Int64())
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

func sanitizeISODate(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil || t.Format("2006-01-02") != s {
		return ""
	}
	return s
}

func hasWarningSubstring(warnings []string, substr string) bool {
	needle := strings.ToLower(substr)
	for _, w := range warnings {
		if strings.Contains(strings.ToLower(w), needle) {
			return true
		}
	}
	return false
}

func appendUnique(list []string, item string) []string {
	if slices.Contains(list, item) {
		return list
	}
	return append(list, item)
}
