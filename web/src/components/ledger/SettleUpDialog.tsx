import { useEffect, useState, type FormEvent } from 'react';
import {
  api,
  ApiError,
  type CreateSettlementInput,
  type GroupDetailDTO,
  type LedgerResponse,
  type VenmoLinkResponse,
} from '../../api/client';
import { todayPlainDate } from '../../lib/dates';
import type { LocalSettlementDraft } from '../../lib/localDrafts';
import {
  convertMinorWithRate,
  currencyInputMode,
  currencyInputPlaceholder,
  currencyLabel,
  currencySymbol,
  formatMinor,
  isValidPositiveDecimalRate,
  minorToInputValue,
  normalizeCurrency,
  parseDecimalToMinor,
  SUPPORTED_CURRENCIES,
  type SupportedCurrency,
} from '../../lib/money';
import { DiscardChangesDialog } from '../ui/ConfirmDialog';
import { FxRateFields, useFxRate } from '../expenses/FxRateFields';
import { ModalDialog } from '../ui/ModalDialog';
import {
  buildSettlementDraftRecord,
  findPairBalanceMinor,
  SettlementDraftBanner,
} from './settlementDraftHelpers';

interface SettleUpDialogProps {
  open: boolean;
  onClose: () => void;
  group: GroupDetailDTO;
  ledger: LedgerResponse;
  currentUserId: string;
  onSettled: () => void;
  offline?: boolean;
  snapshotSavedAt?: string | null;
  draft?: LocalSettlementDraft | null;
  onSaveDraft?: (draft: LocalSettlementDraft) => { ok: true } | { ok: false; error: string } | void;
  onDraftPosted?: (draftId: string) => void;
}

export function SettleUpDialog({
  open,
  onClose,
  group,
  ledger,
  currentUserId,
  onSettled,
  offline = false,
  snapshotSavedAt = null,
  draft = null,
  onSaveDraft,
  onDraftPosted,
}: SettleUpDialogProps) {
  const groupCurrency = normalizeCurrency(ledger.currency ?? group.currency);
  const zeroStr = formatMinor(0, groupCurrency);
  const [isDirty, setIsDirty] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [confirmDiscardOpen, setConfirmDiscardOpen] = useState(false);
  const title = draft
    ? offline
      ? 'Edit Settlement Draft'
      : 'Review Settlement Draft'
    : ledger.your_balance_minor < 0
      ? groupCurrency === 'USD' && !offline
        ? 'Settle Up (Venmo)'
        : 'Settle Up'
      : 'Record Payment';

  const requestClose = () => {
    if (submitting) {
      return;
    }
    if (isDirty) {
      setConfirmDiscardOpen(true);
      return;
    }
    onClose();
  };

  return (
    <>
      <ModalDialog
        open={open}
        dirty={isDirty}
        disableClose={submitting}
        onCloseRequest={requestClose}
        onClose={() => {
          setIsDirty(false);
          setSubmitting(false);
          setConfirmDiscardOpen(false);
          onClose();
        }}
        title={title}
        subtitle={`Pay externally, then mark as settled to stamp your personal settlement line when balance hits ${zeroStr}.`}
      >
        <SettleUpForm
          group={group}
          ledger={ledger}
          currentUserId={currentUserId}
          offline={offline}
          snapshotSavedAt={snapshotSavedAt}
          draft={draft}
          onSaveDraft={
            onSaveDraft
              ? (nextDraft) => {
                  const res = onSaveDraft(nextDraft);
                  if (!res || res.ok) {
                    setIsDirty(false);
                    setSubmitting(false);
                    setConfirmDiscardOpen(false);
                    onClose();
                  }
                  return res;
                }
              : undefined
          }
          onDraftPosted={onDraftPosted}
          onDirtyChange={setIsDirty}
          onSubmittingChange={setSubmitting}
          onCancel={requestClose}
          onSettled={() => {
            setIsDirty(false);
            setSubmitting(false);
            setConfirmDiscardOpen(false);
            onSettled();
          }}
        />
      </ModalDialog>
      <DiscardChangesDialog
        open={open && confirmDiscardOpen}
        onKeepEditing={() => setConfirmDiscardOpen(false)}
        onDiscard={() => {
          setConfirmDiscardOpen(false);
          setIsDirty(false);
          onClose();
        }}
      />
    </>
  );
}

function SettleUpForm({
  group,
  ledger,
  currentUserId,
  offline,
  snapshotSavedAt,
  draft,
  onSaveDraft,
  onDraftPosted,
  onDirtyChange,
  onSubmittingChange,
  onCancel,
  onSettled,
}: {
  group: GroupDetailDTO;
  ledger: LedgerResponse;
  currentUserId: string;
  offline: boolean;
  snapshotSavedAt: string | null;
  draft: LocalSettlementDraft | null;
  onSaveDraft?: (draft: LocalSettlementDraft) => { ok: true } | { ok: false; error: string } | void;
  onDraftPosted?: (draftId: string) => void;
  onDirtyChange: (dirty: boolean) => void;
  onSubmittingChange: (submitting: boolean) => void;
  onCancel: () => void;
  onSettled: () => void;
}) {
  const groupCurrency = normalizeCurrency(ledger.currency ?? group.currency);

  const defaultTransfer =
    ledger.simplified_transfers.find((t) => t.from_user_id === currentUserId) ??
    ledger.simplified_transfers.find((t) => t.to_user_id === currentUserId) ??
    ledger.simplified_transfers[0];

  const fallbackOther =
    group.members.find((m) => m.id !== currentUserId)?.id ?? group.members[0]?.id ?? '';
  const draftPayload = draft?.payload ?? null;
  const draftCurrency = draftPayload
    ? normalizeCurrency(draftPayload.currency ?? groupCurrency)
    : null;

  const [fromUserId, setFromUserId] = useState(
    () => draftPayload?.from_user_id ?? defaultTransfer?.from_user_id ?? currentUserId,
  );
  const [toUserId, setToUserId] = useState(
    () => draftPayload?.to_user_id ?? defaultTransfer?.to_user_id ?? fallbackOther,
  );
  const [currency, setCurrency] = useState<SupportedCurrency>(() => draftCurrency ?? groupCurrency);
  const [manualRate, setManualRate] = useState(() => draftPayload?.fx_rate ?? '');
  const [fetchRateOnSync, setFetchRateOnSync] = useState(() =>
    Boolean(
      draft?.fxPending ||
      (offline && draftCurrency && draftCurrency !== groupCurrency && !draftPayload?.fx_rate),
    ),
  );
  const [targetCanonicalMinor, setTargetCanonicalMinor] = useState<number>(
    () => defaultTransfer?.amount_minor ?? (Math.abs(ledger.your_balance_minor) || 0),
  );
  const [amountInput, setAmountInput] = useState(() => {
    if (draftPayload && draftCurrency) {
      return draftPayload.amount_minor > 0
        ? minorToInputValue(draftPayload.amount_minor, draftCurrency)
        : '';
    }
    return minorToInputValue(
      defaultTransfer?.amount_minor ?? (Math.abs(ledger.your_balance_minor) || 0),
      groupCurrency,
    );
  });
  const [amountTouched, setAmountTouched] = useState(() => Boolean(draftPayload));

  const venmoAllowed = groupCurrency === 'USD' && currency === 'USD';
  const [method, setMethod] = useState<'venmo' | 'zelle' | 'cash' | 'bank'>(
    () => draftPayload?.method ?? (groupCurrency === 'USD' ? 'venmo' : 'zelle'),
  );
  const [settledDate, setSettledDate] = useState(
    () => draftPayload?.settled_date ?? todayPlainDate(),
  );
  const [note, setNote] = useState(() => draftPayload?.note ?? `${group.name} settle up`);
  const [venmoLink, setVenmoLink] = useState<VenmoLinkResponse | null>(null);
  const [venmoErr, setVenmoErr] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');

  const serializeSettleForm = (vals: {
    fromUserId: string;
    toUserId: string;
    currency: SupportedCurrency;
    manualRate: string;
    fetchRateOnSync: boolean;
    amountInput: string;
    method: 'venmo' | 'zelle' | 'cash' | 'bank';
    settledDate: string;
    note: string;
  }) => JSON.stringify(vals);

  const [initialSnapshot] = useState(() =>
    serializeSettleForm({
      fromUserId,
      toUserId,
      currency,
      manualRate,
      fetchRateOnSync,
      amountInput,
      method,
      settledDate,
      note,
    }),
  );

  const currentSnapshot = serializeSettleForm({
    fromUserId,
    toUserId,
    currency,
    manualRate,
    fetchRateOnSync,
    amountInput,
    method,
    settledDate,
    note,
  });

  useEffect(() => {
    onDirtyChange(currentSnapshot !== initialSnapshot);
  }, [currentSnapshot, initialSnapshot, onDirtyChange]);

  useEffect(() => {
    onSubmittingChange(submitting);
  }, [submitting, onSubmittingChange]);

  const isForeign = currency !== groupCurrency;

  // Fetch rate for selected currency -> group currency (used for preview & submission).
  const fx = useFxRate(
    currency,
    groupCurrency,
    settledDate,
    isForeign && !offline && !fetchRateOnSync,
  );
  // Fetch inverse rate (group currency -> selected currency) only for prefilling the suggested balance.
  const inverseFx = useFxRate(
    groupCurrency,
    currency,
    settledDate,
    isForeign && !offline && !fetchRateOnSync && !amountTouched && targetCanonicalMinor > 0,
  );

  // If Venmo becomes disallowed (e.g., switching settlement currency to JPY), fall back to Zelle.
  useEffect(() => {
    if (!venmoAllowed && method === 'venmo') {
      setMethod('zelle');
      setVenmoLink(null);
      setVenmoErr('');
    }
  }, [venmoAllowed, method]);

  // Prefill foreign settlement amount from the inverse rate when user hasn't typed a custom amount.
  useEffect(() => {
    if (!isForeign || amountTouched || targetCanonicalMinor <= 0) {
      return;
    }
    if (inverseFx.fetchedRate?.rate) {
      const converted = convertMinorWithRate(
        targetCanonicalMinor,
        groupCurrency,
        currency,
        inverseFx.fetchedRate.rate,
      );
      if (converted != null && converted > 0) {
        setAmountInput(minorToInputValue(converted, currency));
      }
    }
  }, [
    isForeign,
    amountTouched,
    targetCanonicalMinor,
    inverseFx.fetchedRate,
    groupCurrency,
    currency,
  ]);

  const parsedAmountMinor = parseDecimalToMinor(amountInput, currency);
  const amountMinor = parsedAmountMinor ?? 0;

  const hasManualRate = manualRate.trim() !== '';
  const manualRateValid = !hasManualRate || isValidPositiveDecimalRate(manualRate);
  const activeRate = hasManualRate
    ? manualRateValid
      ? manualRate.trim()
      : null
    : (fx.fetchedRate?.rate ?? null);
  const convertedCanonicalMinor = isForeign
    ? parsedAmountMinor != null && parsedAmountMinor > 0 && activeRate
      ? convertMinorWithRate(parsedAmountMinor, currency, groupCurrency, activeRate)
      : null
    : parsedAmountMinor;

  useEffect(() => {
    setVenmoLink(null);
    setVenmoErr('');
    if (
      offline ||
      !venmoAllowed ||
      method !== 'venmo' ||
      !toUserId ||
      amountMinor <= 0 ||
      fromUserId !== currentUserId
    ) {
      return;
    }
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      api
        .getVenmoLink(group.id, { toUserId, amountMinor, note }, controller.signal)
        .then((res) => {
          if (controller.signal.aborted) {
            return;
          }
          const validMobile = res.mobile_deep_link.startsWith('venmo://paycharge?');
          let validDesktop = false;
          try {
            const parsed = new URL(res.desktop_url);
            validDesktop = parsed.protocol === 'https:' && parsed.hostname === 'venmo.com';
          } catch {
            validDesktop = false;
          }
          if (!validMobile || !validDesktop) {
            setVenmoLink(null);
            setVenmoErr('Returned Venmo link failed safety validation.');
            return;
          }
          setVenmoLink(res);
          setVenmoErr('');
        })
        .catch((err) => {
          if (controller.signal.aborted) {
            return;
          }
          setVenmoLink(null);
          setVenmoErr(
            err instanceof ApiError ? err.message : 'Venmo link unavailable for this recipient.',
          );
        });
    }, 180);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [
    offline,
    venmoAllowed,
    group.id,
    method,
    fromUserId,
    toUserId,
    amountMinor,
    note,
    currentUserId,
  ]);

  const handleCurrencyChange = (nextCurrency: SupportedCurrency) => {
    setCurrency(nextCurrency);
    setManualRate('');
    setFetchRateOnSync(offline && nextCurrency !== groupCurrency);
    setAmountTouched(false);
    setError('');
    if (nextCurrency === groupCurrency) {
      setAmountInput(minorToInputValue(targetCanonicalMinor, nextCurrency));
    } else {
      setAmountInput('');
    }
  };

  const validateAndBuildPayload = (forDraft: boolean): CreateSettlementInput | null => {
    if (fromUserId === toUserId) {
      setError('Sender and recipient must be different members.');
      return null;
    }
    if (parsedAmountMinor === null || parsedAmountMinor <= 0) {
      setError(`Enter a valid payment amount greater than ${formatMinor(0, currency)}.`);
      return null;
    }
    const deferFx = forDraft && isForeign && (offline || fetchRateOnSync) && !hasManualRate;
    if (isForeign && !deferFx) {
      if (hasManualRate && !manualRateValid) {
        setError('Enter a valid positive decimal exchange rate.');
        return null;
      }
      if (!activeRate) {
        setError(
          fx.error
            ? 'Exchange rate lookup failed — enter a manual rate override to continue.'
            : 'Waiting for exchange rate lookup. Please wait or enter a manual rate override.',
        );
        return null;
      }
      if (convertedCanonicalMinor === null || convertedCanonicalMinor <= 0) {
        setError(
          `Converted amount rounds to ${formatMinor(0, groupCurrency)} and cannot be saved.`,
        );
        return null;
      }
    } else if (isForeign && hasManualRate && !manualRateValid) {
      setError('Enter a valid positive decimal exchange rate.');
      return null;
    }
    if (!venmoAllowed && method === 'venmo') {
      setError('Venmo settlements are only supported in USD.');
      return null;
    }
    return {
      from_user_id: fromUserId,
      to_user_id: toUserId,
      amount_minor: parsedAmountMinor,
      currency,
      ...(isForeign && hasManualRate
        ? { fx_rate: manualRate.trim(), fx_rate_date: settledDate }
        : {}),
      method,
      note: note.trim() || undefined,
      settled_date: settledDate,
    };
  };

  const handleSaveAsDraft = () => {
    if (!onSaveDraft || submitting) {
      return;
    }
    setError('');
    const body = validateAndBuildPayload(true);
    if (!body) {
      return;
    }
    const fxPending = isForeign && !hasManualRate;
    const record = buildSettlementDraftRecord({
      existingDraft: draft,
      group,
      ledger,
      currency,
      payload: body,
      fxPending,
      snapshotSavedAt,
    });
    const res = onSaveDraft(record);
    if (res && !res.ok) {
      setError(res.error);
      return;
    }
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (offline) {
      handleSaveAsDraft();
      return;
    }
    setError('');
    const body = validateAndBuildPayload(false);
    if (!body) {
      return;
    }
    setSubmitting(true);
    try {
      await api.createSettlement(group.id, body);
      if (draft) {
        onDraftPosted?.(draft.id);
      }
      onSettled();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to record settlement.');
    } finally {
      setSubmitting(false);
    }
  };

  const livePairBalanceMinor = findPairBalanceMinor(ledger, fromUserId, toUserId);

  return (
    <form className="form-stack" onSubmit={handleSubmit}>
      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}

      <SettlementDraftBanner
        offline={offline}
        snapshotSavedAt={snapshotSavedAt}
        draft={draft}
        liveBalanceMinor={livePairBalanceMinor}
        groupCurrency={groupCurrency}
        onUseLiveBalance={(liveMinor) => {
          setTargetCanonicalMinor(liveMinor);
          setCurrency(groupCurrency);
          setManualRate('');
          setFetchRateOnSync(false);
          setAmountTouched(true);
          setAmountInput(minorToInputValue(liveMinor, groupCurrency));
        }}
      />

      {ledger.simplified_transfers.length > 0 && (
        <div className="stack-sm">
          <div className="hint" style={{ fontWeight: 650 }}>
            Suggested transfers
          </div>
          <div className="flex-wrap">
            {ledger.simplified_transfers.map((tr) => (
              <button
                key={`${tr.from_user_id}-${tr.to_user_id}`}
                type="button"
                className="chip"
                aria-pressed={fromUserId === tr.from_user_id && toUserId === tr.to_user_id}
                onClick={() => {
                  setFromUserId(tr.from_user_id);
                  setToUserId(tr.to_user_id);
                  setTargetCanonicalMinor(tr.amount_minor);
                  setAmountTouched(false);
                  if (!isForeign) {
                    setAmountInput(minorToInputValue(tr.amount_minor, groupCurrency));
                  }
                }}
              >
                {tr.from_name} → {tr.to_name} ({formatMinor(tr.amount_minor, groupCurrency)})
              </button>
            ))}
          </div>
        </div>
      )}

      <div className="form-row-2">
        <div className="field">
          <label htmlFor="settle-from">From (payer)</label>
          <select
            id="settle-from"
            className="input"
            aria-invalid="false"
            value={fromUserId}
            onChange={(e) => setFromUserId(e.target.value)}
          >
            {group.members.map((m) => (
              <option key={m.id} value={m.id}>
                {m.name}
                {m.id === currentUserId ? ' (You)' : ''}
              </option>
            ))}
          </select>
        </div>

        <div className="field">
          <label htmlFor="settle-to">To (recipient)</label>
          <select
            id="settle-to"
            className="input"
            aria-invalid="false"
            value={toUserId}
            onChange={(e) => setToUserId(e.target.value)}
          >
            {group.members.map((m) => (
              <option key={m.id} value={m.id}>
                {m.name}
                {m.id === currentUserId ? ' (You)' : ''}
              </option>
            ))}
          </select>
        </div>
      </div>

      <div className="form-row-currency">
        <div className="field">
          <label htmlFor="settle-currency">Currency</label>
          <select
            id="settle-currency"
            className="input"
            value={currency}
            onChange={(e) => handleCurrencyChange(e.target.value as SupportedCurrency)}
          >
            {SUPPORTED_CURRENCIES.map((code) => (
              <option key={code} value={code}>
                {currencyLabel(code)}
              </option>
            ))}
          </select>
        </div>

        <div className="field">
          <label htmlFor="settle-amount">Amount ({currencySymbol(currency)})</label>
          <input
            id="settle-amount"
            type="text"
            inputMode={currencyInputMode(currency)}
            placeholder={currencyInputPlaceholder(currency)}
            className="input mono tabular"
            required
            aria-invalid="false"
            data-error="settle-amount-err"
            value={amountInput}
            onChange={(e) => {
              setAmountTouched(true);
              setAmountInput(e.target.value);
            }}
          />
          <div id="settle-amount-err" className="error-msg">
            Enter a positive payment amount.
          </div>
        </div>
      </div>

      {isForeign && (
        <div className="stack-xs">
          {offline && (
            <label className="check-row hint">
              <input
                type="checkbox"
                checked={fetchRateOnSync}
                onChange={(e) => setFetchRateOnSync(e.target.checked)}
              />
              Fetch exchange rate when reviewing online
            </label>
          )}
          {(!offline || !fetchRateOnSync) && (
            <FxRateFields
              idPrefix="settle"
              sourceCurrency={currency}
              targetCurrency={groupCurrency}
              sourceAmountMinor={parsedAmountMinor}
              fetchedRate={fx.fetchedRate}
              loading={fx.loading}
              fetchError={fx.error}
              manualRate={manualRate}
              onManualRateChange={setManualRate}
              onRetryFetch={fx.retry}
              disabled={submitting}
              previewLabel={`Settles in ${groupCurrency}`}
            />
          )}
        </div>
      )}

      <div className="form-row-2">
        <div className="field">
          <label htmlFor="settle-method">Method</label>
          <select
            id="settle-method"
            className="input"
            aria-invalid="false"
            value={method}
            onChange={(e) => setMethod(e.target.value as 'venmo' | 'zelle' | 'cash' | 'bank')}
          >
            {venmoAllowed && <option value="venmo">Venmo</option>}
            <option value="zelle">Zelle</option>
            <option value="cash">Cash</option>
            <option value="bank">Bank Transfer</option>
          </select>
          {!venmoAllowed && (
            <span className="hint">Venmo is only available for USD settlements.</span>
          )}
        </div>

        <div className="field">
          <label htmlFor="settle-date">Settlement Date</label>
          <input
            id="settle-date"
            type="date"
            className="input"
            required
            aria-invalid="false"
            data-error="settle-date-err"
            value={settledDate}
            onChange={(e) => setSettledDate(e.target.value)}
          />
          <div id="settle-date-err" className="error-msg">
            Choose a settlement date.
          </div>
        </div>
      </div>

      <div className="field">
        <label htmlFor="settle-note">Note (optional)</label>
        <input
          id="settle-note"
          type="text"
          className="input"
          maxLength={200}
          aria-invalid="false"
          value={note}
          onChange={(e) => setNote(e.target.value)}
        />
      </div>

      {!offline && venmoAllowed && method === 'venmo' && fromUserId === currentUserId && (
        <div className="venmo-box">
          {venmoLink ? (
            <>
              <div style={{ fontSize: '0.82rem' }}>
                Ready to pay <strong>{venmoLink.recipient_name}</strong> (
                <span className="mono">@{venmoLink.handle}</span>){' '}
                <strong className="mono tabular">{venmoLink.amount_formatted}</strong>
              </div>
              <div className="venmo-links">
                <a className="btn btn-primary btn-sm" href={venmoLink.mobile_deep_link}>
                  Open Venmo App
                </a>
                <a
                  className="btn btn-sm"
                  href={venmoLink.desktop_url}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  Open Venmo Web ↗
                </a>
              </div>
              <span className="hint">
                After completing payment in Venmo, click{' '}
                {draft ? 'Post Settlement' : 'Mark as Settled'} below.
              </span>
            </>
          ) : venmoErr ? (
            <div className="alert alert-warn" style={{ margin: 0 }}>
              {venmoErr} You can still record the payment manually below.
            </div>
          ) : (
            <span className="hint">Preparing Venmo payment link…</span>
          )}
        </div>
      )}

      <div className="form-actions">
        <button type="button" className="btn" disabled={submitting} onClick={onCancel}>
          Cancel
        </button>
        {!offline && onSaveDraft && (
          <button type="button" className="btn" disabled={submitting} onClick={handleSaveAsDraft}>
            {draft ? 'Update Draft' : 'Save as Draft'}
          </button>
        )}
        <button type="submit" className="btn btn-primary" disabled={submitting}>
          {offline
            ? draft
              ? 'Update Settlement Draft'
              : 'Save Settlement Draft'
            : submitting
              ? 'Recording…'
              : draft
                ? 'Post Settlement'
                : 'Mark as Settled'}
        </button>
      </div>
    </form>
  );
}
