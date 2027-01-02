import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import {
  doesSpendingSummaryMatchFilters,
  formatSpendingCategoryFilterLabel,
  formatSpendingTagFilterLabel,
  removeSpendingCategory,
  removeSpendingTag,
  resolveDisplayExcludedCategories,
  resolveDisplayExcludedTags,
} from './spending.ts';

describe('spending exclude filter helpers', () => {
  it('removes categories and tags case-insensitively', () => {
    assert.deepEqual(removeSpendingCategory(['Groceries', 'Dining'], 'groceries'), ['Dining']);
    assert.deepEqual(removeSpendingTag(['racing', 'sim-racing'], '#Sim Racing'), ['racing']);
  });

  it('formats include-only, exclude-only, and combined filter labels', () => {
    assert.equal(formatSpendingCategoryFilterLabel([], ['Groceries']), 'Excl. Groceries');
    assert.equal(
      formatSpendingCategoryFilterLabel([], ['Groceries', 'Dining']),
      'Excl. 2 categories',
    );
    assert.equal(formatSpendingCategoryFilterLabel(['Travel'], ['Groceries']), '1 incl., 1 excl.');
    assert.equal(formatSpendingTagFilterLabel([], false, ['sim-racing'], false), 'Excl. #sim-racing');
    assert.equal(formatSpendingTagFilterLabel([], false, [], true), 'Excl. No tag');
    assert.equal(formatSpendingTagFilterLabel([], false, ['sim-racing'], true), 'Excl. 2 tags');
    assert.equal(
      formatSpendingTagFilterLabel(['racing'], false, ['sim-racing'], false),
      '1 incl., 1 excl.',
    );
  });

  it('resolves displayed excluded categories/tags from matching summary', () => {
    assert.deepEqual(
      resolveDisplayExcludedCategories(
        ['groceries'],
        { excluded_categories: ['Groceries'] },
        true,
      ),
      ['Groceries'],
    );
    assert.deepEqual(
      resolveDisplayExcludedTags(['#Sim Racing'], { excluded_tags: ['sim-racing'] }, true),
      ['sim-racing'],
    );
  });

  it('matches summary only when excluded_categories, excluded_tags, and excluded_untagged align', () => {
    const summary = {
      month: '2026-12',
      period: 'month',
      scope: 'group',
      active_category: '',
      active_categories: [],
      excluded_categories: ['Groceries'],
      active_tag: 'racing',
      active_tags: ['racing'],
      excluded_tags: ['sim-racing'],
      active_untagged: false,
      excluded_untagged: true,
      involved_only: false,
      shared_only: false,
    };
    assert.equal(
      doesSpendingSummaryMatchFilters(
        summary,
        '2026-12',
        [],
        ['racing'],
        false,
        false,
        'month',
        'group',
        false,
        ['groceries'],
        ['#Sim Racing'],
        true,
      ),
      true,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(
        summary,
        '2026-12',
        [],
        ['racing'],
        false,
        false,
        'month',
        'group',
        false,
        [],
        ['sim-racing'],
        true,
      ),
      false,
    );
    assert.equal(
      doesSpendingSummaryMatchFilters(
        summary,
        '2026-12',
        [],
        ['racing'],
        false,
        false,
        'month',
        'group',
        false,
        ['groceries'],
        ['sim-racing'],
        false,
      ),
      false,
    );
  });
});
