import type { ExpenseItemDTO, GroupMemberDTO } from '../api/client';
import {
  computeDraftCategoryBreakdown,
  resolveCategoryIcon,
} from '../lib/categories';
import {
  allocateByWeights,
  allocateSignedExactBigInt,
  currencyExponent,
  currencyInputMode,
  currencySymbol,
  minorToInputValue,
  formatMinor,
  formatNum,
  parseDecimalToMinor,
  parseSignedDecimalToMinor,
} from '../lib/money';

export type SplitMode = 'equal' | 'percent' | 'exact' | 'shares' | 'itemized' | 'personal';

export interface SplitDraftItem {
  id?: string;
  key: string;
  name: string;
  dollars: string;
  quantity: string;
  assignedUserIds: string[];
  category?: string;
  allocationMode?: 'assigned' | 'proportional';
}

export interface SplitDraftState {
  mode: SplitMode;
  participants: string[];
  percents: Record<string, string>;
  exacts: Record<string, string>;
  shares: Record<string, string>;
  items: SplitDraftItem[];
  taxDollars: string;
  tipDollars: string;
}

/** Stable serialization of a split draft (ignores ephemeral item keys and map ordering). */
export function serializeSplitDraft(draft: SplitDraftState): string {
  const sortRecord = (rec: Record<string, string>) =>
    Object.keys(rec)
      .sort()
      .map((k) => [k, (rec[k] ?? '').trim()]);
  return JSON.stringify({
    mode: draft.mode,
    participants: [...draft.participants].sort(),
    percents: sortRecord(draft.percents),
    exacts: sortRecord(draft.exacts),
    shares: sortRecord(draft.shares),
    items: draft.items.map((it) => ({
      name: it.name,
      dollars: it.dollars,
      quantity: it.quantity,
      assignedUserIds: [...it.assignedUserIds].sort(),
      category: (it.category ?? '').trim(),
      allocationMode: it.allocationMode ?? 'assigned',
    })),
    taxDollars: draft.taxDollars.trim(),
    tipDollars: draft.tipDollars.trim(),
  });
}

export function createInitialSplitDraft(
  members: GroupMemberDTO[],
  defaultMode: SplitMode = 'equal',
  options: {
    participants?: string[];
    percents?: Record<string, number>;
    shares?: Record<string, number>;
    exacts?: Record<string, number>;
    items?: ExpenseItemDTO[];
    taxMinor?: number;
    tipMinor?: number;
    amountMinor?: number;
    currency?: string;
  } = {},
): SplitDraftState {
  const cur = options.currency ?? 'USD';
  const zeroInput = minorToInputValue(0, cur);
  const memberIds = members.map((m) => m.id);
  const participants =
    options.participants && options.participants.length > 0
      ? options.participants.filter((id) => memberIds.includes(id))
      : memberIds;

  const hasPercentsMap = options.percents !== undefined;
  const hasSharesMap = options.shares !== undefined;
  const hasExactsMap = options.exacts !== undefined;
  const equalPct = memberIds.length > 0 ? 100 / memberIds.length : 0;

  const percents: Record<string, string> = {};
  const shares: Record<string, string> = {};
  const exacts: Record<string, string> = {};

  const eqAlloc =
    !hasExactsMap && options.amountMinor && options.amountMinor > 0
      ? allocateByWeights(
          options.amountMinor,
          Object.fromEntries(memberIds.map((id) => [id, 1])),
        )
      : {};

  for (const id of memberIds) {
    percents[id] = hasPercentsMap
      ? id in options.percents!
        ? formatNum(options.percents![id])
        : '0'
      : formatNum(equalPct);

    shares[id] = hasSharesMap
      ? id in options.shares!
        ? formatNum(options.shares![id])
        : '0'
      : '1';

    exacts[id] = hasExactsMap
      ? id in options.exacts!
        ? minorToInputValue(options.exacts![id], cur)
        : zeroInput
      : id in eqAlloc
        ? minorToInputValue(eqAlloc[id], cur)
        : zeroInput;
  }

  const items: SplitDraftItem[] =
    options.items && options.items.length > 0
      ? options.items.map((it, idx) => ({
          id: it.id || undefined,
          key: it.id || `item-${idx}`,
          name: it.name,
          dollars: minorToInputValue(it.amount_minor, cur),
          quantity: String(it.quantity),
          assignedUserIds: [...it.assigned_user_ids],
          category: it.category ?? '',
          allocationMode: it.allocation_mode === 'proportional' ? 'proportional' : 'assigned',
        }))
      : [
          {
            key: `item-${Date.now()}`,
            name: '',
            dollars: '',
            quantity: '1',
            assignedUserIds: memberIds.slice(),
            category: '',
            allocationMode: 'assigned',
          },
        ];

  return {
    mode: defaultMode,
    participants: participants.length > 0 ? participants : memberIds,
    percents,
    exacts,
    shares,
    items,
    taxDollars: options.taxMinor ? minorToInputValue(options.taxMinor, cur) : zeroInput,
    tipDollars: options.tipMinor ? minorToInputValue(options.tipMinor, cur) : zeroInput,
  };
}

export function computeItemizedGrandTotalMinor(
  draft: SplitDraftState,
  currency = 'USD',
): number | null {
  let total = 0;
  for (const row of draft.items) {
    const raw = row.dollars.trim();
    if (!raw) {
      continue;
    }
    const c =
      row.allocationMode === 'proportional'
        ? parseSignedDecimalToMinor(raw, currency)
        : parseDecimalToMinor(raw, currency);
    if (c === null) {
      return null;
    }
    total += c;
  }
  const tax = parseDecimalToMinor(draft.taxDollars || '0', currency);
  const tip = parseDecimalToMinor(draft.tipDollars || '0', currency);
  if (tax === null || tip === null) {
    return null;
  }
  return total + tax + tip;
}

export interface CompiledSplitPayload {
  split_mode: SplitMode;
  amount_minor?: number;
  participants?: string[];
  percents?: Record<string, number>;
  exact_minor?: Record<string, number>;
  shares?: Record<string, number>;
  items?: ExpenseItemDTO[];
  tax_minor?: number;
  tip_minor?: number;
}

export function compileSplitDraft(
  draft: SplitDraftState,
  members: GroupMemberDTO[],
  amountMinor: number | null,
  currency = 'USD',
  paidByUserId?: string,
): {
  payload?: CompiledSplitPayload;
  totalMinor?: number;
  breakdown?: Record<string, number>;
  error?: string;
} {
  const memberIds = members.map((m) => m.id);
  const zeroStr = formatMinor(0, currency);

  if (draft.mode === 'personal') {
    if (amountMinor === null || amountMinor <= 0) {
      return { error: `Enter an amount greater than ${zeroStr}.` };
    }
    const payerId =
      paidByUserId && memberIds.includes(paidByUserId) ? paidByUserId : memberIds[0];
    return {
      payload: {
        split_mode: 'personal',
        amount_minor: amountMinor,
      },
      totalMinor: amountMinor,
      breakdown: payerId ? { [payerId]: amountMinor } : {},
    };
  }

  if (draft.mode === 'equal') {
    if (draft.participants.length === 0) {
      return { error: 'Select at least one participant.' };
    }
    if (amountMinor === null || amountMinor <= 0) {
      return { error: `Enter an amount greater than ${zeroStr}.` };
    }
    const weights = Object.fromEntries(draft.participants.map((id) => [id, 1]));
    return {
      payload: {
        split_mode: 'equal',
        amount_minor: amountMinor,
        participants: draft.participants,
      },
      totalMinor: amountMinor,
      breakdown: allocateByWeights(amountMinor, weights),
    };
  }

  if (draft.mode === 'percent') {
    if (amountMinor === null || amountMinor <= 0) {
      return { error: `Enter an amount greater than ${zeroStr}.` };
    }
    const percents: Record<string, number> = {};
    let sum = 0;
    for (const id of memberIds) {
      const val = Number(draft.percents[id] ?? '0');
      if (!Number.isFinite(val) || val < 0) {
        return { error: 'Percentages must be non-negative numbers.' };
      }
      percents[id] = val;
      sum += val;
    }
    if (Math.abs(sum - 100) > 0.05) {
      return {
        error: `Percentages sum to ${formatNum(sum)}% — must equal 100% (±0.05%).`,
      };
    }
    return {
      payload: { split_mode: 'percent', amount_minor: amountMinor, percents },
      totalMinor: amountMinor,
      breakdown: allocateByWeights(amountMinor, percents),
    };
  }

  if (draft.mode === 'exact') {
    if (amountMinor === null || amountMinor <= 0) {
      return { error: `Enter an amount greater than ${zeroStr}.` };
    }
    const exactMinor: Record<string, number> = {};
    let sum = 0;
    for (const id of memberIds) {
      const parsed = parseDecimalToMinor(draft.exacts[id] || '0', currency);
      if (parsed === null) {
        return {
          error:
            currencyExponent(currency) === 0
              ? `Exact amounts must be valid non-negative whole ${currency.toUpperCase()} amounts.`
              : `Exact amounts must be valid non-negative ${currency.toUpperCase()} amounts.`,
        };
      }
      exactMinor[id] = parsed;
      sum += parsed;
    }
    if (sum !== amountMinor) {
      return {
        error: `Exact splits total ${formatMinor(sum, currency)} — must equal ${formatMinor(amountMinor, currency)}.`,
      };
    }
    return {
      payload: {
        split_mode: 'exact',
        amount_minor: amountMinor,
        exact_minor: exactMinor,
      },
      totalMinor: amountMinor,
      breakdown: exactMinor,
    };
  }

  if (draft.mode === 'shares') {
    if (amountMinor === null || amountMinor <= 0) {
      return { error: `Enter an amount greater than ${zeroStr}.` };
    }
    const shares: Record<string, number> = {};
    let sum = 0;
    for (const id of memberIds) {
      const val = Number(draft.shares[id] ?? '0');
      if (!Number.isFinite(val) || val < 0) {
        return { error: 'Share weights must be non-negative numbers.' };
      }
      if (val > 0) {
        shares[id] = val;
        sum += val;
      }
    }
    if (sum <= 0) {
      return { error: 'At least one member must have a positive share weight.' };
    }
    return {
      payload: { split_mode: 'shares', amount_minor: amountMinor, shares },
      totalMinor: amountMinor,
      breakdown: allocateByWeights(amountMinor, shares),
    };
  }

  // itemized
  const compiledItems: ExpenseItemDTO[] = [];
  const subtotals: Record<string, number> = Object.fromEntries(
    memberIds.map((id) => [id, 0]),
  );
  const allAssigned = new Set<string>();
  let subtotalSum = 0;
  let propItemsSum = 0;
  let hasProportional = false;
  for (const row of draft.items) {
    const name = row.name.trim();
    if (!name) {
      return { error: 'Every line item needs a name.' };
    }
    const allocMode = row.allocationMode === 'proportional' ? 'proportional' : 'assigned';
    const lineMinor = parseSignedDecimalToMinor(row.dollars, currency);
    if (lineMinor === null) {
      return { error: `Invalid line total for "${name}".` };
    }
    if (allocMode === 'assigned' && lineMinor < 0) {
      return {
        error: `Negative amounts are only supported on proportional items ("${name}"). Switch allocation mode to Proportional or enter a non-negative amount.`,
      };
    }
    const qtyRaw = row.quantity.trim();
    if (!/^\d+$/.test(qtyRaw)) {
      return { error: `Quantity for "${name}" must be a positive whole number.` };
    }
    const qty = Number.parseInt(qtyRaw, 10);
    if (!Number.isSafeInteger(qty) || qty < 1) {
      return { error: `Quantity for "${name}" must be at least 1.` };
    }
    const itemCat = (row.category ?? '').trim();
    if (allocMode === 'proportional') {
      if (row.assignedUserIds.length > 0) {
        return { error: `Proportional item "${name}" cannot be assigned to specific members.` };
      }
      if (lineMinor < 0 && itemCat) {
        return { error: `Negative proportional item "${name}" cannot have an explicit category.` };
      }
      hasProportional = true;
      propItemsSum += lineMinor;
      compiledItems.push({
        ...(row.id ? { id: row.id } : {}),
        name,
        amount_minor: lineMinor,
        quantity: qty,
        assigned_user_ids: [],
        ...(itemCat ? { category: itemCat } : {}),
        allocation_mode: 'proportional',
      });
      continue;
    }
    if (row.assignedUserIds.length === 0) {
      return { error: `Assign "${name}" to at least one member.` };
    }
    compiledItems.push({
      ...(row.id ? { id: row.id } : {}),
      name,
      amount_minor: lineMinor,
      quantity: qty,
      assigned_user_ids: row.assignedUserIds,
      ...(itemCat ? { category: itemCat } : {}),
      allocation_mode: 'assigned',
    });
    const weights: Record<string, number> = {};
    for (const id of row.assignedUserIds) {
      weights[id] = 1;
      allAssigned.add(id);
    }
    const split = allocateByWeights(lineMinor, weights);
    for (const [id, c] of Object.entries(split)) {
      subtotals[id] = (subtotals[id] ?? 0) + c;
    }
    subtotalSum += lineMinor;
  }
  if (hasProportional && subtotalSum <= 0) {
    return { error: 'Proportional items require assigned items with a positive subtotal.' };
  }
  const taxMinor = parseDecimalToMinor(draft.taxDollars || '0', currency);
  const tipMinor = parseDecimalToMinor(draft.tipDollars || '0', currency);
  if (taxMinor === null || tipMinor === null) {
    return { error: 'Tax and tip must be valid non-negative amounts.' };
  }
  const propNet = taxMinor + tipMinor + propItemsSum;
  const grandTotal = subtotalSum + propNet;
  if (grandTotal <= 0) {
    return { error: `Itemized grand total must be greater than ${zeroStr}.` };
  }

  // Match Go ledger engine: allocate netted proportional charges (tax + tip + proportional items)
  // once proportionally to assigned subtotals, or equally if subtotal is zero.
  const propWeights: Record<string, bigint> =
    subtotalSum === 0
      ? Object.fromEntries(Array.from(allAssigned).map((id) => [id, 1n]))
      : Object.fromEntries(Object.entries(subtotals).map(([id, v]) => [id, BigInt(v)]));
  const propAlloc = allocateSignedExactBigInt(BigInt(propNet), propWeights);
  const breakdown: Record<string, number> = {};
  for (const id of memberIds) {
    const total = (subtotals[id] ?? 0) + Number(propAlloc[id] ?? 0n);
    if (total < 0) {
      const mName = members.find((m) => m.id === id)?.name ?? id;
      return { error: `Proportional discounts push ${mName}'s share negative (${formatMinor(total, currency)}).` };
    }
    breakdown[id] = total;
  }
  return {
    payload: {
      split_mode: 'itemized',
      amount_minor: grandTotal,
      items: compiledItems,
      tax_minor: taxMinor,
      tip_minor: tipMinor,
    },
    totalMinor: grandTotal,
    breakdown,
  };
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
}: SplitEditorProps) {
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
  const payerName =
    members.find((m) => m.id === paidByUserId)?.name ??
    members[0]?.name ??
    'payer';
  const compiled = compileSplitDraft(draft, members, amountMinor, currency, paidByUserId);

  const switchMode = (mode: SplitMode) => {
    if (disabled || (mode === 'itemized' && disableItemized)) {
      return;
    }
    const memberIds = members.map((m) => m.id);
    if (mode === 'exact' && amountMinor && amountMinor > 0) {
      const alloc = allocateByWeights(
        amountMinor,
        Object.fromEntries(memberIds.map((id) => [id, 1])),
      );
      const exacts: Record<string, string> = {};
      for (const id of memberIds) {
        exacts[id] = minorToInputValue(alloc[id] ?? 0, currency);
      }
      emitChange({ ...draft, mode, exacts });
      return;
    }
    emitChange({ ...draft, mode });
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
    if (disabled || members.length !== 2) {
      return;
    }
    emitChange({
      ...draft,
      mode: 'percent',
      percents: {
        [members[0].id]: String(p0),
        [members[1].id]: String(p1),
      },
    });
  };

  return (
    <fieldset
      disabled={disabled}
      style={{ border: 0, padding: 0, margin: 0, minInlineSize: 0 }}
    >
      <div className="split-editor">
        <div className="hint" style={{ fontWeight: 650 }}>
          Split mode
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
              {[
                [50, 50],
                [60, 40],
                [70, 30],
                [100, 0],
              ].map(([a, b]) => (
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
                    const allowTextInput = isProp || row.dollars.trim().startsWith('-');
                    return (
                      <input
                        type={allowTextInput ? 'text' : 'number'}
                        inputMode={allowTextInput ? 'text' : inputMode}
                        step={allowTextInput ? undefined : step}
                        min={allowTextInput ? undefined : '0'}
                        className="input input-compact mono tabular"
                        placeholder={isProp ? `± Total ${symbol}` : `Total ${symbol}`}
                        aria-label={`${itemLabel} line total (${currency})`}
                        aria-invalid="false"
                        value={row.dollars}
                        onChange={(e) => {
                          const nextVal = e.target.value;
                          const parsedNext = isProp
                            ? parseSignedDecimalToMinor(nextVal, currency)
                            : null;
                          const next = draft.items.map((r) =>
                            r.key === row.key
                              ? {
                                  ...r,
                                  dollars: nextVal,
                                  category:
                                    isProp && parsedNext !== null && parsedNext < 0
                                      ? ''
                                      : r.category,
                                }
                              : r,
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
                  <legend className="visually-hidden">
                    Allocation for {itemLabel}
                  </legend>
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
                    {categories && categories.length > 0 && (() => {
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
          <div className="flex-between">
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
          {categories && categories.length > 0 && (() => {
            const taxM = parseDecimalToMinor(draft.taxDollars || '0', currency) ?? 0;
            const tipM = parseDecimalToMinor(draft.tipDollars || '0', currency) ?? 0;
            const parsedSliceItems = draft.items
              .map((r) => {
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

      {!(hideItemizedBody && draft.mode === 'itemized') && (
        draft.mode === 'personal' ? (
          compiled.error && amountMinor !== null ? (
            <div className="alert alert-danger" role="alert">
              {compiled.error}
            </div>
          ) : (
            <div className="split-summary-box tabular">
              100% assigned to {payerName} · {formatMinor(0, currency)} balance impact
            </div>
          )
        ) : compiled.breakdown ? (
          <div className="split-summary-box tabular">
            {members
              .filter(
                (m) => (compiled.breakdown?.[m.id] ?? 0) > 0 || draft.mode !== 'equal',
              )
              .map((m) => `${m.name}: ${formatMinor(compiled.breakdown?.[m.id] ?? 0, currency)}`)
              .join(' · ')}
            {compiled.totalMinor !== undefined && draft.mode === 'itemized'
              ? ` (Total: ${formatMinor(compiled.totalMinor, currency)})`
              : ''}
          </div>
        ) : compiled.error && (amountMinor !== null || draft.mode === 'itemized') ? (
          <div className="alert alert-danger" role="alert">
            {compiled.error}
          </div>
        ) : null
      )}
      </div>
    </fieldset>
  );
}
