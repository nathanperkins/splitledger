import { memo } from 'react';
import type {
  AdjustmentDTO,
  RecurringRuleDTO,
  SettledSettlementDTO,
  SettlementDTO,
  UserCheckpointDTO,
} from '../../api/client';
import { resolveItemIcon } from '../../lib/categories';
import { formatShortDate } from '../../lib/dates';
import { splitExpenseDisplay } from '../../lib/expenseLabel';
import { formatForeignBadge, formatMinor, formatSignedMinor } from '../../lib/money';
import { formatFrequencyRepeatDetail } from '../../lib/recurring';
import { DateBadge } from '../ui/DateBadge';
import { UserAvatar } from '../ui/UserAvatar';
import {
  AdjustmentCardRight,
  PaymentCardRight,
  type LedgerCardSummaryContext,
} from './LedgerCardRight';
import {
  adjustmentSortDate,
  formatPaymentMethod,
  formatSettlementSummary,
} from './ledgerFeedHelpers';

export const RecurringSuggestionCard = memo(function RecurringSuggestionCard({
  rule,
  currency,
  categoryIcons,
  payerUser,
  payerName,
  onOpen,
}: {
  rule: RecurringRuleDTO;
  currency: string;
  categoryIcons?: Record<string, string>;
  payerUser: Parameters<typeof UserAvatar>[0]['user'];
  payerName: string;
  onOpen: (ruleId: string, options?: { edit?: boolean }) => void;
}) {
  const zeroStr = formatMinor(0, currency);
  const { primary, secondary } = splitExpenseDisplay(rule.payee, rule.description);

  return (
    <article className="ledger-card ledger-card-recurring">
      <button type="button" className="card-click" onClick={() => onOpen(rule.id)}>
        <div className="card-main card-main-expense">
          <DateBadge date={rule.next_run_date} />
          <div className="card-left">
            <div className="card-title-row">
              <span>
                <span aria-hidden="true">
                  {resolveItemIcon(rule.icon, rule.category, categoryIcons)}
                </span>{' '}
                {primary}
                {secondary && (
                  <span className="card-meta" style={{ fontWeight: 500 }}>
                    {' '}
                    · {secondary}
                  </span>
                )}
              </span>
              <span className="badge badge-accent">Recurring due</span>
              {rule.category && <span className="badge badge-category">{rule.category}</span>}
            </div>
            <div className="card-meta">
              {formatFrequencyRepeatDetail(
                rule.frequency,
                rule.day_of_month,
                rule.next_run_date,
                rule.interval_count,
                rule.interval_unit,
              )}
            </div>
          </div>
          <div className="card-right card-right-expense">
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
      </button>
    </article>
  );
});

export const AdjustmentCard = memo(function AdjustmentCard({
  adj,
  groupCurrency,
  groupCategoryIcons,
  currentUserId,
  memberNames,
  resolveAvatarUser,
  isChronological,
  onOpenExpense,
}: LedgerCardSummaryContext & {
  adj: AdjustmentDTO;
  groupCategoryIcons?: Record<string, string>;
  isChronological: boolean;
  onOpenExpense: (expenseId: string) => void;
}) {
  const baselineShare = adj.baseline_splits[currentUserId] ?? 0;
  const updatedShare = adj.updated_splits[currentUserId] ?? 0;
  const isReversal = adj.kind === 'reversal';
  const badgeDate = isChronological ? adjustmentSortDate(adj) || adj.created_at : adj.created_at;
  return (
    <article className="ledger-card ledger-card-adj">
      <button type="button" className="card-click" onClick={() => onOpenExpense(adj.expense_id)}>
        <div className="card-main card-main-expense">
          <DateBadge date={badgeDate} />
          <div className="card-left">
            <div className="card-title-row">
              <span>
                <span aria-hidden="true">⇄</span> {isReversal ? 'Reversal' : 'Adjustment'} ·{' '}
                <span aria-hidden="true">
                  {resolveItemIcon(adj.icon, adj.category, groupCategoryIcons)}
                </span>{' '}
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
          <AdjustmentCardRight
            adj={adj}
            groupCurrency={groupCurrency}
            currentUserId={currentUserId}
            memberNames={memberNames}
            resolveAvatarUser={resolveAvatarUser}
          />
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
});

export const SettledAdjustmentCard = memo(function SettledAdjustmentCard({
  adj,
  groupCurrency,
  groupCategoryIcons,
  currentUserId,
  memberNames,
  resolveAvatarUser,
  isChronological,
  onOpenExpense,
}: LedgerCardSummaryContext & {
  adj: AdjustmentDTO;
  groupCategoryIcons?: Record<string, string>;
  isChronological: boolean;
  onOpenExpense: (expenseId: string) => void;
}) {
  const baselineShare = adj.baseline_splits[currentUserId] ?? 0;
  const updatedShare = adj.updated_splits[currentUserId] ?? 0;
  const isReversal = adj.kind === 'reversal';
  const badgeDate = isChronological
    ? adjustmentSortDate(adj) || adj.settled_date || adj.created_at
    : adj.settled_date || adj.created_at;
  return (
    <article className="ledger-card ledger-card-settled ledger-card-adj-settled">
      <button type="button" className="card-click" onClick={() => onOpenExpense(adj.expense_id)}>
        <div className="card-main card-main-expense">
          <DateBadge date={badgeDate} />
          <div className="card-left">
            <div className="card-title-row">
              <span>
                <span aria-hidden="true">⇄</span> {isReversal ? 'Reversal' : 'Adjustment'} ·{' '}
                <span aria-hidden="true">
                  {resolveItemIcon(adj.icon, adj.category, groupCategoryIcons)}
                </span>{' '}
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
          <AdjustmentCardRight
            adj={adj}
            groupCurrency={groupCurrency}
            currentUserId={currentUserId}
            memberNames={memberNames}
            resolveAvatarUser={resolveAvatarUser}
          />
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
});

export const OpenSettlementCard = memo(function OpenSettlementCard({
  settlement: st,
  groupCurrency,
  currentUserId,
  memberNames,
  resolveAvatarUser,
  isChronological,
  zeroStr,
}: LedgerCardSummaryContext & {
  settlement: SettlementDTO;
  isChronological: boolean;
  zeroStr: string;
}) {
  const notInvolved = st.caller_involved === false;
  const fromLabel =
    st.from_user_id === currentUserId
      ? 'You'
      : st.from_name || memberNames[st.from_user_id] || 'Someone';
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
      className={`ledger-card ledger-card-settlement${notInvolved ? ' ledger-card-non-participant' : ''}`}
    >
      <div className="card-main card-main-expense">
        <DateBadge date={st.settled_date} />
        <div className="card-left">
          <div className="card-title-row">
            <span>
              <span aria-hidden="true">💸</span> {fromLabel} paid {toLabel}
            </span>
            {isChronological && <span className="badge badge-status-open">Open</span>}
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
        <PaymentCardRight
          fromUserId={st.from_user_id}
          fromName={st.from_name}
          toUserId={st.to_user_id}
          toName={st.to_name}
          amountMinor={st.amount_minor}
          notInvolved={notInvolved}
          groupCurrency={groupCurrency}
          currentUserId={currentUserId}
          memberNames={memberNames}
          resolveAvatarUser={resolveAvatarUser}
        />
      </div>
    </article>
  );
});

export const SettledSettlementCard = memo(function SettledSettlementCard({
  settlement: st,
  groupCurrency,
  currentUserId,
  memberNames,
  resolveAvatarUser,
  isChronological,
}: LedgerCardSummaryContext & {
  settlement: SettledSettlementDTO;
  isChronological: boolean;
}) {
  const notInvolved = st.caller_involved === false;
  const fromLabel =
    st.from_user_id === currentUserId
      ? 'You'
      : st.from_name || memberNames[st.from_user_id] || 'Someone';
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
      className={`ledger-card ledger-card-settled ledger-card-settlement-closed${notInvolved ? ' ledger-card-non-participant' : ''}`}
    >
      <div className="card-main card-main-expense">
        <DateBadge date={st.settled_date} />
        <div className="card-left">
          <div className="card-title-row">
            <span>
              <span aria-hidden="true">💸</span> {fromLabel} paid {toLabel}
            </span>
            {isChronological && <span className="badge badge-status-settled">Settled</span>}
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
        <PaymentCardRight
          fromUserId={st.from_user_id}
          fromName={st.from_name}
          toUserId={st.to_user_id}
          toName={st.to_name}
          amountMinor={st.amount_minor}
          notInvolved={notInvolved}
          groupCurrency={groupCurrency}
          currentUserId={currentUserId}
          memberNames={memberNames}
          resolveAvatarUser={resolveAvatarUser}
        />
      </div>
    </article>
  );
});

export const SettlementLine = memo(function SettlementLine({
  cp,
  isLatest,
  currentUserId,
  memberNames,
  groupCurrency,
  onOpenSettlement,
}: {
  cp: UserCheckpointDTO;
  isLatest: boolean;
  currentUserId: string;
  memberNames: Record<string, string>;
  groupCurrency: string;
  onOpenSettlement: (checkpointId: string) => void;
}) {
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
        <span className="settlement-pill-chevron" aria-hidden="true">
          {' '}
          ›
        </span>
      </button>
      <div className="settlement-divider" aria-hidden="true" />
    </div>
  );
});
