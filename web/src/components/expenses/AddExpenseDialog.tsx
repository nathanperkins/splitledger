import { useEffect, useRef, useState, type FormEvent } from 'react';
import {
  api,
  type DuplicateMatchDTO,
  type EditPreviewResponse,
  type ExpenseDetailDTO,
  type ExpenseEditFields,
  type GroupDetailDTO,
} from '../../api/client';
import { resolveCategoryIcon } from '../../lib/categories';
import { todayPlainDate } from '../../lib/dates';
import {
  clearExpenseDraft,
  loadExpenseDraft,
  saveExpenseDraft,
  type ExpenseDraftPayload,
} from '../../lib/expenseDraft';
import {
  convertMinorWithRate,
  currencyInputMode,
  currencyInputPlaceholder,
  currencyLabel,
  currencySymbol,
  formatMinor,
  isValidPositiveDecimalRate,
  minorToInputValue,
  normalizeCurrency,
  parseDecimalToMinor,
  SUPPORTED_CURRENCIES,
  type SupportedCurrency,
} from '../../lib/money';
import { isNetworkError } from '../../lib/offlineCache';
import {
  enqueueExpense,
  generateIdempotencyKey,
  updateQueuedExpense,
  type QueuedExpenseItem,
} from '../../lib/offlineQueue';
import {
  formatFrequencyNextHint,
  formatFrequencyWeekdayLabel,
  formatWeekdayFromISO,
  RECURRING_FREQUENCY_OPTIONS,
  type RecurringFrequency,
} from '../../lib/recurring';
import { defaultSplitRatioLabel } from '../ledger/BalanceCard';
import { DiscardChangesDialog } from '../ui/ConfirmDialog';
import {
  DuplicateWarningBanner,
  ReplaceExpenseConfirmPanel,
  useDuplicateCheck,
  type ReplacePreviewValues,
} from './DuplicateWarningBanner';
import { EmojiField } from '../ui/EmojiPicker';
import { FxRateFields, useFxRate } from './FxRateFields';
import {
  compileMetadataDraft,
  createMetadataPairsFromRecord,
  MetadataPairsEditor,
  serializeMetadataPairs,
  type MetadataPairRow,
} from './MetadataPairsEditor';
import { ModalDialog } from '../ui/ModalDialog';
import {
  applyGroupDefaultToDraft,
  buildDuplicateExpenseDraft,
  compileSplitDraft,
  compileStoredItems,
  computeItemizedGrandTotalMinor,
  createInitialSplitDraft,
  serializeSplitDraft,
  SplitEditor,
  StoredLineItemsSection,
  switchSplitDraftMode,
  type SplitDraftState,
  type SplitMode,
} from './SplitEditor';
import { parseTagsText, TagsAutocompleteInput } from './TagsAutocompleteInput';

interface AddExpenseDialogProps {
  open: boolean;
  onClose: () => void;
  group: GroupDetailDTO;
  currentUserId: string;
  suggestedTags?: string[];
  suggestedMetadataKeys?: string[];
  duplicateExpense?: ExpenseDetailDTO | null;
  editingQueuedItem?: QueuedExpenseItem | null;
  sessionKey?: number;
  readOnlyOffline?: boolean;
  onCreated: (created: ExpenseDetailDTO) => void;
  onQueued?: (item: QueuedExpenseItem, mode: 'created' | 'updated') => void;
}

function buildDefaultSplitDraft(group: GroupDetailDTO): SplitDraftState {
  const mode = (group.default_split_mode || 'equal') as SplitMode;
  return createInitialSplitDraft(group.members, mode, {
    participants: group.default_split_config.participants,
    percents: group.default_split_config.percents,
    shares: group.default_split_config.shares,
    currency: normalizeCurrency(group.currency),
  });
}

function buildSplitDraftFromQueuedPayload(
  item: QueuedExpenseItem,
  group: GroupDetailDTO,
  groupCurrency: SupportedCurrency,
): { overrideSplit: boolean; splitDraft: SplitDraftState } {
  const payload = item.payload;
  const itemCurrency = normalizeCurrency(payload.currency ?? groupCurrency);
  const exactCurrency = item.fxPending ? itemCurrency : groupCurrency;
  const hasExplicitMode = Boolean(payload.split_mode);
  const rawMode = (payload.split_mode ?? group.default_split_mode ?? 'equal') as SplitMode;
  const base = createInitialSplitDraft(group.members, rawMode, {
    participants: group.default_split_config.participants,
    percents: group.default_split_config.percents,
    shares: group.default_split_config.shares,
    currency: groupCurrency,
  });

  if (Array.isArray(payload.participants)) {
    base.participants = [...payload.participants];
  }
  if (payload.percents) {
    const next: Record<string, string> = { ...base.percents };
    for (const [uid, val] of Object.entries(payload.percents)) {
      next[uid] = String(val);
    }
    base.percents = next;
  }
  if (payload.exact_minor) {
    const next: Record<string, string> = { ...base.exacts };
    for (const [uid, val] of Object.entries(payload.exact_minor)) {
      next[uid] = minorToInputValue(val, exactCurrency);
    }
    base.exacts = next;
  }
  if (payload.shares) {
    const next: Record<string, string> = {};
    for (const m of group.members) {
      next[m.id] = '0';
    }
    for (const [uid, val] of Object.entries(payload.shares)) {
      next[uid] = String(val);
    }
    base.shares = next;
  }
  if (Array.isArray(payload.items) && payload.items.length > 0) {
    base.items = payload.items.map((it, idx) => ({
      id: it.id,
      key: `queued-item-${idx}-${it.id ?? it.name}`,
      name: it.name,
      dollars: minorToInputValue(it.amount_minor, groupCurrency),
      quantity: String(it.quantity ?? 1),
      assignedUserIds: Array.isArray(it.assigned_user_ids) ? [...it.assigned_user_ids] : [],
      category: it.category || undefined,
      allocationMode: it.allocation_mode === 'proportional' ? 'proportional' : 'assigned',
    }));
    base.taxDollars =
      typeof payload.tax_minor === 'number' && payload.tax_minor > 0
        ? minorToInputValue(payload.tax_minor, groupCurrency)
        : '';
    base.tipDollars =
      typeof payload.tip_minor === 'number' && payload.tip_minor > 0
        ? minorToInputValue(payload.tip_minor, groupCurrency)
        : '';
    base.includeItems = rawMode !== 'itemized';
  }
  return { overrideSplit: hasExplicitMode, splitDraft: base };
}

export function AddExpenseDialog({
  open,
  onClose,
  group,
  currentUserId,
  suggestedTags = [],
  suggestedMetadataKeys = [],
  duplicateExpense = null,
  editingQueuedItem = null,
  sessionKey = 0,
  readOnlyOffline = false,
  onCreated,
  onQueued,
}: AddExpenseDialogProps) {
  const [submitting, setSubmitting] = useState(false);
  const [isDirty, setIsDirty] = useState(false);
  const [confirmDiscardOpen, setConfirmDiscardOpen] = useState(false);

  useEffect(() => {
    if (!open) {
      setSubmitting(false);
      setIsDirty(false);
      setConfirmDiscardOpen(false);
    }
  }, [open, group.id]);

  const requestClose = () => {
    if (submitting) {
      return;
    }
    if (isDirty) {
      setConfirmDiscardOpen(true);
      return;
    }
    onClose();
  };

  const isDuplicate = duplicateExpense !== null;
  const isEditingQueued = editingQueuedItem !== null;

  return (
    <>
      <ModalDialog
        open={open}
        dirty={isDirty}
        disableClose={submitting}
        onCloseRequest={requestClose}
        onClose={() => {
          if (!submitting) {
            setIsDirty(false);
            setConfirmDiscardOpen(false);
            onClose();
          }
        }}
        title={
          isEditingQueued
            ? 'Edit Queued Expense'
            : isDuplicate
              ? 'Duplicate Expense'
              : readOnlyOffline
                ? 'Add Expense (Offline)'
                : 'Add Expense'
        }
        subtitle={
          isEditingQueued
            ? editingQueuedItem.errorMessage
              ? `Last sync error: ${editingQueuedItem.errorMessage}`
              : 'Saved offline — update details and save to retry sync.'
            : isDuplicate
              ? 'Review and edit before saving — nothing is saved automatically.'
              : readOnlyOffline
                ? 'Offline — expense will be queued on this device and synced automatically.'
                : `Group default: ${defaultSplitRatioLabel(group)} (can override in More options)`
        }
        wide
      >
        {open && (
          <AddExpenseForm
            key={`${group.id}:${sessionKey}:${editingQueuedItem?.id ?? duplicateExpense?.id ?? 'new'}`}
            group={group}
            currentUserId={currentUserId}
            suggestedTags={suggestedTags}
            suggestedMetadataKeys={suggestedMetadataKeys}
            duplicateExpense={duplicateExpense}
            editingQueuedItem={editingQueuedItem}
            readOnlyOffline={readOnlyOffline}
            onSubmittingChange={setSubmitting}
            onDirtyChange={setIsDirty}
            onCancel={requestClose}
            onCreated={(created) => {
              clearExpenseDraft(currentUserId, group.id);
              setIsDirty(false);
              setConfirmDiscardOpen(false);
              onCreated(created);
            }}
            onQueued={(item, mode) => {
              if (mode === 'created' && !isDuplicate) {
                clearExpenseDraft(currentUserId, group.id);
              }
              setIsDirty(false);
              setConfirmDiscardOpen(false);
              onQueued?.(item, mode);
            }}
          />
        )}
      </ModalDialog>
      <DiscardChangesDialog
        open={open && confirmDiscardOpen}
        onKeepEditing={() => setConfirmDiscardOpen(false)}
        onDiscard={() => {
          if (!isDuplicate && !isEditingQueued) {
            clearExpenseDraft(currentUserId, group.id);
          }
          setConfirmDiscardOpen(false);
          setIsDirty(false);
          onClose();
        }}
      />
    </>
  );
}

function AddExpenseForm({
  group,
  currentUserId,
  suggestedTags,
  suggestedMetadataKeys,
  duplicateExpense,
  editingQueuedItem,
  readOnlyOffline,
  onSubmittingChange,
  onDirtyChange,
  onCancel,
  onCreated,
  onQueued,
}: {
  group: GroupDetailDTO;
  currentUserId: string;
  suggestedTags: string[];
  suggestedMetadataKeys: string[];
  duplicateExpense: ExpenseDetailDTO | null;
  editingQueuedItem: QueuedExpenseItem | null;
  readOnlyOffline: boolean;
  onSubmittingChange: (submitting: boolean) => void;
  onDirtyChange: (dirty: boolean) => void;
  onCancel: () => void;
  onCreated: (created: ExpenseDetailDTO) => void;
  onQueued: (item: QueuedExpenseItem, mode: 'created' | 'updated') => void;
}) {
  const groupCurrency = normalizeCurrency(group.currency);
  const queuedPayload = editingQueuedItem?.payload ?? null;
  const [pendingDraft, setPendingDraft] = useState<ExpenseDraftPayload | null>(() =>
    duplicateExpense || editingQueuedItem ? null : loadExpenseDraft(currentUserId, group.id),
  );
  const [prefill] = useState(() => {
    if (!duplicateExpense || editingQueuedItem) {
      return null;
    }
    const defaultSplitMode = (
      ['equal', 'percent', 'shares'].includes(group.default_split_mode)
        ? group.default_split_mode
        : 'equal'
    ) as 'equal' | 'percent' | 'shares';
    return buildDuplicateExpenseDraft(
      duplicateExpense,
      {
        currency: groupCurrency,
        members: group.members,
        categories: group.categories,
        defaultSplitMode,
        defaultSplitConfig: group.default_split_config,
        defaultSplitLabel: defaultSplitRatioLabel(group),
      },
      currentUserId,
      todayPlainDate(),
    );
  });
  const [queuedSplitInit] = useState(() =>
    editingQueuedItem
      ? buildSplitDraftFromQueuedPayload(editingQueuedItem, group, groupCurrency)
      : null,
  );
  const initialQueuedCurrency = queuedPayload
    ? normalizeCurrency(queuedPayload.currency ?? groupCurrency)
    : null;
  const [payee, setPayee] = useState(() => queuedPayload?.payee ?? prefill?.payee ?? '');
  const [description, setDescription] = useState(
    () => queuedPayload?.description ?? prefill?.description ?? '',
  );
  const [icon, setIcon] = useState(() => queuedPayload?.icon ?? prefill?.icon ?? '');
  const [iconTouched, setIconTouched] = useState(() =>
    Boolean((queuedPayload?.icon ?? prefill?.icon ?? '').trim()),
  );
  const [category, setCategory] = useState(() => queuedPayload?.category ?? prefill?.category ?? '');
  const [suggestedCategory, setSuggestedCategory] = useState('');
  const [tagsText, setTagsText] = useState(() =>
    queuedPayload?.tags?.length ? queuedPayload.tags.join(', ') : prefill?.tagsText ?? '',
  );
  const [tagsTouched, setTagsTouched] = useState(() =>
    Boolean(queuedPayload?.tags?.length || prefill?.tagsText.trim()),
  );
  const [expenseDate, setExpenseDate] = useState(
    () => queuedPayload?.expense_date ?? prefill?.expenseDate ?? todayPlainDate(),
  );
  const [currency, setCurrency] = useState<SupportedCurrency>(() =>
    normalizeCurrency(initialQueuedCurrency ?? prefill?.currency ?? groupCurrency),
  );
  const [manualRate, setManualRate] = useState(() => queuedPayload?.fx_rate ?? '');
  const [fetchRateOnSync, setFetchRateOnSync] = useState(() => {
    if (editingQueuedItem) {
      return Boolean(editingQueuedItem.fxPending || (!queuedPayload?.fx_rate && initialQueuedCurrency && initialQueuedCurrency !== groupCurrency));
    }
    return readOnlyOffline;
  });
  const [amountDollars, setAmountDollars] = useState(() => {
    if (queuedPayload && initialQueuedCurrency) {
      if (queuedPayload.split_mode === 'itemized' && !queuedPayload.amount_minor) {
        return '';
      }
      return queuedPayload.amount_minor
        ? minorToInputValue(queuedPayload.amount_minor, initialQueuedCurrency)
        : '';
    }
    return prefill?.amountDollars ?? '';
  });
  const [paidBy, setPaidBy] = useState(() => {
    if (queuedPayload?.paid_by_user_id && group.members.some((m) => m.id === queuedPayload.paid_by_user_id)) {
      return queuedPayload.paid_by_user_id;
    }
    return prefill?.paidBy ?? currentUserId;
  });
  const [overrideSplit, setOverrideSplit] = useState(
    () => queuedSplitInit?.overrideSplit ?? prefill?.overrideSplit ?? false,
  );
  const [splitDraft, setSplitDraft] = useState<SplitDraftState>(() =>
    queuedSplitInit
      ? queuedSplitInit.splitDraft
      : prefill
        ? prefill.splitDraft
        : buildDefaultSplitDraft(group),
  );
  const [comment, setComment] = useState(() => queuedPayload?.comment ?? '');
  const [metadataPairs, setMetadataPairs] = useState<MetadataPairRow[]>(() =>
    queuedPayload?.metadata
      ? createMetadataPairsFromRecord(queuedPayload.metadata)
      : prefill
        ? createMetadataPairsFromRecord(prefill.metadata)
        : [],
  );
  const [repeatMonthly, setRepeatMonthly] = useState(() => Boolean(queuedPayload?.repeat_monthly));
  const [repeatFrequency, setRepeatFrequency] = useState<RecurringFrequency>(
    () => (queuedPayload?.recurring_frequency as RecurringFrequency | undefined) ?? 'monthly',
  );
  const [moreOptionsOpen, setMoreOptionsOpen] = useState(() =>
    Boolean(
      queuedSplitInit?.overrideSplit ||
        queuedPayload?.comment ||
        queuedPayload?.repeat_monthly ||
        (initialQueuedCurrency && initialQueuedCurrency !== groupCurrency) ||
        (queuedPayload?.metadata && Object.keys(queuedPayload.metadata).length > 0) ||
        (queuedPayload?.items && queuedPayload.items.length > 0) ||
        prefill?.openMoreOptions,
    ),
  );
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');
  const [missingNameError, setMissingNameError] = useState(false);
  const [replacingId, setReplacingId] = useState<string | null>(null);
  const [replaceState, setReplaceState] = useState<{
    existing: ExpenseDetailDTO;
    patchBody: ExpenseEditFields;
    incoming: ReplacePreviewValues;
    preview: EditPreviewResponse | null;
    previewError: string;
    submitError: string;
  } | null>(null);

  const handleRestoreDraft = () => {
    if (!pendingDraft) {
      return;
    }
    setPayee(pendingDraft.payee);
    setDescription(pendingDraft.description);
    setIcon(pendingDraft.icon);
    setIconTouched(pendingDraft.iconTouched);
    setCategory(pendingDraft.category);
    setTagsText(pendingDraft.tagsText);
    setTagsTouched(pendingDraft.tagsTouched);
    setExpenseDate(pendingDraft.expenseDate);
    setCurrency(normalizeCurrency(pendingDraft.currency));
    setManualRate(pendingDraft.manualRate);
    setAmountDollars(pendingDraft.amountDollars);
    const validPaidBy = group.members.some((m) => m.id === pendingDraft.paidBy)
      ? pendingDraft.paidBy
      : currentUserId;
    setPaidBy(validPaidBy);
    setOverrideSplit(pendingDraft.overrideSplit);
    setSplitDraft(pendingDraft.splitDraft);
    setComment(pendingDraft.comment);
    setMetadataPairs(Array.isArray(pendingDraft.metadataPairs) ? pendingDraft.metadataPairs : []);
    setRepeatMonthly(Boolean(pendingDraft.repeatMonthly));
    setRepeatFrequency(pendingDraft.repeatFrequency ?? 'monthly');
    setMoreOptionsOpen(
      Boolean(
        pendingDraft.moreOptionsOpen ||
          pendingDraft.overrideSplit ||
          pendingDraft.comment ||
          pendingDraft.repeatMonthly ||
          (pendingDraft.currency && pendingDraft.currency !== groupCurrency) ||
          (Array.isArray(pendingDraft.metadataPairs) && pendingDraft.metadataPairs.length > 0),
      ),
    );
    setPendingDraft(null);
    setError('');
  };

  const handleDiscardSavedDraft = () => {
    clearExpenseDraft(currentUserId, group.id);
    setPendingDraft(null);
  };

  const expandIfHiddenFieldError = (message: string) => {
    if (
      /(?:^|[^a-z0-9])(?:currency|exchange rate|fx|fx_rate(?:_date)?|icon|emoji|tags?|split|percents?|shares?|exact|itemized|items?|tax|tip|tax_minor|tip_minor|amount_minor|assignees?|comment|metadata|repeat|repeat_monthly|recurring|recurring_frequency|frequency)(?:$|[^a-z0-9])/i.test(
        message,
      )
    ) {
      setMoreOptionsOpen(true);
    }
  };

  const isForeign = currency !== groupCurrency;
  const fx = useFxRate(
    currency,
    groupCurrency,
    expenseDate,
    isForeign && !readOnlyOffline && !fetchRateOnSync,
  );

  const submittingRef = useRef(false);
  const replacingRef = useRef(false);
  const replaceSeqRef = useRef(0);
  const replaceAbortRef = useRef<AbortController | null>(null);
  const mountedRef = useRef(true);
  const payeeInputRef = useRef<HTMLInputElement>(null);
  const formRef = useRef<HTMLFormElement>(null);
  const moreOptionsPanelRef = useRef<HTMLDivElement>(null);
  const pendingInvalidTargetRef = useRef<
    HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement | null
  >(null);
  const activeGroupIdRef = useRef(group.id);
  activeGroupIdRef.current = group.id;

  useEffect(() => {
    if (!moreOptionsOpen) {
      return;
    }
    const target = pendingInvalidTargetRef.current;
    if (!target) {
      return;
    }
    pendingInvalidTargetRef.current = null;
    if (!moreOptionsPanelRef.current?.contains(target)) {
      return;
    }
    target.focus();
    target.reportValidity();
  }, [moreOptionsOpen]);

  const handleFormInvalidCapture = (e: FormEvent<HTMLFormElement>) => {
    if (moreOptionsOpen) {
      return;
    }
    const target = e.target;
    const panel = moreOptionsPanelRef.current;
    if (
      !(
        target instanceof HTMLInputElement ||
        target instanceof HTMLSelectElement ||
        target instanceof HTMLTextAreaElement
      ) ||
      !panel?.contains(target)
    ) {
      return;
    }
    // Suppress browser "An invalid form control is not focusable" failure on hidden controls.
    e.preventDefault();
    const form = formRef.current;
    const hasVisibleInvalid = form
      ? Array.from(form.elements).some(
          (el) =>
            !panel.contains(el) &&
            'willValidate' in el &&
            (el as HTMLInputElement).willValidate &&
            !(el as HTMLInputElement).validity.valid,
        )
      : false;
    if (hasVisibleInvalid || pendingInvalidTargetRef.current) {
      return;
    }
    pendingInvalidTargetRef.current = target;
    setMoreOptionsOpen(true);
  };

  useEffect(() => {
    onSubmittingChange(submitting);
  }, [submitting, onSubmittingChange]);

  const serializeAddExpenseForm = (vals: {
    payee: string;
    description: string;
    icon: string;
    iconTouched: boolean;
    category: string;
    tagsText: string;
    tagsTouched: boolean;
    expenseDate: string;
    currency: SupportedCurrency;
    manualRate: string;
    fetchRateOnSync: boolean;
    amountDollars: string;
    paidBy: string;
    overrideSplit: boolean;
    splitDraft: SplitDraftState;
    comment: string;
    metadataPairs: MetadataPairRow[];
    repeatMonthly: boolean;
    repeatFrequency: RecurringFrequency;
  }) =>
    JSON.stringify({
      payee: vals.payee,
      description: vals.description,
      icon: vals.iconTouched ? vals.icon : '',
      category: vals.category,
      tagsText: vals.tagsTouched ? vals.tagsText : '',
      expenseDate: vals.expenseDate,
      currency: vals.currency,
      manualRate: vals.manualRate,
      fetchRateOnSync: vals.fetchRateOnSync,
      amountDollars: vals.amountDollars,
      paidBy: vals.paidBy,
      overrideSplit: vals.overrideSplit,
      split: vals.overrideSplit
        ? serializeSplitDraft(vals.splitDraft)
        : vals.splitDraft.includeItems
          ? JSON.stringify({
              includeItems: true,
              items: vals.splitDraft.items.map((it) => ({
                name: it.name,
                dollars: it.dollars,
                quantity: it.quantity,
                category: (it.category ?? '').trim(),
                allocationMode: it.allocationMode ?? 'assigned',
              })),
              taxDollars: vals.splitDraft.taxDollars.trim(),
              tipDollars: vals.splitDraft.tipDollars.trim(),
            })
          : '',
      comment: vals.comment,
      metadata: serializeMetadataPairs(vals.metadataPairs),
      repeatMonthly: vals.repeatMonthly,
      repeatFrequency: vals.repeatMonthly ? vals.repeatFrequency : '',
    });

  const [initialSnapshot] = useState(() =>
    serializeAddExpenseForm({
      payee,
      description,
      icon,
      iconTouched,
      category,
      tagsText,
      tagsTouched,
      expenseDate,
      currency,
      manualRate,
      fetchRateOnSync,
      amountDollars,
      paidBy,
      overrideSplit,
      splitDraft,
      comment,
      metadataPairs,
      repeatMonthly,
      repeatFrequency,
    }),
  );

  const currentSnapshot = serializeAddExpenseForm({
    payee,
    description,
    icon,
    iconTouched,
    category,
    tagsText,
    tagsTouched,
    expenseDate,
    currency,
    manualRate,
    fetchRateOnSync,
    amountDollars,
    paidBy,
    overrideSplit,
    splitDraft,
    comment,
    metadataPairs,
    repeatMonthly,
    repeatFrequency,
  });

  useEffect(() => {
    onDirtyChange(currentSnapshot !== initialSnapshot);
  }, [currentSnapshot, initialSnapshot, onDirtyChange]);

  const draftPayloadRef = useRef<Omit<ExpenseDraftPayload, 'version' | 'savedAt'> | null>(null);
  const isDirtyDraft = !duplicateExpense && !editingQueuedItem && currentSnapshot !== initialSnapshot;
  if (isDirtyDraft) {
    draftPayloadRef.current = {
      payee,
      description,
      icon,
      iconTouched,
      category,
      tagsText,
      tagsTouched,
      expenseDate,
      currency,
      manualRate,
      amountDollars,
      paidBy,
      overrideSplit,
      splitDraft,
      comment,
      metadataPairs,
      repeatMonthly,
      repeatFrequency,
      moreOptionsOpen,
    };
  } else {
    draftPayloadRef.current = null;
  }

  // Persist new-expense drafts with debounce; never overwrite an existing prompt until the user edits.
  useEffect(() => {
    if (duplicateExpense || editingQueuedItem || !isDirtyDraft) {
      return;
    }
    if (pendingDraft) {
      setPendingDraft(null);
    }
    const timer = window.setTimeout(() => {
      if (draftPayloadRef.current) {
        saveExpenseDraft(currentUserId, group.id, draftPayloadRef.current);
      }
    }, 250);
    return () => window.clearTimeout(timer);
  }, [
    duplicateExpense,
    editingQueuedItem,
    isDirtyDraft,
    currentSnapshot,
    moreOptionsOpen,
    currentUserId,
    group.id,
    pendingDraft,
  ]);

  useEffect(() => {
    if (duplicateExpense || editingQueuedItem) {
      return;
    }
    const flush = () => {
      if (draftPayloadRef.current) {
        saveExpenseDraft(currentUserId, group.id, draftPayloadRef.current);
      }
    };
    const onVisibilityChange = () => {
      if (document.visibilityState === 'hidden') {
        flush();
      }
    };
    window.addEventListener('pagehide', flush);
    document.addEventListener('visibilitychange', onVisibilityChange);
    return () => {
      window.removeEventListener('pagehide', flush);
      document.removeEventListener('visibilitychange', onVisibilityChange);
    };
  }, [duplicateExpense, editingQueuedItem, currentUserId, group.id]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      replaceSeqRef.current += 1;
      replaceAbortRef.current?.abort();
      replaceAbortRef.current = null;
    };
  }, []);

  const isItemized = !isForeign && overrideSplit && splitDraft.mode === 'itemized';
  const itemizedTotal = isItemized
    ? computeItemizedGrandTotalMinor(splitDraft, groupCurrency)
    : null;
  const inputAmountMinor = isItemized ? null : parseDecimalToMinor(amountDollars, currency);

  const hasManualRate = manualRate.trim() !== '';
  const manualRateValid = !hasManualRate || isValidPositiveDecimalRate(manualRate);
  const isForeignPendingFx =
    isForeign && (readOnlyOffline || Boolean(editingQueuedItem)) && fetchRateOnSync && !hasManualRate;
  const activeRate = hasManualRate
    ? manualRateValid
      ? manualRate.trim()
      : null
    : fx.fetchedRate?.rate ?? null;
  const convertedCanonicalMinor = isForeign
    ? inputAmountMinor !== null && inputAmountMinor > 0 && activeRate
      ? convertMinorWithRate(inputAmountMinor, currency, groupCurrency, activeRate)
      : null
    : inputAmountMinor;
  const canonicalAmountMinor = isItemized ? itemizedTotal : convertedCanonicalMinor;
  const splitAmountMinor = isForeignPendingFx ? inputAmountMinor : canonicalAmountMinor;
  const splitCurrency = isForeignPendingFx ? currency : groupCurrency;

  const handleCurrencyChange = (nextCurrency: SupportedCurrency) => {
    if (nextCurrency !== currency) {
      setAmountDollars('');
    }
    setCurrency(nextCurrency);
    setManualRate('');
    setFetchRateOnSync(readOnlyOffline || Boolean(editingQueuedItem));
    setError('');
    if (nextCurrency !== groupCurrency) {
      setRepeatMonthly(false);
      if (splitDraft.mode === 'itemized') {
        setSplitDraft((prev) =>
          switchSplitDraftMode(prev, 'equal', group.members, { currency: groupCurrency }),
        );
      }
    }
  };

  const dupCheck = useDuplicateCheck({
    groupId: group.id,
    payee,
    description,
    expenseDate,
    amountMinor: canonicalAmountMinor,
    enabled: !readOnlyOffline && !editingQueuedItem,
  });

  // Auto-suggest category, tags & icon as payee or description is typed (description beats payee).
  useEffect(() => {
    if (duplicateExpense !== null || editingQueuedItem !== null || readOnlyOffline) {
      return;
    }
    const p = payee.trim();
    const q = description.trim();
    if (p.length < 3 && q.length < 3) {
      setSuggestedCategory('');
      if (!tagsTouched) {
        setTagsText('');
      }
      if (!iconTouched) {
        setIcon('');
      }
      return;
    }
    if (tagsTouched && iconTouched && category !== '') {
      return;
    }
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      api
        .suggestTags(group.id, q, controller.signal, p)
        .then((res) => {
          if (controller.signal.aborted) {
            return;
          }
          const nextSuggestedCategory = res.category ?? '';
          setSuggestedCategory(nextSuggestedCategory);
          if (!tagsTouched) {
            const effectiveCat = (category || nextSuggestedCategory).trim().replace(/^#+/, '').toLowerCase();
            const effectiveSlug = effectiveCat.split(/\s+/).filter(Boolean).join('-');
            const filteredTags = res.tags.filter((t) => {
              const norm = t.trim().replace(/^#+/, '').toLowerCase();
              const slug = norm.split(/\s+/).filter(Boolean).join('-');
              return !effectiveCat || (norm !== effectiveCat && slug !== effectiveSlug);
            });
            setTagsText(filteredTags.join(', '));
          }
        })
        .catch(() => {
          // Non-critical autocomplete hint
        });
    }, 250);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [group.id, payee, description, tagsTouched, iconTouched, category, duplicateExpense, editingQueuedItem, readOnlyOffline]);

  const validateForeignRate = (): string | null => {
    if (!isForeign) {
      return null;
    }
    if (hasManualRate && !manualRateValid) {
      return 'Enter a valid positive decimal exchange rate.';
    }
    if (isForeignPendingFx) {
      return null;
    }
    if (!activeRate) {
      if (readOnlyOffline || editingQueuedItem) {
        return 'Enter a manual exchange rate or enable "Fetch exchange rate on sync".';
      }
      return fx.error
        ? 'Exchange rate lookup failed — enter a manual rate override to continue.'
        : 'Waiting for exchange rate lookup. Please wait or enter a manual rate override.';
    }
    if (inputAmountMinor !== null && inputAmountMinor > 0 && (convertedCanonicalMinor === null || convertedCanonicalMinor <= 0)) {
      return `Converted amount rounds to ${formatMinor(0, groupCurrency)} and cannot be saved.`;
    }
    return null;
  };

  const submitOrQueueExpense = async (
    targetGroupId: string,
    body: Parameters<typeof api.createExpense>[1],
    fxPending: boolean,
  ) => {
    if (editingQueuedItem) {
      const prevItems = updateQueuedExpense(currentUserId, editingQueuedItem.id, {
        payload: body,
        groupCurrency,
        fxPending,
        status: 'pending',
        errorMessage: undefined,
      });
      const updated = prevItems.find((it) => it.id === editingQueuedItem.id);
      if (updated && updated.status === 'pending' && !updated.errorMessage) {
        onQueued(updated, 'updated');
      } else {
        setError('Could not update queued expense (device storage may be full or disabled).');
      }
      return;
    }

    const idempotencyKey = generateIdempotencyKey();

    const queueLocally = (
      queuedBody: Parameters<typeof api.createExpense>[1],
      queuedFxPending: boolean,
    ) => {
      const res = enqueueExpense({
        id: idempotencyKey,
        userId: currentUserId,
        groupId: targetGroupId,
        payload: queuedBody,
        groupCurrency,
        fxPending: queuedFxPending,
      });
      if (!res.ok) {
        setError(res.error);
        return;
      }
      onQueued(res.item, 'created');
    };

    if (readOnlyOffline) {
      queueLocally(body, fxPending);
      return;
    }

    submittingRef.current = true;
    setSubmitting(true);
    try {
      const proceed = await dupCheck.confirmBeforeSubmit();
      if (!mountedRef.current || activeGroupIdRef.current !== targetGroupId || !proceed) {
        return;
      }
      const created = await api.createExpense(targetGroupId, body, idempotencyKey);
      if (!mountedRef.current || activeGroupIdRef.current !== targetGroupId) {
        return;
      }
      onCreated(created);
    } catch (err) {
      if (mountedRef.current && activeGroupIdRef.current === targetGroupId) {
        if (isNetworkError(err)) {
          const isExactForeign =
            isForeign &&
            !hasManualRate &&
            body.split_mode === 'exact' &&
            Boolean(body.exact_minor && Object.keys(body.exact_minor).length > 0);
          if (isExactForeign && activeRate) {
            queueLocally(
              { ...body, fx_rate: activeRate, fx_rate_date: expenseDate },
              false,
            );
            return;
          }
          const fallbackFxPending = isForeign && !hasManualRate;
          queueLocally(body, fallbackFxPending);
          return;
        }
        const message = err instanceof Error ? err.message : 'Failed to create expense.';
        expandIfHiddenFieldError(message);
        setError(message);
      }
    } finally {
      submittingRef.current = false;
      if (mountedRef.current && activeGroupIdRef.current === targetGroupId) {
        setSubmitting(false);
      }
    }
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (submittingRef.current || replacingRef.current) {
      return;
    }
    setError('');
    setMissingNameError(false);
    const trimmedPayee = payee.trim();
    const desc = description.trim();
    if (!trimmedPayee && !desc) {
      setMissingNameError(true);
      setError('Enter a payee, a description, or both.');
      payeeInputRef.current?.focus();
      return;
    }
    const itemized = !isForeign && overrideSplit && splitDraft.mode === 'itemized';
    const rawAmountMinor = itemized ? null : parseDecimalToMinor(amountDollars, currency);

    if (!itemized && (rawAmountMinor === null || rawAmountMinor <= 0)) {
      setError(`Please enter an amount greater than ${formatMinor(0, currency)}.`);
      return;
    }
    const fxValidationError = validateForeignRate();
    if (fxValidationError) {
      setMoreOptionsOpen(true);
      setError(fxValidationError);
      return;
    }

    const tags = parseTagsText(tagsText);

    const compiledMeta = compileMetadataDraft(metadataPairs);
    if (compiledMeta.error) {
      setMoreOptionsOpen(true);
      setError(compiledMeta.error);
      return;
    }
    const metadata: Record<string, string> | undefined = compiledMeta.hasEntries
      ? compiledMeta.metadata
      : undefined;

    const targetGroupId = group.id;
    const fxPayload =
      isForeign && hasManualRate
        ? { fx_rate: manualRate.trim(), fx_rate_date: expenseDate }
        : {};

    if (isForeign && !itemized && splitDraft.includeItems) {
      setMoreOptionsOpen(true);
      setError(`Clear line items before using a foreign currency (line items are only supported in ${groupCurrency}).`);
      return;
    }

    if (!overrideSplit) {
      let storedItemsPayload:
        | { items: NonNullable<ReturnType<typeof compileStoredItems>['items']>; tax_minor: number; tip_minor: number }
        | undefined;
      if (splitDraft.includeItems && !isForeign) {
        const stored = compileStoredItems(splitDraft, groupCurrency);
        if (stored.error || !stored.items) {
          setMoreOptionsOpen(true);
          setError(stored.error ?? 'Invalid line items.');
          return;
        }
        if (stored.itemsTotalMinor !== canonicalAmountMinor) {
          setMoreOptionsOpen(true);
          setError(
            `Line items + tax + tip (${formatMinor(stored.itemsTotalMinor ?? 0, groupCurrency)}) must equal expense total (${formatMinor(canonicalAmountMinor ?? 0, groupCurrency)}).`,
          );
          return;
        }
        storedItemsPayload = {
          items: stored.items,
          tax_minor: stored.taxMinor ?? 0,
          tip_minor: stored.tipMinor ?? 0,
        };
      }
      await submitOrQueueExpense(
        targetGroupId,
        {
          payee: trimmedPayee || undefined,
          description: desc || undefined,
          expense_date: expenseDate,
          icon: icon.trim() || undefined,
          category: category || undefined,
          tags,
          metadata,
          amount_minor: rawAmountMinor!,
          currency,
          ...fxPayload,
          paid_by_user_id: paidBy,
          ...(storedItemsPayload ?? {}),
          comment: comment.trim() || undefined,
          repeat_monthly: !isForeign && repeatMonthly ? true : undefined,
          recurring_frequency: !isForeign && repeatMonthly ? repeatFrequency : undefined,
        },
        isForeignPendingFx,
      );
      return;
    }

    const compiled = compileSplitDraft(
      splitDraft,
      group.members,
      itemized ? null : splitAmountMinor,
      splitCurrency,
      paidBy,
    );
    if (compiled.error || !compiled.payload) {
      setMoreOptionsOpen(true);
      setError(compiled.error ?? 'Invalid split configuration.');
      return;
    }

    await submitOrQueueExpense(
      targetGroupId,
      {
        payee: trimmedPayee || undefined,
        description: desc || undefined,
        expense_date: expenseDate,
        icon: icon.trim() || undefined,
        category: category || undefined,
        tags,
        metadata,
        amount_minor: isForeign ? rawAmountMinor! : compiled.payload.amount_minor,
        currency,
        ...fxPayload,
        paid_by_user_id: paidBy,
        split_mode: compiled.payload.split_mode,
        participants: compiled.payload.participants,
        percents: compiled.payload.percents,
        exact_minor: compiled.payload.exact_minor,
        shares: compiled.payload.shares,
        items: compiled.payload.items,
        tax_minor: compiled.payload.tax_minor,
        tip_minor: compiled.payload.tip_minor,
        comment: comment.trim() || undefined,
        repeat_monthly: !itemized && !isForeign && repeatMonthly ? true : undefined,
        recurring_frequency: !itemized && !isForeign && repeatMonthly ? repeatFrequency : undefined,
      },
      isForeignPendingFx,
    );
  };

  const handleRequestReplace = async (match: DuplicateMatchDTO) => {
    if (submittingRef.current || replacingId !== null) {
      return;
    }
    setError('');
    setMissingNameError(false);
    const trimmedPayee = payee.trim();
    const desc = description.trim();
    if (!trimmedPayee && !desc) {
      setMissingNameError(true);
      setError('Enter a payee, a description, or both.');
      payeeInputRef.current?.focus();
      return;
    }
    const itemized = !isForeign && overrideSplit && splitDraft.mode === 'itemized';
    const rawAmountMinor = itemized ? null : parseDecimalToMinor(amountDollars, currency);
    if (!itemized && (rawAmountMinor === null || rawAmountMinor <= 0)) {
      setError(`Please enter an amount greater than ${formatMinor(0, currency)}.`);
      return;
    }
    const fxValidationError = validateForeignRate();
    if (fxValidationError) {
      setMoreOptionsOpen(true);
      setError(fxValidationError);
      return;
    }

    if (isForeign && !itemized && splitDraft.includeItems) {
      setMoreOptionsOpen(true);
      setError(`Clear line items before using a foreign currency (line items are only supported in ${groupCurrency}).`);
      return;
    }

    let compiledPayload: ReturnType<typeof compileSplitDraft>['payload'] | null = null;
    let storedItemsReplacePayload:
      | { items: NonNullable<ReturnType<typeof compileStoredItems>['items']>; tax_minor: number; tip_minor: number }
      | null = null;
    if (overrideSplit) {
      const compiled = compileSplitDraft(
        splitDraft,
        group.members,
        itemized ? null : canonicalAmountMinor,
        groupCurrency,
        paidBy,
      );
      if (compiled.error || !compiled.payload) {
        setMoreOptionsOpen(true);
        setError(compiled.error ?? 'Invalid split configuration.');
        return;
      }
      compiledPayload = compiled.payload;
    } else if (splitDraft.includeItems && !isForeign) {
      const stored = compileStoredItems(splitDraft, groupCurrency);
      if (stored.error || !stored.items) {
        setMoreOptionsOpen(true);
        setError(stored.error ?? 'Invalid line items.');
        return;
      }
      if (stored.itemsTotalMinor !== canonicalAmountMinor) {
        setMoreOptionsOpen(true);
        setError(
          `Line items + tax + tip (${formatMinor(stored.itemsTotalMinor ?? 0, groupCurrency)}) must equal expense total (${formatMinor(canonicalAmountMinor ?? 0, groupCurrency)}).`,
        );
        return;
      }
      storedItemsReplacePayload = {
        items: stored.items,
        tax_minor: stored.taxMinor ?? 0,
        tip_minor: stored.tipMinor ?? 0,
      };
    }

    const compiledMeta = compileMetadataDraft(metadataPairs);
    if (compiledMeta.error) {
      setMoreOptionsOpen(true);
      setError(compiledMeta.error);
      return;
    }

    const requestAmountMinor = isForeign
      ? rawAmountMinor!
      : compiledPayload?.amount_minor ?? (itemized ? (itemizedTotal ?? 0) : rawAmountMinor!);
    const previewCanonicalAmountMinor =
      compiledPayload?.amount_minor ?? (itemized ? (itemizedTotal ?? 0) : (canonicalAmountMinor ?? 0));
    const tags = parseTagsText(tagsText);
    const targetGroupId = group.id;

    replaceAbortRef.current?.abort();
    const controller = new AbortController();
    replaceAbortRef.current = controller;
    const seq = ++replaceSeqRef.current;
    replacingRef.current = true;
    setReplacingId(match.expense_id);
    try {
      const existing = await api.getExpense(targetGroupId, match.expense_id, controller.signal);
      if (
        controller.signal.aborted ||
        !mountedRef.current ||
        activeGroupIdRef.current !== targetGroupId ||
        replaceSeqRef.current !== seq
      ) {
        return;
      }

      const patchBody: ExpenseEditFields = {
        expense_date: expenseDate,
        amount_minor: requestAmountMinor,
        currency,
        ...(isForeign && hasManualRate
          ? { fx_rate: manualRate.trim(), fx_rate_date: expenseDate }
          : {}),
        paid_by_user_id: paidBy,
      };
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
      if (iconTouched) {
        patchBody.icon = icon.trim();
      }
      if (tagsTouched) {
        patchBody.tags = tags;
      }
      if (compiledMeta.hasEntries && compiledMeta.metadata) {
        patchBody.metadata = { ...(existing.metadata ?? {}), ...compiledMeta.metadata };
      }

      let splitLabel = existing.split_mode;
      if (compiledPayload) {
        patchBody.split_mode = compiledPayload.split_mode;
        patchBody.participants = compiledPayload.participants;
        patchBody.percents = compiledPayload.percents;
        patchBody.exact_minor = compiledPayload.exact_minor;
        patchBody.shares = compiledPayload.shares;
        patchBody.items = compiledPayload.items;
        patchBody.tax_minor = compiledPayload.tax_minor;
        patchBody.tip_minor = compiledPayload.tip_minor;
        splitLabel = compiledPayload.split_mode;
      } else if (
        existing.split_mode === 'itemized' &&
        (existing.amount_minor !== previewCanonicalAmountMinor || storedItemsReplacePayload)
      ) {
        const defMode = (group.default_split_mode || 'equal') as ExpenseEditFields['split_mode'];
        patchBody.split_mode = defMode;
        if (defMode === 'equal' && group.default_split_config.participants) {
          patchBody.participants = group.default_split_config.participants;
        } else if (defMode === 'percent' && group.default_split_config.percents) {
          patchBody.percents = group.default_split_config.percents;
        } else if (defMode === 'shares' && group.default_split_config.shares) {
          patchBody.shares = group.default_split_config.shares;
        }
        splitLabel = defMode ?? 'equal';
      }
      if (!compiledPayload && storedItemsReplacePayload) {
        patchBody.items = storedItemsReplacePayload.items;
        patchBody.tax_minor = storedItemsReplacePayload.tax_minor;
        patchBody.tip_minor = storedItemsReplacePayload.tip_minor;
      } else if (
        !compiledPayload &&
        !storedItemsReplacePayload &&
        existing.items.length > 0 &&
        existing.amount_minor !== previewCanonicalAmountMinor
      ) {
        patchBody.items = [];
        patchBody.tax_minor = 0;
        patchBody.tip_minor = 0;
      }

      const paidByName =
        group.members.find((m) => m.id === paidBy)?.name ?? match.paid_by_name;
      const incoming: ReplacePreviewValues = {
        payee: patchBody.payee ?? existing.payee,
        description: patchBody.description ?? existing.description,
        expenseDate,
        amountMinor: previewCanonicalAmountMinor,
        paidByName,
        categoryLabel: category || `${existing.category || 'Other'} (preserved)`,
        splitLabel,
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
        if (controller.signal.aborted || replaceSeqRef.current !== seq) {
          return;
        }
        previewError =
          err instanceof Error
            ? err.message
            : 'Cannot preview replacing this expense.';
      }
      if (
        controller.signal.aborted ||
        !mountedRef.current ||
        activeGroupIdRef.current !== targetGroupId ||
        replaceSeqRef.current !== seq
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
        mountedRef.current &&
        activeGroupIdRef.current === targetGroupId &&
        replaceSeqRef.current === seq
      ) {
        setError(
          err instanceof Error
            ? err.message
            : 'Could not load existing expense details.',
        );
      }
    } finally {
      if (replaceAbortRef.current === controller) {
        replaceAbortRef.current = null;
      }
      if (replaceSeqRef.current === seq) {
        replacingRef.current = false;
        if (mountedRef.current && activeGroupIdRef.current === targetGroupId) {
          setReplacingId(null);
        }
      }
    }
  };

  const handleConfirmReplace = async () => {
    if (!replaceState || submittingRef.current) {
      return;
    }
    const targetGroupId = group.id;
    submittingRef.current = true;
    setSubmitting(true);
    setReplaceState((prev) => (prev ? { ...prev, submitError: '' } : prev));
    try {
      const updated = await api.updateExpense(
        targetGroupId,
        replaceState.existing.id,
        replaceState.patchBody,
      );
      if (!mountedRef.current || activeGroupIdRef.current !== targetGroupId) {
        return;
      }
      onCreated(updated);
    } catch (err) {
      if (mountedRef.current && activeGroupIdRef.current === targetGroupId) {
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
      submittingRef.current = false;
      if (mountedRef.current && activeGroupIdRef.current === targetGroupId) {
        setSubmitting(false);
      }
    }
  };

  if (replaceState) {
    return (
      <ReplaceExpenseConfirmPanel
        existing={replaceState.existing}
        incoming={replaceState.incoming}
        preview={replaceState.preview}
        previewError={replaceState.previewError}
        submitError={replaceState.submitError}
        submitting={submitting}
        draftCommentSkipped={comment.trim().length > 0}
        onBack={() => {
          replaceSeqRef.current += 1;
          replaceAbortRef.current?.abort();
          replaceAbortRef.current = null;
          replacingRef.current = false;
          setReplacingId(null);
          setReplaceState(null);
        }}
        onConfirm={() => void handleConfirmReplace()}
      />
    );
  }

  const activeTags = parseTagsText(tagsText);
  const filledMetaCount = metadataPairs.filter(
    (row) => row.key.trim() !== '' || row.value.trim() !== '',
  ).length;
  const moreOptionsSummaryItems: string[] = [];
  if (isForeign) {
    moreOptionsSummaryItems.push(currency);
  }
  if (icon.trim() !== '') {
    moreOptionsSummaryItems.push(icon.trim());
  }
  if (activeTags.length > 0) {
    moreOptionsSummaryItems.push(
      `${activeTags.length} ${activeTags.length === 1 ? 'tag' : 'tags'}`,
    );
  }
  if (overrideSplit) {
    moreOptionsSummaryItems.push(isItemized ? 'itemized split' : 'custom split');
  }
  if (!isItemized && splitDraft.includeItems && splitDraft.items.length > 0) {
    moreOptionsSummaryItems.push(
      `${splitDraft.items.length} ${splitDraft.items.length === 1 ? 'item' : 'items'}`,
    );
  }
  if (comment.trim() !== '') {
    moreOptionsSummaryItems.push('comment');
  }
  if (filledMetaCount > 0) {
    moreOptionsSummaryItems.push(`${filledMetaCount} meta`);
  }
  if (!isItemized && !isForeign && repeatMonthly) {
    moreOptionsSummaryItems.push(`repeats ${repeatFrequency}`);
  }
  const moreOptionsSummary = moreOptionsSummaryItems.join(' · ');

  return (
    <form
      ref={formRef}
      className="form-stack"
      onSubmit={handleSubmit}
      onInvalidCapture={handleFormInvalidCapture}
    >
      {pendingDraft && (
        <div className="alert alert-warn flex-between" role="status">
          <span>
            Saved draft from{' '}
            {new Date(pendingDraft.savedAt).toLocaleString(undefined, {
              month: 'short',
              day: 'numeric',
              hour: 'numeric',
              minute: '2-digit',
            })}
            {pendingDraft.payee.trim() ? ` (${pendingDraft.payee.trim()})` : ''}
          </span>
          <div className="flex-wrap" style={{ gap: '0.4rem' }}>
            <button
              type="button"
              className="btn btn-sm btn-primary"
              onClick={handleRestoreDraft}
            >
              Restore draft
            </button>
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              onClick={handleDiscardSavedDraft}
            >
              Discard draft
            </button>
          </div>
        </div>
      )}

      {readOnlyOffline && !editingQueuedItem && (
        <div className="alert" role="status">
          Offline mode — saving will queue this expense on your device and sync automatically when
          you reconnect.
        </div>
      )}

      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}

      <div className="form-row-2">
        <div className="field">
          <label htmlFor="add-exp-payee">Payee (optional)</label>
          <input
            ref={payeeInputRef}
            id="add-exp-payee"
            type="text"
            className="input"
            placeholder="e.g. Target, Amazon, Blue Bottle"
            maxLength={120}
            data-initial-focus="true"
            aria-invalid={missingNameError ? 'true' : 'false'}
            aria-describedby="add-exp-payee-desc-hint"
            value={payee}
            onChange={(e) => {
              const next = e.target.value;
              setPayee(next);
              if (next.trim() || description.trim()) {
                setMissingNameError(false);
                if (error === 'Enter a payee, a description, or both.') {
                  setError('');
                }
              }
            }}
          />
        </div>

        <div className="field">
          <label htmlFor="add-exp-desc">Description (optional)</label>
          <input
            id="add-exp-desc"
            type="text"
            className="input"
            placeholder="e.g. Ibuprofen & bandages, Weekly groceries"
            maxLength={200}
            aria-invalid={missingNameError ? 'true' : 'false'}
            aria-describedby="add-exp-payee-desc-hint"
            value={description}
            onChange={(e) => {
              const next = e.target.value;
              setDescription(next);
              if (payee.trim() || next.trim()) {
                setMissingNameError(false);
                if (error === 'Enter a payee, a description, or both.') {
                  setError('');
                }
              }
            }}
          />
        </div>
      </div>
      <p id="add-exp-payee-desc-hint" className="hint" style={{ marginTop: '-0.5rem' }}>
        Enter a payee, a description, or both. Description guides auto-category first.
      </p>

      <div className="form-row-2">
        <div className="field">
          <label htmlFor="add-exp-date">Date</label>
          <input
            id="add-exp-date"
            type="date"
            className="input"
            required
            aria-invalid="false"
            data-error="add-exp-date-err"
            value={expenseDate}
            onChange={(e) => setExpenseDate(e.target.value)}
          />
          <div id="add-exp-date-err" className="error-msg">
            Please choose a valid calendar date.
          </div>
        </div>

        <div className="field">
          <label htmlFor="add-exp-amount">
            {isItemized
              ? `Computed Total (${currencySymbol(currency)})`
              : `Amount (${currencySymbol(currency)})`}
          </label>
          <input
            id="add-exp-amount"
            type="text"
            inputMode={currencyInputMode(currency)}
            placeholder={currencyInputPlaceholder(currency)}
            className="input mono tabular"
            required={!isItemized}
            disabled={isItemized}
            aria-invalid="false"
            data-error="add-exp-amount-err"
            value={
              isItemized
                ? itemizedTotal !== null
                  ? minorToInputValue(itemizedTotal, groupCurrency)
                  : ''
                : amountDollars
            }
            onChange={(e) => setAmountDollars(e.target.value)}
          />
          <div id="add-exp-amount-err" className="error-msg">
            Enter an amount greater than {formatMinor(0, currency)}.
          </div>
        </div>
      </div>

      {isForeign && (
        <>
          {(readOnlyOffline || editingQueuedItem) && (
            <div className="field">
              <label className="checkbox-pill">
                <input
                  type="checkbox"
                  checked={fetchRateOnSync}
                  disabled={submitting}
                  onChange={(e) => {
                    const checked = e.target.checked;
                    setFetchRateOnSync(checked);
                    if (checked) {
                      setManualRate('');
                    }
                    setError('');
                  }}
                />
                <span>Fetch exchange rate on sync</span>
              </label>
              <span className="hint">
                {fetchRateOnSync
                  ? `Leave blank to fetch the ${currency} → ${groupCurrency} rate automatically when syncing.`
                  : 'Enter a manual rate override below to lock in the conversion offline.'}
              </span>
            </div>
          )}
          <FxRateFields
            idPrefix="add-exp"
            sourceCurrency={currency}
            targetCurrency={groupCurrency}
            sourceAmountMinor={inputAmountMinor}
            fetchedRate={fx.fetchedRate}
            loading={fx.loading}
            fetchError={fx.error}
            manualRate={manualRate}
            onManualRateChange={(val) => {
              setManualRate(val);
              if (val.trim() !== '') {
                setFetchRateOnSync(false);
              }
            }}
            onRetryFetch={fx.retry}
            disabled={submitting}
            previewLabel={`Converted total (${groupCurrency})`}
          />
        </>
      )}

      <div className="form-row-2">
        <div className="field">
          <label htmlFor="add-exp-paid-by">Paid by</label>
          <select
            id="add-exp-paid-by"
            className="input"
            aria-invalid="false"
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
          <label htmlFor="add-exp-category">Category</label>
          <select
            id="add-exp-category"
            name="category"
            className="input"
            aria-invalid="false"
            value={category}
            onChange={(e) => {
              const nextCat = e.target.value;
              setCategory(nextCat);
              const trimmed = nextCat.trim();
              if (trimmed) {
                setSplitDraft((prev) =>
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
            <option value="">
              {suggestedCategory
                ? `Auto (suggest: ${suggestedCategory})`
                : 'Auto (suggest)'}
            </option>
            {group.categories.map((cat) => (
              <option key={cat} value={cat}>
                {cat}
              </option>
            ))}
          </select>
        </div>
      </div>

      <div className="more-options-section">
        <div className="more-options-bar">
          <button
            type="button"
            className="more-options-toggle"
            aria-expanded={moreOptionsOpen}
            aria-controls="add-exp-more-options"
            aria-describedby={
              !moreOptionsOpen && moreOptionsSummary
                ? 'add-exp-more-options-summary'
                : undefined
            }
            onClick={() => setMoreOptionsOpen((open) => !open)}
          >
            <span>More options</span>
            <span aria-hidden="true">{moreOptionsOpen ? '▴' : '▾'}</span>
          </button>
          {!moreOptionsOpen && moreOptionsSummary && (
            <span
              id="add-exp-more-options-summary"
              className="more-options-summary"
            >
              {moreOptionsSummary}
            </span>
          )}
        </div>

        <div
          ref={moreOptionsPanelRef}
          id="add-exp-more-options"
          className="more-options-panel"
          hidden={!moreOptionsOpen}
        >
          <div className="form-stack">
            <div className="form-row-2">
              <div className="field">
                <label htmlFor="add-exp-currency">Currency</label>
                <select
                  id="add-exp-currency"
                  className="input"
                  value={currency}
                  onChange={(e) =>
                    handleCurrencyChange(e.target.value as SupportedCurrency)
                  }
                >
                  {SUPPORTED_CURRENCIES.map((code) => (
                    <option key={code} value={code}>
                      {currencyLabel(code)}
                    </option>
                  ))}
                </select>
              </div>

              {(() => {
                const effectiveCat = category || suggestedCategory || 'Other';
                const inheritedIcon = resolveCategoryIcon(
                  effectiveCat,
                  group.category_icons,
                );
                return (
                  <EmojiField
                    id="add-exp-icon"
                    label="Icon (optional override)"
                    value={icon}
                    placeholder={inheritedIcon}
                    maxLength={128}
                    disabled={submitting}
                    mode="expense"
                    hint={
                      <span className="hint">
                        Leave blank to use {effectiveCat} icon ({inheritedIcon}).
                      </span>
                    }
                    onChange={(next) => {
                      setIconTouched(true);
                      setIcon(next);
                    }}
                  />
                );
              })()}
            </div>

            <div className="field">
              <TagsAutocompleteInput
                id="add-exp-tags"
                label="Tags (optional, comma-separated)"
                value={tagsText}
                availableTags={suggestedTags}
                disabled={submitting}
                onChange={(next) => {
                  setTagsTouched(true);
                  setTagsText(next);
                }}
              />
            </div>

            <div className="field">
              <label className="checkbox-pill">
                <input
                  type="checkbox"
                  checked={overrideSplit}
                  onChange={(e) => {
                    const checked = e.target.checked;
                    setOverrideSplit(checked);
                    if (!checked) {
                      const defMode = (
                        ['equal', 'percent', 'shares'].includes(group.default_split_mode)
                          ? group.default_split_mode
                          : 'equal'
                      ) as 'equal' | 'percent' | 'shares';
                      const prevTotal =
                        splitDraft.mode === 'itemized'
                          ? computeItemizedGrandTotalMinor(splitDraft, groupCurrency)
                          : null;
                      if (!isForeign && prevTotal !== null && prevTotal > 0) {
                        setAmountDollars(minorToInputValue(prevTotal, groupCurrency));
                      }
                      setSplitDraft((prev) =>
                        applyGroupDefaultToDraft(
                          prev,
                          group.members,
                          {
                            mode: defMode,
                            config: group.default_split_config,
                            label: defaultSplitRatioLabel(group),
                          },
                          {
                            amountMinor: prevTotal ?? canonicalAmountMinor,
                            currency: groupCurrency,
                          },
                        ),
                      );
                    }
                  }}
                />
                <span>
                  Override group default split ({defaultSplitRatioLabel(group)})
                </span>
              </label>
            </div>

            {overrideSplit ? (
              <SplitEditor
                members={group.members}
                draft={splitDraft}
                onChange={setSplitDraft}
                amountMinor={splitAmountMinor}
                currency={splitCurrency}
                paidByUserId={paidBy}
                idPrefix="add-exp-split"
                disableItemized={isForeign}
                disableItemizedReason={`Itemized mode is only available in the group's primary currency (${groupCurrency}).`}
                categories={group.categories}
                parentCategory={category || suggestedCategory || 'Other'}
                categoryIcons={group.category_icons}
                allowNonItemizedItems
                disableNonItemizedItems={isForeign}
                disableNonItemizedItemsReason={`Line items are only available in the group's primary currency (${groupCurrency}).`}
                onSyncTotalMinor={(m) =>
                  setAmountDollars(minorToInputValue(m, groupCurrency))
                }
              />
            ) : (
              <StoredLineItemsSection
                draft={splitDraft}
                onChange={setSplitDraft}
                amountMinor={canonicalAmountMinor}
                currency={groupCurrency}
                idPrefix="add-exp-stored"
                modeLabel={defaultSplitRatioLabel(group)}
                isPersonal={false}
                disabled={submitting}
                disableReason={
                  isForeign
                    ? `Line items are only available in the group's primary currency (${groupCurrency}).`
                    : undefined
                }
                categories={group.categories}
                parentCategory={category || suggestedCategory || 'Other'}
                categoryIcons={group.category_icons}
                showInlineError
                onSyncTotalMinor={(m) =>
                  setAmountDollars(minorToInputValue(m, groupCurrency))
                }
              />
            )}

            <div className="field">
              <label htmlFor="add-exp-comment">Initial comment (optional)</label>
              <input
                id="add-exp-comment"
                type="text"
                className="input"
                placeholder="Note for the group…"
                aria-invalid="false"
                value={comment}
                onChange={(e) => setComment(e.target.value)}
              />
            </div>

            <MetadataPairsEditor
              pairs={metadataPairs}
              onChange={setMetadataPairs}
              existingKeys={suggestedMetadataKeys}
              idPrefix="add-exp-meta"
              disabled={submitting}
            />

            <div className="field">
              <div
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  gap: '0.75rem',
                }}
              >
                <label className="checkbox-pill" htmlFor="add-exp-repeat-monthly">
                  <input
                    id="add-exp-repeat-monthly"
                    name="repeat_monthly"
                    type="checkbox"
                    checked={!isItemized && !isForeign && repeatMonthly}
                    disabled={isItemized || isForeign}
                    aria-describedby="add-exp-repeat-hint"
                    onChange={(e) => setRepeatMonthly(e.target.checked)}
                  />
                  <span>Repeat</span>
                </label>
                {!isItemized && !isForeign && repeatMonthly && (
                  <div
                    style={{
                      display: 'inline-flex',
                      alignItems: 'center',
                      gap: '0.4rem',
                    }}
                  >
                    <label
                      htmlFor="add-exp-repeat-frequency"
                      style={{ fontSize: '0.82rem', fontWeight: 600 }}
                    >
                      Frequency
                    </label>
                    <select
                      id="add-exp-repeat-frequency"
                      name="recurring_frequency"
                      className="input input-compact"
                      style={{ width: 'auto' }}
                      value={repeatFrequency}
                      onChange={(e) =>
                        setRepeatFrequency(e.target.value as RecurringFrequency)
                      }
                    >
                      {RECURRING_FREQUENCY_OPTIONS.map((opt) => (
                        <option key={opt.value} value={opt.value}>
                          {opt.label}
                        </option>
                      ))}
                    </select>
                  </div>
                )}
              </div>
              <span id="add-exp-repeat-hint" className="hint">
                {isForeign
                  ? `Recurring bills are only supported in the group's primary currency (${groupCurrency}).`
                  : isItemized
                    ? 'Itemized receipts cannot repeat automatically.'
                    : repeatMonthly
                      ? (() => {
                          const weekday = formatWeekdayFromISO(expenseDate);
                          const weekdayNote =
                            weekday &&
                            (repeatFrequency === 'weekly' || repeatFrequency === 'biweekly')
                              ? ` · ${formatFrequencyWeekdayLabel(repeatFrequency, expenseDate)}`
                              : '';
                          return `Surfaces as a suggested bill ${formatFrequencyNextHint(repeatFrequency)}${weekdayNote} (${formatMinor(0, groupCurrency)} balance impact until confirmed).`;
                        })()
                      : 'Optional: schedule a recurring reminder card you can confirm or adjust when due.'}
              </span>
            </div>
          </div>
        </div>
      </div>

      <DuplicateWarningBanner
        matches={dupCheck.matches}
        confirmLabel="Add Anyway"
        blockedOnSubmit={dupCheck.blockedOnSubmit}
        onReplace={(match) => void handleRequestReplace(match)}
        replacingId={replacingId}
        disabled={submitting}
        currency={groupCurrency}
      />

      <div className="form-actions">
        <button type="button" className="btn" disabled={submitting} onClick={onCancel}>
          Cancel
        </button>
        <button
          type="submit"
          className="btn btn-primary"
          disabled={submitting || replacingId !== null}
        >
          {editingQueuedItem
            ? readOnlyOffline
              ? 'Save Changes'
              : 'Save & Sync'
            : readOnlyOffline
              ? 'Save Offline'
              : submitting
                ? dupCheck.checking
                  ? 'Checking…'
                  : 'Adding…'
                : dupCheck.hasMatches
                  ? 'Add Anyway'
                  : 'Add Expense'}
        </button>
      </div>
    </form>
  );
}
