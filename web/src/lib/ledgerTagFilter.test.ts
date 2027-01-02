import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  TAG_SEARCH_THRESHOLD,
  filterLedgerTags,
  getEffectiveLedgerTags,
  shouldShowLedgerTagSearch,
} from './ledgerTagFilter.ts';

describe('getEffectiveLedgerTags', () => {
  it('deduplicates, trims, excludes blank/all, and sorts alphabetically', () => {
    const result = getEffectiveLedgerTags(
      ['travel', ' groceries ', '', '   ', 'all', 'coffee', 'travel'],
      'all',
    );
    assert.deepEqual(result, ['coffee', 'groceries', 'travel']);
  });

  it('includes activeTag when absent from availableTags and deduplicates padded values', () => {
    assert.deepEqual(getEffectiveLedgerTags(['groceries', 'coffee'], 'archived-trip'), [
      'archived-trip',
      'coffee',
      'groceries',
    ]);
    assert.deepEqual(getEffectiveLedgerTags(['groceries', 'coffee'], ' groceries '), [
      'coffee',
      'groceries',
    ]);
  });

  it('returns empty array when no tags and activeTag is all or blank', () => {
    assert.deepEqual(getEffectiveLedgerTags([], 'all'), []);
    assert.deepEqual(getEffectiveLedgerTags([], ' all '), []);
    assert.deepEqual(getEffectiveLedgerTags([], '   '), []);
  });

  it('accepts an array of activeTags and merges/deduplicates them with availableTags', () => {
    assert.deepEqual(
      getEffectiveLedgerTags(['groceries', 'coffee'], ['archived-trip', ' coffee ', 'all', '']),
      ['archived-trip', 'coffee', 'groceries'],
    );
    assert.deepEqual(getEffectiveLedgerTags([], []), []);
  });
});

describe('filterLedgerTags', () => {
  const tags = ['coffee', 'groceries', 'household', 'travel', 'utilities'];

  it('returns all tags when query is empty, whitespace, or only #', () => {
    assert.deepEqual(filterLedgerTags(tags, ''), tags);
    assert.deepEqual(filterLedgerTags(tags, '   '), tags);
    assert.deepEqual(filterLedgerTags(tags, '###'), tags);
    assert.deepEqual(filterLedgerTags(tags, '#  '), tags);
  });

  it('matches case-insensitively with optional leading # and spaces', () => {
    assert.deepEqual(filterLedgerTags(tags, 'groc'), ['groceries']);
    assert.deepEqual(filterLedgerTags(tags, '#GROC'), ['groceries']);
    assert.deepEqual(filterLedgerTags(tags, '# groc'), ['groceries']);
    assert.deepEqual(filterLedgerTags(tags, '  ##EL  '), ['travel']);
  });

  it('returns empty array when nothing matches', () => {
    assert.deepEqual(filterLedgerTags(tags, 'nonexistent'), []);
  });
});

describe('shouldShowLedgerTagSearch', () => {
  it('enables search only at or above TAG_SEARCH_THRESHOLD', () => {
    assert.equal(TAG_SEARCH_THRESHOLD, 10);
    assert.equal(shouldShowLedgerTagSearch(0), false);
    assert.equal(shouldShowLedgerTagSearch(9), false);
    assert.equal(shouldShowLedgerTagSearch(10), true);
    assert.equal(shouldShowLedgerTagSearch(25), true);
  });
});
