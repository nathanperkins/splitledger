import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import {
  SPENDING_ITEMS_PAGE_SIZE,
  SPENDING_PERIOD_OPTIONS,
  areSpendingCategoryListsEqual,
  buildRollingPeriodKey,
  parseValidSpendingRollingDays,
  resolveRollingWindowDates,
  computeBarWidthPct,
  computeFixedVariableSplit,
  computeSharedPersonalSplit,
  computeSpendingItemsTotals,
  doesSpendingSummaryMatchFilters,
  filterSpendingItemsByCategory,
  formatMerchantCounts,
  formatSpendingCategoryFilterLabel,
  formatSpendingDateSpan,
  formatSpendingItemsCount,
  formatSpendingTagCounts,
  isDateOutsideMonth,
  isDateOutsidePeriod,
  isSpendingCategorySelected,
  normalizeSpendingCategories,
  normalizeSpendingCategory,
  areSpendingTagListsEqual,
  formatSpendingTagFilterLabel,
  isSpendingTagSelected,
  normalizeSpendingTag,
  normalizeSpendingTags,
  paginateSpendingItems,
  resolveDisplaySpendingCategories,
  resolveDisplaySpendingTags,
  toggleSpendingTag,
  toggleSpendingCategory,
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

    assert.deepEqual(
      normalizeSpendingCategories(['  Groceries  ', 'dining', 'GROCERIES', '', 'Dining  ']),
      ['Groceries', 'dining'],
    );
    assert.deepEqual(toggleSpendingCategory(['Groceries'], 'dining'), ['Groceries', 'dining']);
    assert.deepEqual(toggleSpendingCategory(['Groceries', 'Dining'], 'groceries'), ['Dining']);
    assert.equal(isSpendingCategorySelected(['Groceries', 'Dining'], 'DINING'), true);
    assert.equal(isSpendingCategorySelected(['Groceries'], 'Travel'), false);
    assert.equal(
      areSpendingCategoryListsEqual(['Groceries', 'Dining'], ['dining', 'GROCERIES']),
      true,
    );
    assert.equal(areSpendingCategoryListsEqual(['Groceries'], ['Groceries', 'Dining']), false);
    assert.equal(formatSpendingCategoryFilterLabel([]), 'All categories');
    assert.equal(formatSpendingCategoryFilterLabel(['Groceries']), 'Groceries');
    assert.equal(formatSpendingCategoryFilterLabel(['Groceries', 'Dining']), '2 categories');
    assert.deepEqual(
      resolveDisplaySpendingCategories(
        ['groceries', 'dining'],
        { active_category: '', active_categories: ['Groceries', 'Dining'] },
        true,
      ),
      ['Groceries', 'Dining'],
    );
    assert.deepEqual(
      resolveDisplaySpendingCategories(['groceries'], { active_category: 'Groceries' }, true),
      ['Groceries'],
    );
    assert.deepEqual(toggleSpendingCategory(['Groceries'], '   '), ['Groceries']);
    assert.deepEqual(toggleSpendingCategory(['Groceries'], ''), ['Groceries']);
    assert.deepEqual(
      resolveDisplaySpendingCategories(
        ['groceries', 'dining'],
        { active_category: '', active_categories: ['Travel'] },
        false,
      ),
      ['groceries', 'dining'],
    );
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

    const sharedMyShare = {
      month: '2026-12',
      period: 'month',
      scope: 'my_share',
      active_category: '',
      active_tag: '',
      active_untagged: false,
      involved_only: false,
      shared_only: true,
    };
    assert.equal(
      doesSpendingSummaryMatchFilters(
        sharedMyShare,
        '2026-12',
        '',
        '',
        false,
        false,
        'month',
        'my_share',
        true,
      ),
      true,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(
        sharedMyShare,
        '2026-12',
        '',
        '',
        false,
        false,
        'month',
        'my_share',
        false,
      ),
      false,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(
        { ...sharedMyShare, shared_only: false },
        '2026-12',
        '',
        '',
        false,
        false,
        'month',
        'my_share',
        true,
      ),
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
      formatSpendingItemsCount([{ kind: 'expense' }, { kind: 'refund' }, { kind: 'refund' }]),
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
      doesSpendingSummaryMatchFilters(
        qSummary,
        '2026-Q4',
        '',
        '',
        false,
        true,
        'quarter',
        'my_share',
      ),
      true,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(
        qSummary,
        '2026-Q4',
        '',
        '',
        false,
        false,
        'quarter',
        'group',
      ),
      false,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(
        qSummary,
        '2026-Q3',
        '',
        '',
        false,
        false,
        'quarter',
        'my_share',
      ),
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
      doesSpendingSummaryMatchFilters(
        allSummary,
        'all_time',
        '',
        '',
        false,
        false,
        'all_time',
        'group',
      ),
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

  it('formats tag counts and date spans without timezone drift', () => {
    assert.equal(formatSpendingTagCounts(0, 0), '0 items');
    assert.equal(formatSpendingTagCounts(1, 0), '1 expense');
    assert.equal(formatSpendingTagCounts(0, 2), '2 refunds');
    assert.equal(formatSpendingTagCounts(3, 1), '3 expenses · 1 refund');

    assert.equal(formatSpendingDateSpan('', ''), '');
    assert.equal(formatSpendingDateSpan('2026-10-10', '2026-10-25', 'month'), 'Oct 2026');
    assert.equal(
      formatSpendingDateSpan('2026-10-10', '2026-12-22', 'month'),
      'Oct 2026 – Dec 2026',
    );
    assert.equal(
      formatSpendingDateSpan('2025-11-20', '2026-02-02', 'month'),
      'Nov 2025 – Feb 2026',
    );
    assert.equal(formatSpendingDateSpan('2026-10-10', '2026-10-10', 'exact'), 'Oct 10, 2026');
    assert.equal(
      formatSpendingDateSpan('2026-10-10', '2026-12-22', 'exact'),
      'Oct 10, 2026 – Dec 22, 2026',
    );
  });

  it('filters mixed-category items by exact category slice', () => {
    const items = [
      {
        kind: 'expense' as const,
        id: 'e1',
        expense_id: 'e1',
        date: '2026-01-01',
        description: 'Mixed',
        category: 'Travel',
        category_breakdown: [
          { category: 'Travel', amount_minor: 6000 },
          { category: 'Dining', amount_minor: 4000 },
        ],
        tags: ['japan-2026'],
        amount_minor: 10000,
        currency: 'USD',
        paid_by_user_id: 'u1',
        paid_by_name: 'Alex',
        created_at: '2026-01-01T00:00:00Z',
      },
      {
        kind: 'expense' as const,
        id: 'e2',
        expense_id: 'e2',
        date: '2026-01-02',
        description: 'Ramen',
        category: 'Dining',
        tags: ['japan-2026'],
        amount_minor: 2500,
        currency: 'USD',
        paid_by_user_id: 'u1',
        paid_by_name: 'Alex',
        created_at: '2026-01-02T00:00:00Z',
      },
    ];
    const dining = filterSpendingItemsByCategory(items, 'dining');
    assert.equal(dining.length, 2);
    const [first, second] = dining;
    assert.ok(first);
    assert.ok(second);
    assert.equal(first.filtered_category_minor, 4000);
    assert.equal(second.filtered_category_minor, undefined);
    assert.equal(computeSpendingItemsTotals(dining).netMinor, 6500);
    assert.equal(filterSpendingItemsByCategory(items, '').length, 2);
    const both = filterSpendingItemsByCategory(items, ['travel', 'dining']);
    assert.equal(both.length, 2);
    assert.equal(both[0]?.filtered_category_minor, 0);
    assert.equal(computeSpendingItemsTotals(both).netMinor, 12500);
    assert.equal(
      doesSpendingSummaryMatchFilters(
        {
          month: '2026-12',
          active_category: '',
          active_categories: ['Travel', 'Dining'],
          active_tag: '',
          active_untagged: false,
          involved_only: false,
        },
        '2026-12',
        ['dining', 'travel'],
        '',
        false,
        false,
      ),
      true,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(
        {
          month: '2026-12',
          active_category: 'Travel',
          active_categories: ['Travel'],
          active_tag: '',
          active_untagged: false,
          involved_only: false,
        },
        '2026-12',
        ['dining', 'travel'],
        '',
        false,
        false,
      ),
      false,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(
        {
          month: '2026-12',
          active_category: '',
          active_categories: ['Travel', 'Groceries'],
          active_tag: '',
          active_untagged: false,
          involved_only: false,
        },
        '2026-12',
        ['dining', 'travel'],
        '',
        false,
        false,
      ),
      false,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(
        {
          month: '2026-12',
          active_category: '',
          active_categories: [],
          active_tag: '',
          active_tags: ['weekly', 'food'],
          active_untagged: true,
          involved_only: false,
        },
        '2026-12',
        [],
        ['FOOD', '#weekly'],
        true,
        false,
      ),
      true,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(
        {
          month: '2026-12',
          active_category: '',
          active_categories: [],
          active_tag: '',
          active_tags: ['weekly'],
          active_untagged: true,
          involved_only: false,
        },
        '2026-12',
        [],
        ['weekly', 'food'],
        true,
        false,
      ),
      false,
    );
  });

  it('handles multi-select tag normalization, toggling, equality, labels, and display resolution', () => {
    assert.deepEqual(normalizeSpendingTags(['#Weekly', 'Date Night', 'weekly', '  ']), [
      'weekly',
      'date-night',
    ]);
    assert.equal(isSpendingTagSelected(['weekly', 'food'], '#WEEKLY'), true);
    assert.equal(isSpendingTagSelected(['weekly'], 'bills'), false);
    assert.deepEqual(toggleSpendingTag(['weekly'], '#Food'), ['weekly', 'food']);
    assert.deepEqual(toggleSpendingTag(['weekly', 'food'], 'WEEKLY'), ['food']);
    assert.equal(areSpendingTagListsEqual(['weekly', 'food'], ['FOOD', '#weekly']), true);
    assert.equal(areSpendingTagListsEqual(['weekly'], ['weekly', 'food']), false);
    assert.equal(formatSpendingTagFilterLabel([], false), 'All tags');
    assert.equal(formatSpendingTagFilterLabel(['weekly'], false), '#weekly');
    assert.equal(formatSpendingTagFilterLabel([], true), 'No tag');
    assert.equal(formatSpendingTagFilterLabel(['weekly'], true), '2 tags');
    assert.equal(formatSpendingTagFilterLabel(['weekly', 'food'], false), '2 tags');
    assert.equal(formatSpendingTagFilterLabel(['weekly', 'food'], true), '3 tags');
    assert.deepEqual(
      resolveDisplaySpendingTags(
        ['weekly'],
        { active_tag: 'weekly', active_tags: ['weekly', 'food'] },
        true,
      ),
      ['weekly', 'food'],
    );
    assert.deepEqual(
      resolveDisplaySpendingTags(
        ['weekly'],
        { active_tag: 'bills', active_tags: ['bills'] },
        false,
      ),
      ['weekly'],
    );
  });

  it('computes shared vs personal percentages safely including zero and negative nets', () => {
    assert.deepEqual(
      computeSharedPersonalSplit({ shared_net_minor: 8000, personal_net_minor: 4000 }),
      {
        sharedPct: 67,
        personalPct: 33,
        barSharedWidthPct: 67,
        barPersonalWidthPct: 33,
        hasNegativeNet: false,
        isEmpty: false,
      },
    );
    assert.deepEqual(computeSharedPersonalSplit({ shared_net_minor: 0, personal_net_minor: 0 }), {
      sharedPct: null,
      personalPct: null,
      barSharedWidthPct: 0,
      barPersonalWidthPct: 0,
      hasNegativeNet: false,
      isEmpty: true,
    });
    assert.deepEqual(
      computeSharedPersonalSplit({ shared_net_minor: 5000, personal_net_minor: -1000 }),
      {
        sharedPct: null,
        personalPct: null,
        barSharedWidthPct: 100,
        barPersonalWidthPct: 0,
        hasNegativeNet: true,
        isEmpty: false,
      },
    );
    assert.deepEqual(
      computeSharedPersonalSplit({ shared_net_minor: -500, personal_net_minor: -200 }),
      {
        sharedPct: null,
        personalPct: null,
        barSharedWidthPct: 0,
        barPersonalWidthPct: 0,
        hasNegativeNet: true,
        isEmpty: false,
      },
    );
  });

  it('computes fixed vs variable percentages, bar widths, and merchant counts', () => {
    assert.deepEqual(
      computeFixedVariableSplit({ fixed_net_minor: 7500, variable_net_minor: 2500 }),
      {
        fixedPct: 75,
        variablePct: 25,
        barFixedWidthPct: 75,
        barVariableWidthPct: 25,
        hasNegativeNet: false,
        isEmpty: false,
      },
    );
    assert.deepEqual(computeFixedVariableSplit({ fixed_net_minor: 0, variable_net_minor: 3000 }), {
      fixedPct: 0,
      variablePct: 100,
      barFixedWidthPct: 0,
      barVariableWidthPct: 100,
      hasNegativeNet: false,
      isEmpty: false,
    });
    assert.deepEqual(
      computeFixedVariableSplit({ fixed_net_minor: -200, variable_net_minor: 3000 }),
      {
        fixedPct: null,
        variablePct: null,
        barFixedWidthPct: 0,
        barVariableWidthPct: 100,
        hasNegativeNet: true,
        isEmpty: false,
      },
    );
    assert.deepEqual(computeFixedVariableSplit({ fixed_net_minor: 0, variable_net_minor: 0 }), {
      fixedPct: null,
      variablePct: null,
      barFixedWidthPct: 0,
      barVariableWidthPct: 0,
      hasNegativeNet: false,
      isEmpty: true,
    });

    assert.equal(computeBarWidthPct(0, 1000), 0);
    assert.equal(computeBarWidthPct(-500, 1000), 0);
    assert.equal(computeBarWidthPct(500, 0), 0);
    assert.equal(computeBarWidthPct(500, 1000), 50);
    assert.equal(computeBarWidthPct(1500, 1000), 100);

    assert.equal(formatMerchantCounts(1, 0), '1 visit');
    assert.equal(formatMerchantCounts(3, 0), '3 visits');
    assert.equal(formatMerchantCounts(0, 1), '0 visits · 1 refund');
    assert.equal(formatMerchantCounts(2, 3), '2 visits · 3 refunds');
  });

  it('paginates spending items with 1-indexed ranges and safe page clamping', () => {
    assert.equal(SPENDING_ITEMS_PAGE_SIZE, 20);

    assert.deepEqual(paginateSpendingItems([], 1), {
      items: [],
      page: 1,
      totalPages: 1,
      totalItems: 0,
      startIndex: 0,
      endIndex: 0,
    });

    const small = ['a', 'b', 'c'];
    assert.deepEqual(paginateSpendingItems(small, 1), {
      items: ['a', 'b', 'c'],
      page: 1,
      totalPages: 1,
      totalItems: 3,
      startIndex: 1,
      endIndex: 3,
    });

    const exact = Array.from({ length: 40 }, (_, i) => i + 1);
    const exactP2 = paginateSpendingItems(exact, 2);
    assert.equal(exactP2.page, 2);
    assert.equal(exactP2.totalPages, 2);
    assert.equal(exactP2.totalItems, 40);
    assert.equal(exactP2.startIndex, 21);
    assert.equal(exactP2.endIndex, 40);
    assert.equal(exactP2.items.length, 20);
    assert.equal(exactP2.items[0], 21);
    assert.equal(exactP2.items[19], 40);

    const partial = Array.from({ length: 47 }, (_, i) => i + 1);
    const p1 = paginateSpendingItems(partial, 1);
    assert.equal(p1.startIndex, 1);
    assert.equal(p1.endIndex, 20);
    assert.equal(p1.totalPages, 3);
    assert.equal(p1.totalItems, 47);

    const p3 = paginateSpendingItems(partial, 3);
    assert.equal(p3.page, 3);
    assert.equal(p3.startIndex, 41);
    assert.equal(p3.endIndex, 47);
    assert.equal(p3.items.length, 7);
    assert.deepEqual(p3.items, [41, 42, 43, 44, 45, 46, 47]);

    const clampedLow = paginateSpendingItems(partial, 0);
    assert.equal(clampedLow.page, 1);
    assert.equal(clampedLow.startIndex, 1);
    assert.equal(clampedLow.endIndex, 20);

    const clampedNeg = paginateSpendingItems(partial, -5);
    assert.equal(clampedNeg.page, 1);

    const clampedHigh = paginateSpendingItems(partial, 99);
    assert.equal(clampedHigh.page, 3);
    assert.equal(clampedHigh.startIndex, 41);
    assert.equal(clampedHigh.endIndex, 47);

    const clampedNaN = paginateSpendingItems(partial, Number.NaN);
    assert.equal(clampedNaN.page, 1);
    assert.equal(clampedNaN.startIndex, 1);
  });
});

describe('rolling spending period helpers', () => {
  it('lists rolling first in SPENDING_PERIOD_OPTIONS', () => {
    assert.equal(SPENDING_PERIOD_OPTIONS[0]?.value, 'rolling');
  });

  it('validates rolling day lengths and builds deterministic keys and bounds', () => {
    assert.equal(parseValidSpendingRollingDays('30'), 30);
    assert.equal(parseValidSpendingRollingDays(90), 90);
    assert.equal(parseValidSpendingRollingDays('365'), 365);
    assert.equal(parseValidSpendingRollingDays('14'), undefined);
    assert.equal(parseValidSpendingRollingDays(''), undefined);

    assert.deepEqual(resolveRollingWindowDates(30, '2027-01-02', '2027-01-02'), {
      fromDate: '2026-12-04',
      toDate: '2027-01-02',
    });
    assert.equal(buildRollingPeriodKey(90, '2026-12-31'), 'rolling-90d-2026-12-31');
  });
});
