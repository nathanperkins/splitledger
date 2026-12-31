import {
  type ExpenseDetailDTO,
  type ExpenseEditFields,
  type GroupMemberDTO,
  type ReceiptAttachmentDTO,
} from '../../api/client';
import { formatShortDate } from '../../lib/dates';
import {
  convertMinorWithRate,
  formatMinor,
  isValidPositiveDecimalRate,
  normalizeCurrency,
  parseDecimalToMinor,
  receiptPreviewUrl,
  type SupportedCurrency,
} from '../../lib/money';
import {
  compileMetadataDraft,
  serializeMetadataPairs,
  type MetadataPairRow,
} from './MetadataPairsEditor';
import { compileSplitDraft, serializeSplitDraft, type SplitDraftState } from './SplitEditor';
import { parseTagsText } from './TagsAutocompleteInput';

export interface ExpenseEditFormValues {
  payee: string;
  desc: string;
  date: string;
  currency: SupportedCurrency;
  manualRate: string;
  dollars: string;
  paidBy: string;
  category: string;
  icon: string;
  tags: string;
  metadataPairs: MetadataPairRow[];
  split: SplitDraftState;
}

export function serializeExpenseEditForm(vals: ExpenseEditFormValues): string {
  return JSON.stringify({
    payee: vals.payee,
    desc: vals.desc,
    date: vals.date,
    currency: vals.currency,
    manualRate: vals.manualRate,
    dollars: vals.dollars,
    paidBy: vals.paidBy,
    category: vals.category,
    icon: vals.icon,
    tags: vals.tags,
    metadata: serializeMetadataPairs(vals.metadataPairs),
    split: serializeSplitDraft(vals.split),
  });
}

export function activeSplitsMatch(
  members: GroupMemberDTO[],
  a: Record<string, number>,
  b: Record<string, number>,
): boolean {
  return members.every((m) => (a[m.id] ?? 0) === (b[m.id] ?? 0));
}

export function buildEditPayload(
  payee: string,
  desc: string,
  expDate: string,
  paidBy: string,
  category: string,
  icon: string,
  tagsText: string,
  metadataPairs: MetadataPairRow[],
  draft: SplitDraftState,
  members: GroupMemberDTO[],
  amountDollars: string,
  inputCurrency: SupportedCurrency,
  groupCurrency: SupportedCurrency,
  manualRate: string,
  fetchedRateText: string | null,
  fetchError: string | null,
  originalDetail?: Pick<
    ExpenseDetailDTO,
    | 'amount_minor'
    | 'expense_date'
    | 'original_amount_minor'
    | 'original_currency'
    | 'fx_rate'
    | 'fx_rate_date'
    | 'fx_source'
    | 'items'
  > | null,
  options?: { deferFx?: boolean },
): { body?: ExpenseEditFields; error?: string } {
  const trimmedPayee = payee.trim();
  const trimmedDesc = desc.trim();
  if (!trimmedPayee && !trimmedDesc) {
    return { error: 'Enter a payee, a description, or both.' };
  }
  const compiledMeta = compileMetadataDraft(metadataPairs);
  if (compiledMeta.error) {
    return { error: compiledMeta.error };
  }

  const isForeign = inputCurrency !== groupCurrency;
  if (isForeign && draft.mode === 'itemized') {
    return {
      error: `Itemized mode is only available in the group's primary currency (${groupCurrency}).`,
    };
  }
  if (isForeign && draft.includeItems) {
    return {
      error: `Clear line items before switching to a foreign currency (line items are only supported in ${groupCurrency}).`,
    };
  }

  const rawAmountMinor =
    draft.mode === 'itemized' ? null : parseDecimalToMinor(amountDollars, inputCurrency);

  const trimmedManualRate = manualRate.trim();
  const hasManualRate = trimmedManualRate !== '';

  const origCurrency =
    originalDetail?.original_currency && originalDetail.original_amount_minor != null
      ? normalizeCurrency(originalDetail.original_currency)
      : null;
  const isUnchangedForeignTuple = Boolean(
    isForeign &&
    originalDetail &&
    origCurrency === inputCurrency &&
    rawAmountMinor !== null &&
    rawAmountMinor === originalDetail.original_amount_minor &&
    expDate === originalDetail.expense_date &&
    ((originalDetail.fx_source === 'manual' &&
      trimmedManualRate === (originalDetail.fx_rate ?? '').trim()) ||
      (originalDetail.fx_source !== 'manual' && !hasManualRate)),
  );
  const preserveManualDate = Boolean(
    isForeign &&
    hasManualRate &&
    originalDetail?.fx_source === 'manual' &&
    origCurrency === inputCurrency &&
    trimmedManualRate === (originalDetail.fx_rate ?? '').trim() &&
    expDate === originalDetail.expense_date &&
    originalDetail.fx_rate_date,
  );
  const metadataOnlyForeignEdit = Boolean(
    isUnchangedForeignTuple && !hasManualRate && !fetchedRateText && fetchError,
  );
  const fxDeferred = Boolean(options?.deferFx && isForeign && !hasManualRate);

  let canonicalAmountMinor = rawAmountMinor;
  if (isForeign) {
    if (rawAmountMinor === null || rawAmountMinor <= 0) {
      return { error: `Enter an amount greater than ${formatMinor(0, inputCurrency)}.` };
    }
    if (hasManualRate && !isValidPositiveDecimalRate(manualRate)) {
      return { error: 'Enter a valid positive decimal exchange rate.' };
    }
    if (fxDeferred) {
      canonicalAmountMinor = rawAmountMinor;
    } else if (metadataOnlyForeignEdit && originalDetail) {
      canonicalAmountMinor = originalDetail.amount_minor;
    } else {
      const activeRate = hasManualRate ? trimmedManualRate : fetchedRateText;
      if (!activeRate) {
        return {
          error: fetchError
            ? 'Exchange rate lookup failed — enter a manual rate override to continue.'
            : 'Waiting for exchange rate lookup. Please wait or enter a manual rate override.',
        };
      }
      const converted = convertMinorWithRate(
        rawAmountMinor,
        inputCurrency,
        groupCurrency,
        activeRate,
      );
      if (converted === null || converted <= 0) {
        return {
          error: `Converted amount rounds to ${formatMinor(0, groupCurrency)} and cannot be saved.`,
        };
      }
      canonicalAmountMinor = converted;
    }
  }

  const splitCurrency = fxDeferred ? inputCurrency : groupCurrency;
  const compiled = compileSplitDraft(draft, members, canonicalAmountMinor, splitCurrency, paidBy, {
    hadInitialItems: (originalDetail?.items?.length ?? 0) > 0,
  });
  if (compiled.error || !compiled.payload) {
    return { error: compiled.error ?? 'Invalid split configuration.' };
  }

  const tags = parseTagsText(tagsText);

  return {
    body: {
      payee: trimmedPayee,
      description: trimmedDesc,
      expense_date: expDate,
      paid_by_user_id: paidBy,
      category: category || undefined,
      icon: icon.trim(),
      tags,
      metadata: compiledMeta.metadata ?? {},
      split_mode: compiled.payload.split_mode,
      // Always send currency explicitly when saving financial fields; only omit currency/amount_minor/fx_rate
      // for metadata-only edits on an existing foreign expense while provider FX lookup is unavailable.
      ...(metadataOnlyForeignEdit
        ? {}
        : {
            currency: inputCurrency,
            amount_minor: isForeign ? rawAmountMinor! : compiled.payload.amount_minor,
            ...(isForeign && hasManualRate
              ? {
                  fx_rate: trimmedManualRate,
                  fx_rate_date: preserveManualDate ? originalDetail!.fx_rate_date! : expDate,
                }
              : {}),
          }),
      participants: compiled.payload.participants,
      percents: compiled.payload.percents,
      exact_minor: compiled.payload.exact_minor,
      shares: compiled.payload.shares,
      items: compiled.payload.items,
      tax_minor: compiled.payload.tax_minor,
      tip_minor: compiled.payload.tip_minor,
    },
  };
}

export function isPdfReceiptAtt(att: {
  content_type?: string;
  attachment_id?: string;
  receipt_uri?: string;
}): boolean {
  return (
    att.content_type === 'application/pdf' ||
    (att.attachment_id ?? '').toLowerCase().endsWith('.pdf') ||
    (att.receipt_uri ?? '').toLowerCase().endsWith('.pdf')
  );
}

export function normalizeReceiptAttachments(detail: {
  receipt_uri?: string;
  receipt_attachments?: ReceiptAttachmentDTO[];
}): ReceiptAttachmentDTO[] {
  if (detail.receipt_attachments && detail.receipt_attachments.length > 0) {
    return detail.receipt_attachments;
  }
  const fallbackUrl = receiptPreviewUrl(detail.receipt_uri);
  if (detail.receipt_uri && fallbackUrl) {
    return [
      {
        attachment_id: detail.receipt_uri.split('/').pop() ?? detail.receipt_uri,
        receipt_uri: detail.receipt_uri,
        preview_url: fallbackUrl,
        content_type: detail.receipt_uri.toLowerCase().endsWith('.pdf')
          ? 'application/pdf'
          : 'image/jpeg',
        size_bytes: 0,
      },
    ];
  }
  return [];
}

function formatNameList(names: string[], max = 3): string {
  if (names.length <= max) {
    return names.join(', ');
  }
  return `${names.slice(0, max).join(', ')} +${names.length - max} more`;
}

export function formatExpenseSettlementStatus(detail: ExpenseDetailDTO): string {
  if (detail.latest_snapshot) {
    return ` · Settled in ${detail.latest_snapshot.checkpoint_label} (${formatShortDate(
      detail.latest_snapshot.checkpoint_settled_date,
    )})`;
  }
  const settledNames = detail.settled_participant_names ?? [];
  const openNames = detail.open_participant_names ?? [];
  if (detail.caller_is_participant !== false) {
    if (detail.settlement_status === 'partially_settled' && settledNames.length > 0) {
      return ` · Open for you (settled for ${formatNameList(settledNames, 3)})`;
    }
    return ' · Open (unsettled)';
  }
  if (detail.settlement_status === 'settled') {
    return ' · Settled for all participants';
  }
  if (detail.settlement_status === 'partially_settled') {
    const parts: string[] = [];
    if (settledNames.length > 0) {
      parts.push(`settled: ${formatNameList(settledNames, 3)}`);
    }
    if (openNames.length > 0) {
      parts.push(`open: ${formatNameList(openNames, 3)}`);
    }
    return parts.length > 0 ? ` · Partially settled (${parts.join('; ')})` : ' · Partially settled';
  }
  return ' · Open (unsettled)';
}
