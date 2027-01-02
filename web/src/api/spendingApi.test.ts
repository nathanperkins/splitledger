import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import { appendCategoryQueryParams, appendTagQueryParams } from './spendingApi.ts';

describe('appendCategoryQueryParams', () => {
  it('appends deduplicated categories and preserves literal commas', () => {
    const qs = new URLSearchParams();
    appendCategoryQueryParams(qs, [
      '  Groceries  ',
      'Health, Wellness',
      'groceries',
      '',
      '  Dining   Out ',
    ]);
    assert.deepEqual(qs.getAll('category'), ['Groceries', 'Health, Wellness', 'Dining Out']);
  });

  it('prefers non-empty categories over legacy single category', () => {
    const qs = new URLSearchParams();
    appendCategoryQueryParams(qs, ['Groceries', 'Dining'], 'Travel');
    assert.deepEqual(qs.getAll('category'), ['Groceries', 'Dining']);
  });

  it('falls back to legacy category when categories list is empty or whitespace-only', () => {
    const qsEmpty = new URLSearchParams();
    appendCategoryQueryParams(qsEmpty, [], 'Travel');
    assert.deepEqual(qsEmpty.getAll('category'), ['Travel']);

    const qsBlank = new URLSearchParams();
    appendCategoryQueryParams(qsBlank, ['   ', '\t'], '  Home   Goods  ');
    assert.deepEqual(qsBlank.getAll('category'), ['Home Goods']);
  });

  it('omits category param when both inputs are empty', () => {
    const qs = new URLSearchParams();
    appendCategoryQueryParams(qs, ['  '], '');
    assert.equal(qs.toString(), '');
  });
});

describe('appendTagQueryParams', () => {
  it('normalizes and deduplicates repeated tags preserving order', () => {
    const qs = new URLSearchParams();
    appendTagQueryParams(qs, ['#Weekly', 'Date Night', 'weekly', '  #date-night  ', '']);
    assert.deepEqual(qs.getAll('tag'), ['weekly', 'date-night']);
  });

  it('prefers non-empty tags over legacy tag and falls back when blank', () => {
    const qsPreferred = new URLSearchParams();
    appendTagQueryParams(qsPreferred, ['food', 'trip'], 'ignored');
    assert.deepEqual(qsPreferred.getAll('tag'), ['food', 'trip']);

    const qsFallback = new URLSearchParams();
    appendTagQueryParams(qsFallback, ['  ', '#'], ' #Home Run ');
    assert.deepEqual(qsFallback.getAll('tag'), ['home-run']);
  });

  it('omits tag param when empty', () => {
    const qs = new URLSearchParams();
    appendTagQueryParams(qs, ['   '], '');
    assert.equal(qs.toString(), '');
  });
});
