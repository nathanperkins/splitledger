import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  clearOtherUsersLocalDrafts,
  clearUserLocalDrafts,
  countLocalDrafts,
  loadLocalDrafts,
  localDraftsStorageKey,
  MAX_LOCAL_DRAFTS,
  removeLocalDraft,
  upsertLocalDraft,
  type LocalDraftItem,
  type LocalEditExpenseDraft,
  type LocalExpenseDraft,
  type LocalRefundDraft,
  type LocalSettlementDraft,
} from './localDrafts.ts';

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

function makeExpenseDraft(id: string, groupId = 'g1'): LocalExpenseDraft {
  return {
    id,
    kind: 'expense',
    groupId,
    createdAt: '2026-12-30T10:00:00.000Z',
    updatedAt: '2026-12-30T10:00:00.000Z',
    currency: 'USD',
    summaryTitle: 'Coffee Shop',
    amountMinor: 1250,
    payload: {
      payee: 'Coffee Shop',
      description: 'Latte',
      amount_minor: 1250,
      currency: 'USD',
      expense_date: '2026-12-30',
      paid_by_user_id: 'u1',
      receipt_uri: 'local://should-strip',
      receipt_uris: ['local://should-strip'],
    },
  };
}

function makeSettlementDraft(id: string): LocalSettlementDraft {
  return {
    id,
    kind: 'settlement',
    groupId: 'g1',
    createdAt: '2026-12-30T10:00:00.000Z',
    updatedAt: '2026-12-30T10:00:00.000Z',
    currency: 'USD',
    summaryTitle: 'Alex → Jordan',
    amountMinor: 4200,
    fromUserName: 'Alex',
    toUserName: 'Jordan',
    baseBalanceMinor: 4200,
    baseSnapshotSavedAt: '2026-12-30T09:00:00.000Z',
    payload: {
      from_user_id: 'u1',
      to_user_id: 'u2',
      amount_minor: 4200,
      currency: 'USD',
      method: 'venmo',
      settled_date: '2026-12-30',
      note: 'Rent split',
    },
  };
}

function makeRefundDraft(id: string, expenseId = 'e1'): LocalRefundDraft {
  return {
    id,
    kind: 'refund',
    groupId: 'g1',
    expenseId,
    expenseTitle: 'Target',
    baseUpdatedAt: '2026-12-29T12:00:00.000Z',
    baseRemainingRefundableMinor: 5000,
    fromOfflineSummary: false,
    createdAt: '2026-12-30T10:00:00.000Z',
    updatedAt: '2026-12-30T10:00:00.000Z',
    currency: 'USD',
    summaryTitle: 'Refund: Target',
    amountMinor: 1500,
    payload: {
      mode: 'proportional',
      status: 'confirmed',
      refund_date: '2026-12-30',
      received_by_user_id: 'u1',
      amount_minor: 1500,
      receipt_uri: 'local://strip-me',
      receipt_uris: ['local://strip-me'],
    },
  };
}

describe('localDrafts', () => {
  it('persists and loads all 5 draft kinds while stripping receipts and emails', () => {
    const storage = createMemoryStorage();
    const editDraft: LocalEditExpenseDraft = {
      id: 'draft_edit_1',
      kind: 'edit_expense',
      groupId: 'g1',
      expenseId: 'e2',
      expenseTitle: 'Groceries',
      baseUpdatedAt: '2026-12-28T00:00:00.000Z',
      fromOfflineSummary: true,
      createdAt: '2026-12-30T10:00:00.000Z',
      updatedAt: '2026-12-30T10:00:00.000Z',
      currency: 'USD',
      summaryTitle: 'Edit: Groceries',
      amountMinor: 8800,
      payload: {
        payee: 'Market',
        description: 'Weekly groceries',
        amount_minor: 8800,
        metadata: { email: 'secret@example.com', note: 'kept' } as Record<string, string>,
      },
    };
    const deleteDraft: LocalDraftItem = {
      id: 'draft_del_1',
      kind: 'delete_expense',
      groupId: 'g1',
      expenseId: 'e3',
      expenseTitle: 'Duplicate charge',
      expenseDate: '2026-12-27',
      originalAmountMinor: 1999,
      baseUpdatedAt: '2026-12-27T11:00:00.000Z',
      fromOfflineSummary: false,
      createdAt: '2026-12-30T10:00:00.000Z',
      updatedAt: '2026-12-30T10:00:00.000Z',
      currency: 'USD',
      summaryTitle: 'Delete: Duplicate charge',
      amountMinor: 1999,
    };

    for (const draft of [
      makeExpenseDraft('draft_exp_1'),
      makeSettlementDraft('draft_set_1'),
      makeRefundDraft('draft_ref_1'),
      editDraft,
      deleteDraft,
    ]) {
      const res = upsertLocalDraft('u1', draft, storage);
      assert.equal(res.ok, true);
    }

    const raw = storage.getItem(localDraftsStorageKey('u1')) ?? '';
    assert.equal(raw.includes('secret@example.com'), false);
    assert.equal(raw.includes('local://should-strip'), false);
    assert.equal(raw.includes('local://strip-me'), false);

    const loaded = loadLocalDrafts('u1', storage);
    assert.equal(loaded.length, 5);
    assert.equal(countLocalDrafts('u1', storage), 5);
  });

  it('deduplicates edit_expense and delete_expense drafts for the same expense', () => {
    const storage = createMemoryStorage();
    const first: LocalEditExpenseDraft = {
      id: 'draft_edit_a',
      kind: 'edit_expense',
      groupId: 'g1',
      expenseId: 'e9',
      expenseTitle: 'Dinner',
      baseUpdatedAt: 't1',
      fromOfflineSummary: false,
      createdAt: '2026-12-30T10:00:00.000Z',
      updatedAt: '2026-12-30T10:00:00.000Z',
      currency: 'USD',
      summaryTitle: 'Edit: Dinner',
      amountMinor: 5000,
      payload: { amount_minor: 5000 },
    };
    const second: LocalEditExpenseDraft = {
      ...first,
      id: 'draft_edit_b',
      amountMinor: 5500,
      payload: { amount_minor: 5500 },
    };

    assert.equal(upsertLocalDraft('u1', first, storage).ok, true);
    const updated = upsertLocalDraft('u1', second, storage);
    assert.equal(updated.ok, true);
    if (updated.ok) {
      assert.equal(updated.items.length, 1);
      assert.equal(updated.saved.id, 'draft_edit_a');
      assert.equal(updated.saved.amountMinor, 5500);
    }
  });

  it('enforces the MAX_LOCAL_DRAFTS cap on new items', () => {
    const storage = createMemoryStorage();
    for (let i = 0; i < MAX_LOCAL_DRAFTS; i += 1) {
      const res = upsertLocalDraft('u1', makeExpenseDraft(`draft_${i}`), storage);
      assert.equal(res.ok, true);
    }
    const overflow = upsertLocalDraft('u1', makeExpenseDraft('draft_overflow'), storage);
    assert.equal(overflow.ok, false);
  });

  it('handles quota errors gracefully and never throws on corrupt storage', () => {
    const base = createMemoryStorage();
    const throwingStorage: Storage = {
      ...base,
      setItem() {
        throw new Error('QuotaExceededError');
      },
      getItem: (k) => base.getItem(k),
      removeItem: (k) => base.removeItem(k),
      key: (i) => base.key(i),
      clear: () => base.clear(),
      get length() {
        return base.length;
      },
    };
    const res = upsertLocalDraft('u1', makeExpenseDraft('draft_q'), throwingStorage);
    assert.equal(res.ok, false);

    base.setItem(localDraftsStorageKey('u1'), '{bad-json');
    assert.deepEqual(loadLocalDrafts('u1', base), []);
    assert.equal(base.getItem(localDraftsStorageKey('u1')), null);
  });

  it('isolates users and clears other users drafts', () => {
    const storage = createMemoryStorage();
    assert.equal(upsertLocalDraft('u1', makeExpenseDraft('d1'), storage).ok, true);
    assert.equal(upsertLocalDraft('u2', makeExpenseDraft('d2'), storage).ok, true);

    assert.equal(countLocalDrafts('u1', storage), 1);
    assert.equal(countLocalDrafts('u2', storage), 1);

    removeLocalDraft('u1', 'd1', storage);
    assert.equal(countLocalDrafts('u1', storage), 0);
    assert.equal(countLocalDrafts('u2', storage), 1);

    assert.equal(upsertLocalDraft('u1', makeExpenseDraft('d1_b'), storage).ok, true);
    clearOtherUsersLocalDrafts('u1', storage);
    assert.equal(countLocalDrafts('u1', storage), 1);
    assert.equal(countLocalDrafts('u2', storage), 0);

    clearUserLocalDrafts('u1', storage);
    assert.equal(countLocalDrafts('u1', storage), 0);
  });

  it('deduplicates delete_expense drafts, allows updating at cap, filters invalid entries, and cleans bad metadata', () => {
    const storage = createMemoryStorage();
    const d1: LocalDraftItem = {
      id: 'del_1',
      kind: 'delete_expense',
      groupId: 'g1',
      expenseId: 'e_del',
      expenseTitle: 'Item A',
      expenseDate: '2026-12-20',
      originalAmountMinor: 1000,
      baseUpdatedAt: 't1',
      fromOfflineSummary: false,
      createdAt: '2026-12-20T00:00:00.000Z',
      updatedAt: '2026-12-20T00:00:00.000Z',
      currency: 'USD',
      summaryTitle: 'Delete: Item A',
      amountMinor: 1000,
    };
    assert.equal(upsertLocalDraft('u1', d1, storage).ok, true);
    const d2 = upsertLocalDraft('u1', { ...d1, id: 'del_2', originalAmountMinor: 1200 }, storage);
    assert.equal(d2.ok, true);
    if (d2.ok) {
      assert.equal(d2.items.length, 1);
      assert.equal(d2.saved.id, 'del_1');
      assert.equal(d2.saved.createdAt, '2026-12-20T00:00:00.000Z');
    }

    // Fill to MAX_LOCAL_DRAFTS, then verify updating an existing item succeeds.
    for (let i = 1; i < MAX_LOCAL_DRAFTS; i += 1) {
      assert.equal(upsertLocalDraft('u1', makeExpenseDraft(`cap_${i}`), storage).ok, true);
    }
    const updAtCap = upsertLocalDraft('u1', makeExpenseDraft('cap_1'), storage);
    assert.equal(updAtCap.ok, true);

    // Array payload and NaN/bad version/userId cleanup.
    storage.setItem(
      localDraftsStorageKey('u_filter'),
      JSON.stringify({
        version: 1,
        userId: 'u_filter',
        items: [makeExpenseDraft('valid_1'), { ...makeExpenseDraft('bad_arr'), payload: [] }],
      }),
    );
    assert.equal(loadLocalDrafts('u_filter', storage).length, 1);

    storage.setItem(
      localDraftsStorageKey('u_badver'),
      JSON.stringify({ version: 2, userId: 'u_badver', items: [] }),
    );
    assert.deepEqual(loadLocalDrafts('u_badver', storage), []);
    assert.equal(storage.getItem(localDraftsStorageKey('u_badver')), null);
  });
});
