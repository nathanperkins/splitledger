import type { Dispatch, RefObject, SetStateAction } from 'react';
import { formatYearMonth } from '../../lib/dates';
import {
  ACTIVITY_SOURCE_OPTIONS,
  type ActivityCategory,
  type ActivityFilterState,
} from '../../lib/activityFilter';

interface ActivityCategoryOption {
  value: ActivityCategory;
  label: string;
}

interface ActivityMemberOption {
  id: string;
  name: string;
  isHistorical: boolean;
}

interface ActivityFilterBarProps {
  filters: ActivityFilterState;
  setFilters: Dispatch<SetStateAction<ActivityFilterState>>;
  searchInputRef: RefObject<HTMLInputElement | null>;
  memberOptions: ActivityMemberOption[];
  monthOptions: string[];
  categoryOptions: ActivityCategoryOption[];
  liveStatusMessage: string;
  isFiltered: boolean;
  hasMore: boolean;
  activitiesLength: number;
  totalCount: number;
  onResetFilters: () => void;
}

export function ActivityFilterBar({
  filters,
  setFilters,
  searchInputRef,
  memberOptions,
  monthOptions,
  categoryOptions,
  liveStatusMessage,
  isFiltered,
  hasMore,
  activitiesLength,
  totalCount,
  onResetFilters,
}: ActivityFilterBarProps) {
  return (
    <div className="filter-bar activity-filter-bar" role="search" aria-label="Filter activity log">
      <div className="filter-top-row activity-filter-controls">
        <label htmlFor="activity-search" className="visually-hidden">
          Search activity
        </label>
        <input
          ref={searchInputRef}
          id="activity-search"
          type="search"
          className="input search-input"
          placeholder="Search summaries, members, or details…"
          value={filters.query}
          onChange={(e) =>
            setFilters((prev) => ({ ...prev, query: e.target.value }))
          }
        />
        <label htmlFor="activity-member-filter" className="visually-hidden">
          Filter by member
        </label>
        <select
          id="activity-member-filter"
          aria-label="Filter by member"
          className="input activity-filter-select"
          value={filters.actorId}
          onChange={(e) =>
            setFilters((prev) => ({ ...prev, actorId: e.target.value }))
          }
        >
          <option value="all">All members</option>
          {memberOptions.map((opt) => (
            <option key={opt.id} value={opt.id}>
              {opt.isHistorical ? `${opt.name} (former)` : opt.name}
            </option>
          ))}
        </select>
        <label htmlFor="activity-month-filter" className="visually-hidden">
          Filter by month
        </label>
        <select
          id="activity-month-filter"
          aria-label="Filter by month"
          className="input activity-filter-select"
          value={filters.month}
          onChange={(e) =>
            setFilters((prev) => ({ ...prev, month: e.target.value }))
          }
        >
          <option value="all">All months</option>
          {monthOptions.map((ym) => (
            <option key={ym} value={ym}>
              {formatYearMonth(ym)}
            </option>
          ))}
        </select>
      </div>

      <div className="tag-row activity-category-row">
        <div className="tag-chips" role="group" aria-label="Filter by event type">
          {categoryOptions.map((cat) => (
            <button
              key={cat.value}
              type="button"
              className="chip"
              aria-pressed={filters.category === cat.value}
              onClick={() =>
                setFilters((prev) => ({ ...prev, category: cat.value }))
              }
            >
              {cat.label}
            </button>
          ))}
        </div>
        <div
          className="activity-source-filter"
          role="group"
          aria-label="Filter by source"
        >
          <span className="activity-source-label" aria-hidden="true">
            Source
          </span>
          <div className="activity-source-track">
            {ACTIVITY_SOURCE_OPTIONS.map((opt) => (
              <button
                key={opt.value}
                type="button"
                className="chip activity-source-chip"
                aria-pressed={filters.source === opt.value}
                onClick={() =>
                  setFilters((prev) => ({ ...prev, source: opt.value }))
                }
              >
                {opt.label}
              </button>
            ))}
          </div>
        </div>
        <span className="visually-hidden" role="status" aria-live="polite">
          {liveStatusMessage}
        </span>
        {(isFiltered || hasMore) && (
          <div className="activity-filter-status">
            <span className="open-sum-badge tabular" aria-hidden="true">
              {activitiesLength} of {totalCount}
            </span>
            {isFiltered && (
              <button
                type="button"
                className="btn btn-sm"
                onClick={onResetFilters}
              >
                Clear filters
              </button>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
