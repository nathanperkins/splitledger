import { useCallback, useEffect, useMemo, useRef, useState, type MutableRefObject } from 'react';
import { api, type GroupDetailDTO, type LedgerResponse } from '../../api/client';
import {
  ALL_LEDGER_DATE_RANGE,
  resolveLedgerDateRange,
  type LedgerDateRange,
} from '../../lib/ledgerDateRange';
import {
  computeEffectiveShowSettled,
  hasLedgerAutoRevealFilter,
  nextShowSettledToggleState,
  resolveLedgerTagCatalog,
} from '../../lib/ledgerTagFilter';
import { isNetworkError, loadOfflineSnapshot } from '../../lib/offlineCache';
import type { LedgerViewMode } from '../../lib/router';

interface UseLedgerDataParams {
  activeGroupAuthorized: boolean;
  activeGroupId: string | null;
  currentUserId: string | null;
  offlineSnapshotSavedAt: string | null;
  setOfflineSnapshotSavedAt: (ts: string | null) => void;
  setGroupDetail: React.Dispatch<React.SetStateAction<GroupDetailDTO | null>>;
  ledger: LedgerResponse | null;
  setLedger: React.Dispatch<React.SetStateAction<LedgerResponse | null>>;
  ledgerError: string;
  setLedgerError: (msg: string) => void;
  ledgerView: LedgerViewMode;
  setLedgerView: (view: LedgerViewMode) => void;
  ledgerDateRange: LedgerDateRange;
  setLedgerDateRange: (range: LedgerDateRange) => void;
  preserveLedgerErrorRef: MutableRefObject<boolean>;
  refreshTick: number;
}

export function useLedgerData({
  activeGroupAuthorized,
  activeGroupId,
  currentUserId,
  offlineSnapshotSavedAt,
  setOfflineSnapshotSavedAt,
  setGroupDetail,
  ledger,
  setLedger,
  setLedgerError,
  ledgerView,
  setLedgerView,
  ledgerDateRange,
  setLedgerDateRange,
  preserveLedgerErrorRef,
  refreshTick,
}: UseLedgerDataParams) {
  const { dateFrom, dateTo } = resolveLedgerDateRange(ledgerDateRange);
  const [searchQuery, setSearchQuery] = useState('');
  const [activeCategories, setActiveCategories] = useState<string[]>([]);
  const [excludedCategories, setExcludedCategories] = useState<string[]>([]);
  const [knownCategories, setKnownCategories] = useState<string[]>([]);
  const [activeTags, setActiveTags] = useState<string[]>([]);
  const [activeUntagged, setActiveUntagged] = useState(false);
  const [excludedTags, setExcludedTags] = useState<string[]>([]);
  const [excludedUntagged, setExcludedUntagged] = useState(false);
  const syncedLedgerForGroup = ledger && ledger.group_id === activeGroupId ? ledger : null;
  const { tags: knownTags, hasUntagged: hasUntaggedItems } = useMemo(
    () => resolveLedgerTagCatalog(syncedLedgerForGroup),
    [syncedLedgerForGroup],
  );
  const activeCategoriesKey = JSON.stringify(activeCategories.map((c) => c.toLowerCase()).sort());
  const excludedCategoriesKey = JSON.stringify(
    excludedCategories.map((c) => c.toLowerCase()).sort(),
  );
  const activeTagsKey = JSON.stringify([...activeTags].sort());
  const excludedTagsKey = JSON.stringify([...excludedTags].sort());
  const [chronologicalLoading, setChronologicalLoading] = useState(false);
  const [chronologicalLoadingMore, setChronologicalLoadingMore] = useState(false);
  const [chronologicalLoadMoreError, setChronologicalLoadMoreError] = useState('');
  const [manualShowSettled, setManualShowSettled] = useState(false);
  const [settledDismissedWhileFiltered, setSettledDismissedWhileFiltered] = useState(false);
  const hasRevealFilter = hasLedgerAutoRevealFilter({
    activeTags,
    activeUntagged,
    activeCategories,
    searchQuery,
    dateFrom,
    dateTo,
  });
  const [prevHasRevealFilter, setPrevHasRevealFilter] = useState(hasRevealFilter);
  if (prevHasRevealFilter !== hasRevealFilter) {
    setPrevHasRevealFilter(hasRevealFilter);
    if (!hasRevealFilter && settledDismissedWhileFiltered) {
      setSettledDismissedWhileFiltered(false);
    }
  }
  const showSettled = computeEffectiveShowSettled({
    manualShowSettled,
    hasRevealFilter,
    dismissedWhileFiltered: settledDismissedWhileFiltered,
    offline: Boolean(offlineSnapshotSavedAt),
  });
  const ledgerQueryKey = JSON.stringify([
    activeGroupId ?? '',
    searchQuery,
    activeCategoriesKey,
    excludedCategoriesKey,
    activeTagsKey,
    excludedTagsKey,
    activeUntagged,
    excludedUntagged,
    dateFrom ?? '',
    dateTo ?? '',
    ledgerView,
    showSettled,
  ]);
  const [completedLedgerQueryKey, setCompletedLedgerQueryKey] = useState('');
  const [settledLoading, setSettledLoading] = useState(false);
  const effectiveSettledLoading =
    settledLoading ||
    (showSettled &&
      ledgerView === 'grouped' &&
      !offlineSnapshotSavedAt &&
      activeGroupAuthorized &&
      Boolean(activeGroupId) &&
      ledgerQueryKey !== completedLedgerQueryKey);
  const [settledLoadingMore, setSettledLoadingMore] = useState(false);
  const [settledLoadMoreError, setSettledLoadMoreError] = useState('');
  const settledLoadMoreAbortRef = useRef<AbortController | null>(null);
  const lastGroupDetailIdRef = useRef('');
  const lastLedgerQueryKeyRef = useRef('');

  // Load active group detail.
  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId || offlineSnapshotSavedAt) {
      return;
    }
    const isSilentGroupRefresh = lastGroupDetailIdRef.current === activeGroupId;
    const controller = new AbortController();
    api
      .getGroup(activeGroupId, controller.signal)
      .then((detail) => {
        if (!controller.signal.aborted) {
          lastGroupDetailIdRef.current = activeGroupId;
          setGroupDetail(detail);
        }
      })
      .catch((err) => {
        if (!controller.signal.aborted && !isSilentGroupRefresh) {
          setLedgerError(err instanceof Error ? err.message : 'Failed to load group details.');
        }
      });
    return () => controller.abort();
  }, [
    activeGroupAuthorized,
    activeGroupId,
    offlineSnapshotSavedAt,
    refreshTick,
    setGroupDetail,
    setLedgerError,
  ]);

  // Load ledger feed (with optional search/category/tag/view/include_settled).
  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId || offlineSnapshotSavedAt) {
      return;
    }
    settledLoadMoreAbortRef.current?.abort();
    settledLoadMoreAbortRef.current = null;
    setSettledLoadingMore(false);
    setSettledLoadMoreError('');
    setChronologicalLoadingMore(false);
    setChronologicalLoadMoreError('');
    const isSilentRefresh = lastLedgerQueryKeyRef.current === ledgerQueryKey;
    lastLedgerQueryKeyRef.current = ledgerQueryKey;
    const controller = new AbortController();
    const isChrono = ledgerView === 'chronological';
    if (!isSilentRefresh) {
      if (isChrono) {
        setChronologicalLoading(true);
      } else if (showSettled) {
        setSettledLoading(true);
      } else {
        setSettledLoading(false);
      }
    }
    const timer = window.setTimeout(
      () => {
        settledLoadMoreAbortRef.current?.abort();
        settledLoadMoreAbortRef.current = null;
        api
          .getLedger(
            activeGroupId,
            {
              q: searchQuery,
              categories: activeCategories,
              excludeCategories: excludedCategories,
              tags: activeTags,
              untagged: activeUntagged,
              excludeTags: excludedTags,
              excludeUntagged: excludedUntagged,
              dateFrom,
              dateTo,
              view: isChrono ? 'chronological' : undefined,
              includeSettled: isChrono ? true : showSettled,
            },
            controller.signal,
          )
          .then((res) => {
            if (controller.signal.aborted) {
              return;
            }
            setLedger(res);
            setCompletedLedgerQueryKey(ledgerQueryKey);
            if (preserveLedgerErrorRef.current) {
              preserveLedgerErrorRef.current = false;
            } else {
              setLedgerError('');
            }
            setSettledLoading(false);
            setChronologicalLoading(false);
            setKnownCategories((prev) => {
              const map = new Map<string, string>();
              for (const c of prev) {
                map.set(c.toLowerCase(), c);
              }
              for (const r of res.due_recurring) {
                if (r.category) map.set(r.category.toLowerCase(), r.category);
              }
              for (const e of res.open_expenses) {
                if (e.category) map.set(e.category.toLowerCase(), e.category);
              }
              for (const s of res.settled_items) {
                if (s.category) map.set(s.category.toLowerCase(), s.category);
              }
              return Array.from(map.values());
            });
          })
          .catch((err) => {
            if (controller.signal.aborted) {
              return;
            }
            if (isNetworkError(err)) {
              const snapshot = loadOfflineSnapshot(currentUserId);
              if (snapshot && snapshot.group.id === activeGroupId) {
                const snapLedger = snapshot.ledger;
                setOfflineSnapshotSavedAt(snapshot.savedAt);
                setGroupDetail(snapshot.group);
                setLedger(snapLedger);
                setSearchQuery('');
                setActiveCategories([]);
                setExcludedCategories([]);
                setActiveTags([]);
                setActiveUntagged(false);
                setExcludedTags([]);
                setExcludedUntagged(false);
                setSettledDismissedWhileFiltered(false);
                const hasCachedSettled =
                  snapLedger.settled_items.length > 0 ||
                  snapLedger.settled_refunds.length > 0 ||
                  snapLedger.settled_settlements.length > 0 ||
                  snapLedger.settled_adjustments.length > 0;
                if (!hasCachedSettled) {
                  setManualShowSettled(false);
                }
                const snapCats = new Map<string, string>();
                for (const r of snapLedger.due_recurring) {
                  if (r.category) snapCats.set(r.category.toLowerCase(), r.category);
                }
                for (const e of snapLedger.open_expenses) {
                  if (e.category) snapCats.set(e.category.toLowerCase(), e.category);
                }
                for (const s of snapLedger.settled_items) {
                  if (s.category) snapCats.set(s.category.toLowerCase(), s.category);
                }
                setKnownCategories(Array.from(snapCats.values()));
                setLedgerDateRange(ALL_LEDGER_DATE_RANGE);
                setLedgerView('grouped');
                setLedgerError('');
                setCompletedLedgerQueryKey('');
                setSettledLoading(false);
                setChronologicalLoading(false);
                return;
              }
            }
            setCompletedLedgerQueryKey(ledgerQueryKey);
            setLedgerError(err instanceof Error ? err.message : 'Failed to load ledger.');
            setSettledLoading(false);
            setChronologicalLoading(false);
          });
      },
      searchQuery ? 180 : 0,
    );

    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [
    activeGroupAuthorized,
    activeGroupId,
    currentUserId,
    offlineSnapshotSavedAt,
    searchQuery,
    activeCategories,
    activeCategoriesKey,
    excludedCategories,
    excludedCategoriesKey,
    activeTags,
    activeTagsKey,
    excludedTags,
    excludedTagsKey,
    activeUntagged,
    excludedUntagged,
    dateFrom,
    dateTo,
    ledgerView,
    ledgerQueryKey,
    showSettled,
    refreshTick,
    preserveLedgerErrorRef,
    setGroupDetail,
    setLedger,
    setLedgerError,
    setLedgerDateRange,
    setLedgerView,
    setOfflineSnapshotSavedAt,
  ]);

  const handleLoadMoreSettled = useCallback(() => {
    if (
      !activeGroupAuthorized ||
      !activeGroupId ||
      !showSettled ||
      effectiveSettledLoading ||
      !ledger ||
      ledger.group_id !== activeGroupId ||
      !ledger.settled_has_more ||
      !ledger.settled_next_cursor ||
      settledLoadingMore
    ) {
      return;
    }
    settledLoadMoreAbortRef.current?.abort();
    const controller = new AbortController();
    settledLoadMoreAbortRef.current = controller;
    setSettledLoadingMore(true);
    setSettledLoadMoreError('');
    const cursor = ledger.settled_next_cursor;
    const targetGroupId = activeGroupId;
    api
      .getLedger(
        targetGroupId,
        {
          q: searchQuery,
          categories: activeCategories,
          excludeCategories: excludedCategories,
          tags: activeTags,
          untagged: activeUntagged,
          excludeTags: excludedTags,
          excludeUntagged: excludedUntagged,
          dateFrom,
          dateTo,
          includeSettled: true,
          settledCursor: cursor,
        },
        controller.signal,
      )
      .then((res) => {
        if (controller.signal.aborted) {
          return;
        }
        setLedger((prev) => {
          if (!prev || prev.group_id !== targetGroupId) {
            return prev;
          }
          const seenItemIds = new Set(prev.settled_items.map((it) => it.snapshot_id));
          const seenRefundIds = new Set(prev.settled_refunds.map((rf) => rf.snapshot_id));
          const seenStKeys = new Set(
            prev.settled_settlements.map((st) => `${st.id}:${st.checkpoint_id || 'other'}`),
          );
          const seenAdjIds = new Set(prev.settled_adjustments.map((adj) => adj.id));

          const cycleMap = new Map(prev.settled_cycles.map((c) => [c.checkpoint_id, c]));
          for (const c of res.settled_cycles) {
            cycleMap.set(c.checkpoint_id, c);
          }

          return {
            ...prev,
            settled_has_more: res.settled_has_more,
            settled_next_cursor: res.settled_next_cursor,
            available_tags: res.available_tags,
            has_untagged: res.has_untagged,
            settled_cycles: Array.from(cycleMap.values()).sort(
              (a, b) => b.checkpoint_seq - a.checkpoint_seq,
            ),
            settled_items: [
              ...prev.settled_items,
              ...res.settled_items.filter((it) => !seenItemIds.has(it.snapshot_id)),
            ],
            settled_refunds: [
              ...prev.settled_refunds,
              ...res.settled_refunds.filter((rf) => !seenRefundIds.has(rf.snapshot_id)),
            ],
            settled_settlements: [
              ...prev.settled_settlements,
              ...res.settled_settlements.filter(
                (st) => !seenStKeys.has(`${st.id}:${st.checkpoint_id || 'other'}`),
              ),
            ],
            settled_adjustments: [
              ...prev.settled_adjustments,
              ...res.settled_adjustments.filter((adj) => !seenAdjIds.has(adj.id)),
            ],
          };
        });
        setKnownCategories((prev) => {
          const map = new Map<string, string>();
          for (const c of prev) {
            map.set(c.toLowerCase(), c);
          }
          for (const s of res.settled_items) {
            if (s.category) map.set(s.category.toLowerCase(), s.category);
          }
          return Array.from(map.values());
        });
        setSettledLoadingMore(false);
      })
      .catch((err) => {
        if (controller.signal.aborted) {
          return;
        }
        setSettledLoadMoreError(
          err instanceof Error ? err.message : 'Failed to load older settled items.',
        );
        setSettledLoadingMore(false);
      });
  }, [
    activeGroupAuthorized,
    activeGroupId,
    showSettled,
    effectiveSettledLoading,
    ledger,
    searchQuery,
    activeCategories,
    excludedCategories,
    activeTags,
    excludedTags,
    activeUntagged,
    excludedUntagged,
    dateFrom,
    dateTo,
    settledLoadingMore,
    setLedger,
  ]);

  const handleLoadMoreChronological = useCallback(() => {
    if (
      !activeGroupAuthorized ||
      !activeGroupId ||
      ledgerView !== 'chronological' ||
      chronologicalLoading ||
      !ledger ||
      ledger.group_id !== activeGroupId ||
      !ledger.chronological_has_more ||
      !ledger.chronological_next_cursor ||
      chronologicalLoadingMore
    ) {
      return;
    }
    settledLoadMoreAbortRef.current?.abort();
    const controller = new AbortController();
    settledLoadMoreAbortRef.current = controller;
    setChronologicalLoadingMore(true);
    setChronologicalLoadMoreError('');
    const cursor = ledger.chronological_next_cursor;
    const targetGroupId = activeGroupId;
    api
      .getLedger(
        targetGroupId,
        {
          q: searchQuery,
          categories: activeCategories,
          excludeCategories: excludedCategories,
          tags: activeTags,
          untagged: activeUntagged,
          excludeTags: excludedTags,
          excludeUntagged: excludedUntagged,
          dateFrom,
          dateTo,
          view: 'chronological',
          cursor,
        },
        controller.signal,
      )
      .then((res) => {
        if (controller.signal.aborted) {
          return;
        }
        setLedger((prev) => {
          if (!prev || prev.group_id !== targetGroupId) {
            return prev;
          }
          const seenOpenExp = new Set(prev.open_expenses.map((e) => e.id));
          const seenOpenRef = new Set(prev.open_refunds.map((r) => r.id));
          const seenOpenAdj = new Set(prev.open_adjustments.map((a) => a.id));
          const seenOpenSt = new Set(prev.open_settlements.map((s) => s.id));
          const seenItemIds = new Set(prev.settled_items.map((it) => it.snapshot_id));
          const seenRefundIds = new Set(prev.settled_refunds.map((rf) => rf.snapshot_id));
          const seenStKeys = new Set(
            prev.settled_settlements.map((st) => `${st.id}:${st.checkpoint_id || ''}`),
          );
          const seenAdjIds = new Set(prev.settled_adjustments.map((adj) => adj.id));

          return {
            ...prev,
            chronological_total_count:
              res.chronological_total_count ?? prev.chronological_total_count,
            chronological_has_more: res.chronological_has_more,
            chronological_next_cursor: res.chronological_next_cursor,
            available_tags: res.available_tags,
            has_untagged: res.has_untagged,
            open_expenses: [
              ...prev.open_expenses,
              ...res.open_expenses.filter((e) => !seenOpenExp.has(e.id)),
            ],
            open_refunds: [
              ...prev.open_refunds,
              ...res.open_refunds.filter((r) => !seenOpenRef.has(r.id)),
            ],
            open_adjustments: [
              ...prev.open_adjustments,
              ...res.open_adjustments.filter((a) => !seenOpenAdj.has(a.id)),
            ],
            open_settlements: [
              ...prev.open_settlements,
              ...res.open_settlements.filter((s) => !seenOpenSt.has(s.id)),
            ],
            settled_items: [
              ...prev.settled_items,
              ...res.settled_items.filter((it) => !seenItemIds.has(it.snapshot_id)),
            ],
            settled_refunds: [
              ...prev.settled_refunds,
              ...res.settled_refunds.filter((rf) => !seenRefundIds.has(rf.snapshot_id)),
            ],
            settled_settlements: [
              ...prev.settled_settlements,
              ...res.settled_settlements.filter(
                (st) => !seenStKeys.has(`${st.id}:${st.checkpoint_id || ''}`),
              ),
            ],
            settled_adjustments: [
              ...prev.settled_adjustments,
              ...res.settled_adjustments.filter((adj) => !seenAdjIds.has(adj.id)),
            ],
          };
        });
        setKnownCategories((prev) => {
          const map = new Map<string, string>();
          for (const c of prev) {
            map.set(c.toLowerCase(), c);
          }
          for (const e of res.open_expenses) {
            if (e.category) map.set(e.category.toLowerCase(), e.category);
          }
          for (const s of res.settled_items) {
            if (s.category) map.set(s.category.toLowerCase(), s.category);
          }
          return Array.from(map.values());
        });
        setChronologicalLoadingMore(false);
      })
      .catch((err) => {
        if (controller.signal.aborted) {
          return;
        }
        setChronologicalLoadMoreError(
          err instanceof Error ? err.message : 'Failed to load older items.',
        );
        setChronologicalLoadingMore(false);
      });
  }, [
    activeGroupAuthorized,
    activeGroupId,
    ledgerView,
    chronologicalLoading,
    ledger,
    searchQuery,
    activeCategories,
    excludedCategories,
    activeTags,
    excludedTags,
    activeUntagged,
    excludedUntagged,
    dateFrom,
    dateTo,
    chronologicalLoadingMore,
    setLedger,
  ]);

  const updateCategoryFilters = useCallback((next: { included: string[]; excluded: string[] }) => {
    setActiveCategories(next.included);
    setExcludedCategories(next.excluded);
  }, []);

  const updateTagFilters = useCallback(
    (next: {
      includedTags: string[];
      includedUntagged: boolean;
      excludedTags: string[];
      excludedUntagged: boolean;
    }) => {
      setActiveTags(next.includedTags);
      setActiveUntagged(next.includedUntagged);
      setExcludedTags(next.excludedTags);
      setExcludedUntagged(next.excludedUntagged);
    },
    [],
  );

  const toggleShowSettled = useCallback(() => {
    const next = nextShowSettledToggleState({
      manualShowSettled,
      effectiveShowSettled: showSettled,
      hasRevealFilter,
    });
    setManualShowSettled(next.manualShowSettled);
    setSettledDismissedWhileFiltered(next.dismissedWhileFiltered);
  }, [hasRevealFilter, manualShowSettled, showSettled]);

  const ensureSettledVisible = useCallback(() => {
    setManualShowSettled(true);
    setSettledDismissedWhileFiltered(false);
  }, []);

  const resetLedgerDataState = useCallback(() => {
    setSearchQuery('');
    setActiveCategories([]);
    setExcludedCategories([]);
    setKnownCategories([]);
    setActiveTags([]);
    setActiveUntagged(false);
    setExcludedTags([]);
    setExcludedUntagged(false);
    setChronologicalLoading(false);
    setChronologicalLoadingMore(false);
    setChronologicalLoadMoreError('');
    setManualShowSettled(false);
    setSettledDismissedWhileFiltered(false);
    setPrevHasRevealFilter(false);
    setCompletedLedgerQueryKey('');
    settledLoadMoreAbortRef.current?.abort();
    settledLoadMoreAbortRef.current = null;
    setSettledLoading(false);
    setSettledLoadingMore(false);
    setSettledLoadMoreError('');
    preserveLedgerErrorRef.current = false;
    setLedgerError('');
    lastGroupDetailIdRef.current = '';
    lastLedgerQueryKeyRef.current = '';
  }, [preserveLedgerErrorRef, setLedgerError]);

  return {
    searchQuery,
    setSearchQuery,
    activeCategories,
    excludedCategories,
    setActiveCategories,
    updateCategoryFilters,
    knownCategories,
    activeTags,
    excludedTags,
    setActiveTags,
    activeUntagged,
    excludedUntagged,
    setActiveUntagged,
    updateTagFilters,
    hasUntaggedItems,
    knownTags,
    chronologicalLoading,
    chronologicalLoadingMore,
    chronologicalLoadMoreError,
    showSettled,
    toggleShowSettled,
    ensureSettledVisible,
    settledLoading: effectiveSettledLoading,
    settledLoadingMore,
    settledLoadMoreError,
    handleLoadMoreSettled,
    handleLoadMoreChronological,
    resetLedgerDataState,
  };
}
