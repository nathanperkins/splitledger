import type { components } from './schema';
import { buildCategoryIconsMap } from '../lib/categories';

type RawGroupSummaryDTO = components['schemas']['GroupSummaryDTO'];
type RawGroupDetailDTO = components['schemas']['GroupDetailDTO'];
type RawLedgerResponse = components['schemas']['LedgerResponse'];
type RawOpenExpenseSummaryDTO = components['schemas']['OpenExpenseSummaryDTO'];
type RawSettledItemDTO = components['schemas']['SettledItemDTO'];
type RawExpenseDetailDTO = components['schemas']['ExpenseDetailDTO'];
type RawExpenseItemDTO = components['schemas']['ExpenseItemDTO'];
type RawExpenseCommentDTO = components['schemas']['ExpenseCommentDTO'];
type RawReactionGroupDTO = components['schemas']['ReactionGroupDTO'];
type RawEditPreviewResponse = components['schemas']['EditPreviewResponse'];
type RawTagSuggestResponse = components['schemas']['TagSuggestOutputBody'];
type RawGroupSuggestionsResponse = components['schemas']['GroupSuggestionsResponse'];
type RawCreateSettlementResponse = components['schemas']['CreateSettlementOutputBody'];
type RawRefundDTO = components['schemas']['RefundDTO'];
type RawRefundableItemDTO = components['schemas']['RefundableItemDTO'];
type RawConvertRefundCandidateDTO = components['schemas']['ConvertRefundCandidateDTO'];
type RawConvertRefundCandidatesResponse = components['schemas']['ConvertRefundCandidatesResponse'];
type RawConvertExpenseToRefundResponse = components['schemas']['ConvertExpenseToRefundResponse'];
type RawSettledRefundDTO = components['schemas']['SettledRefundDTO'];
type RawSpendingItemDTO = components['schemas']['SpendingItemDTO'];
type RawSpendingSummaryDTO = components['schemas']['SpendingSummaryDTO'];
type RawSpendingTrendsDTO = components['schemas']['SpendingTrendsDTO'];
type RawSpendingTagsResponseDTO = components['schemas']['SpendingTagsResponseDTO'];
type RawGroupBudgetsStatusDTO = components['schemas']['GroupBudgetsStatusDTO'];
type RawBudgetStatusRowDTO = components['schemas']['BudgetStatusRowDTO'];
type RawPutGroupBudgetsBody = components['schemas']['PutGroupBudgetsBody'];
type RawSettlementCheckpointDetailResponse =
  components['schemas']['SettlementCheckpointDetailResponse'];
type RawSettlementDetailExpenseDTO =
  components['schemas']['SettlementDetailExpenseDTO'];
type RawSettlementDetailRefundDTO =
  components['schemas']['SettlementDetailRefundDTO'];
type RawSettlementDetailAdjustmentDTO =
  components['schemas']['SettlementDetailAdjustmentDTO'];
type RawSettlementCycleSpendingDTO =
  components['schemas']['SettlementCycleSpendingDTO'];
type RawRecurringRuleDTO = components['schemas']['RecurringRuleDTO'];
type RawRecurringInstanceDTO = components['schemas']['RecurringInstanceDTO'];
type RawRecurringStatsDTO = components['schemas']['RecurringStatsDTO'];
type RawRecurringRuleDetailDTO = components['schemas']['RecurringRuleDetailDTO'];
type RawLinkableExpenseDTO = components['schemas']['LinkableExpenseDTO'];
type RawListRecurringResponse = components['schemas']['ListRecurringOutputBody'];
type RawListLinkableExpensesResponse = components['schemas']['ListLinkableExpensesOutputBody'];
type RawRecurringExpenseLinkResponse = components['schemas']['RecurringExpenseLinkOutputBody'];
type RawBulkAttachExpensesResponse = components['schemas']['BulkAttachExpensesToRecurringOutputBody'];
type RawBulkDetachExpensesResponse = components['schemas']['BulkDetachExpensesFromRecurringOutputBody'];
type RawBulkUpdateExpensesResponse = components['schemas']['BulkUpdateExpensesOutputBody'];
type RawConfirmRecurringResponse = components['schemas']['ConfirmRecurringOutputBody'];
type RawRecurringRuleWrappedResponse = components['schemas']['RecurringRuleWrappedOutputBody'];
type RawCheckDuplicatesResponse = components['schemas']['CheckDuplicatesResponse'];
type RawImportDraftDTO = components['schemas']['ImportDraftDTO'];
type RawImportDraftSummaryDTO = components['schemas']['ImportDraftSummaryDTO'];
type RawImportDraftRowDTO = components['schemas']['ImportDraftRowDTO'];
type RawListImportDraftsResponse = components['schemas']['ListImportDraftsOutputBody'];
type RawCommitImportDraftResponse = components['schemas']['CommitImportDraftResponse'];
type RawActivityOutputBody = components['schemas']['ActivityOutputBody'];
type RawListImportBatchItemsResponse = components['schemas']['ListImportBatchItemsOutputBody'];

export type SettledCyclePageInfoDTO = components['schemas']['SettledCyclePageInfoDTO'];
export type ActivityActorOptionDTO = components['schemas']['ActivityActorOptionDTO'];
export type ImportBatchItemPageDTO = components['schemas']['ImportBatchItemPageDTO'];
export type ImportBatchItemsPageResponse = {
  items: ImportBatchItemPageDTO[];
  total_count: number;
  offset: number;
  limit: number;
  has_more: boolean;
};
export type ActivityPageResponse = {
  activities: ActivityLogDTO[];
  has_more: boolean;
  next_before_created_at?: string;
  next_before_id?: string;
  total_count: number;
  actor_options: ActivityActorOptionDTO[];
  month_options: string[];
  has_other_category: boolean;
};
export type LinkableExpensesResult = {
  expenses: LinkableExpenseDTO[];
  hasMore: boolean;
  truncated: boolean;
  totalCount: number;
};

export type ImportSplitConfig = components['schemas']['ImportSplitConfig'];
export type UpdateImportDraftRowInput = components['schemas']['PatchImportDraftRowInputBody'];
export type ImportDraftSource = RawImportDraftDTO['source'];
export type ImportParserMode = RawImportDraftDTO['parser_mode'];
export type ImportRowSplitMode = RawImportDraftRowDTO['split_mode'];

export type ImportDraftRowDTO = Omit<
  RawImportDraftRowDTO,
  'tags' | 'split_config' | 'metadata'
> & {
  tags: string[];
  metadata: Record<string, string>;
  split_config: ImportSplitConfig;
};
export type ImportDraftSummaryDTO = Omit<RawImportDraftSummaryDTO, 'warnings'> & {
  warnings: string[];
};
export type ImportDraftDTO = Omit<RawImportDraftDTO, 'warnings' | 'rows' | 'pending_stubs'> & {
  warnings: string[];
  pending_stubs?: UserDTO[];
  rows: ImportDraftRowDTO[];
};
export type CommitImportDraftResponse = Omit<
  RawCommitImportDraftResponse,
  'draft' | 'committed_expenses' | 'replaced_expenses' | 'committed_refunds' | 'committed_settlements'
> & {
  draft: ImportDraftDTO;
  committed_expenses: ExpenseDetailDTO[];
  replaced_expenses: ExpenseDetailDTO[];
  committed_refunds: RefundDTO[];
  committed_settlements: SettlementDTO[];
};

export interface SplitwiseMemberInfo {
  splitwise_user_id: number;
  name: string;
  email?: string;
}

export interface SplitwiseFriendSummary {
  splitwise_user_id: number;
  name: string;
  email?: string;
  expense_count: number;
  settlement_count: number;
  min_date?: string;
  max_date?: string;
  latest_settlement_date?: string;
}

export interface SplitwiseGroupSummary {
  splitwise_group_id: number;
  name: string;
  expense_count: number;
  settlement_count: number;
  skipped_deleted_count: number;
  skipped_non_usd_count: number;
  currency_counts?: Record<string, number>;
  min_date?: string;
  max_date?: string;
  latest_settlement_date?: string;
  members: SplitwiseMemberInfo[];
  friends?: SplitwiseFriendSummary[];
}

export interface SplitwiseInspectResponse {
  current_user?: SplitwiseMemberInfo;
  groups: SplitwiseGroupSummary[];
  suggested_member_map: Record<string, string>;
  target_group_currency?: string;
  target_group_has_history: boolean;
  active_expense_count: number;
  settlement_count: number;
  checkpoint_count: number;
}

export interface SplitwiseMemberMappingAction {
  action: 'map' | 'create_stub' | 'skip';
  user_id?: string;
  name?: string;
}

export interface SplitwiseSkipStats {
  deleted: number;
  non_usd: number;
  non_positive: number;
  excluded_member: number;
  multi_payer: number;
  before_date_from: number;
  after_date_to: number;
  settlements: number;
}

export interface SplitwiseBalancePreview {
  currency?: string;
  pre_cutoff_balances: Record<string, number>;
  expected_post_import_balances: Record<string, number>;
  opening_balance_row_count: number;
  skipped: SplitwiseSkipStats;
  created_stub_user_ids: string[];
  member_names: Record<string, string>;
}

export interface SplitwiseParseResponse {
  draft: ImportDraftDTO;
  balance_preview: SplitwiseBalancePreview;
}

export type FXRateResponse = components['schemas']['FXRateResponse'];

export type DuplicateMatchDTO = components['schemas']['DuplicateMatchDTO'];
export type CheckDuplicatesInput = components['schemas']['CheckDuplicatesInputBody'];
export type CheckDuplicatesResponse = Omit<RawCheckDuplicatesResponse, 'matches'> & {
  matches: DuplicateMatchDTO[];
};
export type GroupSuggestionsResponse = Omit<
  RawGroupSuggestionsResponse,
  'tags' | 'metadata_keys'
> & {
  tags: string[];
  metadata_keys: string[];
};

export type UserDTO = components['schemas']['UserDTO'];
export type GroupMemberDTO = components['schemas']['GroupMemberDTO'];
type RawDefaultSplitConfigDTO = components['schemas']['DefaultSplitConfigDTO'];
export type DefaultSplitConfigDTO = Omit<RawDefaultSplitConfigDTO, 'participants'> & {
  participants?: string[];
};
export type SettlementDTO = components['schemas']['SettlementDTO'];
export type SettledSettlementDTO = components['schemas']['SettledSettlementDTO'];
export type UserCheckpointDTO = components['schemas']['UserCheckpointDTO'];
export type AdjustmentDTO = components['schemas']['AdjustmentDTO'];
export type TransferSuggestionDTO = components['schemas']['TransferSuggestionDTO'];
export type ExpenseSplitDTO = components['schemas']['ExpenseSplitDTO'];
export type ActivityLogDTO = components['schemas']['ActivityLogDTO'];
export type VenmoLinkResponse = components['schemas']['VenmoLinkOutputBody'];
export type CreateExpenseInput = components['schemas']['CreateExpenseInputBody'];
export type ExpenseEditFields = components['schemas']['ExpenseEditFieldsBody'];
export type BulkUpdateExpensesInput = Omit<
  components['schemas']['BulkUpdateExpensesInputBody'],
  '$schema'
>;
export type BulkUpdateExpensesResult = {
  updated_count: number;
  skipped_count: number;
  updated_ids: string[];
};
export type CreateSettlementInput = components['schemas']['CreateSettlementInputBody'];
export type CreateGroupInput = components['schemas']['CreateGroupInputBody'];
export type UpdateGroupInput = components['schemas']['UpdateGroupInputBody'];
export type UpdateDefaultSplitInput = components['schemas']['UpdateDefaultSplitInputBody'];
export type CreateRefundInput = components['schemas']['CreateRefundInputBody'];
export type PatchRefundInput = components['schemas']['PatchRefundInputBody'];
export type RefundItemDTO = components['schemas']['RefundItemDTO'];
export type RefundItemInputDTO = components['schemas']['RefundItemInputDTO'];
export type SettledRefundDTO = RawSettledRefundDTO;
export type CategorySpendingDTO = components['schemas']['CategorySpendingDTO'];
export type TagSpendingDTO = components['schemas']['TagSpendingDTO'];
export type CreateRecurringInput = components['schemas']['CreateRecurringInputBody'];
export type ConfirmRecurringInput = components['schemas']['ConfirmRecurringInputBody'];
export type PushConfigDTO = components['schemas']['PushConfigDTO'];
export type PushSubscriptionDTO = components['schemas']['PushSubscriptionDTO'];
export type PushTestResultDTO = components['schemas']['PushTestResultDTO'];
export type SubscribePushInput = components['schemas']['SubscribePushInputBody'];
export type GroupInviteCreatedDTO = components['schemas']['GroupInviteCreatedDTO'];
export type InvitePreviewDTO = components['schemas']['InvitePreviewDTO'];
export interface OAuthAppDTO {
  id: string;
  client_name: string;
  scope: string;
  created_at: string;
  last_used_at: string | null;
  refresh_expires_at: string;
}
export type ErrorModel = components['schemas']['ErrorModel'];

export type GroupSummaryDTO = Omit<
  RawGroupSummaryDTO,
  'default_split_config' | 'categories' | 'category_icons'
> & {
  default_split_config: DefaultSplitConfigDTO;
  categories: string[];
  category_icons: Record<string, string>;
};
export type GroupDetailDTO = Omit<
  RawGroupDetailDTO,
  'members' | 'default_split_config' | 'categories' | 'category_icons'
> & {
  members: GroupMemberDTO[];
  default_split_config: DefaultSplitConfigDTO;
  categories: string[];
  category_icons: Record<string, string>;
};
export type ReactionGroupDTO = Omit<RawReactionGroupDTO, 'user_ids' | 'user_names'> & {
  user_ids: string[];
  user_names: string[];
};
export type ExpenseItemDTO = Omit<RawExpenseItemDTO, 'assigned_user_ids'> & {
  assigned_user_ids: string[];
};
export type ExpenseCommentDTO = Omit<RawExpenseCommentDTO, 'reactions'> & {
  reactions: ReactionGroupDTO[];
};
export type OpenExpenseSummaryDTO = Omit<
  RawOpenExpenseSummaryDTO,
  'tags' | 'reactions' | 'splits'
> & {
  tags: string[];
  reactions: ReactionGroupDTO[];
  splits: ExpenseSplitDTO[];
};
export type SettledItemDTO = Omit<RawSettledItemDTO, 'tags' | 'reactions'> & {
  tags: string[];
  reactions: ReactionGroupDTO[];
};
export type RefundDTO = Omit<RawRefundDTO, 'refunded_items'> & {
  refunded_items: RefundItemDTO[];
};
export type RefundableItemDTO = Omit<RawRefundableItemDTO, 'assigned_user_ids'> & {
  assigned_user_ids: string[];
};
export type ConvertRefundCandidateDTO = Omit<
  RawConvertRefundCandidateDTO,
  'warnings' | 'signals'
> & {
  warnings: string[];
  signals: string[];
};
export type ConvertRefundCandidatesResponse = Omit<
  RawConvertRefundCandidatesResponse,
  'reverse_ineligible_reasons' | 'candidates'
> & {
  reverse_ineligible_reasons: string[];
  candidates: ConvertRefundCandidateDTO[];
};
export type ConvertExpenseToRefundResponse = Omit<
  RawConvertExpenseToRefundResponse,
  'refund' | 'credited_by_user' | 'checkpoint_ids' | 'warnings'
> & {
  refund?: RefundDTO;
  credited_by_user: Record<string, number>;
  checkpoint_ids: string[];
  warnings: string[];
};
export type ConvertExpenseToRefundInput =
  components['schemas']['ConvertExpenseToRefundInputBody'];
export type SpendingItemDTO = Omit<RawSpendingItemDTO, 'tags'> & {
  tags: string[];
};
export type SpendingTrendBucketDTO = components['schemas']['SpendingTrendBucketDTO'];
export type SpendingFixedVariableDTO = components['schemas']['SpendingFixedVariableDTO'];
export type SpendingMerchantDTO = components['schemas']['SpendingMerchantDTO'];
export type SpendingCategoryMoverDTO = components['schemas']['SpendingCategoryMoverDTO'];
export type SpendingPaceDTO = components['schemas']['SpendingPaceDTO'];
export type SpendingDailyPointDTO = components['schemas']['SpendingDailyPointDTO'];
export type SpendingWrappedExpenseDTO = components['schemas']['SpendingWrappedExpenseDTO'];
export type SpendingWrappedMerchantDTO = components['schemas']['SpendingWrappedMerchantDTO'];
export type SpendingWrappedMonthDTO = components['schemas']['SpendingWrappedMonthDTO'];
type RawSpendingWrappedDTO = components['schemas']['SpendingWrappedDTO'];
export type SpendingWrappedDTO = Omit<RawSpendingWrappedDTO, 'by_member'> & {
  by_member?: SpendingMemberShareDTO[];
};
type RawSpendingInsightsDTO = components['schemas']['SpendingInsightsDTO'];
export type SpendingInsightsDTO = Omit<RawSpendingInsightsDTO, 'category_movers'> & {
  category_movers?: SpendingCategoryMoverDTO[];
};
export type SpendingSummaryDTO = Omit<
  RawSpendingSummaryDTO,
  'available_categories' | 'available_tags' | 'by_category' | 'by_tag' | 'trends' | 'items' | 'top_merchants' | 'insights' | 'daily_net' | 'wrapped'
> & {
  available_categories: string[];
  available_tags: string[];
  by_category: CategorySpendingDTO[];
  by_tag: TagSpendingDTO[];
  top_merchants: SpendingMerchantDTO[];
  insights?: SpendingInsightsDTO;
  daily_net?: SpendingDailyPointDTO[];
  wrapped?: SpendingWrappedDTO;
  trends: SpendingTrendBucketDTO[];
  items?: SpendingItemDTO[];
};
export type SpendingTrendPointDTO = components['schemas']['SpendingTrendPointDTO'];
export type SpendingTrendsDTO = Omit<RawSpendingTrendsDTO, 'points'> & {
  points: SpendingTrendPointDTO[];
};
export type BudgetStatusRowDTO = RawBudgetStatusRowDTO;
export type GroupBudgetsStatusDTO = Omit<
  RawGroupBudgetsStatusDTO,
  'categories' | 'available_categories'
> & {
  categories: BudgetStatusRowDTO[];
  available_categories: string[];
};
export type BudgetCategoryTargetInput = components['schemas']['BudgetCategoryTargetInput'];
export type PutGroupBudgetsBody = RawPutGroupBudgetsBody;
export type SpendingSharedPersonalDTO = components['schemas']['SpendingSharedPersonalDTO'];
export type SpendingMemberShareDTO = components['schemas']['SpendingMemberShareDTO'];
export type SpendingTagOverviewDTO = components['schemas']['SpendingTagOverviewDTO'];
export type SpendingTagsResponseDTO = Omit<
  RawSpendingTagsResponseDTO,
  'tags' | 'by_category' | 'by_member' | 'items' | 'wrapped'
> & {
  tags: SpendingTagOverviewDTO[];
  wrapped?: SpendingWrappedDTO;
  by_category: CategorySpendingDTO[];
  by_member: SpendingMemberShareDTO[];
  items?: SpendingItemDTO[];
};
export type SettlementDetailExpenseDTO = Omit<RawSettlementDetailExpenseDTO, 'tags'> & {
  tags: string[];
};
export type SettlementDetailRefundDTO = Omit<RawSettlementDetailRefundDTO, 'tags'> & {
  tags: string[];
};
export type SettlementDetailAdjustmentDTO = Omit<
  RawSettlementDetailAdjustmentDTO,
  'tags'
> & {
  tags: string[];
};
export type SettlementCycleSpendingDTO = Omit<
  RawSettlementCycleSpendingDTO,
  'available_categories' | 'available_tags' | 'by_category' | 'by_tag'
> & {
  available_categories: string[];
  available_tags: string[];
  by_category: CategorySpendingDTO[];
  by_tag: TagSpendingDTO[];
};
export type SettlementCheckpointDetailResponse = Omit<
  RawSettlementCheckpointDetailResponse,
  'payments' | 'expenses' | 'refunds' | 'adjustments' | 'spending'
> & {
  payments: SettlementDTO[];
  expenses: SettlementDetailExpenseDTO[];
  refunds: SettlementDetailRefundDTO[];
  adjustments: SettlementDetailAdjustmentDTO[];
  spending: SettlementCycleSpendingDTO;
};
export type RecurringRuleDTO = Omit<RawRecurringRuleDTO, 'tags'> & {
  tags: string[];
};
export type RecurringInstanceDTO = RawRecurringInstanceDTO;
export type RecurringStatsDTO = RawRecurringStatsDTO;
export type RecurringRuleDetailDTO = Omit<RawRecurringRuleDetailDTO, 'rule' | 'instances'> & {
  rule: RecurringRuleDTO;
  instances: RecurringInstanceDTO[];
};
export type LinkableExpenseDTO = RawLinkableExpenseDTO;
export type UpdateRecurringInput = components['schemas']['UpdateRecurringInputBody'];
export type ListRecurringResponse = {
  rules: RecurringRuleDTO[];
  due_suggestions: RecurringRuleDTO[];
};
export type LedgerResponse = Omit<
  RawLedgerResponse,
  | 'balances'
  | 'simplified_transfers'
  | 'due_recurring'
  | 'open_expenses'
  | 'open_refunds'
  | 'open_adjustments'
  | 'open_settlements'
  | 'checkpoints'
  | 'settled_items'
  | 'settled_refunds'
  | 'settled_settlements'
  | 'settled_adjustments'
  | 'settled_cycles'
> & {
  balances: NonNullable<RawLedgerResponse['balances']>;
  simplified_transfers: TransferSuggestionDTO[];
  due_recurring: RecurringRuleDTO[];
  open_expenses: OpenExpenseSummaryDTO[];
  open_refunds: RefundDTO[];
  open_adjustments: AdjustmentDTO[];
  open_settlements: SettlementDTO[];
  checkpoints: NonNullable<RawLedgerResponse['checkpoints']>;
  settled_items: SettledItemDTO[];
  settled_refunds: SettledRefundDTO[];
  settled_settlements: SettledSettlementDTO[];
  settled_adjustments: AdjustmentDTO[];
  settled_cycles: SettledCyclePageInfoDTO[];
};
export type ExpenseDetailDTO = Omit<
  RawExpenseDetailDTO,
  | 'tags'
  | 'splits'
  | 'items'
  | 'comments'
  | 'reactions'
  | 'adjustments'
  | 'history'
  | 'refunds'
  | 'refundable_items'
  | 'settled_participant_names'
  | 'open_participant_names'
  | 'receipt_attachments'
> & {
  tags: string[];
  splits: ExpenseSplitDTO[];
  items: ExpenseItemDTO[];
  comments: ExpenseCommentDTO[];
  reactions: ReactionGroupDTO[];
  adjustments: AdjustmentDTO[];
  history: NonNullable<RawExpenseDetailDTO['history']>;
  refunds: RefundDTO[];
  refundable_items: RefundableItemDTO[];
  settled_participant_names?: string[];
  open_participant_names?: string[];
  receipt_attachments: ReceiptAttachmentDTO[];
};
export type EditPreviewResponse = Omit<
  RawEditPreviewResponse,
  'updated_splits' | 'previews'
> & {
  updated_splits: ExpenseSplitDTO[];
  previews: NonNullable<RawEditPreviewResponse['previews']>;
};
export type TagSuggestResponse = Omit<RawTagSuggestResponse, 'tags'> & {
  tags: string[];
};
export type CreateSettlementResponse = Omit<
  RawCreateSettlementResponse,
  'new_checkpoints' | 'balances' | 'simplified_transfers'
> & {
  new_checkpoints: NonNullable<RawCreateSettlementResponse['new_checkpoints']>;
  balances: NonNullable<RawCreateSettlementResponse['balances']>;
  simplified_transfers: TransferSuggestionDTO[];
};

const normReactions = (raw: RawReactionGroupDTO[] | null | undefined): ReactionGroupDTO[] =>
  (raw ?? []).map((r) => ({
    ...r,
    user_ids: r.user_ids ?? [],
    user_names: r.user_names ?? [],
  }));

const normDefaultSplitConfig = (raw: RawDefaultSplitConfigDTO): DefaultSplitConfigDTO => ({
  ...raw,
  participants: raw.participants ?? undefined,
});

const normGroupSummary = (raw: RawGroupSummaryDTO): GroupSummaryDTO => {
  const categories = raw.categories && raw.categories.length > 0 ? raw.categories : ['Other'];
  return {
    ...raw,
    default_split_config: normDefaultSplitConfig(raw.default_split_config),
    categories,
    category_icons: buildCategoryIconsMap(categories, raw.category_icons),
  };
};

const normGroupDetail = (raw: RawGroupDetailDTO): GroupDetailDTO => {
  const categories = raw.categories && raw.categories.length > 0 ? raw.categories : ['Other'];
  return {
    ...raw,
    default_split_config: normDefaultSplitConfig(raw.default_split_config),
    categories,
    category_icons: buildCategoryIconsMap(categories, raw.category_icons),
    members: raw.members ?? [],
  };
};

const normRefund = (raw: RawRefundDTO): RefundDTO => ({
  ...raw,
  refunded_items: raw.refunded_items ?? [],
  credited_by_user: raw.credited_by_user ?? {},
});

const normRefundableItem = (raw: RawRefundableItemDTO): RefundableItemDTO => ({
  ...raw,
  assigned_user_ids: raw.assigned_user_ids ?? [],
});

const normWrapped = (raw: RawSpendingWrappedDTO | undefined): SpendingWrappedDTO | undefined =>
  raw
    ? {
        ...raw,
        by_member: raw.by_member ?? undefined,
      }
    : undefined;

const normGroupBudgets = (raw: RawGroupBudgetsStatusDTO): GroupBudgetsStatusDTO => ({
  ...raw,
  categories: raw.categories ?? [],
  available_categories: raw.available_categories ?? [],
});

const normSpending = (raw: RawSpendingSummaryDTO): SpendingSummaryDTO => ({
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

const normSpendingTrends = (raw: RawSpendingTrendsDTO): SpendingTrendsDTO => ({
  ...raw,
  points: raw.points ?? [],
});

const normSpendingTags = (raw: RawSpendingTagsResponseDTO): SpendingTagsResponseDTO => ({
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

const normSettlementDetail = (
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

const normRecurringRule = (raw: RawRecurringRuleDTO): RecurringRuleDTO => ({
  ...raw,
  tags: raw.tags ?? [],
});

const normLedger = (raw: RawLedgerResponse): LedgerResponse => ({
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

const normExpenseDetail = (raw: RawExpenseDetailDTO): ExpenseDetailDTO => ({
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

const normPreview = (raw: RawEditPreviewResponse): EditPreviewResponse => ({
  ...raw,
  updated_splits: raw.updated_splits ?? [],
  previews: raw.previews ?? [],
});

const normImportDraftSummary = (raw: RawImportDraftSummaryDTO): ImportDraftSummaryDTO => ({
  ...raw,
  warnings: raw.warnings ?? [],
});

const normImportDraftRow = (raw: RawImportDraftRowDTO): ImportDraftRowDTO => ({
  ...raw,
  tags: raw.tags ?? [],
  metadata: raw.metadata ?? {},
  split_config: {
    ...raw.split_config,
    participants: raw.split_config?.participants ?? undefined,
  },
});

const normImportDraft = (raw: RawImportDraftDTO): ImportDraftDTO => ({
  ...raw,
  warnings: raw.warnings ?? [],
  pending_stubs: raw.pending_stubs ?? undefined,
  rows: (raw.rows ?? []).map(normImportDraftRow),
});

export type MaintenanceStatusDTO = components['schemas']['MaintenanceStatusDTO'];

export interface MaintenanceState {
  enabled: boolean;
  message: string;
  started_at?: string | null;
  expected_duration_minutes?: number | null;
  eta?: string | null;
  updated_at?: string;
}

type MaintenanceListener = (state: MaintenanceState) => void;
const maintenanceListeners = new Set<MaintenanceListener>();

export function onMaintenanceBlocked(listener: MaintenanceListener): () => void {
  maintenanceListeners.add(listener);
  return () => {
    maintenanceListeners.delete(listener);
  };
}

function notifyMaintenanceBlocked(state: MaintenanceState): void {
  for (const listener of maintenanceListeners) {
    listener(state);
  }
}

type UnauthorizedListener = () => void;
const unauthorizedListeners = new Set<UnauthorizedListener>();

export function onUnauthorized(listener: UnauthorizedListener): () => void {
  unauthorizedListeners.add(listener);
  return () => {
    unauthorizedListeners.delete(listener);
  };
}

function notifyUnauthorized(): void {
  for (const listener of unauthorizedListeners) {
    listener();
  }
}

export class ApiError extends Error {
  readonly status: number;
  readonly details: string[];
  readonly code?: string;
  readonly allowGeminiRetry?: boolean;
  readonly maintenance?: MaintenanceState;

  constructor(
    status: number,
    message: string,
    details: string[] = [],
    meta: { code?: string; allowGeminiRetry?: boolean; maintenance?: MaintenanceState } = {},
  ) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.details = details;
    this.code = meta.code;
    this.allowGeminiRetry = meta.allowGeminiRetry;
    this.maintenance = meta.maintenance;
  }
}

async function request<T>(
  path: string,
  options: {
    method?: string;
    body?: unknown;
    signal?: AbortSignal;
  } = {},
): Promise<T> {
  const headers: Record<string, string> = {
    Accept: 'application/json',
  };
  let body: string | undefined;
  if (options.body !== undefined) {
    headers['Content-Type'] = 'application/json';
    body = JSON.stringify(options.body);
  }

  const res = await fetch(path, {
    method: options.method ?? 'GET',
    headers,
    body,
    credentials: 'same-origin',
    cache: 'no-store',
    signal: options.signal,
  });

  if (!res.ok) {
    throw await readApiError(res, `Request failed (HTTP ${res.status})`);
  }

  if (res.status === 204) {
    return undefined as T;
  }
  return (await res.json()) as T;
}

export const api = {
  getSession: (signal?: AbortSignal) =>
    request<components['schemas']['AuthSessionOutputBody']>('/api/auth/session', {
      signal,
    }),

  getMe: (signal?: AbortSignal) => request<UserDTO>('/api/auth/me', { signal }),

  updateMe: (body: {
    name?: string;
    venmo_handle?: string;
    avatar_emoji?: string;
    avatar_color?: string;
    clear_avatar_photo?: boolean;
  }) => request<UserDTO>('/api/auth/me', { method: 'PATCH', body }),

  uploadAvatar: async (file: File, signal?: AbortSignal): Promise<UserDTO> => {
    const formData = new FormData();
    formData.append('file', file);
    const res = await fetch('/api/auth/me/avatar', {
      method: 'POST',
      body: formData,
      credentials: 'same-origin',
      cache: 'no-store',
      signal,
    });
    if (!res.ok) {
      throw await readApiError(res, `Profile photo upload failed (HTTP ${res.status})`);
    }
    return (await res.json()) as UserDTO;
  },

  listDevUsers: async (signal?: AbortSignal) => {
    const res = await request<{ users: UserDTO[] | null }>('/api/auth/dev-users', {
      signal,
    });
    return { users: res.users ?? [] };
  },

  devSwitch: (userId: string) =>
    request<UserDTO>('/api/auth/dev-switch', {
      method: 'POST',
      body: { user_id: userId },
    }),

  logout: () => request<{ ok: boolean }>('/api/auth/logout', { method: 'POST' }),

  listOAuthApps: async (signal?: AbortSignal) => {
    const res = await request<{ apps: OAuthAppDTO[] | null }>('/api/auth/oauth-apps', {
      signal,
    });
    return { apps: res.apps ?? [] };
  },

  revokeOAuthApp: (grantId: string) =>
    request<{ ok: boolean }>(`/api/auth/oauth-apps/${encodeURIComponent(grantId)}`, {
      method: 'DELETE',
    }),

  getMaintenanceStatus: (signal?: AbortSignal) =>
    request<MaintenanceStatusDTO>('/api/maintenance', { signal }),

  updateMaintenanceStatus: (body: {
    enabled?: boolean;
    message?: string;
    expected_duration_minutes?: number;
  }) =>
    request<MaintenanceStatusDTO>('/api/admin/maintenance', {
      method: 'PUT',
      body,
    }),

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
      await request<RawGroupDetailDTO>(
        `/api/groups/${encodeURIComponent(groupId)}/default-split`,
        { method: 'PATCH', body },
      ),
    ),

  addGroupMember: async (
    groupId: string,
    body: { user_id?: string; email?: string },
  ) =>
    normGroupDetail(
      await request<RawGroupDetailDTO>(
        `/api/groups/${encodeURIComponent(groupId)}/members`,
        { method: 'POST', body },
      ),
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

  getLedger: async (
    groupId: string,
    params: {
      q?: string;
      category?: string;
      tag?: string;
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
    if (params.category && params.category.trim() && params.category !== 'all') {
      qs.set('category', params.category.trim());
    }
    if (params.tag && params.tag.trim() && params.tag !== 'all') {
      qs.set('tag', params.tag.trim());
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
    };
  },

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

  createExpense: async (groupId: string, body: CreateExpenseInput) =>
    normExpenseDetail(
      await request<RawExpenseDetailDTO>(
        `/api/groups/${encodeURIComponent(groupId)}/expenses`,
        { method: 'POST', body },
      ),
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

  updateExpense: async (
    groupId: string,
    expenseId: string,
    body: ExpenseEditFields,
  ) =>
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
      total_count: res.total_count ?? (res.activities?.length ?? 0),
      actor_options: res.actor_options ?? [],
      month_options: res.month_options ?? [],
      has_other_category: Boolean(res.has_other_category),
    };
  },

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
      tag?: string;
      untagged?: boolean;
      involvedOnly?: boolean;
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
    if (params.category && params.category.trim()) {
      qs.set('category', params.category.trim());
    }
    if (params.tag && params.tag.trim()) {
      qs.set('tag', params.tag.trim());
    } else if (params.untagged) {
      qs.set('untagged', 'true');
    }
    if (params.scope !== 'my_share' && params.involvedOnly) {
      qs.set('involved_only', 'true');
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
    return request<{ ok: boolean }>(
      `/api/groups/${encodeURIComponent(groupId)}/budgets`,
      {
        method: 'DELETE',
      },
    );
  },

  getSpendingTrends: async (
    groupId: string,
    month: string,
    params: {
      months?: number;
      category?: string;
      tag?: string;
      untagged?: boolean;
      involvedOnly?: boolean;
    } = {},
    signal?: AbortSignal,
  ): Promise<SpendingTrendsDTO> => {
    const qs = new URLSearchParams({
      month,
      months: String(params.months ?? 3),
    });
    if (params.category && params.category.trim()) {
      qs.set('category', params.category.trim());
    }
    if (params.tag && params.tag.trim()) {
      qs.set('tag', params.tag.trim());
    } else if (params.untagged) {
      qs.set('untagged', 'true');
    }
    if (params.involvedOnly) {
      qs.set('involved_only', 'true');
    }
    return normSpendingTrends(
      await request<RawSpendingTrendsDTO>(
        `/api/groups/${encodeURIComponent(groupId)}/spending/trends?${qs.toString()}`,
        { signal },
      ),
    );
  },

  getSpendingTags: async (
    groupId: string,
    params: {
      tag?: string;
      untagged?: boolean;
      scope?: 'group' | 'my_share';
      includeItems?: boolean;
    } = {},
    signal?: AbortSignal,
  ): Promise<SpendingTagsResponseDTO> => {
    const qs = new URLSearchParams();
    if (params.tag && params.tag.trim()) {
      qs.set('tag', params.tag.trim());
    } else if (params.untagged) {
      qs.set('untagged', 'true');
    }
    if (params.scope === 'my_share') {
      qs.set('scope', 'my_share');
    }
    if (params.includeItems === false) {
      qs.set('include_items', 'false');
    }
    const query = qs.toString();
    return normSpendingTags(
      await request<RawSpendingTagsResponseDTO>(
        `/api/groups/${encodeURIComponent(groupId)}/spending/tags${query ? `?${query}` : ''}`,
        { signal },
      ),
    );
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

  listRecurring: async (
    groupId: string,
    signal?: AbortSignal,
  ): Promise<ListRecurringResponse> => {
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

  stopRecurring: async (
    groupId: string,
    ruleId: string,
  ): Promise<{ rule: RecurringRuleDTO }> => {
    const raw = await request<RawRecurringRuleWrappedResponse>(
      `/api/groups/${encodeURIComponent(groupId)}/recurring/${encodeURIComponent(ruleId)}`,
      { method: 'DELETE' },
    );
    return { rule: normRecurringRule(raw.rule) };
  },

  getReceiptConfig: (signal?: AbortSignal): Promise<ReceiptConfigDTO> =>
    request<ReceiptConfigDTO>('/api/receipts/config', { signal }),

  scanReceipt: async (
    groupId: string,
    files: File | File[],
    options?: { signal?: AbortSignal },
  ): Promise<ScanReceiptResponse> => {
    const formData = new FormData();
    const list = Array.isArray(files) ? files : [files];
    for (const f of list) {
      formData.append('file', f);
    }
    const res = await fetch(
      `/api/groups/${encodeURIComponent(groupId)}/receipts/scan`,
      {
        method: 'POST',
        body: formData,
        credentials: 'same-origin',
        cache: 'no-store',
        signal: options?.signal,
      },
    );
    if (!res.ok) {
      throw await readApiError(res, `Receipt scan failed (HTTP ${res.status})`);
    }
    const raw = (await res.json()) as ScanReceiptResponse;
    const safePreviewUrl =
      typeof raw.preview_url === 'string' && raw.preview_url.startsWith('/api/attachments/')
        ? raw.preview_url
        : '';
    return {
      ...raw,
      preview_url: safePreviewUrl,
      suggested_tags: raw.suggested_tags ?? [],
      items: raw.items ?? [],
      warnings: raw.warnings ?? [],
    };
  },

  getReceiptIntakeToken: (signal?: AbortSignal): Promise<ReceiptIntakeTokenStatusDTO> =>
    request<ReceiptIntakeTokenStatusDTO>('/api/users/me/receipt-intake-token', { signal }),

  createReceiptIntakeToken: (): Promise<ReceiptIntakeTokenCreatedDTO> =>
    request<ReceiptIntakeTokenCreatedDTO>('/api/users/me/receipt-intake-token', {
      method: 'POST',
    }),

  revokeReceiptIntakeToken: (): Promise<{ revoked: boolean }> =>
    request<{ revoked: boolean }>('/api/users/me/receipt-intake-token', {
      method: 'DELETE',
    }),

  getStagedReceiptIntake: async (
    intakeId: string,
    signal?: AbortSignal,
  ): Promise<StagedReceiptIntakeDTO> => {
    const raw = await request<StagedReceiptIntakeDTO>(
      `/api/receipt-intake/${encodeURIComponent(intakeId)}`,
      { signal },
    );
    return { ...raw, files: raw.files ?? [] };
  },

  discardStagedReceiptIntake: (intakeId: string): Promise<{ discarded: boolean }> =>
    request<{ discarded: boolean }>(
      `/api/receipt-intake/${encodeURIComponent(intakeId)}`,
      { method: 'DELETE' },
    ),

  scanStagedReceiptIntake: async (
    groupId: string,
    intakeId: string,
    options?: { fileIds?: string[]; keepOpen?: boolean; signal?: AbortSignal },
  ): Promise<ScanReceiptResponse> => {
    const res = await fetch(
      `/api/groups/${encodeURIComponent(groupId)}/receipts/scan-intake/${encodeURIComponent(intakeId)}`,
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          ...(options?.fileIds ? { file_ids: options.fileIds } : {}),
          ...(options?.keepOpen ? { keep_open: true } : {}),
        }),
        credentials: 'same-origin',
        cache: 'no-store',
        signal: options?.signal,
      },
    );
    if (!res.ok) {
      throw await readApiError(res, `Staged receipt scan failed (HTTP ${res.status})`);
    }
    const raw = (await res.json()) as ScanReceiptResponse;
    const safePreviewUrl =
      typeof raw.preview_url === 'string' && raw.preview_url.startsWith('/api/attachments/')
        ? raw.preview_url
        : '';
    return {
      ...raw,
      preview_url: safePreviewUrl,
      suggested_tags: raw.suggested_tags ?? [],
      items: raw.items ?? [],
      warnings: raw.warnings ?? [],
    };
  },

  exportUrl: (groupId: string, format: 'csv' | 'json'): string =>
    `/api/groups/${encodeURIComponent(groupId)}/export?format=${format}`,

  downloadExport: async (
    groupId: string,
    format: 'csv' | 'json',
  ): Promise<{ filename: string }> => {
    const url = `/api/groups/${encodeURIComponent(groupId)}/export?format=${format}`;
    const fallbackName =
      format === 'csv' ? 'splitledger-export.csv' : 'splitledger-backup.json';
    return fetchAndDownload(url, fallbackName);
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
    if (filters.category?.trim()) {
      qs.set('category', filters.category.trim());
    }
    if (filters.untagged) {
      qs.set('untagged', 'true');
    } else if (filters.tag?.trim()) {
      qs.set('tag', filters.tag.trim());
    }
    if (filters.scope === 'group' && filters.involvedOnly) {
      qs.set('involved_only', 'true');
    }
    const url = `/api/groups/${encodeURIComponent(groupId)}/spending/export?${qs.toString()}`;
    const fallbackName =
      format === 'csv' ? 'splitledger-spending.csv' : 'splitledger-spending.json';
    return fetchAndDownload(url, fallbackName);
  },

  getPushConfig: (signal?: AbortSignal) =>
    request<PushConfigDTO>('/api/push/config', { signal }),

  subscribePush: (body: SubscribePushInput) =>
    request<PushSubscriptionDTO>('/api/push/subscribe', {
      method: 'POST',
      body,
    }),

  unsubscribePush: (endpoint: string) => {
    const body: components['schemas']['UnsubscribePushInputBody'] = { endpoint };
    return request<components['schemas']['OkOutputBody']>('/api/push/subscribe', {
      method: 'DELETE',
      body,
    });
  },

  testPush: () =>
    request<PushTestResultDTO>('/api/push/test', {
      method: 'POST',
    }),

  createGroupInvite: (groupId: string) =>
    request<GroupInviteCreatedDTO>(
      `/api/groups/${encodeURIComponent(groupId)}/invites`,
      { method: 'POST' },
    ),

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

  parseStatement: async (
    groupId: string,
    file: File,
    signal?: AbortSignal,
  ): Promise<ImportDraftDTO> => {
    const formData = new FormData();
    formData.append('file', file);
    const res = await fetch(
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
    const res = await fetch(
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
    const res = await fetch(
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

export type ReceiptConfigDTO = components['schemas']['ReceiptConfigOutputBody'];
export type ReceiptIntakeTokenStatusDTO = components['schemas']['ReceiptIntakeTokenStatusDTO'];
export type ReceiptIntakeTokenCreatedDTO = components['schemas']['ReceiptIntakeTokenCreatedDTO'];
export type StagedReceiptIntakeFileDTO = components['schemas']['StagedReceiptIntakeFileDTO'];
export type StagedReceiptIntakeDTO = Omit<
  components['schemas']['StagedReceiptIntakeDTO'],
  'files'
> & {
  files: StagedReceiptIntakeFileDTO[];
};

export interface ScanReceiptLineItem {
  name: string;
  amount_minor: number;
  quantity: number;
  category?: string;
}

export interface ReceiptAttachmentDTO {
  attachment_id: string;
  receipt_uri: string;
  preview_url: string;
  content_type: string;
  size_bytes: number;
}

export interface ScanReceiptResponse {
  attachment_id: string;
  receipt_uri: string;
  preview_url: string;
  content_type: string;
  size_bytes: number;
  attachments?: ReceiptAttachmentDTO[];
  merchant: string;
  suggested_payee?: string;
  suggested_description?: string;
  date: string;
  icon: string;
  suggested_category?: string;
  suggested_tags: string[];
  items: ScanReceiptLineItem[];
  tax_minor: number;
  tip_minor: number;
  total_minor: number;
  parser_mode: 'attach_only' | 'gemini' | 'mock';
  warnings: string[];
}

async function readApiError(res: Response, fallback: string): Promise<ApiError> {
  if (res.status === 401) {
    notifyUnauthorized();
  }
  let message = fallback;
  const details: string[] = [];
  let code: string | undefined;
  let allowGeminiRetry: boolean | undefined;
  let maintenance: MaintenanceState | undefined;
  const contentType = (res.headers.get('content-type') ?? '').toLowerCase();
  if (contentType.includes('json')) {
    try {
      const parsed = (await res.json()) as Partial<ErrorModel> & {
        error?: unknown;
        message?: unknown;
        code?: unknown;
        allow_gemini_retry?: unknown;
        maintenance?: unknown;
      };
      if (typeof parsed.code === 'string' && parsed.code.trim()) {
        code = parsed.code.trim();
      }
      if (parsed.allow_gemini_retry === true) {
        allowGeminiRetry = true;
      }
      if (
        res.status === 503 &&
        parsed.maintenance &&
        typeof parsed.maintenance === 'object'
      ) {
        const m = parsed.maintenance as Record<string, unknown>;
        if (m.enabled === true) {
          maintenance = {
            enabled: true,
            message: typeof m.message === 'string' ? m.message : '',
            started_at: typeof m.started_at === 'string' ? m.started_at : null,
            expected_duration_minutes:
              typeof m.expected_duration_minutes === 'number'
                ? m.expected_duration_minutes
                : null,
            eta: typeof m.eta === 'string' ? m.eta : null,
            updated_at: typeof m.updated_at === 'string' ? m.updated_at : undefined,
          };
        }
      }
      if (typeof parsed.detail === 'string' && parsed.detail.trim()) {
        message = parsed.detail.trim();
      } else if (typeof parsed.title === 'string' && parsed.title.trim()) {
        message = parsed.title.trim();
      } else if (typeof parsed.error === 'string' && parsed.error.trim()) {
        message = parsed.error.trim();
      } else if (typeof parsed.message === 'string' && parsed.message.trim()) {
        message = parsed.message.trim();
      }
      if (Array.isArray(parsed.errors)) {
        for (const e of parsed.errors) {
          if (typeof e?.message === 'string' && e.message) {
            const loc = typeof e.location === 'string' && e.location ? `${e.location}: ` : '';
            details.push(`${loc}${e.message}`);
          }
        }
        if (details.length > 0 && !(typeof parsed.detail === 'string' && parsed.detail.trim())) {
          message = details[0];
        }
      }
    } catch {
      // Keep HTTP fallback message
    }
  } else if (contentType.startsWith('text/plain')) {
    try {
      const text = (await res.text()).trim();
      if (text) {
        message = text.length > 200 ? `${text.slice(0, 200)}…` : text;
      }
    } catch {
      // Keep HTTP fallback message
    }
  }
  if (maintenance) {
    notifyMaintenanceBlocked(maintenance);
  }
  return new ApiError(res.status, message, details, { code, allowGeminiRetry, maintenance });
}

export interface SpendingExportFilters {
  period: 'month' | 'quarter' | 'year' | 'all_time';
  month?: string;
  quarter?: string;
  year?: string;
  scope: 'group' | 'my_share';
  category?: string;
  tag?: string;
  untagged?: boolean;
  involvedOnly?: boolean;
}

async function fetchAndDownload(
  url: string,
  fallbackName: string,
): Promise<{ filename: string }> {
  const res = await fetch(url, {
    method: 'GET',
    credentials: 'same-origin',
    cache: 'no-store',
  });
  if (!res.ok) {
    throw await readApiError(res, `Export failed (HTTP ${res.status})`);
  }

  const filename = parseContentDispositionFilename(
    res.headers.get('content-disposition'),
    fallbackName,
  );

  const blob = await res.blob();
  const blobUrl = URL.createObjectURL(blob);
  let anchor: HTMLAnchorElement | null = null;
  try {
    anchor = document.createElement('a');
    anchor.href = blobUrl;
    anchor.download = filename;
    anchor.rel = 'noopener';
    anchor.style.display = 'none';
    document.body.append(anchor);
    anchor.click();
  } catch (err) {
    URL.revokeObjectURL(blobUrl);
    throw err;
  } finally {
    anchor?.remove();
  }
  window.setTimeout(() => URL.revokeObjectURL(blobUrl), 1000);
  return { filename };
}

function parseContentDispositionFilename(
  header: string | null,
  fallback: string,
): string {
  if (!header) {
    return fallback;
  }
  const match =
    /filename\s*=\s*"([^"]+)"/i.exec(header) ??
    /filename\s*=\s*([^;\s]+)/i.exec(header);
  if (!match?.[1]) {
    return fallback;
  }
  // Strip any path separators, quotes, or control characters for safety.
  const cleaned = match[1]
    .replace(/[/\\"\r\n\0]/g, '')
    .trim();
  return cleaned || fallback;
}
