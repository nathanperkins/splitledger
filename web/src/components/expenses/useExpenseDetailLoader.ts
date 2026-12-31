import { useEffect, useRef, type MutableRefObject } from 'react';
import {
  api,
  type ExpenseDetailDTO,
  type GroupMemberDTO,
  type LedgerResponse,
} from '../../api/client';
import { normalizeCurrency } from '../../lib/money';
import { isNetworkError } from '../../lib/offlineCache';
import {
  loadOfflineExpenseDetail,
  saveOfflineExpenseDetail,
  synthesizeOfflineExpenseDetail,
} from '../../lib/offlineExpenseCache';

export function useExpenseDetailLoader(params: {
  groupId: string;
  expenseId: string;
  currentUserId: string;
  offline: boolean;
  cachedLedger: LedgerResponse | null;
  members: GroupMemberDTO[];
  groupCurrencyProp?: string;
  refreshTick: number;
  activeKeyRef: MutableRefObject<string>;
  refreshSeqRef: MutableRefObject<number>;
  isEditingRef: MutableRefObject<boolean>;
  setDetail: (detail: ExpenseDetailDTO | null) => void;
  setOfflineSource: (src: 'cache' | 'summary' | null) => void;
  setLoading: (loading: boolean) => void;
  setLoadError: (err: string) => void;
  resetActionState: () => void;
  resetEditState: () => void;
  onResetViewState: () => void;
}) {
  const {
    groupId,
    expenseId,
    currentUserId,
    offline,
    cachedLedger,
    members,
    groupCurrencyProp,
    refreshTick,
    activeKeyRef,
    refreshSeqRef,
    isEditingRef,
    setDetail,
    setOfflineSource,
    setLoading,
    setLoadError,
    resetActionState,
    resetEditState,
    onResetViewState,
  } = params;

  const detailLoadedRef = useRef(false);
  const lastLoadedKeyRef = useRef('');
  const cachedLedgerRef = useRef(cachedLedger);
  cachedLedgerRef.current = cachedLedger;
  const membersRef = useRef(members);
  membersRef.current = members;
  const groupCurrencyPropRef = useRef(groupCurrencyProp);
  groupCurrencyPropRef.current = groupCurrencyProp;
  const onResetViewStateRef = useRef(onResetViewState);
  onResetViewStateRef.current = onResetViewState;

  useEffect(() => {
    const mountedKey = `${groupId}:${expenseId}`;
    const isConnectivityOnlyChange =
      lastLoadedKeyRef.current === mountedKey && detailLoadedRef.current;
    if (isConnectivityOnlyChange && (offline || isEditingRef.current)) {
      return;
    }
    lastLoadedKeyRef.current = mountedKey;
    activeKeyRef.current = mountedKey;
    refreshSeqRef.current += 1;
    const controller = new AbortController();
    if (!isConnectivityOnlyChange) {
      resetActionState();
      setLoading(true);
      setLoadError('');
      setOfflineSource(null);
      resetEditState();
      onResetViewStateRef.current();
      detailLoadedRef.current = false;
    }

    const loadOfflineFallback = (): boolean => {
      const cached = loadOfflineExpenseDetail(currentUserId, groupId, expenseId);
      if (cached) {
        detailLoadedRef.current = true;
        setDetail(cached.detail);
        setOfflineSource('cache');
        setLoading(false);
        return true;
      }
      const ledgerSnap = cachedLedgerRef.current;
      if (ledgerSnap) {
        const synth = synthesizeOfflineExpenseDetail(
          groupId,
          expenseId,
          ledgerSnap,
          membersRef.current,
          normalizeCurrency(ledgerSnap.currency ?? groupCurrencyPropRef.current),
          currentUserId,
        );
        if (synth) {
          detailLoadedRef.current = true;
          setDetail(synth);
          setOfflineSource('summary');
          setLoading(false);
          return true;
        }
      }
      return false;
    };

    if (offline) {
      if (!loadOfflineFallback()) {
        setLoadError('This expense is not cached offline yet. Reconnect to view its details.');
        setLoading(false);
      }
      return () => {
        activeKeyRef.current = '';
        controller.abort();
      };
    }

    api
      .getExpense(groupId, expenseId, controller.signal)
      .then((res) => {
        if (!controller.signal.aborted && activeKeyRef.current === mountedKey) {
          saveOfflineExpenseDetail(currentUserId, groupId, res);
          detailLoadedRef.current = true;
          setDetail(res);
          setOfflineSource(null);
          setLoading(false);
        }
      })
      .catch((err) => {
        if (controller.signal.aborted || activeKeyRef.current !== mountedKey) {
          return;
        }
        if (isNetworkError(err) && loadOfflineFallback()) {
          return;
        }
        if (!isConnectivityOnlyChange) {
          setLoadError(err instanceof Error ? err.message : 'Failed to load expense.');
          setLoading(false);
        }
      });
    return () => {
      activeKeyRef.current = '';
      controller.abort();
    };
  }, [
    groupId,
    expenseId,
    currentUserId,
    offline,
    activeKeyRef,
    refreshSeqRef,
    isEditingRef,
    resetActionState,
    resetEditState,
    setDetail,
    setOfflineSource,
    setLoading,
    setLoadError,
  ]);

  useEffect(() => {
    if (offline || refreshTick <= 0 || !detailLoadedRef.current || isEditingRef.current) {
      return;
    }
    const mountedKey = `${groupId}:${expenseId}`;
    const seq = ++refreshSeqRef.current;
    const controller = new AbortController();
    api
      .getExpense(groupId, expenseId, controller.signal)
      .then((res) => {
        if (
          !controller.signal.aborted &&
          activeKeyRef.current === mountedKey &&
          refreshSeqRef.current === seq &&
          !isEditingRef.current
        ) {
          saveOfflineExpenseDetail(currentUserId, groupId, res);
          setOfflineSource(null);
          setDetail(res);
        }
      })
      .catch(() => {
        // Leave existing detail intact during silent live refreshes.
      });
    return () => controller.abort();
  }, [
    groupId,
    expenseId,
    currentUserId,
    offline,
    refreshTick,
    activeKeyRef,
    refreshSeqRef,
    isEditingRef,
    setDetail,
    setOfflineSource,
  ]);
}
