import { useCallback, useEffect, useRef, useState } from 'react';
import {
  api,
  type DuplicateMatchDTO,
  type EditPreviewResponse,
  type ExpenseDetailDTO,
} from '../../api/client';
import { formatDateWithYear, formatShortDate } from '../../lib/dates';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import { formatMinor, formatSignedMinor } from '../../lib/money';

interface UseDuplicateCheckOptions {
  groupId: string;
  payee?: string;
  description: string;
  expenseDate: string;
  amountMinor: number | null;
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
  amountMinor,
  excludeExpenseId,
  enabled = true,
}: UseDuplicateCheckOptions) {
  const normPayee = payee.trim();
  const normDesc = description.trim();
  const normDate = expenseDate.trim();
  const validAmount =
    amountMinor !== null && Number.isFinite(amountMinor) && amountMinor > 0;
  const canCheck =
    enabled &&
    (normPayee.length >= 1 || normDesc.length >= 1) &&
    ISO_DATE_RE.test(normDate) &&
    validAmount;

  const tupleKey = canCheck
    ? `${groupId}\0${normPayee}\0${normDesc}\0${normDate}\0${amountMinor}\0${excludeExpenseId ?? ''}`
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
            amount_minor: amountMinor!,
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
  }, [canCheck, tupleKey, groupId, normPayee, normDesc, normDate, amountMinor, excludeExpenseId]);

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
          amount_minor: amountMinor!,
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
    amountMinor,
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
  onReplace?: (match: DuplicateMatchDTO) => void;
  replacingId?: string | null;
  disabled?: boolean;
  currency?: string;
}

export function DuplicateWarningBanner({
  matches,
  confirmLabel,
  blockedOnSubmit,
  onReplace,
  replacingId = null,
  disabled = false,
  currency = 'USD',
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
        {matches.map((m) => {
          const title = formatExpenseTitle(m.payee, m.description);
          return (
            <li key={m.expense_id} className="dup-warning-item">
              <div className="dup-warning-main">
                <strong>{title}</strong>
                <span className="dup-warning-meta">
                  {formatDateWithYear(m.expense_date)} · Paid by {m.paid_by_name}
                </span>
              </div>
              <div className="dup-warning-side">
                <div className="dup-warning-main">
                  <strong className="mono tabular">{formatMinor(m.amount_minor, currency)}</strong>
                  <span className="dup-warning-meta">{m.reason_label}</span>
                </div>
                {onReplace && (
                  <button
                    type="button"
                    className="btn btn-sm btn-secondary"
                    aria-label={`Replace ${title}`}
                    disabled={disabled || replacingId !== null}
                    onClick={() => onReplace(m)}
                  >
                    {replacingId === m.expense_id ? 'Loading…' : 'Replace'}
                  </button>
                )}
              </div>
            </li>
          );
        })}
      </ul>
      <p className="dup-warning-hint">
        {onReplace
          ? blockedOnSubmit
            ? `Submission paused — review the match above, replace it in place, or click "${confirmLabel}" to save it separately.`
            : `Review the match above, replace it in place, or click "${confirmLabel}" to add it as a separate expense.`
          : blockedOnSubmit
            ? `Submission paused — review the match above, then click "${confirmLabel}" to save it anyway.`
            : `Review the match above before saving, or click "${confirmLabel}" to add it as a separate expense.`}
      </p>
    </div>
  );
}

export interface ReplacePreviewValues {
  payee: string;
  description: string;
  expenseDate: string;
  amountMinor: number;
  paidByName: string;
  categoryLabel: string;
  splitLabel: string;
  preservesMetadata: boolean;
}

interface ReplaceExpenseConfirmPanelProps {
  existing: ExpenseDetailDTO;
  incoming: ReplacePreviewValues;
  preview: EditPreviewResponse | null;
  previewError: string;
  submitError: string;
  submitting: boolean;
  onBack: () => void;
  onConfirm: () => void;
  /** Receipt scan replacement control (only passed by ScanReceiptDialog). */
  receiptOption?:
    | { kind: 'attach_new' }
    | { kind: 'keep_existing'; replace: boolean; onToggle: (next: boolean) => void };
  draftCommentSkipped?: boolean;
}

export function ReplaceExpenseConfirmPanel({
  existing,
  incoming,
  preview,
  previewError,
  submitError,
  submitting,
  onBack,
  onConfirm,
  receiptOption,
  draftCommentSkipped = false,
}: ReplaceExpenseConfirmPanelProps) {
  const backBtnRef = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    backBtnRef.current?.focus();
  }, []);

  const oldTitle = formatExpenseTitle(existing.payee, existing.description);
  const newTitle = formatExpenseTitle(incoming.payee, incoming.description);
  const activeRefunds = existing.refunds.filter((r) => !r.deleted_at);
  const hasComments = existing.comments.length > 0;
  const hasReactions = existing.reactions.length > 0;
  const hasReceipt = Boolean(existing.receipt_uri);
  const hasMetadata = Boolean(existing.metadata && Object.keys(existing.metadata).length > 0);
  const itemizedWillClear =
    existing.split_mode === 'itemized' && incoming.splitLabel !== 'itemized';

  const preservedParts: string[] = ['history'];
  preservedParts.push(
    hasComments
      ? `${existing.comments.length} ${existing.comments.length === 1 ? 'comment' : 'comments'}`
      : 'comments',
  );
  preservedParts.push(hasReactions ? 'reactions' : 'reactions');
  preservedParts.push(
    activeRefunds.length > 0
      ? `${activeRefunds.length} linked ${activeRefunds.length === 1 ? 'refund' : 'refunds'}`
      : 'linked refunds',
  );
  if (incoming.preservesMetadata) {
    preservedParts.push(hasMetadata ? 'existing metadata' : 'metadata');
  }
  if (hasReceipt && (!receiptOption || (receiptOption.kind === 'keep_existing' && !receiptOption.replace))) {
    preservedParts.push('existing receipt photo');
  }

  const settledPreviews = preview?.previews ?? [];
  const callerAdj = preview?.caller_preview;
  const anySettledAdj = settledPreviews.find((p) => p.creates_or_updates_adjustment);
  const activeAdj = callerAdj?.creates_or_updates_adjustment ? callerAdj : anySettledAdj;
  const removesAdj =
    !activeAdj &&
    (Boolean(callerAdj?.removes_existing_adjustment) ||
      settledPreviews.some((p) => p.removes_existing_adjustment));

  return (
    <div className="form-stack replace-confirm-panel">
      <div className="replace-confirm-header">
        <strong>Replace existing expense?</strong>
        <p className="hint" style={{ margin: 0 }}>
          Updates <strong>{oldTitle}</strong> in place instead of creating a duplicate.
        </p>
      </div>

      {submitError && (
        <div className="alert alert-danger" role="alert">
          {submitError}
        </div>
      )}

      {previewError && (
        <div className="alert alert-danger" role="alert">
          {previewError}
        </div>
      )}

      <div className="replace-diff-grid" aria-label="Changes summary">
        <div className="replace-diff-row">
          <span className="replace-diff-label">Title</span>
          <span className="replace-diff-values">
            <span className="muted">{oldTitle}</span>
            <span aria-hidden="true"> → </span>
            <strong>{newTitle}</strong>
          </span>
        </div>
        <div className="replace-diff-row">
          <span className="replace-diff-label">Date</span>
          <span className="replace-diff-values tabular">
            <span className="muted">{formatDateWithYear(existing.expense_date)}</span>
            <span aria-hidden="true"> → </span>
            <strong>{formatDateWithYear(incoming.expenseDate)}</strong>
          </span>
        </div>
        <div className="replace-diff-row">
          <span className="replace-diff-label">Amount</span>
          <span className="replace-diff-values tabular mono">
            <span className="muted">{formatMinor(existing.amount_minor, existing.currency)}</span>
            <span aria-hidden="true"> → </span>
            <strong>{formatMinor(incoming.amountMinor, existing.currency)}</strong>
          </span>
        </div>
        <div className="replace-diff-row">
          <span className="replace-diff-label">Paid by</span>
          <span className="replace-diff-values">
            <span className="muted">{existing.paid_by_name}</span>
            <span aria-hidden="true"> → </span>
            <strong>{incoming.paidByName}</strong>
          </span>
        </div>
        <div className="replace-diff-row">
          <span className="replace-diff-label">Category</span>
          <span className="replace-diff-values">
            <span className="muted">{existing.category || 'Other'}</span>
            <span aria-hidden="true"> → </span>
            <strong>{incoming.categoryLabel}</strong>
          </span>
        </div>
        <div className="replace-diff-row">
          <span className="replace-diff-label">Split</span>
          <span className="replace-diff-values">
            <span className="muted">{existing.split_mode}</span>
            <span aria-hidden="true"> → </span>
            <strong>{incoming.splitLabel}</strong>
          </span>
        </div>
      </div>

      {preview && !previewError && (
        <div
          className={`preview-box ${
            activeAdj
              ? 'preview-box-warn'
              : removesAdj
                ? 'preview-box-ok'
                : ''
          }`}
        >
          {activeAdj ? (
            <>
              <strong>
                Post-settlement impact ({activeAdj.baseline_checkpoint_label} ·{' '}
                {formatShortDate(activeAdj.baseline_settled_date)} stays locked):
              </strong>
              <span className="tabular">
                Already settled{' '}
                <strong>{formatMinor(activeAdj.already_settled_total_minor, existing.currency)}</strong> → Updated to{' '}
                <strong>{formatMinor(activeAdj.updated_total_minor, existing.currency)}</strong> → Will settle next{' '}
                <strong
                  className={
                    activeAdj.will_settle_next_delta_minor >= 0 ? 'tone-pos' : 'tone-neg'
                  }
                >
                  {formatSignedMinor(activeAdj.will_settle_next_delta_minor, existing.currency)}
                </strong>
              </span>
            </>
          ) : removesAdj ? (
            <strong className="tone-pos">
              Matches settled baseline — replacing will remove the open Adjustment card.
            </strong>
          ) : (
            <span className="muted">
              Unsettled expense — updates directly in place above your settlement line.
            </span>
          )}
          <span className="muted tabular">
            New shares:{' '}
            {preview.updated_splits
              .map((s) => `${s.user_name} ${formatMinor(s.owed_minor, existing.currency)}`)
              .join(' · ')}
          </span>
        </div>
      )}

      {itemizedWillClear && (
        <div className="alert alert-warn" role="status">
          <strong>Itemized split:</strong> This expense currently has{' '}
          {existing.items.length} line {existing.items.length === 1 ? 'item' : 'items'}.
          Replacing with a non-itemized split will clear those line items (unless blocked by active item refunds).
        </div>
      )}

      <div className="import-info-note">
        <strong>Preserved:</strong> {preservedParts.join(', ')}.
        {draftCommentSkipped ? ' Your draft initial comment will not be posted on replace.' : ''}
        {receiptOption?.kind === 'attach_new'
          ? ' Your scanned receipt photo will be attached to this expense.'
          : ''}
      </div>

      {receiptOption?.kind === 'keep_existing' && (
        <label className="checkbox-pill">
          <input
            type="checkbox"
            checked={receiptOption.replace}
            disabled={submitting}
            onChange={(e) => receiptOption.onToggle(e.target.checked)}
          />
          <span>Replace existing receipt photo with this scan</span>
        </label>
      )}

      <div className="form-actions">
        <button
          ref={backBtnRef}
          type="button"
          className="btn"
          disabled={submitting}
          onClick={onBack}
        >
          Back
        </button>
        <button
          type="button"
          className="btn btn-primary"
          disabled={submitting || Boolean(previewError) || !preview}
          onClick={onConfirm}
        >
          {submitting ? 'Replacing…' : 'Confirm Replace'}
        </button>
      </div>
    </div>
  );
}
