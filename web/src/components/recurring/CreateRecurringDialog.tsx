import { useEffect, useId, useMemo, useRef, useState, type FormEvent } from 'react';
import {
  api,
  type CreateRecurringInput,
  type ExpenseDetailDTO,
  type GroupMemberDTO,
  type RecurringRuleDTO,
} from '../../api/client';
import { resolveCategoryIcon } from '../../lib/categories';
import { formatDateWithYear, todayPlainDate } from '../../lib/dates';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import {
  currencyInputMode,
  currencyInputPlaceholder,
  currencyLabel,
  currencySymbol,
  formatMinor,
  isSupportedCurrency,
  minorToInputValue,
  normalizeCurrency,
  parseDecimalToMinor,
  type SupportedCurrency,
} from '../../lib/money';
import {
  isDayOfMonthAnchored,
  nextRecurringDueDate,
  normalizeRecurringCadence,
  validateCustomIntervalCount,
  type RecurringFrequency,
  type RecurringIntervalUnit,
} from '../../lib/recurring';
import { DiscardChangesDialog } from '../ui/ConfirmDialog';
import { EmojiField } from '../ui/EmojiPicker';
import { ModalDialog } from '../ui/ModalDialog';
import { RecurringCadenceFields } from './RecurringCadenceFields';
import {
  compileSplitDraft,
  SplitEditor,
  type SplitDraftState,
  type SplitMode,
} from '../expenses/SplitEditor';
import {
  EMPTY_SUGGESTIONS,
  lookupPayeeDescriptions,
  type TextSuggestionsData,
} from '../../lib/textSuggestions';
import { AutocompleteInput } from '../expenses/AutocompleteInput';
import { parseTagsText, TagsAutocompleteInput } from '../expenses/TagsAutocompleteInput';
import {
  buildInitialSplitState,
  dayFromISODate,
  formatCreateRecurringScheduleHint,
  serializeCreateRecurringForm,
} from './createRecurringHelpers';

export interface CreateRecurringResult {
  rule: RecurringRuleDTO;
  linkedExpense?: ExpenseDetailDTO;
}

interface CreateRecurringDialogProps {
  open: boolean;
  onClose: () => void;
  groupId: string;
  groupCurrency?: string;
  defaultSplitLabel?: string;
  members: GroupMemberDTO[];
  groupCategories: string[];
  groupCategoryIcons?: Record<string, string>;
  suggestedTags?: string[];
  textSuggestions?: TextSuggestionsData;
  currentUserId: string;
  sourceExpense?: ExpenseDetailDTO | null;
  onCreated: (result: CreateRecurringResult) => void;
}

export function CreateRecurringDialog({
  open,
  onClose,
  groupId,
  groupCurrency,
  defaultSplitLabel,
  members,
  groupCategories,
  groupCategoryIcons,
  suggestedTags = [],
  textSuggestions,
  currentUserId,
  sourceExpense = null,
  onCreated,
}: CreateRecurringDialogProps) {
  const [submitting, setSubmitting] = useState(false);
  const [isDirty, setIsDirty] = useState(false);
  const [confirmDiscardOpen, setConfirmDiscardOpen] = useState(false);
  const partialRuleRef = useRef<RecurringRuleDTO | null>(null);

  useEffect(() => {
    if (!open) {
      setIsDirty(false);
      setConfirmDiscardOpen(false);
    }
  }, [open, groupId, sourceExpense?.id]);

  const isConvertMode = Boolean(sourceExpense);
  const title = isConvertMode ? 'Make Recurring' : 'New Recurring Bill';
  const subtitle = isConvertMode
    ? `Schedule future reminders from “${formatExpenseTitle(sourceExpense!.payee, sourceExpense!.description)}”`
    : 'Creates a repeating bill schedule without adding an expense now.';

  const finishClose = () => {
    const createdPartial = partialRuleRef.current;
    partialRuleRef.current = null;
    setIsDirty(false);
    setConfirmDiscardOpen(false);
    if (createdPartial) {
      onCreated({ rule: createdPartial });
      return;
    }
    onClose();
  };

  const requestClose = () => {
    if (submitting) {
      return;
    }
    // Skip discard warning after partial create (rule already persisted on server).
    if (partialRuleRef.current) {
      finishClose();
      return;
    }
    if (isDirty) {
      setConfirmDiscardOpen(true);
      return;
    }
    onClose();
  };

  return (
    <>
      <ModalDialog
        open={open}
        dirty={isDirty && partialRuleRef.current === null}
        disableClose={submitting}
        onCloseRequest={requestClose}
        onClose={() => {
          if (!submitting) {
            finishClose();
          }
        }}
        title={title}
        subtitle={subtitle}
        wide
      >
        {open && (
          <CreateRecurringForm
            key={`${groupId}:${sourceExpense?.id ?? 'new'}`}
            groupId={groupId}
            groupCurrency={normalizeCurrency(groupCurrency || sourceExpense?.currency)}
            defaultSplitLabel={defaultSplitLabel}
            members={members}
            groupCategories={groupCategories}
            groupCategoryIcons={groupCategoryIcons}
            suggestedTags={suggestedTags}
            textSuggestions={textSuggestions}
            currentUserId={currentUserId}
            sourceExpense={sourceExpense}
            onSubmittingChange={setSubmitting}
            onDirtyChange={setIsDirty}
            onPartialRuleCreated={(rule) => {
              partialRuleRef.current = rule;
              setIsDirty(false);
              setConfirmDiscardOpen(false);
            }}
            onCancel={requestClose}
            onCreated={(result) => {
              partialRuleRef.current = null;
              setIsDirty(false);
              setConfirmDiscardOpen(false);
              onCreated(result);
            }}
          />
        )}
      </ModalDialog>
      <DiscardChangesDialog
        open={open && confirmDiscardOpen}
        onKeepEditing={() => setConfirmDiscardOpen(false)}
        onDiscard={finishClose}
      />
    </>
  );
}

function CreateRecurringForm({
  groupId,
  groupCurrency,
  defaultSplitLabel,
  members,
  groupCategories,
  groupCategoryIcons,
  suggestedTags,
  textSuggestions,
  currentUserId,
  sourceExpense,
  onSubmittingChange,
  onDirtyChange,
  onPartialRuleCreated,
  onCancel,
  onCreated,
}: {
  groupId: string;
  groupCurrency: SupportedCurrency;
  defaultSplitLabel?: string;
  members: GroupMemberDTO[];
  groupCategories: string[];
  groupCategoryIcons?: Record<string, string>;
  suggestedTags: string[];
  textSuggestions?: TextSuggestionsData;
  currentUserId: string;
  sourceExpense: ExpenseDetailDTO | null;
  onSubmittingChange: (submitting: boolean) => void;
  onDirtyChange: (dirty: boolean) => void;
  onPartialRuleCreated: (rule: RecurringRuleDTO) => void;
  onCancel: () => void;
  onCreated: (result: CreateRecurringResult) => void;
}) {
  const payeeId = useId();
  const descId = useId();
  const payeeDescHintId = useId();
  const iconId = useId();
  const currencyId = useId();
  const amountId = useId();
  const paidById = useId();
  const categoryId = useId();
  const tagsId = useId();
  const freqId = useId();
  const nextRunId = useId();
  const scheduleHintId = useId();
  const defaultSplitId = useId();
  const linkSourceId = useId();
  const payeeInputRef = useRef<HTMLInputElement>(null);
  const amountInputRef = useRef<HTMLInputElement>(null);
  const nextRunInputRef = useRef<HTMLInputElement>(null);
  const alertRef = useRef<HTMLDivElement>(null);

  const initialSplit = buildInitialSplitState(sourceExpense, members, groupCurrency);
  const initialFrequency: RecurringFrequency = 'monthly';
  const initialNextDate = sourceExpense
    ? nextRecurringDueDate(sourceExpense.expense_date, initialFrequency)
    : todayPlainDate();
  const defaultPayer =
    sourceExpense?.paid_by_user_id && members.some((m) => m.id === sourceExpense.paid_by_user_id)
      ? sourceExpense.paid_by_user_id
      : members.some((m) => m.id === currentUserId)
        ? currentUserId
        : (members[0]?.id ?? currentUserId);

  const hasForeignOriginal = Boolean(
    sourceExpense &&
    isSupportedCurrency(sourceExpense.original_currency) &&
    sourceExpense.original_currency.trim().toUpperCase() !== groupCurrency &&
    sourceExpense.original_amount_minor != null &&
    sourceExpense.original_amount_minor > 0,
  );

  const categoriesForSelect = groupCategories.length > 0 ? groupCategories : ['Other'];
  const canonicalSourceCategory = sourceExpense?.category
    ? (categoriesForSelect.find((c) => c.toLowerCase() === sourceExpense.category.toLowerCase()) ??
      sourceExpense.category)
    : '';
  const isArchivedSourceCategory = Boolean(
    sourceExpense?.category &&
    !categoriesForSelect.some((c) => c.toLowerCase() === sourceExpense.category.toLowerCase()),
  );

  const [payee, setPayee] = useState(sourceExpense?.payee ?? '');
  const [description, setDescription] = useState(sourceExpense?.description ?? '');
  const [icon, setIcon] = useState(sourceExpense?.icon ?? '');
  const [amountInput, setAmountInput] = useState(
    sourceExpense ? minorToInputValue(sourceExpense.amount_minor, groupCurrency) : '',
  );
  const [paidBy, setPaidBy] = useState(defaultPayer);
  const [category, setCategory] = useState(canonicalSourceCategory);
  const [tagsText, setTagsText] = useState(sourceExpense ? sourceExpense.tags.join(', ') : '');
  const [frequency, setFrequency] = useState<RecurringFrequency>(initialFrequency);
  const [intervalCount, setIntervalCount] = useState('2');
  const [intervalUnit, setIntervalUnit] = useState<RecurringIntervalUnit>('months');
  const [intervalError, setIntervalError] = useState('');
  const intervalCountInputRef = useRef<HTMLInputElement>(null);
  const [nextRunDate, setNextRunDate] = useState(initialNextDate);
  const [nextDateTouched, setNextDateTouched] = useState(false);
  const [useDefaultSplit, setUseDefaultSplit] = useState(initialSplit.useDefaultSplit);
  const [splitDraft, setSplitDraft] = useState<SplitDraftState>(initialSplit.splitDraft);
  const [linkSourceExpense, setLinkSourceExpense] = useState(Boolean(sourceExpense));
  const [invalidField, setInvalidField] = useState<'name' | 'amount' | 'date' | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');
  const [createdRule, setCreatedRule] = useState<RecurringRuleDTO | null>(null);
  const createdRuleRef = useRef<RecurringRuleDTO | null>(null);
  const submittingRef = useRef(false);

  const symbol = currencySymbol(groupCurrency);
  const parsedAmountMinor = parseDecimalToMinor(amountInput, groupCurrency);
  const lockedAfterPartialCreate = createdRule !== null;

  const [initialSnapshot] = useState(() =>
    serializeCreateRecurringForm({
      payee,
      description,
      icon,
      amountInput,
      paidBy,
      category,
      tagsText,
      frequency,
      intervalCount,
      intervalUnit,
      nextRunDate,
      useDefaultSplit,
      splitDraft,
      linkSourceExpense,
    }),
  );

  const currentSnapshot = serializeCreateRecurringForm({
    payee,
    description,
    icon,
    amountInput,
    paidBy,
    category,
    tagsText,
    frequency,
    intervalCount,
    intervalUnit,
    nextRunDate,
    useDefaultSplit,
    splitDraft,
    linkSourceExpense,
  });

  useEffect(() => {
    onDirtyChange(!lockedAfterPartialCreate && currentSnapshot !== initialSnapshot);
  }, [lockedAfterPartialCreate, currentSnapshot, initialSnapshot, onDirtyChange]);

  useEffect(() => {
    if (error) {
      alertRef.current?.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
    }
  }, [error]);

  const scheduleHint = formatCreateRecurringScheduleHint(
    frequency,
    intervalCount,
    intervalUnit,
    nextRunDate,
    groupCurrency,
  );

  const setSubmittingBoth = (next: boolean) => {
    submittingRef.current = next;
    setSubmitting(next);
    onSubmittingChange(next);
  };

  const syncSourceNextDate = (
    nextFreq: RecurringFrequency,
    nextCountStr: string,
    nextUnit: RecurringIntervalUnit,
  ) => {
    if (!sourceExpense || nextDateTouched) {
      return;
    }
    let validCount: number | undefined;
    if (nextFreq === 'custom') {
      const check = validateCustomIntervalCount(nextCountStr, nextUnit);
      if (check.value === null) {
        return;
      }
      validCount = check.value;
    }
    setNextRunDate(
      nextRecurringDueDate(sourceExpense.expense_date, nextFreq, undefined, validCount, nextUnit),
    );
  };

  const handleFrequencyChange = (nextFreq: RecurringFrequency) => {
    let nextCountStr = intervalCount;
    let nextUnit = intervalUnit;
    if (nextFreq === 'custom' && frequency !== 'custom') {
      nextCountStr = '2';
      nextUnit = frequency === 'weekly' ? 'weeks' : 'months';
      setIntervalCount(nextCountStr);
      setIntervalUnit(nextUnit);
    }
    if (intervalError) {
      if (error === intervalError) {
        setError('');
      }
      setIntervalError('');
    }
    setFrequency(nextFreq);
    syncSourceNextDate(nextFreq, nextCountStr, nextUnit);
  };

  const handleRetryLinkOnly = async (rule: RecurringRuleDTO) => {
    if (!sourceExpense || submittingRef.current) {
      return;
    }
    setError('');
    setSubmittingBoth(true);
    try {
      const linked = await api.attachExpenseToRecurring(groupId, rule.id, sourceExpense.id);
      onCreated({ rule: linked.rule, linkedExpense: linked.expense });
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Failed to link existing expense.';
      setError(
        `Recurring bill “${formatExpenseTitle(rule.payee, rule.description)}” was created, but linking this expense failed: ${msg} Click Retry Linking to try again without creating a duplicate bill.`,
      );
    } finally {
      setSubmittingBoth(false);
    }
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (submittingRef.current) {
      return;
    }

    if (createdRuleRef.current) {
      await handleRetryLinkOnly(createdRuleRef.current);
      return;
    }

    setError('');
    setInvalidField(null);
    setIntervalError('');

    const trimmedPayee = payee.trim();
    const trimmedDesc = description.trim();
    if (!trimmedPayee && !trimmedDesc) {
      setInvalidField('name');
      setError('Enter a payee, a description, or both.');
      payeeInputRef.current?.focus();
      return;
    }

    const amountMinor = parseDecimalToMinor(amountInput, groupCurrency);
    if (amountMinor === null || amountMinor <= 0) {
      setInvalidField('amount');
      setError(`Enter an expected amount greater than ${formatMinor(0, groupCurrency)}.`);
      amountInputRef.current?.focus();
      return;
    }

    let resolvedIntervalCount: number | undefined;
    if (frequency === 'custom') {
      const check = validateCustomIntervalCount(intervalCount, intervalUnit);
      if (check.value === null) {
        setIntervalError(check.error);
        setError(check.error);
        intervalCountInputRef.current?.focus();
        return;
      }
      resolvedIntervalCount = check.value;
    }

    const trimmedDate = nextRunDate.trim();
    if (!/^\d{4}-\d{2}-\d{2}$/.test(trimmedDate)) {
      setInvalidField('date');
      setError('Enter a valid start / next due date (YYYY-MM-DD).');
      nextRunInputRef.current?.focus();
      return;
    }

    const submitCadence = normalizeRecurringCadence(frequency, resolvedIntervalCount, intervalUnit);
    const body: CreateRecurringInput = {
      payee: trimmedPayee || undefined,
      description: trimmedDesc || undefined,
      icon: icon.trim() || undefined,
      category: category || undefined,
      tags: parseTagsText(tagsText),
      amount_minor: amountMinor,
      currency: groupCurrency,
      paid_by_user_id: paidBy,
      frequency: submitCadence.frequency,
      ...(submitCadence.frequency === 'custom'
        ? {
            interval_count: submitCadence.intervalCount,
            interval_unit: submitCadence.intervalUnit,
          }
        : {}),
      next_run_date: trimmedDate,
      ...(isDayOfMonthAnchored(
        submitCadence.frequency,
        submitCadence.intervalUnit,
        submitCadence.intervalCount,
      )
        ? { day_of_month: dayFromISODate(trimmedDate) }
        : {}),
    };

    if (useDefaultSplit) {
      body.split_mode = 'default';
    } else {
      const compiled = compileSplitDraft(splitDraft, members, amountMinor, groupCurrency, paidBy);
      if (compiled.error || !compiled.payload) {
        setError(compiled.error ?? 'Invalid split configuration.');
        return;
      }
      body.split_mode = compiled.payload.split_mode as Exclude<SplitMode, 'itemized'>;
      body.participants = compiled.payload.participants;
      body.exact_minor = compiled.payload.exact_minor;
      body.percents = compiled.payload.percents;
      body.shares = compiled.payload.shares;
    }

    setSubmittingBoth(true);
    let created: RecurringRuleDTO;
    try {
      created = await api.createRecurringRule(groupId, body);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to create recurring bill.');
      setSubmittingBoth(false);
      return;
    }

    if (sourceExpense && linkSourceExpense) {
      createdRuleRef.current = created;
      setCreatedRule(created);
      onPartialRuleCreated(created);
      try {
        const linked = await api.attachExpenseToRecurring(groupId, created.id, sourceExpense.id);
        onCreated({ rule: linked.rule, linkedExpense: linked.expense });
      } catch (err) {
        const msg = err instanceof Error ? err.message : 'Failed to link existing expense.';
        setError(
          `Recurring bill “${formatExpenseTitle(created.payee, created.description)}” was created, but linking this expense failed: ${msg} Click Retry Linking to try again without creating a duplicate bill.`,
        );
      } finally {
        setSubmittingBoth(false);
      }
      return;
    }

    setSubmittingBoth(false);
    onCreated({ rule: created });
  };

  const clearNameErr = (p: string, d: string) => {
    if (invalidField === 'name' && (p.trim() || d.trim())) {
      setInvalidField(null);
      setError('');
    }
  };
  const prioritizedDescs = useMemo(
    () => lookupPayeeDescriptions(textSuggestions, payee),
    [textSuggestions, payee],
  );

  return (
    <form className="form-stack" onSubmit={handleSubmit}>
      {error && (
        <div ref={alertRef} className="alert alert-danger" role="alert">
          {error}
        </div>
      )}

      <div className="form-row-2">
        <div className="field">
          <label htmlFor={payeeId}>Payee (optional)</label>
          <AutocompleteInput
            inputRef={payeeInputRef}
            id={payeeId}
            placeholder="e.g. Con Edison, Netflix"
            maxLength={120}
            data-initial-focus="true"
            disabled={submitting || lockedAfterPartialCreate}
            aria-invalid={invalidField === 'name' ? 'true' : 'false'}
            aria-describedby={payeeDescHintId}
            listboxLabel="Payee suggestions"
            value={payee}
            suggestions={textSuggestions?.payees ?? EMPTY_SUGGESTIONS}
            onChange={(next) => {
              setPayee(next);
              clearNameErr(next, description);
            }}
          />
        </div>
        <div className="field">
          <label htmlFor={descId}>Description (optional)</label>
          <AutocompleteInput
            id={descId}
            placeholder="e.g. Monthly internet, Electric bill"
            maxLength={200}
            disabled={submitting || lockedAfterPartialCreate}
            aria-invalid={invalidField === 'name' ? 'true' : 'false'}
            aria-describedby={payeeDescHintId}
            listboxLabel="Description suggestions"
            value={description}
            suggestions={textSuggestions?.descriptions ?? EMPTY_SUGGESTIONS}
            prioritized={prioritizedDescs}
            onChange={(next) => {
              setDescription(next);
              clearNameErr(payee, next);
            }}
          />
        </div>
      </div>
      <p id={payeeDescHintId} className="hint" style={{ marginTop: '-0.5rem' }}>
        Enter a payee, a description, or both.
      </p>

      <div className="form-row-currency">
        <div className="field">
          <label htmlFor={currencyId}>Currency</label>
          <select id={currencyId} className="input" value={groupCurrency} disabled>
            <option value={groupCurrency}>{currencyLabel(groupCurrency)}</option>
          </select>
        </div>
        <div className="field">
          <label htmlFor={amountId}>Expected amount ({symbol})</label>
          <input
            ref={amountInputRef}
            id={amountId}
            type="text"
            inputMode={currencyInputMode(groupCurrency)}
            placeholder={currencyInputPlaceholder(groupCurrency)}
            className="input mono tabular"
            required
            disabled={submitting || lockedAfterPartialCreate}
            aria-invalid={invalidField === 'amount' ? 'true' : 'false'}
            value={amountInput}
            onChange={(e) => {
              const next = e.target.value;
              setAmountInput(next);
              if (invalidField === 'amount') {
                const parsed = parseDecimalToMinor(next, groupCurrency);
                if (parsed !== null && parsed > 0) {
                  setInvalidField(null);
                  setError('');
                }
              }
            }}
          />
        </div>
      </div>
      <p className="hint" style={{ marginTop: '-0.5rem' }}>
        {hasForeignOriginal && sourceExpense
          ? `Converted from ${formatMinor(sourceExpense.original_amount_minor!, normalizeCurrency(sourceExpense.original_currency))}. Recurring bills use the group's primary currency (${groupCurrency}).`
          : `Recurring bills use the group's primary currency (${groupCurrency}).`}
      </p>

      <div className="form-row-2">
        <div className="field">
          <label htmlFor={paidById}>Paid by</label>
          <select
            id={paidById}
            className="input"
            disabled={submitting || lockedAfterPartialCreate}
            value={paidBy}
            onChange={(e) => setPaidBy(e.target.value)}
          >
            {members.map((m) => (
              <option key={m.id} value={m.id}>
                {m.name}
                {m.id === currentUserId ? ' (You)' : ''}
              </option>
            ))}
          </select>
        </div>

        {(() => {
          const effectiveCat = category || 'Other';
          const inheritedIcon = resolveCategoryIcon(effectiveCat, groupCategoryIcons);
          return (
            <EmojiField
              id={iconId}
              label="Icon (optional override)"
              value={icon}
              placeholder={inheritedIcon}
              maxLength={128}
              disabled={submitting || lockedAfterPartialCreate}
              mode="expense"
              hint={
                <span className="hint">
                  Leave blank to use {effectiveCat} icon ({inheritedIcon}).
                </span>
              }
              onChange={setIcon}
            />
          );
        })()}
      </div>

      <div className="field">
        <label htmlFor={categoryId}>Category</label>
        <select
          id={categoryId}
          className="input"
          disabled={submitting || lockedAfterPartialCreate}
          value={category}
          onChange={(e) => setCategory(e.target.value)}
        >
          <option value="">Auto (suggest)</option>
          {isArchivedSourceCategory && sourceExpense?.category && (
            <option value={sourceExpense.category}>{sourceExpense.category} (archived)</option>
          )}
          {categoriesForSelect.map((cat) => (
            <option key={cat} value={cat}>
              {cat}
            </option>
          ))}
        </select>
      </div>

      <TagsAutocompleteInput
        id={tagsId}
        label="Tags (optional, comma-separated)"
        value={tagsText}
        onChange={setTagsText}
        availableTags={suggestedTags}
        disabled={submitting || lockedAfterPartialCreate}
        showSuggestionsOnlyWhenFocused
      />

      <div className="form-row-2" style={{ alignItems: 'start' }}>
        <RecurringCadenceFields
          frequencyId={freqId}
          frequency={frequency}
          intervalCount={intervalCount}
          intervalUnit={intervalUnit}
          intervalError={intervalError}
          disabled={submitting || lockedAfterPartialCreate}
          describedBy={scheduleHintId}
          intervalCountRef={intervalCountInputRef}
          onFrequencyChange={handleFrequencyChange}
          onIntervalCountChange={(val) => {
            setIntervalCount(val);
            if (intervalError) {
              setIntervalError('');
              setError('');
            }
            syncSourceNextDate(frequency, val, intervalUnit);
          }}
          onIntervalCountBlur={() => {
            if (frequency === 'custom') {
              const check = validateCustomIntervalCount(intervalCount, intervalUnit);
              setIntervalError(check.error);
            }
          }}
          onIntervalUnitChange={(nextUnit) => {
            setIntervalUnit(nextUnit);
            if (intervalError) {
              if (error === intervalError) {
                setError('');
              }
              setIntervalError('');
            }
            syncSourceNextDate(frequency, intervalCount, nextUnit);
          }}
        />

        <div className="field">
          <label htmlFor={nextRunId}>
            {sourceExpense ? 'Next due date' : 'Start / next due date'}
          </label>
          <input
            ref={nextRunInputRef}
            id={nextRunId}
            type="date"
            className="input mono"
            required
            disabled={submitting || lockedAfterPartialCreate}
            aria-invalid={invalidField === 'date' ? 'true' : 'false'}
            aria-describedby={scheduleHintId}
            value={nextRunDate}
            onChange={(e) => {
              const next = e.target.value;
              setNextDateTouched(true);
              setNextRunDate(next);
              if (invalidField === 'date' && /^\d{4}-\d{2}-\d{2}$/.test(next.trim())) {
                setInvalidField(null);
                setError('');
              }
            }}
          />
        </div>
      </div>
      <p id={scheduleHintId} className="hint" style={{ marginTop: '-0.5rem' }}>
        {scheduleHint}
        {sourceExpense && !nextDateTouched && /^\d{4}-\d{2}-\d{2}$/.test(nextRunDate)
          ? ` Next after ${formatDateWithYear(sourceExpense.expense_date)}.`
          : ''}
      </p>

      <div className="stack-sm">
        <label className="settings-toggle-row" htmlFor={defaultSplitId}>
          <input
            id={defaultSplitId}
            type="checkbox"
            checked={useDefaultSplit}
            disabled={submitting || lockedAfterPartialCreate}
            onChange={(e) => setUseDefaultSplit(e.target.checked)}
          />
          <span className="settings-toggle-copy">
            <strong>
              Use group default split
              {defaultSplitLabel ? ` (${defaultSplitLabel})` : ''}
            </strong>
            <span className="hint">
              {initialSplit.itemizedFallbackNote
                ? 'Original expense used an itemized split. Recurring bills use the group default or equal/exact/percent/shares splits (pre-filled with exact totals if you customize below).'
                : "Applies the group's current default split rule when confirming each bill."}
            </span>
          </span>
        </label>

        {!useDefaultSplit && (
          <SplitEditor
            members={members}
            draft={splitDraft}
            onChange={setSplitDraft}
            amountMinor={parsedAmountMinor}
            currency={groupCurrency}
            paidByUserId={paidBy}
            allowedModes={['equal', 'exact', 'percent', 'shares', 'personal']}
            idPrefix="create-recurring-split"
            disabled={submitting || lockedAfterPartialCreate}
          />
        )}
      </div>

      {sourceExpense && (
        <label className="settings-toggle-row" htmlFor={linkSourceId}>
          <input
            id={linkSourceId}
            type="checkbox"
            checked={linkSourceExpense}
            disabled={submitting || lockedAfterPartialCreate}
            onChange={(e) => setLinkSourceExpense(e.target.checked)}
          />
          <span className="settings-toggle-copy">
            <strong>Link this existing expense to the new recurring bill</strong>
            <span className="hint">
              No duplicate expense is created. Future bills surface as reminders on the due date.
            </span>
          </span>
        </label>
      )}

      <div className="form-actions">
        <button type="button" className="btn" disabled={submitting} onClick={onCancel}>
          {lockedAfterPartialCreate ? 'Close' : 'Cancel'}
        </button>
        <button type="submit" className="btn btn-primary" disabled={submitting}>
          {submitting
            ? lockedAfterPartialCreate
              ? 'Linking…'
              : 'Creating…'
            : lockedAfterPartialCreate
              ? 'Retry Linking'
              : 'Create Recurring Bill'}
        </button>
      </div>
    </form>
  );
}
