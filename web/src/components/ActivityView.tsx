import { Fragment, useEffect, useMemo, useRef, useState } from 'react';
import {
  api,
  type ActivityActorOptionDTO,
  type ActivityLogDTO,
  type GroupMemberDTO,
  type ImportBatchItemPageDTO,
  type LedgerResponse,
  type SettlementDTO,
} from '../api/client';
import {
  currentTimeZoneId,
  formatDateWithYear,
  formatEventDateTime,
  formatYearMonth,
  getEventYearMonth,
  isTimestampString,
} from '../lib/dates';
import {
  ACTIVITY_CATEGORY_OPTIONS,
  ACTIVITY_SOURCE_OPTIONS,
  DEFAULT_ACTIVITY_FILTERS,
  hasActiveActivityFilters,
  type ActivityFilterState,
} from '../lib/activityFilter';
import {
  buildExpenseDiffLines,
  partitionExpenseDiffLines,
  type ExpenseDiffLine,
} from '../lib/expenseDiff';
import {
  actionBadgeClass,
  formatActivityAgentLabel,
  formatActivityGroupSummary,
  groupActivities,
} from '../lib/activityGrouping';
import { formatMinor, formatNum, formatSignedMinor } from '../lib/money';
import { CopyLinkButton } from './CopyLinkButton';
import { DateBadge, MonthDivider } from './DateBadge';
import { UserAvatar } from './UserAvatar';
import {
  formatFrequencyBadge,
  formatFrequencyPhrase,
  formatFrequencyWeekdayLabel,
  formatWeekdayFromISO,
  isDayOfMonthAnchored,
} from '../lib/recurring';

type CheckpointItem = NonNullable<LedgerResponse['checkpoints']>[number];

interface ActivityViewProps {
  groupId: string;
  refreshTick?: number;
  groupCurrency?: string;
  members: GroupMemberDTO[];
  openSettlements: SettlementDTO[];
  checkpoints: CheckpointItem[];
  onRestore: (activity: ActivityLogDTO) => Promise<void>;
  onOpenExpense: (expenseId: string) => void;
  onOpenSettlement: (checkpointId: string) => void;
  onViewLedger: () => void;
  onViewRecurring: () => void;
  onOpenRecurring?: (ruleId: string) => void;
}

type JsonRecord = Record<string, unknown>;

function parseJsonRecord(raw: string | undefined): JsonRecord | null {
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

function isPlainObject(value: unknown): value is JsonRecord {
  return Boolean(value && typeof value === 'object' && !Array.isArray(value));
}

function nonEmptyString(value: unknown): string | null {
  return typeof value === 'string' && value.trim() ? value.trim() : null;
}

function resolveMemberName(
  userId: string,
  memberNames: Map<string, string>,
): string {
  return memberNames.get(userId) ?? userId;
}

function formatDayOrdinal(day: number): string {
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

function formatMethodLabel(method: string): string {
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

function formatModeLabel(mode: string): string {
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

function formatHumanLabel(key: string): string {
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
  };
  if (known[key]) {
    return known[key];
  }
  const spaced = key.replaceAll('_', ' ').trim();
  return spaced ? spaced.charAt(0).toUpperCase() + spaced.slice(1) : key;
}

function formatWeightEntries(
  obj: JsonRecord,
  memberNames: Map<string, string>,
  kind: 'minor' | 'percent' | 'shares',
  currency = 'USD',
): string {
  const parts = Object.entries(obj)
    .sort(([a], [b]) =>
      resolveMemberName(a, memberNames).localeCompare(
        resolveMemberName(b, memberNames),
      ),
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

function formatSplitConfig(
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

function formatFieldValue(
  key: string,
  value: unknown,
  record: JsonRecord,
  memberNames: Map<string, string>,
  totalMemberCount: number,
  groupCurrency = 'USD',
): string {
  const recCurrency = nonEmptyString(record.currency) ?? groupCurrency;
  if (value === null || value === undefined) {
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
      if (!isDayOfMonthAnchored(freq)) {
        return '—';
      }
      const phrase = formatFrequencyPhrase(freq);
      return `${phrase.charAt(0).toUpperCase()}${phrase.slice(1)} on the ${formatDayOrdinal(value)}`;
    }
    return formatNum(value);
  }
  if (typeof value === 'string') {
    const trimmed = value.trim();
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
      return formatFrequencyBadge(trimmed);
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
      return value
        .map((v) => resolveMemberName(String(v), memberNames))
        .join(', ');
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
        nonEmptyString(record.default_split_mode) ??
        nonEmptyString(record.split_mode);
      return formatSplitConfig(value, modeVal, memberNames, totalMemberCount, recCurrency);
    }
    if (key === 'splits' || key === 'credited_by_user' || key === 'exact_minor' || key === 'exact_cents') {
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

function formatNestedRecord(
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

interface DetailRow {
  key: string;
  label: string;
  value: string;
  mono?: boolean;
}

interface DiffRow {
  key: string;
  label: string;
  before: string;
  after: string;
}

const SKIP_GENERIC_KEYS = new Set([
  'id',
  'group_id',
  'expense_id',
  'refund_id',
  'settlement_id',
  'source_expense_id',
  'created_by',
  'created_at',
  'updated_at',
  'icon',
  'is_due',
  'currency',
]);

function isRefundActivity(a: ActivityLogDTO): boolean {
  return a.entity_type === 'refund' || a.action.startsWith('refund_');
}

function isRecurringActivity(a: ActivityLogDTO): boolean {
  return a.entity_type === 'recurring' || a.action.startsWith('recurring_');
}

function isSettlementActivity(a: ActivityLogDTO): boolean {
  return a.entity_type === 'settlement' || a.action === 'settled';
}

function isImportBatchActivity(a: ActivityLogDTO): boolean {
  return a.entity_type === 'import_batch' || a.action === 'imported';
}

function formatImportSourceLabel(source: string): string {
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

interface ImportBatchPreviewItem {
  entityType: string;
  id: string;
  expenseId?: string;
  action?: string;
  title: string;
  date: string;
  amountMinor: number | null;
  currency: string;
  status?: ImportBatchItemPageDTO['status'];
  deleted?: boolean;
}

function parseImportBatchItems(raw: unknown, fallbackCurrency: string): ImportBatchPreviewItem[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  const items: ImportBatchPreviewItem[] = [];
  for (const entry of raw) {
    if (!isPlainObject(entry)) {
      continue;
    }
    const entityType = nonEmptyString(entry.entity_type) ?? 'expense';
    const id = nonEmptyString(entry.id) ?? '';
    const title = nonEmptyString(entry.title) ?? entityType;
    const date = nonEmptyString(entry.date) ?? '';
    const amountMinor =
      typeof entry.amount_minor === 'number' && Number.isFinite(entry.amount_minor)
        ? entry.amount_minor
        : null;
    const currency = nonEmptyString(entry.currency) ?? fallbackCurrency;
    const expenseId = nonEmptyString(entry.expense_id) ?? undefined;
    const action = nonEmptyString(entry.action) ?? undefined;
    items.push({
      entityType,
      id,
      expenseId,
      action,
      title,
      date,
      amountMinor,
      currency,
    });
  }
  return items;
}

interface RecurringBulkLinkPreviewItem {
  expenseId: string;
  title: string;
  expenseDate: string;
  amountMinor: number | null;
  currency: string;
  previousRecurringRuleId?: string;
  previousRecurringRuleTitle?: string;
}

function parseRecurringBulkLinkItems(
  raw: unknown,
  fallbackCurrency: string,
): RecurringBulkLinkPreviewItem[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  const items: RecurringBulkLinkPreviewItem[] = [];
  for (const entry of raw) {
    if (!isPlainObject(entry)) {
      continue;
    }
    const expenseId = nonEmptyString(entry.expense_id) ?? '';
    if (!expenseId) {
      continue;
    }
    items.push({
      expenseId,
      title: nonEmptyString(entry.title) ?? 'Expense',
      expenseDate: nonEmptyString(entry.expense_date) ?? '',
      amountMinor:
        typeof entry.amount_minor === 'number' && Number.isFinite(entry.amount_minor)
          ? entry.amount_minor
          : null,
      currency: nonEmptyString(entry.currency) ?? fallbackCurrency,
      previousRecurringRuleId: nonEmptyString(entry.previous_recurring_rule_id) ?? undefined,
      previousRecurringRuleTitle: nonEmptyString(entry.previous_recurring_rule_title) ?? undefined,
    });
  }
  return items;
}

function parseSettlementSummaryFallback(
  summary: string,
): { from?: string; to?: string; amount?: string; method?: string } {
  const m = /^(.+?)\s+paid\s+(.+?)\s+(\$[\d,]+(?:\.\d{2})?)\s+via\s+([A-Za-z0-9_-]+)/i.exec(
    summary.trim(),
  );
  if (!m) {
    return {};
  }
  return {
    from: m[1].trim(),
    to: m[2].trim(),
    amount: m[3].trim(),
    method: formatMethodLabel(m[4].trim()),
  };
}

function extractParentExpenseId(
  a: ActivityLogDTO,
  before: JsonRecord | null,
  after: JsonRecord | null,
): string | null {
  if (isRefundActivity(a)) {
    const fromJson =
      nonEmptyString(after?.expense_id) ?? nonEmptyString(before?.expense_id);
    if (fromJson) {
      return fromJson;
    }
    if (a.entity_type === 'expense' && a.entity_id.trim()) {
      return a.entity_id.trim();
    }
    return null;
  }
  if (isRecurringActivity(a)) {
    return (
      nonEmptyString(after?.source_expense_id) ??
      nonEmptyString(before?.source_expense_id)
    );
  }
  if (a.action === 'bulk_edited') {
    return null;
  }
  if (a.entity_type === 'expense' && a.entity_id.trim()) {
    return a.entity_id.trim();
  }
  return null;
}

function buildGenericDetailRows(
  record: JsonRecord,
  memberNames: Map<string, string>,
  totalMemberCount: number,
  groupCurrency = 'USD',
): DetailRow[] {
  const rows: DetailRow[] = [];
  for (const [key, value] of Object.entries(record)) {
    if (SKIP_GENERIC_KEYS.has(key)) {
      continue;
    }
    if (key === 'paid_by_user_id' && nonEmptyString(record.paid_by_name)) {
      continue;
    }
    if (key === 'received_by_user_id' && nonEmptyString(record.received_by_name)) {
      continue;
    }
    if (key === 'from_user_id' && nonEmptyString(record.from_name)) {
      continue;
    }
    if (key === 'to_user_id' && nonEmptyString(record.to_name)) {
      continue;
    }
    if (value === '' || value === null || value === undefined) {
      continue;
    }
    if ((key === 'deleted' || key === 'adjustment_delta_minor' || key === 'adjustment_delta_cents') && !value) {
      continue;
    }
    rows.push({
      key,
      label: formatHumanLabel(key),
      value: formatFieldValue(key, value, record, memberNames, totalMemberCount, groupCurrency),
      mono: key.endsWith('_minor') || key.endsWith('_cents'),
    });
  }
  return rows;
}

function buildDiffRows(
  before: JsonRecord,
  after: JsonRecord,
  memberNames: Map<string, string>,
  totalMemberCount: number,
  groupCurrency = 'USD',
): DiffRow[] {
  const keys = Array.from(new Set([...Object.keys(before), ...Object.keys(after)]));
  const diffs: DiffRow[] = [];
  for (const key of keys) {
    if (SKIP_GENERIC_KEYS.has(key)) {
      continue;
    }
    if (
      key === 'paid_by_user_id' &&
      (nonEmptyString(before.paid_by_name) || nonEmptyString(after.paid_by_name))
    ) {
      continue;
    }
    if (
      key === 'received_by_user_id' &&
      (nonEmptyString(before.received_by_name) || nonEmptyString(after.received_by_name))
    ) {
      continue;
    }
    if (
      key === 'from_user_id' &&
      (nonEmptyString(before.from_name) || nonEmptyString(after.from_name))
    ) {
      continue;
    }
    if (
      key === 'to_user_id' &&
      (nonEmptyString(before.to_name) || nonEmptyString(after.to_name))
    ) {
      continue;
    }
    const rawBefore = key === 'deleted' ? Boolean(before[key]) : before[key];
    const rawAfter = key === 'deleted' ? Boolean(after[key]) : after[key];
    const bVal = formatFieldValue(key, rawBefore, before, memberNames, totalMemberCount, groupCurrency);
    const aVal = formatFieldValue(key, rawAfter, after, memberNames, totalMemberCount, groupCurrency);
    if (bVal === aVal) {
      continue;
    }
    diffs.push({
      key,
      label: formatHumanLabel(key),
      before: bVal,
      after: aVal,
    });
  }
  return diffs;
}

function renderDiffLineItem(line: ExpenseDiffLine) {
  const showPrefix = line.text.startsWith(`${line.label}: `);
  return (
    <li
      key={line.key}
      className={`edit-diff-item${line.financial ? ' edit-diff-item-financial' : ''}`}
    >
      {showPrefix ? (
        <>
          <span className="edit-diff-label">{line.label}:</span>{' '}
          <span>{line.value}</span>
        </>
      ) : (
        <span>{line.text}</span>
      )}
    </li>
  );
}

interface BulkEditChangeChip {
  key: string;
  label: string;
  tone: 'accent' | 'ok' | 'warn' | 'danger' | 'neutral';
}

function buildBulkEditChangeChips(after: JsonRecord | null): BulkEditChangeChip[] {
  if (!after) {
    return [];
  }
  const chips: BulkEditChangeChip[] = [];
  const category = nonEmptyString(after.category);
  if (category) {
    chips.push({ key: `cat-${category}`, label: `Category → ${category}`, tone: 'accent' });
  }
  if (Array.isArray(after.tags_replace)) {
    const clean = after.tags_replace
      .filter((t): t is string => typeof t === 'string' && t.trim() !== '')
      .map((t) => `#${t.trim()}`);
    chips.push({
      key: 'tags-replace',
      label: clean.length === 0 ? 'Cleared all tags' : `Tags → ${clean.join(', ')}`,
      tone: clean.length === 0 ? 'danger' : 'accent',
    });
  } else {
    if (Array.isArray(after.tags_add)) {
      const clean = after.tags_add.filter((t): t is string => typeof t === 'string' && t.trim() !== '');
      for (const t of clean) {
        chips.push({ key: `tag-add-${t}`, label: `+ #${t.trim()}`, tone: 'ok' });
      }
    }
    if (Array.isArray(after.tags_remove)) {
      const clean = after.tags_remove.filter((t): t is string => typeof t === 'string' && t.trim() !== '');
      for (const t of clean) {
        chips.push({ key: `tag-rm-${t}`, label: `− #${t.trim()}`, tone: 'danger' });
      }
    }
  }
  if (isPlainObject(after.metadata_set)) {
    for (const [k, v] of Object.entries(after.metadata_set).sort(([a], [b]) => a.localeCompare(b))) {
      const valStr = typeof v === 'string' ? v : '';
      chips.push({
        key: `meta-set-${k}`,
        label: valStr ? `${k} = ${valStr}` : `Set ${k}`,
        tone: 'neutral',
      });
    }
  }
  if (Array.isArray(after.metadata_remove)) {
    const clean = after.metadata_remove
      .filter((k): k is string => typeof k === 'string' && k.trim() !== '')
      .sort((a, b) => a.localeCompare(b));
    for (const k of clean) {
      chips.push({ key: `meta-rm-${k}`, label: `− ${k}`, tone: 'danger' });
    }
  }
  const recAction = nonEmptyString(after.recurring_action);
  if (recAction === 'link') {
    const ruleTitle = nonEmptyString(after.recurring_rule_title);
    chips.push({
      key: 'rec-link',
      label: ruleTitle ? `Linked → ${ruleTitle}` : 'Linked recurring bill',
      tone: 'ok',
    });
  } else if (recAction === 'unlink') {
    chips.push({
      key: 'rec-unlink',
      label: 'Unlinked recurring bill',
      tone: 'warn',
    });
  }
  return chips;
}

function ActivityDetailPanel({
  groupId,
  activity,
  panelId,
  groupCurrency = 'USD',
  memberNames,
  totalMemberCount,
  settlementsById,
  checkpointsBySettlementId,
  onOpenExpense,
  onOpenSettlement,
  onViewLedger,
  onViewRecurring,
  onOpenRecurring,
}: {
  groupId: string;
  activity: ActivityLogDTO;
  panelId: string;
  groupCurrency?: string;
  memberNames: Map<string, string>;
  totalMemberCount: number;
  settlementsById: Map<string, SettlementDTO>;
  checkpointsBySettlementId: Map<string, CheckpointItem[]>;
  onOpenExpense: (expenseId: string) => void;
  onOpenSettlement: (checkpointId: string) => void;
  onViewLedger: () => void;
  onViewRecurring: () => void;
  onOpenRecurring?: (ruleId: string) => void;
}) {
  const before = parseJsonRecord(activity.before_json);
  const after = parseJsonRecord(activity.after_json);
  const isRefund = isRefundActivity(activity);
  const isRecurring = isRecurringActivity(activity);
  const isSettlement = isSettlementActivity(activity);
  const isImportBatch = isImportBatchActivity(activity);
  const isDefaultSplit = activity.action === 'default_split_updated';
  const isGroupUpdated = activity.action === 'group_updated';
  const isBulkEdited = activity.entity_type === 'expense' && activity.action === 'bulk_edited';
  const isExpenseEdited = activity.entity_type === 'expense' && activity.action === 'edited';
  const isRecurringLinkEvent =
    activity.action === 'recurring_linked' || activity.action === 'recurring_unlinked';
  const isRecurringBulkLink =
    activity.entity_type === 'recurring' &&
    activity.action === 'recurring_linked' &&
    Array.isArray(after?.expenses);
  const isRecurringBulkUnlink =
    activity.entity_type === 'recurring' &&
    activity.action === 'recurring_unlinked' &&
    Array.isArray(after?.expenses);
  const isRecurringBulkOp = isRecurringBulkLink || isRecurringBulkUnlink;
  const bulkLinkItems = isRecurringBulkOp
    ? parseRecurringBulkLinkItems(after?.expenses, groupCurrency ?? 'USD')
    : [];
  const bulkLinkCount =
    isRecurringBulkOp && typeof after?.count === 'number' && Number.isFinite(after.count)
      ? after.count
      : bulkLinkItems.length;
  const bulkEditItems = isBulkEdited
    ? parseRecurringBulkLinkItems(after?.expenses, groupCurrency ?? 'USD')
    : [];
  const bulkEditCount =
    isBulkEdited && typeof after?.count === 'number' && Number.isFinite(after.count)
      ? after.count
      : bulkEditItems.length;
  const bulkEditChips = isBulkEdited ? buildBulkEditChangeChips(after) : [];
  const expenseDiffLines: ExpenseDiffLine[] = isExpenseEdited
    ? buildExpenseDiffLines(activity.before_json, activity.after_json, {
        members: memberNames,
        groupCurrency,
        headline: activity.summary,
      })
    : [];
  const batchCurrency = nonEmptyString(after?.currency) ?? groupCurrency;
  const batchDraftId = isImportBatch
    ? nonEmptyString(after?.draft_id) ?? (activity.entity_id.trim() || null)
    : null;
  const previewBatchItems = isImportBatch
    ? parseImportBatchItems(after?.items, batchCurrency)
    : [];
  const previewBatchTotalItems =
    isImportBatch && typeof after?.total_items === 'number' && Number.isFinite(after.total_items)
      ? after.total_items
      : previewBatchItems.length;
  const [pagedBatchItems, setPagedBatchItems] = useState<ImportBatchPreviewItem[] | null>(null);
  const [pagedBatchTotal, setPagedBatchTotal] = useState<number | null>(null);
  const [pagedBatchHasMore, setPagedBatchHasMore] = useState(false);
  const [batchLoadingMore, setBatchLoadingMore] = useState(false);
  const [batchLoadError, setBatchLoadError] = useState('');
  const batchAbortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    return () => {
      batchAbortRef.current?.abort();
    };
  }, []);

  const batchItems = pagedBatchItems ?? previewBatchItems;
  const batchTotalItems = pagedBatchTotal ?? previewBatchTotalItems;
  const batchItemsTruncated =
    pagedBatchItems !== null
      ? pagedBatchHasMore
      : isImportBatch &&
        Boolean(after?.items_truncated) &&
        previewBatchTotalItems > previewBatchItems.length;

  const handleLoadMoreBatchItems = () => {
    if (!batchDraftId || batchLoadingMore) {
      return;
    }
    batchAbortRef.current?.abort();
    const controller = new AbortController();
    batchAbortRef.current = controller;
    setBatchLoadingMore(true);
    setBatchLoadError('');

    // First click replaces the newest-first after_json preview with canonical
    // row_date ASC, row_index ASC pages starting at offset 0 (limit 100 so count grows immediately).
    const isInitialExpand = pagedBatchItems === null;
    const offset = isInitialExpand ? 0 : pagedBatchItems.length;
    const limit = isInitialExpand && previewBatchItems.length > 0 ? 100 : 50;

    api
      .listImportBatchItems(groupId, batchDraftId, { limit, offset }, controller.signal)
      .then((res) => {
        if (controller.signal.aborted) {
          return;
        }
        const mapped: ImportBatchPreviewItem[] = res.items.map((item) => ({
          entityType: item.entity_type,
          id: item.id,
          expenseId: item.expense_id,
          action: item.action,
          title: item.title,
          date: item.date,
          amountMinor: item.amount_minor,
          currency: item.currency || batchCurrency,
          status: item.status,
          deleted: item.deleted,
        }));
        setPagedBatchItems((prev) =>
          isInitialExpand || !prev ? mapped : [...prev, ...mapped],
        );
        setPagedBatchTotal(res.total_count);
        setPagedBatchHasMore(res.has_more);
        setBatchLoadingMore(false);
      })
      .catch((err) => {
        if (controller.signal.aborted) {
          return;
        }
        setBatchLoadError(
          err instanceof Error ? err.message : 'Failed to load more imported items.',
        );
        setBatchLoadingMore(false);
      });
  };
  const sourceExpenseId = isRecurring
    ? isRecurringLinkEvent
      ? nonEmptyString(after?.expense_id) ??
        nonEmptyString(before?.expense_id) ??
        (activity.entity_type === 'expense' ? activity.entity_id : null)
      : extractParentExpenseId(activity, before, after)
    : null;
  const targetRecurringRuleId = isRecurring
    ? nonEmptyString(after?.recurring_rule_id) ??
      nonEmptyString(before?.recurring_rule_id) ??
      (activity.entity_type === 'recurring' && activity.entity_id.trim()
        ? activity.entity_id.trim()
        : null)
    : null;

  let heading = 'Activity Details';
  let rows: DetailRow[] = [];
  let diffs: DiffRow[] = [];

  if (isGroupUpdated && (before || after)) {
    heading = 'Group Settings Change';
    const beforeName = nonEmptyString(before?.name) ?? '—';
    const afterName = nonEmptyString(after?.name) ?? '—';
    const beforeIcon = nonEmptyString(before?.icon) ?? 'None';
    const afterIcon = nonEmptyString(after?.icon) ?? 'None';
    const beforeSimplify =
      typeof before?.simplify_debts === 'boolean'
        ? before.simplify_debts
          ? 'On'
          : 'Off'
        : '—';
    const afterSimplify =
      typeof after?.simplify_debts === 'boolean'
        ? after.simplify_debts
          ? 'On'
          : 'Off'
        : '—';
    const formatCatList = (val: unknown): string => {
      if (!Array.isArray(val) || val.length === 0) {
        return '—';
      }
      return val.map((v) => String(v)).join(', ');
    };
    const beforeCategories = formatCatList(before?.categories);
    const afterCategories = formatCatList(after?.categories);
    const candidateDiffs: DiffRow[] = [
      { key: 'name', label: 'Name', before: beforeName, after: afterName },
      { key: 'icon', label: 'Icon', before: beforeIcon, after: afterIcon },
      {
        key: 'simplify_debts',
        label: 'Simplify Debts',
        before: beforeSimplify,
        after: afterSimplify,
      },
      {
        key: 'categories',
        label: 'Categories',
        before: beforeCategories,
        after: afterCategories,
      },
    ];
    diffs = candidateDiffs.filter((d) => d.before !== d.after);
    if (diffs.length === 0) {
      rows = [
        { key: 'name', label: 'Name', value: afterName },
        { key: 'icon', label: 'Icon', value: afterIcon },
        { key: 'simplify_debts', label: 'Simplify Debts', value: afterSimplify },
        ...(afterCategories !== '—'
          ? [{ key: 'categories', label: 'Categories', value: afterCategories }]
          : []),
      ];
    }
  } else if (isDefaultSplit && (before || after)) {
    heading = 'Default Split Change';
    const beforeMode = nonEmptyString(before?.default_split_mode);
    const afterMode = nonEmptyString(after?.default_split_mode);
    const beforeCfg = isPlainObject(before?.default_split_config)
      ? before.default_split_config
      : {};
    const afterCfg = isPlainObject(after?.default_split_config)
      ? after.default_split_config
      : {};
    diffs = [
      {
        key: 'default_split_mode',
        label: 'Split mode',
        before: beforeMode ? formatModeLabel(beforeMode) : '—',
        after: afterMode ? formatModeLabel(afterMode) : '—',
      },
      {
        key: 'default_split_config',
        label: 'Split rule',
        before: formatSplitConfig(beforeCfg, beforeMode, memberNames, totalMemberCount, groupCurrency),
        after: formatSplitConfig(afterCfg, afterMode, memberNames, totalMemberCount, groupCurrency),
      },
    ];
  } else if (isBulkEdited && after) {
    heading = 'Bulk Expense Edit';
    rows.push({
      key: 'updated_count',
      label: 'Updated',
      value: `${formatNum(bulkEditCount)} ${bulkEditCount === 1 ? 'expense' : 'expenses'}`,
    });
    const ruleTitle = nonEmptyString(after.recurring_rule_title);
    if (ruleTitle) {
      rows.push({ key: 'recurring_rule', label: 'Recurring bill', value: ruleTitle });
    }
  } else if (isRecurringBulkOp && after) {
    heading = isRecurringBulkUnlink ? 'Bulk Recurring Unlink' : 'Bulk Recurring Link';
    const ruleTitle = nonEmptyString(after.recurring_rule_title);
    if (ruleTitle) {
      rows.push({ key: 'recurring_rule', label: 'Recurring bill', value: ruleTitle });
    }
    rows.push({
      key: isRecurringBulkUnlink ? 'unlinked_count' : 'linked_count',
      label: isRecurringBulkUnlink ? 'Unlinked' : 'Linked',
      value: `${formatNum(bulkLinkCount)} ${bulkLinkCount === 1 ? 'expense' : 'expenses'}`,
    });
    if (!isRecurringBulkUnlink) {
      const reassignedCount =
        typeof after.reassigned_count === 'number' && after.reassigned_count > 0
          ? after.reassigned_count
          : 0;
      if (reassignedCount > 0) {
        rows.push({
          key: 'reassigned_count',
          label: 'Reassigned',
          value: `${formatNum(reassignedCount)} from other ${reassignedCount === 1 ? 'rule' : 'rules'}`,
        });
      }
    }
  } else if (isRecurring) {
    heading = 'Recurring Bill Details';
    const target = after ?? before;
    if (before && after) {
      diffs = buildDiffRows(before, after, memberNames, totalMemberCount, groupCurrency);
    }
    if (target) {
      const payee = nonEmptyString(target.payee);
      if (payee) rows.push({ key: 'payee', label: 'Payee', value: payee });
      const desc = nonEmptyString(target.description);
      if (desc) rows.push({ key: 'description', label: 'Description', value: desc });
      const targetAmount =
        typeof target.amount_minor === 'number'
          ? target.amount_minor
          : typeof target.amount_cents === 'number'
            ? target.amount_cents
            : null;
      if (targetAmount !== null) {
        rows.push({
          key: 'amount_minor',
          label: 'Amount',
          value: formatMinor(targetAmount, nonEmptyString(target.currency) ?? groupCurrency),
          mono: true,
        });
      }
      const freq = nonEmptyString(target.frequency);
      const nextRun = nonEmptyString(target.next_run_date);
      if (freq) {
        rows.push({
          key: 'frequency',
          label: 'Frequency',
          value: formatFrequencyBadge(freq),
        });
        if (!isDayOfMonthAnchored(freq) && nextRun && formatWeekdayFromISO(nextRun)) {
          rows.push({
            key: 'schedule',
            label: 'Schedule',
            value: formatFrequencyWeekdayLabel(freq, nextRun),
          });
        }
      }
      if (typeof target.day_of_month === 'number' && isDayOfMonthAnchored(freq ?? 'monthly')) {
        const phrase = formatFrequencyPhrase(freq ?? 'monthly');
        rows.push({
          key: 'day_of_month',
          label: 'Day of month',
          value: `${phrase.charAt(0).toUpperCase()}${phrase.slice(1)} on the ${formatDayOrdinal(target.day_of_month)}`,
        });
      }
      if (nextRun) {
        rows.push({ key: 'next_run_date', label: 'Next run', value: formatDateWithYear(nextRun) });
      }
      const payer =
        nonEmptyString(target.paid_by_name) ??
        (nonEmptyString(target.paid_by_user_id)
          ? resolveMemberName(target.paid_by_user_id as string, memberNames)
          : null);
      if (payer) rows.push({ key: 'paid_by', label: 'Paid by', value: payer });
      const mode = nonEmptyString(target.split_mode);
      if (mode) {
        const cfg = isPlainObject(target.split_config) ? target.split_config : {};
        const splitValue =
          mode === 'default' && Object.keys(cfg).length === 0
            ? 'Follows group default'
            : `${formatModeLabel(mode)} · ${formatSplitConfig(cfg, mode, memberNames, totalMemberCount, nonEmptyString(target.currency) ?? groupCurrency)}`;
        rows.push({
          key: 'split_mode',
          label: 'Split',
          value: splitValue,
        });
      }
      if (Array.isArray(target.tags) && target.tags.length > 0) {
        rows.push({
          key: 'tags',
          label: 'Tags',
          value: target.tags.map((t) => `#${String(t)}`).join(' '),
        });
      }
      if (typeof target.active === 'boolean') {
        rows.push({ key: 'active', label: 'Status', value: target.active ? 'Active' : 'Stopped' });
      }
    }
  } else if (isSettlement) {
    heading = 'Settlement Details';
    const live = settlementsById.get(activity.entity_id);
    const liveCheckpoints = checkpointsBySettlementId.get(activity.entity_id) ?? [];
    const fallback = parseSettlementSummaryFallback(activity.summary);

    const fromUserId = nonEmptyString(after?.from_user_id);
    const toUserId = nonEmptyString(after?.to_user_id);
    const fromName =
      nonEmptyString(after?.from_name) ??
      (fromUserId ? resolveMemberName(fromUserId, memberNames) : null) ??
      live?.from_name ??
      fallback.from;
    const toName =
      nonEmptyString(after?.to_name) ??
      (toUserId ? resolveMemberName(toUserId, memberNames) : null) ??
      live?.to_name ??
      fallback.to;
    if (fromName && toName) {
      rows.push({ key: 'transfer', label: 'Transfer', value: `${fromName} → ${toName}` });
    }
    const afterAmount =
      typeof after?.amount_minor === 'number'
        ? after.amount_minor
        : typeof after?.amount_cents === 'number'
          ? after.amount_cents
          : null;
    if (afterAmount !== null) {
      rows.push({
        key: 'amount_minor',
        label: 'Amount',
        value: formatMinor(afterAmount, nonEmptyString(after?.currency) ?? groupCurrency),
        mono: true,
      });
    } else if (live) {
      rows.push({
        key: 'amount_minor',
        label: 'Amount',
        value: formatMinor(live.amount_minor, live.currency || groupCurrency),
        mono: true,
      });
    } else if (fallback.amount) {
      rows.push({ key: 'amount_minor', label: 'Amount', value: fallback.amount, mono: true });
    }
    const method = nonEmptyString(after?.method) ?? live?.method;
    if (method) {
      rows.push({ key: 'method', label: 'Method', value: formatMethodLabel(method) });
    } else if (fallback.method) {
      rows.push({ key: 'method', label: 'Method', value: fallback.method });
    }
    const settledDate = nonEmptyString(after?.settled_date) ?? live?.settled_date;
    if (settledDate) {
      rows.push({ key: 'settled_date', label: 'Date', value: formatDateWithYear(settledDate) });
    } else {
      rows.push({ key: 'recorded', label: 'Recorded', value: formatEventDateTime(activity.created_at) });
    }
    const note = nonEmptyString(after?.note) ?? nonEmptyString(live?.note);
    if (note) {
      rows.push({ key: 'note', label: 'Note', value: note });
    }
    const cpLabels =
      Array.isArray(after?.checkpoints) && after.checkpoints.length > 0
        ? after.checkpoints.map((c) => String(c))
        : liveCheckpoints.map((cp) => `${resolveMemberName(cp.user_id, memberNames)}: ${cp.label}`);
    if (cpLabels.length > 0) {
      rows.push({ key: 'checkpoints', label: 'Checkpoints stamped', value: cpLabels.join(', ') });
    }
  } else if (isRefund) {
    heading = 'Refund Details';
    if (before && after) {
      diffs = buildDiffRows(before, after, memberNames, totalMemberCount, groupCurrency);
    }
    const target = after ?? before;
    if (target) {
      const desc = nonEmptyString(target.description);
      if (desc) rows.push({ key: 'description', label: 'Description', value: desc });
      const refundAmount =
        typeof target.amount_minor === 'number'
          ? target.amount_minor
          : typeof target.amount_cents === 'number'
            ? target.amount_cents
            : null;
      if (refundAmount !== null) {
        rows.push({
          key: 'amount_minor',
          label: 'Amount',
          value: formatMinor(refundAmount, nonEmptyString(target.currency) ?? groupCurrency),
          mono: true,
        });
      }
      const mode = nonEmptyString(target.mode);
      if (mode) rows.push({ key: 'mode', label: 'Mode', value: formatModeLabel(mode) });
      const status = nonEmptyString(target.status);
      if (status) {
        rows.push({
          key: 'status',
          label: 'Status',
          value: status.charAt(0).toUpperCase() + status.slice(1),
        });
      }
      const refundDate = nonEmptyString(target.refund_date);
      if (refundDate) {
        rows.push({ key: 'refund_date', label: 'Refund date', value: formatDateWithYear(refundDate) });
      }
      const receivedBy = nonEmptyString(target.received_by_user_id);
      if (receivedBy) {
        rows.push({
          key: 'received_by_user_id',
          label: 'Received by',
          value: resolveMemberName(receivedBy, memberNames),
        });
      }
      const note = nonEmptyString(target.note);
      if (note) rows.push({ key: 'note', label: 'Note', value: note });
      if (isPlainObject(target.credited_by_user) && Object.keys(target.credited_by_user).length > 0) {
        rows.push({
          key: 'credited_by_user',
          label: 'Credited splits',
          value: formatWeightEntries(target.credited_by_user, memberNames, 'minor', nonEmptyString(target.currency) ?? groupCurrency),
        });
      }
      if (target.deleted === true) {
        rows.push({ key: 'deleted', label: 'Deleted', value: 'Yes' });
      }
    }
  } else if (activity.action === 'member_merged') {
    heading = 'Member Merge';
    const stubName = nonEmptyString(before?.stub_name) || 'Placeholder member';
    const targetName = nonEmptyString(after?.target_name) || 'Member';
    rows.push({ key: 'merged', label: 'Merged', value: `${stubName} → ${targetName}` });
    if (isPlainObject(after?.summary)) {
      const s = after.summary;
      const parts: string[] = [];
      for (const [key, label] of [
        ['expenses_updated', 'expenses'],
        ['splits_updated', 'splits'],
        ['splits_merged', 'combined splits'],
        ['settlements_updated', 'settlements'],
        ['settlements_removed', 'collapsed self-settlements'],
        ['refunds_updated', 'refunds'],
        ['recurring_updated', 'recurring rules'],
        ['comments_updated', 'comments'],
        ['reactions_updated', 'reactions'],
        ['draft_rows_updated', 'draft rows'],
        ['attachments_updated', 'attachments'],
        ['checkpoints_updated', 'checkpoints'],
        ['adjustments_updated', 'adjustments'],
      ] as const) {
        const val = s[key];
        if (typeof val === 'number' && val > 0) {
          parts.push(`${val} ${label}`);
        }
      }
      if (parts.length > 0) {
        rows.push({ key: 'reassigned', label: 'Reassigned', value: parts.join(', ') });
      }
      if (s.stub_user_deleted === true) {
        rows.push({ key: 'cleanup', label: 'Placeholder account', value: 'Deleted (no remaining references)' });
      }
    }
  } else if (isImportBatch && after) {
    heading = 'Import Batch Details';
    const source = nonEmptyString(after.source);
    if (source) {
      rows.push({ key: 'source', label: 'Source', value: formatImportSourceLabel(source) });
    }
    const filenameHint = nonEmptyString(after.filename_hint);
    if (filenameHint) {
      rows.push({ key: 'filename_hint', label: 'File', value: filenameHint });
    }
    const expenseCount =
      typeof after.expense_count === 'number' && after.expense_count > 0 ? after.expense_count : 0;
    const replacedCount =
      typeof after.replaced_count === 'number' && after.replaced_count > 0 ? after.replaced_count : 0;
    const settlementCount =
      typeof after.settlement_count === 'number' && after.settlement_count > 0 ? after.settlement_count : 0;
    const refundCount =
      typeof after.refund_count === 'number' && after.refund_count > 0 ? after.refund_count : 0;
    const countParts: string[] = [];
    if (expenseCount > 0) {
      countParts.push(`${formatNum(expenseCount)} ${expenseCount === 1 ? 'expense' : 'expenses'}`);
    }
    if (replacedCount > 0) {
      countParts.push(`${formatNum(replacedCount)} updated ${replacedCount === 1 ? 'expense' : 'expenses'}`);
    }
    if (settlementCount > 0) {
      countParts.push(`${formatNum(settlementCount)} ${settlementCount === 1 ? 'settlement' : 'settlements'}`);
    }
    if (refundCount > 0) {
      countParts.push(`${formatNum(refundCount)} ${refundCount === 1 ? 'refund' : 'refunds'}`);
    }
    if (countParts.length > 0) {
      rows.push({ key: 'items', label: 'Imported', value: countParts.join(' · ') });
    }
    const dateMin = nonEmptyString(after.date_min);
    const dateMax = nonEmptyString(after.date_max);
    if (dateMin && dateMax) {
      const rangeVal =
        dateMin === dateMax
          ? formatDateWithYear(dateMin)
          : `${formatDateWithYear(dateMin)} – ${formatDateWithYear(dateMax)}`;
      rows.push({ key: 'date_range', label: 'Date range', value: rangeVal });
    } else if (dateMin || dateMax) {
      rows.push({ key: 'date_range', label: 'Date range', value: formatDateWithYear((dateMin ?? dateMax)!) });
    }
    const totalMinor =
      typeof after.total_amount_minor === 'number' && Number.isFinite(after.total_amount_minor)
        ? after.total_amount_minor
        : null;
    if (totalMinor !== null && totalMinor > 0) {
      const totalLabel =
        expenseCount + replacedCount > 0
          ? 'Expense total'
          : refundCount > 0
            ? 'Refund total'
            : 'Settlement total';
      rows.push({
        key: 'total_amount_minor',
        label: totalLabel,
        value: formatMinor(totalMinor, batchCurrency),
        mono: true,
      });
    }
  } else if (isExpenseEdited && expenseDiffLines.length > 0) {
    heading = 'Changes';
    const adjDetail = nonEmptyString(after?.adjustment_detail);
    if (adjDetail) {
      rows.push({ key: 'adjustment_detail', label: 'Adjustment note', value: adjDetail });
    }
    const adjDelta =
      typeof after?.adjustment_delta_minor === 'number' &&
      Number.isFinite(after.adjustment_delta_minor) &&
      after.adjustment_delta_minor !== 0
        ? after.adjustment_delta_minor
        : null;
    if (adjDelta !== null) {
      rows.push({
        key: 'adjustment_delta_minor',
        label: 'Adjustment delta',
        value: formatSignedMinor(adjDelta, nonEmptyString(after?.currency) ?? groupCurrency),
        mono: true,
      });
    }
  } else if (before && after) {
    heading = 'Changes';
    diffs = buildDiffRows(before, after, memberNames, totalMemberCount, groupCurrency);
    if (diffs.length === 0) {
      rows = buildGenericDetailRows(after, memberNames, totalMemberCount, groupCurrency);
    }
  } else if (after ?? before) {
    rows = buildGenericDetailRows((after ?? before) as JsonRecord, memberNames, totalMemberCount, groupCurrency);
  }

  // Ensure every entry renders meaningful structured info even when before/after JSON is empty.
  if (rows.length === 0 && diffs.length === 0 && expenseDiffLines.length === 0) {
    rows = [
      { key: 'event', label: 'Event', value: activity.action.replaceAll('_', ' ') },
      { key: 'actor', label: 'Actor', value: activity.actor_name || 'Member' },
      { key: 'date', label: 'Date', value: formatEventDateTime(activity.created_at) },
      { key: 'summary', label: 'Summary', value: activity.summary },
    ];
  }
  const agentLabel = formatActivityAgentLabel(activity);
  if (agentLabel) {
    const clientName = (activity.oauth_client_name ?? '').trim();
    rows = [
      ...rows,
      {
        key: 'activity_source',
        label: 'Recorded via',
        value: clientName ? `AI agent (${clientName})` : 'AI agent (MCP)',
      },
    ];
  }

  return (
    <div id={panelId} className="activity-detail-panel">
      <div className="activity-detail-heading">{heading}</div>

      {expenseDiffLines.length > 0 && (
        <ul className="edit-diff-list">
          {expenseDiffLines.map(renderDiffLineItem)}
        </ul>
      )}

      {diffs.length > 0 && (
        <div className="activity-diff-list">
          {diffs.map((d) => (
            <div key={d.key} className="activity-diff-row">
              <span className="activity-detail-label">{d.label}</span>
              <div className="activity-diff-values">
                <span className="activity-diff-before">{d.before}</span>
                <span className="muted" aria-hidden="true">
                  →
                </span>
                <span className="activity-diff-after">{d.after}</span>
              </div>
            </div>
          ))}
        </div>
      )}

      {rows.length > 0 && (
        <dl className="activity-detail-grid">
          {rows.map((row) => (
            <div key={row.key} className="activity-detail-row">
              <dt className="activity-detail-label">{row.label}</dt>
              <dd className={`activity-detail-value ${row.mono ? 'mono tabular' : ''}`}>
                {row.value}
              </dd>
            </div>
          ))}
        </dl>
      )}

      {isImportBatch && (batchItems.length > 0 || batchItemsTruncated) && (
        <div className="activity-batch-items-wrap">
          <div className="activity-detail-heading">
            Imported Items ({formatNum(batchTotalItems)})
          </div>
          {batchItems.length > 0 && (
            <ul className="activity-batch-items">
              {batchItems.map((item, idx) => {
                const typeLabel =
                  item.action === 'replaced' ? 'updated' : item.entityType;
                const checkpointId =
                  item.entityType === 'settlement' && item.id
                    ? checkpointsBySettlementId.get(item.id)?.[0]?.id ?? null
                    : null;
                const isOpenSettlement =
                  item.entityType === 'settlement' &&
                  !checkpointId &&
                  Boolean(item.id && settlementsById.has(item.id));
                const amountLabel =
                  item.amountMinor !== null
                    ? formatMinor(item.amountMinor, item.currency)
                    : '—';
                const renderContent = (clickable: boolean) => (
                  <>
                    <span className="activity-batch-item-main">
                      <span className="activity-batch-item-date">
                        {item.date ? formatDateWithYear(item.date) : '—'}
                      </span>
                      <span className="badge">{typeLabel}</span>
                      {item.deleted && (
                        <span className="badge badge-danger">Deleted</span>
                      )}
                      {!item.deleted && item.status === 'missing' && (
                        <span className="badge">Removed</span>
                      )}
                      <span className="activity-batch-item-title">{item.title}</span>
                    </span>
                    <span className="activity-batch-item-trail">
                      <span className="activity-batch-item-amount mono tabular">
                        {amountLabel}
                      </span>
                      {clickable && (
                        <span className="activity-batch-item-chevron" aria-hidden="true">
                          ›
                        </span>
                      )}
                    </span>
                  </>
                );
                const itemKey = `${item.entityType}-${item.id || 'idx'}-${idx}`;
                if (item.entityType === 'expense' && item.id && item.status !== 'missing') {
                  return (
                    <li key={itemKey}>
                      <button
                        type="button"
                        className="activity-batch-item activity-batch-item-btn"
                        onClick={() => onOpenExpense(item.id)}
                      >
                        {renderContent(true)}
                      </button>
                    </li>
                  );
                }
                if (item.entityType === 'refund' && item.expenseId && item.status !== 'missing') {
                  return (
                    <li key={itemKey}>
                      <button
                        type="button"
                        className="activity-batch-item activity-batch-item-btn"
                        onClick={() => onOpenExpense(item.expenseId!)}
                      >
                        {renderContent(true)}
                      </button>
                    </li>
                  );
                }
                if (checkpointId) {
                  return (
                    <li key={itemKey}>
                      <button
                        type="button"
                        className="activity-batch-item activity-batch-item-btn"
                        onClick={() => onOpenSettlement(checkpointId)}
                      >
                        {renderContent(true)}
                      </button>
                    </li>
                  );
                }
                if (isOpenSettlement) {
                  return (
                    <li key={itemKey}>
                      <button
                        type="button"
                        className="activity-batch-item activity-batch-item-btn"
                        onClick={onViewLedger}
                      >
                        {renderContent(true)}
                      </button>
                    </li>
                  );
                }
                return (
                  <li key={itemKey}>
                    <div className="activity-batch-item">{renderContent(false)}</div>
                  </li>
                );
              })}
            </ul>
          )}
          {batchLoadError && (
            <div className="alert alert-danger" role="alert" style={{ marginTop: '0.5rem' }}>
              {batchLoadError}
            </div>
          )}
          {batchItemsTruncated && (
            <div className="activity-batch-load-more">
              {batchDraftId ? (
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={batchLoadingMore}
                  onClick={handleLoadMoreBatchItems}
                >
                  {batchLoadingMore
                    ? 'Loading more items…'
                    : `Show more (loaded ${formatNum(batchItems.length)} of ${formatNum(batchTotalItems)})`}
                </button>
              ) : (
                <p className="activity-batch-more muted">
                  …and {formatNum(batchTotalItems - batchItems.length)} more{' '}
                  {batchTotalItems - batchItems.length === 1 ? 'item' : 'items'}
                </p>
              )}
            </div>
          )}
        </div>
      )}

      {isRecurringBulkOp && bulkLinkItems.length > 0 && (
        <div className="activity-batch-items-wrap">
          <div className="activity-detail-heading">
            {isRecurringBulkUnlink ? 'Unlinked Expenses' : 'Linked Expenses'} ({formatNum(bulkLinkCount)})
          </div>
          <ul className="activity-batch-items">
            {bulkLinkItems.map((item, idx) => {
              const amountLabel =
                item.amountMinor !== null
                  ? formatMinor(item.amountMinor, item.currency)
                  : '—';
              return (
                <li key={`${item.expenseId}-${idx}`}>
                  <button
                    type="button"
                    className="activity-batch-item activity-batch-item-btn"
                    onClick={() => onOpenExpense(item.expenseId)}
                  >
                    <span className="activity-batch-item-main">
                      <span className="activity-batch-item-date">
                        {item.expenseDate ? formatDateWithYear(item.expenseDate) : '—'}
                      </span>
                      <span className="activity-batch-item-title">{item.title}</span>
                      {item.previousRecurringRuleId && (
                        <span className="badge badge-warn">
                          from {item.previousRecurringRuleTitle || 'another rule'}
                        </span>
                      )}
                    </span>
                    <span className="activity-batch-item-trail">
                      <span className="activity-batch-item-amount mono tabular">
                        {amountLabel}
                      </span>
                      <span className="activity-batch-item-chevron" aria-hidden="true">
                        ›
                      </span>
                    </span>
                  </button>
                </li>
              );
            })}
          </ul>
        </div>
      )}

      {isBulkEdited && bulkEditChips.length > 0 && (
        <div className="activity-change-chips-wrap">
          <div className="activity-detail-heading">Applied Changes</div>
          <div className="activity-change-chips">
            {bulkEditChips.map((chip) => {
              const toneClass =
                chip.tone === 'ok'
                  ? ' badge-ok'
                  : chip.tone === 'warn'
                    ? ' badge-warn'
                    : chip.tone === 'danger'
                      ? ' badge-danger'
                      : chip.tone === 'accent'
                        ? ' badge-accent'
                        : '';
              return (
                <span key={chip.key} className={`badge${toneClass}`}>
                  {chip.label}
                </span>
              );
            })}
          </div>
        </div>
      )}

      {isBulkEdited && bulkEditItems.length > 0 && (
        <div className="activity-batch-items-wrap">
          <div className="activity-detail-heading">
            Updated Expenses ({formatNum(bulkEditCount)})
          </div>
          <ul className="activity-batch-items">
            {bulkEditItems.map((item, idx) => {
              const amountLabel =
                item.amountMinor !== null
                  ? formatMinor(item.amountMinor, item.currency)
                  : '—';
              return (
                <li key={`${item.expenseId}-${idx}`}>
                  <button
                    type="button"
                    className="activity-batch-item activity-batch-item-btn"
                    onClick={() => onOpenExpense(item.expenseId)}
                  >
                    <span className="activity-batch-item-main">
                      <span className="activity-batch-item-date">
                        {item.expenseDate ? formatDateWithYear(item.expenseDate) : '—'}
                      </span>
                      <span className="activity-batch-item-title">{item.title}</span>
                    </span>
                    <span className="activity-batch-item-trail">
                      <span className="activity-batch-item-amount mono tabular">
                        {amountLabel}
                      </span>
                      <span className="activity-batch-item-chevron" aria-hidden="true">
                        ›
                      </span>
                    </span>
                  </button>
                </li>
              );
            })}
          </ul>
        </div>
      )}

      {isDefaultSplit && (
        <p className="hint" style={{ margin: 0 }}>
          Applies only to future expenses — existing open and settled items are never altered.
        </p>
      )}

      {(() => {
        const settlementCheckpointId = isSettlement
          ? (checkpointsBySettlementId.get(activity.entity_id)?.[0]?.id ?? '')
          : '';
        const expenseShareId =
          !isRecurring &&
          !isSettlement &&
          !isImportBatch &&
          activity.entity_type === 'expense' &&
          activity.action !== 'bulk_edited' &&
          activity.entity_id.trim()
            ? activity.entity_id.trim()
            : isRefund
              ? (nonEmptyString(after?.expense_id) ??
                  nonEmptyString(before?.expense_id) ??
                  '')
              : '';
        const isDeletedRefund =
          activity.action === 'refund_deleted' || after?.deleted === true;
        const refundShareId =
          isRefund && !isDeletedRefund
            ? (nonEmptyString(after?.refund_id) ??
                nonEmptyString(before?.refund_id) ??
                (activity.entity_type === 'refund' ? nonEmptyString(activity.entity_id) : null) ??
                undefined)
            : undefined;
        const shareTarget = settlementCheckpointId
          ? ({ kind: 'settlement', groupId, checkpointId: settlementCheckpointId } as const)
          : targetRecurringRuleId
            ? ({ kind: 'recurring', groupId, ruleId: targetRecurringRuleId } as const)
            : expenseShareId
              ? ({
                  kind: 'expense',
                  groupId,
                  expenseId: expenseShareId,
                  ...(refundShareId ? { refundId: refundShareId } : {}),
                } as const)
              : sourceExpenseId
                ? ({ kind: 'expense', groupId, expenseId: sourceExpenseId } as const)
                : null;
        if (!isRecurring && !isSettlement && !shareTarget) {
          return null;
        }
        return (
          <div className="activity-detail-actions">
            {sourceExpenseId && (
              <button
                type="button"
                className="btn btn-sm"
                aria-label={`View Expense for ${activity.summary}`}
                onClick={() => onOpenExpense(sourceExpenseId)}
              >
                View Expense
              </button>
            )}
            {isRecurring && targetRecurringRuleId && onOpenRecurring && (
              <button
                type="button"
                className="btn btn-primary btn-sm"
                aria-label={`Open recurring rule for ${activity.summary}`}
                onClick={() => onOpenRecurring(targetRecurringRuleId)}
              >
                Open Recurring Rule
              </button>
            )}
            {isRecurring && (
              <button
                type="button"
                className="btn btn-sm"
                aria-label={`View Recurring Bills for ${activity.summary}`}
                onClick={onViewRecurring}
              >
                View Recurring Bills
              </button>
            )}
            {isSettlement && (
              <>
                {settlementCheckpointId && (
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    aria-label={`View Settlement for ${activity.summary}`}
                    onClick={() => onOpenSettlement(settlementCheckpointId)}
                  >
                    View Settlement
                  </button>
                )}
                <button
                  type="button"
                  className="btn btn-sm"
                  aria-label={`View on Ledger for ${activity.summary}`}
                  onClick={onViewLedger}
                >
                  View on Ledger
                </button>
              </>
            )}
            {shareTarget && (
              <CopyLinkButton
                target={shareTarget}
                ariaLabel={`Copy link for ${activity.summary}`}
              />
            )}
          </div>
        );
      })()}
    </div>
  );
}

export function ActivityView({
  groupId,
  refreshTick = 0,
  groupCurrency = 'USD',
  members,
  openSettlements,
  checkpoints,
  onRestore,
  onOpenExpense,
  onOpenSettlement,
  onViewLedger,
  onViewRecurring,
  onOpenRecurring,
}: ActivityViewProps) {
  const [restoringIds, setRestoringIds] = useState<Set<string>>(() => new Set());
  const restoringIdsRef = useRef<Set<string>>(new Set());
  const [restoreError, setRestoreError] = useState('');
  const [expandedIds, setExpandedIds] = useState<Set<string>>(() => new Set());
  const [expandedGroupKeys, setExpandedGroupKeys] = useState<Set<string>>(() => new Set());
  const [showAllChangesIds, setShowAllChangesIds] = useState<Set<string>>(() => new Set());
  const [filters, setFilters] = useState<ActivityFilterState>(DEFAULT_ACTIVITY_FILTERS);
  const [debouncedQuery, setDebouncedQuery] = useState('');
  const searchInputRef = useRef<HTMLInputElement>(null);

  const [activities, setActivities] = useState<ActivityLogDTO[]>([]);
  const [loading, setLoading] = useState(true);
  const [hasLoadedOnce, setHasLoadedOnce] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [loadMoreError, setLoadMoreError] = useState('');
  const [retryTick, setRetryTick] = useState(0);
  const [error, setError] = useState('');
  const [hasMore, setHasMore] = useState(false);
  const [nextCursor, setNextCursor] = useState<{ beforeCreatedAt: string; beforeId: string } | null>(null);
  const [totalCount, setTotalCount] = useState(0);
  const [serverActorOptions, setServerActorOptions] = useState<ActivityActorOptionDTO[]>([]);
  const [serverMonthOptions, setServerMonthOptions] = useState<string[]>([]);
  const [hasOtherCategory, setHasOtherCategory] = useState(false);
  const [lastResponseFiltered, setLastResponseFiltered] = useState(false);
  const loadMoreAbortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    const trimmed = filters.query.trim();
    if (trimmed === debouncedQuery) {
      return;
    }
    if (trimmed === '') {
      setDebouncedQuery('');
      return;
    }
    const timer = window.setTimeout(() => {
      setDebouncedQuery(trimmed);
    }, 200);
    return () => window.clearTimeout(timer);
  }, [filters.query, debouncedQuery]);

  useEffect(() => {
    if (!groupId) {
      return;
    }
    loadMoreAbortRef.current?.abort();
    loadMoreAbortRef.current = null;
    setLoadingMore(false);
    setLoadMoreError('');

    const requestIsFiltered =
      debouncedQuery !== '' ||
      filters.category !== 'all' ||
      filters.actorId !== 'all' ||
      filters.month !== 'all' ||
      filters.source !== 'all';

    const controller = new AbortController();
    setLoading(true);
    setError('');
    api
      .getActivity(
        groupId,
        {
          limit: 50,
          q: debouncedQuery || undefined,
          category: filters.category !== 'all' ? filters.category : undefined,
          actorUserId: filters.actorId !== 'all' ? filters.actorId : undefined,
          month: filters.month !== 'all' ? filters.month : undefined,
          source: filters.source !== 'all' ? filters.source : undefined,
          tz: currentTimeZoneId(),
        },
        controller.signal,
      )
      .then((res) => {
        if (controller.signal.aborted) {
          return;
        }
        setActivities(res.activities);
        setHasMore(res.has_more);
        setNextCursor(
          res.has_more && res.next_before_created_at && res.next_before_id
            ? {
                beforeCreatedAt: res.next_before_created_at,
                beforeId: res.next_before_id,
              }
            : null,
        );
        setTotalCount(res.total_count);
        setServerActorOptions(res.actor_options);
        setServerMonthOptions(res.month_options);
        setHasOtherCategory(res.has_other_category);
        setLastResponseFiltered(requestIsFiltered);
        setHasLoadedOnce(true);
        setLoading(false);
      })
      .catch((err) => {
        if (controller.signal.aborted) {
          return;
        }
        setError(
          err instanceof Error ? err.message : 'Failed to load activity log.',
        );
        setHasLoadedOnce(true);
        setLoading(false);
      });
    return () => {
      controller.abort();
    };
  }, [
    groupId,
    refreshTick,
    retryTick,
    debouncedQuery,
    filters.category,
    filters.actorId,
    filters.month,
    filters.source,
  ]);

  useEffect(() => {
    return () => {
      loadMoreAbortRef.current?.abort();
    };
  }, []);

  const memberNames = useMemo(() => {
    const map = new Map<string, string>();
    for (const m of members) {
      map.set(m.id, m.name);
    }
    for (const opt of serverActorOptions) {
      if (!map.has(opt.id) && opt.name) {
        map.set(opt.id, opt.name);
      }
    }
    return map;
  }, [members, serverActorOptions]);

  const membersById = useMemo(() => {
    const map = new Map<string, GroupMemberDTO>();
    for (const m of members) {
      map.set(m.id, m);
    }
    return map;
  }, [members]);

  const settlementsById = useMemo(() => {
    const map = new Map<string, SettlementDTO>();
    for (const st of openSettlements) {
      map.set(st.id, st);
    }
    return map;
  }, [openSettlements]);

  const checkpointsBySettlementId = useMemo(() => {
    const map = new Map<string, CheckpointItem[]>();
    for (const cp of checkpoints) {
      const list = map.get(cp.settlement_id) ?? [];
      list.push(cp);
      map.set(cp.settlement_id, list);
    }
    return map;
  }, [checkpoints]);

  const categoryOptions = useMemo(() => {
    if (!hasOtherCategory && filters.category !== 'other') {
      return [...ACTIVITY_CATEGORY_OPTIONS];
    }
    return [...ACTIVITY_CATEGORY_OPTIONS, { value: 'other' as const, label: 'Other' }];
  }, [hasOtherCategory, filters.category]);

  const memberOptions = useMemo(() => {
    const options =
      serverActorOptions.length > 0
        ? serverActorOptions.map((opt) => ({
            id: opt.id,
            name: opt.name,
            isHistorical: opt.is_historical,
          }))
        : members.map((m) => ({
            id: m.id,
            name: m.name.trim() || m.id,
            isHistorical: false,
          }));
    if (
      filters.actorId !== 'all' &&
      !options.some((opt) => opt.id === filters.actorId)
    ) {
      return [
        ...options,
        {
          id: filters.actorId,
          name: memberNames.get(filters.actorId) ?? filters.actorId,
          isHistorical: true,
        },
      ];
    }
    return options;
  }, [serverActorOptions, members, filters.actorId, memberNames]);

  const monthOptions = useMemo(() => {
    if (filters.month !== 'all' && !serverMonthOptions.includes(filters.month)) {
      return [filters.month, ...serverMonthOptions].sort((a, b) => b.localeCompare(a));
    }
    return serverMonthOptions;
  }, [serverMonthOptions, filters.month]);

  const feedEntries = useMemo(
    () =>
      groupActivities(activities, {
        members: memberNames,
        groupCurrency,
      }),
    [activities, memberNames, groupCurrency],
  );

  const isFiltered = hasActiveActivityFilters(filters);

  if (!hasLoadedOnce && loading) {
    return (
      <section className="card">
        <p className="muted" style={{ margin: 0 }}>
          Loading activity log…
        </p>
      </section>
    );
  }

  if (!hasLoadedOnce && error) {
    return (
      <div className="alert alert-danger" role="alert">
        {error}
      </div>
    );
  }

  if (!isFiltered && !lastResponseFiltered && activities.length === 0 && !loading && !error) {
    return (
      <div className="empty-cycle">
        No activity recorded yet in this group.
      </div>
    );
  }

  const resetFilters = () => {
    setFilters(DEFAULT_ACTIVITY_FILTERS);
    setDebouncedQuery('');
    searchInputRef.current?.focus();
  };

  const handleLoadMore = () => {
    if (!nextCursor || loadingMore || loading) {
      return;
    }
    loadMoreAbortRef.current?.abort();
    const controller = new AbortController();
    loadMoreAbortRef.current = controller;
    setLoadingMore(true);
    setLoadMoreError('');
    api
      .getActivity(
        groupId,
        {
          limit: 50,
          beforeCreatedAt: nextCursor.beforeCreatedAt,
          beforeId: nextCursor.beforeId,
          q: debouncedQuery || undefined,
          category: filters.category !== 'all' ? filters.category : undefined,
          actorUserId: filters.actorId !== 'all' ? filters.actorId : undefined,
          month: filters.month !== 'all' ? filters.month : undefined,
          source: filters.source !== 'all' ? filters.source : undefined,
          tz: currentTimeZoneId(),
        },
        controller.signal,
      )
      .then((res) => {
        if (controller.signal.aborted) {
          return;
        }
        setActivities((prev) => {
          const seen = new Set(prev.map((item) => item.id));
          const appended = res.activities.filter((item) => !seen.has(item.id));
          return [...prev, ...appended];
        });
        setHasMore(res.has_more);
        setNextCursor(
          res.has_more && res.next_before_created_at && res.next_before_id
            ? {
                beforeCreatedAt: res.next_before_created_at,
                beforeId: res.next_before_id,
              }
            : null,
        );
        setTotalCount(res.total_count);
        setServerActorOptions(res.actor_options);
        setServerMonthOptions(res.month_options);
        setHasOtherCategory(res.has_other_category);
        setLoadingMore(false);
      })
      .catch((err) => {
        if (controller.signal.aborted) {
          return;
        }
        setLoadMoreError(
          err instanceof Error ? err.message : 'Failed to load older activity.',
        );
        setLoadingMore(false);
      });
  };

  const toggleExpanded = (id: string) => {
    setExpandedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      return next;
    });
  };

  const toggleGroupExpanded = (groupKey: string) => {
    setExpandedGroupKeys((prev) => {
      const next = new Set(prev);
      if (next.has(groupKey)) {
        next.delete(groupKey);
      } else {
        next.add(groupKey);
      }
      return next;
    });
  };

  const toggleShowAllChanges = (id: string) => {
    setShowAllChangesIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      return next;
    });
  };

  const handleRestoreClick = async (activity: ActivityLogDTO) => {
    if (restoringIdsRef.current.has(activity.id)) {
      return;
    }
    restoringIdsRef.current.add(activity.id);
    setRestoringIds(new Set(restoringIdsRef.current));
    setRestoreError('');
    try {
      await onRestore(activity);
    } catch (err) {
      setRestoreError(
        err instanceof Error ? err.message : 'Failed to restore item.',
      );
    } finally {
      restoringIdsRef.current.delete(activity.id);
      setRestoringIds(new Set(restoringIdsRef.current));
    }
  };

  const liveStatusMessage = loading
    ? 'Updating activity log…'
    : isFiltered || hasMore
      ? `Showing ${activities.length} of ${totalCount} ${totalCount === 1 ? 'activity' : 'activities'}`
      : `Showing all ${totalCount} ${totalCount === 1 ? 'activity' : 'activities'}`;

  return (
    <section className="stack-sm" aria-label="Group activity log">
      <div className="filter-bar activity-filter-bar" role="search" aria-label="Filter activity log">
        <div className="filter-top-row activity-filter-controls">
          <label htmlFor="activity-search" className="visually-hidden">
            Search activity
          </label>
          <input
            ref={searchInputRef}
            id="activity-search"
            type="search"
            className="input search-input"
            placeholder="Search summaries, members, or details…"
            value={filters.query}
            onChange={(e) =>
              setFilters((prev) => ({ ...prev, query: e.target.value }))
            }
          />
          <label htmlFor="activity-member-filter" className="visually-hidden">
            Filter by member
          </label>
          <select
            id="activity-member-filter"
            aria-label="Filter by member"
            className="input activity-filter-select"
            value={filters.actorId}
            onChange={(e) =>
              setFilters((prev) => ({ ...prev, actorId: e.target.value }))
            }
          >
            <option value="all">All members</option>
            {memberOptions.map((opt) => (
              <option key={opt.id} value={opt.id}>
                {opt.isHistorical ? `${opt.name} (former)` : opt.name}
              </option>
            ))}
          </select>
          <label htmlFor="activity-month-filter" className="visually-hidden">
            Filter by month
          </label>
          <select
            id="activity-month-filter"
            aria-label="Filter by month"
            className="input activity-filter-select"
            value={filters.month}
            onChange={(e) =>
              setFilters((prev) => ({ ...prev, month: e.target.value }))
            }
          >
            <option value="all">All months</option>
            {monthOptions.map((ym) => (
              <option key={ym} value={ym}>
                {formatYearMonth(ym)}
              </option>
            ))}
          </select>
        </div>

        <div className="tag-row activity-category-row">
          <div className="tag-chips" role="group" aria-label="Filter by event type">
            {categoryOptions.map((cat) => (
              <button
                key={cat.value}
                type="button"
                className="chip"
                aria-pressed={filters.category === cat.value}
                onClick={() =>
                  setFilters((prev) => ({ ...prev, category: cat.value }))
                }
              >
                {cat.label}
              </button>
            ))}
          </div>
          <div
            className="activity-source-filter"
            role="group"
            aria-label="Filter by source"
          >
            <span className="activity-source-label" aria-hidden="true">
              Source
            </span>
            <div className="activity-source-track">
              {ACTIVITY_SOURCE_OPTIONS.map((opt) => (
                <button
                  key={opt.value}
                  type="button"
                  className="chip activity-source-chip"
                  aria-pressed={filters.source === opt.value}
                  onClick={() =>
                    setFilters((prev) => ({ ...prev, source: opt.value }))
                  }
                >
                  {opt.label}
                </button>
              ))}
            </div>
          </div>
          <span className="visually-hidden" role="status" aria-live="polite">
            {liveStatusMessage}
          </span>
          {(isFiltered || hasMore) && (
            <div className="activity-filter-status">
              <span className="open-sum-badge tabular" aria-hidden="true">
                {activities.length} of {totalCount}
              </span>
              {isFiltered && (
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={resetFilters}
                >
                  Clear filters
                </button>
              )}
            </div>
          )}
        </div>
      </div>

      <div className="section-label">
        <span>Recent Activity</span>
      </div>
      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}
      {restoreError && (
        <div className="alert alert-danger" role="alert">
          {restoreError}
        </div>
      )}
      {loading && activities.length === 0 ? (
        <section className="card">
          <p className="muted" style={{ margin: 0 }}>
            Loading activity log…
          </p>
        </section>
      ) : error && activities.length === 0 ? (
        <div className="empty-cycle activity-empty-filtered">
          <button
            type="button"
            className="btn btn-sm"
            onClick={() => setRetryTick((prev) => prev + 1)}
          >
            Retry
          </button>
        </div>
      ) : activities.length === 0 ? (
        <div className="empty-cycle activity-empty-filtered">
          <p style={{ margin: 0 }}>No activity matches your current filters.</p>
          <button
            type="button"
            className="btn btn-sm"
            onClick={resetFilters}
          >
            Reset filters
          </button>
        </div>
      ) : (
        (() => {
          const renderActivityRow = (a: ActivityLogDTO, isNested = false) => {
            const badgeClass = actionBadgeClass(a.action);
            const isRestoring = restoringIds.has(a.id);
            const isExpanded = expandedIds.has(a.id);
            const panelId = `activity-details-${a.id}`;
            const isRefund = isRefundActivity(a);
            const isBulkEdited = a.entity_type === 'expense' && a.action === 'bulk_edited';
            const isExpense = a.entity_type === 'expense' && !isRefund && !isBulkEdited;
            const isExpenseEdited = isExpense && a.action === 'edited';
            const isImportBatch = isImportBatchActivity(a);
            const hasAuditJson = Boolean(
              (a.before_json && a.before_json.trim()) ||
                (a.after_json && a.after_json.trim()),
            );
            const inlineDiffLines = isExpenseEdited
              ? buildExpenseDiffLines(a.before_json, a.after_json, {
                  members: memberNames,
                  groupCurrency,
                  headline: a.summary,
                })
              : [];
            const inlineDiffPartition =
              inlineDiffLines.length > 0 ? partitionExpenseDiffLines(inlineDiffLines) : null;
            const showAllChanges = showAllChangesIds.has(a.id);
            const diffMoreId = `activity-diff-more-${a.id}`;
            const refundParentId = isRefund
              ? extractParentExpenseId(
                  a,
                  parseJsonRecord(a.before_json),
                  parseJsonRecord(a.after_json),
                )
              : null;
            const agentLabel = formatActivityAgentLabel(a);
            const rowLeadContent = (
              <span className="activity-lead">
                <DateBadge date={a.created_at} />
                <span className="activity-main">
                  <span className="flex-wrap">
                    <span className={`badge ${badgeClass}`}>
                      {a.action.replaceAll('_', ' ')}
                    </span>
                    <span className="activity-summary">{a.summary}</span>
                  </span>
                  <span className="activity-meta">
                    by{' '}
                    <span className="avatar-inline-meta">
                      <UserAvatar
                        size="sm"
                        user={
                          membersById.get(a.actor_user_id) ?? {
                            id: a.actor_user_id,
                            name: a.actor_name || 'Member',
                          }
                        }
                      />
                      <span>{a.actor_name || 'Member'}</span>
                    </span>
                    {agentLabel && (
                      <span
                        className="badge activity-agent-badge"
                        title={agentLabel}
                      >
                        {agentLabel}
                      </span>
                    )}
                  </span>
                </span>
              </span>
            );

            return (
              <article className={`activity-row${isNested ? ' activity-row-nested' : ''}`}>
                {isImportBatch ? (
                  <button
                    type="button"
                    className="activity-top activity-batch-toggle"
                    aria-expanded={isExpanded}
                    aria-controls={panelId}
                    aria-label={`${isExpanded ? 'Hide' : 'View'} details for ${a.summary}`}
                    onClick={() => toggleExpanded(a.id)}
                  >
                    {rowLeadContent}
                    <span className="btn btn-sm" aria-hidden="true">
                      {isExpanded ? 'Hide' : 'Details'}
                    </span>
                  </button>
                ) : (
                  <div className="activity-top">
                    {rowLeadContent}
                    <div className="activity-actions">
                      {a.can_restore && (
                        <button
                          type="button"
                          className="btn btn-primary btn-sm"
                          aria-label={`Undo ${a.summary}`}
                          disabled={isRestoring}
                          onClick={() => void handleRestoreClick(a)}
                        >
                          {isRestoring ? 'Restoring…' : 'Undo'}
                        </button>
                      )}
                      {isExpense && (
                        <>
                          <button
                            type="button"
                            className="btn btn-sm"
                            aria-label={`View expense for ${a.summary}`}
                            onClick={() => onOpenExpense(a.entity_id)}
                          >
                            View
                          </button>
                          {hasAuditJson && (
                            <button
                              type="button"
                              className="btn btn-ghost btn-sm"
                              aria-expanded={isExpanded}
                              aria-controls={panelId}
                              aria-label={`Details for ${a.summary}`}
                              onClick={() => toggleExpanded(a.id)}
                            >
                              {isExpanded ? 'Hide' : 'Details'}
                            </button>
                          )}
                        </>
                      )}
                      {isRefund && (
                        <>
                          {refundParentId && (
                            <button
                              type="button"
                              className="btn btn-sm"
                              aria-label={`View Expense for ${a.summary}`}
                              onClick={() => onOpenExpense(refundParentId)}
                            >
                              View Expense
                            </button>
                          )}
                          <button
                            type="button"
                            className="btn btn-ghost btn-sm"
                            aria-expanded={isExpanded}
                            aria-controls={panelId}
                            aria-label={`Details for ${a.summary}`}
                            onClick={() => toggleExpanded(a.id)}
                          >
                            {isExpanded ? 'Hide' : 'Details'}
                          </button>
                        </>
                      )}
                      {!isExpense && !isRefund && (
                        <button
                          type="button"
                          className="btn btn-sm"
                          aria-expanded={isExpanded}
                          aria-controls={panelId}
                          aria-label={`View details for ${a.summary}`}
                          onClick={() => toggleExpanded(a.id)}
                        >
                          {isExpanded ? 'Hide' : 'View'}
                        </button>
                      )}
                    </div>
                  </div>
                )}
                {!isExpanded && inlineDiffPartition && (
                  <div className="activity-inline-diffs">
                    <ul id={diffMoreId} className="edit-diff-list">
                      {inlineDiffPartition.visible.map(renderDiffLineItem)}
                      {showAllChanges &&
                        inlineDiffPartition.hidden.map(renderDiffLineItem)}
                    </ul>
                    {inlineDiffPartition.hidden.length > 0 && (
                      <button
                        type="button"
                        className="edit-diff-toggle"
                        aria-expanded={showAllChanges}
                        aria-controls={diffMoreId}
                        onClick={() => toggleShowAllChanges(a.id)}
                      >
                        {showAllChanges ? (
                          <>
                            Hide extra changes <span aria-hidden="true">▴</span>
                          </>
                        ) : (
                          <>
                            Show {inlineDiffPartition.hidden.length} more{' '}
                            {inlineDiffPartition.hidden.length === 1 ? 'change' : 'changes'}{' '}
                            <span aria-hidden="true">▾</span>
                          </>
                        )}
                      </button>
                    )}
                  </div>
                )}
                {isExpanded && (
                  <ActivityDetailPanel
                    groupId={groupId}
                    activity={a}
                    panelId={panelId}
                    groupCurrency={groupCurrency}
                    memberNames={memberNames}
                    totalMemberCount={members.length}
                    settlementsById={settlementsById}
                    checkpointsBySettlementId={checkpointsBySettlementId}
                    onOpenExpense={onOpenExpense}
                    onOpenSettlement={onOpenSettlement}
                    onViewLedger={onViewLedger}
                    onViewRecurring={onViewRecurring}
                    onOpenRecurring={onOpenRecurring}
                  />
                )}
              </article>
            );
          };

          let prevYearMonth = '';
          return feedEntries.map((entry) => {
            const entryDate =
              entry.kind === 'group' ? entry.newest_created_at : entry.item.created_at;
            const ym = getEventYearMonth(entryDate);
            const showMonthDivider = ym !== '' && ym !== prevYearMonth;
            if (ym) {
              prevYearMonth = ym;
            }

            if (entry.kind === 'single') {
              return (
                <Fragment key={entry.key}>
                  {showMonthDivider && <MonthDivider yearMonth={ym} />}
                  {renderActivityRow(entry.item)}
                </Fragment>
              );
            }

            const isGroupExpanded = expandedGroupKeys.has(entry.key);
            const groupListId = `activity-group-items-${entry.items[0].id}`;
            const groupSummary = formatActivityGroupSummary(entry);
            const groupAgentLabel = formatActivityAgentLabel(entry);

            return (
              <Fragment key={entry.key}>
                {showMonthDivider && <MonthDivider yearMonth={ym} />}
                <article
                  className="activity-row activity-group-card"
                  data-activity-count={entry.count}
                >
                  <div className="activity-top">
                    <span className="activity-lead">
                      <DateBadge date={entry.newest_created_at} rangeStart={entry.oldest_created_at} />
                      <span className="activity-main">
                        <span className="flex-wrap">
                          <span className={`badge ${entry.badge_class}`}>
                            {entry.count}× {entry.action_label}
                          </span>
                          <span className="activity-summary">{groupSummary}</span>
                        </span>
                        <span className="activity-meta">
                          by{' '}
                          <span className="avatar-inline-meta">
                            <UserAvatar
                              size="sm"
                              user={
                                membersById.get(entry.actor_user_id) ?? {
                                  id: entry.actor_user_id,
                                  name: entry.actor_name,
                                }
                              }
                            />
                            <span>{entry.actor_name}</span>
                          </span>
                          {groupAgentLabel && (
                            <span
                              className="badge activity-agent-badge"
                              title={groupAgentLabel}
                            >
                              {groupAgentLabel}
                            </span>
                          )}
                        </span>
                        {entry.shared_highlight && (
                          <span className="activity-group-highlight">
                            {entry.shared_highlight}
                          </span>
                        )}
                      </span>
                    </span>
                    <div className="activity-actions">
                      <button
                        type="button"
                        className="btn btn-sm activity-group-toggle"
                        aria-expanded={isGroupExpanded}
                        aria-controls={groupListId}
                        aria-label={`${isGroupExpanded ? 'Hide' : `Show ${entry.count}`} items for ${groupSummary}`}
                        onClick={() => toggleGroupExpanded(entry.key)}
                      >
                        {isGroupExpanded ? 'Hide items' : `Show ${entry.count} items`}
                      </button>
                    </div>
                  </div>
                  {isGroupExpanded && (
                    <div
                      id={groupListId}
                      className="activity-group-children"
                      role="list"
                      aria-label={`${entry.count} grouped activity items`}
                    >
                      {entry.items.map((child) => (
                        <div key={child.id} className="activity-group-child" role="listitem">
                          {renderActivityRow(child, true)}
                        </div>
                      ))}
                    </div>
                  )}
                </article>
              </Fragment>
            );
          });
        })()
      )}
      {hasMore && !loading && (
        <div className="activity-load-more-wrap">
          {loadMoreError && (
            <div className="alert alert-danger" role="alert">
              {loadMoreError}
            </div>
          )}
          <button
            type="button"
            className="btn btn-sm"
            disabled={loadingMore}
            onClick={handleLoadMore}
          >
            {loadingMore
              ? 'Loading older activity…'
              : 'Load older activity'}
          </button>
        </div>
      )}
    </section>
  );
}
