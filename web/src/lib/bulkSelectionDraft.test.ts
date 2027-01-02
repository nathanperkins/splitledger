import assert from 'node:assert/strict';
import { afterEach, beforeEach, describe, it } from 'node:test';

import { MAX_BULK_SELECT } from './bulkSelection.ts';
import {
  BULK_SELECTION_DRAFT_TTL_MS,
  bulkSelectionDraftStorageKey,
  clearAllBulkSelectionDrafts,
  clearBulkSelectionDraft,
  loadBulkSelectionDraft,
  saveBulkSelectionDraft,
} from './bulkSelectionDraft.ts';

function createMockLocalStorage(): Storage {
  const data = new Map<string, string>();
  return {
    get length() {
      return data.size;
    },
    clear() {
      data.clear();
    },
    getItem(key: string) {
      return data.has(key) ? (data.get(key) ?? null) : null;
    },
    key(index: number) {
      return Array.from(data.keys())[index] ?? null;
    },
    removeItem(key: string) {
      data.delete(key);
    },
    setItem(key: string, value: string) {
      data.set(key, String(value));
    },
  };
}

describe('bulkSelectionDraft', () => {
  const originalWindow = (globalThis as { window?: unknown }).window;
  let storage: Storage;

  beforeEach(() => {
    storage = createMockLocalStorage();
    (globalThis as { window?: unknown }).window = { localStorage: storage };
  });

  afterEach(() => {
    if (originalWindow === undefined) {
      delete (globalThis as { window?: unknown }).window;
    } else {
      (globalThis as { window?: unknown }).window = originalWindow;
    }
  });

  it('round-trips deduplicated IDs and enforces MAX_BULK_SELECT cap', () => {
    const now = Date.parse('2027-01-02T12:00:00Z');
    const ids = Array.from({ length: MAX_BULK_SELECT + 15 }, (_, i) => `exp-${i}`);
    ids.unshift('exp-0', '  exp-1  ', '');

    assert.equal(saveBulkSelectionDraft('user:1', 'group/a', ids, true, now), true);
    const loaded = loadBulkSelectionDraft('user:1', 'group/a', now + 5_000);
    assert.ok(loaded);
    assert.equal(loaded.version, 1);
    assert.equal(loaded.hasSettledSelected, true);
    assert.equal(loaded.selectedIds.length, MAX_BULK_SELECT);
    assert.equal(loaded.selectedIds[0], 'exp-0');
    assert.equal(loaded.selectedIds[1], 'exp-1');
  });

  it('isolates drafts by userId and groupId and clears empty saves', () => {
    const now = Date.parse('2027-01-02T12:00:00Z');
    saveBulkSelectionDraft('u1', 'g1', ['a'], false, now);
    saveBulkSelectionDraft('u1', 'g2', ['b'], true, now);
    saveBulkSelectionDraft('u2', 'g1', ['c'], false, now);

    assert.deepEqual(loadBulkSelectionDraft('u1', 'g1', now)?.selectedIds, ['a']);
    assert.deepEqual(loadBulkSelectionDraft('u1', 'g2', now)?.selectedIds, ['b']);
    assert.deepEqual(loadBulkSelectionDraft('u2', 'g1', now)?.selectedIds, ['c']);

    assert.equal(saveBulkSelectionDraft('u1', 'g1', [], false, now), false);
    assert.equal(loadBulkSelectionDraft('u1', 'g1', now), null);
    assert.deepEqual(loadBulkSelectionDraft('u1', 'g2', now)?.selectedIds, ['b']);
  });

  it('removes expired and corrupt entries on load', () => {
    const now = Date.parse('2027-01-02T12:00:00Z');
    const key = bulkSelectionDraftStorageKey('u1', 'g1');

    saveBulkSelectionDraft('u1', 'g1', ['a', 'b'], false, now);
    assert.equal(loadBulkSelectionDraft('u1', 'g1', now + BULK_SELECTION_DRAFT_TTL_MS + 1), null);
    assert.equal(storage.getItem(key), null);

    storage.setItem(key, '{bad-json');
    assert.equal(loadBulkSelectionDraft('u1', 'g1', now), null);
    assert.equal(storage.getItem(key), null);

    storage.setItem(
      key,
      JSON.stringify({
        version: 2,
        savedAt: new Date(now).toISOString(),
        selectedIds: ['a'],
        hasSettledSelected: false,
      }),
    );
    assert.equal(loadBulkSelectionDraft('u1', 'g1', now), null);
    assert.equal(storage.getItem(key), null);
  });

  it('clears individual and all drafts without touching unrelated storage keys', () => {
    const now = Date.parse('2027-01-02T12:00:00Z');
    storage.setItem('other:key', 'keep-me');
    saveBulkSelectionDraft('u1', 'g1', ['a'], false, now);
    saveBulkSelectionDraft('u1', 'g2', ['b'], false, now);

    clearBulkSelectionDraft('u1', 'g1');
    assert.equal(loadBulkSelectionDraft('u1', 'g1', now), null);
    assert.ok(loadBulkSelectionDraft('u1', 'g2', now));

    clearAllBulkSelectionDrafts();
    assert.equal(loadBulkSelectionDraft('u1', 'g2', now), null);
    assert.equal(storage.getItem('other:key'), 'keep-me');
  });
});
