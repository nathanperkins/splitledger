import type { ExpenseDetailDTO, GroupMemberDTO } from '../../api/client';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import { formatMinor, formatSignedMinor, type SupportedCurrency } from '../../lib/money';
import { refundNetDeltaForUser, type RefundPreviewResult } from '../../lib/refunds';

export function RefundParentSummary({
  expense,
  currency,
  remainingRefundableMinor,
}: {
  expense: ExpenseDetailDTO;
  currency: SupportedCurrency;
  remainingRefundableMinor: number;
}) {
  return (
    <div className="refund-parent-summary">
      <div className="flex-between">
        <strong>
          {expense.icon ? `${expense.icon} ` : ''}
          {formatExpenseTitle(expense.payee, expense.description)}
        </strong>
        <span className="mono tabular" style={{ fontWeight: 750 }}>
          {formatMinor(expense.amount_minor, currency)}
        </span>
      </div>
      <div className="card-meta tabular">
        Paid by {expense.paid_by_name} · Original splits:{' '}
        {expense.splits
          .map((s) => `${s.user_name} ${formatMinor(s.owed_minor, currency)}`)
          .join(' · ')}
        {expense.tax_minor > 0 ? ` (incl. ${formatMinor(expense.tax_minor, currency)} tax)` : ''}
        {expense.tip_minor > 0 ? ` (incl. ${formatMinor(expense.tip_minor, currency)} tip)` : ''}
        {remainingRefundableMinor < expense.amount_minor
          ? ` · Remaining refundable: ${formatMinor(remainingRefundableMinor, currency)}`
          : ''}
      </div>
    </div>
  );
}

export function RefundCreditPreview({
  preview,
  status,
  receivedBy,
  members,
  memberNames,
  currentUserId,
  currency,
  zeroStr,
}: {
  preview: RefundPreviewResult;
  status: 'confirmed' | 'pending';
  receivedBy: string;
  members: GroupMemberDTO[];
  memberNames: Record<string, string>;
  currentUserId: string;
  currency: SupportedCurrency;
  zeroStr: string;
}) {
  return (
    <div
      className={`preview-box ${
        preview.error ? '' : status === 'pending' ? 'preview-box-warn' : 'preview-box-ok'
      }`}
    >
      <div className="flex-between">
        <strong>Live Credit Breakdown · Received by {memberNames[receivedBy] ?? 'Member'}</strong>
        {preview.amountMinor > 0 && (
          <strong className="mono tabular">-{formatMinor(preview.amountMinor, currency)}</strong>
        )}
      </div>
      {preview.error ? (
        <span className="muted">{preview.error}</span>
      ) : (
        <div className="refund-preview-rows">
          {members.map((m) => {
            const credit = preview.creditedByUser[m.id] ?? 0;
            const delta = refundNetDeltaForUser(
              preview.creditedByUser,
              receivedBy,
              preview.amountMinor,
              m.id,
              status,
            );
            return (
              <div key={m.id} className="refund-preview-row tabular">
                <span>
                  {m.name}
                  {m.id === currentUserId ? ' (You)' : ''} credited{' '}
                  <strong className="mono">{formatMinor(credit, currency)}</strong>
                </span>
                <span
                  className={`mono ${delta > 0 ? 'tone-pos' : delta < 0 ? 'tone-neg' : 'muted'}`}
                >
                  {status === 'pending'
                    ? `${zeroStr} (pending)`
                    : `Net ${formatSignedMinor(delta, currency)}`}
                </span>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
