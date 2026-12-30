import { useId, type RefObject } from 'react';
import type { RecurringRuleDetailDTO, RecurringRuleDTO } from '../../api/client';
import { resolveItemIcon } from '../../lib/categories';
import { formatDateWithYear } from '../../lib/dates';
import { formatExpenseTitle, splitExpenseDisplay } from '../../lib/expenseLabel';
import { formatMinor, formatSignedMinor } from '../../lib/money';

type RecurringInstance = RecurringRuleDetailDTO['instances'][number];

interface RecurringInstancesSectionProps {
  rule: RecurringRuleDTO;
  instances: RecurringInstance[];
  fullTitle: string;
  currency: string;
  groupCategoryIcons?: Record<string, string>;
  offline: boolean;
  bulkUnlinking: boolean;
  unlinkingId: string | null;
  selectedInstanceIds: Set<string>;
  selectedInstanceCount: number;
  allInstancesSelected: boolean;
  instanceSelectAllRef: RefObject<HTMLInputElement | null>;
  onOpenExpense: (expenseId: string) => void;
  onOpenLinkModal: () => void;
  onToggleInstance: (expenseId: string) => void;
  onToggleSelectAllInstances: () => void;
  onClearSelectedInstances: () => void;
  onOpenBulkUnlinkConfirm: () => void;
  onOpenSingleUnlink: (inst: RecurringInstance) => void;
}

export function RecurringInstancesSection({
  rule,
  instances,
  fullTitle,
  currency,
  groupCategoryIcons,
  offline,
  bulkUnlinking,
  unlinkingId,
  selectedInstanceIds,
  selectedInstanceCount,
  allInstancesSelected,
  instanceSelectAllRef,
  onOpenExpense,
  onOpenLinkModal,
  onToggleInstance,
  onToggleSelectAllInstances,
  onClearSelectedInstances,
  onOpenBulkUnlinkConfirm,
  onOpenSingleUnlink,
}: RecurringInstancesSectionProps) {
  const instanceSelectAllId = useId();

  return (
    <section className="card stack-md" aria-labelledby="recurring-instances-heading">
      <div className="recurring-instances-header">
        <div className="recurring-instances-header-text">
          <h2 id="recurring-instances-heading" className="settings-heading">
            Past &amp; Linked Instances
          </h2>
          <p className="card-meta" style={{ margin: '0.15rem 0 0' }}>
            Expenses created from this rule or linked manually. Unlinking never deletes the expense
            or changes balances.
          </p>
        </div>
        <button
          type="button"
          className="btn btn-sm"
          disabled={offline}
          title={offline ? 'Requires an internet connection' : undefined}
          onClick={onOpenLinkModal}
        >
          + Link Existing Expenses
        </button>
      </div>

      {instances.length === 0 ? (
        <p className="muted" style={{ margin: 0, fontSize: '0.88rem' }}>
          No linked expenses yet. Confirm a due occurrence or link past expenses to track price
          history and trends.
        </p>
      ) : (
        <>
          <div className="recurring-instances-toolbar">
            <label className="recurring-link-select-all" htmlFor={instanceSelectAllId}>
              <input
                ref={instanceSelectAllRef}
                id={instanceSelectAllId}
                type="checkbox"
                className="recurring-link-checkbox"
                checked={allInstancesSelected}
                disabled={offline || bulkUnlinking || unlinkingId !== null}
                onChange={onToggleSelectAllInstances}
              />
              <span>Select all ({instances.length})</span>
            </label>

            {selectedInstanceCount > 0 && (
              <div
                className="recurring-instances-batch-bar"
                role="region"
                aria-label="Selected expenses actions"
              >
                <span className="card-meta tabular">
                  {selectedInstanceCount} selected{' · '}
                  <button
                    type="button"
                    className="recurring-link-clear"
                    disabled={bulkUnlinking}
                    onClick={onClearSelectedInstances}
                  >
                    Clear
                  </button>
                </span>
                <button
                  type="button"
                  className="btn btn-danger btn-sm"
                  disabled={offline || bulkUnlinking || unlinkingId !== null}
                  title={offline ? 'Requires an internet connection' : undefined}
                  onClick={onOpenBulkUnlinkConfirm}
                >
                  {selectedInstanceCount === 1
                    ? 'Unlink 1 expense'
                    : `Unlink ${selectedInstanceCount} expenses`}
                </button>
              </div>
            )}
          </div>

          <ul className="recurring-instances-list" aria-label={`Linked expenses for ${fullTitle}`}>
            {instances.map((inst) => {
              const titleParts = splitExpenseDisplay(inst.payee, inst.description);
              const instLabel = formatExpenseTitle(inst.payee, inst.description);
              const unlinking = unlinkingId === inst.id;
              const checked = selectedInstanceIds.has(inst.id);
              const selectId = `recurring-instance-opt-${inst.id}`;
              return (
                <li
                  key={inst.id}
                  className={`recurring-instance-row ${checked ? 'is-selected' : ''}`}
                >
                  <label className="recurring-instance-select" htmlFor={selectId}>
                    <input
                      id={selectId}
                      type="checkbox"
                      className="recurring-link-checkbox"
                      checked={checked}
                      disabled={offline || bulkUnlinking || unlinking}
                      onChange={() => onToggleInstance(inst.id)}
                    />
                    <span className="visually-hidden">
                      Select {instLabel} ({formatDateWithYear(inst.expense_date)},{' '}
                      {formatMinor(inst.amount_minor, currency)})
                    </span>
                  </label>
                  <button
                    type="button"
                    className="recurring-instance-click"
                    onClick={() => onOpenExpense(inst.id)}
                  >
                    <span className="recurring-instance-icon" aria-hidden="true">
                      {resolveItemIcon(
                        inst.icon,
                        inst.category || rule.category,
                        groupCategoryIcons,
                      )}
                    </span>
                    <div className="recurring-instance-main">
                      <div className="recurring-instance-title">
                        <span>{titleParts.primary}</span>
                        {titleParts.secondary && (
                          <span className="card-meta" style={{ fontWeight: 500 }}>
                            {' '}
                            · {titleParts.secondary}
                          </span>
                        )}
                      </div>
                      <div className="card-meta">
                        {formatDateWithYear(inst.expense_date)} · Paid by {inst.paid_by_name} ·{' '}
                        <span className={`badge ${inst.is_settled ? 'badge-ok' : 'badge-warn'}`}>
                          {inst.is_settled ? 'Settled' : 'Open'}
                        </span>
                      </div>
                    </div>
                    <div className="recurring-instance-amounts">
                      <span className="tabular" style={{ fontWeight: 600 }}>
                        {formatMinor(inst.amount_minor, currency)}
                      </span>
                      <span
                        className={`card-net tabular ${
                          inst.user_net_minor > 0
                            ? 'tone-pos'
                            : inst.user_net_minor < 0
                              ? 'tone-neg'
                              : 'muted'
                        }`}
                      >
                        {inst.user_net_minor === 0
                          ? `Your net ${formatMinor(0, currency)}`
                          : `You ${formatSignedMinor(inst.user_net_minor, currency)}`}
                      </span>
                    </div>
                  </button>
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm recurring-instance-unlink"
                    disabled={offline || unlinking || bulkUnlinking}
                    title={offline ? 'Requires an internet connection' : undefined}
                    aria-label={`Unlink ${instLabel} from ${fullTitle}`}
                    onClick={(e) => {
                      e.stopPropagation();
                      onOpenSingleUnlink(inst);
                    }}
                  >
                    {unlinking ? 'Unlinking…' : 'Unlink'}
                  </button>
                </li>
              );
            })}
          </ul>
        </>
      )}
    </section>
  );
}
