import { useEffect, useRef, useState } from 'react';
import { api } from '../../api/client';
import type { SpendingPeriod, SpendingRollingDays, SpendingScope } from '../../lib/spending';
import { ModalDialog } from '../ui/ModalDialog';

export interface SpendingExportDialogProps {
  format: 'csv' | 'json' | null;
  groupId: string;
  period: SpendingPeriod;
  periodLabel: string;
  periodSubLabel: string;
  month: string;
  quarter: string;
  year: string;
  rollingDays?: SpendingRollingDays;
  rollingTo?: string;
  fromDate?: string;
  toDate?: string;
  scope: SpendingScope;
  involvedOnly: boolean;
  sharedOnly: boolean;
  activeCategories: string[];
  excludedCategories?: string[];
  activeTags: string[];
  excludedTags?: string[];
  activeUntagged: boolean;
  excludedUntagged?: boolean;
  onClose: () => void;
  onOpenSettings?: () => void;
}

function formatPeriodSummary(
  period: SpendingPeriod,
  periodLabel: string,
  periodSubLabel: string,
  fromDate?: string,
  toDate?: string,
): string {
  if (fromDate && toDate) {
    return `${periodLabel} (${fromDate} to ${toDate})`;
  }
  if (period === 'all_time') {
    return `${periodLabel} (${periodSubLabel})`;
  }
  return periodSubLabel ? `${periodLabel} (${periodSubLabel})` : periodLabel;
}

export function SpendingExportDialog({
  format,
  groupId,
  period,
  periodLabel,
  periodSubLabel,
  month,
  quarter,
  year,
  rollingDays,
  rollingTo,
  fromDate,
  toDate,
  scope,
  involvedOnly,
  sharedOnly,
  activeCategories,
  excludedCategories = [],
  activeTags,
  excludedTags = [],
  activeUntagged,
  excludedUntagged = false,
  onClose,
  onOpenSettings,
}: SpendingExportDialogProps) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const mountedRef = useRef(true);
  const busyRef = useRef(false);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    setError('');
  }, [format, groupId]);

  const effectiveFormat = format ?? 'csv';
  const effectiveInvolvedOnly = scope === 'group' && involvedOnly;
  const periodSummary = formatPeriodSummary(period, periodLabel, periodSubLabel, fromDate, toDate);
  const tagSummaryParts = [
    ...activeTags.map((t) => `#${t}`),
    ...(activeUntagged ? ['No tag'] : []),
  ];
  const excludedTagSummaryParts = [
    ...excludedTags.map((t) => `#${t}`),
    ...(excludedUntagged ? ['No tag'] : []),
  ];

  const handleClose = () => {
    if (!busyRef.current) {
      onClose();
    }
  };

  const handleGoToSettings = () => {
    if (busyRef.current || !onOpenSettings) {
      return;
    }
    onClose();
    onOpenSettings();
  };

  const handleConfirm = async () => {
    if (!format || busyRef.current) {
      return;
    }
    busyRef.current = true;
    setBusy(true);
    setError('');
    try {
      await api.downloadSpendingExport(groupId, format, {
        period,
        month: period === 'month' ? month : undefined,
        quarter: period === 'quarter' ? quarter : undefined,
        year: period === 'year' ? year : undefined,
        days: period === 'rolling' ? rollingDays : undefined,
        to: period === 'rolling' ? rollingTo : undefined,
        scope,
        categories: activeCategories.length > 0 ? activeCategories : undefined,
        excludeCategories: excludedCategories.length > 0 ? excludedCategories : undefined,
        tags: activeTags.length > 0 ? activeTags : undefined,
        excludeTags: excludedTags.length > 0 ? excludedTags : undefined,
        untagged: activeUntagged || undefined,
        excludeUntagged: excludedUntagged || undefined,
        involvedOnly: effectiveInvolvedOnly || undefined,
        sharedOnly: sharedOnly || undefined,
      });
      if (!mountedRef.current) {
        return;
      }
      onClose();
    } catch (err) {
      if (!mountedRef.current) {
        return;
      }
      setError(err instanceof Error ? err.message : `Failed to export ${format.toUpperCase()}.`);
    } finally {
      busyRef.current = false;
      if (mountedRef.current) {
        setBusy(false);
      }
    }
  };

  return (
    <ModalDialog
      open={format !== null}
      onClose={handleClose}
      disableClose={busy}
      title={effectiveFormat === 'json' ? 'Export Spending JSON' : 'Export Spending CSV'}
      subtitle="Downloads a scoped report matching your active Spending filters."
    >
      <div className="form-stack">
        <dl className="export-summary-list">
          <div className="export-summary-row">
            <dt>Period</dt>
            <dd>{periodSummary}</dd>
          </div>
          <div className="export-summary-row">
            <dt>Scope</dt>
            <dd>{scope === 'my_share' ? 'My Share' : 'Group'}</dd>
          </div>
          {sharedOnly && (
            <div className="export-summary-row">
              <dt>Expenses</dt>
              <dd>Shared only</dd>
            </div>
          )}
          {effectiveInvolvedOnly && (
            <div className="export-summary-row">
              <dt>Participation</dt>
              <dd>Involving me</dd>
            </div>
          )}
          {activeCategories.length > 0 && (
            <div className="export-summary-row">
              <dt>{activeCategories.length === 1 ? 'Category' : 'Categories'}</dt>
              <dd>{activeCategories.join(', ')}</dd>
            </div>
          )}
          {excludedCategories.length > 0 && (
            <div className="export-summary-row">
              <dt>
                {excludedCategories.length === 1 ? 'Excluded category' : 'Excluded categories'}
              </dt>
              <dd>{excludedCategories.join(', ')}</dd>
            </div>
          )}
          {tagSummaryParts.length > 0 && (
            <div className="export-summary-row">
              <dt>{tagSummaryParts.length === 1 ? 'Tag' : 'Tags'}</dt>
              <dd>{tagSummaryParts.join(', ')}</dd>
            </div>
          )}
          {excludedTagSummaryParts.length > 0 && (
            <div className="export-summary-row">
              <dt>{excludedTagSummaryParts.length === 1 ? 'Excluded tag' : 'Excluded tags'}</dt>
              <dd>{excludedTagSummaryParts.join(', ')}</dd>
            </div>
          )}
          <div className="export-summary-row">
            <dt>Contains</dt>
            <dd>
              {effectiveFormat === 'json'
                ? 'Summary aggregates + matching expenses & confirmed/pending refunds'
                : 'Matching expenses & confirmed/pending refunds (no settlements)'}
            </dd>
          </div>
        </dl>

        <div className="export-dialog-note">
          <p className="export-dialog-note-copy">
            Need a <strong>full lossless group export</strong> (including settlements, settlement
            lines, and complete JSON backup)? Download it in <strong>Group Settings</strong>.
          </p>
          {onOpenSettings && (
            <button
              type="button"
              className="btn btn-sm"
              disabled={busy}
              onClick={handleGoToSettings}
            >
              Go to Group Settings
            </button>
          )}
        </div>

        {error && (
          <div className="alert alert-danger" role="alert">
            {error}
          </div>
        )}

        <div className="form-actions">
          <button
            type="button"
            className="btn"
            data-initial-focus="true"
            disabled={busy}
            onClick={handleClose}
          >
            Cancel
          </button>
          <button
            type="button"
            className="btn btn-primary"
            disabled={busy}
            onClick={() => void handleConfirm()}
          >
            {busy
              ? `Exporting ${effectiveFormat.toUpperCase()}…`
              : `Download ${effectiveFormat.toUpperCase()}`}
          </button>
        </div>
      </div>
    </ModalDialog>
  );
}
