import type { ExpenseDetailDTO, ExpenseEditFields, GroupMemberDTO } from '../../api/client';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import {
  generateLocalDraftId,
  type LocalDeleteExpenseDraft,
  type LocalEditExpenseDraft,
} from '../../lib/localDrafts';
import {
  isSupportedCurrency,
  minorToInputValue,
  normalizeCurrency,
  type SupportedCurrency,
} from '../../lib/money';
import { createMetadataPairsFromRecord, type MetadataPairRow } from './MetadataPairsEditor';
import { buildSavedSplitDraft, type SplitDraftState } from './SplitEditor';

export interface HydratedEditFormState {
  payee: string;
  desc: string;
  date: string;
  currency: SupportedCurrency;
  manualRate: string;
  dollars: string;
  paidBy: string;
  category: string;
  icon: string;
  tags: string;
  metadataPairs: MetadataPairRow[];
  split: SplitDraftState;
  reviewNotice: string;
  reviewNoticeIsConflict: boolean;
}

export function hydrateEditFormFromDraft(
  detail: ExpenseDetailDTO,
  draft: LocalEditExpenseDraft,
  members: GroupMemberDTO[],
  groupCurrencyProp: string | undefined,
  offline: boolean,
): HydratedEditFormState {
  const primaryCur = normalizeCurrency(detail.currency ?? groupCurrencyProp);
  const p = draft.payload;

  const hasForeignOrig =
    isSupportedCurrency(detail.original_currency) &&
    detail.original_currency.trim().toUpperCase() !== primaryCur &&
    detail.original_amount_minor != null &&
    detail.original_amount_minor > 0;

  const baseCur: SupportedCurrency = hasForeignOrig
    ? normalizeCurrency(detail.original_currency)
    : primaryCur;
  const currency: SupportedCurrency = isSupportedCurrency(p.currency)
    ? normalizeCurrency(p.currency)
    : baseCur;

  const baseAmountMinor = hasForeignOrig ? detail.original_amount_minor! : detail.amount_minor;
  const amountMinor =
    typeof p.amount_minor === 'number' && p.amount_minor > 0 ? p.amount_minor : baseAmountMinor;
  const dollars = minorToInputValue(amountMinor, currency);

  const manualRate =
    typeof p.fx_rate === 'string'
      ? p.fx_rate
      : hasForeignOrig && detail.fx_source === 'manual' && detail.fx_rate
        ? detail.fx_rate
        : '';

  const baseSplit = buildSavedSplitDraft(detail, members, primaryCur);
  const nextSplit: SplitDraftState = { ...baseSplit };
  const draftHasItems = Array.isArray(p.items) && p.items.length > 0;
  let preservedLiveItems = false;

  if (p.split_mode) {
    nextSplit.mode = p.split_mode;
  }
  if (Array.isArray(p.participants)) {
    nextSplit.participants = [...p.participants];
  }
  if (p.percents) {
    const next: Record<string, string> = { ...nextSplit.percents };
    for (const [uid, val] of Object.entries(p.percents)) {
      next[uid] = String(val);
    }
    nextSplit.percents = next;
  }
  if (p.exact_minor) {
    const next: Record<string, string> = { ...nextSplit.exacts };
    for (const [uid, val] of Object.entries(p.exact_minor)) {
      next[uid] = minorToInputValue(val, currency);
    }
    nextSplit.exacts = next;
  }
  if (p.shares) {
    const next: Record<string, string> = {};
    for (const m of members) {
      next[m.id] = '0';
    }
    for (const [uid, val] of Object.entries(p.shares)) {
      next[uid] = String(val);
    }
    nextSplit.shares = next;
  }
  if (draftHasItems) {
    nextSplit.items = p.items!.map((it, idx) => ({
      id: it.id,
      key: `draft-item-${idx}-${it.id ?? it.name}`,
      name: it.name,
      dollars: minorToInputValue(it.amount_minor, primaryCur),
      quantity: String(it.quantity ?? 1),
      assignedUserIds: Array.isArray(it.assigned_user_ids) ? [...it.assigned_user_ids] : [],
      category: it.category || undefined,
      allocationMode: it.allocation_mode === 'proportional' ? 'proportional' : 'assigned',
    }));
    nextSplit.taxDollars =
      typeof p.tax_minor === 'number' && p.tax_minor > 0
        ? minorToInputValue(p.tax_minor, primaryCur)
        : '';
    nextSplit.tipDollars =
      typeof p.tip_minor === 'number' && p.tip_minor > 0
        ? minorToInputValue(p.tip_minor, primaryCur)
        : '';
    nextSplit.includeItems = nextSplit.mode !== 'itemized';
  } else if (draft.fromOfflineSummary && !offline && (detail.items ?? []).length > 0) {
    preservedLiveItems = true;
  }

  const notices: string[] = [];
  let reviewNoticeIsConflict = false;
  const modifiedSinceDraft = Boolean(
    draft.baseUpdatedAt && detail.updated_at && draft.baseUpdatedAt !== detail.updated_at,
  );
  if (modifiedSinceDraft && !offline) {
    reviewNoticeIsConflict = true;
    notices.push(
      'This expense was modified since you saved this draft. Review your changes against the latest live values before posting.',
    );
  }
  if (preservedLiveItems) {
    reviewNoticeIsConflict = true;
    notices.push(
      'Drafted from cached summary — live line items have been preserved. Adjust items or total if they no longer match before posting.',
    );
  } else if (
    draft.fromOfflineSummary &&
    !offline &&
    draftHasItems &&
    (detail.items ?? []).length > 0
  ) {
    reviewNoticeIsConflict = true;
    notices.push(
      'This expense already has live line items. Posting draft items will replace the live item list.',
    );
  } else if (draft.fromOfflineSummary && !offline && notices.length === 0) {
    notices.push('Drafted from cached summary — full live details have been loaded for review.');
  }

  return {
    payee: p.payee !== undefined ? p.payee : (detail.payee ?? ''),
    desc: p.description !== undefined ? p.description : detail.description,
    date: p.expense_date ?? detail.expense_date,
    currency,
    manualRate,
    dollars,
    paidBy:
      p.paid_by_user_id && members.some((m) => m.id === p.paid_by_user_id)
        ? p.paid_by_user_id
        : detail.paid_by_user_id,
    category: p.category !== undefined ? p.category : detail.category || 'Other',
    icon: p.icon !== undefined ? p.icon : (detail.icon ?? ''),
    tags: Array.isArray(p.tags) ? p.tags.join(', ') : detail.tags.join(', '),
    metadataPairs:
      p.metadata !== undefined
        ? createMetadataPairsFromRecord(p.metadata)
        : createMetadataPairsFromRecord(detail.metadata),
    split: nextSplit,
    reviewNotice: notices.join(' '),
    reviewNoticeIsConflict,
  };
}

export function buildEditExpenseDraftRecord(params: {
  existingDraft?: LocalEditExpenseDraft | null;
  groupId: string;
  expense: ExpenseDetailDTO;
  currency: SupportedCurrency;
  fromOfflineSummary: boolean;
  payload: ExpenseEditFields;
  fxPending: boolean;
}): LocalEditExpenseDraft {
  const { existingDraft, groupId, expense, currency, fromOfflineSummary, payload, fxPending } =
    params;
  const now = new Date().toISOString();
  const expenseTitle = formatExpenseTitle(expense.payee, expense.description);
  const sanitizedPayload: ExpenseEditFields = { ...payload };
  // If editing from a summary fallback without explicit line items, omit items/tax/tip so live items can be reconciled online.
  if (
    fromOfflineSummary &&
    sanitizedPayload.split_mode !== 'itemized' &&
    (!sanitizedPayload.items || sanitizedPayload.items.length === 0)
  ) {
    delete sanitizedPayload.items;
    delete sanitizedPayload.tax_minor;
    delete sanitizedPayload.tip_minor;
  }
  const nextTitle = formatExpenseTitle(
    sanitizedPayload.payee ?? expense.payee,
    sanitizedPayload.description ?? expense.description,
  );
  return {
    id: existingDraft?.id ?? generateLocalDraftId(),
    kind: 'edit_expense',
    groupId,
    expenseId: expense.id,
    expenseTitle,
    baseUpdatedAt: existingDraft ? existingDraft.baseUpdatedAt : expense.updated_at || null,
    fromOfflineSummary: existingDraft ? existingDraft.fromOfflineSummary : fromOfflineSummary,
    createdAt: existingDraft?.createdAt ?? now,
    updatedAt: now,
    currency,
    summaryTitle: `Edit: ${nextTitle}`,
    summaryMeta: `${sanitizedPayload.expense_date ?? expense.expense_date}${fxPending ? ' · FX pending' : ''}`,
    amountMinor: sanitizedPayload.amount_minor ?? expense.amount_minor,
    originalAmountMinor: existingDraft?.originalAmountMinor ?? expense.amount_minor,
    fxPending: fxPending || undefined,
    payload: sanitizedPayload,
  };
}

export function buildDeleteExpenseDraftRecord(params: {
  groupId: string;
  expense: ExpenseDetailDTO;
  currency: SupportedCurrency;
  fromOfflineSummary: boolean;
}): LocalDeleteExpenseDraft {
  const { groupId, expense, currency, fromOfflineSummary } = params;
  const now = new Date().toISOString();
  const expenseTitle = formatExpenseTitle(expense.payee, expense.description);
  return {
    id: generateLocalDraftId(),
    kind: 'delete_expense',
    groupId,
    expenseId: expense.id,
    expenseTitle,
    expenseDate: expense.expense_date,
    originalAmountMinor: expense.amount_minor,
    baseUpdatedAt: expense.updated_at || null,
    fromOfflineSummary,
    createdAt: now,
    updatedAt: now,
    currency,
    summaryTitle: `Delete: ${expenseTitle}`,
    summaryMeta: expense.expense_date,
    amountMinor: expense.amount_minor,
  };
}
