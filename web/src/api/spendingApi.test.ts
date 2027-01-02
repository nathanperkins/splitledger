import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import { appendCategoryQueryParams, appendTagQueryParams, spendingApi } from './spendingApi.ts';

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

describe('spendingApi rolling params', () => {
  it('sends period=rolling, days, and to for getSpending and downloadSpendingExport', async () => {
    const calls: string[] = [];
    const origFetch = globalThis.fetch;
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url =
        typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      calls.push(url);
      if (url.includes('/export')) {
        return new Response('ok', {
          status: 200,
          headers: { 'content-disposition': 'attachment; filename="r.csv"' },
        });
      }
      return new Response(
        JSON.stringify({
          group_id: 'g1',
          month: 'rolling-90d-2027-01-02',
          available_categories: [],
          available_tags: [],
          gross_spend_minor: 0,
          confirmed_refunds_minor: 0,
          net_spend_minor: 0,
          pending_refunds_minor: 0,
          by_category: [],
          by_tag: [],
        }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      );
    }) as typeof fetch;

    const origDocument = (globalThis as { document?: unknown }).document;
    const origWindow = (globalThis as { window?: unknown }).window;
    const origCreateObjectURL = URL.createObjectURL;
    const origRevokeObjectURL = URL.revokeObjectURL;
    (globalThis as { document?: unknown }).document = {
      body: { append: () => {}, appendChild: () => {}, removeChild: () => {} },
      createElement: () => ({
        click: () => {},
        remove: () => {},
        style: {},
        href: '',
        download: '',
      }),
    };
    (globalThis as { window?: unknown }).window = { setTimeout: () => 0 };
    URL.createObjectURL = () => 'blob:mock';
    URL.revokeObjectURL = () => {};

    try {
      await spendingApi.getSpending('g1', '2027-01', {
        period: 'rolling',
        days: 90,
        to: '2027-01-02',
      });
      await spendingApi.downloadSpendingExport('g1', 'csv', {
        period: 'rolling',
        days: 30,
        to: '2027-01-02',
        scope: 'group',
      });
    } finally {
      globalThis.fetch = origFetch;
      (globalThis as { document?: unknown }).document = origDocument;
      (globalThis as { window?: unknown }).window = origWindow;
      URL.createObjectURL = origCreateObjectURL;
      URL.revokeObjectURL = origRevokeObjectURL;
    }

    assert.equal(calls[0], '/api/groups/g1/spending?period=rolling&days=90&to=2027-01-02');
    assert.equal(
      calls[1],
      '/api/groups/g1/spending/export?format=csv&period=rolling&days=30&to=2027-01-02&scope=group',
    );
  });

  it('serializes exclude_category, exclude_tag, and exclude_untagged on spending endpoints', async () => {
    const calls: string[] = [];
    const origFetch = globalThis.fetch;
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url =
        typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      calls.push(url);
      if (url.includes('/export')) {
        return new Response('{}', {
          status: 200,
          headers: { 'content-disposition': 'attachment; filename="r.json"' },
        });
      }
      if (url.includes('/trends')) {
        return new Response(
          JSON.stringify({
            group_id: 'g1',
            from_month: '2026-10',
            to_month: '2026-12',
            months: 3,
            scope: 'group',
            buckets: [],
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }
      return new Response(
        JSON.stringify({
          group_id: 'g1',
          month: '2026-12',
          available_categories: [],
          available_tags: [],
          gross_spend_minor: 0,
          confirmed_refunds_minor: 0,
          net_spend_minor: 0,
          pending_refunds_minor: 0,
          by_category: [],
          by_tag: [],
        }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      );
    }) as typeof fetch;

    const origDocument = (globalThis as { document?: unknown }).document;
    const origWindow = (globalThis as { window?: unknown }).window;
    const origCreateObjectURL = URL.createObjectURL;
    const origRevokeObjectURL = URL.revokeObjectURL;
    (globalThis as { document?: unknown }).document = {
      body: { append: () => {}, appendChild: () => {}, removeChild: () => {} },
      createElement: () => ({
        click: () => {},
        remove: () => {},
        style: {},
        href: '',
        download: '',
      }),
    };
    (globalThis as { window?: unknown }).window = { setTimeout: () => 0 };
    URL.createObjectURL = () => 'blob:mock';
    URL.revokeObjectURL = () => {};

    try {
      const opts = {
        period: 'month' as const,
        tags: ['racing'],
        excludeCategories: ['Groceries', 'groceries'],
        excludeTags: ['#Sim Racing', 'gaming'],
        excludeUntagged: true,
      };
      await spendingApi.getSpending('g1', '2026-12', opts);
      await spendingApi.getSpendingTrends('g1', '2026-12', { months: 3, ...opts });
      await spendingApi.downloadSpendingExport('g1', 'json', {
        ...opts,
        month: '2026-12',
        scope: 'group',
      });
    } finally {
      globalThis.fetch = origFetch;
      (globalThis as { document?: unknown }).document = origDocument;
      (globalThis as { window?: unknown }).window = origWindow;
      URL.createObjectURL = origCreateObjectURL;
      URL.revokeObjectURL = origRevokeObjectURL;
    }

    for (const raw of calls) {
      const u = new URL(raw, 'http://localhost');
      assert.deepEqual(u.searchParams.getAll('tag'), ['racing']);
      assert.deepEqual(u.searchParams.getAll('exclude_category'), ['Groceries']);
      assert.deepEqual(u.searchParams.getAll('exclude_tag'), ['sim-racing', 'gaming']);
      assert.equal(u.searchParams.get('exclude_untagged'), 'true');
    }
  });
});
