import { useEffect, useMemo, useState } from 'react';
import type { BulkUpdateExpensesResult, LedgerResponse } from '../../api/client';
import { MAX_BULK_SELECT } from './ledgerFeedHelpers';

interface UseLedgerBulkSelectionOptions {
  effectiveGroupId: string;
  ledger: LedgerResponse;
  showSettled: boolean;
  isChronological: boolean;
  viewMismatch: boolean;
  offline: boolean;
  onBulkEdited?: (result: BulkUpdateExpensesResult) => void;
}

export function useLedgerBulkSelection({
  effectiveGroupId,
  ledger,
  showSettled,
  isChronological,
  viewMismatch,
  offline,
  onBulkEdited,
}: UseLedgerBulkSelectionOptions) {
  const [selectionMode, setSelectionMode] = useState(false);
  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => new Set());
  const [bulkEditOpen, setBulkEditOpen] = useState(false);
  const [capWarning, setCapWarning] = useState('');
  const [bulkFeedback, setBulkFeedback] = useState('');

  // Reset selection state when switching groups.
  useEffect(() => {
    setSelectionMode(false);
    setSelectedIds(new Set());
    setBulkEditOpen(false);
    setCapWarning('');
    setBulkFeedback('');
  }, [effectiveGroupId]);

  const { visibleSelectableIds, visibleSettledIdSet } = useMemo(() => {
    if (viewMismatch) {
      return {
        visibleSelectableIds: [],
        visibleSettledIdSet: new Set<string>(),
      };
    }
    const openIds = ledger.open_expenses.map((e) => e.id);
    const settledIds =
      showSettled || isChronological
        ? ledger.settled_items.map((item) => item.expense_id)
        : [];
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

  const visibleSelectableSet = useMemo(
    () => new Set(visibleSelectableIds),
    [visibleSelectableIds],
  );

  // Prune selections that are no longer visible when filters/settled toggle change.
  useEffect(() => {
    if (!selectionMode) {
      return;
    }
    let pruned = false;
    const next = new Set<string>();
    for (const id of selectedIds) {
      if (visibleSelectableSet.has(id)) {
        next.add(id);
      } else {
        pruned = true;
      }
    }
    if (pruned) {
      setSelectedIds(next);
      setCapWarning('');
    } else if (visibleSelectableIds.length <= MAX_BULK_SELECT) {
      setCapWarning('');
    }
  }, [selectionMode, selectedIds, visibleSelectableSet, visibleSelectableIds.length]);

  const selectedExpenseIds = useMemo(
    () => Array.from(selectedIds),
    [selectedIds],
  );
  const selectedSettledCount = useMemo(() => {
    let n = 0;
    for (const id of selectedIds) {
      if (visibleSettledIdSet.has(id)) {
        n += 1;
      }
    }
    return n;
  }, [selectedIds, visibleSettledIdSet]);

  const toggleSelectionMode = () => {
    if (selectionMode) {
      setSelectionMode(false);
      setSelectedIds(new Set());
      setBulkEditOpen(false);
      setCapWarning('');
    } else if (!offline) {
      setSelectionMode(true);
      setSelectedIds(new Set());
      setCapWarning('');
      setBulkFeedback('');
    }
  };

  const toggleSelectExpense = (expenseId: string) => {
    if (selectedIds.has(expenseId)) {
      setCapWarning('');
      setSelectedIds((prev) => {
        if (!prev.has(expenseId)) {
          return prev;
        }
        const next = new Set(prev);
        next.delete(expenseId);
        return next;
      });
      return;
    }
    if (selectedIds.size >= MAX_BULK_SELECT) {
      setCapWarning(`You can select at most ${MAX_BULK_SELECT} expenses per bulk edit.`);
      return;
    }
    setCapWarning('');
    setSelectedIds((prev) => {
      if (prev.has(expenseId) || prev.size >= MAX_BULK_SELECT) {
        return prev;
      }
      const next = new Set(prev);
      next.add(expenseId);
      return next;
    });
  };

  const handleSelectAllVisible = () => {
    if (visibleSelectableIds.length > MAX_BULK_SELECT) {
      setSelectedIds(new Set(visibleSelectableIds.slice(0, MAX_BULK_SELECT)));
      setCapWarning(
        `Selected the first ${MAX_BULK_SELECT} of ${visibleSelectableIds.length} visible expenses (limit per bulk edit).`,
      );
      return;
    }
    setCapWarning('');
    setSelectedIds(new Set(visibleSelectableIds));
  };

  const handleClearSelection = () => {
    setSelectedIds(new Set());
    setCapWarning('');
  };

  const handleBulkApplied = (result: BulkUpdateExpensesResult) => {
    setSelectionMode(false);
    setSelectedIds(new Set());
    setCapWarning('');
    if (result.updated_count === 0) {
      setBulkFeedback(
        result.skipped_count > 0
          ? `No changes applied — all ${result.skipped_count} selected ${result.skipped_count === 1 ? 'expense was' : 'expenses were'} already up to date.`
          : 'No changes applied.',
      );
    } else {
      const updatedLabel = `${result.updated_count} ${result.updated_count === 1 ? 'expense' : 'expenses'}`;
      const skippedSuffix =
        result.skipped_count > 0
          ? ` (${result.skipped_count} unchanged skipped)`
          : '';
      setBulkFeedback(`Updated ${updatedLabel}${skippedSuffix}. Balances unaffected.`);
    }
    onBulkEdited?.(result);
  };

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
