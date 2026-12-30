import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import type { ExpenseDetailDTO } from '../api/client.ts';
import {
  computeItemizedAllocationBigInt,
  minorToInputValue,
  parseSignedDecimalToMinor,
} from './money.ts';
import { computeItemsRefundPreview, computeSingleItemDefaultMinor } from './refunds.ts';

describe('proportional line items (propNet parity with Go)', () => {
  it('allocates tax + tip + proportional items in a single netted pass', () => {
    const res = computeItemizedAllocationBigInt(
      ['Alex', 'Jordan', 'Sam'],
      [
        { amountMinor: 1000, assignedUserIds: ['Alex'] },
        { amountMinor: 1000, assignedUserIds: ['Jordan'] },
        { amountMinor: 1000, assignedUserIds: ['Sam'] },
        { amountMinor: 50, assignedUserIds: [], allocationMode: 'proportional' },
        { amountMinor: 10, assignedUserIds: [], allocationMode: 'proportional' },
      ],
      40,
      1,
    );
    assert.equal(res.subtotalSumMinor, 3000);
    assert.equal(res.propNetMinor, 101);
    assert.equal(res.grandTotalMinor, 3101);
    // 101 split 3 ways -> 34 (Alex), 34 (Jordan), 33 (Sam)
    assert.ok(res.byUser.Alex);
    assert.ok(res.byUser.Jordan);
    assert.ok(res.byUser.Sam);
    assert.equal(res.byUser.Alex.totalMinor, 1034);
    assert.equal(res.byUser.Jordan.totalMinor, 1034);
    assert.equal(res.byUser.Sam.totalMinor, 1033);
  });

  it('matches Go netted tax+tip rounding without proportional items and populates prop fields', () => {
    const res = computeItemizedAllocationBigInt(
      ['Alex', 'Jordan', 'Sam'],
      [
        { amountMinor: 1000, assignedUserIds: ['Alex'] },
        { amountMinor: 1000, assignedUserIds: ['Jordan'] },
        { amountMinor: 1000, assignedUserIds: ['Sam'] },
      ],
      100,
      1,
    );
    assert.equal(res.propNetMinor, 101);
    assert.equal(res.grandTotalMinor, 3101);
    assert.ok(res.byUser.Alex);
    assert.ok(res.byUser.Jordan);
    assert.ok(res.byUser.Sam);
    assert.equal(res.byUser.Alex.taxMinor, 0);
    assert.equal(res.byUser.Alex.tipMinor, 0);
    assert.equal(res.byUser.Alex.propMinor, 34);
    assert.equal(res.byUser.Alex.totalMinor, 1034);
    assert.equal(res.byUser.Jordan.propMinor, 34);
    assert.equal(res.byUser.Jordan.totalMinor, 1034);
    assert.equal(res.byUser.Sam.propMinor, 33);
    assert.equal(res.byUser.Sam.totalMinor, 1033);

    // Weighted parity: 1000/2000/3000 with propNet=101 -> 17/34/50.
    // Exact: Alex = 101/6 = 16.833..., Jordan = 202/6 = 33.666..., Sam = 303/6 = 50.5.
    // Remainders: Alex 5/6, Jordan 4/6, Sam 3/6 -> leftover 2 go to Alex & Jordan.
    const weighted = computeItemizedAllocationBigInt(
      ['Alex', 'Jordan', 'Sam'],
      [
        { amountMinor: 1000, assignedUserIds: ['Alex'] },
        { amountMinor: 2000, assignedUserIds: ['Jordan'] },
        { amountMinor: 3000, assignedUserIds: ['Sam'] },
      ],
      101,
      0,
    );
    assert.ok(weighted.byUser.Alex);
    assert.ok(weighted.byUser.Jordan);
    assert.ok(weighted.byUser.Sam);
    assert.equal(weighted.byUser.Alex.taxMinor, 17);
    assert.equal(weighted.byUser.Alex.totalMinor, 1017);
    assert.equal(weighted.byUser.Jordan.taxMinor, 34);
    assert.equal(weighted.byUser.Jordan.totalMinor, 2034);
    assert.equal(weighted.byUser.Sam.taxMinor, 50);
    assert.equal(weighted.byUser.Sam.totalMinor, 3050);
  });

  it('rejects proportional items with assignees or zero assigned subtotal', () => {
    assert.throws(
      () =>
        computeItemizedAllocationBigInt(
          ['Alex'],
          [
            { amountMinor: 1000, assignedUserIds: ['Alex'] },
            { amountMinor: 200, assignedUserIds: ['Alex'], allocationMode: 'proportional' },
          ],
          0,
          0,
        ),
      /cannot be assigned/i,
    );
    assert.throws(
      () =>
        computeItemizedAllocationBigInt(
          ['Alex'],
          [{ amountMinor: 200, assignedUserIds: [], allocationMode: 'proportional' }],
          0,
          0,
        ),
      /positive subtotal/i,
    );
  });

  it('computes item refund defaults using assigned subtotal and propNet', () => {
    const exp = {
      id: 'e1',
      amount_minor: 6000,
      currency: 'USD',
      split_mode: 'itemized',
      tax_minor: 200,
      tip_minor: 100,
      splits: [
        { user_id: 'Alex', user_name: 'Alex', owed_minor: 2400, share_value: 2000 },
        { user_id: 'Sam', user_name: 'Sam', owed_minor: 3600, share_value: 3000 },
      ],
      items: [
        {
          id: 'i1',
          name: 'Shirt',
          amount_minor: 2000,
          quantity: 1,
          assigned_user_ids: ['Alex'],
          allocation_mode: 'assigned',
        },
        {
          id: 'i2',
          name: 'Pants',
          amount_minor: 3000,
          quantity: 1,
          assigned_user_ids: ['Sam'],
          allocation_mode: 'assigned',
        },
        {
          id: 'ship',
          name: 'Shipping',
          amount_minor: 500,
          quantity: 1,
          assigned_user_ids: [],
          allocation_mode: 'proportional',
        },
        {
          id: 'fee',
          name: 'Fee',
          amount_minor: 200,
          quantity: 1,
          assigned_user_ids: [],
          allocation_mode: 'proportional',
        },
      ],
      refundable_items: [
        {
          expense_item_id: 'i1',
          name: 'Shirt',
          amount_minor: 2000,
          quantity: 1,
          refunded_quantity: 0,
          remaining_quantity: 1,
          assigned_user_ids: ['Alex'],
        },
        {
          expense_item_id: 'i2',
          name: 'Pants',
          amount_minor: 3000,
          quantity: 1,
          refunded_quantity: 0,
          remaining_quantity: 1,
          assigned_user_ids: ['Sam'],
        },
      ],
      refunds: [],
    } as unknown as ExpenseDetailDTO;

    // assigned subtotal = 5000, propNet = 200 + 100 + 500 + 200 = 1000 (20%) -> Shirt = 2400
    const [shirt] = exp.refundable_items;
    assert.ok(shirt);
    assert.equal(computeSingleItemDefaultMinor(exp, shirt, 1), 2400);
    const preview = computeItemsRefundPreview(exp, [{ expenseItemId: 'i1', quantity: 1 }], null);
    assert.equal(preview.error, undefined);
    assert.equal(preview.amountMinor, 2400);
    assert.deepEqual(preview.creditedByUser, { Alex: 2400 });
  });

  it('preserves negative sign in minorToInputValue and parses signed decimals', () => {
    assert.equal(minorToInputValue(-1000, 'USD'), '-10.00');
    assert.equal(minorToInputValue(-500, 'JPY'), '-500');
    assert.equal(minorToInputValue(0, 'USD'), '0.00');
    assert.equal(parseSignedDecimalToMinor('-10.00', 'USD'), -1000);
    assert.equal(parseSignedDecimalToMinor('-$10.00', 'USD'), -1000);
    assert.equal(parseSignedDecimalToMinor('-¥500', 'JPY'), -500);
    assert.equal(parseSignedDecimalToMinor('-0.00', 'USD'), 0);
    assert.equal(parseSignedDecimalToMinor('-0', 'JPY'), 0);
    assert.equal(parseSignedDecimalToMinor('--10', 'USD'), null);
    assert.equal(parseSignedDecimalToMinor('-', 'USD'), null);
  });

  it('supports negative proportional coupons with symmetric rounding and cancellation', () => {
    const sym = computeItemizedAllocationBigInt(
      ['a', 'b', 'c'],
      [
        { amountMinor: 1000, assignedUserIds: ['a'] },
        { amountMinor: 1000, assignedUserIds: ['b'] },
        { amountMinor: 1000, assignedUserIds: ['c'] },
        { amountMinor: -100, assignedUserIds: [], allocationMode: 'proportional' },
      ],
      0,
      0,
    );
    assert.equal(sym.propNetMinor, -100);
    assert.equal(sym.grandTotalMinor, 2900);
    assert.ok(sym.byUser.a);
    assert.ok(sym.byUser.b);
    assert.ok(sym.byUser.c);
    assert.equal(sym.byUser.a.totalMinor, 966);
    assert.equal(sym.byUser.b.totalMinor, 967);
    assert.equal(sym.byUser.c.totalMinor, 967);

    const cancel = computeItemizedAllocationBigInt(
      ['a', 'b', 'c'],
      [
        { amountMinor: 1000, assignedUserIds: ['a'] },
        { amountMinor: 1000, assignedUserIds: ['b'] },
        { amountMinor: 1000, assignedUserIds: ['c'] },
        { amountMinor: -100, assignedUserIds: [], allocationMode: 'proportional' },
      ],
      100,
      0,
    );
    assert.equal(cancel.propNetMinor, 0);
    assert.equal(cancel.grandTotalMinor, 3000);
    assert.ok(cancel.byUser.a);
    assert.ok(cancel.byUser.b);
    assert.ok(cancel.byUser.c);
    assert.equal(cancel.byUser.a.totalMinor, 1000);
    assert.equal(cancel.byUser.b.totalMinor, 1000);
    assert.equal(cancel.byUser.c.totalMinor, 1000);

    // Reject negative assigned item and negative proportional item with category.
    assert.throws(
      () =>
        computeItemizedAllocationBigInt(
          ['a'],
          [
            { amountMinor: 1000, assignedUserIds: ['a'] },
            { amountMinor: -100, assignedUserIds: ['a'], allocationMode: 'assigned' },
          ],
          0,
          0,
        ),
      /non-negative/i,
    );
    assert.throws(
      () =>
        computeItemizedAllocationBigInt(
          ['a'],
          [
            { amountMinor: 1000, assignedUserIds: ['a'] },
            {
              amountMinor: -100,
              assignedUserIds: [],
              allocationMode: 'proportional',
              category: 'Shopping',
            },
          ],
          0,
          0,
        ),
      /explicit category/i,
    );
  });

  it('computes refund previews with net proportional discount and steep discount prompt', () => {
    const exp = {
      id: 'e_disc',
      amount_minor: 9000,
      currency: 'USD',
      split_mode: 'itemized',
      tax_minor: 500,
      tip_minor: 0,
      splits: [
        { user_id: 'Alex', user_name: 'Alex', owed_minor: 5400, share_value: 6000 },
        { user_id: 'Sam', user_name: 'Sam', owed_minor: 3600, share_value: 4000 },
      ],
      items: [
        {
          id: 'i1',
          name: 'Jacket',
          amount_minor: 6000,
          quantity: 1,
          assigned_user_ids: ['Alex'],
          allocation_mode: 'assigned',
        },
        {
          id: 'i2',
          name: 'Boots',
          amount_minor: 4000,
          quantity: 1,
          assigned_user_ids: ['Sam'],
          allocation_mode: 'assigned',
        },
        {
          id: 'c1',
          name: 'Coupon',
          amount_minor: -1500,
          quantity: 1,
          assigned_user_ids: [],
          allocation_mode: 'proportional',
        },
      ],
      refundable_items: [
        {
          expense_item_id: 'i1',
          name: 'Jacket',
          amount_minor: 6000,
          quantity: 1,
          refunded_quantity: 0,
          remaining_quantity: 1,
          assigned_user_ids: ['Alex'],
        },
        {
          expense_item_id: 'i2',
          name: 'Boots',
          amount_minor: 4000,
          quantity: 1,
          refunded_quantity: 0,
          remaining_quantity: 1,
          assigned_user_ids: ['Sam'],
        },
      ],
      refunds: [],
    } as unknown as ExpenseDetailDTO;

    const [, boots] = exp.refundable_items;
    assert.ok(boots);
    assert.equal(computeSingleItemDefaultMinor(exp, boots, 1), 3600);
    const preview = computeItemsRefundPreview(exp, [{ expenseItemId: 'i2', quantity: 1 }], null);
    assert.equal(preview.error, undefined);
    assert.equal(preview.amountMinor, 3600);

    const steep = {
      ...exp,
      amount_minor: 100,
      tax_minor: 0,
      items: [
        {
          id: 'i1',
          name: 'Jacket',
          amount_minor: 6000,
          quantity: 1,
          assigned_user_ids: ['Alex'],
          allocation_mode: 'assigned',
        },
        {
          id: 'i2',
          name: 'Boots',
          amount_minor: 4000,
          quantity: 1,
          assigned_user_ids: ['Sam'],
          allocation_mode: 'assigned',
        },
        {
          id: 'c1',
          name: 'Full Coupon',
          amount_minor: -10000,
          quantity: 1,
          assigned_user_ids: [],
          allocation_mode: 'proportional',
        },
      ],
    } as unknown as ExpenseDetailDTO;
    const steepPreview = computeItemsRefundPreview(
      steep,
      [{ expenseItemId: 'i1', quantity: 1 }],
      null,
    );
    assert.match(steepPreview.error ?? '', /explicit refund amount/i);
    const overridePreview = computeItemsRefundPreview(
      steep,
      [{ expenseItemId: 'i1', quantity: 1 }],
      50,
    );
    assert.equal(overridePreview.error, undefined);
    assert.equal(overridePreview.amountMinor, 50);
  });
});
