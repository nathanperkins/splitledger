import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  ALL_LEDGER_DATE_RANGE,
  areLedgerDateRangesEqual,
  buildPresetLedgerDateRange,
  formatLedgerActiveRangeHeading,
  formatLedgerDateSpan,
  formatLedgerDateTriggerLabel,
  isValidISODate,
  matchesPresetLedgerDateRange,
  monthDateBounds,
  parseValidAroundDays,
  parseValidISODate,
  resolveLedgerDateRange,
  shiftPlainDate,
  stepLedgerDateRange,
  subtractMonthsPlainDate,
} from './ledgerDateRange.ts';

describe('ledgerDateRange validation', () => {
  it('validates strict calendar ISO dates including leap years', () => {
    assert.equal(isValidISODate('2024-02-29'), true);
    assert.equal(isValidISODate('2026-02-29'), false);
    assert.equal(isValidISODate('2026-02-30'), false);
    assert.equal(isValidISODate('2026-3-1'), false);
    assert.equal(isValidISODate('0000-01-01'), false);
    assert.equal(parseValidISODate(' 2026-11-15 '), '2026-11-15');
    assert.equal(parseValidISODate('bad'), undefined);
  });

  it('validates around days strictly in 1..90', () => {
    assert.equal(parseValidAroundDays(1), 1);
    assert.equal(parseValidAroundDays('7'), 7);
    assert.equal(parseValidAroundDays('90'), 90);
    assert.equal(parseValidAroundDays('0'), undefined);
    assert.equal(parseValidAroundDays('91'), undefined);
    assert.equal(parseValidAroundDays('-7'), undefined);
    assert.equal(parseValidAroundDays('7.5'), undefined);
    assert.equal(parseValidAroundDays('abc'), undefined);
  });
});

describe('ledgerDateRange arithmetic and resolution', () => {
  it('shifts dates cleanly across month and year boundaries', () => {
    assert.equal(shiftPlainDate('2027-01-01', -7), '2026-12-25');
    assert.equal(shiftPlainDate('2027-01-01', 7), '2027-01-08');
    assert.equal(shiftPlainDate('2024-02-28', 1), '2024-02-29');
    assert.equal(shiftPlainDate('2026-02-28', 1), '2026-03-01');
  });

  it('clamps month-end days when subtracting months', () => {
    assert.equal(subtractMonthsPlainDate('2026-05-31', 3), '2026-02-28');
    assert.equal(subtractMonthsPlainDate('2024-05-31', 3), '2024-02-29');
    assert.equal(subtractMonthsPlainDate('2027-01-15', 3), '2026-10-15');
  });

  it('computes month bounds for leap and non-leap February', () => {
    assert.deepEqual(monthDateBounds('2024-02'), {
      dateFrom: '2024-02-01',
      dateTo: '2024-02-29',
    });
    assert.deepEqual(monthDateBounds('2026-02'), {
      dateFrom: '2026-02-01',
      dateTo: '2026-02-28',
    });
    assert.deepEqual(monthDateBounds('2026-11'), {
      dateFrom: '2026-11-01',
      dateTo: '2026-11-30',
    });
  });

  it('resolves all range variants into inclusive date_from/date_to bounds', () => {
    assert.deepEqual(resolveLedgerDateRange(ALL_LEDGER_DATE_RANGE), {});
    assert.deepEqual(resolveLedgerDateRange({ kind: 'month', month: '2026-03' }), {
      dateFrom: '2026-03-01',
      dateTo: '2026-03-31',
    });
    assert.deepEqual(resolveLedgerDateRange({ kind: 'year', year: '2026' }), {
      dateFrom: '2026-01-01',
      dateTo: '2026-12-31',
    });
    assert.deepEqual(resolveLedgerDateRange({ kind: 'around', date: '2027-01-01', days: 7 }), {
      dateFrom: '2026-12-25',
      dateTo: '2027-01-08',
    });
    assert.deepEqual(resolveLedgerDateRange({ kind: 'custom', from: '2026-03-01', to: '' }), {
      dateFrom: '2026-03-01',
    });
    assert.deepEqual(resolveLedgerDateRange({ kind: 'custom', from: '', to: '2026-03-20' }), {
      dateTo: '2026-03-20',
    });
  });

  it('builds, matches, and steps presets accurately', () => {
    const today = '2027-01-01';
    const thisMonth = buildPresetLedgerDateRange('this_month', today);
    assert.deepEqual(thisMonth, { kind: 'month', month: '2027-01' });
    assert.equal(matchesPresetLedgerDateRange(thisMonth, 'this_month', today), true);

    assert.deepEqual(buildPresetLedgerDateRange('last_month', today), {
      kind: 'month',
      month: '2026-12',
    });
    assert.deepEqual(buildPresetLedgerDateRange('last_30_days', today), {
      kind: 'custom',
      from: '2026-12-03',
      to: '2027-01-01',
    });
    assert.deepEqual(buildPresetLedgerDateRange('last_3_months', today), {
      kind: 'custom',
      from: '2026-10-01',
      to: '2027-01-01',
    });
    assert.deepEqual(buildPresetLedgerDateRange('this_year', today), {
      kind: 'year',
      year: '2027',
    });

    assert.deepEqual(stepLedgerDateRange({ kind: 'month', month: '2027-01' }, -1), {
      kind: 'month',
      month: '2026-12',
    });
    assert.deepEqual(stepLedgerDateRange({ kind: 'year', year: '2027' }, 1), {
      kind: 'year',
      year: '2028',
    });
    const around = { kind: 'around' as const, date: '2027-01-01', days: 7 };
    assert.equal(areLedgerDateRangesEqual(stepLedgerDateRange(around, 1), around), true);
  });
});

describe('ledgerDateRange formatting', () => {
  it('formats compact trigger labels and active headings', () => {
    const today = '2027-01-01';
    assert.equal(formatLedgerDateTriggerLabel(ALL_LEDGER_DATE_RANGE, today), 'All');
    assert.equal(
      formatLedgerDateTriggerLabel({ kind: 'month', month: '2026-03' }, today),
      'Mar 2026',
    );
    assert.equal(formatLedgerDateTriggerLabel({ kind: 'year', year: '2026' }, today), '2026');
    assert.equal(
      formatLedgerDateTriggerLabel({ kind: 'around', date: '2027-01-15', days: 7 }, today),
      '±7d · Jan 15',
    );
    assert.equal(
      formatLedgerDateTriggerLabel(buildPresetLedgerDateRange('last_30_days', today), today),
      'Last 30 days',
    );
    assert.equal(
      formatLedgerDateTriggerLabel(buildPresetLedgerDateRange('last_3_months', today), today),
      'Last 3 months',
    );
    assert.equal(formatLedgerDateSpan('2026-03-08', '2026-03-22'), 'Mar 8 – Mar 22, 2026');
    assert.equal(formatLedgerDateSpan('2026-12-25', '2027-01-08'), 'Dec 25, 2026 – Jan 8, 2027');
    assert.equal(formatLedgerDateSpan('2026-03-15', '2026-03-15'), 'Mar 15, 2026');
    assert.equal(formatLedgerDateSpan('2026-03-01', undefined), 'From Mar 1, 2026');
    assert.equal(formatLedgerDateSpan(undefined, '2026-03-20'), 'Through Mar 20, 2026');

    assert.deepEqual(
      formatLedgerActiveRangeHeading({ kind: 'around', date: '2026-03-15', days: 7 }),
      {
        primary: '±7d around Mar 15, 2026',
        secondary: 'Mar 8 – Mar 22, 2026',
      },
    );
    assert.deepEqual(formatLedgerActiveRangeHeading({ kind: 'year', year: '2026' }), {
      primary: '2026',
      secondary: 'Jan – Dec',
    });
  });
});
