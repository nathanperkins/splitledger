import type { GroupDetailDTO, LedgerResponse } from '../api/client';
import { formatCents, formatNum, formatSignedCents } from '../lib/money';
import { formatShortDate } from '../lib/dates';

interface BalanceCardProps {
  group: GroupDetailDTO;
  ledger: LedgerResponse;
  currentUserId: string;
  onAddExpense: () => void;
  onScanReceipt: () => void;
  onSettleUp: () => void;
  onOpenDefaultSplit: () => void;
  onInvitePartner: () => void;
  onOpenActivity: () => void;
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
  onAddExpense,
  onScanReceipt,
  onSettleUp,
  onOpenDefaultSplit,
  onInvitePartner,
  onOpenActivity,
}: BalanceCardProps) {
  const bal = ledger.your_balance_cents;
  const otherMembers = group.members.filter((m) => m.id !== currentUserId);
  const cpDate = ledger.latest_checkpoint
    ? formatShortDate(ledger.latest_checkpoint.settled_date)
    : '';

  let subtitle: string;
  if (bal === 0) {
    subtitle = cpDate
      ? `You settled up on ${cpDate} — nothing open above your personal settlement line.`
      : 'All cycles settled to $0.00.';
  } else if (bal > 0) {
    const owesYou = ledger.simplified_transfers.filter(
      (t) => t.to_user_id === currentUserId,
    );
    if (owesYou.length === 1) {
      subtitle = cpDate
        ? `${owesYou[0].from_name} owes you across all open items above the ${cpDate} settlement line.`
        : `${owesYou[0].from_name} owes you in the current open cycle.`;
    } else if (otherMembers.length === 1) {
      subtitle = cpDate
        ? `${otherMembers[0].name} owes you across all open items above the ${cpDate} settlement line.`
        : `${otherMembers[0].name} owes you in the current open cycle.`;
    } else {
      subtitle = 'Owed to you across all open items above your settlement line.';
    }
  } else {
    const youOwe = ledger.simplified_transfers.filter(
      (t) => t.from_user_id === currentUserId,
    );
    if (youOwe.length === 1) {
      subtitle = `You owe ${youOwe[0].to_name} in the current open cycle.`;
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
          </div>
          <div
            className={`balance-amount tabular ${
              bal > 0 ? 'tone-pos' : bal < 0 ? 'tone-neg' : ''
            }`}
          >
            {bal === 0 ? 'Settled up ($0.00)' : formatSignedCents(bal)}
          </div>
          <p className="balance-note">{subtitle}</p>
        </div>

        <div>
          {bal < 0 ? (
            <button
              type="button"
              className="btn btn-primary"
              onClick={onSettleUp}
            >
              Settle Up (Venmo)
            </button>
          ) : bal > 0 ? (
            <button
              type="button"
              className="btn btn-secondary"
              onClick={onSettleUp}
            >
              Record Payment
            </button>
          ) : (
            <span className="settled-pill">✓ All settled up</span>
          )}
        </div>
      </div>

      {group.members.length > 2 && (
        <div className="transfer-row">
          {ledger.simplified_transfers.map((tr) => (
            <span key={`${tr.from_user_id}-${tr.to_user_id}`} className="transfer-chip">
              <strong>{tr.from_user_id === currentUserId ? 'You' : tr.from_name}</strong>{' '}
              pays{' '}
              <strong>{tr.to_user_id === currentUserId ? 'you' : tr.to_name}</strong>{' '}
              <span className="mono tabular" style={{ fontWeight: 700 }}>
                {formatCents(tr.amount_cents)}
              </span>
            </span>
          ))}
          {ledger.balances
            .filter((b) => b.balance_cents === 0)
            .map((b) => (
              <span key={b.user_id} className="badge badge-ok">
                ✓ {b.user_id === currentUserId ? 'You' : b.name} settled up ($0.00)
              </span>
            ))}
        </div>
      )}

      <div className="quick-actions">
        <button type="button" className="btn btn-primary btn-sm" onClick={onAddExpense}>
          + Add Expense
        </button>
        <button type="button" className="btn btn-sm" onClick={onScanReceipt}>
          Scan Receipt
        </button>
        <button type="button" className="btn btn-sm" onClick={onOpenDefaultSplit}>
          Default Split
        </button>
        <button type="button" className="btn btn-sm" onClick={onInvitePartner}>
          Invite Partner
        </button>
        <button type="button" className="btn btn-sm" onClick={onOpenActivity}>
          Activity Log
        </button>
      </div>
    </section>
  );
}
