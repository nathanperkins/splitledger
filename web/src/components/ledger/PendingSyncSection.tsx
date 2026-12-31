import { formatShortDate } from '../../lib/dates';
import { formatMinor, normalizeCurrency } from '../../lib/money';
import type { QueuedExpenseItem } from '../../lib/offlineQueue';
import { ModalDialog } from '../ui/ModalDialog';

interface PendingSyncSectionProps {
  items: QueuedExpenseItem[];
  online: boolean;
  syncing: boolean;
  onEdit: (item: QueuedExpenseItem) => void;
  onRetryItem: (item: QueuedExpenseItem) => void;
  onRetryAll: () => void;
  onDiscard: (item: QueuedExpenseItem) => void;
}

const SPLIT_MODE_LABELS: Record<string, string> = {
  default: 'Group default',
  equal: 'Equal',
  percent: 'Percent',
  shares: 'Shares',
  exact: 'Exact',
  itemized: 'Itemized',
  personal: 'Personal',
};

function statusLabel(status: QueuedExpenseItem['status']): string {
  switch (status) {
    case 'syncing':
      return 'Syncing';
    case 'failed':
      return 'Failed';
    default:
      return 'Pending';
  }
}

function statusBadgeClass(status: QueuedExpenseItem['status']): string {
  switch (status) {
    case 'syncing':
      return 'badge badge-accent';
    case 'failed':
      return 'badge badge-danger';
    default:
      return 'badge badge-warn';
  }
}

export function PendingSyncSection({
  items,
  online,
  syncing,
  onEdit,
  onRetryItem,
  onRetryAll,
  onDiscard,
}: PendingSyncSectionProps) {
  if (items.length === 0) {
    return null;
  }

  const failedCount = items.filter((item) => item.status === 'failed').length;
  const anySyncing = syncing || items.some((item) => item.status === 'syncing');

  return (
    <section className="card pending-sync-card" aria-labelledby="pending-sync-heading">
      <div className="pending-sync-header">
        <div>
          <h2 id="pending-sync-heading" className="pending-sync-title">
            Pending Sync ({items.length})
          </h2>
          <p className="hint pending-sync-subtitle" aria-live="polite">
            {online
              ? failedCount > 0
                ? `${failedCount} expense${failedCount === 1 ? '' : 's'} need attention. Not yet included in your confirmed balance.`
                : 'Syncing saved offline expenses in order. Not yet included in your confirmed balance.'
              : 'Saved on this device. Will sync automatically when you reconnect.'}
          </p>
        </div>
        <button
          type="button"
          className="btn btn-sm"
          disabled={!online || anySyncing}
          onClick={onRetryAll}
        >
          {anySyncing ? 'Syncing…' : 'Retry All'}
        </button>
      </div>

      <ul className="pending-sync-list">
        {items.map((item) => {
          const title = item.summary.description || item.summary.payee || 'Untitled expense';
          const showPayeeSub = Boolean(item.summary.description) && Boolean(item.summary.payee);
          const itemCurrency = normalizeCurrency(item.summary.currency);
          const formattedAmount = formatMinor(item.summary.amountMinor, itemCurrency);
          const dateLabel = item.summary.date ? formatShortDate(item.summary.date) : '';
          const splitLabel = SPLIT_MODE_LABELS[item.summary.splitMode] ?? item.summary.splitMode;
          const isItemSyncing = item.status === 'syncing';

          return (
            <li
              key={item.id}
              className={`pending-sync-row${item.status === 'failed' ? ' is-failed' : ''}`}
            >
              <div className="pending-sync-main">
                <div className="pending-sync-topline">
                  <span className="pending-sync-item-title">{title}</span>
                  <span className={statusBadgeClass(item.status)}>{statusLabel(item.status)}</span>
                  {item.fxPending && <span className="badge badge-fx">FX rate on sync</span>}
                </div>
                <div className="pending-sync-meta">
                  {showPayeeSub && <span>{item.summary.payee}</span>}
                  {dateLabel && <span>{dateLabel}</span>}
                  <span>{splitLabel}</span>
                  {item.attempts > 0 && item.status === 'failed' && (
                    <span>
                      {item.attempts} attempt{item.attempts === 1 ? '' : 's'}
                    </span>
                  )}
                </div>
                {item.errorMessage && (
                  <p className="pending-sync-error" role="alert">
                    {item.errorMessage}
                  </p>
                )}
              </div>

              <div className="pending-sync-side">
                <span className="pending-sync-amount mono tabular">{formattedAmount}</span>
                <div className="pending-sync-actions">
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    aria-label={`Edit ${title}`}
                    disabled={isItemSyncing}
                    onClick={() => onEdit(item)}
                  >
                    Edit
                  </button>
                  <button
                    type="button"
                    className="btn btn-sm"
                    aria-label={`Retry ${title}`}
                    disabled={!online || anySyncing}
                    onClick={() => onRetryItem(item)}
                  >
                    Retry
                  </button>
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost pending-sync-discard"
                    aria-label={`Discard ${title}`}
                    disabled={isItemSyncing}
                    onClick={() => onDiscard(item)}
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
  );
}

interface OfflineSignOutConfirmDialogProps {
  open: boolean;
  unsyncedCount: number;
  draftCount?: number;
  busy?: boolean;
  error?: string;
  onCancel: () => void;
  onKeepAndSignOut: () => void;
  onDiscardAndSignOut: () => void;
}

export function OfflineSignOutConfirmDialog({
  open,
  unsyncedCount,
  draftCount = 0,
  busy = false,
  error,
  onCancel,
  onKeepAndSignOut,
  onDiscardAndSignOut,
}: OfflineSignOutConfirmDialogProps) {
  const parts: string[] = [];
  if (unsyncedCount > 0) {
    parts.push(`${unsyncedCount} unsynced expense${unsyncedCount === 1 ? '' : 's'}`);
  }
  if (draftCount > 0) {
    parts.push(`${draftCount} local draft${draftCount === 1 ? '' : 's'}`);
  }
  const summaryText = parts.join(' and ') || 'saved items';
  const title =
    unsyncedCount > 0 && draftCount > 0
      ? 'Unsynced items & drafts'
      : draftCount > 0
        ? 'Saved local drafts'
        : 'Unsynced offline expenses';

  return (
    <ModalDialog
      open={open}
      onClose={onCancel}
      disableClose={busy}
      title={title}
      subtitle={`You have ${summaryText} on this device.`}
    >
      <div className="form-stack">
        {error && (
          <div className="alert alert-danger" role="alert">
            {error}
          </div>
        )}
        <p style={{ margin: 0 }}>
          Keep them saved for your account on this device so they remain available next time you
          sign in, or discard them before signing out.
        </p>
        <p className="hint" style={{ margin: 0 }}>
          If a different account signs in on this browser, queued expenses and drafts from your
          account will be cleared automatically.
        </p>
        <div className="pending-sync-signout-actions">
          <button
            type="button"
            className="btn btn-primary"
            data-initial-focus="true"
            disabled={busy}
            onClick={onKeepAndSignOut}
          >
            Keep on this device
          </button>
          <button
            type="button"
            className="btn btn-danger"
            disabled={busy}
            onClick={onDiscardAndSignOut}
          >
            Discard &amp; sign out
          </button>
          <button type="button" className="btn btn-ghost" disabled={busy} onClick={onCancel}>
            Cancel
          </button>
        </div>
      </div>
    </ModalDialog>
  );
}
