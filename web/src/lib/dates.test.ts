import assert from 'node:assert/strict';
import { afterEach, beforeEach, describe, it } from 'node:test';

import {
  currentYear,
  currentYearQuarter,
  ensureTemporal,
  formatEventDateTime,
  formatEventTimeRange,
  formatQuarterMonthsRange,
  formatYearQuarter,
  isTimestampString,
  shiftYear,
  shiftYearQuarter,
} from './dates.ts';

describe('dates timestamp helpers', () => {
  const originalTz = process.env.TZ;

  beforeEach(async () => {
    await ensureTemporal();
    process.env.TZ = 'America/Los_Angeles';
  });

  afterEach(() => {
    if (originalTz === undefined) {
      delete process.env.TZ;
    } else {
      process.env.TZ = originalTz;
    }
  });

  describe('isTimestampString', () => {
    it('returns true for valid RFC 3339 instants', () => {
      assert.equal(isTimestampString('2026-12-27T04:14:00Z'), true);
      assert.equal(isTimestampString('2026-12-27T04:14:00.123456Z'), true);
      assert.equal(isTimestampString('2026-12-26T20:14:00-08:00'), true);
      assert.equal(isTimestampString('2026-12-27T04:14:00+00:00'), true);
      assert.equal(isTimestampString('2026-12-27 04:14:00z'), true);
      assert.equal(isTimestampString('  2026-12-27T04:14:00Z  '), true);
    });

    it('returns false for pure YYYY-MM-DD dates, empty strings, and invalid timestamps', () => {
      assert.equal(isTimestampString('2026-12-26'), false);
      assert.equal(isTimestampString('2026-12'), false);
      assert.equal(isTimestampString(''), false);
      assert.equal(isTimestampString('   '), false);
      assert.equal(isTimestampString('2026-02-30T12:00:00Z'), false);
      assert.equal(isTimestampString('2026-13-01T00:00:00Z'), false);
      assert.equal(isTimestampString('2026-12-26T25:00:00Z'), false);
      assert.equal(isTimestampString('2026-12-26T20:14:00'), false);
      assert.equal(isTimestampString('not-a-timestamp'), false);
      assert.equal(isTimestampString('Dec 26, 2026'), false);
      assert.equal(isTimestampString('foo 2026'), false);
    });
  });

  describe('formatEventDateTime', () => {
    it('returns empty string for empty or whitespace inputs', () => {
      assert.equal(formatEventDateTime(''), '');
      assert.equal(formatEventDateTime('   '), '');
    });

    it('passes pure YYYY-MM-DD dates through as date-only', () => {
      assert.equal(formatEventDateTime('2026-12-26'), 'Dec 26, 2026');
      assert.equal(formatEventDateTime(' 2026-01-05 '), 'Jan 5, 2026');
    });

    it('formats RFC 3339 instants with date, time, and short timezone without seconds', () => {
      assert.equal(
        formatEventDateTime('2026-12-27T04:14:39Z'),
        'Dec 26, 2026, 8:14 PM PST',
      );
      assert.equal(
        formatEventDateTime('2026-07-15T19:05:00Z'),
        'Jul 15, 2026, 12:05 PM PDT',
      );

      process.env.TZ = 'UTC';
      assert.equal(
        formatEventDateTime('2026-12-27T04:14:39Z'),
        'Dec 27, 2026, 4:14 AM UTC',
      );
    });

    it('returns trimmed input on invalid strings', () => {
      assert.equal(formatEventDateTime('  not-a-timestamp  '), 'not-a-timestamp');
      assert.equal(formatEventDateTime('2026-02-30T12:00:00Z'), '2026-02-30T12:00:00Z');
    });

    it('falls back to Date.parse cleanly when Temporal is unavailable without misparsing invalid dates', () => {
      const globalWithTemporal = globalThis as { Temporal?: unknown };
      const savedTemporal = globalWithTemporal.Temporal;
      globalWithTemporal.Temporal = undefined;
      try {
        assert.equal(
          formatEventDateTime('2026-12-27T04:14:00Z'),
          'Dec 26, 2026, 8:14 PM PST',
        );
        assert.equal(isTimestampString('2026-02-30T12:00:00Z'), false);
        assert.equal(formatEventDateTime('2026-02-30T12:00:00Z'), '2026-02-30T12:00:00Z');
        assert.equal(isTimestampString('foo 2026'), false);
        assert.equal(formatEventDateTime('foo 2026'), 'foo 2026');
      } finally {
        globalWithTemporal.Temporal = savedTemporal;
      }
    });
  });

  describe('formatEventTimeRange', () => {
    it('handles empty or equal timestamps', () => {
      assert.equal(formatEventTimeRange('', ''), '');
      assert.equal(
        formatEventTimeRange('', '2026-12-27T04:14:00Z'),
        'Dec 26, 2026, 8:14 PM PST',
      );
      assert.equal(
        formatEventTimeRange('2026-12-27T04:14:00Z', ''),
        'Dec 26, 2026, 8:14 PM PST',
      );
      assert.equal(
        formatEventTimeRange('2026-12-27T04:14:00Z', '2026-12-27T04:14:00Z'),
        'Dec 26, 2026, 8:14 PM PST',
      );
    });

    it('collapses timestamps that fall in the same minute', () => {
      assert.equal(
        formatEventTimeRange('2026-12-27T04:14:05Z', '2026-12-27T04:14:55Z'),
        'Dec 26, 2026, 8:14 PM PST',
      );
    });

    it('formats same-day ranges concisely with a single date and timezone', () => {
      assert.equal(
        formatEventTimeRange('2026-12-27T04:10:00Z', '2026-12-27T04:14:00Z'),
        'Dec 26, 2026, 8:10 PM – 8:14 PM PST',
      );
    });

    it('preserves both timezone abbreviations across a same-day DST transition', () => {
      assert.equal(
        formatEventTimeRange('2026-11-01T08:30:00Z', '2026-11-01T09:30:00Z'),
        'Nov 1, 2026, 1:30 AM PDT – 1:30 AM PST',
      );
    });

    it('formats cross-day ranges in full based on local timezone', () => {
      // Dec 26 11:55 PM PST -> Dec 27 12:03 AM PST
      assert.equal(
        formatEventTimeRange('2026-12-27T07:55:00Z', '2026-12-27T08:03:00Z'),
        'Dec 26, 2026, 11:55 PM PST – Dec 27, 2026, 12:03 AM PST',
      );

      // Same instants in UTC fall on the same calendar day (Dec 27)
      process.env.TZ = 'UTC';
      assert.equal(
        formatEventTimeRange('2026-12-27T07:55:00Z', '2026-12-27T08:03:00Z'),
        'Dec 27, 2026, 7:55 AM – 8:03 AM UTC',
      );
    });
  });
});

describe('dates quarter and year helpers', () => {
  it('computes currentYearQuarter and currentYear from YYYY-MM inputs', () => {
    assert.equal(currentYearQuarter('2026-01'), '2026-Q1');
    assert.equal(currentYearQuarter('2026-03'), '2026-Q1');
    assert.equal(currentYearQuarter('2026-04'), '2026-Q2');
    assert.equal(currentYearQuarter('2026-07'), '2026-Q3');
    assert.equal(currentYearQuarter('2026-12'), '2026-Q4');
    assert.equal(currentYear('2026-12'), '2026');
    assert.equal(currentYear('2025-01-15'), '2025');
  });

  it('shifts quarters across year boundaries and clamps to 0001-Q1..9999-Q4', () => {
    assert.equal(shiftYearQuarter('2026-Q1', -1), '2025-Q4');
    assert.equal(shiftYearQuarter('2026-Q4', 1), '2027-Q1');
    assert.equal(shiftYearQuarter('2026-Q2', 3), '2027-Q1');
    assert.equal(shiftYearQuarter('0001-Q1', -1), '0001-Q1');
    assert.equal(shiftYearQuarter('9999-Q4', 1), '9999-Q4');
  });

  it('shifts years with 0001..9999 clamping and formats quarter labels/ranges', () => {
    assert.equal(shiftYear('2026', -1), '2025');
    assert.equal(shiftYear('2026', 1), '2027');
    assert.equal(shiftYear('0001', -1), '0001');
    assert.equal(shiftYear('9999', 1), '9999');
    assert.equal(formatYearQuarter('2026-Q4'), 'Q4 2026');
    assert.equal(formatYearQuarter('2025-q2'), 'Q2 2025');
    assert.equal(formatQuarterMonthsRange('2026-Q1'), 'Jan – Mar');
    assert.equal(formatQuarterMonthsRange('2026-Q2'), 'Apr – Jun');
    assert.equal(formatQuarterMonthsRange('2026-Q3'), 'Jul – Sep');
    assert.equal(formatQuarterMonthsRange('2026-Q4'), 'Oct – Dec');
  });
});
