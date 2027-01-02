import { useMemo, type Dispatch, type FormEvent, type RefObject, type SetStateAction } from 'react';
import {
  type EditPreviewResponse,
  type ExpenseDetailDTO,
  type GroupDetailDTO,
  type GroupMemberDTO,
} from '../../api/client';
import { resolveCategoryIcon } from '../../lib/categories';
import { formatShortDate } from '../../lib/dates';
import {
  currencyInputMode,
  currencyInputPlaceholder,
  currencyLabel,
  currencySymbol,
  formatMinor,
  formatSignedMinor,
  minorToInputValue,
  SUPPORTED_CURRENCIES,
  type SupportedCurrency,
} from '../../lib/money';
import {
  EMPTY_SUGGESTIONS,
  lookupPayeeDescriptions,
  type TextSuggestionsData,
} from '../../lib/textSuggestions';
import { EmojiField } from '../ui/EmojiPicker';
import { AiReviewDiffCard } from './AiReviewDiffCard';
import { AutocompleteInput } from './AutocompleteInput';
import { FxRateFields, type useFxRate } from './FxRateFields';
import { MetadataPairsEditor, type MetadataPairRow } from './MetadataPairsEditor';
import {
  computeItemizedGrandTotalMinor,
  SplitEditor,
  type GroupDefaultSplitSpec,
  type SplitDraftState,
} from './SplitEditor';
import { TagsAutocompleteInput } from './TagsAutocompleteInput';
import type { AiReviewEditPanelState } from './useItemDetailEdit';

interface ItemDetailEditFormProps {
  detail: ExpenseDetailDTO;
  groupCurrency: SupportedCurrency;
  members: GroupMemberDTO[];
  categoryList: string[];
  isArchivedCategory: boolean;
  groupCategoryIcons?: Record<string, string>;
  groupDefaultSplitMode?: GroupDetailDTO['default_split_mode'];
  groupDefaultSplitConfig?: GroupDetailDTO['default_split_config'];
  groupDefaultSplitLabel?: string;
  suggestedTags: string[];
  suggestedMetadataKeys: string[];
  textSuggestions?: TextSuggestionsData;
  currentUserId: string;
  offline: boolean;
  saving: boolean;
  actionError: string;
  setActionError: (msg: string) => void;
  editPayee: string;
  setEditPayee: (v: string) => void;
  editDesc: string;
  setEditDesc: (v: string) => void;
  editMissingName: boolean;
  setEditMissingName: (v: boolean) => void;
  editPayeeRef: RefObject<HTMLInputElement | null>;
  editDate: string;
  setEditDate: (v: string) => void;
  editCurrency: SupportedCurrency;
  onEditCurrencyChange: (nextCurrency: SupportedCurrency) => void;
  editManualRate: string;
  setEditManualRate: (v: string) => void;
  editDollars: string;
  setEditDollars: (v: string) => void;
  editPaidBy: string;
  setEditPaidBy: (v: string) => void;
  editCategory: string;
  setEditCategory: (v: string) => void;
  editIcon: string;
  setEditIcon: (v: string) => void;
  editTags: string;
  setEditTags: (v: string) => void;
  editMetadataPairs: MetadataPairRow[];
  setEditMetadataPairs: Dispatch<SetStateAction<MetadataPairRow[]>>;
  editSplit: SplitDraftState;
  setEditSplit: Dispatch<SetStateAction<SplitDraftState>>;
  editIsForeign: boolean;
  editFx: ReturnType<typeof useFxRate>;
  isItemized: boolean;
  itemizedTotal: number | null;
  editInputAmountMinor: number | null;
  editAmountMinor: number | null;
  editDiffersFromSnapshot: boolean;
  revertNotice: string;
  draftReviewNotice?: string;
  draftReviewNoticeIsConflict?: boolean;
  isReviewingDraft?: boolean;
  preview: EditPreviewResponse | null;
  previewNote: string;
  onRevertToSettled: () => void;
  onSubmit: (e: FormEvent) => void;
  onSaveDraft?: () => void;
  onRequestCancel: () => void;
  aiReviewPanel?: AiReviewEditPanelState;
}

export function ItemDetailEditForm({
  detail,
  groupCurrency,
  members,
  categoryList,
  isArchivedCategory,
  groupCategoryIcons,
  groupDefaultSplitMode,
  groupDefaultSplitConfig,
  groupDefaultSplitLabel,
  suggestedTags,
  suggestedMetadataKeys,
  textSuggestions,
  currentUserId,
  offline,
  saving,
  actionError,
  setActionError,
  editPayee,
  setEditPayee,
  editDesc,
  setEditDesc,
  editMissingName,
  setEditMissingName,
  editPayeeRef,
  editDate,
  setEditDate,
  editCurrency,
  onEditCurrencyChange,
  editManualRate,
  setEditManualRate,
  editDollars,
  setEditDollars,
  editPaidBy,
  setEditPaidBy,
  editCategory,
  setEditCategory,
  editIcon,
  setEditIcon,
  editTags,
  setEditTags,
  editMetadataPairs,
  setEditMetadataPairs,
  editSplit,
  setEditSplit,
  editIsForeign,
  editFx,
  isItemized,
  itemizedTotal,
  editInputAmountMinor,
  editAmountMinor,
  editDiffersFromSnapshot,
  revertNotice,
  draftReviewNotice = '',
  draftReviewNoticeIsConflict = false,
  isReviewingDraft = false,
  preview,
  previewNote,
  onRevertToSettled,
  onSubmit,
  onSaveDraft,
  onRequestCancel,
  aiReviewPanel,
}: ItemDetailEditFormProps) {
  const prioritizedDescriptions = useMemo(
    () => lookupPayeeDescriptions(textSuggestions, editPayee),
    [textSuggestions, editPayee],
  );

  if (aiReviewPanel?.review) {
    const memberNameById = Object.fromEntries(members.map((m) => [m.id, m.name]));
    return (
      <AiReviewDiffCard
        mode="update"
        review={aiReviewPanel.review}
        groupCurrency={groupCurrency}
        memberNameById={memberNameById}
        isSettledExpense={Boolean(detail.latest_snapshot)}
        alreadyLinkedRecurring={aiReviewPanel.alreadyLinkedRecurring}
        submitting={saving}
        error={actionError}
        onBack={aiReviewPanel.onBack}
        onReject={aiReviewPanel.onReject}
        onAccept={aiReviewPanel.onAccept}
      />
    );
  }

  return (
    <form className="edit-panel" onSubmit={onSubmit}>
      <div className="flex-between">
        <strong style={{ fontSize: '0.875rem' }}>Edit Expense, Payer &amp; Split</strong>
        {detail.latest_snapshot && editDiffersFromSnapshot && (
          <div className="flex-wrap">
            <button
              type="button"
              className="btn btn-sm"
              title="Resets amount, currency/FX rate, payer, and split shares back to the settled snapshot (leaves payee, description, date, category, tags, and metadata unchanged)."
              onClick={onRevertToSettled}
            >
              Revert to settled ({formatMinor(detail.latest_snapshot.total_minor, groupCurrency)})
            </button>
          </div>
        )}
      </div>

      {draftReviewNotice && (
        <div
          className={`alert ${draftReviewNoticeIsConflict ? 'alert-warn' : 'alert-ok'}`}
          role="status"
        >
          {draftReviewNotice}
        </div>
      )}

      {revertNotice && (
        <p
          className="hint"
          role="status"
          aria-live="polite"
          style={{ margin: 0, color: 'var(--color-ok-fg)' }}
        >
          {revertNotice}
        </p>
      )}

      <div className="form-row-2">
        <div className="field">
          <label htmlFor="edit-payee">Payee (optional)</label>
          <AutocompleteInput
            inputRef={editPayeeRef}
            id="edit-payee"
            maxLength={120}
            aria-invalid={editMissingName ? 'true' : 'false'}
            aria-describedby="edit-payee-desc-hint"
            listboxLabel="Payee suggestions"
            placeholder="e.g. Target, Blue Bottle"
            value={editPayee}
            suggestions={textSuggestions?.payees ?? EMPTY_SUGGESTIONS}
            onChange={(next) => {
              setEditPayee(next);
              if (next.trim() || editDesc.trim()) {
                setEditMissingName(false);
                if (actionError === 'Enter a payee, a description, or both.') {
                  setActionError('');
                }
              }
            }}
          />
        </div>
        <div className="field">
          <label htmlFor="edit-desc">Description (optional)</label>
          <AutocompleteInput
            id="edit-desc"
            maxLength={200}
            aria-invalid={editMissingName ? 'true' : 'false'}
            aria-describedby="edit-payee-desc-hint"
            listboxLabel="Description suggestions"
            placeholder="e.g. Ibuprofen & bandages"
            value={editDesc}
            suggestions={textSuggestions?.descriptions ?? EMPTY_SUGGESTIONS}
            prioritized={prioritizedDescriptions}
            onChange={(next) => {
              setEditDesc(next);
              if (editPayee.trim() || next.trim()) {
                setEditMissingName(false);
                if (actionError === 'Enter a payee, a description, or both.') {
                  setActionError('');
                }
              }
            }}
          />
        </div>
      </div>
      <p id="edit-payee-desc-hint" className="hint" style={{ marginTop: '-0.5rem' }}>
        Enter a payee, a description, or both.
      </p>
      <div className="field">
        <label htmlFor="edit-date">Date</label>
        <input
          id="edit-date"
          type="date"
          className="input"
          required
          aria-invalid="false"
          data-error="edit-date-err"
          value={editDate}
          onChange={(e) => setEditDate(e.target.value)}
        />
        <div id="edit-date-err" className="error-msg">
          Please pick a valid date.
        </div>
      </div>

      <div className="form-row-currency">
        <div className="field">
          <label htmlFor="edit-currency">Currency</label>
          <select
            id="edit-currency"
            className="input"
            value={editCurrency}
            onChange={(e) => onEditCurrencyChange(e.target.value as SupportedCurrency)}
          >
            {SUPPORTED_CURRENCIES.map((code) => (
              <option key={code} value={code}>
                {currencyLabel(code)}
              </option>
            ))}
          </select>
        </div>
        <div className="field">
          <label htmlFor="edit-amount">
            {isItemized
              ? `Computed Total (${currencySymbol(editCurrency)})`
              : `Total (${currencySymbol(editCurrency)})`}
          </label>
          <input
            id="edit-amount"
            type="text"
            inputMode={currencyInputMode(editCurrency)}
            placeholder={currencyInputPlaceholder(editCurrency)}
            className="input mono tabular"
            required={!isItemized}
            disabled={isItemized}
            aria-invalid="false"
            data-error="edit-amount-err"
            value={
              isItemized
                ? itemizedTotal !== null
                  ? minorToInputValue(itemizedTotal, groupCurrency)
                  : ''
                : editDollars
            }
            onChange={(e) => setEditDollars(e.target.value)}
          />
          <div id="edit-amount-err" className="error-msg">
            Enter an amount greater than {formatMinor(0, editCurrency)}.
          </div>
        </div>
      </div>

      {editIsForeign && (
        <FxRateFields
          idPrefix="edit-exp"
          sourceCurrency={editCurrency}
          targetCurrency={groupCurrency}
          sourceAmountMinor={editInputAmountMinor}
          fetchedRate={editFx.fetchedRate}
          loading={editFx.loading}
          fetchError={editFx.error}
          manualRate={editManualRate}
          onManualRateChange={setEditManualRate}
          onRetryFetch={editFx.retry}
          disabled={saving}
          previewLabel={`Converted total (${groupCurrency})`}
        />
      )}

      <div className="field">
        <label htmlFor="edit-paid-by">Paid by</label>
        <select
          id="edit-paid-by"
          className="input"
          aria-invalid="false"
          value={editPaidBy}
          onChange={(e) => setEditPaidBy(e.target.value)}
        >
          {members.map((m) => (
            <option key={m.id} value={m.id}>
              {m.name}
              {m.id === currentUserId ? ' (You)' : ''}
            </option>
          ))}
        </select>
      </div>

      <div className="form-row-2">
        <div className="field">
          <label htmlFor="edit-category">Category</label>
          <select
            id="edit-category"
            name="category"
            className="input"
            aria-invalid="false"
            value={editCategory}
            onChange={(e) => {
              const nextCat = e.target.value;
              setEditCategory(nextCat);
              const trimmed = nextCat.trim();
              if (trimmed) {
                setEditSplit((prev) =>
                  prev.items.some(
                    (it) => (it.category ?? '').trim().toLowerCase() === trimmed.toLowerCase(),
                  )
                    ? {
                        ...prev,
                        items: prev.items.map((it) =>
                          (it.category ?? '').trim().toLowerCase() === trimmed.toLowerCase()
                            ? { ...it, category: '' }
                            : it,
                        ),
                      }
                    : prev,
                );
              }
            }}
          >
            {isArchivedCategory && (
              <option value={detail.category}>{detail.category} (archived)</option>
            )}
            {categoryList.map((cat) => (
              <option key={cat} value={cat}>
                {cat}
              </option>
            ))}
          </select>
        </div>

        {(() => {
          const effectiveCat = editCategory || detail.category || 'Other';
          const inheritedIcon = resolveCategoryIcon(effectiveCat, groupCategoryIcons);
          return (
            <EmojiField
              id="edit-icon"
              label="Icon (optional override)"
              value={editIcon}
              placeholder={inheritedIcon}
              maxLength={128}
              disabled={saving}
              mode="expense"
              hint={
                <span className="hint">
                  Leave blank to use {effectiveCat} icon ({inheritedIcon}).
                </span>
              }
              onChange={setEditIcon}
            />
          );
        })()}
      </div>

      <div className="field">
        <TagsAutocompleteInput
          id="edit-tags"
          label="Tags (comma-separated)"
          value={editTags}
          availableTags={suggestedTags}
          placeholder="groceries, dining"
          disabled={saving}
          onChange={setEditTags}
        />
      </div>

      <MetadataPairsEditor
        pairs={editMetadataPairs}
        onChange={setEditMetadataPairs}
        existingKeys={suggestedMetadataKeys}
        idPrefix="edit-meta"
        disabled={saving}
      />

      {(() => {
        const groupDefaultSplit: GroupDefaultSplitSpec | undefined =
          groupDefaultSplitMode && groupDefaultSplitConfig
            ? {
                mode: groupDefaultSplitMode,
                config: groupDefaultSplitConfig,
                label: groupDefaultSplitLabel || groupDefaultSplitMode,
              }
            : undefined;
        const handleEditSplitChange = (next: SplitDraftState) => {
          if (editSplit.mode === 'itemized' && next.mode !== 'itemized' && !editIsForeign) {
            const prevTotal = computeItemizedGrandTotalMinor(editSplit, groupCurrency);
            if (prevTotal !== null && prevTotal > 0) {
              setEditDollars(minorToInputValue(prevTotal, groupCurrency));
            }
          }
          setEditSplit(next);
        };
        return (
          <SplitEditor
            members={members}
            draft={editSplit}
            onChange={handleEditSplitChange}
            amountMinor={editAmountMinor}
            currency={groupCurrency}
            paidByUserId={editPaidBy}
            idPrefix="edit-split"
            disableItemized={editIsForeign}
            disableItemizedReason={`Itemized mode is only available in the group's primary currency (${groupCurrency}).`}
            categories={categoryList}
            parentCategory={editCategory || detail.category || 'Other'}
            categoryIcons={groupCategoryIcons}
            groupDefaultSplit={groupDefaultSplit}
            allowNonItemizedItems
            disableNonItemizedItems={editIsForeign}
            disableNonItemizedItemsReason={`Line items are only available in the group's primary currency (${groupCurrency}).`}
            hadInitialItems={detail.items.length > 0}
            onSyncTotalMinor={(m) => setEditDollars(minorToInputValue(m, groupCurrency))}
          />
        );
      })()}

      {previewNote && <div className="preview-box alert-warn">{previewNote}</div>}

      {preview && !previewNote && (
        <div
          className={`preview-box ${
            preview.caller_preview?.creates_or_updates_adjustment
              ? 'preview-box-warn'
              : preview.caller_preview?.removes_existing_adjustment
                ? 'preview-box-ok'
                : ''
          }`}
        >
          {preview.caller_preview?.creates_or_updates_adjustment ? (
            <>
              <strong>
                Post-settlement impact ({preview.caller_preview.baseline_checkpoint_label} ·{' '}
                {formatShortDate(preview.caller_preview.baseline_settled_date)} stays locked):
              </strong>
              <span className="tabular">
                Already settled{' '}
                <strong>
                  {formatMinor(preview.caller_preview.already_settled_total_minor, groupCurrency)}
                </strong>{' '}
                → Updated to{' '}
                <strong>
                  {formatMinor(preview.caller_preview.updated_total_minor, groupCurrency)}
                </strong>{' '}
                → Will settle next{' '}
                <strong
                  className={
                    preview.caller_preview.will_settle_next_delta_minor >= 0
                      ? 'tone-pos'
                      : 'tone-neg'
                  }
                >
                  {formatSignedMinor(
                    preview.caller_preview.will_settle_next_delta_minor,
                    groupCurrency,
                  )}
                </strong>
              </span>
            </>
          ) : preview.caller_preview?.removes_existing_adjustment ? (
            <strong className="tone-pos">
              Matches settled baseline — saving will remove the open Adjustment card.
            </strong>
          ) : (
            <span className="muted">
              Unsettled expense — updates directly in place above your settlement line.
            </span>
          )}
          <span className="muted tabular">
            New shares:{' '}
            {preview.updated_splits
              .map((s) => `${s.user_name} ${formatMinor(s.owed_minor, groupCurrency)}`)
              .join(' · ')}
          </span>
        </div>
      )}

      <div className="form-actions">
        <button type="button" className="btn btn-sm" disabled={saving} onClick={onRequestCancel}>
          Cancel
        </button>
        {!offline && onSaveDraft && (
          <button type="button" className="btn btn-sm" disabled={saving} onClick={onSaveDraft}>
            {isReviewingDraft ? 'Update Draft' : 'Save as Draft'}
          </button>
        )}
        {aiReviewPanel?.reviewing && (
          <>
            <span className="visually-hidden" role="status">
              Reviewing expense before saving…
            </span>
            <button
              type="button"
              className="btn btn-sm btn-ghost ai-review-skip-btn"
              onClick={aiReviewPanel.onSkipReview}
            >
              Skip &amp; save now
            </button>
          </>
        )}
        <button type="submit" className="btn btn-primary btn-sm" disabled={saving}>
          {offline
            ? isReviewingDraft
              ? 'Update Edit Draft'
              : 'Save Edit Draft'
            : saving
              ? aiReviewPanel?.reviewing
                ? 'Reviewing…'
                : 'Saving…'
              : isReviewingDraft
                ? 'Post Changes'
                : 'Save Changes'}
        </button>
      </div>
    </form>
  );
}
