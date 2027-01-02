import { useCallback, useEffect, useRef, useState } from 'react';
import { api, ApiError } from '../../api/client';
import {
  buildGroupEventsURL,
  computeReconnectDelayMs,
  createRevalidationThrottle,
  DIALOG_STATE_EVENT_NAME,
  didSSEStateAdvance,
  LOCAL_MUTATION_ECHO_SUPPRESS_MS,
  parsePushRefreshMessage,
  parseSSEGroupEvent,
  REVALIDATE_MIN_INTERVAL_MS,
  shouldDeferLiveRefresh,
  shouldFlushPendingRefresh,
  shouldMaintainEventStream,
  shouldTriggerFocusRevalidation,
  type SSETrackedState,
} from '../../lib/liveRefresh';
import { getTopOpenDialog } from '../ui/ModalDialog';

interface UseLiveRefreshParams {
  authenticated: boolean;
  activeGroupAuthorized: boolean;
  activeGroupId: string | null;
  activeGroupIdRef: React.MutableRefObject<string | null>;
  isBrowserOnline: boolean;
  maintenanceBlocksCurrentUser: boolean;
  offlineSnapshotSavedAt: string | null;
  offlineSnapshotSavedAtRef: React.MutableRefObject<string | null>;
}

export function useLiveRefresh({
  authenticated,
  activeGroupAuthorized,
  activeGroupId,
  activeGroupIdRef,
  isBrowserOnline,
  maintenanceBlocksCurrentUser,
  offlineSnapshotSavedAt,
  offlineSnapshotSavedAtRef,
}: UseLiveRefreshParams) {
  const [refreshTick, setRefreshTick] = useState(0);
  const [authLost, setAuthLost] = useState(false);
  const authLostRef = useRef(false);
  authLostRef.current = authLost;
  const [isTabVisible, setIsTabVisible] = useState(() =>
    typeof document === 'undefined' ? true : document.visibilityState !== 'hidden',
  );
  const [hasOpenDialog, setHasOpenDialog] = useState(false);
  const [topOpenDialog, setTopOpenDialog] = useState<HTMLDialogElement | null>(null);
  const [inlineEditActive, setInlineEditActive] = useState(false);
  const inlineEditActiveRef = useRef(inlineEditActive);
  inlineEditActiveRef.current = inlineEditActive;
  const [bulkSelectionActive, setBulkSelectionActive] = useState(false);
  const bulkSelectionActiveRef = useRef(bulkSelectionActive);
  bulkSelectionActiveRef.current = bulkSelectionActive;
  const [pendingLiveUpdate, setPendingLiveUpdate] = useState(false);
  const lastSeenGroupRevRef = useRef<SSETrackedState>({
    groupId: '',
    rev: null,
    epoch: null,
  });
  const pendingLocalMutationUntilRef = useRef(0);
  const revalidateThrottleRef = useRef(createRevalidationThrottle(REVALIDATE_MIN_INTERVAL_MS));
  const activeEventSourceRef = useRef<EventSource | null>(null);

  const bumpRefresh = useCallback(() => {
    setRefreshTick((t) => t + 1);
  }, []);

  const bumpMutationRefresh = useCallback(() => {
    pendingLocalMutationUntilRef.current = Date.now() + LOCAL_MUTATION_ECHO_SUPPRESS_MS;
    setRefreshTick((t) => t + 1);
  }, []);

  const readTopOpenDialog = useCallback((): HTMLDialogElement | null => {
    return getTopOpenDialog();
  }, []);

  const requestLiveRefresh = useCallback(
    (opts?: { fromEchoSource?: boolean }) => {
      const dialogOpen = readTopOpenDialog() !== null;
      if (
        shouldDeferLiveRefresh(
          dialogOpen,
          inlineEditActiveRef.current,
          bulkSelectionActiveRef.current,
        )
      ) {
        if (opts?.fromEchoSource && Date.now() < pendingLocalMutationUntilRef.current) {
          return;
        }
        setPendingLiveUpdate(true);
        return;
      }
      setPendingLiveUpdate(false);
      revalidateThrottleRef.current.markRun(Date.now());
      bumpRefresh();
    },
    [bumpRefresh, readTopOpenDialog],
  );

  const applyLiveRefreshNow = useCallback(() => {
    setPendingLiveUpdate(false);
    revalidateThrottleRef.current.markRun(Date.now());
    bumpRefresh();
  }, [bumpRefresh]);

  const closeActiveEventSource = useCallback(() => {
    if (activeEventSourceRef.current) {
      activeEventSourceRef.current.close();
      activeEventSourceRef.current = null;
    }
  }, []);

  const resetLiveRefreshForAuthChange = useCallback(() => {
    closeActiveEventSource();
    lastSeenGroupRevRef.current = { groupId: '', rev: null, epoch: null };
    setPendingLiveUpdate(false);
    setInlineEditActive(false);
    setBulkSelectionActive(false);
  }, [closeActiveEventSource]);

  // Track open native <dialog> elements via ModalDialog notifications.
  useEffect(() => {
    const syncDialogState = () => {
      const top = readTopOpenDialog();
      setTopOpenDialog(top);
      setHasOpenDialog(top !== null);
    };
    syncDialogState();
    window.addEventListener(DIALOG_STATE_EVENT_NAME, syncDialogState);
    return () => {
      window.removeEventListener(DIALOG_STATE_EVENT_NAME, syncDialogState);
    };
  }, [readTopOpenDialog]);

  // Auto-apply deferred live updates once all dialogs, inline editors, and bulk selection close.
  useEffect(() => {
    if (
      shouldFlushPendingRefresh(
        pendingLiveUpdate,
        hasOpenDialog,
        inlineEditActive,
        bulkSelectionActive,
      )
    ) {
      applyLiveRefreshNow();
    }
  }, [
    pendingLiveUpdate,
    hasOpenDialog,
    inlineEditActive,
    bulkSelectionActive,
    applyLiveRefreshNow,
  ]);

  // Pause SSE while hidden and revalidate on visibilitychange/focus (throttled).
  useEffect(() => {
    const handleVisibilityOrFocus = () => {
      const visible = document.visibilityState !== 'hidden';
      setIsTabVisible(visible);
      if (!visible) {
        return;
      }
      if (
        authLostRef.current ||
        !activeGroupAuthorized ||
        !activeGroupId ||
        !isBrowserOnline ||
        maintenanceBlocksCurrentUser ||
        offlineSnapshotSavedAtRef.current
      ) {
        return;
      }
      if (
        !shouldTriggerFocusRevalidation(
          readTopOpenDialog() !== null,
          inlineEditActiveRef.current,
          bulkSelectionActiveRef.current,
        )
      ) {
        return;
      }
      if (revalidateThrottleRef.current.shouldRun(Date.now())) {
        requestLiveRefresh();
      }
    };
    document.addEventListener('visibilitychange', handleVisibilityOrFocus);
    window.addEventListener('focus', handleVisibilityOrFocus);
    return () => {
      document.removeEventListener('visibilitychange', handleVisibilityOrFocus);
      window.removeEventListener('focus', handleVisibilityOrFocus);
    };
  }, [
    activeGroupAuthorized,
    activeGroupId,
    isBrowserOnline,
    maintenanceBlocksCurrentUser,
    offlineSnapshotSavedAtRef,
    readTopOpenDialog,
    requestLiveRefresh,
  ]);

  // Listen for Service Worker push-refresh messages relayed when a Web Push arrives.
  useEffect(() => {
    if (typeof navigator === 'undefined' || !('serviceWorker' in navigator)) {
      return;
    }
    const handleSWMessage = (event: MessageEvent) => {
      const msg = parsePushRefreshMessage(event.data);
      if (!msg) {
        return;
      }
      if (
        authLostRef.current ||
        !activeGroupAuthorized ||
        !activeGroupIdRef.current ||
        maintenanceBlocksCurrentUser ||
        offlineSnapshotSavedAtRef.current
      ) {
        return;
      }
      if (msg.groupId && msg.groupId !== activeGroupIdRef.current) {
        return;
      }
      requestLiveRefresh({ fromEchoSource: true });
    };
    navigator.serviceWorker.addEventListener('message', handleSWMessage);
    return () => {
      navigator.serviceWorker.removeEventListener('message', handleSWMessage);
    };
  }, [
    activeGroupAuthorized,
    activeGroupIdRef,
    maintenanceBlocksCurrentUser,
    offlineSnapshotSavedAtRef,
    requestLiveRefresh,
  ]);

  // Reset tracked group revision when signing out or switching groups.
  useEffect(() => {
    if (!activeGroupAuthorized || !activeGroupId || authLost) {
      closeActiveEventSource();
      lastSeenGroupRevRef.current = { groupId: '', rev: null, epoch: null };
      return;
    }
    if (lastSeenGroupRevRef.current.groupId !== activeGroupId) {
      lastSeenGroupRevRef.current = { groupId: activeGroupId, rev: null, epoch: null };
      revalidateThrottleRef.current.reset();
    }
  }, [activeGroupAuthorized, activeGroupId, authLost, closeActiveEventSource]);

  // Maintain authenticated SSE stream for the active group when visible and online.
  useEffect(() => {
    const canStream = shouldMaintainEventStream({
      authenticated,
      authLost,
      groupId: activeGroupAuthorized ? activeGroupId : null,
      online: isBrowserOnline,
      visible: isTabVisible,
      maintenanceBlocked: maintenanceBlocksCurrentUser,
      offlineSnapshotActive: Boolean(offlineSnapshotSavedAt),
    });
    if (!canStream || !activeGroupId || typeof EventSource === 'undefined') {
      closeActiveEventSource();
      return;
    }

    const groupId = activeGroupId;
    let disposed = false;
    let reconnectTimer: number | null = null;
    let probeController: AbortController | null = null;
    let attempt = 0;

    const clearReconnectTimer = () => {
      if (reconnectTimer !== null) {
        window.clearTimeout(reconnectTimer);
        reconnectTimer = null;
      }
    };

    const scheduleReconnect = () => {
      if (disposed || authLostRef.current) {
        return;
      }
      if (document.visibilityState === 'hidden' || navigator.onLine === false) {
        return;
      }
      const delayMs = computeReconnectDelayMs(attempt, undefined, undefined, Math.random);
      attempt += 1;
      clearReconnectTimer();
      reconnectTimer = window.setTimeout(connect, delayMs);
    };

    const connect = () => {
      if (disposed || authLostRef.current) {
        return;
      }
      closeActiveEventSource();
      const tracked = lastSeenGroupRevRef.current;
      const prevRev = tracked.groupId === groupId ? tracked.rev : null;
      const prevEpoch = tracked.groupId === groupId ? tracked.epoch : null;
      const es = new EventSource(buildGroupEventsURL(groupId, prevRev, prevEpoch), {
        withCredentials: true,
      });
      activeEventSourceRef.current = es;
      let established = false;

      const handleReady = (event: MessageEvent<string>) => {
        if (disposed) {
          return;
        }
        established = true;
        attempt = 0;
        const parsed = parseSSEGroupEvent(event.data);
        if (!parsed || parsed.group_id !== groupId) {
          return;
        }
        const cur = lastSeenGroupRevRef.current;
        if (didSSEStateAdvance(cur, parsed)) {
          requestLiveRefresh({ fromEchoSource: true });
        }
        lastSeenGroupRevRef.current = {
          groupId,
          rev: parsed.revision,
          epoch: parsed.epoch ?? null,
        };
      };

      const handleUpdate = (event: MessageEvent<string>) => {
        if (disposed) {
          return;
        }
        established = true;
        attempt = 0;
        const parsed = parseSSEGroupEvent(event.data);
        if (!parsed || parsed.group_id !== groupId) {
          return;
        }
        const cur = lastSeenGroupRevRef.current;
        if (
          cur.groupId === groupId &&
          cur.rev === parsed.revision &&
          (cur.epoch ?? null) === (parsed.epoch ?? null)
        ) {
          return;
        }
        lastSeenGroupRevRef.current = {
          groupId,
          rev: parsed.revision,
          epoch: parsed.epoch ?? null,
        };
        requestLiveRefresh({ fromEchoSource: true });
      };

      es.addEventListener('ready', handleReady as EventListener);
      es.addEventListener('update', handleUpdate as EventListener);
      es.onerror = () => {
        if (disposed) {
          return;
        }
        es.close();
        if (activeEventSourceRef.current === es) {
          activeEventSourceRef.current = null;
        }
        if (
          authLostRef.current ||
          document.visibilityState === 'hidden' ||
          navigator.onLine === false
        ) {
          return;
        }
        const shouldProbe = established || attempt >= 1;
        if (!shouldProbe) {
          scheduleReconnect();
          return;
        }
        probeController?.abort();
        const pc = new AbortController();
        probeController = pc;
        api
          .getGroup(groupId, pc.signal)
          .then(() => {
            if (!disposed && !pc.signal.aborted) {
              scheduleReconnect();
            }
          })
          .catch((err) => {
            if (disposed || pc.signal.aborted) {
              return;
            }
            if (
              err instanceof ApiError &&
              (err.status === 401 || err.status === 403 || err.status === 404)
            ) {
              if (err.status === 401) {
                setAuthLost(true);
              }
              return;
            }
            scheduleReconnect();
          });
      };
    };

    connect();

    return () => {
      disposed = true;
      probeController?.abort();
      clearReconnectTimer();
      closeActiveEventSource();
    };
  }, [
    authenticated,
    authLost,
    activeGroupAuthorized,
    activeGroupId,
    isBrowserOnline,
    isTabVisible,
    maintenanceBlocksCurrentUser,
    offlineSnapshotSavedAt,
    closeActiveEventSource,
    requestLiveRefresh,
  ]);

  return {
    refreshTick,
    bumpRefresh,
    bumpMutationRefresh,
    authLost,
    setAuthLost,
    inlineEditActive,
    setInlineEditActive,
    setBulkSelectionActive,
    pendingLiveUpdate,
    setPendingLiveUpdate,
    topOpenDialog,
    applyLiveRefreshNow,
    resetLiveRefreshForAuthChange,
  };
}
