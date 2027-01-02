import { useCallback, useId, useRef, useState } from 'react';
import { filterLedgerTags, shouldShowLedgerTagSearch } from '../../lib/ledgerTagFilter';
import {
  formatSpendingTagFilterLabel,
  isSpendingTagSelected,
  toggleSpendingTag,
} from '../../lib/spending';
import { useAnchoredPopover } from '../ledger/useAnchoredPopover';

const TAG_PANEL_WIDTH = 300;
const TAG_ESTIMATED_PANEL_HEIGHT = 320;

export interface TagFilterPopoverProps {
  groupId: string | null;
  displayedTags: string[];
  activeTags: string[];
  activeUntagged: boolean;
  showUntaggedOption: boolean;
  onChangeTags: (tags: string[]) => void;
  onSelectUntagged: (untagged: boolean) => void;
  onClearTagFilter: () => void;
  controlClassName?: string;
  triggerClassName?: string;
  groupAriaLabel?: string;
  clearFocusFallbackId?: string;
}

export function TagFilterPopover({
  groupId,
  displayedTags,
  activeTags,
  activeUntagged,
  showUntaggedOption,
  onChangeTags,
  onSelectUntagged,
  onClearTagFilter,
  controlClassName = 'spending-tag-control',
  triggerClassName = 'spending-tag-trigger',
  groupAriaLabel = 'Select tags',
  clearFocusFallbackId,
}: TagFilterPopoverProps) {
  const selectedCount = activeTags.length + (activeUntagged ? 1 : 0);
  const hasActiveTag = selectedCount > 0;
  const totalOptions = displayedTags.length + (showUntaggedOption ? 1 : 0);
  const showSearch = shouldShowLedgerTagSearch(totalOptions);

  const [lastGroupId, setLastGroupId] = useState(groupId);
  const [open, setOpen] = useState(false);
  const [tagSearch, setTagSearch] = useState('');

  if (lastGroupId !== groupId) {
    setLastGroupId(groupId);
    setOpen(false);
    setTagSearch('');
  } else if (!showSearch && tagSearch !== '') {
    setTagSearch('');
  }

  const searchInputRef = useRef<HTMLInputElement>(null);
  const popoverId = useId();
  const searchInputId = useId();

  const handleClose = useCallback(() => {
    setOpen(false);
    setTagSearch('');
  }, []);

  const handleEscape = useCallback(
    (event: KeyboardEvent) => {
      if (document.activeElement === searchInputRef.current && tagSearch !== '') {
        event.preventDefault();
        event.stopPropagation();
        setTagSearch('');
        return true;
      }
      return false;
    },
    [tagSearch],
  );

  const { triggerRef, panelRef, panelStyle, closePopover } = useAnchoredPopover({
    open,
    onClose: handleClose,
    panelWidth: TAG_PANEL_WIDTH,
    estimatedPanelHeight: TAG_ESTIMATED_PANEL_HEIGHT,
    repositionKey: `${tagSearch}|${totalOptions}|${selectedCount}`,
    onEscape: handleEscape,
  });

  if (totalOptions === 0) {
    return null;
  }

  const activeSearch = showSearch ? tagSearch.trim() : '';
  const normalizedQuery = activeSearch.replace(/\s+/g, ' ').toLowerCase();
  const filteredTags = showSearch ? filterLedgerTags(displayedTags, tagSearch) : displayedTags;
  const showUntaggedInList =
    showUntaggedOption &&
    (normalizedQuery === '' ||
      'no tag'.includes(normalizedQuery) ||
      'untagged'.includes(normalizedQuery));
  const matchCount = filteredTags.length + (showUntaggedInList ? 1 : 0);
  const liveMessage = !showSearch
    ? ''
    : activeSearch === ''
      ? `Showing all ${totalOptions} tag options`
      : matchCount === 0
        ? `No tags matching “${activeSearch}”.`
        : `${matchCount} of ${totalOptions} tags`;

  const triggerLabel = formatSpendingTagFilterLabel(activeTags, activeUntagged);

  const handleToggleTag = (tag: string) => {
    onChangeTags(toggleSpendingTag(activeTags, tag));
  };

  const handleClear = () => {
    onClearTagFilter();
    if (clearFocusFallbackId) {
      closePopover(false);
      const trigger = triggerRef.current;
      requestAnimationFrame(() => {
        if (trigger?.isConnected) {
          trigger.focus();
        } else {
          document.getElementById(clearFocusFallbackId)?.focus();
        }
      });
      return;
    }
    closePopover(true);
  };

  return (
    <div className={`ledger-tag-control ${controlClassName}`.trim()}>
      <button
        ref={triggerRef}
        type="button"
        className={`input ledger-filter-trigger ${triggerClassName}${hasActiveTag ? ' is-active' : ''}`}
        aria-expanded={open}
        aria-haspopup="dialog"
        aria-controls={open ? popoverId : undefined}
        aria-label={hasActiveTag ? `${triggerLabel}, tag filter` : undefined}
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
          aria-label="Filter by tag"
          className="ledger-tag-popover spending-category-popover"
          style={panelStyle}
        >
          <div className="ledger-tag-popover-head">
            <span className="ledger-date-section-label">
              Tags ({hasActiveTag ? `${selectedCount} of ` : ''}
              {totalOptions})
            </span>
            {hasActiveTag && (
              <button type="button" className="btn btn-ghost btn-sm" onClick={handleClear}>
                Clear
              </button>
            )}
          </div>
          {showSearch && (
            <div className="tag-filter-search-row">
              <label htmlFor={searchInputId} className="visually-hidden">
                Filter tags
              </label>
              <input
                ref={searchInputRef}
                id={searchInputId}
                type="search"
                className="input tag-filter-search"
                placeholder="Filter tags…"
                value={tagSearch}
                onChange={(e) => setTagSearch(e.target.value)}
              />
              {activeSearch !== '' && (
                <span className="tag-filter-search-count tabular" aria-hidden="true">
                  {matchCount} of {totalOptions}
                </span>
              )}
            </div>
          )}
          <div className="spending-category-checklist" role="group" aria-label={groupAriaLabel}>
            {filteredTags.map((tag) => {
              const checked = isSpendingTagSelected(activeTags, tag);
              return (
                <label
                  key={tag}
                  className={`spending-category-option${checked ? ' is-selected' : ''}`}
                >
                  <input type="checkbox" checked={checked} onChange={() => handleToggleTag(tag)} />
                  <span className="spending-category-option-label">#{tag}</span>
                </label>
              );
            })}
            {filteredTags.length > 0 && showUntaggedInList && (
              <div className="spending-tag-divider" aria-hidden="true" />
            )}
            {showUntaggedInList && (
              <label className={`spending-category-option${activeUntagged ? ' is-selected' : ''}`}>
                <input
                  type="checkbox"
                  checked={activeUntagged}
                  onChange={() => onSelectUntagged(!activeUntagged)}
                />
                <span className="spending-category-option-label">No tag</span>
              </label>
            )}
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
