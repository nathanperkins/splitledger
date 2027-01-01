import { useCallback, useRef, useState, type MutableRefObject } from 'react';
import {
  api,
  ApiError,
  type ActivityLogDTO,
  type LedgerResponse,
  type RecurringRuleDTO,
} from '../../api/client';
import { formatDateWithYear } from '../../lib/dates';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import type { ResumeRecurringPayload } from '../recurring/ResumeRecurringDialog';
import { extractRefundIdFromAudit, type ActiveTab } from './shellHelpers';

interface UseGroupActionsParams {
  activeGroupId: string | null;
  activeGroupIdRef: MutableRefObject<string | null>;
  switchSeqRef: MutableRefObject<number>;
  tabRef: MutableRefObject<ActiveTab>;
  preserveLedgerErrorRef: MutableRefObject<boolean>;
  preserveRecurringErrorRef: MutableRefObject<boolean>;
  setLedger: React.Dispatch<React.SetStateAction<LedgerResponse | null>>;
  setLedgerError: (msg: string) => void;
  setRecurringError: (msg: string) => void;
  setRecurringStatus: (msg: string) => void;
  bumpMutationRefresh: () => void;
}

export function useGroupActions({
  activeGroupId,
  activeGroupIdRef,
  switchSeqRef,
  tabRef,
  preserveLedgerErrorRef,
  preserveRecurringErrorRef,
  setLedger,
  setLedgerError,
  setRecurringError,
  setRecurringStatus,
  bumpMutationRefresh,
}: UseGroupActionsParams) {
  const [confirmingRefundIds, setConfirmingRefundIds] = useState<Set<string>>(() => new Set());
  const confirmingRefundIdsRef = useRef<Set<string>>(new Set());
  const [busyRecurringIds, setBusyRecurringIds] = useState<Set<string>>(() => new Set());
  const busyRecurringIdsRef = useRef<Set<string>>(new Set());
  const [stopConfirmTarget, setStopConfirmTarget] = useState<{
    rule: RecurringRuleDTO;
    source: 'ledger' | 'recurring';
  } | null>(null);
  const [skipConfirmTarget, setSkipConfirmTarget] = useState<RecurringRuleDTO | null>(null);
  const [skipConfirmError, setSkipConfirmError] = useState('');
  const [resumeTarget, setResumeTarget] = useState<RecurringRuleDTO | null>(null);
  const [resumeError, setResumeError] = useState('');

  const handleToggleFeedReaction = async (
    expenseId: string,
    emoji: string,
    currentlyReacted: boolean,
  ) => {
    if (!activeGroupId) {
      return;
    }
    const targetGroupId = activeGroupId;
    try {
      const res = currentlyReacted
        ? await api.removeReaction(targetGroupId, 'expense', expenseId, emoji)
        : await api.addReaction(targetGroupId, 'expense', expenseId, emoji);
      setLedger((prev) =>
        prev && prev.group_id === targetGroupId
          ? {
              ...prev,
              open_expenses: prev.open_expenses.map((e) =>
                e.id === expenseId ? { ...e, reactions: res.reactions } : e,
              ),
            }
          : prev,
      );
    } catch (err) {
      setLedgerError(err instanceof Error ? err.message : 'Failed to update reaction.');
    }
  };

  const handleConfirmFeedRefund = async (refundId: string) => {
    if (!activeGroupId || confirmingRefundIdsRef.current.has(refundId)) {
      return;
    }
    const targetGroupId = activeGroupId;
    const startSeq = switchSeqRef.current;
    confirmingRefundIdsRef.current.add(refundId);
    setConfirmingRefundIds(new Set(confirmingRefundIdsRef.current));
    setLedgerError('');
    try {
      await api.updateRefund(targetGroupId, refundId, { status: 'confirmed' });
      if (activeGroupIdRef.current !== targetGroupId || switchSeqRef.current !== startSeq) {
        return;
      }
      bumpMutationRefresh();
    } catch (err) {
      if (activeGroupIdRef.current === targetGroupId && switchSeqRef.current === startSeq) {
        setLedgerError(err instanceof Error ? err.message : 'Failed to confirm refund credit.');
      }
    } finally {
      confirmingRefundIdsRef.current.delete(refundId);
      if (activeGroupIdRef.current === targetGroupId && switchSeqRef.current === startSeq) {
        setConfirmingRefundIds(new Set(confirmingRefundIdsRef.current));
      }
    }
  };

  const runRecurringAction = async (
    ruleId: string,
    source: 'ledger' | 'recurring',
    action: (groupId: string) => Promise<void>,
    fallbackMsg: string,
    options?: { onError?: (msg: string) => void },
  ): Promise<boolean> => {
    if (!activeGroupId || busyRecurringIdsRef.current.has(ruleId)) {
      return false;
    }
    const targetGroupId = activeGroupId;
    const startSeq = switchSeqRef.current;
    busyRecurringIdsRef.current.add(ruleId);
    setBusyRecurringIds(new Set(busyRecurringIdsRef.current));
    if (source === 'ledger') {
      preserveLedgerErrorRef.current = false;
      setLedgerError('');
    } else {
      preserveRecurringErrorRef.current = false;
      setRecurringError('');
      setRecurringStatus('');
    }
    try {
      await action(targetGroupId);
      if (activeGroupIdRef.current !== targetGroupId || switchSeqRef.current !== startSeq) {
        return false;
      }
      bumpMutationRefresh();
      return true;
    } catch (err) {
      if (activeGroupIdRef.current === targetGroupId && switchSeqRef.current === startSeq) {
        const msg = err instanceof Error ? err.message : fallbackMsg;
        if (options?.onError) {
          options.onError(msg);
          if (err instanceof ApiError && err.status === 409) {
            const routeToRecurring = source === 'recurring' || tabRef.current === 'recurring';
            if (routeToRecurring) {
              preserveRecurringErrorRef.current = true;
            } else {
              preserveLedgerErrorRef.current = true;
            }
            bumpMutationRefresh();
          }
        } else {
          const routeToRecurring = source === 'recurring' || tabRef.current === 'recurring';
          if (routeToRecurring) {
            setRecurringError(msg);
            if (err instanceof ApiError && err.status === 409) {
              preserveRecurringErrorRef.current = true;
              bumpMutationRefresh();
            }
          } else {
            setLedgerError(msg);
            if (err instanceof ApiError && err.status === 409) {
              preserveLedgerErrorRef.current = true;
              bumpMutationRefresh();
            }
          }
        }
      }
      return false;
    } finally {
      busyRecurringIdsRef.current.delete(ruleId);
      if (activeGroupIdRef.current === targetGroupId && switchSeqRef.current === startSeq) {
        setBusyRecurringIds(new Set(busyRecurringIdsRef.current));
      }
    }
  };

  const handleConfirmRecurring = (rule: RecurringRuleDTO, amountMinor: number): Promise<boolean> =>
    runRecurringAction(
      rule.id,
      'recurring',
      async (gid) => {
        await api.confirmRecurring(gid, rule.id, {
          expected_run_date: rule.next_run_date,
          amount_minor: amountMinor,
        });
      },
      'Failed to confirm recurring bill.',
    );

  const handleSkipRecurring = (rule: RecurringRuleDTO) => {
    setSkipConfirmError('');
    setSkipConfirmTarget(rule);
  };

  const handleConfirmSkipRecurring = async () => {
    if (!skipConfirmTarget || busyRecurringIdsRef.current.has(skipConfirmTarget.id)) {
      return;
    }
    const rule = skipConfirmTarget;
    setSkipConfirmError('');
    const ok = await runRecurringAction(
      rule.id,
      'recurring',
      async (gid) => {
        await api.skipRecurring(gid, rule.id, rule.next_run_date);
      },
      'Failed to skip recurring bill.',
      { onError: setSkipConfirmError },
    );
    if (ok) {
      setSkipConfirmTarget(null);
      setSkipConfirmError('');
      setRecurringStatus(`Skipped occurrence due ${formatDateWithYear(rule.next_run_date)}.`);
    }
  };

  const handleConfirmStopRecurring = () => {
    if (!stopConfirmTarget) {
      return;
    }
    const { rule, source } = stopConfirmTarget;
    setStopConfirmTarget(null);
    void runRecurringAction(
      rule.id,
      source,
      async (gid) => {
        await api.stopRecurring(gid, rule.id);
      },
      'Failed to stop recurring bill.',
    );
  };

  const handleResumeRecurring = (rule: RecurringRuleDTO) => {
    setResumeError('');
    setResumeTarget(rule);
  };

  const handleConfirmResumeRecurring = async (payload: ResumeRecurringPayload) => {
    if (!resumeTarget || busyRecurringIdsRef.current.has(resumeTarget.id)) {
      return;
    }
    const rule = resumeTarget;
    setResumeError('');
    let resumedRule: RecurringRuleDTO | null = null;
    const ok = await runRecurringAction(
      rule.id,
      'recurring',
      async (gid) => {
        const res = await api.resumeRecurring(gid, rule.id, payload);
        resumedRule = res.rule;
      },
      'Failed to resume recurring bill.',
      { onError: setResumeError },
    );
    if (ok) {
      setResumeTarget(null);
      setResumeError('');
      const updated = resumedRule as RecurringRuleDTO | null;
      const nextDate = updated?.next_run_date ?? payload.next_run_date;
      const title = formatExpenseTitle(rule.payee, rule.description);
      setRecurringStatus(`Resumed “${title}” — next due ${formatDateWithYear(nextDate)}.`);
    }
  };

  const handleRestoreActivity = async (activity: ActivityLogDTO) => {
    if (!activeGroupId) {
      return;
    }
    const targetGroupId = activeGroupId;
    const startSeq = switchSeqRef.current;
    if (activity.action === 'refund_deleted') {
      const refundId = extractRefundIdFromAudit(activity);
      if (!refundId) {
        throw new Error('Unable to identify refund to restore.');
      }
      await api.restoreRefund(targetGroupId, refundId);
    } else {
      await api.restoreExpense(targetGroupId, activity.entity_id);
    }
    if (activeGroupIdRef.current !== targetGroupId || switchSeqRef.current !== startSeq) {
      return;
    }
    bumpMutationRefresh();
  };

  const resetGroupActionState = useCallback(() => {
    setStopConfirmTarget(null);
    setSkipConfirmTarget(null);
    setSkipConfirmError('');
    setResumeTarget(null);
    setResumeError('');
    confirmingRefundIdsRef.current.clear();
    setConfirmingRefundIds(new Set());
    busyRecurringIdsRef.current.clear();
    setBusyRecurringIds(new Set());
  }, []);

  return {
    confirmingRefundIds,
    busyRecurringIds,
    stopConfirmTarget,
    setStopConfirmTarget,
    skipConfirmTarget,
    setSkipConfirmTarget,
    skipConfirmError,
    setSkipConfirmError,
    resumeTarget,
    setResumeTarget,
    resumeError,
    setResumeError,
    handleToggleFeedReaction,
    handleConfirmFeedRefund,
    handleConfirmRecurring,
    handleSkipRecurring,
    handleConfirmSkipRecurring,
    handleConfirmStopRecurring,
    handleResumeRecurring,
    handleConfirmResumeRecurring,
    handleRestoreActivity,
    resetGroupActionState,
  };
}
