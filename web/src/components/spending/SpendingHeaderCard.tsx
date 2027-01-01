import type { SpendingSummaryDTO } from '../../api/client';
import {
  SPENDING_PERIOD_OPTIONS,
  SPENDING_VIEW_MODE_OPTIONS,
  type SpendingPeriod,
  type SpendingScope,
  type SpendingViewMode,
} from '../../lib/spending';
import { SpendingExportMenu } from './SpendingExportMenu';
import { SpendingHeaderFilters } from './SpendingHeaderFilters';

interface SpendingHeaderCardProps {
  headingTitle: string;
  headingSubtitle: string;
  isTagsView: boolean;
  groupId: string | null;
  viewMode: SpendingViewMode;
  onChangeViewMode: (next: SpendingViewMode) => void;
  scope: SpendingScope;
  onChangeScope: (nextScope: SpendingScope) => void;
  sharedOnly: boolean;
  onChangeSharedOnly: (next: boolean) => void;
  involvedOnly: boolean;
  onChangeInvolvedOnly: (next: boolean) => void;
  displayedCategories: string[];
  activeCategory: string;
  onSelectCategory: (category: string) => void;
  showTagsFilterGroup: boolean;
  displayedTags: string[];
  activeTag: string;
  activeUntagged: boolean;
  showUntaggedChip: boolean;
  onSelectTag: (tag: string) => void;
  onSelectUntagged: (untagged: boolean) => void;
  selectedDay: string;
  onClearDay: () => void;
  activeMerchantKey: string;
  selectedMerchantName: string;
  onClearMerchant: () => void;
  hasActiveFilter: boolean;
  onClearAllFilters: () => void;
  summary: SpendingSummaryDTO | null;
  summaryMatchesFilters: boolean;
  period: SpendingPeriod;
  onChangePeriod: (next: SpendingPeriod) => void;
  periodLabel: string;
  periodSubLabel: string;
  onPrevPeriod: () => void;
  onNextPeriod: () => void;
  onOpenBudgets: () => void;
  onOpenExport: (format: 'csv' | 'json') => void;
  offline: boolean;
}

export function SpendingHeaderCard({
  headingTitle,
  headingSubtitle,
  isTagsView,
  groupId,
  viewMode,
  onChangeViewMode,
  scope,
  onChangeScope,
  sharedOnly,
  onChangeSharedOnly,
  involvedOnly,
  onChangeInvolvedOnly,
  displayedCategories,
  activeCategory,
  onSelectCategory,
  showTagsFilterGroup,
  displayedTags,
  activeTag,
  activeUntagged,
  showUntaggedChip,
  onSelectTag,
  onSelectUntagged,
  selectedDay,
  onClearDay,
  activeMerchantKey,
  selectedMerchantName,
  onClearMerchant,
  hasActiveFilter,
  onClearAllFilters,
  summary,
  summaryMatchesFilters,
  period,
  onChangePeriod,
  periodLabel,
  periodSubLabel,
  onPrevPeriod,
  onNextPeriod,
  onOpenBudgets,
  onOpenExport,
  offline,
}: SpendingHeaderCardProps) {
  return (
    <div className="card spending-header-card stack-sm">
      <div className="spending-header-row">
        <div>
          <h2 id="spending-heading" className="spending-title">
            {headingTitle}
          </h2>
          <p className="card-meta" style={{ margin: '0.15rem 0 0' }}>
            {headingSubtitle}
          </p>
        </div>

        <div className="spending-header-controls">
          <div className="spending-segmented" role="group" aria-label="Spending view mode">
            {SPENDING_VIEW_MODE_OPTIONS.map((opt) => (
              <button
                key={opt.value}
                type="button"
                className="spending-segmented-btn"
                aria-pressed={viewMode === opt.value}
                onClick={() => onChangeViewMode(opt.value)}
              >
                {opt.label}
              </button>
            ))}
          </div>

          {!isTagsView && groupId && (
            <div
              className="export-actions"
              role="group"
              aria-label="Budgets and export spending report"
            >
              <button
                type="button"
                className="btn btn-sm"
                aria-haspopup="dialog"
                disabled={offline}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={onOpenBudgets}
              >
                Budgets
              </button>
              <SpendingExportMenu disabled={offline} onOpenExport={onOpenExport} />
            </div>
          )}
        </div>
      </div>

      {!isTagsView && (
        <div className="spending-period-toolbar">
          <div
            className="spending-segmented spending-period-toggle"
            role="group"
            aria-label="Spending period"
          >
            {SPENDING_PERIOD_OPTIONS.map((opt) => (
              <button
                key={opt.value}
                type="button"
                className="spending-segmented-btn"
                aria-pressed={period === opt.value}
                onClick={() => onChangePeriod(opt.value)}
              >
                {opt.label}
              </button>
            ))}
          </div>

          {period === 'all_time' ? (
            <div
              className="month-picker spending-period-static"
              role="region"
              aria-label="Selected period"
            >
              <div className="month-picker-label">
                <strong>{periodLabel}</strong>
                <span className="mono muted">{periodSubLabel}</span>
              </div>
            </div>
          ) : (
            <div className="month-picker" role="group" aria-label={`Select ${period}`}>
              <button
                type="button"
                className="btn btn-sm"
                aria-label={`Previous ${period}`}
                onClick={onPrevPeriod}
              >
                ‹
              </button>
              <div className="month-picker-label">
                <strong>{periodLabel}</strong>
                <span className="mono muted">{periodSubLabel}</span>
              </div>
              <button
                type="button"
                className="btn btn-sm"
                aria-label={`Next ${period}`}
                onClick={onNextPeriod}
              >
                ›
              </button>
            </div>
          )}
        </div>
      )}

      <SpendingHeaderFilters
        groupId={groupId}
        isTagsView={isTagsView}
        scope={scope}
        onChangeScope={onChangeScope}
        sharedOnly={sharedOnly}
        onChangeSharedOnly={onChangeSharedOnly}
        involvedOnly={involvedOnly}
        onChangeInvolvedOnly={onChangeInvolvedOnly}
        displayedCategories={displayedCategories}
        activeCategory={activeCategory}
        onSelectCategory={onSelectCategory}
        showTagsFilterGroup={showTagsFilterGroup}
        displayedTags={displayedTags}
        activeTag={activeTag}
        activeUntagged={activeUntagged}
        showUntaggedChip={showUntaggedChip}
        onSelectTag={onSelectTag}
        onSelectUntagged={onSelectUntagged}
        selectedDay={selectedDay}
        onClearDay={onClearDay}
        activeMerchantKey={activeMerchantKey}
        selectedMerchantName={selectedMerchantName}
        onClearMerchant={onClearMerchant}
        hasActiveFilter={hasActiveFilter}
        onClearAllFilters={onClearAllFilters}
        summary={summary}
        summaryMatchesFilters={summaryMatchesFilters}
      />
    </div>
  );
}
