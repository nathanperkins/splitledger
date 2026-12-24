package api

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeFilenameHint(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"windows_path_and_ctrl_and_bidi", `C:\Users\Alex\stmt` + "\x00\r\n\x7f\u202e\u2066" + ".csv", "stmt.csv"},
		{"unix_traversal", "../../etc/passwd", "passwd"},
		{"dot_only", "   ...   ", "..."},
		{"empty_slash", "/", ""},
		{"empty_backslash", `\`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeFilenameHint(tc.in); got != tc.want {
				t.Fatalf("sanitizeFilenameHint(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	// Rune-safe truncation on multibyte filename.
	long := strings.Repeat("é", maxImportFilenameBytes) + ".csv"
	got := sanitizeFilenameHint(long)
	if len(got) > maxImportFilenameBytes || !utf8.ValidString(got) {
		t.Fatalf("truncated filename invalid: len=%d valid=%t", len(got), utf8.ValidString(got))
	}
}
