import {
  SPENDING_PERIOD_OPTIONS,
  SPENDING_SCOPE_OPTIONS,
  SPENDING_VIEW_MODE_OPTIONS,
  type SpendingPeriod,
  type SpendingScope,
  type SpendingViewMode,
} from '../../lib/spending';

interface SpendingHeaderCardProps {
  headingTitle: string;
  headingSubtitle: string;
  isTagsView: boolean;
  groupId: string | null;
  viewMode: SpendingViewMode;
  onChangeViewMode: (next: SpendingViewMode) => void;
  scope: SpendingScope;
  onChangeScope: (nextScope: SpendingScope) => void;
  period: SpendingPeriod;
  onChangePeriod: (next: SpendingPeriod) => void;
  periodLabel: string;
  periodSubLabel: string;
  onPrevPeriod: () => void;
  onNextPeriod: () => void;
  onOpenBudgets: () => void;
  onOpenExport: (format: 'csv' | 'json') => void;
  offline: boolean;
}

export function SpendingHeaderCard({
  headingTitle,
  headingSubtitle,
  isTagsView,
  groupId,
  viewMode,
  onChangeViewMode,
  scope,
  onChangeScope,
  period,
  onChangePeriod,
  periodLabel,
  periodSubLabel,
  onPrevPeriod,
  onNextPeriod,
  onOpenBudgets,
  onOpenExport,
  offline,
}: SpendingHeaderCardProps) {
  return (
    <div className="card spending-header-card stack-sm">
      <div className="spending-header-row">
        <div>
          <h2 id="spending-heading" className="spending-title">
            {headingTitle}
          </h2>
          <p className="card-meta" style={{ margin: '0.15rem 0 0' }}>
            {headingSubtitle}
          </p>
        </div>

        <div className="spending-header-controls">
          <div
            className="spending-segmented"
            role="group"
            aria-label="Spending view mode"
          >
            {SPENDING_VIEW_MODE_OPTIONS.map((opt) => (
              <button
                key={opt.value}
                type="button"
                className="spending-segmented-btn"
                aria-pressed={viewMode === opt.value}
                onClick={() => onChangeViewMode(opt.value)}
              >
                {opt.label}
              </button>
            ))}
          </div>

          <div
            className="spending-segmented"
            role="group"
            aria-label="Spending scope"
          >
            {SPENDING_SCOPE_OPTIONS.map((opt) => (
              <button
                key={opt.value}
                type="button"
                className="spending-segmented-btn"
                aria-pressed={scope === opt.value}
                onClick={() => onChangeScope(opt.value)}
              >
                {opt.label}
              </button>
            ))}
          </div>

          {!isTagsView && groupId && (
            <div className="export-actions" role="group" aria-label="Budgets and export spending report">
              <button
                type="button"
                className="btn btn-sm"
                aria-haspopup="dialog"
                disabled={offline}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={onOpenBudgets}
              >
                Budgets
              </button>
              <button
                type="button"
                className="btn btn-sm"
                aria-haspopup="dialog"
                disabled={offline}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={() => onOpenExport('csv')}
              >
                Export CSV
              </button>
              <button
                type="button"
                className="btn btn-sm"
                aria-haspopup="dialog"
                disabled={offline}
                title={offline ? 'Requires an internet connection' : undefined}
                onClick={() => onOpenExport('json')}
              >
                Export JSON
              </button>
            </div>
          )}
        </div>
      </div>

      {!isTagsView && (
        <div className="spending-period-toolbar">
          <div
            className="spending-segmented spending-period-toggle"
            role="group"
            aria-label="Spending period"
          >
            {SPENDING_PERIOD_OPTIONS.map((opt) => (
              <button
                key={opt.value}
                type="button"
                className="spending-segmented-btn"
                aria-pressed={period === opt.value}
                onClick={() => onChangePeriod(opt.value)}
              >
                {opt.label}
              </button>
            ))}
          </div>

          {period === 'all_time' ? (
            <div
              className="month-picker spending-period-static"
              role="region"
              aria-label="Selected period"
            >
              <div className="month-picker-label">
                <strong>{periodLabel}</strong>
                <span className="mono muted">{periodSubLabel}</span>
              </div>
            </div>
          ) : (
            <div
              className="month-picker"
              role="group"
              aria-label={`Select ${period}`}
            >
              <button
                type="button"
                className="btn btn-sm"
                aria-label={`Previous ${period}`}
                onClick={onPrevPeriod}
              >
                ‹
              </button>
              <div className="month-picker-label">
                <strong>{periodLabel}</strong>
                <span className="mono muted">{periodSubLabel}</span>
              </div>
              <button
                type="button"
                className="btn btn-sm"
                aria-label={`Next ${period}`}
                onClick={onNextPeriod}
              >
                ›
              </button>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
