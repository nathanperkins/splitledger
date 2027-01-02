import { formatMinor } from '../../lib/money';
import { evaluateVenmoHandoffBalance, type PendingVenmoHandoff } from '../../lib/venmoHandoff';

interface VenmoReturnBannerProps {
  handoff: PendingVenmoHandoff;
  livePairBalanceMinor: number | undefined;
  settling: boolean;
  error: string;
  onOneTapSettle: () => void;
  onEditDetails: () => void;
  onDismiss: () => void;
}

export function VenmoReturnBanner({
  handoff,
  livePairBalanceMinor,
  settling,
  error,
  onOneTapSettle,
  onEditDetails,
  onDismiss,
}: VenmoReturnBannerProps) {
  const status = evaluateVenmoHandoffBalance(handoff, livePairBalanceMinor);
  const formattedAmount = formatMinor(handoff.amountMinor, 'USD');
  const liveFormatted = formatMinor(status.liveOwedMinor, 'USD');

  return (
    <section
      className={`card venmo-return-banner${status.alreadySettled ? ' is-already-settled' : ''}`}
      aria-labelledby="venmo-return-heading"
    >
      <div className="venmo-return-header">
        <h2 id="venmo-return-heading" className="venmo-return-title">
          {status.alreadySettled
            ? 'Venmo reminder — balance already settled'
            : 'Finish Venmo settlement?'}
        </h2>
      </div>
      <p className="venmo-return-body">
        You opened Venmo to pay <strong>{handoff.recipientName}</strong> (
        <span className="mono">@{handoff.handle}</span>){' '}
        <strong className="mono tabular">{formattedAmount}</strong>.
      </p>
      {status.alreadySettled ? (
        <p className="venmo-return-notice" role="status">
          Your balance with {handoff.recipientName} is already settled — dismiss this reminder to
          avoid recording a duplicate payment.
        </p>
      ) : status.balanceChanged ? (
        <p className="venmo-return-notice" role="status">
          Your current balance with {handoff.recipientName} is now{' '}
          <strong className="mono tabular">{liveFormatted}</strong> (was {formattedAmount} when you
          opened Venmo).
        </p>
      ) : (
        <p className="hint venmo-return-hint">
          Venmo doesn&apos;t redirect back automatically — confirm once your payment went through.
        </p>
      )}
      {error && (
        <p className="venmo-return-error" role="alert">
          {error}
        </p>
      )}
      <div className="venmo-return-actions">
        {status.alreadySettled ? (
          <>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={settling}
              onClick={onDismiss}
            >
              Dismiss
            </button>
            <button
              type="button"
              className="btn btn-sm"
              disabled={settling}
              onClick={onEditDetails}
            >
              Review in Settle Up
            </button>
          </>
        ) : (
          <>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={settling}
              onClick={onOneTapSettle}
            >
              {settling ? 'Recording…' : `Mark ${formattedAmount} as Settled`}
            </button>
            <button
              type="button"
              className="btn btn-sm"
              disabled={settling}
              onClick={onEditDetails}
            >
              Edit Details
            </button>
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              disabled={settling}
              onClick={onDismiss}
            >
              Dismiss
            </button>
          </>
        )}
      </div>
    </section>
  );
}
