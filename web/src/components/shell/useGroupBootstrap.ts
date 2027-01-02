import { useEffect, useState, type MutableRefObject } from 'react';
import {
  api,
  onUnauthorized,
  type GroupDetailDTO,
  type GroupSummaryDTO,
  type LedgerResponse,
  type MaintenanceState,
  type UserDTO,
} from '../../api/client';
import { currentYear, currentYearMonth, currentYearQuarter, todayPlainDate } from '../../lib/dates';
import { clearAllBulkSelectionDrafts } from '../../lib/bulkSelectionDraft';
import { clearAllExpenseDrafts } from '../../lib/expenseDraft';
import { ALL_LEDGER_DATE_RANGE, type LedgerDateRange } from '../../lib/ledgerDateRange';
import {
  clearOtherUsersLocalDrafts,
  clearUserLocalDrafts,
  countLocalDrafts,
  type LocalDraftItem,
} from '../../lib/localDrafts';
import {
  clearOtherUsersOfflineExpenseCaches,
  clearUserOfflineExpenseCache,
} from '../../lib/offlineExpenseCache';
import { clearOfflineSnapshot, isNetworkError, loadOfflineSnapshot } from '../../lib/offlineCache';
import {
  clearUserOfflineQueue,
  countOfflineQueue,
  type QueuedExpenseItem,
} from '../../lib/offlineQueue';
import { clearOtherUsersVenmoHandoffs, clearVenmoHandoff } from '../../lib/venmoHandoff';
import {
  buildRoutePath,
  clearPendingRoute,
  makeHistoryState,
  parseLocation,
  type AppRoute,
  type LedgerViewMode,
} from '../../lib/router';
import {
  DEFAULT_SPENDING_ROLLING_DAYS,
  type SpendingPeriod,
  type SpendingRollingDays,
  type SpendingScope,
} from '../../lib/spending';
import { computeBackLabel, type ActiveTab, type AuthState, type NavigateFn } from './shellHelpers';
import type { SpendingRoutePatch } from './useSpendingNavigation';

interface UseGroupBootstrapParams {
  bootstrapTick: number;
  refreshTick: number;
  auth: AuthState;
  setAuth: React.Dispatch<React.SetStateAction<AuthState>>;
  setAuthError: (msg: string) => void;
  setAuthLost: (lost: boolean) => void;
  setMcpConfig: (cfg: { enabled: boolean; url: string }) => void;
  setMaintenance: (next: MaintenanceState | null) => void;
  maintenanceBlocksCurrentUser: boolean;
  offlineSnapshotSavedAt: string | null;
  setOfflineSnapshotSavedAt: (ts: string | null) => void;
  setOfflineRetrying: (retrying: boolean) => void;
  offlineAuthPausedRef: MutableRefObject<boolean>;
  setOfflineQueue: (items: QueuedExpenseItem[]) => void;
  setEditingQueuedItem: (item: QueuedExpenseItem | null) => void;
  setLocalDrafts: (items: LocalDraftItem[]) => void;
  clearLocalDraftReviews: () => void;
  currentUserId: string | null;
  currentUserIdRef: MutableRefObject<string | null>;
  activeGroupIdRef: MutableRefObject<string | null>;
  groupsReadyForUser: string | null;
  setGroupsReadyForUser: (uid: string | null) => void;
  setGroups: React.Dispatch<React.SetStateAction<GroupSummaryDTO[]>>;
  setGroupsError: (msg: string) => void;
  setActiveGroupId: (id: string | null) => void;
  setGroupDetail: React.Dispatch<React.SetStateAction<GroupDetailDTO | null>>;
  setLedger: React.Dispatch<React.SetStateAction<LedgerResponse | null>>;
  setLedgerError: (msg: string) => void;
  setImportDraftsState: (state: null) => void;
  setImportDraftsLoading: (loading: boolean) => void;
  setImportDraftsError: (msg: string) => void;
  setTab: (tab: ActiveTab) => void;
  applyLedgerRouteState: (view: LedgerViewMode, range: LedgerDateRange) => void;
  setSelectedExpenseId: (id: string | null) => void;
  setSelectedRefundId: (id: string | null) => void;
  setSelectedCheckpointId: (id: string | null) => void;
  setSelectedRecurringRuleId: (id: string | null) => void;
  setExpenseBackLabel: (label: string) => void;
  setSettlementLabel: (label: string) => void;
  setSettlementBackLabel: (label: string) => void;
  setRecurringRuleTitle: (title: string) => void;
  setRecurringBackLabel: (label: string) => void;
  setInviteToken: (token: string | null) => void;
  switchSeqRef: MutableRefObject<number>;
  navDepthRef: MutableRefObject<number>;
  navigate: NavigateFn;
  bumpRefresh: () => void;
  applyTabState: (tab: ActiveTab) => void;
  applySpendingRoutePatch: (patch: SpendingRoutePatch) => void;
  resetGroupViewState: (opts?: { preserveScanReceipt?: boolean }) => void;
  resetLiveRefreshForAuthChange: () => void;
  clearShareIntake: () => void;
  setSharedReceiptFiles: (files: File[] | undefined) => void;
  closeConnectedAppsDialog: () => void;
  closeAllShellDialogsForLogout: () => void;
  onUnauthorizedCloseAddExpense: () => void;
}

export function useGroupBootstrap({
  bootstrapTick,
  refreshTick,
  auth,
  setAuth,
  setAuthError,
  setAuthLost,
  setMcpConfig,
  setMaintenance,
  maintenanceBlocksCurrentUser,
  offlineSnapshotSavedAt,
  setOfflineSnapshotSavedAt,
  setOfflineRetrying,
  offlineAuthPausedRef,
  setOfflineQueue,
  setEditingQueuedItem,
  setLocalDrafts,
  clearLocalDraftReviews,
  currentUserId,
  currentUserIdRef,
  activeGroupIdRef,
  setGroupsReadyForUser,
  setGroups,
  setGroupsError,
  setActiveGroupId,
  setGroupDetail,
  setLedger,
  setLedgerError,
  setImportDraftsState,
  setImportDraftsLoading,
  setImportDraftsError,
  setTab,
  applyLedgerRouteState,
  setSelectedExpenseId,
  setSelectedRefundId,
  setSelectedCheckpointId,
  setSelectedRecurringRuleId,
  setExpenseBackLabel,
  setSettlementLabel,
  setSettlementBackLabel,
  setRecurringRuleTitle,
  setRecurringBackLabel,
  setInviteToken,
  switchSeqRef,
  navDepthRef,
  navigate,
  bumpRefresh,
  applyTabState,
  applySpendingRoutePatch,
  resetGroupViewState,
  resetLiveRefreshForAuthChange,
  clearShareIntake,
  setSharedReceiptFiles,
  closeConnectedAppsDialog,
  closeAllShellDialogsForLogout,
  onUnauthorizedCloseAddExpense,
}: UseGroupBootstrapParams) {
  const [signOutConfirmOpen, setSignOutConfirmOpen] = useState(false);
  const [signOutUnsyncedCount, setSignOutUnsyncedCount] = useState(0);
  const [signOutDraftCount, setSignOutDraftCount] = useState(0);
  const [signOutBusy, setSignOutBusy] = useState(false);

  // Initial auth + maintenance bootstrap: single 200 OK session probe avoids 401/403 console errors.
  useEffect(() => {
    const controller = new AbortController();
    let cancelled = false;

    async function bootstrap() {
      const maintenancePromise = api.getMaintenanceStatus(controller.signal).catch(() => null);
      try {
        const [session, maintStatus] = await Promise.all([
          api.getSession(controller.signal),
          maintenancePromise,
        ]);
        let devUsers: UserDTO[] = [];
        if (session.dev_auth_enabled) {
          const res = await api.listDevUsers(controller.signal);
          devUsers = res.users;
        }
        if (cancelled) {
          return;
        }
        if (maintStatus) {
          setMaintenance(maintStatus);
        }
        setMcpConfig({
          enabled: Boolean(session.mcp_enabled),
          url: session.mcp_url ?? '',
        });
        if (session.authenticated && session.user) {
          setAuthLost(false);
          setOfflineSnapshotSavedAt(null);
          setOfflineRetrying(false);
          setAuth({
            kind: 'signed_in',
            user: session.user,
            devUsers,
            devAuthEnabled: session.dev_auth_enabled,
          });
          bumpRefresh();
        } else {
          setOfflineSnapshotSavedAt(null);
          setOfflineRetrying(false);
          clearOfflineSnapshot();
          clearAllExpenseDrafts();
          clearAllBulkSelectionDrafts();
          clearOtherUsersOfflineExpenseCaches(null);
          clearOtherUsersVenmoHandoffs(null);
          setAuth({
            kind: 'signed_out',
            devUsers,
            devAuthEnabled: session.dev_auth_enabled,
          });
        }
      } catch (err) {
        if (cancelled) {
          return;
        }
        setOfflineRetrying(false);
        const maintStatus = await maintenancePromise;
        if (!cancelled && maintStatus) {
          setMaintenance(maintStatus);
        }
        if (isNetworkError(err)) {
          const snapshot = loadOfflineSnapshot();
          if (snapshot) {
            setAuthError('');
            setGroupsError('');
            setLedgerError('');
            setOfflineSnapshotSavedAt(snapshot.savedAt);
            setGroups([snapshot.group]);
            setGroupDetail(snapshot.group);
            setLedger(snapshot.ledger);
            setActiveGroupId(snapshot.group.id);
            setGroupsReadyForUser(snapshot.user.id);
            setTab('ledger');
            setAuth({
              kind: 'signed_in',
              user: snapshot.user,
              devUsers: [],
              devAuthEnabled: false,
            });
            return;
          }
        }
        setAuthError(err instanceof Error ? err.message : 'Unable to reach backend server.');
        setAuth({ kind: 'signed_out', devUsers: [], devAuthEnabled: false });
      }
    }

    void bootstrap();
    return () => {
      cancelled = true;
      controller.abort();
    };
  }, [
    bootstrapTick,
    bumpRefresh,
    setActiveGroupId,
    setAuth,
    setAuthError,
    setAuthLost,
    setGroupDetail,
    setGroups,
    setGroupsError,
    setGroupsReadyForUser,
    setLedger,
    setLedgerError,
    setMaintenance,
    setMcpConfig,
    setOfflineRetrying,
    setOfflineSnapshotSavedAt,
    setTab,
  ]);

  // Clear cached offline snapshot, drafts, and live event stream immediately on any 401 response.
  // Queued offline expenses remain stored under the same user's id until they re-auth
  // (or are cleared automatically if a different user signs in).
  useEffect(() => {
    return onUnauthorized(() => {
      setAuthLost(true);
      offlineAuthPausedRef.current = true;
      resetLiveRefreshForAuthChange();
      clearOfflineSnapshot();
      clearAllExpenseDrafts();
      clearAllBulkSelectionDrafts();
      if (currentUserIdRef.current) {
        clearUserOfflineExpenseCache(currentUserIdRef.current);
      } else {
        clearOtherUsersOfflineExpenseCaches(null);
      }
      setOfflineSnapshotSavedAt(null);
      setEditingQueuedItem(null);
      clearLocalDraftReviews();
      onUnauthorizedCloseAddExpense();
    });
  }, [
    clearLocalDraftReviews,
    currentUserIdRef,
    offlineAuthPausedRef,
    onUnauthorizedCloseAddExpense,
    resetLiveRefreshForAuthChange,
    setAuthLost,
    setEditingQueuedItem,
    setOfflineSnapshotSavedAt,
  ]);

  // Load groups first whenever the authenticated user changes or refreshes,
  // sequencing before groupDetail/ledger/activity fetches so switching users
  // never fires 403/404 against a group the new user does not belong to.
  useEffect(() => {
    if (!currentUserId || maintenanceBlocksCurrentUser) {
      if (!currentUserId) {
        setGroups([]);
        setGroupsError('');
        setActiveGroupId(null);
        setGroupDetail(null);
        setLedger(null);
        setImportDraftsState(null);
        setImportDraftsLoading(false);
        setImportDraftsError('');
        setGroupsReadyForUser(null);
      }
      return;
    }
    if (offlineSnapshotSavedAt) {
      return;
    }
    const controller = new AbortController();
    setGroupsError('');
    api
      .listGroups(controller.signal)
      .then((res) => {
        if (controller.signal.aborted) {
          return;
        }
        setGroupsError('');
        const sorted = [...res.groups].sort((a, b) => a.created_at.localeCompare(b.created_at));
        setGroups(sorted);

        const currentRoute = parseLocation(window.location);
        if (currentRoute.kind === 'invite') {
          setGroupsReadyForUser(currentUserId);
          return;
        }

        const firstGroup = sorted[0];
        if (!firstGroup) {
          if (activeGroupIdRef.current !== null) {
            switchSeqRef.current += 1;
            resetGroupViewState();
          }
          setActiveGroupId(null);
          setTab('ledger');
          setSelectedExpenseId(null);
          setSelectedRefundId(null);
          if (window.location.pathname + window.location.search !== '/') {
            navigate({ kind: 'root' }, { replace: true });
          }
          setGroupsReadyForUser(currentUserId);
          return;
        }

        let targetGroupId = firstGroup.id;
        let targetTab: ActiveTab = 'ledger';
        let targetExpenseId: string | null = null;
        let targetCheckpointId: string | null = null;
        let targetRecurringRuleId: string | null = null;
        let targetPeriod: SpendingPeriod | undefined;
        let targetMonth: string | undefined;
        let targetQuarter: string | undefined;
        let targetYear: string | undefined;
        let targetRollingDays: SpendingRollingDays | undefined;
        let targetRollingTo: string | undefined;
        let targetScope: SpendingScope | undefined;
        let targetSpendingCategories: string[] | undefined;
        let targetSpendingExcludeCategories: string[] | undefined;
        let targetSpendingTags: string[] | undefined;
        let targetSpendingExcludeTags: string[] | undefined;
        let targetSpendingUntagged: boolean | undefined;
        let targetSpendingExcludeUntagged: boolean | undefined;
        let targetInvolvedOnly: boolean | undefined;
        let targetSharedOnly: boolean | undefined;
        let targetLedgerView: LedgerViewMode | undefined;
        let targetLedgerDateRange: LedgerDateRange | undefined;
        let canonicalRoute: AppRoute = {
          kind: 'tab',
          groupId: targetGroupId,
          tab: 'ledger',
        };
        let preserveTabOnSameExpense = false;

        if (currentRoute.kind === 'legacy-deep-link') {
          if (currentRoute.groupId && sorted.some((g) => g.id === currentRoute.groupId)) {
            targetGroupId = currentRoute.groupId;
            targetExpenseId = currentRoute.expenseId;
            canonicalRoute = targetExpenseId
              ? {
                  kind: 'expense',
                  groupId: targetGroupId,
                  expenseId: targetExpenseId,
                }
              : { kind: 'tab', groupId: targetGroupId, tab: 'ledger' };
          }
        } else if (
          currentRoute.kind !== 'root' &&
          sorted.some((g) => g.id === currentRoute.groupId)
        ) {
          targetGroupId = currentRoute.groupId;
          if (currentRoute.kind === 'group-root') {
            targetTab = 'ledger';
            canonicalRoute = { kind: 'tab', groupId: targetGroupId, tab: 'ledger' };
          } else if (currentRoute.kind === 'settlement') {
            targetTab = 'ledger';
            targetCheckpointId = currentRoute.checkpointId;
            canonicalRoute = currentRoute;
          } else if (currentRoute.kind === 'recurring') {
            targetTab = 'recurring';
            targetRecurringRuleId = currentRoute.ruleId;
            canonicalRoute = currentRoute;
          } else if (currentRoute.kind === 'tab') {
            targetTab = currentRoute.tab;
            targetPeriod =
              currentRoute.tab === 'spending' ? (currentRoute.period ?? 'rolling') : undefined;
            targetMonth =
              currentRoute.tab === 'spending'
                ? (currentRoute.month ?? currentYearMonth())
                : undefined;
            targetQuarter =
              currentRoute.tab === 'spending'
                ? (currentRoute.quarter ?? currentYearQuarter())
                : undefined;
            targetYear =
              currentRoute.tab === 'spending' ? (currentRoute.year ?? currentYear()) : undefined;
            targetRollingDays =
              currentRoute.tab === 'spending'
                ? (currentRoute.rollingDays ?? DEFAULT_SPENDING_ROLLING_DAYS)
                : undefined;
            targetRollingTo =
              currentRoute.tab === 'spending'
                ? currentRoute.rollingTo && currentRoute.rollingTo < todayPlainDate()
                  ? currentRoute.rollingTo
                  : ''
                : undefined;
            targetScope =
              currentRoute.tab === 'spending'
                ? currentRoute.scope === 'my_share'
                  ? 'my_share'
                  : 'group'
                : undefined;
            targetSpendingCategories =
              currentRoute.tab === 'spending' ? (currentRoute.categories ?? []) : undefined;
            targetSpendingExcludeCategories =
              currentRoute.tab === 'spending' ? (currentRoute.excludeCategories ?? []) : undefined;
            targetSpendingTags =
              currentRoute.tab === 'spending' ? (currentRoute.tags ?? []) : undefined;
            targetSpendingExcludeTags =
              currentRoute.tab === 'spending' ? (currentRoute.excludeTags ?? []) : undefined;
            targetSpendingUntagged =
              currentRoute.tab === 'spending' ? Boolean(currentRoute.untagged) : undefined;
            targetSpendingExcludeUntagged =
              currentRoute.tab === 'spending' ? Boolean(currentRoute.excludeUntagged) : undefined;
            targetInvolvedOnly =
              currentRoute.tab === 'spending'
                ? targetScope !== 'my_share' && Boolean(currentRoute.involvedOnly)
                : undefined;
            targetSharedOnly =
              currentRoute.tab === 'spending' ? Boolean(currentRoute.sharedOnly) : undefined;
            targetLedgerView = currentRoute.tab === 'ledger' ? currentRoute.ledgerView : undefined;
            targetLedgerDateRange =
              currentRoute.tab === 'ledger'
                ? (currentRoute.ledgerDateRange ?? ALL_LEDGER_DATE_RANGE)
                : undefined;
            canonicalRoute =
              currentRoute.tab === 'spending' && currentRoute.rollingTo && !targetRollingTo
                ? { ...currentRoute, rollingTo: undefined }
                : currentRoute;
          } else if (currentRoute.kind === 'expense') {
            targetTab = 'ledger';
            targetExpenseId = currentRoute.expenseId;
            canonicalRoute = currentRoute;
            preserveTabOnSameExpense = activeGroupIdRef.current === targetGroupId;
          }
        }

        if (activeGroupIdRef.current !== targetGroupId) {
          switchSeqRef.current += 1;
          resetGroupViewState();
        }
        setActiveGroupId(targetGroupId);
        if (!preserveTabOnSameExpense) {
          setTab(targetTab);
        }
        setSelectedExpenseId(targetExpenseId);
        setSelectedRefundId(
          canonicalRoute?.kind === 'expense' ? (canonicalRoute.refundId ?? null) : null,
        );
        setSelectedCheckpointId(targetCheckpointId);
        setSelectedRecurringRuleId(targetRecurringRuleId);
        if (targetExpenseId) {
          setExpenseBackLabel(computeBackLabel(window.history.state));
        } else {
          setExpenseBackLabel('Back to Ledger');
        }
        if (targetCheckpointId) {
          setSettlementBackLabel(computeBackLabel(window.history.state));
        } else {
          setSettlementLabel('');
          setSettlementBackLabel('Back to Ledger');
        }
        if (targetRecurringRuleId) {
          setRecurringBackLabel(computeBackLabel(window.history.state, 'Back to Recurring'));
        } else {
          setRecurringRuleTitle('');
          setRecurringBackLabel('Back to Recurring');
        }
        applySpendingRoutePatch({
          period: targetPeriod,
          month: targetMonth,
          quarter: targetQuarter,
          year: targetYear,
          rollingDays: targetRollingDays,
          rollingTo: targetRollingTo,
          scope: targetScope,
          categories: targetSpendingCategories,
          excludeCategories: targetSpendingExcludeCategories,
          tags: targetSpendingTags,
          excludeTags: targetSpendingExcludeTags,
          untagged: targetSpendingUntagged,
          excludeUntagged: targetSpendingExcludeUntagged,
          involvedOnly: targetInvolvedOnly,
          sharedOnly: targetSharedOnly,
        });
        if (targetLedgerView !== undefined || targetLedgerDateRange !== undefined) {
          applyLedgerRouteState(
            targetLedgerView ?? 'grouped',
            targetLedgerDateRange ?? ALL_LEDGER_DATE_RANGE,
          );
        }

        const canonicalUrl = buildRoutePath(canonicalRoute);
        if (window.location.pathname + window.location.search !== canonicalUrl) {
          navigate(canonicalRoute, { replace: true });
        }
        setGroupsReadyForUser(currentUserId);
      })
      .catch((err) => {
        if (!controller.signal.aborted) {
          setGroups([]);
          setActiveGroupId(null);
          setGroupsError(err instanceof Error ? err.message : 'Failed to load groups.');
        }
      });
    return () => controller.abort();
  }, [
    activeGroupIdRef,
    applyLedgerRouteState,
    applySpendingRoutePatch,
    currentUserId,
    maintenanceBlocksCurrentUser,
    navigate,
    offlineSnapshotSavedAt,
    refreshTick,
    resetGroupViewState,
    setActiveGroupId,
    setExpenseBackLabel,
    setGroupDetail,
    setGroups,
    setGroupsError,
    setGroupsReadyForUser,
    setImportDraftsError,
    setImportDraftsLoading,
    setImportDraftsState,
    setLedger,
    setRecurringBackLabel,
    setRecurringRuleTitle,
    setSelectedCheckpointId,
    setSelectedExpenseId,
    setSelectedRecurringRuleId,
    setSelectedRefundId,
    setSettlementBackLabel,
    setSettlementLabel,
    setTab,
    switchSeqRef,
  ]);

  const handleDevSwitch = async (userId: string) => {
    const seq = ++switchSeqRef.current;
    const isSwitchingUser = auth.kind === 'signed_in';
    setAuthError('');
    try {
      const switched = await api.devSwitch(userId);
      if (seq !== switchSeqRef.current) {
        return;
      }
      resetGroupViewState();
      closeConnectedAppsDialog();
      setSharedReceiptFiles(undefined);
      clearOfflineSnapshot();
      clearAllExpenseDrafts();
      clearAllBulkSelectionDrafts();
      clearOtherUsersLocalDrafts(switched.id);
      clearOtherUsersOfflineExpenseCaches(switched.id);
      clearOtherUsersVenmoHandoffs(switched.id);
      setOfflineSnapshotSavedAt(null);
      if (isSwitchingUser) {
        clearShareIntake();
      }
      setAuthLost(false);
      setGroups([]);
      setActiveGroupId(null);
      setGroupsError('');
      setGroupsReadyForUser(null);
      setAuth((prev) =>
        prev.kind === 'loading'
          ? prev
          : {
              kind: 'signed_in',
              user: switched,
              devUsers: prev.devUsers,
              devAuthEnabled: prev.devAuthEnabled,
            },
      );
      bumpRefresh();
    } catch (err) {
      if (seq === switchSeqRef.current) {
        setAuthError(err instanceof Error ? err.message : 'Switch user failed.');
      }
    }
  };

  const performLogout = async (options?: { discardQueue?: boolean }) => {
    const uid = currentUserIdRef.current;
    setAuthError('');
    setSignOutBusy(true);
    try {
      await api.logout();
    } catch (err) {
      setSignOutBusy(false);
      setAuthError(err instanceof Error ? err.message : 'Failed to sign out.');
      return;
    }
    setAuthLost(false);
    resetLiveRefreshForAuthChange();
    setSignOutBusy(false);
    setSignOutConfirmOpen(false);
    if (options?.discardQueue && uid) {
      clearUserOfflineQueue(uid);
      clearUserLocalDrafts(uid);
    }
    if (uid) {
      clearUserOfflineExpenseCache(uid);
      clearVenmoHandoff(uid);
    }
    offlineAuthPausedRef.current = false;
    setOfflineQueue([]);
    setEditingQueuedItem(null);
    setLocalDrafts([]);
    clearLocalDraftReviews();
    switchSeqRef.current += 1;
    closeAllShellDialogsForLogout();
    clearShareIntake();
    clearOfflineSnapshot();
    clearAllExpenseDrafts();
    clearAllBulkSelectionDrafts();
    setOfflineSnapshotSavedAt(null);
    setInviteToken(null);
    clearPendingRoute();
    navDepthRef.current = 0;
    window.history.replaceState(makeHistoryState(0), '', '/');
    resetGroupViewState();
    setGroupsError('');
    setGroupsReadyForUser(null);
    setGroups([]);
    setActiveGroupId(null);
    applyTabState('ledger');
    setAuth((prev) =>
      prev.kind === 'loading'
        ? prev
        : {
            kind: 'signed_out',
            devUsers: prev.devUsers,
            devAuthEnabled: prev.devAuthEnabled,
          },
    );
  };

  const handleLogout = async () => {
    const uid = currentUserIdRef.current;
    if (uid) {
      const freshCount = countOfflineQueue(uid);
      const freshDraftCount = countLocalDrafts(uid);
      if (freshCount > 0 || freshDraftCount > 0) {
        setAuthError('');
        setSignOutUnsyncedCount(freshCount);
        setSignOutDraftCount(freshDraftCount);
        setSignOutConfirmOpen(true);
        return;
      }
    }
    await performLogout();
  };

  return {
    signOutConfirmOpen,
    setSignOutConfirmOpen,
    signOutUnsyncedCount,
    signOutDraftCount,
    signOutBusy,
    handleDevSwitch,
    performLogout,
    handleLogout,
  };
}
