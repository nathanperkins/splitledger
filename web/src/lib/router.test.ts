import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import {
  buildRoutePath,
  makeHistoryState,
  parseBoolQueryParam,
  parseLocation,
  parseValidLedgerView,
  readHistoryBackTo,
} from './router.ts';

describe('router spending involvement query params', () => {
  it('parses boolean query parameter variants strictly', () => {
    assert.equal(parseBoolQueryParam('true'), true);
    assert.equal(parseBoolQueryParam('TRUE'), true);
    assert.equal(parseBoolQueryParam(' 1 '), true);
    assert.equal(parseBoolQueryParam('false'), false);
    assert.equal(parseBoolQueryParam('0'), false);
    assert.equal(parseBoolQueryParam('yes'), false);
    assert.equal(parseBoolQueryParam(''), false);
    assert.equal(parseBoolQueryParam(null), false);
    assert.equal(parseBoolQueryParam(undefined), false);
  });

  it('defaults spending route to all group spending without involved_only', () => {
    const parsed = parseLocation({ pathname: '/groups/grp-1/spending', search: '' });
    assert.deepEqual(parsed, { kind: 'tab', groupId: 'grp-1', tab: 'spending' });
    assert.equal(buildRoutePath(parsed), '/groups/grp-1/spending');
  });

  it('parses and formats involved_only alongside optional month', () => {
    const withBoth = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?month=2026-11&involved_only=true',
    });
    assert.deepEqual(withBoth, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      month: '2026-11',
      involvedOnly: true,
    });
    assert.equal(
      buildRoutePath(withBoth),
      '/groups/grp-1/spending?month=2026-11&involved_only=true',
    );

    const onlyInvolved = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?involved_only=1',
    });
    assert.deepEqual(onlyInvolved, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      involvedOnly: true,
    });
    assert.equal(buildRoutePath(onlyInvolved), '/groups/grp-1/spending?involved_only=true');
  });

  it('omits involved_only from canonical path when false or invalid', () => {
    const parsedFalse = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?month=2026-12&involved_only=false',
    });
    assert.deepEqual(parsedFalse, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      month: '2026-12',
    });
    assert.equal(buildRoutePath(parsedFalse), '/groups/grp-1/spending?month=2026-12');
    assert.equal(
      buildRoutePath({
        kind: 'tab',
        groupId: 'grp-1',
        tab: 'spending',
        involvedOnly: false,
      }),
      '/groups/grp-1/spending',
    );
  });

  it('parses and formats spending categories and tags alongside month and involved_only', () => {
    const parsed = parseLocation({
      pathname: '/groups/grp-1/spending',
      search:
        '?month=2026-12&category=%20Dining%20%20Out%20&tag=%23WEEKLY&tag=food&tag=weekly&involved_only=true',
    });
    assert.deepEqual(parsed, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      month: '2026-12',
      categories: ['Dining Out'],
      tags: ['weekly', 'food'],
      involvedOnly: true,
    });
    assert.equal(
      buildRoutePath(parsed),
      '/groups/grp-1/spending?month=2026-12&category=Dining+Out&tag=weekly&tag=food&involved_only=true',
    );

    const catOnly = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?category=Groceries&tag=%20%20',
    });
    assert.deepEqual(catOnly, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      categories: ['Groceries'],
    });
    assert.equal(buildRoutePath(catOnly), '/groups/grp-1/spending?category=Groceries');
  });

  it('parses and formats untagged query param independently alongside tags', () => {
    const parsed = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?month=2026-12&category=Groceries&untagged=true&involved_only=true',
    });
    assert.deepEqual(parsed, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      month: '2026-12',
      categories: ['Groceries'],
      untagged: true,
      involvedOnly: true,
    });
    assert.equal(
      buildRoutePath(parsed),
      '/groups/grp-1/spending?month=2026-12&category=Groceries&untagged=true&involved_only=true',
    );

    const parsedOne = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?untagged=1',
    });
    assert.deepEqual(parsedOne, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      untagged: true,
    });
    assert.equal(buildRoutePath(parsedOne), '/groups/grp-1/spending?untagged=true');

    const parsedFalse = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?untagged=false',
    });
    assert.deepEqual(parsedFalse, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
    });

    // Combined OR union: real "no-tag" + untagged=true are both preserved.
    const combined = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?tag=no-tag&untagged=true',
    });
    assert.deepEqual(combined, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      tags: ['no-tag'],
      untagged: true,
    });
    assert.equal(buildRoutePath(combined), '/groups/grp-1/spending?tag=no-tag&untagged=true');
    assert.equal(
      buildRoutePath({
        kind: 'tab',
        groupId: 'grp-1',
        tab: 'spending',
        tags: ['weekly', 'food'],
        untagged: true,
      }),
      '/groups/grp-1/spending?tag=weekly&tag=food&untagged=true',
    );
  });

  it('accepts spending as a valid ExpenseBackOrigin in history state', () => {
    const state = makeHistoryState(2, 'spending');
    assert.equal(readHistoryBackTo(state), 'spending');
  });

  it('parses and formats period (month, quarter, year, all_time) and scope (group, my_share)', () => {
    // Quarter + my_share (case-insensitive Q normalized to uppercase; involved_only dropped for my_share).
    const q = parseLocation({
      pathname: '/groups/grp-1/spending',
      search:
        '?period=quarter&quarter=2026-q4&scope=my_share&involved_only=true&category=Groceries',
    });
    assert.deepEqual(q, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      period: 'quarter',
      quarter: '2026-Q4',
      scope: 'my_share',
      categories: ['Groceries'],
    });
    assert.equal(
      buildRoutePath(q),
      '/groups/grp-1/spending?period=quarter&quarter=2026-Q4&scope=my_share&category=Groceries',
    );

    // Year route.
    const y = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?period=year&year=2025&tag=travel',
    });
    assert.deepEqual(y, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      period: 'year',
      year: '2025',
      tags: ['travel'],
    });
    assert.equal(buildRoutePath(y), '/groups/grp-1/spending?period=year&year=2025&tag=travel');

    // All-time route omits month/quarter/year.
    const all = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?period=all_time&month=2026-12&scope=my_share',
    });
    assert.deepEqual(all, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      period: 'all_time',
      scope: 'my_share',
    });
    assert.equal(buildRoutePath(all), '/groups/grp-1/spending?period=all_time&scope=my_share');

    // Default period=month and scope=group are canonicalized away.
    const defaults = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?period=month&month=2026-11&scope=group',
    });
    assert.deepEqual(defaults, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      month: '2026-11',
    });
    assert.equal(buildRoutePath(defaults), '/groups/grp-1/spending?month=2026-11');

    // buildRoutePath also drops involved_only when scope is my_share directly.
    assert.equal(
      buildRoutePath({
        kind: 'tab',
        groupId: 'grp-1',
        tab: 'spending',
        scope: 'my_share',
        involvedOnly: true,
      }),
      '/groups/grp-1/spending?scope=my_share',
    );

    // shared_only is orthogonal to scope (preserved with my_share AND group+involved_only AND view=tags).
    const sharedMyShare = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?scope=my_share&involved_only=true&shared_only=true&month=2026-12',
    });
    assert.deepEqual(sharedMyShare, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      month: '2026-12',
      scope: 'my_share',
      sharedOnly: true,
    });
    assert.equal(
      buildRoutePath(sharedMyShare),
      '/groups/grp-1/spending?month=2026-12&scope=my_share&shared_only=true',
    );

    const sharedGroupInv = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?involved_only=true&shared_only=1',
    });
    assert.deepEqual(sharedGroupInv, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      involvedOnly: true,
      sharedOnly: true,
    });
    assert.equal(
      buildRoutePath(sharedGroupInv),
      '/groups/grp-1/spending?involved_only=true&shared_only=true',
    );

    // Legacy view=tags redirects to period=all_time while preserving scope, tag, untagged, and shared_only.
    const sharedTags = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?view=tags&scope=my_share&tag=trip&shared_only=true',
    });
    assert.deepEqual(sharedTags, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      period: 'all_time',
      scope: 'my_share',
      tags: ['trip'],
      sharedOnly: true,
    });
    assert.equal(
      buildRoutePath(sharedTags),
      '/groups/grp-1/spending?period=all_time&scope=my_share&tag=trip&shared_only=true',
    );

    assert.deepEqual(
      parseLocation({
        pathname: '/groups/grp-1/spending',
        search: '?shared_only=false',
      }),
      {
        kind: 'tab',
        groupId: 'grp-1',
        tab: 'spending',
      },
    );

    // Invalid period/quarter/year/scope ignored safely.
    const invalid = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?period=decade&quarter=2026-Q9&year=99&scope=personal',
    });
    assert.deepEqual(invalid, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
    });
  });

  it('redirects legacy view=tags URLs to period=all_time while preserving tag, untagged, scope, and shared_only', () => {
    const bareTags = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?view=tags',
    });
    assert.deepEqual(bareTags, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      period: 'all_time',
    });
    assert.equal(buildRoutePath(bareTags), '/groups/grp-1/spending?period=all_time');

    const withTag = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?view=tags&tag=trip',
    });
    assert.deepEqual(withTag, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      period: 'all_time',
      tags: ['trip'],
    });
    assert.equal(buildRoutePath(withTag), '/groups/grp-1/spending?period=all_time&tag=trip');

    const taggedWithOverrides = parseLocation({
      pathname: '/groups/grp-1/spending',
      search:
        '?view=tags&tag=%23Japan%202026&scope=my_share&period=quarter&quarter=2026-Q4&involved_only=true',
    });
    assert.deepEqual(taggedWithOverrides, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      period: 'all_time',
      scope: 'my_share',
      tags: ['japan-2026'],
    });
    assert.equal(
      buildRoutePath(taggedWithOverrides),
      '/groups/grp-1/spending?period=all_time&scope=my_share&tag=japan-2026',
    );

    const untaggedShared = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?view=tags&untagged=true&scope=my_share&shared_only=true',
    });
    assert.deepEqual(untaggedShared, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      period: 'all_time',
      scope: 'my_share',
      untagged: true,
      sharedOnly: true,
    });
    assert.equal(
      buildRoutePath(untaggedShared),
      '/groups/grp-1/spending?period=all_time&scope=my_share&untagged=true&shared_only=true',
    );

    const untaggedOne = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?view=TAGS&untagged=1',
    });
    assert.deepEqual(untaggedOne, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      period: 'all_time',
      untagged: true,
    });
    assert.equal(
      buildRoutePath(untaggedOne),
      '/groups/grp-1/spending?period=all_time&untagged=true',
    );

    const baseTags = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?view=tags&scope=group',
    });
    assert.deepEqual(baseTags, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      period: 'all_time',
    });
    assert.equal(buildRoutePath(baseTags), '/groups/grp-1/spending?period=all_time');

    // view=periods canonicalizes away cleanly.
    const periods = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?view=periods&month=2026-11',
    });
    assert.deepEqual(periods, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      month: '2026-11',
    });
    assert.equal(buildRoutePath(periods), '/groups/grp-1/spending?month=2026-11');
  });
});

describe('router', () => {
  it('parses and builds the recurring tab route separately from recurring rule detail', () => {
    const tabRoute = parseLocation({ pathname: '/groups/grp-1/recurring', search: '' });
    assert.deepEqual(tabRoute, { kind: 'tab', groupId: 'grp-1', tab: 'recurring' });
    assert.equal(buildRoutePath(tabRoute), '/groups/grp-1/recurring');

    const tabTrailingSlash = parseLocation({ pathname: '/groups/grp-1/recurring/', search: '' });
    assert.deepEqual(tabTrailingSlash, { kind: 'tab', groupId: 'grp-1', tab: 'recurring' });

    const detailRoute = parseLocation({
      pathname: '/groups/grp-1/recurring/rule-42',
      search: '',
    });
    assert.deepEqual(detailRoute, {
      kind: 'recurring',
      groupId: 'grp-1',
      ruleId: 'rule-42',
    });
    assert.equal(buildRoutePath(detailRoute), '/groups/grp-1/recurring/rule-42');

    const detailTrailingSlash = parseLocation({
      pathname: '/groups/grp-1/recurring/rule-42/',
      search: '',
    });
    assert.deepEqual(detailTrailingSlash, {
      kind: 'recurring',
      groupId: 'grp-1',
      ruleId: 'rule-42',
    });
  });

  it('decodes and encodes segments for recurring tab and detail routes', () => {
    const encoded = parseLocation({
      pathname: '/groups/my%20group/recurring/rule%2F1',
      search: '',
    });
    assert.deepEqual(encoded, {
      kind: 'recurring',
      groupId: 'my group',
      ruleId: 'rule/1',
    });
    assert.equal(buildRoutePath(encoded), '/groups/my%20group/recurring/rule%2F1');

    const encodedTab = parseLocation({
      pathname: '/groups/my%20group/recurring',
      search: '',
    });
    assert.deepEqual(encodedTab, {
      kind: 'tab',
      groupId: 'my group',
      tab: 'recurring',
    });
    assert.equal(buildRoutePath(encodedTab), '/groups/my%20group/recurring');
  });

  it('rejects malformed recurring paths safely back to root', () => {
    assert.deepEqual(parseLocation({ pathname: '/groups/grp-1/recurring//', search: '' }), {
      kind: 'root',
    });
    assert.deepEqual(
      parseLocation({ pathname: '/groups/grp-1/recurring/rule-1/extra', search: '' }),
      { kind: 'root' },
    );
    assert.deepEqual(parseLocation({ pathname: '/groups/grp-1/recurring/%E0%A4%A', search: '' }), {
      kind: 'root',
    });
    assert.deepEqual(parseLocation({ pathname: '/groups/grp-1/recurring/..', search: '' }), {
      kind: 'root',
    });
  });

  it('continues parsing all other group tabs and backTo origin', () => {
    for (const tab of [
      'ledger',
      'spending',
      'activity',
      'import',
      'recurring',
      'settings',
    ] as const) {
      const route = parseLocation({ pathname: `/groups/grp-1/${tab}`, search: '' });
      assert.deepEqual(route, { kind: 'tab', groupId: 'grp-1', tab });
      assert.equal(buildRoutePath(route), `/groups/grp-1/${tab}`);
    }

    assert.deepEqual(
      parseLocation({ pathname: '/groups/grp-1/spending', search: '?month=2026-11' }),
      { kind: 'tab', groupId: 'grp-1', tab: 'spending', month: '2026-11' },
    );

    assert.deepEqual(parseLocation({ pathname: '/groups/grp-1/recurring', search: '?foo=bar' }), {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'recurring',
    });
    assert.deepEqual(
      parseLocation({ pathname: '/groups/grp-1/recurring/rule-42', search: '?edit=1' }),
      { kind: 'recurring', groupId: 'grp-1', ruleId: 'rule-42' },
    );

    const state = makeHistoryState(1, 'recurring');
    assert.equal(readHistoryBackTo(state), 'recurring');

    const legacySettingsState = makeHistoryState(1, 'settings');
    assert.equal(readHistoryBackTo(legacySettingsState), 'settings');
  });
});

describe('router ledger view query persistence', () => {
  it('parses ?view=chronological on the ledger tab', () => {
    const parsed = parseLocation({
      pathname: '/groups/grp-1/ledger',
      search: '?view=chronological',
    });
    assert.deepEqual(parsed, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'ledger',
      ledgerView: 'chronological',
    });
  });

  it('normalizes case and whitespace for view=chronological', () => {
    assert.equal(parseValidLedgerView('  Chronological '), 'chronological');
    assert.equal(parseValidLedgerView('grouped'), undefined);
    assert.equal(parseValidLedgerView('invalid'), undefined);
    assert.equal(parseValidLedgerView(''), undefined);
    assert.equal(parseValidLedgerView(null), undefined);

    const parsed = parseLocation({
      pathname: '/groups/grp-1/ledger',
      search: '?view=Chronological',
    });
    assert.deepEqual(parsed, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'ledger',
      ledgerView: 'chronological',
    });
  });

  it('omits ledgerView for default, grouped, or unknown view values', () => {
    for (const search of ['', '?view=grouped', '?view=unknown', '?foo=bar']) {
      const parsed = parseLocation({
        pathname: '/groups/grp-1/ledger',
        search,
      });
      assert.deepEqual(parsed, {
        kind: 'tab',
        groupId: 'grp-1',
        tab: 'ledger',
      });
    }
  });

  it('ignores ?view=chronological on non-ledger tabs', () => {
    assert.deepEqual(
      parseLocation({
        pathname: '/groups/grp-1/activity',
        search: '?view=chronological',
      }),
      {
        kind: 'tab',
        groupId: 'grp-1',
        tab: 'activity',
      },
    );
    assert.deepEqual(
      parseLocation({
        pathname: '/groups/grp-1/spending',
        search: '?month=2026-12&view=chronological',
      }),
      {
        kind: 'tab',
        groupId: 'grp-1',
        tab: 'spending',
        month: '2026-12',
      },
    );
  });

  it('serializes chronological view in buildRoutePath and omits it for grouped', () => {
    assert.equal(
      buildRoutePath({
        kind: 'tab',
        groupId: 'grp 1',
        tab: 'ledger',
        ledgerView: 'chronological',
      }),
      '/groups/grp%201/ledger?view=chronological',
    );
    assert.equal(
      buildRoutePath({
        kind: 'tab',
        groupId: 'grp 1',
        tab: 'ledger',
        ledgerView: 'grouped',
      }),
      '/groups/grp%201/ledger',
    );
    assert.equal(
      buildRoutePath({
        kind: 'tab',
        groupId: 'grp 1',
        tab: 'ledger',
      }),
      '/groups/grp%201/ledger',
    );
  });

  it('parses and formats optional refund query parameter on expense routes', () => {
    const parsed = parseLocation({
      pathname: '/groups/grp-1/expenses/exp-2',
      search: '?refund=ref-9',
    });
    assert.deepEqual(parsed, {
      kind: 'expense',
      groupId: 'grp-1',
      expenseId: 'exp-2',
      refundId: 'ref-9',
    });
    assert.equal(buildRoutePath(parsed), '/groups/grp-1/expenses/exp-2?refund=ref-9');

    const blankRefund = parseLocation({
      pathname: '/groups/grp-1/expenses/exp-2',
      search: '?refund=%20%20',
    });
    assert.deepEqual(blankRefund, {
      kind: 'expense',
      groupId: 'grp-1',
      expenseId: 'exp-2',
    });
    assert.equal(buildRoutePath(blankRefund), '/groups/grp-1/expenses/exp-2');

    const encodedRefund = parseLocation({
      pathname: '/groups/grp-1/expenses/exp-2',
      search: '?refund=ref%209%26a',
    });
    assert.deepEqual(encodedRefund, {
      kind: 'expense',
      groupId: 'grp-1',
      expenseId: 'exp-2',
      refundId: 'ref 9&a',
    });
    assert.equal(buildRoutePath(encodedRefund), '/groups/grp-1/expenses/exp-2?refund=ref%209%26a');
  });

  it('parses and formats ledger date range query params with auto-chronological default', () => {
    const monthRoute = parseLocation({
      pathname: '/groups/grp-1/ledger',
      search: '?month=2026-03',
    });
    assert.deepEqual(monthRoute, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'ledger',
      ledgerView: 'chronological',
      ledgerDateRange: { kind: 'month', month: '2026-03' },
    });
    assert.equal(buildRoutePath(monthRoute), '/groups/grp-1/ledger?month=2026-03');

    const groupedMonth = parseLocation({
      pathname: '/groups/grp-1/ledger',
      search: '?month=2026-03&view=grouped',
    });
    assert.deepEqual(groupedMonth, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'ledger',
      ledgerView: 'grouped',
      ledgerDateRange: { kind: 'month', month: '2026-03' },
    });
    assert.equal(buildRoutePath(groupedMonth), '/groups/grp-1/ledger?month=2026-03&view=grouped');

    const yearRoute = parseLocation({
      pathname: '/groups/grp-1/ledger',
      search: '?year=2026&view=chronological',
    });
    assert.deepEqual(yearRoute, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'ledger',
      ledgerView: 'chronological',
      ledgerDateRange: { kind: 'year', year: '2026' },
    });
    assert.equal(buildRoutePath(yearRoute), '/groups/grp-1/ledger?year=2026');

    const aroundDefault = parseLocation({
      pathname: '/groups/grp-1/ledger',
      search: '?around=2026-03-15',
    });
    assert.deepEqual(aroundDefault, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'ledger',
      ledgerView: 'chronological',
      ledgerDateRange: { kind: 'around', date: '2026-03-15', days: 7 },
    });
    assert.equal(buildRoutePath(aroundDefault), '/groups/grp-1/ledger?around=2026-03-15');

    const aroundCustom = parseLocation({
      pathname: '/groups/grp-1/ledger',
      search: '?around=2026-03-15&days=14',
    });
    assert.deepEqual(aroundCustom, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'ledger',
      ledgerView: 'chronological',
      ledgerDateRange: { kind: 'around', date: '2026-03-15', days: 14 },
    });
    assert.equal(buildRoutePath(aroundCustom), '/groups/grp-1/ledger?around=2026-03-15&days=14');

    const customBounded = parseLocation({
      pathname: '/groups/grp-1/ledger',
      search: '?from=2026-03-01&to=2026-03-20',
    });
    assert.deepEqual(customBounded, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'ledger',
      ledgerView: 'chronological',
      ledgerDateRange: { kind: 'custom', from: '2026-03-01', to: '2026-03-20' },
    });
    assert.equal(
      buildRoutePath(customBounded),
      '/groups/grp-1/ledger?from=2026-03-01&to=2026-03-20',
    );

    const customFromOnly = parseLocation({
      pathname: '/groups/grp-1/ledger',
      search: '?from=2026-03-01',
    });
    assert.equal(buildRoutePath(customFromOnly), '/groups/grp-1/ledger?from=2026-03-01');

    const customToOnly = parseLocation({
      pathname: '/groups/grp-1/ledger',
      search: '?to=2026-03-20',
    });
    assert.equal(buildRoutePath(customToOnly), '/groups/grp-1/ledger?to=2026-03-20');

    const inverted = parseLocation({
      pathname: '/groups/grp-1/ledger',
      search: '?from=2026-03-20&to=2026-03-01',
    });
    assert.deepEqual(inverted, { kind: 'tab', groupId: 'grp-1', tab: 'ledger' });

    const invalidDate = parseLocation({
      pathname: '/groups/grp-1/ledger',
      search: '?around=2026-02-30&days=999',
    });
    assert.deepEqual(invalidDate, { kind: 'tab', groupId: 'grp-1', tab: 'ledger' });
  });
});
