import { createPortal } from 'react-dom';

interface AppUpdatePillProps {
  visible: boolean;
  isRefreshing: boolean;
  aboveLiveRefresh: boolean;
  topOpenDialog: HTMLDialogElement | null;
  onRefresh: () => void;
  onDismiss: () => void;
}

export function AppUpdatePill({
  visible,
  isRefreshing,
  aboveLiveRefresh,
  topOpenDialog,
  onRefresh,
  onDismiss,
}: AppUpdatePillProps) {
  if (!visible) {
    return null;
  }
  const portalTarget = topOpenDialog?.isConnected && topOpenDialog.open ? topOpenDialog : null;
  const classes = [
    'live-refresh-pill',
    'app-update-pill',
    portalTarget ? 'live-refresh-pill-in-dialog' : '',
    aboveLiveRefresh ? 'app-update-pill-above-live' : '',
  ]
    .filter(Boolean)
    .join(' ');
  const pill = (
    <div className={classes} role="status" aria-live="polite">
      <span className="live-refresh-pill-dot app-update-pill-dot" aria-hidden="true" />
      <span className="live-refresh-pill-text">App update available</span>
      <button
        type="button"
        className="live-refresh-pill-action"
        disabled={isRefreshing}
        onClick={onRefresh}
      >
        {isRefreshing ? 'Reloading…' : 'Reload'}
      </button>
      <button
        type="button"
        className="live-refresh-pill-dismiss"
        aria-label="Dismiss app update notice"
        disabled={isRefreshing}
        onClick={onDismiss}
      >
        ×
      </button>
    </div>
  );
  return portalTarget ? createPortal(pill, portalTarget) : pill;
}
