import { useEffect, useMemo, useState } from 'react';
import {
  api,
  ApiError,
  type SettlementCheckpointDetailResponse,
  type SettlementDetailAdjustmentDTO,
  type SettlementDetailExpenseDTO,
  type SettlementDetailRefundDTO,
  type SettlementDTO,
} from '../api/client';
import { resolveItemIcon } from '../lib/categories';
import { formatDateWithYear, formatShortDate } from '../lib/dates';
import { formatRefundTitle, splitExpenseDisplay } from '../lib/expenseLabel';
import { formatForeignBadge, formatMinor, formatSignedMinor } from '../lib/money';
import { CopyLinkButton } from './CopyLinkButton';
import { DateBadge } from './DateBadge';

interface SettlementDetailViewProps {
  groupId: string;
  groupCurrency?: string;
  groupCategoryIcons?: Record<string, string>;
  checkpointId: string;
  currentUserId: string;
  backLabel?: string;
  onBack: () => void;
  onBackToLedger: () => void;
  onNavigateCheckpoint: (checkpointId: string) => void;
  onOpenExpense: (expenseId: string) => void;
  onLoadedLabel?: (label: string) => void;
}

function formatPaymentMethod(method: SettlementDTO['method']): string {
  switch (method) {
    case 'venmo':
      return 'Venmo';
    case 'zelle':
      return 'Zelle';
    case 'cash':
      return 'Cash';
    case 'bank':
      return 'Bank';
    default:
      return method;
  }
}

function formatPeriodRange(startDate: string, endDate: string): string {
  if (!startDate && !endDate) {
    return '';
  }
  if (!startDate) {
    return formatDateWithYear(endDate);
  }
  if (!endDate || startDate === endDate) {
    return formatDateWithYear(startDate);
  }
  const startYear = startDate.slice(0, 4);
  const endYear = endDate.slice(0, 4);
  if (startYear === endYear) {
    return `${formatShortDate(startDate)} – ${formatDateWithYear(endDate)}`;
  }
  return `${formatDateWithYear(startDate)} – ${formatDateWithYear(endDate)}`;
}

function matchesItemFilter(
  category: string,
  tags: string[],
  activeCategory: string,
  activeTag: string,
): boolean {
  if (activeCategory && category.toLowerCase() !== activeCategory.toLowerCase()) {
    return false;
  }
  if (activeTag && !tags.includes(activeTag)) {
    return false;
  }
  return true;
}

export function SettlementDetailView({
  groupId,
  groupCurrency = 'USD',
  groupCategoryIcons,
  checkpointId,
  currentUserId,
  backLabel = 'Back to Ledger',
  onBack,
  onBackToLedger,
  onNavigateCheckpoint,
  onOpenExpense,
  onLoadedLabel,
}: SettlementDetailViewProps) {
  const [detail, setDetail] = useState<SettlementCheckpointDetailResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [errorStatus, setErrorStatus] = useState<number | null>(null);
  const [activeCategory, setActiveCategory] = useState('');
  const [activeTag, setActiveTag] = useState('');

  // Reset filters when switching checkpoints or groups.
  useEffect(() => {
    setActiveCategory('');
    setActiveTag('');
    setDetail(null);
    setError('');
    setErrorStatus(null);
  }, [groupId, checkpointId]);

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError('');
    setErrorStatus(null);
    api
      .getSettlementDetail(
        groupId,
        checkpointId,
        {
          category: activeCategory || undefined,
          tag: activeTag || undefined,
        },
        controller.signal,
      )
      .then((res) => {
        if (controller.signal.aborted) {
          return;
        }
        setDetail(res);
        setLoading(false);
        onLoadedLabel?.(res.label);
      })
      .catch((err) => {
        if (controller.signal.aborted) {
          return;
        }
        setLoading(false);
        if (err instanceof ApiError) {
          setErrorStatus(err.status);
          if (err.status === 403) {
            setError('You do not have access to this settlement cycle.');
          } else if (err.status === 404) {
            setError('This settlement cycle could not be found in this group.');
          } else {
            setError(err.message || 'Failed to load settlement details.');
          }
        } else {
          setError('Failed to load settlement details.');
        }
      });
    return () => controller.abort();
  }, [groupId, checkpointId, activeCategory, activeTag, onLoadedLabel]);

  const spending = detail?.spending ?? null;
  const hasActiveFilter = Boolean(activeCategory || activeTag);
  const availableCategories = spending?.available_categories ?? [];
  const availableTags = spending?.available_tags ?? [];
  const showFilterCard =
    spending !== null &&
    (availableCategories.length > 0 || availableTags.length > 0 || hasActiveFilter);

  const sortedCategories = useMemo(() => {
    if (!spending) return [];
    return [...spending.by_category].sort((a, b) => {
      if (b.net_spend_minor !== a.net_spend_minor) {
        return b.net_spend_minor - a.net_spend_minor;
      }
      return a.category.localeCompare(b.category);
    });
  }, [spending]);

  const maxCatNet = Math.max(
    1,
    ...sortedCategories.map((c) => Math.max(0, c.net_spend_minor)),
  );

  const sortedTags = useMemo(() => {
    if (!spending) return [];
    return [...spending.by_tag].sort((a, b) => {
      if (b.net_spend_minor !== a.net_spend_minor) {
        return b.net_spend_minor - a.net_spend_minor;
      }
      return a.tag.localeCompare(b.tag);
    });
  }, [spending]);

  const maxTagNet = Math.max(
    1,
    ...sortedTags.map((t) => Math.max(0, t.net_spend_minor)),
  );

  const filteredExpenses: SettlementDetailExpenseDTO[] = useMemo(() => {
    if (!detail) return [];
    return detail.expenses.filter((exp) =>
      matchesItemFilter(exp.category, exp.tags, activeCategory, activeTag),
    );
  }, [detail, activeCategory, activeTag]);

  const filteredRefunds: SettlementDetailRefundDTO[] = useMemo(() => {
    if (!detail) return [];
    return detail.refunds.filter((ref) =>
      matchesItemFilter(ref.category, ref.tags, activeCategory, activeTag),
    );
  }, [detail, activeCategory, activeTag]);

  const filteredAdjustments: SettlementDetailAdjustmentDTO[] = useMemo(() => {
    if (!detail) return [];
    return detail.adjustments.filter((adj) =>
      matchesItemFilter(adj.category, adj.tags, activeCategory, activeTag),
    );
  }, [detail, activeCategory, activeTag]);

  const filteredItemCount =
    filteredExpenses.length + filteredRefunds.length + filteredAdjustments.length;

  const clearFilters = () => {
    setActiveCategory('');
    setActiveTag('');
  };

  if (loading && !detail) {
    return (
      <section className="stack-md" aria-label="Settlement details">
        <div className="detail-toolbar">
          <button type="button" className="btn btn-sm" onClick={onBack}>
            ← {backLabel}
          </button>
        </div>
        <div className="card">
          <p className="muted" style={{ margin: 0 }}>
            Loading settlement details…
          </p>
        </div>
      </section>
    );
  }

  if (error && !detail) {
    return (
      <section className="stack-md" aria-label="Settlement details">
        <div className="detail-toolbar">
          <button type="button" className="btn btn-sm" onClick={onBack}>
            ← {backLabel}
          </button>
        </div>
        <div className="card stack-sm" role="alert">
          <h2 className="spending-title" style={{ margin: 0 }}>
            {errorStatus === 403
              ? 'Access Restricted'
              : errorStatus === 404
                ? 'Settlement Not Found'
                : 'Unable to Load Settlement'}
          </h2>
          <p className="muted" style={{ margin: 0 }}>
            {error}
          </p>
          <div>
            <button type="button" className="btn btn-primary btn-sm" onClick={onBackToLedger}>
              Back to Ledger
            </button>
          </div>
        </div>
      </section>
    );
  }

  if (!detail || !spending) {
    return null;
  }

  const periodRange = formatPeriodRange(detail.period_start_date, detail.period_end_date);

  return (
    <section className="stack-md" aria-labelledby="settlement-detail-heading">
      <div className="settlement-detail-nav">
        <button type="button" className="btn btn-sm" onClick={onBack}>
          ← {backLabel}
        </button>

        <div className="flex-wrap" style={{ gap: '0.45rem' }}>
          {(detail.previous_checkpoint_id || detail.next_checkpoint_id) && (
            <div className="cycle-pager" role="group" aria-label="Cycle timeline navigation">
              {detail.previous_checkpoint_id ? (
                <button
                  type="button"
                  className="btn btn-sm"
                  aria-label={`Previous cycle C${detail.seq - 1}`}
                  onClick={() => onNavigateCheckpoint(detail.previous_checkpoint_id!)}
                >
                  ← C{detail.seq - 1}
                </button>
              ) : (
                <span />
              )}
              {detail.next_checkpoint_id ? (
                <button
                  type="button"
                  className="btn btn-sm"
                  aria-label={`Next cycle C${detail.seq + 1}`}
                  onClick={() => onNavigateCheckpoint(detail.next_checkpoint_id!)}
                >
                  C{detail.seq + 1} →
                </button>
              ) : null}
            </div>
          )}
          <CopyLinkButton
            target={{ kind: 'settlement', groupId, checkpointId }}
            ariaLabel={`Copy link to settlement ${detail.label}`}
          />
        </div>
      </div>

      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}

      <article className="card settlement-hero-card stack-sm">
        <div className="settlement-hero-top">
          <div className="stack-xs">
            <div className="flex-wrap">
              <h2 id="settlement-detail-heading" className="spending-title" style={{ margin: 0 }}>
                Settlement {detail.label}
              </h2>
              <span className="badge badge-ok">Settled up</span>
            </div>
            <p className="card-meta" style={{ margin: 0 }}>
              Settled {formatDateWithYear(detail.settled_date)}
              {periodRange ? ` · Covers ${periodRange}` : ''}
            </p>
          </div>

          <div className="settlement-hero-net">
            <div className="spending-stat-label">Net Balance Settled</div>
            <div
              className={`settlement-hero-amount mono tabular ${
                detail.net_settled_minor > 0
                  ? 'tone-pos'
                  : detail.net_settled_minor < 0
                    ? 'tone-neg'
                    : ''
              }`}
            >
              {formatMinor(Math.abs(detail.net_settled_minor), groupCurrency)}
              {detail.net_settled_minor !== 0 && (
                <span className="visually-hidden">
                  {detail.net_settled_minor > 0 ? ' you received' : ' you paid'}
                </span>
              )}
            </div>
            {detail.net_settled_minor !== 0 && (
              <div className="spending-stat-sub" aria-hidden="true">
                {detail.net_settled_minor > 0 ? 'You received' : 'You paid'}
              </div>
            )}
          </div>
        </div>

        {detail.payments.length > 0 && (
          <div className="settlement-payments-list" aria-label="Settlement payments">
            <div className="spending-filter-label">
              {detail.payments.length === 1 ? 'Payment' : `Payments (${detail.payments.length})`}
            </div>
            {detail.payments.map((st) => {
              const fromLabel = st.from_user_id === currentUserId ? 'You' : st.from_name || 'Someone';
              const toLabel = st.to_user_id === currentUserId ? 'you' : st.to_name || 'Someone';
              const fxBadge = formatForeignBadge(
                st.original_amount_minor,
                st.original_currency,
                st.amount_minor,
                st.currency || groupCurrency,
              );
              return (
                <div key={st.id} className="settlement-payment-row">
                  <div className="settlement-payment-info">
                    <div className="flex-wrap">
                      <strong>
                        {fromLabel} paid {toLabel}
                      </strong>
                      <span className="badge badge-ok">{formatPaymentMethod(st.method)}</span>
                      {fxBadge && (
                        <span className="badge badge-fx tabular" title={st.fx_rate ? `Rate: 1 ${st.original_currency} = ${st.fx_rate} ${st.currency || groupCurrency}` : undefined}>
                          {fxBadge}
                        </span>
                      )}
                    </div>
                    <div className="card-meta">
                      {formatDateWithYear(st.settled_date)}
                      {st.note ? ` · ${st.note}` : ''}
                    </div>
                  </div>
                  <div className="mono tabular tone-pos settlement-payment-amount">
                    {formatMinor(st.amount_minor, groupCurrency)}
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </article>

      {showFilterCard && (
        <div className="card spending-filters-card stack-sm">
          <div className="flex-between">
            <span className="spending-filter-heading">Filter Cycle Breakdown</span>
            {hasActiveFilter && (
              <button type="button" className="btn btn-sm" onClick={clearFilters}>
                Clear filters
              </button>
            )}
          </div>

          {availableCategories.length > 0 && (
            <div className="spending-filter-group">
              <span className="spending-filter-label">Category</span>
              <div
                className="tag-chips"
                role="group"
                aria-label="Filter settlement spending by category"
              >
                {availableCategories.map((cat) => {
                  const pressed = activeCategory.toLowerCase() === cat.toLowerCase();
                  return (
                    <button
                      key={cat}
                      type="button"
                      className="chip chip-category"
                      aria-pressed={pressed}
                      onClick={() => setActiveCategory(pressed ? '' : cat)}
                    >
                      {cat}
                    </button>
                  );
                })}
              </div>
            </div>
          )}

          {availableTags.length > 0 && (
            <div className="spending-filter-group">
              <span className="spending-filter-label">Tags</span>
              <div
                className="tag-chips"
                role="group"
                aria-label="Filter settlement spending by tag"
              >
                {availableTags.map((tag) => {
                  const pressed = activeTag === tag;
                  return (
                    <button
                      key={tag}
                      type="button"
                      className="chip"
                      aria-pressed={pressed}
                      onClick={() => setActiveTag(pressed ? '' : tag)}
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

      <div className="spending-stat-grid">
        <article className="card spending-stat-card">
          <div className="spending-stat-label">Gross Spend</div>
          <div className="spending-stat-value mono tabular">
            {formatMinor(spending.gross_spend_minor, groupCurrency)}
          </div>
          <div className="spending-stat-sub">Settled expenses</div>
        </article>

        <article className="card spending-stat-card">
          <div className="spending-stat-label">Confirmed Refunds</div>
          <div className="spending-stat-value mono tabular tone-pos">
            {spending.confirmed_refunds_minor > 0
              ? `-${formatMinor(spending.confirmed_refunds_minor, groupCurrency)}`
              : formatMinor(0, groupCurrency)}
          </div>
          <div className="spending-stat-sub">Credited to parent</div>
        </article>

        <article className="card spending-stat-card spending-stat-card-net">
          <div className="spending-stat-label">Net Spend</div>
          <div className="spending-stat-value mono tabular">
            {formatMinor(spending.net_spend_minor, groupCurrency)}
          </div>
          <div className="spending-stat-sub">Gross minus Refunds</div>
        </article>

        <article className="card spending-stat-card">
          <div className="spending-stat-label">Total Payments</div>
          <div className="spending-stat-value mono tabular tone-pos">
            {formatMinor(detail.total_payment_minor, groupCurrency)}
          </div>
          <div className="spending-stat-sub">
            {detail.payments.length}{' '}
            {detail.payments.length === 1 ? 'transfer' : 'transfers'}
          </div>
        </article>
      </div>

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
            No categorized spending matches the current filter in {detail.label}.
          </p>
        ) : (
          <div className="spending-tag-list">
            {sortedCategories.map((item) => {
              const pct = Math.max(
                0,
                Math.min(
                  100,
                  Math.round((Math.max(0, item.net_spend_minor) / maxCatNet) * 100),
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
                  onClick={() => setActiveCategory(isSelected ? '' : item.category)}
                >
                  <div className="spending-tag-head">
                    <span className="spending-tag-name">{item.category}</span>
                    <span className="spending-tag-amounts mono tabular">
                      <strong>{formatMinor(item.net_spend_minor, groupCurrency)}</strong>
                      {item.confirmed_refunds_minor > 0 && (
                        <span className="tone-pos spending-tag-callout">
                          (after -{formatMinor(item.confirmed_refunds_minor, groupCurrency)} refund)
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
            {hasActiveFilter
              ? `No tagged spending matches the current filter in ${detail.label}.`
              : `No tagged expenses in ${detail.label}.`}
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
                  onClick={() => setActiveTag(isSelected ? '' : item.tag)}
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
      </article>

      <section className="stack-sm" aria-labelledby="settled-items-heading">
        <div className="section-label">
          <h3
            id="settled-items-heading"
            style={{ margin: 0, font: 'inherit', letterSpacing: 'inherit', textTransform: 'inherit' }}
          >
            Settled Items ({filteredItemCount})
          </h3>
        </div>

        {filteredItemCount === 0 ? (
          <div className="empty-cycle">
            {hasActiveFilter
              ? `No settled items match the selected filter in ${detail.label}.`
              : `No expenses, refunds, or adjustments settled in ${detail.label}.`}
          </div>
        ) : (
          <div className="feed-list">
            {filteredAdjustments.map((adj) => (
              <article key={adj.id} className="ledger-card ledger-card-settled ledger-card-adj-settled">
                <button
                  type="button"
                  className="card-click"
                  onClick={() => onOpenExpense(adj.expense_id)}
                >
                  <div className="card-main">
                    <DateBadge date={adj.baseline_settled_date} />
                    <div className="card-left">
                      <div className="card-title-row">
                        <span>
                          <span aria-hidden="true">⇄</span>{' '}
                          {adj.kind === 'reversal' ? 'Reversal' : 'Adjustment'} ·{' '}
                          <span aria-hidden="true">
                            {resolveItemIcon(adj.icon, adj.category, groupCategoryIcons)}
                          </span>{' '}
                          {adj.description}
                        </span>
                        {adj.category && (
                          <span className="badge badge-category">{adj.category}</span>
                        )}
                      </div>
                      <div className="card-meta">
                        From {adj.baseline_checkpoint_label} (
                        {formatShortDate(adj.baseline_settled_date)}) · {adj.summary}
                      </div>
                    </div>
                    <div className="card-right">
                      <div
                        className={`card-amount tabular ${
                          adj.delta_minor > 0
                            ? 'tone-pos'
                            : adj.delta_minor < 0
                              ? 'tone-neg'
                              : ''
                        }`}
                      >
                        {formatSignedMinor(adj.delta_minor, groupCurrency)}
                      </div>
                      <div className="card-meta">Delta settled</div>
                    </div>
                  </div>
                  <div className="adj-grid">
                    <div>
                      <div className="adj-col-label">
                        Baseline ({adj.baseline_checkpoint_label})
                      </div>
                      <div className="adj-col-val tabular">
                        {formatMinor(adj.baseline_total_minor, groupCurrency)}
                      </div>
                    </div>
                    <div>
                      <div className="adj-col-label">Updated to</div>
                      <div className="adj-col-val tabular">
                        {formatMinor(adj.updated_total_minor, groupCurrency)}
                      </div>
                    </div>
                    <div className="adj-col-delta">
                      <div className="adj-col-label">Settled delta</div>
                      <div
                        className={`adj-col-val tabular ${
                          adj.delta_minor > 0
                            ? 'tone-pos'
                            : adj.delta_minor < 0
                              ? 'tone-neg'
                              : ''
                        }`}
                      >
                        {formatSignedMinor(adj.delta_minor, groupCurrency)}
                      </div>
                    </div>
                  </div>
                </button>
                <div className="ledger-card-adj-footer">
                  <CopyLinkButton
                    target={{ kind: 'expense', groupId, expenseId: adj.expense_id }}
                    iconOnly
                    ariaLabel={`Copy link to ${adj.kind === 'reversal' ? 'reversal' : 'adjustment'} ${adj.description}`}
                  />
                </div>
              </article>
            ))}

            {filteredExpenses.map((exp) => {
              const paidBy =
                exp.paid_by_user_id === currentUserId
                  ? 'You paid'
                  : `${exp.paid_by_name || 'Someone'} paid`;
              return (
                <article key={exp.snapshot_id} className="ledger-card ledger-card-settled">
                  <button
                    type="button"
                    className="card-click"
                    onClick={() => onOpenExpense(exp.expense_id)}
                  >
                    <div className="card-main">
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
                                {secondary && <span className="card-meta" style={{ fontWeight: 500 }}> · {secondary}</span>}
                              </span>
                            );
                          })()}
                          {exp.category && (
                            <span className="badge badge-category">{exp.category}</span>
                          )}
                          {exp.has_been_edited && (
                            <span className="badge badge-warn">Edited after cycle</span>
                          )}
                        </div>
                        <div className="card-meta">
                          {paidBy}{' '}
                          {formatMinor(exp.total_minor, groupCurrency)} · Your settled share:{' '}
                          {formatMinor(exp.owed_minor, groupCurrency)}
                        </div>
                      </div>
                      <div className="card-right">
                        <div className="card-amount tabular">
                          {formatMinor(exp.total_minor, groupCurrency)}
                        </div>
                        <div
                          className={`card-net tabular ${
                            exp.user_net_minor > 0
                              ? 'tone-pos'
                              : exp.user_net_minor < 0
                                ? 'tone-neg'
                                : 'muted'
                          }`}
                        >
                          {formatSignedMinor(exp.user_net_minor, groupCurrency)}
                        </div>
                      </div>
                    </div>
                  </button>
                </article>
              );
            })}

            {filteredRefunds.map((sr) => {
              const receivedBy =
                sr.received_by_user_id === currentUserId
                  ? 'Received by you'
                  : `Received by ${sr.received_by_name || 'Someone'}`;
              return (
                <article key={sr.snapshot_id} className="ledger-card ledger-card-settled">
                  <button
                    type="button"
                    className="card-click"
                    onClick={() => onOpenExpense(sr.expense_id)}
                  >
                    <div className="card-main">
                      <DateBadge date={sr.refund_date} />
                      <div className="card-left">
                        <div className="card-title-row">
                          <span>
                            <span aria-hidden="true">↩</span> {formatRefundTitle(sr.description, sr.parent_description)}
                          </span>
                          <span className="badge badge-ok">Settled refund</span>
                          {sr.category && (
                            <span className="badge badge-category">{sr.category}</span>
                          )}
                        </div>
                        <div className="card-meta">
                          Linked to{' '}
                          {sr.parent_description || 'expense'} · {receivedBy}{' '}
                          {formatMinor(sr.amount_minor, groupCurrency)} · Your credit:{' '}
                          {formatMinor(sr.credited_minor, groupCurrency)}
                        </div>
                      </div>
                      <div className="card-right">
                        <div className="card-amount tabular tone-pos">
                          -{formatMinor(sr.amount_minor, groupCurrency)}
                        </div>
                        <div
                          className={`card-net tabular ${
                            sr.user_net_minor > 0
                              ? 'tone-pos'
                              : sr.user_net_minor < 0
                                ? 'tone-neg'
                                : 'muted'
                          }`}
                        >
                          {formatSignedMinor(sr.user_net_minor, groupCurrency)}
                        </div>
                      </div>
                    </div>
                  </button>
                </article>
              );
            })}
          </div>
        )}
      </section>
    </section>
  );
}
