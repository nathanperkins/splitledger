import assert from 'node:assert/strict';
import { afterEach, beforeEach, describe, it } from 'node:test';
import type { CreateExpenseInput } from '../api/client';
import {
  clearOtherUsersOfflineQueues,
  clearUserOfflineQueue,
  countOfflineQueue,
  enqueueExpense,
  flushOfflineQueue,
  loadOfflineQueue,
  MAX_OFFLINE_QUEUE_ITEMS,
  offlineQueueStorageKey,
  removeQueuedExpense,
  updateQueuedExpense,
} from './offlineQueue.ts';

function makeMockStorage() {
  const data = new Map<string, string>();
  return {
    get length() {
      return data.size;
    },
    key(index: number) {
      return Array.from(data.keys())[index] ?? null;
    },
    getItem(k: string) {
      return data.has(k) ? data.get(k)! : null;
    },
    setItem(k: string, v: string) {
      data.set(k, v);
    },
    removeItem(k: string) {
      data.delete(k);
    },
    clear() {
      data.clear();
    },
  } as Storage;
}

function samplePayload(overrides: Partial<CreateExpenseInput> = {}): CreateExpenseInput {
  return {
    payee: 'Trader Joes',
    description: 'Groceries',
    expense_date: '2026-12-20',
    amount_minor: 4520,
    currency: 'USD',
    paid_by_user_id: 'u_alex',
    split_mode: 'equal',
    participants: ['u_alex', 'u_sam'],
    ...overrides,
  };
}

describe('offlineQueue', () => {
  const originalWindow = (globalThis as { window?: unknown }).window;

  beforeEach(() => {
    (globalThis as { window?: unknown }).window = { localStorage: makeMockStorage() };
  });

  afterEach(() => {
    if (originalWindow === undefined) {
      delete (globalThis as { window?: unknown }).window;
    } else {
      (globalThis as { window?: unknown }).window = originalWindow;
    }
  });

  it('enqueues, persists, edits, discards, and strips receipt refs', () => {
    const res = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g_house',
      groupCurrency: 'USD',
      payload: samplePayload({ receipt_uri: 'local://should-strip', receipt_uris: ['local://a'] }),
    });
    assert.equal(res.ok, true);
    if (!res.ok) return;
    assert.equal(res.item.payload.receipt_uri, undefined);
    assert.equal(res.item.payload.receipt_uris, undefined);

    const loaded = loadOfflineQueue('u_alex');
    assert.equal(loaded.length, 1);
    const [loaded0] = loaded;
    assert.ok(loaded0);
    assert.equal(loaded0.id, res.item.id);
    assert.equal(loaded0.summary.amountMinor, 4520);
    assert.equal(loaded0.summary.splitMode, 'equal');

    const updated = updateQueuedExpense('u_alex', res.item.id, {
      payload: samplePayload({ amount_minor: 5000, description: 'Updated groceries' }),
      groupCurrency: 'USD',
      fxPending: true,
    });
    const [updated0] = updated;
    assert.ok(updated0);
    assert.equal(updated0.summary.amountMinor, 5000);
    assert.equal(updated0.summary.description, 'Updated groceries');
    assert.equal(updated0.fxPending, true);

    const afterRemove = removeQueuedExpense('u_alex', res.item.id);
    assert.equal(afterRemove.length, 0);
    assert.equal(countOfflineQueue('u_alex'), 0);
  });

  it('isolates queues per user and clears other users queues', () => {
    enqueueExpense({ userId: 'u_alex', groupId: 'g1', payload: samplePayload() });
    enqueueExpense({
      userId: 'u_sam',
      groupId: 'g2',
      payload: samplePayload({ paid_by_user_id: 'u_sam' }),
    });

    assert.equal(loadOfflineQueue('u_alex').length, 1);
    assert.equal(loadOfflineQueue('u_sam').length, 1);

    clearOtherUsersOfflineQueues('u_alex');
    assert.equal(loadOfflineQueue('u_alex').length, 1);
    assert.equal(loadOfflineQueue('u_sam').length, 0);

    clearUserOfflineQueue('u_alex');
    assert.equal(loadOfflineQueue('u_alex').length, 0);
  });

  it('normalizes stuck syncing status back to pending on reload', () => {
    const res = enqueueExpense({ userId: 'u_alex', groupId: 'g1', payload: samplePayload() });
    assert.equal(res.ok, true);
    if (!res.ok) return;
    updateQueuedExpense('u_alex', res.item.id, { status: 'syncing' });
    const reloaded = loadOfflineQueue('u_alex');
    const [reloaded0] = reloaded;
    assert.ok(reloaded0);
    assert.equal(reloaded0.status, 'pending');
  });

  it('enforces max queue cap and recovers from corrupt storage JSON', () => {
    for (let i = 0; i < MAX_OFFLINE_QUEUE_ITEMS; i += 1) {
      const r = enqueueExpense({
        userId: 'u_alex',
        groupId: 'g1',
        payload: samplePayload({ description: `Item ${i}` }),
      });
      assert.equal(r.ok, true);
    }
    const overflow = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g1',
      payload: samplePayload({ description: 'Too many' }),
    });
    assert.equal(overflow.ok, false);

    (globalThis as { window: { localStorage: Storage } }).window.localStorage.setItem(
      offlineQueueStorageKey('u_corrupt'),
      '{not-json',
    );
    assert.deepEqual(loadOfflineQueue('u_corrupt'), []);
  });

  it('flushes in FIFO order and passes idempotency key verbatim', async () => {
    const first = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g1',
      payload: samplePayload({ description: 'First' }),
    });
    const second = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g1',
      payload: samplePayload({ description: 'Second' }),
    });
    assert.equal(first.ok && second.ok, true);
    if (!first.ok || !second.ok) return;

    const calls: Array<{ desc?: string; key: string }> = [];
    const result = await flushOfflineQueue({
      userId: 'u_alex',
      isOnline: () => true,
      createExpense: async (_groupId, body, idempotencyKey) => {
        calls.push({ desc: body.description, key: idempotencyKey });
      },
    });

    assert.equal(result.skipped, false);
    assert.deepEqual(calls, [
      { desc: 'First', key: first.item.id },
      { desc: 'Second', key: second.item.id },
    ]);
    assert.deepEqual(result.syncedIds, [first.item.id, second.item.id]);
    assert.equal(loadOfflineQueue('u_alex').length, 0);
  });

  it('prevents double-flush with single-flight guard', async () => {
    const first = enqueueExpense({ userId: 'u_alex', groupId: 'g1', payload: samplePayload() });
    assert.equal(first.ok, true);
    if (!first.ok) return;

    let release!: () => void;
    const gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    let callCount = 0;

    const p1 = flushOfflineQueue({
      userId: 'u_alex',
      isOnline: () => true,
      createExpense: async () => {
        callCount += 1;
        await gate;
      },
    });
    const p2 = flushOfflineQueue({
      userId: 'u_alex',
      isOnline: () => true,
      createExpense: async () => {
        callCount += 1;
      },
    });

    const r2 = await p2;
    assert.equal(r2.skipped, true);
    release();
    const r1 = await p1;
    assert.equal(r1.skipped, false);
    assert.equal(callCount, 1);
  });

  it('isolates per-item 4xx errors and continues flushing FIFO', async () => {
    const bad = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g1',
      payload: samplePayload({ description: 'Bad FX' }),
      fxPending: true,
    });
    const good = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g1',
      payload: samplePayload({ description: 'Good item' }),
    });
    assert.equal(bad.ok && good.ok, true);
    if (!bad.ok || !good.ok) return;

    const seen: string[] = [];
    const result = await flushOfflineQueue({
      userId: 'u_alex',
      isOnline: () => true,
      createExpense: async (_gid, body, key) => {
        seen.push(key);
        if (body.description === 'Bad FX') {
          throw Object.assign(new Error('FX rate lookup failed'), { status: 422 });
        }
      },
    });

    assert.deepEqual(seen, [bad.item.id, good.item.id]);
    assert.deepEqual(result.syncedIds, [good.item.id]);
    assert.deepEqual(result.failedIds, [bad.item.id]);

    const remaining = loadOfflineQueue('u_alex');
    assert.equal(remaining.length, 1);
    const [rem0] = remaining;
    assert.ok(rem0);
    assert.equal(rem0.status, 'failed');
    assert.equal(rem0.errorMessage, 'FX rate lookup failed');
    assert.equal(rem0.attempts, 1);
  });

  it('pauses without dropping items on network errors and 401', async () => {
    const one = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g1',
      payload: samplePayload({ description: 'One' }),
    });
    const two = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g1',
      payload: samplePayload({ description: 'Two' }),
    });
    assert.equal(one.ok && two.ok, true);
    if (!one.ok || !two.ok) return;

    let netCalls = 0;
    const netRes = await flushOfflineQueue({
      userId: 'u_alex',
      isOnline: () => true,
      createExpense: async () => {
        netCalls += 1;
        throw new TypeError('Failed to fetch');
      },
    });
    assert.equal(netRes.pausedReason, 'network');
    assert.equal(netCalls, 1);
    const netQueue = loadOfflineQueue('u_alex');
    assert.equal(netQueue.length, 2);
    const [net0] = netQueue;
    assert.ok(net0);
    assert.equal(net0.status, 'pending');

    let authCalls = 0;
    let unauthorizedCalled = false;
    const authRes = await flushOfflineQueue({
      userId: 'u_alex',
      isOnline: () => true,
      onUnauthorized: () => {
        unauthorizedCalled = true;
      },
      createExpense: async () => {
        authCalls += 1;
        throw Object.assign(new Error('Unauthorized'), { status: 401 });
      },
    });
    assert.equal(authRes.pausedReason, 'unauthorized');
    assert.equal(authCalls, 1);
    assert.equal(unauthorizedCalled, true);
    const authQueue = loadOfflineQueue('u_alex');
    assert.equal(authQueue.length, 2);
    const [auth0] = authQueue;
    assert.ok(auth0);
    assert.equal(auth0.status, 'pending');
  });

  it('pauses without failing items on 5xx and 429 server errors', async () => {
    const one = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g1',
      payload: samplePayload({ description: 'One' }),
    });
    const two = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g1',
      payload: samplePayload({ description: 'Two' }),
    });
    assert.equal(one.ok && two.ok, true);
    if (!one.ok || !two.ok) return;

    for (const status of [503, 429]) {
      let calls = 0;
      const res = await flushOfflineQueue({
        userId: 'u_alex',
        isOnline: () => true,
        createExpense: async () => {
          calls += 1;
          throw Object.assign(new Error(`HTTP ${status}`), { status });
        },
      });
      assert.equal(res.pausedReason, 'server_error');
      assert.equal(calls, 1);
      const q = loadOfflineQueue('u_alex');
      assert.equal(q.length, 2);
      const [q0, q1] = q;
      assert.ok(q0);
      assert.ok(q1);
      assert.equal(q0.status, 'pending');
      assert.equal(q1.status, 'pending');
    }
  });

  it('stops mid-flush when isOnline flips false', async () => {
    const one = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g1',
      payload: samplePayload({ description: 'One' }),
    });
    const two = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g1',
      payload: samplePayload({ description: 'Two' }),
    });
    assert.equal(one.ok && two.ok, true);
    if (!one.ok || !two.ok) return;

    let online = true;
    const calls: string[] = [];
    const res = await flushOfflineQueue({
      userId: 'u_alex',
      isOnline: () => online,
      createExpense: async (_gid, _body, key) => {
        calls.push(key);
        online = false;
      },
    });
    assert.equal(res.pausedReason, 'offline');
    assert.deepEqual(calls, [one.item.id]);
    assert.deepEqual(
      loadOfflineQueue('u_alex').map((i) => i.id),
      [two.item.id],
    );
  });

  it('respects concurrent discard and filters by groupId, onlyIds, and retryFailed', async () => {
    const a = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g1',
      payload: samplePayload({ description: 'A' }),
    });
    const b = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g1',
      payload: samplePayload({ description: 'B' }),
    });
    const c = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g2',
      payload: samplePayload({ description: 'C' }),
    });
    assert.equal(a.ok && b.ok && c.ok, true);
    if (!a.ok || !b.ok || !c.ok) return;

    updateQueuedExpense('u_alex', b.item.id, { status: 'failed', errorMessage: 'bad fx' });

    const seen: string[] = [];
    const res1 = await flushOfflineQueue({
      userId: 'u_alex',
      groupId: 'g1',
      isOnline: () => true,
      createExpense: async (_gid, _body, key) => {
        seen.push(key);
        if (key === a.item.id) {
          removeQueuedExpense('u_alex', c.item.id);
        }
      },
    });
    assert.deepEqual(seen, [a.item.id]);
    assert.deepEqual(res1.syncedIds, [a.item.id]);
    assert.deepEqual(
      loadOfflineQueue('u_alex').map((i) => i.id),
      [b.item.id],
    );

    const res2 = await flushOfflineQueue({
      userId: 'u_alex',
      onlyIds: [b.item.id],
      retryFailed: false,
      isOnline: () => true,
      createExpense: async () => {
        throw new Error('should not run without retryFailed');
      },
    });
    assert.deepEqual(res2.syncedIds, []);

    const res3 = await flushOfflineQueue({
      userId: 'u_alex',
      onlyIds: [b.item.id],
      retryFailed: true,
      isOnline: () => true,
      createExpense: async (_gid, _body, key) => {
        seen.push(key);
      },
    });
    assert.deepEqual(res3.syncedIds, [b.item.id]);
    assert.equal(loadOfflineQueue('u_alex').length, 0);
  });

  it('releases single-flight lock even if onUpdate callback throws', async () => {
    const one = enqueueExpense({ userId: 'u_alex', groupId: 'g1', payload: samplePayload() });
    assert.equal(one.ok, true);
    if (!one.ok) return;

    await assert.rejects(() =>
      flushOfflineQueue({
        userId: 'u_alex',
        isOnline: () => true,
        onUpdate: () => {
          throw new Error('callback boom');
        },
        createExpense: async () => {},
      }),
    );

    const retry = await flushOfflineQueue({
      userId: 'u_alex',
      isOnline: () => true,
      createExpense: async () => {},
    });
    assert.equal(retry.skipped, false);
    assert.deepEqual(retry.syncedIds, [one.item.id]);
  });

  it('handles QuotaExceededError without pretending updates or removals succeeded', () => {
    const one = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g1',
      payload: samplePayload({ description: 'Original' }),
    });
    assert.equal(one.ok, true);
    if (!one.ok) return;

    const storage = (globalThis as { window: { localStorage: Storage } }).window.localStorage;
    const origSetItem = storage.setItem.bind(storage);
    const origRemoveItem = storage.removeItem.bind(storage);
    storage.setItem = () => {
      throw new DOMException('Quota exceeded', 'QuotaExceededError');
    };
    storage.removeItem = () => {
      throw new DOMException('Quota exceeded', 'QuotaExceededError');
    };

    try {
      const enqueueRes = enqueueExpense({
        userId: 'u_alex',
        groupId: 'g1',
        payload: samplePayload({ description: 'Two' }),
      });
      assert.equal(enqueueRes.ok, false);

      const updated = updateQueuedExpense('u_alex', one.item.id, {
        payload: samplePayload({ description: 'Changed' }),
      });
      const [updated0] = updated;
      assert.ok(updated0);
      assert.equal(updated0.summary.description, 'Original');

      const removed = removeQueuedExpense('u_alex', one.item.id);
      assert.equal(removed.length, 1);
    } finally {
      storage.setItem = origSetItem;
      storage.removeItem = origRemoveItem;
    }
  });

  it('rejects invalid envelopes and invalid idempotency key characters', () => {
    const storage = (globalThis as { window: { localStorage: Storage } }).window.localStorage;
    storage.setItem(
      offlineQueueStorageKey('u_bad_ver'),
      JSON.stringify({ version: 2, userId: 'u_bad_ver', items: [] }),
    );
    assert.deepEqual(loadOfflineQueue('u_bad_ver'), []);

    storage.setItem(
      offlineQueueStorageKey('u_mismatch'),
      JSON.stringify({ version: 1, userId: 'u_other', items: [] }),
    );
    assert.deepEqual(loadOfflineQueue('u_mismatch'), []);

    storage.setItem(
      offlineQueueStorageKey('u_bad_id'),
      JSON.stringify({
        version: 1,
        userId: 'u_bad_id',
        items: [
          {
            id: 'bad id / slash',
            userId: 'u_bad_id',
            groupId: 'g1',
            createdAt: '2026-12-20T00:00:00Z',
            status: 'pending',
            attempts: 0,
            payload: samplePayload(),
            summary: {
              description: 'X',
              payee: '',
              amountMinor: 100,
              currency: 'USD',
              date: '2026-12-20',
              splitMode: 'equal',
            },
          },
        ],
      }),
    );
    assert.deepEqual(loadOfflineQueue('u_bad_id'), []);
  });

  it('computes itemized summary total from line totals including negative discounts', () => {
    const res = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g1',
      groupCurrency: 'USD',
      payload: samplePayload({
        amount_minor: undefined,
        split_mode: 'itemized',
        items: [{ name: 'Burger', amount_minor: 1200, quantity: 2, assigned_user_ids: ['u_alex'] }],
        tax_minor: 200,
        tip_minor: 400,
      }),
    });
    assert.equal(res.ok, true);
    if (!res.ok) return;
    assert.equal(res.item.summary.amountMinor, 1800);
    assert.equal(res.item.summary.splitMode, 'itemized');

    const withDiscount = enqueueExpense({
      userId: 'u_alex',
      groupId: 'g1',
      groupCurrency: 'USD',
      payload: samplePayload({
        amount_minor: undefined,
        split_mode: 'itemized',
        items: [
          { name: 'Subtotal', amount_minor: 2000, quantity: 1, assigned_user_ids: ['u_alex'] },
          {
            name: 'Coupon',
            amount_minor: -300,
            quantity: 1,
            assigned_user_ids: [],
            allocation_mode: 'proportional',
          },
        ],
        tax_minor: 150,
        tip_minor: 250,
      }),
    });
    assert.equal(withDiscount.ok, true);
    if (!withDiscount.ok) return;
    assert.equal(withDiscount.item.summary.amountMinor, 2100);
  });
});
