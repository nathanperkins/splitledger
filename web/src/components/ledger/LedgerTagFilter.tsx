import { useId, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';
import {
  filterLedgerTags,
  getEffectiveLedgerTags,
  shouldShowLedgerTagSearch,
} from '../../lib/ledgerTagFilter';

interface LedgerTagFilterProps {
  groupId?: string;
  activeTag: string;
  onTagChange: (tag: string) => void;
  availableTags: string[];
  rightSlot?: ReactNode;
}

export function LedgerTagFilter({
  groupId,
  activeTag,
  onTagChange,
  availableTags,
  rightSlot,
}: LedgerTagFilterProps) {
  const effectiveTags = getEffectiveLedgerTags(availableTags, activeTag);
  const hasTags = effectiveTags.length > 0;
  const hasRealTags = getEffectiveLedgerTags(availableTags, 'all').length > 0;
  const normalizedActiveTag = activeTag.trim();
  const hasActiveTag = normalizedActiveTag !== '' && normalizedActiveTag !== 'all';
  const showSearch = shouldShowLedgerTagSearch(effectiveTags.length);

  const [lastGroupId, setLastGroupId] = useState(groupId);
  const [tagsExpanded, setTagsExpanded] = useState(false);
  const [tagSearch, setTagSearch] = useState('');

  if (lastGroupId !== groupId) {
    setLastGroupId(groupId);
    setTagsExpanded(false);
    setTagSearch('');
  } else if (!showSearch && tagSearch !== '') {
    setTagSearch('');
  }

  const toggleRef = useRef<HTMLButtonElement>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const panelId = useId();
  const searchInputId = useId();

  if (!hasTags && !rightSlot) {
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

  const handleToggle = () => {
    if (tagsExpanded) {
      setTagSearch('');
      setTagsExpanded(false);
    } else {
      setTagsExpanded(true);
    }
  };

  const handleClearActive = () => {
    onTagChange('all');
    if (hasRealTags && toggleRef.current) {
      toggleRef.current.focus();
    } else {
      document.getElementById('ledger-search')?.focus();
    }
  };

  const handlePanelKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== 'Escape') {
      return;
    }
    if (document.activeElement === searchInputRef.current && tagSearch !== '') {
      e.preventDefault();
      setTagSearch('');
      return;
    }
    e.preventDefault();
    setTagSearch('');
    setTagsExpanded(false);
    toggleRef.current?.focus();
  };

  return (
    <>
      <div className="tag-row">
        {hasTags && (
          <div className="tag-row-left">
            <button
              ref={toggleRef}
              type="button"
              className={`chip tag-disclosure-btn${hasActiveTag ? ' has-active-tag' : ''}`}
              aria-expanded={tagsExpanded}
              aria-controls={tagsExpanded ? panelId : undefined}
              onClick={handleToggle}
            >
              Tags ({effectiveTags.length}){' '}
              <span className="tag-disclosure-caret" aria-hidden="true">
                {tagsExpanded ? '▴' : '▾'}
              </span>
            </button>
            {hasActiveTag && (
              <button
                type="button"
                className="chip is-active tag-active-clear-chip"
                aria-label={`#${normalizedActiveTag}, clear tag filter`}
                onClick={handleClearActive}
              >
                #{normalizedActiveTag}{' '}
                <span className="tag-clear-x" aria-hidden="true">
                  ×
                </span>
              </button>
            )}
          </div>
        )}
        {rightSlot && <div className="tag-row-right">{rightSlot}</div>}
      </div>

      {hasTags && tagsExpanded && (
        <div id={panelId} className="tag-disclosure-panel" onKeyDown={handlePanelKeyDown}>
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
                onClick={() => onTagChange('all')}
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
                onClick={() => onTagChange(normalizedActiveTag === tag ? 'all' : tag)}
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
    </>
  );
}
