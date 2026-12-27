import type { SpendingItemDTO, SpendingSummaryDTO } from '../api/client.ts';

export interface SpendingItemsTotals {
  expenseCount: number;
  refundCount: number;
  grossMinor: number;
  confirmedMinor: number;
  netMinor: number;
  pendingMinor: number;
}

export function normalizeSpendingCategory(raw?: string | null): string {
  return (raw ?? '').replace(/\s+/g, ' ').trim();
}

export function normalizeSpendingTag(raw?: string | null): string {
  return (raw ?? '')
    .trim()
    .replace(/^#+/, '')
    .trim()
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean)
    .join('-');
}

export function doesSpendingSummaryMatchFilters(
  summary: Pick<
    SpendingSummaryDTO,
    'month' | 'active_category' | 'active_tag' | 'active_untagged' | 'involved_only'
  > | null,
  month: string,
  category: string,
  tag: string,
  untagged: boolean,
  involvedOnly: boolean,
): boolean {
  if (!summary) {
    return false;
  }
  if (summary.month !== month) {
    return false;
  }
  if (Boolean(summary.involved_only) !== involvedOnly) {
    return false;
  }
  if (
    normalizeSpendingCategory(summary.active_category).toLowerCase() !==
    normalizeSpendingCategory(category).toLowerCase()
  ) {
    return false;
  }
  if (Boolean(summary.active_untagged) !== untagged) {
    return false;
  }
  if (
    !untagged &&
    normalizeSpendingTag(summary.active_tag) !== normalizeSpendingTag(tag)
  ) {
    return false;
  }
  return true;
}

export function computeSpendingItemsTotals(
  items: readonly Pick<
    SpendingItemDTO,
    'kind' | 'amount_minor' | 'refund_status' | 'filtered_category_minor'
  >[],
): SpendingItemsTotals {
  let expenseCount = 0;
  let refundCount = 0;
  let grossMinor = 0;
  let confirmedMinor = 0;
  let pendingMinor = 0;

  for (const item of items) {
    const effectiveMinor =
      item.filtered_category_minor && item.filtered_category_minor > 0
        ? item.filtered_category_minor
        : item.amount_minor;
    if (item.kind === 'expense') {
      expenseCount += 1;
      grossMinor += effectiveMinor;
    } else if (item.kind === 'refund') {
      refundCount += 1;
      if (item.refund_status === 'confirmed') {
        confirmedMinor += effectiveMinor;
      } else if (item.refund_status === 'pending') {
        pendingMinor += effectiveMinor;
      }
    }
  }

  return {
    expenseCount,
    refundCount,
    grossMinor,
    confirmedMinor,
    netMinor: grossMinor - confirmedMinor,
    pendingMinor,
  };
}

export function formatSpendingItemsCount(
  items: readonly Pick<SpendingItemDTO, 'kind'>[],
): string {
  let expenseCount = 0;
  let refundCount = 0;
  for (const item of items) {
    if (item.kind === 'expense') {
      expenseCount += 1;
    } else if (item.kind === 'refund') {
      refundCount += 1;
    }
  }
  const parts: string[] = [];
  if (expenseCount > 0) {
    parts.push(`${expenseCount} ${expenseCount === 1 ? 'expense' : 'expenses'}`);
  }
  if (refundCount > 0) {
    parts.push(`${refundCount} ${refundCount === 1 ? 'refund' : 'refunds'}`);
  }
  return parts.length > 0 ? parts.join(' · ') : '0 items';
}

export function isDateOutsideMonth(isoDate: string | undefined, month: string): boolean {
  if (!isoDate || !month || isoDate.length < 7) {
    return false;
  }
  return isoDate.slice(0, 7) !== month;
}
