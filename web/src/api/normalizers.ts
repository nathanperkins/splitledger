import { buildCategoryIconsMap } from '../lib/categories.ts';
import type {
  ImportDraftDTO,
  ImportDraftRowDTO,
  ImportDraftSummaryDTO,
  RawImportDraftDTO,
  RawImportDraftRowDTO,
  RawImportDraftSummaryDTO,
  RawSplitwiseInspectResponse,
  SplitwiseInspectResponse,
} from './importTypes.ts';
import type {
  DefaultSplitConfigDTO,
  EditPreviewResponse,
  ExpenseDetailDTO,
  GroupBudgetsStatusDTO,
  GroupDetailDTO,
  GroupSummaryDTO,
  LedgerResponse,
  RawDefaultSplitConfigDTO,
  RawEditPreviewResponse,
  RawExpenseDetailDTO,
  RawGroupBudgetsStatusDTO,
  RawGroupDetailDTO,
  RawGroupSummaryDTO,
  RawLedgerResponse,
  RawReactionGroupDTO,
  RawRecurringRuleDTO,
  RawRefundableItemDTO,
  RawRefundDTO,
  RawSettlementCheckpointDetailResponse,
  RawSpendingSummaryDTO,
  RawSpendingTagsResponseDTO,
  RawSpendingTrendsDTO,
  RawSpendingWrappedDTO,
  ReactionGroupDTO,
  RecurringRuleDTO,
  RefundableItemDTO,
  RefundDTO,
  SettlementCheckpointDetailResponse,
  SpendingSummaryDTO,
  SpendingTagsResponseDTO,
  SpendingTrendsDTO,
  SpendingWrappedDTO,
} from './types.ts';

export const normReactions = (raw: RawReactionGroupDTO[] | null | undefined): ReactionGroupDTO[] =>
  (raw ?? []).map((r) => ({
    ...r,
    user_ids: r.user_ids ?? [],
    user_names: r.user_names ?? [],
  }));

export const normDefaultSplitConfig = (raw: RawDefaultSplitConfigDTO): DefaultSplitConfigDTO => ({
  ...raw,
  participants: raw.participants ?? undefined,
});

export const normGroupSummary = (raw: RawGroupSummaryDTO): GroupSummaryDTO => {
  const categories = raw.categories && raw.categories.length > 0 ? raw.categories : ['Other'];
  return {
    ...raw,
    default_split_config: normDefaultSplitConfig(raw.default_split_config),
    categories,
    category_icons: buildCategoryIconsMap(categories, raw.category_icons),
  };
};

export const normGroupDetail = (raw: RawGroupDetailDTO): GroupDetailDTO => {
  const categories = raw.categories && raw.categories.length > 0 ? raw.categories : ['Other'];
  return {
    ...raw,
    default_split_config: normDefaultSplitConfig(raw.default_split_config),
    categories,
    category_icons: buildCategoryIconsMap(categories, raw.category_icons),
    members: raw.members ?? [],
  };
};

export const normRefund = (raw: RawRefundDTO): RefundDTO => ({
  ...raw,
  refunded_items: raw.refunded_items ?? [],
  credited_by_user: raw.credited_by_user ?? {},
  receipt_attachments: raw.receipt_attachments ?? [],
});

export const normRefundableItem = (raw: RawRefundableItemDTO): RefundableItemDTO => ({
  ...raw,
  assigned_user_ids: raw.assigned_user_ids ?? [],
});

export const normWrapped = (
  raw: RawSpendingWrappedDTO | undefined,
): SpendingWrappedDTO | undefined =>
  raw
    ? {
        ...raw,
        by_member: raw.by_member ?? undefined,
      }
    : undefined;

export const normGroupBudgets = (raw: RawGroupBudgetsStatusDTO): GroupBudgetsStatusDTO => ({
  ...raw,
  categories: raw.categories ?? [],
  available_categories: raw.available_categories ?? [],
});

export const normSpending = (raw: RawSpendingSummaryDTO): SpendingSummaryDTO => ({
  ...raw,
  available_categories: raw.available_categories ?? [],
  available_tags: raw.available_tags ?? [],
  by_category: raw.by_category ?? [],
  by_tag: raw.by_tag ?? [],
  top_merchants: raw.top_merchants ?? [],
  insights: raw.insights
    ? {
        ...raw.insights,
        category_movers: raw.insights.category_movers ?? undefined,
      }
    : undefined,
  daily_net: raw.daily_net ?? undefined,
  wrapped: normWrapped(raw.wrapped),
  trends: raw.trends ?? [],
  items: raw.items
    ? raw.items.map((item) => ({
        ...item,
        tags: item.tags ?? [],
      }))
    : undefined,
});

export const normSpendingTrends = (raw: RawSpendingTrendsDTO): SpendingTrendsDTO => ({
  ...raw,
  points: raw.points ?? [],
});

export const normSpendingTags = (raw: RawSpendingTagsResponseDTO): SpendingTagsResponseDTO => ({
  ...raw,
  tags: raw.tags ?? [],
  wrapped: normWrapped(raw.wrapped),
  by_category: raw.by_category ?? [],
  by_member: raw.by_member ?? [],
  items: raw.items
    ? raw.items.map((item) => ({
        ...item,
        tags: item.tags ?? [],
      }))
    : undefined,
});

export const normSettlementDetail = (
  raw: RawSettlementCheckpointDetailResponse,
): SettlementCheckpointDetailResponse => ({
  ...raw,
  payments: raw.payments ?? [],
  expenses: (raw.expenses ?? []).map((e) => ({ ...e, tags: e.tags ?? [] })),
  refunds: (raw.refunds ?? []).map((r) => ({ ...r, tags: r.tags ?? [] })),
  adjustments: (raw.adjustments ?? []).map((a) => ({ ...a, tags: a.tags ?? [] })),
  spending: {
    ...raw.spending,
    available_categories: raw.spending?.available_categories ?? [],
    available_tags: raw.spending?.available_tags ?? [],
    by_category: raw.spending?.by_category ?? [],
    by_tag: raw.spending?.by_tag ?? [],
  },
});

export const normRecurringRule = (raw: RawRecurringRuleDTO): RecurringRuleDTO => ({
  ...raw,
  tags: raw.tags ?? [],
});

export const normLedger = (raw: RawLedgerResponse): LedgerResponse => ({
  ...raw,
  balances: raw.balances ?? [],
  simplified_transfers: raw.simplified_transfers ?? [],
  due_recurring: (raw.due_recurring ?? []).map(normRecurringRule),
  open_expenses: (raw.open_expenses ?? []).map((e) => ({
    ...e,
    tags: e.tags ?? [],
    reactions: normReactions(e.reactions),
    splits: e.splits ?? [],
  })),
  open_refunds: (raw.open_refunds ?? []).map(normRefund),
  open_adjustments: raw.open_adjustments ?? [],
  open_settlements: raw.open_settlements ?? [],
  checkpoints: raw.checkpoints ?? [],
  settled_items: (raw.settled_items ?? []).map((s) => ({
    ...s,
    tags: s.tags ?? [],
    reactions: normReactions(s.reactions),
  })),
  settled_refunds: (raw.settled_refunds ?? []).map((sr) => ({
    ...sr,
    credited_by_user: sr.credited_by_user ?? {},
  })),
  settled_settlements: raw.settled_settlements ?? [],
  settled_adjustments: raw.settled_adjustments ?? [],
  settled_has_more: Boolean(raw.settled_has_more),
  settled_cycles: raw.settled_cycles ?? [],
  chronological_has_more: Boolean(raw.chronological_has_more),
});

export const normExpenseDetail = (raw: RawExpenseDetailDTO): ExpenseDetailDTO => ({
  ...raw,
  tags: raw.tags ?? [],
  splits: raw.splits ?? [],
  items: (raw.items ?? []).map((it) => ({
    ...it,
    assigned_user_ids: it.assigned_user_ids ?? [],
  })),
  comments: (raw.comments ?? []).map((c) => ({
    ...c,
    reactions: normReactions(c.reactions),
  })),
  reactions: normReactions(raw.reactions),
  adjustments: raw.adjustments ?? [],
  history: raw.history ?? [],
  refunds: (raw.refunds ?? []).map(normRefund),
  refundable_items: (raw.refundable_items ?? []).map(normRefundableItem),
  settled_participant_names: raw.settled_participant_names ?? undefined,
  open_participant_names: raw.open_participant_names ?? undefined,
  receipt_attachments: raw.receipt_attachments ?? [],
});

export const normPreview = (raw: RawEditPreviewResponse): EditPreviewResponse => ({
  ...raw,
  updated_splits: raw.updated_splits ?? [],
  previews: raw.previews ?? [],
});

export const normImportDraftSummary = (raw: RawImportDraftSummaryDTO): ImportDraftSummaryDTO => ({
  ...raw,
  warnings: raw.warnings ?? [],
});

export const normImportDraftRow = (raw: RawImportDraftRowDTO): ImportDraftRowDTO => ({
  ...raw,
  tags: raw.tags ?? [],
  metadata: raw.metadata ?? {},
  split_config: {
    ...raw.split_config,
    participants: raw.split_config?.participants ?? undefined,
  },
});

export const normImportDraft = (raw: RawImportDraftDTO): ImportDraftDTO => ({
  ...raw,
  warnings: raw.warnings ?? [],
  pending_stubs: raw.pending_stubs ?? undefined,
  rows: (raw.rows ?? []).map(normImportDraftRow),
});

export const normSplitwiseInspect = (
  raw: RawSplitwiseInspectResponse,
): SplitwiseInspectResponse => ({
  ...raw,
  groups: (raw.groups ?? []).map((g) => ({
    ...g,
    members: g.members ?? [],
  })),
});
