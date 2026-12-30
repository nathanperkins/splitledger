import { Fragment, useRef, useState } from 'react';
import type { ActivityLogDTO, GroupMemberDTO, SettlementDTO } from '../../api/client';
import { getEventYearMonth } from '../../lib/dates';
import { MonthDivider } from '../ui/DateBadge';
import type { CheckpointItem } from './activityFormatters';
import { ActivityFilterBar } from './ActivityFilterBar';
import { ActivityGroupCard, ActivityRow } from './ActivityFeedEntries';
import { useActivityFeed } from './useActivityFeed';

interface ActivityViewProps {
  groupId: string;
  refreshTick?: number;
  groupCurrency?: string;
  members: GroupMemberDTO[];
  openSettlements: SettlementDTO[];
  checkpoints: CheckpointItem[];
  onRestore: (activity: ActivityLogDTO) => Promise<void>;
  onOpenExpense: (expenseId: string) => void;
  onOpenSettlement: (checkpointId: string) => void;
  onViewLedger: () => void;
  onViewRecurring: () => void;
  onOpenRecurring?: (ruleId: string) => void;
  offline?: boolean;
}

export function ActivityView({
  groupId,
  refreshTick = 0,
  groupCurrency = 'USD',
  members,
  openSettlements,
  checkpoints,
  onRestore,
  onOpenExpense,
  onOpenSettlement,
  onViewLedger,
  onViewRecurring,
  onOpenRecurring,
  offline = false,
}: ActivityViewProps) {
  const [restoringIds, setRestoringIds] = useState<Set<string>>(() => new Set());
  const restoringIdsRef = useRef<Set<string>>(new Set());
  const [restoreError, setRestoreError] = useState('');
  const [expandedIds, setExpandedIds] = useState<Set<string>>(() => new Set());
  const [expandedGroupKeys, setExpandedGroupKeys] = useState<Set<string>>(() => new Set());
  const [showAllChangesIds, setShowAllChangesIds] = useState<Set<string>>(() => new Set());

  const {
    filters,
    setFilters,
    searchInputRef,
    activities,
    loading,
    hasLoadedOnce,
    loadingMore,
    loadMoreError,
    setRetryTick,
    error,
    hasMore,
    totalCount,
    lastResponseFiltered,
    memberNames,
    membersById,
    settlementsById,
    checkpointsBySettlementId,
    categoryOptions,
    memberOptions,
    monthOptions,
    feedEntries,
    isFiltered,
    isUpdating,
    liveStatusMessage,
    resetFilters,
    handleLoadMore,
  } = useActivityFeed({
    groupId,
    refreshTick,
    groupCurrency,
    members,
    openSettlements,
    checkpoints,
  });

  if (!hasLoadedOnce && loading) {
    return (
      <section className="card">
        <p className="muted" style={{ margin: 0 }}>
          Loading activity log…
        </p>
      </section>
    );
  }

  if (!hasLoadedOnce && error) {
    return (
      <div className="alert alert-danger" role="alert">
        {error}
      </div>
    );
  }

  if (!isFiltered && !lastResponseFiltered && activities.length === 0 && !loading && !error) {
    return <div className="empty-cycle">No activity recorded yet in this group.</div>;
  }

  const toggleExpanded = (id: string) => {
    setExpandedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      return next;
    });
  };

  const toggleGroupExpanded = (groupKey: string) => {
    setExpandedGroupKeys((prev) => {
      const next = new Set(prev);
      if (next.has(groupKey)) {
        next.delete(groupKey);
      } else {
        next.add(groupKey);
      }
      return next;
    });
  };

  const toggleShowAllChanges = (id: string) => {
    setShowAllChangesIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      return next;
    });
  };

  const handleRestoreClick = async (activity: ActivityLogDTO) => {
    if (restoringIdsRef.current.has(activity.id)) {
      return;
    }
    restoringIdsRef.current.add(activity.id);
    setRestoringIds(new Set(restoringIdsRef.current));
    setRestoreError('');
    try {
      await onRestore(activity);
    } catch (err) {
      setRestoreError(err instanceof Error ? err.message : 'Failed to restore item.');
    } finally {
      restoringIdsRef.current.delete(activity.id);
      setRestoringIds(new Set(restoringIdsRef.current));
    }
  };

  const rowProps = {
    groupId,
    groupCurrency,
    memberNames,
    membersById,
    totalMemberCount: members.length,
    settlementsById,
    checkpointsBySettlementId,
    restoringIds,
    expandedIds,
    showAllChangesIds,
    offline,
    onRestoreClick: handleRestoreClick,
    onToggleExpanded: toggleExpanded,
    onToggleShowAllChanges: toggleShowAllChanges,
    onOpenExpense,
    onOpenSettlement,
    onViewLedger,
    onViewRecurring,
    onOpenRecurring,
  };

  return (
    <section className="stack-sm" aria-label="Group activity log">
      <ActivityFilterBar
        filters={filters}
        setFilters={setFilters}
        searchInputRef={searchInputRef}
        memberOptions={memberOptions}
        monthOptions={monthOptions}
        categoryOptions={categoryOptions}
        liveStatusMessage={liveStatusMessage}
        isFiltered={isFiltered}
        hasMore={hasMore}
        activitiesLength={activities.length}
        totalCount={totalCount}
        onResetFilters={resetFilters}
      />

      <div className="section-label">
        <span>Recent Activity</span>
      </div>
      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}
      {restoreError && (
        <div className="alert alert-danger" role="alert">
          {restoreError}
        </div>
      )}
      <div className="stack-sm" aria-busy={isUpdating}>
        {loading && activities.length === 0 ? (
          <section className="card">
            <p className="muted" style={{ margin: 0 }}>
              Loading activity log…
            </p>
          </section>
        ) : error && activities.length === 0 ? (
          <div className="empty-cycle activity-empty-filtered">
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => setRetryTick((prev) => prev + 1)}
            >
              Retry
            </button>
          </div>
        ) : activities.length === 0 ? (
          <div className="empty-cycle activity-empty-filtered">
            <p style={{ margin: 0 }}>No activity matches your current filters.</p>
            <button type="button" className="btn btn-sm" onClick={resetFilters}>
              Reset filters
            </button>
          </div>
        ) : (
          (() => {
            let prevYearMonth = '';
            return feedEntries.map((entry) => {
              const entryDate =
                entry.kind === 'group' ? entry.newest_created_at : entry.item.created_at;
              const ym = getEventYearMonth(entryDate);
              const showMonthDivider = ym !== '' && ym !== prevYearMonth;
              if (ym) {
                prevYearMonth = ym;
              }

              if (entry.kind === 'single') {
                return (
                  <Fragment key={entry.key}>
                    {showMonthDivider && <MonthDivider yearMonth={ym} />}
                    <ActivityRow {...rowProps} activity={entry.item} />
                  </Fragment>
                );
              }

              return (
                <Fragment key={entry.key}>
                  {showMonthDivider && <MonthDivider yearMonth={ym} />}
                  <ActivityGroupCard
                    {...rowProps}
                    entry={entry}
                    isGroupExpanded={expandedGroupKeys.has(entry.key)}
                    onToggleGroupExpanded={toggleGroupExpanded}
                  />
                </Fragment>
              );
            });
          })()
        )}
        {hasMore && !loading && (
          <div className="activity-load-more-wrap">
            {loadMoreError && (
              <div className="alert alert-danger" role="alert">
                {loadMoreError}
              </div>
            )}
            <button
              type="button"
              className="btn btn-sm"
              disabled={loadingMore}
              onClick={handleLoadMore}
            >
              {loadingMore ? 'Loading older activity…' : 'Load older activity'}
            </button>
          </div>
        )}
      </div>
    </section>
  );
}
