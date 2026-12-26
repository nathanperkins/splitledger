-- Track activity provenance (web vs. MCP/OAuth AI agent) and snapshot client name (#225).

ALTER TABLE activity_logs ADD COLUMN source TEXT CHECK (source IS NULL OR source IN ('web', 'mcp'));
ALTER TABLE activity_logs ADD COLUMN oauth_client_name TEXT;
