import type { ExpenseDetailDTO, GroupMemberDTO, LedgerResponse, RefundDTO } from '../api/client';
import { stripEmails } from './offlineCache.ts';

export const OFFLINE_EXPENSE_CACHE_KEY_PREFIX = 'splitledger:offline_expense_cache_v1:';
export const OFFLINE_EXPENSE_CACHE_VERSION = 1;
export const MAX_CACHED_EXPENSES = 30;
const QUOTA_RETRY_MAX_ENTRIES = 15;

export interface CachedExpenseEntry {
  groupId: string;
  expenseId: string;
  savedAt: string;
  detail: ExpenseDetailDTO;
}

interface StoredExpenseCache {
  version: 1;
  userId: string;
  entries: CachedExpenseEntry[];
}

function resolveStorage(storage?: Storage): Storage | null {
  if (storage) {
    return storage;
  }
  try {
    if (typeof window === 'undefined' || !window.localStorage) {
      return null;
    }
    return window.localStorage;
  } catch {
    return null;
  }
}

export function offlineExpenseCacheStorageKey(userId: string): string {
  return `${OFFLINE_EXPENSE_CACHE_KEY_PREFIX}${encodeURIComponent(userId)}`;
}

function isValidEntry(raw: unknown): raw is CachedExpenseEntry {
  if (!raw || typeof raw !== 'object') {
    return false;
  }
  const obj = raw as Partial<CachedExpenseEntry>;
  return (
    typeof obj.groupId === 'string' &&
    obj.groupId.length > 0 &&
    typeof obj.expenseId === 'string' &&
    obj.expenseId.length > 0 &&
    typeof obj.savedAt === 'string' &&
    Boolean(obj.detail && typeof obj.detail === 'object' && obj.detail.id === obj.expenseId)
  );
}

function loadEntries(userId: string, storage?: Storage): CachedExpenseEntry[] {
  if (!userId) {
    return [];
  }
  const store = resolveStorage(storage);
  if (!store) {
    return [];
  }
  const key = offlineExpenseCacheStorageKey(userId);
  try {
    const raw = store.getItem(key);
    if (!raw) {
      return [];
    }
    const parsed = JSON.parse(raw) as Partial<StoredExpenseCache>;
    if (
      parsed?.version !== OFFLINE_EXPENSE_CACHE_VERSION ||
      parsed.userId !== userId ||
      !Array.isArray(parsed.entries)
    ) {
      store.removeItem(key);
      return [];
    }
    return parsed.entries.filter(isValidEntry);
  } catch {
    try {
      store.removeItem(key);
    } catch {
      // Ignore cleanup errors.
    }
    return [];
  }
}

function writeEntries(userId: string, entries: CachedExpenseEntry[], storage?: Storage): boolean {
  const store = resolveStorage(storage);
  if (!store) {
    return false;
  }
  const key = offlineExpenseCacheStorageKey(userId);
  const payload: StoredExpenseCache = {
    version: OFFLINE_EXPENSE_CACHE_VERSION,
    userId,
    entries,
  };
  try {
    if (entries.length === 0) {
      store.removeItem(key);
      return true;
    }
    store.setItem(key, JSON.stringify(payload));
    return true;
  } catch {
    return false;
  }
}

export function saveOfflineExpenseDetail(
  userId: string,
  groupId: string,
  detail: ExpenseDetailDTO,
  storage?: Storage,
): boolean {
  if (!userId || !groupId || !detail?.id) {
    return false;
  }
  const existing = loadEntries(userId, storage).filter(
    (entry) => !(entry.groupId === groupId && entry.expenseId === detail.id),
  );
  const sanitizedDetail = stripEmails(JSON.parse(JSON.stringify(detail)) as ExpenseDetailDTO);
  const nextEntry: CachedExpenseEntry = {
    groupId,
    expenseId: detail.id,
    savedAt: new Date().toISOString(),
    detail: sanitizedDetail,
  };
  const updated = [...existing, nextEntry];
  const capped = updated.slice(-MAX_CACHED_EXPENSES);
  if (writeEntries(userId, capped, storage)) {
    return true;
  }
  // Retry with a smaller LRU window if device storage quota was hit.
  return writeEntries(userId, updated.slice(-QUOTA_RETRY_MAX_ENTRIES), storage);
}

export function loadOfflineExpenseDetail(
  userId: string,
  groupId: string,
  expenseId: string,
  storage?: Storage,
): { detail: ExpenseDetailDTO; savedAt: string } | null {
  if (!userId || !groupId || !expenseId) {
    return null;
  }
  const entries = loadEntries(userId, storage);
  const idx = entries.findIndex(
    (entry) => entry.groupId === groupId && entry.expenseId === expenseId,
  );
  if (idx < 0) {
    return null;
  }
  const found = entries[idx]!;
  // Touch LRU ordering when read if not already most-recent.
  if (idx !== entries.length - 1) {
    const reordered = [...entries.slice(0, idx), ...entries.slice(idx + 1), found];
    writeEntries(userId, reordered, storage);
  }
  return { detail: found.detail, savedAt: found.savedAt };
}

export function removeOfflineExpenseDetail(
  userId: string,
  groupId: string,
  expenseId: string,
  storage?: Storage,
): void {
  if (!userId || !groupId || !expenseId) {
    return;
  }
  const existing = loadEntries(userId, storage);
  const next = existing.filter(
    (entry) => !(entry.groupId === groupId && entry.expenseId === expenseId),
  );
  if (next.length !== existing.length) {
    writeEntries(userId, next, storage);
  }
}

export function clearUserOfflineExpenseCache(userId: string, storage?: Storage): void {
  if (!userId) {
    return;
  }
  const store = resolveStorage(storage);
  if (!store) {
    return;
  }
  try {
    store.removeItem(offlineExpenseCacheStorageKey(userId));
  } catch {
    // Ignore storage errors.
  }
}

export function clearOtherUsersOfflineExpenseCaches(
  activeUserId: string | null,
  storage?: Storage,
): void {
  const store = resolveStorage(storage);
  if (!store) {
    return;
  }
  const activeKey = activeUserId ? offlineExpenseCacheStorageKey(activeUserId) : '';
  const toRemove: string[] = [];
  try {
    for (let i = 0; i < store.length; i += 1) {
      const k = store.key(i);
      if (k && k.startsWith(OFFLINE_EXPENSE_CACHE_KEY_PREFIX) && k !== activeKey) {
        toRemove.push(k);
      }
    }
    for (const k of toRemove) {
      store.removeItem(k);
    }
  } catch {
    // Ignore storage errors.
  }
}

const VALID_SPLIT_MODES = new Set<ExpenseDetailDTO['split_mode']>([
  'equal',
  'exact',
  'percent',
  'shares',
  'itemized',
  'personal',
]);

function normalizeSplitMode(raw: string | undefined): ExpenseDetailDTO['split_mode'] {
  if (raw && VALID_SPLIT_MODES.has(raw as ExpenseDetailDTO['split_mode'])) {
    return raw as ExpenseDetailDTO['split_mode'];
  }
  return 'equal';
}

export function synthesizeOfflineExpenseDetail(
  groupId: string,
  expenseId: string,
  ledger: LedgerResponse,
  members: GroupMemberDTO[],
  groupCurrency: string,
  currentUserId?: string | null,
): ExpenseDetailDTO | null {
  const openMatch = (ledger.open_expenses ?? []).find((e) => e.id === expenseId);
  const matchingRefunds: RefundDTO[] = (ledger.open_refunds ?? []).filter(
    (r) => r.expense_id === expenseId && !r.deleted_at,
  );
  if (openMatch) {
    const splits = openMatch.splits ?? [];
    const callerIsParticipant = currentUserId
      ? openMatch.paid_by_user_id === currentUserId ||
        splits.some((s) => s.user_id === currentUserId)
      : openMatch.caller_involved;
    return stripEmails({
      id: openMatch.id,
      group_id: groupId,
      payee: openMatch.payee,
      description: openMatch.description,
      amount_minor: openMatch.amount_minor,
      currency: openMatch.currency || groupCurrency,
      original_amount_minor: openMatch.original_amount_minor,
      original_currency: openMatch.original_currency,
      fx_rate: openMatch.fx_rate,
      fx_rate_date: openMatch.fx_rate_date,
      fx_source: openMatch.fx_source,
      paid_by_user_id: openMatch.paid_by_user_id,
      paid_by_name: openMatch.paid_by_name,
      expense_date: openMatch.expense_date,
      split_mode: normalizeSplitMode(openMatch.split_mode),
      category: openMatch.category,
      category_breakdown: openMatch.category_breakdown ?? [],
      icon: openMatch.icon,
      tags: openMatch.tags ?? [],
      metadata: openMatch.metadata ?? {},
      tax_minor: 0,
      tip_minor: 0,
      splits,
      items: [],
      refundable_items: [],
      refunds: matchingRefunds,
      comments: [],
      reactions: openMatch.reactions ?? [],
      receipt_attachments: [],
      adjustments: [],
      history: [],
      settlement_status: 'open',
      caller_is_participant: callerIsParticipant,
      created_by: openMatch.paid_by_user_id,
      created_at: openMatch.created_at,
      updated_at: openMatch.updated_at,
      user_net_minor: openMatch.user_net_minor,
    });
  }

  const settledMatch = (ledger.settled_items ?? []).find((e) => e.expense_id === expenseId);
  if (settledMatch) {
    const memberNames = new Map(members.map((m) => [m.id, m.name]));
    const splitEntries: NonNullable<ExpenseDetailDTO['splits']> = Object.entries(
      settledMatch.splits ?? {},
    ).map(([uid, owedMinor]) => ({
      user_id: uid,
      user_name: memberNames.get(uid) ?? uid,
      owed_minor: owedMinor,
      share_value: 0,
    }));
    return stripEmails({
      id: settledMatch.expense_id,
      group_id: groupId,
      payee: settledMatch.payee,
      description: settledMatch.description,
      amount_minor: settledMatch.total_minor,
      currency: groupCurrency,
      paid_by_user_id: settledMatch.paid_by_user_id,
      paid_by_name: settledMatch.paid_by_name,
      expense_date: settledMatch.expense_date,
      split_mode: normalizeSplitMode(settledMatch.split_mode),
      category: settledMatch.category,
      category_breakdown: settledMatch.category_breakdown ?? [],
      icon: settledMatch.icon,
      tags: settledMatch.tags ?? [],
      metadata: {},
      tax_minor: 0,
      tip_minor: 0,
      splits: splitEntries,
      items: [],
      refundable_items: [],
      refunds: matchingRefunds,
      comments: [],
      reactions: settledMatch.reactions ?? [],
      receipt_attachments: [],
      adjustments: [],
      history: [],
      settlement_status: 'settled',
      caller_is_participant: settledMatch.caller_involved,
      created_by: settledMatch.paid_by_user_id,
      created_at: settledMatch.created_at,
      updated_at: '',
      user_net_minor: settledMatch.user_net_minor,
    });
  }

  return null;
}
