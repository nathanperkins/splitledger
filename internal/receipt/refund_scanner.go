package receipt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/genai"
	"google.golang.org/genai/interactions/models/interactions"
	"google.golang.org/genai/interactions/models/operations"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

const (
	// MockRefundWarningText is surfaced whenever GEMINI_API_KEY is unset during refund receipt scanning.
	MockRefundWarningText = "Mock mode: GEMINI_API_KEY is not configured — showing sample extracted refund details. Review and edit before saving."

	maxRefundDescRunes = 200
	maxRefundNoteRunes = 500
)

// RefundCandidateItem describes a remaining refundable line item from the parent expense.
type RefundCandidateItem struct {
	ExpenseItemID     string `json:"expense_item_id"`
	Name              string `json:"name"`
	AmountMinor       int64  `json:"amount_minor"`
	Quantity          int    `json:"quantity"`
	RemainingQuantity int    `json:"remaining_quantity"`
}

// RefundExtractRequest provides refund receipt page(s) and parent expense context for extraction.
type RefundExtractRequest struct {
	Pages                    []Page
	ParentPayee              string
	ParentDescription        string
	Currency                 string
	ParentAmountMinor        int64
	RemainingRefundableMinor int64
	HasActiveRefunds         bool
	CandidateItems           []RefundCandidateItem
}

// MatchedRefundItem identifies a parent expense line item matched on a return receipt.
type MatchedRefundItem struct {
	ExpenseItemID string `json:"expense_item_id"`
	Quantity      int    `json:"quantity"`
}

// RefundExtractionResult is the structured output returned when scanning a refund/return receipt.
type RefundExtractionResult struct {
	RefundDate           string              `json:"refund_date"`
	AmountMinor          int64               `json:"amount_minor"`
	SuggestedDescription string              `json:"suggested_description"`
	Note                 string              `json:"note"`
	IsFullRefund         bool                `json:"is_full_refund"`
	SuggestedMode        string              `json:"suggested_mode"`
	MatchedItems         []MatchedRefundItem `json:"matched_items"`
	ParserMode           string              `json:"parser_mode"`
	Warnings             []string            `json:"warnings"`
}

// RefundExtractor is optionally implemented by receipt extractors that support refund receipt parsing.
type RefundExtractor interface {
	ExtractRefund(ctx context.Context, req RefundExtractRequest) (RefundExtractionResult, error)
}

type generateRefundFunc func(ctx context.Context, model string, req RefundExtractRequest) ([]byte, error)

// ExtractRefund analyzes refund receipt pages using the Gemini Interactions API (store=false,
// low thinking level, JSON schema output) or returns deterministic mock refund extraction when
// GEMINI_API_KEY is unset.
func (s *Scanner) ExtractRefund(ctx context.Context, req RefundExtractRequest) (RefundExtractionResult, error) {
	if s == nil || s.apiKey == "" {
		now := time.Now().UTC()
		if s != nil && s.nowFn != nil {
			now = s.nowFn()
		}
		return NormalizeRefundExtraction(mockExtractRefund(req, now), req), nil
	}

	extractCtx, cancel := context.WithTimeout(ctx, extractTimeout)
	defer cancel()

	var (
		raw []byte
		err error
	)
	if s.generateRefundFn != nil {
		raw, err = s.generateRefundFn(extractCtx, s.Model(), req)
	} else {
		raw, err = s.callGeminiRefund(extractCtx, req)
	}
	if err != nil {
		return RefundExtractionResult{}, err
	}

	parsed, err := parseGeminiRefundJSON(raw)
	if err != nil {
		return RefundExtractionResult{}, err
	}
	parsed.ParserMode = ModeGemini
	return NormalizeRefundExtraction(parsed, req), nil
}

func refundResponseSchema(candidates []RefundCandidateItem, currency string) map[string]any {
	curr := strings.ToUpper(strings.TrimSpace(currency))
	if curr == "" {
		curr = ledger.DefaultCurrency
	}
	itemIDSchema := map[string]any{
		"type":        "string",
		"description": "The exact expense_item_id from the candidate list.",
	}
	var validIDs []string
	for _, c := range candidates {
		if c.RemainingQuantity > 0 && strings.TrimSpace(c.ExpenseItemID) != "" {
			validIDs = append(validIDs, c.ExpenseItemID)
		}
	}
	if len(validIDs) > 0 {
		itemIDSchema["enum"] = validIDs
	}

	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"refund_date": map[string]any{
				"type":        "string",
				"description": "Refund or return date formatted as YYYY-MM-DD, or empty string if unreadable.",
			},
			"amount_minor": map[string]any{
				"type":        "integer",
				"minimum":     0,
				"description": fmt.Sprintf("Positive total refunded amount in integer %s minor units (never negative even if printed as -$XX.XX or ($XX.XX)).", curr),
			},
			"suggested_description": map[string]any{
				"type":        "string",
				"description": "Concise refund summary description (<= 200 characters), e.g. 'Return: Running Hat'.",
			},
			"note": map[string]any{
				"type":        "string",
				"description": "Optional return reason, restocking/return shipping fee detail, or RMA/confirmation number (<= 500 characters).",
			},
			"is_full_refund": map[string]any{
				"type":        "boolean",
				"description": "True if the receipt clearly refunds the entire original purchase, false otherwise.",
			},
			"matched_items": map[string]any{
				"type":        "array",
				"description": "Parent expense line items clearly returned on this receipt (empty if unclear or if no candidate items exist).",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"expense_item_id": itemIDSchema,
						"quantity": map[string]any{
							"type":        "integer",
							"minimum":     1,
							"description": "Returned quantity (integer >= 1, at most remaining_quantity).",
						},
					},
					"required": []string{"expense_item_id", "quantity"},
				},
			},
		},
		"required": []string{"refund_date", "amount_minor", "suggested_description", "note", "is_full_refund", "matched_items"},
	}
}

func buildRefundReceiptInteractionRequest(model string, req RefundExtractRequest) (operations.CreateInteractionRequest, error) {
	if len(req.Pages) == 0 {
		return operations.CreateInteractionRequest{}, errors.New("no refund receipt pages provided")
	}

	curr := strings.ToUpper(strings.TrimSpace(req.Currency))
	if curr == "" {
		curr = ledger.DefaultCurrency
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Extract refund/return details from the provided return receipt image(s) or PDF document(s). ")
	fmt.Fprintf(&b, "Return refund_date (YYYY-MM-DD or empty string if unreadable), positive integer amount_minor in %s minor units (NEVER negative even if printed as a credit or minus sign), a concise suggested_description (<= 200 chars), optional note with return reason/restocking fee/RMA (<= 500 chars), is_full_refund (boolean), and matched_items against the parent expense candidates below.", curr)

	if len(req.Pages) > 1 {
		b.WriteString(" Multiple pages are provided for ONE single refund receipt; combine them into a single refund result without double-counting.")
	}

	parentLabel := strings.TrimSpace(strings.TrimSpace(req.ParentPayee) + " " + strings.TrimSpace(req.ParentDescription))
	if parentLabel != "" {
		fmt.Fprintf(&b, "\nParent expense: %s (total %s, remaining refundable %s, has_active_refunds=%t).",
			parentLabel,
			ledger.FormatMinorCurrency(req.ParentAmountMinor, curr),
			ledger.FormatMinorCurrency(req.RemainingRefundableMinor, curr),
			req.HasActiveRefunds,
		)
	} else {
		fmt.Fprintf(&b, "\nParent expense total: %s, remaining refundable: %s, has_active_refunds=%t.",
			ledger.FormatMinorCurrency(req.ParentAmountMinor, curr),
			ledger.FormatMinorCurrency(req.RemainingRefundableMinor, curr),
			req.HasActiveRefunds,
		)
	}

	var avail []RefundCandidateItem
	for _, c := range req.CandidateItems {
		if c.RemainingQuantity > 0 && strings.TrimSpace(c.ExpenseItemID) != "" {
			avail = append(avail, c)
		}
	}
	if len(avail) > 0 {
		b.WriteString("\nRemaining refundable candidate items (match ONLY items clearly listed as returned on the receipt):")
		for _, c := range avail {
			fmt.Fprintf(&b, "\n- expense_item_id=%q name=%q line_amount=%s qty=%d remaining_qty=%d",
				c.ExpenseItemID,
				c.Name,
				ledger.FormatMinorCurrency(c.AmountMinor, curr),
				c.Quantity,
				c.RemainingQuantity,
			)
		}
	} else {
		b.WriteString("\nThere are no remaining refundable line items; return matched_items as an empty array [].")
	}

	contents := make([]interactions.Content, 0, len(req.Pages)+1)
	contents = append(contents, interactions.NewContent(interactions.TextContent{Text: b.String()}))
	for _, p := range req.Pages {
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
			Schema:   refundResponseSchema(avail, curr),
		}),
	)

	return operations.CreateInteractionRequest{
		Body: operations.NewCreateInteractionRequestBody(interactions.CreateModelInteraction{
			Model: interactions.Model(model),
			// Keep Store=false so refund receipt photos/PDFs are never retained in Google API logs.
			Store: genai.Ptr(false),
			Input: &input,
			GenerationConfig: &interactions.GenerationConfig{
				ThinkingLevel: interactions.ThinkingLevelLow.ToPointer(),
			},
			ResponseFormat: &format,
		}),
	}, nil
}

func (s *Scanner) callGeminiRefund(ctx context.Context, req RefundExtractRequest) ([]byte, error) {
	client, err := s.getClient()
	if err != nil {
		return nil, err
	}
	interactionReq, err := buildRefundReceiptInteractionRequest(s.Model(), req)
	if err != nil {
		return nil, err
	}
	resp, err := client.Interactions.Create(ctx, interactionReq, operations.WithAutomaticContinuation(false))
	if err != nil {
		return nil, fmt.Errorf("gemini refund interaction create: %w", err)
	}
	var text string
	if resp != nil && resp.Interaction != nil {
		if out := resp.Interaction.GetOutputText(); out != nil {
			text = strings.TrimSpace(*out)
		}
	}
	if text == "" {
		return nil, errors.New("gemini returned empty refund response")
	}
	return []byte(text), nil
}

func parseGeminiRefundJSON(raw []byte) (RefundExtractionResult, error) {
	var wire struct {
		RefundDate           string              `json:"refund_date"`
		AmountMinor          int64               `json:"amount_minor"`
		SuggestedDescription string              `json:"suggested_description"`
		Note                 string              `json:"note"`
		IsFullRefund         bool                `json:"is_full_refund"`
		MatchedItems         []MatchedRefundItem `json:"matched_items"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return RefundExtractionResult{}, fmt.Errorf("parse gemini refund JSON: %w", err)
	}
	return RefundExtractionResult{
		RefundDate:           wire.RefundDate,
		AmountMinor:          wire.AmountMinor,
		SuggestedDescription: wire.SuggestedDescription,
		Note:                 wire.Note,
		IsFullRefund:         wire.IsFullRefund,
		MatchedItems:         wire.MatchedItems,
	}, nil
}

func mockExtractRefund(req RefundExtractRequest, now time.Time) RefundExtractionResult {
	dateStr := now.UTC().Format("2006-01-02")
	var filename string
	if len(req.Pages) > 0 {
		filename = strings.ToLower(strings.TrimSpace(req.Pages[0].Filename))
	}
	base := req.RemainingRefundableMinor
	if base <= 0 {
		base = req.ParentAmountMinor
	}
	res := RefundExtractionResult{
		RefundDate:   dateStr,
		MatchedItems: []MatchedRefundItem{},
		ParserMode:   ModeMock,
		Warnings:     []string{MockRefundWarningText},
	}

	if strings.Contains(filename, "partial") {
		amt := base / 2
		if amt < 1 && base > 0 {
			amt = base
		}
		res.AmountMinor = amt
		res.SuggestedDescription = "Partial refund"
		res.IsFullRefund = false
		return res
	}

	if strings.Contains(filename, "full") && !req.HasActiveRefunds {
		res.AmountMinor = req.ParentAmountMinor
		res.SuggestedDescription = "Full refund"
		res.IsFullRefund = true
		return res
	}

	for _, c := range req.CandidateItems {
		if c.RemainingQuantity <= 0 || strings.TrimSpace(c.ExpenseItemID) == "" {
			continue
		}
		qty := max(c.Quantity, 1)
		unitMinor := c.AmountMinor / int64(qty)
		if unitMinor <= 0 {
			unitMinor = c.AmountMinor
		}
		if base > 0 && unitMinor > base {
			unitMinor = base
		}
		if strings.Contains(filename, "fee") && unitMinor > 200 {
			unitMinor -= 200
			res.Note = "Return shipping fee deducted"
		}
		res.AmountMinor = unitMinor
		res.SuggestedDescription = "Return: " + c.Name
		res.MatchedItems = []MatchedRefundItem{{
			ExpenseItemID: c.ExpenseItemID,
			Quantity:      1,
		}}
		return res
	}

	if !req.HasActiveRefunds {
		res.AmountMinor = req.ParentAmountMinor
		res.SuggestedDescription = "Full refund"
		res.IsFullRefund = true
	} else {
		amt := base / 2
		if amt < 1 && base > 0 {
			amt = base
		}
		res.AmountMinor = amt
		res.SuggestedDescription = "Partial refund"
		res.IsFullRefund = false
	}
	return res
}

// NormalizeRefundExtraction validates and sanitizes a RefundExtractionResult against the parent expense.
func NormalizeRefundExtraction(res RefundExtractionResult, req RefundExtractRequest) RefundExtractionResult {
	curr := strings.ToUpper(strings.TrimSpace(req.Currency))
	if curr == "" {
		curr = ledger.DefaultCurrency
	}

	res.RefundDate = sanitizeISODate(res.RefundDate)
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
		warnings = append(warnings, MockRefundWarningText)
	}

	if res.AmountMinor < 0 {
		if res.AmountMinor == -1<<63 {
			res.AmountMinor = ledger.MaxLedgerAmountMinor
		} else {
			res.AmountMinor = -res.AmountMinor
		}
		warnings = appendUnique(warnings, "Converted negative refund amount from receipt to a positive credit amount.")
	}
	if res.AmountMinor > ledger.MaxLedgerAmountMinor {
		res.AmountMinor = ledger.MaxLedgerAmountMinor
		warnings = appendUnique(warnings, "Refund amount exceeded maximum ledger limit and was capped.")
	}
	if req.RemainingRefundableMinor > 0 && res.AmountMinor > req.RemainingRefundableMinor {
		warnings = appendUnique(warnings, fmt.Sprintf(
			"Extracted refund amount (%s) exceeds the remaining refundable balance (%s) — please review before saving.",
			ledger.FormatMinorCurrency(res.AmountMinor, curr),
			ledger.FormatMinorCurrency(req.RemainingRefundableMinor, curr),
		))
	}

	byID := make(map[string]RefundCandidateItem, len(req.CandidateItems))
	for _, c := range req.CandidateItems {
		if c.RemainingQuantity > 0 && strings.TrimSpace(c.ExpenseItemID) != "" {
			byID[c.ExpenseItemID] = c
		}
	}

	qtyByID := make(map[string]int, len(res.MatchedItems))
	order := make([]string, 0, len(res.MatchedItems))
	for _, m := range res.MatchedItems {
		id := strings.TrimSpace(m.ExpenseItemID)
		cand, ok := byID[id]
		if !ok {
			warnings = appendUnique(warnings, "Skipped an unrecognized or already-refunded item from the receipt.")
			continue
		}
		qty := m.Quantity
		if qty < 1 {
			qty = 1
		}
		if _, exists := qtyByID[id]; !exists {
			order = append(order, id)
		}
		rem := cand.RemainingQuantity - qtyByID[id]
		if qty > rem {
			qtyByID[id] = cand.RemainingQuantity
			warnings = appendUnique(warnings, fmt.Sprintf("Capped returned quantity for %q to %d remaining.", cand.Name, cand.RemainingQuantity))
		} else {
			qtyByID[id] += qty
		}
	}

	cleanMatched := make([]MatchedRefundItem, 0, len(order))
	for _, id := range order {
		cleanMatched = append(cleanMatched, MatchedRefundItem{
			ExpenseItemID: id,
			Quantity:      qtyByID[id],
		})
	}
	res.MatchedItems = cleanMatched

	switch {
	case len(cleanMatched) > 0:
		res.SuggestedMode = string(ledger.RefundItems)
	case (res.IsFullRefund || (res.AmountMinor > 0 && res.AmountMinor == req.ParentAmountMinor)) && !req.HasActiveRefunds:
		res.SuggestedMode = string(ledger.RefundFull)
	default:
		res.SuggestedMode = string(ledger.RefundProportional)
	}

	res.SuggestedDescription = truncateUTF8Runes(strings.TrimSpace(res.SuggestedDescription), maxRefundDescRunes)
	res.Note = truncateUTF8Runes(strings.TrimSpace(res.Note), maxRefundNoteRunes)
	res.Warnings = warnings
	return res
}

func truncateUTF8Runes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return strings.TrimSpace(s[:i])
		}
		count++
	}
	return s
}
