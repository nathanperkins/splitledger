/**
 * Location-agnostic YYYY-MM-DD calendar date helpers powered by Temporal.PlainDate.
 * Falls back to dynamically importing temporal-polyfill only when native Temporal is absent.
 */

interface TemporalPlainDateLike {
  readonly year: number;
  readonly month: number;
  readonly day: number;
  toString(): string;
  toLocaleString(locales?: string, options?: Intl.DateTimeFormatOptions): string;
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
