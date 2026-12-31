import type { ExpenseDetailDTO, ScanRefundReceiptResponse } from '../api/client';
import { minorToInputValue, normalizeCurrency } from './money.ts';
import { computeItemsRefundPreview, computeRemainingRefundableMinor } from './refunds.ts';

export const MAX_RECEIPT_PAGES = 10;
export const MAX_RECEIPT_FILE_BYTES = 10 * 1024 * 1024;
export const MAX_RECEIPT_TOTAL_BYTES = 14 * 1024 * 1024;

const ALLOWED_MIME_TYPES = new Set(['image/jpeg', 'image/png', 'image/webp', 'application/pdf']);
const ALLOWED_EXTENSIONS = /\.(?:jpe?g|png|webp|pdf)$/i;

export type RefundDraftMode = 'items' | 'full' | 'proportional' | 'custom';

export interface RefundReceiptDraftFields {
  mode: RefundDraftMode;
  refundDate: string;
  description: string;
  note: string;
  checkedItems: Record<string, boolean>;
  itemQtys: Record<string, number>;
  itemsAmountDollars: string;
  itemsAmountOverridden: boolean;
  amountDollars: string;
}

export function validateReceiptUploadBatch(
  existingCount: number,
  files: readonly File[],
): { valid: File[]; error?: string } {
  if (files.length === 0) {
    return { valid: [], error: 'Choose at least one JPEG, PNG, WebP, or PDF file.' };
  }
  const remainingSlots = Math.max(0, MAX_RECEIPT_PAGES - existingCount);
  if (remainingSlots === 0) {
    return { valid: [], error: `Maximum ${MAX_RECEIPT_PAGES} receipt pages allowed.` };
  }
  if (files.length > remainingSlots) {
    return {
      valid: [],
      error: `Maximum ${MAX_RECEIPT_PAGES} receipt pages allowed (${remainingSlots} slot${remainingSlots === 1 ? '' : 's'} remaining).`,
    };
  }
  let totalBytes = 0;
  for (const file of files) {
    const typeOk =
      (file.type && ALLOWED_MIME_TYPES.has(file.type.toLowerCase())) ||
      (!file.type && ALLOWED_EXTENSIONS.test(file.name));
    if (!typeOk) {
      return {
        valid: [],
        error: `Unsupported file "${file.name}". Only JPEG, PNG, WebP images and PDF files are allowed.`,
      };
    }
    if (file.size <= 0) {
      return { valid: [], error: `"${file.name}" is empty.` };
    }
    if (file.size > MAX_RECEIPT_FILE_BYTES) {
      return { valid: [], error: `"${file.name}" exceeds the 10 MiB per-file limit.` };
    }
    totalBytes += file.size;
  }
  if (totalBytes > MAX_RECEIPT_TOTAL_BYTES) {
    return { valid: [], error: 'Selected files exceed the 14 MiB total upload limit.' };
  }
  return { valid: [...files] };
}

export function applyRefundReceiptScan(
  scan: ScanRefundReceiptResponse,
  expense: ExpenseDetailDTO,
  current: RefundReceiptDraftFields,
): RefundReceiptDraftFields {
  if (scan.parser_mode === 'attach_only') {
    return current;
  }

  const currency = normalizeCurrency(expense.currency);
  const hasActiveRefunds = expense.refunds.some((r) => !r.deleted_at);
  const remainingMinor = computeRemainingRefundableMinor(expense);
  const refundableById = new Map(expense.refundable_items.map((it) => [it.expense_item_id, it]));

  const nextChecked: Record<string, boolean> = {};
  const nextQtys: Record<string, number> = { ...current.itemQtys };
  const selected: Array<{ expenseItemId: string; quantity: number }> = [];
  for (const m of scan.matched_items) {
    const item = refundableById.get(m.expense_item_id);
    if (!item || item.remaining_quantity <= 0 || nextChecked[m.expense_item_id]) {
      continue;
    }
    const clampedQty = Math.min(Math.max(1, Math.trunc(m.quantity)), item.remaining_quantity);
    nextChecked[m.expense_item_id] = true;
    nextQtys[m.expense_item_id] = clampedQty;
    selected.push({ expenseItemId: m.expense_item_id, quantity: clampedQty });
  }

  let nextMode: RefundDraftMode = current.mode;
  if (scan.suggested_mode === 'full' && !hasActiveRefunds) {
    nextMode = 'full';
  } else if (scan.suggested_mode === 'items' && selected.length > 0) {
    nextMode = 'items';
  } else if (scan.suggested_mode === 'proportional' && scan.amount_minor > 0) {
    nextMode = 'proportional';
  } else if (selected.length > 0) {
    nextMode = 'items';
  } else if (scan.amount_minor > 0) {
    nextMode = 'proportional';
  }

  let itemsAmountDollars = current.itemsAmountDollars;
  let itemsAmountOverridden = current.itemsAmountOverridden;
  let amountDollars = current.amountDollars;
  let checkedItems = current.checkedItems;
  let itemQtys = current.itemQtys;

  if (nextMode === 'items' && selected.length > 0) {
    checkedItems = nextChecked;
    itemQtys = nextQtys;
    const base = computeItemsRefundPreview(expense, selected, null);
    if (
      scan.amount_minor > 0 &&
      scan.amount_minor <= remainingMinor &&
      scan.amount_minor !== base.defaultAmountMinor
    ) {
      itemsAmountDollars = minorToInputValue(scan.amount_minor, currency);
      itemsAmountOverridden = true;
    } else {
      itemsAmountDollars =
        base.defaultAmountMinor > 0 ? minorToInputValue(base.defaultAmountMinor, currency) : '';
      itemsAmountOverridden = false;
    }
  } else if (nextMode === 'proportional' && scan.amount_minor > 0) {
    const capped =
      remainingMinor > 0 ? Math.min(scan.amount_minor, remainingMinor) : scan.amount_minor;
    amountDollars = minorToInputValue(capped, currency);
  }

  const validDate = /^\d{4}-\d{2}-\d{2}$/.test(scan.refund_date)
    ? scan.refund_date
    : current.refundDate;
  const trimmedDesc = scan.suggested_description.trim();
  const trimmedNote = scan.note.trim();

  return {
    mode: nextMode,
    refundDate: validDate,
    description: trimmedDesc || current.description,
    note: trimmedNote || current.note,
    checkedItems,
    itemQtys,
    itemsAmountDollars,
    itemsAmountOverridden,
    amountDollars,
  };
}

export function readReceiptCount(rec: Record<string, unknown>): number {
  const n = rec.receipt_count;
  if (typeof n === 'number' && Number.isFinite(n)) {
    return n;
  }
  const uri = typeof rec.receipt_uri === 'string' && rec.receipt_uri.trim() !== '';
  return uri || rec.has_receipt === true ? 1 : 0;
}

export function formatReceiptDiffValue(
  before: Record<string, unknown>,
  after: Record<string, unknown>,
): string | null {
  const bRc = readReceiptCount(before);
  const aRc = readReceiptCount(after);
  if (bRc === 0 && aRc > 0) {
    return aRc === 1 ? 'attached' : `attached ${aRc} pages`;
  }
  if (bRc > 0 && aRc === 0) {
    return 'removed';
  }
  if (aRc > bRc) {
    const d = aRc - bRc;
    return `added ${d} ${d === 1 ? 'page' : 'pages'} (${aRc} total)`;
  }
  if (aRc < bRc) {
    const d = bRc - aRc;
    return `removed ${d} ${d === 1 ? 'page' : 'pages'} (${aRc} total)`;
  }
  const bUri = typeof before.receipt_uri === 'string' ? before.receipt_uri.trim() : '';
  const aUri = typeof after.receipt_uri === 'string' ? after.receipt_uri.trim() : '';
  if (bUri && aUri && bUri !== aUri) {
    return 'replaced';
  }
  return null;
}
