import type {
  CreateExpenseInput,
  CreateRefundInput,
  CreateSettlementInput,
  ExpenseEditFields,
} from '../api/client';
import { stripEmails } from './offlineCache.ts';

export const LOCAL_DRAFTS_KEY_PREFIX = 'splitledger:local_drafts_v1:';
export const LOCAL_DRAFTS_VERSION = 1;
export const MAX_LOCAL_DRAFTS = 50;

export type LocalDraftKind =
  | 'expense'
  | 'settlement'
  | 'refund'
  | 'edit_expense'
  | 'delete_expense';

interface LocalDraftBase {
  id: string;
  groupId: string;
  createdAt: string;
  updatedAt: string;
  currency: string;
  summaryTitle: string;
  summaryMeta?: string;
  amountMinor?: number;
}

export interface LocalExpenseDraft extends LocalDraftBase {
  kind: 'expense';
  payload: CreateExpenseInput;
  fxPending?: boolean;
}

export interface LocalSettlementDraft extends LocalDraftBase {
  kind: 'settlement';
  payload: CreateSettlementInput;
  fxPending?: boolean;
  fromUserName: string;
  toUserName: string;
  baseBalanceMinor?: number;
  baseSnapshotSavedAt?: string | null;
}

export interface LocalRefundDraft extends LocalDraftBase {
  kind: 'refund';
  expenseId: string;
  expenseTitle: string;
  baseUpdatedAt: string | null;
  baseRemainingRefundableMinor: number;
  fromOfflineSummary: boolean;
  payload: CreateRefundInput;
}

export interface LocalEditExpenseDraft extends LocalDraftBase {
  kind: 'edit_expense';
  expenseId: string;
  expenseTitle: string;
  baseUpdatedAt: string | null;
  fromOfflineSummary: boolean;
  payload: ExpenseEditFields;
  fxPending?: boolean;
  originalAmountMinor?: number;
}

export interface LocalDeleteExpenseDraft extends LocalDraftBase {
  kind: 'delete_expense';
  expenseId: string;
  expenseTitle: string;
  expenseDate: string;
  originalAmountMinor: number;
  baseUpdatedAt: string | null;
  fromOfflineSummary: boolean;
}

export type LocalDraftItem =
  | LocalExpenseDraft
  | LocalSettlementDraft
  | LocalRefundDraft
  | LocalEditExpenseDraft
  | LocalDeleteExpenseDraft;

interface StoredLocalDrafts {
  version: 1;
  userId: string;
  items: LocalDraftItem[];
}

export type UpsertLocalDraftResult =
  | { ok: true; items: LocalDraftItem[]; saved: LocalDraftItem }
  | { ok: false; error: string };

const DRAFT_ID_RE = /^[A-Za-z0-9._:-]{1,128}$/;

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

export function localDraftsStorageKey(userId: string): string {
  return `${LOCAL_DRAFTS_KEY_PREFIX}${encodeURIComponent(userId)}`;
}

export function generateLocalDraftId(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return `draft_${crypto.randomUUID()}`;
  }
  const bytes = new Uint8Array(12);
  if (typeof crypto !== 'undefined' && typeof crypto.getRandomValues === 'function') {
    crypto.getRandomValues(bytes);
  } else {
    for (let i = 0; i < bytes.length; i += 1) {
      bytes[i] = Math.floor(Math.random() * 256);
    }
  }
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
  return `draft_${hex}`;
}

function stripReceiptUris<T>(value: T): T {
  if (Array.isArray(value)) {
    return value.map((item) => stripReceiptUris(item)) as unknown as T;
  }
  if (value && typeof value === 'object') {
    const out: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
      if (k === 'receipt_uri' || k === 'receipt_uris') {
        continue;
      }
      out[k] = stripReceiptUris(v);
    }
    return out as T;
  }
  return value;
}

function sanitizeJson<T>(value: T): T {
  const cloned = JSON.parse(JSON.stringify(value)) as T;
  return stripReceiptUris(stripEmails(cloned));
}

function sanitizeDraft(draft: LocalDraftItem): LocalDraftItem {
  return sanitizeJson(draft);
}

function isPlainObject(v: unknown): v is Record<string, unknown> {
  return Boolean(v && typeof v === 'object' && !Array.isArray(v));
}

function isValidBase(raw: Record<string, unknown>): boolean {
  return (
    typeof raw.id === 'string' &&
    DRAFT_ID_RE.test(raw.id) &&
    typeof raw.groupId === 'string' &&
    raw.groupId.length > 0 &&
    typeof raw.createdAt === 'string' &&
    typeof raw.updatedAt === 'string' &&
    typeof raw.currency === 'string' &&
    raw.currency.length > 0 &&
    typeof raw.summaryTitle === 'string' &&
    (raw.amountMinor === undefined ||
      (typeof raw.amountMinor === 'number' && Number.isFinite(raw.amountMinor)))
  );
}

function isValidLocalDraft(raw: unknown): raw is LocalDraftItem {
  if (!isPlainObject(raw) || !isValidBase(raw)) {
    return false;
  }
  const obj = raw;
  switch (obj.kind) {
    case 'expense':
      return isPlainObject(obj.payload);
    case 'settlement':
      return (
        isPlainObject(obj.payload) &&
        typeof obj.fromUserName === 'string' &&
        typeof obj.toUserName === 'string'
      );
    case 'refund':
      return (
        isPlainObject(obj.payload) &&
        typeof obj.expenseId === 'string' &&
        obj.expenseId.length > 0 &&
        typeof obj.expenseTitle === 'string' &&
        (obj.baseUpdatedAt === null || typeof obj.baseUpdatedAt === 'string') &&
        typeof obj.baseRemainingRefundableMinor === 'number' &&
        Number.isFinite(obj.baseRemainingRefundableMinor) &&
        typeof obj.fromOfflineSummary === 'boolean'
      );
    case 'edit_expense':
      return (
        isPlainObject(obj.payload) &&
        typeof obj.expenseId === 'string' &&
        obj.expenseId.length > 0 &&
        typeof obj.expenseTitle === 'string' &&
        (obj.baseUpdatedAt === null || typeof obj.baseUpdatedAt === 'string') &&
        typeof obj.fromOfflineSummary === 'boolean'
      );
    case 'delete_expense':
      return (
        typeof obj.expenseId === 'string' &&
        obj.expenseId.length > 0 &&
        typeof obj.expenseTitle === 'string' &&
        typeof obj.expenseDate === 'string' &&
        typeof obj.originalAmountMinor === 'number' &&
        Number.isFinite(obj.originalAmountMinor) &&
        (obj.baseUpdatedAt === null || typeof obj.baseUpdatedAt === 'string') &&
        typeof obj.fromOfflineSummary === 'boolean'
      );
    default:
      return false;
  }
}

export function loadLocalDrafts(userId: string, storage?: Storage): LocalDraftItem[] {
  if (!userId) {
    return [];
  }
  const store = resolveStorage(storage);
  if (!store) {
    return [];
  }
  const key = localDraftsStorageKey(userId);
  try {
    const raw = store.getItem(key);
    if (!raw) {
      return [];
    }
    const parsed = JSON.parse(raw) as Partial<StoredLocalDrafts>;
    if (
      parsed?.version !== LOCAL_DRAFTS_VERSION ||
      parsed.userId !== userId ||
      !Array.isArray(parsed.items)
    ) {
      store.removeItem(key);
      return [];
    }
    const valid: LocalDraftItem[] = [];
    for (const item of parsed.items) {
      if (isValidLocalDraft(item)) {
        valid.push(item);
        if (valid.length >= MAX_LOCAL_DRAFTS) {
          break;
        }
      }
    }
    return valid;
  } catch {
    try {
      store.removeItem(key);
    } catch {
      // Ignore cleanup errors.
    }
    return [];
  }
}

export function countLocalDrafts(userId: string, storage?: Storage): number {
  return loadLocalDrafts(userId, storage).length;
}

function writeLocalDrafts(
  userId: string,
  items: LocalDraftItem[],
  storage?: Storage,
): { ok: true } | { ok: false; error: string } {
  const store = resolveStorage(storage);
  if (!store) {
    return { ok: false, error: 'Local storage is unavailable on this device.' };
  }
  const key = localDraftsStorageKey(userId);
  try {
    if (items.length === 0) {
      store.removeItem(key);
      return { ok: true };
    }
    const payload: StoredLocalDrafts = {
      version: LOCAL_DRAFTS_VERSION,
      userId,
      items,
    };
    store.setItem(key, JSON.stringify(payload));
    return { ok: true };
  } catch {
    return {
      ok: false,
      error: 'Unable to save draft because device storage is full. Discard old drafts and retry.',
    };
  }
}

export function upsertLocalDraft(
  userId: string,
  draft: LocalDraftItem,
  storage?: Storage,
): UpsertLocalDraftResult {
  if (!userId) {
    return { ok: false, error: 'Sign in to save local drafts.' };
  }
  const existing = loadLocalDrafts(userId, storage);
  const now = new Date().toISOString();
  const sanitized = sanitizeDraft(draft);

  // Deduplicate by exact id first, then by (kind, groupId, expenseId) for edit/delete drafts.
  let matchIdx = existing.findIndex((item) => item.id === sanitized.id);
  if (
    matchIdx === -1 &&
    (sanitized.kind === 'edit_expense' || sanitized.kind === 'delete_expense')
  ) {
    matchIdx = existing.findIndex(
      (item) =>
        item.kind === sanitized.kind &&
        item.groupId === sanitized.groupId &&
        item.expenseId === sanitized.expenseId,
    );
  }

  let saved: LocalDraftItem;
  let nextItems: LocalDraftItem[];
  if (matchIdx >= 0) {
    const prev = existing[matchIdx]!;
    saved = {
      ...sanitized,
      id: prev.id,
      createdAt: prev.createdAt || sanitized.createdAt || now,
      updatedAt: now,
    };
    nextItems = existing.slice();
    nextItems[matchIdx] = saved;
  } else {
    if (existing.length >= MAX_LOCAL_DRAFTS) {
      return {
        ok: false,
        error: `Draft limit reached (${MAX_LOCAL_DRAFTS}). Review or discard a draft before adding another.`,
      };
    }
    saved = {
      ...sanitized,
      createdAt: sanitized.createdAt || now,
      updatedAt: now,
    };
    nextItems = [...existing, saved];
  }

  const write = writeLocalDrafts(userId, nextItems, storage);
  if (!write.ok) {
    return { ok: false, error: write.error };
  }
  return { ok: true, items: nextItems, saved };
}

export function removeLocalDraft(
  userId: string,
  draftId: string,
  storage?: Storage,
): LocalDraftItem[] {
  if (!userId || !draftId) {
    return loadLocalDrafts(userId, storage);
  }
  const existing = loadLocalDrafts(userId, storage);
  const next = existing.filter((item) => item.id !== draftId);
  if (next.length !== existing.length) {
    writeLocalDrafts(userId, next, storage);
  }
  return next;
}

export function clearUserLocalDrafts(userId: string, storage?: Storage): void {
  if (!userId) {
    return;
  }
  const store = resolveStorage(storage);
  if (!store) {
    return;
  }
  try {
    store.removeItem(localDraftsStorageKey(userId));
  } catch {
    // Ignore storage errors.
  }
}

export function clearOtherUsersLocalDrafts(activeUserId: string | null, storage?: Storage): void {
  const store = resolveStorage(storage);
  if (!store) {
    return;
  }
  const activeKey = activeUserId ? localDraftsStorageKey(activeUserId) : '';
  const toRemove: string[] = [];
  try {
    for (let i = 0; i < store.length; i += 1) {
      const k = store.key(i);
      if (k && k.startsWith(LOCAL_DRAFTS_KEY_PREFIX) && k !== activeKey) {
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
