import { useEffect, useMemo, useRef, useState } from 'react';
import {
  api,
  type ActivityActorOptionDTO,
  type ActivityLogDTO,
  type GroupMemberDTO,
  type SettlementDTO,
} from '../../api/client';
import { currentTimeZoneId } from '../../lib/dates';
import {
  ACTIVITY_CATEGORY_OPTIONS,
  DEFAULT_ACTIVITY_FILTERS,
  buildActivityQueryKey,
  formatActivityLiveStatus,
  hasActiveActivityFilters,
  type ActivityFilterState,
} from '../../lib/activityFilter';
import { groupActivities } from '../../lib/activityGrouping';
import type { CheckpointItem } from './activityFormatters';

interface UseActivityFeedParams {
  groupId: string;
  refreshTick: number;
  groupCurrency: string;
  members: GroupMemberDTO[];
  openSettlements: SettlementDTO[];
  checkpoints: CheckpointItem[];
}

export function useActivityFeed({
  groupId,
  refreshTick,
  groupCurrency,
  members,
  openSettlements,
  checkpoints,
}: UseActivityFeedParams) {
  const [filters, setFilters] = useState<ActivityFilterState>(DEFAULT_ACTIVITY_FILTERS);
  const [debouncedQuery, setDebouncedQuery] = useState('');
  const searchInputRef = useRef<HTMLInputElement>(null);

  const [activities, setActivities] = useState<ActivityLogDTO[]>([]);
  const [loading, setLoading] = useState(true);
  const [hasLoadedOnce, setHasLoadedOnce] = useState(false);
  const hasLoadedOnceRef = useRef(false);
  const [loadedQueryKey, setLoadedQueryKey] = useState('');
  const lastRequestedQueryKeyRef = useRef('');
  const [loadingMore, setLoadingMore] = useState(false);
  const [loadMoreError, setLoadMoreError] = useState('');
  const [retryTick, setRetryTick] = useState(0);
  const [error, setError] = useState('');
  const [hasMore, setHasMore] = useState(false);
  const [nextCursor, setNextCursor] = useState<{
    beforeCreatedAt: string;
    beforeId: string;
  } | null>(null);
  const [totalCount, setTotalCount] = useState(0);
  const [serverActorOptions, setServerActorOptions] = useState<ActivityActorOptionDTO[]>([]);
  const [serverMonthOptions, setServerMonthOptions] = useState<string[]>([]);
  const [hasOtherCategory, setHasOtherCategory] = useState(false);
  const [lastResponseFiltered, setLastResponseFiltered] = useState(false);
  const loadMoreAbortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    const trimmed = filters.query.trim();
    if (trimmed === debouncedQuery) {
      return;
    }
    if (trimmed === '') {
      setDebouncedQuery('');
      return;
    }
    const timer = window.setTimeout(() => {
      setDebouncedQuery(trimmed);
    }, 200);
    return () => window.clearTimeout(timer);
  }, [filters.query, debouncedQuery]);

  useEffect(() => {
    if (!groupId) {
      return;
    }
    loadMoreAbortRef.current?.abort();
    loadMoreAbortRef.current = null;
    setLoadingMore(false);
    setLoadMoreError('');

    const requestIsFiltered =
      debouncedQuery !== '' ||
      filters.category !== 'all' ||
      filters.actorId !== 'all' ||
      filters.month !== 'all' ||
      filters.source !== 'all';

    const requestKey = buildActivityQueryKey(groupId, {
      query: debouncedQuery,
      category: filters.category,
      actorId: filters.actorId,
      month: filters.month,
      source: filters.source,
    });
    const isSilentRefresh =
      hasLoadedOnceRef.current && lastRequestedQueryKeyRef.current === requestKey;
    lastRequestedQueryKeyRef.current = requestKey;

    const controller = new AbortController();
    if (!isSilentRefresh) {
      setLoading(true);
      setError('');
    }
    api
      .getActivity(
        groupId,
        {
          limit: 50,
          q: debouncedQuery || undefined,
          category: filters.category !== 'all' ? filters.category : undefined,
          actorUserId: filters.actorId !== 'all' ? filters.actorId : undefined,
          month: filters.month !== 'all' ? filters.month : undefined,
          source: filters.source !== 'all' ? filters.source : undefined,
          tz: currentTimeZoneId(),
        },
        controller.signal,
      )
      .then((res) => {
        if (controller.signal.aborted) {
          return;
        }
        setActivities(res.activities);
        setHasMore(res.has_more);
        setNextCursor(
          res.has_more && res.next_before_created_at && res.next_before_id
            ? {
                beforeCreatedAt: res.next_before_created_at,
                beforeId: res.next_before_id,
              }
            : null,
        );
        setTotalCount(res.total_count);
        setServerActorOptions(res.actor_options);
        setServerMonthOptions(res.month_options);
        setHasOtherCategory(res.has_other_category);
        setLastResponseFiltered(requestIsFiltered);
        setLoadedQueryKey(requestKey);
        setError('');
        hasLoadedOnceRef.current = true;
        setHasLoadedOnce(true);
        setLoading(false);
      })
      .catch((err) => {
        if (controller.signal.aborted) {
          return;
        }
        if (!isSilentRefresh) {
          lastRequestedQueryKeyRef.current = '';
          setError(err instanceof Error ? err.message : 'Failed to load activity log.');
          hasLoadedOnceRef.current = true;
          setHasLoadedOnce(true);
          setLoading(false);
        }
      });
    return () => {
      controller.abort();
    };
  }, [
    groupId,
    refreshTick,
    retryTick,
    debouncedQuery,
    filters.category,
    filters.actorId,
    filters.month,
    filters.source,
  ]);

  useEffect(() => {
    return () => {
      loadMoreAbortRef.current?.abort();
    };
  }, []);

  const memberNames = useMemo(() => {
    const map = new Map<string, string>();
    for (const m of members) {
      map.set(m.id, m.name);
    }
    for (const opt of serverActorOptions) {
      if (!map.has(opt.id) && opt.name) {
        map.set(opt.id, opt.name);
      }
    }
    return map;
  }, [members, serverActorOptions]);

  const membersById = useMemo(() => {
    const map = new Map<string, GroupMemberDTO>();
    for (const m of members) {
      map.set(m.id, m);
    }
    return map;
  }, [members]);

  const settlementsById = useMemo(() => {
    const map = new Map<string, SettlementDTO>();
    for (const st of openSettlements) {
      map.set(st.id, st);
    }
    return map;
  }, [openSettlements]);

  const checkpointsBySettlementId = useMemo(() => {
    const map = new Map<string, CheckpointItem[]>();
    for (const cp of checkpoints) {
      const list = map.get(cp.settlement_id) ?? [];
      list.push(cp);
      map.set(cp.settlement_id, list);
    }
    return map;
  }, [checkpoints]);

  const categoryOptions = useMemo(() => {
    if (!hasOtherCategory && filters.category !== 'other') {
      return [...ACTIVITY_CATEGORY_OPTIONS];
    }
    return [...ACTIVITY_CATEGORY_OPTIONS, { value: 'other' as const, label: 'Other' }];
  }, [hasOtherCategory, filters.category]);

  const memberOptions = useMemo(() => {
    const options =
      serverActorOptions.length > 0
        ? serverActorOptions.map((opt) => ({
            id: opt.id,
            name: opt.name,
            isHistorical: opt.is_historical,
          }))
        : members.map((m) => ({
            id: m.id,
            name: m.name.trim() || m.id,
            isHistorical: false,
          }));
    if (filters.actorId !== 'all' && !options.some((opt) => opt.id === filters.actorId)) {
      return [
        ...options,
        {
          id: filters.actorId,
          name: memberNames.get(filters.actorId) ?? filters.actorId,
          isHistorical: true,
        },
      ];
    }
    return options;
  }, [serverActorOptions, members, filters.actorId, memberNames]);

  const monthOptions = useMemo(() => {
    if (filters.month !== 'all' && !serverMonthOptions.includes(filters.month)) {
      return [filters.month, ...serverMonthOptions].sort((a, b) => b.localeCompare(a));
    }
    return serverMonthOptions;
  }, [serverMonthOptions, filters.month]);

  const feedEntries = useMemo(
    () =>
      groupActivities(activities, {
        members: memberNames,
        groupCurrency,
      }),
    [activities, memberNames, groupCurrency],
  );

  const isFiltered = hasActiveActivityFilters(filters);
  const currentQueryKey = buildActivityQueryKey(groupId, filters);
  const isQueryPending = Boolean(groupId) && currentQueryKey !== loadedQueryKey;
  const isUpdating = loading || (isQueryPending && !error);

  const resetFilters = () => {
    setFilters(DEFAULT_ACTIVITY_FILTERS);
    setDebouncedQuery('');
    searchInputRef.current?.focus();
  };

  const handleLoadMore = () => {
    if (!nextCursor || loadingMore || loading || isQueryPending) {
      return;
    }
    loadMoreAbortRef.current?.abort();
    const controller = new AbortController();
    loadMoreAbortRef.current = controller;
    setLoadingMore(true);
    setLoadMoreError('');
    api
      .getActivity(
        groupId,
        {
          limit: 50,
          beforeCreatedAt: nextCursor.beforeCreatedAt,
          beforeId: nextCursor.beforeId,
          q: debouncedQuery || undefined,
          category: filters.category !== 'all' ? filters.category : undefined,
          actorUserId: filters.actorId !== 'all' ? filters.actorId : undefined,
          month: filters.month !== 'all' ? filters.month : undefined,
          source: filters.source !== 'all' ? filters.source : undefined,
          tz: currentTimeZoneId(),
        },
        controller.signal,
      )
      .then((res) => {
        if (controller.signal.aborted) {
          return;
        }
        setActivities((prev) => {
          const seen = new Set(prev.map((item) => item.id));
          const appended = res.activities.filter((item) => !seen.has(item.id));
          return [...prev, ...appended];
        });
        setHasMore(res.has_more);
        setNextCursor(
          res.has_more && res.next_before_created_at && res.next_before_id
            ? {
                beforeCreatedAt: res.next_before_created_at,
                beforeId: res.next_before_id,
              }
            : null,
        );
        setTotalCount(res.total_count);
        setServerActorOptions(res.actor_options);
        setServerMonthOptions(res.month_options);
        setHasOtherCategory(res.has_other_category);
        setLoadingMore(false);
      })
      .catch((err) => {
        if (controller.signal.aborted) {
          return;
        }
        setLoadMoreError(err instanceof Error ? err.message : 'Failed to load older activity.');
        setLoadingMore(false);
      });
  };

  const liveStatusMessage = formatActivityLiveStatus({
    loading,
    isQueryPending,
    error,
    isFiltered,
    hasMore,
    activitiesLength: activities.length,
    totalCount,
  });

  return {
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
  };
}
