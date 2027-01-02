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
import type { LedgerEntryCardContext } from './LedgerEntryCards';

const bulkEditDialogLazy = createLazyModule(() =>
  import('../expenses/BulkEditDialog').then((m) => ({ default: m.BulkEditDialog })),
);

const BulkEditDialog = bulkEditDialogLazy.Component;
import { LedgerFilterBar } from './LedgerFilterBar';
import {
  buildChronologicalTimeline,
  buildOpenTimeline,
  groupSettledByCheckpoint,
} from './ledgerFeedHelpers';
import { ChronologicalLedgerView, LedgerViewMismatchState } from './LedgerChronologicalView';
import { GroupedLedgerView } from './LedgerGroupedView';
import { useLedgerBulkSelection } from './useLedgerBulkSelection';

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

  const bulk = useLedgerBulkSelection({
    effectiveGroupId,
    ledger,
    showSettled,
    isChronological,
    viewMismatch,
    offline,
    onBulkEdited,
  });

  const groupCurrency = normalizeCurrency(ledger.currency);
  const zeroStr = formatMinor(0, groupCurrency);
  const memberNames = Object.fromEntries(members.map((m) => [m.id, m.name]));
  const membersById = Object.fromEntries(members.map((m) => [m.id, m]));
  const sumMatches = ledger.open_cycle_net_minor === ledger.your_balance_minor;
  const hasOpenItems =
    ledger.due_recurring.length > 0 ||
    ledger.open_adjustments.length > 0 ||
    ledger.open_expenses.length > 0 ||
    ledger.open_refunds.length > 0 ||
    ledger.open_settlements.length > 0;
  const latestCP = ledger.latest_checkpoint;

  const resolveAvatarUser = (userId: string, fallbackName: string) =>
    membersById[userId] ?? {
      id: userId,
      name: fallbackName || memberNames[userId] || 'Member',
    };

  const openTimeline = buildOpenTimeline(ledger.open_expenses, ledger.open_refunds);
  const currentCycleOpenTimeline = openTimeline.filter((entry) => !entry.item.is_backdated);
  const backdatedOpenTimeline = openTimeline.filter((entry) => entry.item.is_backdated);

  const hasFilter =
    searchQuery.trim() !== '' ||
    activeCategories.length > 0 ||
    excludedCategories.length > 0 ||
    activeTags.length > 0 ||
    excludedTags.length > 0 ||
    activeUntagged ||
    excludedUntagged ||
    dateRange.kind !== 'all';

  const settledHistory = groupSettledByCheckpoint(ledger, hasFilter);

  const hasSettledHistory = ledger.settled_count > 0 || ledger.checkpoints.length > 0;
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

  const chronologicalTimeline =
    isChronological && !viewMismatch ? buildChronologicalTimeline(ledger) : [];

  const cardCtx: LedgerEntryCardContext = {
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
  };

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
        selectedCount={bulk.selectedIds.size}
        selectedSettledCount={bulk.selectedSettledCount}
        capWarning={bulk.capWarning}
        bulkFeedback={bulk.bulkFeedback}
        onDismissBulkFeedback={() => bulk.setBulkFeedback('')}
        onToggleSelectionMode={bulk.toggleSelectionMode}
        onSelectAllVisible={bulk.handleSelectAllVisible}
        onClearSelection={bulk.handleClearSelection}
        onOpenBulkEdit={() => bulk.setBulkEditOpen(true)}
        offline={offline}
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
          onCloseDialog={() => bulk.setBulkEditOpen(false)}
        >
          <BulkEditDialog
            open={bulk.bulkEditOpen}
            onClose={() => bulk.setBulkEditOpen(false)}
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
