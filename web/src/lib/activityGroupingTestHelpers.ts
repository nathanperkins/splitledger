import { type GroupableActivity } from './activityGrouping.ts';

const BASE_TIME = Date.parse('2026-12-20T18:00:00.000Z');

export function isoMinutesAgo(minutesAgo: number): string {
  return new Date(BASE_TIME - minutesAgo * 60 * 1000).toISOString();
}

export function makeActivity(
  overrides: Partial<GroupableActivity> & { id: string },
): GroupableActivity {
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
