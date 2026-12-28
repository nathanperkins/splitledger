import type {
  DefaultSplitConfigDTO,
  ExpenseDetailDTO,
  ExpenseItemDTO,
  GroupMemberDTO,
} from '../api/client.ts';
import {
  allocateByWeights,
  allocateSignedExactBigInt,
  currencyExponent,
  formatMinor,
  formatNum,
  isSupportedCurrency,
  minorToInputValue,
  normalizeCurrency,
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
  includeItems?: boolean;
}

export interface GroupDefaultSplitSpec {
  mode: 'equal' | 'percent' | 'shares';
  config: DefaultSplitConfigDTO;
  label: string;
}

function hasMeaningfulDraftItems(items: SplitDraftItem[]): boolean {
  return items.some((r) => r.name.trim() !== '' || r.dollars.trim() !== '');
}

/** Stable serialization of a split draft (ignores ephemeral item keys and map ordering). */
export function serializeSplitDraft(draft: SplitDraftState): string {
  const sortRecord = (rec: Record<string, string>) =>
    Object.keys(rec)
      .sort()
      .map((k) => [k, (rec[k] ?? '').trim()]);
  const trackItems = draft.mode === 'itemized' || Boolean(draft.includeItems);
  return JSON.stringify({
    mode: draft.mode,
    participants: [...draft.participants].sort(),
    percents: sortRecord(draft.percents),
    exacts: sortRecord(draft.exacts),
    shares: sortRecord(draft.shares),
    includeItems: Boolean(draft.includeItems),
    items: trackItems
      ? draft.items.map((it) => ({
          name: it.name,
          dollars: it.dollars,
          quantity: it.quantity,
          assignedUserIds: draft.mode === 'itemized' ? [...it.assignedUserIds].sort() : [],
          category: (it.category ?? '').trim(),
          allocationMode: it.allocationMode ?? 'assigned',
        }))
      : [],
    taxDollars: trackItems ? draft.taxDollars.trim() : '',
    tipDollars: trackItems ? draft.tipDollars.trim() : '',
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

  const hasInitialItems = Boolean(options.items && options.items.length > 0);
  const items: SplitDraftItem[] = hasInitialItems
    ? options.items!.map((it, idx) => ({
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
    includeItems: hasInitialItems,
  };
}

/** Transitions a split draft to another mode while preserving meaningful line items cleanly. */
export function switchSplitDraftMode(
  draft: SplitDraftState,
  nextMode: SplitMode,
  members: GroupMemberDTO[],
  options: { amountMinor?: number | null; currency?: string } = {},
): SplitDraftState {
  const memberIds = members.map((m) => m.id);
  const cur = options.currency ?? 'USD';
  const zeroInput = minorToInputValue(0, cur);

  let nextExacts = draft.exacts;
  if (nextMode === 'exact' && options.amountMinor && options.amountMinor > 0) {
    const alloc = allocateByWeights(
      options.amountMinor,
      Object.fromEntries(memberIds.map((id) => [id, 1])),
    );
    const exacts: Record<string, string> = {};
    for (const id of memberIds) {
      exacts[id] = minorToInputValue(alloc[id] ?? 0, cur);
    }
    nextExacts = exacts;
  }

  let nextItems = draft.items;
  let nextIncludeItems = Boolean(draft.includeItems);
  let nextTaxDollars = draft.taxDollars;
  let nextTipDollars = draft.tipDollars;

  if (draft.mode === 'itemized' && nextMode !== 'itemized') {
    const hasItems = hasMeaningfulDraftItems(draft.items);
    if (hasItems) {
      nextIncludeItems = true;
    } else {
      // Clear blank placeholder rows and orphan tax/tip so leaving itemized stays clean.
      nextIncludeItems = false;
      nextItems = [];
      nextTaxDollars = zeroInput;
      nextTipDollars = zeroInput;
    }
  } else if (draft.mode !== 'itemized' && nextMode === 'itemized') {
    if (draft.items.length === 0) {
      nextItems = [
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
    } else {
      nextItems = draft.items.map((r) =>
        r.allocationMode === 'proportional' || r.assignedUserIds.length > 0
          ? r
          : { ...r, assignedUserIds: memberIds.slice() },
      );
    }
    nextIncludeItems = hasMeaningfulDraftItems(nextItems);
  }

  return {
    ...draft,
    mode: nextMode,
    exacts: nextExacts,
    items: nextItems,
    taxDollars: nextTaxDollars,
    tipDollars: nextTipDollars,
    includeItems: nextIncludeItems,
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

/** Resets split mode and rule weights to the group default while preserving meaningful line items. */
export function applyGroupDefaultToDraft(
  draft: SplitDraftState,
  members: GroupMemberDTO[],
  groupDefault: GroupDefaultSplitSpec,
  options: { amountMinor?: number | null; currency?: string } = {},
): SplitDraftState {
  const cur = options.currency ?? 'USD';
  const zeroInput = minorToInputValue(0, cur);
  const next = createInitialSplitDraft(members, groupDefault.mode, {
    participants: groupDefault.config.participants,
    percents: groupDefault.config.percents,
    shares: groupDefault.config.shares,
    amountMinor: options.amountMinor ?? undefined,
    currency: cur,
  });
  const preserveItems =
    draft.mode === 'itemized'
      ? hasMeaningfulDraftItems(draft.items)
      : Boolean(draft.includeItems);
  return {
    ...next,
    includeItems: preserveItems,
    items: preserveItems ? draft.items : [],
    taxDollars: preserveItems ? draft.taxDollars : zeroInput,
    tipDollars: preserveItems ? draft.tipDollars : zeroInput,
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
  if (row.allocationMode === 'proportional' && isNegativeIntent) {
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

/**
 * Validates and compiles stored line items (plus tax/tip) for non-itemized split modes.
 * Always emits assigned_user_ids: [] so personal and rule-split expenses stay valid on the API.
 */
export function compileStoredItems(
  draft: SplitDraftState,
  currency = 'USD',
): {
  items?: ExpenseItemDTO[];
  taxMinor?: number;
  tipMinor?: number;
  itemsTotalMinor?: number;
  error?: string;
} {
  if (draft.items.length === 0) {
    return { error: 'Add at least one line item or clear line items.' };
  }
  const compiledItems: ExpenseItemDTO[] = [];
  let assignedSum = 0;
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
    } else {
      assignedSum += lineMinor;
      compiledItems.push({
        ...(row.id ? { id: row.id } : {}),
        name,
        amount_minor: lineMinor,
        quantity: qty,
        assigned_user_ids: [],
        ...(itemCat ? { category: itemCat } : {}),
        allocation_mode: 'assigned',
      });
    }
  }
  if (hasProportional && assignedSum <= 0) {
    return { error: 'Proportional items require regular line items with a positive subtotal.' };
  }
  const taxMinor = parseDecimalToMinor(draft.taxDollars || '0', currency);
  const tipMinor = parseDecimalToMinor(draft.tipDollars || '0', currency);
  if (taxMinor === null || tipMinor === null) {
    return { error: 'Tax and tip must be valid non-negative amounts.' };
  }
  const itemsTotalMinor = assignedSum + propItemsSum + taxMinor + tipMinor;
  return {
    items: compiledItems,
    taxMinor,
    tipMinor,
    itemsTotalMinor,
  };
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
  options: { hadInitialItems?: boolean } = {},
): {
  payload?: CompiledSplitPayload;
  totalMinor?: number;
  breakdown?: Record<string, number>;
  itemsTotalMinor?: number;
  itemsMismatch?: boolean;
  error?: string;
} {
  const memberIds = members.map((m) => m.id);
  const zeroStr = formatMinor(0, currency);

  const attachNonItemizedItems = (base: {
    payload: CompiledSplitPayload;
    totalMinor: number;
    breakdown: Record<string, number>;
  }) => {
    if (draft.includeItems) {
      const stored = compileStoredItems(draft, currency);
      if (stored.error || !stored.items) {
        return {
          totalMinor: base.totalMinor,
          breakdown: base.breakdown,
          error: stored.error ?? 'Invalid line items.',
        };
      }
      if (stored.itemsTotalMinor !== base.totalMinor) {
        return {
          totalMinor: base.totalMinor,
          breakdown: base.breakdown,
          itemsTotalMinor: stored.itemsTotalMinor,
          itemsMismatch: true,
          error: `Line items + tax + tip (${formatMinor(stored.itemsTotalMinor ?? 0, currency)}) must equal expense total (${formatMinor(base.totalMinor, currency)}).`,
        };
      }
      return {
        payload: {
          ...base.payload,
          items: stored.items,
          tax_minor: stored.taxMinor ?? 0,
          tip_minor: stored.tipMinor ?? 0,
        },
        totalMinor: base.totalMinor,
        breakdown: base.breakdown,
        itemsTotalMinor: stored.itemsTotalMinor,
      };
    }
    if (options.hadInitialItems) {
      return {
        payload: {
          ...base.payload,
          items: [],
          tax_minor: 0,
          tip_minor: 0,
        },
        totalMinor: base.totalMinor,
        breakdown: base.breakdown,
      };
    }
    return base;
  };

  if (draft.mode === 'personal') {
    if (amountMinor === null || amountMinor <= 0) {
      return { error: `Enter an amount greater than ${zeroStr}.` };
    }
    const payerId =
      paidByUserId && memberIds.includes(paidByUserId) ? paidByUserId : memberIds[0];
    return attachNonItemizedItems({
      payload: {
        split_mode: 'personal',
        amount_minor: amountMinor,
      },
      totalMinor: amountMinor,
      breakdown: payerId ? { [payerId]: amountMinor } : {},
    });
  }

  if (draft.mode === 'equal') {
    if (draft.participants.length === 0) {
      return { error: 'Select at least one participant.' };
    }
    if (amountMinor === null || amountMinor <= 0) {
      return { error: `Enter an amount greater than ${zeroStr}.` };
    }
    const weights = Object.fromEntries(draft.participants.map((id) => [id, 1]));
    return attachNonItemizedItems({
      payload: {
        split_mode: 'equal',
        amount_minor: amountMinor,
        participants: draft.participants,
      },
      totalMinor: amountMinor,
      breakdown: allocateByWeights(amountMinor, weights),
    });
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
    return attachNonItemizedItems({
      payload: { split_mode: 'percent', amount_minor: amountMinor, percents },
      totalMinor: amountMinor,
      breakdown: allocateByWeights(amountMinor, percents),
    });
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
    return attachNonItemizedItems({
      payload: {
        split_mode: 'exact',
        amount_minor: amountMinor,
        exact_minor: exactMinor,
      },
      totalMinor: amountMinor,
      breakdown: exactMinor,
    });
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
    return attachNonItemizedItems({
      payload: { split_mode: 'shares', amount_minor: amountMinor, shares },
      totalMinor: amountMinor,
      breakdown: allocateByWeights(amountMinor, shares),
    });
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

/**
 * Rebuilds a SplitDraftState from a persisted ExpenseDetailDTO.
 * Pass `stripItemIds: true` when duplicating so server item IDs are never reused.
 */
export function buildSavedSplitDraft(
  expense: Pick<
    ExpenseDetailDTO,
    'split_mode' | 'splits' | 'items' | 'tax_minor' | 'tip_minor' | 'amount_minor'
  >,
  members: GroupMemberDTO[],
  primaryCur: string,
  options: { stripItemIds?: boolean; skipItems?: boolean } = {},
): SplitDraftState {
  const rawMode = expense.split_mode as SplitMode;
  const mode: SplitMode = options.skipItems && rawMode === 'itemized' ? 'equal' : rawMode;
  const percents: Record<string, number> = {};
  const shares: Record<string, number> = {};
  const exacts: Record<string, number> = {};
  const participants: string[] = [];
  for (const sp of expense.splits) {
    participants.push(sp.user_id);
    if (mode === 'percent') {
      percents[sp.user_id] = sp.share_value;
    } else if (mode === 'shares') {
      shares[sp.user_id] = sp.share_value;
    } else if (mode === 'exact') {
      exacts[sp.user_id] = sp.owed_minor;
    }
  }
  const items = options.skipItems ? undefined : expense.items;
  const draft = createInitialSplitDraft(members, mode, {
    participants: mode === 'equal' && participants.length > 0 ? participants : undefined,
    percents: mode === 'percent' ? percents : undefined,
    shares: mode === 'shares' ? shares : undefined,
    exacts: mode === 'exact' ? exacts : undefined,
    items,
    taxMinor: options.skipItems ? 0 : expense.tax_minor,
    tipMinor: options.skipItems ? 0 : expense.tip_minor,
    amountMinor: expense.amount_minor,
    currency: primaryCur,
  });
  if (options.stripItemIds && draft.items.length > 0) {
    const memberIdSet = new Set(members.map((m) => m.id));
    const nonce = Date.now();
    return {
      ...draft,
      items: draft.items.map((it, idx) => ({
        ...it,
        id: undefined,
        key: `dup-item-${nonce}-${idx}`,
        assignedUserIds: it.assignedUserIds.filter((id) => memberIdSet.has(id)),
      })),
    };
  }
  return draft;
}

export interface DuplicateExpensePrefill {
  payee: string;
  description: string;
  expenseDate: string;
  currency: string;
  isForeign: boolean;
  amountDollars: string;
  paidBy: string;
  category: string;
  icon: string;
  tagsText: string;
  metadata: Record<string, string>;
  splitDraft: SplitDraftState;
  overrideSplit: boolean;
  openMoreOptions: boolean;
}

/**
 * Builds an AddExpenseDialog prefill from an existing expense.
 * Keeps original payer, resets date to today, preserves foreign currency/amount without
 * copying historical FX rates, strips server line-item IDs, and excludes comments/refunds/
 * receipts/recurring links (handled by the dialog defaults).
 */
export function buildDuplicateExpenseDraft(
  expense: Pick<
    ExpenseDetailDTO,
    | 'payee'
    | 'description'
    | 'paid_by_user_id'
    | 'category'
    | 'icon'
    | 'tags'
    | 'metadata'
    | 'amount_minor'
    | 'original_currency'
    | 'original_amount_minor'
    | 'split_mode'
    | 'splits'
    | 'items'
    | 'tax_minor'
    | 'tip_minor'
  >,
  group: {
    currency: string;
    members: GroupMemberDTO[];
    categories: string[];
    defaultSplitMode: 'equal' | 'percent' | 'shares';
    defaultSplitConfig: DefaultSplitConfigDTO;
    defaultSplitLabel: string;
  },
  fallbackUserId: string,
  todayDate: string,
): DuplicateExpensePrefill {
  const groupCurrency = normalizeCurrency(group.currency);
  const origCurRaw = expense.original_currency?.trim() ?? '';
  const isForeign =
    isSupportedCurrency(origCurRaw) &&
    origCurRaw.toUpperCase() !== groupCurrency &&
    expense.original_amount_minor != null &&
    expense.original_amount_minor > 0;
  const currency = isForeign ? normalizeCurrency(origCurRaw) : groupCurrency;
  const amountDollars = isForeign
    ? minorToInputValue(expense.original_amount_minor!, currency)
    : minorToInputValue(expense.amount_minor, groupCurrency);

  const memberIds = new Set(group.members.map((m) => m.id));
  const paidBy = memberIds.has(expense.paid_by_user_id)
    ? expense.paid_by_user_id
    : fallbackUserId;

  const trimmedCat = (expense.category ?? '').trim();
  const matchedCategory = trimmedCat
    ? (group.categories.find((c) => c.toLowerCase() === trimmedCat.toLowerCase()) ?? '')
    : '';

  const splitDraft = buildSavedSplitDraft(expense, group.members, groupCurrency, {
    stripItemIds: true,
    skipItems: isForeign,
  });

  // Drop archived or redundant parent-matching item categories so POST /expenses stays valid.
  const catLookup = new Map(group.categories.map((c) => [c.toLowerCase(), c]));
  const cleanedItems = splitDraft.items.map((it) => {
    const ic = (it.category ?? '').trim();
    if (!ic) {
      return it;
    }
    const resolved = catLookup.get(ic.toLowerCase());
    if (!resolved) {
      return { ...it, category: '' };
    }
    if (
      it.allocationMode !== 'proportional' &&
      matchedCategory &&
      resolved.toLowerCase() === matchedCategory.toLowerCase()
    ) {
      return { ...it, category: '' };
    }
    return { ...it, category: resolved };
  });
  const finalSplitDraft: SplitDraftState = { ...splitDraft, items: cleanedItems };

  const groupDefault: GroupDefaultSplitSpec = {
    mode: group.defaultSplitMode,
    config: group.defaultSplitConfig,
    label: group.defaultSplitLabel,
  };
  const overrideSplit =
    finalSplitDraft.mode === 'itemized' ||
    finalSplitDraft.mode === 'exact' ||
    finalSplitDraft.mode === 'personal' ||
    !isDraftMatchingGroupDefault(finalSplitDraft, group.members, groupDefault);

  const hasItems =
    !isForeign && (finalSplitDraft.mode === 'itemized' || Boolean(finalSplitDraft.includeItems));

  return {
    payee: expense.payee ?? '',
    description: expense.description ?? '',
    expenseDate: todayDate,
    currency,
    isForeign,
    amountDollars,
    paidBy,
    category: matchedCategory,
    icon: expense.icon ?? '',
    tagsText: (expense.tags ?? []).join(', '),
    metadata: { ...(expense.metadata ?? {}) },
    splitDraft: finalSplitDraft,
    overrideSplit,
    openMoreOptions: hasItems || (isForeign && finalSplitDraft.mode === 'exact'),
  };
}

