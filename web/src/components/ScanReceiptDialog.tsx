import { useEffect, useId, useRef, useState, type DragEvent, type FormEvent } from 'react';
import {
  api,
  type DuplicateMatchDTO,
  type EditPreviewResponse,
  type ExpenseDetailDTO,
  type ExpenseEditFields,
  type GroupDetailDTO,
  type ReceiptConfigDTO,
  type ScanReceiptResponse,
} from '../api/client';
import { todayPlainDate } from '../lib/dates';
import { formatExpenseTitle } from '../lib/expenseLabel';
import {
  centsToInputValue,
  computeItemizedAllocationBigInt,
  formatCents,
  parseDollarsToCents,
  receiptPreviewUrl,
} from '../lib/money';
import {
  DuplicateWarningBanner,
  ReplaceExpenseConfirmPanel,
  useDuplicateCheck,
  type ReplacePreviewValues,
} from './DuplicateWarningBanner';
import {
  compileMetadataDraft,
  MetadataPairsEditor,
  type MetadataPairRow,
} from './MetadataPairsEditor';
import { ModalDialog } from './ModalDialog';
import {
  compileSplitDraft,
  createInitialSplitDraft,
  SplitEditor,
  type SplitDraftState,
  type SplitMode,
} from './SplitEditor';
import { parseTagsText, TagsAutocompleteInput } from './TagsAutocompleteInput';

interface ScanReceiptDialogProps {
  open: boolean;
  onClose: () => void;
  group: GroupDetailDTO;
  currentUserId: string;
  suggestedTags?: string[];
  suggestedMetadataKeys?: string[];
  onCreated: () => void;
}

interface DraftReceiptItem {
  key: string;
  name: string;
  dollars: string;
  quantity: string;
  assignedUserIds: string[];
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
  }
}

export function ScanReceiptDialog({
  open,
  onClose,
  group,
  currentUserId,
  suggestedTags = [],
  suggestedMetadataKeys = [],
  onCreated,
}: ScanReceiptDialogProps) {
  const [isDirty, setIsDirty] = useState(false);
  const [isSaving, setIsSaving] = useState(false);
  const [confirmDiscard, setConfirmDiscard] = useState(false);

  useEffect(() => {
    if (!open) {
      setIsDirty(false);
      setIsSaving(false);
      setConfirmDiscard(false);
    }
  }, [open, group.id]);

  return (
    <ModalDialog
      open={open}
      onClose={() => {
        if (!isSaving) {
          onClose();
        }
      }}
      dirty={isDirty || isSaving}
      onCloseRequest={() => {
        if (!isSaving) {
          setConfirmDiscard(true);
        }
      }}
      title="Scan Receipt"
      subtitle="Attach a receipt photo, optionally parse line items with Gemini, and split by your group default or itemized"
      xl
    >
      <ScanReceiptFlow
        key={group.id}
        group={group}
        currentUserId={currentUserId}
        suggestedTags={suggestedTags}
        suggestedMetadataKeys={suggestedMetadataKeys}
        confirmDiscard={confirmDiscard}
        onKeepEditing={() => setConfirmDiscard(false)}
        onRequestClose={() => {
          if (isSaving) {
            return;
          }
          if (isDirty) {
            setConfirmDiscard(true);
          } else {
            onClose();
          }
        }}
        onDiscard={() => {
          if (!isSaving) {
            onClose();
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
  currentUserId,
  suggestedTags,
  suggestedMetadataKeys,
  confirmDiscard,
  onKeepEditing,
  onRequestClose,
  onDiscard,
  onDirtyChange,
  onSavingChange,
  onCreated,
}: {
  group: GroupDetailDTO;
  currentUserId: string;
  suggestedTags: string[];
  suggestedMetadataKeys: string[];
  confirmDiscard: boolean;
  onKeepEditing: () => void;
  onRequestClose: () => void;
  onDiscard: () => void;
  onDirtyChange: (dirty: boolean) => void;
  onSavingChange: (saving: boolean) => void;
  onCreated: () => void;
}) {
  const fileInputId = useId();
  const idPrefix = useId();
  const optInCheckboxId = useId();
  const optInHintId = useId();
  const replaceOptInHintId = useId();
  const discardMsgId = useId();
  const memberIds = group.members.map((m) => m.id);

  // Explicit per-upload opt-in matching PDF statement import privacy posture.
  const [allowGemini, setAllowGemini] = useState(false);
  const [receiptConfig, setReceiptConfig] = useState<ReceiptConfigDTO | null>(null);
  const [receiptConfigStatus, setReceiptConfigStatus] = useState<'loading' | 'ready' | 'error'>('loading');

  const [scanning, setScanning] = useState(false);
  const [scanError, setScanError] = useState('');
  const [isDragOver, setIsDragOver] = useState(false);
  const [scan, setScan] = useState<ScanReceiptResponse | null>(null);
  const [previewFailed, setPreviewFailed] = useState(false);

  const [payee, setPayee] = useState('');
  const [description, setDescription] = useState('');
  const [expenseDate, setExpenseDate] = useState(() => todayPlainDate());
  const [amountDollars, setAmountDollars] = useState('');
  const [icon, setIcon] = useState('');
  const [category, setCategory] = useState('');
  const [tagsText, setTagsText] = useState('');
  const [metadataPairs, setMetadataPairs] = useState<MetadataPairRow[]>([]);
  const [paidBy, setPaidBy] = useState(currentUserId);
  const [splitDraft, setSplitDraft] = useState<SplitDraftState>(() =>
    buildGroupDefaultSplitDraft(group),
  );
  const [taxDollars, setTaxDollars] = useState('0.00');
  const [tipDollars, setTipDollars] = useState('0.00');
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

  useEffect(() => {
    onDirtyChange(scan !== null);
  }, [scan, onDirtyChange]);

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
    setAllowGemini(false);
    setPreviewFailed(false);
    setPaidBy(currentUserId);
    // Always default to the group's default split mode while keeping extracted line items stored.
    setSplitDraft(buildGroupDefaultSplitDraft(group));
    setSubmitError('');

    if (res.parser_mode === 'attach_only') {
      setPayee('');
      setDescription('');
      setExpenseDate(todayPlainDate());
      setAmountDollars('');
      setIcon('🧾');
      setCategory('');
      setTagsText('');
      setTaxDollars('0.00');
      setTipDollars('0.00');
      setItems([]);
      return;
    }

    setPayee(res.suggested_payee || res.merchant || 'Receipt');
    setDescription(res.suggested_description || '');
    setExpenseDate(res.date || todayPlainDate());
    setIcon(res.icon || '🧾');
    const suggested = res.suggested_category?.trim() ?? '';
    const matchedCat = suggested
      ? group.categories.find((c) => c.toLowerCase() === suggested.toLowerCase()) ?? ''
      : '';
    setCategory(matchedCat);
    setTagsText(res.suggested_tags.join(', '));
    setTaxDollars(centsToInputValue(res.tax_cents));
    setTipDollars(centsToInputValue(res.tip_cents));

    const itemSum = res.items.reduce((acc, it) => acc + it.amount_cents, 0);
    const initialTotal =
      res.total_cents > 0 ? res.total_cents : itemSum + res.tax_cents + res.tip_cents;
    setAmountDollars(initialTotal > 0 ? centsToInputValue(initialTotal) : '');

    setItems(
      res.items.map((it) => ({
        key: makeItemKey(),
        name: it.name,
        dollars: centsToInputValue(it.amount_cents),
        quantity: String(it.quantity || 1),
        assignedUserIds: memberIds.slice(),
      })),
    );
  };

  const handleFileSelected = async (file: File | null | undefined) => {
    if (!file || scanningRef.current || savingRef.current) {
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
      const res = await api.scanReceipt(targetGroupId, file, {
        allowGemini,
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
        err instanceof Error ? err.message : 'Failed to upload receipt photo.',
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
    const file = e.dataTransfer.files?.[0];
    if (file) {
      void handleFileSelected(file);
    }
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
        },
      ]);
    }
    if (next.mode !== 'itemized' && splitDraft.mode === 'itemized' && !amountDollars.trim()) {
      const subtotal = items.reduce((sum, row) => {
        const c = parseDollarsToCents(row.dollars);
        return sum + (c ?? 0);
      }, 0);
      const t1 = parseDollarsToCents(taxDollars.trim() || '0') ?? 0;
      const t2 = parseDollarsToCents(tipDollars.trim() || '0') ?? 0;
      if (subtotal + t1 + t2 > 0) {
        setAmountDollars(centsToInputValue(subtotal + t1 + t2));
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
      },
    ]);
  };

  const isItemizedMode = splitDraft.mode === 'itemized';
  const parsedTaxCents = parseDollarsToCents(taxDollars.trim() || '0');
  const parsedTipCents = parseDollarsToCents(tipDollars.trim() || '0');
  const parsedAmountCents = parseDollarsToCents(amountDollars.trim());

  // Validate line items (assigners required only in itemized mode; optional empty list in non-itemized modes).
  let itemValidationError = '';
  const parsedItems: Array<{
    name: string;
    amountCents: number;
    quantity: number;
    assignedUserIds: string[];
  }> = [];

  if (scan) {
    if (isItemizedMode && items.length === 0) {
      itemValidationError = 'Add at least one line item.';
    }
    for (const row of items) {
      if (itemValidationError) {
        break;
      }
      const name = row.name.trim();
      if (!name) {
        itemValidationError = 'Every line item needs a name.';
        break;
      }
      const cents = parseDollarsToCents(row.dollars);
      if (cents === null || cents < 0) {
        itemValidationError = `Enter a valid non-negative price for "${name}".`;
        break;
      }
      const qtyRaw = row.quantity.trim();
      if (!/^\d+$/.test(qtyRaw) || Number.parseInt(qtyRaw, 10) < 1) {
        itemValidationError = `Quantity for "${name}" must be at least 1.`;
        break;
      }
      if (isItemizedMode && row.assignedUserIds.length === 0) {
        itemValidationError = `Tap at least one person for "${name}".`;
        break;
      }
      parsedItems.push({
        name,
        amountCents: cents,
        quantity: Number.parseInt(qtyRaw, 10),
        assignedUserIds: isItemizedMode ? row.assignedUserIds : [],
      });
    }
  }

  let validationError = itemValidationError;
  if (scan && !validationError && (parsedTaxCents === null || parsedTipCents === null)) {
    validationError = 'Tax and tip must be valid non-negative dollar amounts.';
  }

  let allocation = null as ReturnType<typeof computeItemizedAllocationBigInt> | null;
  if (
    scan &&
    isItemizedMode &&
    !validationError &&
    parsedTaxCents !== null &&
    parsedTipCents !== null
  ) {
    try {
      allocation = computeItemizedAllocationBigInt(
        memberIds,
        parsedItems,
        parsedTaxCents,
        parsedTipCents,
      );
    } catch (err) {
      validationError =
        err instanceof Error ? err.message : 'Invalid itemized allocation.';
    }
  }

  if (scan && isItemizedMode && !validationError && allocation && allocation.grandTotalCents <= 0) {
    validationError = 'Receipt total must be greater than $0.00.';
  }

  const compiledNonItemized =
    scan && !isItemizedMode
      ? compileSplitDraft(splitDraft, group.members, parsedAmountCents)
      : null;

  if (scan && !isItemizedMode && !validationError) {
    if (parsedAmountCents === null || parsedAmountCents <= 0) {
      validationError = 'Enter a total amount greater than $0.00.';
    } else if (compiledNonItemized?.error) {
      validationError = compiledNonItemized.error;
    }
  }

  const effectiveTotalCents = isItemizedMode
    ? (allocation?.grandTotalCents ?? null)
    : parsedAmountCents !== null && parsedAmountCents > 0
      ? parsedAmountCents
      : null;

  const printedTotalCents = scan?.total_cents ?? 0;
  const itemsComputedTotal =
    !itemValidationError && parsedTaxCents !== null && parsedTipCents !== null && parsedItems.length > 0
      ? parsedItems.reduce((acc, it) => acc + it.amountCents, 0) + parsedTaxCents + parsedTipCents
      : null;
  const mismatchDiffCents =
    scan && scan.parser_mode !== 'attach_only' && printedTotalCents > 0
      ? isItemizedMode && allocation
        ? printedTotalCents - allocation.grandTotalCents
        : itemsComputedTotal !== null
          ? printedTotalCents - itemsComputedTotal
          : 0
      : 0;

  const extraWarnings = (scan?.warnings ?? []).filter(
    (w) =>
      !(
        scan?.parser_mode === 'mock' &&
        w.toLowerCase().includes('mock mode')
      ) && !w.toLowerCase().includes('differ from printed total'),
  );

  const safePreviewSrc =
    scan && scan.preview_url.startsWith('/api/attachments/')
      ? scan.preview_url
      : receiptPreviewUrl(scan?.receipt_uri);

  const dupCheck = useDuplicateCheck({
    groupId: group.id,
    payee,
    description,
    expenseDate,
    amountCents: effectiveTotalCents,
    enabled: scan !== null && !validationError,
  });

  const buildExpenseSplitPayload = () => {
    if (isItemizedMode) {
      if (!allocation || parsedTaxCents === null || parsedTipCents === null) {
        return null;
      }
      return {
        split_mode: 'itemized' as const,
        amount_cents: allocation.grandTotalCents,
        tax_cents: parsedTaxCents,
        tip_cents: parsedTipCents,
        items: parsedItems.map((it) => ({
          name: it.name,
          amount_cents: it.amountCents,
          quantity: it.quantity,
          assigned_user_ids: it.assignedUserIds,
        })),
      };
    }
    if (
      !compiledNonItemized?.payload ||
      parsedAmountCents === null ||
      parsedAmountCents <= 0 ||
      parsedTaxCents === null ||
      parsedTipCents === null
    ) {
      return null;
    }
    return {
      ...compiledNonItemized.payload,
      amount_cents: parsedAmountCents,
      tax_cents: parsedTaxCents,
      tip_cents: parsedTipCents,
      items: parsedItems.map((it) => ({
        name: it.name,
        amount_cents: it.amountCents,
        quantity: it.quantity,
        assigned_user_ids: [],
      })),
    };
  };

  const handleSave = async (e: FormEvent) => {
    e.preventDefault();
    if (!scan || scanningRef.current || savingRef.current || replacingRef.current) {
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
        ...splitPayload,
      });
      if (
        activeGroupIdRef.current !== targetGroupId ||
        switchSeqRef.current !== seq
      ) {
        return;
      }
      onDirtyChange(false);
      onCreated();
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
    if (validationError || !splitPayload || effectiveTotalCents === null) {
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
      if (
        !isItemizedMode &&
        scan.parser_mode === 'attach_only' &&
        parsedItems.length === 0 &&
        parsedTaxCents === 0 &&
        parsedTipCents === 0
      ) {
        delete patchBody.items;
        delete patchBody.tax_cents;
        delete patchBody.tip_cents;
      }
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
      }

      const paidByName =
        group.members.find((m) => m.id === paidBy)?.name ?? match.paid_by_name;
      const incoming: ReplacePreviewValues = {
        payee: patchBody.payee ?? existing.payee,
        description: patchBody.description ?? existing.description,
        expenseDate,
        amountCents: effectiveTotalCents,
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
      } else {
        delete payload.receipt_uri;
      }
      await api.updateExpense(targetGroupId, replaceState.existing.id, payload);
      if (activeGroupIdRef.current !== targetGroupId || switchSeqRef.current !== seq) {
        return;
      }
      onDirtyChange(false);
      onSavingChange(false);
      onCreated();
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

  const serverStatusText =
    receiptConfigStatus === 'loading'
      ? 'Checking server Gemini configuration…'
      : receiptConfigStatus === 'error'
        ? 'Could not verify whether Gemini is configured on the server.'
        : receiptConfig?.gemini_configured
          ? `Server Gemini configured (${receiptConfig.gemini_model}).`
          : 'Server running in offline mock mode (GEMINI_API_KEY not configured).';

  const optInSubtitle = allowGemini
    ? receiptConfigStatus === 'loading'
      ? 'Checking server Gemini configuration… Enabling this may send your photo to Google Gemini or run offline mock mode.'
      : receiptConfigStatus === 'error'
        ? 'Could not verify whether Gemini is configured — enabling this may send your photo to Google Gemini or run offline mock mode.'
        : receiptConfig?.gemini_configured
          ? `Sends this photo to Google Gemini (${receiptConfig.gemini_model}) to extract payee, date, line items, tax, tip, and tags.`
          : 'Offline mock mode: returns sample extracted line items for review with no external API call.'
    : `Attach photo only — no AI parsing runs and you enter details manually. ${serverStatusText}`;

  const replaceOptInHint = allowGemini
    ? receiptConfigStatus === 'ready' && receiptConfig && !receiptConfig.gemini_configured
      ? 'Offline mock mode on next Replace upload (no external API call).'
      : receiptConfigStatus === 'ready' && receiptConfig?.gemini_configured
        ? `Next Replace sends photo to Google Gemini (${receiptConfig.gemini_model}).`
        : 'Could not verify Gemini status — next Replace may send photo to Google Gemini or run offline mock mode.'
    : `Next Replace attaches photo only. ${serverStatusText}`;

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
                onClick={onDiscard}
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
    return (
      <div className="form-stack">
        {scanError && (
          <div className="alert alert-danger" role="alert">
            {scanError}
          </div>
        )}

        <div className="receipt-optin-card">
          <label htmlFor={optInCheckboxId} className="receipt-optin-toggle">
            <input
              id={optInCheckboxId}
              name="allow_gemini"
              type="checkbox"
              checked={allowGemini}
              disabled={scanning}
              aria-describedby={optInHintId}
              onChange={(e) => setAllowGemini(e.target.checked)}
            />
            <span>Parse receipt with Gemini</span>
          </label>
          <p id={optInHintId} className="hint" style={{ margin: 0 }}>
            {optInSubtitle}
          </p>
        </div>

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
            Drop a receipt photo here, or choose a file
          </p>
          <p className="hint" style={{ margin: 0 }}>
            JPEG, PNG, or WebP up to 10 MiB. On mobile, opens your camera directly.
          </p>
          <input
            ref={fileInputRef}
            id={fileInputId}
            name="receipt"
            type="file"
            accept="image/jpeg,image/png,image/webp"
            capture="environment"
            className="sr-only-file-input"
            disabled={scanning}
            data-initial-focus="true"
            onChange={(e) => void handleFileSelected(e.target.files?.[0])}
          />
          <label htmlFor={fileInputId} className="btn btn-primary">
            {scanning
              ? allowGemini
                ? 'Scanning Receipt…'
                : 'Uploading Photo…'
              : allowGemini
                ? 'Choose & Parse Receipt'
                : 'Attach Receipt Photo'}
          </label>
        </div>

        {scanning && (
          <div className="alert" role="status" aria-live="polite">
            {allowGemini
              ? 'Uploading image and extracting line items…'
              : 'Uploading receipt photo…'}
          </div>
        )}

        <div className="form-actions">
          <button type="button" className="btn" onClick={onRequestClose}>
            Cancel
          </button>
        </div>
      </div>
    );
  }

  return (
    <form className="form-stack" onSubmit={handleSave}>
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
              onClick={onDiscard}
            >
              Discard receipt
            </button>
          </div>
        </div>
      )}

      {scan.parser_mode === 'attach_only' && (
        <div className="alert" role="status">
          <strong>Photo attached:</strong> Enter details manually below. Line items are optional and can be added for reference or single-item refunds.
        </div>
      )}

      {scan.parser_mode === 'mock' && (
        <div className="alert alert-warn" role="status">
          <strong>Mock mode:</strong>{' '}
          {(
            scan.warnings.find((w) => w.toLowerCase().includes('mock')) ??
            'GEMINI_API_KEY is not configured — showing sample extracted receipt items. Review and edit before saving.'
          ).replace(/^mock mode:\s*/i, '')}
        </div>
      )}

      {mismatchDiffCents !== 0 && (
        <div className="alert alert-warn" role="status">
          <strong>Total mismatch:</strong> Items + tax + tip (
          <span className="mono tabular">
            {formatCents(
              isItemizedMode && allocation
                ? allocation.grandTotalCents
                : (itemsComputedTotal ?? 0),
            )}
          </span>
          ) differ from printed total (
          <span className="mono tabular">{formatCents(printedTotalCents)}</span>) by{' '}
          <strong className="mono tabular">
            {formatCents(Math.abs(mismatchDiffCents))}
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
              Receipt Photo
            </span>
            <input
              ref={fileInputRef}
              id={fileInputId}
              name="receipt"
              type="file"
              accept="image/jpeg,image/png,image/webp"
              capture="environment"
              className="sr-only-file-input"
              disabled={scanning || saving}
              onChange={(e) => void handleFileSelected(e.target.files?.[0])}
            />
            <label htmlFor={fileInputId} className="btn btn-sm">
              {scanning ? 'Uploading…' : 'Replace'}
            </label>
          </div>
          <label className="receipt-inline-optin">
            <input
              type="checkbox"
              name="allow_gemini_replace"
              checked={allowGemini}
              disabled={scanning || saving}
              aria-describedby={replaceOptInHintId}
              onChange={(e) => setAllowGemini(e.target.checked)}
            />
            <span>Parse receipt with Gemini</span>
          </label>
          <p id={replaceOptInHintId} className="hint" style={{ margin: 0 }}>
            {replaceOptInHint}
          </p>
          {previewFailed || !safePreviewSrc ? (
            <div className="receipt-preview-fallback hint">
              Preview unavailable — receipt is still attached ({scan.attachment_id}).
            </div>
          ) : (
            <img
              src={safePreviewSrc}
              alt={`Uploaded receipt for ${formatExpenseTitle(payee, description) || scan.merchant || 'receipt'}`}
              className="receipt-preview-img"
              onError={() => setPreviewFailed(true)}
            />
          )}
          {printedTotalCents > 0 && (
            <div className="receipt-printed-meta tabular">
              <span>Printed total</span>
              <strong className="mono">{formatCents(printedTotalCents)}</strong>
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
                <label htmlFor={`${idPrefix}-amount`}>Total Amount ($)</label>
                <input
                  id={`${idPrefix}-amount`}
                  name="amount"
                  type="number"
                  step="0.01"
                  min="0.01"
                  className="input mono tabular"
                  required
                  disabled={saving || scanning}
                  placeholder="0.00"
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
                onChange={(e) => setCategory(e.target.value)}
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
            amountCents={parsedAmountCents}
            idPrefix={`${idPrefix}-split`}
            hideItemizedBody
          />

          {isItemizedMode ? (
            <>
              <div className="receipt-items-header">
                <h2 className="history-heading" style={{ margin: 0 }}>
                  Extracted Line Items ({items.length})
                </h2>
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={scanning || saving}
                  onClick={addBlankItem}
                >
                  + Add Item
                </button>
              </div>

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
                        <input
                          type="number"
                          name={`item_price_${idx}`}
                          step="0.01"
                          min="0"
                          className="input input-compact mono tabular"
                          placeholder="Price $"
                          aria-label={`${itemLabel} line total dollars`}
                          disabled={saving || scanning}
                          value={row.dollars}
                          onChange={(e) =>
                            setItems((prev) =>
                              prev.map((r) =>
                                r.key === row.key ? { ...r, dollars: e.target.value } : r,
                              ),
                            )
                          }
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
                          disabled={items.length === 1 || saving || scanning}
                          onClick={() =>
                            setItems((prev) => prev.filter((r) => r.key !== row.key))
                          }
                        >
                          ×
                        </button>
                      </div>

                      <div className="receipt-chip-row" role="group" aria-label={`Assign ${itemLabel}`}>
                        <span className="hint" aria-hidden="true">
                          Split:
                        </span>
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
                      </div>
                    </fieldset>
                  );
                })}
              </div>

              <div className="form-row-2">
                <div className="field">
                  <label htmlFor={`${idPrefix}-tax`}>Tax ($)</label>
                  <input
                    id={`${idPrefix}-tax`}
                    name="tax"
                    type="number"
                    step="0.01"
                    min="0"
                    className="input mono tabular"
                    disabled={saving || scanning}
                    value={taxDollars}
                    onChange={(e) => setTaxDollars(e.target.value)}
                  />
                </div>

                <div className="field">
                  <label htmlFor={`${idPrefix}-tip`}>Tip ($)</label>
                  <input
                    id={`${idPrefix}-tip`}
                    name="tip"
                    type="number"
                    step="0.01"
                    min="0"
                    className="input mono tabular"
                    disabled={saving || scanning}
                    value={tipDollars}
                    onChange={(e) => setTipDollars(e.target.value)}
                  />
                </div>
              </div>

              {validationError ? (
                <div className="alert alert-danger" role="alert">
                  {validationError}
                </div>
              ) : allocation ? (
                <div className="split-summary-box receipt-breakdown-box tabular" aria-live="polite">
                  <div className="flex-between">
                    <strong>Proportional Breakdown</strong>
                    <strong className="mono">
                      Total: {formatCents(allocation.grandTotalCents)}
                    </strong>
                  </div>
                  <div className="receipt-breakdown-grid">
                    {group.members.map((m) => {
                      const share = allocation.byUser[m.id] ?? {
                        subtotalCents: 0,
                        taxCents: 0,
                        tipCents: 0,
                        totalCents: 0,
                      };
                      return (
                        <div key={m.id} className="receipt-breakdown-row">
                          <span>
                            <strong>{m.name}</strong>{' '}
                            <span className="hint">
                              ({formatCents(share.subtotalCents)}
                              {share.taxCents > 0 ? ` + ${formatCents(share.taxCents)} tax` : ''}
                              {share.tipCents > 0 ? ` + ${formatCents(share.tipCents)} tip` : ''})
                            </span>
                          </span>
                          <strong className="mono">{formatCents(share.totalCents)}</strong>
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
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={scanning || saving}
                  onClick={addBlankItem}
                >
                  + Add Item
                </button>
              </div>

              {items.length > 0 && (
                <div className="split-grid">
                  {items.map((row, idx) => {
                    const itemLabel = row.name.trim() || `Item ${idx + 1}`;
                    return (
                      <div key={row.key} className="itemized-row-card">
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
                            type="number"
                            name={`item_price_${idx}`}
                            step="0.01"
                            min="0"
                            className="input input-compact mono tabular"
                            placeholder="Price $"
                            aria-label={`${itemLabel} line total dollars`}
                            disabled={saving || scanning}
                            value={row.dollars}
                            onChange={(e) =>
                              setItems((prev) =>
                                prev.map((r) =>
                                  r.key === row.key ? { ...r, dollars: e.target.value } : r,
                                ),
                              )
                            }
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
                      </div>
                    );
                  })}
                </div>
              )}

              {(items.length > 0 ||
                parsedTaxCents === null ||
                parsedTipCents === null ||
                parsedTaxCents > 0 ||
                parsedTipCents > 0) && (
                <div className="form-row-2">
                  <div className="field">
                    <label htmlFor={`${idPrefix}-tax`}>Tax ($)</label>
                    <input
                      id={`${idPrefix}-tax`}
                      name="tax"
                      type="number"
                      step="0.01"
                      min="0"
                      className="input mono tabular"
                      disabled={saving || scanning}
                      value={taxDollars}
                      onChange={(e) => setTaxDollars(e.target.value)}
                    />
                  </div>

                  <div className="field">
                    <label htmlFor={`${idPrefix}-tip`}>Tip ($)</label>
                    <input
                      id={`${idPrefix}-tip`}
                      name="tip"
                      type="number"
                      step="0.01"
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
              ) : parsedTaxCents === null || parsedTipCents === null ? (
                <div className="alert alert-danger" role="alert">
                  Tax and tip must be valid non-negative dollar amounts.
                </div>
              ) : null}
            </div>
          )}
        </div>
      </div>

      <DuplicateWarningBanner
        matches={dupCheck.matches}
        confirmLabel="Save Anyway"
        blockedOnSubmit={dupCheck.blockedOnSubmit}
        onReplace={(match) => void handleRequestReplace(match)}
        replacingId={replacingId}
        disabled={saving || scanning}
      />

      <div className="form-actions">
        <button type="button" className="btn" disabled={saving} onClick={onRequestClose}>
          Cancel
        </button>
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
              : effectiveTotalCents
                ? `Save Expense (${formatCents(effectiveTotalCents)})`
                : 'Save Expense'}
        </button>
      </div>
    </form>
  );
}
