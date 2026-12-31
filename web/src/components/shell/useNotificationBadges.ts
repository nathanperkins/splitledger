import { useCallback, useEffect, useMemo, useRef, useState, type MutableRefObject } from 'react';
import { api } from '../../api/client';
import {
  clearAppBadge,
  clearGroupSessionUnread,
  computeDisplayUnreadByGroup,
  EMPTY_NOTIFICATION_BADGE_STATE,
  mergeClearedIntoSession,
  normalizeServerUnreadMap,
  syncAppBadge,
  type NotificationBadgeState,
} from '../../lib/appBadge';
import { parsePushRefreshMessage } from '../../lib/liveRefresh';
import type { ActiveTab } from './shellHelpers';

const MARK_READ_MIN_INTERVAL_MS = 1000;

interface UseNotificationBadgesParams {
  authenticated: boolean;
  authLost: boolean;
  currentUserId: string | null;
  activeGroupId: string | null;
  activeGroupIdRef: MutableRefObject<string | null>;
  tab: ActiveTab;
  tabRef: MutableRefObject<ActiveTab>;
  isBrowserOnline: boolean;
  maintenanceBlocksCurrentUser: boolean;
  offlineSnapshotSavedAt: string | null;
  refreshTick: number;
}

export function useNotificationBadges({
  authenticated,
  authLost,
  currentUserId,
  activeGroupId,
  activeGroupIdRef,
  tab,
  tabRef,
  isBrowserOnline,
  maintenanceBlocksCurrentUser,
  offlineSnapshotSavedAt,
  refreshTick,
}: UseNotificationBadgesParams) {
  const [badgeState, setBadgeState] = useState<NotificationBadgeState>(
    EMPTY_NOTIFICATION_BADGE_STATE,
  );
  const badgeStateRef = useRef<NotificationBadgeState>(badgeState);
  badgeStateRef.current = badgeState;

  const generationRef = useRef(0);
  const prevUserIdRef = useRef<string | null>(null);
  const markInFlightRef = useRef(false);
  const pendingAfterMarkRef = useRef<
    { kind: 'mark'; skipGroupId?: string | null } | { kind: 'refresh' } | null
  >(null);
  const lastMarkAtRef = useRef(0);
  const lastRefreshTickRef = useRef(refreshTick);
  const initializedForUserRef = useRef<string | null>(null);
  const fetchSeqRef = useRef(0);

  const canSync =
    authenticated &&
    !authLost &&
    Boolean(currentUserId) &&
    isBrowserOnline &&
    !maintenanceBlocksCurrentUser &&
    !offlineSnapshotSavedAt;
  const canSyncRef = useRef(canSync);
  canSyncRef.current = canSync;

  const refreshUnreadCounts = useCallback(async () => {
    if (!canSyncRef.current) {
      return;
    }
    if (markInFlightRef.current) {
      if (!pendingAfterMarkRef.current) {
        pendingAfterMarkRef.current = { kind: 'refresh' };
      }
      return;
    }
    const gen = generationRef.current;
    const seq = ++fetchSeqRef.current;
    try {
      const res = await api.getUnreadNotifications();
      if (generationRef.current !== gen || fetchSeqRef.current !== seq) {
        return;
      }
      const liveByGroup = normalizeServerUnreadMap(res.by_group);
      setBadgeState((prev) => ({
        inSessionByGroup: prev.inSessionByGroup,
        liveByGroup,
      }));
      const isHidden = typeof document !== 'undefined' && document.visibilityState === 'hidden';
      if (isHidden) {
        void syncAppBadge(res.total_unread);
      } else {
        void clearAppBadge();
      }
    } catch {
      // Leave existing badge state intact on transient fetch errors.
    }
  }, []);

  const markReadAndClearBadge = useCallback(
    async (opts?: { force?: boolean; skipGroupId?: string | null }) => {
      void clearAppBadge();
      if (!canSyncRef.current) {
        return;
      }
      if (markInFlightRef.current) {
        pendingAfterMarkRef.current = { kind: 'mark', skipGroupId: opts?.skipGroupId };
        return;
      }
      const now = Date.now();
      if (!opts?.force && now - lastMarkAtRef.current < MARK_READ_MIN_INTERVAL_MS) {
        return;
      }
      markInFlightRef.current = true;
      lastMarkAtRef.current = now;
      fetchSeqRef.current += 1;
      const gen = generationRef.current;
      try {
        const res = await api.markNotificationsRead();
        if (generationRef.current !== gen) {
          return;
        }
        fetchSeqRef.current += 1;
        const effectiveSkipGroupId =
          tabRef.current === 'activity'
            ? (activeGroupIdRef.current ?? opts?.skipGroupId ?? null)
            : (opts?.skipGroupId ?? null);
        setBadgeState((prev) =>
          mergeClearedIntoSession(
            prev.inSessionByGroup,
            res.cleared_by_group,
            effectiveSkipGroupId,
          ),
        );
      } catch {
        // Non-critical badge sync failure; leave existing badge state intact.
      } finally {
        if (generationRef.current === gen) {
          markInFlightRef.current = false;
          const pending = pendingAfterMarkRef.current;
          pendingAfterMarkRef.current = null;
          if (pending && canSyncRef.current) {
            if (pending.kind === 'mark') {
              void markReadAndClearBadge({ force: true, skipGroupId: pending.skipGroupId });
            } else {
              void refreshUnreadCounts();
            }
          }
        }
      }
    },
    [activeGroupIdRef, refreshUnreadCounts, tabRef],
  );

  // Reset state and clear OS badge on sign-out, auth loss, direct user switch, or maintenance block.
  useEffect(() => {
    const userSwitched = prevUserIdRef.current !== currentUserId;
    if (
      !authenticated ||
      !currentUserId ||
      authLost ||
      maintenanceBlocksCurrentUser ||
      userSwitched
    ) {
      generationRef.current += 1;
      prevUserIdRef.current = currentUserId;
      initializedForUserRef.current = null;
      lastMarkAtRef.current = 0;
      markInFlightRef.current = false;
      pendingAfterMarkRef.current = null;
      fetchSeqRef.current += 1;
      setBadgeState(EMPTY_NOTIFICATION_BADGE_STATE);
      void clearAppBadge();
    }
  }, [authenticated, authLost, currentUserId, maintenanceBlocksCurrentUser]);

  // On initial signed-in online visible mount, clear OS badge and advance server watermark.
  useEffect(() => {
    if (!canSync || !currentUserId) {
      return;
    }
    if (initializedForUserRef.current === currentUserId) {
      return;
    }
    const isVisible = typeof document === 'undefined' || document.visibilityState !== 'hidden';
    if (!isVisible) {
      return;
    }
    initializedForUserRef.current = currentUserId;
    void markReadAndClearBadge({ force: true });
  }, [canSync, currentUserId, markReadAndClearBadge]);

  // Clear OS badge and mark read whenever the app regains focus or becomes visible.
  useEffect(() => {
    if (!canSync) {
      return;
    }
    const handleFocusOrVisible = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'hidden') {
        return;
      }
      void markReadAndClearBadge();
    };
    window.addEventListener('focus', handleFocusOrVisible);
    document.addEventListener('visibilitychange', handleFocusOrVisible);
    return () => {
      window.removeEventListener('focus', handleFocusOrVisible);
      document.removeEventListener('visibilitychange', handleFocusOrVisible);
    };
  }, [canSync, markReadAndClearBadge]);

  // Clear active group's in-app badge when visiting its Activity tab.
  useEffect(() => {
    if (tab !== 'activity' || !activeGroupId) {
      return;
    }
    const hadLiveForGroup = (badgeStateRef.current.liveByGroup[activeGroupId] ?? 0) > 0;
    setBadgeState((prev) => clearGroupSessionUnread(prev, activeGroupId));
    if (hadLiveForGroup && canSyncRef.current) {
      void markReadAndClearBadge({ force: true, skipGroupId: activeGroupId });
    }
  }, [tab, activeGroupId, markReadAndClearBadge]);

  // Refresh unread counts (or clear if already viewing Activity) when refreshTick advances.
  useEffect(() => {
    if (refreshTick <= lastRefreshTickRef.current) {
      lastRefreshTickRef.current = refreshTick;
      return;
    }
    lastRefreshTickRef.current = refreshTick;
    if (!canSync) {
      return;
    }
    const isVisible = typeof document === 'undefined' || document.visibilityState !== 'hidden';
    if (isVisible && tabRef.current === 'activity' && activeGroupIdRef.current) {
      void markReadAndClearBadge({ skipGroupId: activeGroupIdRef.current });
      return;
    }
    void refreshUnreadCounts();
  }, [refreshTick, canSync, activeGroupIdRef, tabRef, markReadAndClearBadge, refreshUnreadCounts]);

  // Listen for Service Worker push-refresh messages across ANY group.
  useEffect(() => {
    if (typeof navigator === 'undefined' || !('serviceWorker' in navigator)) {
      return;
    }
    const handleSWMessage = (event: MessageEvent) => {
      const msg = parsePushRefreshMessage(event.data);
      if (!msg || !canSyncRef.current) {
        return;
      }
      const isVisible = typeof document === 'undefined' || document.visibilityState !== 'hidden';
      const activeId = activeGroupIdRef.current;
      const isActiveGroupActivity =
        isVisible &&
        tabRef.current === 'activity' &&
        Boolean(activeId) &&
        (!msg.groupId || msg.groupId === activeId);
      if (isActiveGroupActivity) {
        void markReadAndClearBadge({ skipGroupId: activeId });
        return;
      }
      void refreshUnreadCounts();
    };
    navigator.serviceWorker.addEventListener('message', handleSWMessage);
    return () => {
      navigator.serviceWorker.removeEventListener('message', handleSWMessage);
    };
  }, [activeGroupIdRef, tabRef, markReadAndClearBadge, refreshUnreadCounts]);

  const summary = useMemo(() => computeDisplayUnreadByGroup(badgeState), [badgeState]);
  const unreadActivityCount = activeGroupId ? (summary.byGroup[activeGroupId] ?? 0) : 0;

  return {
    unreadByGroup: summary.byGroup,
    totalUnread: summary.total,
    unreadActivityCount,
  };
}
