import { useCallback, useEffect, useRef, useState, type MutableRefObject } from 'react';
import { api } from '../../api/client';
import {
  clearOtherUsersOfflineQueues,
  flushOfflineQueue,
  loadOfflineQueue,
  removeQueuedExpense,
  type QueuedExpenseItem,
} from '../../lib/offlineQueue';

interface UseOfflineSyncParams {
  currentUserId: string | null;
  currentUserIdRef: MutableRefObject<string | null>;
  maintenanceBlocksCurrentUser: boolean;
  offlineSnapshotSavedAt: string | null;
  offlineSnapshotSavedAtRef: MutableRefObject<string | null>;
  isBrowserOnline: boolean;
  isBrowserOnlineRef: MutableRefObject<boolean>;
  setIsBrowserOnline: (online: boolean) => void;
  setOfflineRetrying: (retrying: boolean) => void;
  setBootstrapTick: React.Dispatch<React.SetStateAction<number>>;
  bumpRefresh: () => void;
  onEditQueuedItemOpened: (item: QueuedExpenseItem) => void;
  onEditingQueuedItemDiscarded: () => void;
}

export function useOfflineSync({
  currentUserId,
  currentUserIdRef,
  maintenanceBlocksCurrentUser,
  offlineSnapshotSavedAt,
  offlineSnapshotSavedAtRef,
  isBrowserOnline,
  isBrowserOnlineRef,
  setIsBrowserOnline,
  setOfflineRetrying,
  setBootstrapTick,
  bumpRefresh,
  onEditQueuedItemOpened,
  onEditingQueuedItemDiscarded,
}: UseOfflineSyncParams) {
  const [offlineQueue, setOfflineQueue] = useState<QueuedExpenseItem[]>([]);
  const [offlineQueueSyncing, setOfflineQueueSyncing] = useState(false);
  const offlineAuthPausedRef = useRef(false);
  const pendingFlushOptsRef = useRef<{
    groupId?: string;
    onlyIds?: string[];
    retryFailed?: boolean;
  } | null>(null);
  const offlineQueueFlushingRef = useRef(false);
  const [editingQueuedItem, setEditingQueuedItem] = useState<QueuedExpenseItem | null>(null);

  // Track browser online/offline state and automatically retry when connectivity returns.
  useEffect(() => {
    const handleOnline = () => {
      setIsBrowserOnline(true);
      if (offlineSnapshotSavedAtRef.current) {
        setOfflineRetrying(true);
        setBootstrapTick((t) => t + 1);
      }
    };
    const handleOffline = () => {
      setIsBrowserOnline(false);
    };
    window.addEventListener('online', handleOnline);
    window.addEventListener('offline', handleOffline);
    return () => {
      window.removeEventListener('online', handleOnline);
      window.removeEventListener('offline', handleOffline);
    };
  }, [offlineSnapshotSavedAtRef, setBootstrapTick, setIsBrowserOnline, setOfflineRetrying]);

  const runOfflineQueueFlush = useCallback(
    async (opts?: { groupId?: string; onlyIds?: string[]; retryFailed?: boolean }) => {
      const uid = currentUserIdRef.current;
      if (!uid || offlineAuthPausedRef.current || !isBrowserOnlineRef.current) {
        return;
      }
      if (offlineQueueFlushingRef.current) {
        const prev = pendingFlushOptsRef.current;
        pendingFlushOptsRef.current = prev
          ? {
              retryFailed: Boolean(prev.retryFailed || opts?.retryFailed),
            }
          : { ...(opts ?? {}) };
        return;
      }
      offlineQueueFlushingRef.current = true;
      setOfflineQueueSyncing(true);
      try {
        let nextOpts: { groupId?: string; onlyIds?: string[]; retryFailed?: boolean } | undefined =
          opts;
        for (;;) {
          const activeUid = currentUserIdRef.current;
          if (!activeUid || offlineAuthPausedRef.current || !isBrowserOnlineRef.current) {
            break;
          }
          const result = await flushOfflineQueue({
            userId: activeUid,
            createExpense: (groupId, body, idempotencyKey) =>
              api.createExpense(groupId, body, idempotencyKey),
            groupId: nextOpts?.groupId,
            onlyIds: nextOpts?.onlyIds,
            retryFailed: nextOpts?.retryFailed,
            isOnline: () =>
              typeof navigator === 'undefined'
                ? isBrowserOnlineRef.current
                : navigator.onLine !== false,
            onUpdate: (items) => {
              if (currentUserIdRef.current === activeUid) {
                setOfflineQueue(items);
              }
            },
            onItemSynced: () => {
              if (currentUserIdRef.current === activeUid) {
                bumpRefresh();
              }
            },
            onUnauthorized: () => {
              offlineAuthPausedRef.current = true;
            },
          });
          if (currentUserIdRef.current === activeUid && !result.skipped) {
            setOfflineQueue(result.items);
          }
          const queued = pendingFlushOptsRef.current;
          pendingFlushOptsRef.current = null;
          if (!queued || result.pausedReason) {
            break;
          }
          nextOpts = queued;
        }
      } finally {
        offlineQueueFlushingRef.current = false;
        pendingFlushOptsRef.current = null;
        if (currentUserIdRef.current === uid) {
          setOfflineQueueSyncing(false);
        }
      }
    },
    [bumpRefresh, currentUserIdRef, isBrowserOnlineRef],
  );

  // Load current user's offline queue and clear any other user's queue immediately on sign-in.
  useEffect(() => {
    if (!currentUserId) {
      setOfflineQueue([]);
      setEditingQueuedItem(null);
      return;
    }
    offlineAuthPausedRef.current = false;
    clearOtherUsersOfflineQueues(currentUserId);
    setOfflineQueue(loadOfflineQueue(currentUserId));
  }, [currentUserId]);

  // Auto-flush queued offline expenses on initial online signed-in load, online event,
  // visibilitychange (foreground), and window focus (no Service Worker Background Sync).
  useEffect(() => {
    if (
      !currentUserId ||
      maintenanceBlocksCurrentUser ||
      offlineSnapshotSavedAt ||
      !isBrowserOnline
    ) {
      return;
    }
    const triggerFlush = () => {
      if (offlineAuthPausedRef.current) {
        return;
      }
      if (loadOfflineQueue(currentUserId).some((it) => it.status === 'pending')) {
        void runOfflineQueueFlush();
      }
    };
    triggerFlush();

    const handleVisibility = () => {
      if (document.visibilityState === 'visible') {
        triggerFlush();
      }
    };
    const handleFocus = () => {
      triggerFlush();
    };
    window.addEventListener('online', triggerFlush);
    document.addEventListener('visibilitychange', handleVisibility);
    window.addEventListener('focus', handleFocus);
    return () => {
      window.removeEventListener('online', triggerFlush);
      document.removeEventListener('visibilitychange', handleVisibility);
      window.removeEventListener('focus', handleFocus);
    };
  }, [
    currentUserId,
    maintenanceBlocksCurrentUser,
    offlineSnapshotSavedAt,
    isBrowserOnline,
    runOfflineQueueFlush,
  ]);

  const handleEditQueuedItem = (item: QueuedExpenseItem) => {
    setEditingQueuedItem(item);
    onEditQueuedItemOpened(item);
  };

  const handleRetryQueuedItem = (item: QueuedExpenseItem) => {
    void runOfflineQueueFlush({ onlyIds: [item.id], retryFailed: true });
  };

  const handleRetryAllQueued = (groupId: string) => {
    void runOfflineQueueFlush({ groupId, retryFailed: true });
  };

  const handleDiscardQueuedItem = (item: QueuedExpenseItem) => {
    const uid = currentUserIdRef.current;
    if (!uid) {
      return;
    }
    setOfflineQueue(removeQueuedExpense(uid, item.id));
    if (editingQueuedItem?.id === item.id) {
      setEditingQueuedItem(null);
      onEditingQueuedItemDiscarded();
    }
  };

  return {
    offlineQueue,
    setOfflineQueue,
    offlineQueueSyncing,
    offlineAuthPausedRef,
    editingQueuedItem,
    setEditingQueuedItem,
    runOfflineQueueFlush,
    handleEditQueuedItem,
    handleRetryQueuedItem,
    handleRetryAllQueued,
    handleDiscardQueuedItem,
  };
}
