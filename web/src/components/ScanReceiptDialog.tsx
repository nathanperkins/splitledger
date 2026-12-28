import { useEffect, useId, useRef, useState, type DragEvent, type FormEvent } from 'react';
import {
  api,
  type DuplicateMatchDTO,
  type EditPreviewResponse,
  type ExpenseDetailDTO,
  type ExpenseEditFields,
  type GroupDetailDTO,
  type GroupSummaryDTO,
  type ReceiptAttachmentDTO,
  type ReceiptConfigDTO,
  type ScanReceiptResponse,
  type StagedReceiptIntakeDTO,
  type StagedReceiptIntakeFileDTO,
} from '../api/client';
import {
  computeDraftCategoryBreakdown,
  resolveCategoryIcon,
} from '../lib/categories';
import { todayPlainDate } from '../lib/dates';
import { formatExpenseTitle } from '../lib/expenseLabel';
import {
  currencyExponent,
  currencyInputMode,
  currencyInputPlaceholder,
  currencySymbol,
  minorToInputValue,
  computeItemizedAllocationBigInt,
  formatMinor,
  normalizeCurrency,
  parseDecimalToMinor,
  parseSignedDecimalToMinor,
  receiptPreviewUrl,
} from '../lib/money';
import {
  applyAttachOnlyPatchGuard,
  buildReceiptSplitPayload,
  validateNonItemizedReceiptTotal,
  type ParsedReceiptItem,
} from '../lib/receiptSplit';
import {
  DuplicateWarningBanner,
  ReplaceExpenseConfirmPanel,
  useDuplicateCheck,
  type ReplacePreviewValues,
} from './DuplicateWarningBanner';
import {
  compileMetadataDraft,
  MetadataPairsEditor,
  serializeMetadataPairs,
  type MetadataPairRow,
} from './MetadataPairsEditor';
import { ModalDialog } from './ModalDialog';
import {
  applyItemAmountInputChange,
  compileSplitDraft,
  createInitialSplitDraft,
  serializeSplitDraft,
  SplitEditor,
  type SplitDraftState,
  type SplitMode,
} from './SplitEditor';
import { parseTagsText, TagsAutocompleteInput } from './TagsAutocompleteInput';

interface ScanReceiptDialogProps {
  open: boolean;
  onClose: () => void;
  group: GroupDetailDTO;
  selectedGroupId?: string;
  groupSwitching?: boolean;
  groups?: GroupSummaryDTO[];
  onSelectGroup?: (groupId: string) => void;
  currentUserId: string;
  suggestedTags?: string[];
  suggestedMetadataKeys?: string[];
  initialFiles?: File[];
  initialIntake?: StagedReceiptIntakeDTO | null;
  onCreated: (opts?: { keepOpen?: boolean }) => void;
}

const MAX_RECEIPT_FILES = 10;

function isPdfFile(file: File): boolean {
  return file.type === 'application/pdf' || file.name.toLowerCase().endsWith('.pdf');
}

function isPdfAttachment(att: { content_type?: string; attachment_id?: string; receipt_uri?: string }): boolean {
  return (
    att.content_type === 'application/pdf' ||
    (att.attachment_id ?? '').toLowerCase().endsWith('.pdf') ||
    (att.receipt_uri ?? '').toLowerCase().endsWith('.pdf')
  );
}

function formatFileSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) {
    return '';
  }
  if (bytes < 1024) {
    return `${bytes} B`;
  }
  if (bytes < 1024 * 1024) {
    return `${Math.round(bytes / 1024)} KB`;
  }
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

interface DraftReceiptItem {
  key: string;
  name: string;
  dollars: string;
  quantity: string;
  assignedUserIds: string[];
  category: string;
  allocationMode?: 'assigned' | 'proportional';
}

function buildGroupDefaultSplitDraft(group: GroupDetailDTO): SplitDraftState {
  const mode = (
    ['equal', 'percent', 'shares'].includes(group.default_split_mode)
      ? group.default_split_mode
      : 'equal'
  ) as SplitMode;
  return createInitialSplitDraft(group.members, mode, {
    participants: group.default_split_config.participants,
    percents: group.default_split_config.percents,
    shares: group.default_split_config.shares,
    currency: normalizeCurrency(group.currency),
  });
}

function splitModeLabel(mode: SplitMode): string {
  switch (mode) {
    case 'equal':
      return 'equal split';
    case 'percent':
      return 'percent split';
    case 'exact':
      return 'exact split';
    case 'shares':
      return 'shares split';
    case 'itemized':
      return 'itemized split';
    case 'personal':
      return 'personal';
  }
}

export function ScanReceiptDialog({
  open,
  onClose,
  group,
  selectedGroupId,
  groupSwitching = false,
  groups,
  onSelectGroup,
  currentUserId,
  suggestedTags = [],
  suggestedMetadataKeys = [],
  initialFiles,
  initialIntake,
  onCreated,
}: ScanReceiptDialogProps) {
  const [isDirty, setIsDirty] = useState(false);
  const [isSaving, setIsSaving] = useState(false);
  const [confirmDiscard, setConfirmDiscard] = useState(false);
  const unconsumedIntakeCleanupRef = useRef<(() => void) | null>(null);

  const closeAndCleanup = () => {
    unconsumedIntakeCleanupRef.current?.();
    onClose();
  };

  const hasSharePayload = Boolean(
    (initialFiles && initialFiles.length > 0) ||
      (initialIntake && initialIntake.files.length > 0),
  );

  useEffect(() => {
    if (!open) {
      setIsDirty(false);
      setIsSaving(false);
      setConfirmDiscard(false);
    }
  }, [open, group.id]);

  // Preserve staged share/intake payload when the user switches target groups inside the dialog.
  const flowKey = hasSharePayload
    ? `share:${initialIntake?.intake_id ?? 'files'}`
    : group.id;

  return (
    <ModalDialog
      open={open}
      onClose={() => {
        if (!isSaving) {
          closeAndCleanup();
        }
      }}
      dirty={isDirty || isSaving}
      onCloseRequest={() => {
        if (!isSaving) {
          setConfirmDiscard(true);
        }
      }}
      title="Scan Receipt"
      subtitle="Upload photos or PDFs — SplitLedger parses items with Gemini and attaches every page automatically"
      xl
    >
      <ScanReceiptFlow
        key={flowKey}
        group={group}
        selectedGroupId={selectedGroupId}
        groupSwitching={groupSwitching}
        groups={groups}
        onSelectGroup={onSelectGroup}
        currentUserId={currentUserId}
        suggestedTags={suggestedTags}
        suggestedMetadataKeys={suggestedMetadataKeys}
        initialFiles={initialFiles}
        initialIntake={initialIntake}
        confirmDiscard={confirmDiscard}
        unconsumedIntakeCleanupRef={unconsumedIntakeCleanupRef}
        onKeepEditing={() => setConfirmDiscard(false)}
        onRequestClose={() => {
          if (isSaving) {
            return;
          }
          if (isDirty) {
            setConfirmDiscard(true);
          } else {
            closeAndCleanup();
          }
        }}
        onDiscard={() => {
          if (!isSaving) {
            closeAndCleanup();
          }
        }}
        onDirtyChange={setIsDirty}
        onSavingChange={setIsSaving}
        onCreated={onCreated}
      />
    </ModalDialog>
  );
}

function ScanReceiptFlow({
  group,
  selectedGroupId,
  groupSwitching,
  groups,
  onSelectGroup,
  currentUserId,
  suggestedTags,
  suggestedMetadataKeys,
  initialFiles,
  initialIntake,
  confirmDiscard,
  unconsumedIntakeCleanupRef,
  onKeepEditing,
  onRequestClose,
  onDiscard,
  onDirtyChange,
  onSavingChange,
  onCreated,
}: {
  group: GroupDetailDTO;
  selectedGroupId?: string;
  groupSwitching: boolean;
  groups?: GroupSummaryDTO[];
  onSelectGroup?: (groupId: string) => void;
  currentUserId: string;
  suggestedTags: string[];
  suggestedMetadataKeys: string[];
  initialFiles?: File[];
  initialIntake?: StagedReceiptIntakeDTO | null;
  confirmDiscard: boolean;
  unconsumedIntakeCleanupRef: { current: (() => void) | null };
  onKeepEditing: () => void;
  onRequestClose: () => void;
  onDiscard: () => void;
  onDirtyChange: (dirty: boolean) => void;
  onSavingChange: (saving: boolean) => void;
  onCreated: (opts?: { keepOpen?: boolean }) => void;
}) {
  const fileInputId = useId();
  const idPrefix = useId();
  const discardMsgId = useId();
  const groupSelectId = useId();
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
  const [stagedIntakeFiles, setStagedIntakeFiles] = useState<StagedReceiptIntakeFileDTO[]>([]);
  const [intakeId, setIntakeId] = useState<string | null>(initialIntake?.intake_id ?? null);
  const [intakeConsumed, setIntakeConsumed] = useState(false);
  const [multiMode, setMultiMode] = useState<'multipage' | 'queue'>('multipage');
  const [queueFiles, setQueueFiles] = useState<File[]>([]);
  const [queueIntakeFiles, setQueueIntakeFiles] = useState<StagedReceiptIntakeFileDTO[]>([]);
  const [queueIndex, setQueueIndex] = useState(0);
  const [activePageIdx, setActivePageIdx] = useState(0);
  const [failedPages, setFailedPages] = useState<Record<string, boolean>>({});
  const initShareDoneRef = useRef(false);
  const showGroupPicker = Boolean(
    groups &&
      groups.length > 1 &&
      onSelectGroup &&
      ((initialFiles && initialFiles.length > 0) || (initialIntake && initialIntake.files.length > 0)),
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
  const [replaceState, setReplaceState] = useState<{
    existing: ExpenseDetailDTO;
    patchBody: ExpenseEditFields;
    incoming: ReplacePreviewValues;
    preview: EditPreviewResponse | null;
    previewError: string;
    submitError: string;
  } | null>(null);

  const activeGroupIdRef = useRef(group.id);
  activeGroupIdRef.current = group.id;
  const switchSeqRef = useRef(0);
  const scanAbortRef = useRef<AbortController | null>(null);
  const replaceAbortRef = useRef<AbortController | null>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const payeeInputRef = useRef<HTMLInputElement>(null);
  const keepEditingBtnRef = useRef<HTMLButtonElement>(null);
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

  const serializeReceiptForm = (vals: {
    payee: string;
    description: string;
    expenseDate: string;
    amountDollars: string;
    icon: string;
    category: string;
    tagsText: string;
    metadataPairs: MetadataPairRow[];
    paidBy: string;
    splitDraft: SplitDraftState;
    taxDollars: string;
    tipDollars: string;
    items: DraftReceiptItem[];
  }) =>
    JSON.stringify({
      payee: vals.payee,
      description: vals.description,
      expenseDate: vals.expenseDate,
      amountDollars: vals.amountDollars,
      icon: vals.icon,
      category: vals.category,
      tagsText: vals.tagsText,
      metadata: serializeMetadataPairs(vals.metadataPairs),
      paidBy: vals.paidBy,
      split: serializeSplitDraft(vals.splitDraft),
      taxDollars: vals.taxDollars,
      tipDollars: vals.tipDollars,
      items: vals.items.map((it) => ({
        name: it.name,
        dollars: it.dollars,
        quantity: it.quantity,
        assignedUserIds: [...it.assignedUserIds].sort(),
        category: it.category,
      })),
    });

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
        stagedIntakeFiles.length > 0 ||
        queueFiles.length > 0 ||
        queueIntakeFiles.length > 0 ||
        hasManualEdits,
    );
  }, [
    scanning,
    scan,
    stagedFiles.length,
    stagedIntakeFiles.length,
    queueFiles.length,
    queueIntakeFiles.length,
    hasManualEdits,
    onDirtyChange,
  ]);

  const intakeIdRef = useRef(intakeId);
  intakeIdRef.current = intakeId;
  const intakeConsumedRef = useRef(intakeConsumed);
  intakeConsumedRef.current = intakeConsumed;

  useEffect(() => {
    unconsumedIntakeCleanupRef.current = () => {
      const id = intakeIdRef.current;
      if (id && !intakeConsumedRef.current) {
        intakeConsumedRef.current = true;
        setIntakeConsumed(true);
        void api.discardStagedReceiptIntake(id).catch(() => {});
      }
    };
    return () => {
      unconsumedIntakeCleanupRef.current = null;
    };
  }, [unconsumedIntakeCleanupRef]);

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

  // Move focus to the safe action when dirty discard confirmation opens.
  useEffect(() => {
    if (confirmDiscard) {
      keepEditingBtnRef.current?.focus();
    }
  }, [confirmDiscard]);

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

    if (res.parser_mode === 'attach_only') {
      setPayee('');
      setDescription('');
      setExpenseDate(todayPlainDate());
      setAmountDollars('');
      setIcon('');
      setCategory('');
      setTagsText('');
      setTaxDollars(curZeroInput);
      setTipDollars(curZeroInput);
      setItems([]);
      return;
    }

    setPayee(res.suggested_payee || res.merchant || 'Receipt');
    setDescription(res.suggested_description || '');
    setExpenseDate(res.date || todayPlainDate());
    setIcon(res.icon || '');
    const suggested = res.suggested_category?.trim() ?? '';
    const matchedCat = suggested
      ? group.categories.find((c) => c.toLowerCase() === suggested.toLowerCase()) ?? ''
      : '';
    setCategory(matchedCat);
    setTagsText(res.suggested_tags.join(', '));
    setTaxDollars(minorToInputValue(res.tax_minor, groupCurrency));
    setTipDollars(minorToInputValue(res.tip_minor, groupCurrency));

    const itemSum = res.items.reduce((acc, it) => acc + it.amount_minor, 0);
    const initialTotal =
      res.total_minor > 0 ? res.total_minor : itemSum + res.tax_minor + res.tip_minor;
    setAmountDollars(initialTotal > 0 ? minorToInputValue(initialTotal, groupCurrency) : '');

    setItems(
      res.items.map((it) => {
        const rawItemCat = (it.category ?? '').trim();
        const matchedItemCat = rawItemCat
          ? group.categories.find((c) => c.toLowerCase() === rawItemCat.toLowerCase()) ?? ''
          : '';
        const collapsedCat =
          matchedItemCat && matchedCat && matchedItemCat.toLowerCase() === matchedCat.toLowerCase()
            ? ''
            : matchedItemCat;
        const rawAllocMode = (it as { allocation_mode?: string }).allocation_mode;
        const isProp = rawAllocMode === 'proportional';
        return {
          key: makeItemKey(),
          name: it.name,
          dollars: minorToInputValue(it.amount_minor, groupCurrency),
          quantity: String(it.quantity || 1),
          assignedUserIds: isProp ? [] : memberIds.slice(),
          category: isProp && it.amount_minor < 0 ? '' : collapsedCat,
          allocationMode: isProp ? 'proportional' : 'assigned',
        };
      }),
    );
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

  const scanIntakeFiles = async (
    targetIntakeId: string,
    fileIds: string[],
    keepOpen: boolean,
  ) => {
    if (fileIds.length === 0 || scanningRef.current || savingRef.current || groupSwitching) {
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
      const res = await api.scanStagedReceiptIntake(targetGroupId, targetIntakeId, {
        fileIds,
        keepOpen,
        signal: controller.signal,
      });
      if (
        controller.signal.aborted ||
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq
      ) {
        return;
      }
      if (!keepOpen) {
        intakeConsumedRef.current = true;
        setIntakeConsumed(true);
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
        err instanceof Error ? err.message : 'Failed to scan shared receipt.',
      );
    } finally {
      if (
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq
      ) {
        scanningRef.current = false;
        setScanning(false);
      }
    }
  };

  useEffect(() => {
    if (initShareDoneRef.current) {
      return;
    }
    const hasLocal = initialFiles && initialFiles.length > 0;
    const hasIntake = initialIntake && initialIntake.files.length > 0;
    if (!hasLocal && !hasIntake) {
      return;
    }
    initShareDoneRef.current = true;
    const needsGroupChoice = Boolean(groups && groups.length > 1 && onSelectGroup);
    if (hasIntake && initialIntake) {
      const allPdf = initialIntake.files.every(
        (f) => f.content_type === 'application/pdf' || f.filename.toLowerCase().endsWith('.pdf'),
      );
      setIntakeId(initialIntake.intake_id);
      if (initialIntake.files.length === 1 && !needsGroupChoice) {
        void scanIntakeFiles(initialIntake.intake_id, [initialIntake.files[0].id], false);
      } else {
        setStagedIntakeFiles(initialIntake.files);
        setMultiMode(allPdf ? 'queue' : 'multipage');
      }
      return;
    }
    if (hasLocal && initialFiles) {
      if (initialFiles.length === 1 && !needsGroupChoice) {
        void scanFiles(initialFiles);
      } else {
        setStagedFiles(initialFiles);
        setMultiMode(initialFiles.every(isPdfFile) ? 'queue' : 'multipage');
      }
    }
    // Intentionally run once on mount of a share/intake session.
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
      setStagedIntakeFiles([]);
      void scanFiles(arr);
      return;
    }
    setScanError('');
    setStagedIntakeFiles([]);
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
    if (stagedIntakeFiles.length > 0 && intakeId) {
      if (multiMode === 'multipage' || stagedIntakeFiles.length === 1) {
        const ids = stagedIntakeFiles.map((f) => f.id);
        setStagedIntakeFiles([]);
        setQueueIntakeFiles([]);
        setQueueIndex(0);
        void scanIntakeFiles(intakeId, ids, false);
        return;
      }
      const q = stagedIntakeFiles.slice();
      setStagedIntakeFiles([]);
      setQueueIntakeFiles(q);
      setQueueIndex(0);
      void scanIntakeFiles(intakeId, [q[0].id], q.length > 1);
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

  const totalQueueLen = queueIntakeFiles.length > 0 ? queueIntakeFiles.length : queueFiles.length;
  const isQueueActive = totalQueueLen > 1;
  const currentQueueName =
    queueIntakeFiles.length > 0
      ? queueIntakeFiles[queueIndex]?.filename ?? ''
      : queueFiles[queueIndex]?.name ?? '';

  const discardUnconsumedIntakeAndClose = () => {
    if (intakeIdRef.current && !intakeConsumedRef.current) {
      intakeConsumedRef.current = true;
      setIntakeConsumed(true);
      void api.discardStagedReceiptIntake(intakeIdRef.current).catch(() => {});
    }
    onDiscard();
  };

  const advanceQueue = (action: 'saved' | 'skipped') => {
    replaceAbortRef.current?.abort();
    replaceAbortRef.current = null;
    replacingRef.current = false;
    setReplacingId(null);

    const hasMore = totalQueueLen > 1 && queueIndex + 1 < totalQueueLen;
    if (!hasMore) {
      setQueueFiles([]);
      setQueueIntakeFiles([]);
      setQueueIndex(0);
      onDirtyChange(false);
      onSavingChange(false);
      if (action === 'saved') {
        onCreated();
      } else {
        discardUnconsumedIntakeAndClose();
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
    if (queueIntakeFiles.length > 0 && intakeId) {
      void scanIntakeFiles(
        intakeId,
        [queueIntakeFiles[nextIdx].id],
        nextIdx + 1 < queueIntakeFiles.length,
      );
    } else {
      void scanFiles([queueFiles[nextIdx]]);
    }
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

  const isItemizedMode = splitDraft.mode === 'itemized';
  const parsedTaxMinor = parseDecimalToMinor(taxDollars.trim() || '0', groupCurrency);
  const parsedTipMinor = parseDecimalToMinor(tipDollars.trim() || '0', groupCurrency);
  const parsedAmountMinor = parseDecimalToMinor(amountDollars.trim(), groupCurrency);

  // Validate line items (assigners required only in itemized mode; optional empty list in non-itemized modes).
  let itemValidationError = '';
  const parsedItems: ParsedReceiptItem[] = [];

  if (scan) {
    if (isItemizedMode && items.length === 0) {
      itemValidationError = 'Add at least one line item.';
    }
    let hasProportionalItem = false;
    let assignedSubtotal = 0;
    for (const row of items) {
      if (itemValidationError) {
        break;
      }
      const name = row.name.trim();
      if (!name) {
        itemValidationError = 'Every line item needs a name.';
        break;
      }
      const allocMode: 'assigned' | 'proportional' =
        row.allocationMode === 'proportional' ? 'proportional' : 'assigned';
      const cents = parseSignedDecimalToMinor(row.dollars, groupCurrency);
      if (cents === null) {
        itemValidationError = `Enter a valid price for "${name}".`;
        break;
      }
      if (allocMode === 'assigned' && cents < 0) {
        itemValidationError = `Negative amounts are only supported on proportional items ("${name}").`;
        break;
      }
      if (allocMode === 'proportional' && cents < 0 && row.category.trim()) {
        itemValidationError = `Negative proportional item "${name}" cannot have an explicit category.`;
        break;
      }
      const qtyRaw = row.quantity.trim();
      if (!/^\d+$/.test(qtyRaw) || Number.parseInt(qtyRaw, 10) < 1) {
        itemValidationError = `Quantity for "${name}" must be at least 1.`;
        break;
      }
      if (isItemizedMode && allocMode === 'assigned' && row.assignedUserIds.length === 0) {
        itemValidationError = `Tap at least one person for "${name}".`;
        break;
      }
      if (allocMode === 'proportional') {
        hasProportionalItem = true;
      } else {
        assignedSubtotal += cents;
      }
      parsedItems.push({
        name,
        amountMinor: cents,
        quantity: Number.parseInt(qtyRaw, 10),
        assignedUserIds: isItemizedMode && allocMode === 'assigned' ? row.assignedUserIds : [],
        category: allocMode === 'proportional' && cents < 0 ? '' : row.category.trim(),
        allocationMode: allocMode,
      });
    }
    if (!itemValidationError && hasProportionalItem && assignedSubtotal <= 0) {
      itemValidationError = 'Proportional items require regular line items with a positive subtotal.';
    }
  }

  let validationError = itemValidationError;
  if (scan && !validationError && (parsedTaxMinor === null || parsedTipMinor === null)) {
    validationError = 'Tax and tip must be valid non-negative amounts.';
  }

  let allocation = null as ReturnType<typeof computeItemizedAllocationBigInt> | null;
  if (
    scan &&
    isItemizedMode &&
    !validationError &&
    parsedTaxMinor !== null &&
    parsedTipMinor !== null
  ) {
    try {
      allocation = computeItemizedAllocationBigInt(
        memberIds,
        parsedItems,
        parsedTaxMinor,
        parsedTipMinor,
      );
    } catch (err) {
      validationError =
        err instanceof Error ? err.message : 'Invalid itemized allocation.';
    }
  }

  if (scan && isItemizedMode && !validationError && allocation && allocation.grandTotalMinor <= 0) {
    validationError = `Receipt total must be greater than ${formatMinor(0, groupCurrency)}.`;
  }

  const compiledNonItemized =
    scan && !isItemizedMode
      ? compileSplitDraft(splitDraft, group.members, parsedAmountMinor, groupCurrency, paidBy)
      : null;

  if (scan && !isItemizedMode && !validationError) {
    if (parsedAmountMinor === null || parsedAmountMinor <= 0) {
      validationError = `Enter a total amount greater than ${formatMinor(0, groupCurrency)}.`;
    } else if (compiledNonItemized?.error) {
      validationError = compiledNonItemized.error;
    } else {
      validationError = validateNonItemizedReceiptTotal(
        parsedItems,
        parsedTaxMinor,
        parsedTipMinor,
        parsedAmountMinor,
        groupCurrency,
      );
    }
  }

  const effectiveTotalMinor = isItemizedMode
    ? (allocation?.grandTotalMinor ?? null)
    : parsedAmountMinor !== null && parsedAmountMinor > 0
      ? parsedAmountMinor
      : null;

  const printedTotalMinor = scan?.total_minor ?? 0;
  const itemsComputedTotal =
    !itemValidationError && parsedTaxMinor !== null && parsedTipMinor !== null && parsedItems.length > 0
      ? parsedItems.reduce((acc, it) => acc + it.amountMinor, 0) + parsedTaxMinor + parsedTipMinor
      : null;
  const mismatchDiffMinor =
    scan && scan.parser_mode !== 'attach_only' && printedTotalMinor > 0
      ? isItemizedMode && allocation
        ? printedTotalMinor - allocation.grandTotalMinor
        : itemsComputedTotal !== null
          ? printedTotalMinor - itemsComputedTotal
          : 0
      : 0;

  const mockWarning =
    scan?.parser_mode === 'mock'
      ? scan.warnings.find((w) => w.toLowerCase().includes('mock'))
      : undefined;
  const attachOnlyWarning =
    scan?.parser_mode === 'attach_only' ? scan.warnings[0]?.trim() : undefined;

  const extraWarnings = (scan?.warnings ?? []).filter(
    (w, idx) =>
      !(scan?.parser_mode === 'attach_only' && idx === 0 && attachOnlyWarning) &&
      w !== mockWarning &&
      !w.toLowerCase().includes('differ from printed total'),
  );

  const scanAttachments: ReceiptAttachmentDTO[] = scan
    ? scan.attachments && scan.attachments.length > 0
      ? scan.attachments
      : [
          {
            attachment_id: scan.attachment_id,
            receipt_uri: scan.receipt_uri,
            preview_url: scan.preview_url,
            content_type: scan.receipt_uri.toLowerCase().endsWith('.pdf')
              ? 'application/pdf'
              : 'image/jpeg',
            size_bytes: scan.size_bytes,
          },
        ]
    : [];
  const clampedPageIdx = Math.min(activePageIdx, Math.max(0, scanAttachments.length - 1));
  const activeAtt = scanAttachments[clampedPageIdx] ?? null;

  const dupCheck = useDuplicateCheck({
    groupId: group.id,
    payee,
    description,
    expenseDate,
    amountMinor: effectiveTotalMinor,
    enabled: scan !== null && !validationError,
  });

  const buildExpenseSplitPayload = () =>
    buildReceiptSplitPayload({
      isItemizedMode,
      allocationGrandTotalMinor: allocation?.grandTotalMinor ?? null,
      compiledNonItemizedPayload: compiledNonItemized?.payload,
      parsedItems,
      parsedAmountMinor,
      parsedTaxMinor,
      parsedTipMinor,
    });

  const handleSave = async (e: FormEvent) => {
    e.preventDefault();
    if (!scan || scanningRef.current || savingRef.current || replacingRef.current || groupSwitching) {
      return;
    }
    const trimmedPayee = payee.trim();
    const desc = description.trim();
    if (!trimmedPayee && !desc) {
      setSubmitError('Enter a payee, a description, or both.');
      payeeInputRef.current?.focus();
      return;
    }
    if (!expenseDate.trim()) {
      setSubmitError('Please choose a valid receipt date.');
      return;
    }
    const splitPayload = buildExpenseSplitPayload();
    if (validationError || !splitPayload) {
      setSubmitError(validationError || 'Please fix invalid fields before saving.');
      return;
    }

    const tags = parseTagsText(tagsText);
    const compiledMeta = compileMetadataDraft(metadataPairs);
    if (compiledMeta.error) {
      setSubmitError(compiledMeta.error);
      return;
    }

    const targetGroupId = group.id;
    const seq = ++switchSeqRef.current;
    savingRef.current = true;
    setSaving(true);
    setSubmitError('');
    try {
      const proceed = await dupCheck.confirmBeforeSubmit();
      if (
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq
      ) {
        return;
      }
      if (!proceed) {
        return;
      }
      await api.createExpense(targetGroupId, {
        payee: trimmedPayee || undefined,
        description: desc || undefined,
        expense_date: expenseDate,
        icon: icon.trim() || undefined,
        category: category || undefined,
        tags,
        metadata: compiledMeta.hasEntries ? compiledMeta.metadata : undefined,
        paid_by_user_id: paidBy,
        receipt_uri: scan.receipt_uri,
        receipt_uris: scanAttachments.map((a) => a.receipt_uri),
        ...splitPayload,
      });
      if (
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq
      ) {
        return;
      }
      if (isQueueActive) {
        savingRef.current = false;
        setSaving(false);
        advanceQueue('saved');
      } else {
        onDirtyChange(false);
        onCreated();
      }
    } catch (err) {
      if (
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq
      ) {
        setSubmitError(
          err instanceof Error ? err.message : 'Failed to save receipt expense.',
        );
      }
    } finally {
      if (
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq
      ) {
        savingRef.current = false;
        setSaving(false);
      }
    }
  };

  const handleRequestReplace = async (match: DuplicateMatchDTO) => {
    if (!scan || scanningRef.current || savingRef.current || replacingId !== null) {
      return;
    }
    const trimmedPayee = payee.trim();
    const desc = description.trim();
    if (!trimmedPayee && !desc) {
      setSubmitError('Enter a payee, a description, or both.');
      payeeInputRef.current?.focus();
      return;
    }
    if (!expenseDate.trim()) {
      setSubmitError('Please choose a valid receipt date.');
      return;
    }
    const splitPayload = buildExpenseSplitPayload();
    if (validationError || !splitPayload || effectiveTotalMinor === null) {
      setSubmitError(validationError || 'Please fix invalid fields before replacing.');
      return;
    }

    const tags = parseTagsText(tagsText);
    const compiledMeta = compileMetadataDraft(metadataPairs);
    if (compiledMeta.error) {
      setSubmitError(compiledMeta.error);
      return;
    }
    const targetGroupId = group.id;
    const seq = ++switchSeqRef.current;

    replaceAbortRef.current?.abort();
    const controller = new AbortController();
    replaceAbortRef.current = controller;
    replacingRef.current = true;
    setReplacingId(match.expense_id);
    setSubmitError('');
    setReplaceReceiptPhoto(false);
    try {
      const existing = await api.getExpense(targetGroupId, match.expense_id, controller.signal);
      if (
        controller.signal.aborted ||
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq
      ) {
        return;
      }

      const patchBody: ExpenseEditFields = {
        expense_date: expenseDate,
        paid_by_user_id: paidBy,
        ...splitPayload,
      };
      applyAttachOnlyPatchGuard(patchBody, {
        isItemizedMode,
        parserMode: scan.parser_mode,
        parsedItemsCount: parsedItems.length,
        parsedTaxMinor,
        parsedTipMinor,
      });
      if (trimmedPayee) {
        patchBody.payee = trimmedPayee;
      } else if (!existing.payee) {
        patchBody.payee = '';
      }
      if (desc) {
        patchBody.description = desc;
      } else if (!existing.description) {
        patchBody.description = '';
      }
      if (category) {
        patchBody.category = category;
      }
      if (tags.length > 0) {
        patchBody.tags = tags;
      }
      if (compiledMeta.hasEntries && compiledMeta.metadata) {
        patchBody.metadata = { ...(existing.metadata ?? {}), ...compiledMeta.metadata };
      }
      // Attach newly scanned receipt photo automatically only when the existing expense has none;
      // if an existing photo is present, preserve it unless the user explicitly checks the toggle.
      if (!existing.receipt_uri) {
        patchBody.receipt_uri = scan.receipt_uri;
        patchBody.receipt_uris = scanAttachments.map((a) => a.receipt_uri);
      }

      const paidByName =
        group.members.find((m) => m.id === paidBy)?.name ?? match.paid_by_name;
      const incoming: ReplacePreviewValues = {
        payee: patchBody.payee ?? existing.payee,
        description: patchBody.description ?? existing.description,
        expenseDate,
        amountMinor: effectiveTotalMinor,
        paidByName,
        categoryLabel: category || `${existing.category || 'Other'} (preserved)`,
        splitLabel: splitDraft.mode,
        preservesMetadata: !compiledMeta.hasEntries,
      };

      let preview: EditPreviewResponse | null = null;
      let previewError = '';
      try {
        preview = await api.previewEditExpense(
          targetGroupId,
          existing.id,
          patchBody,
          controller.signal,
        );
      } catch (err) {
        if (controller.signal.aborted || switchSeqRef.current !== seq) {
          return;
        }
        previewError =
          err instanceof Error
            ? err.message
            : 'Cannot preview replacing this expense.';
      }
      if (
        controller.signal.aborted ||
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq
      ) {
        return;
      }
      setReplaceState({
        existing,
        patchBody,
        incoming,
        preview,
        previewError,
        submitError: '',
      });
    } catch (err) {
      if (
        !controller.signal.aborted &&
        activeGroupIdRef.current === targetGroupId &&
        switchSeqRef.current === seq
      ) {
        setSubmitError(
          err instanceof Error
            ? err.message
            : 'Could not load existing expense details.',
        );
      }
    } finally {
      if (replaceAbortRef.current === controller) {
        replaceAbortRef.current = null;
      }
      if (activeGroupIdRef.current === targetGroupId && switchSeqRef.current === seq) {
        replacingRef.current = false;
        setReplacingId(null);
      }
    }
  };

  const handleConfirmReplace = async () => {
    if (!replaceState || !scan || savingRef.current) {
      return;
    }
    const targetGroupId = group.id;
    const seq = ++switchSeqRef.current;
    savingRef.current = true;
    setSaving(true);
    setReplaceState((prev) => (prev ? { ...prev, submitError: '' } : prev));
    try {
      const payload: ExpenseEditFields = { ...replaceState.patchBody };
      if (!replaceState.existing.receipt_uri || replaceReceiptPhoto) {
        payload.receipt_uri = scan.receipt_uri;
        payload.receipt_uris = scanAttachments.map((a) => a.receipt_uri);
      } else {
        delete payload.receipt_uri;
        delete payload.receipt_uris;
      }
      await api.updateExpense(targetGroupId, replaceState.existing.id, payload);
      if (activeGroupIdRef.current !== targetGroupId || switchSeqRef.current !== seq) {
        return;
      }
      if (isQueueActive) {
        savingRef.current = false;
        setSaving(false);
        advanceQueue('saved');
      } else {
        onDirtyChange(false);
        onSavingChange(false);
        onCreated();
      }
    } catch (err) {
      if (activeGroupIdRef.current === targetGroupId && switchSeqRef.current === seq) {
        setReplaceState((prev) =>
          prev
            ? {
                ...prev,
                submitError:
                  err instanceof Error
                    ? err.message
                    : 'Failed to replace expense.',
              }
            : prev,
        );
      }
    } finally {
      if (activeGroupIdRef.current === targetGroupId && switchSeqRef.current === seq) {
        savingRef.current = false;
        setSaving(false);
      }
    }
  };

  const showMockHint =
    receiptConfigStatus === 'ready' && receiptConfig !== null && !receiptConfig.gemini_configured;

  if (replaceState && scan) {
    return (
      <div className="form-stack">
        {confirmDiscard && (
          <div className="alert alert-warn discard-confirm-bar" role="alert">
            <span id={discardMsgId}>
              Discard this scanned receipt and your item assignments?
            </span>
            <div className="flex-wrap">
              <button
                ref={keepEditingBtnRef}
                type="button"
                className="btn btn-sm"
                aria-describedby={discardMsgId}
                onClick={onKeepEditing}
              >
                Keep editing
              </button>
              <button
                type="button"
                className="btn btn-danger btn-sm"
                aria-describedby={discardMsgId}
                onClick={discardUnconsumedIntakeAndClose}
              >
                Discard receipt
              </button>
            </div>
          </div>
        )}
        <ReplaceExpenseConfirmPanel
          existing={replaceState.existing}
          incoming={replaceState.incoming}
          preview={replaceState.preview}
          previewError={replaceState.previewError}
          submitError={replaceState.submitError}
          submitting={saving}
          receiptOption={
            replaceState.existing.receipt_uri
              ? {
                  kind: 'keep_existing',
                  replace: replaceReceiptPhoto,
                  onToggle: setReplaceReceiptPhoto,
                }
              : { kind: 'attach_new' }
          }
          onBack={() => {
            switchSeqRef.current += 1;
            replaceAbortRef.current?.abort();
            replaceAbortRef.current = null;
            replacingRef.current = false;
            setReplacingId(null);
            setReplaceState(null);
            setReplaceReceiptPhoto(false);
          }}
          onConfirm={() => void handleConfirmReplace()}
        />
      </div>
    );
  }

  if (!scan) {
    const activeStagedCount =
      stagedIntakeFiles.length > 0 ? stagedIntakeFiles.length : stagedFiles.length;
    const remainingQueued = isQueueActive ? totalQueueLen - queueIndex : 0;
    const discardPrompt =
      remainingQueued > 1
        ? `Discard this receipt and ${remainingQueued - 1} remaining queued receipt${remainingQueued - 1 === 1 ? '' : 's'}?`
        : activeStagedCount > 0
          ? 'Discard the selected receipt files?'
          : 'Discard this scanned receipt and your item assignments?';
    return (
      <div className="form-stack">
        {confirmDiscard && (
          <div className="alert alert-warn discard-confirm-bar" role="alert">
            <span id={discardMsgId}>{discardPrompt}</span>
            <div className="flex-wrap">
              <button
                ref={keepEditingBtnRef}
                type="button"
                className="btn btn-sm"
                aria-describedby={discardMsgId}
                onClick={onKeepEditing}
              >
                Keep editing
              </button>
              <button
                type="button"
                className="btn btn-danger btn-sm"
                aria-describedby={discardMsgId}
                onClick={discardUnconsumedIntakeAndClose}
              >
                Discard receipt
              </button>
            </div>
          </div>
        )}

        {showGroupPicker && groups && onSelectGroup && (
          <div className="field">
            <label htmlFor={groupSelectId}>Target group</label>
            <select
              id={groupSelectId}
              className="input"
              value={selectedGroupId ?? group.id}
              disabled={scanning || groupSwitching}
              onChange={(e) => onSelectGroup(e.target.value)}
            >
              {groups.map((g) => (
                <option key={g.id} value={g.id}>
                  {g.icon ? `${g.icon} ` : ''}
                  {g.name}
                </option>
              ))}
            </select>
            {groupSwitching && (
              <span className="hint" role="status" aria-live="polite">
                Loading group…
              </span>
            )}
          </div>
        )}

        {isQueueActive && (
          <div className="alert" role="status" aria-live="polite">
            <strong>
              Receipt {queueIndex + 1} of {totalQueueLen}
            </strong>
            {currentQueueName ? ` — ${currentQueueName}` : ''}
          </div>
        )}

        {scanError && (
          <div className="alert alert-danger" role="alert">
            {scanError}
          </div>
        )}

        {activeStagedCount > 0 ? (
          <div className="form-stack">
            <p className="hint" style={{ margin: 0 }}>
              <strong>
                {activeStagedCount} file{activeStagedCount === 1 ? '' : 's'} selected.
              </strong>{' '}
              {activeStagedCount > 1 ? 'Choose how to scan them:' : 'Ready to scan.'}
            </p>
            <ul className="receipt-staging-list" aria-label="Selected receipt files">
              {stagedIntakeFiles.length > 0
                ? stagedIntakeFiles.map((file, idx) => {
                    const isPdf =
                      file.content_type === 'application/pdf' ||
                      file.filename.toLowerCase().endsWith('.pdf');
                    return (
                      <li key={file.id} className="receipt-staging-item">
                        <div className="receipt-staging-meta">
                          <span className="badge">{isPdf ? 'PDF' : 'Image'}</span>
                          <span className="receipt-staging-name" title={file.filename}>
                            {file.filename}
                          </span>
                          <span className="hint mono">{formatFileSize(file.size_bytes)}</span>
                        </div>
                        <button
                          type="button"
                          className="btn btn-sm btn-ghost"
                          aria-label={`Remove ${file.filename}`}
                          disabled={scanning}
                          onClick={() => {
                            setStagedIntakeFiles((prev) => {
                              const next = prev.filter((_, i) => i !== idx);
                              if (
                                next.length > 1 &&
                                next.every(
                                  (f) =>
                                    f.content_type === 'application/pdf' ||
                                    f.filename.toLowerCase().endsWith('.pdf'),
                                )
                              ) {
                                setMultiMode('queue');
                              }
                              return next;
                            });
                          }}
                        >
                          Remove
                        </button>
                      </li>
                    );
                  })
                : stagedFiles.map((file, idx) => (
                    <li key={`${file.name}-${file.size}-${idx}`} className="receipt-staging-item">
                      <div className="receipt-staging-meta">
                        <span className="badge">{isPdfFile(file) ? 'PDF' : 'Image'}</span>
                        <span className="receipt-staging-name" title={file.name}>
                          {file.name}
                        </span>
                        <span className="hint mono">{formatFileSize(file.size)}</span>
                      </div>
                      <button
                        type="button"
                        className="btn btn-sm btn-ghost"
                        aria-label={`Remove ${file.name}`}
                        disabled={scanning}
                        onClick={() => {
                          setStagedFiles((prev) => {
                            const next = prev.filter((_, i) => i !== idx);
                            if (next.length > 1 && next.every(isPdfFile)) {
                              setMultiMode('queue');
                            }
                            return next;
                          });
                        }}
                      >
                        Remove
                      </button>
                    </li>
                  ))}
            </ul>

            {activeStagedCount > 1 && (
              <fieldset className="receipt-mode-picker fieldset-plain">
                <legend className="visually-hidden">Multi-file scan mode</legend>
                <label className="receipt-mode-option">
                  <input
                    type="radio"
                    name="multi-receipt-mode"
                    value="multipage"
                    checked={multiMode === 'multipage'}
                    disabled={scanning}
                    onChange={() => setMultiMode('multipage')}
                  />
                  <span>
                    <strong>One multi-page receipt</strong>
                    <br />
                    <span className="hint">
                      Combine all files into one expense — best for long receipts split across photos.
                    </span>
                  </span>
                </label>
                <label className="receipt-mode-option">
                  <input
                    type="radio"
                    name="multi-receipt-mode"
                    value="queue"
                    checked={multiMode === 'queue'}
                    disabled={scanning}
                    onChange={() => setMultiMode('queue')}
                  />
                  <span>
                    <strong>Separate receipts (queue)</strong>
                    <br />
                    <span className="hint">
                      Review and save each file as its own expense one by one.
                    </span>
                  </span>
                </label>
              </fieldset>
            )}

            <div className="form-actions">
              <button
                type="button"
                className="btn"
                disabled={scanning}
                onClick={() => {
                  if (stagedIntakeFiles.length > 0 && intakeId && !intakeConsumed) {
                    discardUnconsumedIntakeAndClose();
                    return;
                  }
                  setStagedFiles([]);
                  setStagedIntakeFiles([]);
                  setScanError('');
                }}
              >
                Cancel
              </button>
              <button
                type="button"
                className="btn btn-primary"
                disabled={scanning || groupSwitching}
                onClick={handleStartStaged}
              >
                {scanning ? 'Scanning…' : groupSwitching ? 'Loading group…' : 'Start Scan'}
              </button>
            </div>
          </div>
        ) : (
          <>
            <div
              className={`receipt-dropzone${isDragOver ? ' is-dragover' : ''}`}
              onDragOver={handleDragOver}
              onDragLeave={handleDragLeave}
              onDrop={handleDrop}
            >
              <div className="receipt-dropzone-icon" aria-hidden="true">
                🧾
              </div>
              <p className="receipt-dropzone-title">
                Drop receipt photos or PDFs here, or choose files
              </p>
              <p className="hint" style={{ margin: 0 }}>
                JPEG, PNG, WebP, or PDF up to 10 MiB each (up to {MAX_RECEIPT_FILES} files / 14 MiB total).
              </p>
              <input
                ref={fileInputRef}
                id={fileInputId}
                name="receipt"
                type="file"
                accept="image/jpeg,image/png,image/webp,application/pdf,.pdf"
                multiple
                className="sr-only-file-input"
                disabled={scanning}
                data-initial-focus="true"
                onChange={(e) => handleFilesSelected(e.target.files)}
              />
              <label htmlFor={fileInputId} className="btn btn-primary">
                {scanning ? 'Scanning Receipt…' : 'Choose Photos or PDFs'}
              </label>
            </div>

            {showMockHint && (
              <p className="hint" style={{ margin: 0, textAlign: 'center' }}>
                Offline mock mode: returns sample extracted line items for review.
              </p>
            )}

            {scanning && (
              <div className="alert" role="status" aria-live="polite">
                Uploading receipt and extracting line items…
              </div>
            )}

            <div className="form-actions">
              {isQueueActive ? (
                <>
                  <button type="button" className="btn" onClick={onRequestClose}>
                    Cancel Queue
                  </button>
                  {!scanning && (
                    <button
                      type="button"
                      className="btn"
                      onClick={() => advanceQueue('skipped')}
                    >
                      Skip
                    </button>
                  )}
                  {!scanning && (queueIntakeFiles[queueIndex] || queueFiles[queueIndex]) && (
                    <button
                      type="button"
                      className="btn btn-primary"
                      onClick={() => {
                        if (queueIntakeFiles[queueIndex] && intakeId) {
                          void scanIntakeFiles(
                            intakeId,
                            [queueIntakeFiles[queueIndex].id],
                            queueIndex + 1 < queueIntakeFiles.length,
                          );
                        } else if (queueFiles[queueIndex]) {
                          void scanFiles([queueFiles[queueIndex]]);
                        }
                      }}
                    >
                      Retry Scan
                    </button>
                  )}
                </>
              ) : (
                <button type="button" className="btn" onClick={onRequestClose}>
                  Cancel
                </button>
              )}
            </div>
          </>
        )}
      </div>
    );
  }

  const remainingQueuedReview = isQueueActive ? totalQueueLen - queueIndex : 0;
  return (
    <form className="form-stack" onSubmit={handleSave}>
      {confirmDiscard && (
        <div className="alert alert-warn discard-confirm-bar" role="alert">
          <span id={discardMsgId}>
            {remainingQueuedReview > 1
              ? `Discard this receipt and ${remainingQueuedReview - 1} remaining queued receipt${remainingQueuedReview - 1 === 1 ? '' : 's'}?`
              : 'Discard this scanned receipt and your item assignments?'}
          </span>
          <div className="flex-wrap">
            <button
              ref={keepEditingBtnRef}
              type="button"
              className="btn btn-sm"
              aria-describedby={discardMsgId}
              onClick={onKeepEditing}
            >
              Keep editing
            </button>
            <button
              type="button"
              className="btn btn-danger btn-sm"
              aria-describedby={discardMsgId}
              onClick={discardUnconsumedIntakeAndClose}
            >
              Discard receipt
            </button>
          </div>
        </div>
      )}

      {isQueueActive && (
        <div className="alert" role="status" aria-live="polite">
          <strong>
            Receipt {queueIndex + 1} of {totalQueueLen}
          </strong>
          {currentQueueName ? ` — ${currentQueueName}` : ''}
        </div>
      )}

      {scan.parser_mode === 'attach_only' && (
        <div className="alert alert-warn" role="status">
          <strong>Photo attached:</strong>{' '}
          {attachOnlyWarning ||
            'Enter details manually below. Line items are optional and can be added for reference or single-item refunds.'}
        </div>
      )}

      {scan.parser_mode === 'mock' && (
        <div className="alert alert-warn" role="status">
          <strong>Mock mode:</strong>{' '}
          {(
            mockWarning ??
            'GEMINI_API_KEY is not configured — showing sample extracted receipt items. Review and edit before saving.'
          ).replace(/^mock mode:\s*/i, '')}
        </div>
      )}

      {mismatchDiffMinor !== 0 && (
        <div className="alert alert-warn" role="status">
          <strong>Total mismatch:</strong> Items + tax + tip (
          <span className="mono tabular">
            {formatMinor(
              isItemizedMode && allocation
                ? allocation.grandTotalMinor
                : (itemsComputedTotal ?? 0),
              groupCurrency,
            )}
          </span>
          ) differ from printed total (
          <span className="mono tabular">{formatMinor(printedTotalMinor, groupCurrency)}</span>) by{' '}
          <strong className="mono tabular">
            {formatMinor(Math.abs(mismatchDiffMinor), groupCurrency)}
          </strong>
          . Please verify before saving.
        </div>
      )}

      {extraWarnings.map((w) => (
        <div key={w} className="alert alert-warn" role="status">
          {w}
        </div>
      ))}

      {scanError && (
        <div className="alert alert-danger" role="alert">
          {scanError}
        </div>
      )}
      {submitError && (
        <div className="alert alert-danger" role="alert">
          {submitError}
        </div>
      )}

      <div className="receipt-scan-layout">
        <div className="receipt-preview-panel">
          <div className="flex-between">
            <span className="hint" style={{ fontWeight: 700 }}>
              {scanAttachments.length > 1
                ? `Receipt (${scanAttachments.length} pages)`
                : activeAtt && isPdfAttachment(activeAtt)
                  ? 'Receipt PDF'
                  : 'Receipt Photo'}
            </span>
            <input
              ref={fileInputRef}
              id={fileInputId}
              name="receipt"
              type="file"
              accept="image/jpeg,image/png,image/webp,application/pdf,.pdf"
              multiple
              className="sr-only-file-input"
              disabled={scanning || saving}
              onChange={(e) => handleFilesSelected(e.target.files)}
            />
            <label htmlFor={fileInputId} className="btn btn-sm">
              {scanning ? 'Uploading…' : 'Replace'}
            </label>
          </div>
          {(() => {
            const activeUrl =
              activeAtt && activeAtt.preview_url.startsWith('/api/attachments/')
                ? activeAtt.preview_url
                : receiptPreviewUrl(activeAtt?.receipt_uri);
            if (activeAtt && isPdfAttachment(activeAtt)) {
              return (
                <div className="receipt-pdf-card">
                  <span className="receipt-pdf-icon" aria-hidden="true">
                    📄
                  </span>
                  <div className="receipt-pdf-meta">
                    <span className="receipt-pdf-name">
                      {scanAttachments.length > 1
                        ? `Page ${clampedPageIdx + 1} · PDF`
                        : 'PDF Receipt'}
                    </span>
                    <span className="hint">{activeAtt.attachment_id}</span>
                  </div>
                  {activeUrl && (
                    <a
                      href={activeUrl}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="btn btn-sm"
                    >
                      Open / Download PDF ↗
                    </a>
                  )}
                </div>
              );
            }
            if (!activeUrl || (activeAtt && failedPages[activeAtt.attachment_id])) {
              return (
                <div className="receipt-preview-fallback hint">
                  Preview unavailable — receipt is still attached ({activeAtt?.attachment_id ?? scan.attachment_id}).
                </div>
              );
            }
            return (
              <img
                key={activeAtt?.attachment_id ?? scan.attachment_id}
                src={activeUrl}
                alt={`Uploaded receipt${scanAttachments.length > 1 ? ` page ${clampedPageIdx + 1}` : ''} for ${formatExpenseTitle(payee, description) || scan.merchant || 'receipt'}`}
                className="receipt-preview-img"
                onError={() => {
                  if (activeAtt) {
                    setFailedPages((prev) => ({ ...prev, [activeAtt.attachment_id]: true }));
                  }
                }}
              />
            );
          })()}
          {scanAttachments.length > 1 && (
            <div className="receipt-page-strip" role="group" aria-label="Receipt pages">
              {scanAttachments.map((att, idx) => (
                <button
                  key={att.attachment_id}
                  type="button"
                  className="receipt-page-chip"
                  aria-pressed={idx === clampedPageIdx}
                  onClick={() => setActivePageIdx(idx)}
                >
                  Page {idx + 1}
                </button>
              ))}
            </div>
          )}
          {printedTotalMinor > 0 && (
            <div className="receipt-printed-meta tabular">
              <span>Printed total</span>
              <strong className="mono">{formatMinor(printedTotalMinor, groupCurrency)}</strong>
            </div>
          )}
          <div className="hint">
            Parser:{' '}
            <span
              className={`badge ${
                scan.parser_mode === 'mock'
                  ? 'badge-warn'
                  : scan.parser_mode === 'attach_only'
                    ? ''
                    : 'badge-ok'
              }`}
            >
              {scan.parser_mode}
            </span>
          </div>
        </div>

        <div className="form-stack">
          <div className="form-row-2">
            <div className="field">
              <label htmlFor={`${idPrefix}-payee`}>Payee (optional)</label>
              <input
                ref={payeeInputRef}
                id={`${idPrefix}-payee`}
                name="payee"
                type="text"
                className="input"
                maxLength={120}
                disabled={saving || scanning}
                data-initial-focus="true"
                placeholder="e.g. Trader Joe's"
                value={payee}
                onChange={(e) => setPayee(e.target.value)}
              />
            </div>

            <div className="field">
              <label htmlFor={`${idPrefix}-description`}>Description (optional)</label>
              <input
                id={`${idPrefix}-description`}
                name="description"
                type="text"
                className="input"
                maxLength={200}
                disabled={saving || scanning}
                placeholder="e.g. Weekly groceries"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
              />
            </div>
          </div>

          <div className="form-row-2">
            <div className="field">
              <label htmlFor={`${idPrefix}-date`}>Receipt Date</label>
              <input
                id={`${idPrefix}-date`}
                name="expense_date"
                type="date"
                className="input"
                required
                disabled={saving || scanning}
                aria-invalid="false"
                value={expenseDate}
                onChange={(e) => setExpenseDate(e.target.value)}
              />
            </div>

            {!isItemizedMode && (
              <div className="field">
                <label htmlFor={`${idPrefix}-amount`}>Total Amount ({curSym})</label>
                <input
                  id={`${idPrefix}-amount`}
                  name="amount"
                  type="number"
                  inputMode={curInputMode}
                  step={curStep}
                  min={curStep}
                  className="input mono tabular"
                  required
                  disabled={saving || scanning}
                  placeholder={curPlaceholder}
                  value={amountDollars}
                  onChange={(e) => setAmountDollars(e.target.value)}
                />
              </div>
            )}
          </div>

          <div className="form-row-2">
            <div className="field">
              <label htmlFor={`${idPrefix}-paid-by`}>Paid by</label>
              <select
                id={`${idPrefix}-paid-by`}
                name="paid_by_user_id"
                className="input"
                disabled={saving || scanning}
                value={paidBy}
                onChange={(e) => setPaidBy(e.target.value)}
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
              <label htmlFor={`${idPrefix}-category`}>Category</label>
              <select
                id={`${idPrefix}-category`}
                name="category"
                className="input"
                disabled={saving || scanning}
                value={category}
                onChange={(e) => {
                  const nextCat = e.target.value;
                  setCategory(nextCat);
                  const trimmed = (nextCat || scan?.suggested_category || '').trim();
                  if (trimmed) {
                    setItems((prev) =>
                      prev.some(
                        (r) => (r.category ?? '').trim().toLowerCase() === trimmed.toLowerCase(),
                      )
                        ? prev.map((r) =>
                            (r.category ?? '').trim().toLowerCase() === trimmed.toLowerCase()
                              ? { ...r, category: '' }
                              : r,
                          )
                        : prev,
                    );
                  }
                }}
              >
                <option value="">Auto (suggest)</option>
                {group.categories.map((cat) => (
                  <option key={cat} value={cat}>
                    {cat}
                  </option>
                ))}
              </select>
            </div>
          </div>

          <div className="field">
            <TagsAutocompleteInput
              id={`${idPrefix}-tags`}
              name="tags"
              label="Suggested Tags"
              value={tagsText}
              availableTags={suggestedTags}
              placeholder="groceries, dining"
              disabled={saving || scanning}
              onChange={setTagsText}
            />
          </div>

          <MetadataPairsEditor
            pairs={metadataPairs}
            onChange={setMetadataPairs}
            existingKeys={suggestedMetadataKeys}
            idPrefix={`${idPrefix}-meta`}
            disabled={saving || scanning}
          />

          <SplitEditor
            members={group.members}
            draft={splitDraft}
            onChange={handleSplitDraftChange}
            amountMinor={parsedAmountMinor}
            currency={groupCurrency}
            paidByUserId={paidBy}
            idPrefix={`${idPrefix}-split`}
            hideItemizedBody
          />

          {isItemizedMode ? (
            <>
              <div className="receipt-items-header">
                <h2 className="history-heading" style={{ margin: 0 }}>
                  Extracted Line Items ({items.length})
                </h2>
                <div className="flex-wrap">
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={scanning || saving}
                    onClick={addBlankItem}
                  >
                    + Add Line Item
                  </button>
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={scanning || saving}
                    onClick={addBlankProportionalItem}
                  >
                    + Add Discount / Fee
                  </button>
                </div>
              </div>
              {autoSwitchNote && (
                <div className="hint" role="status" aria-live="polite">
                  {autoSwitchNote}
                </div>
              )}

              <div className="split-grid">
                {items.map((row, idx) => {
                  const itemLabel = row.name.trim() || `Item ${idx + 1}`;
                  const allSelected = memberIds.every((id) =>
                    row.assignedUserIds.includes(id),
                  );
                  return (
                    <fieldset key={row.key} className="itemized-row-card fieldset-plain">
                      <legend className="visually-hidden">
                        {itemLabel} details and assignees
                      </legend>
                      <div className="itemized-row-top">
                        <input
                          type="text"
                          name={`item_name_${idx}`}
                          className="input input-compact"
                          placeholder="Item name"
                          aria-label={`Item ${idx + 1} name`}
                          disabled={saving || scanning}
                          value={row.name}
                          onChange={(e) =>
                            setItems((prev) =>
                              prev.map((r) =>
                                r.key === row.key ? { ...r, name: e.target.value } : r,
                              ),
                            )
                          }
                        />
                        {(() => {
                          const isProp = row.allocationMode === 'proportional';
                          return (
                            <input
                              type="text"
                              name={`item_price_${idx}`}
                              inputMode="text"
                              className="input input-compact mono tabular"
                              placeholder={isProp ? `± Price ${curSym}` : `Price ${curSym}`}
                              aria-label={`${itemLabel} line total`}
                              disabled={saving || scanning}
                              value={row.dollars}
                              onChange={(e) => {
                                const updated = applyItemAmountInputChange(
                                  row,
                                  e.target.value,
                                  groupCurrency,
                                );
                                if (
                                  row.allocationMode !== 'proportional' &&
                                  updated.allocationMode === 'proportional'
                                ) {
                                  setAutoSwitchNote(
                                    `Switched "${itemLabel}" to Proportional and cleared assignees and category.`,
                                  );
                                }
                                setItems((prev) =>
                                  prev.map((r) => (r.key === row.key ? updated : r)),
                                );
                              }}
                            />
                          );
                        })()}
                        <input
                          type="number"
                          name={`item_qty_${idx}`}
                          step="1"
                          min="1"
                          className="input input-compact mono tabular"
                          placeholder="Qty"
                          aria-label={`${itemLabel} quantity`}
                          disabled={saving || scanning}
                          value={row.quantity}
                          onChange={(e) =>
                            setItems((prev) =>
                              prev.map((r) =>
                                r.key === row.key ? { ...r, quantity: e.target.value } : r,
                              ),
                            )
                          }
                        />
                        <button
                          type="button"
                          className="btn btn-sm btn-ghost"
                          aria-label={`Remove ${itemLabel}`}
                          disabled={items.length === 1 || saving || scanning}
                          onClick={() =>
                            setItems((prev) => prev.filter((r) => r.key !== row.key))
                          }
                        >
                          ×
                        </button>
                      </div>

                      <div className="itemized-row-footer">
                        {(() => {
                          const isProp = row.allocationMode === 'proportional';
                          const parentLabel = category || scan?.suggested_category || 'Other';
                          return (
                            <div className="receipt-chip-row" role="group" aria-label={`Allocation for ${itemLabel}`}>
                              <select
                                className="input input-compact item-allocation-select"
                                aria-label={`Allocation mode for ${itemLabel}`}
                                disabled={saving || scanning}
                                value={isProp ? 'proportional' : 'assigned'}
                                onChange={(e) => {
                                  const nextMode =
                                    e.target.value === 'proportional' ? 'proportional' : 'assigned';
                                  setAutoSwitchNote('');
                                  setItems((prev) =>
                                    prev.map((r) => {
                                      if (r.key !== row.key) {
                                        return r;
                                      }
                                      const parsedRow = parseSignedDecimalToMinor(
                                        r.dollars,
                                        groupCurrency,
                                      );
                                      const nextCat =
                                        nextMode === 'proportional' &&
                                        parsedRow !== null &&
                                        parsedRow < 0
                                          ? ''
                                          : nextMode === 'assigned' &&
                                              r.category.trim().toLowerCase() ===
                                                parentLabel.toLowerCase()
                                            ? ''
                                            : r.category;
                                      return {
                                        ...r,
                                        allocationMode: nextMode,
                                        category: nextCat,
                                        assignedUserIds:
                                          nextMode === 'proportional'
                                            ? []
                                            : r.assignedUserIds.length > 0
                                              ? r.assignedUserIds
                                              : memberIds.slice(),
                                      };
                                    }),
                                  );
                                }}
                              >
                                <option value="assigned">Assigned</option>
                                <option value="proportional">Proportional</option>
                              </select>
                              {isProp ? (
                                <span className="hint">Split proportionally across assigned items</span>
                              ) : (
                                <>
                                  {group.members.map((m) => {
                                    const pressed = row.assignedUserIds.includes(m.id);
                                    return (
                                      <button
                                        key={m.id}
                                        type="button"
                                        className="chip"
                                        aria-pressed={pressed}
                                        disabled={saving || scanning}
                                        onClick={() => toggleMember(row.key, m.id)}
                                      >
                                        {m.name}
                                      </button>
                                    );
                                  })}
                                  {group.members.length > 1 && (
                                    <button
                                      type="button"
                                      className="chip"
                                      aria-pressed={allSelected}
                                      disabled={saving || scanning}
                                      onClick={() => toggleSharedAll(row.key)}
                                    >
                                      Shared
                                    </button>
                                  )}
                                </>
                              )}
                            </div>
                          );
                        })()}
                        {group.categories.length > 0 && (() => {
                          const isProp = row.allocationMode === 'proportional';
                          const parsedRowMinor = isProp
                            ? parseSignedDecimalToMinor(row.dollars, groupCurrency)
                            : null;
                          const isNegProp = isProp && parsedRowMinor !== null && parsedRowMinor < 0;
                          const parentLabel = category || scan?.suggested_category || 'Other';
                          return (
                            <select
                              className="input input-compact item-category-select"
                              aria-label={`Category for ${itemLabel}`}
                              disabled={saving || scanning || isNegProp}
                              value={isNegProp ? '' : row.category}
                              onChange={(e) =>
                                setItems((prev) =>
                                  prev.map((r) =>
                                    r.key === row.key ? { ...r, category: e.target.value } : r,
                                  ),
                                )
                              }
                            >
                              <option value="">
                                {isProp
                                  ? 'Spread proportionally'
                                  : `Same as receipt (${parentLabel})`}
                              </option>
                              {!isNegProp &&
                                group.categories
                                  .filter(
                                    (c) => isProp || c.toLowerCase() !== parentLabel.toLowerCase(),
                                  )
                                  .map((cat) => (
                                    <option key={cat} value={cat}>
                                      {resolveCategoryIcon(cat, group.category_icons)} {cat}
                                    </option>
                                  ))}
                            </select>
                          );
                        })()}
                      </div>
                    </fieldset>
                  );
                })}
              </div>

              <div className="form-row-2">
                <div className="field">
                  <label htmlFor={`${idPrefix}-tax`}>Tax ({curSym})</label>
                  <input
                    id={`${idPrefix}-tax`}
                    name="tax"
                    type="number"
                    inputMode={curInputMode}
                    step={curStep}
                    min="0"
                    className="input mono tabular"
                    disabled={saving || scanning}
                    value={taxDollars}
                    onChange={(e) => setTaxDollars(e.target.value)}
                  />
                </div>

                <div className="field">
                  <label htmlFor={`${idPrefix}-tip`}>Tip ({curSym})</label>
                  <input
                    id={`${idPrefix}-tip`}
                    name="tip"
                    type="number"
                    inputMode={curInputMode}
                    step={curStep}
                    min="0"
                    className="input mono tabular"
                    disabled={saving || scanning}
                    value={tipDollars}
                    onChange={(e) => setTipDollars(e.target.value)}
                  />
                </div>
              </div>

              {(() => {
                const mixed = computeDraftCategoryBreakdown(
                  parsedItems,
                  parsedTaxMinor ?? 0,
                  parsedTipMinor ?? 0,
                  category || scan?.suggested_category || 'Other',
                );
                if (mixed.length <= 1) {
                  return null;
                }
                return (
                  <div className="mixed-category-summary hint tabular" aria-live="polite">
                    <strong>{mixed.length} categories:</strong>{' '}
                    {mixed
                      .map(
                        (sl) =>
                          `${resolveCategoryIcon(sl.category, group.category_icons)} ${sl.category} ${formatMinor(sl.amount_minor, groupCurrency)}`,
                      )
                      .join(', ')}
                  </div>
                );
              })()}

              {validationError ? (
                <div className="alert alert-danger" role="alert">
                  {validationError}
                </div>
              ) : allocation ? (
                <div className="split-summary-box receipt-breakdown-box tabular" aria-live="polite">
                  <div className="flex-between">
                    <strong>Proportional Breakdown</strong>
                    <strong className="mono">
                      Total: {formatMinor(allocation.grandTotalMinor, groupCurrency)}
                    </strong>
                  </div>
                  <div className="receipt-breakdown-grid">
                    {group.members.map((m) => {
                      const share = allocation.byUser[m.id] ?? {
                        subtotalMinor: 0,
                        taxMinor: 0,
                        tipMinor: 0,
                        propMinor: 0,
                        totalMinor: 0,
                      };
                      const propLabel =
                        share.taxMinor > 0
                          ? ` + ${formatMinor(share.taxMinor, groupCurrency)} tax`
                          : share.tipMinor > 0
                            ? ` + ${formatMinor(share.tipMinor, groupCurrency)} tip`
                            : share.propMinor > 0
                              ? ` + ${formatMinor(share.propMinor, groupCurrency)} tax/tip/fees`
                              : share.propMinor < 0
                                ? ` - ${formatMinor(-share.propMinor, groupCurrency)} discount`
                                : '';
                      return (
                        <div key={m.id} className="receipt-breakdown-row">
                          <span>
                            <strong>{m.name}</strong>{' '}
                            <span className="hint">
                              ({formatMinor(share.subtotalMinor, groupCurrency)}
                              {propLabel})
                            </span>
                          </span>
                          <strong className="mono">{formatMinor(share.totalMinor, groupCurrency)}</strong>
                        </div>
                      );
                    })}
                  </div>
                </div>
              ) : null}
            </>
          ) : (
            <div className="receipt-stored-items">
              <div className="receipt-items-header">
                <div>
                  <h2 className="history-heading" style={{ margin: 0 }}>
                    Stored Line Items ({items.length})
                  </h2>
                  <p className="hint" style={{ margin: '0.15rem 0 0' }}>
                    Saved for visibility and single-item refunds — totals split via{' '}
                    {splitModeLabel(splitDraft.mode)} above. Switch to Itemized to assign items per person.
                  </p>
                </div>
                <div className="flex-wrap">
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={scanning || saving}
                    onClick={addBlankItem}
                  >
                    + Add Line Item
                  </button>
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={scanning || saving}
                    onClick={addBlankProportionalItem}
                  >
                    + Add Discount / Fee
                  </button>
                </div>
              </div>
              {autoSwitchNote && (
                <div className="hint" role="status" aria-live="polite">
                  {autoSwitchNote}
                </div>
              )}

              {items.length > 0 && (
                <div className="split-grid">
                  {items.map((row, idx) => {
                    const itemLabel = row.name.trim() || `Item ${idx + 1}`;
                    const isProp = row.allocationMode === 'proportional';
                    const parsedRowMinor = isProp
                      ? parseSignedDecimalToMinor(row.dollars, groupCurrency)
                      : null;
                    const isNegProp = isProp && parsedRowMinor !== null && parsedRowMinor < 0;
                    const parentLabel = category || scan?.suggested_category || 'Other';
                    return (
                      <fieldset key={row.key} className="itemized-row-card fieldset-plain">
                        <legend className="visually-hidden">
                          {itemLabel} details and options
                        </legend>
                        <div className="itemized-row-top">
                          <input
                            type="text"
                            name={`item_name_${idx}`}
                            className="input input-compact"
                            placeholder="Item name"
                            aria-label={`Item ${idx + 1} name`}
                            disabled={saving || scanning}
                            value={row.name}
                            onChange={(e) =>
                              setItems((prev) =>
                                prev.map((r) =>
                                  r.key === row.key ? { ...r, name: e.target.value } : r,
                                ),
                              )
                            }
                          />
                          <input
                            type="text"
                            name={`item_price_${idx}`}
                            inputMode="text"
                            className="input input-compact mono tabular"
                            placeholder={isProp ? `± Price ${curSym}` : `Price ${curSym}`}
                            aria-label={`${itemLabel} line total`}
                            disabled={saving || scanning}
                            value={row.dollars}
                            onChange={(e) => {
                              const updated = applyItemAmountInputChange(
                                row,
                                e.target.value,
                                groupCurrency,
                              );
                              if (
                                row.allocationMode !== 'proportional' &&
                                updated.allocationMode === 'proportional'
                              ) {
                                setAutoSwitchNote(
                                  `Switched "${itemLabel}" to Proportional and cleared its category.`,
                                );
                              }
                              setItems((prev) =>
                                prev.map((r) => (r.key === row.key ? updated : r)),
                              );
                            }}
                          />
                          <input
                            type="number"
                            name={`item_qty_${idx}`}
                            step="1"
                            min="1"
                            className="input input-compact mono tabular"
                            placeholder="Qty"
                            aria-label={`${itemLabel} quantity`}
                            disabled={saving || scanning}
                            value={row.quantity}
                            onChange={(e) =>
                              setItems((prev) =>
                                prev.map((r) =>
                                  r.key === row.key ? { ...r, quantity: e.target.value } : r,
                                ),
                              )
                            }
                          />
                          <button
                            type="button"
                            className="btn btn-sm btn-ghost"
                            aria-label={`Remove ${itemLabel}`}
                            disabled={saving || scanning}
                            onClick={() =>
                              setItems((prev) => prev.filter((r) => r.key !== row.key))
                            }
                          >
                            ×
                          </button>
                        </div>
                        <div className="itemized-row-footer">
                          <div className="checkbox-row">
                            <select
                              className="input input-compact item-allocation-select"
                              aria-label={`Allocation mode for ${itemLabel}`}
                              disabled={saving || scanning}
                              value={isProp ? 'proportional' : 'assigned'}
                              onChange={(e) => {
                                const nextMode =
                                  e.target.value === 'proportional' ? 'proportional' : 'assigned';
                                setAutoSwitchNote('');
                                setItems((prev) =>
                                  prev.map((r) => {
                                    if (r.key !== row.key) {
                                      return r;
                                    }
                                    const parsedRow = parseSignedDecimalToMinor(
                                      r.dollars,
                                      groupCurrency,
                                    );
                                    const nextCat =
                                      nextMode === 'proportional' &&
                                      parsedRow !== null &&
                                      parsedRow < 0
                                        ? ''
                                        : nextMode === 'assigned' &&
                                            r.category.trim().toLowerCase() ===
                                              parentLabel.toLowerCase()
                                          ? ''
                                          : r.category;
                                    return {
                                      ...r,
                                      allocationMode: nextMode,
                                      category: nextCat,
                                      assignedUserIds: [],
                                    };
                                  }),
                                );
                              }}
                            >
                              <option value="assigned">Item</option>
                              <option value="proportional">Proportional</option>
                            </select>
                            {isProp && (
                              <span className="hint">Discount or fee</span>
                            )}
                          </div>
                          {group.categories.length > 0 && (
                            <select
                              className="input input-compact item-category-select"
                              aria-label={`Category for ${itemLabel}`}
                              disabled={saving || scanning || isNegProp}
                              value={isNegProp ? '' : row.category}
                              onChange={(e) =>
                                setItems((prev) =>
                                  prev.map((r) =>
                                    r.key === row.key ? { ...r, category: e.target.value } : r,
                                  ),
                                )
                              }
                            >
                              <option value="">
                                {isProp
                                  ? 'Spread proportionally'
                                  : `Same as receipt (${parentLabel})`}
                              </option>
                              {!isNegProp &&
                                group.categories
                                  .filter(
                                    (c) => isProp || c.toLowerCase() !== parentLabel.toLowerCase(),
                                  )
                                  .map((cat) => (
                                    <option key={cat} value={cat}>
                                      {resolveCategoryIcon(cat, group.category_icons)} {cat}
                                    </option>
                                  ))}
                            </select>
                          )}
                        </div>
                      </fieldset>
                    );
                  })}
                </div>
              )}

              {(() => {
                const mixed = computeDraftCategoryBreakdown(
                  parsedItems,
                  parsedTaxMinor ?? 0,
                  parsedTipMinor ?? 0,
                  category || scan?.suggested_category || 'Other',
                );
                if (mixed.length <= 1) {
                  return null;
                }
                return (
                  <div className="mixed-category-summary hint tabular" aria-live="polite">
                    <strong>{mixed.length} categories:</strong>{' '}
                    {mixed
                      .map(
                        (sl) =>
                          `${resolveCategoryIcon(sl.category, group.category_icons)} ${sl.category} ${formatMinor(sl.amount_minor, groupCurrency)}`,
                      )
                      .join(', ')}
                  </div>
                );
              })()}

              {(items.length > 0 ||
                parsedTaxMinor === null ||
                parsedTipMinor === null ||
                parsedTaxMinor > 0 ||
                parsedTipMinor > 0) && (
                <div className="form-row-2">
                  <div className="field">
                    <label htmlFor={`${idPrefix}-tax`}>Tax ({curSym})</label>
                    <input
                      id={`${idPrefix}-tax`}
                      name="tax"
                      type="number"
                      inputMode={curInputMode}
                      step={curStep}
                      min="0"
                      className="input mono tabular"
                      disabled={saving || scanning}
                      value={taxDollars}
                      onChange={(e) => setTaxDollars(e.target.value)}
                    />
                  </div>

                  <div className="field">
                    <label htmlFor={`${idPrefix}-tip`}>Tip ({curSym})</label>
                    <input
                      id={`${idPrefix}-tip`}
                      name="tip"
                      type="number"
                      inputMode={curInputMode}
                      step={curStep}
                      min="0"
                      className="input mono tabular"
                      disabled={saving || scanning}
                      value={tipDollars}
                      onChange={(e) => setTipDollars(e.target.value)}
                    />
                  </div>
                </div>
              )}

              {itemValidationError ? (
                <div className="alert alert-danger" role="alert">
                  {itemValidationError}
                </div>
              ) : parsedTaxMinor === null || parsedTipMinor === null ? (
                <div className="alert alert-danger" role="alert">
                  Tax and tip must be valid non-negative amounts.
                </div>
              ) : null}
            </div>
          )}
        </div>
      </div>

      <DuplicateWarningBanner
        matches={dupCheck.matches}
        currency={groupCurrency}
        confirmLabel="Save Anyway"
        blockedOnSubmit={dupCheck.blockedOnSubmit}
        onReplace={(match) => void handleRequestReplace(match)}
        replacingId={replacingId}
        disabled={saving || scanning}
      />

      <div className="form-actions">
        {isQueueActive ? (
          <>
            <button type="button" className="btn" disabled={saving} onClick={onRequestClose}>
              Cancel Queue
            </button>
            <button
              type="button"
              className="btn"
              disabled={saving || scanning || replacingId !== null}
              onClick={() => advanceQueue('skipped')}
            >
              Skip
            </button>
          </>
        ) : (
          <button type="button" className="btn" disabled={saving} onClick={onRequestClose}>
            Cancel
          </button>
        )}
        <button
          type="submit"
          className="btn btn-primary"
          disabled={saving || scanning || replacingId !== null}
        >
          {saving
            ? dupCheck.checking
              ? 'Checking…'
              : 'Saving…'
            : dupCheck.hasMatches
              ? 'Save Anyway'
              : isQueueActive && queueIndex + 1 < totalQueueLen
                ? effectiveTotalMinor
                  ? `Save & Next (${formatMinor(effectiveTotalMinor, groupCurrency)})`
                  : 'Save & Next'
                : effectiveTotalMinor
                  ? `Save Expense (${formatMinor(effectiveTotalMinor, groupCurrency)})`
                  : 'Save Expense'}
        </button>
      </div>
    </form>
  );
}
