import { useState } from 'react';
import type { LocalDraftItem, LocalDraftKind } from '../../lib/localDrafts';
import { formatMinor, normalizeCurrency } from '../../lib/money';
import { ConfirmDialog } from '../ui/ConfirmDialog';

interface LocalDraftsSectionProps {
  items: LocalDraftItem[];
  online: boolean;
  reviewingId: string | null;
  reviewErrors?: Record<string, string>;
  onReview: (item: LocalDraftItem) => void;
  onDiscard: (item: LocalDraftItem) => void;
}

const KIND_LABELS: Record<LocalDraftKind, string> = {
  expense: 'Expense',
  settlement: 'Settlement',
  refund: 'Refund',
  edit_expense: 'Edit',
  delete_expense: 'Delete',
};

function formatDraftTime(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) {
    return '';
  }
  return date.toLocaleString(undefined, {
    month: 'short',
    day: 'numeric',
    hour: 'numeric',
    minute: '2-digit',
  });
}

function primaryActionLabel(item: LocalDraftItem, online: boolean, reviewing: boolean): string {
  if (reviewing) {
    return 'Loading…';
  }
  if (online) {
    return 'Review & Post';
  }
  return item.kind === 'delete_expense' ? 'View Draft' : 'Edit Draft';
}

export function LocalDraftsSection({
  items,
  online,
  reviewingId,
  reviewErrors = {},
  onReview,
  onDiscard,
}: LocalDraftsSectionProps) {
  const [confirmDiscard, setConfirmDiscard] = useState<LocalDraftItem | null>(null);

  if (items.length === 0) {
    return null;
  }

  return (
    <>
      <section className="card local-drafts-card" aria-labelledby="local-drafts-heading">
        <div className="local-drafts-header">
          <div>
            <h2 id="local-drafts-heading" className="local-drafts-title">
              Drafts ({items.length})
            </h2>
            <p className="hint local-drafts-subtitle" aria-live="polite">
              {online
                ? 'Saved on this device — review against live balances before posting.'
                : 'Saved on this device — reconnect to review against live balances and post.'}
            </p>
          </div>
        </div>

        <ul className="local-drafts-list">
          {items.map((item) => {
            const isReviewing = reviewingId === item.id;
            const busyAny = reviewingId !== null;
            const errMsg = reviewErrors[item.id] ?? '';
            const currency = normalizeCurrency(item.currency);
            const hasAmount = typeof item.amountMinor === 'number' && item.amountMinor > 0;
            const timeLabel = formatDraftTime(item.updatedAt);
            const fromSummary =
              (item.kind === 'refund' ||
                item.kind === 'edit_expense' ||
                item.kind === 'delete_expense') &&
              item.fromOfflineSummary;
            const actionLabel = primaryActionLabel(item, online, isReviewing);
            const accessibleName = `${KIND_LABELS[item.kind]} draft: ${item.summaryTitle.replace(/^(Edit|Delete|Refund):\s*/i, '')}`;

            return (
              <li
                key={item.id}
                className={`local-draft-row${errMsg ? ' is-error' : ''}`}
                data-draft-kind={item.kind}
              >
                <div className="local-draft-main">
                  <div className="local-draft-topline">
                    <span className={`local-draft-kind kind-${item.kind}`}>
                      {KIND_LABELS[item.kind]}
                    </span>
                    <span className="local-draft-title">{item.summaryTitle}</span>
                  </div>
                  <div className="local-draft-meta">
                    {item.summaryMeta && <span>{item.summaryMeta}</span>}
                    {fromSummary && <span className="local-draft-chip">Cached summary</span>}
                    {timeLabel && <span>Updated {timeLabel}</span>}
                  </div>
                  {errMsg && (
                    <p className="local-draft-error" role="alert">
                      {errMsg}
                    </p>
                  )}
                </div>

                <div className="local-draft-side">
                  {hasAmount && (
                    <span className="local-draft-amount mono tabular">
                      {formatMinor(item.amountMinor!, currency)}
                    </span>
                  )}
                  <div className="local-draft-actions">
                    <button
                      type="button"
                      className={`btn btn-sm${online ? ' btn-primary' : ''}`}
                      aria-label={`${actionLabel} — ${accessibleName}`}
                      disabled={busyAny}
                      onClick={() => onReview(item)}
                    >
                      {actionLabel}
                    </button>
                    <button
                      type="button"
                      className="btn btn-sm btn-ghost local-draft-discard"
                      aria-label={`Discard ${accessibleName}`}
                      disabled={isReviewing}
                      onClick={() => setConfirmDiscard(item)}
                    >
                      Discard
                    </button>
                  </div>
                </div>
              </li>
            );
          })}
        </ul>
      </section>

      <ConfirmDialog
        open={confirmDiscard !== null}
        title="Discard draft?"
        description={
          confirmDiscard ? (
            <>
              Discard <strong>{confirmDiscard.summaryTitle}</strong>? This saved draft will be
              permanently removed from this device.
            </>
          ) : null
        }
        cancelLabel="Keep Draft"
        confirmLabel="Discard Draft"
        confirmVariant="danger"
        onCancel={() => setConfirmDiscard(null)}
        onConfirm={() => {
          if (confirmDiscard) {
            onDiscard(confirmDiscard);
            setConfirmDiscard(null);
          }
        }}
      />
    </>
  );
}
