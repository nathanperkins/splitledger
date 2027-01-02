import type {
  AIReviewChangeDTO,
  AIReviewExpenseResponse,
  CreateExpenseInput,
  ExpenseEditFields,
} from '../api/types.ts';
import { formatMinor, type SupportedCurrency } from './money.ts';

export type AiReviewMetadataField = AIReviewChangeDTO['field'];

export interface AiChangeDiffSummary {
  field: AiReviewMetadataField;
  label: string;
  financial: boolean;
  kind: 'string' | 'tags' | 'metadata';
  beforeText: string;
  afterText: string;
  addedItems: string[];
  removedItems: string[];
  changedPairs: Array<{
    key: string;
    before?: string;
    after?: string;
    status: 'added' | 'removed' | 'updated';
  }>;
}

export interface FormatAiChangeDiffOptions {
  currency?: SupportedCurrency;
  memberNameById?: Record<string, string>;
}

const FINANCIAL_FIELDS = new Set<string>(['amount_minor', 'paid_by_user_id', 'split_mode']);

const FIELD_LABELS: Record<AiReviewMetadataField, string> = {
  amount_minor: 'Amount',
  paid_by_user_id: 'Paid by',
  split_mode: 'Split',
  expense_date: 'Date',
  payee: 'Payee',
  description: 'Description',
  category: 'Category',
  tags: 'Tags',
  icon: 'Icon',
  metadata: 'Metadata',
};

export function isFinancialAiField(field: string): boolean {
  return FINANCIAL_FIELDS.has(field);
}

export function isFinancialAiChange(change: AIReviewChangeDTO): boolean {
  return Boolean(change.financial) || isFinancialAiField(change.field);
}

export function hasFinancialAiChanges(changes: AIReviewChangeDTO[]): boolean {
  return changes.some(isFinancialAiChange);
}

export function sortAiProposedChanges(changes: AIReviewChangeDTO[]): AIReviewChangeDTO[] {
  const fin: AIReviewChangeDTO[] = [];
  const rest: AIReviewChangeDTO[] = [];
  for (const ch of changes) {
    if (isFinancialAiChange(ch)) {
      fin.push(ch);
    } else {
      rest.push(ch);
    }
  }
  return [...fin, ...rest];
}

export function formatSplitModeLabel(mode: string): string {
  const clean = mode.trim().toLowerCase();
  if (!clean) {
    return '(default)';
  }
  return clean.charAt(0).toUpperCase() + clean.slice(1);
}

export function hasActionableAiReview(res: AIReviewExpenseResponse | null | undefined): boolean {
  if (!res || res.status !== 'ok') {
    return false;
  }
  return res.duplicates.length > 0 || res.matches.length > 0 || res.proposed_changes.length > 0;
}

function applySplitModeChange<
  T extends {
    split_mode?: CreateExpenseInput['split_mode'];
    participants?: string[] | null;
    percents?: Record<string, number>;
    exact_minor?: Record<string, number>;
    shares?: Record<string, number>;
  },
>(next: T, proposedModeRaw: string | undefined, groupMemberIds: readonly string[]): void {
  const mode = (proposedModeRaw ?? '').trim().toLowerCase();
  if (mode === 'equal') {
    if (groupMemberIds.length === 0) {
      return;
    }
    next.split_mode = 'equal';
    next.participants = [...groupMemberIds];
    delete next.percents;
    delete next.exact_minor;
    delete next.shares;
  } else if (mode === 'personal') {
    next.split_mode = 'personal';
    delete next.participants;
    delete next.percents;
    delete next.exact_minor;
    delete next.shares;
  }
}

export function applyAcceptedCreateChanges(
  base: CreateExpenseInput,
  changes: AIReviewChangeDTO[],
  acceptedFields: ReadonlySet<string>,
  groupMemberIds: readonly string[] = [],
): CreateExpenseInput {
  const next: CreateExpenseInput = { ...base };
  for (const ch of changes) {
    if (!acceptedFields.has(ch.field)) {
      continue;
    }
    switch (ch.field) {
      case 'amount_minor':
        if (typeof ch.proposed_minor === 'number' && ch.proposed_minor > 0) {
          next.amount_minor = ch.proposed_minor;
        }
        break;
      case 'paid_by_user_id': {
        const payer = ch.proposed_string?.trim();
        if (payer) {
          next.paid_by_user_id = payer;
        }
        break;
      }
      case 'split_mode':
        applySplitModeChange(next, ch.proposed_string, groupMemberIds);
        break;
      case 'expense_date': {
        const dt = ch.proposed_string?.trim();
        if (dt) {
          next.expense_date = dt;
        }
        break;
      }
      case 'payee':
        next.payee = ch.proposed_string?.trim() || undefined;
        break;
      case 'description':
        next.description = ch.proposed_string?.trim() || undefined;
        break;
      case 'category':
        next.category = ch.proposed_string?.trim() || undefined;
        break;
      case 'icon':
        next.icon = ch.proposed_string?.trim() || undefined;
        break;
      case 'tags':
        next.tags = [...(ch.proposed_tags ?? [])];
        break;
      case 'metadata': {
        const sanitized = stripInternalMeta(ch.proposed_metadata ?? {});
        next.metadata = Object.keys(sanitized).length > 0 ? sanitized : undefined;
        break;
      }
      default:
        break;
    }
  }
  return next;
}

export function applyAcceptedUpdateChanges(
  base: ExpenseEditFields,
  changes: AIReviewChangeDTO[],
  acceptedFields: ReadonlySet<string>,
  groupMemberIds: readonly string[] = [],
): ExpenseEditFields {
  const next: ExpenseEditFields = { ...base };
  for (const ch of changes) {
    if (!acceptedFields.has(ch.field)) {
      continue;
    }
    switch (ch.field) {
      case 'amount_minor':
        if (typeof ch.proposed_minor === 'number' && ch.proposed_minor > 0) {
          next.amount_minor = ch.proposed_minor;
        }
        break;
      case 'paid_by_user_id': {
        const payer = ch.proposed_string?.trim();
        if (payer) {
          next.paid_by_user_id = payer;
        }
        break;
      }
      case 'split_mode':
        applySplitModeChange(next, ch.proposed_string, groupMemberIds);
        break;
      case 'expense_date': {
        const dt = ch.proposed_string?.trim();
        if (dt) {
          next.expense_date = dt;
        }
        break;
      }
      case 'payee':
        next.payee = ch.proposed_string?.trim() ?? '';
        break;
      case 'description':
        next.description = ch.proposed_string?.trim() ?? '';
        break;
      case 'category':
        next.category = ch.proposed_string?.trim() ?? '';
        break;
      case 'icon':
        next.icon = ch.proposed_string?.trim() ?? '';
        break;
      case 'tags':
        next.tags = [...(ch.proposed_tags ?? [])];
        break;
      case 'metadata': {
        // Preserve any existing internal converted_to_* keys on the base payload.
        const preserved: Record<string, string> = {};
        if (base.metadata) {
          for (const [k, v] of Object.entries(base.metadata)) {
            if (k.startsWith('converted_to_')) {
              preserved[k] = v;
            }
          }
        }
        next.metadata = { ...preserved, ...stripInternalMeta(ch.proposed_metadata ?? {}) };
        break;
      }
      default:
        break;
    }
  }
  return next;
}

function stripInternalMeta(meta: Record<string, string>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(meta)) {
    if (!k.startsWith('converted_to_')) {
      out[k] = v;
    }
  }
  return out;
}

export function formatAiChangeDiff(
  change: AIReviewChangeDTO,
  opts: FormatAiChangeDiffOptions = {},
): AiChangeDiffSummary {
  const label = FIELD_LABELS[change.field] ?? change.field;
  const financial = isFinancialAiChange(change);
  const currency = opts.currency ?? 'USD';

  if (change.field === 'amount_minor') {
    const beforeText =
      typeof change.current_minor === 'number'
        ? formatMinor(change.current_minor, currency)
        : '(empty)';
    const afterText =
      typeof change.proposed_minor === 'number'
        ? formatMinor(change.proposed_minor, currency)
        : '(empty)';
    return {
      field: change.field,
      label,
      financial,
      kind: 'string',
      beforeText,
      afterText,
      addedItems: [],
      removedItems: [],
      changedPairs: [],
    };
  }
  if (change.field === 'paid_by_user_id') {
    const curId = (change.current_string ?? '').trim();
    const propId = (change.proposed_string ?? '').trim();
    const beforeText =
      change.current_label?.trim() || opts.memberNameById?.[curId] || curId || '(empty)';
    const afterText =
      change.proposed_label?.trim() || opts.memberNameById?.[propId] || propId || '(empty)';
    return {
      field: change.field,
      label,
      financial,
      kind: 'string',
      beforeText,
      afterText,
      addedItems: [],
      removedItems: [],
      changedPairs: [],
    };
  }
  if (change.field === 'split_mode') {
    return {
      field: change.field,
      label,
      financial,
      kind: 'string',
      beforeText: formatSplitModeLabel(change.current_string ?? ''),
      afterText: formatSplitModeLabel(change.proposed_string ?? ''),
      addedItems: [],
      removedItems: [],
      changedPairs: [],
    };
  }
  if (change.field === 'tags') {
    const before = [...(change.current_tags ?? [])].sort();
    const after = [...(change.proposed_tags ?? [])].sort();
    const beforeSet = new Set(before);
    const afterSet = new Set(after);
    return {
      field: change.field,
      label,
      financial,
      kind: 'tags',
      beforeText: before.length > 0 ? before.map((t) => `#${t}`).join(', ') : '(none)',
      afterText: after.length > 0 ? after.map((t) => `#${t}`).join(', ') : '(none)',
      addedItems: after.filter((t) => !beforeSet.has(t)),
      removedItems: before.filter((t) => !afterSet.has(t)),
      changedPairs: [],
    };
  }
  if (change.field === 'metadata') {
    const before = stripInternalMeta(change.current_metadata ?? {});
    const after = stripInternalMeta(change.proposed_metadata ?? {});
    const keys = Array.from(new Set([...Object.keys(before), ...Object.keys(after)])).sort();
    const changedPairs: AiChangeDiffSummary['changedPairs'] = [];
    for (const k of keys) {
      const hasB = Object.prototype.hasOwnProperty.call(before, k);
      const hasA = Object.prototype.hasOwnProperty.call(after, k);
      if (!hasB && hasA) {
        changedPairs.push({ key: k, after: after[k], status: 'added' });
      } else if (hasB && !hasA) {
        changedPairs.push({ key: k, before: before[k], status: 'removed' });
      } else if (before[k] !== after[k]) {
        changedPairs.push({ key: k, before: before[k], after: after[k], status: 'updated' });
      }
    }
    const fmt = (m: Record<string, string>) => {
      const entries = Object.entries(m).sort(([a], [b]) => a.localeCompare(b));
      return entries.length > 0 ? entries.map(([k, v]) => `${k}: ${v}`).join(', ') : '(none)';
    };
    return {
      field: change.field,
      label,
      financial,
      kind: 'metadata',
      beforeText: fmt(before),
      afterText: fmt(after),
      addedItems: [],
      removedItems: [],
      changedPairs,
    };
  }
  const beforeText = (change.current_string ?? '').trim() || '(empty)';
  const afterText = (change.proposed_string ?? '').trim() || '(empty)';
  return {
    field: change.field,
    label,
    financial,
    kind: 'string',
    beforeText,
    afterText,
    addedItems: [],
    removedItems: [],
    changedPairs: [],
  };
}
