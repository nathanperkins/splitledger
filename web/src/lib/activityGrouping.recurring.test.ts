import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import {
  type ActivityFeedEntry,
  type ActivityFeedGroupEntry,
  formatActivityAgentLabel,
  formatActivityGroupSummary,
  groupActivities,
  type GroupableActivity,
} from './activityGrouping.ts';
import { isoMinutesAgo, makeActivity } from './activityGroupingTestHelpers.ts';

function assertGroup(
  entry: ActivityFeedEntry | undefined,
): asserts entry is ActivityFeedGroupEntry {
  assert.ok(entry);
  assert.equal(entry.kind, 'group');
}

describe('activityGrouping (recurring)', () => {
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
    const [entry] = feed;
    assertGroup(entry);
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
        after_json: JSON.stringify({
          expense_id: 'exp-spotify',
          recurring_rule_id: 'rule-spotify',
        }),
        created_at: isoMinutesAgo(0.5),
      }),
    ];

    const feed = groupActivities(items);
    assert.equal(feed.length, 1);
    const [entry] = feed;
    assertGroup(entry);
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
    const [unknownEntry] = unknownCountFeed;
    assertGroup(unknownEntry);
    assert.equal(
      formatActivityGroupSummary(unknownEntry),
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
    const [entry] = feed;
    assertGroup(entry);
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
    const [mixedEntry] = mixedFeed;
    assertGroup(mixedEntry);
    assert.equal(mixedEntry.action_bucket, 'recurring_created_and_linked');
    assert.equal(
      formatActivityGroupSummary(mixedEntry),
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
          makeActivity({
            id: 'ru-1',
            entity_type: 'recurring',
            action: 'recurring_updated',
            created_at: isoMinutesAgo(0),
          }),
          makeActivity({
            id: 'ru-2',
            entity_type: 'recurring',
            action: 'recurring_updated',
            created_at: isoMinutesAgo(1),
          }),
        ],
        expectedBucket: 'recurring_updated',
        expectedLabel: 'recurring updated',
        expectedBadge: 'badge-warn',
        expectedSummary: 'Nathan Perkins updated 2 recurring bills',
      },
      {
        items: [
          makeActivity({
            id: 'rs-1',
            entity_type: 'recurring',
            action: 'recurring_stopped',
            created_at: isoMinutesAgo(0),
          }),
          makeActivity({
            id: 'rs-2',
            entity_type: 'recurring',
            action: 'recurring_stopped',
            created_at: isoMinutesAgo(1),
          }),
        ],
        expectedBucket: 'recurring_stopped',
        expectedLabel: 'recurring stopped',
        expectedBadge: 'badge-danger',
        expectedSummary: 'Nathan Perkins stopped 2 recurring bills',
      },
      {
        items: [
          makeActivity({
            id: 'rr-1',
            entity_type: 'recurring',
            action: 'recurring_resumed',
            created_at: isoMinutesAgo(0),
          }),
          makeActivity({
            id: 'rr-2',
            entity_type: 'recurring',
            action: 'recurring_resumed',
            created_at: isoMinutesAgo(1),
          }),
        ],
        expectedBucket: 'recurring_resumed',
        expectedLabel: 'recurring resumed',
        expectedBadge: 'badge-ok',
        expectedSummary: 'Nathan Perkins resumed 2 recurring bills',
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
          makeActivity({
            id: 'rsk-1',
            entity_type: 'recurring',
            action: 'recurring_skipped',
            created_at: isoMinutesAgo(0),
          }),
          makeActivity({
            id: 'rsk-2',
            entity_type: 'recurring',
            action: 'recurring_skipped',
            created_at: isoMinutesAgo(1),
          }),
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
      const [entry] = feed;
      assertGroup(entry);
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
    const [f0, f1, f2] = feed;
    assertGroup(f0);
    assert.equal(f0.action_bucket, 'recurring_created_and_linked');
    assert.equal(formatActivityAgentLabel(f0), 'via Gemini');
    assertGroup(f1);
    assert.equal(f1.action_bucket, 'recurring_created_and_linked');
    assert.equal(formatActivityAgentLabel(f1), null);
    assertGroup(f2);
    assert.equal(f2.action_bucket, 'recurring_created');
    assert.equal(formatActivityAgentLabel(f2), 'via AI');
  });
});
