import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type DragEvent,
} from 'react';
import {
  api,
  ApiError,
  type GroupDetailDTO,
  type GroupMemberDTO,
  type ImportDraftDTO,
  type ImportDraftRowDTO,
  type ImportDraftSource,
  type ImportDraftSummaryDTO,
  type ImportParserMode,
  type ImportRowSplitMode,
  type ImportSplitConfig,
  type LedgerResponse,
  type UpdateImportDraftRowInput,
} from '../api/client';
import { formatDateWithYear, formatShortDate } from '../lib/dates';
import { formatExpenseTitle } from '../lib/expenseLabel';
import {
  allocateByWeights,
  allocateExactBigInt,
  centsToInputValue,
  formatCents,
  formatNum,
  formatScaledDecimalBigInt,
  parseDollarsToCents,
  parseScaledDecimalBigInt,
} from '../lib/money';
import {
  compileMetadataDraft,
  createMetadataPairsFromRecord,
  MetadataPairsEditor,
  type MetadataPairRow,
} from './MetadataPairsEditor';
import { ModalDialog } from './ModalDialog';
import { TagsAutocompleteInput } from './TagsAutocompleteInput';

const MAX_IMPORT_UPLOAD_BYTES = 10 * 1024 * 1024; // 10 MiB
const WEIGHT_SCALE_DECIMALS = 6;
const ONE_HUNDRED_PERCENT_SCALED = 100_000_000n;
const PERCENT_TOLERANCE_SCALED = 50_000n; // ±0.05% matching Go ledger engine

interface ImportViewProps {
  group: GroupDetailDTO;
  currentUserId: string;
  drafts: ImportDraftSummaryDTO[];
  draftsLoading: boolean;
  draftsError: string;
  suggestedTags?: string[];
  suggestedMetadataKeys?: string[];
  onDraftsChanged: () => void;
  onCommitted: () => void;
  onViewLedger: () => void;
}

interface ParentExpenseOption {
  id: string;
  description: string;
  expenseDate: string;
  amountCents: number;
  settled: boolean;
}

interface RowFormState {
  selected: boolean;
  payee: string;
  description: string;
  rowDate: string;
  amountDollars: string;
  category: string;
  tagsText: string;
  metadataPairs: MetadataPairRow[];
  paidByUserId: string;
  isRefund: boolean;
  replaceExisting: boolean;
  replaceExpenseId: string;
  suggestedParentExpenseId: string;
  splitMode: ImportRowSplitMode;
  participants: string[];
  percents: Record<string, string>;
  exacts: Record<string, string>;
  shares: Record<string, string>;
}

const SOURCE_LABELS: Record<ImportDraftSource, string> = {
  usaa: 'USAA',
  citi: 'CITI',
  usbank: 'US BANK',
  bilt: 'BILT',
  splitwise: 'SPLITWISE',
  generic: 'GENERIC',
  pdf: 'PDF',
};

const SPLIT_MODE_LABELS: Record<ImportRowSplitMode, string> = {
  default: 'Group default',
  equal: 'Equal',
  percent: 'Percent (%)',
  exact: 'Exact ($)',
  shares: 'Shares',
};

function parserModeBadgeClass(mode: ImportParserMode): string {
  if (mode === 'mock_pdf') {
    return 'badge badge-warn';
  }
  if (mode === 'gemini_pdf') {
    return 'badge badge-accent';
  }
  return 'badge badge-ok';
}

function normalizeTagsText(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(',')) {
    const clean = part.trim().replace(/^#+/, '').toLowerCase();
    if (clean && !seen.has(clean)) {
      seen.add(clean);
      out.push(clean);
    }
  }
  return out;
}

function hasTooManyDecimals(raw: string): boolean {
  const cleaned = raw.trim().replace(/^\$/, '');
  const dot = cleaned.indexOf('.');
  return dot >= 0 && cleaned.slice(dot + 1).length > 2;
}

function buildParentExpenseOptions(res: LedgerResponse): ParentExpenseOption[] {
  const byId = new Map<string, ParentExpenseOption>();
  for (const e of res.open_expenses) {
    byId.set(e.id, {
      id: e.id,
      description: formatExpenseTitle(e.payee, e.description),
      expenseDate: e.expense_date,
      amountCents: e.amount_cents,
      settled: false,
    });
  }
  for (const s of res.settled_items) {
    if (s.removed_above_line || byId.has(s.expense_id)) {
      continue;
    }
    byId.set(s.expense_id, {
      id: s.expense_id,
      description: formatExpenseTitle(s.payee, s.description),
      expenseDate: s.expense_date,
      amountCents: s.adjusted_total_cents > 0 ? s.adjusted_total_cents : s.total_cents,
      settled: true,
    });
  }
  return Array.from(byId.values()).sort((a, b) =>
    b.expenseDate.localeCompare(a.expenseDate),
  );
}

function buildRowFormState(
  row: ImportDraftRowDTO,
  members: GroupMemberDTO[],
): RowFormState {
  const memberIds = members.map((m) => m.id);
  const cfg = row.split_config ?? {};
  const equalPct = memberIds.length > 0 ? 100 / memberIds.length : 0;
  const eqAlloc = allocateByWeights(
    row.amount_cents,
    Object.fromEntries(memberIds.map((id) => [id, 1])),
  );

  const hasConfiguredParticipants = Boolean(
    cfg.participants && cfg.participants.length > 0,
  );
  const participants = hasConfiguredParticipants
    ? cfg.participants!.filter((id) => memberIds.includes(id))
    : memberIds.slice();

  const hasConfiguredPercents = Boolean(
    cfg.percents && Object.keys(cfg.percents).length > 0,
  );
  const hasConfiguredExacts = Boolean(
    cfg.exact_cents && Object.keys(cfg.exact_cents).length > 0,
  );
  const hasConfiguredShares = Boolean(
    cfg.shares && Object.keys(cfg.shares).length > 0,
  );

  const percents: Record<string, string> = {};
  const exacts: Record<string, string> = {};
  const shares: Record<string, string> = {};

  for (const id of memberIds) {
    percents[id] = hasConfiguredPercents
      ? id in cfg.percents!
        ? formatNum(cfg.percents![id])
        : '0'
      : formatNum(equalPct);
    exacts[id] = hasConfiguredExacts
      ? id in cfg.exact_cents!
        ? centsToInputValue(cfg.exact_cents![id])
        : '0.00'
      : centsToInputValue(eqAlloc[id] ?? 0);
    shares[id] = hasConfiguredShares
      ? id in cfg.shares!
        ? formatNum(cfg.shares![id])
        : '0'
      : '1';
  }

  return {
    selected: row.selected,
    payee: row.payee ?? '',
    description: row.description,
    rowDate: row.row_date,
    amountDollars: centsToInputValue(row.amount_cents),
    category: row.category || 'Other',
    tagsText: row.tags.join(', '),
    metadataPairs: createMetadataPairsFromRecord(row.metadata),
    paidByUserId: row.paid_by_user_id,
    isRefund: row.is_refund,
    replaceExisting: Boolean(row.replace_existing),
    replaceExpenseId: row.replace_expense_id ?? '',
    suggestedParentExpenseId: row.suggested_parent_expense_id ?? '',
    splitMode: row.split_mode,
    participants: participants.length > 0 ? participants : memberIds.slice(),
    percents,
    exacts,
    shares,
  };
}

function metadataRecordsEqual(
  a: Record<string, string> | undefined,
  b: Record<string, string> | undefined,
): boolean {
  const recA = a ?? {};
  const recB = b ?? {};
  const keysA = Object.keys(recA);
  const keysB = Object.keys(recB);
  if (keysA.length !== keysB.length) {
    return false;
  }
  return keysA.every((k) => k in recB && recA[k] === recB[k]);
}

function formatMetadataCountLabel(count: number): string {
  return count === 1 ? '1 metadata pair' : `${count} metadata pairs`;
}

function bigIntRecordToNumbers(
  src: Record<string, bigint>,
): Record<string, number> {
  const out: Record<string, number> = {};
  for (const [k, v] of Object.entries(src)) {
    out[k] = Number(v);
  }
  return out;
}

function compileSplitPreview(
  state: RowFormState,
  members: GroupMemberDTO[],
  amountCents: number | null,
): {
  splitConfig?: ImportSplitConfig;
  breakdown?: Record<string, number>;
  error?: string;
} {
  if (state.splitMode === 'default') {
    return {};
  }
  const memberIds = members.map((m) => m.id);
  if (state.splitMode === 'equal') {
    if (state.participants.length === 0) {
      return { error: 'Select at least one participant for equal split.' };
    }
    const weights: Record<string, bigint> = Object.fromEntries(
      state.participants.map((id) => [id, 1n]),
    );
    return {
      splitConfig: { participants: state.participants },
      breakdown:
        amountCents && amountCents > 0
          ? bigIntRecordToNumbers(allocateExactBigInt(BigInt(amountCents), weights))
          : undefined,
    };
  }
  if (state.splitMode === 'percent') {
    const percents: Record<string, number> = {};
    const scaledWeights: Record<string, bigint> = {};
    let scaledSum = 0n;
    for (const id of memberIds) {
      const raw = state.percents[id] ?? '0';
      const scaled = parseScaledDecimalBigInt(raw, WEIGHT_SCALE_DECIMALS);
      if (scaled === null || scaled < 0n) {
        return { error: 'Percentages must be non-negative numbers (up to 6 decimals).' };
      }
      scaledWeights[id] = scaled;
      percents[id] = Number(formatScaledDecimalBigInt(scaled, WEIGHT_SCALE_DECIMALS));
      scaledSum += scaled;
    }
    const diff =
      scaledSum >= ONE_HUNDRED_PERCENT_SCALED
        ? scaledSum - ONE_HUNDRED_PERCENT_SCALED
        : ONE_HUNDRED_PERCENT_SCALED - scaledSum;
    if (diff > PERCENT_TOLERANCE_SCALED) {
      return {
        error: `Percentages sum to ${formatScaledDecimalBigInt(scaledSum, WEIGHT_SCALE_DECIMALS)}% — must equal 100% (±0.05%).`,
      };
    }
    return {
      splitConfig: { percents },
      breakdown:
        amountCents && amountCents > 0
          ? bigIntRecordToNumbers(allocateExactBigInt(BigInt(amountCents), scaledWeights))
          : undefined,
    };
  }
  if (state.splitMode === 'exact') {
    if (amountCents === null || amountCents <= 0) {
      return { error: 'Enter a valid amount before setting exact splits.' };
    }
    const exactCents: Record<string, number> = {};
    let sum = 0;
    for (const id of memberIds) {
      const parsed = parseDollarsToCents(state.exacts[id] || '0');
      if (parsed === null) {
        return { error: 'Exact splits must be valid non-negative dollar amounts.' };
      }
      exactCents[id] = parsed;
      sum += parsed;
    }
    if (sum !== amountCents) {
      return {
        error: `Exact splits total ${formatCents(sum)} — must equal ${formatCents(amountCents)}.`,
      };
    }
    return {
      splitConfig: { exact_cents: exactCents },
      breakdown: exactCents,
    };
  }
  // shares
  const shares: Record<string, number> = {};
  const scaledWeights: Record<string, bigint> = {};
  let scaledSum = 0n;
  for (const id of memberIds) {
    const raw = state.shares[id] ?? '0';
    const scaled = parseScaledDecimalBigInt(raw, WEIGHT_SCALE_DECIMALS);
    if (scaled === null || scaled < 0n) {
      return { error: 'Share weights must be non-negative numbers (up to 6 decimals).' };
    }
    if (scaled > 0n) {
      scaledWeights[id] = scaled;
      shares[id] = Number(formatScaledDecimalBigInt(scaled, WEIGHT_SCALE_DECIMALS));
      scaledSum += scaled;
    }
  }
  if (scaledSum <= 0n) {
    return { error: 'At least one member must have a positive share weight.' };
  }
  return {
    splitConfig: { shares },
    breakdown:
      amountCents && amountCents > 0
        ? bigIntRecordToNumbers(allocateExactBigInt(BigInt(amountCents), scaledWeights))
        : undefined,
  };
}

function compileRowPatch(
  state: RowFormState,
  serverRow: ImportDraftRowDTO,
  members: GroupMemberDTO[],
): { payload?: UpdateImportDraftRowInput; error?: string } {
  const payee = state.payee.trim();
  const description = state.description.trim();
  if (!payee && !description) {
    return { error: 'Enter a payee, a description, or both.' };
  }
  const rowDate = state.rowDate.trim();
  if (!/^\d{4}-\d{2}-\d{2}$/.test(rowDate)) {
    return { error: 'Enter a valid date (YYYY-MM-DD).' };
  }
  if (hasTooManyDecimals(state.amountDollars)) {
    return { error: 'Amount can have at most 2 decimal places.' };
  }
  const amountCents = parseDollarsToCents(state.amountDollars);
  if (amountCents === null || amountCents <= 0) {
    return { error: 'Enter a positive dollar amount.' };
  }

  const payload: UpdateImportDraftRowInput = {
    row_date: rowDate,
    payee,
    description,
    amount_cents: amountCents,
    is_refund: state.isRefund,
    category: state.category || undefined,
    tags: normalizeTagsText(state.tagsText),
    paid_by_user_id: state.paidByUserId,
    selected: state.selected,
  };

  if (state.isRefund) {
    // Refund rows ignore custom split overrides and replacement flags so they never block saving.
    payload.split_mode = 'default';
    if (serverRow.replace_existing || serverRow.replace_expense_id) {
      payload.replace_existing = false;
      payload.replace_expense_id = '';
    }
    const trimmedParent = state.suggestedParentExpenseId.trim();
    if (trimmedParent) {
      payload.suggested_parent_expense_id = trimmedParent;
    } else if (serverRow.is_refund && Boolean(serverRow.suggested_parent_expense_id)) {
      // Only send empty string when explicitly clearing an existing saved parent link;
      // toggling false -> true without picking a parent lets the server auto-suggest one.
      payload.suggested_parent_expense_id = '';
    }
  } else {
    const splitCompiled = compileSplitPreview(state, members, amountCents);
    if (splitCompiled.error) {
      return { error: splitCompiled.error };
    }
    const metaCompiled = compileMetadataDraft(state.metadataPairs);
    if (metaCompiled.error) {
      return { error: metaCompiled.error };
    }
    const nextMeta = metaCompiled.metadata ?? {};
    if (!metadataRecordsEqual(nextMeta, serverRow.metadata)) {
      payload.metadata = nextMeta;
    }
    payload.split_mode = state.splitMode;
    if (state.splitMode !== 'default' && splitCompiled.splitConfig) {
      payload.split_config = splitCompiled.splitConfig;
    }
    if (state.replaceExisting !== Boolean(serverRow.replace_existing) || state.replaceExpenseId !== (serverRow.replace_expense_id ?? '')) {
      payload.replace_existing = state.replaceExisting;
      payload.replace_expense_id = state.replaceExisting
        ? state.replaceExpenseId || serverRow.duplicate_of_expense_id || ''
        : '';
    }
  }
  return { payload };
}

function isRowDirty(
  server: ImportDraftRowDTO,
  local: RowFormState | undefined,
  members: GroupMemberDTO[],
): boolean {
  if (!local || server.committed_at) {
    return false;
  }
  const baseline = buildRowFormState(server, members);
  if (
    local.payee !== baseline.payee ||
    local.description !== baseline.description ||
    local.rowDate !== baseline.rowDate ||
    local.amountDollars !== baseline.amountDollars ||
    local.category !== baseline.category ||
    local.paidByUserId !== baseline.paidByUserId ||
    local.isRefund !== baseline.isRefund ||
    local.replaceExisting !== baseline.replaceExisting ||
    local.replaceExpenseId !== baseline.replaceExpenseId ||
    local.suggestedParentExpenseId !== baseline.suggestedParentExpenseId ||
    local.splitMode !== baseline.splitMode
  ) {
    return true;
  }
  const localTags = normalizeTagsText(local.tagsText).join(',');
  const baseTags = normalizeTagsText(baseline.tagsText).join(',');
  if (localTags !== baseTags) {
    return true;
  }
  if (local.isRefund) {
    return false;
  }
  const metaCompiled = compileMetadataDraft(local.metadataPairs);
  if (metaCompiled.error || !metadataRecordsEqual(metaCompiled.metadata, server.metadata)) {
    return true;
  }
  if (local.splitMode === 'equal') {
    const a = [...local.participants].sort().join(',');
    const b = [...baseline.participants].sort().join(',');
    return a !== b;
  }
  if (local.splitMode === 'percent') {
    return members.some((m) => local.percents[m.id] !== baseline.percents[m.id]);
  }
  if (local.splitMode === 'exact') {
    return members.some((m) => local.exacts[m.id] !== baseline.exacts[m.id]);
  }
  if (local.splitMode === 'shares') {
    return members.some((m) => local.shares[m.id] !== baseline.shares[m.id]);
  }
  return false;
}

export function ImportView({
  group,
  currentUserId,
  drafts,
  draftsLoading,
  draftsError,
  suggestedTags = [],
  suggestedMetadataKeys = [],
  onDraftsChanged,
  onCommitted,
  onViewLedger,
}: ImportViewProps) {
  const fileInputId = useId();
  const geminiCheckboxId = useId();
  const headingId = useId();
  const reviewHeadingId = useId();

  const [allowGeminiPdf, setAllowGeminiPdf] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [uploadError, setUploadError] = useState('');
  const [retryPdfState, setRetryPdfState] = useState<{
    file: File;
    message: string;
  } | null>(null);
  const [isDragOver, setIsDragOver] = useState(false);

  const [activeDraft, setActiveDraft] = useState<ImportDraftDTO | null>(null);
  const [loadingDraftId, setLoadingDraftId] = useState<string | null>(null);
  const [draftError, setDraftError] = useState('');
  const [statusMessage, setStatusMessage] = useState('');
  const [commitSuccess, setCommitSuccess] = useState<{
    expenses: number;
    replaced: number;
    refunds: number;
    cleared: boolean;
  } | null>(null);
  const [confirmCommitOpen, setConfirmCommitOpen] = useState(false);

  const [rowForms, setRowForms] = useState<Record<string, RowFormState>>({});
  const [savingRowIds, setSavingRowIds] = useState<Set<string>>(() => new Set());
  const [deletingRowIds, setDeletingRowIds] = useState<Set<string>>(() => new Set());
  const [savedRowIds, setSavedRowIds] = useState<Set<string>>(() => new Set());
  const [rowErrors, setRowErrors] = useState<Record<string, string>>({});
  const [committing, setCommitting] = useState(false);
  const [discardTarget, setDiscardTarget] = useState<{
    id: string;
    label: string;
  } | null>(null);
  const [discarding, setDiscarding] = useState(false);
  const [discardRowTarget, setDiscardRowTarget] = useState<{
    draftId: string;
    rowId: string;
    label: string;
  } | null>(null);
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
  const busyRowIdsRef = useRef<Set<string>>(new Set());
  const busyCommitRef = useRef(false);
  const busyDiscardRef = useRef(false);
  const busyDiscardRowRef = useRef(false);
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
    busyRowIdsRef.current.clear();
    busyCommitRef.current = false;
    busyDiscardRef.current = false;
    busyDiscardRowRef.current = false;
    pendingFocusReviewRef.current = false;

    setUploading(false);
    setUploadError('');
    setRetryPdfState(null);
    setAllowGeminiPdf(false);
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
      parseAbortRef.current?.abort();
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
    setRowForms((prev) => {
      const next: Record<string, RowFormState> = {};
      for (const row of draft.rows) {
        const forceReset = options.resetRowIds?.has(row.id) ?? false;
        const existing = prev[row.id];
        if (!forceReset && options.preserveDirty && existing) {
          next[row.id] = existing;
        } else {
          next[row.id] = buildRowFormState(row, group.members);
        }
      }
      return next;
    });
  };

  const applyNewActiveDraft = (draft: ImportDraftDTO) => {
    draftSeqRef.current += 1;
    activeDraftIdRef.current = draft.id;
    pendingFocusReviewRef.current = true;
    setActiveDraft(draft);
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

  const handleParseFile = async (
    file: File | null | undefined,
    geminiOptIn: boolean,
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
    if (retryPdfState && file !== retryPdfState.file) {
      setRetryPdfState(null);
    }
    if (file.size > MAX_IMPORT_UPLOAD_BYTES) {
      setUploadError(
        `Statement file "${file.name}" exceeds the 10 MiB limit (${(file.size / (1024 * 1024)).toFixed(1)} MiB).`,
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
    setDraftError('');
    setCommitSuccess(null);
    setStatusMessage('');
    try {
      const draft = await api.parseStatement(
        targetGroupId,
        file,
        geminiOptIn,
        controller.signal,
      );
      if (
        controller.signal.aborted ||
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq
      ) {
        return;
      }
      setRetryPdfState(null);
      setAllowGeminiPdf(false);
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
      if (
        err instanceof ApiError &&
        err.status === 422 &&
        (err.code === 'pdf_local_extraction_failed' || err.allowGeminiRetry)
      ) {
        setRetryPdfState({ file, message: err.message });
        setUploadError('');
      } else {
        setRetryPdfState(null);
        setUploadError(
          err instanceof Error ? err.message : 'Failed to parse statement.',
        );
      }
    } finally {
      if (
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

  const handleOpenDraft = async (draftId: string) => {
    if (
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

    const compiled = compileRowPatch(local, row, group.members);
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
          [row.id]: buildRowFormState(refreshedRow, group.members),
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

  const handleCommitSelected = async (skipConfirm = false) => {
    if (
      !activeDraft ||
      busyCommitRef.current ||
      busyDiscardRef.current ||
      busyDiscardRowRef.current ||
      busyParseRef.current ||
      busyRowIdsRef.current.size > 0
    ) {
      return;
    }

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
    for (const row of activeDraft.rows) {
      if (row.committed_at) {
        continue;
      }
      const local = rowFormsRef.current[row.id];
      const isSelected = local ? local.selected : row.selected;
      const isRefund = local ? local.isRefund : row.is_refund;
      const isReplace = !isRefund && (local ? local.replaceExisting : Boolean(row.replace_existing));
      const dirty = isRowDirty(row, local, group.members);
      if (isSelected) {
        selectedCount += 1;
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
            return;
          }
        }
        if (local) {
          const localTitle =
            formatExpenseTitle(local.payee, local.description) ||
            formatExpenseTitle(row.payee, row.description);
          const compiled = compileRowPatch(local, row, group.members);
          if (compiled.error) {
            setRowErrors((prev) => ({
              ...prev,
              [row.id]: compiled.error ?? 'Invalid row fields.',
            }));
            setDraftError(
              `Fix validation errors on "${localTitle}" before committing.`,
            );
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

    if (!skipConfirm && selectedReplacements > 0) {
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
      setActiveDraft((prev) => (prev && prev.id === draftId ? res.draft : prev));
      syncRowFormsFromDraft(res.draft, { preserveDirty: true });
      setCommitSuccess({
        expenses: res.committed_expenses.length,
        replaced: replacedCount,
        refunds: res.committed_refunds.length,
        cleared: res.cleared,
      });
      setStatusMessage(
        replacedCount > 0
          ? `Committed ${res.committed_expenses.length} new ${res.committed_expenses.length === 1 ? 'expense' : 'expenses'}, ${replacedCount} ${replacedCount === 1 ? 'replacement' : 'replacements'}, and ${res.committed_refunds.length} linked ${res.committed_refunds.length === 1 ? 'refund' : 'refunds'} to ${group.name}.`
          : `Committed ${res.committed_expenses.length} ${res.committed_expenses.length === 1 ? 'expense' : 'expenses'} and ${res.committed_refunds.length} linked ${res.committed_refunds.length === 1 ? 'refund' : 'refunds'} to ${group.name}.`,
      );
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

  const anyRowBusy = savingRowIds.size > 0 || deletingRowIds.size > 0;
  const globalBusy = uploading || committing || discarding || discardingRow || anyRowBusy;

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
    if (globalBusy) {
      return;
    }
    const file = e.dataTransfer.files?.[0];
    if (file) {
      void handleParseFile(file, allowGeminiPdf);
    }
  };

  const draftStats = useMemo(() => {
    if (!activeDraft) {
      return null;
    }
    let selectedNewExpenses = 0;
    let selectedReplacements = 0;
    let selectedRefunds = 0;
    let refundsTotal = 0;
    let duplicates = 0;
    let committed = 0;
    let dirtyCount = 0;
    const replacementTargets: Array<{ rowTitle: string; targetTitle: string }> = [];
    for (const row of activeDraft.rows) {
      if (row.committed_at) {
        committed += 1;
        continue;
      }
      const local = rowForms[row.id];
      const isSelected = local ? local.selected : row.selected;
      const isRefund = local ? local.isRefund : row.is_refund;
      const isReplace = !isRefund && (local ? local.replaceExisting : Boolean(row.replace_existing));
      if (isRefund) {
        refundsTotal += 1;
      }
      if (row.duplicate_of_expense_id) {
        duplicates += 1;
      }
      if (isSelected) {
        if (isRefund) {
          selectedRefunds += 1;
        } else if (isReplace) {
          selectedReplacements += 1;
          replacementTargets.push({
            rowTitle:
              (local ? formatExpenseTitle(local.payee, local.description) : '') ||
              formatExpenseTitle(row.payee, row.description),
            targetTitle:
              row.replace_expense_description ||
              row.duplicate_of_description ||
              'existing expense',
          });
        } else {
          selectedNewExpenses += 1;
        }
      }
      if (isRowDirty(row, local, group.members)) {
        dirtyCount += 1;
      }
    }
    return {
      total: activeDraft.rows.length,
      selectedExpenses: selectedNewExpenses,
      selectedReplacements,
      selectedRefunds,
      selectedTotal: selectedNewExpenses + selectedReplacements + selectedRefunds,
      replacementTargets,
      refundsTotal,
      duplicates,
      committed,
      dirtyCount,
    };
  }, [activeDraft, rowForms, group.members]);

  const commitSummaryLabel = draftStats
    ? (() => {
        if (committing) {
          return 'Committing…';
        }
        const parts: string[] = [];
        if (draftStats.selectedReplacements > 0) {
          if (draftStats.selectedExpenses > 0) {
            parts.push(`${draftStats.selectedExpenses} new`);
          }
          parts.push(
            `${draftStats.selectedReplacements} ${draftStats.selectedReplacements === 1 ? 'replacement' : 'replacements'}`,
          );
          if (draftStats.selectedRefunds > 0) {
            parts.push(
              `${draftStats.selectedRefunds} ${draftStats.selectedRefunds === 1 ? 'refund' : 'refunds'}`,
            );
          }
        } else {
          if (draftStats.selectedExpenses > 0) {
            parts.push(
              `${draftStats.selectedExpenses} ${draftStats.selectedExpenses === 1 ? 'expense' : 'expenses'}`,
            );
          }
          if (draftStats.selectedRefunds > 0) {
            parts.push(
              `${draftStats.selectedRefunds} ${draftStats.selectedRefunds === 1 ? 'refund' : 'refunds'}`,
            );
          }
        }
        return parts.length > 0
          ? `Commit Selected (${draftStats.selectedTotal}: ${parts.join(', ')})`
          : 'Commit Selected (0)';
      })()
    : 'Commit Selected (0)';

  const renderSplitControls = (
    row: ImportDraftRowDTO,
    local: RowFormState,
    disabled: boolean,
  ) => {
    const amountCents = parseDollarsToCents(local.amountDollars);
    const preview = compileSplitPreview(local, group.members, amountCents);
    if (local.splitMode === 'default') {
      return null;
    }

    const setPercentVal = (memberId: string, val: string) => {
      updateRowField(row.id, (prev) => {
        const nextPercents = { ...prev.percents, [memberId]: val };
        if (group.members.length === 2) {
          const other = group.members.find((m) => m.id !== memberId);
          const scaled = parseScaledDecimalBigInt(val, WEIGHT_SCALE_DECIMALS);
          if (
            other &&
            val.trim() !== '' &&
            scaled !== null &&
            scaled >= 0n &&
            scaled <= ONE_HUNDRED_PERCENT_SCALED
          ) {
            nextPercents[other.id] = formatScaledDecimalBigInt(
              ONE_HUNDRED_PERCENT_SCALED - scaled,
              WEIGHT_SCALE_DECIMALS,
            );
          }
        }
        return { ...prev, percents: nextPercents };
      });
    };

    const rowTitle =
      formatExpenseTitle(local.payee, local.description) ||
      formatExpenseTitle(row.payee, row.description);

    return (
      <div className="import-split-panel">
        {local.splitMode === 'equal' && (
          <fieldset className="fieldset-plain">
            <legend className="hint" style={{ fontWeight: 650, marginBottom: '0.25rem' }}>
              Equal split participants for {rowTitle}
            </legend>
            <div className="checkbox-row">
              {group.members.map((m) => {
                const checked = local.participants.includes(m.id);
                return (
                  <label key={m.id} className="checkbox-pill">
                    <input
                      type="checkbox"
                      disabled={disabled}
                      checked={checked}
                      onChange={() =>
                        updateRowField(row.id, (prev) => ({
                          ...prev,
                          participants: checked
                            ? prev.participants.filter((id) => id !== m.id)
                            : [...prev.participants, m.id],
                        }))
                      }
                    />
                    <span>{m.name}</span>
                  </label>
                );
              })}
            </div>
          </fieldset>
        )}

        {local.splitMode === 'percent' && (
          <fieldset className="fieldset-plain">
            <legend className="hint" style={{ fontWeight: 650, marginBottom: '0.25rem' }}>
              Percent split for {rowTitle}
            </legend>
            <div className="import-split-inputs">
              {group.members.map((m) => {
                const id = `import-row-${row.id}-pct-${m.id}`;
                return (
                  <div key={m.id} className="import-split-member">
                    <label htmlFor={id}>{m.name} %</label>
                    <input
                      id={id}
                      type="number"
                      step="0.01"
                      min="0"
                      max="100"
                      disabled={disabled}
                      className="input input-compact mono tabular"
                      value={local.percents[m.id] ?? ''}
                      onChange={(e) => setPercentVal(m.id, e.target.value)}
                    />
                  </div>
                );
              })}
            </div>
          </fieldset>
        )}

        {local.splitMode === 'exact' && (
          <fieldset className="fieldset-plain">
            <legend className="hint" style={{ fontWeight: 650, marginBottom: '0.25rem' }}>
              Exact split amounts for {rowTitle}
            </legend>
            <div className="import-split-inputs">
              {group.members.map((m) => {
                const id = `import-row-${row.id}-exact-${m.id}`;
                return (
                  <div key={m.id} className="import-split-member">
                    <label htmlFor={id}>{m.name} $</label>
                    <input
                      id={id}
                      type="number"
                      step="0.01"
                      min="0"
                      disabled={disabled}
                      className="input input-compact mono tabular"
                      value={local.exacts[m.id] ?? ''}
                      onChange={(e) =>
                        updateRowField(row.id, (prev) => ({
                          ...prev,
                          exacts: { ...prev.exacts, [m.id]: e.target.value },
                        }))
                      }
                    />
                  </div>
                );
              })}
            </div>
          </fieldset>
        )}

        {local.splitMode === 'shares' && (
          <fieldset className="fieldset-plain">
            <legend className="hint" style={{ fontWeight: 650, marginBottom: '0.25rem' }}>
              Share weights for {rowTitle}
            </legend>
            <div className="import-split-inputs">
              {group.members.map((m) => {
                const id = `import-row-${row.id}-shares-${m.id}`;
                return (
                  <div key={m.id} className="import-split-member">
                    <label htmlFor={id}>{m.name} shares</label>
                    <input
                      id={id}
                      type="number"
                      step="any"
                      min="0"
                      disabled={disabled}
                      className="input input-compact mono tabular"
                      value={local.shares[m.id] ?? ''}
                      onChange={(e) =>
                        updateRowField(row.id, (prev) => ({
                          ...prev,
                          shares: { ...prev.shares, [m.id]: e.target.value },
                        }))
                      }
                    />
                  </div>
                );
              })}
            </div>
          </fieldset>
        )}

        {preview.error ? (
          <div className="hint tone-neg" role="status" aria-live="polite">
            {preview.error}
          </div>
        ) : preview.breakdown ? (
          <div className="split-summary-box tabular">
            {group.members
              .filter(
                (m) =>
                  (preview.breakdown?.[m.id] ?? 0) > 0 ||
                  local.splitMode !== 'equal',
              )
              .map((m) => `${m.name}: ${formatCents(preview.breakdown?.[m.id] ?? 0)}`)
              .join(' · ')}
          </div>
        ) : null}
      </div>
    );
  };

  return (
    <div className="stack-md">
      <div className="visually-hidden" aria-live="polite">
        {statusMessage}
      </div>

      {/* Zero-retention Upload Card */}
      <section className="card stack-sm" aria-labelledby={headingId}>
        <div className="flex-between">
          <div>
            <h2 id={headingId} className="import-heading">
              Statement Import
            </h2>
            <p className="hint" style={{ margin: '0.15rem 0 0' }}>
              Auto-detects USAA, Citi, US Bank, Bilt, Splitwise, generic CSV, and PDF statements.
            </p>
          </div>
          <span className="badge badge-ok">Zero-retention</span>
        </div>

        <div className="alert import-privacy-banner">
          <strong>Privacy guarantee:</strong> Uploaded CSV/PDF statements are parsed strictly in memory and immediately discarded — raw files are never saved to disk or storage.
        </div>

        {uploadError && (
          <div className="alert alert-danger" role="alert">
            {uploadError}
          </div>
        )}

        {retryPdfState && (
          <div className="alert alert-warn import-retry-callout" role="alert">
            <div className="stack-sm" style={{ gap: '0.35rem' }}>
              <div>
                <strong>Local PDF parsing could not extract transactions</strong>
                {retryPdfState.file.name ? ` from ${retryPdfState.file.name}` : ''}.
              </div>
              <p className="hint" style={{ margin: 0, color: 'inherit' }}>
                {retryPdfState.message} Raw PDF bytes stay strictly in memory and are discarded immediately after parsing.
              </p>
              <div className="flex-wrap">
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  disabled={globalBusy}
                  onClick={() => {
                    setAllowGeminiPdf(true);
                    void handleParseFile(retryPdfState.file, true);
                  }}
                >
                  {uploading ? 'Retrying…' : 'Retry with Gemini opt-in'}
                </button>
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={globalBusy}
                  onClick={() => {
                    setRetryPdfState(null);
                    setAllowGeminiPdf(false);
                  }}
                >
                  Cancel
                </button>
              </div>
            </div>
          </div>
        )}

        <div
          className={`receipt-dropzone import-dropzone${isDragOver ? ' is-dragover' : ''}`}
          onDragOver={handleDragOver}
          onDragLeave={handleDragLeave}
          onDrop={handleDrop}
        >
          <div className="receipt-dropzone-icon" aria-hidden="true">
            📄
          </div>
          <p className="receipt-dropzone-title">
            Drop a CSV or PDF statement here, or choose a file
          </p>
          <p className="hint" style={{ margin: 0 }}>
            Up to 10 MiB. Autopay and bill-payment rows are skipped automatically.
          </p>
          <input
            ref={fileInputRef}
            id={fileInputId}
            name="statement"
            type="file"
            accept=".csv,text/csv,application/pdf,.pdf"
            className="sr-only-file-input"
            disabled={globalBusy}
            onChange={(e) => void handleParseFile(e.target.files?.[0], allowGeminiPdf)}
          />
          <label htmlFor={fileInputId} className="btn btn-primary">
            {uploading ? 'Parsing Statement…' : 'Choose Statement File'}
          </label>
        </div>

        <label htmlFor={geminiCheckboxId} className="import-optin-row">
          <input
            id={geminiCheckboxId}
            name="allow_gemini_pdf"
            type="checkbox"
            checked={allowGeminiPdf}
            disabled={globalBusy}
            onChange={(e) => setAllowGeminiPdf(e.target.checked)}
          />
          <span>
            Allow sending this PDF transiently to Gemini if local parsing cannot read it
          </span>
        </label>
      </section>

      {/* Private Drafts List Card */}
      <section className="card stack-sm" aria-label="Your private drafts">
        <div className="flex-between">
          <div>
            <h2 className="import-heading">Your Private Drafts</h2>
            <p className="hint" style={{ margin: '0.15rem 0 0' }}>
              🔒 Private to you — invisible to your partner until committed
            </p>
          </div>
          <span className="badge tabular">
            {drafts.length} {drafts.length === 1 ? 'draft' : 'drafts'}
          </span>
        </div>

        {draftsError && (
          <div className="alert alert-danger" role="alert">
            {draftsError}
          </div>
        )}

        {draftsLoading && drafts.length === 0 ? (
          <p className="hint" style={{ margin: 0 }}>
            Loading your private drafts…
          </p>
        ) : drafts.length === 0 ? (
          <div className="empty-cycle">
            No open private drafts for {group.name}. Upload a statement above to start reviewing candidate transactions.
          </div>
        ) : (
          <div className="import-draft-list">
            {drafts.map((d) => {
              const isActive = activeDraft?.id === d.id;
              const isLoading = loadingDraftId === d.id;
              const label = d.filename_hint || `${SOURCE_LABELS[d.source]} statement`;
              return (
                <article
                  key={d.id}
                  className={`import-draft-item${isActive ? ' is-active' : ''}`}
                >
                  <div className="import-draft-item-main">
                    <div className="card-title-row">
                      <span>{label}</span>
                      <span className="badge badge-accent">
                        {SOURCE_LABELS[d.source]}
                      </span>
                      <span className={parserModeBadgeClass(d.parser_mode)}>
                        {d.parser_mode}
                      </span>
                      <span className="badge">🔒 Private</span>
                    </div>
                    <div className="card-meta tabular">
                      {d.uncommitted_rows} open · {d.selected_rows} selected ·{' '}
                      {d.duplicate_rows}{' '}
                      {d.duplicate_rows === 1 ? 'duplicate' : 'duplicates'}
                      {d.committed_rows > 0 ? ` · ${d.committed_rows} committed` : ''}
                    </div>
                  </div>
                  <div className="flex-wrap">
                    <button
                      type="button"
                      className={`btn btn-sm${isActive ? '' : ' btn-primary'}`}
                      aria-label={`${isActive ? 'Reload' : 'Open Draft'} ${label}`}
                      disabled={isLoading || globalBusy}
                      onClick={() => void handleOpenDraft(d.id)}
                    >
                      {isLoading ? 'Opening…' : isActive ? 'Reload' : 'Open Draft'}
                    </button>
                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      aria-label={`Discard ${label}`}
                      disabled={globalBusy}
                      onClick={() => setDiscardTarget({ id: d.id, label })}
                    >
                      Discard
                    </button>
                  </div>
                </article>
              );
            })}
          </div>
        )}
      </section>

      {/* Commit Success Banner */}
      {commitSuccess && (
        <div className="alert alert-ok import-commit-banner" role="status">
          <span>
            {commitSuccess.replaced > 0 ? (
              <>
                Committed{' '}
                <strong>
                  {commitSuccess.expenses} new{' '}
                  {commitSuccess.expenses === 1 ? 'expense' : 'expenses'}
                </strong>
                ,{' '}
                <strong>
                  {commitSuccess.replaced}{' '}
                  {commitSuccess.replaced === 1 ? 'replacement' : 'replacements'}
                </strong>
                , and{' '}
                <strong>
                  {commitSuccess.refunds}{' '}
                  {commitSuccess.refunds === 1 ? 'linked refund' : 'linked refunds'}
                </strong>{' '}
                to {group.name}.
              </>
            ) : (
              <>
                Committed{' '}
                <strong>
                  {commitSuccess.expenses}{' '}
                  {commitSuccess.expenses === 1 ? 'expense' : 'expenses'}
                </strong>{' '}
                and{' '}
                <strong>
                  {commitSuccess.refunds}{' '}
                  {commitSuccess.refunds === 1 ? 'linked refund' : 'linked refunds'}
                </strong>{' '}
                to {group.name}.
              </>
            )}
            {commitSuccess.cleared ? ' Draft is now fully committed.' : ''}
          </span>
          <button
            type="button"
            className="btn btn-primary btn-sm"
            onClick={onViewLedger}
          >
            View Ledger
          </button>
        </div>
      )}

      {draftError && (
        <div className="alert alert-danger" role="alert">
          {draftError}
        </div>
      )}

      {/* Batch Draft Review Editor */}
      {activeDraft && draftStats && (
        <section
          className="card stack-md import-review-card"
          aria-labelledby={reviewHeadingId}
        >
          <div className="import-review-header">
            <div className="stack-sm" style={{ gap: '0.35rem', minInlineSize: 0 }}>
              <div className="card-title-row">
                <h2
                  id={reviewHeadingId}
                  ref={reviewHeadingRef}
                  tabIndex={-1}
                  className="import-heading"
                  style={{ margin: 0 }}
                >
                  {activeDraft.filename_hint || `${SOURCE_LABELS[activeDraft.source]} statement`}
                </h2>
                <span className="badge badge-accent">
                  {SOURCE_LABELS[activeDraft.source]}
                </span>
                <span className={parserModeBadgeClass(activeDraft.parser_mode)}>
                  {activeDraft.parser_mode}
                </span>
                <span className="badge">🔒 Private Draft</span>
              </div>
              <div className="flex-wrap tabular">
                <span className="badge">{draftStats.total} total</span>
                <span className="badge badge-accent">
                  {draftStats.selectedTotal} selected
                </span>
                {draftStats.duplicates > 0 && (
                  <span className="badge badge-warn">
                    {draftStats.duplicates}{' '}
                    {draftStats.duplicates === 1 ? 'duplicate' : 'duplicates'}
                  </span>
                )}
                {draftStats.refundsTotal > 0 && (
                  <span className="badge badge-ok">
                    {draftStats.refundsTotal}{' '}
                    {draftStats.refundsTotal === 1 ? 'refund' : 'refunds'}
                  </span>
                )}
                {draftStats.committed > 0 && (
                  <span className="badge badge-ok">
                    {draftStats.committed} committed
                  </span>
                )}
                {draftStats.dirtyCount > 0 && (
                  <span className="badge badge-warn">
                    {draftStats.dirtyCount} unsaved
                  </span>
                )}
              </div>
            </div>

            <div className="flex-wrap import-review-actions">
              <button
                type="button"
                className="btn btn-primary"
                disabled={globalBusy || draftStats.selectedTotal === 0}
                onClick={() => void handleCommitSelected()}
              >
                {commitSummaryLabel}
              </button>
              <button
                type="button"
                className="btn btn-danger btn-sm"
                disabled={globalBusy}
                onClick={() =>
                  setDiscardTarget({
                    id: activeDraft.id,
                    label:
                      activeDraft.filename_hint ||
                      `${SOURCE_LABELS[activeDraft.source]} statement`,
                  })
                }
              >
                Discard Draft
              </button>
            </div>
          </div>

          {activeDraft.warnings.length > 0 && (
            <div className="alert alert-warn stack-sm" role="status" style={{ gap: '0.25rem' }}>
              {activeDraft.warnings.map((w, i) => (
                <div key={`${i}-${w}`}>{w}</div>
              ))}
            </div>
          )}

          {activeDraft.rows.length === 0 ? (
            <div className="empty-cycle">
              All rows have been removed from this draft. You can discard the empty draft or upload another statement.
            </div>
          ) : (
            <div className="import-row-list">
              {activeDraft.rows.map((row) => {
                const isCommitted = Boolean(row.committed_at);
                const local = rowForms[row.id] ?? buildRowFormState(row, group.members);
                const dirty = isRowDirty(row, local, group.members);
                const isSaving = savingRowIds.has(row.id);
                const isDeleting = deletingRowIds.has(row.id);
                const isSaved = savedRowIds.has(row.id) && !dirty;
                const rowError = rowErrors[row.id];
                const isDup = !isCommitted && Boolean(row.duplicate_of_expense_id);
                const isReplace = !isCommitted && !local.isRefund && local.replaceExisting;
                const replaceTargetMissing =
                  isReplace && !row.replace_expense_description && Boolean(row.replace_expense_id);
                const isUnlinkedRefund =
                  !isCommitted &&
                  local.isRefund &&
                  !local.suggestedParentExpenseId.trim();
                const needsParentLink = isUnlinkedRefund && local.selected;
                const controlsDisabled =
                  isCommitted ||
                  isSaving ||
                  isDeleting ||
                  committing ||
                  discarding ||
                  discardingRow ||
                  uploading;
                const rowTitle =
                  formatExpenseTitle(local.payee, local.description) ||
                  formatExpenseTitle(row.payee, row.description);

                const rowIdPrefix = `import-row-${row.id}`;
                const checkId = `${rowIdPrefix}-selected`;
                const replaceCheckId = `${rowIdPrefix}-replace`;
                const descId = `${rowIdPrefix}-desc`;
                const dateId = `${rowIdPrefix}-date`;
                const amtId = `${rowIdPrefix}-amount`;
                const tagsId = `${rowIdPrefix}-tags`;
                const paidById = `${rowIdPrefix}-paid-by`;
                const splitModeId = `${rowIdPrefix}-split-mode`;
                const refundToggleId = `${rowIdPrefix}-is-refund`;
                const parentSelectId = `${rowIdPrefix}-parent`;

                const hasSuggestedOption =
                  Boolean(row.suggested_parent_expense_id) &&
                  !parentOptions.some((o) => o.id === row.suggested_parent_expense_id);

                return (
                  <article
                    key={row.id}
                    className={`import-row-card${isCommitted ? ' is-committed' : ''}${isDup ? ' is-duplicate' : ''}${needsParentLink ? ' is-warning' : ''}`}
                    data-row-id={row.id}
                  >
                    <div className="import-row-head">
                      <label htmlFor={checkId} className="import-row-select-label">
                        <input
                          id={checkId}
                          type="checkbox"
                          checked={isCommitted ? false : local.selected}
                          disabled={controlsDisabled}
                          onChange={(e) =>
                            void handleToggleRowSelected(row, e.target.checked)
                          }
                        />
                        <span className="import-row-title">{rowTitle}</span>
                      </label>

                      <div className="flex-wrap">
                        {isCommitted && (
                          <span className="badge badge-ok">Committed</span>
                        )}
                        {isDup && (
                          <span className="badge badge-warn">
                            Possible Duplicate
                          </span>
                        )}
                        {isReplace && (
                          <span className="badge badge-accent">Will replace</span>
                        )}
                        {(isCommitted ? row.is_refund : local.isRefund) && (
                          <span className="badge badge-accent">Refund</span>
                        )}
                        {dirty && (
                          <span className="badge badge-warn">Unsaved changes</span>
                        )}
                        {isSaved && (
                          <span className="badge badge-ok">Saved</span>
                        )}
                        <span className="import-row-amount mono tabular">
                          {(isCommitted ? row.is_refund : local.isRefund) ? '-' : ''}
                          {formatCents(
                            isCommitted
                              ? row.amount_cents
                              : parseDollarsToCents(local.amountDollars) ?? row.amount_cents,
                          )}
                        </span>
                      </div>
                    </div>

                    {(isDup || isReplace) && !local.isRefund && (
                      <div className="import-dup-note">
                        <div>
                          {replaceTargetMissing ? (
                            <>
                              <strong>Replacement target missing:</strong> The selected existing expense is no longer active. Uncheck <strong>Replace existing</strong> below before committing.
                            </>
                          ) : isReplace ? (
                            <>
                              <strong>Will replace:</strong> Updates existing expense{' '}
                              <strong>{row.replace_expense_description || row.duplicate_of_description || 'in this group'}</strong>{' '}
                              in place — preserving its ID, history, comments, reactions, existing metadata (merging or overwriting any added here), receipt photo, and linked refunds.
                            </>
                          ) : (
                            <>
                              <strong>{row.duplicate_reason_label || 'Possible duplicate'}:</strong>{' '}
                              Matches existing expense{' '}
                              <strong>{row.duplicate_of_description || 'in this group'}</strong>.
                              Unchecked by default — check the box above to import as a separate expense, or check <strong>Replace existing</strong> below to update it in place.
                            </>
                          )}
                        </div>
                        <div className="import-dup-actions">
                          <label htmlFor={replaceCheckId} className="import-replace-toggle">
                            <input
                              id={replaceCheckId}
                              type="checkbox"
                              checked={local.replaceExisting}
                              disabled={controlsDisabled}
                              onChange={(e) =>
                                void handleToggleRowReplace(row, e.target.checked)
                              }
                            />
                            <span>Replace existing</span>
                          </label>
                        </div>
                      </div>
                    )}

                    {needsParentLink ? (
                      <div className="import-dup-note">
                        <strong>Parent expense required:</strong> Link an existing expense below before committing this refund.
                      </div>
                    ) : isUnlinkedRefund ? (
                      <div className="import-info-note">
                        <strong>Unlinked refund:</strong> No matching parent expense found yet. Link an existing expense below before checking and committing this refund.
                      </div>
                    ) : null}

                    {rowError && (
                      <div className="alert alert-danger" role="alert">
                        {rowError}
                      </div>
                    )}

                    {isCommitted ? (
                      <div className="card-meta tabular">
                        {formatDateWithYear(row.row_date)} ·{' '}
                        {row.is_refund
                          ? `Linked refund${row.suggested_parent_description ? ` on ${row.suggested_parent_description}` : ''}`
                          : `Imported expense · ${row.category || 'Other'}${row.tags.length > 0 ? ` · ${row.tags.map((t) => `#${t}`).join(' ')}` : ''}${Object.keys(row.metadata).length > 0 ? ` · ${formatMetadataCountLabel(Object.keys(row.metadata).length)}` : ''}`}
                      </div>
                    ) : (
                      <>
                        <div className="import-row-grid">
                          <div className="field import-field-payee">
                            <label htmlFor={`${descId}-payee`}>Payee</label>
                            <input
                              id={`${descId}-payee`}
                              type="text"
                              className="input input-compact"
                              maxLength={120}
                              placeholder="Optional"
                              disabled={controlsDisabled}
                              value={local.payee}
                              onChange={(e) =>
                                updateRowField(row.id, (prev) => ({
                                  ...prev,
                                  payee: e.target.value,
                                }))
                              }
                            />
                          </div>

                          <div className="field import-field-desc">
                            <label htmlFor={descId}>Description</label>
                            <input
                              id={descId}
                              type="text"
                              className="input input-compact"
                              maxLength={200}
                              placeholder="Optional"
                              disabled={controlsDisabled}
                              value={local.description}
                              onChange={(e) =>
                                updateRowField(row.id, (prev) => ({
                                  ...prev,
                                  description: e.target.value,
                                }))
                              }
                            />
                          </div>

                          <div className="field">
                            <label htmlFor={dateId}>Date</label>
                            <input
                              id={dateId}
                              type="date"
                              className="input input-compact mono"
                              disabled={controlsDisabled}
                              value={local.rowDate}
                              onChange={(e) =>
                                updateRowField(row.id, (prev) => ({
                                  ...prev,
                                  rowDate: e.target.value,
                                }))
                              }
                            />
                          </div>

                          <div className="field">
                            <label htmlFor={amtId}>Amount ($)</label>
                            <input
                              id={amtId}
                              type="number"
                              inputMode="decimal"
                              step="0.01"
                              min="0.01"
                              className="input input-compact mono tabular"
                              disabled={controlsDisabled}
                              value={local.amountDollars}
                              onChange={(e) =>
                                updateRowField(row.id, (prev) => ({
                                  ...prev,
                                  amountDollars: e.target.value,
                                }))
                              }
                            />
                          </div>

                          <div className="field">
                            <label htmlFor={`import-row-cat-${row.id}`}>Category</label>
                            <select
                              id={`import-row-cat-${row.id}`}
                              className="input input-compact"
                              disabled={controlsDisabled || local.isRefund}
                              value={local.category}
                              onChange={(e) =>
                                updateRowField(row.id, (prev) => ({
                                  ...prev,
                                  category: e.target.value,
                                }))
                              }
                            >
                              {row.category &&
                                !group.categories.some(
                                  (c) => c.toLowerCase() === row.category.toLowerCase(),
                                ) && (
                                  <option value={row.category}>
                                    {row.category} (archived)
                                  </option>
                                )}
                              {group.categories.map((cat) => (
                                <option key={cat} value={cat}>
                                  {cat}
                                </option>
                              ))}
                            </select>
                          </div>

                          <div className="field import-field-tags">
                            <TagsAutocompleteInput
                              id={tagsId}
                              label="Tags"
                              compact
                              showSuggestionsOnlyWhenFocused
                              placeholder="groceries, dining"
                              availableTags={suggestedTags}
                              disabled={controlsDisabled}
                              value={local.tagsText}
                              onChange={(next) =>
                                updateRowField(row.id, (prev) => ({
                                  ...prev,
                                  tagsText: next,
                                }))
                              }
                            />
                          </div>

                          <div className="field">
                            <label htmlFor={paidById}>Paid by</label>
                            <select
                              id={paidById}
                              className="input input-compact"
                              disabled={controlsDisabled}
                              value={local.paidByUserId}
                              onChange={(e) =>
                                updateRowField(row.id, (prev) => ({
                                  ...prev,
                                  paidByUserId: e.target.value,
                                }))
                              }
                            >
                              {group.members.map((m) => (
                                <option key={m.id} value={m.id}>
                                  {m.name}
                                  {m.id === currentUserId ? ' (You)' : ''}
                                </option>
                              ))}
                            </select>
                          </div>

                          <div className="field">
                            <label htmlFor={splitModeId}>Split mode</label>
                            <select
                              id={splitModeId}
                              className="input input-compact"
                              disabled={controlsDisabled || local.isRefund}
                              value={local.isRefund ? 'default' : local.splitMode}
                              onChange={(e) =>
                                updateRowField(row.id, (prev) => ({
                                  ...prev,
                                  splitMode: e.target.value as ImportRowSplitMode,
                                }))
                              }
                            >
                              {(['default', 'equal', 'exact', 'percent', 'shares'] as ImportRowSplitMode[]).map(
                                (mode) => (
                                  <option key={mode} value={mode}>
                                    {SPLIT_MODE_LABELS[mode]}
                                  </option>
                                ),
                              )}
                            </select>
                          </div>
                        </div>

                        {!local.isRefund &&
                          renderSplitControls(row, local, controlsDisabled)}

                        {!local.isRefund && (
                          <div className="import-metadata-wrap">
                            <MetadataPairsEditor
                              idPrefix={`${rowIdPrefix}-meta`}
                              pairs={local.metadataPairs}
                              existingKeys={suggestedMetadataKeys}
                              disabled={controlsDisabled}
                              onChange={(next) =>
                                updateRowField(row.id, (prev) => ({
                                  ...prev,
                                  metadataPairs: next,
                                }))
                              }
                            />
                          </div>
                        )}

                        <div className="import-refund-row">
                          <label htmlFor={refundToggleId} className="checkbox-pill">
                            <input
                              id={refundToggleId}
                              type="checkbox"
                              disabled={controlsDisabled}
                              checked={local.isRefund}
                              onChange={(e) => {
                                const checked = e.target.checked;
                                updateRowField(row.id, (prev) => ({
                                  ...prev,
                                  isRefund: checked,
                                  replaceExisting: checked ? false : prev.replaceExisting,
                                  replaceExpenseId: checked ? '' : prev.replaceExpenseId,
                                  suggestedParentExpenseId: checked
                                    ? prev.suggestedParentExpenseId
                                    : '',
                                }));
                              }}
                            />
                            <span>Refund</span>
                          </label>

                          {local.isRefund && (
                            <div className="field import-parent-field">
                              <label htmlFor={parentSelectId}>
                                Link Parent Expense
                              </label>
                              <select
                                id={parentSelectId}
                                className="input input-compact"
                                disabled={controlsDisabled}
                                value={local.suggestedParentExpenseId}
                                onChange={(e) =>
                                  updateRowField(row.id, (prev) => ({
                                    ...prev,
                                    suggestedParentExpenseId: e.target.value,
                                  }))
                                }
                              >
                                <option value="">— Select parent expense —</option>
                                {hasSuggestedOption && (
                                  <option value={row.suggested_parent_expense_id}>
                                    {row.suggested_parent_description ||
                                      row.suggested_parent_expense_id}
                                  </option>
                                )}
                                {parentOptions.map((opt) => (
                                  <option key={opt.id} value={opt.id}>
                                    {opt.description} ({formatCents(opt.amountCents)} ·{' '}
                                    {formatShortDate(opt.expenseDate)}
                                    {opt.settled ? ' · settled' : ''})
                                  </option>
                                ))}
                              </select>
                              {parentOptionsError && (
                                <span className="hint">
                                  Could not load full group expense list. You can still use the suggested parent or reload the draft.
                                </span>
                              )}
                            </div>
                          )}
                        </div>

                        <div className="import-row-footer">
                          <span className="hint tabular">
                            {!dirty && (row.tags.length > 0 || Object.keys(row.metadata).length > 0)
                              ? [
                                  row.tags.length > 0
                                    ? `Tags: ${row.tags.map((t) => `#${t}`).join(' ')}`
                                    : '',
                                  Object.keys(row.metadata).length > 0
                                    ? formatMetadataCountLabel(Object.keys(row.metadata).length)
                                    : '',
                                ]
                                  .filter(Boolean)
                                  .join(' · ')
                              : 'Save row edits or commit directly to keep changes'}
                          </span>
                          <div className="flex-wrap">
                            <button
                              type="button"
                              className="btn btn-primary btn-sm"
                              aria-label={`Save Row ${rowTitle}`}
                              disabled={!dirty || controlsDisabled}
                              onClick={() => void handleSaveRow(row)}
                            >
                              {isSaving ? 'Saving…' : 'Save Row'}
                            </button>
                            <button
                              type="button"
                              className="btn btn-danger btn-sm"
                              aria-label={`Discard Row ${rowTitle}`}
                              disabled={controlsDisabled}
                              onClick={() =>
                                setDiscardRowTarget({
                                  draftId: activeDraft.id,
                                  rowId: row.id,
                                  label: rowTitle,
                                })
                              }
                            >
                              {isDeleting ? 'Removing…' : 'Discard Row'}
                            </button>
                          </div>
                        </div>
                      </>
                    )}
                  </article>
                );
              })}
            </div>
          )}
        </section>
      )}

      {/* Discard Draft Confirmation Modal (Cancel focused by default; locked while deleting) */}
      <ModalDialog
        open={discardTarget !== null}
        dirty={discarding}
        onCloseRequest={() => {
          // Intentionally ignore Esc / backdrop / Close while DELETE is in flight.
        }}
        onClose={() => {
          if (!discarding) {
            setDiscardTarget(null);
          }
        }}
        title="Discard private import draft?"
        subtitle={discardTarget?.label}
      >
        {discardTarget && (
          <div className="form-stack">
            <p style={{ margin: 0, fontSize: '0.9rem' }}>
              This permanently removes the private draft{' '}
              <strong>{discardTarget.label}</strong> and all uncommitted candidate
              rows. Expenses already committed to your ledger will not be affected.
            </p>
            <div className="form-actions">
              <button
                type="button"
                className="btn"
                data-initial-focus="true"
                disabled={discarding}
                onClick={() => setDiscardTarget(null)}
              >
                Cancel
              </button>
              <button
                type="button"
                className="btn btn-danger"
                disabled={discarding}
                onClick={() => void handleConfirmDiscardDraft()}
              >
                {discarding ? 'Discarding…' : 'Discard Draft'}
              </button>
            </div>
          </div>
        )}
      </ModalDialog>

      {/* Discard Row Confirmation Modal (Cancel focused by default; locked while deleting) */}
      <ModalDialog
        open={discardRowTarget !== null}
        dirty={discardingRow}
        onCloseRequest={() => {
          // Intentionally ignore Esc / backdrop / Close while DELETE is in flight.
        }}
        onClose={() => {
          if (!discardingRow) {
            setDiscardRowTarget(null);
          }
        }}
        title="Discard candidate row?"
        subtitle={discardRowTarget?.label}
      >
        {discardRowTarget && (
          <div className="form-stack">
            <p style={{ margin: 0, fontSize: '0.9rem' }}>
              Remove <strong>{discardRowTarget.label}</strong> from this private
              import draft? You can re-upload the statement later if needed.
            </p>
            <div className="form-actions">
              <button
                type="button"
                className="btn"
                data-initial-focus="true"
                disabled={discardingRow}
                onClick={() => setDiscardRowTarget(null)}
              >
                Cancel
              </button>
              <button
                type="button"
                className="btn btn-danger"
                disabled={discardingRow}
                onClick={() => void handleConfirmDiscardRow()}
              >
                {discardingRow ? 'Removing…' : 'Discard Row'}
              </button>
            </div>
          </div>
        )}
      </ModalDialog>

      {/* Commit Confirmation Modal (shown when one or more rows replace existing expenses) */}
      <ModalDialog
        open={confirmCommitOpen}
        dirty={committing}
        onCloseRequest={() => {
          // Ignore Esc / backdrop / Close while commit transaction is in flight.
        }}
        onClose={() => {
          if (!committing) {
            setConfirmCommitOpen(false);
          }
        }}
        title="Confirm import & replacements"
        subtitle={
          draftStats
            ? `${draftStats.selectedExpenses} new ${draftStats.selectedExpenses === 1 ? 'expense' : 'expenses'}, ${draftStats.selectedReplacements} ${draftStats.selectedReplacements === 1 ? 'replacement' : 'replacements'}, ${draftStats.selectedRefunds} ${draftStats.selectedRefunds === 1 ? 'refund' : 'refunds'}`
            : undefined
        }
      >
        {draftStats && (
          <div className="form-stack">
            <p style={{ margin: 0, fontSize: '0.9rem' }}>
              Committing will apply{' '}
              <strong>
                {draftStats.selectedExpenses} new{' '}
                {draftStats.selectedExpenses === 1 ? 'expense' : 'expenses'}
              </strong>
              ,{' '}
              <strong>
                {draftStats.selectedReplacements}{' '}
                {draftStats.selectedReplacements === 1 ? 'replacement' : 'replacements'}
              </strong>
              , and{' '}
              <strong>
                {draftStats.selectedRefunds}{' '}
                {draftStats.selectedRefunds === 1 ? 'refund' : 'refunds'}
              </strong>{' '}
              to <strong>{group.name}</strong>.
            </p>
            {draftStats.replacementTargets.length > 0 && (
              <div className="import-info-note">
                <strong>In-place replacements</strong> (preserves ID, history, comments, reactions, existing metadata — merging or overwriting any added here — receipt photo, and linked refunds):
                <ul style={{ margin: '0.35rem 0 0', paddingLeft: '1.15rem' }}>
                  {draftStats.replacementTargets.map((t, idx) => (
                    <li key={`${idx}-${t.targetTitle}`}>
                      <strong>{t.rowTitle}</strong> → updates <strong>{t.targetTitle}</strong>
                    </li>
                  ))}
                </ul>
              </div>
            )}
            <div className="form-actions">
              <button
                type="button"
                className="btn"
                data-initial-focus="true"
                disabled={committing}
                onClick={() => setConfirmCommitOpen(false)}
              >
                Cancel
              </button>
              <button
                type="button"
                className="btn btn-primary"
                disabled={committing}
                onClick={() => void handleCommitSelected(true)}
              >
                {committing ? 'Committing…' : 'Confirm Commit'}
              </button>
            </div>
          </div>
        )}
      </ModalDialog>
    </div>
  );
}
