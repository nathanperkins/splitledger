/**
 * Location-agnostic YYYY-MM-DD and YYYY-MM calendar date helpers powered by Temporal.
 * Falls back to dynamically importing temporal-polyfill only when native Temporal is absent.
 */

interface TemporalPlainDateLike {
  readonly year: number;
  readonly month: number;
  readonly day: number;
  toString(): string;
  toPlainYearMonth(): TemporalPlainYearMonthLike;
  toLocaleString(locales?: string, options?: Intl.DateTimeFormatOptions): string;
}

interface TemporalPlainYearMonthLike {
  readonly year: number;
  readonly month: number;
  toString(): string;
  add(duration: { months?: number; years?: number }): TemporalPlainYearMonthLike;
  subtract(duration: { months?: number; years?: number }): TemporalPlainYearMonthLike;
  toPlainDate(day: { day: number }): TemporalPlainDateLike;
}

interface TemporalInstantLike {
  toZonedDateTimeISO(tz: string): {
    toPlainDate(): TemporalPlainDateLike;
    hour: number;
    minute: number;
  };
}

interface TemporalNamespaceLike {
  Now: {
    plainDateISO(): TemporalPlainDateLike;
    timeZoneId(): string;
  };
  PlainDate: {
    from(input: string): TemporalPlainDateLike;
  };
  PlainYearMonth: {
    from(input: string): TemporalPlainYearMonthLike;
  };
  Instant: {
    from(input: string): TemporalInstantLike;
  };
}

function getTemporal(): TemporalNamespaceLike | undefined {
  return (globalThis as { Temporal?: TemporalNamespaceLike }).Temporal;
}

export async function ensureTemporal(): Promise<void> {
  if (typeof getTemporal() === 'undefined') {
    const mod = await import('temporal-polyfill');
    (globalThis as { Temporal?: unknown }).Temporal = mod.Temporal;
  }
}

export function todayPlainDate(): string {
  const temporal = getTemporal();
  if (temporal) {
    return temporal.Now.plainDateISO().toString();
  }
  const now = new Date();
  const y = now.getFullYear();
  const m = String(now.getMonth() + 1).padStart(2, '0');
  const d = String(now.getDate()).padStart(2, '0');
  return `${y}-${m}-${d}`;
}

export function currentYearMonth(): string {
  const temporal = getTemporal();
  if (temporal) {
    try {
      return temporal.Now.plainDateISO().toPlainYearMonth().toString().slice(0, 7);
    } catch {
      return todayPlainDate().slice(0, 7);
    }
  }
  return todayPlainDate().slice(0, 7);
}

export function currentTimeZoneId(): string {
  const temporal = getTemporal();
  if (temporal) {
    try {
      const tz = temporal.Now.timeZoneId();
      if (tz && tz.trim()) {
        return tz.trim();
      }
    } catch {
      // Fall through to Intl
    }
  }
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  } catch {
    return 'UTC';
  }
}

export function shiftYearMonth(ym: string, deltaMonths: number): string {
  const trimmed = ym.trim();
  const temporal = getTemporal();
  if (temporal) {
    try {
      const parsed = temporal.PlainYearMonth.from(trimmed);
      const next =
        deltaMonths >= 0
          ? parsed.add({ months: deltaMonths })
          : parsed.subtract({ months: -deltaMonths });
      return next.toString().slice(0, 7);
    } catch {
      // Fall through to pure integer month arithmetic
    }
  }
  const match = /^(\d{4})-(\d{2})$/.exec(trimmed);
  if (!match) {
    return trimmed;
  }
  const total = Number(match[1]) * 12 + (Number(match[2]) - 1) + deltaMonths;
  const year = Math.floor(total / 12);
  const month = (total % 12 + 12) % 12 + 1;
  return `${String(year).padStart(4, '0')}-${String(month).padStart(2, '0')}`;
}

export function formatYearMonth(ym: string): string {
  const trimmed = ym.trim();
  if (!trimmed) {
    return '';
  }
  const temporal = getTemporal();
  if (temporal) {
    try {
      const plainDate = temporal.PlainYearMonth.from(trimmed).toPlainDate({ day: 1 });
      return plainDate.toLocaleString('en-US', { month: 'long', year: 'numeric' });
    } catch {
      // Fall through
    }
  }
  return trimmed;
}

export function formatShortDate(isoDate: string): string {
  const trimmed = isoDate.trim();
  if (!trimmed) {
    return '';
  }
  const temporal = getTemporal();
  if (temporal) {
    try {
      const plain = temporal.PlainDate.from(trimmed);
      return plain.toLocaleString('en-US', { month: 'short', day: 'numeric' });
    } catch {
      return trimmed;
    }
  }
  return trimmed;
}

export function formatDateWithYear(isoDate: string): string {
  const trimmed = isoDate.trim();
  if (!trimmed) {
    return '';
  }
  const temporal = getTemporal();
  if (temporal) {
    try {
      const plain = temporal.PlainDate.from(trimmed);
      return plain.toLocaleString('en-US', {
        month: 'short',
        day: 'numeric',
        year: 'numeric',
      });
    } catch {
      return trimmed;
    }
  }
  return trimmed;
}

export function formatEventDate(rfc3339OrDate: string): string {
  const trimmed = rfc3339OrDate.trim();
  if (!trimmed) {
    return '';
  }
  if (/^\d{4}-\d{2}-\d{2}$/.test(trimmed)) {
    return formatShortDate(trimmed);
  }
  const temporal = getTemporal();
  if (temporal) {
    try {
      const instant = temporal.Instant.from(trimmed);
      const tz = temporal.Now.timeZoneId();
      const localDate = instant.toZonedDateTimeISO(tz).toPlainDate();
      return localDate.toLocaleString('en-US', { month: 'short', day: 'numeric' });
    } catch {
      return trimmed.slice(0, 10);
    }
  }
  return trimmed.slice(0, 10);
}

export function formatEventDateWithYear(rfc3339OrDate: string): string {
  const trimmed = rfc3339OrDate.trim();
  if (!trimmed) {
    return '';
  }
  if (/^\d{4}-\d{2}-\d{2}$/.test(trimmed)) {
    return formatDateWithYear(trimmed);
  }
  const temporal = getTemporal();
  if (temporal) {
    try {
      const instant = temporal.Instant.from(trimmed);
      const tz = temporal.Now.timeZoneId();
      const localDate = instant.toZonedDateTimeISO(tz).toPlainDate();
      return localDate.toLocaleString('en-US', {
        month: 'short',
        day: 'numeric',
        year: 'numeric',
      });
    } catch {
      return formatDateWithYear(trimmed.slice(0, 10));
    }
  }
  return formatDateWithYear(trimmed.slice(0, 10));
}

function resolvePlainDate(rfc3339OrDate: string): TemporalPlainDateLike | null {
  const trimmed = rfc3339OrDate.trim();
  if (!trimmed) {
    return null;
  }
  const temporal = getTemporal();
  if (!temporal) {
    return null;
  }
  try {
    if (/^\d{4}-\d{2}-\d{2}$/.test(trimmed)) {
      return temporal.PlainDate.from(trimmed);
    }
    const instant = temporal.Instant.from(trimmed);
    const tz = temporal.Now.timeZoneId();
    return instant.toZonedDateTimeISO(tz).toPlainDate();
  } catch {
    if (/^\d{4}-\d{2}-\d{2}/.test(trimmed)) {
      try {
        return temporal.PlainDate.from(trimmed.slice(0, 10));
      } catch {
        return null;
      }
    }
    return null;
  }
}

export function getEventYearMonth(rfc3339OrDate: string): string {
  const trimmed = rfc3339OrDate.trim();
  if (!trimmed) {
    return '';
  }
  if (/^\d{4}-\d{2}-\d{2}$/.test(trimmed)) {
    return trimmed.slice(0, 7);
  }
  const plain = resolvePlainDate(trimmed);
  if (plain) {
    return plain.toPlainYearMonth().toString().slice(0, 7);
  }
  return /^\d{4}-\d{2}/.test(trimmed) ? trimmed.slice(0, 7) : '';
}

const SHORT_MONTHS = [
  'JAN',
  'FEB',
  'MAR',
  'APR',
  'MAY',
  'JUN',
  'JUL',
  'AUG',
  'SEP',
  'OCT',
  'NOV',
  'DEC',
] as const;

export function getDateBadgeParts(rfc3339OrDate: string): {
  month: string;
  day: string;
  isoDate: string;
} {
  const plain = resolvePlainDate(rfc3339OrDate);
  if (plain) {
    const monthIdx = plain.month - 1;
    return {
      month: SHORT_MONTHS[monthIdx] ?? '',
      day: String(plain.day),
      isoDate: plain.toString().slice(0, 10),
    };
  }
  const trimmed = rfc3339OrDate.trim();
  const match = /^(\d{4})-(\d{2})-(\d{2})/.exec(trimmed);
  if (match) {
    const monthIdx = Number(match[2]) - 1;
    return {
      month: SHORT_MONTHS[monthIdx] ?? match[2],
      day: String(Number(match[3])),
      isoDate: `${match[1]}-${match[2]}-${match[3]}`,
    };
  }
  return { month: '', day: trimmed, isoDate: '' };
}
