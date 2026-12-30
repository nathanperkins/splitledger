import type { components } from './schema';
import type { ExpenseDetailDTO, RefundDTO, SettlementDTO, UserDTO } from './types.ts';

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

export type ImportDraftRowDTO = Omit<RawImportDraftRowDTO, 'tags' | 'split_config' | 'metadata'> & {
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
  | 'draft'
  | 'committed_expenses'
  | 'replaced_expenses'
  | 'committed_refunds'
  | 'committed_settlements'
> & {
  draft: ImportDraftDTO;
  committed_expenses: ExpenseDetailDTO[];
  replaced_expenses: ExpenseDetailDTO[];
  committed_refunds: RefundDTO[];
  committed_settlements: SettlementDTO[];
};

export type RawSplitwiseGroupSummary = components['schemas']['SplitwiseGroupSummary'];
export type RawSplitwiseInspectResponse = components['schemas']['SplitwiseInspectResponse'];
export type RawSplitwiseBalancePreview = components['schemas']['SplitwiseBalancePreview'];
export type RawSplitwiseParseResponse = components['schemas']['SplitwiseParseResponse'];

export type SplitwiseMemberInfo = components['schemas']['SplitwiseMemberInfo'];
export type SplitwiseFriendSummary = components['schemas']['SplitwiseFriendSummary'];

export type SplitwiseGroupSummary = Omit<RawSplitwiseGroupSummary, 'members' | 'friends'> & {
  members: SplitwiseMemberInfo[];
  friends?: SplitwiseFriendSummary[] | null;
};

export type SplitwiseInspectResponse = Omit<RawSplitwiseInspectResponse, 'groups'> & {
  groups: SplitwiseGroupSummary[];
};

export interface SplitwiseMemberMappingAction {
  action: 'map' | 'create_stub' | 'skip';
  user_id?: string;
  name?: string;
}

export type SplitwiseSkipStats = components['schemas']['SplitwiseSkipStats'];
export type SplitwiseBalancePreview = Omit<RawSplitwiseBalancePreview, 'skipped'> & {
  skipped: SplitwiseSkipStats;
};

export type SplitwiseParseResponse = Omit<
  RawSplitwiseParseResponse,
  'draft' | 'balance_preview'
> & {
  draft: ImportDraftDTO;
  balance_preview: SplitwiseBalancePreview;
};
