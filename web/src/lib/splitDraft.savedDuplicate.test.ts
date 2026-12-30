import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import {
  buildDuplicateExpenseDraft,
  buildSavedSplitDraft,
  compileSplitDraft,
} from './splitDraft.ts';
import { MEMBERS } from './splitDraftTestHelpers.ts';

describe('buildSavedSplitDraft & buildDuplicateExpenseDraft (#346)', () => {
  const twoMembers = MEMBERS.slice(0, 2);
  const baseGroup = {
    currency: 'USD',
    members: twoMembers,
    categories: ['Groceries', 'Dining', 'Household', 'Other'],
    defaultSplitMode: 'equal' as const,
    defaultSplitConfig: {},
    defaultSplitLabel: '50/50',
  };

  it('keeps payer, resets date to today, and preserves fields for a default-split expense', () => {
    const prefill = buildDuplicateExpenseDraft(
      {
        payee: 'Costco',
        description: 'Monthly stock-up',
        paid_by_user_id: 'u2',
        category: 'groceries',
        icon: '🛒',
        tags: ['bulk', 'household'],
        metadata: { warehouse: '421' },
        amount_minor: 14250,
        original_currency: undefined,
        original_amount_minor: undefined,
        split_mode: 'equal',
        splits: [
          { user_id: 'u1', user_name: 'Alex', owed_minor: 7125, share_value: 1 },
          { user_id: 'u2', user_name: 'Jordan', owed_minor: 7125, share_value: 1 },
        ],
        items: [],
        tax_minor: 0,
        tip_minor: 0,
      },
      baseGroup,
      'u1',
      '2026-12-28',
    );

    assert.equal(prefill.payee, 'Costco');
    assert.equal(prefill.description, 'Monthly stock-up');
    assert.equal(prefill.paidBy, 'u2');
    assert.equal(prefill.expenseDate, '2026-12-28');
    assert.equal(prefill.currency, 'USD');
    assert.equal(prefill.isForeign, false);
    assert.equal(prefill.amountDollars, '142.50');
    assert.equal(prefill.category, 'Groceries');
    assert.equal(prefill.icon, '🛒');
    assert.equal(prefill.tagsText, 'bulk, household');
    assert.deepEqual(prefill.metadata, { warehouse: '421' });
    assert.equal(prefill.overrideSplit, false);
    assert.equal(prefill.openMoreOptions, false);
  });

  it('marks custom percent splits as overrideSplit', () => {
    const prefill = buildDuplicateExpenseDraft(
      {
        payee: 'Target',
        description: 'Supplies',
        paid_by_user_id: 'u2',
        category: 'Household',
        icon: '',
        tags: [],
        metadata: {},
        amount_minor: 10000,
        split_mode: 'percent',
        splits: [
          { user_id: 'u1', user_name: 'Alex', owed_minor: 7000, share_value: 70 },
          { user_id: 'u2', user_name: 'Jordan', owed_minor: 3000, share_value: 30 },
        ],
        items: [],
        tax_minor: 0,
        tip_minor: 0,
      },
      baseGroup,
      'u1',
      '2026-12-28',
    );

    assert.equal(prefill.overrideSplit, true);
    assert.equal(prefill.splitDraft.mode, 'percent');
    assert.deepEqual(prefill.splitDraft.percents, { u1: '70', u2: '30' });
  });

  it('strips server item IDs, keeps proportional/negative items, tax/tip, and cleans archived/redundant item categories', () => {
    const savedForEdit = buildSavedSplitDraft(
      {
        split_mode: 'itemized',
        amount_minor: 3750,
        tax_minor: 250,
        tip_minor: 500,
        splits: [
          { user_id: 'u1', user_name: 'Alex', owed_minor: 2250, share_value: 0 },
          { user_id: 'u2', user_name: 'Jordan', owed_minor: 1500, share_value: 0 },
        ],
        items: [
          {
            id: 'srv-1',
            name: 'Milk',
            amount_minor: 1000,
            quantity: 1,
            assigned_user_ids: ['u1', 'deleted-member'],
            category: 'Groceries',
            allocation_mode: 'assigned',
          },
          {
            id: 'srv-2',
            name: 'Soap',
            amount_minor: 2000,
            quantity: 2,
            assigned_user_ids: ['u2'],
            category: 'ArchivedCat',
            allocation_mode: 'assigned',
          },
          {
            id: 'srv-3',
            name: 'Member Coupon',
            amount_minor: -500,
            quantity: 1,
            assigned_user_ids: [],
            allocation_mode: 'proportional',
          },
          {
            id: 'srv-4',
            name: 'Bag Fee',
            amount_minor: 500,
            quantity: 1,
            assigned_user_ids: [],
            category: 'Household',
            allocation_mode: 'proportional',
          },
        ],
      },
      twoMembers,
      'USD',
    );
    const [saved0] = savedForEdit.items;
    assert.ok(saved0);
    assert.equal(saved0.id, 'srv-1');

    const prefill = buildDuplicateExpenseDraft(
      {
        payee: 'Whole Foods',
        description: 'Weekly shop',
        paid_by_user_id: 'u2',
        category: 'Groceries',
        icon: '',
        tags: ['food'],
        metadata: {},
        amount_minor: 3750,
        split_mode: 'itemized',
        splits: [
          { user_id: 'u1', user_name: 'Alex', owed_minor: 2250, share_value: 0 },
          { user_id: 'u2', user_name: 'Jordan', owed_minor: 1500, share_value: 0 },
        ],
        items: [
          {
            id: 'srv-1',
            name: 'Milk',
            amount_minor: 1000,
            quantity: 1,
            assigned_user_ids: ['u1', 'deleted-member'],
            category: 'Groceries',
            allocation_mode: 'assigned',
          },
          {
            id: 'srv-2',
            name: 'Soap',
            amount_minor: 2000,
            quantity: 2,
            assigned_user_ids: ['u2'],
            category: 'ArchivedCat',
            allocation_mode: 'assigned',
          },
          {
            id: 'srv-3',
            name: 'Member Coupon',
            amount_minor: -500,
            quantity: 1,
            assigned_user_ids: [],
            allocation_mode: 'proportional',
          },
          {
            id: 'srv-4',
            name: 'Bag Fee',
            amount_minor: 500,
            quantity: 1,
            assigned_user_ids: [],
            category: 'Household',
            allocation_mode: 'proportional',
          },
        ],
        tax_minor: 250,
        tip_minor: 500,
      },
      baseGroup,
      'u1',
      '2026-12-28',
    );

    assert.equal(prefill.overrideSplit, true);
    assert.equal(prefill.openMoreOptions, true);
    assert.equal(prefill.splitDraft.taxDollars, '2.50');
    assert.equal(prefill.splitDraft.tipDollars, '5.00');
    assert.equal(prefill.splitDraft.items.length, 4);
    for (const item of prefill.splitDraft.items) {
      assert.equal(item.id, undefined);
      assert.match(item.key, /^dup-item-/);
    }
    const [p0, p1, p2, p3] = prefill.splitDraft.items;
    assert.ok(p0);
    assert.ok(p1);
    assert.ok(p2);
    assert.ok(p3);
    assert.deepEqual(p0.assignedUserIds, ['u1']);
    assert.equal(p0.category, '');
    assert.equal(p1.category, '');
    assert.equal(p2.dollars, '-5.00');
    assert.equal(p2.allocationMode, 'proportional');
    assert.equal(p3.category, 'Household');
    assert.equal(p3.allocationMode, 'proportional');

    const compiled = compileSplitDraft(prefill.splitDraft, twoMembers, null, 'USD', 'u2');
    assert.equal(compiled.error, undefined);
    assert.equal(
      compiled.payload?.items?.every((it) => it.id === undefined),
      true,
    );
  });

  it('preserves foreign currency and amount while skipping line items and handling archived category / removed payer', () => {
    const prefill = buildDuplicateExpenseDraft(
      {
        payee: 'Ichiran Ramen',
        description: 'Dinner in Tokyo',
        paid_by_user_id: 'departed-user',
        category: 'OldTravelCategory',
        icon: '🍜',
        tags: ['japan'],
        metadata: { city: 'Tokyo' },
        amount_minor: 3200,
        original_currency: 'JPY',
        original_amount_minor: 5000,
        split_mode: 'shares',
        splits: [
          { user_id: 'u1', user_name: 'Alex', owed_minor: 2133, share_value: 2 },
          { user_id: 'u2', user_name: 'Jordan', owed_minor: 1067, share_value: 1 },
        ],
        items: [],
        tax_minor: 0,
        tip_minor: 0,
      },
      baseGroup,
      'u1',
      '2026-12-28',
    );

    assert.equal(prefill.isForeign, true);
    assert.equal(prefill.currency, 'JPY');
    assert.equal(prefill.amountDollars, '5000');
    assert.equal(prefill.paidBy, 'u1');
    assert.equal(prefill.category, '');
    assert.equal(prefill.icon, '🍜');
    assert.equal(prefill.tagsText, 'japan');
    assert.equal(prefill.overrideSplit, true);
    assert.equal(prefill.splitDraft.mode, 'shares');
    assert.deepEqual(prefill.splitDraft.shares, { u1: '2', u2: '1' });
    assert.equal(prefill.openMoreOptions, false);
  });

  it('rebuilds saved split drafts across equal subset, percent, shares, exact, personal, and stored items', () => {
    const eqSubset = buildSavedSplitDraft(
      {
        split_mode: 'equal',
        amount_minor: 3000,
        tax_minor: 0,
        tip_minor: 0,
        splits: [
          { user_id: 'u1', user_name: 'Alex', owed_minor: 1500, share_value: 1 },
          { user_id: 'u3', user_name: 'Sam', owed_minor: 1500, share_value: 1 },
        ],
        items: [],
      },
      MEMBERS,
      'USD',
    );
    assert.equal(eqSubset.mode, 'equal');
    assert.deepEqual(eqSubset.participants, ['u1', 'u3']);

    const pct = buildSavedSplitDraft(
      {
        split_mode: 'percent',
        amount_minor: 10000,
        tax_minor: 0,
        tip_minor: 0,
        splits: [
          { user_id: 'u1', user_name: 'Alex', owed_minor: 6000, share_value: 60 },
          { user_id: 'u2', user_name: 'Jordan', owed_minor: 4000, share_value: 40 },
        ],
        items: [],
      },
      twoMembers,
      'USD',
    );
    assert.equal(pct.mode, 'percent');
    assert.deepEqual(pct.percents, { u1: '60', u2: '40' });

    const shares = buildSavedSplitDraft(
      {
        split_mode: 'shares',
        amount_minor: 9000,
        tax_minor: 0,
        tip_minor: 0,
        splits: [
          { user_id: 'u1', user_name: 'Alex', owed_minor: 6000, share_value: 2 },
          { user_id: 'u2', user_name: 'Jordan', owed_minor: 3000, share_value: 1 },
        ],
        items: [],
      },
      twoMembers,
      'USD',
    );
    assert.equal(shares.mode, 'shares');
    assert.deepEqual(shares.shares, { u1: '2', u2: '1' });

    const exact = buildSavedSplitDraft(
      {
        split_mode: 'exact',
        amount_minor: 5000,
        tax_minor: 0,
        tip_minor: 0,
        splits: [
          { user_id: 'u1', user_name: 'Alex', owed_minor: 3250, share_value: 3250 },
          { user_id: 'u2', user_name: 'Jordan', owed_minor: 1750, share_value: 1750 },
        ],
        items: [],
      },
      twoMembers,
      'USD',
    );
    assert.equal(exact.mode, 'exact');
    assert.deepEqual(exact.exacts, { u1: '32.50', u2: '17.50' });

    const personal = buildSavedSplitDraft(
      {
        split_mode: 'personal',
        amount_minor: 2200,
        tax_minor: 0,
        tip_minor: 0,
        splits: [{ user_id: 'u1', user_name: 'Alex', owed_minor: 2200, share_value: 1 }],
        items: [],
      },
      twoMembers,
      'USD',
    );
    assert.equal(personal.mode, 'personal');

    const withStoredItems = buildSavedSplitDraft(
      {
        split_mode: 'equal',
        amount_minor: 1500,
        tax_minor: 100,
        tip_minor: 200,
        splits: [
          { user_id: 'u1', user_name: 'Alex', owed_minor: 750, share_value: 1 },
          { user_id: 'u2', user_name: 'Jordan', owed_minor: 750, share_value: 1 },
        ],
        items: [
          {
            id: 'stored-1',
            name: 'Coffee Beans',
            amount_minor: 1200,
            quantity: 1,
            assigned_user_ids: [],
            allocation_mode: 'assigned',
          },
        ],
      },
      twoMembers,
      'USD',
    );
    assert.equal(withStoredItems.mode, 'equal');
    assert.equal(withStoredItems.includeItems, true);
    const [stored0] = withStoredItems.items;
    assert.ok(stored0);
    assert.equal(stored0.id, 'stored-1');
    assert.equal(withStoredItems.taxDollars, '1.00');
    assert.equal(withStoredItems.tipDollars, '2.00');
  });

  it('preserves explicit parent-matching category on positive proportional items', () => {
    const prefill = buildDuplicateExpenseDraft(
      {
        payee: 'Market',
        description: 'Produce & delivery',
        paid_by_user_id: 'u1',
        category: 'Groceries',
        icon: '',
        tags: [],
        metadata: {},
        amount_minor: 2500,
        split_mode: 'itemized',
        splits: [
          { user_id: 'u1', user_name: 'Alex', owed_minor: 1250, share_value: 0 },
          { user_id: 'u2', user_name: 'Jordan', owed_minor: 1250, share_value: 0 },
        ],
        items: [
          {
            id: 'p-1',
            name: 'Apples',
            amount_minor: 2000,
            quantity: 1,
            assigned_user_ids: ['u1', 'u2'],
            category: 'Groceries',
            allocation_mode: 'assigned',
          },
          {
            id: 'p-2',
            name: 'Delivery Fee',
            amount_minor: 500,
            quantity: 1,
            assigned_user_ids: [],
            category: 'groceries',
            allocation_mode: 'proportional',
          },
        ],
        tax_minor: 0,
        tip_minor: 0,
      },
      baseGroup,
      'u1',
      '2026-12-28',
    );

    const [p0, p1] = prefill.splitDraft.items;
    assert.ok(p0);
    assert.ok(p1);
    assert.equal(p0.category, '');
    assert.equal(p1.allocationMode, 'proportional');
    assert.equal(p1.category, 'Groceries');
  });

  it('sets overrideSplit for personal and exact splits', () => {
    const personalPrefill = buildDuplicateExpenseDraft(
      {
        payee: 'Cafe',
        description: 'Solo lunch',
        paid_by_user_id: 'u2',
        category: 'Dining',
        icon: '',
        tags: [],
        metadata: {},
        amount_minor: 1800,
        split_mode: 'personal',
        splits: [{ user_id: 'u2', user_name: 'Jordan', owed_minor: 1800, share_value: 1 }],
        items: [],
        tax_minor: 0,
        tip_minor: 0,
      },
      baseGroup,
      'u1',
      '2026-12-28',
    );
    assert.equal(personalPrefill.overrideSplit, true);
    assert.equal(personalPrefill.splitDraft.mode, 'personal');

    const exactPrefill = buildDuplicateExpenseDraft(
      {
        payee: 'Hardware Store',
        description: 'Tools',
        paid_by_user_id: 'u1',
        category: 'Household',
        icon: '',
        tags: [],
        metadata: {},
        amount_minor: 4500,
        split_mode: 'exact',
        splits: [
          { user_id: 'u1', user_name: 'Alex', owed_minor: 3000, share_value: 3000 },
          { user_id: 'u2', user_name: 'Jordan', owed_minor: 1500, share_value: 1500 },
        ],
        items: [],
        tax_minor: 0,
        tip_minor: 0,
      },
      baseGroup,
      'u1',
      '2026-12-28',
    );
    assert.equal(exactPrefill.overrideSplit, true);
    assert.equal(exactPrefill.splitDraft.mode, 'exact');
    assert.equal(exactPrefill.openMoreOptions, false);
  });

  it('handles FX + itemized downgrade, FX + exact auto-expand, and default split with stored items', () => {
    const fxItemized = buildDuplicateExpenseDraft(
      {
        payee: 'Tokyo Mart',
        description: 'Snacks',
        paid_by_user_id: 'u1',
        category: 'Groceries',
        icon: '',
        tags: [],
        metadata: {},
        amount_minor: 1300,
        original_currency: 'JPY',
        original_amount_minor: 2000,
        split_mode: 'itemized',
        splits: [
          { user_id: 'u1', user_name: 'Alex', owed_minor: 650, share_value: 0 },
          { user_id: 'u2', user_name: 'Jordan', owed_minor: 650, share_value: 0 },
        ],
        items: [
          {
            id: 'fx-it-1',
            name: 'Matcha',
            amount_minor: 1000,
            quantity: 1,
            assigned_user_ids: ['u1', 'u2'],
            allocation_mode: 'assigned',
          },
        ],
        tax_minor: 100,
        tip_minor: 200,
      },
      baseGroup,
      'u1',
      '2026-12-28',
    );
    assert.equal(fxItemized.isForeign, true);
    assert.equal(fxItemized.currency, 'JPY');
    assert.equal(fxItemized.amountDollars, '2000');
    assert.equal(fxItemized.splitDraft.mode, 'equal');
    assert.equal(fxItemized.splitDraft.includeItems, false);
    assert.equal(fxItemized.splitDraft.taxDollars, '0.00');
    assert.equal(fxItemized.splitDraft.tipDollars, '0.00');
    assert.equal(fxItemized.openMoreOptions, false);

    const fxExact = buildDuplicateExpenseDraft(
      {
        payee: 'Shinkansen',
        description: 'Tickets',
        paid_by_user_id: 'u1',
        category: 'Other',
        icon: '',
        tags: [],
        metadata: {},
        amount_minor: 6500,
        original_currency: 'JPY',
        original_amount_minor: 10000,
        split_mode: 'exact',
        splits: [
          { user_id: 'u1', user_name: 'Alex', owed_minor: 4000, share_value: 4000 },
          { user_id: 'u2', user_name: 'Jordan', owed_minor: 2500, share_value: 2500 },
        ],
        items: [],
        tax_minor: 0,
        tip_minor: 0,
      },
      baseGroup,
      'u1',
      '2026-12-28',
    );
    assert.equal(fxExact.isForeign, true);
    assert.equal(fxExact.overrideSplit, true);
    assert.equal(fxExact.openMoreOptions, true);

    const defaultWithStored = buildDuplicateExpenseDraft(
      {
        payee: 'Trader Joe’s',
        description: 'Groceries',
        paid_by_user_id: 'u1',
        category: 'Groceries',
        icon: '',
        tags: [],
        metadata: {},
        amount_minor: 1500,
        split_mode: 'equal',
        splits: [
          { user_id: 'u1', user_name: 'Alex', owed_minor: 750, share_value: 1 },
          { user_id: 'u2', user_name: 'Jordan', owed_minor: 750, share_value: 1 },
        ],
        items: [
          {
            id: 'st-1',
            name: 'Pasta',
            amount_minor: 1500,
            quantity: 1,
            assigned_user_ids: [],
            allocation_mode: 'assigned',
          },
        ],
        tax_minor: 0,
        tip_minor: 0,
      },
      baseGroup,
      'u1',
      '2026-12-28',
    );
    assert.equal(defaultWithStored.overrideSplit, false);
    assert.equal(defaultWithStored.openMoreOptions, true);
    assert.equal(defaultWithStored.splitDraft.includeItems, true);
    const [defaultItem0] = defaultWithStored.splitDraft.items;
    assert.ok(defaultItem0);
    assert.equal(defaultItem0.id, undefined);
  });
});
