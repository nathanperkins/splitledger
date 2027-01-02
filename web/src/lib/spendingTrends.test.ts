import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import {
  buildTrendBarAriaLabel,
  buildTrendBucketAriaLabel,
  computeTrendBarScale,
  computeTrendBucketsSummary,
  formatCompactTrendAmount,
  formatTrendBucketDelta,
  formatTrendDelta,
  parseTrendMonthLabel,
} from './spendingTrends.ts';

describe('spendingTrends helpers', () => {
  it('parses YYYY-MM labels without timezone drift', () => {
    assert.deepEqual(parseTrendMonthLabel('2026-01'), {
      short: 'Jan',
      initial: 'J',
      full: 'January 2026',
      year: '2026',
    });
    assert.deepEqual(parseTrendMonthLabel('2025-11', true), {
      short: "Nov '25",
      initial: 'N',
      full: 'November 2025',
      year: '2025',
    });
  });

  it('formats compact trend values across USD, JPY, zero, and negative amounts', () => {
    assert.equal(formatCompactTrendAmount(0, 'USD'), '$0');
    assert.equal(formatCompactTrendAmount(450, 'USD'), '$4.50');
    assert.equal(formatCompactTrendAmount(12000, 'USD'), '$120');
    assert.equal(formatCompactTrendAmount(125000, 'USD'), '$1.3k');
    assert.equal(formatCompactTrendAmount(1250000, 'USD'), '$13k');
    assert.equal(formatCompactTrendAmount(-2000, 'USD'), '-$20');
    assert.equal(formatCompactTrendAmount(0, 'JPY'), '¥0');
    assert.equal(formatCompactTrendAmount(1500, 'JPY'), '¥1.5k');
    assert.equal(formatCompactTrendAmount(-500, 'JPY'), '-¥500');
  });

  it('handles all-zero datasets without NaN or Infinity', () => {
    const scale = computeTrendBarScale([
      { net_spend_minor: 0 },
      { net_spend_minor: 0 },
      { net_spend_minor: 0 },
    ]);
    assert.equal(scale.hasAnyValue, false);
    assert.equal(scale.hasNegative, false);
    assert.equal(scale.posZonePct, 100);
    assert.equal(scale.negZonePct, 0);
    assert.ok(scale.bars.every((b) => b.isZero && b.posPct === 0 && b.negPct === 0));
  });

  it('scales positive bars proportionally to max net spend', () => {
    const scale = computeTrendBarScale([
      { net_spend_minor: 5000 },
      { net_spend_minor: 0 },
      { net_spend_minor: 10000 },
    ]);
    assert.equal(scale.hasAnyValue, true);
    assert.equal(scale.hasNegative, false);
    const [b0, b1, b2] = scale.bars;
    assert.ok(b0);
    assert.ok(b1);
    assert.ok(b2);
    assert.equal(b0.posPct, 50);
    assert.equal(b1.isZero, true);
    assert.equal(b2.posPct, 100);
  });

  it('scales mixed positive and negative bars around a zero baseline', () => {
    const scale = computeTrendBarScale([
      { net_spend_minor: 10000 },
      { net_spend_minor: -2500 },
      { net_spend_minor: 0 },
    ]);
    assert.equal(scale.hasAnyValue, true);
    assert.equal(scale.hasNegative, true);
    assert.equal(scale.posZonePct, 80);
    assert.equal(scale.negZonePct, 20);
    const [b0, b1, b2] = scale.bars;
    assert.ok(b0);
    assert.ok(b1);
    assert.ok(b2);
    assert.equal(b0.posPct, 100);
    assert.equal(b1.negPct, 100);
    assert.equal(b1.isNegative, true);
    assert.equal(b2.isZero, true);
  });

  it('handles all-negative net spend (refund-only window) cleanly', () => {
    const scale = computeTrendBarScale([{ net_spend_minor: -500 }, { net_spend_minor: -1000 }]);
    assert.equal(scale.hasAnyValue, true);
    assert.equal(scale.hasNegative, true);
    assert.equal(scale.posZonePct, 0);
    assert.equal(scale.negZonePct, 100);
    const [b0, b1] = scale.bars;
    assert.ok(b0);
    assert.ok(b1);
    assert.equal(b0.negPct, 50);
    assert.equal(b1.negPct, 100);
  });

  it('formats delta vs prior month with symbol and optional percentage', () => {
    assert.equal(formatTrendDelta(undefined, undefined), null);
    assert.deepEqual(formatTrendDelta(0, 0), {
      direction: 'flat',
      symbol: '→',
      label: 'No change vs prior month',
    });
    assert.deepEqual(formatTrendDelta(5000, 83.3), {
      direction: 'up',
      symbol: '↑',
      label: '+$50.00 (+83.3%) vs prior month',
    });
    assert.deepEqual(formatTrendDelta(-2000, -20.0), {
      direction: 'down',
      symbol: '↓',
      label: '-$20.00 (-20.0%) vs prior month',
    });
    assert.deepEqual(formatTrendDelta(13000, null), {
      direction: 'up',
      symbol: '↑',
      label: '+$130.00 vs prior month',
    });
  });

  it('builds accessible bar aria labels with refund and pending details', () => {
    assert.equal(
      buildTrendBarAriaLabel({
        month: '2026-01',
        gross_spend_minor: 12000,
        confirmed_refunds_minor: 0,
        net_spend_minor: 12000,
        pending_refunds_minor: 0,
      }),
      'January 2026: $120.00 net spend',
    );
    assert.equal(
      buildTrendBarAriaLabel({
        month: '2026-01',
        gross_spend_minor: 12000,
        confirmed_refunds_minor: 1000,
        net_spend_minor: 11000,
        pending_refunds_minor: 1500,
      }),
      'January 2026: $110.00 net spend (gross $120.00, confirmed refunds $10.00, pending returns $15.00)',
    );
  });

  it('computes adaptive trend bucket summary and formats yearly/monthly deltas', () => {
    const summary = computeTrendBucketsSummary([
      {
        key: '2024',
        label: '2024',
        full_label: '2024',
        granularity: 'year',
        gross_spend_minor: 20000,
        confirmed_refunds_minor: 0,
        net_spend_minor: 20000,
        pending_refunds_minor: 0,
      },
      {
        key: '2025',
        label: '2025',
        full_label: '2025',
        granularity: 'year',
        gross_spend_minor: 10000,
        confirmed_refunds_minor: 2000,
        net_spend_minor: 8000,
        pending_refunds_minor: 0,
      },
    ]);
    assert.deepEqual(summary, {
      averageNetSpendMinor: 14000,
      deltaVsPriorMinor: -12000,
      deltaVsPriorPct: -60,
      comparisonUnit: 'year',
    });
    assert.deepEqual(formatTrendBucketDelta(-12000, -60, 'USD', 'year'), {
      direction: 'down',
      symbol: '↓',
      label: '-$120.00 (-60.0%) vs prior year',
    });
    assert.equal(
      buildTrendBucketAriaLabel(
        {
          key: '2025',
          label: '2025',
          full_label: '2025',
          granularity: 'year',
          gross_spend_minor: 10000,
          confirmed_refunds_minor: 2000,
          net_spend_minor: 8000,
          pending_refunds_minor: 500,
        },
        'USD',
      ),
      '2025: $80.00 net spend (gross $100.00, confirmed refunds $20.00, pending returns $5.00)',
    );
    assert.equal(
      buildTrendBucketAriaLabel(
        {
          key: '2025',
          label: '2025',
          full_label: '2025',
          granularity: 'year',
          gross_spend_minor: 10000,
          confirmed_refunds_minor: 2000,
          net_spend_minor: 8000,
          pending_refunds_minor: 500,
        },
        'USD',
        true,
      ),
      '2025: $80.00 your share net spend (gross $100.00, confirmed credits $20.00, pending credits $5.00)',
    );

    // Negative half-away-from-zero matches backend big.Int rounding (-101 / 2 -> -51, not -50).
    const negHalf = computeTrendBucketsSummary([
      {
        key: '2026-10',
        label: 'Oct',
        full_label: 'October 2026',
        granularity: 'month',
        gross_spend_minor: 0,
        confirmed_refunds_minor: 101,
        net_spend_minor: -101,
        pending_refunds_minor: 0,
      },
      {
        key: '2026-11',
        label: 'Nov',
        full_label: 'November 2026',
        granularity: 'month',
        gross_spend_minor: 0,
        confirmed_refunds_minor: 0,
        net_spend_minor: 0,
        pending_refunds_minor: 0,
      },
    ]);
    assert.equal(negHalf?.averageNetSpendMinor, -51);
  });

  it('computes exact avgLineBottomPct across positive, mixed, negative, single, and zero windows', () => {
    // All-zero -> null
    assert.equal(
      computeTrendBarScale([{ net_spend_minor: 0 }, { net_spend_minor: 0 }]).avgLineBottomPct,
      null,
    );
    // Single bucket -> null
    assert.equal(computeTrendBarScale([{ net_spend_minor: 5000 }]).avgLineBottomPct, null);
    // Average equals zero -> null
    assert.equal(
      computeTrendBarScale([{ net_spend_minor: 5000 }, { net_spend_minor: -5000 }])
        .avgLineBottomPct,
      null,
    );
    // Positive-only: [5000, 0, 10000] -> avg 5000 -> 50%
    assert.equal(
      computeTrendBarScale([
        { net_spend_minor: 5000 },
        { net_spend_minor: 0 },
        { net_spend_minor: 10000 },
      ]).avgLineBottomPct,
      50,
    );
    // Mixed positive/negative with positive avg: [10000, -2500, 0] -> avg 2500, span 12500 -> (2500+2500)/12500 = 40%
    assert.equal(
      computeTrendBarScale([
        { net_spend_minor: 10000 },
        { net_spend_minor: -2500 },
        { net_spend_minor: 0 },
      ]).avgLineBottomPct,
      40,
    );
    // Mixed positive/negative with negative avg: [2000, -10000] -> avg -4000, span 12000 -> (-4000+10000)/12000 = 50%
    assert.equal(
      computeTrendBarScale([{ net_spend_minor: 2000 }, { net_spend_minor: -10000 }])
        .avgLineBottomPct,
      50,
    );
    // All-negative: [-500, -1000] -> avg -750, span 1000 -> (-750+1000)/1000 = 25%
    assert.equal(
      computeTrendBarScale([{ net_spend_minor: -500 }, { net_spend_minor: -1000 }])
        .avgLineBottomPct,
      25,
    );
    // All-equal positive -> 100%, all-equal negative -> 0%
    assert.equal(
      computeTrendBarScale([{ net_spend_minor: 5000 }, { net_spend_minor: 5000 }]).avgLineBottomPct,
      100,
    );
    assert.equal(
      computeTrendBarScale([{ net_spend_minor: -5000 }, { net_spend_minor: -5000 }])
        .avgLineBottomPct,
      0,
    );
    // Explicit override avgNetSpendMinor respected and clamped safely
    assert.equal(
      computeTrendBarScale([{ net_spend_minor: 10000 }, { net_spend_minor: 5000 }], 7500)
        .avgLineBottomPct,
      75,
    );
    assert.equal(
      computeTrendBarScale([{ net_spend_minor: 10000 }, { net_spend_minor: 5000 }], 0)
        .avgLineBottomPct,
      null,
    );
  });

  it('formats range granularity deltas against prior interval', () => {
    const summary = computeTrendBucketsSummary([
      {
        key: '2026-12-04_2026-12-08',
        label: 'Dec 4',
        full_label: 'Dec 4 – Dec 8, 2026',
        granularity: 'range',
        gross_spend_minor: 2000,
        confirmed_refunds_minor: 0,
        net_spend_minor: 2000,
        pending_refunds_minor: 0,
      },
      {
        key: '2026-12-09_2026-12-13',
        label: 'Dec 9',
        full_label: 'Dec 9 – Dec 13, 2026',
        granularity: 'range',
        gross_spend_minor: 3000,
        confirmed_refunds_minor: 0,
        net_spend_minor: 3000,
        pending_refunds_minor: 0,
      },
    ]);
    assert.equal(summary?.comparisonUnit, 'range');
    const delta = formatTrendBucketDelta(
      summary?.deltaVsPriorMinor,
      summary?.deltaVsPriorPct,
      'USD',
      summary?.comparisonUnit,
    );
    assert.equal(delta?.label, '+$10.00 (+50.0%) vs prior interval');
    assert.equal(
      formatTrendBucketDelta(0, 0, 'USD', 'range')?.label,
      'No change vs prior interval',
    );
  });
});
