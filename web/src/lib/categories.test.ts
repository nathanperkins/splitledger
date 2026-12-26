import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import {
  buildCategoryIconsMap,
  defaultCategoryIcon,
  matchStarterCategoryIcon,
  resolveCategoryIcon,
  resolveItemIcon,
  validateCategoryIcon,
} from './categories.ts';

describe('category icon helpers', () => {
  it('resolves starter defaults case-insensitively and falls back to receipt emoji', () => {
    assert.equal(defaultCategoryIcon('Groceries'), '🛒');
    assert.equal(defaultCategoryIcon('dining'), '🍽️');
    assert.equal(defaultCategoryIcon('Other'), '🧾');
    assert.equal(defaultCategoryIcon('Pets'), '🧾');
    assert.equal(defaultCategoryIcon(''), '🧾');
  });

  it('prefers group category_icons over starter defaults', () => {
    const icons = { Groceries: '🥕', Pets: '🐾', Other: '📦' };
    assert.equal(resolveCategoryIcon('groceries', icons), '🥕');
    assert.equal(resolveCategoryIcon('Pets', icons), '🐾');
    assert.equal(resolveCategoryIcon('Other', icons), '📦');
    assert.equal(resolveCategoryIcon('Dining', icons), '🍽️');
  });

  it('resolves item override before category icon fallback', () => {
    const icons = { Dining: '🌮' };
    assert.equal(resolveItemIcon('🍕', 'Dining', icons), '🍕');
    assert.equal(resolveItemIcon('', 'Dining', icons), '🌮');
    assert.equal(resolveItemIcon('   ', 'Dining', icons), '🌮');
    assert.equal(resolveItemIcon(undefined, 'Dining', icons), '🌮');
    assert.equal(resolveItemIcon('', 'CustomCat', {}), '🧾');
  });

  it('matches only known starter categories for auto-prepopulation', () => {
    assert.equal(matchStarterCategoryIcon('travel'), '✈️');
    assert.equal(matchStarterCategoryIcon('Other'), '🧾');
    assert.equal(matchStarterCategoryIcon('Pets'), '');
  });

  it('validates required emoji icons and supports compound ZWJ emojis', () => {
    assert.equal(validateCategoryIcon(''), 'Choose an emoji icon for this category.');
    assert.equal(validateCategoryIcon('   '), 'Choose an emoji icon for this category.');
    assert.equal(validateCategoryIcon('👨‍👩‍👧‍👦'), null);
    assert.equal(validateCategoryIcon('🏳️‍🌈'), null);
    assert.equal(validateCategoryIcon('🍽️'), null);
    assert.equal(validateCategoryIcon('🐾\x00'), 'Category icon must not contain control characters.');
    assert.equal(validateCategoryIcon('\t🥕'), 'Category icon must not contain control characters.');
    assert.equal(validateCategoryIcon('🥕\n'), 'Category icon must not contain control characters.');
    assert.equal(validateCategoryIcon('\u0600'), 'Category icon must not contain unsupported format characters.');
    assert.equal(validateCategoryIcon('\u06DD'), 'Category icon must not contain unsupported format characters.');
    assert.equal(validateCategoryIcon('\u200D\uFE0F'), 'Category icon must contain a visible emoji character.');
    assert.equal(validateCategoryIcon('🥕\u2028'), 'Category icon must not contain line or paragraph separators.');
    assert.equal(validateCategoryIcon('a'.repeat(33)), 'Category icon must be at most 32 characters.');
  });

  it('builds a complete category_icons map covering every category', () => {
    assert.deepEqual(
      buildCategoryIconsMap(['Groceries', 'Pets', 'Other'], { Groceries: '🥕', Pets: '🐶' }),
      { Groceries: '🥕', Pets: '🐶', Other: '🧾' },
    );
  });
});
