import type {
  Dispatch,
  DragEvent,
  MutableRefObject,
  RefObject,
  SetStateAction,
} from 'react';
import {
  api,
  type GroupDetailDTO,
  type GroupMemberDTO,
  type ImportDraftDTO,
  type ImportDraftRowDTO,
  type SplitwiseBalancePreview,
  type SplitwiseInspectResponse,
  type SplitwiseMemberMappingAction,
} from '../../api/client';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import {
  compileRowPatch,
  isJSONFilename,
  isRowDirty,
  MAX_IMPORT_UPLOAD_BYTES,
  MAX_SPLITWISE_UPLOAD_BYTES,
  ROWS_PER_PAGE,
  SOURCE_LABELS,
  type CommitSuccessSummary,
  type DiscardDraftTarget,
  type DraftFilterMode,
  type RowFormState,
} from './importRowHelpers';

export interface ImportDraftActionRefs {
  activeGroupIdRef: MutableRefObject<string>;
  switchSeqRef: MutableRefObject<number>;
  activeDraftIdRef: MutableRefObject<string | null>;
  draftSeqRef: MutableRefObject<number>;
  parseAbortRef: MutableRefObject<AbortController | null>;
  draftAbortRef: MutableRefObject<AbortController | null>;
  mutationAbortRef: MutableRefObject<AbortController | null>;
  busyParseRef: MutableRefObject<boolean>;
  busyBulkRef: MutableRefObject<boolean>;
  busyRowIdsRef: MutableRefObject<Set<string>>;
  busyCommitRef: MutableRefObject<boolean>;
  busyDiscardRef: MutableRefObject<boolean>;
  busyDiscardRowRef: MutableRefObject<boolean>;
  splitwiseInspectSeqRef: MutableRefObject<number>;
  fileInputRef: RefObject<HTMLInputElement | null>;
  rowFormsRef: MutableRefObject<Record<string, RowFormState>>;
}

interface UseImportDraftActionsOptions {
  group: GroupDetailDTO;
  activeDraft: ImportDraftDTO | null;
  draftMembers: GroupMemberDTO[];
  splitwiseInspectState: {
    file: File;
    inspected: SplitwiseInspectResponse;
  } | null;
  discardTarget: DiscardDraftTarget | null;
  globalBusy: boolean;
  offline: boolean;
  refs: ImportDraftActionRefs;
  applyNewActiveDraft: (
    draft: ImportDraftDTO,
    preview?: SplitwiseBalancePreview | null,
  ) => void;
  syncRowFormsFromDraft: (
    draft: ImportDraftDTO,
    options?: { resetRowIds?: Set<string>; preserveDirty?: boolean },
  ) => void;
  refreshParentOptions: () => void;
  handleSaveRow: (
    row: ImportDraftRowDTO,
    draftIdOverride?: string,
    draftSeqOverride?: number,
  ) => Promise<ImportDraftDTO | null>;
  setUploading: Dispatch<SetStateAction<boolean>>;
  setUploadError: Dispatch<SetStateAction<string>>;
  setIsDragOver: Dispatch<SetStateAction<boolean>>;
  setSplitwiseInspectState: Dispatch<
    SetStateAction<{
      file: File;
      inspected: SplitwiseInspectResponse;
    } | null>
  >;
  setSplitwiseBusy: Dispatch<SetStateAction<boolean>>;
  setSplitwiseError: Dispatch<SetStateAction<string>>;
  setLoadingDraftId: Dispatch<SetStateAction<string | null>>;
  setActiveDraft: Dispatch<SetStateAction<ImportDraftDTO | null>>;
  setDraftError: Dispatch<SetStateAction<string>>;
  setStatusMessage: Dispatch<SetStateAction<string>>;
  setCommitSuccess: Dispatch<SetStateAction<CommitSuccessSummary | null>>;
  setConfirmCommitOpen: Dispatch<SetStateAction<boolean>>;
  setCommitting: Dispatch<SetStateAction<boolean>>;
  setRowForms: Dispatch<SetStateAction<Record<string, RowFormState>>>;
  setRowErrors: Dispatch<SetStateAction<Record<string, string>>>;
  setSavedRowIds: Dispatch<SetStateAction<Set<string>>>;
  setFilterMode: Dispatch<SetStateAction<DraftFilterMode>>;
  setPage: Dispatch<SetStateAction<number>>;
  setExpandedRowIds: Dispatch<SetStateAction<Set<string>>>;
  setDiscardTarget: Dispatch<SetStateAction<DiscardDraftTarget | null>>;
  setDiscarding: Dispatch<SetStateAction<boolean>>;
  onDraftsChanged: () => void;
  onCommitted: () => void;
}

export function useImportDraftActions({
  group,
  activeDraft,
  draftMembers,
  splitwiseInspectState,
  discardTarget,
  globalBusy,
  offline,
  refs,
  applyNewActiveDraft,
  syncRowFormsFromDraft,
  refreshParentOptions,
  handleSaveRow,
  setUploading,
  setUploadError,
  setIsDragOver,
  setSplitwiseInspectState,
  setSplitwiseBusy,
  setSplitwiseError,
  setLoadingDraftId,
  setActiveDraft,
  setDraftError,
  setStatusMessage,
  setCommitSuccess,
  setConfirmCommitOpen,
  setCommitting,
  setRowForms,
  setRowErrors,
  setSavedRowIds,
  setFilterMode,
  setPage,
  setExpandedRowIds,
  setDiscardTarget,
  setDiscarding,
  onDraftsChanged,
  onCommitted,
}: UseImportDraftActionsOptions) {
  const {
    activeGroupIdRef,
    switchSeqRef,
    activeDraftIdRef,
    draftSeqRef,
    parseAbortRef,
    draftAbortRef,
    mutationAbortRef,
    busyParseRef,
    busyBulkRef,
    busyRowIdsRef,
    busyCommitRef,
    busyDiscardRef,
    busyDiscardRowRef,
    splitwiseInspectSeqRef,
    fileInputRef,
    rowFormsRef,
  } = refs;

  const handleParseFile = async (
    file: File | null | undefined,
  ) => {
    if (
      !file ||
      busyParseRef.current ||
      busyCommitRef.current ||
      busyDiscardRef.current ||
      busyDiscardRowRef.current ||
      busyRowIdsRef.current.size > 0
    ) {
      return;
    }
    const isSWJson = isJSONFilename(file.name);
    const maxBytes = isSWJson ? MAX_SPLITWISE_UPLOAD_BYTES : MAX_IMPORT_UPLOAD_BYTES;
    if (file.size > maxBytes) {
      setUploadError(
        `Statement file "${file.name}" exceeds the ${isSWJson ? 20 : 10} MiB limit (${(file.size / (1024 * 1024)).toFixed(1)} MiB).`,
      );
      if (fileInputRef.current) {
        fileInputRef.current.value = '';
      }
      return;
    }

    const targetGroupId = group.id;
    const seq = switchSeqRef.current;
    parseAbortRef.current?.abort();
    const controller = new AbortController();
    parseAbortRef.current = controller;

    busyParseRef.current = true;
    setUploading(true);
    setUploadError('');
    setSplitwiseError('');
    setDraftError('');
    setCommitSuccess(null);
    setStatusMessage('');
    try {
      if (isSWJson) {
        const inspected = await api.inspectSplitwiseJSON(
          targetGroupId,
          file,
          controller.signal,
        );
        if (
          controller.signal.aborted ||
          activeGroupIdRef.current !== targetGroupId ||
          switchSeqRef.current !== seq
        ) {
          return;
        }
        splitwiseInspectSeqRef.current += 1;
        setSplitwiseInspectState({ file, inspected });
        setStatusMessage(
          `Inspected Splitwise JSON "${file.name}" — choose a group and map members to create your private draft.`,
        );
        return;
      }

      setSplitwiseInspectState(null);
      const draft = await api.parseStatement(
        targetGroupId,
        file,
        controller.signal,
      );
      if (
        controller.signal.aborted ||
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq
      ) {
        return;
      }
      applyNewActiveDraft(draft);
      setStatusMessage(
        `Parsed ${draft.total_rows} candidate ${draft.total_rows === 1 ? 'row' : 'rows'} from "${draft.filename_hint || file.name}" into private draft.`,
      );
      onDraftsChanged();
    } catch (err) {
      if (
        controller.signal.aborted ||
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq
      ) {
        return;
      }
      setUploadError(
        err instanceof Error ? err.message : 'Failed to parse statement.',
      );
    } finally {
      if (
        parseAbortRef.current === controller &&
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq
      ) {
        busyParseRef.current = false;
        setUploading(false);
        if (fileInputRef.current) {
          fileInputRef.current.value = '';
        }
      }
    }
  };

  const handleCreateSplitwiseDraft = async (params: {
    splitwiseGroupId: number;
    friendUserIds: number[];
    memberMappings: Record<string, SplitwiseMemberMappingAction>;
    dateFrom: string;
    dateTo: string;
    includeSettlements: boolean;
    includeOpeningBalance: boolean;
  }) => {
    if (!splitwiseInspectState || busyParseRef.current) {
      return;
    }
    const targetGroupId = group.id;
    const seq = switchSeqRef.current;
    parseAbortRef.current?.abort();
    const controller = new AbortController();
    parseAbortRef.current = controller;

    busyParseRef.current = true;
    setSplitwiseBusy(true);
    setSplitwiseError('');
    setDraftError('');
    setCommitSuccess(null);
    try {
      const res = await api.parseSplitwiseJSON(
        targetGroupId,
        {
          file: splitwiseInspectState.file,
          ...params,
        },
        controller.signal,
      );
      if (
        controller.signal.aborted ||
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq
      ) {
        return;
      }
      setSplitwiseInspectState(null);
      applyNewActiveDraft(res.draft, res.balance_preview);
      setStatusMessage(
        `Created Splitwise import draft with ${res.draft.total_rows} ${res.draft.total_rows === 1 ? 'row' : 'rows'}.`,
      );
      onDraftsChanged();
    } catch (err) {
      if (
        controller.signal.aborted ||
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq
      ) {
        return;
      }
      setSplitwiseError(
        err instanceof Error ? err.message : 'Failed to parse Splitwise JSON export.',
      );
    } finally {
      if (
        parseAbortRef.current === controller &&
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq
      ) {
        busyParseRef.current = false;
        setSplitwiseBusy(false);
      }
    }
  };

  const handleOpenDraft = async (draftId: string) => {
    if (
      busyParseRef.current ||
      busyBulkRef.current ||
      busyCommitRef.current ||
      busyDiscardRef.current ||
      busyDiscardRowRef.current ||
      busyRowIdsRef.current.size > 0
    ) {
      return;
    }
    const targetGroupId = group.id;
    const seq = switchSeqRef.current;
    draftAbortRef.current?.abort();
    const controller = new AbortController();
    draftAbortRef.current = controller;

    setLoadingDraftId(draftId);
    setDraftError('');
    setCommitSuccess(null);
    setStatusMessage('');
    try {
      const draft = await api.getImportDraft(draftId, controller.signal);
      if (
        controller.signal.aborted ||
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq
      ) {
        return;
      }
      applyNewActiveDraft(draft);
      setStatusMessage(
        `Opened private draft "${draft.filename_hint || SOURCE_LABELS[draft.source]}".`,
      );
      refreshParentOptions();
    } catch (err) {
      if (
        controller.signal.aborted ||
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq
      ) {
        return;
      }
      setDraftError(
        err instanceof Error ? err.message : 'Failed to open import draft.',
      );
    } finally {
      if (
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq
      ) {
        setLoadingDraftId(null);
      }
    }
  };

  const handleCommitSelected = async (skipConfirm = false) => {
    if (
      !activeDraft ||
      busyBulkRef.current ||
      busyCommitRef.current ||
      busyDiscardRef.current ||
      busyDiscardRowRef.current ||
      busyParseRef.current ||
      busyRowIdsRef.current.size > 0
    ) {
      return;
    }

    const revealRowOnError = (rowId: string) => {
      const idx = activeDraft.rows.findIndex((r) => r.id === rowId);
      if (idx >= 0) {
        setFilterMode('all');
        setPage(Math.floor(idx / ROWS_PER_PAGE));
      }
      setExpandedRowIds((prev) => {
        if (prev.has(rowId)) {
          return prev;
        }
        const next = new Set(prev);
        next.add(rowId);
        return next;
      });
    };

    const targetGroupId = group.id;
    const seq = switchSeqRef.current;
    const draftId = activeDraft.id;
    const draftSeq = draftSeqRef.current;

    setDraftError('');
    setCommitSuccess(null);

    // Validate selected rows locally first (including linked refund parent requirement).
    const rowsToFlush: ImportDraftRowDTO[] = [];
    let selectedCount = 0;
    let selectedReplacements = 0;
    let selectedSettlements = 0;
    for (const row of activeDraft.rows) {
      if (row.committed_at) {
        continue;
      }
      const local = rowFormsRef.current[row.id];
      const isSelected = local ? local.selected : row.selected;
      const isRefund = local ? local.isRefund : row.is_refund;
      const isSettlement = local ? local.isSettlement : Boolean(row.is_settlement);
      const isReplace = !isRefund && !isSettlement && (local ? local.replaceExisting : Boolean(row.replace_existing));
      const dirty = isRowDirty(row, local, draftMembers, group.currency);
      if (isSelected) {
        selectedCount += 1;
        if (isSettlement) {
          selectedSettlements += 1;
        }
        if (isReplace) {
          selectedReplacements += 1;
          const targetMissing =
            !row.replace_expense_description && Boolean(row.replace_expense_id);
          if (targetMissing) {
            const label =
              (local ? formatExpenseTitle(local.payee, local.description) : '') ||
              formatExpenseTitle(row.payee, row.description);
            setRowErrors((prev) => ({
              ...prev,
              [row.id]:
                'Replacement target expense is no longer active. Uncheck "Replace existing" before committing.',
            }));
            setDraftError(
              `Row "${label}" targets a deleted or missing expense. Uncheck "Replace existing" before committing.`,
            );
            revealRowOnError(row.id);
            return;
          }
        }
        if (local) {
          const localTitle =
            formatExpenseTitle(local.payee, local.description) ||
            formatExpenseTitle(row.payee, row.description);
          const compiled = compileRowPatch(local, row, draftMembers, group.currency);
          if (compiled.error) {
            setRowErrors((prev) => ({
              ...prev,
              [row.id]: compiled.error ?? 'Invalid row fields.',
            }));
            setDraftError(
              `Fix validation errors on "${localTitle}" before committing.`,
            );
            revealRowOnError(row.id);
            return;
          }
          if (local.isRefund && !local.suggestedParentExpenseId.trim()) {
            setRowErrors((prev) => ({
              ...prev,
              [row.id]: 'Link a parent expense before committing this refund.',
            }));
            setDraftError(
              `Refund row "${localTitle}" must be linked to a parent expense before committing.`,
            );
            revealRowOnError(row.id);
            return;
          }
        } else if (row.is_refund && !row.suggested_parent_expense_id) {
          setRowErrors((prev) => ({
            ...prev,
            [row.id]: 'Link a parent expense before committing this refund.',
          }));
          setDraftError(
            `Refund row "${formatExpenseTitle(row.payee, row.description)}" must be linked to a parent expense before committing.`,
          );
          revealRowOnError(row.id);
          return;
        }
        if (dirty) {
          rowsToFlush.push(row);
        }
      }
    }

    if (selectedCount === 0) {
      setDraftError('Select at least one uncommitted row to commit.');
      return;
    }

    if (!skipConfirm && (selectedReplacements > 0 || selectedSettlements > 0 || activeDraft.parser_mode === 'splitwise_json')) {
      setConfirmCommitOpen(true);
      return;
    }

    setConfirmCommitOpen(false);
    busyCommitRef.current = true;
    setCommitting(true);
    try {
      // Auto-flush any unsaved edits on selected rows so nothing is lost before commit.
      for (const row of rowsToFlush) {
        const flushed = await handleSaveRow(row, draftId, draftSeq);
        if (!flushed) {
          if (
            activeGroupIdRef.current === targetGroupId &&
            switchSeqRef.current === seq &&
            activeDraftIdRef.current === draftId &&
            draftSeqRef.current === draftSeq
          ) {
            const lf = rowFormsRef.current[row.id];
            const label =
              (lf ? formatExpenseTitle(lf.payee, lf.description) : '') ||
              formatExpenseTitle(row.payee, row.description);
            setDraftError(
              `Could not save changes to "${label}" before committing.`,
            );
          }
          return;
        }
      }

      const res = await api.commitImportDraft(
        draftId,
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

      const replacedCount = res.replaced_expenses.length;
      const settlementCount = res.committed_settlements.length;
      setActiveDraft((prev) => (prev && prev.id === draftId ? res.draft : prev));
      syncRowFormsFromDraft(res.draft, { preserveDirty: true });
      setCommitSuccess({
        expenses: res.committed_expenses.length,
        replaced: replacedCount,
        refunds: res.committed_refunds.length,
        settlements: settlementCount,
        cleared: res.cleared,
      });
      const summaryParts: string[] = [];
      if (res.committed_expenses.length > 0 || (replacedCount === 0 && settlementCount === 0)) {
        summaryParts.push(
          `${res.committed_expenses.length}${replacedCount > 0 ? ' new' : ''} ${res.committed_expenses.length === 1 ? 'expense' : 'expenses'}`,
        );
      }
      if (replacedCount > 0) {
        summaryParts.push(`${replacedCount} ${replacedCount === 1 ? 'replacement' : 'replacements'}`);
      }
      if (res.committed_refunds.length > 0 || settlementCount === 0) {
        summaryParts.push(`${res.committed_refunds.length} linked ${res.committed_refunds.length === 1 ? 'refund' : 'refunds'}`);
      }
      if (settlementCount > 0) {
        summaryParts.push(`${settlementCount} ${settlementCount === 1 ? 'settlement' : 'settlements'}`);
      }
      setStatusMessage(`Committed ${summaryParts.join(', ')} to ${group.name}.`);
      onCommitted();
      refreshParentOptions();
    } catch (err) {
      if (
        !mutationAbortRef.current?.signal.aborted &&
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq &&
        activeDraftIdRef.current === draftId &&
        draftSeqRef.current === draftSeq
      ) {
        setDraftError(
          err instanceof Error ? err.message : 'Failed to commit selected rows.',
        );
      }
    } finally {
      busyCommitRef.current = false;
      if (
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq
      ) {
        setCommitting(false);
      }
    }
  };

  const handleConfirmDiscardDraft = async () => {
    if (
      !discardTarget ||
      busyDiscardRef.current ||
      busyDiscardRowRef.current ||
      busyParseRef.current ||
      busyCommitRef.current ||
      busyRowIdsRef.current.size > 0
    ) {
      return;
    }
    const targetGroupId = group.id;
    const seq = switchSeqRef.current;
    const { id: targetId, label: targetLabel } = discardTarget;
    draftAbortRef.current?.abort();

    busyDiscardRef.current = true;
    setDiscarding(true);
    setDraftError('');
    try {
      await api.deleteImportDraft(targetId, mutationAbortRef.current?.signal);
      if (
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq
      ) {
        return;
      }
      setDiscardTarget(null);
      if (activeDraftIdRef.current === targetId) {
        draftSeqRef.current += 1;
        activeDraftIdRef.current = null;
        setActiveDraft(null);
        setRowForms({});
        setRowErrors({});
        setSavedRowIds(new Set());
      }
      setStatusMessage(`Discarded private import draft "${targetLabel}".`);
      onDraftsChanged();
    } catch (err) {
      if (
        !mutationAbortRef.current?.signal.aborted &&
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq
      ) {
        setDiscardTarget(null);
        setDraftError(
          err instanceof Error ? err.message : 'Failed to discard draft.',
        );
      }
    } finally {
      busyDiscardRef.current = false;
      if (
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq
      ) {
        setDiscarding(false);
      }
    }
  };

  const handleDragOver = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    if (globalBusy) {
      return;
    }
    setIsDragOver(true);
  };

  const handleDragLeave = (e: DragEvent<HTMLDivElement>) => {
    if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
      setIsDragOver(false);
    }
  };

  const handleDrop = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    setIsDragOver(false);
    if (offline || globalBusy) {
      return;
    }
    const file = e.dataTransfer.files?.[0];
    if (file) {
      void handleParseFile(file);
    }
  };

  return {
    handleParseFile,
    handleCreateSplitwiseDraft,
    handleOpenDraft,
    handleCommitSelected,
    handleConfirmDiscardDraft,
    handleDragOver,
    handleDragLeave,
    handleDrop,
  };
}
