import { useCallback, useRef, useState, type MutableRefObject } from 'react';
import { currentYear, currentYearMonth, currentYearQuarter } from '../../lib/dates';
import {
  parseValidYear,
  parseValidYearMonth,
  parseValidYearQuarter,
  type AppRoute,
} from '../../lib/router';
import {
  normalizeSpendingCategories,
  normalizeSpendingTags,
  type SpendingPeriod,
  type SpendingScope,
} from '../../lib/spending';
import type { ActiveTab, NavigateFn } from './shellHelpers';

export interface SpendingRoutePatch {
  period?: SpendingPeriod | null;
  month?: string | null;
  quarter?: string | null;
  year?: string | null;
  scope?: SpendingScope | null;
  categories?: string[] | null;
  tags?: string[] | null;
  untagged?: boolean | null;
  involvedOnly?: boolean | null;
  sharedOnly?: boolean | null;
}

interface UseSpendingNavigationParams {
  initialRoute: AppRoute;
  activeGroupIdRef: MutableRefObject<string | null>;
  tabRef: MutableRefObject<ActiveTab>;
  navigate: NavigateFn;
}

export function useSpendingNavigation({
  initialRoute,
  activeGroupIdRef,
  tabRef,
  navigate,
}: UseSpendingNavigationParams) {
  const [spendingPeriod, setSpendingPeriod] = useState<SpendingPeriod>(() =>
    initialRoute.kind === 'tab' && initialRoute.tab === 'spending' && initialRoute.period
      ? initialRoute.period
      : 'month',
  );
  const [spendingMonth, setSpendingMonth] = useState(() =>
    initialRoute.kind === 'tab' && initialRoute.tab === 'spending' && initialRoute.month
      ? initialRoute.month
      : currentYearMonth(),
  );
  const [spendingQuarter, setSpendingQuarter] = useState(() =>
    initialRoute.kind === 'tab' && initialRoute.tab === 'spending' && initialRoute.quarter
      ? initialRoute.quarter
      : currentYearQuarter(),
  );
  const [spendingYear, setSpendingYear] = useState(() =>
    initialRoute.kind === 'tab' && initialRoute.tab === 'spending' && initialRoute.year
      ? initialRoute.year
      : currentYear(),
  );
  const [spendingScope, setSpendingScope] = useState<SpendingScope>(() =>
    initialRoute.kind === 'tab' &&
    initialRoute.tab === 'spending' &&
    initialRoute.scope === 'my_share'
      ? 'my_share'
      : 'group',
  );
  const [spendingInvolvedOnly, setSpendingInvolvedOnly] = useState(
    () =>
      initialRoute.kind === 'tab' &&
      initialRoute.tab === 'spending' &&
      initialRoute.scope !== 'my_share' &&
      Boolean(initialRoute.involvedOnly),
  );
  const [spendingSharedOnly, setSpendingSharedOnly] = useState(
    () =>
      initialRoute.kind === 'tab' &&
      initialRoute.tab === 'spending' &&
      Boolean(initialRoute.sharedOnly),
  );
  const [spendingCategories, setSpendingCategories] = useState<string[]>(() =>
    initialRoute.kind === 'tab' && initialRoute.tab === 'spending' && initialRoute.categories
      ? normalizeSpendingCategories(initialRoute.categories)
      : [],
  );
  const [spendingTags, setSpendingTags] = useState<string[]>(() =>
    initialRoute.kind === 'tab' && initialRoute.tab === 'spending' && initialRoute.tags
      ? normalizeSpendingTags(initialRoute.tags)
      : [],
  );
  const [spendingUntagged, setSpendingUntagged] = useState(
    () =>
      initialRoute.kind === 'tab' &&
      initialRoute.tab === 'spending' &&
      Boolean(initialRoute.untagged),
  );
  const [spendingTrendMonths, setSpendingTrendMonths] = useState<3 | 6 | 12>(3);

  const spendingPeriodRef = useRef<SpendingPeriod>(spendingPeriod);
  spendingPeriodRef.current = spendingPeriod;
  const spendingMonthRef = useRef<string>(spendingMonth);
  spendingMonthRef.current = spendingMonth;
  const spendingQuarterRef = useRef<string>(spendingQuarter);
  spendingQuarterRef.current = spendingQuarter;
  const spendingYearRef = useRef<string>(spendingYear);
  spendingYearRef.current = spendingYear;
  const spendingScopeRef = useRef<SpendingScope>(spendingScope);
  spendingScopeRef.current = spendingScope;
  const spendingInvolvedOnlyRef = useRef(spendingInvolvedOnly);
  spendingInvolvedOnlyRef.current = spendingInvolvedOnly;
  const spendingSharedOnlyRef = useRef(spendingSharedOnly);
  spendingSharedOnlyRef.current = spendingSharedOnly;
  const spendingCategoriesRef = useRef(spendingCategories);
  spendingCategoriesRef.current = spendingCategories;
  const spendingTagsRef = useRef(spendingTags);
  spendingTagsRef.current = spendingTags;
  const spendingUntaggedRef = useRef(spendingUntagged);
  spendingUntaggedRef.current = spendingUntagged;

  const buildSpendingRoute = useCallback(
    (
      groupId: string,
      overrides?: {
        period?: SpendingPeriod;
        month?: string;
        quarter?: string;
        year?: string;
        scope?: SpendingScope;
        categories?: string[];
        tags?: string[];
        untagged?: boolean;
        involvedOnly?: boolean;
        sharedOnly?: boolean;
      },
    ): AppRoute => {
      const period = overrides?.period ?? spendingPeriodRef.current;
      const month = overrides?.month ?? spendingMonthRef.current;
      const quarter = overrides?.quarter ?? spendingQuarterRef.current;
      const year = overrides?.year ?? spendingYearRef.current;
      const scope = overrides?.scope ?? spendingScopeRef.current;
      const sharedOnly = overrides?.sharedOnly ?? spendingSharedOnlyRef.current;
      const categories = normalizeSpendingCategories(
        overrides?.categories ?? spendingCategoriesRef.current,
      );
      const tags = normalizeSpendingTags(overrides?.tags ?? spendingTagsRef.current);
      const untagged =
        overrides !== undefined && 'untagged' in overrides
          ? Boolean(overrides.untagged)
          : spendingUntaggedRef.current;
      const involvedOnly =
        scope === 'my_share' ? false : (overrides?.involvedOnly ?? spendingInvolvedOnlyRef.current);
      const hasNonDefaultMonth = period === 'month' && month !== currentYearMonth();
      const hasNonDefaultQuarter = period === 'quarter' && quarter !== currentYearQuarter();
      const hasNonDefaultYear = period === 'year' && year !== currentYear();
      return {
        kind: 'tab',
        groupId,
        tab: 'spending',
        ...(period !== 'month' ? { period } : {}),
        ...(hasNonDefaultMonth ? { month } : {}),
        ...(hasNonDefaultQuarter ? { quarter } : {}),
        ...(hasNonDefaultYear ? { year } : {}),
        ...(scope === 'my_share' ? { scope } : {}),
        ...(categories.length > 0 ? { categories } : {}),
        ...(tags.length > 0 ? { tags } : {}),
        ...(untagged ? { untagged: true } : {}),
        ...(involvedOnly ? { involvedOnly: true } : {}),
        ...(sharedOnly ? { sharedOnly: true } : {}),
      };
    },
    [],
  );

  const resetSpendingFilters = useCallback(() => {
    setSpendingPeriod('month');
    setSpendingMonth(currentYearMonth());
    setSpendingQuarter(currentYearQuarter());
    setSpendingYear(currentYear());
    setSpendingScope('group');
    setSpendingInvolvedOnly(false);
    setSpendingSharedOnly(false);
    setSpendingCategories([]);
    spendingTagsRef.current = [];
    setSpendingTags([]);
    spendingUntaggedRef.current = false;
    setSpendingUntagged(false);
  }, []);

  const applySpendingRoutePatch = useCallback((patch: SpendingRoutePatch) => {
    if (patch.period !== undefined && patch.period !== null) {
      setSpendingPeriod(patch.period);
    }
    if (patch.month) {
      setSpendingMonth(patch.month);
    }
    if (patch.quarter) {
      setSpendingQuarter(patch.quarter);
    }
    if (patch.year) {
      setSpendingYear(patch.year);
    }
    if (patch.scope !== undefined && patch.scope !== null) {
      setSpendingScope(patch.scope);
    }
    if (patch.categories !== undefined && patch.categories !== null) {
      setSpendingCategories(normalizeSpendingCategories(patch.categories));
    }
    if (patch.tags !== undefined && patch.tags !== null) {
      const normalized = normalizeSpendingTags(patch.tags);
      spendingTagsRef.current = normalized;
      setSpendingTags(normalized);
    }
    if (patch.untagged !== undefined && patch.untagged !== null) {
      spendingUntaggedRef.current = patch.untagged;
      setSpendingUntagged(patch.untagged);
    }
    if (patch.involvedOnly !== undefined && patch.involvedOnly !== null) {
      setSpendingInvolvedOnly(patch.involvedOnly);
    }
    if (patch.sharedOnly !== undefined && patch.sharedOnly !== null) {
      setSpendingSharedOnly(patch.sharedOnly);
    }
  }, []);

  const handleChangeSpendingPeriod = useCallback(
    (nextPeriod: SpendingPeriod) => {
      setSpendingPeriod(nextPeriod);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { period: nextPeriod }), {
          replace: true,
        });
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleChangeSpendingMonth = useCallback(
    (nextMonth: string) => {
      const valid = parseValidYearMonth(nextMonth) ?? currentYearMonth();
      setSpendingMonth(valid);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { month: valid }), {
          replace: true,
        });
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleChangeSpendingQuarter = useCallback(
    (nextQuarter: string) => {
      const valid = parseValidYearQuarter(nextQuarter) ?? currentYearQuarter();
      setSpendingQuarter(valid);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { quarter: valid }), {
          replace: true,
        });
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleChangeSpendingYear = useCallback(
    (nextYear: string) => {
      const valid = parseValidYear(nextYear) ?? currentYear();
      setSpendingYear(valid);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { year: valid }), {
          replace: true,
        });
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleChangeSpendingScope = useCallback(
    (nextScope: SpendingScope) => {
      setSpendingScope(nextScope);
      if (nextScope === 'my_share') {
        setSpendingInvolvedOnly(false);
      }
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(
          buildSpendingRoute(activeGroupIdRef.current, {
            scope: nextScope,
            ...(nextScope === 'my_share' ? { involvedOnly: false } : {}),
          }),
          { replace: true },
        );
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleDrillDownSpendingMonth = useCallback(
    (targetMonth: string) => {
      const valid = parseValidYearMonth(targetMonth) ?? currentYearMonth();
      setSpendingPeriod('month');
      setSpendingMonth(valid);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { period: 'month', month: valid }), {
          replace: true,
        });
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleDrillDownSpendingYear = useCallback(
    (targetYear: string) => {
      const valid = parseValidYear(targetYear) ?? currentYear();
      setSpendingPeriod('year');
      setSpendingYear(valid);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { period: 'year', year: valid }), {
          replace: true,
        });
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleChangeSpendingInvolvedOnly = useCallback(
    (next: boolean) => {
      setSpendingInvolvedOnly(next);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { involvedOnly: next }), {
          replace: true,
        });
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleChangeSpendingSharedOnly = useCallback(
    (next: boolean) => {
      setSpendingSharedOnly(next);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { sharedOnly: next }), {
          replace: true,
        });
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleChangeSpendingCategories = useCallback(
    (nextCategories: string[]) => {
      const normalized = normalizeSpendingCategories(nextCategories);
      setSpendingCategories(normalized);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { categories: normalized }), {
          replace: true,
        });
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleChangeSpendingTags = useCallback(
    (nextTags: string[]) => {
      const normalized = normalizeSpendingTags(nextTags);
      spendingTagsRef.current = normalized;
      setSpendingTags(normalized);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { tags: normalized }), {
          replace: true,
        });
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleSelectSpendingUntagged = useCallback(
    (nextUntagged: boolean) => {
      spendingUntaggedRef.current = nextUntagged;
      setSpendingUntagged(nextUntagged);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { untagged: nextUntagged }), {
          replace: true,
        });
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleClearSpendingTagFilter = useCallback(() => {
    spendingTagsRef.current = [];
    spendingUntaggedRef.current = false;
    setSpendingTags([]);
    setSpendingUntagged(false);
    if (activeGroupIdRef.current && tabRef.current === 'spending') {
      navigate(
        buildSpendingRoute(activeGroupIdRef.current, {
          tags: [],
          untagged: false,
        }),
        { replace: true },
      );
    }
  }, [activeGroupIdRef, buildSpendingRoute, navigate, tabRef]);

  const handleClearSpendingFilters = useCallback(() => {
    setSpendingCategories([]);
    spendingTagsRef.current = [];
    spendingUntaggedRef.current = false;
    setSpendingTags([]);
    setSpendingUntagged(false);
    setSpendingInvolvedOnly(false);
    setSpendingSharedOnly(false);
    if (activeGroupIdRef.current && tabRef.current === 'spending') {
      navigate(
        buildSpendingRoute(activeGroupIdRef.current, {
          categories: [],
          tags: [],
          untagged: false,
          involvedOnly: false,
          sharedOnly: false,
        }),
        { replace: true },
      );
    }
  }, [activeGroupIdRef, buildSpendingRoute, navigate, tabRef]);

  return {
    spendingPeriod,
    spendingMonth,
    spendingQuarter,
    spendingYear,
    spendingScope,
    spendingInvolvedOnly,
    spendingSharedOnly,
    spendingCategories,
    spendingTags,
    spendingUntagged,
    spendingTrendMonths,
    setSpendingTrendMonths,
    buildSpendingRoute,
    resetSpendingFilters,
    applySpendingRoutePatch,
    handleChangeSpendingPeriod,
    handleChangeSpendingMonth,
    handleChangeSpendingQuarter,
    handleChangeSpendingYear,
    handleChangeSpendingScope,
    handleDrillDownSpendingMonth,
    handleDrillDownSpendingYear,
    handleChangeSpendingInvolvedOnly,
    handleChangeSpendingSharedOnly,
    handleChangeSpendingCategories,
    handleChangeSpendingTags,
    handleSelectSpendingUntagged,
    handleClearSpendingTagFilter,
    handleClearSpendingFilters,
  };
}
