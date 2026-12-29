import type {
  GroupMemberDTO,
  ImportDraftRowDTO,
} from '../../api/client';
import {
  SETTLEMENT_METHOD_LABELS,
  type DiscardRowTarget,
  type RowFormState,
  type SettlementMethod,
} from './importRowHelpers';

interface ImportSettlementRowFieldsProps {
  draftId: string;
  row: ImportDraftRowDTO;
  local: RowFormState;
  currentUserId: string;
  draftMembers: GroupMemberDTO[];
  draftMemberNames: Record<string, string>;
  rowIdPrefix: string;
  dateId: string;
  amtId: string;
  rowSym: string;
  rowStep: string;
  rowInputMode: 'numeric' | 'decimal';
  rowFxBadge: string | null;
  isCommitted: boolean;
  controlsDisabled: boolean;
  dirty: boolean;
  isSaving: boolean;
  isDeleting: boolean;
  fromName: string;
  toName: string;
  rowTitle: string;
  updateRowField: (
    rowId: string,
    updater: (prev: RowFormState) => RowFormState,
  ) => void;
  onSaveRow: (row: ImportDraftRowDTO) => void;
  onRequestDiscardRow: (target: DiscardRowTarget) => void;
}

export function ImportSettlementRowFields({
  draftId,
  row,
  local,
  currentUserId,
  draftMembers,
  draftMemberNames,
  rowIdPrefix,
  dateId,
  amtId,
  rowSym,
  rowStep,
  rowInputMode,
  rowFxBadge,
  isCommitted,
  controlsDisabled,
  dirty,
  isSaving,
  isDeleting,
  fromName,
  toName,
  rowTitle,
  updateRowField,
  onSaveRow,
  onRequestDiscardRow,
}: ImportSettlementRowFieldsProps) {
  return (
    <>
      <div className="import-row-grid">
        <div className="field">
          <label htmlFor={`${rowIdPrefix}-from`}>From</label>
          <select
            id={`${rowIdPrefix}-from`}
            className="input input-compact"
            disabled={controlsDisabled}
            value={local.paidByUserId}
            onChange={(e) =>
              updateRowField(row.id, (prev) => ({
                ...prev,
                paidByUserId: e.target.value,
              }))
            }
          >
            {draftMembers.map((m) => (
              <option
                key={m.id}
                value={m.id}
                disabled={m.id === local.settlementToUserId}
              >
                {draftMemberNames[m.id] ?? m.name}
                {m.id === currentUserId ? ' (You)' : ''}
              </option>
            ))}
          </select>
        </div>

        <div className="field">
          <label htmlFor={`${rowIdPrefix}-to`}>To</label>
          <select
            id={`${rowIdPrefix}-to`}
            className="input input-compact"
            disabled={controlsDisabled}
            value={local.settlementToUserId}
            onChange={(e) =>
              updateRowField(row.id, (prev) => ({
                ...prev,
                settlementToUserId: e.target.value,
              }))
            }
          >
            <option value="">— Select recipient —</option>
            {draftMembers.map((m) => (
              <option
                key={m.id}
                value={m.id}
                disabled={m.id === local.paidByUserId}
              >
                {draftMemberNames[m.id] ?? m.name}
                {m.id === currentUserId ? ' (You)' : ''}
              </option>
            ))}
          </select>
        </div>

        <div className="field">
          <label htmlFor={`${rowIdPrefix}-method`}>Method</label>
          <select
            id={`${rowIdPrefix}-method`}
            className="input input-compact"
            disabled={controlsDisabled}
            value={local.settlementMethod}
            onChange={(e) =>
              updateRowField(row.id, (prev) => ({
                ...prev,
                settlementMethod: e.target.value as SettlementMethod,
              }))
            }
          >
            {(['venmo', 'zelle', 'cash', 'bank'] as SettlementMethod[]).map((method) => (
              <option key={method} value={method}>
                {SETTLEMENT_METHOD_LABELS[method]}
              </option>
            ))}
          </select>
        </div>

        <div className="field">
          <label htmlFor={dateId}>Date</label>
          <input
            id={dateId}
            type="date"
            className="input input-compact mono"
            disabled={controlsDisabled}
            value={local.rowDate}
            onChange={(e) =>
              updateRowField(row.id, (prev) => ({
                ...prev,
                rowDate: e.target.value,
              }))
            }
          />
        </div>

        <div className="field">
          <label htmlFor={amtId}>Amount ({rowSym})</label>
          <input
            id={amtId}
            type="number"
            inputMode={rowInputMode}
            step={rowStep}
            min={rowStep}
            className="input input-compact mono tabular"
            disabled={controlsDisabled}
            value={local.amountDollars}
            onChange={(e) =>
              updateRowField(row.id, (prev) => ({
                ...prev,
                amountDollars: e.target.value,
              }))
            }
          />
          {rowFxBadge && !isCommitted && (
            <span className="hint">
              Changing the amount clears imported original-currency FX metadata.
            </span>
          )}
        </div>

        <div className="field">
          <label htmlFor={`${rowIdPrefix}-note`}>Note</label>
          <input
            id={`${rowIdPrefix}-note`}
            type="text"
            className="input input-compact"
            maxLength={500}
            placeholder="Optional note"
            disabled={controlsDisabled}
            value={local.note}
            onChange={(e) =>
              updateRowField(row.id, (prev) => ({
                ...prev,
                note: e.target.value,
              }))
            }
          />
        </div>
      </div>

      <div className="import-row-footer">
        <span className="hint tabular">
          {fromName} → {toName} · {SETTLEMENT_METHOD_LABELS[local.settlementMethod] || 'Bank'}
        </span>
        <div className="flex-wrap">
          <button
            type="button"
            className="btn btn-primary btn-sm"
            aria-label={`Save Row ${rowTitle}`}
            disabled={!dirty || controlsDisabled}
            onClick={() => onSaveRow(row)}
          >
            {isSaving ? 'Saving…' : 'Save Row'}
          </button>
          <button
            type="button"
            className="btn btn-danger btn-sm"
            aria-label={`Discard Row ${rowTitle}`}
            disabled={controlsDisabled}
            onClick={() =>
              onRequestDiscardRow({
                draftId,
                rowId: row.id,
                label: rowTitle,
              })
            }
          >
            {isDeleting ? 'Removing…' : 'Discard Row'}
          </button>
        </div>
      </div>
    </>
  );
}
