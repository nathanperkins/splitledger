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
  return Object.prototype.hasOwnProperty.call(rec, id) ? rec[id] : id;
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

/**
 * Derives compact, priority-sorted field-level edit diffs dynamically from an
 * expense activity/history entry's `before_json` and `after_json` payloads.
 *
 * Priority order:
 *   Financial (never collapsed): Amount, Payer, Splits, Split mode, FX rate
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
    pushLine(
      lines,
      'date',
      'Date',
      `${formatOrEmpty(bDate)} → ${formatOrEmpty(aDate)}`,
      false,
      70,
    );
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
  const metaKeys = Array.from(new Set([...Object.keys(bMeta), ...Object.keys(aMeta)])).sort((x, y) =>
    x.localeCompare(y),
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
