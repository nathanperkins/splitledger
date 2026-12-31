import type { CreateRefundInput, ExpenseDetailDTO, GroupMemberDTO } from '../../api/client';
import { todayPlainDate } from '../../lib/dates';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import { generateLocalDraftId, type LocalRefundDraft } from '../../lib/localDrafts';
import {
  formatMinor,
  minorToInputValue,
  parseDecimalToMinor,
  type SupportedCurrency,
} from '../../lib/money';
import {
  computeFullRefundPreview,
  computeItemsRefundPreview,
  computeProportionalRefundPreview,
  type RefundPreviewResult,
} from '../../lib/refunds';

export type RefundMode = 'items' | 'full' | 'proportional' | 'custom';
export type RefundStatus = 'confirmed' | 'pending';

export interface InitialRefundDraftState {
  mode: RefundMode;
  status: RefundStatus;
  receivedBy: string;
  refundDate: string;
  description: string;
  note: string;
  checkedItems: Record<string, boolean>;
  itemQtys: Record<string, number>;
  itemsAmountDollars: string;
  itemsAmountOverridden: boolean;
  amountDollars: string;
  customCredits: Record<string, string>;
  itemsUnavailableNotice: string;
}

export function buildInitialRefundDraftState(
  expense: ExpenseDetailDTO,
  members: GroupMemberDTO[],
  currency: SupportedCurrency,
  draft?: LocalRefundDraft | null,
): InitialRefundDraftState {
  const hasStoredItems = expense.refundable_items.length > 0;
  const hasRefundableItems =
    hasStoredItems && expense.refundable_items.some((it) => it.remaining_quantity > 0);
  const hasActiveRefunds = (expense.refunds ?? []).length > 0;

  const fallbackMode: RefundMode = hasRefundableItems
    ? 'items'
    : !hasActiveRefunds
      ? 'full'
      : 'proportional';

  const defaultQtys = Object.fromEntries(
    expense.refundable_items.map((it) => [it.expense_item_id, 1]),
  );
  const defaultCredits = Object.fromEntries(
    members.map((m) => [m.id, minorToInputValue(0, currency)]),
  );

  if (!draft) {
    return {
      mode: fallbackMode,
      status: 'confirmed',
      receivedBy: expense.paid_by_user_id,
      refundDate: todayPlainDate(),
      description: '',
      note: '',
      checkedItems: {},
      itemQtys: defaultQtys,
      itemsAmountDollars: '',
      itemsAmountOverridden: false,
      amountDollars: '',
      customCredits: defaultCredits,
      itemsUnavailableNotice: '',
    };
  }

  const p = draft.payload;
  const rawMode: RefundMode =
    p.mode === 'items' || p.mode === 'full' || p.mode === 'proportional' || p.mode === 'custom'
      ? p.mode
      : fallbackMode;

  let mode: RefundMode = rawMode;
  let itemsUnavailableNotice = '';
  const checkedItems: Record<string, boolean> = {};
  const itemQtys: Record<string, number> = { ...defaultQtys };

  if (mode === 'items') {
    if (!hasRefundableItems) {
      mode = hasActiveRefunds ? 'proportional' : 'full';
      itemsUnavailableNotice =
        'Line items from this draft are no longer available — review using an amount-based refund mode.';
    } else if (Array.isArray(p.items)) {
      let droppedCount = 0;
      for (const req of p.items) {
        const match = expense.refundable_items.find(
          (it) => it.expense_item_id === req.expense_item_id && it.remaining_quantity > 0,
        );
        if (!match) {
          droppedCount += 1;
          continue;
        }
        checkedItems[req.expense_item_id] = true;
        itemQtys[req.expense_item_id] = Math.min(
          Math.max(1, req.quantity),
          match.remaining_quantity,
        );
      }
      if (droppedCount > 0) {
        itemsUnavailableNotice =
          'One or more drafted items have already been refunded or removed — please review your selection.';
      }
    }
  } else if (mode === 'full' && hasActiveRefunds) {
    mode = 'proportional';
    itemsUnavailableNotice =
      'An active refund already exists on this expense, so this draft switched to Partial Order.';
  }

  const amountMinor =
    typeof p.amount_minor === 'number' && p.amount_minor > 0 ? p.amount_minor : null;
  const customCredits: Record<string, string> = { ...defaultCredits };
  if (p.custom_credits) {
    for (const [uid, val] of Object.entries(p.custom_credits)) {
      customCredits[uid] = minorToInputValue(val, currency);
    }
  }

  const receivedBy =
    p.received_by_user_id && members.some((m) => m.id === p.received_by_user_id)
      ? p.received_by_user_id
      : expense.paid_by_user_id;

  return {
    mode,
    status: p.status === 'pending' ? 'pending' : 'confirmed',
    receivedBy,
    refundDate: p.refund_date || todayPlainDate(),
    description: p.description ?? '',
    note: p.note ?? '',
    checkedItems,
    itemQtys,
    itemsAmountDollars:
      mode === 'items' && amountMinor ? minorToInputValue(amountMinor, currency) : '',
    itemsAmountOverridden: mode === 'items' && amountMinor !== null,
    amountDollars: mode !== 'items' && amountMinor ? minorToInputValue(amountMinor, currency) : '',
    customCredits,
    itemsUnavailableNotice,
  };
}

export function serializeRefundForm(
  expense: ExpenseDetailDTO,
  vals: {
    mode: RefundMode;
    status: RefundStatus;
    receivedBy: string;
    refundDate: string;
    description: string;
    note: string;
    checkedItems: Record<string, boolean>;
    itemQtys: Record<string, number>;
    itemsAmountDollars: string;
    itemsAmountOverridden: boolean;
    amountDollars: string;
    customCredits: Record<string, string>;
    receiptUris: string[];
  },
): string {
  const selectedItemState = expense.refundable_items
    .filter((it) => Boolean(vals.checkedItems[it.expense_item_id]))
    .map((it) => [it.expense_item_id, vals.itemQtys[it.expense_item_id] ?? 1]);
  return JSON.stringify({
    mode: vals.mode,
    status: vals.status,
    receivedBy: vals.receivedBy,
    refundDate: vals.refundDate,
    description: vals.description,
    note: vals.note,
    selectedItemState,
    itemsAmountDollars: vals.itemsAmountDollars,
    itemsAmountOverridden: vals.itemsAmountOverridden,
    amountDollars: vals.amountDollars,
    receiptUris: vals.receiptUris,
    customCredits: Object.keys(vals.customCredits)
      .sort()
      .map((k) => [k, (vals.customCredits[k] ?? '').trim()]),
  });
}

export function computeRefundPreview(params: {
  mode: RefundMode;
  expense: ExpenseDetailDTO;
  selectedItems: Array<{ expenseItemId: string; quantity: number }>;
  itemsAmountDollars: string;
  itemsAmountOverridden: boolean;
  amountDollars: string;
  customCredits: Record<string, string>;
  members: GroupMemberDTO[];
  remainingRefundableMinor: number;
  currency: SupportedCurrency;
  zeroStr: string;
}): RefundPreviewResult {
  const {
    mode,
    expense,
    selectedItems,
    itemsAmountDollars,
    itemsAmountOverridden,
    amountDollars,
    customCredits,
    members,
    remainingRefundableMinor,
    currency,
    zeroStr,
  } = params;

  if (mode === 'full') {
    return computeFullRefundPreview(expense);
  }
  if (mode === 'items') {
    const parsedOverride = itemsAmountOverridden
      ? parseDecimalToMinor(itemsAmountDollars, currency)
      : null;
    if (itemsAmountOverridden && (parsedOverride === null || parsedOverride <= 0)) {
      const base = computeItemsRefundPreview(expense, selectedItems, null);
      return {
        ...base,
        amountMinor: 0,
        error: `Enter a valid final refund amount greater than ${zeroStr}.`,
      };
    }
    return computeItemsRefundPreview(expense, selectedItems, parsedOverride);
  }
  if (mode === 'proportional') {
    return computeProportionalRefundPreview(expense, parseDecimalToMinor(amountDollars, currency));
  }
  const parsedTotal = parseDecimalToMinor(amountDollars, currency);
  if (parsedTotal === null || parsedTotal <= 0) {
    return {
      amountMinor: 0,
      defaultAmountMinor: 0,
      remainingRefundableMinor,
      creditedByUser: {},
      itemAmounts: {},
      error: `Enter a refund amount greater than ${zeroStr}.`,
    };
  }
  if (parsedTotal > remainingRefundableMinor) {
    return {
      amountMinor: 0,
      defaultAmountMinor: 0,
      remainingRefundableMinor,
      creditedByUser: {},
      itemAmounts: {},
      error: `Refund amount (${formatMinor(parsedTotal, currency)}) exceeds remaining refundable balance (${formatMinor(remainingRefundableMinor, currency)}).`,
    };
  }
  const credits: Record<string, number> = {};
  let sum = 0;
  for (const m of members) {
    const raw = (customCredits[m.id] ?? '').trim();
    const c = raw === '' ? 0 : parseDecimalToMinor(raw, currency);
    if (c === null) {
      return {
        amountMinor: parsedTotal,
        defaultAmountMinor: parsedTotal,
        remainingRefundableMinor,
        creditedByUser: {},
        itemAmounts: {},
        error: `Enter a valid credit amount for ${m.name}.`,
      };
    }
    credits[m.id] = c;
    sum += c;
  }
  if (sum !== parsedTotal) {
    return {
      amountMinor: parsedTotal,
      defaultAmountMinor: parsedTotal,
      remainingRefundableMinor,
      creditedByUser: credits,
      itemAmounts: {},
      error: `Custom credits total ${formatMinor(sum, currency)} — must equal ${formatMinor(parsedTotal, currency)}.`,
    };
  }
  return {
    amountMinor: parsedTotal,
    defaultAmountMinor: parsedTotal,
    remainingRefundableMinor,
    creditedByUser: credits,
    itemAmounts: {},
  };
}

export function buildCreateRefundPayload(params: {
  mode: RefundMode;
  status: RefundStatus;
  refundDate: string;
  receivedBy: string;
  description: string;
  note: string;
  receiptUris?: string[];
  selectedItems: Array<{ expenseItemId: string; quantity: number }>;
  itemsAmountOverridden: boolean;
  preview: RefundPreviewResult;
}): CreateRefundInput {
  const {
    mode,
    status,
    refundDate,
    receivedBy,
    description,
    note,
    receiptUris = [],
    selectedItems,
    itemsAmountOverridden,
    preview,
  } = params;

  const body: CreateRefundInput = {
    mode,
    status,
    refund_date: refundDate,
    received_by_user_id: receivedBy,
    description: description.trim() || undefined,
    note: note.trim() || undefined,
    ...(receiptUris.length > 0 ? { receipt_uri: receiptUris[0], receipt_uris: receiptUris } : {}),
  };

  if (mode === 'items') {
    body.items = selectedItems.map((s) => ({
      expense_item_id: s.expenseItemId,
      quantity: s.quantity,
    }));
    if (
      itemsAmountOverridden &&
      preview.amountMinor > 0 &&
      preview.amountMinor !== preview.defaultAmountMinor
    ) {
      body.amount_minor = preview.amountMinor;
    }
  } else if (mode === 'proportional') {
    body.amount_minor = preview.amountMinor;
  } else if (mode === 'custom') {
    body.amount_minor = preview.amountMinor;
    body.custom_credits = preview.creditedByUser;
  }
  return body;
}

const MODE_LABELS: Record<RefundMode, string> = {
  items: 'Selected items',
  full: 'Entire order',
  proportional: 'Partial order',
  custom: 'Exact credits',
};

export function buildRefundDraftRecord(params: {
  existingDraft?: LocalRefundDraft | null;
  groupId: string;
  expense: ExpenseDetailDTO;
  currency: SupportedCurrency;
  remainingRefundableMinor: number;
  offlineSummaryFallback: boolean;
  payload: CreateRefundInput;
  amountMinor: number;
}): LocalRefundDraft {
  const {
    existingDraft,
    groupId,
    expense,
    currency,
    remainingRefundableMinor,
    offlineSummaryFallback,
    payload,
    amountMinor,
  } = params;
  const now = new Date().toISOString();
  const expenseTitle = formatExpenseTitle(expense.payee, expense.description);
  const sanitizedPayload: CreateRefundInput = { ...payload };
  delete sanitizedPayload.receipt_uri;
  delete sanitizedPayload.receipt_uris;
  const modeLabel = MODE_LABELS[(payload.mode ?? 'proportional') as RefundMode] ?? 'Refund';

  return {
    id: existingDraft?.id ?? generateLocalDraftId(),
    kind: 'refund',
    groupId,
    expenseId: expense.id,
    expenseTitle,
    baseUpdatedAt: existingDraft ? existingDraft.baseUpdatedAt : expense.updated_at || null,
    baseRemainingRefundableMinor: existingDraft
      ? existingDraft.baseRemainingRefundableMinor
      : remainingRefundableMinor,
    fromOfflineSummary: existingDraft ? existingDraft.fromOfflineSummary : offlineSummaryFallback,
    createdAt: existingDraft?.createdAt ?? now,
    updatedAt: now,
    currency,
    summaryTitle: `Refund: ${expenseTitle}`,
    summaryMeta: `${modeLabel} · ${payload.refund_date}${payload.status === 'pending' ? ' · Pending credit' : ''}`,
    amountMinor,
    payload: sanitizedPayload,
  };
}

export function RefundDraftReviewBanner({
  offline,
  offlineSummaryFallback,
  draft,
  expense,
  remainingRefundableMinor,
  currency,
  itemsUnavailableNotice,
}: {
  offline: boolean;
  offlineSummaryFallback: boolean;
  draft?: LocalRefundDraft | null;
  expense: ExpenseDetailDTO;
  remainingRefundableMinor: number;
  currency: SupportedCurrency;
  itemsUnavailableNotice: string;
}) {
  if (offline) {
    return (
      <div className="alert alert-warn" role="status">
        {offlineSummaryFallback
          ? 'Offline (cached summary) — save this refund as a draft. Full line items and live refundable balance will load when you review online.'
          : 'Offline mode — save this refund as a draft to review against live balances before posting.'}
      </div>
    );
  }
  if (!draft) {
    return null;
  }
  const modifiedSinceDraft = Boolean(
    draft.baseUpdatedAt && expense.updated_at && draft.baseUpdatedAt !== expense.updated_at,
  );
  const remainingChanged = draft.baseRemainingRefundableMinor !== remainingRefundableMinor;

  if (modifiedSinceDraft || remainingChanged || itemsUnavailableNotice) {
    return (
      <div className="alert alert-warn stack-xs" role="status">
        <strong>Expense changed since this draft was saved.</strong>
        {remainingChanged && (
          <span>
            Remaining refundable balance was{' '}
            {formatMinor(draft.baseRemainingRefundableMinor, currency)}, now{' '}
            {formatMinor(remainingRefundableMinor, currency)}.
          </span>
        )}
        {modifiedSinceDraft && !remainingChanged && (
          <span>The parent expense was edited after this draft was created.</span>
        )}
        {itemsUnavailableNotice && <span>{itemsUnavailableNotice}</span>}
      </div>
    );
  }

  return (
    <div className="alert alert-ok" role="status">
      {draft.fromOfflineSummary
        ? 'Drafted from cached summary — full live expense details have been loaded for review.'
        : 'Reviewing refund draft — live expense details match when you saved this draft.'}
    </div>
  );
}
