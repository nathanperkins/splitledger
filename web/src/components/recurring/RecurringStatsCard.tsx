import { useMemo } from 'react';
import type { RecurringRuleDetailDTO } from '../../api/client';
import { formatShortDate } from '../../lib/dates';
import { formatMinor, formatSignedMinor } from '../../lib/money';

interface RecurringStatsCardProps {
  stats: RecurringRuleDetailDTO['stats'];
  instances: RecurringRuleDetailDTO['instances'];
  currency: string;
  fullTitle: string;
}

export function RecurringStatsCard({
  stats,
  instances,
  currency,
  fullTitle,
}: RecurringStatsCardProps) {
  // Up to 12 most recent instances in reverse chronological order (newest -> oldest) for the trend bar chart.
  const trendInstances = useMemo(() => {
    if (instances.length === 0) {
      return [];
    }
    return instances.slice(0, 12);
  }, [instances]);

  const maxTrendAmount = useMemo(() => {
    let m = 0;
    for (const inst of trendInstances) {
      if (inst.amount_minor > m) m = inst.amount_minor;
    }
    return m || 1;
  }, [trendInstances]);

  if (stats.instance_count <= 0) {
    return null;
  }

  return (
    <section className="card stack-md" aria-labelledby="recurring-stats-heading">
      <div className="flex-between">
        <h2 id="recurring-stats-heading" className="settings-heading">
          History Summary &amp; Cost Trend
        </h2>
        <span className="hint tabular">
          {stats.instance_count} {stats.instance_count === 1 ? 'bill' : 'bills'} linked
        </span>
      </div>

      <div className="recurring-kpi-grid">
        <div className="recurring-kpi-card">
          <span className="recurring-kpi-label">Linked bills</span>
          <span className="recurring-kpi-value tabular">{stats.instance_count}</span>
        </div>
        <div className="recurring-kpi-card">
          <span className="recurring-kpi-label">Average</span>
          <span className="recurring-kpi-value tabular">{formatMinor(stats.average_minor, currency)}</span>
        </div>
        <div className="recurring-kpi-card">
          <span className="recurring-kpi-label">Total</span>
          <span className="recurring-kpi-value tabular">{formatMinor(stats.total_minor, currency)}</span>
        </div>
        <div className="recurring-kpi-card">
          <span className="recurring-kpi-label">Range</span>
          <span className="recurring-kpi-value tabular">
            {formatMinor(stats.min_minor, currency)}–{formatMinor(stats.max_minor, currency)}
          </span>
        </div>
        <div className="recurring-kpi-card">
          <span className="recurring-kpi-label">Latest vs previous</span>
          <span
            className={`recurring-kpi-value tabular ${
              !stats.has_previous
                ? 'muted'
                : stats.delta_from_prev_minor > 0
                  ? 'tone-neg'
                  : stats.delta_from_prev_minor < 0
                    ? 'tone-pos'
                    : ''
            }`}
          >
            {stats.has_previous
              ? stats.delta_from_prev_minor === 0
                ? 'Unchanged'
                : formatSignedMinor(stats.delta_from_prev_minor, currency)
              : '—'}
          </span>
        </div>
      </div>

      <div className="recurring-trend-block">
        <div className="card-meta" style={{ marginBottom: '0.4rem' }}>
          Recent trend (newest → oldest{instances.length > 12 ? ', latest 12' : ''})
        </div>
        <ol className="recurring-trend-list" aria-label={`Cost trend for ${fullTitle}`}>
          {trendInstances.map((inst) => {
            const widthPct = Math.max(4, Math.round((inst.amount_minor / maxTrendAmount) * 100));
            return (
              <li key={inst.id} className="recurring-trend-item">
                <span className="recurring-trend-date mono tabular">
                  {formatShortDate(inst.expense_date)}
                </span>
                <div className="recurring-trend-track" aria-hidden="true">
                  <div
                    className="recurring-trend-bar"
                    style={{ width: `${widthPct}%` }}
                  />
                </div>
                <span className="recurring-trend-amount tabular">
                  {formatMinor(inst.amount_minor, currency)}
                </span>
              </li>
            );
          })}
        </ol>
      </div>
    </section>
  );
}
