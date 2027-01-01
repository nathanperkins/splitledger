import type { ExpenseDetailDTO, GroupMemberDTO } from '../../api/client';
import type { SupportedCurrency } from '../../lib/money';
import {
  createInitialSplitDraft,
  type SplitDraftState,
  type SplitMode,
} from '../expenses/SplitEditor';

export function buildInitialSplitState(
  sourceExpense: ExpenseDetailDTO | null | undefined,
  members: GroupMemberDTO[],
  currency: SupportedCurrency,
): {
  useDefaultSplit: boolean;
  splitDraft: SplitDraftState;
  itemizedFallbackNote: boolean;
} {
  if (!sourceExpense) {
    return {
      useDefaultSplit: true,
      splitDraft: createInitialSplitDraft(members, 'equal', { currency }),
      itemizedFallbackNote: false,
    };
  }

  const rawMode = sourceExpense.split_mode;
  if (rawMode === 'itemized') {
    const exacts: Record<string, number> = {};
    for (const sp of sourceExpense.splits) {
      exacts[sp.user_id] = sp.owed_minor;
    }
    return {
      useDefaultSplit: true,
      splitDraft: createInitialSplitDraft(members, 'exact', {
        exacts: Object.keys(exacts).length > 0 ? exacts : undefined,
        amountMinor: sourceExpense.amount_minor,
        currency,
      }),
      itemizedFallbackNote: true,
    };
  }

  const mode: SplitMode =
    rawMode === 'equal' ||
    rawMode === 'exact' ||
    rawMode === 'percent' ||
    rawMode === 'shares' ||
    rawMode === 'personal'
      ? rawMode
      : 'equal';

  const participants: string[] = [];
  const percents: Record<string, number> = {};
  const shares: Record<string, number> = {};
  const exacts: Record<string, number> = {};

  for (const sp of sourceExpense.splits) {
    participants.push(sp.user_id);
    if (mode === 'percent') {
      percents[sp.user_id] = sp.share_value;
    } else if (mode === 'shares') {
      shares[sp.user_id] = sp.share_value;
    } else if (mode === 'exact') {
      exacts[sp.user_id] = sp.owed_minor;
    }
  }

  return {
    useDefaultSplit: false,
    splitDraft: createInitialSplitDraft(members, mode, {
      participants: mode === 'equal' && participants.length > 0 ? participants : undefined,
      percents: mode === 'percent' && Object.keys(percents).length > 0 ? percents : undefined,
      shares: mode === 'shares' && Object.keys(shares).length > 0 ? shares : undefined,
      exacts: mode === 'exact' && Object.keys(exacts).length > 0 ? exacts : undefined,
      amountMinor: sourceExpense.amount_minor,
      currency,
    }),
    itemizedFallbackNote: false,
  };
}

export function dayFromISODate(isoDate: string): number {
  const match = /^\d{4}-\d{2}-(\d{2})$/.exec(isoDate.trim());
  if (!match) {
    return 1;
  }
  const n = Number(match[1]);
  return Number.isInteger(n) && n >= 1 && n <= 31 ? n : 1;
}
