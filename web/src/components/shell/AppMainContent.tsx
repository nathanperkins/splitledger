import { useCallback, useEffect, useMemo } from 'react';
import type {
  ExpenseDetailDTO,
  GroupDetailDTO,
  ImportDraftSummaryDTO,
  LedgerResponse,
  RecurringRuleDTO,
  UserDTO,
} from '../../api/client';
import { todayPlainDate } from '../../lib/dates';
import type { LedgerDateRange } from '../../lib/ledgerDateRange';
import { buildRollingPeriodKey } from '../../lib/spending';
import { resolveTextSuggestions } from '../../lib/textSuggestions';
import { BalanceCard, defaultSplitRatioLabel } from '../ledger/BalanceCard';
import { LedgerFeed } from '../ledger/LedgerFeed';
import { LocalDraftsSection } from '../ledger/LocalDraftsSection';
import { PendingSyncSection } from '../ledger/PendingSyncSection';
import { findPairBalanceMinor } from '../ledger/settlementDraftHelpers';
import { VenmoReturnBanner } from '../ledger/VenmoReturnBanner';
import { createLazyModule, LazyBoundary } from '../ui/LazyBoundary';
import { AppTabBar } from './AppShellChrome';
import type { ActiveTab } from './shellHelpers';
import type { useAppNavigation } from './useAppNavigation';
import type { useGroupActions } from './useGroupActions';
import type { useGroupSecondaryData } from './useGroupSecondaryData';
import type { useLedgerData } from './useLedgerData';
import type { useLocalDrafts } from './useLocalDrafts';
import type { useOfflineSync } from './useOfflineSync';
import type { useSpendingNavigation } from './useSpendingNavigation';
import type { useVenmoHandoff } from './useVenmoHandoff';

const itemDetailViewLazy = createLazyModule(() =>
  import('../expenses/ItemDetailView').then((m) => ({ default: m.ItemDetailView })),
);
const settlementDetailViewLazy = createLazyModule(() =>
  import('../ledger/SettlementDetailView').then((m) => ({ default: m.SettlementDetailView })),
);
const recurringDetailViewLazy = createLazyModule(() =>
  import('../recurring/RecurringDetailView').then((m) => ({ default: m.RecurringDetailView })),
);
const spendingViewLazy = createLazyModule(() =>
  import('../spending/SpendingView').then((m) => ({ default: m.SpendingView })),
);
const activityViewLazy = createLazyModule(() =>
  import('../activity/ActivityView').then((m) => ({ default: m.ActivityView })),
);
const importViewLazy = createLazyModule(() =>
  import('../imports/ImportView').then((m) => ({ default: m.ImportView })),
);
const recurringViewLazy = createLazyModule(() =>
  import('../recurring/RecurringView').then((m) => ({ default: m.RecurringView })),
);
const groupSettingsViewLazy = createLazyModule(() =>
  import('../groups/GroupSettingsView').then((m) => ({ default: m.GroupSettingsView })),
);

const ItemDetailView = itemDetailViewLazy.Component;
const SettlementDetailView = settlementDetailViewLazy.Component;
const RecurringDetailView = recurringDetailViewLazy.Component;
const SpendingView = spendingViewLazy.Component;
const ActivityView = activityViewLazy.Component;
const ImportView = importViewLazy.Component;
const RecurringView = recurringViewLazy.Component;
const GroupSettingsView = groupSettingsViewLazy.Component;

function SuspenseMountedTrigger({ onMount }: { onMount: () => (() => void) | void }) {
  useEffect(() => onMount(), [onMount]);
  return null;
}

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
  unreadActivityCount?: number;
  syncedGroup: GroupDetailDTO | null;
  syncedLedger: LedgerResponse | null;
  syncedRecurringRules: RecurringRuleDTO[];
  syncedImportDrafts: ImportDraftSummaryDTO[];
  activeGroupCurrency: string;
  activeGroupQueuedItems: ReturnType<typeof useOfflineSync>['offlineQueue'];
  activeGroupLocalDrafts: ReturnType<typeof useLocalDrafts>['localDrafts'];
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
  localDrafts: ReturnType<typeof useLocalDrafts>;
  venmoHandoff: ReturnType<typeof useVenmoHandoff>;
  onOpenNewGroup: () => void;
  onOpenAddExpense: () => void;
  onOpenScanReceipt: () => void;
  onOpenSettleUp: () => void;
  onOpenInvitePartner: () => void;
  onOpenAddMember: () => void;
  onOpenDateRangeInSpending: (range: LedgerDateRange) => void;
  onDuplicateExpense: (expense: ExpenseDetailDTO) => void;
  onConvertedToRefund: (parentExpenseId: string, refundId?: string) => void;
  onGroupUpdated: (updated: GroupDetailDTO) => void;
  onBumpRefresh: () => void;
  onBumpMutationRefresh: () => void;
  onBumpImportDrafts: () => void;
  onInlineEditChange: (active: boolean) => void;
  onBulkSelectionModeChange: (active: boolean) => void;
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
  unreadActivityCount = 0,
  syncedGroup,
  syncedLedger,
  syncedRecurringRules,
  syncedImportDrafts,
  activeGroupCurrency,
  activeGroupQueuedItems,
  activeGroupLocalDrafts,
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
  localDrafts,
  venmoHandoff,
  onOpenNewGroup,
  onOpenAddExpense,
  onOpenScanReceipt,
  onOpenSettleUp,
  onOpenInvitePartner,
  onOpenAddMember,
  onOpenDateRangeInSpending,
  onDuplicateExpense,
  onConvertedToRefund,
  onGroupUpdated,
  onBumpRefresh,
  onBumpMutationRefresh,
  onBumpImportDrafts,
  onInlineEditChange,
  onBulkSelectionModeChange,
}: AppMainContentProps) {
  const { groupSuggestions, spending, spendingLoading, spendingError, recurringLoading } =
    secondaryData;
  const { knownTags, knownCategories, setShowSettled } = ledgerData;
  const hasSyncedGroup = Boolean(syncedGroup);
  const handleEnsureSettledVisible = useCallback(() => {
    setShowSettled(true);
  }, [setShowSettled]);

  const textSuggestions = useMemo(
    () => resolveTextSuggestions(syncedGroup?.id, groupSuggestions, syncedLedger),
    [syncedGroup?.id, groupSuggestions, syncedLedger],
  );

  // Warm ItemDetailView and AddRefundDialog chunks while online so drafting works offline.
  useEffect(() => {
    if (!hasSyncedGroup || isOffline) {
      return;
    }
    const prefetch = () => {
      itemDetailViewLazy.prefetch();
    };
    if (typeof window.requestIdleCallback === 'function') {
      const id = window.requestIdleCallback(prefetch, { timeout: 3500 });
      return () => window.cancelIdleCallback(id);
    }
    const timer = window.setTimeout(prefetch, 1800);
    return () => window.clearTimeout(timer);
  }, [hasSyncedGroup, isOffline]);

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
        <LazyBoundary
          key={`expense:${nav.selectedExpenseId}`}
          loadingLabel="Loading expense details…"
          errorLabel="expense details"
          onReset={itemDetailViewLazy.reset}
          onBack={nav.handleBackFromExpense}
          backLabel={nav.expenseBackLabel}
        >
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
            textSuggestions={textSuggestions}
            recurringRules={syncedRecurringRules}
            currentUserId={user.id}
            currentUserName={user.name}
            backLabel={nav.expenseBackLabel}
            onBack={() => {
              localDrafts.setActiveEditReview(null);
              nav.handleBackFromExpense();
            }}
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
            cachedLedger={syncedLedger}
            reviewingEditDraft={localDrafts.activeEditReview}
            onClearReviewingEditDraft={() => localDrafts.setActiveEditReview(null)}
            onSaveRefundDraft={localDrafts.handleSaveDraft}
            onSaveEditDraft={localDrafts.handleSaveDraft}
            onSaveDeleteDraft={localDrafts.handleSaveDraft}
            onDraftPosted={localDrafts.handleDraftPosted}
          />
        </LazyBoundary>
      ) : nav.selectedCheckpointId && syncedGroup ? (
        <LazyBoundary
          key={`settlement:${nav.selectedCheckpointId}`}
          loadingLabel="Loading settlement details…"
          errorLabel="settlement details"
          onReset={settlementDetailViewLazy.reset}
          onBack={nav.handleBackFromSettlement}
          backLabel={nav.settlementBackLabel}
        >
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
        </LazyBoundary>
      ) : nav.selectedRecurringRuleId && syncedGroup ? (
        <LazyBoundary
          key={`recurring:${nav.selectedRecurringRuleId}`}
          loadingLabel="Loading recurring bill…"
          errorLabel="recurring bill details"
          onReset={recurringDetailViewLazy.reset}
          onBack={nav.handleBackFromRecurring}
          backLabel={nav.recurringBackLabel}
        >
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
            onResumeRecurring={actions.handleResumeRecurring}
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
        </LazyBoundary>
      ) : (
        <>
          {syncedGroup && syncedLedger && (
            <BalanceCard
              group={syncedGroup}
              ledger={syncedLedger}
              currentUserId={user.id}
              readOnlyOffline={isOffline}
              pendingSyncCount={activeGroupQueuedItems.length}
              localDraftCount={activeGroupLocalDrafts.length}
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
            unreadActivityCount={unreadActivityCount}
            pendingScrollToRecurringRef={nav.pendingScrollToRecurringRef}
            pendingScrollToBackupsRef={nav.pendingScrollToBackupsRef}
            onSwitchTab={(nextTab) => nav.switchTab(nextTab)}
          />

          {tab === 'ledger' ? (
            <div id="panel-ledger" role="tabpanel" aria-labelledby="tab-ledger">
              {!isOffline &&
                activeGroupCurrency === 'USD' &&
                syncedGroup &&
                syncedLedger &&
                venmoHandoff.pendingHandoff &&
                venmoHandoff.pendingHandoff.fromUserId === user.id && (
                  <VenmoReturnBanner
                    handoff={venmoHandoff.pendingHandoff}
                    livePairBalanceMinor={findPairBalanceMinor(
                      syncedLedger,
                      venmoHandoff.pendingHandoff.fromUserId,
                      venmoHandoff.pendingHandoff.toUserId,
                    )}
                    settling={venmoHandoff.settling}
                    error={venmoHandoff.settleError}
                    onOneTapSettle={() => void venmoHandoff.handleOneTapSettle()}
                    onEditDetails={venmoHandoff.openEditHandoff}
                    onDismiss={venmoHandoff.dismissHandoff}
                  />
                )}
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
              {syncedGroup && activeGroupLocalDrafts.length > 0 && (
                <LocalDraftsSection
                  items={activeGroupLocalDrafts}
                  online={isBrowserOnline && !offlineSnapshotSavedAt}
                  reviewingId={localDrafts.reviewingDraftId}
                  reviewErrors={localDrafts.reviewErrors}
                  onReview={(item) => void localDrafts.handleReviewDraft(item)}
                  onDiscard={(item) => localDrafts.handleDiscardDraft(item.id)}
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
                  activeCategories={ledgerData.activeCategories}
                  excludedCategories={ledgerData.excludedCategories}
                  onChangeCategories={ledgerData.setActiveCategories}
                  onUpdateCategoryFilters={ledgerData.updateCategoryFilters}
                  availableCategories={Array.from(
                    new Map(
                      [
                        ...syncedGroup.categories,
                        ...knownCategories,
                        ...ledgerData.activeCategories,
                        ...ledgerData.excludedCategories,
                      ].map((c) => [c.toLowerCase(), c]),
                    ).values(),
                  )}
                  activeTags={ledgerData.activeTags}
                  excludedTags={ledgerData.excludedTags}
                  onChangeTags={ledgerData.setActiveTags}
                  activeUntagged={ledgerData.activeUntagged}
                  excludedUntagged={ledgerData.excludedUntagged}
                  onChangeUntagged={ledgerData.setActiveUntagged}
                  onUpdateTagFilters={ledgerData.updateTagFilters}
                  hasUntaggedItems={ledgerData.hasUntaggedItems}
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
                  dateRange={nav.ledgerDateRange}
                  onChangeDateRange={nav.handleChangeLedgerDateRange}
                  onOpenDateRangeInSpending={onOpenDateRangeInSpending}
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
                  onSelectionModeChange={onBulkSelectionModeChange}
                  onEnsureSettledVisible={handleEnsureSettledVisible}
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
              <LazyBoundary
                key="tab:spending"
                loadingLabel="Loading spending analytics…"
                errorLabel="spending analytics"
                onReset={spendingViewLazy.reset}
              >
                <SpendingView
                  groupId={syncedGroup?.id ?? null}
                  groupCurrency={activeGroupCurrency}
                  groupCategoryIcons={syncedGroup?.category_icons}
                  currentUserId={user.id}
                  period={spendingNav.spendingPeriod}
                  onChangePeriod={spendingNav.handleChangeSpendingPeriod}
                  month={spendingNav.spendingMonth}
                  onChangeMonth={spendingNav.handleChangeSpendingMonth}
                  quarter={spendingNav.spendingQuarter}
                  onChangeQuarter={spendingNav.handleChangeSpendingQuarter}
                  year={spendingNav.spendingYear}
                  onChangeYear={spendingNav.handleChangeSpendingYear}
                  rollingDays={spendingNav.spendingRollingDays}
                  onChangeRollingDays={spendingNav.handleChangeSpendingRollingDays}
                  rollingEndDate={spendingNav.spendingRollingEndDate}
                  onChangeRollingEndDate={spendingNav.handleChangeSpendingRollingEndDate}
                  scope={spendingNav.spendingScope}
                  onChangeScope={spendingNav.handleChangeSpendingScope}
                  onDrillDownMonth={spendingNav.handleDrillDownSpendingMonth}
                  onDrillDownYear={spendingNav.handleDrillDownSpendingYear}
                  involvedOnly={spendingNav.spendingInvolvedOnly}
                  onChangeInvolvedOnly={spendingNav.handleChangeSpendingInvolvedOnly}
                  sharedOnly={spendingNav.spendingSharedOnly}
                  onChangeSharedOnly={spendingNav.handleChangeSpendingSharedOnly}
                  activeCategories={spendingNav.spendingCategories}
                  excludedCategories={spendingNav.spendingExcludedCategories}
                  activeTags={spendingNav.spendingTags}
                  excludedTags={spendingNav.spendingExcludedTags}
                  activeUntagged={spendingNav.spendingUntagged}
                  excludedUntagged={spendingNav.spendingExcludedUntagged}
                  onChangeCategories={spendingNav.handleChangeSpendingCategories}
                  onUpdateCategoryFilters={spendingNav.handleUpdateSpendingCategoryFilters}
                  onChangeTags={spendingNav.handleChangeSpendingTags}
                  onSelectUntagged={spendingNav.handleSelectSpendingUntagged}
                  onUpdateTagFilters={spendingNav.handleUpdateSpendingTagFilters}
                  onClearTagFilter={spendingNav.handleClearSpendingTagFilter}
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
                        (spendingNav.spendingPeriod === 'rolling'
                          ? buildRollingPeriodKey(
                              spendingNav.spendingRollingDays,
                              spendingNav.spendingRollingEndDate || todayPlainDate(),
                            )
                          : spendingNav.spendingPeriod === 'month'
                            ? spendingNav.spendingMonth
                            : spendingNav.spendingPeriod === 'quarter'
                              ? spendingNav.spendingQuarter
                              : spendingNav.spendingYear)) &&
                    Boolean(spending.involved_only) ===
                      (spendingNav.spendingScope === 'group'
                        ? spendingNav.spendingInvolvedOnly
                        : false) &&
                    Boolean(spending.shared_only) === spendingNav.spendingSharedOnly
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
              </LazyBoundary>
            </div>
          ) : tab === 'activity' ? (
            <div id="panel-activity" role="tabpanel" aria-labelledby="tab-activity">
              <LazyBoundary
                key="tab:activity"
                loadingLabel="Loading activity log…"
                errorLabel="the activity log"
                onReset={activityViewLazy.reset}
              >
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
              </LazyBoundary>
            </div>
          ) : tab === 'import' ? (
            <div id="panel-import" role="tabpanel" aria-labelledby="tab-import">
              {syncedGroup ? (
                <LazyBoundary
                  key="tab:import"
                  loadingLabel="Loading statement import…"
                  errorLabel="statement import"
                  onReset={importViewLazy.reset}
                >
                  <ImportView
                    key={`${syncedGroup.id}:${user.id}`}
                    group={syncedGroup}
                    currentUserId={user.id}
                    drafts={syncedImportDrafts}
                    draftsLoading={importDraftsLoading}
                    draftsError={importDraftsError}
                    suggestedTags={
                      groupSuggestions?.groupId === syncedGroup.id
                        ? groupSuggestions.tags
                        : knownTags
                    }
                    suggestedMetadataKeys={
                      groupSuggestions?.groupId === syncedGroup.id
                        ? groupSuggestions.metadataKeys
                        : []
                    }
                    textSuggestions={textSuggestions}
                    onDraftsChanged={onBumpImportDrafts}
                    onCommitted={onBumpMutationRefresh}
                    onViewLedger={() => nav.switchTab('ledger')}
                    offline={isOffline}
                  />
                </LazyBoundary>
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
                <LazyBoundary
                  key="tab:recurring"
                  loadingLabel="Loading recurring bills…"
                  errorLabel="recurring bills"
                  onReset={recurringViewLazy.reset}
                >
                  <RecurringView
                    group={syncedGroup}
                    currentUserId={user.id}
                    suggestedTags={
                      groupSuggestions?.groupId === syncedGroup.id
                        ? groupSuggestions.tags
                        : knownTags
                    }
                    textSuggestions={textSuggestions}
                    recurringRules={syncedRecurringRules}
                    recurringLoading={recurringLoading}
                    recurringError={recurringError}
                    recurringStatus={recurringStatus}
                    onOpenRecurring={(rid, opts) =>
                      nav.handleOpenRecurring(rid, { ...opts, origin: 'recurring' })
                    }
                    onStopRecurring={(rule) =>
                      actions.setStopConfirmTarget({ rule, source: 'recurring' })
                    }
                    onResumeRecurring={actions.handleResumeRecurring}
                    onRecurringCreated={onBumpMutationRefresh}
                    busyRecurringIds={actions.busyRecurringIds}
                    offline={isOffline}
                  />
                  <SuspenseMountedTrigger onMount={nav.flushPendingRecurringScroll} />
                </LazyBoundary>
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
                <LazyBoundary
                  key="tab:settings"
                  loadingLabel="Loading group settings…"
                  errorLabel="group settings"
                  onReset={groupSettingsViewLazy.reset}
                >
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
                  <SuspenseMountedTrigger onMount={nav.flushPendingBackupsScroll} />
                </LazyBoundary>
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
