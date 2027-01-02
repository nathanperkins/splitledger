import { Fragment } from 'react';
import type { LedgerResponse } from '../../api/client';
import { formatNum } from '../../lib/money';
import { MonthDivider } from '../ui/DateBadge';
import {
  OpenExpenseCard,
  OpenRefundCard,
  SettledItemCard,
  SettledRefundCard,
  type LedgerEntryCardContext,
} from './LedgerEntryCards';
import {
  AdjustmentCard,
  OpenSettlementCard,
  RecurringSuggestionCard,
  SettledAdjustmentCard,
  SettledSettlementCard,
} from './LedgerSettlementCards';
import { createMonthDividerTracker, type ChronologicalEntry } from './ledgerFeedHelpers';

export function LedgerViewMismatchState({
  isChronological,
  ledgerViewError,
  chronologicalLoading,
  onRetryLedger,
}: {
  isChronological: boolean;
  ledgerViewError: string;
  chronologicalLoading: boolean;
  onRetryLedger?: () => void;
}) {
  return (
    <div className="stack-md" data-ledger-view={isChronological ? 'chronological' : 'grouped'}>
      {ledgerViewError && !chronologicalLoading ? (
        <div className="empty-cycle stack-sm" role="alert">
          <div>Failed to load {isChronological ? 'chronological' : 'cycle-grouped'} ledger.</div>
          {onRetryLedger && (
            <div>
              <button type="button" className="btn btn-sm" onClick={onRetryLedger}>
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
  );
}

interface ChronologicalLedgerViewProps {
  ledger: LedgerResponse;
  chronologicalTimeline: ChronologicalEntry[];
  chronologicalLoading: boolean;
  chronologicalLoadingMore: boolean;
  chronologicalLoadMoreError: string;
  onLoadMoreChronological?: () => void;
  hasFilter: boolean;
  cardCtx: LedgerEntryCardContext;
  onOpenRecurring: (ruleId: string, options?: { edit?: boolean }) => void;
}

export function ChronologicalLedgerView({
  ledger,
  chronologicalTimeline,
  chronologicalLoading,
  chronologicalLoadingMore,
  chronologicalLoadMoreError,
  onLoadMoreChronological,
  hasFilter,
  cardCtx,
  onOpenRecurring,
}: ChronologicalLedgerViewProps) {
  const nextMonthDivider = createMonthDividerTracker();
  const maybeMonthDivider = (dateStr: string, includeFirst = false) => {
    const ym = nextMonthDivider(dateStr, includeFirst);
    return ym ? <MonthDivider yearMonth={ym} /> : null;
  };
  const chronologicalLoadedCount = chronologicalTimeline.length;
  const chronologicalTotalCount = ledger.chronological_total_count ?? 0;

  const renderChronologicalEntry = (entry: ChronologicalEntry) => {
    switch (entry.kind) {
      case 'open_adjustment':
        return (
          <AdjustmentCard
            adj={entry.item}
            groupCurrency={cardCtx.groupCurrency}
            groupCategoryIcons={cardCtx.groupCategoryIcons}
            currentUserId={cardCtx.currentUserId}
            memberNames={cardCtx.memberNames}
            resolveAvatarUser={cardCtx.resolveAvatarUser}
            isChronological={cardCtx.isChronological}
            onOpenExpense={cardCtx.onOpenExpense}
          />
        );
      case 'settled_adjustment':
        return (
          <SettledAdjustmentCard
            adj={entry.item}
            groupCurrency={cardCtx.groupCurrency}
            groupCategoryIcons={cardCtx.groupCategoryIcons}
            currentUserId={cardCtx.currentUserId}
            memberNames={cardCtx.memberNames}
            resolveAvatarUser={cardCtx.resolveAvatarUser}
            isChronological={cardCtx.isChronological}
            onOpenExpense={cardCtx.onOpenExpense}
          />
        );
      case 'open_expense':
        return (
          <OpenExpenseCard
            exp={entry.item}
            groupCurrency={cardCtx.groupCurrency}
            groupCategoryIcons={cardCtx.groupCategoryIcons}
            currentUserId={cardCtx.currentUserId}
            memberNames={cardCtx.memberNames}
            resolveAvatarUser={cardCtx.resolveAvatarUser}
            isChronological={cardCtx.isChronological}
            selectionMode={cardCtx.selectionMode}
            isSelected={cardCtx.selectionMode && cardCtx.selectedIds.has(entry.item.id)}
            offline={cardCtx.offline}
            onToggleSelectExpense={cardCtx.onToggleSelectExpense}
            onOpenExpense={cardCtx.onOpenExpense}
            onToggleReaction={cardCtx.onToggleReaction}
          />
        );
      case 'settled_expense':
        return (
          <SettledItemCard
            item={entry.item}
            groupCurrency={cardCtx.groupCurrency}
            groupCategoryIcons={cardCtx.groupCategoryIcons}
            currentUserId={cardCtx.currentUserId}
            memberNames={cardCtx.memberNames}
            resolveAvatarUser={cardCtx.resolveAvatarUser}
            isChronological={cardCtx.isChronological}
            selectionMode={cardCtx.selectionMode}
            isSelected={cardCtx.selectionMode && cardCtx.selectedIds.has(entry.item.expense_id)}
            onToggleSelectExpense={cardCtx.onToggleSelectExpense}
            onOpenExpense={cardCtx.onOpenExpense}
          />
        );
      case 'open_refund':
        return (
          <OpenRefundCard
            refund={entry.item}
            groupCurrency={cardCtx.groupCurrency}
            currentUserId={cardCtx.currentUserId}
            memberNames={cardCtx.memberNames}
            resolveAvatarUser={cardCtx.resolveAvatarUser}
            isChronological={cardCtx.isChronological}
            zeroStr={cardCtx.zeroStr}
            offline={cardCtx.offline}
            confirmingRefundIds={cardCtx.confirmingRefundIds}
            onOpenExpense={cardCtx.onOpenExpense}
            onConfirmRefund={cardCtx.onConfirmRefund}
          />
        );
      case 'settled_refund':
        return (
          <SettledRefundCard
            refund={entry.item}
            groupCurrency={cardCtx.groupCurrency}
            currentUserId={cardCtx.currentUserId}
            memberNames={cardCtx.memberNames}
            resolveAvatarUser={cardCtx.resolveAvatarUser}
            isChronological={cardCtx.isChronological}
            onOpenExpense={cardCtx.onOpenExpense}
          />
        );
      case 'open_settlement':
        return (
          <OpenSettlementCard
            settlement={entry.item}
            groupCurrency={cardCtx.groupCurrency}
            currentUserId={cardCtx.currentUserId}
            memberNames={cardCtx.memberNames}
            resolveAvatarUser={cardCtx.resolveAvatarUser}
            isChronological={cardCtx.isChronological}
            zeroStr={cardCtx.zeroStr}
          />
        );
      case 'settled_settlement':
        return (
          <SettledSettlementCard
            settlement={entry.item}
            groupCurrency={cardCtx.groupCurrency}
            currentUserId={cardCtx.currentUserId}
            memberNames={cardCtx.memberNames}
            resolveAvatarUser={cardCtx.resolveAvatarUser}
            isChronological={cardCtx.isChronological}
          />
        );
    }
  };

  return (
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
                currency={cardCtx.groupCurrency}
                categoryIcons={cardCtx.groupCategoryIcons}
                payerUser={cardCtx.resolveAvatarUser(rule.paid_by_user_id, rule.paid_by_name)}
                payerName={
                  rule.paid_by_user_id === cardCtx.currentUserId
                    ? 'You'
                    : rule.paid_by_name || cardCtx.memberNames[rule.paid_by_user_id] || 'Someone'
                }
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
            disabled={cardCtx.offline || chronologicalLoadingMore || chronologicalLoading}
            title={cardCtx.offline ? 'Requires an internet connection' : undefined}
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
  );
}
