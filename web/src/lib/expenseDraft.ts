import type { MetadataPairRow } from '../components/expenses/MetadataPairsEditor';
import type { SplitDraftState } from '../components/expenses/SplitEditor';
import type { SupportedCurrency } from './money';
import type { RecurringFrequency, RecurringIntervalUnit } from './recurring';

export const EXPENSE_DRAFT_KEY_PREFIX = 'splitledger:expense_draft_v1:';

export interface ExpenseDraftPayload {
  version: 1;
  savedAt: string;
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
  amountDollars: string;
  paidBy: string;
  overrideSplit: boolean;
  splitDraft: SplitDraftState;
  comment: string;
  metadataPairs: MetadataPairRow[];
  repeatMonthly: boolean;
  repeatFrequency: RecurringFrequency;
  repeatIntervalCount?: string;
  repeatIntervalUnit?: RecurringIntervalUnit;
  moreOptionsOpen: boolean;
}

function safeStorage(): Storage | null {
  try {
    if (typeof window === 'undefined' || !window.localStorage) {
      return null;
    }
    return window.localStorage;
  } catch {
    return null;
  }
}

export function expenseDraftStorageKey(userId: string, groupId: string): string {
  return `${EXPENSE_DRAFT_KEY_PREFIX}${encodeURIComponent(userId)}:${encodeURIComponent(groupId)}`;
}

export function hasMeaningfulExpenseDraft(draft: Partial<ExpenseDraftPayload>): boolean {
  if (
    (draft.payee ?? '').trim() !== '' ||
    (draft.description ?? '').trim() !== '' ||
    (draft.amountDollars ?? '').trim() !== '' ||
    (draft.category ?? '').trim() !== '' ||
    (draft.comment ?? '').trim() !== '' ||
    (draft.manualRate ?? '').trim() !== '' ||
    Boolean(draft.overrideSplit) ||
    Boolean(draft.repeatMonthly)
  ) {
    return true;
  }
  if (draft.iconTouched && (draft.icon ?? '').trim() !== '') {
    return true;
  }
  if (draft.tagsTouched && (draft.tagsText ?? '').trim() !== '') {
    return true;
  }
  if (
    Array.isArray(draft.metadataPairs) &&
    draft.metadataPairs.some((p) => (p?.key ?? '').trim() !== '' || (p?.value ?? '').trim() !== '')
  ) {
    return true;
  }
  if (
    draft.splitDraft?.includeItems &&
    Array.isArray(draft.splitDraft.items) &&
    draft.splitDraft.items.length > 0
  ) {
    return true;
  }
  return false;
}

export function saveExpenseDraft(
  userId: string,
  groupId: string,
  draft: Omit<ExpenseDraftPayload, 'version' | 'savedAt'>,
): boolean {
  const storage = safeStorage();
  if (!storage || !userId || !groupId) {
    return false;
  }
  if (!hasMeaningfulExpenseDraft(draft)) {
    clearExpenseDraft(userId, groupId);
    return false;
  }
  const payload: ExpenseDraftPayload = {
    version: 1,
    savedAt: new Date().toISOString(),
    ...draft,
  };
  try {
    storage.setItem(expenseDraftStorageKey(userId, groupId), JSON.stringify(payload));
    return true;
  } catch {
    return false;
  }
}

export function loadExpenseDraft(userId: string, groupId: string): ExpenseDraftPayload | null {
  const storage = safeStorage();
  if (!storage || !userId || !groupId) {
    return null;
  }
  const key = expenseDraftStorageKey(userId, groupId);
  try {
    const raw = storage.getItem(key);
    if (!raw) {
      return null;
    }
    const parsed = JSON.parse(raw) as Partial<ExpenseDraftPayload>;
    const validStrings =
      typeof parsed?.payee === 'string' &&
      typeof parsed.description === 'string' &&
      typeof parsed.icon === 'string' &&
      typeof parsed.category === 'string' &&
      typeof parsed.tagsText === 'string' &&
      typeof parsed.expenseDate === 'string' &&
      typeof parsed.currency === 'string' &&
      typeof parsed.manualRate === 'string' &&
      typeof parsed.amountDollars === 'string' &&
      typeof parsed.paidBy === 'string' &&
      typeof parsed.comment === 'string';
    const validBools =
      typeof parsed?.iconTouched === 'boolean' &&
      typeof parsed.tagsTouched === 'boolean' &&
      typeof parsed.overrideSplit === 'boolean' &&
      typeof parsed.repeatMonthly === 'boolean' &&
      typeof parsed.moreOptionsOpen === 'boolean';
    const validSavedAt =
      typeof parsed?.savedAt === 'string' && Number.isFinite(Date.parse(parsed.savedAt));
    if (
      parsed?.version !== 1 ||
      !validSavedAt ||
      !validStrings ||
      !validBools ||
      !Array.isArray(parsed.metadataPairs) ||
      !parsed.splitDraft ||
      typeof parsed.splitDraft !== 'object'
    ) {
      storage.removeItem(key);
      return null;
    }
    if (!hasMeaningfulExpenseDraft(parsed)) {
      storage.removeItem(key);
      return null;
    }
    return parsed as ExpenseDraftPayload;
  } catch {
    try {
      storage.removeItem(key);
    } catch {
      // Ignore cleanup errors.
    }
    return null;
  }
}

export function clearExpenseDraft(userId: string, groupId: string): void {
  const storage = safeStorage();
  if (!storage || !userId || !groupId) {
    return;
  }
  try {
    storage.removeItem(expenseDraftStorageKey(userId, groupId));
  } catch {
    // Ignore storage errors.
  }
}

export function clearAllExpenseDrafts(): void {
  const storage = safeStorage();
  if (!storage) {
    return;
  }
  try {
    const toDelete: string[] = [];
    for (let i = 0; i < storage.length; i += 1) {
      const k = storage.key(i);
      if (k && k.startsWith(EXPENSE_DRAFT_KEY_PREFIX)) {
        toDelete.push(k);
      }
    }
    for (const k of toDelete) {
      storage.removeItem(k);
    }
  } catch {
    // Ignore storage errors.
  }
}
