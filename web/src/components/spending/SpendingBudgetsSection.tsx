import { type CSSProperties, type ReactNode, useId } from 'react';
import type { BudgetStatusRowDTO, GroupBudgetsStatusDTO } from '../../api/client';
import { resolveCategoryIcon } from '../../lib/categories';
import { formatMinor } from '../../lib/money';

export interface SpendingBudgetsSectionProps {
  status: GroupBudgetsStatusDTO;
  groupCategoryIcons?: Record<string, string>;
  onEdit: () => void;
  onSelectCategory?: (category: string) => void;
  offline?: boolean;
  layoutControls?: ReactNode;
}

const STATUS_LABELS: Record<BudgetStatusRowDTO['status'], string> = {
  ok: 'On track',
  warning: 'Near limit',
  over: 'Over budget',
};

function formatPaceSummary(
  row: BudgetStatusRowDTO,
  currency: string,
  isCurrentMonth: boolean,
): string {
  if (!isCurrentMonth) {
    return '';
  }
  if (row.pace_delta_minor === 0) {
    return 'Right on pace';
  }
  if (row.pace_delta_minor > 0) {
    return `${formatMinor(row.pace_delta_minor, currency)} ahead of pace`;
  }
  return `${formatMinor(-row.pace_delta_minor, currency)} under pace`;
}

function BudgetProgressRow({
  row,
  currency,
  pacePct,
  isCurrentMonth,
  isOverall,
  icon,
  onSelect,
}: {
  row: BudgetStatusRowDTO;
  currency: string;
  pacePct: number;
  isCurrentMonth: boolean;
  isOverall: boolean;
  icon?: string;
  onSelect?: () => void;
}) {
  const labelId = useId();
  const displayName = isOverall ? 'Overall monthly budget' : row.category;
  const clampedSpent = Math.min(Math.max(0, row.spent_minor), row.target_minor);
  const clampedPace = Math.min(100, Math.max(0, pacePct));
  const paceSummary = formatPaceSummary(row, currency, isCurrentMonth);
  const remainingText =
    row.remaining_minor >= 0
      ? `${formatMinor(row.remaining_minor, currency)} left`
      : `${formatMinor(-row.remaining_minor, currency)} over`;

  return (
    <div className={`budget-row${isOverall ? ' is-overall' : ''}`}>
      <div className="budget-row-head">
        <div className="budget-row-title-group">
          {onSelect ? (
            <button type="button" id={labelId} className="budget-row-link" onClick={onSelect}>
              {icon ? (
                <span aria-hidden="true" className="budget-row-icon">
                  {icon}
                </span>
              ) : null}
              <span>{displayName}</span>
            </button>
          ) : (
            <span id={labelId} className="budget-row-title">
              {displayName}
            </span>
          )}
          <span className="budget-status-pill" data-status={row.status}>
            {STATUS_LABELS[row.status]}
          </span>
        </div>
        <div className="budget-row-amounts mono tabular">
          <strong>{formatMinor(row.spent_minor, currency)}</strong>
          <span className="muted"> / {formatMinor(row.target_minor, currency)}</span>
          <span className="budget-row-pct">{row.used_pct}%</span>
        </div>
      </div>

      <div className="budget-progress-wrap">
        <progress
          className="budget-progress"
          data-status={row.status}
          max={Math.max(1, row.target_minor)}
          value={clampedSpent}
          aria-labelledby={labelId}
          aria-valuetext={`${formatMinor(row.spent_minor, currency)} of ${formatMinor(row.target_minor, currency)} (${row.used_pct}%), ${STATUS_LABELS[row.status]}${paceSummary ? `, ${paceSummary}` : ''}`}
        />
        {isCurrentMonth && clampedPace > 0 && clampedPace < 100 && (
          <span
            className="budget-pace-marker"
            style={{ '--pace-pct': `${clampedPace}%` } as CSSProperties}
            aria-hidden="true"
            title={`${clampedPace}% of month elapsed`}
          />
        )}
      </div>

      <div className="budget-row-meta">
        <span
          className={`mono tabular${row.remaining_minor < 0 ? ' budget-remaining-over' : ' muted'}`}
        >
          {remainingText}
        </span>
        <span className="budget-row-meta-right">
          {paceSummary ? <span className="muted">{paceSummary}</span> : null}
          {!row.alerts_enabled ? <span className="budget-alerts-off muted">Alerts off</span> : null}
        </span>
      </div>
    </div>
  );
}

export function SpendingBudgetsSection({
  status,
  groupCategoryIcons,
  onEdit,
  onSelectCategory,
  offline = false,
  layoutControls,
}: SpendingBudgetsSectionProps) {
  if (!status.has_budgets) {
    return null;
  }

  return (
    <section className="card stack-sm budgets-card" aria-label="Monthly budgets">
      <div className="budgets-card-head">
        <div className="budgets-card-title-wrap">
          <h3 className="budgets-card-title">Monthly Budgets</h3>
          <p className="budgets-card-sub muted">
            Shared net spend (excl. personal)
            {status.is_current_month
              ? ` · Day ${status.elapsed_days} of ${status.days_in_month} (${status.pace_pct}% pace)`
              : ''}
          </p>
        </div>
        <div className="spending-card-head-actions">
          <button
            type="button"
            className="btn btn-sm"
            aria-haspopup="dialog"
            disabled={offline}
            title={offline ? 'Requires an internet connection' : undefined}
            onClick={onEdit}
          >
            Edit
          </button>
          {layoutControls}
        </div>
      </div>

      <div className="budget-list">
        {status.overall && (
          <BudgetProgressRow
            row={status.overall}
            currency={status.currency}
            pacePct={status.pace_pct}
            isCurrentMonth={status.is_current_month}
            isOverall={true}
          />
        )}

        {status.categories.map((row) => (
          <BudgetProgressRow
            key={row.scope_key}
            row={row}
            currency={status.currency}
            pacePct={status.pace_pct}
            isCurrentMonth={status.is_current_month}
            isOverall={false}
            icon={resolveCategoryIcon(row.category, groupCategoryIcons)}
            onSelect={onSelectCategory ? () => onSelectCategory(row.category) : undefined}
          />
        ))}
      </div>
    </section>
  );
}
