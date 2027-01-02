import { type ReactNode, type RefObject, useId, useState } from 'react';
import type { SpendingItemDTO, SpendingSummaryDTO } from '../../api/client';
import { resolveItemIcon } from '../../lib/categories';
import { formatDateWithYear } from '../../lib/dates';
import { formatRefundTitle, splitExpenseDisplay } from '../../lib/expenseLabel';
import { formatForeignBadge, formatMinor } from '../../lib/money';
import {
  type SpendingPeriod,
  formatSpendingItemsCount,
  isDateOutsidePeriod,
  paginateSpendingItems,
} from '../../lib/spending';
import { DateBadge } from '../ui/DateBadge';
import { SpendingPaginationNav } from './SpendingPaginationNav';

interface SpendingMatchingItemRowProps {
  item: SpendingItemDTO;
  isAllTime?: boolean;
  groupCurrency: string;
  groupCategoryIcons?: Record<string, string>;
  currentUserId?: string;
  isMyShare: boolean;
  period: SpendingPeriod;
  summary: SpendingSummaryDTO | null;
  onOpenExpense: (expenseId: string) => void;
}

export function SpendingMatchingItemRow({
  item,
  isAllTime = false,
  groupCurrency,
  groupCategoryIcons,
  currentUserId,
  isMyShare,
  period,
  summary,
  onOpenExpense,
}: SpendingMatchingItemRowProps) {
  const itemCurrency = item.currency || groupCurrency;
  const isRefund = item.kind === 'refund';
  const isConfirmedRefund = isRefund && item.refund_status === 'confirmed';
  const isPendingRefund = isRefund && item.refund_status === 'pending';

  const actorLabel = isRefund
    ? item.paid_by_user_id && item.paid_by_user_id === currentUserId
      ? 'Received by you'
      : `Received by ${item.paid_by_name || 'Someone'}`
    : item.paid_by_user_id && item.paid_by_user_id === currentUserId
      ? 'Paid by you'
      : `Paid by ${item.paid_by_name || 'Someone'}`;

  const fxBadge = !isRefund
    ? formatForeignBadge(
        item.original_amount_minor,
        item.original_currency,
        item.total_amount_minor ?? item.amount_minor,
        itemCurrency,
      )
    : null;

  const parentOutsidePeriod =
    !isAllTime &&
    isRefund &&
    isDateOutsidePeriod(item.parent_date, period, summary?.from_date, summary?.to_date);
  const hasExpenseConfirmedRefund = !isRefund && (item.confirmed_refunds_minor ?? 0) > 0;
  const hasExpensePendingRefund = !isRefund && (item.pending_refunds_minor ?? 0) > 0;
  const hasTotalDiff =
    isMyShare &&
    item.total_amount_minor !== undefined &&
    item.total_amount_minor !== item.amount_minor;

  return (
    <article
      className={`ledger-card spending-match-card${
        isConfirmedRefund
          ? ' ledger-card-refund-confirmed'
          : isPendingRefund
            ? ' ledger-card-refund-pending'
            : ''
      }`}
    >
      <button type="button" className="card-click" onClick={() => onOpenExpense(item.expense_id)}>
        <div className="card-main card-main-expense">
          <DateBadge date={item.date} />
          <div className="card-left">
            <div className="card-title-row">
              {isRefund ? (
                <span>
                  <span aria-hidden="true">↩</span>{' '}
                  {formatRefundTitle(item.description, item.parent_description)}
                </span>
              ) : (
                (() => {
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
                })()
              )}
              {isConfirmedRefund && <span className="badge badge-ok">Confirmed refund</span>}
              {isPendingRefund && <span className="badge badge-warn">Pending return</span>}
              {isRefund && item.parent_deleted && (
                <span className="badge badge-danger">Parent deleted</span>
              )}
              {fxBadge && (
                <span
                  className="badge badge-fx tabular"
                  title={
                    item.fx_rate
                      ? `Rate: 1 ${item.original_currency} = ${item.fx_rate} ${itemCurrency}`
                      : undefined
                  }
                >
                  {fxBadge}
                </span>
              )}
              {item.category_breakdown && item.category_breakdown.length > 1 ? (
                <span
                  className="badge badge-category badge-category-mixed tabular"
                  title={item.category_breakdown
                    .map((sl) => `${sl.category} ${formatMinor(sl.amount_minor, itemCurrency)}`)
                    .join(' · ')}
                >
                  {item.category_breakdown
                    .map(
                      (sl) =>
                        `${resolveItemIcon('', sl.category, groupCategoryIcons)} ${sl.category} ${formatMinor(sl.amount_minor, itemCurrency)}`,
                    )
                    .join(' · ')}
                </span>
              ) : item.category ? (
                <span className="badge badge-category">{item.category}</span>
              ) : null}
            </div>

            <div className="card-meta spending-match-meta">
              <span>{actorLabel}</span>
              {hasTotalDiff && (
                <>
                  {' · '}
                  <span className="tabular">
                    {isRefund ? 'Your credit' : 'Your share'} of{' '}
                    {formatMinor(item.total_amount_minor!, itemCurrency)}
                  </span>
                </>
              )}
              {isRefund && item.parent_description && (
                <>
                  {' · '}
                  <span>
                    Linked to {item.parent_description}
                    {parentOutsidePeriod && item.parent_date
                      ? ` (${formatDateWithYear(item.parent_date)})`
                      : ''}
                  </span>
                </>
              )}
              {hasExpenseConfirmedRefund && (
                <>
                  {' · '}
                  <span className="tone-pos tabular spending-match-inline-note">
                    -{formatMinor(item.confirmed_refunds_minor ?? 0, itemCurrency)}{' '}
                    {isMyShare ? 'credited' : 'refunded'}
                  </span>
                </>
              )}
              {hasExpensePendingRefund && (
                <>
                  {' · '}
                  <span className="tone-warn tabular spending-match-inline-note">
                    {formatMinor(item.pending_refunds_minor ?? 0, itemCurrency)} pending
                  </span>
                </>
              )}
            </div>

            {item.tags.length > 0 && (
              <div className="spending-match-tags" aria-label="Tags">
                {item.tags.map((tg) => (
                  <span key={tg} className="badge spending-match-tag">
                    #{tg}
                  </span>
                ))}
              </div>
            )}
          </div>

          <div className="card-right card-right-expense">
            {(() => {
              const sliceMinor =
                item.filtered_category_minor && item.filtered_category_minor > 0
                  ? item.filtered_category_minor
                  : null;
              const displayMinor = sliceMinor ?? item.amount_minor;
              return (
                <>
                  <div
                    className={`card-amount tabular${
                      isConfirmedRefund ? ' tone-pos' : isPendingRefund ? ' tone-warn' : ''
                    }`}
                  >
                    {isConfirmedRefund
                      ? `-${formatMinor(displayMinor, itemCurrency)}`
                      : formatMinor(displayMinor, itemCurrency)}
                  </div>
                  {sliceMinor !== null ? (
                    <div className="card-meta tabular">
                      {isPendingRefund
                        ? `Excluded from net · of ${formatMinor(item.amount_minor, itemCurrency)}`
                        : isConfirmedRefund
                          ? `${isMyShare ? 'Credit' : 'Refund'} · of ${formatMinor(item.amount_minor, itemCurrency)}`
                          : `of ${formatMinor(item.amount_minor, itemCurrency)}`}
                    </div>
                  ) : isPendingRefund ? (
                    <div className="card-meta">Excluded from net</div>
                  ) : isConfirmedRefund ? (
                    <div className="card-meta">{isMyShare ? 'Credit' : 'Refund'}</div>
                  ) : null}
                </>
              );
            })()}
          </div>
        </div>
      </button>
    </article>
  );
}

interface SpendingMatchingSectionProps {
  sectionRef: RefObject<HTMLElement | null>;
  activeFilterLabel: string;
  periodLabel: string;
  selectedDay: string;
  activeMerchantKey: string;
  matchingItems: SpendingItemDTO[] | null;
  matchingNetMinor: number;
  groupCurrency: string;
  groupCategoryIcons?: Record<string, string>;
  currentUserId?: string;
  isMyShare: boolean;
  period: SpendingPeriod;
  summary: SpendingSummaryDTO | null;
  loading: boolean;
  merchantItemsLoading: boolean;
  merchantItemsError: string;
  error: string;
  collapsible?: boolean;
  expanded?: boolean;
  onToggleExpanded?: () => void;
  paginationResetKey?: string;
  onClearDay: () => void;
  onClearMerchant: () => void;
  onRetryMerchantItems: () => void;
  onOpenExpense: (expenseId: string) => void;
  layoutControls?: ReactNode;
}

export function SpendingMatchingSection({
  sectionRef,
  activeFilterLabel,
  periodLabel,
  selectedDay,
  activeMerchantKey,
  matchingItems,
  matchingNetMinor,
  groupCurrency,
  groupCategoryIcons,
  currentUserId,
  isMyShare,
  period,
  summary,
  loading,
  merchantItemsLoading,
  merchantItemsError,
  error,
  collapsible = false,
  expanded = true,
  onToggleExpanded,
  paginationResetKey = '',
  onClearDay,
  onClearMerchant,
  onRetryMerchantItems,
  onOpenExpense,
  layoutControls,
}: SpendingMatchingSectionProps) {
  const isExpanded = !collapsible || expanded;
  const bodyId = useId();
  const effectiveResetKey = `${paginationResetKey}|${matchingItems?.length ?? -1}`;
  const [lastResetKey, setLastResetKey] = useState(effectiveResetKey);
  const [page, setPage] = useState(1);

  if (lastResetKey !== effectiveResetKey) {
    setLastResetKey(effectiveResetKey);
    setPage(1);
  }

  const paged = matchingItems ? paginateSpendingItems(matchingItems, page) : null;

  const handlePageChange = (nextPage: number) => {
    setPage(nextPage);
    const el = sectionRef.current;
    if (el && el.getBoundingClientRect().top < 0) {
      const reduced =
        typeof window.matchMedia === 'function' &&
        window.matchMedia('(prefers-reduced-motion: reduce)').matches;
      el.scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: 'start' });
    }
  };

  return (
    <article
      id="spending-matching-section"
      ref={sectionRef}
      className={`card stack-md spending-matching-card${!isExpanded ? ' is-collapsed' : ''}`}
      aria-labelledby="spending-matching-heading"
    >
      <div className="spending-matching-header">
        <div>
          <h3 id="spending-matching-heading" className="history-heading">
            Matching Expenses &amp; Refunds
          </h3>
          <p className="card-meta" style={{ margin: '0.15rem 0 0' }}>
            {activeFilterLabel} · {periodLabel}
          </p>
        </div>
        <div className="spending-slices-actions">
          {selectedDay && (
            <button type="button" className="btn btn-sm" onClick={onClearDay}>
              Clear day
            </button>
          )}
          {activeMerchantKey && (
            <button type="button" className="btn btn-sm" onClick={onClearMerchant}>
              Clear merchant
            </button>
          )}
          <div className="spending-matching-summary mono tabular">
            {matchingItems && (
              <span className="hint">{formatSpendingItemsCount(matchingItems)}</span>
            )}
            <strong>Net {formatMinor(matchingNetMinor, groupCurrency)}</strong>
          </div>
          {collapsible && onToggleExpanded && (
            <button
              type="button"
              className="btn btn-sm spending-matching-toggle"
              aria-expanded={isExpanded}
              aria-controls={isExpanded ? bodyId : undefined}
              onClick={onToggleExpanded}
            >
              {isExpanded ? 'Hide expenses' : 'Show expenses'}
            </button>
          )}
          {layoutControls}
        </div>
      </div>

      {isExpanded && (
        <div id={bodyId} className="stack-md">
          {!matchingItems ? (
            loading || merchantItemsLoading ? (
              <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
                Loading matching expenses…
              </p>
            ) : merchantItemsError && !error ? (
              <div
                className="spending-slices-head"
                style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}
              >
                <p className="muted" role="alert" style={{ margin: 0, fontSize: '0.85rem' }}>
                  {merchantItemsError}
                </p>
                <div className="spending-slices-actions">
                  <button type="button" className="btn btn-sm" onClick={onRetryMerchantItems}>
                    Retry
                  </button>
                </div>
              </div>
            ) : error ? (
              <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
                Unable to load matching expenses for the selected filter.
              </p>
            ) : (
              <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
                No matching expenses available.
              </p>
            )
          ) : matchingItems.length === 0 ? (
            <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
              No expenses or refunds match {activeFilterLabel} in {periodLabel}.
            </p>
          ) : (
            <>
              <div
                className={`feed-list spending-match-list${loading || merchantItemsLoading ? ' is-refreshing' : ''}`}
              >
                {(paged?.items ?? matchingItems).map((item) => (
                  <SpendingMatchingItemRow
                    key={`${item.kind}-${item.id}`}
                    item={item}
                    isAllTime={false}
                    groupCurrency={groupCurrency}
                    groupCategoryIcons={groupCategoryIcons}
                    currentUserId={currentUserId}
                    isMyShare={isMyShare}
                    period={period}
                    summary={summary}
                    onOpenExpense={onOpenExpense}
                  />
                ))}
              </div>
              {paged && (
                <SpendingPaginationNav
                  page={paged.page}
                  totalPages={paged.totalPages}
                  startIndex={paged.startIndex}
                  endIndex={paged.endIndex}
                  totalItems={paged.totalItems}
                  ariaLabel="Matching expenses pagination"
                  onPageChange={handlePageChange}
                />
              )}
            </>
          )}
        </div>
      )}
    </article>
  );
}
