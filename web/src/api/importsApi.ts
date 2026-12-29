import { readApiError, request, safeFetch } from './http.ts';
import type {
  CommitImportDraftResponse,
  ImportBatchItemsPageResponse,
  ImportDraftDTO,
  ImportDraftSummaryDTO,
  RawCommitImportDraftResponse,
  RawImportDraftDTO,
  RawListImportBatchItemsResponse,
  RawListImportDraftsResponse,
  SplitwiseBalancePreview,
  SplitwiseInspectResponse,
  SplitwiseMemberMappingAction,
  SplitwiseParseResponse,
  UpdateImportDraftRowInput,
} from './importTypes.ts';
import {
  normExpenseDetail,
  normImportDraft,
  normImportDraftSummary,
  normRefund,
} from './normalizers.ts';
import type { components } from './schema';

export const importsApi = {
  listImportBatchItems: async (
    groupId: string,
    draftId: string,
    params: { limit?: number; offset?: number } = {},
    signal?: AbortSignal,
  ): Promise<ImportBatchItemsPageResponse> => {
    const qs = new URLSearchParams();
    if (params.limit && params.limit > 0) {
      qs.set('limit', String(params.limit));
    }
    if (typeof params.offset === 'number' && params.offset >= 0) {
      qs.set('offset', String(params.offset));
    }
    const suffix = qs.toString() ? `?${qs.toString()}` : '';
    const res = await request<RawListImportBatchItemsResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/import-batches/${encodeURIComponent(draftId)}/items${suffix}`,
      { signal },
    );
    return {
      items: res.items ?? [],
      total_count: res.total_count ?? 0,
      offset: res.offset ?? 0,
      limit: res.limit ?? 50,
      has_more: Boolean(res.has_more),
    };
  },

  parseStatement: async (
    groupId: string,
    file: File,
    signal?: AbortSignal,
  ): Promise<ImportDraftDTO> => {
    const formData = new FormData();
    formData.append('file', file);
    const res = await safeFetch(
      `/api/groups/${encodeURIComponent(groupId)}/imports/parse`,
      {
        method: 'POST',
        body: formData,
        credentials: 'same-origin',
        cache: 'no-store',
        signal,
      },
    );
    if (!res.ok) {
      throw await readApiError(res, `Statement import failed (HTTP ${res.status})`);
    }
    const raw = (await res.json()) as RawImportDraftDTO;
    return normImportDraft(raw);
  },

  inspectSplitwiseJSON: async (
    groupId: string,
    file: File,
    signal?: AbortSignal,
  ): Promise<SplitwiseInspectResponse> => {
    const formData = new FormData();
    formData.append('file', file);
    const res = await safeFetch(
      `/api/groups/${encodeURIComponent(groupId)}/imports/splitwise/inspect`,
      {
        method: 'POST',
        body: formData,
        credentials: 'same-origin',
        cache: 'no-store',
        signal,
      },
    );
    if (!res.ok) {
      throw await readApiError(res, `Splitwise JSON inspect failed (HTTP ${res.status})`);
    }
    return (await res.json()) as SplitwiseInspectResponse;
  },

  parseSplitwiseJSON: async (
    groupId: string,
    params: {
      file: File;
      splitwiseGroupId: number;
      friendUserIds?: number[];
      memberMappings: Record<string, SplitwiseMemberMappingAction>;
      dateFrom?: string;
      dateTo?: string;
      includeSettlements: boolean;
      includeOpeningBalance: boolean;
    },
    signal?: AbortSignal,
  ): Promise<SplitwiseParseResponse> => {
    const formData = new FormData();
    formData.append('file', params.file);
    formData.append('splitwise_group_id', String(params.splitwiseGroupId));
    if (params.friendUserIds && params.friendUserIds.length > 0) {
      formData.append('friend_user_ids_json', JSON.stringify(params.friendUserIds));
    }
    formData.append('member_mappings_json', JSON.stringify(params.memberMappings));
    if (params.dateFrom?.trim()) {
      formData.append('date_from', params.dateFrom.trim());
    }
    if (params.dateTo?.trim()) {
      formData.append('date_to', params.dateTo.trim());
    }
    formData.append('include_settlements', params.includeSettlements ? 'true' : 'false');
    formData.append('include_opening_balance', params.includeOpeningBalance ? 'true' : 'false');
    const res = await safeFetch(
      `/api/groups/${encodeURIComponent(groupId)}/imports/splitwise/parse`,
      {
        method: 'POST',
        body: formData,
        credentials: 'same-origin',
        cache: 'no-store',
        signal,
      },
    );
    if (!res.ok) {
      throw await readApiError(res, `Splitwise JSON import failed (HTTP ${res.status})`);
    }
    const raw = (await res.json()) as {
      draft: RawImportDraftDTO;
      balance_preview: SplitwiseBalancePreview;
    };
    return {
      draft: normImportDraft(raw.draft),
      balance_preview: raw.balance_preview,
    };
  },

  listImportDrafts: async (
    groupId?: string,
    includeCleared = false,
    signal?: AbortSignal,
  ): Promise<{ drafts: ImportDraftSummaryDTO[] }> => {
    const qs = new URLSearchParams();
    if (groupId && groupId.trim()) {
      qs.set('group_id', groupId.trim());
    }
    if (includeCleared) {
      qs.set('include_cleared', 'true');
    }
    const suffix = qs.toString() ? `?${qs.toString()}` : '';
    const res = await request<RawListImportDraftsResponse>(
      `/api/import-drafts${suffix}`,
      { signal },
    );
    return { drafts: (res.drafts ?? []).map(normImportDraftSummary) };
  },

  getImportDraft: async (draftId: string, signal?: AbortSignal): Promise<ImportDraftDTO> =>
    normImportDraft(
      await request<RawImportDraftDTO>(
        `/api/import-drafts/${encodeURIComponent(draftId)}`,
        { signal },
      ),
    ),

  updateImportDraftRow: async (
    draftId: string,
    rowId: string,
    payload: UpdateImportDraftRowInput,
    signal?: AbortSignal,
  ): Promise<ImportDraftDTO> =>
    normImportDraft(
      await request<RawImportDraftDTO>(
        `/api/import-drafts/${encodeURIComponent(draftId)}/rows/${encodeURIComponent(rowId)}`,
        { method: 'PATCH', body: payload, signal },
      ),
    ),

  deleteImportDraftRow: async (
    draftId: string,
    rowId: string,
    signal?: AbortSignal,
  ): Promise<ImportDraftDTO> =>
    normImportDraft(
      await request<RawImportDraftDTO>(
        `/api/import-drafts/${encodeURIComponent(draftId)}/rows/${encodeURIComponent(rowId)}`,
        { method: 'DELETE', signal },
      ),
    ),

  commitImportDraft: async (
    draftId: string,
    signal?: AbortSignal,
  ): Promise<CommitImportDraftResponse> => {
    const raw = await request<RawCommitImportDraftResponse>(
      `/api/import-drafts/${encodeURIComponent(draftId)}/commit`,
      { method: 'POST', signal },
    );
    return {
      ...raw,
      draft: normImportDraft(raw.draft),
      committed_expenses: (raw.committed_expenses ?? []).map(normExpenseDetail),
      replaced_expenses: (raw.replaced_expenses ?? []).map(normExpenseDetail),
      committed_refunds: (raw.committed_refunds ?? []).map(normRefund),
      committed_settlements: raw.committed_settlements ?? [],
    };
  },

  deleteImportDraft: (draftId: string, signal?: AbortSignal) =>
    request<components['schemas']['OkOutputBody']>(
      `/api/import-drafts/${encodeURIComponent(draftId)}`,
      { method: 'DELETE', signal },
    ),
};
