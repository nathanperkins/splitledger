import { useEffect, useId, useRef, useState } from 'react';
import type { GroupDetailDTO, RecurringRuleDTO } from '../../api/client';
import { resolveItemIcon } from '../../lib/categories';
import { formatDateWithYear } from '../../lib/dates';
import { splitExpenseDisplay } from '../../lib/expenseLabel';
import { formatMinor, normalizeCurrency } from '../../lib/money';
import {
  formatRecurringListCadenceMeta,
  groupRecurringByCadence,
  matchesRecurringSearch,
} from '../../lib/recurring';
import type { TextSuggestionsData } from '../../lib/textSuggestions';
import { defaultSplitRatioLabel } from '../ledger/BalanceCard';
import { createLazyModule, LazyBoundary } from '../ui/LazyBoundary';

const createRecurringDialogLazy = createLazyModule(() =>
  import('./CreateRecurringDialog').then((m) => ({ default: m.CreateRecurringDialog })),
);

const CreateRecurringDialog = createRecurringDialogLazy.Component;

interface RecurringViewProps {
  group: GroupDetailDTO;
  currentUserId: string;
  suggestedTags?: string[];
  textSuggestions?: TextSuggestionsData;
  recurringRules: RecurringRuleDTO[];
  recurringLoading: boolean;
  recurringError: string;
  recurringStatus?: string;
  onOpenRecurring: (ruleId: string, options?: { edit?: boolean }) => void;
  onStopRecurring: (rule: RecurringRuleDTO) => void;
  onResumeRecurring: (rule: RecurringRuleDTO) => void;
  onRecurringCreated: () => void;
  busyRecurringIds: ReadonlySet<string>;
  offline?: boolean;
}

export function RecurringView({
  group,
  currentUserId,
  suggestedTags = [],
  textSuggestions,
  recurringRules,
  recurringLoading,
  recurringError,
  recurringStatus = '',
  onOpenRecurring,
  onStopRecurring,
  onResumeRecurring,
  onRecurringCreated,
  busyRecurringIds,
  offline = false,
}: RecurringViewProps) {
  const groupCurrency = normalizeCurrency(group.currency);
  const idPrefix = useId();
  const [searchQuery, setSearchQuery] = useState('');
  const searchInputRef = useRef<HTMLInputElement>(null);
  const [createRecurringOpen, setCreateRecurringOpen] = useState(false);

  useEffect(() => {
    setSearchQuery('');
  }, [group.id]);

  const trimmedQuery = searchQuery.trim();
  const hasSearch = trimmedQuery !== '';
  const activeRecurring = recurringRules.filter((r) => r.active);
  const stoppedRecurring = recurringRules.filter((r) => !r.active);
  const filteredRules = hasSearch
    ? recurringRules.filter((r) => matchesRecurringSearch(r, trimmedQuery, groupCurrency))
    : recurringRules;
  const filteredActive = filteredRules.filter((r) => r.active);
  const filteredStopped = filteredRules.filter((r) => !r.active);
  const activeGroups = groupRecurringByCadence(filteredActive);
  const stoppedGroups = groupRecurringByCadence(filteredStopped);
  const visibleCount = filteredActive.length + filteredStopped.length;

  const handleClearSearch = () => {
    setSearchQuery('');
    searchInputRef.current?.focus();
  };

  return (
    <section
      id="recurring-bills-section"
      className="card stack-sm"
      aria-labelledby="recurring-bills-heading"
      tabIndex={-1}
    >
      <div className="flex-between">
        <h2 id="recurring-bills-heading" className="settings-heading">
          Recurring Bills
        </h2>
        <div className="flex-wrap" style={{ gap: '0.5rem', alignItems: 'center' }}>
          {!(recurringError && recurringRules.length === 0) && (
            <span className="hint tabular">
              {hasSearch
                ? `${filteredActive.length} of ${activeRecurring.length} active`
                : `${activeRecurring.length} active`}
            </span>
          )}
          <button
            type="button"
            className="btn btn-primary btn-sm"
            disabled={offline}
            title={offline ? 'Requires an internet connection' : undefined}
            onClick={() => setCreateRecurringOpen(true)}
          >
            + New Recurring Bill
          </button>
        </div>
      </div>

      {offline && (
        <div className="alert alert-warn" role="status" aria-live="polite">
          Offline — reconnect to modify recurring bills.
        </div>
      )}

      {recurringStatus && (
        <div className="alert alert-ok" role="status" aria-live="polite">
          {recurringStatus}
        </div>
      )}

      {recurringError && (
        <div className="alert alert-danger" role="alert">
          {recurringError}
        </div>
      )}

      {recurringRules.length > 0 && (
        <div className="filter-bar" role="search" aria-label="Filter recurring bills">
          <div className="filter-top-row">
            <label htmlFor="recurring-search" className="visually-hidden">
              Search recurring bills
            </label>
            <input
              ref={searchInputRef}
              id="recurring-search"
              type="search"
              className="input search-input"
              placeholder="Search payees, descriptions, amounts, categories, tags, or cadences…"
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
            />
            {hasSearch && (
              <button type="button" className="btn btn-sm" onClick={handleClearSearch}>
                Clear
              </button>
            )}
          </div>
          <div
            className={hasSearch ? 'hint tabular' : 'visually-hidden'}
            role="status"
            aria-live="polite"
          >
            {hasSearch
              ? `Showing ${visibleCount} of ${recurringRules.length} ${recurringRules.length === 1 ? 'bill' : 'bills'}`
              : ''}
          </div>
        </div>
      )}

      {recurringLoading && recurringRules.length === 0 ? (
        <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
          Loading recurring bills…
        </p>
      ) : recurringError && recurringRules.length === 0 ? null : recurringRules.length === 0 ? (
        <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
          No active recurring bills yet. Click &ldquo;+ New Recurring Bill&rdquo; above or check
          &ldquo;Repeat&rdquo; when adding an expense to schedule one.
        </p>
      ) : hasSearch && filteredActive.length === 0 && filteredStopped.length === 0 ? (
        <div className="flex-wrap" style={{ gap: '0.5rem', alignItems: 'center' }}>
          <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
            No recurring bills match &ldquo;{trimmedQuery}&rdquo;.
          </p>
          <button type="button" className="btn btn-sm" onClick={handleClearSearch}>
            Clear search
          </button>
        </div>
      ) : hasSearch && filteredActive.length === 0 ? (
        <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
          {activeRecurring.length === 0
            ? 'No active recurring bills right now — see matching stopped bills below.'
            : `No active recurring bills match “${trimmedQuery}” — see matching stopped bills below.`}
        </p>
      ) : activeRecurring.length === 0 ? (
        <p className="muted" style={{ margin: 0, fontSize: '0.85rem' }}>
          No active recurring bills right now. Stopped schedules below stay linked to their history
          and can be resumed anytime.
        </p>
      ) : (
        <div className="recurring-cadence-groups">
          {activeGroups.map((cadenceGroup) => {
            const headingId = `${idPrefix}-active-${cadenceGroup.key}`;
            return (
              <section
                key={cadenceGroup.key}
                className="recurring-cadence-group"
                aria-labelledby={headingId}
                data-cadence={cadenceGroup.key}
              >
                <div className="recurring-cadence-divider">
                  <h3 id={headingId} className="recurring-cadence-heading">
                    {cadenceGroup.label}
                  </h3>
                  <span className="recurring-cadence-divider-line" aria-hidden="true" />
                  <span className="recurring-cadence-count tabular">
                    {cadenceGroup.items.length}
                    <span className="visually-hidden">
                      {cadenceGroup.items.length === 1 ? ' bill' : ' bills'}
                    </span>
                  </span>
                </div>
                <div className="recurring-list">
                  {cadenceGroup.items.map((rule) => {
                    const busy = busyRecurringIds.has(rule.id);
                    const cadenceMeta = formatRecurringListCadenceMeta(
                      rule.frequency,
                      rule.day_of_month,
                      rule.next_run_date,
                      rule.interval_count,
                      rule.interval_unit,
                    );
                    const { primary, secondary } = splitExpenseDisplay(
                      rule.payee,
                      rule.description,
                    );
                    const ruleLabel = secondary ? `${primary} — ${secondary}` : primary;
                    return (
                      <div key={rule.id} className="recurring-row recurring-row-clickable">
                        <button
                          type="button"
                          className="recurring-row-main recurring-row-trigger"
                          onClick={() => onOpenRecurring(rule.id)}
                        >
                          <div className="card-title-row">
                            <span>
                              <span aria-hidden="true">
                                {resolveItemIcon(rule.icon, rule.category, group.category_icons)}
                              </span>{' '}
                              {primary}
                              {secondary && (
                                <span className="card-meta" style={{ fontWeight: 500 }}>
                                  {' '}
                                  · {secondary}
                                </span>
                              )}
                            </span>
                            {rule.is_due && <span className="badge badge-accent">Due now</span>}
                            {rule.instance_count > 0 && (
                              <span className="badge tabular">{rule.instance_count} linked</span>
                            )}
                            {rule.category && (
                              <span className="badge badge-category">{rule.category}</span>
                            )}
                          </div>
                          <div className="card-meta">
                            {formatMinor(rule.amount_minor, groupCurrency)} · Paid by{' '}
                            {rule.paid_by_name}
                            {cadenceMeta ? ` · ${cadenceMeta}` : ''} · Next:{' '}
                            {formatDateWithYear(rule.next_run_date)}
                          </div>
                        </button>
                        <div className="recurring-row-actions">
                          <button
                            type="button"
                            className="btn btn-sm"
                            aria-label={`Edit ${ruleLabel}`}
                            disabled={offline}
                            title={offline ? 'Requires an internet connection' : undefined}
                            onClick={(e) => {
                              e.stopPropagation();
                              onOpenRecurring(rule.id, { edit: true });
                            }}
                          >
                            Edit
                          </button>
                          <button
                            type="button"
                            className="btn btn-danger btn-sm"
                            disabled={offline || busy}
                            title={offline ? 'Requires an internet connection' : undefined}
                            onClick={(e) => {
                              e.stopPropagation();
                              onStopRecurring(rule);
                            }}
                          >
                            {busy ? 'Stopping…' : 'Stop repeating'}
                          </button>
                        </div>
                      </div>
                    );
                  })}
                </div>
              </section>
            );
          })}
        </div>
      )}

      {filteredStopped.length > 0 && (
        <div className="recurring-stopped-section stack-sm">
          <h3 className="recurring-stopped-heading">
            Stopped Recurring Bills (
            {hasSearch
              ? `${filteredStopped.length} of ${stoppedRecurring.length}`
              : filteredStopped.length}
            )
          </h3>
          <p className="hint" style={{ margin: 0 }}>
            Stopped schedules stay linked to their expense history and can be resumed anytime.
          </p>
          <div className="recurring-cadence-groups">
            {stoppedGroups.map((cadenceGroup) => {
              const headingId = `${idPrefix}-stopped-${cadenceGroup.key}`;
              return (
                <section
                  key={cadenceGroup.key}
                  className="recurring-cadence-group"
                  aria-labelledby={headingId}
                  data-cadence={cadenceGroup.key}
                >
                  <div className="recurring-cadence-divider">
                    <h4 id={headingId} className="recurring-cadence-heading">
                      {cadenceGroup.label}
                    </h4>
                    <span className="recurring-cadence-divider-line" aria-hidden="true" />
                    <span className="recurring-cadence-count tabular">
                      {cadenceGroup.items.length}
                      <span className="visually-hidden">
                        {cadenceGroup.items.length === 1 ? ' bill' : ' bills'}
                      </span>
                    </span>
                  </div>
                  <div className="recurring-list">
                    {cadenceGroup.items.map((rule) => {
                      const busy = busyRecurringIds.has(rule.id);
                      const { primary, secondary } = splitExpenseDisplay(
                        rule.payee,
                        rule.description,
                      );
                      const ruleLabel = secondary ? `${primary} — ${secondary}` : primary;
                      return (
                        <div
                          key={rule.id}
                          className="recurring-stopped-row recurring-row-clickable"
                        >
                          <button
                            type="button"
                            className="recurring-row-main recurring-row-trigger"
                            onClick={() => onOpenRecurring(rule.id)}
                          >
                            <div className="card-title-row">
                              <span>
                                <span aria-hidden="true">
                                  {resolveItemIcon(rule.icon, rule.category, group.category_icons)}
                                </span>{' '}
                                {primary}
                                {secondary && (
                                  <span className="card-meta" style={{ fontWeight: 500 }}>
                                    {' '}
                                    · {secondary}
                                  </span>
                                )}
                              </span>
                              <span className="badge badge-warn">Stopped</span>
                              {rule.instance_count > 0 && (
                                <span className="badge tabular">{rule.instance_count} linked</span>
                              )}
                            </div>
                            <div className="card-meta">
                              {formatMinor(rule.amount_minor, groupCurrency)} · Paid by{' '}
                              {rule.paid_by_name}
                            </div>
                          </button>
                          <div className="recurring-row-actions">
                            <button
                              type="button"
                              className="btn btn-primary btn-sm"
                              aria-label={`Resume ${ruleLabel}`}
                              disabled={offline || busy}
                              title={offline ? 'Requires an internet connection' : undefined}
                              onClick={(e) => {
                                e.stopPropagation();
                                onResumeRecurring(rule);
                              }}
                            >
                              {busy ? 'Resuming…' : 'Resume'}
                            </button>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                </section>
              );
            })}
          </div>
        </div>
      )}

      {createRecurringOpen && (
        <LazyBoundary
          dialogTitle="New Recurring Bill"
          loadingLabel="Loading recurring bill form…"
          errorLabel="the recurring bill dialog"
          onReset={createRecurringDialogLazy.reset}
          onCloseDialog={() => setCreateRecurringOpen(false)}
        >
          <CreateRecurringDialog
            open={createRecurringOpen}
            onClose={() => setCreateRecurringOpen(false)}
            groupId={group.id}
            groupCurrency={groupCurrency}
            defaultSplitLabel={defaultSplitRatioLabel(group)}
            members={group.members}
            groupCategories={group.categories}
            groupCategoryIcons={group.category_icons}
            suggestedTags={suggestedTags}
            textSuggestions={textSuggestions}
            currentUserId={currentUserId}
            onCreated={() => {
              setCreateRecurringOpen(false);
              onRecurringCreated();
            }}
          />
        </LazyBoundary>
      )}
    </section>
  );
}
