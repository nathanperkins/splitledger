import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { BulkUpdateExpensesResult, LedgerResponse } from '../../api/client';
import {
  createEmptyBulkSelectionState,
  pruneBulkSelectionState,
  selectAllBulkSelectionItems,
  toggleBulkSelectionItem,
  type BulkSelectionState,
} from '../../lib/bulkSelection';
import {
  clearBulkSelectionDraft,
  loadBulkSelectionDraft,
  saveBulkSelectionDraft,
} from '../../lib/bulkSelectionDraft';

interface UseLedgerBulkSelectionOptions {
  currentUserId: string;
  effectiveGroupId: string;
  ledger: LedgerResponse;
  showSettled: boolean;
  settledLoading: boolean;
  chronologicalLoading: boolean;
  hasSettledHistory: boolean;
  isChronological: boolean;
  viewMismatch: boolean;
  filterSignature: string;
  offline: boolean;
  onBulkEdited?: (result: BulkUpdateExpensesResult) => void;
  onSelectionModeChange?: (active: boolean) => void;
  onEnsureSettledVisible?: () => void;
}

export function useLedgerBulkSelection({
  currentUserId,
  effectiveGroupId,
  ledger,
  showSettled,
  settledLoading,
  chronologicalLoading,
  hasSettledHistory,
  isChronological,
  viewMismatch,
  filterSignature,
  offline,
  onBulkEdited,
  onSelectionModeChange,
  onEnsureSettledVisible,
}: UseLedgerBulkSelectionOptions) {
  const [selectionMode, setSelectionMode] = useState(false);
  const [selectionState, setSelectionState] = useState<BulkSelectionState>(
    createEmptyBulkSelectionState,
  );
  const [hydratedScopeKey, setHydratedScopeKey] = useState('');
  const [bulkEditOpen, setBulkEditOpen] = useState(false);
  const [bulkFeedback, setBulkFeedback] = useState('');

  const { selectedIds, capWarning } = selectionState;
  const scopeKey = currentUserId && effectiveGroupId ? `${currentUserId}:${effectiveGroupId}` : '';
  const awaitingSettledRestoreRef = useRef(false);
  const settledRestoreLedgerRef = useRef<LedgerResponse | null>(null);
  const sawSettledRestoreLoadingRef = useRef(false);
  const pendingFilterPruneRef = useRef(false);
  const pendingFilterLedgerRef = useRef<LedgerResponse | null>(null);
  const hydratedScopeRef = useRef('');
  hydratedScopeRef.current = hydratedScopeKey;
  const latestRestoreContextRef = useRef({
    ledger,
    filterSignature,
    showSettled,
    isChronological,
    hasSettledHistory,
    onEnsureSettledVisible,
  });
  latestRestoreContextRef.current = {
    ledger,
    filterSignature,
    showSettled,
    isChronological,
    hasSettledHistory,
    onEnsureSettledVisible,
  };
  const prevFilterStateRef = useRef<{ filterSignature: string; showSettled: boolean }>({
    filterSignature,
    showSettled,
  });

  // Hydrate or reset selection state when user/group changes, without wiping drafts on transient offline drops.
  useEffect(() => {
    if (!scopeKey) {
      awaitingSettledRestoreRef.current = false;
      settledRestoreLedgerRef.current = null;
      sawSettledRestoreLoadingRef.current = false;
      pendingFilterPruneRef.current = false;
      pendingFilterLedgerRef.current = null;
      setHydratedScopeKey('');
      setSelectionMode(false);
      setSelectionState(createEmptyBulkSelectionState());
      setBulkEditOpen(false);
      setBulkFeedback('');
      return;
    }

    const scopeChanged = hydratedScopeRef.current !== scopeKey;
    if (!scopeChanged) {
      return;
    }

    const ctx = latestRestoreContextRef.current;
    awaitingSettledRestoreRef.current = false;
    settledRestoreLedgerRef.current = null;
    sawSettledRestoreLoadingRef.current = false;
    pendingFilterPruneRef.current = false;
    pendingFilterLedgerRef.current = null;
    prevFilterStateRef.current = {
      filterSignature: ctx.filterSignature,
      showSettled: ctx.showSettled,
    };

    if (offline) {
      // Leave hydratedScopeKey unmatched so persistence never overwrites a saved draft while offline.
      setHydratedScopeKey('');
      setSelectionMode(false);
      setSelectionState(createEmptyBulkSelectionState());
      setBulkEditOpen(false);
      setBulkFeedback('');
      return;
    }

    const draft = loadBulkSelectionDraft(currentUserId, effectiveGroupId);
    setHydratedScopeKey(scopeKey);
    setBulkEditOpen(false);
    setBulkFeedback('');
    if (draft && draft.selectedIds.length > 0) {
      setSelectionMode(true);
      setSelectionState({
        selectedIds: new Set(draft.selectedIds),
        capWarning: '',
      });
      if (
        draft.hasSettledSelected &&
        !ctx.isChronological &&
        !ctx.showSettled &&
        ctx.hasSettledHistory
      ) {
        awaitingSettledRestoreRef.current = true;
        settledRestoreLedgerRef.current = ctx.ledger;
        sawSettledRestoreLoadingRef.current = false;
        ctx.onEnsureSettledVisible?.();
      }
      return;
    }
    setSelectionMode(false);
    setSelectionState(createEmptyBulkSelectionState());
  }, [scopeKey, currentUserId, effectiveGroupId, offline]);

  // Keep parent live-refresh deferral synchronized with active bulk selection.
  useEffect(() => {
    onSelectionModeChange?.(selectionMode);
    return () => {
      onSelectionModeChange?.(false);
    };
  }, [selectionMode, onSelectionModeChange]);

  // Disable native Android pull-to-refresh while actively selecting items.
  useEffect(() => {
    if (typeof document === 'undefined') {
      return;
    }
    document.documentElement.classList.toggle('bulk-selection-active', selectionMode);
    return () => {
      document.documentElement.classList.remove('bulk-selection-active');
    };
  }, [selectionMode]);

  const { visibleSelectableIds, visibleSettledIdSet } = useMemo(() => {
    if (viewMismatch) {
      return {
        visibleSelectableIds: [],
        visibleSettledIdSet: new Set<string>(),
      };
    }
    const openIds = ledger.open_expenses.map((e) => e.id);
    const settledIds =
      showSettled || isChronological ? ledger.settled_items.map((item) => item.expense_id) : [];
    const seen = new Set<string>();
    const ordered: string[] = [];
    const settledSet = new Set<string>();
    for (const id of openIds) {
      if (!seen.has(id)) {
        seen.add(id);
        ordered.push(id);
      }
    }
    for (const id of settledIds) {
      if (!seen.has(id)) {
        seen.add(id);
        ordered.push(id);
        settledSet.add(id);
      }
    }
    return {
      visibleSelectableIds: ordered,
      visibleSettledIdSet: settledSet,
    };
  }, [ledger.open_expenses, ledger.settled_items, showSettled, isChronological, viewMismatch]);

  const visibleSelectableSet = useMemo(() => new Set(visibleSelectableIds), [visibleSelectableIds]);

  const selectedExpenseIds = useMemo(() => Array.from(selectedIds), [selectedIds]);
  const selectedSettledCount = useMemo(() => {
    let n = 0;
    for (const id of selectedIds) {
      if (visibleSettledIdSet.has(id)) {
        n += 1;
      }
    }
    return n;
  }, [selectedIds, visibleSettledIdSet]);

  // Persist active selections locally using state-synchronized hydratedScopeKey so scope switches never race.
  useEffect(() => {
    if (!scopeKey || offline || hydratedScopeKey !== scopeKey) {
      return;
    }
    if (selectionMode && selectedIds.size > 0) {
      const hasSettledSelected = awaitingSettledRestoreRef.current || selectedSettledCount > 0;
      saveBulkSelectionDraft(currentUserId, effectiveGroupId, selectedIds, hasSettledSelected);
    } else {
      clearBulkSelectionDraft(currentUserId, effectiveGroupId);
    }
  }, [
    scopeKey,
    offline,
    hydratedScopeKey,
    currentUserId,
    effectiveGroupId,
    selectionMode,
    selectedIds,
    selectedSettledCount,
  ]);

  // Prune selections no longer visible while skipping transient loading, view-switch, and debounced filter states.
  useEffect(() => {
    if (!selectionMode) {
      return;
    }
    if (awaitingSettledRestoreRef.current) {
      if (settledLoading) {
        sawSettledRestoreLoadingRef.current = true;
        return;
      }
      if (
        !showSettled ||
        viewMismatch ||
        (!sawSettledRestoreLoadingRef.current && ledger === settledRestoreLedgerRef.current)
      ) {
        return;
      }
      awaitingSettledRestoreRef.current = false;
      settledRestoreLedgerRef.current = null;
      sawSettledRestoreLoadingRef.current = false;
    }
    if (viewMismatch || settledLoading || chronologicalLoading) {
      return;
    }

    const prev = prevFilterStateRef.current;
    const filterChanged = prev.filterSignature !== filterSignature;
    const hidSettled = prev.showSettled && !showSettled;
    if (filterChanged) {
      prevFilterStateRef.current = { filterSignature, showSettled };
      pendingFilterPruneRef.current = true;
      pendingFilterLedgerRef.current = ledger;
      return;
    }
    prevFilterStateRef.current = { filterSignature, showSettled };

    let shouldPruneForFilter = false;
    if (pendingFilterPruneRef.current) {
      if (ledger === pendingFilterLedgerRef.current) {
        return;
      }
      pendingFilterPruneRef.current = false;
      pendingFilterLedgerRef.current = null;
      shouldPruneForFilter = true;
    }

    const hasMoreUnloaded = isChronological
      ? Boolean(ledger.chronological_has_more)
      : Boolean(showSettled && ledger.settled_has_more);
    if (!hidSettled && !shouldPruneForFilter && hasMoreUnloaded) {
      return;
    }
    setSelectionState((current) =>
      pruneBulkSelectionState(current, visibleSelectableSet, visibleSelectableIds.length),
    );
  }, [
    selectionMode,
    viewMismatch,
    settledLoading,
    chronologicalLoading,
    showSettled,
    filterSignature,
    isChronological,
    ledger,
    visibleSelectableSet,
    visibleSelectableIds.length,
  ]);

  const toggleSelectionMode = useCallback(() => {
    if (selectionMode) {
      awaitingSettledRestoreRef.current = false;
      settledRestoreLedgerRef.current = null;
      sawSettledRestoreLoadingRef.current = false;
      pendingFilterPruneRef.current = false;
      pendingFilterLedgerRef.current = null;
      setSelectionMode(false);
      setSelectionState(createEmptyBulkSelectionState());
      setBulkEditOpen(false);
      clearBulkSelectionDraft(currentUserId, effectiveGroupId);
    } else if (!offline) {
      setSelectionMode(true);
      setSelectionState(createEmptyBulkSelectionState());
      setBulkFeedback('');
    }
  }, [selectionMode, offline, currentUserId, effectiveGroupId]);

  const toggleSelectExpense = useCallback((expenseId: string) => {
    setSelectionState((prev) => toggleBulkSelectionItem(prev, expenseId));
  }, []);

  const handleSelectAllVisible = useCallback(() => {
    setSelectionState(selectAllBulkSelectionItems(visibleSelectableIds));
  }, [visibleSelectableIds]);

  const handleClearSelection = useCallback(() => {
    setSelectionState(createEmptyBulkSelectionState());
  }, []);

  const handleBulkApplied = useCallback(
    (result: BulkUpdateExpensesResult) => {
      awaitingSettledRestoreRef.current = false;
      settledRestoreLedgerRef.current = null;
      sawSettledRestoreLoadingRef.current = false;
      pendingFilterPruneRef.current = false;
      pendingFilterLedgerRef.current = null;
      setSelectionMode(false);
      setSelectionState(createEmptyBulkSelectionState());
      clearBulkSelectionDraft(currentUserId, effectiveGroupId);
      if (result.updated_count === 0) {
        setBulkFeedback(
          result.skipped_count > 0
            ? `No changes applied — all ${result.skipped_count} selected ${result.skipped_count === 1 ? 'expense was' : 'expenses were'} already up to date.`
            : 'No changes applied.',
        );
      } else {
        const updatedLabel = `${result.updated_count} ${result.updated_count === 1 ? 'expense' : 'expenses'}`;
        const skippedSuffix =
          result.skipped_count > 0 ? ` (${result.skipped_count} unchanged skipped)` : '';
        setBulkFeedback(`Updated ${updatedLabel}${skippedSuffix}. Balances unaffected.`);
      }
      onBulkEdited?.(result);
    },
    [currentUserId, effectiveGroupId, onBulkEdited],
  );

  return {
    selectionMode,
    selectedIds,
    bulkEditOpen,
    setBulkEditOpen,
    capWarning,
    bulkFeedback,
    setBulkFeedback,
    visibleSelectableIds,
    selectedExpenseIds,
    selectedSettledCount,
    toggleSelectionMode,
    toggleSelectExpense,
    handleSelectAllVisible,
    handleClearSelection,
    handleBulkApplied,
  };
}
