import type { GroupDetailDTO, LedgerResponse } from '../../api/client';
import { formatMinor, formatNum, normalizeCurrency } from '../../lib/money';
import { formatShortDate } from '../../lib/dates';

interface BalanceCardProps {
  group: GroupDetailDTO;
  ledger: LedgerResponse;
  currentUserId: string;
  readOnlyOffline?: boolean;
  pendingSyncCount?: number;
  onAddExpense: () => void;
  onScanReceipt: () => void;
  onSettleUp: () => void;
  onRemindToSettle: (fromUserId?: string) => void;
}

export function defaultSplitRatioLabel(group: GroupDetailDTO): string {
  const mode = group.default_split_mode;
  const cfg = group.default_split_config;
  if (mode === 'percent' && cfg.percents) {
    const vals = group.members
      .filter((m) => m.id in cfg.percents!)
      .map((m) => `${formatNum(cfg.percents![m.id] ?? 0)}`);
    if (vals.length > 0) {
      return `${vals.join('/')}%`;
    }
  }
  if (mode === 'shares' && cfg.shares) {
    const vals = group.members
      .filter((m) => m.id in cfg.shares!)
      .map((m) => `${formatNum(cfg.shares![m.id] ?? 0)}`);
    if (vals.length > 0) {
      return `${vals.join(':')} shares`;
    }
  }
  return group.members.length === 2 ? '50/50' : 'equal';
}

export function describeDefaultSplit(group: GroupDetailDTO): string {
  return `Default ${defaultSplitRatioLabel(group)}`;
}

export function BalanceCard({
  group,
  ledger,
  currentUserId,
  readOnlyOffline = false,
  pendingSyncCount = 0,
  onAddExpense,
  onScanReceipt,
  onSettleUp,
  onRemindToSettle,
}: BalanceCardProps) {
  const groupCurrency = normalizeCurrency(ledger.currency ?? group.currency);
  const zeroFormatted = formatMinor(0, groupCurrency);
  const bal = ledger.your_balance_minor;
  const otherMembers = group.members.filter((m) => m.id !== currentUserId);
  const owedToYou = ledger.simplified_transfers.filter(
    (t) => t.to_user_id === currentUserId && t.amount_minor > 0,
  );
  const cpDate = ledger.latest_checkpoint
    ? formatShortDate(ledger.latest_checkpoint.settled_date)
    : '';

  const hasAnyItems =
    ledger.due_recurring.length > 0 ||
    ledger.open_adjustments.length > 0 ||
    ledger.open_expenses.length > 0 ||
    ledger.open_refunds.length > 0 ||
    ledger.open_settlements.length > 0 ||
    ledger.settled_count > 0 ||
    ledger.checkpoints.length > 0 ||
    Boolean(cpDate);

  let subtitle = '';
  if (bal === 0) {
    if (!hasAnyItems) {
      subtitle = 'No expenses yet.';
    }
  } else if (bal > 0) {
    const singleOwer = owedToYou.length === 1 ? owedToYou[0] : undefined;
    const singleOther = otherMembers.length === 1 ? otherMembers[0] : undefined;
    if (singleOwer) {
      subtitle = cpDate
        ? `${singleOwer.from_name} owes you across all open items above the ${cpDate} settlement line.`
        : `${singleOwer.from_name} owes you in the current open cycle.`;
    } else if (singleOther) {
      subtitle = cpDate
        ? `${singleOther.name} owes you across all open items above the ${cpDate} settlement line.`
        : `${singleOther.name} owes you in the current open cycle.`;
    } else {
      subtitle = 'Owed to you across all open items above your settlement line.';
    }
  } else {
    const youOwe = ledger.simplified_transfers.filter((t) => t.from_user_id === currentUserId);
    const singleCreditor = youOwe.length === 1 ? youOwe[0] : undefined;
    if (singleCreditor) {
      subtitle = `You owe ${singleCreditor.to_name} in the current open cycle.`;
    } else {
      subtitle = 'You owe the group in the current open cycle.';
    }
  }

  return (
    <section className="card balance-card" aria-labelledby="your-balance-heading">
      <div className="balance-top">
        <div>
          <div id="your-balance-heading" className="balance-eyebrow">
            Your Balance · {group.icon ? `${group.icon} ` : ''}
            {group.name} ({describeDefaultSplit(group)})
            {readOnlyOffline && (
              <>
                {' '}
                <span className="badge badge-warn">Offline · Cached</span>
              </>
            )}
          </div>
          <div
            className={`balance-amount tabular ${bal > 0 ? 'tone-pos' : bal < 0 ? 'tone-neg' : ''}`}
          >
            {bal === 0 ? (
              `Settled up (${zeroFormatted})`
            ) : (
              <>
                {formatMinor(Math.abs(bal), groupCurrency)}
                <span className="visually-hidden">{bal > 0 ? ' owed to you' : ' you owe'}</span>
              </>
            )}
          </div>
          {subtitle && <p className="balance-note">{subtitle}</p>}
          {pendingSyncCount > 0 && (
            <p className="balance-note hint">
              {pendingSyncCount} offline expense{pendingSyncCount === 1 ? '' : 's'} pending sync —
              not yet included above.
            </p>
          )}
        </div>

        <div className="balance-actions">
          {bal < 0 ? (
            <button
              type="button"
              className="btn btn-primary"
              disabled={readOnlyOffline}
              onClick={onSettleUp}
            >
              {groupCurrency === 'USD' ? 'Settle Up (Venmo)' : 'Settle Up'}
            </button>
          ) : bal > 0 ? (
            <>
              {owedToYou.length > 0 && (
                <button
                  type="button"
                  className="btn btn-secondary"
                  onClick={() => onRemindToSettle()}
                >
                  Remind to Settle
                </button>
              )}
              <button
                type="button"
                className="btn btn-secondary"
                disabled={readOnlyOffline}
                onClick={onSettleUp}
              >
                Record Payment
              </button>
            </>
          ) : (
            <span className="settled-pill">✓ All settled up</span>
          )}
        </div>
      </div>

      {group.members.length > 2 && (
        <div className="transfer-row">
          {ledger.simplified_transfers.map((tr) => {
            const canRemind = tr.to_user_id === currentUserId && tr.amount_minor > 0;
            if (canRemind) {
              return (
                <button
                  key={`${tr.from_user_id}-${tr.to_user_id}`}
                  type="button"
                  className="transfer-chip transfer-chip-action"
                  onClick={() => onRemindToSettle(tr.from_user_id)}
                >
                  <strong>{tr.from_name}</strong> pays <strong>you</strong>{' '}
                  <span className="mono tabular" style={{ fontWeight: 700 }}>
                    {formatMinor(tr.amount_minor, groupCurrency)}
                  </span>{' '}
                  <span className="transfer-chip-cta">Remind</span>
                </button>
              );
            }
            return (
              <span key={`${tr.from_user_id}-${tr.to_user_id}`} className="transfer-chip">
                <strong>{tr.from_user_id === currentUserId ? 'You' : tr.from_name}</strong> pays{' '}
                <strong>{tr.to_user_id === currentUserId ? 'you' : tr.to_name}</strong>{' '}
                <span className="mono tabular" style={{ fontWeight: 700 }}>
                  {formatMinor(tr.amount_minor, groupCurrency)}
                </span>
              </span>
            );
          })}
          {ledger.balances
            .filter((b) => b.balance_minor === 0)
            .map((b) => (
              <span key={b.user_id} className="badge badge-ok">
                ✓ {b.user_id === currentUserId ? 'You' : b.name} settled up ({zeroFormatted})
              </span>
            ))}
        </div>
      )}

      <div className="quick-actions">
        <button type="button" className="btn btn-primary btn-sm" onClick={onAddExpense}>
          + Add Expense
        </button>
        <button
          type="button"
          className="btn btn-sm"
          disabled={readOnlyOffline}
          onClick={onScanReceipt}
        >
          Scan Receipt
        </button>
      </div>
    </section>
  );
}
