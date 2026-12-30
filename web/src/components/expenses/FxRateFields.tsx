import { useEffect, useRef, useState } from 'react';
import { api, type FXRateResponse } from '../../api/client';
import {
  convertMinorWithRate,
  formatFxSourceLabel,
  formatMinor,
  isValidPositiveDecimalRate,
  normalizeCurrency,
  type SupportedCurrency,
} from '../../lib/money';

const ISO_DATE_RE = /^\d{4}-\d{2}-\d{2}$/;

export interface UseFxRateResult {
  fetchedRate: FXRateResponse | null;
  loading: boolean;
  error: string | null;
  retry: () => void;
}

export function useFxRate(
  baseCurrency: string,
  quoteCurrency: string,
  date: string,
  enabled = true,
): UseFxRateResult {
  const base = normalizeCurrency(baseCurrency);
  const quote = normalizeCurrency(quoteCurrency);
  const trimmedDate = date.trim();
  const shouldFetch = enabled && base !== quote && ISO_DATE_RE.test(trimmedDate);

  const [fetchedRate, setFetchedRate] = useState<FXRateResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [errorState, setErrorState] = useState<{ key: string; message: string } | null>(null);
  const [retryToken, setRetryToken] = useState(0);
  const reqSeqRef = useRef(0);
  const requestKey = `${base}:${quote}:${trimmedDate}`;

  useEffect(() => {
    if (!shouldFetch) {
      reqSeqRef.current += 1;
      setFetchedRate(null);
      setLoading(false);
      setErrorState(null);
      return;
    }

    const seq = ++reqSeqRef.current;
    const ac = new AbortController();
    setLoading(true);
    setErrorState(null);

    const timer = window.setTimeout(() => {
      api
        .getFxRate(base, quote, trimmedDate, ac.signal)
        .then((res) => {
          if (reqSeqRef.current !== seq) {
            return;
          }
          setFetchedRate(res);
          setErrorState(null);
          setLoading(false);
        })
        .catch((err) => {
          if (ac.signal.aborted || reqSeqRef.current !== seq) {
            return;
          }
          setFetchedRate(null);
          setErrorState({
            key: requestKey,
            message:
              err instanceof Error && err.message
                ? err.message
                : 'Could not fetch exchange rate. Enter a manual rate override below.',
          });
          setLoading(false);
        });
    }, 180);

    return () => {
      window.clearTimeout(timer);
      ac.abort();
    };
  }, [shouldFetch, base, quote, trimmedDate, requestKey, retryToken]);

  const matchesCurrent =
    fetchedRate != null &&
    fetchedRate.base.toUpperCase() === base &&
    fetchedRate.quote.toUpperCase() === quote &&
    fetchedRate.requested_date === trimmedDate;

  const errorMatchesCurrent = errorState != null && errorState.key === requestKey;

  return {
    fetchedRate: shouldFetch && matchesCurrent ? fetchedRate : null,
    loading: shouldFetch ? loading : false,
    error: shouldFetch && errorMatchesCurrent ? errorState.message : null,
    retry: () => setRetryToken((t) => t + 1),
  };
}

export interface FxRateFieldsProps {
  idPrefix: string;
  sourceCurrency: SupportedCurrency;
  targetCurrency: SupportedCurrency;
  sourceAmountMinor: number | null;
  fetchedRate: FXRateResponse | null;
  loading: boolean;
  fetchError: string | null;
  manualRate: string;
  onManualRateChange: (value: string) => void;
  onRetryFetch?: () => void;
  disabled?: boolean;
  previewLabel?: string;
}

export function FxRateFields({
  idPrefix,
  sourceCurrency,
  targetCurrency,
  sourceAmountMinor,
  fetchedRate,
  loading,
  fetchError,
  manualRate,
  onManualRateChange,
  onRetryFetch,
  disabled = false,
  previewLabel = 'Converted total',
}: FxRateFieldsProps) {
  const hasManual = manualRate.trim() !== '';
  const manualValid = !hasManual || isValidPositiveDecimalRate(manualRate);
  const activeRate = hasManual
    ? manualValid
      ? manualRate.trim()
      : null
    : fetchedRate &&
        fetchedRate.base.toUpperCase() === sourceCurrency &&
        fetchedRate.quote.toUpperCase() === targetCurrency
      ? fetchedRate.rate
      : null;

  const convertedMinor =
    sourceAmountMinor != null && sourceAmountMinor > 0 && activeRate
      ? convertMinorWithRate(sourceAmountMinor, sourceCurrency, targetCurrency, activeRate)
      : null;

  const roundsToZero =
    sourceAmountMinor != null &&
    sourceAmountMinor > 0 &&
    activeRate != null &&
    convertedMinor === null;

  const isPriorBusinessDay =
    !hasManual && fetchedRate != null && fetchedRate.effective_date < fetchedRate.requested_date;

  const manualInputId = `${idPrefix}-fx-manual-rate`;
  const manualErrorId = `${idPrefix}-fx-manual-rate-error`;
  const hintId = `${idPrefix}-fx-manual-rate-hint`;

  return (
    <div className="fx-panel">
      <div className="fx-live-region" aria-live="polite">
        <div className="fx-panel-header">
          <div className="fx-rate-line">
            {loading ? (
              <span className="hint">
                Looking up {sourceCurrency} → {targetCurrency} rate…
              </span>
            ) : hasManual && manualValid ? (
              <span className="fx-rate-value">
                <span className="badge badge-accent">Manual</span>{' '}
                <span className="mono">
                  1 {sourceCurrency} = {manualRate.trim()} {targetCurrency}
                </span>
              </span>
            ) : fetchedRate ? (
              <span className="fx-rate-value">
                <span className="mono">
                  1 {sourceCurrency} = {fetchedRate.rate} {targetCurrency}
                </span>
                <span className="hint">
                  {' '}
                  · {fetchedRate.effective_date} ({formatFxSourceLabel(fetchedRate.source)})
                </span>
              </span>
            ) : fetchError ? (
              <span className="fx-error-inline" role="alert">
                Rate lookup failed: {fetchError}
                {onRetryFetch && (
                  <>
                    {' '}
                    <button
                      type="button"
                      className="fx-inline-btn"
                      onClick={onRetryFetch}
                      disabled={disabled}
                    >
                      Retry
                    </button>
                  </>
                )}
              </span>
            ) : (
              <span className="hint">
                Select a valid date to fetch the {sourceCurrency} → {targetCurrency} rate.
              </span>
            )}
          </div>

          {convertedMinor != null && (
            <div className="fx-converted-preview">
              <span className="hint">{previewLabel}:</span>{' '}
              <strong className="mono tabular">
                ≈ {formatMinor(convertedMinor, targetCurrency)}
              </strong>
            </div>
          )}
        </div>

        {isPriorBusinessDay && fetchedRate && (
          <p className="fx-prior-day-note">
            Weekend/holiday: using prior business day rate from{' '}
            <span className="mono">{fetchedRate.effective_date}</span> (requested{' '}
            <span className="mono">{fetchedRate.requested_date}</span>).
          </p>
        )}
      </div>

      {roundsToZero && (
        <p className="fx-error-inline" role="alert">
          Converted amount rounds to {formatMinor(0, targetCurrency)} and cannot be saved. Increase
          the amount or adjust the rate.
        </p>
      )}

      <div className="fx-manual-row">
        <label htmlFor={manualInputId}>Manual rate override (optional)</label>
        <div className="fx-manual-controls">
          <input
            id={manualInputId}
            type="text"
            inputMode="decimal"
            className="input input-compact mono tabular"
            value={manualRate}
            onChange={(e) => onManualRateChange(e.target.value)}
            placeholder={
              fetchedRate?.rate
                ? `e.g. ${fetchedRate.rate}`
                : sourceCurrency === 'JPY'
                  ? 'e.g. 0.00649'
                  : 'e.g. 154.25'
            }
            disabled={disabled}
            aria-invalid={hasManual && !manualValid ? true : undefined}
            aria-describedby={hasManual && !manualValid ? `${manualErrorId} ${hintId}` : hintId}
          />
          {hasManual && (
            <button
              type="button"
              className="btn btn-sm fx-clear-btn"
              onClick={() => onManualRateChange('')}
              disabled={disabled}
            >
              {fetchedRate ? 'Use fetched rate' : 'Clear override'}
            </button>
          )}
        </div>
        <span id={hintId} className="hint">
          {fetchError && !hasManual
            ? 'Provider lookup unavailable — enter a manual rate override to continue.'
            : `1 ${sourceCurrency} in ${targetCurrency}. Overrides apply only to this record.`}
        </span>
        {hasManual && !manualValid && (
          <span id={manualErrorId} className="fx-error-inline" role="alert">
            Enter a positive decimal number (no signs or scientific notation).
          </span>
        )}
      </div>
    </div>
  );
}
