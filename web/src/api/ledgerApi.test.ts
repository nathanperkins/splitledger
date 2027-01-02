import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import { ledgerApi } from './ledgerApi.ts';

describe('ledgerApi.getLedger multi-select query params', () => {
  it('serializes repeated category/tag params, untagged=true, and legacy fallbacks', async () => {
    const requestedUrls: string[] = [];
    const origFetch = globalThis.fetch;
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      requestedUrls.push(String(input));
      return new Response(
        JSON.stringify({
          group_id: 'g1',
          currency: 'USD',
          view: 'grouped',
          your_balance_minor: 0,
          open_cycle_net_minor: 0,
          simplify_debts: true,
          balances: [],
          simplified_transfers: [],
          due_recurring: [],
          open_expenses: [],
          open_refunds: [],
          open_adjustments: [],
          open_settlements: [],
          checkpoints: [],
          settled_count: 0,
          settled_has_more: false,
          settled_cycles: [],
          settled_items: [],
          settled_refunds: [],
          settled_settlements: [],
          settled_adjustments: [],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }) as typeof fetch;

    try {
      await ledgerApi.getLedger('g1', {
        categories: ['Groceries', 'Dining', 'groceries'],
        tags: ['#Food', 'travel', 'food'],
        untagged: true,
      });
      await ledgerApi.getLedger('g1', {
        category: 'Pets',
        tag: 'vet',
      });
      await ledgerApi.getLedger('g1', {
        categories: ['Dining'],
        category: 'Ignored',
        tags: ['travel'],
        tag: 'ignored',
        untagged: false,
      });
      await ledgerApi.getLedger('g1', {
        categories: [],
        category: 'all',
        tags: [],
        tag: 'all',
        untagged: false,
      });
    } finally {
      globalThis.fetch = origFetch;
    }

    const u1 = new URL(requestedUrls[0] ?? '', 'http://localhost');
    assert.deepEqual(u1.searchParams.getAll('category'), ['Groceries', 'Dining']);
    assert.deepEqual(u1.searchParams.getAll('tag'), ['food', 'travel']);
    assert.equal(u1.searchParams.get('untagged'), 'true');

    const u2 = new URL(requestedUrls[1] ?? '', 'http://localhost');
    assert.deepEqual(u2.searchParams.getAll('category'), ['Pets']);
    assert.deepEqual(u2.searchParams.getAll('tag'), ['vet']);
    assert.equal(u2.searchParams.get('untagged'), null);

    const u3 = new URL(requestedUrls[2] ?? '', 'http://localhost');
    assert.deepEqual(u3.searchParams.getAll('category'), ['Dining']);
    assert.deepEqual(u3.searchParams.getAll('tag'), ['travel']);
    assert.equal(u3.searchParams.get('untagged'), null);

    const u4 = new URL(requestedUrls[3] ?? '', 'http://localhost');
    assert.deepEqual(u4.searchParams.getAll('category'), []);
    assert.deepEqual(u4.searchParams.getAll('tag'), []);
    assert.equal(u4.searchParams.get('untagged'), null);
  });

  it('serializes exclude_category, exclude_tag, and exclude_untagged params', async () => {
    const requestedUrls: string[] = [];
    const origFetch = globalThis.fetch;
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      requestedUrls.push(String(input));
      return new Response(
        JSON.stringify({
          group_id: 'g1',
          currency: 'USD',
          view: 'grouped',
          your_balance_minor: 0,
          open_cycle_net_minor: 0,
          simplify_debts: true,
          balances: [],
          simplified_transfers: [],
          due_recurring: [],
          open_expenses: [],
          open_refunds: [],
          open_adjustments: [],
          open_settlements: [],
          checkpoints: [],
          settled_count: 0,
          settled_has_more: false,
          settled_cycles: [],
          settled_items: [],
          settled_refunds: [],
          settled_settlements: [],
          settled_adjustments: [],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }) as typeof fetch;

    try {
      await ledgerApi.getLedger('g1', {
        tags: ['racing'],
        excludeCategories: ['Groceries', 'groceries', 'Dining'],
        excludeTags: ['#Sim Racing', 'sim-racing', 'gaming'],
        excludeUntagged: true,
      });
    } finally {
      globalThis.fetch = origFetch;
    }

    const u = new URL(requestedUrls[0] ?? '', 'http://localhost');
    assert.deepEqual(u.searchParams.getAll('tag'), ['racing']);
    assert.deepEqual(u.searchParams.getAll('exclude_category'), ['Groceries', 'Dining']);
    assert.deepEqual(u.searchParams.getAll('exclude_tag'), ['sim-racing', 'gaming']);
    assert.equal(u.searchParams.get('exclude_untagged'), 'true');
  });
});
