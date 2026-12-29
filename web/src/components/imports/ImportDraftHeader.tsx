import type { RefObject } from 'react';
import type {
  ImportDraftDTO,
  ImportDraftRowDTO,
  SplitwiseBalancePreview,
} from '../../api/client';
import { formatMinor } from '../../lib/money';
import {
  parserModeBadgeClass,
  SOURCE_LABELS,
  type CommitSuccessSummary,
  type DiscardDraftTarget,
  type DraftFilterMode,
  type DraftStats,
} from './importRowHelpers';

interface ImportCommitBannerProps {
  commitSuccess: CommitSuccessSummary;
  groupName: string;
  onViewLedger: () => void;
}

export function ImportCommitBanner({
  commitSuccess,
  groupName,
  onViewLedger,
}: ImportCommitBannerProps) {
  return (
    <div className="alert alert-ok import-commit-banner" role="status">
      <span>
        {commitSuccess.replaced > 0 ? (
          <>
            Committed{' '}
            <strong>
              {commitSuccess.expenses} new{' '}
              {commitSuccess.expenses === 1 ? 'expense' : 'expenses'}
            </strong>
            ,{' '}
            <strong>
              {commitSuccess.replaced}{' '}
              {commitSuccess.replaced === 1 ? 'replacement' : 'replacements'}
            </strong>
            , and{' '}
            <strong>
              {commitSuccess.refunds}{' '}
              {commitSuccess.refunds === 1 ? 'linked refund' : 'linked refunds'}
            </strong>
            {commitSuccess.settlements > 0 && (
              <>
                , and{' '}
                <strong>
                  {commitSuccess.settlements}{' '}
                  {commitSuccess.settlements === 1 ? 'settlement' : 'settlements'}
                </strong>
              </>
            )}{' '}
            to {groupName}.
          </>
        ) : (
          <>
            Committed{' '}
            <strong>
              {commitSuccess.expenses}{' '}
              {commitSuccess.expenses === 1 ? 'expense' : 'expenses'}
            </strong>
            {commitSuccess.refunds > 0 || commitSuccess.settlements === 0 ? (
              <>
                {commitSuccess.settlements > 0 ? ', ' : ' and '}
                <strong>
                  {commitSuccess.refunds}{' '}
                  {commitSuccess.refunds === 1 ? 'linked refund' : 'linked refunds'}
                </strong>
              </>
            ) : null}
            {commitSuccess.settlements > 0 && (
              <>
                {commitSuccess.refunds > 0 ? ', and ' : ' and '}
                <strong>
                  {commitSuccess.settlements}{' '}
                  {commitSuccess.settlements === 1 ? 'settlement' : 'settlements'}
                </strong>
              </>
            )}{' '}
            to {groupName}.
          </>
        )}
        {commitSuccess.cleared ? ' Draft is now fully committed.' : ''}
      </span>
      <button
        type="button"
        className="btn btn-primary btn-sm"
        onClick={onViewLedger}
      >
        View Ledger
      </button>
    </div>
  );
}

interface ImportDraftHeaderProps {
  reviewHeadingId: string;
  reviewHeadingRef: RefObject<HTMLHeadingElement | null>;
  activeDraft: ImportDraftDTO;
  draftStats: DraftStats;
  groupName: string;
  groupCurrency?: string;
  balancePreview: SplitwiseBalancePreview | null;
  draftMemberNames: Record<string, string>;
  commitSummaryLabel: string;
  globalBusy: boolean;
  filterMode: DraftFilterMode;
  filteredRows: ImportDraftRowDTO[];
  compactView: boolean;
  onCommitSelected: () => void;
  onRequestDiscardDraft: (target: DiscardDraftTarget) => void;
  onFilterModeChange: (mode: DraftFilterMode) => void;
  onBulkSelect: (mode: 'all' | 'none' | 'deselect_duplicates') => void;
  onToggleCompactView: () => void;
}

export function ImportDraftHeader({
  reviewHeadingId,
  reviewHeadingRef,
  activeDraft,
  draftStats,
  groupName,
  groupCurrency,
  balancePreview,
  draftMemberNames,
  commitSummaryLabel,
  globalBusy,
  filterMode,
  filteredRows,
  compactView,
  onCommitSelected,
  onRequestDiscardDraft,
  onFilterModeChange,
  onBulkSelect,
  onToggleCompactView,
}: ImportDraftHeaderProps) {
  return (
    <>
      <div className="import-review-header">
        <div className="stack-sm" style={{ gap: '0.35rem', minInlineSize: 0 }}>
          <div className="card-title-row">
            <h2
              id={reviewHeadingId}
              ref={reviewHeadingRef}
              tabIndex={-1}
              className="import-heading"
              style={{ margin: 0 }}
            >
              {activeDraft.filename_hint || `${SOURCE_LABELS[activeDraft.source]} statement`}
            </h2>
            <span className="badge badge-accent">
              {SOURCE_LABELS[activeDraft.source]}
            </span>
            <span className={parserModeBadgeClass(activeDraft.parser_mode)}>
              {activeDraft.parser_mode}
            </span>
            <span className="badge">🔒 Private Draft</span>
          </div>
          <div className="flex-wrap tabular">
            <span className="badge">{draftStats.total} total</span>
            <span className="badge badge-accent">
              {draftStats.selectedTotal} selected
            </span>
            {draftStats.duplicates > 0 && (
              <span className="badge badge-warn">
                {draftStats.duplicates}{' '}
                {draftStats.duplicates === 1 ? 'duplicate' : 'duplicates'}
              </span>
            )}
            {draftStats.settlementsTotal > 0 && (
              <span className="badge badge-accent">
                {draftStats.settlementsTotal}{' '}
                {draftStats.settlementsTotal === 1 ? 'settlement' : 'settlements'}
              </span>
            )}
            {draftStats.refundsTotal > 0 && (
              <span className="badge badge-ok">
                {draftStats.refundsTotal}{' '}
                {draftStats.refundsTotal === 1 ? 'refund' : 'refunds'}
              </span>
            )}
            {draftStats.committed > 0 && (
              <span className="badge badge-ok">
                {draftStats.committed} committed
              </span>
            )}
            {draftStats.dirtyCount > 0 && (
              <span className="badge badge-warn">
                {draftStats.dirtyCount} unsaved
              </span>
            )}
          </div>
        </div>

        <div className="flex-wrap import-review-actions">
          <button
            type="button"
            className="btn btn-primary"
            disabled={globalBusy || draftStats.selectedTotal === 0}
            onClick={onCommitSelected}
          >
            {commitSummaryLabel}
          </button>
          <button
            type="button"
            className="btn btn-danger btn-sm"
            disabled={globalBusy}
            onClick={() =>
              onRequestDiscardDraft({
                id: activeDraft.id,
                label:
                  activeDraft.filename_hint ||
                  `${SOURCE_LABELS[activeDraft.source]} statement`,
              })
            }
          >
            Discard Draft
          </button>
        </div>
      </div>

      {activeDraft.pending_stubs && activeDraft.pending_stubs.length > 0 && (
        <div className="import-info-note" role="status">
          <strong>Pending placeholder members:</strong>{' '}
          {activeDraft.pending_stubs.map((s) => s.name).join(', ')} will be added to{' '}
          <strong>{groupName}</strong> only when you commit rows referencing them (they cannot sign in).
        </div>
      )}

      {balancePreview && (
        <div className="import-balance-preview stack-sm" aria-label="Splitwise balance preview">
          <div className="flex-between">
            <strong>Initial Splitwise parse net</strong>
            {balancePreview.opening_balance_row_count > 0 && (
              <span className="badge badge-accent">
                {balancePreview.opening_balance_row_count} opening balance{' '}
                {balancePreview.opening_balance_row_count === 1 ? 'row' : 'rows'} included
              </span>
            )}
          </div>
          <p className="hint" style={{ margin: 0 }}>
            Snapshot of the parsed Splitwise export (excludes existing ledger balances, deselections, and edits). Sign key: <strong>+ owed / − owes</strong>.
          </p>
          <div className="import-balance-grid tabular">
            {Object.keys(balancePreview.pre_cutoff_balances).length === 0 &&
              Object.keys(balancePreview.expected_post_import_balances).length === 0 && (
                <div className="card-meta">
                  All settled up ({formatMinor(0, balancePreview.currency || groupCurrency)})
                </div>
              )}
            {Object.keys(balancePreview.pre_cutoff_balances).length > 0 && (
              <div>
                <div className="hint" style={{ fontWeight: 650 }}>Pre-cutoff net balance</div>
                <div className="card-meta">
                  {Object.entries(balancePreview.pre_cutoff_balances)
                    .map(([uid, minor]) => `${balancePreview.member_names[uid] || draftMemberNames[uid] || uid}: ${minor >= 0 ? '+' : ''}${formatMinor(minor, balancePreview.currency || groupCurrency)}`)
                    .join(' · ')}
                </div>
              </div>
            )}
            {Object.keys(balancePreview.expected_post_import_balances).length > 0 && (
              <div>
                <div className="hint" style={{ fontWeight: 650 }}>Parsed export net</div>
                <div className="card-meta">
                  {Object.entries(balancePreview.expected_post_import_balances)
                    .map(([uid, minor]) => `${balancePreview.member_names[uid] || draftMemberNames[uid] || uid}: ${minor >= 0 ? '+' : ''}${formatMinor(minor, balancePreview.currency || groupCurrency)}`)
                    .join(' · ')}
                </div>
              </div>
            )}
          </div>
        </div>
      )}

      {activeDraft.warnings.length > 0 && (
        <div className="alert alert-warn stack-sm" role="status" style={{ gap: '0.25rem' }}>
          {activeDraft.warnings.map((w, i) => (
            <div key={`${i}-${w}`}>{w}</div>
          ))}
        </div>
      )}

      {activeDraft.rows.length > 0 && (
        <div className="import-toolbar">
          <div className="import-filter-chips" role="group" aria-label="Filter draft rows">
            {(
              [
                ['all', `All (${draftStats.total})`],
                ['expenses', `Expenses (${draftStats.expensesTotal})`],
                ['settlements', `Settlements (${draftStats.settlementsTotal})`],
                ['duplicates', `Duplicates (${draftStats.duplicates})`],
              ] as Array<[DraftFilterMode, string]>
            ).map(([mode, label]) => (
              <button
                key={mode}
                type="button"
                className={`btn btn-sm${filterMode === mode ? ' btn-primary' : ''}`}
                aria-pressed={filterMode === mode}
                onClick={() => onFilterModeChange(mode)}
              >
                {label}
              </button>
            ))}
          </div>
          <div className="import-bulk-bar">
            {(() => {
              const visibleOpenCount = filteredRows.filter((r) => !r.committed_at).length;
              const visibleDupCount = filteredRows.filter(
                (r) =>
                  !r.committed_at &&
                  (Boolean(r.duplicate_of_expense_id) ||
                    r.duplicate_reason === 'existing_settlement'),
              ).length;
              const isFiltered = filterMode !== 'all';
              return (
                <>
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={globalBusy || visibleOpenCount === 0}
                    onClick={() => onBulkSelect('all')}
                  >
                    {isFiltered ? `Select visible (${visibleOpenCount})` : 'Select all'}
                  </button>
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={globalBusy || visibleOpenCount === 0}
                    onClick={() => onBulkSelect('none')}
                  >
                    {isFiltered ? `Deselect visible (${visibleOpenCount})` : 'Deselect all'}
                  </button>
                  {visibleDupCount > 0 && (
                    <button
                      type="button"
                      className="btn btn-sm"
                      disabled={globalBusy}
                      onClick={() => onBulkSelect('deselect_duplicates')}
                    >
                      Deselect duplicates
                    </button>
                  )}
                </>
              );
            })()}
            <button
              type="button"
              className="btn btn-sm"
              aria-pressed={compactView}
              onClick={onToggleCompactView}
            >
              {compactView ? 'Detailed view' : 'Compact view'}
            </button>
          </div>
        </div>
      )}
    </>
  );
}

interface ImportPaginationProps {
  safePage: number;
  totalPages: number;
  totalFilteredRows: number;
  onPageChange: (nextPage: number) => void;
}

export function ImportPagination({
  safePage,
  totalPages,
  totalFilteredRows,
  onPageChange,
}: ImportPaginationProps) {
  if (totalPages <= 1) {
    return null;
  }
  return (
    <nav className="import-pagination" aria-label="Draft rows pagination">
      <button
        type="button"
        className="btn btn-sm"
        disabled={safePage <= 0}
        onClick={() => onPageChange(Math.max(0, safePage - 1))}
      >
        Previous
      </button>
      <span className="hint tabular">
        Page {safePage + 1} of {totalPages} ({totalFilteredRows} rows)
      </span>
      <button
        type="button"
        className="btn btn-sm"
        disabled={safePage >= totalPages - 1}
        onClick={() => onPageChange(Math.min(totalPages - 1, safePage + 1))}
      >
        Next
      </button>
    </nav>
  );
}
