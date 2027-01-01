import { ALL_LEDGER_DATE_RANGE, type LedgerDateRange } from '../../lib/ledgerDateRange';
import { formatSignedMinor } from '../../lib/money';
import type { LedgerViewMode } from '../../lib/router';
import { LedgerActiveDateRangeBar, LedgerDateRangeControl } from './LedgerDateRangeControl';
import { MAX_BULK_SELECT } from './ledgerFeedHelpers';

interface LedgerFilterBarProps {
  searchQuery: string;
  onSearchChange: (q: string) => void;
  activeCategory: string;
  onCategoryChange: (category: string) => void;
  availableCategories: string[];
  activeTag: string;
  onTagChange: (tag: string) => void;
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

export function LedgerFilterBar({
  searchQuery,
  onSearchChange,
  activeCategory,
  onCategoryChange,
  availableCategories,
  activeTag,
  onTagChange,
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
  return (
    <>
      <div className="filter-bar">
        <div className="filter-top-row">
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
          <label htmlFor="ledger-category-filter" className="visually-hidden">
            Filter by category
          </label>
          <select
            id="ledger-category-filter"
            aria-label="Filter by category"
            className="input ledger-category-select"
            value={activeCategory}
            onChange={(e) => onCategoryChange(e.target.value)}
          >
            <option value="all">All categories</option>
            {availableCategories.map((cat) => (
              <option key={cat} value={cat}>
                {cat}
              </option>
            ))}
          </select>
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
        {onChangeDateRange && dateRange.kind !== 'all' && (
          <LedgerActiveDateRangeBar
            range={dateRange}
            onChange={onChangeDateRange}
            onOpenInSpending={onOpenDateRangeInSpending}
            offline={offline}
          />
        )}
        <div className="tag-row">
          <div className="tag-chips" role="group" aria-label="Filter by tag">
            <button
              type="button"
              className="chip"
              aria-pressed={activeTag === 'all'}
              onClick={() => onTagChange('all')}
            >
              #all
            </button>
            {availableTags.map((tag) => (
              <button
                key={tag}
                type="button"
                className="chip"
                aria-pressed={activeTag === tag}
                onClick={() => onTagChange(tag)}
              >
                #{tag}
              </button>
            ))}
          </div>
          {(showOpenSumBadge || (bulkEditEnabled && visibleSelectableCount > 0)) && (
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
          )}
        </div>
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
