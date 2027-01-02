import { useCallback, useEffect, useRef, useState } from 'react';
import { api } from '../../api/client';
import {
  clearVenmoHandoffForGroup,
  loadVenmoHandoff,
  saveVenmoHandoff,
  venmoHandoffStorageKey,
  type PendingVenmoHandoff,
} from '../../lib/venmoHandoff';

interface UseVenmoHandoffParams {
  currentUserId: string | null;
  activeGroupId: string | null;
  onOpenSettleUpDialog: () => void;
  onDraftPosted?: (draftId: string) => void;
  onSettled: () => void;
}

export function useVenmoHandoff({
  currentUserId,
  activeGroupId,
  onOpenSettleUpDialog,
  onDraftPosted,
  onSettled,
}: UseVenmoHandoffParams) {
  const [pendingHandoff, setPendingHandoff] = useState<PendingVenmoHandoff | null>(null);
  const [activeHandoffForDialog, setActiveHandoffForDialog] = useState<PendingVenmoHandoff | null>(
    null,
  );
  const [settling, setSettling] = useState(false);
  const [settleError, setSettleError] = useState('');
  const settlingRef = useRef(false);
  const persistedRef = useRef(true);
  const activeContextRef = useRef({ userId: currentUserId, groupId: activeGroupId });
  activeContextRef.current = { userId: currentUserId, groupId: activeGroupId };
  const inflightContextRef = useRef<{ userId: string; groupId: string; launchedAt: string } | null>(
    null,
  );

  const syncFromStorage = useCallback(() => {
    if (!currentUserId || !activeGroupId) {
      setPendingHandoff(null);
      return;
    }
    const loaded = loadVenmoHandoff(currentUserId, { groupId: activeGroupId });
    if (loaded) {
      persistedRef.current = true;
      setPendingHandoff(loaded);
      return;
    }
    if (!persistedRef.current) {
      return;
    }
    setPendingHandoff(null);
  }, [currentUserId, activeGroupId]);

  useEffect(() => {
    persistedRef.current = true;
    setSettleError('');
    setActiveHandoffForDialog(null);
    const inflight = inflightContextRef.current;
    setSettling(
      Boolean(inflight && inflight.userId === currentUserId && inflight.groupId === activeGroupId),
    );
    syncFromStorage();
  }, [currentUserId, activeGroupId, syncFromStorage]);

  useEffect(() => {
    if (!currentUserId || !activeGroupId || typeof window === 'undefined') {
      return;
    }
    const expectedKey = venmoHandoffStorageKey(currentUserId);
    const onFocusOrVisible = () => {
      if (typeof document === 'undefined' || document.visibilityState === 'visible') {
        syncFromStorage();
      }
    };
    const onStorage = (e: StorageEvent) => {
      if (e.key === null || e.key === expectedKey) {
        persistedRef.current = true;
        syncFromStorage();
      }
    };
    window.addEventListener('focus', onFocusOrVisible);
    document.addEventListener('visibilitychange', onFocusOrVisible);
    window.addEventListener('storage', onStorage);
    return () => {
      window.removeEventListener('focus', onFocusOrVisible);
      document.removeEventListener('visibilitychange', onFocusOrVisible);
      window.removeEventListener('storage', onStorage);
    };
  }, [currentUserId, activeGroupId, syncFromStorage]);

  const recordHandoff = useCallback((handoff: PendingVenmoHandoff) => {
    persistedRef.current = saveVenmoHandoff(handoff);
    setPendingHandoff(handoff);
    setSettleError('');
  }, []);

  const clearHandoffForActiveGroup = useCallback(() => {
    persistedRef.current = true;
    if (currentUserId && activeGroupId) {
      clearVenmoHandoffForGroup(currentUserId, activeGroupId);
    }
    setPendingHandoff(null);
    setActiveHandoffForDialog(null);
    setSettleError('');
  }, [currentUserId, activeGroupId]);

  const dismissHandoff = useCallback(() => {
    clearHandoffForActiveGroup();
  }, [clearHandoffForActiveGroup]);

  const clearDialogHandoff = useCallback(() => {
    setActiveHandoffForDialog(null);
  }, []);

  const openEditHandoff = useCallback(() => {
    if (!pendingHandoff) {
      return;
    }
    setSettleError('');
    setActiveHandoffForDialog(pendingHandoff);
    onOpenSettleUpDialog();
  }, [pendingHandoff, onOpenSettleUpDialog]);

  const handleOneTapSettle = useCallback(async () => {
    if (settlingRef.current || !pendingHandoff || !currentUserId || !activeGroupId) {
      return;
    }
    if (pendingHandoff.userId !== currentUserId || pendingHandoff.groupId !== activeGroupId) {
      syncFromStorage();
      return;
    }
    const handoff = pendingHandoff;
    if (persistedRef.current) {
      const fresh = loadVenmoHandoff(handoff.userId, { groupId: handoff.groupId });
      if (!fresh || fresh.launchedAt !== handoff.launchedAt) {
        setPendingHandoff(fresh);
        return;
      }
    }
    settlingRef.current = true;
    inflightContextRef.current = {
      userId: handoff.userId,
      groupId: handoff.groupId,
      launchedAt: handoff.launchedAt,
    };
    setSettling(true);
    setSettleError('');
    try {
      await api.createSettlement(handoff.groupId, {
        from_user_id: handoff.fromUserId,
        to_user_id: handoff.toUserId,
        amount_minor: handoff.amountMinor,
        currency: 'USD',
        method: 'venmo',
        note: handoff.note || undefined,
        settled_date: handoff.settledDate,
      });
      clearVenmoHandoffForGroup(handoff.userId, handoff.groupId, undefined, handoff.launchedAt);
      const stillActive =
        activeContextRef.current.userId === handoff.userId &&
        activeContextRef.current.groupId === handoff.groupId;
      if (handoff.draftId && activeContextRef.current.userId === handoff.userId) {
        onDraftPosted?.(handoff.draftId);
      }
      if (stillActive) {
        persistedRef.current = true;
        setPendingHandoff((cur) => (cur?.launchedAt === handoff.launchedAt ? null : cur));
        setActiveHandoffForDialog((cur) => (cur?.launchedAt === handoff.launchedAt ? null : cur));
        onSettled();
      }
    } catch (err) {
      const stillActive =
        activeContextRef.current.userId === handoff.userId &&
        activeContextRef.current.groupId === handoff.groupId;
      if (stillActive) {
        setSettleError(err instanceof Error ? err.message : 'Failed to record Venmo settlement.');
      }
    } finally {
      settlingRef.current = false;
      inflightContextRef.current = null;
      const stillActive =
        activeContextRef.current.userId === handoff.userId &&
        activeContextRef.current.groupId === handoff.groupId;
      if (stillActive) {
        setSettling(false);
      }
    }
  }, [pendingHandoff, currentUserId, activeGroupId, onDraftPosted, onSettled, syncFromStorage]);

  return {
    pendingHandoff,
    activeHandoffForDialog,
    clearDialogHandoff,
    settling,
    settleError,
    recordHandoff,
    clearHandoffForActiveGroup,
    dismissHandoff,
    openEditHandoff,
    handleOneTapSettle,
  };
}
