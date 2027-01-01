import { useCallback, useId, useState } from 'react';
import { useAnchoredPopover } from '../ledger/useAnchoredPopover';

const EXPORT_PANEL_WIDTH = 240;
const EXPORT_ESTIMATED_PANEL_HEIGHT = 120;

interface SpendingExportMenuProps {
  disabled: boolean;
  onOpenExport: (format: 'csv' | 'json') => void;
}

export function SpendingExportMenu({ disabled, onOpenExport }: SpendingExportMenuProps) {
  const [open, setOpen] = useState(false);
  const popoverId = useId();

  if (disabled && open) {
    setOpen(false);
  }

  const handleClose = useCallback(() => {
    setOpen(false);
  }, []);

  const { triggerRef, panelRef, panelStyle, closePopover } = useAnchoredPopover({
    open,
    onClose: handleClose,
    panelWidth: EXPORT_PANEL_WIDTH,
    estimatedPanelHeight: EXPORT_ESTIMATED_PANEL_HEIGHT,
  });

  const handleSelect = (format: 'csv' | 'json') => {
    closePopover(true);
    onOpenExport(format);
  };

  return (
    <div className="spending-export-control">
      <button
        ref={triggerRef}
        type="button"
        className="btn btn-sm spending-export-trigger"
        aria-expanded={open}
        aria-haspopup="dialog"
        aria-controls={open ? popoverId : undefined}
        disabled={disabled}
        title={disabled ? 'Requires an internet connection' : undefined}
        onClick={() => (open ? closePopover(false) : setOpen(true))}
      >
        <span>Export</span>
        <svg
          className="ledger-filter-caret"
          width={10}
          height={6}
          viewBox="0 0 10 6"
          aria-hidden="true"
        >
          <path d="M0 0.5L5 5.5L10 0.5Z" fill="currentColor" />
        </svg>
      </button>

      {open && (
        <div
          ref={panelRef}
          id={popoverId}
          role="dialog"
          aria-label="Export spending report"
          className="spending-export-popover"
          style={panelStyle}
        >
          <div className="ledger-date-section-label">Export report</div>
          <div className="spending-export-options">
            <button
              type="button"
              className="btn btn-sm spending-export-option"
              onClick={() => handleSelect('csv')}
            >
              Export CSV
            </button>
            <button
              type="button"
              className="btn btn-sm spending-export-option"
              onClick={() => handleSelect('json')}
            >
              Export JSON
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
