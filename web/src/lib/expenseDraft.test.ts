import assert from 'node:assert/strict';
import { afterEach, beforeEach, describe, it } from 'node:test';
import type { SplitDraftState } from '../components/expenses/SplitEditor';
import {
  clearAllExpenseDrafts,
  clearExpenseDraft,
  hasMeaningfulExpenseDraft,
  loadExpenseDraft,
  saveExpenseDraft,
} from './expenseDraft.ts';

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

const emptySplit: SplitDraftState = {
  mode: 'equal',
  participants: ['u_alex'],
  percents: {},
  shares: {},
  exactDollars: {},
  items: [],
  taxDollars: '0.00',
  tipDollars: '0.00',
  includeItems: false,
} as unknown as SplitDraftState;

describe('expenseDraft', () => {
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

  it('skips empty drafts and persists meaningful drafts per user and group', () => {
    const empty = {
      payee: '',
      description: '',
      icon: '',
      iconTouched: false,
      category: '',
      tagsText: '',
      tagsTouched: false,
      expenseDate: '2026-12-28',
      currency: 'USD' as const,
      manualRate: '',
      amountDollars: '',
      paidBy: 'u_alex',
      overrideSplit: false,
      splitDraft: emptySplit,
      comment: '',
      metadataPairs: [],
      repeatMonthly: false,
      repeatFrequency: 'monthly' as const,
      moreOptionsOpen: false,
    };
    assert.equal(hasMeaningfulExpenseDraft(empty), false);
    assert.equal(saveExpenseDraft('u_alex', 'g_1', empty), false);
    assert.equal(loadExpenseDraft('u_alex', 'g_1'), null);

    assert.equal(
      saveExpenseDraft('u_alex', 'g_1', { ...empty, payee: 'Coffee', amountDollars: '6.50' }),
      true,
    );
    const loaded = loadExpenseDraft('u_alex', 'g_1');
    assert.ok(loaded);
    assert.equal(loaded.payee, 'Coffee');
    assert.equal(loaded.amountDollars, '6.50');
    assert.equal(loadExpenseDraft('u_alex', 'g_2'), null);
    assert.equal(loadExpenseDraft('u_sam', 'g_1'), null);
  });

  it('clears individual and all drafts cleanly without touching unrelated keys', () => {
    const storage = (globalThis as { window: { localStorage: Storage } }).window.localStorage;
    storage.setItem('other:key', 'keep');

    const base = {
      payee: 'Lunch',
      description: '',
      icon: '',
      iconTouched: false,
      category: '',
      tagsText: '',
      tagsTouched: false,
      expenseDate: '2026-12-28',
      currency: 'USD' as const,
      manualRate: '',
      amountDollars: '18.00',
      paidBy: 'u_alex',
      overrideSplit: false,
      splitDraft: emptySplit,
      comment: '',
      metadataPairs: [],
      repeatMonthly: false,
      repeatFrequency: 'monthly' as const,
      moreOptionsOpen: false,
    };
    saveExpenseDraft('u_alex', 'g_1', base);
    saveExpenseDraft('u_alex', 'g_2', base);
    clearExpenseDraft('u_alex', 'g_1');
    assert.equal(loadExpenseDraft('u_alex', 'g_1'), null);
    assert.ok(loadExpenseDraft('u_alex', 'g_2'));

    clearAllExpenseDrafts();
    assert.equal(loadExpenseDraft('u_alex', 'g_2'), null);
    assert.equal(storage.getItem('other:key'), 'keep');
  });
});
