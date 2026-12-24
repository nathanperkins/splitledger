/**
 * Client-side refund split preview helpers mirroring internal/ledger/refunds.go
 * with exact BigInt integer-cent arithmetic and largest-remainder cent conservation.
 */

import type { ExpenseDetailDTO, RefundableItemDTO } from '../api/client';
import { formatCents } from './money';

export interface SelectedRefundItem {
  expenseItemId: string;
  quantity: number;
}

export interface RefundPreviewResult {
  amountCents: number;
  defaultAmountCents: number;
  rawDefaultAmountCents?: number;
  cappedByRemaining?: boolean;
  remainingRefundableCents?: number;
  creditedByUser: Record<string, number>;
  itemAmounts: Record<string, number>;
  error?: string;
}

export function computeRemainingRefundableCents(expense: ExpenseDetailDTO): number {
  const refunded = expense.refunds.reduce(
    (sum, r) => (r.deleted_at ? sum : sum + r.amount_cents),
    0,
  );
  return Math.max(0, expense.amount_cents - refunded);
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
  totalCents: number,
  weights: Record<string, number>,
): Record<string, number> {
  const out: Record<string, number> = {};
  for (const [id] of Object.entries(weights)) {
    out[id] = 0;
  }
  const entries = Object.entries(weights)
    .filter(([, w]) => Number.isSafeInteger(w) && w > 0)
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));

  if (entries.length === 0 || !Number.isSafeInteger(totalCents) || totalCents <= 0) {
    return out;
  }

  const totalBig = BigInt(totalCents);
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
    out[remainders[i].id] += 1;
    left -= 1;
  }
  return out;
}

export function computeSingleItemDefaultCents(
  expense: ExpenseDetailDTO,
  item: RefundableItemDTO,
  returnQty: number,
): number {
  const parentSubtotal = expense.items.reduce((sum, it) => sum + it.amount_cents, 0);
  const retSub = roundHalfUpRatio(item.amount_cents, returnQty, item.quantity);
  const taxTip = expense.tax_cents + expense.tip_cents;
  const extra =
    parentSubtotal > 0 && taxTip > 0 && retSub > 0
      ? roundHalfUpRatio(taxTip, retSub, parentSubtotal)
      : 0;
  return retSub + extra;
}

export function computeItemsRefundPreview(
  expense: ExpenseDetailDTO,
  selected: SelectedRefundItem[],
  overrideAmountCents: number | null,
): RefundPreviewResult {
  if (selected.length === 0) {
    return {
      amountCents: 0,
      defaultAmountCents: 0,
      creditedByUser: {},
      itemAmounts: {},
      error: 'Select at least one line item to refund.',
    };
  }

  const byId = new Map(expense.refundable_items.map((it) => [it.expense_item_id, it]));
  const parentSubtotal = expense.items.reduce((sum, it) => sum + it.amount_cents, 0);
  const returnedSubs: Record<string, number> = {};
  let selectedSubTotal = 0;

  for (const sel of selected) {
    const item = byId.get(sel.expenseItemId);
    if (!item) {
      continue;
    }
    if (sel.quantity < 1 || sel.quantity > item.remaining_quantity) {
      return {
        amountCents: 0,
        defaultAmountCents: 0,
        creditedByUser: {},
        itemAmounts: {},
        error: `Cannot refund quantity ${sel.quantity} of "${item.name}": only ${item.remaining_quantity} remains refundable.`,
      };
    }
    const retSub = roundHalfUpRatio(item.amount_cents, sel.quantity, item.quantity);
    returnedSubs[item.expense_item_id] = retSub;
    selectedSubTotal += retSub;
  }

  const remainingRefundableCents = computeRemainingRefundableCents(expense);
  const taxTip = expense.tax_cents + expense.tip_cents;
  const extraTotal =
    parentSubtotal > 0 && taxTip > 0 && selectedSubTotal > 0
      ? roundHalfUpRatio(taxTip, selectedSubTotal, parentSubtotal)
      : 0;
  const rawDefaultTotal = selectedSubTotal + extraTotal;
  const cappedByRemaining = rawDefaultTotal > remainingRefundableCents;
  const defaultTotal = cappedByRemaining ? remainingRefundableCents : rawDefaultTotal;

  const targetAmount =
    overrideAmountCents !== null ? overrideAmountCents : defaultTotal;
  if (overrideAmountCents !== null) {
    if (targetAmount <= 0) {
      return {
        amountCents: 0,
        defaultAmountCents: defaultTotal,
        rawDefaultAmountCents: rawDefaultTotal,
        cappedByRemaining,
        remainingRefundableCents,
        creditedByUser: {},
        itemAmounts: {},
        error: 'Refund amount must be greater than $0.00.',
      };
    }
    if (targetAmount > remainingRefundableCents) {
      return {
        amountCents: 0,
        defaultAmountCents: defaultTotal,
        rawDefaultAmountCents: rawDefaultTotal,
        cappedByRemaining,
        remainingRefundableCents,
        creditedByUser: {},
        itemAmounts: {},
        error: `Refund amount (${formatCents(targetAmount)}) exceeds remaining refundable balance (${formatCents(remainingRefundableCents)}).`,
      };
    }
  } else {
    if (rawDefaultTotal > 0 && remainingRefundableCents <= 0) {
      return {
        amountCents: 0,
        defaultAmountCents: 0,
        rawDefaultAmountCents: rawDefaultTotal,
        cappedByRemaining: true,
        remainingRefundableCents: 0,
        creditedByUser: {},
        itemAmounts: {},
        error: `Refund amount (${formatCents(rawDefaultTotal)}) exceeds remaining refundable balance ($0.00).`,
      };
    }
    if (targetAmount <= 0) {
      return {
        amountCents: 0,
        defaultAmountCents: defaultTotal,
        rawDefaultAmountCents: rawDefaultTotal,
        cappedByRemaining,
        remainingRefundableCents,
        creditedByUser: {},
        itemAmounts: {},
        error: 'Refund amount must be greater than $0.00.',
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
    parentWeights[sp.user_id] = sp.owed_cents;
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
      const lineCents = lineAlloc[item.expense_item_id] ?? 0;
      const weights: Record<string, number> =
        item.assigned_user_ids.length > 0
          ? Object.fromEntries(item.assigned_user_ids.map((uid) => [uid, 1]))
          : parentWeights;
      const itemCredits = allocateExactBigInt(lineCents, weights);
      for (const [uid, c] of Object.entries(itemCredits)) {
        credited[uid] = (credited[uid] ?? 0) + c;
      }
    }
  }

  return {
    amountCents: targetAmount,
    defaultAmountCents: defaultTotal,
    rawDefaultAmountCents: rawDefaultTotal,
    cappedByRemaining,
    remainingRefundableCents,
    creditedByUser: credited,
    itemAmounts: lineAlloc,
  };
}

export function computeProportionalRefundPreview(
  expense: ExpenseDetailDTO,
  amountCents: number | null,
): RefundPreviewResult {
  const remainingRefundableCents = computeRemainingRefundableCents(expense);
  if (amountCents === null || amountCents <= 0) {
    return {
      amountCents: 0,
      defaultAmountCents: 0,
      remainingRefundableCents,
      creditedByUser: {},
      itemAmounts: {},
      error: 'Enter a refund amount greater than $0.00.',
    };
  }
  if (amountCents > remainingRefundableCents) {
    return {
      amountCents: 0,
      defaultAmountCents: 0,
      remainingRefundableCents,
      creditedByUser: {},
      itemAmounts: {},
      error: `Refund amount (${formatCents(amountCents)}) exceeds remaining refundable balance (${formatCents(remainingRefundableCents)}).`,
    };
  }
  const weights: Record<string, number> = {};
  for (const sp of expense.splits) {
    weights[sp.user_id] = sp.owed_cents;
  }
  return {
    amountCents,
    defaultAmountCents: amountCents,
    remainingRefundableCents,
    creditedByUser: allocateExactBigInt(amountCents, weights),
    itemAmounts: {},
  };
}

export function computeFullRefundPreview(expense: ExpenseDetailDTO): RefundPreviewResult {
  const remainingRefundableCents = computeRemainingRefundableCents(expense);
  if (expense.amount_cents > remainingRefundableCents) {
    return {
      amountCents: 0,
      defaultAmountCents: expense.amount_cents,
      remainingRefundableCents,
      creditedByUser: {},
      itemAmounts: {},
      error: 'Cannot create a full refund while active refunds already exist.',
    };
  }
  const credited: Record<string, number> = {};
  for (const sp of expense.splits) {
    credited[sp.user_id] = sp.owed_cents;
  }
  return {
    amountCents: expense.amount_cents,
    defaultAmountCents: expense.amount_cents,
    remainingRefundableCents,
    creditedByUser: credited,
    itemAmounts: {},
  };
}

export function refundNetDeltaForUser(
  creditedByUser: Record<string, number>,
  receivedByUserId: string,
  amountCents: number,
  userId: string,
  status: 'pending' | 'confirmed',
): number {
  if (status === 'pending') {
    return 0;
  }
  const received = receivedByUserId === userId ? amountCents : 0;
  return (creditedByUser[userId] ?? 0) - received;
}
