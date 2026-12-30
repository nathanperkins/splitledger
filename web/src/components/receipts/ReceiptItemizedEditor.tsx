import type { Dispatch, SetStateAction } from 'react';
import type { GroupDetailDTO, ScanReceiptResponse } from '../../api/client';
import {
  computeDraftCategoryBreakdown,
  resolveCategoryIcon,
} from '../../lib/categories';
import {
  formatMinor,
  parseSignedDecimalToMinor,
  type computeItemizedAllocationBigInt,
} from '../../lib/money';
import type { ParsedReceiptItem } from '../../lib/receiptSplit';
import { applyItemAmountInputChange } from '../expenses/SplitEditor';
import type { DraftReceiptItem } from './scanReceiptHelpers';

interface ReceiptItemizedEditorProps {
  group: GroupDetailDTO;
  scan: ScanReceiptResponse;
  memberIds: string[];
  groupCurrency: string;
  curSym: string;
  curStep: string;
  curInputMode: 'decimal' | 'numeric';
  idPrefix: string;
  category: string;
  items: DraftReceiptItem[];
  setItems: Dispatch<SetStateAction<DraftReceiptItem[]>>;
  autoSwitchNote: string;
  setAutoSwitchNote: Dispatch<SetStateAction<string>>;
  taxDollars: string;
  setTaxDollars: Dispatch<SetStateAction<string>>;
  tipDollars: string;
  setTipDollars: Dispatch<SetStateAction<string>>;
  parsedItems: ParsedReceiptItem[];
  parsedTaxMinor: number | null;
  parsedTipMinor: number | null;
  validationError: string;
  allocation: ReturnType<typeof computeItemizedAllocationBigInt> | null;
  saving: boolean;
  scanning: boolean;
  onAddBlankItem: () => void;
  onAddBlankProportionalItem: () => void;
  onToggleMember: (key: string, userId: string) => void;
  onToggleSharedAll: (key: string) => void;
}

export function ReceiptItemizedEditor({
  group,
  scan,
  memberIds,
  groupCurrency,
  curSym,
  curStep,
  curInputMode,
  idPrefix,
  category,
  items,
  setItems,
  autoSwitchNote,
  setAutoSwitchNote,
  taxDollars,
  setTaxDollars,
  tipDollars,
  setTipDollars,
  parsedItems,
  parsedTaxMinor,
  parsedTipMinor,
  validationError,
  allocation,
  saving,
  scanning,
  onAddBlankItem,
  onAddBlankProportionalItem,
  onToggleMember,
  onToggleSharedAll,
}: ReceiptItemizedEditorProps) {
  return (
    <>
      <div className="receipt-items-header">
        <h2 className="history-heading" style={{ margin: 0 }}>
          Extracted Line Items ({items.length})
        </h2>
        <div className="flex-wrap">
          <button
            type="button"
            className="btn btn-sm"
            disabled={scanning || saving}
            onClick={onAddBlankItem}
          >
            + Add Line Item
          </button>
          <button
            type="button"
            className="btn btn-sm"
            disabled={scanning || saving}
            onClick={onAddBlankProportionalItem}
          >
            + Add Discount / Fee
          </button>
        </div>
      </div>
      {autoSwitchNote && (
        <div className="hint" role="status" aria-live="polite">
          {autoSwitchNote}
        </div>
      )}

      <div className="split-grid">
        {items.map((row, idx) => {
          const itemLabel = row.name.trim() || `Item ${idx + 1}`;
          const allSelected = memberIds.every((id) =>
            row.assignedUserIds.includes(id),
          );
          return (
            <fieldset key={row.key} className="itemized-row-card fieldset-plain">
              <legend className="visually-hidden">
                {itemLabel} details and assignees
              </legend>
              <div className="itemized-row-top">
                <input
                  type="text"
                  name={`item_name_${idx}`}
                  className="input input-compact"
                  placeholder="Item name"
                  aria-label={`Item ${idx + 1} name`}
                  disabled={saving || scanning}
                  value={row.name}
                  onChange={(e) =>
                    setItems((prev) =>
                      prev.map((r) =>
                        r.key === row.key ? { ...r, name: e.target.value } : r,
                      ),
                    )
                  }
                />
                {(() => {
                  const isProp = row.allocationMode === 'proportional';
                  return (
                    <input
                      type="text"
                      name={`item_price_${idx}`}
                      inputMode="text"
                      className="input input-compact mono tabular"
                      placeholder={isProp ? `± Price ${curSym}` : `Price ${curSym}`}
                      aria-label={`${itemLabel} line total`}
                      disabled={saving || scanning}
                      value={row.dollars}
                      onChange={(e) => {
                        const updated = applyItemAmountInputChange(
                          row,
                          e.target.value,
                          groupCurrency,
                        );
                        if (
                          row.allocationMode !== 'proportional' &&
                          updated.allocationMode === 'proportional'
                        ) {
                          setAutoSwitchNote(
                            `Switched "${itemLabel}" to Proportional and cleared assignees and category.`,
                          );
                        }
                        setItems((prev) =>
                          prev.map((r) => (r.key === row.key ? updated : r)),
                        );
                      }}
                    />
                  );
                })()}
                <input
                  type="number"
                  name={`item_qty_${idx}`}
                  step="1"
                  min="1"
                  className="input input-compact mono tabular"
                  placeholder="Qty"
                  aria-label={`${itemLabel} quantity`}
                  disabled={saving || scanning}
                  value={row.quantity}
                  onChange={(e) =>
                    setItems((prev) =>
                      prev.map((r) =>
                        r.key === row.key ? { ...r, quantity: e.target.value } : r,
                      ),
                    )
                  }
                />
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  aria-label={`Remove ${itemLabel}`}
                  disabled={items.length === 1 || saving || scanning}
                  onClick={() =>
                    setItems((prev) => prev.filter((r) => r.key !== row.key))
                  }
                >
                  ×
                </button>
              </div>

              <div className="itemized-row-footer">
                {(() => {
                  const isProp = row.allocationMode === 'proportional';
                  const parentLabel = category || scan?.suggested_category || 'Other';
                  return (
                    <div className="receipt-chip-row" role="group" aria-label={`Allocation for ${itemLabel}`}>
                      <select
                        className="input input-compact item-allocation-select"
                        aria-label={`Allocation mode for ${itemLabel}`}
                        disabled={saving || scanning}
                        value={isProp ? 'proportional' : 'assigned'}
                        onChange={(e) => {
                          const nextMode =
                            e.target.value === 'proportional' ? 'proportional' : 'assigned';
                          setAutoSwitchNote('');
                          setItems((prev) =>
                            prev.map((r) => {
                              if (r.key !== row.key) {
                                return r;
                              }
                              const parsedRow = parseSignedDecimalToMinor(
                                r.dollars,
                                groupCurrency,
                              );
                              const nextCat =
                                nextMode === 'proportional' &&
                                parsedRow !== null &&
                                parsedRow < 0
                                  ? ''
                                  : nextMode === 'assigned' &&
                                      r.category.trim().toLowerCase() ===
                                        parentLabel.toLowerCase()
                                    ? ''
                                    : r.category;
                              return {
                                ...r,
                                allocationMode: nextMode,
                                category: nextCat,
                                assignedUserIds:
                                  nextMode === 'proportional'
                                    ? []
                                    : r.assignedUserIds.length > 0
                                      ? r.assignedUserIds
                                      : memberIds.slice(),
                              };
                            }),
                          );
                        }}
                      >
                        <option value="assigned">Assigned</option>
                        <option value="proportional">Proportional</option>
                      </select>
                      {isProp ? (
                        <span className="hint">Split proportionally across assigned items</span>
                      ) : (
                        <>
                          {group.members.map((m) => {
                            const pressed = row.assignedUserIds.includes(m.id);
                            return (
                              <button
                                key={m.id}
                                type="button"
                                className="chip"
                                aria-pressed={pressed}
                                disabled={saving || scanning}
                                onClick={() => onToggleMember(row.key, m.id)}
                              >
                                {m.name}
                              </button>
                            );
                          })}
                          {group.members.length > 1 && (
                            <button
                              type="button"
                              className="chip"
                              aria-pressed={allSelected}
                              disabled={saving || scanning}
                              onClick={() => onToggleSharedAll(row.key)}
                            >
                              Shared
                            </button>
                          )}
                        </>
                      )}
                    </div>
                  );
                })()}
                {group.categories.length > 0 && (() => {
                  const isProp = row.allocationMode === 'proportional';
                  const parsedRowMinor = isProp
                    ? parseSignedDecimalToMinor(row.dollars, groupCurrency)
                    : null;
                  const isNegProp = isProp && parsedRowMinor !== null && parsedRowMinor < 0;
                  const parentLabel = category || scan?.suggested_category || 'Other';
                  return (
                    <select
                      className="input input-compact item-category-select"
                      aria-label={`Category for ${itemLabel}`}
                      disabled={saving || scanning || isNegProp}
                      value={isNegProp ? '' : row.category}
                      onChange={(e) =>
                        setItems((prev) =>
                          prev.map((r) =>
                            r.key === row.key ? { ...r, category: e.target.value } : r,
                          ),
                        )
                      }
                    >
                      <option value="">
                        {isProp
                          ? 'Spread proportionally'
                          : `Same as receipt (${parentLabel})`}
                      </option>
                      {!isNegProp &&
                        group.categories
                          .filter(
                            (c) => isProp || c.toLowerCase() !== parentLabel.toLowerCase(),
                          )
                          .map((cat) => (
                            <option key={cat} value={cat}>
                              {resolveCategoryIcon(cat, group.category_icons)} {cat}
                            </option>
                          ))}
                    </select>
                  );
                })()}
              </div>
            </fieldset>
          );
        })}
      </div>

      <div className="form-row-2">
        <div className="field">
          <label htmlFor={`${idPrefix}-tax`}>Tax ({curSym})</label>
          <input
            id={`${idPrefix}-tax`}
            name="tax"
            type="number"
            inputMode={curInputMode}
            step={curStep}
            min="0"
            className="input mono tabular"
            disabled={saving || scanning}
            value={taxDollars}
            onChange={(e) => setTaxDollars(e.target.value)}
          />
        </div>

        <div className="field">
          <label htmlFor={`${idPrefix}-tip`}>Tip ({curSym})</label>
          <input
            id={`${idPrefix}-tip`}
            name="tip"
            type="number"
            inputMode={curInputMode}
            step={curStep}
            min="0"
            className="input mono tabular"
            disabled={saving || scanning}
            value={tipDollars}
            onChange={(e) => setTipDollars(e.target.value)}
          />
        </div>
      </div>

      {(() => {
        const mixed = computeDraftCategoryBreakdown(
          parsedItems,
          parsedTaxMinor ?? 0,
          parsedTipMinor ?? 0,
          category || scan?.suggested_category || 'Other',
        );
        if (mixed.length <= 1) {
          return null;
        }
        return (
          <div className="mixed-category-summary hint tabular" aria-live="polite">
            <strong>{mixed.length} categories:</strong>{' '}
            {mixed
              .map(
                (sl) =>
                  `${resolveCategoryIcon(sl.category, group.category_icons)} ${sl.category} ${formatMinor(sl.amount_minor, groupCurrency)}`,
              )
              .join(', ')}
          </div>
        );
      })()}

      {validationError ? (
        <div className="alert alert-danger" role="alert">
          {validationError}
        </div>
      ) : allocation ? (
        <div className="split-summary-box receipt-breakdown-box tabular" aria-live="polite">
          <div className="flex-between">
            <strong>Proportional Breakdown</strong>
            <strong className="mono">
              Total: {formatMinor(allocation.grandTotalMinor, groupCurrency)}
            </strong>
          </div>
          <div className="receipt-breakdown-grid">
            {group.members.map((m) => {
              const share = allocation.byUser[m.id] ?? {
                subtotalMinor: 0,
                taxMinor: 0,
                tipMinor: 0,
                propMinor: 0,
                totalMinor: 0,
              };
              const propLabel =
                share.taxMinor > 0
                  ? ` + ${formatMinor(share.taxMinor, groupCurrency)} tax`
                  : share.tipMinor > 0
                    ? ` + ${formatMinor(share.tipMinor, groupCurrency)} tip`
                    : share.propMinor > 0
                      ? ` + ${formatMinor(share.propMinor, groupCurrency)} tax/tip/fees`
                      : share.propMinor < 0
                        ? ` - ${formatMinor(-share.propMinor, groupCurrency)} discount`
                        : '';
              return (
                <div key={m.id} className="receipt-breakdown-row">
                  <span>
                    <strong>{m.name}</strong>{' '}
                    <span className="hint">
                      ({formatMinor(share.subtotalMinor, groupCurrency)}
                      {propLabel})
                    </span>
                  </span>
                  <strong className="mono">{formatMinor(share.totalMinor, groupCurrency)}</strong>
                </div>
              );
            })}
          </div>
        </div>
      ) : null}
    </>
  );
}
