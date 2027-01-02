export const MAX_BULK_SELECT = 200;

export interface BulkSelectionState {
  selectedIds: Set<string>;
  capWarning: string;
}

export function createEmptyBulkSelectionState(): BulkSelectionState {
  return {
    selectedIds: new Set(),
    capWarning: '',
  };
}

export function toggleBulkSelectionItem(
  prev: BulkSelectionState,
  expenseId: string,
  maxSelect = MAX_BULK_SELECT,
): BulkSelectionState {
  if (prev.selectedIds.has(expenseId)) {
    const next = new Set(prev.selectedIds);
    next.delete(expenseId);
    return {
      selectedIds: next,
      capWarning: '',
    };
  }
  if (prev.selectedIds.size >= maxSelect) {
    const capWarning = `You can select at most ${maxSelect} expenses per bulk edit.`;
    if (prev.capWarning === capWarning) {
      return prev;
    }
    return {
      selectedIds: prev.selectedIds,
      capWarning,
    };
  }
  const next = new Set(prev.selectedIds);
  next.add(expenseId);
  return {
    selectedIds: next,
    capWarning: '',
  };
}

export function selectAllBulkSelectionItems(
  visibleSelectableIds: readonly string[],
  maxSelect = MAX_BULK_SELECT,
): BulkSelectionState {
  if (visibleSelectableIds.length > maxSelect) {
    return {
      selectedIds: new Set(visibleSelectableIds.slice(0, maxSelect)),
      capWarning: `Selected the first ${maxSelect} of ${visibleSelectableIds.length} visible expenses (limit per bulk edit).`,
    };
  }
  return {
    selectedIds: new Set(visibleSelectableIds),
    capWarning: '',
  };
}

export function pruneBulkSelectionState(
  prev: BulkSelectionState,
  visibleSelectableSet: ReadonlySet<string>,
  visibleSelectableCount: number,
  maxSelect = MAX_BULK_SELECT,
): BulkSelectionState {
  let pruned = false;
  const next = new Set<string>();
  for (const id of prev.selectedIds) {
    if (visibleSelectableSet.has(id)) {
      next.add(id);
    } else {
      pruned = true;
    }
  }
  if (pruned) {
    return {
      selectedIds: next,
      capWarning: '',
    };
  }
  if (visibleSelectableCount <= maxSelect && prev.capWarning !== '') {
    return {
      selectedIds: prev.selectedIds,
      capWarning: '',
    };
  }
  return prev;
}
