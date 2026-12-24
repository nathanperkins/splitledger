export type RecurringFrequency =
  | 'weekly'
  | 'biweekly'
  | 'monthly'
  | 'quarterly'
  | 'yearly';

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
  if (
    dt.getUTCFullYear() !== year ||
    dt.getUTCMonth() !== month - 1 ||
    dt.getUTCDate() !== day
  ) {
    return '';
  }
  return WEEKDAYS[dt.getUTCDay()] ?? '';
}

export function formatFrequencyWeekdayLabel(
  raw?: string,
  isoDate?: string,
): string {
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
