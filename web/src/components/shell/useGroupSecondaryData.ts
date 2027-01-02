import { useCallback, useEffect, useRef, useState, type MutableRefObject } from 'react';
import {
  api,
  type ImportDraftSummaryDTO,
  type RecurringRuleDTO,
  type SpendingSummaryDTO,
} from '../../api/client';
import { todayPlainDate } from '../../lib/dates';
import type { SpendingPeriod, SpendingRollingDays, SpendingScope } from '../../lib/spending';
import type { ActiveTab } from './shellHelpers';

interface UseGroupSecondaryDataParams {
  activeGroupAuthorized: boolean;
  activeGroupId: string | null;
  activeGroupIdRef: MutableRefObject<string | null>;
  currentUserId: string | null;
  offlineSnapshotSavedAt: string | null;
  tab: ActiveTab;
  selectedExpenseId: string | null;
  selectedRecurringRuleId: string | null;
  spendingPeriod: SpendingPeriod;
  spendingMonth: string;
  spendingQuarter: string;
  spendingYear: string;
  spendingRollingDays: SpendingRollingDays;
  spendingRollingEndDate: string;
  spendingScope: SpendingScope;
  spendingTrendMonths: 3 | 6 | 12;
  spendingInvolvedOnly: boolean;
  spendingSharedOnly: boolean;
  spendingCategories: string[];
  spendingExcludedCategories: string[];
  spendingTags: string[];
  spendingExcludedTags: string[];
  spendingUntagged: boolean;
  spendingExcludedUntagged: boolean;
  refreshTick: number;
  switchSeqRef: MutableRefObject<number>;
  preserveRecurringErrorRef: MutableRefObject<boolean>;
  setRecurringError: (msg: string) => void;
  setRecurringStatus: (msg: string) => void;
  setImportDraftsState: React.Dispatch<
    React.SetStateAction<{
      groupId: string;
      userId: string;
      drafts: ImportDraftSummaryDTO[];
    } | null>
  >;
  setImportDraftsLoading: (loading: boolean) => void;
  setImportDraftsError: (msg: string) => void;
  importRefreshTick: number;
}

export function useGroupSecondaryData({
  activeGroupAuthorized,
  activeGroupId,
  activeGroupIdRef,
  currentUserId,
  offlineSnapshotSavedAt,
  tab,
  selectedExpenseId,
  selectedRecurringRuleId,
  spendingPeriod,
  spendingMonth,
  spendingQuarter,
  spendingYear,
  spendingRollingDays,
  spendingRollingEndDate,
  spendingScope,
  spendingTrendMonths,
  spendingInvolvedOnly,
  spendingSharedOnly,
  spendingCategories,
  spendingExcludedCategories,
  spendingTags,
  spendingExcludedTags,
  spendingUntagged,
  spendingExcludedUntagged,
  refreshTick,
  switchSeqRef,
  preserveRecurringErrorRef,
  setRecurringError,
  setRecurringStatus,
  setImportDraftsState,
  setImportDraftsLoading,
  setImportDraftsError,
  importRefreshTick,
}: UseGroupSecondaryDataParams) {
  const [groupSuggestions, setGroupSuggestions] = useState<{
    groupId: string;
    tags: string[];
    metadataKeys: string[];
    payees: string[];
    descriptions: string[];
    payeeDescriptions: Record<string, string[]>;
  } | null>(null);
  const [spending, setSpending] = useState<SpendingSummaryDTO | null>(null);
  const [spendingLoading, setSpendingLoading] = useState(false);
  const [spendingError, setSpendingError] = useState('');
  const [recurringRulesState, setRecurringRulesState] = useState<{
    groupId: string;
    rules: RecurringRuleDTO[];
  } | null>(null);
  const [recurringLoading, setRecurringLoading] = useState(false);

  const lastSpendingQueryKeyRef = useRef('');
  const lastRecurringGroupIdRef = useRef('');
  const lastImportDraftsGroupIdRef = useRef('');

  // Load group tag, metadata-key, payee, and description autocomplete suggestions (refreshed on mutations).
  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId || offlineSnapshotSavedAt) {
      return;
    }
    const controller = new AbortController();
    const targetGroupId = activeGroupId;
    api
      .getGroupSuggestions(targetGroupId, controller.signal)
      .then((res) => {
        if (!controller.signal.aborted && activeGroupIdRef.current === targetGroupId) {
          setGroupSuggestions({
            groupId: targetGroupId,
            tags: res.tags,
            metadataKeys: res.metadata_keys,
            payees: res.payees,
            descriptions: res.descriptions,
            payeeDescriptions: res.payee_descriptions,
          });
        }
      })
      .catch(() => {
        // Non-critical autocomplete hint
      });
    return () => controller.abort();
  }, [activeGroupAuthorized, activeGroupId, activeGroupIdRef, offlineSnapshotSavedAt, refreshTick]);

  const spendingCategoriesRef = useRef(spendingCategories);
  spendingCategoriesRef.current = spendingCategories;
  const spendingCategoriesKey = [...spendingCategories]
    .map((c) => c.toLowerCase())
    .sort()
    .join('\x00');
  const spendingExcludedCategoriesRef = useRef(spendingExcludedCategories);
  spendingExcludedCategoriesRef.current = spendingExcludedCategories;
  const spendingExcludedCategoriesKey = [...spendingExcludedCategories]
    .map((c) => c.toLowerCase())
    .sort()
    .join('\x00');
  const spendingTagsRef = useRef(spendingTags);
  spendingTagsRef.current = spendingTags;
  const spendingTagsKey = [...spendingTags]
    .map((t) => t.toLowerCase())
    .sort()
    .join('\x00');
  const spendingExcludedTagsRef = useRef(spendingExcludedTags);
  spendingExcludedTagsRef.current = spendingExcludedTags;
  const spendingExcludedTagsKey = [...spendingExcludedTags]
    .map((t) => t.toLowerCase())
    .sort()
    .join('\x00');

  // Load spending summary and adaptive trend buckets when Spending tab is active.
  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId || tab !== 'spending') {
      return;
    }
    const sortedCategories = spendingCategoriesKey ? spendingCategoriesKey.split('\x00') : [];
    const sortedExcludedCategories = spendingExcludedCategoriesKey
      ? spendingExcludedCategoriesKey.split('\x00')
      : [];
    const sortedTags = spendingTagsKey ? spendingTagsKey.split('\x00') : [];
    const sortedExcludedTags = spendingExcludedTagsKey
      ? spendingExcludedTagsKey.split('\x00')
      : [];
    const effectiveRollingTo =
      spendingPeriod === 'rolling' ? spendingRollingEndDate || todayPlainDate() : '';
    const spendingQueryKey = JSON.stringify([
      activeGroupId,
      spendingPeriod,
      spendingMonth,
      spendingQuarter,
      spendingYear,
      spendingRollingDays,
      effectiveRollingTo,
      spendingScope,
      spendingTrendMonths,
      spendingInvolvedOnly,
      spendingSharedOnly,
      sortedCategories,
      sortedExcludedCategories,
      sortedTags,
      sortedExcludedTags,
      spendingUntagged,
      spendingExcludedUntagged,
    ]);
    const isSilentSpendingRefresh = lastSpendingQueryKeyRef.current === spendingQueryKey;
    lastSpendingQueryKeyRef.current = spendingQueryKey;
    const controller = new AbortController();
    if (!isSilentSpendingRefresh) {
      setSpendingLoading(true);
      setSpendingError('');
    }
    api
      .getSpending(
        activeGroupId,
        spendingMonth,
        {
          period: spendingPeriod,
          quarter: spendingQuarter,
          year: spendingYear,
          days: spendingPeriod === 'rolling' ? spendingRollingDays : undefined,
          to: spendingPeriod === 'rolling' ? effectiveRollingTo : undefined,
          scope: spendingScope,
          trendMonths: spendingTrendMonths,
          categories: spendingCategoriesRef.current,
          excludeCategories: spendingExcludedCategoriesRef.current,
          tags: spendingTagsRef.current,
          excludeTags: spendingExcludedTagsRef.current,
          untagged: spendingUntagged,
          excludeUntagged: spendingExcludedUntagged,
          involvedOnly: spendingScope === 'group' ? spendingInvolvedOnly : false,
          sharedOnly: spendingSharedOnly,
          includeItems: Boolean(
            sortedCategories.length > 0 ||
            sortedExcludedCategories.length > 0 ||
            sortedTags.length > 0 ||
            sortedExcludedTags.length > 0 ||
            spendingUntagged ||
            spendingExcludedUntagged,
          ),
        },
        controller.signal,
      )
      .then((res) => {
        if (!controller.signal.aborted) {
          setSpending(res);
          setSpendingLoading(false);
        }
      })
      .catch((err) => {
        if (!controller.signal.aborted && !isSilentSpendingRefresh) {
          setSpendingError(err instanceof Error ? err.message : 'Failed to load spending summary.');
          setSpendingLoading(false);
        }
      });
    return () => controller.abort();
  }, [
    activeGroupAuthorized,
    activeGroupId,
    tab,
    spendingPeriod,
    spendingMonth,
    spendingQuarter,
    spendingYear,
    spendingRollingDays,
    spendingRollingEndDate,
    spendingScope,
    spendingTrendMonths,
    spendingInvolvedOnly,
    spendingSharedOnly,
    spendingCategoriesKey,
    spendingExcludedCategoriesKey,
    spendingTagsKey,
    spendingExcludedTagsKey,
    spendingUntagged,
    spendingExcludedUntagged,
    refreshTick,
  ]);

  // Load recurring bills when Recurring tab, Settings tab (for currency lock), expense detail, or recurring detail is active.
  useEffect(() => {
    const needsRecurring =
      tab === 'recurring' ||
      tab === 'settings' ||
      selectedExpenseId !== null ||
      selectedRecurringRuleId !== null;
    if (!activeGroupAuthorized || !activeGroupId || !needsRecurring) {
      return;
    }
    const targetGroupId = activeGroupId;
    const isSilentRecurringRefresh = lastRecurringGroupIdRef.current === targetGroupId;
    lastRecurringGroupIdRef.current = targetGroupId;
    const controller = new AbortController();
    if (!isSilentRecurringRefresh) {
      setRecurringLoading(true);
      if (!preserveRecurringErrorRef.current) {
        setRecurringError('');
      }
    }
    api
      .listRecurring(targetGroupId, controller.signal)
      .then((res) => {
        if (!controller.signal.aborted) {
          setRecurringRulesState({ groupId: targetGroupId, rules: res.rules });
          if (preserveRecurringErrorRef.current) {
            preserveRecurringErrorRef.current = false;
          } else {
            setRecurringError('');
          }
          setRecurringLoading(false);
        }
      })
      .catch((err) => {
        if (!controller.signal.aborted && !isSilentRecurringRefresh) {
          setRecurringError(err instanceof Error ? err.message : 'Failed to load recurring bills.');
          setRecurringLoading(false);
        }
      });
    return () => controller.abort();
  }, [
    activeGroupAuthorized,
    activeGroupId,
    tab,
    selectedExpenseId,
    selectedRecurringRuleId,
    refreshTick,
    preserveRecurringErrorRef,
    setRecurringError,
  ]);

  // Load caller's private active import drafts for the active group (powers tab count badge + ImportView).
  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId || !currentUserId) {
      return;
    }
    const targetGroupId = activeGroupId;
    const targetUserId = currentUserId;
    const startSeq = switchSeqRef.current;
    const isSilentImportRefresh = lastImportDraftsGroupIdRef.current === targetGroupId;
    lastImportDraftsGroupIdRef.current = targetGroupId;
    const controller = new AbortController();
    if (!isSilentImportRefresh) {
      setImportDraftsLoading(true);
      setImportDraftsError('');
    }
    api
      .listImportDrafts(targetGroupId, false, controller.signal)
      .then((res) => {
        if (
          controller.signal.aborted ||
          activeGroupIdRef.current !== targetGroupId ||
          switchSeqRef.current !== startSeq
        ) {
          return;
        }
        setImportDraftsState({
          groupId: targetGroupId,
          userId: targetUserId,
          drafts: res.drafts,
        });
        setImportDraftsLoading(false);
      })
      .catch((err) => {
        if (
          controller.signal.aborted ||
          activeGroupIdRef.current !== targetGroupId ||
          switchSeqRef.current !== startSeq
        ) {
          return;
        }
        if (!isSilentImportRefresh) {
          setImportDraftsError(
            err instanceof Error ? err.message : 'Failed to load import drafts.',
          );
          setImportDraftsLoading(false);
        }
      });
    return () => controller.abort();
  }, [
    activeGroupAuthorized,
    activeGroupId,
    activeGroupIdRef,
    currentUserId,
    refreshTick,
    importRefreshTick,
    setImportDraftsError,
    setImportDraftsLoading,
    setImportDraftsState,
    switchSeqRef,
  ]);

  const resetSecondaryDataState = useCallback(() => {
    setSpending(null);
    setRecurringRulesState(null);
    setImportDraftsState(null);
    setImportDraftsLoading(false);
    setImportDraftsError('');
    setGroupSuggestions(null);
    preserveRecurringErrorRef.current = false;
    setSpendingError('');
    setRecurringError('');
    setRecurringStatus('');
    lastSpendingQueryKeyRef.current = '';
    lastRecurringGroupIdRef.current = '';
    lastImportDraftsGroupIdRef.current = '';
  }, [
    preserveRecurringErrorRef,
    setImportDraftsError,
    setImportDraftsLoading,
    setImportDraftsState,
    setRecurringError,
    setRecurringStatus,
  ]);

  return {
    groupSuggestions,
    spending,
    spendingLoading,
    spendingError,
    setSpendingError,
    recurringRulesState,
    recurringLoading,
    resetSecondaryDataState,
  };
}
