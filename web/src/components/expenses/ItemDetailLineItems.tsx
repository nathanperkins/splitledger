import { type ExpenseDetailDTO } from '../../api/client';
import { resolveItemIcon } from '../../lib/categories';
import { formatMinor, type SupportedCurrency } from '../../lib/money';

interface ItemDetailLineItemsProps {
  detail: ExpenseDetailDTO;
  groupCurrency: SupportedCurrency;
  groupCategoryIcons?: Record<string, string>;
  memberNameById: Record<string, string>;
}

export function ItemDetailLineItems({
  detail,
  groupCurrency,
  groupCategoryIcons,
  memberNameById,
}: ItemDetailLineItemsProps) {
  if (detail.items.length === 0) {
    return null;
  }
  const refundableById = Object.fromEntries(
    detail.refundable_items.map((ri) => [ri.expense_item_id, ri]),
  );
  const anyItemRefunded = detail.refundable_items.some((ri) => ri.refunded_quantity > 0);

  return (
    <div>
      <h3 className="history-heading" style={{ marginBottom: '0.4rem' }}>
        Line Items
      </h3>
      <table className="itemized-table">
        <thead>
          <tr>
            <th>Item</th>
            <th>{detail.split_mode === 'itemized' ? 'Assigned' : 'Split'}</th>
            <th className="num">Qty</th>
            <th className="num">Total</th>
          </tr>
        </thead>
        <tbody>
          {detail.items.map((it, idx) => {
            const isProp = it.allocation_mode === 'proportional';
            const refInfo = it.id ? refundableById[it.id] : undefined;
            const splitLabel = isProp
              ? detail.split_mode === 'itemized'
                ? 'Split proportionally across assigned items'
                : 'Proportional charge'
              : detail.split_mode === 'itemized' && it.assigned_user_ids.length > 0
                ? it.assigned_user_ids
                    .map((id) => memberNameById[id] ?? id)
                    .join(', ')
                : detail.split_mode === 'personal'
                  ? `Personal (${formatMinor(0, groupCurrency)} balance impact)`
                  : `Split via group rule (${detail.split_mode})`;
            return (
              <tr key={it.id ?? idx}>
                <td>
                  <div className="flex-wrap">
                    <span>{it.name}</span>
                    {isProp && (
                      <span className="badge">Proportional</span>
                    )}
                    {it.category &&
                      (isProp ||
                        it.category.toLowerCase() !== (detail.category || '').toLowerCase()) && (
                        <span className="badge badge-category">
                          {resolveItemIcon('', it.category, groupCategoryIcons)} {it.category}
                        </span>
                      )}
                  </div>
                  {refInfo && (anyItemRefunded || detail.refunds.length > 0) && (
                    <div style={{ marginTop: '0.2rem' }}>
                      {refInfo.remaining_quantity === 0 ? (
                        <span className="badge badge-ok">
                          Refunded (0 remaining)
                        </span>
                      ) : refInfo.refunded_quantity > 0 ? (
                        <span className="badge badge-warn">
                          {refInfo.remaining_quantity} of {refInfo.quantity} remaining
                        </span>
                      ) : (
                        <span className="hint">
                          {refInfo.remaining_quantity} of {refInfo.quantity} remaining
                        </span>
                      )}
                    </div>
                  )}
                </td>
                <td className="muted">{splitLabel}</td>
                <td className="num">{it.quantity}</td>
                <td className="num">{formatMinor(it.amount_minor, groupCurrency)}</td>
              </tr>
            );
          })}
          {detail.tax_minor > 0 && (
            <tr>
              <td colSpan={3} className="muted">
                {detail.split_mode === 'itemized'
                  ? 'Tax (allocated proportionally)'
                  : 'Tax (on receipt)'}
              </td>
              <td className="num">{formatMinor(detail.tax_minor, groupCurrency)}</td>
            </tr>
          )}
          {detail.tip_minor > 0 && (
            <tr>
              <td colSpan={3} className="muted">
                {detail.split_mode === 'itemized'
                  ? 'Tip (allocated proportionally)'
                  : 'Tip (on receipt)'}
              </td>
              <td className="num">{formatMinor(detail.tip_minor, groupCurrency)}</td>
            </tr>
          )}
        </tbody>
      </table>
    </div>
  );
}
