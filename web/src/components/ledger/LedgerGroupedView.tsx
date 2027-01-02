import { Fragment } from 'react';
import type { LedgerResponse, UserCheckpointDTO } from '../../api/client';
import { formatShortDate } from '../../lib/dates';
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
  SettlementLine,
} from './LedgerSettlementCards';
import {
  createMonthDividerTracker,
  type GroupedSettledHistory,
  type OpenTimelineEntry,
} from './ledgerFeedHelpers';

interface GroupedLedgerViewProps {
  ledger: LedgerResponse;
  latestCP: UserCheckpointDTO | null | undefined;
  showOpenSection: boolean;
  hasOpenItems: boolean;
  hasFilter: boolean;
  hasSettledHistory: boolean;
  showSettled: boolean;
  settledLoading: boolean;
  settledLoadingMore: boolean;
  settledLoadMoreError: string;
  showMoreLabel: string;
  hideSettledLabel: string;
  currentCycleOpenTimeline: OpenTimelineEntry[];
  backdatedOpenTimeline: OpenTimelineEntry[];
  settledHistory: GroupedSettledHistory;
  cardCtx: LedgerEntryCardContext;
  onToggleSettled: () => void;
  onLoadMoreSettled?: () => void;
  onOpenSettlement: (checkpointId: string) => void;
  onOpenRecurring: (ruleId: string, options?: { edit?: boolean }) => void;
}

export function GroupedLedgerView({
  ledger,
  latestCP,
  showOpenSection,
  hasOpenItems,
  hasFilter,
  hasSettledHistory,
  showSettled,
  settledLoading,
  settledLoadingMore,
  settledLoadMoreError,
  showMoreLabel,
  hideSettledLabel,
  currentCycleOpenTimeline,
  backdatedOpenTimeline,
  settledHistory,
  cardCtx,
  onToggleSettled,
  onLoadMoreSettled,
  onOpenSettlement,
  onOpenRecurring,
}: GroupedLedgerViewProps) {
  const nextMonthDivider = createMonthDividerTracker();
  const maybeMonthDivider = (dateStr: string, includeFirst = false) => {
    const ym = nextMonthDivider(dateStr, includeFirst);
    return ym ? <MonthDivider yearMonth={ym} /> : null;
  };
  const backdatedLabel = latestCP?.settled_date
    ? `Backdated · before ${formatShortDate(latestCP.settled_date)}`
    : 'Backdated';
  const {
    checkpointGroups,
    partialSettledCycle,
    orphanAdjustments,
    orphanTimeline,
    hasOrphanSettled,
  } = settledHistory;

  const renderOpenEntry = (entry: OpenTimelineEntry) =>
    entry.kind === 'expense' ? (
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
    ) : (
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

  return (
    <>
      {showOpenSection && (
        <>
          <div className="section-label">
            <span>Open · Above {latestCP ? 'Your Settlement Line' : 'First Settlement'}</span>
          </div>

          {hasOpenItems ? (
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
              {ledger.open_adjustments.map((adj) => (
                <AdjustmentCard
                  key={adj.id}
                  adj={adj}
                  groupCurrency={cardCtx.groupCurrency}
                  groupCategoryIcons={cardCtx.groupCategoryIcons}
                  currentUserId={cardCtx.currentUserId}
                  memberNames={cardCtx.memberNames}
                  resolveAvatarUser={cardCtx.resolveAvatarUser}
                  isChronological={cardCtx.isChronological}
                  onOpenExpense={cardCtx.onOpenExpense}
                />
              ))}
              {currentCycleOpenTimeline.map((entry) => (
                <Fragment key={`${entry.kind}:${entry.item.id}`}>
                  {maybeMonthDivider(entry.date)}
                  {renderOpenEntry(entry)}
                </Fragment>
              ))}
              {ledger.open_settlements.map((st) => (
                <OpenSettlementCard
                  key={st.id}
                  settlement={st}
                  groupCurrency={cardCtx.groupCurrency}
                  currentUserId={cardCtx.currentUserId}
                  memberNames={cardCtx.memberNames}
                  resolveAvatarUser={cardCtx.resolveAvatarUser}
                  isChronological={cardCtx.isChronological}
                  zeroStr={cardCtx.zeroStr}
                />
              ))}
              {backdatedOpenTimeline.length > 0 && (
                <>
                  <div className="backdated-divider" role="separator" aria-label={backdatedLabel}>
                    <span className="backdated-divider-line" aria-hidden="true" />
                    <span className="backdated-divider-label">{backdatedLabel}</span>
                    <span className="backdated-divider-line" aria-hidden="true" />
                  </div>
                  {backdatedOpenTimeline.map((entry) => (
                    <Fragment key={`${entry.kind}:${entry.item.id}`}>
                      {renderOpenEntry(entry)}
                    </Fragment>
                  ))}
                </>
              )}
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

      {latestCP && (
        <SettlementLine
          cp={latestCP}
          isLatest
          currentUserId={cardCtx.currentUserId}
          memberNames={cardCtx.memberNames}
          groupCurrency={cardCtx.groupCurrency}
          onOpenSettlement={onOpenSettlement}
        />
      )}

      {hasSettledHistory && (
        <>
          <div className="settled-toggle-wrap">
            <button
              type="button"
              className="btn btn-sm"
              aria-expanded={showSettled}
              disabled={cardCtx.offline && !showSettled}
              title={
                cardCtx.offline && !showSettled ? 'Requires an internet connection' : undefined
              }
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
              {settledLoading && checkpointGroups.length === 0 && !hasOrphanSettled ? (
                <div className="empty-cycle" role="status">
                  Loading settled items…
                </div>
              ) : checkpointGroups.length > 0 || hasOrphanSettled ? (
                <>
                  {checkpointGroups.map(
                    ({ cp, index, closingSettlement, adjustments, timeline }) => {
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
                          {index > 0 && (
                            <SettlementLine
                              cp={cp}
                              isLatest={false}
                              currentUserId={cardCtx.currentUserId}
                              memberNames={cardCtx.memberNames}
                              groupCurrency={cardCtx.groupCurrency}
                              onOpenSettlement={onOpenSettlement}
                            />
                          )}
                          {closingSettlement && (
                            <>
                              {maybeMonthDivider(closingSettlement.settled_date)}
                              <SettledSettlementCard
                                settlement={closingSettlement}
                                groupCurrency={cardCtx.groupCurrency}
                                currentUserId={cardCtx.currentUserId}
                                memberNames={cardCtx.memberNames}
                                resolveAvatarUser={cardCtx.resolveAvatarUser}
                                isChronological={cardCtx.isChronological}
                              />
                            </>
                          )}
                          {adjustments.map((adj) => (
                            <Fragment key={adj.id}>
                              {maybeMonthDivider(adj.settled_date || adj.created_at)}
                              <SettledAdjustmentCard
                                adj={adj}
                                groupCurrency={cardCtx.groupCurrency}
                                groupCategoryIcons={cardCtx.groupCategoryIcons}
                                currentUserId={cardCtx.currentUserId}
                                memberNames={cardCtx.memberNames}
                                resolveAvatarUser={cardCtx.resolveAvatarUser}
                                isChronological={cardCtx.isChronological}
                                onOpenExpense={cardCtx.onOpenExpense}
                              />
                            </Fragment>
                          ))}
                          {timeline.map((entry) => (
                            <Fragment key={`${entry.kind}:${entry.id}`}>
                              {maybeMonthDivider(entry.date)}
                              {entry.kind === 'expense' ? (
                                <SettledItemCard
                                  item={entry.item}
                                  groupCurrency={cardCtx.groupCurrency}
                                  groupCategoryIcons={cardCtx.groupCategoryIcons}
                                  currentUserId={cardCtx.currentUserId}
                                  memberNames={cardCtx.memberNames}
                                  resolveAvatarUser={cardCtx.resolveAvatarUser}
                                  isChronological={cardCtx.isChronological}
                                  selectionMode={cardCtx.selectionMode}
                                  isSelected={
                                    cardCtx.selectionMode &&
                                    cardCtx.selectedIds.has(entry.item.expense_id)
                                  }
                                  onToggleSelectExpense={cardCtx.onToggleSelectExpense}
                                  onOpenExpense={cardCtx.onOpenExpense}
                                />
                              ) : entry.kind === 'refund' ? (
                                <SettledRefundCard
                                  refund={entry.item}
                                  groupCurrency={cardCtx.groupCurrency}
                                  currentUserId={cardCtx.currentUserId}
                                  memberNames={cardCtx.memberNames}
                                  resolveAvatarUser={cardCtx.resolveAvatarUser}
                                  isChronological={cardCtx.isChronological}
                                  onOpenExpense={cardCtx.onOpenExpense}
                                />
                              ) : (
                                <SettledSettlementCard
                                  settlement={entry.item}
                                  groupCurrency={cardCtx.groupCurrency}
                                  currentUserId={cardCtx.currentUserId}
                                  memberNames={cardCtx.memberNames}
                                  resolveAvatarUser={cardCtx.resolveAvatarUser}
                                  isChronological={cardCtx.isChronological}
                                />
                              )}
                            </Fragment>
                          ))}
                        </div>
                      );
                    },
                  )}
                  {hasOrphanSettled && (
                    <div className="settled-cycle-group" data-cycle-label="other">
                      <h3 className="settled-fallback-heading">
                        {ledger.checkpoints.length > 0
                          ? 'Other settled history'
                          : 'Settled by other members'}
                      </h3>
                      {orphanAdjustments.map((adj) => (
                        <SettledAdjustmentCard
                          key={adj.id}
                          adj={adj}
                          groupCurrency={cardCtx.groupCurrency}
                          groupCategoryIcons={cardCtx.groupCategoryIcons}
                          currentUserId={cardCtx.currentUserId}
                          memberNames={cardCtx.memberNames}
                          resolveAvatarUser={cardCtx.resolveAvatarUser}
                          isChronological={cardCtx.isChronological}
                          onOpenExpense={cardCtx.onOpenExpense}
                        />
                      ))}
                      {orphanTimeline.map((entry) => (
                        <Fragment key={`${entry.kind}:${entry.id}`}>
                          {maybeMonthDivider(entry.date)}
                          {entry.kind === 'expense' ? (
                            <SettledItemCard
                              item={entry.item}
                              groupCurrency={cardCtx.groupCurrency}
                              groupCategoryIcons={cardCtx.groupCategoryIcons}
                              currentUserId={cardCtx.currentUserId}
                              memberNames={cardCtx.memberNames}
                              resolveAvatarUser={cardCtx.resolveAvatarUser}
                              isChronological={cardCtx.isChronological}
                              selectionMode={cardCtx.selectionMode}
                              isSelected={
                                cardCtx.selectionMode &&
                                cardCtx.selectedIds.has(entry.item.expense_id)
                              }
                              onToggleSelectExpense={cardCtx.onToggleSelectExpense}
                              onOpenExpense={cardCtx.onOpenExpense}
                            />
                          ) : entry.kind === 'refund' ? (
                            <SettledRefundCard
                              refund={entry.item}
                              groupCurrency={cardCtx.groupCurrency}
                              currentUserId={cardCtx.currentUserId}
                              memberNames={cardCtx.memberNames}
                              resolveAvatarUser={cardCtx.resolveAvatarUser}
                              isChronological={cardCtx.isChronological}
                              onOpenExpense={cardCtx.onOpenExpense}
                            />
                          ) : (
                            <SettledSettlementCard
                              settlement={entry.item}
                              groupCurrency={cardCtx.groupCurrency}
                              currentUserId={cardCtx.currentUserId}
                              memberNames={cardCtx.memberNames}
                              resolveAvatarUser={cardCtx.resolveAvatarUser}
                              isChronological={cardCtx.isChronological}
                            />
                          )}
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
              {!settledLoading && ledger.settled_has_more && onLoadMoreSettled && (
                <div className="settled-load-more-wrap">
                  {settledLoadMoreError && (
                    <div className="alert alert-danger" role="alert">
                      {settledLoadMoreError}
                    </div>
                  )}
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={cardCtx.offline || settledLoadingMore || settledLoading}
                    title={cardCtx.offline ? 'Requires an internet connection' : undefined}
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
  );
}
