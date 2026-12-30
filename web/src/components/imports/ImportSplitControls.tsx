import type { GroupMemberDTO, ImportDraftRowDTO } from '../../api/client';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import {
  currencyExponent,
  currencyInputMode,
  currencySymbol,
  formatMinor,
  formatScaledDecimalBigInt,
  normalizeCurrency,
  parseDecimalToMinor,
  parseScaledDecimalBigInt,
} from '../../lib/money';
import {
  compileSplitPreview,
  ONE_HUNDRED_PERCENT_SCALED,
  WEIGHT_SCALE_DECIMALS,
  type RowFormState,
} from './importRowHelpers';

interface ImportSplitControlsProps {
  row: ImportDraftRowDTO;
  local: RowFormState;
  groupCurrency?: string;
  draftMembers: GroupMemberDTO[];
  draftMemberNames: Record<string, string>;
  disabled: boolean;
  updateRowField: (rowId: string, updater: (prev: RowFormState) => RowFormState) => void;
}

export function ImportSplitControls({
  row,
  local,
  groupCurrency,
  draftMembers,
  draftMemberNames,
  disabled,
  updateRowField,
}: ImportSplitControlsProps) {
  const rowCur = normalizeCurrency(row.currency || groupCurrency);
  const rowSym = currencySymbol(rowCur);
  const rowStep = currencyExponent(rowCur) === 0 ? '1' : '0.01';
  const rowInputMode = currencyInputMode(rowCur);
  const amountMinor = parseDecimalToMinor(local.amountDollars, rowCur);
  const preview = compileSplitPreview(local, draftMembers, amountMinor, rowCur);
  if (local.splitMode === 'default') {
    return null;
  }
  if (local.splitMode === 'personal') {
    const payerName = draftMemberNames[local.paidByUserId] ?? local.paidByUserId;
    return (
      <div className="import-split-panel">
        <div className="split-summary-box tabular">
          100% assigned to {payerName} · {formatMinor(0, rowCur)} balance impact
        </div>
      </div>
    );
  }

  const setPercentVal = (memberId: string, val: string) => {
    updateRowField(row.id, (prev) => {
      const nextPercents = { ...prev.percents, [memberId]: val };
      if (draftMembers.length === 2) {
        const other = draftMembers.find((m) => m.id !== memberId);
        const scaled = parseScaledDecimalBigInt(val, WEIGHT_SCALE_DECIMALS);
        if (
          other &&
          val.trim() !== '' &&
          scaled !== null &&
          scaled >= 0n &&
          scaled <= ONE_HUNDRED_PERCENT_SCALED
        ) {
          nextPercents[other.id] = formatScaledDecimalBigInt(
            ONE_HUNDRED_PERCENT_SCALED - scaled,
            WEIGHT_SCALE_DECIMALS,
          );
        }
      }
      return { ...prev, percents: nextPercents };
    });
  };

  const rowTitle =
    formatExpenseTitle(local.payee, local.description) ||
    formatExpenseTitle(row.payee, row.description);

  return (
    <div className="import-split-panel">
      {local.splitMode === 'equal' && (
        <fieldset className="fieldset-plain">
          <legend className="hint" style={{ fontWeight: 650, marginBottom: '0.25rem' }}>
            Equal split participants for {rowTitle}
          </legend>
          <div className="checkbox-row">
            {draftMembers.map((m) => {
              const checked = local.participants.includes(m.id);
              return (
                <label key={m.id} className="checkbox-pill">
                  <input
                    type="checkbox"
                    disabled={disabled}
                    checked={checked}
                    onChange={() =>
                      updateRowField(row.id, (prev) => ({
                        ...prev,
                        participants: checked
                          ? prev.participants.filter((id) => id !== m.id)
                          : [...prev.participants, m.id],
                      }))
                    }
                  />
                  <span>{draftMemberNames[m.id] ?? m.name}</span>
                </label>
              );
            })}
          </div>
        </fieldset>
      )}

      {local.splitMode === 'percent' && (
        <fieldset className="fieldset-plain">
          <legend className="hint" style={{ fontWeight: 650, marginBottom: '0.25rem' }}>
            Percent split for {rowTitle}
          </legend>
          <div className="import-split-inputs">
            {draftMembers.map((m) => {
              const id = `import-row-${row.id}-pct-${m.id}`;
              return (
                <div key={m.id} className="import-split-member">
                  <label htmlFor={id}>{draftMemberNames[m.id] ?? m.name} %</label>
                  <input
                    id={id}
                    type="number"
                    step="0.01"
                    min="0"
                    max="100"
                    disabled={disabled}
                    className="input input-compact mono tabular"
                    value={local.percents[m.id] ?? ''}
                    onChange={(e) => setPercentVal(m.id, e.target.value)}
                  />
                </div>
              );
            })}
          </div>
        </fieldset>
      )}

      {local.splitMode === 'exact' && (
        <fieldset className="fieldset-plain">
          <legend className="hint" style={{ fontWeight: 650, marginBottom: '0.25rem' }}>
            Exact split amounts for {rowTitle}
          </legend>
          <div className="import-split-inputs">
            {draftMembers.map((m) => {
              const id = `import-row-${row.id}-exact-${m.id}`;
              return (
                <div key={m.id} className="import-split-member">
                  <label htmlFor={id}>
                    {draftMemberNames[m.id] ?? m.name} {rowSym}
                  </label>
                  <input
                    id={id}
                    type="number"
                    inputMode={rowInputMode}
                    step={rowStep}
                    min="0"
                    disabled={disabled}
                    className="input input-compact mono tabular"
                    value={local.exacts[m.id] ?? ''}
                    onChange={(e) =>
                      updateRowField(row.id, (prev) => ({
                        ...prev,
                        exacts: { ...prev.exacts, [m.id]: e.target.value },
                      }))
                    }
                  />
                </div>
              );
            })}
          </div>
        </fieldset>
      )}

      {local.splitMode === 'shares' && (
        <fieldset className="fieldset-plain">
          <legend className="hint" style={{ fontWeight: 650, marginBottom: '0.25rem' }}>
            Share weights for {rowTitle}
          </legend>
          <div className="import-split-inputs">
            {draftMembers.map((m) => {
              const id = `import-row-${row.id}-shares-${m.id}`;
              return (
                <div key={m.id} className="import-split-member">
                  <label htmlFor={id}>{draftMemberNames[m.id] ?? m.name} shares</label>
                  <input
                    id={id}
                    type="number"
                    step="any"
                    min="0"
                    disabled={disabled}
                    className="input input-compact mono tabular"
                    value={local.shares[m.id] ?? ''}
                    onChange={(e) =>
                      updateRowField(row.id, (prev) => ({
                        ...prev,
                        shares: { ...prev.shares, [m.id]: e.target.value },
                      }))
                    }
                  />
                </div>
              );
            })}
          </div>
        </fieldset>
      )}

      {preview.error ? (
        <div className="hint tone-neg" role="status" aria-live="polite">
          {preview.error}
        </div>
      ) : preview.breakdown ? (
        <div className="split-summary-box tabular">
          {draftMembers
            .filter((m) => (preview.breakdown?.[m.id] ?? 0) > 0 || local.splitMode !== 'equal')
            .map(
              (m) =>
                `${draftMemberNames[m.id] ?? m.name}: ${formatMinor(preview.breakdown?.[m.id] ?? 0, rowCur)}`,
            )
            .join(' · ')}
        </div>
      ) : null}
    </div>
  );
}
