-- Persisted daily data reconciliation status and active finding alert-dedup state (#281).

CREATE TABLE IF NOT EXISTS reconciliation_state (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    last_run_at TEXT,
    duration_ms INTEGER NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    status TEXT NOT NULL DEFAULT 'never_run' CHECK (status IN ('never_run', 'ok', 'findings')),
    checks_json TEXT NOT NULL DEFAULT '[]',
    total_findings INTEGER NOT NULL DEFAULT 0 CHECK (total_findings >= 0),
    last_alert_at TEXT
);

CREATE TABLE IF NOT EXISTS reconciliation_findings (
    fingerprint TEXT PRIMARY KEY,
    check_name TEXT NOT NULL,
    severity TEXT NOT NULL CHECK (severity IN ('warning', 'error')),
    group_id TEXT,
    entity_id TEXT,
    summary TEXT NOT NULL,
    expected_minor INTEGER,
    actual_minor INTEGER,
    first_seen_at TEXT NOT NULL,
    last_seen_at TEXT NOT NULL,
    alerted_severity TEXT CHECK (alerted_severity IS NULL OR alerted_severity IN ('warning', 'error'))
);

CREATE INDEX IF NOT EXISTS idx_reconciliation_findings_check
    ON reconciliation_findings(check_name, severity, fingerprint);
