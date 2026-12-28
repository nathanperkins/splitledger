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
    assert.equal(scale.bars[0].posPct, 50);
    assert.equal(scale.bars[1].isZero, true);
    assert.equal(scale.bars[2].posPct, 100);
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
    assert.equal(scale.bars[0].posPct, 100);
    assert.equal(scale.bars[1].negPct, 100);
    assert.equal(scale.bars[1].isNegative, true);
    assert.equal(scale.bars[2].isZero, true);
  });

  it('handles all-negative net spend (refund-only window) cleanly', () => {
    const scale = computeTrendBarScale([
      { net_spend_minor: -500 },
      { net_spend_minor: -1000 },
    ]);
    assert.equal(scale.hasAnyValue, true);
    assert.equal(scale.hasNegative, true);
    assert.equal(scale.posZonePct, 0);
    assert.equal(scale.negZonePct, 100);
    assert.equal(scale.bars[0].negPct, 50);
    assert.equal(scale.bars[1].negPct, 100);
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
});
