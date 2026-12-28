import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import {
  computeSpendingItemsTotals,
  doesSpendingSummaryMatchFilters,
  formatSpendingItemsCount,
  isDateOutsideMonth,
  isDateOutsidePeriod,
  normalizeSpendingCategory,
  normalizeSpendingTag,
} from './spending.ts';

describe('spending helpers', () => {
  it('normalizes categories and tags consistently with the backend', () => {
    assert.equal(normalizeSpendingCategory('  Dining   Out  '), 'Dining Out');
    assert.equal(normalizeSpendingCategory(null), '');
    assert.equal(normalizeSpendingTag('  #Weekly '), 'weekly');
    assert.equal(normalizeSpendingTag('##Weekly '), 'weekly');
    assert.equal(normalizeSpendingTag('road trip'), 'road-trip');
    assert.equal(normalizeSpendingTag('  #Road   Trip  '), 'road-trip');
    assert.equal(normalizeSpendingTag('   ###   '), '');
    assert.equal(normalizeSpendingTag(undefined), '');
  });

  it('checks whether a summary response matches active spending filters', () => {
    const summary = {
      month: '2026-12',
      active_category: 'Groceries',
      active_tag: 'weekly',
      active_untagged: false,
      involved_only: true,
    };

    assert.equal(
      doesSpendingSummaryMatchFilters(summary, '2026-12', 'groceries', '#WEEKLY', false, true),
      true,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(summary, '2026-11', 'groceries', 'weekly', false, true),
      false,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(summary, '2026-12', 'Dining', 'weekly', false, true),
      false,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(summary, '2026-12', 'Groceries', 'travel', false, true),
      false,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(summary, '2026-12', 'Groceries', '', true, true),
      false,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(summary, '2026-12', 'Groceries', 'weekly', false, false),
      false,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(null, '2026-12', 'Groceries', '', false, false),
      false,
    );

    const untaggedSummary = {
      month: '2026-12',
      active_category: '',
      active_tag: '',
      active_untagged: true,
      involved_only: false,
    };
    assert.equal(
      doesSpendingSummaryMatchFilters(untaggedSummary, '2026-12', '', '', true, false),
      true,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(untaggedSummary, '2026-12', '', '', false, false),
      false,
    );
  });

  it('reconciles gross, confirmed, net, and pending totals from spending items', () => {
    const totals = computeSpendingItemsTotals([
      { kind: 'expense', amount_minor: 10000 },
      { kind: 'expense', amount_minor: 3250 },
      { kind: 'refund', amount_minor: 2500, refund_status: 'confirmed' },
      { kind: 'refund', amount_minor: 1500, refund_status: 'confirmed' },
      { kind: 'refund', amount_minor: 1000, refund_status: 'pending' },
    ]);

    assert.deepEqual(totals, {
      expenseCount: 2,
      refundCount: 3,
      grossMinor: 13250,
      confirmedMinor: 4000,
      netMinor: 9250,
      pendingMinor: 1000,
    });
  });

  it('formats singular, plural, combined, and empty item counts', () => {
    assert.equal(formatSpendingItemsCount([]), '0 items');
    assert.equal(formatSpendingItemsCount([{ kind: 'expense' }]), '1 expense');
    assert.equal(
      formatSpendingItemsCount([{ kind: 'expense' }, { kind: 'expense' }]),
      '2 expenses',
    );
    assert.equal(formatSpendingItemsCount([{ kind: 'refund' }]), '1 refund');
    assert.equal(
      formatSpendingItemsCount([
        { kind: 'expense' },
        { kind: 'refund' },
        { kind: 'refund' },
      ]),
      '1 expense · 2 refunds',
    );
  });

  it('detects parent dates outside the viewed calendar month', () => {
    assert.equal(isDateOutsideMonth('2026-11-20', '2026-12'), true);
    assert.equal(isDateOutsideMonth('2026-12-05', '2026-12'), false);
    assert.equal(isDateOutsideMonth(undefined, '2026-12'), false);
  });

  it('uses filtered_category_minor for sliced mixed-category expenses and refunds', () => {
    assert.deepEqual(
      computeSpendingItemsTotals([
        {
          kind: 'expense',
          amount_minor: 11000,
          filtered_category_minor: 2200,
        },
        {
          kind: 'refund',
          refund_status: 'confirmed',
          amount_minor: 1100,
          filtered_category_minor: 220,
        },
        {
          kind: 'refund',
          refund_status: 'pending',
          amount_minor: 1000,
          filtered_category_minor: 200,
        },
      ]),
      {
        expenseCount: 1,
        refundCount: 2,
        grossMinor: 2200,
        confirmedMinor: 220,
        netMinor: 1980,
        pendingMinor: 200,
      },
    );
  });

  it('matches period and scope accurately in doesSpendingSummaryMatchFilters', () => {
    const qSummary = {
      month: '2026-Q4',
      period: 'quarter',
      scope: 'my_share',
      active_category: '',
      active_tag: '',
      active_untagged: false,
      involved_only: false,
    };
    assert.equal(
      doesSpendingSummaryMatchFilters(qSummary, '2026-Q4', '', '', false, true, 'quarter', 'my_share'),
      true,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(qSummary, '2026-Q4', '', '', false, false, 'quarter', 'group'),
      false,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(qSummary, '2026-Q3', '', '', false, false, 'quarter', 'my_share'),
      false,
    );
    const allSummary = {
      month: 'all_time',
      period: 'all_time',
      scope: 'group',
      active_category: '',
      active_tag: '',
      active_untagged: false,
      involved_only: false,
    };
    assert.equal(
      doesSpendingSummaryMatchFilters(allSummary, 'all_time', '', '', false, false, 'all_time', 'group'),
      true,
    );
  });

  it('detects dates outside bounded spending periods and skips all_time', () => {
    assert.equal(isDateOutsidePeriod('2026-09-30', 'quarter', '2026-10-01', '2026-12-31'), true);
    assert.equal(isDateOutsidePeriod('2026-10-01', 'quarter', '2026-10-01', '2026-12-31'), false);
    assert.equal(isDateOutsidePeriod('2026-12-31', 'quarter', '2026-10-01', '2026-12-31'), false);
    assert.equal(isDateOutsidePeriod('2027-01-01', 'quarter', '2026-10-01', '2026-12-31'), true);
    assert.equal(isDateOutsidePeriod('2026-09', 'quarter', '2026-10-01', '2026-12-31'), true);
    assert.equal(isDateOutsidePeriod('2026-11', 'quarter', '2026-10-01', '2026-12-31'), false);
    assert.equal(isDateOutsidePeriod('2025-12-31', 'year', '2026-01-01', '2026-12-31'), true);
    assert.equal(isDateOutsidePeriod('2026-01-01', 'year', '2026-01-01', '2026-12-31'), false);
    assert.equal(isDateOutsidePeriod('2026-06-15', 'year', '2026-01-01', '2026-12-31'), false);
    assert.equal(isDateOutsidePeriod('2026-12-31', 'year', '2026-01-01', '2026-12-31'), false);
    assert.equal(isDateOutsidePeriod('2027-01', 'year', '2026-01-01', '2026-12-31'), true);
    assert.equal(isDateOutsidePeriod('2026-03', 'year', '2026-01-01', '2026-12-31'), false);
    assert.equal(isDateOutsidePeriod('2020-01-01', 'all_time', '2024-01-01', '2026-12-31'), false);
  });
});
