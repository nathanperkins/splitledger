import type {
  DefaultSplitConfigDTO,
  ExpenseItemDTO,
  GroupMemberDTO,
} from '../api/client.ts';
import {
  allocateByWeights,
  allocateSignedExactBigInt,
  currencyExponent,
  formatMinor,
  formatNum,
  minorToInputValue,
  parseDecimalToMinor,
  parseSignedDecimalToMinor,
} from './money.ts';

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

export interface GroupDefaultSplitSpec {
  mode: 'equal' | 'percent' | 'shares';
  config: DefaultSplitConfigDTO;
  label: string;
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

/** Returns true when the current draft matches the group's configured default split rule. */
export function isDraftMatchingGroupDefault(
  draft: SplitDraftState,
  members: GroupMemberDTO[],
  groupDefault: GroupDefaultSplitSpec,
): boolean {
  if (draft.mode !== groupDefault.mode) {
    return false;
  }
  const memberIds = members.map((m) => m.id);
  const memberSet = new Set(memberIds);

  if (groupDefault.mode === 'equal') {
    const rawExpected =
      groupDefault.config.participants && groupDefault.config.participants.length > 0
        ? groupDefault.config.participants.filter((id) => memberSet.has(id))
        : memberIds;
    const expected = rawExpected.length > 0 ? rawExpected : memberIds;
    const expectedSet = new Set(expected);
    const actualSet = new Set(draft.participants.filter((id) => memberSet.has(id)));
    if (actualSet.size !== expectedSet.size) {
      return false;
    }
    for (const id of expectedSet) {
      if (!actualSet.has(id)) {
        return false;
      }
    }
    return true;
  }

  if (groupDefault.mode === 'percent') {
    const hasMap = groupDefault.config.percents !== undefined;
    const equalPct = memberIds.length > 0 ? 100 / memberIds.length : 0;
    for (const id of memberIds) {
      const expected = hasMap ? (groupDefault.config.percents?.[id] ?? 0) : equalPct;
      const raw = (draft.percents[id] ?? '').trim();
      const actual = raw === '' ? NaN : Number(raw);
      if (!Number.isFinite(actual) || Math.abs(actual - expected) > 0.01) {
        return false;
      }
    }
    return true;
  }

  // shares
  const hasMap = groupDefault.config.shares !== undefined;
  for (const id of memberIds) {
    const expected = hasMap ? (groupDefault.config.shares?.[id] ?? 0) : 1;
    const raw = (draft.shares[id] ?? '').trim();
    const actual = raw === '' ? NaN : Number(raw);
    if (!Number.isFinite(actual) || Math.abs(actual - expected) > 1e-6) {
      return false;
    }
  }
  return true;
}

/** Resets split mode and rule weights to the group default while preserving draft line items. */
export function applyGroupDefaultToDraft(
  draft: SplitDraftState,
  members: GroupMemberDTO[],
  groupDefault: GroupDefaultSplitSpec,
  options: { amountMinor?: number | null; currency?: string } = {},
): SplitDraftState {
  const next = createInitialSplitDraft(members, groupDefault.mode, {
    participants: groupDefault.config.participants,
    percents: groupDefault.config.percents,
    shares: groupDefault.config.shares,
    amountMinor: options.amountMinor ?? undefined,
    currency: options.currency,
  });
  return {
    ...next,
    items: draft.items,
    taxDollars: draft.taxDollars,
    tipDollars: draft.tipDollars,
  };
}

/**
 * Updates a line item's amount string and auto-switches it to proportional mode
 * (clearing assignees and explicit category) when the user enters a negative value.
 */
export function applyItemAmountInputChange<
  T extends Pick<SplitDraftItem, 'dollars' | 'assignedUserIds' | 'category' | 'allocationMode'>,
>(row: T, nextVal: string, currency: string): T {
  const trimmed = nextVal.trim();
  const parsed = parseSignedDecimalToMinor(nextVal, currency);
  const isNegativeIntent = trimmed.startsWith('-') || (parsed !== null && parsed < 0);
  if (isNegativeIntent && row.allocationMode !== 'proportional') {
    return {
      ...row,
      dollars: nextVal,
      allocationMode: 'proportional',
      assignedUserIds: [],
      category: '',
    };
  }
  if (row.allocationMode === 'proportional' && parsed !== null && parsed < 0) {
    return {
      ...row,
      dollars: nextVal,
      category: '',
    };
  }
  return {
    ...row,
    dollars: nextVal,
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
