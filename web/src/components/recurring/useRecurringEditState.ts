import {
  useEffect,
  useRef,
  useState,
  type Dispatch,
  type FormEvent,
  type SetStateAction,
} from 'react';
import {
  api,
  type GroupMemberDTO,
  type RecurringRuleDetailDTO,
  type RecurringRuleDTO,
  type UpdateRecurringInput,
} from '../../api/client';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import { formatMinor, minorToInputValue, parseDecimalToMinor } from '../../lib/money';
import {
  isDayOfMonthAnchored,
  normalizeRecurringFrequency,
  type RecurringFrequency,
} from '../../lib/recurring';
import {
  compileSplitDraft,
  createInitialSplitDraft,
  type SplitDraftState,
  type SplitMode,
} from '../expenses/SplitEditor';
import { parseTagsText } from '../expenses/TagsAutocompleteInput';
import { createSplitDraftFromRule, serializeRecurringEditForm } from './recurringDetailHelpers';

interface UseRecurringEditStateArgs {
  groupId: string;
  ruleId: string;
  detail: RecurringRuleDetailDTO | null;
  members: GroupMemberDTO[];
  currency: string;
  offline: boolean;
  onEditingChange?: (editing: boolean) => void;
  setDetail: Dispatch<SetStateAction<RecurringRuleDetailDTO | null>>;
  setActionError: (msg: string) => void;
  setStatusMsg: (msg: string) => void;
  clearStatus: () => void;
  onLoadedTitle?: (title: string) => void;
  onMutated: () => void;
  triggerReload: () => void;
  onBack: () => void;
}

export function useRecurringEditState({
  groupId,
  ruleId,
  detail,
  members,
  currency,
  offline,
  onEditingChange,
  setDetail,
  setActionError,
  setStatusMsg,
  clearStatus,
  onLoadedTitle,
  onMutated,
  triggerReload,
  onBack,
}: UseRecurringEditStateArgs) {
  const isEditingRef = useRef(false);
  const onEditingChangeRef = useRef(onEditingChange);
  onEditingChangeRef.current = onEditingChange;

  const [isEditing, setIsEditing] = useState(false);
  const [editPayee, setEditPayee] = useState('');
  const [editDesc, setEditDesc] = useState('');
  const [editIcon, setEditIcon] = useState('');
  const [editDollars, setEditDollars] = useState('');
  const [editPaidBy, setEditPaidBy] = useState('');
  const [editCategory, setEditCategory] = useState('');
  const [editTags, setEditTags] = useState('');
  const [editFrequency, setEditFrequency] = useState<RecurringFrequency>('monthly');
  const [editDayOfMonth, setEditDayOfMonth] = useState('1');
  const [editNextRunDate, setEditNextRunDate] = useState('');
  const [editUseDefaultSplit, setEditUseDefaultSplit] = useState(true);
  const [editSplitDraft, setEditSplitDraft] = useState<SplitDraftState>(() =>
    createInitialSplitDraft(members),
  );
  const [editInitialSnapshot, setEditInitialSnapshot] = useState('');
  const [pendingDiscardAction, setPendingDiscardAction] = useState<'cancel' | 'back' | null>(null);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState('');
  const editPayeeRef = useRef<HTMLInputElement>(null);
  const consumedInitialEditRef = useRef(false);

  const closeEditMode = () => {
    setIsEditing(false);
    setEditInitialSnapshot('');
    setPendingDiscardAction(null);
    setSaveError('');
  };

  const initEditForm = (rule: RecurringRuleDTO) => {
    const nextDollars = minorToInputValue(rule.amount_minor, currency);
    const nextTags = rule.tags.join(', ');
    const nextFreq = normalizeRecurringFrequency(rule.frequency);
    const nextDay = String(rule.day_of_month || 1);
    const nextUseDefault = rule.split_mode === 'default';
    const nextSplit = createSplitDraftFromRule(rule, members, currency);
    setEditPayee(rule.payee);
    setEditDesc(rule.description);
    setEditIcon(rule.icon);
    setEditDollars(nextDollars);
    setEditPaidBy(rule.paid_by_user_id);
    setEditCategory(rule.category);
    setEditTags(nextTags);
    setEditFrequency(nextFreq);
    setEditDayOfMonth(nextDay);
    setEditNextRunDate(rule.next_run_date);
    setEditUseDefaultSplit(nextUseDefault);
    setEditSplitDraft(nextSplit);
    setEditInitialSnapshot(
      serializeRecurringEditForm({
        payee: rule.payee,
        desc: rule.description,
        icon: rule.icon,
        dollars: nextDollars,
        paidBy: rule.paid_by_user_id,
        category: rule.category,
        tags: nextTags,
        frequency: nextFreq,
        dayOfMonth: nextDay,
        nextRunDate: rule.next_run_date,
        useDefaultSplit: nextUseDefault,
        splitDraft: nextSplit,
      }),
    );
    setPendingDiscardAction(null);
    setSaveError('');
  };

  useEffect(() => {
    isEditingRef.current = isEditing;
    onEditingChangeRef.current?.(isEditing);
    return () => {
      if (isEditing) {
        onEditingChangeRef.current?.(false);
      }
    };
  }, [isEditing]);

  const handleOpenEdit = () => {
    if (!detail || !detail.rule.active) {
      return;
    }
    initEditForm(detail.rule);
    setActionError('');
    clearStatus();
    setIsEditing(true);
    window.requestAnimationFrame(() => editPayeeRef.current?.focus());
  };

  const handleSaveEdit = async (e: FormEvent) => {
    e.preventDefault();
    if (offline) {
      setSaveError("You're offline — reconnect to save changes.");
      return;
    }
    if (!detail || saving) {
      return;
    }
    setSaveError('');
    clearStatus();

    const trimmedPayee = editPayee.trim();
    const trimmedDesc = editDesc.trim();
    if (!trimmedPayee && !trimmedDesc) {
      setSaveError('Enter a payee, a description, or both.');
      editPayeeRef.current?.focus();
      return;
    }

    const amountMinor = parseDecimalToMinor(editDollars, currency);
    if (amountMinor === null || amountMinor <= 0) {
      setSaveError(`Enter a valid amount greater than ${formatMinor(0, currency)}.`);
      return;
    }

    const anchored = isDayOfMonthAnchored(editFrequency);
    let parsedDayOfMonth: number | undefined;
    if (anchored) {
      const n = Number(editDayOfMonth);
      if (!Number.isInteger(n) || n < 1 || n > 31) {
        setSaveError('Anchor day of month must be between 1 and 31.');
        return;
      }
      parsedDayOfMonth = n;
    }

    if (!/^\d{4}-\d{2}-\d{2}$/.test(editNextRunDate.trim())) {
      setSaveError('Enter a valid next due date (YYYY-MM-DD).');
      return;
    }

    const body: UpdateRecurringInput = {
      payee: trimmedPayee,
      description: trimmedDesc,
      icon: editIcon.trim(),
      category: editCategory || undefined,
      tags: parseTagsText(editTags),
      amount_minor: amountMinor,
      paid_by_user_id: editPaidBy,
      frequency: editFrequency,
      next_run_date: editNextRunDate.trim(),
      ...(parsedDayOfMonth !== undefined ? { day_of_month: parsedDayOfMonth } : {}),
    };

    if (editUseDefaultSplit) {
      body.split_mode = 'default';
    } else {
      const compiled = compileSplitDraft(
        editSplitDraft,
        members,
        amountMinor,
        currency,
        editPaidBy,
      );
      if (compiled.error || !compiled.payload) {
        setSaveError(compiled.error ?? 'Invalid split configuration.');
        return;
      }
      body.split_mode = compiled.payload.split_mode as Exclude<SplitMode, 'itemized'>;
      body.participants = compiled.payload.participants;
      body.exact_minor = compiled.payload.exact_minor;
      body.percents = compiled.payload.percents;
      body.shares = compiled.payload.shares;
    }

    setSaving(true);
    try {
      const res = await api.updateRecurringRule(groupId, ruleId, body);
      setDetail((prev) => (prev ? { ...prev, rule: res.rule } : prev));
      closeEditMode();
      setStatusMsg('Recurring bill updated. Previous expenses remain unchanged.');
      onLoadedTitle?.(formatExpenseTitle(res.rule.payee, res.rule.description));
      onMutated();
      triggerReload();
    } catch (err) {
      setSaveError(err instanceof Error ? err.message : 'Failed to update recurring bill.');
    } finally {
      setSaving(false);
    }
  };

  const isEditDirty =
    isEditing &&
    editInitialSnapshot !== '' &&
    serializeRecurringEditForm({
      payee: editPayee,
      desc: editDesc,
      icon: editIcon,
      dollars: editDollars,
      paidBy: editPaidBy,
      category: editCategory,
      tags: editTags,
      frequency: editFrequency,
      dayOfMonth: editDayOfMonth,
      nextRunDate: editNextRunDate,
      useDefaultSplit: editUseDefaultSplit,
      splitDraft: editSplitDraft,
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

  const handleDiscard = () => {
    const action = pendingDiscardAction;
    closeEditMode();
    if (action === 'back') {
      onBack();
    }
  };

  const handleKeepEditing = () => {
    setPendingDiscardAction(null);
  };

  const handleFrequencyChange = (nextFreq: RecurringFrequency, nextDayOfMonth?: string) => {
    setEditFrequency(nextFreq);
    if (nextDayOfMonth !== undefined) {
      setEditDayOfMonth(nextDayOfMonth);
    }
  };

  return {
    isEditing,
    setIsEditing,
    isEditingRef,
    consumedInitialEditRef,
    editPayeeRef,
    editPayee,
    setEditPayee,
    editDesc,
    setEditDesc,
    editIcon,
    setEditIcon,
    editDollars,
    setEditDollars,
    editPaidBy,
    setEditPaidBy,
    editCategory,
    setEditCategory,
    editTags,
    setEditTags,
    editFrequency,
    handleFrequencyChange,
    editDayOfMonth,
    setEditDayOfMonth,
    editNextRunDate,
    setEditNextRunDate,
    editUseDefaultSplit,
    setEditUseDefaultSplit,
    editSplitDraft,
    setEditSplitDraft,
    pendingDiscardAction,
    saving,
    saveError,
    initEditForm,
    handleOpenEdit,
    handleSaveEdit,
    handleRequestCancelEdit,
    handleRequestBack,
    handleDiscard,
    handleKeepEditing,
  };
}
