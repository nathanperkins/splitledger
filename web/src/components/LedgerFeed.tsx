import type {
  AdjustmentDTO,
  GroupMemberDTO,
  LedgerResponse,
  OpenExpenseSummaryDTO,
  SettledItemDTO,
} from '../api/client';
import { formatCents, formatNum, formatSignedCents } from '../lib/money';
import { formatShortDate } from '../lib/dates';
import { EmojiReactions } from './EmojiReactions';

interface LedgerFeedProps {
  ledger: LedgerResponse;
  members: GroupMemberDTO[];
  currentUserId: string;
  searchQuery: string;
  onSearchChange: (q: string) => void;
  activeTag: string;
  onTagChange: (tag: string) => void;
  availableTags: string[];
  showSettled: boolean;
  settledLoading: boolean;
  onToggleSettled: () => void;
  onOpenExpense: (expenseId: string) => void;
  onToggleReaction: (expenseId: string, emoji: string, currentlyReacted: boolean) => void;
}

function splitModeCaption(exp: OpenExpenseSummaryDTO): string {
  switch (exp.split_mode) {
    case 'equal':
      return exp.splits.length === 2 ? 'Equal 50/50' : `Equal (${exp.splits.length} ways)`;
    case 'percent': {
      const sorted = [...exp.splits].sort((a, b) =>
        a.user_id === exp.paid_by_user_id ? -1 : b.user_id === exp.paid_by_user_id ? 1 : a.user_name.localeCompare(b.user_name),
      );
      return `Percent (${sorted.map((s) => `${s.user_name} ${formatNum(s.share_value)}%`).join(' / ')})`;
    }
    case 'exact':
      return 'Exact split';
    case 'shares':
      return `Shares (${exp.splits.map((s) => `${s.user_name} ${formatNum(s.share_value)}`).join(' : ')})`;
    case 'itemized':
      return 'Itemized';
    default:
      return exp.split_mode;
  }
}

export function LedgerFeed({
  ledger,
  members,
  currentUserId,
  searchQuery,
  onSearchChange,
  activeTag,
  onTagChange,
  availableTags,
  showSettled,
  settledLoading,
  onToggleSettled,
  onOpenExpense,
  onToggleReaction,
}: LedgerFeedProps) {
  const memberNames = Object.fromEntries(members.map((m) => [m.id, m.name]));
  const sumMatches = ledger.open_cycle_net_cents === ledger.your_balance_cents;
  const hasOpenItems =
    ledger.open_adjustments.length > 0 ||
    ledger.open_expenses.length > 0 ||
    ledger.open_settlements.length > 0;
  const latestCP = ledger.latest_checkpoint;

  const paidByLabel = (paidById: string, fallbackName: string) =>
    paidById === currentUserId ? 'You paid' : `${fallbackName || memberNames[paidById] || 'Someone'} paid`;

  const renderAdjustmentCard = (adj: AdjustmentDTO) => {
    const baselineShare = adj.baseline_splits[currentUserId] ?? 0;
    const updatedShare = adj.updated_splits[currentUserId] ?? 0;
    const isReversal = adj.kind === 'reversal';
    return (
      <article key={adj.id} className="ledger-card ledger-card-adj">
        <button
          type="button"
          className="card-click"
          onClick={() => onOpenExpense(adj.expense_id)}
        >
          <div className="card-main">
            <div className="card-left">
              <div className="card-title-row">
                <span>
                  ⇄ {isReversal ? 'Reversal' : 'Adjustment'} ·{' '}
                  {adj.icon ? `${adj.icon} ` : ''}
                  {adj.description}
                </span>
                <span className="badge badge-warn">Above settlement line</span>
              </div>
              <div className="card-meta">
                Settled in {adj.baseline_checkpoint_label} (
                {formatShortDate(adj.baseline_settled_date)}) ·{' '}
                {paidByLabel(adj.paid_by_user_id, adj.paid_by_name)}
              </div>
            </div>
            <div className="card-right">
              <div
                className={`card-amount tabular ${
                  adj.delta_cents > 0 ? 'tone-pos' : adj.delta_cents < 0 ? 'tone-neg' : ''
                }`}
              >
                {formatSignedCents(adj.delta_cents)}
              </div>
              <div className="card-meta">Will settle next</div>
            </div>
          </div>

          <div className="adj-grid">
            <div>
              <div className="adj-col-label">Already settled</div>
              <div className="adj-col-val tabular">
                {formatCents(adj.baseline_total_cents)}{' '}
                <span className="muted" style={{ fontWeight: 400 }}>
                  (your share: {formatCents(baselineShare)})
                </span>
              </div>
            </div>
            <div>
              <div className="adj-col-label">Updated to</div>
              <div className="adj-col-val tabular">
                {formatCents(adj.updated_total_cents)}{' '}
                <span className="muted" style={{ fontWeight: 400 }}>
                  (your share: {formatCents(updatedShare)})
                </span>
              </div>
            </div>
            <div>
              <div className="adj-col-label">Will settle next</div>
              <div
                className={`adj-col-val tabular ${
                  adj.delta_cents > 0 ? 'tone-pos' : adj.delta_cents < 0 ? 'tone-neg' : ''
                }`}
              >
                {formatSignedCents(adj.delta_cents)}
              </div>
            </div>
          </div>
        </button>
      </article>
    );
  };

  const renderOpenExpenseCard = (exp: OpenExpenseSummaryDTO) => {
    const shareSummary = exp.splits
      .map((s) => `${s.user_name} ${formatCents(s.owed_cents)}`)
      .join(' · ');
    return (
      <article key={exp.id} className="ledger-card">
        <button
          type="button"
          className="card-click"
          onClick={() => onOpenExpense(exp.id)}
        >
          <div className="card-main">
            <div className="card-left">
              <div className="card-title-row">
                <span>
                  {exp.icon ? `${exp.icon} ` : ''}
                  {exp.description}
                </span>
                {exp.is_backdated && (
                  <span className="badge badge-warn">Backdated</span>
                )}
                {exp.split_mode === 'itemized' && (
                  <span className="badge badge-accent">Itemized</span>
                )}
                {exp.tags.map((t) => (
                  <span key={t} className="badge">
                    #{t}
                  </span>
                ))}
              </div>
              <div className="card-meta">
                {formatShortDate(exp.expense_date)} ·{' '}
                {paidByLabel(exp.paid_by_user_id, exp.paid_by_name)}{' '}
                {formatCents(exp.amount_cents)} · {splitModeCaption(exp)}
                {exp.comment_count > 0
                  ? ` · ${exp.comment_count} ${exp.comment_count === 1 ? 'comment' : 'comments'}`
                  : ''}
              </div>
              {exp.split_mode !== 'equal' && (
                <div className="card-meta tabular">{shareSummary}</div>
              )}
            </div>
            <div className="card-right">
              <div className="card-amount tabular">
                {formatCents(exp.amount_cents)}
              </div>
              <div
                className={`card-net tabular ${
                  exp.user_net_cents > 0
                    ? 'tone-pos'
                    : exp.user_net_cents < 0
                      ? 'tone-neg'
                      : 'muted'
                }`}
              >
                {formatSignedCents(exp.user_net_cents)}
              </div>
            </div>
          </div>
        </button>

        {exp.reactions.length > 0 && (
          <div className="card-footer">
            <EmojiReactions
              reactions={exp.reactions}
              compact
              onToggle={(emoji, reacted) => onToggleReaction(exp.id, emoji, reacted)}
            />
          </div>
        )}
      </article>
    );
  };

  const renderSettledItemCard = (item: SettledItemDTO) => {
    const hasAdj = item.adjusted_delta_cents !== 0;
    return (
      <article key={item.snapshot_id} className="ledger-card ledger-card-settled">
        <button
          type="button"
          className="card-click"
          onClick={() => onOpenExpense(item.expense_id)}
        >
          <div className="card-main">
            <div className="card-left">
              <div className="card-title-row">
                <span>
                  {item.icon ? `${item.icon} ` : ''}
                  {item.description}
                </span>
                <span className="badge">Settled snapshot</span>
                {item.removed_above_line ? (
                  <span className="badge badge-danger">Removed above line</span>
                ) : hasAdj ? (
                  <span className="badge badge-warn">
                    Adjusted {formatSignedCents(item.adjusted_delta_cents)} above line
                  </span>
                ) : null}
              </div>
              <div className="card-meta">
                {formatShortDate(item.expense_date)} ·{' '}
                {paidByLabel(item.paid_by_user_id, item.paid_by_name)}{' '}
                {formatCents(item.total_cents)} · Your settled share:{' '}
                {formatCents(item.owed_cents)} ({item.checkpoint_label} ·{' '}
                {formatShortDate(item.settled_date)})
              </div>
            </div>
            <div className="card-right">
              <div className="card-amount tabular">
                {formatCents(item.total_cents)}
              </div>
              <div className="card-meta">View history</div>
            </div>
          </div>
        </button>
      </article>
    );
  };

  return (
    <div className="stack-md">
      <div className="filter-bar">
        <div className="filter-top-row">
          <label htmlFor="ledger-search" className="visually-hidden">
            Search expenses, comments, or adjustments
          </label>
          <input
            id="ledger-search"
            type="search"
            className="input search-input"
            placeholder="Search descriptions or comments…"
            value={searchQuery}
            onChange={(e) => onSearchChange(e.target.value)}
          />
        </div>
        <div className="tag-row">
          <div className="tag-chips" role="group" aria-label="Filter by tag">
            <button
              type="button"
              className="chip"
              aria-pressed={activeTag === 'all'}
              onClick={() => onTagChange('all')}
            >
              #all
            </button>
            {availableTags.map((tag) => (
              <button
                key={tag}
                type="button"
                className="chip"
                aria-pressed={activeTag === tag}
                onClick={() => onTagChange(tag)}
              >
                #{tag}
              </button>
            ))}
          </div>
          <span className="open-sum-badge tabular">
            Open sum: {formatSignedCents(ledger.open_cycle_net_cents)}{' '}
            {sumMatches ? '✓ matches balance' : '≠ check balance'}
          </span>
        </div>
      </div>

      <div className="section-label">
        <span>
          Open Cycle · Above {latestCP ? 'Your Settlement Line' : 'First Settlement'}
        </span>
      </div>

      {hasOpenItems ? (
        <div className="feed-list">
          {ledger.open_adjustments.map(renderAdjustmentCard)}
          {ledger.open_expenses.map(renderOpenExpenseCard)}
          {ledger.open_settlements.map((st) => {
            const fromLabel = st.from_user_id === currentUserId ? 'You' : st.from_name;
            const toLabel = st.to_user_id === currentUserId ? 'you' : st.to_name;
            return (
              <article
                key={st.id}
                className="ledger-card ledger-card-settlement"
              >
                <div className="card-main">
                  <div className="card-left">
                    <div className="card-title-row">
                      <span>
                        💸 {fromLabel} paid {toLabel}
                      </span>
                      <span className="badge badge-ok">{st.method}</span>
                    </div>
                    <div className="card-meta">
                      {formatShortDate(st.settled_date)}
                      {st.note ? ` · ${st.note}` : ''} · Open until your cycle hits $0.00
                    </div>
                  </div>
                  <div className="card-right">
                    <div className="card-amount tabular tone-pos">
                      {formatCents(st.amount_cents)}
                    </div>
                  </div>
                </div>
              </article>
            );
          })}
        </div>
      ) : (
        <div className="empty-cycle">
          {searchQuery || activeTag !== 'all'
            ? 'No open items match your current filter.'
            : latestCP
              ? `Nothing open above your ${formatShortDate(latestCP.settled_date)} settlement line. Any future edits to settled items will appear as an Adjustment card right here.`
              : 'No expenses yet — click + Add Expense to record your first shared expense.'}
        </div>
      )}

      {latestCP && (
        <>
          <div className="settlement-line" role="separator" aria-label="Personal settlement line">
            <div className="settlement-divider" />
            <span className="settlement-pill">
              ✓ Settled up · {formatShortDate(latestCP.settled_date)} ({latestCP.label})
            </span>
            <div className="settlement-divider" />
          </div>

          {ledger.settled_count > 0 && (
            <div className="settled-toggle-wrap">
              <button
                type="button"
                className="btn btn-sm"
                aria-expanded={showSettled}
                onClick={onToggleSettled}
              >
                {settledLoading
                  ? 'Loading settled items…'
                  : showSettled
                    ? 'Hide settled items ▴'
                    : `Show more (${ledger.settled_count} settled ${
                        ledger.settled_count === 1 ? 'item' : 'items'
                      }) ▾`}
              </button>
            </div>
          )}

          {showSettled && (
            <div className="feed-list">
              {ledger.settled_items.length > 0 ? (
                ledger.settled_items.map(renderSettledItemCard)
              ) : (
                <div className="empty-cycle">
                  {searchQuery || activeTag !== 'all'
                    ? 'No settled items match your current filter.'
                    : 'No settled snapshots recorded yet.'}
                </div>
              )}
            </div>
          )}
        </>
      )}
    </div>
  );
}
