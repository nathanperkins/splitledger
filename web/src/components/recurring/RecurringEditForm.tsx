import { useId, type FormEvent, type RefObject } from 'react';
import type { GroupMemberDTO, RecurringRuleDTO } from '../../api/client';
import { resolveCategoryIcon } from '../../lib/categories';
import {
  isDayOfMonthAnchored,
  normalizeRecurringFrequency,
  RECURRING_FREQUENCY_OPTIONS,
  type RecurringFrequency,
} from '../../lib/recurring';
import { SplitEditor, type SplitDraftState } from '../expenses/SplitEditor';
import { TagsAutocompleteInput } from '../expenses/TagsAutocompleteInput';
import { EmojiField } from '../ui/EmojiPicker';

interface RecurringEditFormProps {
  rule: RecurringRuleDTO;
  members: GroupMemberDTO[];
  categoriesForSelect: string[];
  groupCategoryIcons?: Record<string, string>;
  suggestedTags: string[];
  currency: string;
  symbol: string;
  amountStep: string;
  amountInputMode: 'numeric' | 'decimal';
  offline: boolean;
  saving: boolean;
  saveError: string;
  editPayeeRef: RefObject<HTMLInputElement | null>;
  editPayee: string;
  editDesc: string;
  editIcon: string;
  editDollars: string;
  editPaidBy: string;
  editCategory: string;
  editTags: string;
  editFrequency: RecurringFrequency;
  editDayOfMonth: string;
  editNextRunDate: string;
  editUseDefaultSplit: boolean;
  editSplitDraft: SplitDraftState;
  editAmountMinor: number;
  anchoredEdit: boolean;
  onPayeeChange: (value: string) => void;
  onDescChange: (value: string) => void;
  onIconChange: (value: string) => void;
  onDollarsChange: (value: string) => void;
  onPaidByChange: (value: string) => void;
  onCategoryChange: (value: string) => void;
  onTagsChange: (value: string) => void;
  onFrequencyChange: (nextFreq: RecurringFrequency, nextDayOfMonth?: string) => void;
  onDayOfMonthChange: (value: string) => void;
  onNextRunDateChange: (value: string) => void;
  onUseDefaultSplitChange: (checked: boolean) => void;
  onSplitDraftChange: (draft: SplitDraftState) => void;
  onSubmit: (e: FormEvent) => void;
  onRequestCancel: () => void;
}

export function RecurringEditForm({
  rule,
  members,
  categoriesForSelect,
  groupCategoryIcons,
  suggestedTags,
  currency,
  symbol,
  amountStep,
  amountInputMode,
  offline,
  saving,
  saveError,
  editPayeeRef,
  editPayee,
  editDesc,
  editIcon,
  editDollars,
  editPaidBy,
  editCategory,
  editTags,
  editFrequency,
  editDayOfMonth,
  editNextRunDate,
  editUseDefaultSplit,
  editSplitDraft,
  editAmountMinor,
  anchoredEdit,
  onPayeeChange,
  onDescChange,
  onIconChange,
  onDollarsChange,
  onPaidByChange,
  onCategoryChange,
  onTagsChange,
  onFrequencyChange,
  onDayOfMonthChange,
  onNextRunDateChange,
  onUseDefaultSplitChange,
  onSplitDraftChange,
  onSubmit,
  onRequestCancel,
}: RecurringEditFormProps) {
  const payeeId = useId();
  const descId = useId();
  const iconId = useId();
  const amountId = useId();
  const paidById = useId();
  const categoryId = useId();
  const tagsId = useId();
  const freqId = useId();
  const anchorDayId = useId();
  const nextRunId = useId();
  const defaultSplitId = useId();

  return (
    <form className="edit-panel stack-md" noValidate onSubmit={onSubmit}>
      <div className="flex-between">
        <strong style={{ fontSize: '0.92rem' }}>Edit Recurring Rule</strong>
      </div>

      <div className="alert alert-warn" style={{ margin: 0 }}>
        Non-retroactive: changes apply only to future occurrences and never modify previously posted expenses.
      </div>

      {saveError && (
        <div className="alert alert-danger" role="alert">
          {saveError}
        </div>
      )}

      <div className="form-row-2">
        <div className="field">
          <label htmlFor={payeeId}>Payee (optional)</label>
          <input
            ref={editPayeeRef}
            id={payeeId}
            type="text"
            className="input"
            maxLength={120}
            value={editPayee}
            onChange={(e) => onPayeeChange(e.target.value)}
          />
        </div>
        <div className="field">
          <label htmlFor={descId}>Description</label>
          <input
            id={descId}
            type="text"
            className="input"
            maxLength={200}
            value={editDesc}
            onChange={(e) => onDescChange(e.target.value)}
          />
        </div>
      </div>

      <div className="form-row-2">
        {(() => {
          const effectiveCat = editCategory || rule.category || 'Other';
          const inheritedIcon = resolveCategoryIcon(
            effectiveCat,
            groupCategoryIcons,
          );
          return (
            <EmojiField
              id={iconId}
              label="Icon (optional override)"
              value={editIcon}
              placeholder={inheritedIcon}
              maxLength={128}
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
        <div className="field">
          <label htmlFor={amountId}>Amount ({symbol})</label>
          <input
            id={amountId}
            type="number"
            inputMode={amountInputMode}
            step={amountStep}
            min={amountStep}
            className="input mono tabular"
            value={editDollars}
            onChange={(e) => onDollarsChange(e.target.value)}
          />
        </div>
      </div>

      <div className="form-row-2">
        <div className="field">
          <label htmlFor={paidById}>Paid by</label>
          <select
            id={paidById}
            className="input"
            value={editPaidBy}
            onChange={(e) => onPaidByChange(e.target.value)}
          >
            {members.map((m) => (
              <option key={m.id} value={m.id}>
                {m.name}
              </option>
            ))}
          </select>
        </div>
        <div className="field">
          <label htmlFor={categoryId}>Category</label>
          <select
            id={categoryId}
            className="input"
            value={editCategory}
            onChange={(e) => onCategoryChange(e.target.value)}
          >
            {categoriesForSelect.map((c) => (
              <option key={c} value={c}>
                {c}
              </option>
            ))}
          </select>
        </div>
      </div>

      <TagsAutocompleteInput
        id={tagsId}
        label="Tags (comma-separated)"
        value={editTags}
        onChange={onTagsChange}
        availableTags={suggestedTags}
        showSuggestionsOnlyWhenFocused
      />

      <div className="recurring-edit-schedule-grid">
        <div className="field">
          <label htmlFor={freqId}>Frequency</label>
          <select
            id={freqId}
            className="input"
            value={editFrequency}
            onChange={(e) => {
              const nextFreq = normalizeRecurringFrequency(e.target.value);
              const wasAnchored = isDayOfMonthAnchored(editFrequency);
              let nextDay: string | undefined;
              if (!wasAnchored && isDayOfMonthAnchored(nextFreq)) {
                const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(editNextRunDate);
                if (m) {
                  nextDay = String(Number(m[3]));
                }
              }
              onFrequencyChange(nextFreq, nextDay);
            }}
          >
            {RECURRING_FREQUENCY_OPTIONS.map((opt) => (
              <option key={opt.value} value={opt.value}>
                {opt.label}
              </option>
            ))}
          </select>
        </div>

        {anchoredEdit && (
          <div className="field">
            <label htmlFor={anchorDayId}>Anchor Day (1–31)</label>
            <input
              id={anchorDayId}
              type="number"
              min={1}
              max={31}
              step={1}
              className="input mono tabular"
              value={editDayOfMonth}
              onChange={(e) => onDayOfMonthChange(e.target.value)}
            />
          </div>
        )}

        <div className="field">
          <label htmlFor={nextRunId}>Next Due Date</label>
          <input
            id={nextRunId}
            type="date"
            className="input mono"
            value={editNextRunDate}
            onChange={(e) => onNextRunDateChange(e.target.value)}
          />
        </div>
      </div>

      <div className="stack-sm">
        <label className="settings-toggle-row" htmlFor={defaultSplitId}>
          <input
            id={defaultSplitId}
            type="checkbox"
            checked={editUseDefaultSplit}
            onChange={(e) => onUseDefaultSplitChange(e.target.checked)}
          />
          <span className="settings-toggle-copy">
            <strong>Use group default split</strong>
            <span className="hint">
              Applies the group&apos;s current default split rule when confirming each bill.
            </span>
          </span>
        </label>

        {!editUseDefaultSplit && (
          <SplitEditor
            members={members}
            draft={editSplitDraft}
            onChange={onSplitDraftChange}
            amountMinor={editAmountMinor}
            currency={currency}
            paidByUserId={editPaidBy}
            allowedModes={['equal', 'exact', 'percent', 'shares', 'personal']}
            idPrefix="recurring-edit-split"
          />
        )}
      </div>

      <div className="flex-wrap" style={{ justifyContent: 'flex-end' }}>
        <button
          type="button"
          className="btn btn-sm"
          disabled={saving}
          onClick={onRequestCancel}
        >
          Cancel
        </button>
        <button
          type="submit"
          className="btn btn-primary btn-sm"
          disabled={offline || saving}
          title={offline ? 'Requires an internet connection' : undefined}
        >
          {saving ? 'Saving…' : 'Save Changes'}
        </button>
      </div>
    </form>
  );
}
