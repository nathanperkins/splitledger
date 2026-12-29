import { useEffect, useRef, useState, type FormEvent } from 'react';
import {
  api,
  ApiError,
  type EditPreviewResponse,
  type ExpenseDetailDTO,
  type ExpenseEditFields,
  type GroupDetailDTO,
  type GroupMemberDTO,
  type ReceiptAttachmentDTO,
  type RecurringRuleDTO,
} from '../../api/client';
import {
  convertMinorWithRate,
  currencyInputMode,
  currencyInputPlaceholder,
  currencyLabel,
  currencySymbol,
  formatForeignBadge,
  formatFxRateSummary,
  isSupportedCurrency,
  isValidPositiveDecimalRate,
  minorToInputValue,
  formatMinor,
  formatSignedMinor,
  normalizeCurrency,
  parseDecimalToMinor,
  receiptPreviewUrl,
  SUPPORTED_CURRENCIES,
  type SupportedCurrency,
} from '../../lib/money';
import { resolveCategoryIcon, resolveItemIcon } from '../../lib/categories';
import { formatDateWithYear, formatEventDateTime, formatShortDate } from '../../lib/dates';
import { buildExpenseDiffLines } from '../../lib/expenseDiff';
import { formatExpenseTitle, formatRefundTitle, splitExpenseDisplay } from '../../lib/expenseLabel';
import { AddRefundDialog } from './AddRefundDialog';
import { ConfirmDialog, DiscardChangesDialog } from '../ui/ConfirmDialog';
import { ConvertToRefundDialog } from './ConvertToRefundDialog';
import { CopyLinkButton } from '../ui/CopyLinkButton';
import { CreateRecurringDialog } from '../recurring/CreateRecurringDialog';
import { EmojiField } from '../ui/EmojiPicker';
import { EmojiReactions } from '../ui/EmojiReactions';
import { FxRateFields, useFxRate } from './FxRateFields';
import {
  compileMetadataDraft,
  createMetadataPairsFromRecord,
  MetadataPairsEditor,
  serializeMetadataPairs,
  type MetadataPairRow,
} from './MetadataPairsEditor';
import { UserAvatar } from '../ui/UserAvatar';
import { ModalDialog } from '../ui/ModalDialog';
import {
  buildSavedSplitDraft,
  compileSplitDraft,
  computeItemizedGrandTotalMinor,
  createInitialSplitDraft,
  serializeSplitDraft,
  SplitEditor,
  switchSplitDraftMode,
  type GroupDefaultSplitSpec,
  type SplitDraftState,
} from './SplitEditor';
import { parseTagsText, TagsAutocompleteInput } from './TagsAutocompleteInput';

interface ItemDetailViewProps {
  groupId: string;
  groupCurrency?: string;
  expenseId: string;
  focusRefundId?: string;
  members: GroupMemberDTO[];
  groupCategories: string[];
  groupCategoryIcons?: Record<string, string>;
  groupDefaultSplitMode?: GroupDetailDTO['default_split_mode'];
  groupDefaultSplitConfig?: GroupDetailDTO['default_split_config'];
  groupDefaultSplitLabel?: string;
  suggestedTags?: string[];
  suggestedMetadataKeys?: string[];
  recurringRules?: RecurringRuleDTO[];
  currentUserId: string;
  currentUserName: string;
  backLabel?: string;
  onBack: () => void;
  onDuplicate?: (expense: ExpenseDetailDTO) => void;
  onOpenRecurring?: (ruleId: string) => void;
  onConvertedToRefund?: (parentExpenseId: string, refundId?: string) => void;
  onMutated: () => void;
  refreshTick?: number;
  onEditingChange?: (editing: boolean) => void;
  offline?: boolean;
}

function buildEditPayload(
  payee: string,
  desc: string,
  expDate: string,
  paidBy: string,
  category: string,
  icon: string,
  tagsText: string,
  metadataPairs: MetadataPairRow[],
  draft: SplitDraftState,
  members: GroupMemberDTO[],
  amountDollars: string,
  inputCurrency: SupportedCurrency,
  groupCurrency: SupportedCurrency,
  manualRate: string,
  fetchedRateText: string | null,
  fetchError: string | null,
  originalDetail?: Pick<
    ExpenseDetailDTO,
    | 'amount_minor'
    | 'expense_date'
    | 'original_amount_minor'
    | 'original_currency'
    | 'fx_rate'
    | 'fx_rate_date'
    | 'fx_source'
    | 'items'
  > | null,
): { body?: ExpenseEditFields; error?: string } {
  const trimmedPayee = payee.trim();
  const trimmedDesc = desc.trim();
  if (!trimmedPayee && !trimmedDesc) {
    return { error: 'Enter a payee, a description, or both.' };
  }
  const compiledMeta = compileMetadataDraft(metadataPairs);
  if (compiledMeta.error) {
    return { error: compiledMeta.error };
  }

  const isForeign = inputCurrency !== groupCurrency;
  if (isForeign && draft.mode === 'itemized') {
    return {
      error: `Itemized mode is only available in the group's primary currency (${groupCurrency}).`,
    };
  }
  if (isForeign && draft.includeItems) {
    return {
      error: `Clear line items before switching to a foreign currency (line items are only supported in ${groupCurrency}).`,
    };
  }

  const rawAmountMinor =
    draft.mode === 'itemized' ? null : parseDecimalToMinor(amountDollars, inputCurrency);

  const trimmedManualRate = manualRate.trim();
  const hasManualRate = trimmedManualRate !== '';

  const origCurrency =
    originalDetail?.original_currency && originalDetail.original_amount_minor != null
      ? normalizeCurrency(originalDetail.original_currency)
      : null;
  const isUnchangedForeignTuple = Boolean(
    isForeign &&
      originalDetail &&
      origCurrency === inputCurrency &&
      rawAmountMinor !== null &&
      rawAmountMinor === originalDetail.original_amount_minor &&
      expDate === originalDetail.expense_date &&
      ((originalDetail.fx_source === 'manual' &&
        trimmedManualRate === (originalDetail.fx_rate ?? '').trim()) ||
        (originalDetail.fx_source !== 'manual' && !hasManualRate)),
  );
  const preserveManualDate = Boolean(
    isForeign &&
      hasManualRate &&
      originalDetail?.fx_source === 'manual' &&
      origCurrency === inputCurrency &&
      trimmedManualRate === (originalDetail.fx_rate ?? '').trim() &&
      expDate === originalDetail.expense_date &&
      originalDetail.fx_rate_date,
  );
  const metadataOnlyForeignEdit = Boolean(
    isUnchangedForeignTuple && !hasManualRate && !fetchedRateText && fetchError,
  );

  let canonicalAmountMinor = rawAmountMinor;
  if (isForeign) {
    if (rawAmountMinor === null || rawAmountMinor <= 0) {
      return { error: `Enter an amount greater than ${formatMinor(0, inputCurrency)}.` };
    }
    if (hasManualRate && !isValidPositiveDecimalRate(manualRate)) {
      return { error: 'Enter a valid positive decimal exchange rate.' };
    }
    if (metadataOnlyForeignEdit && originalDetail) {
      canonicalAmountMinor = originalDetail.amount_minor;
    } else {
      const activeRate = hasManualRate ? trimmedManualRate : fetchedRateText;
      if (!activeRate) {
        return {
          error: fetchError
            ? 'Exchange rate lookup failed — enter a manual rate override to continue.'
            : 'Waiting for exchange rate lookup. Please wait or enter a manual rate override.',
        };
      }
      const converted = convertMinorWithRate(
        rawAmountMinor,
        inputCurrency,
        groupCurrency,
        activeRate,
      );
      if (converted === null || converted <= 0) {
        return {
          error: `Converted amount rounds to ${formatMinor(0, groupCurrency)} and cannot be saved.`,
        };
      }
      canonicalAmountMinor = converted;
    }
  }

  const compiled = compileSplitDraft(
    draft,
    members,
    canonicalAmountMinor,
    groupCurrency,
    paidBy,
    { hadInitialItems: (originalDetail?.items?.length ?? 0) > 0 },
  );
  if (compiled.error || !compiled.payload) {
    return { error: compiled.error ?? 'Invalid split configuration.' };
  }

  const tags = parseTagsText(tagsText);

  return {
    body: {
      payee: trimmedPayee,
      description: trimmedDesc,
      expense_date: expDate,
      paid_by_user_id: paidBy,
      category: category || undefined,
      icon: icon.trim(),
      tags,
      metadata: compiledMeta.metadata ?? {},
      split_mode: compiled.payload.split_mode,
      // Always send currency explicitly when saving financial fields; only omit currency/amount_minor/fx_rate
      // for metadata-only edits on an existing foreign expense while provider FX lookup is unavailable.
      ...(metadataOnlyForeignEdit
        ? {}
        : {
            currency: inputCurrency,
            amount_minor: isForeign ? rawAmountMinor! : compiled.payload.amount_minor,
            ...(isForeign && hasManualRate
              ? {
                  fx_rate: trimmedManualRate,
                  fx_rate_date: preserveManualDate
                    ? originalDetail!.fx_rate_date!
                    : expDate,
                }
              : {}),
          }),
      participants: compiled.payload.participants,
      percents: compiled.payload.percents,
      exact_minor: compiled.payload.exact_minor,
      shares: compiled.payload.shares,
      items: compiled.payload.items,
      tax_minor: compiled.payload.tax_minor,
      tip_minor: compiled.payload.tip_minor,
    },
  };
}

function isPdfReceiptAtt(att: {
  content_type?: string;
  attachment_id?: string;
  receipt_uri?: string;
}): boolean {
  return (
    att.content_type === 'application/pdf' ||
    (att.attachment_id ?? '').toLowerCase().endsWith('.pdf') ||
    (att.receipt_uri ?? '').toLowerCase().endsWith('.pdf')
  );
}

function normalizeReceiptAttachments(detail: ExpenseDetailDTO): ReceiptAttachmentDTO[] {
  if (detail.receipt_attachments && detail.receipt_attachments.length > 0) {
    return detail.receipt_attachments;
  }
  const fallbackUrl = receiptPreviewUrl(detail.receipt_uri);
  if (detail.receipt_uri && fallbackUrl) {
    return [
      {
        attachment_id: detail.receipt_uri.split('/').pop() ?? detail.receipt_uri,
        receipt_uri: detail.receipt_uri,
        preview_url: fallbackUrl,
        content_type: detail.receipt_uri.toLowerCase().endsWith('.pdf')
          ? 'application/pdf'
          : 'image/jpeg',
        size_bytes: 0,
      },
    ];
  }
  return [];
}

function formatNameList(names: string[], max = 3): string {
  if (names.length <= max) {
    return names.join(', ');
  }
  return `${names.slice(0, max).join(', ')} +${names.length - max} more`;
}

function formatExpenseSettlementStatus(detail: ExpenseDetailDTO): string {
  if (detail.latest_snapshot) {
    return ` · Settled in ${detail.latest_snapshot.checkpoint_label} (${formatShortDate(
      detail.latest_snapshot.checkpoint_settled_date,
    )})`;
  }
  const settledNames = detail.settled_participant_names ?? [];
  const openNames = detail.open_participant_names ?? [];
  if (detail.caller_is_participant !== false) {
    if (detail.settlement_status === 'partially_settled' && settledNames.length > 0) {
      return ` · Open for you (settled for ${formatNameList(settledNames, 3)})`;
    }
    return ' · Open (unsettled)';
  }
  if (detail.settlement_status === 'settled') {
    return ' · Settled for all participants';
  }
  if (detail.settlement_status === 'partially_settled') {
    const parts: string[] = [];
    if (settledNames.length > 0) {
      parts.push(`settled: ${formatNameList(settledNames, 3)}`);
    }
    if (openNames.length > 0) {
      parts.push(`open: ${formatNameList(openNames, 3)}`);
    }
    return parts.length > 0
      ? ` · Partially settled (${parts.join('; ')})`
      : ' · Partially settled';
  }
  return ' · Open (unsettled)';
}

export function ItemDetailView({
  groupId,
  groupCurrency: groupCurrencyProp,
  expenseId,
  focusRefundId,
  members,
  groupCategories,
  groupCategoryIcons,
  groupDefaultSplitMode,
  groupDefaultSplitConfig,
  groupDefaultSplitLabel,
  suggestedTags = [],
  suggestedMetadataKeys = [],
  recurringRules = [],
  currentUserId,
  currentUserName,
  backLabel = 'Back to Ledger',
  onBack,
  onDuplicate,
  onOpenRecurring,
  onConvertedToRefund,
  onMutated,
  refreshTick = 0,
  onEditingChange,
  offline = false,
}: ItemDetailViewProps) {
  const [detail, setDetail] = useState<ExpenseDetailDTO | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [actionError, setActionError] = useState('');
  const detailLoadedRef = useRef(false);
  const isEditingRef = useRef(false);
  const onEditingChangeRef = useRef(onEditingChange);
  onEditingChangeRef.current = onEditingChange;

  const lastScrolledRefundRef = useRef<string | null>(null);

  useEffect(() => {
    if (!focusRefundId) {
      lastScrolledRefundRef.current = null;
      return;
    }
    if (!detail) {
      return;
    }
    const targetKey = `${detail.id}:${focusRefundId}`;
    if (lastScrolledRefundRef.current === targetKey) {
      return;
    }
    const exists = detail.refunds.some((r) => r.id === focusRefundId);
    if (!exists) {
      return;
    }
    const el = document.getElementById(`refund-${focusRefundId}`);
    if (!el) {
      return;
    }
    lastScrolledRefundRef.current = targetKey;
    const prefersReduced =
      typeof window !== 'undefined' &&
      window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
    el.scrollIntoView({ behavior: prefersReduced ? 'auto' : 'smooth', block: 'center' });
  }, [focusRefundId, detail]);

  const groupCurrency = normalizeCurrency(detail?.currency ?? groupCurrencyProp);

  // Read-only by default — intentional Edit mode toggled via Edit button.
  const [isEditing, setIsEditing] = useState(false);
  const [editPayee, setEditPayee] = useState('');
  const [editDesc, setEditDesc] = useState('');
  const [editMissingName, setEditMissingName] = useState(false);
  const editPayeeRef = useRef<HTMLInputElement>(null);
  const [editDate, setEditDate] = useState('');
  const [editCurrency, setEditCurrency] = useState<SupportedCurrency>(groupCurrency);
  const [editManualRate, setEditManualRate] = useState('');
  const [editDollars, setEditDollars] = useState('');
  const [editPaidBy, setEditPaidBy] = useState('');
  const [editCategory, setEditCategory] = useState('');
  const [editIcon, setEditIcon] = useState('');
  const [editTags, setEditTags] = useState('');
  const [editMetadataPairs, setEditMetadataPairs] = useState<MetadataPairRow[]>([]);
  const [editSplit, setEditSplit] = useState<SplitDraftState>(() =>
    createInitialSplitDraft(members, 'equal', { currency: groupCurrency }),
  );
  const [editInitialSnapshot, setEditInitialSnapshot] = useState('');
  const [pendingDiscardAction, setPendingDiscardAction] = useState<'cancel' | 'back' | null>(null);
  const [revertNotice, setRevertNotice] = useState('');
  const [preview, setPreview] = useState<EditPreviewResponse | null>(null);
  const [previewNote, setPreviewNote] = useState('');
  const [saving, setSaving] = useState(false);

  const editIsForeign = isEditing && editCurrency !== groupCurrency;
  const editFx = useFxRate(editCurrency, groupCurrency, editDate, editIsForeign);

  const [commentText, setCommentText] = useState('');
  const [postingComment, setPostingComment] = useState(false);
  const [mutatingDelete, setMutatingDelete] = useState(false);
  const mutatingDeleteRef = useRef(false);
  const [confirmDeleteExpenseOpen, setConfirmDeleteExpenseOpen] = useState(false);
  const [deleteExpenseError, setDeleteExpenseError] = useState('');
  const [addRefundOpen, setAddRefundOpen] = useState(false);
  const [convertToRefundOpen, setConvertToRefundOpen] = useState(false);
  const [receiptModalOpen, setReceiptModalOpen] = useState(false);
  const [receiptModalIdx, setReceiptModalIdx] = useState(0);
  const [failedAttachmentIds, setFailedAttachmentIds] = useState<Record<string, boolean>>({});
  const [mutatingRefundIds, setMutatingRefundIds] = useState<Set<string>>(() => new Set());
  const mutatingRefundIdsRef = useRef<Set<string>>(new Set());
  const [pendingDeleteRefund, setPendingDeleteRefund] = useState<
    ExpenseDetailDTO['refunds'][number] | null
  >(null);
  const [deleteRefundError, setDeleteRefundError] = useState('');
  const [recurringPickerOpen, setRecurringPickerOpen] = useState(false);
  const [createRecurringOpen, setCreateRecurringOpen] = useState(false);
  const [lastLinkedRule, setLastLinkedRule] = useState<RecurringRuleDTO | null>(null);
  const [selectedRuleId, setSelectedRuleId] = useState('');
  const [mutatingRecurringLink, setMutatingRecurringLink] = useState(false);
  const mutatingRecurringLinkRef = useRef(false);
  const [confirmUnlinkRuleOpen, setConfirmUnlinkRuleOpen] = useState(false);
  const [unlinkRuleError, setUnlinkRuleError] = useState('');
  const refreshSeqRef = useRef(0);

  // Guard async handlers against stale groupId/expenseId switches or unmounts.
  const contextKey = `${groupId}:${expenseId}`;
  const activeKeyRef = useRef(contextKey);
  activeKeyRef.current = contextKey;

  useEffect(() => {
    const mountedKey = `${groupId}:${expenseId}`;
    activeKeyRef.current = mountedKey;
    refreshSeqRef.current += 1;
    mutatingRefundIdsRef.current.clear();
    setMutatingRefundIds(new Set());
    mutatingDeleteRef.current = false;
    setMutatingDelete(false);
    mutatingRecurringLinkRef.current = false;
    setMutatingRecurringLink(false);
    const controller = new AbortController();
    setLoading(true);
    setLoadError('');
    setIsEditing(false);
    setEditInitialSnapshot('');
    setPendingDiscardAction(null);
    setRevertNotice('');
    setConfirmDeleteExpenseOpen(false);
    setDeleteExpenseError('');
    setPendingDeleteRefund(null);
    setDeleteRefundError('');
    setConfirmUnlinkRuleOpen(false);
    setUnlinkRuleError('');
    setAddRefundOpen(false);
    setConvertToRefundOpen(false);
    setCreateRecurringOpen(false);
    setRecurringPickerOpen(false);
    setLastLinkedRule(null);
    setReceiptModalOpen(false);
    setReceiptModalIdx(0);
    setFailedAttachmentIds({});
    setActionError('');
    setCommentText('');
    detailLoadedRef.current = false;
    api
      .getExpense(groupId, expenseId, controller.signal)
      .then((res) => {
        if (!controller.signal.aborted && activeKeyRef.current === mountedKey) {
          detailLoadedRef.current = true;
          setDetail(res);
          setLoading(false);
        }
      })
      .catch((err) => {
        if (controller.signal.aborted || activeKeyRef.current !== mountedKey) {
          return;
        }
        setLoadError(err instanceof Error ? err.message : 'Failed to load expense.');
        setLoading(false);
      });
    return () => {
      activeKeyRef.current = '';
      controller.abort();
    };
  }, [groupId, expenseId]);

  useEffect(() => {
    isEditingRef.current = isEditing;
    onEditingChangeRef.current?.(isEditing);
    return () => {
      if (isEditing) {
        onEditingChangeRef.current?.(false);
      }
    };
  }, [isEditing]);

  useEffect(() => {
    if (refreshTick <= 0 || !detailLoadedRef.current || isEditingRef.current) {
      return;
    }
    const mountedKey = `${groupId}:${expenseId}`;
    const seq = ++refreshSeqRef.current;
    const controller = new AbortController();
    api
      .getExpense(groupId, expenseId, controller.signal)
      .then((res) => {
        if (
          !controller.signal.aborted &&
          activeKeyRef.current === mountedKey &&
          refreshSeqRef.current === seq &&
          !isEditingRef.current
        ) {
          setDetail(res);
        }
      })
      .catch(() => {
        // Leave existing detail intact during silent live refreshes.
      });
    return () => controller.abort();
  }, [groupId, expenseId, refreshTick]);

  useEffect(() => {
    setFailedAttachmentIds({});
    setReceiptModalIdx(0);
  }, [detail?.receipt_uri, detail?.receipt_attachments?.length, detail?.deleted_at]);

  const serializeExpenseEditForm = (vals: {
    payee: string;
    desc: string;
    date: string;
    currency: SupportedCurrency;
    manualRate: string;
    dollars: string;
    paidBy: string;
    category: string;
    icon: string;
    tags: string;
    metadataPairs: MetadataPairRow[];
    split: SplitDraftState;
  }) =>
    JSON.stringify({
      payee: vals.payee,
      desc: vals.desc,
      date: vals.date,
      currency: vals.currency,
      manualRate: vals.manualRate,
      dollars: vals.dollars,
      paidBy: vals.paidBy,
      category: vals.category,
      icon: vals.icon,
      tags: vals.tags,
      metadata: serializeMetadataPairs(vals.metadataPairs),
      split: serializeSplitDraft(vals.split),
    });

  const closeEditMode = () => {
    setIsEditing(false);
    setEditInitialSnapshot('');
    setPendingDiscardAction(null);
    setRevertNotice('');
    setPreview(null);
    setPreviewNote('');
  };

  const startEdit = () => {
    if (!detail) {
      return;
    }
    const primaryCur = normalizeCurrency(detail.currency ?? groupCurrencyProp);
    const hasForeignOrig =
      isSupportedCurrency(detail.original_currency) &&
      detail.original_currency.trim().toUpperCase() !== primaryCur &&
      detail.original_amount_minor != null &&
      detail.original_amount_minor > 0;
    const initialEditCurrency: SupportedCurrency = hasForeignOrig
      ? normalizeCurrency(detail.original_currency)
      : primaryCur;
    const initialAmountStr = hasForeignOrig
      ? minorToInputValue(detail.original_amount_minor!, initialEditCurrency)
      : minorToInputValue(detail.amount_minor, primaryCur);
    const initialManualRate =
      hasForeignOrig && detail.fx_source === 'manual' && detail.fx_rate
        ? detail.fx_rate
        : '';

    const nextPayee = detail.payee ?? '';
    const nextDesc = detail.description;
    const nextDate = detail.expense_date;
    const nextCategory = detail.category || 'Other';
    const nextIcon = detail.icon ?? '';
    const nextTags = detail.tags.join(', ');
    const nextMetadataPairs = createMetadataPairsFromRecord(detail.metadata);
    const nextSplit = buildSavedSplitDraft(detail, members, primaryCur);
    setEditPayee(nextPayee);
    setEditDesc(nextDesc);
    setEditDate(nextDate);
    setEditCurrency(initialEditCurrency);
    setEditManualRate(initialManualRate);
    setEditDollars(initialAmountStr);
    setEditPaidBy(detail.paid_by_user_id);
    setEditCategory(nextCategory);
    setEditIcon(nextIcon);
    setEditTags(nextTags);
    setEditMetadataPairs(nextMetadataPairs);
    setEditSplit(nextSplit);
    setEditInitialSnapshot(
      serializeExpenseEditForm({
        payee: nextPayee,
        desc: nextDesc,
        date: nextDate,
        currency: initialEditCurrency,
        manualRate: initialManualRate,
        dollars: initialAmountStr,
        paidBy: detail.paid_by_user_id,
        category: nextCategory,
        icon: nextIcon,
        tags: nextTags,
        metadataPairs: nextMetadataPairs,
        split: nextSplit,
      }),
    );
    setPendingDiscardAction(null);
    setRevertNotice('');
    setPreview(null);
    setPreviewNote('');
    setActionError('');
    setIsEditing(true);
  };

  // Debounced live edit preview against POST .../preview-edit (non-blocking).
  useEffect(() => {
    if (!isEditing || !detail) {
      return;
    }
    const compiled = buildEditPayload(
      editPayee,
      editDesc,
      editDate,
      editPaidBy,
      editCategory,
      editIcon,
      editTags,
      editMetadataPairs,
      editSplit,
      members,
      editDollars,
      editCurrency,
      groupCurrency,
      editManualRate,
      editFx.fetchedRate?.rate ?? null,
      editFx.error,
      detail,
    );
    if (compiled.error || !compiled.body) {
      setPreview(null);
      // Avoid flashing red validation errors while the user is clearing/typing required fields.
      setPreviewNote('');
      return;
    }
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      setPreviewNote('');
      api
        .previewEditExpense(groupId, expenseId, compiled.body!, controller.signal)
        .then((res) => {
          if (!controller.signal.aborted && activeKeyRef.current === contextKey) {
            setPreview(res);
          }
        })
        .catch((err) => {
          if (controller.signal.aborted || activeKeyRef.current !== contextKey) {
            return;
          }
          setPreview(null);
          setPreviewNote(
            err instanceof ApiError
              ? `Preview unavailable: ${err.message}`
              : 'Live preview temporarily unavailable — you can still save changes.',
          );
        });
    }, 180);

    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [
    isEditing,
    detail,
    groupId,
    expenseId,
    contextKey,
    editPayee,
    editDesc,
    editDate,
    editCurrency,
    groupCurrency,
    editManualRate,
    editFx.fetchedRate?.rate,
    editFx.error,
    editDollars,
    editPaidBy,
    editCategory,
    editIcon,
    editTags,
    editMetadataPairs,
    editSplit,
    members,
  ]);

  const handleSaveEdit = async (e: FormEvent) => {
    e.preventDefault();
    if (offline) {
      setActionError("You're offline — reconnect to save changes.");
      return;
    }
    const keyAtStart = contextKey;
    setEditMissingName(false);
    const compiled = buildEditPayload(
      editPayee,
      editDesc,
      editDate,
      editPaidBy,
      editCategory,
      editIcon,
      editTags,
      editMetadataPairs,
      editSplit,
      members,
      editDollars,
      editCurrency,
      groupCurrency,
      editManualRate,
      editFx.fetchedRate?.rate ?? null,
      editFx.error,
      detail,
    );
    if (compiled.error || !compiled.body) {
      if (compiled.error === 'Enter a payee, a description, or both.') {
        setEditMissingName(true);
        editPayeeRef.current?.focus();
      }
      setActionError(compiled.error ?? 'Please fix invalid fields.');
      return;
    }
    setSaving(true);
    setActionError('');
    try {
      const updated = await api.updateExpense(groupId, expenseId, compiled.body);
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      setDetail(updated);
      closeEditMode();
      onMutated();
    } catch (err) {
      if (activeKeyRef.current === keyAtStart) {
        setActionError(
          err instanceof Error ? err.message : 'Failed to save changes.',
        );
      }
    } finally {
      if (activeKeyRef.current === keyAtStart) {
        setSaving(false);
      }
    }
  };

  const handleDeleteOrRestore = async () => {
    if (!detail || mutatingDeleteRef.current) {
      return;
    }
    const isRestoring = Boolean(detail.deleted_at);
    const keyAtStart = contextKey;
    mutatingDeleteRef.current = true;
    setMutatingDelete(true);
    setActionError('');
    if (!isRestoring) {
      setDeleteExpenseError('');
    }
    try {
      const updated = isRestoring
        ? await api.restoreExpense(groupId, expenseId)
        : await api.deleteExpense(groupId, expenseId);
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      setDetail(updated);
      closeEditMode();
      setConfirmDeleteExpenseOpen(false);
      onMutated();
    } catch (err) {
      if (activeKeyRef.current === keyAtStart) {
        const msg = err instanceof Error ? err.message : 'Action failed.';
        if (isRestoring) {
          setActionError(msg);
        } else {
          setDeleteExpenseError(msg);
        }
      }
    } finally {
      if (activeKeyRef.current === keyAtStart) {
        mutatingDeleteRef.current = false;
        setMutatingDelete(false);
      }
    }
  };

  const handlePostComment = async (e: FormEvent) => {
    e.preventDefault();
    if (offline) {
      setActionError("You're offline — reconnect to post a comment.");
      return;
    }
    const body = commentText.trim();
    if (!body) {
      return;
    }
    const keyAtStart = contextKey;
    setPostingComment(true);
    setActionError('');
    try {
      await api.createComment(groupId, expenseId, body);
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      // Clear input strictly once POST succeeded so refresh errors cannot cause duplicate posts.
      setCommentText('');
      onMutated();
      try {
        const refreshed = await api.getExpense(groupId, expenseId);
        if (activeKeyRef.current === keyAtStart) {
          setDetail(refreshed);
        }
      } catch {
        if (activeKeyRef.current === keyAtStart) {
          setActionError('Comment posted, but failed to refresh timeline. Reload to view latest.');
        }
      }
    } catch (err) {
      if (activeKeyRef.current === keyAtStart) {
        setActionError(
          err instanceof Error ? err.message : 'Failed to post comment.',
        );
      }
    } finally {
      if (activeKeyRef.current === keyAtStart) {
        setPostingComment(false);
      }
    }
  };

  const handleToggleReaction = async (
    entityType: 'expense' | 'comment',
    entityId: string,
    emoji: string,
    currentlyReacted: boolean,
  ) => {
    const keyAtStart = contextKey;
    try {
      const res = currentlyReacted
        ? await api.removeReaction(groupId, entityType, entityId, emoji)
        : await api.addReaction(groupId, entityType, entityId, emoji);
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      setDetail((prev) => {
        if (!prev) {
          return prev;
        }
        if (entityType === 'expense') {
          return { ...prev, reactions: res.reactions };
        }
        return {
          ...prev,
          comments: prev.comments.map((c) =>
            c.id === entityId ? { ...c, reactions: res.reactions } : c,
          ),
        };
      });
      onMutated();
    } catch (err) {
      if (activeKeyRef.current === keyAtStart) {
        setActionError(
          err instanceof Error ? err.message : 'Failed to update reaction.',
        );
      }
    }
  };

  const refreshDetail = async () => {
    const keyAtStart = contextKey;
    const seq = ++refreshSeqRef.current;
    try {
      const refreshed = await api.getExpense(groupId, expenseId);
      if (activeKeyRef.current === keyAtStart && refreshSeqRef.current === seq) {
        setDetail(refreshed);
      }
    } catch (err) {
      if (activeKeyRef.current === keyAtStart && refreshSeqRef.current === seq) {
        setActionError(
          err instanceof Error ? err.message : 'Failed to refresh expense details.',
        );
      }
    }
  };

  const handleConfirmRefund = async (refundId: string) => {
    if (mutatingRefundIdsRef.current.has(refundId)) {
      return;
    }
    const keyAtStart = contextKey;
    mutatingRefundIdsRef.current.add(refundId);
    setMutatingRefundIds(new Set(mutatingRefundIdsRef.current));
    setActionError('');
    try {
      await api.updateRefund(groupId, refundId, { status: 'confirmed' });
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      onMutated();
      await refreshDetail();
    } catch (err) {
      if (activeKeyRef.current === keyAtStart) {
        setActionError(
          err instanceof Error ? err.message : 'Failed to confirm refund.',
        );
      }
    } finally {
      mutatingRefundIdsRef.current.delete(refundId);
      if (activeKeyRef.current === keyAtStart) {
        setMutatingRefundIds(new Set(mutatingRefundIdsRef.current));
      }
    }
  };

  const handleDeleteRefund = async (refundId: string) => {
    if (mutatingRefundIdsRef.current.has(refundId)) {
      return;
    }
    const keyAtStart = contextKey;
    mutatingRefundIdsRef.current.add(refundId);
    setMutatingRefundIds(new Set(mutatingRefundIdsRef.current));
    setActionError('');
    setDeleteRefundError('');
    try {
      await api.deleteRefund(groupId, refundId);
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      setPendingDeleteRefund(null);
      onMutated();
      await refreshDetail();
    } catch (err) {
      if (activeKeyRef.current === keyAtStart) {
        setDeleteRefundError(
          err instanceof Error ? err.message : 'Failed to delete refund.',
        );
      }
    } finally {
      mutatingRefundIdsRef.current.delete(refundId);
      if (activeKeyRef.current === keyAtStart) {
        setMutatingRefundIds(new Set(mutatingRefundIdsRef.current));
      }
    }
  };

  const isItemized = !editIsForeign && editSplit.mode === 'itemized';
  const itemizedTotal = isItemized
    ? computeItemizedGrandTotalMinor(editSplit, groupCurrency)
    : null;
  const editInputAmountMinor = isItemized
    ? null
    : parseDecimalToMinor(editDollars, editCurrency);
  const editHasManualRate = editManualRate.trim() !== '';
  const editActiveRate = editHasManualRate
    ? isValidPositiveDecimalRate(editManualRate)
      ? editManualRate.trim()
      : null
    : editFx.fetchedRate?.rate ?? null;
  const editCanonicalAmountMinor = editIsForeign
    ? editInputAmountMinor !== null && editInputAmountMinor > 0 && editActiveRate
      ? convertMinorWithRate(editInputAmountMinor, editCurrency, groupCurrency, editActiveRate)
      : null
    : editInputAmountMinor;
  const editAmountMinor = isItemized ? itemizedTotal : editCanonicalAmountMinor;

  const activeSplitsMatch = (
    a: Record<string, number>,
    b: Record<string, number>,
  ) => members.every((m) => (a[m.id] ?? 0) === (b[m.id] ?? 0));

  const settledSnapshot = detail?.latest_snapshot ?? null;
  const editDiffersFromSnapshot = (() => {
    if (!isEditing || !settledSnapshot) {
      return false;
    }
    if (editCurrency !== groupCurrency || editManualRate.trim() !== '') {
      return true;
    }
    if (editAmountMinor === null || editAmountMinor !== settledSnapshot.total_minor) {
      return true;
    }
    if (editPaidBy !== settledSnapshot.paid_by_user_id) {
      return true;
    }
    const compiled = compileSplitDraft(editSplit, members, editAmountMinor, groupCurrency, editPaidBy);
    if (compiled.error || !compiled.breakdown) {
      return true;
    }
    return !activeSplitsMatch(compiled.breakdown, settledSnapshot.splits ?? {});
  })();

  useEffect(() => {
    if (revertNotice && editDiffersFromSnapshot) {
      setRevertNotice('');
    }
  }, [revertNotice, editDiffersFromSnapshot]);

  const isEditDirty =
    isEditing &&
    editInitialSnapshot !== '' &&
    serializeExpenseEditForm({
      payee: editPayee,
      desc: editDesc,
      date: editDate,
      currency: editCurrency,
      manualRate: editManualRate,
      dollars: editDollars,
      paidBy: editPaidBy,
      category: editCategory,
      icon: editIcon,
      tags: editTags,
      metadataPairs: editMetadataPairs,
      split: editSplit,
    }) !== editInitialSnapshot;

  const handleRequestCancelEdit = () => {
    if (saving) {
      return;
    }
    if (isEditDirty) {
      setPendingDiscardAction('cancel');
      return;
    }
    closeEditMode();
  };

  const handleRequestBack = () => {
    if (saving) {
      return;
    }
    if (isEditing && isEditDirty) {
      setPendingDiscardAction('back');
      return;
    }
    onBack();
  };

  if (loading) {
    return (
      <section className="card detail-card">
        <button type="button" className="btn btn-sm" onClick={onBack}>
          ← {backLabel}
        </button>
        <p className="muted">Loading expense details…</p>
      </section>
    );
  }

  if (loadError || !detail) {
    return (
      <section className="card detail-card">
        <button type="button" className="btn btn-sm" onClick={onBack}>
          ← {backLabel}
        </button>
        <div className="alert alert-danger" role="alert">
          {loadError || 'Expense not found.'}
        </div>
      </section>
    );
  }

  const isDeleted = Boolean(detail.deleted_at);
  const convertedRefundId = (detail.metadata?.converted_to_refund_id ?? '').trim();
  const convertedParentExpenseId = (detail.metadata?.converted_to_parent_expense_id ?? '').trim();
  const hasFullRefund = detail.refunds.some((r) => r.mode === 'full');
  const totalRefundedMinor = detail.refunds.reduce((sum, r) => sum + r.amount_minor, 0);
  const isFullyRefunded =
    hasFullRefund || (detail.amount_minor > 0 && totalRefundedMinor >= detail.amount_minor);
  const metadataEntries = Object.entries(detail.metadata).filter(
    ([k]) => k !== 'converted_to_refund_id' && k !== 'converted_to_parent_expense_id',
  );
  const fxBadge = formatForeignBadge(
    detail.original_amount_minor,
    detail.original_currency,
    detail.amount_minor,
    groupCurrency,
  );
  const fxSummary = formatFxRateSummary(
    detail.original_currency,
    groupCurrency,
    detail.fx_rate,
    detail.fx_rate_date,
    detail.fx_source,
  );
  const handleEditCurrencyChange = (nextCurrency: SupportedCurrency) => {
    if (nextCurrency !== editCurrency) {
      setEditDollars('');
    }
    setEditCurrency(nextCurrency);
    setEditManualRate('');
    setActionError('');
    if (nextCurrency !== groupCurrency && editSplit.mode === 'itemized') {
      setEditSplit((prev) =>
        switchSplitDraftMode(prev, 'equal', members, { currency: groupCurrency }),
      );
    }
  };
  const memberNameById = Object.fromEntries(members.map((m) => [m.id, m.name]));
  const refundableById = Object.fromEntries(
    detail.refundable_items.map((ri) => [ri.expense_item_id, ri]),
  );
  const anyItemRefunded = detail.refundable_items.some((ri) => ri.refunded_quantity > 0);

  const categoryList = groupCategories.length > 0 ? groupCategories : ['Other'];
  const isArchivedCategory =
    Boolean(detail.category) &&
    !categoryList.some((c) => c.toLowerCase() === detail.category.toLowerCase());
  const expenseTitle = formatExpenseTitle(detail.payee, detail.description);
  const linkedRuleId = detail.recurring_rule_id ?? '';
  const linkedRule = linkedRuleId
    ? (recurringRules.find((r) => r.id === linkedRuleId) ??
      (lastLinkedRule?.id === linkedRuleId ? lastLinkedRule : undefined))
    : undefined;
  const linkedRuleTitle = linkedRule
    ? formatExpenseTitle(linkedRule.payee, linkedRule.description)
    : 'Recurring rule';

  const handleLinkRule = async () => {
    const targetId = selectedRuleId || recurringRules[0]?.id;
    if (!targetId || mutatingRecurringLinkRef.current) {
      return;
    }
    const keyAtStart = contextKey;
    mutatingRecurringLinkRef.current = true;
    setActionError('');
    setMutatingRecurringLink(true);
    try {
      const res = await api.attachExpenseToRecurring(groupId, targetId, detail.id);
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      setLastLinkedRule(res.rule);
      setDetail(res.expense);
      setRecurringPickerOpen(false);
      onMutated();
    } catch (err) {
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      setActionError(
        err instanceof Error ? err.message : 'Failed to link expense to recurring bill.',
      );
    } finally {
      if (activeKeyRef.current === keyAtStart) {
        mutatingRecurringLinkRef.current = false;
        setMutatingRecurringLink(false);
      }
    }
  };

  const handleUnlinkRule = async () => {
    if (!linkedRuleId || mutatingRecurringLinkRef.current) {
      return;
    }
    const keyAtStart = contextKey;
    mutatingRecurringLinkRef.current = true;
    setActionError('');
    setUnlinkRuleError('');
    setMutatingRecurringLink(true);
    try {
      const res = await api.detachExpenseFromRecurring(groupId, linkedRuleId, detail.id);
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      setLastLinkedRule(null);
      setDetail(res.expense);
      setRecurringPickerOpen(false);
      setConfirmUnlinkRuleOpen(false);
      onMutated();
    } catch (err) {
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      setUnlinkRuleError(
        err instanceof Error ? err.message : 'Failed to unlink expense from recurring bill.',
      );
    } finally {
      if (activeKeyRef.current === keyAtStart) {
        mutatingRecurringLinkRef.current = false;
        setMutatingRecurringLink(false);
      }
    }
  };

  return (
    <div className="stack-md">
      <div className="detail-nav">
        <button type="button" className="btn btn-sm" disabled={saving} onClick={handleRequestBack}>
          ← {backLabel}
        </button>
        <CopyLinkButton
          target={{ kind: 'expense', groupId, expenseId }}
          ariaLabel={`Copy link to expense ${formatExpenseTitle(detail.payee, detail.description)}`}
        />
      </div>

      <article className="card detail-card">
        <header className="detail-header">
          <div style={{ minInlineSize: 0, flex: '1 1 16rem' }}>
            {(() => {
              const titleParts = splitExpenseDisplay(detail.payee, detail.description);
              return (
                <>
                  {titleParts.secondary && (
                    <div className="detail-payee">{titleParts.secondary}</div>
                  )}
                  <div className="flex-wrap">
                    <h2 className="detail-title">
                      <span aria-hidden="true">
                        {resolveItemIcon(detail.icon, detail.category, groupCategoryIcons)}
                      </span>{' '}
                      {titleParts.primary}
                    </h2>
                    {isDeleted && <span className="badge badge-danger">Deleted</span>}
                    {detail.split_mode === 'personal' && (
                      <span className="badge">Personal</span>
                    )}
                    {detail.category_breakdown && detail.category_breakdown.length > 1 ? (
                      detail.category_breakdown.map((sl) => (
                        <span
                          key={sl.category}
                          className="badge badge-category tabular"
                        >
                          {resolveItemIcon('', sl.category, groupCategoryIcons)} {sl.category}{' '}
                          {formatMinor(sl.amount_minor, detail.currency || groupCurrency)}
                        </span>
                      ))
                    ) : detail.category ? (
                      <span className="badge badge-category">{detail.category}</span>
                    ) : null}
                    {detail.tags.map((t) => (
                      <span key={t} className="badge">
                        #{t}
                      </span>
                    ))}
                  </div>
                </>
              );
            })()}
            <p className="card-meta" style={{ margin: '0.35rem 0 0' }}>
              {formatDateWithYear(detail.expense_date)} ·{' '}
              <span className="avatar-inline-meta">
                <UserAvatar
                  size="sm"
                  user={
                    members.find((m) => m.id === detail.paid_by_user_id) ?? {
                      id: detail.paid_by_user_id,
                      name: detail.paid_by_name || 'Member',
                    }
                  }
                />
                <span>
                  {detail.paid_by_user_id === currentUserId
                    ? 'You paid'
                    : `${detail.paid_by_name} paid`}
                </span>
              </span>{' '}
              · {detail.split_mode === 'personal' ? 'Personal · No balance impact' : detail.split_mode}
              {formatExpenseSettlementStatus(detail)}
            </p>
            {metadataEntries.length > 0 && (
              <dl className="metadata-list" aria-label="Expense metadata">
                {metadataEntries
                  .slice()
                  .sort(([a], [b]) => a.localeCompare(b))
                  .map(([k, v]) => (
                    <div key={k} className="metadata-pill">
                      <dt className="metadata-pill-key mono">{k}</dt>
                      <dd className="metadata-pill-val">{v}</dd>
                    </div>
                  ))}
              </dl>
            )}
            {(Boolean(linkedRuleId) || !isDeleted) && (
              <div className="item-recurring-bar">
                {linkedRuleId && !recurringPickerOpen ? (
                  <>
                    {onOpenRecurring ? (
                      <button
                        type="button"
                        className="chip item-recurring-pill"
                        onClick={() => onOpenRecurring(linkedRuleId)}
                      >
                        <span aria-hidden="true">🔁</span> Recurring: {linkedRuleTitle}
                      </button>
                    ) : (
                      <span className="badge badge-accent">
                        <span aria-hidden="true">🔁</span> Recurring: {linkedRuleTitle}
                      </span>
                    )}
                    {!isDeleted && recurringRules.length > 0 && (
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        disabled={offline || mutatingRecurringLink}
                        title={offline ? 'Requires an internet connection' : undefined}
                        onClick={() => {
                          setSelectedRuleId(linkedRuleId);
                          setRecurringPickerOpen(true);
                        }}
                      >
                        Change
                      </button>
                    )}
                    {!isDeleted && (
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        disabled={offline || mutatingRecurringLink}
                        title={offline ? 'Requires an internet connection' : undefined}
                        onClick={() => {
                          setUnlinkRuleError('');
                          setConfirmUnlinkRuleOpen(true);
                        }}
                      >
                        {mutatingRecurringLink ? 'Unlinking…' : 'Unlink'}
                      </button>
                    )}
                    {!isDeleted && detail.refunds.length === 0 && (
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        disabled={offline}
                        title={offline ? 'Requires an internet connection' : undefined}
                        onClick={() => setConvertToRefundOpen(true)}
                      >
                        <span aria-hidden="true">↩</span> Convert to refund
                      </button>
                    )}
                  </>
                ) : !linkedRuleId && !recurringPickerOpen ? (
                    <>
                      {recurringRules.length > 0 && (
                        <button
                          type="button"
                          className="btn btn-ghost btn-sm"
                          disabled={offline}
                          title={offline ? 'Requires an internet connection' : undefined}
                          onClick={() => {
                            setSelectedRuleId(recurringRules[0]?.id ?? '');
                            setRecurringPickerOpen(true);
                          }}
                        >
                          <span aria-hidden="true">🔁</span> Link to recurring bill
                        </button>
                      )}
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        disabled={offline}
                        title={offline ? 'Requires an internet connection' : undefined}
                        onClick={() => setCreateRecurringOpen(true)}
                      >
                        <span aria-hidden="true">🔁</span> Make recurring
                      </button>
                      {detail.refunds.length === 0 && (
                        <button
                          type="button"
                          className="btn btn-ghost btn-sm"
                          disabled={offline}
                          title={offline ? 'Requires an internet connection' : undefined}
                          onClick={() => setConvertToRefundOpen(true)}
                        >
                          <span aria-hidden="true">↩</span> Convert to refund
                        </button>
                      )}
                    </>
                  ) : (
                    <div className="item-recurring-picker">
                      <label htmlFor="item-recurring-select" className="visually-hidden">
                        Select recurring bill
                      </label>
                      <select
                        id="item-recurring-select"
                        className="input input-compact"
                        disabled={offline}
                        value={selectedRuleId || recurringRules[0]?.id || ''}
                        onChange={(e) => setSelectedRuleId(e.target.value)}
                      >
                        {recurringRules.map((r) => (
                          <option key={r.id} value={r.id}>
                            {formatExpenseTitle(r.payee, r.description)} ({formatMinor(r.amount_minor, groupCurrency)})
                            {!r.active ? ' [Stopped]' : ''}
                          </option>
                        ))}
                      </select>
                      <button
                        type="button"
                        className="btn btn-primary btn-sm"
                        disabled={offline || mutatingRecurringLink}
                        title={offline ? 'Requires an internet connection' : undefined}
                        onClick={() => void handleLinkRule()}
                      >
                        {mutatingRecurringLink ? 'Linking…' : 'Link'}
                      </button>
                      <button
                        type="button"
                        className="btn btn-sm"
                        disabled={mutatingRecurringLink}
                        onClick={() => setRecurringPickerOpen(false)}
                      >
                        Cancel
                      </button>
                    </div>
                  )}
                </div>
            )}
          </div>

          <div className="detail-amount-block">
            <div className="detail-total tabular">
              {formatMinor(detail.amount_minor, groupCurrency)}
            </div>
            {fxBadge && (
              <div className="detail-fx-meta">
                <span className="badge badge-fx tabular">{fxBadge}</span>
                {fxSummary && <span className="card-meta mono">{fxSummary}</span>}
              </div>
            )}
            <div className="card-meta tabular">
              {detail.splits
                .map((s) => `${s.user_name} ${formatMinor(s.owed_minor, groupCurrency)}`)
                .join(' · ')}
            </div>
            {detail.latest_snapshot && (
              <div className="card-meta tabular">
                Settled baseline: {formatMinor(detail.latest_snapshot.total_minor, groupCurrency)}
              </div>
            )}

            {!isEditing && !(isDeleted && convertedRefundId) && (
              <div className="detail-actions">
                {!isDeleted && !isFullyRefunded && (
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={offline}
                    title={offline ? 'Requires an internet connection' : undefined}
                    onClick={() => setAddRefundOpen(true)}
                  >
                    Add Refund
                  </button>
                )}
                {!isDeleted && onDuplicate && (
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => onDuplicate(detail)}
                  >
                    Duplicate
                  </button>
                )}
                {!isDeleted && (
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={offline}
                    title={offline ? 'Requires an internet connection' : undefined}
                    onClick={startEdit}
                  >
                    Edit
                  </button>
                )}
                <button
                  type="button"
                  className={`btn btn-sm ${isDeleted ? 'btn-primary' : 'btn-danger'}`}
                  disabled={offline || mutatingDelete}
                  title={offline ? 'Requires an internet connection' : undefined}
                  onClick={() => {
                    if (isDeleted) {
                      void handleDeleteOrRestore();
                    } else {
                      setDeleteExpenseError('');
                      setConfirmDeleteExpenseOpen(true);
                    }
                  }}
                >
                  {mutatingDelete
                    ? 'Working…'
                    : isDeleted
                      ? 'Restore'
                      : 'Delete'}
                </button>
              </div>
            )}
          </div>
        </header>

        {offline && (
          <div className="alert alert-warn" role="status" aria-live="polite">
            Offline — reconnect to edit, comment, or modify this expense.
          </div>
        )}

        {isDeleted && convertedRefundId && (
          <div className="alert" role="status">
            This expense was converted into a linked refund (
            <span className="mono">{convertedRefundId}</span>) and cannot be restored.
            {convertedParentExpenseId && (
              <>
                {' '}
                <a
                  href={`/groups/${encodeURIComponent(groupId)}/expenses/${encodeURIComponent(convertedParentExpenseId)}?refund=${encodeURIComponent(convertedRefundId)}`}
                  className="convert-refund-parent-link"
                  onClick={(e) => {
                    if (onConvertedToRefund && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey) {
                      e.preventDefault();
                      onConvertedToRefund(convertedParentExpenseId, convertedRefundId);
                    }
                  }}
                >
                  View linked refund on parent expense →
                </a>
              </>
            )}
          </div>
        )}

        {actionError && (
          <div className="alert alert-danger" role="alert">
            {actionError}
          </div>
        )}

        {isEditing && (
          <form className="edit-panel" onSubmit={handleSaveEdit}>
            <div className="flex-between">
              <strong style={{ fontSize: '0.875rem' }}>
                Edit Expense, Payer &amp; Split
              </strong>
              {detail.latest_snapshot && editDiffersFromSnapshot && (
                <div className="flex-wrap">
                  <button
                    type="button"
                    className="btn btn-sm"
                    title="Resets amount, currency/FX rate, payer, and split shares back to the settled snapshot (leaves payee, description, date, category, tags, and metadata unchanged)."
                    onClick={() => {
                      const snap = detail.latest_snapshot!;
                      const snapSplits = snap.splits ?? {};
                      let nextSplit: SplitDraftState | null = null;
                      if (detail.split_mode !== 'exact') {
                        const savedDraft = buildSavedSplitDraft(detail, members, groupCurrency);
                        const compiledSaved = compileSplitDraft(
                          savedDraft,
                          members,
                          snap.total_minor,
                          groupCurrency,
                          snap.paid_by_user_id,
                        );
                        if (
                          !compiledSaved.error &&
                          compiledSaved.breakdown &&
                          (compiledSaved.totalMinor ?? snap.total_minor) === snap.total_minor &&
                          activeSplitsMatch(compiledSaved.breakdown, snapSplits)
                        ) {
                          nextSplit = savedDraft;
                        }
                      }
                      setEditCurrency(groupCurrency);
                      setEditManualRate('');
                      setEditDollars(minorToInputValue(snap.total_minor, groupCurrency));
                      setEditPaidBy(snap.paid_by_user_id);
                      let clearsItems = false;
                      let fallbackDraft: SplitDraftState | null = null;
                      if (!nextSplit) {
                        const savedHasItems = detail.items.length > 0;
                        const savedItemsDraft = savedHasItems
                          ? createInitialSplitDraft(members, 'exact', {
                              exacts: snapSplits,
                              items: detail.items,
                              taxMinor: detail.tax_minor,
                              tipMinor: detail.tip_minor,
                              amountMinor: snap.total_minor,
                              currency: groupCurrency,
                            })
                          : null;
                        const savedItemsTotal = savedItemsDraft
                          ? computeItemizedGrandTotalMinor(savedItemsDraft, groupCurrency)
                          : null;
                        if (savedItemsDraft && savedItemsTotal === snap.total_minor) {
                          fallbackDraft = savedItemsDraft;
                        } else {
                          clearsItems = savedHasItems;
                          fallbackDraft = createInitialSplitDraft(members, 'exact', {
                            exacts: snapSplits,
                            amountMinor: snap.total_minor,
                            currency: groupCurrency,
                          });
                        }
                      }
                      setEditSplit(nextSplit ?? fallbackDraft!);
                      setRevertNotice(
                        clearsItems
                          ? 'Restored settled values (line items do not match the settled total and will be cleared) — click Save Changes to apply.'
                          : 'Restored settled values — click Save Changes to apply.',
                      );
                    }}
                  >
                    Revert to settled ({formatMinor(detail.latest_snapshot.total_minor, groupCurrency)})
                  </button>
                </div>
              )}
            </div>

            {revertNotice && (
              <p
                className="hint"
                role="status"
                aria-live="polite"
                style={{ margin: 0, color: 'var(--color-ok-fg)' }}
              >
                {revertNotice}
              </p>
            )}

            <div className="form-row-2">
              <div className="field">
                <label htmlFor="edit-payee">Payee (optional)</label>
                <input
                  ref={editPayeeRef}
                  id="edit-payee"
                  type="text"
                  className="input"
                  maxLength={120}
                  aria-invalid={editMissingName ? 'true' : 'false'}
                  placeholder="e.g. Target, Blue Bottle"
                  value={editPayee}
                  onChange={(e) => {
                    const next = e.target.value;
                    setEditPayee(next);
                    if (next.trim() || editDesc.trim()) {
                      setEditMissingName(false);
                      if (actionError === 'Enter a payee, a description, or both.') {
                        setActionError('');
                      }
                    }
                  }}
                />
              </div>
              <div className="field">
                <label htmlFor="edit-desc">Description (optional)</label>
                <input
                  id="edit-desc"
                  type="text"
                  className="input"
                  maxLength={200}
                  aria-invalid={editMissingName ? 'true' : 'false'}
                  placeholder="e.g. Ibuprofen & bandages"
                  value={editDesc}
                  onChange={(e) => {
                    const next = e.target.value;
                    setEditDesc(next);
                    if (editPayee.trim() || next.trim()) {
                      setEditMissingName(false);
                      if (actionError === 'Enter a payee, a description, or both.') {
                        setActionError('');
                      }
                    }
                  }}
                />
              </div>
            </div>
            <p className="hint" style={{ marginTop: '-0.5rem' }}>
              Enter a payee, a description, or both.
            </p>
            <div className="field">
              <label htmlFor="edit-date">Date</label>
              <input
                id="edit-date"
                type="date"
                className="input"
                required
                aria-invalid="false"
                data-error="edit-date-err"
                value={editDate}
                onChange={(e) => setEditDate(e.target.value)}
              />
              <div id="edit-date-err" className="error-msg">
                Please pick a valid date.
              </div>
            </div>

            <div className="form-row-currency">
              <div className="field">
                <label htmlFor="edit-currency">Currency</label>
                <select
                  id="edit-currency"
                  className="input"
                  value={editCurrency}
                  onChange={(e) =>
                    handleEditCurrencyChange(e.target.value as SupportedCurrency)
                  }
                >
                  {SUPPORTED_CURRENCIES.map((code) => (
                    <option key={code} value={code}>
                      {currencyLabel(code)}
                    </option>
                  ))}
                </select>
              </div>
              <div className="field">
                <label htmlFor="edit-amount">
                  {isItemized
                    ? `Computed Total (${currencySymbol(editCurrency)})`
                    : `Total (${currencySymbol(editCurrency)})`}
                </label>
                <input
                  id="edit-amount"
                  type="text"
                  inputMode={currencyInputMode(editCurrency)}
                  placeholder={currencyInputPlaceholder(editCurrency)}
                  className="input mono tabular"
                  required={!isItemized}
                  disabled={isItemized}
                  aria-invalid="false"
                  data-error="edit-amount-err"
                  value={
                    isItemized
                      ? itemizedTotal !== null
                        ? minorToInputValue(itemizedTotal, groupCurrency)
                        : ''
                      : editDollars
                  }
                  onChange={(e) => setEditDollars(e.target.value)}
                />
                <div id="edit-amount-err" className="error-msg">
                  Enter an amount greater than {formatMinor(0, editCurrency)}.
                </div>
              </div>
            </div>

            {editIsForeign && (
              <FxRateFields
                idPrefix="edit-exp"
                sourceCurrency={editCurrency}
                targetCurrency={groupCurrency}
                sourceAmountMinor={editInputAmountMinor}
                fetchedRate={editFx.fetchedRate}
                loading={editFx.loading}
                fetchError={editFx.error}
                manualRate={editManualRate}
                onManualRateChange={setEditManualRate}
                onRetryFetch={editFx.retry}
                disabled={saving}
                previewLabel={`Converted total (${groupCurrency})`}
              />
            )}

            <div className="field">
              <label htmlFor="edit-paid-by">Paid by</label>
              <select
                id="edit-paid-by"
                className="input"
                aria-invalid="false"
                value={editPaidBy}
                onChange={(e) => setEditPaidBy(e.target.value)}
              >
                {members.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.name}
                    {m.id === currentUserId ? ' (You)' : ''}
                  </option>
                ))}
              </select>
            </div>

            <div className="form-row-2">
              <div className="field">
                <label htmlFor="edit-category">Category</label>
                <select
                  id="edit-category"
                  name="category"
                  className="input"
                  aria-invalid="false"
                  value={editCategory}
                  onChange={(e) => {
                    const nextCat = e.target.value;
                    setEditCategory(nextCat);
                    const trimmed = nextCat.trim();
                    if (trimmed) {
                      setEditSplit((prev) =>
                        prev.items.some(
                          (it) => (it.category ?? '').trim().toLowerCase() === trimmed.toLowerCase(),
                        )
                          ? {
                              ...prev,
                              items: prev.items.map((it) =>
                                (it.category ?? '').trim().toLowerCase() === trimmed.toLowerCase()
                                  ? { ...it, category: '' }
                                  : it,
                              ),
                            }
                          : prev,
                      );
                    }
                  }}
                >
                  {isArchivedCategory && (
                    <option value={detail.category}>
                      {detail.category} (archived)
                    </option>
                  )}
                  {categoryList.map((cat) => (
                    <option key={cat} value={cat}>
                      {cat}
                    </option>
                  ))}
                </select>
              </div>

              {(() => {
                const effectiveCat = editCategory || detail.category || 'Other';
                const inheritedIcon = resolveCategoryIcon(
                  effectiveCat,
                  groupCategoryIcons,
                );
                return (
                  <EmojiField
                    id="edit-icon"
                    label="Icon (optional override)"
                    value={editIcon}
                    placeholder={inheritedIcon}
                    maxLength={128}
                    disabled={saving}
                    mode="expense"
                    hint={
                      <span className="hint">
                        Leave blank to use {effectiveCat} icon ({inheritedIcon}).
                      </span>
                    }
                    onChange={setEditIcon}
                  />
                );
              })()}
            </div>

            <div className="field">
              <TagsAutocompleteInput
                id="edit-tags"
                label="Tags (comma-separated)"
                value={editTags}
                availableTags={suggestedTags}
                placeholder="groceries, dining"
                disabled={saving}
                onChange={setEditTags}
              />
            </div>

            <MetadataPairsEditor
              pairs={editMetadataPairs}
              onChange={setEditMetadataPairs}
              existingKeys={suggestedMetadataKeys}
              idPrefix="edit-meta"
              disabled={saving}
            />

            {(() => {
              const groupDefaultSplit: GroupDefaultSplitSpec | undefined =
                groupDefaultSplitMode && groupDefaultSplitConfig
                  ? {
                      mode: groupDefaultSplitMode,
                      config: groupDefaultSplitConfig,
                      label: groupDefaultSplitLabel || groupDefaultSplitMode,
                    }
                  : undefined;
              const handleEditSplitChange = (next: SplitDraftState) => {
                if (
                  editSplit.mode === 'itemized' &&
                  next.mode !== 'itemized' &&
                  !editIsForeign
                ) {
                  const prevTotal = computeItemizedGrandTotalMinor(editSplit, groupCurrency);
                  if (prevTotal !== null && prevTotal > 0) {
                    setEditDollars(minorToInputValue(prevTotal, groupCurrency));
                  }
                }
                setEditSplit(next);
              };
              return (
                <SplitEditor
                  members={members}
                  draft={editSplit}
                  onChange={handleEditSplitChange}
                  amountMinor={editAmountMinor}
                  currency={groupCurrency}
                  paidByUserId={editPaidBy}
                  idPrefix="edit-split"
                  disableItemized={editIsForeign}
                  disableItemizedReason={`Itemized mode is only available in the group's primary currency (${groupCurrency}).`}
                  categories={categoryList}
                  parentCategory={editCategory || detail.category || 'Other'}
                  categoryIcons={groupCategoryIcons}
                  groupDefaultSplit={groupDefaultSplit}
                  allowNonItemizedItems
                  disableNonItemizedItems={editIsForeign}
                  disableNonItemizedItemsReason={`Line items are only available in the group's primary currency (${groupCurrency}).`}
                  hadInitialItems={detail.items.length > 0}
                  onSyncTotalMinor={(m) =>
                    setEditDollars(minorToInputValue(m, groupCurrency))
                  }
                />
              );
            })()}

            {previewNote && (
              <div className="preview-box alert-warn">{previewNote}</div>
            )}

            {preview && !previewNote && (
              <div
                className={`preview-box ${
                  preview.caller_preview?.creates_or_updates_adjustment
                    ? 'preview-box-warn'
                    : preview.caller_preview?.removes_existing_adjustment
                      ? 'preview-box-ok'
                      : ''
                }`}
              >
                {preview.caller_preview?.creates_or_updates_adjustment ? (
                  <>
                    <strong>
                      Post-settlement impact ({preview.caller_preview.baseline_checkpoint_label}{' '}
                      · {formatShortDate(preview.caller_preview.baseline_settled_date)} stays
                      locked):
                    </strong>
                    <span className="tabular">
                      Already settled{' '}
                      <strong>
                        {formatMinor(preview.caller_preview.already_settled_total_minor, groupCurrency)}
                      </strong>{' '}
                      → Updated to{' '}
                      <strong>{formatMinor(preview.caller_preview.updated_total_minor, groupCurrency)}</strong>{' '}
                      → Will settle next{' '}
                      <strong
                        className={
                          preview.caller_preview.will_settle_next_delta_minor >= 0
                            ? 'tone-pos'
                            : 'tone-neg'
                        }
                      >
                        {formatSignedMinor(
                          preview.caller_preview.will_settle_next_delta_minor,
                          groupCurrency,
                        )}
                      </strong>
                    </span>
                  </>
                ) : preview.caller_preview?.removes_existing_adjustment ? (
                  <strong className="tone-pos">
                    Matches settled baseline — saving will remove the open Adjustment card.
                  </strong>
                ) : (
                  <span className="muted">
                    Unsettled expense — updates directly in place above your settlement line.
                  </span>
                )}
                <span className="muted tabular">
                  New shares:{' '}
                  {preview.updated_splits
                    .map((s) => `${s.user_name} ${formatMinor(s.owed_minor, groupCurrency)}`)
                    .join(' · ')}
                </span>
              </div>
            )}

            <div className="form-actions">
              <button
                type="button"
                className="btn btn-sm"
                disabled={saving}
                onClick={handleRequestCancelEdit}
              >
                Cancel
              </button>
              <button
                type="submit"
                className="btn btn-primary btn-sm"
                disabled={offline || saving}
                title={offline ? 'Requires an internet connection' : undefined}
              >
                {saving ? 'Saving…' : 'Save Changes'}
              </button>
            </div>
          </form>
        )}

        {(() => {
          const rawAtts = normalizeReceiptAttachments(detail);
          if (rawAtts.length === 0) {
            return null;
          }
          const isPdfAtt = isPdfReceiptAtt;
          const attUrl = (att: ReceiptAttachmentDTO) =>
            att.preview_url.startsWith('/api/attachments/')
              ? att.preview_url
              : receiptPreviewUrl(att.receipt_uri);
          const imageAtts = rawAtts.filter((a) => !isPdfAtt(a));
          const heading =
            rawAtts.length > 1
              ? `Receipts (${rawAtts.length})`
              : isPdfAtt(rawAtts[0])
                ? 'Receipt PDF'
                : 'Receipt Photo';
          const singleUrl = rawAtts.length === 1 ? attUrl(rawAtts[0]) : null;
          return (
            <section className="detail-receipt-section" aria-labelledby="detail-receipt-heading">
              <div className="flex-between">
                <h3 id="detail-receipt-heading" className="history-heading">
                  {heading}
                </h3>
                {rawAtts.length === 1 &&
                  singleUrl &&
                  !isPdfAtt(rawAtts[0]) &&
                  !failedAttachmentIds[rawAtts[0].attachment_id] &&
                  !isDeleted && (
                    <a
                      href={singleUrl}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="hint"
                    >
                      Open full image ↗
                    </a>
                  )}
              </div>
              {isDeleted ? (
                <div className="alert" role="status">
                  Receipt unavailable (expense is deleted).
                </div>
              ) : (
                <div className="form-stack">
                  {rawAtts.map((att, idx) => {
                    const url = attUrl(att);
                    if (!url) {
                      return (
                        <div key={att.attachment_id} className="alert" role="status">
                          Receipt unavailable.
                        </div>
                      );
                    }
                    if (isPdfAtt(att)) {
                      return (
                        <div key={att.attachment_id} className="receipt-pdf-card">
                          <span className="receipt-pdf-icon" aria-hidden="true">
                            📄
                          </span>
                          <div className="receipt-pdf-meta">
                            <span className="receipt-pdf-name">
                              {rawAtts.length > 1 ? `Page ${idx + 1} · PDF` : 'PDF Receipt'}
                            </span>
                            <span className="hint">{att.attachment_id}</span>
                          </div>
                          <a
                            href={url}
                            target="_blank"
                            rel="noopener noreferrer"
                            className="btn btn-sm"
                          >
                            Download PDF ↗
                          </a>
                        </div>
                      );
                    }
                    if (failedAttachmentIds[att.attachment_id]) {
                      return (
                        <div key={att.attachment_id} className="alert" role="status">
                          Receipt image unavailable.
                        </div>
                      );
                    }
                    const imgIdx = imageAtts.findIndex((a) => a.attachment_id === att.attachment_id);
                    return (
                      <div key={att.attachment_id} className="detail-receipt-row">
                        <button
                          type="button"
                          className="detail-receipt-thumb-btn"
                          aria-label={`View full receipt photo${rawAtts.length > 1 ? ` page ${idx + 1}` : ''} for ${formatExpenseTitle(detail.payee, detail.description)}`}
                          onClick={() => {
                            setReceiptModalIdx(Math.max(0, imgIdx));
                            setReceiptModalOpen(true);
                          }}
                        >
                          <img
                            src={url}
                            alt={`Receipt photo${rawAtts.length > 1 ? ` page ${idx + 1}` : ''} for ${formatExpenseTitle(detail.payee, detail.description)}`}
                            className="detail-receipt-thumb"
                            onError={() =>
                              setFailedAttachmentIds((prev) => ({
                                ...prev,
                                [att.attachment_id]: true,
                              }))
                            }
                          />
                        </button>
                        <span className="hint">
                          {rawAtts.length > 1 ? `Page ${idx + 1} — ` : ''}Click thumbnail to inspect full receipt photo.
                        </span>
                      </div>
                    );
                  })}
                </div>
              )}
            </section>
          );
        })()}

        {detail.items.length > 0 && (
          <div>
            <h3 className="history-heading" style={{ marginBottom: '0.4rem' }}>
              Line Items
            </h3>
            <table className="itemized-table">
              <thead>
                <tr>
                  <th>Item</th>
                  <th>{detail.split_mode === 'itemized' ? 'Assigned' : 'Split'}</th>
                  <th className="num">Qty</th>
                  <th className="num">Total</th>
                </tr>
              </thead>
              <tbody>
                {detail.items.map((it, idx) => {
                  const isProp = it.allocation_mode === 'proportional';
                  const refInfo = it.id ? refundableById[it.id] : undefined;
                  const splitLabel = isProp
                    ? detail.split_mode === 'itemized'
                      ? 'Split proportionally across assigned items'
                      : 'Proportional charge'
                    : detail.split_mode === 'itemized' && it.assigned_user_ids.length > 0
                      ? it.assigned_user_ids
                          .map((id) => memberNameById[id] ?? id)
                          .join(', ')
                      : detail.split_mode === 'personal'
                        ? `Personal (${formatMinor(0, groupCurrency)} balance impact)`
                        : `Split via group rule (${detail.split_mode})`;
                  return (
                    <tr key={it.id ?? idx}>
                      <td>
                        <div className="flex-wrap">
                          <span>{it.name}</span>
                          {isProp && (
                            <span className="badge">Proportional</span>
                          )}
                          {it.category &&
                            (isProp ||
                              it.category.toLowerCase() !== (detail.category || '').toLowerCase()) && (
                              <span className="badge badge-category">
                                {resolveItemIcon('', it.category, groupCategoryIcons)} {it.category}
                              </span>
                            )}
                        </div>
                        {refInfo && (anyItemRefunded || detail.refunds.length > 0) && (
                          <div style={{ marginTop: '0.2rem' }}>
                            {refInfo.remaining_quantity === 0 ? (
                              <span className="badge badge-ok">
                                Refunded (0 remaining)
                              </span>
                            ) : refInfo.refunded_quantity > 0 ? (
                              <span className="badge badge-warn">
                                {refInfo.remaining_quantity} of {refInfo.quantity} remaining
                              </span>
                            ) : (
                              <span className="hint">
                                {refInfo.remaining_quantity} of {refInfo.quantity} remaining
                              </span>
                            )}
                          </div>
                        )}
                      </td>
                      <td className="muted">{splitLabel}</td>
                      <td className="num">{it.quantity}</td>
                      <td className="num">{formatMinor(it.amount_minor, groupCurrency)}</td>
                    </tr>
                  );
                })}
                {detail.tax_minor > 0 && (
                  <tr>
                    <td colSpan={3} className="muted">
                      {detail.split_mode === 'itemized'
                        ? 'Tax (allocated proportionally)'
                        : 'Tax (on receipt)'}
                    </td>
                    <td className="num">{formatMinor(detail.tax_minor, groupCurrency)}</td>
                  </tr>
                )}
                {detail.tip_minor > 0 && (
                  <tr>
                    <td colSpan={3} className="muted">
                      {detail.split_mode === 'itemized'
                        ? 'Tip (allocated proportionally)'
                        : 'Tip (on receipt)'}
                    </td>
                    <td className="num">{formatMinor(detail.tip_minor, groupCurrency)}</td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
        )}

        {detail.refunds.length > 0 && (
          <section className="stack-sm" aria-labelledby="linked-refunds-heading">
            <h3 id="linked-refunds-heading" className="history-heading">
              Linked Refunds ({detail.refunds.length})
            </h3>
            <div className="stack-sm">
              {detail.refunds.map((ref) => {
                const isPending = ref.status === 'pending';
                const creditList = Object.entries(ref.credited_by_user)
                  .filter(([, c]) => c > 0)
                  .sort(([a], [b]) => a.localeCompare(b))
                  .map(([uid, c]) => `${memberNameById[uid] ?? uid} ${formatMinor(c, groupCurrency)}`);

                return (
                  <div
                    key={ref.id}
                    id={`refund-${ref.id}`}
                    data-highlighted={focusRefundId === ref.id ? 'true' : undefined}
                    className={`refund-detail-card ${
                      isPending ? 'refund-detail-pending' : 'refund-detail-confirmed'
                    }`}
                  >
                    <div className="card-main">
                      <div className="card-left">
                        <div className="card-title-row">
                          <span>
                            ↩ {formatRefundTitle(ref.description, formatExpenseTitle(detail.payee, detail.description))}
                          </span>
                          <span
                            className={`badge ${isPending ? 'badge-warn' : 'badge-ok'}`}
                          >
                            {isPending ? 'Pending credit' : 'Confirmed'}
                          </span>
                          <span className="badge">{ref.mode}</span>
                          {ref.is_settled && <span className="badge">Settled</span>}
                        </div>
                        <div className="card-meta">
                          {formatDateWithYear(ref.refund_date)} · Received by{' '}
                          {ref.received_by_user_id === currentUserId
                            ? 'you'
                            : ref.received_by_name ||
                              memberNameById[ref.received_by_user_id] ||
                              'Member'}
                          {ref.note ? ` · ${ref.note}` : ''}
                        </div>
                        {ref.refunded_items.length > 0 && (
                          <div className="card-meta tabular">
                            Items:{' '}
                            {ref.refunded_items
                              .map(
                                (ri) =>
                                  `${ri.quantity}× ${ri.name || 'Item'} (${formatMinor(ri.amount_minor, groupCurrency)})`,
                              )
                              .join(', ')}
                          </div>
                        )}
                        {creditList.length > 0 && (
                          <div className="card-meta tabular">
                            Credited: {creditList.join(' · ')}
                          </div>
                        )}
                      </div>

                      <div className="card-right">
                        <div
                          className={`card-amount tabular ${
                            isPending ? 'muted' : 'tone-pos'
                          }`}
                        >
                          -{formatMinor(ref.amount_minor, groupCurrency)}
                        </div>
                        <div
                          className={`card-net tabular ${
                            isPending
                              ? 'muted'
                              : ref.user_net_minor > 0
                                ? 'tone-pos'
                                : ref.user_net_minor < 0
                                  ? 'tone-neg'
                                  : 'muted'
                          }`}
                        >
                          {isPending
                            ? `${formatMinor(0, groupCurrency)} impact`
                            : `You: ${formatSignedMinor(ref.user_net_minor, groupCurrency)}`}
                        </div>
                      </div>
                    </div>

                    <div className="refund-detail-actions">
                      <CopyLinkButton
                        target={{
                          kind: 'expense',
                          groupId,
                          expenseId,
                          refundId: ref.id,
                        }}
                        ariaLabel={`Copy link to refund ${formatRefundTitle(ref.description, formatExpenseTitle(detail.payee, detail.description))}`}
                      />
                      {!ref.is_settled && isPending && (
                        <button
                          type="button"
                          className="btn btn-primary btn-sm"
                          disabled={offline || mutatingRefundIds.has(ref.id)}
                          title={offline ? 'Requires an internet connection' : undefined}
                          onClick={() => handleConfirmRefund(ref.id)}
                        >
                          {mutatingRefundIds.has(ref.id)
                            ? 'Working…'
                            : 'Confirm credit'}
                        </button>
                      )}
                      {!ref.is_settled && (
                        <button
                          type="button"
                          className="btn btn-danger btn-sm"
                          disabled={offline || mutatingRefundIds.has(ref.id)}
                          title={offline ? 'Requires an internet connection' : undefined}
                          onClick={() => {
                            setDeleteRefundError('');
                            setPendingDeleteRefund(ref);
                          }}
                        >
                          Delete
                        </button>
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          </section>
        )}

        <div className="flex-wrap">
          <span className="hint" style={{ fontWeight: 650 }}>
            Reactions:
          </span>
          <EmojiReactions
            reactions={detail.reactions}
            allowAdd
            disabled={offline}
            onToggle={(emoji, reacted) =>
              handleToggleReaction('expense', detail.id, emoji, reacted)
            }
          />
        </div>

        {/* Comment composer directly above Complete Item History */}
        <form className="comment-composer" onSubmit={handlePostComment}>
          <label htmlFor="detail-comment-input" className="visually-hidden">
            Write a comment
          </label>
          <input
            id="detail-comment-input"
            type="text"
            className="input"
            placeholder={`Write a comment as ${currentUserName}…`}
            value={commentText}
            maxLength={2000}
            aria-invalid="false"
            onChange={(e) => setCommentText(e.target.value)}
          />
          <button
            type="submit"
            className="btn btn-primary"
            disabled={offline || postingComment || !commentText.trim()}
            title={offline ? 'Requires an internet connection' : undefined}
          >
            {postingComment ? 'Posting…' : 'Post'}
          </button>
        </form>
        {offline && (
          <p className="hint" role="status" style={{ margin: '-0.5rem 0 0' }}>
            Offline — reconnect to post your comment.
          </p>
        )}

        <section className="stack-sm" aria-labelledby="item-history-heading">
          <h3 id="item-history-heading" className="history-heading">
            Complete Item History
          </h3>
          <ol className="history-list">
            {detail.history.map((h) => {
              const matchingComment =
                h.event === 'comment'
                  ? detail.comments.find(
                      (c) =>
                        c.id === h.id ||
                        (c.body === h.detail && c.created_at === h.created_at),
                    )
                  : undefined;
              const toneClass =
                h.event === 'settled' ||
                h.event === 'refund_confirmed' ||
                h.event === 'refund_restored' ||
                h.event === 'refund_converted'
                  ? 'tone-pos'
                  : h.event === 'edited' ||
                      h.event === 'refund_created' ||
                      h.event === 'refund_updated'
                    ? 'tone-warn'
                    : h.event === 'deleted' || h.event === 'refund_deleted'
                      ? 'tone-neg'
                      : '';
              const cpSuffix =
                h.checkpoint_label && !h.summary.includes(h.checkpoint_label)
                  ? ` (${h.checkpoint_label})`
                  : '';
              const heading =
                h.event === 'comment'
                  ? `Comment by ${h.actor_name || 'Member'}`
                  : `${h.summary}${cpSuffix}`;
              const editDiffLines =
                h.event === 'edited'
                  ? buildExpenseDiffLines(h.before_json, h.after_json, {
                      members: memberNameById,
                      groupCurrency,
                      headline: h.summary,
                    })
                  : [];
              const isRedundantEditDetail =
                editDiffLines.length > 0 &&
                (h.detail === 'Updated metadata' ||
                  (/^Edited from .+ to .+$/.test(h.detail) && !h.detail.includes('adjustment')));
              const showDetail =
                Boolean(h.detail) &&
                !isRedundantEditDetail &&
                (h.event === 'comment' || h.detail !== h.summary);
              return (
                <li key={`${h.event}-${h.id}`} className="history-item">
                  <div className={`history-item-head ${toneClass}`}>
                    <span className="avatar-inline-meta">
                      <UserAvatar
                        size="sm"
                        user={
                          members.find((m) => m.id === h.actor_user_id) ?? {
                            id: h.actor_user_id || h.actor_name || 'member',
                            name: h.actor_name || 'Member',
                          }
                        }
                      />
                      <span>
                        <time dateTime={h.created_at}>
                          {formatEventDateTime(h.created_at)}
                        </time>{' '}
                        · {heading}
                      </span>
                    </span>
                  </div>
                  {editDiffLines.length > 0 && (
                    <ul className="edit-diff-list">
                      {editDiffLines.map((line) => {
                        const showPrefix = line.text.startsWith(`${line.label}: `);
                        return (
                          <li
                            key={line.key}
                            className={`edit-diff-item${line.financial ? ' edit-diff-item-financial' : ''}`}
                          >
                            {showPrefix ? (
                              <>
                                <span className="edit-diff-label">{line.label}:</span>{' '}
                                <span>{line.value}</span>
                              </>
                            ) : (
                              <span>{line.text}</span>
                            )}
                          </li>
                        );
                      })}
                    </ul>
                  )}
                  {showDetail && (
                    <div className="history-item-detail">{h.detail}</div>
                  )}
                  {matchingComment && (
                    <div style={{ marginTop: '0.25rem' }}>
                      <EmojiReactions
                        reactions={matchingComment.reactions}
                        allowAdd
                        disabled={offline}
                        onToggle={(emoji, reacted) =>
                          handleToggleReaction(
                            'comment',
                            matchingComment.id,
                            emoji,
                            reacted,
                          )
                        }
                      />
                    </div>
                  )}
                </li>
              );
            })}
          </ol>
        </section>
      </article>

      <AddRefundDialog
        open={addRefundOpen}
        onClose={() => setAddRefundOpen(false)}
        groupId={groupId}
        expense={detail}
        members={members}
        currentUserId={currentUserId}
        onCreated={() => {
          setAddRefundOpen(false);
          onMutated();
          void refreshDetail();
        }}
      />

      <ConvertToRefundDialog
        open={convertToRefundOpen && !isDeleted && detail.refunds.length === 0}
        onClose={() => setConvertToRefundOpen(false)}
        groupId={groupId}
        expense={detail}
        members={members}
        onConverted={(result) => {
          setConvertToRefundOpen(false);
          onMutated();
          if (onConvertedToRefund) {
            onConvertedToRefund(result.parent_expense_id, result.refund_id || undefined);
          } else {
            void refreshDetail();
          }
        }}
      />

      <CreateRecurringDialog
        open={createRecurringOpen}
        onClose={() => setCreateRecurringOpen(false)}
        groupId={groupId}
        groupCurrency={groupCurrency}
        members={members}
        groupCategories={categoryList}
        groupCategoryIcons={groupCategoryIcons}
        suggestedTags={suggestedTags}
        currentUserId={currentUserId}
        sourceExpense={detail}
        onCreated={({ rule, linkedExpense }) => {
          setCreateRecurringOpen(false);
          if (linkedExpense) {
            setLastLinkedRule(rule);
            setDetail(linkedExpense);
          } else {
            void refreshDetail();
          }
          onMutated();
        }}
      />

      {(() => {
        const rawAtts = normalizeReceiptAttachments(detail);
        const imageAtts = rawAtts.filter((a) => !isPdfReceiptAtt(a));
        if (imageAtts.length === 0) {
          return null;
        }
        const safeIdx = Math.min(receiptModalIdx, imageAtts.length - 1);
        const activeImg = imageAtts[safeIdx];
        const previewUrl = activeImg.preview_url.startsWith('/api/attachments/')
          ? activeImg.preview_url
          : receiptPreviewUrl(activeImg.receipt_uri);
        const activeFailed = !previewUrl || Boolean(failedAttachmentIds[activeImg.attachment_id]);
        return (
          <ModalDialog
            open={receiptModalOpen && !isDeleted && (imageAtts.length > 1 || !activeFailed)}
            onClose={() => setReceiptModalOpen(false)}
            title={
              imageAtts.length > 1
                ? `Receipt Photo (Image ${safeIdx + 1} of ${imageAtts.length})`
                : 'Receipt Photo'
            }
            subtitle={formatExpenseTitle(detail.payee, detail.description)}
            xl
          >
            <div className="form-stack">
              {activeFailed || !previewUrl ? (
                <div className="alert" role="status">
                  Receipt image unavailable for image {safeIdx + 1}.
                </div>
              ) : (
                <img
                  key={activeImg.attachment_id}
                  src={previewUrl}
                  alt={`Full receipt photo${imageAtts.length > 1 ? ` ${safeIdx + 1} of ${imageAtts.length}` : ''} for ${formatExpenseTitle(detail.payee, detail.description)}`}
                  className="detail-receipt-full-img"
                  onError={() => {
                    setFailedAttachmentIds((prev) => ({
                      ...prev,
                      [activeImg.attachment_id]: true,
                    }));
                    if (imageAtts.length <= 1) {
                      setReceiptModalOpen(false);
                    }
                  }}
                />
              )}
              <div className="form-actions">
                {imageAtts.length > 1 && (
                  <div className="flex-wrap" style={{ marginInlineEnd: 'auto' }}>
                    <button
                      type="button"
                      className="btn"
                      disabled={safeIdx <= 0}
                      onClick={() => setReceiptModalIdx((i) => Math.max(0, i - 1))}
                    >
                      ← Prev
                    </button>
                    <span className="hint mono" aria-live="polite">
                      Image {safeIdx + 1} of {imageAtts.length}
                    </span>
                    <button
                      type="button"
                      className="btn"
                      disabled={safeIdx >= imageAtts.length - 1}
                      onClick={() =>
                        setReceiptModalIdx((i) => Math.min(imageAtts.length - 1, i + 1))
                      }
                    >
                      Next →
                    </button>
                  </div>
                )}
                {!activeFailed && previewUrl && (
                  <a
                    href={previewUrl}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="btn"
                  >
                    Open in new tab ↗
                  </a>
                )}
                <button
                  type="button"
                  className="btn btn-primary"
                  onClick={() => setReceiptModalOpen(false)}
                >
                  Done
                </button>
              </div>
            </div>
          </ModalDialog>
        );
      })()}

      <ConfirmDialog
        open={confirmDeleteExpenseOpen && !isDeleted}
        title="Delete expense?"
        description={
          <>
            Delete <strong>{expenseTitle}</strong> ({formatMinor(detail.amount_minor, groupCurrency)})?{' '}
            {detail.latest_snapshot || detail.settlement_status === 'settled'
              ? 'Because this expense is already settled, deleting it will create an adjustment/reversal in the open cycle.'
              : detail.settlement_status === 'partially_settled'
                ? 'Because this expense is partially settled, deleting it will create an adjustment/reversal in the open cycle.'
                : 'This will remove the expense and update group balances.'}{' '}
            You can restore it afterwards.
          </>
        }
        confirmLabel="Delete Expense"
        confirmVariant="danger"
        busy={mutatingDelete}
        busyLabel="Deleting…"
        confirmDisabled={offline}
        confirmDisabledTitle="Requires an internet connection"
        error={deleteExpenseError}
        onConfirm={handleDeleteOrRestore}
        onCancel={() => {
          setConfirmDeleteExpenseOpen(false);
          setDeleteExpenseError('');
        }}
      />

      <ConfirmDialog
        open={pendingDeleteRefund !== null}
        title="Delete refund?"
        description={
          pendingDeleteRefund ? (
            <>
              Delete{' '}
              <strong>
                {formatRefundTitle(pendingDeleteRefund.description, expenseTitle)}
              </strong>{' '}
              ({formatMinor(pendingDeleteRefund.amount_minor, groupCurrency)})?{' '}
              {pendingDeleteRefund.status === 'pending'
                ? 'This will remove the pending refund from this expense.'
                : 'This will remove the refund credit from the group balance.'}{' '}
              You can restore it from the Activity Log undo if needed.
            </>
          ) : null
        }
        confirmLabel="Delete Refund"
        confirmVariant="danger"
        busy={pendingDeleteRefund ? mutatingRefundIds.has(pendingDeleteRefund.id) : false}
        busyLabel="Deleting…"
        confirmDisabled={offline}
        confirmDisabledTitle="Requires an internet connection"
        error={deleteRefundError}
        onConfirm={() => {
          if (pendingDeleteRefund) {
            void handleDeleteRefund(pendingDeleteRefund.id);
          }
        }}
        onCancel={() => {
          setPendingDeleteRefund(null);
          setDeleteRefundError('');
        }}
      />

      <ConfirmDialog
        open={confirmUnlinkRuleOpen && Boolean(linkedRuleId) && !isDeleted}
        title="Unlink recurring bill?"
        description={
          <>
            Unlink <strong>{expenseTitle}</strong> from <strong>{linkedRuleTitle}</strong>? The
            expense itself and group balances are untouched, and you can re-link it later.
          </>
        }
        confirmLabel="Unlink"
        confirmVariant="danger"
        busy={mutatingRecurringLink}
        busyLabel="Unlinking…"
        confirmDisabled={offline}
        confirmDisabledTitle="Requires an internet connection"
        error={unlinkRuleError}
        onConfirm={handleUnlinkRule}
        onCancel={() => {
          setConfirmUnlinkRuleOpen(false);
          setUnlinkRuleError('');
        }}
      />

      <DiscardChangesDialog
        open={pendingDiscardAction !== null}
        onKeepEditing={() => setPendingDiscardAction(null)}
        onDiscard={() => {
          const action = pendingDiscardAction;
          closeEditMode();
          if (action === 'back') {
            onBack();
          }
        }}
      />
    </div>
  );
}
