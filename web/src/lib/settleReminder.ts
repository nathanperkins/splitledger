import type { GroupDetailDTO, LedgerResponse } from '../api/client.ts';
import type { TransferSuggestionDTO } from '../api/types.ts';
import { formatMinor, normalizeCurrency, type SupportedCurrency } from './money.ts';
import { buildShareUrl } from './share.ts';

export interface RemindableTransfer {
  fromUserId: string;
  fromName: string;
  toUserId: string;
  toName: string;
  amountMinor: number;
  currency: SupportedCurrency;
  isStub: boolean;
}

/**
 * Returns simplified transfers where someone owes the current user a positive balance.
 */
export function getRemindableTransfers(
  group: Pick<GroupDetailDTO, 'currency' | 'members'>,
  ledger: Pick<LedgerResponse, 'currency' | 'simplified_transfers'>,
  currentUserId: string,
): RemindableTransfer[] {
  const currency = normalizeCurrency(ledger.currency?.trim() || group.currency);
  const memberById = new Map(group.members.map((m) => [m.id, m]));
  return ledger.simplified_transfers
    .filter((tr) => tr.to_user_id === currentUserId && tr.amount_minor > 0)
    .map((tr) => ({
      fromUserId: tr.from_user_id,
      fromName: tr.from_name,
      toUserId: tr.to_user_id,
      toName: tr.to_name,
      amountMinor: tr.amount_minor,
      currency,
      isStub: Boolean(memberById.get(tr.from_user_id)?.is_stub),
    }));
}

/**
 * Extracts the first whitespace-delimited token of a display name, falling back to "there".
 */
export function extractFirstName(name: string): string {
  const trimmed = name.trim();
  if (!trimmed) {
    return 'there';
  }
  const first = trimmed.split(/\s+/)[0];
  return first || 'there';
}

/**
 * Builds the canonical deep link that opens the group ledger and triggers Settle Up.
 */
export function buildSettleReminderUrl(groupId: string, toUserId: string, origin?: string): string {
  const trimmedTo = toUserId.trim();
  return buildShareUrl(
    {
      kind: 'tab',
      groupId,
      tab: 'ledger',
      ledgerAction: 'settle',
      ...(trimmedTo ? { settleTo: trimmedTo } : {}),
    },
    origin,
  );
}

/**
 * Formats a concise, method-agnostic reminder message (no Venmo handles included).
 */
export function buildSettleReminderMessage({
  debtorName,
  amountMinor,
  currency,
  groupName,
  settleUrl,
}: {
  debtorName: string;
  amountMinor: number;
  currency: string;
  groupName: string;
  settleUrl: string;
}): string {
  const firstName = extractFirstName(debtorName);
  const amount = formatMinor(amountMinor, currency);
  const resolvedGroup = groupName.trim() || 'our group';
  return `Hey ${firstName}! Friendly reminder to settle up ${amount} for ${resolvedGroup} on SplitLedger: ${settleUrl}`;
}

/**
 * Selects the default transfer in SettleUpDialog, honoring an optional preferred creditor
 * deep-link target before falling back to the standard priority order.
 */
export function resolveSettleUpDefaultTransfer(
  ledger: Pick<LedgerResponse, 'simplified_transfers'>,
  currentUserId: string,
  preferredToUserId?: string | null,
): TransferSuggestionDTO | undefined {
  const transfers = ledger.simplified_transfers;
  const preferred = preferredToUserId?.trim();
  if (preferred) {
    const exactMatch =
      preferred === currentUserId
        ? transfers.find((t) => t.to_user_id === currentUserId && t.amount_minor > 0)
        : transfers.find(
            (t) =>
              t.from_user_id === currentUserId && t.to_user_id === preferred && t.amount_minor > 0,
          );
    if (exactMatch) {
      return exactMatch;
    }
  }
  return (
    transfers.find((t) => t.from_user_id === currentUserId) ??
    transfers.find((t) => t.to_user_id === currentUserId) ??
    transfers[0]
  );
}
