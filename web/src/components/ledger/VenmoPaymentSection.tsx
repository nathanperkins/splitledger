import { useEffect, useState } from 'react';
import { api, ApiError, type VenmoLinkResponse } from '../../api/client';
import { todayPlainDate } from '../../lib/dates';
import { formatMinor } from '../../lib/money';
import type { PendingVenmoHandoff, VenmoLaunchChannel } from '../../lib/venmoHandoff';

const ISO_DATE_RE = /^\d{4}-\d{2}-\d{2}$/;

interface LaunchedVenmoMeta {
  channel: VenmoLaunchChannel;
  fromUserId: string;
  toUserId: string;
  amountMinor: number;
}

export function useVenmoLaunchState(params: {
  offline: boolean;
  venmoAllowed: boolean;
  initialHandoff: PendingVenmoHandoff | null;
  isDraft: boolean;
  method: 'venmo' | 'zelle' | 'cash' | 'bank';
  fromUserId: string;
  toUserId: string;
  amountMinor: number;
  groupId: string;
  currentUserId: string;
  settledDate: string;
  note: string;
  draftId?: string;
  onVenmoLaunched?: (handoff: PendingVenmoHandoff) => void;
}) {
  const {
    offline,
    venmoAllowed,
    initialHandoff,
    isDraft,
    method,
    fromUserId,
    toUserId,
    amountMinor,
    groupId,
    currentUserId,
    settledDate,
    note,
    draftId,
    onVenmoLaunched,
  } = params;
  const [venmoLink, setVenmoLink] = useState<VenmoLinkResponse | null>(null);
  const [venmoErr, setVenmoErr] = useState('');
  const [launchedMeta, setLaunchedMeta] = useState<LaunchedVenmoMeta | null>(() =>
    !isDraft && initialHandoff
      ? {
          channel: initialHandoff.launchedVia,
          fromUserId: initialHandoff.fromUserId,
          toUserId: initialHandoff.toUserId,
          amountMinor: initialHandoff.amountMinor,
        }
      : null,
  );
  const [returnedFromVenmo, setReturnedFromVenmo] = useState(() =>
    Boolean(!isDraft && initialHandoff),
  );

  useEffect(() => {
    setVenmoLink(null);
    setVenmoErr('');
    if (
      offline ||
      !venmoAllowed ||
      method !== 'venmo' ||
      !toUserId ||
      amountMinor <= 0 ||
      fromUserId !== currentUserId
    ) {
      return;
    }
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      api
        .getVenmoLink(groupId, { toUserId, amountMinor, note }, controller.signal)
        .then((res) => {
          if (controller.signal.aborted) {
            return;
          }
          const validMobile = res.mobile_deep_link.startsWith('venmo://paycharge?');
          let validDesktop = false;
          try {
            const parsed = new URL(res.desktop_url);
            validDesktop =
              parsed.origin === 'https://venmo.com' && !parsed.username && !parsed.password;
          } catch {
            validDesktop = false;
          }
          if (!validMobile || !validDesktop) {
            setVenmoLink(null);
            setVenmoErr('Returned Venmo link failed safety validation.');
            return;
          }
          setVenmoLink(res);
          setVenmoErr('');
        })
        .catch((err) => {
          if (controller.signal.aborted) {
            return;
          }
          setVenmoLink(null);
          setVenmoErr(
            err instanceof ApiError ? err.message : 'Venmo link unavailable for this recipient.',
          );
        });
    }, 180);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [
    offline,
    venmoAllowed,
    groupId,
    method,
    fromUserId,
    toUserId,
    amountMinor,
    note,
    currentUserId,
  ]);

  useEffect(() => {
    if (!launchedMeta) {
      return;
    }
    if (
      method !== 'venmo' ||
      fromUserId !== launchedMeta.fromUserId ||
      toUserId !== launchedMeta.toUserId ||
      amountMinor !== launchedMeta.amountMinor
    ) {
      setLaunchedMeta(null);
      setReturnedFromVenmo(false);
    }
  }, [launchedMeta, method, fromUserId, toUserId, amountMinor]);

  useEffect(() => {
    if (!launchedMeta || returnedFromVenmo || typeof window === 'undefined') {
      return;
    }
    const markReturned = () => {
      if (typeof document === 'undefined' || document.visibilityState === 'visible') {
        setReturnedFromVenmo(true);
      }
    };
    window.addEventListener('focus', markReturned);
    document.addEventListener('visibilitychange', markReturned);
    return () => {
      window.removeEventListener('focus', markReturned);
      document.removeEventListener('visibilitychange', markReturned);
    };
  }, [launchedMeta, returnedFromVenmo]);

  const handleLaunch = (channel: VenmoLaunchChannel) => {
    if (!venmoLink || amountMinor <= 0 || fromUserId !== currentUserId || fromUserId === toUserId) {
      return;
    }
    const safeSettledDate = ISO_DATE_RE.test(settledDate) ? settledDate : todayPlainDate();
    const handoff: PendingVenmoHandoff = {
      version: 1,
      userId: currentUserId,
      groupId,
      fromUserId,
      toUserId,
      recipientName: venmoLink.recipient_name,
      handle: venmoLink.handle,
      amountMinor,
      currency: 'USD',
      settledDate: safeSettledDate,
      note: (note.trim() || venmoLink.note || '').slice(0, 200),
      launchedVia: channel,
      launchedAt: new Date().toISOString(),
      ...(draftId ? { draftId } : {}),
    };
    setLaunchedMeta({ channel, fromUserId, toUserId, amountMinor });
    setReturnedFromVenmo(false);
    onVenmoLaunched?.(handoff);
  };

  return {
    venmoLink,
    venmoErr,
    launchedChannel: launchedMeta?.channel ?? null,
    returnedFromVenmo,
    handleLaunch,
  };
}

interface VenmoPaymentSectionProps {
  venmoLink: VenmoLinkResponse | null;
  venmoErr: string;
  isDraft: boolean;
  launchedChannel: VenmoLaunchChannel | null;
  returnedFromVenmo: boolean;
  alreadySettled?: boolean;
  onLaunch: (channel: VenmoLaunchChannel) => void;
}

export function VenmoPaymentSection({
  venmoLink,
  venmoErr,
  isDraft,
  launchedChannel,
  returnedFromVenmo,
  alreadySettled = false,
  onLaunch,
}: VenmoPaymentSectionProps) {
  const submitLabel = isDraft ? 'Post Settlement' : 'Mark as Settled';
  const isLaunched = launchedChannel !== null;
  const formattedAmount = venmoLink ? formatMinor(venmoLink.amount_minor, 'USD') : '';

  return (
    <div className={`venmo-box${isLaunched ? ' is-launched' : ''}`}>
      {venmoLink ? (
        <>
          <div className={`venmo-step-label${isLaunched ? ' is-launched' : ''}`}>
            {isLaunched ? 'Step 2 · Confirm in SplitLedger' : 'Step 1 · Pay in Venmo'}
          </div>
          {isLaunched ? (
            <p className="venmo-status-note" role="status">
              {alreadySettled ? (
                <>
                  Your balance with <strong>{venmoLink.recipient_name}</strong> is already settled —
                  double-check before recording another payment.
                </>
              ) : returnedFromVenmo ? (
                <>
                  Welcome back — if you completed your{' '}
                  <strong className="mono tabular">{formattedAmount}</strong> payment to{' '}
                  <strong>{venmoLink.recipient_name}</strong> in Venmo, tap{' '}
                  <strong>{submitLabel}</strong> below.
                </>
              ) : (
                <>
                  Venmo opened — switch back to SplitLedger once you pay, then tap{' '}
                  <strong>{submitLabel}</strong> below.
                </>
              )}
            </p>
          ) : (
            <div className="venmo-summary">
              Ready to pay <strong>{venmoLink.recipient_name}</strong> (
              <span className="mono">@{venmoLink.handle}</span>){' '}
              <strong className="mono tabular">{formattedAmount}</strong>
            </div>
          )}
          <div className="venmo-links">
            <a
              className={isLaunched ? 'btn btn-sm' : 'btn btn-primary btn-sm'}
              href={venmoLink.mobile_deep_link}
              onClick={() => onLaunch('app')}
            >
              Open Venmo App
            </a>
            <a
              className="btn btn-sm"
              href={venmoLink.desktop_url}
              target="_blank"
              rel="noopener noreferrer"
              onClick={() => onLaunch('web')}
            >
              Open Venmo Web ↗
            </a>
          </div>
          {!isLaunched && (
            <span className="hint">
              Venmo won&apos;t redirect back automatically — after paying, switch back to
              SplitLedger and tap {submitLabel} below.
            </span>
          )}
        </>
      ) : venmoErr ? (
        <div className="alert alert-warn" role="status" style={{ margin: 0 }}>
          {venmoErr} You can still record the payment manually below.
        </div>
      ) : (
        <span className="hint">Preparing Venmo payment link…</span>
      )}
    </div>
  );
}
