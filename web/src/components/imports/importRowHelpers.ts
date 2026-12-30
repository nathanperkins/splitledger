import {
  type GroupMemberDTO,
  type ImportDraftDTO,
  type ImportDraftRowDTO,
  type ImportDraftSource,
  type ImportParserMode,
  type ImportRowSplitMode,
  type ImportSplitConfig,
  type LedgerResponse,
  type UpdateImportDraftRowInput,
} from '../../api/client';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import {
  allocateByWeights,
  allocateExactBigInt,
  currencyExponent,
  formatMinor,
  formatNum,
  formatScaledDecimalBigInt,
  minorToInputValue,
  normalizeCurrency,
  parseDecimalToMinor,
  parseScaledDecimalBigInt,
} from '../../lib/money';
import {
  compileMetadataDraft,
  createMetadataPairsFromRecord,
  type MetadataPairRow,
} from '../expenses/MetadataPairsEditor';

export const MAX_IMPORT_UPLOAD_BYTES = 10 * 1024 * 1024; // 10 MiB (CSV/PDF)
export const MAX_SPLITWISE_UPLOAD_BYTES = 20 * 1024 * 1024; // 20 MiB (Splitwise JSON)
export const COMPACT_AUTO_THRESHOLD = 25;
export const ROWS_PER_PAGE = 50;
export const WEIGHT_SCALE_DECIMALS = 6;
export const ONE_HUNDRED_PERCENT_SCALED = 100_000_000n;
export const PERCENT_TOLERANCE_SCALED = 50_000n; // ±0.05% matching Go ledger engine

export type DraftFilterMode = 'all' | 'expenses' | 'settlements' | 'duplicates';
export type SettlementMethod = 'venmo' | 'zelle' | 'cash' | 'bank';

export const SETTLEMENT_METHOD_LABELS: Record<string, string> = {
  venmo: 'Venmo',
  zelle: 'Zelle',
  cash: 'Cash',
  bank: 'Bank',
};

export function isJSONFilename(name: string): boolean {
  return name.trim().toLowerCase().endsWith('.json');
}

export interface ParentExpenseOption {
  id: string;
  description: string;
  expenseDate: string;
  amountMinor: number;
  settled: boolean;
}

export interface RowFormState {
  selected: boolean;
  payee: string;
  description: string;
  rowDate: string;
  amountDollars: string;
  category: string;
  tagsText: string;
  metadataPairs: MetadataPairRow[];
  paidByUserId: string;
  isRefund: boolean;
  isSettlement: boolean;
  settlementToUserId: string;
  settlementMethod: SettlementMethod;
  note: string;
  replaceExisting: boolean;
  replaceExpenseId: string;
  suggestedParentExpenseId: string;
  splitMode: ImportRowSplitMode;
  participants: string[];
  percents: Record<string, string>;
  exacts: Record<string, string>;
  shares: Record<string, string>;
}

export interface CommitSuccessSummary {
  expenses: number;
  replaced: number;
  refunds: number;
  settlements: number;
  cleared: boolean;
}

export interface DiscardDraftTarget {
  id: string;
  label: string;
}

export interface DiscardRowTarget {
  draftId: string;
  rowId: string;
  label: string;
}

export interface DraftStats {
  total: number;
  selectedExpenses: number;
  selectedReplacements: number;
  selectedRefunds: number;
  selectedSettlements: number;
  selectedTotal: number;
  selectedStubIds: Set<string>;
  replacementTargets: Array<{ rowTitle: string; targetTitle: string }>;
  expensesTotal: number;
  refundsTotal: number;
  settlementsTotal: number;
  duplicates: number;
  committed: number;
  dirtyCount: number;
}

export const SOURCE_LABELS: Record<ImportDraftSource, string> = {
  usaa: 'USAA',
  citi: 'CITI',
  usbank: 'US BANK',
  bilt: 'BILT',
  splitwise: 'SPLITWISE',
  generic: 'GENERIC',
  pdf: 'PDF',
};

export const SPLIT_MODE_LABELS: Record<ImportRowSplitMode, string> = {
  default: 'Group default',
  equal: 'Equal',
  percent: 'Percent (%)',
  exact: 'Exact ($)',
  shares: 'Shares',
  personal: 'Personal',
};

export function parserModeBadgeClass(mode: ImportParserMode): string {
  if (mode === 'mock_pdf') {
    return 'badge badge-warn';
  }
  if (mode === 'gemini_pdf') {
    return 'badge badge-accent';
  }
  return 'badge badge-ok';
}

export function normalizeTagsText(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(',')) {
    const clean = part.trim().replace(/^#+/, '').toLowerCase();
    if (clean && !seen.has(clean)) {
      seen.add(clean);
      out.push(clean);
    }
  }
  return out;
}

export function hasTooManyDecimals(raw: string, currency = 'USD'): boolean {
  const maxDecimals = currencyExponent(currency);
  const cleaned = raw.trim().replace(/^[¥￥$]\s*/, '');
  const dot = cleaned.indexOf('.');
  return dot >= 0 && cleaned.slice(dot + 1).length > maxDecimals;
}

export function buildParentExpenseOptions(res: LedgerResponse): ParentExpenseOption[] {
  const byId = new Map<string, ParentExpenseOption>();
  for (const e of res.open_expenses) {
    byId.set(e.id, {
      id: e.id,
      description: formatExpenseTitle(e.payee, e.description),
      expenseDate: e.expense_date,
      amountMinor: e.amount_minor,
      settled: false,
    });
  }
  for (const s of res.settled_items) {
    if (s.removed_above_line || byId.has(s.expense_id)) {
      continue;
    }
    byId.set(s.expense_id, {
      id: s.expense_id,
      description: formatExpenseTitle(s.payee, s.description),
      expenseDate: s.expense_date,
      amountMinor: s.adjusted_total_minor > 0 ? s.adjusted_total_minor : s.total_minor,
      settled: true,
    });
  }
  return Array.from(byId.values()).sort((a, b) => b.expenseDate.localeCompare(a.expenseDate));
}

export function computeDraftMembers(
  groupMembers: GroupMemberDTO[],
  pendingStubs?: ImportDraftDTO['pending_stubs'],
): GroupMemberDTO[] {
  const existingIds = new Set(groupMembers.map((m) => m.id));
  const extras: GroupMemberDTO[] = (pendingStubs ?? [])
    .filter((s) => !existingIds.has(s.id))
    .map((s) => ({
      id: s.id,
      email: s.email,
      name: s.name,
      avatar_url: s.avatar_url,
      avatar_emoji: s.avatar_emoji,
      avatar_color: s.avatar_color,
      avatar_photo_url: s.avatar_photo_url,
      venmo_handle: s.venmo_handle,
      is_stub: true,
      role: 'member',
      joined_at: s.created_at,
    }));
  return extras.length > 0 ? [...groupMembers, ...extras] : groupMembers;
}

export function buildRowFormState(
  row: ImportDraftRowDTO,
  members: GroupMemberDTO[],
  fallbackCurrency?: string,
): RowFormState {
  const rowCur = normalizeCurrency(row.currency || fallbackCurrency);
  const zeroInput = minorToInputValue(0, rowCur);
  const memberIds = members.map((m) => m.id);
  const cfg = row.split_config ?? {};
  const equalPct = memberIds.length > 0 ? 100 / memberIds.length : 0;
  const eqAlloc = allocateByWeights(
    row.amount_minor,
    Object.fromEntries(memberIds.map((id) => [id, 1])),
  );

  const hasConfiguredParticipants = Boolean(cfg.participants && cfg.participants.length > 0);
  const participants = hasConfiguredParticipants
    ? cfg.participants!.filter((id) => memberIds.includes(id))
    : memberIds.slice();

  const hasConfiguredPercents = Boolean(cfg.percents && Object.keys(cfg.percents).length > 0);
  const hasConfiguredExacts = Boolean(cfg.exact_minor && Object.keys(cfg.exact_minor).length > 0);
  const hasConfiguredShares = Boolean(cfg.shares && Object.keys(cfg.shares).length > 0);

  const percents: Record<string, string> = {};
  const exacts: Record<string, string> = {};
  const shares: Record<string, string> = {};

  for (const id of memberIds) {
    const pct = cfg.percents?.[id];
    const exact = cfg.exact_minor?.[id];
    const sh = cfg.shares?.[id];
    percents[id] = hasConfiguredPercents
      ? pct !== undefined
        ? formatNum(pct)
        : '0'
      : formatNum(equalPct);
    exacts[id] = hasConfiguredExacts
      ? exact !== undefined
        ? minorToInputValue(exact, rowCur)
        : zeroInput
      : minorToInputValue(eqAlloc[id] ?? 0, rowCur);
    shares[id] = hasConfiguredShares ? (sh !== undefined ? formatNum(sh) : '0') : '1';
  }

  return {
    selected: row.selected,
    payee: row.payee ?? '',
    description: row.description,
    rowDate: row.row_date,
    amountDollars: minorToInputValue(row.amount_minor, rowCur),
    category: row.category || 'Other',
    tagsText: row.tags.join(', '),
    metadataPairs: createMetadataPairsFromRecord(row.metadata),
    paidByUserId: row.paid_by_user_id,
    isRefund: row.is_refund,
    isSettlement: Boolean(row.is_settlement),
    settlementToUserId: row.settlement_to_user_id ?? '',
    settlementMethod: (row.settlement_method as SettlementMethod) || 'bank',
    note: row.note ?? '',
    replaceExisting: Boolean(row.replace_existing),
    replaceExpenseId: row.replace_expense_id ?? '',
    suggestedParentExpenseId: row.suggested_parent_expense_id ?? '',
    splitMode: row.split_mode,
    participants: participants.length > 0 ? participants : memberIds.slice(),
    percents,
    exacts,
    shares,
  };
}

export function metadataRecordsEqual(
  a: Record<string, string> | undefined,
  b: Record<string, string> | undefined,
): boolean {
  const recA = a ?? {};
  const recB = b ?? {};
  const keysA = Object.keys(recA);
  const keysB = Object.keys(recB);
  if (keysA.length !== keysB.length) {
    return false;
  }
  return keysA.every((k) => k in recB && recA[k] === recB[k]);
}

export function formatMetadataCountLabel(count: number): string {
  return count === 1 ? '1 metadata pair' : `${count} metadata pairs`;
}

function bigIntRecordToNumbers(src: Record<string, bigint>): Record<string, number> {
  const out: Record<string, number> = {};
  for (const [k, v] of Object.entries(src)) {
    out[k] = Number(v);
  }
  return out;
}

export function compileSplitPreview(
  state: RowFormState,
  members: GroupMemberDTO[],
  amountMinor: number | null,
  currency = 'USD',
): {
  splitConfig?: ImportSplitConfig;
  breakdown?: Record<string, number>;
  error?: string;
} {
  if (state.splitMode === 'default' || state.splitMode === 'personal') {
    return {};
  }
  const memberIds = members.map((m) => m.id);
  if (state.splitMode === 'equal') {
    if (state.participants.length === 0) {
      return { error: 'Select at least one participant for equal split.' };
    }
    const weights: Record<string, bigint> = Object.fromEntries(
      state.participants.map((id) => [id, 1n]),
    );
    return {
      splitConfig: { participants: state.participants },
      breakdown:
        amountMinor && amountMinor > 0
          ? bigIntRecordToNumbers(allocateExactBigInt(BigInt(amountMinor), weights))
          : undefined,
    };
  }
  if (state.splitMode === 'percent') {
    const percents: Record<string, number> = {};
    const scaledWeights: Record<string, bigint> = {};
    let scaledSum = 0n;
    for (const id of memberIds) {
      const raw = state.percents[id] ?? '0';
      const scaled = parseScaledDecimalBigInt(raw, WEIGHT_SCALE_DECIMALS);
      if (scaled === null || scaled < 0n) {
        return { error: 'Percentages must be non-negative numbers (up to 6 decimals).' };
      }
      scaledWeights[id] = scaled;
      percents[id] = Number(formatScaledDecimalBigInt(scaled, WEIGHT_SCALE_DECIMALS));
      scaledSum += scaled;
    }
    const diff =
      scaledSum >= ONE_HUNDRED_PERCENT_SCALED
        ? scaledSum - ONE_HUNDRED_PERCENT_SCALED
        : ONE_HUNDRED_PERCENT_SCALED - scaledSum;
    if (diff > PERCENT_TOLERANCE_SCALED) {
      return {
        error: `Percentages sum to ${formatScaledDecimalBigInt(scaledSum, WEIGHT_SCALE_DECIMALS)}% — must equal 100% (±0.05%).`,
      };
    }
    return {
      splitConfig: { percents },
      breakdown:
        amountMinor && amountMinor > 0
          ? bigIntRecordToNumbers(allocateExactBigInt(BigInt(amountMinor), scaledWeights))
          : undefined,
    };
  }
  if (state.splitMode === 'exact') {
    if (amountMinor === null || amountMinor <= 0) {
      return { error: 'Enter a valid amount before setting exact splits.' };
    }
    const exactMinor: Record<string, number> = {};
    let sum = 0;
    for (const id of memberIds) {
      const parsed = parseDecimalToMinor(state.exacts[id] || '0', currency);
      if (parsed === null) {
        return { error: `Exact splits must be valid non-negative ${currency} amounts.` };
      }
      exactMinor[id] = parsed;
      sum += parsed;
    }
    if (sum !== amountMinor) {
      return {
        error: `Exact splits total ${formatMinor(sum, currency)} — must equal ${formatMinor(amountMinor, currency)}.`,
      };
    }
    return {
      splitConfig: { exact_minor: exactMinor },
      breakdown: exactMinor,
    };
  }
  // shares
  const shares: Record<string, number> = {};
  const scaledWeights: Record<string, bigint> = {};
  let scaledSum = 0n;
  for (const id of memberIds) {
    const raw = state.shares[id] ?? '0';
    const scaled = parseScaledDecimalBigInt(raw, WEIGHT_SCALE_DECIMALS);
    if (scaled === null || scaled < 0n) {
      return { error: 'Share weights must be non-negative numbers (up to 6 decimals).' };
    }
    if (scaled > 0n) {
      scaledWeights[id] = scaled;
      shares[id] = Number(formatScaledDecimalBigInt(scaled, WEIGHT_SCALE_DECIMALS));
      scaledSum += scaled;
    }
  }
  if (scaledSum <= 0n) {
    return { error: 'At least one member must have a positive share weight.' };
  }
  return {
    splitConfig: { shares },
    breakdown:
      amountMinor && amountMinor > 0
        ? bigIntRecordToNumbers(allocateExactBigInt(BigInt(amountMinor), scaledWeights))
        : undefined,
  };
}

export function compileRowPatch(
  state: RowFormState,
  serverRow: ImportDraftRowDTO,
  members: GroupMemberDTO[],
  fallbackCurrency?: string,
): { payload?: UpdateImportDraftRowInput; error?: string } {
  const rowCur = normalizeCurrency(serverRow.currency || fallbackCurrency);
  const maxDec = currencyExponent(rowCur);
  const payee = state.payee.trim();
  const description = state.description.trim();
  if (!payee && !description) {
    return { error: 'Enter a payee, a description, or both.' };
  }
  const rowDate = state.rowDate.trim();
  if (!/^\d{4}-\d{2}-\d{2}$/.test(rowDate)) {
    return { error: 'Enter a valid date (YYYY-MM-DD).' };
  }
  if (hasTooManyDecimals(state.amountDollars, rowCur)) {
    return {
      error:
        maxDec === 0
          ? `Amount must be a whole ${rowCur} value (no decimals).`
          : `Amount can have at most ${maxDec} decimal places.`,
    };
  }
  const amountMinor = parseDecimalToMinor(state.amountDollars, rowCur);
  if (amountMinor === null || amountMinor <= 0) {
    return { error: `Enter a positive ${rowCur} amount.` };
  }

  const payload: UpdateImportDraftRowInput = {
    row_date: rowDate,
    payee,
    description,
    amount_minor: amountMinor,
    is_refund: state.isRefund,
    is_settlement: state.isSettlement,
    note: state.note.trim(),
    category: state.category || undefined,
    tags: normalizeTagsText(state.tagsText),
    paid_by_user_id: state.paidByUserId,
    selected: state.selected,
  };

  if (state.isSettlement) {
    if (!state.settlementToUserId) {
      return { error: 'Select a recipient for this settlement.' };
    }
    if (state.settlementToUserId === state.paidByUserId) {
      return { error: 'Sender and recipient must be different members.' };
    }
    payload.is_refund = false;
    payload.settlement_to_user_id = state.settlementToUserId;
    payload.settlement_method = state.settlementMethod || 'bank';
    payload.split_mode = 'default';
    if (serverRow.replace_existing || serverRow.replace_expense_id) {
      payload.replace_existing = false;
      payload.replace_expense_id = '';
    }
  } else if (state.isRefund) {
    // Refund rows ignore custom split overrides and replacement flags so they never block saving.
    payload.split_mode = 'default';
    if (serverRow.replace_existing || serverRow.replace_expense_id) {
      payload.replace_existing = false;
      payload.replace_expense_id = '';
    }
    const trimmedParent = state.suggestedParentExpenseId.trim();
    if (trimmedParent) {
      payload.suggested_parent_expense_id = trimmedParent;
    } else if (serverRow.is_refund && Boolean(serverRow.suggested_parent_expense_id)) {
      // Only send empty string when explicitly clearing an existing saved parent link;
      // toggling false -> true without picking a parent lets the server auto-suggest one.
      payload.suggested_parent_expense_id = '';
    }
  } else {
    const splitCompiled = compileSplitPreview(state, members, amountMinor, rowCur);
    if (splitCompiled.error) {
      return { error: splitCompiled.error };
    }
    const metaCompiled = compileMetadataDraft(state.metadataPairs);
    if (metaCompiled.error) {
      return { error: metaCompiled.error };
    }
    const nextMeta = metaCompiled.metadata ?? {};
    if (!metadataRecordsEqual(nextMeta, serverRow.metadata)) {
      payload.metadata = nextMeta;
    }
    payload.split_mode = state.splitMode;
    if (state.splitMode !== 'default' && splitCompiled.splitConfig) {
      payload.split_config = splitCompiled.splitConfig;
    }
    if (
      state.replaceExisting !== Boolean(serverRow.replace_existing) ||
      state.replaceExpenseId !== (serverRow.replace_expense_id ?? '')
    ) {
      payload.replace_existing = state.replaceExisting;
      payload.replace_expense_id = state.replaceExisting
        ? state.replaceExpenseId || serverRow.duplicate_of_expense_id || ''
        : '';
    }
  }
  return { payload };
}

export function isRowDirty(
  server: ImportDraftRowDTO,
  local: RowFormState | undefined,
  members: GroupMemberDTO[],
  fallbackCurrency?: string,
): boolean {
  if (!local || server.committed_at) {
    return false;
  }
  const baseline = buildRowFormState(server, members, fallbackCurrency);
  if (
    local.payee !== baseline.payee ||
    local.description !== baseline.description ||
    local.rowDate !== baseline.rowDate ||
    local.amountDollars !== baseline.amountDollars ||
    local.category !== baseline.category ||
    local.paidByUserId !== baseline.paidByUserId ||
    local.isRefund !== baseline.isRefund ||
    local.isSettlement !== baseline.isSettlement ||
    local.settlementToUserId !== baseline.settlementToUserId ||
    local.settlementMethod !== baseline.settlementMethod ||
    local.note !== baseline.note ||
    local.replaceExisting !== baseline.replaceExisting ||
    local.replaceExpenseId !== baseline.replaceExpenseId ||
    local.suggestedParentExpenseId !== baseline.suggestedParentExpenseId ||
    local.splitMode !== baseline.splitMode
  ) {
    return true;
  }
  const localTags = normalizeTagsText(local.tagsText).join(',');
  const baseTags = normalizeTagsText(baseline.tagsText).join(',');
  if (localTags !== baseTags) {
    return true;
  }
  if (local.isRefund || local.isSettlement) {
    return false;
  }
  const metaCompiled = compileMetadataDraft(local.metadataPairs);
  if (metaCompiled.error || !metadataRecordsEqual(metaCompiled.metadata, server.metadata)) {
    return true;
  }
  if (local.splitMode === 'equal') {
    const a = [...local.participants].sort().join(',');
    const b = [...baseline.participants].sort().join(',');
    return a !== b;
  }
  if (local.splitMode === 'percent') {
    return members.some((m) => local.percents[m.id] !== baseline.percents[m.id]);
  }
  if (local.splitMode === 'exact') {
    return members.some((m) => local.exacts[m.id] !== baseline.exacts[m.id]);
  }
  if (local.splitMode === 'shares') {
    return members.some((m) => local.shares[m.id] !== baseline.shares[m.id]);
  }
  return false;
}
