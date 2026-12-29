import { useEffect, useId, useMemo, useRef, useState, type FormEvent } from 'react';
import {
  api,
  ApiError,
  type GroupMemberDTO,
  type LinkableExpenseDTO,
  type RecurringRuleDetailDTO,
  type RecurringRuleDTO,
  type UpdateRecurringInput,
} from '../../api/client';
import { formatDateWithYear, formatShortDate } from '../../lib/dates';
import { formatExpenseTitle, splitExpenseDisplay } from '../../lib/expenseLabel';
import {
  currencyExponent,
  currencyInputMode,
  currencySymbol,
  formatMinor,
  formatNum,
  formatSignedMinor,
  minorToInputValue,
  normalizeCurrency,
  parseDecimalToMinor,
} from '../../lib/money';
import { resolveCategoryIcon, resolveItemIcon } from '../../lib/categories';
import {
  formatFrequencyBadge,
  formatFrequencyRepeatDetail,
  isDayOfMonthAnchored,
  normalizeRecurringFrequency,
  RECURRING_FREQUENCY_OPTIONS,
  type RecurringFrequency,
} from '../../lib/recurring';
import { ConfirmDialog, DiscardChangesDialog } from '../ui/ConfirmDialog';
import { CopyLinkButton } from '../ui/CopyLinkButton';
import { EmojiField } from '../ui/EmojiPicker';
import { ModalDialog } from '../ui/ModalDialog';
import {
  compileSplitDraft,
  createInitialSplitDraft,
  serializeSplitDraft,
  SplitEditor,
  type SplitDraftState,
  type SplitMode,
} from '../expenses/SplitEditor';
import { parseTagsText, TagsAutocompleteInput } from '../expenses/TagsAutocompleteInput';
import { UserAvatar } from '../ui/UserAvatar';

interface RecurringDetailViewProps {
  groupId: string;
  groupCurrency?: string;
  ruleId: string;
  members: GroupMemberDTO[];
  groupCategories: string[];
  groupCategoryIcons?: Record<string, string>;
  suggestedTags?: string[];
  currentUserId: string;
  backLabel?: string;
  initialEdit?: boolean;
  onInitialEditConsumed?: () => void;
  onBack: () => void;
  onOpenExpense: (expenseId: string) => void;
  onConfirmRecurring: (rule: RecurringRuleDTO, amountMinor: number) => Promise<boolean>;
  onSkipRecurring: (rule: RecurringRuleDTO) => void;
  onStopRecurring: (rule: RecurringRuleDTO) => void;
  busyRecurringIds: ReadonlySet<string>;
  externalError?: string;
  externalStatus?: string;
  onClearExternalStatus?: () => void;
  onMutated: () => void;
  onLoadedTitle?: (title: string) => void;
  refreshTick?: number;
  onEditingChange?: (editing: boolean) => void;
  offline?: boolean;
}

function summarizeRuleSplit(
  rule: RecurringRuleDTO,
  memberNames: Map<string, string>,
  currency: string,
): string {
  switch (rule.split_mode) {
    case 'default':
      return 'Follows group default split';
    case 'equal': {
      const participants = rule.split_config.participants ?? [];
      if (participants.length === 0) return 'Equal split';
      return `Equal (${participants.map((id) => memberNames.get(id) ?? id).join(', ')})`;
    }
    case 'exact': {
      const entries = Object.entries(rule.split_config.exact_minor ?? {});
      if (entries.length === 0) return 'Exact split';
      return `Exact (${entries
        .map(([id, amt]) => `${memberNames.get(id) ?? id} ${formatMinor(amt, currency)}`)
        .join(', ')})`;
    }
    case 'percent': {
      const entries = Object.entries(rule.split_config.percents ?? {});
      if (entries.length === 0) return 'Percent split';
      return `Percent (${entries
        .map(([id, pct]) => `${memberNames.get(id) ?? id} ${formatNum(pct)}%`)
        .join(' / ')})`;
    }
    case 'shares': {
      const entries = Object.entries(rule.split_config.shares ?? {});
      if (entries.length === 0) return 'Shares split';
      return `Shares (${entries
        .map(([id, sh]) => `${memberNames.get(id) ?? id} ${formatNum(sh)}`)
        .join(' : ')})`;
    }
    case 'personal':
      return `Personal (100% ${memberNames.get(rule.paid_by_user_id) ?? rule.paid_by_name} · ${formatMinor(0, currency)} balance impact)`;
    default:
      return rule.split_mode;
  }
}

function createSplitDraftFromRule(
  rule: RecurringRuleDTO,
  members: GroupMemberDTO[],
  currency: string,
): SplitDraftState {
  const mode: SplitMode =
    rule.split_mode === 'equal' ||
    rule.split_mode === 'exact' ||
    rule.split_mode === 'percent' ||
    rule.split_mode === 'shares' ||
    rule.split_mode === 'personal'
      ? rule.split_mode
      : 'equal';
  return createInitialSplitDraft(members, mode, {
    participants: rule.split_config.participants ?? undefined,
    exacts: rule.split_config.exact_minor ?? undefined,
    percents: rule.split_config.percents ?? undefined,
    shares: rule.split_config.shares ?? undefined,
    amountMinor: rule.amount_minor,
    currency,
  });
}

function tokenizeMatchText(s: string): Set<string> {
  const tokens = new Set<string>();
  for (const part of s.toLowerCase().split(/[^\p{L}\p{N}]+/u)) {
    if (part.length >= 3) {
      tokens.add(part);
    }
  }
  return tokens;
}

function scoreLinkCandidateMatch(
  rule: Pick<RecurringRuleDTO, 'payee' | 'description'>,
  cand: Pick<LinkableExpenseDTO, 'payee' | 'description'>,
): number {
  const rPayee = rule.payee.trim().toLowerCase();
  const rTitle = formatExpenseTitle(rule.payee, rule.description).trim().toLowerCase();
  const ePayee = cand.payee.trim().toLowerCase();
  const eTitle = formatExpenseTitle(cand.payee, cand.description).trim().toLowerCase();

  if ((rPayee && rPayee === ePayee) || (rTitle && rTitle === eTitle)) {
    return 3;
  }
  if (
    (rPayee && ePayee && (ePayee.includes(rPayee) || rPayee.includes(ePayee))) ||
    (rTitle && eTitle && (eTitle.includes(rTitle) || rTitle.includes(eTitle))) ||
    (rPayee && eTitle && eTitle.includes(rPayee)) ||
    (ePayee && rTitle && rTitle.includes(ePayee))
  ) {
    return 2;
  }
  const rTokens = tokenizeMatchText(`${rule.payee} ${rule.description}`);
  const eTokens = tokenizeMatchText(`${cand.payee} ${cand.description}`);
  for (const tok of rTokens) {
    if (eTokens.has(tok)) {
      return 1;
    }
  }
  return 0;
}

function hasTooManyDecimals(raw: string, currency = 'USD'): boolean {
  const maxDecimals = currencyExponent(currency);
  const cleaned = raw.trim().replace(/^[¥￥$]\s*/, '');
  const dot = cleaned.indexOf('.');
  return dot >= 0 && cleaned.slice(dot + 1).length > maxDecimals;
}

export function RecurringDetailView({
  groupId,
  groupCurrency = 'USD',
  ruleId,
  members,
  groupCategories,
  groupCategoryIcons,
  suggestedTags = [],
  currentUserId,
  backLabel = 'Back to Recurring',
  initialEdit = false,
  onInitialEditConsumed,
  onBack,
  onOpenExpense,
  onConfirmRecurring,
  onSkipRecurring,
  onStopRecurring,
  busyRecurringIds,
  externalError = '',
  externalStatus = '',
  onClearExternalStatus,
  onMutated,
  onLoadedTitle,
  refreshTick = 0,
  onEditingChange,
  offline = false,
}: RecurringDetailViewProps) {
  const currency = normalizeCurrency(groupCurrency);
  const symbol = currencySymbol(currency);
  const amountStep = currencyExponent(currency) === 0 ? '1' : '0.01';
  const amountInputMode = currencyInputMode(currency);
  const zeroStr = formatMinor(0, currency);
  const [detail, setDetail] = useState<RecurringRuleDetailDTO | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [actionError, setActionError] = useState('');
  const lastLoadedKeyRef = useRef('');
  const isEditingRef = useRef(false);
  const onEditingChangeRef = useRef(onEditingChange);
  onEditingChangeRef.current = onEditingChange;
  const [statusMsg, setStatusMsg] = useState('');
  const [reloadTick, setReloadTick] = useState(0);
  const loadSeqRef = useRef(0);

  const clearStatus = () => {
    setStatusMsg('');
    onClearExternalStatus?.();
  };

  // Due-occurrence confirm form state.
  const [dueAmountInput, setDueAmountInput] = useState('');
  const [dueError, setDueError] = useState('');
  const [confirmedRunDate, setConfirmedRunDate] = useState<string | null>(null);
  const dueInputRef = useRef<HTMLInputElement>(null);

  // Intentional Edit Rule panel state.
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

  // Link Existing Expense modal state.
  const [linkModalOpen, setLinkModalOpen] = useState(false);
  const [linkQuery, setLinkQuery] = useState('');
  const [linkCandidates, setLinkCandidates] = useState<LinkableExpenseDTO[]>([]);
  const [linkHasMore, setLinkHasMore] = useState(false);
  const [linkTotalCount, setLinkTotalCount] = useState(0);
  const [linkLoading, setLinkLoading] = useState(false);
  const [linkError, setLinkError] = useState('');
  const [selectedLinks, setSelectedLinks] = useState<Map<string, { reassigned: boolean }>>(
    () => new Map(),
  );
  const [linking, setLinking] = useState(false);
  const [unlinkingId, setUnlinkingId] = useState<string | null>(null);
  const unlinkingRef = useRef(false);
  const activeRuleKeyRef = useRef(`${groupId}:${ruleId}`);
  activeRuleKeyRef.current = `${groupId}:${ruleId}`;
  const [unlinkTarget, setUnlinkTarget] = useState<
    RecurringRuleDetailDTO['instances'][number] | null
  >(null);
  const [unlinkError, setUnlinkError] = useState('');
  const [selectedInstanceIds, setSelectedInstanceIds] = useState<Set<string>>(() => new Set());
  const [bulkUnlinkConfirmOpen, setBulkUnlinkConfirmOpen] = useState(false);
  const [bulkUnlinking, setBulkUnlinking] = useState(false);
  const [bulkUnlinkError, setBulkUnlinkError] = useState('');
  const linkSeqRef = useRef(0);
  const selectAllRef = useRef<HTMLInputElement>(null);
  const instanceSelectAllRef = useRef<HTMLInputElement>(null);

  const dueAmountId = useId();
  const dueErrId = useId();
  const payeeId = useId();
  const descId = useId();
  const iconId = useId();
  const amountId = useId();
  const paidById = useId();
  const categoryId = useId();
  const tagsId = useId();
  const freqId = useId();
  const anchorDayId = useId();
  const nextRunId = useId();
  const defaultSplitId = useId();
  const linkSearchId = useId();
  const linkSelectAllId = useId();
  const instanceSelectAllId = useId();

  const memberNames = useMemo(
    () => new Map(members.map((m) => [m.id, m.name])),
    [members],
  );

  const serializeRecurringEditForm = (vals: {
    payee: string;
    desc: string;
    icon: string;
    dollars: string;
    paidBy: string;
    category: string;
    tags: string;
    frequency: RecurringFrequency;
    dayOfMonth: string;
    nextRunDate: string;
    useDefaultSplit: boolean;
    splitDraft: SplitDraftState;
  }) =>
    JSON.stringify({
      payee: vals.payee,
      desc: vals.desc,
      icon: vals.icon,
      dollars: vals.dollars,
      paidBy: vals.paidBy,
      category: vals.category,
      tags: vals.tags,
      frequency: vals.frequency,
      dayOfMonth: isDayOfMonthAnchored(vals.frequency) ? vals.dayOfMonth : '',
      nextRunDate: vals.nextRunDate,
      useDefaultSplit: vals.useDefaultSplit,
      split: vals.useDefaultSplit ? '' : serializeSplitDraft(vals.splitDraft),
    });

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

  useEffect(() => {
    const requestKey = `${groupId}:${ruleId}`;
    const isSilentRefresh =
      lastLoadedKeyRef.current === requestKey && detail !== null;
    if (isSilentRefresh && isEditingRef.current) {
      return;
    }
    const seq = ++loadSeqRef.current;
    const controller = new AbortController();
    if (!isSilentRefresh) {
      setLoading(true);
      setLoadError('');
    }
    api
      .getRecurringRule(groupId, ruleId, controller.signal)
      .then((res) => {
        if (controller.signal.aborted || seq !== loadSeqRef.current) {
          return;
        }
        if (isSilentRefresh && isEditingRef.current) {
          return;
        }
        lastLoadedKeyRef.current = requestKey;
        setDetail(res);
        setLoading(false);
        onLoadedTitle?.(formatExpenseTitle(res.rule.payee, res.rule.description));
        if (initialEdit && res.rule.active && !consumedInitialEditRef.current) {
          consumedInitialEditRef.current = true;
          initEditForm(res.rule);
          setIsEditing(true);
          onInitialEditConsumed?.();
          window.requestAnimationFrame(() => editPayeeRef.current?.focus());
        }
      })
      .catch((err) => {
        if (controller.signal.aborted || seq !== loadSeqRef.current) {
          return;
        }
        if (isSilentRefresh) {
          return;
        }
        setLoadError(
          err instanceof ApiError
            ? err.message
            : err instanceof Error
              ? err.message
              : 'Failed to load recurring bill.',
        );
        setLoading(false);
      });
    return () => controller.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [groupId, ruleId, reloadTick, refreshTick]);

  // Debounced live search when Link Existing Expense modal is open.
  useEffect(() => {
    if (!linkModalOpen) {
      return;
    }
    const seq = ++linkSeqRef.current;
    const controller = new AbortController();
    setLinkLoading(true);
    setLinkError('');
    const timer = window.setTimeout(() => {
      api
        .listLinkableExpenses(groupId, ruleId, linkQuery, controller.signal)
        .then((res) => {
          if (!controller.signal.aborted && seq === linkSeqRef.current) {
            setLinkCandidates(res.expenses);
            setLinkHasMore(res.hasMore);
            setLinkTotalCount(res.totalCount);
            setLinkLoading(false);
          }
        })
        .catch((err) => {
          if (!controller.signal.aborted && seq === linkSeqRef.current) {
            setLinkError(
              err instanceof Error ? err.message : 'Failed to load linkable expenses.',
            );
            setLinkLoading(false);
          }
        });
    }, 150);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [linkModalOpen, groupId, ruleId, linkQuery]);

  useEffect(() => {
    if (!detail?.rule) {
      return;
    }
    setDueAmountInput(minorToInputValue(detail.rule.amount_minor, currency));
    setDueError('');
  }, [detail?.rule.id, detail?.rule.next_run_date, detail?.rule.amount_minor, currency]);

  useEffect(() => {
    setConfirmedRunDate((prev) =>
      prev && detail?.rule.is_due && prev === detail.rule.next_run_date ? prev : null,
    );
  }, [detail?.rule.id, detail?.rule.next_run_date, detail?.rule.is_due]);

  const handleConfirmDue = async (e: FormEvent) => {
    e.preventDefault();
    if (offline) {
      setActionError("You're offline — reconnect to confirm recurring bills.");
      return;
    }
    if (!detail || !detail.rule.active || !detail.rule.is_due || busyRecurringIds.has(detail.rule.id)) {
      return;
    }
    const maxDecimals = currencyExponent(currency);
    const decimalErrMsg =
      maxDecimals === 0
        ? `Enter a whole ${currency} amount (no decimals).`
        : `Enter at most ${maxDecimals} decimal places.`;
    if (hasTooManyDecimals(dueAmountInput, currency)) {
      setDueError(decimalErrMsg);
      dueInputRef.current?.focus();
      return;
    }
    const minor = parseDecimalToMinor(dueAmountInput, currency);
    if (minor === null || minor <= 0) {
      setDueError(`Enter an amount greater than ${zeroStr}.`);
      dueInputRef.current?.focus();
      return;
    }
    setDueError('');
    setActionError('');
    clearStatus();
    const confirmedDate = detail.rule.next_run_date;
    const ok = await onConfirmRecurring(detail.rule, minor);
    if (ok) {
      setConfirmedRunDate(confirmedDate);
      setStatusMsg(
        `Confirmed ${formatMinor(minor, currency)} for ${formatDateWithYear(confirmedDate)}.`,
      );
    }
  };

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
      const compiled = compileSplitDraft(editSplitDraft, members, amountMinor, currency, editPaidBy);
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
      setReloadTick((t) => t + 1);
    } catch (err) {
      setSaveError(
        err instanceof Error ? err.message : 'Failed to update recurring bill.',
      );
    } finally {
      setSaving(false);
    }
  };

  const closeLinkModal = (force = false) => {
    if (linking && !force) {
      return;
    }
    setLinkModalOpen(false);
    setLinkQuery('');
    setLinkError('');
    setSelectedLinks(new Map());
  };

  const sortedLinkCandidates = useMemo(() => {
    const rule = detail?.rule;
    if (!rule || linkCandidates.length <= 1) {
      return linkCandidates;
    }
    return linkCandidates
      .map((cand, index) => ({
        cand,
        score: scoreLinkCandidateMatch(rule, cand),
        alreadyLinked: Boolean(cand.current_recurring_rule_id),
        index,
      }))
      .sort((a, b) => {
        if (a.score !== b.score) {
          return b.score - a.score;
        }
        if (a.alreadyLinked !== b.alreadyLinked) {
          return a.alreadyLinked ? 1 : -1;
        }
        return a.index - b.index;
      })
      .map((entry) => entry.cand);
  }, [detail?.rule, linkCandidates]);

  const selectableLinkIds = useMemo(
    () => sortedLinkCandidates.filter((c) => !c.current_recurring_rule_id).map((c) => c.id),
    [sortedLinkCandidates],
  );

  const selectedSelectableCount = useMemo(
    () => selectableLinkIds.reduce((count, id) => count + (selectedLinks.has(id) ? 1 : 0), 0),
    [selectableLinkIds, selectedLinks],
  );

  const allSelectableChecked =
    selectableLinkIds.length > 0 && selectedSelectableCount === selectableLinkIds.length;
  const someSelectableChecked = selectedSelectableCount > 0 && !allSelectableChecked;

  useEffect(() => {
    if (selectAllRef.current) {
      selectAllRef.current.indeterminate = someSelectableChecked;
    }
  }, [someSelectableChecked, linkModalOpen, linkLoading, selectableLinkIds.length]);

  const selectedReassignCount = useMemo(() => {
    let count = 0;
    for (const meta of selectedLinks.values()) {
      if (meta.reassigned) {
        count++;
      }
    }
    return count;
  }, [selectedLinks]);

  const hiddenSelectedCount = useMemo(() => {
    if (selectedLinks.size === 0) {
      return 0;
    }
    const visibleIds = new Set(sortedLinkCandidates.map((c) => c.id));
    let hidden = 0;
    for (const id of selectedLinks.keys()) {
      if (!visibleIds.has(id)) {
        hidden++;
      }
    }
    return hidden;
  }, [selectedLinks, sortedLinkCandidates]);

  const handleToggleLinkCandidate = (cand: LinkableExpenseDTO) => {
    setSelectedLinks((prev) => {
      const next = new Map(prev);
      if (next.has(cand.id)) {
        next.delete(cand.id);
      } else {
        next.set(cand.id, { reassigned: Boolean(cand.current_recurring_rule_id) });
      }
      return next;
    });
  };

  const handleToggleSelectAll = () => {
    if (selectableLinkIds.length === 0) {
      return;
    }
    setSelectedLinks((prev) => {
      const next = new Map(prev);
      if (allSelectableChecked) {
        for (const id of selectableLinkIds) {
          next.delete(id);
        }
      } else {
        for (const id of selectableLinkIds) {
          next.set(id, { reassigned: false });
        }
      }
      return next;
    });
  };

  const handleBulkAttach = async () => {
    if (linking || selectedLinks.size === 0) {
      return;
    }
    setLinkError('');
    setActionError('');
    clearStatus();
    setLinking(true);
    const ids = Array.from(selectedLinks.keys());
    try {
      const res = await api.bulkAttachExpensesToRecurring(groupId, ruleId, ids);
      closeLinkModal(true);
      const count = res.linked_count;
      if (count === 0) {
        setStatusMsg('Selected expenses are already linked to this recurring bill.');
      } else if (count === 1) {
        setStatusMsg(
          res.reassigned_count > 0
            ? '1 expense reassigned to this recurring bill.'
            : '1 expense linked to this recurring bill.',
        );
      } else if (res.reassigned_count > 0) {
        setStatusMsg(
          `${count} expenses linked to this recurring bill (${res.reassigned_count} reassigned).`,
        );
      } else {
        setStatusMsg(`${count} expenses linked to this recurring bill.`);
      }
      onMutated();
      setReloadTick((t) => t + 1);
    } catch (err) {
      setLinkError(
        err instanceof Error ? err.message : 'Failed to link selected expenses.',
      );
    } finally {
      setLinking(false);
    }
  };

  const handleDetach = async (expenseId: string) => {
    if (unlinkingRef.current || unlinkingId || bulkUnlinking) {
      return;
    }
    const keyAtStart = `${groupId}:${ruleId}`;
    unlinkingRef.current = true;
    setActionError('');
    setUnlinkError('');
    clearStatus();
    setUnlinkingId(expenseId);
    try {
      await api.detachExpenseFromRecurring(groupId, ruleId, expenseId);
      if (activeRuleKeyRef.current !== keyAtStart) {
        return;
      }
      setUnlinkTarget(null);
      setSelectedInstanceIds((prev) => {
        if (!prev.has(expenseId)) return prev;
        const next = new Set(prev);
        next.delete(expenseId);
        return next;
      });
      setStatusMsg('Expense unlinked from this recurring bill.');
      onMutated();
      setReloadTick((t) => t + 1);
    } catch (err) {
      if (activeRuleKeyRef.current === keyAtStart) {
        setUnlinkError(
          err instanceof Error ? err.message : 'Failed to unlink expense.',
        );
      }
    } finally {
      if (activeRuleKeyRef.current === keyAtStart) {
        unlinkingRef.current = false;
        setUnlinkingId(null);
      }
    }
  };

  useEffect(() => {
    unlinkingRef.current = false;
    setUnlinkingId(null);
    setUnlinkTarget(null);
    setUnlinkError('');
    setSelectedInstanceIds(new Set());
    setBulkUnlinkConfirmOpen(false);
    setBulkUnlinkError('');
  }, [groupId, ruleId]);

  useEffect(() => {
    const currentInstances = detail?.instances ?? [];
    if (currentInstances.length === 0) {
      setSelectedInstanceIds((prev) => (prev.size === 0 ? prev : new Set()));
      return;
    }
    const validIds = new Set(currentInstances.map((inst) => inst.id));
    setSelectedInstanceIds((prev) => {
      if (prev.size === 0) return prev;
      let changed = false;
      const next = new Set<string>();
      for (const id of prev) {
        if (validIds.has(id)) {
          next.add(id);
        } else {
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [detail?.instances]);

  const instanceList = detail?.instances ?? [];
  const selectedInstances = useMemo(
    () => instanceList.filter((inst) => selectedInstanceIds.has(inst.id)),
    [instanceList, selectedInstanceIds],
  );
  const selectedInstanceCount = selectedInstances.length;
  const allInstancesSelected =
    instanceList.length > 0 && selectedInstanceCount === instanceList.length;
  const someInstancesSelected = selectedInstanceCount > 0 && !allInstancesSelected;

  useEffect(() => {
    if (instanceSelectAllRef.current) {
      instanceSelectAllRef.current.indeterminate = someInstancesSelected;
    }
  }, [someInstancesSelected, instanceList.length]);

  useEffect(() => {
    if (bulkUnlinkConfirmOpen && selectedInstanceCount === 0 && !bulkUnlinking) {
      setBulkUnlinkConfirmOpen(false);
      setBulkUnlinkError('');
    }
  }, [bulkUnlinkConfirmOpen, selectedInstanceCount, bulkUnlinking]);

  const handleToggleInstance = (expenseId: string) => {
    setSelectedInstanceIds((prev) => {
      const next = new Set(prev);
      if (next.has(expenseId)) {
        next.delete(expenseId);
      } else {
        next.add(expenseId);
      }
      return next;
    });
  };

  const handleToggleSelectAllInstances = () => {
    if (instanceList.length === 0) {
      return;
    }
    setSelectedInstanceIds((prev) => {
      if (prev.size === instanceList.length) {
        return new Set();
      }
      return new Set(instanceList.map((inst) => inst.id));
    });
  };

  const closeBulkUnlinkModal = (force = false) => {
    if (bulkUnlinking && !force) {
      return;
    }
    setBulkUnlinkConfirmOpen(false);
    setBulkUnlinkError('');
  };

  const handleBulkDetach = async () => {
    if (bulkUnlinking || selectedInstanceCount === 0) {
      return;
    }
    setBulkUnlinkError('');
    setActionError('');
    clearStatus();
    setBulkUnlinking(true);
    const ids = selectedInstances.map((inst) => inst.id);
    try {
      const res = await api.bulkDetachExpensesFromRecurring(groupId, ruleId, ids);
      closeBulkUnlinkModal(true);
      setSelectedInstanceIds(new Set());
      const count = res.unlinked_count;
      if (count === 0) {
        setStatusMsg('Selected expenses were already unlinked from this recurring bill.');
      } else if (count === 1) {
        setStatusMsg('1 expense unlinked from this recurring bill.');
      } else {
        setStatusMsg(`${count} expenses unlinked from this recurring bill.`);
      }
      onMutated();
      setReloadTick((t) => t + 1);
    } catch (err) {
      setBulkUnlinkError(
        err instanceof Error ? err.message : 'Failed to unlink selected expenses.',
      );
    } finally {
      setBulkUnlinking(false);
    }
  };

  const categoriesForSelect = useMemo(() => {
    const out = [...groupCategories];
    const currentCat = detail?.rule.category;
    if (currentCat && !out.some((c) => c.toLowerCase() === currentCat.toLowerCase())) {
      out.push(currentCat);
    }
    if (out.length === 0) {
      out.push('Other');
    }
    return out;
  }, [groupCategories, detail?.rule.category]);

  // Up to 12 most recent instances in reverse chronological order (newest -> oldest) for the trend bar chart.
  const trendInstances = useMemo(() => {
    if (!detail || detail.instances.length === 0) {
      return [];
    }
    return detail.instances.slice(0, 12);
  }, [detail]);

  const maxTrendAmount = useMemo(() => {
    let m = 0;
    for (const inst of trendInstances) {
      if (inst.amount_minor > m) m = inst.amount_minor;
    }
    return m || 1;
  }, [trendInstances]);

  if (loading && !detail) {
    return (
      <section className="stack-md" aria-label="Recurring bill detail">
        <div className="detail-nav">
          <button type="button" className="btn btn-sm" onClick={onBack}>
            ← {backLabel}
          </button>
        </div>
        <div className="card">
          <p className="muted" style={{ margin: 0 }}>
            Loading recurring bill…
          </p>
        </div>
      </section>
    );
  }

  if (loadError && !detail) {
    return (
      <section className="stack-md" aria-label="Recurring bill detail">
        <div className="detail-nav">
          <button type="button" className="btn btn-sm" onClick={onBack}>
            ← {backLabel}
          </button>
        </div>
        <div className="alert alert-danger" role="alert">
          {loadError}
        </div>
      </section>
    );
  }

  if (!detail) {
    return null;
  }

  const { rule, instances, stats } = detail;
  const { primary, secondary } = splitExpenseDisplay(rule.payee, rule.description);
  const fullTitle = formatExpenseTitle(rule.payee, rule.description);
  const busy = busyRecurringIds.has(rule.id);
  const editAmountMinor = parseDecimalToMinor(editDollars, currency) ?? rule.amount_minor;
  const anchoredEdit = isDayOfMonthAnchored(editFrequency);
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

  return (
    <section className="stack-md recurring-detail-view" aria-labelledby="recurring-detail-title">
      <div className="detail-nav">
        <button type="button" className="btn btn-sm" disabled={saving} onClick={handleRequestBack}>
          ← {backLabel}
        </button>
        <CopyLinkButton
          target={{ kind: 'recurring', groupId, ruleId }}
          ariaLabel={`Copy link to recurring bill ${fullTitle}`}
        />
      </div>

      {offline && (
        <div className="alert alert-warn" role="status" aria-live="polite">
          Offline — reconnect to modify recurring bills.
        </div>
      )}
      {(statusMsg || externalStatus) && (
        <div className="alert alert-ok" role="status" aria-live="polite">
          {statusMsg || externalStatus}
        </div>
      )}
      {(actionError || externalError) && (
        <div className="alert alert-danger" role="alert">
          {actionError || externalError}
        </div>
      )}

      <article className="card detail-card stack-md">
        <header className="detail-header recurring-detail-header">
          <div className="detail-title-block">
            <h1 id="recurring-detail-title" className="detail-title">
              <span aria-hidden="true">
                {resolveItemIcon(rule.icon, rule.category, groupCategoryIcons)}
              </span>{' '}
              {primary}
            </h1>
            {secondary && <p className="detail-subtitle">{secondary}</p>}
            <div className="card-title-row" style={{ marginTop: '0.35rem' }}>
              <span className={`badge ${rule.active ? 'badge-ok' : 'badge-warn'}`}>
                {rule.active ? 'Active' : 'Stopped'}
              </span>
              {rule.is_due && <span className="badge badge-accent">Due now</span>}
              <span className="badge">{formatFrequencyBadge(rule.frequency)}</span>
              {rule.category && (
                <span className="badge badge-category">{rule.category}</span>
              )}
              {rule.tags.map((t) => (
                <span key={t} className="badge">
                  #{t}
                </span>
              ))}
            </div>
            <p className="card-meta" style={{ margin: '0.4rem 0 0' }}>
              {formatFrequencyRepeatDetail(rule.frequency, rule.day_of_month, rule.next_run_date)} ·{' '}
              Next due: {formatDateWithYear(rule.next_run_date)} ·{' '}
              <span className="avatar-inline-meta">
                <UserAvatar
                  size="sm"
                  user={
                    members.find((m) => m.id === rule.paid_by_user_id) ?? {
                      id: rule.paid_by_user_id,
                      name: rule.paid_by_name || 'Member',
                    }
                  }
                />
                <span>
                  {rule.paid_by_user_id === currentUserId
                    ? 'You pay'
                    : `Paid by ${rule.paid_by_name}`}
                </span>
              </span>
            </p>
            <p className="card-meta" style={{ margin: '0.2rem 0 0' }}>
              {summarizeRuleSplit(rule, memberNames, currency)}
            </p>
          </div>

          <div className="detail-amount-block">
            <div className="detail-total tabular">{formatMinor(rule.amount_minor, currency)}</div>
            <div className="card-meta">Expected per cycle</div>
            {rule.active && !isEditing && (
              <div className="detail-actions">
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  disabled={offline || busy}
                  title={offline ? 'Requires an internet connection' : undefined}
                  onClick={handleOpenEdit}
                >
                  Edit Rule
                </button>
                <button
                  type="button"
                  className="btn btn-danger btn-sm"
                  disabled={offline || busy}
                  title={offline ? 'Requires an internet connection' : undefined}
                  onClick={() => onStopRecurring(rule)}
                >
                  {busy ? 'Stopping…' : 'Stop repeating'}
                </button>
              </div>
            )}
          </div>
        </header>

        {rule.active && rule.is_due && !isEditing && confirmedRunDate !== rule.next_run_date && (
          <form
            className="recurring-due-panel stack-sm"
            aria-label={`Confirm or skip ${fullTitle}`}
            noValidate
            onSubmit={handleConfirmDue}
          >
            <div className="recurring-due-header">
              <div>
                <div className="recurring-due-title">
                  Occurrence due {formatDateWithYear(rule.next_run_date)}
                </div>
                <div className="card-meta tabular">
                  {zeroStr} impact until confirmed
                </div>
              </div>
            </div>

            <div className="recurring-due-controls">
              <div className="recurring-due-amount-field">
                <label htmlFor={dueAmountId} className="recurring-due-amount-label">
                  Adjust ({symbol})
                </label>
                <div className="recurring-due-amount-control">
                  <input
                    ref={dueInputRef}
                    id={dueAmountId}
                    name="amount_dollars"
                    type="number"
                    inputMode={amountInputMode}
                    step={amountStep}
                    min={amountStep}
                    required
                    disabled={offline || busy}
                    aria-invalid={dueError ? 'true' : undefined}
                    aria-describedby={dueError ? dueErrId : undefined}
                    className="input input-compact mono tabular recurring-due-amount-input"
                    value={dueAmountInput}
                    onChange={(e) => {
                      setDueAmountInput(e.target.value);
                      if (dueError) {
                        setDueError('');
                      }
                    }}
                  />
                  {dueError && (
                    <div id={dueErrId} className="error-msg error-msg-shown" role="alert">
                      {dueError}
                    </div>
                  )}
                </div>
              </div>

              <div className="recurring-due-actions">
                <button
                  type="submit"
                  className="btn btn-primary btn-sm"
                  disabled={offline || busy}
                  title={offline ? 'Requires an internet connection' : undefined}
                >
                  {busy ? 'Saving…' : 'Confirm'}
                </button>
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={offline || busy}
                  title={offline ? 'Requires an internet connection' : undefined}
                  onClick={() => onSkipRecurring(rule)}
                >
                  Skip
                </button>
              </div>
            </div>
          </form>
        )}

        {isEditing && rule.active && (
          <form className="edit-panel stack-md" noValidate onSubmit={handleSaveEdit}>
            <div className="flex-between">
              <strong style={{ fontSize: '0.92rem' }}>Edit Recurring Rule</strong>
            </div>

            <div className="alert alert-warn" style={{ margin: 0 }}>
              Non-retroactive: changes apply only to future occurrences and never modify previously posted expenses.
            </div>

            {saveError && (
              <div className="alert alert-danger" role="alert">
                {saveError}
              </div>
            )}

            <div className="form-row-2">
              <div className="field">
                <label htmlFor={payeeId}>Payee (optional)</label>
                <input
                  ref={editPayeeRef}
                  id={payeeId}
                  type="text"
                  className="input"
                  maxLength={120}
                  value={editPayee}
                  onChange={(e) => setEditPayee(e.target.value)}
                />
              </div>
              <div className="field">
                <label htmlFor={descId}>Description</label>
                <input
                  id={descId}
                  type="text"
                  className="input"
                  maxLength={200}
                  value={editDesc}
                  onChange={(e) => setEditDesc(e.target.value)}
                />
              </div>
            </div>

            <div className="form-row-2">
              {(() => {
                const effectiveCat = editCategory || rule.category || 'Other';
                const inheritedIcon = resolveCategoryIcon(
                  effectiveCat,
                  groupCategoryIcons,
                );
                return (
                  <EmojiField
                    id={iconId}
                    label="Icon (optional override)"
                    value={editIcon}
                    placeholder={inheritedIcon}
                    maxLength={128}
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
              <div className="field">
                <label htmlFor={amountId}>Amount ({symbol})</label>
                <input
                  id={amountId}
                  type="number"
                  inputMode={amountInputMode}
                  step={amountStep}
                  min={amountStep}
                  className="input mono tabular"
                  value={editDollars}
                  onChange={(e) => setEditDollars(e.target.value)}
                />
              </div>
            </div>

            <div className="form-row-2">
              <div className="field">
                <label htmlFor={paidById}>Paid by</label>
                <select
                  id={paidById}
                  className="input"
                  value={editPaidBy}
                  onChange={(e) => setEditPaidBy(e.target.value)}
                >
                  {members.map((m) => (
                    <option key={m.id} value={m.id}>
                      {m.name}
                    </option>
                  ))}
                </select>
              </div>
              <div className="field">
                <label htmlFor={categoryId}>Category</label>
                <select
                  id={categoryId}
                  className="input"
                  value={editCategory}
                  onChange={(e) => setEditCategory(e.target.value)}
                >
                  {categoriesForSelect.map((c) => (
                    <option key={c} value={c}>
                      {c}
                    </option>
                  ))}
                </select>
              </div>
            </div>

            <TagsAutocompleteInput
              id={tagsId}
              label="Tags (comma-separated)"
              value={editTags}
              onChange={setEditTags}
              availableTags={suggestedTags}
              showSuggestionsOnlyWhenFocused
            />

            <div className="recurring-edit-schedule-grid">
              <div className="field">
                <label htmlFor={freqId}>Frequency</label>
                <select
                  id={freqId}
                  className="input"
                  value={editFrequency}
                  onChange={(e) => {
                    const nextFreq = normalizeRecurringFrequency(e.target.value);
                    const wasAnchored = isDayOfMonthAnchored(editFrequency);
                    setEditFrequency(nextFreq);
                    if (!wasAnchored && isDayOfMonthAnchored(nextFreq)) {
                      const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(editNextRunDate);
                      if (m) {
                        setEditDayOfMonth(String(Number(m[3])));
                      }
                    }
                  }}
                >
                  {RECURRING_FREQUENCY_OPTIONS.map((opt) => (
                    <option key={opt.value} value={opt.value}>
                      {opt.label}
                    </option>
                  ))}
                </select>
              </div>

              {anchoredEdit && (
                <div className="field">
                  <label htmlFor={anchorDayId}>Anchor Day (1–31)</label>
                  <input
                    id={anchorDayId}
                    type="number"
                    min={1}
                    max={31}
                    step={1}
                    className="input mono tabular"
                    value={editDayOfMonth}
                    onChange={(e) => setEditDayOfMonth(e.target.value)}
                  />
                </div>
              )}

              <div className="field">
                <label htmlFor={nextRunId}>Next Due Date</label>
                <input
                  id={nextRunId}
                  type="date"
                  className="input mono"
                  value={editNextRunDate}
                  onChange={(e) => setEditNextRunDate(e.target.value)}
                />
              </div>
            </div>

            <div className="stack-sm">
              <label className="settings-toggle-row" htmlFor={defaultSplitId}>
                <input
                  id={defaultSplitId}
                  type="checkbox"
                  checked={editUseDefaultSplit}
                  onChange={(e) => setEditUseDefaultSplit(e.target.checked)}
                />
                <span className="settings-toggle-copy">
                  <strong>Use group default split</strong>
                  <span className="hint">
                    Applies the group&apos;s current default split rule when confirming each bill.
                  </span>
                </span>
              </label>

              {!editUseDefaultSplit && (
                <SplitEditor
                  members={members}
                  draft={editSplitDraft}
                  onChange={setEditSplitDraft}
                  amountMinor={editAmountMinor}
                  currency={currency}
                  paidByUserId={editPaidBy}
                  allowedModes={['equal', 'exact', 'percent', 'shares', 'personal']}
                  idPrefix="recurring-edit-split"
                />
              )}
            </div>

            <div className="flex-wrap" style={{ justifyContent: 'flex-end' }}>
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
      </article>

      {stats.instance_count > 0 && (
        <section className="card stack-md" aria-labelledby="recurring-stats-heading">
          <div className="flex-between">
            <h2 id="recurring-stats-heading" className="settings-heading">
              History Summary &amp; Cost Trend
            </h2>
            <span className="hint tabular">
              {stats.instance_count} {stats.instance_count === 1 ? 'bill' : 'bills'} linked
            </span>
          </div>

          <div className="recurring-kpi-grid">
            <div className="recurring-kpi-card">
              <span className="recurring-kpi-label">Linked bills</span>
              <span className="recurring-kpi-value tabular">{stats.instance_count}</span>
            </div>
            <div className="recurring-kpi-card">
              <span className="recurring-kpi-label">Average</span>
              <span className="recurring-kpi-value tabular">{formatMinor(stats.average_minor, currency)}</span>
            </div>
            <div className="recurring-kpi-card">
              <span className="recurring-kpi-label">Total</span>
              <span className="recurring-kpi-value tabular">{formatMinor(stats.total_minor, currency)}</span>
            </div>
            <div className="recurring-kpi-card">
              <span className="recurring-kpi-label">Range</span>
              <span className="recurring-kpi-value tabular">
                {formatMinor(stats.min_minor, currency)}–{formatMinor(stats.max_minor, currency)}
              </span>
            </div>
            <div className="recurring-kpi-card">
              <span className="recurring-kpi-label">Latest vs previous</span>
              <span
                className={`recurring-kpi-value tabular ${
                  !stats.has_previous
                    ? 'muted'
                    : stats.delta_from_prev_minor > 0
                      ? 'tone-neg'
                      : stats.delta_from_prev_minor < 0
                        ? 'tone-pos'
                        : ''
                }`}
              >
                {stats.has_previous
                  ? stats.delta_from_prev_minor === 0
                    ? 'Unchanged'
                    : formatSignedMinor(stats.delta_from_prev_minor, currency)
                  : '—'}
              </span>
            </div>
          </div>

          <div className="recurring-trend-block">
            <div className="card-meta" style={{ marginBottom: '0.4rem' }}>
              Recent trend (newest → oldest{instances.length > 12 ? ', latest 12' : ''})
            </div>
            <ol className="recurring-trend-list" aria-label={`Cost trend for ${fullTitle}`}>
              {trendInstances.map((inst) => {
                const widthPct = Math.max(4, Math.round((inst.amount_minor / maxTrendAmount) * 100));
                return (
                  <li key={inst.id} className="recurring-trend-item">
                    <span className="recurring-trend-date mono tabular">
                      {formatShortDate(inst.expense_date)}
                    </span>
                    <div className="recurring-trend-track" aria-hidden="true">
                      <div
                        className="recurring-trend-bar"
                        style={{ width: `${widthPct}%` }}
                      />
                    </div>
                    <span className="recurring-trend-amount tabular">
                      {formatMinor(inst.amount_minor, currency)}
                    </span>
                  </li>
                );
              })}
            </ol>
          </div>
        </section>
      )}

      <section className="card stack-md" aria-labelledby="recurring-instances-heading">
        <div className="recurring-instances-header">
          <div className="recurring-instances-header-text">
            <h2 id="recurring-instances-heading" className="settings-heading">
              Past &amp; Linked Instances
            </h2>
            <p className="card-meta" style={{ margin: '0.15rem 0 0' }}>
              Expenses created from this rule or linked manually. Unlinking never deletes the expense or changes balances.
            </p>
          </div>
          <button
            type="button"
            className="btn btn-sm"
            disabled={offline}
            title={offline ? 'Requires an internet connection' : undefined}
            onClick={() => {
              setLinkError('');
              setLinkQuery('');
              setSelectedLinks(new Map());
              setLinkModalOpen(true);
            }}
          >
            + Link Existing Expenses
          </button>
        </div>

        {instances.length === 0 ? (
          <p className="muted" style={{ margin: 0, fontSize: '0.88rem' }}>
            No linked expenses yet. Confirm a due occurrence or link past expenses to track price history and trends.
          </p>
        ) : (
          <>
            <div className="recurring-instances-toolbar">
              <label className="recurring-link-select-all" htmlFor={instanceSelectAllId}>
                <input
                  ref={instanceSelectAllRef}
                  id={instanceSelectAllId}
                  type="checkbox"
                  className="recurring-link-checkbox"
                  checked={allInstancesSelected}
                  disabled={offline || bulkUnlinking || unlinkingId !== null}
                  onChange={handleToggleSelectAllInstances}
                />
                <span>Select all ({instances.length})</span>
              </label>

              {selectedInstanceCount > 0 && (
                <div className="recurring-instances-batch-bar" role="region" aria-label="Selected expenses actions">
                  <span className="card-meta tabular">
                    {selectedInstanceCount} selected{' · '}
                    <button
                      type="button"
                      className="recurring-link-clear"
                      disabled={bulkUnlinking}
                      onClick={() => setSelectedInstanceIds(new Set())}
                    >
                      Clear
                    </button>
                  </span>
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    disabled={offline || bulkUnlinking || unlinkingId !== null}
                    title={offline ? 'Requires an internet connection' : undefined}
                    onClick={() => {
                      setBulkUnlinkError('');
                      setBulkUnlinkConfirmOpen(true);
                    }}
                  >
                    {selectedInstanceCount === 1
                      ? 'Unlink 1 expense'
                      : `Unlink ${selectedInstanceCount} expenses`}
                  </button>
                </div>
              )}
            </div>

            <ul className="recurring-instances-list" aria-label={`Linked expenses for ${fullTitle}`}>
              {instances.map((inst) => {
                const titleParts = splitExpenseDisplay(inst.payee, inst.description);
                const instLabel = formatExpenseTitle(inst.payee, inst.description);
                const unlinking = unlinkingId === inst.id;
                const checked = selectedInstanceIds.has(inst.id);
                const selectId = `recurring-instance-opt-${inst.id}`;
                return (
                  <li
                    key={inst.id}
                    className={`recurring-instance-row ${checked ? 'is-selected' : ''}`}
                  >
                    <label className="recurring-instance-select" htmlFor={selectId}>
                      <input
                        id={selectId}
                        type="checkbox"
                        className="recurring-link-checkbox"
                        checked={checked}
                        disabled={offline || bulkUnlinking || unlinking}
                        onChange={() => handleToggleInstance(inst.id)}
                      />
                      <span className="visually-hidden">
                        Select {instLabel} ({formatDateWithYear(inst.expense_date)},{' '}
                        {formatMinor(inst.amount_minor, currency)})
                      </span>
                    </label>
                    <button
                      type="button"
                      className="recurring-instance-click"
                      onClick={() => onOpenExpense(inst.id)}
                    >
                      <span className="recurring-instance-icon" aria-hidden="true">
                        {resolveItemIcon(inst.icon, inst.category || rule.category, groupCategoryIcons)}
                      </span>
                      <div className="recurring-instance-main">
                        <div className="recurring-instance-title">
                          <span>{titleParts.primary}</span>
                          {titleParts.secondary && (
                            <span className="card-meta" style={{ fontWeight: 500 }}>
                              {' '}· {titleParts.secondary}
                            </span>
                          )}
                        </div>
                        <div className="card-meta">
                          {formatDateWithYear(inst.expense_date)} · Paid by {inst.paid_by_name} ·{' '}
                          <span className={`badge ${inst.is_settled ? 'badge-ok' : 'badge-warn'}`}>
                            {inst.is_settled ? 'Settled' : 'Open'}
                          </span>
                        </div>
                      </div>
                      <div className="recurring-instance-amounts">
                        <span className="tabular" style={{ fontWeight: 600 }}>
                          {formatMinor(inst.amount_minor, currency)}
                        </span>
                        <span
                          className={`card-net tabular ${
                            inst.user_net_minor > 0
                              ? 'tone-pos'
                              : inst.user_net_minor < 0
                                ? 'tone-neg'
                                : 'muted'
                          }`}
                        >
                          {inst.user_net_minor === 0
                            ? `Your net ${formatMinor(0, currency)}`
                            : `You ${formatSignedMinor(inst.user_net_minor, currency)}`}
                        </span>
                      </div>
                    </button>
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm recurring-instance-unlink"
                      disabled={offline || unlinking || bulkUnlinking}
                      title={offline ? 'Requires an internet connection' : undefined}
                      aria-label={`Unlink ${instLabel} from ${fullTitle}`}
                      onClick={(e) => {
                        e.stopPropagation();
                        setUnlinkError('');
                        setUnlinkTarget(inst);
                      }}
                    >
                      {unlinking ? 'Unlinking…' : 'Unlink'}
                    </button>
                  </li>
                );
              })}
            </ul>
          </>
        )}
      </section>

      <ModalDialog
        open={linkModalOpen}
        onClose={() => closeLinkModal()}
        disableClose={linking}
        title="Link Existing Expenses"
        subtitle={`Select past or open expenses to attach to ${fullTitle}.`}
        wide
      >
        <div className="recurring-link-modal stack-md">
          <div className="field">
            <label htmlFor={linkSearchId}>Search expenses</label>
            <input
              id={linkSearchId}
              type="search"
              className="input"
              placeholder="Search by payee, description, date, or amount…"
              value={linkQuery}
              onChange={(e) => setLinkQuery(e.target.value)}
            />
          </div>

          {linkError && (
            <div className="alert alert-danger" role="alert">
              {linkError}
            </div>
          )}

          {linkLoading ? (
            <p className="muted" style={{ margin: 0, fontSize: '0.88rem' }}>
              Searching expenses…
            </p>
          ) : sortedLinkCandidates.length === 0 ? (
            <p className="muted" style={{ margin: 0, fontSize: '0.88rem' }}>
              No matching expenses found to link.
            </p>
          ) : (
            <>
              <div className="recurring-link-toolbar">
                <label className="recurring-link-select-all" htmlFor={linkSelectAllId}>
                  <input
                    ref={selectAllRef}
                    id={linkSelectAllId}
                    type="checkbox"
                    className="recurring-link-checkbox"
                    checked={allSelectableChecked}
                    disabled={selectableLinkIds.length === 0 || linking}
                    onChange={handleToggleSelectAll}
                  />
                  <span>
                    {selectableLinkIds.length === 0
                      ? 'Select all (none unlinked)'
                      : `Select all (${selectableLinkIds.length})`}
                  </span>
                </label>
                {sortedLinkCandidates.length > selectableLinkIds.length && (
                  <span className="card-meta">
                    Already-linked items excluded from Select all
                  </span>
                )}
              </div>

              <ul className="recurring-link-list" aria-label="Linkable expenses">
                {sortedLinkCandidates.map((cand) => {
                  const candTitle = splitExpenseDisplay(cand.payee, cand.description);
                  const checked = selectedLinks.has(cand.id);
                  const checkboxId = `recurring-link-opt-${cand.id}`;
                  const alreadyLinked = Boolean(cand.current_recurring_rule_id);
                  return (
                    <li
                      key={cand.id}
                      className={`recurring-link-row ${checked ? 'is-selected' : ''}`}
                    >
                      <label className="recurring-link-row-label" htmlFor={checkboxId}>
                        <input
                          id={checkboxId}
                          type="checkbox"
                          className="recurring-link-checkbox"
                          checked={checked}
                          disabled={linking}
                          onChange={() => handleToggleLinkCandidate(cand)}
                        />
                        <div className="recurring-link-main">
                          <div className="card-title-row">
                            <span>
                              <span aria-hidden="true">
                                {resolveItemIcon(cand.icon, cand.category, groupCategoryIcons)}
                              </span>{' '}
                              {candTitle.primary}
                              {candTitle.secondary && (
                                <span className="card-meta" style={{ fontWeight: 500 }}>
                                  {' '}· {candTitle.secondary}
                                </span>
                              )}
                            </span>
                            {alreadyLinked && (
                              <span className="badge badge-warn">
                                Linked to {cand.current_recurring_rule_title || 'another rule'}
                              </span>
                            )}
                          </div>
                          <div className="card-meta tabular">
                            {formatDateWithYear(cand.expense_date)} · {formatMinor(cand.amount_minor, currency)} · Paid by {cand.paid_by_name}
                          </div>
                        </div>
                      </label>
                    </li>
                  );
                })}
              </ul>
              {linkHasMore && (
                <p className="hint" role="status" style={{ margin: 0 }}>
                  Showing first {sortedLinkCandidates.length}
                  {linkTotalCount > sortedLinkCandidates.length
                    ? ` of ${linkTotalCount}`
                    : ''}{' '}
                  matches — refine your search to see more.
                </p>
              )}
            </>
          )}

          <div className="recurring-link-footer">
            <div className="recurring-link-footer-meta">
              {selectedLinks.size > 0 ? (
                <span className="card-meta tabular">
                  {selectedLinks.size} selected
                  {selectedReassignCount > 0 ? ` · ${selectedReassignCount} to reassign` : ''}
                  {hiddenSelectedCount > 0 ? ` · ${hiddenSelectedCount} hidden by filter` : ''}
                  {' · '}
                  <button
                    type="button"
                    className="recurring-link-clear"
                    disabled={linking}
                    onClick={() => setSelectedLinks(new Map())}
                  >
                    Clear
                  </button>
                </span>
              ) : (
                <span className="card-meta">Select expenses to link</span>
              )}
            </div>
            <div className="recurring-link-footer-actions">
              <button
                type="button"
                className="btn btn-sm"
                disabled={linking}
                onClick={() => closeLinkModal()}
              >
                Cancel
              </button>
              <button
                type="button"
                className="btn btn-primary btn-sm"
                disabled={offline || selectedLinks.size === 0 || linking}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={() => void handleBulkAttach()}
              >
                {linking
                  ? 'Linking…'
                  : selectedLinks.size === 1
                    ? 'Link 1 expense'
                    : `Link ${selectedLinks.size} expenses`}
              </button>
            </div>
          </div>
        </div>
      </ModalDialog>

      <ModalDialog
        open={bulkUnlinkConfirmOpen}
        onClose={() => closeBulkUnlinkModal()}
        disableClose={bulkUnlinking}
        title={
          selectedInstanceCount === 1
            ? 'Unlink 1 expense?'
            : `Unlink ${selectedInstanceCount} expenses?`
        }
        subtitle={`Detach selected expenses from ${fullTitle}.`}
      >
        <div className="stack-md">
          <p className="hint" style={{ margin: 0 }}>
            Unlinking never deletes expenses or changes balances and checkpoints. You can re-link them at any time.
          </p>

          {bulkUnlinkError && (
            <div className="alert alert-danger" role="alert">
              {bulkUnlinkError}
            </div>
          )}

          {selectedInstances.length > 0 && (
            <ul
              className="recurring-unlink-preview-list"
              aria-label="Expenses to unlink"
            >
              {selectedInstances.map((inst) => {
                const titleParts = splitExpenseDisplay(inst.payee, inst.description);
                return (
                  <li key={inst.id} className="recurring-unlink-preview-item">
                    <span className="recurring-unlink-preview-main">
                      <span className="recurring-unlink-preview-date mono tabular">
                        {formatDateWithYear(inst.expense_date)}
                      </span>
                      <span className="recurring-unlink-preview-title">
                        {titleParts.primary}
                        {titleParts.secondary ? ` · ${titleParts.secondary}` : ''}
                      </span>
                    </span>
                    <span className="tabular" style={{ fontWeight: 600 }}>
                      {formatMinor(inst.amount_minor, currency)}
                    </span>
                  </li>
                );
              })}
            </ul>
          )}

          <div className="recurring-link-footer">
            <div className="recurring-link-footer-meta">
              <span className="card-meta tabular">
                {selectedInstanceCount} {selectedInstanceCount === 1 ? 'expense' : 'expenses'} selected
              </span>
            </div>
            <div className="recurring-link-footer-actions">
              <button
                type="button"
                className="btn btn-sm"
                data-initial-focus
                disabled={bulkUnlinking}
                onClick={() => closeBulkUnlinkModal()}
              >
                Cancel
              </button>
              <button
                type="button"
                className="btn btn-danger btn-sm"
                disabled={offline || bulkUnlinking || selectedInstanceCount === 0}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={() => void handleBulkDetach()}
              >
                {bulkUnlinking
                  ? 'Unlinking…'
                  : selectedInstanceCount === 1
                    ? 'Unlink 1 expense'
                    : `Unlink ${selectedInstanceCount} expenses`}
              </button>
            </div>
          </div>
        </div>
      </ModalDialog>

      <ConfirmDialog
        open={unlinkTarget !== null}
        title="Unlink expense?"
        description={
          unlinkTarget ? (
            <>
              Unlink{' '}
              <strong>
                {formatExpenseTitle(unlinkTarget.payee, unlinkTarget.description)}
              </strong>{' '}
              ({formatDateWithYear(unlinkTarget.expense_date)},{' '}
              {formatMinor(unlinkTarget.amount_minor, currency)}) from{' '}
              <strong>{fullTitle}</strong>? The expense itself and balances are unaffected,
              and you can re-link it later.
            </>
          ) : null
        }
        confirmLabel="Unlink"
        confirmVariant="danger"
        busy={unlinkTarget ? unlinkingId === unlinkTarget.id : false}
        busyLabel="Unlinking…"
        confirmDisabled={offline}
        confirmDisabledTitle="Requires an internet connection"
        error={unlinkError}
        onConfirm={() => {
          if (unlinkTarget) {
            void handleDetach(unlinkTarget.id);
          }
        }}
        onCancel={() => {
          setUnlinkTarget(null);
          setUnlinkError('');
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
    </section>
  );
}
