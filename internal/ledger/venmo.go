package ledger

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const defaultVenmoNote = "SplitLedger settle up"

var validVenmoHandleRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// VenmoLinks contains validated, properly encoded Venmo payment URLs for mobile and desktop.
type VenmoLinks struct {
	Handle          string
	AmountFormatted string
	Note            string
	MobileDeepLink  string
	DesktopURL      string
}

// BuildVenmoLinks validates recipientHandle and amountMinor and returns a mobile deep link
// and desktop web fallback URL with percent-encoded query parameters.
func BuildVenmoLinks(recipientHandle string, amountMinor int64, note string) (VenmoLinks, error) {
	handle := strings.TrimSpace(recipientHandle)
	handle = strings.TrimPrefix(handle, "@")
	handle = strings.TrimSpace(handle)
	if !validVenmoHandleRe.MatchString(handle) {
		return VenmoLinks{}, fmt.Errorf("invalid Venmo handle %q: must match ^[A-Za-z0-9_-]+$", recipientHandle)
	}
	if amountMinor <= 0 {
		return VenmoLinks{}, fmt.Errorf("invalid Venmo amount: must be positive, got %d", amountMinor)
	}

	resolvedNote := strings.TrimSpace(note)
	if resolvedNote == "" {
		resolvedNote = defaultVenmoNote
	}
	encodedNote := strings.ReplaceAll(url.QueryEscape(resolvedNote), "+", "%20")
	amountFormatted := fmt.Sprintf("%d.%02d", amountMinor/100, amountMinor%100)

	return VenmoLinks{
		Handle:          handle,
		AmountFormatted: amountFormatted,
		Note:            resolvedNote,
		MobileDeepLink:  fmt.Sprintf("venmo://paycharge?txn=pay&recipients=%s&amount=%s&note=%s", handle, amountFormatted, encodedNote),
		DesktopURL:      fmt.Sprintf("https://venmo.com/%s?txn=pay&amount=%s&note=%s", handle, amountFormatted, encodedNote),
	}, nil
}
