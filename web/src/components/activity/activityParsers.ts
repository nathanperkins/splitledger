import type { ActivityLogDTO, ImportBatchItemPageDTO } from '../../api/client';
import { readReceiptCount } from '../../lib/refundReceiptDraft';
import {
  formatFieldValue,
  formatHumanLabel,
  formatMethodLabel,
  isPlainObject,
  nonEmptyString,
  type JsonRecord,
} from './activityFormatters';

export interface DetailRow {
  key: string;
  label: string;
  value: string;
  mono?: boolean;
}

export interface DiffRow {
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

export function isRefundActivity(a: ActivityLogDTO): boolean {
  return a.entity_type === 'refund' || a.action.startsWith('refund_');
}

export function isRecurringActivity(a: ActivityLogDTO): boolean {
  return a.entity_type === 'recurring' || a.action.startsWith('recurring_');
}

export function isSettlementActivity(a: ActivityLogDTO): boolean {
  return a.entity_type === 'settlement' || a.action === 'settled';
}

export function isImportBatchActivity(a: ActivityLogDTO): boolean {
  return a.entity_type === 'import_batch' || a.action === 'imported';
}

export interface ImportBatchPreviewItem {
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

export function parseImportBatchItems(
  raw: unknown,
  fallbackCurrency: string,
): ImportBatchPreviewItem[] {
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

export interface RecurringBulkLinkPreviewItem {
  expenseId: string;
  title: string;
  expenseDate: string;
  amountMinor: number | null;
  currency: string;
  previousRecurringRuleId?: string;
  previousRecurringRuleTitle?: string;
}

export function parseRecurringBulkLinkItems(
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

export function parseSettlementSummaryFallback(summary: string): {
  from?: string;
  to?: string;
  amount?: string;
  method?: string;
} {
  const m = /^(.+?)\s+paid\s+(.+?)\s+(\$[\d,]+(?:\.\d{2})?)\s+via\s+([A-Za-z0-9_-]+)/i.exec(
    summary.trim(),
  );
  if (!m) {
    return {};
  }
  const [, from, to, amount, method] = m;
  if (!from || !to || !amount || !method) {
    return {};
  }
  return {
    from: from.trim(),
    to: to.trim(),
    amount: amount.trim(),
    method: formatMethodLabel(method.trim()),
  };
}

export function extractParentExpenseId(
  a: ActivityLogDTO,
  before: JsonRecord | null,
  after: JsonRecord | null,
): string | null {
  if (isRefundActivity(a)) {
    const fromJson = nonEmptyString(after?.expense_id) ?? nonEmptyString(before?.expense_id);
    if (fromJson) {
      return fromJson;
    }
    if (a.entity_type === 'expense' && a.entity_id.trim()) {
      return a.entity_id.trim();
    }
    return null;
  }
  if (isRecurringActivity(a)) {
    return nonEmptyString(after?.source_expense_id) ?? nonEmptyString(before?.source_expense_id);
  }
  if (a.action === 'bulk_edited') {
    return null;
  }
  if (a.entity_type === 'expense' && a.entity_id.trim()) {
    return a.entity_id.trim();
  }
  return null;
}

export function buildGenericDetailRows(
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
    if (
      key === 'receipt_uri' &&
      (typeof record.receipt_count === 'number' || !nonEmptyString(value))
    ) {
      continue;
    }
    if (value === '' || value === null || value === undefined) {
      continue;
    }
    if (
      (key === 'deleted' ||
        key === 'receipt_count' ||
        key === 'adjustment_delta_minor' ||
        key === 'adjustment_delta_cents') &&
      !value
    ) {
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

export function buildDiffRows(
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
      (key === 'interval_count' || key === 'interval_unit') &&
      (nonEmptyString(before.frequency) || nonEmptyString(after.frequency))
    ) {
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
    if (key === 'to_user_id' && (nonEmptyString(before.to_name) || nonEmptyString(after.to_name))) {
      continue;
    }
    if (
      key === 'receipt_uri' &&
      (typeof before.receipt_count === 'number' || typeof after.receipt_count === 'number')
    ) {
      continue;
    }
    const rawBefore =
      key === 'deleted'
        ? Boolean(before[key])
        : key === 'receipt_count'
          ? readReceiptCount(before)
          : before[key];
    const rawAfter =
      key === 'deleted'
        ? Boolean(after[key])
        : key === 'receipt_count'
          ? readReceiptCount(after)
          : after[key];
    const bVal = formatFieldValue(
      key,
      rawBefore,
      before,
      memberNames,
      totalMemberCount,
      groupCurrency,
    );
    const aVal = formatFieldValue(
      key,
      rawAfter,
      after,
      memberNames,
      totalMemberCount,
      groupCurrency,
    );
    if (bVal === aVal) {
      if (key === 'receipt_count') {
        const bUri = nonEmptyString(before.receipt_uri);
        const aUri = nonEmptyString(after.receipt_uri);
        if (bUri && aUri && bUri !== aUri) {
          diffs.push({
            key,
            label: formatHumanLabel(key),
            before: bVal,
            after: 'Replaced',
          });
        }
      }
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

export interface BulkEditChangeChip {
  key: string;
  label: string;
  tone: 'accent' | 'ok' | 'warn' | 'danger' | 'neutral';
}

export function buildBulkEditChangeChips(after: JsonRecord | null): BulkEditChangeChip[] {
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
      const clean = after.tags_add.filter(
        (t): t is string => typeof t === 'string' && t.trim() !== '',
      );
      for (const t of clean) {
        chips.push({ key: `tag-add-${t}`, label: `+ #${t.trim()}`, tone: 'ok' });
      }
    }
    if (Array.isArray(after.tags_remove)) {
      const clean = after.tags_remove.filter(
        (t): t is string => typeof t === 'string' && t.trim() !== '',
      );
      for (const t of clean) {
        chips.push({ key: `tag-rm-${t}`, label: `− #${t.trim()}`, tone: 'danger' });
      }
    }
  }
  if (isPlainObject(after.metadata_set)) {
    for (const [k, v] of Object.entries(after.metadata_set).sort(([a], [b]) =>
      a.localeCompare(b),
    )) {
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
