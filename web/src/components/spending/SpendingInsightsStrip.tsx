import type { ReactNode } from 'react';
import { type SpendingInsightsDTO } from '../../api/client';
import { resolveCategoryIcon } from '../../lib/categories';
import { formatMinor } from '../../lib/money';

interface SpendingInsightsStripProps {
  insights?: SpendingInsightsDTO;
  netSpendMinor: number;
  groupCurrency: string;
  groupCategoryIcons?: Record<string, string>;
  onSelectCategory: (category: string) => void;
  layoutControls?: ReactNode;
}

export function SpendingInsightsStrip({
  insights,
  netSpendMinor,
  groupCurrency,
  groupCategoryIcons,
  onSelectCategory,
  layoutControls,
}: SpendingInsightsStripProps) {
  const movers = insights?.category_movers ?? [];
  const pace = insights?.pace ?? null;

  if (movers.length === 0 && !pace) {
    return null;
  }

  const hasBoth = Boolean(pace) && movers.length > 0;

  const paceElapsedPct =
    pace && pace.days_in_month > 0
      ? Math.max(0, Math.min(100, (pace.days_elapsed / pace.days_in_month) * 100))
      : 0;

  return (
    <div className="spending-insights-strip stack-sm">
      {hasBoth && layoutControls && (
        <div className="spending-section-group-head">
          <span className="spending-section-group-title">Pace &amp; Movers</span>
          {layoutControls}
        </div>
      )}

      {pace && (
        <article className="card spending-pace-card" aria-labelledby="spending-pace-heading">
          <div className="spending-insights-head">
            <h3 id="spending-pace-heading" className="spending-insights-heading">
              Monthly Pace
            </h3>
            <div className="spending-card-head-actions">
              <span className="hint tabular">
                Day {pace.days_elapsed} of {pace.days_in_month}
              </span>
              {!hasBoth && layoutControls}
            </div>
          </div>

          <div className="spending-pace-body">
            <div className="spending-pace-primary tabular">
              {netSpendMinor < 0 ? (
                <>
                  <strong className="mono tone-pos">Net credit so far</strong>
                  <span className="muted" aria-hidden="true">
                    {' '}
                    ·{' '}
                  </span>
                  <span className="spending-pace-sub">
                    projection floored at{' '}
                    <strong className="mono">
                      {formatMinor(pace.projected_net_minor, groupCurrency)}
                    </strong>
                  </span>
                </>
              ) : (
                <>
                  <strong className="mono">
                    {formatMinor(pace.daily_avg_minor, groupCurrency)}/day
                  </strong>
                  <span className="muted" aria-hidden="true">
                    {' '}
                    ·{' '}
                  </span>
                  <span className="spending-pace-sub">
                    on pace for{' '}
                    <strong className="mono">
                      {formatMinor(pace.projected_net_minor, groupCurrency)}
                    </strong>
                  </span>
                </>
              )}
            </div>

            <div className="spending-pace-comparison tabular">
              {pace.rolling_avg_months > 0 ? (
                <>
                  <span className="muted">
                    vs{' '}
                    <span className="mono">
                      {formatMinor(pace.rolling_avg_minor, groupCurrency)}
                    </span>{' '}
                    {pace.rolling_avg_months}-mo avg
                  </span>
                  {pace.delta_vs_avg_minor !== 0 ? (
                    <span
                      className={`spending-pace-delta mono ${
                        pace.delta_vs_avg_minor > 0 ? 'tone-neg' : 'tone-pos'
                      }`}
                    >
                      ({pace.delta_vs_avg_minor > 0 ? '+' : '-'}
                      {formatMinor(Math.abs(pace.delta_vs_avg_minor), groupCurrency)}{' '}
                      {pace.delta_vs_avg_minor > 0 ? 'above' : 'below'})
                    </span>
                  ) : (
                    <span className="muted">(on avg)</span>
                  )}
                </>
              ) : (
                <span className="muted">No prior closed months for average yet</span>
              )}
            </div>
          </div>

          <div
            className="spending-pace-track"
            role="progressbar"
            aria-label="Month elapsed"
            aria-valuemin={0}
            aria-valuemax={pace.days_in_month}
            aria-valuenow={pace.days_elapsed}
            aria-valuetext={`${pace.days_elapsed} of ${pace.days_in_month} days elapsed`}
          >
            <div className="spending-pace-fill" style={{ inlineSize: `${paceElapsedPct}%` }} />
          </div>
        </article>
      )}

      {movers.length > 0 && (
        <article className="card spending-movers-card" aria-labelledby="spending-movers-heading">
          <div className="spending-insights-head">
            <h3 id="spending-movers-heading" className="spending-insights-heading">
              Biggest Movers
            </h3>
            <div className="spending-card-head-actions">
              {insights?.prior_period_label && (
                <span className="hint">vs {insights.prior_period_label}</span>
              )}
              {!hasBoth && layoutControls}
            </div>
          </div>

          <ul className="spending-movers-list" role="list">
            {movers.map((mover) => {
              const isUp = mover.delta_minor > 0;
              const arrow = isUp ? '▲' : '▼';
              const sign = isUp ? '+' : '-';
              const toneClass = isUp ? 'tone-neg' : 'tone-pos';
              const icon = resolveCategoryIcon(mover.category, groupCategoryIcons);
              const hasPct =
                mover.delta_pct !== undefined &&
                mover.delta_pct !== null &&
                Number.isFinite(mover.delta_pct);
              const pctSign =
                hasPct && mover.delta_pct! > 0 ? '+' : hasPct && mover.delta_pct! < 0 ? '-' : '';
              const pctMag = hasPct ? Math.abs(mover.delta_pct!).toFixed(1) : '';

              return (
                <li key={mover.category} className="spending-movers-item">
                  <button
                    type="button"
                    className="spending-mover-chip"
                    onClick={() => onSelectCategory(mover.category)}
                  >
                    <span className="spending-mover-cat">
                      <span aria-hidden="true">{icon}</span>{' '}
                      <span className="spending-mover-name">{mover.category}</span>
                    </span>{' '}
                    <span className={`spending-mover-delta mono tabular ${toneClass}`}>
                      <span aria-hidden="true">{arrow}</span>{' '}
                      <span className="visually-hidden">
                        {isUp ? 'increased by ' : 'decreased by '}
                      </span>
                      <span aria-hidden="true">{sign}</span>
                      {formatMinor(Math.abs(mover.delta_minor), groupCurrency)}
                      {hasPct && (
                        <>
                          {' ('}
                          {pctSign && <span aria-hidden="true">{pctSign}</span>}
                          {pctMag}%)
                        </>
                      )}
                    </span>
                    <span className="visually-hidden">
                      {insights?.prior_period_label
                        ? ` vs ${insights.prior_period_label}, click to filter category`
                        : ', click to filter category'}
                    </span>
                  </button>
                </li>
              );
            })}
          </ul>
        </article>
      )}
    </div>
  );
}
