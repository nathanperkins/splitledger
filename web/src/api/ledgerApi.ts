import { fetchAndDownload, request } from './http.ts';
import { normLedger, normSettlementDetail } from './normalizers.ts';
import { appendCategoryQueryParams, appendTagQueryParams } from './spendingApi.ts';
import type {
  ActivityPageResponse,
  CreateSettlementInput,
  CreateSettlementResponse,
  RawActivityOutputBody,
  RawCreateSettlementResponse,
  RawLedgerResponse,
  RawSettlementCheckpointDetailResponse,
  SettlementCheckpointDetailResponse,
  VenmoLinkResponse,
} from './types.ts';

export const ledgerApi = {
  getLedger: async (
    groupId: string,
    params: {
      q?: string;
      category?: string;
      categories?: string[];
      tag?: string;
      tags?: string[];
      untagged?: boolean;
      excludeCategories?: string[];
      excludeTags?: string[];
      excludeUntagged?: boolean;
      dateFrom?: string;
      dateTo?: string;
      view?: 'grouped' | 'chronological';
      limit?: number;
      cursor?: string;
      includeSettled?: boolean;
      settledCyclesLimit?: number;
      settledItemsLimit?: number;
      settledBeforeSeq?: number;
      settledCursor?: string;
    } = {},
    signal?: AbortSignal,
  ) => {
    const qs = new URLSearchParams();
    if (params.q && params.q.trim()) {
      qs.set('q', params.q.trim());
    }
    const legacyCategory =
      params.category && params.category.trim() && params.category !== 'all'
        ? params.category.trim()
        : undefined;
    const legacyTag =
      params.tag && params.tag.trim() && params.tag !== 'all' ? params.tag.trim() : undefined;
    appendCategoryQueryParams(qs, params.categories, legacyCategory);
    appendTagQueryParams(qs, params.tags, legacyTag);
    if (params.untagged) {
      qs.set('untagged', 'true');
    }
    appendCategoryQueryParams(qs, params.excludeCategories, undefined, 'exclude_category');
    appendTagQueryParams(qs, params.excludeTags, undefined, 'exclude_tag');
    if (params.excludeUntagged) {
      qs.set('exclude_untagged', 'true');
    }
    if (params.dateFrom && params.dateFrom.trim()) {
      qs.set('date_from', params.dateFrom.trim());
    }
    if (params.dateTo && params.dateTo.trim()) {
      qs.set('date_to', params.dateTo.trim());
    }
    if (params.view === 'chronological') {
      qs.set('view', 'chronological');
      if (params.limit && params.limit > 0) {
        qs.set('limit', String(params.limit));
      }
      if (params.cursor && params.cursor.trim()) {
        qs.set('cursor', params.cursor.trim());
      }
    } else if (params.includeSettled) {
      qs.set('include_settled', 'true');
      if (params.settledCyclesLimit && params.settledCyclesLimit > 0) {
        qs.set('settled_cycles_limit', String(params.settledCyclesLimit));
      }
      if (params.settledItemsLimit && params.settledItemsLimit > 0) {
        qs.set('settled_items_limit', String(params.settledItemsLimit));
      }
      if (params.settledCursor && params.settledCursor.trim()) {
        qs.set('settled_cursor', params.settledCursor.trim());
      } else if (params.settledBeforeSeq && params.settledBeforeSeq > 0) {
        qs.set('settled_before_seq', String(params.settledBeforeSeq));
      }
    }
    const suffix = qs.toString() ? `?${qs.toString()}` : '';
    return normLedger(
      await request<RawLedgerResponse>(
        `/api/groups/${encodeURIComponent(groupId)}/ledger${suffix}`,
        { signal },
      ),
    );
  },

  createSettlement: async (
    groupId: string,
    body: CreateSettlementInput,
  ): Promise<CreateSettlementResponse> => {
    const raw = await request<RawCreateSettlementResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/settlements`,
      { method: 'POST', body },
    );
    return {
      ...raw,
      new_checkpoints: raw.new_checkpoints ?? [],
      balances: raw.balances ?? [],
      simplified_transfers: raw.simplified_transfers ?? [],
    };
  },

  getVenmoLink: (
    groupId: string,
    params: { toUserId: string; amountMinor?: number; note?: string },
    signal?: AbortSignal,
  ) => {
    const qs = new URLSearchParams({ to_user_id: params.toUserId });
    if (params.amountMinor && params.amountMinor > 0) {
      qs.set('amount_minor', String(params.amountMinor));
    }
    if (params.note && params.note.trim()) {
      qs.set('note', params.note.trim());
    }
    return request<VenmoLinkResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/venmo-link?${qs.toString()}`,
      { signal },
    );
  },

  getActivity: async (
    groupId: string,
    paramsOrSignal?:
      | AbortSignal
      | {
          limit?: number;
          beforeCreatedAt?: string;
          beforeId?: string;
          q?: string;
          category?: string;
          actorUserId?: string;
          month?: string;
          source?: 'all' | 'web' | 'mcp';
          tz?: string;
        },
    maybeSignal?: AbortSignal,
  ): Promise<ActivityPageResponse> => {
    const isSignal = paramsOrSignal instanceof AbortSignal;
    const params = isSignal ? {} : (paramsOrSignal ?? {});
    const signal = isSignal ? paramsOrSignal : maybeSignal;
    const qs = new URLSearchParams();
    if (params.limit && params.limit > 0) {
      qs.set('limit', String(params.limit));
    }
    if (params.beforeCreatedAt && params.beforeId) {
      qs.set('before_created_at', params.beforeCreatedAt);
      qs.set('before_id', params.beforeId);
    }
    if (params.q && params.q.trim()) {
      qs.set('q', params.q.trim());
    }
    if (params.category && params.category !== 'all') {
      qs.set('category', params.category);
    }
    if (params.actorUserId && params.actorUserId !== 'all') {
      qs.set('actor_user_id', params.actorUserId);
    }
    if (params.month && params.month !== 'all') {
      qs.set('month', params.month);
    }
    if (params.source && params.source !== 'all') {
      qs.set('source', params.source);
    }
    if (params.tz && params.tz.trim()) {
      qs.set('tz', params.tz.trim());
    }
    const suffix = qs.toString() ? `?${qs.toString()}` : '';
    const res = await request<RawActivityOutputBody>(
      `/api/groups/${encodeURIComponent(groupId)}/activity${suffix}`,
      { signal },
    );
    return {
      activities: res.activities ?? [],
      has_more: Boolean(res.has_more),
      next_before_created_at: res.next_before_created_at,
      next_before_id: res.next_before_id,
      total_count: res.total_count ?? res.activities?.length ?? 0,
      actor_options: res.actor_options ?? [],
      month_options: res.month_options ?? [],
      has_other_category: Boolean(res.has_other_category),
    };
  },

  getSettlementDetail: async (
    groupId: string,
    checkpointId: string,
    params: { category?: string; tag?: string } = {},
    signal?: AbortSignal,
  ): Promise<SettlementCheckpointDetailResponse> => {
    const qs = new URLSearchParams();
    if (params.category && params.category.trim()) {
      qs.set('category', params.category.trim());
    }
    if (params.tag && params.tag.trim()) {
      qs.set('tag', params.tag.trim());
    }
    const suffix = qs.toString() ? `?${qs.toString()}` : '';
    return normSettlementDetail(
      await request<RawSettlementCheckpointDetailResponse>(
        `/api/groups/${encodeURIComponent(groupId)}/settlements/checkpoints/${encodeURIComponent(checkpointId)}${suffix}`,
        { signal },
      ),
    );
  },

  exportUrl: (groupId: string, format: 'csv' | 'json'): string =>
    `/api/groups/${encodeURIComponent(groupId)}/export?format=${format}`,

  downloadExport: async (
    groupId: string,
    format: 'csv' | 'json',
  ): Promise<{ filename: string }> => {
    const url = `/api/groups/${encodeURIComponent(groupId)}/export?format=${format}`;
    const fallbackName = format === 'csv' ? 'splitledger-export.csv' : 'splitledger-backup.json';
    return fetchAndDownload(url, fallbackName);
  },
};
