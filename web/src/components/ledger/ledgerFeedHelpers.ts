import type {
  AdjustmentDTO,
  GroupMemberDTO,
  LedgerResponse,
  OpenExpenseSummaryDTO,
  RefundDTO,
  SettledItemDTO,
  SettledRefundDTO,
  SettledSettlementDTO,
  SettlementDTO,
  UserCheckpointDTO,
} from '../../api/client';
import { getEventYearMonth } from '../../lib/dates';
import { formatMinor } from '../../lib/money';

export const MAX_BULK_SELECT = 200;

export type OpenTimelineEntry =
  | { kind: 'expense'; date: string; createdAt: string; item: OpenExpenseSummaryDTO }
  | { kind: 'refund'; date: string; createdAt: string; item: RefundDTO };

export type SettledTimelineEntry =
  | { kind: 'expense'; date: string; createdAt: string; id: string; item: SettledItemDTO }
  | { kind: 'refund'; date: string; createdAt: string; id: string; item: SettledRefundDTO }
  | { kind: 'settlement'; date: string; createdAt: string; id: string; item: SettledSettlementDTO };

// Flat chronological timeline across ALL open and settled items, matching backend sort order:
// (transaction date DESC, created_at DESC, kindRank ASC, id DESC).
// Adjustments are placed at their parent item's live transaction date.
export type ChronologicalEntry =
  | {
      kind: 'open_adjustment';
      kindRank: 0;
      date: string;
      createdAt: string;
      id: string;
      item: AdjustmentDTO;
    }
  | {
      kind: 'settled_adjustment';
      kindRank: 1;
      date: string;
      createdAt: string;
      id: string;
      item: AdjustmentDTO;
    }
  | {
      kind: 'open_expense';
      kindRank: 2;
      date: string;
      createdAt: string;
      id: string;
      item: OpenExpenseSummaryDTO;
    }
  | {
      kind: 'settled_expense';
      kindRank: 3;
      date: string;
      createdAt: string;
      id: string;
      item: SettledItemDTO;
    }
  | {
      kind: 'open_refund';
      kindRank: 4;
      date: string;
      createdAt: string;
      id: string;
      item: RefundDTO;
    }
  | {
      kind: 'settled_refund';
      kindRank: 5;
      date: string;
      createdAt: string;
      id: string;
      item: SettledRefundDTO;
    }
  | {
      kind: 'open_settlement';
      kindRank: 6;
      date: string;
      createdAt: string;
      id: string;
      item: SettlementDTO;
    }
  | {
      kind: 'settled_settlement';
      kindRank: 7;
      date: string;
      createdAt: string;
      id: string;
      item: SettledSettlementDTO;
    };

export interface CheckpointGroup {
  cp: UserCheckpointDTO;
  index: number;
  closingSettlement: SettledSettlementDTO | null;
  adjustments: AdjustmentDTO[];
  timeline: SettledTimelineEntry[];
  entryCount: number;
}

export interface GroupedSettledHistory {
  checkpointGroups: CheckpointGroup[];
  partialSettledCycle: LedgerResponse['settled_cycles'][number] | null;
  orphanAdjustments: AdjustmentDTO[];
  orphanTimeline: SettledTimelineEntry[];
  hasOrphanSettled: boolean;
}

export type AvatarUserResolver = (
  userId: string,
  fallbackName: string,
) => GroupMemberDTO | { id: string; name: string };

export function adjustmentSortDate(adj: AdjustmentDTO): string {
  if (adj.expense_date && adj.expense_date.trim()) {
    return adj.expense_date.trim();
  }
  if (adj.settled_date && adj.settled_date.trim()) {
    return adj.settled_date.trim();
  }
  const created = adj.created_at?.trim() ?? '';
  if (created.length >= 10 && created[4] === '-' && created[7] === '-') {
    return created.slice(0, 10);
  }
  return '';
}

export function refundModeCaption(mode: RefundDTO['mode']): string {
  switch (mode) {
    case 'items':
      return 'Item refund';
    case 'full':
      return 'Full refund';
    case 'proportional':
      return 'Proportional refund';
    case 'custom':
      return 'Custom credit';
    default:
      return mode;
  }
}

export function formatPaymentMethod(method: SettlementDTO['method']): string {
  switch (method) {
    case 'venmo':
      return 'Venmo';
    case 'zelle':
      return 'Zelle';
    case 'cash':
      return 'Cash';
    case 'bank':
      return 'Bank';
    default:
      return method;
  }
}

export function formatSettlementSummary(
  st: Pick<
    SettlementDTO,
    'from_user_id' | 'from_name' | 'to_user_id' | 'to_name' | 'amount_minor' | 'method'
  >,
  currentUserId: string,
  memberNames: Record<string, string>,
  currency = 'USD',
): string {
  const fromLabel =
    st.from_user_id === currentUserId
      ? 'You'
      : st.from_name || memberNames[st.from_user_id] || 'Someone';
  const toLabel =
    st.to_user_id === currentUserId ? 'you' : st.to_name || memberNames[st.to_user_id] || 'Someone';
  return `${fromLabel} paid ${toLabel} ${formatMinor(st.amount_minor, currency)} via ${formatPaymentMethod(st.method)}`;
}

// Merge open expenses and open refunds chronologically (newest date first, then created_at desc).
export function buildOpenTimeline(
  openExpenses: OpenExpenseSummaryDTO[],
  openRefunds: RefundDTO[],
): OpenTimelineEntry[] {
  return [
    ...openExpenses.map((item) => ({
      kind: 'expense' as const,
      date: item.expense_date,
      createdAt: item.created_at,
      item,
    })),
    ...openRefunds.map((item) => ({
      kind: 'refund' as const,
      date: item.refund_date,
      createdAt: item.created_at,
      item,
    })),
  ].sort((a, b) => {
    const byDate = b.date.localeCompare(a.date);
    if (byDate !== 0) {
      return byDate;
    }
    return b.createdAt.localeCompare(a.createdAt);
  });
}

export function sortSettledTimeline(
  items: SettledItemDTO[],
  refunds: SettledRefundDTO[],
  settlements: SettledSettlementDTO[],
): SettledTimelineEntry[] {
  return [
    ...items.map((item) => ({
      kind: 'expense' as const,
      date: item.expense_date,
      createdAt: item.created_at,
      id: item.snapshot_id,
      item,
    })),
    ...refunds.map((item) => ({
      kind: 'refund' as const,
      date: item.refund_date,
      createdAt: item.created_at,
      id: item.snapshot_id,
      item,
    })),
    ...settlements.map((item) => ({
      kind: 'settlement' as const,
      date: item.settled_date,
      createdAt: item.created_at,
      id: item.id,
      item,
    })),
  ].sort((a, b) => {
    const byDate = b.date.localeCompare(a.date);
    if (byDate !== 0) {
      return byDate;
    }
    const byCreatedAt = b.createdAt.localeCompare(a.createdAt);
    if (byCreatedAt !== 0) {
      return byCreatedAt;
    }
    return b.id.localeCompare(a.id);
  });
}

// Group settled history by checkpoint (API returns checkpoints in seq DESC order: C2, C1, ...).
// Any record with a missing or unrecognized checkpoint_id lands in a fallback group so nothing vanishes.
export function groupSettledByCheckpoint(
  ledger: LedgerResponse,
  hasFilter: boolean,
): GroupedSettledHistory {
  const knownCPIds = new Set(ledger.checkpoints.map((cp) => cp.id));
  const settlementsByCP = new Map<string, SettledSettlementDTO[]>();
  const orphanSettlements: SettledSettlementDTO[] = [];
  for (const st of ledger.settled_settlements) {
    if (!st.checkpoint_id || !knownCPIds.has(st.checkpoint_id)) {
      orphanSettlements.push(st);
      continue;
    }
    const list = settlementsByCP.get(st.checkpoint_id);
    if (list) {
      list.push(st);
    } else {
      settlementsByCP.set(st.checkpoint_id, [st]);
    }
  }
  const adjustmentsByCP = new Map<string, AdjustmentDTO[]>();
  const orphanAdjustments: AdjustmentDTO[] = [];
  for (const adj of ledger.settled_adjustments) {
    const cpId = adj.settled_checkpoint_id;
    if (!cpId || !knownCPIds.has(cpId)) {
      orphanAdjustments.push(adj);
      continue;
    }
    const list = adjustmentsByCP.get(cpId);
    if (list) {
      list.push(adj);
    } else {
      adjustmentsByCP.set(cpId, [adj]);
    }
  }
  const itemsByCP = new Map<string, SettledItemDTO[]>();
  const orphanItems: SettledItemDTO[] = [];
  for (const item of ledger.settled_items) {
    if (!item.checkpoint_id || !knownCPIds.has(item.checkpoint_id)) {
      orphanItems.push(item);
      continue;
    }
    const list = itemsByCP.get(item.checkpoint_id);
    if (list) {
      list.push(item);
    } else {
      itemsByCP.set(item.checkpoint_id, [item]);
    }
  }
  const refundsByCP = new Map<string, SettledRefundDTO[]>();
  const orphanRefunds: SettledRefundDTO[] = [];
  for (const sr of ledger.settled_refunds) {
    if (!sr.checkpoint_id || !knownCPIds.has(sr.checkpoint_id)) {
      orphanRefunds.push(sr);
      continue;
    }
    const list = refundsByCP.get(sr.checkpoint_id);
    if (list) {
      list.push(sr);
    } else {
      refundsByCP.set(sr.checkpoint_id, [sr]);
    }
  }

  const loadedCycleIds = new Set(ledger.settled_cycles.map((c) => c.checkpoint_id));
  const checkpointGroups = ledger.checkpoints
    .map((cp, index) => {
      const settlements = settlementsByCP.get(cp.id) ?? [];
      const closingSettlement = settlements.find((st) => st.id === cp.settlement_id) ?? null;
      const earlierSettlements = settlements.filter((st) => st.id !== cp.settlement_id);
      const adjustments = adjustmentsByCP.get(cp.id) ?? [];
      const timeline = sortSettledTimeline(
        itemsByCP.get(cp.id) ?? [],
        refundsByCP.get(cp.id) ?? [],
        earlierSettlements,
      );
      const entryCount = (closingSettlement ? 1 : 0) + adjustments.length + timeline.length;
      return {
        cp,
        index,
        closingSettlement,
        adjustments,
        timeline,
        entryCount,
      };
    })
    .filter((group) =>
      hasFilter
        ? group.entryCount > 0
        : ledger.settled_has_more
          ? group.entryCount > 0 || loadedCycleIds.has(group.cp.id)
          : group.index > 0 || group.entryCount > 0,
    );
  const partialSettledCycle = ledger.settled_cycles.find((c) => c.has_more) ?? null;

  const orphanTimeline = sortSettledTimeline(orphanItems, orphanRefunds, orphanSettlements);
  const hasOrphanSettled = orphanAdjustments.length > 0 || orphanTimeline.length > 0;

  return {
    checkpointGroups,
    partialSettledCycle,
    orphanAdjustments,
    orphanTimeline,
    hasOrphanSettled,
  };
}

export function buildChronologicalTimeline(ledger: LedgerResponse): ChronologicalEntry[] {
  return [
    ...ledger.open_adjustments.map((item) => ({
      kind: 'open_adjustment' as const,
      kindRank: 0 as const,
      date: adjustmentSortDate(item),
      createdAt: item.created_at,
      id: item.id,
      item,
    })),
    ...ledger.settled_adjustments.map((item) => ({
      kind: 'settled_adjustment' as const,
      kindRank: 1 as const,
      date: adjustmentSortDate(item),
      createdAt: item.created_at,
      id: item.id,
      item,
    })),
    ...ledger.open_expenses.map((item) => ({
      kind: 'open_expense' as const,
      kindRank: 2 as const,
      date: item.expense_date,
      createdAt: item.created_at,
      id: item.id,
      item,
    })),
    ...ledger.settled_items.map((item) => ({
      kind: 'settled_expense' as const,
      kindRank: 3 as const,
      date: item.expense_date,
      createdAt: item.created_at,
      id: item.snapshot_id,
      item,
    })),
    ...ledger.open_refunds.map((item) => ({
      kind: 'open_refund' as const,
      kindRank: 4 as const,
      date: item.refund_date,
      createdAt: item.created_at,
      id: item.id,
      item,
    })),
    ...ledger.settled_refunds.map((item) => ({
      kind: 'settled_refund' as const,
      kindRank: 5 as const,
      date: item.refund_date,
      createdAt: item.created_at,
      id: item.snapshot_id,
      item,
    })),
    ...ledger.open_settlements.map((item) => ({
      kind: 'open_settlement' as const,
      kindRank: 6 as const,
      date: item.settled_date,
      createdAt: item.created_at,
      id: item.id,
      item,
    })),
    ...ledger.settled_settlements.map((item) => ({
      kind: 'settled_settlement' as const,
      kindRank: 7 as const,
      date: item.settled_date,
      createdAt: item.created_at,
      id: `${item.id}:${item.checkpoint_id || ''}`,
      item,
    })),
  ].sort((a, b) => {
    if (a.date !== b.date) {
      return a.date < b.date ? 1 : -1;
    }
    if (a.createdAt !== b.createdAt) {
      return a.createdAt < b.createdAt ? 1 : -1;
    }
    if (a.kindRank !== b.kindRank) {
      return a.kindRank - b.kindRank;
    }
    if (a.id !== b.id) {
      return a.id < b.id ? 1 : -1;
    }
    return 0;
  });
}

// Emit a MonthDivider only when the month actually changes between chronological
// entries across the feed (skipping the initial month at the top in grouped mode
// and showing every month header including the first in chronological mode).
export function createMonthDividerTracker(): (
  dateStr: string,
  includeFirst?: boolean,
) => string | null {
  let lastYearMonth = '';
  return (dateStr: string, includeFirst = false) => {
    const ym = getEventYearMonth(dateStr);
    if (!ym) {
      return null;
    }
    const show = includeFirst ? ym !== lastYearMonth : lastYearMonth !== '' && ym !== lastYearMonth;
    lastYearMonth = ym;
    return show ? ym : null;
  };
}
