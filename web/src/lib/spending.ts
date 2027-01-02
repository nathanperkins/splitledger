import type { SpendingItemDTO, SpendingSummaryDTO } from '../api/client.ts';
import { shiftPlainDate, todayPlainDate } from './dates.ts';

export type SpendingPeriod = 'rolling' | 'month' | 'quarter' | 'year' | 'all_time';
export type SpendingRollingDays = 30 | 90 | 365;
export type SpendingScope = 'group' | 'my_share';

export const DEFAULT_SPENDING_ROLLING_DAYS: SpendingRollingDays = 30;
export const SPENDING_ROLLING_DAY_OPTIONS: readonly SpendingRollingDays[] = [30, 90, 365];

export const SPENDING_PERIOD_OPTIONS: readonly { value: SpendingPeriod; label: string }[] = [
  { value: 'rolling', label: 'Rolling' },
  { value: 'month', label: 'Monthly' },
  { value: 'quarter', label: 'Quarterly' },
  { value: 'year', label: 'Yearly' },
  { value: 'all_time', label: 'All-Time' },
];

export const SPENDING_SCOPE_OPTIONS: readonly { value: SpendingScope; label: string }[] = [
  { value: 'group', label: 'Group' },
  { value: 'my_share', label: 'My Share' },
];

export function parseValidSpendingRollingDays(
  raw: string | number | null | undefined,
): SpendingRollingDays | undefined {
  if (raw === null || raw === undefined || raw === '') {
    return undefined;
  }
  const num = typeof raw === 'number' ? raw : Number(String(raw).trim());
  if (num === 30 || num === 90 || num === 365) {
    return num;
  }
  return undefined;
}

export function resolveRollingWindowDates(
  days: SpendingRollingDays,
  endDate?: string,
  fallbackToday: string = todayPlainDate(),
): { fromDate: string; toDate: string } {
  const toDate =
    endDate && /^\d{4}-\d{2}-\d{2}$/.test(endDate.trim()) ? endDate.trim() : fallbackToday;
  const fromDate = shiftPlainDate(toDate, -(days - 1));
  return { fromDate, toDate };
}

export function buildRollingPeriodKey(days: SpendingRollingDays, toDate: string): string {
  return `rolling-${days}d-${toDate}`;
}

export const SPENDING_ITEMS_PAGE_SIZE = 20;

export interface SpendingItemsPage<T> {
  items: T[];
  page: number;
  totalPages: number;
  totalItems: number;
  startIndex: number;
  endIndex: number;
}

export function paginateSpendingItems<T>(
  items: readonly T[],
  page: number,
  pageSize: number = SPENDING_ITEMS_PAGE_SIZE,
): SpendingItemsPage<T> {
  const safePageSize =
    Number.isFinite(pageSize) && pageSize >= 1 ? Math.floor(pageSize) : SPENDING_ITEMS_PAGE_SIZE;
  const totalItems = items.length;
  if (totalItems === 0) {
    return {
      items: [],
      page: 1,
      totalPages: 1,
      totalItems: 0,
      startIndex: 0,
      endIndex: 0,
    };
  }
  const totalPages = Math.ceil(totalItems / safePageSize);
  const safePage = Number.isFinite(page) ? Math.min(totalPages, Math.max(1, Math.floor(page))) : 1;
  const offset = (safePage - 1) * safePageSize;
  const slice = items.slice(offset, offset + safePageSize);
  return {
    items: slice,
    page: safePage,
    totalPages,
    totalItems,
    startIndex: offset + 1,
    endIndex: offset + slice.length,
  };
}

export interface SpendingItemsTotals {
  expenseCount: number;
  refundCount: number;
  grossMinor: number;
  confirmedMinor: number;
  netMinor: number;
  pendingMinor: number;
}

export function normalizeSpendingCategory(raw?: string | null): string {
  return (raw ?? '').replace(/\s+/g, ' ').trim();
}

export function normalizeSpendingCategories(raw?: string | readonly string[] | null): string[] {
  if (!raw) {
    return [];
  }
  const list = typeof raw === 'string' ? [raw] : raw;
  const out: string[] = [];
  const seen = new Set<string>();
  for (const item of list) {
    const cleaned = normalizeSpendingCategory(item);
    if (!cleaned) {
      continue;
    }
    const low = cleaned.toLowerCase();
    if (seen.has(low)) {
      continue;
    }
    seen.add(low);
    out.push(cleaned);
  }
  return out;
}

export function isSpendingCategorySelected(selected: readonly string[], category: string): boolean {
  const low = normalizeSpendingCategory(category).toLowerCase();
  if (!low) {
    return false;
  }
  return selected.some((item) => normalizeSpendingCategory(item).toLowerCase() === low);
}

export function toggleSpendingCategory(current: readonly string[], category: string): string[] {
  const cleaned = normalizeSpendingCategory(category);
  if (!cleaned) {
    return normalizeSpendingCategories(current);
  }
  const low = cleaned.toLowerCase();
  const normalized = normalizeSpendingCategories(current);
  if (normalized.some((item) => item.toLowerCase() === low)) {
    return normalized.filter((item) => item.toLowerCase() !== low);
  }
  return [...normalized, cleaned];
}

export function removeSpendingCategory(current: readonly string[], category: string): string[] {
  const low = normalizeSpendingCategory(category).toLowerCase();
  const normalized = normalizeSpendingCategories(current);
  if (!low) {
    return normalized;
  }
  return normalized.filter((item) => item.toLowerCase() !== low);
}

export function areSpendingCategoryListsEqual(a: readonly string[], b: readonly string[]): boolean {
  const normA = normalizeSpendingCategories(a);
  const normB = normalizeSpendingCategories(b);
  if (normA.length !== normB.length) {
    return false;
  }
  const setB = new Set(normB.map((item) => item.toLowerCase()));
  return normA.every((item) => setB.has(item.toLowerCase()));
}

export function formatSpendingCategoryFilterLabel(
  categories: readonly string[],
  excludedCategories: readonly string[] = [],
): string {
  const inc = normalizeSpendingCategories(categories);
  const exc = normalizeSpendingCategories(excludedCategories);
  if (inc.length === 0 && exc.length === 0) {
    return 'All categories';
  }
  if (exc.length === 0) {
    return inc.length === 1 ? (inc[0] ?? 'All categories') : `${inc.length} categories`;
  }
  if (inc.length === 0) {
    return exc.length === 1 ? `Excl. ${exc[0]}` : `Excl. ${exc.length} categories`;
  }
  return `${inc.length} incl., ${exc.length} excl.`;
}

export function resolveDisplaySpendingCategories(
  activeCategories: readonly string[],
  summary: Pick<SpendingSummaryDTO, 'active_category' | 'active_categories'> | null,
  summaryMatchesFilters: boolean,
): string[] {
  if (summaryMatchesFilters && summary) {
    if (summary.active_categories && summary.active_categories.length > 0) {
      return normalizeSpendingCategories(summary.active_categories);
    }
    if (activeCategories.length === 1 && summary.active_category) {
      return normalizeSpendingCategories(summary.active_category);
    }
  }
  return normalizeSpendingCategories(activeCategories);
}

export function resolveDisplayExcludedCategories(
  excludedCategories: readonly string[],
  summary: Pick<SpendingSummaryDTO, 'excluded_categories'> | null,
  summaryMatchesFilters: boolean,
): string[] {
  if (
    summaryMatchesFilters &&
    summary?.excluded_categories &&
    summary.excluded_categories.length > 0
  ) {
    return normalizeSpendingCategories(summary.excluded_categories);
  }
  return normalizeSpendingCategories(excludedCategories);
}

export function normalizeSpendingTag(raw?: string | null): string {
  return (raw ?? '')
    .trim()
    .replace(/^#+/, '')
    .trim()
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean)
    .join('-');
}

export function normalizeSpendingTags(raw?: string | readonly string[] | null): string[] {
  if (!raw) {
    return [];
  }
  const list = typeof raw === 'string' ? [raw] : raw;
  const out: string[] = [];
  const seen = new Set<string>();
  for (const item of list) {
    const cleaned = normalizeSpendingTag(item);
    if (!cleaned || seen.has(cleaned)) {
      continue;
    }
    seen.add(cleaned);
    out.push(cleaned);
  }
  return out;
}

export function isSpendingTagSelected(selected: readonly string[], tag: string): boolean {
  const norm = normalizeSpendingTag(tag);
  if (!norm) {
    return false;
  }
  return selected.some((item) => normalizeSpendingTag(item) === norm);
}

export function toggleSpendingTag(current: readonly string[], tag: string): string[] {
  const norm = normalizeSpendingTag(tag);
  const normalized = normalizeSpendingTags(current);
  if (!norm) {
    return normalized;
  }
  if (normalized.includes(norm)) {
    return normalized.filter((item) => item !== norm);
  }
  return [...normalized, norm];
}

export function removeSpendingTag(current: readonly string[], tag: string): string[] {
  const norm = normalizeSpendingTag(tag);
  const normalized = normalizeSpendingTags(current);
  if (!norm) {
    return normalized;
  }
  return normalized.filter((item) => item !== norm);
}

export function areSpendingTagListsEqual(a: readonly string[], b: readonly string[]): boolean {
  const normA = normalizeSpendingTags(a);
  const normB = normalizeSpendingTags(b);
  if (normA.length !== normB.length) {
    return false;
  }
  const setB = new Set(normB);
  return normA.every((item) => setB.has(item));
}

export function formatSpendingTagFilterLabel(
  tags: readonly string[],
  untagged: boolean,
  excludedTags: readonly string[] = [],
  excludedUntagged: boolean = false,
): string {
  const incTags = normalizeSpendingTags(tags);
  const excTags = normalizeSpendingTags(excludedTags);
  const incCount = incTags.length + (untagged ? 1 : 0);
  const excCount = excTags.length + (excludedUntagged ? 1 : 0);
  if (incCount === 0 && excCount === 0) {
    return 'All tags';
  }
  if (excCount === 0) {
    if (incCount === 1) {
      return untagged ? 'No tag' : `#${incTags[0]}`;
    }
    return `${incCount} tags`;
  }
  if (incCount === 0) {
    if (excCount === 1) {
      return excludedUntagged ? 'Excl. No tag' : `Excl. #${excTags[0]}`;
    }
    return `Excl. ${excCount} tags`;
  }
  return `${incCount} incl., ${excCount} excl.`;
}

export function resolveDisplaySpendingTags(
  activeTags: readonly string[],
  summary: Pick<SpendingSummaryDTO, 'active_tag' | 'active_tags'> | null,
  summaryMatchesFilters: boolean,
): string[] {
  if (summaryMatchesFilters && summary) {
    if (summary.active_tags && summary.active_tags.length > 0) {
      return normalizeSpendingTags(summary.active_tags);
    }
    if (activeTags.length === 1 && summary.active_tag) {
      return normalizeSpendingTags(summary.active_tag);
    }
  }
  return normalizeSpendingTags(activeTags);
}

export function resolveDisplayExcludedTags(
  excludedTags: readonly string[],
  summary: Pick<SpendingSummaryDTO, 'excluded_tags'> | null,
  summaryMatchesFilters: boolean,
): string[] {
  if (summaryMatchesFilters && summary?.excluded_tags && summary.excluded_tags.length > 0) {
    return normalizeSpendingTags(summary.excluded_tags);
  }
  return normalizeSpendingTags(excludedTags);
}

export function doesSpendingSummaryMatchFilters(
  summary: Pick<
    SpendingSummaryDTO,
    | 'month'
    | 'period'
    | 'scope'
    | 'active_category'
    | 'active_categories'
    | 'active_tag'
    | 'active_tags'
    | 'active_untagged'
    | 'excluded_categories'
    | 'excluded_tags'
    | 'excluded_untagged'
    | 'involved_only'
    | 'shared_only'
  > | null,
  periodKey: string,
  categories: string | readonly string[],
  tags: string | readonly string[],
  untagged: boolean,
  involvedOnly: boolean,
  period: SpendingPeriod = 'month',
  scope: SpendingScope = 'group',
  sharedOnly: boolean = false,
  excludeCategories: readonly string[] = [],
  excludeTags: readonly string[] = [],
  excludeUntagged: boolean = false,
): boolean {
  if (!summary) {
    return false;
  }
  const summaryPeriod = (summary.period || 'month') as SpendingPeriod;
  const summaryScope = (summary.scope || 'group') as SpendingScope;
  if (summaryPeriod !== period) {
    return false;
  }
  if (summaryScope !== scope) {
    return false;
  }
  if (period !== 'all_time' && summary.month !== periodKey) {
    return false;
  }
  const effectiveInvolved = scope === 'group' ? involvedOnly : false;
  if (Boolean(summary.involved_only) !== effectiveInvolved) {
    return false;
  }
  if (Boolean(summary.shared_only) !== sharedOnly) {
    return false;
  }
  const summaryCats =
    summary.active_categories && summary.active_categories.length > 0
      ? summary.active_categories
      : summary.active_category
        ? [summary.active_category]
        : [];
  const requestedCats = normalizeSpendingCategories(categories);
  if (!areSpendingCategoryListsEqual(summaryCats, requestedCats)) {
    return false;
  }
  if (!areSpendingCategoryListsEqual(summary.excluded_categories ?? [], excludeCategories)) {
    return false;
  }
  if (Boolean(summary.active_untagged) !== untagged) {
    return false;
  }
  if (Boolean(summary.excluded_untagged) !== excludeUntagged) {
    return false;
  }
  const summaryTags =
    summary.active_tags && summary.active_tags.length > 0
      ? summary.active_tags
      : summary.active_tag
        ? [summary.active_tag]
        : [];
  if (!areSpendingTagListsEqual(summaryTags, normalizeSpendingTags(tags))) {
    return false;
  }
  if (!areSpendingTagListsEqual(summary.excluded_tags ?? [], excludeTags)) {
    return false;
  }
  return true;
}

export function computeSpendingItemsTotals(
  items: readonly Pick<
    SpendingItemDTO,
    'kind' | 'amount_minor' | 'refund_status' | 'filtered_category_minor'
  >[],
): SpendingItemsTotals {
  let expenseCount = 0;
  let refundCount = 0;
  let grossMinor = 0;
  let confirmedMinor = 0;
  let pendingMinor = 0;

  for (const item of items) {
    const effectiveMinor =
      item.filtered_category_minor && item.filtered_category_minor > 0
        ? item.filtered_category_minor
        : item.amount_minor;
    if (item.kind === 'expense') {
      expenseCount += 1;
      grossMinor += effectiveMinor;
    } else if (item.kind === 'refund') {
      refundCount += 1;
      if (item.refund_status === 'confirmed') {
        confirmedMinor += effectiveMinor;
      } else if (item.refund_status === 'pending') {
        pendingMinor += effectiveMinor;
      }
    }
  }

  return {
    expenseCount,
    refundCount,
    grossMinor,
    confirmedMinor,
    netMinor: grossMinor - confirmedMinor,
    pendingMinor,
  };
}

export function formatSpendingItemsCount(items: readonly Pick<SpendingItemDTO, 'kind'>[]): string {
  let expenseCount = 0;
  let refundCount = 0;
  for (const item of items) {
    if (item.kind === 'expense') {
      expenseCount += 1;
    } else if (item.kind === 'refund') {
      refundCount += 1;
    }
  }
  return formatSpendingTagCounts(expenseCount, refundCount);
}

export function formatSpendingTagCounts(expenseCount: number, refundCount: number): string {
  const parts: string[] = [];
  if (expenseCount > 0) {
    parts.push(`${expenseCount} ${expenseCount === 1 ? 'expense' : 'expenses'}`);
  }
  if (refundCount > 0) {
    parts.push(`${refundCount} ${refundCount === 1 ? 'refund' : 'refunds'}`);
  }
  return parts.length > 0 ? parts.join(' · ') : '0 items';
}

const SHORT_MONTHS = [
  'Jan',
  'Feb',
  'Mar',
  'Apr',
  'May',
  'Jun',
  'Jul',
  'Aug',
  'Sep',
  'Oct',
  'Nov',
  'Dec',
] as const;

function formatPlainCalendarDate(isoDate: string, includeDay: boolean): string {
  const match = /^(\d{4})-(\d{2})(?:-(\d{2}))?/.exec(isoDate.trim());
  if (!match) {
    return isoDate.trim();
  }
  const year = match[1];
  const monthIdx = Number(match[2]) - 1;
  const monthName = SHORT_MONTHS[monthIdx];
  if (!monthName) {
    return isoDate.trim();
  }
  if (includeDay && match[3]) {
    return `${monthName} ${Number(match[3])}, ${year}`;
  }
  return `${monthName} ${year}`;
}

export function formatSpendingDateSpan(
  firstDate?: string,
  lastDate?: string,
  mode: 'month' | 'exact' = 'month',
): string {
  const first = (firstDate ?? '').trim();
  const last = (lastDate ?? '').trim();
  if (!first && !last) {
    return '';
  }
  const includeDay = mode === 'exact';
  const startStr = first ? formatPlainCalendarDate(first, includeDay) : '';
  const endStr = last ? formatPlainCalendarDate(last, includeDay) : '';
  if (!startStr) {
    return endStr;
  }
  if (!endStr || startStr === endStr) {
    return startStr;
  }
  return `${startStr} – ${endStr}`;
}

export function filterSpendingItemsByCategory(
  items: readonly SpendingItemDTO[],
  categories: string | readonly string[],
): SpendingItemDTO[] {
  const normList = normalizeSpendingCategories(categories);
  if (normList.length === 0) {
    return [...items];
  }
  const normSet = new Set(normList.map((c) => c.toLowerCase()));
  const out: SpendingItemDTO[] = [];
  for (const item of items) {
    const breakdown = item.category_breakdown;
    if (breakdown && breakdown.length > 1) {
      let sliceSum = 0;
      let matched = false;
      for (const slice of breakdown) {
        if (
          normSet.has(normalizeSpendingCategory(slice.category).toLowerCase()) &&
          slice.amount_minor !== 0
        ) {
          sliceSum += slice.amount_minor;
          matched = true;
        }
      }
      if (matched) {
        out.push({
          ...item,
          filtered_category_minor: sliceSum !== item.amount_minor ? sliceSum : 0,
        });
      }
      continue;
    }
    if (normSet.has(normalizeSpendingCategory(item.category).toLowerCase())) {
      out.push(item);
    }
  }
  return out;
}

export interface TwoWaySplitDisplay {
  primaryPct: number | null;
  secondaryPct: number | null;
  barPrimaryWidthPct: number;
  barSecondaryWidthPct: number;
  hasNegativeNet: boolean;
  isEmpty: boolean;
}

export function computeTwoWaySplit(primary: number, secondary: number): TwoWaySplitDisplay {
  const hasNegativeNet = primary < 0 || secondary < 0;
  if (primary === 0 && secondary === 0) {
    return {
      primaryPct: null,
      secondaryPct: null,
      barPrimaryWidthPct: 0,
      barSecondaryWidthPct: 0,
      hasNegativeNet: false,
      isEmpty: true,
    };
  }
  if (primary > 0 && secondary > 0) {
    const total = primary + secondary;
    const primaryPct = Math.round((primary / total) * 100);
    const secondaryPct = 100 - primaryPct;
    return {
      primaryPct,
      secondaryPct,
      barPrimaryWidthPct: primaryPct,
      barSecondaryWidthPct: secondaryPct,
      hasNegativeNet: false,
      isEmpty: false,
    };
  }
  if (primary > 0 && secondary <= 0) {
    return {
      primaryPct: secondary === 0 ? 100 : null,
      secondaryPct: secondary === 0 ? 0 : null,
      barPrimaryWidthPct: 100,
      barSecondaryWidthPct: 0,
      hasNegativeNet,
      isEmpty: false,
    };
  }
  if (secondary > 0 && primary <= 0) {
    return {
      primaryPct: primary === 0 ? 0 : null,
      secondaryPct: primary === 0 ? 100 : null,
      barPrimaryWidthPct: 0,
      barSecondaryWidthPct: 100,
      hasNegativeNet,
      isEmpty: false,
    };
  }
  return {
    primaryPct: null,
    secondaryPct: null,
    barPrimaryWidthPct: 0,
    barSecondaryWidthPct: 0,
    hasNegativeNet: true,
    isEmpty: false,
  };
}

export interface SharedPersonalSplitDisplay {
  sharedPct: number | null;
  personalPct: number | null;
  barSharedWidthPct: number;
  barPersonalWidthPct: number;
  hasNegativeNet: boolean;
  isEmpty: boolean;
}

export function computeSharedPersonalSplit(input: {
  shared_net_minor: number;
  personal_net_minor: number;
}): SharedPersonalSplitDisplay {
  const split = computeTwoWaySplit(input.shared_net_minor, input.personal_net_minor);
  return {
    sharedPct: split.primaryPct,
    personalPct: split.secondaryPct,
    barSharedWidthPct: split.barPrimaryWidthPct,
    barPersonalWidthPct: split.barSecondaryWidthPct,
    hasNegativeNet: split.hasNegativeNet,
    isEmpty: split.isEmpty,
  };
}

export interface FixedVariableSplitDisplay {
  fixedPct: number | null;
  variablePct: number | null;
  barFixedWidthPct: number;
  barVariableWidthPct: number;
  hasNegativeNet: boolean;
  isEmpty: boolean;
}

export function computeFixedVariableSplit(input: {
  fixed_net_minor: number;
  variable_net_minor: number;
}): FixedVariableSplitDisplay {
  const split = computeTwoWaySplit(input.fixed_net_minor, input.variable_net_minor);
  return {
    fixedPct: split.primaryPct,
    variablePct: split.secondaryPct,
    barFixedWidthPct: split.barPrimaryWidthPct,
    barVariableWidthPct: split.barSecondaryWidthPct,
    hasNegativeNet: split.hasNegativeNet,
    isEmpty: split.isEmpty,
  };
}

/**
 * Computes a clamped 0..100 horizontal bar percentage.
 * Returns 0 for non-positive values or non-positive maxima so callers omit zero/negative stubs.
 */
export function computeBarWidthPct(valueMinor: number, maxPositiveMinor: number): number {
  if (valueMinor <= 0 || maxPositiveMinor <= 0) {
    return 0;
  }
  return Math.max(0, Math.min(100, Math.round((valueMinor / maxPositiveMinor) * 100)));
}

export function formatMerchantCounts(visitCount: number, refundCount: number): string {
  const visitLabel = `${visitCount} ${visitCount === 1 ? 'visit' : 'visits'}`;
  if (refundCount > 0) {
    return `${visitLabel} · ${refundCount} ${refundCount === 1 ? 'refund' : 'refunds'}`;
  }
  return visitLabel;
}

export function isDateOutsideMonth(isoDate: string | undefined, month: string): boolean {
  if (!isoDate || !month || isoDate.length < 7) {
    return false;
  }
  return isoDate.slice(0, 7) !== month;
}

export function isDateOutsidePeriod(
  isoDate: string | undefined,
  period: SpendingPeriod,
  fromDate?: string,
  toDate?: string,
): boolean {
  if (!isoDate || period === 'all_time' || !fromDate || !toDate) {
    return false;
  }
  const d = isoDate.slice(0, 10);
  if (d.length < 7) {
    return false;
  }
  if (d.length === 7) {
    return d < fromDate.slice(0, 7) || d > toDate.slice(0, 7);
  }
  return d < fromDate || d > toDate;
}
