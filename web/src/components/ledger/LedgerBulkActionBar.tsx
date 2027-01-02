import { memo } from 'react';
import { MAX_BULK_SELECT } from '../../lib/bulkSelection';

interface LedgerBulkActionBarProps {
  bulkEditEnabled: boolean;
  selectionMode: boolean;
  visibleSelectableCount: number;
  selectedCount: number;
  selectedSettledCount: number;
  capWarning: string;
  bulkFeedback: string;
  offline: boolean;
  onDismissBulkFeedback: () => void;
  onSelectAllVisible: () => void;
  onClearSelection: () => void;
  onOpenBulkEdit: () => void;
  onToggleSelectionMode: () => void;
}

export const LedgerBulkActionBar = memo(function LedgerBulkActionBar({
  bulkEditEnabled,
  selectionMode,
  visibleSelectableCount,
  selectedCount,
  selectedSettledCount,
  capWarning,
  bulkFeedback,
  offline,
  onDismissBulkFeedback,
  onSelectAllVisible,
  onClearSelection,
  onOpenBulkEdit,
  onToggleSelectionMode,
}: LedgerBulkActionBarProps) {
  return (
    <>
      {bulkFeedback && !selectionMode && (
        <div className="bulk-feedback-banner" role="status">
          <span>{bulkFeedback}</span>
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            aria-label="Dismiss bulk edit status"
            onClick={onDismissBulkFeedback}
          >
            Dismiss
          </button>
        </div>
      )}

      {selectionMode && bulkEditEnabled && (
        <div className="bulk-action-bar" role="region" aria-label="Bulk edit selection">
          <div className="bulk-action-bar-info">
            <span className="bulk-action-count tabular" aria-live="polite" aria-atomic="true">
              <strong>{selectedCount}</strong> selected
              {selectedSettledCount > 0 && (
                <span className="muted"> (incl. {selectedSettledCount} settled)</span>
              )}
            </span>
            {capWarning && (
              <span className="bulk-cap-warning" role="alert">
                {capWarning}
              </span>
            )}
          </div>
          <div className="bulk-action-bar-buttons">
            <button
              type="button"
              className="btn btn-sm"
              disabled={visibleSelectableCount === 0}
              onClick={onSelectAllVisible}
            >
              {visibleSelectableCount > MAX_BULK_SELECT
                ? `Select first ${MAX_BULK_SELECT}`
                : `Select all (${visibleSelectableCount})`}
            </button>
            <button
              type="button"
              className="btn btn-sm"
              disabled={selectedCount === 0}
              onClick={onClearSelection}
            >
              Clear
            </button>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={offline || selectedCount === 0}
              title={offline ? 'Requires an internet connection' : undefined}
              onClick={onOpenBulkEdit}
            >
              Bulk edit
            </button>
            <button type="button" className="btn btn-ghost btn-sm" onClick={onToggleSelectionMode}>
              Cancel
            </button>
          </div>
        </div>
      )}
    </>
  );
});
