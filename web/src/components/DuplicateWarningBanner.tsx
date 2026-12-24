import { useCallback, useEffect, useRef, useState } from 'react';
import { api, type DuplicateMatchDTO } from '../api/client';
import { formatDateWithYear } from '../lib/dates';
import { formatExpenseTitle } from '../lib/expenseLabel';
import { formatCents } from '../lib/money';

interface UseDuplicateCheckOptions {
  groupId: string;
  payee?: string;
  description: string;
  expenseDate: string;
  amountCents: number | null;
  excludeExpenseId?: string;
  enabled?: boolean;
}

const ISO_DATE_RE = /^\d{4}-\d{2}-\d{2}$/;

/**
 * Performs live debounced duplicate checking (250ms, AbortController, race-guarded)
 * and provides a confirmBeforeSubmit() guard:
 * - When live results already show matches for the current tuple, the user sees
 *   the amber banner and "Add Anyway" / "Save Anyway", so clicking confirms and saves
 *   immediately on that click.
 * - When the user submits before the debounced check settles and matches are found,
 *   submission pauses once to show the role="alert" banner and switch the button label.
 * - Fails open on transient network failures only while the checked tuple is still active.
 */
export function useDuplicateCheck({
  groupId,
  payee = '',
  description,
  expenseDate,
  amountCents,
  excludeExpenseId,
  enabled = true,
}: UseDuplicateCheckOptions) {
  const normPayee = payee.trim();
  const normDesc = description.trim();
  const normDate = expenseDate.trim();
  const validAmount =
    amountCents !== null && Number.isFinite(amountCents) && amountCents > 0;
  const canCheck =
    enabled &&
    (normPayee.length >= 1 || normDesc.length >= 1) &&
    ISO_DATE_RE.test(normDate) &&
    validAmount;

  const tupleKey = canCheck
    ? `${groupId}\0${normPayee}\0${normDesc}\0${normDate}\0${amountCents}\0${excludeExpenseId ?? ''}`
    : '';

  const [matches, setMatches] = useState<DuplicateMatchDTO[]>([]);
  const [checkedKey, setCheckedKey] = useState('');
  const [blockedKey, setBlockedKey] = useState('');
  const [checking, setChecking] = useState(false);

  const activeKeyRef = useRef(tupleKey);
  activeKeyRef.current = tupleKey;
  const debounceSeqRef = useRef(0);
  const submitAbortRef = useRef<AbortController | null>(null);

  // Abort any in-flight submit check and invalidate pending callbacks on unmount.
  useEffect(() => {
    return () => {
      debounceSeqRef.current += 1;
      submitAbortRef.current?.abort();
      submitAbortRef.current = null;
    };
  }, []);

  // Clear stale warnings and blocked-submit state whenever the checked tuple changes.
  useEffect(() => {
    setBlockedKey('');
    submitAbortRef.current?.abort();
    submitAbortRef.current = null;

    if (!canCheck) {
      debounceSeqRef.current += 1;
      setMatches([]);
      setCheckedKey('');
      setChecking(false);
      return;
    }

    const controller = new AbortController();
    const targetKey = tupleKey;
    const seq = ++debounceSeqRef.current;

    const timer = window.setTimeout(() => {
      setChecking(true);
      api
        .checkDuplicates(
          groupId,
          {
            payee: normPayee || undefined,
            description: normDesc || undefined,
            expense_date: normDate,
            amount_cents: amountCents!,
            exclude_expense_id: excludeExpenseId,
          },
          controller.signal,
        )
        .then((res) => {
          if (
            controller.signal.aborted ||
            debounceSeqRef.current !== seq ||
            activeKeyRef.current !== targetKey
          ) {
            return;
          }
          setMatches(res.matches);
          setCheckedKey(targetKey);
        })
        .catch(() => {
          // Fail open on transient network failures so expense entry stays unblocked.
          if (
            controller.signal.aborted ||
            debounceSeqRef.current !== seq ||
            activeKeyRef.current !== targetKey
          ) {
            return;
          }
          setMatches([]);
          setCheckedKey('');
        })
        .finally(() => {
          if (debounceSeqRef.current === seq) {
            setChecking(false);
          }
        });
    }, 250);

    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [canCheck, tupleKey, groupId, normPayee, normDesc, normDate, amountCents, excludeExpenseId]);

  const activeMatches = canCheck && checkedKey === tupleKey ? matches : [];
  const blockedOnSubmit = canCheck && blockedKey === tupleKey && activeMatches.length > 0;

  /**
   * Returns true if the caller may proceed with creating/saving the expense, or
   * false if submission was paused to display duplicate warnings or aborted due to
   * a concurrent field/group change.
   */
  const confirmBeforeSubmit = useCallback(async (): Promise<boolean> => {
    if (!canCheck) {
      return true;
    }
    // Live warning (or prior submit pause) already displayed for this exact tuple:
    // clicking "Add Anyway" / "Save Anyway" saves directly.
    if (checkedKey === tupleKey) {
      return true;
    }

    submitAbortRef.current?.abort();
    const controller = new AbortController();
    submitAbortRef.current = controller;

    const targetKey = tupleKey;
    const seq = ++debounceSeqRef.current;
    setChecking(true);
    try {
      const res = await api.checkDuplicates(
        groupId,
        {
          payee: normPayee || undefined,
          description: normDesc || undefined,
          expense_date: normDate,
          amount_cents: amountCents!,
          exclude_expense_id: excludeExpenseId,
        },
        controller.signal,
      );
      if (
        controller.signal.aborted ||
        debounceSeqRef.current !== seq ||
        activeKeyRef.current !== targetKey
      ) {
        return false;
      }
      setMatches(res.matches);
      setCheckedKey(targetKey);
      if (res.matches.length > 0) {
        setBlockedKey(targetKey);
        return false;
      }
      return true;
    } catch {
      // Only fail open if the checked tuple is still active and wasn't aborted by a switch.
      return !controller.signal.aborted && activeKeyRef.current === targetKey;
    } finally {
      if (submitAbortRef.current === controller) {
        submitAbortRef.current = null;
      }
      if (debounceSeqRef.current === seq) {
        setChecking(false);
      }
    }
  }, [
    canCheck,
    checkedKey,
    tupleKey,
    groupId,
    normPayee,
    normDesc,
    normDate,
    amountCents,
    excludeExpenseId,
  ]);

  return {
    matches: activeMatches,
    hasMatches: activeMatches.length > 0,
    blockedOnSubmit,
    checking,
    confirmBeforeSubmit,
  };
}

interface DuplicateWarningBannerProps {
  matches: DuplicateMatchDTO[];
  confirmLabel: string;
  blockedOnSubmit: boolean;
}

export function DuplicateWarningBanner({
  matches,
  confirmLabel,
  blockedOnSubmit,
}: DuplicateWarningBannerProps) {
  if (matches.length === 0) {
    return null;
  }

  return (
    <div
      className="alert alert-warn dup-warning-banner"
      role={blockedOnSubmit ? 'alert' : 'status'}
      aria-live={blockedOnSubmit ? 'assertive' : 'polite'}
    >
      <div className="dup-warning-header">
        <strong>
          {matches.length === 1
            ? 'Possible duplicate expense'
            : `${matches.length} possible duplicate expenses`}
        </strong>
      </div>
      <ul className="dup-warning-list">
        {matches.map((m) => (
          <li key={m.expense_id} className="dup-warning-item">
            <div className="dup-warning-main">
              <strong>{formatExpenseTitle(m.payee, m.description)}</strong>
              <span className="dup-warning-meta">
                {formatDateWithYear(m.expense_date)} · Paid by {m.paid_by_name}
              </span>
            </div>
            <div className="dup-warning-main">
              <strong className="mono tabular">{formatCents(m.amount_cents)}</strong>
              <span className="dup-warning-meta">{m.reason_label}</span>
            </div>
          </li>
        ))}
      </ul>
      <p className="dup-warning-hint">
        {blockedOnSubmit
          ? `Submission paused — review the match above, then click "${confirmLabel}" to save it anyway.`
          : `Review the match above before saving, or click "${confirmLabel}" to add it as a separate expense.`}
      </p>
    </div>
  );
}
