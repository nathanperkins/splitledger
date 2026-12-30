import type {
  ExpenseDetailDTO,
  GroupDetailDTO,
  ImportDraftSummaryDTO,
  LedgerResponse,
  RecurringRuleDTO,
  UserDTO,
} from '../../api/client';
import { ActivityView } from '../activity/ActivityView';
import { ItemDetailView } from '../expenses/ItemDetailView';
import { GroupSettingsView } from '../groups/GroupSettingsView';
import { ImportView } from '../imports/ImportView';
import { BalanceCard, defaultSplitRatioLabel } from '../ledger/BalanceCard';
import { LedgerFeed } from '../ledger/LedgerFeed';
import { PendingSyncSection } from '../ledger/PendingSyncSection';
import { SettlementDetailView } from '../ledger/SettlementDetailView';
import { RecurringDetailView } from '../recurring/RecurringDetailView';
import { RecurringView } from '../recurring/RecurringView';
import { SpendingView } from '../spending/SpendingView';
import { AppTabBar } from './AppShellChrome';
import type { ActiveTab } from './shellHelpers';
import type { useAppNavigation } from './useAppNavigation';
import type { useGroupActions } from './useGroupActions';
import type { useGroupSecondaryData } from './useGroupSecondaryData';
import type { useLedgerData } from './useLedgerData';
import type { useOfflineSync } from './useOfflineSync';
import type { useSpendingNavigation } from './useSpendingNavigation';

interface AppMainContentProps {
  activeGroupId: string | null;
  groupsError: string;
  groupsReadyForUser: string | null;
  currentUserId: string;
  user: UserDTO;
  isOffline: boolean;
  isBrowserOnline: boolean;
  offlineSnapshotSavedAt: string | null;
  uncachedTabsDisabled: boolean;
  tab: ActiveTab;
  tabBarVisible: boolean;
  syncedGroup: GroupDetailDTO | null;
  syncedLedger: LedgerResponse | null;
  syncedRecurringRules: RecurringRuleDTO[];
  syncedImportDrafts: ImportDraftSummaryDTO[];
  activeGroupCurrency: string;
  activeGroupQueuedItems: ReturnType<typeof useOfflineSync>['offlineQueue'];
  hasFinancialHistory: boolean;
  expenseDetailRefreshTick: number;
  refreshTick: number;
  ledgerError: string;
  importDraftsLoading: boolean;
  importDraftsError: string;
  recurringError: string;
  recurringStatus: string;
  onClearRecurringStatus: () => void;
  nav: ReturnType<typeof useAppNavigation>;
  ledgerData: ReturnType<typeof useLedgerData>;
  spendingNav: ReturnType<typeof useSpendingNavigation>;
  secondaryData: ReturnType<typeof useGroupSecondaryData>;
  actions: ReturnType<typeof useGroupActions>;
  offlineSync: ReturnType<typeof useOfflineSync>;
  onOpenNewGroup: () => void;
  onOpenAddExpense: () => void;
  onOpenScanReceipt: () => void;
  onOpenSettleUp: () => void;
  onOpenInvitePartner: () => void;
  onOpenAddMember: () => void;
  onDuplicateExpense: (expense: ExpenseDetailDTO) => void;
  onConvertedToRefund: (parentExpenseId: string, refundId?: string) => void;
  onGroupUpdated: (updated: GroupDetailDTO) => void;
  onBumpRefresh: () => void;
  onBumpMutationRefresh: () => void;
  onBumpImportDrafts: () => void;
  onInlineEditChange: (active: boolean) => void;
}

export function AppMainContent({
  activeGroupId,
  groupsError,
  groupsReadyForUser,
  currentUserId,
  user,
  isOffline,
  isBrowserOnline,
  offlineSnapshotSavedAt,
  uncachedTabsDisabled,
  tab,
  tabBarVisible,
  syncedGroup,
  syncedLedger,
  syncedRecurringRules,
  syncedImportDrafts,
  activeGroupCurrency,
  activeGroupQueuedItems,
  hasFinancialHistory,
  expenseDetailRefreshTick,
  refreshTick,
  ledgerError,
  importDraftsLoading,
  importDraftsError,
  recurringError,
  recurringStatus,
  onClearRecurringStatus,
  nav,
  ledgerData,
  spendingNav,
  secondaryData,
  actions,
  offlineSync,
  onOpenNewGroup,
  onOpenAddExpense,
  onOpenScanReceipt,
  onOpenSettleUp,
  onOpenInvitePartner,
  onOpenAddMember,
  onDuplicateExpense,
  onConvertedToRefund,
  onGroupUpdated,
  onBumpRefresh,
  onBumpMutationRefresh,
  onBumpImportDrafts,
  onInlineEditChange,
}: AppMainContentProps) {
  const { groupSuggestions, spending, spendingLoading, spendingError, recurringLoading } =
    secondaryData;
  const { knownTags, knownCategories } = ledgerData;

  return (
    <main className="stack-md">
      {!activeGroupId ? (
        groupsError ? null : groupsReadyForUser !== currentUserId ? (
          <div className="card">
            <p className="muted" style={{ margin: 0 }}>
              Loading groups…
            </p>
          </div>
        ) : (
          <section className="card stack-sm" style={{ textAlign: 'center', padding: '2rem 1rem' }}>
            <p className="muted" style={{ margin: 0 }}>
              You aren&apos;t in any groups yet. Create your first group to start tracking shared
              expenses.
            </p>
            <div>
              <button
                type="button"
                className="btn btn-primary"
                disabled={isOffline}
                title={isOffline ? 'Requires an internet connection' : undefined}
                onClick={onOpenNewGroup}
              >
                + Create Group
              </button>
            </div>
          </section>
        )
      ) : nav.selectedExpenseId && syncedGroup ? (
        <ItemDetailView
          key={`${syncedGroup.id}:${expenseDetailRefreshTick}`}
          groupId={syncedGroup.id}
          expenseId={nav.selectedExpenseId}
          focusRefundId={nav.selectedRefundId ?? undefined}
          groupCurrency={activeGroupCurrency}
          members={syncedGroup.members}
          groupCategories={syncedGroup.categories}
          groupCategoryIcons={syncedGroup.category_icons}
          groupDefaultSplitMode={syncedGroup.default_split_mode}
          groupDefaultSplitConfig={syncedGroup.default_split_config}
          groupDefaultSplitLabel={defaultSplitRatioLabel(syncedGroup)}
          suggestedTags={
            groupSuggestions?.groupId === syncedGroup.id ? groupSuggestions.tags : knownTags
          }
          suggestedMetadataKeys={
            groupSuggestions?.groupId === syncedGroup.id ? groupSuggestions.metadataKeys : []
          }
          recurringRules={syncedRecurringRules}
          currentUserId={user.id}
          currentUserName={user.name}
          backLabel={nav.expenseBackLabel}
          onBack={nav.handleBackFromExpense}
          onDuplicate={onDuplicateExpense}
          onOpenRecurring={(rid) =>
            nav.handleOpenRecurring(rid, {
              origin: 'expense',
              backExpenseId: nav.selectedExpenseId ?? undefined,
            })
          }
          onConvertedToRefund={onConvertedToRefund}
          onMutated={onBumpMutationRefresh}
          refreshTick={refreshTick}
          onEditingChange={onInlineEditChange}
          offline={isOffline}
        />
      ) : nav.selectedCheckpointId && syncedGroup ? (
        <SettlementDetailView
          key={`${syncedGroup.id}:${nav.selectedCheckpointId}`}
          groupId={syncedGroup.id}
          checkpointId={nav.selectedCheckpointId}
          groupCurrency={activeGroupCurrency}
          groupCategoryIcons={syncedGroup.category_icons}
          currentUserId={user.id}
          backLabel={nav.settlementBackLabel}
          onBack={nav.handleBackFromSettlement}
          onBackToLedger={nav.handleBackToLedgerFromSettlement}
          onNavigateCheckpoint={nav.handleNavigateSettlementCheckpoint}
          onOpenExpense={(expenseId) =>
            nav.handleOpenExpense(expenseId, 'settlement', nav.selectedCheckpointId ?? undefined)
          }
          onLoadedLabel={nav.setSettlementLabel}
        />
      ) : nav.selectedRecurringRuleId && syncedGroup ? (
        <RecurringDetailView
          key={`${syncedGroup.id}:${nav.selectedRecurringRuleId}`}
          groupId={syncedGroup.id}
          ruleId={nav.selectedRecurringRuleId}
          groupCurrency={activeGroupCurrency}
          members={syncedGroup.members}
          groupCategories={syncedGroup.categories}
          groupCategoryIcons={syncedGroup.category_icons}
          suggestedTags={
            groupSuggestions?.groupId === syncedGroup.id ? groupSuggestions.tags : knownTags
          }
          currentUserId={user.id}
          backLabel={nav.recurringBackLabel}
          initialEdit={nav.recurringInitialEdit}
          onInitialEditConsumed={() => nav.setRecurringInitialEdit(false)}
          onBack={nav.handleBackFromRecurring}
          onOpenExpense={(expenseId) =>
            nav.handleOpenExpense(
              expenseId,
              'recurring',
              undefined,
              nav.selectedRecurringRuleId ?? undefined,
            )
          }
          onConfirmRecurring={actions.handleConfirmRecurring}
          onSkipRecurring={actions.handleSkipRecurring}
          onStopRecurring={(rule) => actions.setStopConfirmTarget({ rule, source: 'recurring' })}
          busyRecurringIds={actions.busyRecurringIds}
          externalError={recurringError}
          externalStatus={recurringStatus}
          onClearExternalStatus={onClearRecurringStatus}
          onMutated={onBumpMutationRefresh}
          onLoadedTitle={nav.setRecurringRuleTitle}
          refreshTick={refreshTick}
          onEditingChange={onInlineEditChange}
          offline={isOffline}
        />
      ) : (
        <>
          {syncedGroup && syncedLedger && (
            <BalanceCard
              group={syncedGroup}
              ledger={syncedLedger}
              currentUserId={user.id}
              readOnlyOffline={isOffline}
              pendingSyncCount={activeGroupQueuedItems.length}
              onAddExpense={onOpenAddExpense}
              onScanReceipt={onOpenScanReceipt}
              onSettleUp={onOpenSettleUp}
            />
          )}

          <AppTabBar
            tab={tab}
            tabBarVisible={tabBarVisible}
            uncachedTabsDisabled={uncachedTabsDisabled}
            importDraftCount={syncedImportDrafts.length}
            pendingScrollToRecurringRef={nav.pendingScrollToRecurringRef}
            pendingScrollToBackupsRef={nav.pendingScrollToBackupsRef}
            onSwitchTab={(nextTab) => nav.switchTab(nextTab)}
          />

          {tab === 'ledger' ? (
            <div id="panel-ledger" role="tabpanel" aria-labelledby="tab-ledger">
              {syncedGroup && activeGroupQueuedItems.length > 0 && (
                <PendingSyncSection
                  items={activeGroupQueuedItems}
                  online={isBrowserOnline && !offlineSnapshotSavedAt}
                  syncing={offlineSync.offlineQueueSyncing}
                  onEdit={offlineSync.handleEditQueuedItem}
                  onRetryItem={offlineSync.handleRetryQueuedItem}
                  onRetryAll={() => offlineSync.handleRetryAllQueued(syncedGroup.id)}
                  onDiscard={offlineSync.handleDiscardQueuedItem}
                />
              )}
              {syncedGroup && syncedLedger ? (
                <LedgerFeed
                  groupId={syncedGroup.id}
                  groupCategoryIcons={syncedGroup.category_icons}
                  ledger={syncedLedger}
                  members={syncedGroup.members}
                  currentUserId={user.id}
                  searchQuery={ledgerData.searchQuery}
                  onSearchChange={ledgerData.setSearchQuery}
                  activeCategory={ledgerData.activeCategory}
                  onCategoryChange={ledgerData.setActiveCategory}
                  availableCategories={Array.from(
                    new Map(
                      [
                        ...syncedGroup.categories,
                        ...knownCategories,
                        ...(ledgerData.activeCategory !== 'all' ? [ledgerData.activeCategory] : []),
                      ].map((c) => [c.toLowerCase(), c]),
                    ).values(),
                  )}
                  activeTag={ledgerData.activeTag}
                  onTagChange={ledgerData.setActiveTag}
                  availableTags={knownTags}
                  availableMetadataKeys={
                    groupSuggestions?.groupId === syncedGroup.id
                      ? groupSuggestions.metadataKeys
                      : []
                  }
                  recurringRules={syncedRecurringRules}
                  onBulkEdited={onBumpMutationRefresh}
                  ledgerView={nav.ledgerView}
                  onChangeLedgerView={nav.handleChangeLedgerView}
                  chronologicalLoading={ledgerData.chronologicalLoading}
                  chronologicalLoadingMore={ledgerData.chronologicalLoadingMore}
                  chronologicalLoadMoreError={ledgerData.chronologicalLoadMoreError}
                  onLoadMoreChronological={ledgerData.handleLoadMoreChronological}
                  ledgerViewError={ledgerError}
                  onRetryLedger={onBumpRefresh}
                  showSettled={ledgerData.showSettled}
                  settledLoading={ledgerData.settledLoading}
                  settledLoadingMore={ledgerData.settledLoadingMore}
                  settledLoadMoreError={ledgerData.settledLoadMoreError}
                  onToggleSettled={() => ledgerData.setShowSettled((prev) => !prev)}
                  onLoadMoreSettled={ledgerData.handleLoadMoreSettled}
                  onOpenExpense={(id) => nav.handleOpenExpense(id, 'ledger')}
                  onOpenSettlement={(cpId) => nav.handleOpenSettlement(cpId, 'ledger')}
                  onToggleReaction={actions.handleToggleFeedReaction}
                  onConfirmRefund={actions.handleConfirmFeedRefund}
                  confirmingRefundIds={actions.confirmingRefundIds}
                  onOpenRecurring={(rid, opts) =>
                    nav.handleOpenRecurring(rid, { ...opts, origin: 'ledger' })
                  }
                  offline={isOffline}
                />
              ) : (
                <div className="card">
                  <p className="muted" style={{ margin: 0 }}>
                    Loading ledger…
                  </p>
                </div>
              )}
            </div>
          ) : tab === 'spending' ? (
            <div id="panel-spending" role="tabpanel" aria-labelledby="tab-spending">
              <SpendingView
                groupId={syncedGroup?.id ?? null}
                groupCurrency={activeGroupCurrency}
                groupCategoryIcons={syncedGroup?.category_icons}
                currentUserId={user.id}
                viewMode={spendingNav.spendingView}
                onChangeViewMode={spendingNav.handleChangeSpendingView}
                period={spendingNav.spendingPeriod}
                onChangePeriod={spendingNav.handleChangeSpendingPeriod}
                month={spendingNav.spendingMonth}
                onChangeMonth={spendingNav.handleChangeSpendingMonth}
                quarter={spendingNav.spendingQuarter}
                onChangeQuarter={spendingNav.handleChangeSpendingQuarter}
                year={spendingNav.spendingYear}
                onChangeYear={spendingNav.handleChangeSpendingYear}
                scope={spendingNav.spendingScope}
                onChangeScope={spendingNav.handleChangeSpendingScope}
                onDrillDownMonth={spendingNav.handleDrillDownSpendingMonth}
                onDrillDownYear={spendingNav.handleDrillDownSpendingYear}
                involvedOnly={spendingNav.spendingInvolvedOnly}
                onChangeInvolvedOnly={spendingNav.handleChangeSpendingInvolvedOnly}
                activeCategory={spendingNav.spendingCategory}
                activeTag={spendingNav.spendingTag}
                activeUntagged={spendingNav.spendingUntagged}
                onSelectCategory={spendingNav.handleSelectSpendingCategory}
                onSelectTag={spendingNav.handleSelectSpendingTag}
                onSelectUntagged={spendingNav.handleSelectSpendingUntagged}
                onAutoSelectTag={spendingNav.handleAutoSelectSpendingTag}
                onClearFilters={spendingNav.handleClearSpendingFilters}
                onOpenExpense={(id) => nav.handleOpenExpense(id, 'spending')}
                onOpenSettings={nav.handleOpenSettingsBackups}
                summary={
                  spending &&
                  spending.group_id === activeGroupId &&
                  (spending.period || 'month') === spendingNav.spendingPeriod &&
                  (spending.scope || 'group') === spendingNav.spendingScope &&
                  (spendingNav.spendingPeriod === 'all_time' ||
                    spending.month ===
                      (spendingNav.spendingPeriod === 'month'
                        ? spendingNav.spendingMonth
                        : spendingNav.spendingPeriod === 'quarter'
                          ? spendingNav.spendingQuarter
                          : spendingNav.spendingYear)) &&
                  Boolean(spending.involved_only) ===
                    (spendingNav.spendingScope === 'group'
                      ? spendingNav.spendingInvolvedOnly
                      : false)
                    ? spending
                    : null
                }
                loading={spendingLoading}
                error={spendingError}
                trendMonths={spendingNav.spendingTrendMonths}
                onChangeTrendMonths={spendingNav.setSpendingTrendMonths}
                refreshTick={refreshTick}
                offline={isOffline}
              />
            </div>
          ) : tab === 'activity' ? (
            <div id="panel-activity" role="tabpanel" aria-labelledby="tab-activity">
              <ActivityView
                key={`${activeGroupId ?? ''}:${user.id}`}
                groupId={activeGroupId ?? ''}
                refreshTick={refreshTick}
                groupCurrency={activeGroupCurrency}
                members={syncedGroup?.members ?? []}
                openSettlements={syncedLedger?.open_settlements ?? []}
                checkpoints={syncedLedger?.checkpoints ?? []}
                onRestore={actions.handleRestoreActivity}
                onOpenExpense={(id) => nav.handleOpenExpense(id, 'activity')}
                onOpenSettlement={(cpId) => nav.handleOpenSettlement(cpId, 'activity')}
                onViewLedger={() => nav.switchTab('ledger')}
                onViewRecurring={nav.handleViewRecurring}
                onOpenRecurring={(rid) => nav.handleOpenRecurring(rid, { origin: 'activity' })}
                offline={isOffline}
              />
            </div>
          ) : tab === 'import' ? (
            <div id="panel-import" role="tabpanel" aria-labelledby="tab-import">
              {syncedGroup ? (
                <ImportView
                  key={`${syncedGroup.id}:${user.id}`}
                  group={syncedGroup}
                  currentUserId={user.id}
                  drafts={syncedImportDrafts}
                  draftsLoading={importDraftsLoading}
                  draftsError={importDraftsError}
                  suggestedTags={
                    groupSuggestions?.groupId === syncedGroup.id ? groupSuggestions.tags : knownTags
                  }
                  suggestedMetadataKeys={
                    groupSuggestions?.groupId === syncedGroup.id
                      ? groupSuggestions.metadataKeys
                      : []
                  }
                  onDraftsChanged={onBumpImportDrafts}
                  onCommitted={onBumpMutationRefresh}
                  onViewLedger={() => nav.switchTab('ledger')}
                  offline={isOffline}
                />
              ) : (
                <div className="card">
                  <p className="muted" style={{ margin: 0 }}>
                    Loading group details…
                  </p>
                </div>
              )}
            </div>
          ) : tab === 'recurring' ? (
            <div id="panel-recurring" role="tabpanel" aria-labelledby="tab-recurring">
              {syncedGroup ? (
                <RecurringView
                  group={syncedGroup}
                  currentUserId={user.id}
                  suggestedTags={
                    groupSuggestions?.groupId === syncedGroup.id ? groupSuggestions.tags : knownTags
                  }
                  recurringRules={syncedRecurringRules}
                  recurringLoading={recurringLoading}
                  recurringError={recurringError}
                  onOpenRecurring={(rid, opts) =>
                    nav.handleOpenRecurring(rid, { ...opts, origin: 'recurring' })
                  }
                  onStopRecurring={(rule) =>
                    actions.setStopConfirmTarget({ rule, source: 'recurring' })
                  }
                  onRecurringCreated={onBumpMutationRefresh}
                  busyRecurringIds={actions.busyRecurringIds}
                  offline={isOffline}
                />
              ) : (
                <div className="card">
                  <p className="muted" style={{ margin: 0 }}>
                    Loading recurring bills…
                  </p>
                </div>
              )}
            </div>
          ) : (
            <div id="panel-settings" role="tabpanel" aria-labelledby="tab-settings">
              {syncedGroup ? (
                <GroupSettingsView
                  group={syncedGroup}
                  hasFinancialHistory={hasFinancialHistory}
                  recurringRules={syncedRecurringRules}
                  currentUserId={user.id}
                  onGroupUpdated={onGroupUpdated}
                  onOpenInvite={onOpenInvitePartner}
                  onOpenAddMember={onOpenAddMember}
                  offline={isOffline}
                />
              ) : (
                <div className="card">
                  <p className="muted" style={{ margin: 0 }}>
                    Loading group settings…
                  </p>
                </div>
              )}
            </div>
          )}
        </>
      )}
    </main>
  );
}
