import { request } from './http.ts';
import { normGroupDetail, normGroupSummary } from './normalizers.ts';
import type { components } from './schema';
import type {
  CreateGroupInput,
  GroupDetailDTO,
  GroupInviteCreatedDTO,
  GroupSuggestionsResponse,
  InvitePreviewDTO,
  RawGroupDetailDTO,
  RawGroupSuggestionsResponse,
  RawGroupSummaryDTO,
  RawTagSuggestResponse,
  TagSuggestResponse,
  UpdateDefaultSplitInput,
  UpdateGroupInput,
} from './types.ts';

export const groupsApi = {
  listGroups: async (signal?: AbortSignal) => {
    const res = await request<{ groups: RawGroupSummaryDTO[] | null }>('/api/groups', {
      signal,
    });
    return { groups: (res.groups ?? []).map(normGroupSummary) };
  },

  createGroup: async (body: CreateGroupInput) =>
    normGroupDetail(await request<RawGroupDetailDTO>('/api/groups', { method: 'POST', body })),

  getGroup: async (groupId: string, signal?: AbortSignal) =>
    normGroupDetail(
      await request<RawGroupDetailDTO>(`/api/groups/${encodeURIComponent(groupId)}`, {
        signal,
      }),
    ),

  updateGroup: async (groupId: string, body: UpdateGroupInput) =>
    normGroupDetail(
      await request<RawGroupDetailDTO>(`/api/groups/${encodeURIComponent(groupId)}`, {
        method: 'PATCH',
        body,
      }),
    ),

  updateDefaultSplit: async (groupId: string, body: UpdateDefaultSplitInput) =>
    normGroupDetail(
      await request<RawGroupDetailDTO>(`/api/groups/${encodeURIComponent(groupId)}/default-split`, {
        method: 'PATCH',
        body,
      }),
    ),

  addGroupMember: async (groupId: string, body: { user_id?: string; email?: string }) =>
    normGroupDetail(
      await request<RawGroupDetailDTO>(`/api/groups/${encodeURIComponent(groupId)}/members`, {
        method: 'POST',
        body,
      }),
    ),

  previewMergeStubMember: async (groupId: string, stubUserId: string) =>
    request<components['schemas']['MergeStubSummaryDTO']>(
      `/api/groups/${encodeURIComponent(groupId)}/members/${encodeURIComponent(stubUserId)}/merge-preview`,
    ),

  mergeStubMember: async (
    groupId: string,
    body: { stub_user_id: string; target_user_id: string },
  ) => {
    const res = await request<{
      group: RawGroupDetailDTO;
      summary: components['schemas']['MergeStubSummaryDTO'];
    }>(`/api/groups/${encodeURIComponent(groupId)}/members/merge`, {
      method: 'POST',
      body,
    });
    return {
      group: normGroupDetail(res.group),
      summary: res.summary,
    };
  },

  suggestTags: async (
    groupId: string,
    description: string,
    signal?: AbortSignal,
    payee?: string,
  ): Promise<TagSuggestResponse> => {
    const qs = new URLSearchParams();
    if (payee?.trim()) {
      qs.set('payee', payee.trim());
    }
    if (description.trim()) {
      qs.set('description', description.trim());
    }
    const raw = await request<RawTagSuggestResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/tags/suggest?${qs.toString()}`,
      { signal },
    );
    return { ...raw, tags: raw.tags ?? [] };
  },

  getGroupSuggestions: async (
    groupId: string,
    signal?: AbortSignal,
  ): Promise<GroupSuggestionsResponse> => {
    const raw = await request<RawGroupSuggestionsResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/suggestions`,
      { signal },
    );
    return {
      ...raw,
      tags: raw.tags ?? [],
      metadata_keys: raw.metadata_keys ?? [],
      payees: raw.payees ?? [],
      descriptions: raw.descriptions ?? [],
      payee_descriptions: Object.fromEntries(
        Object.entries(raw.payee_descriptions ?? {}).map(([k, v]) => [k, v ?? []]),
      ),
    };
  },

  createGroupInvite: (groupId: string) =>
    request<GroupInviteCreatedDTO>(`/api/groups/${encodeURIComponent(groupId)}/invites`, {
      method: 'POST',
    }),

  getInvite: (token: string, signal?: AbortSignal) =>
    request<InvitePreviewDTO>(`/api/invites/${encodeURIComponent(token)}`, {
      signal,
    }),

  acceptInvite: async (token: string): Promise<{ group: GroupDetailDTO }> => {
    const raw = await request<components['schemas']['AcceptInviteOutputBody']>(
      `/api/invites/${encodeURIComponent(token)}/accept`,
      { method: 'POST' },
    );
    return { group: normGroupDetail(raw.group) };
  },
};
