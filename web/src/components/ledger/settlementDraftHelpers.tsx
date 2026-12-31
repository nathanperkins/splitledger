import type { CreateSettlementInput, GroupDetailDTO, LedgerResponse } from '../../api/client';
import { formatShortDate } from '../../lib/dates';
import { generateLocalDraftId, type LocalSettlementDraft } from '../../lib/localDrafts';
import { formatMinor, type SupportedCurrency } from '../../lib/money';

export function findPairBalanceMinor(
  ledger: LedgerResponse,
  fromUserId: string,
  toUserId: string,
): number | undefined {
  const direct = ledger.simplified_transfers.find(
    (t) => t.from_user_id === fromUserId && t.to_user_id === toUserId,
  );
  if (direct) {
    return direct.amount_minor;
  }
  const reverse = ledger.simplified_transfers.find(
    (t) => t.from_user_id === toUserId && t.to_user_id === fromUserId,
  );
  if (reverse) {
    return -reverse.amount_minor;
  }
  return 0;
}

const METHOD_LABELS: Record<CreateSettlementInput['method'], string> = {
  venmo: 'Venmo',
  zelle: 'Zelle',
  cash: 'Cash',
  bank: 'Bank',
};

export function buildSettlementDraftRecord(params: {
  existingDraft?: LocalSettlementDraft | null;
  group: GroupDetailDTO;
  ledger: LedgerResponse;
  currency: SupportedCurrency;
  payload: CreateSettlementInput;
  fxPending: boolean;
  snapshotSavedAt?: string | null;
}): LocalSettlementDraft {
  const { existingDraft, group, ledger, currency, payload, fxPending, snapshotSavedAt } = params;
  const now = new Date().toISOString();
  const fromUserName =
    group.members.find((m) => m.id === payload.from_user_id)?.name ?? payload.from_user_id;
  const toUserName =
    group.members.find((m) => m.id === payload.to_user_id)?.name ?? payload.to_user_id;
  const baseBalanceMinor = existingDraft
    ? existingDraft.baseBalanceMinor
    : findPairBalanceMinor(ledger, payload.from_user_id, payload.to_user_id);

  return {
    id: existingDraft?.id ?? generateLocalDraftId(),
    kind: 'settlement',
    groupId: group.id,
    createdAt: existingDraft?.createdAt ?? now,
    updatedAt: now,
    currency,
    summaryTitle: `${fromUserName} → ${toUserName}`,
    summaryMeta: `${METHOD_LABELS[payload.method] ?? payload.method} · ${payload.settled_date}${fxPending ? ' · FX pending' : ''}`,
    amountMinor: payload.amount_minor,
    fromUserName,
    toUserName,
    baseBalanceMinor,
    baseSnapshotSavedAt: existingDraft
      ? existingDraft.baseSnapshotSavedAt
      : (snapshotSavedAt ?? null),
    fxPending: fxPending || undefined,
    payload,
  };
}

export function SettlementDraftBanner({
  offline,
  snapshotSavedAt,
  draft,
  liveBalanceMinor,
  groupCurrency,
  onUseLiveBalance,
}: {
  offline: boolean;
  snapshotSavedAt?: string | null;
  draft?: LocalSettlementDraft | null;
  liveBalanceMinor: number | undefined;
  groupCurrency: SupportedCurrency;
  onUseLiveBalance: (amountMinor: number) => void;
}) {
  if (offline) {
    const snapLabel = snapshotSavedAt ? formatShortDate(snapshotSavedAt.slice(0, 10)) : '';
    return (
      <div className="alert alert-warn" role="status">
        Offline mode — balances reflect your last cached snapshot
        {snapLabel ? ` (${snapLabel})` : ''}. Save a settlement draft to review against live
        balances before posting.
      </div>
    );
  }
  if (!draft) {
    return null;
  }
  const hasBase = typeof draft.baseBalanceMinor === 'number';
  const hasLive = typeof liveBalanceMinor === 'number';
  const balanceChanged = hasBase && hasLive && draft.baseBalanceMinor !== liveBalanceMinor;

  if (balanceChanged) {
    return (
      <div className="alert alert-warn stack-xs" role="status">
        <span>
          Balance changed since this draft was saved: was{' '}
          <strong>{formatMinor(Math.abs(draft.baseBalanceMinor!), groupCurrency)}</strong>, live
          suggested transfer is now{' '}
          <strong>{formatMinor(Math.max(0, liveBalanceMinor!), groupCurrency)}</strong>.
        </span>
        {liveBalanceMinor! > 0 && (
          <div>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => onUseLiveBalance(liveBalanceMinor!)}
            >
              Use live balance ({formatMinor(liveBalanceMinor!, groupCurrency)})
            </button>
          </div>
        )}
      </div>
    );
  }

  return (
    <div className="alert alert-ok" role="status">
      Reviewing settlement draft — confirm live balance and method before posting.
    </div>
  );
}
