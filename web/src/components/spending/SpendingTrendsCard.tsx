import { type CSSProperties, type ReactNode, useEffect, useRef } from 'react';
import type { SpendingSummaryDTO, SpendingTrendBucketDTO } from '../../api/client';
import { resolveCategoryIcon } from '../../lib/categories';
import { buildStackedTrendData, categoryColorVar } from '../../lib/categoryColors';
import { formatMinor } from '../../lib/money';
import type { SpendingPeriod } from '../../lib/spending';
import {
  TREND_WINDOW_OPTIONS,
  type TrendWindowMonths,
  buildTrendBucketAriaLabel,
  computeTrendBarScale,
  computeTrendBucketsSummary,
  formatCompactTrendAmount,
  formatTrendBucketDelta,
} from '../../lib/spendingTrends';

export function shouldShowSpendingTrendsCard(args: {
  groupId: string | null;
  period: SpendingPeriod;
  summary: SpendingSummaryDTO | null;
  summaryMatchesFilters: boolean;
  loading: boolean;
  error: string;
  trendMonths: TrendWindowMonths;
}): boolean {
  const trendBuckets = args.summary?.trends ?? [];
  const trendsMatchWindow = args.period !== 'month' || trendBuckets.length === args.trendMonths;
  return (
    Boolean(args.groupId) &&
    (args.loading ||
      (trendBuckets.length > 0 &&
        ((args.summaryMatchesFilters && trendsMatchWindow) || !args.error)))
  );
}

interface SpendingTrendsCardProps {
  groupId: string | null;
  groupCurrency: string;
  groupCategoryIcons?: Record<string, string>;
  period: SpendingPeriod;
  activePeriodKey: string;
  periodLabel: string;
  isMyShare: boolean;
  summary: SpendingSummaryDTO | null;
  summaryMatchesFilters: boolean;
  loading: boolean;
  error: string;
  trendMonths: TrendWindowMonths;
  onChangeTrendMonths: (next: TrendWindowMonths) => void;
  trendChartMode: 'total' | 'category';
  onChangeTrendChartMode: (next: 'total' | 'category') => void;
  onChangeMonth: (nextMonth: string) => void;
  onDrillDownMonth: (targetMonth: string) => void;
  onDrillDownYear: (targetYear: string) => void;
  layoutControls?: ReactNode;
}

export function SpendingTrendsCard({
  groupId,
  groupCurrency,
  groupCategoryIcons,
  period,
  activePeriodKey,
  periodLabel,
  isMyShare,
  summary,
  summaryMatchesFilters,
  loading,
  error,
  trendMonths,
  onChangeTrendMonths,
  trendChartMode,
  onChangeTrendChartMode,
  onChangeMonth,
  onDrillDownMonth,
  onDrillDownYear,
  layoutControls,
}: SpendingTrendsCardProps) {
  const trendsScrollerRef = useRef<HTMLDivElement | null>(null);

  const trendBuckets = summary?.trends ?? [];
  const trendsMatchWindow = period !== 'month' || trendBuckets.length === trendMonths;
  const trendSummary = computeTrendBucketsSummary(trendBuckets);
  const trendScale = computeTrendBarScale(trendBuckets, trendSummary?.averageNetSpendMinor);
  const stackedTrendData = buildStackedTrendData(trendBuckets);
  const showStackedBars = trendChartMode === 'category' && stackedTrendData.canStack;
  const showStackedConflictNote =
    trendChartMode === 'category' && stackedTrendData.hasNegativeConflict;
  let activeOrLatestTrendIdx = trendBuckets.findIndex((b) => b.is_active);
  if (activeOrLatestTrendIdx < 0) {
    for (let i = trendBuckets.length - 1; i >= 0; i -= 1) {
      const bucket = trendBuckets[i];
      if (bucket && bucket.net_spend_minor !== 0) {
        activeOrLatestTrendIdx = i;
        break;
      }
    }
  }
  if (activeOrLatestTrendIdx < 0 && trendBuckets.length > 0) {
    activeOrLatestTrendIdx = trendBuckets.length - 1;
  }
  const trendAutoScrollKey = `${period}:${activePeriodKey}:${trendMonths}:${trendBuckets.length}:${activeOrLatestTrendIdx}`;

  useEffect(() => {
    if (!summaryMatchesFilters || !trendsMatchWindow || activeOrLatestTrendIdx < 0) {
      return;
    }
    const frame = window.requestAnimationFrame(() => {
      const scroller = trendsScrollerRef.current;
      if (!scroller || scroller.scrollWidth <= scroller.clientWidth + 1) {
        return;
      }
      const buttons = scroller.querySelectorAll<HTMLElement>('.spending-trend-col');
      const targetBtn = buttons[activeOrLatestTrendIdx];
      if (!targetBtn) {
        return;
      }
      const scrollerRect = scroller.getBoundingClientRect();
      const btnRect = targetBtn.getBoundingClientRect();
      const btnOffsetLeft = btnRect.left - scrollerRect.left + scroller.scrollLeft;
      const centeredScrollLeft = btnOffsetLeft - (scroller.clientWidth - btnRect.width) / 2;
      const maxScroll = scroller.scrollWidth - scroller.clientWidth;
      scroller.scrollLeft = Math.max(0, Math.min(maxScroll, centeredScrollLeft));
    });
    return () => window.cancelAnimationFrame(frame);
  }, [
    groupId,
    summaryMatchesFilters,
    trendsMatchWindow,
    activeOrLatestTrendIdx,
    trendAutoScrollKey,
  ]);

  const showTrendsCard = shouldShowSpendingTrendsCard({
    groupId,
    period,
    summary,
    summaryMatchesFilters,
    loading,
    error,
    trendMonths,
  });

  if (!showTrendsCard) {
    return null;
  }

  const handleTrendBucketClick = (bucket: SpendingTrendBucketDTO) => {
    if (bucket.granularity === 'range') {
      return;
    }
    if (bucket.granularity === 'year') {
      onDrillDownYear(bucket.key);
      return;
    }
    if (period === 'month') {
      onChangeMonth(bucket.key);
    } else {
      onDrillDownMonth(bucket.key);
    }
  };

  const isRolling = period === 'rolling';
  const chartUnit = isRolling ? 'Rolling' : period === 'all_time' ? 'Yearly' : 'Monthly';
  const trendDelta = trendSummary
    ? formatTrendBucketDelta(
        trendSummary.deltaVsPriorMinor,
        trendSummary.deltaVsPriorPct,
        groupCurrency,
        trendSummary.comparisonUnit,
      )
    : null;
  const firstBucket = trendBuckets[0];
  const lastBucket = trendBuckets[trendBuckets.length - 1];
  const trendRangeLabel =
    firstBucket && lastBucket
      ? trendBuckets.length >= 2
        ? `${firstBucket.full_label} – ${lastBucket.full_label}`
        : firstBucket.full_label
      : '';
  const trendAvgLabel = isRolling
    ? 'Interval avg:'
    : period === 'all_time'
      ? 'Annual avg:'
      : period === 'quarter'
        ? 'Quarter monthly avg:'
        : `${trendBuckets.length}-month avg:`;
  const trendHint = isRolling
    ? `Net spend per interval${isMyShare ? ' (your share)' : ''} (confirmed refunds subtracted).`
    : period === 'all_time'
      ? `Net spend per year${isMyShare ? ' (your share)' : ''}. Select any year bar to inspect its monthly breakdown.`
      : period === 'month'
        ? `Net spend per month${isMyShare ? ' (your share)' : ''} (confirmed refunds subtracted). Select any bar to inspect that month.`
        : `Net spend per month${isMyShare ? ' (your share)' : ''}${period === 'year' ? ' (Jan–Dec)' : ''}. Select any bar to drill into that month.`;
  const trendCaption = isRolling
    ? `Rolling net spend across ${trendBuckets.length} intervals (${periodLabel}).`
    : period === 'all_time'
      ? `Yearly net spend across ${trendBuckets.length} ${trendBuckets.length === 1 ? 'year' : 'years'}.`
      : period === 'quarter'
        ? `Monthly net spend for ${periodLabel}.`
        : period === 'year'
          ? `Monthly net spend for ${periodLabel} (January through December).`
          : `Monthly net spend for the ${trendBuckets.length}-month window ending in ${periodLabel}.`;

  return (
    <article
      className={`card stack-sm spending-trends-card${loading && summary ? ' is-refreshing' : ''}`}
      aria-labelledby="spending-trends-heading"
      aria-busy={loading}
    >
      <div className="spending-trends-header">
        <div>
          <h3 id="spending-trends-heading" className="history-heading">
            Spending Trends
          </h3>
          {trendRangeLabel && <p className="spending-trends-range muted">{trendRangeLabel}</p>}
        </div>

        <div className="spending-card-head-actions">
          <div className="spending-trends-controls">
            {(stackedTrendData.canStack || stackedTrendData.hasNegativeConflict) && (
              <div
                className="spending-segmented spending-trends-mode-toggle"
                role="group"
                aria-label="Trend bar breakdown"
              >
                <button
                  type="button"
                  className="spending-segmented-btn spending-trends-mode-btn"
                  aria-pressed={trendChartMode === 'total'}
                  onClick={() => onChangeTrendChartMode('total')}
                >
                  Total
                </button>
                <button
                  type="button"
                  className="spending-segmented-btn spending-trends-mode-btn"
                  aria-pressed={trendChartMode === 'category'}
                  onClick={() => onChangeTrendChartMode('category')}
                >
                  By Category
                </button>
              </div>
            )}

            {period === 'month' && (
              <div className="spending-trends-window" role="group" aria-label="Trend window">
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
            )}
          </div>
          {layoutControls}
        </div>
      </div>

      {loading && !summary ? (
        <p className="muted spending-trends-empty">Loading spending trends…</p>
      ) : trendBuckets.length > 0 ? (
        <>
          {trendSummary && (
            <div className="spending-trends-summary">
              <span className="spending-trends-avg">
                <span className="muted">{trendAvgLabel}</span>
                <strong className="mono tabular">
                  {formatMinor(trendSummary.averageNetSpendMinor, groupCurrency)}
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
                  <span aria-hidden="true">{trendDelta.symbol}</span> {trendDelta.label}
                </span>
              )}
            </div>
          )}

          {showStackedConflictNote && (
            <p className="hint spending-trends-zero-note" role="status">
              Stacked category view is unavailable when any period or category has negative net
              spend (refunds exceed spend). Showing total bars.
            </p>
          )}

          {!trendScale.hasAnyValue && (
            <p className="spending-trends-zero-note muted">
              All periods in this view have {formatMinor(0, groupCurrency)} net spend.
            </p>
          )}

          <figure className="spending-trends-figure">
            <figcaption className="visually-hidden">{trendCaption}</figcaption>

            <div
              ref={trendsScrollerRef}
              className="spending-trends-scroller"
              role="region"
              tabIndex={0}
              aria-label={`${chartUnit} net spend chart scroll region`}
            >
              <div
                className={`spending-trends-chart spending-trends-chart-dynamic${
                  period === 'all_time' ? ' is-yearly' : ''
                }${
                  trendBuckets.length >= 10
                    ? ' is-dense'
                    : trendBuckets.length >= 6
                      ? ' is-medium'
                      : ''
                }${trendScale.hasNegative ? ' has-negative' : ''}`}
                style={{ '--trend-count': trendBuckets.length } as CSSProperties}
                role="group"
                aria-label={`${chartUnit} net spend bar chart (${trendBuckets.length} bars)`}
              >
                {trendScale.hasAnyValue && trendScale.avgLineBottomPct !== null && trendSummary && (
                  <div className="spending-trend-avg-layer" aria-hidden="true">
                    <div
                      className={`spending-trend-avg-line${
                        trendScale.avgLineBottomPct > 85 ? ' is-near-top' : ''
                      }`}
                      style={{ insetBlockEnd: `${trendScale.avgLineBottomPct}%` }}
                    >
                      <span className="spending-trend-avg-pill mono tabular">
                        Avg{' '}
                        {formatCompactTrendAmount(trendSummary.averageNetSpendMinor, groupCurrency)}
                      </span>
                    </div>
                  </div>
                )}
                {trendBuckets.map((bucket, idx) => {
                  const geom = trendScale.bars[idx];
                  if (!geom) {
                    return null;
                  }
                  const isSelected = Boolean(bucket.is_active);
                  const compactVal = formatCompactTrendAmount(
                    bucket.net_spend_minor,
                    groupCurrency,
                  );
                  const stackedSegs = showStackedBars
                    ? (stackedTrendData.segmentsByBucketKey[bucket.key] ?? [])
                    : [];
                  const baseAriaLabel = buildTrendBucketAriaLabel(bucket, groupCurrency, isMyShare);
                  const ariaLabel =
                    showStackedBars && stackedSegs.length > 0
                      ? `${baseAriaLabel}. Breakdown: ${stackedSegs
                          .map(
                            (seg) => `${seg.label} ${formatMinor(seg.amountMinor, groupCurrency)}`,
                          )
                          .join(', ')}`
                      : baseAriaLabel;
                  const initialLabel =
                    bucket.granularity === 'year'
                      ? `'${bucket.key.slice(2)}`
                      : bucket.granularity === 'range'
                        ? bucket.label.slice(0, 3)
                        : bucket.label.slice(0, 1);

                  const inner = (
                    <>
                      <span className="spending-trend-value mono tabular" aria-hidden="true">
                        {compactVal}
                      </span>

                      <span className="spending-trend-plot" aria-hidden="true">
                        <span
                          className="spending-trend-pos-zone"
                          style={{ flexGrow: Math.max(0, trendScale.posZonePct) }}
                        >
                          {geom.isPositive &&
                            (showStackedBars && stackedSegs.length > 0 ? (
                              <span
                                className="spending-trend-bar spending-trend-bar-pos spending-trend-bar-stacked"
                                style={{ blockSize: `${geom.posPct}%` }}
                              >
                                {stackedSegs.map((seg) => (
                                  <span
                                    key={seg.key}
                                    className="spending-trend-seg"
                                    style={{
                                      flexGrow: Math.max(0.001, seg.amountMinor),
                                      backgroundColor: categoryColorVar(seg.colorToken),
                                    }}
                                  />
                                ))}
                              </span>
                            ) : (
                              <span
                                className="spending-trend-bar spending-trend-bar-pos"
                                style={{ blockSize: `${geom.posPct}%` }}
                              />
                            ))}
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
                        <span className="spending-trend-month-full">{bucket.label}</span>
                        {trendBuckets.length >= 10 && (
                          <span className="spending-trend-month-compact">{initialLabel}</span>
                        )}
                      </span>
                    </>
                  );

                  if (bucket.granularity === 'range') {
                    return (
                      <div
                        key={bucket.key}
                        role="img"
                        tabIndex={0}
                        className={`spending-trend-col is-static${
                          geom.isNegative ? ' is-negative' : ''
                        }${geom.isZero ? ' is-zero' : ''}`}
                        style={{ gridColumn: idx + 1 }}
                        aria-label={ariaLabel}
                        title={ariaLabel}
                      >
                        {inner}
                      </div>
                    );
                  }

                  return (
                    <button
                      key={bucket.key}
                      type="button"
                      className={`spending-trend-col${isSelected ? ' is-selected' : ''}${
                        geom.isNegative ? ' is-negative' : ''
                      }${geom.isZero ? ' is-zero' : ''}`}
                      style={{ gridColumn: idx + 1 }}
                      aria-pressed={period === 'month' ? isSelected : undefined}
                      aria-label={ariaLabel}
                      title={ariaLabel}
                      onClick={() => handleTrendBucketClick(bucket)}
                    >
                      {inner}
                    </button>
                  );
                })}
              </div>
            </div>
          </figure>

          {showStackedBars && stackedTrendData.legend.length > 0 && (
            <ul className="spending-trend-legend" role="list" aria-label="Stacked category colors">
              {stackedTrendData.legend.map((item) => (
                <li key={item.key} className="spending-trend-legend-item">
                  <span
                    className="spending-comp-swatch"
                    style={{ backgroundColor: categoryColorVar(item.colorToken) }}
                    aria-hidden="true"
                  />
                  {!item.isOther && (
                    <span aria-hidden="true">
                      {resolveCategoryIcon(item.label, groupCategoryIcons)}
                    </span>
                  )}
                  <span>{item.label}</span>
                  <span className="hint mono tabular">
                    {formatCompactTrendAmount(item.totalMinor, groupCurrency)}
                  </span>
                </li>
              ))}
            </ul>
          )}

          <p className="hint" style={{ margin: 0 }}>
            {trendHint}
          </p>
        </>
      ) : null}
    </article>
  );
}
