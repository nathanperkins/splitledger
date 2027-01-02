import { useEffect, useMemo, useState } from 'react';
import type { ExpenseDetailDTO, GroupDetailDTO } from '../../api/client';
import { clearExpenseDraft } from '../../lib/expenseDraft';
import {
  currencyInputMode,
  currencyInputPlaceholder,
  currencySymbol,
  formatMinor,
  minorToInputValue,
} from '../../lib/money';
import type { LocalExpenseDraft } from '../../lib/localDrafts';
import type { QueuedExpenseItem } from '../../lib/offlineQueue';
import {
  EMPTY_SUGGESTIONS,
  lookupPayeeDescriptions,
  type TextSuggestionsData,
} from '../../lib/textSuggestions';
import { defaultSplitRatioLabel } from '../ledger/BalanceCard';
import { DiscardChangesDialog } from '../ui/ConfirmDialog';
import { ModalDialog } from '../ui/ModalDialog';
import { formatAddExpenseSubmitLabel } from './addExpenseHelpers';
import { AddExpenseMoreOptions } from './AddExpenseMoreOptions';
import { AiReviewDiffCard } from './AiReviewDiffCard';
import { AutocompleteInput } from './AutocompleteInput';
import { DuplicateWarningBanner, ReplaceExpenseConfirmPanel } from './DuplicateWarningBanner';
import { FxRateFields } from './FxRateFields';
import { useAddExpenseForm } from './useAddExpenseForm';
import { useAddExpenseReplace } from './useAddExpenseReplace';
import { useAddExpenseSubmit } from './useAddExpenseSubmit';

interface AddExpenseDialogProps {
  open: boolean;
  onClose: () => void;
  group: GroupDetailDTO;
  currentUserId: string;
  suggestedTags?: string[];
  suggestedMetadataKeys?: string[];
  textSuggestions?: TextSuggestionsData;
  duplicateExpense?: ExpenseDetailDTO | null;
  editingQueuedItem?: QueuedExpenseItem | null;
  editingLocalDraft?: LocalExpenseDraft | null;
  sessionKey?: number;
  readOnlyOffline?: boolean;
  onCreated: (created: ExpenseDetailDTO, meta?: { warning?: string }) => void;
  onQueued?: (item: QueuedExpenseItem, mode: 'created' | 'updated') => void;
  onSaveLocalDraft?: (
    draft: LocalExpenseDraft,
  ) => { ok: true } | { ok: false; error: string } | void;
  onLocalDraftPosted?: (draftId: string) => void;
}

export function AddExpenseDialog({
  open,
  onClose,
  group,
  currentUserId,
  suggestedTags = [],
  suggestedMetadataKeys = [],
  textSuggestions,
  duplicateExpense = null,
  editingQueuedItem = null,
  editingLocalDraft = null,
  sessionKey = 0,
  readOnlyOffline = false,
  onCreated,
  onQueued,
  onSaveLocalDraft,
  onLocalDraftPosted,
}: AddExpenseDialogProps) {
  const [submitting, setSubmitting] = useState(false);
  const [isDirty, setIsDirty] = useState(false);
  const [confirmDiscardOpen, setConfirmDiscardOpen] = useState(false);

  useEffect(() => {
    if (!open) {
      setSubmitting(false);
      setIsDirty(false);
      setConfirmDiscardOpen(false);
    }
  }, [open, group.id]);

  const requestClose = () => {
    if (submitting) {
      return;
    }
    if (isDirty) {
      setConfirmDiscardOpen(true);
      return;
    }
    onClose();
  };

  const isDuplicate = duplicateExpense !== null;
  const isEditingQueued = editingQueuedItem !== null;
  const isEditingLocalDraft = !isEditingQueued && editingLocalDraft !== null;

  return (
    <>
      <ModalDialog
        open={open}
        dirty={isDirty}
        disableClose={submitting}
        onCloseRequest={requestClose}
        onClose={() => {
          if (!submitting) {
            setIsDirty(false);
            setConfirmDiscardOpen(false);
            onClose();
          }
        }}
        title={
          isEditingQueued
            ? 'Edit Queued Expense'
            : isEditingLocalDraft
              ? readOnlyOffline
                ? 'Edit Expense Draft'
                : 'Review Expense Draft'
              : isDuplicate
                ? 'Duplicate Expense'
                : readOnlyOffline
                  ? 'Add Expense (Offline)'
                  : 'Add Expense'
        }
        subtitle={
          isEditingQueued
            ? editingQueuedItem.errorMessage
              ? `Last sync error: ${editingQueuedItem.errorMessage}`
              : 'Saved offline — update details and save to retry sync.'
            : isEditingLocalDraft
              ? readOnlyOffline
                ? 'Saved as a local draft — it will not auto-sync until you review and post online.'
                : 'Reviewing saved draft — confirm details and click Post Expense.'
              : isDuplicate
                ? 'Review and edit before saving — nothing is saved automatically.'
                : readOnlyOffline
                  ? 'Offline — expense will be queued on this device and synced automatically.'
                  : `Group default: ${defaultSplitRatioLabel(group)} (can override in More options)`
        }
        wide
      >
        {open && (
          <AddExpenseForm
            key={`${group.id}:${sessionKey}:${editingQueuedItem?.id ?? editingLocalDraft?.id ?? duplicateExpense?.id ?? 'new'}`}
            group={group}
            currentUserId={currentUserId}
            suggestedTags={suggestedTags}
            suggestedMetadataKeys={suggestedMetadataKeys}
            textSuggestions={textSuggestions}
            duplicateExpense={duplicateExpense}
            editingQueuedItem={editingQueuedItem}
            editingLocalDraft={isEditingLocalDraft ? editingLocalDraft : null}
            readOnlyOffline={readOnlyOffline}
            onSubmittingChange={setSubmitting}
            onDirtyChange={setIsDirty}
            onCancel={requestClose}
            onCreated={(created, meta) => {
              clearExpenseDraft(currentUserId, group.id);
              setIsDirty(false);
              setConfirmDiscardOpen(false);
              onCreated(created, meta);
            }}
            onQueued={(item, mode) => {
              if (mode === 'created' && !isDuplicate) {
                clearExpenseDraft(currentUserId, group.id);
              }
              setIsDirty(false);
              setConfirmDiscardOpen(false);
              onQueued?.(item, mode);
            }}
            onSaveLocalDraft={
              onSaveLocalDraft
                ? (draft) => {
                    const res = onSaveLocalDraft(draft);
                    if (!res || res.ok) {
                      if (!isDuplicate && !isEditingLocalDraft) {
                        clearExpenseDraft(currentUserId, group.id);
                      }
                      setIsDirty(false);
                      setConfirmDiscardOpen(false);
                      onClose();
                    }
                    return res;
                  }
                : undefined
            }
            onLocalDraftPosted={onLocalDraftPosted}
          />
        )}
      </ModalDialog>
      <DiscardChangesDialog
        open={open && confirmDiscardOpen}
        onKeepEditing={() => setConfirmDiscardOpen(false)}
        onDiscard={() => {
          if (!isDuplicate && !isEditingQueued && !isEditingLocalDraft) {
            clearExpenseDraft(currentUserId, group.id);
          }
          setConfirmDiscardOpen(false);
          setIsDirty(false);
          onClose();
        }}
      />
    </>
  );
}

type AddExpenseFormProps = Pick<
  AddExpenseDialogProps,
  | 'group'
  | 'currentUserId'
  | 'textSuggestions'
  | 'onCreated'
  | 'onSaveLocalDraft'
  | 'onLocalDraftPosted'
> & {
  suggestedTags: string[];
  suggestedMetadataKeys: string[];
  duplicateExpense: ExpenseDetailDTO | null;
  editingQueuedItem: QueuedExpenseItem | null;
  editingLocalDraft: LocalExpenseDraft | null;
  readOnlyOffline: boolean;
  onSubmittingChange: (submitting: boolean) => void;
  onDirtyChange: (dirty: boolean) => void;
  onCancel: () => void;
  onQueued: (item: QueuedExpenseItem, mode: 'created' | 'updated') => void;
};

function AddExpenseForm(props: AddExpenseFormProps) {
  const {
    group,
    currentUserId,
    suggestedTags,
    suggestedMetadataKeys,
    textSuggestions,
    duplicateExpense,
    editingQueuedItem,
    editingLocalDraft,
    readOnlyOffline,
    onSubmittingChange,
    onDirtyChange,
    onCancel,
    onCreated,
    onQueued,
    onSaveLocalDraft,
    onLocalDraftPosted,
  } = props;
  const form = useAddExpenseForm({
    group,
    currentUserId,
    duplicateExpense,
    editingQueuedItem,
    editingLocalDraft,
    readOnlyOffline,
    onSubmittingChange,
    onDirtyChange,
  });

  const {
    handleSubmit,
    handleSaveLocalDraft,
    aiReview,
    handleAcceptAiReview,
    handleRejectAiReview,
  } = useAddExpenseSubmit({
    group,
    currentUserId,
    groupCurrency: form.groupCurrency,
    editingQueuedItem,
    editingLocalDraft,
    readOnlyOffline,
    payee: form.payee,
    description: form.description,
    expenseDate: form.expenseDate,
    icon: form.icon,
    category: form.category,
    tagsText: form.tagsText,
    metadataPairs: form.metadataPairs,
    amountDollars: form.amountDollars,
    currency: form.currency,
    manualRate: form.manualRate,
    paidBy: form.paidBy,
    overrideSplit: form.overrideSplit,
    splitDraft: form.splitDraft,
    comment: form.comment,
    repeatMonthly: form.repeatMonthly,
    repeatFrequency: form.repeatFrequency,
    repeatIntervalCount: form.repeatIntervalCount,
    repeatIntervalUnit: form.repeatIntervalUnit,
    setRepeatIntervalError: form.setRepeatIntervalError,
    repeatIntervalCountRef: form.repeatIntervalCountRef,
    pendingInvalidTargetRef: form.pendingInvalidTargetRef,
    isForeign: form.isForeign,
    hasManualRate: form.hasManualRate,
    isForeignPendingFx: form.isForeignPendingFx,
    activeRate: form.activeRate,
    canonicalAmountMinor: form.canonicalAmountMinor,
    splitAmountMinor: form.splitAmountMinor,
    splitCurrency: form.splitCurrency,
    dupConfirmBeforeSubmit: form.dupCheck.confirmBeforeSubmit,
    alreadyShownDuplicateIds: form.dupCheck.matches.map((m) => m.expense_id),
    validateForeignRate: form.validateForeignRate,
    expandIfHiddenFieldError: form.expandIfHiddenFieldError,
    submittingRef: form.submittingRef,
    replacingRef: form.replacingRef,
    mountedRef: form.mountedRef,
    activeGroupIdRef: form.activeGroupIdRef,
    payeeInputRef: form.payeeInputRef,
    setSubmitting: form.setSubmitting,
    setError: form.setError,
    setMissingNameError: form.setMissingNameError,
    setMoreOptionsOpen: form.setMoreOptionsOpen,
    onCreated,
    onQueued,
    onSaveLocalDraft,
    onLocalDraftPosted,
  });

  const { handleRequestReplace, handleConfirmReplace, handleCancelReplace } = useAddExpenseReplace({
    group,
    groupCurrency: form.groupCurrency,
    payee: form.payee,
    description: form.description,
    expenseDate: form.expenseDate,
    icon: form.icon,
    iconTouched: form.iconTouched,
    category: form.category,
    tagsText: form.tagsText,
    tagsTouched: form.tagsTouched,
    metadataPairs: form.metadataPairs,
    amountDollars: form.amountDollars,
    currency: form.currency,
    manualRate: form.manualRate,
    paidBy: form.paidBy,
    overrideSplit: form.overrideSplit,
    splitDraft: form.splitDraft,
    isForeign: form.isForeign,
    hasManualRate: form.hasManualRate,
    itemizedTotal: form.itemizedTotal,
    canonicalAmountMinor: form.canonicalAmountMinor,
    replacingId: form.replacingId,
    replaceState: form.replaceState,
    validateForeignRate: form.validateForeignRate,
    submittingRef: form.submittingRef,
    replacingRef: form.replacingRef,
    replaceSeqRef: form.replaceSeqRef,
    replaceAbortRef: form.replaceAbortRef,
    mountedRef: form.mountedRef,
    activeGroupIdRef: form.activeGroupIdRef,
    payeeInputRef: form.payeeInputRef,
    setSubmitting: form.setSubmitting,
    setError: form.setError,
    setMissingNameError: form.setMissingNameError,
    setMoreOptionsOpen: form.setMoreOptionsOpen,
    setReplacingId: form.setReplacingId,
    setReplaceState: form.setReplaceState,
    onCreated,
  });

  const prioritizedDescriptions = useMemo(
    () => lookupPayeeDescriptions(textSuggestions, form.payee),
    [textSuggestions, form.payee],
  );

  if (form.replaceState) {
    return (
      <ReplaceExpenseConfirmPanel
        existing={form.replaceState.existing}
        incoming={form.replaceState.incoming}
        preview={form.replaceState.preview}
        previewError={form.replaceState.previewError}
        submitError={form.replaceState.submitError}
        submitting={form.submitting}
        draftCommentSkipped={form.comment.trim().length > 0}
        onBack={handleCancelReplace}
        onConfirm={() => void handleConfirmReplace()}
      />
    );
  }

  if (aiReview.reviewState) {
    const memberNameById = Object.fromEntries(group.members.map((m) => [m.id, m.name]));
    return (
      <AiReviewDiffCard
        mode="create"
        review={aiReview.reviewState.response}
        groupCurrency={form.groupCurrency}
        memberNameById={memberNameById}
        repeatMonthly={Boolean(aiReview.reviewState.basePayload.repeat_monthly)}
        submitting={form.submitting}
        error={form.error}
        onBack={() => {
          form.setError('');
          aiReview.clearReview();
        }}
        onReject={() => void handleRejectAiReview()}
        onAccept={(acceptedFields, linkRuleId) =>
          void handleAcceptAiReview(acceptedFields, linkRuleId)
        }
        onReplaceDuplicate={(match) => {
          form.setError('');
          aiReview.clearReview();
          void handleRequestReplace(match);
        }}
      />
    );
  }

  return (
    <form
      ref={form.formRef}
      className="form-stack"
      onSubmit={handleSubmit}
      onInvalidCapture={form.handleFormInvalidCapture}
    >
      {editingLocalDraft && (
        <div className={`alert ${readOnlyOffline ? 'alert-warn' : 'alert-ok'}`} role="status">
          {readOnlyOffline
            ? 'Editing local draft — saved drafts do not auto-sync until you review and post online.'
            : 'Reviewing saved draft — confirm details and click Post Expense.'}
        </div>
      )}
      {form.pendingDraft && (
        <div className="alert alert-warn flex-between" role="status">
          <span>
            Saved draft from{' '}
            {new Date(form.pendingDraft.savedAt).toLocaleString(undefined, {
              month: 'short',
              day: 'numeric',
              hour: 'numeric',
              minute: '2-digit',
            })}
            {form.pendingDraft.payee.trim() ? ` (${form.pendingDraft.payee.trim()})` : ''}
          </span>
          <div className="flex-wrap" style={{ gap: '0.4rem' }}>
            <button
              type="button"
              className="btn btn-sm btn-primary"
              onClick={form.handleRestoreDraft}
            >
              Restore draft
            </button>
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              onClick={form.handleDiscardSavedDraft}
            >
              Discard draft
            </button>
          </div>
        </div>
      )}

      {readOnlyOffline && !editingQueuedItem && (
        <div className="alert" role="status">
          Offline mode — saving will queue this expense on your device and sync automatically when
          you reconnect.
        </div>
      )}

      {form.error && (
        <div className="alert alert-danger" role="alert">
          {form.error}
        </div>
      )}

      <div className="form-row-2">
        <div className="field">
          <label htmlFor="add-exp-payee">Payee (optional)</label>
          <AutocompleteInput
            inputRef={form.payeeInputRef}
            id="add-exp-payee"
            placeholder="e.g. Target, Amazon, Blue Bottle"
            maxLength={120}
            data-initial-focus="true"
            aria-invalid={form.missingNameError ? 'true' : 'false'}
            aria-describedby="add-exp-payee-desc-hint"
            listboxLabel="Payee suggestions"
            value={form.payee}
            suggestions={textSuggestions?.payees ?? EMPTY_SUGGESTIONS}
            onChange={(next) => {
              form.setPayee(next);
              if (next.trim() || form.description.trim()) {
                form.setMissingNameError(false);
                if (form.error === 'Enter a payee, a description, or both.') {
                  form.setError('');
                }
              }
            }}
          />
        </div>

        <div className="field">
          <label htmlFor="add-exp-desc">Description (optional)</label>
          <AutocompleteInput
            id="add-exp-desc"
            placeholder="e.g. Ibuprofen & bandages, Weekly groceries"
            maxLength={200}
            aria-invalid={form.missingNameError ? 'true' : 'false'}
            aria-describedby="add-exp-payee-desc-hint"
            listboxLabel="Description suggestions"
            value={form.description}
            suggestions={textSuggestions?.descriptions ?? EMPTY_SUGGESTIONS}
            prioritized={prioritizedDescriptions}
            onChange={(next) => {
              form.setDescription(next);
              if (form.payee.trim() || next.trim()) {
                form.setMissingNameError(false);
                if (form.error === 'Enter a payee, a description, or both.') {
                  form.setError('');
                }
              }
            }}
          />
        </div>
      </div>
      <p id="add-exp-payee-desc-hint" className="hint" style={{ marginTop: '-0.5rem' }}>
        Enter a payee, a description, or both. Description guides auto-category first.
      </p>

      <div className="form-row-2">
        <div className="field">
          <label htmlFor="add-exp-date">Date</label>
          <input
            id="add-exp-date"
            type="date"
            className="input"
            required
            aria-invalid="false"
            data-error="add-exp-date-err"
            value={form.expenseDate}
            onChange={(e) => form.setExpenseDate(e.target.value)}
          />
          <div id="add-exp-date-err" className="error-msg">
            Please choose a valid calendar date.
          </div>
        </div>

        <div className="field">
          <label htmlFor="add-exp-amount">
            {form.isItemized
              ? `Computed Total (${currencySymbol(form.currency)})`
              : `Amount (${currencySymbol(form.currency)})`}
          </label>
          <input
            id="add-exp-amount"
            type="text"
            inputMode={currencyInputMode(form.currency)}
            placeholder={currencyInputPlaceholder(form.currency)}
            className="input mono tabular"
            required={!form.isItemized}
            disabled={form.isItemized}
            aria-invalid="false"
            data-error="add-exp-amount-err"
            value={
              form.isItemized
                ? form.itemizedTotal !== null
                  ? minorToInputValue(form.itemizedTotal, form.groupCurrency)
                  : ''
                : form.amountDollars
            }
            onChange={(e) => form.setAmountDollars(e.target.value)}
          />
          <div id="add-exp-amount-err" className="error-msg">
            Enter an amount greater than {formatMinor(0, form.currency)}.
          </div>
        </div>
      </div>

      {form.isForeign && (
        <>
          {(readOnlyOffline || editingQueuedItem) && (
            <div className="field">
              <label className="checkbox-pill">
                <input
                  type="checkbox"
                  checked={form.fetchRateOnSync}
                  disabled={form.submitting}
                  onChange={(e) => {
                    const checked = e.target.checked;
                    form.setFetchRateOnSync(checked);
                    if (checked) {
                      form.setManualRate('');
                    }
                    form.setError('');
                  }}
                />
                <span>Fetch exchange rate on sync</span>
              </label>
              <span className="hint">
                {form.fetchRateOnSync
                  ? `Leave blank to fetch the ${form.currency} → ${form.groupCurrency} rate automatically when syncing.`
                  : 'Enter a manual rate override below to lock in the conversion offline.'}
              </span>
            </div>
          )}
          <FxRateFields
            idPrefix="add-exp"
            sourceCurrency={form.currency}
            targetCurrency={form.groupCurrency}
            sourceAmountMinor={form.inputAmountMinor}
            fetchedRate={form.fx.fetchedRate}
            loading={form.fx.loading}
            fetchError={form.fx.error}
            manualRate={form.manualRate}
            onManualRateChange={(val) => {
              form.setManualRate(val);
              if (val.trim() !== '') {
                form.setFetchRateOnSync(false);
              }
            }}
            onRetryFetch={form.fx.retry}
            disabled={form.submitting}
            previewLabel={`Converted total (${form.groupCurrency})`}
          />
        </>
      )}

      <div className="form-row-2">
        <div className="field">
          <label htmlFor="add-exp-paid-by">Paid by</label>
          <select
            id="add-exp-paid-by"
            className="input"
            aria-invalid="false"
            value={form.paidBy}
            onChange={(e) => form.setPaidBy(e.target.value)}
          >
            {group.members.map((m) => (
              <option key={m.id} value={m.id}>
                {m.name}
                {m.id === currentUserId ? ' (You)' : ''}
              </option>
            ))}
          </select>
        </div>

        <div className="field">
          <label htmlFor="add-exp-category">Category</label>
          <select
            id="add-exp-category"
            name="category"
            className="input"
            aria-invalid="false"
            value={form.category}
            onChange={(e) => {
              const nextCat = e.target.value;
              form.setCategory(nextCat);
              const trimmed = nextCat.trim();
              if (trimmed) {
                form.setSplitDraft((prev) =>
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
            <option value="">
              {form.suggestedCategory
                ? `Auto (suggest: ${form.suggestedCategory})`
                : 'Auto (suggest)'}
            </option>
            {group.categories.map((cat) => (
              <option key={cat} value={cat}>
                {cat}
              </option>
            ))}
          </select>
        </div>
      </div>

      <AddExpenseMoreOptions
        group={group}
        groupCurrency={form.groupCurrency}
        suggestedTags={suggestedTags}
        suggestedMetadataKeys={suggestedMetadataKeys}
        moreOptionsOpen={form.moreOptionsOpen}
        moreOptionsSummary={form.moreOptionsSummary}
        panelRef={form.moreOptionsPanelRef}
        onToggleOpen={() => form.setMoreOptionsOpen((open) => !open)}
        currency={form.currency}
        onCurrencyChange={form.handleCurrencyChange}
        category={form.category}
        suggestedCategory={form.suggestedCategory}
        icon={form.icon}
        onIconChange={(next) => {
          form.setIconTouched(true);
          form.setIcon(next);
        }}
        tagsText={form.tagsText}
        onTagsTextChange={(next) => {
          form.setTagsTouched(true);
          form.setTagsText(next);
        }}
        overrideSplit={form.overrideSplit}
        onOverrideSplitChange={form.setOverrideSplit}
        splitDraft={form.splitDraft}
        onSplitDraftChange={form.setSplitDraft}
        isForeign={form.isForeign}
        isItemized={form.isItemized}
        splitAmountMinor={form.splitAmountMinor}
        splitCurrency={form.splitCurrency}
        canonicalAmountMinor={form.canonicalAmountMinor}
        paidBy={form.paidBy}
        onAmountDollarsChange={form.setAmountDollars}
        comment={form.comment}
        onCommentChange={form.setComment}
        metadataPairs={form.metadataPairs}
        onMetadataPairsChange={form.setMetadataPairs}
        repeatMonthly={form.repeatMonthly}
        onRepeatMonthlyChange={form.handleRepeatMonthlyChange}
        repeatFrequency={form.repeatFrequency}
        onRepeatFrequencyChange={form.handleRepeatFrequencyChange}
        repeatIntervalCount={form.repeatIntervalCount}
        onRepeatIntervalCountChange={form.handleRepeatIntervalCountChange}
        repeatIntervalUnit={form.repeatIntervalUnit}
        onRepeatIntervalUnitChange={form.handleRepeatIntervalUnitChange}
        repeatIntervalError={form.repeatIntervalError}
        onRepeatIntervalErrorChange={form.setRepeatIntervalError}
        repeatIntervalCountRef={form.repeatIntervalCountRef}
        expenseDate={form.expenseDate}
        submitting={form.submitting}
      />

      <DuplicateWarningBanner
        matches={form.dupCheck.matches}
        confirmLabel="Add Anyway"
        blockedOnSubmit={form.dupCheck.blockedOnSubmit}
        onReplace={(match) => void handleRequestReplace(match)}
        replacingId={form.replacingId}
        disabled={form.submitting}
        currency={form.groupCurrency}
      />

      <div className="form-actions">
        <button type="button" className="btn" disabled={form.submitting} onClick={onCancel}>
          Cancel
        </button>
        {!editingQueuedItem && onSaveLocalDraft && (!editingLocalDraft || !readOnlyOffline) && (
          <button
            type="button"
            className="btn"
            disabled={form.submitting || form.replacingId !== null}
            onClick={handleSaveLocalDraft}
          >
            {editingLocalDraft ? 'Update Draft' : 'Save as Draft'}
          </button>
        )}
        {aiReview.reviewing && (
          <>
            <span className="visually-hidden" role="status">
              Reviewing expense before saving…
            </span>
            <button
              type="button"
              className="btn btn-sm btn-ghost ai-review-skip-btn"
              onClick={aiReview.skipReview}
            >
              Skip &amp; save now
            </button>
          </>
        )}
        <button
          type="submit"
          className="btn btn-primary"
          disabled={form.submitting || form.replacingId !== null}
        >
          {formatAddExpenseSubmitLabel({
            editingQueuedItem: Boolean(editingQueuedItem),
            editingLocalDraft: Boolean(editingLocalDraft),
            readOnlyOffline,
            submitting: form.submitting,
            reviewing: aiReview.reviewing,
            checkingDuplicates: form.dupCheck.checking,
            hasMatches: form.dupCheck.hasMatches,
          })}
        </button>
      </div>
    </form>
  );
}
