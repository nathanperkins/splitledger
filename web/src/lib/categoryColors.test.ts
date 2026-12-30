import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  buildCalendarHeatmap,
  buildCategoryColorMap,
  buildStackedTrendData,
  categoryColorVar,
  computeCategorySharePct,
} from './categoryColors.ts';

describe('buildCategoryColorMap', () => {
  it('assigns top 6 positive categories deterministically and collapses 7+ into Other', () => {
    const res = buildCategoryColorMap([
      { category: 'Utilities', net_spend_minor: 5000 },
      { category: 'Dining', net_spend_minor: 10000 },
      { category: 'Groceries', net_spend_minor: 10000 },
      { category: 'Travel', net_spend_minor: 8000 },
      { category: 'Shopping', net_spend_minor: 6000 },
      { category: 'Health', net_spend_minor: 4000 },
      { category: 'Pets', net_spend_minor: 2000 },
      { category: 'Books', net_spend_minor: 1000 },
      { category: 'Zeroed', net_spend_minor: 0 },
    ]);

    assert.equal(res.hasNegative, false);
    assert.equal(res.totalPositiveMinor, 46000);
    // Tied 10000 sorted alphabetically: Dining -> cat-1, Groceries -> cat-2.
    assert.equal(res.colorByKey.get('dining'), 'cat-1');
    assert.equal(res.colorByKey.get('groceries'), 'cat-2');
    assert.equal(res.colorByKey.get('travel'), 'cat-3');
    assert.equal(res.colorByKey.get('shopping'), 'cat-4');
    assert.equal(res.colorByKey.get('utilities'), 'cat-5');
    assert.equal(res.colorByKey.get('health'), 'cat-6');
    assert.equal(res.colorByKey.get('pets'), 'cat-other');
    assert.equal(res.colorByKey.get('books'), 'cat-other');
    assert.equal(res.colorByKey.get('zeroed'), 'cat-other');
    assert.equal(categoryColorVar('cat-1'), 'var(--color-cat-1)');

    assert.equal(res.slices.length, 7);
    const other = res.slices[6];
    assert.ok(other);
    assert.equal(other.isOther, true);
    assert.equal(other.label, 'Other');
    assert.equal(other.amountMinor, 3000);
    assert.deepEqual(other.bundledCategories, ['Pets', 'Books']);
  });

  it('keeps a single 7th category named directly instead of collapsing to Other', () => {
    const res = buildCategoryColorMap([
      { category: 'A', net_spend_minor: 700 },
      { category: 'B', net_spend_minor: 600 },
      { category: 'C', net_spend_minor: 500 },
      { category: 'D', net_spend_minor: 400 },
      { category: 'E', net_spend_minor: 300 },
      { category: 'F', net_spend_minor: 200 },
      { category: 'G', net_spend_minor: 100 },
    ]);
    assert.equal(res.slices.length, 7);
    const slice6 = res.slices[6];
    assert.ok(slice6);
    assert.equal(slice6.isOther, false);
    assert.equal(slice6.label, 'G');
    assert.equal(slice6.colorToken, 'cat-other');
  });

  it('breaks ties with whitespace/case normalization including across the 6th/7th cutoff', () => {
    const res = buildCategoryColorMap([
      { category: 'A', net_spend_minor: 500 },
      { category: 'B', net_spend_minor: 500 },
      { category: 'C', net_spend_minor: 500 },
      { category: 'D', net_spend_minor: 500 },
      { category: 'E', net_spend_minor: 500 },
      { category: ' zebra ', net_spend_minor: 100 },
      { category: 'Alpha', net_spend_minor: 100 },
    ]);
    // Tied at 100 across slots 6/7: 'alpha' beats 'zebra'.
    assert.equal(res.colorByKey.get('alpha'), 'cat-6');
    assert.equal(res.colorByKey.get('zebra'), 'cat-other');
  });

  it('labels synthetic overflow bucket "Other categories" when a real "Other" category is in top slots', () => {
    const res = buildCategoryColorMap([
      { category: 'Other', net_spend_minor: 900 },
      { category: 'A', net_spend_minor: 800 },
      { category: 'B', net_spend_minor: 700 },
      { category: 'C', net_spend_minor: 600 },
      { category: 'D', net_spend_minor: 500 },
      { category: 'E', net_spend_minor: 400 },
      { category: 'Pets', net_spend_minor: 200 },
      { category: 'Books', net_spend_minor: 100 },
    ]);
    const [slice0] = res.slices;
    assert.ok(slice0);
    assert.equal(slice0.label, 'Other');
    assert.equal(slice0.isOther, false);
    const overflow = res.slices[6];
    assert.ok(overflow);
    assert.equal(overflow.isOther, true);
    assert.equal(overflow.label, 'Other categories');
    assert.deepEqual(overflow.bundledCategories, ['Pets', 'Books']);
  });

  it('flags negative categories, excludes them from slices, and suppresses/rounds share percentages', () => {
    const res = buildCategoryColorMap([
      { category: 'Groceries', net_spend_minor: 10000 },
      { category: 'Shopping', net_spend_minor: -2000 },
    ]);
    assert.equal(res.hasNegative, true);
    assert.equal(res.colorByKey.get('shopping'), 'cat-other');
    assert.equal(res.slices.length, 1);
    const [slice0] = res.slices;
    assert.ok(slice0);
    assert.equal(slice0.label, 'Groceries');
    assert.equal(computeCategorySharePct(10000, 8000, true), null);
    assert.equal(computeCategorySharePct(-100, 8000, false), null);
    assert.equal(computeCategorySharePct(5000, 0, false), null);
    assert.equal(computeCategorySharePct(2500, 10000, false), 25);
    assert.equal(computeCategorySharePct(1, 3, false), 33);
  });
});

describe('buildStackedTrendData', () => {
  it('stacks top 5 categories + Other across the visible window with exact legend order, tokens, and segment shares', () => {
    const stacked = buildStackedTrendData([
      {
        key: '2026-10',
        net_spend_minor: 1000,
        by_category_net: { A: 400, B: 300, C: 100, D: 50, E: 50, F: 60, G: 40 },
      },
      {
        key: '2026-11',
        net_spend_minor: 500,
        by_category_net: { A: 200, G: 300 },
      },
      {
        key: '2026-12',
        net_spend_minor: 0,
      },
    ]);

    assert.equal(stacked.hasCategoryData, true);
    assert.equal(stacked.canStack, true);
    assert.equal(stacked.hasNegativeConflict, false);
    assert.deepEqual(
      stacked.legend.map((l) => [l.label, l.totalMinor, l.colorToken, l.isOther]),
      [
        ['A', 600, 'cat-1', false],
        ['G', 340, 'cat-2', false],
        ['B', 300, 'cat-3', false],
        ['C', 100, 'cat-4', false],
        ['F', 60, 'cat-5', false],
        ['Other', 100, 'cat-other', true],
      ],
    );

    const octSegs = stacked.segmentsByBucketKey['2026-10'];
    assert.ok(octSegs);
    assert.deepEqual(
      octSegs.map((s) => [s.label, s.amountMinor, s.colorToken]),
      [
        ['A', 400, 'cat-1'],
        ['G', 40, 'cat-2'],
        ['B', 300, 'cat-3'],
        ['C', 100, 'cat-4'],
        ['F', 60, 'cat-5'],
        ['Other', 100, 'cat-other'],
      ],
    );
    const octPctSum = octSegs.reduce((sum, s) => sum + s.heightPctWithinBar, 0);
    assert.ok(Math.abs(octPctSum - 100) < 0.001);
    const [oct0] = octSegs;
    assert.ok(oct0);
    assert.ok(Math.abs(oct0.heightPctWithinBar - 40) < 0.001);

    const novSegs = stacked.segmentsByBucketKey['2026-11'];
    assert.ok(novSegs);
    assert.deepEqual(
      novSegs.map((s) => [s.label, s.amountMinor, s.colorToken, s.heightPctWithinBar]),
      [
        ['A', 200, 'cat-1', 40],
        ['G', 300, 'cat-2', 60],
      ],
    );
    assert.deepEqual(stacked.segmentsByBucketKey['2026-12'], []);
  });

  it('handles 6-category singleOtherKey and case-insensitive category merging', () => {
    const six = buildStackedTrendData([
      {
        key: '2026-10',
        net_spend_minor: 2100,
        by_category_net: { A: 600, B: 500, C: 400, D: 300, E: 200, F: 100 },
      },
    ]);
    assert.equal(six.legend.length, 6);
    const legend5 = six.legend[5];
    assert.ok(legend5);
    assert.equal(legend5.label, 'F');
    assert.equal(legend5.isOther, false);
    assert.equal(legend5.colorToken, 'cat-other');
    const seg5 = six.segmentsByBucketKey['2026-10']?.[5];
    assert.ok(seg5);
    assert.equal(seg5.label, 'F');

    const merged = buildStackedTrendData([
      {
        key: '2026-10',
        net_spend_minor: 300,
        by_category_net: { Dining: 200, dining: 100 },
      },
    ]);
    assert.equal(merged.legend.length, 1);
    const [mergedLegend0] = merged.legend;
    assert.ok(mergedLegend0);
    assert.equal(mergedLegend0.totalMinor, 300);
    const mergedSegs = merged.segmentsByBucketKey['2026-10'];
    assert.ok(mergedSegs);
    assert.equal(mergedSegs.length, 1);
    const [mergedSeg0] = mergedSegs;
    assert.ok(mergedSeg0);
    assert.equal(mergedSeg0.amountMinor, 300);
  });

  it('detects negative net buckets or negative category slices and returns empty fallback fields', () => {
    const negBucket = buildStackedTrendData([
      { key: '2026-10', net_spend_minor: 1000, by_category_net: { Dining: 1000 } },
      { key: '2026-11', net_spend_minor: -200, by_category_net: { Dining: -200 } },
    ]);
    assert.equal(negBucket.canStack, false);
    assert.equal(negBucket.hasNegativeConflict, true);
    assert.deepEqual(negBucket.legend, []);
    assert.deepEqual(negBucket.segmentsByBucketKey, {});

    const negSlice = buildStackedTrendData([
      {
        key: '2026-10',
        net_spend_minor: 500,
        by_category_net: { Dining: 800, Shopping: -300 },
      },
    ]);
    assert.equal(negSlice.canStack, false);
    assert.equal(negSlice.hasNegativeConflict, true);
    assert.deepEqual(negSlice.legend, []);
    assert.deepEqual(negSlice.segmentsByBucketKey, {});
  });

  it('returns empty inactive state when no bucket includes by_category_net', () => {
    const empty = buildStackedTrendData([{ key: '2026-10', net_spend_minor: 500 }]);
    assert.equal(empty.hasCategoryData, false);
    assert.equal(empty.canStack, false);
    assert.equal(empty.hasNegativeConflict, false);
  });
});

describe('buildCalendarHeatmap', () => {
  it('builds a 7-column Sun–Sat grid with 4 positive tiers, threshold boundaries, $0 activity, and credit cells', () => {
    // 2026-12-01 is Tuesday (UTC day 2) -> 2 leading empty slots, 31 days, 2 trailing empty slots = 35 cells.
    const hm = buildCalendarHeatmap(
      '2026-12',
      [
        { date: '2026-12-01', net_spend_minor: 2500, item_count: 1 }, // 25% -> tier 1
        { date: '2026-12-02', net_spend_minor: 2501, item_count: 1 }, // >25% -> tier 2
        { date: '2026-12-03', net_spend_minor: 5001, item_count: 2 }, // >50% -> tier 3
        { date: '2026-12-04', net_spend_minor: 7501, item_count: 1 }, // >75% -> tier 4
        { date: '2026-12-05', net_spend_minor: 10000, item_count: 1 }, // 100% -> tier 4
        { date: '2026-12-06', net_spend_minor: 0, item_count: 2 }, // $0 net activity
        { date: '2026-12-07', net_spend_minor: -1500, item_count: 1 }, // credit
        { date: '2026-12-15', net_spend_minor: 4000, item_count: 1 }, // future activity inside current month
      ],
      '2026-12-10',
    );

    assert.equal(hm.leadingEmptyCount, 2);
    assert.equal(hm.daysInMonth, 31);
    assert.equal(hm.cells.length, 35);
    assert.equal(hm.cells[0], null);
    assert.equal(hm.cells[1], null);
    assert.equal(hm.cells[2]?.tier, 1);
    assert.equal(hm.cells[3]?.tier, 2);
    assert.equal(hm.cells[4]?.tier, 3);
    assert.equal(hm.cells[5]?.tier, 4);
    assert.equal(hm.cells[6]?.tier, 4);
    assert.equal(hm.cells[7]?.tier, 0);
    assert.equal(hm.cells[7]?.isZeroNetActivity, true);
    assert.equal(hm.cells[7]?.hasActivity, true);
    assert.equal(hm.cells[8]?.tier, 'credit');
    assert.equal(hm.hasCreditDay, true);
    assert.equal(hm.cells[11]?.isToday, true);
    assert.equal(hm.cells[12]?.isFuture, true);
    // Future-dated activity stays active with its tier without altering no-spend count over elapsed days 1..10.
    assert.equal(hm.cells[16]?.isFuture, true);
    assert.equal(hm.cells[16]?.hasActivity, true);
    assert.equal(hm.cells[16]?.tier, 2);

    // Current month capped at 10 elapsed days; days 1..7 all have activity -> 3 no-spend days.
    assert.equal(hm.noSpendIsPartialMonth, true);
    assert.equal(hm.noSpendBasisDays, 10);
    assert.equal(hm.noSpendDays, 3);
    assert.equal(hm.noSpendLabel, '3 no-spend days');
  });

  it('handles Sunday/Saturday month starts, leap-year Feb, single/equal/credit-only activity, and singular/zero labels', () => {
    // 2026-02-01 is Sunday -> 0 leading, 28 cells.
    const feb26 = buildCalendarHeatmap(
      '2026-02',
      [{ date: '2026-02-14', net_spend_minor: 1000, item_count: 1 }],
      '2026-12-10',
    );
    assert.equal(feb26.leadingEmptyCount, 0);
    assert.equal(feb26.cells.length, 28);
    assert.equal(feb26.cells[13]?.tier, 4);
    assert.equal(feb26.noSpendDays, 27);
    assert.equal(feb26.noSpendLabel, '27 no-spend days');

    // 2026-08-01 is Saturday -> 6 leading, 31 days -> 42 cells.
    const aug26 = buildCalendarHeatmap(
      '2026-08',
      [
        { date: '2026-08-01', net_spend_minor: 500, item_count: 1 },
        { date: '2026-08-02', net_spend_minor: 500, item_count: 1 },
      ],
      '2026-12-10',
    );
    assert.equal(aug26.leadingEmptyCount, 6);
    assert.equal(aug26.cells.length, 42);
    assert.equal(aug26.cells[6]?.tier, 4);
    assert.equal(aug26.cells[7]?.tier, 4);

    // 2024-02 is leap year -> 29 days.
    const leap = buildCalendarHeatmap('2024-02', [], '2026-12-10');
    assert.equal(leap.daysInMonth, 29);

    // Credit-only / $0-only -> maxPositiveMinor === 0.
    const creditOnly = buildCalendarHeatmap(
      '2026-12',
      [{ date: '2026-12-01', net_spend_minor: -300, item_count: 1 }],
      '2026-12-01',
    );
    assert.equal(creditOnly.maxPositiveMinor, 0);
    assert.equal(creditOnly.cells[2]?.tier, 'credit');
    assert.equal(creditOnly.noSpendBasisDays, 1);
    assert.equal(creditOnly.noSpendDays, 0);
    assert.equal(creditOnly.noSpendLabel, '0 no-spend days');

    const zeroOnly = buildCalendarHeatmap(
      '2026-12',
      [{ date: '2026-12-01', net_spend_minor: 0, item_count: 2 }],
      '2026-12-02',
    );
    assert.equal(zeroOnly.maxPositiveMinor, 0);
    assert.equal(zeroOnly.noSpendDays, 1);
    assert.equal(zeroOnly.noSpendLabel, '1 no-spend day');

    const future = buildCalendarHeatmap('2027-01', [], '2026-12-10');
    assert.equal(future.noSpendDays, null);
    assert.equal(future.noSpendLabel, null);
  });
});
