import type {
  EditPreviewResponse,
  ExpenseDetailDTO,
  ExpenseEditFields,
  GroupDetailDTO,
  ReceiptAttachmentDTO,
  ScanReceiptResponse,
} from '../../api/client';
import { todayPlainDate } from '../../lib/dates';
import {
  computeItemizedAllocationBigInt,
  formatMinor,
  minorToInputValue,
  normalizeCurrency,
  parseDecimalToMinor,
  parseSignedDecimalToMinor,
  type SupportedCurrency,
} from '../../lib/money';
import { validateNonItemizedReceiptTotal, type ParsedReceiptItem } from '../../lib/receiptSplit';
import type { ReplacePreviewValues } from '../expenses/DuplicateWarningBanner';
import { serializeMetadataPairs, type MetadataPairRow } from '../expenses/MetadataPairsEditor';
import {
  compileSplitDraft,
  createInitialSplitDraft,
  serializeSplitDraft,
  type SplitDraftState,
  type SplitMode,
} from '../expenses/SplitEditor';

export const MAX_RECEIPT_FILES = 10;

export interface DraftReceiptItem {
  key: string;
  name: string;
  dollars: string;
  quantity: string;
  assignedUserIds: string[];
  category: string;
  allocationMode?: 'assigned' | 'proportional';
}

export interface ReplaceState {
  existing: ExpenseDetailDTO;
  patchBody: ExpenseEditFields;
  incoming: ReplacePreviewValues;
  preview: EditPreviewResponse | null;
  previewError: string;
  submitError: string;
}

export interface ReceiptFormSnapshotValues {
  payee: string;
  description: string;
  expenseDate: string;
  amountDollars: string;
  icon: string;
  category: string;
  tagsText: string;
  metadataPairs: MetadataPairRow[];
  paidBy: string;
  splitDraft: SplitDraftState;
  taxDollars: string;
  tipDollars: string;
  items: DraftReceiptItem[];
}

export function isPdfFile(file: File): boolean {
  return file.type === 'application/pdf' || file.name.toLowerCase().endsWith('.pdf');
}

export function isPdfAttachment(att: {
  content_type?: string;
  attachment_id?: string;
  receipt_uri?: string;
}): boolean {
  return (
    att.content_type === 'application/pdf' ||
    (att.attachment_id ?? '').toLowerCase().endsWith('.pdf') ||
    (att.receipt_uri ?? '').toLowerCase().endsWith('.pdf')
  );
}

export function formatFileSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) {
    return '';
  }
  if (bytes < 1024) {
    return `${bytes} B`;
  }
  if (bytes < 1024 * 1024) {
    return `${Math.round(bytes / 1024)} KB`;
  }
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export function buildGroupDefaultSplitDraft(group: GroupDetailDTO): SplitDraftState {
  const mode = (
    ['equal', 'percent', 'shares'].includes(group.default_split_mode)
      ? group.default_split_mode
      : 'equal'
  ) as SplitMode;
  return createInitialSplitDraft(group.members, mode, {
    participants: group.default_split_config.participants,
    percents: group.default_split_config.percents,
    shares: group.default_split_config.shares,
    currency: normalizeCurrency(group.currency),
  });
}

export function splitModeLabel(mode: SplitMode): string {
  switch (mode) {
    case 'equal':
      return 'equal split';
    case 'percent':
      return 'percent split';
    case 'exact':
      return 'exact split';
    case 'shares':
      return 'shares split';
    case 'itemized':
      return 'itemized split';
    case 'personal':
      return 'personal';
  }
}

export function serializeReceiptForm(vals: ReceiptFormSnapshotValues): string {
  return JSON.stringify({
    payee: vals.payee,
    description: vals.description,
    expenseDate: vals.expenseDate,
    amountDollars: vals.amountDollars,
    icon: vals.icon,
    category: vals.category,
    tagsText: vals.tagsText,
    metadata: serializeMetadataPairs(vals.metadataPairs),
    paidBy: vals.paidBy,
    split: serializeSplitDraft(vals.splitDraft),
    taxDollars: vals.taxDollars,
    tipDollars: vals.tipDollars,
    items: vals.items.map((it) => ({
      name: it.name,
      dollars: it.dollars,
      quantity: it.quantity,
      assignedUserIds: [...it.assignedUserIds].sort(),
      category: it.category,
    })),
  });
}

export interface PopulatedScanDraft {
  payee: string;
  description: string;
  expenseDate: string;
  amountDollars: string;
  icon: string;
  category: string;
  tagsText: string;
  taxDollars: string;
  tipDollars: string;
  items: DraftReceiptItem[];
}

export function buildDraftFromScan(
  res: ScanReceiptResponse,
  group: GroupDetailDTO,
  memberIds: string[],
  groupCurrency: SupportedCurrency,
  curZeroInput: string,
  makeItemKey: () => string,
): PopulatedScanDraft {
  if (res.parser_mode === 'attach_only') {
    return {
      payee: '',
      description: '',
      expenseDate: todayPlainDate(),
      amountDollars: '',
      icon: '',
      category: '',
      tagsText: '',
      taxDollars: curZeroInput,
      tipDollars: curZeroInput,
      items: [],
    };
  }

  const suggested = res.suggested_category?.trim() ?? '';
  const matchedCat = suggested
    ? (group.categories.find((c) => c.toLowerCase() === suggested.toLowerCase()) ?? '')
    : '';
  const itemSum = res.items.reduce((acc, it) => acc + it.amount_minor, 0);
  const initialTotal =
    res.total_minor > 0 ? res.total_minor : itemSum + res.tax_minor + res.tip_minor;

  return {
    payee: res.suggested_payee || res.merchant || 'Receipt',
    description: res.suggested_description || '',
    expenseDate: res.date || todayPlainDate(),
    amountDollars: initialTotal > 0 ? minorToInputValue(initialTotal, groupCurrency) : '',
    icon: res.icon || '',
    category: matchedCat,
    tagsText: res.suggested_tags.join(', '),
    taxDollars: minorToInputValue(res.tax_minor, groupCurrency),
    tipDollars: minorToInputValue(res.tip_minor, groupCurrency),
    items: res.items.map((it) => {
      const rawItemCat = (it.category ?? '').trim();
      const matchedItemCat = rawItemCat
        ? (group.categories.find((c) => c.toLowerCase() === rawItemCat.toLowerCase()) ?? '')
        : '';
      const collapsedCat =
        matchedItemCat && matchedCat && matchedItemCat.toLowerCase() === matchedCat.toLowerCase()
          ? ''
          : matchedItemCat;
      const rawAllocMode = (it as { allocation_mode?: string }).allocation_mode;
      const isProp = rawAllocMode === 'proportional';
      return {
        key: makeItemKey(),
        name: it.name,
        dollars: minorToInputValue(it.amount_minor, groupCurrency),
        quantity: String(it.quantity || 1),
        assignedUserIds: isProp ? [] : memberIds.slice(),
        category: isProp && it.amount_minor < 0 ? '' : collapsedCat,
        allocationMode: isProp ? 'proportional' : 'assigned',
      };
    }),
  };
}

export interface ReceiptValidationResult {
  isItemizedMode: boolean;
  parsedTaxMinor: number | null;
  parsedTipMinor: number | null;
  parsedAmountMinor: number | null;
  itemValidationError: string;
  validationError: string;
  parsedItems: ParsedReceiptItem[];
  allocation: ReturnType<typeof computeItemizedAllocationBigInt> | null;
  compiledNonItemized: ReturnType<typeof compileSplitDraft> | null;
  effectiveTotalMinor: number | null;
  printedTotalMinor: number;
  itemsComputedTotal: number | null;
  mismatchDiffMinor: number;
}

export function computeReceiptValidation(params: {
  scan: ScanReceiptResponse | null;
  splitDraft: SplitDraftState;
  group: GroupDetailDTO;
  memberIds: string[];
  groupCurrency: SupportedCurrency;
  paidBy: string;
  items: DraftReceiptItem[];
  taxDollars: string;
  tipDollars: string;
  amountDollars: string;
}): ReceiptValidationResult {
  const {
    scan,
    splitDraft,
    group,
    memberIds,
    groupCurrency,
    paidBy,
    items,
    taxDollars,
    tipDollars,
    amountDollars,
  } = params;

  const isItemizedMode = splitDraft.mode === 'itemized';
  const parsedTaxMinor = parseDecimalToMinor(taxDollars.trim() || '0', groupCurrency);
  const parsedTipMinor = parseDecimalToMinor(tipDollars.trim() || '0', groupCurrency);
  const parsedAmountMinor = parseDecimalToMinor(amountDollars.trim(), groupCurrency);

  // Validate line items (assigners required only in itemized mode; optional empty list in non-itemized modes).
  let itemValidationError = '';
  const parsedItems: ParsedReceiptItem[] = [];

  if (scan) {
    if (isItemizedMode && items.length === 0) {
      itemValidationError = 'Add at least one line item.';
    }
    let hasProportionalItem = false;
    let assignedSubtotal = 0;
    for (const row of items) {
      if (itemValidationError) {
        break;
      }
      const name = row.name.trim();
      if (!name) {
        itemValidationError = 'Every line item needs a name.';
        break;
      }
      const allocMode: 'assigned' | 'proportional' =
        row.allocationMode === 'proportional' ? 'proportional' : 'assigned';
      const cents = parseSignedDecimalToMinor(row.dollars, groupCurrency);
      if (cents === null) {
        itemValidationError = `Enter a valid price for "${name}".`;
        break;
      }
      if (allocMode === 'assigned' && cents < 0) {
        itemValidationError = `Negative amounts are only supported on proportional items ("${name}").`;
        break;
      }
      if (allocMode === 'proportional' && cents < 0 && row.category.trim()) {
        itemValidationError = `Negative proportional item "${name}" cannot have an explicit category.`;
        break;
      }
      const qtyRaw = row.quantity.trim();
      if (!/^\d+$/.test(qtyRaw) || Number.parseInt(qtyRaw, 10) < 1) {
        itemValidationError = `Quantity for "${name}" must be at least 1.`;
        break;
      }
      if (isItemizedMode && allocMode === 'assigned' && row.assignedUserIds.length === 0) {
        itemValidationError = `Tap at least one person for "${name}".`;
        break;
      }
      if (allocMode === 'proportional') {
        hasProportionalItem = true;
      } else {
        assignedSubtotal += cents;
      }
      parsedItems.push({
        name,
        amountMinor: cents,
        quantity: Number.parseInt(qtyRaw, 10),
        assignedUserIds: isItemizedMode && allocMode === 'assigned' ? row.assignedUserIds : [],
        category: allocMode === 'proportional' && cents < 0 ? '' : row.category.trim(),
        allocationMode: allocMode,
      });
    }
    if (!itemValidationError && hasProportionalItem && assignedSubtotal <= 0) {
      itemValidationError =
        'Proportional items require regular line items with a positive subtotal.';
    }
  }

  let validationError = itemValidationError;
  if (scan && !validationError && (parsedTaxMinor === null || parsedTipMinor === null)) {
    validationError = 'Tax and tip must be valid non-negative amounts.';
  }

  let allocation = null as ReturnType<typeof computeItemizedAllocationBigInt> | null;
  if (
    scan &&
    isItemizedMode &&
    !validationError &&
    parsedTaxMinor !== null &&
    parsedTipMinor !== null
  ) {
    try {
      allocation = computeItemizedAllocationBigInt(
        memberIds,
        parsedItems,
        parsedTaxMinor,
        parsedTipMinor,
      );
    } catch (err) {
      validationError = err instanceof Error ? err.message : 'Invalid itemized allocation.';
    }
  }

  if (scan && isItemizedMode && !validationError && allocation && allocation.grandTotalMinor <= 0) {
    validationError = `Receipt total must be greater than ${formatMinor(0, groupCurrency)}.`;
  }

  const compiledNonItemized =
    scan && !isItemizedMode
      ? compileSplitDraft(splitDraft, group.members, parsedAmountMinor, groupCurrency, paidBy)
      : null;

  if (scan && !isItemizedMode && !validationError) {
    if (parsedAmountMinor === null || parsedAmountMinor <= 0) {
      validationError = `Enter a total amount greater than ${formatMinor(0, groupCurrency)}.`;
    } else if (compiledNonItemized?.error) {
      validationError = compiledNonItemized.error;
    } else {
      validationError = validateNonItemizedReceiptTotal(
        parsedItems,
        parsedTaxMinor,
        parsedTipMinor,
        parsedAmountMinor,
        groupCurrency,
      );
    }
  }

  const effectiveTotalMinor = isItemizedMode
    ? (allocation?.grandTotalMinor ?? null)
    : parsedAmountMinor !== null && parsedAmountMinor > 0
      ? parsedAmountMinor
      : null;

  const printedTotalMinor = scan?.total_minor ?? 0;
  const itemsComputedTotal =
    !itemValidationError &&
    parsedTaxMinor !== null &&
    parsedTipMinor !== null &&
    parsedItems.length > 0
      ? parsedItems.reduce((acc, it) => acc + it.amountMinor, 0) + parsedTaxMinor + parsedTipMinor
      : null;
  const mismatchDiffMinor =
    scan && scan.parser_mode !== 'attach_only' && printedTotalMinor > 0
      ? isItemizedMode && allocation
        ? printedTotalMinor - allocation.grandTotalMinor
        : itemsComputedTotal !== null
          ? printedTotalMinor - itemsComputedTotal
          : 0
      : 0;

  return {
    isItemizedMode,
    parsedTaxMinor,
    parsedTipMinor,
    parsedAmountMinor,
    itemValidationError,
    validationError,
    parsedItems,
    allocation,
    compiledNonItemized,
    effectiveTotalMinor,
    printedTotalMinor,
    itemsComputedTotal,
    mismatchDiffMinor,
  };
}

export function extractScanWarnings(scan: ScanReceiptResponse | null): {
  mockWarning: string | undefined;
  attachOnlyWarning: string | undefined;
  extraWarnings: string[];
} {
  const mockWarning =
    scan?.parser_mode === 'mock'
      ? scan.warnings.find((w) => w.toLowerCase().includes('mock'))
      : undefined;
  const attachOnlyWarning =
    scan?.parser_mode === 'attach_only' ? scan.warnings[0]?.trim() : undefined;

  const extraWarnings = (scan?.warnings ?? []).filter(
    (w, idx) =>
      !(scan?.parser_mode === 'attach_only' && idx === 0 && attachOnlyWarning) &&
      w !== mockWarning &&
      !w.toLowerCase().includes('differ from printed total'),
  );

  return { mockWarning, attachOnlyWarning, extraWarnings };
}

export function resolveScanAttachments(scan: ScanReceiptResponse | null): ReceiptAttachmentDTO[] {
  if (!scan) {
    return [];
  }
  if (scan.attachments && scan.attachments.length > 0) {
    return scan.attachments;
  }
  return [
    {
      attachment_id: scan.attachment_id,
      receipt_uri: scan.receipt_uri,
      preview_url: scan.preview_url,
      content_type: scan.receipt_uri.toLowerCase().endsWith('.pdf')
        ? 'application/pdf'
        : 'image/jpeg',
      size_bytes: scan.size_bytes,
    },
  ];
}
