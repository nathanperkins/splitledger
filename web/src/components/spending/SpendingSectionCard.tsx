import { type PointerEvent as ReactPointerEvent, type ReactNode, useId } from 'react';
import type { SpendingCardId } from '../../lib/spendingLayout';

interface SpendingSectionCardProps {
  cardId: SpendingCardId;
  title: string;
  summaryHint?: string;
  collapsed: boolean;
  customizing: boolean;
  canMoveUp: boolean;
  canMoveDown: boolean;
  showCollapseToggle?: boolean;
  staleClass?: string;
  staleBusy?: boolean;
  onToggleCollapsed: (cardId: SpendingCardId) => void;
  onMove: (cardId: SpendingCardId, direction: 'up' | 'down') => void;
  onStartPointerDrag: (
    cardId: SpendingCardId,
    handleEl: HTMLButtonElement,
    event: ReactPointerEvent<HTMLButtonElement>,
  ) => void;
  renderContent: (layoutControls: ReactNode) => ReactNode;
}

function GripIcon() {
  return (
    <svg width="16" height="16" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
      <circle cx="5.5" cy="3.5" r="1.25" />
      <circle cx="10.5" cy="3.5" r="1.25" />
      <circle cx="5.5" cy="8" r="1.25" />
      <circle cx="10.5" cy="8" r="1.25" />
      <circle cx="5.5" cy="12.5" r="1.25" />
      <circle cx="10.5" cy="12.5" r="1.25" />
    </svg>
  );
}

function ChevronDownIcon() {
  return (
    <svg
      className="spending-collapse-chevron"
      width="16"
      height="16"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M4 6l4 4 4-4" />
    </svg>
  );
}

function ArrowUpIcon() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M8 13V3" />
      <path d="M3.5 7.5L8 3l4.5 4.5" />
    </svg>
  );
}

function ArrowDownIcon() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M8 3v10" />
      <path d="M3.5 8.5L8 13l4.5-4.5" />
    </svg>
  );
}

export function SpendingSectionCard({
  cardId,
  title,
  summaryHint,
  collapsed,
  customizing,
  canMoveUp,
  canMoveDown,
  showCollapseToggle = true,
  staleClass = '',
  staleBusy,
  onToggleCollapsed,
  onMove,
  onStartPointerDrag,
  renderContent,
}: SpendingSectionCardProps) {
  const bodyId = useId();
  const isCollapsed = showCollapseToggle && collapsed;
  const showControls = customizing || showCollapseToggle;

  const dragHandle = customizing ? (
    <button
      type="button"
      className="spending-drag-handle"
      aria-label={`Drag to reorder ${title}`}
      title={`Drag to reorder ${title}`}
      onPointerDown={(e) => onStartPointerDrag(cardId, e.currentTarget, e)}
    >
      <GripIcon />
    </button>
  ) : null;

  const moveButtons = customizing ? (
    <>
      <button
        type="button"
        className="spending-move-btn"
        data-move-dir="up"
        disabled={!canMoveUp}
        aria-label={`Move ${title} up`}
        title={`Move ${title} up`}
        onClick={() => onMove(cardId, 'up')}
      >
        <ArrowUpIcon />
      </button>
      <button
        type="button"
        className="spending-move-btn"
        data-move-dir="down"
        disabled={!canMoveDown}
        aria-label={`Move ${title} down`}
        title={`Move ${title} down`}
        onClick={() => onMove(cardId, 'down')}
      >
        <ArrowDownIcon />
      </button>
    </>
  ) : null;

  const collapseButton = showCollapseToggle ? (
    <button
      type="button"
      className="spending-collapse-btn"
      data-spending-collapse-btn=""
      aria-expanded={!isCollapsed}
      aria-controls={!isCollapsed ? bodyId : undefined}
      aria-label={isCollapsed ? `Expand ${title}` : `Collapse ${title}`}
      title={isCollapsed ? `Expand ${title}` : `Collapse ${title}`}
      onClick={() => onToggleCollapsed(cardId)}
    >
      <ChevronDownIcon />
    </button>
  ) : null;

  const layoutControls = showControls ? (
    <div className="spending-layout-controls">
      {dragHandle}
      {moveButtons}
      {collapseButton}
    </div>
  ) : null;

  return (
    <div
      className={`spending-section-item${isCollapsed ? ' is-collapsed' : ''}${staleClass ? ` ${staleClass}` : ''}`}
      data-spending-card-id={cardId}
      aria-busy={staleBusy}
    >
      {isCollapsed ? (
        <div className="card spending-section-collapsed">
          <div className="spending-section-collapsed-leading">
            <div className="spending-section-collapsed-text">
              <h3 className="spending-section-collapsed-title">{title}</h3>
              {summaryHint && (
                <span className="spending-section-collapsed-hint tabular">{summaryHint}</span>
              )}
            </div>
          </div>
          {layoutControls}
        </div>
      ) : (
        <div id={showCollapseToggle ? bodyId : undefined} className="spending-section-body">
          {renderContent(layoutControls)}
        </div>
      )}
    </div>
  );
}
