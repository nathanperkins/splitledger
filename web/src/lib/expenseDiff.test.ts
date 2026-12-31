import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import { buildExpenseDiffLines, partitionExpenseDiffLines } from './expenseDiff.ts';

const MEMBERS = new Map<string, string>([
  ['u_alex', 'Alex'],
  ['u_sam', 'Sam'],
  ['u_pat', 'Pat'],
]);

function diff(before: Record<string, unknown>, after: Record<string, unknown>, options = {}) {
  return buildExpenseDiffLines(JSON.stringify(before), JSON.stringify(after), {
    members: MEMBERS,
    groupCurrency: 'USD',
    ...options,
  });
}

describe('expenseDiff line items, tax, and tip', () => {
  it('emits no spurious item, tax, or tip diff for legacy rows omitting those keys', () => {
    const lines = diff(
      { payee: 'Cafe', amount_minor: 1000, currency: 'USD', category: 'Dining' },
      { payee: 'Cafe', amount_minor: 1000, currency: 'USD', category: 'Coffee' },
    );
    assert.deepEqual(
      lines.map((l) => l.key),
      ['category'],
    );
  });

  it('shows added items when attaching items to an itemless expense', () => {
    const lines = diff(
      { payee: 'Market', amount_minor: 1200, currency: 'USD' },
      {
        payee: 'Market',
        amount_minor: 1200,
        currency: 'USD',
        tax_minor: 100,
        tip_minor: 100,
        items: [
          { id: 'i1', name: 'Chips', amount_minor: 600, quantity: 1 },
          { id: 'i2', name: 'Soda', amount_minor: 400, quantity: 2 },
        ],
      },
    );
    assert.deepEqual(
      lines.map((l) => [l.key, l.value, l.financial]),
      [
        ['tax', '$0.00 → $1.00', true],
        ['tip', '$0.00 → $1.00', true],
        ['items', '+Chips ($6.00), +Soda (×2, $4.00)', true],
      ],
    );
  });

  it('shows removed items and cleared tax/tip when omitempty drops keys on after_json', () => {
    const lines = diff(
      {
        payee: 'Market',
        amount_minor: 1200,
        currency: 'USD',
        tax_minor: 100,
        tip_minor: 50,
        items: [
          { id: 'i1', name: 'Chips', amount_minor: 600, quantity: 1 },
          { id: 'i2', name: 'Soda', amount_minor: 450, quantity: 2 },
        ],
      },
      { payee: 'Market', amount_minor: 1200, currency: 'USD' },
    );
    assert.deepEqual(
      lines.map((l) => [l.key, l.value]),
      [
        ['tax', '$1.00 → $0.00'],
        ['tip', '$0.50 → $0.00'],
        ['items', '-Chips ($6.00), -Soda (×2, $4.50)'],
      ],
    );
  });

  it('matches items by id and formats amount, qty, category, name, and assignee edits', () => {
    const lines = diff(
      {
        amount_minor: 2000,
        currency: 'USD',
        items: [
          {
            id: 'i1',
            name: 'Pasta',
            amount_minor: 1800,
            quantity: 1,
            category: 'Dining',
            assigned_user_ids: ['u_alex'],
          },
          {
            id: 'i2',
            name: 'Bread',
            amount_minor: 200,
            quantity: 1,
            assigned_user_ids: ['u_alex', 'u_sam'],
          },
        ],
      },
      {
        amount_minor: 2000,
        currency: 'USD',
        items: [
          {
            id: 'i2',
            name: 'Garlic Bread',
            amount_minor: 200,
            quantity: 1,
            assigned_user_ids: ['u_sam', 'u_alex'],
          },
          {
            id: 'i1',
            name: 'Pasta',
            amount_minor: 2000,
            quantity: 2,
            category: 'Groceries',
            assigned_user_ids: ['u_alex', 'u_pat'],
          },
        ],
      },
    );
    assert.equal(lines.length, 1);
    const [line] = lines;
    assert.ok(line);
    assert.equal(line.key, 'items');
    assert.equal(line.financial, true);
    assert.equal(
      line.value,
      'Pasta: $18.00 → $20.00, ×1 → ×2, category Dining → Groceries, assigned +Pat, Bread → Garlic Bread',
    );
  });

  it('formats full assignee replacement cleanly and treats order-only assignee changes as identical', () => {
    const noDiff = diff(
      {
        items: [
          {
            id: 'i1',
            name: 'Tea',
            amount_minor: 500,
            quantity: 1,
            assigned_user_ids: ['u_sam', 'u_alex'],
          },
        ],
      },
      {
        items: [
          { id: 'i1', name: 'Tea', amount_minor: 500, assigned_user_ids: ['u_alex', 'u_sam'] },
        ],
      },
    );
    assert.equal(noDiff.length, 0);

    const replaced = diff(
      {
        items: [
          { id: 'i1', name: 'Tea', amount_minor: 500, quantity: 1, assigned_user_ids: ['u_alex'] },
        ],
      },
      {
        items: [
          { id: 'i1', name: 'Tea', amount_minor: 500, quantity: 1, assigned_user_ids: ['u_sam'] },
        ],
      },
    );
    assert.equal(replaced.length, 1);
    const [replacedLine] = replaced;
    assert.ok(replacedLine);
    assert.equal(replacedLine.value, 'Tea: assigned Alex → Sam');
  });

  it('falls back to signature matching (duplicate names) and name matching when IDs are absent or regenerated', () => {
    const lines = diff(
      {
        items: [
          {
            id: 'old-1',
            name: 'Coffee',
            amount_minor: 400,
            quantity: 1,
            assigned_user_ids: ['u_alex'],
          },
          {
            id: 'old-2',
            name: 'Coffee',
            amount_minor: 500,
            quantity: 1,
            assigned_user_ids: ['u_sam'],
          },
          { name: 'Eggs', amount_minor: 500, quantity: 1 },
        ],
      },
      {
        items: [
          {
            id: 'new-2',
            name: 'Coffee',
            amount_minor: 500,
            quantity: 1,
            assigned_user_ids: ['u_sam'],
          },
          {
            id: 'new-1',
            name: 'Coffee',
            amount_minor: 450,
            quantity: 1,
            assigned_user_ids: ['u_alex'],
          },
          { name: 'Eggs', amount_minor: 650, quantity: 1 },
        ],
      },
    );
    assert.equal(lines.length, 1);
    const [line] = lines;
    assert.ok(line);
    assert.equal(line.label, 'Line items');
    assert.equal(line.value, 'Coffee: $4.00 → $4.50, Eggs: $5.00 → $6.50');
  });

  it('emits only Tax/Tip lines when items are unchanged', () => {
    const lines = diff(
      {
        amount_minor: 1000,
        currency: 'USD',
        tax_minor: 100,
        tip_minor: 50,
        items: [{ id: 'i1', name: 'Pasta', amount_minor: 850, quantity: 1 }],
      },
      {
        amount_minor: 1000,
        currency: 'USD',
        tax_minor: 150,
        tip_minor: 100,
        items: [{ id: 'i1', name: 'Pasta', amount_minor: 850, quantity: 1 }],
      },
    );
    assert.deepEqual(
      lines.map((l) => [l.key, l.label, l.value, l.financial]),
      [
        ['tax', 'Tax', '$1.00 → $1.50', true],
        ['tip', 'Tip', '$0.50 → $1.00', true],
      ],
    );
  });

  it('handles currency changes for tax, tip (suppressing zero), and line items', () => {
    const lines = diff(
      {
        amount_minor: 1200,
        currency: 'USD',
        tax_minor: 100,
        tip_minor: 0,
        items: [
          { id: 'i1', name: 'Soup', amount_minor: 700, quantity: 1 },
          { id: 'i2', name: 'Roll', amount_minor: 200, quantity: 1 },
        ],
      },
      {
        amount_minor: 1200,
        currency: 'JPY',
        tax_minor: 100,
        tip_minor: 0,
        items: [
          { id: 'i1', name: 'Soup', amount_minor: 700, quantity: 1 },
          { id: 'i3', name: 'Salad', amount_minor: 400, quantity: 1 },
        ],
      },
    );
    assert.deepEqual(
      lines.map((l) => [l.key, l.label, l.value]),
      [
        ['amount', 'Amount', '$12.00 → ¥1,200'],
        ['tax', 'Tax', '$1.00 → ¥100'],
        ['items', 'Line items', '+Salad (¥400), -Roll ($2.00), Soup: $7.00 → ¥700'],
      ],
    );
  });

  it('caps large receipt item diffs at 8 parts with a +N more suffix', () => {
    const afterItems = Array.from({ length: 11 }, (_, i) => ({
      id: `item-${i}`,
      name: `Item ${i}`,
      amount_minor: 100,
      quantity: 1,
    }));
    const lines = diff(
      { amount_minor: 1100, currency: 'USD' },
      { amount_minor: 1100, currency: 'USD', items: afterItems },
    );
    assert.equal(lines.length, 1);
    const [line] = lines;
    assert.ok(line);
    assert.ok(line.value.endsWith(', +3 more'), `unexpected value: ${line.value}`);
    assert.ok(line.value.includes('+Item 0 ($1.00)'));
    assert.ok(line.value.includes('+Item 7 ($1.00)'));
    assert.ok(!line.value.includes('+Item 8 ($1.00)'));
  });

  it('keeps tax, tip, and line items visible in strict priority order alongside non-financial edits', () => {
    const lines = diff(
      {
        amount_minor: 1000,
        currency: 'USD',
        paid_by_user_id: 'u_alex',
        tax_minor: 50,
        tip_minor: 100,
        items: [{ id: 'i1', name: 'Burger', amount_minor: 850, quantity: 1 }],
        payee: 'Old Diner',
        description: 'Old',
        expense_date: '2026-12-01',
        category: 'Dining',
      },
      {
        amount_minor: 1200,
        currency: 'USD',
        paid_by_user_id: 'u_sam',
        tax_minor: 100,
        tip_minor: 150,
        items: [{ id: 'i1', name: 'Burger', amount_minor: 950, quantity: 1 }],
        payee: 'New Diner',
        description: 'New',
        expense_date: '2026-12-02',
        category: 'Food',
      },
    );
    const part = partitionExpenseDiffLines(lines);
    assert.deepEqual(
      part.visible.map((l) => l.key),
      ['amount', 'payer', 'tax', 'tip', 'items'],
    );
    assert.deepEqual(
      part.visible.slice(2).map((l) => l.label),
      ['Tax', 'Tip', 'Line items'],
    );
    assert.ok(part.visible.every((l) => l.financial));
    assert.deepEqual(
      part.hidden.map((l) => l.key),
      ['payee', 'description', 'date', 'category'],
    );
  });

  it('diffs allocation_mode changes and treats omitted legacy mode as assigned', () => {
    const legacyNoDiff = buildExpenseDiffLines(
      JSON.stringify({
        amount_minor: 5000,
        currency: 'USD',
        items: [{ id: 'i1', name: 'Lamp', amount_minor: 5000, quantity: 1 }],
      }),
      JSON.stringify({
        amount_minor: 5000,
        currency: 'USD',
        items: [
          { id: 'i1', name: 'Lamp', amount_minor: 5000, quantity: 1, allocation_mode: 'assigned' },
        ],
      }),
    );
    assert.equal(legacyNoDiff.length, 0);

    const modeChanged = buildExpenseDiffLines(
      JSON.stringify({
        amount_minor: 6000,
        currency: 'USD',
        items: [
          { id: 'i1', name: 'Lamp', amount_minor: 5000, quantity: 1 },
          { id: 'i2', name: 'Shipping', amount_minor: 1000, quantity: 1 },
        ],
      }),
      JSON.stringify({
        amount_minor: 6000,
        currency: 'USD',
        items: [
          { id: 'i1', name: 'Lamp', amount_minor: 5000, quantity: 1 },
          {
            id: 'i2',
            name: 'Shipping',
            amount_minor: 1000,
            quantity: 1,
            allocation_mode: 'proportional',
          },
        ],
      }),
    );
    const itemsLine = modeChanged.find((l) => l.key === 'items');
    assert.ok(itemsLine);
    assert.match(itemsLine.value, /Shipping: assigned → proportional/);

    const negCoupon = buildExpenseDiffLines(
      JSON.stringify({
        amount_minor: 5000,
        currency: 'USD',
        items: [{ id: 'i1', name: 'Lamp', amount_minor: 5000, quantity: 1 }],
      }),
      JSON.stringify({
        amount_minor: 4000,
        currency: 'USD',
        items: [
          { id: 'i1', name: 'Lamp', amount_minor: 5000, quantity: 1 },
          {
            id: 'c1',
            name: 'Coupon',
            amount_minor: -1000,
            quantity: 1,
            allocation_mode: 'proportional',
          },
        ],
      }),
    );
    const couponLine = negCoupon.find((l) => l.key === 'items');
    assert.ok(couponLine);
    assert.match(couponLine.value, /\+Coupon \(-\$10\.00\)/);
  });

  it('formats receipt_count additions, removals, multi-page attaches, and clears', () => {
    assert.equal(diff({ receipt_count: 0 }, { receipt_count: 1 })[0]?.value, 'attached');
    assert.equal(diff({ receipt_count: 0 }, { receipt_count: 2 })[0]?.value, 'attached 2 pages');
    assert.equal(
      diff({ receipt_count: 1 }, { receipt_count: 2 })[0]?.value,
      'added 1 page (2 total)',
    );
    assert.equal(
      diff({ receipt_count: 3 }, { receipt_count: 1 })[0]?.value,
      'removed 2 pages (1 total)',
    );
    assert.equal(diff({ receipt_count: 2 }, { receipt_count: 0 })[0]?.value, 'removed');
    assert.equal(
      diff(
        { receipt_count: 1, receipt_uri: 'local://a.jpg' },
        { receipt_count: 1, receipt_uri: 'local://b.jpg' },
      )[0]?.value,
      'replaced',
    );
    assert.equal(diff({ receipt_uri: 'local://a.jpg' }, { receipt_count: 1 }).length, 0);
    assert.equal(diff({}, { has_receipt: true })[0]?.value, 'attached');
  });
});
