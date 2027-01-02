import type { components } from './schema';

export type RawGroupSummaryDTO = components['schemas']['GroupSummaryDTO'];
export type RawGroupDetailDTO = components['schemas']['GroupDetailDTO'];
export type RawLedgerResponse = components['schemas']['LedgerResponse'];
export type RawOpenExpenseSummaryDTO = components['schemas']['OpenExpenseSummaryDTO'];
export type RawSettledItemDTO = components['schemas']['SettledItemDTO'];
export type RawExpenseDetailDTO = components['schemas']['ExpenseDetailDTO'];
export type RawExpenseItemDTO = components['schemas']['ExpenseItemDTO'];
export type RawExpenseCommentDTO = components['schemas']['ExpenseCommentDTO'];
export type RawReactionGroupDTO = components['schemas']['ReactionGroupDTO'];
export type RawEditPreviewResponse = components['schemas']['EditPreviewResponse'];
export type RawTagSuggestResponse = components['schemas']['TagSuggestOutputBody'];
export type RawGroupSuggestionsResponse = components['schemas']['GroupSuggestionsResponse'];
export type RawCreateSettlementResponse = components['schemas']['CreateSettlementOutputBody'];
export type RawRefundDTO = components['schemas']['RefundDTO'];
export type RawRefundableItemDTO = components['schemas']['RefundableItemDTO'];
export type RawConvertRefundCandidateDTO = components['schemas']['ConvertRefundCandidateDTO'];
export type RawConvertRefundCandidatesResponse =
  components['schemas']['ConvertRefundCandidatesResponse'];
export type RawConvertExpenseToRefundResponse =
  components['schemas']['ConvertExpenseToRefundResponse'];
export type RawSettledRefundDTO = components['schemas']['SettledRefundDTO'];
export type RawSpendingItemDTO = components['schemas']['SpendingItemDTO'];
export type RawSpendingSummaryDTO = components['schemas']['SpendingSummaryDTO'];
export type RawSpendingTrendsDTO = components['schemas']['SpendingTrendsDTO'];
export type RawGroupBudgetsStatusDTO = components['schemas']['GroupBudgetsStatusDTO'];
export type RawBudgetStatusRowDTO = components['schemas']['BudgetStatusRowDTO'];
export type RawPutGroupBudgetsBody = components['schemas']['PutGroupBudgetsBody'];
export type RawSettlementCheckpointDetailResponse =
  components['schemas']['SettlementCheckpointDetailResponse'];
export type RawSettlementDetailExpenseDTO = components['schemas']['SettlementDetailExpenseDTO'];
export type RawSettlementDetailRefundDTO = components['schemas']['SettlementDetailRefundDTO'];
export type RawSettlementDetailAdjustmentDTO =
  components['schemas']['SettlementDetailAdjustmentDTO'];
export type RawSettlementCycleSpendingDTO = components['schemas']['SettlementCycleSpendingDTO'];
export type RawRecurringRuleDTO = components['schemas']['RecurringRuleDTO'];
export type RawRecurringInstanceDTO = components['schemas']['RecurringInstanceDTO'];
export type RawRecurringRuleDetailDTO = components['schemas']['RecurringRuleDetailDTO'];
export type RawLinkableExpenseDTO = components['schemas']['LinkableExpenseDTO'];
export type RawListRecurringResponse = components['schemas']['ListRecurringOutputBody'];
export type RawListLinkableExpensesResponse =
  components['schemas']['ListLinkableExpensesOutputBody'];
export type RawRecurringExpenseLinkResponse =
  components['schemas']['RecurringExpenseLinkOutputBody'];
export type RawBulkAttachExpensesResponse =
  components['schemas']['BulkAttachExpensesToRecurringOutputBody'];
export type RawBulkDetachExpensesResponse =
  components['schemas']['BulkDetachExpensesFromRecurringOutputBody'];
export type RawBulkUpdateExpensesResponse = components['schemas']['BulkUpdateExpensesOutputBody'];
export type RawConfirmRecurringResponse = components['schemas']['ConfirmRecurringOutputBody'];
export type RawRecurringRuleWrappedResponse =
  components['schemas']['RecurringRuleWrappedOutputBody'];
export type RawCheckDuplicatesResponse = components['schemas']['CheckDuplicatesResponse'];
export type RawAIReviewExpenseResponse = components['schemas']['AIReviewExpenseResponse'];
export type RawActivityOutputBody = components['schemas']['ActivityOutputBody'];
export type RawDefaultSplitConfigDTO = components['schemas']['DefaultSplitConfigDTO'];
export type RawSpendingWrappedDTO = components['schemas']['SpendingWrappedDTO'];
export type RawSpendingInsightsDTO = components['schemas']['SpendingInsightsDTO'];
export type RawScanReceiptResponse = components['schemas']['ScanReceiptResponse'];
export type RawScanRefundReceiptResponse = components['schemas']['ScanRefundReceiptResponse'];

export type SettledCyclePageInfoDTO = components['schemas']['SettledCyclePageInfoDTO'];
export type ActivityActorOptionDTO = components['schemas']['ActivityActorOptionDTO'];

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

export type FXRateResponse = components['schemas']['FXRateResponse'];

export type DuplicateMatchDTO = components['schemas']['DuplicateMatchDTO'];
export type CheckDuplicatesInput = components['schemas']['CheckDuplicatesInputBody'];
export type CheckDuplicatesResponse = Omit<RawCheckDuplicatesResponse, 'matches'> & {
  matches: DuplicateMatchDTO[];
};

export type AIReviewDuplicateDTO = components['schemas']['AIReviewDuplicateDTO'];
export type AIReviewMatchDTO = components['schemas']['AIReviewMatchDTO'];
export type AIReviewChangeDTO = components['schemas']['AIReviewChangeDTO'];
export type AIReviewExpenseInput = components['schemas']['AIReviewExpenseInputBody'];
export type AIReviewExpenseResponse = Omit<
  RawAIReviewExpenseResponse,
  'duplicates' | 'matches' | 'proposed_changes'
> & {
  duplicates: AIReviewDuplicateDTO[];
  matches: AIReviewMatchDTO[];
  proposed_changes: AIReviewChangeDTO[];
};
export type GroupSuggestionsResponse = Omit<
  RawGroupSuggestionsResponse,
  'tags' | 'metadata_keys' | 'payees' | 'descriptions' | 'payee_descriptions'
> & {
  tags: string[];
  metadata_keys: string[];
  payees: string[];
  descriptions: string[];
  payee_descriptions: Record<string, string[]>;
};

export type UserDTO = components['schemas']['UserDTO'];
export type GroupMemberDTO = components['schemas']['GroupMemberDTO'];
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

export type OAuthAppDTO = components['schemas']['OAuthAppDTO'];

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

export type RefundDTO = Omit<RawRefundDTO, 'refunded_items' | 'receipt_attachments'> & {
  refunded_items: RefundItemDTO[];
  receipt_attachments: ReceiptAttachmentDTO[];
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

export type ConvertExpenseToRefundInput = components['schemas']['ConvertExpenseToRefundInputBody'];

export type SpendingItemDTO = Omit<RawSpendingItemDTO, 'tags'> & {
  tags: string[];
};

export type SpendingTrendBucketDTO = components['schemas']['SpendingTrendBucketDTO'];
export type SpendingFixedVariableDTO = components['schemas']['SpendingFixedVariableDTO'];
export type SpendingMerchantDTO = components['schemas']['SpendingMerchantDTO'];
export type SpendingCategoryMoverDTO = components['schemas']['SpendingCategoryMoverDTO'];
export type SpendingDailyPointDTO = components['schemas']['SpendingDailyPointDTO'];

export type SpendingWrappedDTO = Omit<RawSpendingWrappedDTO, 'by_member'> & {
  by_member?: SpendingMemberShareDTO[];
};

export type SpendingInsightsDTO = Omit<RawSpendingInsightsDTO, 'category_movers'> & {
  category_movers?: SpendingCategoryMoverDTO[];
};

export type SpendingSummaryDTO = Omit<
  RawSpendingSummaryDTO,
  | 'available_categories'
  | 'available_tags'
  | 'by_category'
  | 'by_tag'
  | 'trends'
  | 'items'
  | 'top_merchants'
  | 'insights'
  | 'daily_net'
  | 'wrapped'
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
export type PutGroupBudgetsBody = RawPutGroupBudgetsBody;
export type SpendingSharedPersonalDTO = components['schemas']['SpendingSharedPersonalDTO'];
export type SpendingMemberShareDTO = components['schemas']['SpendingMemberShareDTO'];

export type SettlementDetailExpenseDTO = Omit<RawSettlementDetailExpenseDTO, 'tags'> & {
  tags: string[];
};
export type SettlementDetailRefundDTO = Omit<RawSettlementDetailRefundDTO, 'tags'> & {
  tags: string[];
};
export type SettlementDetailAdjustmentDTO = Omit<RawSettlementDetailAdjustmentDTO, 'tags'> & {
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
  | 'available_tags'
  | 'has_untagged'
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
  available_tags: string[];
  has_untagged: boolean;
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

export type EditPreviewResponse = Omit<RawEditPreviewResponse, 'updated_splits' | 'previews'> & {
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

export type MaintenanceStatusDTO = components['schemas']['MaintenanceStatusDTO'];

export interface MaintenanceState {
  enabled: boolean;
  message: string;
  started_at?: string | null;
  expected_duration_minutes?: number | null;
  eta?: string | null;
  updated_at?: string;
}

export type ReceiptConfigDTO = components['schemas']['ReceiptConfigOutputBody'];

export type ScanReceiptLineItem = components['schemas']['LineItem'];
export type ReceiptAttachmentDTO = components['schemas']['ReceiptAttachmentDTO'];
export type MatchedRefundItem = components['schemas']['MatchedRefundItem'];
export type ScanReceiptResponse = Omit<
  RawScanReceiptResponse,
  'items' | 'suggested_tags' | 'warnings' | 'attachments'
> & {
  attachments: ReceiptAttachmentDTO[];
  items: ScanReceiptLineItem[];
  suggested_tags: string[];
  warnings: string[];
};
export type ScanRefundReceiptResponse = Omit<
  RawScanRefundReceiptResponse,
  'attachments' | 'matched_items' | 'warnings'
> & {
  attachments: ReceiptAttachmentDTO[];
  matched_items: MatchedRefundItem[];
  warnings: string[];
};

export interface SpendingExportFilters {
  period: 'rolling' | 'month' | 'quarter' | 'year' | 'all_time';
  month?: string;
  quarter?: string;
  year?: string;
  days?: 30 | 90 | 365;
  to?: string;
  scope: 'group' | 'my_share';
  category?: string;
  categories?: string[];
  tag?: string;
  tags?: string[];
  untagged?: boolean;
  excludeCategories?: string[];
  excludeTags?: string[];
  excludeUntagged?: boolean;
  involvedOnly?: boolean;
  sharedOnly?: boolean;
}

export interface UnreadNotificationsDTO {
  total_unread: number;
  by_group: Record<string, number>;
  seen_at?: string;
}

export interface MarkNotificationsReadDTO {
  total_unread: number;
  by_group: Record<string, number>;
  cleared_total: number;
  cleared_by_group: Record<string, number>;
  seen_at: string;
}
