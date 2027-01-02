import { useEffect, useRef } from 'react';
import { ALL_LEDGER_DATE_RANGE, type LedgerDateRange } from '../../lib/ledgerDateRange';
import { getEffectiveLedgerTags } from '../../lib/ledgerTagFilter';
import { formatSignedMinor } from '../../lib/money';
import type { LedgerViewMode } from '../../lib/router';
import { toggleSpendingCategory, toggleSpendingTag } from '../../lib/spending';
import { CategoryFilterPopover } from '../ui/CategoryFilterPopover';
import { TagFilterPopover } from '../ui/TagFilterPopover';
import { LedgerActiveDateRangeBar, LedgerDateRangeControl } from './LedgerDateRangeControl';
import { MAX_BULK_SELECT } from './ledgerFeedHelpers';

interface LedgerFilterBarProps {
  groupId?: string;
  groupCategoryIcons?: Record<string, string>;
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
  dateRange?: LedgerDateRange;
  onChangeDateRange?: (next: LedgerDateRange) => void;
  onOpenDateRangeInSpending?: (range: LedgerDateRange) => void;
  isChronological: boolean;
  onChangeLedgerView?: (view: LedgerViewMode) => void;
  showOpenSumBadge: boolean;
  openCycleNetMinor: number;
  groupCurrency: string;
  sumMatches: boolean;
  bulkEditEnabled: boolean;
  visibleSelectableCount: number;
  selectionMode: boolean;
  selectedCount: number;
  selectedSettledCount: number;
  capWarning: string;
  bulkFeedback: string;
  onDismissBulkFeedback: () => void;
  onToggleSelectionMode: () => void;
  onSelectAllVisible: () => void;
  onClearSelection: () => void;
  onOpenBulkEdit: () => void;
  offline: boolean;
}

interface ActiveLedgerChip {
  key: string;
  label: string;
  removeLabel: string;
  exclude?: boolean;
  onRemove: () => void;
}

export function LedgerFilterBar({
  groupId,
  groupCategoryIcons,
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
  dateRange = ALL_LEDGER_DATE_RANGE,
  onChangeDateRange,
  onOpenDateRangeInSpending,
  isChronological,
  onChangeLedgerView,
  showOpenSumBadge,
  openCycleNetMinor,
  groupCurrency,
  sumMatches,
  bulkEditEnabled,
  visibleSelectableCount,
  selectionMode,
  selectedCount,
  selectedSettledCount,
  capWarning,
  bulkFeedback,
  onDismissBulkFeedback,
  onToggleSelectionMode,
  onSelectAllVisible,
  onClearSelection,
  onOpenBulkEdit,
  offline,
}: LedgerFilterBarProps) {
  const showRightSlot = showOpenSumBadge || (bulkEditEnabled && visibleSelectableCount > 0);
  const effectiveTags = getEffectiveLedgerTags(availableTags, [
    ...activeTags,
    ...excludedTags,
  ]);
  const showUntaggedOption =
    (effectiveTags.length > 0 && hasUntaggedItems) || activeUntagged || excludedUntagged;

  const activeChips: ActiveLedgerChip[] = [];
  for (const cat of activeCategories) {
    activeChips.push({
      key: `category:${cat.toLowerCase()}`,
      label: `Category: ${cat}`,
      removeLabel: `Remove Category ${cat} filter`,
      onRemove: () => onChangeCategories(toggleSpendingCategory(activeCategories, cat)),
    });
  }
  for (const cat of excludedCategories) {
    activeChips.push({
      key: `exclude-category:${cat.toLowerCase()}`,
      label: `Exclude: ${cat}`,
      removeLabel: `Remove Exclude ${cat} filter`,
      exclude: true,
      onRemove: () =>
        onUpdateCategoryFilters({
          included: activeCategories,
          excluded: toggleSpendingCategory(excludedCategories, cat),
        }),
    });
  }
  for (const tag of activeTags) {
    activeChips.push({
      key: `tag:${tag}`,
      label: `Tag: #${tag}`,
      removeLabel: `Remove Tag #${tag} filter`,
      onRemove: () => onChangeTags(toggleSpendingTag(activeTags, tag)),
    });
  }
  if (activeUntagged) {
    activeChips.push({
      key: 'untagged',
      label: 'No tag',
      removeLabel: 'Remove No tag filter',
      onRemove: () => onChangeUntagged(false),
    });
  }
  for (const tag of excludedTags) {
    activeChips.push({
      key: `exclude-tag:${tag}`,
      label: `Exclude: #${tag}`,
      removeLabel: `Remove Exclude #${tag} filter`,
      exclude: true,
      onRemove: () =>
        onUpdateTagFilters({
          includedTags: activeTags,
          includedUntagged: activeUntagged,
          excludedTags: toggleSpendingTag(excludedTags, tag),
          excludedUntagged,
        }),
    });
  }
  if (excludedUntagged) {
    activeChips.push({
      key: 'exclude-untagged',
      label: 'Exclude: No tag',
      removeLabel: 'Remove Exclude No tag filter',
      exclude: true,
      onRemove: () =>
        onUpdateTagFilters({
          includedTags: activeTags,
          includedUntagged: activeUntagged,
          excludedTags,
          excludedUntagged: false,
        }),
    });
  }

  const filterRowRef = useRef<HTMLDivElement>(null);
  const pillRefs = useRef<(HTMLButtonElement | null)[]>([]);
  const pendingFocusIndexRef = useRef<number | null>(null);
  const pendingFocusRowRef = useRef(false);

  useEffect(() => {
    if (pendingFocusRowRef.current) {
      pendingFocusRowRef.current = false;
      pendingFocusIndexRef.current = null;
      (
        filterRowRef.current?.querySelector<HTMLElement>('#ledger-category-filter') ??
        filterRowRef.current?.querySelector<HTMLElement>('#ledger-search')
      )?.focus();
      return;
    }
    if (pendingFocusIndexRef.current !== null) {
      const targetIdx = pendingFocusIndexRef.current;
      pendingFocusIndexRef.current = null;
      if (activeChips.length === 0) {
        (
          filterRowRef.current?.querySelector<HTMLElement>('#ledger-category-filter') ??
          filterRowRef.current?.querySelector<HTMLElement>('#ledger-search')
        )?.focus();
        return;
      }
      pillRefs.current[Math.min(targetIdx, activeChips.length - 1)]?.focus();
    }
  });

  const handleClearTagFilter = () => {
    onUpdateTagFilters({
      includedTags: [],
      includedUntagged: false,
      excludedTags: [],
      excludedUntagged: false,
    });
  };

  const handleClearCategoryAndTagFilters = () => {
    onUpdateCategoryFilters({ included: [], excluded: [] });
    onUpdateTagFilters({
      includedTags: [],
      includedUntagged: false,
      excludedTags: [],
      excludedUntagged: false,
    });
  };

  return (
    <>
      <div className="filter-bar">
        <div ref={filterRowRef} className="filter-top-row">
          <label htmlFor="ledger-search" className="visually-hidden">
            Search payees, descriptions, amounts, comments, or adjustments
          </label>
          <input
            id="ledger-search"
            type="search"
            className="input search-input"
            placeholder="Search payees, descriptions, amounts, or comments…"
            value={searchQuery}
            onChange={(e) => onSearchChange(e.target.value)}
          />
          <CategoryFilterPopover
            groupId={groupId ?? null}
            displayedCategories={availableCategories}
            activeCategories={activeCategories}
            excludedCategories={excludedCategories}
            groupCategoryIcons={groupCategoryIcons}
            onChangeCategories={onChangeCategories}
            onUpdateCategoryFilters={onUpdateCategoryFilters}
            controlClassName="ledger-category-control"
            triggerClassName="ledger-category-trigger"
            triggerId="ledger-category-filter"
            groupAriaLabel="Select ledger categories"
          />
          <TagFilterPopover
            groupId={groupId ?? null}
            displayedTags={effectiveTags}
            activeTags={activeTags}
            activeUntagged={activeUntagged}
            excludedTags={excludedTags}
            excludedUntagged={excludedUntagged}
            showUntaggedOption={showUntaggedOption}
            onChangeTags={onChangeTags}
            onSelectUntagged={onChangeUntagged}
            onUpdateTagFilters={onUpdateTagFilters}
            onClearTagFilter={handleClearTagFilter}
            controlClassName=""
            triggerClassName="ledger-tag-trigger"
            groupAriaLabel="Select ledger tags"
            clearFocusFallbackId="ledger-search"
          />
          {onChangeDateRange && (
            <LedgerDateRangeControl
              range={dateRange}
              onChange={onChangeDateRange}
              offline={offline}
            />
          )}
          {onChangeLedgerView && (
            <div className="ledger-view-toggle" role="group" aria-label="Ledger order">
              <button
                type="button"
                className="ledger-view-toggle-btn"
                aria-pressed={!isChronological}
                disabled={offline}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={() => onChangeLedgerView('grouped')}
              >
                By cycle
              </button>
              <button
                type="button"
                className="ledger-view-toggle-btn"
                aria-pressed={isChronological}
                disabled={offline}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={() => onChangeLedgerView('chronological')}
              >
                Chronological
              </button>
            </div>
          )}
        </div>
        {activeChips.length > 0 && (
          <div className="spending-active-filters" role="group" aria-label="Active ledger filters">
            {activeChips.map((chip, idx) => (
              <button
                key={chip.key}
                ref={(el) => {
                  pillRefs.current[idx] = el;
                }}
                type="button"
                className={`spending-active-pill${chip.exclude ? ' spending-active-pill-exclude' : ''}`}
                aria-label={chip.removeLabel}
                onClick={() => {
                  pendingFocusIndexRef.current = idx;
                  chip.onRemove();
                }}
              >
                <span className="spending-active-pill-text">{chip.label}</span>
                <span className="spending-active-pill-x" aria-hidden="true">
                  ×
                </span>
              </button>
            ))}
            <button
              type="button"
              className="btn btn-sm spending-clear-filters-btn"
              onClick={() => {
                pendingFocusRowRef.current = true;
                handleClearCategoryAndTagFilters();
              }}
            >
              Clear filters
            </button>
          </div>
        )}
        {onChangeDateRange && dateRange.kind !== 'all' && (
          <LedgerActiveDateRangeBar
            range={dateRange}
            onChange={onChangeDateRange}
            onOpenInSpending={onOpenDateRangeInSpending}
            offline={offline}
          />
        )}
        {showRightSlot && (
          <div className="tag-row">
            <div className="tag-row-right">
              {showOpenSumBadge && (
                <span className="open-sum-badge tabular">
                  Open sum:{' '}
                  <span
                    className={
                      openCycleNetMinor > 0
                        ? 'tone-pos'
                        : openCycleNetMinor < 0
                          ? 'tone-neg'
                          : undefined
                    }
                  >
                    {formatSignedMinor(openCycleNetMinor, groupCurrency)}
                  </span>{' '}
                  {sumMatches ? '✓ matches balance' : '≠ check balance'}
                </span>
              )}
              {bulkEditEnabled && visibleSelectableCount > 0 && (
                <button
                  type="button"
                  className={`btn btn-sm bulk-select-toggle${selectionMode ? ' is-active' : ''}`}
                  aria-pressed={selectionMode}
                  disabled={offline && !selectionMode}
                  title={offline && !selectionMode ? 'Requires an internet connection' : undefined}
                  onClick={onToggleSelectionMode}
                >
                  {selectionMode ? 'Done' : 'Select'}
                </button>
              )}
            </div>
          </div>
        )}
      </div>

      {bulkFeedback && !selectionMode && (
        <div className="bulk-feedback-banner" role="status">
          <span>{bulkFeedback}</span>
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            aria-label="Dismiss bulk edit status"
            onClick={onDismissBulkFeedback}
          >
            Dismiss
          </button>
        </div>
      )}

      {selectionMode && bulkEditEnabled && (
        <div className="bulk-action-bar" role="region" aria-label="Bulk edit selection">
          <div className="bulk-action-bar-info">
            <span className="bulk-action-count tabular">
              <strong>{selectedCount}</strong> selected
              {selectedSettledCount > 0 && (
                <span className="muted"> (incl. {selectedSettledCount} settled)</span>
              )}
            </span>
            {capWarning && (
              <span className="bulk-cap-warning" role="alert">
                {capWarning}
              </span>
            )}
          </div>
          <div className="bulk-action-bar-buttons">
            <button
              type="button"
              className="btn btn-sm"
              disabled={visibleSelectableCount === 0}
              onClick={onSelectAllVisible}
            >
              {visibleSelectableCount > MAX_BULK_SELECT
                ? `Select first ${MAX_BULK_SELECT}`
                : `Select all (${visibleSelectableCount})`}
            </button>
            <button
              type="button"
              className="btn btn-sm"
              disabled={selectedCount === 0}
              onClick={onClearSelection}
            >
              Clear
            </button>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={offline || selectedCount === 0}
              title={offline ? 'Requires an internet connection' : undefined}
              onClick={onOpenBulkEdit}
            >
              Bulk edit
            </button>
            <button type="button" className="btn btn-ghost btn-sm" onClick={onToggleSelectionMode}>
              Cancel
            </button>
          </div>
        </div>
      )}
    </>
  );
}
