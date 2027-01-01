import { useEffect, useId, useMemo, useRef, useState } from 'react';
import {
  api,
  type GroupDetailDTO,
  type GroupMemberDTO,
  type ImportDraftDTO,
  type ImportDraftSummaryDTO,
  type SplitwiseBalancePreview,
  type SplitwiseInspectResponse,
} from '../../api/client';
import type { TextSuggestionsData } from '../../lib/textSuggestions';
import { computeDraftStats, filterDraftRows, formatCommitSummaryLabel } from './importDraftStats';
import { ImportConfirmDialogs } from './ImportConfirmDialogs';
import { ImportCommitBanner, ImportDraftHeader, ImportPagination } from './ImportDraftHeader';
import { ImportRowCard } from './ImportRowCard';
import {
  buildParentExpenseOptions,
  buildRowFormState,
  COMPACT_AUTO_THRESHOLD,
  computeDraftMembers,
  ROWS_PER_PAGE,
  type CommitSuccessSummary,
  type DiscardDraftTarget,
  type DiscardRowTarget,
  type DraftFilterMode,
  type ParentExpenseOption,
  type RowFormState,
} from './importRowHelpers';
import { ImportDraftsList, ImportUploadCard } from './ImportUploadPanel';
import { SplitwiseSetupPanel } from './SplitwiseSetupPanel';
import { useImportDraftActions } from './useImportDraftActions';
import { useImportRowActions } from './useImportRowActions';

interface ImportViewProps {
  group: GroupDetailDTO;
  currentUserId: string;
  drafts: ImportDraftSummaryDTO[];
  draftsLoading: boolean;
  draftsError: string;
  suggestedTags?: string[];
  suggestedMetadataKeys?: string[];
  textSuggestions?: TextSuggestionsData;
  onDraftsChanged: () => void;
  onCommitted: () => void;
  onViewLedger: () => void;
  offline?: boolean;
}

export function ImportView({
  group,
  currentUserId,
  drafts,
  draftsLoading,
  draftsError,
  suggestedTags = [],
  suggestedMetadataKeys = [],
  textSuggestions,
  onDraftsChanged,
  onCommitted,
  onViewLedger,
  offline = false,
}: ImportViewProps) {
  const fileInputId = useId();
  const headingId = useId();
  const reviewHeadingId = useId();

  const [uploading, setUploading] = useState(false);
  const [uploadError, setUploadError] = useState('');
  const [isDragOver, setIsDragOver] = useState(false);

  const [activeDraft, setActiveDraft] = useState<ImportDraftDTO | null>(null);
  const [loadingDraftId, setLoadingDraftId] = useState<string | null>(null);
  const [draftError, setDraftError] = useState('');
  const [statusMessage, setStatusMessage] = useState('');
  const [commitSuccess, setCommitSuccess] = useState<CommitSuccessSummary | null>(null);
  const [confirmCommitOpen, setConfirmCommitOpen] = useState(false);

  const [splitwiseInspectState, setSplitwiseInspectState] = useState<{
    file: File;
    inspected: SplitwiseInspectResponse;
  } | null>(null);
  const [splitwiseBusy, setSplitwiseBusy] = useState(false);
  const [splitwiseError, setSplitwiseError] = useState('');
  const [balancePreview, setBalancePreview] = useState<SplitwiseBalancePreview | null>(null);
  const [compactView, setCompactView] = useState(false);
  const [filterMode, setFilterMode] = useState<DraftFilterMode>('all');
  const [page, setPage] = useState(0);
  const [expandedRowIds, setExpandedRowIds] = useState<Set<string>>(() => new Set());
  const [bulkBusy, setBulkBusy] = useState(false);

  const draftMembers = useMemo<GroupMemberDTO[]>(
    () => computeDraftMembers(group.members, activeDraft?.pending_stubs),
    [group.members, activeDraft?.pending_stubs],
  );

  const draftMemberNames = useMemo(() => {
    const map: Record<string, string> = {};
    for (const m of draftMembers) {
      map[m.id] = m.is_stub ? `${m.name} (placeholder)` : m.name;
    }
    return map;
  }, [draftMembers]);

  const [rowForms, setRowForms] = useState<Record<string, RowFormState>>({});
  const [savingRowIds, setSavingRowIds] = useState<Set<string>>(() => new Set());
  const [deletingRowIds, setDeletingRowIds] = useState<Set<string>>(() => new Set());
  const [savedRowIds, setSavedRowIds] = useState<Set<string>>(() => new Set());
  const [rowErrors, setRowErrors] = useState<Record<string, string>>({});
  const [committing, setCommitting] = useState(false);
  const [discardTarget, setDiscardTarget] = useState<DiscardDraftTarget | null>(null);
  const [discarding, setDiscarding] = useState(false);
  const [discardRowTarget, setDiscardRowTarget] = useState<DiscardRowTarget | null>(null);
  const [discardingRow, setDiscardingRow] = useState(false);
  const [parentOptions, setParentOptions] = useState<ParentExpenseOption[]>([]);
  const [parentOptionsError, setParentOptionsError] = useState(false);

  const activeGroupIdRef = useRef(group.id);
  activeGroupIdRef.current = group.id;
  const switchSeqRef = useRef(0);
  const activeDraftIdRef = useRef<string | null>(null);
  const draftSeqRef = useRef(0);
  const parseAbortRef = useRef<AbortController | null>(null);
  const draftAbortRef = useRef<AbortController | null>(null);
  const mutationAbortRef = useRef<AbortController | null>(null);
  const busyParseRef = useRef(false);
  const busyBulkRef = useRef(false);
  const busyRowIdsRef = useRef<Set<string>>(new Set());
  const busyCommitRef = useRef(false);
  const busyDiscardRef = useRef(false);
  const busyDiscardRowRef = useRef(false);
  const splitwiseInspectSeqRef = useRef(0);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const reviewHeadingRef = useRef<HTMLHeadingElement>(null);
  const pendingFocusReviewRef = useRef(false);
  const rowFormsRef = useRef(rowForms);
  rowFormsRef.current = rowForms;

  // Reset per-group state and cancel in-flight requests on unmount or group change.
  useEffect(() => {
    const seq = ++switchSeqRef.current;
    draftSeqRef.current += 1;
    activeDraftIdRef.current = null;
    parseAbortRef.current?.abort();
    draftAbortRef.current?.abort();
    mutationAbortRef.current?.abort();
    const mutationController = new AbortController();
    mutationAbortRef.current = mutationController;

    busyParseRef.current = false;
    busyBulkRef.current = false;
    busyRowIdsRef.current.clear();
    busyCommitRef.current = false;
    busyDiscardRef.current = false;
    busyDiscardRowRef.current = false;
    pendingFocusReviewRef.current = false;

    setUploading(false);
    setUploadError('');
    setSplitwiseInspectState(null);
    setSplitwiseBusy(false);
    setSplitwiseError('');
    setBalancePreview(null);
    setCompactView(false);
    setFilterMode('all');
    setPage(0);
    setExpandedRowIds(new Set());
    setBulkBusy(false);
    setActiveDraft(null);
    setLoadingDraftId(null);
    setDraftError('');
    setStatusMessage('');
    setCommitSuccess(null);
    setConfirmCommitOpen(false);
    setRowForms({});
    setSavingRowIds(new Set());
    setDeletingRowIds(new Set());
    setSavedRowIds(new Set());
    setRowErrors({});
    setCommitting(false);
    setDiscardTarget(null);
    setDiscarding(false);
    setDiscardRowTarget(null);
    setDiscardingRow(false);
    setParentOptionsError(false);

    const ledgerController = new AbortController();
    api
      .getLedger(group.id, { includeSettled: true }, ledgerController.signal)
      .then((res) => {
        if (ledgerController.signal.aborted || switchSeqRef.current !== seq) {
          return;
        }
        setParentOptions(buildParentExpenseOptions(res));
        setParentOptionsError(false);
      })
      .catch(() => {
        if (!ledgerController.signal.aborted && switchSeqRef.current === seq) {
          setParentOptionsError(true);
        }
      });

    return () => {
      switchSeqRef.current += 1;
      draftSeqRef.current += 1;
      activeDraftIdRef.current = null;
      ledgerController.abort();
      // Abort whichever parse/draft request is currently in flight at unmount or group switch.
      // oxlint-disable-next-line react-hooks/exhaustive-deps
      parseAbortRef.current?.abort();
      // oxlint-disable-next-line react-hooks/exhaustive-deps
      draftAbortRef.current?.abort();
      mutationController.abort();
    };
  }, [group.id]);

  // Move focus to the review heading whenever a draft is opened or freshly parsed.
  useEffect(() => {
    if (activeDraft && pendingFocusReviewRef.current) {
      pendingFocusReviewRef.current = false;
      const frame = window.requestAnimationFrame(() => {
        reviewHeadingRef.current?.focus();
      });
      return () => window.cancelAnimationFrame(frame);
    }
  }, [activeDraft]);

  const syncRowFormsFromDraft = (
    draft: ImportDraftDTO,
    options: { resetRowIds?: Set<string>; preserveDirty?: boolean } = {},
  ) => {
    const membersForDraft = computeDraftMembers(group.members, draft.pending_stubs);
    setRowForms((prev) => {
      const next: Record<string, RowFormState> = {};
      for (const row of draft.rows) {
        const forceReset = options.resetRowIds?.has(row.id) ?? false;
        const existing = prev[row.id];
        if (!forceReset && options.preserveDirty && existing) {
          next[row.id] = existing;
        } else {
          next[row.id] = buildRowFormState(row, membersForDraft, group.currency);
        }
      }
      return next;
    });
  };

  const applyNewActiveDraft = (
    draft: ImportDraftDTO,
    preview: SplitwiseBalancePreview | null = null,
  ) => {
    draftSeqRef.current += 1;
    activeDraftIdRef.current = draft.id;
    pendingFocusReviewRef.current = true;
    setActiveDraft(draft);
    setBalancePreview(preview);
    setCompactView(draft.rows.length > COMPACT_AUTO_THRESHOLD);
    setFilterMode('all');
    setPage(0);
    setExpandedRowIds(new Set());
    setRowErrors({});
    setSavedRowIds(new Set());
    setDraftError('');
    syncRowFormsFromDraft(draft, { preserveDirty: false });
  };

  const refreshParentOptions = () => {
    const targetGroupId = group.id;
    const seq = switchSeqRef.current;
    api
      .getLedger(targetGroupId, { includeSettled: true }, mutationAbortRef.current?.signal)
      .then((res) => {
        if (activeGroupIdRef.current !== targetGroupId || switchSeqRef.current !== seq) {
          return;
        }
        setParentOptions(buildParentExpenseOptions(res));
        setParentOptionsError(false);
      })
      .catch(() => {
        if (
          activeGroupIdRef.current === targetGroupId &&
          switchSeqRef.current === seq &&
          !mutationAbortRef.current?.signal.aborted
        ) {
          setParentOptionsError(true);
        }
      });
  };

  const anyRowBusy = savingRowIds.size > 0 || deletingRowIds.size > 0;
  const globalBusy =
    uploading ||
    splitwiseBusy ||
    bulkBusy ||
    committing ||
    discarding ||
    discardingRow ||
    anyRowBusy;
  const globalRowLock =
    bulkBusy || committing || discarding || discardingRow || uploading || splitwiseBusy;

  const draftStats = useMemo(
    () =>
      activeDraft ? computeDraftStats(activeDraft, rowForms, draftMembers, group.currency) : null,
    [activeDraft, rowForms, draftMembers, group.currency],
  );

  const filteredRows = useMemo(
    () => (activeDraft ? filterDraftRows(activeDraft, filterMode, rowForms) : []),
    [activeDraft, filterMode, rowForms],
  );

  const totalPages = Math.max(1, Math.ceil(filteredRows.length / ROWS_PER_PAGE));
  const safePage = Math.min(page, totalPages - 1);
  const pagedRows = useMemo(
    () => filteredRows.slice(safePage * ROWS_PER_PAGE, (safePage + 1) * ROWS_PER_PAGE),
    [filteredRows, safePage],
  );

  const commitSummaryLabel = formatCommitSummaryLabel(draftStats, committing);

  const rowActions = useImportRowActions({
    group,
    activeDraft,
    draftMembers,
    filteredRows,
    discardRowTarget,
    refs: {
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
    },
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
  });

  const draftActions = useImportDraftActions({
    group,
    activeDraft,
    draftMembers,
    splitwiseInspectState,
    discardTarget,
    globalBusy,
    offline,
    refs: {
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
    },
    applyNewActiveDraft,
    syncRowFormsFromDraft,
    refreshParentOptions,
    handleSaveRow: rowActions.handleSaveRow,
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
  });

  return (
    <div className="stack-md">
      <div className="visually-hidden" aria-live="polite">
        {statusMessage}
      </div>

      {offline && (
        <div className="alert alert-warn" role="status" aria-live="polite">
          Offline — statement import requires an internet connection.
        </div>
      )}

      <fieldset className="offline-fieldset stack-md" disabled={offline}>
        <ImportUploadCard
          headingId={headingId}
          fileInputId={fileInputId}
          fileInputRef={fileInputRef}
          uploadError={uploadError}
          isDragOver={isDragOver}
          uploading={uploading}
          globalBusy={globalBusy}
          onDragOver={draftActions.handleDragOver}
          onDragLeave={draftActions.handleDragLeave}
          onDrop={draftActions.handleDrop}
          onFileSelected={(file) => void draftActions.handleParseFile(file)}
        />

        {splitwiseInspectState && (
          <SplitwiseSetupPanel
            key={`sw-setup-${splitwiseInspectSeqRef.current}`}
            group={group}
            currentUserId={currentUserId}
            file={splitwiseInspectState.file}
            inspected={splitwiseInspectState.inspected}
            busy={splitwiseBusy || uploading}
            error={splitwiseError}
            onCancel={() => {
              setSplitwiseInspectState(null);
              setSplitwiseError('');
            }}
            onSubmit={(params) => void draftActions.handleCreateSplitwiseDraft(params)}
          />
        )}

        <ImportDraftsList
          groupName={group.name}
          drafts={drafts}
          draftsLoading={draftsLoading}
          draftsError={draftsError}
          activeDraftId={activeDraft?.id ?? null}
          loadingDraftId={loadingDraftId}
          globalBusy={globalBusy}
          onOpenDraft={(draftId) => void draftActions.handleOpenDraft(draftId)}
          onRequestDiscard={setDiscardTarget}
        />
      </fieldset>

      {commitSuccess && (
        <ImportCommitBanner
          commitSuccess={commitSuccess}
          groupName={group.name}
          onViewLedger={onViewLedger}
        />
      )}

      {draftError && (
        <div className="alert alert-danger" role="alert">
          {draftError}
        </div>
      )}

      {/* Batch Draft Review Editor */}
      {activeDraft && draftStats && (
        <fieldset className="offline-fieldset stack-md" disabled={offline}>
          <section className="card stack-md import-review-card" aria-labelledby={reviewHeadingId}>
            <ImportDraftHeader
              reviewHeadingId={reviewHeadingId}
              reviewHeadingRef={reviewHeadingRef}
              activeDraft={activeDraft}
              draftStats={draftStats}
              groupName={group.name}
              groupCurrency={group.currency}
              balancePreview={balancePreview}
              draftMemberNames={draftMemberNames}
              commitSummaryLabel={commitSummaryLabel}
              globalBusy={globalBusy}
              filterMode={filterMode}
              filteredRows={filteredRows}
              compactView={compactView}
              onCommitSelected={() => void draftActions.handleCommitSelected()}
              onRequestDiscardDraft={setDiscardTarget}
              onFilterModeChange={(mode) => {
                setFilterMode(mode);
                setPage(0);
              }}
              onBulkSelect={(mode) => void rowActions.handleBulkSelect(mode)}
              onToggleCompactView={() => setCompactView((v) => !v)}
            />

            {activeDraft.rows.length === 0 ? (
              <div className="empty-cycle">
                All rows have been removed from this draft. You can discard the empty draft or
                upload another statement.
              </div>
            ) : filteredRows.length === 0 ? (
              <div className="empty-cycle">No draft rows match the active filter.</div>
            ) : (
              <div className="import-row-list">
                {pagedRows.map((row) => (
                  <ImportRowCard
                    key={row.id}
                    activeDraft={activeDraft}
                    row={row}
                    rowForm={rowForms[row.id]}
                    group={group}
                    currentUserId={currentUserId}
                    draftMembers={draftMembers}
                    draftMemberNames={draftMemberNames}
                    suggestedTags={suggestedTags}
                    suggestedMetadataKeys={suggestedMetadataKeys}
                    textSuggestions={textSuggestions}
                    parentOptions={parentOptions}
                    parentOptionsError={parentOptionsError}
                    compactView={compactView}
                    isExpanded={!compactView || expandedRowIds.has(row.id)}
                    isSaving={savingRowIds.has(row.id)}
                    isDeleting={deletingRowIds.has(row.id)}
                    isMarkedSaved={savedRowIds.has(row.id)}
                    rowError={rowErrors[row.id]}
                    globalRowLock={globalRowLock}
                    updateRowField={rowActions.updateRowField}
                    onToggleSelected={(r, next) => void rowActions.handleToggleRowSelected(r, next)}
                    onToggleReplace={(r, next) => void rowActions.handleToggleRowReplace(r, next)}
                    onSaveRow={(r) => void rowActions.handleSaveRow(r)}
                    onRequestDiscardRow={setDiscardRowTarget}
                    onToggleExpandRow={rowActions.toggleExpandRow}
                  />
                ))}
              </div>
            )}

            <ImportPagination
              safePage={safePage}
              totalPages={totalPages}
              totalFilteredRows={filteredRows.length}
              onPageChange={setPage}
            />
          </section>
        </fieldset>
      )}

      <ImportConfirmDialogs
        groupName={group.name}
        groupCurrency={group.currency}
        offline={offline}
        discardTarget={discardTarget}
        discarding={discarding}
        onCloseDiscardDraft={() => setDiscardTarget(null)}
        onConfirmDiscardDraft={() => void draftActions.handleConfirmDiscardDraft()}
        discardRowTarget={discardRowTarget}
        discardingRow={discardingRow}
        onCloseDiscardRow={() => setDiscardRowTarget(null)}
        onConfirmDiscardRow={() => void rowActions.handleConfirmDiscardRow()}
        confirmCommitOpen={confirmCommitOpen}
        committing={committing}
        onCloseConfirmCommit={() => setConfirmCommitOpen(false)}
        onConfirmCommit={() => void draftActions.handleCommitSelected(true)}
        draftStats={draftStats}
        activeDraft={activeDraft}
        parentOptionsCount={parentOptions.length}
        balancePreview={balancePreview}
        draftMemberNames={draftMemberNames}
      />
    </div>
  );
}
