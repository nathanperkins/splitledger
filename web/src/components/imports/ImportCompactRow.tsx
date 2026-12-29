import type { ImportDraftRowDTO } from '../../api/client';
import { formatMinor, parseDecimalToMinor } from '../../lib/money';
import {
  SETTLEMENT_METHOD_LABELS,
  type RowFormState,
} from './importRowHelpers';

interface ImportCompactRowProps {
  row: ImportDraftRowDTO;
  local: RowFormState;
  checkId: string;
  rowTitle: string;
  rowCur: string;
  rowFxBadge: string | null;
  splitLabel: string;
  isCommitted: boolean;
  isOpeningBalance: boolean;
  isSettlement: boolean;
  isDup: boolean;
  isReplace: boolean;
  needsParentLink: boolean;
  dirty: boolean;
  rowError: string | undefined;
  controlsDisabled: boolean;
  onToggleSelected: (row: ImportDraftRowDTO, nextSelected: boolean) => void;
  onExpandRow: (rowId: string) => void;
}

export function ImportCompactRow({
  row,
  local,
  checkId,
  rowTitle,
  rowCur,
  rowFxBadge,
  splitLabel,
  isCommitted,
  isOpeningBalance,
  isSettlement,
  isDup,
  isReplace,
  needsParentLink,
  dirty,
  rowError,
  controlsDisabled,
  onToggleSelected,
  onExpandRow,
}: ImportCompactRowProps) {
  return (
    <article
      className={`import-compact-row${isCommitted ? ' is-committed' : ''}${isDup ? ' is-duplicate' : ''}${needsParentLink || rowError ? ' is-warning' : ''}`}
      data-row-id={row.id}
    >
      <label htmlFor={checkId} className="import-compact-check">
        <input
          id={checkId}
          type="checkbox"
          checked={isCommitted ? false : local.selected}
          disabled={controlsDisabled}
          onChange={(e) => onToggleSelected(row, e.target.checked)}
        />
        <span className="visually-hidden">Select {rowTitle}</span>
      </label>
      <span className="import-compact-date mono tabular">
        {local.rowDate}
      </span>
      <span className="import-compact-type">
        {isCommitted ? (
          <span className="badge badge-ok">Committed</span>
        ) : isOpeningBalance ? (
          <span className="badge badge-accent">Opening Balance</span>
        ) : isSettlement ? (
          <span className="badge badge-accent">Settlement</span>
        ) : local.isRefund ? (
          <span className="badge badge-accent">Refund</span>
        ) : (
          <span className="badge">Expense</span>
        )}
      </span>
      <div className="import-compact-main">
        <span className="import-compact-title">{rowTitle}</span>
        <span className="card-meta">
          {isSettlement
            ? `${SETTLEMENT_METHOD_LABELS[local.settlementMethod] || 'Bank'}${local.note ? ` · ${local.note}` : ''}`
            : `${local.category || 'Other'} · ${splitLabel}`}
        </span>
      </div>
      <div className="import-compact-flags">
        {rowFxBadge && (
          <span className="badge badge-fx tabular">{rowFxBadge}</span>
        )}
        {isDup && !isReplace && (
          <span className="badge badge-warn">
            {row.duplicate_reason === 'existing_settlement' ? 'Already settled' : 'Duplicate'}
          </span>
        )}
        {isReplace && (
          <span className="badge badge-accent">Will replace</span>
        )}
        {needsParentLink && (
          <span className="badge badge-warn">Needs parent</span>
        )}
        {dirty && <span className="badge badge-warn">Unsaved</span>}
      </div>
      <div className="import-compact-actions">
        <span className="import-row-amount mono tabular">
          {local.isRefund ? '-' : ''}
          {formatMinor(
            isCommitted
              ? row.amount_minor
              : parseDecimalToMinor(local.amountDollars, rowCur) ?? row.amount_minor,
            rowCur,
          )}
        </span>
        {!isCommitted && (
          <button
            type="button"
            className="btn btn-sm"
            aria-label={`Edit ${rowTitle}`}
            onClick={() => onExpandRow(row.id)}
          >
            Edit
          </button>
        )}
      </div>
      {rowError && (
        <p className="import-compact-error" role="alert">
          {rowError}
        </p>
      )}
    </article>
  );
}
