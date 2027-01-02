import { memo, type MouseEvent } from 'react';
import type {
  OpenExpenseSummaryDTO,
  RefundDTO,
  SettledItemDTO,
  SettledRefundDTO,
} from '../../api/client';
import { resolveItemIcon } from '../../lib/categories';
import { formatShortDate } from '../../lib/dates';
import { formatRefundTitle, splitExpenseDisplay } from '../../lib/expenseLabel';
import {
  isDeemphasizedSettledPersonalItem,
  isPersonalOpenExpense,
  isPersonalSettledItem,
} from '../../lib/ledgerCard';
import { formatForeignBadge, formatMinor, formatSignedMinor } from '../../lib/money';
import { DateBadge } from '../ui/DateBadge';
import { EmojiReactions } from '../ui/EmojiReactions';
import {
  ExpenseCardRight,
  RefundCardRight,
  type LedgerCardSummaryContext,
} from './LedgerCardRight';
import { refundModeCaption } from './ledgerFeedHelpers';

export interface LedgerEntryCardContext extends LedgerCardSummaryContext {
  groupCategoryIcons?: Record<string, string>;
  isChronological: boolean;
  zeroStr: string;
  selectionMode: boolean;
  selectedIds: ReadonlySet<string>;
  offline: boolean;
  confirmingRefundIds: ReadonlySet<string>;
  onToggleSelectExpense: (expenseId: string) => void;
  onOpenExpense: (expenseId: string) => void;
  onToggleReaction: (expenseId: string, emoji: string, currentlyReacted: boolean) => void;
  onConfirmRefund: (refundId: string) => void;
}

export const OpenExpenseCard = memo(function OpenExpenseCard({
  exp,
  groupCurrency,
  groupCategoryIcons,
  currentUserId,
  memberNames,
  resolveAvatarUser,
  isChronological,
  selectionMode,
  isSelected,
  offline,
  onToggleSelectExpense,
  onOpenExpense,
  onToggleReaction,
}: Omit<
  LedgerEntryCardContext,
  'selectedIds' | 'zeroStr' | 'confirmingRefundIds' | 'onConfirmRefund'
> & {
  exp: OpenExpenseSummaryDTO;
  isSelected: boolean;
}) {
  const notInvolved = exp.caller_involved === false;
  const isPersonalDeemphasized = isPersonalOpenExpense(exp);
  const fxBadge = formatForeignBadge(
    exp.original_amount_minor,
    exp.original_currency,
    exp.amount_minor,
    exp.currency || groupCurrency,
  );
  const checkboxId = `select-open-exp-${exp.id}`;
  const labelPrefixId = `${checkboxId}-prefix`;
  const summaryId = `${checkboxId}-summary`;
  const handleSelectRowClick = (e: MouseEvent<HTMLDivElement>) => {
    if (e.target instanceof Element && e.target.closest('input[type="checkbox"]')) {
      return;
    }
    onToggleSelectExpense(exp.id);
  };
  const cardMain = (
    <div className="card-main card-main-expense">
      <DateBadge date={exp.expense_date} />
      <div className="card-left">
        <div className="card-title-row">
          {(() => {
            const { primary, secondary } = splitExpenseDisplay(exp.payee, exp.description);
            return (
              <span>
                <span aria-hidden="true">
                  {resolveItemIcon(exp.icon, exp.category, groupCategoryIcons)}
                </span>{' '}
                {primary}
                {secondary && (
                  <span className="card-meta" style={{ fontWeight: 500 }}>
                    {' '}
                    · {secondary}
                  </span>
                )}
              </span>
            );
          })()}
          {isChronological && <span className="badge badge-status-open">Open</span>}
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
          {exp.split_mode === 'itemized' && <span className="badge badge-accent">Itemized</span>}
          {exp.split_mode === 'personal' && <span className="badge">Personal</span>}
          {exp.category_breakdown && exp.category_breakdown.length > 1 ? (
            <span
              className="badge badge-category badge-category-mixed"
              title={exp.category_breakdown
                .map(
                  (sl) =>
                    `${sl.category} ${formatMinor(sl.amount_minor, exp.currency || groupCurrency)}`,
                )
                .join(' · ')}
            >
              {exp.category_breakdown
                .map(
                  (sl) => `${resolveItemIcon('', sl.category, groupCategoryIcons)} ${sl.category}`,
                )
                .join(' · ')}
            </span>
          ) : exp.category ? (
            <span className="badge badge-category">{exp.category}</span>
          ) : null}
          {exp.comment_count > 0 &&
            (() => {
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
      <ExpenseCardRight
        paidByUserId={exp.paid_by_user_id}
        paidByName={exp.paid_by_name}
        totalMinor={exp.amount_minor}
        userNetMinor={exp.user_net_minor}
        notInvolved={notInvolved}
        groupCurrency={groupCurrency}
        currentUserId={currentUserId}
        memberNames={memberNames}
        resolveAvatarUser={resolveAvatarUser}
      />
    </div>
  );
  return (
    <article
      data-expense-id={exp.id}
      className={`ledger-card${notInvolved ? ' ledger-card-non-participant' : ''}${isPersonalDeemphasized ? ' ledger-card-personal' : ''}${selectionMode ? ' ledger-card-selectable' : ''}${isSelected ? ' ledger-card-selected' : ''}`}
    >
      {selectionMode ? (
        <div className="ledger-card-select-row" onClick={handleSelectRowClick}>
          <span className="ledger-card-checkbox-wrap">
            <input
              id={checkboxId}
              type="checkbox"
              className="ledger-card-checkbox"
              checked={isSelected}
              aria-labelledby={`${labelPrefixId} ${summaryId}`}
              onChange={() => onToggleSelectExpense(exp.id)}
            />
            <span id={labelPrefixId} className="visually-hidden">
              Select{' '}
            </span>
          </span>
          <div id={summaryId} className="card-click card-click-static">
            {cardMain}
          </div>
        </div>
      ) : (
        <button type="button" className="card-click" onClick={() => onOpenExpense(exp.id)}>
          {cardMain}
        </button>
      )}

      {!selectionMode && exp.reactions.length > 0 && (
        <div className="card-footer">
          <EmojiReactions
            reactions={exp.reactions}
            compact
            disabled={offline}
            onToggle={(emoji, reacted) => onToggleReaction(exp.id, emoji, reacted)}
          />
        </div>
      )}
    </article>
  );
});

export const OpenRefundCard = memo(function OpenRefundCard({
  refund: ref,
  groupCurrency,
  currentUserId,
  memberNames,
  resolveAvatarUser,
  isChronological,
  zeroStr,
  offline,
  confirmingRefundIds,
  onOpenExpense,
  onConfirmRefund,
}: LedgerCardSummaryContext & {
  refund: RefundDTO;
  isChronological: boolean;
  zeroStr: string;
  offline: boolean;
  confirmingRefundIds: ReadonlySet<string>;
  onOpenExpense: (expenseId: string) => void;
  onConfirmRefund: (refundId: string) => void;
}) {
  const isPending = ref.status === 'pending';
  const notInvolved = ref.caller_involved === false;
  const creditEntries = Object.entries(ref.credited_by_user)
    .filter(([, c]) => c > 0)
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([uid, c]) => `${memberNames[uid] ?? uid} ${formatMinor(c, groupCurrency)}`);

  return (
    <article
      className={`ledger-card ledger-card-refund ${
        isPending ? 'ledger-card-refund-pending' : 'ledger-card-refund-confirmed'
      }${notInvolved ? ' ledger-card-non-participant' : ''}`}
    >
      <button type="button" className="card-click" onClick={() => onOpenExpense(ref.expense_id)}>
        <div className="card-main card-main-expense">
          <DateBadge date={ref.refund_date} />
          <div className="card-left">
            <div className="card-title-row">
              <span>
                <span aria-hidden="true">↩</span>{' '}
                {formatRefundTitle(ref.description, ref.expense_description)}
              </span>
              {isChronological && <span className="badge badge-status-open">Open</span>}
              <span className={`badge ${isPending ? 'badge-warn' : 'badge-ok'}`}>
                {isPending ? 'Pending credit' : 'Linked refund'}
              </span>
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
          <RefundCardRight
            receivedByUserId={ref.received_by_user_id}
            receivedByName={ref.received_by_name}
            amountMinor={ref.amount_minor}
            userNetMinor={ref.user_net_minor}
            isPending={isPending}
            notInvolved={notInvolved}
            groupCurrency={groupCurrency}
            currentUserId={currentUserId}
            memberNames={memberNames}
            resolveAvatarUser={resolveAvatarUser}
          />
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
            disabled={offline || confirmingRefundIds.has(ref.id)}
            title={offline ? 'Requires an internet connection' : undefined}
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
});

export const SettledItemCard = memo(function SettledItemCard({
  item,
  groupCurrency,
  groupCategoryIcons,
  currentUserId,
  memberNames,
  resolveAvatarUser,
  isChronological,
  selectionMode,
  isSelected,
  onToggleSelectExpense,
  onOpenExpense,
}: LedgerCardSummaryContext & {
  item: SettledItemDTO;
  groupCategoryIcons?: Record<string, string>;
  isChronological: boolean;
  selectionMode: boolean;
  isSelected: boolean;
  onToggleSelectExpense: (expenseId: string) => void;
  onOpenExpense: (expenseId: string) => void;
}) {
  const hasAdj = item.adjusted_delta_minor !== 0;
  const notInvolved = item.caller_involved === false;
  const isPersonal = isPersonalSettledItem(item);
  const isPersonalDeemphasized = isDeemphasizedSettledPersonalItem(item);
  const checkboxId = `select-settled-exp-${item.snapshot_id}`;
  const labelPrefixId = `${checkboxId}-prefix`;
  const summaryId = `${checkboxId}-summary`;
  const handleSelectRowClick = (e: MouseEvent<HTMLDivElement>) => {
    if (e.target instanceof Element && e.target.closest('input[type="checkbox"]')) {
      return;
    }
    onToggleSelectExpense(item.expense_id);
  };
  const cardMain = (
    <div className="card-main card-main-expense">
      <DateBadge date={item.expense_date} />
      <div className="card-left">
        <div className="card-title-row">
          {(() => {
            const { primary, secondary } = splitExpenseDisplay(item.payee, item.description);
            return (
              <span>
                <span aria-hidden="true">
                  {resolveItemIcon(item.icon, item.category, groupCategoryIcons)}
                </span>{' '}
                {primary}
                {secondary && (
                  <span className="card-meta" style={{ fontWeight: 500 }}>
                    {' '}
                    · {secondary}
                  </span>
                )}
              </span>
            );
          })()}
          {isChronological && (
            <span
              className="badge badge-status-settled"
              title={
                item.settled_date ? `Settled ${formatShortDate(item.settled_date)}` : undefined
              }
            >
              Settled
            </span>
          )}
          {isPersonal && <span className="badge">Personal</span>}
          {item.category_breakdown && item.category_breakdown.length > 1 ? (
            <span
              className="badge badge-category badge-category-mixed"
              title={item.category_breakdown
                .map((sl) => `${sl.category} ${formatMinor(sl.amount_minor, groupCurrency)}`)
                .join(' · ')}
            >
              {item.category_breakdown
                .map(
                  (sl) => `${resolveItemIcon('', sl.category, groupCategoryIcons)} ${sl.category}`,
                )
                .join(' · ')}
            </span>
          ) : item.category ? (
            <span className="badge badge-category">{item.category}</span>
          ) : null}
          {item.removed_above_line ? (
            <span className="badge badge-danger">Removed above line</span>
          ) : hasAdj ? (
            <span className="badge badge-warn">
              Adjusted {formatSignedMinor(item.adjusted_delta_minor, groupCurrency)} above line
            </span>
          ) : null}
        </div>
      </div>
      <ExpenseCardRight
        paidByUserId={item.paid_by_user_id}
        paidByName={item.paid_by_name}
        totalMinor={item.total_minor}
        userNetMinor={item.user_net_minor}
        notInvolved={notInvolved}
        groupCurrency={groupCurrency}
        currentUserId={currentUserId}
        memberNames={memberNames}
        resolveAvatarUser={resolveAvatarUser}
      />
    </div>
  );
  return (
    <article
      data-expense-id={item.expense_id}
      className={`ledger-card ledger-card-settled${notInvolved ? ' ledger-card-non-participant' : ''}${isPersonalDeemphasized ? ' ledger-card-personal' : ''}${selectionMode ? ' ledger-card-selectable' : ''}${isSelected ? ' ledger-card-selected' : ''}`}
    >
      {selectionMode ? (
        <div className="ledger-card-select-row" onClick={handleSelectRowClick}>
          <span className="ledger-card-checkbox-wrap">
            <input
              id={checkboxId}
              type="checkbox"
              className="ledger-card-checkbox"
              checked={isSelected}
              aria-labelledby={`${labelPrefixId} ${summaryId}`}
              onChange={() => onToggleSelectExpense(item.expense_id)}
            />
            <span id={labelPrefixId} className="visually-hidden">
              Select settled{' '}
            </span>
          </span>
          <div id={summaryId} className="card-click card-click-static">
            {cardMain}
          </div>
        </div>
      ) : (
        <button type="button" className="card-click" onClick={() => onOpenExpense(item.expense_id)}>
          {cardMain}
        </button>
      )}
    </article>
  );
});

export const SettledRefundCard = memo(function SettledRefundCard({
  refund: sr,
  groupCurrency,
  currentUserId,
  memberNames,
  resolveAvatarUser,
  isChronological,
  onOpenExpense,
}: LedgerCardSummaryContext & {
  refund: SettledRefundDTO;
  isChronological: boolean;
  onOpenExpense: (expenseId: string) => void;
}) {
  const notInvolved = sr.caller_involved === false;
  const settledMeta = notInvolved
    ? `Settled by participants${sr.settled_date ? ` (${formatShortDate(sr.settled_date)})` : ''}`
    : sr.settled_date
      ? `Settled ${formatShortDate(sr.settled_date)}`
      : '';
  return (
    <article
      className={`ledger-card ledger-card-settled${notInvolved ? ' ledger-card-non-participant' : ''}`}
    >
      <button type="button" className="card-click" onClick={() => onOpenExpense(sr.expense_id)}>
        <div className="card-main card-main-expense">
          <DateBadge date={sr.refund_date} />
          <div className="card-left">
            <div className="card-title-row">
              <span>
                <span aria-hidden="true">↩</span> {formatRefundTitle(sr.description)}
              </span>
              {isChronological && <span className="badge badge-status-settled">Settled</span>}
              <span className="badge badge-ok">Refund</span>
            </div>
            {settledMeta && <div className="card-meta">{settledMeta}</div>}
          </div>
          <RefundCardRight
            receivedByUserId={sr.received_by_user_id}
            receivedByName={sr.received_by_name}
            amountMinor={sr.amount_minor}
            userNetMinor={sr.user_net_minor}
            isPending={false}
            isSettled
            notInvolved={notInvolved}
            groupCurrency={groupCurrency}
            currentUserId={currentUserId}
            memberNames={memberNames}
            resolveAvatarUser={resolveAvatarUser}
          />
        </div>
      </button>
    </article>
  );
});
