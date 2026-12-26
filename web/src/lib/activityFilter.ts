import type { ActivityLogDTO, GroupMemberDTO } from '../api/client.ts';
import { getEventYearMonth } from './dates.ts';

export type ActivityEventCategory =
  | 'expenses'
  | 'refunds'
  | 'settlements'
  | 'recurring'
  | 'imports'
  | 'group'
  | 'comments'
  | 'other';

export type ActivityCategory = 'all' | ActivityEventCategory;

export interface ActivityCategoryOption {
  value: ActivityCategory;
  label: string;
}

export const ACTIVITY_CATEGORY_OPTIONS: readonly ActivityCategoryOption[] = [
  { value: 'all', label: 'All' },
  { value: 'expenses', label: 'Expenses' },
  { value: 'refunds', label: 'Refunds' },
  { value: 'settlements', label: 'Settlements' },
  { value: 'recurring', label: 'Recurring rules' },
  { value: 'imports', label: 'Imports' },
  { value: 'group', label: 'Group & members' },
  { value: 'comments', label: 'Comments' },
] as const;

export type ActivitySourceFilter = 'all' | 'web' | 'mcp';

export interface ActivitySourceOption {
  value: ActivitySourceFilter;
  label: string;
}

export const ACTIVITY_SOURCE_OPTIONS: readonly ActivitySourceOption[] = [
  { value: 'all', label: 'All' },
  { value: 'web', label: 'Manual' },
  { value: 'mcp', label: 'AI' },
] as const;

export interface ActivityFilterState {
  query: string;
  category: ActivityCategory;
  actorId: string;
  month: string;
  source: ActivitySourceFilter;
}

export const DEFAULT_ACTIVITY_FILTERS: ActivityFilterState = {
  query: '',
  category: 'all',
  actorId: 'all',
  month: 'all',
  source: 'all',
};

export interface ActivityMemberOption {
  id: string;
  name: string;
  isHistorical: boolean;
}

const GROUP_ACTIONS = new Set([
  'group_updated',
  'default_split_updated',
  'invite_created',
  'member_joined',
  'member_merged',
]);

const EXPENSE_ACTIONS = new Set([
  'created',
  'edited',
  'bulk_edited',
  'deleted',
  'restored',
  'replaced',
]);

const SAFE_SEARCH_DETAIL_KEYS = [
  'payee',
  'description',
  'note',
  'category',
  'changes_summary',
  'filename_hint',
  'source',
  'method',
  'from_name',
  'to_name',
  'paid_by_name',
  'received_by_name',
  'stub_name',
  'target_name',
  'name',
  'adjustment_detail',
  'recurring_rule_title',
] as const;

const SAFE_SEARCH_ARRAY_KEYS = [
  'tags',
  'tags_add',
  'tags_remove',
  'tags_replace',
  'metadata_remove',
  'categories',
] as const;

export function getActivityCategory(
  activity: Pick<ActivityLogDTO, 'action' | 'entity_type'>,
): ActivityEventCategory {
  const action = activity.action.trim().toLowerCase();
  const entityType = activity.entity_type.trim().toLowerCase();

  if (action === 'comment') {
    return 'comments';
  }
  if (entityType === 'refund' || action.startsWith('refund_')) {
    return 'refunds';
  }
  if (entityType === 'recurring' || action.startsWith('recurring_')) {
    return 'recurring';
  }
  if (entityType === 'settlement' || action === 'settled') {
    return 'settlements';
  }
  if (entityType === 'import_batch' || action === 'imported') {
    return 'imports';
  }
  if (entityType === 'group' || GROUP_ACTIONS.has(action)) {
    return 'group';
  }
  if (entityType === 'expense' || EXPENSE_ACTIONS.has(action)) {
    return 'expenses';
  }
  return 'other';
}

export function getActivityCategoryOptions(
  activities: readonly Pick<ActivityLogDTO, 'action' | 'entity_type'>[],
): ActivityCategoryOption[] {
  const hasOther = activities.some((a) => getActivityCategory(a) === 'other');
  if (!hasOther) {
    return [...ACTIVITY_CATEGORY_OPTIONS];
  }
  return [...ACTIVITY_CATEGORY_OPTIONS, { value: 'other', label: 'Other' }];
}

export function hasActiveActivityFilters(filters: ActivityFilterState): boolean {
  return (
    filters.query.trim() !== '' ||
    filters.category !== 'all' ||
    filters.actorId !== 'all' ||
    filters.month !== 'all' ||
    filters.source !== 'all'
  );
}

export function getActivityMemberOptions(
  activities: readonly Pick<ActivityLogDTO, 'actor_user_id' | 'actor_name'>[],
  members: readonly Pick<GroupMemberDTO, 'id' | 'name'>[],
): ActivityMemberOption[] {
  const byId = new Map<string, ActivityMemberOption>();

  for (const m of members) {
    const id = m.id.trim();
    if (!id) {
      continue;
    }
    byId.set(id, {
      id,
      name: m.name.trim() || id,
      isHistorical: false,
    });
  }

  for (const a of activities) {
    const id = a.actor_user_id.trim();
    if (!id || byId.has(id)) {
      continue;
    }
    byId.set(id, {
      id,
      name: a.actor_name.trim() || id,
      isHistorical: true,
    });
  }

  return Array.from(byId.values()).sort((a, b) =>
    a.name.localeCompare(b.name, undefined, { sensitivity: 'base' }),
  );
}

export function getActivityMonthOptions(
  activities: readonly Pick<ActivityLogDTO, 'created_at'>[],
): string[] {
  const months = new Set<string>();
  for (const a of activities) {
    const ym = getEventYearMonth(a.created_at);
    if (ym) {
      months.add(ym);
    }
  }
  return Array.from(months).sort((a, b) => b.localeCompare(a));
}

export interface IndexedActivity {
  activity: ActivityLogDTO;
  category: ActivityEventCategory;
  yearMonth: string;
  actorId: string;
  searchText: string;
}

function appendSafeJsonSearchParts(
  rawJson: string | undefined,
  parts: string[],
): void {
  if (!rawJson || !rawJson.trim()) {
    return;
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(rawJson);
  } catch {
    return;
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    return;
  }
  const rec = parsed as Record<string, unknown>;

  for (const key of SAFE_SEARCH_DETAIL_KEYS) {
    const val = rec[key];
    if (typeof val === 'string' && val.trim()) {
      parts.push(val.toLowerCase());
    }
  }

  for (const key of SAFE_SEARCH_ARRAY_KEYS) {
    const val = rec[key];
    if (Array.isArray(val)) {
      for (const item of val) {
        if (typeof item === 'string' && item.trim()) {
          parts.push(item.toLowerCase());
        }
      }
    }
  }
}

function buildActivitySearchText(
  activity: Pick<
    ActivityLogDTO,
    'summary' | 'actor_name' | 'action' | 'before_json' | 'after_json'
  > & { oauth_client_name?: string | null },
): string {
  const parts: string[] = [];
  if (activity.summary) {
    parts.push(activity.summary.toLowerCase());
  }
  if (activity.actor_name) {
    parts.push(activity.actor_name.toLowerCase());
  }
  if (activity.action) {
    parts.push(activity.action.replaceAll('_', ' ').toLowerCase());
  }
  if (activity.oauth_client_name && activity.oauth_client_name.trim()) {
    parts.push(activity.oauth_client_name.trim().toLowerCase());
  }
  appendSafeJsonSearchParts(activity.after_json, parts);
  appendSafeJsonSearchParts(activity.before_json, parts);
  return parts.join('\n');
}

export function buildActivityFilterIndex(
  activities: readonly ActivityLogDTO[],
): IndexedActivity[] {
  return activities.map((activity) => ({
    activity,
    category: getActivityCategory(activity),
    yearMonth: getEventYearMonth(activity.created_at),
    actorId: activity.actor_user_id.trim(),
    searchText: buildActivitySearchText(activity),
  }));
}

export function filterIndexedActivities(
  indexed: readonly IndexedActivity[],
  filters: ActivityFilterState,
): ActivityLogDTO[] {
  const needle = filters.query.trim().toLowerCase();
  const hasCategory = filters.category !== 'all';
  const hasActor = filters.actorId !== 'all';
  const targetActorId = filters.actorId.trim();
  const hasMonth = filters.month !== 'all';
  const hasSource = filters.source !== 'all';

  if (!needle && !hasCategory && !hasActor && !hasMonth && !hasSource) {
    return indexed.map((entry) => entry.activity);
  }

  const out: ActivityLogDTO[] = [];
  for (const entry of indexed) {
    if (hasCategory && entry.category !== filters.category) {
      continue;
    }
    if (hasActor && entry.actorId !== targetActorId) {
      continue;
    }
    if (hasMonth && entry.yearMonth !== filters.month) {
      continue;
    }
    if (hasSource) {
      const rawSource = (entry.activity.source ?? '').trim().toLowerCase();
      if (filters.source === 'mcp' && rawSource !== 'mcp') {
        continue;
      }
      if (filters.source === 'web' && rawSource !== 'web' && rawSource !== '') {
        continue;
      }
    }
    if (needle && !entry.searchText.includes(needle)) {
      continue;
    }
    out.push(entry.activity);
  }
  return out;
}

export function matchesActivitySearch(
  activity: Pick<
    ActivityLogDTO,
    'summary' | 'actor_name' | 'action' | 'before_json' | 'after_json'
  > & { oauth_client_name?: string | null },
  rawQuery: string,
): boolean {
  const needle = rawQuery.trim().toLowerCase();
  if (!needle) {
    return true;
  }
  return buildActivitySearchText(activity).includes(needle);
}

export function filterActivities(
  activities: readonly ActivityLogDTO[],
  filters: ActivityFilterState,
): ActivityLogDTO[] {
  return filterIndexedActivities(buildActivityFilterIndex(activities), filters);
}
