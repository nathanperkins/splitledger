import type { GroupDetailDTO, LedgerResponse, UserDTO } from '../api/client';

export const OFFLINE_SNAPSHOT_KEY = 'splitledger:offline_snapshot_v1';
const MAX_CACHED_SETTLED_ITEMS = 100;

export interface OfflineSnapshot {
  version: 1;
  savedAt: string;
  user: UserDTO;
  group: GroupDetailDTO;
  ledger: LedgerResponse;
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

export function isNetworkError(err: unknown): boolean {
  if (typeof navigator !== 'undefined' && navigator.onLine === false) {
    return true;
  }
  if (!err || typeof err !== 'object') {
    return false;
  }
  const e = err as { name?: string; status?: number; message?: string };
  // HTTP responses (ApiError) carry a numeric status and mean the server responded.
  if (typeof e.status === 'number') {
    return false;
  }
  if (e.name === 'TypeError') {
    return true;
  }
  const msg = typeof e.message === 'string' ? e.message.toLowerCase() : '';
  return (
    msg.includes('failed to fetch') ||
    msg.includes('networkerror') ||
    msg.includes('network request failed')
  );
}

const FORBIDDEN_KEYS = new Set(['__proto__', 'constructor', 'prototype']);

export function stripEmails<T>(value: T): T {
  if (Array.isArray(value)) {
    return value.map((item) => stripEmails(item)) as unknown as T;
  }
  if (value && typeof value === 'object') {
    const out: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
      if (FORBIDDEN_KEYS.has(k)) {
        continue;
      }
      out[k] = k.toLowerCase() === 'email' ? '' : stripEmails(v);
    }
    return out as T;
  }
  return value;
}

function capLedgerForCache(ledger: LedgerResponse): LedgerResponse {
  const capped =
    ledger.settled_items.length <= MAX_CACHED_SETTLED_ITEMS
      ? ledger
      : {
          ...ledger,
          settled_items: ledger.settled_items.slice(0, MAX_CACHED_SETTLED_ITEMS),
          settled_has_more: true,
        };
  return stripEmails(capped);
}

export function saveOfflineSnapshot(
  user: UserDTO,
  group: GroupDetailDTO,
  ledger: LedgerResponse,
): boolean {
  const storage = safeStorage();
  if (!storage) {
    return false;
  }
  if (!user.id || !group.id || ledger.group_id !== group.id) {
    return false;
  }
  const payload: OfflineSnapshot = {
    version: 1,
    savedAt: new Date().toISOString(),
    user: stripEmails(user),
    group: stripEmails(group),
    ledger: capLedgerForCache(ledger),
  };
  try {
    storage.setItem(OFFLINE_SNAPSHOT_KEY, JSON.stringify(payload));
    return true;
  } catch {
    return false;
  }
}

export function loadOfflineSnapshot(expectedUserId?: string | null): OfflineSnapshot | null {
  const storage = safeStorage();
  if (!storage) {
    return null;
  }
  try {
    const raw = storage.getItem(OFFLINE_SNAPSHOT_KEY);
    if (!raw) {
      return null;
    }
    const parsed = JSON.parse(raw) as Partial<OfflineSnapshot>;
    if (
      parsed?.version !== 1 ||
      typeof parsed.savedAt !== 'string' ||
      !parsed.user ||
      typeof parsed.user.id !== 'string' ||
      !parsed.group ||
      typeof parsed.group.id !== 'string' ||
      !parsed.ledger ||
      parsed.ledger.group_id !== parsed.group.id
    ) {
      storage.removeItem(OFFLINE_SNAPSHOT_KEY);
      return null;
    }
    if (expectedUserId && parsed.user.id !== expectedUserId) {
      return null;
    }
    return parsed as OfflineSnapshot;
  } catch {
    try {
      storage.removeItem(OFFLINE_SNAPSHOT_KEY);
    } catch {
      // Ignore cleanup errors.
    }
    return null;
  }
}

export function clearOfflineSnapshot(): void {
  const storage = safeStorage();
  if (!storage) {
    return;
  }
  try {
    storage.removeItem(OFFLINE_SNAPSHOT_KEY);
  } catch {
    // Ignore storage errors.
  }
}
