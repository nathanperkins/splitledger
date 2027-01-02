import type { Dispatch, RefObject, SetStateAction } from 'react';
import type { GroupDetailDTO } from '../../api/client';
import { resolveCategoryIcon } from '../../lib/categories';
import {
  currencyLabel,
  formatMinor,
  minorToInputValue,
  SUPPORTED_CURRENCIES,
  type SupportedCurrency,
} from '../../lib/money';
import {
  formatFrequencyNextHint,
  formatFrequencyWeekdayLabel,
  normalizeRecurringCadence,
  validateCustomIntervalCount,
  type RecurringFrequency,
  type RecurringIntervalUnit,
} from '../../lib/recurring';
import { defaultSplitRatioLabel } from '../ledger/BalanceCard';
import { RecurringCadenceFields } from '../recurring/RecurringCadenceFields';
import { EmojiField } from '../ui/EmojiPicker';
import { MetadataPairsEditor, type MetadataPairRow } from './MetadataPairsEditor';
import {
  applyGroupDefaultToDraft,
  computeItemizedGrandTotalMinor,
  SplitEditor,
  StoredLineItemsSection,
  type SplitDraftState,
} from './SplitEditor';
import { TagsAutocompleteInput } from './TagsAutocompleteInput';

export interface AddExpenseMoreOptionsProps {
  group: GroupDetailDTO;
  groupCurrency: SupportedCurrency;
  suggestedTags: string[];
  suggestedMetadataKeys: string[];
  moreOptionsOpen: boolean;
  moreOptionsSummary: string;
  panelRef: RefObject<HTMLDivElement | null>;
  onToggleOpen: () => void;
  currency: SupportedCurrency;
  onCurrencyChange: (next: SupportedCurrency) => void;
  category: string;
  suggestedCategory: string;
  icon: string;
  onIconChange: (next: string) => void;
  tagsText: string;
  onTagsTextChange: (next: string) => void;
  overrideSplit: boolean;
  onOverrideSplitChange: (checked: boolean) => void;
  splitDraft: SplitDraftState;
  onSplitDraftChange: Dispatch<SetStateAction<SplitDraftState>>;
  isForeign: boolean;
  isItemized: boolean;
  splitAmountMinor: number | null;
  splitCurrency: SupportedCurrency;
  canonicalAmountMinor: number | null;
  paidBy: string;
  onAmountDollarsChange: (next: string) => void;
  comment: string;
  onCommentChange: (next: string) => void;
  metadataPairs: MetadataPairRow[];
  onMetadataPairsChange: Dispatch<SetStateAction<MetadataPairRow[]>>;
  repeatMonthly: boolean;
  onRepeatMonthlyChange: (checked: boolean) => void;
  repeatFrequency: RecurringFrequency;
  onRepeatFrequencyChange: (next: RecurringFrequency) => void;
  repeatIntervalCount: string;
  onRepeatIntervalCountChange: (next: string) => void;
  repeatIntervalUnit: RecurringIntervalUnit;
  onRepeatIntervalUnitChange: (next: RecurringIntervalUnit) => void;
  repeatIntervalError: string;
  onRepeatIntervalErrorChange: (next: string) => void;
  repeatIntervalCountRef: RefObject<HTMLInputElement | null>;
  expenseDate: string;
  submitting: boolean;
}

export function AddExpenseMoreOptions({
  group,
  groupCurrency,
  suggestedTags,
  suggestedMetadataKeys,
  moreOptionsOpen,
  moreOptionsSummary,
  panelRef,
  onToggleOpen,
  currency,
  onCurrencyChange,
  category,
  suggestedCategory,
  icon,
  onIconChange,
  tagsText,
  onTagsTextChange,
  overrideSplit,
  onOverrideSplitChange,
  splitDraft,
  onSplitDraftChange,
  isForeign,
  isItemized,
  splitAmountMinor,
  splitCurrency,
  canonicalAmountMinor,
  paidBy,
  onAmountDollarsChange,
  comment,
  onCommentChange,
  metadataPairs,
  onMetadataPairsChange,
  repeatMonthly,
  onRepeatMonthlyChange,
  repeatFrequency,
  onRepeatFrequencyChange,
  repeatIntervalCount,
  onRepeatIntervalCountChange,
  repeatIntervalUnit,
  onRepeatIntervalUnitChange,
  repeatIntervalError,
  onRepeatIntervalErrorChange,
  repeatIntervalCountRef,
  expenseDate,
  submitting,
}: AddExpenseMoreOptionsProps) {
  return (
    <div className="more-options-section">
      <div className="more-options-bar">
        <button
          type="button"
          className="more-options-toggle"
          aria-expanded={moreOptionsOpen}
          aria-controls="add-exp-more-options"
          aria-describedby={
            !moreOptionsOpen && moreOptionsSummary ? 'add-exp-more-options-summary' : undefined
          }
          onClick={onToggleOpen}
        >
          <span>More options</span>
          <span aria-hidden="true">{moreOptionsOpen ? '▴' : '▾'}</span>
        </button>
        {!moreOptionsOpen && moreOptionsSummary && (
          <span id="add-exp-more-options-summary" className="more-options-summary">
            {moreOptionsSummary}
          </span>
        )}
      </div>

      <div
        ref={panelRef}
        id="add-exp-more-options"
        className="more-options-panel"
        hidden={!moreOptionsOpen}
      >
        <div className="form-stack">
          <div className="form-row-2">
            <div className="field">
              <label htmlFor="add-exp-currency">Currency</label>
              <select
                id="add-exp-currency"
                className="input"
                value={currency}
                onChange={(e) => onCurrencyChange(e.target.value as SupportedCurrency)}
              >
                {SUPPORTED_CURRENCIES.map((code) => (
                  <option key={code} value={code}>
                    {currencyLabel(code)}
                  </option>
                ))}
              </select>
            </div>

            {(() => {
              const effectiveCat = category || suggestedCategory || 'Other';
              const inheritedIcon = resolveCategoryIcon(effectiveCat, group.category_icons);
              return (
                <EmojiField
                  id="add-exp-icon"
                  label="Icon (optional override)"
                  value={icon}
                  placeholder={inheritedIcon}
                  maxLength={128}
                  disabled={submitting}
                  mode="expense"
                  hint={
                    <span className="hint">
                      Leave blank to use {effectiveCat} icon ({inheritedIcon}).
                    </span>
                  }
                  onChange={onIconChange}
                />
              );
            })()}
          </div>

          <div className="field">
            <TagsAutocompleteInput
              id="add-exp-tags"
              label="Tags (optional, comma-separated)"
              value={tagsText}
              availableTags={suggestedTags}
              disabled={submitting}
              onChange={onTagsTextChange}
            />
          </div>

          <div className="field">
            <label className="checkbox-pill">
              <input
                type="checkbox"
                checked={overrideSplit}
                onChange={(e) => {
                  const checked = e.target.checked;
                  onOverrideSplitChange(checked);
                  if (!checked) {
                    const defMode = (
                      ['equal', 'percent', 'shares'].includes(group.default_split_mode)
                        ? group.default_split_mode
                        : 'equal'
                    ) as 'equal' | 'percent' | 'shares';
                    const prevTotal =
                      splitDraft.mode === 'itemized'
                        ? computeItemizedGrandTotalMinor(splitDraft, groupCurrency)
                        : null;
                    if (!isForeign && prevTotal !== null && prevTotal > 0) {
                      onAmountDollarsChange(minorToInputValue(prevTotal, groupCurrency));
                    }
                    onSplitDraftChange((prev) =>
                      applyGroupDefaultToDraft(
                        prev,
                        group.members,
                        {
                          mode: defMode,
                          config: group.default_split_config,
                          label: defaultSplitRatioLabel(group),
                        },
                        {
                          amountMinor: prevTotal ?? canonicalAmountMinor,
                          currency: groupCurrency,
                        },
                      ),
                    );
                  }
                }}
              />
              <span>Override group default split ({defaultSplitRatioLabel(group)})</span>
            </label>
          </div>

          {overrideSplit ? (
            <SplitEditor
              members={group.members}
              draft={splitDraft}
              onChange={onSplitDraftChange}
              amountMinor={splitAmountMinor}
              currency={splitCurrency}
              paidByUserId={paidBy}
              idPrefix="add-exp-split"
              disableItemized={isForeign}
              disableItemizedReason={`Itemized mode is only available in the group's primary currency (${groupCurrency}).`}
              categories={group.categories}
              parentCategory={category || suggestedCategory || 'Other'}
              categoryIcons={group.category_icons}
              allowNonItemizedItems
              disableNonItemizedItems={isForeign}
              disableNonItemizedItemsReason={`Line items are only available in the group's primary currency (${groupCurrency}).`}
              onSyncTotalMinor={(m) => onAmountDollarsChange(minorToInputValue(m, groupCurrency))}
            />
          ) : (
            <StoredLineItemsSection
              draft={splitDraft}
              onChange={onSplitDraftChange}
              amountMinor={canonicalAmountMinor}
              currency={groupCurrency}
              idPrefix="add-exp-stored"
              modeLabel={defaultSplitRatioLabel(group)}
              isPersonal={false}
              disabled={submitting}
              disableReason={
                isForeign
                  ? `Line items are only available in the group's primary currency (${groupCurrency}).`
                  : undefined
              }
              categories={group.categories}
              parentCategory={category || suggestedCategory || 'Other'}
              categoryIcons={group.category_icons}
              showInlineError
              onSyncTotalMinor={(m) => onAmountDollarsChange(minorToInputValue(m, groupCurrency))}
            />
          )}

          <div className="field">
            <label htmlFor="add-exp-comment">Initial comment (optional)</label>
            <input
              id="add-exp-comment"
              type="text"
              className="input"
              placeholder="Note for the group…"
              aria-invalid="false"
              value={comment}
              onChange={(e) => onCommentChange(e.target.value)}
            />
          </div>

          <MetadataPairsEditor
            pairs={metadataPairs}
            onChange={onMetadataPairsChange}
            existingKeys={suggestedMetadataKeys}
            idPrefix="add-exp-meta"
            disabled={submitting}
          />

          <div className="field">
            <div
              style={{
                display: 'flex',
                flexWrap: 'wrap',
                alignItems: 'center',
                gap: '0.75rem',
              }}
            >
              <label className="checkbox-pill" htmlFor="add-exp-repeat-monthly">
                <input
                  id="add-exp-repeat-monthly"
                  name="repeat_monthly"
                  type="checkbox"
                  checked={!isItemized && !isForeign && repeatMonthly}
                  disabled={isItemized || isForeign}
                  aria-describedby="add-exp-repeat-hint"
                  onChange={(e) => onRepeatMonthlyChange(e.target.checked)}
                />
                <span>Repeat</span>
              </label>
              {!isItemized && !isForeign && repeatMonthly && (
                <RecurringCadenceFields
                  compact
                  frequencyId="add-exp-repeat-frequency"
                  frequencyName="recurring_frequency"
                  frequency={repeatFrequency}
                  intervalCount={repeatIntervalCount}
                  intervalUnit={repeatIntervalUnit}
                  intervalError={repeatIntervalError}
                  disabled={submitting}
                  describedBy="add-exp-repeat-hint"
                  intervalCountRef={repeatIntervalCountRef}
                  onFrequencyChange={onRepeatFrequencyChange}
                  onIntervalCountChange={(val) => {
                    onRepeatIntervalCountChange(val);
                    if (repeatIntervalError) {
                      onRepeatIntervalErrorChange('');
                    }
                  }}
                  onIntervalCountBlur={() => {
                    if (repeatFrequency === 'custom') {
                      onRepeatIntervalErrorChange(
                        validateCustomIntervalCount(repeatIntervalCount, repeatIntervalUnit).error,
                      );
                    }
                  }}
                  onIntervalUnitChange={onRepeatIntervalUnitChange}
                />
              )}
            </div>
            <span id="add-exp-repeat-hint" className="hint">
              {isForeign
                ? `Recurring bills are only supported in the group's primary currency (${groupCurrency}).`
                : isItemized
                  ? 'Itemized receipts cannot repeat automatically.'
                  : repeatMonthly
                    ? (() => {
                        const validCount =
                          repeatFrequency === 'custom'
                            ? validateCustomIntervalCount(repeatIntervalCount, repeatIntervalUnit)
                                .value
                            : undefined;
                        const cad = normalizeRecurringCadence(
                          repeatFrequency,
                          validCount ?? undefined,
                          repeatIntervalUnit,
                        );
                        const weekdayNote =
                          cad.intervalUnit === 'weeks' || cad.intervalUnit === 'days'
                            ? formatFrequencyWeekdayLabel(
                                cad.frequency,
                                expenseDate,
                                cad.intervalCount,
                                cad.intervalUnit,
                              )
                            : '';
                        return `Surfaces as a suggested bill ${formatFrequencyNextHint(cad.frequency, cad.intervalCount, cad.intervalUnit)}${weekdayNote ? ` · ${weekdayNote}` : ''} (${formatMinor(0, groupCurrency)} balance impact until confirmed).`;
                      })()
                    : 'Optional: schedule a recurring reminder card you can confirm or adjust when due.'}
            </span>
          </div>
        </div>
      </div>
    </div>
  );
}
