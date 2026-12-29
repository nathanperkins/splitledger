import { type CSSProperties, useEffect, useRef, useState } from 'react';
import {
  api,
  type GroupBudgetsStatusDTO,
  type SpendingItemDTO,
  type SpendingSummaryDTO,
  type SpendingTrendBucketDTO,
  type TagSpendingDTO,
} from '../../api/client';
import { resolveCategoryIcon, resolveItemIcon } from '../../lib/categories';
import {
  buildCategoryColorMap,
  buildStackedTrendData,
  categoryColorVar,
  computeCategorySharePct,
  normalizeCategoryColorKey,
} from '../../lib/categoryColors';
import {
  formatDateWithYear,
  formatQuarterMonthsRange,
  formatYearMonth,
  formatYearQuarter,
  shiftYear,
  shiftYearMonth,
  shiftYearQuarter,
} from '../../lib/dates';
import { formatRefundTitle, splitExpenseDisplay } from '../../lib/expenseLabel';
import { formatForeignBadge, formatMinor } from '../../lib/money';
import {
  SPENDING_PERIOD_OPTIONS,
  SPENDING_SCOPE_OPTIONS,
  SPENDING_VIEW_MODE_OPTIONS,
  type SpendingPeriod,
  type SpendingScope,
  type SpendingViewMode,
  computeSpendingItemsTotals,
  doesSpendingSummaryMatchFilters,
  formatSpendingItemsCount,
  isDateOutsidePeriod,
} from '../../lib/spending';
import {
  TREND_WINDOW_OPTIONS,
  type TrendWindowMonths,
  buildTrendBucketAriaLabel,
  computeTrendBarScale,
  computeTrendBucketsSummary,
  formatCompactTrendAmount,
  formatTrendBucketDelta,
} from '../../lib/spendingTrends';
import { DateBadge } from '../ui/DateBadge';
import { SpendingCalendarHeatmap } from './SpendingCalendarHeatmap';
import {
  type CompositionChartMode,
  SpendingCompositionChart,
} from './SpendingCompositionChart';
import { SpendingBudgetsDialog } from './SpendingBudgetsDialog';
import { SpendingBudgetsSection } from './SpendingBudgetsSection';
import { SpendingExportDialog } from './SpendingExportDialog';
import { SpendingInsightsStrip } from './SpendingInsightsStrip';
import { SpendingSlicesCards } from './SpendingSlicesCards';
import { SpendingTagsView } from './SpendingTagsView';
import { SpendingWrappedCard } from './SpendingWrappedCard';

interface SpendingViewProps {
  groupId: string | null;
  groupCurrency?: string;
  groupCategoryIcons?: Record<string, string>;
  currentUserId?: string;
  viewMode: SpendingViewMode;
  onChangeViewMode: (next: SpendingViewMode) => void;
  period: SpendingPeriod;
  onChangePeriod: (next: SpendingPeriod) => void;
  month: string;
  onChangeMonth: (nextMonth: string) => void;
  quarter: string;
  onChangeQuarter: (nextQuarter: string) => void;
  year: string;
  onChangeYear: (nextYear: string) => void;
  scope: SpendingScope;
  onChangeScope: (nextScope: SpendingScope) => void;
  onDrillDownMonth: (targetMonth: string) => void;
  onDrillDownYear: (targetYear: string) => void;
  involvedOnly: boolean;
  onChangeInvolvedOnly: (next: boolean) => void;
  activeCategory: string;
  activeTag: string;
  activeUntagged: boolean;
  onSelectCategory: (category: string) => void;
  onSelectTag: (tag: string) => void;
  onSelectUntagged: (untagged: boolean) => void;
  onAutoSelectTag: (tag: string, untagged: boolean) => void;
  onClearFilters: () => void;
  onOpenExpense: (expenseId: string) => void;
  onOpenSettings?: () => void;
  summary: SpendingSummaryDTO | null;
  loading: boolean;
  error: string;
  trendMonths: TrendWindowMonths;
  onChangeTrendMonths: (next: TrendWindowMonths) => void;
  refreshTick: number;
  offline?: boolean;
}

const PERIOD_TITLES: Record<SpendingPeriod, string> = {
  month: 'Monthly Net Spending',
  quarter: 'Quarterly Net Spending',
  year: 'Yearly Net Spending',
  all_time: 'All-Time Net Spending',
};

function getPeriodHeadingLabel(
  period: SpendingPeriod,
  month: string,
  quarter: string,
  year: string,
): string {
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

function getPeriodSubLabel(
  period: SpendingPeriod,
  month: string,
  quarter: string,
  summary: SpendingSummaryDTO | null,
): string {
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

function getPeriodSubtitle(period: SpendingPeriod, scope: SpendingScope): string {
  const lead =
    scope === 'my_share'
      ? 'Your owed share minus confirmed refund credits'
      : 'Gross spend minus confirmed linked refunds';
  switch (period) {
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

export function SpendingView({
  groupId,
  groupCurrency = 'USD',
  groupCategoryIcons,
  currentUserId,
  viewMode,
  onChangeViewMode,
  period,
  onChangePeriod,
  month,
  onChangeMonth,
  quarter,
  onChangeQuarter,
  year,
  onChangeYear,
  scope,
  onChangeScope,
  onDrillDownMonth,
  onDrillDownYear,
  involvedOnly,
  onChangeInvolvedOnly,
  activeCategory,
  activeTag,
  activeUntagged,
  onSelectCategory,
  onSelectTag,
  onSelectUntagged,
  onAutoSelectTag,
  onClearFilters,
  onOpenExpense,
  onOpenSettings,
  summary,
  loading,
  error,
  trendMonths,
  onChangeTrendMonths,
  refreshTick,
  offline = false,
}: SpendingViewProps) {
  const [exportDialogFormat, setExportDialogFormat] = useState<'csv' | 'json' | null>(null);
  const [budgetsDialogOpen, setBudgetsDialogOpen] = useState(false);
  const [budgetsStatus, setBudgetsStatus] = useState<GroupBudgetsStatusDTO | null>(null);
  const [budgetsRefreshTick, setBudgetsRefreshTick] = useState(0);
  const [compositionMode, setCompositionMode] = useState<CompositionChartMode>('bar');
  const [trendChartMode, setTrendChartMode] = useState<'total' | 'category'>('total');
  const [selectedDay, setSelectedDay] = useState('');
  const [activeMerchantKey, setActiveMerchantKey] = useState('');
  const [selectedMerchantLabel, setSelectedMerchantLabel] = useState('');
  const [merchantItemsState, setMerchantItemsState] = useState<{
    key: string;
    items: SpendingItemDTO[];
  } | null>(null);
  const [merchantItemsLoading, setMerchantItemsLoading] = useState(false);
  const [merchantItemsError, setMerchantItemsError] = useState('');
  const [merchantFetchRetryTick, setMerchantFetchRetryTick] = useState(0);
  const matchingSectionRef = useRef<HTMLElement | null>(null);
  const pendingScrollToMatchingRef = useRef(false);
  const trendsScrollerRef = useRef<HTMLDivElement | null>(null);

  const activePeriodKey =
    period === 'month'
      ? month
      : period === 'quarter'
        ? quarter
        : period === 'year'
          ? year
          : 'all_time';
  const effectiveInvolvedOnly = scope === 'group' ? involvedOnly : false;
  const merchantFetchKey = JSON.stringify([
    groupId ?? '',
    period,
    activePeriodKey,
    scope,
    effectiveInvolvedOnly,
    activeCategory.toLowerCase(),
    activeTag,
    activeUntagged,
  ]);

  useEffect(() => {
    setExportDialogFormat(null);
    setBudgetsDialogOpen(false);
    setBudgetsStatus(null);
  }, [groupId]);

  useEffect(() => {
    if (!groupId || viewMode === 'tags' || period !== 'month') {
      return;
    }
    const controller = new AbortController();
    api
      .getGroupBudgets(groupId, month, controller.signal)
      .then((res) => {
        if (!controller.signal.aborted) {
          setBudgetsStatus(res);
        }
      })
      .catch(() => {
        // Leave existing budget state unchanged on transient/offline failure.
      });
    return () => controller.abort();
  }, [groupId, viewMode, period, month, refreshTick, budgetsRefreshTick]);

  useEffect(() => {
    setCompositionMode('bar');
  }, [groupId, viewMode]);

  useEffect(() => {
    setSelectedDay('');
    setActiveMerchantKey('');
    setSelectedMerchantLabel('');
    setMerchantItemsState(null);
    setMerchantItemsError('');
    setMerchantItemsLoading(false);
    setMerchantFetchRetryTick(0);
  }, [groupId, viewMode, period, activePeriodKey, scope, effectiveInvolvedOnly]);

  const periodLabel = getPeriodHeadingLabel(period, month, quarter, year);
  const periodSubLabel = getPeriodSubLabel(period, month, quarter, summary);
  const isMyShare = scope === 'my_share';

  const sortedCategories = summary
    ? [...summary.by_category].sort((a, b) => {
        if (b.net_spend_minor !== a.net_spend_minor) {
          return b.net_spend_minor - a.net_spend_minor;
        }
        return a.category.localeCompare(b.category);
      })
    : [];

  const catColorInfo = buildCategoryColorMap(sortedCategories);

  const maxCatNet = Math.max(
    1,
    ...sortedCategories.map((c) => Math.max(0, c.net_spend_minor)),
  );

  const sortedTags = summary
    ? [...summary.by_tag].sort((a, b) => {
        if (b.net_spend_minor !== a.net_spend_minor) {
          return b.net_spend_minor - a.net_spend_minor;
        }
        if (Boolean(a.untagged) !== Boolean(b.untagged)) {
          return a.untagged ? 1 : -1;
        }
        return a.tag.localeCompare(b.tag);
      })
    : [];

  const maxTagNet = Math.max(
    1,
    ...sortedTags.map((t) => Math.max(0, t.net_spend_minor)),
  );

  const hasBreakdownFilter = Boolean(
    activeCategory || activeTag || activeUntagged || activeMerchantKey || selectedDay,
  );
  const hasActiveFilter = Boolean(
    activeCategory ||
      activeTag ||
      activeUntagged ||
      effectiveInvolvedOnly ||
      activeMerchantKey ||
      selectedDay,
  );
  const availableCategories = summary?.available_categories ?? [];
  const availableTags = summary?.available_tags ?? [];
  const showUntaggedChip = Boolean(summary?.has_untagged) || activeUntagged;
  const displayedCategories =
    activeCategory &&
    !availableCategories.some(
      (cat) => cat.toLowerCase() === activeCategory.toLowerCase(),
    )
      ? [activeCategory, ...availableCategories]
      : availableCategories;
  const displayedTags =
    !activeUntagged && activeTag && !availableTags.includes(activeTag)
      ? [activeTag, ...availableTags]
      : availableTags;
  const showTagsFilterGroup = displayedTags.length > 0 || showUntaggedChip;
  const realTagCount = sortedTags.filter((t) => !t.untagged).length;
  const hasUntaggedBar = sortedTags.some((t) => t.untagged);
  const tagCountLabel = hasUntaggedBar
    ? realTagCount === 0
      ? 'untagged only'
      : `${realTagCount} ${realTagCount === 1 ? 'tag' : 'tags'} + untagged`
    : `${realTagCount} ${realTagCount === 1 ? 'tag' : 'tags'}`;
  const summaryMatchesFilters = doesSpendingSummaryMatchFilters(
    summary,
    activePeriodKey,
    activeCategory,
    activeTag,
    activeUntagged,
    effectiveInvolvedOnly,
    period,
    scope,
  );
  const summaryMatchesPeriod = Boolean(
    summary &&
      summary.group_id === groupId &&
      (summary.period ?? 'month') === period &&
      summary.month === activePeriodKey,
  );
  const summaryHasItems =
    summaryMatchesFilters && Array.isArray(summary?.items);
  const needMerchantItemsFetch =
    viewMode === 'periods' &&
    Boolean(groupId) &&
    Boolean(activeMerchantKey || selectedDay) &&
    summaryMatchesFilters &&
    !summaryHasItems;

  const lastMerchantFetchRef = useRef<{ key: string; refreshTick: number; retryTick: number } | null>(null);

  useEffect(() => {
    if (!needMerchantItemsFetch || !groupId) {
      setMerchantItemsLoading(false);
      setMerchantItemsError('');
      return;
    }
    const prev = lastMerchantFetchRef.current;
    const sameKey = prev !== null && prev.key === merchantFetchKey;
    const isSilentRefresh =
      sameKey &&
      prev.refreshTick !== refreshTick &&
      prev.retryTick === merchantFetchRetryTick &&
      merchantItemsState?.key === merchantFetchKey;
    if (
      sameKey &&
      prev.refreshTick === refreshTick &&
      prev.retryTick === merchantFetchRetryTick &&
      merchantItemsState?.key === merchantFetchKey
    ) {
      setMerchantItemsLoading(false);
      setMerchantItemsError('');
      return;
    }
    lastMerchantFetchRef.current = {
      key: merchantFetchKey,
      refreshTick,
      retryTick: merchantFetchRetryTick,
    };
    const controller = new AbortController();
    if (!isSilentRefresh) {
      setMerchantItemsLoading(true);
      setMerchantItemsError('');
    }
    api
      .getSpending(
        groupId,
        month,
        {
          period,
          quarter,
          year,
          scope,
          trendMonths: 3,
          category: activeCategory,
          tag: activeTag,
          untagged: activeUntagged,
          involvedOnly: effectiveInvolvedOnly,
          includeItems: true,
        },
        controller.signal,
      )
      .then((res) => {
        if (!controller.signal.aborted) {
          setMerchantItemsState({
            key: merchantFetchKey,
            items: res.items ?? [],
          });
          setMerchantItemsLoading(false);
        }
      })
      .catch((err) => {
        if (!controller.signal.aborted && !isSilentRefresh) {
          setMerchantItemsError(
            err instanceof Error ? err.message : 'Failed to load filtered items.',
          );
          setMerchantItemsLoading(false);
        }
      });
    return () => controller.abort();
  }, [
    needMerchantItemsFetch,
    groupId,
    merchantItemsState?.key,
    merchantFetchKey,
    refreshTick,
    merchantFetchRetryTick,
    month,
    period,
    quarter,
    year,
    scope,
    activeCategory,
    activeTag,
    activeUntagged,
    effectiveInvolvedOnly,
  ]);

  const selectedMerchantName =
    activeMerchantKey && summaryMatchesFilters
      ? (summary?.top_merchants.find((m) => m.merchant_key === activeMerchantKey)
          ?.display_name ??
        (selectedMerchantLabel || activeMerchantKey))
      : selectedMerchantLabel || activeMerchantKey;

  const baseMatchingItems = summaryHasItems
    ? (summary?.items ?? null)
    : (activeMerchantKey || selectedDay) && merchantItemsState?.key === merchantFetchKey
      ? merchantItemsState.items
      : null;

  const matchingItems =
    baseMatchingItems === null
      ? null
      : baseMatchingItems.filter((item) => {
          if (activeMerchantKey && (item.merchant_key || '') !== activeMerchantKey) {
            return false;
          }
          if (selectedDay && item.date.slice(0, 10) !== selectedDay) {
            return false;
          }
          return true;
        });

  const matchingNetMinor =
    (activeMerchantKey || selectedDay) && matchingItems !== null
      ? computeSpendingItemsTotals(matchingItems).netMinor
      : (summary?.net_spend_minor ?? 0);

  const isEmptyPeriod =
    summary !== null &&
    summaryMatchesFilters &&
    summary.gross_spend_minor === 0 &&
    summary.confirmed_refunds_minor === 0 &&
    summary.pending_refunds_minor === 0;
  const showFilterCard =
    (summary !== null &&
      (displayedCategories.length > 0 ||
        showTagsFilterGroup ||
        scope === 'group' ||
        hasActiveFilter ||
        !isEmptyPeriod)) ||
    hasActiveFilter ||
    Boolean(error) ||
    loading;

  useEffect(() => {
    if (!hasBreakdownFilter || !pendingScrollToMatchingRef.current) {
      return;
    }
    const frame = window.requestAnimationFrame(() => {
      const el = matchingSectionRef.current;
      if (!el) {
        if (summaryMatchesFilters) {
          pendingScrollToMatchingRef.current = false;
        }
        return;
      }
      pendingScrollToMatchingRef.current = false;
      const rect = el.getBoundingClientRect();
      const inView = rect.top >= 0 && rect.top <= window.innerHeight * 0.7;
      if (!inView) {
        const reduced =
          typeof window.matchMedia === 'function' &&
          window.matchMedia('(prefers-reduced-motion: reduce)').matches;
        el.scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: 'start' });
      }
    });
    return () => window.cancelAnimationFrame(frame);
  }, [
    hasBreakdownFilter,
    activeCategory,
    activeTag,
    activeUntagged,
    activeMerchantKey,
    selectedDay,
    isEmptyPeriod,
    summaryMatchesFilters,
  ]);

  const handleBarSelectCategory = (category: string) => {
    const isSelected = activeCategory.toLowerCase() === category.toLowerCase();
    if (!isSelected) {
      pendingScrollToMatchingRef.current = true;
    }
    onSelectCategory(isSelected ? '' : category);
  };

  const handleBarSelectTagItem = (item: TagSpendingDTO) => {
    if (item.untagged) {
      if (!activeUntagged) {
        pendingScrollToMatchingRef.current = true;
      }
      onSelectUntagged(!activeUntagged);
      return;
    }
    const isSelected = !activeUntagged && activeTag === item.tag;
    if (!isSelected) {
      pendingScrollToMatchingRef.current = true;
    }
    onSelectTag(isSelected ? '' : item.tag);
  };

  const handleSelectMerchant = (merchantKey: string) => {
    setMerchantItemsError('');
    if (merchantKey && merchantKey !== activeMerchantKey) {
      pendingScrollToMatchingRef.current = true;
    }
    setActiveMerchantKey(merchantKey);
    if (!merchantKey) {
      setSelectedMerchantLabel('');
      return;
    }
    const matched = summaryMatchesFilters
      ? summary?.top_merchants.find((m) => m.merchant_key === merchantKey)
      : undefined;
    setSelectedMerchantLabel(matched?.display_name ?? merchantKey);
  };

  const handleSelectDay = (date: string) => {
    setMerchantItemsError('');
    if (date && date !== selectedDay) {
      pendingScrollToMatchingRef.current = true;
    }
    setSelectedDay(date);
  };

  const handleClearAllFilters = () => {
    setSelectedDay('');
    setActiveMerchantKey('');
    setSelectedMerchantLabel('');
    setMerchantItemsError('');
    onClearFilters();
  };

  const handlePrevPeriod = () => {
    if (period === 'month') {
      onChangeMonth(shiftYearMonth(month, -1));
    } else if (period === 'quarter') {
      onChangeQuarter(shiftYearQuarter(quarter, -1));
    } else if (period === 'year') {
      onChangeYear(shiftYear(year, -1));
    }
  };

  const handleNextPeriod = () => {
    if (period === 'month') {
      onChangeMonth(shiftYearMonth(month, 1));
    } else if (period === 'quarter') {
      onChangeQuarter(shiftYearQuarter(quarter, 1));
    } else if (period === 'year') {
      onChangeYear(shiftYear(year, 1));
    }
  };

  const handleTrendBucketClick = (bucket: SpendingTrendBucketDTO) => {
    if (bucket.granularity === 'year') {
      onDrillDownYear(bucket.key);
      return;
    }
    if (period === 'month') {
      onChangeMonth(bucket.key);
    } else {
      onDrillDownMonth(bucket.key);
    }
  };

  const activeFilterParts: string[] = [];
  if (isMyShare) {
    activeFilterParts.push('My Share');
  }
  if (activeCategory) {
    activeFilterParts.push(
      summaryMatchesFilters && summary?.active_category
        ? summary.active_category
        : activeCategory,
    );
  }
  if (activeUntagged) {
    activeFilterParts.push('No tag');
  } else if (activeTag) {
    activeFilterParts.push(
      `#${summaryMatchesFilters && summary?.active_tag ? summary.active_tag : activeTag}`,
    );
  }
  if (effectiveInvolvedOnly) {
    activeFilterParts.push('Involving you');
  }
  if (activeMerchantKey) {
    activeFilterParts.push(selectedMerchantName || activeMerchantKey);
  }
  if (selectedDay) {
    activeFilterParts.push(formatDateWithYear(selectedDay));
  }
  const activeFilterLabel = activeFilterParts.join(' · ');

  const renderMatchingItemRow = (item: SpendingItemDTO, isAllTime = false) => {
    const itemCurrency = item.currency || groupCurrency;
    const isRefund = item.kind === 'refund';
    const isConfirmedRefund = isRefund && item.refund_status === 'confirmed';
    const isPendingRefund = isRefund && item.refund_status === 'pending';

    const actorLabel = isRefund
      ? item.paid_by_user_id && item.paid_by_user_id === currentUserId
        ? 'Received by you'
        : `Received by ${item.paid_by_name || 'Someone'}`
      : item.paid_by_user_id && item.paid_by_user_id === currentUserId
        ? 'Paid by you'
        : `Paid by ${item.paid_by_name || 'Someone'}`;

    const fxBadge = !isRefund
      ? formatForeignBadge(
          item.original_amount_minor,
          item.original_currency,
          item.total_amount_minor ?? item.amount_minor,
          itemCurrency,
        )
      : null;

    const parentOutsidePeriod =
      !isAllTime &&
      isRefund &&
      isDateOutsidePeriod(
        item.parent_date,
        period,
        summary?.from_date,
        summary?.to_date,
      );
    const hasExpenseConfirmedRefund = !isRefund && (item.confirmed_refunds_minor ?? 0) > 0;
    const hasExpensePendingRefund = !isRefund && (item.pending_refunds_minor ?? 0) > 0;
    const hasTotalDiff =
      isMyShare &&
      item.total_amount_minor !== undefined &&
      item.total_amount_minor !== item.amount_minor;

    return (
      <article
        key={`${item.kind}-${item.id}`}
        className={`ledger-card spending-match-card${
          isConfirmedRefund
            ? ' ledger-card-refund-confirmed'
            : isPendingRefund
              ? ' ledger-card-refund-pending'
              : ''
        }`}
      >
        <button
          type="button"
          className="card-click"
          onClick={() => onOpenExpense(item.expense_id)}
        >
          <div className="card-main card-main-expense">
            <DateBadge date={item.date} />
            <div className="card-left">
              <div className="card-title-row">
                {isRefund ? (
                  <span>
                    <span aria-hidden="true">↩</span>{' '}
                    {formatRefundTitle(item.description, item.parent_description)}
                  </span>
                ) : (
                  (() => {
                    const { primary, secondary } = splitExpenseDisplay(
                      item.payee,
                      item.description,
                    );
                    return (
                      <span>
                        <span aria-hidden="true">
                          {resolveItemIcon(item.icon, item.category, groupCategoryIcons)}
                        </span>{' '}
                        {primary}
                        {secondary && (
                          <span className="card-meta" style={{ fontWeight: 500 }}>
                            {' '}· {secondary}
                          </span>
                        )}
                      </span>
                    );
                  })()
                )}
                {isConfirmedRefund && (
                  <span className="badge badge-ok">Confirmed refund</span>
                )}
                {isPendingRefund && (
                  <span className="badge badge-warn">Pending return</span>
                )}
                {isRefund && item.parent_deleted && (
                  <span className="badge badge-danger">Parent deleted</span>
                )}
                {fxBadge && (
                  <span
                    className="badge badge-fx tabular"
                    title={
                      item.fx_rate
                        ? `Rate: 1 ${item.original_currency} = ${item.fx_rate} ${itemCurrency}`
                        : undefined
                    }
                  >
                    {fxBadge}
                  </span>
                )}
                {item.category_breakdown && item.category_breakdown.length > 1 ? (
                  <span
                    className="badge badge-category badge-category-mixed tabular"
                    title={item.category_breakdown
                      .map((sl) => `${sl.category} ${formatMinor(sl.amount_minor, itemCurrency)}`)
                      .join(' · ')}
                  >
                    {item.category_breakdown
                      .map(
                        (sl) =>
                          `${resolveItemIcon('', sl.category, groupCategoryIcons)} ${sl.category} ${formatMinor(sl.amount_minor, itemCurrency)}`,
                      )
                      .join(' · ')}
                  </span>
                ) : item.category ? (
                  <span className="badge badge-category">{item.category}</span>
                ) : null}
              </div>

              <div className="card-meta spending-match-meta">
                <span>{actorLabel}</span>
                {hasTotalDiff && (
                  <>
                    {' · '}
                    <span className="tabular">
                      {isRefund ? 'Your credit' : 'Your share'} of{' '}
                      {formatMinor(item.total_amount_minor!, itemCurrency)}
                    </span>
                  </>
                )}
                {isRefund && item.parent_description && (
                  <>
                    {' · '}
                    <span>
                      Linked to {item.parent_description}
                      {parentOutsidePeriod && item.parent_date
                        ? ` (${formatDateWithYear(item.parent_date)})`
                        : ''}
                    </span>
                  </>
                )}
                {hasExpenseConfirmedRefund && (
                  <>
                    {' · '}
                    <span className="tone-pos tabular spending-match-inline-note">
                      -{formatMinor(item.confirmed_refunds_minor ?? 0, itemCurrency)}{' '}
                      {isMyShare ? 'credited' : 'refunded'}
                    </span>
                  </>
                )}
                {hasExpensePendingRefund && (
                  <>
                    {' · '}
                    <span className="tone-warn tabular spending-match-inline-note">
                      {formatMinor(item.pending_refunds_minor ?? 0, itemCurrency)} pending
                    </span>
                  </>
                )}
              </div>

              {item.tags.length > 0 && (
                <div className="spending-match-tags" aria-label="Tags">
                  {item.tags.map((tg) => (
                    <span key={tg} className="badge spending-match-tag">
                      #{tg}
                    </span>
                  ))}
                </div>
              )}
            </div>

            <div className="card-right card-right-expense">
              {(() => {
                const sliceMinor =
                  item.filtered_category_minor && item.filtered_category_minor > 0
                    ? item.filtered_category_minor
                    : null;
                const displayMinor = sliceMinor ?? item.amount_minor;
                return (
                  <>
                    <div
                      className={`card-amount tabular${
                        isConfirmedRefund
                          ? ' tone-pos'
                          : isPendingRefund
                            ? ' tone-warn'
                            : ''
                      }`}
                    >
                      {isConfirmedRefund
                        ? `-${formatMinor(displayMinor, itemCurrency)}`
                        : formatMinor(displayMinor, itemCurrency)}
                    </div>
                    {sliceMinor !== null ? (
                      <div className="card-meta tabular">
                        {isPendingRefund
                          ? `Excluded from net · of ${formatMinor(item.amount_minor, itemCurrency)}`
                          : isConfirmedRefund
                            ? `${isMyShare ? 'Credit' : 'Refund'} · of ${formatMinor(item.amount_minor, itemCurrency)}`
                            : `of ${formatMinor(item.amount_minor, itemCurrency)}`}
                      </div>
                    ) : isPendingRefund ? (
                      <div className="card-meta">Excluded from net</div>
                    ) : isConfirmedRefund ? (
                      <div className="card-meta">{isMyShare ? 'Credit' : 'Refund'}</div>
                    ) : null}
                  </>
                );
              })()}
            </div>
          </div>
        </button>
      </article>
    );
  };

  const trendBuckets = summary?.trends ?? [];
  const trendsMatchWindow = period !== 'month' || trendBuckets.length === trendMonths;
  const trendSummary = computeTrendBucketsSummary(trendBuckets);
  const trendScale = computeTrendBarScale(
    trendBuckets,
    trendSummary?.averageNetSpendMinor,
  );
  const stackedTrendData = buildStackedTrendData(trendBuckets);
  const showStackedBars = trendChartMode === 'category' && stackedTrendData.canStack;
  const showStackedConflictNote =
    trendChartMode === 'category' && stackedTrendData.hasNegativeConflict;
  let activeOrLatestTrendIdx = trendBuckets.findIndex((b) => b.is_active);
  if (activeOrLatestTrendIdx < 0) {
    for (let i = trendBuckets.length - 1; i >= 0; i -= 1) {
      if (trendBuckets[i].net_spend_minor !== 0) {
        activeOrLatestTrendIdx = i;
        break;
      }
    }
  }
  if (activeOrLatestTrendIdx < 0 && trendBuckets.length > 0) {
    activeOrLatestTrendIdx = trendBuckets.length - 1;
  }
  const trendAutoScrollKey = `${period}:${activePeriodKey}:${trendMonths}:${trendBuckets.length}:${activeOrLatestTrendIdx}`;

  useEffect(() => {
    if (
      viewMode !== 'periods' ||
      !summaryMatchesFilters ||
      !trendsMatchWindow ||
      activeOrLatestTrendIdx < 0
    ) {
      return;
    }
    const frame = window.requestAnimationFrame(() => {
      const scroller = trendsScrollerRef.current;
      if (!scroller || scroller.scrollWidth <= scroller.clientWidth + 1) {
        return;
      }
      const buttons = scroller.querySelectorAll<HTMLButtonElement>('.spending-trend-col');
      const targetBtn = buttons[activeOrLatestTrendIdx];
      if (!targetBtn) {
        return;
      }
      const scrollerRect = scroller.getBoundingClientRect();
      const btnRect = targetBtn.getBoundingClientRect();
      const btnOffsetLeft = btnRect.left - scrollerRect.left + scroller.scrollLeft;
      const centeredScrollLeft = btnOffsetLeft - (scroller.clientWidth - btnRect.width) / 2;
      const maxScroll = scroller.scrollWidth - scroller.clientWidth;
      scroller.scrollLeft = Math.max(0, Math.min(maxScroll, centeredScrollLeft));
    });
    return () => window.cancelAnimationFrame(frame);
  }, [
    viewMode,
    groupId,
    summaryMatchesFilters,
    trendsMatchWindow,
    activeOrLatestTrendIdx,
    trendAutoScrollKey,
  ]);

  const trendDelta = trendSummary
    ? formatTrendBucketDelta(
        trendSummary.deltaVsPriorMinor,
        trendSummary.deltaVsPriorPct,
        groupCurrency,
        trendSummary.comparisonUnit,
      )
    : null;
  const trendRangeLabel =
    trendBuckets.length >= 2
      ? `${trendBuckets[0].full_label} – ${trendBuckets[trendBuckets.length - 1].full_label}`
      : trendBuckets.length === 1
        ? trendBuckets[0].full_label
        : '';
  const trendAvgLabel =
    period === 'all_time'
      ? 'Annual avg:'
      : period === 'quarter'
        ? 'Quarter monthly avg:'
        : `${trendBuckets.length}-month avg:`;
  const trendHint =
    period === 'all_time'
      ? `Net spend per year${isMyShare ? ' (your share)' : ''}. Select any year bar to inspect its monthly breakdown.`
      : period === 'month'
        ? `Net spend per month${isMyShare ? ' (your share)' : ''} (confirmed refunds subtracted). Select any bar to inspect that month.`
        : `Net spend per month${isMyShare ? ' (your share)' : ''}${period === 'year' ? ' (Jan–Dec)' : ''}. Select any bar to drill into that month.`;
  const trendCaption =
    period === 'all_time'
      ? `Yearly net spend across ${trendBuckets.length} ${trendBuckets.length === 1 ? 'year' : 'years'}.`
      : period === 'quarter'
        ? `Monthly net spend for ${periodLabel}.`
        : period === 'year'
          ? `Monthly net spend for ${periodLabel} (January through December).`
          : `Monthly net spend for the ${trendBuckets.length}-month window ending in ${periodLabel}.`;

  const showTrendsCard =
    Boolean(groupId) &&
    (loading || (trendBuckets.length > 0 && ((summaryMatchesFilters && trendsMatchWindow) || !error)));
  const showSummarySections = Boolean(summary && (summaryMatchesFilters || !error));
  const isStaleSummary = !summaryMatchesFilters && loading;
  const emptyContextLabel =
    period === 'all_time'
      ? 'all time'
      : period === 'month'
        ? `${periodLabel} (${month})`
        : periodLabel;

  const isTagsView = viewMode === 'tags';
  const headingTitle = isTagsView ? 'Tag Spending Summaries' : PERIOD_TITLES[period];
  const headingSubtitle = isTagsView
    ? isMyShare
      ? 'All-time your owed share minus confirmed refund credits by tag'
      : 'All-time gross spend minus confirmed linked refunds by tag'
    : getPeriodSubtitle(period, scope);

  return (
    <section className="stack-md" aria-labelledby="spending-heading">
      <div className="card spending-header-card stack-sm">
        <div className="spending-header-row">
          <div>
            <h2 id="spending-heading" className="spending-title">
              {headingTitle}
            </h2>
            <p className="card-meta" style={{ margin: '0.15rem 0 0' }}>
              {headingSubtitle}
            </p>
          </div>

          <div className="spending-header-controls">
            <div
              className="spending-segmented"
              role="group"
              aria-label="Spending view mode"
            >
              {SPENDING_VIEW_MODE_OPTIONS.map((opt) => (
                <button
                  key={opt.value}
                  type="button"
                  className="spending-segmented-btn"
                  aria-pressed={viewMode === opt.value}
                  onClick={() => onChangeViewMode(opt.value)}
                >
                  {opt.label}
                </button>
              ))}
            </div>

            <div
              className="spending-segmented"
              role="group"
              aria-label="Spending scope"
            >
              {SPENDING_SCOPE_OPTIONS.map((opt) => (
                <button
                  key={opt.value}
                  type="button"
                  className="spending-segmented-btn"
                  aria-pressed={scope === opt.value}
                  onClick={() => onChangeScope(opt.value)}
                >
                  {opt.label}
                </button>
              ))}
            </div>

            {!isTagsView && groupId && (
              <div className="export-actions" role="group" aria-label="Budgets and export spending report">
                <button
                  type="button"
                  className="btn btn-sm"
                  aria-haspopup="dialog"
                  disabled={offline}
                  title={offline ? 'Requires an internet connection' : undefined}
                  onClick={() => setBudgetsDialogOpen(true)}
                >
                  Budgets
                </button>
                <button
                  type="button"
                  className="btn btn-sm"
                  aria-haspopup="dialog"
                  disabled={offline}
                  title={offline ? 'Requires an internet connection' : undefined}
                  onClick={() => setExportDialogFormat('csv')}
                >
                  Export CSV
                </button>
                <button
                  type="button"
                  className="btn btn-sm"
                  aria-haspopup="dialog"
                  disabled={offline}
                  title={offline ? 'Requires an internet connection' : undefined}
                  onClick={() => setExportDialogFormat('json')}
                >
                  Export JSON
                </button>
              </div>
            )}
          </div>
        </div>

        {!isTagsView && (
          <div className="spending-period-toolbar">
            <div
              className="spending-segmented spending-period-toggle"
              role="group"
              aria-label="Spending period"
            >
              {SPENDING_PERIOD_OPTIONS.map((opt) => (
                <button
                  key={opt.value}
                  type="button"
                  className="spending-segmented-btn"
                  aria-pressed={period === opt.value}
                  onClick={() => onChangePeriod(opt.value)}
                >
                  {opt.label}
                </button>
              ))}
            </div>

            {period === 'all_time' ? (
              <div
                className="month-picker spending-period-static"
                role="region"
                aria-label="Selected period"
              >
                <div className="month-picker-label">
                  <strong>{periodLabel}</strong>
                  <span className="mono muted">{periodSubLabel}</span>
                </div>
              </div>
            ) : (
              <div
                className="month-picker"
                role="group"
                aria-label={`Select ${period}`}
              >
                <button
                  type="button"
                  className="btn btn-sm"
                  aria-label={`Previous ${period}`}
                  onClick={handlePrevPeriod}
                >
                  ‹
                </button>
                <div className="month-picker-label">
                  <strong>{periodLabel}</strong>
                  <span className="mono muted">{periodSubLabel}</span>
                </div>
                <button
                  type="button"
                  className="btn btn-sm"
                  aria-label={`Next ${period}`}
                  onClick={handleNextPeriod}
                >
                  ›
                </button>
              </div>
            )}
          </div>
        )}
      </div>

      {isTagsView ? (
        <SpendingTagsView
          groupId={groupId}
          groupCurrency={groupCurrency}
          categoryIcons={groupCategoryIcons}
          currentUserId={currentUserId}
          scope={scope}
          activeTag={activeTag}
          activeUntagged={activeUntagged}
          onSelectTag={onSelectTag}
          onSelectUntagged={onSelectUntagged}
          onAutoSelectTag={onAutoSelectTag}
          onOpenExpense={onOpenExpense}
          refreshTick={refreshTick}
          renderItem={(item) => renderMatchingItemRow(item, true)}
        />
      ) : (
        <>
          {error && (
            <div className="alert alert-danger" role="alert">
              {error}
            </div>
          )}

      {loading && !summary ? (
        <div className="card">
          <p className="muted" style={{ margin: 0 }}>
            Loading spending summary…
          </p>
        </div>
      ) : showSummarySections && summary ? (
        <div
          className={`spending-stat-grid spending-stale-region${isStaleSummary ? ' is-loading' : ''}`}
          aria-busy={isStaleSummary ? true : undefined}
        >
          <article className="card spending-stat-card">
            <div className="spending-stat-label">Gross Spend</div>
            <div className="spending-stat-value mono tabular">
              {formatMinor(summary.gross_spend_minor, groupCurrency)}
            </div>
            <div className="spending-stat-sub">
              {isMyShare
                ? 'Your owed share of expenses'
                : effectiveInvolvedOnly
                  ? 'Expenses involving you'
                  : 'Non-deleted expenses'}
            </div>
          </article>

          <article className="card spending-stat-card">
            <div className="spending-stat-label">Confirmed Refunds</div>
            <div className="spending-stat-value mono tabular tone-pos">
              {summary.confirmed_refunds_minor > 0
                ? `-${formatMinor(summary.confirmed_refunds_minor, groupCurrency)}`
                : formatMinor(0, groupCurrency)}
            </div>
            <div className="spending-stat-sub">
              {isMyShare ? 'Your credited refund share' : 'Subtracted from Net Spend'}
            </div>
          </article>

          <article className="card spending-stat-card spending-stat-card-net">
            <div className="spending-stat-label">Net Spend</div>
            <div className="spending-stat-value mono tabular">
              {formatMinor(summary.net_spend_minor, groupCurrency)}
            </div>
            <div className="spending-stat-sub">
              {isMyShare ? 'Your share minus credits' : 'Gross minus Confirmed'}
            </div>
          </article>

          <article className="card spending-stat-card">
            <div className="spending-stat-label">Pending Returns</div>
            <div className="spending-stat-value mono tabular tone-warn">
              {formatMinor(summary.pending_refunds_minor, groupCurrency)}
            </div>
            <div className="spending-stat-sub">
              {isMyShare ? 'Your pending credits (excluded)' : 'Excluded from Net Spend'}
            </div>
          </article>
        </div>
      ) : null}

      {!isTagsView &&
        period === 'month' &&
        budgetsStatus &&
        budgetsStatus.group_id === groupId &&
        budgetsStatus.month === month &&
        budgetsStatus.has_budgets && (
          <SpendingBudgetsSection
            status={budgetsStatus}
            groupCategoryIcons={groupCategoryIcons}
            onEdit={() => setBudgetsDialogOpen(true)}
            onSelectCategory={handleBarSelectCategory}
            offline={offline}
          />
        )}

      {showSummarySections && summary && summaryMatchesFilters && summary.insights && (
        <SpendingInsightsStrip
          insights={summary.insights}
          netSpendMinor={summary.net_spend_minor}
          groupCurrency={groupCurrency}
          groupCategoryIcons={groupCategoryIcons}
          onSelectCategory={handleBarSelectCategory}
        />
      )}

      {showSummarySections &&
        summary &&
        summaryMatchesPeriod &&
        (period === 'quarter' || period === 'year' || period === 'all_time') &&
        summary.wrapped && (
          <div
            className={`spending-stale-region${isStaleSummary ? ' is-loading' : ''}`}
            aria-busy={isStaleSummary ? true : undefined}
          >
            <SpendingWrappedCard
              wrapped={summary.wrapped}
              contextLabel={periodLabel}
              groupCurrency={groupCurrency}
              groupCategoryIcons={groupCategoryIcons}
              currentUserId={currentUserId}
              isMyShare={isMyShare}
              showByMember={true}
              onOpenExpense={onOpenExpense}
            />
          </div>
        )}

      {showTrendsCard && (
        <article
          className={`card stack-sm spending-trends-card${loading && summary ? ' is-refreshing' : ''}`}
          aria-labelledby="spending-trends-heading"
          aria-busy={loading}
        >
          <div className="spending-trends-header">
            <div>
              <h3 id="spending-trends-heading" className="history-heading">
                Spending Trends
              </h3>
              {trendRangeLabel && (
                <p className="spending-trends-range muted">{trendRangeLabel}</p>
              )}
            </div>

            <div className="spending-trends-controls">
              {(stackedTrendData.canStack || stackedTrendData.hasNegativeConflict) && (
                <div
                  className="spending-segmented spending-trends-mode-toggle"
                  role="group"
                  aria-label="Trend bar breakdown"
                >
                  <button
                    type="button"
                    className="spending-segmented-btn spending-trends-mode-btn"
                    aria-pressed={trendChartMode === 'total'}
                    onClick={() => setTrendChartMode('total')}
                  >
                    Total
                  </button>
                  <button
                    type="button"
                    className="spending-segmented-btn spending-trends-mode-btn"
                    aria-pressed={trendChartMode === 'category'}
                    onClick={() => setTrendChartMode('category')}
                  >
                    By Category
                  </button>
                </div>
              )}

              {period === 'month' && (
                <div
                  className="spending-trends-window"
                  role="group"
                  aria-label="Trend window"
                >
                  {TREND_WINDOW_OPTIONS.map((win) => (
                    <button
                      key={win}
                      type="button"
                      className="chip spending-trends-window-btn"
                      aria-pressed={trendMonths === win}
                      onClick={() => onChangeTrendMonths(win)}
                    >
                      {win}M
                    </button>
                  ))}
                </div>
              )}
            </div>
          </div>

          {loading && !summary ? (
            <p className="muted spending-trends-empty">Loading spending trends…</p>
          ) : trendBuckets.length > 0 ? (
            <>
              {trendSummary && (
                <div className="spending-trends-summary">
                  <span className="spending-trends-avg">
                    <span className="muted">{trendAvgLabel}</span>
                    <strong className="mono tabular">
                      {formatMinor(trendSummary.averageNetSpendMinor, groupCurrency)}
                    </strong>
                  </span>
                  {trendDelta && (
                    <span
                      className={`spending-trends-delta tabular${
                        trendDelta.direction === 'down'
                          ? ' tone-pos'
                          : trendDelta.direction === 'up'
                            ? ' tone-neg'
                            : ' muted'
                      }`}
                    >
                      <span aria-hidden="true">{trendDelta.symbol}</span>{' '}
                      {trendDelta.label}
                    </span>
                  )}
                </div>
              )}

              {showStackedConflictNote && (
                <p className="hint spending-trends-zero-note" role="status">
                  Stacked category view is unavailable when any period or category has negative net spend (refunds exceed spend). Showing total bars.
                </p>
              )}

              {!trendScale.hasAnyValue && (
                <p className="spending-trends-zero-note muted">
                  All periods in this view have {formatMinor(0, groupCurrency)} net spend.
                </p>
              )}

              <figure className="spending-trends-figure">
                <figcaption className="visually-hidden">{trendCaption}</figcaption>

                <div
                  ref={trendsScrollerRef}
                  className="spending-trends-scroller"
                  role="region"
                  tabIndex={0}
                  aria-label={`${period === 'all_time' ? 'Yearly' : 'Monthly'} net spend chart scroll region`}
                >
                  <div
                    className={`spending-trends-chart spending-trends-chart-dynamic${
                      period === 'all_time' ? ' is-yearly' : ''
                    }${
                      trendBuckets.length >= 10
                        ? ' is-dense'
                        : trendBuckets.length >= 6
                          ? ' is-medium'
                          : ''
                    }${trendScale.hasNegative ? ' has-negative' : ''}`}
                    style={{ '--trend-count': trendBuckets.length } as CSSProperties}
                    role="group"
                    aria-label={`${period === 'all_time' ? 'Yearly' : 'Monthly'} net spend bar chart (${trendBuckets.length} bars)`}
                  >
                    {trendScale.hasAnyValue &&
                      trendScale.avgLineBottomPct !== null &&
                      trendSummary && (
                        <div className="spending-trend-avg-layer" aria-hidden="true">
                          <div
                            className={`spending-trend-avg-line${
                              trendScale.avgLineBottomPct > 85 ? ' is-near-top' : ''
                            }`}
                            style={{ insetBlockEnd: `${trendScale.avgLineBottomPct}%` }}
                          >
                            <span className="spending-trend-avg-pill mono tabular">
                              Avg{' '}
                              {formatCompactTrendAmount(
                                trendSummary.averageNetSpendMinor,
                                groupCurrency,
                              )}
                            </span>
                          </div>
                        </div>
                      )}
                    {trendBuckets.map((bucket, idx) => {
                      const geom = trendScale.bars[idx];
                      const isSelected = Boolean(bucket.is_active);
                      const compactVal = formatCompactTrendAmount(
                        bucket.net_spend_minor,
                        groupCurrency,
                      );
                      const stackedSegs = showStackedBars
                        ? (stackedTrendData.segmentsByBucketKey[bucket.key] ?? [])
                        : [];
                      const baseAriaLabel = buildTrendBucketAriaLabel(
                        bucket,
                        groupCurrency,
                        isMyShare,
                      );
                      const ariaLabel =
                        showStackedBars && stackedSegs.length > 0
                          ? `${baseAriaLabel}. Breakdown: ${stackedSegs
                              .map((seg) => `${seg.label} ${formatMinor(seg.amountMinor, groupCurrency)}`)
                              .join(', ')}`
                          : baseAriaLabel;
                      const initialLabel =
                        bucket.granularity === 'year'
                          ? `'${bucket.key.slice(2)}`
                          : bucket.label.slice(0, 1);

                      return (
                        <button
                          key={bucket.key}
                          type="button"
                          className={`spending-trend-col${isSelected ? ' is-selected' : ''}${
                            geom.isNegative ? ' is-negative' : ''
                          }${geom.isZero ? ' is-zero' : ''}`}
                          style={{ gridColumn: idx + 1 }}
                          aria-pressed={period === 'month' ? isSelected : undefined}
                          aria-label={ariaLabel}
                          title={ariaLabel}
                          onClick={() => handleTrendBucketClick(bucket)}
                        >
                          <span
                            className="spending-trend-value mono tabular"
                            aria-hidden="true"
                          >
                            {compactVal}
                          </span>

                          <span className="spending-trend-plot" aria-hidden="true">
                            <span
                              className="spending-trend-pos-zone"
                              style={{ flexGrow: Math.max(0, trendScale.posZonePct) }}
                            >
                              {geom.isPositive &&
                                (showStackedBars && stackedSegs.length > 0 ? (
                                  <span
                                    className="spending-trend-bar spending-trend-bar-pos spending-trend-bar-stacked"
                                    style={{ blockSize: `${geom.posPct}%` }}
                                  >
                                    {stackedSegs.map((seg) => (
                                      <span
                                        key={seg.key}
                                        className="spending-trend-seg"
                                        style={{
                                          flexGrow: Math.max(0.001, seg.amountMinor),
                                          backgroundColor: categoryColorVar(seg.colorToken),
                                        }}
                                      />
                                    ))}
                                  </span>
                                ) : (
                                  <span
                                    className="spending-trend-bar spending-trend-bar-pos"
                                    style={{ blockSize: `${geom.posPct}%` }}
                                  />
                                ))}
                              {!trendScale.hasNegative && geom.isZero && (
                                <span className="spending-trend-bar spending-trend-bar-zero" />
                              )}
                            </span>

                            {trendScale.hasNegative && (
                              <span
                                className="spending-trend-neg-zone"
                                style={{ flexGrow: Math.max(0, trendScale.negZonePct) }}
                              >
                                {geom.isNegative && (
                                  <span
                                    className="spending-trend-bar spending-trend-bar-neg"
                                    style={{ blockSize: `${geom.negPct}%` }}
                                  />
                                )}
                                {geom.isZero && (
                                  <span className="spending-trend-bar spending-trend-bar-zero-mid" />
                                )}
                              </span>
                            )}
                          </span>

                          <span className="spending-trend-month" aria-hidden="true">
                            <span className="spending-trend-month-full">
                              {bucket.label}
                            </span>
                            {trendBuckets.length >= 10 && (
                              <span className="spending-trend-month-compact">
                                {initialLabel}
                              </span>
                            )}
                          </span>
                        </button>
                      );
                    })}
                  </div>
                </div>
              </figure>

              {showStackedBars && stackedTrendData.legend.length > 0 && (
                <ul className="spending-trend-legend" role="list" aria-label="Stacked category colors">
                  {stackedTrendData.legend.map((item) => (
                    <li key={item.key} className="spending-trend-legend-item">
                      <span
                        className="spending-comp-swatch"
                        style={{ backgroundColor: categoryColorVar(item.colorToken) }}
                        aria-hidden="true"
                      />
                      {!item.isOther && (
                        <span aria-hidden="true">
                          {resolveCategoryIcon(item.label, groupCategoryIcons)}
                        </span>
                      )}
                      <span>{item.label}</span>
                      <span className="hint mono tabular">
                        {formatCompactTrendAmount(item.totalMinor, groupCurrency)}
                      </span>
                    </li>
                  ))}
                </ul>
              )}

              <p className="hint" style={{ margin: 0 }}>
                {trendHint}
              </p>
            </>
          ) : null}
        </article>
      )}

      {showSummarySections && summary && summaryMatchesPeriod && period === 'month' && (
        <div
          className={`spending-stale-region${isStaleSummary ? ' is-loading' : ''}`}
          aria-busy={isStaleSummary ? true : undefined}
        >
          <SpendingCalendarHeatmap
            month={month}
            dailyNet={summary.daily_net}
            groupCurrency={groupCurrency}
            isMyShare={isMyShare}
            selectedDate={selectedDay}
            onSelectDate={handleSelectDay}
          />
        </div>
      )}

      {showFilterCard && (
        <div className="card spending-filters-card stack-sm">
          <div className="flex-between">
            <span className="spending-filter-heading">Filter Breakdown</span>
            {hasActiveFilter && (
              <button
                type="button"
                className="btn btn-sm"
                onClick={handleClearAllFilters}
              >
                Clear filters
              </button>
            )}
          </div>

          {scope === 'group' && (
            <div className="spending-filter-group">
              <span className="spending-filter-label">Participation</span>
              <div
                className="tag-chips"
                role="group"
                aria-label="Filter group spending by involvement"
              >
                <button
                  type="button"
                  className="chip"
                  aria-pressed={!involvedOnly}
                  onClick={() => onChangeInvolvedOnly(false)}
                >
                  All group spending
                </button>
                <button
                  type="button"
                  className="chip"
                  aria-pressed={involvedOnly}
                  onClick={() => onChangeInvolvedOnly(true)}
                >
                  Involving me
                </button>
              </div>
            </div>
          )}

          {displayedCategories.length > 0 && (
            <div className="spending-filter-group">
              <span className="spending-filter-label">Category</span>
              <div
                className="tag-chips"
                role="group"
                aria-label="Filter spending by category"
              >
                {displayedCategories.map((cat) => {
                  const pressed =
                    activeCategory.toLowerCase() === cat.toLowerCase();
                  return (
                    <button
                      key={cat}
                      type="button"
                      className="chip chip-category"
                      aria-pressed={pressed}
                      onClick={() => onSelectCategory(pressed ? '' : cat)}
                    >
                      {cat}
                    </button>
                  );
                })}
              </div>
            </div>
          )}

          {showTagsFilterGroup && (
            <div className="spending-filter-group">
              <span className="spending-filter-label">Tags</span>
              <div
                className="tag-chips"
                role="group"
                aria-label="Filter spending by tag"
              >
                {displayedTags.map((tag) => {
                  const pressed = !activeUntagged && activeTag === tag;
                  return (
                    <button
                      key={tag}
                      type="button"
                      className="chip"
                      aria-pressed={pressed}
                      onClick={() => onSelectTag(pressed ? '' : tag)}
                    >
                      #{tag}
                    </button>
                  );
                })}
                {showUntaggedChip && (
                  <button
                    type="button"
                    className="chip chip-untagged"
                    aria-pressed={activeUntagged}
                    onClick={() => onSelectUntagged(!activeUntagged)}
                  >
                    No tag
                  </button>
                )}
              </div>
            </div>
          )}
        </div>
      )}

      {showSummarySections && summary ? (
        <div
          className={`stack-md spending-stale-region${isStaleSummary ? ' is-loading' : ''}`}
          aria-busy={isStaleSummary ? true : undefined}
        >
          {isEmptyPeriod ? (
            <div className="empty-cycle">
              {isMyShare && hasBreakdownFilter
                ? `No expenses or refund credits in your share match the selected filter for ${emptyContextLabel}.`
                : isMyShare
                  ? `No expenses or refund credits recorded for your share in ${emptyContextLabel}.`
                  : effectiveInvolvedOnly && hasBreakdownFilter
                    ? `No expenses or refunds involving you match the selected filter for ${emptyContextLabel}.`
                    : effectiveInvolvedOnly
                      ? `No expenses or refunds involving you recorded for ${emptyContextLabel}.`
                      : hasBreakdownFilter
                        ? `No expenses or refunds match the selected filter for ${emptyContextLabel}.`
                        : `No expenses or refunds recorded for ${emptyContextLabel}.`}
            </div>
          ) : (
            <>
              {hasBreakdownFilter && (
                <article
                  id="spending-matching-section"
                  ref={matchingSectionRef}
                  className="card stack-md spending-matching-card"
                  aria-labelledby="spending-matching-heading"
                >
                  <div className="spending-matching-header">
                    <div>
                      <h3 id="spending-matching-heading" className="history-heading">
                        Matching Expenses &amp; Refunds
                      </h3>
                      <p className="card-meta" style={{ margin: '0.15rem 0 0' }}>
                        {activeFilterLabel} · {periodLabel}
                      </p>
                    </div>
                    <div className="spending-slices-actions">
                      {selectedDay && (
                        <button
                          type="button"
                          className="btn btn-sm"
                          onClick={() => handleSelectDay('')}
                        >
                          Clear day
                        </button>
                      )}
                      {activeMerchantKey && (
                        <button
                          type="button"
                          className="btn btn-sm"
                          onClick={() => handleSelectMerchant('')}
                        >
                          Clear merchant
                        </button>
                      )}
                      {matchingItems && (
                        <div className="spending-matching-summary mono tabular">
                          <span className="hint">
                            {formatSpendingItemsCount(matchingItems)}
                          </span>
                          <strong>
                            Net {formatMinor(matchingNetMinor, groupCurrency)}
                          </strong>
                        </div>
                      )}
                    </div>
                  </div>

                  {!matchingItems ? (
                    loading || merchantItemsLoading ? (
                      <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
                        Loading matching expenses…
                      </p>
                    ) : merchantItemsError && !error ? (
                      <div className="spending-slices-head" style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
                        <p className="muted" role="alert" style={{ margin: 0, fontSize: '0.85rem' }}>
                          {merchantItemsError}
                        </p>
                        <div className="spending-slices-actions">
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => {
                              setMerchantItemsError('');
                              setMerchantFetchRetryTick((n) => n + 1);
                            }}
                          >
                            Retry
                          </button>
                        </div>
                      </div>
                    ) : error ? (
                      <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
                        Unable to load matching expenses for the selected filter.
                      </p>
                    ) : (
                      <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
                        No matching expenses available.
                      </p>
                    )
                  ) : matchingItems.length === 0 ? (
                    <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
                      No expenses or refunds match {activeFilterLabel} in {periodLabel}.
                    </p>
                  ) : (
                    <div className={`feed-list spending-match-list${loading || merchantItemsLoading ? ' is-refreshing' : ''}`}>
                      {matchingItems.map((item) => renderMatchingItemRow(item, false))}
                    </div>
                  )}
                </article>
              )}

              {summaryMatchesFilters && (
                <SpendingSlicesCards
                  sharedVsPersonal={summary.shared_vs_personal}
                  fixedVsVariable={summary.fixed_vs_variable}
                  topMerchants={summary.top_merchants}
                  groupCurrency={groupCurrency}
                  isMyShare={isMyShare}
                  periodLabel={periodLabel}
                  activeMerchantKey={activeMerchantKey}
                  onSelectMerchant={handleSelectMerchant}
                />
              )}

              <article className="card stack-md">
                <div className="flex-between">
                  <h3 className="history-heading">Category Breakdown</h3>
                  <span className="hint tabular">
                    {sortedCategories.length}{' '}
                    {sortedCategories.length === 1 ? 'category' : 'categories'}
                  </span>
                </div>

                {summaryMatchesPeriod && sortedCategories.length > 0 && (
                  <SpendingCompositionChart
                    colorInfo={catColorInfo}
                    totalNetMinor={summary.net_spend_minor}
                    groupCurrency={groupCurrency}
                    groupCategoryIcons={groupCategoryIcons}
                    activeCategory={activeCategory}
                    onSelectCategory={handleBarSelectCategory}
                    mode={compositionMode}
                    onModeChange={setCompositionMode}
                  />
                )}

                {sortedCategories.length === 0 ? (
                  <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
                    No categorized spending in {periodLabel}.
                  </p>
                ) : (
                  <div className="spending-tag-list">
                    {sortedCategories.map((item) => {
                      const pct = Math.max(
                        0,
                        Math.min(
                          100,
                          Math.round(
                            (Math.max(0, item.net_spend_minor) / maxCatNet) * 100,
                          ),
                        ),
                      );
                      const sharePct = computeCategorySharePct(
                        item.net_spend_minor,
                        summary.net_spend_minor,
                        catColorInfo.hasNegative,
                      );
                      const catToken =
                        catColorInfo.colorByKey.get(normalizeCategoryColorKey(item.category)) ??
                        'cat-other';
                      const catColor = categoryColorVar(catToken);
                      const catIcon = resolveCategoryIcon(item.category, groupCategoryIcons);
                      const isSelected =
                        activeCategory.toLowerCase() === item.category.toLowerCase();
                      return (
                        <button
                          key={item.category}
                          type="button"
                          className={`spending-tag-row spending-bar-btn${isSelected ? ' is-selected' : ''}`}
                          aria-pressed={isSelected}
                          onClick={() => handleBarSelectCategory(item.category)}
                        >
                          <div className="spending-tag-head">
                            <span className="spending-tag-name spending-cat-name-enriched">
                              <span
                                className="spending-cat-swatch"
                                style={{ backgroundColor: catColor }}
                                aria-hidden="true"
                              />
                              <span aria-hidden="true">{catIcon}</span>
                              <span>{item.category}</span>
                            </span>
                            <span className="spending-tag-amounts mono tabular">
                              <strong>{formatMinor(item.net_spend_minor, groupCurrency)}</strong>{' '}
                              {sharePct !== null && (
                                <span className="hint spending-tag-callout tabular">
                                  {sharePct}%
                                </span>
                              )}
                              {summaryMatchesFilters &&
                                item.delta_minor !== undefined &&
                                item.delta_minor !== 0 && (
                                  <span
                                    className={`spending-tag-callout spending-cat-delta tabular ${
                                      item.delta_minor > 0 ? 'tone-neg' : 'tone-pos'
                                    }`}
                                    title={
                                      summary.insights?.prior_period_label
                                        ? `vs ${formatMinor(item.prior_net_minor ?? 0, groupCurrency)} in ${summary.insights.prior_period_label}`
                                        : undefined
                                    }
                                  >
                                    <span aria-hidden="true">
                                      {item.delta_minor > 0 ? '▲' : '▼'}
                                    </span>{' '}
                                    <span className="visually-hidden">
                                      {item.delta_minor > 0 ? 'increased by ' : 'decreased by '}
                                    </span>
                                    <span aria-hidden="true">
                                      {item.delta_minor > 0 ? '+' : '-'}
                                    </span>
                                    {formatMinor(Math.abs(item.delta_minor), groupCurrency)}
                                    {summary.insights?.prior_period_label ? (
                                      <span className="visually-hidden">
                                        {' '}
                                        vs {summary.insights.prior_period_label}
                                      </span>
                                    ) : null}
                                  </span>
                                )}
                              {item.confirmed_refunds_minor > 0 && (
                                <span className="tone-pos spending-tag-callout">
                                  (after -{formatMinor(item.confirmed_refunds_minor, groupCurrency)} {isMyShare ? 'credit' : 'refund'})
                                </span>
                              )}
                              {item.pending_refunds_minor > 0 && (
                                <span className="tone-warn spending-tag-callout">
                                  ({formatMinor(item.pending_refunds_minor, groupCurrency)} pending)
                                </span>
                              )}
                            </span>
                          </div>
                          <div className="spending-bar-track" aria-hidden="true">
                            <div
                              className="spending-bar-fill spending-bar-fill-category"
                              style={{ inlineSize: `${pct}%`, backgroundColor: catColor }}
                            />
                          </div>
                        </button>
                      );
                    })}
                  </div>
                )}

                <p className="hint" style={{ margin: 0 }}>
                  Line items on mixed receipts are allocated proportionally with tax and tip, so Category Breakdown sums directly to Net Spend. Click any bar to filter.
                </p>
              </article>

              <article className="card stack-md">
                <div className="flex-between">
                  <h3 className="history-heading">Tag Breakdown</h3>
                  <span className="hint tabular">
                    {tagCountLabel}
                  </span>
                </div>

                {sortedTags.length === 0 ? (
                  <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
                    No tagged expenses in {periodLabel}. Add tags to expenses to see tag rollups.
                  </p>
                ) : (
                  <div className="spending-tag-list">
                    {sortedTags.map((item) => {
                      const pct = Math.max(
                        0,
                        Math.min(
                          100,
                          Math.round((Math.max(0, item.net_spend_minor) / maxTagNet) * 100),
                        ),
                      );
                      const isUntaggedItem = Boolean(item.untagged);
                      const isSelected = isUntaggedItem
                        ? activeUntagged
                        : !activeUntagged && activeTag === item.tag;
                      const rowKey = isUntaggedItem ? '__untagged__' : `tag:${item.tag}`;
                      return (
                        <button
                          key={rowKey}
                          type="button"
                          className={`spending-tag-row spending-bar-btn${isSelected ? ' is-selected' : ''}`}
                          aria-pressed={isSelected}
                          onClick={() => handleBarSelectTagItem(item)}
                        >
                          <div className="spending-tag-head">
                            <span
                              className={`spending-tag-name${
                                isUntaggedItem ? ' spending-tag-name-untagged' : ''
                              }`}
                            >
                              {isUntaggedItem ? 'No tag' : `#${item.tag}`}
                            </span>
                            <span className="spending-tag-amounts mono tabular">
                              <strong>{formatMinor(item.net_spend_minor, groupCurrency)}</strong>
                              {item.confirmed_refunds_minor > 0 && (
                                <span className="tone-pos spending-tag-callout">
                                  (after -{formatMinor(item.confirmed_refunds_minor, groupCurrency)} {isMyShare ? 'credit' : 'refund'})
                                </span>
                              )}
                              {item.pending_refunds_minor > 0 && (
                                <span className="tone-warn spending-tag-callout">
                                  ({formatMinor(item.pending_refunds_minor, groupCurrency)} pending)
                                </span>
                              )}
                            </span>
                          </div>
                          <div className="spending-bar-track" aria-hidden="true">
                            <div
                              className={`spending-bar-fill${
                                isUntaggedItem ? ' spending-bar-fill-untagged' : ''
                              }`}
                              style={{ inlineSize: `${pct}%` }}
                            />
                          </div>
                        </button>
                      );
                    })}
                  </div>
                )}

                <p className="hint" style={{ margin: 0 }}>
                  Multi-tagged expenses appear under each tag while headline Net Spend counts every expense once. Click any bar to filter.
                </p>
              </article>
            </>
          )}
        </div>
      ) : null}
        </>
      )}

      {!isTagsView && groupId && (
        <>
          <SpendingBudgetsDialog
            key={groupId}
            open={budgetsDialogOpen}
            groupId={groupId}
            currency={budgetsStatus?.currency || groupCurrency || 'USD'}
            status={budgetsStatus?.group_id === groupId ? budgetsStatus : null}
            availableCategories={availableCategories}
            offline={offline}
            onClose={() => setBudgetsDialogOpen(false)}
            onSaved={(updated) => {
              if (updated.group_id === groupId && updated.month === month) {
                setBudgetsStatus(updated);
              }
              setBudgetsRefreshTick((n) => n + 1);
            }}
            onCleared={() => {
              setBudgetsStatus((prev) =>
                prev && prev.group_id === groupId
                  ? { ...prev, has_budgets: false, overall: undefined, categories: [] }
                  : prev,
              );
              setBudgetsRefreshTick((n) => n + 1);
            }}
          />
          <SpendingExportDialog
            key={groupId}
            format={exportDialogFormat}
            groupId={groupId}
            period={period}
            periodLabel={periodLabel}
            periodSubLabel={periodSubLabel}
            month={month}
            quarter={quarter}
            year={year}
            fromDate={summaryMatchesFilters ? summary?.from_date : undefined}
            toDate={summaryMatchesFilters ? summary?.to_date : undefined}
            scope={scope}
            involvedOnly={effectiveInvolvedOnly}
            activeCategory={
              activeCategory && summaryMatchesFilters && summary?.active_category
                ? summary.active_category
                : activeCategory
            }
            activeTag={
              !activeUntagged && activeTag && summaryMatchesFilters && summary?.active_tag
                ? summary.active_tag
                : activeTag
            }
            activeUntagged={activeUntagged}
            onClose={() => setExportDialogFormat(null)}
            onOpenSettings={onOpenSettings}
          />
        </>
      )}
    </section>
  );
}
