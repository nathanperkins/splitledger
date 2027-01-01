import { useMemo } from 'react';
import type {
  GroupMemberDTO,
  ImportDraftRowDTO,
  ImportParserMode,
  ImportRowSplitMode,
} from '../../api/client';
import { formatShortDate } from '../../lib/dates';
import { formatMinor } from '../../lib/money';
import {
  EMPTY_SUGGESTIONS,
  lookupPayeeDescriptions,
  type TextSuggestionsData,
} from '../../lib/textSuggestions';
import { AutocompleteInput } from '../expenses/AutocompleteInput';
import { MetadataPairsEditor } from '../expenses/MetadataPairsEditor';
import { TagsAutocompleteInput } from '../expenses/TagsAutocompleteInput';
import {
  formatMetadataCountLabel,
  SPLIT_MODE_LABELS,
  type DiscardRowTarget,
  type ParentExpenseOption,
  type RowFormState,
} from './importRowHelpers';
import { ImportSplitControls } from './ImportSplitControls';

interface ImportExpenseRowFieldsProps {
  draftId: string;
  parserMode: ImportParserMode;
  row: ImportDraftRowDTO;
  local: RowFormState;
  currentUserId: string;
  groupCurrency?: string;
  groupCategories: string[];
  draftMembers: GroupMemberDTO[];
  draftMemberNames: Record<string, string>;
  suggestedTags: string[];
  suggestedMetadataKeys: string[];
  textSuggestions?: TextSuggestionsData;
  parentOptions: ParentExpenseOption[];
  parentOptionsError: boolean;
  rowIdPrefix: string;
  descId: string;
  dateId: string;
  amtId: string;
  tagsId: string;
  paidById: string;
  splitModeId: string;
  refundToggleId: string;
  parentSelectId: string;
  rowSym: string;
  rowStep: string;
  rowInputMode: 'numeric' | 'decimal';
  rowFxBadge: string | null;
  hasSuggestedOption: boolean;
  isCommitted: boolean;
  controlsDisabled: boolean;
  dirty: boolean;
  isSaving: boolean;
  isDeleting: boolean;
  rowTitle: string;
  updateRowField: (rowId: string, updater: (prev: RowFormState) => RowFormState) => void;
  onSaveRow: (row: ImportDraftRowDTO) => void;
  onRequestDiscardRow: (target: DiscardRowTarget) => void;
}

export function ImportExpenseRowFields({
  draftId,
  parserMode,
  row,
  local,
  currentUserId,
  groupCurrency,
  groupCategories,
  draftMembers,
  draftMemberNames,
  suggestedTags,
  suggestedMetadataKeys,
  textSuggestions,
  parentOptions,
  parentOptionsError,
  rowIdPrefix,
  descId,
  dateId,
  amtId,
  tagsId,
  paidById,
  splitModeId,
  refundToggleId,
  parentSelectId,
  rowSym,
  rowStep,
  rowInputMode,
  rowFxBadge,
  hasSuggestedOption,
  isCommitted,
  controlsDisabled,
  dirty,
  isSaving,
  isDeleting,
  rowTitle,
  updateRowField,
  onSaveRow,
  onRequestDiscardRow,
}: ImportExpenseRowFieldsProps) {
  const prioritizedDescriptions = useMemo(
    () => lookupPayeeDescriptions(textSuggestions, local.payee),
    [textSuggestions, local.payee],
  );

  return (
    <>
      <div className="import-row-grid">
        <div className="field import-field-payee">
          <label htmlFor={`${descId}-payee`}>Payee</label>
          <AutocompleteInput
            id={`${descId}-payee`}
            className="input input-compact"
            maxLength={120}
            placeholder="Optional"
            listboxLabel="Payee suggestions"
            disabled={controlsDisabled}
            value={local.payee}
            suggestions={textSuggestions?.payees ?? EMPTY_SUGGESTIONS}
            onChange={(next) =>
              updateRowField(row.id, (prev) => ({
                ...prev,
                payee: next,
              }))
            }
          />
        </div>

        <div className="field import-field-desc">
          <label htmlFor={descId}>Description</label>
          <AutocompleteInput
            id={descId}
            className="input input-compact"
            maxLength={200}
            placeholder="Optional"
            listboxLabel="Description suggestions"
            disabled={controlsDisabled}
            value={local.description}
            suggestions={textSuggestions?.descriptions ?? EMPTY_SUGGESTIONS}
            prioritized={prioritizedDescriptions}
            onChange={(next) =>
              updateRowField(row.id, (prev) => ({
                ...prev,
                description: next,
              }))
            }
          />
        </div>

        <div className="field">
          <label htmlFor={dateId}>Date</label>
          <input
            id={dateId}
            type="date"
            className="input input-compact mono"
            disabled={controlsDisabled}
            value={local.rowDate}
            onChange={(e) =>
              updateRowField(row.id, (prev) => ({
                ...prev,
                rowDate: e.target.value,
              }))
            }
          />
        </div>

        <div className="field">
          <label htmlFor={amtId}>Amount ({rowSym})</label>
          <input
            id={amtId}
            type="number"
            inputMode={rowInputMode}
            step={rowStep}
            min={rowStep}
            className="input input-compact mono tabular"
            disabled={controlsDisabled}
            value={local.amountDollars}
            onChange={(e) =>
              updateRowField(row.id, (prev) => ({
                ...prev,
                amountDollars: e.target.value,
              }))
            }
          />
          {rowFxBadge && !isCommitted && (
            <span className="hint">
              Changing the amount clears imported original-currency FX metadata.
            </span>
          )}
        </div>

        <div className="field">
          <label htmlFor={`import-row-cat-${row.id}`}>Category</label>
          <select
            id={`import-row-cat-${row.id}`}
            className="input input-compact"
            disabled={controlsDisabled || local.isRefund}
            value={local.category}
            onChange={(e) =>
              updateRowField(row.id, (prev) => ({
                ...prev,
                category: e.target.value,
              }))
            }
          >
            {row.category &&
              !groupCategories.some((c) => c.toLowerCase() === row.category.toLowerCase()) && (
                <option value={row.category}>{row.category} (archived)</option>
              )}
            {groupCategories.map((cat) => (
              <option key={cat} value={cat}>
                {cat}
              </option>
            ))}
          </select>
        </div>

        <div className="field import-field-tags">
          <TagsAutocompleteInput
            id={tagsId}
            label="Tags"
            compact
            showSuggestionsOnlyWhenFocused
            placeholder="groceries, dining"
            availableTags={suggestedTags}
            disabled={controlsDisabled}
            value={local.tagsText}
            onChange={(next) =>
              updateRowField(row.id, (prev) => ({
                ...prev,
                tagsText: next,
              }))
            }
          />
        </div>

        <div className="field">
          <label htmlFor={paidById}>Paid by</label>
          <select
            id={paidById}
            className="input input-compact"
            disabled={controlsDisabled}
            value={local.paidByUserId}
            onChange={(e) =>
              updateRowField(row.id, (prev) => ({
                ...prev,
                paidByUserId: e.target.value,
              }))
            }
          >
            {draftMembers.map((m) => (
              <option key={m.id} value={m.id}>
                {draftMemberNames[m.id] ?? m.name}
                {m.id === currentUserId ? ' (You)' : ''}
              </option>
            ))}
          </select>
        </div>

        <div className="field">
          <label htmlFor={splitModeId}>Split mode</label>
          <select
            id={splitModeId}
            className="input input-compact"
            disabled={controlsDisabled || local.isRefund}
            value={local.isRefund ? 'default' : local.splitMode}
            onChange={(e) =>
              updateRowField(row.id, (prev) => ({
                ...prev,
                splitMode: e.target.value as ImportRowSplitMode,
              }))
            }
          >
            {(
              ['default', 'equal', 'exact', 'percent', 'shares', 'personal'] as ImportRowSplitMode[]
            ).map((mode) => (
              <option key={mode} value={mode}>
                {SPLIT_MODE_LABELS[mode]}
              </option>
            ))}
          </select>
        </div>

        {(local.note || parserMode === 'splitwise_json') && (
          <div className="field import-field-desc">
            <label htmlFor={`${rowIdPrefix}-note`}>Note (saved as comment)</label>
            <input
              id={`${rowIdPrefix}-note`}
              type="text"
              className="input input-compact"
              maxLength={500}
              placeholder="Optional note"
              disabled={controlsDisabled}
              value={local.note}
              onChange={(e) =>
                updateRowField(row.id, (prev) => ({
                  ...prev,
                  note: e.target.value,
                }))
              }
            />
          </div>
        )}
      </div>

      {!local.isRefund && (
        <ImportSplitControls
          row={row}
          local={local}
          groupCurrency={groupCurrency}
          draftMembers={draftMembers}
          draftMemberNames={draftMemberNames}
          disabled={controlsDisabled}
          updateRowField={updateRowField}
        />
      )}

      {!local.isRefund && (
        <div className="import-metadata-wrap">
          <MetadataPairsEditor
            idPrefix={`${rowIdPrefix}-meta`}
            pairs={local.metadataPairs}
            existingKeys={suggestedMetadataKeys}
            disabled={controlsDisabled}
            onChange={(next) =>
              updateRowField(row.id, (prev) => ({
                ...prev,
                metadataPairs: next,
              }))
            }
          />
        </div>
      )}

      <div className="import-refund-row">
        <label htmlFor={refundToggleId} className="checkbox-pill">
          <input
            id={refundToggleId}
            type="checkbox"
            disabled={controlsDisabled}
            checked={local.isRefund}
            onChange={(e) => {
              const checked = e.target.checked;
              updateRowField(row.id, (prev) => ({
                ...prev,
                isRefund: checked,
                replaceExisting: checked ? false : prev.replaceExisting,
                replaceExpenseId: checked ? '' : prev.replaceExpenseId,
                suggestedParentExpenseId: checked ? prev.suggestedParentExpenseId : '',
              }));
            }}
          />
          <span>Refund</span>
        </label>

        {local.isRefund && (
          <div className="field import-parent-field">
            <label htmlFor={parentSelectId}>Link Parent Expense</label>
            <select
              id={parentSelectId}
              className="input input-compact"
              disabled={controlsDisabled}
              value={local.suggestedParentExpenseId}
              onChange={(e) =>
                updateRowField(row.id, (prev) => ({
                  ...prev,
                  suggestedParentExpenseId: e.target.value,
                }))
              }
            >
              <option value="">— Select parent expense —</option>
              {hasSuggestedOption && (
                <option value={row.suggested_parent_expense_id}>
                  {row.suggested_parent_description || row.suggested_parent_expense_id}
                </option>
              )}
              {parentOptions.map((opt) => (
                <option key={opt.id} value={opt.id}>
                  {opt.description} ({formatMinor(opt.amountMinor, groupCurrency || 'USD')} ·{' '}
                  {formatShortDate(opt.expenseDate)}
                  {opt.settled ? ' · settled' : ''})
                </option>
              ))}
            </select>
            {parentOptionsError && (
              <span className="hint">
                Could not load full group expense list. You can still use the suggested parent or
                reload the draft.
              </span>
            )}
          </div>
        )}
      </div>

      <div className="import-row-footer">
        <span className="hint tabular">
          {!dirty && (row.tags.length > 0 || Object.keys(row.metadata).length > 0)
            ? [
                row.tags.length > 0 ? `Tags: ${row.tags.map((t) => `#${t}`).join(' ')}` : '',
                Object.keys(row.metadata).length > 0
                  ? formatMetadataCountLabel(Object.keys(row.metadata).length)
                  : '',
              ]
                .filter(Boolean)
                .join(' · ')
            : 'Save row edits or commit directly to keep changes'}
        </span>
        <div className="flex-wrap">
          <button
            type="button"
            className="btn btn-primary btn-sm"
            aria-label={`Save Row ${rowTitle}`}
            disabled={!dirty || controlsDisabled}
            onClick={() => onSaveRow(row)}
          >
            {isSaving ? 'Saving…' : 'Save Row'}
          </button>
          <button
            type="button"
            className="btn btn-danger btn-sm"
            aria-label={`Discard Row ${rowTitle}`}
            disabled={controlsDisabled}
            onClick={() =>
              onRequestDiscardRow({
                draftId,
                rowId: row.id,
                label: rowTitle,
              })
            }
          >
            {isDeleting ? 'Removing…' : 'Discard Row'}
          </button>
        </div>
      </div>
    </>
  );
}
