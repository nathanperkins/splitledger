import { formatMinor, minorToInputValue } from './money.ts';

export type RecurringFrequency = 'weekly' | 'monthly' | 'yearly' | 'custom';
export type RecurringIntervalUnit = 'days' | 'weeks' | 'months' | 'years';

export interface RecurringCadence {
  frequency: RecurringFrequency;
  intervalCount: number;
  intervalUnit: RecurringIntervalUnit;
}

export const RECURRING_FREQUENCY_OPTIONS: ReadonlyArray<{
  value: RecurringFrequency;
  label: string;
}> = [
  { value: 'weekly', label: 'Weekly' },
  { value: 'monthly', label: 'Monthly' },
  { value: 'yearly', label: 'Yearly' },
  { value: 'custom', label: 'Custom…' },
];

export const RECURRING_INTERVAL_UNIT_OPTIONS: ReadonlyArray<{
  value: RecurringIntervalUnit;
  singular: string;
  plural: string;
}> = [
  { value: 'days', singular: 'day', plural: 'days' },
  { value: 'weeks', singular: 'week', plural: 'weeks' },
  { value: 'months', singular: 'month', plural: 'months' },
  { value: 'years', singular: 'year', plural: 'years' },
];

export const MAX_INTERVAL_BY_UNIT: Readonly<Record<RecurringIntervalUnit, number>> = {
  days: 365,
  weeks: 52,
  months: 60,
  years: 10,
};

export function normalizeRecurringIntervalUnit(
  raw?: string,
  fallback: RecurringIntervalUnit = 'months',
): RecurringIntervalUnit {
  switch ((raw ?? '').trim().toLowerCase()) {
    case 'day':
    case 'days':
      return 'days';
    case 'week':
    case 'weeks':
      return 'weeks';
    case 'month':
    case 'months':
      return 'months';
    case 'year':
    case 'years':
      return 'years';
    default:
      return fallback;
  }
}

export function getCanonicalPresetMatch(
  count: number,
  unit: RecurringIntervalUnit,
): Exclude<RecurringFrequency, 'custom'> | null {
  if (count !== 1) {
    return null;
  }
  switch (unit) {
    case 'weeks':
      return 'weekly';
    case 'months':
      return 'monthly';
    case 'years':
      return 'yearly';
    default:
      return null;
  }
}

export function validateCustomIntervalCount(
  raw: string,
  unit: RecurringIntervalUnit,
): { value: number | null; error: string } {
  const trimmed = raw.trim();
  const maxCount = MAX_INTERVAL_BY_UNIT[unit];
  if (!/^\d+$/.test(trimmed)) {
    return { value: null, error: `Enter a whole number between 1 and ${maxCount}.` };
  }
  const n = Number(trimmed);
  if (!Number.isSafeInteger(n) || n < 1 || n > maxCount) {
    return { value: null, error: `Enter a number between 1 and ${maxCount} for ${unit}.` };
  }
  return { value: n, error: '' };
}

export function normalizeRecurringCadence(
  rawFreq?: string,
  rawCount?: number,
  rawUnit?: string,
): RecurringCadence {
  const norm = (rawFreq ?? '').trim().toLowerCase();
  if (norm === 'weekly') {
    return { frequency: 'weekly', intervalCount: 1, intervalUnit: 'weeks' };
  }
  if (norm === 'yearly') {
    return { frequency: 'yearly', intervalCount: 1, intervalUnit: 'years' };
  }
  if (norm === 'biweekly') {
    return { frequency: 'custom', intervalCount: 2, intervalUnit: 'weeks' };
  }
  if (norm === 'quarterly') {
    return { frequency: 'custom', intervalCount: 3, intervalUnit: 'months' };
  }
  if (norm === 'semiannual' || norm === 'semi-annual' || norm === 'semi_annual') {
    return { frequency: 'custom', intervalCount: 6, intervalUnit: 'months' };
  }
  if (norm === 'custom' || (norm === '' && rawUnit && rawUnit.trim() !== '')) {
    const unit = normalizeRecurringIntervalUnit(rawUnit, 'months');
    const maxCount = MAX_INTERVAL_BY_UNIT[unit];
    const parsedCount =
      typeof rawCount === 'number' && Number.isInteger(rawCount) && rawCount >= 1
        ? Math.min(rawCount, maxCount)
        : 2;
    const preset = getCanonicalPresetMatch(parsedCount, unit);
    if (preset) {
      return { frequency: preset, intervalCount: 1, intervalUnit: unit };
    }
    return { frequency: 'custom', intervalCount: parsedCount, intervalUnit: unit };
  }
  return { frequency: 'monthly', intervalCount: 1, intervalUnit: 'months' };
}

export function normalizeRecurringFrequency(raw?: string): RecurringFrequency {
  const norm = (raw ?? '').trim().toLowerCase();
  switch (norm) {
    case 'weekly':
      return 'weekly';
    case 'yearly':
      return 'yearly';
    case 'custom':
    case 'biweekly':
    case 'quarterly':
    case 'semiannual':
    case 'semi-annual':
    case 'semi_annual':
      return 'custom';
    default:
      return 'monthly';
  }
}

export function isDayOfMonthAnchored(
  rawFreq?: string,
  rawUnit?: string,
  rawCount?: number,
): boolean {
  const cad = normalizeRecurringCadence(rawFreq, rawCount, rawUnit);
  return cad.intervalUnit === 'months' || cad.intervalUnit === 'years';
}

function singularUnit(unit: RecurringIntervalUnit): string {
  return unit.slice(0, -1);
}

function formatCustomIntervalTitle(count: number, unit: RecurringIntervalUnit): string {
  if (count === 1 && unit === 'days') {
    return 'Daily';
  }
  if (count === 1) {
    return `Every ${singularUnit(unit)}`;
  }
  return `Every ${count} ${unit}`;
}

export function formatFrequencyBadge(raw?: string, rawCount?: number, rawUnit?: string): string {
  const cad = normalizeRecurringCadence(raw, rawCount, rawUnit);
  switch (cad.frequency) {
    case 'weekly':
      return 'Weekly';
    case 'yearly':
      return 'Yearly';
    case 'custom':
      return formatCustomIntervalTitle(cad.intervalCount, cad.intervalUnit);
    default:
      return 'Monthly';
  }
}

export function formatFrequencyAdjective(
  raw?: string,
  rawCount?: number,
  rawUnit?: string,
): string {
  const cad = normalizeRecurringCadence(raw, rawCount, rawUnit);
  switch (cad.frequency) {
    case 'weekly':
      return 'weekly';
    case 'yearly':
      return 'yearly';
    case 'custom':
      if (cad.intervalCount === 1 && cad.intervalUnit === 'days') {
        return 'daily';
      }
      if (cad.intervalCount === 2 && cad.intervalUnit === 'weeks') {
        return 'biweekly';
      }
      if (cad.intervalCount === 3 && cad.intervalUnit === 'months') {
        return 'quarterly';
      }
      if (cad.intervalCount === 6 && cad.intervalUnit === 'months') {
        return 'semi-annual';
      }
      return `${cad.intervalCount}-${singularUnit(cad.intervalUnit)}`;
    default:
      return 'monthly';
  }
}

export function formatFrequencyPhrase(raw?: string, rawCount?: number, rawUnit?: string): string {
  const cad = normalizeRecurringCadence(raw, rawCount, rawUnit);
  switch (cad.frequency) {
    case 'weekly':
      return 'every week';
    case 'yearly':
      return 'every year';
    case 'custom':
      if (cad.intervalCount === 1) {
        return `every ${singularUnit(cad.intervalUnit)}`;
      }
      return `every ${cad.intervalCount} ${cad.intervalUnit}`;
    default:
      return 'every month';
  }
}

export function formatFrequencyPerUnit(raw?: string, rawCount?: number, rawUnit?: string): string {
  const cad = normalizeRecurringCadence(raw, rawCount, rawUnit);
  switch (cad.frequency) {
    case 'weekly':
      return 'week';
    case 'yearly':
      return 'year';
    case 'custom':
      if (cad.intervalCount === 1) {
        return singularUnit(cad.intervalUnit);
      }
      return `${cad.intervalCount} ${cad.intervalUnit}`;
    default:
      return 'month';
  }
}

export function formatFrequencyNextHint(raw?: string, rawCount?: number, rawUnit?: string): string {
  const cad = normalizeRecurringCadence(raw, rawCount, rawUnit);
  switch (cad.frequency) {
    case 'weekly':
      return 'next week';
    case 'yearly':
      return 'next year';
    case 'custom':
      if (cad.intervalCount === 1 && cad.intervalUnit === 'days') {
        return 'tomorrow';
      }
      return `in ${cad.intervalCount} ${cad.intervalUnit}`;
    default:
      return 'next month';
  }
}

const WEEKDAYS = [
  'Sunday',
  'Monday',
  'Tuesday',
  'Wednesday',
  'Thursday',
  'Friday',
  'Saturday',
] as const;

export function formatWeekdayFromISO(isoDate?: string): string {
  const trimmed = (isoDate ?? '').trim();
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(trimmed);
  if (!match) {
    return '';
  }
  const year = Number(match[1]);
  const month = Number(match[2]);
  const day = Number(match[3]);
  const dt = new Date(Date.UTC(year, month - 1, day));
  if (dt.getUTCFullYear() !== year || dt.getUTCMonth() !== month - 1 || dt.getUTCDate() !== day) {
    return '';
  }
  return WEEKDAYS[dt.getUTCDay()] ?? '';
}

export function formatFrequencyWeekdayLabel(
  raw?: string,
  isoDate?: string,
  rawCount?: number,
  rawUnit?: string,
): string {
  const cad = normalizeRecurringCadence(raw, rawCount, rawUnit);
  const weekday = formatWeekdayFromISO(isoDate);
  if (cad.intervalUnit === 'days') {
    return cad.intervalCount === 1 ? 'Every day' : `Every ${cad.intervalCount} days`;
  }
  if (cad.intervalUnit === 'weeks') {
    if (cad.intervalCount === 1) {
      return weekday ? `Every ${weekday}` : 'Every week';
    }
    if (cad.intervalCount === 2) {
      return weekday ? `Every other ${weekday}` : 'Every 2 weeks';
    }
    return weekday
      ? `Every ${cad.intervalCount} weeks on ${weekday}`
      : `Every ${cad.intervalCount} weeks`;
  }
  return '';
}

export function formatFrequencyRepeatDetail(
  raw: string | undefined,
  dayOfMonth: number,
  nextRunDate?: string,
  rawCount?: number,
  rawUnit?: string,
): string {
  const cad = normalizeRecurringCadence(raw, rawCount, rawUnit);
  if (cad.intervalUnit === 'days' || cad.intervalUnit === 'weeks') {
    return formatFrequencyWeekdayLabel(
      cad.frequency,
      nextRunDate,
      cad.intervalCount,
      cad.intervalUnit,
    );
  }
  if (cad.frequency === 'monthly') {
    return `Repeats monthly (day ${dayOfMonth})`;
  }
  if (cad.frequency === 'yearly') {
    return `Repeats yearly (day ${dayOfMonth})`;
  }
  return `Repeats every ${cad.intervalCount} ${cad.intervalUnit} (day ${dayOfMonth})`;
}

export function formatRecurringListCadenceMeta(
  rawFreq: string | undefined,
  dayOfMonth: number,
  nextRunDate: string | undefined,
  rawCount?: number,
  rawUnit?: string,
): string {
  const cad = normalizeRecurringCadence(rawFreq, rawCount, rawUnit);
  if (cad.intervalUnit === 'months' || cad.intervalUnit === 'years') {
    return `Day ${dayOfMonth}`;
  }
  if (cad.intervalUnit === 'days') {
    return '';
  }
  if (
    cad.frequency === 'custom' &&
    cad.intervalUnit === 'weeks' &&
    !formatWeekdayFromISO(nextRunDate)
  ) {
    return '';
  }
  return formatFrequencyWeekdayLabel(
    cad.frequency,
    nextRunDate,
    cad.intervalCount,
    cad.intervalUnit,
  );
}

function formatISODateUTC(dt: Date): string {
  const y = String(dt.getUTCFullYear()).padStart(4, '0');
  const m = String(dt.getUTCMonth() + 1).padStart(2, '0');
  const d = String(dt.getUTCDate()).padStart(2, '0');
  return `${y}-${m}-${d}`;
}

function advanceCalendarMonthsISO(
  year: number,
  monthIndex: number,
  anchorDay: number,
  addMonths: number,
): string {
  const totalMonths = year * 12 + monthIndex + addMonths;
  const nextYear = Math.floor(totalMonths / 12);
  const nextMonthIndex = ((totalMonths % 12) + 12) % 12;
  const lastDay = new Date(Date.UTC(nextYear, nextMonthIndex + 1, 0)).getUTCDate();
  const clampedDay = Math.min(Math.max(1, anchorDay), lastDay);
  return formatISODateUTC(new Date(Date.UTC(nextYear, nextMonthIndex, clampedDay)));
}

/**
 * Advances an ISO YYYY-MM-DD date by one recurrence cycle, mirroring
 * the Go ledger engine's AdvanceRecurringCadenceDate clamping rules.
 */
export function nextRecurringDueDate(
  isoDate: string,
  rawFrequency?: string,
  anchorDay?: number,
  rawCount?: number,
  rawUnit?: string,
): string {
  const trimmed = isoDate.trim();
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(trimmed);
  if (!match) {
    return trimmed;
  }
  const year = Number(match[1]);
  const month = Number(match[2]);
  const day = Number(match[3]);
  const dt = new Date(Date.UTC(year, month - 1, day));
  if (dt.getUTCFullYear() !== year || dt.getUTCMonth() !== month - 1 || dt.getUTCDate() !== day) {
    return trimmed;
  }

  const cad = normalizeRecurringCadence(rawFrequency, rawCount, rawUnit);
  const effectiveAnchor = anchorDay && anchorDay >= 1 && anchorDay <= 31 ? anchorDay : day;
  switch (cad.intervalUnit) {
    case 'days': {
      const next = new Date(Date.UTC(year, month - 1, day + cad.intervalCount));
      return formatISODateUTC(next);
    }
    case 'weeks': {
      const next = new Date(Date.UTC(year, month - 1, day + 7 * cad.intervalCount));
      return formatISODateUTC(next);
    }
    case 'years':
      return advanceCalendarMonthsISO(year, month - 1, effectiveAnchor, 12 * cad.intervalCount);
    default:
      return advanceCalendarMonthsISO(year, month - 1, effectiveAnchor, cad.intervalCount);
  }
}

const MAX_RESUME_ADVANCE_ITERATIONS = 10000;

function isValidStrictISODate(isoDate: string): boolean {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(isoDate);
  if (!match) {
    return false;
  }
  const year = Number(match[1]);
  const month = Number(match[2]);
  const day = Number(match[3]);
  const dt = new Date(Date.UTC(year, month - 1, day));
  return dt.getUTCFullYear() === year && dt.getUTCMonth() === month - 1 && dt.getUTCDate() === day;
}

/**
 * Returns the next occurrence on or after todayIso starting from
 * storedNextRunDate, mirroring the Go ledger NextUpcomingRecurringCadenceDate helper.
 */
export function computeDefaultResumeDate(
  storedNextRunDate: string,
  anchorDay: number,
  rawFrequency: string | undefined,
  todayIso: string,
  rawCount?: number,
  rawUnit?: string,
): string {
  const stored = storedNextRunDate.trim();
  const today = todayIso.trim();
  if (!isValidStrictISODate(stored)) {
    return isValidStrictISODate(today) ? today : stored;
  }
  if (!isValidStrictISODate(today) || stored >= today) {
    return stored;
  }
  const effectiveAnchor = anchorDay >= 1 && anchorDay <= 31 ? anchorDay : 1;
  let current = stored;
  for (let i = 0; i < MAX_RESUME_ADVANCE_ITERATIONS; i += 1) {
    const next = nextRecurringDueDate(current, rawFrequency, effectiveAnchor, rawCount, rawUnit);
    if (next <= current) {
      return today;
    }
    current = next;
    if (current >= today) {
      return current;
    }
  }
  return today;
}

/**
 * Returns true when raw contains more fractional digits than currency supports
 * (including trailing decimal points like "10." for zero-decimal currencies
 * such as JPY). Multi-dot malformed inputs return false so callers can emit a
 * dedicated syntax error instead of a decimal-count error.
 */
export function hasTooManyDecimals(raw: string, currency = 'USD'): boolean {
  const maxDecimals = currency.trim().toUpperCase() === 'JPY' ? 0 : 2;
  const cleaned = raw.trim().replace(/^[¥￥$]\s*/, '');
  const dot = cleaned.indexOf('.');
  if (dot < 0) {
    return false;
  }
  if (maxDecimals === 0) {
    return true;
  }
  const rest = cleaned.slice(dot + 1);
  if (rest.includes('.')) {
    return false;
  }
  return rest.length > maxDecimals;
}

export interface RecurringCadenceGroup<T> {
  key: string;
  frequency: RecurringFrequency;
  intervalCount: number;
  intervalUnit: RecurringIntervalUnit;
  label: string;
  items: T[];
}

const RECURRING_UNIT_ORDER: Readonly<Record<RecurringIntervalUnit, number>> = {
  days: 0,
  weeks: 1,
  months: 2,
  years: 3,
};

const APPROX_DAYS_PER_MONTH = 365.25 / 12;

export function recurringCadenceGroupKey(cad: RecurringCadence): string {
  if (cad.frequency !== 'custom') {
    return cad.frequency;
  }
  return `custom-${cad.intervalCount}-${cad.intervalUnit}`;
}

export function recurringCadenceApproxDays(cad: RecurringCadence): number {
  switch (cad.intervalUnit) {
    case 'days':
      return cad.intervalCount;
    case 'weeks':
      return cad.intervalCount * 7;
    case 'months':
      return cad.intervalCount * APPROX_DAYS_PER_MONTH;
    case 'years':
      return cad.intervalCount * 365.25;
  }
}

export function groupRecurringByCadence<
  T extends {
    id: string;
    frequency?: string;
    interval_count?: number;
    interval_unit?: string;
    amount_minor: number;
    next_run_date?: string;
    payee?: string;
  },
>(rules: readonly T[]): RecurringCadenceGroup<T>[] {
  const buckets = new Map<string, RecurringCadenceGroup<T>>();
  for (const rule of rules) {
    const cad = normalizeRecurringCadence(rule.frequency, rule.interval_count, rule.interval_unit);
    const key = recurringCadenceGroupKey(cad);
    const existing = buckets.get(key);
    if (existing) {
      existing.items.push(rule);
    } else {
      buckets.set(key, {
        key,
        frequency: cad.frequency,
        intervalCount: cad.intervalCount,
        intervalUnit: cad.intervalUnit,
        label: formatFrequencyBadge(cad.frequency, cad.intervalCount, cad.intervalUnit),
        items: [rule],
      });
    }
  }

  const groups = Array.from(buckets.values());
  groups.sort((a, b) => {
    const dayDiff = recurringCadenceApproxDays(a) - recurringCadenceApproxDays(b);
    if (dayDiff !== 0) {
      return dayDiff;
    }
    const presetDiff = (a.frequency === 'custom' ? 1 : 0) - (b.frequency === 'custom' ? 1 : 0);
    if (presetDiff !== 0) {
      return presetDiff;
    }
    const unitDiff = RECURRING_UNIT_ORDER[a.intervalUnit] - RECURRING_UNIT_ORDER[b.intervalUnit];
    if (unitDiff !== 0) {
      return unitDiff;
    }
    return a.intervalCount - b.intervalCount;
  });

  for (const group of groups) {
    group.items.sort((a, b) => {
      if (b.amount_minor !== a.amount_minor) {
        return b.amount_minor - a.amount_minor;
      }
      const aDate = a.next_run_date ?? '';
      const bDate = b.next_run_date ?? '';
      if (aDate !== bDate) {
        return aDate < bDate ? -1 : 1;
      }
      const payeeCmp = (a.payee ?? '').localeCompare(b.payee ?? '');
      if (payeeCmp !== 0) {
        return payeeCmp;
      }
      return a.id.localeCompare(b.id);
    });
  }
  return groups;
}

export function matchesRecurringSearch(
  rule: {
    payee?: string;
    description?: string;
    category?: string;
    tags?: readonly string[];
    paid_by_name?: string;
    amount_minor: number;
    frequency?: string;
    interval_count?: number;
    interval_unit?: string;
    day_of_month?: number;
    next_run_date?: string;
  },
  rawQuery: string,
  currency = 'USD',
): boolean {
  const q = rawQuery.trim().toLowerCase();
  if (q === '') {
    return true;
  }
  const formattedAmt = formatMinor(rule.amount_minor, currency);
  const candidates: string[] = [
    rule.payee ?? '',
    rule.description ?? '',
    rule.category ?? '',
    rule.paid_by_name ?? '',
    formattedAmt,
    formattedAmt.replaceAll(',', ''),
    minorToInputValue(rule.amount_minor, currency),
    formatFrequencyBadge(rule.frequency, rule.interval_count, rule.interval_unit),
    formatFrequencyAdjective(rule.frequency, rule.interval_count, rule.interval_unit),
    formatFrequencyPhrase(rule.frequency, rule.interval_count, rule.interval_unit),
  ];
  if (typeof rule.day_of_month === 'number') {
    candidates.push(
      formatRecurringListCadenceMeta(
        rule.frequency,
        rule.day_of_month,
        rule.next_run_date,
        rule.interval_count,
        rule.interval_unit,
      ),
    );
  } else {
    const weekday = formatFrequencyWeekdayLabel(
      rule.frequency,
      rule.next_run_date,
      rule.interval_count,
      rule.interval_unit,
    );
    if (weekday) {
      candidates.push(weekday);
    }
  }
  if (rule.tags) {
    for (const tag of rule.tags) {
      candidates.push(tag, `#${tag}`);
    }
  }
  return candidates.some((field) => field.toLowerCase().includes(q));
}
