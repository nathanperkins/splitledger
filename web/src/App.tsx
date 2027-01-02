import { useState } from 'react';
import { loadOfflineQueue } from './lib/offlineQueue';
import {
  clearPendingRoute,
  readHistoryBackCheckpointId,
  readHistoryBackRuleId,
  readHistoryBackTo,
} from './lib/router';
import { OfflineSignOutConfirmDialog } from './components/ledger/PendingSyncSection';
import { MaintenanceAdminBanner, MaintenanceControlDialog } from './components/ui/MaintenanceMode';
import { AppDialogs } from './components/shell/AppDialogs';
import { AppMainContent } from './components/shell/AppMainContent';
import { AppTopBar, LiveRefreshPill } from './components/shell/AppShellChrome';
import { AppUpdatePill } from './components/shell/AppUpdatePill';
import {
  AuthLoadingScreen,
  InviteAcceptScreen,
  MaintenanceBlockedScreen,
  SignedOutScreen,
} from './components/shell/AuthScreens';
import { patchGroupMemberFromUser } from './components/shell/shellHelpers';
import { useAppShell } from './components/shell/useAppShell';
import { useAppUpdate } from './components/shell/useAppUpdate';

export function App() {
  const [saveNotice, setSaveNotice] = useState('');
  const appUpdate = useAppUpdate();
  const {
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
  } = useAppShell();
  const { setSharedReceiptFiles } = shareIntake;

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
  const activeGroupLocalDrafts = syncedGroup
    ? localDrafts.localDrafts.filter((item) => item.groupId === syncedGroup.id)
    : [];
  const signOutConfirmDialog = (
    <OfflineSignOutConfirmDialog
      open={bootstrap.signOutConfirmOpen}
      unsyncedCount={bootstrap.signOutUnsyncedCount}
      draftCount={bootstrap.signOutDraftCount}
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
          setGroups((prev) =>
            prev.some((g) => g.id === joinedGroup.id) ? prev : [...prev, joinedGroup],
          );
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
                : (groups[0]?.id ?? null)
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
    Boolean(activeGroupId) &&
    !selectedExpenseId &&
    !nav.selectedCheckpointId &&
    !selectedRecurringRuleId;

  const syncUserProfile = (updated: typeof user) => {
    setAuth((prev) =>
      prev.kind === 'signed_in'
        ? {
            ...prev,
            user: updated,
            devUsers: prev.devUsers.map((u) => (u.id === updated.id ? updated : u)),
          }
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
        unreadByGroup={notificationBadges.unreadByGroup}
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

      {saveNotice && (
        <div className="alert alert-warn flex-between" role="status">
          <span>{saveNotice}</span>
          <button type="button" className="btn btn-sm btn-ghost" onClick={() => setSaveNotice('')}>
            Dismiss
          </button>
        </div>
      )}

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
        unreadActivityCount={notificationBadges.unreadActivityCount}
        syncedGroup={syncedGroup}
        syncedLedger={syncedLedger}
        syncedRecurringRules={syncedRecurringRules}
        syncedImportDrafts={syncedImportDrafts}
        activeGroupCurrency={activeGroupCurrency}
        activeGroupQueuedItems={activeGroupQueuedItems}
        activeGroupLocalDrafts={activeGroupLocalDrafts}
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
        localDrafts={localDrafts}
        venmoHandoff={venmoHandoff}
        onOpenDateRangeInSpending={handleOpenLedgerRangeInSpending}
        onOpenNewGroup={() => dialogs.setNewGroupOpen(true)}
        onOpenAddExpense={() => {
          offlineSync.setEditingQueuedItem(null);
          localDrafts.setActiveExpenseDraft(null);
          dialogs.openNewExpense();
        }}
        onOpenScanReceipt={dialogs.openScanReceipt}
        onOpenSettleUp={() => {
          localDrafts.setActiveSettlementDraft(null);
          venmoHandoff.clearDialogHandoff();
          dialogs.setSettleUpOpen(true);
        }}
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
            {
              kind: 'expense',
              groupId: syncedGroup.id,
              expenseId: parentExpenseId,
              ...(refundId ? { refundId } : {}),
            },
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
        onBulkSelectionModeChange={setBulkSelectionActive}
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
        offlineSnapshotSavedAt={offlineSnapshotSavedAt}
        actions={actions}
        dialogs={dialogs}
        localDrafts={localDrafts}
        venmoHandoff={venmoHandoff}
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
          localDrafts.setActiveExpenseDraft(null);
        }}
        editingQueuedItem={offlineSync.editingQueuedItem}
        onExpenseCreated={(created, meta) => {
          setSaveNotice(meta?.warning ?? '');
          const wasDuplicate = dialogs.duplicateExpense !== null;
          const prevExpenseId = selectedExpenseId;
          dialogs.setAddExpenseOpen(false);
          dialogs.setDuplicateExpense(null);
          offlineSync.setEditingQueuedItem(null);
          localDrafts.setActiveExpenseDraft(null);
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
          if (
            mode === 'updated' &&
            isBrowserOnlineRef.current &&
            !offlineSnapshotSavedAtRef.current &&
            !offlineSync.offlineAuthPausedRef.current
          ) {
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

      <div className="floating-pills-stack">
        <AppUpdatePill
          visible={appUpdate.updateAvailable}
          isRefreshing={appUpdate.isRefreshing}
          aboveLiveRefresh={pendingLiveUpdate}
          topOpenDialog={topOpenDialog}
          onRefresh={appUpdate.applyUpdate}
          onDismiss={appUpdate.dismissUpdate}
        />
        <LiveRefreshPill
          visible={pendingLiveUpdate}
          topOpenDialog={topOpenDialog}
          onRefresh={applyLiveRefreshNow}
          onDismiss={() => setPendingLiveUpdate(false)}
        />
      </div>
    </div>
  );
}
