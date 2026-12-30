package api

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
)

func TestMapTxError(t *testing.T) {
	t.Run("nil error returns nil", func(t *testing.T) {
		if got := mapTxError(nil, "op failed", "failed"); got != nil {
			t.Fatalf("mapTxError(nil) = %v, want nil", got)
		}
	})

	t.Run("huma.StatusError passes through unchanged", func(t *testing.T) {
		orig := huma.Error404NotFound("group not found")
		got := mapTxError(orig, "load group failed", "failed to load group")
		if got != orig { //nolint:errorlint // intentionally asserts exact error identity
			t.Fatalf("mapTxError returned %v, want exact original %v", got, orig)
		}
		var statusErr huma.StatusError
		if !errors.As(got, &statusErr) || statusErr.GetStatus() != http.StatusNotFound {
			t.Fatalf("expected 404 StatusError, got %v", got)
		}
	})

	t.Run("wrapped huma.StatusError passes through unchanged", func(t *testing.T) {
		inner := huma.Error409Conflict("already exists")
		wrapped := fmt.Errorf("create row: %w", inner)
		got := mapTxError(wrapped, "create row failed", "failed to create row")
		if got != wrapped { //nolint:errorlint // intentionally asserts exact error identity
			t.Fatalf("mapTxError returned %v, want exact wrapped error %v", got, wrapped)
		}
		var statusErr huma.StatusError
		if !errors.As(got, &statusErr) || statusErr.GetStatus() != http.StatusConflict {
			t.Fatalf("expected 409 StatusError, got %v", got)
		}
	})

	t.Run("unexpected error logs context and returns sanitized 500", func(t *testing.T) {
		var buf bytes.Buffer
		prevOut := log.Writer()
		prevFlags := log.Flags()
		log.SetOutput(&buf)
		log.SetFlags(0)
		defer func() {
			log.SetOutput(prevOut)
			log.SetFlags(prevFlags)
		}()

		boom := errors.New("sqlite busy: secret detail")
		got := mapTxError(boom, "update widget failed", "failed to update widget")

		var statusErr huma.StatusError
		if !errors.As(got, &statusErr) {
			t.Fatalf("expected huma.StatusError, got %T (%v)", got, got)
		}
		if statusErr.GetStatus() != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", statusErr.GetStatus())
		}
		if statusErr.Error() != "failed to update widget" {
			t.Fatalf("message = %q, want %q", statusErr.Error(), "failed to update widget")
		}
		if strings.Contains(statusErr.Error(), "secret detail") {
			t.Fatalf("unexpected error leaked internal detail: %q", statusErr.Error())
		}
		wantLog := "update widget failed: sqlite busy: secret detail"
		if !strings.Contains(buf.String(), wantLog) {
			t.Fatalf("log output = %q, want substring %q", buf.String(), wantLog)
		}
	})

	t.Run("unexpected error with empty logCtx skips logging", func(t *testing.T) {
		var buf bytes.Buffer
		prevOut := log.Writer()
		log.SetOutput(&buf)
		defer log.SetOutput(prevOut)

		got := mapTxError(errors.New("boom"), "", "failed")
		var statusErr huma.StatusError
		if !errors.As(got, &statusErr) || statusErr.GetStatus() != http.StatusInternalServerError {
			t.Fatalf("expected 500 StatusError, got %v", got)
		}
		if buf.Len() != 0 {
			t.Fatalf("expected empty log output, got %q", buf.String())
		}
	})
}

func TestAsHumaStatusError(t *testing.T) {
	if se, ok := asHumaStatusError(nil); ok || se != nil {
		t.Fatalf("asHumaStatusError(nil) = (%v, %v), want (nil, false)", se, ok)
	}
	if se, ok := asHumaStatusError(errors.New("plain")); ok || se != nil {
		t.Fatalf("asHumaStatusError(plain) = (%v, %v), want (nil, false)", se, ok)
	}
	inner := huma.Error409Conflict("conflict")
	se, ok := asHumaStatusError(fmt.Errorf("wrap: %w", inner))
	if !ok || se.GetStatus() != http.StatusConflict {
		t.Fatalf("asHumaStatusError(wrapped 409) = (%v, %v), want (409, true)", se, ok)
	}
}

func TestMapMCPTxError(t *testing.T) {
	t.Run("huma.StatusError delegates to mcpFromHumaError", func(t *testing.T) {
		orig := huma.Error404NotFound("expense not found")
		res, out, err := mapMCPTxError(fmt.Errorf("wrap: %w", orig), "mcp op failed", "fallback")
		if err != nil {
			t.Fatalf("expected nil transport err for 404, got %v", err)
		}
		if out != nil || res == nil || !res.IsError {
			t.Fatalf("expected error CallToolResult with nil out, got res=%v out=%v", res, out)
		}
	})

	t.Run("unexpected error logs context and returns sanitized terminal internal_error", func(t *testing.T) {
		var buf bytes.Buffer
		prevOut := log.Writer()
		prevFlags := log.Flags()
		log.SetOutput(&buf)
		log.SetFlags(0)
		defer func() {
			log.SetOutput(prevOut)
			log.SetFlags(prevFlags)
		}()

		res, out, err := mapMCPTxError(errors.New("sqlite busy: secret"), "mcp load failed", "failed to load")
		if res != nil || out != nil {
			t.Fatalf("expected nil res/out, got res=%v out=%v", res, out)
		}
		if err == nil {
			t.Fatal("expected terminal JSON-RPC error, got nil")
		}
		if strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "failed to load") {
			t.Fatalf("unexpected error text: %q", err.Error())
		}
		wantLog := "mcp load failed: sqlite busy: secret"
		if !strings.Contains(buf.String(), wantLog) {
			t.Fatalf("log output = %q, want substring %q", buf.String(), wantLog)
		}
	})
}
