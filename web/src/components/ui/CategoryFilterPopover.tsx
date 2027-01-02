import { useCallback, useId, useRef, useState } from 'react';
import { resolveCategoryIcon } from '../../lib/categories';
import { shouldShowLedgerTagSearch } from '../../lib/ledgerTagFilter';
import {
  formatSpendingCategoryFilterLabel,
  isSpendingCategorySelected,
  toggleSpendingCategory,
} from '../../lib/spending';
import { useAnchoredPopover } from '../ledger/useAnchoredPopover';

const CATEGORY_PANEL_WIDTH = 300;
const CATEGORY_ESTIMATED_PANEL_HEIGHT = 320;

export interface CategoryFilterPopoverProps {
  groupId: string | null;
  displayedCategories: string[];
  activeCategories: string[];
  groupCategoryIcons?: Record<string, string>;
  onChangeCategories: (categories: string[]) => void;
  controlClassName?: string;
  triggerClassName?: string;
  triggerId?: string;
  groupAriaLabel?: string;
}

export function CategoryFilterPopover({
  groupId,
  displayedCategories,
  activeCategories,
  groupCategoryIcons,
  onChangeCategories,
  controlClassName = 'spending-category-control',
  triggerClassName = 'spending-category-trigger',
  triggerId,
  groupAriaLabel = 'Select categories',
}: CategoryFilterPopoverProps) {
  const hasActiveCategories = activeCategories.length > 0;
  const totalOptions = displayedCategories.length;
  const showSearch = shouldShowLedgerTagSearch(totalOptions);

  const [lastGroupId, setLastGroupId] = useState(groupId);
  const [open, setOpen] = useState(false);
  const [searchQuery, setSearchQuery] = useState('');

  if (lastGroupId !== groupId) {
    setLastGroupId(groupId);
    setOpen(false);
    setSearchQuery('');
  } else if (!showSearch && searchQuery !== '') {
    setSearchQuery('');
  }

  const searchInputRef = useRef<HTMLInputElement>(null);
  const popoverId = useId();
  const searchInputId = useId();

  const handleClose = useCallback(() => {
    setOpen(false);
    setSearchQuery('');
  }, []);

  const handleEscape = useCallback(
    (event: KeyboardEvent) => {
      if (document.activeElement === searchInputRef.current && searchQuery !== '') {
        event.preventDefault();
        event.stopPropagation();
        setSearchQuery('');
        return true;
      }
      return false;
    },
    [searchQuery],
  );

  const { triggerRef, panelRef, panelStyle, closePopover } = useAnchoredPopover({
    open,
    onClose: handleClose,
    panelWidth: CATEGORY_PANEL_WIDTH,
    estimatedPanelHeight: CATEGORY_ESTIMATED_PANEL_HEIGHT,
    repositionKey: `${searchQuery}|${totalOptions}|${activeCategories.length}`,
    onEscape: handleEscape,
  });

  if (totalOptions === 0) {
    return null;
  }

  const activeSearch = showSearch ? searchQuery.trim() : '';
  const normalizedQuery = activeSearch.toLowerCase();
  const filteredCategories = showSearch
    ? displayedCategories.filter((cat) => cat.toLowerCase().includes(normalizedQuery))
    : displayedCategories;
  const matchCount = filteredCategories.length;
  const liveMessage = !showSearch
    ? ''
    : activeSearch === ''
      ? `Showing all ${totalOptions} categories`
      : matchCount === 0
        ? `No categories matching “${activeSearch}”.`
        : `${matchCount} of ${totalOptions} categories`;

  const triggerLabel = formatSpendingCategoryFilterLabel(activeCategories);

  const handleToggleCategory = (category: string) => {
    onChangeCategories(toggleSpendingCategory(activeCategories, category));
  };

  const handleClear = () => {
    onChangeCategories([]);
    closePopover(true);
  };

  return (
    <div className={`ledger-tag-control ${controlClassName}`.trim()}>
      <button
        ref={triggerRef}
        id={triggerId}
        type="button"
        className={`input ledger-filter-trigger ${triggerClassName}${hasActiveCategories ? ' is-active' : ''}`}
        aria-expanded={open}
        aria-haspopup="dialog"
        aria-controls={open ? popoverId : undefined}
        aria-label={hasActiveCategories ? `${triggerLabel}, category filter` : undefined}
        onClick={() => (open ? closePopover(false) : setOpen(true))}
      >
        <span className="ledger-filter-trigger-text">{triggerLabel}</span>
        <svg
          className="ledger-filter-caret"
          width={10}
          height={6}
          viewBox="0 0 10 6"
          aria-hidden="true"
        >
          <path d="M0 0.5L5 5.5L10 0.5Z" fill="currentColor" />
        </svg>
      </button>

      {open && (
        <div
          ref={panelRef}
          id={popoverId}
          role="dialog"
          aria-label="Filter by category"
          className="ledger-tag-popover spending-category-popover"
          style={panelStyle}
        >
          <div className="ledger-tag-popover-head">
            <span className="ledger-date-section-label">
              Categories ({hasActiveCategories ? `${activeCategories.length} of ` : ''}
              {totalOptions})
            </span>
            {hasActiveCategories && (
              <button type="button" className="btn btn-ghost btn-sm" onClick={handleClear}>
                Clear
              </button>
            )}
          </div>
          {showSearch && (
            <div className="tag-filter-search-row">
              <label htmlFor={searchInputId} className="visually-hidden">
                Filter categories
              </label>
              <input
                ref={searchInputRef}
                id={searchInputId}
                type="search"
                className="input tag-filter-search"
                placeholder="Filter categories…"
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
              />
              {activeSearch !== '' && (
                <span className="tag-filter-search-count tabular" aria-hidden="true">
                  {matchCount} of {totalOptions}
                </span>
              )}
            </div>
          )}
          <div className="spending-category-checklist" role="group" aria-label={groupAriaLabel}>
            {filteredCategories.map((cat) => {
              const checked = isSpendingCategorySelected(activeCategories, cat);
              const icon = resolveCategoryIcon(cat, groupCategoryIcons);
              return (
                <label
                  key={cat}
                  className={`spending-category-option${checked ? ' is-selected' : ''}`}
                >
                  <input
                    type="checkbox"
                    checked={checked}
                    onChange={() => handleToggleCategory(cat)}
                  />
                  <span className="spending-category-option-icon" aria-hidden="true">
                    {icon}
                  </span>
                  <span className="spending-category-option-label">{cat}</span>
                </label>
              );
            })}
          </div>
          {showSearch && (
            <p
              className={matchCount === 0 ? 'tag-filter-empty' : 'visually-hidden'}
              role="status"
              aria-live="polite"
            >
              {liveMessage}
            </p>
          )}
        </div>
      )}
    </div>
  );
}
