import {
  DEFAULT_AROUND_DAYS,
  parseValidAroundDays,
  parseValidISODate,
  type LedgerDateRange,
} from './ledgerDateRange.ts';
import {
  DEFAULT_SPENDING_ROLLING_DAYS,
  normalizeSpendingCategories,
  normalizeSpendingTags,
  parseValidSpendingRollingDays,
  type SpendingPeriod,
  type SpendingRollingDays,
  type SpendingScope,
} from './spending.ts';

export type AppTab = 'ledger' | 'spending' | 'activity' | 'import' | 'recurring' | 'settings';
export type LedgerViewMode = 'grouped' | 'chronological';

export type AppRoute =
  | { kind: 'root' }
  | { kind: 'invite'; token: string }
  | { kind: 'group-root'; groupId: string }
  | {
      kind: 'tab';
      groupId: string;
      tab: AppTab;
      period?: SpendingPeriod;
      month?: string;
      quarter?: string;
      year?: string;
      rollingDays?: SpendingRollingDays;
      rollingTo?: string;
      scope?: SpendingScope;
      categories?: string[];
      excludeCategories?: string[];
      tags?: string[];
      untagged?: boolean;
      excludeTags?: string[];
      excludeUntagged?: boolean;
      involvedOnly?: boolean;
      sharedOnly?: boolean;
      ledgerView?: LedgerViewMode;
      ledgerDateRange?: LedgerDateRange;
    }
  | { kind: 'expense'; groupId: string; expenseId: string; refundId?: string }
  | { kind: 'settlement'; groupId: string; checkpointId: string }
  | { kind: 'recurring'; groupId: string; ruleId: string }
  | { kind: 'legacy-deep-link'; groupId: string | null; expenseId: string | null };

export type ExpenseBackOrigin =
  | 'ledger'
  | 'spending'
  | 'activity'
  | 'settlement'
  | 'recurring'
  | 'settings'
  | 'expense';

export interface AppHistoryState {
  appNav: true;
  depth: number;
  backTo?: ExpenseBackOrigin;
  backCheckpointId?: string;
  backRuleId?: string;
  backExpenseId?: string;
}

export const PENDING_ROUTE_KEY = 'splitledger.pending_route';
const LEGACY_PENDING_INVITE_KEY = 'splitledger.pending_invite';

// Strict YYYY-MM matcher: four-digit year >= 0001 and zero-padded month 01..12.
const YEAR_MONTH_RE = /^(?!0000)\d{4}-(0[1-9]|1[0-2])$/;
// Strict YYYY-Q[1-4] matcher: four-digit year >= 0001.
const YEAR_QUARTER_RE = /^(?!0000)\d{4}-Q[1-4]$/;
// Strict YYYY matcher: four-digit year >= 0001.
const YEAR_RE = /^(?!0000)\d{4}$/;

export function parseValidYearMonth(raw: string | null | undefined): string | undefined {
  if (!raw) {
    return undefined;
  }
  const trimmed = raw.trim();
  return YEAR_MONTH_RE.test(trimmed) ? trimmed : undefined;
}

export function parseValidYearQuarter(raw: string | null | undefined): string | undefined {
  if (!raw) {
    return undefined;
  }
  const trimmed = raw.trim().toUpperCase();
  return YEAR_QUARTER_RE.test(trimmed) ? trimmed : undefined;
}

export function parseValidYear(raw: string | null | undefined): string | undefined {
  if (!raw) {
    return undefined;
  }
  const trimmed = raw.trim();
  return YEAR_RE.test(trimmed) ? trimmed : undefined;
}

export function parseValidSpendingPeriod(
  raw: string | null | undefined,
): SpendingPeriod | undefined {
  if (!raw) {
    return undefined;
  }
  const norm = raw.trim().toLowerCase();
  if (
    norm === 'rolling' ||
    norm === 'month' ||
    norm === 'quarter' ||
    norm === 'year' ||
    norm === 'all_time'
  ) {
    return norm;
  }
  return undefined;
}

export function parseValidSpendingScope(raw: string | null | undefined): SpendingScope | undefined {
  if (!raw) {
    return undefined;
  }
  const norm = raw.trim().toLowerCase();
  if (norm === 'group' || norm === 'my_share') {
    return norm;
  }
  return undefined;
}

export function parseBoolQueryParam(raw: string | null | undefined): boolean {
  if (!raw) {
    return false;
  }
  const normalized = raw.trim().toLowerCase();
  return normalized === 'true' || normalized === '1';
}

export function parseValidLedgerView(raw: string | null | undefined): LedgerViewMode | undefined {
  if (!raw) {
    return undefined;
  }
  return raw.trim().toLowerCase() === 'chronological' ? 'chronological' : undefined;
}

function parseLedgerDateRangeQuery(params: URLSearchParams): LedgerDateRange | undefined {
  const month = parseValidYearMonth(params.get('month'));
  if (month) {
    return { kind: 'month', month };
  }
  const year = parseValidYear(params.get('year'));
  if (year) {
    return { kind: 'year', year };
  }
  const around = parseValidISODate(params.get('around'));
  if (around) {
    const days = parseValidAroundDays(params.get('days')) ?? DEFAULT_AROUND_DAYS;
    return { kind: 'around', date: around, days };
  }
  const from = parseValidISODate(params.get('from')) ?? '';
  const to = parseValidISODate(params.get('to')) ?? '';
  if ((from || to) && !(from && to && from > to)) {
    return { kind: 'custom', from, to };
  }
  return undefined;
}

function safeDecodeSegment(raw: string): string | null {
  if (!raw) {
    return null;
  }
  let decoded: string;
  try {
    decoded = decodeURIComponent(raw);
  } catch {
    return null;
  }
  const trimmed = decoded.trim();
  if (!trimmed || trimmed === '.' || trimmed === '..') {
    return null;
  }
  return trimmed;
}

/**
 * Pure parser mapping window.location (pathname + search) to a typed AppRoute.
 * Guards against malformed percent-encodings, empty segments, double slashes,
 * backslashes, and trailing slashes.
 */
export function parseLocation(loc: Pick<Location, 'pathname' | 'search'>): AppRoute {
  const rawPathname = loc.pathname || '/';
  const params = new URLSearchParams(loc.search || '');

  if (!rawPathname.startsWith('/') || rawPathname.includes('\\')) {
    return { kind: 'root' };
  }

  if (rawPathname === '/') {
    const groupId = params.get('group')?.trim() || null;
    const expenseId = params.get('expense')?.trim() || null;
    if (groupId || expenseId) {
      return { kind: 'legacy-deep-link', groupId, expenseId };
    }
    return { kind: 'root' };
  }

  if (rawPathname.includes('//')) {
    return { kind: 'root' };
  }

  // Strip a single trailing slash for matching; callers normalize back via replaceState.
  const normalizedPath =
    rawPathname.length > 1 && rawPathname.endsWith('/') ? rawPathname.slice(0, -1) : rawPathname;

  const segments = normalizedPath.slice(1).split('/');
  if (segments.length === 0 || segments.some((s) => s.length === 0)) {
    return { kind: 'root' };
  }

  const seg1 = segments[1];
  if (segments[0] === 'invite' && segments.length === 2 && seg1 !== undefined) {
    const token = safeDecodeSegment(seg1);
    return token ? { kind: 'invite', token } : { kind: 'root' };
  }

  if (segments[0] === 'groups' && seg1 !== undefined) {
    const groupId = safeDecodeSegment(seg1);
    if (!groupId) {
      return { kind: 'root' };
    }
    if (segments.length === 2) {
      return { kind: 'group-root', groupId };
    }
    if (segments.length === 3) {
      const sub = segments[2];
      if (sub === 'ledger') {
        const ledgerDateRange = parseLedgerDateRangeQuery(params);
        const rawView = params.get('view')?.trim().toLowerCase();
        if (ledgerDateRange) {
          const ledgerView: LedgerViewMode = rawView === 'grouped' ? 'grouped' : 'chronological';
          return { kind: 'tab', groupId, tab: 'ledger', ledgerView, ledgerDateRange };
        }
        const ledgerView = parseValidLedgerView(params.get('view'));
        return ledgerView === 'chronological'
          ? { kind: 'tab', groupId, tab: 'ledger', ledgerView }
          : { kind: 'tab', groupId, tab: 'ledger' };
      }
      if (sub === 'activity' || sub === 'import' || sub === 'recurring' || sub === 'settings') {
        return { kind: 'tab', groupId, tab: sub };
      }
      if (sub === 'spending') {
        const isLegacyTagsView = params.get('view')?.trim().toLowerCase() === 'tags';
        const parsedScope = parseValidSpendingScope(params.get('scope'));
        const scope = parsedScope === 'my_share' ? 'my_share' : undefined;
        const excludeCategories = normalizeSpendingCategories(params.getAll('exclude_category'));
        const excludeCategoryKeys = new Set(excludeCategories.map((c) => c.toLowerCase()));
        const categories = normalizeSpendingCategories(params.getAll('category')).filter(
          (c) => !excludeCategoryKeys.has(c.toLowerCase()),
        );
        const excludeTags = normalizeSpendingTags(params.getAll('exclude_tag'));
        const excludeTagKeys = new Set(excludeTags);
        const tags = normalizeSpendingTags(params.getAll('tag')).filter(
          (t) => !excludeTagKeys.has(t),
        );
        const excludeUntagged = parseBoolQueryParam(params.get('exclude_untagged'));
        const untagged = !excludeUntagged && parseBoolQueryParam(params.get('untagged'));
        const sharedOnly = parseBoolQueryParam(params.get('shared_only'));
        if (isLegacyTagsView) {
          return {
            kind: 'tab',
            groupId,
            tab: 'spending',
            period: 'all_time',
            ...(scope ? { scope } : {}),
            ...(categories.length > 0 ? { categories } : {}),
            ...(excludeCategories.length > 0 ? { excludeCategories } : {}),
            ...(tags.length > 0 ? { tags } : {}),
            ...(untagged ? { untagged: true } : {}),
            ...(excludeTags.length > 0 ? { excludeTags } : {}),
            ...(excludeUntagged ? { excludeUntagged: true } : {}),
            ...(sharedOnly ? { sharedOnly: true } : {}),
          };
        }
        const parsedPeriod = parseValidSpendingPeriod(params.get('period'));
        const rawMonth = parseValidYearMonth(params.get('month'));
        const rawQuarter = parseValidYearQuarter(params.get('quarter'));
        const rawYear = parseValidYear(params.get('year'));
        const inferredPeriod: SpendingPeriod | undefined =
          parsedPeriod ??
          (rawMonth ? 'month' : rawQuarter ? 'quarter' : rawYear ? 'year' : undefined);
        const period = inferredPeriod && inferredPeriod !== 'rolling' ? inferredPeriod : undefined;
        const effectivePeriod: SpendingPeriod = period ?? 'rolling';
        const month = effectivePeriod === 'month' ? rawMonth : undefined;
        const quarter = effectivePeriod === 'quarter' ? rawQuarter : undefined;
        const year = effectivePeriod === 'year' ? rawYear : undefined;
        const parsedRollingDays =
          effectivePeriod === 'rolling'
            ? parseValidSpendingRollingDays(params.get('days'))
            : undefined;
        const rollingDays =
          parsedRollingDays && parsedRollingDays !== DEFAULT_SPENDING_ROLLING_DAYS
            ? parsedRollingDays
            : undefined;
        const rollingTo =
          effectivePeriod === 'rolling' ? parseValidISODate(params.get('to')) : undefined;
        const involvedOnly = !scope && parseBoolQueryParam(params.get('involved_only'));
        return {
          kind: 'tab',
          groupId,
          tab: 'spending',
          ...(period ? { period } : {}),
          ...(month ? { month } : {}),
          ...(quarter ? { quarter } : {}),
          ...(year ? { year } : {}),
          ...(rollingDays ? { rollingDays } : {}),
          ...(rollingTo ? { rollingTo } : {}),
          ...(scope ? { scope } : {}),
          ...(categories.length > 0 ? { categories } : {}),
          ...(excludeCategories.length > 0 ? { excludeCategories } : {}),
          ...(tags.length > 0 ? { tags } : {}),
          ...(untagged ? { untagged: true } : {}),
          ...(excludeTags.length > 0 ? { excludeTags } : {}),
          ...(excludeUntagged ? { excludeUntagged: true } : {}),
          ...(involvedOnly ? { involvedOnly: true } : {}),
          ...(sharedOnly ? { sharedOnly: true } : {}),
        };
      }
    }
    const seg3 = segments[3];
    if (segments.length === 4 && seg3 !== undefined) {
      const section = segments[2];
      const itemId = safeDecodeSegment(seg3);
      if (!itemId) {
        return { kind: 'root' };
      }
      if (section === 'expenses') {
        const refundId = params.get('refund')?.trim() || undefined;
        return refundId
          ? { kind: 'expense', groupId, expenseId: itemId, refundId }
          : { kind: 'expense', groupId, expenseId: itemId };
      }
      if (section === 'settlements') {
        return { kind: 'settlement', groupId, checkpointId: itemId };
      }
      if (section === 'recurring') {
        return { kind: 'recurring', groupId, ruleId: itemId };
      }
    }
  }

  return { kind: 'root' };
}

/**
 * Pure builder producing canonical root-relative pathname (+ search) for an AppRoute.
 */
export function buildRoutePath(route: AppRoute): string {
  switch (route.kind) {
    case 'root':
      return '/';
    case 'invite':
      return `/invite/${encodeURIComponent(route.token)}`;
    case 'group-root':
      return `/groups/${encodeURIComponent(route.groupId)}/ledger`;
    case 'tab': {
      const gid = encodeURIComponent(route.groupId);
      if (route.tab === 'ledger') {
        const qs = new URLSearchParams();
        const r = route.ledgerDateRange;
        if (r && r.kind !== 'all') {
          if (r.kind === 'month') {
            qs.set('month', r.month);
          } else if (r.kind === 'year') {
            qs.set('year', r.year);
          } else if (r.kind === 'around') {
            qs.set('around', r.date);
            if (r.days !== DEFAULT_AROUND_DAYS) {
              qs.set('days', String(r.days));
            }
          } else if (r.kind === 'custom') {
            if (r.from) {
              qs.set('from', r.from);
            }
            if (r.to) {
              qs.set('to', r.to);
            }
          }
          if (route.ledgerView === 'grouped') {
            qs.set('view', 'grouped');
          }
        } else if (route.ledgerView === 'chronological') {
          qs.set('view', 'chronological');
        }
        const query = qs.toString();
        return query ? `/groups/${gid}/ledger?${query}` : `/groups/${gid}/ledger`;
      }
      if (route.tab === 'spending') {
        const qs = new URLSearchParams();
        const effectivePeriod: SpendingPeriod = route.period ?? 'rolling';
        if (effectivePeriod === 'rolling') {
          const days = route.rollingDays ?? DEFAULT_SPENDING_ROLLING_DAYS;
          const validTo = parseValidISODate(route.rollingTo);
          if (days !== DEFAULT_SPENDING_ROLLING_DAYS || validTo) {
            qs.set('period', 'rolling');
          }
          if (days !== DEFAULT_SPENDING_ROLLING_DAYS) {
            qs.set('days', String(days));
          }
          if (validTo) {
            qs.set('to', validTo);
          }
        } else {
          qs.set('period', effectivePeriod);
          if (effectivePeriod === 'month') {
            const validMonth = parseValidYearMonth(route.month);
            if (validMonth) {
              qs.set('month', validMonth);
            }
          } else if (effectivePeriod === 'quarter') {
            const validQuarter = parseValidYearQuarter(route.quarter);
            if (validQuarter) {
              qs.set('quarter', validQuarter);
            }
          } else if (effectivePeriod === 'year') {
            const validYear = parseValidYear(route.year);
            if (validYear) {
              qs.set('year', validYear);
            }
          }
        }
        if (route.scope === 'my_share') {
          qs.set('scope', 'my_share');
        }
        for (const category of normalizeSpendingCategories(route.categories)) {
          qs.append('category', category);
        }
        for (const cat of normalizeSpendingCategories(route.excludeCategories)) {
          qs.append('exclude_category', cat);
        }
        for (const tag of normalizeSpendingTags(route.tags)) {
          qs.append('tag', tag);
        }
        if (route.untagged) {
          qs.set('untagged', 'true');
        }
        for (const tag of normalizeSpendingTags(route.excludeTags)) {
          qs.append('exclude_tag', tag);
        }
        if (route.excludeUntagged) {
          qs.set('exclude_untagged', 'true');
        }
        if (route.scope !== 'my_share' && route.involvedOnly) {
          qs.set('involved_only', 'true');
        }
        if (route.sharedOnly) {
          qs.set('shared_only', 'true');
        }
        const query = qs.toString();
        return query ? `/groups/${gid}/spending?${query}` : `/groups/${gid}/spending`;
      }
      return `/groups/${gid}/${route.tab}`;
    }
    case 'expense': {
      const base = `/groups/${encodeURIComponent(route.groupId)}/expenses/${encodeURIComponent(route.expenseId)}`;
      const trimmedRefund = route.refundId?.trim();
      return trimmedRefund ? `${base}?refund=${encodeURIComponent(trimmedRefund)}` : base;
    }
    case 'settlement':
      return `/groups/${encodeURIComponent(route.groupId)}/settlements/${encodeURIComponent(route.checkpointId)}`;
    case 'recurring':
      return `/groups/${encodeURIComponent(route.groupId)}/recurring/${encodeURIComponent(route.ruleId)}`;
    case 'legacy-deep-link': {
      if (route.groupId && route.expenseId) {
        return `/groups/${encodeURIComponent(route.groupId)}/expenses/${encodeURIComponent(route.expenseId)}`;
      }
      if (route.groupId) {
        return `/groups/${encodeURIComponent(route.groupId)}/ledger`;
      }
      return '/';
    }
  }
}

export function isAppHistoryState(state: unknown): state is AppHistoryState {
  if (typeof state !== 'object' || state === null) {
    return false;
  }
  const candidate = state as { appNav?: unknown; depth?: unknown };
  return (
    candidate.appNav === true &&
    typeof candidate.depth === 'number' &&
    Number.isInteger(candidate.depth) &&
    candidate.depth >= 0
  );
}

export function readHistoryDepth(state: unknown): number {
  return isAppHistoryState(state) ? state.depth : 0;
}

export function readHistoryBackTo(state: unknown): ExpenseBackOrigin | undefined {
  if (!isAppHistoryState(state)) {
    return undefined;
  }
  return state.backTo === 'ledger' ||
    state.backTo === 'spending' ||
    state.backTo === 'activity' ||
    state.backTo === 'settlement' ||
    state.backTo === 'recurring' ||
    state.backTo === 'settings' ||
    state.backTo === 'expense'
    ? state.backTo
    : undefined;
}

export function readHistoryBackCheckpointId(state: unknown): string | undefined {
  if (!isAppHistoryState(state)) {
    return undefined;
  }
  return typeof state.backCheckpointId === 'string' && state.backCheckpointId.trim()
    ? state.backCheckpointId.trim()
    : undefined;
}

export function readHistoryBackRuleId(state: unknown): string | undefined {
  if (!isAppHistoryState(state)) {
    return undefined;
  }
  return typeof state.backRuleId === 'string' && state.backRuleId.trim()
    ? state.backRuleId.trim()
    : undefined;
}

export function readHistoryBackExpenseId(state: unknown): string | undefined {
  if (!isAppHistoryState(state)) {
    return undefined;
  }
  return typeof state.backExpenseId === 'string' && state.backExpenseId.trim()
    ? state.backExpenseId.trim()
    : undefined;
}

export function makeHistoryState(
  depth: number,
  backTo?: ExpenseBackOrigin,
  backCheckpointId?: string,
  backRuleId?: string,
  backExpenseId?: string,
): AppHistoryState {
  const normalized = Number.isInteger(depth) && depth >= 0 ? depth : 0;
  const state: AppHistoryState = { appNav: true, depth: normalized };
  if (backTo) {
    state.backTo = backTo;
  }
  if (backCheckpointId && backCheckpointId.trim()) {
    state.backCheckpointId = backCheckpointId.trim();
  }
  if (backRuleId && backRuleId.trim()) {
    state.backRuleId = backRuleId.trim();
  }
  if (backExpenseId && backExpenseId.trim()) {
    state.backExpenseId = backExpenseId.trim();
  }
  return state;
}

function normalizeSafeInternalRoute(raw: string | null | undefined): string | null {
  if (typeof raw !== 'string') {
    return null;
  }
  const trimmed = raw.trim();
  if (!trimmed || !trimmed.startsWith('/') || trimmed.startsWith('//') || trimmed.includes('\\')) {
    return null;
  }
  let parsedUrl: URL;
  try {
    parsedUrl = new URL(trimmed, 'https://splitledger.local');
  } catch {
    return null;
  }
  if (parsedUrl.origin !== 'https://splitledger.local') {
    return null;
  }
  const route = parseLocation({
    pathname: parsedUrl.pathname,
    search: parsedUrl.search,
  });
  if (route.kind === 'root') {
    return null;
  }
  if (route.kind === 'legacy-deep-link' && !route.groupId) {
    return parsedUrl.pathname + parsedUrl.search;
  }
  return buildRoutePath(route);
}

export function clearPendingRoute(): void {
  try {
    window.sessionStorage.removeItem(PENDING_ROUTE_KEY);
    window.sessionStorage.removeItem(LEGACY_PENDING_INVITE_KEY);
  } catch {
    // Ignore storage access errors.
  }
}

export function savePendingRoute(rawUrl: string): void {
  const safe = normalizeSafeInternalRoute(rawUrl);
  try {
    window.sessionStorage.removeItem(LEGACY_PENDING_INVITE_KEY);
    if (safe) {
      window.sessionStorage.setItem(PENDING_ROUTE_KEY, safe);
    } else {
      window.sessionStorage.removeItem(PENDING_ROUTE_KEY);
    }
  } catch {
    // Ignore storage access errors.
  }
}

export function consumePendingRoute(): string | null {
  try {
    const primary = window.sessionStorage.getItem(PENDING_ROUTE_KEY);
    const legacy = window.sessionStorage.getItem(LEGACY_PENDING_INVITE_KEY);
    window.sessionStorage.removeItem(PENDING_ROUTE_KEY);
    window.sessionStorage.removeItem(LEGACY_PENDING_INVITE_KEY);
    return normalizeSafeInternalRoute(primary) ?? normalizeSafeInternalRoute(legacy);
  } catch {
    return null;
  }
}
