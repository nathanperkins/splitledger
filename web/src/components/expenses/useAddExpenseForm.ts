import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react';
import { api, type ExpenseDetailDTO, type GroupDetailDTO } from '../../api/client';
import { todayPlainDate } from '../../lib/dates';
import {
  clearExpenseDraft,
  loadExpenseDraft,
  saveExpenseDraft,
  type ExpenseDraftPayload,
} from '../../lib/expenseDraft';
import {
  convertMinorWithRate,
  isValidPositiveDecimalRate,
  minorToInputValue,
  normalizeCurrency,
  parseDecimalToMinor,
  type SupportedCurrency,
} from '../../lib/money';
import type { LocalExpenseDraft } from '../../lib/localDrafts';
import type { QueuedExpenseItem } from '../../lib/offlineQueue';
import {
  normalizeRecurringCadence,
  type RecurringFrequency,
  type RecurringIntervalUnit,
} from '../../lib/recurring';
import { defaultSplitRatioLabel } from '../ledger/BalanceCard';
import {
  buildDefaultSplitDraft,
  buildMoreOptionsSummary,
  buildSplitDraftFromQueuedPayload,
  isHiddenFieldError,
  serializeAddExpenseForm,
  validateForeignRateError,
  type ReplaceState,
} from './addExpenseHelpers';
import { useDuplicateCheck } from './DuplicateWarningBanner';
import { useFxRate } from './FxRateFields';
import { createMetadataPairsFromRecord, type MetadataPairRow } from './MetadataPairsEditor';
import {
  buildDuplicateExpenseDraft,
  computeItemizedGrandTotalMinor,
  switchSplitDraftMode,
  type SplitDraftState,
} from './SplitEditor';

export interface UseAddExpenseFormParams {
  group: GroupDetailDTO;
  currentUserId: string;
  duplicateExpense: ExpenseDetailDTO | null;
  editingQueuedItem: QueuedExpenseItem | null;
  editingLocalDraft?: LocalExpenseDraft | null;
  readOnlyOffline: boolean;
  onSubmittingChange: (submitting: boolean) => void;
  onDirtyChange: (dirty: boolean) => void;
}

export function useAddExpenseForm({
  group,
  currentUserId,
  duplicateExpense,
  editingQueuedItem,
  editingLocalDraft = null,
  readOnlyOffline,
  onSubmittingChange,
  onDirtyChange,
}: UseAddExpenseFormParams) {
  const groupCurrency = normalizeCurrency(group.currency);
  const seedItem: Pick<QueuedExpenseItem, 'payload' | 'fxPending'> | null =
    editingQueuedItem ?? editingLocalDraft;
  const queuedPayload = seedItem?.payload ?? null;
  const [pendingDraft, setPendingDraft] = useState<ExpenseDraftPayload | null>(() =>
    duplicateExpense || seedItem ? null : loadExpenseDraft(currentUserId, group.id),
  );
  const [prefill] = useState(() => {
    if (!duplicateExpense || seedItem) {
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
    seedItem ? buildSplitDraftFromQueuedPayload(seedItem, group, groupCurrency) : null,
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
  const [category, setCategory] = useState(
    () => queuedPayload?.category ?? prefill?.category ?? '',
  );
  const [suggestedCategory, setSuggestedCategory] = useState('');
  const [tagsText, setTagsText] = useState(() =>
    queuedPayload?.tags?.length ? queuedPayload.tags.join(', ') : (prefill?.tagsText ?? ''),
  );
  const [tagsTouched, setTagsTouchedState] = useState(() =>
    Boolean(queuedPayload?.tags?.length || prefill?.tagsText.trim()),
  );
  const tagsTouchedRef = useRef(tagsTouched);
  tagsTouchedRef.current = tagsTouched;
  const setTagsTouched = useCallback((next: boolean) => {
    tagsTouchedRef.current = next;
    setTagsTouchedState(next);
  }, []);
  const [expenseDate, setExpenseDate] = useState(
    () => queuedPayload?.expense_date ?? prefill?.expenseDate ?? todayPlainDate(),
  );
  const [currency, setCurrency] = useState<SupportedCurrency>(() =>
    normalizeCurrency(initialQueuedCurrency ?? prefill?.currency ?? groupCurrency),
  );
  const [manualRate, setManualRate] = useState(() => queuedPayload?.fx_rate ?? '');
  const [fetchRateOnSync, setFetchRateOnSync] = useState(() => {
    if (seedItem) {
      return Boolean(
        seedItem.fxPending ||
        (!queuedPayload?.fx_rate &&
          initialQueuedCurrency &&
          initialQueuedCurrency !== groupCurrency),
      );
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
    if (
      queuedPayload?.paid_by_user_id &&
      group.members.some((m) => m.id === queuedPayload.paid_by_user_id)
    ) {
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
  const initialQueuedCadence = normalizeRecurringCadence(
    queuedPayload?.recurring_frequency,
    queuedPayload?.recurring_interval_count,
    queuedPayload?.recurring_interval_unit,
  );
  const [repeatMonthly, setRepeatMonthly] = useState(() => Boolean(queuedPayload?.repeat_monthly));
  const [repeatFrequency, setRepeatFrequency] = useState<RecurringFrequency>(() =>
    queuedPayload?.recurring_frequency ? initialQueuedCadence.frequency : 'monthly',
  );
  const [repeatIntervalCount, setRepeatIntervalCount] = useState(() =>
    initialQueuedCadence.frequency === 'custom' ? String(initialQueuedCadence.intervalCount) : '2',
  );
  const [repeatIntervalUnit, setRepeatIntervalUnit] = useState<RecurringIntervalUnit>(() =>
    initialQueuedCadence.frequency === 'custom' ? initialQueuedCadence.intervalUnit : 'months',
  );
  const [repeatIntervalError, setRepeatIntervalError] = useState('');
  const repeatIntervalCountRef = useRef<HTMLInputElement>(null);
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
  const [replaceState, setReplaceState] = useState<ReplaceState | null>(null);

  const clearRepeatIntervalErr = () => {
    if (repeatIntervalError) {
      if (error === repeatIntervalError) {
        setError('');
      }
      setRepeatIntervalError('');
    }
  };

  const handleRepeatMonthlyChange = (checked: boolean) => {
    setRepeatMonthly(checked);
    if (!checked) {
      clearRepeatIntervalErr();
    }
  };

  const handleRepeatFrequencyChange = (nextFreq: RecurringFrequency) => {
    if (nextFreq === 'custom' && repeatFrequency !== 'custom') {
      setRepeatIntervalCount('2');
      setRepeatIntervalUnit(repeatFrequency === 'weekly' ? 'weeks' : 'months');
    }
    clearRepeatIntervalErr();
    setRepeatFrequency(nextFreq);
  };

  const handleRepeatIntervalCountChange = (value: string) => {
    setRepeatIntervalCount(value);
    clearRepeatIntervalErr();
  };

  const handleRepeatIntervalUnitChange = (unit: RecurringIntervalUnit) => {
    setRepeatIntervalUnit(unit);
    clearRepeatIntervalErr();
  };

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
    const draftCadence = normalizeRecurringCadence(
      pendingDraft.repeatFrequency ?? 'monthly',
      pendingDraft.repeatIntervalCount ? Number(pendingDraft.repeatIntervalCount) : undefined,
      pendingDraft.repeatIntervalUnit,
    );
    setRepeatFrequency(draftCadence.frequency);
    setRepeatIntervalCount(
      draftCadence.frequency === 'custom'
        ? (pendingDraft.repeatIntervalCount ?? String(draftCadence.intervalCount))
        : '2',
    );
    setRepeatIntervalUnit(
      draftCadence.frequency === 'custom' ? draftCadence.intervalUnit : 'months',
    );
    setRepeatIntervalError('');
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
    if (isHiddenFieldError(message)) {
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
      repeatIntervalCount,
      repeatIntervalUnit,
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
    repeatIntervalCount,
    repeatIntervalUnit,
  });

  useEffect(() => {
    onDirtyChange(currentSnapshot !== initialSnapshot);
  }, [currentSnapshot, initialSnapshot, onDirtyChange]);

  const draftPayloadRef = useRef<Omit<ExpenseDraftPayload, 'version' | 'savedAt'> | null>(null);
  const isDirtyDraft =
    !duplicateExpense && !editingQueuedItem && currentSnapshot !== initialSnapshot;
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
      repeatIntervalCount,
      repeatIntervalUnit,
      moreOptionsOpen,
    };
  } else {
    draftPayloadRef.current = null;
  }

  // Persist new-expense drafts with debounce; never overwrite an existing prompt until the user edits.
  useEffect(() => {
    if (duplicateExpense || editingQueuedItem || editingLocalDraft || !isDirtyDraft) {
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
    editingLocalDraft,
    isDirtyDraft,
    currentSnapshot,
    moreOptionsOpen,
    currentUserId,
    group.id,
    pendingDraft,
  ]);

  useEffect(() => {
    if (duplicateExpense || editingQueuedItem || editingLocalDraft) {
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
  }, [duplicateExpense, editingQueuedItem, editingLocalDraft, currentUserId, group.id]);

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
    isForeign &&
    (readOnlyOffline || Boolean(editingQueuedItem)) &&
    fetchRateOnSync &&
    !hasManualRate;
  const activeRate = hasManualRate
    ? manualRateValid
      ? manualRate.trim()
      : null
    : (fx.fetchedRate?.rate ?? null);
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
      clearRepeatIntervalErr();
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
          if (!tagsTouchedRef.current) {
            const effectiveCat = (category || nextSuggestedCategory)
              .trim()
              .replace(/^#+/, '')
              .toLowerCase();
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
  }, [
    group.id,
    payee,
    description,
    tagsTouched,
    iconTouched,
    category,
    duplicateExpense,
    editingQueuedItem,
    readOnlyOffline,
  ]);

  const validateForeignRate = (): string | null =>
    validateForeignRateError({
      isForeign,
      hasManualRate,
      manualRateValid,
      isForeignPendingFx,
      activeRate,
      readOnlyOffline,
      editingQueuedItem,
      fxError: fx.error,
      inputAmountMinor,
      convertedCanonicalMinor,
      groupCurrency,
    });

  const moreOptionsSummary = buildMoreOptionsSummary({
    isForeign,
    currency,
    icon,
    tagsText,
    overrideSplit,
    isItemized,
    splitDraft,
    comment,
    metadataPairs,
    repeatMonthly,
    repeatFrequency,
    repeatIntervalCount,
    repeatIntervalUnit,
  });

  return {
    groupCurrency,
    pendingDraft,
    payee,
    setPayee,
    description,
    setDescription,
    icon,
    setIcon,
    iconTouched,
    setIconTouched,
    category,
    setCategory,
    suggestedCategory,
    tagsText,
    setTagsText,
    tagsTouched,
    setTagsTouched,
    expenseDate,
    setExpenseDate,
    currency,
    manualRate,
    setManualRate,
    fetchRateOnSync,
    setFetchRateOnSync,
    amountDollars,
    setAmountDollars,
    paidBy,
    setPaidBy,
    overrideSplit,
    setOverrideSplit,
    splitDraft,
    setSplitDraft,
    comment,
    setComment,
    metadataPairs,
    setMetadataPairs,
    repeatMonthly,
    setRepeatMonthly,
    handleRepeatMonthlyChange,
    repeatFrequency,
    setRepeatFrequency,
    repeatIntervalCount,
    repeatIntervalUnit,
    repeatIntervalError,
    setRepeatIntervalError,
    repeatIntervalCountRef,
    pendingInvalidTargetRef,
    handleRepeatFrequencyChange,
    handleRepeatIntervalCountChange,
    handleRepeatIntervalUnitChange,
    moreOptionsOpen,
    setMoreOptionsOpen,
    submitting,
    setSubmitting,
    error,
    setError,
    missingNameError,
    setMissingNameError,
    replacingId,
    setReplacingId,
    replaceState,
    setReplaceState,
    isForeign,
    fx,
    submittingRef,
    replacingRef,
    replaceSeqRef,
    replaceAbortRef,
    mountedRef,
    payeeInputRef,
    formRef,
    moreOptionsPanelRef,
    activeGroupIdRef,
    isItemized,
    itemizedTotal,
    inputAmountMinor,
    hasManualRate,
    isForeignPendingFx,
    activeRate,
    canonicalAmountMinor,
    splitAmountMinor,
    splitCurrency,
    dupCheck,
    moreOptionsSummary,
    handleRestoreDraft,
    handleDiscardSavedDraft,
    expandIfHiddenFieldError,
    handleFormInvalidCapture,
    handleCurrencyChange,
    validateForeignRate,
  };
}
