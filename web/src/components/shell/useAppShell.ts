import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type {
  GroupDetailDTO,
  GroupSummaryDTO,
  ImportDraftSummaryDTO,
  LedgerResponse,
  MaintenanceState,
} from '../../api/client';
import type { LedgerDateRange } from '../../lib/ledgerDateRange';
import { normalizeCurrency } from '../../lib/money';
import { saveOfflineSnapshot } from '../../lib/offlineCache';
import { readHistoryDepth, type AppRoute } from '../../lib/router';
import {
  computeDocumentTitle,
  performNavigate,
  readInitialRoute,
  type ActiveTab,
  type AuthState,
  type NavigateOptions,
} from './shellHelpers';
import { useAppNavigation } from './useAppNavigation';
import { useGroupActions } from './useGroupActions';
import { useGroupBootstrap } from './useGroupBootstrap';
import { useGroupSecondaryData } from './useGroupSecondaryData';
import { useLedgerData } from './useLedgerData';
import { useLiveRefresh } from './useLiveRefresh';
import { useLocalDrafts } from './useLocalDrafts';
import { useMaintenanceMode } from './useMaintenanceMode';
import { useNotificationBadges } from './useNotificationBadges';
import { useOfflineSync } from './useOfflineSync';
import { usePopStateSync } from './usePopStateSync';
import { useShareIntake } from './useShareIntake';
import { useShellDialogs } from './useShellDialogs';
import { useSpendingNavigation } from './useSpendingNavigation';
import { useVenmoHandoff } from './useVenmoHandoff';

export function useAppShell() {
  const [initialRoute] = useState<AppRoute>(() => readInitialRoute());
  const [auth, setAuth] = useState<AuthState>({ kind: 'loading' });
  const [authError, setAuthError] = useState('');
  const [inviteToken, setInviteToken] = useState<string | null>(() =>
    initialRoute.kind === 'invite' ? initialRoute.token : null,
  );
  const [groups, setGroups] = useState<GroupSummaryDTO[]>([]);
  const [groupsError, setGroupsError] = useState('');
  const [activeGroupId, setActiveGroupId] = useState<string | null>(() =>
    initialRoute.kind === 'root' || initialRoute.kind === 'invite' ? null : initialRoute.groupId,
  );
  const [groupDetail, setGroupDetail] = useState<GroupDetailDTO | null>(null);
  const [ledger, setLedger] = useState<LedgerResponse | null>(null);
  const [ledgerError, setLedgerError] = useState('');
  const [tab, setTab] = useState<ActiveTab>(() =>
    initialRoute.kind === 'tab' ? initialRoute.tab : 'ledger',
  );
  const [selectedExpenseId, setSelectedExpenseId] = useState<string | null>(() =>
    initialRoute.kind === 'expense' || initialRoute.kind === 'legacy-deep-link'
      ? initialRoute.expenseId
      : null,
  );
  const [selectedRecurringRuleId, setSelectedRecurringRuleId] = useState<string | null>(() =>
    initialRoute.kind === 'recurring' ? initialRoute.ruleId : null,
  );
  const [recurringError, setRecurringError] = useState('');
  const [recurringStatus, setRecurringStatus] = useState('');
  const [importDraftsState, setImportDraftsState] = useState<{
    groupId: string;
    userId: string;
    drafts: ImportDraftSummaryDTO[];
  } | null>(null);
  const [importDraftsLoading, setImportDraftsLoading] = useState(false);
  const [importDraftsError, setImportDraftsError] = useState('');
  const [importRefreshTick, setImportRefreshTick] = useState(0);
  const bumpImportDrafts = useCallback(() => setImportRefreshTick((t) => t + 1), []);
  const dialogs = useShellDialogs();

  const [offlineSnapshotSavedAt, setOfflineSnapshotSavedAt] = useState<string | null>(null);
  const offlineSnapshotSavedAtRef = useRef<string | null>(null);
  offlineSnapshotSavedAtRef.current = offlineSnapshotSavedAt;
  const [offlineRetrying, setOfflineRetrying] = useState(false);
  const [isBrowserOnline, setIsBrowserOnline] = useState(() =>
    typeof navigator === 'undefined' ? true : navigator.onLine !== false,
  );
  const isBrowserOnlineRef = useRef(isBrowserOnline);
  isBrowserOnlineRef.current = isBrowserOnline;
  const [bootstrapTick, setBootstrapTick] = useState(0);
  const [mcpConfig, setMcpConfig] = useState<{ enabled: boolean; url: string }>({
    enabled: false,
    url: '',
  });
  const [maintenance, setMaintenance] = useState<MaintenanceState | null>(null);

  const currentUserId = auth.kind === 'signed_in' ? auth.user.id : null;
  const [groupsReadyForUser, setGroupsReadyForUser] = useState<string | null>(null);
  const currentUserIdRef = useRef(currentUserId);
  currentUserIdRef.current = currentUserId;
  const groupsReadyForUserRef = useRef(groupsReadyForUser);
  groupsReadyForUserRef.current = groupsReadyForUser;
  const switchSeqRef = useRef(0);
  const activeGroupIdRef = useRef(activeGroupId);
  activeGroupIdRef.current = activeGroupId;
  const tabRef = useRef<ActiveTab>(tab);
  tabRef.current = tab;
  const inviteTokenRef = useRef(inviteToken);
  inviteTokenRef.current = inviteToken;
  const groupsRef = useRef(groups);
  groupsRef.current = groups;
  const navDepthRef = useRef<number>(
    typeof window !== 'undefined' ? readHistoryDepth(window.history.state) : 0,
  );
  const preserveLedgerErrorRef = useRef(false);
  const preserveRecurringErrorRef = useRef(false);
  const navigate = useCallback((route: AppRoute, options?: NavigateOptions) => {
    performNavigate(route, navDepthRef, options);
  }, []);

  const isCurrentUserAdmin = auth.kind === 'signed_in' && Boolean(auth.user.is_admin);
  const maintenanceBlocksCurrentUser = Boolean(maintenance?.enabled && !isCurrentUserAdmin);
  const activeGroupAuthorized =
    Boolean(currentUserId) &&
    Boolean(activeGroupId) &&
    groupsReadyForUser === currentUserId &&
    groups.some((g) => g.id === activeGroupId);

  const liveRefresh = useLiveRefresh({
    authenticated: auth.kind === 'signed_in',
    activeGroupAuthorized,
    activeGroupId,
    activeGroupIdRef,
    isBrowserOnline,
    maintenanceBlocksCurrentUser,
    offlineSnapshotSavedAt,
    offlineSnapshotSavedAtRef,
  });
  const {
    refreshTick,
    bumpRefresh,
    bumpMutationRefresh,
    authLost,
    setAuthLost,
    setInlineEditActive,
    setBulkSelectionActive,
    pendingLiveUpdate,
    setPendingLiveUpdate,
    topOpenDialog,
    applyLiveRefreshNow,
    resetLiveRefreshForAuthChange,
  } = liveRefresh;

  const notificationBadges = useNotificationBadges({
    authenticated: auth.kind === 'signed_in',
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
  });

  const offlineSync = useOfflineSync({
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
    onEditQueuedItemOpened: dialogs.openNewExpense,
    onEditingQueuedItemDiscarded: dialogs.closeAddExpenseDialog,
  });

  const spendingNav = useSpendingNavigation({ initialRoute, activeGroupIdRef, tabRef, navigate });
  const syncedGroup = groupDetail && groupDetail.id === activeGroupId ? groupDetail : null;
  const syncedLedger = ledger && ledger.group_id === activeGroupId ? ledger : null;
  const hasSyncedGroup = Boolean(syncedGroup);

  const shareIntake = useShareIntake({
    authenticated: auth.kind === 'signed_in',
    hasSyncedGroup,
    groupsReadyForUser,
    currentUserId,
    groupsLength: groups.length,
    switchSeqRef,
    onOpenScanReceipt: dialogs.openScanReceipt,
  });

  const secondaryData = useGroupSecondaryData({
    activeGroupAuthorized,
    activeGroupId,
    activeGroupIdRef,
    currentUserId,
    offlineSnapshotSavedAt,
    tab,
    selectedExpenseId,
    selectedRecurringRuleId,
    spendingPeriod: spendingNav.spendingPeriod,
    spendingMonth: spendingNav.spendingMonth,
    spendingQuarter: spendingNav.spendingQuarter,
    spendingYear: spendingNav.spendingYear,
    spendingRollingDays: spendingNav.spendingRollingDays,
    spendingRollingEndDate: spendingNav.spendingRollingEndDate,
    spendingScope: spendingNav.spendingScope,
    spendingTrendMonths: spendingNav.spendingTrendMonths,
    spendingInvolvedOnly: spendingNav.spendingInvolvedOnly,
    spendingSharedOnly: spendingNav.spendingSharedOnly,
    spendingCategories: spendingNav.spendingCategories,
    spendingExcludedCategories: spendingNav.spendingExcludedCategories,
    spendingTags: spendingNav.spendingTags,
    spendingExcludedTags: spendingNav.spendingExcludedTags,
    spendingUntagged: spendingNav.spendingUntagged,
    spendingExcludedUntagged: spendingNav.spendingExcludedUntagged,
    refreshTick,
    switchSeqRef,
    preserveRecurringErrorRef,
    setRecurringError,
    setRecurringStatus,
    setImportDraftsState,
    setImportDraftsLoading,
    setImportDraftsError,
    importRefreshTick,
  });
  const hasCurrentRecurring =
    secondaryData.recurringRulesState !== null &&
    secondaryData.recurringRulesState.groupId === activeGroupId;

  const nav = useAppNavigation({
    initialRoute,
    tab,
    setTab,
    tabRef,
    activeGroupId,
    activeGroupIdRef,
    navDepthRef,
    navigate,
    buildSpendingRoute: spendingNav.buildSpendingRoute,
    preserveLedgerErrorRef,
    preserveRecurringErrorRef,
    setLedgerError,
    setRecurringError,
    setRecurringStatus,
    setImportDraftsError,
    bumpImportDrafts,
    hasSyncedGroup,
    hasCurrentRecurring,
    recurringLoading: secondaryData.recurringLoading,
    recurringError,
    selectedExpenseId,
    setSelectedExpenseId,
    selectedRecurringRuleId,
    setSelectedRecurringRuleId,
  });

  const ledgerData = useLedgerData({
    activeGroupAuthorized,
    activeGroupId,
    currentUserId,
    offlineSnapshotSavedAt,
    setOfflineSnapshotSavedAt,
    setGroupDetail,
    ledger,
    setLedger,
    ledgerError,
    setLedgerError,
    ledgerView: nav.ledgerView,
    setLedgerView: nav.setLedgerView,
    ledgerDateRange: nav.ledgerDateRange,
    setLedgerDateRange: nav.setLedgerDateRange,
    preserveLedgerErrorRef,
    refreshTick,
  });

  const actions = useGroupActions({
    activeGroupId,
    activeGroupIdRef,
    switchSeqRef,
    tabRef,
    preserveLedgerErrorRef,
    preserveRecurringErrorRef,
    setLedger,
    setLedgerError,
    setRecurringError,
    setRecurringStatus,
    bumpMutationRefresh,
  });

  const localDrafts = useLocalDrafts({
    currentUserId,
    isOffline: Boolean(offlineSnapshotSavedAt) || !isBrowserOnline,
    syncedGroup,
    syncedLedger,
    onOpenExpenseDialog: dialogs.openNewExpense,
    onOpenSettleUpDialog: () => dialogs.setSettleUpOpen(true),
    onClearEditingQueuedItem: () => offlineSync.setEditingQueuedItem(null),
    onOpenExpenseDetail: (groupId, expenseId) => {
      if (activeGroupIdRef.current !== groupId) {
        return;
      }
      nav.handleOpenExpense(expenseId, 'ledger');
    },
    onDraftMutatedOnline: bumpMutationRefresh,
  });

  const { setActiveSettlementDraft, handleDraftPosted } = localDrafts;
  const { resetGroupDialogs, closeAllShellDialogs, setSettleUpOpen } = dialogs;
  const venmoHandoff = useVenmoHandoff({
    currentUserId,
    activeGroupId,
    onOpenSettleUpDialog: useCallback(() => {
      setActiveSettlementDraft(null);
      setSettleUpOpen(true);
    }, [setActiveSettlementDraft, setSettleUpOpen]),
    onDraftPosted: handleDraftPosted,
    onSettled: bumpMutationRefresh,
  });

  const { resetSpendingFilters } = spendingNav;
  const { resetDetailNavigationState } = nav;
  const { resetLedgerDataState } = ledgerData;
  const { resetSecondaryDataState } = secondaryData;
  const { resetGroupActionState, setStopConfirmTarget, setSkipConfirmTarget, setSkipConfirmError } =
    actions;
  const { setSharedReceiptFiles } = shareIntake;
  const { clearAllActiveReviews: clearLocalDraftReviews } = localDrafts;
  const { clearDialogHandoff } = venmoHandoff;

  const resetGroupViewState = useCallback(
    (opts?: { preserveScanReceipt?: boolean }) => {
      const preserveScan = Boolean(opts?.preserveScanReceipt);
      if (!preserveScan) setGroupDetail(null);
      setLedger(null);
      resetSpendingFilters();
      resetSecondaryDataState();
      resetDetailNavigationState();
      resetGroupActionState();
      resetGroupDialogs(preserveScan);
      clearLocalDraftReviews();
      clearDialogHandoff();
      if (!preserveScan) setSharedReceiptFiles(undefined);
      resetLedgerDataState();
      setPendingLiveUpdate(false);
      setInlineEditActive(false);
      setBulkSelectionActive(false);
    },
    [
      clearDialogHandoff,
      clearLocalDraftReviews,
      resetDetailNavigationState,
      resetGroupActionState,
      resetGroupDialogs,
      resetLedgerDataState,
      resetSecondaryDataState,
      resetSpendingFilters,
      setBulkSelectionActive,
      setInlineEditActive,
      setPendingLiveUpdate,
      setSharedReceiptFiles,
    ],
  );

  const setMaintenanceDialogOpenRef = useRef<(open: boolean) => void>(() => {});
  const closeAllShellDialogsForLogout = useCallback(() => {
    closeAllShellDialogs();
    clearLocalDraftReviews();
    clearDialogHandoff();
    setMaintenanceDialogOpenRef.current(false);
  }, [clearDialogHandoff, clearLocalDraftReviews, closeAllShellDialogs]);

  const handleBlockedNonAdmin = useCallback(() => {
    switchSeqRef.current += 1;
    closeAllShellDialogs();
    clearLocalDraftReviews();
    setStopConfirmTarget(null);
    setSkipConfirmTarget(null);
    setSkipConfirmError('');
    resetGroupViewState();
    setGroups([]);
    setGroupsError('');
    setActiveGroupId(null);
    setGroupsReadyForUser(null);
  }, [
    clearLocalDraftReviews,
    closeAllShellDialogs,
    resetGroupViewState,
    setSkipConfirmError,
    setSkipConfirmTarget,
    setStopConfirmTarget,
  ]);

  const maint = useMaintenanceMode({
    authLoading: auth.kind === 'loading',
    isCurrentUserAdmin,
    maintenance,
    setMaintenance,
    bumpRefresh,
    onBlockedNonAdmin: handleBlockedNonAdmin,
  });
  setMaintenanceDialogOpenRef.current = maint.setMaintenanceDialogOpen;
  const { setMaintenanceDialogOpen } = maint;

  const closeTransientModals = useCallback(() => {
    closeAllShellDialogs();
    setMaintenanceDialogOpen(false);
    setStopConfirmTarget(null);
    setSkipConfirmTarget(null);
    setSkipConfirmError('');
  }, [
    closeAllShellDialogs,
    setMaintenanceDialogOpen,
    setSkipConfirmError,
    setSkipConfirmTarget,
    setStopConfirmTarget,
  ]);

  const bootstrap = useGroupBootstrap({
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
    offlineAuthPausedRef: offlineSync.offlineAuthPausedRef,
    setOfflineQueue: offlineSync.setOfflineQueue,
    setEditingQueuedItem: offlineSync.setEditingQueuedItem,
    setLocalDrafts: localDrafts.setLocalDrafts,
    clearLocalDraftReviews,
    currentUserId,
    currentUserIdRef,
    activeGroupIdRef,
    groupsReadyForUser,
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
    applyLedgerRouteState: nav.applyLedgerRouteState,
    setSelectedExpenseId,
    setSelectedRefundId: nav.setSelectedRefundId,
    setSelectedCheckpointId: nav.setSelectedCheckpointId,
    setSelectedRecurringRuleId,
    setExpenseBackLabel: nav.setExpenseBackLabel,
    setSettlementLabel: nav.setSettlementLabel,
    setSettlementBackLabel: nav.setSettlementBackLabel,
    setRecurringRuleTitle: nav.setRecurringRuleTitle,
    setRecurringBackLabel: nav.setRecurringBackLabel,
    setInviteToken,
    switchSeqRef,
    navDepthRef,
    navigate,
    bumpRefresh,
    applyTabState: nav.applyTabState,
    applySpendingRoutePatch: spendingNav.applySpendingRoutePatch,
    resetGroupViewState,
    resetLiveRefreshForAuthChange,
    clearShareIntake: shareIntake.clearShareIntake,
    setSharedReceiptFiles,
    closeConnectedAppsDialog: dialogs.closeConnectedAppsDialog,
    closeAllShellDialogsForLogout,
    onUnauthorizedCloseAddExpense: dialogs.closeAddExpenseDialog,
  });

  usePopStateSync({
    navDepthRef,
    switchSeqRef,
    inviteTokenRef,
    currentUserIdRef,
    groupsReadyForUserRef,
    groupsRef,
    activeGroupIdRef,
    preserveLedgerErrorRef,
    preserveRecurringErrorRef,
    pendingScrollToRecurringRef: nav.pendingScrollToRecurringRef,
    pendingScrollToBackupsRef: nav.pendingScrollToBackupsRef,
    closeTransientModals,
    resetGroupViewState,
    setInviteToken,
    setActiveGroupId,
    setTab,
    applyLedgerRouteState: nav.applyLedgerRouteState,
    setSelectedExpenseId,
    setSelectedRefundId: nav.setSelectedRefundId,
    setSelectedCheckpointId: nav.setSelectedCheckpointId,
    setSelectedRecurringRuleId,
    setRecurringInitialEdit: nav.setRecurringInitialEdit,
    setExpenseBackLabel: nav.setExpenseBackLabel,
    setSettlementLabel: nav.setSettlementLabel,
    setSettlementBackLabel: nav.setSettlementBackLabel,
    setRecurringRuleTitle: nav.setRecurringRuleTitle,
    setRecurringBackLabel: nav.setRecurringBackLabel,
    setLedgerError,
    setRecurringError,
    setRecurringStatus,
    setSpendingError: secondaryData.setSpendingError,
    setImportDraftsError,
    applySpendingRoutePatch: spendingNav.applySpendingRoutePatch,
    bumpImportDrafts,
  });

  const handleSelectGroup = (groupId: string) => {
    if (groupId === activeGroupId) {
      if (selectedExpenseId) {
        setSelectedExpenseId(null);
        nav.setSelectedRefundId(null);
        nav.switchTab('ledger', { groupId });
      }
      return;
    }
    switchSeqRef.current += 1;
    resetGroupViewState();
    setActiveGroupId(groupId);
    nav.applyTabState('ledger');
    navigate({ kind: 'tab', groupId, tab: 'ledger' });
  };

  const handleSelectGroupInScanDialog = (groupId: string) => {
    if (groupId === activeGroupId) return;
    switchSeqRef.current += 1;
    resetGroupViewState({ preserveScanReceipt: true });
    setActiveGroupId(groupId);
    nav.applyTabState('ledger');
    navigate({ kind: 'tab', groupId, tab: 'ledger' });
  };

  const visibleDevUsers = useMemo(() => {
    if (auth.kind !== 'signed_in' || !auth.devAuthEnabled) return [];
    if (groupDetail && groupDetail.id === activeGroupId) {
      const ids = new Set(groupDetail.members.map((m) => m.id));
      const inGroup = auth.devUsers.filter((u) => ids.has(u.id));
      if (inGroup.length > 0) return inGroup;
    }
    return auth.devUsers;
  }, [auth, groupDetail, activeGroupId]);

  const syncedRecurringRules =
    secondaryData.recurringRulesState && secondaryData.recurringRulesState.groupId === activeGroupId
      ? secondaryData.recurringRulesState.rules
      : [];
  const syncedImportDrafts =
    importDraftsState &&
    importDraftsState.groupId === activeGroupId &&
    importDraftsState.userId === currentUserId
      ? importDraftsState.drafts
      : [];
  const activeGroupCurrency = normalizeCurrency(syncedLedger?.currency ?? syncedGroup?.currency);
  const hasFinancialHistory = Boolean(
    syncedLedger &&
    (syncedLedger.open_expenses.length > 0 ||
      syncedLedger.open_settlements.length > 0 ||
      syncedLedger.checkpoints.length > 0 ||
      syncedLedger.settled_count > 0 ||
      syncedRecurringRules.length > 0 ||
      syncedImportDrafts.length > 0),
  );

  const { applySpendingRoutePatch, buildSpendingRoute } = spendingNav;
  const { applyTabState } = nav;
  const handleOpenLedgerRangeInSpending = useCallback(
    (range: LedgerDateRange) => {
      const gid = activeGroupIdRef.current;
      if (!gid) return;
      if (range.kind === 'month') {
        const patch = {
          period: 'month' as const,
          month: range.month,
        };
        applySpendingRoutePatch(patch);
        applyTabState('spending');
        navigate(buildSpendingRoute(gid, patch));
      } else if (range.kind === 'year') {
        const patch = {
          period: 'year' as const,
          year: range.year,
        };
        applySpendingRoutePatch(patch);
        applyTabState('spending');
        navigate(buildSpendingRoute(gid, patch));
      }
    },
    [applySpendingRoutePatch, applyTabState, buildSpendingRoute, navigate],
  );

  // Cache the last viewed group's unfiltered ledger read-only for offline viewing.
  useEffect(() => {
    if (
      auth.kind !== 'signed_in' ||
      offlineSnapshotSavedAt ||
      !syncedGroup ||
      !syncedLedger ||
      nav.ledgerView !== 'grouped' ||
      nav.ledgerDateRange.kind !== 'all' ||
      ledgerData.searchQuery.trim() !== '' ||
      ledgerData.activeCategories.length > 0 ||
      ledgerData.excludedCategories.length > 0 ||
      ledgerData.activeTags.length > 0 ||
      ledgerData.excludedTags.length > 0 ||
      ledgerData.activeUntagged ||
      ledgerData.excludedUntagged
    ) {
      return;
    }
    saveOfflineSnapshot(auth.user, syncedGroup, syncedLedger);
  }, [
    auth,
    offlineSnapshotSavedAt,
    syncedGroup,
    syncedLedger,
    nav.ledgerView,
    nav.ledgerDateRange.kind,
    ledgerData.searchQuery,
    ledgerData.activeCategories,
    ledgerData.excludedCategories,
    ledgerData.activeTags,
    ledgerData.excludedTags,
    ledgerData.activeUntagged,
    ledgerData.excludedUntagged,
  ]);

  useEffect(() => {
    document.title = computeDocumentTitle({
      signedIn: auth.kind === 'signed_in',
      inviteToken,
      activeGroupId,
      groupName: syncedGroup?.name ?? groups.find((g) => g.id === activeGroupId)?.name ?? null,
      selectedExpenseId,
      selectedCheckpointId: nav.selectedCheckpointId,
      settlementLabel: nav.settlementLabel,
      selectedRecurringRuleId,
      recurringRuleTitle: nav.recurringRuleTitle,
      tab,
    });
  }, [
    auth.kind,
    inviteToken,
    activeGroupId,
    syncedGroup?.name,
    groups,
    selectedExpenseId,
    nav.selectedCheckpointId,
    selectedRecurringRuleId,
    nav.recurringRuleTitle,
    nav.settlementLabel,
    tab,
  ]);

  return {
    auth,
    setAuth,
    authError,
    inviteToken,
    setInviteToken,
    groups,
    setGroups,
    groupsError,
    activeGroupId,
    setActiveGroupId,
    activeGroupIdRef,
    groupDetail,
    setGroupDetail,
    groupsReadyForUser,
    setGroupsReadyForUser,
    ledgerError,
    tab,
    selectedExpenseId,
    setSelectedExpenseId,
    selectedRecurringRuleId,
    setSelectedRecurringRuleId,
    recurringError,
    recurringStatus,
    setRecurringStatus,
    importDraftsLoading,
    importDraftsError,
    bumpImportDrafts,
    offlineSnapshotSavedAt,
    offlineSnapshotSavedAtRef,
    offlineRetrying,
    setOfflineRetrying,
    isBrowserOnline,
    isBrowserOnlineRef,
    setBootstrapTick,
    mcpConfig,
    maintenance,
    setMaintenance,
    currentUserIdRef,
    switchSeqRef,
    navigate,
    dialogs,
    refreshTick,
    bumpRefresh,
    bumpMutationRefresh,
    setInlineEditActive,
    setBulkSelectionActive,
    pendingLiveUpdate,
    setPendingLiveUpdate,
    topOpenDialog,
    applyLiveRefreshNow,
    notificationBadges,
    offlineSync,
    localDrafts,
    venmoHandoff,
    spendingNav,
    shareIntake,
    secondaryData,
    nav,
    ledgerData,
    actions,
    maint,
    bootstrap,
    resetGroupViewState,
    handleSelectGroup,
    handleSelectGroupInScanDialog,
    handleOpenLedgerRangeInSpending,
    visibleDevUsers,
    syncedGroup,
    syncedLedger,
    syncedRecurringRules,
    syncedImportDrafts,
    activeGroupCurrency,
    hasFinancialHistory,
  };
}
