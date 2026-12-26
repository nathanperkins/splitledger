-- OAuth 2.1 authorization server tables for remote MCP integration (#173).

CREATE TABLE IF NOT EXISTS oauth_clients (
    id TEXT PRIMARY KEY,
    client_name TEXT NOT NULL,
    client_secret_hash TEXT,
    redirect_uris_json TEXT NOT NULL,
    token_endpoint_auth_method TEXT NOT NULL CHECK (
        token_endpoint_auth_method IN ('none', 'client_secret_post', 'client_secret_basic')
    ),
    created_at TEXT NOT NULL,
    last_used_at TEXT
);

CREATE TABLE IF NOT EXISTS oauth_pending_auths (
    id TEXT PRIMARY KEY,
    client_id TEXT NOT NULL REFERENCES oauth_clients(id) ON DELETE CASCADE,
    redirect_uri TEXT NOT NULL,
    state TEXT NOT NULL,
    scope TEXT NOT NULL,
    code_challenge TEXT NOT NULL,
    resource TEXT,
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS oauth_auth_codes (
    code_hash TEXT PRIMARY KEY,
    client_id TEXT NOT NULL REFERENCES oauth_clients(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    redirect_uri TEXT NOT NULL,
    scope TEXT NOT NULL,
    code_challenge TEXT NOT NULL,
    resource TEXT,
    expires_at TEXT NOT NULL,
    used_at TEXT,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS oauth_tokens (
    id TEXT PRIMARY KEY,
    client_id TEXT NOT NULL REFERENCES oauth_clients(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source_code_hash TEXT,
    scope TEXT NOT NULL,
    access_token_hash TEXT NOT NULL UNIQUE,
    refresh_token_hash TEXT NOT NULL UNIQUE,
    access_expires_at TEXT NOT NULL,
    refresh_expires_at TEXT NOT NULL,
    revoked_at TEXT,
    created_at TEXT NOT NULL,
    last_used_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_oauth_tokens_user_revoked
    ON oauth_tokens(user_id, revoked_at);

CREATE INDEX IF NOT EXISTS idx_oauth_tokens_source_code_hash
    ON oauth_tokens(source_code_hash);

CREATE INDEX IF NOT EXISTS idx_oauth_tokens_access_expires_at
    ON oauth_tokens(access_expires_at);

CREATE INDEX IF NOT EXISTS idx_oauth_auth_codes_expires_at
    ON oauth_auth_codes(expires_at);

CREATE INDEX IF NOT EXISTS idx_oauth_pending_auths_expires_at
    ON oauth_pending_auths(expires_at);
