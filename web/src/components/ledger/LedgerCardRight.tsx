import type { AdjustmentDTO } from '../../api/client';
import { formatMinor, formatSignedMinor } from '../../lib/money';
import { UserAvatar } from '../ui/UserAvatar';
import type { AvatarUserResolver } from './ledgerFeedHelpers';

export interface LedgerCardSummaryContext {
  groupCurrency: string;
  currentUserId: string;
  memberNames: Record<string, string>;
  resolveAvatarUser: AvatarUserResolver;
}

export function AdjustmentCardRight({
  adj,
  groupCurrency,
  currentUserId,
  memberNames,
  resolveAvatarUser,
}: LedgerCardSummaryContext & { adj: AdjustmentDTO }) {
  const totalLabel = formatMinor(adj.updated_total_minor, groupCurrency);
  const deltaLabel = formatSignedMinor(adj.delta_minor, groupCurrency);
  const payerName =
    adj.paid_by_user_id === currentUserId
      ? 'You'
      : adj.paid_by_name || memberNames[adj.paid_by_user_id] || 'Someone';
  const payerAvatarUser = resolveAvatarUser(adj.paid_by_user_id, adj.paid_by_name);
  const currentAvatarUser = resolveAvatarUser(currentUserId, 'You');

  return (
    <div className="card-right card-right-expense">
      <div className="card-ledger-row">
        <UserAvatar size="sm" user={payerAvatarUser} className="card-ledger-avatar" />
        <span className="card-ledger-verb muted" aria-hidden="true">
          paid
        </span>
        <span className="card-amount tabular" aria-hidden="true">
          {totalLabel}
        </span>
        <span className="visually-hidden">
          {payerName} paid {totalLabel}
        </span>
      </div>
      {adj.delta_minor === 0 ? (
        <div className="card-net card-non-participant-label card-ledger-status muted">
          No balance impact
        </div>
      ) : (
        <div
          className={`card-ledger-row card-net ${
            adj.delta_minor > 0 ? 'tone-pos' : 'tone-neg'
          }`}
        >
          <UserAvatar size="sm" user={currentAvatarUser} className="card-ledger-avatar" />
          <span className="card-ledger-verb" aria-hidden="true">
            change
          </span>
          <span className="card-ledger-amount tabular" aria-hidden="true">
            {deltaLabel}
          </span>
          <span className="visually-hidden">
            Your net change {deltaLabel}
          </span>
        </div>
      )}
    </div>
  );
}

export function ExpenseCardRight({
  paidByUserId,
  paidByName,
  totalMinor,
  userNetMinor,
  notInvolved,
  groupCurrency,
  currentUserId,
  memberNames,
  resolveAvatarUser,
}: LedgerCardSummaryContext & {
  paidByUserId: string;
  paidByName: string;
  totalMinor: number;
  userNetMinor: number;
  notInvolved: boolean;
}) {
  const totalLabel = formatMinor(totalMinor, groupCurrency);
  const payerName =
    paidByUserId === currentUserId
      ? 'You'
      : paidByName || memberNames[paidByUserId] || 'Someone';
  const payerAvatarUser = resolveAvatarUser(paidByUserId, paidByName);
  const currentAvatarUser = resolveAvatarUser(currentUserId, 'You');
  const netAbsLabel = formatMinor(Math.abs(userNetMinor), groupCurrency);
  const netVerb = userNetMinor > 0 ? 'lent' : 'borrowed';

  return (
    <div className="card-right card-right-expense">
      <div className="card-ledger-row">
        <UserAvatar size="sm" user={payerAvatarUser} className="card-ledger-avatar" />
        <span className="card-ledger-verb muted" aria-hidden="true">
          paid
        </span>
        <span
          className={`card-amount tabular${notInvolved ? ' muted' : ''}`}
          aria-hidden="true"
        >
          {totalLabel}
        </span>
        <span className="visually-hidden">
          {payerName} paid {totalLabel}
        </span>
      </div>
      {notInvolved ? (
        <div className="card-net card-non-participant-label card-ledger-status muted">
          Not involving you
        </div>
      ) : userNetMinor === 0 ? (
        <div className="card-net card-non-participant-label card-ledger-status muted">
          No balance impact
        </div>
      ) : (
        <div
          className={`card-ledger-row card-net ${
            userNetMinor > 0 ? 'tone-pos' : 'tone-neg'
          }`}
        >
          <UserAvatar size="sm" user={currentAvatarUser} className="card-ledger-avatar" />
          <span className="card-ledger-verb" aria-hidden="true">
            {netVerb}
          </span>
          <span className="card-ledger-amount tabular" aria-hidden="true">
            {netAbsLabel}
          </span>
          <span className="visually-hidden">
            You {netVerb} {netAbsLabel}
          </span>
        </div>
      )}
    </div>
  );
}

export function PaymentCardRight({
  fromUserId,
  fromName,
  toUserId,
  toName,
  amountMinor,
  notInvolved,
  groupCurrency,
  currentUserId,
  memberNames,
  resolveAvatarUser,
}: LedgerCardSummaryContext & {
  fromUserId: string;
  fromName: string;
  toUserId: string;
  toName: string;
  amountMinor: number;
  notInvolved: boolean;
}) {
  const amountLabel = formatMinor(amountMinor, groupCurrency);
  const payerName =
    fromUserId === currentUserId
      ? 'You'
      : fromName || memberNames[fromUserId] || 'Someone';
  const receiverName =
    toUserId === currentUserId
      ? 'you'
      : toName || memberNames[toUserId] || 'Someone';
  const payerAvatarUser = resolveAvatarUser(fromUserId, fromName);
  const receiverAvatarUser = resolveAvatarUser(toUserId, toName);
  const currentAvatarUser = resolveAvatarUser(currentUserId, 'You');
  const callerReceived = !notInvolved && toUserId === currentUserId;

  return (
    <div className="card-right card-right-expense card-right-payment">
      <span className="visually-hidden">
        {payerName} paid {receiverName} {amountLabel}
        {notInvolved ? ', not involving you' : ''}
      </span>
      {/* Narrow container compact strip: [A] → [B]   $XX.XX */}
      <div className="card-payment-compact-strip" aria-hidden="true">
        <span className="card-payment-avatars">
          <UserAvatar size="sm" user={payerAvatarUser} className="card-ledger-avatar" />
          <span className="card-payment-arrow muted">→</span>
          <UserAvatar size="sm" user={receiverAvatarUser} className="card-ledger-avatar" />
        </span>
        {notInvolved ? (
          <span className="card-net card-non-participant-label muted">
            Not involving you
          </span>
        ) : (
          <span className={`card-amount tabular${callerReceived ? ' tone-pos' : ''}`}>
            {amountLabel}
          </span>
        )}
      </div>
      {/* Wide container rows matching expense subgrid */}
      <div className="card-ledger-row card-payment-wide-row" aria-hidden="true">
        <UserAvatar size="sm" user={payerAvatarUser} className="card-ledger-avatar" />
        <span className="card-ledger-verb muted">paid</span>
        <span className={`card-amount tabular${notInvolved ? ' muted' : ''}`}>
          {amountLabel}
        </span>
      </div>
      {notInvolved ? (
        <div
          className="card-net card-non-participant-label card-ledger-status card-payment-wide-row muted"
          aria-hidden="true"
        >
          Not involving you
        </div>
      ) : callerReceived ? (
        <div className="card-ledger-row card-net tone-pos card-payment-wide-row" aria-hidden="true">
          <UserAvatar size="sm" user={currentAvatarUser} className="card-ledger-avatar" />
          <span className="card-ledger-verb">received</span>
          <span className="card-ledger-amount tabular">{amountLabel}</span>
        </div>
      ) : null}
    </div>
  );
}

export function RefundCardRight({
  receivedByUserId,
  receivedByName,
  amountMinor,
  userNetMinor,
  isPending,
  isSettled = false,
  notInvolved,
  groupCurrency,
  currentUserId,
  memberNames,
  resolveAvatarUser,
}: LedgerCardSummaryContext & {
  receivedByUserId: string;
  receivedByName: string;
  amountMinor: number;
  userNetMinor: number;
  isPending: boolean;
  isSettled?: boolean;
  notInvolved: boolean;
}) {
  const amountLabel = formatMinor(amountMinor, groupCurrency);
  const receiverName =
    receivedByUserId === currentUserId
      ? 'You'
      : receivedByName || memberNames[receivedByUserId] || 'Someone';
  const receiverAvatarUser = resolveAvatarUser(receivedByUserId, receivedByName);
  const currentAvatarUser = resolveAvatarUser(currentUserId, 'You');
  const netAbsLabel = formatMinor(Math.abs(userNetMinor), groupCurrency);
  const netVerb = userNetMinor > 0 ? 'credited' : isSettled ? 'owed' : 'owe';
  const netSrLabel =
    userNetMinor > 0
      ? `You were credited ${netAbsLabel}`
      : `You ${isSettled ? 'owed' : 'owe'} ${netAbsLabel}`;

  return (
    <div className="card-right card-right-expense">
      <div className="card-ledger-row">
        <UserAvatar size="sm" user={receiverAvatarUser} className="card-ledger-avatar" />
        <span className="card-ledger-verb muted" aria-hidden="true">
          received
        </span>
        <span
          className={`card-amount tabular${notInvolved || isPending ? ' muted' : ''}`}
          aria-hidden="true"
        >
          {amountLabel}
        </span>
        <span className="visually-hidden">
          {receiverName} received {amountLabel}
        </span>
      </div>
      {notInvolved ? (
        <div className="card-net card-non-participant-label card-ledger-status muted">
          Not involving you
        </div>
      ) : isPending ? null : userNetMinor === 0 ? (
        <div className="card-net card-non-participant-label card-ledger-status muted">
          No balance impact
        </div>
      ) : (
        <div
          className={`card-ledger-row card-net ${
            userNetMinor > 0 ? 'tone-pos' : 'tone-neg'
          }`}
        >
          <UserAvatar size="sm" user={currentAvatarUser} className="card-ledger-avatar" />
          <span className="card-ledger-verb" aria-hidden="true">
            {netVerb}
          </span>
          <span className="card-ledger-amount tabular" aria-hidden="true">
            {netAbsLabel}
          </span>
          <span className="visually-hidden">{netSrLabel}</span>
        </div>
      )}
    </div>
  );
}
