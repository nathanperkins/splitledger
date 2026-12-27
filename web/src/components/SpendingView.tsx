import { useEffect, useRef, useState } from 'react';
import {
  api,
  type SpendingItemDTO,
  type SpendingSummaryDTO,
  type SpendingTrendsDTO,
  type TagSpendingDTO,
} from '../api/client';
import { resolveItemIcon } from '../lib/categories';
import { formatDateWithYear, formatYearMonth, shiftYearMonth } from '../lib/dates';
import { formatRefundTitle, splitExpenseDisplay } from '../lib/expenseLabel';
import { formatForeignBadge, formatMinor } from '../lib/money';
import {
  doesSpendingSummaryMatchFilters,
  formatSpendingItemsCount,
  isDateOutsideMonth,
} from '../lib/spending';
import {
  TREND_WINDOW_OPTIONS,
  type TrendWindowMonths,
  buildTrendBarAriaLabel,
  computeTrendBarScale,
  formatCompactTrendAmount,
  formatTrendDelta,
  parseTrendMonthLabel,
} from '../lib/spendingTrends';
import { DateBadge } from './DateBadge';

interface SpendingViewProps {
  groupId: string | null;
  groupCurrency?: string;
  groupCategoryIcons?: Record<string, string>;
  currentUserId?: string;
  month: string;
  onChangeMonth: (nextMonth: string) => void;
  involvedOnly: boolean;
  onChangeInvolvedOnly: (next: boolean) => void;
  activeCategory: string;
  activeTag: string;
  activeUntagged: boolean;
  onSelectCategory: (category: string) => void;
  onSelectTag: (tag: string) => void;
  onSelectUntagged: (untagged: boolean) => void;
  onClearFilters: () => void;
  onOpenExpense: (expenseId: string) => void;
  summary: SpendingSummaryDTO | null;
  loading: boolean;
  error: string;
  trendMonths: TrendWindowMonths;
  onChangeTrendMonths: (next: TrendWindowMonths) => void;
  trends: SpendingTrendsDTO | null;
  trendsLoading: boolean;
  trendsError: string;
}

export function SpendingView({
  groupId,
  groupCurrency = 'USD',
  groupCategoryIcons,
  currentUserId,
  month,
  onChangeMonth,
  involvedOnly,
  onChangeInvolvedOnly,
  activeCategory,
  activeTag,
  activeUntagged,
  onSelectCategory,
  onSelectTag,
  onSelectUntagged,
  onClearFilters,
  onOpenExpense,
  summary,
  loading,
  error,
  trendMonths,
  onChangeTrendMonths,
  trends,
  trendsLoading,
  trendsError,
}: SpendingViewProps) {
  const [exportingFormat, setExportingFormat] = useState<'csv' | 'json' | null>(null);
  const [exportError, setExportError] = useState('');
  const matchingSectionRef = useRef<HTMLElement | null>(null);
  const pendingScrollToMatchingRef = useRef(false);

  useEffect(() => {
    setExportError('');
  }, [groupId]);

  const handleExport = async (format: 'csv' | 'json') => {
    if (!groupId || exportingFormat !== null) {
      return;
    }
    setExportingFormat(format);
    setExportError('');
    try {
      await api.downloadExport(groupId, format);
    } catch (err) {
      setExportError(
        err instanceof Error
          ? err.message
          : `Failed to export ${format.toUpperCase()}.`,
      );
    } finally {
      setExportingFormat(null);
    }
  };

  const monthLabel = formatYearMonth(month);

  const sortedCategories = summary
    ? [...summary.by_category].sort((a, b) => {
        if (b.net_spend_minor !== a.net_spend_minor) {
          return b.net_spend_minor - a.net_spend_minor;
        }
        return a.category.localeCompare(b.category);
      })
    : [];

  const maxCatNet = Math.max(
    1,
    ...sortedCategories.map((c) => Math.max(0, c.net_spend_minor)),
  );

  const sortedTags = summary
    ? [...summary.by_tag].sort((a, b) => {
        if (b.net_spend_minor !== a.net_spend_minor) {
          return b.net_spend_minor - a.net_spend_minor;
        }
        if (Boolean(a.untagged) !== Boolean(b.untagged)) {
          return a.untagged ? 1 : -1;
        }
        return a.tag.localeCompare(b.tag);
      })
    : [];

  const maxTagNet = Math.max(
    1,
    ...sortedTags.map((t) => Math.max(0, t.net_spend_minor)),
  );

  const hasBreakdownFilter = Boolean(activeCategory || activeTag || activeUntagged);
  const hasActiveFilter = Boolean(activeCategory || activeTag || activeUntagged || involvedOnly);
  const availableCategories = summary?.available_categories ?? [];
  const availableTags = summary?.available_tags ?? [];
  const showUntaggedChip = Boolean(summary?.has_untagged) || activeUntagged;
  const displayedCategories =
    activeCategory &&
    !availableCategories.some(
      (cat) => cat.toLowerCase() === activeCategory.toLowerCase(),
    )
      ? [activeCategory, ...availableCategories]
      : availableCategories;
  const displayedTags =
    !activeUntagged && activeTag && !availableTags.includes(activeTag)
      ? [activeTag, ...availableTags]
      : availableTags;
  const showTagsFilterGroup = displayedTags.length > 0 || showUntaggedChip;
  const realTagCount = sortedTags.filter((t) => !t.untagged).length;
  const hasUntaggedBar = sortedTags.some((t) => t.untagged);
  const tagCountLabel = hasUntaggedBar
    ? realTagCount === 0
      ? 'untagged only'
      : `${realTagCount} ${realTagCount === 1 ? 'tag' : 'tags'} + untagged`
    : `${realTagCount} ${realTagCount === 1 ? 'tag' : 'tags'}`;
  const summaryMatchesFilters = doesSpendingSummaryMatchFilters(
    summary,
    month,
    activeCategory,
    activeTag,
    activeUntagged,
    involvedOnly,
  );
  const matchingItems =
    summaryMatchesFilters && Array.isArray(summary?.items)
      ? summary.items
      : null;
  const isEmptyMonth =
    summary !== null &&
    summaryMatchesFilters &&
    summary.gross_spend_minor === 0 &&
    summary.confirmed_refunds_minor === 0 &&
    summary.pending_refunds_minor === 0;
  const showFilterCard =
    (summary !== null &&
      (displayedCategories.length > 0 ||
        showTagsFilterGroup ||
        hasActiveFilter ||
        !isEmptyMonth)) ||
    hasActiveFilter ||
    Boolean(error) ||
    loading;

  useEffect(() => {
    if (!hasBreakdownFilter || !pendingScrollToMatchingRef.current) {
      return;
    }
    const frame = window.requestAnimationFrame(() => {
      const el = matchingSectionRef.current;
      if (!el) {
        if (summaryMatchesFilters) {
          pendingScrollToMatchingRef.current = false;
        }
        return;
      }
      pendingScrollToMatchingRef.current = false;
      const rect = el.getBoundingClientRect();
      const inView = rect.top >= 0 && rect.top <= window.innerHeight * 0.7;
      if (!inView) {
        const reduced =
          typeof window.matchMedia === 'function' &&
          window.matchMedia('(prefers-reduced-motion: reduce)').matches;
        el.scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: 'start' });
      }
    });
    return () => window.cancelAnimationFrame(frame);
  }, [hasBreakdownFilter, activeCategory, activeTag, activeUntagged, isEmptyMonth, summaryMatchesFilters]);

  const handleBarSelectCategory = (category: string) => {
    const isSelected = activeCategory.toLowerCase() === category.toLowerCase();
    if (!isSelected) {
      pendingScrollToMatchingRef.current = true;
    }
    onSelectCategory(isSelected ? '' : category);
  };

  const handleBarSelectTagItem = (item: TagSpendingDTO) => {
    if (item.untagged) {
      if (!activeUntagged) {
        pendingScrollToMatchingRef.current = true;
      }
      onSelectUntagged(!activeUntagged);
      return;
    }
    const isSelected = !activeUntagged && activeTag === item.tag;
    if (!isSelected) {
      pendingScrollToMatchingRef.current = true;
    }
    onSelectTag(isSelected ? '' : item.tag);
  };

  const activeFilterParts: string[] = [];
  if (activeCategory) {
    activeFilterParts.push(summaryMatchesFilters && summary?.active_category ? summary.active_category : activeCategory);
  }
  if (activeUntagged) {
    activeFilterParts.push('No tag');
  } else if (activeTag) {
    activeFilterParts.push(`#${summaryMatchesFilters && summary?.active_tag ? summary.active_tag : activeTag}`);
  }
  if (involvedOnly) {
    activeFilterParts.push('Involving you');
  }
  const activeFilterLabel = activeFilterParts.join(' · ');

  const renderMatchingItemRow = (item: SpendingItemDTO) => {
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
          item.amount_minor,
          itemCurrency,
        )
      : null;

    const parentOutsideMonth =
      isRefund && isDateOutsideMonth(item.parent_date, month);
    const hasExpenseConfirmedRefund = !isRefund && (item.confirmed_refunds_minor ?? 0) > 0;
    const hasExpensePendingRefund = !isRefund && (item.pending_refunds_minor ?? 0) > 0;

    return (
      <article
        key={`${item.kind}-${item.id}`}
        className={`ledger-card spending-match-card${
          isConfirmedRefund
            ? ' ledger-card-refund-confirmed'
            : isPendingRefund
              ? ' ledger-card-refund-pending'
              : ''
        }`}
      >
        <button
          type="button"
          className="card-click"
          onClick={() => onOpenExpense(item.expense_id)}
        >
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
                    const { primary, secondary } = splitExpenseDisplay(
                      item.payee,
                      item.description,
                    );
                    return (
                      <span>
                        <span aria-hidden="true">
                          {resolveItemIcon(item.icon, item.category, groupCategoryIcons)}
                        </span>{' '}
                        {primary}
                        {secondary && (
                          <span className="card-meta" style={{ fontWeight: 500 }}>
                            {' '}· {secondary}
                          </span>
                        )}
                      </span>
                    );
                  })()
                )}
                {isConfirmedRefund && (
                  <span className="badge badge-ok">Confirmed refund</span>
                )}
                {isPendingRefund && (
                  <span className="badge badge-warn">Pending return</span>
                )}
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
                {isRefund && item.parent_description && (
                  <>
                    {' · '}
                    <span>
                      Linked to {item.parent_description}
                      {parentOutsideMonth && item.parent_date
                        ? ` (${formatDateWithYear(item.parent_date)})`
                        : ''}
                    </span>
                  </>
                )}
                {hasExpenseConfirmedRefund && (
                  <>
                    {' · '}
                    <span className="tone-pos tabular spending-match-inline-note">
                      -{formatMinor(item.confirmed_refunds_minor ?? 0, itemCurrency)} refunded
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
                        isConfirmedRefund
                          ? ' tone-pos'
                          : isPendingRefund
                            ? ' tone-warn'
                            : ''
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
                            ? `Refund · of ${formatMinor(item.amount_minor, itemCurrency)}`
                            : `of ${formatMinor(item.amount_minor, itemCurrency)}`}
                      </div>
                    ) : isPendingRefund ? (
                      <div className="card-meta">Excluded from net</div>
                    ) : isConfirmedRefund ? (
                      <div className="card-meta">Refund</div>
                    ) : null}
                  </>
                );
              })()}
            </div>
          </div>
        </button>
      </article>
    );
  };

  const trendPoints = trends?.points ?? [];
  const trendScale = computeTrendBarScale(trendPoints);
  const trendDelta = trends
    ? formatTrendDelta(
        trends.delta_vs_prior_minor,
        trends.delta_vs_prior_pct,
        groupCurrency,
      )
    : null;
  const trendRangeLabel =
    trendPoints.length >= 2
      ? `${parseTrendMonthLabel(trendPoints[0].month, true).short} – ${parseTrendMonthLabel(
          trendPoints[trendPoints.length - 1].month,
          true,
        ).short}`
      : trendPoints.length === 1
        ? parseTrendMonthLabel(trendPoints[0].month).full
        : '';

  const showTrendsCard =
    Boolean(groupId) && (trendsLoading || Boolean(trendsError) || trends !== null);
  const showSummarySections = Boolean(summary && (summaryMatchesFilters || !error));
  const isStaleSummary = !summaryMatchesFilters && loading;

  return (
    <section className="stack-md" aria-labelledby="spending-heading">
      <div className="card spending-header-card">
        <div className="spending-header-row">
          <div>
            <h2 id="spending-heading" className="spending-title">
              Monthly Net Spending
            </h2>
            <p className="card-meta" style={{ margin: '0.15rem 0 0' }}>
              Gross spend minus confirmed linked refunds by calendar month
            </p>
          </div>

          <div className="spending-header-controls">
            <div className="month-picker" role="group" aria-label="Select month">
              <button
                type="button"
                className="btn btn-sm"
                aria-label="Previous month"
                onClick={() => onChangeMonth(shiftYearMonth(month, -1))}
              >
                ‹
              </button>
              <div className="month-picker-label">
                <strong>{monthLabel}</strong>
                <span className="mono muted">{month}</span>
              </div>
              <button
                type="button"
                className="btn btn-sm"
                aria-label="Next month"
                onClick={() => onChangeMonth(shiftYearMonth(month, 1))}
              >
                ›
              </button>
            </div>

            {groupId && (
              <div className="export-actions" role="group" aria-label="Export group data">
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={exportingFormat !== null}
                  onClick={() => void handleExport('csv')}
                >
                  {exportingFormat === 'csv' ? 'Exporting CSV…' : 'Export CSV'}
                </button>
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={exportingFormat !== null}
                  onClick={() => void handleExport('json')}
                >
                  {exportingFormat === 'json' ? 'Exporting JSON…' : 'Export JSON'}
                </button>
              </div>
            )}
          </div>
        </div>
      </div>

      {exportError && (
        <div className="alert alert-danger" role="alert">
          {exportError}
        </div>
      )}

      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}

      {loading && !summary ? (
        <div className="card">
          <p className="muted" style={{ margin: 0 }}>
            Loading monthly spending…
          </p>
        </div>
      ) : showSummarySections && summary ? (
        <div
          className={`spending-stat-grid spending-stale-region${isStaleSummary ? ' is-loading' : ''}`}
          aria-busy={isStaleSummary ? true : undefined}
        >
          <article className="card spending-stat-card">
            <div className="spending-stat-label">Gross Spend</div>
            <div className="spending-stat-value mono tabular">
              {formatMinor(summary.gross_spend_minor, groupCurrency)}
            </div>
            <div className="spending-stat-sub">
              {involvedOnly ? 'Expenses involving you' : 'Non-deleted expenses'}
            </div>
          </article>

          <article className="card spending-stat-card">
            <div className="spending-stat-label">Confirmed Refunds</div>
            <div className="spending-stat-value mono tabular tone-pos">
              {summary.confirmed_refunds_minor > 0
                ? `-${formatMinor(summary.confirmed_refunds_minor, groupCurrency)}`
                : formatMinor(0, groupCurrency)}
            </div>
            <div className="spending-stat-sub">Subtracted from Net Spend</div>
          </article>

          <article className="card spending-stat-card spending-stat-card-net">
            <div className="spending-stat-label">Net Spend</div>
            <div className="spending-stat-value mono tabular">
              {formatMinor(summary.net_spend_minor, groupCurrency)}
            </div>
            <div className="spending-stat-sub">Gross minus Confirmed</div>
          </article>

          <article className="card spending-stat-card">
            <div className="spending-stat-label">Pending Returns</div>
            <div className="spending-stat-value mono tabular tone-warn">
              {formatMinor(summary.pending_refunds_minor, groupCurrency)}
            </div>
            <div className="spending-stat-sub">Excluded from Net Spend</div>
          </article>
        </div>
      ) : null}

      {showTrendsCard && (
        <article
          className={`card stack-sm spending-trends-card${trendsLoading && trends ? ' is-refreshing' : ''}`}
          aria-labelledby="spending-trends-heading"
          aria-busy={trendsLoading}
        >
          <div className="spending-trends-header">
            <div>
              <h3 id="spending-trends-heading" className="history-heading">
                Spending Trends
              </h3>
              {trendRangeLabel && (
                <p className="spending-trends-range muted">{trendRangeLabel}</p>
              )}
            </div>

            <div
              className="spending-trends-window"
              role="group"
              aria-label="Trend window"
            >
              {TREND_WINDOW_OPTIONS.map((win) => (
                <button
                  key={win}
                  type="button"
                  className="chip spending-trends-window-btn"
                  aria-pressed={trendMonths === win}
                  onClick={() => onChangeTrendMonths(win)}
                >
                  {win}M
                </button>
              ))}
            </div>
          </div>

          {trendsError && (
            <div className="alert alert-danger" role="alert">
              {trendsError}
            </div>
          )}

          {trendsLoading && !trends ? (
            <p className="muted spending-trends-empty">Loading spending trends…</p>
          ) : trends && trendPoints.length > 0 ? (
            <>
              <div className="spending-trends-summary">
                <span className="spending-trends-avg">
                  <span className="muted">{trends.months}-month avg:</span>
                  <strong className="mono tabular">
                    {formatMinor(trends.average_net_spend_minor, groupCurrency)}
                  </strong>
                </span>
                {trendDelta && (
                  <span
                    className={`spending-trends-delta tabular${
                      trendDelta.direction === 'down'
                        ? ' tone-pos'
                        : trendDelta.direction === 'up'
                          ? ' tone-neg'
                          : ' muted'
                    }`}
                  >
                    <span aria-hidden="true">{trendDelta.symbol}</span>{' '}
                    {trendDelta.label}
                  </span>
                )}
              </div>

              {!trendScale.hasAnyValue && (
                <p className="spending-trends-zero-note muted">
                  All months in this {trends.months}-month window have{' '}
                  {formatMinor(0, groupCurrency)} net spend.
                </p>
              )}

              <figure className="spending-trends-figure">
                <figcaption className="visually-hidden">
                  Monthly net spend for the {trends.months}-month window ending in{' '}
                  {monthLabel}. Select any month bar to view its breakdown.
                </figcaption>

                <div
                  className={`spending-trends-chart spending-trends-chart-${trends.months}${
                    trendScale.hasNegative ? ' has-negative' : ''
                  }`}
                  role="group"
                  aria-label={`Monthly net spend bar chart (${trends.months} months)`}
                >
                  {trendPoints.map((pt, idx) => {
                    const geom = trendScale.bars[idx];
                    const isSelected = pt.month === month;
                    const showYear =
                      trends.months === 3 &&
                      (idx === 0 ||
                        pt.month.endsWith('-01') ||
                        (idx === trendPoints.length - 1 &&
                          trendPoints[0]?.month.slice(0, 4) !==
                            pt.month.slice(0, 4)));
                    const labelParts = parseTrendMonthLabel(pt.month, showYear);
                    const compactVal = formatCompactTrendAmount(
                      pt.net_spend_minor,
                      groupCurrency,
                    );
                    const ariaLabel = buildTrendBarAriaLabel(pt, groupCurrency);

                    return (
                      <button
                        key={pt.month}
                        type="button"
                        className={`spending-trend-col${isSelected ? ' is-selected' : ''}${
                          geom.isNegative ? ' is-negative' : ''
                        }${geom.isZero ? ' is-zero' : ''}`}
                        aria-pressed={isSelected}
                        aria-label={ariaLabel}
                        title={ariaLabel}
                        onClick={() => onChangeMonth(pt.month)}
                      >
                        <span
                          className="spending-trend-value mono tabular"
                          aria-hidden="true"
                        >
                          {compactVal}
                        </span>

                        <span className="spending-trend-plot" aria-hidden="true">
                          <span
                            className="spending-trend-pos-zone"
                            style={{ flexGrow: Math.max(0, trendScale.posZonePct) }}
                          >
                            {geom.isPositive && (
                              <span
                                className="spending-trend-bar spending-trend-bar-pos"
                                style={{ blockSize: `${geom.posPct}%` }}
                              />
                            )}
                            {!trendScale.hasNegative && geom.isZero && (
                              <span className="spending-trend-bar spending-trend-bar-zero" />
                            )}
                          </span>

                          {trendScale.hasNegative && (
                            <span
                              className="spending-trend-neg-zone"
                              style={{ flexGrow: Math.max(0, trendScale.negZonePct) }}
                            >
                              {geom.isNegative && (
                                <span
                                  className="spending-trend-bar spending-trend-bar-neg"
                                  style={{ blockSize: `${geom.negPct}%` }}
                                />
                              )}
                              {geom.isZero && (
                                <span className="spending-trend-bar spending-trend-bar-zero-mid" />
                              )}
                            </span>
                          )}
                        </span>

                        <span className="spending-trend-month" aria-hidden="true">
                          <span className="spending-trend-month-full">
                            {labelParts.short}
                          </span>
                          {trends.months === 12 && (
                            <span className="spending-trend-month-compact">
                              {labelParts.initial}
                            </span>
                          )}
                        </span>
                      </button>
                    );
                  })}
                </div>
              </figure>

              <p className="hint" style={{ margin: 0 }}>
                Net spend per month (confirmed refunds subtracted). Click any bar to inspect that month.
              </p>
            </>
          ) : null}
        </article>
      )}

      {showFilterCard && (
        <div className="card spending-filters-card stack-sm">
          <div className="flex-between">
            <span className="spending-filter-heading">Filter Breakdown</span>
            {hasActiveFilter && (
              <button
                type="button"
                className="btn btn-sm"
                onClick={onClearFilters}
              >
                Clear filters
              </button>
            )}
          </div>

          <div className="spending-filter-group">
            <span className="spending-filter-label">Scope</span>
            <div
              className="tag-chips"
              role="group"
              aria-label="Filter spending by involvement"
            >
              <button
                type="button"
                className="chip"
                aria-pressed={!involvedOnly}
                onClick={() => onChangeInvolvedOnly(false)}
              >
                All group spending
              </button>
              <button
                type="button"
                className="chip"
                aria-pressed={involvedOnly}
                onClick={() => onChangeInvolvedOnly(true)}
              >
                Involving me
              </button>
            </div>
          </div>

          {displayedCategories.length > 0 && (
            <div className="spending-filter-group">
              <span className="spending-filter-label">Category</span>
              <div
                className="tag-chips"
                role="group"
                aria-label="Filter spending by category"
              >
                {displayedCategories.map((cat) => {
                  const pressed =
                    activeCategory.toLowerCase() === cat.toLowerCase();
                  return (
                    <button
                      key={cat}
                      type="button"
                      className="chip chip-category"
                      aria-pressed={pressed}
                      onClick={() => onSelectCategory(pressed ? '' : cat)}
                    >
                      {cat}
                    </button>
                  );
                })}
              </div>
            </div>
          )}

          {showTagsFilterGroup && (
            <div className="spending-filter-group">
              <span className="spending-filter-label">Tags</span>
              <div
                className="tag-chips"
                role="group"
                aria-label="Filter spending by tag"
              >
                {displayedTags.map((tag) => {
                  const pressed = !activeUntagged && activeTag === tag;
                  return (
                    <button
                      key={tag}
                      type="button"
                      className="chip"
                      aria-pressed={pressed}
                      onClick={() => onSelectTag(pressed ? '' : tag)}
                    >
                      #{tag}
                    </button>
                  );
                })}
                {showUntaggedChip && (
                  <button
                    type="button"
                    className="chip chip-untagged"
                    aria-pressed={activeUntagged}
                    onClick={() => onSelectUntagged(!activeUntagged)}
                  >
                    No tag
                  </button>
                )}
              </div>
            </div>
          )}
        </div>
      )}

      {showSummarySections && summary ? (
        <div
          className={`stack-md spending-stale-region${isStaleSummary ? ' is-loading' : ''}`}
          aria-busy={isStaleSummary ? true : undefined}
        >
          {isEmptyMonth ? (
            <div className="empty-cycle">
              {involvedOnly && hasBreakdownFilter
                ? `No expenses or refunds involving you match the selected filter in ${monthLabel} (${month}).`
                : involvedOnly
                  ? `No expenses or refunds involving you recorded for ${monthLabel} (${month}).`
                  : hasBreakdownFilter
                    ? `No expenses or refunds match the selected filter in ${monthLabel} (${month}).`
                    : `No expenses or refunds recorded for ${monthLabel} (${month}).`}
            </div>
          ) : (
            <>
              {hasBreakdownFilter && (
                <article
                  id="spending-matching-section"
                  ref={matchingSectionRef}
                  className="card stack-md spending-matching-card"
                  aria-labelledby="spending-matching-heading"
                >
                  <div className="spending-matching-header">
                    <div>
                      <h3 id="spending-matching-heading" className="history-heading">
                        Matching Expenses
                      </h3>
                      <p className="card-meta" style={{ margin: '0.15rem 0 0' }}>
                        {activeFilterLabel} in {monthLabel}
                      </p>
                    </div>
                    {matchingItems && (
                      <div className="spending-matching-summary mono tabular">
                        <span className="hint">
                          {formatSpendingItemsCount(matchingItems)}
                        </span>
                        <strong>
                          Net {formatMinor(summary.net_spend_minor, groupCurrency)}
                        </strong>
                      </div>
                    )}
                  </div>

                  {!matchingItems ? (
                    loading ? (
                      <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
                        Loading matching expenses…
                      </p>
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
                      No expenses or refunds match {activeFilterLabel} in {monthLabel}.
                    </p>
                  ) : (
                    <div className={`feed-list spending-match-list${loading ? ' is-refreshing' : ''}`}>
                      {matchingItems.map(renderMatchingItemRow)}
                    </div>
                  )}
                </article>
              )}

              <article className="card stack-md">
                <div className="flex-between">
                  <h3 className="history-heading">Category Breakdown</h3>
                  <span className="hint tabular">
                    {sortedCategories.length}{' '}
                    {sortedCategories.length === 1 ? 'category' : 'categories'}
                  </span>
                </div>

                {sortedCategories.length === 0 ? (
                  <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
                    No categorized spending in {monthLabel}.
                  </p>
                ) : (
                  <div className="spending-tag-list">
                    {sortedCategories.map((item) => {
                      const pct = Math.max(
                        0,
                        Math.min(
                          100,
                          Math.round(
                            (Math.max(0, item.net_spend_minor) / maxCatNet) * 100,
                          ),
                        ),
                      );
                      const isSelected =
                        activeCategory.toLowerCase() === item.category.toLowerCase();
                      return (
                        <button
                          key={item.category}
                          type="button"
                          className={`spending-tag-row spending-bar-btn${isSelected ? ' is-selected' : ''}`}
                          aria-pressed={isSelected}
                          onClick={() => handleBarSelectCategory(item.category)}
                        >
                          <div className="spending-tag-head">
                            <span className="spending-tag-name">
                              {item.category}
                            </span>
                            <span className="spending-tag-amounts mono tabular">
                              <strong>{formatMinor(item.net_spend_minor, groupCurrency)}</strong>
                              {item.confirmed_refunds_minor > 0 && (
                                <span className="tone-pos spending-tag-callout">
                                  (after -{formatMinor(item.confirmed_refunds_minor, groupCurrency)} refund)
                                </span>
                              )}
                              {item.pending_refunds_minor > 0 && (
                                <span className="tone-warn spending-tag-callout">
                                  ({formatMinor(item.pending_refunds_minor, groupCurrency)} pending)
                                </span>
                              )}
                            </span>
                          </div>
                          <div className="spending-bar-track" aria-hidden="true">
                            <div
                              className="spending-bar-fill spending-bar-fill-category"
                              style={{ inlineSize: `${pct}%` }}
                            />
                          </div>
                        </button>
                      );
                    })}
                  </div>
                )}

                <p className="hint" style={{ margin: 0 }}>
                  Line items on mixed receipts are allocated proportionally with tax and tip, so Category Breakdown sums directly to Net Spend. Click any bar to filter.
                </p>
              </article>

              <article className="card stack-md">
                <div className="flex-between">
                  <h3 className="history-heading">Tag Breakdown</h3>
                  <span className="hint tabular">
                    {tagCountLabel}
                  </span>
                </div>

                {sortedTags.length === 0 ? (
                  <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
                    No tagged expenses in {monthLabel}. Add tags to expenses to see tag rollups.
                  </p>
                ) : (
                  <div className="spending-tag-list">
                    {sortedTags.map((item) => {
                      const pct = Math.max(
                        0,
                        Math.min(
                          100,
                          Math.round((Math.max(0, item.net_spend_minor) / maxTagNet) * 100),
                        ),
                      );
                      const isUntaggedItem = Boolean(item.untagged);
                      const isSelected = isUntaggedItem
                        ? activeUntagged
                        : !activeUntagged && activeTag === item.tag;
                      const rowKey = isUntaggedItem ? '__untagged__' : `tag:${item.tag}`;
                      return (
                        <button
                          key={rowKey}
                          type="button"
                          className={`spending-tag-row spending-bar-btn${isSelected ? ' is-selected' : ''}`}
                          aria-pressed={isSelected}
                          onClick={() => handleBarSelectTagItem(item)}
                        >
                          <div className="spending-tag-head">
                            <span
                              className={`spending-tag-name${
                                isUntaggedItem ? ' spending-tag-name-untagged' : ''
                              }`}
                            >
                              {isUntaggedItem ? 'No tag' : `#${item.tag}`}
                            </span>
                            <span className="spending-tag-amounts mono tabular">
                              <strong>{formatMinor(item.net_spend_minor, groupCurrency)}</strong>
                              {item.confirmed_refunds_minor > 0 && (
                                <span className="tone-pos spending-tag-callout">
                                  (after -{formatMinor(item.confirmed_refunds_minor, groupCurrency)} refund)
                                </span>
                              )}
                              {item.pending_refunds_minor > 0 && (
                                <span className="tone-warn spending-tag-callout">
                                  ({formatMinor(item.pending_refunds_minor, groupCurrency)} pending)
                                </span>
                              )}
                            </span>
                          </div>
                          <div className="spending-bar-track" aria-hidden="true">
                            <div
                              className={`spending-bar-fill${
                                isUntaggedItem ? ' spending-bar-fill-untagged' : ''
                              }`}
                              style={{ inlineSize: `${pct}%` }}
                            />
                          </div>
                        </button>
                      );
                    })}
                  </div>
                )}

                <p className="hint" style={{ margin: 0 }}>
                  Multi-tagged expenses appear under each tag while headline Net Spend counts every expense once. Click any bar to filter.
                </p>
              </article>
            </>
          )}
        </div>
      ) : null}
    </section>
  );
}
