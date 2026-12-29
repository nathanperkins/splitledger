import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import type { GroupMemberDTO } from '../api/client.ts';
import {
  applyGroupDefaultToDraft,
  applyItemAmountInputChange,
  buildDuplicateExpenseDraft,
  buildSavedSplitDraft,
  compileSplitDraft,
  compileStoredItems,
  createInitialSplitDraft,
  isDraftMatchingGroupDefault,
  serializeSplitDraft,
  switchSplitDraftMode,
  type GroupDefaultSplitSpec,
} from './splitDraft.ts';

function makeMember(id: string, name: string, email: string): GroupMemberDTO {
  return {
    id,
    name,
    email,
    role: 'member',
    is_stub: false,
    joined_at: '2026-01-01T00:00:00Z',
    avatar_url: '',
    avatar_color: '',
    avatar_emoji: '',
    avatar_photo_url: '',
    venmo_handle: '',
  };
}

const MEMBERS: GroupMemberDTO[] = [
  makeMember('u1', 'Alex', 'alex@example.com'),
  makeMember('u2', 'Jordan', 'jordan@example.com'),
  makeMember('u3', 'Sam', 'sam@example.com'),
];

describe('group default split helpers (#321)', () => {
  it('matches equal default with all members or a configured subset', () => {
    const allDefault: GroupDefaultSplitSpec = {
      mode: 'equal',
      config: {},
      label: 'Equal',
    };
    const draft = createInitialSplitDraft(MEMBERS, 'equal');
    assert.equal(isDraftMatchingGroupDefault(draft, MEMBERS, allDefault), true);

    const subsetDraft = { ...draft, participants: ['u1', 'u2'] };
    assert.equal(isDraftMatchingGroupDefault(subsetDraft, MEMBERS, allDefault), false);

    const subsetDefault: GroupDefaultSplitSpec = {
      mode: 'equal',
      config: { participants: ['u2', 'u1'] },
      label: 'Equal (2)',
    };
    assert.equal(isDraftMatchingGroupDefault(subsetDraft, MEMBERS, subsetDefault), true);
  });

  it('matches percent default within 0.01 tolerance and detects drift', () => {
    const twoMembers = MEMBERS.slice(0, 2);
    const pctDefault: GroupDefaultSplitSpec = {
      mode: 'percent',
      config: { percents: { u1: 60, u2: 40 } },
      label: '60/40',
    };
    const matching = createInitialSplitDraft(twoMembers, 'percent', {
      percents: { u1: 60, u2: 40 },
    });
    assert.equal(isDraftMatchingGroupDefault(matching, twoMembers, pctDefault), true);

    const drifted = {
      ...matching,
      percents: { u1: '50', u2: '50' },
    };
    assert.equal(isDraftMatchingGroupDefault(drifted, twoMembers, pctDefault), false);

    const rounded = {
      ...matching,
      percents: { u1: '60.005', u2: '39.995' },
    };
    assert.equal(isDraftMatchingGroupDefault(rounded, twoMembers, pctDefault), true);
  });

  it('matches shares default and resets from itemized/personal while preserving items', () => {
    const twoMembers = MEMBERS.slice(0, 2);
    const sharesDefault: GroupDefaultSplitSpec = {
      mode: 'shares',
      config: { shares: { u1: 2, u2: 1 } },
      label: '2:1 shares',
    };
    const sharesDraft = createInitialSplitDraft(twoMembers, 'shares', {
      shares: { u1: 2, u2: 1 },
    });
    assert.equal(isDraftMatchingGroupDefault(sharesDraft, twoMembers, sharesDefault), true);

    const itemizedDraft = createInitialSplitDraft(twoMembers, 'itemized', {
      items: [
        {
          id: 'item-1',
          name: 'Coffee',
          amount_minor: 500,
          quantity: 1,
          assigned_user_ids: ['u1'],
          allocation_mode: 'assigned',
        },
      ],
      taxMinor: 45,
      tipMinor: 100,
      currency: 'USD',
    });
    assert.equal(isDraftMatchingGroupDefault(itemizedDraft, twoMembers, sharesDefault), false);

    const reset = applyGroupDefaultToDraft(itemizedDraft, twoMembers, sharesDefault, {
      amountMinor: 645,
      currency: 'USD',
    });
    assert.equal(reset.mode, 'shares');
    assert.deepEqual(reset.shares, { u1: '2', u2: '1' });
    assert.equal(reset.items.length, 1);
    assert.equal(reset.items[0].id, 'item-1');
    assert.equal(reset.taxDollars, '0.45');
    assert.equal(reset.tipDollars, '1.00');
    assert.equal(isDraftMatchingGroupDefault(reset, twoMembers, sharesDefault), true);
  });

  it('resets personal split back to group percent default', () => {
    const twoMembers = MEMBERS.slice(0, 2);
    const pctDefault: GroupDefaultSplitSpec = {
      mode: 'percent',
      config: { percents: { u1: 70, u2: 30 } },
      label: '70/30',
    };
    const personal = createInitialSplitDraft(twoMembers, 'personal', {
      amountMinor: 1000,
      currency: 'USD',
    });
    assert.equal(isDraftMatchingGroupDefault(personal, twoMembers, pctDefault), false);

    const reset = applyGroupDefaultToDraft(personal, twoMembers, pctDefault, {
      amountMinor: 1000,
      currency: 'USD',
    });
    assert.equal(reset.mode, 'percent');
    assert.deepEqual(reset.percents, { u1: '70', u2: '30' });
    assert.equal(isDraftMatchingGroupDefault(reset, twoMembers, pctDefault), true);
  });
});

describe('applyItemAmountInputChange (#322)', () => {
  it('auto-switches assigned item to proportional and clears assignees/category on negative intent', () => {
    const row = {
      key: 'i1',
      name: 'Coupon',
      dollars: '5.00',
      quantity: '1',
      assignedUserIds: ['u1', 'u2'],
      category: 'Groceries',
      allocationMode: 'assigned' as const,
    };
    const dashOnly = applyItemAmountInputChange(row, '-', 'USD');
    assert.equal(dashOnly.dollars, '-');
    assert.equal(dashOnly.allocationMode, 'proportional');
    assert.deepEqual(dashOnly.assignedUserIds, []);
    assert.equal(dashOnly.category, '');

    const negAmount = applyItemAmountInputChange(row, '-10.00', 'USD');
    assert.equal(negAmount.dollars, '-10.00');
    assert.equal(negAmount.allocationMode, 'proportional');
    assert.deepEqual(negAmount.assignedUserIds, []);
    assert.equal(negAmount.category, '');
  });

  it('keeps assigned mode, assignees, and category intact for non-negative values', () => {
    const row = {
      key: 'i1',
      name: 'Apples',
      dollars: '',
      quantity: '1',
      assignedUserIds: ['u1'],
      category: 'Groceries',
      allocationMode: 'assigned' as const,
    };
    const updated = applyItemAmountInputChange(row, '12.50', 'USD');
    assert.equal(updated.dollars, '12.50');
    assert.equal(updated.allocationMode, 'assigned');
    assert.deepEqual(updated.assignedUserIds, ['u1']);
    assert.equal(updated.category, 'Groceries');
  });

  it('clears explicit category when an already-proportional item becomes negative', () => {
    const row = {
      key: 'i2',
      name: 'Fee',
      dollars: '3.00',
      quantity: '1',
      assignedUserIds: [],
      category: 'Fees',
      allocationMode: 'proportional' as const,
    };
    const neg = applyItemAmountInputChange(row, '-3.00', 'USD');
    assert.equal(neg.allocationMode, 'proportional');
    assert.equal(neg.category, '');
    assert.equal(neg.dollars, '-3.00');

    const dashOnlyProp = applyItemAmountInputChange(row, '-', 'USD');
    assert.equal(dashOnlyProp.allocationMode, 'proportional');
    assert.equal(dashOnlyProp.category, '');
    assert.equal(dashOnlyProp.dollars, '-');

    // Backspacing '-' to a positive value keeps proportional until user switches mode back explicitly.
    const backspaced = applyItemAmountInputChange(dashOnlyProp, '5.00', 'USD');
    assert.equal(backspaced.allocationMode, 'proportional');
    assert.equal(backspaced.dollars, '5.00');
  });
});

describe('non-itemized stored line items (#320)', () => {
  const twoMembers = MEMBERS.slice(0, 2);

  it('compiles stored items with assigned_user_ids: [] and preserves IDs on personal/equal/percent', () => {
    const draft = createInitialSplitDraft(twoMembers, 'personal', {
      items: [
        {
          id: 'orig-1',
          name: 'Spectator Ticket',
          amount_minor: 4000,
          quantity: 1,
          assigned_user_ids: [],
          allocation_mode: 'assigned',
        },
        {
          id: 'orig-2',
          name: 'Promo Credit',
          amount_minor: -500,
          quantity: 1,
          assigned_user_ids: [],
          allocation_mode: 'proportional',
        },
      ],
      taxMinor: 300,
      tipMinor: 200,
      amountMinor: 4000,
      currency: 'USD',
    });
    assert.equal(draft.includeItems, true);

    const personalRes = compileSplitDraft(draft, twoMembers, 4000, 'USD', 'u1', {
      hadInitialItems: true,
    });
    assert.equal(personalRes.error, undefined);
    assert.equal(personalRes.payload?.tax_minor, 300);
    assert.equal(personalRes.payload?.tip_minor, 200);
    assert.equal(personalRes.payload?.items?.length, 2);
    assert.equal(personalRes.payload?.items?.[0].id, 'orig-1');
    assert.deepEqual(personalRes.payload?.items?.[0].assigned_user_ids, []);
    assert.equal(personalRes.payload?.items?.[1].id, 'orig-2');
    assert.equal(personalRes.payload?.items?.[1].allocation_mode, 'proportional');
    assert.deepEqual(personalRes.payload?.items?.[1].assigned_user_ids, []);

    const equalRes = compileSplitDraft(
      { ...draft, mode: 'equal', participants: ['u1', 'u2'] },
      twoMembers,
      4000,
      'USD',
      'u1',
    );
    assert.equal(equalRes.error, undefined);
    assert.equal(equalRes.payload?.items?.length, 2);
    assert.deepEqual(equalRes.payload?.items?.[0].assigned_user_ids, []);

    const pctRes = compileSplitDraft(
      { ...draft, mode: 'percent', percents: { u1: '60', u2: '40' } },
      twoMembers,
      4000,
      'USD',
      'u1',
    );
    assert.equal(pctRes.error, undefined);
    assert.equal(pctRes.payload?.items?.length, 2);
    assert.deepEqual(pctRes.payload?.items?.[0].assigned_user_ids, []);
  });

  it('reports itemsMismatch and itemsTotalMinor when stored items differ from expense total', () => {
    const draft = createInitialSplitDraft(twoMembers, 'personal', {
      items: [
        {
          id: 'orig-1',
          name: 'Ticket',
          amount_minor: 4000,
          quantity: 1,
          assigned_user_ids: [],
        },
      ],
      taxMinor: 305,
      currency: 'USD',
    });
    const res = compileSplitDraft(draft, twoMembers, 5000, 'USD', 'u1');
    assert.equal(res.itemsMismatch, true);
    assert.equal(res.itemsTotalMinor, 4305);
    assert.match(res.error ?? '', /\$43\.05/);
    assert.match(res.error ?? '', /\$50\.00/);
  });

  it('emits items: [] and zero tax/tip when clearing initially stored items', () => {
    const draft = createInitialSplitDraft(twoMembers, 'equal', { currency: 'USD' });
    assert.equal(draft.includeItems, false);

    const cleared = compileSplitDraft(draft, twoMembers, 2000, 'USD', 'u1', {
      hadInitialItems: true,
    });
    assert.equal(cleared.error, undefined);
    assert.deepEqual(cleared.payload?.items, []);
    assert.equal(cleared.payload?.tax_minor, 0);
    assert.equal(cleared.payload?.tip_minor, 0);

    const untouched = compileSplitDraft(draft, twoMembers, 2000, 'USD', 'u1', {
      hadInitialItems: false,
    });
    assert.equal(untouched.error, undefined);
    assert.equal('items' in (untouched.payload ?? {}), false);
    assert.equal('tax_minor' in (untouched.payload ?? {}), false);
    assert.equal('tip_minor' in (untouched.payload ?? {}), false);
  });

  it('rejects proportional stored items without positive regular subtotal', () => {
    const draft = {
      ...createInitialSplitDraft(twoMembers, 'equal', { currency: 'USD' }),
      includeItems: true,
      items: [
        {
          key: 'p1',
          name: 'Discount',
          dollars: '-5.00',
          quantity: '1',
          assignedUserIds: [],
          category: '',
          allocationMode: 'proportional' as const,
        },
      ],
    };
    const res = compileStoredItems(draft, 'USD');
    assert.match(res.error ?? '', /positive subtotal/i);
  });

  it('preserves meaningful items across mode transitions and populates assignees when entering itemized', () => {
    const itemized = createInitialSplitDraft(twoMembers, 'itemized', {
      items: [
        {
          id: 'i1',
          name: 'Lunch',
          amount_minor: 1500,
          quantity: 1,
          assigned_user_ids: ['u1', 'u2'],
          allocation_mode: 'assigned',
        },
      ],
      currency: 'USD',
    });
    const toEqual = switchSplitDraftMode(itemized, 'equal', twoMembers, {
      amountMinor: 1500,
      currency: 'USD',
    });
    assert.equal(toEqual.mode, 'equal');
    assert.equal(toEqual.includeItems, true);
    assert.equal(toEqual.items.length, 1);

    const personalWithItems = createInitialSplitDraft(twoMembers, 'personal', {
      items: [
        {
          id: 'p1',
          name: 'Race Seat',
          amount_minor: 250000,
          quantity: 1,
          assigned_user_ids: [],
          allocation_mode: 'assigned',
        },
      ],
      currency: 'USD',
    });
    const toItemized = switchSplitDraftMode(personalWithItems, 'itemized', twoMembers, {
      amountMinor: 250000,
      currency: 'USD',
    });
    assert.equal(toItemized.mode, 'itemized');
    assert.deepEqual(toItemized.items[0].assignedUserIds, ['u1', 'u2']);

    // Blank itemized placeholder does not mark includeItems or dirty state when switching to equal.
    const blankItemized = createInitialSplitDraft(twoMembers, 'itemized', { currency: 'USD' });
    const blankToEqual = switchSplitDraftMode(blankItemized, 'equal', twoMembers, {
      amountMinor: 1000,
      currency: 'USD',
    });
    assert.equal(blankToEqual.includeItems, false);
    assert.equal(blankToEqual.items.length, 0);
    assert.equal(
      serializeSplitDraft(blankToEqual),
      serializeSplitDraft(createInitialSplitDraft(twoMembers, 'equal', { currency: 'USD' })),
    );
  });

  it('clears orphan tax/tip when leaving itemized with only blank placeholder rows', () => {
    const draft = {
      ...createInitialSplitDraft(twoMembers, 'itemized', { currency: 'USD' }),
      taxDollars: '2.50',
      tipDollars: '1.00',
    };
    const next = switchSplitDraftMode(draft, 'equal', twoMembers, {
      amountMinor: 1000,
      currency: 'USD',
    });
    assert.equal(next.includeItems, false);
    assert.equal(next.items.length, 0);
    assert.equal(next.taxDollars, '0.00');
    assert.equal(next.tipDollars, '0.00');
  });

  it('round-trips personal -> itemized -> personal without false dirty state or losing IDs', () => {
    const original = createInitialSplitDraft(twoMembers, 'personal', {
      items: [
        {
          id: 'keep-1',
          name: 'Ticket',
          amount_minor: 4000,
          quantity: 1,
          assigned_user_ids: [],
          allocation_mode: 'assigned',
        },
      ],
      taxMinor: 305,
      amountMinor: 4305,
      currency: 'USD',
    });
    const toItemized = switchSplitDraftMode(original, 'itemized', twoMembers, {
      amountMinor: 4305,
      currency: 'USD',
    });
    assert.deepEqual(toItemized.items[0].assignedUserIds, ['u1', 'u2']);
    const backToPersonal = switchSplitDraftMode(toItemized, 'personal', twoMembers, {
      amountMinor: 4305,
      currency: 'USD',
    });
    assert.equal(backToPersonal.items[0].id, 'keep-1');
    assert.equal(serializeSplitDraft(backToPersonal), serializeSplitDraft(original));
    const compiled = compileStoredItems(backToPersonal, 'USD');
    assert.equal(compiled.error, undefined);
    assert.deepEqual(compiled.items?.[0].assigned_user_ids, []);
  });

  it('validates compileStoredItems negative assigned, negative proportional category, and preserves proportional IDs', () => {
    const base = createInitialSplitDraft(twoMembers, 'equal', { currency: 'USD' });
    const negAssigned = compileStoredItems(
      {
        ...base,
        includeItems: true,
        items: [
          {
            key: 'a1',
            name: 'Discount',
            dollars: '-5.00',
            quantity: '1',
            assignedUserIds: [],
            category: '',
            allocationMode: 'assigned',
          },
        ],
      },
      'USD',
    );
    assert.match(negAssigned.error ?? '', /proportional/i);

    const negPropCat = compileStoredItems(
      {
        ...base,
        includeItems: true,
        items: [
          {
            key: 'a1',
            name: 'Item',
            dollars: '10.00',
            quantity: '1',
            assignedUserIds: [],
            category: '',
            allocationMode: 'assigned',
          },
          {
            key: 'p1',
            name: 'Coupon',
            dollars: '-2.00',
            quantity: '1',
            assignedUserIds: [],
            category: 'Groceries',
            allocationMode: 'proportional',
          },
        ],
      },
      'USD',
    );
    assert.match(negPropCat.error ?? '', /explicit category/i);

    const validProp = compileStoredItems(
      {
        ...base,
        includeItems: true,
        items: [
          {
            id: 'item-id-1',
            key: 'a1',
            name: 'Item',
            dollars: '10.00',
            quantity: '1',
            assignedUserIds: [],
            category: '',
            allocationMode: 'assigned',
          },
          {
            id: 'prop-id-1',
            key: 'p1',
            name: 'Coupon',
            dollars: '-2.00',
            quantity: '1',
            assignedUserIds: [],
            category: '',
            allocationMode: 'proportional',
          },
        ],
      },
      'USD',
    );
    assert.equal(validProp.error, undefined);
    assert.equal(validProp.items?.[1].id, 'prop-id-1');
    assert.equal(validProp.itemsTotalMinor, 800);
  });

  it('handles applyGroupDefaultToDraft blank itemized placeholder and empty maps / stale IDs in isDraftMatchingGroupDefault', () => {
    const pctDefault: GroupDefaultSplitSpec = {
      mode: 'percent',
      config: { percents: { u1: 50, u2: 50 } },
      label: '50/50',
    };
    const blankItemized = createInitialSplitDraft(twoMembers, 'itemized', { currency: 'USD' });
    const resetBlank = applyGroupDefaultToDraft(blankItemized, twoMembers, pctDefault, {
      amountMinor: 1000,
      currency: 'USD',
    });
    assert.equal(resetBlank.includeItems, false);
    assert.equal(resetBlank.items.length, 0);

    const eqWithItems = createInitialSplitDraft(twoMembers, 'equal', {
      items: [{ id: 'e1', name: 'Tea', amount_minor: 500, quantity: 1, assigned_user_ids: [] }],
      currency: 'USD',
    });
    const resetEqItems = applyGroupDefaultToDraft(eqWithItems, twoMembers, pctDefault, {
      amountMinor: 500,
      currency: 'USD',
    });
    assert.equal(resetEqItems.includeItems, true);
    assert.equal(resetEqItems.items[0].id, 'e1');

    // Empty percents/shares map defaults missing members to 0, whereas undefined falls back to equal/1.
    const equalPctDraft = createInitialSplitDraft(twoMembers, 'percent', { currency: 'USD' });
    assert.equal(
      isDraftMatchingGroupDefault(equalPctDraft, twoMembers, {
        mode: 'percent',
        config: {},
        label: '50/50',
      }),
      true,
    );
    assert.equal(
      isDraftMatchingGroupDefault(equalPctDraft, twoMembers, {
        mode: 'percent',
        config: { percents: {} },
        label: '0/0',
      }),
      false,
    );

    // Stale member IDs in participants are ignored cleanly.
    const staleEqDefault: GroupDefaultSplitSpec = {
      mode: 'equal',
      config: { participants: ['u1', 'deleted-user'] },
      label: 'Equal',
    };
    const u1Only = { ...createInitialSplitDraft(twoMembers, 'equal'), participants: ['u1'] };
    assert.equal(isDraftMatchingGroupDefault(u1Only, twoMembers, staleEqDefault), true);
  });
});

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
    assert.equal(savedForEdit.items[0].id, 'srv-1');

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
    assert.deepEqual(prefill.splitDraft.items[0].assignedUserIds, ['u1']);
    assert.equal(prefill.splitDraft.items[0].category, '');
    assert.equal(prefill.splitDraft.items[1].category, '');
    assert.equal(prefill.splitDraft.items[2].dollars, '-5.00');
    assert.equal(prefill.splitDraft.items[2].allocationMode, 'proportional');
    assert.equal(prefill.splitDraft.items[3].category, 'Household');
    assert.equal(prefill.splitDraft.items[3].allocationMode, 'proportional');

    const compiled = compileSplitDraft(prefill.splitDraft, twoMembers, null, 'USD', 'u2');
    assert.equal(compiled.error, undefined);
    assert.equal(compiled.payload?.items?.every((it) => it.id === undefined), true);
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
    assert.equal(withStoredItems.items[0].id, 'stored-1');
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

    assert.equal(prefill.splitDraft.items[0].category, '');
    assert.equal(prefill.splitDraft.items[1].allocationMode, 'proportional');
    assert.equal(prefill.splitDraft.items[1].category, 'Groceries');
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
    assert.equal(defaultWithStored.splitDraft.items[0].id, undefined);
  });
});


