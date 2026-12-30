import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import {
  buildCategoryIconsMap,
  computeDraftCategoryBreakdown,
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
    assert.equal(
      validateCategoryIcon('🐾\x00'),
      'Category icon must not contain control characters.',
    );
    assert.equal(
      validateCategoryIcon('\t🥕'),
      'Category icon must not contain control characters.',
    );
    assert.equal(
      validateCategoryIcon('🥕\n'),
      'Category icon must not contain control characters.',
    );
    assert.equal(
      validateCategoryIcon('\u0600'),
      'Category icon must not contain unsupported format characters.',
    );
    assert.equal(
      validateCategoryIcon('\u06DD'),
      'Category icon must not contain unsupported format characters.',
    );
    assert.equal(
      validateCategoryIcon('\u200D\uFE0F'),
      'Category icon must contain a visible emoji character.',
    );
    assert.equal(
      validateCategoryIcon('🥕\u2028'),
      'Category icon must not contain line or paragraph separators.',
    );
    assert.equal(
      validateCategoryIcon('a'.repeat(33)),
      'Category icon must be at most 32 characters.',
    );
  });

  it('builds a complete category_icons map covering every category', () => {
    assert.deepEqual(
      buildCategoryIconsMap(['Groceries', 'Pets', 'Other'], { Groceries: '🥕', Pets: '🐶' }),
      { Groceries: '🥕', Pets: '🐶', Other: '🧾' },
    );
  });

  it('computes exact proportional mixed-category breakdown and hides single-category receipts', () => {
    assert.deepEqual(
      computeDraftCategoryBreakdown(
        [
          { amountMinor: 1000, category: '' },
          { amountMinor: 2000, category: 'groceries' },
        ],
        300,
        0,
        'Groceries',
      ),
      [],
    );

    const mixed = computeDraftCategoryBreakdown(
      [
        { amountMinor: 1000, category: '' },
        { amountMinor: 1000, category: 'Gaming' },
        { amountMinor: 1000, category: 'Household' },
      ],
      100,
      1,
      'Groceries',
    );
    assert.equal(mixed.length, 3);
    assert.equal(
      mixed.reduce((acc, s) => acc + s.amount_minor, 0),
      3101,
    );
    assert.deepEqual(mixed[0], { category: 'Gaming', amount_minor: 1034 });
    assert.deepEqual(mixed[1], { category: 'Groceries', amount_minor: 1034 });
    assert.deepEqual(mixed[2], { category: 'Household', amount_minor: 1033 });

    // Uncategorized proportional item joins tax+tip; explicit categorized proportional item keeps its own slice.
    const withProp = computeDraftCategoryBreakdown(
      [
        { amountMinor: 1000, category: '' },
        { amountMinor: 1000, category: 'Gaming' },
        { amountMinor: 1000, category: 'Household' },
        { amountMinor: 50, allocationMode: 'proportional' },
        { amountMinor: 200, category: 'Shipping', allocationMode: 'proportional' },
      ],
      50,
      1,
      'Groceries',
    );
    assert.deepEqual(withProp, [
      { category: 'Gaming', amount_minor: 1034 },
      { category: 'Groceries', amount_minor: 1034 },
      { category: 'Household', amount_minor: 1033 },
      { category: 'Shipping', amount_minor: 200 },
    ]);

    // Single assigned category + explicitly categorized proportional item keeps both slices distinct.
    assert.deepEqual(
      computeDraftCategoryBreakdown(
        [
          { amountMinor: 10000, category: '' },
          { amountMinor: 1000, category: 'Shipping', allocationMode: 'proportional' },
        ],
        800,
        0,
        'Shopping',
      ),
      [
        { category: 'Shopping', amount_minor: 10800 },
        { category: 'Shipping', amount_minor: 1000 },
      ],
    );

    // Explicit proportional category matching parent stays in parent slice.
    assert.deepEqual(
      computeDraftCategoryBreakdown(
        [
          { amountMinor: 1000, category: '' },
          { amountMinor: 1000, category: 'Gaming' },
          { amountMinor: 200, category: 'Groceries', allocationMode: 'proportional' },
        ],
        100,
        0,
        'Groceries',
      ),
      [
        { category: 'Groceries', amount_minor: 1250 },
        { category: 'Gaming', amount_minor: 1050 },
      ],
    );

    // Proportional-only draft items return empty array.
    assert.deepEqual(
      computeDraftCategoryBreakdown(
        [{ amountMinor: 500, category: 'Shipping', allocationMode: 'proportional' }],
        0,
        0,
        'Shopping',
      ),
      [],
    );

    // Zero-subtotal items with positive tax/tip still allocate deterministically without NaN.
    const zeroSub = computeDraftCategoryBreakdown(
      [
        { amountMinor: 0, category: '' },
        { amountMinor: 0, category: 'Gaming' },
      ],
      101,
      0,
      'Groceries',
    );
    assert.equal(zeroSub.length, 2);
    assert.equal(
      zeroSub.reduce((acc, s) => acc + s.amount_minor, 0),
      101,
    );

    // Case-insensitive duplicate categories collapse cleanly into one slice.
    const dupMerged = computeDraftCategoryBreakdown(
      [
        { amountMinor: 1000, category: 'gaming' },
        { amountMinor: 500, category: 'Gaming' },
        { amountMinor: 500, category: 'Groceries' },
      ],
      0,
      0,
      'Groceries',
    );
    assert.equal(dupMerged.length, 2);
    assert.deepEqual(dupMerged, [
      { category: 'gaming', amount_minor: 1500 },
      { category: 'Groceries', amount_minor: 500 },
    ]);

    assert.deepEqual(computeDraftCategoryBreakdown([], 100, 0, 'Groceries'), []);

    // Negative proportional discount spreads proportionally across assigned categories.
    const discounted = computeDraftCategoryBreakdown(
      [
        { amountMinor: 6000, category: 'Groceries' },
        { amountMinor: 4000, category: 'Household' },
        { amountMinor: -1000, category: '', allocationMode: 'proportional' },
      ],
      500,
      0,
      'Other',
    );
    assert.deepEqual(discounted, [
      { category: 'Groceries', amount_minor: 5700 },
      { category: 'Household', amount_minor: 3800 },
    ]);

    // Negative proportional item with explicit category returns [].
    assert.deepEqual(
      computeDraftCategoryBreakdown(
        [
          { amountMinor: 6000, category: 'Groceries' },
          { amountMinor: 4000, category: 'Household' },
          { amountMinor: -1000, category: 'Groceries', allocationMode: 'proportional' },
        ],
        0,
        0,
        'Other',
      ),
      [],
    );
  });
});
