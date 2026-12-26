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
import { formatShortDate, getEventYearMonth } from '../lib/dates';
import { resetFieldAriaInvalid } from '../lib/formValidation';
import { formatFrequencyRepeatDetail } from '../lib/recurring';
import type { LedgerViewMode } from '../lib/router';
import { BulkEditDialog } from './BulkEditDialog';
import { DateBadge, MonthDivider } from './DateBadge';
import { EmojiReactions } from './EmojiReactions';
import { UserAvatar } from './UserAvatar';

const MAX_BULK_SELECT = 200;

function adjustmentSortDate(adj: AdjustmentDTO): string {
  if (adj.expense_date && adj.expense_date.trim()) {
    return adj.expense_date.trim();
  }
  if (adj.settled_date && adj.settled_date.trim()) {
    return adj.settled_date.trim();
  }
  const created = adj.created_at?.trim() ?? '';
  if (created.length >= 10 && created[4] === '-' && created[7] === '-') {
    return created.slice(0, 10);
  }
  return '';
}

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
  ledgerView?: LedgerViewMode;
  onChangeLedgerView?: (view: LedgerViewMode) => void;
  chronologicalLoading?: boolean;
  chronologicalLoadingMore?: boolean;
  chronologicalLoadMoreError?: string;
  onLoadMoreChronological?: () => void;
  ledgerViewError?: string;
  onRetryLedger?: () => void;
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
  payerUser,
  payerName,
  busy,
  onConfirm,
  onSkip,
  onStop,
  onOpen,
}: {
  rule: RecurringRuleDTO;
  currency: string;
  payerUser: Parameters<typeof UserAvatar>[0]['user'];
  payerName: string;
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
      <div className="card-main card-main-expense recurring-card-main">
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
            {formatFrequencyRepeatDetail(
              rule.frequency,
              rule.day_of_month,
              rule.next_run_date,
            )}
          </div>
        </div>
        <div className="card-right card-right-expense recurring-card-right">
          <div className="card-ledger-row">
            <UserAvatar size="sm" user={payerUser} className="card-ledger-avatar" />
            <span className="card-ledger-verb muted" aria-hidden="true">
              pays
            </span>
            <span className="card-amount tabular" aria-hidden="true">
              {formatMinor(rule.amount_minor, currency)}
            </span>
            <span className="visually-hidden">
              {payerName === 'You' ? 'You pay' : `${payerName} pays`}{' '}
              {formatMinor(rule.amount_minor, currency)}
            </span>
          </div>
          <div className="card-meta card-ledger-status tabular">
            {zeroStr} impact until confirmed
          </div>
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
  ledgerView = 'grouped',
  onChangeLedgerView,
  chronologicalLoading = false,
  chronologicalLoadingMore = false,
  chronologicalLoadMoreError = '',
  onLoadMoreChronological,
  ledgerViewError = '',
  onRetryLedger,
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
  const isChronological = ledgerView === 'chronological';
  const loadedView: LedgerViewMode =
    ledger.view === 'chronological' ? 'chronological' : 'grouped';
  const viewMismatch = loadedView !== ledgerView;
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
    if (viewMismatch) {
      return {
        visibleSelectableIds: [],
        visibleSettledIdSet: new Set<string>(),
      };
    }
    const openIds = ledger.open_expenses.map((e) => e.id);
    const settledIds =
      showSettled || isChronological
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
  }, [ledger.open_expenses, ledger.settled_items, showSettled, isChronological, viewMismatch]);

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

  const resolveAvatarUser = (userId: string, fallbackName: string) =>
    membersById[userId] ?? {
      id: userId,
      name: fallbackName || memberNames[userId] || 'Member',
    };

  const renderAdjustmentCardRight = (adj: AdjustmentDTO) => {
    const totalLabel = formatMinor(adj.updated_total_minor, groupCurrency);
    const deltaLabel = formatSignedMinor(adj.delta_minor, groupCurrency);
    const payerName =
      adj.paid_by_user_id === currentUserId
        ? 'You'
        : adj.paid_by_name || memberNames[adj.paid_by_user_id] || 'Someone';
    const payerAvatarUser = resolveAvatarUser(adj.paid_by_user_id, adj.paid_by_name);
    const currentAvatarUser = resolveAvatarUser(currentUserId, 'You');

    return (
      <div className="card-right card-right-expense">
        <div className="card-ledger-row">
          <UserAvatar size="sm" user={payerAvatarUser} className="card-ledger-avatar" />
          <span className="card-ledger-verb muted" aria-hidden="true">
            paid
          </span>
          <span className="card-amount tabular" aria-hidden="true">
            {totalLabel}
          </span>
          <span className="visually-hidden">
            {payerName} paid {totalLabel}
          </span>
        </div>
        {adj.delta_minor === 0 ? (
          <div className="card-net card-non-participant-label card-ledger-status muted">
            No balance impact
          </div>
        ) : (
          <div
            className={`card-ledger-row card-net ${
              adj.delta_minor > 0 ? 'tone-pos' : 'tone-neg'
            }`}
          >
            <UserAvatar size="sm" user={currentAvatarUser} className="card-ledger-avatar" />
            <span className="card-ledger-verb" aria-hidden="true">
              change
            </span>
            <span className="card-ledger-amount tabular" aria-hidden="true">
              {deltaLabel}
            </span>
            <span className="visually-hidden">
              Your net change {deltaLabel}
            </span>
          </div>
        )}
      </div>
    );
  };

  const renderAdjustmentCard = (adj: AdjustmentDTO) => {
    const baselineShare = adj.baseline_splits[currentUserId] ?? 0;
    const updatedShare = adj.updated_splits[currentUserId] ?? 0;
    const isReversal = adj.kind === 'reversal';
    const badgeDate = isChronological ? adjustmentSortDate(adj) || adj.created_at : adj.created_at;
    return (
      <article key={adj.id} className="ledger-card ledger-card-adj">
        <button
          type="button"
          className="card-click"
          onClick={() => onOpenExpense(adj.expense_id)}
        >
          <div className="card-main card-main-expense">
            <DateBadge date={badgeDate} />
            <div className="card-left">
              <div className="card-title-row">
                <span>
                  <span aria-hidden="true">⇄</span> {isReversal ? 'Reversal' : 'Adjustment'} ·{' '}
                  {adj.icon ? `${adj.icon} ` : ''}
                  {adj.description}
                </span>
                <span className="badge badge-warn">
                  {isChronological ? 'Open adjustment' : 'Above settlement line'}
                </span>
              </div>
              <div className="card-meta">
                {isChronological
                  ? adj.baseline_settled_date
                    ? `Post-settlement change to item settled ${formatShortDate(adj.baseline_settled_date)}`
                    : 'Post-settlement change'
                  : adj.baseline_settled_date
                    ? `Settled (${formatShortDate(adj.baseline_settled_date)})`
                    : 'Settled'}
              </div>
            </div>
            {renderAdjustmentCardRight(adj)}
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
            <div className="adj-col-delta">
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

  const renderExpenseCardRight = ({
    paidByUserId,
    paidByName,
    totalMinor,
    userNetMinor,
    notInvolved,
  }: {
    paidByUserId: string;
    paidByName: string;
    totalMinor: number;
    userNetMinor: number;
    notInvolved: boolean;
  }) => {
    const totalLabel = formatMinor(totalMinor, groupCurrency);
    const payerName =
      paidByUserId === currentUserId
        ? 'You'
        : paidByName || memberNames[paidByUserId] || 'Someone';
    const payerAvatarUser = resolveAvatarUser(paidByUserId, paidByName);
    const currentAvatarUser = resolveAvatarUser(currentUserId, 'You');
    const netAbsLabel = formatMinor(Math.abs(userNetMinor), groupCurrency);
    const netVerb = userNetMinor > 0 ? 'lent' : 'borrowed';

    return (
      <div className="card-right card-right-expense">
        <div className="card-ledger-row">
          <UserAvatar size="sm" user={payerAvatarUser} className="card-ledger-avatar" />
          <span className="card-ledger-verb muted" aria-hidden="true">
            paid
          </span>
          <span
            className={`card-amount tabular${notInvolved ? ' muted' : ''}`}
            aria-hidden="true"
          >
            {totalLabel}
          </span>
          <span className="visually-hidden">
            {payerName} paid {totalLabel}
          </span>
        </div>
        {notInvolved ? (
          <div className="card-net card-non-participant-label card-ledger-status muted">
            Not involving you
          </div>
        ) : userNetMinor === 0 ? (
          <div className="card-net card-non-participant-label card-ledger-status muted">
            No balance impact
          </div>
        ) : (
          <div
            className={`card-ledger-row card-net ${
              userNetMinor > 0 ? 'tone-pos' : 'tone-neg'
            }`}
          >
            <UserAvatar size="sm" user={currentAvatarUser} className="card-ledger-avatar" />
            <span className="card-ledger-verb" aria-hidden="true">
              {netVerb}
            </span>
            <span className="card-ledger-amount tabular" aria-hidden="true">
              {netAbsLabel}
            </span>
            <span className="visually-hidden">
              You {netVerb} {netAbsLabel}
            </span>
          </div>
        )}
      </div>
    );
  };

  const renderPaymentCardRight = ({
    fromUserId,
    fromName,
    toUserId,
    toName,
    amountMinor,
    notInvolved,
  }: {
    fromUserId: string;
    fromName: string;
    toUserId: string;
    toName: string;
    amountMinor: number;
    notInvolved: boolean;
  }) => {
    const amountLabel = formatMinor(amountMinor, groupCurrency);
    const payerName =
      fromUserId === currentUserId
        ? 'You'
        : fromName || memberNames[fromUserId] || 'Someone';
    const receiverName =
      toUserId === currentUserId
        ? 'you'
        : toName || memberNames[toUserId] || 'Someone';
    const payerAvatarUser = resolveAvatarUser(fromUserId, fromName);
    const receiverAvatarUser = resolveAvatarUser(toUserId, toName);
    const currentAvatarUser = resolveAvatarUser(currentUserId, 'You');
    const callerReceived = !notInvolved && toUserId === currentUserId;

    return (
      <div className="card-right card-right-expense card-right-payment">
        <span className="visually-hidden">
          {payerName} paid {receiverName} {amountLabel}
          {notInvolved ? ', not involving you' : ''}
        </span>
        {/* Narrow container compact strip: [A] → [B]   $XX.XX */}
        <div className="card-payment-compact-strip" aria-hidden="true">
          <span className="card-payment-avatars">
            <UserAvatar size="sm" user={payerAvatarUser} className="card-ledger-avatar" />
            <span className="card-payment-arrow muted">→</span>
            <UserAvatar size="sm" user={receiverAvatarUser} className="card-ledger-avatar" />
          </span>
          {notInvolved ? (
            <span className="card-net card-non-participant-label muted">
              Not involving you
            </span>
          ) : (
            <span className={`card-amount tabular${callerReceived ? ' tone-pos' : ''}`}>
              {amountLabel}
            </span>
          )}
        </div>
        {/* Wide container rows matching expense subgrid */}
        <div className="card-ledger-row card-payment-wide-row" aria-hidden="true">
          <UserAvatar size="sm" user={payerAvatarUser} className="card-ledger-avatar" />
          <span className="card-ledger-verb muted">paid</span>
          <span className={`card-amount tabular${notInvolved ? ' muted' : ''}`}>
            {amountLabel}
          </span>
        </div>
        {notInvolved ? (
          <div
            className="card-net card-non-participant-label card-ledger-status card-payment-wide-row muted"
            aria-hidden="true"
          >
            Not involving you
          </div>
        ) : callerReceived ? (
          <div className="card-ledger-row card-net tone-pos card-payment-wide-row" aria-hidden="true">
            <UserAvatar size="sm" user={currentAvatarUser} className="card-ledger-avatar" />
            <span className="card-ledger-verb">received</span>
            <span className="card-ledger-amount tabular">{amountLabel}</span>
          </div>
        ) : null}
      </div>
    );
  };

  const renderRefundCardRight = ({
    receivedByUserId,
    receivedByName,
    amountMinor,
    userNetMinor,
    isPending,
    isSettled = false,
    notInvolved,
  }: {
    receivedByUserId: string;
    receivedByName: string;
    amountMinor: number;
    userNetMinor: number;
    isPending: boolean;
    isSettled?: boolean;
    notInvolved: boolean;
  }) => {
    const amountLabel = formatMinor(amountMinor, groupCurrency);
    const receiverName =
      receivedByUserId === currentUserId
        ? 'You'
        : receivedByName || memberNames[receivedByUserId] || 'Someone';
    const receiverAvatarUser = resolveAvatarUser(receivedByUserId, receivedByName);
    const currentAvatarUser = resolveAvatarUser(currentUserId, 'You');
    const netAbsLabel = formatMinor(Math.abs(userNetMinor), groupCurrency);
    const netVerb = userNetMinor > 0 ? 'credited' : isSettled ? 'owed' : 'owe';
    const netSrLabel =
      userNetMinor > 0
        ? `You were credited ${netAbsLabel}`
        : `You ${isSettled ? 'owed' : 'owe'} ${netAbsLabel}`;

    return (
      <div className="card-right card-right-expense">
        <div className="card-ledger-row">
          <UserAvatar size="sm" user={receiverAvatarUser} className="card-ledger-avatar" />
          <span className="card-ledger-verb muted" aria-hidden="true">
            received
          </span>
          <span
            className={`card-amount tabular${notInvolved ? ' muted' : isPending ? ' tone-warn' : ''}`}
            aria-hidden="true"
          >
            {amountLabel}
          </span>
          <span className="visually-hidden">
            {receiverName} received {amountLabel}
          </span>
        </div>
        {notInvolved ? (
          <div className="card-net card-non-participant-label card-ledger-status muted">
            Not involving you
          </div>
        ) : isPending ? null : userNetMinor === 0 ? (
          <div className="card-net card-non-participant-label card-ledger-status muted">
            No balance impact
          </div>
        ) : (
          <div
            className={`card-ledger-row card-net ${
              userNetMinor > 0 ? 'tone-pos' : 'tone-neg'
            }`}
          >
            <UserAvatar size="sm" user={currentAvatarUser} className="card-ledger-avatar" />
            <span className="card-ledger-verb" aria-hidden="true">
              {netVerb}
            </span>
            <span className="card-ledger-amount tabular" aria-hidden="true">
              {netAbsLabel}
            </span>
            <span className="visually-hidden">{netSrLabel}</span>
          </div>
        )}
      </div>
    );
  };

  const renderOpenExpenseCard = (exp: OpenExpenseSummaryDTO) => {
    const notInvolved = exp.caller_involved === false;
    const isSelected = selectionMode && selectedIds.has(exp.id);
    const fxBadge = formatForeignBadge(
      exp.original_amount_minor,
      exp.original_currency,
      exp.amount_minor,
      exp.currency || groupCurrency,
    );
    const checkboxId = `select-open-exp-${exp.id}`;
    const cardMain = (
      <div className="card-main card-main-expense">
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
            {isChronological && (
              <span className="badge badge-status-open">Open</span>
            )}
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
            {exp.split_mode === 'personal' && (
              <span className="badge">Personal</span>
            )}
            {exp.category && (
              <span className="badge badge-category">{exp.category}</span>
            )}
            {exp.comment_count > 0 && (() => {
              const commentLabel = `${exp.comment_count} ${exp.comment_count === 1 ? 'comment' : 'comments'}`;
              return (
                <span className="badge badge-comment tabular" title={commentLabel}>
                  <span aria-hidden="true">💬 {exp.comment_count}</span>
                  <span className="visually-hidden">{commentLabel}</span>
                </span>
              );
            })()}
          </div>
        </div>
        {renderExpenseCardRight({
          paidByUserId: exp.paid_by_user_id,
          paidByName: exp.paid_by_name,
          totalMinor: exp.amount_minor,
          userNetMinor: exp.user_net_minor,
          notInvolved,
        })}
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
          <div className="card-main card-main-expense">
            <DateBadge date={ref.refund_date} />
            <div className="card-left">
              <div className="card-title-row">
                <span>
                  <span aria-hidden="true">↩</span> {formatRefundTitle(ref.description, ref.expense_description)}
                </span>
                {isChronological && (
                  <span className="badge badge-status-open">Open</span>
                )}
                <span className={`badge ${isPending ? 'badge-warn' : 'badge-ok'}`}>
                  {isPending ? 'Pending credit' : 'Linked refund'}
                </span>
                {ref.is_backdated && (
                  <span className="badge badge-warn">Backdated</span>
                )}
              </div>
              <div className="card-meta">
                Linked to {ref.expense_description} · {refundModeCaption(ref.mode)}
              </div>
              {creditEntries.length > 0 && (
                <div className="card-meta tabular">
                  Credited: {creditEntries.join(' · ')}
                  {ref.note ? ` · ${ref.note}` : ''}
                </div>
              )}
            </div>
            {renderRefundCardRight({
              receivedByUserId: ref.received_by_user_id,
              receivedByName: ref.received_by_name,
              amountMinor: ref.amount_minor,
              userNetMinor: ref.user_net_minor,
              isPending,
              notInvolved,
            })}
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
    const checkboxId = `select-settled-exp-${item.snapshot_id}`;
    const cardMain = (
      <div className="card-main card-main-expense">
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
            {isChronological && (
              <span
                className="badge badge-status-settled"
                title={
                  item.settled_date
                    ? `Settled ${formatShortDate(item.settled_date)}`
                    : undefined
                }
              >
                Settled
              </span>
            )}
            {item.split_mode === 'personal' &&
              Object.values(item.splits ?? {}).filter((v) => v > 0).length <= 1 && (
                <span className="badge">Personal</span>
              )}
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
        </div>
        {renderExpenseCardRight({
          paidByUserId: item.paid_by_user_id,
          paidByName: item.paid_by_name,
          totalMinor: item.total_minor,
          userNetMinor: item.user_net_minor,
          notInvolved,
        })}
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
    const settledMeta = notInvolved
      ? `Settled by participants${sr.settled_date ? ` (${formatShortDate(sr.settled_date)})` : ''}`
      : sr.settled_date
        ? `Settled ${formatShortDate(sr.settled_date)}`
        : '';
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
          <div className="card-main card-main-expense">
            <DateBadge date={sr.refund_date} />
            <div className="card-left">
              <div className="card-title-row">
                <span>
                  <span aria-hidden="true">↩</span> {formatRefundTitle(sr.description)}
                </span>
                {isChronological && (
                  <span className="badge badge-status-settled">Settled</span>
                )}
                <span className="badge badge-ok">Refund</span>
              </div>
              {settledMeta && <div className="card-meta">{settledMeta}</div>}
            </div>
            {renderRefundCardRight({
              receivedByUserId: sr.received_by_user_id,
              receivedByName: sr.received_by_name,
              amountMinor: sr.amount_minor,
              userNetMinor: sr.user_net_minor,
              isPending: false,
              isSettled: true,
              notInvolved,
            })}
          </div>
        </button>
      </article>
    );
  };

  const renderOpenSettlementCard = (st: SettlementDTO) => {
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
        <div className="card-main card-main-expense">
          <DateBadge date={st.settled_date} />
          <div className="card-left">
            <div className="card-title-row">
              <span>
                <span aria-hidden="true">💸</span> {fromLabel} paid {toLabel}
              </span>
              {isChronological && (
                <span className="badge badge-status-open">Open</span>
              )}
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
              {notInvolved
                ? `Open between ${fromLabel} and ${toLabel}`
                : `Open until balance hits ${zeroStr}`}
            </div>
          </div>
          {renderPaymentCardRight({
            fromUserId: st.from_user_id,
            fromName: st.from_name,
            toUserId: st.to_user_id,
            toName: st.to_name,
            amountMinor: st.amount_minor,
            notInvolved,
          })}
        </div>
      </article>
    );
  };

  const renderSettledSettlementCard = (st: SettledSettlementDTO) => {
    const notInvolved = st.caller_involved === false;
    const fromLabel =
      st.from_user_id === currentUserId ? 'You' : st.from_name || memberNames[st.from_user_id] || 'Someone';
    const toLabel =
      st.to_user_id === currentUserId ? 'you' : st.to_name || memberNames[st.to_user_id] || 'Someone';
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
        <div className="card-main card-main-expense">
          <DateBadge date={st.settled_date} />
          <div className="card-left">
            <div className="card-title-row">
              <span>
                <span aria-hidden="true">💸</span> {fromLabel} paid {toLabel}
              </span>
              {isChronological && (
                <span className="badge badge-status-settled">Settled</span>
              )}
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
          </div>
          {renderPaymentCardRight({
            fromUserId: st.from_user_id,
            fromName: st.from_name,
            toUserId: st.to_user_id,
            toName: st.to_name,
            amountMinor: st.amount_minor,
            notInvolved,
          })}
        </div>
      </article>
    );
  };

  const renderSettledAdjustmentCard = (adj: AdjustmentDTO) => {
    const baselineShare = adj.baseline_splits[currentUserId] ?? 0;
    const updatedShare = adj.updated_splits[currentUserId] ?? 0;
    const isReversal = adj.kind === 'reversal';
    const badgeDate = isChronological
      ? adjustmentSortDate(adj) || adj.settled_date || adj.created_at
      : adj.settled_date || adj.created_at;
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
          <div className="card-main card-main-expense">
            <DateBadge date={badgeDate} />
            <div className="card-left">
              <div className="card-title-row">
                <span>
                  <span aria-hidden="true">⇄</span> {isReversal ? 'Reversal' : 'Adjustment'} ·{' '}
                  {adj.icon ? `${adj.icon} ` : ''}
                  {adj.description}
                </span>
                {isChronological && (
                  <span className="badge badge-status-settled">Settled adjustment</span>
                )}
              </div>
              <div className="card-meta">
                From {formatShortDate(adj.baseline_settled_date)}
                {adj.settled_date ? ` → settled ${formatShortDate(adj.settled_date)}` : ''}
              </div>
            </div>
            {renderAdjustmentCardRight(adj)}
          </div>

          <div className="adj-grid">
            <div>
              <div className="adj-col-label">Baseline</div>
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
            <div className="adj-col-delta">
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
          aria-label={`View details for settlement on ${formatShortDate(cp.settled_date)}${paymentSummary ? `, ${paymentSummary}` : ''}`}
          onClick={() => onOpenSettlement(cp.id)}
        >
          <span aria-hidden="true">✓</span> Settled up · {formatShortDate(cp.settled_date)}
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
      : `Show more (${ledger.checkpoints.length} ${
          ledger.checkpoints.length === 1 ? 'settlement' : 'settlements'
        }) ▾`;
  const hideSettledLabel =
    ledger.settled_count > 0 ? 'Hide settled items ▴' : 'Hide settled history ▴';

  // Flat chronological timeline across ALL open and settled items, matching backend sort order:
  // (transaction date DESC, created_at DESC, kindRank ASC, id DESC).
  // Adjustments are placed at their parent item's live transaction date.
  type ChronologicalEntry =
    | { kind: 'open_adjustment'; kindRank: 0; date: string; createdAt: string; id: string; item: AdjustmentDTO }
    | { kind: 'settled_adjustment'; kindRank: 1; date: string; createdAt: string; id: string; item: AdjustmentDTO }
    | { kind: 'open_expense'; kindRank: 2; date: string; createdAt: string; id: string; item: OpenExpenseSummaryDTO }
    | { kind: 'settled_expense'; kindRank: 3; date: string; createdAt: string; id: string; item: SettledItemDTO }
    | { kind: 'open_refund'; kindRank: 4; date: string; createdAt: string; id: string; item: RefundDTO }
    | { kind: 'settled_refund'; kindRank: 5; date: string; createdAt: string; id: string; item: SettledRefundDTO }
    | { kind: 'open_settlement'; kindRank: 6; date: string; createdAt: string; id: string; item: SettlementDTO }
    | { kind: 'settled_settlement'; kindRank: 7; date: string; createdAt: string; id: string; item: SettledSettlementDTO };

  const chronologicalTimeline: ChronologicalEntry[] =
    isChronological && !viewMismatch
      ? [
        ...ledger.open_adjustments.map((item) => ({
          kind: 'open_adjustment' as const,
          kindRank: 0 as const,
          date: adjustmentSortDate(item),
          createdAt: item.created_at,
          id: item.id,
          item,
        })),
        ...ledger.settled_adjustments.map((item) => ({
          kind: 'settled_adjustment' as const,
          kindRank: 1 as const,
          date: adjustmentSortDate(item),
          createdAt: item.created_at,
          id: item.id,
          item,
        })),
        ...ledger.open_expenses.map((item) => ({
          kind: 'open_expense' as const,
          kindRank: 2 as const,
          date: item.expense_date,
          createdAt: item.created_at,
          id: item.id,
          item,
        })),
        ...ledger.settled_items.map((item) => ({
          kind: 'settled_expense' as const,
          kindRank: 3 as const,
          date: item.expense_date,
          createdAt: item.created_at,
          id: item.snapshot_id,
          item,
        })),
        ...ledger.open_refunds.map((item) => ({
          kind: 'open_refund' as const,
          kindRank: 4 as const,
          date: item.refund_date,
          createdAt: item.created_at,
          id: item.id,
          item,
        })),
        ...ledger.settled_refunds.map((item) => ({
          kind: 'settled_refund' as const,
          kindRank: 5 as const,
          date: item.refund_date,
          createdAt: item.created_at,
          id: item.snapshot_id,
          item,
        })),
        ...ledger.open_settlements.map((item) => ({
          kind: 'open_settlement' as const,
          kindRank: 6 as const,
          date: item.settled_date,
          createdAt: item.created_at,
          id: item.id,
          item,
        })),
        ...ledger.settled_settlements.map((item) => ({
          kind: 'settled_settlement' as const,
          kindRank: 7 as const,
          date: item.settled_date,
          createdAt: item.created_at,
          id: `${item.id}:${item.checkpoint_id || ''}`,
          item,
        })),
      ].sort((a, b) => {
        if (a.date !== b.date) {
          return a.date < b.date ? 1 : -1;
        }
        if (a.createdAt !== b.createdAt) {
          return a.createdAt < b.createdAt ? 1 : -1;
        }
        if (a.kindRank !== b.kindRank) {
          return a.kindRank - b.kindRank;
        }
        if (a.id !== b.id) {
          return a.id < b.id ? 1 : -1;
        }
        return 0;
      })
    : [];

  // Emit a MonthDivider only when the month actually changes between chronological
  // entries across the feed (skipping the initial month at the top in grouped mode
  // and showing every month header including the first in chronological mode).
  let lastYearMonth = '';
  const maybeMonthDivider = (dateStr: string, includeFirst = false) => {
    const ym = getEventYearMonth(dateStr);
    if (!ym) {
      return null;
    }
    const show = includeFirst
      ? ym !== lastYearMonth
      : lastYearMonth !== '' && ym !== lastYearMonth;
    lastYearMonth = ym;
    return show ? <MonthDivider yearMonth={ym} /> : null;
  };

  const renderChronologicalEntry = (entry: ChronologicalEntry) => {
    switch (entry.kind) {
      case 'open_adjustment':
        return renderAdjustmentCard(entry.item);
      case 'settled_adjustment':
        return renderSettledAdjustmentCard(entry.item);
      case 'open_expense':
        return renderOpenExpenseCard(entry.item);
      case 'settled_expense':
        return renderSettledItemCard(entry.item);
      case 'open_refund':
        return renderOpenRefundCard(entry.item);
      case 'settled_refund':
        return renderSettledRefundCard(entry.item);
      case 'open_settlement':
        return renderOpenSettlementCard(entry.item);
      case 'settled_settlement':
        return renderSettledSettlementCard(entry.item);
    }
  };

  const chronologicalLoadedCount = chronologicalTimeline.length;
  const chronologicalTotalCount = ledger.chronological_total_count ?? 0;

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
          {onChangeLedgerView && (
            <div className="ledger-view-toggle" role="group" aria-label="Ledger order">
              <button
                type="button"
                className="ledger-view-toggle-btn"
                aria-pressed={!isChronological}
                onClick={() => onChangeLedgerView('grouped')}
              >
                By cycle
              </button>
              <button
                type="button"
                className="ledger-view-toggle-btn"
                aria-pressed={isChronological}
                onClick={() => onChangeLedgerView('chronological')}
              >
                Chronological
              </button>
            </div>
          )}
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
                  Open sum:{' '}
                  <span
                    className={
                      ledger.open_cycle_net_minor > 0
                        ? 'tone-pos'
                        : ledger.open_cycle_net_minor < 0
                          ? 'tone-neg'
                          : undefined
                    }
                  >
                    {formatSignedMinor(ledger.open_cycle_net_minor, groupCurrency)}
                  </span>{' '}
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

      {viewMismatch ? (
        <div className="stack-md" data-ledger-view={isChronological ? 'chronological' : 'grouped'}>
          {ledgerViewError && !chronologicalLoading ? (
            <div className="empty-cycle stack-sm" role="alert">
              <div>
                Failed to load {isChronological ? 'chronological' : 'cycle-grouped'} ledger.
              </div>
              {onRetryLedger && (
                <div>
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={onRetryLedger}
                  >
                    Retry
                  </button>
                </div>
              )}
            </div>
          ) : (
            <div className="empty-cycle" role="status">
              {isChronological ? 'Loading chronological ledger…' : 'Loading ledger…'}
            </div>
          )}
        </div>
      ) : isChronological ? (
        <div className="stack-md" data-ledger-view="chronological">
          {ledger.due_recurring.length > 0 && (
            <>
              <div className="section-label">
                <span>Due recurring bills</span>
              </div>
              <div className="feed-list">
                {ledger.due_recurring.map((rule) => (
                  <RecurringSuggestionCard
                    key={rule.id}
                    rule={rule}
                    currency={groupCurrency}
                    payerUser={resolveAvatarUser(rule.paid_by_user_id, rule.paid_by_name)}
                    payerName={
                      rule.paid_by_user_id === currentUserId
                        ? 'You'
                        : rule.paid_by_name || memberNames[rule.paid_by_user_id] || 'Someone'
                    }
                    busy={busyRecurringIds.has(rule.id)}
                    onConfirm={onConfirmRecurring}
                    onSkip={onSkipRecurring}
                    onStop={onStopRecurring}
                    onOpen={onOpenRecurring}
                  />
                ))}
              </div>
            </>
          )}

          <div className="section-label">
            <span>Chronological · By transaction date</span>
            {!chronologicalLoading && chronologicalTotalCount > 0 && (
              <span className="tabular muted">
                {formatNum(chronologicalLoadedCount)} of {formatNum(chronologicalTotalCount)}
              </span>
            )}
          </div>

          {chronologicalLoading ? (
            <div className="empty-cycle" role="status">
              Loading chronological ledger…
            </div>
          ) : chronologicalTimeline.length > 0 ? (
            <div className="feed-list">
              {chronologicalTimeline.map((entry) => (
                <Fragment key={`${entry.kind}:${entry.id}`}>
                  {maybeMonthDivider(entry.date, true)}
                  {renderChronologicalEntry(entry)}
                </Fragment>
              ))}
            </div>
          ) : (
            <div className="empty-cycle">
              {hasFilter
                ? 'No recorded items match your current filter.'
                : ledger.due_recurring.length > 0
                  ? 'No recorded expenses yet.'
                  : 'No expenses yet — click + Add Expense to record your first shared expense.'}
            </div>
          )}

          {!chronologicalLoading && ledger.chronological_has_more && onLoadMoreChronological && (
            <div className="settled-load-more-wrap">
              {chronologicalLoadMoreError && (
                <div className="alert alert-danger" role="alert">
                  {chronologicalLoadMoreError}
                </div>
              )}
              <button
                type="button"
                className="btn btn-sm"
                disabled={chronologicalLoadingMore || chronologicalLoading}
                onClick={onLoadMoreChronological}
              >
                {chronologicalLoadingMore
                  ? 'Loading older items…'
                  : chronologicalTotalCount > 0
                    ? `Load more (${formatNum(chronologicalLoadedCount)} of ${formatNum(chronologicalTotalCount)})`
                    : 'Load more'}
              </button>
            </div>
          )}
        </div>
      ) : (
        <>
          {showOpenSection && (
            <>
              <div className="section-label">
                <span>
                  Open · Above {latestCP ? 'Your Settlement Line' : 'First Settlement'}
                </span>
              </div>

              {hasOpenItems ? (
                <div className="feed-list">
                  {ledger.due_recurring.map((rule) => (
                    <RecurringSuggestionCard
                      key={rule.id}
                      rule={rule}
                      currency={groupCurrency}
                      payerUser={resolveAvatarUser(rule.paid_by_user_id, rule.paid_by_name)}
                      payerName={
                        rule.paid_by_user_id === currentUserId
                          ? 'You'
                          : rule.paid_by_name || memberNames[rule.paid_by_user_id] || 'Someone'
                      }
                      busy={busyRecurringIds.has(rule.id)}
                      onConfirm={onConfirmRecurring}
                      onSkip={onSkipRecurring}
                      onStop={onStopRecurring}
                      onOpen={onOpenRecurring}
                    />
                  ))}
                  {ledger.open_adjustments.map(renderAdjustmentCard)}
                  {openTimeline.map((entry) => (
                    <Fragment key={`${entry.kind}:${entry.item.id}`}>
                      {maybeMonthDivider(entry.date)}
                      {entry.kind === 'expense'
                        ? renderOpenExpenseCard(entry.item)
                        : renderOpenRefundCard(entry.item)}
                    </Fragment>
                  ))}
                  {ledger.open_settlements.map(renderOpenSettlementCard)}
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
                      {checkpointGroups.map(({ cp, index, closingSettlement, adjustments, timeline }) => {
                        const firstCycleDate =
                          closingSettlement?.settled_date ||
                          adjustments[0]?.settled_date ||
                          adjustments[0]?.created_at ||
                          timeline[0]?.date ||
                          '';
                        const cycleBoundaryDivider = firstCycleDate
                          ? maybeMonthDivider(firstCycleDate)
                          : null;
                        return (
                          <div
                            key={cp.id}
                            className="settled-cycle-group"
                            data-cycle-label={cp.label}
                          >
                            {cycleBoundaryDivider}
                            {index > 0 && renderSettlementLine(cp, false)}
                            {closingSettlement && (
                              <>
                                {maybeMonthDivider(closingSettlement.settled_date)}
                                {renderSettledSettlementCard(closingSettlement)}
                              </>
                            )}
                            {adjustments.map((adj) => (
                              <Fragment key={adj.id}>
                                {maybeMonthDivider(adj.settled_date || adj.created_at)}
                                {renderSettledAdjustmentCard(adj)}
                              </Fragment>
                            ))}
                            {timeline.map((entry) => (
                              <Fragment key={`${entry.kind}:${entry.id}`}>
                                {maybeMonthDivider(entry.date)}
                                {entry.kind === 'expense'
                                  ? renderSettledItemCard(entry.item)
                                  : entry.kind === 'refund'
                                    ? renderSettledRefundCard(entry.item)
                                    : renderSettledSettlementCard(entry.item)}
                              </Fragment>
                            ))}
                          </div>
                        );
                      })}
                      {hasOrphanSettled && (
                        <div className="settled-cycle-group" data-cycle-label="other">
                          <h3 className="settled-fallback-heading">
                            {ledger.checkpoints.length > 0
                              ? 'Other settled history'
                              : 'Settled by other members'}
                          </h3>
                          {orphanAdjustments.map(renderSettledAdjustmentCard)}
                          {orphanTimeline.map((entry) => (
                            <Fragment key={`${entry.kind}:${entry.id}`}>
                              {maybeMonthDivider(entry.date)}
                              {entry.kind === 'expense'
                                ? renderSettledItemCard(entry.item)
                                : entry.kind === 'refund'
                                  ? renderSettledRefundCard(entry.item)
                                  : renderSettledSettlementCard(entry.item)}
                            </Fragment>
                          ))}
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
                            ? `Show more settled items (${formatNum(partialSettledCycle.loaded_items)} of ${formatNum(partialSettledCycle.total_items)})`
                            : 'Load older settled items'}
                      </button>
                    </div>
                  )}
                </div>
              )}
            </>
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
