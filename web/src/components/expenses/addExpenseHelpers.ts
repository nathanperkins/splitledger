import type {
  EditPreviewResponse,
  ExpenseDetailDTO,
  ExpenseEditFields,
  GroupDetailDTO,
} from '../../api/client';
import {
  formatMinor,
  minorToInputValue,
  normalizeCurrency,
  type SupportedCurrency,
} from '../../lib/money';
import type { QueuedExpenseItem } from '../../lib/offlineQueue';
import {
  formatFrequencyPhrase,
  validateCustomIntervalCount,
  type RecurringFrequency,
  type RecurringIntervalUnit,
} from '../../lib/recurring';
import type { ReplacePreviewValues } from './DuplicateWarningBanner';
import { serializeMetadataPairs, type MetadataPairRow } from './MetadataPairsEditor';
import {
  createInitialSplitDraft,
  serializeSplitDraft,
  type SplitDraftState,
  type SplitMode,
} from './SplitEditor';
import { parseTagsText } from './TagsAutocompleteInput';

export interface ReplaceState {
  existing: ExpenseDetailDTO;
  patchBody: ExpenseEditFields;
  incoming: ReplacePreviewValues;
  preview: EditPreviewResponse | null;
  previewError: string;
  submitError: string;
}

export interface AddExpenseFormSnapshotValues {
  payee: string;
  description: string;
  icon: string;
  iconTouched: boolean;
  category: string;
  tagsText: string;
  tagsTouched: boolean;
  expenseDate: string;
  currency: SupportedCurrency;
  manualRate: string;
  fetchRateOnSync: boolean;
  amountDollars: string;
  paidBy: string;
  overrideSplit: boolean;
  splitDraft: SplitDraftState;
  comment: string;
  metadataPairs: MetadataPairRow[];
  repeatMonthly: boolean;
  repeatFrequency: RecurringFrequency;
  repeatIntervalCount: string;
  repeatIntervalUnit: RecurringIntervalUnit;
}

export function buildDefaultSplitDraft(group: GroupDetailDTO): SplitDraftState {
  const mode = (group.default_split_mode || 'equal') as SplitMode;
  return createInitialSplitDraft(group.members, mode, {
    participants: group.default_split_config.participants,
    percents: group.default_split_config.percents,
    shares: group.default_split_config.shares,
    currency: normalizeCurrency(group.currency),
  });
}

export function buildSplitDraftFromQueuedPayload(
  item: Pick<QueuedExpenseItem, 'payload' | 'fxPending'>,
  group: GroupDetailDTO,
  groupCurrency: SupportedCurrency,
): { overrideSplit: boolean; splitDraft: SplitDraftState } {
  const payload = item.payload;
  const itemCurrency = normalizeCurrency(payload.currency ?? groupCurrency);
  const exactCurrency = item.fxPending ? itemCurrency : groupCurrency;
  const hasExplicitMode = Boolean(payload.split_mode);
  const rawMode = (payload.split_mode ?? group.default_split_mode ?? 'equal') as SplitMode;
  const base = createInitialSplitDraft(group.members, rawMode, {
    participants: group.default_split_config.participants,
    percents: group.default_split_config.percents,
    shares: group.default_split_config.shares,
    currency: groupCurrency,
  });

  if (Array.isArray(payload.participants)) {
    base.participants = [...payload.participants];
  }
  if (payload.percents) {
    const next: Record<string, string> = { ...base.percents };
    for (const [uid, val] of Object.entries(payload.percents)) {
      next[uid] = String(val);
    }
    base.percents = next;
  }
  if (payload.exact_minor) {
    const next: Record<string, string> = { ...base.exacts };
    for (const [uid, val] of Object.entries(payload.exact_minor)) {
      next[uid] = minorToInputValue(val, exactCurrency);
    }
    base.exacts = next;
  }
  if (payload.shares) {
    const next: Record<string, string> = {};
    for (const m of group.members) {
      next[m.id] = '0';
    }
    for (const [uid, val] of Object.entries(payload.shares)) {
      next[uid] = String(val);
    }
    base.shares = next;
  }
  if (Array.isArray(payload.items) && payload.items.length > 0) {
    base.items = payload.items.map((it, idx) => ({
      id: it.id,
      key: `queued-item-${idx}-${it.id ?? it.name}`,
      name: it.name,
      dollars: minorToInputValue(it.amount_minor, groupCurrency),
      quantity: String(it.quantity ?? 1),
      assignedUserIds: Array.isArray(it.assigned_user_ids) ? [...it.assigned_user_ids] : [],
      category: it.category || undefined,
      allocationMode: it.allocation_mode === 'proportional' ? 'proportional' : 'assigned',
    }));
    base.taxDollars =
      typeof payload.tax_minor === 'number' && payload.tax_minor > 0
        ? minorToInputValue(payload.tax_minor, groupCurrency)
        : '';
    base.tipDollars =
      typeof payload.tip_minor === 'number' && payload.tip_minor > 0
        ? minorToInputValue(payload.tip_minor, groupCurrency)
        : '';
    base.includeItems = rawMode !== 'itemized';
  }
  return { overrideSplit: hasExplicitMode, splitDraft: base };
}

export function isHiddenFieldError(message: string): boolean {
  return /(?:^|[^a-z0-9])(?:currency|exchange rate|fx|fx_rate(?:_date)?|icon|emoji|tags?|split|percents?|shares?|exact|itemized|items?|tax|tip|tax_minor|tip_minor|amount_minor|assignees?|comment|metadata|repeat|repeat_monthly|recurring|recurring_frequency|frequency|interval_(?:count|unit))(?:$|[^a-z0-9])/i.test(
    message,
  );
}

export function serializeAddExpenseForm(vals: AddExpenseFormSnapshotValues): string {
  return JSON.stringify({
    payee: vals.payee,
    description: vals.description,
    icon: vals.iconTouched ? vals.icon : '',
    category: vals.category,
    tagsText: vals.tagsTouched ? vals.tagsText : '',
    expenseDate: vals.expenseDate,
    currency: vals.currency,
    manualRate: vals.manualRate,
    fetchRateOnSync: vals.fetchRateOnSync,
    amountDollars: vals.amountDollars,
    paidBy: vals.paidBy,
    overrideSplit: vals.overrideSplit,
    split: vals.overrideSplit
      ? serializeSplitDraft(vals.splitDraft)
      : vals.splitDraft.includeItems
        ? JSON.stringify({
            includeItems: true,
            items: vals.splitDraft.items.map((it) => ({
              name: it.name,
              dollars: it.dollars,
              quantity: it.quantity,
              category: (it.category ?? '').trim(),
              allocationMode: it.allocationMode ?? 'assigned',
            })),
            taxDollars: vals.splitDraft.taxDollars.trim(),
            tipDollars: vals.splitDraft.tipDollars.trim(),
          })
        : '',
    comment: vals.comment,
    metadata: serializeMetadataPairs(vals.metadataPairs),
    repeatMonthly: vals.repeatMonthly,
    repeatFrequency: vals.repeatMonthly ? vals.repeatFrequency : '',
    repeatIntervalCount:
      vals.repeatMonthly && vals.repeatFrequency === 'custom' ? vals.repeatIntervalCount : '',
    repeatIntervalUnit:
      vals.repeatMonthly && vals.repeatFrequency === 'custom' ? vals.repeatIntervalUnit : '',
  });
}

export function validateForeignRateError(params: {
  isForeign: boolean;
  hasManualRate: boolean;
  manualRateValid: boolean;
  isForeignPendingFx: boolean;
  activeRate: string | null;
  readOnlyOffline: boolean;
  editingQueuedItem: QueuedExpenseItem | null;
  fxError: string | null;
  inputAmountMinor: number | null;
  convertedCanonicalMinor: number | null;
  groupCurrency: SupportedCurrency;
}): string | null {
  const {
    isForeign,
    hasManualRate,
    manualRateValid,
    isForeignPendingFx,
    activeRate,
    readOnlyOffline,
    editingQueuedItem,
    fxError,
    inputAmountMinor,
    convertedCanonicalMinor,
    groupCurrency,
  } = params;
  if (!isForeign) {
    return null;
  }
  if (hasManualRate && !manualRateValid) {
    return 'Enter a valid positive decimal exchange rate.';
  }
  if (isForeignPendingFx) {
    return null;
  }
  if (!activeRate) {
    if (readOnlyOffline || editingQueuedItem) {
      return 'Enter a manual exchange rate or enable "Fetch exchange rate on sync".';
    }
    return fxError
      ? 'Exchange rate lookup failed — enter a manual rate override to continue.'
      : 'Waiting for exchange rate lookup. Please wait or enter a manual rate override.';
  }
  if (
    inputAmountMinor !== null &&
    inputAmountMinor > 0 &&
    (convertedCanonicalMinor === null || convertedCanonicalMinor <= 0)
  ) {
    return `Converted amount rounds to ${formatMinor(0, groupCurrency)} and cannot be saved.`;
  }
  return null;
}

export function buildMoreOptionsSummary(params: {
  isForeign: boolean;
  currency: SupportedCurrency;
  icon: string;
  tagsText: string;
  overrideSplit: boolean;
  isItemized: boolean;
  splitDraft: SplitDraftState;
  comment: string;
  metadataPairs: MetadataPairRow[];
  repeatMonthly: boolean;
  repeatFrequency: RecurringFrequency;
  repeatIntervalCount: string;
  repeatIntervalUnit: RecurringIntervalUnit;
}): string {
  const activeTags = parseTagsText(params.tagsText);
  const filledMetaCount = params.metadataPairs.filter(
    (row) => row.key.trim() !== '' || row.value.trim() !== '',
  ).length;
  const moreOptionsSummaryItems: string[] = [];
  if (params.isForeign) {
    moreOptionsSummaryItems.push(params.currency);
  }
  if (params.icon.trim() !== '') {
    moreOptionsSummaryItems.push(params.icon.trim());
  }
  if (activeTags.length > 0) {
    moreOptionsSummaryItems.push(
      `${activeTags.length} ${activeTags.length === 1 ? 'tag' : 'tags'}`,
    );
  }
  if (params.overrideSplit) {
    moreOptionsSummaryItems.push(params.isItemized ? 'itemized split' : 'custom split');
  }
  if (!params.isItemized && params.splitDraft.includeItems && params.splitDraft.items.length > 0) {
    moreOptionsSummaryItems.push(
      `${params.splitDraft.items.length} ${params.splitDraft.items.length === 1 ? 'item' : 'items'}`,
    );
  }
  if (params.comment.trim() !== '') {
    moreOptionsSummaryItems.push('comment');
  }
  if (filledMetaCount > 0) {
    moreOptionsSummaryItems.push(`${filledMetaCount} meta`);
  }
  if (!params.isItemized && !params.isForeign && params.repeatMonthly) {
    if (params.repeatFrequency === 'custom') {
      const validCount = validateCustomIntervalCount(
        params.repeatIntervalCount,
        params.repeatIntervalUnit,
      ).value;
      moreOptionsSummaryItems.push(
        validCount === null
          ? 'repeats custom'
          : `repeats ${formatFrequencyPhrase('custom', validCount, params.repeatIntervalUnit)}`,
      );
    } else {
      moreOptionsSummaryItems.push(`repeats ${formatFrequencyPhrase(params.repeatFrequency)}`);
    }
  }
  return moreOptionsSummaryItems.join(' · ');
}

export function formatAddExpenseSubmitLabel(params: {
  editingQueuedItem: boolean;
  editingLocalDraft: boolean;
  readOnlyOffline: boolean;
  submitting: boolean;
  reviewing: boolean;
  checkingDuplicates: boolean;
  hasMatches: boolean;
}): string {
  if (params.editingQueuedItem) {
    return params.readOnlyOffline ? 'Save Changes' : 'Save & Sync';
  }
  if (params.editingLocalDraft) {
    if (params.readOnlyOffline) return 'Update Draft';
    if (params.submitting) {
      return params.reviewing ? 'Reviewing…' : params.checkingDuplicates ? 'Checking…' : 'Posting…';
    }
    return 'Post Expense';
  }
  if (params.readOnlyOffline) return 'Save Offline';
  if (params.submitting) {
    return params.reviewing ? 'Reviewing…' : params.checkingDuplicates ? 'Checking…' : 'Adding…';
  }
  return params.hasMatches ? 'Add Anyway' : 'Add Expense';
}
