import { useCallback, useRef, useState, type MutableRefObject } from 'react';
import { currentYear, currentYearMonth, currentYearQuarter } from '../../lib/dates';
import {
  parseValidYear,
  parseValidYearMonth,
  parseValidYearQuarter,
  type AppRoute,
} from '../../lib/router';
import {
  normalizeSpendingCategory,
  normalizeSpendingTag,
  type SpendingPeriod,
  type SpendingScope,
  type SpendingViewMode,
} from '../../lib/spending';
import type { ActiveTab, NavigateFn } from './shellHelpers';

export interface SpendingRoutePatch {
  spendingView?: SpendingViewMode | null;
  period?: SpendingPeriod | null;
  month?: string | null;
  quarter?: string | null;
  year?: string | null;
  scope?: SpendingScope | null;
  category?: string | null;
  tag?: string | null;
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
  const [spendingView, setSpendingView] = useState<SpendingViewMode>(() =>
    initialRoute.kind === 'tab' &&
    initialRoute.tab === 'spending' &&
    initialRoute.spendingView === 'tags'
      ? 'tags'
      : 'periods',
  );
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
  const [spendingCategory, setSpendingCategory] = useState(() =>
    initialRoute.kind === 'tab' && initialRoute.tab === 'spending' && initialRoute.category
      ? initialRoute.category
      : '',
  );
  const [spendingTag, setSpendingTag] = useState(() =>
    initialRoute.kind === 'tab' && initialRoute.tab === 'spending' && initialRoute.tag
      ? initialRoute.tag
      : '',
  );
  const [spendingUntagged, setSpendingUntagged] = useState(
    () =>
      initialRoute.kind === 'tab' &&
      initialRoute.tab === 'spending' &&
      !initialRoute.tag &&
      Boolean(initialRoute.untagged),
  );
  const [spendingTrendMonths, setSpendingTrendMonths] = useState<3 | 6 | 12>(3);

  const spendingViewRef = useRef<SpendingViewMode>(spendingView);
  spendingViewRef.current = spendingView;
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
  const spendingCategoryRef = useRef(spendingCategory);
  spendingCategoryRef.current = spendingCategory;
  const spendingTagRef = useRef(spendingTag);
  spendingTagRef.current = spendingTag;
  const spendingUntaggedRef = useRef(spendingUntagged);
  spendingUntaggedRef.current = spendingUntagged;

  const buildSpendingRoute = useCallback(
    (
      groupId: string,
      overrides?: {
        spendingView?: SpendingViewMode;
        period?: SpendingPeriod;
        month?: string;
        quarter?: string;
        year?: string;
        scope?: SpendingScope;
        category?: string;
        tag?: string;
        untagged?: boolean;
        involvedOnly?: boolean;
        sharedOnly?: boolean;
      },
    ): AppRoute => {
      const nextView = overrides?.spendingView ?? spendingViewRef.current;
      const period = overrides?.period ?? spendingPeriodRef.current;
      const month = overrides?.month ?? spendingMonthRef.current;
      const quarter = overrides?.quarter ?? spendingQuarterRef.current;
      const year = overrides?.year ?? spendingYearRef.current;
      const scope = overrides?.scope ?? spendingScopeRef.current;
      const sharedOnly = overrides?.sharedOnly ?? spendingSharedOnlyRef.current;
      const category = normalizeSpendingCategory(
        overrides?.category ?? spendingCategoryRef.current,
      );
      const hasTagOverride = overrides !== undefined && 'tag' in overrides;
      const hasUntaggedOverride = overrides !== undefined && 'untagged' in overrides;
      let tag = normalizeSpendingTag(hasTagOverride ? overrides.tag : spendingTagRef.current);
      let untagged = hasUntaggedOverride
        ? Boolean(overrides.untagged)
        : spendingUntaggedRef.current;
      if (hasTagOverride && tag) {
        untagged = false;
      } else if (hasUntaggedOverride && untagged) {
        tag = '';
      } else if (tag && untagged) {
        untagged = false;
      }
      if (nextView === 'tags') {
        return {
          kind: 'tab',
          groupId,
          tab: 'spending',
          spendingView: 'tags',
          ...(scope === 'my_share' ? { scope } : {}),
          ...(tag ? { tag } : {}),
          ...(untagged ? { untagged: true } : {}),
          ...(sharedOnly ? { sharedOnly: true } : {}),
        };
      }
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
        ...(category ? { category } : {}),
        ...(tag ? { tag } : {}),
        ...(untagged ? { untagged: true } : {}),
        ...(involvedOnly ? { involvedOnly: true } : {}),
        ...(sharedOnly ? { sharedOnly: true } : {}),
      };
    },
    [],
  );

  const resetSpendingFilters = useCallback(() => {
    setSpendingView('periods');
    setSpendingPeriod('month');
    setSpendingMonth(currentYearMonth());
    setSpendingQuarter(currentYearQuarter());
    setSpendingYear(currentYear());
    setSpendingScope('group');
    setSpendingInvolvedOnly(false);
    setSpendingSharedOnly(false);
    setSpendingCategory('');
    setSpendingTag('');
    setSpendingUntagged(false);
  }, []);

  const applySpendingRoutePatch = useCallback((patch: SpendingRoutePatch) => {
    if (patch.spendingView !== undefined && patch.spendingView !== null) {
      setSpendingView(patch.spendingView);
    }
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
    if (patch.category !== undefined && patch.category !== null) {
      setSpendingCategory(patch.category);
    }
    if (patch.tag !== undefined && patch.tag !== null) {
      setSpendingTag(patch.tag);
    }
    if (patch.untagged !== undefined && patch.untagged !== null) {
      setSpendingUntagged(patch.untagged);
    }
    if (patch.involvedOnly !== undefined && patch.involvedOnly !== null) {
      setSpendingInvolvedOnly(patch.involvedOnly);
    }
    if (patch.sharedOnly !== undefined && patch.sharedOnly !== null) {
      setSpendingSharedOnly(patch.sharedOnly);
    }
  }, []);

  const handleChangeSpendingView = useCallback(
    (nextView: SpendingViewMode) => {
      setSpendingView(nextView);
      if (nextView === 'periods') {
        setSpendingTag('');
        setSpendingUntagged(false);
      }
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(
          buildSpendingRoute(activeGroupIdRef.current, {
            spendingView: nextView,
            ...(nextView === 'periods' ? { tag: '', untagged: false } : {}),
          }),
          { replace: true },
        );
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleAutoSelectSpendingTag = useCallback(
    (tag: string, untagged: boolean) => {
      if (untagged) {
        setSpendingTag('');
        setSpendingUntagged(true);
        if (activeGroupIdRef.current && tabRef.current === 'spending') {
          navigate(
            buildSpendingRoute(activeGroupIdRef.current, {
              spendingView: 'tags',
              tag: '',
              untagged: true,
            }),
            { replace: true },
          );
        }
        return;
      }
      const normalized = normalizeSpendingTag(tag);
      if (!normalized) {
        return;
      }
      setSpendingTag(normalized);
      setSpendingUntagged(false);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(
          buildSpendingRoute(activeGroupIdRef.current, {
            spendingView: 'tags',
            tag: normalized,
            untagged: false,
          }),
          { replace: true },
        );
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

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

  const handleSelectSpendingCategory = useCallback(
    (nextCategory: string) => {
      const normalized = normalizeSpendingCategory(nextCategory);
      setSpendingCategory(normalized);
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(buildSpendingRoute(activeGroupIdRef.current, { category: normalized }), {
          replace: true,
        });
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleSelectSpendingTag = useCallback(
    (nextTag: string) => {
      const normalized = normalizeSpendingTag(nextTag);
      setSpendingTag(normalized);
      if (normalized) {
        setSpendingUntagged(false);
      }
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(
          buildSpendingRoute(activeGroupIdRef.current, {
            tag: normalized,
            ...(normalized ? { untagged: false } : {}),
          }),
          { replace: true },
        );
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleSelectSpendingUntagged = useCallback(
    (nextUntagged: boolean) => {
      setSpendingUntagged(nextUntagged);
      if (nextUntagged) {
        setSpendingTag('');
      }
      if (activeGroupIdRef.current && tabRef.current === 'spending') {
        navigate(
          buildSpendingRoute(activeGroupIdRef.current, {
            untagged: nextUntagged,
            ...(nextUntagged ? { tag: '' } : {}),
          }),
          { replace: true },
        );
      }
    },
    [activeGroupIdRef, buildSpendingRoute, navigate, tabRef],
  );

  const handleClearSpendingFilters = useCallback(() => {
    setSpendingCategory('');
    setSpendingTag('');
    setSpendingUntagged(false);
    setSpendingInvolvedOnly(false);
    setSpendingSharedOnly(false);
    if (activeGroupIdRef.current && tabRef.current === 'spending') {
      navigate(
        buildSpendingRoute(activeGroupIdRef.current, {
          category: '',
          tag: '',
          untagged: false,
          involvedOnly: false,
          sharedOnly: false,
        }),
        { replace: true },
      );
    }
  }, [activeGroupIdRef, buildSpendingRoute, navigate, tabRef]);

  return {
    spendingView,
    spendingPeriod,
    spendingMonth,
    spendingQuarter,
    spendingYear,
    spendingScope,
    spendingInvolvedOnly,
    spendingSharedOnly,
    spendingCategory,
    spendingTag,
    spendingUntagged,
    spendingTrendMonths,
    setSpendingTrendMonths,
    buildSpendingRoute,
    resetSpendingFilters,
    applySpendingRoutePatch,
    handleChangeSpendingView,
    handleAutoSelectSpendingTag,
    handleChangeSpendingPeriod,
    handleChangeSpendingMonth,
    handleChangeSpendingQuarter,
    handleChangeSpendingYear,
    handleChangeSpendingScope,
    handleDrillDownSpendingMonth,
    handleDrillDownSpendingYear,
    handleChangeSpendingInvolvedOnly,
    handleChangeSpendingSharedOnly,
    handleSelectSpendingCategory,
    handleSelectSpendingTag,
    handleSelectSpendingUntagged,
    handleClearSpendingFilters,
  };
}
