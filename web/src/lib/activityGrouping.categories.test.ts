import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import {
  type ActivityFeedEntry,
  type ActivityFeedGroupEntry,
  type ActivityFeedSingleEntry,
  formatActivityGroupSummary,
  getGroupableActionBucket,
  groupActivities,
} from './activityGrouping.ts';
import { isoMinutesAgo, makeActivity } from './activityGroupingTestHelpers.ts';

function assertGroup(
  entry: ActivityFeedEntry | undefined,
): asserts entry is ActivityFeedGroupEntry {
  assert.ok(entry);
  assert.equal(entry.kind, 'group');
}

function assertSingle(
  entry: ActivityFeedEntry | undefined,
): asserts entry is ActivityFeedSingleEntry {
  assert.ok(entry);
  assert.equal(entry.kind, 'single');
}

const BASE_GROUP_STATE = {
  name: 'Trip',
  icon: '✈️',
  simplify_debts: true,
  currency: 'USD',
  categories: ['Food', 'Transit'],
  category_icons: { Food: '🍔' },
};

describe('activityGrouping (group categories)', () => {
  it('collapses 5 consecutive category_icons-only group_updated entries within 5 min', () => {
    const iconSteps = ['🍔', '🍕', '🌮', '🍜', '🥗', '🍱'];
    const items = [0, 1, 2, 3, 4].map((idx) =>
      makeActivity({
        id: `cat-icon-${idx}`,
        entity_type: 'group',
        entity_id: 'grp-1',
        action: 'group_updated',
        created_at: isoMinutesAgo(idx * 0.5),
        before_json: JSON.stringify({
          ...BASE_GROUP_STATE,
          category_icons: { Food: iconSteps[idx] },
        }),
        after_json: JSON.stringify({
          ...BASE_GROUP_STATE,
          category_icons: { Food: iconSteps[idx + 1] },
        }),
      }),
    );

    const feed = groupActivities(items);
    assert.equal(feed.length, 1);
    const [entry] = feed;
    assertGroup(entry);
    assert.equal(entry.count, 5);
    assert.equal(entry.action_bucket, 'group_categories_updated');
    assert.equal(entry.action_label, 'group updated');
    assert.equal(entry.badge_class, 'badge-warn');
    assert.equal(entry.shared_highlight, undefined);
    assert.equal(
      formatActivityGroupSummary(entry),
      'Nathan Perkins updated group categories (5 changes)',
    );
    assert.deepEqual(
      entry.items.map((item) => item.id),
      items.map((item) => item.id),
    );
  });

  it('coalesces adding, removing, reordering categories, and removing category_icons keys', () => {
    const base = {
      name: 'House',
      icon: '',
      simplify_debts: false,
      currency: '',
    };
    const items = [
      // Icon-only tweak with omitted currency on after
      makeActivity({
        id: 'cat-op-0',
        entity_type: 'group',
        entity_id: 'grp-1',
        action: 'group_updated',
        created_at: isoMinutesAgo(0),
        before_json: JSON.stringify({
          ...base,
          categories: ['Travel', 'Food'],
          category_icons: { Food: '🍔' },
        }),
        after_json: JSON.stringify({
          name: 'House',
          icon: '',
          simplify_debts: false,
          categories: ['Travel', 'Food'],
          category_icons: { Food: '🍕' },
        }),
      }),
      // Remove a category_icons key
      makeActivity({
        id: 'cat-op-1',
        entity_type: 'group',
        entity_id: 'grp-1',
        action: 'group_updated',
        created_at: isoMinutesAgo(0.5),
        before_json: JSON.stringify({
          ...base,
          categories: ['Food', 'Travel'],
          category_icons: { Food: '🍔', Travel: '✈️' },
        }),
        after_json: JSON.stringify({
          ...base,
          categories: ['Food', 'Travel'],
          category_icons: { Food: '🍔' },
        }),
      }),
      // Reorder categories (same set, different order)
      makeActivity({
        id: 'cat-op-2',
        entity_type: 'group',
        entity_id: 'grp-1',
        action: 'group_updated',
        created_at: isoMinutesAgo(1),
        before_json: JSON.stringify({
          ...base,
          categories: ['Food', 'Travel'],
          category_icons: { Food: '🍔' },
        }),
        after_json: JSON.stringify({
          ...base,
          categories: ['Travel', 'Food'],
          category_icons: { Food: '🍔' },
        }),
      }),
      // Remove category
      makeActivity({
        id: 'cat-op-3',
        entity_type: 'group',
        entity_id: 'grp-1',
        action: 'group_updated',
        created_at: isoMinutesAgo(2),
        before_json: JSON.stringify({
          ...base,
          categories: ['Food', 'Travel', 'Utilities'],
        }),
        after_json: JSON.stringify({
          ...base,
          categories: ['Food', 'Travel'],
        }),
      }),
      // Add category
      makeActivity({
        id: 'cat-op-4',
        entity_type: 'group',
        entity_id: 'grp-1',
        action: 'group_updated',
        created_at: isoMinutesAgo(3),
        before_json: JSON.stringify({
          ...base,
          categories: ['Food', 'Travel'],
        }),
        after_json: JSON.stringify({
          ...base,
          categories: ['Food', 'Travel', 'Utilities'],
        }),
      }),
    ];

    const feed = groupActivities(items);
    assert.equal(feed.length, 1);
    const [entry] = feed;
    assertGroup(entry);
    assert.equal(entry.count, 5);
    assert.equal(entry.action_bucket, 'group_categories_updated');
    assert.equal(
      formatActivityGroupSummary(entry),
      'Nathan Perkins updated group categories (5 changes)',
    );
  });

  it('keeps non-category, mixed, invalid-typed, unknown-field, and no-op group_updated entries ungrouped', () => {
    const cases: Array<{ name: string; before_json?: string; after_json?: string }> = [
      {
        name: 'mixed name + categories',
        before_json: JSON.stringify(BASE_GROUP_STATE),
        after_json: JSON.stringify({
          ...BASE_GROUP_STATE,
          name: 'Summer Trip',
          categories: ['Food', 'Fun'],
        }),
      },
      {
        name: 'currency-only',
        before_json: JSON.stringify(BASE_GROUP_STATE),
        after_json: JSON.stringify({ ...BASE_GROUP_STATE, currency: 'EUR' }),
      },
      {
        name: 'simplify_debts-only',
        before_json: JSON.stringify(BASE_GROUP_STATE),
        after_json: JSON.stringify({ ...BASE_GROUP_STATE, simplify_debts: false }),
      },
      {
        name: 'group icon-only',
        before_json: JSON.stringify(BASE_GROUP_STATE),
        after_json: JSON.stringify({ ...BASE_GROUP_STATE, icon: '🏖️' }),
      },
      {
        name: 'missing before_json',
        after_json: JSON.stringify(BASE_GROUP_STATE),
      },
      {
        name: 'missing after_json',
        before_json: JSON.stringify(BASE_GROUP_STATE),
      },
      {
        name: 'malformed before_json',
        before_json: '{bad json',
        after_json: JSON.stringify(BASE_GROUP_STATE),
      },
      {
        name: 'malformed after_json',
        before_json: JSON.stringify(BASE_GROUP_STATE),
        after_json: '{bad json',
      },
      {
        name: 'non-object JSON array',
        before_json: '[]',
        after_json: JSON.stringify(BASE_GROUP_STATE),
      },
      {
        name: 'non-object JSON null',
        before_json: JSON.stringify(BASE_GROUP_STATE),
        after_json: 'null',
      },
      {
        name: 'no-op identical before/after',
        before_json: JSON.stringify(BASE_GROUP_STATE),
        after_json: JSON.stringify(BASE_GROUP_STATE),
      },
      {
        name: 'no-op undefined vs empty []/{}',
        before_json: JSON.stringify({ name: 'Trip', icon: '', simplify_debts: false }),
        after_json: JSON.stringify({
          name: 'Trip',
          icon: '',
          simplify_debts: false,
          categories: [],
          category_icons: {},
        }),
      },
      {
        name: 'category_icons key-order no-op',
        before_json: JSON.stringify({
          ...BASE_GROUP_STATE,
          category_icons: { Food: '🍔', Travel: '✈️' },
        }),
        after_json: JSON.stringify({
          ...BASE_GROUP_STATE,
          category_icons: { Travel: '✈️', Food: '🍔' },
        }),
      },
      {
        name: 'non-string categories entry',
        before_json: JSON.stringify(BASE_GROUP_STATE),
        after_json: JSON.stringify({ ...BASE_GROUP_STATE, categories: ['Food', 123] }),
      },
      {
        name: 'wrong categories container type',
        before_json: JSON.stringify(BASE_GROUP_STATE),
        after_json: JSON.stringify({ ...BASE_GROUP_STATE, categories: 'Food' }),
      },
      {
        name: 'non-string category_icons value',
        before_json: JSON.stringify(BASE_GROUP_STATE),
        after_json: JSON.stringify({ ...BASE_GROUP_STATE, category_icons: { Food: 123 } }),
      },
      {
        name: 'wrong category_icons container type',
        before_json: JSON.stringify(BASE_GROUP_STATE),
        after_json: JSON.stringify({ ...BASE_GROUP_STATE, category_icons: ['Food'] }),
      },
      {
        name: 'omitted name in legacy/partial row',
        before_json: JSON.stringify({ icon: '', simplify_debts: false, categories: ['Food'] }),
        after_json: JSON.stringify({
          icon: '',
          simplify_debts: false,
          categories: ['Food', 'Travel'],
        }),
      },
      {
        name: 'omitted icon in legacy/partial row',
        before_json: JSON.stringify({ name: 'Trip', simplify_debts: false, categories: ['Food'] }),
        after_json: JSON.stringify({
          name: 'Trip',
          simplify_debts: false,
          categories: ['Food', 'Travel'],
        }),
      },
      {
        name: 'omitted simplify_debts in legacy/partial row',
        before_json: JSON.stringify({ name: 'Trip', icon: '', categories: ['Food'] }),
        after_json: JSON.stringify({ name: 'Trip', icon: '', categories: ['Food', 'Travel'] }),
      },
      {
        name: 'non-string currency',
        before_json: JSON.stringify({ ...BASE_GROUP_STATE, currency: 123 }),
        after_json: JSON.stringify({ ...BASE_GROUP_STATE, currency: 123, categories: ['Food'] }),
      },
      {
        name: 'differing unknown extra key',
        before_json: JSON.stringify({ ...BASE_GROUP_STATE, future_flag: false }),
        after_json: JSON.stringify({
          ...BASE_GROUP_STATE,
          future_flag: true,
          categories: ['Food', 'Fun'],
        }),
      },
      {
        name: 'added unknown extra key',
        before_json: JSON.stringify(BASE_GROUP_STATE),
        after_json: JSON.stringify({
          ...BASE_GROUP_STATE,
          future_field: 'enabled',
          categories: ['Food', 'Fun'],
        }),
      },
    ];

    for (const tc of cases) {
      const a0 = makeActivity({
        id: `${tc.name}-0`,
        entity_type: 'group',
        entity_id: 'grp-1',
        action: 'group_updated',
        created_at: isoMinutesAgo(0),
        before_json: tc.before_json,
        after_json: tc.after_json,
      });
      const a1 = makeActivity({
        id: `${tc.name}-1`,
        entity_type: 'group',
        entity_id: 'grp-1',
        action: 'group_updated',
        created_at: isoMinutesAgo(1),
        before_json: tc.before_json,
        after_json: tc.after_json,
      });
      assert.equal(getGroupableActionBucket(a0), null, `expected ${tc.name} bucket to be null`);
      const feed = groupActivities([a0, a1]);
      assert.equal(feed.length, 2, `expected ${tc.name} to stay ungrouped`);
      assertSingle(feed[0]);
      assertSingle(feed[1]);
    }
  });

  it('splits group_categories_updated bursts on >5 min gap, actor change, or MCP vs manual provenance', () => {
    const mkCatEdit = (
      id: string,
      minsAgo: number,
      overrides: Partial<{ actor_user_id: string; actor_name: string; source: string }> = {},
    ) =>
      makeActivity({
        id,
        entity_type: 'group',
        entity_id: 'grp-1',
        action: 'group_updated',
        created_at: isoMinutesAgo(minsAgo),
        before_json: JSON.stringify({
          name: 'Trip',
          icon: '',
          simplify_debts: false,
          categories: ['Food'],
        }),
        after_json: JSON.stringify({
          name: 'Trip',
          icon: '',
          simplify_debts: false,
          categories: ['Food', id],
        }),
        ...overrides,
      });

    // Gap > 5 min splits into separate groups
    const gapFeed = groupActivities([
      mkCatEdit('g-0', 0),
      mkCatEdit('g-1', 1),
      mkCatEdit('g-2', 7),
      mkCatEdit('g-3', 8),
    ]);
    assert.equal(gapFeed.length, 2);
    assertGroup(gapFeed[0]);
    assert.equal(gapFeed[0].count, 2);
    assertGroup(gapFeed[1]);
    assert.equal(gapFeed[1].count, 2);

    // Different actor stays separate
    const actorFeed = groupActivities([
      mkCatEdit('act-0', 0, { actor_user_id: 'u1', actor_name: 'Alice' }),
      mkCatEdit('act-1', 1, { actor_user_id: 'u2', actor_name: 'Bob' }),
    ]);
    assert.equal(actorFeed.length, 2);
    assertSingle(actorFeed[0]);
    assertSingle(actorFeed[1]);

    // MCP vs manual provenance stays separate
    const provenanceFeed = groupActivities([
      mkCatEdit('src-0', 0, { source: 'web' }),
      mkCatEdit('src-1', 1, { source: 'web' }),
      mkCatEdit('src-2', 2, { source: 'mcp' }),
      mkCatEdit('src-3', 3, { source: 'mcp' }),
    ]);
    assert.equal(provenanceFeed.length, 2);
    assertGroup(provenanceFeed[0]);
    assert.equal(provenanceFeed[0].source, 'web');
    assertGroup(provenanceFeed[1]);
    assert.equal(provenanceFeed[1].source, 'mcp');
  });
});
