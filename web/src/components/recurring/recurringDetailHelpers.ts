import type { GroupMemberDTO, LinkableExpenseDTO, RecurringRuleDTO } from '../../api/client';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import { formatMinor, formatNum } from '../../lib/money';
import {
  isDayOfMonthAnchored,
  type RecurringFrequency,
  type RecurringIntervalUnit,
} from '../../lib/recurring';
import {
  createInitialSplitDraft,
  serializeSplitDraft,
  type SplitDraftState,
  type SplitMode,
} from '../expenses/SplitEditor';

export interface RecurringEditFormValues {
  payee: string;
  desc: string;
  icon: string;
  dollars: string;
  paidBy: string;
  category: string;
  tags: string;
  frequency: RecurringFrequency;
  intervalCount: string;
  intervalUnit: RecurringIntervalUnit;
  dayOfMonth: string;
  nextRunDate: string;
  useDefaultSplit: boolean;
  splitDraft: SplitDraftState;
}

export function summarizeRuleSplit(
  rule: RecurringRuleDTO,
  memberNames: Map<string, string>,
  currency: string,
): string {
  switch (rule.split_mode) {
    case 'default':
      return 'Follows group default split';
    case 'equal': {
      const participants = rule.split_config.participants ?? [];
      if (participants.length === 0) return 'Equal split';
      return `Equal (${participants.map((id) => memberNames.get(id) ?? id).join(', ')})`;
    }
    case 'exact': {
      const entries = Object.entries(rule.split_config.exact_minor ?? {});
      if (entries.length === 0) return 'Exact split';
      return `Exact (${entries
        .map(([id, amt]) => `${memberNames.get(id) ?? id} ${formatMinor(amt, currency)}`)
        .join(', ')})`;
    }
    case 'percent': {
      const entries = Object.entries(rule.split_config.percents ?? {});
      if (entries.length === 0) return 'Percent split';
      return `Percent (${entries
        .map(([id, pct]) => `${memberNames.get(id) ?? id} ${formatNum(pct)}%`)
        .join(' / ')})`;
    }
    case 'shares': {
      const entries = Object.entries(rule.split_config.shares ?? {});
      if (entries.length === 0) return 'Shares split';
      return `Shares (${entries
        .map(([id, sh]) => `${memberNames.get(id) ?? id} ${formatNum(sh)}`)
        .join(' : ')})`;
    }
    case 'personal':
      return `Personal (100% ${memberNames.get(rule.paid_by_user_id) ?? rule.paid_by_name} · ${formatMinor(0, currency)} balance impact)`;
    default:
      return rule.split_mode;
  }
}

export function createSplitDraftFromRule(
  rule: RecurringRuleDTO,
  members: GroupMemberDTO[],
  currency: string,
): SplitDraftState {
  const mode: SplitMode =
    rule.split_mode === 'equal' ||
    rule.split_mode === 'exact' ||
    rule.split_mode === 'percent' ||
    rule.split_mode === 'shares' ||
    rule.split_mode === 'personal'
      ? rule.split_mode
      : 'equal';
  return createInitialSplitDraft(members, mode, {
    participants: rule.split_config.participants ?? undefined,
    exacts: rule.split_config.exact_minor ?? undefined,
    percents: rule.split_config.percents ?? undefined,
    shares: rule.split_config.shares ?? undefined,
    amountMinor: rule.amount_minor,
    currency,
  });
}

function tokenizeMatchText(s: string): Set<string> {
  const tokens = new Set<string>();
  for (const part of s.toLowerCase().split(/[^\p{L}\p{N}]+/u)) {
    if (part.length >= 3) {
      tokens.add(part);
    }
  }
  return tokens;
}

export function scoreLinkCandidateMatch(
  rule: Pick<RecurringRuleDTO, 'payee' | 'description'>,
  cand: Pick<LinkableExpenseDTO, 'payee' | 'description'>,
): number {
  const rPayee = rule.payee.trim().toLowerCase();
  const rTitle = formatExpenseTitle(rule.payee, rule.description).trim().toLowerCase();
  const ePayee = cand.payee.trim().toLowerCase();
  const eTitle = formatExpenseTitle(cand.payee, cand.description).trim().toLowerCase();

  if ((rPayee && rPayee === ePayee) || (rTitle && rTitle === eTitle)) {
    return 3;
  }
  if (
    (rPayee && ePayee && (ePayee.includes(rPayee) || rPayee.includes(ePayee))) ||
    (rTitle && eTitle && (eTitle.includes(rTitle) || rTitle.includes(eTitle))) ||
    (rPayee && eTitle && eTitle.includes(rPayee)) ||
    (ePayee && rTitle && rTitle.includes(ePayee))
  ) {
    return 2;
  }
  const rTokens = tokenizeMatchText(`${rule.payee} ${rule.description}`);
  const eTokens = tokenizeMatchText(`${cand.payee} ${cand.description}`);
  for (const tok of rTokens) {
    if (eTokens.has(tok)) {
      return 1;
    }
  }
  return 0;
}

export { hasTooManyDecimals } from '../../lib/recurring.ts';

export function serializeRecurringEditForm(vals: RecurringEditFormValues): string {
  return JSON.stringify({
    payee: vals.payee,
    desc: vals.desc,
    icon: vals.icon,
    dollars: vals.dollars,
    paidBy: vals.paidBy,
    category: vals.category,
    tags: vals.tags,
    frequency: vals.frequency,
    intervalCount: vals.frequency === 'custom' ? vals.intervalCount : '',
    intervalUnit: vals.frequency === 'custom' ? vals.intervalUnit : '',
    dayOfMonth: isDayOfMonthAnchored(vals.frequency, vals.intervalUnit, Number(vals.intervalCount))
      ? vals.dayOfMonth
      : '',
    nextRunDate: vals.nextRunDate,
    useDefaultSplit: vals.useDefaultSplit,
    split: vals.useDefaultSplit ? '' : serializeSplitDraft(vals.splitDraft),
  });
}
