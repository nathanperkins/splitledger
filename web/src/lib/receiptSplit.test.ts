import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import type { ExpenseEditFields } from '../api/client.ts';
import {
  applyAttachOnlyPatchGuard,
  buildReceiptSplitPayload,
  shouldOmitEmptyAttachOnlyFields,
  validateNonItemizedReceiptTotal,
} from './receiptSplit.ts';

describe('receiptSplit personal mode helpers', () => {
  it('validates items + tax + tip == total in personal and other non-itemized modes', () => {
    const mismatch = validateNonItemizedReceiptTotal(
      [
        { amountMinor: 1000 },
        { amountMinor: 3000 },
      ],
      400,
      0,
      4500,
      'USD',
    );
    assert.match(mismatch, /\$44\.00.*must match total amount \(\$45\.00\)/);

    const exact = validateNonItemizedReceiptTotal(
      [
        { amountMinor: 1000 },
        { amountMinor: 3000 },
      ],
      400,
      0,
      4400,
      'USD',
    );
    assert.equal(exact, '');

    const noItems = validateNonItemizedReceiptTotal([], 400, 100, 4400, 'USD');
    assert.equal(noItems, '');
  });

  it('builds personal split payload with unassigned items, tax_minor, and tip_minor', () => {
    const payload = buildReceiptSplitPayload({
      isItemizedMode: false,
      allocationGrandTotalMinor: null,
      compiledNonItemizedPayload: {
        split_mode: 'personal',
        amount_minor: 4500,
      },
      parsedItems: [
        {
          name: 'Dish Soap',
          amountMinor: 1000,
          quantity: 1,
          assignedUserIds: ['alex', 'sam'],
          category: 'Household',
        },
        {
          name: 'Running Hat',
          amountMinor: 3000,
          quantity: 1,
          assignedUserIds: ['alex'],
          category: '',
        },
      ],
      parsedAmountMinor: 4500,
      parsedTaxMinor: 400,
      parsedTipMinor: 100,
    });

    assert.deepEqual(payload, {
      split_mode: 'personal',
      amount_minor: 4500,
      tax_minor: 400,
      tip_minor: 100,
      items: [
        {
          name: 'Dish Soap',
          amount_minor: 1000,
          quantity: 1,
          assigned_user_ids: [],
          category: 'Household',
        },
        {
          name: 'Running Hat',
          amount_minor: 3000,
          quantity: 1,
          assigned_user_ids: [],
        },
      ],
    });
  });

  it('preserves items, tax_minor, and tip_minor on personal replace when parsed/entered, while keeping empty attach_only guard', () => {
    const personalWithItems: ExpenseEditFields = {
      split_mode: 'personal',
      amount_minor: 4400,
      tax_minor: 400,
      tip_minor: 0,
      items: [
        { name: 'Dish Soap', amount_minor: 1000, quantity: 1, assigned_user_ids: [] },
      ],
    };
    applyAttachOnlyPatchGuard(personalWithItems, {
      isItemizedMode: false,
      parserMode: 'mock',
      parsedItemsCount: 1,
      parsedTaxMinor: 400,
      parsedTipMinor: 0,
    });
    assert.equal(personalWithItems.tax_minor, 400);
    assert.equal(personalWithItems.tip_minor, 0);
    assert.equal(personalWithItems.items?.length, 1);

    const personalManualAttachOnly: ExpenseEditFields = {
      split_mode: 'personal',
      amount_minor: 1200,
      tax_minor: 100,
      tip_minor: 0,
      items: [],
    };
    applyAttachOnlyPatchGuard(personalManualAttachOnly, {
      isItemizedMode: false,
      parserMode: 'attach_only',
      parsedItemsCount: 0,
      parsedTaxMinor: 100,
      parsedTipMinor: 0,
    });
    assert.equal(personalManualAttachOnly.tax_minor, 100);
    assert.deepEqual(personalManualAttachOnly.items, []);

    const emptyAttachOnly: ExpenseEditFields = {
      split_mode: 'personal',
      amount_minor: 4400,
      tax_minor: 0,
      tip_minor: 0,
      items: [],
    };
    assert.equal(
      shouldOmitEmptyAttachOnlyFields({
        isItemizedMode: false,
        parserMode: 'attach_only',
        parsedItemsCount: 0,
        parsedTaxMinor: 0,
        parsedTipMinor: 0,
      }),
      true,
    );
    applyAttachOnlyPatchGuard(emptyAttachOnly, {
      isItemizedMode: false,
      parserMode: 'attach_only',
      parsedItemsCount: 0,
      parsedTaxMinor: 0,
      parsedTipMinor: 0,
    });
    assert.equal('items' in emptyAttachOnly, false);
    assert.equal('tax_minor' in emptyAttachOnly, false);
    assert.equal('tip_minor' in emptyAttachOnly, false);
  });
});
