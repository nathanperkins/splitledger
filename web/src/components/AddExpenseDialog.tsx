import { useEffect, useRef, useState, type FormEvent } from 'react';
import { api, type GroupDetailDTO } from '../api/client';
import { todayPlainDate } from '../lib/dates';
import { centsToInputValue, parseDollarsToCents } from '../lib/money';
import { defaultSplitRatioLabel } from './BalanceCard';
import { DuplicateWarningBanner, useDuplicateCheck } from './DuplicateWarningBanner';
import { ModalDialog } from './ModalDialog';
import {
  compileSplitDraft,
  computeItemizedGrandTotalCents,
  createInitialSplitDraft,
  SplitEditor,
  type SplitDraftState,
  type SplitMode,
} from './SplitEditor';

interface AddExpenseDialogProps {
  open: boolean;
  onClose: () => void;
  group: GroupDetailDTO;
  currentUserId: string;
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
  onCreated,
}: AddExpenseDialogProps) {
  return (
    <ModalDialog
      open={open}
      onClose={onClose}
      title="Add Expense"
      subtitle={`Group default: ${defaultSplitRatioLabel(group)} (can override below)`}
      wide
    >
      <AddExpenseForm
        key={group.id}
        group={group}
        currentUserId={currentUserId}
        onCancel={onClose}
        onCreated={onCreated}
      />
    </ModalDialog>
  );
}

function AddExpenseForm({
  group,
  currentUserId,
  onCancel,
  onCreated,
}: {
  group: GroupDetailDTO;
  currentUserId: string;
  onCancel: () => void;
  onCreated: () => void;
}) {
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
  const [metaNote, setMetaNote] = useState('');
  const [repeatMonthly, setRepeatMonthly] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');

  const submittingRef = useRef(false);
  const mountedRef = useRef(true);
  const activeGroupIdRef = useRef(group.id);
  activeGroupIdRef.current = group.id;

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const isItemized = overrideSplit && splitDraft.mode === 'itemized';
  const itemizedTotal = isItemized ? computeItemizedGrandTotalCents(splitDraft) : null;
  const amountCentsForPreview = isItemized ? null : parseDollarsToCents(amountDollars);
  const effectiveAmountCents = isItemized ? itemizedTotal : amountCentsForPreview;

  const dupCheck = useDuplicateCheck({
    groupId: group.id,
    description,
    expenseDate,
    amountCents: effectiveAmountCents,
  });

  // Auto-suggest category, tags & icon as description is typed (until user edits them).
  useEffect(() => {
    const q = description.trim();
    if (q.length < 3) {
      setSuggestedCategory('');
      return;
    }
    if (tagsTouched && iconTouched && category !== '') {
      return;
    }
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      api
        .suggestTags(group.id, q, controller.signal)
        .then((res) => {
          if (controller.signal.aborted) {
            return;
          }
          setSuggestedCategory(res.category ?? '');
          if (!tagsTouched && res.tags.length > 0) {
            setTagsText(res.tags.join(', '));
          }
          if (!iconTouched && res.icon) {
            setIcon(res.icon);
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
  }, [group.id, description, tagsTouched, iconTouched, category]);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (submittingRef.current) {
      return;
    }
    setError('');
    const desc = description.trim();
    if (!desc) {
      setError('Please enter a description.');
      return;
    }
    const itemized = overrideSplit && splitDraft.mode === 'itemized';
    const amountCents = itemized ? null : parseDollarsToCents(amountDollars);

    if (!overrideSplit && (amountCents === null || amountCents <= 0)) {
      setError('Please enter an amount greater than $0.00.');
      return;
    }

    const tags = tagsText
      .split(',')
      .map((t) => t.trim().replace(/^#+/, '').toLowerCase())
      .filter(Boolean);

    const metadata: Record<string, string> | undefined = metaNote.trim()
      ? { note: metaNote.trim() }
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
          description: desc,
          expense_date: expenseDate,
          icon: icon.trim() || undefined,
          category: category || undefined,
          tags,
          metadata,
          amount_cents: amountCents!,
          paid_by_user_id: paidBy,
          comment: comment.trim() || undefined,
          repeat_monthly: repeatMonthly || undefined,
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
        description: desc,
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

  return (
    <form className="form-stack" onSubmit={handleSubmit}>
      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}

      <div className="form-row-2">
        <div className="field">
          <label htmlFor="add-exp-desc">Description</label>
          <input
            id="add-exp-desc"
            type="text"
            className="input"
            placeholder="e.g. Trader Joe's, Dinner, PG&E"
            required
            data-initial-focus="true"
            aria-invalid="false"
            data-error="add-exp-desc-err"
            value={description}
            onChange={(e) => setDescription(e.target.value)}
          />
          <div id="add-exp-desc-err" className="error-msg">
            Please enter an expense description.
          </div>
        </div>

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
        <label htmlFor="add-exp-tags">Tags (optional, comma-separated)</label>
        <input
          id="add-exp-tags"
          type="text"
          className="input"
          placeholder="groceries, weekly, vet"
          aria-invalid="false"
          value={tagsText}
          onChange={(e) => {
            setTagsTouched(true);
            setTagsText(e.target.value);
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

      <div className="form-row-2">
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

        <div className="field">
          <label htmlFor="add-exp-meta">Metadata note (optional)</label>
          <input
            id="add-exp-meta"
            type="text"
            className="input"
            placeholder="Store or order ref"
            aria-invalid="false"
            value={metaNote}
            onChange={(e) => setMetaNote(e.target.value)}
          />
        </div>
      </div>

      <div className="field">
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
          <span>Repeat monthly</span>
        </label>
        <span id="add-exp-repeat-hint" className="hint">
          {isItemized
            ? 'Itemized receipts cannot repeat monthly.'
            : repeatMonthly
              ? 'Surfaces as a suggested bill next month ($0.00 balance impact until confirmed).'
              : 'Optional: schedule a monthly reminder card you can confirm or adjust when due.'}
        </span>
      </div>

      <DuplicateWarningBanner
        matches={dupCheck.matches}
        confirmLabel="Add Anyway"
        blockedOnSubmit={dupCheck.blockedOnSubmit}
      />

      <div className="form-actions">
        <button type="button" className="btn" onClick={onCancel}>
          Cancel
        </button>
        <button type="submit" className="btn btn-primary" disabled={submitting}>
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
