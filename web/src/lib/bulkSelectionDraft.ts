import { MAX_BULK_SELECT } from './bulkSelection.ts';

export const BULK_SELECTION_DRAFT_KEY_PREFIX = 'splitledger:bulk_select_v1:';
export const BULK_SELECTION_DRAFT_TTL_MS = 4 * 60 * 60 * 1000;

export interface BulkSelectionDraftPayload {
  version: 1;
  savedAt: string;
  selectedIds: string[];
  hasSettledSelected: boolean;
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

export function bulkSelectionDraftStorageKey(userId: string, groupId: string): string {
  return `${BULK_SELECTION_DRAFT_KEY_PREFIX}${encodeURIComponent(userId)}:${encodeURIComponent(groupId)}`;
}

function normalizeDraftIds(ids: Iterable<string>, maxSelect = MAX_BULK_SELECT): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of ids) {
    if (typeof raw !== 'string') {
      continue;
    }
    const id = raw.trim();
    if (!id || seen.has(id)) {
      continue;
    }
    seen.add(id);
    out.push(id);
    if (out.length >= maxSelect) {
      break;
    }
  }
  return out;
}

export function saveBulkSelectionDraft(
  userId: string,
  groupId: string,
  selectedIds: Iterable<string>,
  hasSettledSelected: boolean,
  nowMs = Date.now(),
): boolean {
  const storage = safeStorage();
  if (!storage || !userId || !groupId) {
    return false;
  }
  const normalized = normalizeDraftIds(selectedIds);
  if (normalized.length === 0) {
    clearBulkSelectionDraft(userId, groupId);
    return false;
  }
  const payload: BulkSelectionDraftPayload = {
    version: 1,
    savedAt: new Date(nowMs).toISOString(),
    selectedIds: normalized,
    hasSettledSelected: Boolean(hasSettledSelected),
  };
  try {
    storage.setItem(bulkSelectionDraftStorageKey(userId, groupId), JSON.stringify(payload));
    return true;
  } catch {
    return false;
  }
}

export function loadBulkSelectionDraft(
  userId: string,
  groupId: string,
  nowMs = Date.now(),
): BulkSelectionDraftPayload | null {
  const storage = safeStorage();
  if (!storage || !userId || !groupId) {
    return null;
  }
  const key = bulkSelectionDraftStorageKey(userId, groupId);
  try {
    const raw = storage.getItem(key);
    if (!raw) {
      return null;
    }
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      storage.removeItem(key);
      return null;
    }
    const rec = parsed as Partial<BulkSelectionDraftPayload>;
    if (
      rec.version !== 1 ||
      typeof rec.savedAt !== 'string' ||
      !Array.isArray(rec.selectedIds) ||
      typeof rec.hasSettledSelected !== 'boolean'
    ) {
      storage.removeItem(key);
      return null;
    }
    const savedAtMs = Date.parse(rec.savedAt);
    if (
      !Number.isFinite(savedAtMs) ||
      savedAtMs > nowMs + 60_000 ||
      nowMs - savedAtMs > BULK_SELECTION_DRAFT_TTL_MS
    ) {
      storage.removeItem(key);
      return null;
    }
    const normalized = normalizeDraftIds(rec.selectedIds);
    if (normalized.length === 0) {
      storage.removeItem(key);
      return null;
    }
    return {
      version: 1,
      savedAt: rec.savedAt,
      selectedIds: normalized,
      hasSettledSelected: rec.hasSettledSelected,
    };
  } catch {
    try {
      storage.removeItem(key);
    } catch {
      // Ignore storage removal errors.
    }
    return null;
  }
}

export function clearBulkSelectionDraft(userId: string, groupId: string): void {
  const storage = safeStorage();
  if (!storage || !userId || !groupId) {
    return;
  }
  try {
    storage.removeItem(bulkSelectionDraftStorageKey(userId, groupId));
  } catch {
    // Ignore storage removal errors.
  }
}

export function clearAllBulkSelectionDrafts(): void {
  const storage = safeStorage();
  if (!storage) {
    return;
  }
  try {
    const keysToRemove: string[] = [];
    for (let i = 0; i < storage.length; i += 1) {
      const key = storage.key(i);
      if (key && key.startsWith(BULK_SELECTION_DRAFT_KEY_PREFIX)) {
        keysToRemove.push(key);
      }
    }
    for (const key of keysToRemove) {
      storage.removeItem(key);
    }
  } catch {
    // Ignore storage errors.
  }
}
