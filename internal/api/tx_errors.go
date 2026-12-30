package api

import (
	"errors"
	"log"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// asHumaStatusError unwraps err into a huma.StatusError when present.
func asHumaStatusError(err error) (huma.StatusError, bool) {
	var statusErr huma.StatusError
	if errors.As(err, &statusErr) {
		return statusErr, true
	}
	return nil, false
}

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
	if _, ok := asHumaStatusError(err); ok {
		return err
	}
	if logCtx != "" {
		log.Printf("%s: %v", logCtx, err)
	}
	return huma.Error500InternalServerError(fallbackMsg)
}

// mapMCPTxError translates transaction errors into MCP tool results.
// If err is or wraps a huma.StatusError, it delegates to mcpFromHumaError;
// otherwise it logs "<logCtx>: <err>" (when logCtx is non-empty) and returns
// a terminal internal_error JSON-RPC error with fallbackMsg.
func mapMCPTxError(err error, logCtx, fallbackMsg string) (*mcp.CallToolResult, any, error) {
	if _, ok := asHumaStatusError(err); ok {
		return mcpFromHumaError(err)
	}
	if logCtx != "" {
		log.Printf("%s: %v", logCtx, err)
	}
	return nil, nil, mcpTerminalJSONRPCError("internal_error", fallbackMsg)
}
