import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import {
  computeDefaultResumeDate,
  groupRecurringByCadence,
  hasTooManyDecimals,
} from './recurring.ts';

interface TestRule {
  id: string;
  frequency?: string;
  amount_minor: number;
  next_run_date?: string;
  payee?: string;
}

describe('groupRecurringByCadence', () => {
  it('returns an empty array for empty input', () => {
    assert.deepEqual(groupRecurringByCadence([]), []);
  });

  it('orders all five cadences from weekly to yearly', () => {
    const rules: TestRule[] = [
      { id: 'r-yearly', frequency: 'yearly', amount_minor: 12000, payee: 'Domain' },
      { id: 'r-monthly', frequency: 'monthly', amount_minor: 5000, payee: 'Internet' },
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
        { frequency: 'biweekly', label: 'Biweekly', ids: ['r-biweekly'] },
        { frequency: 'monthly', label: 'Monthly', ids: ['r-monthly'] },
        { frequency: 'quarterly', label: 'Quarterly', ids: ['r-quarterly'] },
        { frequency: 'yearly', label: 'Yearly', ids: ['r-yearly'] },
      ],
    );
  });

  it('omits empty cadence groups', () => {
    const rules: TestRule[] = [
      { id: 'q1', frequency: 'quarterly', amount_minor: 12000 },
      { id: 'w1', frequency: 'weekly', amount_minor: 2000 },
    ];

    const groups = groupRecurringByCadence(rules);
    assert.deepEqual(
      groups.map((g) => g.frequency),
      ['weekly', 'quarterly'],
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

  it('handles weekly, biweekly, quarterly, and yearly cadences', () => {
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
