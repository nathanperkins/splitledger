import { useState } from 'react';
import type { GroupMemberDTO } from '../../api/client';
import { computeDraftCategoryBreakdown, resolveCategoryIcon } from '../../lib/categories';
import {
  currencyExponent,
  currencyInputMode,
  currencySymbol,
  minorToInputValue,
  formatMinor,
  formatNum,
  parseDecimalToMinor,
  parseSignedDecimalToMinor,
} from '../../lib/money';
import {
  applyGroupDefaultToDraft,
  applyItemAmountInputChange,
  buildDuplicateExpenseDraft,
  buildSavedSplitDraft,
  compileSplitDraft,
  compileStoredItems,
  computeItemizedGrandTotalMinor,
  createInitialSplitDraft,
  isDraftMatchingGroupDefault,
  serializeSplitDraft,
  switchSplitDraftMode,
  type GroupDefaultSplitSpec,
  type SplitDraftItem,
  type SplitDraftState,
  type SplitMode,
} from '../../lib/splitDraft';

export {
  applyGroupDefaultToDraft,
  applyItemAmountInputChange,
  buildDuplicateExpenseDraft,
  buildSavedSplitDraft,
  compileSplitDraft,
  compileStoredItems,
  computeItemizedGrandTotalMinor,
  createInitialSplitDraft,
  isDraftMatchingGroupDefault,
  serializeSplitDraft,
  switchSplitDraftMode,
  type GroupDefaultSplitSpec,
  type SplitDraftItem,
  type SplitDraftState,
  type SplitMode,
};

export interface StoredLineItemsSectionProps {
  draft: SplitDraftState;
  onChange: (next: SplitDraftState) => void;
  amountMinor: number | null;
  currency?: string;
  idPrefix: string;
  modeLabel: string;
  isPersonal?: boolean;
  disabled?: boolean;
  disableReason?: string;
  categories?: string[];
  parentCategory?: string;
  categoryIcons?: Readonly<Record<string, string>>;
  showInlineError?: boolean;
  onSyncTotalMinor?: (totalMinor: number) => void;
}

export function StoredLineItemsSection({
  draft,
  onChange,
  amountMinor,
  currency = 'USD',
  idPrefix,
  modeLabel,
  isPersonal = false,
  disabled = false,
  disableReason,
  categories,
  parentCategory,
  categoryIcons,
  showInlineError = false,
  onSyncTotalMinor,
}: StoredLineItemsSectionProps) {
  const [autoSwitchNote, setAutoSwitchNote] = useState('');
  const [clearedSnapshot, setClearedSnapshot] = useState<{
    items: SplitDraftItem[];
    taxDollars: string;
    tipDollars: string;
  } | null>(null);
  const emitChange = (next: SplitDraftState) => {
    if (!disabled) {
      onChange(next);
    }
  };
  const symbol = currencySymbol(currency);
  const step = currencyExponent(currency) === 0 ? '1' : '0.01';
  const inputMode = currencyInputMode(currency);
  const zeroInput = minorToInputValue(0, currency);
  const itemsTotalMinor = draft.includeItems
    ? computeItemizedGrandTotalMinor(draft, currency)
    : null;
  const storedErr =
    showInlineError && draft.includeItems ? compileStoredItems(draft, currency).error : undefined;
  const sectionDisabled = disabled || Boolean(disableReason);

  const clearItems = () => {
    const hadContent =
      draft.items.some((r) => r.name.trim() !== '' || r.dollars.trim() !== '') ||
      (parseDecimalToMinor(draft.taxDollars || '0', currency) ?? 0) > 0 ||
      (parseDecimalToMinor(draft.tipDollars || '0', currency) ?? 0) > 0;
    setClearedSnapshot(
      hadContent
        ? {
            items: draft.items,
            taxDollars: draft.taxDollars,
            tipDollars: draft.tipDollars,
          }
        : null,
    );
    setAutoSwitchNote('');
    emitChange({
      ...draft,
      includeItems: false,
      items: [],
      taxDollars: zeroInput,
      tipDollars: zeroInput,
    });
  };

  if (!draft.includeItems) {
    return (
      <div className="stack-sm" style={{ marginTop: '0.25rem' }}>
        <div className="flex-wrap">
          <button
            type="button"
            className="btn btn-sm"
            disabled={sectionDisabled}
            title={disableReason}
            onClick={() => {
              setClearedSnapshot(null);
              emitChange({
                ...draft,
                includeItems: true,
                items:
                  draft.items.length > 0
                    ? draft.items
                    : [
                        {
                          key: `item-${Date.now()}-0`,
                          name: '',
                          dollars: '',
                          quantity: '1',
                          assignedUserIds: [],
                          category: '',
                          allocationMode: 'assigned',
                        },
                      ],
              });
            }}
          >
            + Add receipt line items (optional)
          </button>
          {clearedSnapshot && !sectionDisabled && (
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              onClick={() => {
                const snap = clearedSnapshot;
                setClearedSnapshot(null);
                emitChange({
                  ...draft,
                  includeItems: true,
                  items: snap.items,
                  taxDollars: snap.taxDollars,
                  tipDollars: snap.tipDollars,
                });
              }}
            >
              Undo clear ({clearedSnapshot.items.length}{' '}
              {clearedSnapshot.items.length === 1 ? 'item' : 'items'})
            </button>
          )}
          {disableReason && <span className="hint">{disableReason}</span>}
        </div>
      </div>
    );
  }

  const mismatch =
    itemsTotalMinor !== null && amountMinor !== null && itemsTotalMinor !== amountMinor;

  return (
    <div
      className="split-grid"
      style={{
        marginTop: '0.35rem',
        paddingTop: '0.6rem',
        borderTop: '1px solid var(--color-border)',
      }}
    >
      <div className="flex-between" style={{ gap: '0.5rem', flexWrap: 'wrap' }}>
        <div>
          <div className="hint" style={{ fontWeight: 650 }}>
            Receipt Line Items ({draft.items.length})
          </div>
          <div className="hint">
            {isPersonal
              ? `Saved for tracking, categories, and refunds — personal (${formatMinor(0, currency)} balance impact).`
              : `Saved for tracking, categories, and refunds — splits via ${modeLabel}.`}
          </div>
        </div>
        <button
          type="button"
          className="btn btn-sm btn-ghost"
          disabled={disabled}
          onClick={clearItems}
        >
          Clear items
        </button>
      </div>
      {disableReason && <div className="alert alert-warn">{disableReason}</div>}

      {draft.items.map((row, idx) => {
        const itemLabel = row.name.trim() || `Item ${idx + 1}`;
        const isProp = row.allocationMode === 'proportional';
        return (
          <div key={row.key} className="itemized-row-card">
            <div className="itemized-row-top">
              <input
                type="text"
                className="input input-compact"
                placeholder="Item name"
                aria-label={`Item ${idx + 1} name`}
                aria-invalid="false"
                disabled={sectionDisabled}
                value={row.name}
                onChange={(e) => {
                  const next = draft.items.map((r) =>
                    r.key === row.key ? { ...r, name: e.target.value } : r,
                  );
                  emitChange({ ...draft, items: next });
                }}
              />
              <input
                type="text"
                inputMode="text"
                className="input input-compact mono tabular"
                placeholder={isProp ? `± Total ${symbol}` : `Total ${symbol}`}
                aria-label={`${itemLabel} line total (${currency})`}
                aria-invalid="false"
                disabled={sectionDisabled}
                value={row.dollars}
                onChange={(e) => {
                  const updatedRow = applyItemAmountInputChange(row, e.target.value, currency);
                  if (
                    row.allocationMode !== 'proportional' &&
                    updatedRow.allocationMode === 'proportional'
                  ) {
                    setAutoSwitchNote(
                      `Switched "${itemLabel}" to Proportional and cleared its category.`,
                    );
                  }
                  const next = draft.items.map((r) => (r.key === row.key ? updatedRow : r));
                  emitChange({ ...draft, items: next });
                }}
              />
              <input
                type="number"
                step="1"
                min="1"
                className="input input-compact mono tabular"
                placeholder="Qty"
                aria-label={`${itemLabel} quantity`}
                aria-invalid="false"
                disabled={sectionDisabled}
                value={row.quantity}
                onChange={(e) => {
                  const next = draft.items.map((r) =>
                    r.key === row.key ? { ...r, quantity: e.target.value } : r,
                  );
                  emitChange({ ...draft, items: next });
                }}
              />
              <button
                type="button"
                className="btn btn-sm btn-ghost"
                aria-label={`Remove ${itemLabel}`}
                disabled={disabled}
                onClick={() => {
                  const remaining = draft.items.filter((r) => r.key !== row.key);
                  if (remaining.length === 0) {
                    clearItems();
                  } else {
                    emitChange({ ...draft, items: remaining });
                  }
                }}
              >
                ×
              </button>
            </div>
            <fieldset className="fieldset-plain">
              <legend className="visually-hidden">Options for {itemLabel}</legend>
              <div className="itemized-row-footer">
                <div className="checkbox-row">
                  <select
                    className="input input-compact item-allocation-select"
                    aria-label={`Allocation mode for ${itemLabel}`}
                    disabled={sectionDisabled}
                    value={isProp ? 'proportional' : 'assigned'}
                    onChange={(e) => {
                      const nextMode =
                        e.target.value === 'proportional' ? 'proportional' : 'assigned';
                      setAutoSwitchNote('');
                      const parentLabel = (parentCategory ?? '').trim() || 'Other';
                      const next = draft.items.map((r) => {
                        if (r.key !== row.key) {
                          return r;
                        }
                        const parsedRow = parseSignedDecimalToMinor(r.dollars, currency);
                        const nextCat =
                          nextMode === 'proportional' && parsedRow !== null && parsedRow < 0
                            ? ''
                            : nextMode === 'assigned' &&
                                (r.category ?? '').trim().toLowerCase() ===
                                  parentLabel.toLowerCase()
                              ? ''
                              : r.category;
                        return {
                          ...r,
                          allocationMode: nextMode as 'assigned' | 'proportional',
                          category: nextCat,
                          assignedUserIds: [],
                        };
                      });
                      emitChange({ ...draft, items: next });
                    }}
                  >
                    <option value="assigned">Item</option>
                    <option value="proportional">Proportional</option>
                  </select>
                  {isProp && <span className="hint">Discount or fee</span>}
                </div>
                {categories &&
                  categories.length > 0 &&
                  (() => {
                    const parsedRowMinor = isProp
                      ? parseSignedDecimalToMinor(row.dollars, currency)
                      : null;
                    const isNegProp = isProp && parsedRowMinor !== null && parsedRowMinor < 0;
                    const parentLabel = (parentCategory ?? '').trim() || 'Other';
                    const rowCat = isNegProp ? '' : (row.category ?? '').trim();
                    const isArchivedCat =
                      Boolean(rowCat) &&
                      !categories.some((c) => c.toLowerCase() === rowCat.toLowerCase());
                    return (
                      <select
                        className="input input-compact item-category-select"
                        aria-label={`Category for ${itemLabel}`}
                        disabled={sectionDisabled || isNegProp}
                        value={rowCat}
                        onChange={(e) => {
                          const next = draft.items.map((r) =>
                            r.key === row.key ? { ...r, category: e.target.value } : r,
                          );
                          emitChange({ ...draft, items: next });
                        }}
                      >
                        <option value="">
                          {isProp ? 'Spread proportionally' : `Same as receipt (${parentLabel})`}
                        </option>
                        {!isNegProp && isArchivedCat && (
                          <option value={rowCat}>{rowCat} (archived)</option>
                        )}
                        {!isNegProp &&
                          categories
                            .filter((c) => isProp || c.toLowerCase() !== parentLabel.toLowerCase())
                            .map((cat) => (
                              <option key={cat} value={cat}>
                                {resolveCategoryIcon(cat, categoryIcons)} {cat}
                              </option>
                            ))}
                      </select>
                    );
                  })()}
              </div>
            </fieldset>
          </div>
        );
      })}

      <div className="flex-between" style={{ gap: '0.5rem', flexWrap: 'wrap' }}>
        <div className="flex-wrap">
          <button
            type="button"
            className="btn btn-sm"
            disabled={sectionDisabled}
            onClick={() =>
              emitChange({
                ...draft,
                items: [
                  ...draft.items,
                  {
                    key: `item-${Date.now()}-${draft.items.length}`,
                    name: '',
                    dollars: '',
                    quantity: '1',
                    assignedUserIds: [],
                    category: '',
                    allocationMode: 'assigned',
                  },
                ],
              })
            }
          >
            + Add Line Item
          </button>
          <button
            type="button"
            className="btn btn-sm"
            disabled={sectionDisabled}
            onClick={() =>
              emitChange({
                ...draft,
                items: [
                  ...draft.items,
                  {
                    key: `item-${Date.now()}-${draft.items.length}`,
                    name: '',
                    dollars: '',
                    quantity: '1',
                    assignedUserIds: [],
                    category: '',
                    allocationMode: 'proportional',
                  },
                ],
              })
            }
          >
            + Add Discount / Fee
          </button>
        </div>
        <div className="flex-wrap">
          <label className="hint" htmlFor={`${idPrefix}-stored-tax`}>
            Tax {symbol}
          </label>
          <input
            id={`${idPrefix}-stored-tax`}
            type="number"
            inputMode={inputMode}
            step={step}
            min="0"
            className="input input-compact mono tabular"
            style={{ inlineSize: '5.5rem' }}
            aria-invalid="false"
            disabled={sectionDisabled}
            value={draft.taxDollars}
            onChange={(e) => emitChange({ ...draft, taxDollars: e.target.value })}
          />
          <label className="hint" htmlFor={`${idPrefix}-stored-tip`}>
            Tip {symbol}
          </label>
          <input
            id={`${idPrefix}-stored-tip`}
            type="number"
            inputMode={inputMode}
            step={step}
            min="0"
            className="input input-compact mono tabular"
            style={{ inlineSize: '5.5rem' }}
            aria-invalid="false"
            disabled={sectionDisabled}
            value={draft.tipDollars}
            onChange={(e) => emitChange({ ...draft, tipDollars: e.target.value })}
          />
        </div>
      </div>

      {categories &&
        categories.length > 0 &&
        (() => {
          const taxM = parseDecimalToMinor(draft.taxDollars || '0', currency) ?? 0;
          const tipM = parseDecimalToMinor(draft.tipDollars || '0', currency) ?? 0;
          const parsedSliceItems = draft.items.map((r) => {
            const isProp = r.allocationMode === 'proportional';
            return {
              amountMinor:
                (isProp
                  ? parseSignedDecimalToMinor(r.dollars || '0', currency)
                  : parseDecimalToMinor(r.dollars || '0', currency)) ?? 0,
              category: r.category,
              allocationMode: (isProp ? 'proportional' : 'assigned') as 'assigned' | 'proportional',
            };
          });
          const mixed = computeDraftCategoryBreakdown(parsedSliceItems, taxM, tipM, parentCategory);
          if (mixed.length <= 1) {
            return null;
          }
          return (
            <div className="mixed-category-summary hint tabular" aria-live="polite">
              <strong>{mixed.length} categories:</strong>{' '}
              {mixed
                .map(
                  (sl) =>
                    `${resolveCategoryIcon(sl.category, categoryIcons)} ${sl.category} ${formatMinor(sl.amount_minor, currency)}`,
                )
                .join(', ')}
            </div>
          );
        })()}

      {autoSwitchNote && (
        <div className="hint" role="status" aria-live="polite">
          {autoSwitchNote}
        </div>
      )}

      {itemsTotalMinor !== null && (
        <div className="flex-between" aria-live="polite">
          <span className={`hint tabular ${mismatch ? 'tone-neg' : ''}`}>
            Items + tax + tip: <strong>{formatMinor(itemsTotalMinor, currency)}</strong>
            {amountMinor !== null
              ? mismatch
                ? ` (differs from expense total ${formatMinor(amountMinor, currency)})`
                : ' (matches expense total)'
              : ''}
          </span>
          {itemsTotalMinor > 0 &&
            amountMinor !== itemsTotalMinor &&
            onSyncTotalMinor &&
            !sectionDisabled && (
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => onSyncTotalMinor(itemsTotalMinor)}
              >
                Sync total to {formatMinor(itemsTotalMinor, currency)}
              </button>
            )}
        </div>
      )}

      {showInlineError && storedErr && !mismatch && (
        <div className="alert alert-danger" role="alert">
          {storedErr}
        </div>
      )}
    </div>
  );
}

interface SplitEditorProps {
  members: GroupMemberDTO[];
  draft: SplitDraftState;
  onChange: (next: SplitDraftState) => void;
  amountMinor: number | null;
  currency?: string;
  paidByUserId?: string;
  allowedModes?: SplitMode[];
  idPrefix: string;
  hideItemizedBody?: boolean;
  disableItemized?: boolean;
  disableItemizedReason?: string;
  disabled?: boolean;
  categories?: string[];
  parentCategory?: string;
  categoryIcons?: Readonly<Record<string, string>>;
  groupDefaultSplit?: GroupDefaultSplitSpec;
  allowNonItemizedItems?: boolean;
  disableNonItemizedItems?: boolean;
  disableNonItemizedItemsReason?: string;
  hadInitialItems?: boolean;
  onSyncTotalMinor?: (totalMinor: number) => void;
}

export function SplitEditor({
  members,
  draft,
  onChange,
  amountMinor,
  currency = 'USD',
  paidByUserId,
  allowedModes = ['equal', 'percent', 'exact', 'shares', 'itemized', 'personal'],
  idPrefix,
  hideItemizedBody = false,
  disableItemized = false,
  disableItemizedReason,
  disabled = false,
  categories,
  parentCategory,
  categoryIcons,
  groupDefaultSplit,
  allowNonItemizedItems = false,
  disableNonItemizedItems = false,
  disableNonItemizedItemsReason,
  hadInitialItems = false,
  onSyncTotalMinor,
}: SplitEditorProps) {
  const [autoSwitchNote, setAutoSwitchNote] = useState('');
  const emitChange = (next: SplitDraftState) => {
    if (!disabled) {
      onChange(next);
    }
  };
  const symbol = currencySymbol(currency);
  const step = currencyExponent(currency) === 0 ? '1' : '0.01';
  const inputMode = currencyInputMode(currency);
  const modeLabels: Record<SplitMode, string> = {
    equal: 'Equal',
    percent: 'Percent (%)',
    exact: `Exact (${symbol})`,
    shares: 'Shares',
    itemized: 'Itemized',
    personal: 'Personal',
  };
  const payerName = members.find((m) => m.id === paidByUserId)?.name ?? members[0]?.name ?? 'payer';
  const compiled = compileSplitDraft(draft, members, amountMinor, currency, paidByUserId, {
    hadInitialItems,
  });
  const matchesGroupDefault = groupDefaultSplit
    ? isDraftMatchingGroupDefault(draft, members, groupDefaultSplit)
    : false;

  const switchMode = (mode: SplitMode) => {
    if (disabled || (mode === 'itemized' && disableItemized)) {
      return;
    }
    emitChange(switchSplitDraftMode(draft, mode, members, { amountMinor, currency }));
  };

  const setPercentValue = (userId: string, val: string) => {
    const nextPercents = { ...draft.percents, [userId]: val };
    if (members.length === 2) {
      const other = members.find((m) => m.id !== userId);
      const n = Number(val);
      if (other && val.trim() !== '' && Number.isFinite(n) && n >= 0 && n <= 100) {
        nextPercents[other.id] = formatNum(Math.max(0, 100 - n));
      }
    }
    emitChange({ ...draft, percents: nextPercents });
  };

  const applyPreset = (p0: number, p1: number) => {
    const [m0, m1] = members;
    if (disabled || members.length !== 2 || !m0 || !m1) {
      return;
    }
    emitChange({
      ...draft,
      mode: 'percent',
      percents: { [m0.id]: String(p0), [m1.id]: String(p1) },
    });
  };

  return (
    <fieldset disabled={disabled} style={{ border: 0, padding: 0, margin: 0, minInlineSize: 0 }}>
      <div className="split-editor">
        <div className="flex-between" style={{ gap: '0.5rem', flexWrap: 'wrap' }}>
          <div className="hint" style={{ fontWeight: 650 }}>
            Split mode
          </div>
          {groupDefaultSplit &&
            (matchesGroupDefault ? (
              <span className="hint">Using group default ({groupDefaultSplit.label})</span>
            ) : (
              <button
                type="button"
                className="btn btn-sm btn-ghost"
                disabled={disabled}
                onClick={() =>
                  emitChange(
                    applyGroupDefaultToDraft(draft, members, groupDefaultSplit, {
                      amountMinor,
                      currency,
                    }),
                  )
                }
              >
                Reset to default ({groupDefaultSplit.label})
              </button>
            ))}
        </div>
        <div className="split-mode-row" role="group" aria-label="Split mode">
          {allowedModes.map((m) => {
            const isDisabled = disabled || (m === 'itemized' && disableItemized);
            return (
              <button
                key={m}
                type="button"
                className="chip"
                aria-pressed={draft.mode === m}
                disabled={isDisabled}
                title={m === 'itemized' && disableItemized ? disableItemizedReason : undefined}
                onClick={() => switchMode(m)}
              >
                {modeLabels[m]}
              </button>
            );
          })}
        </div>
        {disableItemized && disableItemizedReason && allowedModes.includes('itemized') && (
          <span className="hint">{disableItemizedReason}</span>
        )}

        {draft.mode === 'equal' && (
          <fieldset className="fieldset-plain">
            <legend className="visually-hidden">Equal split participants</legend>
            <div className="checkbox-row">
              {members.map((m) => {
                const checked = draft.participants.includes(m.id);
                return (
                  <label key={m.id} className="checkbox-pill">
                    <input
                      type="checkbox"
                      aria-invalid="false"
                      checked={checked}
                      onChange={() => {
                        const next = checked
                          ? draft.participants.filter((id) => id !== m.id)
                          : [...draft.participants, m.id];
                        emitChange({ ...draft, participants: next });
                      }}
                    />
                    <span>{m.name}</span>
                  </label>
                );
              })}
            </div>
          </fieldset>
        )}

        {draft.mode === 'percent' && (
          <div className="split-grid">
            {members.map((m) => (
              <div key={m.id} className="split-member-row">
                <label htmlFor={`${idPrefix}-pct-${m.id}`}>{m.name}</label>
                <div className="flex-wrap">
                  <input
                    id={`${idPrefix}-pct-${m.id}`}
                    type="number"
                    step="0.01"
                    min="0"
                    max="100"
                    className="input input-compact mono tabular"
                    style={{ inlineSize: '5.5rem' }}
                    aria-invalid="false"
                    value={draft.percents[m.id] ?? ''}
                    onChange={(e) => setPercentValue(m.id, e.target.value)}
                  />
                  <span className="muted">%</span>
                </div>
              </div>
            ))}
            {members.length === 2 && (
              <div className="flex-wrap">
                {(
                  [
                    [50, 50],
                    [60, 40],
                    [70, 30],
                    [100, 0],
                  ] as const
                ).map(([a, b]) => (
                  <button
                    key={`${a}-${b}`}
                    type="button"
                    className="btn btn-sm"
                    onClick={() => applyPreset(a, b)}
                  >
                    {a}/{b}
                  </button>
                ))}
              </div>
            )}
          </div>
        )}

        {draft.mode === 'exact' && (
          <div className="split-grid">
            {members.map((m) => (
              <div key={m.id} className="split-member-row">
                <label htmlFor={`${idPrefix}-exact-${m.id}`}>{m.name}</label>
                <div className="flex-wrap">
                  <span className="muted mono">{symbol}</span>
                  <input
                    id={`${idPrefix}-exact-${m.id}`}
                    type="number"
                    inputMode={inputMode}
                    step={step}
                    min="0"
                    className="input input-compact mono tabular"
                    style={{ inlineSize: '6.5rem' }}
                    aria-invalid="false"
                    value={draft.exacts[m.id] ?? ''}
                    onChange={(e) =>
                      emitChange({
                        ...draft,
                        exacts: { ...draft.exacts, [m.id]: e.target.value },
                      })
                    }
                  />
                </div>
              </div>
            ))}
          </div>
        )}

        {draft.mode === 'shares' && (
          <div className="split-grid">
            {members.map((m) => (
              <div key={m.id} className="split-member-row">
                <label htmlFor={`${idPrefix}-share-${m.id}`}>{m.name} shares</label>
                <input
                  id={`${idPrefix}-share-${m.id}`}
                  type="number"
                  step="any"
                  min="0.01"
                  className="input input-compact mono tabular"
                  style={{ inlineSize: '5.5rem' }}
                  aria-invalid="false"
                  value={draft.shares[m.id] ?? ''}
                  onChange={(e) =>
                    emitChange({
                      ...draft,
                      shares: { ...draft.shares, [m.id]: e.target.value },
                    })
                  }
                />
              </div>
            ))}
          </div>
        )}

        {draft.mode === 'itemized' && !hideItemizedBody && (
          <div className="split-grid">
            {draft.items.map((row, idx) => {
              const itemLabel = row.name.trim() || `Item ${idx + 1}`;
              return (
                <div key={row.key} className="itemized-row-card">
                  <div className="itemized-row-top">
                    <input
                      type="text"
                      className="input input-compact"
                      placeholder="Item name"
                      aria-label={`Item ${idx + 1} name`}
                      aria-invalid="false"
                      value={row.name}
                      onChange={(e) => {
                        const next = draft.items.map((r) =>
                          r.key === row.key ? { ...r, name: e.target.value } : r,
                        );
                        emitChange({ ...draft, items: next });
                      }}
                    />
                    {(() => {
                      const isProp = row.allocationMode === 'proportional';
                      return (
                        <input
                          type="text"
                          inputMode="text"
                          className="input input-compact mono tabular"
                          placeholder={isProp ? `± Total ${symbol}` : `Total ${symbol}`}
                          aria-label={`${itemLabel} line total (${currency})`}
                          aria-invalid="false"
                          value={row.dollars}
                          onChange={(e) => {
                            const updatedRow = applyItemAmountInputChange(
                              row,
                              e.target.value,
                              currency,
                            );
                            if (
                              row.allocationMode !== 'proportional' &&
                              updatedRow.allocationMode === 'proportional'
                            ) {
                              setAutoSwitchNote(
                                `Switched "${itemLabel}" to Proportional and cleared assignees and category.`,
                              );
                            }
                            const next = draft.items.map((r) =>
                              r.key === row.key ? updatedRow : r,
                            );
                            emitChange({ ...draft, items: next });
                          }}
                        />
                      );
                    })()}
                    <input
                      type="number"
                      step="1"
                      min="1"
                      className="input input-compact mono tabular"
                      placeholder="Qty"
                      aria-label={`${itemLabel} quantity`}
                      aria-invalid="false"
                      value={row.quantity}
                      onChange={(e) => {
                        const next = draft.items.map((r) =>
                          r.key === row.key ? { ...r, quantity: e.target.value } : r,
                        );
                        emitChange({ ...draft, items: next });
                      }}
                    />
                    <button
                      type="button"
                      className="btn btn-sm btn-ghost"
                      aria-label={`Remove ${itemLabel}`}
                      disabled={draft.items.length === 1}
                      onClick={() => {
                        emitChange({
                          ...draft,
                          items: draft.items.filter((r) => r.key !== row.key),
                        });
                      }}
                    >
                      ×
                    </button>
                  </div>
                  <fieldset className="fieldset-plain">
                    <legend className="visually-hidden">Allocation for {itemLabel}</legend>
                    <div className="itemized-row-footer">
                      {(() => {
                        const isProp = row.allocationMode === 'proportional';
                        const parentLabel = (parentCategory ?? '').trim() || 'Other';
                        return (
                          <div className="checkbox-row">
                            <select
                              className="input input-compact item-allocation-select"
                              aria-label={`Allocation mode for ${itemLabel}`}
                              value={isProp ? 'proportional' : 'assigned'}
                              onChange={(e) => {
                                const nextMode =
                                  e.target.value === 'proportional' ? 'proportional' : 'assigned';
                                setAutoSwitchNote('');
                                const next = draft.items.map((r) => {
                                  if (r.key !== row.key) {
                                    return r;
                                  }
                                  const parsedRow = parseSignedDecimalToMinor(r.dollars, currency);
                                  const nextCat =
                                    nextMode === 'proportional' &&
                                    parsedRow !== null &&
                                    parsedRow < 0
                                      ? ''
                                      : nextMode === 'assigned' &&
                                          (r.category ?? '').trim().toLowerCase() ===
                                            parentLabel.toLowerCase()
                                        ? ''
                                        : r.category;
                                  return {
                                    ...r,
                                    allocationMode: nextMode as 'assigned' | 'proportional',
                                    category: nextCat,
                                    assignedUserIds:
                                      nextMode === 'proportional'
                                        ? []
                                        : r.assignedUserIds.length > 0
                                          ? r.assignedUserIds
                                          : members.map((m) => m.id),
                                  };
                                });
                                emitChange({ ...draft, items: next });
                              }}
                            >
                              <option value="assigned">Assigned</option>
                              <option value="proportional">Proportional</option>
                            </select>
                            {isProp ? (
                              <span className="hint">
                                Split proportionally across assigned items
                              </span>
                            ) : (
                              members.map((m) => {
                                const assigned = row.assignedUserIds.includes(m.id);
                                return (
                                  <label key={m.id} className="checkbox-pill">
                                    <input
                                      type="checkbox"
                                      aria-invalid="false"
                                      checked={assigned}
                                      onChange={() => {
                                        const nextIds = assigned
                                          ? row.assignedUserIds.filter((id) => id !== m.id)
                                          : [...row.assignedUserIds, m.id];
                                        const next = draft.items.map((r) =>
                                          r.key === row.key
                                            ? { ...r, assignedUserIds: nextIds }
                                            : r,
                                        );
                                        emitChange({ ...draft, items: next });
                                      }}
                                    />
                                    <span>{m.name}</span>
                                  </label>
                                );
                              })
                            )}
                          </div>
                        );
                      })()}
                      {categories &&
                        categories.length > 0 &&
                        (() => {
                          const isProp = row.allocationMode === 'proportional';
                          const parsedRowMinor = isProp
                            ? parseSignedDecimalToMinor(row.dollars, currency)
                            : null;
                          const isNegProp = isProp && parsedRowMinor !== null && parsedRowMinor < 0;
                          const parentLabel = (parentCategory ?? '').trim() || 'Other';
                          const rowCat = isNegProp ? '' : (row.category ?? '').trim();
                          const isArchivedCat =
                            Boolean(rowCat) &&
                            !categories.some((c) => c.toLowerCase() === rowCat.toLowerCase());
                          return (
                            <select
                              className="input input-compact item-category-select"
                              aria-label={`Category for ${itemLabel}`}
                              disabled={isNegProp}
                              value={rowCat}
                              onChange={(e) => {
                                const next = draft.items.map((r) =>
                                  r.key === row.key ? { ...r, category: e.target.value } : r,
                                );
                                emitChange({ ...draft, items: next });
                              }}
                            >
                              <option value="">
                                {isProp
                                  ? 'Spread proportionally'
                                  : `Same as receipt (${parentLabel})`}
                              </option>
                              {!isNegProp && isArchivedCat && (
                                <option value={rowCat}>{rowCat} (archived)</option>
                              )}
                              {!isNegProp &&
                                categories
                                  .filter(
                                    (c) => isProp || c.toLowerCase() !== parentLabel.toLowerCase(),
                                  )
                                  .map((cat) => (
                                    <option key={cat} value={cat}>
                                      {resolveCategoryIcon(cat, categoryIcons)} {cat}
                                    </option>
                                  ))}
                            </select>
                          );
                        })()}
                    </div>
                  </fieldset>
                </div>
              );
            })}
            {autoSwitchNote && (
              <div className="hint" role="status" aria-live="polite">
                {autoSwitchNote}
              </div>
            )}
            <div className="flex-between" style={{ gap: '0.5rem', flexWrap: 'wrap' }}>
              <div className="flex-wrap">
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() =>
                    emitChange({
                      ...draft,
                      items: [
                        ...draft.items,
                        {
                          key: `item-${Date.now()}-${draft.items.length}`,
                          name: '',
                          dollars: '',
                          quantity: '1',
                          assignedUserIds: members.map((m) => m.id),
                          category: '',
                          allocationMode: 'assigned',
                        },
                      ],
                    })
                  }
                >
                  + Add Line Item
                </button>
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() =>
                    emitChange({
                      ...draft,
                      items: [
                        ...draft.items,
                        {
                          key: `item-${Date.now()}-${draft.items.length}`,
                          name: '',
                          dollars: '',
                          quantity: '1',
                          assignedUserIds: [],
                          category: '',
                          allocationMode: 'proportional',
                        },
                      ],
                    })
                  }
                >
                  + Add Discount / Fee
                </button>
              </div>
              <div className="flex-wrap">
                <label className="hint" htmlFor={`${idPrefix}-tax`}>
                  Tax {symbol}
                </label>
                <input
                  id={`${idPrefix}-tax`}
                  type="number"
                  inputMode={inputMode}
                  step={step}
                  min="0"
                  className="input input-compact mono tabular"
                  style={{ inlineSize: '5.5rem' }}
                  aria-invalid="false"
                  value={draft.taxDollars}
                  onChange={(e) => emitChange({ ...draft, taxDollars: e.target.value })}
                />
                <label className="hint" htmlFor={`${idPrefix}-tip`}>
                  Tip {symbol}
                </label>
                <input
                  id={`${idPrefix}-tip`}
                  type="number"
                  inputMode={inputMode}
                  step={step}
                  min="0"
                  className="input input-compact mono tabular"
                  style={{ inlineSize: '5.5rem' }}
                  aria-invalid="false"
                  value={draft.tipDollars}
                  onChange={(e) => emitChange({ ...draft, tipDollars: e.target.value })}
                />
              </div>
            </div>
            {categories &&
              categories.length > 0 &&
              (() => {
                const taxM = parseDecimalToMinor(draft.taxDollars || '0', currency) ?? 0;
                const tipM = parseDecimalToMinor(draft.tipDollars || '0', currency) ?? 0;
                const parsedSliceItems = draft.items.map((r) => {
                  const isProp = r.allocationMode === 'proportional';
                  return {
                    amountMinor:
                      (isProp
                        ? parseSignedDecimalToMinor(r.dollars || '0', currency)
                        : parseDecimalToMinor(r.dollars || '0', currency)) ?? 0,
                    category: r.category,
                    allocationMode: (isProp ? 'proportional' : 'assigned') as
                      | 'assigned'
                      | 'proportional',
                  };
                });
                const mixed = computeDraftCategoryBreakdown(
                  parsedSliceItems,
                  taxM,
                  tipM,
                  parentCategory,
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
                          `${resolveCategoryIcon(sl.category, categoryIcons)} ${sl.category} ${formatMinor(sl.amount_minor, currency)}`,
                      )
                      .join(', ')}
                  </div>
                );
              })()}
          </div>
        )}

        {allowNonItemizedItems && draft.mode !== 'itemized' && (
          <StoredLineItemsSection
            draft={draft}
            onChange={emitChange}
            amountMinor={amountMinor}
            currency={currency}
            idPrefix={idPrefix}
            modeLabel={modeLabels[draft.mode]}
            isPersonal={draft.mode === 'personal'}
            disabled={disabled}
            disableReason={disableNonItemizedItems ? disableNonItemizedItemsReason : undefined}
            categories={categories}
            parentCategory={parentCategory}
            categoryIcons={categoryIcons}
            onSyncTotalMinor={onSyncTotalMinor}
          />
        )}

        {!(hideItemizedBody && draft.mode === 'itemized') &&
          (draft.mode === 'personal' ? (
            compiled.error && amountMinor !== null ? (
              allowNonItemizedItems && compiled.itemsMismatch ? null : (
                <div className="alert alert-danger" role="alert">
                  {compiled.error}
                </div>
              )
            ) : (
              <div className="split-summary-box tabular">
                100% assigned to {payerName} · {formatMinor(0, currency)} balance impact
              </div>
            )
          ) : compiled.breakdown && !compiled.error ? (
            <div className="split-summary-box tabular">
              {members
                .filter((m) => (compiled.breakdown?.[m.id] ?? 0) > 0 || draft.mode !== 'equal')
                .map((m) => `${m.name}: ${formatMinor(compiled.breakdown?.[m.id] ?? 0, currency)}`)
                .join(' · ')}
              {compiled.totalMinor !== undefined && draft.mode === 'itemized'
                ? ` (Total: ${formatMinor(compiled.totalMinor, currency)})`
                : ''}
            </div>
          ) : compiled.error && (amountMinor !== null || draft.mode === 'itemized') ? (
            allowNonItemizedItems && draft.mode !== 'itemized' && compiled.itemsMismatch ? (
              compiled.breakdown ? (
                <div className="split-summary-box tabular">
                  {members
                    .filter((m) => (compiled.breakdown?.[m.id] ?? 0) > 0 || draft.mode !== 'equal')
                    .map(
                      (m) => `${m.name}: ${formatMinor(compiled.breakdown?.[m.id] ?? 0, currency)}`,
                    )
                    .join(' · ')}
                </div>
              ) : null
            ) : (
              <div className="alert alert-danger" role="alert">
                {compiled.error}
              </div>
            )
          ) : null)}
      </div>
    </fieldset>
  );
}
