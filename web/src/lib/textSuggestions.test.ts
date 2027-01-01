import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  deriveOfflineTextSuggestions,
  EMPTY_SUGGESTIONS,
  lookupPayeeDescriptions,
  normalizeSuggestionQuery,
  rankTextSuggestions,
  resolveTextSuggestions,
} from './textSuggestions.ts';

describe('normalizeSuggestionQuery', () => {
  it('strips diacritics, apostrophes, punctuation, and extra whitespace', () => {
    assert.equal(normalizeSuggestionQuery("Trader Joe's"), 'trader joes');
    assert.equal(normalizeSuggestionQuery('Trader Joe’s'), 'trader joes');
    assert.equal(normalizeSuggestionQuery('  Café   de  la  Paix! '), 'cafe de la paix');
    assert.equal(normalizeSuggestionQuery('PG&E'), 'pg e');
    assert.equal(normalizeSuggestionQuery('   '), '');
  });
});

describe('rankTextSuggestions', () => {
  it('returns prioritized payee items before global items on empty query and deduplicates case-insensitively', () => {
    const out = rankTextSuggestions('', ['Bulk run', 'Weekly groceries', 'Coffee'], {
      prioritized: ['weekly groceries', 'Snacks'],
    });
    assert.deepEqual(out, [
      { value: 'weekly groceries', source: 'payee' },
      { value: 'Snacks', source: 'payee' },
      { value: 'Bulk run', source: 'global' },
      { value: 'Coffee', source: 'global' },
    ]);
  });

  it('orders matches by prefix > word-boundary prefix > substring while preserving order within each tier', () => {
    const candidates = [
      'My Café visit', // word-boundary match for "cafe"
      'Decafespresso', // substring match for "cafe"
      'Café Nero', // prefix match for "cafe"
      'Blue Cafe', // word-boundary match for "cafe"
      'Cafe Latte', // prefix match for "cafe"
      'Unrelated',
    ];
    const out = rankTextSuggestions('cafe', candidates);
    assert.deepEqual(
      out.map((r) => r.value),
      ['Café Nero', 'Cafe Latte', 'My Café visit', 'Blue Cafe', 'Decafespresso'],
    );
  });

  it('matches apostrophe-less query against smart and ASCII apostrophes', () => {
    const out = rankTextSuggestions('trader joes', ['Costco', "Trader Joe's", 'Target']);
    assert.deepEqual(out, [{ value: "Trader Joe's", source: 'global' }]);
  });

  it('keeps a normalized-but-not-literal sole match so users can accept canonical formatting', () => {
    assert.deepEqual(rankTextSuggestions('trader joes', ["Trader Joe's"]), [
      { value: "Trader Joe's", source: 'global' },
    ]);
  });

  it('prioritizes payee-paired matches within the same tier', () => {
    const out = rankTextSuggestions('gro', ['Grocery delivery', 'Groceries'], {
      prioritized: ['Groceries'],
    });
    assert.deepEqual(out, [
      { value: 'Groceries', source: 'payee' },
      { value: 'Grocery delivery', source: 'global' },
    ]);
  });

  it('omits exact case-insensitive match when it is the sole result', () => {
    assert.deepEqual(rankTextSuggestions("trader joe's", ["Trader Joe's", 'Costco']), []);
    // When multiple results match, keep the exact match alongside other completions.
    const multi = rankTextSuggestions('coffee', ['Coffee', 'Coffee beans']);
    assert.equal(multi.length, 2);
  });

  it('respects maxResults and non-positive limits', () => {
    const out = rankTextSuggestions('', ['A', 'B', 'C', 'D'], { maxResults: 2 });
    assert.deepEqual(
      out.map((r) => r.value),
      ['A', 'B'],
    );
    assert.deepEqual(rankTextSuggestions('', ['A', 'B'], { maxResults: 0 }), []);
  });
});

describe('deriveOfflineTextSuggestions', () => {
  it('ranks payees, descriptions, and per-payee descriptions with latest casing', () => {
    const data = deriveOfflineTextSuggestions([
      { payee: '  trader  joes ', description: 'snacks', expense_date: '2026-12-01' },
      { payee: 'Trader Joes', description: 'Weekly groceries', expense_date: '2026-12-10' },
      { payee: 'Costco', description: 'Bulk run', expense_date: '2026-12-09' },
      { payee: 'Blue Bottle', description: '   ', expense_date: '2026-12-05' },
      { payee: '', description: 'Tip', expense_date: '2026-12-11' },
    ]);

    assert.deepEqual(data.payees, ['Trader Joes', 'Costco', 'Blue Bottle']);
    assert.deepEqual(data.descriptions, ['Tip', 'Weekly groceries', 'Bulk run', 'snacks']);
    assert.deepEqual(Object.entries(data.payeeDescriptions), [
      ['Trader Joes', ['Weekly groceries', 'snacks']],
      ['Costco', ['Bulk run']],
    ]);
  });

  it('safely handles __proto__ and constructor payee keys without mutating prototypes', () => {
    const data = deriveOfflineTextSuggestions([
      { payee: '__proto__', description: 'Weird merchant', expense_date: '2026-12-01' },
      { payee: 'constructor', description: 'Builder supply', expense_date: '2026-12-02' },
    ]);

    assert.equal(Object.getPrototypeOf(data.payeeDescriptions), null);
    assert.equal(({} as Record<string, unknown>)['Weird merchant'], undefined);
    assert.deepEqual(lookupPayeeDescriptions(data, '__proto__'), ['Weird merchant']);
    assert.deepEqual(lookupPayeeDescriptions(data, 'constructor'), ['Builder supply']);
  });

  it('handles empty input', () => {
    const data = deriveOfflineTextSuggestions([]);
    assert.deepEqual(data.payees, []);
    assert.deepEqual(data.descriptions, []);
    assert.deepEqual(Object.keys(data.payeeDescriptions), []);
    assert.equal(Object.getPrototypeOf(data.payeeDescriptions), null);
  });
});

describe('resolveTextSuggestions', () => {
  it('excludes settled items with removed_above_line when falling back offline', () => {
    const data = resolveTextSuggestions('g1', null, {
      open_expenses: [{ payee: 'Costco', description: 'Paper goods', expense_date: '2026-12-10' }],
      settled_items: [
        {
          payee: 'Old Active',
          description: 'Still valid',
          expense_date: '2026-12-05',
          removed_above_line: false,
        },
        {
          payee: 'Deleted Snapshot',
          description: 'Removed item',
          expense_date: '2026-12-11',
          removed_above_line: true,
        },
      ],
    });
    assert.deepEqual(data.payees, ['Costco', 'Old Active']);
    assert.deepEqual(data.descriptions, ['Paper goods', 'Still valid']);
  });
});

describe('lookupPayeeDescriptions', () => {
  it('performs case- and whitespace-insensitive lookup and returns shared EMPTY_SUGGESTIONS on miss', () => {
    const data = {
      payees: ["Trader Joe's"],
      descriptions: ['Weekly groceries'],
      payeeDescriptions: {
        "Trader Joe's": ['Weekly groceries', 'Snacks'],
      },
    };
    assert.deepEqual(lookupPayeeDescriptions(data, "  trader   joe's "), [
      'Weekly groceries',
      'Snacks',
    ]);
    assert.equal(lookupPayeeDescriptions(data, 'Unknown'), EMPTY_SUGGESTIONS);
    assert.equal(lookupPayeeDescriptions(undefined, "Trader Joe's"), EMPTY_SUGGESTIONS);
  });
});
