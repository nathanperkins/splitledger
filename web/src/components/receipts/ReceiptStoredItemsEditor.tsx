import type { Dispatch, SetStateAction } from 'react';
import type { GroupDetailDTO, ScanReceiptResponse } from '../../api/client';
import {
  computeDraftCategoryBreakdown,
  resolveCategoryIcon,
} from '../../lib/categories';
import { formatMinor, parseSignedDecimalToMinor } from '../../lib/money';
import type { ParsedReceiptItem } from '../../lib/receiptSplit';
import {
  applyItemAmountInputChange,
  type SplitMode,
} from '../expenses/SplitEditor';
import {
  splitModeLabel,
  type DraftReceiptItem,
} from './scanReceiptHelpers';

interface ReceiptStoredItemsEditorProps {
  group: GroupDetailDTO;
  scan: ScanReceiptResponse;
  splitMode: SplitMode;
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
  itemValidationError: string;
  saving: boolean;
  scanning: boolean;
  onAddBlankItem: () => void;
  onAddBlankProportionalItem: () => void;
}

export function ReceiptStoredItemsEditor({
  group,
  scan,
  splitMode,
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
  itemValidationError,
  saving,
  scanning,
  onAddBlankItem,
  onAddBlankProportionalItem,
}: ReceiptStoredItemsEditorProps) {
  return (
    <div className="receipt-stored-items">
      <div className="receipt-items-header">
        <div>
          <h2 className="history-heading" style={{ margin: 0 }}>
            Stored Line Items ({items.length})
          </h2>
          <p className="hint" style={{ margin: '0.15rem 0 0' }}>
            Saved for visibility and single-item refunds — totals split via{' '}
            {splitModeLabel(splitMode)} above. Switch to Itemized to assign items per person.
          </p>
        </div>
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

      {items.length > 0 && (
        <div className="split-grid">
          {items.map((row, idx) => {
            const itemLabel = row.name.trim() || `Item ${idx + 1}`;
            const isProp = row.allocationMode === 'proportional';
            const parsedRowMinor = isProp
              ? parseSignedDecimalToMinor(row.dollars, groupCurrency)
              : null;
            const isNegProp = isProp && parsedRowMinor !== null && parsedRowMinor < 0;
            const parentLabel = category || scan?.suggested_category || 'Other';
            return (
              <fieldset key={row.key} className="itemized-row-card fieldset-plain">
                <legend className="visually-hidden">
                  {itemLabel} details and options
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
                          `Switched "${itemLabel}" to Proportional and cleared its category.`,
                        );
                      }
                      setItems((prev) =>
                        prev.map((r) => (r.key === row.key ? updated : r)),
                      );
                    }}
                  />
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
                    disabled={saving || scanning}
                    onClick={() =>
                      setItems((prev) => prev.filter((r) => r.key !== row.key))
                    }
                  >
                    ×
                  </button>
                </div>
                <div className="itemized-row-footer">
                  <div className="checkbox-row">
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
                              assignedUserIds: [],
                            };
                          }),
                        );
                      }}
                    >
                      <option value="assigned">Item</option>
                      <option value="proportional">Proportional</option>
                    </select>
                    {isProp && (
                      <span className="hint">Discount or fee</span>
                    )}
                  </div>
                  {group.categories.length > 0 && (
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
                  )}
                </div>
              </fieldset>
            );
          })}
        </div>
      )}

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

      {(items.length > 0 ||
        parsedTaxMinor === null ||
        parsedTipMinor === null ||
        parsedTaxMinor > 0 ||
        parsedTipMinor > 0) && (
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
      )}

      {itemValidationError ? (
        <div className="alert alert-danger" role="alert">
          {itemValidationError}
        </div>
      ) : parsedTaxMinor === null || parsedTipMinor === null ? (
        <div className="alert alert-danger" role="alert">
          Tax and tip must be valid non-negative amounts.
        </div>
      ) : null}
    </div>
  );
}
