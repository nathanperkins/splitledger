import { type SpendingWrappedDTO } from '../../api/client';
import { resolveCategoryIcon } from '../../lib/categories';
import { formatDateWithYear } from '../../lib/dates';
import { splitExpenseDisplay } from '../../lib/expenseLabel';
import { formatMinor } from '../../lib/money';

interface SpendingWrappedCardProps {
  wrapped: SpendingWrappedDTO;
  contextLabel: string;
  groupCurrency: string;
  groupCategoryIcons?: Record<string, string>;
  currentUserId?: string;
  isMyShare: boolean;
  showByMember?: boolean;
  onOpenExpense?: (expenseId: string) => void;
}

export function SpendingWrappedCard({
  wrapped,
  contextLabel,
  groupCurrency,
  groupCategoryIcons,
  currentUserId,
  isMyShare,
  showByMember = true,
  onOpenExpense,
}: SpendingWrappedCardProps) {
  const biggest = wrapped.biggest_expense;
  const merchant = wrapped.most_visited_merchant;
  const topMonth = wrapped.highest_spend_month;
  const members = showByMember ? (wrapped.by_member ?? []) : [];
  const expenseWord = wrapped.expense_count === 1 ? 'expense' : 'expenses';
  const refundWord = wrapped.refund_count === 1 ? 'refund' : 'refunds';

  const biggestDisplay = biggest
    ? splitExpenseDisplay(biggest.payee, biggest.description)
    : null;
  const biggestIcon = biggest
    ? resolveCategoryIcon(biggest.category, groupCategoryIcons)
    : '';

  return (
    <article
      className="card stack-md spending-wrapped-card"
      aria-labelledby="spending-wrapped-heading"
    >
      <div className="spending-wrapped-header">
        <div>
          <h3 id="spending-wrapped-heading" className="history-heading">
            Highlights · {contextLabel}
          </h3>
          <p className="card-meta" style={{ margin: '0.15rem 0 0' }}>
            {isMyShare
              ? 'Your share highlights from recorded expenses and confirmed refunds'
              : 'Snapshot of recorded expenses and confirmed refunds'}
          </p>
        </div>
        <span className="badge badge-accent tabular">Wrapped</span>
      </div>

      <dl className="spending-wrapped-grid">
        {biggest && biggestDisplay && (
          <div
            className={`spending-wrapped-tile${
              onOpenExpense ? ' spending-wrapped-tile-interactive' : ''
            }`}
          >
            <dt className="spending-wrapped-label">Biggest Expense</dt>
            <dd className="spending-wrapped-dd">
              {onOpenExpense ? (
                <button
                  type="button"
                  className="spending-wrapped-exp-btn"
                  onClick={() => onOpenExpense(biggest.expense_id)}
                >
                  <span className="spending-wrapped-exp-top">
                    <span className="spending-wrapped-exp-title">
                      <span aria-hidden="true">{biggestIcon}</span>{' '}
                      {biggestDisplay.primary}
                    </span>
                    <strong className="mono tabular spending-wrapped-value">
                      {formatMinor(biggest.amount_minor, groupCurrency)}
                    </strong>
                  </span>
                  <span className="spending-wrapped-sub tabular">
                    {formatDateWithYear(biggest.date)}
                    {biggest.category ? ` · ${biggest.category}` : ''}
                    {biggestDisplay.secondary ? ` · ${biggestDisplay.secondary}` : ''}
                  </span>
                  <span className="visually-hidden">. Open expense details</span>
                </button>
              ) : (
                <>
                  <span className="spending-wrapped-exp-top">
                    <span className="spending-wrapped-exp-title">
                      <span aria-hidden="true">{biggestIcon}</span>{' '}
                      {biggestDisplay.primary}
                    </span>
                    <strong className="mono tabular spending-wrapped-value">
                      {formatMinor(biggest.amount_minor, groupCurrency)}
                    </strong>
                  </span>
                  <span className="spending-wrapped-sub tabular">
                    {formatDateWithYear(biggest.date)}
                    {biggest.category ? ` · ${biggest.category}` : ''}
                    {biggestDisplay.secondary ? ` · ${biggestDisplay.secondary}` : ''}
                  </span>
                </>
              )}
            </dd>
          </div>
        )}

        {merchant && (
          <div className="spending-wrapped-tile">
            <dt className="spending-wrapped-label">Most Visited Merchant</dt>
            <dd className="spending-wrapped-dd">
              <strong className="spending-wrapped-primary">
                {merchant.display_name}
              </strong>
              <span className="spending-wrapped-sub tabular">
                {merchant.visit_count}{' '}
                {merchant.visit_count === 1 ? 'visit' : 'visits'} ·{' '}
                <span className="mono">
                  {formatMinor(merchant.net_spend_minor, groupCurrency)}
                </span>{' '}
                net
              </span>
            </dd>
          </div>
        )}

        {topMonth && (
          <div className="spending-wrapped-tile">
            <dt className="spending-wrapped-label">Highest Spend Month</dt>
            <dd className="spending-wrapped-dd">
              <strong className="spending-wrapped-primary">{topMonth.label}</strong>
              <span className="spending-wrapped-sub tabular">
                <span className="mono">
                  {formatMinor(topMonth.net_spend_minor, groupCurrency)}
                </span>{' '}
                net spend
              </span>
            </dd>
          </div>
        )}

        <div className="spending-wrapped-tile">
          <dt className="spending-wrapped-label">Refunds Recovered</dt>
          <dd className="spending-wrapped-dd">
            <strong
              className={`mono tabular spending-wrapped-value${
                wrapped.total_refunds_recovered_minor > 0 ? ' tone-pos' : ''
              }`}
            >
              {formatMinor(wrapped.total_refunds_recovered_minor, groupCurrency)}
            </strong>
            <span className="spending-wrapped-sub tabular">
              {wrapped.refund_count} confirmed {refundWord}
            </span>
          </dd>
        </div>

        <div className="spending-wrapped-tile">
          <dt className="spending-wrapped-label">Period Activity</dt>
          <dd className="spending-wrapped-dd">
            <strong className="spending-wrapped-primary tabular">
              {wrapped.expense_count} {expenseWord} · {wrapped.refund_count} {refundWord}
            </strong>
            <span className="spending-wrapped-sub">
              {isMyShare ? 'In your share' : 'In selected scope'}
            </span>
          </dd>
        </div>
      </dl>

      {members.length > 0 && (
        <div className="spending-wrapped-members">
          <div className="spending-wrapped-label">
            {isMyShare ? 'Your Share' : 'Per-Member Share'}
          </div>
          <ul className="spending-wrapped-member-list" role="list">
            {members.map((m) => {
              const isYou = Boolean(currentUserId) && m.user_id === currentUserId;
              return (
                <li key={m.user_id} className="spending-wrapped-member-chip">
                  <span className="spending-wrapped-member-name">
                    {m.name}
                    {isYou ? <span className="spending-member-you"> (You)</span> : null}
                  </span>
                  <strong
                    className={`mono tabular${m.net_spend_minor < 0 ? ' tone-pos' : ''}`}
                  >
                    {formatMinor(m.net_spend_minor, groupCurrency)}
                  </strong>
                </li>
              );
            })}
          </ul>
        </div>
      )}
    </article>
  );
}
