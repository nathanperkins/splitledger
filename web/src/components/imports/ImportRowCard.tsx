import type {
  GroupDetailDTO,
  GroupMemberDTO,
  ImportDraftDTO,
  ImportDraftRowDTO,
} from '../../api/client';
import { formatDateWithYear } from '../../lib/dates';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import {
  currencyExponent,
  currencyInputMode,
  currencySymbol,
  formatForeignBadge,
  formatMinor,
  normalizeCurrency,
  parseDecimalToMinor,
} from '../../lib/money';
import type { TextSuggestionsData } from '../../lib/textSuggestions';
import { ImportCompactRow } from './ImportCompactRow';
import { ImportExpenseRowFields } from './ImportExpenseRowFields';
import {
  buildRowFormState,
  formatMetadataCountLabel,
  isRowDirty,
  SETTLEMENT_METHOD_LABELS,
  SPLIT_MODE_LABELS,
  type DiscardRowTarget,
  type ParentExpenseOption,
  type RowFormState,
} from './importRowHelpers';
import { ImportSettlementRowFields } from './ImportSettlementRowFields';

interface ImportRowCardProps {
  activeDraft: ImportDraftDTO;
  row: ImportDraftRowDTO;
  rowForm: RowFormState | undefined;
  group: GroupDetailDTO;
  currentUserId: string;
  draftMembers: GroupMemberDTO[];
  draftMemberNames: Record<string, string>;
  suggestedTags: string[];
  suggestedMetadataKeys: string[];
  textSuggestions?: TextSuggestionsData;
  parentOptions: ParentExpenseOption[];
  parentOptionsError: boolean;
  compactView: boolean;
  isExpanded: boolean;
  isSaving: boolean;
  isDeleting: boolean;
  isMarkedSaved: boolean;
  rowError: string | undefined;
  globalRowLock: boolean;
  updateRowField: (rowId: string, updater: (prev: RowFormState) => RowFormState) => void;
  onToggleSelected: (row: ImportDraftRowDTO, nextSelected: boolean) => void;
  onToggleReplace: (row: ImportDraftRowDTO, nextReplace: boolean) => void;
  onSaveRow: (row: ImportDraftRowDTO) => void;
  onRequestDiscardRow: (target: DiscardRowTarget) => void;
  onToggleExpandRow: (rowId: string) => void;
}

export function ImportRowCard({
  activeDraft,
  row,
  rowForm,
  group,
  currentUserId,
  draftMembers,
  draftMemberNames,
  suggestedTags,
  suggestedMetadataKeys,
  textSuggestions,
  parentOptions,
  parentOptionsError,
  compactView,
  isExpanded,
  isSaving,
  isDeleting,
  isMarkedSaved,
  rowError,
  globalRowLock,
  updateRowField,
  onToggleSelected,
  onToggleReplace,
  onSaveRow,
  onRequestDiscardRow,
  onToggleExpandRow,
}: ImportRowCardProps) {
  const isCommitted = Boolean(row.committed_at);
  const local = rowForm ?? buildRowFormState(row, draftMembers, group.currency);
  const dirty = isRowDirty(row, local, draftMembers, group.currency);
  const isSaved = isMarkedSaved && !dirty;
  const isSettlement = isCommitted ? Boolean(row.is_settlement) : local.isSettlement;
  const isOpeningBalance = row.metadata?.splitwise_opening_balance === 'true';
  const isDup =
    !isCommitted &&
    (Boolean(row.duplicate_of_expense_id) || row.duplicate_reason === 'existing_settlement');
  const isReplace = !isCommitted && !local.isRefund && !isSettlement && local.replaceExisting;
  const replaceTargetMissing =
    isReplace && !row.replace_expense_description && Boolean(row.replace_expense_id);
  const isUnlinkedRefund =
    !isCommitted && !isSettlement && local.isRefund && !local.suggestedParentExpenseId.trim();
  const needsParentLink = isUnlinkedRefund && local.selected;
  const controlsDisabled = isCommitted || isSaving || isDeleting || globalRowLock;
  const fromName = draftMemberNames[local.paidByUserId] ?? local.paidByUserId;
  const toName = local.settlementToUserId
    ? (draftMemberNames[local.settlementToUserId] ?? local.settlementToUserId)
    : 'Select recipient';
  const rowTitle = isSettlement
    ? `${fromName} → ${toName}`
    : formatExpenseTitle(local.payee, local.description) ||
      formatExpenseTitle(row.payee, row.description);
  const rowCur = normalizeCurrency(row.currency || group.currency);
  const rowSym = currencySymbol(rowCur);
  const rowStep = currencyExponent(rowCur) === 0 ? '1' : '0.01';
  const rowInputMode = currencyInputMode(rowCur);
  const rowFxBadge = formatForeignBadge(
    row.original_amount_minor,
    row.original_currency,
    row.amount_minor,
    rowCur,
  );
  const splitLabel = isSettlement
    ? SETTLEMENT_METHOD_LABELS[local.settlementMethod] || 'Bank'
    : local.isRefund
      ? 'Refund'
      : local.splitMode === 'default'
        ? 'Default split'
        : SPLIT_MODE_LABELS[local.splitMode];

  const rowIdPrefix = `import-row-${row.id}`;
  const checkId = `${rowIdPrefix}-selected`;
  const replaceCheckId = `${rowIdPrefix}-replace`;
  const descId = `${rowIdPrefix}-desc`;
  const dateId = `${rowIdPrefix}-date`;
  const amtId = `${rowIdPrefix}-amount`;
  const tagsId = `${rowIdPrefix}-tags`;
  const paidById = `${rowIdPrefix}-paid-by`;
  const splitModeId = `${rowIdPrefix}-split-mode`;
  const refundToggleId = `${rowIdPrefix}-is-refund`;
  const parentSelectId = `${rowIdPrefix}-parent`;

  const hasSuggestedOption =
    Boolean(row.suggested_parent_expense_id) &&
    !parentOptions.some((o) => o.id === row.suggested_parent_expense_id);

  if (compactView && !isExpanded) {
    return (
      <ImportCompactRow
        row={row}
        local={local}
        checkId={checkId}
        rowTitle={rowTitle}
        rowCur={rowCur}
        rowFxBadge={rowFxBadge}
        splitLabel={splitLabel}
        isCommitted={isCommitted}
        isOpeningBalance={isOpeningBalance}
        isSettlement={isSettlement}
        isDup={isDup}
        isReplace={isReplace}
        needsParentLink={needsParentLink}
        dirty={dirty}
        rowError={rowError}
        controlsDisabled={controlsDisabled}
        onToggleSelected={onToggleSelected}
        onExpandRow={onToggleExpandRow}
      />
    );
  }

  return (
    <article
      className={`import-row-card${isCommitted ? ' is-committed' : ''}${isDup ? ' is-duplicate' : ''}${needsParentLink ? ' is-warning' : ''}`}
      data-row-id={row.id}
    >
      <div className="import-row-head">
        <label htmlFor={checkId} className="import-row-select-label">
          <input
            id={checkId}
            type="checkbox"
            checked={isCommitted ? false : local.selected}
            disabled={controlsDisabled}
            onChange={(e) => onToggleSelected(row, e.target.checked)}
          />
          <span className="import-row-title">{rowTitle}</span>
        </label>

        <div className="flex-wrap">
          {compactView && !isCommitted && (
            <button type="button" className="btn btn-sm" onClick={() => onToggleExpandRow(row.id)}>
              Collapse
            </button>
          )}
          {isCommitted && <span className="badge badge-ok">Committed</span>}
          {isOpeningBalance && <span className="badge badge-accent">Opening Balance</span>}
          {isSettlement && (
            <span className="badge badge-accent">
              Settlement · {SETTLEMENT_METHOD_LABELS[local.settlementMethod] || 'Bank'}
            </span>
          )}
          {rowFxBadge && <span className="badge badge-fx tabular">{rowFxBadge}</span>}
          {isDup && (
            <span className="badge badge-warn">
              {row.duplicate_reason === 'existing_settlement'
                ? 'Duplicate Settlement'
                : 'Possible Duplicate'}
            </span>
          )}
          {isReplace && <span className="badge badge-accent">Will replace</span>}
          {(isCommitted ? row.is_refund : local.isRefund) && (
            <span className="badge badge-accent">Refund</span>
          )}
          {dirty && <span className="badge badge-warn">Unsaved changes</span>}
          {isSaved && <span className="badge badge-ok">Saved</span>}
          <span className="import-row-amount mono tabular">
            {(isCommitted ? row.is_refund : local.isRefund) ? '-' : ''}
            {formatMinor(
              isCommitted
                ? row.amount_minor
                : (parseDecimalToMinor(local.amountDollars, rowCur) ?? row.amount_minor),
              rowCur,
            )}
          </span>
        </div>
      </div>

      {isDup && isSettlement && (
        <div className="import-dup-note">
          <strong>{row.duplicate_reason_label || 'Matches existing settlement'}:</strong> A
          settlement with the same sender, recipient, amount, and date already exists in{' '}
          {group.name}. Unchecked by default to avoid double-counting.
        </div>
      )}

      {(isDup || isReplace) && !local.isRefund && !isSettlement && (
        <div className="import-dup-note">
          <div>
            {replaceTargetMissing ? (
              <>
                <strong>Replacement target missing:</strong> The selected existing expense is no
                longer active. Uncheck <strong>Replace existing</strong> below before committing.
              </>
            ) : isReplace ? (
              <>
                <strong>Will replace:</strong> Updates existing expense{' '}
                <strong>
                  {row.replace_expense_description ||
                    row.duplicate_of_description ||
                    'in this group'}
                </strong>{' '}
                in place — preserving its ID, history, comments, reactions, existing metadata
                (merging or overwriting any added here), receipt photo, and linked refunds.
              </>
            ) : (
              <>
                <strong>{row.duplicate_reason_label || 'Possible duplicate'}:</strong> Matches
                existing expense <strong>{row.duplicate_of_description || 'in this group'}</strong>.
                Unchecked by default — check the box above to import as a separate expense, or check{' '}
                <strong>Replace existing</strong> below to update it in place.
              </>
            )}
          </div>
          <div className="import-dup-actions">
            <label htmlFor={replaceCheckId} className="import-replace-toggle">
              <input
                id={replaceCheckId}
                type="checkbox"
                checked={local.replaceExisting}
                disabled={controlsDisabled}
                onChange={(e) => onToggleReplace(row, e.target.checked)}
              />
              <span>Replace existing</span>
            </label>
          </div>
        </div>
      )}

      {needsParentLink ? (
        <div className="import-dup-note">
          <strong>Parent expense required:</strong> Link an existing expense below before committing
          this refund.
        </div>
      ) : isUnlinkedRefund ? (
        <div className="import-info-note">
          <strong>Unlinked refund:</strong> No matching parent expense found yet. Link an existing
          expense below before checking and committing this refund.
        </div>
      ) : null}

      {rowError && (
        <div className="alert alert-danger" role="alert">
          {rowError}
        </div>
      )}

      {isCommitted ? (
        <div className="card-meta tabular">
          {formatDateWithYear(row.row_date)} ·{' '}
          {row.is_settlement
            ? `Settlement · ${draftMemberNames[row.paid_by_user_id] ?? row.paid_by_user_id} → ${draftMemberNames[row.settlement_to_user_id ?? ''] ?? row.settlement_to_user_id} via ${SETTLEMENT_METHOD_LABELS[row.settlement_method ?? 'bank'] || 'Bank'}${row.note ? ` · ${row.note}` : ''}`
            : row.is_refund
              ? `Linked refund${row.suggested_parent_description ? ` on ${row.suggested_parent_description}` : ''}`
              : `Imported expense · ${row.category || 'Other'}${row.tags.length > 0 ? ` · ${row.tags.map((t) => `#${t}`).join(' ')}` : ''}${Object.keys(row.metadata).length > 0 ? ` · ${formatMetadataCountLabel(Object.keys(row.metadata).length)}` : ''}`}
        </div>
      ) : isSettlement ? (
        <ImportSettlementRowFields
          draftId={activeDraft.id}
          row={row}
          local={local}
          currentUserId={currentUserId}
          draftMembers={draftMembers}
          draftMemberNames={draftMemberNames}
          rowIdPrefix={rowIdPrefix}
          dateId={dateId}
          amtId={amtId}
          rowSym={rowSym}
          rowStep={rowStep}
          rowInputMode={rowInputMode}
          rowFxBadge={rowFxBadge}
          isCommitted={isCommitted}
          controlsDisabled={controlsDisabled}
          dirty={dirty}
          isSaving={isSaving}
          isDeleting={isDeleting}
          fromName={fromName}
          toName={toName}
          rowTitle={rowTitle}
          updateRowField={updateRowField}
          onSaveRow={onSaveRow}
          onRequestDiscardRow={onRequestDiscardRow}
        />
      ) : (
        <ImportExpenseRowFields
          draftId={activeDraft.id}
          parserMode={activeDraft.parser_mode}
          row={row}
          local={local}
          currentUserId={currentUserId}
          groupCurrency={group.currency}
          groupCategories={group.categories}
          draftMembers={draftMembers}
          draftMemberNames={draftMemberNames}
          suggestedTags={suggestedTags}
          suggestedMetadataKeys={suggestedMetadataKeys}
          textSuggestions={textSuggestions}
          parentOptions={parentOptions}
          parentOptionsError={parentOptionsError}
          rowIdPrefix={rowIdPrefix}
          descId={descId}
          dateId={dateId}
          amtId={amtId}
          tagsId={tagsId}
          paidById={paidById}
          splitModeId={splitModeId}
          refundToggleId={refundToggleId}
          parentSelectId={parentSelectId}
          rowSym={rowSym}
          rowStep={rowStep}
          rowInputMode={rowInputMode}
          rowFxBadge={rowFxBadge}
          hasSuggestedOption={hasSuggestedOption}
          isCommitted={isCommitted}
          controlsDisabled={controlsDisabled}
          dirty={dirty}
          isSaving={isSaving}
          isDeleting={isDeleting}
          rowTitle={rowTitle}
          updateRowField={updateRowField}
          onSaveRow={onSaveRow}
          onRequestDiscardRow={onRequestDiscardRow}
        />
      )}
    </article>
  );
}
