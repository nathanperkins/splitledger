import { type ExpenseDetailDTO } from '../../api/client';
import { formatDateWithYear } from '../../lib/dates';
import { formatExpenseTitle, formatRefundTitle } from '../../lib/expenseLabel';
import {
  formatMinor,
  formatSignedMinor,
  type SupportedCurrency,
} from '../../lib/money';
import { CopyLinkButton } from '../ui/CopyLinkButton';

interface ItemDetailRefundsProps {
  groupId: string;
  expenseId: string;
  detail: ExpenseDetailDTO;
  groupCurrency: SupportedCurrency;
  currentUserId: string;
  memberNameById: Record<string, string>;
  focusRefundId?: string;
  offline: boolean;
  mutatingRefundIds: Set<string>;
  onConfirmRefund: (refundId: string) => void;
  onRequestDeleteRefund: (refund: ExpenseDetailDTO['refunds'][number]) => void;
}

export function ItemDetailRefunds({
  groupId,
  expenseId,
  detail,
  groupCurrency,
  currentUserId,
  memberNameById,
  focusRefundId,
  offline,
  mutatingRefundIds,
  onConfirmRefund,
  onRequestDeleteRefund,
}: ItemDetailRefundsProps) {
  if (detail.refunds.length === 0) {
    return null;
  }

  return (
    <section className="stack-sm" aria-labelledby="linked-refunds-heading">
      <h3 id="linked-refunds-heading" className="history-heading">
        Linked Refunds ({detail.refunds.length})
      </h3>
      <div className="stack-sm">
        {detail.refunds.map((ref) => {
          const isPending = ref.status === 'pending';
          const creditList = Object.entries(ref.credited_by_user)
            .filter(([, c]) => c > 0)
            .sort(([a], [b]) => a.localeCompare(b))
            .map(([uid, c]) => `${memberNameById[uid] ?? uid} ${formatMinor(c, groupCurrency)}`);

          return (
            <div
              key={ref.id}
              id={`refund-${ref.id}`}
              data-highlighted={focusRefundId === ref.id ? 'true' : undefined}
              className={`refund-detail-card ${
                isPending ? 'refund-detail-pending' : 'refund-detail-confirmed'
              }`}
            >
              <div className="card-main">
                <div className="card-left">
                  <div className="card-title-row">
                    <span>
                      ↩ {formatRefundTitle(ref.description, formatExpenseTitle(detail.payee, detail.description))}
                    </span>
                    <span
                      className={`badge ${isPending ? 'badge-warn' : 'badge-ok'}`}
                    >
                      {isPending ? 'Pending credit' : 'Confirmed'}
                    </span>
                    <span className="badge">{ref.mode}</span>
                    {ref.is_settled && <span className="badge">Settled</span>}
                  </div>
                  <div className="card-meta">
                    {formatDateWithYear(ref.refund_date)} · Received by{' '}
                    {ref.received_by_user_id === currentUserId
                      ? 'you'
                      : ref.received_by_name ||
                        memberNameById[ref.received_by_user_id] ||
                        'Member'}
                    {ref.note ? ` · ${ref.note}` : ''}
                  </div>
                  {ref.refunded_items.length > 0 && (
                    <div className="card-meta tabular">
                      Items:{' '}
                      {ref.refunded_items
                        .map(
                          (ri) =>
                            `${ri.quantity}× ${ri.name || 'Item'} (${formatMinor(ri.amount_minor, groupCurrency)})`,
                        )
                        .join(', ')}
                    </div>
                  )}
                  {creditList.length > 0 && (
                    <div className="card-meta tabular">
                      Credited: {creditList.join(' · ')}
                    </div>
                  )}
                </div>

                <div className="card-right">
                  <div
                    className={`card-amount tabular ${
                      isPending ? 'muted' : 'tone-pos'
                    }`}
                  >
                    -{formatMinor(ref.amount_minor, groupCurrency)}
                  </div>
                  <div
                    className={`card-net tabular ${
                      isPending
                        ? 'muted'
                        : ref.user_net_minor > 0
                          ? 'tone-pos'
                          : ref.user_net_minor < 0
                            ? 'tone-neg'
                            : 'muted'
                    }`}
                  >
                    {isPending
                      ? `${formatMinor(0, groupCurrency)} impact`
                      : `You: ${formatSignedMinor(ref.user_net_minor, groupCurrency)}`}
                  </div>
                </div>
              </div>

              <div className="refund-detail-actions">
                <CopyLinkButton
                  target={{
                    kind: 'expense',
                    groupId,
                    expenseId,
                    refundId: ref.id,
                  }}
                  ariaLabel={`Copy link to refund ${formatRefundTitle(ref.description, formatExpenseTitle(detail.payee, detail.description))}`}
                />
                {!ref.is_settled && isPending && (
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    disabled={offline || mutatingRefundIds.has(ref.id)}
                    title={offline ? 'Requires an internet connection' : undefined}
                    onClick={() => onConfirmRefund(ref.id)}
                  >
                    {mutatingRefundIds.has(ref.id)
                      ? 'Working…'
                      : 'Confirm credit'}
                  </button>
                )}
                {!ref.is_settled && (
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    disabled={offline || mutatingRefundIds.has(ref.id)}
                    title={offline ? 'Requires an internet connection' : undefined}
                    onClick={() => onRequestDeleteRefund(ref)}
                  >
                    Delete
                  </button>
                )}
              </div>
            </div>
          );
        })}
      </div>
    </section>
  );
}
