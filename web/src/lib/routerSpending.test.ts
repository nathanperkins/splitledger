import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import { buildRoutePath, parseLocation } from './router.ts';

describe('router spending period and legacy view query params', () => {
  it('parses and formats period (rolling, month, quarter, year, all_time) and scope (group, my_share)', () => {
    // Default rolling 30d ending today omits period/days/to.
    const defRolling = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?period=rolling&days=30',
    });
    assert.deepEqual(defRolling, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
    });
    assert.equal(buildRoutePath(defRolling), '/groups/grp-1/spending');

    // Non-default rolling days and stepped end date round-trip explicitly.
    const r90 = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?period=rolling&days=90&to=2026-12-15&scope=my_share',
    });
    assert.deepEqual(r90, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      rollingDays: 90,
      rollingTo: '2026-12-15',
      scope: 'my_share',
    });
    assert.equal(
      buildRoutePath(r90),
      '/groups/grp-1/spending?period=rolling&days=90&to=2026-12-15&scope=my_share',
    );

    // Invalid days/to dropped safely.
    const rBad = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?period=rolling&days=14&to=2026-02-30',
    });
    assert.deepEqual(rBad, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
    });

    // Legacy links omitting period= still infer quarter and year.
    assert.deepEqual(
      parseLocation({ pathname: '/groups/grp-1/spending', search: '?quarter=2026-Q3' }),
      { kind: 'tab', groupId: 'grp-1', tab: 'spending', period: 'quarter', quarter: '2026-Q3' },
    );
    assert.deepEqual(parseLocation({ pathname: '/groups/grp-1/spending', search: '?year=2025' }), {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      period: 'year',
      year: '2025',
    });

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

    // Monthly preserves explicit period=month while scope=group is canonicalized away.
    const defaults = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?period=month&month=2026-11&scope=group',
    });
    assert.deepEqual(defaults, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      period: 'month',
      month: '2026-11',
    });
    assert.equal(buildRoutePath(defaults), '/groups/grp-1/spending?period=month&month=2026-11');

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
      period: 'month',
      month: '2026-12',
      scope: 'my_share',
      sharedOnly: true,
    });
    assert.equal(
      buildRoutePath(sharedMyShare),
      '/groups/grp-1/spending?period=month&month=2026-12&scope=my_share&shared_only=true',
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

    // view=periods canonicalizes away cleanly while inferring month=2026-11.
    const periods = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?view=periods&month=2026-11',
    });
    assert.deepEqual(periods, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      period: 'month',
      month: '2026-11',
    });
    assert.equal(buildRoutePath(periods), '/groups/grp-1/spending?period=month&month=2026-11');
  });

  it('parses and formats exclude_category, exclude_tag, and exclude_untagged query params', () => {
    const excluded = parseLocation({
      pathname: '/groups/grp-1/spending',
      search:
        '?period=month&month=2026-12&category=Dining&exclude_category=Groceries&exclude_category=groceries&tag=racing&exclude_tag=%23Sim%20Racing&exclude_untagged=true',
    });
    assert.deepEqual(excluded, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      period: 'month',
      month: '2026-12',
      categories: ['Dining'],
      excludeCategories: ['Groceries'],
      tags: ['racing'],
      excludeTags: ['sim-racing'],
      excludeUntagged: true,
    });
    assert.equal(
      buildRoutePath(excluded),
      '/groups/grp-1/spending?period=month&month=2026-12&category=Dining&exclude_category=Groceries&tag=racing&exclude_tag=sim-racing&exclude_untagged=true',
    );

    const legacyTagsExclude = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?view=tags&tag=racing&exclude_tag=sim-racing&exclude_untagged=1',
    });
    assert.deepEqual(legacyTagsExclude, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      period: 'all_time',
      tags: ['racing'],
      excludeTags: ['sim-racing'],
      excludeUntagged: true,
    });
    assert.equal(
      buildRoutePath(legacyTagsExclude),
      '/groups/grp-1/spending?period=all_time&tag=racing&exclude_tag=sim-racing&exclude_untagged=true',
    );

    const falseExcludeUntagged = parseLocation({
      pathname: '/groups/grp-1/spending',
      search: '?exclude_untagged=false',
    });
    assert.deepEqual(falseExcludeUntagged, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
    });
    assert.equal(buildRoutePath(falseExcludeUntagged), '/groups/grp-1/spending');

    // Overlapping include + exclude strips included entry (exclude wins) and view=tags keeps categories.
    const overlap = parseLocation({
      pathname: '/groups/grp-1/spending',
      search:
        '?view=tags&category=Dining&category=Groceries&exclude_category=groceries&tag=racing&exclude_tag=racing&untagged=true&exclude_untagged=true',
    });
    assert.deepEqual(overlap, {
      kind: 'tab',
      groupId: 'grp-1',
      tab: 'spending',
      period: 'all_time',
      categories: ['Dining'],
      excludeCategories: ['groceries'],
      excludeTags: ['racing'],
      excludeUntagged: true,
    });
  });
});
