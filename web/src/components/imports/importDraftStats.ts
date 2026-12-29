import type {
  GroupMemberDTO,
  ImportDraftDTO,
  ImportDraftRowDTO,
} from '../../api/client';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import {
  isRowDirty,
  type DraftFilterMode,
  type DraftStats,
  type RowFormState,
} from './importRowHelpers';

export function computeDraftStats(
  activeDraft: ImportDraftDTO,
  rowForms: Record<string, RowFormState>,
  draftMembers: GroupMemberDTO[],
  groupCurrency?: string,
): DraftStats {
  let selectedNewExpenses = 0;
  let selectedReplacements = 0;
  let selectedRefunds = 0;
  let selectedSettlements = 0;
  let expensesTotal = 0;
  let refundsTotal = 0;
  let settlementsTotal = 0;
  let duplicates = 0;
  let committed = 0;
  let dirtyCount = 0;
  const selectedStubIds = new Set<string>();
  const stubIdSet = new Set((activeDraft.pending_stubs ?? []).map((s) => s.id));
  const trackStub = (uid: string | undefined) => {
    if (uid && stubIdSet.has(uid)) {
      selectedStubIds.add(uid);
    }
  };
  const replacementTargets: Array<{ rowTitle: string; targetTitle: string }> = [];
  for (const row of activeDraft.rows) {
    if (row.committed_at) {
      committed += 1;
      continue;
    }
    const local = rowForms[row.id];
    const isSelected = local ? local.selected : row.selected;
    const isRefund = local ? local.isRefund : row.is_refund;
    const isSettlement = local ? local.isSettlement : Boolean(row.is_settlement);
    const isReplace = !isRefund && !isSettlement && (local ? local.replaceExisting : Boolean(row.replace_existing));
    if (isSettlement) {
      settlementsTotal += 1;
    } else if (isRefund) {
      refundsTotal += 1;
    } else {
      expensesTotal += 1;
    }
    if (row.duplicate_of_expense_id || row.duplicate_reason === 'existing_settlement') {
      duplicates += 1;
    }
    if (isSelected) {
      if (stubIdSet.size > 0) {
        trackStub(local ? local.paidByUserId : row.paid_by_user_id);
        if (isSettlement) {
          trackStub(local ? local.settlementToUserId : row.settlement_to_user_id);
        } else if (local) {
          if (local.splitMode === 'equal') {
            for (const uid of local.participants) {
              trackStub(uid);
            }
          } else if (local.splitMode === 'exact') {
            for (const [uid, val] of Object.entries(local.exacts)) {
              if (val.trim()) trackStub(uid);
            }
          } else if (local.splitMode === 'percent') {
            for (const [uid, val] of Object.entries(local.percents)) {
              if (val.trim()) trackStub(uid);
            }
          } else if (local.splitMode === 'shares') {
            for (const [uid, val] of Object.entries(local.shares)) {
              if (val.trim()) trackStub(uid);
            }
          }
        } else if (row.split_config) {
          for (const uid of row.split_config.participants ?? []) {
            trackStub(uid);
          }
          for (const uid of Object.keys(row.split_config.exact_minor ?? {})) {
            trackStub(uid);
          }
          for (const uid of Object.keys(row.split_config.percents ?? {})) {
            trackStub(uid);
          }
          for (const uid of Object.keys(row.split_config.shares ?? {})) {
            trackStub(uid);
          }
        }
      }
      if (isSettlement) {
        selectedSettlements += 1;
      } else if (isRefund) {
        selectedRefunds += 1;
      } else if (isReplace) {
        selectedReplacements += 1;
        replacementTargets.push({
          rowTitle:
            (local ? formatExpenseTitle(local.payee, local.description) : '') ||
            formatExpenseTitle(row.payee, row.description),
          targetTitle:
            row.replace_expense_description ||
            row.duplicate_of_description ||
            'existing expense',
        });
      } else {
        selectedNewExpenses += 1;
      }
    }
    if (isRowDirty(row, local, draftMembers, groupCurrency)) {
      dirtyCount += 1;
    }
  }
  return {
    total: activeDraft.rows.length,
    selectedExpenses: selectedNewExpenses,
    selectedReplacements,
    selectedRefunds,
    selectedSettlements,
    selectedTotal: selectedNewExpenses + selectedReplacements + selectedRefunds + selectedSettlements,
    selectedStubIds,
    replacementTargets,
    expensesTotal,
    refundsTotal,
    settlementsTotal,
    duplicates,
    committed,
    dirtyCount,
  };
}

export function filterDraftRows(
  activeDraft: ImportDraftDTO,
  filterMode: DraftFilterMode,
  rowForms: Record<string, RowFormState>,
): ImportDraftRowDTO[] {
  if (filterMode === 'all') {
    return activeDraft.rows;
  }
  return activeDraft.rows.filter((row) => {
    const local = rowForms[row.id];
    const isSettlement = local ? local.isSettlement : Boolean(row.is_settlement);
    const isRefund = local ? local.isRefund : row.is_refund;
    const isDup = Boolean(row.duplicate_of_expense_id) || row.duplicate_reason === 'existing_settlement';
    if (filterMode === 'settlements') {
      return isSettlement;
    }
    if (filterMode === 'duplicates') {
      return !row.committed_at && isDup;
    }
    // expenses
    return !isSettlement && !isRefund;
  });
}

export function formatCommitSummaryLabel(
  draftStats: DraftStats | null,
  committing: boolean,
): string {
  if (!draftStats) {
    return 'Commit Selected (0)';
  }
  if (committing) {
    return 'Committing…';
  }
  const parts: string[] = [];
  if (draftStats.selectedReplacements > 0) {
    if (draftStats.selectedExpenses > 0) {
      parts.push(`${draftStats.selectedExpenses} new`);
    }
    parts.push(
      `${draftStats.selectedReplacements} ${draftStats.selectedReplacements === 1 ? 'replacement' : 'replacements'}`,
    );
    if (draftStats.selectedRefunds > 0) {
      parts.push(
        `${draftStats.selectedRefunds} ${draftStats.selectedRefunds === 1 ? 'refund' : 'refunds'}`,
      );
    }
  } else {
    if (draftStats.selectedExpenses > 0) {
      parts.push(
        `${draftStats.selectedExpenses} ${draftStats.selectedExpenses === 1 ? 'expense' : 'expenses'}`,
      );
    }
    if (draftStats.selectedRefunds > 0) {
      parts.push(
        `${draftStats.selectedRefunds} ${draftStats.selectedRefunds === 1 ? 'refund' : 'refunds'}`,
      );
    }
  }
  if (draftStats.selectedSettlements > 0) {
    parts.push(
      `${draftStats.selectedSettlements} ${draftStats.selectedSettlements === 1 ? 'settlement' : 'settlements'}`,
    );
  }
  return parts.length > 0
    ? `Commit Selected (${draftStats.selectedTotal}: ${parts.join(', ')})`
    : 'Commit Selected (0)';
}
