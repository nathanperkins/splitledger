import { useCallback, useId, useRef, useState } from 'react';
import { filterLedgerTags, shouldShowLedgerTagSearch } from '../../lib/ledgerTagFilter';
import { useAnchoredPopover } from '../ledger/useAnchoredPopover';

const TAG_PANEL_WIDTH = 340;
const TAG_ESTIMATED_PANEL_HEIGHT = 280;

interface SpendingTagFilterControlProps {
  groupId: string | null;
  displayedTags: string[];
  activeTag: string;
  activeUntagged: boolean;
  showUntaggedChip: boolean;
  onSelectTag: (tag: string) => void;
  onSelectUntagged: (untagged: boolean) => void;
}

export function SpendingTagFilterControl({
  groupId,
  displayedTags,
  activeTag,
  activeUntagged,
  showUntaggedChip,
  onSelectTag,
  onSelectUntagged,
}: SpendingTagFilterControlProps) {
  const hasActiveTag = activeUntagged || Boolean(activeTag);
  const totalOptions = displayedTags.length + (showUntaggedChip ? 1 : 0);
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
    repositionKey: `${tagSearch}|${totalOptions}|${hasActiveTag}`,
    onEscape: handleEscape,
  });

  if (totalOptions === 0) {
    return null;
  }

  const activeSearch = showSearch ? tagSearch.trim() : '';
  const normalizedQuery = activeSearch.replace(/^[#\s]+/, '').toLowerCase();
  const filteredTags = showSearch ? filterLedgerTags(displayedTags, tagSearch) : displayedTags;
  const showUntaggedInList =
    showUntaggedChip &&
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

  const triggerLabel = activeUntagged ? 'No tag' : activeTag ? `#${activeTag}` : 'All tags';

  const handleChooseAll = () => {
    if (activeUntagged) {
      onSelectUntagged(false);
    } else if (activeTag) {
      onSelectTag('');
    }
    closePopover(true);
  };

  const handleChooseTag = (tag: string) => {
    const isSame = !activeUntagged && activeTag === tag;
    onSelectTag(isSame ? '' : tag);
    closePopover(true);
  };

  const handleChooseUntagged = () => {
    onSelectUntagged(!activeUntagged);
    closePopover(true);
  };

  return (
    <div className="ledger-tag-control spending-tag-control">
      <button
        ref={triggerRef}
        type="button"
        className={`input ledger-filter-trigger spending-tag-trigger${hasActiveTag ? ' is-active' : ''}`}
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
          className="ledger-tag-popover"
          style={panelStyle}
        >
          <div className="ledger-tag-popover-head">
            <span className="ledger-date-section-label">Tags ({totalOptions})</span>
            {hasActiveTag && (
              <button type="button" className="btn btn-ghost btn-sm" onClick={handleChooseAll}>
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
          <div className="tag-chips" role="group" aria-label="Filter spending by tag">
            {activeSearch === '' && (
              <button
                type="button"
                className="chip"
                aria-pressed={!hasActiveTag}
                onClick={handleChooseAll}
              >
                All tags
              </button>
            )}
            {filteredTags.map((tag) => {
              const pressed = !activeUntagged && activeTag === tag;
              return (
                <button
                  key={tag}
                  type="button"
                  className="chip"
                  aria-pressed={pressed}
                  onClick={() => handleChooseTag(tag)}
                >
                  #{tag}
                </button>
              );
            })}
            {showUntaggedInList && (
              <button
                type="button"
                className="chip chip-untagged"
                aria-pressed={activeUntagged}
                onClick={handleChooseUntagged}
              >
                No tag
              </button>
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
