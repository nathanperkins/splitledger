import { useCallback, useRef, useState, type MutableRefObject } from 'react';
import { currentYear, currentYearMonth, currentYearQuarter, todayPlainDate } from '../../lib/dates';
import { parseValidISODate } from '../../lib/ledgerDateRange';
import {
  parseValidYear,
  parseValidYearMonth,
  parseValidYearQuarter,
  type AppRoute,
} from '../../lib/router';
import {
  DEFAULT_SPENDING_ROLLING_DAYS,
  normalizeSpendingCategories,
  normalizeSpendingTags,
  parseValidSpendingRollingDays,
  type SpendingPeriod,
  type SpendingRollingDays,
  type SpendingScope,
} from '../../lib/spending';
import type { ActiveTab, NavigateFn } from './shellHelpers';

export interface SpendingRoutePatch {
  period?: SpendingPeriod | null;
  month?: string | null;
  quarter?: string | null;
  year?: string | null;
  rollingDays?: SpendingRollingDays | null;
  rollingTo?: string | null;
  scope?: SpendingScope | null;
  categories?: string[] | null;
  excludeCategories?: string[] | null;
  tags?: string[] | null;
  excludeTags?: string[] | null;
  untagged?: boolean | null;
  excludeUntagged?: boolean | null;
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
      : 'rolling',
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
  const [spendingRollingDays, setSpendingRollingDays] = useState<SpendingRollingDays>(() =>
    initialRoute.kind === 'tab' && initialRoute.tab === 'spending' && initialRoute.rollingDays
      ? initialRoute.rollingDays
      : DEFAULT_SPENDING_ROLLING_DAYS,
  );
  const [spendingRollingEndDate, setSpendingRollingEndDate] = useState<string>(() => {
    if (initialRoute.kind === 'tab' && initialRoute.tab === 'spending' && initialRoute.rollingTo) {
      return initialRoute.rollingTo >= todayPlainDate() ? '' : initialRoute.rollingTo;
    }
    return '';
  });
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
  const [spendingExcludedCategories, setSpendingExcludedCategories] = useState<string[]>(() =>
    initialRoute.kind === 'tab' && initialRoute.tab === 'spending' && initialRoute.excludeCategories
      ? normalizeSpendingCategories(initialRoute.excludeCategories)
      : [],
  );
  const [spendingTags, setSpendingTags] = useState<string[]>(() =>
    initialRoute.kind === 'tab' && initialRoute.tab === 'spending' && initialRoute.tags
      ? normalizeSpendingTags(initialRoute.tags)
      : [],
  );
  const [spendingExcludedTags, setSpendingExcludedTags] = useState<string[]>(() =>
    initialRoute.kind === 'tab' && initialRoute.tab === 'spending' && initialRoute.excludeTags
      ? normalizeSpendingTags(initialRoute.excludeTags)
      : [],
  );
  const [spendingUntagged, setSpendingUntagged] = useState(
    () =>
      initialRoute.kind === 'tab' &&
      initialRoute.tab === 'spending' &&
      Boolean(initialRoute.untagged),
  );
  const [spendingExcludedUntagged, setSpendingExcludedUntagged] = useState(
    () =>
      initialRoute.kind === 'tab' &&
      initialRoute.tab === 'spending' &&
      Boolean(initialRoute.excludeUntagged),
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
  const spendingRollingDaysRef = useRef<SpendingRollingDays>(spendingRollingDays);
  spendingRollingDaysRef.current = spendingRollingDays;
  const spendingRollingEndDateRef = useRef<string>(spendingRollingEndDate);
  spendingRollingEndDateRef.current = spendingRollingEndDate;
  const spendingScopeRef = useRef<SpendingScope>(spendingScope);
  spendingScopeRef.current = spendingScope;
  const spendingInvolvedOnlyRef = useRef(spendingInvolvedOnly);
  spendingInvolvedOnlyRef.current = spendingInvolvedOnly;
  const spendingSharedOnlyRef = useRef(spendingSharedOnly);
  spendingSharedOnlyRef.current = spendingSharedOnly;
  const spendingCategoriesRef = useRef(spendingCategories);
  spendingCategoriesRef.current = spendingCategories;
  const spendingExcludedCategoriesRef = useRef(spendingExcludedCategories);
  spendingExcludedCategoriesRef.current = spendingExcludedCategories;
  const spendingTagsRef = useRef(spendingTags);
  spendingTagsRef.current = spendingTags;
  const spendingExcludedTagsRef = useRef(spendingExcludedTags);
  spendingExcludedTagsRef.current = spendingExcludedTags;
  const spendingUntaggedRef = useRef(spendingUntagged);
  spendingUntaggedRef.current = spendingUntagged;
  const spendingExcludedUntaggedRef = useRef(spendingExcludedUntagged);
  spendingExcludedUntaggedRef.current = spendingExcludedUntagged;

  const buildSpendingRoute = useCallback(
    (
      groupId: string,
      overrides?: {
        period?: SpendingPeriod;
        month?: string;
        quarter?: string;
        year?: string;
        rollingDays?: SpendingRollingDays;
        rollingTo?: string;
        scope?: SpendingScope;
        categories?: string[];
        excludeCategories?: string[];
        tags?: string[];
        excludeTags?: string[];
        untagged?: boolean;
        excludeUntagged?: boolean;
        involvedOnly?: boolean;
        sharedOnly?: boolean;
      },
    ): AppRoute => {
      const period = overrides?.period ?? spendingPeriodRef.current;
      const month = overrides?.month ?? spendingMonthRef.current;
      const quarter = overrides?.quarter ?? spendingQuarterRef.current;
      const year = overrides?.year ?? spendingYearRef.current;
      const rollingDays = overrides?.rollingDays ?? spendingRollingDaysRef.current;
      const rollingTo =
        overrides !== undefined && 'rollingTo' in overrides
          ? (overrides.rollingTo ?? '')
          : spendingRollingEndDateRef.current;
      const scope = overrides?.scope ?? spendingScopeRef.current;
      const sharedOnly = overrides?.sharedOnly ?? spendingSharedOnlyRef.current;
      const categories = normalizeSpendingCategories(
        overrides?.categories ?? spendingCategoriesRef.current,
      );
      const excludeCategories = normalizeSpendingCategories(
        overrides?.excludeCategories ?? spendingExcludedCategoriesRef.current,
      );
      const tags = normalizeSpendingTags(overrides?.tags ?? spendingTagsRef.current);
      const excludeTags = normalizeSpendingTags(
        overrides?.excludeTags ?? spendingExcludedTagsRef.current,
      );
      const untagged =
        overrides !== undefined && 'untagged' in overrides
          ? Boolean(overrides.untagged)
          : spendingUntaggedRef.current;
      const excludeUntagged =
        overrides !== undefined && 'excludeUntagged' in overrides
          ? Boolean(overrides.excludeUntagged)
          : spendingExcludedUntaggedRef.current;
      const involvedOnly =
        scope === 'my_share' ? false : (overrides?.involvedOnly ?? spendingInvolvedOnlyRef.current);
      const hasNonDefaultMonth = period === 'month' && month !== currentYearMonth();
      const hasNonDefaultQuarter = period === 'quarter' && quarter !== currentYearQuarter();
      const hasNonDefaultYear = period === 'year' && year !== currentYear();
      const hasNonDefaultRollingDays =
        period === 'rolling' && rollingDays !== DEFAULT_SPENDING_ROLLING_DAYS;
      const hasRollingTo = period === 'rolling' && Boolean(rollingTo);
      return {
        kind: 'tab',
        groupId,
        tab: 'spending',
        ...(period !== 'rolling' ? { period } : {}),
        ...(hasNonDefaultMonth ? { month } : {}),
        ...(hasNonDefaultQuarter ? { quarter } : {}),
        ...(hasNonDefaultYear ? { year } : {}),
        ...(hasNonDefaultRollingDays ? { rollingDays } : {}),
        ...(hasRollingTo ? { rollingTo } : {}),
        ...(scope === 'my_share' ? { scope } : {}),
        ...(categories.length > 0 ? { categories } : {}),
        ...(excludeCategories.length > 0 ? { excludeCategories } : {}),
        ...(tags.length > 0 ? { tags } : {}),
        ...(excludeTags.length > 0 ? { excludeTags } : {}),
        ...(untagged ? { untagged: true } : {}),
        ...(excludeUntagged ? { excludeUntagged: true } : {}),
        ...(involvedOnly ? { involvedOnly: true } : {}),
        ...(sharedOnly ? { sharedOnly: true } : {}),
      };
    },
    [],
  );

  const resetSpendingFilters = useCallback(() => {
    setSpendingPeriod('rolling');
    setSpendingMonth(currentYearMonth());
    setSpendingQuarter(currentYearQuarter());
    setSpendingYear(currentYear());
    spendingRollingDaysRef.current = DEFAULT_SPENDING_ROLLING_DAYS;
    setSpendingRollingDays(DEFAULT_SPENDING_ROLLING_DAYS);
    spendingRollingEndDateRef.current = '';
    setSpendingRollingEndDate('');
    setSpendingScope('group');
    setSpendingInvolvedOnly(false);
    setSpendingSharedOnly(false);
    spendingCategoriesRef.current = [];
    setSpendingCategories([]);
    spendingExcludedCategoriesRef.current = [];
    setSpendingExcludedCategories([]);
    spendingTagsRef.current = [];
    setSpendingTags([]);
    spendingExcludedTagsRef.current = [];
    setSpendingExcludedTags([]);
    spendingUntaggedRef.current = false;
    setSpendingUntagged(false);
    spendingExcludedUntaggedRef.current = false;
    setSpendingExcludedUntagged(false);
  }, []);

  const applySpendingRoutePatch = useCallback((patch: SpendingRoutePatch) => {
    if (patch.period !== undefined && patch.period !== null) {
      spendingPeriodRef.current = patch.period;
      setSpendingPeriod(patch.period);
    }
    if (patch.month) {
      spendingMonthRef.current = patch.month;
      setSpendingMonth(patch.month);
    }
    if (patch.quarter) {
      spendingQuarterRef.current = patch.quarter;
      setSpendingQuarter(patch.quarter);
    }
    if (patch.year) {
      spendingYearRef.current = patch.year;
      setSpendingYear(patch.year);
    }
    if (patch.rollingDays !== undefined && patch.rollingDays !== null) {
      const validDays =
        parseValidSpendingRollingDays(patch.rollingDays) ?? DEFAULT_SPENDING_ROLLING_DAYS;
      spendingRollingDaysRef.current = validDays;
      setSpendingRollingDays(validDays);
    }
    if (patch.rollingTo !== undefined && patch.rollingTo !== null) {
      const validTo = parseValidISODate(patch.rollingTo) ?? '';
      const clampedTo = validTo && validTo < todayPlainDate() ? validTo : '';
      spendingRollingEndDateRef.current = clampedTo;
      setSpendingRollingEndDate(clampedTo);
    }
    if (patch.scope !== undefined && patch.scope !== null) {
      setSpendingScope(patch.scope);
    }
    if (patch.categories !== undefined && patch.categories !== null) {
      const normalized = normalizeSpendingCategories(patch.categories);
      spendingCategoriesRef.current = normalized;
      setSpendingCategories(normalized);
    }
    if (patch.excludeCategories !== undefined && patch.excludeCategories !== null) {
      const normalized = normalizeSpendingCategories(patch.excludeCategories);
      spendingExcludedCategoriesRef.current = normalized;
      setSpendingExcludedCategories(normalized);
    }
    if (patch.tags !== undefined && patch.tags !== null) {
      const normalized = normalizeSpendingTags(patch.tags);
      spendingTagsRef.current = normalized;
      setSpendingTags(normalized);
    }
    if (patch.excludeTags !== undefined && patch.excludeTags !== null) {
      const normalized = normalizeSpendingTags(patch.excludeTags);
      spendingExcludedTagsRef.current = normalized;
      setSpendingExcludedTags(normalized);
    }
    if (patch.untagged !== undefined && patch.untagged !== null) {
      spendingUntaggedRef.current = patch.untagged;
      setSpendingUntagged(patch.untagged);
    }
    if (patch.excludeUntagged !== undefined && patch.excludeUntagged !== null) {
      spendingExcludedUntaggedRef.current = patch.excludeUntagged;
      setSpendingExcludedUntagged(patch.excludeUntagged);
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
      spendingPeriodRef.current = nextPeriod;
      setSpendingPeriod(nextPeriod);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { period: nextPeriod }), {
          replace: true,
        });
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleChangeSpendingRollingDays = useCallback(
    (nextDays: SpendingRollingDays) => {
      const valid = parseValidSpendingRollingDays(nextDays) ?? DEFAULT_SPENDING_ROLLING_DAYS;
      spendingRollingDaysRef.current = valid;
      setSpendingRollingDays(valid);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { rollingDays: valid }), {
          replace: true,
        });
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleChangeSpendingRollingEndDate = useCallback(
    (nextTo: string) => {
      const valid = parseValidISODate(nextTo) ?? '';
      const clamped = valid && valid < todayPlainDate() ? valid : '';
      spendingRollingEndDateRef.current = clamped;
      setSpendingRollingEndDate(clamped);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { rollingTo: clamped }), {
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
      spendingCategoriesRef.current = normalized;
      setSpendingCategories(normalized);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { categories: normalized }), {
          replace: true,
        });
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleUpdateSpendingCategoryFilters = useCallback(
    (next: { included: string[]; excluded: string[] }) => {
      const included = normalizeSpendingCategories(next.included);
      const excluded = normalizeSpendingCategories(next.excluded);
      spendingCategoriesRef.current = included;
      spendingExcludedCategoriesRef.current = excluded;
      setSpendingCategories(included);
      setSpendingExcludedCategories(excluded);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(
          buildSpendingRoute(activeGroupIdRef.current, {
            categories: included,
            excludeCategories: excluded,
          }),
          { replace: true },
        );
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

  const handleUpdateSpendingTagFilters = useCallback(
    (next: {
      includedTags: string[];
      includedUntagged: boolean;
      excludedTags: string[];
      excludedUntagged: boolean;
    }) => {
      const includedTags = normalizeSpendingTags(next.includedTags);
      const excludedTags = normalizeSpendingTags(next.excludedTags);
      spendingTagsRef.current = includedTags;
      spendingUntaggedRef.current = next.includedUntagged;
      spendingExcludedTagsRef.current = excludedTags;
      spendingExcludedUntaggedRef.current = next.excludedUntagged;
      setSpendingTags(includedTags);
      setSpendingUntagged(next.includedUntagged);
      setSpendingExcludedTags(excludedTags);
      setSpendingExcludedUntagged(next.excludedUntagged);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(
          buildSpendingRoute(activeGroupIdRef.current, {
            tags: includedTags,
            untagged: next.includedUntagged,
            excludeTags: excludedTags,
            excludeUntagged: next.excludedUntagged,
          }),
          { replace: true },
        );
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleClearSpendingTagFilter = useCallback(() => {
    spendingTagsRef.current = [];
    spendingUntaggedRef.current = false;
    spendingExcludedTagsRef.current = [];
    spendingExcludedUntaggedRef.current = false;
    setSpendingTags([]);
    setSpendingUntagged(false);
    setSpendingExcludedTags([]);
    setSpendingExcludedUntagged(false);
    if (activeGroupIdRef.current && tabRef.current === 'spending') {
      navigate(
        buildSpendingRoute(activeGroupIdRef.current, {
          tags: [],
          untagged: false,
          excludeTags: [],
          excludeUntagged: false,
        }),
        { replace: true },
      );
    }
  }, [activeGroupIdRef, buildSpendingRoute, navigate, tabRef]);

  const handleClearSpendingFilters = useCallback(() => {
    spendingCategoriesRef.current = [];
    spendingExcludedCategoriesRef.current = [];
    setSpendingCategories([]);
    setSpendingExcludedCategories([]);
    spendingTagsRef.current = [];
    spendingUntaggedRef.current = false;
    spendingExcludedTagsRef.current = [];
    spendingExcludedUntaggedRef.current = false;
    setSpendingTags([]);
    setSpendingUntagged(false);
    setSpendingExcludedTags([]);
    setSpendingExcludedUntagged(false);
    setSpendingInvolvedOnly(false);
    setSpendingSharedOnly(false);
    if (activeGroupIdRef.current && tabRef.current === 'spending') {
      navigate(
        buildSpendingRoute(activeGroupIdRef.current, {
          categories: [],
          excludeCategories: [],
          tags: [],
          excludeTags: [],
          untagged: false,
          excludeUntagged: false,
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
    spendingRollingDays,
    spendingRollingEndDate,
    spendingScope,
    spendingInvolvedOnly,
    spendingSharedOnly,
    spendingCategories,
    spendingExcludedCategories,
    spendingTags,
    spendingExcludedTags,
    spendingUntagged,
    spendingExcludedUntagged,
    spendingTrendMonths,
    setSpendingTrendMonths,
    buildSpendingRoute,
    resetSpendingFilters,
    applySpendingRoutePatch,
    handleChangeSpendingPeriod,
    handleChangeSpendingRollingDays,
    handleChangeSpendingRollingEndDate,
    handleChangeSpendingMonth,
    handleChangeSpendingQuarter,
    handleChangeSpendingYear,
    handleChangeSpendingScope,
    handleDrillDownSpendingMonth,
    handleDrillDownSpendingYear,
    handleChangeSpendingInvolvedOnly,
    handleChangeSpendingSharedOnly,
    handleChangeSpendingCategories,
    handleUpdateSpendingCategoryFilters,
    handleChangeSpendingTags,
    handleSelectSpendingUntagged,
    handleUpdateSpendingTagFilters,
    handleClearSpendingTagFilter,
    handleClearSpendingFilters,
  };
}
