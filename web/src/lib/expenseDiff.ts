import { formatMinor } from './money.ts';

export interface ExpenseDiffLine {
  /** Field key for React keys and deduplication. */
  key: string;
  /** Short human-readable field label (e.g. 'Payer', 'Splits', 'Tags'). */
  label: string;
  /** Formatted diff value without the label prefix. */
  value: string;
  /** Complete compact single-line diff string. */
  text: string;
  /** Financial impact lines are never collapsed in the Activity Log. */
  financial: boolean;
  /** Priority sort order (lower renders first). */
  priority: number;
}

export interface BuildExpenseDiffOptions {
  /** Member display name lookup (user_id -> name). */
  members?: ReadonlyMap<string, string> | Readonly<Record<string, string>>;
  /** Group fallback currency when before/after JSON omits currency. */
  groupCurrency?: string;
  /**
   * Activity/history headline text. When the headline already contains the
   * canonical `($old → $new)` amount change, the duplicate Amount line is
   * suppressed unless the original foreign currency/amount also changed.
   */
  headline?: string;
}

export interface ExpenseDiffPartition {
  visible: ExpenseDiffLine[];
  hidden: ExpenseDiffLine[];
  visibleCount: number;
}

type JsonRecord = Record<string, unknown>;

function parseRecord(raw: string | null | undefined): JsonRecord | null {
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

function nonEmptyStr(value: unknown): string | null {
  if (typeof value !== 'string') {
    return null;
  }
  const trimmed = value.trim();
  return trimmed ? trimmed : null;
}

function finiteNumber(value: unknown): number | null {
  return typeof value === 'number' && Number.isFinite(value) ? value : null;
}

function resolveMemberName(
  userId: string,
  members: ReadonlyMap<string, string> | Readonly<Record<string, string>> | undefined,
): string {
  const id = userId.trim();
  if (!id) {
    return '(empty)';
  }
  if (!members) {
    return id;
  }
  if (members instanceof Map) {
    return members.get(id) ?? id;
  }
  const rec = members as Readonly<Record<string, string>>;
  return Object.prototype.hasOwnProperty.call(rec, id) ? (rec[id] ?? id) : id;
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
    default:
      return mode.charAt(0).toUpperCase() + mode.slice(1);
  }
}

function normalizeTagList(raw: unknown): string[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  const seen = new Set<string>();
  const out: string[] = [];
  for (const item of raw) {
    if (typeof item !== 'string') {
      continue;
    }
    const cleaned = item.trim().replace(/^#+/, '').trim().toLowerCase();
    if (!cleaned || seen.has(cleaned)) {
      continue;
    }
    seen.add(cleaned);
    out.push(cleaned);
  }
  return out.sort((a, b) => a.localeCompare(b));
}

function readStringMap(raw: unknown): Record<string, string> {
  if (!isPlainObject(raw)) {
    return {};
  }
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(raw)) {
    if (v === undefined || v === null) {
      continue;
    }
    out[k] = String(v);
  }
  return out;
}

function pushLine(
  lines: ExpenseDiffLine[],
  key: string,
  label: string,
  value: string,
  financial: boolean,
  priority: number,
  textOverride?: string,
): void {
  lines.push({
    key,
    label,
    value,
    text: textOverride ?? `${label}: ${value}`,
    financial,
    priority,
  });
}

function formatOrEmpty(value: string, emptyLabel = '(empty)'): string {
  return value ? value : emptyLabel;
}

function hasOwn(obj: JsonRecord, key: string): boolean {
  return Object.prototype.hasOwnProperty.call(obj, key);
}

const MAX_DISPLAYED_ITEM_DIFF_PARTS = 8;

interface NormalizedAuditItem {
  id: string;
  name: string;
  amountMinor: number;
  quantity: number;
  assignedUserIds: string[];
  category: string;
  allocationMode: 'assigned' | 'proportional';
}

function normalizeUserIdList(raw: unknown): string[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  const seen = new Set<string>();
  const out: string[] = [];
  for (const entry of raw) {
    if (typeof entry !== 'string') {
      continue;
    }
    const id = entry.trim();
    if (!id || seen.has(id)) {
      continue;
    }
    seen.add(id);
    out.push(id);
  }
  return out.sort((a, b) => a.localeCompare(b));
}

function normalizeAuditItemList(raw: unknown): NormalizedAuditItem[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  const out: NormalizedAuditItem[] = [];
  for (const entry of raw) {
    if (!isPlainObject(entry)) {
      continue;
    }
    const id = nonEmptyStr(entry.id) ?? '';
    const name = nonEmptyStr(entry.name) ?? '(unnamed)';
    const amountMinor = finiteNumber(entry.amount_minor) ?? 0;
    const rawQty = finiteNumber(entry.quantity);
    const quantity = rawQty !== null && rawQty >= 1 ? Math.trunc(rawQty) : 1;
    const assignedUserIds = normalizeUserIdList(entry.assigned_user_ids);
    const category = nonEmptyStr(entry.category) ?? '';
    const rawAlloc = (nonEmptyStr(entry.allocation_mode) ?? '').toLowerCase();
    const allocationMode: 'assigned' | 'proportional' =
      rawAlloc === 'proportional' ? 'proportional' : 'assigned';
    out.push({ id, name, amountMinor, quantity, assignedUserIds, category, allocationMode });
  }
  return out;
}

function itemSignature(item: NormalizedAuditItem): string {
  return `${item.name.toLowerCase()}\0${item.amountMinor}\0${item.quantity}\0${item.category.toLowerCase()}\0${item.allocationMode}\0${item.assignedUserIds.join(',')}`;
}

function sameStringArray(a: readonly string[], b: readonly string[]): boolean {
  if (a.length !== b.length) {
    return false;
  }
  for (let i = 0; i < a.length; i += 1) {
    if (a[i] !== b[i]) {
      return false;
    }
  }
  return true;
}

function formatAuditItemSummary(item: NormalizedAuditItem, currency: string): string {
  const amt = formatMinor(item.amountMinor, currency);
  const qty = item.quantity > 1 ? `×${item.quantity}, ` : '';
  return `${item.name} (${qty}${amt})`;
}

function formatAssigneeDiff(
  beforeIds: readonly string[],
  afterIds: readonly string[],
  members: ReadonlyMap<string, string> | Readonly<Record<string, string>> | undefined,
): string {
  const bSet = new Set(beforeIds);
  const aSet = new Set(afterIds);
  const added = afterIds.filter((id) => !bSet.has(id)).map((id) => resolveMemberName(id, members));
  const removed = beforeIds
    .filter((id) => !aSet.has(id))
    .map((id) => resolveMemberName(id, members));
  const hasShared = beforeIds.some((id) => aSet.has(id));
  if (!hasShared && added.length > 0 && removed.length > 0) {
    return `assigned ${removed.join(', ')} → ${added.join(', ')}`;
  }
  const parts = [...added.map((n) => `+${n}`), ...removed.map((n) => `-${n}`)];
  return `assigned ${parts.join(', ')}`;
}

function buildItemDiffParts(
  beforeItems: readonly NormalizedAuditItem[],
  afterItems: readonly NormalizedAuditItem[],
  beforeCurrency: string,
  afterCurrency: string,
  currencyChanged: boolean,
  members: ReadonlyMap<string, string> | Readonly<Record<string, string>> | undefined,
): string[] {
  const matchedBefore = new Set<number>();
  const matchedAfter = new Set<number>();
  const pairs: Array<{ b: NormalizedAuditItem; a: NormalizedAuditItem }> = [];

  // Pass 1: match by stable item id.
  const afterIndicesById = new Map<string, number[]>();
  afterItems.forEach((item, idx) => {
    if (!item.id) {
      return;
    }
    const list = afterIndicesById.get(item.id);
    if (list) {
      list.push(idx);
    } else {
      afterIndicesById.set(item.id, [idx]);
    }
  });
  beforeItems.forEach((b, bIdx) => {
    if (!b.id) {
      return;
    }
    const candidates = afterIndicesById.get(b.id);
    if (!candidates || candidates.length === 0) {
      return;
    }
    const aIdx = candidates.shift();
    const afterItem = aIdx !== undefined ? afterItems[aIdx] : undefined;
    if (aIdx === undefined || !afterItem) {
      return;
    }
    matchedBefore.add(bIdx);
    matchedAfter.add(aIdx);
    pairs.push({ b, a: afterItem });
  });

  // Pass 2a: fallback match by identical signature (avoids false remove/add on regenerated IDs).
  const afterIndicesBySig = new Map<string, number[]>();
  afterItems.forEach((item, idx) => {
    if (matchedAfter.has(idx)) {
      return;
    }
    const sig = itemSignature(item);
    const list = afterIndicesBySig.get(sig);
    if (list) {
      list.push(idx);
    } else {
      afterIndicesBySig.set(sig, [idx]);
    }
  });
  beforeItems.forEach((b, bIdx) => {
    if (matchedBefore.has(bIdx)) {
      return;
    }
    const sig = itemSignature(b);
    const candidates = afterIndicesBySig.get(sig);
    if (!candidates || candidates.length === 0) {
      return;
    }
    const aIdx = candidates.shift();
    const afterItem = aIdx !== undefined ? afterItems[aIdx] : undefined;
    if (aIdx === undefined || !afterItem) {
      return;
    }
    matchedBefore.add(bIdx);
    matchedAfter.add(aIdx);
    pairs.push({ b, a: afterItem });
  });

  // Pass 2b: fallback match remaining items by case-insensitive name.
  const afterIndicesByName = new Map<string, number[]>();
  afterItems.forEach((item, idx) => {
    if (matchedAfter.has(idx)) {
      return;
    }
    const key = item.name.toLowerCase();
    const list = afterIndicesByName.get(key);
    if (list) {
      list.push(idx);
    } else {
      afterIndicesByName.set(key, [idx]);
    }
  });
  beforeItems.forEach((b, bIdx) => {
    if (matchedBefore.has(bIdx)) {
      return;
    }
    const key = b.name.toLowerCase();
    const candidates = afterIndicesByName.get(key);
    if (!candidates || candidates.length === 0) {
      return;
    }
    const aIdx = candidates.shift();
    const afterItem = aIdx !== undefined ? afterItems[aIdx] : undefined;
    if (aIdx === undefined || !afterItem) {
      return;
    }
    matchedBefore.add(bIdx);
    matchedAfter.add(aIdx);
    pairs.push({ b, a: afterItem });
  });

  const addedParts: string[] = [];
  afterItems.forEach((item, idx) => {
    if (!matchedAfter.has(idx)) {
      addedParts.push(`+${formatAuditItemSummary(item, afterCurrency)}`);
    }
  });

  const removedParts: string[] = [];
  beforeItems.forEach((item, idx) => {
    if (!matchedBefore.has(idx)) {
      removedParts.push(`-${formatAuditItemSummary(item, beforeCurrency)}`);
    }
  });

  const modifiedParts: string[] = [];
  for (const { b, a } of pairs) {
    const changes: string[] = [];
    if (
      b.amountMinor !== a.amountMinor ||
      (currencyChanged && (b.amountMinor !== 0 || a.amountMinor !== 0))
    ) {
      changes.push(
        `${formatMinor(b.amountMinor, beforeCurrency)} → ${formatMinor(a.amountMinor, afterCurrency)}`,
      );
    }
    if (b.quantity !== a.quantity) {
      changes.push(`×${b.quantity} → ×${a.quantity}`);
    }
    if (b.category !== a.category) {
      changes.push(
        `category ${formatOrEmpty(b.category, '(none)')} → ${formatOrEmpty(a.category, '(none)')}`,
      );
    }
    if (b.allocationMode !== a.allocationMode) {
      changes.push(`${b.allocationMode} → ${a.allocationMode}`);
    }
    if (!sameStringArray(b.assignedUserIds, a.assignedUserIds)) {
      changes.push(formatAssigneeDiff(b.assignedUserIds, a.assignedUserIds, members));
    }
    const nameChanged = b.name !== a.name;
    if (nameChanged && changes.length > 0) {
      modifiedParts.push(`${b.name} → ${a.name}: ${changes.join(', ')}`);
    } else if (nameChanged) {
      modifiedParts.push(`${b.name} → ${a.name}`);
    } else if (changes.length > 0) {
      modifiedParts.push(`${a.name}: ${changes.join(', ')}`);
    }
  }

  return [...addedParts, ...removedParts, ...modifiedParts];
}

/**
 * Derives compact, priority-sorted field-level edit diffs dynamically from an
 * expense activity/history entry's `before_json` and `after_json` payloads.
 *
 * Priority order:
 *   Financial (never collapsed): Amount, Payer, Splits, Split mode, FX rate, Tax, Tip, Line items
 *   Core identity:               Payee, Description, Date
 *   Organization:                Category, Tags
 *   Low-signal details:          Metadata, Receipt, Icon
 */
export function buildExpenseDiffLines(
  beforeJson: string | null | undefined,
  afterJson: string | null | undefined,
  options: BuildExpenseDiffOptions = {},
): ExpenseDiffLine[] {
  const before = parseRecord(beforeJson);
  const after = parseRecord(afterJson);
  if (!before || !after) {
    return [];
  }

  const { members, groupCurrency = 'USD', headline = '' } = options;
  const fallbackCurrency = (groupCurrency.trim() || 'USD').toUpperCase();
  const beforeCurrency = (nonEmptyStr(before.currency) ?? fallbackCurrency).toUpperCase();
  const afterCurrency = (nonEmptyStr(after.currency) ?? fallbackCurrency).toUpperCase();

  const lines: ExpenseDiffLine[] = [];

  // 1. Amount (financial: true, priority 10)
  const bAmt = finiteNumber(before.amount_minor) ?? finiteNumber(before.amount_cents);
  const aAmt = finiteNumber(after.amount_minor) ?? finiteNumber(after.amount_cents);
  const amountChanged = bAmt !== null && aAmt !== null && bAmt !== aAmt;
  const currencyChanged = beforeCurrency !== afterCurrency;

  const bOrigAmt = finiteNumber(before.original_amount_minor);
  const aOrigAmt = finiteNumber(after.original_amount_minor);
  const bOrigCurr = (nonEmptyStr(before.original_currency) ?? '').toUpperCase();
  const aOrigCurr = (nonEmptyStr(after.original_currency) ?? '').toUpperCase();

  const formatOrig = (amt: number | null, curr: string): string => {
    if (amt === null || !curr) {
      return '';
    }
    return formatMinor(amt, curr);
  };
  const bOrigStr = formatOrig(bOrigAmt, bOrigCurr);
  const aOrigStr = formatOrig(aOrigAmt, aOrigCurr);
  const origDisplayChanged = bOrigStr !== aOrigStr;

  const headlineContainsAmountPair = (oldFmt: string, newFmt: string): boolean => {
    if (!headline) {
      return false;
    }
    const target = `(${oldFmt} → ${newFmt})`;
    if (headline.includes(target)) {
      return true;
    }
    return headline.replaceAll(',', '').includes(target.replaceAll(',', ''));
  };

  if (amountChanged || currencyChanged) {
    const oldFmt = bAmt !== null ? formatMinor(bAmt, beforeCurrency) : '(empty)';
    const newFmt = aAmt !== null ? formatMinor(aAmt, afterCurrency) : '(empty)';
    const headlineHasAmount = headlineContainsAmountPair(oldFmt, newFmt);
    if (!headlineHasAmount) {
      const oldPart = origDisplayChanged && bOrigStr ? `${oldFmt} (${bOrigStr})` : oldFmt;
      const newPart = origDisplayChanged && aOrigStr ? `${newFmt} (${aOrigStr})` : newFmt;
      pushLine(lines, 'amount', 'Amount', `${oldPart} → ${newPart}`, true, 10);
    } else if (origDisplayChanged) {
      pushLine(
        lines,
        'amount',
        'Amount',
        `${formatOrEmpty(bOrigStr, '(none)')} → ${formatOrEmpty(aOrigStr, '(none)')}`,
        true,
        10,
      );
    }
  } else if (origDisplayChanged) {
    pushLine(
      lines,
      'amount',
      'Amount',
      `${formatOrEmpty(bOrigStr, '(none)')} → ${formatOrEmpty(aOrigStr, '(none)')}`,
      true,
      10,
    );
  }

  // 2. Payer (financial: true, priority 20)
  const bPayer = nonEmptyStr(before.paid_by_user_id) ?? '';
  const aPayer = nonEmptyStr(after.paid_by_user_id) ?? '';
  if (bPayer !== aPayer) {
    pushLine(
      lines,
      'payer',
      'Payer',
      `${resolveMemberName(bPayer, members)} → ${resolveMemberName(aPayer, members)}`,
      true,
      20,
    );
  }

  // 3. Splits (financial: true, priority 30) & Split mode (financial: true, priority 35)
  const bSplits = isPlainObject(before.splits) ? before.splits : null;
  const aSplits = isPlainObject(after.splits) ? after.splits : null;
  if (bSplits || aSplits) {
    const userIds = Array.from(
      new Set([...Object.keys(bSplits ?? {}), ...Object.keys(aSplits ?? {})]),
    );
    const changedUsers = userIds
      .map((uid) => {
        const bVal = finiteNumber(bSplits?.[uid]) ?? 0;
        const aVal = finiteNumber(aSplits?.[uid]) ?? 0;
        const name = resolveMemberName(uid, members);
        return { uid, name, bVal, aVal };
      })
      .filter((entry) => entry.bVal !== entry.aVal || currencyChanged)
      .sort((x, y) => x.name.localeCompare(y.name));

    if (changedUsers.length > 0) {
      const value = changedUsers
        .map(
          (entry) =>
            `${entry.name} ${formatMinor(entry.bVal, beforeCurrency)} → ${formatMinor(entry.aVal, afterCurrency)}`,
        )
        .join(', ');
      pushLine(lines, 'splits', 'Splits', value, true, 30);
    }
  }

  const bMode = nonEmptyStr(before.split_mode) ?? '';
  const aMode = nonEmptyStr(after.split_mode) ?? '';
  if (bMode !== aMode) {
    const bLabel = bMode ? formatModeLabel(bMode) : '(empty)';
    const aLabel = aMode ? formatModeLabel(aMode) : '(empty)';
    pushLine(lines, 'split_mode', 'Split mode', `${bLabel} → ${aLabel}`, true, 35);
  }

  // 4. FX rate (financial: true, priority 40)
  const bRate = nonEmptyStr(before.fx_rate) ?? '';
  const aRate = nonEmptyStr(after.fx_rate) ?? '';
  const bFxSrc = nonEmptyStr(before.fx_source) ?? '';
  const aFxSrc = nonEmptyStr(after.fx_source) ?? '';
  const bFxDate = nonEmptyStr(before.fx_rate_date) ?? '';
  const aFxDate = nonEmptyStr(after.fx_rate_date) ?? '';
  if (bRate !== aRate || bFxSrc !== aFxSrc || bFxDate !== aFxDate) {
    if (bRate && !aRate) {
      pushLine(lines, 'fx_rate', 'FX rate', 'FX cleared', true, 40, 'FX cleared');
    } else if (!bRate && aRate) {
      const srcSuffix = aFxSrc ? ` (${aFxSrc})` : '';
      pushLine(lines, 'fx_rate', 'FX rate', `(none) → ${aRate}${srcSuffix}`, true, 40);
    } else if (bRate !== aRate) {
      const srcSuffix = aFxSrc ? ` (${aFxSrc})` : '';
      pushLine(lines, 'fx_rate', 'FX rate', `${bRate} → ${aRate}${srcSuffix}`, true, 40);
    } else if (bFxSrc !== aFxSrc) {
      pushLine(
        lines,
        'fx_rate',
        'FX rate',
        `${aRate} (${formatOrEmpty(bFxSrc, 'none')} → ${formatOrEmpty(aFxSrc, 'none')})`,
        true,
        40,
      );
    } else {
      pushLine(
        lines,
        'fx_rate',
        'FX rate',
        `${aRate} (date ${formatOrEmpty(bFxDate)} → ${formatOrEmpty(aFxDate)})`,
        true,
        40,
      );
    }
  }

  // 4b. Tax (financial: true, priority 42)
  if (hasOwn(before, 'tax_minor') || hasOwn(after, 'tax_minor')) {
    const bTax = finiteNumber(before.tax_minor) ?? 0;
    const aTax = finiteNumber(after.tax_minor) ?? 0;
    if (bTax !== aTax || (currencyChanged && (bTax !== 0 || aTax !== 0))) {
      pushLine(
        lines,
        'tax',
        'Tax',
        `${formatMinor(bTax, beforeCurrency)} → ${formatMinor(aTax, afterCurrency)}`,
        true,
        42,
      );
    }
  }

  // 4c. Tip (financial: true, priority 44)
  if (hasOwn(before, 'tip_minor') || hasOwn(after, 'tip_minor')) {
    const bTip = finiteNumber(before.tip_minor) ?? 0;
    const aTip = finiteNumber(after.tip_minor) ?? 0;
    if (bTip !== aTip || (currencyChanged && (bTip !== 0 || aTip !== 0))) {
      pushLine(
        lines,
        'tip',
        'Tip',
        `${formatMinor(bTip, beforeCurrency)} → ${formatMinor(aTip, afterCurrency)}`,
        true,
        44,
      );
    }
  }

  // 4d. Line items (financial: true, priority 46)
  if (hasOwn(before, 'items') || hasOwn(after, 'items')) {
    const bItems = normalizeAuditItemList(before.items);
    const aItems = normalizeAuditItemList(after.items);
    const itemParts = buildItemDiffParts(
      bItems,
      aItems,
      beforeCurrency,
      afterCurrency,
      currencyChanged,
      members,
    );
    if (itemParts.length > 0) {
      const displayParts =
        itemParts.length > MAX_DISPLAYED_ITEM_DIFF_PARTS
          ? [
              ...itemParts.slice(0, MAX_DISPLAYED_ITEM_DIFF_PARTS),
              `+${itemParts.length - MAX_DISPLAYED_ITEM_DIFF_PARTS} more`,
            ]
          : itemParts;
      pushLine(lines, 'items', 'Line items', displayParts.join(', '), true, 46);
    }
  }

  // 5. Payee (priority 50)
  const bPayee = nonEmptyStr(before.payee) ?? '';
  const aPayee = nonEmptyStr(after.payee) ?? '';
  if (bPayee !== aPayee) {
    pushLine(
      lines,
      'payee',
      'Payee',
      `${formatOrEmpty(bPayee)} → ${formatOrEmpty(aPayee)}`,
      false,
      50,
    );
  }

  // 6. Description (priority 60)
  const bDesc = nonEmptyStr(before.description) ?? '';
  const aDesc = nonEmptyStr(after.description) ?? '';
  if (bDesc !== aDesc) {
    pushLine(
      lines,
      'description',
      'Description',
      `${formatOrEmpty(bDesc)} → ${formatOrEmpty(aDesc)}`,
      false,
      60,
    );
  }

  // 7. Date (priority 70)
  const bDate = nonEmptyStr(before.expense_date) ?? '';
  const aDate = nonEmptyStr(after.expense_date) ?? '';
  if (bDate !== aDate) {
    pushLine(lines, 'date', 'Date', `${formatOrEmpty(bDate)} → ${formatOrEmpty(aDate)}`, false, 70);
  }

  // 8. Category (priority 80)
  const bCat = nonEmptyStr(before.category) ?? '';
  const aCat = nonEmptyStr(after.category) ?? '';
  if (bCat !== aCat) {
    pushLine(
      lines,
      'category',
      'Category',
      `${formatOrEmpty(bCat)} → ${formatOrEmpty(aCat)}`,
      false,
      80,
    );
  }

  // 9. Tags (priority 90)
  const bTags = normalizeTagList(before.tags);
  const aTags = normalizeTagList(after.tags);
  const bTagSet = new Set(bTags);
  const aTagSet = new Set(aTags);
  const tagParts = [
    ...aTags.filter((t) => !bTagSet.has(t)).map((t) => `+${t}`),
    ...bTags.filter((t) => !aTagSet.has(t)).map((t) => `-${t}`),
  ];
  if (tagParts.length > 0) {
    pushLine(lines, 'tags', 'Tags', tagParts.join(', '), false, 90);
  }

  // 10. Metadata (priority 100)
  const bMeta = readStringMap(before.metadata);
  const aMeta = readStringMap(after.metadata);
  const metaKeys = Array.from(new Set([...Object.keys(bMeta), ...Object.keys(aMeta)])).sort(
    (x, y) => x.localeCompare(y),
  );
  const metaParts: string[] = [];
  for (const key of metaKeys) {
    const inBefore = Object.prototype.hasOwnProperty.call(bMeta, key);
    const inAfter = Object.prototype.hasOwnProperty.call(aMeta, key);
    if (!inBefore && inAfter) {
      metaParts.push(`+${key}=${aMeta[key]}`);
    } else if (inBefore && !inAfter) {
      metaParts.push(`-${key}`);
    } else if (bMeta[key] !== aMeta[key]) {
      metaParts.push(`${key}: ${bMeta[key]} → ${aMeta[key]}`);
    }
  }
  if (metaParts.length > 0) {
    pushLine(lines, 'metadata', 'Metadata', metaParts.join(', '), false, 100);
  }

  // 11. Receipt (priority 110)
  const bReceiptUri = nonEmptyStr(before.receipt_uri);
  const aReceiptUri = nonEmptyStr(after.receipt_uri);
  const bHasReceipt = Boolean(bReceiptUri || before.has_receipt === true);
  const aHasReceipt = Boolean(aReceiptUri || after.has_receipt === true);
  if (!bHasReceipt && aHasReceipt) {
    pushLine(lines, 'receipt', 'Receipt', 'attached', false, 110);
  } else if (bHasReceipt && !aHasReceipt) {
    pushLine(lines, 'receipt', 'Receipt', 'removed', false, 110);
  } else if (bReceiptUri && aReceiptUri && bReceiptUri !== aReceiptUri) {
    pushLine(lines, 'receipt', 'Receipt', 'replaced', false, 110);
  }

  // 12. Icon (priority 120)
  const bIcon = nonEmptyStr(before.icon) ?? '';
  const aIcon = nonEmptyStr(after.icon) ?? '';
  if (bIcon !== aIcon) {
    pushLine(
      lines,
      'icon',
      'Icon',
      `${formatOrEmpty(bIcon, '(none)')} → ${formatOrEmpty(aIcon, '(none)')}`,
      false,
      120,
    );
  }

  lines.sort((x, y) => x.priority - y.priority);
  return lines;
}

/**
 * Splits priority-sorted diff lines for the Activity Log so the first
 * `max(3, financialCount)` lines remain visible (never collapsing financial
 * impact lines) and any remaining non-financial lines collapse behind a toggle.
 */
export function partitionExpenseDiffLines(lines: ExpenseDiffLine[]): ExpenseDiffPartition {
  const financialCount = lines.filter((line) => line.financial).length;
  const visibleCount = Math.max(3, financialCount);
  return {
    visible: lines.slice(0, visibleCount),
    hidden: lines.slice(visibleCount),
    visibleCount,
  };
}
