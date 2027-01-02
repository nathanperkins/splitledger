import { useCallback, useId, useState } from 'react';
import { useAnchoredPopover } from '../ledger/useAnchoredPopover';

const HELP_PANEL_WIDTH = 352;
const HELP_ESTIMATED_PANEL_HEIGHT = 280;

export function SpendingFilterHelp() {
  const [open, setOpen] = useState(false);
  const popoverId = useId();

  const handleClose = useCallback(() => {
    setOpen(false);
  }, []);

  const { triggerRef, panelRef, panelStyle, closePopover } = useAnchoredPopover({
    open,
    onClose: handleClose,
    panelWidth: HELP_PANEL_WIDTH,
    estimatedPanelHeight: HELP_ESTIMATED_PANEL_HEIGHT,
  });

  return (
    <div className="spending-help-control">
      <button
        ref={triggerRef}
        type="button"
        className="spending-help-trigger"
        aria-label="Explain spending scope and filters"
        aria-expanded={open}
        aria-controls={open ? popoverId : undefined}
        aria-haspopup="dialog"
        onClick={() => (open ? closePopover(false) : setOpen(true))}
      >
        <svg
          className="spending-help-icon"
          width={16}
          height={16}
          viewBox="0 0 16 16"
          fill="none"
          aria-hidden="true"
        >
          <circle cx="8" cy="8" r="6.75" stroke="currentColor" strokeWidth="1.5" />
          <circle cx="8" cy="4.9" r="0.9" fill="currentColor" />
          <path d="M8 7.25v4" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
        </svg>
      </button>

      {open && (
        <div
          ref={panelRef}
          id={popoverId}
          role="dialog"
          aria-label="Spending scope and filter guide"
          className="spending-help-popover"
          style={panelStyle}
        >
          <div className="ledger-date-section-label">Scope &amp; filter guide</div>
          <dl className="spending-help-list">
            <div className="spending-help-item">
              <dt>Group</dt>
              <dd>Full total of group expenses ($100 split 50/50 counts as $100).</dd>
            </div>
            <div className="spending-help-item">
              <dt>My Share</dt>
              <dd>
                Only your owed split minus your refund credits ($100 split 50/50 counts as $50).
              </dd>
            </div>
            <div className="spending-help-item">
              <dt>Shared only</dt>
              <dd>
                Hides all personal expenses (including your own) so totals reflect shared items
                only.
              </dd>
            </div>
            <div className="spending-help-item">
              <dt>
                Involving me <span className="spending-help-scope-note">(Group scope)</span>
              </dt>
              <dd>
                Keeps only expenses where you paid or owe a share, while still counting full group
                totals ($100 on a $100 50/50 split).
              </dd>
            </div>
            <div className="spending-help-item">
              <dt>Exclude (−)</dt>
              <dd>
                Click the <strong>−</strong> button beside a category, tag, or No tag to leave it
                out. On mixed-category receipts, only excluded slices are subtracted.
              </dd>
            </div>
          </dl>
        </div>
      )}
    </div>
  );
}
