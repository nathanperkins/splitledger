import type { SpendingSummaryDTO } from '../../api/client';
import { formatMinor } from '../../lib/money';
import {
  type SpendingPeriod,
  type SpendingScope,
  resolveDisplaySpendingCategories,
} from '../../lib/spending';
import type { TrendWindowMonths } from '../../lib/spendingTrends';
import { SpendingBreakdowns } from './SpendingBreakdowns';
import { SpendingBudgetsDialog } from './SpendingBudgetsDialog';
import { SpendingBudgetsSection } from './SpendingBudgetsSection';
import { SpendingCalendarHeatmap } from './SpendingCalendarHeatmap';
import { SpendingExportDialog } from './SpendingExportDialog';
import { SpendingHeaderCard } from './SpendingHeaderCard';
import { SpendingInsightsStrip } from './SpendingInsightsStrip';
import { SpendingMatchingSection } from './SpendingMatchingSection';
import { SpendingSlicesCards } from './SpendingSlicesCards';
import { SpendingTrendsCard } from './SpendingTrendsCard';
import { SpendingWrappedCard } from './SpendingWrappedCard';
import { PERIOD_TITLES, getEmptyPeriodMessage, getPeriodSubtitle } from './spendingViewHelpers';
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
  scope: SpendingScope;
  onChangeScope: (nextScope: SpendingScope) => void;
  onDrillDownMonth: (targetMonth: string) => void;
  onDrillDownYear: (targetYear: string) => void;
  involvedOnly: boolean;
  onChangeInvolvedOnly: (next: boolean) => void;
  sharedOnly: boolean;
  onChangeSharedOnly: (next: boolean) => void;
  activeCategories: string[];
  activeTag: string;
  activeUntagged: boolean;
  onChangeCategories: (categories: string[]) => void;
  onSelectTag: (tag: string) => void;
  onSelectUntagged: (untagged: boolean) => void;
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
  scope,
  onChangeScope,
  onDrillDownMonth,
  onDrillDownYear,
  involvedOnly,
  onChangeInvolvedOnly,
  sharedOnly,
  onChangeSharedOnly,
  activeCategories,
  activeTag,
  activeUntagged,
  onChangeCategories,
  onSelectTag,
  onSelectUntagged,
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
    scope,
    involvedOnly,
    sharedOnly,
    activeCategories,
    activeTag,
    activeUntagged,
    onChangeCategories,
    onSelectTag,
    onSelectUntagged,
    onClearFilters,
    summary,
    loading,
    error,
    refreshTick,
  });

  const headingTitle = PERIOD_TITLES[period];
  const headingSubtitle = getPeriodSubtitle(period, scope, sharedOnly);

  const staleClass = `spending-stale-region${state.isStaleSummary ? ' is-loading' : ''}`;
  const staleBusy = state.isStaleSummary ? true : undefined;

  return (
    <section className="stack-md" aria-labelledby="spending-heading">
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
        groupCategoryIcons={groupCategoryIcons}
        onChangeCategories={onChangeCategories}
        showTagsFilterGroup={state.showTagsFilterGroup}
        displayedTags={state.displayedTags}
        activeTag={activeTag}
        activeUntagged={activeUntagged}
        showUntaggedChip={state.showUntaggedChip}
        onSelectTag={onSelectTag}
        onSelectUntagged={onSelectUntagged}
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
        periodLabel={state.periodLabel}
        periodSubLabel={state.periodSubLabel}
        onPrevPeriod={state.handlePrevPeriod}
        onNextPeriod={state.handleNextPeriod}
        onOpenBudgets={() => state.setBudgetsDialogOpen(true)}
        onOpenExport={(format) => state.setExportDialogFormat(format)}
        offline={offline}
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

      {period === 'month' &&
        state.budgetsStatus &&
        state.budgetsStatus.group_id === groupId &&
        state.budgetsStatus.month === month &&
        state.budgetsStatus.has_budgets && (
          <SpendingBudgetsSection
            status={state.budgetsStatus}
            groupCategoryIcons={groupCategoryIcons}
            onEdit={() => state.setBudgetsDialogOpen(true)}
            onSelectCategory={state.handleBarSelectCategory}
            offline={offline}
          />
        )}

      {state.showSummarySections && summary && state.summaryMatchesFilters && summary.insights && (
        <SpendingInsightsStrip
          insights={summary.insights}
          netSpendMinor={summary.net_spend_minor}
          groupCurrency={groupCurrency}
          groupCategoryIcons={groupCategoryIcons}
          onSelectCategory={state.handleBarSelectCategory}
        />
      )}

      {state.showSummarySections &&
        summary &&
        state.summaryMatchesPeriod &&
        (period === 'quarter' || period === 'year' || period === 'all_time') &&
        summary.wrapped && (
          <div className={staleClass} aria-busy={staleBusy}>
            <SpendingWrappedCard
              wrapped={summary.wrapped}
              contextLabel={state.periodLabel}
              groupCurrency={groupCurrency}
              groupCategoryIcons={groupCategoryIcons}
              currentUserId={currentUserId}
              isMyShare={state.isMyShare}
              showByMember={true}
              onOpenExpense={onOpenExpense}
            />
          </div>
        )}

      {state.showSummarySections && summary && !state.isEmptyPeriod && (
        <div className={`stack-md ${staleClass}`} aria-busy={staleBusy}>
          <SpendingBreakdowns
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
            sortedTags={state.sortedTags}
            maxTagNet={state.maxTagNet}
            tagCountLabel={state.tagCountLabel}
            activeTag={activeTag}
            activeUntagged={activeUntagged}
            onBarSelectTagItem={state.handleBarSelectTagItem}
          />
        </div>
      )}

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
      />

      {state.showSummarySections &&
        summary &&
        !state.isEmptyPeriod &&
        state.summaryMatchesFilters && (
          <div className={staleClass} aria-busy={staleBusy}>
            <SpendingSlicesCards
              sharedVsPersonal={summary.shared_vs_personal}
              fixedVsVariable={summary.fixed_vs_variable}
              topMerchants={summary.top_merchants}
              groupCurrency={groupCurrency}
              isMyShare={state.isMyShare}
              periodLabel={state.periodLabel}
              activeMerchantKey={state.activeMerchantKey}
              onSelectMerchant={state.handleSelectMerchant}
            />
          </div>
        )}

      {state.showSummarySections && summary && state.summaryMatchesPeriod && period === 'month' && (
        <div className={staleClass} aria-busy={staleBusy}>
          <SpendingCalendarHeatmap
            month={month}
            dailyNet={summary.daily_net}
            groupCurrency={groupCurrency}
            isMyShare={state.isMyShare}
            selectedDate={state.selectedDay}
            onSelectDate={state.handleSelectDay}
          />
        </div>
      )}

      {state.showSummarySections &&
        summary &&
        !state.isEmptyPeriod &&
        !state.hasBreakdownFilter &&
        state.summaryMatchesFilters && (
          <div className={staleClass} aria-busy={staleBusy}>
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
              collapsible={true}
              expanded={state.manualMatchingExpanded}
              onToggleExpanded={state.handleToggleMatchingExpanded}
              paginationResetKey={state.paginationResetKey}
              onClearDay={() => state.handleSelectDay('')}
              onClearMerchant={() => state.handleSelectMerchant('')}
              onRetryMerchantItems={state.handleRetryMerchantItems}
              onOpenExpense={onOpenExpense}
            />
          </div>
        )}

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
            activeTag={
              !activeUntagged && activeTag && state.summaryMatchesFilters && summary?.active_tag
                ? summary.active_tag
                : activeTag
            }
            activeUntagged={activeUntagged}
            onClose={() => state.setExportDialogFormat(null)}
            onOpenSettings={onOpenSettings}
          />
        </>
      )}
    </section>
  );
}
