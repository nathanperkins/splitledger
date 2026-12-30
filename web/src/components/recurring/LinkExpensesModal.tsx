import { useId, type RefObject } from 'react';
import type { LinkableExpenseDTO } from '../../api/client';
import { resolveItemIcon } from '../../lib/categories';
import { formatDateWithYear } from '../../lib/dates';
import { splitExpenseDisplay } from '../../lib/expenseLabel';
import { formatMinor } from '../../lib/money';
import { ModalDialog } from '../ui/ModalDialog';

interface LinkExpensesModalProps {
  open: boolean;
  fullTitle: string;
  currency: string;
  groupCategoryIcons?: Record<string, string>;
  offline: boolean;
  linkQuery: string;
  linkError: string;
  linkLoading: boolean;
  linkHasMore: boolean;
  linkTotalCount: number;
  sortedLinkCandidates: LinkableExpenseDTO[];
  selectableLinkIds: string[];
  selectedLinks: Map<string, { reassigned: boolean }>;
  selectedReassignCount: number;
  hiddenSelectedCount: number;
  allSelectableChecked: boolean;
  linking: boolean;
  selectAllRef: RefObject<HTMLInputElement | null>;
  onClose: () => void;
  onQueryChange: (query: string) => void;
  onToggleSelectAll: () => void;
  onToggleCandidate: (cand: LinkableExpenseDTO) => void;
  onClearSelection: () => void;
  onBulkAttach: () => void;
}

export function LinkExpensesModal({
  open,
  fullTitle,
  currency,
  groupCategoryIcons,
  offline,
  linkQuery,
  linkError,
  linkLoading,
  linkHasMore,
  linkTotalCount,
  sortedLinkCandidates,
  selectableLinkIds,
  selectedLinks,
  selectedReassignCount,
  hiddenSelectedCount,
  allSelectableChecked,
  linking,
  selectAllRef,
  onClose,
  onQueryChange,
  onToggleSelectAll,
  onToggleCandidate,
  onClearSelection,
  onBulkAttach,
}: LinkExpensesModalProps) {
  const linkSearchId = useId();
  const linkSelectAllId = useId();

  return (
    <ModalDialog
      open={open}
      onClose={onClose}
      disableClose={linking}
      title="Link Existing Expenses"
      subtitle={`Select past or open expenses to attach to ${fullTitle}.`}
      wide
    >
      <div className="recurring-link-modal stack-md">
        <div className="field">
          <label htmlFor={linkSearchId}>Search expenses</label>
          <input
            id={linkSearchId}
            type="search"
            className="input"
            placeholder="Search by payee, description, date, or amount…"
            value={linkQuery}
            onChange={(e) => onQueryChange(e.target.value)}
          />
        </div>

        {linkError && (
          <div className="alert alert-danger" role="alert">
            {linkError}
          </div>
        )}

        {linkLoading ? (
          <p className="muted" style={{ margin: 0, fontSize: '0.88rem' }}>
            Searching expenses…
          </p>
        ) : sortedLinkCandidates.length === 0 ? (
          <p className="muted" style={{ margin: 0, fontSize: '0.88rem' }}>
            No matching expenses found to link.
          </p>
        ) : (
          <>
            <div className="recurring-link-toolbar">
              <label className="recurring-link-select-all" htmlFor={linkSelectAllId}>
                <input
                  ref={selectAllRef}
                  id={linkSelectAllId}
                  type="checkbox"
                  className="recurring-link-checkbox"
                  checked={allSelectableChecked}
                  disabled={selectableLinkIds.length === 0 || linking}
                  onChange={onToggleSelectAll}
                />
                <span>
                  {selectableLinkIds.length === 0
                    ? 'Select all (none unlinked)'
                    : `Select all (${selectableLinkIds.length})`}
                </span>
              </label>
              {sortedLinkCandidates.length > selectableLinkIds.length && (
                <span className="card-meta">
                  Already-linked items excluded from Select all
                </span>
              )}
            </div>

            <ul className="recurring-link-list" aria-label="Linkable expenses">
              {sortedLinkCandidates.map((cand) => {
                const candTitle = splitExpenseDisplay(cand.payee, cand.description);
                const checked = selectedLinks.has(cand.id);
                const checkboxId = `recurring-link-opt-${cand.id}`;
                const alreadyLinked = Boolean(cand.current_recurring_rule_id);
                return (
                  <li
                    key={cand.id}
                    className={`recurring-link-row ${checked ? 'is-selected' : ''}`}
                  >
                    <label className="recurring-link-row-label" htmlFor={checkboxId}>
                      <input
                        id={checkboxId}
                        type="checkbox"
                        className="recurring-link-checkbox"
                        checked={checked}
                        disabled={linking}
                        onChange={() => onToggleCandidate(cand)}
                      />
                      <div className="recurring-link-main">
                        <div className="card-title-row">
                          <span>
                            <span aria-hidden="true">
                              {resolveItemIcon(cand.icon, cand.category, groupCategoryIcons)}
                            </span>{' '}
                            {candTitle.primary}
                            {candTitle.secondary && (
                              <span className="card-meta" style={{ fontWeight: 500 }}>
                                {' '}· {candTitle.secondary}
                              </span>
                            )}
                          </span>
                          {alreadyLinked && (
                            <span className="badge badge-warn">
                              Linked to {cand.current_recurring_rule_title || 'another rule'}
                            </span>
                          )}
                        </div>
                        <div className="card-meta tabular">
                          {formatDateWithYear(cand.expense_date)} · {formatMinor(cand.amount_minor, currency)} · Paid by {cand.paid_by_name}
                        </div>
                      </div>
                    </label>
                  </li>
                );
              })}
            </ul>
            {linkHasMore && (
              <p className="hint" role="status" style={{ margin: 0 }}>
                Showing first {sortedLinkCandidates.length}
                {linkTotalCount > sortedLinkCandidates.length
                  ? ` of ${linkTotalCount}`
                  : ''}{' '}
                matches — refine your search to see more.
              </p>
            )}
          </>
        )}

        <div className="recurring-link-footer">
          <div className="recurring-link-footer-meta">
            {selectedLinks.size > 0 ? (
              <span className="card-meta tabular">
                {selectedLinks.size} selected
                {selectedReassignCount > 0 ? ` · ${selectedReassignCount} to reassign` : ''}
                {hiddenSelectedCount > 0 ? ` · ${hiddenSelectedCount} hidden by filter` : ''}
                {' · '}
                <button
                  type="button"
                  className="recurring-link-clear"
                  disabled={linking}
                  onClick={onClearSelection}
                >
                  Clear
                </button>
              </span>
            ) : (
              <span className="card-meta">Select expenses to link</span>
            )}
          </div>
          <div className="recurring-link-footer-actions">
            <button
              type="button"
              className="btn btn-sm"
              disabled={linking}
              onClick={onClose}
            >
              Cancel
            </button>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={offline || selectedLinks.size === 0 || linking}
              title={offline ? 'Requires an internet connection' : undefined}
              onClick={onBulkAttach}
            >
              {linking
                ? 'Linking…'
                : selectedLinks.size === 1
                  ? 'Link 1 expense'
                  : `Link ${selectedLinks.size} expenses`}
            </button>
          </div>
        </div>
      </div>
    </ModalDialog>
  );
}
