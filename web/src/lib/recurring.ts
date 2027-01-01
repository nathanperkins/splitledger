export type RecurringFrequency = 'weekly' | 'biweekly' | 'monthly' | 'quarterly' | 'yearly';

export const RECURRING_FREQUENCY_OPTIONS: ReadonlyArray<{
  value: RecurringFrequency;
  label: string;
}> = [
  { value: 'weekly', label: 'Weekly' },
  { value: 'biweekly', label: 'Biweekly' },
  { value: 'monthly', label: 'Monthly' },
  { value: 'quarterly', label: 'Quarterly' },
  { value: 'yearly', label: 'Yearly' },
];

export function normalizeRecurringFrequency(raw?: string): RecurringFrequency {
  switch ((raw ?? '').trim().toLowerCase()) {
    case 'weekly':
      return 'weekly';
    case 'biweekly':
      return 'biweekly';
    case 'quarterly':
      return 'quarterly';
    case 'yearly':
      return 'yearly';
    default:
      return 'monthly';
  }
}

export function isDayOfMonthAnchored(raw?: string): boolean {
  const freq = normalizeRecurringFrequency(raw);
  return freq === 'monthly' || freq === 'quarterly' || freq === 'yearly';
}

export function formatFrequencyBadge(raw?: string): string {
  switch (normalizeRecurringFrequency(raw)) {
    case 'weekly':
      return 'Weekly';
    case 'biweekly':
      return 'Biweekly';
    case 'quarterly':
      return 'Quarterly';
    case 'yearly':
      return 'Yearly';
    default:
      return 'Monthly';
  }
}

export function formatFrequencyAdjective(raw?: string): string {
  return normalizeRecurringFrequency(raw);
}

export function formatFrequencyPhrase(raw?: string): string {
  switch (normalizeRecurringFrequency(raw)) {
    case 'weekly':
      return 'every week';
    case 'biweekly':
      return 'every 2 weeks';
    case 'quarterly':
      return 'every 3 months';
    case 'yearly':
      return 'every year';
    default:
      return 'every month';
  }
}

export function formatFrequencyPerUnit(raw?: string): string {
  switch (normalizeRecurringFrequency(raw)) {
    case 'weekly':
      return 'week';
    case 'biweekly':
      return '2 weeks';
    case 'quarterly':
      return 'quarter';
    case 'yearly':
      return 'year';
    default:
      return 'month';
  }
}

export function formatFrequencyNextHint(raw?: string): string {
  switch (normalizeRecurringFrequency(raw)) {
    case 'weekly':
      return 'next week';
    case 'biweekly':
      return 'in 2 weeks';
    case 'quarterly':
      return 'in 3 months';
    case 'yearly':
      return 'next year';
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

export function formatFrequencyWeekdayLabel(raw?: string, isoDate?: string): string {
  const weekday = formatWeekdayFromISO(isoDate);
  switch (normalizeRecurringFrequency(raw)) {
    case 'weekly':
      return weekday ? `Every ${weekday}` : 'Every week';
    case 'biweekly':
      return weekday ? `Every other ${weekday}` : 'Every 2 weeks';
    default:
      return '';
  }
}

export function formatFrequencyRepeatDetail(
  raw: string | undefined,
  dayOfMonth: number,
  nextRunDate?: string,
): string {
  switch (normalizeRecurringFrequency(raw)) {
    case 'weekly':
    case 'biweekly':
      return formatFrequencyWeekdayLabel(raw, nextRunDate);
    case 'quarterly':
      return `Repeats quarterly (day ${dayOfMonth})`;
    case 'yearly':
      return `Repeats yearly (day ${dayOfMonth})`;
    default:
      return `Repeats monthly (day ${dayOfMonth})`;
  }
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
 * the Go ledger engine's AdvanceRecurringDate clamping rules.
 */
export function nextRecurringDueDate(
  isoDate: string,
  rawFrequency?: string,
  anchorDay?: number,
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

  const freq = normalizeRecurringFrequency(rawFrequency);
  const effectiveAnchor = anchorDay && anchorDay >= 1 && anchorDay <= 31 ? anchorDay : day;
  switch (freq) {
    case 'weekly': {
      const next = new Date(Date.UTC(year, month - 1, day + 7));
      return formatISODateUTC(next);
    }
    case 'biweekly': {
      const next = new Date(Date.UTC(year, month - 1, day + 14));
      return formatISODateUTC(next);
    }
    case 'quarterly':
      return advanceCalendarMonthsISO(year, month - 1, effectiveAnchor, 3);
    case 'yearly':
      return advanceCalendarMonthsISO(year, month - 1, effectiveAnchor, 12);
    default:
      return advanceCalendarMonthsISO(year, month - 1, effectiveAnchor, 1);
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
 * storedNextRunDate, mirroring the Go ledger NextUpcomingRecurringDate helper.
 */
export function computeDefaultResumeDate(
  storedNextRunDate: string,
  anchorDay: number,
  rawFrequency: string | undefined,
  todayIso: string,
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
    const next = nextRecurringDueDate(current, rawFrequency, effectiveAnchor);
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
  frequency: RecurringFrequency;
  label: string;
  items: T[];
}

export function groupRecurringByCadence<
  T extends {
    id: string;
    frequency?: string;
    amount_minor: number;
    next_run_date?: string;
    payee?: string;
  },
>(rules: readonly T[]): RecurringCadenceGroup<T>[] {
  const buckets = new Map<RecurringFrequency, T[]>();
  for (const rule of rules) {
    const frequency = normalizeRecurringFrequency(rule.frequency);
    const list = buckets.get(frequency);
    if (list) {
      list.push(rule);
    } else {
      buckets.set(frequency, [rule]);
    }
  }

  const groups: RecurringCadenceGroup<T>[] = [];
  for (const option of RECURRING_FREQUENCY_OPTIONS) {
    const items = buckets.get(option.value);
    if (!items || items.length === 0) {
      continue;
    }
    items.sort((a, b) => {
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
    groups.push({
      frequency: option.value,
      label: option.label,
      items,
    });
  }
  return groups;
}
