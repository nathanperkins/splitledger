import type { Dispatch, MutableRefObject, SetStateAction } from 'react';
import {
  api,
  type DuplicateMatchDTO,
  type EditPreviewResponse,
  type ExpenseEditFields,
  type GroupDetailDTO,
  type ReceiptAttachmentDTO,
  type ScanReceiptResponse,
} from '../../api/client';
import {
  applyAttachOnlyPatchGuard,
  buildReceiptSplitPayload,
} from '../../lib/receiptSplit';
import type { ReplacePreviewValues } from '../expenses/DuplicateWarningBanner';
import {
  compileMetadataDraft,
  type MetadataPairRow,
} from '../expenses/MetadataPairsEditor';
import type { SplitDraftState } from '../expenses/SplitEditor';
import { parseTagsText } from '../expenses/TagsAutocompleteInput';
import type {
  ReceiptValidationResult,
  ReplaceState,
} from './scanReceiptHelpers';

export interface ReceiptSubmitContext {
  scan: ScanReceiptResponse | null;
  group: GroupDetailDTO;
  groupSwitching: boolean;
  payee: string;
  description: string;
  expenseDate: string;
  icon: string;
  category: string;
  tagsText: string;
  metadataPairs: MetadataPairRow[];
  paidBy: string;
  splitDraft: SplitDraftState;
  scanAttachments: ReceiptAttachmentDTO[];
  validation: ReceiptValidationResult;
  isQueueActive: boolean;
  replacingId: string | null;
  replaceReceiptPhoto: boolean;
  replaceState: ReplaceState | null;
  activeGroupIdRef: MutableRefObject<string>;
  switchSeqRef: MutableRefObject<number>;
  replaceAbortRef: MutableRefObject<AbortController | null>;
  payeeInputRef: MutableRefObject<HTMLInputElement | null>;
  scanningRef: MutableRefObject<boolean>;
  savingRef: MutableRefObject<boolean>;
  replacingRef: MutableRefObject<boolean>;
  confirmDuplicatesBeforeSubmit: () => Promise<boolean>;
  setSaving: Dispatch<SetStateAction<boolean>>;
  setSubmitError: Dispatch<SetStateAction<string>>;
  setReplacingId: Dispatch<SetStateAction<string | null>>;
  setReplaceReceiptPhoto: Dispatch<SetStateAction<boolean>>;
  setReplaceState: Dispatch<SetStateAction<ReplaceState | null>>;
  advanceQueue: (action: 'saved' | 'skipped') => void;
  onDirtyChange: (dirty: boolean) => void;
  onSavingChange: (saving: boolean) => void;
  onCreated: (opts?: { keepOpen?: boolean }) => void;
}

function buildSplitPayloadFromValidation(validation: ReceiptValidationResult) {
  return buildReceiptSplitPayload({
    isItemizedMode: validation.isItemizedMode,
    allocationGrandTotalMinor: validation.allocation?.grandTotalMinor ?? null,
    compiledNonItemizedPayload: validation.compiledNonItemized?.payload,
    parsedItems: validation.parsedItems,
    parsedAmountMinor: validation.parsedAmountMinor,
    parsedTaxMinor: validation.parsedTaxMinor,
    parsedTipMinor: validation.parsedTipMinor,
  });
}

export async function saveScannedExpense(ctx: ReceiptSubmitContext): Promise<void> {
  const { scan } = ctx;
  if (
    !scan ||
    ctx.scanningRef.current ||
    ctx.savingRef.current ||
    ctx.replacingRef.current ||
    ctx.groupSwitching
  ) {
    return;
  }
  const trimmedPayee = ctx.payee.trim();
  const desc = ctx.description.trim();
  if (!trimmedPayee && !desc) {
    ctx.setSubmitError('Enter a payee, a description, or both.');
    ctx.payeeInputRef.current?.focus();
    return;
  }
  if (!ctx.expenseDate.trim()) {
    ctx.setSubmitError('Please choose a valid receipt date.');
    return;
  }
  const splitPayload = buildSplitPayloadFromValidation(ctx.validation);
  if (ctx.validation.validationError || !splitPayload) {
    ctx.setSubmitError(
      ctx.validation.validationError || 'Please fix invalid fields before saving.',
    );
    return;
  }

  const tags = parseTagsText(ctx.tagsText);
  const compiledMeta = compileMetadataDraft(ctx.metadataPairs);
  if (compiledMeta.error) {
    ctx.setSubmitError(compiledMeta.error);
    return;
  }

  const targetGroupId = ctx.group.id;
  const seq = ++ctx.switchSeqRef.current;
  ctx.savingRef.current = true;
  ctx.setSaving(true);
  ctx.setSubmitError('');
  try {
    const proceed = await ctx.confirmDuplicatesBeforeSubmit();
    if (
      ctx.activeGroupIdRef.current !== targetGroupId ||
      ctx.switchSeqRef.current !== seq
    ) {
      return;
    }
    if (!proceed) {
      return;
    }
    await api.createExpense(targetGroupId, {
      payee: trimmedPayee || undefined,
      description: desc || undefined,
      expense_date: ctx.expenseDate,
      icon: ctx.icon.trim() || undefined,
      category: ctx.category || undefined,
      tags,
      metadata: compiledMeta.hasEntries ? compiledMeta.metadata : undefined,
      paid_by_user_id: ctx.paidBy,
      receipt_uri: scan.receipt_uri,
      receipt_uris: ctx.scanAttachments.map((a) => a.receipt_uri),
      ...splitPayload,
    });
    if (
      ctx.activeGroupIdRef.current !== targetGroupId ||
      ctx.switchSeqRef.current !== seq
    ) {
      return;
    }
    if (ctx.isQueueActive) {
      ctx.savingRef.current = false;
      ctx.setSaving(false);
      ctx.advanceQueue('saved');
    } else {
      ctx.onDirtyChange(false);
      ctx.onCreated();
    }
  } catch (err) {
    if (
      ctx.activeGroupIdRef.current === targetGroupId &&
      ctx.switchSeqRef.current === seq
    ) {
      ctx.setSubmitError(
        err instanceof Error ? err.message : 'Failed to save receipt expense.',
      );
    }
  } finally {
    if (
      ctx.activeGroupIdRef.current === targetGroupId &&
      ctx.switchSeqRef.current === seq
    ) {
      ctx.savingRef.current = false;
      ctx.setSaving(false);
    }
  }
}

export async function requestReplaceExpense(
  ctx: ReceiptSubmitContext,
  match: DuplicateMatchDTO,
): Promise<void> {
  const { scan } = ctx;
  if (!scan || ctx.scanningRef.current || ctx.savingRef.current || ctx.replacingId !== null) {
    return;
  }
  const trimmedPayee = ctx.payee.trim();
  const desc = ctx.description.trim();
  if (!trimmedPayee && !desc) {
    ctx.setSubmitError('Enter a payee, a description, or both.');
    ctx.payeeInputRef.current?.focus();
    return;
  }
  if (!ctx.expenseDate.trim()) {
    ctx.setSubmitError('Please choose a valid receipt date.');
    return;
  }
  const splitPayload = buildSplitPayloadFromValidation(ctx.validation);
  if (
    ctx.validation.validationError ||
    !splitPayload ||
    ctx.validation.effectiveTotalMinor === null
  ) {
    ctx.setSubmitError(
      ctx.validation.validationError || 'Please fix invalid fields before replacing.',
    );
    return;
  }

  const tags = parseTagsText(ctx.tagsText);
  const compiledMeta = compileMetadataDraft(ctx.metadataPairs);
  if (compiledMeta.error) {
    ctx.setSubmitError(compiledMeta.error);
    return;
  }
  const targetGroupId = ctx.group.id;
  const seq = ++ctx.switchSeqRef.current;

  ctx.replaceAbortRef.current?.abort();
  const controller = new AbortController();
  ctx.replaceAbortRef.current = controller;
  ctx.replacingRef.current = true;
  ctx.setReplacingId(match.expense_id);
  ctx.setSubmitError('');
  ctx.setReplaceReceiptPhoto(false);
  try {
    const existing = await api.getExpense(targetGroupId, match.expense_id, controller.signal);
    if (
      controller.signal.aborted ||
      ctx.activeGroupIdRef.current !== targetGroupId ||
      ctx.switchSeqRef.current !== seq
    ) {
      return;
    }

    const patchBody: ExpenseEditFields = {
      expense_date: ctx.expenseDate,
      paid_by_user_id: ctx.paidBy,
      ...splitPayload,
    };
    applyAttachOnlyPatchGuard(patchBody, {
      isItemizedMode: ctx.validation.isItemizedMode,
      parserMode: scan.parser_mode,
      parsedItemsCount: ctx.validation.parsedItems.length,
      parsedTaxMinor: ctx.validation.parsedTaxMinor,
      parsedTipMinor: ctx.validation.parsedTipMinor,
    });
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
    if (ctx.category) {
      patchBody.category = ctx.category;
    }
    if (tags.length > 0) {
      patchBody.tags = tags;
    }
    if (compiledMeta.hasEntries && compiledMeta.metadata) {
      patchBody.metadata = { ...(existing.metadata ?? {}), ...compiledMeta.metadata };
    }
    // Attach newly scanned receipt photo automatically only when the existing expense has none;
    // if an existing photo is present, preserve it unless the user explicitly checks the toggle.
    if (!existing.receipt_uri) {
      patchBody.receipt_uri = scan.receipt_uri;
      patchBody.receipt_uris = ctx.scanAttachments.map((a) => a.receipt_uri);
    }

    const paidByName =
      ctx.group.members.find((m) => m.id === ctx.paidBy)?.name ?? match.paid_by_name;
    const incoming: ReplacePreviewValues = {
      payee: patchBody.payee ?? existing.payee,
      description: patchBody.description ?? existing.description,
      expenseDate: ctx.expenseDate,
      amountMinor: ctx.validation.effectiveTotalMinor,
      paidByName,
      categoryLabel: ctx.category || `${existing.category || 'Other'} (preserved)`,
      splitLabel: ctx.splitDraft.mode,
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
      if (controller.signal.aborted || ctx.switchSeqRef.current !== seq) {
        return;
      }
      previewError =
        err instanceof Error
          ? err.message
          : 'Cannot preview replacing this expense.';
    }
    if (
      controller.signal.aborted ||
      ctx.activeGroupIdRef.current !== targetGroupId ||
      ctx.switchSeqRef.current !== seq
    ) {
      return;
    }
    ctx.setReplaceState({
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
      ctx.activeGroupIdRef.current === targetGroupId &&
      ctx.switchSeqRef.current === seq
    ) {
      ctx.setSubmitError(
        err instanceof Error
          ? err.message
          : 'Could not load existing expense details.',
      );
    }
  } finally {
    if (ctx.replaceAbortRef.current === controller) {
      ctx.replaceAbortRef.current = null;
    }
    if (ctx.activeGroupIdRef.current === targetGroupId && ctx.switchSeqRef.current === seq) {
      ctx.replacingRef.current = false;
      ctx.setReplacingId(null);
    }
  }
}

export async function confirmReplaceExpense(ctx: ReceiptSubmitContext): Promise<void> {
  const { replaceState, scan } = ctx;
  if (!replaceState || !scan || ctx.savingRef.current) {
    return;
  }
  const targetGroupId = ctx.group.id;
  const seq = ++ctx.switchSeqRef.current;
  ctx.savingRef.current = true;
  ctx.setSaving(true);
  ctx.setReplaceState((prev) => (prev ? { ...prev, submitError: '' } : prev));
  try {
    const payload: ExpenseEditFields = { ...replaceState.patchBody };
    if (!replaceState.existing.receipt_uri || ctx.replaceReceiptPhoto) {
      payload.receipt_uri = scan.receipt_uri;
      payload.receipt_uris = ctx.scanAttachments.map((a) => a.receipt_uri);
    } else {
      delete payload.receipt_uri;
      delete payload.receipt_uris;
    }
    await api.updateExpense(targetGroupId, replaceState.existing.id, payload);
    if (ctx.activeGroupIdRef.current !== targetGroupId || ctx.switchSeqRef.current !== seq) {
      return;
    }
    if (ctx.isQueueActive) {
      ctx.savingRef.current = false;
      ctx.setSaving(false);
      ctx.advanceQueue('saved');
    } else {
      ctx.onDirtyChange(false);
      ctx.onSavingChange(false);
      ctx.onCreated();
    }
  } catch (err) {
    if (ctx.activeGroupIdRef.current === targetGroupId && ctx.switchSeqRef.current === seq) {
      ctx.setReplaceState((prev) =>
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
    if (ctx.activeGroupIdRef.current === targetGroupId && ctx.switchSeqRef.current === seq) {
      ctx.savingRef.current = false;
      ctx.setSaving(false);
    }
  }
}
