import { useEffect, useState, type FormEvent } from 'react';
import {
  api,
  ApiError,
  type GroupDetailDTO,
  type LedgerResponse,
  type VenmoLinkResponse,
} from '../api/client';
import { todayPlainDate } from '../lib/dates';
import { centsToInputValue, formatCents, parseDollarsToCents } from '../lib/money';
import { ModalDialog } from './ModalDialog';

interface SettleUpDialogProps {
  open: boolean;
  onClose: () => void;
  group: GroupDetailDTO;
  ledger: LedgerResponse;
  currentUserId: string;
  onSettled: () => void;
}

export function SettleUpDialog({
  open,
  onClose,
  group,
  ledger,
  currentUserId,
  onSettled,
}: SettleUpDialogProps) {
  return (
    <ModalDialog
      open={open}
      onClose={onClose}
      title={ledger.your_balance_cents < 0 ? 'Settle Up (Venmo)' : 'Record Payment'}
      subtitle="Pay externally, then mark as settled to stamp your personal settlement line when balance hits $0.00."
    >
      <SettleUpForm
        group={group}
        ledger={ledger}
        currentUserId={currentUserId}
        onCancel={onClose}
        onSettled={onSettled}
      />
    </ModalDialog>
  );
}

function SettleUpForm({
  group,
  ledger,
  currentUserId,
  onCancel,
  onSettled,
}: {
  group: GroupDetailDTO;
  ledger: LedgerResponse;
  currentUserId: string;
  onCancel: () => void;
  onSettled: () => void;
}) {
  // Pick the most relevant simplified transfer involving currentUser.
  const defaultTransfer =
    ledger.simplified_transfers.find((t) => t.from_user_id === currentUserId) ??
    ledger.simplified_transfers.find((t) => t.to_user_id === currentUserId) ??
    ledger.simplified_transfers[0];

  const fallbackOther =
    group.members.find((m) => m.id !== currentUserId)?.id ?? group.members[0]?.id ?? '';

  const [fromUserId, setFromUserId] = useState(
    defaultTransfer?.from_user_id ?? currentUserId,
  );
  const [toUserId, setToUserId] = useState(
    defaultTransfer?.to_user_id ?? fallbackOther,
  );
  const [amountDollars, setAmountDollars] = useState(() =>
    defaultTransfer
      ? centsToInputValue(defaultTransfer.amount_cents)
      : centsToInputValue(Math.abs(ledger.your_balance_cents) || 0),
  );
  const [method, setMethod] = useState<'venmo' | 'zelle' | 'cash' | 'bank'>('venmo');
  const [settledDate, setSettledDate] = useState(() => todayPlainDate());
  const [note, setNote] = useState(() => `${group.name} settle up`);
  const [venmoLink, setVenmoLink] = useState<VenmoLinkResponse | null>(null);
  const [venmoErr, setVenmoErr] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');

  const amountCents = parseDollarsToCents(amountDollars) ?? 0;

  useEffect(() => {
    setVenmoLink(null);
    setVenmoErr('');
    if (method !== 'venmo' || !toUserId || amountCents <= 0 || fromUserId !== currentUserId) {
      return;
    }
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      api
        .getVenmoLink(
          group.id,
          { toUserId, amountCents, note },
          controller.signal,
        )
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
            err instanceof ApiError
              ? err.message
              : 'Venmo link unavailable for this recipient.',
          );
        });
    }, 180);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [group.id, method, fromUserId, toUserId, amountCents, note, currentUserId]);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError('');
    if (fromUserId === toUserId) {
      setError('Sender and recipient must be different members.');
      return;
    }
    if (amountCents <= 0) {
      setError('Enter a payment amount greater than $0.00.');
      return;
    }
    setSubmitting(true);
    try {
      await api.createSettlement(group.id, {
        from_user_id: fromUserId,
        to_user_id: toUserId,
        amount_cents: amountCents,
        method,
        note: note.trim() || undefined,
        settled_date: settledDate,
      });
      onSettled();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to record settlement.');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <form className="form-stack" onSubmit={handleSubmit}>
      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}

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
                aria-pressed={
                  fromUserId === tr.from_user_id && toUserId === tr.to_user_id
                }
                onClick={() => {
                  setFromUserId(tr.from_user_id);
                  setToUserId(tr.to_user_id);
                  setAmountDollars(centsToInputValue(tr.amount_cents));
                }}
              >
                {tr.from_name} → {tr.to_name} ({formatCents(tr.amount_cents)})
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

      <div className="form-row-2">
        <div className="field">
          <label htmlFor="settle-amount">Amount ($)</label>
          <input
            id="settle-amount"
            type="number"
            step="0.01"
            min="0.01"
            className="input mono tabular"
            required
            aria-invalid="false"
            data-error="settle-amount-err"
            value={amountDollars}
            onChange={(e) => setAmountDollars(e.target.value)}
          />
          <div id="settle-amount-err" className="error-msg">
            Enter a positive payment amount.
          </div>
        </div>

        <div className="field">
          <label htmlFor="settle-method">Method</label>
          <select
            id="settle-method"
            className="input"
            aria-invalid="false"
            value={method}
            onChange={(e) =>
              setMethod(e.target.value as 'venmo' | 'zelle' | 'cash' | 'bank')
            }
          >
            <option value="venmo">Venmo</option>
            <option value="zelle">Zelle</option>
            <option value="cash">Cash</option>
            <option value="bank">Bank Transfer</option>
          </select>
        </div>
      </div>

      <div className="form-row-2">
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
      </div>

      {method === 'venmo' && fromUserId === currentUserId && (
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
                After completing payment in Venmo, click Mark as Settled below.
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
        <button type="button" className="btn" onClick={onCancel}>
          Cancel
        </button>
        <button type="submit" className="btn btn-primary" disabled={submitting}>
          {submitting ? 'Recording…' : 'Mark as Settled'}
        </button>
      </div>
    </form>
  );
}
