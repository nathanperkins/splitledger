package api

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/nathanperkins/splitledger/internal/auth"
)

// DefaultMCPHistoryDays is the default rolling day floor for detailed item visibility on /mcp.
const DefaultMCPHistoryDays = 100

// MCPConfig holds validated runtime configuration for the Remote MCP Server and OAuth 2.1 endpoints.
type MCPConfig struct {
	Enabled     bool
	PublicURL   string
	HistoryDays int
}

// ResolvePublicURL validates and normalizes an optional PUBLIC_URL origin string.
func ResolvePublicURL(env, rawPublicURL string) (string, error) {
	pub := strings.TrimRight(strings.TrimSpace(rawPublicURL), "/")
	if pub == "" {
		return "", nil
	}
	normEnv := strings.ToLower(strings.TrimSpace(env))
	isProd := normEnv == "production"

	u, err := url.Parse(pub)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return "", fmt.Errorf("PUBLIC_URL must be a valid origin URL")
	}
	if u.User != nil {
		return "", fmt.Errorf("PUBLIC_URL must not contain userinfo")
	}
	if u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return "", fmt.Errorf("PUBLIC_URL must not contain a path, query, or fragment")
	}

	switch u.Scheme {
	case "https":
		// Allowed in all environments.
	case "http":
		if isProd {
			return "", fmt.Errorf("PUBLIC_URL must use https:// when ENV=production and MCP_ENABLED=true")
		}
		host := u.Hostname()
		if host != "localhost" && host != "127.0.0.1" {
			return "", fmt.Errorf("PUBLIC_URL with http:// is only allowed for localhost or 127.0.0.1 in non-production environments")
		}
	default:
		return "", fmt.Errorf("PUBLIC_URL must use https:// (or http://localhost / http://127.0.0.1 in non-production)")
	}

	if port := u.Port(); port != "" {
		portNum, err := strconv.Atoi(port)
		if err != nil || portNum < 1 || portNum > 65535 {
			return "", fmt.Errorf("PUBLIC_URL has an invalid port")
		}
	}

	return u.Scheme + "://" + u.Host, nil
}

// ResolveMCPConfig validates and normalizes MCP_ENABLED, PUBLIC_URL, and MCP_HISTORY_DAYS.
func ResolveMCPConfig(env, rawEnabled, rawPublicURL, rawHistoryDays string, oauthCfg auth.OAuthConfig) (MCPConfig, error) {
	cfg := MCPConfig{
		HistoryDays: DefaultMCPHistoryDays,
	}

	if trimmedDays := strings.TrimSpace(rawHistoryDays); trimmedDays != "" {
		days, err := strconv.Atoi(trimmedDays)
		if err != nil || days < 1 {
			return MCPConfig{}, fmt.Errorf("MCP_HISTORY_DAYS must be a positive integer (>= 1)")
		}
		cfg.HistoryDays = days
	}

	trimmedEnabled := strings.TrimSpace(rawEnabled)
	if trimmedEnabled == "" {
		return cfg, nil
	}
	enabled, err := strconv.ParseBool(trimmedEnabled)
	if err != nil {
		return MCPConfig{}, fmt.Errorf("MCP_ENABLED must be a boolean (got %q)", trimmedEnabled)
	}
	if !enabled {
		return cfg, nil
	}
	cfg.Enabled = true

	normEnv := strings.ToLower(strings.TrimSpace(env))
	isProd := normEnv == "production"

	pub, err := ResolvePublicURL(env, rawPublicURL)
	if err != nil {
		return MCPConfig{}, err
	}
	if pub == "" {
		return MCPConfig{}, fmt.Errorf("PUBLIC_URL is required when MCP_ENABLED=true")
	}

	if isProd && !oauthCfg.Configured() {
		return MCPConfig{}, fmt.Errorf("Google OAuth (GOOGLE_CLIENT_ID, GOOGLE_CLIENT_SECRET, GOOGLE_REDIRECT_URL) must be configured in production when MCP_ENABLED=true")
	}

	cfg.PublicURL = pub
	return cfg, nil
}

// ResolveMCPIconURL validates the optional MCP_ICON_URL environment variable.
func ResolveMCPIconURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] <= 0x20 || trimmed[i] == 0x7f {
			return "", fmt.Errorf("MCP_ICON_URL must not contain whitespace or control characters")
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return "", fmt.Errorf("MCP_ICON_URL must be a valid https:// URL")
	}
	if u.Scheme != "https" {
		return "", fmt.Errorf("MCP_ICON_URL must use https://")
	}
	if u.User != nil {
		return "", fmt.Errorf("MCP_ICON_URL must not contain userinfo")
	}
	if u.Fragment != "" || u.RawFragment != "" {
		return "", fmt.Errorf("MCP_ICON_URL must not contain a fragment")
	}
	return u.String(), nil
}
