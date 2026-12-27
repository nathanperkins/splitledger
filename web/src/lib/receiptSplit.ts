import type { ExpenseEditFields, ExpenseItemDTO } from '../api/client.ts';
import { formatMinor, type SupportedCurrency } from './money.ts';

export interface ParsedReceiptItem {
  name: string;
  amountMinor: number;
  quantity: number;
  assignedUserIds: string[];
  category: string;
  allocationMode?: 'assigned' | 'proportional';
}

export interface NonItemizedSplitBase {
  split_mode: 'equal' | 'percent' | 'exact' | 'shares' | 'itemized' | 'personal';
  amount_minor?: number;
  participants?: string[];
  percents?: Record<string, number>;
  exact_minor?: Record<string, number>;
  shares?: Record<string, number>;
}

export interface ReceiptSplitPayload extends NonItemizedSplitBase {
  amount_minor: number;
  tax_minor: number;
  tip_minor: number;
  items: ExpenseItemDTO[];
}

export function validateNonItemizedReceiptTotal(
  parsedItems: ReadonlyArray<Pick<ParsedReceiptItem, 'amountMinor' | 'allocationMode'>>,
  parsedTaxMinor: number | null,
  parsedTipMinor: number | null,
  parsedAmountMinor: number | null,
  currency: SupportedCurrency,
): string {
  if (
    parsedItems.length === 0 ||
    parsedTaxMinor === null ||
    parsedTipMinor === null ||
    parsedAmountMinor === null
  ) {
    return '';
  }
  const hasProportional = parsedItems.some((it) => it.allocationMode === 'proportional');
  const hasPositiveAssigned = parsedItems.some(
    (it) => (it.allocationMode ?? 'assigned') === 'assigned' && it.amountMinor > 0,
  );
  if (hasProportional && !hasPositiveAssigned) {
    return 'Proportional items require assigned items with a positive subtotal.';
  }
  const itemsPlusExtra =
    parsedItems.reduce((acc, it) => acc + it.amountMinor, 0) +
    parsedTaxMinor +
    parsedTipMinor;
  if (itemsPlusExtra !== parsedAmountMinor) {
    return `Line items + tax + tip (${formatMinor(itemsPlusExtra, currency)}) must match total amount (${formatMinor(parsedAmountMinor, currency)}). Adjust item amounts to reflect discounts/coupons, or remove line items.`;
  }
  return '';
}

export function buildReceiptSplitPayload(params: {
  isItemizedMode: boolean;
  allocationGrandTotalMinor: number | null;
  compiledNonItemizedPayload: NonItemizedSplitBase | null | undefined;
  parsedItems: ReadonlyArray<ParsedReceiptItem>;
  parsedAmountMinor: number | null;
  parsedTaxMinor: number | null;
  parsedTipMinor: number | null;
}): ReceiptSplitPayload | null {
  const {
    isItemizedMode,
    allocationGrandTotalMinor,
    compiledNonItemizedPayload,
    parsedItems,
    parsedAmountMinor,
    parsedTaxMinor,
    parsedTipMinor,
  } = params;

  if (isItemizedMode) {
    if (
      allocationGrandTotalMinor === null ||
      parsedTaxMinor === null ||
      parsedTipMinor === null
    ) {
      return null;
    }
    return {
      split_mode: 'itemized',
      amount_minor: allocationGrandTotalMinor,
      tax_minor: parsedTaxMinor,
      tip_minor: parsedTipMinor,
      items: parsedItems.map((it) => ({
        name: it.name,
        amount_minor: it.amountMinor,
        quantity: it.quantity,
        assigned_user_ids: it.assignedUserIds,
        ...(it.category ? { category: it.category } : {}),
        ...(it.allocationMode ? { allocation_mode: it.allocationMode } : {}),
      })),
    };
  }

  if (
    !compiledNonItemizedPayload ||
    parsedAmountMinor === null ||
    parsedAmountMinor <= 0 ||
    parsedTaxMinor === null ||
    parsedTipMinor === null
  ) {
    return null;
  }

  return {
    ...compiledNonItemizedPayload,
    amount_minor: parsedAmountMinor,
    tax_minor: parsedTaxMinor,
    tip_minor: parsedTipMinor,
    items: parsedItems.map((it) => ({
      name: it.name,
      amount_minor: it.amountMinor,
      quantity: it.quantity,
      assigned_user_ids: [],
      ...(it.category ? { category: it.category } : {}),
      ...(it.allocationMode ? { allocation_mode: it.allocationMode } : {}),
    })),
  };
}

export function shouldOmitEmptyAttachOnlyFields(params: {
  isItemizedMode: boolean;
  parserMode: string;
  parsedItemsCount: number;
  parsedTaxMinor: number | null;
  parsedTipMinor: number | null;
}): boolean {
  return (
    !params.isItemizedMode &&
    params.parserMode === 'attach_only' &&
    params.parsedItemsCount === 0 &&
    params.parsedTaxMinor === 0 &&
    params.parsedTipMinor === 0
  );
}

export function applyAttachOnlyPatchGuard(
  patchBody: ExpenseEditFields,
  params: {
    isItemizedMode: boolean;
    parserMode: string;
    parsedItemsCount: number;
    parsedTaxMinor: number | null;
    parsedTipMinor: number | null;
  },
): ExpenseEditFields {
  if (shouldOmitEmptyAttachOnlyFields(params)) {
    delete patchBody.items;
    delete patchBody.tax_minor;
    delete patchBody.tip_minor;
  }
  return patchBody;
}
