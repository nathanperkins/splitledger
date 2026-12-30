export const CATEGORY_COLOR_SLOT_COUNT = 6;
export const STACKED_TREND_SLOT_COUNT = 5;

export type CategoryColorToken =
  | 'cat-1'
  | 'cat-2'
  | 'cat-3'
  | 'cat-4'
  | 'cat-5'
  | 'cat-6'
  | 'cat-other';

const CATEGORY_COLOR_TOKENS: readonly CategoryColorToken[] = [
  'cat-1',
  'cat-2',
  'cat-3',
  'cat-4',
  'cat-5',
  'cat-6',
];

export function categoryColorVar(token: CategoryColorToken): string {
  return `var(--color-${token})`;
}

export interface CategoryAmountLike {
  category: string;
  net_spend_minor: number;
}

export interface CompositionSlice {
  key: string;
  label: string;
  category: string;
  amountMinor: number;
  pct: number;
  sharePctExact: number;
  colorToken: CategoryColorToken;
  isOther: boolean;
  bundledCategories: string[];
}

export interface CategoryColorMapResult {
  colorByKey: Map<string, CategoryColorToken>;
  slices: CompositionSlice[];
  hasNegative: boolean;
  totalPositiveMinor: number;
}

export function normalizeCategoryColorKey(category: string): string {
  return category.trim().toLowerCase();
}

export function buildCategoryColorMap(
  categories: readonly CategoryAmountLike[],
  slotCount = CATEGORY_COLOR_SLOT_COUNT,
): CategoryColorMapResult {
  const safeSlots = Math.max(0, Math.min(CATEGORY_COLOR_TOKENS.length, Math.trunc(slotCount)));
  const colorByKey = new Map<string, CategoryColorToken>();
  const hasNegative = categories.some((c) => c.net_spend_minor < 0);

  const positives = categories
    .filter((c) => c.net_spend_minor > 0)
    .slice()
    .sort((a, b) => {
      if (b.net_spend_minor !== a.net_spend_minor) {
        return b.net_spend_minor - a.net_spend_minor;
      }
      const lowA = normalizeCategoryColorKey(a.category);
      const lowB = normalizeCategoryColorKey(b.category);
      if (lowA !== lowB) {
        return lowA.localeCompare(lowB);
      }
      return a.category.localeCompare(b.category);
    });

  let totalPositiveMinor = 0;
  for (const c of positives) {
    totalPositiveMinor += c.net_spend_minor;
  }

  for (const c of categories) {
    if (c.net_spend_minor <= 0) {
      colorByKey.set(normalizeCategoryColorKey(c.category), 'cat-other');
    }
  }

  const topItems = positives.slice(0, safeSlots);
  const overflowItems = positives.slice(safeSlots);
  const slices: CompositionSlice[] = [];

  topItems.forEach((item, idx) => {
    const token = CATEGORY_COLOR_TOKENS[idx] ?? 'cat-other';
    const key = normalizeCategoryColorKey(item.category);
    colorByKey.set(key, token);
    const shareExact =
      totalPositiveMinor > 0 ? (item.net_spend_minor / totalPositiveMinor) * 100 : 0;
    slices.push({
      key,
      label: item.category,
      category: item.category,
      amountMinor: item.net_spend_minor,
      pct: Math.round(shareExact),
      sharePctExact: shareExact,
      colorToken: token,
      isOther: false,
      bundledCategories: [item.category],
    });
  });

  if (overflowItems.length > 0) {
    let otherSum = 0;
    const bundled: string[] = [];
    for (const item of overflowItems) {
      colorByKey.set(normalizeCategoryColorKey(item.category), 'cat-other');
      otherSum += item.net_spend_minor;
      bundled.push(item.category);
    }
    const single = overflowItems.length === 1 ? overflowItems[0] : undefined;
    if (single) {
      const shareExact = totalPositiveMinor > 0 ? (otherSum / totalPositiveMinor) * 100 : 0;
      slices.push({
        key: normalizeCategoryColorKey(single.category),
        label: single.category,
        category: single.category,
        amountMinor: otherSum,
        pct: Math.round(shareExact),
        sharePctExact: shareExact,
        colorToken: 'cat-other',
        isOther: false,
        bundledCategories: bundled,
      });
    } else {
      const hasRealOtherInTop = topItems.some(
        (item) => normalizeCategoryColorKey(item.category) === 'other',
      );
      const shareExact = totalPositiveMinor > 0 ? (otherSum / totalPositiveMinor) * 100 : 0;
      slices.push({
        key: '__other__',
        label: hasRealOtherInTop ? 'Other categories' : 'Other',
        category: '',
        amountMinor: otherSum,
        pct: Math.round(shareExact),
        sharePctExact: shareExact,
        colorToken: 'cat-other',
        isOther: true,
        bundledCategories: bundled,
      });
    }
  }

  return {
    colorByKey,
    slices,
    hasNegative,
    totalPositiveMinor,
  };
}

export function computeCategorySharePct(
  amountMinor: number,
  totalNetMinor: number,
  hasNegative: boolean,
): number | null {
  if (hasNegative || totalNetMinor <= 0 || amountMinor < 0) {
    return null;
  }
  return Math.round((amountMinor / totalNetMinor) * 100);
}

export interface TrendBucketStackInput {
  key: string;
  net_spend_minor: number;
  by_category_net?: Record<string, number>;
}

export interface StackedTrendLegendItem {
  key: string;
  label: string;
  colorToken: CategoryColorToken;
  totalMinor: number;
  isOther: boolean;
}

export interface StackedTrendSegment {
  key: string;
  label: string;
  amountMinor: number;
  colorToken: CategoryColorToken;
  heightPctWithinBar: number;
}

export interface StackedTrendData {
  hasCategoryData: boolean;
  canStack: boolean;
  hasNegativeConflict: boolean;
  legend: StackedTrendLegendItem[];
  segmentsByBucketKey: Record<string, StackedTrendSegment[]>;
}

export function buildStackedTrendData(
  buckets: readonly TrendBucketStackInput[],
  topCount = STACKED_TREND_SLOT_COUNT,
): StackedTrendData {
  let hasCategoryData = false;
  let hasNegativeConflict = false;
  const totalsByLowKey = new Map<string, { label: string; total: number }>();

  for (const bucket of buckets) {
    if (bucket.net_spend_minor < 0) {
      hasNegativeConflict = true;
    }
    const map = bucket.by_category_net;
    if (!map) {
      continue;
    }
    const entries = Object.entries(map);
    if (entries.length > 0) {
      hasCategoryData = true;
    }
    for (const [cat, val] of entries) {
      if (val < 0) {
        hasNegativeConflict = true;
      }
      if (val === 0) {
        continue;
      }
      const lowKey = normalizeCategoryColorKey(cat);
      const prev = totalsByLowKey.get(lowKey);
      if (prev) {
        prev.total += val;
      } else {
        totalsByLowKey.set(lowKey, { label: cat, total: val });
      }
    }
  }

  if (!hasCategoryData) {
    return {
      hasCategoryData: false,
      canStack: false,
      hasNegativeConflict: false,
      legend: [],
      segmentsByBucketKey: {},
    };
  }

  if (hasNegativeConflict) {
    return {
      hasCategoryData: true,
      canStack: false,
      hasNegativeConflict: true,
      legend: [],
      segmentsByBucketKey: {},
    };
  }

  const positiveTotals: CategoryAmountLike[] = [];
  for (const entry of totalsByLowKey.values()) {
    if (entry.total > 0) {
      positiveTotals.push({ category: entry.label, net_spend_minor: entry.total });
    }
  }
  const colorInfo = buildCategoryColorMap(positiveTotals, topCount);

  const legend: StackedTrendLegendItem[] = colorInfo.slices.map((s) => ({
    key: s.key,
    label: s.label,
    colorToken: s.colorToken,
    totalMinor: s.amountMinor,
    isOther: s.isOther,
  }));

  const segmentsByBucketKey: Record<string, StackedTrendSegment[]> = {};
  const labelByKey = new Map<string, string>();
  for (const item of legend) {
    labelByKey.set(item.key, item.label);
  }
  const tokenByKey = new Map<string, CategoryColorToken>();
  for (const item of legend) {
    tokenByKey.set(item.key, item.colorToken);
  }
  const topKeySet = new Set(
    legend
      .filter((item) => !item.isOther && item.colorToken !== 'cat-other')
      .map((item) => item.key),
  );
  const hasOtherBucket = legend.some((item) => item.isOther);
  const singleOtherKey = !hasOtherBucket
    ? (legend.find((item) => item.colorToken === 'cat-other')?.key ?? null)
    : null;

  for (const bucket of buckets) {
    const map = bucket.by_category_net;
    if (!map || bucket.net_spend_minor <= 0) {
      segmentsByBucketKey[bucket.key] = [];
      continue;
    }

    const grouped = new Map<string, number>();
    let bucketSum = 0;
    for (const [cat, val] of Object.entries(map)) {
      if (val <= 0) {
        continue;
      }
      const lowKey = normalizeCategoryColorKey(cat);
      const targetKey = topKeySet.has(lowKey)
        ? lowKey
        : singleOtherKey === lowKey
          ? lowKey
          : '__other__';
      grouped.set(targetKey, (grouped.get(targetKey) ?? 0) + val);
      bucketSum += val;
    }

    if (bucketSum <= 0) {
      segmentsByBucketKey[bucket.key] = [];
      continue;
    }

    const ordered: StackedTrendSegment[] = [];
    for (const item of legend) {
      const amt = grouped.get(item.key) ?? 0;
      if (amt <= 0) {
        continue;
      }
      ordered.push({
        key: item.key,
        label: labelByKey.get(item.key) ?? item.label,
        amountMinor: amt,
        colorToken: tokenByKey.get(item.key) ?? 'cat-other',
        heightPctWithinBar: (amt / bucketSum) * 100,
      });
    }
    segmentsByBucketKey[bucket.key] = ordered;
  }

  return {
    hasCategoryData: true,
    canStack: legend.length > 0,
    hasNegativeConflict: false,
    legend,
    segmentsByBucketKey,
  };
}

export interface SpendingDailyPointLike {
  date: string;
  net_spend_minor: number;
  item_count: number;
}

export type HeatmapTier = 0 | 1 | 2 | 3 | 4 | 'credit';

export interface CalendarHeatmapCell {
  date: string;
  day: number;
  netSpendMinor: number;
  itemCount: number;
  hasActivity: boolean;
  isZeroNetActivity: boolean;
  isFuture: boolean;
  isToday: boolean;
  tier: HeatmapTier;
}

export interface CalendarHeatmapModel {
  month: string;
  daysInMonth: number;
  leadingEmptyCount: number;
  cells: Array<CalendarHeatmapCell | null>;
  maxPositiveMinor: number;
  hasCreditDay: boolean;
  noSpendDays: number | null;
  noSpendBasisDays: number;
  noSpendLabel: string | null;
  noSpendIsPartialMonth: boolean;
}

export function buildCalendarHeatmap(
  monthYm: string,
  dailyPoints: readonly SpendingDailyPointLike[],
  todayIso: string,
): CalendarHeatmapModel {
  const match = /^(\d{4})-(\d{2})$/.exec(monthYm.trim());
  if (!match) {
    return {
      month: monthYm,
      daysInMonth: 0,
      leadingEmptyCount: 0,
      cells: [],
      maxPositiveMinor: 0,
      hasCreditDay: false,
      noSpendDays: null,
      noSpendBasisDays: 0,
      noSpendLabel: null,
      noSpendIsPartialMonth: false,
    };
  }

  const year = Number(match[1]);
  const monthNum = Number(match[2]);
  if (monthNum < 1 || monthNum > 12) {
    return {
      month: monthYm,
      daysInMonth: 0,
      leadingEmptyCount: 0,
      cells: [],
      maxPositiveMinor: 0,
      hasCreditDay: false,
      noSpendDays: null,
      noSpendBasisDays: 0,
      noSpendLabel: null,
      noSpendIsPartialMonth: false,
    };
  }

  const firstDay = new Date(Date.UTC(year, monthNum - 1, 1));
  const leadingEmptyCount = firstDay.getUTCDay(); // 0 = Sun .. 6 = Sat
  const daysInMonth = new Date(Date.UTC(year, monthNum, 0)).getUTCDate();

  const byDate = new Map<string, SpendingDailyPointLike>();
  let maxPositiveMinor = 0;
  let hasCreditDay = false;
  for (const pt of dailyPoints) {
    const dateKey = pt.date.slice(0, 10);
    byDate.set(dateKey, pt);
    if (pt.net_spend_minor > maxPositiveMinor) {
      maxPositiveMinor = pt.net_spend_minor;
    }
    if (pt.net_spend_minor < 0) {
      hasCreditDay = true;
    }
  }

  const cells: Array<CalendarHeatmapCell | null> = [];
  for (let i = 0; i < leadingEmptyCount; i += 1) {
    cells.push(null);
  }

  const todayDate = todayIso.slice(0, 10);
  const todayYm = todayDate.slice(0, 7);
  const todayDay = Number(todayDate.slice(8, 10)) || daysInMonth;

  const isFutureMonth = monthYm > todayYm;
  const isCurrentMonth = monthYm === todayYm;
  const noSpendBasisDays = isFutureMonth
    ? 0
    : isCurrentMonth
      ? Math.max(0, Math.min(daysInMonth, todayDay))
      : daysInMonth;

  let activeDaysInBasis = 0;
  for (let day = 1; day <= daysInMonth; day += 1) {
    const date = `${match[1]}-${match[2]}-${String(day).padStart(2, '0')}`;
    const pt = byDate.get(date);
    const netSpendMinor = pt ? pt.net_spend_minor : 0;
    const itemCount = pt ? pt.item_count : 0;
    const hasActivity = itemCount > 0;
    const isZeroNetActivity = hasActivity && netSpendMinor === 0;
    const isFuture = date > todayDate;
    const isToday = date === todayDate;

    let tier: HeatmapTier = 0;
    if (netSpendMinor < 0) {
      tier = 'credit';
    } else if (netSpendMinor > 0 && maxPositiveMinor > 0) {
      const ratio = netSpendMinor / maxPositiveMinor;
      if (ratio <= 0.25) {
        tier = 1;
      } else if (ratio <= 0.5) {
        tier = 2;
      } else if (ratio <= 0.75) {
        tier = 3;
      } else {
        tier = 4;
      }
    }

    if (day <= noSpendBasisDays && hasActivity) {
      activeDaysInBasis += 1;
    }

    cells.push({
      date,
      day,
      netSpendMinor,
      itemCount,
      hasActivity,
      isZeroNetActivity,
      isFuture,
      isToday,
      tier,
    });
  }

  while (cells.length % 7 !== 0) {
    cells.push(null);
  }

  const noSpendDays = isFutureMonth ? null : Math.max(0, noSpendBasisDays - activeDaysInBasis);
  const noSpendLabel =
    noSpendDays === null
      ? null
      : `${noSpendDays} ${noSpendDays === 1 ? 'no-spend day' : 'no-spend days'}`;

  return {
    month: monthYm,
    daysInMonth,
    leadingEmptyCount,
    cells,
    maxPositiveMinor,
    hasCreditDay,
    noSpendDays,
    noSpendBasisDays,
    noSpendLabel,
    noSpendIsPartialMonth: isCurrentMonth,
  };
}
