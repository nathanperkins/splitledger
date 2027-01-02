import type { ReactNode } from 'react';
import type { SpendingSummaryDTO } from '../../api/client';
import { formatMinor } from '../../lib/money';
import {
  type SpendingPeriod,
  type SpendingRollingDays,
  type SpendingScope,
  resolveDisplayExcludedCategories,
  resolveDisplayExcludedTags,
  resolveDisplaySpendingCategories,
  resolveDisplaySpendingTags,
} from '../../lib/spending';
import type { SpendingCardId } from '../../lib/spendingLayout';
import type { TrendWindowMonths } from '../../lib/spendingTrends';
import { SpendingCategoryBreakdownCard, SpendingTagBreakdownCard } from './SpendingBreakdowns';
import { SpendingBudgetsDialog } from './SpendingBudgetsDialog';
import { SpendingBudgetsSection } from './SpendingBudgetsSection';
import { SpendingCalendarHeatmap } from './SpendingCalendarHeatmap';
import { SpendingExportDialog } from './SpendingExportDialog';
import { SpendingHeaderCard } from './SpendingHeaderCard';
import { SpendingInsightsStrip } from './SpendingInsightsStrip';
import { SpendingMatchingSection } from './SpendingMatchingSection';
import { SpendingSectionCard } from './SpendingSectionCard';
import { SpendingSlicesCards } from './SpendingSlicesCards';
import { SpendingTrendsCard, shouldShowSpendingTrendsCard } from './SpendingTrendsCard';
import { SpendingWrappedCard } from './SpendingWrappedCard';
import { PERIOD_TITLES, getEmptyPeriodMessage, getPeriodSubtitle } from './spendingViewHelpers';
import { useSpendingCardLayout } from './useSpendingCardLayout';
import { useSpendingViewState } from './useSpendingViewState';

interface SpendingViewProps {
  groupId: string | null;
  groupCurrency?: string;
  groupCategoryIcons?: Record<string, string>;
  currentUserId?: string;
  period: SpendingPeriod;
  onChangePeriod: (next: SpendingPeriod) => void;
  month: string;
  onChangeMonth: (nextMonth: string) => void;
  quarter: string;
  onChangeQuarter: (nextQuarter: string) => void;
  year: string;
  onChangeYear: (nextYear: string) => void;
  rollingDays: SpendingRollingDays;
  onChangeRollingDays: (next: SpendingRollingDays) => void;
  rollingEndDate: string;
  onChangeRollingEndDate: (nextTo: string) => void;
  scope: SpendingScope;
  onChangeScope: (nextScope: SpendingScope) => void;
  onDrillDownMonth: (targetMonth: string) => void;
  onDrillDownYear: (targetYear: string) => void;
  involvedOnly: boolean;
  onChangeInvolvedOnly: (next: boolean) => void;
  sharedOnly: boolean;
  onChangeSharedOnly: (next: boolean) => void;
  activeCategories: string[];
  excludedCategories: string[];
  activeTags: string[];
  excludedTags: string[];
  activeUntagged: boolean;
  excludedUntagged: boolean;
  onChangeCategories: (categories: string[]) => void;
  onUpdateCategoryFilters: (next: { included: string[]; excluded: string[] }) => void;
  onChangeTags: (tags: string[]) => void;
  onSelectUntagged: (untagged: boolean) => void;
  onUpdateTagFilters: (next: {
    includedTags: string[];
    includedUntagged: boolean;
    excludedTags: string[];
    excludedUntagged: boolean;
  }) => void;
  onClearTagFilter: () => void;
  onClearFilters: () => void;
  onOpenExpense: (expenseId: string) => void;
  onOpenSettings?: () => void;
  summary: SpendingSummaryDTO | null;
  loading: boolean;
  error: string;
  trendMonths: TrendWindowMonths;
  onChangeTrendMonths: (next: TrendWindowMonths) => void;
  refreshTick: number;
  offline?: boolean;
}

export function SpendingView({
  groupId,
  groupCurrency = 'USD',
  groupCategoryIcons,
  currentUserId,
  period,
  onChangePeriod,
  month,
  onChangeMonth,
  quarter,
  onChangeQuarter,
  year,
  onChangeYear,
  rollingDays,
  onChangeRollingDays,
  rollingEndDate,
  onChangeRollingEndDate,
  scope,
  onChangeScope,
  onDrillDownMonth,
  onDrillDownYear,
  involvedOnly,
  onChangeInvolvedOnly,
  sharedOnly,
  onChangeSharedOnly,
  activeCategories,
  excludedCategories,
  activeTags,
  excludedTags,
  activeUntagged,
  excludedUntagged,
  onChangeCategories,
  onUpdateCategoryFilters,
  onChangeTags,
  onSelectUntagged,
  onUpdateTagFilters,
  onClearTagFilter,
  onClearFilters,
  onOpenExpense,
  onOpenSettings,
  summary,
  loading,
  error,
  trendMonths,
  onChangeTrendMonths,
  refreshTick,
  offline = false,
}: SpendingViewProps) {
  const state = useSpendingViewState({
    groupId,
    period,
    month,
    onChangeMonth,
    quarter,
    onChangeQuarter,
    year,
    onChangeYear,
    rollingDays,
    rollingEndDate,
    onChangeRollingEndDate,
    scope,
    involvedOnly,
    sharedOnly,
    activeCategories,
    excludedCategories,
    activeTags,
    excludedTags,
    activeUntagged,
    excludedUntagged,
    onUpdateCategoryFilters,
    onUpdateTagFilters,
    onClearFilters,
    summary,
    loading,
    error,
    refreshTick,
  });

  const layout = useSpendingCardLayout({
    onResetLayout: state.handleCollapseMatching,
    matchingExpanded: state.manualMatchingExpanded,
    onToggleMatchingExpanded: state.handleToggleMatchingExpanded,
  });

  const headingTitle = PERIOD_TITLES[period];
  const headingSubtitle = getPeriodSubtitle(period, scope, sharedOnly, rollingDays);

  const staleClass = `spending-stale-region${state.isStaleSummary ? ' is-loading' : ''}`;
  const staleBusy = state.isStaleSummary ? true : undefined;

  interface SpendingCardEntry {
    title: string;
    summaryHint?: string;
    staleClass?: string;
    staleBusy?: boolean;
    renderContent: (layoutControls: ReactNode) => ReactNode;
  }

  const cardEntries: Partial<Record<SpendingCardId, SpendingCardEntry>> = {};
  if (
    period === 'month' &&
    state.budgetsStatus &&
    state.budgetsStatus.group_id === groupId &&
    state.budgetsStatus.month === month &&
    state.budgetsStatus.has_budgets
  ) {
    const budgetsStatus = state.budgetsStatus;
    cardEntries.budgets = {
      title: 'Monthly Budgets',
      summaryHint: budgetsStatus.is_current_month
        ? `Day ${budgetsStatus.elapsed_days} of ${budgetsStatus.days_in_month}`
        : 'Shared net spend',
      renderContent: (layoutControls) => (
        <SpendingBudgetsSection
          status={budgetsStatus}
          groupCategoryIcons={groupCategoryIcons}
          onEdit={() => state.setBudgetsDialogOpen(true)}
          onSelectCategory={state.handleBarSelectCategory}
          offline={offline}
          layoutControls={layoutControls}
        />
      ),
    };
  }

  if (state.showSummarySections && summary && state.summaryMatchesFilters && summary.insights) {
    const moversCount = summary.insights.category_movers?.length ?? 0;
    const hasPace = Boolean(summary.insights.pace);
    if (moversCount > 0 || hasPace) {
      const insights = summary.insights;
      cardEntries.insights = {
        title: 'Pace & Movers',
        summaryHint:
          hasPace && moversCount > 0
            ? `Monthly pace & ${moversCount} movers`
            : hasPace
              ? 'Monthly pace'
              : `${moversCount} ${moversCount === 1 ? 'mover' : 'movers'}`,
        renderContent: (layoutControls) => (
          <SpendingInsightsStrip
            insights={insights}
            netSpendMinor={summary.net_spend_minor}
            groupCurrency={groupCurrency}
            groupCategoryIcons={groupCategoryIcons}
            onSelectCategory={state.handleBarSelectCategory}
            layoutControls={layoutControls}
          />
        ),
      };
    }
  }

  if (
    state.showSummarySections &&
    summary &&
    state.summaryMatchesPeriod &&
    (period === 'quarter' ||
      period === 'year' ||
      period === 'all_time' ||
      (period === 'rolling' && rollingDays >= 90)) &&
    summary.wrapped
  ) {
    const wrapped = summary.wrapped;
    cardEntries.wrapped = {
      title: 'Highlights',
      summaryHint: state.periodLabel,
      staleClass,
      staleBusy,
      renderContent: (layoutControls) => (
        <SpendingWrappedCard
          wrapped={wrapped}
          contextLabel={state.periodLabel}
          groupCurrency={groupCurrency}
          groupCategoryIcons={groupCategoryIcons}
          currentUserId={currentUserId}
          isMyShare={state.isMyShare}
          showByMember={true}
          onOpenExpense={onOpenExpense}
          layoutControls={layoutControls}
        />
      ),
    };
  }

  if (state.showSummarySections && summary && !state.isEmptyPeriod) {
    cardEntries.category_breakdown = {
      title: 'Category Breakdown',
      summaryHint: `${state.sortedCategories.length} ${state.sortedCategories.length === 1 ? 'category' : 'categories'}`,
      staleClass,
      staleBusy,
      renderContent: (layoutControls) => (
        <SpendingCategoryBreakdownCard
          summary={summary}
          summaryMatchesPeriod={state.summaryMatchesPeriod}
          summaryMatchesFilters={state.summaryMatchesFilters}
          periodLabel={state.periodLabel}
          groupCurrency={groupCurrency}
          groupCategoryIcons={groupCategoryIcons}
          isMyShare={state.isMyShare}
          sortedCategories={state.sortedCategories}
          catColorInfo={state.catColorInfo}
          maxCatNet={state.maxCatNet}
          activeCategories={activeCategories}
          compositionMode={state.compositionMode}
          onCompositionModeChange={state.setCompositionMode}
          onBarSelectCategory={state.handleBarSelectCategory}
          layoutControls={layoutControls}
        />
      ),
    };

    cardEntries.tag_breakdown = {
      title: 'Tag Breakdown',
      summaryHint: state.tagCountLabel,
      staleClass,
      staleBusy,
      renderContent: (layoutControls) => (
        <SpendingTagBreakdownCard
          periodLabel={state.periodLabel}
          groupCurrency={groupCurrency}
          isMyShare={state.isMyShare}
          sortedTags={state.sortedTags}
          maxTagNet={state.maxTagNet}
          tagCountLabel={state.tagCountLabel}
          activeTags={activeTags}
          activeUntagged={activeUntagged}
          onBarSelectTagItem={state.handleBarSelectTagItem}
          layoutControls={layoutControls}
        />
      ),
    };
  }

  if (
    shouldShowSpendingTrendsCard({
      groupId,
      period,
      summary,
      summaryMatchesFilters: state.summaryMatchesFilters,
      loading,
      error,
      trendMonths,
    })
  ) {
    cardEntries.trends = {
      title: 'Spending Trends',
      summaryHint: period === 'month' ? `${trendMonths}-month trend` : state.periodLabel,
      renderContent: (layoutControls) => (
        <SpendingTrendsCard
          groupId={groupId}
          groupCurrency={groupCurrency}
          groupCategoryIcons={groupCategoryIcons}
          period={period}
          activePeriodKey={state.activePeriodKey}
          periodLabel={state.periodLabel}
          isMyShare={state.isMyShare}
          summary={summary}
          summaryMatchesFilters={state.summaryMatchesFilters}
          loading={loading}
          error={error}
          trendMonths={trendMonths}
          onChangeTrendMonths={onChangeTrendMonths}
          trendChartMode={state.trendChartMode}
          onChangeTrendChartMode={state.setTrendChartMode}
          onChangeMonth={onChangeMonth}
          onDrillDownMonth={onDrillDownMonth}
          onDrillDownYear={onDrillDownYear}
          layoutControls={layoutControls}
        />
      ),
    };
  }

  if (
    state.showSummarySections &&
    summary &&
    !state.isEmptyPeriod &&
    state.summaryMatchesFilters &&
    (Boolean(summary.shared_vs_personal) ||
      Boolean(summary.fixed_vs_variable) ||
      (summary.top_merchants?.length ?? 0) > 0)
  ) {
    cardEntries.slices = {
      title: 'Spending Slices',
      summaryHint:
        (summary.top_merchants?.length ?? 0) > 0 ? 'Splits & top merchants' : 'Spending splits',
      staleClass,
      staleBusy,
      renderContent: (layoutControls) => (
        <SpendingSlicesCards
          sharedVsPersonal={summary.shared_vs_personal}
          fixedVsVariable={summary.fixed_vs_variable}
          topMerchants={summary.top_merchants}
          groupCurrency={groupCurrency}
          isMyShare={state.isMyShare}
          periodLabel={state.periodLabel}
          activeMerchantKey={state.activeMerchantKey}
          onSelectMerchant={state.handleSelectMerchant}
          layoutControls={layoutControls}
        />
      ),
    };
  }

  if (state.showSummarySections && summary && state.summaryMatchesPeriod && period === 'month') {
    cardEntries.calendar = {
      title: 'Daily Activity',
      summaryHint: state.periodLabel,
      staleClass,
      staleBusy,
      renderContent: (layoutControls) => (
        <SpendingCalendarHeatmap
          month={month}
          dailyNet={summary.daily_net}
          groupCurrency={groupCurrency}
          isMyShare={state.isMyShare}
          selectedDate={state.selectedDay}
          onSelectDate={state.handleSelectDay}
          layoutControls={layoutControls}
        />
      ),
    };
  }

  if (
    state.showSummarySections &&
    summary &&
    !state.isEmptyPeriod &&
    !state.hasBreakdownFilter &&
    state.summaryMatchesFilters
  ) {
    cardEntries.matching = {
      title: 'Matching Expenses & Refunds',
      summaryHint: `Net ${formatMinor(state.matchingNetMinor, groupCurrency)}`,
      staleClass,
      staleBusy,
      renderContent: (layoutControls) => (
        <SpendingMatchingSection
          sectionRef={state.matchingSectionRef}
          activeFilterLabel={state.unfilteredMatchingLabel}
          periodLabel={state.periodLabel}
          selectedDay={state.selectedDay}
          activeMerchantKey={state.activeMerchantKey}
          matchingItems={state.matchingItems}
          matchingNetMinor={state.matchingNetMinor}
          groupCurrency={groupCurrency}
          groupCategoryIcons={groupCategoryIcons}
          currentUserId={currentUserId}
          isMyShare={state.isMyShare}
          period={period}
          summary={summary}
          loading={loading}
          merchantItemsLoading={state.merchantItemsLoading}
          merchantItemsError={state.merchantItemsError}
          error={error}
          paginationResetKey={state.paginationResetKey}
          onClearDay={() => state.handleSelectDay('')}
          onClearMerchant={() => state.handleSelectMerchant('')}
          onRetryMerchantItems={state.handleRetryMerchantItems}
          onOpenExpense={onOpenExpense}
          layoutControls={layoutControls}
        />
      ),
    };
  }

  const orderedVisibleCardIds = layout.prefs.order.filter((id) => Boolean(cardEntries[id]));

  return (
    <section className="stack-md" aria-labelledby="spending-heading">
      <div className="visually-hidden" aria-live="polite" aria-atomic="true">
        {layout.announcement}
      </div>

      <SpendingHeaderCard
        headingTitle={headingTitle}
        headingSubtitle={headingSubtitle}
        groupId={groupId}
        scope={scope}
        onChangeScope={onChangeScope}
        sharedOnly={sharedOnly}
        onChangeSharedOnly={onChangeSharedOnly}
        involvedOnly={involvedOnly}
        onChangeInvolvedOnly={onChangeInvolvedOnly}
        displayedCategories={state.displayedCategories}
        activeCategories={activeCategories}
        excludedCategories={excludedCategories}
        groupCategoryIcons={groupCategoryIcons}
        onChangeCategories={onChangeCategories}
        onUpdateCategoryFilters={onUpdateCategoryFilters}
        showTagsFilterGroup={state.showTagsFilterGroup}
        displayedTags={state.displayedTags}
        activeTags={activeTags}
        excludedTags={excludedTags}
        activeUntagged={activeUntagged}
        excludedUntagged={excludedUntagged}
        showUntaggedChip={state.showUntaggedChip}
        onChangeTags={onChangeTags}
        onSelectUntagged={onSelectUntagged}
        onUpdateTagFilters={onUpdateTagFilters}
        onClearTagFilter={onClearTagFilter}
        selectedDay={state.selectedDay}
        onClearDay={() => state.handleSelectDay('')}
        activeMerchantKey={state.activeMerchantKey}
        selectedMerchantName={state.selectedMerchantName}
        onClearMerchant={() => state.handleSelectMerchant('')}
        hasActiveFilter={state.hasActiveFilter}
        onClearAllFilters={state.handleClearAllFilters}
        summary={summary}
        summaryMatchesFilters={state.summaryMatchesFilters}
        period={period}
        onChangePeriod={onChangePeriod}
        rollingDays={rollingDays}
        onChangeRollingDays={onChangeRollingDays}
        canStepNextPeriod={state.canStepNextPeriod}
        periodLabel={state.periodLabel}
        periodSubLabel={state.periodSubLabel}
        onPrevPeriod={state.handlePrevPeriod}
        onNextPeriod={state.handleNextPeriod}
        onOpenBudgets={() => state.setBudgetsDialogOpen(true)}
        onOpenExport={(format) => state.setExportDialogFormat(format)}
        offline={offline}
        customizeMode={layout.customizeMode}
        isCustomLayout={layout.isCustomLayout}
        customizeBtnRef={layout.customizeBtnRef}
        onToggleCustomize={layout.handleToggleCustomize}
        onResetLayout={layout.handleResetLayout}
        controlsCollapsed={layout.controlsCollapsed}
        controlsCollapseBtnRef={layout.controlsCollapseBtnRef}
        onToggleControlsCollapsed={layout.handleToggleControlsCollapsed}
        collapsedSummaryHint={(() => {
          const scopeLabel = scope === 'my_share' ? 'My Share' : 'Group';
          const filterCount =
            (sharedOnly ? 1 : 0) +
            (state.effectiveInvolvedOnly ? 1 : 0) +
            activeCategories.length +
            excludedCategories.length +
            activeTags.length +
            excludedTags.length +
            (activeUntagged ? 1 : 0) +
            (excludedUntagged ? 1 : 0) +
            (state.selectedDay ? 1 : 0) +
            (state.activeMerchantKey ? 1 : 0);
          const filterPart =
            filterCount > 0 ? ` · ${filterCount} ${filterCount === 1 ? 'filter' : 'filters'}` : '';
          return `${state.periodLabel} · ${scopeLabel}${filterPart}`;
        })()}
      />

      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}

      {loading && !summary ? (
        <div className="card">
          <p className="muted" style={{ margin: 0 }}>
            Loading spending summary…
          </p>
        </div>
      ) : state.showSummarySections && summary ? (
        <div className={`spending-stat-grid ${staleClass}`} aria-busy={staleBusy}>
          <article className="card spending-stat-card">
            <div className="spending-stat-label">Gross Spend</div>
            <div className="spending-stat-value mono tabular">
              {formatMinor(summary.gross_spend_minor, groupCurrency)}
            </div>
            <div className="spending-stat-sub">
              {state.isMyShare
                ? sharedOnly
                  ? 'Your share of shared expenses'
                  : 'Your owed share of expenses'
                : state.effectiveInvolvedOnly
                  ? sharedOnly
                    ? 'Shared expenses involving you'
                    : 'Expenses involving you'
                  : sharedOnly
                    ? 'Shared expenses only'
                    : 'Non-deleted expenses'}
            </div>
          </article>

          <article className="card spending-stat-card">
            <div className="spending-stat-label">Confirmed Refunds</div>
            <div className="spending-stat-value mono tabular tone-pos">
              {summary.confirmed_refunds_minor > 0
                ? `-${formatMinor(summary.confirmed_refunds_minor, groupCurrency)}`
                : formatMinor(0, groupCurrency)}
            </div>
            <div className="spending-stat-sub">
              {state.isMyShare ? 'Your credited refund share' : 'Subtracted from Net Spend'}
            </div>
          </article>

          <article className="card spending-stat-card spending-stat-card-net">
            <div className="spending-stat-label">Net Spend</div>
            <div className="spending-stat-value mono tabular">
              {formatMinor(summary.net_spend_minor, groupCurrency)}
            </div>
            <div className="spending-stat-sub">
              {state.isMyShare ? 'Your share minus credits' : 'Gross minus Confirmed'}
            </div>
          </article>

          <article className="card spending-stat-card">
            <div className="spending-stat-label">Pending Returns</div>
            <div className="spending-stat-value mono tabular tone-warn">
              {formatMinor(summary.pending_refunds_minor, groupCurrency)}
            </div>
            <div className="spending-stat-sub">
              {state.isMyShare ? 'Your pending credits (excluded)' : 'Excluded from Net Spend'}
            </div>
          </article>
        </div>
      ) : null}

      {state.showSummarySections && summary && state.isEmptyPeriod && (
        <div className={`empty-cycle ${staleClass}`} aria-busy={staleBusy}>
          {getEmptyPeriodMessage({
            isMyShare: state.isMyShare,
            sharedOnly,
            effectiveInvolvedOnly: state.effectiveInvolvedOnly,
            hasBreakdownFilter: state.hasBreakdownFilter,
            emptyContextLabel: state.emptyContextLabel,
          })}
        </div>
      )}

      {state.showSummarySections && summary && !state.isEmptyPeriod && state.hasBreakdownFilter && (
        <div className={staleClass} aria-busy={staleBusy}>
          <SpendingMatchingSection
            sectionRef={state.matchingSectionRef}
            activeFilterLabel={state.activeFilterLabel}
            periodLabel={state.periodLabel}
            selectedDay={state.selectedDay}
            activeMerchantKey={state.activeMerchantKey}
            matchingItems={state.matchingItems}
            matchingNetMinor={state.matchingNetMinor}
            groupCurrency={groupCurrency}
            groupCategoryIcons={groupCategoryIcons}
            currentUserId={currentUserId}
            isMyShare={state.isMyShare}
            period={period}
            summary={summary}
            loading={loading}
            merchantItemsLoading={state.merchantItemsLoading}
            merchantItemsError={state.merchantItemsError}
            error={error}
            paginationResetKey={state.paginationResetKey}
            onClearDay={() => state.handleSelectDay('')}
            onClearMerchant={() => state.handleSelectMerchant('')}
            onRetryMerchantItems={state.handleRetryMerchantItems}
            onOpenExpense={onOpenExpense}
          />
        </div>
      )}

      <div
        ref={layout.listRef}
        className={`stack-md spending-customizable-list${layout.customizeMode ? ' is-customizing' : ''}`}
      >
        {orderedVisibleCardIds.map((cardId, idx) => {
          const entry = cardEntries[cardId];
          if (!entry) {
            return null;
          }
          return (
            <SpendingSectionCard
              key={cardId}
              cardId={cardId}
              title={entry.title}
              summaryHint={entry.summaryHint}
              collapsed={
                cardId === 'matching'
                  ? !state.manualMatchingExpanded
                  : Boolean(layout.prefs.collapsed[cardId])
              }
              customizing={layout.customizeMode}
              canMoveUp={idx > 0}
              canMoveDown={idx < orderedVisibleCardIds.length - 1}
              staleClass={entry.staleClass}
              staleBusy={entry.staleBusy}
              onToggleCollapsed={layout.handleToggleCollapsed}
              onMove={(id, dir) =>
                layout.handleMoveCard(id, dir, orderedVisibleCardIds, entry.title)
              }
              onStartPointerDrag={(id, handleEl, ev) =>
                layout.handleStartPointerDrag(id, handleEl, ev, orderedVisibleCardIds, entry.title)
              }
              renderContent={entry.renderContent}
            />
          );
        })}
      </div>

      {groupId && (
        <>
          <SpendingBudgetsDialog
            key={groupId}
            open={state.budgetsDialogOpen}
            groupId={groupId}
            currency={state.budgetsStatus?.currency || groupCurrency || 'USD'}
            status={state.budgetsStatus?.group_id === groupId ? state.budgetsStatus : null}
            availableCategories={state.availableCategories}
            offline={offline}
            onClose={() => state.setBudgetsDialogOpen(false)}
            onSaved={state.handleBudgetsSaved}
            onCleared={state.handleBudgetsCleared}
          />
          <SpendingExportDialog
            key={groupId}
            format={state.exportDialogFormat}
            groupId={groupId}
            period={period}
            periodLabel={state.periodLabel}
            periodSubLabel={state.periodSubLabel}
            month={month}
            quarter={quarter}
            year={year}
            rollingDays={rollingDays}
            rollingTo={state.effectiveRollingTo}
            fromDate={state.summaryMatchesFilters ? summary?.from_date : undefined}
            toDate={state.summaryMatchesFilters ? summary?.to_date : undefined}
            scope={scope}
            involvedOnly={state.effectiveInvolvedOnly}
            sharedOnly={sharedOnly}
            activeCategories={resolveDisplaySpendingCategories(
              activeCategories,
              summary,
              state.summaryMatchesFilters,
            )}
            excludedCategories={resolveDisplayExcludedCategories(
              excludedCategories,
              summary,
              state.summaryMatchesFilters,
            )}
            activeTags={resolveDisplaySpendingTags(
              activeTags,
              summary,
              state.summaryMatchesFilters,
            )}
            excludedTags={resolveDisplayExcludedTags(
              excludedTags,
              summary,
              state.summaryMatchesFilters,
            )}
            activeUntagged={activeUntagged}
            excludedUntagged={excludedUntagged}
            onClose={() => state.setExportDialogFormat(null)}
            onOpenSettings={onOpenSettings}
          />
        </>
      )}
    </section>
  );
}
