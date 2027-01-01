import {
  formatShortDate,
  formatYearMonth,
  shiftYear,
  shiftYearMonth,
  todayPlainDate,
} from './dates.ts';

export const DEFAULT_AROUND_DAYS = 7;
export const MIN_AROUND_DAYS = 1;
export const MAX_AROUND_DAYS = 90;
export const AROUND_DAY_PRESETS = [3, 7, 14, 30] as const;

export type LedgerDateRange =
  | { kind: 'all' }
  | { kind: 'month'; month: string }
  | { kind: 'year'; year: string }
  | { kind: 'around'; date: string; days: number }
  | { kind: 'custom'; from: string; to: string };

export type LedgerDatePreset =
  | 'all'
  | 'this_month'
  | 'last_month'
  | 'last_30_days'
  | 'last_3_months'
  | 'this_year';

export const ALL_LEDGER_DATE_RANGE: LedgerDateRange = { kind: 'all' };

const ISO_DATE_RE = /^(?!0000)(\d{4})-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])$/;
const YEAR_MONTH_RE = /^(?!0000)(\d{4})-(0[1-9]|1[0-2])$/;
const YEAR_RE = /^(?!0000)(\d{4})$/;
const INTEGER_RE = /^\d+$/;

interface TemporalPlainDateOps {
  readonly year: number;
  readonly month: number;
  readonly day: number;
  toString(): string;
  add(
    duration: { days?: number; months?: number },
    options?: { overflow?: 'constrain' },
  ): TemporalPlainDateOps;
  subtract(
    duration: { days?: number; months?: number },
    options?: { overflow?: 'constrain' },
  ): TemporalPlainDateOps;
}

interface TemporalPlainYearMonthOps {
  readonly daysInMonth: number;
}

interface TemporalGlobalOps {
  PlainDate: {
    from(input: string): TemporalPlainDateOps;
  };
  PlainYearMonth: {
    from(input: string): TemporalPlainYearMonthOps;
  };
}

function getTemporalOps(): TemporalGlobalOps | undefined {
  return (globalThis as { Temporal?: TemporalGlobalOps }).Temporal;
}

function daysInCalendarMonth(year: number, month: number): number {
  const probe = new Date(Date.UTC(year, month, 0));
  return probe.getUTCDate();
}

export function isValidISODate(raw: string | null | undefined): boolean {
  if (!raw) {
    return false;
  }
  const trimmed = raw.trim();
  const match = ISO_DATE_RE.exec(trimmed);
  if (!match) {
    return false;
  }
  const year = Number(match[1]);
  const month = Number(match[2]);
  const day = Number(match[3]);
  const probe = new Date(Date.UTC(year, month - 1, day));
  probe.setUTCFullYear(year);
  return (
    probe.getUTCFullYear() === year &&
    probe.getUTCMonth() === month - 1 &&
    probe.getUTCDate() === day
  );
}

export function parseValidISODate(raw: string | null | undefined): string | undefined {
  if (!raw) {
    return undefined;
  }
  const trimmed = raw.trim();
  return isValidISODate(trimmed) ? trimmed : undefined;
}

export function parseValidAroundDays(raw: string | number | null | undefined): number | undefined {
  if (raw === null || raw === undefined) {
    return undefined;
  }
  let num: number;
  if (typeof raw === 'number') {
    if (!Number.isInteger(raw)) {
      return undefined;
    }
    num = raw;
  } else {
    const trimmed = raw.trim();
    if (!trimmed || !INTEGER_RE.test(trimmed)) {
      return undefined;
    }
    num = Number(trimmed);
  }
  if (!Number.isInteger(num) || num < MIN_AROUND_DAYS || num > MAX_AROUND_DAYS) {
    return undefined;
  }
  return num;
}

export function shiftPlainDate(isoDate: string, deltaDays: number): string {
  const trimmed = isoDate.trim();
  if (!isValidISODate(trimmed) || !Number.isInteger(deltaDays)) {
    return trimmed;
  }
  const temporal = getTemporalOps();
  if (temporal) {
    try {
      const plain = temporal.PlainDate.from(trimmed);
      const next =
        deltaDays >= 0 ? plain.add({ days: deltaDays }) : plain.subtract({ days: -deltaDays });
      return next.toString().slice(0, 10);
    } catch {
      // Fall through to UTC calendar arithmetic.
    }
  }
  const [yStr, mStr, dStr] = trimmed.split('-');
  const probe = new Date(Date.UTC(Number(yStr), Number(mStr) - 1, Number(dStr)));
  probe.setUTCFullYear(Number(yStr));
  probe.setUTCDate(probe.getUTCDate() + deltaDays);
  const y = String(probe.getUTCFullYear()).padStart(4, '0');
  const m = String(probe.getUTCMonth() + 1).padStart(2, '0');
  const d = String(probe.getUTCDate()).padStart(2, '0');
  return `${y}-${m}-${d}`;
}

export function subtractMonthsPlainDate(isoDate: string, months: number): string {
  const trimmed = isoDate.trim();
  if (!isValidISODate(trimmed) || !Number.isInteger(months) || months < 0) {
    return trimmed;
  }
  const temporal = getTemporalOps();
  if (temporal) {
    try {
      return temporal.PlainDate.from(trimmed)
        .subtract({ months }, { overflow: 'constrain' })
        .toString()
        .slice(0, 10);
    } catch {
      // Fall through to constrained calendar arithmetic.
    }
  }
  const [yStr, mStr, dStr] = trimmed.split('-');
  const totalMonths = Number(yStr) * 12 + (Number(mStr) - 1) - months;
  const targetYear = Math.max(1, Math.floor(totalMonths / 12));
  const targetMonth = (((totalMonths % 12) + 12) % 12) + 1;
  const maxDay = daysInCalendarMonth(targetYear, targetMonth);
  const targetDay = Math.min(Number(dStr), maxDay);
  return `${String(targetYear).padStart(4, '0')}-${String(targetMonth).padStart(2, '0')}-${String(targetDay).padStart(2, '0')}`;
}

export function monthDateBounds(ym: string): { dateFrom: string; dateTo: string } {
  const trimmed = ym.trim();
  const match = YEAR_MONTH_RE.exec(trimmed);
  if (!match) {
    return { dateFrom: '', dateTo: '' };
  }
  const temporal = getTemporalOps();
  let lastDay: number;
  if (temporal) {
    try {
      lastDay = temporal.PlainYearMonth.from(trimmed).daysInMonth;
    } catch {
      lastDay = daysInCalendarMonth(Number(match[1]), Number(match[2]));
    }
  } else {
    lastDay = daysInCalendarMonth(Number(match[1]), Number(match[2]));
  }
  return {
    dateFrom: `${trimmed}-01`,
    dateTo: `${trimmed}-${String(lastDay).padStart(2, '0')}`,
  };
}

export function resolveLedgerDateRange(range: LedgerDateRange): {
  dateFrom?: string;
  dateTo?: string;
} {
  switch (range.kind) {
    case 'all':
      return {};
    case 'month': {
      const { dateFrom, dateTo } = monthDateBounds(range.month);
      return dateFrom && dateTo ? { dateFrom, dateTo } : {};
    }
    case 'year':
      if (!YEAR_RE.test(range.year)) {
        return {};
      }
      return { dateFrom: `${range.year}-01-01`, dateTo: `${range.year}-12-31` };
    case 'around':
      if (!isValidISODate(range.date)) {
        return {};
      }
      return {
        dateFrom: shiftPlainDate(range.date, -range.days),
        dateTo: shiftPlainDate(range.date, range.days),
      };
    case 'custom': {
      const out: { dateFrom?: string; dateTo?: string } = {};
      if (range.from && isValidISODate(range.from)) {
        out.dateFrom = range.from;
      }
      if (range.to && isValidISODate(range.to)) {
        out.dateTo = range.to;
      }
      return out;
    }
  }
}

export function buildPresetLedgerDateRange(
  preset: LedgerDatePreset,
  today = todayPlainDate(),
): LedgerDateRange {
  const safeToday = parseValidISODate(today) ?? todayPlainDate();
  switch (preset) {
    case 'all':
      return ALL_LEDGER_DATE_RANGE;
    case 'this_month':
      return { kind: 'month', month: safeToday.slice(0, 7) };
    case 'last_month':
      return { kind: 'month', month: shiftYearMonth(safeToday.slice(0, 7), -1) };
    case 'last_30_days':
      return { kind: 'custom', from: shiftPlainDate(safeToday, -29), to: safeToday };
    case 'last_3_months':
      return { kind: 'custom', from: subtractMonthsPlainDate(safeToday, 3), to: safeToday };
    case 'this_year':
      return { kind: 'year', year: safeToday.slice(0, 4) };
  }
}

export function areLedgerDateRangesEqual(a: LedgerDateRange, b: LedgerDateRange): boolean {
  if (a.kind !== b.kind) {
    return false;
  }
  switch (a.kind) {
    case 'all':
      return true;
    case 'month':
      return b.kind === 'month' && a.month === b.month;
    case 'year':
      return b.kind === 'year' && a.year === b.year;
    case 'around':
      return b.kind === 'around' && a.date === b.date && a.days === b.days;
    case 'custom':
      return b.kind === 'custom' && a.from === b.from && a.to === b.to;
  }
}

export function matchesPresetLedgerDateRange(
  range: LedgerDateRange,
  preset: LedgerDatePreset,
  today = todayPlainDate(),
): boolean {
  return areLedgerDateRangesEqual(range, buildPresetLedgerDateRange(preset, today));
}

export function stepLedgerDateRange(range: LedgerDateRange, delta: -1 | 1): LedgerDateRange {
  if (range.kind === 'month') {
    return { kind: 'month', month: shiftYearMonth(range.month, delta) };
  }
  if (range.kind === 'year') {
    return { kind: 'year', year: shiftYear(range.year, delta) };
  }
  return range;
}

const SHORT_MONTH_NAMES = [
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

function formatShortMonthYear(ym: string): string {
  const match = YEAR_MONTH_RE.exec(ym.trim());
  if (!match) {
    return ym;
  }
  const monthName = SHORT_MONTH_NAMES[Number(match[2]) - 1];
  return monthName ? `${monthName} ${match[1]}` : ym;
}

function formatCompactMonthDay(isoDate: string, includeYear: boolean): string {
  const match = ISO_DATE_RE.exec(isoDate.trim());
  if (!match) {
    return isoDate;
  }
  const monthName = SHORT_MONTH_NAMES[Number(match[2]) - 1] ?? match[2];
  const day = Number(match[3]);
  return includeYear ? `${monthName} ${day}, ${match[1]}` : `${monthName} ${day}`;
}

export function formatLedgerDateSpan(dateFrom?: string, dateTo?: string): string {
  const from = (dateFrom ?? '').trim();
  const to = (dateTo ?? '').trim();
  if (!from && !to) {
    return '';
  }
  if (from && !to) {
    return `From ${formatCompactMonthDay(from, true)}`;
  }
  if (!from && to) {
    return `Through ${formatCompactMonthDay(to, true)}`;
  }
  if (from === to) {
    return formatCompactMonthDay(from, true);
  }
  const sameYear = from.slice(0, 4) === to.slice(0, 4);
  const startLabel = formatCompactMonthDay(from, !sameYear);
  const endLabel = formatCompactMonthDay(to, true);
  return `${startLabel} – ${endLabel}`;
}

export function formatLedgerDateTriggerLabel(
  range: LedgerDateRange,
  today = todayPlainDate(),
): string {
  switch (range.kind) {
    case 'all':
      return 'All';
    case 'month':
      return formatShortMonthYear(range.month);
    case 'year':
      return range.year;
    case 'around':
      return `±${range.days}d · ${formatShortDate(range.date, Number(today.slice(0, 4)))}`;
    case 'custom': {
      if (matchesPresetLedgerDateRange(range, 'last_30_days', today)) {
        return 'Last 30 days';
      }
      if (matchesPresetLedgerDateRange(range, 'last_3_months', today)) {
        return 'Last 3 months';
      }
      const refYear = Number(today.slice(0, 4));
      if (range.from && range.to) {
        if (range.from === range.to) {
          return formatCompactMonthDay(range.from, Number(range.from.slice(0, 4)) !== refYear);
        }
        const sameYear = range.from.slice(0, 4) === range.to.slice(0, 4);
        const includeStartYear = !sameYear;
        const includeEndYear = !sameYear || Number(range.to.slice(0, 4)) !== refYear;
        return `${formatCompactMonthDay(range.from, includeStartYear)} – ${formatCompactMonthDay(range.to, includeEndYear)}`;
      }
      if (range.from) {
        return `From ${formatCompactMonthDay(range.from, Number(range.from.slice(0, 4)) !== refYear)}`;
      }
      if (range.to) {
        return `Through ${formatCompactMonthDay(range.to, Number(range.to.slice(0, 4)) !== refYear)}`;
      }
      return 'All';
    }
  }
}

export function formatLedgerActiveRangeHeading(range: LedgerDateRange): {
  primary: string;
  secondary?: string;
} {
  switch (range.kind) {
    case 'all':
      return { primary: 'All dates' };
    case 'month':
      return {
        primary: formatYearMonth(range.month),
        secondary: range.month,
      };
    case 'year':
      return {
        primary: range.year,
        secondary: 'Jan – Dec',
      };
    case 'around': {
      const { dateFrom, dateTo } = resolveLedgerDateRange(range);
      return {
        primary: `±${range.days}d around ${formatCompactMonthDay(range.date, true)}`,
        secondary: formatLedgerDateSpan(dateFrom, dateTo),
      };
    }
    case 'custom': {
      const { dateFrom, dateTo } = resolveLedgerDateRange(range);
      return {
        primary: formatLedgerDateSpan(dateFrom, dateTo),
      };
    }
  }
}
