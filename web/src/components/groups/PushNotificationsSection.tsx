import { useEffect, useRef, useState } from 'react';
import { api, type PushConfigDTO } from '../../api/client';
import {
  applicationServerKeyMatches,
  getExistingPushSubscription,
  getPushSupportInfo,
  serializePushSubscription,
  urlBase64ToUint8Array,
} from '../../lib/push';

export function PushNotificationsSection({ userId }: { userId: string }) {
  const [pushConfig, setPushConfig] = useState<PushConfigDTO | null>(null);
  const [configError, setConfigError] = useState('');
  const [subscribed, setSubscribed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [testing, setTesting] = useState(false);
  const [toggleError, setToggleError] = useState('');
  const [testFeedback, setTestFeedback] = useState<{ text: string; isError: boolean } | null>(null);
  const [permission, setPermission] = useState<NotificationPermission | 'unsupported'>(
    () => getPushSupportInfo().permission,
  );
  const support = getPushSupportInfo();
  const mountedRef = useRef(true);
  const busyRef = useRef(false);
  const userIdRef = useRef(userId);
  userIdRef.current = userId;

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    busyRef.current = false;
    setBusy(false);
    setTesting(false);
    setSubscribed(false);
    setConfigError('');
    setToggleError('');
    setTestFeedback(null);
    api
      .getPushConfig(controller.signal)
      .then((cfg) => {
        if (mountedRef.current && !controller.signal.aborted && userIdRef.current === userId) {
          setPushConfig(cfg);
        }
      })
      .catch((err) => {
        if (mountedRef.current && !controller.signal.aborted && userIdRef.current === userId) {
          setConfigError(
            err instanceof Error ? err.message : 'Unable to check notification status.',
          );
        }
      });

    if (support.supported) {
      getExistingPushSubscription()
        .then((sub) => {
          if (mountedRef.current && !controller.signal.aborted && userIdRef.current === userId) {
            setSubscribed(sub !== null);
            setPermission(getPushSupportInfo().permission);
          }
        })
        .catch(() => {
          // Ignore passive subscription probe errors.
        });
    }

    return () => controller.abort();
  }, [userId, support.supported]);

  const handleEnable = async () => {
    if (busyRef.current || !pushConfig?.enabled || !pushConfig.vapid_public_key) {
      return;
    }
    const startUserId = userId;
    busyRef.current = true;
    setBusy(true);
    setToggleError('');
    setTestFeedback(null);
    try {
      const nextPermission = await Notification.requestPermission();
      if (!mountedRef.current || userIdRef.current !== startUserId) {
        return;
      }
      setPermission(nextPermission);
      if (nextPermission !== 'granted') {
        if (nextPermission === 'denied') {
          setToggleError('Notifications are blocked in your browser settings.');
        }
        return;
      }
      const reg =
        (await navigator.serviceWorker.getRegistration('/')) ??
        (await navigator.serviceWorker.register('/sw.js'));
      await navigator.serviceWorker.ready;
      let sub = await reg.pushManager.getSubscription();
      let createdFreshSub = false;
      if (
        sub &&
        !applicationServerKeyMatches(sub.options?.applicationServerKey, pushConfig.vapid_public_key)
      ) {
        await sub.unsubscribe().catch(() => {});
        sub = null;
      }
      if (!sub) {
        sub = await reg.pushManager.subscribe({
          userVisibleOnly: true,
          applicationServerKey: urlBase64ToUint8Array(pushConfig.vapid_public_key),
        });
        createdFreshSub = true;
      }
      try {
        await api.subscribePush(serializePushSubscription(sub));
      } catch (err) {
        if (createdFreshSub) {
          await sub.unsubscribe().catch(() => {});
        }
        throw err;
      }
      if (mountedRef.current && userIdRef.current === startUserId) {
        setSubscribed(true);
      }
    } catch (err) {
      if (mountedRef.current && userIdRef.current === startUserId) {
        setToggleError(err instanceof Error ? err.message : 'Failed to enable notifications.');
      }
    } finally {
      if (userIdRef.current === startUserId) {
        busyRef.current = false;
        if (mountedRef.current) {
          setBusy(false);
        }
      }
    }
  };

  const handleDisable = async () => {
    if (busyRef.current) {
      return;
    }
    const startUserId = userId;
    busyRef.current = true;
    setBusy(true);
    setToggleError('');
    setTestFeedback(null);
    try {
      const sub = await getExistingPushSubscription();
      if (sub) {
        await api.unsubscribePush(sub.endpoint);
        await sub.unsubscribe();
      }
      if (mountedRef.current && userIdRef.current === startUserId) {
        setSubscribed(false);
      }
    } catch (err) {
      if (mountedRef.current && userIdRef.current === startUserId) {
        setToggleError(err instanceof Error ? err.message : 'Failed to disable notifications.');
      }
    } finally {
      if (userIdRef.current === startUserId) {
        busyRef.current = false;
        if (mountedRef.current) {
          setBusy(false);
        }
      }
    }
  };

  const handleSendTest = async () => {
    if (busyRef.current || !pushConfig?.enabled) {
      return;
    }
    const startUserId = userId;
    busyRef.current = true;
    setTesting(true);
    setToggleError('');
    setTestFeedback(null);
    try {
      const res = await api.testPush();
      if (!mountedRef.current || userIdRef.current !== startUserId) {
        return;
      }
      if (res.targets === 0) {
        setTestFeedback({
          text: 'No active push subscriptions found for your account.',
          isError: true,
        });
      } else if (res.sent > 0 && res.failed === 0) {
        const expiredNote = res.gone > 0 ? ` (removed ${res.gone} expired)` : '';
        setTestFeedback({
          text: `Test notification sent to ${res.sent} device(s).${expiredNote}`,
          isError: false,
        });
      } else {
        const expiredNote = res.gone > 0 ? ` (removed ${res.gone} expired)` : '';
        const errNote = res.last_error ? ` ${res.last_error}` : '';
        setTestFeedback({
          text: `Delivered to ${res.sent} of ${res.targets} device(s).${expiredNote}${errNote}`,
          isError: true,
        });
      }
    } catch (err) {
      if (mountedRef.current && userIdRef.current === startUserId) {
        setTestFeedback({
          text: err instanceof Error ? err.message : 'Failed to send test notification.',
          isError: true,
        });
      }
    } finally {
      if (userIdRef.current === startUserId) {
        busyRef.current = false;
        if (mountedRef.current) {
          setTesting(false);
        }
      }
    }
  };

  let statusText = 'Checking status…';
  let canEnable = false;
  if (configError) {
    statusText = 'Unable to check status';
  } else if (pushConfig && !pushConfig.enabled) {
    statusText = 'Server push not configured';
  } else if (support.isIOS && !support.isStandalone) {
    statusText = 'Add to Home Screen to enable';
  } else if (!support.supported) {
    statusText = 'Not supported in this browser';
  } else if (permission === 'denied') {
    statusText = 'Blocked in browser settings';
  } else if (subscribed) {
    statusText = 'Enabled on this device';
  } else if (pushConfig) {
    statusText = 'Off';
    canEnable = true;
  }

  return (
    <section className="notifications-section" aria-labelledby="profile-notifications-heading">
      <div className="notifications-row">
        <div>
          <h2 id="profile-notifications-heading" className="notifications-title">
            Notifications
          </h2>
          <p className="notifications-status" role="status">
            {statusText}
          </p>
        </div>
        {subscribed ? (
          <div className="flex-wrap">
            {pushConfig?.enabled && (
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                disabled={busy || testing}
                onClick={() => void handleSendTest()}
              >
                {testing ? 'Sending…' : 'Send test notification'}
              </button>
            )}
            <button
              type="button"
              className="btn btn-sm"
              disabled={busy || testing}
              onClick={() => void handleDisable()}
            >
              {busy ? 'Disabling…' : 'Disable Notifications'}
            </button>
          </div>
        ) : (
          <button
            type="button"
            className="btn btn-sm"
            disabled={busy || !canEnable}
            onClick={() => void handleEnable()}
          >
            {busy ? 'Enabling…' : 'Enable Notifications'}
          </button>
        )}
      </div>
      {configError && (
        <div className="alert alert-danger" role="alert">
          {configError}
        </div>
      )}
      {toggleError && (
        <div className="alert alert-danger" role="alert">
          {toggleError}
        </div>
      )}
      {testFeedback && (
        <div
          className={testFeedback.isError ? 'alert alert-danger' : 'alert alert-ok'}
          role={testFeedback.isError ? 'alert' : 'status'}
        >
          {testFeedback.text}
        </div>
      )}
      {support.isIOS && !support.isStandalone && !subscribed && (
        <p className="hint" style={{ margin: 0 }}>
          On iPhone/iPad, tap Share → Add to Home Screen first to enable push notifications.
        </p>
      )}
    </section>
  );
}
