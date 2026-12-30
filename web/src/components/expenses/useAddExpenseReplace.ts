import type { Dispatch, MutableRefObject, RefObject, SetStateAction } from 'react';
import {
  api,
  type DuplicateMatchDTO,
  type EditPreviewResponse,
  type ExpenseDetailDTO,
  type ExpenseEditFields,
  type GroupDetailDTO,
} from '../../api/client';
import {
  formatMinor,
  parseDecimalToMinor,
  type SupportedCurrency,
} from '../../lib/money';
import type { ReplaceState } from './addExpenseHelpers';
import type { ReplacePreviewValues } from './DuplicateWarningBanner';
import { compileMetadataDraft, type MetadataPairRow } from './MetadataPairsEditor';
import {
  compileSplitDraft,
  compileStoredItems,
  type SplitDraftState,
} from './SplitEditor';
import { parseTagsText } from './TagsAutocompleteInput';

export interface UseAddExpenseReplaceParams {
  group: GroupDetailDTO;
  groupCurrency: SupportedCurrency;
  payee: string;
  description: string;
  expenseDate: string;
  icon: string;
  iconTouched: boolean;
  category: string;
  tagsText: string;
  tagsTouched: boolean;
  metadataPairs: MetadataPairRow[];
  amountDollars: string;
  currency: SupportedCurrency;
  manualRate: string;
  paidBy: string;
  overrideSplit: boolean;
  splitDraft: SplitDraftState;
  isForeign: boolean;
  hasManualRate: boolean;
  itemizedTotal: number | null;
  canonicalAmountMinor: number | null;
  replacingId: string | null;
  replaceState: ReplaceState | null;
  validateForeignRate: () => string | null;
  submittingRef: MutableRefObject<boolean>;
  replacingRef: MutableRefObject<boolean>;
  replaceSeqRef: MutableRefObject<number>;
  replaceAbortRef: MutableRefObject<AbortController | null>;
  mountedRef: MutableRefObject<boolean>;
  activeGroupIdRef: MutableRefObject<string>;
  payeeInputRef: RefObject<HTMLInputElement | null>;
  setSubmitting: (submitting: boolean) => void;
  setError: (error: string) => void;
  setMissingNameError: (missing: boolean) => void;
  setMoreOptionsOpen: (open: boolean) => void;
  setReplacingId: (id: string | null) => void;
  setReplaceState: Dispatch<SetStateAction<ReplaceState | null>>;
  onCreated: (created: ExpenseDetailDTO) => void;
}

export function useAddExpenseReplace({
  group,
  groupCurrency,
  payee,
  description,
  expenseDate,
  icon,
  iconTouched,
  category,
  tagsText,
  tagsTouched,
  metadataPairs,
  amountDollars,
  currency,
  manualRate,
  paidBy,
  overrideSplit,
  splitDraft,
  isForeign,
  hasManualRate,
  itemizedTotal,
  canonicalAmountMinor,
  replacingId,
  replaceState,
  validateForeignRate,
  submittingRef,
  replacingRef,
  replaceSeqRef,
  replaceAbortRef,
  mountedRef,
  activeGroupIdRef,
  payeeInputRef,
  setSubmitting,
  setError,
  setMissingNameError,
  setMoreOptionsOpen,
  setReplacingId,
  setReplaceState,
  onCreated,
}: UseAddExpenseReplaceParams) {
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
    const itemized = !isForeign && overrideSplit && splitDraft.mode === 'itemized';
    const rawAmountMinor = itemized ? null : parseDecimalToMinor(amountDollars, currency);
    if (!itemized && (rawAmountMinor === null || rawAmountMinor <= 0)) {
      setError(`Please enter an amount greater than ${formatMinor(0, currency)}.`);
      return;
    }
    const fxValidationError = validateForeignRate();
    if (fxValidationError) {
      setMoreOptionsOpen(true);
      setError(fxValidationError);
      return;
    }

    if (isForeign && !itemized && splitDraft.includeItems) {
      setMoreOptionsOpen(true);
      setError(`Clear line items before using a foreign currency (line items are only supported in ${groupCurrency}).`);
      return;
    }

    let compiledPayload: ReturnType<typeof compileSplitDraft>['payload'] | null = null;
    let storedItemsReplacePayload:
      | { items: NonNullable<ReturnType<typeof compileStoredItems>['items']>; tax_minor: number; tip_minor: number }
      | null = null;
    if (overrideSplit) {
      const compiled = compileSplitDraft(
        splitDraft,
        group.members,
        itemized ? null : canonicalAmountMinor,
        groupCurrency,
        paidBy,
      );
      if (compiled.error || !compiled.payload) {
        setMoreOptionsOpen(true);
        setError(compiled.error ?? 'Invalid split configuration.');
        return;
      }
      compiledPayload = compiled.payload;
    } else if (splitDraft.includeItems && !isForeign) {
      const stored = compileStoredItems(splitDraft, groupCurrency);
      if (stored.error || !stored.items) {
        setMoreOptionsOpen(true);
        setError(stored.error ?? 'Invalid line items.');
        return;
      }
      if (stored.itemsTotalMinor !== canonicalAmountMinor) {
        setMoreOptionsOpen(true);
        setError(
          `Line items + tax + tip (${formatMinor(stored.itemsTotalMinor ?? 0, groupCurrency)}) must equal expense total (${formatMinor(canonicalAmountMinor ?? 0, groupCurrency)}).`,
        );
        return;
      }
      storedItemsReplacePayload = {
        items: stored.items,
        tax_minor: stored.taxMinor ?? 0,
        tip_minor: stored.tipMinor ?? 0,
      };
    }

    const compiledMeta = compileMetadataDraft(metadataPairs);
    if (compiledMeta.error) {
      setMoreOptionsOpen(true);
      setError(compiledMeta.error);
      return;
    }

    const requestAmountMinor = isForeign
      ? rawAmountMinor!
      : compiledPayload?.amount_minor ?? (itemized ? (itemizedTotal ?? 0) : rawAmountMinor!);
    const previewCanonicalAmountMinor =
      compiledPayload?.amount_minor ?? (itemized ? (itemizedTotal ?? 0) : (canonicalAmountMinor ?? 0));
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
        amount_minor: requestAmountMinor,
        currency,
        ...(isForeign && hasManualRate
          ? { fx_rate: manualRate.trim(), fx_rate_date: expenseDate }
          : {}),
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
      if (iconTouched) {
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
        patchBody.exact_minor = compiledPayload.exact_minor;
        patchBody.shares = compiledPayload.shares;
        patchBody.items = compiledPayload.items;
        patchBody.tax_minor = compiledPayload.tax_minor;
        patchBody.tip_minor = compiledPayload.tip_minor;
        splitLabel = compiledPayload.split_mode;
      } else if (
        existing.split_mode === 'itemized' &&
        (existing.amount_minor !== previewCanonicalAmountMinor || storedItemsReplacePayload)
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
      if (!compiledPayload && storedItemsReplacePayload) {
        patchBody.items = storedItemsReplacePayload.items;
        patchBody.tax_minor = storedItemsReplacePayload.tax_minor;
        patchBody.tip_minor = storedItemsReplacePayload.tip_minor;
      } else if (
        !compiledPayload &&
        !storedItemsReplacePayload &&
        existing.items.length > 0 &&
        existing.amount_minor !== previewCanonicalAmountMinor
      ) {
        patchBody.items = [];
        patchBody.tax_minor = 0;
        patchBody.tip_minor = 0;
      }

      const paidByName =
        group.members.find((m) => m.id === paidBy)?.name ?? match.paid_by_name;
      const incoming: ReplacePreviewValues = {
        payee: patchBody.payee ?? existing.payee,
        description: patchBody.description ?? existing.description,
        expenseDate,
        amountMinor: previewCanonicalAmountMinor,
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
      const updated = await api.updateExpense(
        targetGroupId,
        replaceState.existing.id,
        replaceState.patchBody,
      );
      if (!mountedRef.current || activeGroupIdRef.current !== targetGroupId) {
        return;
      }
      onCreated(updated);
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

  const handleCancelReplace = () => {
    replaceSeqRef.current += 1;
    replaceAbortRef.current?.abort();
    replaceAbortRef.current = null;
    replacingRef.current = false;
    setReplacingId(null);
    setReplaceState(null);
  };

  return {
    handleRequestReplace,
    handleConfirmReplace,
    handleCancelReplace,
  };
}
