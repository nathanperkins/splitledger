import { fetchAndDownload, request } from './http.ts';
import { normGroupBudgets, normSpending, normSpendingTrends } from './normalizers.ts';
import type {
  GroupBudgetsStatusDTO,
  PutGroupBudgetsBody,
  RawGroupBudgetsStatusDTO,
  RawSpendingSummaryDTO,
  RawSpendingTrendsDTO,
  SpendingExportFilters,
  SpendingSummaryDTO,
  SpendingTrendsDTO,
} from './types.ts';

export function appendCategoryQueryParams(
  qs: URLSearchParams,
  categories?: readonly string[],
  legacyCategory?: string,
): void {
  const seen = new Set<string>();
  const addList = (items: readonly string[]) => {
    for (const raw of items) {
      const cleaned = raw.replace(/\s+/g, ' ').trim();
      if (!cleaned) {
        continue;
      }
      const low = cleaned.toLowerCase();
      if (seen.has(low)) {
        continue;
      }
      seen.add(low);
      qs.append('category', cleaned);
    }
  };
  if (categories && categories.length > 0) {
    addList(categories);
  }
  if (seen.size === 0 && legacyCategory) {
    addList([legacyCategory]);
  }
}

export const spendingApi = {
  getSpending: async (
    groupId: string,
    month: string,
    params: {
      period?: 'month' | 'quarter' | 'year' | 'all_time';
      quarter?: string;
      year?: string;
      scope?: 'group' | 'my_share';
      trendMonths?: number;
      category?: string;
      categories?: string[];
      tag?: string;
      untagged?: boolean;
      involvedOnly?: boolean;
      sharedOnly?: boolean;
      includeItems?: boolean;
    } = {},
    signal?: AbortSignal,
  ): Promise<SpendingSummaryDTO> => {
    const period = params.period ?? 'month';
    const qs = new URLSearchParams();
    if (period !== 'month') {
      qs.set('period', period);
    }
    if (period === 'month' && month) {
      qs.set('month', month);
    } else if (period === 'quarter' && params.quarter) {
      qs.set('quarter', params.quarter);
    } else if (period === 'year' && params.year) {
      qs.set('year', params.year);
    }
    if (params.scope === 'my_share') {
      qs.set('scope', 'my_share');
    }
    if (period === 'month' && params.trendMonths && params.trendMonths > 0) {
      qs.set('trend_months', String(params.trendMonths));
    }
    appendCategoryQueryParams(qs, params.categories, params.category);
    if (params.tag && params.tag.trim()) {
      qs.set('tag', params.tag.trim());
    } else if (params.untagged) {
      qs.set('untagged', 'true');
    }
    if (params.scope !== 'my_share' && params.involvedOnly) {
      qs.set('involved_only', 'true');
    }
    if (params.sharedOnly) {
      qs.set('shared_only', 'true');
    }
    if (params.includeItems) {
      qs.set('include_items', 'true');
    }
    return normSpending(
      await request<RawSpendingSummaryDTO>(
        `/api/groups/${encodeURIComponent(groupId)}/spending?${qs.toString()}`,
        { signal },
      ),
    );
  },

  getGroupBudgets: async (
    groupId: string,
    month?: string,
    signal?: AbortSignal,
  ): Promise<GroupBudgetsStatusDTO> => {
    const qs = new URLSearchParams();
    if (month && month.trim()) {
      qs.set('month', month.trim());
    }
    const suffix = qs.toString() ? `?${qs.toString()}` : '';
    return normGroupBudgets(
      await request<RawGroupBudgetsStatusDTO>(
        `/api/groups/${encodeURIComponent(groupId)}/budgets${suffix}`,
        { signal },
      ),
    );
  },

  putGroupBudgets: async (
    groupId: string,
    body: PutGroupBudgetsBody,
  ): Promise<GroupBudgetsStatusDTO> => {
    return normGroupBudgets(
      await request<RawGroupBudgetsStatusDTO>(
        `/api/groups/${encodeURIComponent(groupId)}/budgets`,
        {
          method: 'PUT',
          body,
        },
      ),
    );
  },

  deleteGroupBudgets: async (groupId: string): Promise<{ ok: boolean }> => {
    return request<{ ok: boolean }>(`/api/groups/${encodeURIComponent(groupId)}/budgets`, {
      method: 'DELETE',
    });
  },

  getSpendingTrends: async (
    groupId: string,
    month: string,
    params: {
      months?: number;
      category?: string;
      categories?: string[];
      tag?: string;
      untagged?: boolean;
      involvedOnly?: boolean;
      sharedOnly?: boolean;
    } = {},
    signal?: AbortSignal,
  ): Promise<SpendingTrendsDTO> => {
    const qs = new URLSearchParams({
      month,
      months: String(params.months ?? 3),
    });
    appendCategoryQueryParams(qs, params.categories, params.category);
    if (params.tag && params.tag.trim()) {
      qs.set('tag', params.tag.trim());
    } else if (params.untagged) {
      qs.set('untagged', 'true');
    }
    if (params.involvedOnly) {
      qs.set('involved_only', 'true');
    }
    if (params.sharedOnly) {
      qs.set('shared_only', 'true');
    }
    return normSpendingTrends(
      await request<RawSpendingTrendsDTO>(
        `/api/groups/${encodeURIComponent(groupId)}/spending/trends?${qs.toString()}`,
        { signal },
      ),
    );
  },

  downloadSpendingExport: async (
    groupId: string,
    format: 'csv' | 'json',
    filters: SpendingExportFilters,
  ): Promise<{ filename: string }> => {
    const qs = new URLSearchParams();
    qs.set('format', format);
    qs.set('period', filters.period);
    if (filters.period === 'month' && filters.month?.trim()) {
      qs.set('month', filters.month.trim());
    } else if (filters.period === 'quarter' && filters.quarter?.trim()) {
      qs.set('quarter', filters.quarter.trim());
    } else if (filters.period === 'year' && filters.year?.trim()) {
      qs.set('year', filters.year.trim());
    }
    qs.set('scope', filters.scope);
    appendCategoryQueryParams(qs, filters.categories, filters.category);
    if (filters.untagged) {
      qs.set('untagged', 'true');
    } else if (filters.tag?.trim()) {
      qs.set('tag', filters.tag.trim());
    }
    if (filters.scope === 'group' && filters.involvedOnly) {
      qs.set('involved_only', 'true');
    }
    if (filters.sharedOnly) {
      qs.set('shared_only', 'true');
    }
    const url = `/api/groups/${encodeURIComponent(groupId)}/spending/export?${qs.toString()}`;
    const fallbackName =
      format === 'csv' ? 'splitledger-spending.csv' : 'splitledger-spending.json';
    return fetchAndDownload(url, fallbackName);
  },
};
