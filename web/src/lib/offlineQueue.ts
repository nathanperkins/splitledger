import type { CreateExpenseInput } from '../api/client';
import { isNetworkError } from './offlineCache.ts';

export const OFFLINE_QUEUE_KEY_PREFIX = 'splitledger:offline_queue_v1:';
export const MAX_OFFLINE_QUEUE_ITEMS = 50;

export type QueuedExpenseStatus = 'pending' | 'syncing' | 'failed';

export interface QueuedExpenseSummary {
  description: string;
  payee: string;
  amountMinor: number;
  currency: string;
  date: string;
  splitMode: string;
}

export interface QueuedExpenseItem {
  id: string;
  userId: string;
  groupId: string;
  createdAt: string;
  status: QueuedExpenseStatus;
  errorMessage?: string;
  attempts: number;
  payload: CreateExpenseInput;
  fxPending?: boolean;
  summary: QueuedExpenseSummary;
}

interface StoredOfflineQueue {
  version: 1;
  userId: string;
  items: QueuedExpenseItem[];
}

const inflightUsers = new Set<string>();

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

export function offlineQueueStorageKey(userId: string): string {
  return `${OFFLINE_QUEUE_KEY_PREFIX}${encodeURIComponent(userId)}`;
}

export function generateIdempotencyKey(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID();
  }
  const bytes = new Uint8Array(16);
  if (typeof crypto !== 'undefined' && typeof crypto.getRandomValues === 'function') {
    crypto.getRandomValues(bytes);
  } else {
    for (let i = 0; i < bytes.length; i += 1) {
      bytes[i] = Math.floor(Math.random() * 256);
    }
  }
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

function computePayloadAmountMinor(payload: CreateExpenseInput): number {
  if (typeof payload.amount_minor === 'number' && payload.amount_minor > 0) {
    return payload.amount_minor;
  }
  if (Array.isArray(payload.items) && payload.items.length > 0) {
    const itemsSum = payload.items.reduce((acc, it) => {
      const amt = typeof it.amount_minor === 'number' && Number.isFinite(it.amount_minor) ? it.amount_minor : 0;
      return acc + amt;
    }, 0);
    const tax = typeof payload.tax_minor === 'number' && payload.tax_minor > 0 ? payload.tax_minor : 0;
    const tip = typeof payload.tip_minor === 'number' && payload.tip_minor > 0 ? payload.tip_minor : 0;
    return itemsSum + tax + tip;
  }
  return 0;
}

export function buildQueuedExpenseSummary(
  payload: CreateExpenseInput,
  fallbackCurrency = 'USD',
): QueuedExpenseSummary {
  return {
    description: typeof payload.description === 'string' ? payload.description.trim() : '',
    payee: typeof payload.payee === 'string' ? payload.payee.trim() : '',
    amountMinor: computePayloadAmountMinor(payload),
    currency: (typeof payload.currency === 'string' && payload.currency.trim()
      ? payload.currency.trim()
      : fallbackCurrency
    ).toUpperCase(),
    date: typeof payload.expense_date === 'string' ? payload.expense_date : '',
    splitMode:
      typeof payload.split_mode === 'string' && payload.split_mode.trim()
        ? payload.split_mode
        : 'default',
  };
}

function sanitizePayload(payload: CreateExpenseInput): CreateExpenseInput {
  // Explicitly clone JSON-safe expense fields only (never persist secrets or arbitrary properties).
  const cloned = JSON.parse(JSON.stringify(payload)) as CreateExpenseInput;
  // Receipt photo uploads are online-only for v1; strip any stale local:// refs defensively.
  delete cloned.receipt_uri;
  delete cloned.receipt_uris;
  return cloned;
}

const IDEMPOTENCY_KEY_RE = /^[A-Za-z0-9._:-]{1,128}$/;

function isValidQueuedItem(raw: unknown, expectedUserId: string): raw is QueuedExpenseItem {
  if (!raw || typeof raw !== 'object') {
    return false;
  }
  const it = raw as Partial<QueuedExpenseItem>;
  return (
    typeof it.id === 'string' &&
    IDEMPOTENCY_KEY_RE.test(it.id) &&
    it.userId === expectedUserId &&
    typeof it.groupId === 'string' &&
    it.groupId.length > 0 &&
    typeof it.createdAt === 'string' &&
    (it.status === 'pending' || it.status === 'syncing' || it.status === 'failed') &&
    typeof it.attempts === 'number' &&
    Number.isFinite(it.attempts) &&
    it.attempts >= 0 &&
    Boolean(it.payload && typeof it.payload === 'object') &&
    Boolean(it.summary && typeof it.summary === 'object')
  );
}

export function loadOfflineQueue(userId: string): QueuedExpenseItem[] {
  if (!userId) {
    return [];
  }
  const storage = safeStorage();
  if (!storage) {
    return [];
  }
  const key = offlineQueueStorageKey(userId);
  try {
    const raw = storage.getItem(key);
    if (!raw) {
      return [];
    }
    const parsed = JSON.parse(raw) as Partial<StoredOfflineQueue>;
    if (
      parsed?.version !== 1 ||
      parsed.userId !== userId ||
      !Array.isArray(parsed.items)
    ) {
      storage.removeItem(key);
      return [];
    }
    const valid: QueuedExpenseItem[] = [];
    for (const entry of parsed.items) {
      if (!isValidQueuedItem(entry, userId)) {
        continue;
      }
      // If the browser closed mid-sync, reset stuck "syncing" items back to "pending" unless a flush is live.
      const normalizedStatus =
        entry.status === 'syncing' && !inflightUsers.has(userId) ? 'pending' : entry.status;
      valid.push({
        ...entry,
        status: normalizedStatus,
      });
    }
    return valid;
  } catch {
    try {
      storage.removeItem(key);
    } catch {
      // Ignore cleanup errors.
    }
    return [];
  }
}

export function loadOfflineQueueForGroup(userId: string, groupId: string): QueuedExpenseItem[] {
  if (!userId || !groupId) {
    return [];
  }
  return loadOfflineQueue(userId).filter((item) => item.groupId === groupId);
}

export function countOfflineQueue(userId: string): number {
  return loadOfflineQueue(userId).length;
}

export function saveOfflineQueue(userId: string, items: QueuedExpenseItem[]): boolean {
  if (!userId) {
    return false;
  }
  const storage = safeStorage();
  if (!storage) {
    return false;
  }
  const key = offlineQueueStorageKey(userId);
  try {
    if (items.length === 0) {
      storage.removeItem(key);
      return true;
    }
    const payload: StoredOfflineQueue = {
      version: 1,
      userId,
      items: items.slice(0, MAX_OFFLINE_QUEUE_ITEMS),
    };
    storage.setItem(key, JSON.stringify(payload));
    return true;
  } catch {
    return false;
  }
}

export type EnqueueExpenseResult =
  | { ok: true; item: QueuedExpenseItem; items: QueuedExpenseItem[] }
  | { ok: false; error: string };

export function enqueueExpense(params: {
  userId: string;
  groupId: string;
  payload: CreateExpenseInput;
  groupCurrency?: string;
  fxPending?: boolean;
  id?: string;
}): EnqueueExpenseResult {
  const { userId, groupId, groupCurrency = 'USD', fxPending = false } = params;
  if (!userId || !groupId) {
    return { ok: false, error: 'Cannot queue expense without an active user and group.' };
  }
  const existing = loadOfflineQueue(userId);
  if (existing.length >= MAX_OFFLINE_QUEUE_ITEMS) {
    return {
      ok: false,
      error: `Offline queue is full (${MAX_OFFLINE_QUEUE_ITEMS} expenses). Reconnect and sync before adding more.`,
    };
  }
  const sanitized = sanitizePayload(params.payload);
  const item: QueuedExpenseItem = {
    id: params.id?.trim() || generateIdempotencyKey(),
    userId,
    groupId,
    createdAt: new Date().toISOString(),
    status: 'pending',
    attempts: 0,
    payload: sanitized,
    ...(fxPending ? { fxPending: true } : {}),
    summary: buildQueuedExpenseSummary(sanitized, groupCurrency),
  };
  const next = [...existing, item];
  if (!saveOfflineQueue(userId, next)) {
    return {
      ok: false,
      error: 'Could not save offline expense to device storage (storage may be full or disabled).',
    };
  }
  return { ok: true, item, items: next };
}

export function updateQueuedExpense(
  userId: string,
  itemId: string,
  patch: {
    payload?: CreateExpenseInput;
    groupCurrency?: string;
    fxPending?: boolean;
    status?: QueuedExpenseStatus;
    errorMessage?: string;
    attempts?: number;
  },
): QueuedExpenseItem[] {
  const items = loadOfflineQueue(userId);
  let changed = false;
  const next = items.map((item) => {
    if (item.id !== itemId) {
      return item;
    }
    changed = true;
    const nextPayload = patch.payload ? sanitizePayload(patch.payload) : item.payload;
    const nextFxPending =
      patch.fxPending !== undefined ? patch.fxPending : item.fxPending;
    const updated: QueuedExpenseItem = {
      ...item,
      payload: nextPayload,
      summary: patch.payload
        ? buildQueuedExpenseSummary(nextPayload, patch.groupCurrency ?? item.summary.currency)
        : item.summary,
      status: patch.status ?? item.status,
      attempts: patch.attempts ?? item.attempts,
    };
    if (nextFxPending) {
      updated.fxPending = true;
    } else {
      delete updated.fxPending;
    }
    if ('errorMessage' in patch) {
      if (patch.errorMessage) {
        updated.errorMessage = patch.errorMessage;
      } else {
        delete updated.errorMessage;
      }
    } else if (patch.status === 'pending' || patch.status === 'syncing') {
      delete updated.errorMessage;
    }
    return updated;
  });
  if (changed && !saveOfflineQueue(userId, next)) {
    return items;
  }
  return changed ? next : items;
}

export function removeQueuedExpense(userId: string, itemId: string): QueuedExpenseItem[] {
  const items = loadOfflineQueue(userId);
  const next = items.filter((item) => item.id !== itemId);
  if (next.length !== items.length) {
    if (!saveOfflineQueue(userId, next)) {
      return items;
    }
    return next;
  }
  return items;
}

export function clearUserOfflineQueue(userId: string): void {
  if (!userId) {
    return;
  }
  const storage = safeStorage();
  if (!storage) {
    return;
  }
  try {
    storage.removeItem(offlineQueueStorageKey(userId));
  } catch {
    // Ignore storage errors.
  }
}

export function clearOtherUsersOfflineQueues(activeUserId: string): void {
  const storage = safeStorage();
  if (!storage) {
    return;
  }
  const activeKey = activeUserId ? offlineQueueStorageKey(activeUserId) : '';
  const keysToRemove: string[] = [];
  try {
    for (let i = 0; i < storage.length; i += 1) {
      const k = storage.key(i);
      if (k && k.startsWith(OFFLINE_QUEUE_KEY_PREFIX) && k !== activeKey) {
        keysToRemove.push(k);
      }
    }
    for (const k of keysToRemove) {
      storage.removeItem(k);
    }
  } catch {
    // Ignore storage errors.
  }
}

function getHttpStatus(err: unknown): number | null {
  if (!err || typeof err !== 'object') {
    return null;
  }
  const s = (err as { status?: unknown }).status;
  return typeof s === 'number' ? s : null;
}

function getErrorMessage(err: unknown): string {
  if (err instanceof Error && err.message.trim()) {
    return err.message.trim();
  }
  return 'Failed to sync expense. Please review and try again.';
}

export interface FlushOfflineQueueOptions {
  userId: string;
  createExpense: (
    groupId: string,
    body: CreateExpenseInput,
    idempotencyKey: string,
  ) => Promise<unknown>;
  groupId?: string;
  onlyIds?: string[];
  retryFailed?: boolean;
  isOnline?: () => boolean;
  onUpdate?: (items: QueuedExpenseItem[]) => void;
  onItemSynced?: (item: QueuedExpenseItem) => void;
  onUnauthorized?: () => void;
}

export interface FlushOfflineQueueResult {
  skipped: boolean;
  syncedIds: string[];
  failedIds: string[];
  pausedReason?: 'offline' | 'network' | 'unauthorized' | 'server_error';
  items: QueuedExpenseItem[];
}

export function isOfflineQueueFlushing(userId: string): boolean {
  return inflightUsers.has(userId);
}

/**
 * Flush queued offline expenses strictly in FIFO order for a single user.
 * Protected by a per-user single-flight guard so concurrent triggers never double-flush.
 * - Network errors, 5xx, 429, and 401 pause the loop and leave remaining items pending.
 * - Other 4xx errors mark only that item as "failed" and continue to the next item.
 */
export async function flushOfflineQueue(
  options: FlushOfflineQueueOptions,
): Promise<FlushOfflineQueueResult> {
  const {
    userId,
    createExpense,
    groupId,
    onlyIds,
    retryFailed = false,
    isOnline = () => (typeof navigator === 'undefined' ? true : navigator.onLine !== false),
    onUpdate,
    onItemSynced,
    onUnauthorized,
  } = options;

  if (!userId) {
    return { skipped: true, syncedIds: [], failedIds: [], items: [] };
  }
  if (inflightUsers.has(userId)) {
    return {
      skipped: true,
      syncedIds: [],
      failedIds: [],
      items: loadOfflineQueue(userId),
    };
  }
  if (!isOnline()) {
    return {
      skipped: true,
      syncedIds: [],
      failedIds: [],
      pausedReason: 'offline',
      items: loadOfflineQueue(userId),
    };
  }

  const candidateIds = (() => {
    const idFilter = onlyIds ? new Set(onlyIds) : null;
    return loadOfflineQueue(userId)
      .filter((item) => {
        if (groupId && item.groupId !== groupId) {
          return false;
        }
        if (idFilter && !idFilter.has(item.id)) {
          return false;
        }
        return item.status === 'pending' || (retryFailed && item.status === 'failed');
      })
      .map((item) => item.id);
  })();

  inflightUsers.add(userId);
  const syncedIds: string[] = [];
  const failedIds: string[] = [];
  let pausedReason: FlushOfflineQueueResult['pausedReason'];
  let activeItemId: string | null = null;

  try {
    for (const itemId of candidateIds) {
      if (!isOnline()) {
        pausedReason = 'offline';
        break;
      }
      // Re-read from storage on each iteration so concurrent user edits/discards win.
      const current = loadOfflineQueue(userId).find((it) => it.id === itemId);
      if (!current) {
        continue;
      }
      if (current.status !== 'pending' && !(retryFailed && current.status === 'failed')) {
        continue;
      }

      activeItemId = itemId;
      const syncingItems = updateQueuedExpense(userId, itemId, {
        status: 'syncing',
        attempts: current.attempts + 1,
        errorMessage: undefined,
      });
      onUpdate?.(syncingItems);

      try {
        await createExpense(current.groupId, current.payload, current.id);
        const afterRemove = removeQueuedExpense(userId, itemId);
        syncedIds.push(itemId);
        onUpdate?.(afterRemove);
        onItemSynced?.(current);
      } catch (err) {
        const status = getHttpStatus(err);
        if (status === 401) {
          const pausedItems = updateQueuedExpense(userId, itemId, {
            status: 'pending',
            errorMessage: undefined,
          });
          onUpdate?.(pausedItems);
          pausedReason = 'unauthorized';
          onUnauthorized?.();
          break;
        }
        if (isNetworkError(err)) {
          const pausedItems = updateQueuedExpense(userId, itemId, {
            status: 'pending',
            errorMessage: undefined,
          });
          onUpdate?.(pausedItems);
          pausedReason = 'network';
          break;
        }
        if (status !== null && (status >= 500 || status === 429)) {
          const pausedItems = updateQueuedExpense(userId, itemId, {
            status: 'pending',
            errorMessage: getErrorMessage(err),
          });
          onUpdate?.(pausedItems);
          pausedReason = 'server_error';
          break;
        }
        // Per-item 4xx (validation, FX failure, conflict, etc.): isolate and continue FIFO.
        const failedItems = updateQueuedExpense(userId, itemId, {
          status: 'failed',
          errorMessage: getErrorMessage(err),
        });
        failedIds.push(itemId);
        onUpdate?.(failedItems);
      } finally {
        activeItemId = null;
      }
    }

    return {
      skipped: false,
      syncedIds,
      failedIds,
      ...(pausedReason ? { pausedReason } : {}),
      items: loadOfflineQueue(userId),
    };
  } finally {
    inflightUsers.delete(userId);
    if (activeItemId) {
      updateQueuedExpense(userId, activeItemId, { status: 'pending' });
    }
  }
}
