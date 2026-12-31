import { useState } from 'react';
import { api, type ExpenseDetailDTO } from '../../api/client';
import type { LocalDeleteExpenseDraft } from '../../lib/localDrafts';
import { formatMinor, normalizeCurrency } from '../../lib/money';
import { removeOfflineExpenseDetail } from '../../lib/offlineExpenseCache';
import { ModalDialog } from '../ui/ModalDialog';

export interface ActiveDeleteDraftReview {
  draft: LocalDeleteExpenseDraft;
  liveDetail: ExpenseDetailDTO | null;
  notFound: boolean;
  offlineMode: boolean;
}

interface DeleteDraftReviewDialogProps {
  review: ActiveDeleteDraftReview | null;
  currentUserId: string;
  onClose: () => void;
  onDiscard: (draftId: string) => void;
  onDeleted: (draftId: string) => void;
}

export function DeleteDraftReviewDialog({
  review,
  currentUserId,
  onClose,
  onDiscard,
  onDeleted,
}: DeleteDraftReviewDialogProps) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  if (!review) {
    return null;
  }

  const { draft, liveDetail, notFound, offlineMode } = review;
  const currency = normalizeCurrency(liveDetail?.currency ?? draft.currency);
  const modifiedSinceDraft = Boolean(
    liveDetail &&
    draft.baseUpdatedAt &&
    liveDetail.updated_at &&
    draft.baseUpdatedAt !== liveDetail.updated_at,
  );
  const settlementWarning =
    liveDetail &&
    (liveDetail.latest_snapshot ||
      liveDetail.settlement_status === 'settled' ||
      liveDetail.settlement_status === 'partially_settled');

  const handleConfirmDelete = async () => {
    if (busy) {
      return;
    }
    setBusy(true);
    setError('');
    try {
      await api.deleteExpense(draft.groupId, draft.expenseId);
      removeOfflineExpenseDetail(currentUserId, draft.groupId, draft.expenseId);
      onDeleted(draft.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to delete expense.');
    } finally {
      setBusy(false);
    }
  };

  return (
    <ModalDialog
      open
      disableClose={busy}
      onClose={() => {
        if (!busy) {
          setError('');
          onClose();
        }
      }}
      title={offlineMode ? 'Delete Draft (Offline)' : 'Review Delete Draft'}
      subtitle={`${draft.expenseTitle} · ${formatMinor(liveDetail?.amount_minor ?? draft.originalAmountMinor, currency)}`}
    >
      <div className="form-stack">
        {error && (
          <div className="alert alert-danger" role="alert">
            {error}
          </div>
        )}

        {notFound ? (
          <div className="alert alert-warn" role="status">
            This expense has already been deleted. You can dismiss this draft.
          </div>
        ) : offlineMode ? (
          <>
            <div className="alert alert-warn" role="status">
              Reconnect to review live status and confirm deletion.
            </div>
            <p style={{ margin: 0, fontSize: '0.9rem', lineHeight: 1.5 }}>
              Staged deletion for <strong>{draft.expenseTitle}</strong> (
              {formatMinor(draft.originalAmountMinor, currency)} on {draft.expenseDate}). Nothing
              has been deleted yet.
            </p>
          </>
        ) : (
          <>
            {modifiedSinceDraft && (
              <div className="alert alert-warn" role="status">
                This expense was modified since you saved this delete draft. Review the latest live
                details below before confirming.
              </div>
            )}
            {settlementWarning && (
              <div className="alert alert-warn" role="status">
                Because this expense is{' '}
                {liveDetail?.settlement_status === 'partially_settled'
                  ? 'partially settled'
                  : 'already settled'}
                , deleting it will create an adjustment/reversal in the open cycle.
              </div>
            )}
            <div
              className="card"
              style={{ padding: '0.75rem', background: 'var(--color-surface-subtle)' }}
            >
              <div style={{ fontWeight: 650 }}>{draft.expenseTitle}</div>
              <div className="card-meta tabular" style={{ marginTop: '0.2rem' }}>
                {liveDetail?.expense_date ?? draft.expenseDate} ·{' '}
                {formatMinor(liveDetail?.amount_minor ?? draft.originalAmountMinor, currency)}
                {liveDetail?.paid_by_name ? ` · Paid by ${liveDetail.paid_by_name}` : ''}
              </div>
            </div>
            <p className="hint" style={{ margin: 0 }}>
              You can restore deleted expenses afterwards from Activity Log or the expense view.
            </p>
          </>
        )}

        <div className="form-actions">
          {notFound ? (
            <>
              <button type="button" className="btn" onClick={onClose}>
                Close
              </button>
              <button
                type="button"
                className="btn btn-primary"
                data-initial-focus="true"
                onClick={() => onDiscard(draft.id)}
              >
                Dismiss Draft
              </button>
            </>
          ) : offlineMode ? (
            <>
              <button type="button" className="btn btn-danger" onClick={() => onDiscard(draft.id)}>
                Discard Draft
              </button>
              <button
                type="button"
                className="btn btn-primary"
                data-initial-focus="true"
                onClick={onClose}
              >
                Close
              </button>
            </>
          ) : (
            <>
              <button
                type="button"
                className="btn"
                data-initial-focus="true"
                disabled={busy}
                onClick={onClose}
              >
                Cancel
              </button>
              <button
                type="button"
                className="btn"
                disabled={busy}
                onClick={() => onDiscard(draft.id)}
              >
                Discard Draft
              </button>
              <button
                type="button"
                className="btn btn-danger"
                disabled={busy}
                onClick={() => void handleConfirmDelete()}
              >
                {busy ? 'Deleting…' : 'Confirm & Delete'}
              </button>
            </>
          )}
        </div>
      </div>
    </ModalDialog>
  );
}
