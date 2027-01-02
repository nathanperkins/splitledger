/**
 * Exact integer minor-unit money helpers (zero IEEE-754 float drift).
 */

export const SUPPORTED_CURRENCIES = ['USD', 'JPY'] as const;
export type SupportedCurrency = (typeof SUPPORTED_CURRENCIES)[number];

export function isSupportedCurrency(currency?: string | null): currency is SupportedCurrency {
  if (typeof currency !== 'string') {
    return false;
  }
  const code = currency.trim().toUpperCase();
  return code === 'USD' || code === 'JPY';
}

export function normalizeCurrency(currency?: string | null): SupportedCurrency {
  const code = (currency ?? 'USD').trim().toUpperCase();
  return code === 'JPY' ? 'JPY' : 'USD';
}

export function currencyLabel(currency?: string | null): string {
  const code = normalizeCurrency(currency);
  return code === 'JPY' ? 'JPY (¥)' : 'USD ($)';
}

export function currencyInputPlaceholder(currency?: string | null): string {
  return currencyExponent(currency ?? 'USD') === 0 ? '0' : '0.00';
}

export function currencyInputMode(currency?: string | null): 'numeric' | 'decimal' {
  return currencyExponent(currency ?? 'USD') === 0 ? 'numeric' : 'decimal';
}

export function currencyExponent(currency?: string): number {
  switch ((currency ?? 'USD').trim().toUpperCase()) {
    case 'JPY':
    case 'KRW':
      return 0;
    case 'KWD':
    case 'BHD':
    case 'OMR':
      return 3;
    case 'USD':
    case 'EUR':
    case 'GBP':
    case 'CAD':
    case 'AUD':
    default:
      return 2;
  }
}

export function currencySymbol(currency?: string): string {
  switch ((currency ?? 'USD').trim().toUpperCase()) {
    case 'JPY':
      return '¥';
    case 'USD':
    default:
      return '$';
  }
}

const US_INTEGER_FORMAT = new Intl.NumberFormat('en-US');

export function formatMinor(minor: number, currency = 'USD'): string {
  const trunc = Math.trunc(minor);
  const neg = trunc < 0;
  const abs = Math.abs(trunc);
  const exp = currencyExponent(currency);
  const symbol = currencySymbol(currency);
  if (exp === 0) {
    return `${neg ? '-' : ''}${symbol}${US_INTEGER_FORMAT.format(abs)}`;
  }
  const scale = 10 ** exp;
  const whole = Math.floor(abs / scale);
  const rem = abs % scale;
  return `${neg ? '-' : ''}${symbol}${US_INTEGER_FORMAT.format(whole)}.${String(rem).padStart(exp, '0')}`;
}

export function formatSignedMinor(minor: number, currency = 'USD'): string {
  if (Math.trunc(minor) > 0) {
    return `+${formatMinor(minor, currency)}`;
  }
  return formatMinor(minor, currency);
}

export function minorToInputValue(minor: number, currency = 'USD'): string {
  const trunc = Math.trunc(minor);
  const neg = trunc < 0;
  const abs = Math.abs(trunc);
  const exp = currencyExponent(currency);
  if (exp === 0) {
    return `${neg ? '-' : ''}${abs}`;
  }
  const scale = 10 ** exp;
  const whole = Math.floor(abs / scale);
  const rem = abs % scale;
  return `${neg ? '-' : ''}${whole}.${String(rem).padStart(exp, '0')}`;
}

const STRICT_POSITIVE_DECIMAL_RE = /^(?:\d+(?:\.\d+)?|\.\d+)$/;
const MAX_DECIMAL_RATE_LEN = 64;

function parsePositiveDecimalRational(raw: string): { num: bigint; denom: bigint } | null {
  const trimmed = raw.trim();
  if (!trimmed || trimmed.length > MAX_DECIMAL_RATE_LEN) {
    return null;
  }
  if (!STRICT_POSITIVE_DECIMAL_RE.test(trimmed)) {
    return null;
  }
  const dotIdx = trimmed.indexOf('.');
  let digits: string;
  let fracLen: number;
  if (dotIdx === -1) {
    digits = trimmed;
    fracLen = 0;
  } else {
    const intPart = trimmed.slice(0, dotIdx) || '0';
    const fracPart = trimmed.slice(dotIdx + 1);
    digits = `${intPart}${fracPart}`;
    fracLen = fracPart.length;
  }
  const num = BigInt(digits);
  if (num <= 0n) {
    return null;
  }
  const denom = 10n ** BigInt(fracLen);
  return { num, denom };
}

export function isValidPositiveDecimalRate(raw: string): boolean {
  return parsePositiveDecimalRational(raw) !== null;
}

/**
 * Exact BigInt conversion matching Go's ledger.ConvertMinorWithRate:
 *   converted = srcMinor * rate * 10^(exp(dstCurrency) - exp(srcCurrency))
 * Uses half-up rounding (2 * rem >= denom).
 * Returns null for invalid currencies, invalid rates, overflow, or <= 0 results.
 */
export function convertMinorWithRate(
  srcMinor: number,
  srcCurrency: string,
  dstCurrency: string,
  rateText: string,
): number | null {
  if (!Number.isSafeInteger(srcMinor) || srcMinor < 0) {
    return null;
  }
  const srcNorm = srcCurrency.trim().toUpperCase();
  const dstNorm = dstCurrency.trim().toUpperCase();
  if (!isSupportedCurrency(srcNorm) || !isSupportedCurrency(dstNorm)) {
    return null;
  }

  if (srcNorm === dstNorm) {
    const trimmed = rateText.trim();
    if (trimmed !== '') {
      const rat = parsePositiveDecimalRational(trimmed);
      if (!rat || rat.num !== rat.denom) {
        return null;
      }
    }
    return srcMinor > 0 ? srcMinor : null;
  }

  const rat = parsePositiveDecimalRational(rateText);
  if (!rat || srcMinor === 0) {
    return null;
  }

  const expDiff = currencyExponent(dstNorm) - currencyExponent(srcNorm);
  let num = BigInt(srcMinor) * rat.num;
  let denom = rat.denom;
  if (expDiff > 0) {
    num *= 10n ** BigInt(expDiff);
  } else if (expDiff < 0) {
    denom *= 10n ** BigInt(-expDiff);
  }

  let quot = num / denom;
  const rem = num % denom;
  if (2n * rem >= denom) {
    quot += 1n;
  }
  if (quot <= 0n || quot > BigInt(Number.MAX_SAFE_INTEGER)) {
    return null;
  }
  return Number(quot);
}

/**
 * Formats a foreign-currency badge such as "¥5,000 ($32.45)" or "$10.00 (¥1,543)".
 * Returns null when the record is not cross-currency.
 */
export function formatForeignBadge(
  originalMinor?: number | null,
  originalCurrency?: string | null,
  canonicalMinor?: number | null,
  canonicalCurrency?: string | null,
): string | null {
  if (
    originalMinor == null ||
    canonicalMinor == null ||
    !originalCurrency ||
    !canonicalCurrency ||
    originalMinor <= 0
  ) {
    return null;
  }
  const origNorm = originalCurrency.trim().toUpperCase();
  const canonNorm = canonicalCurrency.trim().toUpperCase();
  if (!origNorm || !canonNorm || origNorm === canonNorm) {
    return null;
  }
  return `${formatMinor(originalMinor, origNorm)} (${formatMinor(canonicalMinor, canonNorm)})`;
}

export function formatFxSourceLabel(source?: string | null): string {
  switch ((source ?? '').trim().toLowerCase()) {
    case 'manual':
      return 'Manual';
    case 'frankfurter_v2':
      return 'Frankfurter';
    case 'identity':
      return 'Same currency';
    default:
      return source?.trim() || 'FX';
  }
}

export function formatFxRateSummary(
  originalCurrency?: string | null,
  canonicalCurrency?: string | null,
  rate?: string | null,
  rateDate?: string | null,
  source?: string | null,
): string | null {
  if (!originalCurrency || !canonicalCurrency || !rate) {
    return null;
  }
  const origNorm = originalCurrency.trim().toUpperCase();
  const canonNorm = canonicalCurrency.trim().toUpperCase();
  if (!origNorm || !canonNorm || origNorm === canonNorm) {
    return null;
  }
  const parts = [`1 ${origNorm} = ${rate} ${canonNorm}`];
  if (rateDate) {
    parts.push(rateDate);
  }
  if (source) {
    parts.push(`(${formatFxSourceLabel(source)})`);
  }
  return parts.join(' · ');
}

/**
 * Parses a decimal currency string strictly into integer minor units without
 * floating-point rounding drift.
 *
 * For USD (default), accepts formats like "12", "12.", ".50", "12.5", "1,234.56", "$12.34".
 * For JPY, strips optional leading "¥" / "￥" / "JPY" and commas, rejects fractional digits, and scales by 1.
 * For other exponents (e.g. 3-decimal currencies), validates up to exp fractional digits and scales by 10^exp.
 * Returns null if invalid or negative.
 */
export function parseDecimalToMinor(raw: string, currency = 'USD'): number | null {
  const trimmed = raw.trim();
  if (!trimmed) {
    return null;
  }
  const code = (currency ?? 'USD').trim().toUpperCase();
  const exp = currencyExponent(code);
  if (exp === 0) {
    const prefixRe =
      code === 'JPY'
        ? /^(?:[¥￥]\s*|JPY\s*)?(\d{1,3}(?:,\d{3})+|\d+)$/i
        : /^(\d{1,3}(?:,\d{3})+|\d+)$/;
    const match = prefixRe.exec(trimmed);
    if (!match?.[1]) {
      return null;
    }
    const total = Number.parseInt(match[1].replace(/,/g, ''), 10);
    if (!Number.isSafeInteger(total) || total < 0) {
      return null;
    }
    return total;
  }
  const fracPattern = new RegExp(
    `^\\$?(?:(\\d{1,3}(?:,\\d{3})+|\\d+)(?:\\.(\\d{0,${exp}}))?|\\.(\\d{1,${exp}}))$`,
  );
  const match = fracPattern.exec(trimmed);
  if (!match) {
    return null;
  }
  const wholeStr = match[1] ? match[1].replace(/,/g, '') : '0';
  const fracRaw = match[2] ?? match[3] ?? '';
  const whole = Number.parseInt(wholeStr, 10);
  const scale = 10 ** exp;
  const fracPart = fracRaw.length === 0 ? 0 : Number.parseInt(fracRaw.padEnd(exp, '0'), 10);
  const total = whole * scale + fracPart;
  if (!Number.isSafeInteger(total) || total < 0) {
    return null;
  }
  return total;
}

/**
 * Parses a signed decimal currency string into integer minor units (accepting an optional
 * leading "-" such as "-10.00", "-$10.00", "-¥500"). Normalizes "-0" / "-0.00" to 0.
 * Returns null if malformed or out of safe integer bounds.
 */
export function parseSignedDecimalToMinor(raw: string, currency = 'USD'): number | null {
  const trimmed = raw.trim();
  if (!trimmed) {
    return null;
  }
  if (!trimmed.startsWith('-')) {
    return parseDecimalToMinor(trimmed, currency);
  }
  const rest = trimmed.slice(1).trim();
  if (!rest) {
    return null;
  }
  const mag = parseDecimalToMinor(rest, currency);
  if (mag === null) {
    return null;
  }
  return mag === 0 ? 0 : -mag;
}

/**
 * Deterministic largest-remainder cent allocation matching the Go ledger engine.
 * Tie-breaks remainder cents to sorted user IDs ascending.
 */
export function allocateByWeights(
  totalMinor: number,
  weights: Record<string, number>,
): Record<string, number> {
  const entries = Object.entries(weights)
    .filter(([, w]) => Number.isFinite(w) && w > 0)
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));
  const sum = entries.reduce((acc, [, w]) => acc + w, 0);
  const out: Record<string, number> = {};
  if (entries.length === 0 || sum <= 0 || totalMinor <= 0) {
    for (const [id] of Object.entries(weights)) {
      out[id] = 0;
    }
    return out;
  }

  let allocated = 0;
  const remainders: Array<{ id: string; frac: number }> = [];
  for (const [id, w] of entries) {
    const exact = (totalMinor * w) / sum;
    const floored = Math.floor(exact);
    out[id] = floored;
    allocated += floored;
    remainders.push({ id, frac: exact - floored });
  }
  let left = totalMinor - allocated;
  remainders.sort((a, b) => {
    if (Math.abs(b.frac - a.frac) > 1e-12) {
      return b.frac - a.frac;
    }
    return a.id < b.id ? -1 : a.id > b.id ? 1 : 0;
  });
  for (let i = 0; i < remainders.length && left > 0; i += 1) {
    const rem = remainders[i];
    if (!rem) {
      break;
    }
    out[rem.id] = (out[rem.id] ?? 0) + 1;
    left -= 1;
  }
  for (const [id] of Object.entries(weights)) {
    if (!(id in out)) {
      out[id] = 0;
    }
  }
  return out;
}

export function formatNum(n: number): string {
  return Number.isInteger(n) ? String(n) : String(Number(n.toFixed(2)));
}

/**
 * Parses a non-negative decimal string strictly into a scaled BigInt
 * (e.g., "19.95" with scaleDecimals=6 -> 19950000n) without IEEE-754 float drift.
 * Returns null if empty, negative, malformed, or has more than scaleDecimals fractional digits.
 */
export function parseScaledDecimalBigInt(raw: string, scaleDecimals = 6): bigint | null {
  const trimmed = raw.trim();
  if (!trimmed) {
    return null;
  }
  const match = /^(?:(\d+)(?:\.(\d*))?|\.(\d+))$/.exec(trimmed);
  if (!match) {
    return null;
  }
  const intPart = match[1] ?? '0';
  const fracPart = match[2] ?? match[3] ?? '';
  if (fracPart.length > scaleDecimals) {
    return null;
  }
  const paddedFrac = fracPart.padEnd(scaleDecimals, '0');
  return BigInt(intPart) * 10n ** BigInt(scaleDecimals) + BigInt(paddedFrac || '0');
}

/**
 * Formats a non-negative scaled BigInt back to a trimmed decimal string
 * (e.g., 80050000n with scaleDecimals=6 -> "80.05").
 */
export function formatScaledDecimalBigInt(value: bigint, scaleDecimals = 6): string {
  const safe = value < 0n ? 0n : value;
  const scale = 10n ** BigInt(scaleDecimals);
  const intPart = safe / scale;
  const fracPart = (safe % scale).toString().padStart(scaleDecimals, '0').replace(/0+$/, '');
  return fracPart ? `${intPart.toString()}.${fracPart}` : intPart.toString();
}

/**
 * Exact BigInt proportional allocation matching Go's ledger.AllocateExactWeights:
 * leftover cents go to the largest exact remainders, tie-breaking by userID ascending.
 */
export function allocateExactBigInt(
  totalMinor: bigint,
  weights: Record<string, bigint>,
): Record<string, bigint> {
  const keys = Object.keys(weights).sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  const out: Record<string, bigint> = {};
  if (keys.length === 0 || totalMinor <= 0n) {
    for (const k of keys) {
      out[k] = 0n;
    }
    return out;
  }

  let sumW = 0n;
  for (const k of keys) {
    const w = weights[k] ?? 0n;
    if (w > 0n) {
      sumW += w;
    }
  }
  if (sumW <= 0n) {
    for (const k of keys) {
      out[k] = 0n;
    }
    return out;
  }

  let assigned = 0n;
  const remainders: Array<{ id: string; rem: bigint }> = [];
  for (const k of keys) {
    const w = weights[k] ?? 0n;
    const safeW = w > 0n ? w : 0n;
    const num = totalMinor * safeW;
    const floor = num / sumW;
    const rem = num % sumW;
    out[k] = floor;
    assigned += floor;
    remainders.push({ id: k, rem });
  }

  remainders.sort((a, b) => {
    if (b.rem !== a.rem) {
      return b.rem > a.rem ? 1 : -1;
    }
    return a.id < b.id ? -1 : a.id > b.id ? 1 : 0;
  });

  const leftover = totalMinor - assigned;
  for (let i = 0n; i < leftover; i += 1n) {
    const entry = remainders[Number(i)];
    if (entry) {
      out[entry.id] = (out[entry.id] ?? 0n) + 1n;
    }
  }
  return out;
}

/**
 * Exact signed BigInt proportional allocation matching Go's ledger.AllocateSignedExactWeights:
 * for negative totals, returns the exact negation of allocateExactBigInt(-totalMinor, weights).
 */
export function allocateSignedExactBigInt(
  totalMinor: bigint,
  weights: Record<string, bigint>,
): Record<string, bigint> {
  if (totalMinor >= 0n) {
    return allocateExactBigInt(totalMinor, weights);
  }
  const pos = allocateExactBigInt(-totalMinor, weights);
  const neg: Record<string, bigint> = {};
  for (const [k, v] of Object.entries(pos)) {
    neg[k] = v === 0n ? 0n : -v;
  }
  return neg;
}

export interface ItemizedAllocationMember {
  subtotalMinor: number;
  taxMinor: number;
  tipMinor: number;
  propMinor: number;
  totalMinor: number;
}

export interface ItemizedAllocationResult {
  subtotalSumMinor: number;
  propNetMinor: number;
  grandTotalMinor: number;
  byUser: Record<string, ItemizedAllocationMember>;
}

/**
 * Computes itemized line-item splits plus single-pass netted signed proportional allocation
 * (tax + tip + proportional line items) strictly in BigInt integer cents so previews
 * match the Go backend to the penny.
 */
export function computeItemizedAllocationBigInt(
  memberIds: string[],
  items: Array<{
    amountMinor: number;
    assignedUserIds: string[];
    allocationMode?: 'assigned' | 'proportional';
    category?: string;
  }>,
  taxMinor: number,
  tipMinor: number,
): ItemizedAllocationResult {
  const memberSet = new Set(memberIds);
  if (!Number.isSafeInteger(taxMinor) || taxMinor < 0) {
    throw new Error('Tax cents must be a non-negative safe integer.');
  }
  if (!Number.isSafeInteger(tipMinor) || tipMinor < 0) {
    throw new Error('Tip cents must be a non-negative safe integer.');
  }

  const subtotals: Record<string, bigint> = {};
  for (const id of memberIds) {
    subtotals[id] = 0n;
  }
  const allAssigned = new Set<string>();
  let subtotalSum = 0n;
  let propItemsSum = 0n;
  let hasProportional = false;

  for (const item of items) {
    if (!Number.isSafeInteger(item.amountMinor)) {
      throw new Error('Item amount cents must be a safe integer.');
    }
    const mode = item.allocationMode ?? 'assigned';
    if (mode !== 'assigned' && mode !== 'proportional') {
      throw new Error(`Invalid item allocation mode "${mode}".`);
    }
    if (mode === 'proportional') {
      if (item.assignedUserIds.length > 0) {
        throw new Error('Proportional items cannot be assigned to specific members.');
      }
      if (item.amountMinor < 0 && (item.category ?? '').trim() !== '') {
        throw new Error('Negative proportional items cannot have an explicit category.');
      }
      hasProportional = true;
      propItemsSum += BigInt(item.amountMinor);
      continue;
    }
    if (item.amountMinor < 0) {
      throw new Error('Item amount cents must be a non-negative safe integer.');
    }
    const uniqueAssignees = Array.from(new Set(item.assignedUserIds));
    if (uniqueAssignees.length === 0) {
      throw new Error('Every line item must be assigned to at least one member.');
    }
    const lineBig = BigInt(item.amountMinor);
    const itemWeights: Record<string, bigint> = {};
    for (const uid of uniqueAssignees) {
      if (!memberSet.has(uid)) {
        throw new Error(`Unknown group member "${uid}" in item assignment.`);
      }
      itemWeights[uid] = 1n;
      allAssigned.add(uid);
    }
    const itemAlloc = allocateExactBigInt(lineBig, itemWeights);
    for (const uid of uniqueAssignees) {
      subtotals[uid] = (subtotals[uid] ?? 0n) + (itemAlloc[uid] ?? 0n);
    }
    subtotalSum += lineBig;
  }

  if (hasProportional && subtotalSum <= 0n) {
    throw new Error('Proportional items require assigned items with a positive subtotal.');
  }

  const taxBig = BigInt(taxMinor);
  const tipBig = BigInt(tipMinor);
  const propNetBig = taxBig + tipBig + propItemsSum;
  const grandTotalBig = subtotalSum + propNetBig;
  if (grandTotalBig <= 0n) {
    throw new Error('Itemized grand total must be positive.');
  }
  const propWeights: Record<string, bigint> =
    subtotalSum === 0n
      ? Object.fromEntries(Array.from(allAssigned).map((uid) => [uid, 1n]))
      : subtotals;

  const propAlloc = allocateSignedExactBigInt(propNetBig, propWeights);
  const onlyTax = propItemsSum === 0n && tipBig === 0n;
  const onlyTip = propItemsSum === 0n && taxBig === 0n;

  const byUser: Record<string, ItemizedAllocationMember> = {};
  for (const id of memberIds) {
    const sub = subtotals[id] ?? 0n;
    const prop = propAlloc[id] ?? 0n;
    const total = sub + prop;
    if (total < 0n) {
      throw new Error(`Proportional discounts push member "${id}" share negative.`);
    }
    byUser[id] = {
      subtotalMinor: Number(sub),
      taxMinor: onlyTax ? Number(prop) : 0,
      tipMinor: onlyTip ? Number(prop) : 0,
      propMinor: Number(prop),
      totalMinor: Number(total),
    };
  }

  return {
    subtotalSumMinor: Number(subtotalSum),
    propNetMinor: Number(propNetBig),
    grandTotalMinor: Number(grandTotalBig),
    byUser,
  };
}

const VALID_ATTACHMENT_ID_RE = /^[A-Za-z0-9_-]{1,128}\.[A-Za-z0-9]{1,8}$/;

/**
 * Validates a local://<id> receipt URI and returns its authenticated attachment URL,
 * or null if missing or malformed.
 */
export function receiptPreviewUrl(uri: string | null | undefined): string | null {
  if (typeof uri !== 'string' || !uri.startsWith('local://')) {
    return null;
  }
  const id = uri.slice('local://'.length);
  if (!VALID_ATTACHMENT_ID_RE.test(id)) {
    return null;
  }
  return `/api/attachments/${encodeURIComponent(id)}`;
}
