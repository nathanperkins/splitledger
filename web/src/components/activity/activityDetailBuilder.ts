import type { ActivityLogDTO, SettlementDTO } from '../../api/client';
import { formatDateWithYear, formatEventDateTime } from '../../lib/dates';
import { formatActivityAgentLabel } from '../../lib/activityGrouping';
import { buildExpenseDiffLines, type ExpenseDiffLine } from '../../lib/expenseDiff';
import { formatMinor, formatNum, formatSignedMinor } from '../../lib/money';
import {
  formatFrequencyBadge,
  formatFrequencyPhrase,
  formatFrequencyWeekdayLabel,
  formatWeekdayFromISO,
  isDayOfMonthAnchored,
} from '../../lib/recurring';
import {
  formatDayOrdinal,
  formatImportSourceLabel,
  formatMethodLabel,
  formatModeLabel,
  formatSplitConfig,
  formatWeightEntries,
  isPlainObject,
  nonEmptyString,
  parseJsonRecord,
  resolveMemberName,
  type CheckpointItem,
  type JsonRecord,
} from './activityFormatters';
import {
  buildBulkEditChangeChips,
  buildDiffRows,
  buildGenericDetailRows,
  extractParentExpenseId,
  isImportBatchActivity,
  isRecurringActivity,
  isRefundActivity,
  isSettlementActivity,
  parseImportBatchItems,
  parseRecurringBulkLinkItems,
  parseSettlementSummaryFallback,
  type BulkEditChangeChip,
  type DetailRow,
  type DiffRow,
  type ImportBatchPreviewItem,
  type RecurringBulkLinkPreviewItem,
} from './activityParsers';

export interface ActivityDetailModel {
  heading: string;
  rows: DetailRow[];
  diffs: DiffRow[];
  expenseDiffLines: ExpenseDiffLine[];
  isDefaultSplit: boolean;
  isRecurring: boolean;
  isSettlement: boolean;
  isImportBatch: boolean;
  isRecurringBulkOp: boolean;
  isRecurringBulkUnlink: boolean;
  isBulkEdited: boolean;
  bulkLinkItems: RecurringBulkLinkPreviewItem[];
  bulkLinkCount: number;
  bulkEditItems: RecurringBulkLinkPreviewItem[];
  bulkEditCount: number;
  bulkEditChips: BulkEditChangeChip[];
  batchCurrency: string;
  batchDraftId: string | null;
  previewBatchItems: ImportBatchPreviewItem[];
  previewBatchTotalItems: number;
  previewBatchTruncated: boolean;
  sourceExpenseId: string | null;
  targetRecurringRuleId: string | null;
}

export function buildActivityDetailModel({
  activity,
  groupCurrency = 'USD',
  memberNames,
  totalMemberCount,
  settlementsById,
  checkpointsBySettlementId,
}: {
  activity: ActivityLogDTO;
  groupCurrency?: string;
  memberNames: Map<string, string>;
  totalMemberCount: number;
  settlementsById: Map<string, SettlementDTO>;
  checkpointsBySettlementId: Map<string, CheckpointItem[]>;
}): ActivityDetailModel {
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
    ? (nonEmptyString(after?.draft_id) ?? (activity.entity_id.trim() || null))
    : null;
  const previewBatchItems = isImportBatch ? parseImportBatchItems(after?.items, batchCurrency) : [];
  const previewBatchTotalItems =
    isImportBatch && typeof after?.total_items === 'number' && Number.isFinite(after.total_items)
      ? after.total_items
      : previewBatchItems.length;
  const previewBatchTruncated =
    isImportBatch &&
    Boolean(after?.items_truncated) &&
    previewBatchTotalItems > previewBatchItems.length;

  const sourceExpenseId = isRecurring
    ? isRecurringLinkEvent
      ? (nonEmptyString(after?.expense_id) ??
        nonEmptyString(before?.expense_id) ??
        (activity.entity_type === 'expense' ? activity.entity_id : null))
      : extractParentExpenseId(activity, before, after)
    : null;
  const targetRecurringRuleId = isRecurring
    ? (nonEmptyString(after?.recurring_rule_id) ??
      nonEmptyString(before?.recurring_rule_id) ??
      (activity.entity_type === 'recurring' && activity.entity_id.trim()
        ? activity.entity_id.trim()
        : null))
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
      typeof before?.simplify_debts === 'boolean' ? (before.simplify_debts ? 'On' : 'Off') : '—';
    const afterSimplify =
      typeof after?.simplify_debts === 'boolean' ? (after.simplify_debts ? 'On' : 'Off') : '—';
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
    const afterCfg = isPlainObject(after?.default_split_config) ? after.default_split_config : {};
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
        before: formatSplitConfig(
          beforeCfg,
          beforeMode,
          memberNames,
          totalMemberCount,
          groupCurrency,
        ),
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
      const intervalCount =
        typeof target.interval_count === 'number' ? target.interval_count : undefined;
      const intervalUnit = nonEmptyString(target.interval_unit) ?? undefined;
      const nextRun = nonEmptyString(target.next_run_date);
      if (freq) {
        rows.push({
          key: 'frequency',
          label: 'Frequency',
          value: formatFrequencyBadge(freq, intervalCount, intervalUnit),
        });
        if (
          !isDayOfMonthAnchored(freq, intervalUnit, intervalCount) &&
          nextRun &&
          formatWeekdayFromISO(nextRun)
        ) {
          rows.push({
            key: 'schedule',
            label: 'Schedule',
            value: formatFrequencyWeekdayLabel(freq, nextRun, intervalCount, intervalUnit),
          });
        }
      }
      if (
        typeof target.day_of_month === 'number' &&
        isDayOfMonthAnchored(freq ?? 'monthly', intervalUnit, intervalCount)
      ) {
        const phrase = formatFrequencyPhrase(freq ?? 'monthly', intervalCount, intervalUnit);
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
      rows.push({
        key: 'recorded',
        label: 'Recorded',
        value: formatEventDateTime(activity.created_at),
      });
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
        rows.push({
          key: 'refund_date',
          label: 'Refund date',
          value: formatDateWithYear(refundDate),
        });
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
      if (
        isPlainObject(target.credited_by_user) &&
        Object.keys(target.credited_by_user).length > 0
      ) {
        rows.push({
          key: 'credited_by_user',
          label: 'Credited splits',
          value: formatWeightEntries(
            target.credited_by_user,
            memberNames,
            'minor',
            nonEmptyString(target.currency) ?? groupCurrency,
          ),
        });
      }
      const rc =
        typeof target.receipt_count === 'number' && Number.isFinite(target.receipt_count)
          ? target.receipt_count
          : 0;
      if (rc > 0 || nonEmptyString(target.receipt_uri)) {
        rows.push({
          key: 'receipt',
          label: 'Receipt',
          value: rc > 1 ? `${rc} pages` : rc === 1 ? '1 page' : 'Attached',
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
        rows.push({
          key: 'cleanup',
          label: 'Placeholder account',
          value: 'Deleted (no remaining references)',
        });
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
      typeof after.replaced_count === 'number' && after.replaced_count > 0
        ? after.replaced_count
        : 0;
    const settlementCount =
      typeof after.settlement_count === 'number' && after.settlement_count > 0
        ? after.settlement_count
        : 0;
    const refundCount =
      typeof after.refund_count === 'number' && after.refund_count > 0 ? after.refund_count : 0;
    const countParts: string[] = [];
    if (expenseCount > 0) {
      countParts.push(`${formatNum(expenseCount)} ${expenseCount === 1 ? 'expense' : 'expenses'}`);
    }
    if (replacedCount > 0) {
      countParts.push(
        `${formatNum(replacedCount)} updated ${replacedCount === 1 ? 'expense' : 'expenses'}`,
      );
    }
    if (settlementCount > 0) {
      countParts.push(
        `${formatNum(settlementCount)} ${settlementCount === 1 ? 'settlement' : 'settlements'}`,
      );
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
      rows.push({
        key: 'date_range',
        label: 'Date range',
        value: formatDateWithYear((dateMin ?? dateMax)!),
      });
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
    rows = buildGenericDetailRows(
      (after ?? before) as JsonRecord,
      memberNames,
      totalMemberCount,
      groupCurrency,
    );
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

  return {
    heading,
    rows,
    diffs,
    expenseDiffLines,
    isDefaultSplit,
    isRecurring,
    isSettlement,
    isImportBatch,
    isRecurringBulkOp,
    isRecurringBulkUnlink,
    isBulkEdited,
    bulkLinkItems,
    bulkLinkCount,
    bulkEditItems,
    bulkEditCount,
    bulkEditChips,
    batchCurrency,
    batchDraftId,
    previewBatchItems,
    previewBatchTotalItems,
    previewBatchTruncated,
    sourceExpenseId,
    targetRecurringRuleId,
  };
}
