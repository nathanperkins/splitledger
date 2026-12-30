import type { ActivityLogDTO } from '../api/client.ts';
import { getEventYearMonth } from './dates.ts';
import { buildExpenseDiffLines } from './expenseDiff.ts';

export const ACTIVITY_GROUP_MAX_GAP_MS = 5 * 60 * 1000;
export const ACTIVITY_GROUP_MAX_SPAN_MS = 10 * 60 * 1000;

export type ActivityGroupActionBucket =
  | 'expense_created'
  | 'expense_edited'
  | 'expense_deleted'
  | 'expense_restored'
  | 'refund_created'
  | 'refund_updated'
  | 'refund_deleted'
  | 'refund_restored'
  | 'refund_converted'
  | 'comment_created'
  | 'recurring_created'
  | 'recurring_linked'
  | 'recurring_created_and_linked'
  | 'recurring_updated'
  | 'recurring_stopped'
  | 'recurring_unlinked'
  | 'recurring_skipped'
  | 'group_categories_updated';

/**
 * Activity item shape accepted by the grouper. Optional `source` and
 * `oauth_client_name` fields keep manual vs. AI agent edits cleanly separated.
 */
export type GroupableActivity = ActivityLogDTO & {
  source?: string | null;
  oauth_client_name?: string | null;
};

export interface ActivityFeedSingleEntry {
  kind: 'single';
  key: string;
  item: ActivityLogDTO;
}

export interface ActivityFeedGroupEntry {
  kind: 'group';
  key: string;
  group_id: string;
  actor_user_id: string;
  actor_name: string;
  source?: string;
  oauth_client_name?: string;
  action_bucket: ActivityGroupActionBucket;
  action_label: string;
  badge_class: string;
  count: number;
  newest_created_at: string;
  oldest_created_at: string;
  shared_highlight?: string;
  items: ActivityLogDTO[];
}

export type ActivityFeedEntry = ActivityFeedSingleEntry | ActivityFeedGroupEntry;

export interface GroupActivitiesOptions {
  members?: ReadonlyMap<string, string> | Readonly<Record<string, string>>;
  groupCurrency?: string;
  getYearMonth?: (createdAt: string) => string;
}

interface ActionBucketMeta {
  label: string;
  badgeClass: string;
  verb: string;
  nounPlural: string;
}

const ACTION_BUCKET_META: Readonly<Record<ActivityGroupActionBucket, ActionBucketMeta>> = {
  expense_created: {
    label: 'created',
    badgeClass: '',
    verb: 'added',
    nounPlural: 'expenses',
  },
  expense_edited: {
    label: 'edited',
    badgeClass: 'badge-warn',
    verb: 'edited',
    nounPlural: 'expenses',
  },
  expense_deleted: {
    label: 'deleted',
    badgeClass: 'badge-danger',
    verb: 'deleted',
    nounPlural: 'expenses',
  },
  expense_restored: {
    label: 'restored',
    badgeClass: 'badge-ok',
    verb: 'restored',
    nounPlural: 'expenses',
  },
  refund_created: {
    label: 'refund created',
    badgeClass: 'badge-warn',
    verb: 'added',
    nounPlural: 'refunds',
  },
  refund_updated: {
    label: 'refund updated',
    badgeClass: 'badge-warn',
    verb: 'updated',
    nounPlural: 'refunds',
  },
  refund_deleted: {
    label: 'refund deleted',
    badgeClass: 'badge-danger',
    verb: 'deleted',
    nounPlural: 'refunds',
  },
  refund_restored: {
    label: 'refund restored',
    badgeClass: 'badge-ok',
    verb: 'restored',
    nounPlural: 'refunds',
  },
  refund_converted: {
    label: 'refund converted',
    badgeClass: 'badge-accent',
    verb: 'converted',
    nounPlural: 'expenses to refunds',
  },
  comment_created: {
    label: 'comment',
    badgeClass: '',
    verb: 'commented on',
    nounPlural: 'expenses',
  },
  recurring_created: {
    label: 'recurring created',
    badgeClass: 'badge-ok',
    verb: 'created',
    nounPlural: 'recurring bills',
  },
  recurring_linked: {
    label: 'recurring linked',
    badgeClass: 'badge-ok',
    verb: 'linked',
    nounPlural: 'recurring bill links',
  },
  recurring_created_and_linked: {
    label: 'recurring',
    badgeClass: 'badge-ok',
    verb: 'created and linked',
    nounPlural: 'recurring items',
  },
  recurring_updated: {
    label: 'recurring updated',
    badgeClass: 'badge-warn',
    verb: 'updated',
    nounPlural: 'recurring bills',
  },
  recurring_stopped: {
    label: 'recurring stopped',
    badgeClass: 'badge-danger',
    verb: 'stopped',
    nounPlural: 'recurring bills',
  },
  recurring_unlinked: {
    label: 'recurring unlinked',
    badgeClass: 'badge-warn',
    verb: 'unlinked',
    nounPlural: 'recurring bill unlinks',
  },
  recurring_skipped: {
    label: 'recurring skipped',
    badgeClass: 'badge-warn',
    verb: 'skipped',
    nounPlural: 'recurring bills',
  },
  group_categories_updated: {
    label: 'group updated',
    badgeClass: 'badge-warn',
    verb: 'updated categories',
    nounPlural: 'changes',
  },
};

export function actionBadgeClass(action: string): string {
  switch (action) {
    case 'deleted':
    case 'refund_deleted':
    case 'recurring_stopped':
      return 'badge-danger';
    case 'settled':
    case 'refund_confirmed':
    case 'refund_restored':
    case 'restored':
    case 'recurring_created':
    case 'recurring_linked':
    case 'member_joined':
      return 'badge-ok';
    case 'edited':
    case 'bulk_edited':
    case 'refund_created':
    case 'refund_updated':
    case 'recurring_skipped':
    case 'recurring_updated':
    case 'recurring_unlinked':
    case 'default_split_updated':
    case 'group_updated':
      return 'badge-warn';
    case 'invite_created':
    case 'member_merged':
    case 'imported':
    case 'refund_converted':
      return 'badge-accent';
    default:
      return '';
  }
}

export function getGroupableActionBucket(
  activity: Pick<ActivityLogDTO, 'entity_type' | 'action'> & {
    before_json?: string;
    after_json?: string;
  },
): ActivityGroupActionBucket | null {
  const entityType = activity.entity_type.trim().toLowerCase();
  const action = activity.action.trim().toLowerCase();

  if (entityType === 'expense') {
    switch (action) {
      case 'created':
        return 'expense_created';
      case 'edited':
        return 'expense_edited';
      case 'deleted':
        return 'expense_deleted';
      case 'restored':
        return 'expense_restored';
      case 'comment':
        return 'comment_created';
      case 'refund_created':
        return 'refund_created';
      case 'refund_updated':
        return 'refund_updated';
      case 'refund_deleted':
        return 'refund_deleted';
      case 'refund_restored':
        return 'refund_restored';
      case 'refund_converted':
        return 'refund_converted';
      case 'recurring_linked':
        return 'recurring_linked';
      case 'recurring_unlinked':
        return 'recurring_unlinked';
      default:
        return null;
    }
  }

  if (entityType === 'refund') {
    switch (action) {
      case 'refund_created':
      case 'created':
        return 'refund_created';
      case 'refund_updated':
      case 'updated':
      case 'edited':
        return 'refund_updated';
      case 'refund_deleted':
      case 'deleted':
        return 'refund_deleted';
      case 'refund_restored':
      case 'restored':
        return 'refund_restored';
      case 'refund_converted':
        return 'refund_converted';
      default:
        return null;
    }
  }

  if (entityType === 'recurring') {
    switch (action) {
      case 'recurring_created':
        return 'recurring_created';
      case 'recurring_linked':
        return 'recurring_linked';
      case 'recurring_updated':
        return 'recurring_updated';
      case 'recurring_stopped':
        return 'recurring_stopped';
      case 'recurring_unlinked':
        return 'recurring_unlinked';
      case 'recurring_skipped':
        return 'recurring_skipped';
      default:
        return null;
    }
  }

  if (entityType === 'group' && action === 'group_updated') {
    return isCategoriesOnlyGroupUpdate(activity) ? 'group_categories_updated' : null;
  }

  return null;
}

function isRecurringSetupBucket(bucket: ActivityGroupActionBucket): boolean {
  return (
    bucket === 'recurring_created' ||
    bucket === 'recurring_linked' ||
    bucket === 'recurring_created_and_linked'
  );
}

function getBurstCoalesceBucket(bucket: ActivityGroupActionBucket): string {
  // create_recurring_bills with link_expense_ids emits alternating
  // recurring_created and recurring_linked rows per bill; coalesce them into
  // one burst so they collapse into a single card.
  return isRecurringSetupBucket(bucket) ? 'recurring_setup' : bucket;
}

/**
 * Returns a compact provenance label (`via <ClientName>` or `via AI`) for
 * activity entries created by an AI agent over MCP/OAuth, or null otherwise.
 */
export function formatActivityAgentLabel(item: {
  source?: string | null;
  oauth_client_name?: string | null;
}): string | null {
  if ((item.source ?? '').trim().toLowerCase() !== 'mcp') {
    return null;
  }
  const clientName = (item.oauth_client_name ?? '').trim();
  return clientName ? `via ${clientName}` : 'via AI';
}

/**
 * Builds the grouping key for consecutive burst coalescing.
 * Includes `source` and `oauth_client_name` fields (Issue #225) so manual
 * vs. AI agent activity (and distinct OAuth clients) stay in separate groups.
 */
export function buildActivityGroupKey(
  item: GroupableActivity,
  actionBucket: ActivityGroupActionBucket,
  yearMonth: string,
): string {
  const source = (item.source ?? '').trim().toLowerCase();
  const clientName = (item.oauth_client_name ?? '').trim().toLowerCase();
  return [
    item.group_id.trim(),
    item.actor_user_id.trim(),
    getBurstCoalesceBucket(actionBucket),
    yearMonth,
    source,
    clientName,
  ].join('\0');
}

function countRecurringLinkExpenses(
  items: readonly ActivityLogDTO[],
  targetAction: 'recurring_linked' | 'recurring_unlinked',
): { rows: number; expenses: number | null } {
  let rows = 0;
  let expenses: number | null = 0;

  for (const item of items) {
    if (item.action.trim().toLowerCase() !== targetAction) {
      continue;
    }
    rows += 1;
    if (expenses === null) {
      continue;
    }
    const entityType = item.entity_type.trim().toLowerCase();
    if (entityType === 'expense') {
      expenses += 1;
      continue;
    }
    if (entityType === 'recurring') {
      const parsed = parseJsonObject(item.after_json);
      const count = parsed?.count;
      if (typeof count === 'number' && Number.isInteger(count) && count > 0) {
        expenses += count;
        continue;
      }
    }
    expenses = null;
  }

  return { rows, expenses };
}

export function formatActivityGroupSummary(
  entry: Pick<ActivityFeedGroupEntry, 'actor_name' | 'action_bucket' | 'count'> & {
    items?: readonly ActivityLogDTO[];
  },
): string {
  const actor = entry.actor_name.trim() || 'Member';
  if (entry.action_bucket === 'recurring_created_and_linked') {
    if (entry.items) {
      let created = 0;
      for (const item of entry.items) {
        if (item.action.trim().toLowerCase() === 'recurring_created') {
          created += 1;
        }
      }
      const linked = countRecurringLinkExpenses(entry.items, 'recurring_linked');
      if (created > 0 && linked.rows > 0) {
        const billWord = created === 1 ? 'bill' : 'bills';
        const linkedPart =
          linked.expenses !== null
            ? `${linked.expenses} ${linked.expenses === 1 ? 'expense' : 'expenses'}`
            : 'expenses';
        return `${actor} created ${created} recurring ${billWord} and linked ${linkedPart}`;
      }
    }
    return `${actor} created and linked ${entry.count} recurring items`;
  }
  if (entry.action_bucket === 'recurring_linked') {
    if (entry.items) {
      const linked = countRecurringLinkExpenses(entry.items, 'recurring_linked');
      if (linked.expenses !== null && linked.expenses > 0) {
        return `${actor} linked ${linked.expenses} ${linked.expenses === 1 ? 'expense' : 'expenses'} to recurring bills`;
      }
    }
    return `${actor} linked expenses to recurring bills`;
  }
  if (entry.action_bucket === 'recurring_unlinked') {
    if (entry.items) {
      const unlinked = countRecurringLinkExpenses(entry.items, 'recurring_unlinked');
      if (unlinked.expenses !== null && unlinked.expenses > 0) {
        return `${actor} unlinked ${unlinked.expenses} ${unlinked.expenses === 1 ? 'expense' : 'expenses'} from recurring bills`;
      }
    }
    return `${actor} unlinked expenses from recurring bills`;
  }
  if (entry.action_bucket === 'group_categories_updated') {
    return `${actor} updated group categories (${entry.count} changes)`;
  }
  const meta = ACTION_BUCKET_META[entry.action_bucket];
  return `${actor} ${meta.verb} ${entry.count} ${meta.nounPlural}`;
}

export function parseActivityTimestampMs(raw: string): number | null {
  const trimmed = raw.trim();
  if (!trimmed) {
    return null;
  }

  const temporal = (
    globalThis as {
      Temporal?: { Instant?: { from(input: string): { epochMilliseconds: number } } };
    }
  ).Temporal;
  if (temporal?.Instant) {
    try {
      const ms = temporal.Instant.from(trimmed).epochMilliseconds;
      return typeof ms === 'number' && Number.isFinite(ms) ? ms : null;
    } catch {
      return null;
    }
  }

  // Fallback without Temporal: reject calendar rollovers like 2026-02-30.
  const datePrefix = /^(\d{4})-(\d{2})-(\d{2})(?:[T\s]|$)/.exec(trimmed);
  if (datePrefix) {
    const year = Number(datePrefix[1]);
    const month = Number(datePrefix[2]);
    const day = Number(datePrefix[3]);
    if (month < 1 || month > 12 || day < 1 || day > 31) {
      return null;
    }
    const probe = new Date(Date.UTC(year, month - 1, day));
    if (
      probe.getUTCFullYear() !== year ||
      probe.getUTCMonth() !== month - 1 ||
      probe.getUTCDate() !== day
    ) {
      return null;
    }
  }

  const parsed = Date.parse(trimmed);
  return Number.isFinite(parsed) ? parsed : null;
}

function parseJsonObject(raw: string | undefined): Record<string, unknown> | null {
  if (!raw || !raw.trim()) {
    return null;
  }
  try {
    const parsed: unknown = JSON.parse(raw);
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as Record<string, unknown>;
    }
    return null;
  } catch {
    return null;
  }
}

function parseStringArray(raw: unknown): string[] | null {
  if (raw === undefined || raw === null) return [];
  if (!Array.isArray(raw) || raw.some((item) => typeof item !== 'string')) return null;
  return raw as string[];
}

function parseStringEntries(raw: unknown): Array<[string, string]> | null {
  if (raw === undefined || raw === null) return [];
  if (typeof raw !== 'object' || Array.isArray(raw)) return null;
  const entries = Object.entries(raw);
  if (entries.some(([, value]) => typeof value !== 'string')) return null;
  return entries as Array<[string, string]>;
}

const GROUP_AUDIT_KEY_RE = /^(?:name|icon|simplify_debts|currency|categories|category_icons)$/;

function isCategoriesOnlyGroupUpdate(
  activity: Pick<ActivityLogDTO, 'before_json' | 'after_json'>,
): boolean {
  const before = parseJsonObject(activity.before_json);
  const after = parseJsonObject(activity.after_json);
  if (!before || !after) return false;
  const curA = before.currency;
  const curB = after.currency;
  if (
    typeof before.name !== 'string' ||
    before.name !== after.name ||
    typeof before.icon !== 'string' ||
    before.icon !== after.icon ||
    typeof before.simplify_debts !== 'boolean' ||
    before.simplify_debts !== after.simplify_debts ||
    !(curA === undefined || curA === null || typeof curA === 'string') ||
    !(curB === undefined || curB === null || typeof curB === 'string') ||
    (curA ?? '') !== (curB ?? '')
  ) {
    return false;
  }
  for (const key of new Set([...Object.keys(before), ...Object.keys(after)])) {
    if (GROUP_AUDIT_KEY_RE.test(key)) continue;
    if (
      Object.hasOwn(before, key) !== Object.hasOwn(after, key) ||
      JSON.stringify(before[key]) !== JSON.stringify(after[key])
    ) {
      return false;
    }
  }
  const beforeCats = parseStringArray(before.categories);
  const afterCats = parseStringArray(after.categories);
  const beforeIcons = parseStringEntries(before.category_icons);
  const afterIcons = parseStringEntries(after.category_icons);
  if (!beforeCats || !afterCats || !beforeIcons || !afterIcons) return false;
  const catsSame =
    beforeCats.length === afterCats.length &&
    beforeCats.every((val, idx) => val === afterCats[idx]);
  const afterIconMap = new Map(afterIcons);
  const iconsSame =
    beforeIcons.length === afterIconMap.size &&
    beforeIcons.every(([key, val]) => afterIconMap.get(key) === val);
  return !catsSame || !iconsSame;
}

function computeSharedHighlight(
  items: readonly ActivityLogDTO[],
  actionBucket: ActivityGroupActionBucket,
  options: GroupActivitiesOptions,
): string | undefined {
  if (items.length < 2 || actionBucket !== 'expense_edited') {
    return undefined;
  }

  // Intentionally omit `headline` so amount/FX changes already shown in the
  // headline stay in `lines` and prevent misleading single-field highlights.
  const diffOptions = {
    members: options.members,
    groupCurrency: options.groupCurrency,
  };

  const firstItem = items[0];
  if (!firstItem) {
    return undefined;
  }
  const firstLines = buildExpenseDiffLines(
    firstItem.before_json,
    firstItem.after_json,
    diffOptions,
  );
  const firstLine = firstLines[0];
  if (firstLines.length !== 1 || !firstLine) {
    return undefined;
  }

  const targetKey = firstLine.key;
  const firstValue = firstLine.value;
  const firstText = firstLine.text;

  if (targetKey === 'category') {
    const firstAfter = parseJsonObject(firstItem.after_json);
    const targetCategory =
      typeof firstAfter?.category === 'string' ? firstAfter.category.trim() : '';

    for (let i = 1; i < items.length; i += 1) {
      const item = items[i];
      if (!item) {
        continue;
      }
      const lines = buildExpenseDiffLines(item.before_json, item.after_json, diffOptions);
      if (lines.length !== 1 || lines[0]?.key !== 'category') {
        return undefined;
      }
      const after = parseJsonObject(item.after_json);
      const itemCategory = typeof after?.category === 'string' ? after.category.trim() : '';
      if (itemCategory !== targetCategory) {
        return undefined;
      }
    }

    return targetCategory ? `Category → ${targetCategory}` : 'Category cleared';
  }

  for (let i = 1; i < items.length; i += 1) {
    const item = items[i];
    if (!item) {
      continue;
    }
    const lines = buildExpenseDiffLines(item.before_json, item.after_json, diffOptions);
    const line = lines[0];
    if (lines.length !== 1 || !line || line.key !== targetKey || line.value !== firstValue) {
      return undefined;
    }
  }

  if (targetKey === 'tags') {
    if (!firstValue.includes(',') && firstValue.startsWith('+') && firstValue.length > 1) {
      return `Added #${firstValue.slice(1)}`;
    }
    if (!firstValue.includes(',') && firstValue.startsWith('-') && firstValue.length > 1) {
      return `Removed #${firstValue.slice(1)}`;
    }
    return firstText;
  }

  if (targetKey === 'split_mode') {
    const arrowIdx = firstValue.lastIndexOf(' → ');
    if (arrowIdx >= 0) {
      const afterMode = firstValue.slice(arrowIdx + 3).trim();
      if (afterMode) {
        return `Split mode → ${afterMode}`;
      }
    }
  }

  return firstText;
}

interface PendingBurst {
  groupKey: string;
  actionBucket: ActivityGroupActionBucket;
  newestTs: number;
  prevTs: number;
  items: GroupableActivity[];
}

function flushBurst(
  burst: PendingBurst,
  out: ActivityFeedEntry[],
  options: GroupActivitiesOptions,
): void {
  const newest = burst.items[0];
  const oldest = burst.items[burst.items.length - 1];
  if (!newest || !oldest) {
    return;
  }
  if (burst.items.length === 1) {
    out.push({ kind: 'single', key: newest.id, item: newest });
    return;
  }

  let resolvedBucket = burst.actionBucket;
  if (isRecurringSetupBucket(burst.actionBucket)) {
    let hasCreated = false;
    let hasLinked = false;
    for (const item of burst.items) {
      const action = item.action.trim().toLowerCase();
      if (action === 'recurring_created') {
        hasCreated = true;
      } else if (action === 'recurring_linked') {
        hasLinked = true;
      }
      if (hasCreated && hasLinked) {
        break;
      }
    }
    if (hasCreated && hasLinked) {
      resolvedBucket = 'recurring_created_and_linked';
    } else if (hasCreated) {
      resolvedBucket = 'recurring_created';
    } else if (hasLinked) {
      resolvedBucket = 'recurring_linked';
    }
  }
  const meta = ACTION_BUCKET_META[resolvedBucket];
  const sharedHighlight = computeSharedHighlight(burst.items, resolvedBucket, options);

  const entry: ActivityFeedGroupEntry = {
    kind: 'group',
    key: `group:${newest.id}`,
    group_id: newest.group_id,
    actor_user_id: newest.actor_user_id,
    actor_name: newest.actor_name || 'Member',
    action_bucket: resolvedBucket,
    action_label: meta.label,
    badge_class: meta.badgeClass,
    count: burst.items.length,
    newest_created_at: newest.created_at,
    oldest_created_at: oldest.created_at,
    items: burst.items,
  };
  if (newest.source && newest.source.trim()) {
    entry.source = newest.source.trim();
  }
  if (newest.oauth_client_name && newest.oauth_client_name.trim()) {
    entry.oauth_client_name = newest.oauth_client_name.trim();
  }
  if (sharedHighlight) {
    entry.shared_highlight = sharedHighlight;
  }
  out.push(entry);
}

/**
 * Coalesces consecutive newest-first activity rows into compact burst groups
 * when they share the same group, actor, groupable action bucket (coalescing
 * interleaved recurring_created + recurring_linked bursts), calendar month
 * (and optional source/agent provenance), within a 5-minute sliding gap and a
 * 10-minute total span cap.
 */
export function groupActivities(
  activities: readonly GroupableActivity[],
  options: GroupActivitiesOptions = {},
): ActivityFeedEntry[] {
  const resolveYearMonth = options.getYearMonth ?? getEventYearMonth;
  const out: ActivityFeedEntry[] = [];
  let pending: PendingBurst | null = null;

  for (const item of activities) {
    const actionBucket = getGroupableActionBucket(item);
    const ts = parseActivityTimestampMs(item.created_at);
    const yearMonth = ts !== null ? resolveYearMonth(item.created_at) : '';
    const hasIdentity = item.group_id.trim() !== '' && item.actor_user_id.trim() !== '';

    if (!actionBucket || ts === null || !yearMonth || !hasIdentity) {
      if (pending) {
        flushBurst(pending, out, options);
        pending = null;
      }
      out.push({ kind: 'single', key: item.id, item });
      continue;
    }

    const groupKey = buildActivityGroupKey(item, actionBucket, yearMonth);
    if (pending) {
      const gapMs = pending.prevTs - ts;
      const spanMs = pending.newestTs - ts;
      const withinWindow =
        gapMs >= 0 &&
        gapMs <= ACTIVITY_GROUP_MAX_GAP_MS &&
        spanMs >= 0 &&
        spanMs <= ACTIVITY_GROUP_MAX_SPAN_MS;

      if (pending.groupKey === groupKey && withinWindow) {
        pending.items.push(item);
        pending.prevTs = ts;
        continue;
      }

      flushBurst(pending, out, options);
    }

    pending = {
      groupKey,
      actionBucket,
      newestTs: ts,
      prevTs: ts,
      items: [item],
    };
  }

  if (pending) {
    flushBurst(pending, out, options);
  }

  return out;
}
