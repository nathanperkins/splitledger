import { useEffect, useState } from 'react';
import {
  api,
  type RecurringRuleDTO,
  type SpendingSummaryDTO,
} from '../api/client';
import { formatDateWithYear, formatYearMonth, shiftYearMonth } from '../lib/dates';
import { formatCents } from '../lib/money';

interface SpendingViewProps {
  groupId: string | null;
  month: string;
  onChangeMonth: (nextMonth: string) => void;
  summary: SpendingSummaryDTO | null;
  loading: boolean;
  error: string;
  recurringRules: RecurringRuleDTO[];
  recurringLoading: boolean;
  recurringError: string;
  onStopRecurring: (rule: RecurringRuleDTO) => void;
  busyRecurringIds: ReadonlySet<string>;
}

export function SpendingView({
  groupId,
  month,
  onChangeMonth,
  summary,
  loading,
  error,
  recurringRules,
  recurringLoading,
  recurringError,
  onStopRecurring,
  busyRecurringIds,
}: SpendingViewProps) {
  const [exportingFormat, setExportingFormat] = useState<'csv' | 'json' | null>(null);
  const [exportError, setExportError] = useState('');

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

  const sortedTags = summary
    ? [...summary.by_tag].sort((a, b) => {
        if (b.net_spend_cents !== a.net_spend_cents) {
          return b.net_spend_cents - a.net_spend_cents;
        }
        return a.tag.localeCompare(b.tag);
      })
    : [];

  const maxTagNet = Math.max(
    1,
    ...sortedTags.map((t) => Math.max(0, t.net_spend_cents)),
  );

  const isEmptyMonth =
    summary !== null &&
    summary.gross_spend_cents === 0 &&
    summary.confirmed_refunds_cents === 0 &&
    summary.pending_refunds_cents === 0;

  const activeRecurring = recurringRules.filter((r) => r.active);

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
      ) : summary ? (
        <>
          <div className="spending-stat-grid">
            <article className="card spending-stat-card">
              <div className="spending-stat-label">Gross Spend</div>
              <div className="spending-stat-value mono tabular">
                {formatCents(summary.gross_spend_cents)}
              </div>
              <div className="spending-stat-sub">Non-deleted expenses</div>
            </article>

            <article className="card spending-stat-card">
              <div className="spending-stat-label">Confirmed Refunds</div>
              <div className="spending-stat-value mono tabular tone-pos">
                {summary.confirmed_refunds_cents > 0
                  ? `-${formatCents(summary.confirmed_refunds_cents)}`
                  : formatCents(0)}
              </div>
              <div className="spending-stat-sub">Subtracted from Net Spend</div>
            </article>

            <article className="card spending-stat-card spending-stat-card-net">
              <div className="spending-stat-label">Net Spend</div>
              <div className="spending-stat-value mono tabular">
                {formatCents(summary.net_spend_cents)}
              </div>
              <div className="spending-stat-sub">Gross minus Confirmed</div>
            </article>

            <article className="card spending-stat-card">
              <div className="spending-stat-label">Pending Returns</div>
              <div className="spending-stat-value mono tabular tone-warn">
                {formatCents(summary.pending_refunds_cents)}
              </div>
              <div className="spending-stat-sub">Excluded from Net Spend</div>
            </article>
          </div>

          {isEmptyMonth ? (
            <div className="empty-cycle">
              No expenses or refunds recorded for {monthLabel} ({month}).
            </div>
          ) : (
            <article className="card stack-md">
              <div className="flex-between">
                <h3 className="history-heading">Tag Breakdown</h3>
                <span className="hint tabular">
                  {sortedTags.length} {sortedTags.length === 1 ? 'tag' : 'tags'}
                </span>
              </div>

              {sortedTags.length === 0 ? (
                <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
                  No tagged expenses in {monthLabel}. Add tags to expenses to see category rollups.
                </p>
              ) : (
                <div className="spending-tag-list">
                  {sortedTags.map((item) => {
                    const pct = Math.max(
                      0,
                      Math.min(
                        100,
                        Math.round((Math.max(0, item.net_spend_cents) / maxTagNet) * 100),
                      ),
                    );
                    return (
                      <div key={item.tag} className="spending-tag-row">
                        <div className="spending-tag-head">
                          <span className="spending-tag-name">#{item.tag}</span>
                          <span className="spending-tag-amounts mono tabular">
                            <strong>{formatCents(item.net_spend_cents)}</strong>
                            {item.confirmed_refunds_cents > 0 && (
                              <span className="tone-pos spending-tag-callout">
                                (after -{formatCents(item.confirmed_refunds_cents)} refund)
                              </span>
                            )}
                            {item.pending_refunds_cents > 0 && (
                              <span className="tone-warn spending-tag-callout">
                                ({formatCents(item.pending_refunds_cents)} pending)
                              </span>
                            )}
                          </span>
                        </div>
                        <div className="spending-bar-track" aria-hidden="true">
                          <div
                            className="spending-bar-fill"
                            style={{ inlineSize: `${pct}%` }}
                          />
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}

              <p className="hint" style={{ margin: 0 }}>
                Multi-tagged expenses appear under each tag while headline Net Spend counts every expense once.
              </p>
            </article>
          )}
        </>
      ) : null}

      <article
        id="recurring-bills-section"
        className="card stack-sm"
        aria-labelledby="recurring-bills-heading"
        tabIndex={-1}
      >
        <div className="flex-between">
          <h3 id="recurring-bills-heading" className="history-heading">
            Recurring Bills
          </h3>
          <span className="hint tabular">
            {activeRecurring.length} active
          </span>
        </div>

        {recurringError && (
          <div className="alert alert-danger" role="alert">
            {recurringError}
          </div>
        )}

        {recurringLoading && recurringRules.length === 0 ? (
          <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
            Loading recurring bills…
          </p>
        ) : activeRecurring.length === 0 ? (
          <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
            No active monthly bills yet. Check &ldquo;Repeat monthly&rdquo; when adding an expense to schedule one.
          </p>
        ) : (
          <div className="recurring-list">
            {activeRecurring.map((rule) => {
              const busy = busyRecurringIds.has(rule.id);
              return (
                <div key={rule.id} className="recurring-row">
                  <div className="recurring-row-main">
                    <div className="card-title-row">
                      <span>
                        <span aria-hidden="true">{rule.icon || '🔁'}</span>{' '}
                        {rule.description}
                      </span>
                      {rule.is_due && (
                        <span className="badge badge-accent">Due now</span>
                      )}
                      {rule.tags.map((t) => (
                        <span key={t} className="badge">
                          #{t}
                        </span>
                      ))}
                    </div>
                    <div className="card-meta">
                      {formatCents(rule.amount_cents)} · Paid by {rule.paid_by_name} · Day{' '}
                      {rule.day_of_month} · Next: {formatDateWithYear(rule.next_run_date)}
                    </div>
                  </div>
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    disabled={busy}
                    onClick={() => onStopRecurring(rule)}
                  >
                    {busy ? 'Stopping…' : 'Stop repeating'}
                  </button>
                </div>
              );
            })}
          </div>
        )}
      </article>
    </section>
  );
}
