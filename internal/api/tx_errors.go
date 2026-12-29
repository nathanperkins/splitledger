package api

import (
	"errors"
	"log"

	"github.com/danielgtaylor/huma/v2"
)

// mapTxError translates transaction errors into HTTP-facing Huma errors.
// It returns nil for a nil error, preserves err unchanged if it is or wraps
// a huma.StatusError, and otherwise returns a 500 Internal Server Error with
// fallbackMsg without exposing the underlying error text.
//
// When logCtx is non-empty, unexpected errors are logged as "<logCtx>: <err>"
// before returning the 500 error.
func mapTxError(err error, logCtx, fallbackMsg string) error {
	if err == nil {
		return nil
	}
	var statusErr huma.StatusError
	if errors.As(err, &statusErr) {
		return err
	}
	if logCtx != "" {
		log.Printf("%s: %v", logCtx, err)
	}
	return huma.Error500InternalServerError(fallbackMsg)
}
