import { useEffect, useRef, useState, type DragEvent, type FormEvent } from 'react';
import {
  api,
  type DuplicateMatchDTO,
  type GroupDetailDTO,
  type GroupSummaryDTO,
  type ReceiptConfigDTO,
  type ScanReceiptResponse,
} from '../../api/client';
import { todayPlainDate } from '../../lib/dates';
import {
  currencyExponent,
  currencyInputMode,
  currencyInputPlaceholder,
  currencySymbol,
  minorToInputValue,
  normalizeCurrency,
  parseDecimalToMinor,
  parseSignedDecimalToMinor,
} from '../../lib/money';
import { useDuplicateCheck } from '../expenses/DuplicateWarningBanner';
import type { MetadataPairRow } from '../expenses/MetadataPairsEditor';
import type { SplitDraftState } from '../expenses/SplitEditor';
import {
  confirmReplaceExpense,
  requestReplaceExpense,
  saveScannedExpense,
  type ReceiptSubmitContext,
} from './receiptSubmitActions';
import {
  buildDraftFromScan,
  buildGroupDefaultSplitDraft,
  computeReceiptValidation,
  extractScanWarnings,
  isPdfFile,
  MAX_RECEIPT_FILES,
  resolveScanAttachments,
  serializeReceiptForm,
  type DraftReceiptItem,
  type ReplaceState,
} from './scanReceiptHelpers';

export interface UseScanReceiptFlowParams {
  group: GroupDetailDTO;
  groupSwitching: boolean;
  groups?: GroupSummaryDTO[];
  onSelectGroup?: (groupId: string) => void;
  currentUserId: string;
  initialFiles?: File[];
  onDiscardPromptChange: (prompt: string) => void;
  onDiscard: () => void;
  onDirtyChange: (dirty: boolean) => void;
  onSavingChange: (saving: boolean) => void;
  onCreated: (opts?: { keepOpen?: boolean }) => void;
}

export function useScanReceiptFlow({
  group,
  groupSwitching,
  groups,
  onSelectGroup,
  currentUserId,
  initialFiles,
  onDiscardPromptChange,
  onDiscard,
  onDirtyChange,
  onSavingChange,
  onCreated,
}: UseScanReceiptFlowParams) {
  const memberIds = group.members.map((m) => m.id);
  const groupCurrency = normalizeCurrency(group.currency);
  const curSym = currencySymbol(groupCurrency);
  const curStep = currencyExponent(groupCurrency) === 0 ? '1' : '0.01';
  const curInputMode = currencyInputMode(groupCurrency);
  const curPlaceholder = currencyInputPlaceholder(groupCurrency);
  const curZeroInput = minorToInputValue(0, groupCurrency);

  const [receiptConfig, setReceiptConfig] = useState<ReceiptConfigDTO | null>(null);
  const [receiptConfigStatus, setReceiptConfigStatus] = useState<'loading' | 'ready' | 'error'>('loading');

  const [stagedFiles, setStagedFiles] = useState<File[]>([]);
  const [multiMode, setMultiMode] = useState<'multipage' | 'queue'>('multipage');
  const [queueFiles, setQueueFiles] = useState<File[]>([]);
  const [queueIndex, setQueueIndex] = useState(0);
  const [activePageIdx, setActivePageIdx] = useState(0);
  const [failedPages, setFailedPages] = useState<Record<string, boolean>>({});
  const initShareDoneRef = useRef(false);
  const showGroupPicker = Boolean(
    groups &&
      groups.length > 1 &&
      onSelectGroup &&
      initialFiles &&
      initialFiles.length > 0,
  );

  const [scanning, setScanning] = useState(false);
  const [scanError, setScanError] = useState('');
  const [isDragOver, setIsDragOver] = useState(false);
  const [scan, setScan] = useState<ScanReceiptResponse | null>(null);

  const [payee, setPayee] = useState('');
  const [description, setDescription] = useState('');
  const [expenseDate, setExpenseDate] = useState(() => todayPlainDate());
  const [amountDollars, setAmountDollars] = useState('');
  const [icon, setIcon] = useState('');
  const [category, setCategory] = useState('');
  const [tagsText, setTagsText] = useState('');
  const [metadataPairs, setMetadataPairs] = useState<MetadataPairRow[]>([]);
  const [autoSwitchNote, setAutoSwitchNote] = useState('');
  const [paidBy, setPaidBy] = useState(currentUserId);
  const [splitDraft, setSplitDraft] = useState<SplitDraftState>(() =>
    buildGroupDefaultSplitDraft(group),
  );
  const [taxDollars, setTaxDollars] = useState(curZeroInput);
  const [tipDollars, setTipDollars] = useState(curZeroInput);
  const [items, setItems] = useState<DraftReceiptItem[]>([]);

  const [saving, setSaving] = useState(false);
  const [submitError, setSubmitError] = useState('');
  const [replacingId, setReplacingId] = useState<string | null>(null);
  const [replaceReceiptPhoto, setReplaceReceiptPhoto] = useState(false);
  const [replaceState, setReplaceState] = useState<ReplaceState | null>(null);

  const activeGroupIdRef = useRef(group.id);
  activeGroupIdRef.current = group.id;
  const switchSeqRef = useRef(0);
  const scanAbortRef = useRef<AbortController | null>(null);
  const replaceAbortRef = useRef<AbortController | null>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const payeeInputRef = useRef<HTMLInputElement>(null);
  const scanningRef = useRef(false);
  const savingRef = useRef(false);
  const replacingRef = useRef(false);
  const nextItemKeyRef = useRef(1);
  const lastFocusedScanIdRef = useRef<string | null>(null);

  const makeItemKey = () => {
    const seq = nextItemKeyRef.current;
    nextItemKeyRef.current += 1;
    return `rcpt-item-${seq}`;
  };

  useEffect(() => {
    const controller = new AbortController();
    setReceiptConfigStatus('loading');
    api
      .getReceiptConfig(controller.signal)
      .then((cfg) => {
        if (!controller.signal.aborted) {
          setReceiptConfig(cfg);
          setReceiptConfigStatus('ready');
        }
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setReceiptConfig(null);
          setReceiptConfigStatus('error');
        }
      });
    return () => {
      controller.abort();
    };
  }, []);

  useEffect(() => {
    return () => {
      switchSeqRef.current += 1;
      scanAbortRef.current?.abort();
      replaceAbortRef.current?.abort();
      replaceAbortRef.current = null;
    };
  }, []);

  const [initialFormSnapshot] = useState(() =>
    serializeReceiptForm({
      payee,
      description,
      expenseDate,
      amountDollars,
      icon,
      category,
      tagsText,
      metadataPairs,
      paidBy,
      splitDraft,
      taxDollars,
      tipDollars,
      items,
    }),
  );

  const hasManualEdits =
    serializeReceiptForm({
      payee,
      description,
      expenseDate,
      amountDollars,
      icon,
      category,
      tagsText,
      metadataPairs,
      paidBy,
      splitDraft,
      taxDollars,
      tipDollars,
      items,
    }) !== initialFormSnapshot;

  useEffect(() => {
    onDirtyChange(
      scanning ||
        scan !== null ||
        stagedFiles.length > 0 ||
        queueFiles.length > 0 ||
        hasManualEdits,
    );
  }, [
    scanning,
    scan,
    stagedFiles.length,
    queueFiles.length,
    hasManualEdits,
    onDirtyChange,
  ]);

  useEffect(() => {
    onSavingChange(saving);
  }, [saving, onSavingChange]);

  // Move focus to Payee input once a new scan replaces the upload dropzone.
  useEffect(() => {
    if (scan && lastFocusedScanIdRef.current !== scan.attachment_id) {
      lastFocusedScanIdRef.current = scan.attachment_id;
      const frame = window.requestAnimationFrame(() => {
        payeeInputRef.current?.focus();
      });
      return () => window.cancelAnimationFrame(frame);
    }
  }, [scan]);

  const populateFromScan = (res: ScanReceiptResponse) => {
    setScan(res);
    setActivePageIdx(0);
    setFailedPages({});
    setMetadataPairs([]);
    setAutoSwitchNote('');
    setPaidBy(currentUserId);
    // Always default to the group's default split mode while keeping extracted line items stored.
    setSplitDraft(buildGroupDefaultSplitDraft(group));
    setSubmitError('');

    const draft = buildDraftFromScan(
      res,
      group,
      memberIds,
      groupCurrency,
      curZeroInput,
      makeItemKey,
    );
    setPayee(draft.payee);
    setDescription(draft.description);
    setExpenseDate(draft.expenseDate);
    setAmountDollars(draft.amountDollars);
    setIcon(draft.icon);
    setCategory(draft.category);
    setTagsText(draft.tagsText);
    setTaxDollars(draft.taxDollars);
    setTipDollars(draft.tipDollars);
    setItems(draft.items);
  };

  const scanFiles = async (files: File[]) => {
    if (files.length === 0 || scanningRef.current || savingRef.current || groupSwitching) {
      return;
    }
    const targetGroupId = group.id;
    const seq = ++switchSeqRef.current;
    scanAbortRef.current?.abort();
    const controller = new AbortController();
    scanAbortRef.current = controller;

    scanningRef.current = true;
    setScanning(true);
    setScanError('');
    setSubmitError('');
    try {
      const res = await api.scanReceipt(targetGroupId, files, {
        signal: controller.signal,
      });
      if (
        controller.signal.aborted ||
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq
      ) {
        return;
      }
      populateFromScan(res);
    } catch (err) {
      if (
        controller.signal.aborted ||
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq
      ) {
        return;
      }
      setScanError(
        err instanceof Error ? err.message : 'Failed to upload receipt file.',
      );
    } finally {
      if (
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq
      ) {
        scanningRef.current = false;
        setScanning(false);
        if (fileInputRef.current) {
          fileInputRef.current.value = '';
        }
      }
    }
  };

  useEffect(() => {
    if (initShareDoneRef.current) {
      return;
    }
    const hasLocal = initialFiles && initialFiles.length > 0;
    if (!hasLocal) {
      return;
    }
    initShareDoneRef.current = true;
    const needsGroupChoice = Boolean(groups && groups.length > 1 && onSelectGroup);
    if (initialFiles.length === 1 && !needsGroupChoice) {
      void scanFiles(initialFiles);
    } else {
      setStagedFiles(initialFiles);
      setMultiMode(initialFiles.every(isPdfFile) ? 'queue' : 'multipage');
    }
    // Intentionally run once on mount of a share session.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const handleFilesSelected = (fileList: FileList | File[] | null | undefined) => {
    if (!fileList || scanningRef.current || savingRef.current) {
      return;
    }
    const arr = Array.from(fileList);
    if (arr.length === 0) {
      return;
    }
    if (arr.length > MAX_RECEIPT_FILES) {
      setScanError(`Please choose at most ${MAX_RECEIPT_FILES} files at a time.`);
      if (fileInputRef.current) {
        fileInputRef.current.value = '';
      }
      return;
    }
    if (arr.length === 1 || scan !== null) {
      setStagedFiles([]);
      void scanFiles(arr);
      return;
    }
    setScanError('');
    setStagedFiles(arr);
    setMultiMode(arr.every(isPdfFile) ? 'queue' : 'multipage');
    if (fileInputRef.current) {
      fileInputRef.current.value = '';
    }
  };

  const handleStartStaged = () => {
    if (scanningRef.current || savingRef.current || groupSwitching) {
      return;
    }
    if (stagedFiles.length === 0) {
      return;
    }
    if (multiMode === 'multipage' || stagedFiles.length === 1) {
      const toScan = stagedFiles.slice();
      setStagedFiles([]);
      setQueueFiles([]);
      setQueueIndex(0);
      void scanFiles(toScan);
      return;
    }
    const q = stagedFiles.slice();
    setStagedFiles([]);
    setQueueFiles(q);
    setQueueIndex(0);
    void scanFiles([q[0]]);
  };

  const totalQueueLen = queueFiles.length;
  const isQueueActive = totalQueueLen > 1;
  const remainingQueued = isQueueActive ? totalQueueLen - queueIndex : 0;
  const discardPrompt =
    remainingQueued > 1
      ? `Discard this receipt and ${remainingQueued - 1} remaining queued receipt${remainingQueued - 1 === 1 ? '' : 's'}?`
      : !scan && stagedFiles.length > 0
        ? 'Discard the selected receipt files?'
        : 'Discard this scanned receipt and your item assignments?';

  useEffect(() => {
    onDiscardPromptChange(discardPrompt);
  }, [discardPrompt, onDiscardPromptChange]);
  const currentQueueName = queueFiles[queueIndex]?.name ?? '';

  const advanceQueue = (action: 'saved' | 'skipped') => {
    replaceAbortRef.current?.abort();
    replaceAbortRef.current = null;
    replacingRef.current = false;
    setReplacingId(null);

    const hasMore = totalQueueLen > 1 && queueIndex + 1 < totalQueueLen;
    if (!hasMore) {
      setQueueFiles([]);
      setQueueIndex(0);
      onDirtyChange(false);
      onSavingChange(false);
      if (action === 'saved') {
        onCreated();
      } else {
        onDiscard();
      }
      return;
    }
    if (action === 'saved') {
      onCreated({ keepOpen: true });
    }
    const nextIdx = queueIndex + 1;
    setQueueIndex(nextIdx);
    setScan(null);
    setReplaceState(null);
    setActivePageIdx(0);
    setFailedPages({});
    setMetadataPairs([]);
    setAutoSwitchNote('');
    setScanError('');
    setSubmitError('');
    void scanFiles([queueFiles[nextIdx]]);
  };

  const handleDragOver = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    if (scanningRef.current || savingRef.current) {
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
    if (scanningRef.current || savingRef.current) {
      return;
    }
    handleFilesSelected(e.dataTransfer.files);
  };

  const handleSplitDraftChange = (next: SplitDraftState) => {
    if (next.mode === 'itemized' && splitDraft.mode !== 'itemized' && items.length === 0) {
      setItems([
        {
          key: makeItemKey(),
          name: '',
          dollars: '',
          quantity: '1',
          assignedUserIds: memberIds.slice(),
          category: '',
        },
      ]);
    }
    if (next.mode !== 'itemized' && splitDraft.mode === 'itemized' && !amountDollars.trim()) {
      const subtotal = items.reduce((sum, row) => {
        const c =
          row.allocationMode === 'proportional'
            ? parseSignedDecimalToMinor(row.dollars, groupCurrency)
            : parseDecimalToMinor(row.dollars, groupCurrency);
        return sum + (c ?? 0);
      }, 0);
      const t1 = parseDecimalToMinor(taxDollars.trim() || '0', groupCurrency) ?? 0;
      const t2 = parseDecimalToMinor(tipDollars.trim() || '0', groupCurrency) ?? 0;
      if (subtotal + t1 + t2 > 0) {
        setAmountDollars(minorToInputValue(subtotal + t1 + t2, groupCurrency));
      }
    }
    setSplitDraft(next);
    setSubmitError('');
  };

  const toggleMember = (key: string, userId: string) => {
    setItems((prev) =>
      prev.map((row) => {
        if (row.key !== key) {
          return row;
        }
        const exists = row.assignedUserIds.includes(userId);
        const nextIds = exists
          ? row.assignedUserIds.filter((id) => id !== userId)
          : [...row.assignedUserIds, userId];
        return { ...row, assignedUserIds: nextIds };
      }),
    );
  };

  const toggleSharedAll = (key: string) => {
    setItems((prev) =>
      prev.map((row) => {
        if (row.key !== key) {
          return row;
        }
        const allSelected = memberIds.every((id) => row.assignedUserIds.includes(id));
        return {
          ...row,
          assignedUserIds: allSelected
            ? [currentUserId].filter((id) => memberIds.includes(id))
            : memberIds.slice(),
        };
      }),
    );
  };

  const addBlankItem = () => {
    setItems((prev) => [
      ...prev,
      {
        key: makeItemKey(),
        name: '',
        dollars: '',
        quantity: '1',
        assignedUserIds: memberIds.slice(),
        category: '',
        allocationMode: 'assigned',
      },
    ]);
  };

  const addBlankProportionalItem = () => {
    setItems((prev) => [
      ...prev,
      {
        key: makeItemKey(),
        name: '',
        dollars: '',
        quantity: '1',
        assignedUserIds: [],
        category: '',
        allocationMode: 'proportional',
      },
    ]);
  };

  const validation = computeReceiptValidation({
    scan,
    splitDraft,
    group,
    memberIds,
    groupCurrency,
    paidBy,
    items,
    taxDollars,
    tipDollars,
    amountDollars,
  });

  const warnings = extractScanWarnings(scan);
  const scanAttachments = resolveScanAttachments(scan);
  const clampedPageIdx = Math.min(activePageIdx, Math.max(0, scanAttachments.length - 1));
  const activeAtt = scanAttachments[clampedPageIdx] ?? null;

  const dupCheck = useDuplicateCheck({
    groupId: group.id,
    payee,
    description,
    expenseDate,
    amountMinor: validation.effectiveTotalMinor,
    enabled: scan !== null && !validation.validationError,
  });

  const submitCtx: ReceiptSubmitContext = {
    scan,
    group,
    groupSwitching,
    payee,
    description,
    expenseDate,
    icon,
    category,
    tagsText,
    metadataPairs,
    paidBy,
    splitDraft,
    scanAttachments,
    validation,
    isQueueActive,
    replacingId,
    replaceReceiptPhoto,
    replaceState,
    activeGroupIdRef,
    switchSeqRef,
    replaceAbortRef,
    payeeInputRef,
    scanningRef,
    savingRef,
    replacingRef,
    confirmDuplicatesBeforeSubmit: dupCheck.confirmBeforeSubmit,
    setSaving,
    setSubmitError,
    setReplacingId,
    setReplaceReceiptPhoto,
    setReplaceState,
    advanceQueue,
    onDirtyChange,
    onSavingChange,
    onCreated,
  };

  const handleSave = (e: FormEvent) => {
    e.preventDefault();
    void saveScannedExpense(submitCtx);
  };

  const handleRequestReplace = (match: DuplicateMatchDTO) => {
    void requestReplaceExpense(submitCtx, match);
  };

  const handleConfirmReplace = () => {
    void confirmReplaceExpense(submitCtx);
  };

  const handleBackFromReplace = () => {
    switchSeqRef.current += 1;
    replaceAbortRef.current?.abort();
    replaceAbortRef.current = null;
    replacingRef.current = false;
    setReplacingId(null);
    setReplaceState(null);
    setReplaceReceiptPhoto(false);
  };

  const showMockHint =
    receiptConfigStatus === 'ready' && receiptConfig !== null && !receiptConfig.gemini_configured;

  return {
    memberIds,
    groupCurrency,
    curSym,
    curStep,
    curInputMode,
    curPlaceholder,
    stagedFiles,
    setStagedFiles,
    multiMode,
    setMultiMode,
    queueFiles,
    queueIndex,
    totalQueueLen,
    isQueueActive,
    currentQueueName,
    activePageIdx,
    setActivePageIdx,
    clampedPageIdx,
    failedPages,
    setFailedPages,
    showGroupPicker,
    scanning,
    scanError,
    setScanError,
    isDragOver,
    scan,
    payee,
    setPayee,
    description,
    setDescription,
    expenseDate,
    setExpenseDate,
    amountDollars,
    setAmountDollars,
    category,
    setCategory,
    tagsText,
    setTagsText,
    metadataPairs,
    setMetadataPairs,
    autoSwitchNote,
    setAutoSwitchNote,
    paidBy,
    setPaidBy,
    splitDraft,
    taxDollars,
    setTaxDollars,
    tipDollars,
    setTipDollars,
    items,
    setItems,
    saving,
    submitError,
    replacingId,
    replaceReceiptPhoto,
    setReplaceReceiptPhoto,
    replaceState,
    fileInputRef,
    payeeInputRef,
    scanFiles,
    handleFilesSelected,
    handleStartStaged,
    advanceQueue,
    handleDragOver,
    handleDragLeave,
    handleDrop,
    handleSplitDraftChange,
    toggleMember,
    toggleSharedAll,
    addBlankItem,
    addBlankProportionalItem,
    validation,
    warnings,
    scanAttachments,
    activeAtt,
    dupCheck,
    handleSave,
    handleRequestReplace,
    handleConfirmReplace,
    handleBackFromReplace,
    showMockHint,
  };
}
