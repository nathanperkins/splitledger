import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  clearOtherUsersVenmoHandoffs,
  clearVenmoHandoff,
  clearVenmoHandoffForGroup,
  evaluateVenmoHandoffBalance,
  loadVenmoHandoff,
  saveVenmoHandoff,
  VENMO_HANDOFF_TTL_MS,
  venmoHandoffStorageKey,
  type PendingVenmoHandoff,
} from './venmoHandoff.ts';

function createMemoryStorage(): Storage {
  const map = new Map<string, string>();
  return {
    get length() {
      return map.size;
    },
    clear() {
      map.clear();
    },
    getItem(key: string) {
      return map.has(key) ? (map.get(key) ?? null) : null;
    },
    key(index: number) {
      return Array.from(map.keys())[index] ?? null;
    },
    removeItem(key: string) {
      map.delete(key);
    },
    setItem(key: string, value: string) {
      map.set(key, value);
    },
  };
}

function makeHandoff(overrides?: Partial<PendingVenmoHandoff>): PendingVenmoHandoff {
  return {
    version: 1,
    userId: 'u_sam',
    groupId: 'g_household',
    fromUserId: 'u_sam',
    toUserId: 'u_alex',
    recipientName: 'Alex',
    handle: 'alex-demo',
    amountMinor: 15010,
    currency: 'USD',
    settledDate: '2027-01-02',
    note: 'Household settle up',
    launchedVia: 'app',
    launchedAt: '2027-01-02T17:00:00.000Z',
    ...overrides,
  };
}

const BASE_NOW_MS = Date.parse('2027-01-02T17:05:00.000Z');

describe('venmoHandoff storage helper', () => {
  it('saves and loads valid handoffs with and without draftId', () => {
    const storage = createMemoryStorage();
    const h1 = makeHandoff();
    assert.equal(saveVenmoHandoff(h1, storage), true);
    assert.deepEqual(loadVenmoHandoff('u_sam', { nowMs: BASE_NOW_MS, storage }), h1);

    const h2 = makeHandoff({ draftId: 'draft_123', launchedVia: 'web' });
    assert.equal(saveVenmoHandoff(h2, storage), true);
    assert.deepEqual(
      loadVenmoHandoff('u_sam', { groupId: 'g_household', nowMs: BASE_NOW_MS, storage }),
      h2,
    );
  });

  it('returns null without deleting when filtered to a different group', () => {
    const storage = createMemoryStorage();
    const handoff = makeHandoff({ groupId: 'g_household' });
    saveVenmoHandoff(handoff, storage);

    assert.equal(
      loadVenmoHandoff('u_sam', { groupId: 'g_trip', nowMs: BASE_NOW_MS, storage }),
      null,
    );
    assert.ok(storage.getItem(venmoHandoffStorageKey('u_sam')) !== null);
  });

  it('prunes expired handoffs after 24 hours and rejects excessive future skew', () => {
    const storage = createMemoryStorage();
    const handoff = makeHandoff({ launchedAt: '2027-01-01T10:00:00.000Z' });
    saveVenmoHandoff(handoff, storage);

    const afterTtl = Date.parse('2027-01-01T10:00:00.000Z') + VENMO_HANDOFF_TTL_MS + 1;
    assert.equal(loadVenmoHandoff('u_sam', { nowMs: afterTtl, storage }), null);
    assert.equal(storage.getItem(venmoHandoffStorageKey('u_sam')), null);

    saveVenmoHandoff(makeHandoff({ launchedAt: '2027-01-02T17:20:00.000Z' }), storage);
    assert.equal(loadVenmoHandoff('u_sam', { nowMs: BASE_NOW_MS, storage }), null);
    assert.equal(storage.getItem(venmoHandoffStorageKey('u_sam')), null);
  });

  it('prunes corrupt JSON and invalid field shapes', () => {
    const storage = createMemoryStorage();
    const key = venmoHandoffStorageKey('u_sam');

    storage.setItem(key, '{not-json');
    assert.equal(loadVenmoHandoff('u_sam', { nowMs: BASE_NOW_MS, storage }), null);
    assert.equal(storage.getItem(key), null);

    const invalidRecords: unknown[] = [
      makeHandoff({ version: 2 as 1 }),
      makeHandoff({ userId: 'u_other' }),
      makeHandoff({ fromUserId: 'u_other', toUserId: 'u_sam' }),
      makeHandoff({ fromUserId: 'u_sam', toUserId: 'u_sam' }),
      makeHandoff({ amountMinor: -100 }),
      makeHandoff({ amountMinor: 0 }),
      makeHandoff({ amountMinor: 12.5 }),
      makeHandoff({ amountMinor: Number.MAX_SAFE_INTEGER + 1 }),
      makeHandoff({ currency: 'JPY' as 'USD' }),
      makeHandoff({ settledDate: '2027-02-30' }),
      makeHandoff({ handle: 'bad handle!' }),
      makeHandoff({ note: 'x'.repeat(201) }),
      makeHandoff({ recipientName: 'n'.repeat(201) }),
      makeHandoff({ launchedVia: 'sms' as 'app' }),
      makeHandoff({ launchedAt: 'not-a-date' }),
      makeHandoff({ launchedAt: '2027-01-02' }),
      makeHandoff({ draftId: '' }),
    ];

    for (const bad of invalidRecords) {
      storage.setItem(key, JSON.stringify(bad));
      assert.equal(loadVenmoHandoff('u_sam', { nowMs: BASE_NOW_MS, storage }), null);
      assert.equal(storage.getItem(key), null);
    }

    // Corrupt JSON on clearVenmoHandoffForGroup is cleaned up safely.
    storage.setItem(key, '{bad-json');
    clearVenmoHandoffForGroup('u_sam', 'g_a', storage);
    assert.equal(storage.getItem(key), null);
  });

  it('clears handoff unconditionally, by matching group/launchedAt, or for other users', () => {
    const storage = createMemoryStorage();
    const samKey = venmoHandoffStorageKey('u_sam');
    const alexKey = venmoHandoffStorageKey('u_alex');

    saveVenmoHandoff(
      makeHandoff({ groupId: 'g_a', launchedAt: '2027-01-02T17:00:00.000Z' }),
      storage,
    );
    clearVenmoHandoffForGroup('u_sam', 'g_b', storage);
    assert.ok(storage.getItem(samKey) !== null);

    // Mismatched expectedLaunchedAt preserves newer handoff from another tab.
    clearVenmoHandoffForGroup('u_sam', 'g_a', storage, '2027-01-02T16:00:00.000Z');
    assert.ok(storage.getItem(samKey) !== null);

    clearVenmoHandoffForGroup('u_sam', 'g_a', storage, '2027-01-02T17:00:00.000Z');
    assert.equal(storage.getItem(samKey), null);

    saveVenmoHandoff(
      makeHandoff({ userId: 'u_sam', fromUserId: 'u_sam', toUserId: 'u_alex' }),
      storage,
    );
    saveVenmoHandoff(
      makeHandoff({ userId: 'u_alex', fromUserId: 'u_alex', toUserId: 'u_sam' }),
      storage,
    );
    clearOtherUsersVenmoHandoffs('u_sam', storage);
    assert.ok(storage.getItem(samKey) !== null);
    assert.equal(storage.getItem(alexKey), null);

    clearOtherUsersVenmoHandoffs(null, storage);
    assert.equal(storage.getItem(samKey), null);

    saveVenmoHandoff(makeHandoff({ groupId: 'g_a' }), storage);
    clearVenmoHandoff('u_sam', storage);
    assert.equal(storage.getItem(samKey), null);
  });

  it('handles throwing storage gracefully', () => {
    const throwingStorage: Storage = {
      get length(): number {
        throw new Error('blocked');
      },
      clear() {
        throw new Error('blocked');
      },
      getItem() {
        throw new Error('blocked');
      },
      key() {
        throw new Error('blocked');
      },
      removeItem() {
        throw new Error('blocked');
      },
      setItem() {
        throw new Error('quota');
      },
    };
    assert.equal(saveVenmoHandoff(makeHandoff(), throwingStorage), false);
    assert.equal(loadVenmoHandoff('u_sam', { storage: throwingStorage }), null);
    assert.doesNotThrow(() => clearVenmoHandoff('u_sam', throwingStorage));
    assert.doesNotThrow(() => clearVenmoHandoffForGroup('u_sam', 'g_a', throwingStorage));
    assert.doesNotThrow(() => clearOtherUsersVenmoHandoffs('u_sam', throwingStorage));
  });

  it('evaluates live balance status accurately', () => {
    const handoff = makeHandoff({ amountMinor: 15010 });

    assert.deepEqual(evaluateVenmoHandoffBalance(handoff, 15010), {
      alreadySettled: false,
      balanceChanged: false,
      liveOwedMinor: 15010,
    });
    assert.deepEqual(evaluateVenmoHandoffBalance(handoff, 18000), {
      alreadySettled: false,
      balanceChanged: true,
      liveOwedMinor: 18000,
    });
    assert.deepEqual(evaluateVenmoHandoffBalance(handoff, 9500), {
      alreadySettled: false,
      balanceChanged: true,
      liveOwedMinor: 9500,
    });
    assert.deepEqual(evaluateVenmoHandoffBalance(handoff, 0), {
      alreadySettled: true,
      balanceChanged: false,
      liveOwedMinor: 0,
    });
    assert.deepEqual(evaluateVenmoHandoffBalance(handoff, -2500), {
      alreadySettled: true,
      balanceChanged: false,
      liveOwedMinor: 0,
    });
    assert.deepEqual(evaluateVenmoHandoffBalance(handoff, undefined), {
      alreadySettled: false,
      balanceChanged: false,
      liveOwedMinor: 0,
    });
  });
});
