import { useCallback, useMemo } from 'react';
import type {
  BulkUpdateExpensesResult,
  GroupMemberDTO,
  LedgerResponse,
  RecurringRuleDTO,
} from '../../api/client';
import { ALL_LEDGER_DATE_RANGE, type LedgerDateRange } from '../../lib/ledgerDateRange';
import { formatMinor, normalizeCurrency } from '../../lib/money';
import type { LedgerViewMode } from '../../lib/router';
import { createLazyModule, LazyBoundary } from '../ui/LazyBoundary';
import { LedgerBulkActionBar } from './LedgerBulkActionBar';
import { ChronologicalLedgerView, LedgerViewMismatchState } from './LedgerChronologicalView';
import type { LedgerEntryCardContext } from './LedgerEntryCards';
import { LedgerFilterBar } from './LedgerFilterBar';
import {
  buildChronologicalTimeline,
  buildOpenTimeline,
  groupSettledByCheckpoint,
} from './ledgerFeedHelpers';
import { GroupedLedgerView } from './LedgerGroupedView';
import { useLedgerBulkSelection } from './useLedgerBulkSelection';

const bulkEditDialogLazy = createLazyModule(() =>
  import('../expenses/BulkEditDialog').then((m) => ({ default: m.BulkEditDialog })),
);

const BulkEditDialog = bulkEditDialogLazy.Component;

interface LedgerFeedProps {
  groupId?: string;
  groupCategoryIcons?: Record<string, string>;
  ledger: LedgerResponse;
  members: GroupMemberDTO[];
  currentUserId: string;
  searchQuery: string;
  onSearchChange: (q: string) => void;
  activeCategories: string[];
  excludedCategories: string[];
  onChangeCategories: (categories: string[]) => void;
  onUpdateCategoryFilters: (next: { included: string[]; excluded: string[] }) => void;
  availableCategories: string[];
  activeTags: string[];
  excludedTags: string[];
  onChangeTags: (tags: string[]) => void;
  activeUntagged: boolean;
  excludedUntagged: boolean;
  onChangeUntagged: (untagged: boolean) => void;
  onUpdateTagFilters: (next: {
    includedTags: string[];
    includedUntagged: boolean;
    excludedTags: string[];
    excludedUntagged: boolean;
  }) => void;
  hasUntaggedItems: boolean;
  availableTags: string[];
  availableMetadataKeys?: string[];
  recurringRules?: RecurringRuleDTO[];
  onBulkEdited?: (result: BulkUpdateExpensesResult) => void;
  onSelectionModeChange?: (active: boolean) => void;
  onEnsureSettledVisible?: () => void;
  ledgerView?: LedgerViewMode;
  onChangeLedgerView?: (view: LedgerViewMode) => void;
  dateRange?: LedgerDateRange;
  onChangeDateRange?: (next: LedgerDateRange) => void;
  onOpenDateRangeInSpending?: (range: LedgerDateRange) => void;
  chronologicalLoading?: boolean;
  chronologicalLoadingMore?: boolean;
  chronologicalLoadMoreError?: string;
  onLoadMoreChronological?: () => void;
  ledgerViewError?: string;
  onRetryLedger?: () => void;
  showSettled: boolean;
  settledLoading: boolean;
  settledLoadingMore?: boolean;
  settledLoadMoreError?: string;
  onToggleSettled: () => void;
  onLoadMoreSettled?: () => void;
  onOpenExpense: (expenseId: string) => void;
  onOpenSettlement: (checkpointId: string) => void;
  onToggleReaction: (expenseId: string, emoji: string, currentlyReacted: boolean) => void;
  onConfirmRefund: (refundId: string) => void;
  confirmingRefundIds: ReadonlySet<string>;
  onOpenRecurring: (ruleId: string, options?: { edit?: boolean }) => void;
  offline?: boolean;
}

export function LedgerFeed({
  groupId,
  groupCategoryIcons,
  ledger,
  members,
  currentUserId,
  searchQuery,
  onSearchChange,
  activeCategories,
  excludedCategories,
  onChangeCategories,
  onUpdateCategoryFilters,
  availableCategories,
  activeTags,
  excludedTags,
  onChangeTags,
  activeUntagged,
  excludedUntagged,
  onChangeUntagged,
  onUpdateTagFilters,
  hasUntaggedItems,
  availableTags,
  availableMetadataKeys = [],
  recurringRules = [],
  onBulkEdited,
  onSelectionModeChange,
  onEnsureSettledVisible,
  ledgerView = 'grouped',
  onChangeLedgerView,
  dateRange = ALL_LEDGER_DATE_RANGE,
  onChangeDateRange,
  onOpenDateRangeInSpending,
  chronologicalLoading = false,
  chronologicalLoadingMore = false,
  chronologicalLoadMoreError = '',
  onLoadMoreChronological,
  ledgerViewError = '',
  onRetryLedger,
  showSettled,
  settledLoading,
  settledLoadingMore = false,
  settledLoadMoreError = '',
  onToggleSettled,
  onLoadMoreSettled,
  onOpenExpense,
  onOpenSettlement,
  onToggleReaction,
  onConfirmRefund,
  confirmingRefundIds,
  onOpenRecurring,
  offline = false,
}: LedgerFeedProps) {
  const effectiveGroupId = groupId ?? ledger.group_id;
  const isChronological = ledgerView === 'chronological';
  const loadedView: LedgerViewMode = ledger.view === 'chronological' ? 'chronological' : 'grouped';
  const viewMismatch = loadedView !== ledgerView;
  const bulkEditEnabled = Boolean(effectiveGroupId && onBulkEdited);
  const hasSettledHistory = ledger.settled_count > 0 || ledger.checkpoints.length > 0;
  const filterSignature = useMemo(
    () =>
      JSON.stringify([
        searchQuery.trim(),
        [...activeCategories].map((c) => c.toLowerCase()).sort(),
        [...excludedCategories].map((c) => c.toLowerCase()).sort(),
        [...activeTags].sort(),
        [...excludedTags].sort(),
        activeUntagged,
        excludedUntagged,
        dateRange,
      ]),
    [
      searchQuery,
      activeCategories,
      excludedCategories,
      activeTags,
      excludedTags,
      activeUntagged,
      excludedUntagged,
      dateRange,
    ],
  );

  const bulk = useLedgerBulkSelection({
    currentUserId,
    effectiveGroupId,
    ledger,
    showSettled,
    settledLoading,
    chronologicalLoading,
    hasSettledHistory,
    isChronological,
    viewMismatch,
    filterSignature,
    offline,
    onBulkEdited,
    onSelectionModeChange,
    onEnsureSettledVisible,
  });

  const { setBulkFeedback, setBulkEditOpen } = bulk;
  const handleDismissBulkFeedback = useCallback(() => setBulkFeedback(''), [setBulkFeedback]);
  const handleOpenBulkEdit = useCallback(() => setBulkEditOpen(true), [setBulkEditOpen]);
  const handleCloseBulkEdit = useCallback(() => setBulkEditOpen(false), [setBulkEditOpen]);

  const groupCurrency = normalizeCurrency(ledger.currency);
  const zeroStr = formatMinor(0, groupCurrency);
  const memberNames = useMemo(
    () => Object.fromEntries(members.map((m) => [m.id, m.name])),
    [members],
  );
  const membersById = useMemo(() => Object.fromEntries(members.map((m) => [m.id, m])), [members]);
  const sumMatches = ledger.open_cycle_net_minor === ledger.your_balance_minor;
  const hasOpenItems =
    ledger.due_recurring.length > 0 ||
    ledger.open_adjustments.length > 0 ||
    ledger.open_expenses.length > 0 ||
    ledger.open_refunds.length > 0 ||
    ledger.open_settlements.length > 0;
  const latestCP = ledger.latest_checkpoint;

  const resolveAvatarUser = useMemo(() => {
    const fallbackCache = new Map<string, { id: string; name: string }>();
    return (userId: string, fallbackName: string) => {
      const existing = membersById[userId];
      if (existing) {
        return existing;
      }
      const name = fallbackName || memberNames[userId] || 'Member';
      const cacheKey = `${userId}\0${name}`;
      let cached = fallbackCache.get(cacheKey);
      if (!cached) {
        cached = { id: userId, name };
        fallbackCache.set(cacheKey, cached);
      }
      return cached;
    };
  }, [membersById, memberNames]);

  const openTimeline = useMemo(
    () => buildOpenTimeline(ledger.open_expenses, ledger.open_refunds),
    [ledger.open_expenses, ledger.open_refunds],
  );
  const currentCycleOpenTimeline = useMemo(
    () => openTimeline.filter((entry) => !entry.item.is_backdated),
    [openTimeline],
  );
  const backdatedOpenTimeline = useMemo(
    () => openTimeline.filter((entry) => entry.item.is_backdated),
    [openTimeline],
  );

  const hasFilter =
    searchQuery.trim() !== '' ||
    activeCategories.length > 0 ||
    excludedCategories.length > 0 ||
    activeTags.length > 0 ||
    excludedTags.length > 0 ||
    activeUntagged ||
    excludedUntagged ||
    dateRange.kind !== 'all';

  const settledHistory = useMemo(
    () => groupSettledByCheckpoint(ledger, hasFilter),
    [ledger, hasFilter],
  );

  const showOpenSumBadge =
    hasFilter ||
    hasOpenItems ||
    ledger.open_cycle_net_minor !== 0 ||
    ledger.your_balance_minor !== 0;
  const showEmptyCycleBox =
    !hasOpenItems &&
    (hasFilter ||
      (!latestCP && !hasSettledHistory) ||
      (!showSettled && hasSettledHistory && !latestCP));
  const showOpenSection = hasOpenItems || showEmptyCycleBox;
  const showMoreLabel =
    ledger.settled_count > 0
      ? `Show more (${ledger.settled_count} settled ${
          ledger.settled_count === 1 ? 'item' : 'items'
        }) ▾`
      : `Show more (${ledger.checkpoints.length} ${
          ledger.checkpoints.length === 1 ? 'settlement' : 'settlements'
        }) ▾`;
  const hideSettledLabel =
    ledger.settled_count > 0 ? 'Hide settled items ▴' : 'Hide settled history ▴';

  const chronologicalTimeline = useMemo(
    () => (isChronological && !viewMismatch ? buildChronologicalTimeline(ledger) : []),
    [isChronological, viewMismatch, ledger],
  );

  const cardCtx: LedgerEntryCardContext = useMemo(
    () => ({
      groupCurrency,
      groupCategoryIcons,
      currentUserId,
      memberNames,
      resolveAvatarUser,
      isChronological,
      zeroStr,
      selectionMode: bulk.selectionMode,
      selectedIds: bulk.selectedIds,
      offline,
      confirmingRefundIds,
      onToggleSelectExpense: bulk.toggleSelectExpense,
      onOpenExpense,
      onToggleReaction,
      onConfirmRefund,
    }),
    [
      groupCurrency,
      groupCategoryIcons,
      currentUserId,
      memberNames,
      resolveAvatarUser,
      isChronological,
      zeroStr,
      bulk.selectionMode,
      bulk.selectedIds,
      bulk.toggleSelectExpense,
      offline,
      confirmingRefundIds,
      onOpenExpense,
      onToggleReaction,
      onConfirmRefund,
    ],
  );

  return (
    <div className="stack-md">
      <LedgerFilterBar
        groupId={effectiveGroupId}
        groupCategoryIcons={groupCategoryIcons}
        searchQuery={searchQuery}
        onSearchChange={onSearchChange}
        activeCategories={activeCategories}
        excludedCategories={excludedCategories}
        onChangeCategories={onChangeCategories}
        onUpdateCategoryFilters={onUpdateCategoryFilters}
        availableCategories={availableCategories}
        activeTags={activeTags}
        excludedTags={excludedTags}
        onChangeTags={onChangeTags}
        activeUntagged={activeUntagged}
        excludedUntagged={excludedUntagged}
        onChangeUntagged={onChangeUntagged}
        onUpdateTagFilters={onUpdateTagFilters}
        hasUntaggedItems={hasUntaggedItems}
        availableTags={availableTags}
        dateRange={dateRange}
        onChangeDateRange={onChangeDateRange}
        onOpenDateRangeInSpending={onOpenDateRangeInSpending}
        isChronological={isChronological}
        onChangeLedgerView={onChangeLedgerView}
        showOpenSumBadge={showOpenSumBadge}
        openCycleNetMinor={ledger.open_cycle_net_minor}
        groupCurrency={groupCurrency}
        sumMatches={sumMatches}
        bulkEditEnabled={bulkEditEnabled}
        visibleSelectableCount={bulk.visibleSelectableIds.length}
        selectionMode={bulk.selectionMode}
        onToggleSelectionMode={bulk.toggleSelectionMode}
        offline={offline}
      />

      <LedgerBulkActionBar
        bulkEditEnabled={bulkEditEnabled}
        selectionMode={bulk.selectionMode}
        visibleSelectableCount={bulk.visibleSelectableIds.length}
        selectedCount={bulk.selectedIds.size}
        selectedSettledCount={bulk.selectedSettledCount}
        capWarning={bulk.capWarning}
        bulkFeedback={bulk.bulkFeedback}
        offline={offline}
        onDismissBulkFeedback={handleDismissBulkFeedback}
        onSelectAllVisible={bulk.handleSelectAllVisible}
        onClearSelection={bulk.handleClearSelection}
        onOpenBulkEdit={handleOpenBulkEdit}
        onToggleSelectionMode={bulk.toggleSelectionMode}
      />

      {viewMismatch ? (
        <LedgerViewMismatchState
          isChronological={isChronological}
          ledgerViewError={ledgerViewError}
          chronologicalLoading={chronologicalLoading}
          onRetryLedger={onRetryLedger}
        />
      ) : isChronological ? (
        <ChronologicalLedgerView
          ledger={ledger}
          chronologicalTimeline={chronologicalTimeline}
          chronologicalLoading={chronologicalLoading}
          chronologicalLoadingMore={chronologicalLoadingMore}
          chronologicalLoadMoreError={chronologicalLoadMoreError}
          onLoadMoreChronological={onLoadMoreChronological}
          hasFilter={hasFilter}
          cardCtx={cardCtx}
          onOpenRecurring={onOpenRecurring}
        />
      ) : (
        <GroupedLedgerView
          ledger={ledger}
          latestCP={latestCP}
          showOpenSection={showOpenSection}
          hasOpenItems={hasOpenItems}
          hasFilter={hasFilter}
          hasSettledHistory={hasSettledHistory}
          showSettled={showSettled}
          settledLoading={settledLoading}
          settledLoadingMore={settledLoadingMore}
          settledLoadMoreError={settledLoadMoreError}
          showMoreLabel={showMoreLabel}
          hideSettledLabel={hideSettledLabel}
          currentCycleOpenTimeline={currentCycleOpenTimeline}
          backdatedOpenTimeline={backdatedOpenTimeline}
          settledHistory={settledHistory}
          cardCtx={cardCtx}
          onToggleSettled={onToggleSettled}
          onLoadMoreSettled={onLoadMoreSettled}
          onOpenSettlement={onOpenSettlement}
          onOpenRecurring={onOpenRecurring}
        />
      )}

      {bulkEditEnabled && effectiveGroupId && bulk.bulkEditOpen && (
        <LazyBoundary
          dialogTitle="Bulk Edit Expenses"
          loadingLabel="Loading bulk edit form…"
          errorLabel="the bulk edit dialog"
          onReset={bulkEditDialogLazy.reset}
          onCloseDialog={handleCloseBulkEdit}
        >
          <BulkEditDialog
            open={bulk.bulkEditOpen}
            onClose={handleCloseBulkEdit}
            groupId={effectiveGroupId}
            selectedExpenseIds={bulk.selectedExpenseIds}
            settledCount={bulk.selectedSettledCount}
            availableCategories={availableCategories}
            availableTags={availableTags}
            existingMetadataKeys={availableMetadataKeys}
            recurringRules={recurringRules}
            onApplied={bulk.handleBulkApplied}
          />
        </LazyBoundary>
      )}
    </div>
  );
}
