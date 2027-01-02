import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import {
  computeDefaultResumeDate,
  formatFrequencyBadge,
  formatFrequencyRepeatDetail,
  formatRecurringListCadenceMeta,
  groupRecurringByCadence,
  hasTooManyDecimals,
  nextRecurringDueDate,
  normalizeRecurringCadence,
  validateCustomIntervalCount,
} from './recurring.ts';

interface TestRule {
  id: string;
  frequency?: string;
  interval_count?: number;
  interval_unit?: string;
  amount_minor: number;
  next_run_date?: string;
  payee?: string;
}

describe('normalizeRecurringCadence', () => {
  it('normalizes presets, legacy aliases, and custom intervals', () => {
    assert.deepEqual(normalizeRecurringCadence('weekly'), {
      frequency: 'weekly',
      intervalCount: 1,
      intervalUnit: 'weeks',
    });
    assert.deepEqual(normalizeRecurringCadence('monthly'), {
      frequency: 'monthly',
      intervalCount: 1,
      intervalUnit: 'months',
    });
    assert.deepEqual(normalizeRecurringCadence('yearly'), {
      frequency: 'yearly',
      intervalCount: 1,
      intervalUnit: 'years',
    });
    assert.deepEqual(normalizeRecurringCadence('biweekly'), {
      frequency: 'custom',
      intervalCount: 2,
      intervalUnit: 'weeks',
    });
    assert.deepEqual(normalizeRecurringCadence('quarterly'), {
      frequency: 'custom',
      intervalCount: 3,
      intervalUnit: 'months',
    });
    assert.deepEqual(normalizeRecurringCadence('semiannual'), {
      frequency: 'custom',
      intervalCount: 6,
      intervalUnit: 'months',
    });
    assert.deepEqual(normalizeRecurringCadence('semi-annual'), {
      frequency: 'custom',
      intervalCount: 6,
      intervalUnit: 'months',
    });
    assert.deepEqual(normalizeRecurringCadence('semi_annual'), {
      frequency: 'custom',
      intervalCount: 6,
      intervalUnit: 'months',
    });
    assert.deepEqual(normalizeRecurringCadence('custom', 10, 'days'), {
      frequency: 'custom',
      intervalCount: 10,
      intervalUnit: 'days',
    });
    assert.deepEqual(normalizeRecurringCadence('custom', 1, 'days'), {
      frequency: 'custom',
      intervalCount: 1,
      intervalUnit: 'days',
    });
  });

  it('auto-canonicalizes 1 week/month/year custom cadences to presets', () => {
    assert.deepEqual(normalizeRecurringCadence('custom', 1, 'weeks'), {
      frequency: 'weekly',
      intervalCount: 1,
      intervalUnit: 'weeks',
    });
    assert.deepEqual(normalizeRecurringCadence('custom', 1, 'months'), {
      frequency: 'monthly',
      intervalCount: 1,
      intervalUnit: 'months',
    });
    assert.deepEqual(normalizeRecurringCadence('custom', 1, 'years'), {
      frequency: 'yearly',
      intervalCount: 1,
      intervalUnit: 'years',
    });
  });
});

describe('validateCustomIntervalCount', () => {
  it('enforces whole-number bounds per unit', () => {
    assert.deepEqual(validateCustomIntervalCount('6', 'months'), { value: 6, error: '' });
    assert.deepEqual(validateCustomIntervalCount('365', 'days'), { value: 365, error: '' });
    assert.deepEqual(validateCustomIntervalCount('52', 'weeks'), { value: 52, error: '' });
    assert.deepEqual(validateCustomIntervalCount('60', 'months'), { value: 60, error: '' });
    assert.deepEqual(validateCustomIntervalCount('10', 'years'), { value: 10, error: '' });
    assert.equal(validateCustomIntervalCount('0', 'months').value, null);
    assert.equal(validateCustomIntervalCount('61', 'months').value, null);
    assert.equal(validateCustomIntervalCount('11', 'years').value, null);
    assert.equal(validateCustomIntervalCount('53', 'weeks').value, null);
    assert.equal(validateCustomIntervalCount('366', 'days').value, null);
    assert.equal(validateCustomIntervalCount('1.5', 'months').value, null);
    assert.equal(validateCustomIntervalCount('abc', 'days').value, null);
  });
});

describe('cadence formatting helpers', () => {
  it('formats badges, list meta, and repeat details for presets and custom intervals', () => {
    assert.equal(formatFrequencyBadge('custom', 6, 'months'), 'Every 6 months');
    assert.equal(formatFrequencyBadge('custom', 1, 'days'), 'Daily');
    assert.equal(formatFrequencyBadge('custom', 1, 'months'), 'Monthly');

    assert.equal(
      formatRecurringListCadenceMeta('custom', 15, '2027-01-15', 6, 'months'),
      'Every 6 months · Day 15',
    );
    assert.equal(
      formatRecurringListCadenceMeta('custom', 15, '2027-01-15', 2, 'weeks'),
      'Every other Friday',
    );
    assert.equal(
      formatRecurringListCadenceMeta('custom', 15, '2027-01-15', 10, 'days'),
      'Every 10 days',
    );
    assert.equal(
      formatRecurringListCadenceMeta('monthly', 15, '2027-01-15', 1, 'months'),
      'Day 15',
    );
    assert.equal(
      formatFrequencyRepeatDetail('custom', 15, '2027-01-15', 6, 'months'),
      'Repeats every 6 months (day 15)',
    );
    assert.equal(
      formatFrequencyRepeatDetail('custom', 15, '2027-01-15', 2, 'years'),
      'Repeats every 2 years (day 15)',
    );
  });
});

describe('nextRecurringDueDate', () => {
  it('advances days, weeks, months, and years with month-end clamping', () => {
    assert.equal(nextRecurringDueDate('2027-01-15', 'custom', 15, 6, 'months'), '2027-07-15');
    assert.equal(nextRecurringDueDate('2026-08-31', 'custom', 31, 6, 'months'), '2027-02-28');
    assert.equal(nextRecurringDueDate('2027-01-01', 'custom', 1, 10, 'days'), '2027-01-11');
    assert.equal(nextRecurringDueDate('2027-01-01', 'custom', 1, 1, 'days'), '2027-01-02');
    assert.equal(nextRecurringDueDate('2027-01-01', 'custom', 1, 2, 'weeks'), '2027-01-15');
    assert.equal(nextRecurringDueDate('2024-02-29', 'custom', 29, 2, 'years'), '2026-02-28');
    assert.equal(nextRecurringDueDate('2024-02-29', 'custom', 29, 4, 'years'), '2028-02-29');
  });
});

describe('groupRecurringByCadence', () => {
  it('returns an empty array for empty input', () => {
    assert.deepEqual(groupRecurringByCadence([]), []);
  });

  it('orders presets (weekly, monthly, yearly) then custom', () => {
    const rules: TestRule[] = [
      { id: 'r-yearly', frequency: 'yearly', amount_minor: 12000, payee: 'Domain' },
      { id: 'r-monthly', frequency: 'monthly', amount_minor: 5000, payee: 'Internet' },
      {
        id: 'r-semiannual',
        frequency: 'custom',
        interval_count: 6,
        interval_unit: 'months',
        amount_minor: 245868,
        payee: 'Goose Insurance',
      },
      { id: 'r-quarterly', frequency: 'quarterly', amount_minor: 9000, payee: 'Water' },
      { id: 'r-biweekly', frequency: 'biweekly', amount_minor: 3500, payee: 'Lawn' },
      { id: 'r-weekly', frequency: 'weekly', amount_minor: 2250, payee: 'Trash' },
    ];

    const groups = groupRecurringByCadence(rules);
    assert.deepEqual(
      groups.map((g) => ({
        frequency: g.frequency,
        label: g.label,
        ids: g.items.map((item) => item.id),
      })),
      [
        { frequency: 'weekly', label: 'Weekly', ids: ['r-weekly'] },
        { frequency: 'monthly', label: 'Monthly', ids: ['r-monthly'] },
        { frequency: 'yearly', label: 'Yearly', ids: ['r-yearly'] },
        {
          frequency: 'custom',
          label: 'Custom',
          ids: ['r-semiannual', 'r-quarterly', 'r-biweekly'],
        },
      ],
    );
  });

  it('canonicalizes custom 1-month/week/year rules into preset sections and omits empty groups', () => {
    const rules: TestRule[] = [
      {
        id: 'q1',
        frequency: 'custom',
        interval_count: 3,
        interval_unit: 'months',
        amount_minor: 12000,
      },
      {
        id: 'm1',
        frequency: 'custom',
        interval_count: 1,
        interval_unit: 'months',
        amount_minor: 5000,
      },
      { id: 'w1', frequency: 'weekly', amount_minor: 2000 },
    ];

    const groups = groupRecurringByCadence(rules);
    assert.deepEqual(
      groups.map((g) => ({ frequency: g.frequency, ids: g.items.map((i) => i.id) })),
      [
        { frequency: 'weekly', ids: ['w1'] },
        { frequency: 'monthly', ids: ['m1'] },
        { frequency: 'custom', ids: ['q1'] },
      ],
    );
  });

  it('sorts items by amount_minor descending including zero and large minor units', () => {
    const rules: TestRule[] = [
      { id: 'zero', frequency: 'monthly', amount_minor: 0 },
      { id: 'mid', frequency: 'monthly', amount_minor: 15000 },
      { id: 'huge', frequency: 'monthly', amount_minor: 999_999_999 },
      { id: 'small', frequency: 'monthly', amount_minor: 1 },
    ];

    const groups = groupRecurringByCadence(rules);
    assert.equal(groups.length, 1);
    assert.deepEqual(
      groups[0]?.items.map((r) => r.id),
      ['huge', 'mid', 'small', 'zero'],
    );
  });

  it('tie-breaks deterministically by next_run_date, payee, then id ascending', () => {
    const rules: TestRule[] = [
      {
        id: 'id-b',
        frequency: 'monthly',
        amount_minor: 5000,
        next_run_date: '2027-01-10',
        payee: 'Alpha',
      },
      {
        id: 'id-a',
        frequency: 'monthly',
        amount_minor: 5000,
        next_run_date: '2027-01-10',
        payee: 'Alpha',
      },
      {
        id: 'payee-z',
        frequency: 'monthly',
        amount_minor: 5000,
        next_run_date: '2027-01-10',
        payee: 'Zulu',
      },
      {
        id: 'earlier',
        frequency: 'monthly',
        amount_minor: 5000,
        next_run_date: '2027-01-01',
        payee: 'Zed',
      },
      { id: 'missing-date', frequency: 'monthly', amount_minor: 5000, payee: 'Beta' },
    ];

    const groups = groupRecurringByCadence(rules);
    assert.equal(groups.length, 1);
    assert.deepEqual(
      groups[0]?.items.map((r) => r.id),
      ['missing-date', 'earlier', 'id-a', 'id-b', 'payee-z'],
    );
  });

  it('normalizes unknown, blank, undefined, and mixed-case frequencies', () => {
    const rules: TestRule[] = [
      { id: 'blank', frequency: '   ', amount_minor: 100 },
      { id: 'unknown', frequency: 'fortnightly', amount_minor: 200 },
      { id: 'undef', amount_minor: 300 },
      { id: 'upper-weekly', frequency: ' WEEKLY ', amount_minor: 400 },
    ];

    const groups = groupRecurringByCadence(rules);
    assert.deepEqual(
      groups.map((g) => ({
        frequency: g.frequency,
        ids: g.items.map((item) => item.id),
      })),
      [
        { frequency: 'weekly', ids: ['upper-weekly'] },
        { frequency: 'monthly', ids: ['undef', 'unknown', 'blank'] },
      ],
    );
  });

  it('does not mutate the input array', () => {
    const rules: TestRule[] = [
      { id: 'b', frequency: 'monthly', amount_minor: 100, next_run_date: '2027-02-01' },
      { id: 'a', frequency: 'weekly', amount_minor: 500, next_run_date: '2027-01-01' },
      { id: 'c', frequency: 'monthly', amount_minor: 900, next_run_date: '2027-03-01' },
    ];
    const snapshot = rules.map((r) => r.id);

    groupRecurringByCadence(rules);
    assert.deepEqual(
      rules.map((r) => r.id),
      snapshot,
    );
  });
});

describe('computeDefaultResumeDate', () => {
  it('returns stored date unchanged when already in the future or same day', () => {
    assert.equal(computeDefaultResumeDate('2027-03-15', 15, 'monthly', '2027-01-01'), '2027-03-15');
    assert.equal(computeDefaultResumeDate('2027-01-01', 1, 'monthly', '2027-01-01'), '2027-01-01');
  });

  it('advances monthly dates past today and preserves month-end clamping', () => {
    assert.equal(computeDefaultResumeDate('2026-08-15', 15, 'monthly', '2027-01-01'), '2027-01-15');
    assert.equal(computeDefaultResumeDate('2026-01-31', 31, 'monthly', '2026-02-10'), '2026-02-28');
    assert.equal(computeDefaultResumeDate('2026-01-31', 31, 'monthly', '2026-03-01'), '2026-03-31');
    assert.equal(computeDefaultResumeDate('2024-01-31', 31, 'monthly', '2024-02-15'), '2024-02-29');
    assert.equal(computeDefaultResumeDate('2024-01-31', 31, 'monthly', '2024-03-01'), '2024-03-31');
  });

  it('handles weekly, yearly, legacy aliases, and custom cadences', () => {
    assert.equal(computeDefaultResumeDate('2026-12-14', 14, 'weekly', '2027-01-01'), '2027-01-04');
    assert.equal(
      computeDefaultResumeDate('2026-11-30', 30, 'biweekly', '2027-01-01'),
      '2027-01-11',
    );
    assert.equal(
      computeDefaultResumeDate('2026-08-31', 31, 'quarterly', '2027-01-01'),
      '2027-02-28',
    );
    assert.equal(
      computeDefaultResumeDate('2026-11-30', 31, 'quarterly', '2027-03-01'),
      '2027-05-31',
    );
    assert.equal(
      computeDefaultResumeDate('2026-07-15', 15, 'custom', '2027-01-01', 6, 'months'),
      '2027-01-15',
    );
    assert.equal(
      computeDefaultResumeDate('2026-12-20', 20, 'custom', '2027-01-01', 10, 'days'),
      '2027-01-09',
    );
    assert.equal(computeDefaultResumeDate('2024-02-29', 29, 'yearly', '2025-01-01'), '2025-02-28');
    assert.equal(computeDefaultResumeDate('2024-02-29', 29, 'yearly', '2027-03-01'), '2028-02-29');
  });

  it('falls back safely on invalid dates and clamps zero anchor days to 1', () => {
    assert.equal(computeDefaultResumeDate('not-a-date', 15, 'monthly', '2027-01-01'), '2027-01-01');
    assert.equal(computeDefaultResumeDate('2026-01-15', 0, 'monthly', '2026-02-10'), '2026-03-01');
    assert.equal(computeDefaultResumeDate('2026-01-15', 15, 'monthly', 'bad-today'), '2026-01-15');
  });
});

describe('hasTooManyDecimals', () => {
  it('flags trailing dots and fractional digits for zero-decimal JPY', () => {
    assert.equal(hasTooManyDecimals('10.', 'JPY'), true);
    assert.equal(hasTooManyDecimals('10.0', 'JPY'), true);
    assert.equal(hasTooManyDecimals('¥1000.5', 'JPY'), true);
    assert.equal(hasTooManyDecimals('1000', 'JPY'), false);
  });

  it('flags excess decimals for USD while letting multi-dot strings pass to syntax check', () => {
    assert.equal(hasTooManyDecimals('12.345', 'USD'), true);
    assert.equal(hasTooManyDecimals('$12.34', 'USD'), false);
    assert.equal(hasTooManyDecimals('12.', 'USD'), false);
    assert.equal(hasTooManyDecimals('1.2.3', 'USD'), false);
  });
});
