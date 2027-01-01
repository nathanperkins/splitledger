import { useCallback, useId, useRef, useState } from 'react';
import {
  filterLedgerTags,
  getEffectiveLedgerTags,
  shouldShowLedgerTagSearch,
} from '../../lib/ledgerTagFilter';
import { useAnchoredPopover } from './useAnchoredPopover';

const TAG_PANEL_WIDTH = 340;
const TAG_ESTIMATED_PANEL_HEIGHT = 280;

interface LedgerTagFilterControlProps {
  groupId?: string;
  activeTag: string;
  onTagChange: (tag: string) => void;
  availableTags: string[];
}

export function LedgerTagFilterControl({
  groupId,
  activeTag,
  onTagChange,
  availableTags,
}: LedgerTagFilterControlProps) {
  const effectiveTags = getEffectiveLedgerTags(availableTags, activeTag);
  const hasTags = effectiveTags.length > 0;
  const hasRealTags = getEffectiveLedgerTags(availableTags, 'all').length > 0;
  const normalizedActiveTag = activeTag.trim();
  const hasActiveTag = normalizedActiveTag !== '' && normalizedActiveTag !== 'all';
  const showSearch = shouldShowLedgerTagSearch(effectiveTags.length);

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
    repositionKey: `${tagSearch}|${effectiveTags.length}|${hasActiveTag}`,
    onEscape: handleEscape,
  });

  if (!hasTags) {
    return null;
  }

  const activeSearch = showSearch ? tagSearch.trim() : '';
  const filteredTags = showSearch ? filterLedgerTags(effectiveTags, tagSearch) : effectiveTags;
  const liveMessage = !showSearch
    ? ''
    : activeSearch === ''
      ? `Showing all ${effectiveTags.length} tags`
      : filteredTags.length === 0
        ? `No tags matching “${activeSearch}”.`
        : `${filteredTags.length} of ${effectiveTags.length} tags`;

  const focusAfterClear = () => {
    if (hasRealTags && triggerRef.current) {
      triggerRef.current.focus();
    } else {
      document.getElementById('ledger-search')?.focus();
    }
  };

  const handleSelect = (nextTag: string) => {
    const isClearing = nextTag === 'all';
    onTagChange(nextTag);
    closePopover(!isClearing);
    if (isClearing) {
      focusAfterClear();
    }
  };

  const handleClear = () => {
    onTagChange('all');
    closePopover(false);
    focusAfterClear();
  };

  return (
    <div className="ledger-tag-control">
      <button
        ref={triggerRef}
        type="button"
        className={`input ledger-filter-trigger ledger-tag-trigger${hasActiveTag ? ' is-active' : ''}`}
        aria-expanded={open}
        aria-haspopup="dialog"
        aria-controls={open ? popoverId : undefined}
        aria-label={hasActiveTag ? `#${normalizedActiveTag}, tag filter` : undefined}
        onClick={() => (open ? closePopover(false) : setOpen(true))}
      >
        <span className="ledger-filter-trigger-text">
          {hasActiveTag ? `#${normalizedActiveTag}` : 'All tags'}
        </span>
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
            <span className="ledger-date-section-label">Tags ({effectiveTags.length})</span>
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
                  {filteredTags.length} of {effectiveTags.length}
                </span>
              )}
            </div>
          )}
          <div className="tag-chips" role="group" aria-label="Filter by tag">
            {activeSearch === '' && (
              <button
                type="button"
                className="chip"
                aria-pressed={!hasActiveTag}
                onClick={() => handleSelect('all')}
              >
                #all
              </button>
            )}
            {filteredTags.map((tag) => (
              <button
                key={tag}
                type="button"
                className="chip"
                aria-pressed={normalizedActiveTag === tag}
                onClick={() => handleSelect(normalizedActiveTag === tag ? 'all' : tag)}
              >
                #{tag}
              </button>
            ))}
          </div>
          {showSearch && (
            <p
              className={filteredTags.length === 0 ? 'tag-filter-empty' : 'visually-hidden'}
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
