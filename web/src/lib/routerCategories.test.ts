import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import { buildRoutePath, parseLocation } from './router.ts';

describe('router spending multi-category query params', () => {
  it('deduplicates repeated category params case-insensitively and preserves literal commas', () => {
    const multi = parseLocation({
      pathname: '/groups/grp-1/spending',
      search:
        '?category=Groceries&category=%20dining%20&category=GROCERIES&category=Health%2C+Wellness',
    });
    assert.deepEqual(multi, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      categories: ['Groceries', 'dining', 'Health, Wellness'],
    });
    assert.equal(
      buildRoutePath(multi),
      '/groups/grp-1/spending?category=Groceries&category=dining&category=Health%2C+Wellness',
    );
  });

  it('omits categories on parse and omits category= on build when empty or whitespace-only', () => {
    const emptyCats = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?month=2026-12&category=%20%20&category=',
    });
    assert.deepEqual(emptyCats, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      period: 'month',
      month: '2026-12',
    });
    assert.equal('categories' in emptyCats, false);
    assert.equal(
      buildRoutePath({
        kind: 'tab',
        groupId: 'grp-1',
        tab: 'spending',
        period: 'month',
        month: '2026-12',
        categories: [],
      }),
      '/groups/grp-1/spending?period=month&month=2026-12',
    );
  });
});
