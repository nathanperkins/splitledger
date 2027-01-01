import { request } from './http.ts';
import { normExpenseDetail, normRecurringRule } from './normalizers.ts';
import type {
  ConfirmRecurringInput,
  CreateRecurringInput,
  ExpenseDetailDTO,
  LinkableExpensesResult,
  ListRecurringResponse,
  RawBulkAttachExpensesResponse,
  RawBulkDetachExpensesResponse,
  RawConfirmRecurringResponse,
  RawListLinkableExpensesResponse,
  RawListRecurringResponse,
  RawRecurringExpenseLinkResponse,
  RawRecurringRuleDetailDTO,
  RawRecurringRuleDTO,
  RawRecurringRuleWrappedResponse,
  RecurringRuleDetailDTO,
  RecurringRuleDTO,
  UpdateRecurringInput,
} from './types.ts';

export const recurringApi = {
  listRecurring: async (groupId: string, signal?: AbortSignal): Promise<ListRecurringResponse> => {
    const raw = await request<RawListRecurringResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/recurring`,
      { signal },
    );
    return {
      rules: (raw.rules ?? []).map(normRecurringRule),
      due_suggestions: (raw.due_suggestions ?? []).map(normRecurringRule),
    };
  },

  getRecurringRule: async (
    groupId: string,
    ruleId: string,
    signal?: AbortSignal,
  ): Promise<RecurringRuleDetailDTO> => {
    const raw = await request<RawRecurringRuleDetailDTO>(
      `/api/groups/${encodeURIComponent(groupId)}/recurring/${encodeURIComponent(ruleId)}`,
      { signal },
    );
    return {
      rule: normRecurringRule(raw.rule),
      instances: raw.instances ?? [],
      stats: raw.stats,
    };
  },

  createRecurringRule: async (
    groupId: string,
    body: CreateRecurringInput,
  ): Promise<RecurringRuleDTO> => {
    const raw = await request<RawRecurringRuleDTO>(
      `/api/groups/${encodeURIComponent(groupId)}/recurring`,
      { method: 'POST', body },
    );
    return normRecurringRule(raw);
  },

  updateRecurringRule: async (
    groupId: string,
    ruleId: string,
    body: UpdateRecurringInput,
  ): Promise<{ rule: RecurringRuleDTO }> => {
    const raw = await request<RawRecurringRuleWrappedResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/recurring/${encodeURIComponent(ruleId)}`,
      { method: 'PATCH', body },
    );
    return { rule: normRecurringRule(raw.rule) };
  },

  listLinkableExpenses: async (
    groupId: string,
    ruleId: string,
    q?: string,
    signal?: AbortSignal,
  ): Promise<LinkableExpensesResult> => {
    const params = new URLSearchParams();
    if (q && q.trim()) {
      params.set('q', q.trim());
    }
    const qs = params.toString();
    const raw = await request<RawListLinkableExpensesResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/recurring/${encodeURIComponent(ruleId)}/linkable-expenses${qs ? `?${qs}` : ''}`,
      { signal },
    );
    const expenses = raw.expenses ?? [];
    const hasMore = Boolean(raw.has_more ?? raw.truncated);
    return {
      expenses,
      hasMore,
      truncated: Boolean(raw.truncated ?? raw.has_more),
      totalCount: raw.total_count ?? expenses.length,
    };
  },

  attachExpenseToRecurring: async (
    groupId: string,
    ruleId: string,
    expenseId: string,
  ): Promise<{ expense: ExpenseDetailDTO; rule: RecurringRuleDTO }> => {
    const raw = await request<RawRecurringExpenseLinkResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/recurring/${encodeURIComponent(ruleId)}/expenses`,
      { method: 'POST', body: { expense_id: expenseId } },
    );
    return {
      expense: normExpenseDetail(raw.expense),
      rule: normRecurringRule(raw.rule),
    };
  },

  bulkAttachExpensesToRecurring: async (
    groupId: string,
    ruleId: string,
    expenseIds: string[],
  ): Promise<{
    rule: RecurringRuleDTO;
    linked_count: number;
    reassigned_count: number;
    linked_ids: string[];
  }> => {
    const raw = await request<RawBulkAttachExpensesResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/recurring/${encodeURIComponent(ruleId)}/links`,
      { method: 'POST', body: { expense_ids: expenseIds } },
    );
    return {
      rule: normRecurringRule(raw.rule),
      linked_count: raw.linked_count ?? 0,
      reassigned_count: raw.reassigned_count ?? 0,
      linked_ids: raw.linked_ids ?? [],
    };
  },

  detachExpenseFromRecurring: async (
    groupId: string,
    ruleId: string,
    expenseId: string,
  ): Promise<{ expense: ExpenseDetailDTO; rule: RecurringRuleDTO }> => {
    const raw = await request<RawRecurringExpenseLinkResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/recurring/${encodeURIComponent(ruleId)}/expenses/${encodeURIComponent(expenseId)}`,
      { method: 'DELETE' },
    );
    return {
      expense: normExpenseDetail(raw.expense),
      rule: normRecurringRule(raw.rule),
    };
  },

  bulkDetachExpensesFromRecurring: async (
    groupId: string,
    ruleId: string,
    expenseIds: string[],
  ): Promise<{
    rule: RecurringRuleDTO;
    unlinked_count: number;
    unlinked_ids: string[];
  }> => {
    const raw = await request<RawBulkDetachExpensesResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/recurring/${encodeURIComponent(ruleId)}/unlinks`,
      { method: 'POST', body: { expense_ids: expenseIds } },
    );
    return {
      rule: normRecurringRule(raw.rule),
      unlinked_count: raw.unlinked_count ?? 0,
      unlinked_ids: raw.unlinked_ids ?? [],
    };
  },

  confirmRecurring: async (
    groupId: string,
    ruleId: string,
    body: ConfirmRecurringInput,
  ): Promise<{ expense: ExpenseDetailDTO; rule: RecurringRuleDTO }> => {
    const raw = await request<RawConfirmRecurringResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/recurring/${encodeURIComponent(ruleId)}/confirm`,
      { method: 'POST', body },
    );
    return {
      expense: normExpenseDetail(raw.expense),
      rule: normRecurringRule(raw.rule),
    };
  },

  skipRecurring: async (
    groupId: string,
    ruleId: string,
    expectedRunDate: string,
  ): Promise<{ rule: RecurringRuleDTO }> => {
    const raw = await request<RawRecurringRuleWrappedResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/recurring/${encodeURIComponent(ruleId)}/skip`,
      {
        method: 'POST',
        body: { expected_run_date: expectedRunDate },
      },
    );
    return { rule: normRecurringRule(raw.rule) };
  },

  stopRecurring: async (groupId: string, ruleId: string): Promise<{ rule: RecurringRuleDTO }> => {
    const raw = await request<RawRecurringRuleWrappedResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/recurring/${encodeURIComponent(ruleId)}`,
      { method: 'DELETE' },
    );
    return { rule: normRecurringRule(raw.rule) };
  },

  resumeRecurring: async (
    groupId: string,
    ruleId: string,
    payload: { next_run_date?: string; day_of_month?: number; amount_minor?: number } = {},
  ): Promise<{ rule: RecurringRuleDTO }> => {
    const raw = await request<RawRecurringRuleWrappedResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/recurring/${encodeURIComponent(ruleId)}/resume`,
      { method: 'POST', body: payload },
    );
    return { rule: normRecurringRule(raw.rule) };
  },
};
