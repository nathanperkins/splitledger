import type { RecurringRuleDetailDTO } from '../../api/client';
import { formatDateWithYear } from '../../lib/dates';
import { formatExpenseTitle, splitExpenseDisplay } from '../../lib/expenseLabel';
import { formatMinor } from '../../lib/money';
import { ConfirmDialog } from '../ui/ConfirmDialog';
import { ModalDialog } from '../ui/ModalDialog';

type RecurringInstance = RecurringRuleDetailDTO['instances'][number];

interface RecurringUnlinkDialogsProps {
  fullTitle: string;
  currency: string;
  offline: boolean;
  selectedInstances: RecurringInstance[];
  selectedInstanceCount: number;
  bulkUnlinkConfirmOpen: boolean;
  bulkUnlinking: boolean;
  bulkUnlinkError: string;
  onCloseBulkUnlinkModal: () => void;
  onBulkDetach: () => void;
  unlinkTarget: RecurringInstance | null;
  unlinkingId: string | null;
  unlinkError: string;
  onConfirmDetach: (expenseId: string) => void;
  onCancelUnlink: () => void;
}

export function RecurringUnlinkDialogs({
  fullTitle,
  currency,
  offline,
  selectedInstances,
  selectedInstanceCount,
  bulkUnlinkConfirmOpen,
  bulkUnlinking,
  bulkUnlinkError,
  onCloseBulkUnlinkModal,
  onBulkDetach,
  unlinkTarget,
  unlinkingId,
  unlinkError,
  onConfirmDetach,
  onCancelUnlink,
}: RecurringUnlinkDialogsProps) {
  return (
    <>
      <ModalDialog
        open={bulkUnlinkConfirmOpen}
        onClose={onCloseBulkUnlinkModal}
        disableClose={bulkUnlinking}
        title={
          selectedInstanceCount === 1
            ? 'Unlink 1 expense?'
            : `Unlink ${selectedInstanceCount} expenses?`
        }
        subtitle={`Detach selected expenses from ${fullTitle}.`}
      >
        <div className="stack-md">
          <p className="hint" style={{ margin: 0 }}>
            Unlinking never deletes expenses or changes balances and checkpoints. You can re-link them at any time.
          </p>

          {bulkUnlinkError && (
            <div className="alert alert-danger" role="alert">
              {bulkUnlinkError}
            </div>
          )}

          {selectedInstances.length > 0 && (
            <ul
              className="recurring-unlink-preview-list"
              aria-label="Expenses to unlink"
            >
              {selectedInstances.map((inst) => {
                const titleParts = splitExpenseDisplay(inst.payee, inst.description);
                return (
                  <li key={inst.id} className="recurring-unlink-preview-item">
                    <span className="recurring-unlink-preview-main">
                      <span className="recurring-unlink-preview-date mono tabular">
                        {formatDateWithYear(inst.expense_date)}
                      </span>
                      <span className="recurring-unlink-preview-title">
                        {titleParts.primary}
                        {titleParts.secondary ? ` · ${titleParts.secondary}` : ''}
                      </span>
                    </span>
                    <span className="tabular" style={{ fontWeight: 600 }}>
                      {formatMinor(inst.amount_minor, currency)}
                    </span>
                  </li>
                );
              })}
            </ul>
          )}

          <div className="recurring-link-footer">
            <div className="recurring-link-footer-meta">
              <span className="card-meta tabular">
                {selectedInstanceCount} {selectedInstanceCount === 1 ? 'expense' : 'expenses'} selected
              </span>
            </div>
            <div className="recurring-link-footer-actions">
              <button
                type="button"
                className="btn btn-sm"
                data-initial-focus
                disabled={bulkUnlinking}
                onClick={onCloseBulkUnlinkModal}
              >
                Cancel
              </button>
              <button
                type="button"
                className="btn btn-danger btn-sm"
                disabled={offline || bulkUnlinking || selectedInstanceCount === 0}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={onBulkDetach}
              >
                {bulkUnlinking
                  ? 'Unlinking…'
                  : selectedInstanceCount === 1
                    ? 'Unlink 1 expense'
                    : `Unlink ${selectedInstanceCount} expenses`}
              </button>
            </div>
          </div>
        </div>
      </ModalDialog>

      <ConfirmDialog
        open={unlinkTarget !== null}
        title="Unlink expense?"
        description={
          unlinkTarget ? (
            <>
              Unlink{' '}
              <strong>
                {formatExpenseTitle(unlinkTarget.payee, unlinkTarget.description)}
              </strong>{' '}
              ({formatDateWithYear(unlinkTarget.expense_date)},{' '}
              {formatMinor(unlinkTarget.amount_minor, currency)}) from{' '}
              <strong>{fullTitle}</strong>? The expense itself and balances are unaffected,
              and you can re-link it later.
            </>
          ) : null
        }
        confirmLabel="Unlink"
        confirmVariant="danger"
        busy={unlinkTarget ? unlinkingId === unlinkTarget.id : false}
        busyLabel="Unlinking…"
        confirmDisabled={offline}
        confirmDisabledTitle="Requires an internet connection"
        error={unlinkError}
        onConfirm={() => {
          if (unlinkTarget) {
            onConfirmDetach(unlinkTarget.id);
          }
        }}
        onCancel={onCancelUnlink}
      />
    </>
  );
}
