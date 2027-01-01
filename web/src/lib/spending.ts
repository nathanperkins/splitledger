import type { SpendingItemDTO, SpendingSummaryDTO } from '../api/client.ts';

export type SpendingPeriod = 'month' | 'quarter' | 'year' | 'all_time';
export type SpendingScope = 'group' | 'my_share';
export type SpendingViewMode = 'periods' | 'tags';

export const SPENDING_PERIOD_OPTIONS: readonly { value: SpendingPeriod; label: string }[] = [
  { value: 'month', label: 'Monthly' },
  { value: 'quarter', label: 'Quarterly' },
  { value: 'year', label: 'Yearly' },
  { value: 'all_time', label: 'All-Time' },
];

export const SPENDING_SCOPE_OPTIONS: readonly { value: SpendingScope; label: string }[] = [
  { value: 'group', label: 'Group' },
  { value: 'my_share', label: 'My Share' },
];

export const SPENDING_VIEW_MODE_OPTIONS: readonly { value: SpendingViewMode; label: string }[] = [
  { value: 'periods', label: 'Periods' },
  { value: 'tags', label: 'Tags' },
];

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

export function doesSpendingSummaryMatchFilters(
  summary: Pick<
    SpendingSummaryDTO,
    | 'month'
    | 'period'
    | 'scope'
    | 'active_category'
    | 'active_tag'
    | 'active_untagged'
    | 'involved_only'
    | 'shared_only'
  > | null,
  periodKey: string,
  category: string,
  tag: string,
  untagged: boolean,
  involvedOnly: boolean,
  period: SpendingPeriod = 'month',
  scope: SpendingScope = 'group',
  sharedOnly: boolean = false,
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
  if (
    normalizeSpendingCategory(summary.active_category).toLowerCase() !==
    normalizeSpendingCategory(category).toLowerCase()
  ) {
    return false;
  }
  if (Boolean(summary.active_untagged) !== untagged) {
    return false;
  }
  if (!untagged && normalizeSpendingTag(summary.active_tag) !== normalizeSpendingTag(tag)) {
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
  category: string,
): SpendingItemDTO[] {
  const norm = normalizeSpendingCategory(category).toLowerCase();
  if (!norm) {
    return [...items];
  }
  const out: SpendingItemDTO[] = [];
  for (const item of items) {
    const breakdown = item.category_breakdown;
    if (breakdown && breakdown.length > 1) {
      let sliceSum = 0;
      let matched = false;
      for (const slice of breakdown) {
        if (
          normalizeSpendingCategory(slice.category).toLowerCase() === norm &&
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
    if (normalizeSpendingCategory(item.category).toLowerCase() === norm) {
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
