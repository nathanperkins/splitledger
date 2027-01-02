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
  readonly epochMilliseconds: number;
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
  const month = (((total % 12) + 12) % 12) + 1;
  return `${String(year).padStart(4, '0')}-${String(month).padStart(2, '0')}`;
}

const SHORT_MONTH_LABELS = [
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

const LONG_MONTH_LABELS = [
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

const PLAIN_YEAR_MONTH_RE = /^(\d{4})-(\d{2})$/;
const PLAIN_DATE_PARTS_RE = /^(\d{4})-(\d{2})-(\d{2})$/;

function isLeapYear(year: number): boolean {
  return (year % 4 === 0 && year % 100 !== 0) || year % 400 === 0;
}

function daysInCalendarMonth(year: number, month: number): number {
  switch (month) {
    case 2:
      return isLeapYear(year) ? 29 : 28;
    case 4:
    case 6:
    case 9:
    case 11:
      return 30;
    default:
      return 31;
  }
}

function parseValidPlainDate(
  trimmed: string,
): { year: number; month: number; day: number; yearStr: string; isoDate: string } | null {
  const match = PLAIN_DATE_PARTS_RE.exec(trimmed);
  if (!match?.[1] || !match[2] || !match[3]) {
    return null;
  }
  const year = Number(match[1]);
  const month = Number(match[2]);
  const day = Number(match[3]);
  if (month < 1 || month > 12 || day < 1 || day > daysInCalendarMonth(year, month)) {
    return null;
  }
  return { year, month, day, yearStr: match[1], isoDate: trimmed };
}

export function formatYearMonth(ym: string): string {
  const trimmed = ym.trim();
  if (!trimmed) {
    return '';
  }
  const ymMatch = PLAIN_YEAR_MONTH_RE.exec(trimmed);
  if (ymMatch?.[1] && ymMatch[2]) {
    const year = Number(ymMatch[1]);
    const month = Number(ymMatch[2]);
    if (year >= 1000 && month >= 1 && month <= 12) {
      return `${LONG_MONTH_LABELS[month - 1]} ${year}`;
    }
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

const QUARTER_MONTH_RANGES: Record<number, string> = {
  1: 'Jan – Mar',
  2: 'Apr – Jun',
  3: 'Jul – Sep',
  4: 'Oct – Dec',
};

export function currentYearQuarter(ym = currentYearMonth()): string {
  const match = /^(\d{4})-(\d{2})$/.exec(ym.trim());
  if (!match) {
    const now = new Date();
    const q = Math.floor(now.getMonth() / 3) + 1;
    return `${String(now.getFullYear()).padStart(4, '0')}-Q${q}`;
  }
  const q = Math.floor((Number(match[2]) - 1) / 3) + 1;
  return `${match[1]}-Q${q}`;
}

export function currentYear(ym = currentYearMonth()): string {
  const match = /^(\d{4})/.exec(ym.trim());
  if (match?.[1]) {
    return match[1];
  }
  return String(new Date().getFullYear()).padStart(4, '0');
}

export function shiftYearQuarter(yq: string, deltaQuarters: number): string {
  const match = /^(\d{4})-Q([1-4])$/i.exec(yq.trim());
  if (!match) {
    return yq.trim();
  }
  const minTotal = 1 * 4;
  const maxTotal = 9999 * 4 + 3;
  const rawTotal = Number(match[1]) * 4 + (Number(match[2]) - 1) + deltaQuarters;
  const total = Math.max(minTotal, Math.min(maxTotal, rawTotal));
  const year = Math.floor(total / 4);
  const q = (total % 4) + 1;
  return `${String(year).padStart(4, '0')}-Q${q}`;
}

export function shiftYear(y: string, deltaYears: number): string {
  const match = /^(\d{4})$/.exec(y.trim());
  if (!match) {
    return y.trim();
  }
  const next = Math.max(1, Math.min(9999, Number(match[1]) + deltaYears));
  return String(next).padStart(4, '0');
}

export function formatYearQuarter(yq: string): string {
  const match = /^(\d{4})-Q([1-4])$/i.exec(yq.trim());
  if (!match) {
    return yq.trim();
  }
  return `Q${match[2]} ${match[1]}`;
}

export function formatQuarterMonthsRange(yq: string): string {
  const match = /^(\d{4})-Q([1-4])$/i.exec(yq.trim());
  if (!match) {
    return '';
  }
  return QUARTER_MONTH_RANGES[Number(match[2])] ?? '';
}

export function shiftPlainDate(isoDate: string, deltaDays: number): string {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(isoDate.trim());
  if (!match) {
    return isoDate.trim();
  }
  const y = Number(match[1]);
  const m = Number(match[2]);
  const d = Number(match[3]);
  const probe = new Date(Date.UTC(y, m - 1, d));
  probe.setUTCFullYear(y);
  if (probe.getUTCFullYear() !== y || probe.getUTCMonth() !== m - 1 || probe.getUTCDate() !== d) {
    return isoDate.trim();
  }
  probe.setUTCDate(probe.getUTCDate() + Math.trunc(deltaDays));
  const clampedYear = Math.max(1, Math.min(9999, probe.getUTCFullYear()));
  const outYear = String(clampedYear).padStart(4, '0');
  const outMonth = String(probe.getUTCMonth() + 1).padStart(2, '0');
  const outDay = String(probe.getUTCDate()).padStart(2, '0');
  return `${outYear}-${outMonth}-${outDay}`;
}

export function formatRollingDateRange(fromDate: string, toDate: string): string {
  const f = fromDate.trim();
  const t = toDate.trim();
  if (!f || !t) {
    return f || t;
  }
  if (f === t) {
    return formatDateWithYear(f);
  }
  const fYear = Number(f.slice(0, 4));
  const tYear = Number(t.slice(0, 4));
  if (Number.isFinite(fYear) && Number.isFinite(tYear) && fYear === tYear) {
    const startPart = formatShortDate(f, fYear);
    const endPart = formatDateWithYear(t);
    return `${startPart} – ${endPart}`;
  }
  return `${formatDateWithYear(f)} – ${formatDateWithYear(t)}`;
}

export function formatShortDate(isoDate: string, referenceYear?: number): string {
  const trimmed = isoDate.trim();
  if (!trimmed) {
    return '';
  }
  const refYear = referenceYear ?? Number(todayPlainDate().slice(0, 4));
  const plainParts = parseValidPlainDate(trimmed);
  if (plainParts && plainParts.year >= 1000) {
    const label = `${SHORT_MONTH_LABELS[plainParts.month - 1]} ${plainParts.day}`;
    return plainParts.year !== refYear ? `${label}, ${plainParts.year}` : label;
  }
  const temporal = getTemporal();
  if (temporal) {
    try {
      const plain = temporal.PlainDate.from(trimmed);
      return plain.toLocaleString(
        'en-US',
        plain.year !== refYear
          ? { month: 'short', day: 'numeric', year: 'numeric' }
          : { month: 'short', day: 'numeric' },
      );
    } catch {
      return trimmed;
    }
  }
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(trimmed);
  if (match) {
    const y = Number(match[1]);
    const m = Number(match[2]);
    const d = Number(match[3]);
    const probe = new Date(Date.UTC(y, m - 1, d));
    if (probe.getUTCFullYear() === y && probe.getUTCMonth() === m - 1 && probe.getUTCDate() === d) {
      return new Intl.DateTimeFormat('en-US', {
        month: 'short',
        day: 'numeric',
        ...(y !== refYear ? { year: 'numeric' } : {}),
        timeZone: 'UTC',
      }).format(probe);
    }
  }
  return trimmed;
}

export function formatDateWithYear(isoDate: string): string {
  const trimmed = isoDate.trim();
  if (!trimmed) {
    return '';
  }
  const plainParts = parseValidPlainDate(trimmed);
  if (plainParts && plainParts.year >= 1000) {
    return `${SHORT_MONTH_LABELS[plainParts.month - 1]} ${plainParts.day}, ${plainParts.year}`;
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

export function formatEventDate(rfc3339OrDate: string, referenceYear?: number): string {
  const trimmed = rfc3339OrDate.trim();
  if (!trimmed) {
    return '';
  }
  if (/^\d{4}-\d{2}-\d{2}$/.test(trimmed)) {
    return formatShortDate(trimmed, referenceYear);
  }
  const refYear = referenceYear ?? Number(todayPlainDate().slice(0, 4));
  const temporal = getTemporal();
  if (temporal) {
    try {
      const instant = temporal.Instant.from(trimmed);
      const tz = temporal.Now.timeZoneId();
      const localDate = instant.toZonedDateTimeISO(tz).toPlainDate();
      return localDate.toLocaleString(
        'en-US',
        localDate.year !== refYear
          ? { month: 'short', day: 'numeric', year: 'numeric' }
          : { month: 'short', day: 'numeric' },
      );
    } catch {
      return trimmed.slice(0, 10);
    }
  }
  const epochMs = parseInstantEpochMs(trimmed);
  if (epochMs !== null) {
    const tz = currentTimeZoneId();
    try {
      const localDay = resolveLocalCalendarDay(trimmed, epochMs, tz);
      const localYear = Number(localDay.slice(0, 4));
      return new Intl.DateTimeFormat('en-US', {
        month: 'short',
        day: 'numeric',
        ...(localYear !== refYear ? { year: 'numeric' } : {}),
        timeZone: tz,
      }).format(epochMs);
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

const PLAIN_DATE_RE = /^\d{4}-\d{2}-\d{2}$/;
const RFC3339_INSTANT_RE =
  /^(\d{4})-(\d{2})-(\d{2})[Tt ](\d{2}):(\d{2})(?::(\d{2})(?:\.\d+)?)?(?:[Zz]|([+-])(\d{2}):?(\d{2}))(?:\[[^\]]+\])?$/;

function isValidRfc3339Structure(trimmed: string): boolean {
  const match = RFC3339_INSTANT_RE.exec(trimmed);
  if (!match) {
    return false;
  }
  const year = Number(match[1]);
  const month = Number(match[2]);
  const day = Number(match[3]);
  const hour = Number(match[4]);
  const minute = Number(match[5]);
  const second = match[6] ? Number(match[6]) : 0;
  if (month < 1 || month > 12 || day < 1 || day > 31) {
    return false;
  }
  if (hour > 23 || minute > 59 || second > 60) {
    return false;
  }
  const probe = new Date(Date.UTC(year, month - 1, day));
  if (
    probe.getUTCFullYear() !== year ||
    probe.getUTCMonth() !== month - 1 ||
    probe.getUTCDate() !== day
  ) {
    return false;
  }
  if (match[8] !== undefined && match[9] !== undefined) {
    const offsetHour = Number(match[8]);
    const offsetMinute = Number(match[9]);
    if (offsetHour > 23 || offsetMinute > 59) {
      return false;
    }
  }
  return true;
}

function parseInstantEpochMs(raw: string): number | null {
  const trimmed = raw.trim();
  if (!trimmed || PLAIN_DATE_RE.test(trimmed) || !isValidRfc3339Structure(trimmed)) {
    return null;
  }
  const temporal = getTemporal();
  if (temporal) {
    try {
      const ms = temporal.Instant.from(trimmed).epochMilliseconds;
      if (Number.isFinite(ms)) {
        return ms;
      }
    } catch {
      // Fall through to Date.parse
    }
  }
  const normalized = trimmed.replace(/\[[^\]]+\]$/, '');
  const ms = Date.parse(normalized);
  return Number.isFinite(ms) ? ms : null;
}

export function isTimestampString(raw: string): boolean {
  return parseInstantEpochMs(raw) !== null;
}

export function formatEventDateTime(rfc3339OrDate: string): string {
  const trimmed = rfc3339OrDate.trim();
  if (!trimmed) {
    return '';
  }
  if (PLAIN_DATE_RE.test(trimmed)) {
    return formatDateWithYear(trimmed);
  }
  const epochMs = parseInstantEpochMs(trimmed);
  if (epochMs === null) {
    return trimmed;
  }
  const tz = currentTimeZoneId();
  try {
    return new Intl.DateTimeFormat('en-US', {
      month: 'short',
      day: 'numeric',
      year: 'numeric',
      hour: 'numeric',
      minute: '2-digit',
      timeZoneName: 'short',
      timeZone: tz,
    }).format(epochMs);
  } catch {
    return trimmed;
  }
}

function resolveLocalCalendarDay(raw: string, epochMs: number, tz: string): string {
  const temporal = getTemporal();
  if (temporal) {
    try {
      return temporal.Instant.from(raw)
        .toZonedDateTimeISO(tz)
        .toPlainDate()
        .toString()
        .slice(0, 10);
    } catch {
      // Fall through to Intl
    }
  }
  return new Intl.DateTimeFormat('en-CA', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    timeZone: tz,
  }).format(epochMs);
}

export function formatEventTimeRange(oldestRfc3339: string, newestRfc3339: string): string {
  const oldest = oldestRfc3339.trim();
  const newest = newestRfc3339.trim();
  if (!oldest || !newest || oldest === newest) {
    return formatEventDateTime(newest || oldest);
  }
  const oldestFormatted = formatEventDateTime(oldest);
  const newestFormatted = formatEventDateTime(newest);
  if (oldestFormatted === newestFormatted) {
    return oldestFormatted;
  }
  const oldestMs = parseInstantEpochMs(oldest);
  const newestMs = parseInstantEpochMs(newest);
  if (oldestMs === null || newestMs === null) {
    return `${oldestFormatted} – ${newestFormatted}`;
  }
  const tz = currentTimeZoneId();
  try {
    const oldestDay = resolveLocalCalendarDay(oldest, oldestMs, tz);
    const newestDay = resolveLocalCalendarDay(newest, newestMs, tz);
    if (oldestDay === newestDay) {
      const timeTzFmt = new Intl.DateTimeFormat('en-US', {
        hour: 'numeric',
        minute: '2-digit',
        timeZoneName: 'short',
        timeZone: tz,
      });
      const oldestTzAbbr =
        timeTzFmt.formatToParts(oldestMs).find((p) => p.type === 'timeZoneName')?.value ?? '';
      const newestTzAbbr =
        timeTzFmt.formatToParts(newestMs).find((p) => p.type === 'timeZoneName')?.value ?? '';
      if (oldestTzAbbr && oldestTzAbbr === newestTzAbbr) {
        const datePart = new Intl.DateTimeFormat('en-US', {
          month: 'short',
          day: 'numeric',
          year: 'numeric',
          timeZone: tz,
        }).format(oldestMs);
        const startTimePart = new Intl.DateTimeFormat('en-US', {
          hour: 'numeric',
          minute: '2-digit',
          timeZone: tz,
        }).format(oldestMs);
        return `${datePart}, ${startTimePart} – ${timeTzFmt.format(newestMs)}`;
      }
      return `${oldestFormatted} – ${timeTzFmt.format(newestMs)}`;
    }
  } catch {
    // Fall through to full range
  }
  return `${oldestFormatted} – ${newestFormatted}`;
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
  year: string;
  isoDate: string;
} {
  const trimmed = rfc3339OrDate.trim();
  const plainParts = parseValidPlainDate(trimmed);
  if (plainParts && plainParts.year >= 1000) {
    return {
      month: SHORT_MONTHS[plainParts.month - 1] ?? '',
      day: String(plainParts.day),
      year: plainParts.yearStr,
      isoDate: plainParts.isoDate,
    };
  }
  const plain = resolvePlainDate(trimmed);
  if (plain) {
    const monthIdx = plain.month - 1;
    return {
      month: SHORT_MONTHS[monthIdx] ?? '',
      day: String(plain.day),
      year: String(plain.year).padStart(4, '0'),
      isoDate: plain.toString().slice(0, 10),
    };
  }
  let candidateISO = '';
  const epochMs = parseInstantEpochMs(trimmed);
  if (epochMs !== null) {
    try {
      candidateISO = resolveLocalCalendarDay(trimmed, epochMs, currentTimeZoneId());
    } catch {
      candidateISO = '';
    }
  } else if (PLAIN_DATE_RE.test(trimmed)) {
    candidateISO = trimmed;
  }
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(candidateISO);
  if (match?.[1] && match[2] && match[3]) {
    const [, yStr, mStr, dStr] = match;
    const y = Number(yStr);
    const m = Number(mStr);
    const d = Number(dStr);
    const probe = new Date(Date.UTC(y, m - 1, d));
    probe.setUTCFullYear(y);
    if (
      m >= 1 &&
      m <= 12 &&
      d >= 1 &&
      d <= 31 &&
      probe.getUTCFullYear() === y &&
      probe.getUTCMonth() === m - 1 &&
      probe.getUTCDate() === d
    ) {
      return {
        month: SHORT_MONTHS[m - 1] ?? mStr,
        day: String(d),
        year: yStr,
        isoDate: candidateISO,
      };
    }
  }
  return { month: '', day: trimmed, year: '', isoDate: '' };
}
