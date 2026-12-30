import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type {
  GroupDetailDTO,
  GroupSummaryDTO,
  ImportDraftSummaryDTO,
  LedgerResponse,
  MaintenanceState,
} from './api/client';
import { normalizeCurrency } from './lib/money';
import { saveOfflineSnapshot } from './lib/offlineCache';
import { loadOfflineQueue } from './lib/offlineQueue';
import {
  clearPendingRoute,
  readHistoryBackCheckpointId,
  readHistoryBackRuleId,
  readHistoryBackTo,
  readHistoryDepth,
  type AppRoute,
} from './lib/router';
import { OfflineSignOutConfirmDialog } from './components/ledger/PendingSyncSection';
import {
  MaintenanceAdminBanner,
  MaintenanceControlDialog,
} from './components/ui/MaintenanceMode';
import { AppDialogs } from './components/shell/AppDialogs';
import { AppMainContent } from './components/shell/AppMainContent';
import { AppTopBar, LiveRefreshPill } from './components/shell/AppShellChrome';
import {
  AuthLoadingScreen,
  InviteAcceptScreen,
  MaintenanceBlockedScreen,
  SignedOutScreen,
} from './components/shell/AuthScreens';
import {
  computeDocumentTitle,
  patchGroupMemberFromUser,
  performNavigate,
  readInitialRoute,
  type ActiveTab,
  type AuthState,
  type NavigateOptions,
} from './components/shell/shellHelpers';
import { useAppNavigation } from './components/shell/useAppNavigation';
import { useGroupActions } from './components/shell/useGroupActions';
import { useGroupBootstrap } from './components/shell/useGroupBootstrap';
import { useGroupSecondaryData } from './components/shell/useGroupSecondaryData';
import { useLedgerData } from './components/shell/useLedgerData';
import { useLiveRefresh } from './components/shell/useLiveRefresh';
import { useMaintenanceMode } from './components/shell/useMaintenanceMode';
import { useOfflineSync } from './components/shell/useOfflineSync';
import { usePopStateSync } from './components/shell/usePopStateSync';
import { useShareIntake } from './components/shell/useShareIntake';
import { useShellDialogs } from './components/shell/useShellDialogs';
import { useSpendingNavigation } from './components/shell/useSpendingNavigation';

export function App() {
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
  const [tab, setTab] = useState<ActiveTab>(() => (initialRoute.kind === 'tab' ? initialRoute.tab : 'ledger'));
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
  const [mcpConfig, setMcpConfig] = useState<{ enabled: boolean; url: string }>({ enabled: false, url: '' });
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
  const navDepthRef = useRef<number>(typeof window !== 'undefined' ? readHistoryDepth(window.history.state) : 0);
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
    refreshTick, bumpRefresh, bumpMutationRefresh, setAuthLost, setInlineEditActive,
    pendingLiveUpdate, setPendingLiveUpdate, topOpenDialog, applyLiveRefreshNow,
    resetLiveRefreshForAuthChange,
  } = liveRefresh;

  const offlineSync = useOfflineSync({
    currentUserId, currentUserIdRef, maintenanceBlocksCurrentUser,
    offlineSnapshotSavedAt, offlineSnapshotSavedAtRef, isBrowserOnline, isBrowserOnlineRef,
    setIsBrowserOnline, setOfflineRetrying, setBootstrapTick, bumpRefresh,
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
    activeGroupAuthorized, activeGroupId, activeGroupIdRef, currentUserId,
    offlineSnapshotSavedAt, tab, selectedExpenseId, selectedRecurringRuleId,
    spendingView: spendingNav.spendingView, spendingPeriod: spendingNav.spendingPeriod,
    spendingMonth: spendingNav.spendingMonth, spendingQuarter: spendingNav.spendingQuarter,
    spendingYear: spendingNav.spendingYear, spendingScope: spendingNav.spendingScope,
    spendingTrendMonths: spendingNav.spendingTrendMonths,
    spendingInvolvedOnly: spendingNav.spendingInvolvedOnly,
    spendingCategory: spendingNav.spendingCategory, spendingTag: spendingNav.spendingTag,
    spendingUntagged: spendingNav.spendingUntagged, refreshTick, switchSeqRef,
    preserveRecurringErrorRef, setRecurringError, setRecurringStatus,
    setImportDraftsState, setImportDraftsLoading, setImportDraftsError, importRefreshTick,
  });
  const hasCurrentRecurring =
    secondaryData.recurringRulesState !== null &&
    secondaryData.recurringRulesState.groupId === activeGroupId;

  const nav = useAppNavigation({
    initialRoute, tab, setTab, tabRef, activeGroupId, activeGroupIdRef, navDepthRef, navigate,
    buildSpendingRoute: spendingNav.buildSpendingRoute,
    preserveLedgerErrorRef, preserveRecurringErrorRef,
    setLedgerError, setRecurringError, setRecurringStatus, setImportDraftsError,
    bumpImportDrafts, hasSyncedGroup, hasCurrentRecurring,
    recurringLoading: secondaryData.recurringLoading, recurringError,
    selectedExpenseId, setSelectedExpenseId, selectedRecurringRuleId, setSelectedRecurringRuleId,
  });

  const ledgerData = useLedgerData({
    activeGroupAuthorized, activeGroupId, currentUserId, offlineSnapshotSavedAt,
    setOfflineSnapshotSavedAt, setGroupDetail, ledger, setLedger, ledgerError, setLedgerError,
    ledgerView: nav.ledgerView, setLedgerView: nav.setLedgerView,
    preserveLedgerErrorRef, refreshTick,
  });

  const actions = useGroupActions({
    activeGroupId, activeGroupIdRef, switchSeqRef, tabRef,
    preserveLedgerErrorRef, preserveRecurringErrorRef,
    setLedger, setLedgerError, setRecurringError, setRecurringStatus, bumpMutationRefresh,
  });

  const { resetSpendingFilters } = spendingNav;
  const { resetDetailNavigationState } = nav;
  const { resetLedgerDataState } = ledgerData;
  const { resetSecondaryDataState } = secondaryData;
  const { resetGroupActionState, setStopConfirmTarget, setSkipConfirmTarget, setSkipConfirmError } = actions;
  const { setSharedReceiptFiles } = shareIntake;
  const { resetGroupDialogs, closeAllShellDialogs } = dialogs;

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
      if (!preserveScan) setSharedReceiptFiles(undefined);
      resetLedgerDataState();
      setPendingLiveUpdate(false);
      setInlineEditActive(false);
    },
    [
      resetDetailNavigationState, resetGroupActionState, resetGroupDialogs,
      resetLedgerDataState, resetSecondaryDataState, resetSpendingFilters,
      setInlineEditActive, setPendingLiveUpdate, setSharedReceiptFiles,
    ],
  );

  const setMaintenanceDialogOpenRef = useRef<(open: boolean) => void>(() => {});
  const closeAllShellDialogsForLogout = useCallback(() => {
    closeAllShellDialogs();
    setMaintenanceDialogOpenRef.current(false);
  }, [closeAllShellDialogs]);

  const handleBlockedNonAdmin = useCallback(() => {
    switchSeqRef.current += 1;
    closeAllShellDialogs();
    setStopConfirmTarget(null);
    setSkipConfirmTarget(null);
    setSkipConfirmError('');
    resetGroupViewState();
    setGroups([]);
    setGroupsError('');
    setActiveGroupId(null);
    setGroupsReadyForUser(null);
  }, [closeAllShellDialogs, resetGroupViewState, setSkipConfirmError, setSkipConfirmTarget, setStopConfirmTarget]);

  const maint = useMaintenanceMode({
    authLoading: auth.kind === 'loading', isCurrentUserAdmin, maintenance, setMaintenance,
    bumpRefresh, onBlockedNonAdmin: handleBlockedNonAdmin,
  });
  setMaintenanceDialogOpenRef.current = maint.setMaintenanceDialogOpen;
  const { setMaintenanceDialogOpen } = maint;

  const closeTransientModals = useCallback(() => {
    closeAllShellDialogs();
    setMaintenanceDialogOpen(false);
    setStopConfirmTarget(null);
    setSkipConfirmTarget(null);
    setSkipConfirmError('');
  }, [closeAllShellDialogs, setMaintenanceDialogOpen, setSkipConfirmError, setSkipConfirmTarget, setStopConfirmTarget]);

  const bootstrap = useGroupBootstrap({
    bootstrapTick, refreshTick, auth, setAuth, setAuthError, setAuthLost, setMcpConfig,
    setMaintenance, maintenanceBlocksCurrentUser, offlineSnapshotSavedAt,
    setOfflineSnapshotSavedAt, setOfflineRetrying,
    offlineAuthPausedRef: offlineSync.offlineAuthPausedRef,
    setOfflineQueue: offlineSync.setOfflineQueue,
    setEditingQueuedItem: offlineSync.setEditingQueuedItem,
    currentUserId, currentUserIdRef, activeGroupIdRef, groupsReadyForUser,
    setGroupsReadyForUser, setGroups, setGroupsError, setActiveGroupId, setGroupDetail,
    setLedger, setLedgerError, setImportDraftsState, setImportDraftsLoading, setImportDraftsError,
    setTab, setLedgerView: nav.setLedgerView, setSelectedExpenseId,
    setSelectedRefundId: nav.setSelectedRefundId,
    setSelectedCheckpointId: nav.setSelectedCheckpointId, setSelectedRecurringRuleId,
    setExpenseBackLabel: nav.setExpenseBackLabel, setSettlementLabel: nav.setSettlementLabel,
    setSettlementBackLabel: nav.setSettlementBackLabel,
    setRecurringRuleTitle: nav.setRecurringRuleTitle,
    setRecurringBackLabel: nav.setRecurringBackLabel, setInviteToken,
    switchSeqRef, navDepthRef, navigate, bumpRefresh, applyTabState: nav.applyTabState,
    applySpendingRoutePatch: spendingNav.applySpendingRoutePatch, resetGroupViewState,
    resetLiveRefreshForAuthChange, clearShareIntake: shareIntake.clearShareIntake,
    setSharedReceiptFiles, closeConnectedAppsDialog: dialogs.closeConnectedAppsDialog,
    closeAllShellDialogsForLogout, onUnauthorizedCloseAddExpense: dialogs.closeAddExpenseDialog,
  });

  usePopStateSync({
    navDepthRef, switchSeqRef, inviteTokenRef, currentUserIdRef, groupsReadyForUserRef,
    groupsRef, activeGroupIdRef, preserveLedgerErrorRef, preserveRecurringErrorRef,
    pendingScrollToRecurringRef: nav.pendingScrollToRecurringRef,
    pendingScrollToBackupsRef: nav.pendingScrollToBackupsRef, closeTransientModals,
    resetGroupViewState, setInviteToken, setActiveGroupId, setTab,
    setLedgerView: nav.setLedgerView, setSelectedExpenseId,
    setSelectedRefundId: nav.setSelectedRefundId,
    setSelectedCheckpointId: nav.setSelectedCheckpointId, setSelectedRecurringRuleId,
    setRecurringInitialEdit: nav.setRecurringInitialEdit,
    setExpenseBackLabel: nav.setExpenseBackLabel, setSettlementLabel: nav.setSettlementLabel,
    setSettlementBackLabel: nav.setSettlementBackLabel,
    setRecurringRuleTitle: nav.setRecurringRuleTitle,
    setRecurringBackLabel: nav.setRecurringBackLabel,
    setLedgerError, setRecurringError, setRecurringStatus,
    setSpendingError: secondaryData.setSpendingError, setImportDraftsError,
    applySpendingRoutePatch: spendingNav.applySpendingRoutePatch, bumpImportDrafts,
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
    importDraftsState && importDraftsState.groupId === activeGroupId && importDraftsState.userId === currentUserId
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

  // Cache the last viewed group's unfiltered ledger read-only for offline viewing.
  useEffect(() => {
    if (
      auth.kind !== 'signed_in' || offlineSnapshotSavedAt || !syncedGroup || !syncedLedger ||
      nav.ledgerView !== 'grouped' || ledgerData.searchQuery.trim() !== '' ||
      ledgerData.activeCategory !== 'all' || ledgerData.activeTag !== 'all'
    ) {
      return;
    }
    saveOfflineSnapshot(auth.user, syncedGroup, syncedLedger);
  }, [auth, offlineSnapshotSavedAt, syncedGroup, syncedLedger, nav.ledgerView, ledgerData.searchQuery, ledgerData.activeCategory, ledgerData.activeTag]);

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
  }, [auth.kind, inviteToken, activeGroupId, syncedGroup?.name, groups, selectedExpenseId, nav.selectedCheckpointId, selectedRecurringRuleId, nav.recurringRuleTitle, nav.settlementLabel, tab]);

  if (auth.kind === 'loading') {
    return <AuthLoadingScreen />;
  }

  if (auth.kind === 'signed_out') {
    return (
      <SignedOutScreen
        authError={authError}
        devAuthEnabled={auth.devAuthEnabled}
        devUsers={auth.devUsers}
        inviteToken={inviteToken}
        maintenance={maintenance}
        maintenanceChecking={maint.maintenanceChecking}
        maintenanceFeedback={maint.maintenanceFeedback}
        shareIntakeBanner={shareIntake.shareIntakeBanner}
        onDevSwitch={(userId) => void bootstrap.handleDevSwitch(userId)}
        onCheckMaintenance={() => void maint.handleCheckMaintenance()}
        onDismissShareBanner={() => shareIntake.setShareIntakeBanner('')}
      />
    );
  }

  const user = auth.user;
  const activeGroupQueuedItems = syncedGroup
    ? offlineSync.offlineQueue.filter((item) => item.groupId === syncedGroup.id)
    : [];
  const signOutConfirmDialog = (
    <OfflineSignOutConfirmDialog
      open={bootstrap.signOutConfirmOpen}
      unsyncedCount={bootstrap.signOutUnsyncedCount}
      busy={bootstrap.signOutBusy}
      error={authError}
      onCancel={() => {
        if (!bootstrap.signOutBusy) bootstrap.setSignOutConfirmOpen(false);
      }}
      onKeepAndSignOut={() => void bootstrap.performLogout({ discardQueue: false })}
      onDiscardAndSignOut={() => void bootstrap.performLogout({ discardQueue: true })}
    />
  );

  if (maintenance?.enabled && !user.is_admin) {
    return (
      <MaintenanceBlockedScreen
        maintenance={maintenance}
        userName={user.name}
        checking={maint.maintenanceChecking}
        checkFeedback={maint.maintenanceFeedback}
        authError={authError}
        onCheckAgain={() => void maint.handleCheckMaintenance()}
        onLogout={() => void bootstrap.handleLogout()}
        signOutConfirmDialog={signOutConfirmDialog}
      />
    );
  }

  const renderAdminMaintenanceBanner = (isStatic = false) =>
    maintenance?.enabled && user.is_admin ? (
      <MaintenanceAdminBanner
        maintenance={maintenance}
        busy={maint.maintenanceActionBusy}
        error={maint.maintenanceActionError}
        isStatic={isStatic}
        onEdit={() => {
          maint.setMaintenanceActionError('');
          maint.setMaintenanceDialogOpen(true);
        }}
        onTurnOff={() => void maint.handleTurnOffMaintenance()}
      />
    ) : null;

  const adminMaintenanceDialog = user.is_admin ? (
    <MaintenanceControlDialog
      open={maint.maintenanceDialogOpen}
      maintenance={maintenance}
      onClose={() => maint.setMaintenanceDialogOpen(false)}
      onUpdated={(next) => {
        setMaintenance(next);
        maint.setMaintenanceActionError('');
        maint.setMaintenanceDialogOpen(false);
        if (!next.enabled) bumpMutationRefresh();
      }}
    />
  ) : null;

  if (inviteToken) {
    return (
      <InviteAcceptScreen
        token={inviteToken}
        userName={user.name}
        adminMaintenanceBanner={renderAdminMaintenanceBanner(true)}
        adminMaintenanceDialog={adminMaintenanceDialog}
        signOutConfirmDialog={signOutConfirmDialog}
        onJoined={(joinedGroup) => {
          clearPendingRoute();
          switchSeqRef.current += 1;
          resetGroupViewState();
          setGroupDetail(joinedGroup);
          setGroups((prev) => (prev.some((g) => g.id === joinedGroup.id) ? prev : [...prev, joinedGroup]));
          setActiveGroupId(joinedGroup.id);
          setGroupsReadyForUser(user.id);
          setInviteToken(null);
          nav.applyTabState('ledger');
          navigate({ kind: 'tab', groupId: joinedGroup.id, tab: 'ledger' }, { replace: true });
          bumpMutationRefresh();
        }}
        onGoHome={() => {
          clearPendingRoute();
          setInviteToken(null);
          setSelectedExpenseId(null);
          nav.setSelectedRefundId(null);
          const targetId =
            groupsReadyForUser === user.id && groups.length > 0
              ? activeGroupId && groups.some((g) => g.id === activeGroupId)
                ? activeGroupId
                : groups[0].id
              : null;
          if (targetId) {
            if (activeGroupId !== targetId) {
              switchSeqRef.current += 1;
              resetGroupViewState();
            }
            setActiveGroupId(targetId);
            nav.applyTabState('ledger');
            navigate({ kind: 'tab', groupId: targetId, tab: 'ledger' }, { replace: true });
          } else {
            nav.applyTabState('ledger');
            navigate({ kind: 'root' }, { replace: true });
          }
        }}
        onLogout={() => void bootstrap.handleLogout()}
      />
    );
  }

  const isOffline = Boolean(offlineSnapshotSavedAt) || !isBrowserOnline;
  const uncachedTabsDisabled = Boolean(offlineSnapshotSavedAt);
  const tabBarVisible =
    Boolean(activeGroupId) && !selectedExpenseId && !nav.selectedCheckpointId && !selectedRecurringRuleId;

  const syncUserProfile = (updated: typeof user) => {
    setAuth((prev) =>
      prev.kind === 'signed_in'
        ? { ...prev, user: updated, devUsers: prev.devUsers.map((u) => (u.id === updated.id ? updated : u)) }
        : prev,
    );
    setGroupDetail((prev) => patchGroupMemberFromUser(prev, updated));
  };

  return (
    <div className="app-container">
      <AppTopBar
        adminMaintenanceBanner={renderAdminMaintenanceBanner(false)}
        menuOpen={dialogs.menuOpen}
        onToggleMenu={dialogs.toggleMenu}
        onCloseMenu={dialogs.closeMenu}
        groups={groups}
        activeGroupId={activeGroupId}
        onSelectGroup={handleSelectGroup}
        onNewGroup={() => dialogs.setNewGroupOpen(true)}
        devUsers={visibleDevUsers}
        user={user}
        onDevSwitch={(userId) => void bootstrap.handleDevSwitch(userId)}
        onOpenProfile={() => dialogs.setProfileOpen(true)}
        mcpEnabled={mcpConfig.enabled}
        onOpenConnectedApps={() => dialogs.setConnectedAppsOpen(true)}
        onLogout={() => void bootstrap.handleLogout()}
        isOffline={isOffline}
        offlineSnapshotSavedAt={offlineSnapshotSavedAt}
        isBrowserOnline={isBrowserOnline}
        offlineRetrying={offlineRetrying}
        onRetryOffline={() => {
          setOfflineRetrying(true);
          setBootstrapTick((t) => t + 1);
        }}
        shareIntakeBanner={shareIntake.shareIntakeBanner}
        onDismissShareBanner={() => shareIntake.setShareIntakeBanner('')}
        authError={authError}
        groupsError={groupsError}
        ledgerError={ledgerError}
        showLedgerError={tab === 'ledger' && !selectedExpenseId}
      />

      <AppMainContent
        activeGroupId={activeGroupId}
        groupsError={groupsError}
        groupsReadyForUser={groupsReadyForUser}
        currentUserId={user.id}
        user={user}
        isOffline={isOffline}
        isBrowserOnline={isBrowserOnline}
        offlineSnapshotSavedAt={offlineSnapshotSavedAt}
        uncachedTabsDisabled={uncachedTabsDisabled}
        tab={tab}
        tabBarVisible={tabBarVisible}
        syncedGroup={syncedGroup}
        syncedLedger={syncedLedger}
        syncedRecurringRules={syncedRecurringRules}
        syncedImportDrafts={syncedImportDrafts}
        activeGroupCurrency={activeGroupCurrency}
        activeGroupQueuedItems={activeGroupQueuedItems}
        hasFinancialHistory={hasFinancialHistory}
        expenseDetailRefreshTick={dialogs.expenseDetailRefreshTick}
        refreshTick={refreshTick}
        ledgerError={ledgerError}
        importDraftsLoading={importDraftsLoading}
        importDraftsError={importDraftsError}
        recurringError={recurringError}
        recurringStatus={recurringStatus}
        onClearRecurringStatus={() => setRecurringStatus('')}
        nav={nav}
        ledgerData={ledgerData}
        spendingNav={spendingNav}
        secondaryData={secondaryData}
        actions={actions}
        offlineSync={offlineSync}
        onOpenNewGroup={() => dialogs.setNewGroupOpen(true)}
        onOpenAddExpense={() => {
          offlineSync.setEditingQueuedItem(null);
          dialogs.openNewExpense();
        }}
        onOpenScanReceipt={dialogs.openScanReceipt}
        onOpenSettleUp={() => dialogs.setSettleUpOpen(true)}
        onOpenInvitePartner={() => dialogs.setInvitePartnerOpen(true)}
        onOpenAddMember={() => dialogs.setAddMemberOpen(true)}
        onDuplicateExpense={dialogs.openDuplicateExpense}
        onConvertedToRefund={(parentExpenseId, refundId) => {
          if (!syncedGroup) return;
          setSelectedExpenseId(parentExpenseId);
          nav.setSelectedRefundId(refundId ?? null);
          nav.setSelectedCheckpointId(null);
          setSelectedRecurringRuleId(null);
          nav.setRecurringInitialEdit(false);
          nav.setExpenseBackLabel('Back to Ledger');
          navigate(
            { kind: 'expense', groupId: syncedGroup.id, expenseId: parentExpenseId, ...(refundId ? { refundId } : {}) },
            { backTo: 'ledger', replace: true },
          );
        }}
        onGroupUpdated={(updated) => {
          setGroups((prev) => prev.map((g) => (g.id === updated.id ? updated : g)));
          if (activeGroupIdRef.current === updated.id) {
            setGroupDetail(updated);
            bumpMutationRefresh();
          }
        }}
        onBumpRefresh={bumpRefresh}
        onBumpMutationRefresh={bumpMutationRefresh}
        onBumpImportDrafts={bumpImportDrafts}
        onInlineEditChange={setInlineEditActive}
      />

      <AppDialogs
        user={user}
        groups={groups}
        activeGroupId={activeGroupId}
        groupDetail={groupDetail}
        syncedGroup={syncedGroup}
        syncedLedger={syncedLedger}
        activeGroupCurrency={activeGroupCurrency}
        groupSuggestions={secondaryData.groupSuggestions}
        knownTags={ledgerData.knownTags}
        isOffline={isOffline}
        actions={actions}
        dialogs={dialogs}
        onCloseScanReceipt={() => {
          dialogs.setScanReceiptOpen(false);
          setSharedReceiptFiles(undefined);
        }}
        onSelectGroupInScanDialog={handleSelectGroupInScanDialog}
        sharedReceiptFiles={shareIntake.sharedReceiptFiles}
        onReceiptCreated={(opts) => {
          if (!opts?.keepOpen) {
            dialogs.setScanReceiptOpen(false);
            setSharedReceiptFiles(undefined);
          }
          bumpMutationRefresh();
        }}
        onCloseAddExpense={() => {
          dialogs.setAddExpenseOpen(false);
          dialogs.setDuplicateExpense(null);
          offlineSync.setEditingQueuedItem(null);
        }}
        editingQueuedItem={offlineSync.editingQueuedItem}
        onExpenseCreated={(created) => {
          const wasDuplicate = dialogs.duplicateExpense !== null;
          const prevExpenseId = selectedExpenseId;
          dialogs.setAddExpenseOpen(false);
          dialogs.setDuplicateExpense(null);
          offlineSync.setEditingQueuedItem(null);
          bumpMutationRefresh();
          if (wasDuplicate && activeGroupIdRef.current) {
            const gid = activeGroupIdRef.current;
            setSelectedExpenseId(created.id);
            nav.setSelectedRefundId(null);
            nav.setSelectedCheckpointId(null);
            setSelectedRecurringRuleId(null);
            nav.setRecurringInitialEdit(false);
            if (created.id === prevExpenseId) dialogs.bumpExpenseDetailRefresh();
            navigate(
              { kind: 'expense', groupId: gid, expenseId: created.id },
              {
                replace: true,
                backTo: readHistoryBackTo(window.history.state),
                backCheckpointId: readHistoryBackCheckpointId(window.history.state),
                backRuleId: readHistoryBackRuleId(window.history.state),
              },
            );
          }
        }}
        onExpenseQueued={(item, mode) => {
          dialogs.setAddExpenseOpen(false);
          dialogs.setDuplicateExpense(null);
          offlineSync.setEditingQueuedItem(null);
          const uid = currentUserIdRef.current;
          if (uid) offlineSync.setOfflineQueue(loadOfflineQueue(uid));
          if (mode === 'updated' && isBrowserOnlineRef.current && !offlineSnapshotSavedAtRef.current && !offlineSync.offlineAuthPausedRef.current) {
            void offlineSync.runOfflineQueueFlush({ onlyIds: [item.id], retryFailed: true });
          }
        }}
        onSettled={() => {
          dialogs.setSettleUpOpen(false);
          bumpMutationRefresh();
        }}
        onMemberAdded={(updated) => {
          setGroupDetail(updated);
          setGroups((prev) => prev.map((g) => (g.id === updated.id ? updated : g)));
          dialogs.setAddMemberOpen(false);
          bumpMutationRefresh();
        }}
        onGroupCreated={(created) => {
          dialogs.setNewGroupOpen(false);
          switchSeqRef.current += 1;
          resetGroupViewState();
          setGroupDetail(created);
          setGroups((prev) => (prev.some((g) => g.id === created.id) ? prev : [...prev, created]));
          setActiveGroupId(created.id);
          nav.applyTabState('ledger');
          navigate({ kind: 'tab', groupId: created.id, tab: 'ledger' });
          bumpMutationRefresh();
        }}
        onUserSynced={syncUserProfile}
        onUserUpdated={(updated) => {
          syncUserProfile(updated);
          dialogs.setProfileOpen(false);
          bumpMutationRefresh();
        }}
        onLogout={bootstrap.handleLogout}
        maintenance={maintenance}
        onOpenMaintenanceFromProfile={() => {
          dialogs.setProfileOpen(false);
          maint.setMaintenanceActionError('');
          maint.setMaintenanceDialogOpen(true);
        }}
        mcpConfig={mcpConfig}
        adminMaintenanceDialog={adminMaintenanceDialog}
        signOutConfirmDialog={signOutConfirmDialog}
      />

      <LiveRefreshPill
        visible={pendingLiveUpdate}
        topOpenDialog={topOpenDialog}
        onRefresh={applyLiveRefreshNow}
        onDismiss={() => setPendingLiveUpdate(false)}
      />
    </div>
  );
}
