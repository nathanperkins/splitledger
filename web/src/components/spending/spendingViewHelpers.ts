import type { CategorySpendingDTO, SpendingSummaryDTO, TagSpendingDTO } from '../../api/client';
import {
  formatDateWithYear,
  formatQuarterMonthsRange,
  formatRollingDateRange,
  formatYearMonth,
  formatYearQuarter,
  todayPlainDate,
} from '../../lib/dates';
import {
  DEFAULT_SPENDING_ROLLING_DAYS,
  type SpendingPeriod,
  type SpendingRollingDays,
  type SpendingScope,
  buildRollingPeriodKey,
  resolveDisplaySpendingCategories,
  resolveDisplaySpendingTags,
  resolveRollingWindowDates,
} from '../../lib/spending';

export const PERIOD_TITLES: Record<SpendingPeriod, string> = {
  rolling: 'Rolling Net Spending',
  month: 'Monthly Net Spending',
  quarter: 'Quarterly Net Spending',
  year: 'Yearly Net Spending',
  all_time: 'All-Time Net Spending',
};

export function getActivePeriodKey(
  period: SpendingPeriod,
  month: string,
  quarter: string,
  year: string,
  rollingDays: SpendingRollingDays = DEFAULT_SPENDING_ROLLING_DAYS,
  rollingEndDate: string = '',
): string {
  if (period === 'rolling') {
    const { toDate } = resolveRollingWindowDates(rollingDays, rollingEndDate || undefined);
    return buildRollingPeriodKey(rollingDays, toDate);
  }
  if (period === 'month') {
    return month;
  }
  if (period === 'quarter') {
    return quarter;
  }
  if (period === 'year') {
    return year;
  }
  return 'all_time';
}

export function getPeriodHeadingLabel(
  period: SpendingPeriod,
  month: string,
  quarter: string,
  year: string,
  rollingDays: SpendingRollingDays = DEFAULT_SPENDING_ROLLING_DAYS,
  rollingEndDate: string = '',
): string {
  if (period === 'rolling') {
    const isAtToday = !rollingEndDate || rollingEndDate >= todayPlainDate();
    return isAtToday ? `Last ${rollingDays} days` : `Rolling ${rollingDays} days`;
  }
  if (period === 'month') {
    return formatYearMonth(month);
  }
  if (period === 'quarter') {
    return formatYearQuarter(quarter);
  }
  if (period === 'year') {
    return year;
  }
  return 'All Time';
}

export function getPeriodSubLabel(
  period: SpendingPeriod,
  month: string,
  quarter: string,
  summary: SpendingSummaryDTO | null,
  rollingDays: SpendingRollingDays = DEFAULT_SPENDING_ROLLING_DAYS,
  rollingEndDate: string = '',
): string {
  if (period === 'rolling') {
    const { fromDate, toDate } = resolveRollingWindowDates(
      rollingDays,
      rollingEndDate || undefined,
    );
    return formatRollingDateRange(fromDate, toDate);
  }
  if (period === 'month') {
    return month;
  }
  if (period === 'quarter') {
    return formatQuarterMonthsRange(quarter);
  }
  if (period === 'year') {
    return 'Jan – Dec';
  }
  if (summary?.from_date && summary?.to_date) {
    const startYear = summary.from_date.slice(0, 4);
    const endYear = summary.to_date.slice(0, 4);
    return startYear === endYear ? startYear : `${startYear} – ${endYear}`;
  }
  return 'All recorded history';
}

export function getPeriodSubtitle(
  period: SpendingPeriod,
  scope: SpendingScope,
  sharedOnly: boolean = false,
  rollingDays: SpendingRollingDays = DEFAULT_SPENDING_ROLLING_DAYS,
): string {
  const lead =
    scope === 'my_share'
      ? sharedOnly
        ? 'Your owed share of shared expenses minus confirmed refund credits'
        : 'Your owed share minus confirmed refund credits'
      : sharedOnly
        ? 'Shared gross spend minus confirmed linked refunds (personal excluded)'
        : 'Gross spend minus confirmed linked refunds';
  switch (period) {
    case 'rolling':
      return `${lead} over a rolling ${rollingDays}-day window`;
    case 'month':
      return `${lead} by calendar month`;
    case 'quarter':
      return `${lead} by calendar quarter`;
    case 'year':
      return `${lead} by calendar year (Jan–Dec)`;
    case 'all_time':
      return `${lead} across all recorded history`;
  }
}

export function sortSpendingCategories(
  categories: CategorySpendingDTO[] | undefined,
): CategorySpendingDTO[] {
  if (!categories) {
    return [];
  }
  return [...categories].sort((a, b) => {
    if (b.net_spend_minor !== a.net_spend_minor) {
      return b.net_spend_minor - a.net_spend_minor;
    }
    return a.category.localeCompare(b.category);
  });
}

export function sortSpendingTags(tags: TagSpendingDTO[] | undefined): TagSpendingDTO[] {
  if (!tags) {
    return [];
  }
  return [...tags].sort((a, b) => {
    if (b.net_spend_minor !== a.net_spend_minor) {
      return b.net_spend_minor - a.net_spend_minor;
    }
    if (Boolean(a.untagged) !== Boolean(b.untagged)) {
      return a.untagged ? 1 : -1;
    }
    return a.tag.localeCompare(b.tag);
  });
}

export function formatTagCountLabel(sortedTags: TagSpendingDTO[]): string {
  const realTagCount = sortedTags.filter((t) => !t.untagged).length;
  const hasUntaggedBar = sortedTags.some((t) => t.untagged);
  if (hasUntaggedBar) {
    return realTagCount === 0
      ? 'untagged only'
      : `${realTagCount} ${realTagCount === 1 ? 'tag' : 'tags'} + untagged`;
  }
  return `${realTagCount} ${realTagCount === 1 ? 'tag' : 'tags'}`;
}

export function buildActiveFilterLabel(params: {
  isMyShare: boolean;
  sharedOnly: boolean;
  activeCategories: string[];
  excludedCategories?: string[];
  activeTags: string[];
  excludedTags?: string[];
  activeUntagged: boolean;
  excludedUntagged?: boolean;
  effectiveInvolvedOnly: boolean;
  activeMerchantKey: string;
  selectedMerchantName: string;
  selectedDay: string;
  summaryMatchesFilters: boolean;
  summary: SpendingSummaryDTO | null;
}): string {
  const parts: string[] = [];
  if (params.isMyShare) {
    parts.push('My Share');
  }
  if (params.sharedOnly) {
    parts.push('Shared only');
  }
  const catLabels = resolveDisplaySpendingCategories(
    params.activeCategories,
    params.summary,
    params.summaryMatchesFilters,
  );
  if (catLabels.length > 0) {
    parts.push(...catLabels);
  }
  for (const cat of params.excludedCategories ?? []) {
    parts.push(`Excl. ${cat}`);
  }
  const tagLabels = resolveDisplaySpendingTags(
    params.activeTags,
    params.summary,
    params.summaryMatchesFilters,
  );
  for (const tag of tagLabels) {
    parts.push(`#${tag}`);
  }
  if (params.activeUntagged) {
    parts.push('No tag');
  }
  for (const tag of params.excludedTags ?? []) {
    parts.push(`Excl. #${tag}`);
  }
  if (params.excludedUntagged) {
    parts.push('Excl. No tag');
  }
  if (params.effectiveInvolvedOnly) {
    parts.push('Involving you');
  }
  if (params.activeMerchantKey) {
    parts.push(params.selectedMerchantName || params.activeMerchantKey);
  }
  if (params.selectedDay) {
    parts.push(formatDateWithYear(params.selectedDay));
  }
  return parts.join(' · ');
}

export function buildUnfilteredMatchingLabel(
  scope: SpendingScope,
  effectiveInvolvedOnly: boolean,
  sharedOnly: boolean,
): string {
  if (scope === 'my_share') {
    return sharedOnly ? 'Your share · Shared only' : 'Your share';
  }
  if (effectiveInvolvedOnly) {
    return sharedOnly ? 'Involving you · Shared only' : 'Involving you';
  }
  return sharedOnly ? 'Shared only' : 'All group spending';
}

export function getEmptyPeriodMessage(params: {
  isMyShare: boolean;
  sharedOnly: boolean;
  effectiveInvolvedOnly: boolean;
  hasBreakdownFilter: boolean;
  emptyContextLabel: string;
}): string {
  const { isMyShare, sharedOnly, effectiveInvolvedOnly, hasBreakdownFilter, emptyContextLabel } =
    params;
  const noun = sharedOnly ? 'shared expenses or refund credits' : 'expenses or refund credits';
  const groupNoun = sharedOnly ? 'shared expenses or refunds' : 'expenses or refunds';
  if (isMyShare && hasBreakdownFilter) {
    return `No ${noun} in your share match the selected filter for ${emptyContextLabel}.`;
  }
  if (isMyShare) {
    return `No ${noun} recorded for your share in ${emptyContextLabel}.`;
  }
  if (effectiveInvolvedOnly && hasBreakdownFilter) {
    return `No ${groupNoun} involving you match the selected filter for ${emptyContextLabel}.`;
  }
  if (effectiveInvolvedOnly) {
    return `No ${groupNoun} involving you recorded for ${emptyContextLabel}.`;
  }
  if (hasBreakdownFilter) {
    return `No ${groupNoun} match the selected filter for ${emptyContextLabel}.`;
  }
  return `No ${groupNoun} recorded for ${emptyContextLabel}.`;
}
