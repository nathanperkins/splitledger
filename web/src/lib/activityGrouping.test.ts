import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import {
  actionBadgeClass,
  formatActivityAgentLabel,
  formatActivityGroupSummary,
  getGroupableActionBucket,
  groupActivities,
  parseActivityTimestampMs,
  type GroupableActivity,
} from './activityGrouping.ts';

const BASE_TIME = Date.parse('2026-12-20T18:00:00.000Z');

function isoMinutesAgo(minutesAgo: number): string {
  return new Date(BASE_TIME - minutesAgo * 60 * 1000).toISOString();
}

function makeActivity(overrides: Partial<GroupableActivity> & { id: string }): GroupableActivity {
  return {
    group_id: 'grp-1',
    entity_type: 'expense',
    entity_id: `exp-${overrides.id}`,
    action: 'edited',
    actor_user_id: 'user-nathan',
    actor_name: 'Nathan Perkins',
    summary: `Nathan Perkins edited Expense ${overrides.id}`,
    can_restore: false,
    created_at: isoMinutesAgo(0),
    ...overrides,
  };
}

describe('activityGrouping', () => {
  it('collapses 5 consecutive category edits within 5 minutes with shared highlight even when prior categories differ', () => {
    const priorCategories = ['Entertainment', 'Dining', '', 'Shopping', 'Travel'];
    const items = priorCategories.map((prev, idx) =>
      makeActivity({
        id: `edit-${idx}`,
        created_at: isoMinutesAgo(idx * 0.5),
        before_json: JSON.stringify({
          payee: `Vendor ${idx}`,
          amount_minor: 1500 + idx * 100,
          currency: 'USD',
          category: prev,
        }),
        after_json: JSON.stringify({
          payee: `Vendor ${idx}`,
          amount_minor: 1500 + idx * 100,
          currency: 'USD',
          category: 'Subscriptions',
        }),
      }),
    );

    const feed = groupActivities(items, { groupCurrency: 'USD' });
    assert.equal(feed.length, 1);
    const entry = feed[0];
    assert.equal(entry.kind, 'group');
    assert.equal(entry.count, 5);
    assert.equal(entry.action_bucket, 'expense_edited');
    assert.equal(entry.action_label, 'edited');
    assert.equal(entry.badge_class, 'badge-warn');
    assert.equal(entry.actor_name, 'Nathan Perkins');
    assert.equal(entry.newest_created_at, items[0].created_at);
    assert.equal(entry.oldest_created_at, items[4].created_at);
    assert.equal(entry.shared_highlight, 'Category → Subscriptions');
    assert.equal(formatActivityGroupSummary(entry), 'Nathan Perkins edited 5 expenses');
    assert.equal(entry.items.length, 5);
  });

  it('computes shared tag highlight and omits highlight for mixed changes', () => {
    const tagEdits = [0, 1, 2].map((idx) =>
      makeActivity({
        id: `tag-${idx}`,
        created_at: isoMinutesAgo(idx),
        before_json: JSON.stringify({ tags: ['home'] }),
        after_json: JSON.stringify({ tags: ['home', 'vacation'] }),
      }),
    );
    const tagFeed = groupActivities(tagEdits);
    assert.equal(tagFeed.length, 1);
    assert.equal(tagFeed[0].kind, 'group');
    assert.equal(tagFeed[0].shared_highlight, 'Added #vacation');

    const mixedEdits = [
      makeActivity({
        id: 'mix-0',
        created_at: isoMinutesAgo(0),
        before_json: JSON.stringify({ category: 'Food' }),
        after_json: JSON.stringify({ category: 'Subscriptions' }),
      }),
      makeActivity({
        id: 'mix-1',
        created_at: isoMinutesAgo(1),
        before_json: JSON.stringify({ amount_minor: 1000 }),
        after_json: JSON.stringify({ amount_minor: 1200 }),
      }),
    ];
    const mixedFeed = groupActivities(mixedEdits);
    assert.equal(mixedFeed.length, 1);
    assert.equal(mixedFeed[0].kind, 'group');
    assert.equal(mixedFeed[0].shared_highlight, undefined);
    assert.equal('shared_highlight' in mixedFeed[0], false);
  });

  it('groups a sliding-gap chain inside the 10-minute total cap (0m, 4m, 8m -> 1 group of 3)', () => {
    const items = [0, 4, 8].map((mins, idx) =>
      makeActivity({
        id: `slide-${idx}`,
        created_at: isoMinutesAgo(mins),
      }),
    );
    const feed = groupActivities(items);
    assert.equal(feed.length, 1);
    assert.equal(feed[0].kind, 'group');
    assert.equal(feed[0].count, 3);
  });

  it('splits a longer sliding chain at the 10-minute total cap (0m, 4m, 8m, 12m -> group of 3 + single)', () => {
    const items = [0, 4, 8, 12].map((mins, idx) =>
      makeActivity({
        id: `cap-${idx}`,
        created_at: isoMinutesAgo(mins),
      }),
    );
    const feed = groupActivities(items);
    assert.equal(feed.length, 2);
    assert.equal(feed[0].kind, 'group');
    assert.equal(feed[0].count, 3);
    assert.deepEqual(
      feed[0].items.map((i) => i.id),
      ['cap-0', 'cap-1', 'cap-2'],
    );
    assert.equal(feed[1].kind, 'single');
    assert.equal(feed[1].item.id, 'cap-3');
  });

  it('breaks a group when adjacent gap exceeds 5 minutes (0m, 6m -> 2 singletons)', () => {
    const items = [0, 6].map((mins, idx) =>
      makeActivity({
        id: `gap-${idx}`,
        created_at: isoMinutesAgo(mins),
      }),
    );
    const feed = groupActivities(items);
    assert.equal(feed.length, 2);
    assert.equal(feed[0].kind, 'single');
    assert.equal(feed[1].kind, 'single');
  });

  it('breaks groups on different actor, different group_id, different action bucket, or month boundary', () => {
    // Different actor
    const diffActor = groupActivities([
      makeActivity({ id: 'a1', actor_user_id: 'u1', actor_name: 'Alice', created_at: isoMinutesAgo(0) }),
      makeActivity({ id: 'a2', actor_user_id: 'u2', actor_name: 'Bob', created_at: isoMinutesAgo(1) }),
    ]);
    assert.equal(diffActor.length, 2);

    // Different group_id
    const diffGroup = groupActivities([
      makeActivity({ id: 'g1', group_id: 'grp-1', created_at: isoMinutesAgo(0) }),
      makeActivity({ id: 'g2', group_id: 'grp-2', created_at: isoMinutesAgo(1) }),
    ]);
    assert.equal(diffGroup.length, 2);

    // Different action bucket
    const diffBucket = groupActivities([
      makeActivity({ id: 'b1', action: 'created', created_at: isoMinutesAgo(0) }),
      makeActivity({ id: 'b2', action: 'edited', created_at: isoMinutesAgo(1) }),
    ]);
    assert.equal(diffBucket.length, 2);

    // Calendar month boundary (2 minutes apart, different months)
    // Pass explicit getYearMonth so this test is deterministic in every timezone.
    const monthBoundary = groupActivities(
      [
        makeActivity({ id: 'm1', created_at: '2026-12-01T00:01:00.000Z' }),
        makeActivity({ id: 'm2', created_at: '2026-11-30T23:59:00.000Z' }),
      ],
      { getYearMonth: (ts) => ts.slice(0, 7) },
    );
    assert.equal(monthBoundary.length, 2);
    assert.equal(monthBoundary[0].kind, 'single');
    assert.equal(monthBoundary[1].kind, 'single');
  });

  it('omits shared_highlight when one edit changes both amount (even if shown in headline) and category', () => {
    const feed = groupActivities(
      [
        makeActivity({
          id: 'amt-cat-0',
          summary: 'Nathan Perkins edited Streaming Plan ($10.00 → $20.00)',
          created_at: isoMinutesAgo(0),
          before_json: JSON.stringify({
            amount_minor: 1000,
            currency: 'USD',
            category: 'Dining',
          }),
          after_json: JSON.stringify({
            amount_minor: 2000,
            currency: 'USD',
            category: 'Subscriptions',
          }),
        }),
        makeActivity({
          id: 'amt-cat-1',
          summary: 'Nathan Perkins edited Cloud Storage',
          created_at: isoMinutesAgo(1),
          before_json: JSON.stringify({
            amount_minor: 1500,
            currency: 'USD',
            category: 'Travel',
          }),
          after_json: JSON.stringify({
            amount_minor: 1500,
            currency: 'USD',
            category: 'Subscriptions',
          }),
        }),
      ],
      { groupCurrency: 'USD' },
    );
    assert.equal(feed.length, 1);
    assert.equal(feed[0].kind, 'group');
    assert.equal(feed[0].count, 2);
    assert.equal(feed[0].shared_highlight, undefined);
    assert.equal('shared_highlight' in feed[0], false);
  });

  it('groups equal timestamps, splits out-of-order (gapMs < 0), and handles malformed JSON in shared highlight', () => {
    const equalTs = groupActivities([
      makeActivity({ id: 'eq-1', created_at: isoMinutesAgo(0) }),
      makeActivity({ id: 'eq-2', created_at: isoMinutesAgo(0) }),
    ]);
    assert.equal(equalTs.length, 1);
    assert.equal(equalTs[0].kind, 'group');
    assert.equal(equalTs[0].count, 2);

    // Out-of-order timestamps (older followed by newer) must break the burst.
    const outOfOrder = groupActivities([
      makeActivity({ id: 'oo-1', created_at: isoMinutesAgo(2) }),
      makeActivity({ id: 'oo-2', created_at: isoMinutesAgo(0) }),
    ]);
    assert.equal(outOfOrder.length, 2);
    assert.equal(outOfOrder[0].kind, 'single');
    assert.equal(outOfOrder[1].kind, 'single');

    // Malformed before_json/after_json safely omits shared_highlight without crashing.
    const badJson = groupActivities([
      makeActivity({
        id: 'json-1',
        created_at: isoMinutesAgo(0),
        before_json: '{bad json',
        after_json: JSON.stringify({ category: 'Subscriptions' }),
      }),
      makeActivity({
        id: 'json-2',
        created_at: isoMinutesAgo(1),
        before_json: JSON.stringify({ category: 'Food' }),
        after_json: 'not-json',
      }),
    ]);
    assert.equal(badJson.length, 1);
    assert.equal(badJson[0].kind, 'group');
    assert.equal(badJson[0].shared_highlight, undefined);
  });

  it('keeps high-signal one-offs and unknown actions ungrouped', () => {
    const ungroupedCases: Array<{ entity_type: string; action: string }> = [
      { entity_type: 'settlement', action: 'settled' },
      { entity_type: 'settlement', action: 'settlement_deleted' },
      { entity_type: 'group', action: 'group_updated' },
      { entity_type: 'group', action: 'member_merged' },
      { entity_type: 'group', action: 'default_split_updated' },
      { entity_type: 'expense', action: 'bulk_edited' },
      { entity_type: 'import_batch', action: 'imported' },
      { entity_type: 'expense', action: 'refund_confirmed' },
      { entity_type: 'expense', action: 'replaced' },
      { entity_type: 'unknown', action: 'something_new' },
    ];

    for (const testCase of ungroupedCases) {
      assert.equal(
        getGroupableActionBucket(testCase),
        null,
        `expected ${testCase.entity_type}/${testCase.action} to stay ungrouped`,
      );
      const feed = groupActivities([
        makeActivity({ id: `${testCase.action}-1`, ...testCase, created_at: isoMinutesAgo(0) }),
        makeActivity({ id: `${testCase.action}-2`, ...testCase, created_at: isoMinutesAgo(1) }),
      ]);
      assert.equal(feed.length, 2, `expected pair of ${testCase.action} to stay ungrouped`);
      assert.equal(feed[0].kind, 'single');
      assert.equal(feed[1].kind, 'single');
    }
  });

  it('returns singleton for a single item', () => {
    const feed = groupActivities([makeActivity({ id: 'only-1' })]);
    assert.equal(feed.length, 1);
    assert.equal(feed[0].kind, 'single');
    assert.equal(feed[0].item.id, 'only-1');
  });

  it('never crashes on malformed timestamps and leaves them ungrouped', () => {
    assert.equal(parseActivityTimestampMs(''), null);
    assert.equal(parseActivityTimestampMs('not-a-timestamp'), null);
    assert.equal(parseActivityTimestampMs('2026-02-30T12:00:00Z'), null);

    const feed = groupActivities([
      makeActivity({ id: 'bad-1', created_at: 'not-a-timestamp' }),
      makeActivity({ id: 'ok-1', created_at: isoMinutesAgo(0) }),
      makeActivity({ id: 'bad-2', created_at: '2026-02-30T12:00:00Z' }),
      makeActivity({ id: 'ok-2', created_at: isoMinutesAgo(1) }),
    ]);
    assert.equal(feed.length, 4);
    for (const entry of feed) {
      assert.equal(entry.kind, 'single');
    }
  });

  it('separates groups when source or oauth_client_name differs and formats agent labels', () => {
    const feed = groupActivities([
      makeActivity({ id: 'web-1', source: 'web', created_at: isoMinutesAgo(0) }),
      makeActivity({ id: 'web-2', source: 'web', created_at: isoMinutesAgo(1) }),
      makeActivity({ id: 'mcp-1', source: 'mcp', oauth_client_name: 'Gemini', created_at: isoMinutesAgo(2) }),
      makeActivity({ id: 'mcp-2', source: 'mcp', oauth_client_name: 'Gemini', created_at: isoMinutesAgo(3) }),
      makeActivity({ id: 'mcp-3', source: 'mcp', oauth_client_name: 'Claude', created_at: isoMinutesAgo(4) }),
      makeActivity({ id: 'mcp-4', source: 'mcp', oauth_client_name: '', created_at: isoMinutesAgo(5) }),
    ]);
    assert.equal(feed.length, 4);
    assert.equal(feed[0].kind, 'group');
    assert.equal(feed[0].count, 2);
    assert.equal(feed[0].source, 'web');
    assert.equal(formatActivityAgentLabel(feed[0]), null);
    assert.equal(feed[1].kind, 'group');
    assert.equal(feed[1].count, 2);
    assert.equal(feed[1].source, 'mcp');
    assert.equal(feed[1].oauth_client_name, 'Gemini');
    assert.equal(formatActivityAgentLabel(feed[1]), 'via Gemini');
    assert.equal(feed[2].kind, 'single');
    assert.equal(formatActivityAgentLabel(feed[2].item), 'via Claude');
    assert.equal(feed[3].kind, 'single');
    assert.equal(formatActivityAgentLabel(feed[3].item), 'via AI');
    assert.equal(formatActivityAgentLabel({ source: 'web', oauth_client_name: 'Gemini' }), null);
    assert.equal(formatActivityAgentLabel({}), null);
  });

  it('formats concise summaries for all groupable expense, refund, and comment buckets', () => {
    const cases: Array<{
      entity_type: string;
      action: string;
      expectedSummary: string;
    }> = [
      { entity_type: 'expense', action: 'created', expectedSummary: 'Nathan Perkins added 2 expenses' },
      { entity_type: 'expense', action: 'edited', expectedSummary: 'Nathan Perkins edited 2 expenses' },
      { entity_type: 'expense', action: 'deleted', expectedSummary: 'Nathan Perkins deleted 2 expenses' },
      { entity_type: 'expense', action: 'restored', expectedSummary: 'Nathan Perkins restored 2 expenses' },
      { entity_type: 'expense', action: 'refund_created', expectedSummary: 'Nathan Perkins added 2 refunds' },
      { entity_type: 'expense', action: 'refund_updated', expectedSummary: 'Nathan Perkins updated 2 refunds' },
      { entity_type: 'expense', action: 'refund_deleted', expectedSummary: 'Nathan Perkins deleted 2 refunds' },
      { entity_type: 'expense', action: 'refund_restored', expectedSummary: 'Nathan Perkins restored 2 refunds' },
      { entity_type: 'expense', action: 'refund_converted', expectedSummary: 'Nathan Perkins converted 2 expenses to refunds' },
      { entity_type: 'expense', action: 'comment', expectedSummary: 'Nathan Perkins commented on 2 expenses' },
    ];

    for (const testCase of cases) {
      const feed = groupActivities([
        makeActivity({ id: `${testCase.action}-1`, ...testCase, created_at: isoMinutesAgo(0) }),
        makeActivity({ id: `${testCase.action}-2`, ...testCase, created_at: isoMinutesAgo(1) }),
      ]);
      assert.equal(feed.length, 1);
      assert.equal(feed[0].kind, 'group');
      assert.equal(formatActivityGroupSummary(feed[0]), testCase.expectedSummary);
    }
  });

  it('keeps refund_converted distinct from refund_created and checks badge/label metadata', () => {
    assert.equal(actionBadgeClass('refund_converted'), 'badge-accent');

    const groupedRefund = groupActivities([
      makeActivity({
        id: 'rc-1',
        entity_type: 'refund',
        action: 'refund_converted',
        created_at: isoMinutesAgo(0),
      }),
      makeActivity({
        id: 'rc-2',
        entity_type: 'expense',
        action: 'refund_converted',
        created_at: isoMinutesAgo(1),
      }),
      makeActivity({
        id: 'cr-1',
        entity_type: 'expense',
        action: 'refund_created',
        created_at: isoMinutesAgo(2),
      }),
    ]);

    assert.equal(groupedRefund.length, 2);
    assert.equal(groupedRefund[0].kind, 'group');
    assert.equal(groupedRefund[0].action_bucket, 'refund_converted');
    assert.equal(groupedRefund[0].action_label, 'refund converted');
    assert.equal(groupedRefund[0].badge_class, 'badge-accent');
    assert.equal(groupedRefund[1].kind, 'single');
    assert.equal(groupedRefund[1].item.action, 'refund_created');
  });

  it('groups pure recurring_created bursts and preserves MCP provenance', () => {
    const items = [0, 1, 2, 3].map((idx) =>
      makeActivity({
        id: `rc-${idx}`,
        entity_type: 'recurring',
        entity_id: `rule-${idx}`,
        action: 'recurring_created',
        source: 'mcp',
        oauth_client_name: 'Gemini',
        created_at: isoMinutesAgo(idx * 0.25),
      }),
    );

    const feed = groupActivities(items);
    assert.equal(feed.length, 1);
    const entry = feed[0];
    assert.equal(entry.kind, 'group');
    assert.equal(entry.action_bucket, 'recurring_created');
    assert.equal(entry.action_label, 'recurring created');
    assert.equal(entry.badge_class, 'badge-ok');
    assert.equal(entry.count, 4);
    assert.equal(entry.source, 'mcp');
    assert.equal(entry.oauth_client_name, 'Gemini');
    assert.equal(formatActivityAgentLabel(entry), 'via Gemini');
    assert.equal(formatActivityGroupSummary(entry), 'Nathan Perkins created 4 recurring bills');
  });

  it('groups pure recurring_linked bursts mixing expense and recurring rows with accurate counts', () => {
    const items = [
      makeActivity({
        id: 'rl-bulk',
        entity_type: 'recurring',
        entity_id: 'rule-apple',
        action: 'recurring_linked',
        after_json: JSON.stringify({ recurring_rule_id: 'rule-apple', count: 2 }),
        created_at: isoMinutesAgo(0),
      }),
      makeActivity({
        id: 'rl-single',
        entity_type: 'expense',
        entity_id: 'exp-spotify',
        action: 'recurring_linked',
        after_json: JSON.stringify({ expense_id: 'exp-spotify', recurring_rule_id: 'rule-spotify' }),
        created_at: isoMinutesAgo(0.5),
      }),
    ];

    const feed = groupActivities(items);
    assert.equal(feed.length, 1);
    const entry = feed[0];
    assert.equal(entry.kind, 'group');
    assert.equal(entry.action_bucket, 'recurring_linked');
    assert.equal(entry.action_label, 'recurring linked');
    assert.equal(entry.badge_class, 'badge-ok');
    assert.equal(entry.count, 2);
    assert.equal(
      formatActivityGroupSummary(entry),
      'Nathan Perkins linked 3 expenses to recurring bills',
    );

    // Falls back without miscounting when a bulk row lacks a valid count.
    const unknownCountFeed = groupActivities([
      makeActivity({
        id: 'rl-bulk-missing',
        entity_type: 'recurring',
        entity_id: 'rule-a',
        action: 'recurring_linked',
        after_json: '{}',
        created_at: isoMinutesAgo(0),
      }),
      makeActivity({
        id: 'rl-single-2',
        entity_type: 'expense',
        entity_id: 'exp-b',
        action: 'recurring_linked',
        created_at: isoMinutesAgo(0.5),
      }),
    ]);
    assert.equal(unknownCountFeed.length, 1);
    assert.equal(unknownCountFeed[0].kind, 'group');
    assert.equal(
      formatActivityGroupSummary(unknownCountFeed[0]),
      'Nathan Perkins linked expenses to recurring bills',
    );
  });

  it('coalesces interleaved recurring_created and recurring_linked bursts into a single card', () => {
    const items: GroupableActivity[] = [];
    for (let i = 4; i >= 1; i -= 1) {
      items.push(
        makeActivity({
          id: `link-${i}`,
          entity_type: 'expense',
          entity_id: `exp-${i}`,
          action: 'recurring_linked',
          source: 'mcp',
          oauth_client_name: 'Gemini',
          created_at: isoMinutesAgo((4 - i) * 0.2),
        }),
        makeActivity({
          id: `create-${i}`,
          entity_type: 'recurring',
          entity_id: `rule-${i}`,
          action: 'recurring_created',
          source: 'mcp',
          oauth_client_name: 'Gemini',
          created_at: isoMinutesAgo((4 - i) * 0.2),
        }),
      );
    }

    const feed = groupActivities(items);
    assert.equal(feed.length, 1);
    const entry = feed[0];
    assert.equal(entry.kind, 'group');
    assert.equal(entry.action_bucket, 'recurring_created_and_linked');
    assert.equal(entry.action_label, 'recurring');
    assert.equal(entry.badge_class, 'badge-ok');
    assert.equal(entry.count, 8);
    assert.equal(entry.source, 'mcp');
    assert.equal(entry.oauth_client_name, 'Gemini');
    assert.equal(formatActivityAgentLabel(entry), 'via Gemini');
    assert.equal(
      formatActivityGroupSummary(entry),
      'Nathan Perkins created 4 recurring bills and linked 4 expenses',
    );

    // Mixed singular created + bulk linked (count: 3)
    const mixedFeed = groupActivities([
      makeActivity({
        id: 'mix-link',
        entity_type: 'recurring',
        entity_id: 'rule-cloud',
        action: 'recurring_linked',
        after_json: JSON.stringify({ count: 3 }),
        created_at: isoMinutesAgo(0),
      }),
      makeActivity({
        id: 'mix-create',
        entity_type: 'recurring',
        entity_id: 'rule-cloud',
        action: 'recurring_created',
        created_at: isoMinutesAgo(0),
      }),
    ]);
    assert.equal(mixedFeed.length, 1);
    assert.equal(mixedFeed[0].kind, 'group');
    assert.equal(mixedFeed[0].action_bucket, 'recurring_created_and_linked');
    assert.equal(
      formatActivityGroupSummary(mixedFeed[0]),
      'Nathan Perkins created 1 recurring bill and linked 3 expenses',
    );

    // Fallback when items omitted
    assert.equal(
      formatActivityGroupSummary({
        actor_name: 'Nathan Perkins',
        action_bucket: 'recurring_created_and_linked',
        count: 4,
      }),
      'Nathan Perkins created and linked 4 recurring items',
    );
  });

  it('groups recurring_updated, recurring_stopped, recurring_unlinked, and recurring_skipped with matching badges', () => {
    const cases: Array<{
      items: GroupableActivity[];
      expectedBucket: string;
      expectedLabel: string;
      expectedBadge: string;
      expectedSummary: string;
    }> = [
      {
        items: [
          makeActivity({ id: 'ru-1', entity_type: 'recurring', action: 'recurring_updated', created_at: isoMinutesAgo(0) }),
          makeActivity({ id: 'ru-2', entity_type: 'recurring', action: 'recurring_updated', created_at: isoMinutesAgo(1) }),
        ],
        expectedBucket: 'recurring_updated',
        expectedLabel: 'recurring updated',
        expectedBadge: 'badge-warn',
        expectedSummary: 'Nathan Perkins updated 2 recurring bills',
      },
      {
        items: [
          makeActivity({ id: 'rs-1', entity_type: 'recurring', action: 'recurring_stopped', created_at: isoMinutesAgo(0) }),
          makeActivity({ id: 'rs-2', entity_type: 'recurring', action: 'recurring_stopped', created_at: isoMinutesAgo(1) }),
        ],
        expectedBucket: 'recurring_stopped',
        expectedLabel: 'recurring stopped',
        expectedBadge: 'badge-danger',
        expectedSummary: 'Nathan Perkins stopped 2 recurring bills',
      },
      {
        items: [
          makeActivity({
            id: 'rul-1',
            entity_type: 'recurring',
            action: 'recurring_unlinked',
            after_json: JSON.stringify({ count: 2 }),
            created_at: isoMinutesAgo(0),
          }),
          makeActivity({
            id: 'rul-2',
            entity_type: 'expense',
            action: 'recurring_unlinked',
            created_at: isoMinutesAgo(1),
          }),
        ],
        expectedBucket: 'recurring_unlinked',
        expectedLabel: 'recurring unlinked',
        expectedBadge: 'badge-warn',
        expectedSummary: 'Nathan Perkins unlinked 3 expenses from recurring bills',
      },
      {
        items: [
          makeActivity({ id: 'rsk-1', entity_type: 'recurring', action: 'recurring_skipped', created_at: isoMinutesAgo(0) }),
          makeActivity({ id: 'rsk-2', entity_type: 'recurring', action: 'recurring_skipped', created_at: isoMinutesAgo(1) }),
        ],
        expectedBucket: 'recurring_skipped',
        expectedLabel: 'recurring skipped',
        expectedBadge: 'badge-warn',
        expectedSummary: 'Nathan Perkins skipped 2 recurring bills',
      },
    ];

    for (const tc of cases) {
      const feed = groupActivities(tc.items);
      assert.equal(feed.length, 1);
      const entry = feed[0];
      assert.equal(entry.kind, 'group');
      assert.equal(entry.action_bucket, tc.expectedBucket);
      assert.equal(entry.action_label, tc.expectedLabel);
      assert.equal(entry.badge_class, tc.expectedBadge);
      assert.equal(formatActivityGroupSummary(entry), tc.expectedSummary);
    }
  });

  it('keeps recurring bursts separated when source or oauth_client_name differs', () => {
    const feed = groupActivities([
      makeActivity({
        id: 'rec-mcp-link',
        entity_type: 'expense',
        action: 'recurring_linked',
        source: 'mcp',
        oauth_client_name: 'Gemini',
        created_at: isoMinutesAgo(0),
      }),
      makeActivity({
        id: 'rec-mcp-create',
        entity_type: 'recurring',
        action: 'recurring_created',
        source: 'mcp',
        oauth_client_name: 'Gemini',
        created_at: isoMinutesAgo(0.1),
      }),
      makeActivity({
        id: 'rec-web-link',
        entity_type: 'expense',
        action: 'recurring_linked',
        source: 'web',
        created_at: isoMinutesAgo(0.2),
      }),
      makeActivity({
        id: 'rec-web-create',
        entity_type: 'recurring',
        action: 'recurring_created',
        source: 'web',
        created_at: isoMinutesAgo(0.3),
      }),
      makeActivity({
        id: 'rec-mcp-anon-1',
        entity_type: 'recurring',
        action: 'recurring_created',
        source: 'mcp',
        oauth_client_name: '',
        created_at: isoMinutesAgo(0.4),
      }),
      makeActivity({
        id: 'rec-mcp-anon-2',
        entity_type: 'recurring',
        action: 'recurring_created',
        source: 'mcp',
        oauth_client_name: '',
        created_at: isoMinutesAgo(0.5),
      }),
    ]);

    assert.equal(feed.length, 3);
    assert.equal(feed[0].kind, 'group');
    assert.equal(feed[0].action_bucket, 'recurring_created_and_linked');
    assert.equal(formatActivityAgentLabel(feed[0]), 'via Gemini');
    assert.equal(feed[1].kind, 'group');
    assert.equal(feed[1].action_bucket, 'recurring_created_and_linked');
    assert.equal(formatActivityAgentLabel(feed[1]), null);
    assert.equal(feed[2].kind, 'group');
    assert.equal(feed[2].action_bucket, 'recurring_created');
    assert.equal(formatActivityAgentLabel(feed[2]), 'via AI');
  });
});
