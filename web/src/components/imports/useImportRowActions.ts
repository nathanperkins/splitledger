import type { Dispatch, MutableRefObject, SetStateAction } from 'react';
import {
  api,
  type GroupDetailDTO,
  type GroupMemberDTO,
  type ImportDraftDTO,
  type ImportDraftRowDTO,
} from '../../api/client';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import {
  buildRowFormState,
  compileRowPatch,
  computeDraftMembers,
  type DiscardRowTarget,
  type RowFormState,
} from './importRowHelpers';

export interface ImportRowActionRefs {
  activeGroupIdRef: MutableRefObject<string>;
  switchSeqRef: MutableRefObject<number>;
  activeDraftIdRef: MutableRefObject<string | null>;
  draftSeqRef: MutableRefObject<number>;
  draftAbortRef: MutableRefObject<AbortController | null>;
  mutationAbortRef: MutableRefObject<AbortController | null>;
  busyParseRef: MutableRefObject<boolean>;
  busyBulkRef: MutableRefObject<boolean>;
  busyRowIdsRef: MutableRefObject<Set<string>>;
  busyCommitRef: MutableRefObject<boolean>;
  busyDiscardRef: MutableRefObject<boolean>;
  busyDiscardRowRef: MutableRefObject<boolean>;
  rowFormsRef: MutableRefObject<Record<string, RowFormState>>;
}

interface UseImportRowActionsOptions {
  group: GroupDetailDTO;
  activeDraft: ImportDraftDTO | null;
  draftMembers: GroupMemberDTO[];
  filteredRows: ImportDraftRowDTO[];
  discardRowTarget: DiscardRowTarget | null;
  refs: ImportRowActionRefs;
  setActiveDraft: Dispatch<SetStateAction<ImportDraftDTO | null>>;
  setRowForms: Dispatch<SetStateAction<Record<string, RowFormState>>>;
  setSavingRowIds: Dispatch<SetStateAction<Set<string>>>;
  setDeletingRowIds: Dispatch<SetStateAction<Set<string>>>;
  setSavedRowIds: Dispatch<SetStateAction<Set<string>>>;
  setRowErrors: Dispatch<SetStateAction<Record<string, string>>>;
  setDraftError: Dispatch<SetStateAction<string>>;
  setStatusMessage: Dispatch<SetStateAction<string>>;
  setDiscardRowTarget: Dispatch<SetStateAction<DiscardRowTarget | null>>;
  setDiscardingRow: Dispatch<SetStateAction<boolean>>;
  setBulkBusy: Dispatch<SetStateAction<boolean>>;
  setExpandedRowIds: Dispatch<SetStateAction<Set<string>>>;
  onDraftsChanged: () => void;
}

export function useImportRowActions({
  group,
  activeDraft,
  draftMembers,
  filteredRows,
  discardRowTarget,
  refs,
  setActiveDraft,
  setRowForms,
  setSavingRowIds,
  setDeletingRowIds,
  setSavedRowIds,
  setRowErrors,
  setDraftError,
  setStatusMessage,
  setDiscardRowTarget,
  setDiscardingRow,
  setBulkBusy,
  setExpandedRowIds,
  onDraftsChanged,
}: UseImportRowActionsOptions) {
  const {
    activeGroupIdRef,
    switchSeqRef,
    activeDraftIdRef,
    draftSeqRef,
    draftAbortRef,
    mutationAbortRef,
    busyParseRef,
    busyBulkRef,
    busyRowIdsRef,
    busyCommitRef,
    busyDiscardRef,
    busyDiscardRowRef,
    rowFormsRef,
  } = refs;

  const updateRowField = (
    rowId: string,
    updater: (prev: RowFormState) => RowFormState,
  ) => {
    setRowForms((prev) => {
      const cur = prev[rowId];
      if (!cur) {
        return prev;
      }
      return { ...prev, [rowId]: updater(cur) };
    });
    setSavedRowIds((prev) => {
      if (!prev.has(rowId)) {
        return prev;
      }
      const next = new Set(prev);
      next.delete(rowId);
      return next;
    });
    setRowErrors((prev) => {
      if (!prev[rowId]) {
        return prev;
      }
      const next = { ...prev };
      delete next[rowId];
      return next;
    });
  };

  const handleToggleRowSelected = async (
    row: ImportDraftRowDTO,
    nextSelected: boolean,
  ) => {
    if (
      !activeDraft ||
      row.committed_at ||
      busyBulkRef.current ||
      busyRowIdsRef.current.has(row.id) ||
      busyCommitRef.current ||
      busyDiscardRef.current ||
      busyDiscardRowRef.current ||
      busyParseRef.current
    ) {
      return;
    }
    const targetGroupId = group.id;
    const seq = switchSeqRef.current;
    const draftId = activeDraft.id;
    const draftSeq = draftSeqRef.current;

    // Update checkbox optimistically while preserving any unsaved text edits on this row.
    setRowForms((prev) => {
      const cur = prev[row.id];
      if (!cur) {
        return prev;
      }
      return { ...prev, [row.id]: { ...cur, selected: nextSelected } };
    });
    setRowErrors((prev) => {
      if (!prev[row.id]) {
        return prev;
      }
      const next = { ...prev };
      delete next[row.id];
      return next;
    });

    busyRowIdsRef.current.add(row.id);
    setSavingRowIds(new Set(busyRowIdsRef.current));
    try {
      const updated = await api.updateImportDraftRow(
        draftId,
        row.id,
        { selected: nextSelected },
        mutationAbortRef.current?.signal,
      );
      if (
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq ||
        activeDraftIdRef.current !== draftId ||
        draftSeqRef.current !== draftSeq
      ) {
        return;
      }
      setActiveDraft((prev) => (prev && prev.id === draftId ? updated : prev));
      setRowForms((prev) => {
        const cur = prev[row.id];
        if (!cur) {
          return prev;
        }
        return { ...prev, [row.id]: { ...cur, selected: nextSelected } };
      });
      onDraftsChanged();
    } catch (err) {
      if (
        mutationAbortRef.current?.signal.aborted ||
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq ||
        activeDraftIdRef.current !== draftId ||
        draftSeqRef.current !== draftSeq
      ) {
        return;
      }
      setRowForms((prev) => {
        const cur = prev[row.id];
        if (!cur) {
          return prev;
        }
        return { ...prev, [row.id]: { ...cur, selected: row.selected } };
      });
      setRowErrors((prev) => ({
        ...prev,
        [row.id]:
          err instanceof Error ? err.message : 'Failed to update selection.',
      }));
    } finally {
      busyRowIdsRef.current.delete(row.id);
      if (
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq
      ) {
        setSavingRowIds(new Set(busyRowIdsRef.current));
      }
    }
  };

  const handleToggleRowReplace = async (
    row: ImportDraftRowDTO,
    nextReplace: boolean,
  ) => {
    if (
      !activeDraft ||
      row.committed_at ||
      busyRowIdsRef.current.has(row.id) ||
      busyCommitRef.current ||
      busyDiscardRef.current ||
      busyDiscardRowRef.current ||
      busyParseRef.current
    ) {
      return;
    }
    const targetGroupId = group.id;
    const seq = switchSeqRef.current;
    const draftId = activeDraft.id;
    const draftSeq = draftSeqRef.current;
    const targetExpenseId = nextReplace
      ? row.replace_expense_id || row.duplicate_of_expense_id || ''
      : '';
    const prevLocal = rowFormsRef.current[row.id];
    const nextSelected = nextReplace ? true : (prevLocal?.selected ?? row.selected);

    setRowForms((prev) => {
      const cur = prev[row.id];
      if (!cur) {
        return prev;
      }
      return {
        ...prev,
        [row.id]: {
          ...cur,
          replaceExisting: nextReplace,
          replaceExpenseId: targetExpenseId,
          selected: nextSelected,
        },
      };
    });
    setRowErrors((prev) => {
      if (!prev[row.id]) {
        return prev;
      }
      const next = { ...prev };
      delete next[row.id];
      return next;
    });

    busyRowIdsRef.current.add(row.id);
    setSavingRowIds(new Set(busyRowIdsRef.current));
    try {
      const updated = await api.updateImportDraftRow(
        draftId,
        row.id,
        {
          replace_existing: nextReplace,
          replace_expense_id: targetExpenseId,
          selected: nextSelected,
        },
        mutationAbortRef.current?.signal,
      );
      if (
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq ||
        activeDraftIdRef.current !== draftId ||
        draftSeqRef.current !== draftSeq
      ) {
        return;
      }
      setActiveDraft((prev) => (prev && prev.id === draftId ? updated : prev));
      const refreshedRow = updated.rows.find((r) => r.id === row.id);
      setRowForms((prev) => {
        const cur = prev[row.id];
        if (!cur) {
          return prev;
        }
        return {
          ...prev,
          [row.id]: {
            ...cur,
            replaceExisting: refreshedRow ? Boolean(refreshedRow.replace_existing) : nextReplace,
            replaceExpenseId: refreshedRow ? (refreshedRow.replace_expense_id ?? '') : targetExpenseId,
            selected: refreshedRow ? refreshedRow.selected : nextSelected,
          },
        };
      });
      onDraftsChanged();
    } catch (err) {
      if (
        mutationAbortRef.current?.signal.aborted ||
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq ||
        activeDraftIdRef.current !== draftId ||
        draftSeqRef.current !== draftSeq
      ) {
        return;
      }
      setRowForms((prev) => {
        const cur = prev[row.id];
        if (!cur) {
          return prev;
        }
        return {
          ...prev,
          [row.id]: {
            ...cur,
            replaceExisting: Boolean(row.replace_existing),
            replaceExpenseId: row.replace_expense_id ?? '',
            selected: prevLocal ? prevLocal.selected : row.selected,
          },
        };
      });
      setRowErrors((prev) => ({
        ...prev,
        [row.id]:
          err instanceof Error
            ? err.message
            : 'Failed to update replace option.',
      }));
    } finally {
      busyRowIdsRef.current.delete(row.id);
      if (
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq
      ) {
        setSavingRowIds(new Set(busyRowIdsRef.current));
      }
    }
  };

  const handleSaveRow = async (
    row: ImportDraftRowDTO,
    draftIdOverride?: string,
    draftSeqOverride?: number,
  ): Promise<ImportDraftDTO | null> => {
    const draftId = draftIdOverride ?? activeDraft?.id;
    const draftSeq = draftSeqOverride ?? draftSeqRef.current;
    const local = rowFormsRef.current[row.id];
    if (!draftId || !local || row.committed_at) {
      return null;
    }
    if (
      busyRowIdsRef.current.has(row.id) ||
      busyDiscardRef.current ||
      busyDiscardRowRef.current ||
      busyParseRef.current
    ) {
      return null;
    }

    const compiled = compileRowPatch(local, row, draftMembers, group.currency);
    if (compiled.error || !compiled.payload) {
      setRowErrors((prev) => ({
        ...prev,
        [row.id]: compiled.error ?? 'Invalid row fields.',
      }));
      return null;
    }

    const targetGroupId = group.id;
    const seq = switchSeqRef.current;
    busyRowIdsRef.current.add(row.id);
    setSavingRowIds(new Set(busyRowIdsRef.current));
    setRowErrors((prev) => {
      const next = { ...prev };
      delete next[row.id];
      return next;
    });
    try {
      const updated = await api.updateImportDraftRow(
        draftId,
        row.id,
        compiled.payload,
        mutationAbortRef.current?.signal,
      );
      if (
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq ||
        activeDraftIdRef.current !== draftId ||
        draftSeqRef.current !== draftSeq
      ) {
        return null;
      }
      setActiveDraft((prev) => (prev && prev.id === draftId ? updated : prev));
      const refreshedRow = updated.rows.find((r) => r.id === row.id);
      if (refreshedRow) {
        setRowForms((prev) => ({
          ...prev,
          [row.id]: buildRowFormState(
            refreshedRow,
            computeDraftMembers(group.members, updated.pending_stubs),
            group.currency,
          ),
        }));
      }
      setSavedRowIds((prev) => new Set(prev).add(row.id));
      setStatusMessage(
        `Saved changes to "${formatExpenseTitle(compiled.payload.payee, compiled.payload.description)}".`,
      );
      onDraftsChanged();
      return updated;
    } catch (err) {
      if (
        !mutationAbortRef.current?.signal.aborted &&
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq &&
        activeDraftIdRef.current === draftId &&
        draftSeqRef.current === draftSeq
      ) {
        setRowErrors((prev) => ({
          ...prev,
          [row.id]:
            err instanceof Error ? err.message : 'Failed to save row changes.',
        }));
      }
      return null;
    } finally {
      busyRowIdsRef.current.delete(row.id);
      if (
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq
      ) {
        setSavingRowIds(new Set(busyRowIdsRef.current));
      }
    }
  };

  const handleConfirmDiscardRow = async () => {
    if (
      !discardRowTarget ||
      busyDiscardRowRef.current ||
      busyDiscardRef.current ||
      busyCommitRef.current ||
      busyParseRef.current ||
      busyRowIdsRef.current.has(discardRowTarget.rowId)
    ) {
      return;
    }
    const targetGroupId = group.id;
    const seq = switchSeqRef.current;
    const { draftId, rowId, label } = discardRowTarget;
    const draftSeq = draftSeqRef.current;
    draftAbortRef.current?.abort();

    busyDiscardRowRef.current = true;
    busyRowIdsRef.current.add(rowId);
    setDiscardingRow(true);
    setDeletingRowIds((prev) => new Set(prev).add(rowId));
    setDraftError('');
    try {
      const updated = await api.deleteImportDraftRow(
        draftId,
        rowId,
        mutationAbortRef.current?.signal,
      );
      if (
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq ||
        activeDraftIdRef.current !== draftId ||
        draftSeqRef.current !== draftSeq
      ) {
        return;
      }
      setDiscardRowTarget(null);
      setActiveDraft((prev) => (prev && prev.id === draftId ? updated : prev));
      setRowForms((prev) => {
        const next = { ...prev };
        delete next[rowId];
        return next;
      });
      setRowErrors((prev) => {
        const next = { ...prev };
        delete next[rowId];
        return next;
      });
      setSavedRowIds((prev) => {
        if (!prev.has(rowId)) {
          return prev;
        }
        const next = new Set(prev);
        next.delete(rowId);
        return next;
      });
      setStatusMessage(`Discarded row "${label}" from draft.`);
      onDraftsChanged();
    } catch (err) {
      if (
        !mutationAbortRef.current?.signal.aborted &&
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq &&
        activeDraftIdRef.current === draftId &&
        draftSeqRef.current === draftSeq
      ) {
        setDiscardRowTarget(null);
        setDraftError(
          err instanceof Error ? err.message : 'Failed to remove draft row.',
        );
      }
    } finally {
      busyDiscardRowRef.current = false;
      busyRowIdsRef.current.delete(rowId);
      if (
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq
      ) {
        setDiscardingRow(false);
        setDeletingRowIds((prev) => {
          const next = new Set(prev);
          next.delete(rowId);
          return next;
        });
      }
    }
  };

  const handleBulkSelect = async (mode: 'all' | 'none' | 'deselect_duplicates') => {
    if (
      !activeDraft ||
      busyBulkRef.current ||
      busyParseRef.current ||
      busyCommitRef.current ||
      busyDiscardRef.current ||
      busyDiscardRowRef.current ||
      busyRowIdsRef.current.size > 0
    ) {
      return;
    }
    const targetGroupId = group.id;
    const seq = switchSeqRef.current;
    const draftId = activeDraft.id;
    const draftSeq = draftSeqRef.current;

    const toUpdate: Array<{ rowId: string; selected: boolean }> = [];
    for (const row of filteredRows) {
      if (row.committed_at) {
        continue;
      }
      const local = rowFormsRef.current[row.id];
      const currentSelected = local ? local.selected : row.selected;
      const isDupRow = Boolean(row.duplicate_of_expense_id) || row.duplicate_reason === 'existing_settlement';
      let nextSelected = currentSelected;
      if (mode === 'all') {
        nextSelected = true;
      } else if (mode === 'none') {
        nextSelected = false;
      } else if (mode === 'deselect_duplicates' && isDupRow) {
        nextSelected = false;
      }
      if (nextSelected !== currentSelected) {
        toUpdate.push({ rowId: row.id, selected: nextSelected });
      }
    }
    if (toUpdate.length === 0) {
      return;
    }

    busyBulkRef.current = true;
    setBulkBusy(true);
    setDraftError('');
    let latestDraft: ImportDraftDTO | null = null;
    const completed: Array<{ rowId: string; selected: boolean }> = [];
    const flushCompleted = () => {
      if (latestDraft) {
        setActiveDraft(latestDraft);
      }
      if (completed.length > 0) {
        setRowForms((prev) => {
          const next = { ...prev };
          for (const item of completed) {
            if (next[item.rowId]) {
              next[item.rowId] = { ...next[item.rowId], selected: item.selected };
            }
          }
          return next;
        });
      }
    };
    const isCurrentContext = () =>
      activeGroupIdRef.current === targetGroupId &&
      switchSeqRef.current === seq &&
      activeDraftIdRef.current === draftId &&
      draftSeqRef.current === draftSeq;

    try {
      const chunkSize = 4;
      for (let i = 0; i < toUpdate.length; i += chunkSize) {
        const chunk = toUpdate.slice(i, i + chunkSize);
        const settled = await Promise.allSettled(
          chunk.map((item) =>
            api.updateImportDraftRow(
              draftId,
              item.rowId,
              { selected: item.selected },
              mutationAbortRef.current?.signal,
            ),
          ),
        );
        if (!isCurrentContext()) {
          return;
        }
        let firstErr: unknown = null;
        for (let j = 0; j < settled.length; j += 1) {
          const res = settled[j];
          if (res.status === 'fulfilled') {
            latestDraft = res.value;
            completed.push(chunk[j]);
          } else if (firstErr === null) {
            firstErr = res.reason;
          }
        }
        if (firstErr !== null) {
          throw firstErr;
        }
      }
      flushCompleted();
      onDraftsChanged();
      setStatusMessage(`Updated selection on ${completed.length} ${completed.length === 1 ? 'row' : 'rows'}.`);
    } catch (err) {
      if (!isCurrentContext()) {
        return;
      }
      flushCompleted();
      if (completed.length > 0) {
        onDraftsChanged();
      }
      if (!mutationAbortRef.current?.signal.aborted) {
        setDraftError(
          err instanceof Error
            ? completed.length > 0
              ? `Updated ${completed.length} of ${toUpdate.length} rows before an error: ${err.message}`
              : err.message
            : 'Failed to update row selections.',
        );
      }
    } finally {
      if (activeGroupIdRef.current === targetGroupId && switchSeqRef.current === seq) {
        busyBulkRef.current = false;
        setBulkBusy(false);
      }
    }
  };

  const toggleExpandRow = (rowId: string) => {
    setExpandedRowIds((prev) => {
      const next = new Set(prev);
      if (next.has(rowId)) {
        next.delete(rowId);
      } else {
        next.add(rowId);
      }
      return next;
    });
  };

  return {
    updateRowField,
    handleToggleRowSelected,
    handleToggleRowReplace,
    handleSaveRow,
    handleConfirmDiscardRow,
    handleBulkSelect,
    toggleExpandRow,
  };
}
