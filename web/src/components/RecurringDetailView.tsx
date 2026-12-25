import { useEffect, useId, useMemo, useRef, useState, type FormEvent } from 'react';
import {
  api,
  ApiError,
  type GroupMemberDTO,
  type LinkableExpenseDTO,
  type RecurringRuleDetailDTO,
  type RecurringRuleDTO,
  type UpdateRecurringInput,
} from '../api/client';
import { formatDateWithYear, formatShortDate } from '../lib/dates';
import { formatExpenseTitle, splitExpenseDisplay } from '../lib/expenseLabel';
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
} from '../lib/money';
import {
  formatFrequencyBadge,
  formatFrequencyRepeatDetail,
  isDayOfMonthAnchored,
  normalizeRecurringFrequency,
  RECURRING_FREQUENCY_OPTIONS,
  type RecurringFrequency,
} from '../lib/recurring';
import { ModalDialog } from './ModalDialog';
import {
  compileSplitDraft,
  createInitialSplitDraft,
  SplitEditor,
  type SplitDraftState,
  type SplitMode,
} from './SplitEditor';
import { parseTagsText, TagsAutocompleteInput } from './TagsAutocompleteInput';
import { UserAvatar } from './UserAvatar';

interface RecurringDetailViewProps {
  groupId: string;
  groupCurrency?: string;
  ruleId: string;
  members: GroupMemberDTO[];
  groupCategories: string[];
  suggestedTags?: string[];
  currentUserId: string;
  backLabel?: string;
  initialEdit?: boolean;
  onInitialEditConsumed?: () => void;
  onBack: () => void;
  onOpenExpense: (expenseId: string) => void;
  onStopRecurring: (rule: RecurringRuleDTO) => void;
  busyRecurringIds: ReadonlySet<string>;
  externalError?: string;
  onMutated: () => void;
  onLoadedTitle?: (title: string) => void;
  refreshTick?: number;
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
    rule.split_mode === 'shares'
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

export function RecurringDetailView({
  groupId,
  groupCurrency = 'USD',
  ruleId,
  members,
  groupCategories,
  suggestedTags = [],
  currentUserId,
  backLabel = 'Back to Settings',
  initialEdit = false,
  onInitialEditConsumed,
  onBack,
  onOpenExpense,
  onStopRecurring,
  busyRecurringIds,
  externalError = '',
  onMutated,
  onLoadedTitle,
  refreshTick = 0,
}: RecurringDetailViewProps) {
  const currency = normalizeCurrency(groupCurrency);
  const symbol = currencySymbol(currency);
  const amountStep = currencyExponent(currency) === 0 ? '1' : '0.01';
  const amountInputMode = currencyInputMode(currency);
  const [detail, setDetail] = useState<RecurringRuleDetailDTO | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [actionError, setActionError] = useState('');
  const [statusMsg, setStatusMsg] = useState('');
  const [reloadTick, setReloadTick] = useState(0);
  const loadSeqRef = useRef(0);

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
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState('');
  const editPayeeRef = useRef<HTMLInputElement>(null);
  const consumedInitialEditRef = useRef(false);

  // Link Existing Expense modal state.
  const [linkModalOpen, setLinkModalOpen] = useState(false);
  const [linkQuery, setLinkQuery] = useState('');
  const [linkCandidates, setLinkCandidates] = useState<LinkableExpenseDTO[]>([]);
  const [linkLoading, setLinkLoading] = useState(false);
  const [linkError, setLinkError] = useState('');
  const [linkingId, setLinkingId] = useState<string | null>(null);
  const [unlinkingId, setUnlinkingId] = useState<string | null>(null);
  const linkSeqRef = useRef(0);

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

  const memberNames = useMemo(
    () => new Map(members.map((m) => [m.id, m.name])),
    [members],
  );

  const initEditForm = (rule: RecurringRuleDTO) => {
    setEditPayee(rule.payee);
    setEditDesc(rule.description);
    setEditIcon(rule.icon);
    setEditDollars(minorToInputValue(rule.amount_minor, currency));
    setEditPaidBy(rule.paid_by_user_id);
    setEditCategory(rule.category);
    setEditTags(rule.tags.join(', '));
    setEditFrequency(normalizeRecurringFrequency(rule.frequency));
    setEditDayOfMonth(String(rule.day_of_month || 1));
    setEditNextRunDate(rule.next_run_date);
    setEditUseDefaultSplit(rule.split_mode === 'default');
    setEditSplitDraft(createSplitDraftFromRule(rule, members, currency));
    setSaveError('');
  };

  useEffect(() => {
    const seq = ++loadSeqRef.current;
    const controller = new AbortController();
    setLoading(true);
    setLoadError('');
    api
      .getRecurringRule(groupId, ruleId, controller.signal)
      .then((res) => {
        if (controller.signal.aborted || seq !== loadSeqRef.current) {
          return;
        }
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
        .then((items) => {
          if (!controller.signal.aborted && seq === linkSeqRef.current) {
            setLinkCandidates(items);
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

  const handleOpenEdit = () => {
    if (!detail || !detail.rule.active) {
      return;
    }
    initEditForm(detail.rule);
    setActionError('');
    setStatusMsg('');
    setIsEditing(true);
    window.requestAnimationFrame(() => editPayeeRef.current?.focus());
  };

  const handleSaveEdit = async (e: FormEvent) => {
    e.preventDefault();
    if (!detail || saving) {
      return;
    }
    setSaveError('');
    setStatusMsg('');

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
      const compiled = compileSplitDraft(editSplitDraft, members, amountMinor, currency);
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
      setIsEditing(false);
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

  const handleAttach = async (expenseId: string) => {
    if (linkingId) {
      return;
    }
    setLinkError('');
    setActionError('');
    setStatusMsg('');
    setLinkingId(expenseId);
    try {
      await api.attachExpenseToRecurring(groupId, ruleId, expenseId);
      setLinkModalOpen(false);
      setLinkQuery('');
      setStatusMsg('Expense linked to this recurring bill.');
      onMutated();
      setReloadTick((t) => t + 1);
    } catch (err) {
      setLinkError(
        err instanceof Error ? err.message : 'Failed to link expense.',
      );
    } finally {
      setLinkingId(null);
    }
  };

  const handleDetach = async (expenseId: string) => {
    if (unlinkingId) {
      return;
    }
    setActionError('');
    setStatusMsg('');
    setUnlinkingId(expenseId);
    try {
      await api.detachExpenseFromRecurring(groupId, ruleId, expenseId);
      setStatusMsg('Expense unlinked from this recurring bill.');
      onMutated();
      setReloadTick((t) => t + 1);
    } catch (err) {
      setActionError(
        err instanceof Error ? err.message : 'Failed to unlink expense.',
      );
    } finally {
      setUnlinkingId(null);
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

  // Up to 12 most recent instances in chronological order (oldest -> newest) for the trend bar chart.
  const trendInstances = useMemo(() => {
    if (!detail || detail.instances.length === 0) {
      return [];
    }
    return detail.instances.slice(0, 12).reverse();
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

  return (
    <section className="stack-md recurring-detail-view" aria-labelledby="recurring-detail-title">
      <div className="detail-nav">
        <button type="button" className="btn btn-sm" onClick={onBack}>
          ← {backLabel}
        </button>
      </div>

      {statusMsg && (
        <div className="alert alert-ok" role="status" aria-live="polite">
          {statusMsg}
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
              <span aria-hidden="true">{rule.icon || '🔁'}</span> {primary}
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
                  onClick={handleOpenEdit}
                >
                  Edit Rule
                </button>
                <button
                  type="button"
                  className="btn btn-danger btn-sm"
                  disabled={busy}
                  onClick={() => onStopRecurring(rule)}
                >
                  {busy ? 'Stopping…' : 'Stop repeating'}
                </button>
              </div>
            )}
          </div>
        </header>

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
              <div className="field">
                <label htmlFor={iconId}>Icon (emoji)</label>
                <input
                  id={iconId}
                  type="text"
                  className="input"
                  maxLength={32}
                  value={editIcon}
                  onChange={(e) => setEditIcon(e.target.value)}
                />
              </div>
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
                  allowedModes={['equal', 'exact', 'percent', 'shares']}
                  idPrefix="recurring-edit-split"
                />
              )}
            </div>

            <div className="flex-wrap" style={{ justifyContent: 'flex-end' }}>
              <button
                type="button"
                className="btn btn-sm"
                disabled={saving}
                onClick={() => {
                  setIsEditing(false);
                  setSaveError('');
                }}
              >
                Cancel
              </button>
              <button
                type="submit"
                className="btn btn-primary btn-sm"
                disabled={saving}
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
              Recent trend (oldest → newest{instances.length > 12 ? ', latest 12' : ''})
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
            onClick={() => {
              setLinkError('');
              setLinkModalOpen(true);
            }}
          >
            + Link Existing Expense
          </button>
        </div>

        {instances.length === 0 ? (
          <p className="muted" style={{ margin: 0, fontSize: '0.88rem' }}>
            No linked expenses yet. Confirm a due occurrence or link past expenses to track price history and trends.
          </p>
        ) : (
          <ul className="recurring-instances-list">
            {instances.map((inst) => {
              const titleParts = splitExpenseDisplay(inst.payee, inst.description);
              const instLabel = formatExpenseTitle(inst.payee, inst.description);
              const unlinking = unlinkingId === inst.id;
              return (
                <li key={inst.id} className="recurring-instance-row">
                  <button
                    type="button"
                    className="recurring-instance-click"
                    onClick={() => onOpenExpense(inst.id)}
                  >
                    <span className="recurring-instance-icon" aria-hidden="true">
                      {inst.icon || '🧾'}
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
                    disabled={unlinking}
                    aria-label={`Unlink ${instLabel} from ${fullTitle}`}
                    onClick={(e) => {
                      e.stopPropagation();
                      void handleDetach(inst.id);
                    }}
                  >
                    {unlinking ? 'Unlinking…' : 'Unlink'}
                  </button>
                </li>
              );
            })}
          </ul>
        )}
      </section>

      <ModalDialog
        open={linkModalOpen}
        onClose={() => {
          setLinkModalOpen(false);
          setLinkQuery('');
          setLinkError('');
        }}
        title="Link Existing Expense"
        subtitle={`Attach a past or open expense to ${fullTitle}.`}
        wide
      >
        <div className="stack-md">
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
          ) : linkCandidates.length === 0 ? (
            <p className="muted" style={{ margin: 0, fontSize: '0.88rem' }}>
              No matching expenses found to link.
            </p>
          ) : (
            <ul className="recurring-link-list">
              {linkCandidates.map((cand) => {
                const candTitle = splitExpenseDisplay(cand.payee, cand.description);
                const candFull = formatExpenseTitle(cand.payee, cand.description);
                const isLinkingThis = linkingId === cand.id;
                return (
                  <li key={cand.id} className="recurring-link-row">
                    <div className="recurring-link-main">
                      <div className="card-title-row">
                        <span>
                          <span aria-hidden="true">{cand.icon || '🧾'}</span>{' '}
                          {candTitle.primary}
                          {candTitle.secondary && (
                            <span className="card-meta" style={{ fontWeight: 500 }}>
                              {' '}· {candTitle.secondary}
                            </span>
                          )}
                        </span>
                        {cand.current_recurring_rule_id && (
                          <span className="badge badge-warn">
                            Linked to {cand.current_recurring_rule_title || 'another rule'}
                          </span>
                        )}
                      </div>
                      <div className="card-meta tabular">
                        {formatDateWithYear(cand.expense_date)} · {formatMinor(cand.amount_minor, currency)} · Paid by {cand.paid_by_name}
                      </div>
                    </div>
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      disabled={Boolean(linkingId)}
                      aria-label={`Link ${candFull}`}
                      onClick={() => void handleAttach(cand.id)}
                    >
                      {isLinkingThis
                        ? 'Linking…'
                        : cand.current_recurring_rule_id
                          ? 'Reassign'
                          : 'Link'}
                    </button>
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      </ModalDialog>
    </section>
  );
}
