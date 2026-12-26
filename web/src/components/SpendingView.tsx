import { useEffect, useState } from 'react';
import { api, type SpendingSummaryDTO } from '../api/client';
import { formatYearMonth, shiftYearMonth } from '../lib/dates';
import { formatMinor } from '../lib/money';

interface SpendingViewProps {
  groupId: string | null;
  groupCurrency?: string;
  month: string;
  onChangeMonth: (nextMonth: string) => void;
  involvedOnly: boolean;
  onChangeInvolvedOnly: (next: boolean) => void;
  activeCategory: string;
  activeTag: string;
  onSelectCategory: (category: string) => void;
  onSelectTag: (tag: string) => void;
  onClearFilters: () => void;
  summary: SpendingSummaryDTO | null;
  loading: boolean;
  error: string;
}

export function SpendingView({
  groupId,
  groupCurrency = 'USD',
  month,
  onChangeMonth,
  involvedOnly,
  onChangeInvolvedOnly,
  activeCategory,
  activeTag,
  onSelectCategory,
  onSelectTag,
  onClearFilters,
  summary,
  loading,
  error,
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
        return a.tag.localeCompare(b.tag);
      })
    : [];

  const maxTagNet = Math.max(
    1,
    ...sortedTags.map((t) => Math.max(0, t.net_spend_minor)),
  );

  const hasBreakdownFilter = Boolean(activeCategory || activeTag);
  const hasActiveFilter = Boolean(activeCategory || activeTag || involvedOnly);
  const availableCategories = summary?.available_categories ?? [];
  const availableTags = summary?.available_tags ?? [];
  const displayedCategories =
    activeCategory &&
    !availableCategories.some(
      (cat) => cat.toLowerCase() === activeCategory.toLowerCase(),
    )
      ? [activeCategory, ...availableCategories]
      : availableCategories;
  const displayedTags =
    activeTag && !availableTags.includes(activeTag)
      ? [activeTag, ...availableTags]
      : availableTags;
  const isEmptyMonth =
    summary !== null &&
    summary.gross_spend_minor === 0 &&
    summary.confirmed_refunds_minor === 0 &&
    summary.pending_refunds_minor === 0;
  const showFilterCard =
    (summary !== null &&
      (displayedCategories.length > 0 ||
        displayedTags.length > 0 ||
        hasActiveFilter ||
        !isEmptyMonth)) ||
    hasActiveFilter ||
    Boolean(error) ||
    loading;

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

          {displayedTags.length > 0 && (
            <div className="spending-filter-group">
              <span className="spending-filter-label">Tags</span>
              <div
                className="tag-chips"
                role="group"
                aria-label="Filter spending by tag"
              >
                {displayedTags.map((tag) => {
                  const pressed = activeTag === tag;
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
              </div>
            </div>
          )}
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
                          onClick={() =>
                            onSelectCategory(isSelected ? '' : item.category)
                          }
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
                  Every expense belongs to exactly one category, so Category Breakdown sums directly to Net Spend. Click any bar to filter.
                </p>
              </article>

              <article className="card stack-md">
                <div className="flex-between">
                  <h3 className="history-heading">Tag Breakdown</h3>
                  <span className="hint tabular">
                    {sortedTags.length} {sortedTags.length === 1 ? 'tag' : 'tags'}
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
                      const isSelected = activeTag === item.tag;
                      return (
                        <button
                          key={item.tag}
                          type="button"
                          className={`spending-tag-row spending-bar-btn${isSelected ? ' is-selected' : ''}`}
                          aria-pressed={isSelected}
                          onClick={() => onSelectTag(isSelected ? '' : item.tag)}
                        >
                          <div className="spending-tag-head">
                            <span className="spending-tag-name">#{item.tag}</span>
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
                              className="spending-bar-fill"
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
        </>
      ) : null}
    </section>
  );
}
