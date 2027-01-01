package buildinfo

import (
	"fmt"
	"runtime/debug"
	"strings"
)

// Version and Commit may be injected at link time via:
// -ldflags "-X github.com/nathanperkins/splitledger/internal/buildinfo.Version=... -X github.com/nathanperkins/splitledger/internal/buildinfo.Commit=..."
var (
	Version = ""
	Commit  = ""
)

// Info describes the compiled application's release version and source commit.
type Info struct {
	Version string
	Commit  string
}

// Label formats Info for logs and human-readable display.
func (i Info) Label() string {
	v := strings.TrimSpace(i.Version)
	c := strings.TrimSpace(i.Commit)
	switch {
	case v != "" && c != "" && v != c:
		return fmt.Sprintf("%s (%s)", v, c)
	case v != "":
		return v
	case c != "":
		return c
	default:
		return "dev"
	}
}

// Resolve returns build metadata preferring link-time overrides and falling back
// to VCS build info stamped by the Go toolchain.
func Resolve() Info {
	var vcsRevision string
	var vcsModified bool
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				vcsRevision = s.Value
			case "vcs.modified":
				vcsModified = s.Value == "true"
			}
		}
	}
	return resolveFrom(Version, Commit, vcsRevision, vcsModified)
}

func resolveFrom(version, commit, vcsRevision string, vcsModified bool) Info {
	v := sanitizeValue(version)
	c := normalizeCommit(commit)
	if c == "" && vcsRevision != "" {
		c = normalizeCommit(vcsRevision)
		if c != "" && vcsModified && !strings.HasSuffix(c, "-dirty") {
			c += "-dirty"
		}
	}
	return Info{Version: v, Commit: c}
}

func sanitizeValue(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for _, r := range trimmed {
		if r > 0x20 && r < 0x7f {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func normalizeCommit(raw string) string {
	cleaned := sanitizeValue(raw)
	if cleaned == "" {
		return ""
	}
	suffix := ""
	base := cleaned
	if strings.HasSuffix(cleaned, "-dirty") {
		suffix = "-dirty"
		base = strings.TrimSuffix(cleaned, "-dirty")
	}
	if base == "" {
		return ""
	}
	if isHex(base) {
		base = strings.ToLower(base)
		if len(base) >= 8 {
			base = base[:7]
		}
	}
	return base + suffix
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return len(s) > 0
}
