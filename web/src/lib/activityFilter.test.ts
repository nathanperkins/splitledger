import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import type { ActivityLogDTO } from '../api/client.ts';
import {
  DEFAULT_ACTIVITY_FILTERS,
  filterActivities,
  hasActiveActivityFilters,
  matchesActivitySearch,
} from './activityFilter.ts';

function makeActivity(overrides: Partial<ActivityLogDTO> & { id: string }): ActivityLogDTO {
  return {
    group_id: 'grp-1',
    entity_type: 'expense',
    entity_id: `exp-${overrides.id}`,
    action: 'created',
    actor_user_id: 'user-alex',
    actor_name: 'Alex',
    summary: `Alex added Item ${overrides.id}`,
    can_restore: false,
    created_at: '2026-12-20T18:00:00.000Z',
    ...overrides,
  };
}

describe('activityFilter source filtering', () => {
  const items: ActivityLogDTO[] = [
    makeActivity({ id: 'web-1', source: 'web' }),
    makeActivity({ id: 'legacy-1' }),
    makeActivity({ id: 'mcp-1', source: 'mcp', oauth_client_name: 'Gemini' }),
    makeActivity({ id: 'mcp-2', source: 'mcp' }),
    makeActivity({ id: 'other-1', source: 'other' }),
  ];

  it('treats source=all as unfiltered and detects active source filter', () => {
    assert.equal(hasActiveActivityFilters(DEFAULT_ACTIVITY_FILTERS), false);
    assert.equal(hasActiveActivityFilters({ ...DEFAULT_ACTIVITY_FILTERS, source: 'mcp' }), true);
    assert.equal(filterActivities(items, { ...DEFAULT_ACTIVITY_FILTERS, source: 'all' }).length, 5);
  });

  it('filters Manual (web + legacy) vs AI (mcp only) and excludes unknown sources', () => {
    const manual = filterActivities(items, {
      ...DEFAULT_ACTIVITY_FILTERS,
      source: 'web',
    });
    assert.deepEqual(
      manual.map((a) => a.id),
      ['web-1', 'legacy-1'],
    );

    const ai = filterActivities(items, {
      ...DEFAULT_ACTIVITY_FILTERS,
      source: 'mcp',
    });
    assert.deepEqual(
      ai.map((a) => a.id),
      ['mcp-1', 'mcp-2'],
    );
  });

  it('matches oauth_client_name in text search', () => {
    const found = filterActivities(items, {
      ...DEFAULT_ACTIVITY_FILTERS,
      query: 'gemini',
    });
    assert.deepEqual(
      found.map((a) => a.id),
      ['mcp-1'],
    );
    const [web1, , mcp1] = items;
    assert.ok(mcp1);
    assert.ok(web1);
    assert.equal(matchesActivitySearch(mcp1, 'gemini'), true);
    assert.equal(matchesActivitySearch(web1, 'gemini'), false);
  });
});
