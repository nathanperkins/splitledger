import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type FormEvent,
  type MutableRefObject,
} from 'react';
import {
  api,
  ApiError,
  type AIReviewExpenseResponse,
  type EditPreviewResponse,
  type ExpenseDetailDTO,
  type ExpenseEditFields,
  type GroupMemberDTO,
} from '../../api/client';
import { applyAcceptedUpdateChanges } from '../../lib/aiExpenseReview';
import type { LocalEditExpenseDraft } from '../../lib/localDrafts';
import {
  convertMinorWithRate,
  isSupportedCurrency,
  isValidPositiveDecimalRate,
  minorToInputValue,
  normalizeCurrency,
  parseDecimalToMinor,
  type SupportedCurrency,
} from '../../lib/money';
import { saveOfflineExpenseDetail } from '../../lib/offlineExpenseCache';
import { buildEditExpenseDraftRecord, hydrateEditFormFromDraft } from './editExpenseDraftHelpers';
import { useFxRate } from './FxRateFields';
import { activeSplitsMatch, buildEditPayload, serializeExpenseEditForm } from './itemDetailHelpers';
import { createMetadataPairsFromRecord, type MetadataPairRow } from './MetadataPairsEditor';
import {
  buildSavedSplitDraft,
  compileSplitDraft,
  computeItemizedGrandTotalMinor,
  createInitialSplitDraft,
  switchSplitDraftMode,
  type SplitDraftState,
} from './SplitEditor';
import { buildAiReviewUpdateInput, useAiExpenseReview } from './useAiExpenseReview';

export interface AiReviewEditPanelState {
  reviewing: boolean;
  review: AIReviewExpenseResponse | null;
  alreadyLinkedRecurring: boolean;
  onBack: () => void;
  onSkipReview: () => void;
  onReject: () => void;
  onAccept: (acceptedFields: Set<string>, linkRecurringRuleId: string | null) => void;
}

interface UseItemDetailEditParams {
  groupId: string;
  groupCurrencyProp?: string;
  groupCurrency: SupportedCurrency;
  expenseId: string;
  contextKey: string;
  activeKeyRef: MutableRefObject<string>;
  detail: ExpenseDetailDTO | null;
  setDetail: (detail: ExpenseDetailDTO) => void;
  members: GroupMemberDTO[];
  currentUserId: string;
  offline: boolean;
  offlineSummaryFallback: boolean;
  reviewingEditDraft?: LocalEditExpenseDraft | null;
  onClearReviewingEditDraft?: () => void;
  onSaveEditDraft?: (
    draft: LocalEditExpenseDraft,
  ) => { ok: true } | { ok: false; error: string } | void;
  onDraftPosted?: (draftId: string) => void;
  setActionError: (msg: string) => void;
  onMutated: () => void;
  onBack: () => void;
  onEditingChange?: (editing: boolean) => void;
}

export function useItemDetailEdit({
  groupId,
  groupCurrencyProp,
  groupCurrency,
  expenseId,
  contextKey,
  activeKeyRef,
  detail,
  setDetail,
  members,
  currentUserId,
  offline,
  offlineSummaryFallback,
  reviewingEditDraft = null,
  onClearReviewingEditDraft,
  onSaveEditDraft,
  onDraftPosted,
  setActionError,
  onMutated,
  onBack,
  onEditingChange,
}: UseItemDetailEditParams) {
  const editEpochRef = useRef(0);
  const isEditingRef = useRef(false);
  const onEditingChangeRef = useRef(onEditingChange);
  onEditingChangeRef.current = onEditingChange;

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
  const [draftReviewNotice, setDraftReviewNotice] = useState('');
  const [draftReviewNoticeIsConflict, setDraftReviewNoticeIsConflict] = useState(false);
  const [preview, setPreview] = useState<EditPreviewResponse | null>(null);
  const [previewNote, setPreviewNote] = useState('');
  const [saving, setSaving] = useState(false);
  const aiReview = useAiExpenseReview<ExpenseEditFields>();
  const clearAiReview = aiReview.clearReview;

  const editIsForeign = isEditing && editCurrency !== groupCurrency;
  const editFx = useFxRate(editCurrency, groupCurrency, editDate, editIsForeign && !offline);

  useEffect(() => {
    isEditingRef.current = isEditing;
    onEditingChangeRef.current?.(isEditing);
    return () => {
      if (isEditing) {
        onEditingChangeRef.current?.(false);
      }
    };
  }, [isEditing]);

  const closeEditMode = () => {
    clearAiReview();
    setIsEditing(false);
    setEditMissingName(false);
    setEditInitialSnapshot('');
    setPendingDiscardAction(null);
    setRevertNotice('');
    setDraftReviewNotice('');
    setDraftReviewNoticeIsConflict(false);
    setPreview(null);
    setPreviewNote('');
    onClearReviewingEditDraft?.();
  };

  const resetEditState = useCallback(() => {
    editEpochRef.current += 1;
    clearAiReview();
    setIsEditing(false);
    setEditMissingName(false);
    setEditInitialSnapshot('');
    setPendingDiscardAction(null);
    setRevertNotice('');
    setDraftReviewNotice('');
    setDraftReviewNoticeIsConflict(false);
    setPreview(null);
    setPreviewNote('');
    setSaving(false);
  }, [clearAiReview]);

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
      hasForeignOrig && detail.fx_source === 'manual' && detail.fx_rate ? detail.fx_rate : '';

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
    setDraftReviewNotice('');
    setPreview(null);
    setPreviewNote('');
    setActionError('');
    setIsEditing(true);
  };

  const openEditFromDraft = useCallback(
    (targetDetail: ExpenseDetailDTO, draft: LocalEditExpenseDraft) => {
      const hydrated = hydrateEditFormFromDraft(
        targetDetail,
        draft,
        members,
        groupCurrencyProp,
        offline,
      );
      setEditPayee(hydrated.payee);
      setEditDesc(hydrated.desc);
      setEditDate(hydrated.date);
      setEditCurrency(hydrated.currency);
      setEditManualRate(hydrated.manualRate);
      setEditDollars(hydrated.dollars);
      setEditPaidBy(hydrated.paidBy);
      setEditCategory(hydrated.category);
      setEditIcon(hydrated.icon);
      setEditTags(hydrated.tags);
      setEditMetadataPairs(hydrated.metadataPairs);
      setEditSplit(hydrated.split);
      setEditInitialSnapshot(
        serializeExpenseEditForm({
          payee: hydrated.payee,
          desc: hydrated.desc,
          date: hydrated.date,
          currency: hydrated.currency,
          manualRate: hydrated.manualRate,
          dollars: hydrated.dollars,
          paidBy: hydrated.paidBy,
          category: hydrated.category,
          icon: hydrated.icon,
          tags: hydrated.tags,
          metadataPairs: hydrated.metadataPairs,
          split: hydrated.split,
        }),
      );
      setPendingDiscardAction(null);
      setRevertNotice('');
      setDraftReviewNotice(hydrated.reviewNotice);
      setDraftReviewNoticeIsConflict(hydrated.reviewNoticeIsConflict);
      setPreview(null);
      setPreviewNote('');
      setActionError('');
      setIsEditing(true);
    },
    [members, groupCurrencyProp, offline, setActionError],
  );

  // Debounced live edit preview against POST .../preview-edit (non-blocking).
  useEffect(() => {
    if (!isEditing || !detail || offline) {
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
    offline,
    groupId,
    expenseId,
    contextKey,
    activeKeyRef,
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

  const handleSaveEditDraft = () => {
    if (!detail || !onSaveEditDraft || saving) {
      return;
    }
    setEditMissingName(false);
    const isForeign = editCurrency !== groupCurrency;
    const hasManual = editManualRate.trim() !== '';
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
      { deferFx: true },
    );
    if (compiled.error || !compiled.body) {
      if (compiled.error === 'Enter a payee, a description, or both.') {
        setEditMissingName(true);
        editPayeeRef.current?.focus();
      }
      setActionError(compiled.error ?? 'Please fix invalid fields.');
      return;
    }
    const payload = { ...compiled.body };
    const fxPending = isForeign && !hasManual;
    if (fxPending) {
      delete payload.fx_rate;
      delete payload.fx_rate_date;
    }
    const record = buildEditExpenseDraftRecord({
      existingDraft: reviewingEditDraft,
      groupId,
      expense: detail,
      currency: editCurrency,
      fromOfflineSummary: offlineSummaryFallback,
      payload,
      fxPending,
    });
    const res = onSaveEditDraft(record);
    if (res && !res.ok) {
      setActionError(res.error);
      return;
    }
    onClearReviewingEditDraft?.();
    closeEditMode();
    setActionError('');
  };

  const handleSaveEdit = async (e: FormEvent) => {
    e.preventDefault();
    if (offline) {
      handleSaveEditDraft();
      return;
    }
    const keyAtStart = contextKey;
    const epochAtStart = editEpochRef.current;
    const isCurrent = () =>
      activeKeyRef.current === keyAtStart && editEpochRef.current === epochAtStart;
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
    const commitUpdate = async (
      finalBody: ExpenseEditFields,
      linkRecurringRuleId: string | null,
    ) => {
      setSaving(true);
      setActionError('');
      try {
        let updated = await api.updateExpense(groupId, expenseId, finalBody);
        if (!isCurrent()) {
          return;
        }
        let attachWarning = '';
        if (linkRecurringRuleId && !detail?.recurring_rule_id) {
          try {
            const linked = await api.attachExpenseToRecurring(
              groupId,
              linkRecurringRuleId,
              updated.id,
            );
            updated = linked.expense;
          } catch {
            attachWarning =
              'Saved changes, but could not link this expense to the selected recurring rule.';
          }
        }
        clearAiReview();
        saveOfflineExpenseDetail(currentUserId, groupId, updated);
        setDetail(updated);
        if (reviewingEditDraft) {
          onDraftPosted?.(reviewingEditDraft.id);
          onClearReviewingEditDraft?.();
        }
        closeEditMode();
        if (attachWarning) setActionError(attachWarning);
        onMutated();
      } catch (err) {
        if (isCurrent())
          setActionError(err instanceof Error ? err.message : 'Failed to save changes.');
      } finally {
        if (isCurrent()) setSaving(false);
      }
    };

    setSaving(true);
    setActionError('');
    const reviewResult = await aiReview.reviewBeforeCommit(
      groupId,
      buildAiReviewUpdateInput({
        expenseId,
        body: compiled.body,
        editDate,
        editAmountMinor,
        groupCurrency,
        editIsForeign,
        editCurrency,
        detail,
      }),
      compiled.body,
      commitUpdate,
    );
    if (reviewResult !== 'committed' && isCurrent()) setSaving(false);
  };

  const aiReviewPanel: AiReviewEditPanelState = {
    reviewing: aiReview.reviewing,
    review: aiReview.reviewState?.response ?? null,
    alreadyLinkedRecurring: Boolean(detail?.recurring_rule_id),
    onBack: () => {
      setActionError('');
      clearAiReview();
    },
    onSkipReview: aiReview.skipReview,
    onReject: () => {
      const pending = aiReview.reviewState;
      if (pending && !saving) void pending.onCommit(pending.basePayload, null);
    },
    onAccept: (acceptedFields, linkRuleId) => {
      const pending = aiReview.reviewState;
      if (pending && !saving) {
        const nextBody = applyAcceptedUpdateChanges(
          pending.basePayload,
          pending.response.proposed_changes,
          acceptedFields,
          members.map((m) => m.id),
        );
        void pending.onCommit(nextBody, linkRuleId);
      }
    },
  };

  const isItemized = !editIsForeign && editSplit.mode === 'itemized';
  const itemizedTotal = isItemized
    ? computeItemizedGrandTotalMinor(editSplit, groupCurrency)
    : null;
  const editInputAmountMinor = isItemized ? null : parseDecimalToMinor(editDollars, editCurrency);
  const editHasManualRate = editManualRate.trim() !== '';
  const editActiveRate = editHasManualRate
    ? isValidPositiveDecimalRate(editManualRate)
      ? editManualRate.trim()
      : null
    : (editFx.fetchedRate?.rate ?? null);
  const editCanonicalAmountMinor = editIsForeign
    ? editInputAmountMinor !== null && editInputAmountMinor > 0 && editActiveRate
      ? convertMinorWithRate(editInputAmountMinor, editCurrency, groupCurrency, editActiveRate)
      : null
    : editInputAmountMinor;
  const editAmountMinor = isItemized ? itemizedTotal : editCanonicalAmountMinor;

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
    const compiled = compileSplitDraft(
      editSplit,
      members,
      editAmountMinor,
      groupCurrency,
      editPaidBy,
    );
    if (compiled.error || !compiled.breakdown) {
      return true;
    }
    return !activeSplitsMatch(members, compiled.breakdown, settledSnapshot.splits ?? {});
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

  const handleRevertToSettled = () => {
    if (!detail?.latest_snapshot) {
      return;
    }
    const snap = detail.latest_snapshot;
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
        activeSplitsMatch(members, compiledSaved.breakdown, snapSplits)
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
  };

  return {
    isEditing,
    isEditingRef,
    editPayee,
    setEditPayee,
    editDesc,
    setEditDesc,
    editMissingName,
    setEditMissingName,
    editPayeeRef,
    editDate,
    setEditDate,
    editCurrency,
    editManualRate,
    setEditManualRate,
    editDollars,
    setEditDollars,
    editPaidBy,
    setEditPaidBy,
    editCategory,
    setEditCategory,
    editIcon,
    setEditIcon,
    editTags,
    setEditTags,
    editMetadataPairs,
    setEditMetadataPairs,
    editSplit,
    setEditSplit,
    pendingDiscardAction,
    setPendingDiscardAction,
    revertNotice,
    draftReviewNotice,
    draftReviewNoticeIsConflict,
    preview,
    previewNote,
    saving,
    editIsForeign,
    editFx,
    isItemized,
    itemizedTotal,
    editInputAmountMinor,
    editAmountMinor,
    editDiffersFromSnapshot,
    closeEditMode,
    resetEditState,
    startEdit,
    openEditFromDraft,
    handleSaveEditDraft,
    handleSaveEdit,
    handleRequestCancelEdit,
    handleRequestBack,
    handleEditCurrencyChange,
    handleRevertToSettled,
    aiReviewPanel,
  };
}
