import { useEffect, useRef, useState } from 'react';
import {
  api,
  type GroupBudgetsStatusDTO,
  type SpendingItemDTO,
  type SpendingSummaryDTO,
  type TagSpendingDTO,
} from '../../api/client';
import { buildCategoryColorMap } from '../../lib/categoryColors';
import {
  shiftPlainDate,
  shiftYear,
  shiftYearMonth,
  shiftYearQuarter,
  todayPlainDate,
} from '../../lib/dates';
import {
  type SpendingPeriod,
  type SpendingRollingDays,
  type SpendingScope,
  computeSpendingItemsTotals,
  doesSpendingSummaryMatchFilters,
  isSpendingCategorySelected,
  isSpendingTagSelected,
  removeSpendingCategory,
  removeSpendingTag,
  toggleSpendingCategory,
  toggleSpendingTag,
} from '../../lib/spending';
import type { CompositionChartMode } from './SpendingCompositionChart';
import {
  buildActiveFilterLabel,
  buildUnfilteredMatchingLabel,
  formatTagCountLabel,
  getActivePeriodKey,
  getPeriodHeadingLabel,
  getPeriodSubLabel,
  sortSpendingCategories,
  sortSpendingTags,
} from './spendingViewHelpers';

export interface UseSpendingViewStateArgs {
  groupId: string | null;
  period: SpendingPeriod;
  month: string;
  onChangeMonth: (nextMonth: string) => void;
  quarter: string;
  onChangeQuarter: (nextQuarter: string) => void;
  year: string;
  onChangeYear: (nextYear: string) => void;
  rollingDays: SpendingRollingDays;
  rollingEndDate: string;
  onChangeRollingEndDate: (nextTo: string) => void;
  scope: SpendingScope;
  involvedOnly: boolean;
  sharedOnly: boolean;
  activeCategories: string[];
  excludedCategories: string[];
  activeTags: string[];
  excludedTags: string[];
  activeUntagged: boolean;
  excludedUntagged: boolean;
  onUpdateCategoryFilters: (next: { included: string[]; excluded: string[] }) => void;
  onUpdateTagFilters: (next: {
    includedTags: string[];
    includedUntagged: boolean;
    excludedTags: string[];
    excludedUntagged: boolean;
  }) => void;
  onClearFilters: () => void;
  summary: SpendingSummaryDTO | null;
  loading: boolean;
  error: string;
  refreshTick: number;
}

export function useSpendingViewState({
  groupId,
  period,
  month,
  onChangeMonth,
  quarter,
  onChangeQuarter,
  year,
  onChangeYear,
  rollingDays,
  rollingEndDate,
  onChangeRollingEndDate,
  scope,
  involvedOnly,
  sharedOnly,
  activeCategories,
  excludedCategories,
  activeTags,
  excludedTags,
  activeUntagged,
  excludedUntagged,
  onUpdateCategoryFilters,
  onUpdateTagFilters,
  onClearFilters,
  summary,
  loading,
  error,
  refreshTick,
}: UseSpendingViewStateArgs) {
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
  const lastMerchantFetchRef = useRef<{
    key: string;
    refreshTick: number;
    retryTick: number;
  } | null>(null);

  const localToday = todayPlainDate();
  const effectiveRollingTo = rollingEndDate || localToday;
  const isRollingAtToday = !rollingEndDate || rollingEndDate >= localToday;
  const canStepNextPeriod = period !== 'rolling' || !isRollingAtToday;
  const activePeriodKey = getActivePeriodKey(
    period,
    month,
    quarter,
    year,
    rollingDays,
    rollingEndDate,
  );
  const effectiveInvolvedOnly = scope === 'group' ? involvedOnly : false;
  const activeCategoriesKey = activeCategories
    .map((c) => c.toLowerCase())
    .sort()
    .join('\x00');
  const excludedCategoriesKey = excludedCategories
    .map((c) => c.toLowerCase())
    .sort()
    .join('\x00');
  const activeTagsKey = activeTags
    .map((t) => t.toLowerCase())
    .sort()
    .join('\x00');
  const excludedTagsKey = excludedTags
    .map((t) => t.toLowerCase())
    .sort()
    .join('\x00');
  const merchantFetchKey = JSON.stringify([
    groupId ?? '',
    period,
    activePeriodKey,
    scope,
    effectiveInvolvedOnly,
    sharedOnly,
    activeCategoriesKey,
    excludedCategoriesKey,
    activeTagsKey,
    excludedTagsKey,
    activeUntagged,
    excludedUntagged,
  ]);

  useEffect(() => {
    setExportDialogFormat(null);
    setBudgetsDialogOpen(false);
    setBudgetsStatus(null);
  }, [groupId]);

  useEffect(() => {
    if (!groupId || (period !== 'month' && !budgetsDialogOpen)) {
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
  }, [groupId, period, month, budgetsDialogOpen, refreshTick, budgetsRefreshTick]);

  useEffect(() => {
    setCompositionMode('bar');
  }, [groupId]);

  useEffect(() => {
    setSelectedDay('');
    setActiveMerchantKey('');
    setSelectedMerchantLabel('');
    setMerchantItemsState(null);
    setMerchantItemsError('');
    setMerchantItemsLoading(false);
    setMerchantFetchRetryTick(0);
  }, [groupId, period, activePeriodKey, scope, effectiveInvolvedOnly, sharedOnly]);

  const periodLabel = getPeriodHeadingLabel(
    period,
    month,
    quarter,
    year,
    rollingDays,
    rollingEndDate,
  );
  const periodSubLabel = getPeriodSubLabel(
    period,
    month,
    quarter,
    summary,
    rollingDays,
    rollingEndDate,
  );
  const isMyShare = scope === 'my_share';

  const sortedCategories = sortSpendingCategories(summary?.by_category);
  const catColorInfo = buildCategoryColorMap(sortedCategories);
  const maxCatNet = Math.max(1, ...sortedCategories.map((c) => Math.max(0, c.net_spend_minor)));

  const sortedTags = sortSpendingTags(summary?.by_tag);
  const maxTagNet = Math.max(1, ...sortedTags.map((t) => Math.max(0, t.net_spend_minor)));

  const hasBreakdownFilter = Boolean(
    activeCategories.length > 0 ||
    excludedCategories.length > 0 ||
    activeTags.length > 0 ||
    excludedTags.length > 0 ||
    activeUntagged ||
    excludedUntagged ||
    activeMerchantKey ||
    selectedDay,
  );
  const matchingExpandResetKey = JSON.stringify([
    groupId ?? '',
    period,
    activePeriodKey,
    scope,
    effectiveInvolvedOnly,
    sharedOnly,
    hasBreakdownFilter,
  ]);
  const [lastMatchingExpandResetKey, setLastMatchingExpandResetKey] =
    useState(matchingExpandResetKey);
  const [manualMatchingExpanded, setManualMatchingExpanded] = useState(false);
  if (lastMatchingExpandResetKey !== matchingExpandResetKey) {
    setLastMatchingExpandResetKey(matchingExpandResetKey);
    setManualMatchingExpanded(false);
  }
  const isMatchingExpanded = hasBreakdownFilter || manualMatchingExpanded;
  const paginationResetKey = JSON.stringify([
    merchantFetchKey,
    activeMerchantKey,
    selectedDay,
    isMatchingExpanded,
  ]);

  const hasActiveFilter = Boolean(
    activeCategories.length > 0 ||
    excludedCategories.length > 0 ||
    activeTags.length > 0 ||
    excludedTags.length > 0 ||
    activeUntagged ||
    excludedUntagged ||
    effectiveInvolvedOnly ||
    sharedOnly ||
    activeMerchantKey ||
    selectedDay,
  );
  const availableCategories = summary?.available_categories ?? [];
  const availableTags = summary?.available_tags ?? [];
  const showUntaggedChip = Boolean(summary?.has_untagged) || activeUntagged || excludedUntagged;
  const missingActiveCategories = [...activeCategories, ...excludedCategories].filter(
    (cat, idx, arr) =>
      !availableCategories.some((avail) => avail.toLowerCase() === cat.toLowerCase()) &&
      arr.findIndex((other) => other.toLowerCase() === cat.toLowerCase()) === idx,
  );
  const displayedCategories =
    missingActiveCategories.length > 0
      ? [...missingActiveCategories, ...availableCategories]
      : availableCategories;
  const missingActiveTags = [...activeTags, ...excludedTags].filter(
    (tag, idx, arr) =>
      !availableTags.some((avail) => avail.toLowerCase() === tag.toLowerCase()) &&
      arr.findIndex((other) => other.toLowerCase() === tag.toLowerCase()) === idx,
  );
  const displayedTags =
    missingActiveTags.length > 0 ? [...missingActiveTags, ...availableTags] : availableTags;
  const showTagsFilterGroup = displayedTags.length > 0 || showUntaggedChip;
  const tagCountLabel = formatTagCountLabel(sortedTags);

  const summaryMatchesFilters = doesSpendingSummaryMatchFilters(
    summary,
    activePeriodKey,
    activeCategories,
    activeTags,
    activeUntagged,
    effectiveInvolvedOnly,
    period,
    scope,
    sharedOnly,
    excludedCategories,
    excludedTags,
    excludedUntagged,
  );
  const summaryMatchesPeriod = Boolean(
    summary &&
    summary.group_id === groupId &&
    (summary.period ?? 'month') === period &&
    summary.month === activePeriodKey,
  );
  const summaryHasItems = summaryMatchesFilters && Array.isArray(summary?.items);
  const needItemsFetch =
    Boolean(groupId) && isMatchingExpanded && summaryMatchesFilters && !summaryHasItems;

  useEffect(() => {
    if (!needItemsFetch || !groupId) {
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
          days: period === 'rolling' ? rollingDays : undefined,
          to: period === 'rolling' ? effectiveRollingTo : undefined,
          scope,
          trendMonths: 3,
          categories: activeCategories,
          excludeCategories: excludedCategories,
          tags: activeTags,
          excludeTags: excludedTags,
          untagged: activeUntagged,
          excludeUntagged: excludedUntagged,
          involvedOnly: effectiveInvolvedOnly,
          sharedOnly,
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
    needItemsFetch,
    groupId,
    merchantItemsState?.key,
    merchantFetchKey,
    refreshTick,
    merchantFetchRetryTick,
    month,
    period,
    quarter,
    year,
    rollingDays,
    effectiveRollingTo,
    scope,
    activeCategories,
    excludedCategories,
    activeTags,
    excludedTags,
    activeUntagged,
    excludedUntagged,
    effectiveInvolvedOnly,
    sharedOnly,
  ]);

  const selectedMerchantName =
    activeMerchantKey && summaryMatchesFilters
      ? (summary?.top_merchants.find((m) => m.merchant_key === activeMerchantKey)?.display_name ??
        (selectedMerchantLabel || activeMerchantKey))
      : selectedMerchantLabel || activeMerchantKey;

  const baseMatchingItems = summaryHasItems
    ? (summary?.items ?? null)
    : isMatchingExpanded && merchantItemsState?.key === merchantFetchKey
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
    activeCategoriesKey,
    excludedCategoriesKey,
    activeTagsKey,
    excludedTagsKey,
    activeUntagged,
    excludedUntagged,
    activeMerchantKey,
    selectedDay,
    isEmptyPeriod,
    summaryMatchesFilters,
  ]);

  const handleBarSelectCategory = (category: string) => {
    const isSelected = isSpendingCategorySelected(activeCategories, category);
    if (!isSelected) {
      pendingScrollToMatchingRef.current = true;
    }
    const included = toggleSpendingCategory(activeCategories, category);
    const excluded = isSelected
      ? excludedCategories
      : removeSpendingCategory(excludedCategories, category);
    onUpdateCategoryFilters({ included, excluded });
  };

  const handleBarSelectTagItem = (item: TagSpendingDTO) => {
    if (item.untagged) {
      const nextUntagged = !activeUntagged;
      if (nextUntagged) {
        pendingScrollToMatchingRef.current = true;
      }
      onUpdateTagFilters({
        includedTags: activeTags,
        includedUntagged: nextUntagged,
        excludedTags,
        excludedUntagged: nextUntagged ? false : excludedUntagged,
      });
      return;
    }
    const isSelected = isSpendingTagSelected(activeTags, item.tag);
    if (!isSelected) {
      pendingScrollToMatchingRef.current = true;
    }
    const includedTags = toggleSpendingTag(activeTags, item.tag);
    const nextExcludedTags = isSelected
      ? excludedTags
      : removeSpendingTag(excludedTags, item.tag);
    onUpdateTagFilters({
      includedTags,
      includedUntagged: activeUntagged,
      excludedTags: nextExcludedTags,
      excludedUntagged,
    });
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
    if (period === 'rolling') {
      onChangeRollingEndDate(shiftPlainDate(effectiveRollingTo, -rollingDays));
    } else if (period === 'month') {
      onChangeMonth(shiftYearMonth(month, -1));
    } else if (period === 'quarter') {
      onChangeQuarter(shiftYearQuarter(quarter, -1));
    } else if (period === 'year') {
      onChangeYear(shiftYear(year, -1));
    }
  };

  const handleNextPeriod = () => {
    if (period === 'rolling') {
      if (isRollingAtToday) {
        return;
      }
      const nextTo = shiftPlainDate(effectiveRollingTo, rollingDays);
      onChangeRollingEndDate(nextTo >= localToday ? '' : nextTo);
    } else if (period === 'month') {
      onChangeMonth(shiftYearMonth(month, 1));
    } else if (period === 'quarter') {
      onChangeQuarter(shiftYearQuarter(quarter, 1));
    } else if (period === 'year') {
      onChangeYear(shiftYear(year, 1));
    }
  };

  const handleRetryMerchantItems = () => {
    setMerchantItemsError('');
    setMerchantFetchRetryTick((n) => n + 1);
  };

  const handleBudgetsSaved = (updated: GroupBudgetsStatusDTO) => {
    if (updated.group_id === groupId && updated.month === month) {
      setBudgetsStatus(updated);
    }
    setBudgetsRefreshTick((n) => n + 1);
  };

  const handleBudgetsCleared = () => {
    setBudgetsStatus((prev) =>
      prev && prev.group_id === groupId
        ? { ...prev, has_budgets: false, overall: undefined, categories: [] }
        : prev,
    );
    setBudgetsRefreshTick((n) => n + 1);
  };

  const handleToggleMatchingExpanded = () => {
    setManualMatchingExpanded((prev) => !prev);
  };

  const activeFilterLabel = buildActiveFilterLabel({
    isMyShare,
    sharedOnly,
    activeCategories,
    excludedCategories,
    activeTags,
    excludedTags,
    activeUntagged,
    excludedUntagged,
    effectiveInvolvedOnly,
    activeMerchantKey,
    selectedMerchantName,
    selectedDay,
    summaryMatchesFilters,
    summary,
  });
  const unfilteredMatchingLabel = buildUnfilteredMatchingLabel(
    scope,
    effectiveInvolvedOnly,
    sharedOnly,
  );

  const showSummarySections = Boolean(summary && (summaryMatchesFilters || !error));
  const isStaleSummary = !summaryMatchesFilters && loading;
  const emptyContextLabel =
    period === 'all_time'
      ? 'all time'
      : period === 'month'
        ? `${periodLabel} (${month})`
        : period === 'rolling'
          ? `${periodLabel} (${periodSubLabel})`
          : periodLabel;

  return {
    exportDialogFormat,
    setExportDialogFormat,
    budgetsDialogOpen,
    setBudgetsDialogOpen,
    budgetsStatus,
    compositionMode,
    setCompositionMode,
    trendChartMode,
    setTrendChartMode,
    selectedDay,
    activeMerchantKey,
    selectedMerchantName,
    manualMatchingExpanded,
    paginationResetKey,
    merchantItemsLoading,
    merchantItemsError,
    matchingSectionRef,
    activePeriodKey,
    effectiveRollingTo,
    canStepNextPeriod,
    effectiveInvolvedOnly,
    periodLabel,
    periodSubLabel,
    isMyShare,
    sortedCategories,
    catColorInfo,
    maxCatNet,
    sortedTags,
    maxTagNet,
    hasBreakdownFilter,
    hasActiveFilter,
    availableCategories,
    showUntaggedChip,
    displayedCategories,
    displayedTags,
    showTagsFilterGroup,
    tagCountLabel,
    summaryMatchesFilters,
    summaryMatchesPeriod,
    matchingItems,
    matchingNetMinor,
    isEmptyPeriod,
    activeFilterLabel,
    unfilteredMatchingLabel,
    showSummarySections,
    isStaleSummary,
    emptyContextLabel,
    handleBarSelectCategory,
    handleBarSelectTagItem,
    handleSelectMerchant,
    handleSelectDay,
    handleClearAllFilters,
    handlePrevPeriod,
    handleNextPeriod,
    handleRetryMerchantItems,
    handleToggleMatchingExpanded,
    handleCollapseMatching: () => setManualMatchingExpanded(false),
    handleBudgetsSaved,
    handleBudgetsCleared,
  };
}
