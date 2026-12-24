import { useEffect, useRef, useState, type FormEvent } from 'react';
import {
  api,
  type DuplicateMatchDTO,
  type EditPreviewResponse,
  type ExpenseDetailDTO,
  type ExpenseEditFields,
  type GroupDetailDTO,
} from '../api/client';
import { todayPlainDate } from '../lib/dates';
import { centsToInputValue, parseDollarsToCents } from '../lib/money';
import {
  formatFrequencyNextHint,
  formatFrequencyWeekdayLabel,
  formatWeekdayFromISO,
  RECURRING_FREQUENCY_OPTIONS,
  type RecurringFrequency,
} from '../lib/recurring';
import { defaultSplitRatioLabel } from './BalanceCard';
import {
  DuplicateWarningBanner,
  ReplaceExpenseConfirmPanel,
  useDuplicateCheck,
  type ReplacePreviewValues,
} from './DuplicateWarningBanner';
import {
  compileMetadataDraft,
  MetadataPairsEditor,
  type MetadataPairRow,
} from './MetadataPairsEditor';
import { ModalDialog } from './ModalDialog';
import {
  compileSplitDraft,
  computeItemizedGrandTotalCents,
  createInitialSplitDraft,
  SplitEditor,
  type SplitDraftState,
  type SplitMode,
} from './SplitEditor';
import { parseTagsText, TagsAutocompleteInput } from './TagsAutocompleteInput';

interface AddExpenseDialogProps {
  open: boolean;
  onClose: () => void;
  group: GroupDetailDTO;
  currentUserId: string;
  suggestedTags?: string[];
  suggestedMetadataKeys?: string[];
  onCreated: () => void;
}

function buildDefaultSplitDraft(group: GroupDetailDTO): SplitDraftState {
  const mode = (group.default_split_mode || 'equal') as SplitMode;
  return createInitialSplitDraft(group.members, mode, {
    participants: group.default_split_config.participants,
    percents: group.default_split_config.percents,
    shares: group.default_split_config.shares,
  });
}

export function AddExpenseDialog({
  open,
  onClose,
  group,
  currentUserId,
  suggestedTags = [],
  suggestedMetadataKeys = [],
  onCreated,
}: AddExpenseDialogProps) {
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    if (!open) {
      setSubmitting(false);
    }
  }, [open, group.id]);

  return (
    <ModalDialog
      open={open}
      dirty={submitting}
      onCloseRequest={() => {
        // Ignore Esc / backdrop / Close while create or replace mutation is in flight.
      }}
      onClose={() => {
        if (!submitting) {
          onClose();
        }
      }}
      title="Add Expense"
      subtitle={`Group default: ${defaultSplitRatioLabel(group)} (can override below)`}
      wide
    >
      <AddExpenseForm
        key={group.id}
        group={group}
        currentUserId={currentUserId}
        suggestedTags={suggestedTags}
        suggestedMetadataKeys={suggestedMetadataKeys}
        onSubmittingChange={setSubmitting}
        onCancel={() => {
          if (!submitting) {
            onClose();
          }
        }}
        onCreated={onCreated}
      />
    </ModalDialog>
  );
}

function AddExpenseForm({
  group,
  currentUserId,
  suggestedTags,
  suggestedMetadataKeys,
  onSubmittingChange,
  onCancel,
  onCreated,
}: {
  group: GroupDetailDTO;
  currentUserId: string;
  suggestedTags: string[];
  suggestedMetadataKeys: string[];
  onSubmittingChange: (submitting: boolean) => void;
  onCancel: () => void;
  onCreated: () => void;
}) {
  const [payee, setPayee] = useState('');
  const [description, setDescription] = useState('');
  const [icon, setIcon] = useState('');
  const [iconTouched, setIconTouched] = useState(false);
  const [category, setCategory] = useState('');
  const [suggestedCategory, setSuggestedCategory] = useState('');
  const [tagsText, setTagsText] = useState('');
  const [tagsTouched, setTagsTouched] = useState(false);
  const [expenseDate, setExpenseDate] = useState(() => todayPlainDate());
  const [amountDollars, setAmountDollars] = useState('');
  const [paidBy, setPaidBy] = useState(currentUserId);
  const [overrideSplit, setOverrideSplit] = useState(false);
  const [splitDraft, setSplitDraft] = useState<SplitDraftState>(() =>
    buildDefaultSplitDraft(group),
  );
  const [comment, setComment] = useState('');
  const [metadataPairs, setMetadataPairs] = useState<MetadataPairRow[]>([]);
  const [repeatMonthly, setRepeatMonthly] = useState(false);
  const [repeatFrequency, setRepeatFrequency] = useState<RecurringFrequency>('monthly');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');
  const [missingNameError, setMissingNameError] = useState(false);
  const [replacingId, setReplacingId] = useState<string | null>(null);
  const [replaceState, setReplaceState] = useState<{
    existing: ExpenseDetailDTO;
    patchBody: ExpenseEditFields;
    incoming: ReplacePreviewValues;
    preview: EditPreviewResponse | null;
    previewError: string;
    submitError: string;
  } | null>(null);

  const submittingRef = useRef(false);
  const replacingRef = useRef(false);
  const replaceSeqRef = useRef(0);
  const replaceAbortRef = useRef<AbortController | null>(null);
  const mountedRef = useRef(true);
  const payeeInputRef = useRef<HTMLInputElement>(null);
  const activeGroupIdRef = useRef(group.id);
  activeGroupIdRef.current = group.id;

  useEffect(() => {
    onSubmittingChange(submitting);
  }, [submitting, onSubmittingChange]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      replaceSeqRef.current += 1;
      replaceAbortRef.current?.abort();
      replaceAbortRef.current = null;
    };
  }, []);

  const isItemized = overrideSplit && splitDraft.mode === 'itemized';
  const itemizedTotal = isItemized ? computeItemizedGrandTotalCents(splitDraft) : null;
  const amountCentsForPreview = isItemized ? null : parseDollarsToCents(amountDollars);
  const effectiveAmountCents = isItemized ? itemizedTotal : amountCentsForPreview;

  const dupCheck = useDuplicateCheck({
    groupId: group.id,
    payee,
    description,
    expenseDate,
    amountCents: effectiveAmountCents,
  });

  // Auto-suggest category, tags & icon as payee or description is typed (description beats payee).
  useEffect(() => {
    const p = payee.trim();
    const q = description.trim();
    if (p.length < 3 && q.length < 3) {
      setSuggestedCategory('');
      if (!tagsTouched) {
        setTagsText('');
      }
      if (!iconTouched) {
        setIcon('');
      }
      return;
    }
    if (tagsTouched && iconTouched && category !== '') {
      return;
    }
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      api
        .suggestTags(group.id, q, controller.signal, p)
        .then((res) => {
          if (controller.signal.aborted) {
            return;
          }
          setSuggestedCategory(res.category ?? '');
          if (!tagsTouched) {
            setTagsText(res.tags.join(', '));
          }
          if (!iconTouched) {
            setIcon(res.icon || '');
          }
        })
        .catch(() => {
          // Non-critical autocomplete hint
        });
    }, 250);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [group.id, payee, description, tagsTouched, iconTouched, category]);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (submittingRef.current || replacingRef.current) {
      return;
    }
    setError('');
    setMissingNameError(false);
    const trimmedPayee = payee.trim();
    const desc = description.trim();
    if (!trimmedPayee && !desc) {
      setMissingNameError(true);
      setError('Enter a payee, a description, or both.');
      payeeInputRef.current?.focus();
      return;
    }
    const itemized = overrideSplit && splitDraft.mode === 'itemized';
    const amountCents = itemized ? null : parseDollarsToCents(amountDollars);

    if (!overrideSplit && (amountCents === null || amountCents <= 0)) {
      setError('Please enter an amount greater than $0.00.');
      return;
    }

    const tags = parseTagsText(tagsText);

    const compiledMeta = compileMetadataDraft(metadataPairs);
    if (compiledMeta.error) {
      setError(compiledMeta.error);
      return;
    }
    const metadata: Record<string, string> | undefined = compiledMeta.hasEntries
      ? compiledMeta.metadata
      : undefined;

    const targetGroupId = group.id;

    if (!overrideSplit) {
      submittingRef.current = true;
      setSubmitting(true);
      try {
        const proceed = await dupCheck.confirmBeforeSubmit();
        if (!mountedRef.current || activeGroupIdRef.current !== targetGroupId || !proceed) {
          return;
        }
        await api.createExpense(targetGroupId, {
          payee: trimmedPayee || undefined,
          description: desc || undefined,
          expense_date: expenseDate,
          icon: icon.trim() || undefined,
          category: category || undefined,
          tags,
          metadata,
          amount_cents: amountCents!,
          paid_by_user_id: paidBy,
          comment: comment.trim() || undefined,
          repeat_monthly: repeatMonthly || undefined,
          recurring_frequency: repeatMonthly ? repeatFrequency : undefined,
        });
        if (!mountedRef.current || activeGroupIdRef.current !== targetGroupId) {
          return;
        }
        onCreated();
      } catch (err) {
        if (mountedRef.current && activeGroupIdRef.current === targetGroupId) {
          setError(err instanceof Error ? err.message : 'Failed to create expense.');
        }
      } finally {
        submittingRef.current = false;
        if (mountedRef.current && activeGroupIdRef.current === targetGroupId) {
          setSubmitting(false);
        }
      }
      return;
    }

    const compiled = compileSplitDraft(splitDraft, group.members, amountCents);
    if (compiled.error || !compiled.payload) {
      setError(compiled.error ?? 'Invalid split configuration.');
      return;
    }

    submittingRef.current = true;
    setSubmitting(true);
    try {
      const proceed = await dupCheck.confirmBeforeSubmit();
      if (!mountedRef.current || activeGroupIdRef.current !== targetGroupId || !proceed) {
        return;
      }
      await api.createExpense(targetGroupId, {
        payee: trimmedPayee || undefined,
        description: desc || undefined,
        expense_date: expenseDate,
        icon: icon.trim() || undefined,
        category: category || undefined,
        tags,
        metadata,
        amount_cents: compiled.payload.amount_cents,
        paid_by_user_id: paidBy,
        split_mode: compiled.payload.split_mode,
        participants: compiled.payload.participants,
        percents: compiled.payload.percents,
        exact_cents: compiled.payload.exact_cents,
        shares: compiled.payload.shares,
        items: compiled.payload.items,
        tax_cents: compiled.payload.tax_cents,
        tip_cents: compiled.payload.tip_cents,
        comment: comment.trim() || undefined,
        repeat_monthly: !itemized && repeatMonthly ? true : undefined,
        recurring_frequency: !itemized && repeatMonthly ? repeatFrequency : undefined,
      });
      if (!mountedRef.current || activeGroupIdRef.current !== targetGroupId) {
        return;
      }
      onCreated();
    } catch (err) {
      if (mountedRef.current && activeGroupIdRef.current === targetGroupId) {
        setError(err instanceof Error ? err.message : 'Failed to create expense.');
      }
    } finally {
      submittingRef.current = false;
      if (mountedRef.current && activeGroupIdRef.current === targetGroupId) {
        setSubmitting(false);
      }
    }
  };

  const handleRequestReplace = async (match: DuplicateMatchDTO) => {
    if (submittingRef.current || replacingId !== null) {
      return;
    }
    setError('');
    setMissingNameError(false);
    const trimmedPayee = payee.trim();
    const desc = description.trim();
    if (!trimmedPayee && !desc) {
      setMissingNameError(true);
      setError('Enter a payee, a description, or both.');
      payeeInputRef.current?.focus();
      return;
    }
    const itemized = overrideSplit && splitDraft.mode === 'itemized';
    const rawAmountCents = itemized ? null : parseDollarsToCents(amountDollars);
    if (!overrideSplit && (rawAmountCents === null || rawAmountCents <= 0)) {
      setError('Please enter an amount greater than $0.00.');
      return;
    }

    let compiledPayload: ReturnType<typeof compileSplitDraft>['payload'] | null = null;
    if (overrideSplit) {
      const compiled = compileSplitDraft(splitDraft, group.members, rawAmountCents);
      if (compiled.error || !compiled.payload) {
        setError(compiled.error ?? 'Invalid split configuration.');
        return;
      }
      compiledPayload = compiled.payload;
    }

    const compiledMeta = compileMetadataDraft(metadataPairs);
    if (compiledMeta.error) {
      setError(compiledMeta.error);
      return;
    }

    const finalAmountCents =
      compiledPayload?.amount_cents ?? (itemized ? (itemizedTotal ?? 0) : rawAmountCents!);
    const tags = parseTagsText(tagsText);
    const targetGroupId = group.id;

    replaceAbortRef.current?.abort();
    const controller = new AbortController();
    replaceAbortRef.current = controller;
    const seq = ++replaceSeqRef.current;
    replacingRef.current = true;
    setReplacingId(match.expense_id);
    try {
      const existing = await api.getExpense(targetGroupId, match.expense_id, controller.signal);
      if (
        controller.signal.aborted ||
        !mountedRef.current ||
        activeGroupIdRef.current !== targetGroupId ||
        replaceSeqRef.current !== seq
      ) {
        return;
      }

      const patchBody: ExpenseEditFields = {
        expense_date: expenseDate,
        amount_cents: finalAmountCents,
        paid_by_user_id: paidBy,
      };
      if (trimmedPayee) {
        patchBody.payee = trimmedPayee;
      } else if (!existing.payee) {
        patchBody.payee = '';
      }
      if (desc) {
        patchBody.description = desc;
      } else if (!existing.description) {
        patchBody.description = '';
      }
      if (category) {
        patchBody.category = category;
      }
      if (iconTouched && icon.trim()) {
        patchBody.icon = icon.trim();
      }
      if (tagsTouched) {
        patchBody.tags = tags;
      }
      if (compiledMeta.hasEntries && compiledMeta.metadata) {
        patchBody.metadata = { ...(existing.metadata ?? {}), ...compiledMeta.metadata };
      }

      let splitLabel = existing.split_mode;
      if (compiledPayload) {
        patchBody.split_mode = compiledPayload.split_mode;
        patchBody.participants = compiledPayload.participants;
        patchBody.percents = compiledPayload.percents;
        patchBody.exact_cents = compiledPayload.exact_cents;
        patchBody.shares = compiledPayload.shares;
        patchBody.items = compiledPayload.items;
        patchBody.tax_cents = compiledPayload.tax_cents;
        patchBody.tip_cents = compiledPayload.tip_cents;
        splitLabel = compiledPayload.split_mode;
      } else if (
        existing.split_mode === 'itemized' &&
        existing.amount_cents !== finalAmountCents
      ) {
        const defMode = (group.default_split_mode || 'equal') as ExpenseEditFields['split_mode'];
        patchBody.split_mode = defMode;
        if (defMode === 'equal' && group.default_split_config.participants) {
          patchBody.participants = group.default_split_config.participants;
        } else if (defMode === 'percent' && group.default_split_config.percents) {
          patchBody.percents = group.default_split_config.percents;
        } else if (defMode === 'shares' && group.default_split_config.shares) {
          patchBody.shares = group.default_split_config.shares;
        }
        splitLabel = defMode ?? 'equal';
      }

      const paidByName =
        group.members.find((m) => m.id === paidBy)?.name ?? match.paid_by_name;
      const incoming: ReplacePreviewValues = {
        payee: patchBody.payee ?? existing.payee,
        description: patchBody.description ?? existing.description,
        expenseDate,
        amountCents: finalAmountCents,
        paidByName,
        categoryLabel: category || `${existing.category || 'Other'} (preserved)`,
        splitLabel,
        preservesMetadata: !compiledMeta.hasEntries,
      };

      let preview: EditPreviewResponse | null = null;
      let previewError = '';
      try {
        preview = await api.previewEditExpense(
          targetGroupId,
          existing.id,
          patchBody,
          controller.signal,
        );
      } catch (err) {
        if (controller.signal.aborted || replaceSeqRef.current !== seq) {
          return;
        }
        previewError =
          err instanceof Error
            ? err.message
            : 'Cannot preview replacing this expense.';
      }
      if (
        controller.signal.aborted ||
        !mountedRef.current ||
        activeGroupIdRef.current !== targetGroupId ||
        replaceSeqRef.current !== seq
      ) {
        return;
      }
      setReplaceState({
        existing,
        patchBody,
        incoming,
        preview,
        previewError,
        submitError: '',
      });
    } catch (err) {
      if (
        !controller.signal.aborted &&
        mountedRef.current &&
        activeGroupIdRef.current === targetGroupId &&
        replaceSeqRef.current === seq
      ) {
        setError(
          err instanceof Error
            ? err.message
            : 'Could not load existing expense details.',
        );
      }
    } finally {
      if (replaceAbortRef.current === controller) {
        replaceAbortRef.current = null;
      }
      if (replaceSeqRef.current === seq) {
        replacingRef.current = false;
        if (mountedRef.current && activeGroupIdRef.current === targetGroupId) {
          setReplacingId(null);
        }
      }
    }
  };

  const handleConfirmReplace = async () => {
    if (!replaceState || submittingRef.current) {
      return;
    }
    const targetGroupId = group.id;
    submittingRef.current = true;
    setSubmitting(true);
    setReplaceState((prev) => (prev ? { ...prev, submitError: '' } : prev));
    try {
      await api.updateExpense(
        targetGroupId,
        replaceState.existing.id,
        replaceState.patchBody,
      );
      if (!mountedRef.current || activeGroupIdRef.current !== targetGroupId) {
        return;
      }
      onCreated();
    } catch (err) {
      if (mountedRef.current && activeGroupIdRef.current === targetGroupId) {
        setReplaceState((prev) =>
          prev
            ? {
                ...prev,
                submitError:
                  err instanceof Error
                    ? err.message
                    : 'Failed to replace expense.',
              }
            : prev,
        );
      }
    } finally {
      submittingRef.current = false;
      if (mountedRef.current && activeGroupIdRef.current === targetGroupId) {
        setSubmitting(false);
      }
    }
  };

  if (replaceState) {
    return (
      <ReplaceExpenseConfirmPanel
        existing={replaceState.existing}
        incoming={replaceState.incoming}
        preview={replaceState.preview}
        previewError={replaceState.previewError}
        submitError={replaceState.submitError}
        submitting={submitting}
        draftCommentSkipped={comment.trim().length > 0}
        onBack={() => {
          replaceSeqRef.current += 1;
          replaceAbortRef.current?.abort();
          replaceAbortRef.current = null;
          replacingRef.current = false;
          setReplacingId(null);
          setReplaceState(null);
        }}
        onConfirm={() => void handleConfirmReplace()}
      />
    );
  }

  return (
    <form className="form-stack" onSubmit={handleSubmit}>
      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}

      <div className="form-row-2">
        <div className="field">
          <label htmlFor="add-exp-payee">Payee (optional)</label>
          <input
            ref={payeeInputRef}
            id="add-exp-payee"
            type="text"
            className="input"
            placeholder="e.g. Target, Amazon, Blue Bottle"
            maxLength={120}
            data-initial-focus="true"
            aria-invalid={missingNameError ? 'true' : 'false'}
            aria-describedby="add-exp-payee-desc-hint"
            value={payee}
            onChange={(e) => {
              const next = e.target.value;
              setPayee(next);
              if (next.trim() || description.trim()) {
                setMissingNameError(false);
                if (error === 'Enter a payee, a description, or both.') {
                  setError('');
                }
              }
            }}
          />
        </div>

        <div className="field">
          <label htmlFor="add-exp-desc">Description (optional)</label>
          <input
            id="add-exp-desc"
            type="text"
            className="input"
            placeholder="e.g. Ibuprofen & bandages, Weekly groceries"
            maxLength={200}
            aria-invalid={missingNameError ? 'true' : 'false'}
            aria-describedby="add-exp-payee-desc-hint"
            value={description}
            onChange={(e) => {
              const next = e.target.value;
              setDescription(next);
              if (payee.trim() || next.trim()) {
                setMissingNameError(false);
                if (error === 'Enter a payee, a description, or both.') {
                  setError('');
                }
              }
            }}
          />
        </div>
      </div>
      <p id="add-exp-payee-desc-hint" className="hint" style={{ marginTop: '-0.5rem' }}>
        Enter a payee, a description, or both. Description guides auto-category first.
      </p>

      <div className="field">
        <label htmlFor="add-exp-date">Date</label>
        <input
          id="add-exp-date"
          type="date"
          className="input"
          required
          aria-invalid="false"
          data-error="add-exp-date-err"
          value={expenseDate}
          onChange={(e) => setExpenseDate(e.target.value)}
        />
        <div id="add-exp-date-err" className="error-msg">
          Please choose a valid calendar date.
        </div>
      </div>

      <div className="form-row-2">
        <div className="field">
          <label htmlFor="add-exp-amount">
            {isItemized ? 'Computed Total ($)' : 'Amount ($)'}
          </label>
          <input
            id="add-exp-amount"
            type="number"
            step="0.01"
            min="0.01"
            placeholder="0.00"
            className="input mono tabular"
            required={!isItemized}
            disabled={isItemized}
            aria-invalid="false"
            data-error="add-exp-amount-err"
            value={
              isItemized
                ? itemizedTotal !== null
                  ? centsToInputValue(itemizedTotal)
                  : ''
                : amountDollars
            }
            onChange={(e) => setAmountDollars(e.target.value)}
          />
          <div id="add-exp-amount-err" className="error-msg">
            Enter a dollar amount greater than $0.00.
          </div>
        </div>

        <div className="field">
          <label htmlFor="add-exp-paid-by">Paid by</label>
          <select
            id="add-exp-paid-by"
            className="input"
            aria-invalid="false"
            value={paidBy}
            onChange={(e) => setPaidBy(e.target.value)}
          >
            {group.members.map((m) => (
              <option key={m.id} value={m.id}>
                {m.name}
                {m.id === currentUserId ? ' (You)' : ''}
              </option>
            ))}
          </select>
        </div>
      </div>

      <div className="form-row-2">
        <div className="field">
          <label htmlFor="add-exp-category">Category</label>
          <select
            id="add-exp-category"
            name="category"
            className="input"
            aria-invalid="false"
            value={category}
            onChange={(e) => setCategory(e.target.value)}
          >
            <option value="">
              {suggestedCategory
                ? `Auto (suggest: ${suggestedCategory})`
                : 'Auto (suggest)'}
            </option>
            {group.categories.map((cat) => (
              <option key={cat} value={cat}>
                {cat}
              </option>
            ))}
          </select>
        </div>

        <div className="field">
          <label htmlFor="add-exp-icon">Icon (optional emoji)</label>
          <input
            id="add-exp-icon"
            type="text"
            className="input"
            placeholder="🛒"
            maxLength={16}
            aria-invalid="false"
            value={icon}
            onChange={(e) => {
              setIconTouched(true);
              setIcon(e.target.value);
            }}
          />
        </div>
      </div>

      <div className="field">
        <TagsAutocompleteInput
          id="add-exp-tags"
          label="Tags (optional, comma-separated)"
          value={tagsText}
          availableTags={suggestedTags}
          disabled={submitting}
          onChange={(next) => {
            setTagsTouched(true);
            setTagsText(next);
          }}
        />
      </div>

      <div className="field">
        <label className="checkbox-pill">
          <input
            type="checkbox"
            checked={overrideSplit}
            onChange={(e) => setOverrideSplit(e.target.checked)}
          />
          <span>
            Override group default split ({defaultSplitRatioLabel(group)})
          </span>
        </label>
      </div>

      {overrideSplit && (
        <SplitEditor
          members={group.members}
          draft={splitDraft}
          onChange={setSplitDraft}
          amountCents={amountCentsForPreview}
          idPrefix="add-exp-split"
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
          onChange={(e) => setComment(e.target.value)}
        />
      </div>

      <MetadataPairsEditor
        pairs={metadataPairs}
        onChange={setMetadataPairs}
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
              checked={!isItemized && repeatMonthly}
              disabled={isItemized}
              aria-describedby="add-exp-repeat-hint"
              onChange={(e) => setRepeatMonthly(e.target.checked)}
            />
            <span>Repeat</span>
          </label>
          {!isItemized && repeatMonthly && (
            <div
              style={{
                display: 'inline-flex',
                alignItems: 'center',
                gap: '0.4rem',
              }}
            >
              <label
                htmlFor="add-exp-repeat-frequency"
                style={{ fontSize: '0.82rem', fontWeight: 600 }}
              >
                Frequency
              </label>
              <select
                id="add-exp-repeat-frequency"
                name="recurring_frequency"
                className="input input-compact"
                style={{ width: 'auto' }}
                value={repeatFrequency}
                onChange={(e) =>
                  setRepeatFrequency(e.target.value as RecurringFrequency)
                }
              >
                {RECURRING_FREQUENCY_OPTIONS.map((opt) => (
                  <option key={opt.value} value={opt.value}>
                    {opt.label}
                  </option>
                ))}
              </select>
            </div>
          )}
        </div>
        <span id="add-exp-repeat-hint" className="hint">
          {isItemized
            ? 'Itemized receipts cannot repeat automatically.'
            : repeatMonthly
              ? (() => {
                  const weekday = formatWeekdayFromISO(expenseDate);
                  const weekdayNote =
                    weekday &&
                    (repeatFrequency === 'weekly' || repeatFrequency === 'biweekly')
                      ? ` · ${formatFrequencyWeekdayLabel(repeatFrequency, expenseDate)}`
                      : '';
                  return `Surfaces as a suggested bill ${formatFrequencyNextHint(repeatFrequency)}${weekdayNote} ($0.00 balance impact until confirmed).`;
                })()
              : 'Optional: schedule a recurring reminder card you can confirm or adjust when due.'}
        </span>
      </div>

      <DuplicateWarningBanner
        matches={dupCheck.matches}
        confirmLabel="Add Anyway"
        blockedOnSubmit={dupCheck.blockedOnSubmit}
        onReplace={(match) => void handleRequestReplace(match)}
        replacingId={replacingId}
        disabled={submitting}
      />

      <div className="form-actions">
        <button type="button" className="btn" disabled={submitting} onClick={onCancel}>
          Cancel
        </button>
        <button
          type="submit"
          className="btn btn-primary"
          disabled={submitting || replacingId !== null}
        >
          {submitting
            ? dupCheck.checking
              ? 'Checking…'
              : 'Adding…'
            : dupCheck.hasMatches
              ? 'Add Anyway'
              : 'Add Expense'}
        </button>
      </div>
    </form>
  );
}
