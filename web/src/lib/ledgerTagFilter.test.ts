import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  TAG_SEARCH_THRESHOLD,
  computeEffectiveShowSettled,
  filterLedgerTags,
  getEffectiveLedgerTags,
  hasLedgerAutoRevealFilter,
  nextShowSettledToggleState,
  resolveLedgerTagCatalog,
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

describe('ledger settled auto-reveal helpers', () => {
  const emptyFilters = {
    activeTags: [] as string[],
    activeUntagged: false,
    activeCategories: [] as string[],
    searchQuery: '',
    dateFrom: '',
    dateTo: '',
  };

  it('detects positive include, search, and date filters only', () => {
    assert.equal(hasLedgerAutoRevealFilter(emptyFilters), false);
    assert.equal(hasLedgerAutoRevealFilter({ ...emptyFilters, searchQuery: '   ' }), false);
    assert.equal(hasLedgerAutoRevealFilter({ ...emptyFilters, activeTags: ['japan-2026'] }), true);
    assert.equal(hasLedgerAutoRevealFilter({ ...emptyFilters, activeUntagged: true }), true);
    assert.equal(
      hasLedgerAutoRevealFilter({ ...emptyFilters, activeCategories: ['Travel'] }),
      true,
    );
    assert.equal(hasLedgerAutoRevealFilter({ ...emptyFilters, searchQuery: 'kyoto' }), true);
    assert.equal(hasLedgerAutoRevealFilter({ ...emptyFilters, dateFrom: '2026-04-01' }), true);
    assert.equal(hasLedgerAutoRevealFilter({ ...emptyFilters, dateTo: '2026-05-01' }), true);
  });

  it('computes effective showSettled across manual, filtered, dismissed, and offline states', () => {
    assert.equal(
      computeEffectiveShowSettled({
        manualShowSettled: false,
        hasRevealFilter: false,
        dismissedWhileFiltered: false,
        offline: false,
      }),
      false,
    );
    assert.equal(
      computeEffectiveShowSettled({
        manualShowSettled: false,
        hasRevealFilter: true,
        dismissedWhileFiltered: false,
        offline: false,
      }),
      true,
    );
    assert.equal(
      computeEffectiveShowSettled({
        manualShowSettled: false,
        hasRevealFilter: true,
        dismissedWhileFiltered: true,
        offline: false,
      }),
      false,
    );
    assert.equal(
      computeEffectiveShowSettled({
        manualShowSettled: true,
        hasRevealFilter: false,
        dismissedWhileFiltered: false,
        offline: false,
      }),
      true,
    );
    assert.equal(
      computeEffectiveShowSettled({
        manualShowSettled: false,
        hasRevealFilter: true,
        dismissedWhileFiltered: false,
        offline: true,
      }),
      false,
    );
    assert.equal(
      computeEffectiveShowSettled({
        manualShowSettled: true,
        hasRevealFilter: true,
        dismissedWhileFiltered: false,
        offline: true,
      }),
      true,
    );
  });

  it('computes next manual and dismissed flags on toggle', () => {
    assert.deepEqual(
      nextShowSettledToggleState({
        manualShowSettled: false,
        effectiveShowSettled: false,
        hasRevealFilter: false,
      }),
      { manualShowSettled: true, dismissedWhileFiltered: false },
    );
    assert.deepEqual(
      nextShowSettledToggleState({
        manualShowSettled: true,
        effectiveShowSettled: true,
        hasRevealFilter: false,
      }),
      { manualShowSettled: false, dismissedWhileFiltered: false },
    );
    assert.deepEqual(
      nextShowSettledToggleState({
        manualShowSettled: false,
        effectiveShowSettled: true,
        hasRevealFilter: true,
      }),
      { manualShowSettled: false, dismissedWhileFiltered: true },
    );
    assert.deepEqual(
      nextShowSettledToggleState({
        manualShowSettled: false,
        effectiveShowSettled: false,
        hasRevealFilter: true,
      }),
      { manualShowSettled: false, dismissedWhileFiltered: false },
    );
    assert.deepEqual(
      nextShowSettledToggleState({
        manualShowSettled: true,
        effectiveShowSettled: true,
        hasRevealFilter: true,
      }),
      { manualShowSettled: false, dismissedWhileFiltered: true },
    );
  });

  it('resolves tag catalog from server fields with legacy snapshot fallback', () => {
    assert.deepEqual(resolveLedgerTagCatalog(null), { tags: [], hasUntagged: false });
    assert.deepEqual(
      resolveLedgerTagCatalog({
        available_tags: ['groceries', 'japan-2026'],
        has_untagged: true,
        due_recurring: [],
        open_expenses: [{ tags: ['ignored-when-server-present'] }],
        settled_items: [],
      }),
      { tags: ['groceries', 'japan-2026'], hasUntagged: true },
    );
    assert.deepEqual(
      resolveLedgerTagCatalog({
        due_recurring: [{ tags: ['bill'] }],
        open_expenses: [{ tags: ['groceries'] }],
        settled_items: [{ tags: [] }],
      }),
      { tags: ['bill', 'groceries'], hasUntagged: true },
    );
  });
});
