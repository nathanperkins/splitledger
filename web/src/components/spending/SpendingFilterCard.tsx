import type { SpendingScope } from '../../lib/spending';

export function SpendingExpensesToggle({
  sharedOnly,
  onChangeSharedOnly,
}: {
  sharedOnly: boolean;
  onChangeSharedOnly: (next: boolean) => void;
}) {
  return (
    <div className="spending-filter-group">
      <span className="spending-filter-label">Expenses</span>
      <div className="tag-chips" role="group" aria-label="Filter spending by expense type">
        <button
          type="button"
          className="chip"
          aria-pressed={!sharedOnly}
          onClick={() => onChangeSharedOnly(false)}
        >
          All expenses
        </button>
        <button
          type="button"
          className="chip"
          aria-pressed={sharedOnly}
          onClick={() => onChangeSharedOnly(true)}
        >
          Shared only
        </button>
      </div>
    </div>
  );
}

interface SpendingFilterCardProps {
  scope: SpendingScope;
  hasActiveFilter: boolean;
  involvedOnly: boolean;
  onChangeInvolvedOnly: (next: boolean) => void;
  sharedOnly: boolean;
  onChangeSharedOnly: (next: boolean) => void;
  displayedCategories: string[];
  activeCategory: string;
  onSelectCategory: (category: string) => void;
  showTagsFilterGroup: boolean;
  displayedTags: string[];
  activeTag: string;
  activeUntagged: boolean;
  showUntaggedChip: boolean;
  onSelectTag: (tag: string) => void;
  onSelectUntagged: (untagged: boolean) => void;
  onClearAllFilters: () => void;
}

export function SpendingFilterCard({
  scope,
  hasActiveFilter,
  involvedOnly,
  onChangeInvolvedOnly,
  sharedOnly,
  onChangeSharedOnly,
  displayedCategories,
  activeCategory,
  onSelectCategory,
  showTagsFilterGroup,
  displayedTags,
  activeTag,
  activeUntagged,
  showUntaggedChip,
  onSelectTag,
  onSelectUntagged,
  onClearAllFilters,
}: SpendingFilterCardProps) {
  return (
    <div className="card spending-filters-card stack-sm">
      <div className="flex-between">
        <span className="spending-filter-heading">Filter Breakdown</span>
        {hasActiveFilter && (
          <button type="button" className="btn btn-sm" onClick={onClearAllFilters}>
            Clear filters
          </button>
        )}
      </div>

      <SpendingExpensesToggle sharedOnly={sharedOnly} onChangeSharedOnly={onChangeSharedOnly} />

      {scope === 'group' && (
        <div className="spending-filter-group">
          <span className="spending-filter-label">Participation</span>
          <div className="tag-chips" role="group" aria-label="Filter group spending by involvement">
            <button
              type="button"
              className="chip"
              aria-pressed={!involvedOnly}
              onClick={() => onChangeInvolvedOnly(false)}
            >
              All group spending
            </button>
            <button
              type="button"
              className="chip"
              aria-pressed={involvedOnly}
              onClick={() => onChangeInvolvedOnly(true)}
            >
              Involving me
            </button>
          </div>
        </div>
      )}

      {displayedCategories.length > 0 && (
        <div className="spending-filter-group">
          <span className="spending-filter-label">Category</span>
          <div className="tag-chips" role="group" aria-label="Filter spending by category">
            {displayedCategories.map((cat) => {
              const pressed = activeCategory.toLowerCase() === cat.toLowerCase();
              return (
                <button
                  key={cat}
                  type="button"
                  className="chip chip-category"
                  aria-pressed={pressed}
                  onClick={() => onSelectCategory(pressed ? '' : cat)}
                >
                  {cat}
                </button>
              );
            })}
          </div>
        </div>
      )}

      {showTagsFilterGroup && (
        <div className="spending-filter-group">
          <span className="spending-filter-label">Tags</span>
          <div className="tag-chips" role="group" aria-label="Filter spending by tag">
            {displayedTags.map((tag) => {
              const pressed = !activeUntagged && activeTag === tag;
              return (
                <button
                  key={tag}
                  type="button"
                  className="chip"
                  aria-pressed={pressed}
                  onClick={() => onSelectTag(pressed ? '' : tag)}
                >
                  #{tag}
                </button>
              );
            })}
            {showUntaggedChip && (
              <button
                type="button"
                className="chip chip-untagged"
                aria-pressed={activeUntagged}
                onClick={() => onSelectUntagged(!activeUntagged)}
              >
                No tag
              </button>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
