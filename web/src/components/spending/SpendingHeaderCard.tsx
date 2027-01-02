import { type RefObject, useId } from 'react';
import type { SpendingSummaryDTO } from '../../api/client';
import {
  SPENDING_PERIOD_OPTIONS,
  SPENDING_ROLLING_DAY_OPTIONS,
  type SpendingPeriod,
  type SpendingRollingDays,
  type SpendingScope,
} from '../../lib/spending';
import { SpendingExportMenu } from './SpendingExportMenu';
import { SpendingHeaderFilters } from './SpendingHeaderFilters';
import { ChevronDownIcon } from './SpendingSectionCard';

interface SpendingHeaderCardProps {
  headingTitle: string;
  headingSubtitle: string;
  groupId: string | null;
  scope: SpendingScope;
  onChangeScope: (nextScope: SpendingScope) => void;
  sharedOnly: boolean;
  onChangeSharedOnly: (next: boolean) => void;
  involvedOnly: boolean;
  onChangeInvolvedOnly: (next: boolean) => void;
  displayedCategories: string[];
  activeCategories: string[];
  excludedCategories: string[];
  groupCategoryIcons?: Record<string, string>;
  onChangeCategories: (categories: string[]) => void;
  onUpdateCategoryFilters: (next: { included: string[]; excluded: string[] }) => void;
  showTagsFilterGroup: boolean;
  displayedTags: string[];
  activeTags: string[];
  excludedTags: string[];
  activeUntagged: boolean;
  excludedUntagged: boolean;
  showUntaggedChip: boolean;
  onChangeTags: (tags: string[]) => void;
  onSelectUntagged: (untagged: boolean) => void;
  onUpdateTagFilters: (next: {
    includedTags: string[];
    includedUntagged: boolean;
    excludedTags: string[];
    excludedUntagged: boolean;
  }) => void;
  onClearTagFilter: () => void;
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
  rollingDays: SpendingRollingDays;
  onChangeRollingDays: (next: SpendingRollingDays) => void;
  canStepNextPeriod: boolean;
  periodLabel: string;
  periodSubLabel: string;
  onPrevPeriod: () => void;
  onNextPeriod: () => void;
  onOpenBudgets: () => void;
  onOpenExport: (format: 'csv' | 'json') => void;
  offline: boolean;
  customizeMode?: boolean;
  isCustomLayout?: boolean;
  customizeBtnRef?: RefObject<HTMLButtonElement | null>;
  onToggleCustomize?: () => void;
  onResetLayout?: () => void;
  controlsCollapsed?: boolean;
  controlsCollapseBtnRef?: RefObject<HTMLButtonElement | null>;
  onToggleControlsCollapsed?: () => void;
  collapsedSummaryHint?: string;
}

export function SpendingHeaderCard({
  headingTitle,
  headingSubtitle,
  groupId,
  scope,
  onChangeScope,
  sharedOnly,
  onChangeSharedOnly,
  involvedOnly,
  onChangeInvolvedOnly,
  displayedCategories,
  activeCategories,
  excludedCategories,
  groupCategoryIcons,
  onChangeCategories,
  onUpdateCategoryFilters,
  showTagsFilterGroup,
  displayedTags,
  activeTags,
  excludedTags,
  activeUntagged,
  excludedUntagged,
  showUntaggedChip,
  onChangeTags,
  onSelectUntagged,
  onUpdateTagFilters,
  onClearTagFilter,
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
  rollingDays,
  onChangeRollingDays,
  canStepNextPeriod,
  periodLabel,
  periodSubLabel,
  onPrevPeriod,
  onNextPeriod,
  onOpenBudgets,
  onOpenExport,
  offline,
  customizeMode = false,
  isCustomLayout = false,
  customizeBtnRef,
  onToggleCustomize,
  onResetLayout,
  controlsCollapsed = false,
  controlsCollapseBtnRef,
  onToggleControlsCollapsed,
  collapsedSummaryHint,
}: SpendingHeaderCardProps) {
  const controlsBodyId = useId();

  const collapseButton = onToggleControlsCollapsed ? (
    <button
      ref={controlsCollapseBtnRef}
      type="button"
      className="spending-collapse-btn"
      data-spending-controls-collapse-btn=""
      aria-expanded={!controlsCollapsed}
      aria-controls={!controlsCollapsed ? controlsBodyId : undefined}
      aria-label={controlsCollapsed ? 'Expand spending controls' : 'Collapse spending controls'}
      title={controlsCollapsed ? 'Expand spending controls' : 'Collapse spending controls'}
      onClick={onToggleControlsCollapsed}
    >
      <ChevronDownIcon />
    </button>
  ) : null;

  if (controlsCollapsed) {
    return (
      <div className="card spending-header-card spending-section-collapsed spending-controls-collapsed">
        <div className="spending-section-collapsed-leading">
          <div className="spending-section-collapsed-text">
            <h2 id="spending-heading" className="spending-section-collapsed-title">
              {headingTitle}
            </h2>
            {collapsedSummaryHint && (
              <span className="spending-section-collapsed-hint tabular">
                {collapsedSummaryHint}
              </span>
            )}
          </div>
        </div>
        <div className="spending-layout-controls">{collapseButton}</div>
      </div>
    );
  }

  const periodNoun = period === 'rolling' ? 'rolling period' : period;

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
          <div
            className="export-actions"
            role="group"
            aria-label="Dashboard layout, budgets, and export"
          >
            {onToggleCustomize && (
              <button
                ref={customizeBtnRef}
                type="button"
                className="btn btn-sm spending-customize-btn"
                aria-pressed={customizeMode}
                onClick={onToggleCustomize}
              >
                Customize
              </button>
            )}
            {isCustomLayout && onResetLayout && (
              <button
                type="button"
                className="btn btn-sm spending-reset-layout-btn"
                onClick={onResetLayout}
              >
                Reset layout
              </button>
            )}
            {groupId && (
              <>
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
              </>
            )}
          </div>
          {collapseButton}
        </div>
      </div>

      <div id={controlsBodyId} className="stack-sm">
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
            <div className={period === 'rolling' ? 'spending-rolling-controls' : undefined}>
              {period === 'rolling' && (
                <div
                  className="spending-segmented spending-rolling-toggle"
                  role="group"
                  aria-label="Rolling window length"
                >
                  {SPENDING_ROLLING_DAY_OPTIONS.map((days) => (
                    <button
                      key={days}
                      type="button"
                      className="spending-segmented-btn"
                      aria-pressed={rollingDays === days}
                      onClick={() => onChangeRollingDays(days)}
                    >
                      {days}d
                    </button>
                  ))}
                </div>
              )}
              <div className="month-picker" role="group" aria-label={`Select ${periodNoun}`}>
                <button
                  type="button"
                  className="btn btn-sm"
                  aria-label={`Previous ${periodNoun}`}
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
                  aria-label={`Next ${periodNoun}`}
                  disabled={!canStepNextPeriod}
                  onClick={onNextPeriod}
                >
                  ›
                </button>
              </div>
            </div>
          )}
        </div>

        <SpendingHeaderFilters
          groupId={groupId}
          scope={scope}
          onChangeScope={onChangeScope}
          sharedOnly={sharedOnly}
          onChangeSharedOnly={onChangeSharedOnly}
          involvedOnly={involvedOnly}
          onChangeInvolvedOnly={onChangeInvolvedOnly}
          displayedCategories={displayedCategories}
          activeCategories={activeCategories}
          excludedCategories={excludedCategories}
          groupCategoryIcons={groupCategoryIcons}
          onChangeCategories={onChangeCategories}
          onUpdateCategoryFilters={onUpdateCategoryFilters}
          showTagsFilterGroup={showTagsFilterGroup}
          displayedTags={displayedTags}
          activeTags={activeTags}
          excludedTags={excludedTags}
          activeUntagged={activeUntagged}
          excludedUntagged={excludedUntagged}
          showUntaggedChip={showUntaggedChip}
          onChangeTags={onChangeTags}
          onSelectUntagged={onSelectUntagged}
          onUpdateTagFilters={onUpdateTagFilters}
          onClearTagFilter={onClearTagFilter}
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
    </div>
  );
}
