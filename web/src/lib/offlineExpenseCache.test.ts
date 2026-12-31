import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import type { ExpenseDetailDTO, GroupMemberDTO, LedgerResponse, RefundDTO } from '../api/client';
import {
  clearOtherUsersOfflineExpenseCaches,
  clearUserOfflineExpenseCache,
  loadOfflineExpenseDetail,
  MAX_CACHED_EXPENSES,
  offlineExpenseCacheStorageKey,
  removeOfflineExpenseDetail,
  saveOfflineExpenseDetail,
  synthesizeOfflineExpenseDetail,
} from './offlineExpenseCache.ts';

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

function makeDetail(id: string, groupId = 'g1'): ExpenseDetailDTO {
  return {
    id,
    group_id: groupId,
    payee: `Merchant ${id}`,
    description: `Purchase ${id}`,
    amount_minor: 2500,
    currency: 'USD',
    paid_by_user_id: 'u1',
    paid_by_name: 'Alex',
    expense_date: '2026-12-30',
    split_mode: 'equal',
    category: 'Dining',
    icon: '🍔',
    tags: [],
    metadata: { email: 'private@example.com', memo: 'ok' } as Record<string, string>,
    tax_minor: 200,
    tip_minor: 300,
    splits: [{ user_id: 'u1', user_name: 'Alex', owed_minor: 1250, share_value: 1 }],
    items: [],
    refundable_items: [],
    refunds: [],
    comments: [],
    reactions: [],
    receipt_attachments: [],
    adjustments: [],
    history: [],
    settlement_status: 'open',
    caller_is_participant: true,
    created_by: 'u1',
    created_at: '2026-12-30T10:00:00.000Z',
    updated_at: '2026-12-30T11:00:00.000Z',
    user_net_minor: 1250,
  };
}

describe('offlineExpenseCache', () => {
  it('saves, loads, strips emails, and evicts oldest beyond MAX_CACHED_EXPENSES', () => {
    const storage = createMemoryStorage();
    for (let i = 0; i < MAX_CACHED_EXPENSES + 5; i += 1) {
      assert.equal(saveOfflineExpenseDetail('u1', 'g1', makeDetail(`e_${i}`), storage), true);
    }

    const raw = storage.getItem(offlineExpenseCacheStorageKey('u1')) ?? '';
    assert.equal(raw.includes('private@example.com'), false);

    assert.equal(loadOfflineExpenseDetail('u1', 'g1', 'e_0', storage), null);
    assert.equal(loadOfflineExpenseDetail('u1', 'g1', 'e_4', storage), null);
    assert.ok(loadOfflineExpenseDetail('u1', 'g1', 'e_5', storage));
    assert.ok(loadOfflineExpenseDetail('u1', 'g1', `e_${MAX_CACHED_EXPENSES + 4}`, storage));
  });

  it('supports removal and per-user cleanup', () => {
    const storage = createMemoryStorage();
    saveOfflineExpenseDetail('u1', 'g1', makeDetail('e1'), storage);
    saveOfflineExpenseDetail('u2', 'g1', makeDetail('e2'), storage);

    removeOfflineExpenseDetail('u1', 'g1', 'e1', storage);
    assert.equal(loadOfflineExpenseDetail('u1', 'g1', 'e1', storage), null);
    assert.ok(loadOfflineExpenseDetail('u2', 'g1', 'e2', storage));

    saveOfflineExpenseDetail('u1', 'g1', makeDetail('e3'), storage);
    clearOtherUsersOfflineExpenseCaches('u1', storage);
    assert.ok(loadOfflineExpenseDetail('u1', 'g1', 'e3', storage));
    assert.equal(loadOfflineExpenseDetail('u2', 'g1', 'e2', storage), null);

    clearUserOfflineExpenseCache('u1', storage);
    assert.equal(loadOfflineExpenseDetail('u1', 'g1', 'e3', storage), null);
  });

  it('synthesizes fallback ExpenseDetailDTO from open_expenses and open_refunds', () => {
    const refund: RefundDTO = {
      id: 'r1',
      group_id: 'g1',
      expense_id: 'e_open',
      expense_description: 'Shoes',
      amount_minor: 1500,
      currency: 'USD',
      mode: 'proportional',
      status: 'confirmed',
      refund_date: '2026-12-30',
      received_by_user_id: 'u1',
      received_by_name: 'Alex',
      description: 'Partial return',
      note: '',
      credited_by_user: { u1: 750, u2: 750 },
      refunded_items: [],
      receipt_attachments: [],
      is_backdated: false,
      is_settled: false,
      caller_involved: true,
      created_by: 'u1',
      created_at: '2026-12-30T10:00:00.000Z',
      updated_at: '2026-12-30T10:00:00.000Z',
      user_net_minor: -750,
    };
    const deletedRefund: RefundDTO = { ...refund, id: 'r_del', deleted_at: '2026-12-30T12:00:00Z' };
    const members: GroupMemberDTO[] = [
      {
        id: 'u1',
        name: 'Alex',
        email: 'alex@example.com',
        is_stub: false,
        role: 'member',
        avatar_color: '',
        avatar_emoji: '',
        avatar_photo_url: '',
        avatar_url: '',
        joined_at: '2026-01-01T00:00:00Z',
        venmo_handle: '',
      },
      {
        id: 'u2',
        name: 'Jordan',
        email: 'jordan@example.com',
        is_stub: false,
        role: 'member',
        avatar_color: '',
        avatar_emoji: '',
        avatar_photo_url: '',
        avatar_url: '',
        joined_at: '2026-01-01T00:00:00Z',
        venmo_handle: '',
      },
    ];
    const ledger = {
      group_id: 'g1',
      open_expenses: [
        {
          id: 'e_open',
          payee: 'Shoe Store',
          description: 'Shoes',
          amount_minor: 6000,
          currency: 'USD',
          paid_by_user_id: 'u1',
          paid_by_name: 'Alex',
          expense_date: '2026-12-28',
          split_mode: 'equal',
          category: 'Shopping',
          icon: '👟',
          tags: ['clothing'],
          metadata: {},
          splits: [
            { user_id: 'u1', user_name: 'Alex', owed_minor: 3000, share_value: 1 },
            { user_id: 'u2', user_name: 'Jordan', owed_minor: 3000, share_value: 1 },
          ],
          reactions: [],
          comment_count: 0,
          caller_involved: true,
          is_backdated: false,
          created_at: '2026-12-28T10:00:00.000Z',
          updated_at: '2026-12-29T10:00:00.000Z',
          user_net_minor: 3000,
        },
      ],
      open_refunds: [refund, deletedRefund],
      settled_items: [],
    } as unknown as LedgerResponse;

    const synth = synthesizeOfflineExpenseDetail('g1', 'e_open', ledger, members, 'USD', 'u1');
    assert.ok(synth);
    assert.equal(synth.id, 'e_open');
    assert.equal(synth.updated_at, '2026-12-29T10:00:00.000Z');
    assert.equal(synth.refunds?.length, 1);
    assert.equal(synth.refunds?.[0]?.id, 'r1');
    assert.equal(synth.settlement_status, 'open');

    assert.equal(
      synthesizeOfflineExpenseDetail('g1', 'does_not_exist', ledger, members, 'USD', 'u1'),
      null,
    );

    const settledLedger = {
      group_id: 'g1',
      open_expenses: [],
      open_refunds: [],
      settled_items: [
        {
          expense_id: 'e_settled',
          payee: 'Hotel',
          description: 'Stay',
          total_minor: 20000,
          adjusted_total_minor: 20000,
          adjusted_delta_minor: 0,
          owed_minor: 10000,
          paid_by_user_id: 'u1',
          paid_by_name: 'Alex',
          expense_date: '2026-12-01',
          settled_date: '2026-12-10',
          snapshot_id: 's1',
          checkpoint_id: 'c1',
          checkpoint_label: 'Dec 10',
          checkpoint_seq: 1,
          category: 'Travel',
          icon: '🏨',
          tags: [],
          reactions: [],
          comment_count: 0,
          caller_involved: true,
          removed_above_line: false,
          split_mode: 'invalid_mode',
          splits: { u1: 10000, u2: 10000 },
          created_at: '2026-12-01T00:00:00.000Z',
          user_net_minor: 10000,
        },
      ],
    } as unknown as LedgerResponse;
    const settledSynth = synthesizeOfflineExpenseDetail(
      'g1',
      'e_settled',
      settledLedger,
      members,
      'USD',
      'u1',
    );
    assert.ok(settledSynth);
    assert.equal(settledSynth.settlement_status, 'settled');
    assert.equal(settledSynth.split_mode, 'equal');
    assert.equal(settledSynth.splits?.[0]?.share_value, 0);
  });

  it('touches LRU order on read and retries with smaller cap on quota errors', () => {
    const storage = createMemoryStorage();
    for (let i = 0; i < MAX_CACHED_EXPENSES; i += 1) {
      saveOfflineExpenseDetail('u1', 'g1', makeDetail(`e_${i}`), storage);
    }
    // Touch e_0 so e_1 becomes the least recently used entry.
    assert.ok(loadOfflineExpenseDetail('u1', 'g1', 'e_0', storage));
    saveOfflineExpenseDetail('u1', 'g1', makeDetail('e_new'), storage);
    assert.ok(loadOfflineExpenseDetail('u1', 'g1', 'e_0', storage));
    assert.equal(loadOfflineExpenseDetail('u1', 'g1', 'e_1', storage), null);

    // Simulate quota rejection on > 15 entries.
    const qBase = createMemoryStorage();
    const quotaStorage: Storage = {
      ...qBase,
      get length() {
        return qBase.length;
      },
      clear: () => qBase.clear(),
      getItem: (k) => qBase.getItem(k),
      key: (i) => qBase.key(i),
      removeItem: (k) => qBase.removeItem(k),
      setItem(k, v) {
        const parsed = JSON.parse(v) as { entries?: unknown[] };
        if (parsed.entries && parsed.entries.length > 15) {
          throw new Error('QuotaExceededError');
        }
        qBase.setItem(k, v);
      },
    };
    for (let i = 0; i < 20; i += 1) {
      saveOfflineExpenseDetail('u1', 'g1', makeDetail(`q_${i}`), quotaStorage);
    }
    assert.ok(loadOfflineExpenseDetail('u1', 'g1', 'q_19', quotaStorage));
  });
});
