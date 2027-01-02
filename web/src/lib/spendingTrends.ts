import { currencyExponent, currencySymbol, formatMinor } from './money.ts';

export type TrendWindowMonths = 3 | 6 | 12;

export const TREND_WINDOW_OPTIONS: readonly TrendWindowMonths[] = [3, 6, 12];

const SHORT_MONTHS = [
  'Jan',
  'Feb',
  'Mar',
  'Apr',
  'May',
  'Jun',
  'Jul',
  'Aug',
  'Sep',
  'Oct',
  'Nov',
  'Dec',
] as const;

const FULL_MONTHS = [
  'January',
  'February',
  'March',
  'April',
  'May',
  'June',
  'July',
  'August',
  'September',
  'October',
  'November',
  'December',
] as const;

export interface TrendPointLike {
  month: string;
  gross_spend_minor: number;
  confirmed_refunds_minor: number;
  net_spend_minor: number;
  pending_refunds_minor: number;
}

export interface TrendMonthLabelParts {
  short: string;
  initial: string;
  full: string;
  year: string;
}

export function parseTrendMonthLabel(ym: string, includeShortYear = false): TrendMonthLabelParts {
  const match = /^(\d{4})-(\d{2})$/.exec(ym.trim());
  const year = match?.[1];
  const month = match?.[2];
  if (!year || !month) {
    return { short: ym, initial: ym.slice(0, 1), full: ym, year: '' };
  }
  const monthIdx = Number(month) - 1;
  const shortName = SHORT_MONTHS[monthIdx] ?? month;
  const fullName = FULL_MONTHS[monthIdx] ?? month;
  return {
    short: includeShortYear ? `${shortName} '${year.slice(2)}` : shortName,
    initial: shortName.slice(0, 1),
    full: `${fullName} ${year}`,
    year,
  };
}

export function formatCompactTrendAmount(minor: number, currency = 'USD'): string {
  const safeMinor = Number.isFinite(minor) ? Math.trunc(minor) : 0;
  const neg = safeMinor < 0;
  const absMinor = Math.abs(safeMinor);
  const exp = currencyExponent(currency);
  const symbol = currencySymbol(currency);
  const major = exp === 0 ? absMinor : absMinor / 10 ** exp;
  const sign = neg ? '-' : '';

  if (major === 0) {
    return `${sign}${symbol}0`;
  }
  if (major >= 1_000_000) {
    const val = major / 1_000_000;
    return `${sign}${symbol}${val >= 10 ? Math.round(val) : trimTrailingZero(val.toFixed(1))}M`;
  }
  if (major >= 1_000) {
    const val = major / 1_000;
    return `${sign}${symbol}${val >= 10 ? Math.round(val) : trimTrailingZero(val.toFixed(1))}k`;
  }
  if (exp > 0 && major < 10 && absMinor % 10 ** exp !== 0) {
    return `${sign}${symbol}${major.toFixed(exp)}`;
  }
  return `${sign}${symbol}${Math.round(major).toLocaleString('en-US')}`;
}

function trimTrailingZero(numStr: string): string {
  return numStr.endsWith('.0') ? numStr.slice(0, -2) : numStr;
}

export interface TrendBarGeometry {
  posPct: number;
  negPct: number;
  isPositive: boolean;
  isNegative: boolean;
  isZero: boolean;
}

export interface TrendScaleMetrics {
  hasAnyValue: boolean;
  hasNegative: boolean;
  posZonePct: number;
  negZonePct: number;
  avgLineBottomPct: number | null;
  bars: TrendBarGeometry[];
}

function computeHalfAwayAverage(points: ReadonlyArray<{ net_spend_minor: number }>): number {
  if (points.length === 0) {
    return 0;
  }
  let sum = 0;
  for (const pt of points) {
    sum += Number.isFinite(pt.net_spend_minor) ? Math.trunc(pt.net_spend_minor) : 0;
  }
  // Match backend big.Int half-away-from-zero rounding (e.g. -101 / 2 -> -51, not -50).
  const avgMagnitude = Math.floor((Math.abs(sum) * 2 + points.length) / (points.length * 2));
  const avg = sum < 0 ? -avgMagnitude : avgMagnitude;
  return avg === 0 ? 0 : avg;
}

export function computeTrendBarScale(
  points: ReadonlyArray<{ net_spend_minor: number }>,
  avgNetSpendMinor?: number,
): TrendScaleMetrics {
  if (points.length === 0) {
    return {
      hasAnyValue: false,
      hasNegative: false,
      posZonePct: 100,
      negZonePct: 0,
      avgLineBottomPct: null,
      bars: [],
    };
  }

  let maxPos = 0;
  let maxNeg = 0;
  for (const pt of points) {
    const val = Number.isFinite(pt.net_spend_minor) ? pt.net_spend_minor : 0;
    if (val > maxPos) {
      maxPos = val;
    } else if (val < 0 && -val > maxNeg) {
      maxNeg = -val;
    }
  }

  const span = maxPos + maxNeg;
  if (span <= 0) {
    return {
      hasAnyValue: false,
      hasNegative: false,
      posZonePct: 100,
      negZonePct: 0,
      avgLineBottomPct: null,
      bars: points.map(() => ({
        posPct: 0,
        negPct: 0,
        isPositive: false,
        isNegative: false,
        isZero: true,
      })),
    };
  }

  const hasNegative = maxNeg > 0;
  const posZonePct = hasNegative ? (maxPos / span) * 100 : 100;
  const negZonePct = hasNegative ? (maxNeg / span) * 100 : 0;

  let avgLineBottomPct: number | null = null;
  if (points.length >= 2) {
    const avg =
      avgNetSpendMinor !== undefined
        ? Number.isFinite(avgNetSpendMinor)
          ? Math.trunc(avgNetSpendMinor)
          : 0
        : computeHalfAwayAverage(points);
    if (avg !== 0) {
      avgLineBottomPct = Math.max(0, Math.min(100, ((avg + maxNeg) / span) * 100));
    }
  }

  const bars = points.map((pt) => {
    const val = Number.isFinite(pt.net_spend_minor) ? pt.net_spend_minor : 0;
    if (val > 0 && maxPos > 0) {
      return {
        posPct: Math.max(0, Math.min(100, (val / maxPos) * 100)),
        negPct: 0,
        isPositive: true,
        isNegative: false,
        isZero: false,
      };
    }
    if (val < 0 && maxNeg > 0) {
      return {
        posPct: 0,
        negPct: Math.max(0, Math.min(100, (-val / maxNeg) * 100)),
        isPositive: false,
        isNegative: true,
        isZero: false,
      };
    }
    return {
      posPct: 0,
      negPct: 0,
      isPositive: false,
      isNegative: false,
      isZero: true,
    };
  });

  return {
    hasAnyValue: true,
    hasNegative,
    posZonePct,
    negZonePct,
    avgLineBottomPct,
    bars,
  };
}

export interface TrendDeltaDisplay {
  direction: 'up' | 'down' | 'flat';
  symbol: string;
  label: string;
}

export function formatTrendDelta(
  deltaMinor: number | null | undefined,
  deltaPct: number | null | undefined,
  currency = 'USD',
): TrendDeltaDisplay | null {
  if (deltaMinor === null || deltaMinor === undefined || !Number.isFinite(deltaMinor)) {
    return null;
  }
  const rounded = Math.trunc(deltaMinor);
  if (rounded === 0) {
    return {
      direction: 'flat',
      symbol: '→',
      label: 'No change vs prior month',
    };
  }
  const direction = rounded > 0 ? 'up' : 'down';
  const symbol = rounded > 0 ? '↑' : '↓';
  const signedAmount = `${rounded > 0 ? '+' : '-'}${formatMinor(Math.abs(rounded), currency)}`;
  const pctPart =
    deltaPct !== null && deltaPct !== undefined && Number.isFinite(deltaPct)
      ? ` (${deltaPct > 0 ? '+' : ''}${deltaPct.toFixed(1)}%)`
      : '';
  return {
    direction,
    symbol,
    label: `${signedAmount}${pctPart} vs prior month`,
  };
}

export function buildTrendBarAriaLabel(point: TrendPointLike, currency = 'USD'): string {
  const { full } = parseTrendMonthLabel(point.month);
  const parts = [`${full}: ${formatMinor(point.net_spend_minor, currency)} net spend`];
  const extras: string[] = [];
  if (point.confirmed_refunds_minor > 0) {
    extras.push(`gross ${formatMinor(point.gross_spend_minor, currency)}`);
    extras.push(`confirmed refunds ${formatMinor(point.confirmed_refunds_minor, currency)}`);
  }
  if (point.pending_refunds_minor > 0) {
    extras.push(`pending returns ${formatMinor(point.pending_refunds_minor, currency)}`);
  }
  if (extras.length > 0) {
    parts.push(`(${extras.join(', ')})`);
  }
  return parts.join(' ');
}

export interface TrendBucketLike {
  key: string;
  label: string;
  full_label: string;
  granularity: 'month' | 'year' | 'range';
  gross_spend_minor: number;
  confirmed_refunds_minor: number;
  net_spend_minor: number;
  pending_refunds_minor: number;
  is_active?: boolean;
}

export interface TrendBucketsSummary {
  averageNetSpendMinor: number;
  deltaVsPriorMinor: number | null;
  deltaVsPriorPct: number | null;
  comparisonUnit: 'month' | 'year' | 'range';
}

export function computeTrendBucketsSummary(
  buckets: readonly TrendBucketLike[],
): TrendBucketsSummary | null {
  const first = buckets[0];
  if (!first) {
    return null;
  }
  const avg = computeHalfAwayAverage(buckets);
  let deltaMinor: number | null = null;
  let deltaPct: number | null = null;
  const last = buckets[buckets.length - 1];
  const prev = buckets[buckets.length - 2];
  if (buckets.length >= 2 && last && prev) {
    const curr = Math.trunc(last.net_spend_minor);
    const prior = Math.trunc(prev.net_spend_minor);
    deltaMinor = curr - prior;
    if (prior > 0) {
      const pct = Math.round((deltaMinor / prior) * 1000) / 10;
      deltaPct = pct === 0 ? 0 : pct;
    }
  }
  return {
    averageNetSpendMinor: avg,
    deltaVsPriorMinor: deltaMinor,
    deltaVsPriorPct: deltaPct,
    comparisonUnit: first.granularity,
  };
}

export function formatTrendBucketDelta(
  deltaMinor: number | null | undefined,
  deltaPct: number | null | undefined,
  currency = 'USD',
  unit: 'month' | 'year' | 'range' = 'month',
): TrendDeltaDisplay | null {
  if (deltaMinor === null || deltaMinor === undefined || !Number.isFinite(deltaMinor)) {
    return null;
  }
  const rounded = Math.trunc(deltaMinor);
  const unitLabel =
    unit === 'year' ? 'prior year' : unit === 'range' ? 'prior interval' : 'prior month';
  if (rounded === 0) {
    return {
      direction: 'flat',
      symbol: '→',
      label: `No change vs ${unitLabel}`,
    };
  }
  const direction = rounded > 0 ? 'up' : 'down';
  const symbol = rounded > 0 ? '↑' : '↓';
  const signedAmount = `${rounded > 0 ? '+' : '-'}${formatMinor(Math.abs(rounded), currency)}`;
  const pctPart =
    deltaPct !== null && deltaPct !== undefined && Number.isFinite(deltaPct)
      ? ` (${deltaPct > 0 ? '+' : ''}${deltaPct.toFixed(1)}%)`
      : '';
  return {
    direction,
    symbol,
    label: `${signedAmount}${pctPart} vs ${unitLabel}`,
  };
}

export function buildTrendBucketAriaLabel(
  bucket: TrendBucketLike,
  currency = 'USD',
  isMyShare = false,
): string {
  const netLabel = isMyShare ? 'your share net spend' : 'net spend';
  const parts = [
    `${bucket.full_label}: ${formatMinor(bucket.net_spend_minor, currency)} ${netLabel}`,
  ];
  const extras: string[] = [];
  if (bucket.confirmed_refunds_minor > 0) {
    extras.push(`gross ${formatMinor(bucket.gross_spend_minor, currency)}`);
    extras.push(
      `${isMyShare ? 'confirmed credits' : 'confirmed refunds'} ${formatMinor(bucket.confirmed_refunds_minor, currency)}`,
    );
  }
  if (bucket.pending_refunds_minor > 0) {
    extras.push(
      `${isMyShare ? 'pending credits' : 'pending returns'} ${formatMinor(bucket.pending_refunds_minor, currency)}`,
    );
  }
  if (extras.length > 0) {
    parts.push(`(${extras.join(', ')})`);
  }
  return parts.join(' ');
}
