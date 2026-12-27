import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import type { GroupMemberDTO } from '../api/client.ts';
import {
  applyGroupDefaultToDraft,
  applyItemAmountInputChange,
  compileSplitDraft,
  compileStoredItems,
  createInitialSplitDraft,
  isDraftMatchingGroupDefault,
  serializeSplitDraft,
  switchSplitDraftMode,
  type GroupDefaultSplitSpec,
} from './splitDraft.ts';

const MEMBERS: GroupMemberDTO[] = [
  { id: 'u1', name: 'Alex', email: 'alex@example.com' },
  { id: 'u2', name: 'Jordan', email: 'jordan@example.com' },
  { id: 'u3', name: 'Sam', email: 'sam@example.com' },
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
