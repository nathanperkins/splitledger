const VENMO_HANDOFF_KEY_PREFIX = 'splitledger:venmo_handoff_v1:';
export const VENMO_HANDOFF_TTL_MS = 24 * 60 * 60 * 1000;
const MAX_FUTURE_SKEW_MS = 5 * 60 * 1000;
const MAX_ID_LEN = 128;
const MAX_NAME_LEN = 200;

export type VenmoLaunchChannel = 'app' | 'web';

export interface PendingVenmoHandoff {
  version: 1;
  userId: string;
  groupId: string;
  fromUserId: string;
  toUserId: string;
  recipientName: string;
  handle: string;
  amountMinor: number;
  currency: 'USD';
  settledDate: string;
  note: string;
  launchedVia: VenmoLaunchChannel;
  launchedAt: string;
  draftId?: string;
}

interface VenmoHandoffBalanceStatus {
  alreadySettled: boolean;
  balanceChanged: boolean;
  liveOwedMinor: number;
}

const ISO_DATE_RE = /^\d{4}-\d{2}-\d{2}$/;
const ISO_TIMESTAMP_RE = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/;
const VENMO_HANDLE_RE = /^[A-Za-z0-9_-]{1,128}$/;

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

function isBoundedNonEmptyString(val: unknown, maxLen: number): val is string {
  return typeof val === 'string' && val.trim().length > 0 && val.length <= maxLen;
}

function parseISODateValid(raw: unknown): raw is string {
  if (typeof raw !== 'string' || !ISO_DATE_RE.test(raw)) {
    return false;
  }
  const [yStr, mStr, dStr] = raw.split('-');
  const y = Number(yStr);
  const m = Number(mStr);
  const d = Number(dStr);
  const dt = new Date(Date.UTC(y, m - 1, d));
  return dt.getUTCFullYear() === y && dt.getUTCMonth() === m - 1 && dt.getUTCDate() === d;
}

function isValidHandoff(
  raw: unknown,
  expectedUserId: string,
  nowMs: number,
): raw is PendingVenmoHandoff {
  if (!raw || typeof raw !== 'object') {
    return false;
  }
  const rec = raw as Record<string, unknown>;
  if (rec.version !== 1) {
    return false;
  }
  if (rec.userId !== expectedUserId || rec.fromUserId !== expectedUserId) {
    return false;
  }
  if (
    !isBoundedNonEmptyString(rec.groupId, MAX_ID_LEN) ||
    !isBoundedNonEmptyString(rec.fromUserId, MAX_ID_LEN) ||
    !isBoundedNonEmptyString(rec.toUserId, MAX_ID_LEN) ||
    rec.fromUserId === rec.toUserId ||
    !isBoundedNonEmptyString(rec.recipientName, MAX_NAME_LEN) ||
    typeof rec.handle !== 'string' ||
    !VENMO_HANDLE_RE.test(rec.handle)
  ) {
    return false;
  }
  if (
    typeof rec.amountMinor !== 'number' ||
    !Number.isSafeInteger(rec.amountMinor) ||
    rec.amountMinor <= 0
  ) {
    return false;
  }
  if (rec.currency !== 'USD') {
    return false;
  }
  if (!parseISODateValid(rec.settledDate)) {
    return false;
  }
  if (typeof rec.note !== 'string' || rec.note.length > 200) {
    return false;
  }
  if (rec.launchedVia !== 'app' && rec.launchedVia !== 'web') {
    return false;
  }
  if (rec.draftId !== undefined && !isBoundedNonEmptyString(rec.draftId, MAX_ID_LEN)) {
    return false;
  }
  if (typeof rec.launchedAt !== 'string' || !ISO_TIMESTAMP_RE.test(rec.launchedAt)) {
    return false;
  }
  const launchedMs = Date.parse(rec.launchedAt);
  if (Number.isNaN(launchedMs)) {
    return false;
  }
  if (nowMs - launchedMs > VENMO_HANDOFF_TTL_MS) {
    return false;
  }
  if (launchedMs - nowMs > MAX_FUTURE_SKEW_MS) {
    return false;
  }
  return true;
}

export function venmoHandoffStorageKey(userId: string): string {
  return `${VENMO_HANDOFF_KEY_PREFIX}${encodeURIComponent(userId)}`;
}

function readRawHandoff(
  userId: string,
  nowMs: number,
  storage?: Storage,
): PendingVenmoHandoff | null {
  if (!userId) {
    return null;
  }
  const store = resolveStorage(storage);
  if (!store) {
    return null;
  }
  const key = venmoHandoffStorageKey(userId);
  let text: string | null;
  try {
    text = store.getItem(key);
  } catch {
    return null;
  }
  if (!text) {
    return null;
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    clearVenmoHandoff(userId, store);
    return null;
  }
  if (!isValidHandoff(parsed, userId, nowMs)) {
    clearVenmoHandoff(userId, store);
    return null;
  }
  return parsed;
}

export function loadVenmoHandoff(
  userId: string,
  opts?: { groupId?: string; nowMs?: number; storage?: Storage },
): PendingVenmoHandoff | null {
  const nowMs = opts?.nowMs ?? Date.now();
  const record = readRawHandoff(userId, nowMs, opts?.storage);
  if (!record) {
    return null;
  }
  if (opts?.groupId && record.groupId !== opts.groupId) {
    return null;
  }
  return record;
}

export function saveVenmoHandoff(handoff: PendingVenmoHandoff, storage?: Storage): boolean {
  const store = resolveStorage(storage);
  if (!store || !handoff.userId) {
    return false;
  }
  try {
    store.setItem(venmoHandoffStorageKey(handoff.userId), JSON.stringify(handoff));
    return true;
  } catch {
    return false;
  }
}

export function clearVenmoHandoff(userId: string, storage?: Storage): void {
  if (!userId) {
    return;
  }
  const store = resolveStorage(storage);
  if (!store) {
    return;
  }
  try {
    store.removeItem(venmoHandoffStorageKey(userId));
  } catch {
    // Ignore storage removal errors (e.g., restricted browser contexts).
  }
}

export function clearOtherUsersVenmoHandoffs(activeUserId: string | null, storage?: Storage): void {
  const store = resolveStorage(storage);
  if (!store) {
    return;
  }
  const keepKey = activeUserId ? venmoHandoffStorageKey(activeUserId) : null;
  try {
    const keysToRemove: string[] = [];
    for (let i = 0; i < store.length; i += 1) {
      const k = store.key(i);
      if (k && k.startsWith(VENMO_HANDOFF_KEY_PREFIX) && k !== keepKey) {
        keysToRemove.push(k);
      }
    }
    for (const k of keysToRemove) {
      store.removeItem(k);
    }
  } catch {
    // Ignore storage iteration/removal errors.
  }
}

export function clearVenmoHandoffForGroup(
  userId: string,
  groupId: string,
  storage?: Storage,
  expectedLaunchedAt?: string,
): void {
  if (!userId || !groupId) {
    return;
  }
  const store = resolveStorage(storage);
  if (!store) {
    return;
  }
  const key = venmoHandoffStorageKey(userId);
  let text: string | null;
  try {
    text = store.getItem(key);
  } catch {
    return;
  }
  if (!text) {
    return;
  }
  try {
    const parsed = JSON.parse(text) as {
      userId?: unknown;
      groupId?: unknown;
      launchedAt?: unknown;
    };
    if (
      parsed &&
      typeof parsed === 'object' &&
      parsed.userId === userId &&
      parsed.groupId === groupId &&
      (!expectedLaunchedAt || parsed.launchedAt === expectedLaunchedAt)
    ) {
      store.removeItem(key);
    }
  } catch {
    try {
      store.removeItem(key);
    } catch {
      // Ignore storage removal errors.
    }
  }
}

export function evaluateVenmoHandoffBalance(
  handoff: PendingVenmoHandoff,
  livePairBalanceMinor: number | undefined,
): VenmoHandoffBalanceStatus {
  const liveOwedMinor = Math.max(0, livePairBalanceMinor ?? 0);
  const alreadySettled = livePairBalanceMinor !== undefined && livePairBalanceMinor <= 0;
  const balanceChanged =
    livePairBalanceMinor !== undefined &&
    livePairBalanceMinor > 0 &&
    livePairBalanceMinor !== handoff.amountMinor;
  return {
    alreadySettled,
    balanceChanged,
    liveOwedMinor,
  };
}
