import { useCallback, useId, useRef, useState } from 'react';
import { filterLedgerTags, shouldShowLedgerTagSearch } from '../../lib/ledgerTagFilter';
import {
  formatSpendingTagFilterLabel,
  isSpendingTagSelected,
  removeSpendingTag,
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
  excludedTags?: string[];
  excludedUntagged?: boolean;
  showUntaggedOption: boolean;
  onChangeTags: (tags: string[]) => void;
  onSelectUntagged: (untagged: boolean) => void;
  onUpdateTagFilters?: (next: {
    includedTags: string[];
    includedUntagged: boolean;
    excludedTags: string[];
    excludedUntagged: boolean;
  }) => void;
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
  excludedTags = [],
  excludedUntagged = false,
  showUntaggedOption,
  onChangeTags,
  onSelectUntagged,
  onUpdateTagFilters,
  onClearTagFilter,
  controlClassName = 'spending-tag-control',
  triggerClassName = 'spending-tag-trigger',
  groupAriaLabel = 'Select tags',
  clearFocusFallbackId,
}: TagFilterPopoverProps) {
  const incCount = activeTags.length + (activeUntagged ? 1 : 0);
  const excCount = excludedTags.length + (excludedUntagged ? 1 : 0);
  const selectedCount = incCount + excCount;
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

  const triggerLabel = formatSpendingTagFilterLabel(
    activeTags,
    activeUntagged,
    excludedTags,
    excludedUntagged,
  );
  const headerSummary =
    incCount > 0 && excCount > 0
      ? `${incCount} incl. · ${excCount} excl.`
      : incCount > 0
        ? `${incCount} of ${totalOptions}`
        : excCount > 0
          ? `${excCount} excl. of ${totalOptions}`
          : `${totalOptions}`;

  const canExclude = Boolean(onUpdateTagFilters);

  const handleToggleTagInclude = (tag: string) => {
    const nextIncludedTags = toggleSpendingTag(activeTags, tag);
    const nextExcludedTags = isSpendingTagSelected(nextIncludedTags, tag)
      ? removeSpendingTag(excludedTags, tag)
      : excludedTags;
    if (onUpdateTagFilters) {
      onUpdateTagFilters({
        includedTags: nextIncludedTags,
        includedUntagged: activeUntagged,
        excludedTags: nextExcludedTags,
        excludedUntagged,
      });
    } else {
      onChangeTags(nextIncludedTags);
    }
  };

  const handleToggleTagExclude = (tag: string) => {
    const nextExcludedTags = toggleSpendingTag(excludedTags, tag);
    const nextIncludedTags = isSpendingTagSelected(nextExcludedTags, tag)
      ? removeSpendingTag(activeTags, tag)
      : activeTags;
    if (onUpdateTagFilters) {
      onUpdateTagFilters({
        includedTags: nextIncludedTags,
        includedUntagged: activeUntagged,
        excludedTags: nextExcludedTags,
        excludedUntagged,
      });
    }
  };

  const handleToggleUntaggedInclude = () => {
    const nextIncludedUntagged = !activeUntagged;
    const nextExcludedUntagged = nextIncludedUntagged ? false : excludedUntagged;
    if (onUpdateTagFilters) {
      onUpdateTagFilters({
        includedTags: activeTags,
        includedUntagged: nextIncludedUntagged,
        excludedTags,
        excludedUntagged: nextExcludedUntagged,
      });
    } else {
      onSelectUntagged(nextIncludedUntagged);
    }
  };

  const handleToggleUntaggedExclude = () => {
    const nextExcludedUntagged = !excludedUntagged;
    const nextIncludedUntagged = nextExcludedUntagged ? false : activeUntagged;
    if (onUpdateTagFilters) {
      onUpdateTagFilters({
        includedTags: activeTags,
        includedUntagged: nextIncludedUntagged,
        excludedTags,
        excludedUntagged: nextExcludedUntagged,
      });
    }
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
        className={`input ledger-filter-trigger ${triggerClassName}${hasActiveTag ? ' is-active' : ''}${excCount > 0 && incCount === 0 ? ' is-exclude-only' : ''}`}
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
            <span className="ledger-date-section-label">Tags ({headerSummary})</span>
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
              const excluded = isSpendingTagSelected(excludedTags, tag);
              return (
                <div
                  key={tag}
                  className={`spending-filter-row${checked ? ' is-selected' : ''}${excluded ? ' is-excluded' : ''}`}
                >
                  <label
                    className={`spending-category-option${checked ? ' is-selected' : ''}${excluded ? ' is-excluded' : ''}`}
                  >
                    <input
                      type="checkbox"
                      checked={checked}
                      onChange={() => handleToggleTagInclude(tag)}
                    />
                    <span className="spending-category-option-label">#{tag}</span>
                  </label>
                  {canExclude && (
                    <button
                      type="button"
                      className={`spending-filter-exclude-btn${excluded ? ' is-active' : ''}`}
                      aria-pressed={excluded}
                      aria-label={excluded ? `Remove Exclude #${tag}` : `Exclude #${tag}`}
                      title={excluded ? `Remove #${tag} exclusion` : `Exclude #${tag}`}
                      onClick={() => handleToggleTagExclude(tag)}
                    >
                      <svg width={14} height={14} viewBox="0 0 14 14" aria-hidden="true">
                        <path
                          d="M3 7h8"
                          stroke="currentColor"
                          strokeWidth="1.75"
                          strokeLinecap="round"
                        />
                      </svg>
                    </button>
                  )}
                </div>
              );
            })}
            {filteredTags.length > 0 && showUntaggedInList && (
              <div className="spending-tag-divider" aria-hidden="true" />
            )}
            {showUntaggedInList && (
              <div
                className={`spending-filter-row${activeUntagged ? ' is-selected' : ''}${excludedUntagged ? ' is-excluded' : ''}`}
              >
                <label
                  className={`spending-category-option${activeUntagged ? ' is-selected' : ''}${excludedUntagged ? ' is-excluded' : ''}`}
                >
                  <input
                    type="checkbox"
                    checked={activeUntagged}
                    onChange={handleToggleUntaggedInclude}
                  />
                  <span className="spending-category-option-label">No tag</span>
                </label>
                {canExclude && (
                  <button
                    type="button"
                    className={`spending-filter-exclude-btn${excludedUntagged ? ' is-active' : ''}`}
                    aria-pressed={excludedUntagged}
                    aria-label={excludedUntagged ? 'Remove Exclude No tag' : 'Exclude No tag'}
                    title={excludedUntagged ? 'Remove No tag exclusion' : 'Exclude No tag'}
                    onClick={handleToggleUntaggedExclude}
                  >
                    <svg width={14} height={14} viewBox="0 0 14 14" aria-hidden="true">
                      <path
                        d="M3 7h8"
                        stroke="currentColor"
                        strokeWidth="1.75"
                        strokeLinecap="round"
                      />
                    </svg>
                  </button>
                )}
              </div>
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
