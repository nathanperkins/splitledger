import type { LedgerResponse } from '../../api/client';
import { formatDateWithYear, formatEventDateTime, isTimestampString } from '../../lib/dates';
import { formatMinor, formatNum, formatSignedMinor } from '../../lib/money';
import {
  formatFrequencyBadge,
  formatFrequencyPhrase,
  isDayOfMonthAnchored,
} from '../../lib/recurring';

export type CheckpointItem = NonNullable<LedgerResponse['checkpoints']>[number];

export type JsonRecord = Record<string, unknown>;

export function parseJsonRecord(raw: string | undefined): JsonRecord | null {
  if (!raw || !raw.trim()) {
    return null;
  }
  try {
    const parsed: unknown = JSON.parse(raw);
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as JsonRecord;
    }
    return null;
  } catch {
    return null;
  }
}

export function isPlainObject(value: unknown): value is JsonRecord {
  return Boolean(value && typeof value === 'object' && !Array.isArray(value));
}

export function nonEmptyString(value: unknown): string | null {
  return typeof value === 'string' && value.trim() ? value.trim() : null;
}

export function resolveMemberName(userId: string, memberNames: Map<string, string>): string {
  return memberNames.get(userId) ?? userId;
}

export function formatDayOrdinal(day: number): string {
  const n = Math.trunc(day);
  const mod100 = n % 100;
  if (mod100 >= 11 && mod100 <= 13) {
    return `${n}th`;
  }
  switch (n % 10) {
    case 1:
      return `${n}st`;
    case 2:
      return `${n}nd`;
    case 3:
      return `${n}rd`;
    default:
      return `${n}th`;
  }
}

export function formatMethodLabel(method: string): string {
  switch (method.toLowerCase()) {
    case 'venmo':
      return 'Venmo';
    case 'zelle':
      return 'Zelle';
    case 'cash':
      return 'Cash';
    case 'bank':
      return 'Bank';
    default:
      return method.charAt(0).toUpperCase() + method.slice(1);
  }
}

export function formatModeLabel(mode: string): string {
  switch (mode.toLowerCase()) {
    case 'equal':
      return 'Equal';
    case 'percent':
      return 'Percent';
    case 'shares':
      return 'Shares';
    case 'exact':
      return 'Exact';
    case 'itemized':
      return 'Itemized';
    case 'proportional':
      return 'Proportional';
    case 'items':
      return 'Line items';
    case 'default':
      return 'Group default';
    default:
      return mode.charAt(0).toUpperCase() + mode.slice(1);
  }
}

export function formatImportSourceLabel(source: string): string {
  switch (source.trim().toLowerCase()) {
    case 'splitwise':
      return 'Splitwise JSON';
    case 'usaa':
      return 'USAA';
    case 'citi':
      return 'Citi';
    case 'usbank':
      return 'U.S. Bank';
    case 'bilt':
      return 'Bilt';
    case 'pdf':
      return 'PDF statement';
    case 'generic':
    case '':
      return 'Statement';
    default:
      return source.trim();
  }
}

export function formatHumanLabel(key: string): string {
  const known: Record<string, string> = {
    payee: 'Payee',
    description: 'Description',
    expense_date: 'Date',
    refund_date: 'Refund date',
    settled_date: 'Settled date',
    amount_minor: 'Amount',
    // Legacy activity log keys written before migration 014.
    amount_cents: 'Amount',
    paid_by_user_id: 'Paid by',
    paid_by_name: 'Paid by',
    received_by_user_id: 'Received by',
    received_by_name: 'Received by',
    from_user_id: 'From',
    from_name: 'From',
    to_user_id: 'To',
    to_name: 'To',
    split_mode: 'Split mode',
    split_config: 'Split rule',
    default_split_mode: 'Default split mode',
    default_split_config: 'Default split rule',
    splits: 'Splits',
    credited_by_user: 'Credited splits',
    category: 'Category',
    categories: 'Categories',
    tags: 'Tags',
    metadata: 'Metadata',
    mode: 'Mode',
    status: 'Status',
    note: 'Note',
    method: 'Method',
    frequency: 'Frequency',
    interval_count: 'Interval count',
    interval_unit: 'Interval unit',
    day_of_month: 'Day of month',
    next_run_date: 'Next run',
    active: 'Active',
    deleted: 'Deleted',
    checkpoints: 'Checkpoints stamped',
    adjustment_delta_minor: 'Adjustment delta',
    adjustment_delta_cents: 'Adjustment delta',
    adjustment_detail: 'Adjustment note',
    participants: 'Participants',
    percents: 'Percentages',
    shares: 'Shares',
    exact_minor: 'Exact amounts',
    exact_cents: 'Exact amounts',
    name: 'Name',
    icon: 'Icon',
    simplify_debts: 'Simplify Debts',
    receipt_uri: 'Receipt',
    receipt_count: 'Receipts',
  };
  if (known[key]) {
    return known[key];
  }
  const spaced = key.replaceAll('_', ' ').trim();
  return spaced ? spaced.charAt(0).toUpperCase() + spaced.slice(1) : key;
}

export function formatWeightEntries(
  obj: JsonRecord,
  memberNames: Map<string, string>,
  kind: 'minor' | 'percent' | 'shares',
  currency = 'USD',
): string {
  const parts = Object.entries(obj)
    .sort(([a], [b]) =>
      resolveMemberName(a, memberNames).localeCompare(resolveMemberName(b, memberNames)),
    )
    .map(([uid, val]) => {
      const name = resolveMemberName(uid, memberNames);
      if (typeof val !== 'number' || !Number.isFinite(val)) {
        return `${name}: ${String(val ?? '—')}`;
      }
      if (kind === 'minor') {
        return `${name}: ${formatMinor(val, currency)}`;
      }
      if (kind === 'percent') {
        return `${name}: ${formatNum(val)}%`;
      }
      return `${name}: ${formatNum(val)}`;
    });
  return parts.length > 0 ? parts.join(' · ') : 'None';
}

export function formatSplitConfig(
  cfg: JsonRecord,
  mode: string | null,
  memberNames: Map<string, string>,
  totalMemberCount: number,
  currency = 'USD',
): string {
  const segments: string[] = [];
  if (Array.isArray(cfg.participants)) {
    const ids = cfg.participants.filter((v): v is string => typeof v === 'string');
    if (ids.length === 0 || (totalMemberCount > 0 && ids.length === totalMemberCount)) {
      segments.push('All members');
    } else {
      segments.push(
        ids
          .map((id) => resolveMemberName(id, memberNames))
          .sort((a, b) => a.localeCompare(b))
          .join(', '),
      );
    }
  }
  if (isPlainObject(cfg.percents) && Object.keys(cfg.percents).length > 0) {
    segments.push(formatWeightEntries(cfg.percents, memberNames, 'percent', currency));
  }
  if (isPlainObject(cfg.shares) && Object.keys(cfg.shares).length > 0) {
    segments.push(formatWeightEntries(cfg.shares, memberNames, 'shares', currency));
  }
  const exactMap =
    isPlainObject(cfg.exact_minor) && Object.keys(cfg.exact_minor).length > 0
      ? cfg.exact_minor
      : isPlainObject(cfg.exact_cents)
        ? cfg.exact_cents
        : null;
  if (exactMap && Object.keys(exactMap).length > 0) {
    segments.push(formatWeightEntries(exactMap, memberNames, 'minor', currency));
  }
  if (segments.length > 0) {
    return segments.join(' · ');
  }
  if (mode === 'equal') {
    return 'All members equally';
  }
  if (mode === 'default') {
    return 'Follows group default';
  }
  return '—';
}

export function formatFieldValue(
  key: string,
  value: unknown,
  record: JsonRecord,
  memberNames: Map<string, string>,
  totalMemberCount: number,
  groupCurrency = 'USD',
): string {
  const recCurrency = nonEmptyString(record.currency) ?? groupCurrency;
  if (value === null || value === undefined) {
    if (key === 'receipt_uri' || key === 'receipt_count') {
      return 'None';
    }
    return '—';
  }
  if (typeof value === 'boolean') {
    if (key === 'active') {
      return value ? 'Active' : 'Stopped';
    }
    return value ? 'Yes' : 'No';
  }
  if (typeof value === 'number') {
    if (!Number.isFinite(value)) {
      return '—';
    }
    if (key === 'receipt_count') {
      return value <= 0 ? 'None' : value === 1 ? '1 page' : `${value} pages`;
    }
    if (key === 'original_amount_minor') {
      const origCur = nonEmptyString(record.original_currency) ?? recCurrency;
      return formatMinor(value, origCur);
    }
    if (key === 'adjustment_delta_minor' || key === 'adjustment_delta_cents') {
      return formatSignedMinor(value, recCurrency);
    }
    if (key.endsWith('_minor') || key.endsWith('_cents')) {
      return formatMinor(value, recCurrency);
    }
    if (key === 'day_of_month') {
      const freq = nonEmptyString(record.frequency) ?? 'monthly';
      const count = typeof record.interval_count === 'number' ? record.interval_count : undefined;
      const unit = nonEmptyString(record.interval_unit) ?? undefined;
      if (!isDayOfMonthAnchored(freq, unit, count)) {
        return '—';
      }
      const phrase = formatFrequencyPhrase(freq, count, unit);
      return `${phrase.charAt(0).toUpperCase()}${phrase.slice(1)} on the ${formatDayOrdinal(value)}`;
    }
    return formatNum(value);
  }
  if (typeof value === 'string') {
    const trimmed = value.trim();
    if (key === 'receipt_uri') {
      return trimmed ? 'Attached' : 'None';
    }
    if (!trimmed) {
      return '—';
    }
    if (key.endsWith('_user_id')) {
      return resolveMemberName(trimmed, memberNames);
    }
    if (key === 'method') {
      return formatMethodLabel(trimmed);
    }
    if (key === 'frequency') {
      const count = typeof record.interval_count === 'number' ? record.interval_count : undefined;
      const unit = nonEmptyString(record.interval_unit) ?? undefined;
      return formatFrequencyBadge(trimmed, count, unit);
    }
    if (key === 'mode' || key === 'split_mode' || key === 'default_split_mode') {
      return formatModeLabel(trimmed);
    }
    if (key === 'status') {
      return trimmed.charAt(0).toUpperCase() + trimmed.slice(1);
    }
    if (key.endsWith('_date')) {
      return formatDateWithYear(trimmed);
    }
    if (key.endsWith('_at')) {
      return isTimestampString(trimmed) ? formatEventDateTime(trimmed) : trimmed;
    }
    return trimmed;
  }
  if (Array.isArray(value)) {
    if (value.length === 0) {
      return key === 'participants' ? 'All members' : 'None';
    }
    if (key === 'tags') {
      return value.map((v) => `#${String(v)}`).join(' ');
    }
    if (key === 'participants' || key === 'user_ids') {
      return value.map((v) => resolveMemberName(String(v), memberNames)).join(', ');
    }
    return value
      .map((item) =>
        isPlainObject(item)
          ? formatNestedRecord(item, memberNames, totalMemberCount, recCurrency)
          : String(item),
      )
      .join(', ');
  }
  if (isPlainObject(value)) {
    if (key === 'default_split_config' || key === 'split_config') {
      const modeVal =
        nonEmptyString(record.default_split_mode) ?? nonEmptyString(record.split_mode);
      return formatSplitConfig(value, modeVal, memberNames, totalMemberCount, recCurrency);
    }
    if (
      key === 'splits' ||
      key === 'credited_by_user' ||
      key === 'exact_minor' ||
      key === 'exact_cents'
    ) {
      return formatWeightEntries(value, memberNames, 'minor', recCurrency);
    }
    if (key === 'percents') {
      return formatWeightEntries(value, memberNames, 'percent', recCurrency);
    }
    if (key === 'shares') {
      return formatWeightEntries(value, memberNames, 'shares', recCurrency);
    }
    if (key === 'metadata') {
      const entries = Object.entries(value);
      if (entries.length === 0) {
        return 'None';
      }
      return entries
        .sort(([a], [b]) => a.localeCompare(b))
        .map(([k, v]) => `${k}: ${String(v ?? '')}`)
        .join(' · ');
    }
    return formatNestedRecord(value, memberNames, totalMemberCount, recCurrency);
  }
  return String(value);
}

export function formatNestedRecord(
  obj: JsonRecord,
  memberNames: Map<string, string>,
  totalMemberCount: number,
  groupCurrency = 'USD',
): string {
  const entries = Object.entries(obj);
  if (entries.length === 0) {
    return 'None';
  }
  return entries
    .map(
      ([k, v]) =>
        `${formatHumanLabel(k)}: ${formatFieldValue(k, v, obj, memberNames, totalMemberCount, groupCurrency)}`,
    )
    .join(' · ');
}
