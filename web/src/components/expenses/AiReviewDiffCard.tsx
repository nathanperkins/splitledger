import { useEffect, useId, useMemo, useRef, useState } from 'react';
import type {
  AIReviewDuplicateDTO,
  AIReviewExpenseResponse,
  DuplicateMatchDTO,
} from '../../api/client';
import {
  formatAiChangeDiff,
  hasFinancialAiChanges,
  sortAiProposedChanges,
} from '../../lib/aiExpenseReview';
import { formatShortDate } from '../../lib/dates';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import { formatMinor, type SupportedCurrency } from '../../lib/money';

interface AiReviewDiffCardProps {
  mode: 'create' | 'update';
  review: AIReviewExpenseResponse;
  groupCurrency: SupportedCurrency;
  memberNameById?: Record<string, string>;
  isSettledExpense?: boolean;
  alreadyLinkedRecurring?: boolean;
  repeatMonthly?: boolean;
  submitting: boolean;
  error?: string;
  onBack: () => void;
  onReject: () => void;
  onAccept: (acceptedFields: Set<string>, linkRecurringRuleId: string | null) => void;
  onReplaceDuplicate?: (match: DuplicateMatchDTO) => void;
}

function toDuplicateMatch(dup: AIReviewDuplicateDTO): DuplicateMatchDTO {
  return {
    expense_id: dup.expense_id,
    payee: dup.payee,
    description: dup.description,
    expense_date: dup.expense_date,
    amount_minor: dup.amount_minor,
    paid_by_user_id: dup.paid_by_user_id,
    paid_by_name: dup.paid_by_name,
    reason: 'similar_expense',
    reason_label: dup.reason || 'Possible duplicate',
    day_diff: 0,
    overlap_score: 0,
  };
}

export function AiReviewDiffCard({
  mode,
  review,
  groupCurrency,
  memberNameById,
  isSettledExpense = false,
  alreadyLinkedRecurring = false,
  repeatMonthly = false,
  submitting,
  error = '',
  onBack,
  onReject,
  onAccept,
  onReplaceDuplicate,
}: AiReviewDiffCardProps) {
  const headingId = useId();
  const headingRef = useRef<HTMLHeadingElement>(null);

  const sortedChanges = useMemo(
    () => sortAiProposedChanges(review.proposed_changes),
    [review.proposed_changes],
  );
  const showSettledFinancialNote =
    mode === 'update' && isSettledExpense && hasFinancialAiChanges(sortedChanges);

  const recurringMatches = useMemo(
    () => review.matches.filter((m) => m.kind === 'recurring_rule'),
    [review.matches],
  );
  const similarMatches = useMemo(
    () => review.matches.filter((m) => m.kind === 'similar_expense'),
    [review.matches],
  );

  const [selectedFields, setSelectedFields] = useState<Set<string>>(
    () => new Set(sortedChanges.map((c) => c.field)),
  );

  const [selectedRuleId, setSelectedRuleId] = useState<string | null>(() => {
    if (alreadyLinkedRecurring || repeatMonthly) {
      return null;
    }
    return recurringMatches[0]?.target_id ?? null;
  });

  useEffect(() => {
    headingRef.current?.focus();
  }, []);

  const toggleField = (field: string) => {
    setSelectedFields((prev) => {
      const next = new Set(prev);
      if (next.has(field)) {
        next.delete(field);
      } else {
        next.add(field);
      }
      return next;
    });
  };

  const selectAllFields = () => {
    setSelectedFields(new Set(sortedChanges.map((c) => c.field)));
  };

  const clearAllFields = () => {
    setSelectedFields(new Set());
  };

  const selectedCount = selectedFields.size;
  const totalChanges = sortedChanges.length;
  const canLinkRule = !alreadyLinkedRecurring && !repeatMonthly;

  let primaryLabel = 'Save Anyway';
  if (selectedCount === 1 && totalChanges === 1) {
    primaryLabel = 'Accept & Save';
  } else if (selectedCount >= 1) {
    primaryLabel = `Accept ${selectedCount} ${selectedCount === 1 ? 'Change' : 'Changes'} & Save`;
  } else if (canLinkRule && selectedRuleId !== null) {
    primaryLabel = 'Accept & Save';
  }

  return (
    <section className="ai-review-card" aria-labelledby={headingId} data-testid="ai-review-card">
      <div className="ai-review-header">
        <div>
          <h3 id={headingId} ref={headingRef} tabIndex={-1} className="ai-review-title">
            AI Review Before Saving
          </h3>
          {review.summary && <p className="ai-review-summary">{review.summary}</p>}
        </div>
        <span className="ai-review-badge">Pre-save check</span>
      </div>

      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}

      {review.duplicates.length > 0 && (
        <div className="ai-review-section ai-review-section-warn" role="alert">
          <div className="ai-review-section-head">
            <strong className="ai-review-section-title">
              Possible Duplicates ({review.duplicates.length})
            </strong>
          </div>
          <ul className="ai-review-list">
            {review.duplicates.map((dup) => {
              const title = formatExpenseTitle(dup.payee, dup.description) || 'Expense';
              const curr = (dup.currency || groupCurrency) as SupportedCurrency;
              return (
                <li key={dup.expense_id} className="ai-review-item ai-review-dup-item">
                  <div className="ai-review-item-main">
                    <div className="ai-review-item-row">
                      <span className="ai-review-item-title">{title}</span>
                      <span className="ai-review-item-amount tabular">
                        {formatMinor(dup.amount_minor, curr)}
                      </span>
                    </div>
                    <div className="ai-review-item-meta">
                      <span>{formatShortDate(dup.expense_date)}</span>
                      {dup.paid_by_name && <span>Paid by {dup.paid_by_name}</span>}
                      <span className={`ai-review-conf ai-review-conf-${dup.confidence}`}>
                        {dup.confidence} confidence
                      </span>
                    </div>
                    {dup.reason && <p className="ai-review-reason">{dup.reason}</p>}
                  </div>
                  {mode === 'create' && onReplaceDuplicate && (
                    <button
                      type="button"
                      className="btn btn-sm"
                      disabled={submitting}
                      onClick={() => onReplaceDuplicate(toDuplicateMatch(dup))}
                    >
                      Replace
                    </button>
                  )}
                </li>
              );
            })}
          </ul>
        </div>
      )}

      {review.matches.length > 0 && (
        <div className="ai-review-section">
          <div className="ai-review-section-head">
            <strong className="ai-review-section-title">
              Related Matches ({review.matches.length})
            </strong>
          </div>
          <ul className="ai-review-list">
            {recurringMatches.map((match) => {
              const curr = (match.currency || groupCurrency) as SupportedCurrency;
              const checked = canLinkRule && selectedRuleId === match.target_id;
              return (
                <li key={`rr:${match.target_id}`} className="ai-review-item ai-review-match-item">
                  {canLinkRule ? (
                    <label className="ai-review-check-label">
                      <input
                        type="checkbox"
                        checked={checked}
                        disabled={submitting}
                        onChange={(e) =>
                          setSelectedRuleId(e.target.checked ? match.target_id : null)
                        }
                      />
                      <div className="ai-review-item-main">
                        <div className="ai-review-item-row">
                          <span className="ai-review-item-title">
                            Link to recurring rule: {match.title}
                          </span>
                          <span className="ai-review-item-amount tabular">
                            {formatMinor(match.amount_minor, curr)}
                          </span>
                        </div>
                        <div className="ai-review-item-meta">
                          <span className="ai-review-pill">Recurring</span>
                          {match.subtitle && <span>{match.subtitle}</span>}
                        </div>
                        {match.reason && <p className="ai-review-reason">{match.reason}</p>}
                      </div>
                    </label>
                  ) : (
                    <div className="ai-review-item-main">
                      <div className="ai-review-item-row">
                        <span className="ai-review-item-title">{match.title}</span>
                        <span className="ai-review-item-amount tabular">
                          {formatMinor(match.amount_minor, curr)}
                        </span>
                      </div>
                      <div className="ai-review-item-meta">
                        <span className="ai-review-pill">Recurring</span>
                        {match.subtitle && <span>{match.subtitle}</span>}
                      </div>
                      {match.reason && <p className="ai-review-reason">{match.reason}</p>}
                    </div>
                  )}
                </li>
              );
            })}

            {similarMatches.map((match) => {
              const curr = (match.currency || groupCurrency) as SupportedCurrency;
              return (
                <li key={`exp:${match.target_id}`} className="ai-review-item ai-review-match-item">
                  <div className="ai-review-item-main">
                    <div className="ai-review-item-row">
                      <span className="ai-review-item-title">{match.title}</span>
                      <span className="ai-review-item-amount tabular">
                        {formatMinor(match.amount_minor, curr)}
                      </span>
                    </div>
                    <div className="ai-review-item-meta">
                      <span className="ai-review-pill">Similar</span>
                      {match.expense_date && <span>{formatShortDate(match.expense_date)}</span>}
                      {match.subtitle && <span>Paid by {match.subtitle}</span>}
                    </div>
                    {match.reason && <p className="ai-review-reason">{match.reason}</p>}
                  </div>
                </li>
              );
            })}
          </ul>
        </div>
      )}

      {sortedChanges.length > 0 && (
        <div className="ai-review-section">
          <div className="ai-review-section-head">
            <strong className="ai-review-section-title">Proposed Changes ({totalChanges})</strong>
            {totalChanges >= 2 && (
              <div className="ai-review-bulk-actions">
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  disabled={submitting || selectedCount === totalChanges}
                  onClick={selectAllFields}
                >
                  Select all
                </button>
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  disabled={submitting || selectedCount === 0}
                  onClick={clearAllFields}
                >
                  Select none
                </button>
              </div>
            )}
          </div>
          {showSettledFinancialNote && (
            <p className="ai-review-settled-note">
              Settled expense — accepting updates your next settlement adjustment.
            </p>
          )}
          <ul className="ai-review-list">
            {sortedChanges.map((change) => {
              const diff = formatAiChangeDiff(change, { currency: groupCurrency, memberNameById });
              const checked = selectedFields.has(change.field);
              return (
                <li
                  key={change.field}
                  className={`ai-review-item ai-review-change-item${diff.financial ? ' is-financial' : ''}`}
                >
                  <label className="ai-review-check-label">
                    <input
                      type="checkbox"
                      checked={checked}
                      disabled={submitting}
                      onChange={() => toggleField(change.field)}
                    />
                    <div className="ai-review-item-main">
                      <div className="ai-review-item-row">
                        <span className="ai-review-field-label">{diff.label}</span>
                        {diff.financial && (
                          <span className="ai-review-pill-financial">Financial</span>
                        )}
                      </div>

                      {diff.kind === 'string' && (
                        <div className="ai-review-diff-line">
                          <span className="ai-review-diff-before">
                            <span className="visually-hidden">from </span>
                            <span className="ai-review-diff-sign" aria-hidden="true">
                              −
                            </span>
                            <span className="ai-review-diff-text">{diff.beforeText}</span>
                          </span>
                          <span className="ai-review-diff-arrow" aria-hidden="true">
                            →
                          </span>
                          <span className="ai-review-diff-after">
                            <span className="visually-hidden"> to </span>
                            <span className="ai-review-diff-sign" aria-hidden="true">
                              +
                            </span>
                            <span className="ai-review-diff-text">{diff.afterText}</span>
                          </span>
                        </div>
                      )}

                      {diff.kind === 'tags' && (
                        <div className="ai-review-pill-row">
                          {diff.removedItems.map((tag) => (
                            <span key={`rm:${tag}`} className="ai-review-diff-pill is-removed">
                              <span className="visually-hidden">remove tag </span>−#{tag}
                            </span>
                          ))}
                          {diff.addedItems.map((tag) => (
                            <span key={`add:${tag}`} className="ai-review-diff-pill is-added">
                              <span className="visually-hidden">add tag </span>+#{tag}
                            </span>
                          ))}
                          {diff.addedItems.length === 0 && diff.removedItems.length === 0 && (
                            <span className="muted">{diff.afterText}</span>
                          )}
                        </div>
                      )}

                      {diff.kind === 'metadata' && (
                        <div className="ai-review-meta-diff">
                          {diff.changedPairs.map((pair) => (
                            <div key={pair.key} className="ai-review-pill-row">
                              {pair.status === 'added' && (
                                <span className="ai-review-diff-pill is-added">
                                  <span className="visually-hidden">added </span>+{pair.key}:{' '}
                                  {pair.after}
                                </span>
                              )}
                              {pair.status === 'removed' && (
                                <span className="ai-review-diff-pill is-removed">
                                  <span className="visually-hidden">removed </span>−{pair.key}:{' '}
                                  {pair.before}
                                </span>
                              )}
                              {pair.status === 'updated' && (
                                <>
                                  <span className="ai-review-diff-pill is-removed">
                                    <span className="visually-hidden">removed </span>−{pair.key}:{' '}
                                    {pair.before}
                                  </span>
                                  <span className="ai-review-diff-pill is-added">
                                    <span className="visually-hidden">added </span>+{pair.key}:{' '}
                                    {pair.after}
                                  </span>
                                </>
                              )}
                            </div>
                          ))}
                        </div>
                      )}

                      {change.reason && <p className="ai-review-reason">{change.reason}</p>}
                    </div>
                  </label>
                </li>
              );
            })}
          </ul>
        </div>
      )}

      <div className="form-actions ai-review-actions">
        <button type="button" className="btn btn-sm" disabled={submitting} onClick={onBack}>
          Back to Edit
        </button>
        <button type="button" className="btn btn-sm" disabled={submitting} onClick={onReject}>
          Reject &amp; Save As-Is
        </button>
        <button
          type="button"
          className="btn btn-sm btn-primary"
          disabled={submitting}
          onClick={() => onAccept(selectedFields, canLinkRule ? selectedRuleId : null)}
        >
          {submitting ? 'Saving…' : primaryLabel}
        </button>
      </div>
    </section>
  );
}
