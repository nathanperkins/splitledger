-- name: GetFXRate :one
SELECT * FROM fx_rates
WHERE base_currency = ? AND quote_currency = ? AND rate_date = ?;

-- name: UpsertFXRate :exec
INSERT INTO fx_rates (
    base_currency, quote_currency, rate_date, effective_date, rate_text, source, fetched_at
)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (base_currency, quote_currency, rate_date) DO UPDATE SET
    effective_date = excluded.effective_date,
    rate_text = excluded.rate_text,
    source = excluded.source,
    fetched_at = excluded.fetched_at
WHERE fx_rates.source <> 'manual';
