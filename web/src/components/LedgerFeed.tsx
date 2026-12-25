import { Fragment, useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import type {
  AdjustmentDTO,
  BulkUpdateExpensesResult,
  GroupMemberDTO,
  LedgerResponse,
  OpenExpenseSummaryDTO,
  RecurringRuleDTO,
  RefundDTO,
  SettledItemDTO,
  SettledRefundDTO,
  SettledSettlementDTO,
  SettlementDTO,
  UserCheckpointDTO,
} from '../api/client';
import { formatExpenseTitle, formatRefundTitle, splitExpenseDisplay } from '../lib/expenseLabel';
import {
  currencyExponent,
  currencyInputMode,
  currencySymbol,
  formatForeignBadge,
  minorToInputValue,
  formatMinor,
  formatNum,
  formatSignedMinor,
  normalizeCurrency,
  parseDecimalToMinor,
} from '../lib/money';
import { formatDateWithYear, formatShortDate, getEventYearMonth } from '../lib/dates';
import { resetFieldAriaInvalid } from '../lib/formValidation';
import { formatFrequencyRepeatDetail } from '../lib/recurring';
import { BulkEditDialog } from './BulkEditDialog';
import { DateBadge, MonthDivider } from './DateBadge';
import { EmojiReactions } from './EmojiReactions';
import { UserAvatar } from './UserAvatar';

const MAX_BULK_SELECT = 200;

interface LedgerFeedProps {
  groupId?: string;
  ledger: LedgerResponse;
  members: GroupMemberDTO[];
  currentUserId: string;
  searchQuery: string;
  onSearchChange: (q: string) => void;
  activeCategory: string;
  onCategoryChange: (category: string) => void;
  availableCategories: string[];
  activeTag: string;
  onTagChange: (tag: string) => void;
  availableTags: string[];
  availableMetadataKeys?: string[];
  recurringRules?: RecurringRuleDTO[];
  onBulkEdited?: (result: BulkUpdateExpensesResult) => void;
  showSettled: boolean;
  settledLoading: boolean;
  settledLoadingMore?: boolean;
  settledLoadMoreError?: string;
  onToggleSettled: () => void;
  onLoadMoreSettled?: () => void;
  onOpenExpense: (expenseId: string) => void;
  onOpenSettlement: (checkpointId: string) => void;
  onToggleReaction: (expenseId: string, emoji: string, currentlyReacted: boolean) => void;
  onConfirmRefund: (refundId: string) => void;
  confirmingRefundIds: ReadonlySet<string>;
  onConfirmRecurring: (rule: RecurringRuleDTO, amountMinor: number) => void;
  onSkipRecurring: (rule: RecurringRuleDTO) => void;
  onStopRecurring: (rule: RecurringRuleDTO) => void;
  onOpenRecurring: (ruleId: string, options?: { edit?: boolean }) => void;
  busyRecurringIds: ReadonlySet<string>;
}

function hasTooManyDecimals(raw: string, currency = 'USD'): boolean {
  const maxDecimals = currencyExponent(currency);
  const cleaned = raw.trim().replace(/^[¥￥$]\s*/, '');
  const dot = cleaned.indexOf('.');
  return dot >= 0 && cleaned.slice(dot + 1).length > maxDecimals;
}

function RecurringSuggestionCard({
  rule,
  currency,
  paidByLabel,
  busy,
  onConfirm,
  onSkip,
  onStop,
  onOpen,
}: {
  rule: RecurringRuleDTO;
  currency: string;
  paidByLabel: string;
  busy: boolean;
  onConfirm: (rule: RecurringRuleDTO, amountMinor: number) => void;
  onSkip: (rule: RecurringRuleDTO) => void;
  onStop: (rule: RecurringRuleDTO) => void;
  onOpen: (ruleId: string, options?: { edit?: boolean }) => void;
}) {
  const maxDecimals = currencyExponent(currency);
  const symbol = currencySymbol(currency);
  const step = maxDecimals === 0 ? '1' : '0.01';
  const zeroStr = formatMinor(0, currency);
  const [amountInput, setAmountInput] = useState(() =>
    minorToInputValue(rule.amount_minor, currency),
  );
  const [submitError, setSubmitError] = useState('');
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    setAmountInput(minorToInputValue(rule.amount_minor, currency));
    setSubmitError('');
    resetFieldAriaInvalid(inputRef.current);
  }, [rule.id, rule.next_run_date, rule.amount_minor, currency]);

  const inputId = `recurring-amount-${rule.id}`;
  const errId = `recurring-amount-err-${rule.id}`;
  const headingId = `recurring-title-${rule.id}`;
  const tooManyDecimals = hasTooManyDecimals(amountInput, currency);
  const decimalErrMsg =
    maxDecimals === 0
      ? `Enter a whole ${currency} amount (no decimals).`
      : `Enter at most ${maxDecimals} decimal places.`;
  const errorMessage =
    submitError ||
    (tooManyDecimals
      ? decimalErrMsg
      : `Enter an amount greater than ${zeroStr}.`);

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (hasTooManyDecimals(amountInput, currency)) {
      setSubmitError(decimalErrMsg);
      inputRef.current?.setAttribute('aria-invalid', 'true');
      inputRef.current?.focus();
      return;
    }
    const minor = parseDecimalToMinor(amountInput, currency);
    if (minor === null || minor <= 0) {
      setSubmitError(`Enter an amount greater than ${zeroStr}.`);
      inputRef.current?.setAttribute('aria-invalid', 'true');
      inputRef.current?.focus();
      return;
    }
    setSubmitError('');
    resetFieldAriaInvalid(inputRef.current);
    onConfirm(rule, minor);
  };

  return (
    <article
      className="ledger-card ledger-card-recurring"
      aria-labelledby={headingId}
    >
      <div className="card-main recurring-card-main">
        <DateBadge date={rule.next_run_date} />
        <div className="card-left">
          <div className="card-title-row">
            {(() => {
              const { primary, secondary } = splitExpenseDisplay(rule.payee, rule.description);
              return (
                <button
                  type="button"
                  id={headingId}
                  className="recurring-card-title-btn"
                  onClick={() => onOpen(rule.id)}
                >
                  <span aria-hidden="true">{rule.icon || '🔁'}</span>{' '}
                  {primary}
                  {secondary && <span className="card-meta" style={{ fontWeight: 500 }}> · {secondary}</span>}
                </button>
              );
            })()}
            <span className="badge badge-accent">Recurring due</span>
            {rule.category && (
              <span className="badge badge-category">{rule.category}</span>
            )}
          </div>
          <div className="card-meta">
            Due {formatDateWithYear(rule.next_run_date)} · {paidByLabel} ·{' '}
            {formatFrequencyRepeatDetail(
              rule.frequency,
              rule.day_of_month,
              rule.next_run_date,
            )}
          </div>
        </div>
        <div className="card-right recurring-card-right">
          <div className="card-amount tabular">
            {formatMinor(rule.amount_minor, currency)}
          </div>
          <div className="card-meta">{zeroStr} impact until confirmed</div>
        </div>
      </div>

      <form
        className="card-footer recurring-card-footer"
        aria-label={`Confirm or adjust ${formatExpenseTitle(rule.payee, rule.description)}`}
        noValidate
        onSubmit={handleSubmit}
      >
        <div className="recurring-amount-field">
          <label htmlFor={inputId} className="recurring-amount-label">
            Adjust ({symbol})
          </label>
          <div className="recurring-amount-control">
            <input
              ref={inputRef}
              id={inputId}
              name="amount_dollars"
              type="number"
              inputMode={currencyInputMode(currency)}
              step={step}
              min={step}
              required
              disabled={busy}
              data-error={errId}
              className="input input-compact mono tabular recurring-amount-input"
              value={amountInput}
              onChange={(e) => {
                setAmountInput(e.target.value);
                if (submitError) {
                  setSubmitError('');
                  resetFieldAriaInvalid(inputRef.current);
                }
              }}
            />
            <div
              id={errId}
              className={submitError ? 'error-msg error-msg-shown' : 'error-msg'}
              role={submitError ? 'alert' : undefined}
            >
              {errorMessage}
            </div>
          </div>
        </div>

        <div className="recurring-actions">
          <button
            type="submit"
            className="btn btn-primary btn-sm"
            disabled={busy}
          >
            {busy ? 'Saving…' : 'Confirm'}
          </button>
          <button
            type="button"
            className="btn btn-sm"
            disabled={busy}
            onClick={() => onSkip(rule)}
          >
            Skip
          </button>
          <button
            type="button"
            className="btn btn-sm"
            onClick={() => onOpen(rule.id)}
          >
            Details / Edit
          </button>
          <button
            type="button"
            className="btn btn-danger btn-sm"
            disabled={busy}
            onClick={() => onStop(rule)}
          >
            Stop repeating
          </button>
        </div>
      </form>
    </article>
  );
}

function splitModeCaption(exp: OpenExpenseSummaryDTO): string {
  switch (exp.split_mode) {
    case 'equal':
      return exp.splits.length === 2 ? 'Equal 50/50' : `Equal (${exp.splits.length} ways)`;
    case 'percent': {
      const sorted = [...exp.splits].sort((a, b) =>
        a.user_id === exp.paid_by_user_id ? -1 : b.user_id === exp.paid_by_user_id ? 1 : a.user_name.localeCompare(b.user_name),
      );
      return `Percent (${sorted.map((s) => `${s.user_name} ${formatNum(s.share_value)}%`).join(' / ')})`;
    }
    case 'exact':
      return 'Exact split';
    case 'shares':
      return `Shares (${exp.splits.map((s) => `${s.user_name} ${formatNum(s.share_value)}`).join(' : ')})`;
    case 'itemized':
      return 'Itemized';
    default:
      return exp.split_mode;
  }
}

function refundModeCaption(mode: RefundDTO['mode']): string {
  switch (mode) {
    case 'items':
      return 'Item refund';
    case 'full':
      return 'Full refund';
    case 'proportional':
      return 'Proportional refund';
    case 'custom':
      return 'Custom credit';
    default:
      return mode;
  }
}

function formatPaymentMethod(method: SettlementDTO['method']): string {
  switch (method) {
    case 'venmo':
      return 'Venmo';
    case 'zelle':
      return 'Zelle';
    case 'cash':
      return 'Cash';
    case 'bank':
      return 'Bank';
    default:
      return method;
  }
}

function formatSettlementSummary(
  st: Pick<SettlementDTO, 'from_user_id' | 'from_name' | 'to_user_id' | 'to_name' | 'amount_minor' | 'method'>,
  currentUserId: string,
  memberNames: Record<string, string>,
  currency = 'USD',
): string {
  const fromLabel =
    st.from_user_id === currentUserId ? 'You' : st.from_name || memberNames[st.from_user_id] || 'Someone';
  const toLabel =
    st.to_user_id === currentUserId ? 'you' : st.to_name || memberNames[st.to_user_id] || 'Someone';
  return `${fromLabel} paid ${toLabel} ${formatMinor(st.amount_minor, currency)} via ${formatPaymentMethod(st.method)}`;
}

export function LedgerFeed({
  groupId,
  ledger,
  members,
  currentUserId,
  searchQuery,
  onSearchChange,
  activeCategory,
  onCategoryChange,
  availableCategories,
  activeTag,
  onTagChange,
  availableTags,
  availableMetadataKeys = [],
  recurringRules = [],
  onBulkEdited,
  showSettled,
  settledLoading,
  settledLoadingMore = false,
  settledLoadMoreError = '',
  onToggleSettled,
  onLoadMoreSettled,
  onOpenExpense,
  onOpenSettlement,
  onToggleReaction,
  onConfirmRefund,
  confirmingRefundIds,
  onConfirmRecurring,
  onSkipRecurring,
  onStopRecurring,
  onOpenRecurring,
  busyRecurringIds,
}: LedgerFeedProps) {
  const effectiveGroupId = groupId ?? ledger.group_id;
  const bulkEditEnabled = Boolean(effectiveGroupId && onBulkEdited);
  const [selectionMode, setSelectionMode] = useState(false);
  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => new Set());
  const [bulkEditOpen, setBulkEditOpen] = useState(false);
  const [capWarning, setCapWarning] = useState('');
  const [bulkFeedback, setBulkFeedback] = useState('');

  // Reset selection state when switching groups.
  useEffect(() => {
    setSelectionMode(false);
    setSelectedIds(new Set());
    setBulkEditOpen(false);
    setCapWarning('');
    setBulkFeedback('');
  }, [effectiveGroupId]);

  const { visibleSelectableIds, visibleSettledIdSet } = useMemo(() => {
    const openIds = ledger.open_expenses.map((e) => e.id);
    const settledIds = showSettled
      ? ledger.settled_items.map((item) => item.expense_id)
      : [];
    const seen = new Set<string>();
    const ordered: string[] = [];
    const settledSet = new Set<string>();
    for (const id of openIds) {
      if (!seen.has(id)) {
        seen.add(id);
        ordered.push(id);
      }
    }
    for (const id of settledIds) {
      if (!seen.has(id)) {
        seen.add(id);
        ordered.push(id);
        settledSet.add(id);
      }
    }
    return {
      visibleSelectableIds: ordered,
      visibleSettledIdSet: settledSet,
    };
  }, [ledger.open_expenses, ledger.settled_items, showSettled]);

  const visibleSelectableSet = useMemo(
    () => new Set(visibleSelectableIds),
    [visibleSelectableIds],
  );

  // Prune selections that are no longer visible when filters/settled toggle change.
  useEffect(() => {
    if (!selectionMode) {
      return;
    }
    let pruned = false;
    const next = new Set<string>();
    for (const id of selectedIds) {
      if (visibleSelectableSet.has(id)) {
        next.add(id);
      } else {
        pruned = true;
      }
    }
    if (pruned) {
      setSelectedIds(next);
      setCapWarning('');
    } else if (visibleSelectableIds.length <= MAX_BULK_SELECT) {
      setCapWarning('');
    }
  }, [selectionMode, selectedIds, visibleSelectableSet, visibleSelectableIds.length]);

  const selectedExpenseIds = useMemo(
    () => Array.from(selectedIds),
    [selectedIds],
  );
  const selectedSettledCount = useMemo(() => {
    let n = 0;
    for (const id of selectedIds) {
      if (visibleSettledIdSet.has(id)) {
        n += 1;
      }
    }
    return n;
  }, [selectedIds, visibleSettledIdSet]);

  const toggleSelectionMode = () => {
    if (selectionMode) {
      setSelectionMode(false);
      setSelectedIds(new Set());
      setBulkEditOpen(false);
      setCapWarning('');
    } else {
      setSelectionMode(true);
      setSelectedIds(new Set());
      setCapWarning('');
      setBulkFeedback('');
    }
  };

  const toggleSelectExpense = (expenseId: string) => {
    setCapWarning('');
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(expenseId)) {
        next.delete(expenseId);
        return next;
      }
      if (next.size >= MAX_BULK_SELECT) {
        setCapWarning(`You can select at most ${MAX_BULK_SELECT} expenses per bulk edit.`);
        return prev;
      }
      next.add(expenseId);
      return next;
    });
  };

  const handleSelectAllVisible = () => {
    if (visibleSelectableIds.length > MAX_BULK_SELECT) {
      setSelectedIds(new Set(visibleSelectableIds.slice(0, MAX_BULK_SELECT)));
      setCapWarning(
        `Selected the first ${MAX_BULK_SELECT} of ${visibleSelectableIds.length} visible expenses (limit per bulk edit).`,
      );
      return;
    }
    setCapWarning('');
    setSelectedIds(new Set(visibleSelectableIds));
  };

  const handleClearSelection = () => {
    setSelectedIds(new Set());
    setCapWarning('');
  };

  const handleBulkApplied = (result: BulkUpdateExpensesResult) => {
    setSelectionMode(false);
    setSelectedIds(new Set());
    setCapWarning('');
    if (result.updated_count === 0) {
      setBulkFeedback(
        result.skipped_count > 0
          ? `No changes applied — all ${result.skipped_count} selected ${result.skipped_count === 1 ? 'expense was' : 'expenses were'} already up to date.`
          : 'No changes applied.',
      );
    } else {
      const updatedLabel = `${result.updated_count} ${result.updated_count === 1 ? 'expense' : 'expenses'}`;
      const skippedSuffix =
        result.skipped_count > 0
          ? ` (${result.skipped_count} unchanged skipped)`
          : '';
      setBulkFeedback(`Updated ${updatedLabel}${skippedSuffix}. Balances unaffected.`);
    }
    onBulkEdited?.(result);
  };

  const groupCurrency = normalizeCurrency(ledger.currency);
  const zeroStr = formatMinor(0, groupCurrency);
  const memberNames = Object.fromEntries(members.map((m) => [m.id, m.name]));
  const membersById = Object.fromEntries(members.map((m) => [m.id, m]));
  const sumMatches = ledger.open_cycle_net_minor === ledger.your_balance_minor;
  const hasOpenItems =
    ledger.due_recurring.length > 0 ||
    ledger.open_adjustments.length > 0 ||
    ledger.open_expenses.length > 0 ||
    ledger.open_refunds.length > 0 ||
    ledger.open_settlements.length > 0;
  const latestCP = ledger.latest_checkpoint;

  const paidByLabel = (paidById: string, fallbackName: string) =>
    paidById === currentUserId ? 'You paid' : `${fallbackName || memberNames[paidById] || 'Someone'} paid`;

  const renderInlinePayer = (userId: string, fallbackName: string, label: string) => (
    <span className="avatar-inline-meta">
      <UserAvatar
        size="sm"
        user={
          membersById[userId] ?? {
            id: userId,
            name: fallbackName || memberNames[userId] || 'Member',
          }
        }
      />
      <span>{label}</span>
    </span>
  );

  const receivedByLabel = (userId: string, fallbackName: string) =>
    userId === currentUserId
      ? 'Received by you'
      : `Received by ${fallbackName || memberNames[userId] || 'Someone'}`;

  const renderAdjustmentCard = (adj: AdjustmentDTO) => {
    const baselineShare = adj.baseline_splits[currentUserId] ?? 0;
    const updatedShare = adj.updated_splits[currentUserId] ?? 0;
    const isReversal = adj.kind === 'reversal';
    return (
      <article key={adj.id} className="ledger-card ledger-card-adj">
        <button
          type="button"
          className="card-click"
          onClick={() => onOpenExpense(adj.expense_id)}
        >
          <div className="card-main">
            <DateBadge date={adj.created_at} />
            <div className="card-left">
              <div className="card-title-row">
                <span>
                  <span aria-hidden="true">⇄</span> {isReversal ? 'Reversal' : 'Adjustment'} ·{' '}
                  {adj.icon ? `${adj.icon} ` : ''}
                  {adj.description}
                </span>
                <span className="badge badge-warn">Above settlement line</span>
              </div>
              <div className="card-meta">
                Settled in {adj.baseline_checkpoint_label} (
                {formatShortDate(adj.baseline_settled_date)}) ·{' '}
                {renderInlinePayer(
                  adj.paid_by_user_id,
                  adj.paid_by_name,
                  paidByLabel(adj.paid_by_user_id, adj.paid_by_name),
                )}
              </div>
            </div>
            <div className="card-right">
              <div
                className={`card-amount tabular ${
                  adj.delta_minor > 0 ? 'tone-pos' : adj.delta_minor < 0 ? 'tone-neg' : ''
                }`}
              >
                {formatSignedMinor(adj.delta_minor, groupCurrency)}
              </div>
              <div className="card-meta">Will settle next</div>
            </div>
          </div>

          <div className="adj-grid">
            <div>
              <div className="adj-col-label">Already settled</div>
              <div className="adj-col-val tabular">
                {formatMinor(adj.baseline_total_minor, groupCurrency)}{' '}
                <span className="muted" style={{ fontWeight: 400 }}>
                  (your share: {formatMinor(baselineShare, groupCurrency)})
                </span>
              </div>
            </div>
            <div>
              <div className="adj-col-label">Updated to</div>
              <div className="adj-col-val tabular">
                {formatMinor(adj.updated_total_minor, groupCurrency)}{' '}
                <span className="muted" style={{ fontWeight: 400 }}>
                  (your share: {formatMinor(updatedShare, groupCurrency)})
                </span>
              </div>
            </div>
            <div>
              <div className="adj-col-label">Will settle next</div>
              <div
                className={`adj-col-val tabular ${
                  adj.delta_minor > 0 ? 'tone-pos' : adj.delta_minor < 0 ? 'tone-neg' : ''
                }`}
              >
                {formatSignedMinor(adj.delta_minor, groupCurrency)}
              </div>
            </div>
          </div>
        </button>
      </article>
    );
  };

  const renderOpenExpenseCard = (exp: OpenExpenseSummaryDTO) => {
    const notInvolved = exp.caller_involved === false;
    const isSelected = selectionMode && selectedIds.has(exp.id);
    const amountLabel = formatMinor(exp.amount_minor, groupCurrency);
    const shareSummary = exp.splits
      .map((s) => `${s.user_name} ${formatMinor(s.owed_minor, groupCurrency)}`)
      .join(' · ');
    const fxBadge = formatForeignBadge(
      exp.original_amount_minor,
      exp.original_currency,
      exp.amount_minor,
      exp.currency || groupCurrency,
    );
    const checkboxId = `select-open-exp-${exp.id}`;
    const cardMain = (
      <div className="card-main">
        <DateBadge date={exp.expense_date} />
        <div className="card-left">
          <div className="card-title-row">
            {(() => {
              const { primary, secondary } = splitExpenseDisplay(exp.payee, exp.description);
              return (
                <span>
                  {exp.icon ? `${exp.icon} ` : ''}
                  {primary}
                  {secondary && <span className="card-meta" style={{ fontWeight: 500 }}> · {secondary}</span>}
                </span>
              );
            })()}
            {fxBadge && (
              <span
                className="badge badge-fx tabular"
                title={
                  exp.fx_rate
                    ? `Rate: 1 ${exp.original_currency} = ${exp.fx_rate} ${exp.currency || groupCurrency}`
                    : undefined
                }
              >
                {fxBadge}
              </span>
            )}
            {exp.is_backdated && (
              <span className="badge badge-warn">Backdated</span>
            )}
            {exp.split_mode === 'itemized' && (
              <span className="badge badge-accent">Itemized</span>
            )}
            {exp.category && (
              <span className="badge badge-category">{exp.category}</span>
            )}
          </div>
          <div className="card-meta">
            {renderInlinePayer(
              exp.paid_by_user_id,
              exp.paid_by_name,
              `${paidByLabel(exp.paid_by_user_id, exp.paid_by_name)} ${amountLabel}`,
            )}{' '} · {splitModeCaption(exp)}
            {exp.comment_count > 0
              ? ` · ${exp.comment_count} ${exp.comment_count === 1 ? 'comment' : 'comments'}`
              : ''}
          </div>
          {(exp.split_mode !== 'equal' || notInvolved) && shareSummary && (
            <div className="card-meta tabular">{shareSummary}</div>
          )}
        </div>
        <div className="card-right">
          <div className={`card-amount tabular${notInvolved ? ' muted' : ''}`}>
            {amountLabel}
          </div>
          {notInvolved ? (
            <div className="card-net card-non-participant-label muted">Not involving you</div>
          ) : (
            <div
              className={`card-net tabular ${
                exp.user_net_minor > 0
                  ? 'tone-pos'
                  : exp.user_net_minor < 0
                    ? 'tone-neg'
                    : 'muted'
              }`}
            >
              {formatSignedMinor(exp.user_net_minor, groupCurrency)}
            </div>
          )}
        </div>
      </div>
    );
    return (
      <article
        key={exp.id}
        className={`ledger-card${notInvolved ? ' ledger-card-non-participant' : ''}${selectionMode ? ' ledger-card-selectable' : ''}${isSelected ? ' ledger-card-selected' : ''}`}
      >
        {selectionMode ? (
          <label htmlFor={checkboxId} className="ledger-card-select-row">
            <span className="ledger-card-checkbox-wrap">
              <input
                id={checkboxId}
                type="checkbox"
                className="ledger-card-checkbox"
                checked={isSelected}
                onChange={() => toggleSelectExpense(exp.id)}
              />
              <span className="visually-hidden">Select </span>
            </span>
            <div className="card-click card-click-static">{cardMain}</div>
          </label>
        ) : (
          <button
            type="button"
            className="card-click"
            onClick={() => onOpenExpense(exp.id)}
          >
            {cardMain}
          </button>
        )}

        {!selectionMode && exp.reactions.length > 0 && (
          <div className="card-footer">
            <EmojiReactions
              reactions={exp.reactions}
              compact
              onToggle={(emoji, reacted) => onToggleReaction(exp.id, emoji, reacted)}
            />
          </div>
        )}
      </article>
    );
  };

  const renderOpenRefundCard = (ref: RefundDTO) => {
    const isPending = ref.status === 'pending';
    const notInvolved = ref.caller_involved === false;
    const creditEntries = Object.entries(ref.credited_by_user)
      .filter(([, c]) => c > 0)
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([uid, c]) => `${memberNames[uid] ?? uid} ${formatMinor(c, groupCurrency)}`);

    return (
      <article
        key={ref.id}
        className={`ledger-card ledger-card-refund ${
          isPending ? 'ledger-card-refund-pending' : 'ledger-card-refund-confirmed'
        }${notInvolved ? ' ledger-card-non-participant' : ''}`}
      >
        <button
          type="button"
          className="card-click"
          onClick={() => onOpenExpense(ref.expense_id)}
        >
          <div className="card-main">
            <DateBadge date={ref.refund_date} />
            <div className="card-left">
              <div className="card-title-row">
                <span>
                  <span aria-hidden="true">↩</span> {formatRefundTitle(ref.description, ref.expense_description)}
                </span>
                <span className={`badge ${isPending ? 'badge-warn' : 'badge-ok'}`}>
                  {isPending ? 'Pending credit' : 'Linked refund'}
                </span>
                {ref.is_backdated && (
                  <span className="badge badge-warn">Backdated</span>
                )}
              </div>
              <div className="card-meta">
                Linked to{' '}
                {ref.expense_description} · {refundModeCaption(ref.mode)} ·{' '}
                {receivedByLabel(ref.received_by_user_id, ref.received_by_name)}
              </div>
              {creditEntries.length > 0 && (
                <div className="card-meta tabular">
                  Credited: {creditEntries.join(' · ')}
                  {ref.note ? ` · ${ref.note}` : ''}
                </div>
              )}
            </div>
            <div className="card-right">
              <div
                className={`card-amount tabular ${
                  notInvolved ? 'muted' : isPending ? 'tone-warn' : 'tone-pos'
                }`}
              >
                -{formatMinor(ref.amount_minor, groupCurrency)}
              </div>
              {notInvolved ? (
                <div className="card-net card-non-participant-label muted">Not involving you</div>
              ) : (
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
                    ? `${zeroStr} impact`
                    : `You: ${formatSignedMinor(ref.user_net_minor, groupCurrency)}`}
                </div>
              )}
            </div>
          </div>
        </button>

        {isPending && (
          <div className="card-footer refund-card-footer">
            <span className="card-meta">
              {zeroStr} balance impact until confirmed · stays open across settlement lines
            </span>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={confirmingRefundIds.has(ref.id)}
              onClick={(e) => {
                e.stopPropagation();
                onConfirmRefund(ref.id);
              }}
            >
              {confirmingRefundIds.has(ref.id) ? 'Confirming…' : 'Confirm credit'}
            </button>
          </div>
        )}
      </article>
    );
  };

  const renderSettledItemCard = (item: SettledItemDTO) => {
    const hasAdj = item.adjusted_delta_minor !== 0;
    const notInvolved = item.caller_involved === false;
    const isSelected = selectionMode && selectedIds.has(item.expense_id);
    const amountLabel = formatMinor(item.total_minor, groupCurrency);
    const checkboxId = `select-settled-exp-${item.snapshot_id}`;
    const cardMain = (
      <div className="card-main">
        <DateBadge date={item.expense_date} />
        <div className="card-left">
          <div className="card-title-row">
            {(() => {
              const { primary, secondary } = splitExpenseDisplay(item.payee, item.description);
              return (
                <span>
                  {item.icon ? `${item.icon} ` : ''}
                  {primary}
                  {secondary && <span className="card-meta" style={{ fontWeight: 500 }}> · {secondary}</span>}
                </span>
              );
            })()}
            <span className="badge">Settled snapshot</span>
            {item.category && (
              <span className="badge badge-category">{item.category}</span>
            )}
            {item.removed_above_line ? (
              <span className="badge badge-danger">Removed above line</span>
            ) : hasAdj ? (
              <span className="badge badge-warn">
                Adjusted {formatSignedMinor(item.adjusted_delta_minor, groupCurrency)} above line
              </span>
            ) : null}
          </div>
          <div className="card-meta">
            {renderInlinePayer(
              item.paid_by_user_id,
              item.paid_by_name,
              `${paidByLabel(item.paid_by_user_id, item.paid_by_name)} ${amountLabel}`,
            )}{' '}
            {notInvolved ? (
              <>
                · Settled by participants
                {item.settled_date ? ` (${formatShortDate(item.settled_date)})` : ''}
              </>
            ) : (
              <>
                · Your settled share: {formatMinor(item.owed_minor, groupCurrency)} (
                {item.checkpoint_label} · {formatShortDate(item.settled_date)})
              </>
            )}
          </div>
        </div>
        <div className="card-right">
          <div className={`card-amount tabular${notInvolved ? ' muted' : ''}`}>
            {amountLabel}
          </div>
          <div className={`card-meta${notInvolved ? ' card-non-participant-label' : ''}`}>
            {notInvolved ? 'Not involving you' : selectionMode ? 'Settled' : 'View history'}
          </div>
        </div>
      </div>
    );
    return (
      <article
        key={item.snapshot_id}
        className={`ledger-card ledger-card-settled${notInvolved ? ' ledger-card-non-participant' : ''}${selectionMode ? ' ledger-card-selectable' : ''}${isSelected ? ' ledger-card-selected' : ''}`}
      >
        {selectionMode ? (
          <label htmlFor={checkboxId} className="ledger-card-select-row">
            <span className="ledger-card-checkbox-wrap">
              <input
                id={checkboxId}
                type="checkbox"
                className="ledger-card-checkbox"
                checked={isSelected}
                onChange={() => toggleSelectExpense(item.expense_id)}
              />
              <span className="visually-hidden">Select settled </span>
            </span>
            <div className="card-click card-click-static">{cardMain}</div>
          </label>
        ) : (
          <button
            type="button"
            className="card-click"
            onClick={() => onOpenExpense(item.expense_id)}
          >
            {cardMain}
          </button>
        )}
      </article>
    );
  };

  const renderSettledRefundCard = (sr: SettledRefundDTO) => {
    const notInvolved = sr.caller_involved === false;
    return (
      <article
        key={sr.snapshot_id}
        className={`ledger-card ledger-card-settled${notInvolved ? ' ledger-card-non-participant' : ''}`}
      >
        <button
          type="button"
          className="card-click"
          onClick={() => onOpenExpense(sr.expense_id)}
        >
          <div className="card-main">
            <DateBadge date={sr.refund_date} />
            <div className="card-left">
              <div className="card-title-row">
                <span>
                  <span aria-hidden="true">↩</span> {formatRefundTitle(sr.description)}
                </span>
                <span className="badge badge-ok">Settled refund</span>
              </div>
              <div className="card-meta">
                {receivedByLabel(sr.received_by_user_id, sr.received_by_name)}{' '}
                {formatMinor(sr.amount_minor, groupCurrency)}
                {notInvolved ? (
                  <>
                    {' '}· Settled by participants
                    {sr.settled_date ? ` (${formatShortDate(sr.settled_date)})` : ''}
                  </>
                ) : (
                  <>
                    {' '}· Your credit: {formatMinor(sr.credited_minor, groupCurrency)} (
                    {sr.checkpoint_label} · {formatShortDate(sr.settled_date)})
                  </>
                )}
              </div>
            </div>
            <div className="card-right">
              <div className={`card-amount tabular ${notInvolved ? 'muted' : 'tone-pos'}`}>
                -{formatMinor(sr.amount_minor, groupCurrency)}
              </div>
              <div className={`card-meta${notInvolved ? ' card-non-participant-label' : ''}`}>
                {notInvolved ? 'Not involving you' : 'View history'}
              </div>
            </div>
          </div>
        </button>
      </article>
    );
  };

  const renderSettledSettlementCard = (
    st: SettledSettlementDTO,
    cp: UserCheckpointDTO | null,
  ) => {
    const notInvolved = st.caller_involved === false;
    const fromLabel =
      st.from_user_id === currentUserId ? 'You' : st.from_name || memberNames[st.from_user_id] || 'Someone';
    const toLabel =
      st.to_user_id === currentUserId ? 'you' : st.to_name || memberNames[st.to_user_id] || 'Someone';
    const isEarlierPayment =
      cp !== null && Boolean(cp.settlement_id) && cp.settlement_id !== st.id;
    const sameDate = st.settled_date === st.checkpoint_settled_date;
    const dateSuffix = sameDate ? '' : ` (${formatShortDate(st.checkpoint_settled_date)})`;
    const cycleMeta = notInvolved
      ? `Settled by participants${st.checkpoint_settled_date ? ` (${formatShortDate(st.checkpoint_settled_date)})` : ''}`
      : st.checkpoint_label
        ? isEarlierPayment
          ? `Earlier payment closed in ${st.checkpoint_label}${dateSuffix}`
          : `Closed cycle ${st.checkpoint_label}${dateSuffix}`
        : '';
    const fxBadge = formatForeignBadge(
      st.original_amount_minor,
      st.original_currency,
      st.amount_minor,
      st.currency || groupCurrency,
    );
    return (
      <article
        key={`${st.id}:${st.checkpoint_id || 'other'}`}
        className={`ledger-card ledger-card-settled ledger-card-settlement-closed${notInvolved ? ' ledger-card-non-participant' : ''}`}
      >
        <div className="card-main">
          <DateBadge date={st.settled_date} />
          <div className="card-left">
            <div className="card-title-row">
              <span>
                <span aria-hidden="true">💸</span> {fromLabel} paid {toLabel}
              </span>
              <span className="badge badge-ok">{formatPaymentMethod(st.method)}</span>
              {fxBadge && (
                <span
                  className="badge badge-fx tabular"
                  title={
                    st.fx_rate
                      ? `Rate: 1 ${st.original_currency} = ${st.fx_rate} ${st.currency || groupCurrency}`
                      : undefined
                  }
                >
                  {fxBadge}
                </span>
              )}
              {st.checkpoint_label && (
                <span className="badge">Settled in {st.checkpoint_label}</span>
              )}
            </div>
            <div className="card-meta">
              {[st.note, cycleMeta].filter(Boolean).join(' · ') || 'Payment settled'}
            </div>
          </div>
          <div className="card-right">
            <div className={`card-amount tabular ${notInvolved ? 'muted' : 'tone-pos'}`}>
              {formatMinor(st.amount_minor, groupCurrency)}
            </div>
            <div className={`card-meta${notInvolved ? ' card-non-participant-label' : ''}`}>
              {notInvolved ? 'Not involving you' : 'Payment'}
            </div>
          </div>
        </div>
      </article>
    );
  };

  const renderSettledAdjustmentCard = (adj: AdjustmentDTO) => {
    const baselineShare = adj.baseline_splits[currentUserId] ?? 0;
    const updatedShare = adj.updated_splits[currentUserId] ?? 0;
    const isReversal = adj.kind === 'reversal';
    return (
      <article
        key={adj.id}
        className="ledger-card ledger-card-settled ledger-card-adj-settled"
      >
        <button
          type="button"
          className="card-click"
          onClick={() => onOpenExpense(adj.expense_id)}
        >
          <div className="card-main">
            <DateBadge date={adj.settled_date || adj.created_at} />
            <div className="card-left">
              <div className="card-title-row">
                <span>
                  <span aria-hidden="true">⇄</span> {isReversal ? 'Reversal' : 'Adjustment'} ·{' '}
                  {adj.icon ? `${adj.icon} ` : ''}
                  {adj.description}
                </span>
                {adj.settled_checkpoint_label && (
                  <span className="badge">Settled in {adj.settled_checkpoint_label}</span>
                )}
              </div>
              <div className="card-meta">
                From {adj.baseline_checkpoint_label} ({formatShortDate(adj.baseline_settled_date)})
                {adj.settled_checkpoint_label && adj.settled_date
                  ? ` → closed in ${adj.settled_checkpoint_label} (${formatShortDate(adj.settled_date)})`
                  : ''}
                {' · '}
                {renderInlinePayer(
                  adj.paid_by_user_id,
                  adj.paid_by_name,
                  paidByLabel(adj.paid_by_user_id, adj.paid_by_name),
                )}
              </div>
            </div>
            <div className="card-right">
              <div
                className={`card-amount tabular ${
                  adj.delta_minor > 0 ? 'tone-pos' : adj.delta_minor < 0 ? 'tone-neg' : ''
                }`}
              >
                {formatSignedMinor(adj.delta_minor, groupCurrency)}
              </div>
              <div className="card-meta">View history</div>
            </div>
          </div>

          <div className="adj-grid">
            <div>
              <div className="adj-col-label">Baseline ({adj.baseline_checkpoint_label})</div>
              <div className="adj-col-val tabular">
                {formatMinor(adj.baseline_total_minor, groupCurrency)}{' '}
                <span className="muted" style={{ fontWeight: 400 }}>
                  (your share: {formatMinor(baselineShare, groupCurrency)})
                </span>
              </div>
            </div>
            <div>
              <div className="adj-col-label">Updated to</div>
              <div className="adj-col-val tabular">
                {formatMinor(adj.updated_total_minor, groupCurrency)}{' '}
                <span className="muted" style={{ fontWeight: 400 }}>
                  (your share: {formatMinor(updatedShare, groupCurrency)})
                </span>
              </div>
            </div>
            <div>
              <div className="adj-col-label">Settled delta</div>
              <div
                className={`adj-col-val tabular ${
                  adj.delta_minor > 0 ? 'tone-pos' : adj.delta_minor < 0 ? 'tone-neg' : ''
                }`}
              >
                {formatSignedMinor(adj.delta_minor, groupCurrency)}
              </div>
            </div>
          </div>
        </button>
      </article>
    );
  };

  const renderSettlementLine = (cp: UserCheckpointDTO, isLatest: boolean) => {
    const paymentSummary = cp.settlement
      ? formatSettlementSummary(cp.settlement, currentUserId, memberNames, groupCurrency)
      : '';
    return (
      <div className={`settlement-line${isLatest ? '' : ' settlement-line-history'}`}>
        <div className="settlement-divider" aria-hidden="true" />
        <button
          type="button"
          className="settlement-pill settlement-pill-btn"
          aria-label={`View details for settlement ${cp.label} on ${formatShortDate(cp.settled_date)}${paymentSummary ? `, ${paymentSummary}` : ''}`}
          onClick={() => onOpenSettlement(cp.id)}
        >
          <span aria-hidden="true">✓</span> Settled up · {formatShortDate(cp.settled_date)} ({cp.label})
          {paymentSummary ? ` · ${paymentSummary}` : ''}
          <span className="settlement-pill-chevron" aria-hidden="true"> ›</span>
        </button>
        <div className="settlement-divider" aria-hidden="true" />
      </div>
    );
  };

  // Merge open expenses and open refunds chronologically (newest date first, then created_at desc).
  const openTimeline: Array<
    | { kind: 'expense'; date: string; createdAt: string; item: OpenExpenseSummaryDTO }
    | { kind: 'refund'; date: string; createdAt: string; item: RefundDTO }
  > = [
    ...ledger.open_expenses.map((item) => ({
      kind: 'expense' as const,
      date: item.expense_date,
      createdAt: item.created_at,
      item,
    })),
    ...ledger.open_refunds.map((item) => ({
      kind: 'refund' as const,
      date: item.refund_date,
      createdAt: item.created_at,
      item,
    })),
  ].sort((a, b) => {
    const byDate = b.date.localeCompare(a.date);
    if (byDate !== 0) {
      return byDate;
    }
    return b.createdAt.localeCompare(a.createdAt);
  });

  const hasFilter =
    searchQuery.trim() !== '' || activeCategory !== 'all' || activeTag !== 'all';

  // Group settled history by checkpoint (API returns checkpoints in seq DESC order: C2, C1, ...).
  // Any record with a missing or unrecognized checkpoint_id lands in a fallback group so nothing vanishes.
  const knownCPIds = new Set(ledger.checkpoints.map((cp) => cp.id));
  const settlementsByCP = new Map<string, SettledSettlementDTO[]>();
  const orphanSettlements: SettledSettlementDTO[] = [];
  for (const st of ledger.settled_settlements) {
    if (!st.checkpoint_id || !knownCPIds.has(st.checkpoint_id)) {
      orphanSettlements.push(st);
      continue;
    }
    const list = settlementsByCP.get(st.checkpoint_id);
    if (list) {
      list.push(st);
    } else {
      settlementsByCP.set(st.checkpoint_id, [st]);
    }
  }
  const adjustmentsByCP = new Map<string, AdjustmentDTO[]>();
  const orphanAdjustments: AdjustmentDTO[] = [];
  for (const adj of ledger.settled_adjustments) {
    const cpId = adj.settled_checkpoint_id;
    if (!cpId || !knownCPIds.has(cpId)) {
      orphanAdjustments.push(adj);
      continue;
    }
    const list = adjustmentsByCP.get(cpId);
    if (list) {
      list.push(adj);
    } else {
      adjustmentsByCP.set(cpId, [adj]);
    }
  }
  const itemsByCP = new Map<string, SettledItemDTO[]>();
  const orphanItems: SettledItemDTO[] = [];
  for (const item of ledger.settled_items) {
    if (!item.checkpoint_id || !knownCPIds.has(item.checkpoint_id)) {
      orphanItems.push(item);
      continue;
    }
    const list = itemsByCP.get(item.checkpoint_id);
    if (list) {
      list.push(item);
    } else {
      itemsByCP.set(item.checkpoint_id, [item]);
    }
  }
  const refundsByCP = new Map<string, SettledRefundDTO[]>();
  const orphanRefunds: SettledRefundDTO[] = [];
  for (const sr of ledger.settled_refunds) {
    if (!sr.checkpoint_id || !knownCPIds.has(sr.checkpoint_id)) {
      orphanRefunds.push(sr);
      continue;
    }
    const list = refundsByCP.get(sr.checkpoint_id);
    if (list) {
      list.push(sr);
    } else {
      refundsByCP.set(sr.checkpoint_id, [sr]);
    }
  }

  const sortSettledTimeline = (
    items: SettledItemDTO[],
    refunds: SettledRefundDTO[],
    settlements: SettledSettlementDTO[],
  ): Array<
    | { kind: 'expense'; date: string; createdAt: string; id: string; item: SettledItemDTO }
    | { kind: 'refund'; date: string; createdAt: string; id: string; item: SettledRefundDTO }
    | { kind: 'settlement'; date: string; createdAt: string; id: string; item: SettledSettlementDTO }
  > =>
    [
      ...items.map((item) => ({
        kind: 'expense' as const,
        date: item.expense_date,
        createdAt: item.created_at,
        id: item.snapshot_id,
        item,
      })),
      ...refunds.map((item) => ({
        kind: 'refund' as const,
        date: item.refund_date,
        createdAt: item.created_at,
        id: item.snapshot_id,
        item,
      })),
      ...settlements.map((item) => ({
        kind: 'settlement' as const,
        date: item.settled_date,
        createdAt: item.created_at,
        id: item.id,
        item,
      })),
    ].sort((a, b) => {
      const byDate = b.date.localeCompare(a.date);
      if (byDate !== 0) {
        return byDate;
      }
      const byCreatedAt = b.createdAt.localeCompare(a.createdAt);
      if (byCreatedAt !== 0) {
        return byCreatedAt;
      }
      return b.id.localeCompare(a.id);
    });

  const loadedCycleIds = new Set(ledger.settled_cycles.map((c) => c.checkpoint_id));
  const checkpointGroups = ledger.checkpoints
    .map((cp, index) => {
      const settlements = settlementsByCP.get(cp.id) ?? [];
      const closingSettlement =
        settlements.find((st) => st.id === cp.settlement_id) ?? null;
      const earlierSettlements = settlements.filter(
        (st) => st.id !== cp.settlement_id,
      );
      const adjustments = adjustmentsByCP.get(cp.id) ?? [];
      const timeline = sortSettledTimeline(
        itemsByCP.get(cp.id) ?? [],
        refundsByCP.get(cp.id) ?? [],
        earlierSettlements,
      );
      const entryCount =
        (closingSettlement ? 1 : 0) + adjustments.length + timeline.length;
      return {
        cp,
        index,
        closingSettlement,
        adjustments,
        timeline,
        entryCount,
      };
    })
    .filter((group) =>
      hasFilter
        ? group.entryCount > 0
        : ledger.settled_has_more
          ? group.entryCount > 0 || loadedCycleIds.has(group.cp.id)
          : group.index > 0 || group.entryCount > 0,
    );
  const partialSettledCycle = ledger.settled_cycles.find((c) => c.has_more) ?? null;

  const orphanTimeline = sortSettledTimeline(
    orphanItems,
    orphanRefunds,
    orphanSettlements,
  );
  const hasOrphanSettled =
    orphanAdjustments.length > 0 || orphanTimeline.length > 0;

  const hasSettledHistory = ledger.settled_count > 0 || ledger.checkpoints.length > 0;
  const showOpenSumBadge =
    hasFilter ||
    hasOpenItems ||
    ledger.open_cycle_net_minor !== 0 ||
    ledger.your_balance_minor !== 0;
  const showEmptyCycleBox =
    !hasOpenItems &&
    (hasFilter ||
      (!latestCP && !hasSettledHistory) ||
      (!showSettled && hasSettledHistory && !latestCP));
  const showOpenSection = hasOpenItems || showEmptyCycleBox;
  const showMoreLabel =
    ledger.settled_count > 0
      ? `Show more (${ledger.settled_count} settled ${
          ledger.settled_count === 1 ? 'item' : 'items'
        }) ▾`
      : `Show more (${ledger.checkpoints.length} settled ${
          ledger.checkpoints.length === 1 ? 'cycle' : 'cycles'
        }) ▾`;
  const hideSettledLabel =
    ledger.settled_count > 0 ? 'Hide settled items ▴' : 'Hide settled history ▴';

  return (
    <div className="stack-md">
      <div className="filter-bar">
        <div className="filter-top-row">
          <label htmlFor="ledger-search" className="visually-hidden">
            Search payees, descriptions, amounts, comments, or adjustments
          </label>
          <input
            id="ledger-search"
            type="search"
            className="input search-input"
            placeholder="Search payees, descriptions, amounts, or comments…"
            value={searchQuery}
            onChange={(e) => onSearchChange(e.target.value)}
          />
          <label htmlFor="ledger-category-filter" className="visually-hidden">
            Filter by category
          </label>
          <select
            id="ledger-category-filter"
            aria-label="Filter by category"
            className="input ledger-category-select"
            value={activeCategory}
            onChange={(e) => onCategoryChange(e.target.value)}
          >
            <option value="all">All categories</option>
            {availableCategories.map((cat) => (
              <option key={cat} value={cat}>
                {cat}
              </option>
            ))}
          </select>
        </div>
        <div className="tag-row">
          <div className="tag-chips" role="group" aria-label="Filter by tag">
            <button
              type="button"
              className="chip"
              aria-pressed={activeTag === 'all'}
              onClick={() => onTagChange('all')}
            >
              #all
            </button>
            {availableTags.map((tag) => (
              <button
                key={tag}
                type="button"
                className="chip"
                aria-pressed={activeTag === tag}
                onClick={() => onTagChange(tag)}
              >
                #{tag}
              </button>
            ))}
          </div>
          {(showOpenSumBadge || (bulkEditEnabled && visibleSelectableIds.length > 0)) && (
            <div className="tag-row-right">
              {showOpenSumBadge && (
                <span className="open-sum-badge tabular">
                  Open sum: {formatSignedMinor(ledger.open_cycle_net_minor, groupCurrency)}{' '}
                  {sumMatches ? '✓ matches balance' : '≠ check balance'}
                </span>
              )}
              {bulkEditEnabled && visibleSelectableIds.length > 0 && (
                <button
                  type="button"
                  className={`btn btn-sm bulk-select-toggle${selectionMode ? ' is-active' : ''}`}
                  aria-pressed={selectionMode}
                  onClick={toggleSelectionMode}
                >
                  {selectionMode ? 'Done' : 'Select'}
                </button>
              )}
            </div>
          )}
        </div>
      </div>

      {bulkFeedback && !selectionMode && (
        <div className="bulk-feedback-banner" role="status">
          <span>{bulkFeedback}</span>
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            aria-label="Dismiss bulk edit status"
            onClick={() => setBulkFeedback('')}
          >
            Dismiss
          </button>
        </div>
      )}

      {selectionMode && bulkEditEnabled && (
        <div className="bulk-action-bar" role="region" aria-label="Bulk edit selection">
          <div className="bulk-action-bar-info">
            <span className="bulk-action-count tabular">
              <strong>{selectedIds.size}</strong> selected
              {selectedSettledCount > 0 && (
                <span className="muted">
                  {' '}
                  (incl. {selectedSettledCount} settled)
                </span>
              )}
            </span>
            {capWarning && (
              <span className="bulk-cap-warning" role="alert">
                {capWarning}
              </span>
            )}
          </div>
          <div className="bulk-action-bar-buttons">
            <button
              type="button"
              className="btn btn-sm"
              disabled={visibleSelectableIds.length === 0}
              onClick={handleSelectAllVisible}
            >
              {visibleSelectableIds.length > MAX_BULK_SELECT
                ? `Select first ${MAX_BULK_SELECT}`
                : `Select all (${visibleSelectableIds.length})`}
            </button>
            <button
              type="button"
              className="btn btn-sm"
              disabled={selectedIds.size === 0}
              onClick={handleClearSelection}
            >
              Clear
            </button>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={selectedIds.size === 0}
              onClick={() => setBulkEditOpen(true)}
            >
              Bulk edit
            </button>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={toggleSelectionMode}
            >
              Cancel
            </button>
          </div>
        </div>
      )}

      {showOpenSection && (
        <>
          <div className="section-label">
            <span>
              Open Cycle · Above {latestCP ? 'Your Settlement Line' : 'First Settlement'}
            </span>
          </div>

          {hasOpenItems ? (
            <div className="feed-list">
              {ledger.due_recurring.map((rule) => (
                <RecurringSuggestionCard
                  key={rule.id}
                  rule={rule}
                  currency={groupCurrency}
                  paidByLabel={
                    rule.paid_by_user_id === currentUserId
                      ? 'Paid by you'
                      : `Paid by ${rule.paid_by_name || memberNames[rule.paid_by_user_id] || 'Someone'}`
                  }
                  busy={busyRecurringIds.has(rule.id)}
                  onConfirm={onConfirmRecurring}
                  onSkip={onSkipRecurring}
                  onStop={onStopRecurring}
                  onOpen={onOpenRecurring}
                />
              ))}
              {ledger.open_adjustments.map(renderAdjustmentCard)}
              {(() => {
                let openYearMonth = '';
                return openTimeline.map((entry) => {
                  const ym = getEventYearMonth(entry.date);
                  const showMonthDivider = ym !== '' && ym !== openYearMonth;
                  if (ym) {
                    openYearMonth = ym;
                  }
                  return (
                    <Fragment key={`${entry.kind}:${entry.item.id}`}>
                      {showMonthDivider && <MonthDivider yearMonth={ym} />}
                      {entry.kind === 'expense'
                        ? renderOpenExpenseCard(entry.item)
                        : renderOpenRefundCard(entry.item)}
                    </Fragment>
                  );
                });
              })()}
              {ledger.open_settlements.map((st) => {
                const notInvolved = st.caller_involved === false;
                const fromLabel =
                  st.from_user_id === currentUserId
                    ? 'You'
                    : st.from_name || memberNames[st.from_user_id] || 'Someone';
                const toLabel =
                  st.to_user_id === currentUserId
                    ? 'you'
                    : st.to_name || memberNames[st.to_user_id] || 'Someone';
                const fxBadge = formatForeignBadge(
                  st.original_amount_minor,
                  st.original_currency,
                  st.amount_minor,
                  st.currency || groupCurrency,
                );
                return (
                  <article
                    key={st.id}
                    className={`ledger-card ledger-card-settlement${notInvolved ? ' ledger-card-non-participant' : ''}`}
                  >
                    <div className="card-main">
                      <DateBadge date={st.settled_date} />
                      <div className="card-left">
                        <div className="card-title-row">
                          <span>
                            <span aria-hidden="true">💸</span> {fromLabel} paid {toLabel}
                          </span>
                          <span className="badge badge-ok">{formatPaymentMethod(st.method)}</span>
                          {fxBadge && (
                            <span
                              className="badge badge-fx tabular"
                              title={
                                st.fx_rate
                                  ? `Rate: 1 ${st.original_currency} = ${st.fx_rate} ${st.currency || groupCurrency}`
                                  : undefined
                              }
                            >
                              {fxBadge}
                            </span>
                          )}
                        </div>
                        <div className="card-meta">
                          {st.note ? `${st.note} · ` : ''}
                          {notInvolved
                            ? `Open between ${fromLabel} and ${toLabel}`
                            : `Open until your cycle hits ${zeroStr}`}
                        </div>
                      </div>
                      <div className="card-right">
                        <div className={`card-amount tabular ${notInvolved ? 'muted' : 'tone-pos'}`}>
                          {formatMinor(st.amount_minor, groupCurrency)}
                        </div>
                        {notInvolved && (
                          <div className="card-net card-non-participant-label muted">Not involving you</div>
                        )}
                      </div>
                    </div>
                  </article>
                );
              })}
            </div>
          ) : (
            <div className="empty-cycle">
              {hasFilter
                ? 'No open items match your current filter.'
                : hasSettledHistory
                  ? 'All items in this group are settled. Click Show more below to view settled history.'
                  : 'No expenses yet — click + Add Expense to record your first shared expense.'}
            </div>
          )}
        </>
      )}

      {latestCP && renderSettlementLine(latestCP, true)}

      {hasSettledHistory && (
        <>
          <div className="settled-toggle-wrap">
            <button
              type="button"
              className="btn btn-sm"
              aria-expanded={showSettled}
              onClick={onToggleSettled}
            >
              {settledLoading
                ? 'Loading settled items…'
                : showSettled
                  ? hideSettledLabel
                  : showMoreLabel}
            </button>
          </div>

          {showSettled && (
            <div className="settled-history-groups">
              {checkpointGroups.length > 0 || hasOrphanSettled ? (
                <>
                  {(() => {
                    let settledYearMonth = '';
                    const maybeSettledDivider = (dateStr: string) => {
                      const ym = getEventYearMonth(dateStr);
                      if (!ym || ym === settledYearMonth) {
                        return null;
                      }
                      settledYearMonth = ym;
                      return <MonthDivider yearMonth={ym} />;
                    };
                    return checkpointGroups.map(({ cp, index, closingSettlement, adjustments, timeline }) => (
                      <div
                        key={cp.id}
                        className="settled-cycle-group"
                        data-cycle-label={cp.label}
                      >
                        {index > 0 && renderSettlementLine(cp, false)}
                        {closingSettlement && (
                          <>
                            {maybeSettledDivider(closingSettlement.settled_date)}
                            {renderSettledSettlementCard(closingSettlement, cp)}
                          </>
                        )}
                        {adjustments.map((adj) => (
                          <Fragment key={adj.id}>
                            {maybeSettledDivider(adj.settled_date || adj.created_at)}
                            {renderSettledAdjustmentCard(adj)}
                          </Fragment>
                        ))}
                        {timeline.map((entry) => (
                          <Fragment key={`${entry.kind}:${entry.id}`}>
                            {maybeSettledDivider(entry.date)}
                            {entry.kind === 'expense'
                              ? renderSettledItemCard(entry.item)
                              : entry.kind === 'refund'
                                ? renderSettledRefundCard(entry.item)
                                : renderSettledSettlementCard(entry.item, cp)}
                          </Fragment>
                        ))}
                      </div>
                    ));
                  })()}
                  {hasOrphanSettled && (
                    <div className="settled-cycle-group" data-cycle-label="other">
                      <h3 className="settled-fallback-heading">
                        {ledger.checkpoints.length > 0
                          ? 'Other settled history'
                          : 'Settled by other members'}
                      </h3>
                      {orphanAdjustments.map(renderSettledAdjustmentCard)}
                      {(() => {
                        let orphanYearMonth = '';
                        return orphanTimeline.map((entry) => {
                          const ym = getEventYearMonth(entry.date);
                          const showMonthDivider = ym !== '' && ym !== orphanYearMonth;
                          if (ym) {
                            orphanYearMonth = ym;
                          }
                          return (
                            <Fragment key={`${entry.kind}:${entry.id}`}>
                              {showMonthDivider && <MonthDivider yearMonth={ym} />}
                              {entry.kind === 'expense'
                                ? renderSettledItemCard(entry.item)
                                : entry.kind === 'refund'
                                  ? renderSettledRefundCard(entry.item)
                                  : renderSettledSettlementCard(entry.item, null)}
                            </Fragment>
                          );
                        });
                      })()}
                    </div>
                  )}
                </>
              ) : (
                <div className="empty-cycle">
                  {hasFilter
                    ? 'No settled items match your current filter.'
                    : 'No settled snapshots recorded yet.'}
                </div>
              )}
              {ledger.settled_has_more && onLoadMoreSettled && (
                <div className="settled-load-more-wrap">
                  {settledLoadMoreError && (
                    <div className="alert alert-danger" role="alert">
                      {settledLoadMoreError}
                    </div>
                  )}
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={settledLoadingMore || settledLoading}
                    onClick={onLoadMoreSettled}
                  >
                    {settledLoadingMore
                      ? 'Loading older settled items…'
                      : partialSettledCycle
                        ? `Show more in ${partialSettledCycle.label} (${formatNum(partialSettledCycle.loaded_items)} of ${formatNum(partialSettledCycle.total_items)})`
                        : 'Load older settled items'}
                  </button>
                </div>
              )}
            </div>
          )}
        </>
      )}

      {bulkEditEnabled && effectiveGroupId && (
        <BulkEditDialog
          open={bulkEditOpen}
          onClose={() => setBulkEditOpen(false)}
          groupId={effectiveGroupId}
          selectedExpenseIds={selectedExpenseIds}
          settledCount={selectedSettledCount}
          availableCategories={availableCategories}
          availableTags={availableTags}
          existingMetadataKeys={availableMetadataKeys}
          recurringRules={recurringRules}
          onApplied={handleBulkApplied}
        />
      )}
    </div>
  );
}
