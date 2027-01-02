import { request } from './http.ts';
import { normExpenseDetail, normPreview, normReactions, normRefund } from './normalizers.ts';
import type {
  AIReviewExpenseInput,
  AIReviewExpenseResponse,
  BulkUpdateExpensesInput,
  BulkUpdateExpensesResult,
  CheckDuplicatesInput,
  CheckDuplicatesResponse,
  ConvertExpenseToRefundInput,
  ConvertExpenseToRefundResponse,
  ConvertRefundCandidatesResponse,
  CreateExpenseInput,
  CreateRefundInput,
  ExpenseEditFields,
  FXRateResponse,
  PatchRefundInput,
  RawAIReviewExpenseResponse,
  RawBulkUpdateExpensesResponse,
  RawCheckDuplicatesResponse,
  RawConvertExpenseToRefundResponse,
  RawConvertRefundCandidatesResponse,
  RawEditPreviewResponse,
  RawExpenseCommentDTO,
  RawExpenseDetailDTO,
  RawReactionGroupDTO,
  RawRefundDTO,
  RefundDTO,
} from './types.ts';

export const expensesApi = {
  checkDuplicates: async (
    groupId: string,
    body: CheckDuplicatesInput,
    signal?: AbortSignal,
  ): Promise<CheckDuplicatesResponse> => {
    const raw = await request<RawCheckDuplicatesResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/expenses/check-duplicates`,
      { method: 'POST', body, signal },
    );
    return { ...raw, matches: raw.matches ?? [] };
  },

  aiReviewExpense: async (
    groupId: string,
    body: AIReviewExpenseInput,
    signal?: AbortSignal,
  ): Promise<AIReviewExpenseResponse> => {
    const raw = await request<RawAIReviewExpenseResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/expenses/ai-review`,
      { method: 'POST', body, signal },
    );
    return {
      status: raw.status,
      summary: raw.summary ?? '',
      duplicates: raw.duplicates ?? [],
      matches: raw.matches ?? [],
      proposed_changes: raw.proposed_changes ?? [],
    };
  },

  createExpense: async (groupId: string, body: CreateExpenseInput, idempotencyKey?: string) =>
    normExpenseDetail(
      await request<RawExpenseDetailDTO>(`/api/groups/${encodeURIComponent(groupId)}/expenses`, {
        method: 'POST',
        body,
        headers: idempotencyKey ? { 'Idempotency-Key': idempotencyKey } : undefined,
      }),
    ),

  getExpense: async (groupId: string, expenseId: string, signal?: AbortSignal) =>
    normExpenseDetail(
      await request<RawExpenseDetailDTO>(
        `/api/groups/${encodeURIComponent(groupId)}/expenses/${encodeURIComponent(expenseId)}`,
        { signal },
      ),
    ),

  previewEditExpense: async (
    groupId: string,
    expenseId: string,
    body: ExpenseEditFields,
    signal?: AbortSignal,
  ) =>
    normPreview(
      await request<RawEditPreviewResponse>(
        `/api/groups/${encodeURIComponent(groupId)}/expenses/${encodeURIComponent(expenseId)}/preview-edit`,
        { method: 'POST', body, signal },
      ),
    ),

  updateExpense: async (groupId: string, expenseId: string, body: ExpenseEditFields) =>
    normExpenseDetail(
      await request<RawExpenseDetailDTO>(
        `/api/groups/${encodeURIComponent(groupId)}/expenses/${encodeURIComponent(expenseId)}`,
        { method: 'PATCH', body },
      ),
    ),

  bulkUpdateExpenses: async (
    groupId: string,
    body: BulkUpdateExpensesInput,
  ): Promise<BulkUpdateExpensesResult> => {
    const raw = await request<RawBulkUpdateExpensesResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/expenses/bulk`,
      { method: 'PATCH', body },
    );
    return {
      updated_count: raw.updated_count ?? 0,
      skipped_count: raw.skipped_count ?? 0,
      updated_ids: raw.updated_ids ?? [],
    };
  },

  deleteExpense: async (groupId: string, expenseId: string) =>
    normExpenseDetail(
      await request<RawExpenseDetailDTO>(
        `/api/groups/${encodeURIComponent(groupId)}/expenses/${encodeURIComponent(expenseId)}`,
        { method: 'DELETE' },
      ),
    ),

  restoreExpense: async (groupId: string, expenseId: string) =>
    normExpenseDetail(
      await request<RawExpenseDetailDTO>(
        `/api/groups/${encodeURIComponent(groupId)}/expenses/${encodeURIComponent(expenseId)}/restore`,
        { method: 'POST' },
      ),
    ),

  createComment: async (groupId: string, expenseId: string, body: string) => {
    const raw = await request<RawExpenseCommentDTO>(
      `/api/groups/${encodeURIComponent(groupId)}/expenses/${encodeURIComponent(expenseId)}/comments`,
      { method: 'POST', body: { body } },
    );
    return { ...raw, reactions: normReactions(raw.reactions) };
  },

  addReaction: async (
    groupId: string,
    entityType: 'expense' | 'comment',
    entityId: string,
    emoji: string,
  ) => {
    const raw = await request<{
      entity_type: string;
      entity_id: string;
      reactions: RawReactionGroupDTO[] | null;
    }>(`/api/groups/${encodeURIComponent(groupId)}/reactions`, {
      method: 'POST',
      body: { entity_type: entityType, entity_id: entityId, emoji },
    });
    return { ...raw, reactions: normReactions(raw.reactions) };
  },

  removeReaction: async (
    groupId: string,
    entityType: 'expense' | 'comment',
    entityId: string,
    emoji: string,
  ) => {
    const raw = await request<{
      entity_type: string;
      entity_id: string;
      reactions: RawReactionGroupDTO[] | null;
    }>(`/api/groups/${encodeURIComponent(groupId)}/reactions`, {
      method: 'DELETE',
      body: { entity_type: entityType, entity_id: entityId, emoji },
    });
    return { ...raw, reactions: normReactions(raw.reactions) };
  },

  createRefund: async (
    groupId: string,
    expenseId: string,
    body: CreateRefundInput,
  ): Promise<RefundDTO> =>
    normRefund(
      await request<RawRefundDTO>(
        `/api/groups/${encodeURIComponent(groupId)}/expenses/${encodeURIComponent(expenseId)}/refunds`,
        { method: 'POST', body },
      ),
    ),

  updateRefund: async (
    groupId: string,
    refundId: string,
    body: PatchRefundInput,
  ): Promise<RefundDTO> =>
    normRefund(
      await request<RawRefundDTO>(
        `/api/groups/${encodeURIComponent(groupId)}/refunds/${encodeURIComponent(refundId)}`,
        { method: 'PATCH', body },
      ),
    ),

  deleteRefund: async (groupId: string, refundId: string): Promise<RefundDTO> =>
    normRefund(
      await request<RawRefundDTO>(
        `/api/groups/${encodeURIComponent(groupId)}/refunds/${encodeURIComponent(refundId)}`,
        { method: 'DELETE' },
      ),
    ),

  restoreRefund: async (groupId: string, refundId: string): Promise<RefundDTO> =>
    normRefund(
      await request<RawRefundDTO>(
        `/api/groups/${encodeURIComponent(groupId)}/refunds/${encodeURIComponent(refundId)}/restore`,
        { method: 'POST' },
      ),
    ),

  listConvertToRefundCandidates: async (
    groupId: string,
    expenseId: string,
    params: { q?: string; oppositePayer?: boolean; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<ConvertRefundCandidatesResponse> => {
    const qs = new URLSearchParams();
    if (params.q && params.q.trim()) {
      qs.set('q', params.q.trim());
    }
    if (params.oppositePayer !== undefined) {
      qs.set('opposite_payer', String(params.oppositePayer));
    }
    if (params.limit && params.limit > 0) {
      qs.set('limit', String(params.limit));
    }
    const suffix = qs.toString() ? `?${qs.toString()}` : '';
    const raw = await request<RawConvertRefundCandidatesResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/expenses/${encodeURIComponent(expenseId)}/convert-to-refund/candidates${suffix}`,
      { signal },
    );
    return {
      ...raw,
      reverse_ineligible_reasons: raw.reverse_ineligible_reasons ?? [],
      candidates: (raw.candidates ?? []).map((c) => ({
        ...c,
        warnings: c.warnings ?? [],
        signals: c.signals ?? [],
      })),
    };
  },

  convertExpenseToRefund: async (
    groupId: string,
    expenseId: string,
    body: ConvertExpenseToRefundInput,
    signal?: AbortSignal,
  ): Promise<ConvertExpenseToRefundResponse> => {
    const raw = await request<RawConvertExpenseToRefundResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/expenses/${encodeURIComponent(expenseId)}/convert-to-refund`,
      { method: 'POST', body, signal },
    );
    return {
      ...raw,
      refund: raw.refund ? normRefund(raw.refund) : undefined,
      credited_by_user: raw.credited_by_user ?? {},
      checkpoint_ids: raw.checkpoint_ids ?? [],
      warnings: raw.warnings ?? [],
    };
  },

  getFxRate: (
    base: string,
    quote: string,
    date?: string,
    signal?: AbortSignal,
  ): Promise<FXRateResponse> => {
    const qs = new URLSearchParams({
      base: base.trim().toUpperCase(),
      quote: quote.trim().toUpperCase(),
    });
    if (date && date.trim()) {
      qs.set('date', date.trim());
    }
    return request<FXRateResponse>(`/api/fx/rate?${qs.toString()}`, { signal });
  },
};
