import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import {
  api,
  type ConvertExpenseToRefundResponse,
  type ConvertRefundCandidateDTO,
  type ConvertRefundCandidatesResponse,
  type ExpenseDetailDTO,
  type GroupMemberDTO,
} from '../api/client';
import { formatShortDate } from '../lib/dates';
import { formatExpenseTitle } from '../lib/expenseLabel';
import { formatMinor, normalizeCurrency } from '../lib/money';
import { DiscardChangesDialog } from './ConfirmDialog';
import { ModalDialog } from './ModalDialog';

const MAX_NOTE_RUNES = 500;

function countCodePoints(text: string): number {
  return [...text].length;
}

function formatSignalLabel(sig: string): string {
  if (sig === 'opposite_payer') return 'Opposite payer';
  if (sig === 'exact_amount') return 'Exact amount';
  if (sig === 'partial_amount') return 'Partial amount';
  if (sig.startsWith('token_overlap=')) {
    const num = Number(sig.slice('token_overlap='.length));
    return Number.isFinite(num) ? `${Math.round(num * 100)}% match` : sig;
  }
  if (sig.startsWith('day_diff=')) {
    const days = Number(sig.slice('day_diff='.length));
    if (!Number.isFinite(days)) return sig;
    if (days === 0) return 'Same day';
    return days > 0 ? `${days}d later` : `${Math.abs(days)}d earlier`;
  }
  return sig;
}

function confidenceBadgeClass(confidence: string): string {
  if (confidence === 'high') return 'badge-ok';
  if (confidence === 'medium') return 'badge-accent';
  return '';
}

function formatWarningText(warning: string): string {
  const idx = warning.indexOf(':');
  return idx > 0 ? warning.slice(idx + 1).trim() : warning;
}

interface ConvertToRefundDialogProps {
  open: boolean;
  onClose: () => void;
  groupId: string;
  expense: ExpenseDetailDTO;
  members: GroupMemberDTO[];
  onConverted: (result: ConvertExpenseToRefundResponse) => void;
}

export function ConvertToRefundDialog({
  open,
  onClose,
  groupId,
  expense,
  members,
  onConverted,
}: ConvertToRefundDialogProps) {
  const currency = normalizeCurrency(expense.currency);
  const [isDirty, setIsDirty] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [confirmDiscardOpen, setConfirmDiscardOpen] = useState(false);

  const requestClose = () => {
    if (submitting) {
      return;
    }
    if (isDirty) {
      setConfirmDiscardOpen(true);
      return;
    }
    onClose();
  };

  return (
    <>
      <ModalDialog
        open={open}
        dirty={isDirty}
        disableClose={submitting}
        onCloseRequest={requestClose}
        onClose={() => {
          setIsDirty(false);
          setSubmitting(false);
          setConfirmDiscardOpen(false);
          onClose();
        }}
        title="Convert to Refund"
        subtitle={`${expense.icon ? `${expense.icon} ` : ''}${formatExpenseTitle(expense.payee, expense.description)} · ${formatMinor(expense.amount_minor, currency)}`}
        wide
      >
        <ConvertToRefundBody
          groupId={groupId}
          expense={expense}
          members={members}
          onDirtyChange={setIsDirty}
          onSubmittingChange={setSubmitting}
          onCancel={requestClose}
          onConverted={(result) => {
            setIsDirty(false);
            setSubmitting(false);
            setConfirmDiscardOpen(false);
            onConverted(result);
          }}
        />
      </ModalDialog>
      <DiscardChangesDialog
        open={open && confirmDiscardOpen}
        onKeepEditing={() => setConfirmDiscardOpen(false)}
        onDiscard={() => {
          setConfirmDiscardOpen(false);
          setIsDirty(false);
          onClose();
        }}
      />
    </>
  );
}

function ConvertToRefundBody({
  groupId,
  expense,
  members,
  onDirtyChange,
  onSubmittingChange,
  onCancel,
  onConverted,
}: {
  groupId: string;
  expense: ExpenseDetailDTO;
  members: GroupMemberDTO[];
  onDirtyChange: (dirty: boolean) => void;
  onSubmittingChange: (submitting: boolean) => void;
  onCancel: () => void;
  onConverted: (result: ConvertExpenseToRefundResponse) => void;
}) {
  const currency = normalizeCurrency(expense.currency);
  const memberNameById = useMemo(
    () => Object.fromEntries(members.map((m) => [m.id, m.name])),
    [members],
  );

  const [query, setQuery] = useState('');
  const [oppositePayerOnly, setOppositePayerOnly] = useState(true);
  const [candidatesRetryTick, setCandidatesRetryTick] = useState(0);
  const [candidatesData, setCandidatesData] = useState<ConvertRefundCandidatesResponse | null>(
    null,
  );
  const [loadingCandidates, setLoadingCandidates] = useState(true);
  const [candidatesError, setCandidatesError] = useState('');
  const [selectionClearedNotice, setSelectionClearedNotice] = useState('');

  const [selectedParentId, setSelectedParentId] = useState('');
  const selectedParentIdRef = useRef('');
  selectedParentIdRef.current = selectedParentId;
  const userSelectedRef = useRef(false);
  const [selectedCandidateSnapshot, setSelectedCandidateSnapshot] =
    useState<ConvertRefundCandidateDTO | null>(null);
  const [useMinimalForm, setUseMinimalForm] = useState(false);

  const [note, setNote] = useState('');
  const noteEditedRef = useRef(false);

  const [previewRetryTick, setPreviewRetryTick] = useState(0);
  const [preview, setPreview] = useState<ConvertExpenseToRefundResponse | null>(null);
  const [loadingPreview, setLoadingPreview] = useState(false);
  const [previewError, setPreviewError] = useState('');

  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState('');

  const isDirty = noteEditedRef.current || useMinimalForm || userSelectedRef.current;
  useEffect(() => {
    onDirtyChange(isDirty);
  }, [isDirty, onDirtyChange]);

  useEffect(() => {
    onSubmittingChange(submitting);
  }, [submitting, onSubmittingChange]);

  const hasLoadedOnceRef = useRef(false);

  // Debounced candidate search.
  useEffect(() => {
    const controller = new AbortController();
    const delayMs = !hasLoadedOnceRef.current ? 0 : 200;
    const timer = window.setTimeout(() => {
      setLoadingCandidates(true);
      setCandidatesError('');
      api
        .listConvertToRefundCandidates(
          groupId,
          expense.id,
          { q: query, oppositePayer: oppositePayerOnly, limit: 25 },
          controller.signal,
        )
        .then((res) => {
          if (controller.signal.aborted) {
            return;
          }
          hasLoadedOnceRef.current = true;
          setCandidatesData(res);
          setLoadingCandidates(false);
          if (!noteEditedRef.current) {
            setNote(res.default_note);
          }

          const currentSelected = selectedParentIdRef.current;
          if (currentSelected) {
            const match = res.candidates.find(
              (c) => c.expense_id === currentSelected && c.eligible,
            );
            if (!match) {
              setSelectedParentId('');
              setSelectedCandidateSnapshot(null);
              setUseMinimalForm(false);
              userSelectedRef.current = false;
              setSelectionClearedNotice(
                'Previous selection was cleared because it is not in the current filtered results.',
              );
            } else {
              setSelectedCandidateSnapshot(match);
              setSelectionClearedNotice('');
            }
          } else if (!userSelectedRef.current && res.reverse_expense_eligible) {
            const topHigh = res.candidates.find((c) => c.eligible && c.confidence === 'high');
            if (topHigh) {
              setSelectedParentId(topHigh.expense_id);
              setSelectedCandidateSnapshot(topHigh);
              setSelectionClearedNotice('');
            }
          }
        })
        .catch((err) => {
          if (controller.signal.aborted) {
            return;
          }
          setCandidatesError(
            err instanceof Error ? err.message : 'Failed to load candidate expenses.',
          );
          setLoadingCandidates(false);
        });
    }, delayMs);

    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [groupId, expense.id, query, oppositePayerOnly, candidatesRetryTick]);

  // Live dry-run preview whenever the selected parent or minimal-form option changes.
  useEffect(() => {
    if (!selectedParentId || !candidatesData?.reverse_expense_eligible) {
      setPreview(null);
      setPreviewError('');
      setLoadingPreview(false);
      return;
    }

    const controller = new AbortController();
    setLoadingPreview(true);
    setPreviewError('');
    api
      .convertExpenseToRefund(
        groupId,
        expense.id,
        {
          parent_expense_id: selectedParentId,
          use_minimal_form: useMinimalForm,
          dry_run: true,
        },
        controller.signal,
      )
      .then((res) => {
        if (controller.signal.aborted) {
          return;
        }
        setPreview(res);
        setLoadingPreview(false);
        if (!noteEditedRef.current) {
          setNote(res.note);
        }
      })
      .catch((err) => {
        if (controller.signal.aborted) {
          return;
        }
        setPreview(null);
        setPreviewError(
          err instanceof Error ? err.message : 'Failed to preview refund conversion.',
        );
        setLoadingPreview(false);
      });

    return () => {
      controller.abort();
    };
  }, [
    groupId,
    expense.id,
    selectedParentId,
    useMinimalForm,
    candidatesData?.reverse_expense_eligible,
    previewRetryTick,
  ]);

  const noteRuneCount = countCodePoints(note);
  const noteTooLong = noteRuneCount > MAX_NOTE_RUNES;
  const reverseEligible = candidatesData ? candidatesData.reverse_expense_eligible : false;
  const permanentlyIneligible = Boolean(candidatesData && !candidatesData.reverse_expense_eligible);

  const selectedCandidate = useMemo(
    () =>
      candidatesData?.candidates.find((c) => c.expense_id === selectedParentId) ??
      selectedCandidateSnapshot,
    [candidatesData, selectedParentId, selectedCandidateSnapshot],
  );

  const canSubmit = Boolean(
    reverseEligible &&
      selectedParentId &&
      preview &&
      !loadingPreview &&
      !previewError &&
      !noteTooLong &&
      !submitting,
  );

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!canSubmit) {
      return;
    }
    setSubmitError('');
    setSubmitting(true);
    try {
      const result = await api.convertExpenseToRefund(groupId, expense.id, {
        parent_expense_id: selectedParentId,
        use_minimal_form: useMinimalForm,
        note: noteEditedRef.current ? note.trim() : undefined,
        dry_run: false,
      });
      onConverted(result);
    } catch (err) {
      setSubmitError(err instanceof Error ? err.message : 'Failed to convert expense to refund.');
      setSubmitting(false);
    }
  };

  const zeroStr = formatMinor(0, currency);
  const creditedEntries = preview
    ? Object.entries(preview.credited_by_user)
        .filter(([, amt]) => amt > 0)
        .sort(([a], [b]) => a.localeCompare(b))
    : [];
  const filteredWarnings = preview
    ? preview.warnings.filter(
        (w) =>
          !w.startsWith('already_settled:') && !w.startsWith('used_minimal_form:'),
      )
    : [];

  return (
    <div className="form-stack">
      <div className="refund-parent-summary">
        <div className="flex-between">
          <strong>
            {expense.icon ? `${expense.icon} ` : ''}
            {formatExpenseTitle(expense.payee, expense.description)}
          </strong>
          <span className="mono tabular" style={{ fontWeight: 750 }}>
            {formatMinor(expense.amount_minor, currency)}
          </span>
        </div>
        <div className="card-meta tabular">
          {formatShortDate(expense.expense_date)} · Paid by {expense.paid_by_name}
          {candidatesData?.is_settled
            ? ` · Settled (${candidatesData.snapshot_count} snapshot${candidatesData.snapshot_count === 1 ? '' : 's'})`
            : candidatesData
              ? ' · Open (unsettled)'
              : ''}
        </div>
      </div>

      {permanentlyIneligible && candidatesData && (
        <div className="alert alert-danger" role="alert">
          <strong>This expense cannot be converted to a refund:</strong>
          <ul className="convert-refund-warnings" style={{ color: 'inherit', marginTop: '0.3rem' }}>
            {candidatesData.reverse_ineligible_reasons.map((reason) => (
              <li key={reason}>{formatWarningText(reason)}</li>
            ))}
          </ul>
        </div>
      )}

      {!permanentlyIneligible && (
        <>
          <search className="convert-refund-search-bar" aria-label="Search parent expenses">
            <div className="field">
              <label htmlFor="convert-parent-search">Parent expense</label>
              <input
                id="convert-parent-search"
                type="search"
                className="input"
                data-initial-focus="true"
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                placeholder="Search payee, description, category, date, or amount…"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                disabled={submitting}
              />
            </div>
            <div className="convert-refund-filter-row">
              <label className="convert-refund-checkbox-label" htmlFor="convert-opposite-payer">
                <input
                  id="convert-opposite-payer"
                  type="checkbox"
                  checked={oppositePayerOnly}
                  disabled={submitting}
                  onChange={(e) => setOppositePayerOnly(e.target.checked)}
                />
                <span>Opposite payer only</span>
              </label>
              {candidatesData && (
                <span className="hint" aria-live="polite">
                  {loadingCandidates
                    ? 'Searching…'
                    : `${candidatesData.candidates.length} candidate${candidatesData.candidates.length === 1 ? '' : 's'}`}
                </span>
              )}
            </div>
          </search>

          {candidatesError && (
            <div className="alert alert-danger flex-between" role="alert" style={{ gap: '0.6rem', flexWrap: 'wrap' }}>
              <span>{candidatesError}</span>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => setCandidatesRetryTick((n) => n + 1)}
              >
                Retry
              </button>
            </div>
          )}

          {selectionClearedNotice && (
            <div className="alert" role="status">
              {selectionClearedNotice}
            </div>
          )}
        </>
      )}

      <form className="form-stack" onSubmit={handleSubmit}>
        {!permanentlyIneligible && (
          <>
            <fieldset className="fieldset-plain">
              <legend className="visually-hidden">Select parent expense to link refund to</legend>
              {loadingCandidates && !candidatesData ? (
                <p className="muted" role="status">
                  Loading candidate parent expenses…
                </p>
              ) : candidatesData && candidatesData.candidates.length === 0 ? (
                <p className="muted" role="status">
                  No matching active expenses with remaining refundable balance.
                  {oppositePayerOnly ? ' Try unchecking "Opposite payer only".' : ''}
                </p>
              ) : (
                <div className="convert-refund-candidates">
                  {(candidatesData?.candidates ?? []).map((cand) => {
                    const isSelected = selectedParentId === cand.expense_id;
                    const disabled = !cand.eligible || !reverseEligible || submitting;
                    const title = formatExpenseTitle(cand.payee, cand.description);
                    const inputId = `convert-cand-${cand.expense_id}`;
                    return (
                      <label
                        key={cand.expense_id}
                        htmlFor={inputId}
                        className={`convert-refund-candidate ${isSelected ? 'is-selected' : ''} ${disabled ? 'is-disabled' : ''}`}
                      >
                        <input
                          id={inputId}
                          type="radio"
                          name="convert-parent-expense"
                          value={cand.expense_id}
                          checked={isSelected}
                          disabled={disabled}
                          onChange={() => {
                            userSelectedRef.current = true;
                            setSelectedParentId(cand.expense_id);
                            setSelectedCandidateSnapshot(cand);
                            setSelectionClearedNotice('');
                            setUseMinimalForm(false);
                            setSubmitError('');
                          }}
                        />
                        <div className="convert-refund-candidate-main">
                          <div className="convert-refund-candidate-head">
                            <span className="convert-refund-candidate-title">{title}</span>
                            <span className="convert-refund-candidate-amount mono tabular">
                              {formatMinor(cand.amount_minor, currency)}
                            </span>
                          </div>
                          <div className="card-meta tabular">
                            {formatShortDate(cand.expense_date)} · Paid by {cand.paid_by_name}
                            {cand.remaining_refundable_minor < cand.amount_minor
                              ? ` · Remaining ${formatMinor(cand.remaining_refundable_minor, currency)}`
                              : ''}
                            {cand.category ? ` · ${cand.category}` : ''}
                          </div>
                          <div className="convert-refund-candidate-badges">
                            {cand.confidence !== 'none' && (
                              <span className={`badge ${confidenceBadgeClass(cand.confidence)}`}>
                                {cand.confidence} match
                              </span>
                            )}
                            <span className="badge">{cand.proposed_mode}</span>
                            {cand.used_minimal_form && (
                              <span className="badge badge-warn">minimal form</span>
                            )}
                            {cand.signals
                              .filter((s) => !s.startsWith('keyword:'))
                              .slice(0, 3)
                              .map((sig) => (
                                <span key={sig} className="badge">
                                  {formatSignalLabel(sig)}
                                </span>
                              ))}
                          </div>
                          {!cand.eligible && cand.ineligible_reason && (
                            <div className="convert-refund-ineligible-reason">
                              {formatWarningText(cand.ineligible_reason)}
                            </div>
                          )}
                        </div>
                      </label>
                    );
                  })}
                </div>
              )}
            </fieldset>

            {previewError && (
              <div className="alert alert-danger flex-between" role="alert" style={{ gap: '0.6rem', flexWrap: 'wrap' }}>
                <span>{previewError}</span>
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => setPreviewRetryTick((n) => n + 1)}
                >
                  Retry
                </button>
              </div>
            )}

            {selectedParentId && reverseEligible && !previewError && (
              <section
                className="convert-refund-preview-box"
                aria-label="Conversion preview"
                aria-busy={loadingPreview}
              >
                <div className="flex-between" style={{ flexWrap: 'wrap', gap: '0.4rem' }}>
                  <strong style={{ fontSize: '0.875rem' }}>
                    Conversion Preview
                    {loadingPreview && preview ? ' (Updating preview…)' : ''}
                  </strong>
                  {preview && (
                    <div className="convert-refund-candidate-badges">
                      <span className="badge">{preview.mode}</span>
                      {preview.is_settled && (
                        <span className="badge badge-accent convert-refund-preview-badge">
                          Snapshots swapped in place
                        </span>
                      )}
                      <span
                        className={`badge ${preview.is_settled ? 'badge-accent' : 'badge-ok'} convert-refund-preview-badge`}
                      >
                        {zeroStr} balance impact
                      </span>
                    </div>
                  )}
                </div>

                {selectedCandidate && (
                  <div className="convert-refund-selected-parent tabular">
                    Linking to{' '}
                    <strong>
                      {formatExpenseTitle(selectedCandidate.payee, selectedCandidate.description)}
                    </strong>{' '}
                    · {formatShortDate(selectedCandidate.expense_date)} ·{' '}
                    <span className="mono">
                      {formatMinor(selectedCandidate.amount_minor, currency)}
                    </span>
                  </div>
                )}

                <div aria-live="polite">
                  {loadingPreview && !preview ? (
                    <p className="muted" style={{ margin: 0 }}>
                      Calculating conversion preview…
                    </p>
                  ) : preview ? (
                    <dl className="convert-refund-preview-grid tabular">
                      <div className="convert-refund-preview-stat">
                        <dt>Refund Amount</dt>
                        <dd className="mono">{formatMinor(preview.amount_minor, currency)}</dd>
                      </div>
                      <div className="convert-refund-preview-stat">
                        <dt>Received By</dt>
                        <dd>{preview.received_by_name}</dd>
                      </div>
                      <div className="convert-refund-preview-stat">
                        <dt>Credited Splits</dt>
                        <dd>
                          {creditedEntries
                            .map(
                              ([uid, amt]) =>
                                `${memberNameById[uid] ?? uid} ${formatMinor(amt, currency)}`,
                            )
                            .join(' · ')}
                        </dd>
                      </div>
                    </dl>
                  ) : null}
                </div>

                {preview &&
                  (preview.minimal_form_available ||
                    preview.used_minimal_form ||
                    preview.minimal_form_required) && (
                    <div className="field" style={{ gap: '0.2rem' }}>
                      <label
                        className="convert-refund-checkbox-label"
                        htmlFor="convert-use-minimal-form"
                      >
                        <input
                          id="convert-use-minimal-form"
                          type="checkbox"
                          checked={preview.minimal_form_required || useMinimalForm}
                          disabled={preview.minimal_form_required || submitting}
                          onChange={(e) => setUseMinimalForm(e.target.checked)}
                        />
                        <span>Use minimal form (net transfer amount only)</span>
                      </label>
                      {preview.minimal_form_required && (
                        <span className="hint">
                          Required automatically because gross amount exceeds the parent&apos;s remaining refundable balance.
                        </span>
                      )}
                    </div>
                  )}

                {preview && filteredWarnings.length > 0 && (
                  <ul className="convert-refund-warnings">
                    {filteredWarnings.map((w) => (
                      <li key={w}>{formatWarningText(w)}</li>
                    ))}
                  </ul>
                )}
              </section>
            )}

            <div className="field">
              <div className="convert-refund-note-header">
                <label htmlFor="convert-refund-note">Note</label>
                <span
                  className="hint tabular"
                  style={noteTooLong ? { color: 'var(--color-danger-fg)' } : undefined}
                >
                  {noteRuneCount} / {MAX_NOTE_RUNES}
                </span>
              </div>
              <textarea
                id="convert-refund-note"
                className="input convert-refund-textarea"
                disabled={submitting}
                aria-invalid={noteTooLong ? 'true' : 'false'}
                aria-describedby={noteTooLong ? 'convert-note-error convert-note-hint' : 'convert-note-hint'}
                value={note}
                onChange={(e) => {
                  noteEditedRef.current = true;
                  setNote(e.target.value);
                }}
                placeholder="Optional note explaining this refund"
              />
              {noteTooLong && (
                <div id="convert-note-error" className="hint" role="alert" style={{ color: 'var(--color-danger-fg)' }}>
                  Note must be at most {MAX_NOTE_RUNES} characters (currently {noteRuneCount}).
                </div>
              )}
              <span id="convert-note-hint" className="hint">
                Preserves Splitwise ID, FX metadata, and comments automatically.
              </span>
            </div>
          </>
        )}

        {submitError && (
          <div className="alert alert-danger" role="alert">
            {submitError}
          </div>
        )}

        <div className="form-actions">
          <button
            type="button"
            className="btn"
            disabled={submitting}
            onClick={onCancel}
          >
            Cancel
          </button>
          <button
            type="submit"
            className="btn btn-primary"
            disabled={!canSubmit}
          >
            {submitting ? 'Converting…' : 'Convert to Refund'}
          </button>
        </div>
      </form>
    </div>
  );
}
