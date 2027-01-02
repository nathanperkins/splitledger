import type { RefObject } from 'react';
import type { SpendingSummaryDTO } from '../../api/client';
import {
  SPENDING_PERIOD_OPTIONS,
  type SpendingPeriod,
  type SpendingScope,
} from '../../lib/spending';
import { SpendingExportMenu } from './SpendingExportMenu';
import { SpendingHeaderFilters } from './SpendingHeaderFilters';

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
  groupCategoryIcons?: Record<string, string>;
  onChangeCategories: (categories: string[]) => void;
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
  customizeMode?: boolean;
  isCustomLayout?: boolean;
  customizeBtnRef?: RefObject<HTMLButtonElement | null>;
  onToggleCustomize?: () => void;
  onResetLayout?: () => void;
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
  groupCategoryIcons,
  onChangeCategories,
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
  customizeMode = false,
  isCustomLayout = false,
  customizeBtnRef,
  onToggleCustomize,
  onResetLayout,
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
        </div>
      </div>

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
        groupCategoryIcons={groupCategoryIcons}
        onChangeCategories={onChangeCategories}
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
