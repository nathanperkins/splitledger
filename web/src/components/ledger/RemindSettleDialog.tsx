import { useId, useMemo, useState } from 'react';
import type { GroupDetailDTO, LedgerResponse } from '../../api/client';
import { formatMinor, normalizeCurrency, type SupportedCurrency } from '../../lib/money';
import {
  buildSettleReminderMessage,
  buildSettleReminderUrl,
  getRemindableTransfers,
  type RemindableTransfer,
} from '../../lib/settleReminder';
import { ModalDialog } from '../ui/ModalDialog';
import { useCopyFeedback } from '../ui/useCopyFeedback';

export interface RemindSettleInitialSelection {
  fromUserId?: string;
  amountMinor?: number;
  currency?: SupportedCurrency;
}

interface RemindSettleDialogProps {
  open: boolean;
  onClose: () => void;
  group: GroupDetailDTO;
  ledger: LedgerResponse;
  currentUserId: string;
  initialSelection?: RemindSettleInitialSelection | null;
}

export function CopyIcon() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <rect x="9" y="9" width="13" height="13" rx="2" ry="2" />
      <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
    </svg>
  );
}

export function LinkIcon() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71" />
      <path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71" />
    </svg>
  );
}

export function CheckIcon() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2.4"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <polyline points="20 6 9 17 4 12" />
    </svg>
  );
}

function buildOptions(
  group: GroupDetailDTO,
  ledger: LedgerResponse,
  currentUserId: string,
  initialSelection?: RemindSettleInitialSelection | null,
): RemindableTransfer[] {
  const base = getRemindableTransfers(group, ledger, currentUserId);
  const initFromId = initialSelection?.fromUserId?.trim();
  if (!initFromId || initFromId === currentUserId) {
    return base;
  }

  const hasCustomAmount =
    typeof initialSelection?.amountMinor === 'number' &&
    Number.isSafeInteger(initialSelection.amountMinor) &&
    initialSelection.amountMinor > 0;
  const customCurrency = initialSelection?.currency
    ? normalizeCurrency(initialSelection.currency)
    : undefined;

  if (!hasCustomAmount && !customCurrency) {
    return base;
  }
  return base.map((opt) =>
    opt.fromUserId === initFromId
      ? {
          ...opt,
          amountMinor: hasCustomAmount ? initialSelection!.amountMinor! : opt.amountMinor,
          currency: customCurrency ?? opt.currency,
        }
      : opt,
  );
}

export function RemindSettleDialog({
  open,
  onClose,
  group,
  ledger,
  currentUserId,
  initialSelection,
}: RemindSettleDialogProps) {
  return (
    <ModalDialog
      open={open}
      onClose={onClose}
      title="Remind to Settle"
      subtitle="Copy a friendly message with a direct SplitLedger settle-up link."
    >
      <RemindSettleContent
        group={group}
        ledger={ledger}
        currentUserId={currentUserId}
        initialSelection={initialSelection}
        onClose={onClose}
      />
    </ModalDialog>
  );
}

function RemindSettleContent({
  group,
  ledger,
  currentUserId,
  initialSelection,
  onClose,
}: {
  group: GroupDetailDTO;
  ledger: LedgerResponse;
  currentUserId: string;
  initialSelection?: RemindSettleInitialSelection | null;
  onClose: () => void;
}) {
  const messageId = useId();
  const linkId = useId();
  const options = useMemo(
    () => buildOptions(group, ledger, currentUserId, initialSelection),
    [group, ledger, currentUserId, initialSelection],
  );
  const [selectedFromUserId, setSelectedFromUserId] = useState<string>(() => {
    const preferred = initialSelection?.fromUserId?.trim();
    if (preferred && options.some((opt) => opt.fromUserId === preferred)) {
      return preferred;
    }
    return options[0]?.fromUserId ?? '';
  });
  const [editedMessage, setEditedMessage] = useState<string | null>(null);
  const [shareError, setShareError] = useState('');

  const msgCopy = useCopyFeedback();
  const linkCopy = useCopyFeedback();

  const selected = options.find((opt) => opt.fromUserId === selectedFromUserId) ?? options[0];

  if (!selected) {
    return (
      <div className="form-stack">
        <div className="alert alert-ok" role="status">
          Nobody currently owes you in {group.name}.
        </div>
        <div className="form-actions">
          <button type="button" className="btn" onClick={onClose}>
            Done
          </button>
        </div>
      </div>
    );
  }

  const settleUrl = buildSettleReminderUrl(group.id, currentUserId);
  const defaultMessage = buildSettleReminderMessage({
    debtorName: selected.fromName,
    amountMinor: selected.amountMinor,
    currency: selected.currency,
    groupName: group.name,
    settleUrl,
  });
  const messageValue = editedMessage ?? defaultMessage;
  const trimmedMessage = messageValue.trim();
  const isEdited = editedMessage !== null && editedMessage !== defaultMessage;
  const canNativeShare = typeof navigator !== 'undefined' && typeof navigator.share === 'function';

  const handleShare = async () => {
    if (!trimmedMessage || !canNativeShare) {
      return;
    }
    setShareError('');
    try {
      await navigator.share({
        title: `${group.name} · SplitLedger`,
        text: trimmedMessage,
      });
    } catch (err) {
      if (typeof err === 'object' && err !== null && 'name' in err && err.name === 'AbortError') {
        return;
      }
      setShareError('Could not open the share sheet on this device. Try copying the message.');
    }
  };

  return (
    <div className="form-stack">
      {options.length > 1 ? (
        <div className="stack-sm">
          <div className="hint" style={{ fontWeight: 650 }}>
            Who to remind
          </div>
          <div className="flex-wrap" role="group" aria-label="Who to remind">
            {options.map((opt) => (
              <button
                key={opt.fromUserId}
                type="button"
                className="chip"
                aria-pressed={opt.fromUserId === selected.fromUserId}
                onClick={() => {
                  if (opt.fromUserId === selected.fromUserId) {
                    return;
                  }
                  setSelectedFromUserId(opt.fromUserId);
                  setEditedMessage(null);
                  setShareError('');
                }}
              >
                {opt.fromName} ({formatMinor(opt.amountMinor, opt.currency)})
              </button>
            ))}
          </div>
        </div>
      ) : (
        <p className="remind-summary">
          Remind <strong>{selected.fromName}</strong> to settle{' '}
          <strong className="mono tabular">
            {formatMinor(selected.amountMinor, selected.currency)}
          </strong>
        </p>
      )}

      {selected.isStub && (
        <p className="hint" style={{ margin: 0 }}>
          {selected.fromName} is a placeholder member and will need a group invite link to sign in
          and open SplitLedger.
        </p>
      )}

      <div className="field">
        <div className="flex-between">
          <label htmlFor={messageId}>Message</label>
          {isEdited && (
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              onClick={() => {
                setEditedMessage(null);
                setShareError('');
              }}
            >
              Reset
            </button>
          )}
        </div>
        <textarea
          id={messageId}
          rows={4}
          data-initial-focus=""
          className="input remind-message-input"
          value={messageValue}
          onChange={(e) => {
            setEditedMessage(e.target.value);
            if (shareError) {
              setShareError('');
            }
          }}
        />
      </div>

      <div className="field">
        <label htmlFor={linkId}>Settle-up link</label>
        <div className="invite-link-row">
          <input
            id={linkId}
            type="text"
            className="input mono"
            readOnly
            value={settleUrl}
            onFocus={(e) => e.currentTarget.select()}
          />
          <span className="copy-wrap">
            <button
              type="button"
              className="btn copy-button"
              data-copied={linkCopy.copyState === 'copied' ? '' : undefined}
              data-failed={linkCopy.copyState === 'failed' ? '' : undefined}
              onClick={() => void linkCopy.copy(settleUrl)}
            >
              {linkCopy.copyState === 'copied' ? <CheckIcon /> : <LinkIcon />}
              <span>
                {linkCopy.copyState === 'copied'
                  ? 'Copied'
                  : linkCopy.copyState === 'failed'
                    ? 'Copy failed'
                    : 'Copy Link'}
              </span>
            </button>
            <span className="visually-hidden" role="status" aria-live="polite">
              {linkCopy.announcement}
            </span>
          </span>
        </div>
        <span className="hint">
          Opens SplitLedger directly to Settle Up with their live balance (sign-in required).
        </span>
      </div>

      {shareError && (
        <div className="alert alert-danger" role="alert">
          {shareError}
        </div>
      )}

      <div className="remind-actions">
        <span className="copy-wrap">
          <button
            type="button"
            className="btn btn-primary copy-button"
            disabled={!trimmedMessage}
            data-copied={msgCopy.copyState === 'copied' ? '' : undefined}
            data-failed={msgCopy.copyState === 'failed' ? '' : undefined}
            onClick={() => void msgCopy.copy(trimmedMessage)}
          >
            {msgCopy.copyState === 'copied' ? <CheckIcon /> : <CopyIcon />}
            <span>
              {msgCopy.copyState === 'copied'
                ? 'Copied'
                : msgCopy.copyState === 'failed'
                  ? 'Copy failed'
                  : 'Copy Message'}
            </span>
          </button>
          <span className="visually-hidden" role="status" aria-live="polite">
            {msgCopy.announcement}
          </span>
        </span>
        {canNativeShare && (
          <button
            type="button"
            className="btn"
            disabled={!trimmedMessage}
            onClick={() => void handleShare()}
          >
            Share…
          </button>
        )}
        <button type="button" className="btn" onClick={onClose}>
          Done
        </button>
      </div>
    </div>
  );
}
