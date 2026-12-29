import type { components } from './schema';
import type {
  ExpenseDetailDTO,
  RefundDTO,
  SettlementDTO,
  UserDTO,
} from './types.ts';

export type RawImportDraftDTO = components['schemas']['ImportDraftDTO'];
export type RawImportDraftSummaryDTO = components['schemas']['ImportDraftSummaryDTO'];
export type RawImportDraftRowDTO = components['schemas']['ImportDraftRowDTO'];
export type RawListImportDraftsResponse = components['schemas']['ListImportDraftsOutputBody'];
export type RawCommitImportDraftResponse = components['schemas']['CommitImportDraftResponse'];
export type RawListImportBatchItemsResponse =
  components['schemas']['ListImportBatchItemsOutputBody'];

export type ImportBatchItemPageDTO = components['schemas']['ImportBatchItemPageDTO'];
export type ImportBatchItemsPageResponse = {
  items: ImportBatchItemPageDTO[];
  total_count: number;
  offset: number;
  limit: number;
  has_more: boolean;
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
