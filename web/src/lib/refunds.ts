/**
 * Client-side refund split preview helpers mirroring internal/ledger/refunds.go
 * with exact BigInt integer-cent arithmetic and largest-remainder cent conservation.
 */

import type { ExpenseDetailDTO, RefundableItemDTO } from '../api/client';
import { formatMinor } from './money.ts';

export interface SelectedRefundItem {
  expenseItemId: string;
  quantity: number;
}

export interface RefundPreviewResult {
  amountMinor: number;
  defaultAmountMinor: number;
  rawDefaultAmountMinor?: number;
  cappedByRemaining?: boolean;
  remainingRefundableMinor?: number;
  creditedByUser: Record<string, number>;
  itemAmounts: Record<string, number>;
  error?: string;
}

export function computeRemainingRefundableMinor(expense: ExpenseDetailDTO): number {
  const refunded = expense.refunds.reduce(
    (sum, r) => (r.deleted_at ? sum : sum + r.amount_minor),
    0,
  );
  return Math.max(0, expense.amount_minor - refunded);
}

function roundHalfUpRatio(a: number, b: number, d: number): number {
  if (d <= 0) {
    return 0;
  }
  const num = BigInt(a) * BigInt(b);
  const den = BigInt(d);
  return Number((num * 2n + den) / (den * 2n));
}

/**
 * Exact BigInt quotient/remainder cent allocator matching internal/ledger/money.go
 * AllocateExactWeights with zero IEEE-754 float64 ULP drift.
 * Remainder cents go to largest exact remainder descending, tie-breaking by ID ascending.
 */
export function allocateExactBigInt(
  totalMinor: number,
  weights: Record<string, number>,
): Record<string, number> {
  const out: Record<string, number> = {};
  for (const [id] of Object.entries(weights)) {
    out[id] = 0;
  }
  const entries = Object.entries(weights)
    .filter(([, w]) => Number.isSafeInteger(w) && w > 0)
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));

  if (entries.length === 0 || !Number.isSafeInteger(totalMinor) || totalMinor <= 0) {
    return out;
  }

  const totalBig = BigInt(totalMinor);
  const sumBig = entries.reduce((acc, [, w]) => acc + BigInt(w), 0n);
  if (sumBig <= 0n) {
    return out;
  }

  let allocated = 0n;
  const remainders: Array<{ id: string; rem: bigint }> = [];
  for (const [id, w] of entries) {
    const num = totalBig * BigInt(w);
    const q = num / sumBig;
    const r = num % sumBig;
    out[id] = Number(q);
    allocated += q;
    remainders.push({ id, rem: r });
  }

  let left = Number(totalBig - allocated);
  remainders.sort((a, b) => {
    if (b.rem !== a.rem) {
      return b.rem > a.rem ? 1 : -1;
    }
    return a.id < b.id ? -1 : a.id > b.id ? 1 : 0;
  });

  for (let i = 0; i < remainders.length && left > 0; i += 1) {
    const rem = remainders[i];
    if (!rem) {
      break;
    }
    out[rem.id] = (out[rem.id] ?? 0) + 1;
    left -= 1;
  }
  return out;
}

function splitParentSubtotalAndPropNet(expense: ExpenseDetailDTO): {
  parentSubtotal: number;
  propNet: number;
} {
  let parentSubtotal = 0;
  let propItems = 0;
  for (const it of expense.items) {
    if (it.allocation_mode === 'proportional') {
      propItems += it.amount_minor;
    } else {
      parentSubtotal += it.amount_minor;
    }
  }
  return {
    parentSubtotal,
    propNet: expense.tax_minor + expense.tip_minor + propItems,
  };
}

export function computeSingleItemDefaultMinor(
  expense: ExpenseDetailDTO,
  item: RefundableItemDTO,
  returnQty: number,
): number {
  const { parentSubtotal, propNet } = splitParentSubtotalAndPropNet(expense);
  const retSub = roundHalfUpRatio(item.amount_minor, returnQty, item.quantity);
  let extra = 0;
  if (parentSubtotal > 0 && propNet !== 0 && retSub > 0) {
    extra =
      propNet > 0
        ? roundHalfUpRatio(propNet, retSub, parentSubtotal)
        : -roundHalfUpRatio(-propNet, retSub, parentSubtotal);
  }
  return retSub + extra;
}

export function computeItemsRefundPreview(
  expense: ExpenseDetailDTO,
  selected: SelectedRefundItem[],
  overrideAmountMinor: number | null,
): RefundPreviewResult {
  if (selected.length === 0) {
    return {
      amountMinor: 0,
      defaultAmountMinor: 0,
      creditedByUser: {},
      itemAmounts: {},
      error: 'Select at least one line item to refund.',
    };
  }

  const byId = new Map(expense.refundable_items.map((it) => [it.expense_item_id, it]));
  const { parentSubtotal, propNet } = splitParentSubtotalAndPropNet(expense);
  const returnedSubs: Record<string, number> = {};
  let selectedSubTotal = 0;

  for (const sel of selected) {
    const item = byId.get(sel.expenseItemId);
    if (!item) {
      continue;
    }
    if (sel.quantity < 1 || sel.quantity > item.remaining_quantity) {
      return {
        amountMinor: 0,
        defaultAmountMinor: 0,
        creditedByUser: {},
        itemAmounts: {},
        error: `Cannot refund quantity ${sel.quantity} of "${item.name}": only ${item.remaining_quantity} remains refundable.`,
      };
    }
    const retSub = roundHalfUpRatio(item.amount_minor, sel.quantity, item.quantity);
    returnedSubs[item.expense_item_id] = retSub;
    selectedSubTotal += retSub;
  }

  const remainingRefundableMinor = computeRemainingRefundableMinor(expense);
  let extraTotal = 0;
  if (parentSubtotal > 0 && propNet !== 0 && selectedSubTotal > 0) {
    extraTotal =
      propNet > 0
        ? roundHalfUpRatio(propNet, selectedSubTotal, parentSubtotal)
        : -roundHalfUpRatio(-propNet, selectedSubTotal, parentSubtotal);
  }
  const rawDefaultTotal = selectedSubTotal + extraTotal;
  const cappedByRemaining = rawDefaultTotal > remainingRefundableMinor;
  const defaultTotal = cappedByRemaining ? remainingRefundableMinor : rawDefaultTotal;

  const cur = expense.currency || 'USD';
  const zeroStr = formatMinor(0, cur);
  const targetAmount = overrideAmountMinor !== null ? overrideAmountMinor : defaultTotal;
  if (overrideAmountMinor !== null) {
    if (targetAmount <= 0) {
      return {
        amountMinor: 0,
        defaultAmountMinor: defaultTotal,
        rawDefaultAmountMinor: rawDefaultTotal,
        cappedByRemaining,
        remainingRefundableMinor,
        creditedByUser: {},
        itemAmounts: {},
        error: `Refund amount must be greater than ${zeroStr}.`,
      };
    }
    if (targetAmount > remainingRefundableMinor) {
      return {
        amountMinor: 0,
        defaultAmountMinor: defaultTotal,
        rawDefaultAmountMinor: rawDefaultTotal,
        cappedByRemaining,
        remainingRefundableMinor,
        creditedByUser: {},
        itemAmounts: {},
        error: `Refund amount (${formatMinor(targetAmount, cur)}) exceeds remaining refundable balance (${formatMinor(remainingRefundableMinor, cur)}).`,
      };
    }
  } else {
    if (rawDefaultTotal > 0 && remainingRefundableMinor <= 0) {
      return {
        amountMinor: 0,
        defaultAmountMinor: 0,
        rawDefaultAmountMinor: rawDefaultTotal,
        cappedByRemaining: true,
        remainingRefundableMinor: 0,
        creditedByUser: {},
        itemAmounts: {},
        error: `Refund amount (${formatMinor(rawDefaultTotal, cur)}) exceeds remaining refundable balance (${zeroStr}).`,
      };
    }
    if (rawDefaultTotal <= 0) {
      return {
        amountMinor: 0,
        defaultAmountMinor: defaultTotal,
        rawDefaultAmountMinor: rawDefaultTotal,
        cappedByRemaining,
        remainingRefundableMinor,
        creditedByUser: {},
        itemAmounts: {},
        error:
          'Computed refund is non-positive due to proportional discounts; enter an explicit refund amount.',
      };
    }
    if (targetAmount <= 0) {
      return {
        amountMinor: 0,
        defaultAmountMinor: defaultTotal,
        rawDefaultAmountMinor: rawDefaultTotal,
        cappedByRemaining,
        remainingRefundableMinor,
        creditedByUser: {},
        itemAmounts: {},
        error: `Refund amount must be greater than ${zeroStr}.`,
      };
    }
  }

  const lineWeights: Record<string, number> =
    selectedSubTotal > 0
      ? returnedSubs
      : Object.fromEntries(selected.map((s) => [s.expenseItemId, 1]));

  const lineAlloc = allocateExactBigInt(targetAmount, lineWeights);
  const credited: Record<string, number> = {};
  const parentWeights: Record<string, number> = {};
  for (const sp of expense.splits) {
    parentWeights[sp.user_id] = sp.owed_minor;
  }

  if (expense.split_mode !== 'itemized') {
    const allocated = allocateExactBigInt(targetAmount, parentWeights);
    for (const [uid, c] of Object.entries(allocated)) {
      credited[uid] = (credited[uid] ?? 0) + c;
    }
  } else {
    for (const sel of selected) {
      const item = byId.get(sel.expenseItemId);
      if (!item) {
        continue;
      }
      const lineMinor = lineAlloc[item.expense_item_id] ?? 0;
      const weights: Record<string, number> =
        item.assigned_user_ids.length > 0
          ? Object.fromEntries(item.assigned_user_ids.map((uid) => [uid, 1]))
          : parentWeights;
      const itemCredits = allocateExactBigInt(lineMinor, weights);
      for (const [uid, c] of Object.entries(itemCredits)) {
        credited[uid] = (credited[uid] ?? 0) + c;
      }
    }
  }

  return {
    amountMinor: targetAmount,
    defaultAmountMinor: defaultTotal,
    rawDefaultAmountMinor: rawDefaultTotal,
    cappedByRemaining,
    remainingRefundableMinor,
    creditedByUser: credited,
    itemAmounts: lineAlloc,
  };
}

export function computeProportionalRefundPreview(
  expense: ExpenseDetailDTO,
  amountMinor: number | null,
): RefundPreviewResult {
  const cur = expense.currency || 'USD';
  const remainingRefundableMinor = computeRemainingRefundableMinor(expense);
  if (amountMinor === null || amountMinor <= 0) {
    return {
      amountMinor: 0,
      defaultAmountMinor: 0,
      remainingRefundableMinor,
      creditedByUser: {},
      itemAmounts: {},
      error: `Enter a refund amount greater than ${formatMinor(0, cur)}.`,
    };
  }
  if (amountMinor > remainingRefundableMinor) {
    return {
      amountMinor: 0,
      defaultAmountMinor: 0,
      remainingRefundableMinor,
      creditedByUser: {},
      itemAmounts: {},
      error: `Refund amount (${formatMinor(amountMinor, cur)}) exceeds remaining refundable balance (${formatMinor(remainingRefundableMinor, cur)}).`,
    };
  }
  const weights: Record<string, number> = {};
  for (const sp of expense.splits) {
    weights[sp.user_id] = sp.owed_minor;
  }
  return {
    amountMinor,
    defaultAmountMinor: amountMinor,
    remainingRefundableMinor,
    creditedByUser: allocateExactBigInt(amountMinor, weights),
    itemAmounts: {},
  };
}

export function computeFullRefundPreview(expense: ExpenseDetailDTO): RefundPreviewResult {
  const remainingRefundableMinor = computeRemainingRefundableMinor(expense);
  if (expense.amount_minor > remainingRefundableMinor) {
    return {
      amountMinor: 0,
      defaultAmountMinor: expense.amount_minor,
      remainingRefundableMinor,
      creditedByUser: {},
      itemAmounts: {},
      error: 'Cannot create a full refund while active refunds already exist.',
    };
  }
  const credited: Record<string, number> = {};
  for (const sp of expense.splits) {
    credited[sp.user_id] = sp.owed_minor;
  }
  return {
    amountMinor: expense.amount_minor,
    defaultAmountMinor: expense.amount_minor,
    remainingRefundableMinor,
    creditedByUser: credited,
    itemAmounts: {},
  };
}

export function refundNetDeltaForUser(
  creditedByUser: Record<string, number>,
  receivedByUserId: string,
  amountMinor: number,
  userId: string,
  status: 'pending' | 'confirmed',
): number {
  if (status === 'pending') {
    return 0;
  }
  const received = receivedByUserId === userId ? amountMinor : 0;
  return (creditedByUser[userId] ?? 0) - received;
}
