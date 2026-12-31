import type { MutableRefObject, RefObject, FormEvent } from 'react';
import { api, type ExpenseDetailDTO, type GroupDetailDTO } from '../../api/client';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import { generateLocalDraftId, type LocalExpenseDraft } from '../../lib/localDrafts';
import { formatMinor, parseDecimalToMinor, type SupportedCurrency } from '../../lib/money';
import { isNetworkError } from '../../lib/offlineCache';
import {
  enqueueExpense,
  generateIdempotencyKey,
  updateQueuedExpense,
  type QueuedExpenseItem,
} from '../../lib/offlineQueue';
import type { RecurringFrequency } from '../../lib/recurring';
import { compileMetadataDraft, type MetadataPairRow } from './MetadataPairsEditor';
import { compileSplitDraft, compileStoredItems, type SplitDraftState } from './SplitEditor';
import { parseTagsText } from './TagsAutocompleteInput';

export interface UseAddExpenseSubmitParams {
  group: GroupDetailDTO;
  currentUserId: string;
  groupCurrency: SupportedCurrency;
  editingQueuedItem: QueuedExpenseItem | null;
  editingLocalDraft?: LocalExpenseDraft | null;
  readOnlyOffline: boolean;
  payee: string;
  description: string;
  expenseDate: string;
  icon: string;
  category: string;
  tagsText: string;
  metadataPairs: MetadataPairRow[];
  amountDollars: string;
  currency: SupportedCurrency;
  manualRate: string;
  paidBy: string;
  overrideSplit: boolean;
  splitDraft: SplitDraftState;
  comment: string;
  repeatMonthly: boolean;
  repeatFrequency: RecurringFrequency;
  isForeign: boolean;
  hasManualRate: boolean;
  isForeignPendingFx: boolean;
  activeRate: string | null;
  canonicalAmountMinor: number | null;
  splitAmountMinor: number | null;
  splitCurrency: SupportedCurrency;
  dupConfirmBeforeSubmit: () => Promise<boolean>;
  validateForeignRate: () => string | null;
  expandIfHiddenFieldError: (message: string) => void;
  submittingRef: MutableRefObject<boolean>;
  replacingRef: MutableRefObject<boolean>;
  mountedRef: MutableRefObject<boolean>;
  activeGroupIdRef: MutableRefObject<string>;
  payeeInputRef: RefObject<HTMLInputElement | null>;
  setSubmitting: (submitting: boolean) => void;
  setError: (error: string) => void;
  setMissingNameError: (missing: boolean) => void;
  setMoreOptionsOpen: (open: boolean) => void;
  onCreated: (created: ExpenseDetailDTO) => void;
  onQueued: (item: QueuedExpenseItem, mode: 'created' | 'updated') => void;
  onSaveLocalDraft?: (
    draft: LocalExpenseDraft,
  ) => { ok: true } | { ok: false; error: string } | void;
  onLocalDraftPosted?: (draftId: string) => void;
}

export function useAddExpenseSubmit({
  group,
  currentUserId,
  groupCurrency,
  editingQueuedItem,
  editingLocalDraft = null,
  readOnlyOffline,
  payee,
  description,
  expenseDate,
  icon,
  category,
  tagsText,
  metadataPairs,
  amountDollars,
  currency,
  manualRate,
  paidBy,
  overrideSplit,
  splitDraft,
  comment,
  repeatMonthly,
  repeatFrequency,
  isForeign,
  hasManualRate,
  isForeignPendingFx,
  activeRate,
  canonicalAmountMinor,
  splitAmountMinor,
  splitCurrency,
  dupConfirmBeforeSubmit,
  validateForeignRate,
  expandIfHiddenFieldError,
  submittingRef,
  replacingRef,
  mountedRef,
  activeGroupIdRef,
  payeeInputRef,
  setSubmitting,
  setError,
  setMissingNameError,
  setMoreOptionsOpen,
  onCreated,
  onQueued,
  onSaveLocalDraft,
  onLocalDraftPosted,
}: UseAddExpenseSubmitParams) {
  const saveLocalDraftRecord = (
    targetGroupId: string,
    body: Parameters<typeof api.createExpense>[1],
    fxPending: boolean,
  ): boolean => {
    if (!onSaveLocalDraft) {
      return false;
    }
    const now = new Date().toISOString();
    const title = formatExpenseTitle(body.payee ?? '', body.description ?? '') || 'Draft expense';
    const itemsSum = Array.isArray(body.items)
      ? body.items.reduce((acc, it) => acc + (it.amount_minor ?? 0), 0) +
        (body.tax_minor ?? 0) +
        (body.tip_minor ?? 0)
      : 0;
    const amountMinor = body.amount_minor && body.amount_minor > 0 ? body.amount_minor : itemsSum;
    const record: LocalExpenseDraft = {
      id: editingLocalDraft?.id ?? generateLocalDraftId(),
      kind: 'expense',
      groupId: targetGroupId,
      createdAt: editingLocalDraft?.createdAt ?? now,
      updatedAt: now,
      currency: body.currency ?? groupCurrency,
      summaryTitle: title,
      summaryMeta: `${body.expense_date ?? expenseDate}${fxPending ? ' · FX pending' : ''}`,
      amountMinor,
      fxPending: fxPending || undefined,
      payload: body,
    };
    const res = onSaveLocalDraft(record);
    if (res && !res.ok) {
      setError(res.error);
      return false;
    }
    return true;
  };

  const submitOrQueueExpense = async (
    targetGroupId: string,
    body: Parameters<typeof api.createExpense>[1],
    fxPending: boolean,
  ) => {
    if (editingQueuedItem) {
      const prevItems = updateQueuedExpense(currentUserId, editingQueuedItem.id, {
        payload: body,
        groupCurrency,
        fxPending,
        status: 'pending',
        errorMessage: undefined,
      });
      const updated = prevItems.find((it) => it.id === editingQueuedItem.id);
      if (updated && updated.status === 'pending' && !updated.errorMessage) {
        onQueued(updated, 'updated');
      } else {
        setError('Could not update queued expense (device storage may be full or disabled).');
      }
      return;
    }

    if (editingLocalDraft && readOnlyOffline) {
      saveLocalDraftRecord(targetGroupId, body, fxPending);
      return;
    }

    const idempotencyKey = generateIdempotencyKey();

    const queueLocally = (
      queuedBody: Parameters<typeof api.createExpense>[1],
      queuedFxPending: boolean,
    ) => {
      const res = enqueueExpense({
        id: idempotencyKey,
        userId: currentUserId,
        groupId: targetGroupId,
        payload: queuedBody,
        groupCurrency,
        fxPending: queuedFxPending,
      });
      if (!res.ok) {
        setError(res.error);
        return;
      }
      onQueued(res.item, 'created');
    };

    if (readOnlyOffline) {
      queueLocally(body, fxPending);
      return;
    }

    submittingRef.current = true;
    setSubmitting(true);
    try {
      const proceed = await dupConfirmBeforeSubmit();
      if (!mountedRef.current || activeGroupIdRef.current !== targetGroupId || !proceed) {
        return;
      }
      const created = await api.createExpense(targetGroupId, body, idempotencyKey);
      if (!mountedRef.current || activeGroupIdRef.current !== targetGroupId) {
        return;
      }
      if (editingLocalDraft) {
        onLocalDraftPosted?.(editingLocalDraft.id);
      }
      onCreated(created);
    } catch (err) {
      if (mountedRef.current && activeGroupIdRef.current === targetGroupId) {
        if (isNetworkError(err)) {
          if (editingLocalDraft) {
            saveLocalDraftRecord(targetGroupId, body, isForeign && !hasManualRate);
            return;
          }
          const isExactForeign =
            isForeign &&
            !hasManualRate &&
            body.split_mode === 'exact' &&
            Boolean(body.exact_minor && Object.keys(body.exact_minor).length > 0);
          if (isExactForeign && activeRate) {
            queueLocally({ ...body, fx_rate: activeRate, fx_rate_date: expenseDate }, false);
            return;
          }
          const fallbackFxPending = isForeign && !hasManualRate;
          queueLocally(body, fallbackFxPending);
          return;
        }
        const message = err instanceof Error ? err.message : 'Failed to create expense.';
        expandIfHiddenFieldError(message);
        setError(message);
      }
    } finally {
      submittingRef.current = false;
      if (mountedRef.current && activeGroupIdRef.current === targetGroupId) {
        setSubmitting(false);
      }
    }
  };

  const compileExpensePayload = (
    forLocalDraft: boolean,
  ): { targetGroupId: string; body: Parameters<typeof api.createExpense>[1] } | null => {
    setError('');
    setMissingNameError(false);
    const trimmedPayee = payee.trim();
    const desc = description.trim();
    if (!trimmedPayee && !desc) {
      setMissingNameError(true);
      setError('Enter a payee, a description, or both.');
      payeeInputRef.current?.focus();
      return null;
    }
    const itemized = !isForeign && overrideSplit && splitDraft.mode === 'itemized';
    const rawAmountMinor = itemized ? null : parseDecimalToMinor(amountDollars, currency);

    if (!itemized && (rawAmountMinor === null || rawAmountMinor <= 0)) {
      setError(`Please enter an amount greater than ${formatMinor(0, currency)}.`);
      return null;
    }
    if (!forLocalDraft) {
      const fxValidationError = validateForeignRate();
      if (fxValidationError) {
        setMoreOptionsOpen(true);
        setError(fxValidationError);
        return null;
      }
    }

    const tags = parseTagsText(tagsText);

    const compiledMeta = compileMetadataDraft(metadataPairs);
    if (compiledMeta.error) {
      setMoreOptionsOpen(true);
      setError(compiledMeta.error);
      return null;
    }
    const metadata: Record<string, string> | undefined = compiledMeta.hasEntries
      ? compiledMeta.metadata
      : undefined;

    const targetGroupId = group.id;
    const fxPayload =
      isForeign && hasManualRate ? { fx_rate: manualRate.trim(), fx_rate_date: expenseDate } : {};

    if (isForeign && !itemized && splitDraft.includeItems) {
      setMoreOptionsOpen(true);
      setError(
        `Clear line items before using a foreign currency (line items are only supported in ${groupCurrency}).`,
      );
      return null;
    }

    if (!overrideSplit) {
      let storedItemsPayload:
        | {
            items: NonNullable<ReturnType<typeof compileStoredItems>['items']>;
            tax_minor: number;
            tip_minor: number;
          }
        | undefined;
      if (splitDraft.includeItems && !isForeign) {
        const stored = compileStoredItems(splitDraft, groupCurrency);
        if (stored.error || !stored.items) {
          setMoreOptionsOpen(true);
          setError(stored.error ?? 'Invalid line items.');
          return null;
        }
        if (stored.itemsTotalMinor !== canonicalAmountMinor) {
          setMoreOptionsOpen(true);
          setError(
            `Line items + tax + tip (${formatMinor(stored.itemsTotalMinor ?? 0, groupCurrency)}) must equal expense total (${formatMinor(canonicalAmountMinor ?? 0, groupCurrency)}).`,
          );
          return null;
        }
        storedItemsPayload = {
          items: stored.items,
          tax_minor: stored.taxMinor ?? 0,
          tip_minor: stored.tipMinor ?? 0,
        };
      }
      return {
        targetGroupId,
        body: {
          payee: trimmedPayee || undefined,
          description: desc || undefined,
          expense_date: expenseDate,
          icon: icon.trim() || undefined,
          category: category || undefined,
          tags,
          metadata,
          amount_minor: rawAmountMinor!,
          currency,
          ...fxPayload,
          paid_by_user_id: paidBy,
          ...(storedItemsPayload ?? {}),
          comment: comment.trim() || undefined,
          repeat_monthly: !isForeign && repeatMonthly ? true : undefined,
          recurring_frequency: !isForeign && repeatMonthly ? repeatFrequency : undefined,
        },
      };
    }

    const compiled = compileSplitDraft(
      splitDraft,
      group.members,
      itemized ? null : splitAmountMinor,
      splitCurrency,
      paidBy,
    );
    if (compiled.error || !compiled.payload) {
      setMoreOptionsOpen(true);
      setError(compiled.error ?? 'Invalid split configuration.');
      return null;
    }

    return {
      targetGroupId,
      body: {
        payee: trimmedPayee || undefined,
        description: desc || undefined,
        expense_date: expenseDate,
        icon: icon.trim() || undefined,
        category: category || undefined,
        tags,
        metadata,
        amount_minor: isForeign ? rawAmountMinor! : compiled.payload.amount_minor,
        currency,
        ...fxPayload,
        paid_by_user_id: paidBy,
        split_mode: compiled.payload.split_mode,
        participants: compiled.payload.participants,
        percents: compiled.payload.percents,
        exact_minor: compiled.payload.exact_minor,
        shares: compiled.payload.shares,
        items: compiled.payload.items,
        tax_minor: compiled.payload.tax_minor,
        tip_minor: compiled.payload.tip_minor,
        comment: comment.trim() || undefined,
        repeat_monthly: !itemized && !isForeign && repeatMonthly ? true : undefined,
        recurring_frequency: !itemized && !isForeign && repeatMonthly ? repeatFrequency : undefined,
      },
    };
  };

  const handleSaveLocalDraft = () => {
    if (submittingRef.current || replacingRef.current || !onSaveLocalDraft) {
      return;
    }
    const compiled = compileExpensePayload(true);
    if (!compiled) {
      return;
    }
    saveLocalDraftRecord(compiled.targetGroupId, compiled.body, isForeign && !hasManualRate);
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (submittingRef.current || replacingRef.current) {
      return;
    }
    const compiled = compileExpensePayload(false);
    if (!compiled) {
      return;
    }
    await submitOrQueueExpense(compiled.targetGroupId, compiled.body, isForeignPendingFx);
  };

  return { handleSubmit, handleSaveLocalDraft };
}
